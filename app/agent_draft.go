package app

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/hkdb/aerion/internal/account"
	"github.com/hkdb/aerion/internal/draft"
	"github.com/hkdb/aerion/internal/email"
	"github.com/hkdb/aerion/internal/logging"
	"github.com/hkdb/aerion/internal/message"
	"github.com/hkdb/aerion/internal/smtp"
)

// agentDraftSyncWait is how long a draft tool waits for the upload, so it can
// tell the agent whether the draft reached the server.
const agentDraftSyncWait = 20 * time.Second

// agentFolderSyncPause outlasts the debounce in SyncFolder, which silently
// skips a sync requested within 500 ms of the previous one.
const agentFolderSyncPause = 600 * time.Millisecond

// Pointers and nil slices tell "left out" from "emptied on purpose".
type agentDraftArgs struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	Cc      []string `json:"cc"`
	Bcc     []string `json:"bcc"`
	Subject string   `json:"subject"`
	Body    string   `json:"body"`
}

type agentReplyArgs struct {
	MessageID string   `json:"message_id"`
	Mode      string   `json:"mode"`
	To        []string `json:"to"`
	Cc        []string `json:"cc"`
	Body      string   `json:"body"`
}

type agentUpdateDraftArgs struct {
	DraftID string   `json:"draft_id"`
	To      []string `json:"to"`
	Cc      []string `json:"cc"`
	Bcc     []string `json:"bcc"`
	Subject *string  `json:"subject"`
	Body    *string  `json:"body"`
}

type agentDraftResult struct {
	DraftID     string   `json:"draft_id"`
	From        string   `json:"from"`
	To          []string `json:"to"`
	Cc          []string `json:"cc,omitempty"`
	Bcc         []string `json:"bcc,omitempty"`
	Subject     string   `json:"subject"`
	Attachments []string `json:"attachments,omitempty"`
	OnServer    bool     `json:"on_server"`
	Note        string   `json:"note,omitempty"`
}

func defaultIdentity(identities []*account.Identity) *account.Identity {
	for _, identity := range identities {
		if identity.IsDefault {
			return identity
		}
	}
	if len(identities) > 0 {
		return identities[0]
	}
	return nil
}

// agentSender finds the account and identity for a From address. Without one
// the choice must be unambiguous.
func (a *App) agentSender(from string) (accountID string, sender smtp.Address, err error) {
	accounts, err := a.accountStore.List()
	if err != nil {
		return "", sender, fmt.Errorf("failed to list accounts: %w", err)
	}
	wanted := ""
	if strings.TrimSpace(from) != "" {
		parsed, parseErr := mail.ParseAddress(from)
		if parseErr != nil {
			return "", sender, fmt.Errorf("invalid from address %q", from)
		}
		wanted = parsed.Address
	}

	// Receive-only accounts cannot be a sender; the composer hides them too.
	var sending []*account.Account
	for _, acc := range accounts {
		if acc.Enabled && !acc.NoOutgoingServer {
			sending = append(sending, acc)
		}
	}
	if len(sending) == 0 {
		return "", sender, errors.New("no account in Aerion can send mail")
	}
	if wanted == "" && len(sending) > 1 {
		return "", sender, errors.New("from is needed because there is more than one account; see list_accounts")
	}
	for _, acc := range sending {
		identities, err := a.accountStore.GetIdentities(acc.ID)
		if err != nil {
			return "", sender, fmt.Errorf("failed to list sender addresses: %w", err)
		}
		if wanted == "" {
			if identity := defaultIdentity(identities); identity != nil {
				return acc.ID, smtp.Address{Name: identity.Name, Address: identity.Email}, nil
			}
			return acc.ID, smtp.Address{Name: acc.Name, Address: acc.Email}, nil
		}
		for _, identity := range identities {
			if strings.EqualFold(identity.Email, wanted) {
				return acc.ID, smtp.Address{Name: identity.Name, Address: identity.Email}, nil
			}
		}
	}
	return "", sender, fmt.Errorf("%s is not one of the user's sender addresses; see list_accounts", wanted)
}

func parseAgentAddresses(field string, values []string) ([]smtp.Address, error) {
	out := make([]smtp.Address, 0, len(values))
	for _, value := range values {
		parsed, err := mail.ParseAddress(value)
		if err != nil {
			return nil, fmt.Errorf("invalid address in %s: %q", field, value)
		}
		out = append(out, smtp.Address{Name: parsed.Name, Address: parsed.Address})
	}
	return out, nil
}

// setAgentRecipients replaces the recipient lists that were given.
func setAgentRecipients(msg *smtp.ComposeMessage, to, cc, bcc []string) error {
	for _, field := range []struct {
		name   string
		values []string
		target *[]smtp.Address
	}{{"to", to, &msg.To}, {"cc", cc, &msg.Cc}, {"bcc", bcc, &msg.Bcc}} {
		if field.values == nil {
			continue
		}
		addrs, err := parseAgentAddresses(field.name, field.values)
		if err != nil {
			return err
		}
		*field.target = addrs
	}
	return nil
}

// cleanSubject keeps line breaks, which would end the header, out of a subject.
func cleanSubject(subject string) string {
	return strings.Join(strings.Fields(subject), " ")
}

// agentTextToHTML turns plain text into the paragraphs the composer works
// with: a blank line starts a paragraph, a single line break stays one.
func agentTextToHTML(text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return "<p></p>"
	}
	var b strings.Builder
	for _, paragraph := range paragraphBreak.Split(text, -1) {
		b.WriteString("<p>" + strings.ReplaceAll(escapeHTML(paragraph), "\n", "<br>") + "</p>")
	}
	return b.String()
}

var (
	paragraphBreak = regexp.MustCompile(`\n[ \t]*\n\s*`)

	// Where quoted material begins, in both body formats PrepareReply writes.
	// Mirrors findQuoteStart in composerSignature.ts.
	htmlCitation = regexp.MustCompile(`(?i)wrote:\s*(<br[^>]*>)?\s*</p>`)
	textQuote    = regexp.MustCompile(`(?m)^(On .* wrote:[ \t]*$|---------- Forwarded message ----------)`)
)

const forwardedMarker = "---------- Forwarded message ----------"

// quotedHTML returns the quoted original at the end of a draft, or "".
func quotedHTML(body string) string {
	start := -1
	consider := func(index int) {
		if index > -1 && (start == -1 || index < start) {
			start = index
		}
	}
	if match := htmlCitation.FindStringIndex(body); match != nil {
		consider(strings.LastIndex(body[:match[0]], "<p"))
	}
	if index := strings.Index(body, forwardedMarker); index > -1 {
		consider(strings.LastIndex(body[:index], "<p"))
	}
	consider(strings.Index(body, "<blockquote"))
	if start == -1 {
		return ""
	}
	return body[start:]
}

// setAgentBody replaces the written text of a draft and keeps the quote.
func setAgentBody(msg *smtp.ComposeMessage, text string) {
	quoteHTML, quoteText := quotedHTML(msg.HTMLBody), ""
	if match := textQuote.FindStringIndex(msg.TextBody); match != nil {
		quoteText = msg.TextBody[match[0]:]
	}
	if quoteText == "" && quoteHTML != "" {
		quoteText = email.ExtractPlainTextFromHTML(quoteHTML)
	}

	msg.HTMLBody = agentTextToHTML(text)
	msg.TextBody = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if quoteHTML != "" {
		msg.HTMLBody += "<p></p>" + quoteHTML
		msg.TextBody += "\n\n" + quoteText
	}
}

// saveAgentDraft stores a draft the way the composer does and waits a moment
// for the upload. One draft at a time: agents save faster than any user, and
// overlapping syncs of the Drafts folder cancel each other.
func (a *App) saveAgentDraft(ctx context.Context, accountID string, msg *smtp.ComposeMessage, existingID string) (any, error) {
	a.agentDraftMu.Lock()
	defer a.agentDraftMu.Unlock()

	saved, err := a.SaveDraft(accountID, *msg, existingID)
	if err != nil {
		return nil, fmt.Errorf("failed to save draft: %w", err)
	}
	out := agentDraftResult{
		DraftID: saved.Draft.ID,
		From:    agentAddress(msg.From.Name, msg.From.Address),
		To:      agentAddresses(msg.To),
		Cc:      agentAddresses(msg.Cc),
		Bcc:     agentAddresses(msg.Bcc),
		Subject: msg.Subject,
	}
	for _, att := range msg.Attachments {
		if !att.Inline {
			out.Attachments = append(out.Attachments, att.Filename)
		}
	}

	a.waitForDraftSync(ctx, saved.Draft.ID)
	current, err := a.draftStore.Get(saved.Draft.ID)
	out.OnServer = err == nil && current != nil && current.SyncStatus == draft.SyncStatusSynced
	if out.OnServer {
		a.refreshAgentDraft(ctx, current)
	}
	if !out.OnServer {
		out.Note = "The draft is saved in Aerion but not on the mail server yet. Aerion keeps trying; do not create it again."
	}
	return out, nil
}

func (a *App) waitForDraftSync(ctx context.Context, draftID string) {
	a.syncMu.Lock()
	done := a.draftSyncDone[draftID]
	a.syncMu.Unlock()
	if done == nil {
		return // already finished
	}
	timeout := time.NewTimer(agentDraftSyncWait)
	defer timeout.Stop()
	select {
	case <-done:
	case <-timeout.C:
	case <-ctx.Done():
	}
}

// refreshAgentDraft makes sure the Drafts folder in Aerion shows the uploaded
// copy. The sync that follows a save is skipped when saves come in quick
// succession; the user would then open, and later save, the outdated version.
func (a *App) refreshAgentDraft(ctx context.Context, d *draft.Draft) {
	log := logging.WithComponent("app.agent")
	for range 3 {
		shown, err := a.messageStore.GetByUID(d.FolderID, d.IMAPUID)
		if err != nil {
			log.Warn().Err(err).Str("draftID", d.ID).Msg("Failed to look for uploaded draft")
			return
		}
		if shown != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(agentFolderSyncPause):
		}
		if err := a.SyncFolder(d.AccountID, d.FolderID); err != nil {
			log.Warn().Err(err).Str("draftID", d.ID).Msg("Failed to sync Drafts folder after agent draft")
		}
	}
}

func (a *App) agentCreateDraft(ctx context.Context, args agentDraftArgs) (any, error) {
	accountID, sender, err := a.agentSender(args.From)
	if err != nil {
		return nil, err
	}
	msg := &smtp.ComposeMessage{From: sender, Subject: cleanSubject(args.Subject)}
	if err := setAgentRecipients(msg, args.To, args.Cc, args.Bcc); err != nil {
		return nil, err
	}
	setAgentBody(msg, args.Body)
	return a.saveAgentDraft(ctx, accountID, msg, "")
}

func (a *App) agentCreateReplyDraft(ctx context.Context, args agentReplyArgs) (any, error) {
	mode := args.Mode
	switch mode {
	case "":
		mode = "reply"
	case "reply", "reply-all", "forward":
	default:
		return nil, errors.New("mode must be reply, reply-all or forward")
	}
	original, err := a.agentResolveMessage(args.MessageID)
	if err != nil {
		return nil, err
	}
	// PrepareReply would quote nothing, and the draft would be unencrypted.
	if original.SMIMEEncrypted || original.PGPEncrypted {
		return nil, errors.New("the message is encrypted; the user has to answer it in Aerion")
	}
	msg, err := a.PrepareReply(original.ID, mode)
	if err != nil {
		return nil, fmt.Errorf("failed to prepare reply: %w", err)
	}
	if err := setAgentRecipients(msg, args.To, args.Cc, nil); err != nil {
		return nil, err
	}
	setAgentBody(msg, args.Body)
	return a.saveAgentDraft(ctx, original.AccountID, msg, "")
}

func (a *App) agentUpdateDraft(ctx context.Context, args agentUpdateDraftArgs) (any, error) {
	existing, serverCopy, err := a.agentFindDraft(args.DraftID)
	if err != nil {
		return nil, err
	}
	msg := a.draftToComposeMessage(existing)
	msg.From, err = a.agentDraftSender(existing.AccountID, serverCopy)
	if err != nil {
		return nil, err
	}
	if msg.InReplyTo != "" && len(msg.References) == 0 {
		msg.References = []string{ensureAngleBrackets(msg.InReplyTo)}
	}
	if err := setAgentRecipients(msg, args.To, args.Cc, args.Bcc); err != nil {
		return nil, err
	}
	if args.Subject != nil {
		msg.Subject = cleanSubject(*args.Subject)
	}
	if args.Body != nil {
		setAgentBody(msg, *args.Body)
	}
	return a.saveAgentDraft(ctx, existing.AccountID, msg, existing.ID)
}

// agentFindDraft returns the local draft row for a draft ID or for a message
// in a drafts folder, with the synced copy if there is one. It refuses drafts
// that could not be saved again without losing something.
func (a *App) agentFindDraft(id string) (*draft.Draft, *message.Message, error) {
	existing, err := a.draftStore.Get(id)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get draft: %w", err)
	}
	if existing != nil {
		if existing.Encrypted || existing.PGPEncrypted {
			return nil, nil, errEncryptedDraft
		}
		var serverCopy *message.Message
		if existing.IMAPUID > 0 && existing.FolderID != "" {
			serverCopy, err = a.messageStore.GetByUID(existing.FolderID, existing.IMAPUID)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("failed to get draft from its folder: %w", err)
		}
		return existing, serverCopy, nil
	}

	// Loads the text first: linking a draft whose text is not downloaded yet
	// would replace the server copy with an empty one.
	msg, err := a.agentResolveMessage(id)
	if err != nil {
		return nil, nil, err
	}
	if msg.SMIMEEncrypted || msg.PGPEncrypted {
		return nil, nil, errEncryptedDraft
	}
	linked, err := a.draftStore.GetByIMAPUID(msg.FolderID, msg.UID)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get draft: %w", err)
	}
	if linked != nil {
		if linked.Encrypted || linked.PGPEncrypted {
			return nil, nil, errEncryptedDraft
		}
		return linked, msg, nil
	}
	if msg.HasAttachments {
		return nil, nil, errors.New("this draft was written in another program and has attachments that would be lost; the user has to change it there")
	}
	// A text fetched on demand does not record that the message is encrypted;
	// it is just empty then. Saving would replace it with an unencrypted one.
	if strings.TrimSpace(msg.BodyText+msg.BodyHTML) == "" {
		return nil, nil, errors.New("this draft has no readable text, it may be encrypted; the user has to change it in Aerion")
	}
	linked, err = a.draftOps.resolveDraftForEdit(msg.ID, a.loadServerDraft)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to open draft: %w", err)
	}
	if linked == nil {
		return nil, nil, errors.New("this message is not a draft")
	}
	return linked, msg, nil
}

var errEncryptedDraft = errors.New("the draft is encrypted; it can only be changed in Aerion")

// agentDraftSender keeps the sender of the synced copy, because the local
// draft row does not store it. Otherwise it is the account's default sender.
func (a *App) agentDraftSender(accountID string, serverCopy *message.Message) (smtp.Address, error) {
	identities, err := a.accountStore.GetIdentities(accountID)
	if err != nil {
		return smtp.Address{}, fmt.Errorf("failed to list sender addresses: %w", err)
	}
	if serverCopy != nil {
		for _, identity := range identities {
			if strings.EqualFold(identity.Email, serverCopy.FromEmail) {
				return smtp.Address{Name: identity.Name, Address: identity.Email}, nil
			}
		}
	}
	if identity := defaultIdentity(identities); identity != nil {
		return smtp.Address{Name: identity.Name, Address: identity.Email}, nil
	}
	return smtp.Address{}, errors.New("the account has no sender address")
}

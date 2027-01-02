package app

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/hkdb/aerion/internal/account"
	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
	"github.com/hkdb/aerion/internal/draft"
	"github.com/hkdb/aerion/internal/email"
	"github.com/hkdb/aerion/internal/logging"
	"github.com/hkdb/aerion/internal/message"
	"github.com/hkdb/aerion/internal/smtp"
)

// draftUploadWait is how long saving waits for the upload, so the extension
// learns whether the draft reached the server.
const draftUploadWait = 20 * time.Second

// draftFolderSyncPause outlasts the debounce in SyncFolder, which silently
// skips a sync requested within 500 ms of the previous one.
const draftFolderSyncPause = 600 * time.Millisecond

var errEncryptedDraft = errors.New("the draft is encrypted; it can only be changed in Aerion")

// draftsCoreImpl is the host implementation of coreapi.Drafts. It saves drafts
// through the same code as the composer.
type draftsCoreImpl struct {
	app *App
}

var _ coreapi.Drafts = draftsCoreImpl{}

func toSMTPAddresses(addrs []coreapi.Address) []smtp.Address {
	out := make([]smtp.Address, 0, len(addrs))
	for _, addr := range addrs {
		out = append(out, smtp.Address{Name: addr.Name, Address: addr.Email})
	}
	return out
}

func fromSMTPAddresses(addrs []smtp.Address) []coreapi.Address {
	out := make([]coreapi.Address, 0, len(addrs))
	for _, addr := range addrs {
		out = append(out, coreapi.Address{Name: addr.Name, Email: addr.Address})
	}
	return out
}

// setDraftRecipients replaces the recipient lists that were given (not nil).
func setDraftRecipients(msg *smtp.ComposeMessage, to, cc, bcc []coreapi.Address) {
	if to != nil {
		msg.To = toSMTPAddresses(to)
	}
	if cc != nil {
		msg.Cc = toSMTPAddresses(cc)
	}
	if bcc != nil {
		msg.Bcc = toSMTPAddresses(bcc)
	}
}

func describeDraft(id, accountID string, msg *smtp.ComposeMessage) *coreapi.Draft {
	out := &coreapi.Draft{
		ID:        id,
		AccountID: accountID,
		From:      coreapi.Address{Name: msg.From.Name, Email: msg.From.Address},
		To:        fromSMTPAddresses(msg.To),
		Cc:        fromSMTPAddresses(msg.Cc),
		Bcc:       fromSMTPAddresses(msg.Bcc),
		Subject:   msg.Subject,

		AttachmentsIncomplete: msg.AttachmentsIncomplete,
		MissingAttachments:    msg.MissingAttachments,
	}
	for _, att := range msg.Attachments {
		if !att.Inline {
			out.Attachments = append(out.Attachments, att.Filename)
		}
	}
	return out
}

// cleanSubject keeps line breaks, which would end the header, out of a subject.
func cleanSubject(subject string) string {
	return strings.Join(strings.Fields(subject), " ")
}

// draftTextToHTML turns plain text into the paragraphs the composer works
// with: a blank line starts a paragraph, a single line break stays one.
func draftTextToHTML(text string) string {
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

// setDraftBody replaces the written text of a draft and keeps the quote.
func setDraftBody(msg *smtp.ComposeMessage, text string) {
	quoteHTML, quoteText := quotedHTML(msg.HTMLBody), ""
	if match := textQuote.FindStringIndex(msg.TextBody); match != nil {
		quoteText = msg.TextBody[match[0]:]
	}
	if quoteText == "" && quoteHTML != "" {
		quoteText = email.ExtractPlainTextFromHTML(quoteHTML)
	}

	msg.HTMLBody = draftTextToHTML(text)
	msg.TextBody = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if quoteHTML != "" {
		msg.HTMLBody += "<p></p>" + quoteHTML
		msg.TextBody += "\n\n" + quoteText
	}
}

// saveDraft stores a draft the way the composer does and waits a moment for
// the upload. One draft at a time: programs save faster than any user, and
// overlapping syncs of the Drafts folder cancel each other.
func (d draftsCoreImpl) saveDraft(ctx context.Context, accountID string, msg *smtp.ComposeMessage, existingID string) (*coreapi.Draft, error) {
	a := d.app
	a.coreapiDraftMu.Lock()
	defer a.coreapiDraftMu.Unlock()

	saved, err := a.SaveDraft(accountID, *msg, existingID)
	if err != nil {
		return nil, fmt.Errorf("failed to save draft: %w", err)
	}
	out := describeDraft(saved.Draft.ID, accountID, msg)

	a.waitForDraftSync(ctx, saved.Draft.ID)
	current, err := a.draftStore.Get(saved.Draft.ID)
	out.OnServer = err == nil && current != nil && current.SyncStatus == draft.SyncStatusSynced
	if out.OnServer {
		a.refreshUploadedDraft(ctx, current)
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
	timeout := time.NewTimer(draftUploadWait)
	defer timeout.Stop()
	select {
	case <-done:
	case <-timeout.C:
	case <-ctx.Done():
	}
}

// refreshUploadedDraft makes sure the Drafts folder in Aerion shows the uploaded
// copy. The sync that follows a save is skipped when saves come in quick
// succession; the user would then open, and later save, the outdated version.
func (a *App) refreshUploadedDraft(ctx context.Context, d *draft.Draft) {
	log := logging.WithComponent("app.coreapi")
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
		case <-time.After(draftFolderSyncPause):
		}
		if err := a.SyncFolder(d.AccountID, d.FolderID); err != nil {
			log.Warn().Err(err).Str("draftID", d.ID).Msg("Failed to sync Drafts folder after saving a draft")
		}
	}
}

// GetDraft implements coreapi.Drafts.
func (d draftsCoreImpl) GetDraft(id string) (*coreapi.Draft, error) {
	existing, err := d.app.draftStore.Get(id)
	if err != nil {
		return nil, fmt.Errorf("failed to get draft: %w", err)
	}
	if existing == nil {
		return nil, nil
	}
	if existing.Encrypted || existing.PGPEncrypted {
		return &coreapi.Draft{ID: existing.ID, AccountID: existing.AccountID}, nil
	}
	msg, err := d.app.draftOps.toComposeMessage(existing)
	if err != nil {
		return nil, err
	}
	out := describeDraft(existing.ID, existing.AccountID, msg)
	out.OnServer = existing.SyncStatus == draft.SyncStatusSynced
	return out, nil
}

// composeSender returns the sender address "from" of an account, or its default
// one if from is empty or, with fallback, not a sender address.
func (a *App) composeSender(accountID, from string, fallback bool) (smtp.Address, error) {
	acc, err := a.accountStore.Get(accountID)
	if err != nil {
		return smtp.Address{}, fmt.Errorf("failed to get account: %w", err)
	}
	if acc == nil {
		return smtp.Address{}, coreapi.ErrAccountNotFound
	}
	identities, err := a.senderIdentities(acc)
	if err != nil {
		return smtp.Address{}, err
	}
	sender := findIdentity(identities, from)
	if sender == nil && (from == "" || fallback) {
		sender = defaultIdentity(identities)
	}
	if sender == nil {
		return smtp.Address{}, fmt.Errorf("%s is not a sender address of this account", from)
	}
	return smtp.Address{Name: sender.Name, Address: sender.Email}, nil
}

func findIdentity(identities []*account.Identity, address string) *account.Identity {
	for _, identity := range identities {
		if strings.EqualFold(identity.Email, address) {
			return identity
		}
	}
	return nil
}

// CreateDraft implements coreapi.Drafts.
func (d draftsCoreImpl) CreateDraft(ctx context.Context, req coreapi.DraftRequest) (*coreapi.Draft, error) {
	sender, err := d.app.composeSender(req.AccountID, req.From, false)
	if err != nil {
		return nil, err
	}
	msg := &smtp.ComposeMessage{From: sender, Subject: cleanSubject(req.Subject)}
	setDraftRecipients(msg, req.To, req.Cc, req.Bcc)
	setDraftBody(msg, req.BodyText)
	return d.saveDraft(ctx, req.AccountID, msg, "")
}

// CreateReply implements coreapi.Drafts.
func (d draftsCoreImpl) CreateReply(ctx context.Context, req coreapi.ReplyRequest) (*coreapi.Draft, error) {
	switch req.Mode {
	case coreapi.ReplyModeReply, coreapi.ReplyModeReplyAll, coreapi.ReplyModeForward:
	default:
		return nil, fmt.Errorf("unknown reply mode %q", req.Mode)
	}
	original, err := d.app.loadMessage(req.MessageID)
	if err != nil {
		return nil, err
	}
	if original == nil {
		return nil, errUnknownMessage
	}
	// PrepareReply would quote the decrypted text, which agents do not get to see.
	if original.SMIMEEncrypted || original.PGPEncrypted {
		return nil, errors.New("the message is encrypted; the user has to answer it in Aerion")
	}
	msg, err := d.app.PrepareReply(original.ID, string(req.Mode))
	if err != nil {
		return nil, fmt.Errorf("failed to prepare reply: %w", err)
	}
	setDraftRecipients(msg, req.To, req.Cc, nil)
	setDraftBody(msg, req.BodyText)
	return d.saveDraft(ctx, original.AccountID, msg, "")
}

// UpdateDraft implements coreapi.Drafts.
func (d draftsCoreImpl) UpdateDraft(ctx context.Context, id string, change coreapi.DraftChange) (*coreapi.Draft, error) {
	existing, serverCopy, err := d.app.findDraftToChange(id)
	if err != nil {
		return nil, err
	}
	msg, err := d.app.draftOps.toComposeMessage(existing)
	if err != nil {
		return nil, err
	}
	// The local draft row does not store the sender, but the synced copy does.
	sender := ""
	if serverCopy != nil {
		sender = serverCopy.FromEmail
	}
	msg.From, err = d.app.composeSender(existing.AccountID, sender, true)
	if err != nil {
		return nil, err
	}
	if msg.InReplyTo != "" && len(msg.References) == 0 {
		msg.References = []string{ensureAngleBrackets(msg.InReplyTo)}
	}
	setDraftRecipients(msg, change.To, change.Cc, change.Bcc)
	if change.Subject != nil {
		msg.Subject = cleanSubject(*change.Subject)
	}
	if change.BodyText != nil {
		setDraftBody(msg, *change.BodyText)
	}
	return d.saveDraft(ctx, existing.AccountID, msg, existing.ID)
}

// findDraftToChange returns the local draft row for a draft ID or for a message
// in a drafts folder, with the synced copy if there is one. It refuses drafts
// that could not be saved again without losing something.
func (a *App) findDraftToChange(id string) (*draft.Draft, *message.Message, error) {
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
	msg, err := a.loadMessage(id)
	if err != nil {
		return nil, nil, err
	}
	if msg == nil {
		return nil, nil, errUnknownMessage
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

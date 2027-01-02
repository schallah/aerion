package backend

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"

	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
)

// Pointers and nil slices tell "left out" from "emptied on purpose".
type draftArgs struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	Cc      []string `json:"cc"`
	Bcc     []string `json:"bcc"`
	Subject string   `json:"subject"`
	Body    string   `json:"body"`
}

type replyArgs struct {
	MessageID string   `json:"message_id"`
	Mode      string   `json:"mode"`
	To        []string `json:"to"`
	Cc        []string `json:"cc"`
	Body      string   `json:"body"`
}

type updateDraftArgs struct {
	DraftID string   `json:"draft_id"`
	To      []string `json:"to"`
	Cc      []string `json:"cc"`
	Bcc     []string `json:"bcc"`
	Subject *string  `json:"subject"`
	Body    *string  `json:"body"`
}

type draftResult struct {
	DraftID     string   `json:"draft_id"`
	From        string   `json:"from"`
	To          []string `json:"to"`
	Cc          []string `json:"cc,omitempty"`
	Bcc         []string `json:"bcc,omitempty"`
	Subject     string   `json:"subject"`
	Attachments []string `json:"attachments,omitempty"`
	Missing     []string `json:"missing_attachments,omitempty"`
	OnServer    bool     `json:"on_server"`
	Note        string   `json:"note,omitempty"`
}

func toDraftResult(d *coreapi.Draft, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	out := draftResult{
		DraftID:     d.ID,
		From:        formatAddress(d.From),
		To:          formatAddresses(d.To),
		Cc:          formatAddresses(d.Cc),
		Bcc:         formatAddresses(d.Bcc),
		Subject:     d.Subject,
		Attachments: d.Attachments,
		Missing:     d.MissingAttachments,
		OnServer:    d.OnServer,
	}
	var notes []string
	if d.AttachmentsIncomplete {
		notes = append(notes, "Not all attachments of the original message could be loaded, so the draft lacks them. Tell the user: Aerion does not show this when the draft is opened.")
	}
	if !d.OnServer {
		notes = append(notes, "The draft is saved in Aerion but not on the mail server yet. Aerion keeps trying; do not create it again.")
	}
	out.Note = strings.Join(notes, " ")
	return out, nil
}

// sender finds the account and address for a From address. Without one the
// choice must be unambiguous.
func (m *mailbox) sender(from string) (accountID, address string, err error) {
	wanted := ""
	if strings.TrimSpace(from) != "" {
		parsed, parseErr := mail.ParseAddress(from)
		if parseErr != nil {
			return "", "", fmt.Errorf("invalid from address %q", from)
		}
		wanted = parsed.Address
	}

	// Receive-only accounts cannot be a sender; the composer hides them too.
	var sending []coreapi.MailAccount
	for _, acc := range m.accounts {
		if !acc.ReceiveOnly {
			sending = append(sending, acc)
		}
	}
	if len(sending) == 0 {
		return "", "", errors.New("no account available to agents can send mail")
	}
	if wanted == "" && len(sending) > 1 {
		return "", "", errors.New("from is needed because there is more than one account; see list_accounts")
	}
	if wanted == "" {
		return sending[0].ID, "", nil
	}
	for _, acc := range sending {
		for _, s := range acc.Senders {
			if strings.EqualFold(s.Email, wanted) {
				return acc.ID, s.Email, nil
			}
		}
	}
	return "", "", fmt.Errorf("%s is not one of the user's sender addresses; see list_accounts", wanted)
}

// parseAddresses keeps nil, which means the field was left out.
func parseAddresses(field string, values []string) ([]coreapi.Address, error) {
	if values == nil {
		return nil, nil
	}
	out := make([]coreapi.Address, 0, len(values))
	for _, value := range values {
		parsed, err := mail.ParseAddress(value)
		if err != nil {
			return nil, fmt.Errorf("invalid address in %s: %q", field, value)
		}
		out = append(out, coreapi.Address{Name: parsed.Name, Email: parsed.Address})
	}
	return out, nil
}

func parseRecipients(to, cc, bcc []string) (toOut, ccOut, bccOut []coreapi.Address, err error) {
	toOut, toErr := parseAddresses("to", to)
	ccOut, ccErr := parseAddresses("cc", cc)
	bccOut, bccErr := parseAddresses("bcc", bcc)
	return toOut, ccOut, bccOut, errors.Join(toErr, ccErr, bccErr)
}

func (m *mailbox) createDraft(ctx context.Context, args draftArgs) (any, error) {
	accountID, from, err := m.sender(args.From)
	if err != nil {
		return nil, err
	}
	to, cc, bcc, err := parseRecipients(args.To, args.Cc, args.Bcc)
	if err != nil {
		return nil, err
	}
	return toDraftResult(m.core.Drafts().CreateDraft(ctx, coreapi.DraftRequest{
		AccountID: accountID, From: from, To: to, Cc: cc, Bcc: bcc, Subject: args.Subject, BodyText: args.Body,
	}))
}

func (m *mailbox) createReplyDraft(ctx context.Context, args replyArgs) (any, error) {
	mode := coreapi.ReplyMode(args.Mode)
	switch mode {
	case "":
		mode = coreapi.ReplyModeReply
	case coreapi.ReplyModeReply, coreapi.ReplyModeReplyAll, coreapi.ReplyModeForward:
	default:
		return nil, errors.New("mode must be reply, reply-all or forward")
	}
	to, cc, _, err := parseRecipients(args.To, args.Cc, nil)
	if err != nil {
		return nil, err
	}
	original, err := m.message(args.MessageID)
	if err != nil {
		return nil, err
	}
	return toDraftResult(m.core.Drafts().CreateReply(ctx, coreapi.ReplyRequest{
		MessageID: original.ID, Mode: mode, To: to, Cc: cc, BodyText: args.Body,
	}))
}

func (m *mailbox) updateDraft(ctx context.Context, args updateDraftArgs) (any, error) {
	id, err := m.draftID(args.DraftID)
	if err != nil {
		return nil, err
	}
	to, cc, bcc, err := parseRecipients(args.To, args.Cc, args.Bcc)
	if err != nil {
		return nil, err
	}
	return toDraftResult(m.core.Drafts().UpdateDraft(ctx, id, coreapi.DraftChange{
		To: to, Cc: cc, Bcc: bcc, Subject: args.Subject, BodyText: args.Body,
	}))
}

// draftID accepts a draft or a message in a drafts folder, both of an allowed
// account.
func (m *mailbox) draftID(id string) (string, error) {
	existing, err := m.core.Drafts().GetDraft(id)
	if err != nil {
		return "", err
	}
	if existing != nil && m.allowed(existing.AccountID) {
		return existing.ID, nil
	}
	if existing != nil {
		return "", errUnknownMessage
	}
	msg, err := m.message(id)
	if err != nil {
		return "", err
	}
	return msg.ID, nil
}

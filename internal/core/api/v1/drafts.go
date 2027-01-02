package v1

import "context"

// ReplyMode selects what Drafts.CreateReply prepares.
type ReplyMode string

const (
	ReplyModeReply    ReplyMode = "reply"
	ReplyModeReplyAll ReplyMode = "reply-all"
	ReplyModeForward  ReplyMode = "forward"
)

// Draft describes a saved draft.
type Draft struct {
	ID          string    `json:"id"`
	AccountID   string    `json:"accountId"`
	From        Address   `json:"from"`
	To          []Address `json:"to"`
	Cc          []Address `json:"cc"`
	Bcc         []Address `json:"bcc"`
	Subject     string    `json:"subject"`
	Attachments []string  `json:"attachments,omitempty"` // filenames
	OnServer    bool      `json:"onServer"`              // uploaded; otherwise Aerion keeps trying

	// Set by CreateReply when attachments of a forwarded message could not be
	// loaded and are not in the draft. MissingAttachments has the known filenames.
	AttachmentsIncomplete bool     `json:"attachmentsIncomplete,omitempty"`
	MissingAttachments    []string `json:"missingAttachments,omitempty"`
}

// DraftRequest is the input to Drafts.CreateDraft.
type DraftRequest struct {
	AccountID string    `json:"accountId"`
	From      string    `json:"from,omitempty"` // one of the account's senders; empty = its default
	To        []Address `json:"to,omitempty"`
	Cc        []Address `json:"cc,omitempty"`
	Bcc       []Address `json:"bcc,omitempty"`
	Subject   string    `json:"subject,omitempty"`
	BodyText  string    `json:"bodyText,omitempty"` // plain text, a blank line starts a paragraph
}

// ReplyRequest is the input to Drafts.CreateReply.
type ReplyRequest struct {
	MessageID string    `json:"messageId"`
	Mode      ReplyMode `json:"mode"`
	To        []Address `json:"to,omitempty"` // nil = as in the composer
	Cc        []Address `json:"cc,omitempty"` // nil = as in the composer
	BodyText  string    `json:"bodyText,omitempty"`
}

// DraftChange is the input to Drafts.UpdateDraft. Nil fields stay as they are.
type DraftChange struct {
	To       []Address `json:"to,omitempty"`
	Cc       []Address `json:"cc,omitempty"`
	Bcc      []Address `json:"bcc,omitempty"`
	Subject  *string   `json:"subject,omitempty"`
	BodyText *string   `json:"bodyText,omitempty"`
}

// Drafts writes drafts the way the composer does, without opening it. The user
// reviews and sends them; there is no way to send from here. Saving waits a
// moment for the upload, so callers learn whether the draft reached the server.
type Drafts interface {
	// GetDraft returns a draft by the ID the other methods gave out, or nil.
	GetDraft(id string) (*Draft, error)
	CreateDraft(ctx context.Context, req DraftRequest) (*Draft, error)
	// CreateReply fills in sender, recipients, subject and the quoted original.
	CreateReply(ctx context.Context, req ReplyRequest) (*Draft, error)
	// UpdateDraft takes the ID of a draft or of a message in a drafts folder.
	// A new body keeps the quoted original. Drafts that could not be saved
	// again without losing something (encrypted ones, for example) are refused.
	UpdateDraft(ctx context.Context, id string, change DraftChange) (*Draft, error)
}

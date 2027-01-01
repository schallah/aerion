package v1

import "context"

// MailEventType identifies a kind of mail event extensions can subscribe to.
type MailEventType string

const (
	MailEventNew          MailEventType = "new"           // new message arrived
	MailEventFlagsChanged MailEventType = "flags-changed" // flags updated
	MailEventExpunge      MailEventType = "expunge"       // message removed
	MailEventMoved        MailEventType = "moved"         // message moved between folders
)

// MailEvent is delivered to subscribers of Mail.SubscribeToMailEvents.
type MailEvent struct {
	Type      MailEventType `json:"type"`
	AccountID string        `json:"accountId"`
	FolderID  string        `json:"folderId"`
	MessageID string        `json:"messageId,omitempty"` // Aerion DB id when known
	UID       uint32        `json:"uid,omitempty"`       // IMAP UID when known
}

// Mail is the read/mutate/subscribe surface for accounts, folders and messages.
//
// Nothing here can send mail or delete it permanently.
type Mail interface {
	// Read
	ListAccounts() ([]MailAccount, error) // enabled accounts only
	ListMessages(filter MessageFilter) ([]Message, error)
	GetMessage(id string, includeBody bool) (*Message, error) // nil when unknown
	ListFolders(accountID string) ([]Folder, error)
	GetFolder(id string) (*Folder, error) // nil when unknown
	GetSpecialFolder(accountID string, kind FolderKind) (*Folder, error)

	// Conversations, newest first.
	ListConversations(filter ConversationFilter) ([]Conversation, error)
	SearchConversations(ctx context.Context, search ConversationSearch) (*ConversationSearchResult, error)
	// ListThread returns the messages of the conversation a message belongs
	// to, oldest first, without bodies.
	ListThread(messageID string) ([]Message, error)

	// LoadMessage returns a message with its text, downloading the text if it
	// is not stored yet. BodyText is filled from the HTML part when there is no
	// plain one. Encrypted messages come without any text. nil when unknown.
	LoadMessage(id string) (*Message, error)
	// LoadServerMessage does the same for a message a server search found,
	// storing it locally first if needed.
	LoadServerMessage(folderID string, uid uint32) (*Message, error)

	// ListAttachments describes the attachments without their content.
	ListAttachments(messageID string) ([]Attachment, error)
	// ReadAttachment downloads the content of an attachment. When several have
	// the same name it is the first one. Refused for encrypted messages.
	ReadAttachment(ctx context.Context, messageID, filename string) ([]byte, error)

	// Mutate — all paths reuse the existing UI-action pipeline so undo/sync/events
	// fire identically to a user action. They take several messages at a time
	// because one call is one server operation and one undo step.
	MoveMessages(ids []string, destFolderID string) error
	ArchiveMessages(ids []string) error
	TrashMessages(ids []string) error
	SetFlags(ids []string, change FlagChange) error
	AppendMessage(accountID string, folderID string, raw []byte, flags Flags) error

	// Events — extension receives events on the returned channel until cancel is called.
	SubscribeToMailEvents(types []MailEventType) (ch <-chan MailEvent, cancel Unsubscribe, err error)
}

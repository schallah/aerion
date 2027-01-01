package v1

import "time"

// Address represents an email participant.
type Address struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// Attachment represents file content attached to a message or compose request.
// Either Data or Path must be set; Data takes precedence when both are present.
type Attachment struct {
	Filename  string `json:"filename"`
	MIMEType  string `json:"mimeType"`
	Size      int64  `json:"size"`
	Data      []byte `json:"data,omitempty"`
	Path      string `json:"path,omitempty"`
	IsInline  bool   `json:"isInline,omitempty"`
	ContentID string `json:"contentId,omitempty"`
	Dangerous bool   `json:"dangerous,omitempty"` // the file type can run programs
}

// MessageRef identifies a message in storage. Used by ComposeRequest for replies.
type MessageRef struct {
	AccountID string `json:"accountId"`
	FolderID  string `json:"folderId"`
	MessageID string `json:"messageId"` // Aerion DB id (not RFC 5322 Message-ID)
}

// Flags is the set of standard IMAP flag states for a message.
type Flags struct {
	Seen      bool `json:"seen"`
	Flagged   bool `json:"flagged"`
	Answered  bool `json:"answered"`
	Draft     bool `json:"draft"`
	Deleted   bool `json:"deleted"`
	Forwarded bool `json:"forwarded"`
}

// FlagChange is the input to Mail.SetFlags. Nil fields stay as they are.
type FlagChange struct {
	Seen    *bool `json:"seen,omitempty"`
	Flagged *bool `json:"flagged,omitempty"`
}

// MailAccount is the API-surface representation of a mail account. It carries
// no server settings and no credentials.
type MailAccount struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Email       string       `json:"email"`
	Senders     []MailSender `json:"senders"`
	ReceiveOnly bool         `json:"receiveOnly"`
}

// MailSender is an address the user sends from.
type MailSender struct {
	Address
	IsDefault bool `json:"isDefault"`
}

// FolderKind classifies special folders by purpose.
type FolderKind string

const (
	FolderKindInbox   FolderKind = "inbox"
	FolderKindSent    FolderKind = "sent"
	FolderKindDrafts  FolderKind = "drafts"
	FolderKindTrash   FolderKind = "trash"
	FolderKindArchive FolderKind = "archive"
	FolderKindSpam    FolderKind = "spam"
	FolderKindAll     FolderKind = "all"
	FolderKindStarred FolderKind = "starred"
)

// Message is the API-surface representation of an email message. It mirrors
// internal/message.Message but is decoupled from core's storage shape so core
// can evolve without breaking the extension API.
type Message struct {
	ID             string    `json:"id"`
	AccountID      string    `json:"accountId"`
	FolderID       string    `json:"folderId"`
	UID            uint32    `json:"uid"`
	MessageID      string    `json:"messageId"` // RFC 5322 Message-ID
	InReplyTo      string    `json:"inReplyTo"`
	References     []string  `json:"references"`
	ThreadID       string    `json:"threadId"`
	Subject        string    `json:"subject"`
	From           Address   `json:"from"`
	To             []Address `json:"to"`
	Cc             []Address `json:"cc"`
	Bcc            []Address `json:"bcc"`
	ReplyTo        string    `json:"replyTo"`
	Date           time.Time `json:"date"`
	BodyHTML       string    `json:"bodyHtml,omitempty"`
	BodyText       string    `json:"bodyText,omitempty"`
	Snippet        string    `json:"snippet"`
	Flags          Flags     `json:"flags"`
	Size           int       `json:"size"`
	HasAttachments bool      `json:"hasAttachments"`
	Encrypted      bool      `json:"encrypted"` // S/MIME or PGP
}

// Conversation is a list entry for messages that belong together.
type Conversation struct {
	Subject        string    `json:"subject"`
	Snippet        string    `json:"snippet"`
	Participants   []Address `json:"participants"`
	LatestDate     time.Time `json:"latestDate"`
	MessageCount   int       `json:"messageCount"`
	UnreadCount    int       `json:"unreadCount"`
	Flagged        bool      `json:"flagged"`
	HasAttachments bool      `json:"hasAttachments"`
	AccountID      string    `json:"accountId"`
	AccountName    string    `json:"accountName"`
	FolderID       string    `json:"folderId"`
	FolderName     string    `json:"folderName"`
	MessageIDs     []string  `json:"messageIds"`
	// ServerUID is set instead of MessageIDs when a server search found a
	// message that is not stored locally. Load it with Mail.LoadServerMessage.
	ServerUID uint32 `json:"serverUid,omitempty"`
}

// Folder is the API-surface representation of a mail folder.
type Folder struct {
	ID          string     `json:"id"`
	AccountID   string     `json:"accountId"`
	Name        string     `json:"name"`
	Path        string     `json:"path"`
	Kind        FolderKind `json:"kind"`
	ParentID    string     `json:"parentId,omitempty"`
	Subscribed  bool       `json:"subscribed"`
	TotalCount  int        `json:"totalCount"`
	UnreadCount int        `json:"unreadCount"`
}

// MessageFilter is the input to Mail.ListMessages. Zero-valued fields are
// not applied as filters.
type MessageFilter struct {
	AccountID string    `json:"accountId,omitempty"`
	FolderID  string    `json:"folderId,omitempty"`
	Unread    *bool     `json:"unread,omitempty"`
	Starred   *bool     `json:"starred,omitempty"`
	From      string    `json:"from,omitempty"`
	Since     time.Time `json:"since,omitempty"`
	Limit     int       `json:"limit,omitempty"`
	Offset    int       `json:"offset,omitempty"`
}

// ConversationKind narrows Mail.ListConversations.
type ConversationKind string

const (
	ConversationAll            ConversationKind = ""
	ConversationUnread         ConversationKind = "unread"
	ConversationStarred        ConversationKind = "starred"
	ConversationHasAttachments ConversationKind = "attachments"
)

// ConversationFilter is the input to Mail.ListConversations: either one folder
// or the inboxes of the given accounts. Without both nothing is listed, so that
// a caller who restricts accounts cannot get all of them by accident.
type ConversationFilter struct {
	FolderID   string           `json:"folderId,omitempty"`
	AccountIDs []string         `json:"accountIds,omitempty"`
	Kind       ConversationKind `json:"kind,omitempty"`
	Limit      int              `json:"limit"`
	Offset     int              `json:"offset,omitempty"`
}

// ConversationSearch is the input to Mail.SearchConversations: one folder or
// all folders of the given accounts. Without both nothing is found.
type ConversationSearch struct {
	Query      string   `json:"query"`
	FolderID   string   `json:"folderId,omitempty"`
	AccountIDs []string `json:"accountIds,omitempty"`
	// OnServer asks the mail servers instead of the local index. That is
	// slower, finds mail that is not synced, and ignores Offset.
	OnServer bool `json:"onServer,omitempty"`
	Limit    int  `json:"limit"`
	Offset   int  `json:"offset,omitempty"`
}

// ConversationSearchResult tells what was found and what may be missing.
type ConversationSearchResult struct {
	Conversations []Conversation `json:"conversations"`
	More          bool           `json:"more"`                    // there may be further results
	Indexing      bool           `json:"indexing"`                // the local index is not complete yet
	FailedFolders []string       `json:"failedFolders,omitempty"` // could not be searched on the server
}

// Contact is the API-surface representation of a contact. As of Phase 2b.2.a
// it carries the full multi-field shape from the unified contact_records
// schema. Single-value fields (Org/Title/Note/Bday/Nickname) are surfaced
// directly; multi-value fields are slices of small sub-types.
//
// Empty/zero-valued sub-fields are omitted from JSON so the frontend can
// cleanly hide UI sections that have no data.
type Contact struct {
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	Emails     []string         `json:"emails"`
	EmailItems []ContactEmail   `json:"emailItems,omitempty"` // richer per-email metadata (type, isPrimary)
	Phones     []ContactPhone   `json:"phones,omitempty"`
	Addresses  []ContactAddress `json:"addresses,omitempty"`
	URLs       []ContactURL     `json:"urls,omitempty"`
	IMPPs      []ContactIMPP    `json:"impps,omitempty"`
	Org        string           `json:"org,omitempty"`
	Title      string           `json:"title,omitempty"`
	Note       string           `json:"note,omitempty"`
	Bday       string           `json:"bday,omitempty"`
	Nickname   string           `json:"nickname,omitempty"`
	Categories []string         `json:"categories,omitempty"`
	// Photo fields (Phase 2b.2.b.2). Flat-scalar pattern matching Org/Title/Note.
	// At most one of {PhotoData + PhotoMediaType} OR PhotoURL is populated:
	//   - PhotoData (base64) + PhotoMediaType (e.g. "image/jpeg") = inline embed
	//   - PhotoURL = vCard URL-ref (PHOTO;VALUE=URI). Avatar falls back to initials
	//     in this phase; fetching is its own track.
	PhotoData      string    `json:"photoData,omitempty"`
	PhotoMediaType string    `json:"photoMediaType,omitempty"`
	PhotoURL       string    `json:"photoUrl,omitempty"`
	SourceID       string    `json:"sourceId,omitempty"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// ContactEmail is one email on a Contact, with its TYPE and primary flag.
type ContactEmail struct {
	Email     string `json:"email"`
	Type      string `json:"type,omitempty"`
	IsPrimary bool   `json:"isPrimary,omitempty"`
}

// ContactPhone is one phone number on a Contact.
type ContactPhone struct {
	Number    string `json:"number"`
	Type      string `json:"type,omitempty"`
	IsPrimary bool   `json:"isPrimary,omitempty"`
}

// ContactAddress is a structured postal address.
type ContactAddress struct {
	Type     string `json:"type,omitempty"`
	Street   string `json:"street,omitempty"`
	City     string `json:"city,omitempty"`
	Region   string `json:"region,omitempty"`
	Postcode string `json:"postcode,omitempty"`
	Country  string `json:"country,omitempty"`
}

// ContactURL is a URL associated with a Contact.
type ContactURL struct {
	URL  string `json:"url"`
	Type string `json:"type,omitempty"`
}

// ContactIMPP is an instant-messaging handle on a Contact.
type ContactIMPP struct {
	Handle string `json:"handle"`
	Type   string `json:"type,omitempty"`
}

// ContactFilter is the input to Contacts.ListContacts.
//
// SourceID accepts these values (in addition to the empty-string default
// which merges all sources):
//   - "local"            → all local contacts (both manual and collected)
//   - "local:manual"     → only user-added local contacts
//   - "local:collected"  → only auto-collected (from sent-mail) local contacts
//   - <CardDAV UUID>     → a specific CardDAV source
type ContactFilter struct {
	Query    string `json:"query,omitempty"`
	SourceID string `json:"sourceId,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Offset   int    `json:"offset,omitempty"`
}

// Unregister is returned from UI/Event registration calls. Callers invoke
// it to remove the registration (e.g., on extension disable or shutdown).
type Unregister func()

// Unsubscribe is the cancel function returned by event subscriptions.
type Unsubscribe func()

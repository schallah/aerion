package backend

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
)

const (
	defaultLimit = 20
	maxLimit     = 50

	// Longest message text handed to an agent, in characters. Threads share
	// a budget so a long conversation cannot flood the agent's context.
	maxBody       = 50_000
	maxThreadBody = 100_000

	// serverIDPrefix marks IDs of search results that exist only on the mail
	// server: server:<folder id>:<uid>. They are downloaded on first use.
	serverIDPrefix = "server:"
)

type folderArgs struct {
	AccountID string `json:"account_id"`
}

type listArgs struct {
	FolderID string `json:"folder_id"`
	Filter   string `json:"filter"`
	Limit    int    `json:"limit"`
	Offset   int    `json:"offset"`
}

type searchArgs struct {
	Query     string `json:"query"`
	AccountID string `json:"account_id"`
	FolderID  string `json:"folder_id"`
	OnServer  bool   `json:"on_server"`
	Limit     int    `json:"limit"`
	Offset    int    `json:"offset"`
}

type messageArgs struct {
	MessageID string `json:"message_id"`
}

type contactArgs struct {
	Query string `json:"query"`
	Limit int    `json:"limit"`
}

type accountInfo struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Default     string   `json:"default_sender"`
	Addresses   []string `json:"sender_addresses"`
	ReceiveOnly bool     `json:"receive_only,omitempty"`
}

type folderInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Type   string `json:"type"`
	Total  int    `json:"total"`
	Unread int    `json:"unread"`
}

type conversationInfo struct {
	Subject        string   `json:"subject"`
	Participants   []string `json:"participants"`
	LatestDate     string   `json:"latest_date"`
	Snippet        string   `json:"snippet,omitempty"`
	MessageCount   int      `json:"message_count"`
	UnreadCount    int      `json:"unread_count"`
	Starred        bool     `json:"starred,omitempty"`
	HasAttachments bool     `json:"has_attachments,omitempty"`
	Account        string   `json:"account,omitempty"`
	Folder         string   `json:"folder,omitempty"`
	FolderID       string   `json:"folder_id"`
	MessageIDs     []string `json:"message_ids"`
}

type conversationList struct {
	Conversations []conversationInfo `json:"conversations"`
	NextOffset    int                `json:"next_offset,omitempty"`
	Note          string             `json:"note,omitempty"`
}

type attachmentInfo struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	Inline      bool   `json:"inline,omitempty"` // shown within the text, often just a logo
}

type messageInfo struct {
	ID          string           `json:"id"`
	AccountID   string           `json:"account_id"`
	FolderID    string           `json:"folder_id"`
	Subject     string           `json:"subject"`
	From        string           `json:"from"`
	To          []string         `json:"to,omitempty"`
	Cc          []string         `json:"cc,omitempty"`
	ReplyTo     string           `json:"reply_to,omitempty"`
	Date        string           `json:"date"`
	Read        bool             `json:"read"`
	Starred     bool             `json:"starred,omitempty"`
	Answered    bool             `json:"answered,omitempty"`
	Attachments []attachmentInfo `json:"attachments,omitempty"`
	Body        string           `json:"body"`
	Note        string           `json:"note,omitempty"`
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return defaultLimit
	}
	return min(limit, maxLimit)
}

func formatDate(t time.Time) string {
	return t.Local().Format(time.RFC3339)
}

// formatAddress formats an address for reading ("Name <a@b>"), without the
// encoding mail headers need for non-ASCII names.
func formatAddress(addr coreapi.Address) string {
	if addr.Name == "" || addr.Name == addr.Email {
		return addr.Email
	}
	if addr.Email == "" {
		return addr.Name
	}
	return addr.Name + " <" + addr.Email + ">"
}

func formatAddresses(addrs []coreapi.Address) []string {
	out := make([]string, 0, len(addrs))
	for _, addr := range addrs {
		out = append(out, formatAddress(addr))
	}
	return out
}

func serverID(folderID string, uid uint32) string {
	return fmt.Sprintf("%s%s:%d", serverIDPrefix, folderID, uid)
}

// parseServerID takes the ID of a message that is only on the server apart.
func parseServerID(id string) (folderID string, uid uint32, ok bool) {
	rest, ok := strings.CutPrefix(id, serverIDPrefix)
	if !ok {
		return "", 0, false
	}
	folderID, uidText, _ := strings.Cut(rest, ":")
	parsed, err := strconv.ParseUint(uidText, 10, 32)
	if err != nil {
		return "", 0, true // no such folder, so it ends as unknown message
	}
	return folderID, uint32(parsed), true
}

func (m *mailbox) listAccounts() (any, error) {
	out := make([]accountInfo, 0, len(m.accounts))
	for _, acc := range m.accounts {
		item := accountInfo{ID: acc.ID, Name: acc.Name, Addresses: []string{}, ReceiveOnly: acc.ReceiveOnly}
		for _, s := range acc.Senders {
			item.Addresses = append(item.Addresses, formatAddress(s.Address))
			if s.IsDefault {
				item.Default = s.Email
			}
		}
		out = append(out, item)
	}
	return map[string]any{"accounts": out}, nil
}

func (m *mailbox) listFolders(args folderArgs) (any, error) {
	if !m.allowed(args.AccountID) {
		return nil, errors.New("unknown account_id; see list_accounts")
	}
	folders, err := m.core.Mail().ListFolders(args.AccountID)
	if err != nil {
		return nil, err
	}
	out := make([]folderInfo, 0, len(folders))
	for _, f := range folders {
		out = append(out, folderInfo{ID: f.ID, Name: f.Name, Path: f.Path, Type: string(f.Kind), Total: f.TotalCount, Unread: f.UnreadCount})
	}
	return map[string]any{"folders": out}, nil
}

func toConversationInfo(c coreapi.Conversation) conversationInfo {
	out := conversationInfo{
		Subject:        c.Subject,
		Participants:   formatAddresses(c.Participants),
		LatestDate:     formatDate(c.LatestDate),
		Snippet:        c.Snippet,
		MessageCount:   c.MessageCount,
		UnreadCount:    c.UnreadCount,
		Starred:        c.Flagged,
		HasAttachments: c.HasAttachments,
		Account:        c.AccountName,
		Folder:         c.FolderName,
		FolderID:       c.FolderID,
		MessageIDs:     c.MessageIDs,
	}
	if c.ServerUID != 0 {
		out.MessageIDs = []string{serverID(c.FolderID, c.ServerUID)}
	}
	return out
}

func toConversationList(conversations []coreapi.Conversation) conversationList {
	out := conversationList{Conversations: make([]conversationInfo, 0, len(conversations))}
	for _, c := range conversations {
		out.Conversations = append(out.Conversations, toConversationInfo(c))
	}
	return out
}

func (m *mailbox) listMessages(args listArgs) (any, error) {
	kind := coreapi.ConversationKind(args.Filter)
	switch kind {
	case coreapi.ConversationAll, coreapi.ConversationUnread, coreapi.ConversationStarred, coreapi.ConversationHasAttachments:
	default:
		return nil, errors.New("filter must be unread, starred or attachments")
	}
	if args.FolderID != "" {
		if _, err := m.folder(args.FolderID); err != nil {
			return nil, err
		}
	}
	limit, offset := clampLimit(args.Limit), max(args.Offset, 0)
	conversations, err := m.core.Mail().ListConversations(coreapi.ConversationFilter{
		FolderID: args.FolderID, AccountIDs: m.accountIDs(), Kind: kind, Limit: limit, Offset: offset,
	})
	if err != nil {
		return nil, err
	}
	out := toConversationList(conversations)
	if len(conversations) == limit {
		out.NextOffset = offset + limit
	}
	return out, nil
}

func (m *mailbox) searchMessages(ctx context.Context, args searchArgs) (any, error) {
	query := strings.TrimSpace(args.Query)
	if query == "" {
		return nil, errors.New("query is empty")
	}
	search := coreapi.ConversationSearch{
		Query: query, FolderID: args.FolderID, AccountIDs: m.accountIDs(),
		OnServer: args.OnServer, Limit: clampLimit(args.Limit), Offset: max(args.Offset, 0),
	}
	if args.AccountID != "" {
		if !m.allowed(args.AccountID) {
			return nil, errors.New("unknown account_id; see list_accounts")
		}
		search.AccountIDs = []string{args.AccountID}
	}
	if args.FolderID != "" {
		f, err := m.folder(args.FolderID)
		if err != nil {
			return nil, err
		}
		if args.AccountID != "" && args.AccountID != f.AccountID {
			return nil, errors.New("folder_id does not belong to account_id")
		}
	}
	if search.OnServer && search.Offset > 0 {
		return nil, errors.New("offset does not work with on_server; narrow the search instead")
	}

	result, err := m.core.Mail().SearchConversations(ctx, search)
	if err != nil {
		return nil, err
	}
	out := toConversationList(result.Conversations)
	var notes []string
	if result.More && !search.OnServer {
		out.NextOffset = search.Offset + search.Limit
	}
	if result.More && search.OnServer {
		notes = append(notes, "There are more results; only the newest are listed.")
	}
	if len(result.FailedFolders) > 0 {
		notes = append(notes, "Could not search: "+strings.Join(result.FailedFolders, ", ")+".")
	}
	if result.Indexing {
		notes = append(notes, "The search index is still being built, results may be incomplete.")
	}
	out.Note = strings.Join(notes, " ")
	return out, nil
}

// readableBody returns the text of a message, cut to maxChars, and a note when
// something is missing from it.
func readableBody(msg *coreapi.Message, maxChars int) (body, note string) {
	if msg.Encrypted {
		return "", "The message is encrypted. It can only be read in Aerion."
	}
	body = strings.TrimSpace(strings.ReplaceAll(msg.BodyText, "\r\n", "\n"))
	if body == "" {
		return "", "The message has no readable text. It may be empty, consist of attachments or be encrypted."
	}
	runes := []rune(body)
	if len(runes) <= maxChars {
		return body, ""
	}
	return string(runes[:maxChars]), fmt.Sprintf("Text cut after %d of %d characters.", maxChars, len(runes))
}

func (m *mailbox) toMessageInfo(msg *coreapi.Message, maxChars int) (messageInfo, error) {
	body, note := readableBody(msg, maxChars)
	out := messageInfo{
		ID:        msg.ID,
		AccountID: msg.AccountID,
		FolderID:  msg.FolderID,
		Subject:   msg.Subject,
		From:      formatAddress(msg.From),
		To:        formatAddresses(msg.To),
		Cc:        formatAddresses(msg.Cc),
		ReplyTo:   msg.ReplyTo,
		Date:      formatDate(msg.Date),
		Read:      msg.Flags.Seen,
		Starred:   msg.Flags.Flagged,
		Answered:  msg.Flags.Answered,
		Body:      body,
		Note:      note,
	}
	attachments, err := m.core.Mail().ListAttachments(msg.ID)
	if err != nil {
		return out, err
	}
	for _, att := range attachments {
		out.Attachments = append(out.Attachments, attachmentInfo{
			Filename: att.Filename, ContentType: att.MIMEType, Size: att.Size, Inline: att.IsInline,
		})
	}
	return out, nil
}

func (m *mailbox) getMessage(args messageArgs) (any, error) {
	msg, err := m.fullMessage(args.MessageID)
	if err != nil {
		return nil, err
	}
	return m.toMessageInfo(msg, maxBody)
}

func (m *mailbox) getThread(args messageArgs) (any, error) {
	msg, err := m.message(args.MessageID)
	if err != nil {
		return nil, err
	}
	thread, err := m.core.Mail().ListThread(msg.ID)
	if err != nil {
		return nil, err
	}
	out := make([]messageInfo, 0, len(thread))
	for _, item := range thread {
		full, err := m.fullMessage(item.ID)
		if err != nil {
			return nil, err
		}
		info, err := m.toMessageInfo(full, min(maxThreadBody/len(thread), maxBody))
		if err != nil {
			return nil, err
		}
		out = append(out, info)
	}
	return map[string]any{"subject": msg.Subject, "messages": out}, nil
}

// searchContacts is not limited to the chosen accounts: contacts do not belong
// to one.
func (m *mailbox) searchContacts(args contactArgs) (any, error) {
	if strings.TrimSpace(args.Query) == "" {
		return nil, errors.New("query is empty")
	}
	contacts, err := m.core.Contacts().SearchContacts(args.Query, clampLimit(args.Limit))
	if err != nil {
		return nil, fmt.Errorf("failed to search contacts: %w", err)
	}
	out := []string{}
	for _, c := range contacts {
		for _, address := range c.Emails {
			out = append(out, formatAddress(coreapi.Address{Name: c.Name, Email: address}))
		}
	}
	return map[string]any{"contacts": out}, nil
}

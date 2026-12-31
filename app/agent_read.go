package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	goSync "sync"
	"time"

	"github.com/google/uuid"
	"github.com/hkdb/aerion/internal/email"
	"github.com/hkdb/aerion/internal/folder"
	"github.com/hkdb/aerion/internal/message"
	"github.com/hkdb/aerion/internal/smtp"
	aerionsync "github.com/hkdb/aerion/internal/sync"
)

const (
	agentDefaultLimit = 20
	agentMaxLimit     = 50

	// Longest message text handed to an agent, in characters. Threads share
	// a budget so a long conversation cannot flood the agent's context.
	agentMaxBody       = 50_000
	agentMaxThreadBody = 100_000

	// serverIDPrefix marks IDs of search results that exist only on the mail
	// server: server:<folder id>:<uid>. They are downloaded on first use.
	serverIDPrefix = "server:"
)

type agentFolderArgs struct {
	AccountID string `json:"account_id"`
}

type agentListArgs struct {
	FolderID string `json:"folder_id"`
	Filter   string `json:"filter"`
	Limit    int    `json:"limit"`
	Offset   int    `json:"offset"`
}

type agentSearchArgs struct {
	Query     string `json:"query"`
	AccountID string `json:"account_id"`
	FolderID  string `json:"folder_id"`
	OnServer  bool   `json:"on_server"`
	Limit     int    `json:"limit"`
	Offset    int    `json:"offset"`
}

type agentMessageArgs struct {
	MessageID string `json:"message_id"`
}

type agentContactArgs struct {
	Query string `json:"query"`
	Limit int    `json:"limit"`
}

type agentAccount struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Default     string   `json:"default_sender"`
	Addresses   []string `json:"sender_addresses"`
	ReceiveOnly bool     `json:"receive_only,omitempty"`
}

type agentFolder struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Type   string `json:"type"`
	Total  int    `json:"total"`
	Unread int    `json:"unread"`
}

type agentConversation struct {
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

type agentConversationList struct {
	Conversations []agentConversation `json:"conversations"`
	NextOffset    int                 `json:"next_offset,omitempty"`
	Note          string              `json:"note,omitempty"`
}

type agentAttachment struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int    `json:"size"`
	Inline      bool   `json:"inline,omitempty"` // shown within the text, often just a logo
}

type agentMessage struct {
	ID          string            `json:"id"`
	AccountID   string            `json:"account_id"`
	FolderID    string            `json:"folder_id"`
	Subject     string            `json:"subject"`
	From        string            `json:"from"`
	To          []string          `json:"to,omitempty"`
	Cc          []string          `json:"cc,omitempty"`
	ReplyTo     string            `json:"reply_to,omitempty"`
	Date        string            `json:"date"`
	Read        bool              `json:"read"`
	Starred     bool              `json:"starred,omitempty"`
	Answered    bool              `json:"answered,omitempty"`
	Attachments []agentAttachment `json:"attachments,omitempty"`
	Body        string            `json:"body"`
	Note        string            `json:"note,omitempty"`
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return agentDefaultLimit
	}
	return min(limit, agentMaxLimit)
}

func agentDate(t time.Time) string {
	return t.Local().Format(time.RFC3339)
}

// agentAddress formats an address for reading ("Name <a@b>"), unlike
// smtp.Address.String, which encodes non-ASCII names for mail headers.
func agentAddress(name, address string) string {
	if name == "" || name == address {
		return address
	}
	if address == "" {
		return name
	}
	return name + " <" + address + ">"
}

func agentAddresses(addrs []smtp.Address) []string {
	out := make([]string, 0, len(addrs))
	for _, addr := range addrs {
		out = append(out, agentAddress(addr.Name, addr.Address))
	}
	return out
}

func (a *App) agentListAccounts() (any, error) {
	accounts, err := a.accountStore.List()
	if err != nil {
		return nil, fmt.Errorf("failed to list accounts: %w", err)
	}
	out := []agentAccount{}
	for _, acc := range accounts {
		if !acc.Enabled {
			continue
		}
		identities, err := a.accountStore.GetIdentities(acc.ID)
		if err != nil {
			return nil, fmt.Errorf("failed to list sender addresses: %w", err)
		}
		item := agentAccount{ID: acc.ID, Name: acc.Name, Addresses: []string{}, ReceiveOnly: acc.NoOutgoingServer}
		if sender := defaultIdentity(identities); sender != nil {
			item.Default = sender.Email
		}
		for _, identity := range identities {
			item.Addresses = append(item.Addresses, agentAddress(identity.Name, identity.Email))
		}
		out = append(out, item)
	}
	return map[string]any{"accounts": out}, nil
}

func (a *App) agentListFolders(args agentFolderArgs) (any, error) {
	acc, err := a.accountStore.Get(args.AccountID)
	if err != nil || acc == nil {
		return nil, errors.New("unknown account_id; see list_accounts")
	}
	folders, err := a.GetFolders(acc.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to list folders: %w", err)
	}
	out := make([]agentFolder, 0, len(folders))
	for _, f := range folders {
		out = append(out, agentFolder{ID: f.ID, Name: f.Name, Path: f.Path, Type: string(f.Type), Total: f.TotalCount, Unread: f.UnreadCount})
	}
	return map[string]any{"folders": out}, nil
}

// agentGetFolder looks a folder up and turns "not there" into an error the
// agent can act on.
func (a *App) agentGetFolder(id string) (*folder.Folder, error) {
	f, err := a.folderStore.Get(id)
	if err != nil {
		return nil, fmt.Errorf("failed to get folder: %w", err)
	}
	if f == nil {
		return nil, errors.New("unknown folder_id; see list_folders")
	}
	return f, nil
}

func toAgentConversation(c *message.Conversation) agentConversation {
	out := agentConversation{
		Subject:        c.Subject,
		Participants:   []string{},
		LatestDate:     agentDate(c.LatestDate),
		Snippet:        c.Snippet,
		MessageCount:   c.MessageCount,
		UnreadCount:    c.UnreadCount,
		Starred:        c.IsStarred,
		HasAttachments: c.HasAttachments,
		Account:        c.AccountName,
		FolderID:       c.FolderID,
		MessageIDs:     c.MessageIDs,
	}
	for _, p := range c.Participants {
		out.Participants = append(out.Participants, agentAddress(p.Name, p.Email))
	}
	return out
}

func (a *App) agentListMessages(args agentListArgs) (any, error) {
	switch args.Filter {
	case "", "unread", "starred", "attachments":
	default:
		return nil, errors.New("filter must be unread, starred or attachments")
	}
	limit, offset := clampLimit(args.Limit), max(args.Offset, 0)

	var conversations []*message.Conversation
	var err error
	switch args.FolderID {
	case "":
		conversations, err = a.messageStore.ListConversationsUnifiedInbox(offset, limit, "newest", args.Filter)
	default:
		if _, folderErr := a.agentGetFolder(args.FolderID); folderErr != nil {
			return nil, folderErr
		}
		conversations, err = a.messageStore.ListConversationsByFolder(args.FolderID, offset, limit, "newest", args.Filter)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to list messages: %w", err)
	}

	out := agentConversationList{Conversations: []agentConversation{}}
	for _, c := range conversations {
		item := toAgentConversation(c)
		if item.FolderID == "" {
			item.FolderID = args.FolderID
		}
		out.Conversations = append(out.Conversations, item)
	}
	if len(conversations) == limit {
		out.NextOffset = offset + limit
	}
	return out, nil
}

func (a *App) agentSearchMessages(ctx context.Context, args agentSearchArgs) (any, error) {
	query := strings.TrimSpace(args.Query)
	if query == "" {
		return nil, errors.New("query is empty")
	}
	if args.FolderID != "" {
		f, err := a.agentGetFolder(args.FolderID)
		if err != nil {
			return nil, err
		}
		if args.AccountID != "" && args.AccountID != f.AccountID {
			return nil, errors.New("folder_id does not belong to account_id")
		}
		args.AccountID = f.AccountID
	}
	limit, offset := clampLimit(args.Limit), max(args.Offset, 0)
	if args.OnServer {
		if offset > 0 {
			return nil, errors.New("offset does not work with on_server; narrow the search instead")
		}
		return a.agentSearchServer(ctx, args.AccountID, args.FolderID, query, limit)
	}

	results, err := a.messageStore.SearchConversationsAll(args.AccountID, args.FolderID, query, offset, limit)
	if err != nil {
		return nil, fmt.Errorf("search failed: %w", err)
	}
	out := agentConversationList{Conversations: []agentConversation{}}
	for _, r := range results {
		item := toAgentConversation(&r.Conversation)
		item.Folder = r.FolderName
		out.Conversations = append(out.Conversations, item)
	}
	if len(results) == limit {
		out.NextOffset = offset + limit
	}
	if a.ftsIndexer != nil && a.ftsIndexer.IsAnyIndexing() {
		out.Note = "The search index is still being built, results may be incomplete."
	}
	return out, nil
}

// agentSearchServer runs a server search of its own, independent of the one
// the user may have open in the command launcher.
func (a *App) agentSearchServer(ctx context.Context, accountID, folderID, query string, limit int) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, serverSearchDeadline)
	defer cancel()

	var (
		mu     goSync.Mutex
		hits   []*aerionsync.IMAPSearchResult
		failed []string
	)
	scope := aerionsync.ServerSearchScope{AccountID: accountID, FolderID: folderID}
	err := a.syncEngine.IMAPSearchAll(ctx, uuid.New().String(), scope, query, limit, func(ev aerionsync.ServerSearchEvent) {
		mu.Lock()
		defer mu.Unlock()
		hits = append(hits, ev.Results...)
		if ev.Error != "" && !ev.Finished {
			failed = append(failed, ev.FolderName)
		}
	})
	mu.Lock()
	defer mu.Unlock()
	if err != nil && len(hits) == 0 {
		return nil, fmt.Errorf("server search failed: %w", err)
	}

	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Date.After(hits[j].Date) })
	out := agentConversationList{Conversations: []agentConversation{}}
	var notes []string
	if len(hits) > limit {
		hits = hits[:limit]
		notes = append(notes, "There are more results; only the newest are listed.")
	}
	if len(failed) > 0 {
		notes = append(notes, "Could not search: "+strings.Join(failed, ", ")+".")
	}
	out.Note = strings.Join(notes, " ")
	for _, hit := range hits {
		out.Conversations = append(out.Conversations, serverHitToAgent(hit))
	}
	return out, nil
}

func serverHitToAgent(hit *aerionsync.IMAPSearchResult) agentConversation {
	id := hit.MessageID
	if !hit.IsLocal || id == "" {
		id = fmt.Sprintf("%s%s:%d", serverIDPrefix, hit.FolderID, hit.UID)
	}
	out := agentConversation{
		Subject:        hit.Subject,
		Participants:   []string{agentAddress(hit.FromName, hit.FromEmail)},
		LatestDate:     agentDate(hit.Date),
		Snippet:        hit.Snippet,
		MessageCount:   1,
		Starred:        hit.IsStarred,
		HasAttachments: hit.HasAttachments,
		Folder:         hit.FolderName,
		FolderID:       hit.FolderID,
		MessageIDs:     []string{id},
	}
	if !hit.IsRead {
		out.UnreadCount = 1
	}
	return out
}

// agentResolveMessage loads a message by the ID an agent holds, downloading it
// (or just its text) from the server when it is not stored locally yet.
func (a *App) agentResolveMessage(id string) (*message.Message, error) {
	unknown := errors.New("unknown message ID; it may have been moved or deleted, list or search again")
	if id == "" {
		return nil, errors.New("message ID is empty")
	}
	if rest, ok := strings.CutPrefix(id, serverIDPrefix); ok {
		folderID, uidText, _ := strings.Cut(rest, ":")
		uid, err := strconv.ParseUint(uidText, 10, 32)
		if err != nil {
			return nil, unknown
		}
		f, err := a.agentGetFolder(folderID)
		if err != nil {
			return nil, unknown
		}
		msg, err := a.messageStore.GetByUID(folderID, uint32(uid))
		if err != nil || msg == nil {
			msg, err = a.FetchServerMessage(f.AccountID, folderID, int(uid))
		}
		if err != nil {
			return nil, fmt.Errorf("failed to download message: %w", err)
		}
		if msg == nil {
			return nil, unknown
		}
		id = msg.ID
	}

	msg, err := a.messageStore.Get(id)
	if err != nil {
		return nil, fmt.Errorf("failed to get message: %w", err)
	}
	if msg == nil {
		return nil, unknown
	}
	if msg.BodyFetched {
		return msg, nil
	}
	msg, err = a.FetchMessageBody(id)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, unknown
	}
	return msg, nil
}

// agentBody returns the readable text of a message, cut to maxChars, and a
// note when something is missing from it.
func agentBody(msg *message.Message, maxChars int) (body, note string) {
	// Decrypted text is only ever shown on screen; it stays out of here too.
	if msg.SMIMEEncrypted || msg.PGPEncrypted {
		return "", "The message is encrypted. It can only be read in Aerion."
	}
	body = strings.TrimSpace(strings.ReplaceAll(msg.BodyText, "\r\n", "\n"))
	if body == "" {
		body = strings.TrimSpace(email.ExtractPlainTextFromHTML(msg.BodyHTML))
	}
	if body == "" {
		return "", "The message has no readable text. It may be empty, consist of attachments or be encrypted."
	}
	runes := []rune(body)
	if len(runes) <= maxChars {
		return body, ""
	}
	return string(runes[:maxChars]), fmt.Sprintf("Text cut after %d of %d characters.", maxChars, len(runes))
}

func (a *App) toAgentMessage(msg *message.Message, maxChars int) (agentMessage, error) {
	body, note := agentBody(msg, maxChars)
	out := agentMessage{
		ID:        msg.ID,
		AccountID: msg.AccountID,
		FolderID:  msg.FolderID,
		Subject:   msg.Subject,
		From:      agentAddress(msg.FromName, msg.FromEmail),
		To:        agentAddresses(parseAddressList(msg.ToList)),
		Cc:        agentAddresses(parseAddressList(msg.CcList)),
		ReplyTo:   msg.ReplyTo,
		Date:      agentDate(msg.Date),
		Read:      msg.IsRead,
		Starred:   msg.IsStarred,
		Answered:  msg.IsAnswered,
		Body:      body,
		Note:      note,
	}
	attachments, err := a.attachmentStore.GetByMessage(msg.ID)
	if err != nil {
		return out, fmt.Errorf("failed to list attachments: %w", err)
	}
	for _, att := range attachments {
		out.Attachments = append(out.Attachments, agentAttachment{
			Filename: att.Filename, ContentType: att.ContentType, Size: att.Size, Inline: att.IsInline,
		})
	}
	return out, nil
}

func (a *App) agentGetMessage(args agentMessageArgs) (any, error) {
	msg, err := a.agentResolveMessage(args.MessageID)
	if err != nil {
		return nil, err
	}
	return a.toAgentMessage(msg, agentMaxBody)
}

func (a *App) agentGetThread(args agentMessageArgs) (any, error) {
	msg, err := a.agentResolveMessage(args.MessageID)
	if err != nil {
		return nil, err
	}
	threadID := msg.ThreadID
	if threadID == "" {
		threadID = msg.ID
	}
	conversation, err := a.messageStore.GetConversation(threadID, msg.FolderID)
	if err != nil {
		return nil, fmt.Errorf("failed to get conversation: %w", err)
	}
	messages := []*message.Message{msg}
	if conversation != nil && len(conversation.Messages) > 0 {
		messages = conversation.Messages
	}

	out := make([]agentMessage, 0, len(messages))
	budget := agentMaxThreadBody / len(messages)
	for _, m := range messages {
		full, err := a.agentResolveMessage(m.ID)
		if err != nil {
			return nil, err
		}
		item, err := a.toAgentMessage(full, min(budget, agentMaxBody))
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return map[string]any{"subject": msg.Subject, "messages": out}, nil
}

func (a *App) agentSearchContacts(args agentContactArgs) (any, error) {
	if strings.TrimSpace(args.Query) == "" {
		return nil, errors.New("query is empty")
	}
	contacts, err := a.SearchContacts(args.Query, clampLimit(args.Limit))
	if err != nil {
		return nil, fmt.Errorf("failed to search contacts: %w", err)
	}
	out := []string{}
	for _, c := range contacts {
		if c == nil || c.Email == "" {
			continue
		}
		out = append(out, agentAddress(c.DisplayName, c.Email))
	}
	return map[string]any{"contacts": out}, nil
}

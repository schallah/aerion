package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	goSync "sync"

	"github.com/google/uuid"
	"github.com/hkdb/aerion/internal/account"
	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
	"github.com/hkdb/aerion/internal/email"
	extmail "github.com/hkdb/aerion/internal/extensions/mail"
	"github.com/hkdb/aerion/internal/folder"
	"github.com/hkdb/aerion/internal/message"
	aerionsync "github.com/hkdb/aerion/internal/sync"
)

var (
	errUnknownMessage = errors.New("unknown message; it may have been moved or deleted")
	errUnknownFolder  = errors.New("unknown folder")
)

// mailCoreImpl is the host implementation of coreapi.Mail. The embedded API
// answers from the local stores; what is added here needs the mail server or
// has to take the same path as a click in the UI.
type mailCoreImpl struct {
	*extmail.API
	app *App
}

// ListAccounts returns the enabled accounts with their sender addresses.
func (m mailCoreImpl) ListAccounts() ([]coreapi.MailAccount, error) {
	accounts, err := m.app.accountStore.List()
	if err != nil {
		return nil, fmt.Errorf("mail.ListAccounts: %w", err)
	}
	out := []coreapi.MailAccount{}
	for _, acc := range accounts {
		if !acc.Enabled {
			continue
		}
		identities, err := m.app.senderIdentities(acc)
		if err != nil {
			return nil, fmt.Errorf("mail.ListAccounts: %w", err)
		}
		item := coreapi.MailAccount{
			ID: acc.ID, Name: acc.Name, Email: acc.Email, ReceiveOnly: acc.NoOutgoingServer,
			Senders: make([]coreapi.MailSender, 0, len(identities)),
		}
		standard := defaultIdentity(identities)
		for _, identity := range identities {
			item.Senders = append(item.Senders, coreapi.MailSender{
				Address:   coreapi.Address{Name: identity.Name, Email: identity.Email},
				IsDefault: identity == standard,
			})
		}
		out = append(out, item)
	}
	return out, nil
}

// senderIdentities returns the addresses an account sends from. An account
// without any sends from its own address.
func (a *App) senderIdentities(acc *account.Account) ([]*account.Identity, error) {
	identities, err := a.accountStore.GetIdentities(acc.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to list sender addresses: %w", err)
	}
	if len(identities) == 0 {
		identities = []*account.Identity{{AccountID: acc.ID, Name: acc.Name, Email: acc.Email, IsDefault: true}}
	}
	return identities, nil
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

// ListConversations lists one folder, or the inboxes of several accounts merged
// by date.
func (m mailCoreImpl) ListConversations(filter coreapi.ConversationFilter) ([]coreapi.Conversation, error) {
	folders, err := m.conversationFolders(filter)
	if err != nil {
		return nil, fmt.Errorf("mail.ListConversations: %w", err)
	}
	out := []coreapi.Conversation{}
	for _, f := range folders {
		// Any of the folders could supply the whole page.
		found, err := m.app.messageStore.ListConversationsByFolder(f.ID, 0, filter.Offset+filter.Limit, "newest", string(filter.Kind))
		if err != nil {
			return nil, fmt.Errorf("mail.ListConversations: %w", err)
		}
		for _, c := range found {
			item := extmail.FromConversation(c)
			item.AccountID, item.FolderID, item.FolderName = f.AccountID, f.ID, f.Name
			out = append(out, item)
		}
	}
	if err := m.nameAccounts(out); err != nil {
		return nil, fmt.Errorf("mail.ListConversations: %w", err)
	}
	return pageOfConversations(out, filter.Offset, filter.Limit), nil
}

func (m mailCoreImpl) conversationFolders(filter coreapi.ConversationFilter) ([]*folder.Folder, error) {
	if filter.FolderID != "" {
		f, err := m.app.folderStore.Get(filter.FolderID)
		if err != nil {
			return nil, err
		}
		if f == nil {
			return nil, errUnknownFolder
		}
		return []*folder.Folder{f}, nil
	}
	var inboxes []*folder.Folder
	for _, accountID := range filter.AccountIDs {
		folders, err := m.app.folderStore.List(accountID)
		if err != nil {
			return nil, err
		}
		for _, f := range folders {
			if f.Type == folder.TypeInbox {
				inboxes = append(inboxes, f)
			}
		}
	}
	return inboxes, nil
}

func (m mailCoreImpl) nameAccounts(conversations []coreapi.Conversation) error {
	accounts, err := m.app.accountStore.List()
	if err != nil {
		return err
	}
	names := make(map[string]string, len(accounts))
	for _, acc := range accounts {
		names[acc.ID] = acc.Name
	}
	for i := range conversations {
		conversations[i].AccountName = names[conversations[i].AccountID]
	}
	return nil
}

// pageOfConversations sorts newest first and cuts out one page.
func pageOfConversations(all []coreapi.Conversation, offset, limit int) []coreapi.Conversation {
	sort.SliceStable(all, func(i, j int) bool { return all[i].LatestDate.After(all[j].LatestDate) })
	all = all[min(max(offset, 0), len(all)):]
	return all[:min(max(limit, 0), len(all))]
}

// SearchConversations searches the local index or the mail servers.
func (m mailCoreImpl) SearchConversations(ctx context.Context, search coreapi.ConversationSearch) (*coreapi.ConversationSearchResult, error) {
	var scopes []aerionsync.ServerSearchScope
	for _, accountID := range search.AccountIDs {
		if accountID != "" { // would mean every account further down
			scopes = append(scopes, aerionsync.ServerSearchScope{AccountID: accountID})
		}
	}
	if search.FolderID != "" {
		f, err := m.app.folderStore.Get(search.FolderID)
		if err != nil {
			return nil, fmt.Errorf("mail.SearchConversations: %w", err)
		}
		if f == nil {
			return nil, fmt.Errorf("mail.SearchConversations: %w", errUnknownFolder)
		}
		scopes = []aerionsync.ServerSearchScope{{AccountID: f.AccountID, FolderID: f.ID}}
	}
	if search.OnServer {
		return m.searchServer(ctx, scopes, search)
	}

	found := []coreapi.Conversation{}
	for _, scope := range scopes {
		// One more than the page needs, to know whether there are further results
		results, err := m.app.messageStore.SearchConversationsAll(scope.AccountID, scope.FolderID, search.Query, 0, search.Offset+search.Limit+1)
		if err != nil {
			return nil, fmt.Errorf("mail.SearchConversations: %w", err)
		}
		for _, r := range results {
			item := extmail.FromConversation(&r.Conversation)
			item.FolderName = r.FolderName
			found = append(found, item)
		}
	}
	return &coreapi.ConversationSearchResult{
		More:          len(found) > search.Offset+search.Limit,
		Conversations: pageOfConversations(found, search.Offset, search.Limit),
		Indexing:      m.app.ftsIndexer != nil && m.app.ftsIndexer.IsAnyIndexing(),
	}, nil
}

// searchServer runs a server search of its own, independent of the one the
// user may have open in the command launcher.
func (m mailCoreImpl) searchServer(ctx context.Context, scopes []aerionsync.ServerSearchScope, search coreapi.ConversationSearch) (*coreapi.ConversationSearchResult, error) {
	ctx, cancel := context.WithTimeout(ctx, serverSearchDeadline)
	defer cancel()

	var (
		mu     goSync.Mutex
		wg     goSync.WaitGroup
		errs   []error
		result = &coreapi.ConversationSearchResult{}
		found  = []coreapi.Conversation{}
	)
	collect := func(ev aerionsync.ServerSearchEvent) {
		mu.Lock()
		defer mu.Unlock()
		for _, hit := range ev.Results {
			item := fromServerHit(hit)
			item.AccountName = ev.AccountName
			found = append(found, item)
		}
		if ev.Error != "" && !ev.Finished {
			result.FailedFolders = append(result.FailedFolders, ev.FolderName)
		}
	}
	for _, scope := range scopes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer recoverPanic("app.coreapi", "server search")
			err := m.app.syncEngine.IMAPSearchAll(ctx, uuid.New().String(), scope, search.Query, search.Limit, collect)
			if err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(errs) > 0 && len(found) == 0 {
		return nil, fmt.Errorf("mail.SearchConversations: %w", errors.Join(errs...))
	}
	result.More = len(found) > search.Limit
	result.Conversations = pageOfConversations(found, 0, search.Limit)
	return result, nil
}

func fromServerHit(hit *aerionsync.IMAPSearchResult) coreapi.Conversation {
	out := coreapi.Conversation{
		Subject:        hit.Subject,
		Snippet:        hit.Snippet,
		Participants:   []coreapi.Address{{Name: hit.FromName, Email: hit.FromEmail}},
		LatestDate:     hit.Date,
		MessageCount:   1,
		Flagged:        hit.IsStarred,
		HasAttachments: hit.HasAttachments,
		AccountID:      hit.AccountID,
		FolderID:       hit.FolderID,
		FolderName:     hit.FolderName,
	}
	if !hit.IsRead {
		out.UnreadCount = 1
	}
	if hit.IsLocal && hit.MessageID != "" {
		out.MessageIDs = []string{hit.MessageID}
		return out
	}
	out.ServerUID = hit.UID
	return out
}

// loadMessage returns a message with its text, downloading the text if needed.
func (a *App) loadMessage(id string) (*message.Message, error) {
	msg, err := a.messageStore.Get(id)
	if err != nil {
		return nil, fmt.Errorf("failed to get message: %w", err)
	}
	if msg == nil || msg.BodyFetched {
		return msg, nil
	}
	return a.FetchMessageBody(id)
}

// LoadMessage implements coreapi.Mail.
func (m mailCoreImpl) LoadMessage(id string) (*coreapi.Message, error) {
	msg, err := m.app.loadMessage(id)
	if err != nil || msg == nil {
		return nil, err
	}
	out := extmail.FromMessage(msg, true)
	if out.Encrypted {
		// Decrypted text is only ever shown on screen; it stays out of here too.
		out.BodyText, out.BodyHTML = "", ""
		return &out, nil
	}
	if strings.TrimSpace(out.BodyText) == "" {
		out.BodyText = email.ExtractPlainTextFromHTML(out.BodyHTML)
	}
	return &out, nil
}

// LoadServerMessage implements coreapi.Mail.
func (m mailCoreImpl) LoadServerMessage(folderID string, uid uint32) (*coreapi.Message, error) {
	f, err := m.app.folderStore.Get(folderID)
	if err != nil {
		return nil, fmt.Errorf("failed to get folder: %w", err)
	}
	if f == nil {
		return nil, nil
	}
	msg, err := m.app.messageStore.GetByUID(folderID, uid)
	if err != nil || msg == nil {
		msg, err = m.app.FetchServerMessage(f.AccountID, folderID, int(uid))
	}
	if err != nil {
		return nil, fmt.Errorf("failed to download message: %w", err)
	}
	if msg == nil {
		return nil, nil
	}
	return m.LoadMessage(msg.ID)
}

// ListAttachments implements coreapi.Mail.
func (m mailCoreImpl) ListAttachments(messageID string) ([]coreapi.Attachment, error) {
	attachments, err := m.app.attachmentStore.GetByMessage(messageID)
	if err != nil {
		return nil, fmt.Errorf("failed to list attachments: %w", err)
	}
	out := make([]coreapi.Attachment, 0, len(attachments))
	for _, att := range attachments {
		out = append(out, coreapi.Attachment{
			Filename: att.Filename, MIMEType: att.ContentType, Size: int64(att.Size),
			IsInline: att.IsInline, ContentID: att.ContentID, Dangerous: email.IsDangerousFilename(att.Filename),
		})
	}
	return out, nil
}

// ReadAttachment implements coreapi.Mail.
func (m mailCoreImpl) ReadAttachment(ctx context.Context, messageID, filename string) ([]byte, error) {
	// Loads the text first, because only then encryption is known.
	msg, err := m.app.loadMessage(messageID)
	if err != nil {
		return nil, err
	}
	if msg == nil {
		return nil, errUnknownMessage
	}
	if msg.SMIMEEncrypted || msg.PGPEncrypted {
		return nil, errors.New("the message is encrypted; its attachments can only be opened in Aerion")
	}
	attachments, err := m.app.attachmentStore.GetByMessage(messageID)
	if err != nil {
		return nil, fmt.Errorf("failed to get attachments: %w", err)
	}
	i := slices.IndexFunc(attachments, func(att *message.Attachment) bool { return att.Filename == filename })
	if i < 0 {
		return nil, errors.New("the message has no attachment with this name")
	}
	raw, err := m.app.syncEngine.FetchRawMessage(ctx, msg.AccountID, msg.FolderID, msg.UID)
	if err != nil {
		return nil, fmt.Errorf("failed to download the attachment from the mail server: %w", err)
	}
	content, err := email.NewAttachmentDownloader(m.app.paths.AttachmentsPath()).ExtractAttachmentContent(raw, attachments[i])
	if err != nil {
		return nil, fmt.Errorf("failed to extract the attachment: %w", err)
	}
	return content, nil
}

// messagesToChange looks every message up before anything is changed, so that
// one wrong ID does not leave half of the work done.
func (m mailCoreImpl) messagesToChange(ids []string) ([]*message.Message, error) {
	out := make([]*message.Message, 0, len(ids))
	for _, id := range ids {
		msg, err := m.app.messageStore.Get(id)
		if err != nil {
			return nil, fmt.Errorf("failed to get message: %w", err)
		}
		if msg == nil {
			return nil, fmt.Errorf("%s: %w", id, errUnknownMessage)
		}
		out = append(out, msg)
	}
	return out, nil
}

// MoveMessages implements coreapi.Mail.
func (m mailCoreImpl) MoveMessages(ids []string, destFolderID string) error {
	dest, err := m.app.folderStore.Get(destFolderID)
	if err != nil {
		return fmt.Errorf("failed to get folder: %w", err)
	}
	if dest == nil {
		return errUnknownFolder
	}
	messages, err := m.messagesToChange(ids)
	if err != nil {
		return err
	}
	for _, msg := range messages {
		if msg.FolderID == destFolderID {
			return fmt.Errorf("message %s is already in that folder", msg.ID)
		}
	}
	return m.app.MoveToFolder(ids, destFolderID)
}

// checkSpecialFolder makes sure every account has a folder of this type and no
// message already lies in it. In the trash, trashing again would delete.
func (m mailCoreImpl) checkSpecialFolder(ids []string, kind folder.Type) error {
	messages, err := m.messagesToChange(ids)
	if err != nil {
		return err
	}
	for _, msg := range messages {
		special, err := m.app.GetSpecialFolder(msg.AccountID, kind)
		if err != nil {
			return fmt.Errorf("failed to get %s folder: %w", kind, err)
		}
		if special == nil {
			return fmt.Errorf("the account has no %s folder", kind)
		}
		if msg.FolderID == special.ID {
			return fmt.Errorf("message %s is already in the %s folder", msg.ID, kind)
		}
	}
	return nil
}

// ArchiveMessages implements coreapi.Mail.
func (m mailCoreImpl) ArchiveMessages(ids []string) error {
	if err := m.checkSpecialFolder(ids, folder.TypeArchive); err != nil {
		return err
	}
	return m.app.Archive(ids)
}

// TrashMessages implements coreapi.Mail.
func (m mailCoreImpl) TrashMessages(ids []string) error {
	if err := m.checkSpecialFolder(ids, folder.TypeTrash); err != nil {
		return err
	}
	_, err := m.app.Trash(ids)
	return err
}

// SetFlags implements coreapi.Mail.
func (m mailCoreImpl) SetFlags(ids []string, change coreapi.FlagChange) error {
	if _, err := m.messagesToChange(ids); err != nil {
		return err
	}
	if change.Seen != nil {
		if err := m.app.setReadStatus(ids, *change.Seen); err != nil {
			return fmt.Errorf("failed to change read status: %w", err)
		}
	}
	if change.Flagged != nil {
		if err := m.app.setStarredStatus(ids, *change.Flagged); err != nil {
			return fmt.Errorf("failed to change stars: %w", err)
		}
	}
	return nil
}

var _ coreapi.Mail = mailCoreImpl{}

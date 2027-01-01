package backend

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hkdb/aerion/extensions/mcp/protocol"
	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
	"github.com/hkdb/aerion/internal/platform"
)

// fakeHost has two accounts, "mine" and "other", each with the folder
// "f-<account>", the message "m-<account>" and the draft "d-<account>". It
// records what reaches it. Methods that are not overridden panic.
type fakeHost struct {
	coreapi.Core
	coreapi.Mail
	coreapi.Drafts
	coreapi.Contacts
	disabled   bool
	receivers  []string // accounts that cannot send
	reached    []string // calls that touched mail
	filter     coreapi.ConversationFilter
	search     coreapi.ConversationSearch
	draft      coreapi.DraftRequest
	encrypted  bool
	attachment coreapi.Attachment
}

type fakeCore struct{ *fakeHost }

func (c fakeCore) Mail() coreapi.Mail         { return c.fakeHost }
func (c fakeCore) Drafts() coreapi.Drafts     { return c.fakeHost }
func (c fakeCore) Contacts() coreapi.Contacts { return c.fakeHost }
func (c fakeCore) Log() coreapi.Logger        { return quiet{} }

type quiet struct{}

func (quiet) Debug(string) {}
func (quiet) Info(string)  {}
func (quiet) Warn(string)  {}
func (quiet) Error(string) {}

func (h *fakeHost) IsExtensionEnabled(string) (bool, error) { return !h.disabled, nil }

// owner returns the account an ID belongs to, or "".
func owner(id string) string {
	_, account, _ := strings.Cut(id, "-")
	if account == "mine" || account == "other" {
		return account
	}
	return ""
}

func (h *fakeHost) ListAccounts() ([]coreapi.MailAccount, error) {
	var out []coreapi.MailAccount
	for _, id := range []string{"mine", "other"} {
		out = append(out, coreapi.MailAccount{
			ID: id, Name: id, ReceiveOnly: slices.Contains(h.receivers, id),
			Senders: []coreapi.MailSender{{Address: coreapi.Address{Name: "Me", Email: id + "@x.test"}, IsDefault: true}},
		})
	}
	return out, nil
}

func (h *fakeHost) GetFolder(id string) (*coreapi.Folder, error) {
	if owner(id) == "" {
		return nil, nil
	}
	return &coreapi.Folder{ID: id, AccountID: owner(id)}, nil
}

func (h *fakeHost) ListFolders(accountID string) ([]coreapi.Folder, error) {
	h.reached = append(h.reached, "folders "+accountID)
	return []coreapi.Folder{{ID: "f-" + accountID}}, nil
}

func (h *fakeHost) GetMessage(id string, _ bool) (*coreapi.Message, error) {
	if owner(id) == "" || !strings.HasPrefix(id, "m-") {
		return nil, nil
	}
	return &coreapi.Message{ID: id, AccountID: owner(id), Subject: "Hi", Encrypted: h.encrypted}, nil
}

func (h *fakeHost) LoadMessage(id string) (*coreapi.Message, error) {
	h.reached = append(h.reached, "load "+id)
	msg, err := h.GetMessage(id, true)
	if msg != nil && !h.encrypted {
		msg.BodyText = "text"
	}
	return msg, err
}

func (h *fakeHost) LoadServerMessage(folderID string, _ uint32) (*coreapi.Message, error) {
	return h.LoadMessage("m-" + owner(folderID))
}

func (h *fakeHost) ListThread(id string) ([]coreapi.Message, error) {
	return []coreapi.Message{{ID: id}, {ID: id}}, nil
}

func (h *fakeHost) ListConversations(filter coreapi.ConversationFilter) ([]coreapi.Conversation, error) {
	h.filter = filter
	h.reached = append(h.reached, "list")
	return []coreapi.Conversation{{Subject: "a"}, {Subject: "b"}}, nil
}

func (h *fakeHost) SearchConversations(_ context.Context, search coreapi.ConversationSearch) (*coreapi.ConversationSearchResult, error) {
	h.search = search
	h.reached = append(h.reached, "search")
	return &coreapi.ConversationSearchResult{
		Conversations: []coreapi.Conversation{{FolderID: "f-mine", ServerUID: 7}}, More: true, FailedFolders: []string{"Old"},
	}, nil
}

func (h *fakeHost) ListAttachments(string) ([]coreapi.Attachment, error) {
	return []coreapi.Attachment{h.attachment}, nil
}

func (h *fakeHost) ReadAttachment(_ context.Context, id, _ string) ([]byte, error) {
	h.reached = append(h.reached, "attachment "+id)
	return []byte("content"), nil
}

func (h *fakeHost) SearchContacts(string, int) ([]coreapi.Contact, error) {
	return []coreapi.Contact{{Name: "Bea", Emails: []string{"bea@x.test"}}}, nil
}

func (h *fakeHost) changed(what string, ids []string) error {
	h.reached = append(h.reached, what+" "+strings.Join(ids, ","))
	return nil
}

func (h *fakeHost) MoveMessages(ids []string, _ string) error { return h.changed("move", ids) }
func (h *fakeHost) ArchiveMessages(ids []string) error        { return h.changed("archive", ids) }
func (h *fakeHost) TrashMessages(ids []string) error          { return h.changed("trash", ids) }
func (h *fakeHost) SetFlags(ids []string, _ coreapi.FlagChange) error {
	return h.changed("flags", ids)
}

func (h *fakeHost) GetDraft(id string) (*coreapi.Draft, error) {
	if !strings.HasPrefix(id, "d-") || owner(id) == "" {
		return nil, nil
	}
	return &coreapi.Draft{ID: id, AccountID: owner(id)}, nil
}

func (h *fakeHost) CreateDraft(_ context.Context, req coreapi.DraftRequest) (*coreapi.Draft, error) {
	h.draft = req
	h.reached = append(h.reached, "create "+req.AccountID)
	return &coreapi.Draft{ID: "d-mine"}, nil
}

func (h *fakeHost) CreateReply(_ context.Context, req coreapi.ReplyRequest) (*coreapi.Draft, error) {
	h.reached = append(h.reached, "reply "+req.MessageID)
	return &coreapi.Draft{ID: "d-mine"}, nil
}

func (h *fakeHost) UpdateDraft(_ context.Context, id string, _ coreapi.DraftChange) (*coreapi.Draft, error) {
	h.reached = append(h.reached, "update "+id)
	return &coreapi.Draft{ID: id}, nil
}

func newTestBridge(t *testing.T, level Level, accounts ...string) (*McpBridge, *fakeHost) {
	t.Helper()
	host := &fakeHost{attachment: coreapi.Attachment{Filename: "a.txt", MIMEType: "text/plain"}}
	b := NewMcpBridge(McpBridgeDeps{SettingsStore: host, Paths: &platform.Paths{Data: t.TempDir()}, Core: fakeCore{host}})
	t.Cleanup(func() {
		if b.store != nil {
			_ = b.store.Close()
		}
	})
	if err := b.Mcp_SetLevel(string(level)); err != nil {
		t.Fatal(err)
	}
	if err := b.Mcp_SetAccounts(accounts); err != nil {
		t.Fatal(err)
	}
	return b, host
}

func call(b *McpBridge, tool, arguments string) (string, error) {
	result, err := handler{b}.Call(context.Background(), tool, json.RawMessage(arguments))
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(result)
	return string(data), err
}

// validCalls has one working call per tool, all on the account "mine".
var validCalls = map[string]string{
	toolListAccounts:     `{}`,
	toolListFolders:      `{"account_id":"mine"}`,
	toolListMessages:     `{"folder_id":"f-mine"}`,
	toolSearchMessages:   `{"query":"x","folder_id":"f-mine"}`,
	toolGetMessage:       `{"message_id":"m-mine"}`,
	toolGetThread:        `{"message_id":"m-mine"}`,
	toolGetAttachment:    `{"message_id":"m-mine","filename":"a.txt"}`,
	toolSearchContacts:   `{"query":"x"}`,
	toolCreateDraft:      `{"from":"mine@x.test","subject":"s","body":"b"}`,
	toolCreateReplyDraft: `{"message_id":"m-mine","body":"b"}`,
	toolUpdateDraft:      `{"draft_id":"d-mine","body":"b"}`,
	toolMarkMessages:     `{"message_ids":["m-mine"],"read":true}`,
	toolMoveMessages:     `{"message_ids":["m-mine"],"folder_id":"f-mine"}`,
	toolArchiveMessages:  `{"message_ids":["m-mine"]}`,
	toolTrashMessages:    `{"message_ids":["m-mine"]}`,
}

func TestLevels(t *testing.T) {
	for level, offered := range map[Level]int{LevelRead: 8, LevelDrafts: 11, LevelOrganize: 15, "nonsense": 0} {
		if got := len(toolsFor(level)); got != offered {
			t.Errorf("%s offers %d tools, want %d", level, got, offered)
		}
	}
	for _, level := range levels {
		b, host := newTestBridge(t, level, "mine")
		if got := len(handler{b}.Tools()); got != len(toolsFor(level)) {
			t.Errorf("%s: %d tools listed", level, got)
		}
		for _, tool := range allTools() {
			host.reached = nil
			_, err := call(b, tool.Name, validCalls[tool.Name])
			if allowed := level.allows(tool.level); (err == nil) != allowed {
				t.Errorf("%s: %s error = %v", level, tool.Name, err)
			}
			if !level.allows(tool.level) && len(host.reached) > 0 {
				t.Errorf("%s: %s reached the mail: %v", level, tool.Name, host.reached)
			}
		}
	}
}

// Every way to name mail of an account the user has not chosen must fail
// before anything is loaded or changed.
func TestOtherAccountsStayHidden(t *testing.T) {
	b, host := newTestBridge(t, LevelOrganize, "mine")
	covered := map[string]bool{toolListAccounts: true, toolSearchContacts: true}
	for _, c := range [][2]string{
		{toolListFolders, `{"account_id":"other"}`},
		{toolListMessages, `{"folder_id":"f-other"}`},
		{toolSearchMessages, `{"query":"x","account_id":"other"}`},
		{toolSearchMessages, `{"query":"x","folder_id":"f-other"}`},
		{toolSearchMessages, `{"query":"x","folder_id":"f-other","on_server":true}`},
		{toolGetMessage, `{"message_id":"m-other"}`},
		{toolGetMessage, `{"message_id":"server:f-other:1"}`},
		{toolGetThread, `{"message_id":"m-other"}`},
		{toolGetAttachment, `{"message_id":"m-other","filename":"a.txt"}`},
		{toolGetAttachment, `{"message_id":"server:f-other:1","filename":"a.txt"}`},
		{toolCreateDraft, `{"from":"other@x.test","subject":"s","body":"b"}`},
		{toolCreateReplyDraft, `{"message_id":"m-other","body":"b"}`},
		{toolUpdateDraft, `{"draft_id":"d-other","body":"b"}`},
		{toolUpdateDraft, `{"draft_id":"m-other","body":"b"}`},
		{toolMarkMessages, `{"message_ids":["m-mine","m-other"],"read":true}`},
		{toolMoveMessages, `{"message_ids":["m-other"],"folder_id":"f-mine"}`},
		{toolMoveMessages, `{"message_ids":["m-mine"],"folder_id":"f-other"}`},
		{toolArchiveMessages, `{"message_ids":["m-mine","m-other"]}`},
		{toolTrashMessages, `{"message_ids":["server:f-other:1"]}`},
	} {
		covered[c[0]] = true
		host.reached = nil
		if result, err := call(b, c[0], c[1]); err == nil || len(host.reached) > 0 {
			t.Errorf("%s %s: result %s, error %v, reached %v", c[0], c[1], result, err, host.reached)
		}
	}
	for _, tool := range allTools() {
		if !covered[tool.Name] {
			t.Errorf("%s is not checked here", tool.Name)
		}
	}

	if result, err := call(b, toolListAccounts, `{}`); err != nil || strings.Contains(result, "other") {
		t.Errorf("accounts: %s, %v", result, err)
	}
	// Without a folder the chosen accounts have to be named explicitly
	if _, err := call(b, toolListMessages, `{}`); err != nil || !slices.Equal(host.filter.AccountIDs, []string{"mine"}) {
		t.Errorf("list: %+v, %v", host.filter, err)
	}
	if _, err := call(b, toolSearchMessages, `{"query":"x"}`); err != nil || !slices.Equal(host.search.AccountIDs, []string{"mine"}) {
		t.Errorf("search: %+v, %v", host.search, err)
	}
}

func TestNothingWithoutChosenAccount(t *testing.T) {
	b, host := newTestBridge(t, LevelOrganize)
	for _, tool := range allTools() {
		if _, err := call(b, tool.Name, validCalls[tool.Name]); !errors.Is(err, errNoAccounts) {
			t.Errorf("%s: error = %v", tool.Name, err)
		}
	}
	// An account that no longer exists does not open anything either
	if err := b.Mcp_SetAccounts([]string{"gone", ""}); err != nil {
		t.Fatal(err)
	}
	if _, err := call(b, toolListMessages, `{}`); !errors.Is(err, errNoAccounts) || len(host.reached) > 0 {
		t.Errorf("error = %v, reached %v", err, host.reached)
	}
}

func TestSettings(t *testing.T) {
	b, host := newTestBridge(t, LevelDrafts, "other")
	got, err := b.Mcp_GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	if got.Level != "drafts" || len(got.Accounts) != 2 || got.Accounts[0].Allowed || !got.Accounts[1].Allowed || !strings.HasSuffix(got.Command, " --mcp") {
		t.Errorf("settings = %+v", got)
	}
	if err := b.Mcp_SetLevel("everything"); err == nil {
		t.Error("an unknown level was accepted")
	}

	host.disabled = true
	if got, err := b.Mcp_GetSettings(); err != nil || len(got.Accounts) > 0 {
		t.Errorf("disabled: %+v, %v", got, err)
	}
	if b.Mcp_SetLevel("read") == nil || b.Mcp_SetAccounts(nil) == nil {
		t.Error("settings can be changed while disabled")
	}
	if _, err := call(b, toolListAccounts, `{}`); !errors.Is(err, protocol.ErrUnavailable) {
		t.Errorf("call while disabled: %v", err)
	}
}

// The default has to be the most careful choice.
func TestDefaults(t *testing.T) {
	host := &fakeHost{}
	b := NewMcpBridge(McpBridgeDeps{SettingsStore: host, Paths: &platform.Paths{Data: t.TempDir()}, Core: fakeCore{host}})
	got, err := b.Mcp_GetSettings()
	if err != nil {
		t.Fatal(err)
	}
	defer b.store.Close()
	if got.Level != "read" || got.Accounts[0].Allowed || got.Accounts[1].Allowed {
		t.Errorf("defaults = %+v", got)
	}
}

func TestCallErrors(t *testing.T) {
	b, host := newTestBridge(t, LevelOrganize, "mine", "other")
	for name, c := range map[string][2]string{
		"unknown tool":      {"send_message", `{}`},
		"unknown parameter": {toolGetMessage, `{"id":"m-mine"}`},
		"unknown message":   {toolGetMessage, `{"message_id":"nope"}`},
		"no message ID":     {toolGetMessage, `{}`},
		"bad server ID":     {toolGetMessage, `{"message_id":"server:nope:x"}`},
		"unknown folder":    {toolListMessages, `{"folder_id":"nope"}`},
		"unknown filter":    {toolListMessages, `{"filter":"all"}`},
		"empty query":       {toolSearchMessages, `{"query":" "}`},
		"offset on server":  {toolSearchMessages, `{"query":"x","on_server":true,"offset":5}`},
		"folder mismatch":   {toolSearchMessages, `{"query":"x","account_id":"mine","folder_id":"f-other"}`},
		"no messages":       {toolTrashMessages, `{"message_ids":[]}`},
		"too many":          {toolTrashMessages, `{"message_ids":["m-mine"` + strings.Repeat(`,"m-mine"`, maxBatch) + `]}`},
		"nothing to mark":   {toolMarkMessages, `{"message_ids":["m-mine"]}`},
		"unknown mode":      {toolCreateReplyDraft, `{"message_id":"m-mine","mode":"send","body":""}`},
		"header injection":  {toolCreateDraft, `{"from":"mine@x.test","to":["a@x.test\r\nBcc: b@x.test"],"subject":"","body":""}`},
	} {
		if result, err := call(b, c[0], c[1]); err == nil {
			t.Errorf("%s: no error, got %s", name, result)
		}
	}

	// A crash in a tool must reach the agent as an error, not as empty success.
	host.Mail = nil
	b.deps.Core = panicking{fakeCore{host}}
	if result, err := call(b, toolListAccounts, `{}`); err == nil {
		t.Errorf("panic was reported as success: %s", result)
	}
}

type panicking struct{ fakeCore }

func (panicking) Mail() coreapi.Mail { panic("boom") }

func TestReading(t *testing.T) {
	b, host := newTestBridge(t, LevelRead, "mine")
	if result, err := call(b, toolGetMessage, `{"message_id":"m-mine"}`); err != nil || !strings.Contains(result, `"body":"text"`) || !strings.Contains(result, "a.txt") {
		t.Errorf("message: %s, %v", result, err)
	}
	if result, err := call(b, toolGetThread, `{"message_id":"server:f-mine:1"}`); err != nil || strings.Count(result, `"body":"text"`) != 2 {
		t.Errorf("thread: %s, %v", result, err)
	}
	if result, err := call(b, toolListMessages, `{"limit":2}`); err != nil || !strings.Contains(result, `"next_offset":2`) {
		t.Errorf("list: %s, %v", result, err)
	}
	result, err := call(b, toolSearchMessages, `{"query":"x","on_server":true}`)
	if err != nil || !strings.Contains(result, "server:f-mine:7") || !strings.Contains(result, "more results") || !strings.Contains(result, "Old") || strings.Contains(result, "next_offset") {
		t.Errorf("server search: %s, %v", result, err)
	}
	if result, err := call(b, toolSearchContacts, `{"query":"b"}`); err != nil || !strings.Contains(result, "bea@x.test") {
		t.Errorf("contacts: %s, %v", result, err)
	}

	host.encrypted, host.reached = true, nil
	if result, err := call(b, toolGetMessage, `{"message_id":"m-mine"}`); err != nil || !strings.Contains(result, "encrypted") {
		t.Errorf("encrypted message: %s, %v", result, err)
	}
	if _, err := call(b, toolGetAttachment, `{"message_id":"m-mine","filename":"a.txt"}`); err == nil || slices.Contains(host.reached, "attachment m-mine") {
		t.Errorf("attachment of an encrypted message: %v", err)
	}
}

func TestReadableBody(t *testing.T) {
	body, note := readableBody(&coreapi.Message{BodyText: "\r\n" + strings.Repeat("ä", 30)}, 10)
	if body != strings.Repeat("ä", 10) || !strings.Contains(note, "10 of 30") {
		t.Errorf("body = %q, note = %q", body, note)
	}
	if body, note := readableBody(&coreapi.Message{BodyText: "a\r\nb"}, 10); body != "a\nb" || note != "" {
		t.Errorf("body = %q, note = %q", body, note)
	}
}

func TestSender(t *testing.T) {
	b, host := newTestBridge(t, LevelDrafts, "mine", "other")
	create := func(from string) error {
		_, err := call(b, toolCreateDraft, `{"from":"`+from+`","to":["Jürgen <j@x.test>"],"subject":"s","body":"b"}`)
		return err
	}
	if err := create(""); err == nil {
		t.Error("two accounts: the sender must be asked for")
	}
	if err := create("Someone <OTHER@x.test>"); err != nil || host.draft.AccountID != "other" || host.draft.From != "other@x.test" {
		t.Errorf("chosen sender: %+v, %v", host.draft, err)
	}
	if want := []coreapi.Address{{Name: "Jürgen", Email: "j@x.test"}}; !slices.Equal(host.draft.To, want) || host.draft.Cc != nil {
		t.Errorf("recipients = %+v, cc %+v", host.draft.To, host.draft.Cc)
	}
	host.receivers = []string{"other"}
	if err := create(""); err != nil || host.draft.AccountID != "mine" {
		t.Errorf("only one account can send: %+v, %v", host.draft, err)
	}
	for _, from := range []string{"other@x.test", "boss@x.test", "nonsense"} {
		if err := create(from); err == nil {
			t.Errorf("%q was accepted as sender", from)
		}
	}
}

func TestToolDefinitions(t *testing.T) {
	seen := map[string]bool{}
	for _, tool := range allTools() {
		if seen[tool.Name] {
			t.Errorf("%s is defined twice", tool.Name)
		}
		seen[tool.Name] = true
		if strings.Contains(tool.Name, "send") || strings.Contains(tool.Name, "delete") {
			t.Errorf("%s: agents must not send or permanently delete mail", tool.Name)
		}
		if tool.Annotations.ReadOnlyHint != (tool.level == LevelRead) {
			t.Errorf("%s: level %s does not fit the read-only hint", tool.Name, tool.level)
		}
		properties := tool.InputSchema["properties"].(map[string]any)
		required, _ := tool.InputSchema["required"].([]string)
		for _, name := range required {
			if _, ok := properties[name]; !ok {
				t.Errorf("%s requires undefined parameter %s", tool.Name, name)
			}
		}
	}
}

func TestFindAttachment(t *testing.T) {
	attachments := []coreapi.Attachment{
		{Filename: "invoice.pdf.exe", Size: 10, Dangerous: true},
		{Filename: "film.mp4", Size: maxAttachment + 1},
		{Filename: "scan.pdf", Size: 10},
		{Filename: "scan.pdf", Size: 20},
	}
	for filename, want := range map[string]string{
		"invoice.pdf.exe": "run programs",
		"film.mp4":        "larger than 20 MB",
		"other.pdf":       "no attachment",
		"":                "no attachment",
	} {
		if _, _, err := findAttachment(attachments, filename); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error = %v, want %q", filename, err, want)
		}
	}
	if att, count, err := findAttachment(attachments, "scan.pdf"); err != nil || att.Size != 10 || count != 2 {
		t.Errorf("scan.pdf = %+v, %d, %v", att, count, err)
	}
}

func TestAttachmentResult(t *testing.T) {
	png := "\x89PNG\r\n\x1a\n rest"
	cases := []struct {
		name, declared, content string
		mimeType, block, text   string
	}{
		{"scan.dat", "application/octet-stream", "%PDF-1.7 x", "application/pdf", "resource", ""},
		{"photo.jpg", "image/jpeg", png, "image/png", "image", ""},
		{"list.csv", "text/csv; charset=x", "Titel;St\xfcck\r\nA;2", "text/csv", "text", "Titel;Stück\nA;2"},
		{"utf8.txt", "text/plain", "\xef\xbb\xbfgrün", "text/plain", "text", "grün"},
		{"utf16.txt", "text/plain", "a\x00b\x00", "text/plain", "resource", ""},
		{"long.txt", "text/plain", strings.Repeat("a", maxBody+1), "text/plain", "resource", ""},
		{"bom.txt", "text/plain", "\xef\xbb\xbf", "text/plain", "resource", ""},
		{"empty.txt", "text/plain", "", "text/plain", "resource", ""},
		{"noname", "", "\x01\x02", "application/octet-stream", "resource", ""},
	}
	for _, tc := range cases {
		mimeType := contentType(tc.name, tc.declared, []byte(tc.content))
		if mimeType != tc.mimeType {
			t.Errorf("%s: type = %s, want %s", tc.name, mimeType, tc.mimeType)
		}
		result, err := attachmentResult(attachmentHeader{attachmentInfo: attachmentInfo{ContentType: mimeType}}, "aerion://x", []byte(tc.content))
		if err != nil {
			t.Fatal(err)
		}
		block := result.([]protocol.Content)[1]
		if block.Type != tc.block || block.Text != tc.text {
			t.Errorf("%s: block %s %.40q, want %s %q", tc.name, block.Type, block.Text, tc.block, tc.text)
		}
	}
}

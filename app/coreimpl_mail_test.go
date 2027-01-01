package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	extmcpbe "github.com/hkdb/aerion/extensions/mcp/backend"
	"github.com/hkdb/aerion/extensions/mcp/protocol"
	"github.com/hkdb/aerion/internal/account"
	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
	"github.com/hkdb/aerion/internal/database"
	"github.com/hkdb/aerion/internal/draft"
	extmail "github.com/hkdb/aerion/internal/extensions/mail"
	"github.com/hkdb/aerion/internal/folder"
	"github.com/hkdb/aerion/internal/message"
	"github.com/hkdb/aerion/internal/platform"
	"github.com/hkdb/aerion/internal/settings"
	"github.com/hkdb/aerion/internal/smtp"
)

// newCoreAPIApp: an App on the stores of newResolveOps plus settings and the
// MCP extension, wired as in Startup.
func newCoreAPIApp(t *testing.T) *App {
	t.Helper()
	ops, _, _ := newResolveOps(t)
	db, err := database.Open(filepath.Join(t.TempDir(), "settings.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	a := &App{
		ctx:             context.Background(),
		paths:           &platform.Paths{Data: t.TempDir()},
		accountStore:    ops.accountStore,
		folderStore:     ops.folderStore,
		messageStore:    ops.messageStore,
		draftStore:      ops.draftStore,
		draftOps:        *ops,
		settingsStore:   settings.NewStore(db),
		attachmentStore: message.NewAttachmentStore(db),
		mailAPI:         extmail.NewAPI(ops.messageStore, ops.folderStore),
		mcpExt:          extmcpbe.NewExtension(),
	}
	a.knownExtensions = []coreapi.Extension{a.mcpExt}
	a.initMcpExtension()
	return a
}

func (a *App) testCore() coreapi.Core { return newCoreForExtension(a, a.mcpExt) }

func seedCoreMessage(t *testing.T, a *App, m message.Message) {
	t.Helper()
	if m.AccountID == "" {
		m.AccountID = "acct"
	}
	if m.Date.IsZero() {
		m.Date = time.Now()
	}
	m.Date = m.Date.UTC().Round(0) // as the sync stores it
	m.BodyFetched = true
	if m.MessageID == "" {
		m.MessageID = "<" + m.ID + "@x.test>"
	}
	if err := a.messageStore.Create(&m); err != nil {
		t.Fatal(err)
	}
	// Create does not store the encryption flags, the body update does.
	if err := a.messageStore.UpdateBodiesBatch([]message.BodyUpdate{{
		MessageID: m.ID, BodyHTML: m.BodyHTML, BodyText: m.BodyText, HasAttachments: m.HasAttachments,
		SMIMEEncrypted: m.SMIMEEncrypted, PGPEncrypted: m.PGPEncrypted,
	}}); err != nil {
		t.Fatal(err)
	}
}

// addTestAccount creates an account with an inbox and returns both IDs.
func addTestAccount(t *testing.T, a *App, address string, receiveOnly bool) (accountID, inboxID string) {
	t.Helper()
	acc, err := a.accountStore.Create(&account.AccountConfig{
		Name: address, DisplayName: "Name of " + address, Email: address, IMAPHost: "imap", SMTPHost: "smtp",
		Username: address, NoOutgoingServer: receiveOnly,
	})
	if err != nil {
		t.Fatal(err)
	}
	inbox := &folder.Folder{ID: "inbox-" + acc.ID, AccountID: acc.ID, Name: "INBOX", Path: "INBOX", Type: folder.TypeInbox}
	if err := a.folderStore.Create(inbox); err != nil {
		t.Fatal(err)
	}
	return acc.ID, inbox.ID
}

func TestCoreMailReads(t *testing.T) {
	a := newCoreAPIApp(t)
	mail := a.testCore().Mail()
	seedCoreMessage(t, a, message.Message{ID: "m1", FolderID: "f-inbox", UID: 1, FromName: "Bea", FromEmail: "bea@x.test", BodyHTML: "<p>Total: <b>12 &amp; 3</b></p>"})
	seedCoreMessage(t, a, message.Message{ID: "m2", FolderID: "f-inbox", UID: 2, BodyText: "leaked", BodyHTML: "leaked", PGPEncrypted: true})

	msg, err := mail.LoadMessage("m1")
	if err != nil || strings.TrimSpace(msg.BodyText) != "Total: 12 & 3" || msg.From.Email != "bea@x.test" || msg.Encrypted {
		t.Errorf("message = %+v, %v", msg, err)
	}
	if same, err := mail.LoadServerMessage("f-inbox", 1); err != nil || same == nil || same.ID != "m1" {
		t.Errorf("by UID: %+v, %v", same, err)
	}
	if secret, err := mail.LoadMessage("m2"); err != nil || !secret.Encrypted || secret.BodyText+secret.BodyHTML != "" {
		t.Errorf("encrypted message: %+v, %v", secret, err)
	}
	if _, err := mail.ReadAttachment(context.Background(), "m2", "a.pdf"); err == nil || !strings.Contains(err.Error(), "encrypted") {
		t.Errorf("attachment of an encrypted message: %v", err)
	}
	if none, err := mail.LoadMessage("nope"); err != nil || none != nil {
		t.Errorf("unknown message: %+v, %v", none, err)
	}
	if thread, err := mail.ListThread("m1"); err != nil || len(thread) != 1 || thread[0].ID != "m1" {
		t.Errorf("thread: %+v, %v", thread, err)
	}
	if stored, err := a.messageStore.Get("m1"); err != nil || stored.IsRead {
		t.Errorf("reading must not mark as read: %+v, %v", stored, err)
	}
}

func TestListConversationsMergesInboxes(t *testing.T) {
	a := newCoreAPIApp(t)
	mail := a.testCore().Mail()
	second, secondInbox := addTestAccount(t, a, "b@x.test", false)
	now := time.Now()
	for i, m := range []message.Message{
		{ID: "a-new", FolderID: "f-inbox"}, {ID: "b-new", AccountID: second, FolderID: secondInbox},
		{ID: "a-old", FolderID: "f-inbox"}, {ID: "b-old", AccountID: second, FolderID: secondInbox},
	} {
		m.UID, m.Subject, m.Date = uint32(i+1), m.ID, now.Add(-time.Duration(i)*time.Hour)
		seedCoreMessage(t, a, m)
	}
	list := func(filter coreapi.ConversationFilter) string {
		t.Helper()
		found, err := mail.ListConversations(filter)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, c := range found {
			ids = append(ids, c.MessageIDs...)
			if c.AccountID == "" || c.AccountName == "" || c.FolderID == "" {
				t.Errorf("incomplete: %+v", c)
			}
		}
		return strings.Join(ids, " ")
	}
	both := []string{"acct", second}
	for _, tc := range []struct {
		filter coreapi.ConversationFilter
		want   string
	}{
		{coreapi.ConversationFilter{AccountIDs: both, Limit: 3}, "a-new b-new a-old"},
		{coreapi.ConversationFilter{AccountIDs: both, Limit: 3, Offset: 3}, "b-old"},
		{coreapi.ConversationFilter{AccountIDs: both, Limit: 3, Offset: 9}, ""},
		{coreapi.ConversationFilter{AccountIDs: []string{second}, Limit: 9}, "b-new b-old"},
		{coreapi.ConversationFilter{AccountIDs: both, FolderID: "f-inbox", Limit: 1}, "a-new"},
		{coreapi.ConversationFilter{Limit: 9}, ""}, // no account named: nothing, not everything
	} {
		if got := list(tc.filter); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.filter, got, tc.want)
		}
	}
	for _, accounts := range [][]string{nil, {""}} {
		result, err := mail.SearchConversations(context.Background(), coreapi.ConversationSearch{Query: "new", AccountIDs: accounts, Limit: 9})
		if err != nil || len(result.Conversations) > 0 {
			t.Errorf("search without an account: %+v, %v", result, err)
		}
	}
}

// Refusals have to come before anything is changed on the server; this App has
// no connection, so getting further would crash.
func TestCoreMailChangeRefusals(t *testing.T) {
	a := newCoreAPIApp(t)
	mail := a.testCore().Mail()
	if err := a.folderStore.Create(&folder.Folder{ID: "f-trash", AccountID: "acct", Name: "Trash", Path: "Trash", Type: folder.TypeTrash}); err != nil {
		t.Fatal(err)
	}
	seedCoreMessage(t, a, message.Message{ID: "m1", FolderID: "f-inbox", UID: 1})
	seedCoreMessage(t, a, message.Message{ID: "gone", FolderID: "f-trash", UID: 1})
	seen := true
	for name, err := range map[string]error{
		"unknown message":        mail.TrashMessages([]string{"m1", "nope"}),
		"already in the trash":   mail.TrashMessages([]string{"m1", "gone"}),
		"no archive folder":      mail.ArchiveMessages([]string{"m1"}),
		"unknown folder":         mail.MoveMessages([]string{"m1"}, "nope"),
		"already in the folder":  mail.MoveMessages([]string{"m1"}, "f-inbox"),
		"flags, unknown message": mail.SetFlags([]string{"nope"}, coreapi.FlagChange{Seen: &seen}),
	} {
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestListAccounts(t *testing.T) {
	a := newCoreAPIApp(t)
	addTestAccount(t, a, "in@x.test", true)
	accounts, err := a.testCore().Mail().ListAccounts()
	if err != nil || len(accounts) != 2 {
		t.Fatalf("accounts = %+v, %v", accounts, err)
	}
	for _, acc := range accounts {
		if acc.ReceiveOnly != (acc.Email == "in@x.test") {
			t.Errorf("receive-only: %+v", acc)
		}
		if len(acc.Senders) != 1 || !acc.Senders[0].IsDefault || acc.Senders[0].Email != acc.Email {
			t.Errorf("senders: %+v", acc)
		}
	}
}

func TestComposeSender(t *testing.T) {
	a := newCoreAPIApp(t)
	for _, from := range []string{"", "A@x.test"} {
		if sender, err := a.composeSender("acct", from, false); err != nil || sender.Address != "a@x.test" {
			t.Errorf("%q: %+v, %v", from, sender, err)
		}
	}
	if _, err := a.composeSender("acct", "boss@x.test", false); err == nil {
		t.Error("a foreign sender was accepted")
	}
	if sender, err := a.composeSender("acct", "boss@x.test", true); err != nil || sender.Address != "a@x.test" {
		t.Errorf("fallback: %+v, %v", sender, err)
	}
}

func TestDraftTextToHTML(t *testing.T) {
	for text, want := range map[string]string{
		"":                     "<p></p>",
		"one\r\ntwo\n\nthree":  "<p>one<br>two</p><p>three</p>",
		"a <script>\n \n\n& b": "<p>a &lt;script&gt;</p><p>&amp; b</p>",
	} {
		if got := draftTextToHTML(text); got != want {
			t.Errorf("draftTextToHTML(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestSetDraftBodyKeepsQuote(t *testing.T) {
	const (
		replyHTML   = `<p>On Mon, Bea wrote:</p><blockquote type="cite"><p>Hi</p></blockquote>`
		replyText   = "On Mon, Bea wrote:\n> Hi"
		forwardHTML = `<p>---------- Forwarded message ----------<br>From: Bea</p><p></p><p>Hi</p>`
		forwardText = "---------- Forwarded message ----------\nFrom: Bea\n\nHi"
	)
	cases := []struct{ name, html, text, wantHTML, wantText string }{
		{"new message", "<p>old</p>", "old", "<p>new</p>", "new"},
		{"reply", "<p></p><p></p>" + replyHTML, "\n\n" + replyText, "<p>new</p><p></p>" + replyHTML, "new\n\n" + replyText},
		{"reply with text", "<p>old</p><p></p>" + replyHTML, "old\n\n" + replyText, "<p>new</p><p></p>" + replyHTML, "new\n\n" + replyText},
		{"forward", "<p></p><p></p>" + forwardHTML, "\n\n" + forwardText, "<p>new</p><p></p>" + forwardHTML, "new\n\n" + forwardText},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			msg := &smtp.ComposeMessage{HTMLBody: tc.html, TextBody: tc.text}
			setDraftBody(msg, "new")
			if msg.HTMLBody != tc.wantHTML {
				t.Errorf("HTML = %q, want %q", msg.HTMLBody, tc.wantHTML)
			}
			if msg.TextBody != tc.wantText {
				t.Errorf("text = %q, want %q", msg.TextBody, tc.wantText)
			}
		})
	}
}

func TestSetDraftRecipients(t *testing.T) {
	msg := &smtp.ComposeMessage{To: []smtp.Address{{Address: "old@x.test"}}, Cc: []smtp.Address{{Address: "cc@x.test"}}, Bcc: []smtp.Address{{Address: "bcc@x.test"}}}
	setDraftRecipients(msg, []coreapi.Address{{Name: "Jürgen", Email: "j@x.test"}}, []coreapi.Address{}, nil)
	if len(msg.To) != 1 || msg.To[0] != (smtp.Address{Name: "Jürgen", Address: "j@x.test"}) || len(msg.Cc) != 0 || len(msg.Bcc) != 1 {
		t.Errorf("recipients = %+v / %+v / %+v", msg.To, msg.Cc, msg.Bcc)
	}
}

func TestCleanSubject(t *testing.T) {
	if got := cleanSubject("Hi\r\nBcc: b@x.test"); got != "Hi Bcc: b@x.test" {
		t.Errorf("cleanSubject = %q", got)
	}
}

func TestFindDraftToChange(t *testing.T) {
	a := newCoreAPIApp(t)
	seedCoreMessage(t, a, message.Message{ID: "inbox", FolderID: "f-inbox", UID: 1})
	seedCoreMessage(t, a, message.Message{ID: "webmail", FolderID: "f-drafts", UID: 2, BodyText: "text", FromEmail: "a@x.test"})
	seedCoreMessage(t, a, message.Message{ID: "attached", FolderID: "f-drafts", UID: 3, BodyText: "text", HasAttachments: true})
	seedCoreMessage(t, a, message.Message{ID: "encrypted", FolderID: "f-drafts", UID: 4, BodyText: "text", SMIMEEncrypted: true})
	seedCoreMessage(t, a, message.Message{ID: "unreadable", FolderID: "f-drafts", UID: 5})
	if err := a.draftStore.Create(&draft.Draft{ID: "row", AccountID: "acct", Encrypted: true, SyncStatus: draft.SyncStatusPending}); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"inbox", "attached", "encrypted", "unreadable", "row", "nope", ""} {
		if _, _, err := a.findDraftToChange(id); err == nil {
			t.Errorf("%q must be refused", id)
		}
	}
	d, serverCopy, err := a.findDraftToChange("webmail")
	if err != nil {
		t.Fatal(err)
	}
	if d.BodyText != "text" || serverCopy == nil || serverCopy.ID != "webmail" {
		t.Errorf("draft = %+v, server copy = %+v", d, serverCopy)
	}
	// By the draft row the synced copy is found as well
	if _, serverCopy, err := a.findDraftToChange(d.ID); err != nil || serverCopy == nil || serverCopy.ID != "webmail" {
		t.Errorf("by row: %+v, %v", serverCopy, err)
	}
}

func TestGetDraft(t *testing.T) {
	a := newCoreAPIApp(t)
	for _, d := range []*draft.Draft{
		{ID: "open", AccountID: "acct", Subject: "s", SyncStatus: draft.SyncStatusSynced},
		{ID: "secret", AccountID: "acct", Subject: "s", Encrypted: true, SyncStatus: draft.SyncStatusPending},
	} {
		if err := a.draftStore.Create(d); err != nil {
			t.Fatal(err)
		}
	}
	drafts := a.testCore().Drafts()
	if d, err := drafts.GetDraft("open"); err != nil || d.AccountID != "acct" || d.Subject != "s" || !d.OnServer {
		t.Errorf("draft = %+v, %v", d, err)
	}
	if d, err := drafts.GetDraft("secret"); err != nil || d.AccountID != "acct" || d.Subject != "" {
		t.Errorf("encrypted draft = %+v, %v", d, err)
	}
	if d, err := drafts.GetDraft("nope"); err != nil || d != nil {
		t.Errorf("unknown draft = %+v, %v", d, err)
	}
}

// From the switch in the settings through the socket to the stores.
func TestMcpExtensionEndToEnd(t *testing.T) {
	dir, err := os.MkdirTemp("", "mcp") // socket paths have to be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("XDG_RUNTIME_DIR", dir)

	a := newCoreAPIApp(t)
	t.Cleanup(a.stopExtensions)
	_, secondInbox := addTestAccount(t, a, "b@x.test", false)
	seedCoreMessage(t, a, message.Message{ID: "m1", FolderID: "f-inbox", UID: 1, BodyText: "hello"})
	call := func(tool, arguments string) (string, error) {
		content, err := protocol.Call(context.Background(), tool, json.RawMessage(arguments))
		if err != nil {
			return "", err
		}
		return content[0].Text, nil
	}

	a.startExtensions() // off by default
	if _, err := call("list_accounts", `{}`); !errors.Is(err, protocol.ErrUnavailable) {
		t.Fatalf("disabled: %v", err)
	}
	if err := a.SetExtensionEnabled("mcp", true); err != nil {
		t.Fatal(err)
	}
	if tools, err := protocol.List(context.Background()); err != nil || len(tools) != 11 {
		t.Errorf("tools = %d, %v", len(tools), err)
	}
	if _, err := call("get_message", `{"message_id":"m1"}`); err == nil || !strings.Contains(err.Error(), "not chosen any account") {
		t.Errorf("no account chosen: %v", err)
	}
	if err := a.Mcp_SetAccounts([]string{"acct"}); err != nil {
		t.Fatal(err)
	}
	if text, err := call("get_message", `{"message_id":"m1"}`); err != nil || !strings.Contains(text, `"body":"hello"`) {
		t.Errorf("message: %s, %v", text, err)
	}
	if text, err := call("list_messages", `{}`); err != nil || !strings.Contains(text, "m1") {
		t.Errorf("list: %s, %v", text, err)
	}
	if _, err := call("list_messages", `{"folder_id":"`+secondInbox+`"}`); err == nil {
		t.Error("the other account is visible")
	}
	if _, err := call("trash_messages", `{"message_ids":["m1"]}`); err == nil || !strings.Contains(err.Error(), "does not allow") {
		t.Errorf("level read: %v", err)
	}

	// As after a restart: settings stay, and quitting closes the socket
	a.stopExtensions()
	if _, err := call("list_accounts", `{}`); !errors.Is(err, protocol.ErrUnavailable) {
		t.Errorf("stopped: %v", err)
	}
	a.startExtensions()
	if text, err := call("list_accounts", `{}`); err != nil || !strings.Contains(text, "a@x.test") || strings.Contains(text, "b@x.test") {
		t.Errorf("restarted: %s, %v", text, err)
	}
	if err := a.SetExtensionEnabled("mcp", false); err != nil {
		t.Fatal(err)
	}
	if _, err := call("list_accounts", `{}`); !errors.Is(err, protocol.ErrUnavailable) {
		t.Errorf("switched off: %v", err)
	}
}

type publisher struct{ coreapi.Extension }

func (publisher) Manifest() coreapi.Manifest { return coreapi.Manifest{ID: "calendar"} }
func (publisher) Published() any             { return "handle" }

func TestPublishedExtension(t *testing.T) {
	a := newCoreAPIApp(t)
	a.knownExtensions = append(a.knownExtensions, publisher{})
	if handle, ok := a.testCore().Extension("calendar"); ok || handle != nil {
		t.Errorf("disabled: %v", handle)
	}
	for _, id := range []string{"calendar", "contacts", "mcp"} {
		if err := a.settingsStore.SetExtensionEnabled(id, true); err != nil {
			t.Fatal(err)
		}
	}
	if handle, ok := a.testCore().Extension("calendar"); !ok || handle != "handle" {
		t.Errorf("enabled: %v, %t", handle, ok)
	}
	for _, id := range []string{"contacts", "mcp", "nope"} { // unknown here, publishes nothing, does not exist
		if handle, ok := a.testCore().Extension(id); ok || handle != nil {
			t.Errorf("%s: %v", id, handle)
		}
	}
}

func TestExtensionThatCannotStartStaysOff(t *testing.T) {
	a := newCoreAPIApp(t)
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	a.paths.Data = blocked // its database cannot be created there
	if err := a.SetExtensionEnabled("mcp", true); err == nil {
		t.Fatal("no error")
	}
	if enabled, err := a.IsExtensionEnabled("mcp"); err != nil || enabled {
		t.Errorf("enabled = %v, %v", enabled, err)
	}
}

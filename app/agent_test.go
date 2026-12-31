package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hkdb/aerion/internal/account"
	"github.com/hkdb/aerion/internal/database"
	"github.com/hkdb/aerion/internal/draft"
	"github.com/hkdb/aerion/internal/mcp"
	"github.com/hkdb/aerion/internal/message"
	"github.com/hkdb/aerion/internal/settings"
	"github.com/hkdb/aerion/internal/smtp"
)

// newAgentApp: an App on the stores of newResolveOps plus settings and two
// sender addresses.
func newAgentApp(t *testing.T, level string) *App {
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
		accountStore:    ops.accountStore,
		folderStore:     ops.folderStore,
		messageStore:    ops.messageStore,
		draftStore:      ops.draftStore,
		draftOps:        *ops,
		settingsStore:   settings.NewStore(db),
		attachmentStore: message.NewAttachmentStore(db),
	}
	if err := a.settingsStore.SetAgentAccess(level); err != nil {
		t.Fatal(err)
	}
	return a
}

func seedAgentMessage(t *testing.T, a *App, m message.Message) {
	t.Helper()
	m.AccountID, m.BodyFetched, m.Date = "acct", true, time.Now()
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

func agentCall(a *App, tool, arguments string) (string, error) {
	result, err := a.handleAgentCall(context.Background(), tool, json.RawMessage(arguments))
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(result)
	return string(data), err
}

func TestAgentAccessLevels(t *testing.T) {
	cases := []struct {
		level             string
		canRead, organize bool
	}{
		{settings.AgentAccessOff, false, false},
		{settings.AgentAccessDrafts, true, false},
		{settings.AgentAccessOrganize, true, true},
	}
	for _, tc := range cases {
		a := newAgentApp(t, tc.level)
		if _, err := agentCall(a, mcp.ToolListAccounts, `{}`); (err == nil) != tc.canRead {
			t.Errorf("%s: list_accounts error = %v", tc.level, err)
		}
		// Empty IDs: an allowed call gets as far as complaining about them.
		for _, tool := range mcp.Tools() {
			if !tool.Organize {
				continue
			}
			_, err := agentCall(a, tool.Name, `{"message_ids":[]}`)
			if err == nil {
				t.Fatalf("%s: %s accepted no messages", tc.level, tool.Name)
			}
			denied := strings.Contains(err.Error(), "drafts only") || strings.Contains(err.Error(), "cannot reach")
			if denied == tc.organize {
				t.Errorf("%s: %s error = %v", tc.level, tool.Name, err)
			}
		}
	}
}

func TestAgentCallErrors(t *testing.T) {
	a := newAgentApp(t, settings.AgentAccessDrafts)
	for name, call := range map[string][2]string{
		"unknown tool":      {"send_message", `{}`},
		"unknown parameter": {mcp.ToolGetMessage, `{"id":"m1"}`},
		"unknown message":   {mcp.ToolGetMessage, `{"message_id":"nope"}`},
		"bad server ID":     {mcp.ToolGetMessage, `{"message_id":"server:nope:x"}`},
		"unknown folder":    {mcp.ToolListMessages, `{"folder_id":"nope"}`},
		"unknown filter":    {mcp.ToolListMessages, `{"filter":"all"}`},
		"empty query":       {mcp.ToolSearchMessages, `{"query":" "}`},
	} {
		if result, err := agentCall(a, call[0], call[1]); err == nil {
			t.Errorf("%s: no error, got %s", name, result)
		}
	}

	// A crash in a tool must reach the agent as an error, not as empty success.
	a.messageStore = nil
	if result, err := agentCall(a, mcp.ToolGetMessage, `{"message_id":"m1"}`); err == nil {
		t.Errorf("panic was reported as success: %s", result)
	}
}

func TestAgentReadsMail(t *testing.T) {
	a := newAgentApp(t, settings.AgentAccessDrafts)
	seedAgentMessage(t, a, message.Message{ID: "m1", FolderID: "f-inbox", UID: 1, Subject: "Invoice", FromName: "Bea", FromEmail: "bea@x.test", BodyHTML: "<p>Total: <b>12 &amp; 3</b></p>"})
	seedAgentMessage(t, a, message.Message{ID: "m2", FolderID: "f-inbox", UID: 2, Subject: "Secret", FromEmail: "bea@x.test", BodyText: "leaked", PGPEncrypted: true})

	result, err := agentCall(a, mcp.ToolGetMessage, `{"message_id":"m1"}`)
	if err != nil {
		t.Fatal(err)
	}
	var msg agentMessage
	if err := json.Unmarshal([]byte(result), &msg); err != nil {
		t.Fatal(err)
	}
	if msg.Body != "Total: 12 & 3" || msg.From != "Bea <bea@x.test>" || msg.Read {
		t.Errorf("message = %+v", msg)
	}
	// The same message through its server-side address
	if again, err := agentCall(a, mcp.ToolGetMessage, `{"message_id":"server:f-inbox:1"}`); err != nil || again != result {
		t.Errorf("by server ID: %s, %v", again, err)
	}
	if result, err := agentCall(a, mcp.ToolGetMessage, `{"message_id":"m2"}`); err != nil || strings.Contains(result, "leaked") {
		t.Errorf("encrypted message: %s, %v", result, err)
	}
	if result, err := agentCall(a, mcp.ToolGetThread, `{"message_id":"m1"}`); err != nil || strings.Count(result, `"body"`) != 1 {
		t.Errorf("thread: %s, %v", result, err)
	}
	if result, err := agentCall(a, mcp.ToolListMessages, `{"folder_id":"f-inbox","limit":1}`); err != nil || !strings.Contains(result, `"next_offset":1`) {
		t.Errorf("list: %s, %v", result, err)
	}
	if stored, err := a.messageStore.Get("m1"); err != nil || stored.IsRead {
		t.Errorf("reading must not mark as read: %+v, %v", stored, err)
	}
}

func TestAgentBodyIsCut(t *testing.T) {
	body, note := agentBody(&message.Message{BodyText: "\r\n" + strings.Repeat("ä", 30)}, 10)
	if body != strings.Repeat("ä", 10) || !strings.Contains(note, "10 of 30") {
		t.Errorf("body = %q, note = %q", body, note)
	}
	if body, note := agentBody(&message.Message{BodyText: "a\r\nb"}, 10); body != "a\nb" || note != "" {
		t.Errorf("body = %q, note = %q", body, note)
	}
}

func TestAgentTextToHTML(t *testing.T) {
	for text, want := range map[string]string{
		"":                     "<p></p>",
		"one\r\ntwo\n\nthree":  "<p>one<br>two</p><p>three</p>",
		"a <script>\n \n\n& b": "<p>a &lt;script&gt;</p><p>&amp; b</p>",
	} {
		if got := agentTextToHTML(text); got != want {
			t.Errorf("agentTextToHTML(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestSetAgentBodyKeepsQuote(t *testing.T) {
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
			setAgentBody(msg, "new")
			if msg.HTMLBody != tc.wantHTML {
				t.Errorf("HTML = %q, want %q", msg.HTMLBody, tc.wantHTML)
			}
			if msg.TextBody != tc.wantText {
				t.Errorf("text = %q, want %q", msg.TextBody, tc.wantText)
			}
		})
	}
}

func TestAgentSender(t *testing.T) {
	a := newAgentApp(t, settings.AgentAccessDrafts)
	addAccount := func(email string, receiveOnly bool) string {
		acc, err := a.accountStore.Create(&account.AccountConfig{
			Name: email, DisplayName: "Name of " + email, Email: email, IMAPHost: "imap", SMTPHost: "smtp",
			Username: email, NoOutgoingServer: receiveOnly,
		})
		if err != nil {
			t.Fatal(err)
		}
		return acc.ID
	}
	addAccount("in@x.test", true)

	// "acct" is the only account that can send
	if id, sender, err := a.agentSender(""); err != nil || id != "acct" || sender.Address != "a@x.test" {
		t.Errorf("single account: %q, %+v, %v", id, sender, err)
	}
	second := addAccount("b@x.test", false)
	if _, _, err := a.agentSender(""); err == nil {
		t.Error("two accounts: the sender must be asked for")
	}
	if id, sender, err := a.agentSender("Someone <B@x.test>"); err != nil || id != second || sender.Address != "b@x.test" {
		t.Errorf("chosen sender: %q, %+v, %v", id, sender, err)
	}
	for _, from := range []string{"in@x.test", "boss@x.test", "nonsense"} {
		if _, _, err := a.agentSender(from); err == nil {
			t.Errorf("%q was accepted as sender", from)
		}
	}
}

func TestSetAgentRecipients(t *testing.T) {
	msg := &smtp.ComposeMessage{To: []smtp.Address{{Address: "old@x.test"}}, Cc: []smtp.Address{{Address: "cc@x.test"}}}
	if err := setAgentRecipients(msg, []string{"Jürgen <j@x.test>"}, []string{}, nil); err != nil {
		t.Fatal(err)
	}
	if len(msg.To) != 1 || msg.To[0] != (smtp.Address{Name: "Jürgen", Address: "j@x.test"}) || len(msg.Cc) != 0 {
		t.Errorf("recipients = %+v / %+v", msg.To, msg.Cc)
	}
	for _, bad := range []string{"nobody", "a@x.test, b@x.test", "a@x.test\r\nBcc: b@x.test"} {
		if err := setAgentRecipients(msg, []string{bad}, nil, nil); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestCleanSubject(t *testing.T) {
	if got := cleanSubject("Hi\r\nBcc: b@x.test"); got != "Hi Bcc: b@x.test" {
		t.Errorf("cleanSubject = %q", got)
	}
}

func TestAgentFindDraft(t *testing.T) {
	a := newAgentApp(t, settings.AgentAccessDrafts)
	seedAgentMessage(t, a, message.Message{ID: "inbox", FolderID: "f-inbox", UID: 1})
	seedAgentMessage(t, a, message.Message{ID: "webmail", FolderID: "f-drafts", UID: 2, BodyText: "text", FromEmail: "a@x.test"})
	seedAgentMessage(t, a, message.Message{ID: "attached", FolderID: "f-drafts", UID: 3, BodyText: "text", HasAttachments: true})
	seedAgentMessage(t, a, message.Message{ID: "encrypted", FolderID: "f-drafts", UID: 4, BodyText: "text", SMIMEEncrypted: true})
	seedAgentMessage(t, a, message.Message{ID: "unreadable", FolderID: "f-drafts", UID: 5})
	if err := a.draftStore.Create(&draft.Draft{ID: "row", AccountID: "acct", Encrypted: true, SyncStatus: draft.SyncStatusPending}); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"inbox", "attached", "encrypted", "unreadable", "row", "nope", ""} {
		if _, _, err := a.agentFindDraft(id); err == nil {
			t.Errorf("%q must be refused", id)
		}
	}
	d, serverCopy, err := a.agentFindDraft("webmail")
	if err != nil {
		t.Fatal(err)
	}
	if d.BodyText != "text" || serverCopy == nil || serverCopy.ID != "webmail" {
		t.Errorf("draft = %+v, server copy = %+v", d, serverCopy)
	}
	// By the draft row the synced copy is found as well
	if _, serverCopy, err := a.agentFindDraft(d.ID); err != nil || serverCopy == nil || serverCopy.ID != "webmail" {
		t.Errorf("by row: %+v, %v", serverCopy, err)
	}
}

func TestAgentAttachmentRefusals(t *testing.T) {
	a := newAgentApp(t, settings.AgentAccessDrafts)
	seedAgentMessage(t, a, message.Message{ID: "secret", FolderID: "f-inbox", UID: 1, PGPEncrypted: true, HasAttachments: true})
	if _, err := agentCall(a, mcp.ToolGetAttachment, `{"message_id":"secret","filename":"a.pdf"}`); err == nil || !strings.Contains(err.Error(), "encrypted") {
		t.Errorf("encrypted message: error = %v", err)
	}

	attachments := []*message.Attachment{
		{ID: "1", Filename: "invoice.pdf.exe", Size: 10},
		{ID: "2", Filename: "film.mp4", Size: agentMaxAttachment + 1},
		{ID: "3", Filename: "scan.pdf", Size: 10},
		{ID: "4", Filename: "scan.pdf", Size: 20},
	}
	for filename, want := range map[string]string{
		"invoice.pdf.exe": "run programs",
		"film.mp4":        "larger than 20 MB",
		"other.pdf":       "no attachment",
		"":                "no attachment",
	} {
		if _, _, err := findAgentAttachment(attachments, filename); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error = %v, want %q", filename, err, want)
		}
	}
	if att, count, err := findAgentAttachment(attachments, "scan.pdf"); err != nil || att.ID != "3" || count != 2 {
		t.Errorf("scan.pdf = %+v, %d, %v", att, count, err)
	}
}

func TestAgentAttachmentResult(t *testing.T) {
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
		{"long.txt", "text/plain", strings.Repeat("a", agentMaxBody+1), "text/plain", "resource", ""},
		{"bom.txt", "text/plain", "\xef\xbb\xbf", "text/plain", "resource", ""},
		{"empty.txt", "text/plain", "", "text/plain", "resource", ""},
		{"noname", "", "\x01\x02", "application/octet-stream", "resource", ""},
	}
	for _, tc := range cases {
		mimeType := agentContentType(tc.name, tc.declared, []byte(tc.content))
		if mimeType != tc.mimeType {
			t.Errorf("%s: type = %s, want %s", tc.name, mimeType, tc.mimeType)
		}
		result, err := agentAttachmentResult(agentAttachmentInfo{agentAttachment: agentAttachment{ContentType: mimeType}}, "aerion://x", []byte(tc.content))
		if err != nil {
			t.Fatal(err)
		}
		block := result.([]mcp.Content)[1]
		if block.Type != tc.block || block.Text != tc.text {
			t.Errorf("%s: block %s %.40q, want %s %q", tc.name, block.Type, block.Text, tc.block, tc.text)
		}
	}
}

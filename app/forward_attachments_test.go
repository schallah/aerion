package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	goImap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
	"github.com/hkdb/aerion/internal/account"
	"github.com/hkdb/aerion/internal/database"
	"github.com/hkdb/aerion/internal/folder"
	"github.com/hkdb/aerion/internal/imap"
	"github.com/hkdb/aerion/internal/message"
	"github.com/hkdb/aerion/internal/platform"
	"github.com/hkdb/aerion/internal/settings"
	"github.com/hkdb/aerion/internal/smtp"
	"github.com/hkdb/aerion/internal/sync"
)

// serveInbox starts an IMAP server on localhost whose INBOX holds raw as UID 1
// and returns the configuration to connect to it.
func serveInbox(t *testing.T, raw []byte) *imap.ClientConfig {
	t.Helper()
	user := imapmemserver.NewUser("a@x.test", "secret")
	for _, mailbox := range []string{"INBOX", "Drafts"} {
		if err := user.Create(mailbox, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := user.Append("INBOX", bytes.NewReader(raw), &goImap.AppendOptions{}); err != nil {
		t.Fatal(err)
	}
	mem := imapmemserver.New()
	mem.AddUser(user)
	server := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		InsecureAuth: true,
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })

	config := imap.DefaultConfig()
	config.Host = "127.0.0.1"
	config.Port = listener.Addr().(*net.TCPAddr).Port
	config.Security = imap.SecurityNone
	config.Username = "a@x.test"
	config.Password = "secret"
	return &config
}

// newForwardApp returns an App that has synced raw as message "m1".
func newForwardApp(t *testing.T, raw []byte, credentials func(string) (*imap.ClientConfig, error)) *App {
	t.Helper()
	a := newComposeApp(t, credentials)
	storeSynced(t, a, raw)
	return a
}

// newComposeApp returns an App with the account "acct" and an empty inbox.
func newComposeApp(t *testing.T, credentials func(string) (*imap.ClientConfig, error)) *App {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("database.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if _, err := db.Exec(
		`INSERT INTO accounts (id, name, email, imap_host, smtp_host, username) VALUES ('acct', 'A', 'a@x.test', 'imap', 'smtp', 'a')`,
	); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	pool := imap.NewPool(imap.DefaultPoolConfig(), credentials)
	t.Cleanup(pool.CloseAll)
	a := &App{
		ctx:             context.Background(),
		db:              db,
		imapPool:        pool,
		paths:           &platform.Paths{Data: t.TempDir()},
		accountStore:    account.NewStore(db),
		folderStore:     folder.NewStore(db),
		messageStore:    message.NewStore(db),
		attachmentStore: message.NewAttachmentStore(db),
	}
	a.syncEngine = sync.NewEngine(pool, a.accountStore, a.folderStore, a.messageStore, a.attachmentStore)
	a.settingsStore = settings.NewStore(db)
	a.imageAllowlistStore = settings.NewImageAllowlistStore(db)
	a.composeOps = composeOps{attachmentStore: a.attachmentStore, syncEngine: a.syncEngine,
		settingsStore: a.settingsStore, imageAllowlistStore: a.imageAllowlistStore}

	inbox := &folder.Folder{ID: "f-inbox", AccountID: "acct", Name: "INBOX", Path: "INBOX", Type: folder.TypeInbox}
	if err := a.folderStore.Create(inbox); err != nil {
		t.Fatal(err)
	}
	return a
}

// storeSynced stores raw as message "m1" of the inbox.
func storeSynced(t *testing.T, a *App, raw []byte) {
	t.Helper()
	parsed := a.syncEngine.ParseDecryptedBody(raw, "m1")
	if err := a.messageStore.Create(&message.Message{ID: "m1", AccountID: "acct", FolderID: "f-inbox", UID: 1,
		MessageID: "<m1@x.test>", Subject: "Files", FromEmail: "b@x.test", BodyHTML: parsed.BodyHTML, BodyFetched: true}); err != nil {
		t.Fatal(err)
	}
	if err := a.messageStore.UpdateBodiesBatch([]message.BodyUpdate{{
		MessageID: "m1", BodyHTML: parsed.BodyHTML, BodyText: parsed.BodyText, HasAttachments: parsed.HasAttachments,
		SMIMERawBody: parsed.SMIMERawBody, SMIMEEncrypted: parsed.SMIMEEncrypted,
		PGPRawBody: parsed.PGPRawBody, PGPEncrypted: parsed.PGPEncrypted,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := a.attachmentStore.CreateBatch(parsed.Attachments); err != nil {
		t.Fatal(err)
	}
}

// mimePart builds one base64 part of the test message.
func mimePart(contentType, disposition, name, cid, content string) string {
	header := fmt.Sprintf("Content-Type: %s\r\nContent-Transfer-Encoding: base64\r\nContent-Disposition: %s; filename=%s\r\n",
		contentType, disposition, name)
	if cid != "" {
		header += "Content-ID: <" + cid + ">\r\n"
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(content))
	var lines strings.Builder
	for len(encoded) > 76 {
		lines.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	return "--B\r\n" + header + "\r\n" + lines.String() + encoded + "\r\n"
}

func forwardTestMessage(html string, parts ...string) []byte {
	return []byte("From: b@x.test\r\nTo: a@x.test\r\nSubject: Files\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=B\r\n\r\n" +
		"--B\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" + html + "\r\n" +
		strings.Join(parts, "") + "--B--\r\n")
}

// describe makes attachments comparable: name, Content-ID if it is shown in the
// text, and the start of the content.
func describe(t *testing.T, atts []smtp.Attachment) map[string]int {
	t.Helper()
	got := map[string]int{}
	for i := range atts {
		content, err := atts[i].ResolveContent()
		if err != nil {
			t.Fatal(err)
		}
		kind := "file"
		if atts[i].Inline {
			kind = "cid:" + atts[i].ContentID
		}
		got[fmt.Sprintf("%s %s %.12s %d", atts[i].Filename, kind, content, len(content))]++
	}
	return got
}

func compareAttachments(t *testing.T, got map[string]int, want ...string) {
	t.Helper()
	for _, w := range want {
		if got[w] != 1 {
			t.Errorf("%q included %d times, want once", w, got[w])
		}
		delete(got, w)
	}
	for extra, n := range got {
		t.Errorf("unexpected attachment %q (%d times)", extra, n)
	}
}

// prepareDetached prepares "m1" the way the detached composer window does.
func prepareDetached(t *testing.T, a *App, mode string) *smtp.ComposeMessage {
	t.Helper()
	c := NewComposerApp(ComposerConfig{AccountID: "acct", Mode: mode, MessageID: "m1"})
	c.ctx = a.ctx
	c.accountStore = a.accountStore
	c.messageStore = a.messageStore
	c.composeOps = a.composeOps
	msg, err := c.PrepareReply()
	if err != nil {
		t.Fatalf("PrepareReply (detached): %v", err)
	}
	return msg
}

// A forward carries every attachment exactly once, whatever the sender marked
// as inline. Only what the text shows is inline; the composer lists the rest.
func TestPrepareReply_ForwardKeepsAllAttachments(t *testing.T) {
	const large = 5*1024*1024 + 100
	big := func(start string) string { return start + strings.Repeat("x", large-len(start)) }
	raw := forwardTestMessage(`<p>Hi</p><img src="cid:logo@x"><img src="cid:photo@x">`,
		mimePart("image/png", "inline", "logo.png", "logo@x", "logo"),
		mimePart("image/png", "inline", "photo.png", "photo@x", big("large photo")),
		mimePart("application/pdf", "attachment", "plain.pdf", "", "plain"),
		mimePart("application/pdf", "attachment", "outlook.pdf", "outlook@x", "outlook"),
		mimePart("application/pdf", "attachment", "large.pdf", "large@x", big("large pdf")),
		mimePart("application/pdf", "inline", "scan.pdf", "", "scan"),
		mimePart("image/jpeg", "inline", "apple.jpg", "", "apple"),
		mimePart("application/pdf", "inline", "terms.pdf", "", "terms A"),
		mimePart("application/pdf", "attachment", "terms.pdf", "", "terms B"),
		mimePart("application/pdf", "attachment", "terms.pdf", "terms@x", "terms C"),
		mimePart("application/pdf", "attachment", "one.pdf", "same@x", "one"),
		mimePart("application/pdf", "attachment", "two.pdf", "same@x", "two"),
	)
	config := serveInbox(t, raw)
	a := newForwardApp(t, raw, func(string) (*imap.ClientConfig, error) { return config, nil })

	msg, err := a.PrepareReply("m1", "forward")
	if err != nil {
		t.Fatalf("PrepareReply: %v", err)
	}
	want := []string{
		"logo.png cid:logo@x logo 4",
		fmt.Sprintf("photo.png cid:photo@x large photox %d", large),
		"plain.pdf file plain 5",
		"outlook.pdf file outlook 7",
		fmt.Sprintf("large.pdf file large pdfxxx %d", large),
		"scan.pdf file scan 4",
		"apple.jpg file apple 5",
		"terms.pdf file terms A 7",
		"terms.pdf file terms B 7",
		"terms.pdf file terms C 7",
		"one.pdf file one 3",
		"two.pdf file two 3",
	}
	compareAttachments(t, describe(t, msg.Attachments), want...)
	if msg.AttachmentsIncomplete || len(msg.MissingAttachments) > 0 {
		t.Errorf("complete forward reports missing attachments: %v", msg.MissingAttachments)
	}
	compareAttachments(t, describe(t, prepareDetached(t, a, "forward").Attachments), want...)

	// A reply still has only the images it quotes (#381)
	msg, err = a.PrepareReply("m1", "reply")
	if err != nil {
		t.Fatalf("PrepareReply: %v", err)
	}
	compareAttachments(t, describe(t, msg.Attachments), "logo.png cid:logo@x logo 4")
	compareAttachments(t, describe(t, prepareDetached(t, a, "reply").Attachments), "logo.png cid:logo@x logo 4")
}

// Without the server a forward still has what is stored locally, and says what
// is missing.
func TestPrepareReply_ForwardOffline(t *testing.T) {
	raw := forwardTestMessage(`<img src="cid:logo@x">`,
		mimePart("image/png", "inline", "logo.png", "logo@x", "logo"),
		mimePart("application/pdf", "attachment", "outlook.pdf", "outlook@x", "outlook"),
		mimePart("application/pdf", "attachment", "plain.pdf", "", "plain"),
	)
	a := newForwardApp(t, raw, func(string) (*imap.ClientConfig, error) { return nil, errors.New("offline") })

	msg, err := a.PrepareReply("m1", "forward")
	if err != nil {
		t.Fatalf("PrepareReply: %v", err)
	}
	for _, m := range []*smtp.ComposeMessage{msg, prepareDetached(t, a, "forward")} {
		compareAttachments(t, describe(t, m.Attachments),
			"logo.png cid:logo@x logo 4",
			"outlook.pdf file outlook 7",
		)
		if !m.AttachmentsIncomplete || !slices.Equal(m.MissingAttachments, []string{"plain.pdf"}) {
			t.Errorf("incomplete = %v, missing = %v, want plain.pdf", m.AttachmentsIncomplete, m.MissingAttachments)
		}
	}

	// An agent that forwards the message is told as well
	d := describeDraft("d1", "acct", msg)
	if !d.AttachmentsIncomplete || !slices.Equal(d.MissingAttachments, []string{"plain.pdf"}) || !slices.Equal(d.Attachments, []string{"outlook.pdf"}) {
		t.Errorf("draft for agents = %+v", d)
	}
}

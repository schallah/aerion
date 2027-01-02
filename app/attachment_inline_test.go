package app

import (
	"path/filepath"
	"testing"

	"github.com/hkdb/aerion/internal/database"
	"github.com/hkdb/aerion/internal/folder"
	"github.com/hkdb/aerion/internal/message"
)

// TestGetAttachmentsInline: only files the text shows count as embedded, so
// saving without embedded files never leaves out a real document.
func TestGetAttachmentsInline(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO accounts (id, name, email, imap_host, smtp_host, username) VALUES ('acct', 'A', 'a@x.test', 'imap', 'smtp', 'a')`,
	); err != nil {
		t.Fatal(err)
	}
	if err := folder.NewStore(db).Create(&folder.Folder{ID: "f-inbox", AccountID: "acct", Name: "INBOX", Path: "INBOX", Type: folder.TypeInbox}); err != nil {
		t.Fatal(err)
	}
	a := &App{messageStore: message.NewStore(db), attachmentStore: message.NewAttachmentStore(db)}

	msg := &message.Message{ID: "m1", AccountID: "acct", FolderID: "f-inbox", UID: 1, MessageID: "<m1@x.test>",
		FromEmail: "b@x.test", BodyHTML: `<p>Hi</p><img src="cid:logo@x.test">`}
	if err := a.messageStore.Create(msg); err != nil {
		t.Fatal(err)
	}
	if err := a.attachmentStore.CreateBatch([]*message.Attachment{
		{ID: "a1", MessageID: "m1", Filename: "scan.tif", ContentType: "image/tiff"},
		{ID: "a2", MessageID: "m1", Filename: "logo.jpg", ContentType: "image/jpeg", ContentID: "logo@x.test", IsInline: true},
		{ID: "a3", MessageID: "m1", Filename: "offer.pdf", ContentType: "application/pdf", ContentID: "doc@x.test", IsInline: true},
		{ID: "a4", MessageID: "m1", Filename: "photo.jpg", ContentType: "image/jpeg", IsInline: true},
	}); err != nil {
		t.Fatal(err)
	}

	atts, err := a.GetAttachments("m1")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"scan.tif": false, "logo.jpg": true, "offer.pdf": false, "photo.jpg": false}
	if len(atts) != len(want) {
		t.Fatalf("got %d attachments, want %d", len(atts), len(want))
	}
	for _, att := range atts {
		if att.IsInline != want[att.Filename] {
			t.Errorf("%s: IsInline = %v, want %v", att.Filename, att.IsInline, want[att.Filename])
		}
	}

	regular := withoutInline(atts)
	if len(regular) != 3 {
		t.Fatalf("withoutInline kept %d files, want 3", len(regular))
	}
	for _, att := range regular {
		if att.Filename == "logo.jpg" {
			t.Error("withoutInline kept the embedded logo")
		}
	}
}

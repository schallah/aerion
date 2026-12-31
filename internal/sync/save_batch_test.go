package sync

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/hkdb/aerion/internal/database"
	"github.com/hkdb/aerion/internal/logging"
	"github.com/hkdb/aerion/internal/message"
)

// TestSaveBodyBatchAttachmentFailure: if the attachments cannot be stored, the
// message must stay in the fetch queue instead of counting as complete.
func TestSaveBodyBatchAttachmentFailure(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`INSERT INTO accounts (id, name, email, imap_host, smtp_host, username) VALUES ('a', 'A', 'a@example.com', 'i', 's', 'a')`)
	exec(`INSERT INTO folders (id, account_id, name, path, folder_type) VALUES ('f', 'a', 'INBOX', 'INBOX', 'inbox')`)

	e := &Engine{
		messageStore:    message.NewStore(db),
		attachmentStore: message.NewAttachmentStore(db),
		log:             logging.WithComponent("test"),
	}
	if err := e.messageStore.Create(&message.Message{ID: "m", AccountID: "a", FolderID: "f", UID: 1, Date: time.Now()}); err != nil {
		t.Fatal(err)
	}

	save := func() error {
		return e.saveBodyBatch([]string{"m"},
			[]message.BodyUpdate{{MessageID: "m", HasAttachments: true}},
			[]*message.Attachment{{ID: "x", MessageID: "m", Filename: "a.zip", ContentType: "application/zip"}},
			nil)
	}
	queued := func() int {
		t.Helper()
		ids, err := e.messageStore.GetMessagesWithoutBody("f", 10, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		return len(ids)
	}

	exec(`CREATE TRIGGER refuse BEFORE INSERT ON attachments BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	if err := save(); err == nil {
		t.Fatal("saveBodyBatch reported success although the attachment was refused")
	}
	if queued() != 1 {
		t.Fatal("message left the fetch queue without its attachment")
	}

	exec(`DROP TRIGGER refuse`)
	if err := save(); err != nil {
		t.Fatal(err)
	}
	atts, err := e.attachmentStore.GetByMessage("m")
	if err != nil {
		t.Fatal(err)
	}
	if len(atts) != 1 {
		t.Fatalf("got %d attachments after the retry, want 1", len(atts))
	}
}

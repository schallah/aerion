package sync

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/hkdb/aerion/internal/database"
	"github.com/hkdb/aerion/internal/folder"
	"github.com/hkdb/aerion/internal/message"
)

type notifyFixture struct {
	db        *database.DB
	scheduler *Scheduler
	folders   *folder.Store
	messages  *message.Store
	got       []NewMailInfo
}

// newNotifyFixture sets up a folder "Lists" that was synced before, holds
// messages up to UID 10 and has notifications turned on.
func newNotifyFixture(t *testing.T) *notifyFixture {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
		INSERT INTO accounts (id, name, email, imap_host, imap_port, smtp_host, smtp_port, auth_type, username)
		VALUES ('acc', 'Test', 'test@example.com', 'imap.example.com', 993, 'smtp.example.com', 587, 'password', 'test')
	`)
	if err != nil {
		t.Fatal(err)
	}

	fx := &notifyFixture{
		db:       db,
		folders:  folder.NewStore(db),
		messages: message.NewStore(db),
	}
	fx.scheduler = NewScheduler(&Engine{messageStore: fx.messages}, nil, fx.folders)
	fx.scheduler.SetNewMailCallback(func(info NewMailInfo) { fx.got = append(fx.got, info) })

	now := time.Now()
	if err := fx.folders.Create(&folder.Folder{
		ID: "lists", AccountID: "acc", Name: "Lists", Path: "Lists", Type: folder.TypeFolder,
		UIDValidity: 1, UIDNext: 11, LastSync: &now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := fx.folders.SetNotifyNewMail("lists", true); err != nil {
		t.Fatal(err)
	}
	fx.addMessage(t, 10, false)
	return fx
}

func (fx *notifyFixture) addMessage(t *testing.T, uid uint32, read bool) {
	t.Helper()
	if err := fx.messages.Create(&message.Message{
		AccountID: "acc", FolderID: "lists", UID: uid, ThreadID: "thread", IsRead: read,
		Subject: "Subject", FromName: "Alice", FromEmail: "alice@example.com", Date: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
}

// pass runs what a scheduled sync does around SyncMessages, with arrive in its
// place.
func (fx *notifyFixture) pass(t *testing.T, arrive func()) {
	t.Helper()
	before, err := fx.folders.Get("lists")
	if err != nil {
		t.Fatal(err)
	}
	reportNewMail := fx.scheduler.WatchNewMail("Test", before)
	arrive()
	reportNewMail()
}

func (fx *notifyFixture) exec(t *testing.T, query string) {
	t.Helper()
	if _, err := fx.db.Exec(query); err != nil {
		t.Fatal(err)
	}
}

func TestFolderNotification(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(t *testing.T, fx *notifyFixture)
		arrive func(t *testing.T, fx *notifyFixture)
		want   int // messages reported, 0 = no notification
	}{
		{
			name:   "nothing new",
			arrive: func(t *testing.T, fx *notifyFixture) {},
		},
		{
			name:   "one unread message",
			arrive: func(t *testing.T, fx *notifyFixture) { fx.addMessage(t, 11, false) },
			want:   1,
		},
		{
			name: "read messages are not counted",
			arrive: func(t *testing.T, fx *notifyFixture) {
				fx.addMessage(t, 11, false)
				fx.addMessage(t, 12, true)
				fx.addMessage(t, 13, false)
			},
			want: 2,
		},
		{
			name:   "message moved here while already read",
			arrive: func(t *testing.T, fx *notifyFixture) { fx.addMessage(t, 11, true) },
		},
		{
			name:   "notifications off",
			setup:  func(t *testing.T, fx *notifyFixture) { fx.exec(t, `UPDATE folders SET notify_new_mail = 0`) },
			arrive: func(t *testing.T, fx *notifyFixture) { fx.addMessage(t, 11, false) },
		},
		{
			name: "turned off during the sync",
			arrive: func(t *testing.T, fx *notifyFixture) {
				fx.addMessage(t, 11, false)
				fx.exec(t, `UPDATE folders SET notify_new_mail = 0`)
			},
		},
		{
			name:   "first sync of the folder",
			setup:  func(t *testing.T, fx *notifyFixture) { fx.exec(t, `UPDATE folders SET last_sync = NULL`) },
			arrive: func(t *testing.T, fx *notifyFixture) { fx.addMessage(t, 11, false) },
		},
		{
			name:   "older mail appears after the sync period was extended",
			setup:  func(t *testing.T, fx *notifyFixture) { fx.exec(t, `DELETE FROM messages`) },
			arrive: func(t *testing.T, fx *notifyFixture) { fx.addMessage(t, 7, false) },
		},
		{
			name: "mailbox was recreated on the server",
			arrive: func(t *testing.T, fx *notifyFixture) {
				fx.addMessage(t, 11, false)
				fx.exec(t, `UPDATE folders SET uid_validity = 2`)
			},
		},
		{
			name:   "inbox is handled elsewhere",
			setup:  func(t *testing.T, fx *notifyFixture) { fx.exec(t, `UPDATE folders SET folder_type = 'inbox'`) },
			arrive: func(t *testing.T, fx *notifyFixture) { fx.addMessage(t, 11, false) },
		},
		{
			name: "local move with a temporary negative UID",
			arrive: func(t *testing.T, fx *notifyFixture) {
				fx.addMessage(t, 11, false)
				fx.exec(t, `UPDATE messages SET uid = -rowid WHERE uid = 11`)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newNotifyFixture(t)
			if tc.setup != nil {
				tc.setup(t, fx)
			}
			fx.pass(t, func() { tc.arrive(t, fx) })

			if tc.want == 0 {
				if len(fx.got) != 0 {
					t.Fatalf("unexpected notification: %+v", fx.got)
				}
				return
			}
			if len(fx.got) != 1 {
				t.Fatalf("got %d notifications, want 1", len(fx.got))
			}
			info := fx.got[0]
			if info.Count != tc.want || info.AccountID != "acc" || info.AccountName != "Test" || info.FolderID != "lists" || info.FolderName != "Lists" ||
				info.ThreadID != "thread" || info.Subject != "Subject" || info.FromName != "Alice" {
				t.Fatalf("unexpected notification: %+v", info)
			}
		})
	}
}

// A message that arrives between SELECT and the UID search is stored with a UID
// at or above the recorded UIDNEXT. The next pass must not report it again.
func TestFolderNotificationNotRepeated(t *testing.T) {
	fx := newNotifyFixture(t)
	fx.pass(t, func() { fx.addMessage(t, 11, false) }) // uid_next stays 11
	fx.pass(t, func() {})
	if len(fx.got) != 1 {
		t.Fatalf("got %d notifications, want 1", len(fx.got))
	}
}

// The scheduler and a complete sync (launch, wake-up, sync button) can work on
// the same folder at the same time. Only one of them may report a message.
func TestFolderNotificationOverlappingSyncs(t *testing.T) {
	fx := newNotifyFixture(t)
	fx.pass(t, func() {
		fx.pass(t, func() { fx.addMessage(t, 11, false) })
	})
	if len(fx.got) != 1 {
		t.Fatalf("got %d notifications, want 1", len(fx.got))
	}

	// Mail that arrives after the first report is still announced.
	fx.pass(t, func() {
		fx.pass(t, func() { fx.addMessage(t, 12, false) })
		fx.addMessage(t, 13, false)
	})
	if len(fx.got) != 3 || fx.got[1].Count != 1 || fx.got[2].Count != 1 {
		t.Fatalf("unexpected notifications: %+v", fx.got)
	}
}

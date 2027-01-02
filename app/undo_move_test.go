package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	goImap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
	"github.com/hkdb/aerion/internal/account"
	"github.com/hkdb/aerion/internal/database"
	"github.com/hkdb/aerion/internal/folder"
	"github.com/hkdb/aerion/internal/imap"
	"github.com/hkdb/aerion/internal/message"
)

// moveFault is how the server fails a move.
type moveFault string

const (
	faultNone        moveFault = ""
	faultCopy        moveFault = "COPY refused"
	faultExpunge     moveFault = "EXPUNGE refused"
	faultExpungeHalf moveFault = "only the first message expunged"
	faultAnswerLost  moveFault = "expunged, but the connection drops before the answer"
)

// faultySession is a session of a server with the fault set at the moment.
type faultySession struct {
	imapserver.Session
	conn  *imapserver.Conn
	fault *atomic.Value // moveFault
}

func (s faultySession) Copy(numSet goImap.NumSet, dest string) (*goImap.CopyData, error) {
	if s.fault.Load() == faultCopy {
		return nil, &goImap.Error{Type: goImap.StatusResponseTypeNo, Text: "try later"}
	}
	return s.Session.Copy(numSet, dest)
}

func (s faultySession) Expunge(w *imapserver.ExpungeWriter, uids *goImap.UIDSet) error {
	refused := &goImap.Error{Type: goImap.StatusResponseTypeNo, Text: "try later"}
	switch s.fault.Load() {
	case faultExpunge:
		return refused
	case faultExpungeHalf:
		first := goImap.UIDSetNum(1)
		if err := s.Session.Expunge(w, &first); err != nil {
			return err
		}
		return refused
	case faultAnswerLost:
		err := s.Session.Expunge(w, uids)
		_ = s.conn.NetConn().Close()
		return err
	}
	return s.Session.Expunge(w, uids)
}

// newMoveServer starts an IMAP server on localhost with the folders INBOX and
// Trash and the messages in the INBOX.
func newMoveServer(t *testing.T, fault *atomic.Value, raws []string) (*imap.ClientConfig, *imapmemserver.User) {
	t.Helper()
	user := imapmemserver.NewUser("a@x.test", "secret")
	for _, mailbox := range []string{"INBOX", "Trash"} {
		if err := user.Create(mailbox, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, raw := range raws {
		if _, err := user.Append("INBOX", strings.NewReader(raw), &goImap.AppendOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	mem := imapmemserver.New()
	mem.AddUser(user)
	server := imapserver.New(&imapserver.Options{
		NewSession: func(conn *imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return faultySession{mem.NewSession(), conn, fault}, nil, nil
		},
		Caps:         goImap.CapSet{goImap.CapIMAP4rev1: {}, goImap.CapUIDPlus: {}},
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
	return &config, user
}

// newMoveApp returns an App with the account "acct" and its two folders.
func newMoveApp(t *testing.T, credentials func(string) (*imap.ClientConfig, error)) (a *App, inbox, trash *folder.Folder) {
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
	a = &App{
		ctx:          context.Background(),
		db:           db,
		imapPool:     pool,
		accountStore: account.NewStore(db),
		folderStore:  folder.NewStore(db),
		messageStore: message.NewStore(db),
		ownExpungeAt: make(map[string]time.Time),
	}
	inbox = &folder.Folder{ID: "f-inbox", AccountID: "acct", Name: "INBOX", Path: "INBOX", Type: folder.TypeInbox}
	trash = &folder.Folder{ID: "f-trash", AccountID: "acct", Name: "Trash", Path: "Trash", Type: folder.TypeTrash}
	for _, f := range []*folder.Folder{inbox, trash} {
		if err := a.folderStore.Create(f); err != nil {
			t.Fatal(err)
		}
	}
	return a, inbox, trash
}

// visible counts the messages of a mailbox that are not marked as deleted.
func visible(t *testing.T, user *imapmemserver.User, mailbox string) int {
	t.Helper()
	status, err := user.Status(mailbox, &goImap.StatusOptions{NumMessages: true, NumDeleted: true})
	if err != nil {
		t.Fatal(err)
	}
	return int(*status.NumMessages) - int(*status.NumDeleted)
}

// TestRecoverFailedMove checks that undoing a move that failed halfway never
// removes the last copy of a message.
func TestRecoverFailedMove(t *testing.T) {
	tests := []struct {
		name         string
		fault        moveFault
		noMessageID  bool
		count        int
		hideCopies   bool // as on a server without UIDPLUS
		wantInbox    int
		wantTrash    int
		wantReturned int
		wantLost     int
	}{
		{name: "nothing copied", fault: faultCopy, count: 2, wantInbox: 2},
		{name: "originals only marked as deleted", fault: faultExpunge, count: 2, wantInbox: 2},
		{name: "originals only marked, copies unknown", fault: faultExpunge, count: 2, hideCopies: true, wantInbox: 2, wantTrash: 2},
		{name: "one original gone", fault: faultExpungeHalf, count: 2, wantInbox: 2, wantReturned: 1},
		{name: "one original gone, copies unknown", fault: faultExpungeHalf, count: 2, hideCopies: true, wantInbox: 2, wantTrash: 1, wantReturned: 1},
		{name: "one original gone, not identifiable", fault: faultExpungeHalf, count: 2, noMessageID: true, wantInbox: 1, wantTrash: 2, wantLost: 1},
		{name: "all originals gone", fault: faultAnswerLost, count: 2, wantInbox: 2, wantReturned: 2},
		{name: "single original gone", fault: faultAnswerLost, count: 1, noMessageID: true, wantInbox: 1, wantReturned: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var raws []string
			var msgs []*message.Message
			for i := 1; i <= tc.count; i++ {
				id := fmt.Sprintf("m%d@x.test", i)
				header := "Message-ID: <" + id + ">\r\n"
				if tc.noMessageID {
					id, header = "", ""
				}
				raws = append(raws, "From: b@x.test\r\n"+header+"Subject: Test\r\n\r\nText\r\n")
				msgs = append(msgs, &message.Message{ID: fmt.Sprint(i), AccountID: "acct", FolderID: "f-inbox", UID: uint32(i), MessageID: id})
			}
			var fault atomic.Value
			fault.Store(tc.fault)
			config, user := newMoveServer(t, &fault, raws)
			connections := 0
			a, inbox, trash := newMoveApp(t, func(string) (*imap.ClientConfig, error) {
				connections++
				if fault.Load() == faultAnswerLost && connections > 1 {
					return nil, errors.New("network is unreachable")
				}
				return config, nil
			})

			copies, err := a.moveMessagesToIMAP(msgs, inbox.ID, trash)
			if err == nil {
				t.Fatal("the move did not fail")
			}
			if tc.hideCopies {
				copies = nil
			}

			fault.Store(faultNone)
			rec, err := a.recoverFailedMove(inbox, trash, msgs, copies)
			if err != nil {
				t.Fatalf("recoverFailedMove: %v", err)
			}
			if got := visible(t, user, "INBOX"); got != tc.wantInbox {
				t.Errorf("INBOX has %d messages, want %d", got, tc.wantInbox)
			}
			if got := visible(t, user, "Trash"); got != tc.wantTrash {
				t.Errorf("Trash has %d messages, want %d", got, tc.wantTrash)
			}
			if len(rec.returned) != tc.wantReturned || rec.lost != tc.wantLost || len(rec.kept) != tc.count-tc.wantReturned-tc.wantLost {
				t.Errorf("kept %d, returned %d, lost %d, want %d returned and %d lost of %d",
					len(rec.kept), len(rec.returned), rec.lost, tc.wantReturned, tc.wantLost, tc.count)
			}
		})
	}
}

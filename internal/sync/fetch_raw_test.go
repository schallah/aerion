package sync

import (
	"bytes"
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"

	goImap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"github.com/hkdb/aerion/internal/account"
	"github.com/hkdb/aerion/internal/database"
	"github.com/hkdb/aerion/internal/folder"
	imapPkg "github.com/hkdb/aerion/internal/imap"
	"github.com/hkdb/aerion/internal/message"
)

// cutOffSession announces a message of the given size, but sends only the
// first bytes of it.
type cutOffSession struct {
	imapserver.Session
	conn     *imapserver.Conn
	size     int64
	hangUp   bool // drop the connection after that instead of keeping it open
	testDone <-chan struct{}
}

func (s cutOffSession) Fetch(w *imapserver.FetchWriter, numSet goImap.NumSet, options *goImap.FetchOptions) error {
	if s.size == 0 {
		return s.Session.Fetch(w, numSet, options)
	}
	msg := w.CreateMessage(1)
	msg.WriteUID(1)
	msg.WriteEnvelope(&goImap.Envelope{Subject: "Test", MessageID: "m1@x.test"})
	body := msg.WriteBodySection(options.BodySection[0], s.size)
	_, _ = body.Write(append([]byte("From: b@x.test\r\n\r\nText"), make([]byte, 64*1024)...)) // more than the server buffers
	if !s.hangUp {
		<-s.testDone
	}
	return s.conn.NetConn().Close()
}

// newRawFetchEngine returns an Engine connected to a server on localhost whose
// INBOX holds raw as UID 1.
func newRawFetchEngine(t *testing.T, raw []byte, cutOff cutOffSession) *Engine {
	t.Helper()
	user := imapmemserver.NewUser("a@x.test", "secret")
	if err := user.Create("INBOX", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := user.Append("INBOX", bytes.NewReader(raw), &goImap.AppendOptions{}); err != nil {
		t.Fatal(err)
	}
	mem := imapmemserver.New()
	mem.AddUser(user)
	done := make(chan struct{})
	server := imapserver.New(&imapserver.Options{
		NewSession: func(conn *imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			s := cutOff
			s.Session, s.conn, s.testDone = mem.NewSession(), conn, done
			return s, nil, nil
		},
		InsecureAuth: true,
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	t.Cleanup(func() { close(done) })

	config := imapPkg.DefaultConfig()
	config.Host = "127.0.0.1"
	config.Port = listener.Addr().(*net.TCPAddr).Port
	config.Security = imapPkg.SecurityNone
	config.Username = "a@x.test"
	config.Password = "secret"
	pool := imapPkg.NewPool(imapPkg.DefaultPoolConfig(), func(string) (*imapPkg.ClientConfig, error) { return &config, nil })
	t.Cleanup(pool.CloseAll)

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
	folders := folder.NewStore(db)
	if err := folders.Create(&folder.Folder{ID: "inbox", AccountID: "acct", Name: "INBOX", Path: "INBOX", Type: folder.TypeInbox}); err != nil {
		t.Fatal(err)
	}
	return NewEngine(pool, account.NewStore(db), folders, message.NewStore(db), message.NewAttachmentStore(db))
}

// TestFetchRawMessage_WholeOrError checks that a message is never cut short
// without an error.
func TestFetchRawMessage_WholeOrError(t *testing.T) {
	header := "From: b@x.test\r\nSubject: Test\r\n\r\n"
	tests := []struct {
		name    string
		size    int // of the message on the server
		cutOff  cutOffSession
		wantErr string
	}{
		{name: "small", size: 100},
		{name: "larger than what is parsed", size: maxMessageSize + 1000},
		{name: "connection dropped", size: 100, cutOff: cutOffSession{size: 100 * 1024, hangUp: true}, wantErr: "failed to read message body"},
		{name: "too large", size: 100, cutOff: cutOffSession{size: maxRawMessageSize + 1}, wantErr: "too large"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw := append([]byte(header), bytes.Repeat([]byte("x"), tc.size)...)
			e := newRawFetchEngine(t, raw, tc.cutOff)
			got, err := e.FetchRawMessage(context.Background(), "acct", "inbox", 1)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %d bytes and error %v, want an error with %q", len(got), err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("FetchRawMessage: %v", err)
			}
			if !bytes.Equal(got, raw) {
				t.Errorf("got %d bytes, want all %d", len(got), len(raw))
			}
		})
	}
}

// TestFetchServerMessage_IncompleteBody checks that a partly read message is
// not stored as complete, so that its body is fetched again.
func TestFetchServerMessage_IncompleteBody(t *testing.T) {
	tests := []struct {
		name   string
		cutOff cutOffSession
		want   bool
	}{
		{name: "complete", want: true},
		{name: "connection dropped", cutOff: cutOffSession{size: 100 * 1024, hangUp: true}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newRawFetchEngine(t, []byte("From: b@x.test\r\nSubject: Test\r\n\r\nText\r\n"), tc.cutOff)
			m, err := e.FetchServerMessage(context.Background(), "acct", "inbox", 1)
			if err != nil {
				t.Fatalf("FetchServerMessage: %v", err)
			}
			if m.BodyFetched != tc.want {
				t.Errorf("BodyFetched = %v, want %v", m.BodyFetched, tc.want)
			}
			if !tc.want && m.BodyText != "" {
				t.Errorf("stored the partial text %q", m.BodyText)
			}
		})
	}
}

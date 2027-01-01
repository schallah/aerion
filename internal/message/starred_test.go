package message

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hkdb/aerion/internal/database"
)

var starredTestStart = time.Date(2026, 5, 1, 8, 0, 0, 0, time.UTC)

// Two enabled accounts (a, b) and a disabled one (off), all folder types each.
func newStarredTestStore(t *testing.T) *Store {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("database.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	for _, acct := range []string{"a", "b", "off"} {
		if _, err := db.Exec(
			`INSERT INTO accounts (id, name, email, imap_host, smtp_host, username, enabled) VALUES (?, ?, ?, 'imap', 'smtp', ?, ?)`,
			acct, "Account "+acct, acct+"@example.com", acct, acct != "off",
		); err != nil {
			t.Fatalf("seed account: %v", err)
		}
		for _, typ := range []string{"inbox", "archive", "sent", "drafts", "trash", "spam", "all", "starred"} {
			if _, err := db.Exec(
				`INSERT INTO folders (id, account_id, name, path, folder_type) VALUES (?, ?, ?, ?, ?)`,
				acct+"-"+typ, acct, typ, typ, typ,
			); err != nil {
				t.Fatalf("seed folder: %v", err)
			}
		}
	}
	return NewStore(db)
}

type starredSeed struct {
	id, account, folder, thread, messageID string
	starred                                bool
	minute                                 int
}

func (s *Store) seedStarred(t *testing.T, seeds ...starredSeed) {
	t.Helper()
	for i, m := range seeds {
		if m.messageID == "" {
			m.messageID = "<" + m.id + "@x>"
		}
		if err := s.Create(&Message{
			ID: m.id, AccountID: m.account, FolderID: m.account + "-" + m.folder, UID: uint32(i + 1),
			MessageID: m.messageID, ThreadID: m.thread, Subject: "Subject " + m.id,
			FromName: "From " + m.id, FromEmail: m.id + "@example.com",
			ToList: `[{"name":"Recipient","email":"to@example.com"}]`,
			Date:   starredTestStart.Add(time.Duration(m.minute) * time.Minute), IsStarred: m.starred,
		}); err != nil {
			t.Fatalf("Create %s: %v", m.id, err)
		}
	}
}

// listStarred returns "thread@folder" per row and checks the count against it.
func listStarred(t *testing.T, s *Store, filter string) ([]string, []*Conversation) {
	t.Helper()
	list, err := s.ListConversationsStarred(0, 50, "newest", filter)
	if err != nil {
		t.Fatalf("ListConversationsStarred: %v", err)
	}
	count, err := s.CountConversationsStarred(filter)
	if err != nil {
		t.Fatalf("CountConversationsStarred: %v", err)
	}
	if count != len(list) {
		t.Errorf("count = %d, list has %d", count, len(list))
	}
	got := []string{}
	for _, c := range list {
		got = append(got, c.ThreadID+"@"+c.FolderID)
	}
	return got, list
}

func TestStarredSpansFoldersAndAccounts(t *testing.T) {
	s := newStarredTestStore(t)
	s.seedStarred(t,
		starredSeed{id: "in", account: "a", folder: "inbox", thread: "t-in", starred: true, minute: 1},
		starredSeed{id: "arc", account: "b", folder: "archive", thread: "t-arc", starred: true, minute: 2},
		starredSeed{id: "plain", account: "a", folder: "inbox", thread: "t-plain", minute: 3},
		starredSeed{id: "trash", account: "a", folder: "trash", thread: "t-trash", starred: true, minute: 4},
		starredSeed{id: "spam", account: "a", folder: "spam", thread: "t-spam", starred: true, minute: 5},
		starredSeed{id: "off", account: "off", folder: "inbox", thread: "t-off", starred: true, minute: 6},
		starredSeed{id: "nothread", account: "a", folder: "inbox", starred: true, minute: 0},
	)
	got, list := listStarred(t, s, "")
	if want := []string{"t-arc@b-archive", "t-in@a-inbox", "nothread@a-inbox"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if c := list[0]; c.AccountID != "b" || c.FolderName != "archive" || c.FolderType != "archive" || !c.IsStarred {
		t.Errorf("row lacks its origin: %+v", c)
	}

	oldest, err := s.ListConversationsStarred(0, 1, "oldest", "")
	if err != nil || len(oldest) != 1 || oldest[0].ThreadID != "nothread" {
		t.Errorf("oldest first = %v, %v", oldest, err)
	}
}

func TestStarredKeepsThreadTogether(t *testing.T) {
	s := newStarredTestStore(t)
	s.seedStarred(t,
		starredSeed{id: "q", account: "a", folder: "inbox", thread: "t", starred: true, minute: 1},
		starredSeed{id: "q2", account: "a", folder: "inbox", thread: "t", minute: 2},
		starredSeed{id: "reply", account: "a", folder: "sent", thread: "t", starred: true, minute: 3},
		starredSeed{id: "old", account: "a", folder: "archive", thread: "t", minute: 0},
		// The same thread ID in another account is another conversation.
		starredSeed{id: "other", account: "b", folder: "inbox", thread: "t", starred: true, minute: 4},
	)
	got, list := listStarred(t, s, "")
	if want := []string{"t@b-inbox", "t@a-inbox"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	ids := slices.Sorted(slices.Values(list[1].MessageIDs))
	if want := []string{"q", "q2", "reply"}; !slices.Equal(ids, want) {
		t.Errorf("message IDs = %v, want %v", ids, want)
	}

	// Removing the star from the row takes the conversation off the list.
	no := false
	if err := s.UpdateFlagsBatch(list[1].MessageIDs, nil, &no); err != nil {
		t.Fatalf("UpdateFlagsBatch: %v", err)
	}
	if got, _ := listStarred(t, s, ""); !slices.Equal(got, []string{"t@b-inbox"}) {
		t.Errorf("after unstar got %v", got)
	}
}

func TestStarredSkipsGmailCopies(t *testing.T) {
	s := newStarredTestStore(t)
	s.seedStarred(t,
		starredSeed{id: "in", account: "a", folder: "inbox", thread: "t1", messageID: "<1@x>", starred: true, minute: 1},
		starredSeed{id: "in-all", account: "a", folder: "all", thread: "t1", messageID: "<1@x>", starred: true, minute: 1},
		starredSeed{id: "in-star", account: "a", folder: "starred", thread: "t1", messageID: "<1@x>", starred: true, minute: 1},
		starredSeed{id: "arch-all", account: "a", folder: "all", thread: "t2", messageID: "<2@x>", starred: true, minute: 2},
		starredSeed{id: "arch-star", account: "a", folder: "starred", thread: "t2", messageID: "<2@x>", starred: true, minute: 2},
	)
	got, list := listStarred(t, s, "")
	if want := []string{"t2@a-all", "t1@a-inbox"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for _, c := range list {
		if c.MessageCount != 1 {
			t.Errorf("%s counts its copies: %v", c.ThreadID, c.MessageIDs)
		}
	}
}

func TestStarredSentShowsRecipientAndFilters(t *testing.T) {
	s := newStarredTestStore(t)
	s.seedStarred(t,
		starredSeed{id: "sent", account: "a", folder: "sent", thread: "t-sent", starred: true, minute: 1},
		starredSeed{id: "in", account: "a", folder: "inbox", thread: "t-in", starred: true, minute: 2},
	)
	_, list := listStarred(t, s, "")
	if p := list[1].Participants; len(p) != 1 || p[0].Email != "to@example.com" {
		t.Errorf("sent row participants = %v", p)
	}
	if p := list[0].Participants; len(p) != 1 || p[0].Email != "in@example.com" {
		t.Errorf("inbox row participants = %v", p)
	}

	yes := true
	if err := s.UpdateFlagsBatch([]string{"sent"}, &yes, nil); err != nil {
		t.Fatalf("UpdateFlagsBatch: %v", err)
	}
	if got, _ := listStarred(t, s, "unread"); !slices.Equal(got, []string{"t-in@a-inbox"}) {
		t.Errorf("unread filter got %v", got)
	}
}

func TestSearchConversationsStarred(t *testing.T) {
	s := newStarredTestStore(t)
	s.seedStarred(t,
		starredSeed{id: "invoice1", account: "a", folder: "inbox", thread: "t1", starred: true, minute: 1},
		starredSeed{id: "invoice2", account: "b", folder: "archive", thread: "t2", starred: true, minute: 2},
		starredSeed{id: "invoice3", account: "a", folder: "inbox", thread: "t3", minute: 3},
		starredSeed{id: "invoice4", account: "a", folder: "trash", thread: "t4", starred: true, minute: 4},
		starredSeed{id: "lunch", account: "a", folder: "inbox", thread: "t5", starred: true, minute: 5},
	)
	results, total, err := s.SearchConversationsStarred("invoice", 0, 10, "")
	if err != nil {
		t.Fatalf("SearchConversationsStarred: %v", err)
	}
	got := []string{}
	for _, r := range results {
		got = append(got, fmt.Sprintf("%s@%s", r.ThreadID, r.FolderID))
	}
	if want := []string{"t2@b-archive", "t1@a-inbox"}; total != 2 || !slices.Equal(got, want) {
		t.Errorf("got %v (total %d), want %v", got, total, want)
	}
}

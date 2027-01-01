package message

import (
	"testing"
	"time"
)

// A reply draft belongs to the inbox mail it answers: the list marks the
// conversation, and the Drafts folder shows the whole thread.
func TestOpenDraftInConversation(t *testing.T) {
	s, db := newExpandCopiesTestStore(t)
	for _, f := range [][2]string{{"drafts-1", "drafts"}, {"trash-1", "trash"}, {"spam-1", "spam"}} {
		if _, err := db.Exec(`INSERT INTO folders (id, account_id, name, path, folder_type) VALUES (?, 'acct-1', ?, ?, ?)`, f[0], f[0], f[0], f[1]); err != nil {
			t.Fatal(err)
		}
	}
	seed := func(id, folderID, thread, inReplyTo string, uid uint32) {
		t.Helper()
		m := &Message{ID: id, AccountID: "acct-1", FolderID: folderID, UID: uid, MessageID: id + "@x", ThreadID: thread, InReplyTo: inReplyTo, Date: time.Now().UTC()}
		if err := s.Create(m); err != nil {
			t.Fatal(err)
		}
	}
	seed("mail", "inbox-1", "mail@x", "", 1)
	seed("sent", "sent-1", "mail@x", "mail@x", 2)
	seed("draft", "drafts-1", "mail@x", "mail@x", 3)
	seed("gone", "trash-1", "mail@x", "mail@x", 4)
	seed("junk", "spam-1", "mail@x", "mail@x", 5)
	seed("other", "inbox-1", "other@x", "", 6)

	check := func(name string, list []*Conversation, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(list) != 2 {
			t.Fatalf("%s: %d conversations, want 2", name, len(list))
		}
		for _, c := range list {
			if want := c.ThreadID == "mail@x"; c.HasDraft != want {
				t.Errorf("%s: %s HasDraft = %v, want %v", name, c.ThreadID, c.HasDraft, want)
			}
		}
	}
	list, err := s.ListConversationsByFolder("inbox-1", 0, 10, "newest", "")
	check("folder", list, err)
	list, err = s.ListConversationsUnifiedInbox(0, 10, "newest", "")
	check("unified", list, err)

	if _, err := db.Exec(`UPDATE messages SET is_starred = 1 WHERE id IN ('mail', 'other')`); err != nil {
		t.Fatal(err)
	}
	list, err = s.ListConversationsStarred(0, 10, "newest", "")
	check("starred", list, err)

	conv, err := s.GetConversation("mail@x", "drafts-1")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, m := range conv.Messages {
		got[m.ID] = m.IsDraft
	}
	if len(got) != 3 || !got["draft"] || got["mail"] || got["sent"] {
		t.Errorf("Drafts view shows %v, want mail, sent and the draft", got)
	}
}

func TestRestoreMoved(t *testing.T) {
	s, _ := newExpandCopiesTestStore(t)
	seedCopy(t, s, "a", "inbox-1", "a@x", 10)
	seedCopy(t, s, "b", "inbox-1", "b@x", 11)
	if err := s.MoveMessages([]string{"a", "b"}, "sent-1"); err != nil {
		t.Fatal(err)
	}
	seedCopy(t, s, "b2", "inbox-1", "b@x", 11) // a sync fetched it again
	for id, uid := range map[string]uint32{"a": 10, "b": 11} {
		if err := s.RestoreMoved(id, "inbox-1", uid); err != nil {
			t.Fatal(err)
		}
	}
	a, err := s.Get("a")
	if err != nil || a == nil || a.FolderID != "inbox-1" || a.UID != 10 {
		t.Fatalf("a = %+v, %v; want it back under UID 10", a, err)
	}
	if b, _ := s.Get("b"); b != nil {
		t.Fatal("duplicate row kept")
	}
}

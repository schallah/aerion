package message

import (
	"testing"
	"time"
)

// TestAuthResults checks that a message never looked at stays distinguishable
// from one without results, since only the former is fetched again.
func TestAuthResults(t *testing.T) {
	s, accountID, folderID := newBodyFailedTestStore(t)

	upsert := func(id, authResults string) {
		t.Helper()
		m := &Message{ID: id, AccountID: accountID, FolderID: folderID, UID: 1, Date: time.Now().UTC(), AuthResults: authResults}
		if err := s.Upsert(m); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(id, wantStored string, wantKnown bool) {
		t.Helper()
		stored, known, err := s.GetAuthResults(id)
		if err != nil {
			t.Fatal(err)
		}
		if stored != wantStored || known != wantKnown {
			t.Errorf("got %q, %v, want %q, %v", stored, known, wantStored, wantKnown)
		}
	}

	upsert("a", "")
	expect("a", "", false)

	if err := s.SetAuthResults("a", "[]"); err != nil {
		t.Fatal(err)
	}
	expect("a", "[]", true)

	// The same UID synced again replaces the stored headers.
	upsert("b", `[{"hop":0,"value":"x"}]`)
	expect("b", `[{"hop":0,"value":"x"}]`, true)

	if _, _, err := s.GetAuthResults("a"); err == nil {
		t.Error("expected an error for a missing message")
	}
}

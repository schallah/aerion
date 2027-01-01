package message

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// newAttachmentTestStore seeds account, folder and the given message IDs
// (attachments.message_id is a foreign key) and returns the attachment store.
func newAttachmentTestStore(t *testing.T, messageIDs ...string) *AttachmentStore {
	t.Helper()

	s, accountID, folderID := newBodyFailedTestStore(t)
	for i, id := range messageIDs {
		m := &Message{
			ID:          id,
			AccountID:   accountID,
			FolderID:    folderID,
			UID:         uint32(i + 1),
			Date:        time.Now(),
			BodyFetched: true,
		}
		if err := s.Create(m); err != nil {
			t.Fatalf("seed message %s: %v", id, err)
		}
	}
	return NewAttachmentStore(s.db)
}

func att(messageID, filename, contentID string) *Attachment {
	return &Attachment{
		ID:          uuid.New().String(),
		MessageID:   messageID,
		Filename:    filename,
		ContentType: "application/octet-stream",
		ContentID:   contentID,
		IsInline:    contentID != "",
	}
}

func byName(t *testing.T, s *AttachmentStore, messageID string) map[string]*Attachment {
	t.Helper()
	rows, err := s.GetByMessage(messageID)
	if err != nil {
		t.Fatalf("GetByMessage: %v", err)
	}
	m := make(map[string]*Attachment, len(rows))
	for _, r := range rows {
		m[r.Filename+"|"+r.ContentID] = r
	}
	if len(m) != len(rows) {
		t.Fatalf("duplicate rows for %s: %d rows, %d distinct", messageID, len(rows), len(m))
	}
	return m
}

// TestCreateBatchReconciles covers the re-fetch cases from #482: a message
// whose attachments are already stored must end up with exactly the freshly
// parsed set, keeping matched rows (ID + local path) and dropping stale ones.
func TestCreateBatchReconciles(t *testing.T) {
	const msg = "msg-1"
	const other = "msg-2"
	s := newAttachmentTestStore(t, msg, other)

	// First fetch: plain insert, plus an unrelated message in the same batch.
	first := []*Attachment{att(msg, "a.pdf", ""), att(msg, "b.docx", ""), att(other, "x.txt", "")}
	if err := s.CreateBatch(first); err != nil {
		t.Fatalf("first CreateBatch: %v", err)
	}
	got := byName(t, s, msg)
	if len(got) != 2 {
		t.Fatalf("after first batch: %d rows, want 2", len(got))
	}
	aID := got["a.pdf|"].ID
	if err := s.UpdateLocalPath(aID, "/tmp/a.pdf"); err != nil {
		t.Fatalf("UpdateLocalPath: %v", err)
	}

	// Re-fetch with fresh IDs and one new attachment: a.pdf keeps its row.
	second := []*Attachment{att(msg, "a.pdf", ""), att(msg, "b.docx", ""), att(msg, "c.docx", "")}
	if err := s.CreateBatch(second); err != nil {
		t.Fatalf("second CreateBatch: %v", err)
	}
	got = byName(t, s, msg)
	if len(got) != 3 {
		t.Fatalf("after second batch: %d rows, want 3", len(got))
	}
	if got["a.pdf|"].ID != aID {
		t.Errorf("a.pdf ID changed: %s → %s", aID, got["a.pdf|"].ID)
	}
	if got["a.pdf|"].LocalPath != "/tmp/a.pdf" {
		t.Errorf("a.pdf lost local path: %q", got["a.pdf|"].LocalPath)
	}
	if second[0].ID != aID {
		t.Errorf("matched attachment struct not given the stored ID: %s", second[0].ID)
	}
	if _, ok := got["c.docx|"]; !ok {
		t.Error("c.docx not inserted")
	}

	// Re-fetch that no longer has b.docx: its row is removed, a.pdf untouched.
	third := []*Attachment{att(msg, "a.pdf", ""), att(msg, "c.docx", "")}
	if err := s.CreateBatch(third); err != nil {
		t.Fatalf("third CreateBatch: %v", err)
	}
	got = byName(t, s, msg)
	if len(got) != 2 {
		t.Fatalf("after third batch: %d rows, want 2", len(got))
	}
	if _, ok := got["b.docx|"]; ok {
		t.Error("stale b.docx row not removed")
	}
	if got["a.pdf|"].ID != aID || got["a.pdf|"].LocalPath != "/tmp/a.pdf" {
		t.Error("a.pdf row changed on third batch")
	}

	// The unrelated message's row is untouched throughout.
	if otherRows := byName(t, s, other); len(otherRows) != 1 || otherRows["x.txt|"].ID != first[2].ID {
		t.Errorf("other message rows changed: %+v", otherRows)
	}
}

// TestCreateBatchSameFilename: two parts with the same filename but
// different content IDs are distinct rows and stay distinct on re-fetch.
func TestCreateBatchSameFilename(t *testing.T) {
	const msg = "msg-1"
	s := newAttachmentTestStore(t, msg)

	first := []*Attachment{att(msg, "image.png", "cid-1"), att(msg, "image.png", "cid-2")}
	if err := s.CreateBatch(first); err != nil {
		t.Fatalf("first CreateBatch: %v", err)
	}
	ids := map[string]string{}
	for k, r := range byName(t, s, msg) {
		ids[k] = r.ID
	}
	if len(ids) != 2 {
		t.Fatalf("want 2 rows, got %d", len(ids))
	}

	second := []*Attachment{att(msg, "image.png", "cid-1"), att(msg, "image.png", "cid-2")}
	if err := s.CreateBatch(second); err != nil {
		t.Fatalf("second CreateBatch: %v", err)
	}
	got := byName(t, s, msg)
	if len(got) != 2 {
		t.Fatalf("after re-batch: %d rows, want 2", len(got))
	}
	for k, id := range ids {
		if got[k].ID != id {
			t.Errorf("%s ID changed: %s → %s", k, id, got[k].ID)
		}
	}
}

// TestCreateBatchConcurrentWriters: records must not get lost while other
// connections write. CreateBatch reads before it writes, which SQLite refuses
// without waiting if the transaction did not take the write lock at the start.
func TestCreateBatchConcurrentWriters(t *testing.T) {
	const n = 400
	ids := make([]string, n+1)
	for i := range ids {
		ids[i] = fmt.Sprintf("m%d", i)
	}
	s := newAttachmentTestStore(t, ids...)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_, _ = s.db.Exec("UPDATE messages SET is_read = 1 - is_read WHERE id = ?", ids[n])
				}
			}
		}()
	}

	for _, id := range ids[:n] {
		if err := s.CreateBatch([]*Attachment{att(id, "a.zip", ""), att(id, "b.zip", "")}); err != nil {
			t.Errorf("CreateBatch %s: %v", id, err)
		}
	}
	close(stop)
	wg.Wait()

	for _, id := range ids[:n] {
		if got := len(byName(t, s, id)); got != 2 {
			t.Errorf("message %s has %d attachments, want 2", id, got)
		}
	}
}

// TestCreateBatchSkipsDeletedMessage: a message deleted during the fetch must
// not take the attachments of the rest of the batch down with it.
func TestCreateBatchSkipsDeletedMessage(t *testing.T) {
	s := newAttachmentTestStore(t, "m1", "m2")
	if err := s.CreateBatch([]*Attachment{att("m1", "a.zip", ""), att("gone", "x.zip", ""), att("m2", "b.zip", "")}); err != nil {
		t.Fatalf("CreateBatch: %v", err)
	}
	for _, id := range []string{"m1", "m2"} {
		if got := len(byName(t, s, id)); got != 1 {
			t.Errorf("message %s has %d attachments, want 1", id, got)
		}
	}
}

// Same-named attachments keep the order of the message and are numbered when
// the size is the same too, no matter how they are loaded (#580).
func TestAttachmentOccurrence(t *testing.T) {
	s := newAttachmentTestStore(t, "m1", "m2")
	sized := func(messageID, filename string, size int) *Attachment {
		a := att(messageID, filename, "")
		a.Size = size
		return a
	}
	batch := []*Attachment{
		sized("m1", "scan.pdf", 10),
		sized("m2", "scan.pdf", 10),
		sized("m1", "a.pdf", 10),
		sized("m1", "scan.pdf", 20),
		sized("m1", "scan.pdf", 10),
	}
	if err := s.CreateBatch(batch); err != nil {
		t.Fatalf("CreateBatch: %v", err)
	}

	for i, want := range []int{0, 0, 0, 0, 1} {
		got, err := s.Get(batch[i].ID)
		if err != nil || got == nil {
			t.Fatalf("Get %d: %v, %v", i, got, err)
		}
		if got.ID != batch[i].ID || got.Occurrence != want {
			t.Errorf("attachment %d: occurrence %d, want %d", i, got.Occurrence, want)
		}
	}

	if got, err := s.Get("missing"); got != nil || err != nil {
		t.Errorf("missing attachment: got %v, %v", got, err)
	}
}

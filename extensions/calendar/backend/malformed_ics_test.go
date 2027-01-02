package backend

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

// TestMalformedICS checks that calendar data go-ical panics on is reported as
// an error wherever a blob is read.
func TestMalformedICS(t *testing.T) {
	blob := strings.Replace(sampleNonRecurringICS, "BEGIN:VEVENT", "BEGIN:VEVENT\nX-A;B=c", 1)
	readers := []struct {
		name string
		read func() error
	}{
		{"decodeICS", func() error { _, err := decodeICS(blob); return err }},
		{"ParseCalendarObject", func() error { _, err := ParseCalendarObject(blob); return err }},
		{"ExpandInRange", func() error {
			_, err := ExpandInRange(Event{ICSBlob: blob, RRuleText: "FREQ=DAILY"}, nil, time.Unix(0, 0), time.Now())
			return err
		}},
		{"parseAlarmTemplates", func() error { _, err := parseAlarmTemplates(blob); return err }},
		{"translateICSToGoogleJSON", func() error { _, err := translateICSToGoogleJSON(blob); return err }},
		{"translateICSToGraphEvent", func() error { _, err := translateICSToGraphEvent(blob); return err }},
		{"decodeVCalendar", func() error { _, err := decodeVCalendar(blob); return err }},
		{"addEXDATE", func() error { _, err := addEXDATE(blob, 0, false); return err }},
	}
	for _, r := range readers {
		t.Run(r.name, func(t *testing.T) {
			if err := r.read(); err == nil {
				t.Error("no error for malformed calendar data")
			}
		})
	}
}

// TestSyncCalendar_Panic checks that a panic in a provider becomes an error.
func TestSyncCalendar_Panic(t *testing.T) {
	broken := struct{ Provider }{} // every method panics
	if err := syncCalendar(context.Background(), broken, Source{}, Calendar{}); err == nil {
		t.Error("no error for a provider that panicked")
	}
}

// TestWithTx_Panic checks that a panic in a transaction does not leave the
// database locked.
func TestWithTx_Panic(t *testing.T) {
	store := newTestStore(t)
	func() {
		defer func() { _ = recover() }()
		_ = store.WithTx(func(tx *sql.Tx) error {
			if err := store.CreateSourceTx(tx, Source{ID: "a", Type: SourceTypeLocal, Name: "A"}); err != nil {
				t.Errorf("CreateSourceTx: %v", err)
			}
			panic("test")
		})
	}()
	done := make(chan error, 1)
	go func() {
		done <- store.WithTx(func(tx *sql.Tx) error {
			return store.CreateSourceTx(tx, Source{ID: "b", Type: SourceTypeLocal, Name: "B"})
		})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("write after the panic: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the database is still locked")
	}
	if src, _ := store.GetSource("a"); src != nil {
		t.Error("the write before the panic was kept")
	}
}

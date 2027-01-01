package backend

import (
	"database/sql"
	"fmt"
	"testing"
	"time"
)

// newAlarmTestStore returns a store with one local calendar.
func newAlarmTestStore(t testing.TB) (*Store, string) {
	t.Helper()
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	err = store.WithTx(func(tx *sql.Tx) error {
		if err := store.CreateSourceTx(tx, Source{ID: "src", Type: SourceTypeLocal, Name: "Local", Enabled: true, Writable: true}); err != nil {
			return err
		}
		return store.CreateCalendarTx(tx, Calendar{ID: "cal", SourceID: "src", DisplayName: "Local", Visible: true})
	})
	if err != nil {
		t.Fatal(err)
	}
	return store, "cal"
}

// storeEvent saves an ICS event the way a sync does, without computing alarms.
func storeEvent(t testing.TB, store *Store, calID, id, lines string) {
	t.Helper()
	parsed, err := ParseCalendarObject(wrapICS("BEGIN:VEVENT\nUID:" + id + "\n" + lines + "\nEND:VEVENT"))
	if err != nil {
		t.Fatal(err)
	}
	ev := parsed.Master
	ev.ID, ev.CalendarID = id, calID
	if err := store.WithTx(func(tx *sql.Tx) error { return store.UpsertEventTx(tx, ev) }); err != nil {
		t.Fatal(err)
	}
}

func alarmLines(trigger string) string {
	return "BEGIN:VALARM\nACTION:DISPLAY\nTRIGGER:" + trigger + "\nDESCRIPTION:x\nEND:VALARM"
}

func refreshAt(t *testing.T, store *Store, now time.Time) []Alarm {
	t.Helper()
	skipped, err := store.RefreshAlarms(now)
	if err != nil || skipped != 0 {
		t.Fatalf("RefreshAlarms: skipped %d, err %v", skipped, err)
	}
	alarms, err := store.PendingAlarmsInRange(now.Unix(), now.Add(24*time.Hour).Unix())
	if err != nil {
		t.Fatal(err)
	}
	return alarms
}

// An event stored months ahead gets its reminder when its time comes, without
// the event changing again.
func TestRefreshAlarms_DistantEventGetsItsReminder(t *testing.T) {
	store, calID := newAlarmTestStore(t)
	storeEvent(t, store, calID, "far", "DTSTART;VALUE=DATE:20271019\nDTEND;VALUE=DATE:20271020\nSUMMARY:Waste\n"+alarmLines("-PT5H"))

	loc := configuredTZ()
	if got := refreshAt(t, store, time.Date(2027, 1, 1, 12, 0, 0, 0, loc)); len(got) != 0 {
		t.Fatalf("January: want no alarm, got %d", len(got))
	}
	got := refreshAt(t, store, time.Date(2027, 10, 18, 12, 0, 0, 0, loc))
	want := time.Date(2027, 10, 18, 19, 0, 0, 0, loc).Unix()
	if len(got) != 1 || got[0].TriggerUnix != want {
		t.Fatalf("the evening before: want one alarm at %d, got %+v", want, got)
	}
}

// A weekly series keeps its reminders beyond the first week.
func TestRefreshAlarms_SeriesKeepsGoing(t *testing.T) {
	store, calID := newAlarmTestStore(t)
	storeEvent(t, store, calID, "weekly", "DTSTART:20270104T100000Z\nDTEND:20270104T110000Z\nRRULE:FREQ=WEEKLY\nSUMMARY:Standup\n"+alarmLines("-PT15M"))
	for week := range 12 {
		day := time.Date(2027, 1, 4+7*week, 8, 0, 0, 0, time.UTC)
		got := refreshAt(t, store, day)
		if len(got) != 1 || got[0].TriggerUnix != day.Add(105*time.Minute).Unix() {
			t.Fatalf("week %d: got %+v", week, got)
		}
	}
}

// A reminder after the start of an all-day series ("7:00 on the day") must
// survive a refresh during the night before it fires.
func TestRefreshAlarms_KeepsReminderAfterStart(t *testing.T) {
	store, calID := newAlarmTestStore(t)
	storeEvent(t, store, calID, "morning", "DTSTART;VALUE=DATE:20270104\nDTEND;VALUE=DATE:20270105\nRRULE:FREQ=WEEKLY\nSUMMARY:Waste\n"+alarmLines("PT7H"))
	now := time.Date(2027, 1, 11, 5, 0, 0, 0, configuredTZ())
	if got := refreshAt(t, store, now); len(got) != 1 || got[0].TriggerUnix != now.Add(2*time.Hour).Unix() {
		t.Fatalf("got %+v", got)
	}
}

// A moved event loses the reminder of its old time; one that already fired or
// was dismissed does not come back.
func TestRefreshAlarms_MovedAndHandled(t *testing.T) {
	store, calID := newAlarmTestStore(t)
	now := time.Date(2027, 1, 4, 8, 0, 0, 0, time.UTC)
	storeEvent(t, store, calID, "ev", "DTSTART:20270104T100000Z\nDTEND:20270104T110000Z\nSUMMARY:A\n"+alarmLines("-PT15M"))
	if got := refreshAt(t, store, now); len(got) != 1 {
		t.Fatalf("before the move: got %+v", got)
	}

	storeEvent(t, store, calID, "ev", "DTSTART:20270104T140000Z\nDTEND:20270104T150000Z\nSUMMARY:A\n"+alarmLines("-PT15M"))
	got := refreshAt(t, store, now)
	if len(got) != 1 || got[0].TriggerUnix != now.Add(345*time.Minute).Unix() {
		t.Fatalf("after the move: got %+v", got)
	}

	if err := store.MarkAlarmDismissed(got[0].ID); err != nil {
		t.Fatal(err)
	}
	if got := refreshAt(t, store, now); len(got) != 0 {
		t.Fatalf("dismissed reminder came back: %+v", got)
	}

	storeEvent(t, store, calID, "ev", "DTSTART:20270104T160000Z\nDTEND:20270104T170000Z\nSUMMARY:A\n"+alarmLines("-PT15M"))
	if got := refreshAt(t, store, now); len(got) != 1 {
		t.Fatalf("second move: got %+v", got)
	}
	storeEvent(t, store, calID, "ev", "DTSTART:20270104T160000Z\nDTEND:20270104T170000Z\nSUMMARY:A")
	if got := refreshAt(t, store, now); len(got) != 0 {
		t.Fatalf("removed reminder still pending: %+v", got)
	}
}

func BenchmarkRefreshAlarms(b *testing.B) {
	store, calID := newAlarmTestStore(b)
	for i := range 3000 {
		day := time.Date(2026, 1, 1+i%700, 9, 0, 0, 0, time.UTC).Format("20060102T150405Z")
		lines := fmt.Sprintf("DTSTART:%s\nDTEND:%s\nSUMMARY:E", day, day)
		if i%10 == 0 {
			lines += "\nRRULE:FREQ=WEEKLY"
		}
		storeEvent(b, store, calID, fmt.Sprintf("ev%d", i), lines+"\n"+alarmLines("-PT15M"))
	}
	now := time.Date(2027, 1, 4, 8, 0, 0, 0, time.UTC)
	for b.Loop() {
		if _, err := store.RefreshAlarms(now); err != nil {
			b.Fatal(err)
		}
	}
}

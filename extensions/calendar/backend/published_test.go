package backend

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
)

type switchStore bool

func (s *switchStore) IsExtensionEnabled(string) (bool, error) { return bool(*s), nil }

type logOnlyCore struct{ coreapi.Core }

func (logOnlyCore) Log() coreapi.Logger { return noLog{} }

type noLog struct{}

func (noLog) Debug(string) {}
func (noLog) Info(string)  {}
func (noLog) Warn(string)  {}
func (noLog) Error(string) {}

func newPublished(t *testing.T) (coreapi.Calendar, *Store, *switchStore) {
	t.Helper()
	SetConfiguredTimezone("Europe/Berlin")
	t.Cleanup(func() { SetConfiguredTimezone("") })
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	enabled := switchStore(true)
	b := NewCalendarBridge(CalendarBridgeDeps{SettingsStore: &enabled, Core: logOnlyCore{}})
	b.initOnce.Do(func() { b.api = NewAPI(store, nil, nil, nil) }) // no syncer, no alarms
	ext := NewExtension()
	if ext.Published() != nil {
		t.Error("something is published without a bridge")
	}
	ext.Attach(b)
	if err := store.WithTx(func(tx *sql.Tx) error {
		if err := store.CreateSourceTx(tx, Source{ID: "src", Type: SourceTypeLocal, Name: "Home", AccountID: "acct"}); err != nil {
			return err
		}
		for _, id := range []string{"work", "private"} {
			if err := store.CreateCalendarTx(tx, Calendar{ID: id, SourceID: "src", URL: id, DisplayName: id}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return ext.Published().(coreapi.Calendar), store, &enabled
}

func addEvent(t *testing.T, store *Store, ev Event, lines string) {
	t.Helper()
	ev.UID = ev.ID
	if ev.CalendarID == "" {
		ev.CalendarID = "work"
	}
	ev.ICSBlob = vevent(ev.ID, lines)
	if err := store.WithTx(func(tx *sql.Tx) error { return store.UpsertEventTx(tx, ev) }); err != nil {
		t.Fatal(err)
	}
}

func vevent(uid, lines string) string {
	return strings.ReplaceAll("BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:x\nBEGIN:VEVENT\nUID:"+uid+"\nDTSTAMP:20260101T000000Z\n"+lines+"\nEND:VEVENT\nEND:VCALENDAR\n", "\n", "\r\n")
}

func berlin(t *testing.T, value string) time.Time {
	t.Helper()
	got, err := time.ParseInLocation("2006-01-02 15:04", value, configuredTZ())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestPublishedCalendar(t *testing.T) {
	calendar, store, enabled := newPublished(t)
	infos, err := calendar.ListCalendars()
	if err != nil || len(infos) != 2 || infos[0].SourceName != "Home" || infos[0].AccountID != "acct" {
		t.Fatalf("calendars = %+v, %v", infos, err)
	}

	span := func(id, start, end string) Event {
		return Event{ID: id, Summary: id, DTStartUnix: berlin(t, start).Unix(), DTEndUnix: berlin(t, end).Unix()}
	}
	lunch := span("lunch", "2026-03-27 12:00", "2026-03-27 13:00")
	lunch.Summary, lunch.Location, lunch.Transparency = `Lunch\, with Bea`, "Cafe", "free"
	lunch.Description = `<html><style>p{}</style><p>Hello&nbsp;<b>you</b></p><p>Bye</p></html>`
	lunch.Organizer = &Organizer{Email: "bea@x.test", CommonName: "Bea"}
	lunch.Attendees = []Attendee{{Email: "me@x.test", PartStat: PartStatAccepted}}
	addEvent(t, store, lunch, "")
	hidden := span("secret", "2026-03-27 12:00", "2026-03-27 13:00")
	hidden.CalendarID = "private"
	addEvent(t, store, hidden, "")
	// All day on the two days around the change to daylight saving time
	trip := span("trip", "2026-03-28 00:00", "2026-03-30 00:00")
	trip.IsAllDay = true
	addEvent(t, store, trip, "")
	// Every night from 22:00 to 06:00; the one of the 25th was moved to the 27th
	shift := span("shift", "2026-03-20 22:00", "2026-03-21 06:00")
	shift.RRuleText, shift.TZName = "FREQ=DAILY;COUNT=7", "Europe/Berlin"
	addEvent(t, store, shift, "DTSTART;TZID=Europe/Berlin:20260320T220000\nDTEND;TZID=Europe/Berlin:20260321T060000\nRRULE:FREQ=DAILY;COUNT=7\nSUMMARY:shift")
	if err := store.WithTx(func(tx *sql.Tx) error {
		return store.UpsertOverrideTx(tx, "shift", berlin(t, "2026-03-25 22:00").Unix(), vevent("shift",
			"RECURRENCE-ID;TZID=Europe/Berlin:20260325T220000\nDTSTART;TZID=Europe/Berlin:20260327T150000\nDTEND;TZID=Europe/Berlin:20260327T160000\nSUMMARY:moved"))
	}); err != nil {
		t.Fatal(err)
	}
	broken := span("broken", "2026-03-01 08:00", "2026-03-01 09:00")
	broken.RRuleText = "FREQ=DAILY"
	addEvent(t, store, broken, "DTSTART:nonsense\nRRULE:FREQ=DAILY")

	list := func(from, to string) string {
		events, err := calendar.ListEvents([]string{"work"}, berlin(t, from), berlin(t, to))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, ev := range events {
			if ev.Description != "" || ev.Organizer != nil || ev.Attendees != nil {
				t.Errorf("%s has details in the list", ev.Title)
			}
			out = append(out, fmt.Sprintf("%s %s-%s", ev.Title, ev.Start.Format("02T15"), ev.End.Format("02T15")))
		}
		return strings.Join(out, "; ")
	}
	for _, c := range [][3]string{
		// The night before reaches into the day, the moved occurrence is there, the one of the 25th is gone
		{"2026-03-27 00:00", "2026-03-28 00:00", "shift 26T22-27T06; Lunch, with Bea 27T12-27T13; moved 27T15-27T16"},
		{"2026-03-25 21:00", "2026-03-26 21:00", ""},
		{"2026-03-29 00:00", "2026-03-30 00:00", "trip 28T00-30T00"},
		{"2026-03-30 00:00", "2026-03-31 00:00", ""},
		{"2026-03-27 12:30", "2026-03-27 12:40", "Lunch, with Bea 27T12-27T13"},
		{"2026-03-27 13:00", "2026-03-27 15:00", ""},
	} {
		if got := list(c[0], c[1]); got != c[2] {
			t.Errorf("%s to %s:\n got %s\nwant %s", c[0], c[1], got, c[2])
		}
	}

	events, err := calendar.ListEvents([]string{"work"}, berlin(t, "2026-03-20 00:00"), berlin(t, "2026-04-01 00:00"))
	if err != nil || len(events) != 9 {
		t.Fatalf("%d events, %v", len(events), err)
	}
	for _, listed := range events {
		ev, err := calendar.GetEvent(listed.ID)
		if err != nil || ev == nil || ev.Title != listed.Title || !ev.Start.Equal(listed.Start) || ev.CalendarID != "work" {
			t.Errorf("get %s = %+v, %v", listed.ID, ev, err)
		}
	}
	ev, err := calendar.GetEvent(occurrenceID("lunch", lunch.DTStartUnix))
	if err != nil || ev == nil {
		t.Fatalf("lunch: %v", err)
	}
	if ev.Description != "Hello you\nBye" || !ev.Free || ev.Organizer.Email != "bea@x.test" || ev.Attendees[0].Status != "ACCEPTED" {
		t.Errorf("lunch = %+v", ev)
	}
	for _, id := range []string{"", "lunch", ":1", "lunch:x", "lunch:1", occurrenceID("shift", berlin(t, "2026-03-25 22:00").Unix())} {
		if ev, err := calendar.GetEvent(id); err != nil || ev != nil {
			t.Errorf("get %q = %+v, %v", id, ev, err)
		}
	}

	*enabled = false
	if _, err := calendar.ListCalendars(); err == nil {
		t.Error("readable while disabled")
	}
	if _, err := calendar.ListEvents([]string{"work"}, time.Now(), time.Now()); err == nil {
		t.Error("events readable while disabled")
	}
	if _, err := calendar.GetEvent("lunch:1"); err == nil {
		t.Error("event readable while disabled")
	}
}

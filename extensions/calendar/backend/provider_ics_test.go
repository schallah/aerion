package backend

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// memSecrets is a working in-memory coreapi.Secrets.
type memSecrets struct {
	values map[string]string
	setErr error
}

func (m *memSecrets) Set(key, value string) error {
	if m.setErr != nil {
		return m.setErr
	}
	m.values[key] = value
	return nil
}
func (m *memSecrets) Get(key string) (string, error) { return m.values[key], nil }
func (m *memSecrets) Delete(key string) error        { delete(m.values, key); return nil }
func (m *memSecrets) DeleteAll() error               { m.values = map[string]string{}; return nil }

type recordingLogger struct{ lines []string }

func (l *recordingLogger) Debug(s string) { l.lines = append(l.lines, s) }
func (l *recordingLogger) Info(s string)  { l.lines = append(l.lines, s) }
func (l *recordingLogger) Warn(s string)  { l.lines = append(l.lines, s) }
func (l *recordingLogger) Error(s string) { l.lines = append(l.lines, s) }

// icsFeedServer serves a replaceable feed with an ETag and honors
// If-None-Match.
type icsFeedServer struct {
	mu     sync.Mutex
	body   string
	etag   string
	status int // 0 = 200
	full   int // answers with a body
	cached int // 304 answers
}

func (f *icsFeedServer) set(etag, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.etag, f.body, f.status = etag, body, 0
}

func (f *icsFeedServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	if f.etag != "" && r.Header.Get("If-None-Match") == f.etag {
		f.cached++
		w.WriteHeader(http.StatusNotModified)
		return
	}
	f.full++
	w.Header().Set("ETag", f.etag)
	_, _ = w.Write([]byte(f.body))
}

type icsFixture struct {
	t        *testing.T
	dir      string
	feed     *icsFeedServer
	store    *Store
	secrets  *memSecrets
	log      *recordingLogger
	events   *recordingEventBus
	api      *API
	syncer   *Syncer
	sourceID string
	calID    string
}

// newICSFixture subscribes to body through the real API. The first sync has
// not run yet.
func newICSFixture(t *testing.T, body string) *icsFixture {
	t.Helper()
	f := &icsFixture{t: t, dir: t.TempDir(), feed: &icsFeedServer{}, log: &recordingLogger{}, events: &recordingEventBus{},
		secrets: &memSecrets{values: map[string]string{}}}
	f.feed.set(`"v1"`, body)
	srv := httptest.NewServer(f.feed)
	t.Cleanup(srv.Close)

	store, err := NewStore(f.dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	f.store = store
	f.api = NewAPI(store, f.secrets, nil, nil)
	f.syncer = NewSyncer(store, f.secrets, f.events, nil, nil, nil, f.log)
	f.sourceID, err = f.api.AddICSSource(" School ", srv.URL+"/"+icsTestToken+"/feed.ics", "#112233")
	if err != nil {
		t.Fatalf("AddICSSource: %v", err)
	}
	f.calID = f.calendar().ID
	f.feed.full = 0
	return f
}

func (f *icsFixture) calendar() Calendar {
	f.t.Helper()
	cals, err := f.store.ListCalendars(f.sourceID)
	if err != nil || len(cals) != 1 {
		f.t.Fatalf("ListCalendars: %d, %v; want exactly one", len(cals), err)
	}
	return cals[0]
}

func (f *icsFixture) sync() {
	f.t.Helper()
	if err := f.syncer.SyncSource(context.Background(), f.sourceID); err != nil {
		f.t.Fatalf("SyncSource: %v", err)
	}
}

func (f *icsFixture) stored() map[string]Event {
	f.t.Helper()
	events, err := f.store.ListEventsForExpansion([]string{f.calID})
	if err != nil {
		f.t.Fatalf("list events: %v", err)
	}
	out := make(map[string]Event, len(events))
	for _, ev := range events {
		out[ev.UID] = ev
	}
	return out
}

func twoEvents() string {
	return icsDoc(append(icsEventLines("a", "20260201T100000Z", "A"), icsEventLines("b", "20260202T100000Z", "B")...)...)
}

func TestAddICSSource_CreatesReadOnlySubscription(t *testing.T) {
	f := newICSFixture(t, twoEvents())
	src, err := f.store.GetSource(f.sourceID)
	if err != nil {
		t.Fatal(err)
	}
	cal := f.calendar()
	if src.Type != SourceTypeICS || src.Writable || cal.Writable {
		t.Errorf("type=%q source writable=%v calendar writable=%v; want a read-only ics source", src.Type, src.Writable, cal.Writable)
	}
	if src.SyncIntervalMin != 240 || src.Name != "School" || cal.DisplayName != "School" || cal.Color != "#112233" {
		t.Errorf("unexpected source/calendar: %+v / %+v", src, cal)
	}
	if !strings.Contains(f.secrets.values[f.sourceID], icsTestToken) {
		t.Error("the full URL must be in the secret store")
	}

	// Read-only must survive a sync, and every write path must refuse.
	f.sync()
	if src, _ = f.store.GetSource(f.sourceID); src.Writable {
		t.Error("sync flipped the source to writable")
	}
	in := EventInput{CalendarID: f.calID, Summary: "x", DTStartUnix: 1, DTEndUnix: 2}
	if _, err := f.api.CreateEvent(in); !errors.Is(err, ErrNotWritable) {
		t.Errorf("CreateEvent: got %v, want ErrNotWritable", err)
	}
	if err := f.api.DeleteEvent(f.stored()["a"].ID, EditScopeAll, 0); !errors.Is(err, ErrNotWritable) {
		t.Errorf("DeleteEvent: got %v, want ErrNotWritable", err)
	}
	p := ProviderForSource(*src, ProviderDeps{Store: f.store, Secrets: f.secrets})
	if p.Capabilities().CanWrite {
		t.Error("provider claims to be writable")
	}
	if _, err := p.PushEvent(context.Background(), *src, cal, Event{}); !errors.Is(err, ErrNotWritable) {
		t.Errorf("PushEvent: got %v, want ErrNotWritable", err)
	}
}

func TestAddICSSource_FailureLeavesNothingBehind(t *testing.T) {
	feed := &icsFeedServer{}
	srv := httptest.NewServer(feed)
	defer srv.Close()
	store := newTestStore(t)
	secrets := &memSecrets{values: map[string]string{}}
	api := NewAPI(store, secrets, nil, nil)
	good := srv.URL + "/" + icsTestToken

	try := func(name, title, url string) {
		t.Helper()
		_, err := api.AddICSSource(title, url, "")
		if err == nil {
			t.Errorf("%s: expected an error", name)
			return
		}
		if strings.Contains(err.Error(), icsTestToken) {
			t.Errorf("%s: error leaks the address: %v", name, err)
		}
		if sources, _ := store.ListSources(); len(sources) != 0 || len(secrets.values) != 0 {
			t.Errorf("%s: left %d sources and %d secrets behind", name, len(sources), len(secrets.values))
		}
	}
	feed.set("", twoEvents())
	try("no name", "  ", good)
	try("no url", "School", "")
	try("bad scheme", "School", "ftp://example.com/"+icsTestToken)
	feed.set("", "<html>login</html>")
	try("web page", "School", good)
	feed.status = http.StatusForbidden
	try("forbidden", "School", good)
	feed.set("", twoEvents())
	secrets.setErr = errors.New("keyring locked")
	try("secret store fails", "School", good)
}

func TestICSSync_InitialUpdateDelete(t *testing.T) {
	f := newICSFixture(t, twoEvents())
	f.sync()
	before := f.stored()
	if len(before) != 2 {
		t.Fatalf("got %d events, want 2", len(before))
	}

	// a changes, b disappears, c is new.
	f.feed.set(`"v2"`, icsDoc(append(icsEventLines("a", "20260201T120000Z", "A moved"), icsEventLines("c", "20260203T100000Z", "C")...)...))
	f.sync()
	after := f.stored()
	if len(after) != 2 || after["a"].Summary != "A moved" || after["c"].Summary != "C" {
		t.Fatalf("unexpected events: %+v", after)
	}
	if after["a"].ID != before["a"].ID {
		t.Error("a changed event must keep its row ID")
	}
	if src, _ := f.store.GetSource(f.sourceID); src.LastError != "" || src.LastSyncedAt == 0 {
		t.Errorf("source status: error %q, synced %d", src.LastError, src.LastSyncedAt)
	}
}

func TestICSSync_NotModifiedAndForceResync(t *testing.T) {
	series := append(icsEventLines("s", "20260105T190000Z", "Weekly", "RRULE:FREQ=WEEKLY;COUNT=3"),
		"BEGIN:VEVENT", "UID:s", "DTSTAMP:20260101T000000Z", "RECURRENCE-ID:20260112T190000Z",
		"DTSTART:20260112T200000Z", "SUMMARY:Moved", "END:VEVENT")
	f := newICSFixture(t, icsDoc(append(series, icsEventLines("b", "20260202T100000Z", "B")...)...))
	f.sync()
	before := f.stored()

	f.sync()
	if f.feed.full != 1 || f.feed.cached != 1 {
		t.Errorf("second sync: %d full, %d cached; want 1 and 1", f.feed.full, f.feed.cached)
	}
	if got := f.stored(); len(got) != 2 {
		t.Errorf("a 304 must keep all events, got %d", len(got))
	}

	// Damage a row, as an older parser might have; only a full pass heals it.
	if _, err := f.store.DB().Exec(`UPDATE events SET summary = 'stale' WHERE uid = 's'`); err != nil {
		t.Fatal(err)
	}
	if err := f.syncer.ForceResyncSource(context.Background(), f.sourceID); err != nil {
		t.Fatalf("ForceResyncSource: %v", err)
	}
	after := f.stored()
	if f.feed.full != 2 {
		t.Error("force resync must download the feed unconditionally")
	}
	if after["s"].Summary != "Weekly" || after["s"].ID != before["s"].ID {
		t.Errorf("force resync: summary %q, same ID %v", after["s"].Summary, after["s"].ID == before["s"].ID)
	}
	if ovs, _ := f.store.ListOverrides(after["s"].ID); len(ovs) != 1 {
		t.Errorf("got %d overrides, want 1", len(ovs))
	}

	// An event that vanished while the etags are blank must go as well.
	f.feed.set(`"v3"`, icsDoc(series...))
	if err := f.syncer.ForceResyncSource(context.Background(), f.sourceID); err != nil {
		t.Fatalf("ForceResyncSource: %v", err)
	}
	if _, still := f.stored()["b"]; still {
		t.Error("removed event survived a force resync")
	}
}

func TestICSSync_NewDTSTAMPRewritesNothing(t *testing.T) {
	f := newICSFixture(t, twoEvents())
	f.sync()
	// A marker in a column the sync would overwrite.
	if _, err := f.store.DB().Exec(`UPDATE events SET location = 'marker'`); err != nil {
		t.Fatal(err)
	}
	f.feed.set(`"v2"`, strings.ReplaceAll(twoEvents(), "DTSTAMP:20260101T000000Z", "DTSTAMP:20261230T120000Z"))
	f.sync()
	for uid, ev := range f.stored() {
		if ev.Location != "marker" {
			t.Errorf("event %s was rewritten although only DTSTAMP changed", uid)
		}
	}
}

func TestICSSync_BadAnswersKeepEvents(t *testing.T) {
	full := twoEvents()
	cases := map[string]func(*icsFeedServer){
		"server error": func(s *icsFeedServer) { s.status = http.StatusInternalServerError },
		"not found":    func(s *icsFeedServer) { s.status = http.StatusNotFound },
		"web page":     func(s *icsFeedServer) { s.set(`"x"`, "<html>maintenance</html>") },
		"truncated":    func(s *icsFeedServer) { s.set(`"x"`, full[:len(full)-40]) },
		"empty body":   func(s *icsFeedServer) { s.set(`"x"`, "") },
		"all unreadable": func(s *icsFeedServer) {
			s.set(`"x"`, icsDoc("BEGIN:VEVENT", "UID:z", "SUMMARY:no start", "END:VEVENT"))
		},
	}
	for name, breakFeed := range cases {
		t.Run(name, func(t *testing.T) {
			f := newICSFixture(t, full)
			f.sync()
			ctag := f.calendar().Ctag
			breakFeed(f.feed)
			err := f.syncer.SyncSource(context.Background(), f.sourceID)
			if err == nil {
				t.Fatal("expected an error")
			}
			if got := f.stored(); len(got) != 2 {
				t.Errorf("got %d events, want the 2 existing ones", len(got))
			}
			if f.calendar().Ctag != ctag {
				t.Error("validators of a bad answer must not be stored")
			}
			src, _ := f.store.GetSource(f.sourceID)
			if src.LastError == "" {
				t.Error("the failure must be recorded on the source")
			}
		})
	}
}

func TestICSSync_EmptyCalendarClearsEvents(t *testing.T) {
	f := newICSFixture(t, twoEvents())
	f.sync()
	f.feed.set(`"v2"`, icsDoc())
	f.sync()
	if got := f.stored(); len(got) != 0 {
		t.Errorf("got %d events, want 0", len(got))
	}
}

func TestICSSync_OneBadEventDoesNotAffectOthers(t *testing.T) {
	f := newICSFixture(t, twoEvents())
	f.sync()
	for name, bad := range map[string]string{
		"panics in go-ical": "DTSTART;TZID=Europe/Berlin",
		"no colon":          "garbage",
		"bad date":          "DTSTART:tomorrow",
	} {
		lines := append([]string{"BEGIN:VEVENT", "UID:a", bad, "SUMMARY:Broken", "END:VEVENT"},
			icsEventLines("b", "20260202T100000Z", "B "+name)...)
		lines = append(lines, "BEGIN:VEVENT", "UID:rule", "DTSTART:20260101T100000Z", "RRULE:FREQ=NEVER", "END:VEVENT")
		f.feed.set(`"`+name+`"`, icsDoc(lines...))
		f.log.lines = nil
		f.sync()
		got := f.stored()
		if len(got) != 2 || got["a"].Summary != "A" || got["b"].Summary != "B "+name {
			t.Errorf("%s: want the old version of a and the new b, got %+v", name, got)
		}
		if len(f.log.lines) != 2 {
			t.Errorf("%s: want two warnings, got %q", name, f.log.lines)
		}
	}
}

func TestICSSync_MovedEventReplacesPendingAlarm(t *testing.T) {
	alarm := []string{"BEGIN:VALARM", "ACTION:DISPLAY", "TRIGGER:-PT15M", "END:VALARM"}
	start := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)
	doc := func(at time.Time) string {
		return icsDoc(icsEventLines("a", at.Format("20060102T150405Z"), "A", alarm...)...)
	}
	f := newICSFixture(t, doc(start))
	f.sync()
	moved := start.Add(48 * time.Hour)
	f.feed.set(`"v2"`, doc(moved))
	f.sync()
	alarms, err := f.store.PendingAlarmsInRange(0, moved.Add(time.Hour).Unix())
	if err != nil {
		t.Fatal(err)
	}
	if len(alarms) != 1 || alarms[0].TriggerUnix != moved.Add(-15*time.Minute).Unix() {
		t.Errorf("want exactly the alarm of the new time, got %+v", alarms)
	}
}

// The feed address must not reach the database file, the log or the events
// sent to the frontend — not even when a sync fails.
func TestICSSync_AddressStaysSecret(t *testing.T) {
	f := newICSFixture(t, twoEvents())
	f.sync()
	f.feed.status = http.StatusBadGateway
	if err := f.syncer.SyncSource(context.Background(), f.sourceID); err == nil {
		t.Fatal("expected an error")
	}
	for _, line := range f.log.lines {
		if strings.Contains(line, icsTestToken) {
			t.Errorf("log leaks the address: %s", line)
		}
	}
	for _, ev := range f.events.events() {
		if payload, ok := ev.Payload.(map[string]any); ok {
			for key, v := range payload {
				if s, ok := v.(string); ok && strings.Contains(s, icsTestToken) {
					t.Errorf("event %s leaks the address in %s", ev.Name, key)
				}
			}
		}
	}
	files := 0
	err := filepath.WalkDir(f.dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files++
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), icsTestToken) {
			t.Errorf("%s contains the address", filepath.Base(path))
		}
		return nil
	})
	if err != nil || files == 0 {
		t.Fatalf("scanned %d files: %v", files, err)
	}
}

func TestICSSync_MissingAddressIsReported(t *testing.T) {
	f := newICSFixture(t, twoEvents())
	f.sync()
	_ = f.secrets.Delete(f.sourceID)
	if err := f.syncer.SyncSource(context.Background(), f.sourceID); err == nil || !strings.Contains(err.Error(), "add it again") {
		t.Errorf("got %v", err)
	}
	if len(f.stored()) != 2 {
		t.Error("events must stay")
	}
}

func TestICSSource_RenameAndDelete(t *testing.T) {
	f := newICSFixture(t, twoEvents())
	f.sync()
	if err := f.api.RenameSource(f.sourceID, "Holidays"); err != nil {
		t.Fatal(err)
	}
	if got := f.calendar().DisplayName; got != "Holidays" {
		t.Errorf("calendar is still called %q", got)
	}
	if err := f.api.DeleteSource(f.sourceID); err != nil {
		t.Fatal(err)
	}
	if len(f.secrets.values) != 0 || len(f.stored()) != 0 {
		t.Error("deleting the subscription must remove its address and events")
	}
}

func TestRenameSource_KeepsOtherCalendarNames(t *testing.T) {
	store := newTestStore(t)
	api := NewAPI(store, &memSecrets{values: map[string]string{}}, nil, nil)
	srcID, calID := seedGoogleSource(t, store, "primary")
	before, _ := store.GetCalendar(calID)
	if err := api.RenameSource(srcID, "Renamed"); err != nil {
		t.Fatal(err)
	}
	if after, _ := store.GetCalendar(calID); after.DisplayName != before.DisplayName {
		t.Errorf("renaming a Google source changed its calendar to %q", after.DisplayName)
	}
}

func TestICSEvents_NotCountedAsBusyAndNoRSVP(t *testing.T) {
	const me = "me@example.com"
	f := newICSFixture(t, icsDoc(icsEventLines("a", "20260201T100000Z", "A",
		"DTEND:20260201T110000Z", "ORGANIZER:mailto:boss@example.com", "ATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:"+me)...))
	f.sync()
	from := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC).Unix()
	busy := func() int {
		t.Helper()
		blocks, err := f.api.queryLocalFreeBusy(context.Background(), []string{me}, from, from+86400)
		if err != nil {
			t.Fatal(err)
		}
		return len(blocks)
	}
	if n := busy(); n != 0 {
		t.Errorf("subscription produced %d busy blocks, want 0", n)
	}

	// Counter-check: the same event in a local calendar does count.
	localSrc, err := f.api.AddLocalSource("Local")
	if err != nil {
		t.Fatal(err)
	}
	localCal, err := f.api.AddLocalCalendar(localSrc, "Mine", "")
	if err != nil {
		t.Fatal(err)
	}
	own := f.stored()["a"]
	own.ID, own.CalendarID = "own", localCal
	if err := f.store.WithTx(func(tx *sql.Tx) error { return f.store.UpsertEventTx(tx, own) }); err != nil {
		t.Fatal(err)
	}
	if n := busy(); n != 1 {
		t.Errorf("own event produced %d busy blocks, want 1", n)
	}

	if err := f.api.UpdateMyAttendeeStatus(f.stored()["a"].ID, []string{me}, PartStatAccepted); !errors.Is(err, ErrNotWritable) {
		t.Errorf("RSVP: got %v, want ErrNotWritable", err)
	}
	if got := f.stored()["a"].Attendees[0].PartStat; got != PartStatNeedsAction {
		t.Errorf("RSVP changed the stored event to %q", got)
	}
}

func TestICSSourceURL(t *testing.T) {
	f := newICSFixture(t, twoEvents())
	want := f.secrets.values[f.sourceID]
	if got, err := f.api.ICSSourceURL(f.sourceID); err != nil || got != want || !strings.Contains(got, icsTestToken) {
		t.Errorf("got %q, %v; want the full address", got, err)
	}

	f.secrets.values[f.sourceID] = "https://user:geheim@example.com/a.ics"
	if got, err := f.api.ICSSourceURL(f.sourceID); err != nil || got != "https://user:xxxxx@example.com/a.ics" {
		t.Errorf("got %q, %v; want the password masked", got, err)
	}

	// Without a stored address the dialog falls back to the host.
	_ = f.secrets.Delete(f.sourceID)
	if got, err := f.api.ICSSourceURL(f.sourceID); err != nil || got != "" {
		t.Errorf("got %q, %v; want empty", got, err)
	}

	srcID, _ := seedGoogleSource(t, f.store, "primary")
	if _, err := f.api.ICSSourceURL(srcID); err == nil {
		t.Error("want an error for a source that is not a subscription")
	}
	if _, err := f.api.ICSSourceURL("missing"); err == nil {
		t.Error("want an error for an unknown source")
	}
}

package backend

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"html"
	"net/http"
	"path"
	"strings"
	"sync"
	"testing"
	"time"
)

// importTestICS is laid out like the waste calendar that prompted the import:
// METHOD, LF line ends, all-day events, reminders on some of them. Plus a
// series with a changed occurrence and a UID that makes no file name.
const importTestICS = `BEGIN:VCALENDAR
VERSION:2.0
PRODID:-//Test//EN
METHOD:PUBLISH
BEGIN:VEVENT
UID:waste1
DTSTAMP:20270101T000000Z
DTSTART;VALUE=DATE:20270105
DTEND;VALUE=DATE:20270106
SUMMARY:Restmüll
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER:-PT5H
DESCRIPTION:Morgen Restmüll
END:VALARM
END:VEVENT
BEGIN:VEVENT
UID:waste2
DTSTAMP:20270101T000000Z
DTSTART;VALUE=DATE:20271223
DTEND;VALUE=DATE:20271224
SUMMARY:Kühlgeräte
END:VEVENT
BEGIN:VEVENT
UID:{series}/../#1
DTSTAMP:20270101T000000Z
DTSTART:20270201T100000Z
DTEND:20270201T110000Z
RRULE:FREQ=DAILY;COUNT=3
SUMMARY:Series
ORGANIZER:mailto:boss@example.com
ATTENDEE;PARTSTAT=NEEDS-ACTION:mailto:someone@example.com
END:VEVENT
BEGIN:VEVENT
UID:{series}/../#1
DTSTAMP:20270101T000000Z
RECURRENCE-ID:20270202T100000Z
DTSTART:20270202T120000Z
DTEND:20270202T130000Z
SUMMARY:Series moved
ATTENDEE:mailto:someone@example.com
END:VEVENT
END:VCALENDAR
`

func noProgress(int, int) {}

// newLocalImportAPI returns an API with one local calendar.
func newLocalImportAPI(t *testing.T) (*API, string) {
	t.Helper()
	api := NewAPI(newTestStore(t), nil, nil, nil)
	sourceID, err := api.AddLocalSource("Local")
	if err != nil {
		t.Fatal(err)
	}
	calID, err := api.AddLocalCalendar(sourceID, "Waste", "")
	if err != nil {
		t.Fatal(err)
	}
	return api, calID
}

func TestPreviewICSImport(t *testing.T) {
	api, _ := newLocalImportAPI(t)
	got, err := api.PreviewICSImport(importTestICS)
	if err != nil {
		t.Fatal(err)
	}
	loc := configuredTZ()
	want := ICSImportPreview{
		Events: 3, Reminders: 1,
		FirstUnix: time.Date(2027, 1, 5, 0, 0, 0, 0, loc).Unix(),
		LastUnix:  time.Date(2027, 12, 23, 0, 0, 0, 0, loc).Unix(),
	}
	if *got != want {
		t.Errorf("got %+v, want %+v", *got, want)
	}
	for name, content := range map[string]string{
		"text":      "hello",
		"web page":  "<html></html>",
		"truncated": importTestICS[:400],
		"empty":     "",
	} {
		if _, err := api.PreviewICSImport(content); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestImportICS_Local(t *testing.T) {
	api, calID := newLocalImportAPI(t)
	var steps []int
	res, err := api.ImportICS(calID, "waste.ics", importTestICS, func(done, _ int) { steps = append(steps, done) })
	if err != nil {
		t.Fatal(err)
	}
	if res.ID == "" || *res != (ICSImportResult{ID: res.ID, Total: 3, Imported: 3}) || len(steps) != 3 {
		t.Fatalf("first import: %+v, progress %v", *res, steps)
	}
	stored, err := api.store.listEventSyncStates(calID)
	if err != nil {
		t.Fatal(err)
	}
	series, err := api.store.GetEvent(stored["{series}/../#1"].id)
	if err != nil {
		t.Fatal(err)
	}
	overrides, err := api.store.ListOverrides(series.ID)
	if err != nil || len(overrides) != 1 {
		t.Fatalf("changed occurrence: %d, %v", len(overrides), err)
	}
	if len(series.Attendees) != 0 || series.Organizer != nil {
		t.Errorf("participants were imported: %+v %+v", series.Attendees, series.Organizer)
	}

	// The user edits an event; importing the file again must not undo that.
	err = api.UpdateEvent(EventUpdateInput{EventID: stored["waste2"].id, EventInput: EventInput{
		CalendarID: calID, Summary: "Edited", IsAllDay: true, DTStartUnix: 1829520000, DTEndUnix: 1829606400,
	}}, EditScopeAll)
	if err != nil {
		t.Fatal(err)
	}
	res, err = api.ImportICS(calID, "waste.ics", importTestICS, noProgress)
	if err != nil || *res != (ICSImportResult{Total: 3, Existing: 3}) {
		t.Fatalf("second import: %+v, %v", res, err)
	}
	if ev, _ := api.store.GetEvent(stored["waste2"].id); ev == nil || ev.Summary != "Edited" {
		t.Errorf("edited event was overwritten: %+v", ev)
	}
}

// importServer is a CalDAV stand-in that keeps what is PUT.
type importServer struct {
	mu     sync.Mutex
	bodies map[string]string
	status int // != 0: refuse everything
	puts   int
}

func (s *importServer) handle(req recordedRequest, w http.ResponseWriter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch req.method {
	case "REPORT":
		s.report(w)
		return
	case http.MethodDelete:
		if s.status != 0 {
			w.WriteHeader(s.status)
			return
		}
		delete(s.bodies, req.path)
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodPut:
	default:
		w.WriteHeader(http.StatusOK)
		return
	}
	s.puts++
	if s.status != 0 {
		w.WriteHeader(s.status)
		return
	}
	if _, ok := s.bodies[req.path]; ok && req.ifNoneMatch == "*" {
		w.WriteHeader(http.StatusPreconditionFailed)
		return
	}
	s.bodies[req.path] = req.body
	w.Header().Set("ETag", `"1"`)
	w.WriteHeader(http.StatusCreated)
}

// report lists all resources, the way a sync asks for them. The ETag follows
// the content.
func (s *importServer) report(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusMultiStatus)
	_, _ = fmt.Fprint(w, `<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">`)
	for p, body := range s.bodies {
		_, _ = fmt.Fprintf(w, `<D:response><D:href>%s</D:href><D:propstat><D:prop><D:getetag>"%x"</D:getetag><C:calendar-data>%s</C:calendar-data></D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>`,
			p, sha256.Sum256([]byte(body)), html.EscapeString(body))
	}
	_, _ = fmt.Fprint(w, `</D:multistatus>`)
}

func newCalDAVImportAPI(t *testing.T, fake *importServer, srcType string) (*API, string, func()) {
	t.Helper()
	srv := newFakeCalDAVServer(t, fake.handle)
	t.Cleanup(srv.Close)
	store := newTestStore(t)
	err := store.WithTx(func(tx *sql.Tx) error {
		if err := store.CreateSourceTx(tx, Source{ID: "src", Type: srcType, Name: "Dav", URL: srv.URL, Username: "u", Enabled: true, Writable: true}); err != nil {
			return err
		}
		return store.CreateCalendarTx(tx, Calendar{ID: "cal", SourceID: "src", URL: "/cal/", DisplayName: "Dav", Visible: true, Writable: true})
	})
	if err != nil {
		t.Fatal(err)
	}
	return NewAPI(store, fakeSecrets{password: "p"}, nil, nil), "cal", srv.Close
}

func TestImportICS_CalDAV(t *testing.T) {
	// waste1 is already on the server, but this Aerion has not synced it yet.
	fake := &importServer{bodies: map[string]string{"/cal/waste1.ics": "x"}}
	api, calID, _ := newCalDAVImportAPI(t, fake, SourceTypeCalDAV)
	res, err := api.ImportICS(calID, "waste.ics", importTestICS, noProgress)
	if err != nil {
		t.Fatal(err)
	}
	if *res != (ICSImportResult{ID: res.ID, Total: 3, Imported: 2, Existing: 1}) {
		t.Fatalf("got %+v", *res)
	}
	if fake.bodies["/cal/waste1.ics"] != "x" {
		t.Error("the event on the server was overwritten")
	}
	for p, body := range fake.bodies {
		if path.Dir(p) != "/cal" {
			t.Errorf("resource outside the calendar: %s", p)
		}
		// RFC 4791 forbids METHOD in stored objects.
		for _, bad := range []string{"METHOD", "ATTENDEE", "ORGANIZER"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s contains %s", p, bad)
			}
		}
	}
	stored, err := api.store.listEventSyncStates(calID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 2 || stored["waste2"].etag != `"1"` {
		t.Errorf("stored: %+v", stored)
	}
	for uid, st := range stored {
		ev, err := api.store.GetEvent(st.id)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := fake.bodies[ev.Href]; !ok {
			t.Errorf("%s: href %q is not where the event went", uid, ev.Href)
		}
	}
}

func TestImportICS_StopsWhenServerRefuses(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:x\n")
	for _, uid := range strings.Split("abcdefghijkl", "") {
		sb.WriteString("BEGIN:VEVENT\nUID:" + uid + "\nDTSTART:20270201T100000Z\nEND:VEVENT\n")
	}
	sb.WriteString("END:VCALENDAR\n")

	fake := &importServer{bodies: map[string]string{}, status: http.StatusForbidden}
	api, calID, closeServer := newCalDAVImportAPI(t, fake, SourceTypeCalDAV)
	res, err := api.ImportICS(calID, "x.ics", sb.String(), noProgress)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 12 || res.Imported != 0 || !strings.Contains(res.Error, "403") || fake.puts != icsImportMaxFailures {
		t.Errorf("refused: %+v after %d requests", *res, fake.puts)
	}

	closeServer()
	steps := 0
	res, err = api.ImportICS(calID, "x.ics", sb.String(), func(int, int) { steps++ })
	if err != nil || res.Imported != 0 || res.Error == "" || steps != 1 {
		t.Errorf("offline: %+v, %v after %d events", res, err, steps)
	}
	if stored, _ := api.store.listEventSyncStates(calID); len(stored) != 0 {
		t.Errorf("events stored without the server: %d", len(stored))
	}
}

func TestImportICS_RefusesOtherCalendars(t *testing.T) {
	for _, typ := range []string{SourceTypeGoogle, SourceTypeMicrosoft, SourceTypeICS} {
		fake := &importServer{bodies: map[string]string{}}
		api, calID, _ := newCalDAVImportAPI(t, fake, typ)
		if _, err := api.ImportICS(calID, "waste.ics", importTestICS, noProgress); err == nil || fake.puts != 0 {
			t.Errorf("%s: err %v, %d requests", typ, err, fake.puts)
		}
	}
}

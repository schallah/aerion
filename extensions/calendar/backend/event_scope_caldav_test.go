package backend

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestCalDAVScopeWritesClickedOccurrence checks what reaches the server when
// one occurrence, or one and the following, is deleted from a CalDAV series:
// the clicked occurrence, as a DATE for all-day series.
func TestCalDAVScopeWritesClickedOccurrence(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skipf("tz data unavailable: %v", err)
	}
	SetConfiguredTimezone("Europe/Berlin")
	t.Cleanup(func() { SetConfiguredTimezone("") })

	cases := []struct {
		name   string
		allDay bool
		scope  EditScope
		want   string
		left   int
	}{
		{"timed this", false, EditScopeThis, "EXDATE:20260304T090000Z", 4},
		{"timed future", false, EditScopeThisAndFuture, "UNTIL=20260304T085959Z", 2},
		{"all-day this", true, EditScopeThis, "EXDATE;VALUE=DATE:20260304", 4},
		{"all-day future", true, EditScopeThisAndFuture, "UNTIL=20260303", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var body, ifMatch string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPut {
					b, _ := io.ReadAll(r.Body)
					body, ifMatch = string(b), r.Header.Get("If-Match")
				}
				w.Header().Set("ETag", `"new"`)
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()

			start := time.Date(2026, 3, 2, 10, 0, 0, 0, berlin)
			end := start.Add(30 * time.Minute)
			if tc.allDay {
				start = time.Date(2026, 3, 2, 0, 0, 0, 0, berlin)
				end = start.AddDate(0, 0, 1)
			}
			in := EventInput{
				CalendarID: "cal", Summary: "Daily", TZName: "Europe/Berlin", IsAllDay: tc.allDay,
				DTStartUnix: start.Unix(), DTEndUnix: end.Unix(),
				Recurrence: &RecurrenceSpec{Freq: "DAILY", Count: 5},
			}
			if tc.allDay {
				in.TZName = ""
			}
			blob, err := serializeVEVENT("uid-1", in)
			if err != nil {
				t.Fatal(err)
			}
			store := newTestStore(t)
			now := time.Now().Unix()
			if err := store.WithTx(func(tx *sql.Tx) error {
				if err := store.CreateSourceTx(tx, Source{ID: "src", Type: SourceTypeCalDAV, Name: "DAV", URL: srv.URL, Username: "u", Enabled: true, Writable: true, CreatedAt: now}); err != nil {
					return err
				}
				if err := store.CreateCalendarTx(tx, Calendar{ID: "cal", SourceID: "src", URL: srv.URL + "/cal/", DisplayName: "Cal", Visible: true, CreatedAt: now}); err != nil {
					return err
				}
				return store.UpsertEventTx(tx, Event{
					ID: "ev", CalendarID: "cal", UID: "uid-1", Summary: "Daily", TZName: in.TZName, IsAllDay: tc.allDay,
					DTStartUnix: in.DTStartUnix, DTEndUnix: in.DTEndUnix, RRuleText: "FREQ=DAILY;COUNT=5",
					ETag: "old", Href: "/cal/uid-1.ics", ICSBlob: blob,
				})
			}); err != nil {
				t.Fatal(err)
			}
			api := NewAPI(store, fakeSecrets{password: "pw"}, nil, nil)

			clicked := start.AddDate(0, 0, 2).Unix()
			if err := api.DeleteEvent("ev", tc.scope, clicked); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(body, tc.want) {
				t.Errorf("PUT body lacks %q:\n%s", tc.want, body)
			}
			if !strings.Contains(ifMatch, "old") {
				t.Errorf("If-Match = %q, want the stored etag", ifMatch)
			}
			ev, err := store.GetEvent("ev")
			if err != nil {
				t.Fatal(err)
			}
			insts, err := ExpandInRange(*ev, nil, start.AddDate(0, 0, -1), start.AddDate(0, 0, 10))
			if err != nil {
				t.Fatal(err)
			}
			if len(insts) != tc.left {
				t.Errorf("%d occurrences left, want %d", len(insts), tc.left)
			}
			for _, i := range insts {
				if i.InstanceStartUnix == clicked {
					t.Error("clicked occurrence still there")
				}
			}
		})
	}
}

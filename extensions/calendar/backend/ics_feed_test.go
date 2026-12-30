package backend

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// icsDoc wraps body lines in a VCALENDAR with CRLF line endings.
func icsDoc(lines ...string) string {
	all := append([]string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//test//EN"}, lines...)
	all = append(all, "END:VCALENDAR")
	return strings.Join(all, "\r\n") + "\r\n"
}

func icsEventLines(uid, start, summary string, extra ...string) []string {
	lines := []string{"BEGIN:VEVENT", "UID:" + uid, "DTSTAMP:20260101T000000Z", "DTSTART:" + start, "SUMMARY:" + summary}
	lines = append(lines, extra...)
	return append(lines, "END:VEVENT")
}

func mustSplit(t *testing.T, doc string) []icsFeedEvent {
	t.Helper()
	feed, err := splitICSFeed([]byte(doc))
	if err != nil {
		t.Fatalf("splitICSFeed: %v", err)
	}
	return feed
}

func mustParse(t *testing.T, fe icsFeedEvent) *ParsedObject {
	t.Helper()
	parsed, err := ParseCalendarObject(fe.blob)
	if err != nil {
		t.Fatalf("ParseCalendarObject: %v\n%s", err, fe.blob)
	}
	return parsed
}

func TestSplitICSFeed_GroupsByUID(t *testing.T) {
	zone := []string{
		"BEGIN:VTIMEZONE", "TZID:Europe/Berlin",
		"BEGIN:STANDARD", "DTSTART:19701025T030000", "TZOFFSETFROM:+0200", "TZOFFSETTO:+0100", "END:STANDARD",
		"END:VTIMEZONE",
	}
	var lines []string
	// The override precedes its master and another event sits in between.
	lines = append(lines, "BEGIN:VEVENT", "UID:series", "DTSTAMP:20260101T000000Z",
		"RECURRENCE-ID;TZID=Europe/Berlin:20260112T190000", "DTSTART;TZID=Europe/Berlin:20260112T200000",
		"DTEND;TZID=Europe/Berlin:20260112T210000", "SUMMARY:Moved", "END:VEVENT")
	lines = append(lines, icsEventLines("single", "20260201T100000Z", "Single")...)
	lines = append(lines, "BEGIN:VEVENT", "UID:series", "DTSTAMP:20260101T000000Z",
		"DTSTART;TZID=Europe/Berlin:20260105T190000", "DTEND;TZID=Europe/Berlin:20260105T200000",
		"RRULE:FREQ=WEEKLY;COUNT=3", "SUMMARY:Weekly", "END:VEVENT")
	lines = append(lines, zone...) // zones may follow the events

	feed := mustSplit(t, icsDoc(lines...))
	if len(feed) != 2 {
		t.Fatalf("got %d events, want 2", len(feed))
	}
	series := feed[0]
	if !strings.Contains(series.blob, "BEGIN:VTIMEZONE") {
		t.Error("series lost its VTIMEZONE")
	}
	if strings.Contains(feed[1].blob, "BEGIN:VTIMEZONE") {
		t.Error("event without a TZID should not carry the VTIMEZONE")
	}

	parsed := mustParse(t, series)
	if parsed.Master.Summary != "Weekly" || len(parsed.Overrides) != 1 {
		t.Fatalf("master %q with %d overrides, want Weekly with 1", parsed.Master.Summary, len(parsed.Overrides))
	}
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	instances, err := ExpandInRange(parsed.Master, parsed.Overrides, from, from.AddDate(0, 2, 0))
	if err != nil {
		t.Fatalf("ExpandInRange: %v", err)
	}
	if len(instances) != 3 {
		t.Fatalf("got %d instances, want 3", len(instances))
	}
	want := time.Date(2026, 1, 12, 19, 0, 0, 0, time.UTC).Unix() // 20:00 Berlin
	if instances[1].InstanceStartUnix != want || instances[1].Summary != "Moved" {
		t.Errorf("override not applied: start %d summary %q", instances[1].InstanceStartUnix, instances[1].Summary)
	}
}

// Many feeds write local times and name the zone only in X-WR-TIMEZONE. The
// result must not depend on the zone the user looks at the calendar in.
func TestSplitICSFeed_FloatingTimesUseFeedTimezone(t *testing.T) {
	SetConfiguredTimezone("America/New_York")
	t.Cleanup(func() { SetConfiguredTimezone("") })
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skipf("tz data unavailable: %v", err)
	}

	lines := []string{"X-WR-TIMEZONE:Europe/Berlin"}
	lines = append(lines, icsEventLines("floating", "20260109T193000", "Evening",
		"DTEND:20260109T203000", "RRULE:FREQ=WEEKLY;COUNT=3", "EXDATE:20260116T193000")...)
	lines = append(lines, icsEventLines("utc", "20260109T193000Z", "UTC")...)
	lines = append(lines, "BEGIN:VEVENT", "UID:zoned", "DTSTAMP:20260101T000000Z",
		"DTSTART;TZID=Asia/Tokyo:20260109T193000", "SUMMARY:Tokyo", "END:VEVENT")
	lines = append(lines, "BEGIN:VEVENT", "UID:allday", "DTSTAMP:20260101T000000Z",
		"DTSTART;VALUE=DATE:20260109", "DTEND;VALUE=DATE:20260111", "SUMMARY:Holiday", "END:VEVENT")
	feed := mustSplit(t, icsDoc(lines...))
	if len(feed) != 4 {
		t.Fatalf("got %d events, want 4", len(feed))
	}

	floating := mustParse(t, feed[0]).Master
	if want := time.Date(2026, 1, 9, 19, 30, 0, 0, berlin).Unix(); floating.DTStartUnix != want {
		t.Errorf("floating start = %d, want %d (19:30 Berlin)", floating.DTStartUnix, want)
	}
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	instances, err := ExpandInRange(floating, nil, from, from.AddDate(0, 2, 0))
	if err != nil || len(instances) != 2 {
		t.Errorf("got %d instances (err %v), want 2: the EXDATE must use the feed zone too", len(instances), err)
	}
	if want := time.Date(2026, 1, 9, 19, 30, 0, 0, time.UTC).Unix(); mustParse(t, feed[1]).Master.DTStartUnix != want {
		t.Error("a UTC time must stay UTC")
	}
	if want := time.Date(2026, 1, 9, 10, 30, 0, 0, time.UTC).Unix(); mustParse(t, feed[2]).Master.DTStartUnix != want {
		t.Error("an explicit TZID must win over X-WR-TIMEZONE")
	}
	allDay := mustParse(t, feed[3]).Master
	if !allDay.IsAllDay || allDay.DTEndUnix-allDay.DTStartUnix != 2*24*3600 {
		t.Errorf("all-day event: allDay=%v length=%ds, want two days with an exclusive end", allDay.IsAllDay, allDay.DTEndUnix-allDay.DTStartUnix)
	}
}

func TestFeedTimezone(t *testing.T) {
	for in, want := range map[string]string{
		"Europe/Berlin": "Europe/Berlin", " Europe/Berlin ": "Europe/Berlin",
		"W. Europe Standard Time": "Europe/Berlin",
		"":                        "", "Local": "", "Nowhere/Land": "",
	} {
		if got := feedTimezone(in); got != want {
			t.Errorf("feedTimezone(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSplitICSFeed_HashIgnoresOnlyDTSTAMP(t *testing.T) {
	doc := func(stamp, summary string) string {
		return icsDoc("BEGIN:VEVENT", "UID:a", "DTSTAMP:"+stamp, "DTSTART:20260201T100000Z", "SUMMARY:"+summary, "END:VEVENT")
	}
	base := mustSplit(t, doc("20260101T000000Z", "One"))[0].hash
	if got := mustSplit(t, doc("20261231T235959Z", "One"))[0].hash; got != base {
		t.Error("a new DTSTAMP must not change the hash")
	}
	if got := mustSplit(t, doc("20260101T000000Z", "Two"))[0].hash; got == base {
		t.Error("a new SUMMARY must change the hash")
	}
}

func TestSplitICSFeed_MissingAndDuplicateUIDs(t *testing.T) {
	noUID := func(stamp string) string {
		return icsDoc("BEGIN:VEVENT", "DTSTAMP:"+stamp, "DTSTART:20260201T100000Z", "SUMMARY:No id", "END:VEVENT")
	}
	first, second := mustSplit(t, noUID("20260101T000000Z")), mustSplit(t, noUID("20260102T000000Z"))
	if len(first) != 1 || first[0].uid == "" || first[0].uid != second[0].uid {
		t.Errorf("generated UID must exist and be stable: %+v / %+v", first, second)
	}
	mustParse(t, first[0])

	var reused []string
	reused = append(reused, icsEventLines("same", "20260201T100000Z", "First")...)
	reused = append(reused, icsEventLines("same", "20260301T100000Z", "Second")...)
	feed := mustSplit(t, icsDoc(reused...))
	if len(feed) != 2 {
		t.Fatalf("one UID for two different events: got %d, want both kept", len(feed))
	}
	if a, b := mustParse(t, feed[0]).Master, mustParse(t, feed[1]).Master; a.UID == b.UID || b.Summary != "Second" {
		t.Errorf("events not separated: %q/%q", a.UID, b.UID)
	}

	var revised []string
	revised = append(revised, icsEventLines("rev", "20260201T100000Z", "New", "SEQUENCE:3")...)
	revised = append(revised, icsEventLines("rev", "20260201T100000Z", "Old", "SEQUENCE:1")...)
	feed = mustSplit(t, icsDoc(revised...))
	if len(feed) != 1 || mustParse(t, feed[0]).Master.Summary != "New" {
		t.Errorf("the higher SEQUENCE must win, got %d events", len(feed))
	}
}

func TestSplitICSFeed_Tolerance(t *testing.T) {
	long := strings.Repeat("Käse und Brot, ", 400)
	doc := "\xef\xbb\xbf" + "BEGIN:VCALENDAR\nVERSION:2.0\nPRODID:x\nBEGIN:VEVENT\nUID:a\nDTSTART:20260201\nDESCRIPTION:" +
		long[:60] + "\n " + long[60:] + "\nSUMMARY:Bare date\nEND:VEVENT\n\nBEGIN:VTODO\nUID:t\nEND:VTODO\nEND:VCALENDAR\n\n"
	feed := mustSplit(t, doc) // BOM, LF endings, folded inside a rune, VTODO, no DTSTAMP
	if len(feed) != 1 {
		t.Fatalf("got %d events, want 1", len(feed))
	}
	ev := mustParse(t, feed[0]).Master
	if !ev.IsAllDay {
		t.Error("a bare 8-digit DTSTART must be read as all-day")
	}
	if ev.Description != strings.TrimSpace(long) {
		t.Errorf("folded description damaged: %d bytes, want %d", len(ev.Description), len(strings.TrimSpace(long)))
	}
}

func TestSplitICSFeed_WholeFileErrors(t *testing.T) {
	full := icsDoc(icsEventLines("a", "20260201T100000Z", "A")...)
	cases := map[string]struct {
		in   string
		want error
	}{
		"empty body":        {"", errICSNotCalendar},
		"plain text":        {"not found", errICSNotCalendar},
		"web page":          {"\n<!DOCTYPE html><html>BEGIN:VCALENDAR</html>", errICSWebPage},
		"cut in event":      {full[:len(full)/2], errICSIncomplete},
		"cut before end":    {strings.TrimSuffix(full, "END:VCALENDAR\r\n"), errICSIncomplete},
		"cut in last line":  {strings.TrimSuffix(full, "NDAR\r\n"), errICSMalformed},
		"wrong nesting":     {"BEGIN:VCALENDAR\nBEGIN:VEVENT\nEND:VCALENDAR\n", errICSMalformed},
		"second one cut":    {full + "BEGIN:VCALENDAR\n", errICSIncomplete},
		"lone other object": {"BEGIN:VCARD\nEND:VCARD\n", errICSNotCalendar},
	}
	for name, tc := range cases {
		if _, err := splitICSFeed([]byte(tc.in)); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", name, err, tc.want)
		}
	}
	if feed, err := splitICSFeed([]byte(icsDoc())); err != nil || len(feed) != 0 {
		t.Errorf("a complete empty calendar is valid: got %d events, err %v", len(feed), err)
	}
}

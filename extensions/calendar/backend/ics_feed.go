package backend

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strconv"
	"strings"
)

// Parsing half of the ICS subscription source (type "ics").
//
// A CalDAV server hands out one VCALENDAR per event; a feed is one VCALENDAR
// with all of them. ParseCalendarObject keeps a single master, so the feed is
// split into per-UID VCALENDARs first and everything downstream (parser,
// recurrence expansion, alarms) works on them unchanged.
//
// The split works on content lines rather than on a decoded go-ical tree: the
// decoder gives up on the whole file at the first malformed line, and one bad
// event must not take the other five hundred with it.

var (
	errICSNotCalendar = errors.New("the address does not return a calendar file")
	errICSWebPage     = errors.New("the address returns a web page, not a calendar file")
	errICSIncomplete  = errors.New("the calendar file is incomplete")
	errICSMalformed   = errors.New("the calendar file is damaged")
)

// icsFeedEvent is one event of a feed: a standalone VCALENDAR holding the
// master VEVENT, its RECURRENCE-ID exceptions and the VTIMEZONEs they use.
type icsFeedEvent struct {
	uid  string
	blob string
	hash string // content hash without DTSTAMP; stored as the event's etag
}

// icsVEVENT is one raw VEVENT with the few properties the grouping needs.
type icsVEVENT struct {
	lines        []string // BEGIN:VEVENT … END:VEVENT, unfolded
	uid          string
	dtstart      string
	sequence     int
	isOverride   bool
	hasTimestamp bool
	tzids        []string
}

type icsGroup struct {
	uid       string
	master    *icsVEVENT
	overrides []icsVEVENT
	zones     map[string][]string // of the VCALENDAR the group came from
}

// splitICSFeed validates a downloaded feed and splits it into one entry per
// UID. A file that is not a complete calendar yields an error, so the caller
// keeps what it has; a complete calendar without events yields an empty list.
func splitICSFeed(data []byte) ([]icsFeedEvent, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("<")) {
		return nil, errICSWebPage
	}
	groups, err := readICSGroups(unfoldICS(strings.ToValidUTF8(string(data), "\uFFFD")))
	if err != nil {
		return nil, err
	}
	out := make([]icsFeedEvent, 0, len(groups))
	for _, g := range groups {
		out = append(out, g.compose())
	}
	return out, nil
}

// unfoldICS splits text into logical content lines (RFC 5545 §3.1), dropping
// blank ones.
func unfoldICS(text string) []string {
	var lines []string
	var cur strings.Builder
	flush := func() {
		if strings.TrimSpace(cur.String()) != "" {
			lines = append(lines, cur.String())
		}
		cur.Reset()
	}
	for raw := range strings.SplitSeq(text, "\n") {
		raw = strings.TrimRight(raw, "\r")
		if raw != "" && (raw[0] == ' ' || raw[0] == '\t') {
			cur.WriteString(raw[1:])
			continue
		}
		flush()
		cur.WriteString(raw)
	}
	flush()
	return lines
}

// readICSGroups walks the component structure. BEGIN/END must nest and close:
// that is what tells a truncated download from a complete one.
func readICSGroups(lines []string) ([]*icsGroup, error) {
	collector := icsCollector{byUID: make(map[string]*icsGroup)}
	var stack []string
	var component []string // lines of the current direct child of VCALENDAR
	var events, zones [][]string
	var calendarTZ string
	seenCalendar := false

	for _, line := range lines {
		name, _, value, ok := splitICSLine(line)
		value = strings.ToUpper(strings.TrimSpace(value))
		isBegin := ok && name == "BEGIN"
		isEnd := ok && name == "END"

		if len(stack) == 0 {
			if isBegin && value == "VCALENDAR" {
				stack = append(stack, value)
				seenCalendar = true
				events, zones, calendarTZ = nil, nil, ""
				continue
			}
			if !seenCalendar {
				return nil, errICSNotCalendar
			}
			continue // trailing text after a complete calendar
		}

		if isBegin {
			if len(stack) == 1 {
				component = nil
			}
			stack = append(stack, value)
			component = append(component, line)
			continue
		}

		if isEnd {
			if stack[len(stack)-1] != value {
				return nil, errICSMalformed
			}
			stack = stack[:len(stack)-1]
			component = append(component, line)
			switch {
			case len(stack) == 0:
				collector.addCalendar(events, zones, calendarTZ)
			case len(stack) == 1 && value == "VEVENT":
				events = append(events, component)
			case len(stack) == 1 && value == "VTIMEZONE":
				zones = append(zones, component)
			}
			continue
		}

		if len(stack) == 1 {
			if name == "X-WR-TIMEZONE" {
				_, _, calendarTZ, _ = splitICSLine(line)
			}
			continue
		}
		component = append(component, line)
	}

	if !seenCalendar {
		return nil, errICSNotCalendar
	}
	if len(stack) > 0 {
		return nil, errICSIncomplete
	}
	return collector.groups, nil
}

// icsCollector groups VEVENTs by UID in feed order.
type icsCollector struct {
	groups []*icsGroup
	byUID  map[string]*icsGroup
}

func (c *icsCollector) addCalendar(events, zones [][]string, calendarTZ string) {
	zoneByID := make(map[string][]string, len(zones))
	for _, z := range zones {
		for _, line := range z {
			if name, _, value, ok := splitICSLine(line); ok && name == "TZID" {
				zoneByID[strings.TrimSpace(value)] = z
				break
			}
		}
	}
	tz := feedTimezone(calendarTZ)
	for _, lines := range events {
		c.add(readICSVEVENT(lines, tz), zoneByID)
	}
}

func (c *icsCollector) add(ev icsVEVENT, zones map[string][]string) {
	g := c.byUID[ev.uid]
	if g == nil {
		g = &icsGroup{uid: ev.uid, zones: zones}
		c.byUID[ev.uid] = g
		c.groups = append(c.groups, g)
	}
	if ev.isOverride {
		g.overrides = append(g.overrides, ev)
		return
	}
	if g.master == nil {
		g.master = &ev
		return
	}
	if g.master.dtstart == ev.dtstart {
		// Two revisions of the same event: the higher SEQUENCE wins.
		if ev.sequence >= g.master.sequence {
			g.master = &ev
		}
		return
	}
	// Some generators reuse one UID for unrelated events. Keep each of them
	// under a UID of its own instead of silently dropping all but one.
	ev.setUID(ev.uid + "#" + ev.dtstart)
	c.add(ev, zones)
}

// readICSVEVENT extracts the grouping properties and normalizes the date
// lines: floating times get the feed's zone, bare dates get VALUE=DATE.
func readICSVEVENT(lines []string, feedTZ string) icsVEVENT {
	ev := icsVEVENT{lines: make([]string, 0, len(lines)+1)}
	tz := ""
	if isFloatingEvent(lines) {
		tz = feedTZ
	}
	depth := 0
	for _, line := range lines {
		name, params, value, ok := splitICSLine(line)
		if !ok {
			ev.lines = append(ev.lines, line)
			continue
		}
		if name == "END" {
			depth--
		}
		if depth == 1 {
			switch name {
			case "UID":
				ev.uid = strings.TrimSpace(value)
			case "DTSTAMP":
				ev.hasTimestamp = true
			case "SEQUENCE":
				ev.sequence, _ = strconv.Atoi(strings.TrimSpace(value))
			case "DTSTART":
				ev.dtstart = strings.TrimSpace(value)
				line = normalizeICSDateLine(name, params, value, tz)
			case "RECURRENCE-ID":
				ev.isOverride = true
				line = normalizeICSDateLine(name, params, value, tz)
			case "DTEND", "EXDATE", "RDATE":
				line = normalizeICSDateLine(name, params, value, tz)
			}
		}
		if name == "BEGIN" {
			depth++
		}
		if tzid := icsParam(params, "TZID"); tzid != "" {
			ev.tzids = append(ev.tzids, tzid)
		}
		ev.lines = append(ev.lines, line)
	}
	if ev.uid == "" {
		// Without a UID there is no identity across downloads; derive one from
		// the content so an unchanged event keeps its row.
		h := sha256.New()
		hashICSLines(h, ev.lines)
		ev.setUID("aerion-ics-" + hex.EncodeToString(h.Sum(nil))[:32])
	}
	return ev
}

// setUID replaces the VEVENT's UID line, adding one when missing.
func (ev *icsVEVENT) setUID(uid string) {
	lines := make([]string, 0, len(ev.lines)+1)
	lines = append(lines, ev.lines[0], "UID:"+uid)
	for _, line := range ev.lines[1:] {
		if name, _, _, ok := splitICSLine(line); ok && name == "UID" {
			continue
		}
		lines = append(lines, line)
	}
	ev.uid = uid
	ev.lines = lines
}

// isFloatingEvent reports whether the VEVENT's own DTSTART is a local time
// without a zone. Only then does the feed's X-WR-TIMEZONE apply to it.
func isFloatingEvent(lines []string) bool {
	depth := 0
	for _, line := range lines {
		name, params, value, ok := splitICSLine(line)
		if !ok {
			continue
		}
		switch name {
		case "BEGIN":
			depth++
		case "END":
			depth--
		case "DTSTART":
			if depth == 1 {
				return isFloatingICSTime(params, value)
			}
		}
	}
	return false
}

func isFloatingICSTime(params, value string) bool {
	value = strings.TrimSpace(value)
	return icsParam(params, "TZID") == "" &&
		strings.Contains(value, "T") &&
		!strings.HasSuffix(strings.ToUpper(value), "Z")
}

func normalizeICSDateLine(name, params, value, tz string) string {
	value = strings.TrimSpace(value)
	if len(value) == len("20060102") && icsParam(params, "VALUE") == "" {
		return name + ";VALUE=DATE" + params + ":" + value
	}
	if tz != "" && isFloatingICSTime(params, value) {
		return name + ";TZID=" + tz + params + ":" + value
	}
	return name + params + ":" + value
}

// feedTimezone resolves the de-facto standard X-WR-TIMEZONE property to a zone
// Go can load, or "" to leave floating times floating. "Local" is a name
// time.LoadLocation accepts but no zone.
func feedTimezone(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "Local" {
		return ""
	}
	name, ok := resolveTZID(raw)
	if !ok {
		return ""
	}
	return name
}

// compose renders the group as a standalone VCALENDAR and hashes it.
func (g *icsGroup) compose() icsFeedEvent {
	var vevents []icsVEVENT
	if g.master != nil {
		vevents = append(vevents, *g.master)
	}
	vevents = append(vevents, g.overrides...)

	head := []string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//Aerion//ICS subscription//EN"}
	added := make(map[string]bool)
	for _, ev := range vevents {
		for _, tzid := range ev.tzids {
			if added[tzid] {
				continue
			}
			added[tzid] = true
			head = append(head, g.zones[tzid]...)
		}
	}

	h := sha256.New()
	hashICSLines(h, head)
	var blob strings.Builder
	writeICSLines(&blob, head)
	for _, ev := range vevents {
		hashICSLines(h, ev.lines)
		writeICSLines(&blob, ev.lines[:1])
		if !ev.hasTimestamp {
			// Mandatory, and go-ical refuses to re-encode an override without
			// it. Constant, so the blob stays stable.
			writeICSLines(&blob, []string{"DTSTAMP:19700101T000000Z"})
		}
		writeICSLines(&blob, ev.lines[1:])
	}
	writeICSLines(&blob, []string{"END:VCALENDAR"})

	return icsFeedEvent{uid: g.uid, blob: blob.String(), hash: hex.EncodeToString(h.Sum(nil))}
}

func writeICSLines(sb *strings.Builder, lines []string) {
	for _, line := range lines {
		sb.WriteString(line)
		sb.WriteString("\r\n")
	}
}

// hashICSLines feeds lines into h, skipping DTSTAMP: many servers stamp the
// moment of the download there, which would make every event look changed.
func hashICSLines(h io.Writer, lines []string) {
	for _, line := range lines {
		if name, _, _, ok := splitICSLine(line); ok && name == "DTSTAMP" {
			continue
		}
		_, _ = h.Write([]byte(line))
		_, _ = h.Write([]byte{'\n'})
	}
}

// splitICSLine splits a content line into upper-cased name, raw parameters
// (including the leading ';', or empty) and raw value. ok is false when the
// line has no name or no value separator.
func splitICSLine(line string) (name, params, value string, ok bool) {
	quoted := false
	nameEnd := -1
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '"':
			quoted = !quoted
		case ';':
			if !quoted && nameEnd < 0 {
				nameEnd = i
			}
		case ':':
			if quoted {
				continue
			}
			if nameEnd < 0 {
				nameEnd = i
			}
			return strings.ToUpper(line[:nameEnd]), line[nameEnd:i], line[i+1:], nameEnd > 0
		}
	}
	return "", "", "", false
}

// icsParam returns one parameter of the raw parameter string, unquoted.
func icsParam(params, name string) string {
	quoted := false
	parts := strings.FieldsFunc(params, func(r rune) bool {
		if r == '"' {
			quoted = !quoted
		}
		return r == ';' && !quoted
	})
	for _, part := range parts {
		key, val, found := strings.Cut(part, "=")
		if found && strings.EqualFold(key, name) {
			return strings.Trim(val, `"`)
		}
	}
	return ""
}

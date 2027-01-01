package backend

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
)

const (
	calendarExtensionID = "calendar"

	defaultDays = 7   // covered by list_events when the agent gives no end
	maxDays     = 366 // longest period of one call
)

var (
	errCalendarOff     = errors.New("the Calendar extension of Aerion is switched off")
	errNoCalendars     = errors.New("the user has not chosen any calendar for agents yet; that is done under Settings > Extensions > AI Agents (MCP) > Edit")
	errUnknownCalendar = errors.New("unknown calendar_id; see list_calendars")
	errUnknownEvent    = errors.New("unknown event_id; the event may have been moved or deleted, list again")
)

type eventListArgs struct {
	From       string `json:"from"`
	To         string `json:"to"`
	CalendarID string `json:"calendar_id"`
	Query      string `json:"query"`
	Limit      int    `json:"limit"`
	Offset     int    `json:"offset"`
}

type eventArgs struct {
	EventID string `json:"event_id"`
}

type calendarInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Source string `json:"source,omitempty"`
}

type eventInfo struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Start       string   `json:"start"`
	End         string   `json:"end"`
	AllDay      bool     `json:"all_day,omitempty"`
	Location    string   `json:"location,omitempty"`
	Calendar    string   `json:"calendar"`
	Recurring   bool     `json:"recurring,omitempty"`
	Free        bool     `json:"free,omitempty"` // does not block the time
	Organizer   string   `json:"organizer,omitempty"`
	Attendees   []string `json:"attendees,omitempty"`
	Description string   `json:"description,omitempty"`
	Note        string   `json:"note,omitempty"`
}

type eventList struct {
	Events     []eventInfo `json:"events"`
	NextOffset int         `json:"next_offset,omitempty"`
}

// publishedCalendar returns what the Calendar extension publishes, or nil
// while it is switched off.
func publishedCalendar(core coreapi.Core) coreapi.Calendar {
	handle, _ := core.Extension(calendarExtensionID)
	calendar, _ := handle.(coreapi.Calendar)
	return calendar
}

// diary is the part of the calendar an agent may read. As with mail, events of
// other calendars are reported as unknown.
type diary struct {
	coreapi.Calendar
	calendars []coreapi.CalendarInfo
}

func openDiary(core coreapi.Core, allowed []string) (*diary, error) {
	calendar := publishedCalendar(core)
	if calendar == nil {
		return nil, errCalendarOff
	}
	all, err := calendar.ListCalendars()
	if err != nil {
		return nil, err
	}
	out := &diary{Calendar: calendar}
	for _, cal := range all {
		if slices.Contains(allowed, cal.ID) {
			out.calendars = append(out.calendars, cal)
		}
	}
	if len(out.calendars) == 0 {
		return nil, errNoCalendars
	}
	return out, nil
}

// name returns the name of an allowed calendar.
func (d *diary) name(calendarID string) (string, bool) {
	for _, cal := range d.calendars {
		if cal.ID == calendarID {
			return cal.Name, true
		}
	}
	return "", false
}

func (d *diary) listCalendars() (any, error) {
	out := []calendarInfo{}
	for _, cal := range d.calendars {
		out = append(out, calendarInfo{ID: cal.ID, Name: cal.Name, Source: cal.SourceName})
	}
	return map[string]any{"calendars": out}, nil
}

func (d *diary) listEvents(args eventListArgs) (any, error) {
	from, to, err := period(args.From, args.To, time.Now().In(d.Location()))
	if err != nil {
		return nil, err
	}
	if args.Offset < 0 {
		return nil, errors.New("offset must not be negative")
	}
	var ids []string
	for _, cal := range d.calendars {
		if args.CalendarID == "" || args.CalendarID == cal.ID {
			ids = append(ids, cal.ID)
		}
	}
	if len(ids) == 0 {
		return nil, errUnknownCalendar
	}
	events, err := d.ListEvents(ids, from, to)
	if err != nil {
		return nil, fmt.Errorf("failed to list events: %w", err)
	}
	query := strings.ToLower(strings.TrimSpace(args.Query))
	events = slices.DeleteFunc(events, func(ev coreapi.CalendarEvent) bool {
		_, allowed := d.name(ev.CalendarID)
		return !allowed || !strings.Contains(strings.ToLower(ev.Title+"\n"+ev.Location), query)
	})

	out := eventList{Events: []eventInfo{}}
	start := min(args.Offset, len(events))
	end := min(start+clampLimit(args.Limit), len(events))
	for _, ev := range events[start:end] {
		out.Events = append(out.Events, d.eventInfo(ev))
	}
	if end < len(events) {
		out.NextOffset = end
	}
	return out, nil
}

func (d *diary) getEvent(args eventArgs) (any, error) {
	ev, err := d.GetEvent(args.EventID)
	if err != nil {
		return nil, fmt.Errorf("failed to read the event: %w", err)
	}
	if ev == nil {
		return nil, errUnknownEvent
	}
	if _, allowed := d.name(ev.CalendarID); !allowed {
		return nil, errUnknownEvent
	}
	out := d.eventInfo(*ev)
	if ev.Organizer != nil {
		out.Organizer = formatAddress(*ev.Organizer)
	}
	for _, a := range ev.Attendees {
		person := formatAddress(a.Address)
		if a.Status != "" {
			person += " (" + strings.ToLower(a.Status) + ")"
		}
		out.Attendees = append(out.Attendees, person)
	}
	out.Description, out.Note = shorten(ev.Description, maxBody)
	return out, nil
}

func (d *diary) eventInfo(ev coreapi.CalendarEvent) eventInfo {
	name, _ := d.name(ev.CalendarID)
	out := eventInfo{
		ID: ev.ID, Title: ev.Title, Location: ev.Location, Calendar: name,
		Start: ev.Start.Format(time.RFC3339), End: ev.End.Format(time.RFC3339),
		AllDay: ev.AllDay, Recurring: ev.Recurring, Free: ev.Free,
	}
	if ev.AllDay {
		// The last day itself is easier to understand than the midnight after it
		out.Start, out.End = ev.Start.Format(time.DateOnly), ev.End.AddDate(0, 0, -1).Format(time.DateOnly)
	}
	return out
}

// period reads the from and to of an agent. Dates mean whole days in the
// timezone of now.
func period(from, to string, now time.Time) (start, end time.Time, err error) {
	year, month, day := now.Date()
	start = time.Date(year, month, day, 0, 0, 0, 0, now.Location())
	if from != "" {
		if start, _, err = parseDay(from, now.Location()); err != nil {
			return start, end, fmt.Errorf("from: %w", err)
		}
	}
	end = start.AddDate(0, 0, defaultDays)
	if to != "" {
		var wholeDay bool
		if end, wholeDay, err = parseDay(to, now.Location()); err != nil {
			return start, end, fmt.Errorf("to: %w", err)
		}
		if wholeDay {
			end = end.AddDate(0, 0, 1)
		}
	}
	if !end.After(start) {
		return start, end, errors.New("to must be after from")
	}
	if end.After(start.AddDate(0, 0, maxDays)) {
		return start, end, fmt.Errorf("at most %d days at once", maxDays)
	}
	return start, end, nil
}

func parseDay(value string, loc *time.Location) (t time.Time, wholeDay bool, err error) {
	if t, err = time.ParseInLocation(time.DateOnly, value, loc); err == nil {
		return t, true, nil
	}
	if t, err = time.Parse(time.RFC3339, value); err == nil {
		return t, false, nil
	}
	return t, false, fmt.Errorf("%q is neither a date (2027-01-31) nor a time with offset (2027-01-31T14:00:00+01:00)", value)
}

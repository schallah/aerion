package backend

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"

	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
)

// published is what other extensions get from core.Extension("calendar"). It is
// a type of its own because every exported method of CalendarBridge would be
// bound to the frontend.
type published struct{ b *CalendarBridge }

var _ coreapi.Calendar = published{}

var errDisabled = errors.New("calendar: extension disabled")

func (p published) store() (*Store, error) {
	if !p.b.gateEnabled() {
		return nil, errDisabled
	}
	if err := p.b.ensureInit(); err != nil {
		return nil, err
	}
	return p.b.api.store, nil
}

func (p published) Location() *time.Location { return configuredTZ() }

func (p published) ListCalendars() ([]coreapi.CalendarInfo, error) {
	store, err := p.store()
	if err != nil {
		return nil, err
	}
	sources, err := store.ListSources()
	if err != nil {
		return nil, err
	}
	var out []coreapi.CalendarInfo
	for _, src := range sources {
		calendars, err := store.ListCalendars(src.ID)
		if err != nil {
			return nil, err
		}
		for _, cal := range calendars {
			out = append(out, coreapi.CalendarInfo{
				ID: cal.ID, Name: cal.DisplayName, SourceName: src.Name, AccountID: src.AccountID,
			})
		}
	}
	return out, nil
}

func (p published) ListEvents(calendarIDs []string, from, to time.Time) ([]coreapi.CalendarEvent, error) {
	store, err := p.store()
	if err != nil {
		return nil, err
	}
	events, err := store.ListEventsForExpansion(calendarIDs)
	if err != nil {
		return nil, err
	}
	var out []coreapi.CalendarEvent
	for _, ev := range events {
		occurrences, err := occurrencesBetween(store, ev, from, to)
		if err != nil {
			// As in the views: one unreadable event must not hide the others.
			p.b.deps.Core.Log().Warn(fmt.Sprintf("calendar: skipping event %s: %v", ev.ID, err))
			continue
		}
		for _, inst := range occurrences {
			item := toCoreEvent(inst)
			if takesPlace(item, from, to) {
				item.Description, item.Organizer, item.Attendees = "", nil, nil
				out = append(out, item)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b coreapi.CalendarEvent) int {
		if byStart := a.Start.Compare(b.Start); byStart != 0 {
			return byStart
		}
		return strings.Compare(a.Title, b.Title)
	})
	return out, nil
}

func (p published) GetEvent(id string) (*coreapi.CalendarEvent, error) {
	store, err := p.store()
	if err != nil {
		return nil, err
	}
	eventID, start, ok := parseOccurrenceID(id)
	if !ok {
		return nil, nil
	}
	ev, err := store.GetEvent(eventID)
	if err != nil || ev == nil {
		return nil, err
	}
	at := time.Unix(start, 0)
	occurrences, err := occurrencesBetween(store, *ev, at, at)
	if err != nil {
		return nil, err
	}
	for _, inst := range occurrences {
		if inst.InstanceStartUnix == start {
			item := toCoreEvent(inst)
			return &item, nil
		}
	}
	return nil, nil
}

// occurrencesBetween returns at least the occurrences that overlap the window.
// ExpandInRange alone goes by the regular start of an occurrence, so it misses
// those that began before the window or were moved into it.
func occurrencesBetween(store *Store, ev Event, from, to time.Time) ([]EventInstance, error) {
	if ev.RRuleText == "" {
		return ExpandInRange(ev, nil, from, to)
	}
	overrides, err := store.ListOverrides(ev.ID)
	if err != nil {
		return nil, err
	}
	from = from.Add(-time.Duration(max(ev.DTEndUnix-ev.DTStartUnix, 0)) * time.Second)
	out, err := ExpandInRange(ev, overrides, from, to)
	if err != nil {
		return nil, err
	}
	for _, ov := range overrides {
		if ov.RecurrenceIDUnix >= from.Unix() && ov.RecurrenceIDUnix <= to.Unix() {
			continue // already applied
		}
		if inst, err := applyOverride(ev, ov); err == nil {
			out = append(out, inst)
		}
	}
	return out, nil
}

// takesPlace: an event that ends when the window begins is not in it, one
// without a duration is where it starts.
func takesPlace(ev coreapi.CalendarEvent, from, to time.Time) bool {
	if !ev.Start.Before(to) {
		return false
	}
	return ev.End.After(from) || !ev.Start.Before(from)
}

func toCoreEvent(inst EventInstance) coreapi.CalendarEvent {
	loc := configuredTZ()
	out := coreapi.CalendarEvent{
		ID:          occurrenceID(inst.ID, inst.InstanceStartUnix),
		CalendarID:  inst.CalendarID,
		Title:       unescapeICalText(inst.Summary),
		Location:    unescapeICalText(inst.Location),
		Description: plainDescription(unescapeICalText(inst.Description)),
		Start:       time.Unix(inst.InstanceStartUnix, 0).In(loc),
		End:         time.Unix(inst.InstanceEndUnix, 0).In(loc),
		AllDay:      inst.IsAllDay,
		Recurring:   inst.RRuleText != "",
		Free:        inst.Transparency == "free",
	}
	if out.AllDay {
		// Count days, not hours: a day can have 23 or 25 of them.
		days := max(int(out.End.Sub(out.Start).Round(24*time.Hour)/(24*time.Hour)), 1)
		out.End = out.Start.AddDate(0, 0, days)
	}
	if inst.Organizer != nil {
		out.Organizer = &coreapi.Address{Name: inst.Organizer.CommonName, Email: inst.Organizer.Email}
	}
	for _, a := range inst.Attendees {
		out.Attendees = append(out.Attendees, coreapi.CalendarAttendee{
			Address: coreapi.Address{Name: a.CommonName, Email: a.Email}, Status: a.PartStat,
		})
	}
	return out
}

// All occurrences of a series share the event ID, so the start is part of the
// ID other extensions see.
func occurrenceID(eventID string, start int64) string {
	return eventID + ":" + strconv.FormatInt(start, 10)
}

func parseOccurrenceID(id string) (eventID string, start int64, ok bool) {
	i := strings.LastIndex(id, ":")
	if i < 1 {
		return "", 0, false
	}
	start, err := strconv.ParseInt(id[i+1:], 10, 64)
	return id[:i], start, err == nil
}

// plainDescription turns the HTML that Exchange and Google put into
// descriptions into text.
func plainDescription(body string) string {
	if !bodyIsHTML(body) {
		return strings.TrimSpace(body)
	}
	var b strings.Builder
	skip := 0
	for z := html.NewTokenizer(strings.NewReader(body)); ; {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		token := z.Token()
		switch {
		case token.Data == "style" || token.Data == "script" || token.Data == "title":
			switch kind {
			case html.StartTagToken:
				skip++
			case html.EndTagToken:
				skip = max(skip-1, 0)
			}
		case kind == html.TextToken && skip == 0:
			b.WriteString(token.Data)
		case kind != html.TextToken && slices.Contains([]string{"br", "p", "div", "li", "tr"}, token.Data) && !strings.HasSuffix(b.String(), "\n"):
			b.WriteByte('\n')
		}
	}
	return strings.TrimSpace(strings.ReplaceAll(b.String(), "\u00a0", " "))
}

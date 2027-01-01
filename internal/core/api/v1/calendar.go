package v1

import "time"

// Calendar is what the Calendar extension publishes for other extensions:
//
//	handle, _ := core.Extension("calendar")
//	calendar, ok := handle.(Calendar) // false while the extension is disabled
//
// It is read-only.
type Calendar interface {
	// ListCalendars returns every calendar, also those hidden in the views.
	ListCalendars() ([]CalendarInfo, error)

	// ListEvents returns what takes place between from and to in the given
	// calendars, sorted by start. Each occurrence of a series is an event of
	// its own. Description, Organizer and Attendees are left out.
	ListEvents(calendarIDs []string, from, to time.Time) ([]CalendarEvent, error)

	// GetEvent returns one event from ListEvents with all details, or nil if
	// it no longer exists or now takes place at another time.
	GetEvent(id string) (*CalendarEvent, error)

	// Location is the timezone the user reads the calendar in.
	Location() *time.Location
}

// CalendarInfo is one calendar. AccountID is the mail account its source is
// linked to, or "".
type CalendarInfo struct {
	ID         string
	Name       string
	SourceName string
	AccountID  string
}

// CalendarEvent is one occurrence. Times are in Calendar.Location; an all-day
// event ends at midnight after its last day.
type CalendarEvent struct {
	ID          string
	CalendarID  string
	Title       string
	Location    string
	Description string // plain text
	Start       time.Time
	End         time.Time
	AllDay      bool
	Recurring   bool
	Free        bool // does not block the time
	Organizer   *Address
	Attendees   []CalendarAttendee
}

// CalendarAttendee is an invited person. Status is the iCalendar PARTSTAT,
// such as "ACCEPTED" or "NEEDS-ACTION", and can be empty.
type CalendarAttendee struct {
	Address
	Status string
}

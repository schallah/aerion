package backend

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

// One-time import of an .ics file into an existing calendar. Reading the file
// is shared with the subscriptions (ics_feed.go); unlike those, the events
// become ordinary, editable events of the chosen calendar.

// icsImportMaxFailures ends an import after this many rejected events in a
// row: the server then refuses on principle (no permission, quota, rate limit).
const icsImportMaxFailures = 5

var (
	errICSImportTarget = errors.New("calendar: files can only be imported into local and CalDAV calendars")
	errICSImportSize   = errors.New("calendar: the file is too large")
)

// ICSImportPreview describes a file before anything is imported.
type ICSImportPreview struct {
	Events     int   `json:"events"`
	Reminders  int   `json:"reminders"`  // events with at least one reminder
	Unreadable int   `json:"unreadable"` // damaged events; the import leaves them out
	FirstUnix  int64 `json:"firstUnix"`
	LastUnix   int64 `json:"lastUnix"` // latest start; a series counts with its first
}

// ICSImportResult counts what became of the events. Whatever is neither
// imported nor existing failed; Error then holds the last reason. ID identifies
// the import for UndoICSImport; empty when it created nothing.
type ICSImportResult struct {
	ID       string `json:"id,omitempty"`
	Total    int    `json:"total"`
	Imported int    `json:"imported"`
	Existing int    `json:"existing"` // already in the calendar, left as they are
	Error    string `json:"error,omitempty"`
}

// PreviewICSImport reads a file without storing anything.
func (a *API) PreviewICSImport(content string) (*ICSImportPreview, error) {
	feed, err := readICSImport(content)
	if err != nil {
		return nil, err
	}
	out := &ICSImportPreview{}
	now := time.Now()
	for _, fe := range feed {
		upd, err := prepareICSUpdate(fe, "", "", now)
		if err != nil {
			out.Unreadable++
			continue
		}
		start := upd.event.DTStartUnix
		if out.Events == 0 || start < out.FirstUnix {
			out.FirstUnix = start
		}
		if out.Events == 0 || start > out.LastUnix {
			out.LastUnix = start
		}
		out.Events++
		if strings.Contains(fe.blob, "BEGIN:VALARM") {
			out.Reminders++
		}
	}
	return out, nil
}

// ImportICS copies the events of an .ics file into a calendar, one after the
// other, and reports progress after each. Events the calendar already has (same
// UID) are left alone, so a repeated or resumed import creates no duplicates.
//
// An error is returned only when nothing was attempted; what goes wrong later
// is part of the result. Nothing goes to the offline queue: without a
// connection the import stops and can simply be repeated.
func (a *API) ImportICS(calendarID, fileName, content string, progress func(done, total int)) (*ICSImportResult, error) {
	a.importMu.Lock()
	defer a.importMu.Unlock()

	cal, src, err := a.lookupCalendarAndSource(calendarID)
	if err != nil {
		return nil, err
	}
	// Google and Outlook take no ICS; their translation would drop changed
	// occurrences of a series without notice.
	if src.Type != SourceTypeLocal && src.Type != SourceTypeCalDAV {
		return nil, errICSImportTarget
	}
	if !icsImportAllowed(*src, *cal) {
		return nil, ErrNotWritable
	}
	feed, err := readICSImport(content)
	if err != nil {
		return nil, err
	}
	stored, err := a.store.listEventSyncStates(cal.ID)
	if err != nil {
		return nil, err
	}

	importID, err := a.beginICSImport(cal.ID, fileName)
	if err != nil {
		return nil, err
	}
	res := &ICSImportResult{Total: len(feed)}
	failures := 0
	for i, fe := range feed {
		if _, ok := stored[fe.uid]; ok {
			res.Existing++
			progress(i+1, len(feed))
			continue
		}
		err := a.importICSEvent(*src, *cal, importID, fe)
		progress(i+1, len(feed))
		switch {
		case err == nil:
			res.Imported++
			failures = 0
		case errors.Is(err, ErrConflict):
			// On the server, but not synced yet.
			res.Existing++
			failures = 0
		default:
			res.Error = err.Error()
			failures++
		}
		if errors.Is(err, ErrTransport) || failures >= icsImportMaxFailures {
			break
		}
	}
	if res.Imported > 0 {
		res.ID = importID
		return res, nil
	}
	if _, err := a.store.DB().Exec(`DELETE FROM ics_imports WHERE id = ?`, importID); err != nil {
		return nil, fmt.Errorf("delete empty import record: %w", err)
	}
	return res, nil
}

// icsImportAllowed reports whether the calendar accepts changes. Local
// calendars carry no flag of their own.
func icsImportAllowed(src Source, cal Calendar) bool {
	return src.Writable && (src.Type == SourceTypeLocal || cal.Writable)
}

// importICSEvent writes one event to the server first, then to the store.
func (a *API) importICSEvent(src Source, cal Calendar, importID string, fe icsFeedEvent) error {
	upd, err := prepareICSUpdate(fe, uuid.NewString(), cal.ID, time.Now())
	if err != nil {
		return err
	}
	upd.event.ETag = ""
	if src.Type == SourceTypeCalDAV {
		if !icsResourceName.MatchString(fe.uid) {
			// PushEvent names the resource after the UID unless told otherwise.
			upd.event.Href = joinHref(cal.URL, uuid.NewString()+".ics")
		}
		provider := ProviderForSource(src, ProviderDeps{Store: a.store, Secrets: a.secrets, Auth: a.auth})
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		pushed, err := provider.PushEvent(ctx, src, cal, upd.event)
		if err != nil {
			return err
		}
		upd.event.ETag = pushed.ETag
		if upd.event.Href == "" {
			upd.event.Href = joinHref(cal.URL, fe.uid+".ics")
		}
	}
	return a.store.WithTx(func(tx *sql.Tx) error {
		if err := recordICSEventTx(tx, importID, upd); err != nil {
			return err
		}
		// A sync may have fetched the event since it was pushed.
		var id string
		err := tx.QueryRow(`SELECT id FROM events WHERE calendar_id = ? AND uid = ?`, cal.ID, fe.uid).Scan(&id)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("look up event: %w", err)
		}
		return icsProvider{store: a.store}.applyUpdateTx(tx, upd)
	})
}

// icsResourceName matches UIDs that are safe as a file name in a URL.
var icsResourceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@._-]{0,199}$`)

func readICSImport(content string) ([]icsFeedEvent, error) {
	if int64(len(content)) > icsMaxFeedBytes {
		return nil, errICSImportSize
	}
	feed, err := splitICSFeed([]byte(content))
	if err != nil {
		return nil, err
	}
	for i := range feed {
		feed[i].blob = dropICSParticipants(feed[i].blob)
	}
	return feed, nil
}

// dropICSParticipants removes ORGANIZER and ATTENDEE from the events. A CalDAV
// server would otherwise treat the import as a new meeting and mail everyone in
// it. Lines inside an alarm stay, an e-mail reminder needs its recipient.
func dropICSParticipants(blob string) string {
	var out strings.Builder
	var stack []string
	for line := range strings.SplitSeq(strings.TrimSuffix(blob, "\r\n"), "\r\n") {
		name, _, value, _ := splitICSLine(line)
		switch name {
		case "BEGIN":
			stack = append(stack, strings.ToUpper(strings.TrimSpace(value)))
		case "END":
			stack = stack[:max(len(stack)-1, 0)]
		case "ORGANIZER", "ATTENDEE":
			if len(stack) > 0 && stack[len(stack)-1] == "VEVENT" {
				continue
			}
		}
		writeICSLines(&out, []string{line})
	}
	return out.String()
}

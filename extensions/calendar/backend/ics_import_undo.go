package backend

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Undo for the .ics import. Every import keeps a record of the events it
// created, so that it can be taken back after a look at the calendar, also
// after a restart.

// icsImportsKept limits how many imports can be undone; older records go.
const icsImportsKept = 5

// icsImportSchema has no migration number: a local build must not take one that
// the next official migration of this extension will use.
//
// fingerprint is the event as imported; an event that differs was edited.
const icsImportSchema = `
	CREATE TABLE IF NOT EXISTS ics_imports (
		id          TEXT PRIMARY KEY,
		calendar_id TEXT NOT NULL REFERENCES calendars(id) ON DELETE CASCADE,
		file_name   TEXT NOT NULL,
		created_at  INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS ics_import_events (
		import_id   TEXT NOT NULL REFERENCES ics_imports(id) ON DELETE CASCADE,
		uid         TEXT NOT NULL,
		fingerprint TEXT NOT NULL,
		PRIMARY KEY (import_id, uid)
	);
`

var errICSImportUnknown = errors.New("calendar: this import can no longer be undone")

// ICSImportRecord is a past import that can be undone.
type ICSImportRecord struct {
	ID           string `json:"id"`
	FileName     string `json:"fileName"`
	CalendarName string `json:"calendarName"`
	CreatedAt    int64  `json:"createdAt"`
	Events       int    `json:"events"` // imported events that still exist
}

// ICSUndoResult counts what became of the imported events that still existed.
// Whatever is neither removed nor edited failed; Error then holds the last
// reason and the import can be undone again for the rest.
type ICSUndoResult struct {
	Total   int    `json:"total"`
	Removed int    `json:"removed"`
	Edited  int    `json:"edited"` // changed since the import, left in place
	Error   string `json:"error,omitempty"`
}

// ListICSImports returns the imports that can be undone, newest first. Imports
// whose events are all gone are left out.
func (a *API) ListICSImports() ([]ICSImportRecord, error) {
	rows, err := a.store.DB().Query(`
		SELECT i.id, i.file_name, c.display_name, i.created_at, COUNT(*)
		FROM ics_imports i
		JOIN calendars c ON c.id = i.calendar_id
		JOIN ics_import_events ie ON ie.import_id = i.id
		JOIN events e ON e.calendar_id = i.calendar_id AND e.uid = ie.uid
		GROUP BY i.id
		ORDER BY i.created_at DESC, i.rowid DESC`)
	if err != nil {
		return nil, fmt.Errorf("list imports: %w", err)
	}
	defer rows.Close()
	out := []ICSImportRecord{}
	for rows.Next() {
		var r ICSImportRecord
		if err := rows.Scan(&r.ID, &r.FileName, &r.CalendarName, &r.CreatedAt, &r.Events); err != nil {
			return nil, fmt.Errorf("scan import: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UndoICSImport deletes the events an import created. Events that were already
// in the calendar before are not part of the record, and events edited since
// the import stay.
//
// A CalDAV calendar is synced first, so that edits made on another device
// count. Without a connection nothing is deleted.
func (a *API) UndoICSImport(importID string, progress func(done, total int)) (*ICSUndoResult, error) {
	a.importMu.Lock()
	defer a.importMu.Unlock()

	var calendarID string
	err := a.store.DB().QueryRow(`SELECT calendar_id FROM ics_imports WHERE id = ?`, importID).Scan(&calendarID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errICSImportUnknown
	}
	if err != nil {
		return nil, fmt.Errorf("look up import: %w", err)
	}
	cal, src, err := a.lookupCalendarAndSource(calendarID)
	if err != nil {
		return nil, err
	}
	if !icsImportAllowed(*src, *cal) {
		return nil, ErrNotWritable
	}
	provider := ProviderForSource(*src, ProviderDeps{Store: a.store, Secrets: a.secrets, Auth: a.auth})
	if src.Type == SourceTypeCalDAV {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := provider.SyncCalendar(ctx, *src, *cal); err != nil {
			return nil, fmt.Errorf("check for changes: %w", err)
		}
	}
	items, err := a.importedEvents(importID, calendarID)
	if err != nil {
		return nil, err
	}

	res := &ICSUndoResult{Total: len(items)}
	failures := 0
	for i, it := range items {
		edited, err := a.undoICSEvent(provider, *src, *cal, importID, it)
		progress(i+1, len(items))
		switch {
		case err != nil:
			res.Error = err.Error()
			failures++
		case edited:
			res.Edited++
			failures = 0
		default:
			res.Removed++
			failures = 0
		}
		if errors.Is(err, ErrTransport) || failures >= icsImportMaxFailures {
			break
		}
	}
	if res.Removed+res.Edited < res.Total {
		return res, nil
	}
	if _, err := a.store.DB().Exec(`DELETE FROM ics_imports WHERE id = ?`, importID); err != nil {
		return nil, fmt.Errorf("delete import record: %w", err)
	}
	return res, nil
}

type importedEvent struct {
	eventID     string
	uid         string
	fingerprint string
}

func (a *API) importedEvents(importID, calendarID string) ([]importedEvent, error) {
	rows, err := a.store.DB().Query(`
		SELECT e.id, e.uid, ie.fingerprint
		FROM ics_import_events ie
		JOIN events e ON e.calendar_id = ? AND e.uid = ie.uid
		WHERE ie.import_id = ? ORDER BY e.dtstart_unix`, calendarID, importID)
	if err != nil {
		return nil, fmt.Errorf("list imported events: %w", err)
	}
	defer rows.Close()
	var out []importedEvent
	for rows.Next() {
		var it importedEvent
		if err := rows.Scan(&it.eventID, &it.uid, &it.fingerprint); err != nil {
			return nil, fmt.Errorf("scan imported event: %w", err)
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// undoICSEvent deletes one imported event, on the server first, unless it was
// edited. Like the import it bypasses the offline queue.
func (a *API) undoICSEvent(provider Provider, src Source, cal Calendar, importID string, it importedEvent) (edited bool, err error) {
	ev, err := a.store.GetEvent(it.eventID)
	if err != nil {
		return false, fmt.Errorf("get event: %w", err)
	}
	overrides, err := a.store.ListOverrides(it.eventID)
	if err != nil {
		return false, err
	}
	if icsFingerprint(*ev, len(overrides)) != it.fingerprint {
		return true, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := provider.DeleteRemote(ctx, src, cal, *ev); err != nil {
		return false, err
	}
	return false, a.store.WithTx(func(tx *sql.Tx) error {
		if err := a.store.DeleteEventByUIDTx(tx, cal.ID, it.uid); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM ics_import_events WHERE import_id = ? AND uid = ?`, importID, it.uid)
		return err
	})
}

// beginICSImport creates the record of a new import and drops the oldest ones.
func (a *API) beginICSImport(calendarID, fileName string) (string, error) {
	id := uuid.NewString()
	return id, a.store.WithTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO ics_imports (id, calendar_id, file_name, created_at) VALUES (?, ?, ?, ?)`,
			id, calendarID, fileName, time.Now().Unix()); err != nil {
			return fmt.Errorf("record import: %w", err)
		}
		_, err := tx.Exec(`DELETE FROM ics_imports WHERE rowid NOT IN (SELECT rowid FROM ics_imports ORDER BY rowid DESC LIMIT ?)`, icsImportsKept)
		return err
	})
}

// recordICSEventTx notes that the import created this event.
func recordICSEventTx(tx *sql.Tx, importID string, upd icsUpdate) error {
	ev := upd.event
	// An earlier import had the event too, but it was deleted in between.
	if _, err := tx.Exec(`
		DELETE FROM ics_import_events
		WHERE uid = ? AND import_id IN (SELECT id FROM ics_imports WHERE calendar_id = ?)`, ev.UID, ev.CalendarID); err != nil {
		return fmt.Errorf("record imported event: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO ics_import_events (import_id, uid, fingerprint) VALUES (?, ?, ?)`,
		importID, ev.UID, icsFingerprint(ev, len(upd.overrides))); err != nil {
		return fmt.Errorf("record imported event: %w", err)
	}
	return nil
}

// icsFingerprint condenses what a user would notice as an edit. ETag and raw
// ICS are no use here: servers rewrite what they store. For the same reason
// white space is ignored and reminders are not compared.
func icsFingerprint(ev Event, overrides int) string {
	const day = "2006-01-02"
	start, end := fmt.Sprint(ev.DTStartUnix), fmt.Sprint(ev.DTEndUnix)
	if ev.IsAllDay {
		// The stored instants move with the display time zone, the days do not.
		loc := configuredTZ()
		start = time.Unix(ev.DTStartUnix, 0).In(loc).Format(day)
		end = time.Unix(ev.DTEndUnix, 0).In(loc).Format(day)
	}
	cancelled := 0 // occurrences deleted from a series
	for _, line := range unfoldICS(ev.ICSBlob) {
		if name, _, value, ok := splitICSLine(line); ok && name == "EXDATE" {
			cancelled += strings.Count(value, ",") + 1
		}
	}
	h := sha256.New()
	for _, part := range []string{
		ev.Summary, ev.Location, unescapeICalText(ev.Description), start, end,
		fmt.Sprint(ev.RRuleText != "", overrides, cancelled),
	} {
		_, _ = fmt.Fprintf(h, "%q\n", strings.Join(strings.Fields(part), " "))
	}
	return hex.EncodeToString(h.Sum(nil))
}

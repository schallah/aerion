package backend

import (
	"database/sql"
	"fmt"
	"time"
)

// Rolling computation of reminder rows.
//
// The write and sync paths compute event_alarms only for the event at hand and
// only for the next 7 days. An event that is further away and does not change
// again would never get its row, and a recurring event would run out of rows
// after a week. The scheduler therefore calls RefreshAlarms regularly.

const (
	// alarmLookahead is how far ahead occurrences are expanded. It has to cover
	// the longest lead time in use ("2 weeks before") plus the refresh interval.
	alarmLookahead = 35 * 24 * time.Hour

	// alarmLookback keeps running occurrences in the set: a reminder can lie
	// after the start ("7:00 on the day" of an all-day event).
	alarmLookback = 7 * 24 * time.Hour

	// alarmRefreshInterval re-runs the computation without a sync or wake
	// event, e.g. when only local calendars exist. Well below alarmHorizon.
	alarmRefreshInterval = 6 * time.Hour
)

type alarmKey struct {
	eventID      string
	instanceUnix int64
	triggerUnix  int64
}

func (a Alarm) key() alarmKey { return alarmKey{a.EventID, a.InstanceUnix, a.TriggerUnix} }

// RefreshAlarms brings the future rows of event_alarms in line with the stored
// events: missing reminders are added, pending ones that no event asks for any
// more (moved event, removed reminder) are dropped. Fired and dismissed rows
// stay, so nothing rings twice. Writes only when something changed.
//
// Events that cannot be read keep their rows; they are returned as skipped.
func (s *Store) RefreshAlarms(now time.Time) (skipped int, err error) {
	ids, err := s.alarmCandidates(now.Add(-alarmLookback).Unix(), now.Add(alarmLookahead).Unix())
	if err != nil {
		return 0, err
	}
	wanted := make(map[alarmKey]Alarm)
	unreadable := make(map[string]bool)
	for _, id := range ids {
		alarms, err := s.computeAlarms(id, now)
		if err != nil {
			unreadable[id] = true
			continue
		}
		for _, a := range alarms {
			if a.TriggerUnix >= now.Unix() {
				wanted[a.key()] = a
			}
		}
	}

	stored, err := s.futureAlarms(now.Unix())
	if err != nil {
		return 0, err
	}
	var outdated []string
	for _, a := range stored {
		if _, ok := wanted[a.key()]; ok {
			delete(wanted, a.key())
			continue
		}
		if a.Status == "pending" && !unreadable[a.EventID] {
			outdated = append(outdated, a.ID)
		}
	}
	if len(wanted) == 0 && len(outdated) == 0 {
		return len(unreadable), nil
	}
	return len(unreadable), s.WithTx(func(tx *sql.Tx) error {
		for _, id := range outdated {
			if _, err := tx.Exec(`DELETE FROM event_alarms WHERE id = ? AND status = 'pending'`, id); err != nil {
				return fmt.Errorf("delete outdated alarm: %w", err)
			}
		}
		for _, a := range wanted {
			// The event may have been deleted since it was read above.
			var exists bool
			if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM events WHERE id = ?)`, a.EventID).Scan(&exists); err != nil {
				return fmt.Errorf("check event: %w", err)
			}
			if !exists {
				continue
			}
			if err := s.UpsertAlarmTx(tx, a); err != nil {
				return err
			}
		}
		return nil
	})
}

// computeAlarms returns the reminders of one event around now. The recover is
// deliberate: go-ical panics on some malformed content lines, and one such
// event must not cost all others their reminders.
func (s *Store) computeAlarms(eventID string, now time.Time) (alarms []Alarm, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("malformed event: %v", r)
		}
	}()
	ev, err := s.GetEvent(eventID)
	if err != nil || ev == nil {
		return nil, err
	}
	overrides, err := s.ListOverrides(eventID)
	if err != nil {
		return nil, err
	}
	instances, err := ExpandInRange(*ev, overrides, now.Add(-alarmLookback), now.Add(alarmLookahead))
	if err != nil {
		return nil, err
	}
	return ExtractAlarms(*ev, overrides, instances)
}

// alarmCandidates lists the events with a reminder that occur, or as a series
// may occur, in [from, to].
func (s *Store) alarmCandidates(from, to int64) ([]string, error) {
	rows, err := s.DB().Query(`
		SELECT id FROM events e
		WHERE (COALESCE(rrule_text, '') <> '' OR (dtstart_unix <= ? AND dtend_unix >= ?))
		  AND (ics_blob LIKE '%BEGIN:VALARM%' OR EXISTS (
		      SELECT 1 FROM event_recurrence_overrides o
		      WHERE o.event_id = e.id AND o.ics_blob LIKE '%BEGIN:VALARM%'))`, to, from)
	if err != nil {
		return nil, fmt.Errorf("query events with reminders: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// futureAlarms returns the alarms of any status from the given time on.
func (s *Store) futureAlarms(from int64) ([]Alarm, error) {
	rows, err := s.DB().Query(`
		SELECT id, event_id, instance_unix, trigger_unix, status
		FROM event_alarms WHERE trigger_unix >= ?`, from)
	if err != nil {
		return nil, fmt.Errorf("query future alarms: %w", err)
	}
	defer rows.Close()
	var out []Alarm
	for rows.Next() {
		var a Alarm
		if err := rows.Scan(&a.ID, &a.EventID, &a.InstanceUnix, &a.TriggerUnix, &a.Status); err != nil {
			return nil, fmt.Errorf("scan alarm: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

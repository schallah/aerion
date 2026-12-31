package backend

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	coreapi "github.com/hkdb/aerion/internal/core/api/v1"
)

// icsProvider — Provider impl for SourceTypeICS: a read-only subscription to
// one .ics URL (issue #290). Every sync downloads the whole feed (or gets a
// 304) and diffs it per UID against the stored events.
type icsProvider struct {
	store   *Store
	secrets coreapi.Secrets
	log     coreapi.Logger // optional; nil = silent
}

func (icsProvider) Capabilities() Capabilities {
	return Capabilities{}
}

// icsUpdate is one new or changed event, fully parsed before the transaction
// opens so that a bad event can be skipped instead of rolling back the rest.
type icsUpdate struct {
	event     Event
	overrides []EventOverride
	alarms    []Alarm
}

// SyncCalendar imports the feed. Anything wrong with the download or the file
// as a whole returns an error before the store is touched, so the last good
// state stays visible.
func (p icsProvider) SyncCalendar(ctx context.Context, src Source, cal Calendar) error {
	feedURL, err := p.secrets.Get(src.ID)
	if err != nil {
		return fmt.Errorf("load subscription URL: %w", err)
	}
	if feedURL == "" {
		return errors.New("no address stored for this subscription — remove it and add it again")
	}

	res, err := fetchICSFeed(ctx, feedURL, decodeICSValidators(cal.Ctag))
	if err != nil {
		return err
	}
	if res.notModified {
		return p.store.TouchCalendarSynced(cal.ID, time.Now().Unix())
	}
	feed, err := splitICSFeed(res.body)
	if err != nil {
		return err
	}

	stored, err := p.store.listEventSyncStates(cal.ID)
	if err != nil {
		return err
	}

	inFeed := make(map[string]struct{}, len(feed))
	var updates []icsUpdate
	unreadable := 0
	now := time.Now()
	for _, fe := range feed {
		// Counted as present even when unreadable below: a version we cannot
		// read is no reason to delete the one we have.
		inFeed[fe.uid] = struct{}{}

		known := stored[fe.uid]
		if known.etag == fe.hash {
			continue
		}
		eventID := known.id
		if eventID == "" {
			eventID = uuid.New().String()
		}
		upd, err := prepareICSUpdate(fe, eventID, cal.ID, now)
		if err != nil {
			unreadable++
			if p.log != nil {
				p.log.Warn(fmt.Sprintf("calendar sync: skipping unreadable event %q in subscription %q: %v", fe.uid, src.Name, err))
			}
			continue
		}
		updates = append(updates, upd)
	}
	if len(feed) > 0 && unreadable == len(feed) {
		return errors.New("none of the events in the calendar file could be read")
	}

	return p.store.WithTx(func(tx *sql.Tx) error {
		for _, upd := range updates {
			if err := p.applyUpdateTx(tx, upd); err != nil {
				return err
			}
		}
		for uid := range stored {
			if _, ok := inFeed[uid]; ok {
				continue
			}
			if err := p.store.DeleteEventByUIDTx(tx, cal.ID, uid); err != nil {
				return err
			}
		}
		return p.store.UpdateCalendarCtagTx(tx, cal.ID, res.validators.encode(), now.Unix())
	})
}

// prepareICSUpdate parses one feed event and computes its alarms for the next
// 7 days (same window as the CalDAV sync).
//
// The recover is deliberate: go-ical panics on some malformed content lines (a
// parameter without a value separator, for one) and a feed is arbitrary input
// from the network. An event that fails here is never stored, so the later
// re-parses of the blob are safe.
func prepareICSUpdate(fe icsFeedEvent, eventID, calendarID string, now time.Time) (upd icsUpdate, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("malformed event: %v", r)
		}
	}()

	parsed, err := ParseCalendarObject(fe.blob)
	if err != nil {
		return icsUpdate{}, err
	}
	ev := parsed.Master
	ev.ID = eventID
	ev.CalendarID = calendarID
	ev.ETag = fe.hash

	instances, err := ExpandInRange(ev, parsed.Overrides, now, now.Add(7*24*time.Hour))
	if err != nil {
		return icsUpdate{}, err
	}
	alarms, err := ExtractAlarms(ev, parsed.Overrides, instances)
	if err != nil {
		return icsUpdate{}, err
	}
	return icsUpdate{event: ev, overrides: parsed.Overrides, alarms: alarms}, nil
}

func (p icsProvider) applyUpdateTx(tx *sql.Tx, upd icsUpdate) error {
	id := upd.event.ID
	if err := p.store.UpsertEventTx(tx, upd.event); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM event_recurrence_overrides WHERE event_id = ?`, id); err != nil {
		return fmt.Errorf("clear old overrides: %w", err)
	}
	for _, ov := range upd.overrides {
		if err := p.store.UpsertOverrideTx(tx, id, ov.RecurrenceIDUnix, ov.ICSBlob); err != nil {
			return err
		}
	}
	// Reminders computed from the previous version would fire at the old time.
	// Fired and dismissed rows stay, so nothing rings twice.
	if _, err := tx.Exec(`DELETE FROM event_alarms WHERE event_id = ? AND status = 'pending'`, id); err != nil {
		return fmt.Errorf("clear outdated alarms: %w", err)
	}
	for _, a := range upd.alarms {
		if err := p.store.UpsertAlarmTx(tx, a); err != nil {
			return err
		}
	}
	return nil
}

// --- Write surface: a subscription has none --------------------------------

func (icsProvider) PushEvent(context.Context, Source, Calendar, Event) (PushResult, error) {
	return PushResult{}, ErrNotWritable
}

func (icsProvider) DeleteRemote(context.Context, Source, Calendar, Event) error {
	return ErrNotWritable
}

func (icsProvider) PushInstance(context.Context, Source, Calendar, PushInstancePayload) (PushInstanceResult, error) {
	return PushInstanceResult{}, ErrNotWritable
}

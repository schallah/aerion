package backend

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

// icsDefaultIntervalMin is the poll interval of a new subscription. Published
// calendars change rarely; the user can pick another interval in settings.
const icsDefaultIntervalMin = 240

// AddICSSource subscribes to a published .ics feed. The feed is downloaded and
// checked first; failure persists nothing. Source and calendar are created
// read-only, one calendar per source.
//
// The full URL goes to Secrets, keyed by source ID like a CalDAV password,
// because feed links often contain an access token. The source row only keeps
// the shortened form.
func (a *API) AddICSSource(name, rawURL, color string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("calendar: name required")
	}
	if len(name) > 200 {
		return "", errors.New("calendar: name too long (max 200 characters)")
	}
	feedURL, err := normalizeICSURL(rawURL)
	if err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(context.Background(), icsFetchTimeout)
	defer cancel()
	res, err := fetchICSFeed(ctx, feedURL, icsValidators{})
	if err != nil {
		return "", fmt.Errorf("calendar: %w", err)
	}
	if _, err := splitICSFeed(res.body); err != nil {
		return "", fmt.Errorf("calendar: %w", err)
	}

	sourceID := uuid.New().String()
	calendarID := uuid.New().String()
	now := time.Now().Unix()
	err = a.store.WithTx(func(tx *sql.Tx) error {
		if err := a.store.CreateSourceTx(tx, Source{
			ID:              sourceID,
			Type:            SourceTypeICS,
			Name:            name,
			URL:             redactICSURL(feedURL),
			SyncIntervalMin: icsDefaultIntervalMin,
			Enabled:         true,
			Writable:        false,
			CreatedAt:       now,
			ITIPMode:        "none",
		}); err != nil {
			return err
		}
		return a.store.CreateCalendarTx(tx, Calendar{
			ID:          calendarID,
			SourceID:    sourceID,
			URL:         "ics:" + calendarID, // opaque, like local calendars
			DisplayName: name,
			Color:       color,
			Visible:     true,
			Writable:    false,
			CreatedAt:   now,
		})
	})
	if err != nil {
		return "", fmt.Errorf("persist subscription: %w", err)
	}

	if err := a.secrets.Set(sourceID, feedURL); err != nil {
		_ = a.store.DeleteSource(sourceID)
		return "", fmt.Errorf("store subscription URL: %w", err)
	}
	return sourceID, nil
}

// ICSSourceURL returns the full address of a subscription for the settings
// dialog. A password inside the address is masked.
func (a *API) ICSSourceURL(sourceID string) (string, error) {
	src, err := a.store.GetSource(sourceID)
	if err != nil {
		return "", fmt.Errorf("look up source: %w", err)
	}
	if src.Type != SourceTypeICS {
		return "", errors.New("calendar: not an ICS subscription")
	}
	feedURL, err := a.secrets.Get(sourceID)
	if err != nil {
		return "", fmt.Errorf("read subscription URL: %w", err)
	}
	u, err := url.Parse(feedURL)
	if err != nil {
		return "", errICSURLInvalid
	}
	return u.Redacted(), nil
}

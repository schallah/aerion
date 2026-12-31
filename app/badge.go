package app

import (
	"context"
	goSync "sync"
	"time"

	"github.com/hkdb/aerion/internal/logging"
	"github.com/hkdb/aerion/internal/platform"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// ============================================================================
// Unread badge on the taskbar / dock icon
// ============================================================================

// badgeDebounce coalesces the per-folder count events of one sync pass or bulk
// action into a single badge update.
const badgeDebounce = 300 * time.Millisecond

// unreadBadge holds the state of the taskbar badge. It is driven entirely by
// events; nothing polls.
type unreadBadge struct {
	mu     goSync.Mutex
	timer  *time.Timer
	shown  int  // count last sent to the desktop
	resend bool // send even if the count did not change
	closed bool
}

// initUnreadBadge shows the initial badge and keeps it in step with the
// sidebar: every change of an unread count goes through folders:countsChanged.
func (a *App) initUnreadBadge(ctx context.Context) {
	if !platform.UnreadBadgeSupported() {
		return
	}
	wailsRuntime.EventsOn(ctx, "folders:countsChanged", func(_ ...interface{}) {
		a.refreshUnreadBadge()
	})
	a.refreshUnreadBadge()
}

// refreshUnreadBadge schedules a badge update.
func (a *App) refreshUnreadBadge() {
	a.badge.mu.Lock()
	defer a.badge.mu.Unlock()
	if a.badge.closed || !platform.UnreadBadgeSupported() {
		return
	}
	if a.badge.timer != nil {
		a.badge.timer.Stop()
	}
	a.badge.timer = time.AfterFunc(badgeDebounce, a.applyUnreadBadge)
}

// resendUnreadBadge schedules an update that is sent even if the count is
// unchanged. Needed whenever the window (re)appears: Windows ties the overlay
// to the taskbar button and drops it when the window is hidden.
func (a *App) resendUnreadBadge() {
	a.badge.mu.Lock()
	a.badge.resend = true
	a.badge.mu.Unlock()
	a.refreshUnreadBadge()
}

// applyUnreadBadge sends the current unread count to the desktop.
func (a *App) applyUnreadBadge() {
	defer recoverPanic("app.badge", "update unread badge")
	log := logging.WithComponent("app.badge")

	a.badge.mu.Lock()
	defer a.badge.mu.Unlock()
	if a.badge.closed {
		return
	}

	count, err := a.unreadBadgeCount()
	if err != nil {
		log.Warn().Err(err).Msg("Failed to determine unread count for badge")
		return
	}
	// Nothing was shown and nothing is to be shown: with the badge turned off
	// the desktop is never contacted.
	if count == 0 && a.badge.shown == 0 {
		return
	}
	if count == a.badge.shown && !a.badge.resend {
		return
	}
	if err := platform.SetUnreadBadge(count); err != nil {
		log.Debug().Err(err).Msg("Failed to update unread badge")
		return
	}
	a.badge.shown = count
	a.badge.resend = false
	log.Debug().Int("count", count).Msg("Unread badge updated")
}

// unreadBadgeCount returns the number to show, 0 when the badge is turned off.
func (a *App) unreadBadgeCount() (int, error) {
	enabled, err := a.settingsStore.GetUnreadBadge()
	if err != nil || !enabled {
		return 0, err
	}
	return a.folderStore.CountUnreadForBadge()
}

// stopUnreadBadge removes the badge on shutdown and ignores later updates.
func (a *App) stopUnreadBadge() {
	a.badge.mu.Lock()
	defer a.badge.mu.Unlock()
	if a.badge.timer != nil {
		a.badge.timer.Stop()
	}
	a.badge.closed = true
	if a.badge.shown == 0 {
		return
	}
	if err := platform.SetUnreadBadge(0); err != nil {
		log := logging.WithComponent("app.badge")
		log.Debug().Err(err).Msg("Failed to clear unread badge")
	}
}

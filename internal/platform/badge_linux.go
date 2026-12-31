//go:build linux

package platform

import (
	"fmt"
	"sync"

	"github.com/godbus/dbus/v5"
)

// The Unity LauncherEntry protocol: a broadcast signal naming the application's
// desktop file. KDE Plasma, Ubuntu Dock, Dash to Dock and others listen for it;
// desktops that do not simply ignore the signal.
const (
	launcherEntryPath   = "/io/github/hkdb/Aerion"
	launcherEntrySignal = "com.canonical.Unity.LauncherEntry.Update"
	launcherEntryApp    = "application://io.github.schallah.Aerion.desktop"
)

// The connection stays open once a badge was sent: desktops drop the badge
// when its sender disappears from the bus.
var (
	badgeMu   sync.Mutex
	badgeConn *dbus.Conn
)

// UnreadBadgeSupported reports whether this platform can show an unread badge.
func UnreadBadgeSupported() bool { return true }

// SetUnreadBadge shows count on the application's launcher icon; 0 removes it.
func SetUnreadBadge(count int) error {
	badgeMu.Lock()
	defer badgeMu.Unlock()

	if badgeConn != nil && !badgeConn.Connected() {
		badgeConn = nil
	}
	if badgeConn == nil {
		conn, err := dbus.ConnectSessionBus()
		if err != nil {
			return fmt.Errorf("failed to connect to session bus: %w", err)
		}
		badgeConn = conn
	}

	if err := badgeConn.Emit(launcherEntryPath, launcherEntrySignal, launcherEntryApp, launcherEntryProps(count)); err != nil {
		return fmt.Errorf("failed to emit launcher entry update: %w", err)
	}
	return nil
}

func launcherEntryProps(count int) map[string]dbus.Variant {
	return map[string]dbus.Variant{
		"count":         dbus.MakeVariant(int64(count)),
		"count-visible": dbus.MakeVariant(count > 0),
	}
}

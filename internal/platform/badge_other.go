//go:build !linux && !windows

package platform

// UnreadBadgeSupported reports whether this platform can show an unread badge.
func UnreadBadgeSupported() bool { return false }

// SetUnreadBadge is a no-op on platforms without badge support.
func SetUnreadBadge(count int) error { return nil }

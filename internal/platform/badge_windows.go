//go:build windows

package platform

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Unread badge as a taskbar overlay icon (ITaskbarList3::SetOverlayIcon). The
// overlay is 16x16 at 100% scaling, too small for a readable number, so it is a
// plain dot; the count goes into the description read by screen readers.

const (
	clsctxInprocServer = 0x1
	smCxSmIcon         = 49
	iconResVersion     = 0x00030000
	sFalse             = 1 // COM was already initialized on this thread

	// Vtable slots, counted from IUnknown.
	vtblRelease        = 2
	vtblHrInit         = 3
	vtblSetOverlayIcon = 18
)

var (
	clsidTaskbarList = windows.GUID{Data1: 0x56FDF344, Data2: 0xFD6D, Data3: 0x11D0, Data4: [8]byte{0x95, 0x8A, 0x00, 0x60, 0x97, 0xC9, 0xA0, 0x90}}
	iidITaskbarList3 = windows.GUID{Data1: 0xEA1AFB91, Data2: 0x9E28, Data3: 0x4B86, Data4: [8]byte{0x90, 0xE9, 0x9E, 0x9F, 0x8A, 0x5E, 0xEF, 0xAF}}

	procCoCreateInstance         = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	procCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon              = user32.NewProc("DestroyIcon")
)

// comObject is a COM interface pointer's target: a pointer to its vtable.
type comObject struct {
	vtbl *[vtblSetOverlayIcon + 1]uintptr
}

func (o *comObject) call(slot int, args ...uintptr) error {
	all := append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)
	hr, _, _ := syscall.SyscallN(o.vtbl[slot], all...)
	if int32(hr) < 0 {
		return syscall.Errno(hr)
	}
	return nil
}

// UnreadBadgeSupported reports whether this platform can show an unread badge.
func UnreadBadgeSupported() bool { return true }

// SetUnreadBadge shows a dot on the taskbar button while count is above 0.
// Without a taskbar button (window hidden) there is nothing to mark; the caller
// sends the badge again when the window is shown.
func SetUnreadBadge(count int) error {
	focusGuardMu.Lock()
	hwnd := focusGuardHwnd
	focusGuardMu.Unlock()
	if hwnd == 0 {
		return fmt.Errorf("main window not found")
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
	if err != nil && err != syscall.Errno(sFalse) {
		return fmt.Errorf("failed to initialize COM: %w", err)
	}
	defer windows.CoUninitialize()

	var taskbar *comObject
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidTaskbarList)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidITaskbarList3)), uintptr(unsafe.Pointer(&taskbar)),
	)
	if int32(hr) < 0 || taskbar == nil {
		return fmt.Errorf("failed to create taskbar list: %w", syscall.Errno(hr))
	}
	defer func() { _ = taskbar.call(vtblRelease) }()
	if err := taskbar.call(vtblHrInit); err != nil {
		return fmt.Errorf("failed to initialize taskbar list: %w", err)
	}

	if count <= 0 {
		if err := taskbar.call(vtblSetOverlayIcon, hwnd, 0, 0); err != nil {
			return fmt.Errorf("failed to clear overlay icon: %w", err)
		}
		return nil
	}

	icon, err := createBadgeIcon()
	if err != nil {
		return err
	}
	// The taskbar keeps its own copy of the icon.
	defer func() { _, _, _ = procDestroyIcon.Call(icon) }()

	description, err := windows.UTF16PtrFromString(fmt.Sprintf("%d unread", count))
	if err != nil {
		return fmt.Errorf("failed to encode overlay description: %w", err)
	}
	if err := taskbar.call(vtblSetOverlayIcon, hwnd, icon, uintptr(unsafe.Pointer(description))); err != nil {
		return fmt.Errorf("failed to set overlay icon: %w", err)
	}
	runtime.KeepAlive(description)
	return nil
}

// createBadgeIcon returns an HICON with the unread dot in the system's small
// icon size. The caller destroys it.
func createBadgeIcon() (uintptr, error) {
	size, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	if size == 0 {
		size = 16
	}
	data, err := renderBadgeDot(int(size))
	if err != nil {
		return 0, fmt.Errorf("failed to render badge icon: %w", err)
	}
	icon, _, callErr := procCreateIconFromResourceEx.Call(
		uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)),
		1, iconResVersion, size, size, 0,
	)
	if icon == 0 {
		return 0, fmt.Errorf("failed to create badge icon: %w", callErr)
	}
	return icon, nil
}

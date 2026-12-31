//go:build windows

// Package overlay holds the small Windows-specific pieces the overlay window
// needs: finding its own HWND by title and re-asserting that it stays above
// the taskbar.
package overlay

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                       = windows.NewLazySystemDLL("user32.dll")
	procFindWindowW              = user32.NewProc("FindWindowW")
	procGetWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	procSetWindowPos             = user32.NewProc("SetWindowPos")
	procIsWindow                 = user32.NewProc("IsWindow")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procIsIconic                 = user32.NewProc("IsIconic")
	procGetCursorPos             = user32.NewProc("GetCursorPos")
	procGetWindowRect            = user32.NewProc("GetWindowRect")
)

const (
	hwndTopmost      = ^uintptr(0) // (HWND)-1
	swpNoSize        = 0x0001
	swpNoMove        = 0x0002
	swpNoActivate    = 0x0010
	swpNoOwnerZOrder = 0x0200
	swpNoSendChange  = 0x0400
)

// FindOwnWindow returns the visible top-level window of this process with
// the given title, or 0. The process check keeps a window of another app
// that happens to have the same title from being raised.
func FindOwnWindow(title string, pid uint32) uintptr {
	p, err := windows.UTF16PtrFromString(title)
	if err != nil || p == nil {
		return 0
	}
	h, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(p)))
	if h == 0 {
		return 0
	}
	var got uint32
	procGetWindowThreadProcessID.Call(h, uintptr(unsafe.Pointer(&got)))
	if got != pid {
		return 0
	}
	return h
}

// IsWindow tells whether h is still a window.
func IsWindow(h uintptr) bool {
	if h == 0 {
		return false
	}
	r, _, _ := procIsWindow.Call(h)
	return r != 0
}

// CursorInside tells whether the cursor is over the window h while it shows.
// It needs no mouse messages, so it also works for a click-through window, and
// may be called from any goroutine.
func CursorInside(h uintptr) bool {
	if h == 0 {
		return false
	}
	if r, _, _ := procIsWindowVisible.Call(h); r == 0 {
		return false
	}
	if r, _, _ := procIsIconic.Call(h); r != 0 {
		return false
	}
	var pt struct{ X, Y int32 }
	var rc struct{ Left, Top, Right, Bottom int32 }
	if r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); r == 0 {
		return false
	}
	if r, _, _ := procGetWindowRect.Call(h, uintptr(unsafe.Pointer(&rc))); r == 0 {
		return false
	}
	return pt.X >= rc.Left && pt.X < rc.Right && pt.Y >= rc.Top && pt.Y < rc.Bottom
}

// RaiseTopmost puts the window at the top of the topmost band without
// activating it or moving/resizing it. Windows itself (the taskbar is a
// topmost window too) can rise above the overlay when clicked; calling this
// afterwards brings the overlay back above it.
func RaiseTopmost(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	r, _, _ := procSetWindowPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate|swpNoOwnerZOrder|swpNoSendChange)
	return r != 0
}

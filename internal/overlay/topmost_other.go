//go:build !windows

package overlay

// FindOwnWindow is Windows-only; elsewhere there is no taskbar to stay above.
func FindOwnWindow(title string, pid uint32) uintptr { return 0 }

// IsWindow is Windows-only.
func IsWindow(h uintptr) bool { return false }

// RaiseTopmost is Windows-only.
func RaiseTopmost(hwnd uintptr) bool { return false }

// CursorInside is Windows-only.
func CursorInside(h uintptr) bool { return false }

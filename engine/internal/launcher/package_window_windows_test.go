//go:build windows

package launcher

import (
	"syscall"
	"time"
	"unsafe"
)

// Read-only check of the isolated instance; never activates or shows a window.
func waitForVisiblePackageWindow(pid uint32) bool {
	user32 := syscall.NewLazyDLL("user32.dll")
	enum := user32.NewProc("EnumWindows")
	owner := user32.NewProc("GetWindowThreadProcessId")
	visible := user32.NewProc("IsWindowVisible")
	rectangle := user32.NewProc("GetClientRect")
	cloaked := syscall.NewLazyDLL("dwmapi.dll").NewProc("DwmGetWindowAttribute")
	found := false
	callback := syscall.NewCallback(func(window, _ uintptr) uintptr {
		var process uint32
		owner.Call(window, uintptr(unsafe.Pointer(&process)))
		if process != pid {
			return 1
		}
		shown, _, _ := visible.Call(window)
		if shown == 0 {
			return 1
		}
		var rect struct{ Left, Top, Right, Bottom int32 }
		ok, _, _ := rectangle.Call(window, uintptr(unsafe.Pointer(&rect)))
		var cloak uint32
		hr, _, _ := cloaked.Call(window, 14, uintptr(unsafe.Pointer(&cloak)), 4)
		if ok != 0 && rect.Right-rect.Left > 200 && rect.Bottom-rect.Top > 200 && int32(hr) >= 0 && cloak == 0 {
			found = true
			return 0
		}
		return 1
	})
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		enum.Call(callback, 0)
		if found {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

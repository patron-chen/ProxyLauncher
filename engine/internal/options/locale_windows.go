//go:build windows

package options

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	kernel32Locale        = syscall.NewLazyDLL("kernel32.dll")
	procResolveLocaleName = kernel32Locale.NewProc("ResolveLocaleName")
)

func normalizeWindowsLocale(value string) (string, error) {
	input, err := syscall.UTF16PtrFromString(value)
	if err != nil {
		return "", err
	}
	buffer := make([]uint16, 85)
	result, _, callErr := procResolveLocaleName.Call(
		uintptr(unsafe.Pointer(input)),
		uintptr(unsafe.Pointer(&buffer[0])),
		uintptr(len(buffer)),
	)
	if result == 0 {
		return "", fmt.Errorf("unsupported Windows locale %q: %v", value, callErr)
	}
	return syscall.UTF16ToString(buffer), nil
}

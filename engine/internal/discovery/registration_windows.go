//go:build windows

package discovery

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

var procGetPackagesByPackageFamily = syscall.NewLazyDLL("kernel32.dll").NewProc("GetPackagesByPackageFamily")

// Query the current user's registration, rather than all staged WindowsApps directories.
func registeredPackageNames(family string) ([]string, error) {
	familyText, err := syscall.UTF16PtrFromString(family)
	if err != nil {
		return nil, err
	}
	var count, length uint32
	result, _, _ := procGetPackagesByPackageFamily.Call(uintptr(unsafe.Pointer(familyText)), uintptr(unsafe.Pointer(&count)), 0, uintptr(unsafe.Pointer(&length)), 0)
	if result == 0 && count == 0 {
		return nil, nil
	}
	if result != uintptr(syscall.ERROR_INSUFFICIENT_BUFFER) {
		return nil, fmt.Errorf("GetPackagesByPackageFamily: %w", syscall.Errno(result))
	}
	pointers := make([]*uint16, count)
	buffer := make([]uint16, length)
	result, _, _ = procGetPackagesByPackageFamily.Call(uintptr(unsafe.Pointer(familyText)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&pointers[0])), uintptr(unsafe.Pointer(&length)), uintptr(unsafe.Pointer(&buffer[0])))
	if result != 0 {
		return nil, fmt.Errorf("GetPackagesByPackageFamily: %w", syscall.Errno(result))
	}
	names := make([]string, 0, count)
	for _, pointer := range pointers[:count] {
		offset := (uintptr(unsafe.Pointer(pointer)) - uintptr(unsafe.Pointer(&buffer[0]))) / 2
		names = append(names, syscall.UTF16ToString(buffer[offset:]))
	}
	runtime.KeepAlive(familyText)
	runtime.KeepAlive(buffer)
	return names, nil
}

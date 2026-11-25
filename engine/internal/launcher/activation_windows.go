//go:build windows

package launcher

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

type applicationActivationManager struct {
	vtbl *applicationActivationManagerVtbl
}

type applicationActivationManagerVtbl struct {
	queryInterface      uintptr
	addRef              uintptr
	release             uintptr
	activateApplication uintptr
	activateForFile     uintptr
	activateForProtocol uintptr
}

var (
	clsidActivationManager = guid{0x45ba127d, 0x10a8, 0x46ea, [8]byte{0x8a, 0xb7, 0x56, 0xea, 0x90, 0x78, 0x94, 0x3c}}
	iidActivationManager   = guid{0x2e941141, 0x7f97, 0x4756, [8]byte{0xba, 0x1d, 0x9d, 0xec, 0xde, 0x89, 0x4a, 0x3d}}
)

func activatePackagedAppProcess(appUserModelID string, arguments string) (uint32, error) {
	// COM initialization, calls and release must stay on the same OS thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	shouldUninitialize, err := initializeCOM()
	if err != nil {
		return 0, fmt.Errorf("initialize package activation COM: %w", err)
	}
	if shouldUninitialize {
		defer procCoUninitialize.Call()
	}

	var manager *applicationActivationManager
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidActivationManager)),
		0,
		clsctxLocalServer,
		uintptr(unsafe.Pointer(&iidActivationManager)),
		uintptr(unsafe.Pointer(&manager)),
	)
	if failedHRESULT(hr) {
		return 0, fmt.Errorf("create package activation manager: HRESULT 0x%08X", uint32(hr))
	}
	defer syscall.SyscallN(manager.vtbl.release, uintptr(unsafe.Pointer(manager)))

	appID, err := syscall.UTF16PtrFromString(appUserModelID)
	if err != nil {
		return 0, err
	}
	argText, err := syscall.UTF16PtrFromString(arguments)
	if err != nil {
		return 0, err
	}
	var processID uint32
	hr, _, _ = syscall.SyscallN(
		manager.vtbl.activateApplication,
		uintptr(unsafe.Pointer(manager)),
		uintptr(unsafe.Pointer(appID)),
		uintptr(unsafe.Pointer(argText)),
		0,
		uintptr(unsafe.Pointer(&processID)),
	)
	if failedHRESULT(hr) {
		return 0, fmt.Errorf("activate %s: HRESULT 0x%08X", appUserModelID, uint32(hr))
	}
	return processID, nil
}

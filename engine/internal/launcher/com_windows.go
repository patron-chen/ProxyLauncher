//go:build windows

package launcher

import (
	"fmt"
	"syscall"
)

type guid struct {
	data1 uint32
	data2 uint16
	data3 uint16
	data4 [8]byte
}

var (
	ole32                = syscall.NewLazyDLL("ole32.dll")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
)

const (
	coinitApartmentThreaded = 0x2
	clsctxLocalServer       = 0x4
	rpcEChangedMode         = 0x80010106
)

func failedHRESULT(hr uintptr) bool { return int32(uint32(hr)) < 0 }

// Callers pin their OS thread until all COM objects and this apartment are released.
func initializeCOM() (bool, error) {
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	if failedHRESULT(hr) && uint32(hr) != rpcEChangedMode {
		return false, fmt.Errorf("HRESULT 0x%08X", uint32(hr))
	}
	return !failedHRESULT(hr), nil
}

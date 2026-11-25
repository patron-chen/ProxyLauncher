//go:build windows

package launcher

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

var (
	procReadProcessMemory         = kernel32.NewProc("ReadProcessMemory")
	procNtQueryInformationProcess = syscall.NewLazyDLL("ntdll.dll").NewProc("NtQueryInformationProcess")
)

func readRemoteBytes(process syscall.Handle, address uintptr, size int) ([]byte, error) {
	buffer := make([]byte, size)
	var read uintptr
	ok, _, err := procReadProcessMemory.Call(uintptr(process), address, uintptr(unsafe.Pointer(&buffer[0])), uintptr(size), uintptr(unsafe.Pointer(&read)))
	if ok == 0 || read != uintptr(size) {
		return nil, fmt.Errorf("read target process memory: %w", err)
	}
	return buffer, nil
}

func remoteProcessEnvironment(process syscall.Handle) (map[string]string, error) {
	// The PEB layout below is native x64 only; requireAMD64Process gates callers.
	if err := requireAMD64Process(process); err != nil {
		return nil, err
	}
	var basic [6]uintptr
	var returned uint32
	status, _, _ := procNtQueryInformationProcess.Call(uintptr(process), 0, uintptr(unsafe.Pointer(&basic[0])), unsafe.Sizeof(basic), uintptr(unsafe.Pointer(&returned)))
	if int32(status) < 0 {
		return nil, fmt.Errorf("query target PEB: NTSTATUS 0x%08X", uint32(status))
	}
	readPointer := func(address uintptr) (uintptr, error) {
		bytes, err := readRemoteBytes(process, address, 8)
		if err != nil {
			return 0, err
		}
		return uintptr(*(*uint64)(unsafe.Pointer(&bytes[0]))), nil
	}
	parameters, err := readPointer(basic[1] + 0x20)
	if err != nil {
		return nil, err
	}
	address, err := readPointer(parameters + 0x80)
	if err != nil {
		return nil, err
	}
	var block []uint16
	for len(block) < 512*1024 {
		size := int(4096 - address%4096)
		bytes, err := readRemoteBytes(process, address, size)
		if err != nil {
			return nil, err
		}
		for i := 0; i+1 < len(bytes); i += 2 {
			unit := uint16(bytes[i]) | uint16(bytes[i+1])<<8
			if unit == 0 && len(block) > 0 && block[len(block)-1] == 0 {
				values := map[string]string{}
				start := 0
				for end, unit := range block {
					if unit == 0 {
						entry := syscall.UTF16ToString(block[start:end])
						key, value, ok := strings.Cut(entry, "=")
						if ok {
							values[strings.ToUpper(key)] = value
						}
						start = end + 1
					}
				}
				return values, nil
			}
			block = append(block, unit)
		}
		address += uintptr(size)
	}
	return nil, fmt.Errorf("target environment exceeds diagnostic size limit")
}

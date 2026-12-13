//go:build windows

package launcher

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	createSuspended         = 0x00000004
	th32csSnapProcess       = 0x00000002
	th32csSnapThread        = 0x00000004
	processCreateThread     = 0x0002
	processQueryLimitedInfo = 0x1000
	processVMOperation      = 0x0008
	processVMWrite          = 0x0020
	processVMRead           = 0x0010
	threadSuspendResume     = 0x0002
	threadQueryInformation  = 0x0040
	memCommit               = 0x1000
	memReserve              = 0x2000
	pageReadWrite           = 0x04
	waitObject0             = 0
	imageFileMachineUnknown = 0
	imageFileMachineI386    = 0x014c
	imageFileMachineAMD64   = 0x8664
	maxPathChars            = 32768
	windowsSynchronize      = 0x00100000
	waitFailed              = 0xFFFFFFFF
)

type processEntry32 struct {
	Size              uint32
	Usage             uint32
	ProcessID         uint32
	DefaultHeapID     uintptr
	ModuleID          uint32
	Threads           uint32
	ParentProcessID   uint32
	PriorityClassBase int32
	Flags             uint32
	ExeFile           [syscall.MAX_PATH]uint16
}

type threadEntry32 struct {
	Size           uint32
	Usage          uint32
	ThreadID       uint32
	OwnerProcessID uint32
	BasePriority   int32
	DeltaPriority  int32
	Flags          uint32
}

var (
	procGetPackageFullName         = kernel32.NewProc("GetPackageFullName")
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	procCreateToolhelp32Snapshot   = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW            = kernel32.NewProc("Process32FirstW")
	procProcess32NextW             = kernel32.NewProc("Process32NextW")
	procThread32First              = kernel32.NewProc("Thread32First")
	procThread32Next               = kernel32.NewProc("Thread32Next")
	procQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")
	procVirtualAllocEx             = kernel32.NewProc("VirtualAllocEx")
	procVirtualFreeEx              = kernel32.NewProc("VirtualFreeEx")
	procWriteProcessMemory         = kernel32.NewProc("WriteProcessMemory")
	procCreateRemoteThread         = kernel32.NewProc("CreateRemoteThread")
	procGetExitCodeThread          = kernel32.NewProc("GetExitCodeThread")
	procResumeThread               = kernel32.NewProc("ResumeThread")
	procOpenThread                 = kernel32.NewProc("OpenThread")
	procIsWow64Process2            = kernel32.NewProc("IsWow64Process2")
	procLoadLibraryW               = kernel32.NewProc("LoadLibraryW")
)

type targetArch int

const (
	targetArchUnsupported targetArch = iota
	targetArchAMD64
	targetArchX86
)

type unsupportedTargetArchitectureError struct {
	processMachine uint16
	nativeMachine  uint16
}

func (e *unsupportedTargetArchitectureError) Error() string {
	return fmt.Sprintf("native hooking supports Windows x64 and x86 targets only (processMachine=0x%04x nativeMachine=0x%04x)", e.processMachine, e.nativeMachine)
}

func detectTargetArchFromMachines(processMachine, nativeMachine uint16) (targetArch, error) {
	if nativeMachine == imageFileMachineAMD64 {
		switch processMachine {
		case imageFileMachineUnknown:
			return targetArchAMD64, nil
		case imageFileMachineI386:
			return targetArchX86, nil
		}
	}
	return targetArchUnsupported, &unsupportedTargetArchitectureError{processMachine: processMachine, nativeMachine: nativeMachine}
}

func classifyTargetArchitecture(processMachine, nativeMachine uint16) error {
	_, err := detectTargetArchFromMachines(processMachine, nativeMachine)
	return err
}

func resumeTargetThread(thread syscall.Handle) error {
	result, _, callErr := procResumeThread.Call(uintptr(thread))
	if result == ^uintptr(0) {
		return fmt.Errorf("resume target process: %w", callErr)
	}
	return nil
}

func detectProcessArch(process syscall.Handle) (targetArch, error) {
	var processMachine uint16
	var nativeMachine uint16
	result, _, err := procIsWow64Process2.Call(uintptr(process), uintptr(unsafe.Pointer(&processMachine)), uintptr(unsafe.Pointer(&nativeMachine)))
	if result == 0 {
		return targetArchUnsupported, fmt.Errorf("determine target architecture: %w", err)
	}
	return detectTargetArchFromMachines(processMachine, nativeMachine)
}

func requireAMD64Process(process syscall.Handle) error {
	arch, err := detectProcessArch(process)
	if err != nil {
		return err
	}
	if arch != targetArchAMD64 && arch != targetArchX86 {
		return &unsupportedTargetArchitectureError{}
	}
	return nil
}

func ResumePrimaryThread(processID uint32) error {
	thread, err := primaryThreadHandle(processID)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(thread)
	return resumeTargetThread(thread)
}

func primaryThreadHandle(processID uint32) (syscall.Handle, error) {
	snapshot, _, err := procCreateToolhelp32Snapshot.Call(th32csSnapThread, 0)
	if snapshot == uintptr(syscall.InvalidHandle) {
		return 0, err
	}
	defer syscall.CloseHandle(syscall.Handle(snapshot))
	entry := threadEntry32{Size: uint32(unsafe.Sizeof(threadEntry32{}))}
	result, _, err := procThread32First.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	for result != 0 {
		if entry.OwnerProcessID == processID {
			handle, _, openErr := procOpenThread.Call(threadSuspendResume|threadQueryInformation, 0, uintptr(entry.ThreadID))
			if handle == 0 {
				return 0, openErr
			}
			return syscall.Handle(handle), nil
		}
		result, _, err = procThread32Next.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	}
	return 0, fmt.Errorf("find primary thread for pid %d: %w", processID, err)
}

func existingProcessByPath(target string) (bool, uint32, error) {
	target = strings.ToLower(filepath.Clean(target))
	snapshot, _, err := procCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if snapshot == uintptr(syscall.InvalidHandle) {
		return false, 0, err
	}
	defer syscall.CloseHandle(syscall.Handle(snapshot))
	entry := processEntry32{Size: uint32(unsafe.Sizeof(processEntry32{}))}
	result, _, _ := procProcess32FirstW.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	for result != 0 {
		if entry.ProcessID != uint32(os.Getpid()) && strings.EqualFold(syscall.UTF16ToString(entry.ExeFile[:]), filepath.Base(target)) {
			process, openErr := syscall.OpenProcess(processQueryLimitedInfo, false, entry.ProcessID)
			if openErr == nil {
				buffer := make([]uint16, maxPathChars)
				size := uint32(len(buffer))
				ok, _, _ := procQueryFullProcessImageNameW.Call(uintptr(process), 0, uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&size)))
				syscall.CloseHandle(process)
				if ok != 0 && strings.EqualFold(filepath.Clean(syscall.UTF16ToString(buffer[:size])), target) {
					return true, entry.ProcessID, nil
				}
			}
		}
		result, _, _ = procProcess32NextW.Call(snapshot, uintptr(unsafe.Pointer(&entry)))
	}
	return false, 0, nil
}
func windowsProcessPackageName(processID uint32) (string, error) {
	handle, err := syscall.OpenProcess(processQueryLimitedInfo, false, processID)
	if err != nil {
		return "", err
	}
	defer syscall.CloseHandle(handle)
	var length uint32
	result, _, _ := procGetPackageFullName.Call(uintptr(handle), uintptr(unsafe.Pointer(&length)), 0)
	if result != uintptr(syscall.ERROR_INSUFFICIENT_BUFFER) {
		return "", fmt.Errorf("GetPackageFullName returned %d", result)
	}
	buffer := make([]uint16, length)
	result, _, _ = procGetPackageFullName.Call(uintptr(handle), uintptr(unsafe.Pointer(&length)), uintptr(unsafe.Pointer(&buffer[0])))
	if result != 0 {
		return "", syscall.Errno(result)
	}
	return syscall.UTF16ToString(buffer), nil
}

func waitForWindowsProcess(processID uint32) error {
	handle, err := syscall.OpenProcess(windowsSynchronize|processQueryLimitedInfo, false, processID)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(handle)
	event, err := syscall.WaitForSingleObject(handle, syscall.INFINITE)
	if event == waitFailed {
		return err
	}
	return nil
}

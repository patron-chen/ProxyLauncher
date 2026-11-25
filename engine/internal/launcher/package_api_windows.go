//go:build windows

package launcher

import (
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

type packageDebugSettings struct{ vtbl *packageDebugSettingsVtbl }
type packageDebugSettingsVtbl struct{ queryInterface, addRef, release, enableDebugging, disableDebugging uintptr }

var (
	clsidPackageDebug        = guid{0xb1aec16f, 0x2383, 0x4852, [8]byte{0xb0, 0xe9, 0x8f, 0x0b, 0x1d, 0xc6, 0x6b, 0x4d}}
	iidPackageDebug          = guid{0xf27c3930, 0x8029, 0x4ad1, [8]byte{0x94, 0xe3, 0x3d, 0xba, 0x41, 0x78, 0x10, 0xc1}}
	procGetProcessIdOfThread = kernel32.NewProc("GetProcessIdOfThread")
)

type packageActivationResult struct {
	pid uint32
	err error
}

func (p *packageLauncher) launchViaWindowsAPI(appID, self, requestPath string, request packageDebugRequest, wait bool) (launchErr error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	shouldUninitialize, err := initializeCOM()
	if err != nil {
		return fmt.Errorf("initialize package COM: %w", err)
	}
	if shouldUninitialize {
		defer procCoUninitialize.Call()
	}

	var settings *packageDebugSettings
	hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidPackageDebug)), 0, 1, uintptr(unsafe.Pointer(&iidPackageDebug)), uintptr(unsafe.Pointer(&settings)))
	if failedHRESULT(hr) {
		return fmt.Errorf("create package debug settings: HRESULT 0x%08X", uint32(hr))
	}
	defer syscall.SyscallN(settings.vtbl.release, uintptr(unsafe.Pointer(settings)))
	packageText, err := syscall.UTF16PtrFromString(request.Package)
	if err != nil {
		return err
	}
	debugger, err := syscall.UTF16PtrFromString(commandLineArguments([]string{self, packageContextFlag, requestPath}))
	if err != nil {
		return err
	}
	environment, err := packageEnvironmentBlock(request.Environment)
	if err != nil {
		return err
	}
	hr, _, _ = syscall.SyscallN(settings.vtbl.enableDebugging, uintptr(unsafe.Pointer(settings)), uintptr(unsafe.Pointer(packageText)), uintptr(unsafe.Pointer(debugger)), uintptr(unsafe.Pointer(&environment[0])))
	runtime.KeepAlive(environment)
	if failedHRESULT(hr) {
		return fmt.Errorf("enable temporary package environment: HRESULT 0x%08X", uint32(hr))
	}
	enabled := true
	disable := func() error {
		if !enabled {
			return nil
		}
		hr, _, _ := syscall.SyscallN(settings.vtbl.disableDebugging, uintptr(unsafe.Pointer(settings)), uintptr(unsafe.Pointer(packageText)))
		if failedHRESULT(hr) {
			return fmt.Errorf("restore package settings: HRESULT 0x%08X", uint32(hr))
		}
		enabled = false
		logDebug("temporary package debug settings cleared package=%q", request.Package)
		return nil
	}
	defer func() {
		launchErr = errors.Join(launchErr, disable())
		if launchErr != nil {
			terminateOwnedPackageTarget(request)
		}
	}()
	activation := make(chan packageActivationResult, 1)
	go func() {
		pid, err := activatePackagedAppProcess(appID, commandLineArguments(request.Command[1:]))
		activation <- packageActivationResult{pid, err}
	}()
	result, err := p.waitForStartup(request, activation)
	if err != nil {
		return err
	}
	if err := disable(); err != nil {
		return err
	}
	logDebug("packaged API started pid=%d package=%q environmentVerified=true timezoneVerified=%t", result.PID, request.Package, result.TimezoneVerified)
	p.startupConfirmed(result)
	if wait {
		return waitForWindowsProcess(result.PID)
	}
	return nil
}

func (p *packageLauncher) waitForStartup(request packageDebugRequest, activation <-chan packageActivationResult) (packageDebugResult, error) {
	deadline := time.NewTimer(packageActivationTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	var activated *packageActivationResult
	for {
		result, err := readPackageDebugResult(request.ResultPath)
		if err == nil && result.Phase == "failed" {
			return packageDebugResult{}, fmt.Errorf("package startup: %s", result.Error)
		}
		if activated != nil && activated.err != nil {
			return packageDebugResult{}, activated.err
		}
		if activated != nil && err == nil && result.Phase == "completed" {
			if result.PID != activated.pid {
				return packageDebugResult{}, fmt.Errorf("activated process differs from verified target")
			}
			return result, nil
		}
		select {
		case value := <-activation:
			if value.err == nil && !(err == nil && result.Phase == "completed" && result.PID == value.pid) {
				// An update between discovery and activation can change this versionless app ID.
				name, err := p.activatedPackageName(value.pid)
				if err != nil {
					// The helper may have verified a short-lived target while activation was pending.
					verified, helperErr := readPackageDebugResult(request.ResultPath)
					if helperErr == nil && verified.Phase == "failed" {
						return packageDebugResult{}, fmt.Errorf("package startup: %s", verified.Error)
					}
					if helperErr != nil || verified.Phase != "completed" || verified.PID != value.pid {
						return packageDebugResult{}, fmt.Errorf("verify activated process %d package: %w", value.pid, err)
					}
				} else if !strings.EqualFold(name, request.Package) {
					return packageDebugResult{}, fmt.Errorf("activated package mismatch: expected %q, actual %q (pid %d); application registration changed, retry with the registered version", request.Package, name, value.pid)
				}
			}
			activated = &value
			activation = nil
		case <-ticker.C:
		case <-deadline.C:
			return packageDebugResult{}, fmt.Errorf("package activation did not confirm startup before timeout")
		}
	}
}

func parsePackageDebuggerIDs(args []string) (uint32, uint32, error) {
	var pid, tid uint32
	for i := 0; i < len(args); i += 2 {
		if i+1 >= len(args) {
			return 0, 0, fmt.Errorf("missing debugger argument value")
		}
		value, err := strconv.ParseUint(args[i+1], 10, 32)
		if err != nil || value == 0 {
			return 0, 0, fmt.Errorf("invalid debugger process/thread ID")
		}
		switch args[i] {
		case "-p":
			if pid != 0 {
				return 0, 0, fmt.Errorf("duplicate debugger process ID")
			}
			pid = uint32(value)
		case "-tid":
			if tid != 0 {
				return 0, 0, fmt.Errorf("duplicate debugger thread ID")
			}
			tid = uint32(value)
		default:
			return 0, 0, fmt.Errorf("unknown debugger argument")
		}
	}
	if pid == 0 || tid == 0 {
		return 0, 0, fmt.Errorf("missing debugger process/thread ID")
	}
	return pid, tid, nil
}

//go:build windows

package launcher

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"

	settings "codex-proxy-launcher/internal/options"
)

const packageContextFlag = "--cpl-package-debugger"

func runPackageContext(args []string) (handled bool, resultErr error) {
	if len(args) == 0 || args[0] != packageContextFlag {
		return false, nil
	}
	if len(args) < 2 {
		return true, fmt.Errorf("missing package context request")
	}
	var request packageDebugRequest
	data, err := os.ReadFile(args[1])
	if err != nil {
		return true, err
	}
	if err := json.Unmarshal(data, &request); err != nil {
		return true, err
	}
	pid, tid, err := parsePackageDebuggerIDs(args[2:])
	if err != nil {
		return true, err
	}
	result := packageDebugResult{PID: pid, Phase: "started"}
	startupReported := false
	defer func() {
		if startupReported {
			return
		}
		if resultErr != nil {
			result.Phase = "failed"
			result.Error = resultErr.Error()
		} else {
			result.Phase = "completed"
		}
		resultErr = errors.Join(resultErr, writePackageDebugResult(request.ResultPath, result))
	}()
	process, err := syscall.OpenProcess(0x0001|processQueryLimitedInfo|processVMRead, false, result.PID)
	if err != nil {
		return true, err
	}
	defer syscall.CloseHandle(process)
	if err := verifyPackageDebugTarget(process, result.PID, request); err != nil {
		return true, err
	}
	values, err := remoteProcessEnvironment(process)
	if err != nil {
		return true, err
	}
	if values[envPackageLaunchID] != request.LaunchID {
		return true, fmt.Errorf("target launch marker mismatch")
	}
	defer func() {
		if resultErr != nil && !startupReported {
			_ = syscall.TerminateProcess(process, 1)
		}
	}()
	for _, entry := range request.Environment {
		key, value, _ := strings.Cut(entry, "=")
		if values[strings.ToUpper(key)] != value {
			return true, fmt.Errorf("target environment mismatch for %s", key)
		}
	}
	// 当商店应用启用了透明代理时，挂起阶段直接授予 AppContainer ACL 并尝试注入统一 Hook DLL
	if strings.EqualFold(values[settings.EnvProxyMode], "transparent") {
		if assets, assetErr := ResolveHookAssets(); assetErr == nil {
			if injectHandle, openErr := syscall.OpenProcess(processCreateThread|processQueryLimitedInfo|processVMOperation|processVMWrite|processVMRead, false, result.PID); openErr == nil {
				_, injectErr := InjectProcessByArch(result.PID, injectHandle, assets)
				syscall.CloseHandle(injectHandle)
				if injectErr != nil {
					logDebug("packaged app hook injection skipped/failed pid=%d: %v", result.PID, injectErr)
				}
			}
		}
	}
	threadValue, _, err := procOpenThread.Call(threadSuspendResume|threadQueryInformation, 0, uintptr(tid))
	if threadValue == 0 {
		return true, err
	}
	thread := syscall.Handle(threadValue)
	defer syscall.CloseHandle(thread)
	owner, _, _ := procGetProcessIdOfThread.Call(threadValue)
	if uint32(owner) != result.PID {
		return true, fmt.Errorf("debugger thread does not belong to target")
	}
	if err := resumeTargetThread(thread); err != nil {
		return true, err
	}
	if request.DebugPort != 0 {
		exited := make(chan struct{})
		go func() { _ = waitForWindowsProcess(result.PID); close(exited) }()
		ready := func() error {
			result.Phase = "completed"
			result.TimezoneVerified = true
			if err := writePackageDebugResult(request.ResultPath, result); err != nil {
				return err
			}
			startupReported = true
			return nil
		}
		configured := settings.EnvironMap(request.Environment)
		if err := maintainPackageTimezone(request.DebugPort, configured[settings.EnvSpoofTimezone], configured[settings.EnvSpoofLanguage], ready, exited); err != nil {
			return true, fmt.Errorf("timezone emulation: %w", err)
		}
	}
	return true, nil
}

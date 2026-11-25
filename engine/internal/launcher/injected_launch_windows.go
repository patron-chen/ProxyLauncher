//go:build windows

package launcher

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

func launchAppInjected(command []string, env []string, detach bool, dllPath string) error {
	target, err := filepath.Abs(command[0])
	if err != nil {
		return err
	}
	if running, pid, err := existingProcessByPath(target); err != nil {
		return err
	} else if running {
		return fmt.Errorf("target application is already running (pid %d); close it completely before launching with spoofing", pid)
	}

	cmd := exec.Command(command[0], command[1:]...)
	cmd.Env = env
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	flags := uint32(createSuspended)
	if detach {
		cmd.Stdout = nil
		cmd.Stderr = nil
		cmd.Stdin = nil
		flags |= detachedProcess | createNoWindow
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
	if err := cmd.Start(); err != nil {
		return err
	}
	failed := true
	defer func() {
		if failed {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	}()

	process, err := syscall.OpenProcess(processCreateThread|processQueryLimitedInfo|processVMOperation|processVMWrite|processVMRead, false, uint32(cmd.Process.Pid))
	if err != nil {
		return fmt.Errorf("open suspended process for injection: %w", err)
	}
	defer syscall.CloseHandle(process)
	thread, err := primaryThreadHandle(uint32(cmd.Process.Pid))
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(thread)
	if err := requireAMD64Process(process); err != nil {
		var unsupported *unsupportedTargetArchitectureError
		if errors.As(err, &unsupported) {
			if err := resumeTargetThread(thread); err != nil {
				return err
			}
			failed = false
			logDebug("target architecture unsupported for native spoofing pid=%d processMachine=0x%04x nativeMachine=0x%04x; launched without native timezone/language hooks", cmd.Process.Pid, unsupported.processMachine, unsupported.nativeMachine)
			if detach {
				return nil
			}
			return cmd.Wait()
		}
		return err
	}
	if err := injectLibrary(process, dllPath); err != nil {
		return fmt.Errorf("inject %s: %w", filepath.Base(dllPath), err)
	}
	if err := resumeTargetThread(thread); err != nil {
		return err
	}
	failed = false
	logDebug("spoof DLL injected pid=%d dll=%q", cmd.Process.Pid, dllPath)
	if detach {
		return nil
	}
	return cmd.Wait()
}

func injectLibrary(process syscall.Handle, dllPath string) error {
	path, err := syscall.UTF16FromString(dllPath)
	if err != nil {
		return err
	}
	size := uintptr(len(path) * 2)
	remote, _, allocErr := procVirtualAllocEx.Call(uintptr(process), 0, size, memCommit|memReserve, pageReadWrite)
	if remote == 0 {
		return fmt.Errorf("VirtualAllocEx: %w", allocErr)
	}
	defer procVirtualFreeEx.Call(uintptr(process), remote, 0, 0x8000)
	var written uintptr
	result, _, writeErr := procWriteProcessMemory.Call(uintptr(process), remote, uintptr(unsafe.Pointer(&path[0])), size, uintptr(unsafe.Pointer(&written)))
	if result == 0 || written != size {
		return fmt.Errorf("WriteProcessMemory: written=%d expected=%d: %w", written, size, writeErr)
	}
	if err := procLoadLibraryW.Find(); err != nil {
		return err
	}
	loadLibrary := procLoadLibraryW.Addr()
	thread, _, threadErr := procCreateRemoteThread.Call(uintptr(process), 0, 0, loadLibrary, remote, 0, 0)
	if thread == 0 {
		return fmt.Errorf("CreateRemoteThread: %w", threadErr)
	}
	defer syscall.CloseHandle(syscall.Handle(thread))
	wait, waitErr := syscall.WaitForSingleObject(syscall.Handle(thread), 15000)
	if waitErr != nil || wait != waitObject0 {
		return fmt.Errorf("wait for LoadLibraryW: result=%d error=%v", wait, waitErr)
	}
	var exitCode uint32
	result, _, exitErr := procGetExitCodeThread.Call(thread, uintptr(unsafe.Pointer(&exitCode)))
	if result == 0 {
		return exitErr
	}
	if exitCode == 0 {
		return fmt.Errorf("LoadLibraryW returned NULL")
	}
	return nil
}

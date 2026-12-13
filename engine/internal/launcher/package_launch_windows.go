//go:build windows

package launcher

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"codex-proxy-launcher/internal/discovery"
	settings "codex-proxy-launcher/internal/options"
)

const envPackageLaunchID = "CPL_PACKAGE_LAUNCH_ID"
const packageStartupTimeout = 45 * time.Second
const packageActivationTimeout = 50 * time.Second

type packageLauncher struct {
	apps                 *discovery.Resolver
	targetRunning        func(string) (bool, uint32, error)
	helperExecutable     func() (string, error)
	activatedPackageName func(uint32) (string, error)
	startupConfirmed     func(packageDebugResult)
	timezoneCommand      func([]string, string) ([]string, int, error)
}

func newPackageLauncher(apps *discovery.Resolver) *packageLauncher {
	return &packageLauncher{apps: apps, targetRunning: existingProcessByPath, helperExecutable: os.Executable, activatedPackageName: windowsProcessPackageName, startupConfirmed: func(packageDebugResult) {}, timezoneCommand: packageTimezoneCommand}
}

var packageEnvironmentKeys = []string{
	"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "TZ", "LANG", "LC_ALL", "LANGUAGE",
	settings.EnvSpoofTimezone, settings.EnvSpoofWindowsTZ, settings.EnvSpoofTerritory, settings.EnvSpoofLanguage,
	settings.EnvSpoofDLL, settings.EnvStrictChildInjection,
	settings.EnvHookDLLX64, settings.EnvHookDLLX86, settings.EnvInjectorX64, settings.EnvInjectorX86,
	settings.EnvProxyMode, settings.EnvRelayPort, settings.EnvControlPipe, settings.EnvSessionID,
	settings.EnvRemoteDNS, settings.EnvBlockUDP, settings.EnvBlockIPv6, settings.EnvFakeIPNet, settings.EnvFakeIPMask,
}

var (
	procCreateMutexW = kernel32.NewProc("CreateMutexW")
	procReleaseMutex = kernel32.NewProc("ReleaseMutex")
)

type packageDebugRequest struct {
	Command     []string
	Target      string
	Package     string
	ResultPath  string
	Environment []string
	LaunchID    string
	DebugPort   int
}

type packageDebugResult struct {
	PID              uint32
	Phase            string
	Error            string
	TimezoneVerified bool
}

// Only launcher-owned values cross the activation broker, never the whole user environment.
func packageEnvironment(env []string) []string {
	values := map[string]string{}
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			values[strings.ToUpper(key)] = value
		}
	}
	result := make([]string, 0, len(packageEnvironmentKeys))
	for _, key := range packageEnvironmentKeys {
		result = append(result, key+"="+values[key])
	}
	sort.Strings(result)
	return result
}

func packageEnvironmentBlock(env []string) ([]uint16, error) {
	for _, entry := range env {
		if strings.ContainsRune(entry, 0) {
			return nil, fmt.Errorf("package environment contains NUL")
		}
	}
	if len(env) == 0 {
		return []uint16{0, 0}, nil
	}
	return utf16.Encode([]rune(strings.Join(env, "\x00") + "\x00\x00")), nil
}

func (p *packageLauncher) Launch(appID string, command, env []string, wait bool) error {
	return p.launch(appID, command, env, wait, true)
}

func (p *packageLauncher) launch(appID string, command, env []string, wait, pageTimezone bool) error {
	// Windows mutex ownership belongs to an OS thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if len(command) == 0 {
		return fmt.Errorf("empty packaged command")
	}
	target, err := filepath.Abs(command[0])
	if err != nil {
		return err
	}
	packageName, err := discovery.PackageFullNameForExecutable(target)
	if err != nil {
		return err
	}
	if err := p.apps.RequireRegisteredPackage(packageName); err != nil {
		return err
	}
	mutexName, err := syscall.UTF16PtrFromString(`Local\CodexProxyLauncher.` + packageName)
	if err != nil {
		return err
	}
	mutex, _, err := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(mutexName)))
	if mutex == 0 {
		return fmt.Errorf("create package launch mutex: %w", err)
	}
	defer syscall.CloseHandle(syscall.Handle(mutex))
	lockResult, err := syscall.WaitForSingleObject(syscall.Handle(mutex), 0)
	if err != nil {
		return err
	}
	if lockResult != waitObject0 && lockResult != 0x80 {
		return fmt.Errorf("another launcher is activating this package")
	}
	defer procReleaseMutex.Call(mutex)
	if running, pid, err := p.targetRunning(target); err != nil {
		return err
	} else if running {
		return fmt.Errorf("%w (pid %d); close it completely before applying proxy environment or spoofing", errTargetAlreadyRunning, pid)
	}
	self, err := p.helperExecutable()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "cpl-package-")
	if err != nil {
		return err
	}
	requestPath := filepath.Join(dir, "request.json")
	resultPath := filepath.Join(dir, "result.json")
	defer func() { _ = os.Remove(resultPath); _ = os.Remove(requestPath); _ = os.Remove(dir) }()
	request := packageDebugRequest{Command: command, Target: target, Package: packageName, ResultPath: resultPath, Environment: packageEnvironment(env), LaunchID: filepath.Base(dir)}
	request.Environment = settings.SetValue(request.Environment, settings.EnvSpoofDLL, "")
	request.Environment = append(request.Environment, envPackageLaunchID+"="+request.LaunchID)
	if pageTimezone {
		request.Command, request.DebugPort, err = p.timezoneCommand(request.Command, settings.EnvironMap(request.Environment)[settings.EnvSpoofTimezone])
		if err != nil {
			return err
		}
	}
	if _, err := packageEnvironmentBlock(request.Environment); err != nil {
		return err
	}
	data, err := json.Marshal(request)
	if err != nil {
		return err
	}
	if err := os.WriteFile(requestPath, data, 0o600); err != nil {
		return err
	}
	return p.launchViaWindowsAPI(appID, self, requestPath, request, wait)
}

func readPackageDebugResult(path string) (packageDebugResult, error) {
	var result packageDebugResult
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &result)
	}
	return result, err
}

func writePackageDebugResult(path string, result packageDebugResult) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func runPackageHelper(args []string) (bool, error) { return runPackageContext(args) }

func verifyPackageDebugTarget(process syscall.Handle, pid uint32, request packageDebugRequest) error {
	packageName, err := windowsProcessPackageName(pid)
	if err != nil {
		return err
	}
	if packageName != request.Package {
		return fmt.Errorf("debugger target package does not match request")
	}
	buffer := make([]uint16, maxPathChars)
	length := uint32(len(buffer))
	ok, _, err := procQueryFullProcessImageNameW.Call(uintptr(process), 0, uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&length)))
	if ok == 0 {
		return err
	}
	if !settings.SamePath(syscall.UTF16ToString(buffer[:length]), request.Target) {
		return fmt.Errorf("debugger target executable does not match request")
	}
	if err := requireAMD64Process(process); err != nil {
		return err
	}
	return nil
}

// Cleanup only a process carrying this launch's private marker; never an existing session.
func terminateOwnedPackageTarget(request packageDebugRequest) {
	running, pid, err := existingProcessByPath(request.Target)
	if err != nil || !running {
		return
	}
	process, err := syscall.OpenProcess(0x0001|processQueryLimitedInfo|processVMRead, false, pid)
	if err != nil {
		return
	}
	defer syscall.CloseHandle(process)
	values, err := remoteProcessEnvironment(process)
	if err != nil || values[envPackageLaunchID] != request.LaunchID {
		return
	}
	name, err := windowsProcessPackageName(pid)
	if err == nil && name == request.Package {
		_ = syscall.TerminateProcess(process, 1)
		logDebug("failed package launch terminated owned pid=%d", pid)
	}
}

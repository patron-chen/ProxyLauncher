//go:build windows

package daemon

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"codex-proxy-launcher/internal/discovery"
	"codex-proxy-launcher/internal/launcher"
	settings "codex-proxy-launcher/internal/options"
)

const (
	th32csSnapProcess       = 0x00000002
	processTerminate        = 0x0001
	processCreateThread     = 0x0002
	processVMOperation      = 0x0008
	processVMRead           = 0x0010
	processVMWrite          = 0x0020
	processQueryLimitedInfo = 0x1000
	processSynchronize      = 0x00100000
	createSuspended         = 0x00000004
	detachedProcess         = 0x00000008
	createNoWindow          = 0x08000000
	imageFileMachineUnknown = 0
	imageFileMachineI386    = 0x014c
	imageFileMachineAMD64   = 0x8664
)

type processEntry32W struct {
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

var (
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	procCreateToolhelp32Snapshot   = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW            = kernel32.NewProc("Process32FirstW")
	procProcess32NextW             = kernel32.NewProc("Process32NextW")
	procQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")
	procIsWow64Process2            = kernel32.NewProc("IsWow64Process2")
)

// SystemProcess 描述当前系统正在运行的进程条目，用于热接管列表与冲突检测。
type SystemProcess struct {
	PID       uint32 `json:"pid"`
	ParentPID uint32 `json:"parentPid"`
	Name      string `json:"name"`
	ImagePath string `json:"imagePath"`
	Arch      string `json:"arch"`
	Managed   bool   `json:"managed"`
}

func (m *SessionManager) watchProcessExit(sessionID string, pid uint32) {
	handle, err := syscall.OpenProcess(processSynchronize, false, pid)
	if err != nil {
		m.UnregisterProcess(sessionID, pid)
		return
	}
	defer syscall.CloseHandle(handle)
	_, _ = syscall.WaitForSingleObject(handle, syscall.INFINITE)
	m.UnregisterProcess(sessionID, pid)
}

func waitForParentExit(parentPID uint32, onExit func()) {
	if parentPID == 0 {
		return
	}
	handle, err := syscall.OpenProcess(processSynchronize, false, parentPID)
	if err != nil {
		onExit()
		return
	}
	defer syscall.CloseHandle(handle)
	_, _ = syscall.WaitForSingleObject(handle, syscall.INFINITE)
	onExit()
}

func queryProcessImageAndArch(pid uint32) (string, string) {
	handle, err := syscall.OpenProcess(processQueryLimitedInfo, false, pid)
	if err != nil {
		return "", ""
	}
	defer syscall.CloseHandle(handle)

	var imagePath string
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if ok, _, _ := procQueryFullProcessImageNameW.Call(uintptr(handle), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size))); ok != 0 {
		imagePath = syscall.UTF16ToString(buf[:size])
	}

	arch := "unknown"
	var procMachine, nativeMachine uint16
	if ok, _, _ := procIsWow64Process2.Call(uintptr(handle), uintptr(unsafe.Pointer(&procMachine)), uintptr(unsafe.Pointer(&nativeMachine))); ok != 0 {
		if procMachine == imageFileMachineI386 {
			arch = "x86"
		} else if procMachine == imageFileMachineUnknown && nativeMachine == imageFileMachineAMD64 {
			arch = "x64"
		}
	}
	return imagePath, arch
}

// ListSystemProcesses 枚举当前桌面可见的本机运行进程。
func ListSystemProcesses(manager *SessionManager) ([]SystemProcess, error) {
	snap, _, err := procCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if snap == uintptr(syscall.InvalidHandle) {
		return nil, err
	}
	defer syscall.CloseHandle(syscall.Handle(snap))

	selfPID := uint32(os.Getpid())
	entry := processEntry32W{Size: uint32(unsafe.Sizeof(processEntry32W{}))}
	ok, _, _ := procProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	result := make([]SystemProcess, 0, 128)
	for ok != 0 {
		if entry.ProcessID > 4 && entry.ProcessID != selfPID {
			imagePath, arch := queryProcessImageAndArch(entry.ProcessID)
			if imagePath != "" {
				result = append(result, SystemProcess{
					PID:       entry.ProcessID,
					ParentPID: entry.ParentProcessID,
					Name:      syscall.UTF16ToString(entry.ExeFile[:]),
					ImagePath: imagePath,
					Arch:      arch,
					Managed:   manager != nil && manager.IsPIDManaged(entry.ProcessID),
				})
			}
		}
		ok, _, _ = procProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	}

	sort.Slice(result, func(i, j int) bool {
		if result[i].Managed != result[j].Managed {
			return result[i].Managed
		}
		li := strings.ToLower(result[i].Name)
		lj := strings.ToLower(result[j].Name)
		if li != lj {
			return li < lj
		}
		return result[i].PID < result[j].PID
	})
	return result, nil
}

// FindRunningByPath 查找与给定可执行文件路径匹配的所有运行中进程（包含后台常驻进程）。
func FindRunningByPath(executable string) ([]SystemProcess, error) {
	all, err := ListSystemProcesses(nil)
	if err != nil {
		return nil, err
	}
	cleanTarget := strings.ToLower(filepath.Clean(executable))
	matched := make([]SystemProcess, 0)
	for _, proc := range all {
		if strings.EqualFold(filepath.Clean(proc.ImagePath), cleanTarget) {
			matched = append(matched, proc)
		}
	}
	return matched, nil
}

// TerminatePIDs 强制结束指定 PID 集合（支持按路径结束整组进程树）。
func TerminatePIDs(pids []uint32) (int, error) {
	terminated := 0
	var lastErr error
	for _, pid := range pids {
		if pid <= 4 || pid == uint32(os.Getpid()) {
			continue
		}
		handle, err := syscall.OpenProcess(processTerminate, false, pid)
		if err != nil {
			lastErr = err
			continue
		}
		if err := syscall.TerminateProcess(handle, 1); err != nil {
			lastErr = err
		} else {
			terminated++
		}
		syscall.CloseHandle(handle)
	}
	return terminated, lastErr
}

// LaunchTransparentExecutable 启动新进程并同时注入时区/语言与透明代理配置。
func LaunchTransparentExecutable(
	cfg SessionConfig,
	session *Session,
	controlAddr string,
	controlToken string,
	relayPort uint16,
	manager *SessionManager,
) (uint32, error) {
	target, err := filepath.Abs(cfg.Executable)
	if err != nil {
		return 0, err
	}
	if !discovery.FileExists(target) {
		return 0, fmt.Errorf("找不到可执行文件：%s", target)
	}

	assets, err := launcher.ResolveHookAssets()
	if err != nil {
		return 0, err
	}

	opts := settings.Defaults("")
	opts.Proxy = "" // 透明代理模式下不向应用注入软代理变量，避免应用双重代理冲突
	opts.Timezone = cfg.Timezone
	opts.Language = cfg.Language
	opts.StrictChildInjection = cfg.StrictChildInjection
	if err := settings.Prepare(&opts); err != nil {
		return 0, fmt.Errorf("时区或语言无效：%w", err)
	}

	env := settings.Environment(opts, os.Environ())
	env = launcher.ApplyHookAssetsEnv(env, assets)
	env = settings.SetValue(env, "CPL_MANAGED_LAUNCH", "1")
	env = settings.SetValue(env, settings.EnvProxyMode, "transparent")
	env = settings.SetValue(env, settings.EnvRelayPort, strconv.Itoa(int(relayPort)))
	env = settings.SetValue(env, settings.EnvControlPipe, controlAddr+"|"+controlToken)
	env = settings.SetValue(env, settings.EnvSessionID, session.ID)
	env = settings.SetValue(env, settings.EnvRemoteDNS, boolToFlag(cfg.RemoteDnsFakeIP))
	env = settings.SetValue(env, settings.EnvBlockUDP, boolToFlag(cfg.BlockUDP))
	env = settings.SetValue(env, settings.EnvBlockIPv6, boolToFlag(cfg.BlockIPv6))
	env = settings.SetValue(env, settings.EnvFakeIPNet, strconv.FormatUint(uint64(session.FakeIP.Network()), 10))
	env = settings.SetValue(env, settings.EnvFakeIPMask, strconv.FormatUint(uint64(session.FakeIP.Mask()), 10))

	command := append([]string{target}, cfg.Arguments...)
	if cfg.Chromium && cfg.Language != "" {
		command, err = settings.AppendChromiumLanguageArgument(command, cfg.Language)
		if err != nil {
			return 0, err
		}
	}

	// 商店应用沿用 MSIX 激活路径，透明代理环境变量已一并透传并在挂起调试器阶段注入
	if cfg.PackageAppID != "" {
		if err := launcher.LaunchPackagedWithEnv(cfg.PackageAppID, command, env, cfg.Chromium); err != nil {
			return 0, err
		}
		return 0, nil
	}

	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir = filepath.Dir(target)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createSuspended | detachedProcess | createNoWindow,
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}

	pid := uint32(cmd.Process.Pid)
	failed := true
	defer func() {
		if failed {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	}()

	procHandle, err := syscall.OpenProcess(processCreateThread|processQueryLimitedInfo|processVMOperation|processVMWrite|processVMRead, false, pid)
	if err != nil {
		return 0, fmt.Errorf("open suspended target process: %w", err)
	}
	defer syscall.CloseHandle(procHandle)

	if _, err := launcher.InjectProcessByArch(pid, procHandle, assets); err != nil {
		return 0, fmt.Errorf("inject transparent hook: %w", err)
	}
	if err := launcher.ResumePrimaryThread(pid); err != nil {
		return 0, err
	}
	failed = false

	imagePath, arch := queryProcessImageAndArch(pid)
	manager.RegisterProcess(session.ID, pid, uint32(os.Getpid()), arch, imagePath)
	manager.EmitLog("info", "daemon", pid, session.ID,
		fmt.Sprintf("launched %s (%s) in transparent mode via %s", filepath.Base(target), arch, displayProxy(cfg.Proxy)))
	return pid, nil
}

// HotAttachProcess 对已运行进程执行透明代理热接管（仅影响新建 TCP 连接，不修改已初始化的时区/语言）。
func HotAttachProcess(
	pid uint32,
	cfg SessionConfig,
	session *Session,
	controlAddr string,
	controlToken string,
	relayPort uint16,
	manager *SessionManager,
) error {
	assets, err := launcher.ResolveHookAssets()
	if err != nil {
		return err
	}
	// 传给 AttachTransparentProxyW 的紧凑配置字符串：
	// relayPort|controlAddr|token|sessionId|remoteDns|blockUdp|blockIpv6|fakeNet|fakeMask|dllX64|dllX86|injX64|injX86
	attachArg := strings.Join([]string{
		strconv.Itoa(int(relayPort)),
		controlAddr,
		controlToken,
		session.ID,
		boolToFlag(cfg.RemoteDnsFakeIP),
		boolToFlag(cfg.BlockUDP),
		boolToFlag(cfg.BlockIPv6),
		strconv.FormatUint(uint64(session.FakeIP.Network()), 10),
		strconv.FormatUint(uint64(session.FakeIP.Mask()), 10),
		assets.DllX64,
		assets.DllX86,
		assets.InjectorX64,
		assets.InjectorX86,
	}, "|")

	if err := launcher.AttachTransparentProxyProcess(pid, assets, attachArg); err != nil {
		return err
	}
	imagePath, arch := queryProcessImageAndArch(pid)
	manager.RegisterProcess(session.ID, pid, 0, arch, imagePath)
	manager.EmitLog("info", "daemon", pid, session.ID,
		fmt.Sprintf("hot-attached pid=%d (%s, %s) via %s", pid, filepath.Base(imagePath), arch, displayProxy(cfg.Proxy)))
	return nil
}

func boolToFlag(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

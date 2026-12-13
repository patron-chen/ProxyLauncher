//go:build windows

package guard

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	// 出站阻断规则排除 127.0.0.1 与 ::1，确保应用只能连接本机透明代理中继，杜绝公网直连泄漏
	nonLoopbackRemoteIP = "0.0.0.0-126.255.255.255,128.0.0.0-255.255.255.255,::/128,::2-ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff"

	seeMaskNoCloseProcess = 0x00000040
	swHide                = 0
	createNoWindow        = 0x08000000
)

type shellExecuteInfoW struct {
	Size         uint32
	Mask         uint32
	Hwnd         uintptr
	Verb         *uint16
	File         *uint16
	Parameters   *uint16
	Directory    *uint16
	Show         int32
	InstApp      uintptr
	IDList       uintptr
	Class        *uint16
	HkeyClass    uintptr
	HotKey       uint32
	IconOrMon    uintptr
	Process      syscall.Handle
}

var (
	shell32             = syscall.NewLazyDLL("shell32.dll")
	procShellExecuteExW = shell32.NewProc("ShellExecuteExW")
	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	procGetExitCodeProc = kernel32.NewProc("GetExitCodeProcess")
)

// QueryActiveRuleNames 只读查询当前系统中已生效的 ProxyLauncherGui.DirectGuard.* 防火墙规则名集合。
func QueryActiveRuleNames() (map[string]bool, error) {
	psScript := fmt.Sprintf(
		"Get-NetFirewallRule -DisplayName '%s*' -ErrorAction SilentlyContinue | Select-Object -ExpandProperty DisplayName",
		RuleNamePrefix,
	)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", psScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("query firewall rules: %w", err)
	}
	active := map[string]bool{}
	for _, line := range strings.Split(string(output), "\n") {
		name := strings.TrimSpace(line)
		if strings.HasPrefix(name, RuleNamePrefix) {
			active[name] = true
		}
	}
	return active, nil
}

// ApplyGuardPlanFile 在 UAC 提权后的 --guard-apply 子进程中执行规则增量同步（增删仅限本应用前缀）。
func ApplyGuardPlanFile(planPath string) error {
	data, err := os.ReadFile(planPath)
	if err != nil {
		return fmt.Errorf("read guard plan: %w", err)
	}
	var plan GuardApplyPlan
	if err := json.Unmarshal(data, &plan); err != nil {
		return fmt.Errorf("parse guard plan: %w", err)
	}

	desired := map[string]string{}
	if plan.Enabled {
		for _, path := range plan.BlockPaths {
			clean := filepath.Clean(path)
			desired[RuleNameForPath(clean)] = clean
		}
	}

	active, err := QueryActiveRuleNames()
	if err != nil {
		active = map[string]bool{}
	}

	// 删除不再需要的旧规则
	for name := range active {
		if _, keep := desired[name]; !keep {
			if err := runNetsh("advfirewall", "firewall", "delete", "rule", "name="+name); err != nil {
				return fmt.Errorf("delete stale rule %s: %w", name, err)
			}
		}
	}

	// 添加缺失的新规则
	for name, programPath := range desired {
		if active[name] {
			continue
		}
		err := runNetsh(
			"advfirewall", "firewall", "add", "rule",
			"name="+name,
			"dir=out",
			"action=block",
			"program="+programPath,
			"remoteip="+nonLoopbackRemoteIP,
			"enable=yes",
			"profile=any",
			"description=ProxyLauncherGui DirectGuard outbound block (allows loopback only)",
		)
		if err != nil {
			return fmt.Errorf("add rule %s (%s): %w", name, programPath, err)
		}
	}
	return nil
}

func runNetsh(args ...string) error {
	cmd := exec.Command("netsh.exe", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("%w: %s %s", err, strings.TrimSpace(string(out)), strings.TrimSpace(stderr.String()))
	}
	return nil
}

// LaunchElevatedGuardApply 在普通用户权限下按需请求 UAC 拉起 --guard-apply 执行防火墙写入。
func LaunchElevatedGuardApply(plan GuardApplyPlan) error {
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	tempFile, err := os.CreateTemp("", "cpl-guard-plan-*.json")
	if err != nil {
		return err
	}
	planPath := tempFile.Name()
	defer os.Remove(planPath)

	encoded, err := json.Marshal(plan)
	if err != nil {
		tempFile.Close()
		return err
	}
	if _, err := tempFile.Write(encoded); err != nil {
		tempFile.Close()
		return err
	}
	if err := tempFile.Close(); err != nil {
		return err
	}

	verbPtr, _ := syscall.UTF16PtrFromString("runas")
	filePtr, _ := syscall.UTF16PtrFromString(exePath)
	paramsPtr, _ := syscall.UTF16PtrFromString(fmt.Sprintf(`--guard-apply "%s"`, planPath))

	sei := shellExecuteInfoW{
		Size:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		Mask:       seeMaskNoCloseProcess,
		Verb:       verbPtr,
		File:       filePtr,
		Parameters: paramsPtr,
		Show:       swHide,
	}

	ok, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if ok == 0 {
		if errors.Is(callErr, syscall.Errno(1223)) { // ERROR_CANCELLED
			return fmt.Errorf("已取消管理员授权，防直连规则尚未应用")
		}
		return fmt.Errorf("请求 UAC 授权失败: %w", callErr)
	}
	if sei.Process == 0 {
		return fmt.Errorf("未获取到提权辅助进程句柄")
	}
	defer syscall.CloseHandle(sei.Process)

	_, _ = syscall.WaitForSingleObject(sei.Process, syscall.INFINITE)
	var exitCode uint32
	_, _, _ = procGetExitCodeProc.Call(uintptr(sei.Process), uintptr(unsafe.Pointer(&exitCode)))
	if exitCode != 0 {
		return fmt.Errorf("防火墙规则应用失败（退出码 %d）", exitCode)
	}
	return nil
}

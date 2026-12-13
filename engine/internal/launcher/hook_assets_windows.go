//go:build windows

package launcher

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"

	"codex-proxy-launcher/internal/discovery"
	settings "codex-proxy-launcher/internal/options"
)

// HookAssets 聚合双架构 Hook DLL 与原生轻量注入器路径。
type HookAssets struct {
	DllX64      string
	DllX86      string
	InjectorX64 string
	InjectorX86 string
}

// ResolveHookAssets 定位 x64/x86 Hook DLL 与原生注入器，并自动为 DLL 目录授予 AppContainer 访问权限。
func ResolveHookAssets() (HookAssets, error) {
	dirs := candidateAssetDirs()
	assets := HookAssets{
		DllX64:      findAssetFile(dirs, "proxy-hook-x64.dll", "locale-spoof-x64.dll"),
		DllX86:      findAssetFile(dirs, "proxy-hook-x86.dll"),
		InjectorX64: findAssetFile(dirs, "proxy-injector-x64.exe"),
		InjectorX86: findAssetFile(dirs, "proxy-injector-x86.exe"),
	}
	if assets.DllX64 == "" {
		extracted, err := extractEmbeddedSpoofDLL()
		if err != nil {
			return assets, fmt.Errorf("resolve x64 hook DLL: %w", err)
		}
		assets.DllX64 = extracted
	}
	// 幂等授予 AppContainer 读取/执行 ACL，避免沙箱子进程与商店应用 LoadLibraryW 失败
	granted := map[string]bool{}
	for _, file := range []string{assets.DllX64, assets.DllX86} {
		if file == "" {
			continue
		}
		dir := filepath.Dir(file)
		if granted[dir] {
			continue
		}
		granted[dir] = true
		if err := EnsureAppContainerAccess(dir); err != nil {
			logDebug("EnsureAppContainerAccess(%q) warning: %v", dir, err)
		}
	}
	return assets, nil
}

func ApplyHookAssetsEnv(env []string, assets HookAssets) []string {
	if assets.DllX64 != "" {
		env = settings.SetValue(env, settings.EnvSpoofDLL, assets.DllX64)
		env = settings.SetValue(env, settings.EnvHookDLLX64, assets.DllX64)
	}
	if assets.DllX86 != "" {
		env = settings.SetValue(env, settings.EnvHookDLLX86, assets.DllX86)
	}
	if assets.InjectorX64 != "" {
		env = settings.SetValue(env, settings.EnvInjectorX64, assets.InjectorX64)
	}
	if assets.InjectorX86 != "" {
		env = settings.SetValue(env, settings.EnvInjectorX86, assets.InjectorX86)
	}
	return env
}

// InjectProcessByArch 根据目标进程位数执行 x64 同架构或 x86 跨架构注入。
func InjectProcessByArch(pid uint32, process syscall.Handle, assets HookAssets) (targetArch, error) {
	arch, err := detectProcessArch(process)
	if err != nil {
		return arch, err
	}
	switch arch {
	case targetArchAMD64:
		if assets.DllX64 == "" {
			return arch, fmt.Errorf("missing proxy-hook-x64.dll")
		}
		return arch, injectLibrary(process, assets.DllX64)
	case targetArchX86:
		if assets.DllX86 == "" || assets.InjectorX86 == "" {
			return arch, fmt.Errorf("missing x86 hook assets (dll=%q injector=%q)", assets.DllX86, assets.InjectorX86)
		}
		return arch, RunNativeInjector(assets.InjectorX86, pid, assets.DllX86, "", "")
	default:
		return arch, &unsupportedTargetArchitectureError{}
	}
}

// RunNativeInjector 调用对应架构的轻量注入器执行 LoadLibraryW 及可选导出函数调用。
func RunNativeInjector(injectorPath string, pid uint32, dllPath, exportName, exportArg string) error {
	args := []string{"--pid", strconv.FormatUint(uint64(pid), 10), "--dll", dllPath}
	if exportName != "" {
		args = append(args, "--export", exportName)
		if exportArg != "" {
			args = append(args, "--arg", exportArg)
		}
	}
	cmd := exec.Command(injectorPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("injector %s failed for pid %d: %w (%s)", filepath.Base(injectorPath), pid, err, string(output))
	}
	return nil
}

// AttachTransparentProxyProcess 对已运行进程按架构执行透明代理热接管。
func AttachTransparentProxyProcess(pid uint32, assets HookAssets, attachArg string) error {
	handle, err := syscall.OpenProcess(processQueryLimitedInfo, false, pid)
	if err != nil {
		return fmt.Errorf("open target process %d: %w", pid, err)
	}
	arch, archErr := detectProcessArch(handle)
	syscall.CloseHandle(handle)
	if archErr != nil {
		return archErr
	}
	switch arch {
	case targetArchAMD64:
		if assets.InjectorX64 == "" || assets.DllX64 == "" {
			return fmt.Errorf("missing x64 injector or hook DLL")
		}
		return RunNativeInjector(assets.InjectorX64, pid, assets.DllX64, "AttachTransparentProxyW", attachArg)
	case targetArchX86:
		if assets.InjectorX86 == "" || assets.DllX86 == "" {
			return fmt.Errorf("missing x86 injector or hook DLL")
		}
		return RunNativeInjector(assets.InjectorX86, pid, assets.DllX86, "AttachTransparentProxyW", attachArg)
	default:
		return &unsupportedTargetArchitectureError{}
	}
}

func candidateAssetDirs() []string {
	dirs := []string{}
	add := func(dir string) {
		if dir == "" {
			return
		}
		abs, err := filepath.Abs(dir)
		if err == nil {
			dir = abs
		}
		for _, existing := range dirs {
			if settings.SamePath(existing, dir) {
				return
			}
		}
		dirs = append(dirs, dir)
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		add(exeDir)
		add(filepath.Join(exeDir, "engine"))
	}
	if cwd, err := os.Getwd(); err == nil {
		add(cwd)
		add(filepath.Join(cwd, "engine"))
	}
	return dirs
}

func findAssetFile(dirs []string, names ...string) string {
	for _, dir := range dirs {
		for _, name := range names {
			candidate := filepath.Join(dir, name)
			if discovery.FileExists(candidate) {
				return candidate
			}
		}
	}
	return ""
}

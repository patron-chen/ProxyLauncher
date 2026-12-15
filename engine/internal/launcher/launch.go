package launcher

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"codex-proxy-launcher/internal/discovery"
	settings "codex-proxy-launcher/internal/options"
)

func (r *runner) launch(options settings.Options) error {
	appDir, ok := r.apps.ResolveDir(options.App, options.AppPath)
	if !ok {
		return fmt.Errorf("%s App directory not found", discovery.DisplayName(options.App))
	}
	logDebug("resolved appDir=%q", appDir)
	env := settings.Environment(options, os.Environ())

	command := buildLaunchCommand(options.App, appDir, options.Args)
	if len(command) == 0 {
		return fmt.Errorf("%s command is empty", discovery.DisplayName(options.App))
	}
	command = appendProxyServerArgument(command, options.Proxy)
	command, err := settings.AppendLanguageArgument(command, options.App, options.Language)
	if err != nil {
		return err
	}
	logDebug("command=%q", command)
	// Direct CreateProcess loses package identity even for accessible packaged files.
	if shouldActivatePackagedApp(appDir, command) {
		appUserModelID, err := discovery.PackageLaunchID(appDir, command[0])
		if err != nil {
			return err
		}
		logDebug("starting packaged app with explicit environment appUserModelID=%q wait=%t timezoneEmulation=%t", appUserModelID, !options.Detach, options.Timezone != "")
		return r.activatePackage(appUserModelID, command, env, !options.Detach)
	}
	return launchExecutable(options, command, env, resolveSpoofDLLPath)
}

func launchExecutable(options settings.Options, command, env []string, resolveDLL func() (string, error)) error {
	if spoofEnabled(options) {
		if len(command) == 0 || !discovery.FileExists(command[0]) {
			return fmt.Errorf("timezone/language spoofing requires an existing executable: %q", command[0])
		}
		dllPath, err := resolveDLL()
		if err != nil {
			return err
		}
		env = settings.SetValue(env, settings.EnvSpoofDLL, dllPath)
		return launchAppInjected(command, env, options.Detach, dllPath)
	}
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Env = env
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if options.Detach {
		if absTarget, absErr := filepath.Abs(command[0]); absErr == nil {
			cmd.Dir = filepath.Dir(absTarget)
		}
		cmd.Stdout = nil
		cmd.Stderr = nil
		cmd.Stdin = nil
		cmd.SysProcAttr = detachedSysProcAttr()
		if err := cmd.Start(); err != nil {
			return err
		}
		logDebug("process started pid=%d", cmd.Process.Pid)
		return nil
	}
	err := cmd.Run()
	if err == nil {
		logDebug("process exited")
	}
	return err
}

func spoofEnabled(options settings.Options) bool {
	return options.Timezone != "" || options.Language != ""
}

func resolveSpoofDLLPath() (string, error) {
	candidates := []string{}
	if executable, err := os.Executable(); err == nil {
		dir := filepath.Dir(executable)
		candidates = append(candidates,
			filepath.Join(dir, "proxy-hook-x64.dll"),
			filepath.Join(dir, "locale-spoof-x64.dll"),
		)
	}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(cwd, "proxy-hook-x64.dll"),
			filepath.Join(cwd, "locale-spoof-x64.dll"),
		)
	}
	for _, candidate := range candidates {
		if discovery.FileExists(candidate) {
			absolute, err := filepath.Abs(candidate)
			if err == nil {
				return absolute, nil
			}
			return candidate, nil
		}
	}
	extracted, err := extractEmbeddedSpoofDLL()
	if err != nil {
		return "", fmt.Errorf("proxy-hook-x64.dll not found and embedded DLL extraction failed: %w", err)
	}
	logDebug("extracted embedded hook DLL=%q", extracted)
	return extracted, nil
}

func appendProxyServerArgument(command []string, proxy string) []string {
	proxy = settings.NormalizeProxyURL(proxy)
	if proxy == "" || hasProxyServerArgument(command) {
		return command
	}
	return append(command, "--proxy-server="+proxy)
}

func hasProxyServerArgument(command []string) bool {
	for _, arg := range command[1:] {
		if arg == "--proxy-server" || strings.HasPrefix(arg, "--proxy-server=") {
			return true
		}
	}
	return false
}

func shouldActivatePackagedApp(appDir string, command []string) bool {
	return runtime.GOOS == "windows" &&
		strings.Contains(strings.ToLower(strings.ReplaceAll(appDir, "\\", "/")), "/windowsapps/") &&
		discovery.PackageUserModelID(appDir) != "" &&
		len(command) > 0
}

func buildLaunchCommand(app string, appDir string, args []string) []string {
	if runtime.GOOS == "darwin" && strings.EqualFold(filepath.Ext(appDir), ".app") {
		command := []string{"open", "-W", "-a", appDir}
		if len(args) > 0 {
			command = append(command, "--args")
			command = append(command, args...)
		}
		return command
	}
	command := []string{discovery.Executable(app, appDir)}
	command = append(command, args...)
	return command
}

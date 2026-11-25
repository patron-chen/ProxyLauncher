//go:build windows

package launcher

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"unicode/utf16"

	"codex-proxy-launcher/internal/discovery"
	settings "codex-proxy-launcher/internal/options"
)

func TestPackageLaunchRejectsUnregisteredExplicitPathBeforeActivation(t *testing.T) {
	p := newPackageLauncher(discovery.NewResolver(nil))
	expected := "OpenAI.Codex_26.928.4866.0_x64__testpublisher"
	actual := "OpenAI.Codex_26.928.3736.0_x64__testpublisher"
	p.apps.RegisteredPackageNames = func(family string) ([]string, error) {
		if family != "OpenAI.Codex_testpublisher" {
			t.Errorf("queried family %q", family)
		}
		return []string{actual}, nil
	}
	exe := filepath.Join(t.TempDir(), "WindowsApps", expected, "app", "ChatGPT.exe")
	err := p.Launch("OpenAI.Codex_testpublisher!App", []string{exe}, nil, false)
	if err == nil || !strings.Contains(err.Error(), "not registered") || !strings.Contains(err.Error(), expected) || !strings.Contains(err.Error(), actual) {
		t.Fatalf("expected registration mismatch before activation, got %v", err)
	}
	if err := p.apps.RequireRegisteredPackage(actual); err != nil {
		t.Fatalf("registered package rejected: %v", err)
	}
	failure := errors.New("registration unavailable")
	p.apps.RegisteredPackageNames = func(string) ([]string, error) { return nil, failure }
	if err := p.apps.RequireRegisteredPackage(expected); !errors.Is(err, failure) {
		t.Fatalf("registration failure lost: %v", err)
	}
}

func TestMain(m *testing.M) {
	if handled, err := runPackageHelper(os.Args[1:]); handled {
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestPackageLaunchReportsRunningTargetBeforeActivation(t *testing.T) {
	p := newPackageLauncher(discovery.NewResolver(nil))
	const packageName = "ProxyLauncherProbe_1.0.0.0_x64__testpublisher"
	p.apps.RegisteredPackageNames = func(string) ([]string, error) {
		return []string{packageName}, nil
	}
	exe := filepath.Join(t.TempDir(), "WindowsApps", packageName, "probe.exe")
	p.targetRunning = func(path string) (bool, uint32, error) {
		if path != exe {
			t.Fatalf("checked %q, want %q", path, exe)
		}
		return true, 2572, nil
	}
	p.helperExecutable = func() (string, error) {
		t.Fatal("requested an activation helper for a running target")
		return "", nil
	}

	err := p.Launch("ProxyLauncherProbe_testpublisher!App", []string{exe}, nil, false)
	if !errors.Is(err, errTargetAlreadyRunning) {
		t.Fatalf("expected a running-target error, got %v", err)
	}
	if reply := guiErrorResponse(err); reply.ErrorCode != "target_already_running" || !strings.Contains(reply.Error, "pid 2572") {
		t.Fatalf("unexpected GUI error response: %+v", reply)
	}
}

func TestPackageDebuggerIDsRejectAmbiguousTargets(t *testing.T) {
	pid, tid, err := parsePackageDebuggerIDs([]string{"-p", "123", "-tid", "456"})
	if err != nil || pid != 123 || tid != 456 {
		t.Fatalf("pid=%d tid=%d err=%v", pid, tid, err)
	}
	for _, args := range [][]string{nil, {"-p", "0", "-tid", "1"}, {"-p", "1"}, {"-p", "1", "-p", "2", "-tid", "3"}, {"-p", "1", "-tid", "abc"}, {"-p", "1", "-tid", "2", "-unknown", "3"}} {
		if _, _, err := parsePackageDebuggerIDs(args); err == nil {
			t.Fatalf("accepted %q", args)
		}
	}
}

func TestPackageEnvironmentIsExplicitAndDoesNotForwardUnrelatedValues(t *testing.T) {
	env := packageEnvironment([]string{"http_proxy=socks5://127.0.0.1:1080", "TZ=Asia/Hong_Kong", "SECRET_FOR_TEST=do-not-forward"})
	values := settings.EnvironMap(env)
	if values["HTTP_PROXY"] != "socks5://127.0.0.1:1080" || values["TZ"] != "Asia/Hong_Kong" {
		t.Fatal("configured environment lost")
	}
	if _, found := values["SECRET_FOR_TEST"]; found {
		t.Fatal("unrelated value forwarded")
	}
	if value, found := values["HTTPS_PROXY"]; !found || value != "" {
		t.Fatal("unset proxy must be cleared explicitly")
	}
	block, err := packageEnvironmentBlock(env)
	if err != nil {
		t.Fatal(err)
	}
	if block[len(block)-1] != 0 || block[len(block)-2] != 0 {
		t.Fatal("missing double NUL terminator")
	}
	if got := string(utf16.Decode(block[:len(block)-2])); got != strings.Join(env, "\x00") {
		t.Fatal("environment block corrupt")
	}
	if _, err := packageEnvironmentBlock([]string{"BAD=a\x00b"}); err == nil {
		t.Fatal("must reject embedded NUL")
	}
}

func TestRemoteEnvironmentReader(t *testing.T) {
	t.Setenv("CPL_ENVIRONMENT_TEST", "marker-日本語")
	process, err := syscall.OpenProcess(processQueryLimitedInfo|processVMRead, false, uint32(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(process)
	values, err := remoteProcessEnvironment(process)
	if err != nil {
		t.Fatal(err)
	}
	if values["CPL_ENVIRONMENT_TEST"] != "marker-日本語" {
		t.Fatal("remote environment reader lost Unicode value")
	}
}

func TestPackageDebugResultRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "result.json")
	want := packageDebugResult{PID: 123, Phase: "completed", TimezoneVerified: true}
	if err := writePackageDebugResult(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := readPackageDebugResult(path)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("result=%+v err=%v", got, err)
	}
}

// Opt-in: independent --help runner, or an isolated ChatGPT profile with owned-PID cleanup.
func TestInstalledPackageDebugLaunch(t *testing.T) {
	p := newPackageLauncher(discovery.NewResolver(nil))
	exe := os.Getenv("CPL_TEST_PACKAGE_EXECUTABLE")
	if exe == "" {
		t.Skip("set CPL_TEST_PACKAGE_EXECUTABLE to opt into installed package activation")
	}
	// Package debug settings affect the whole package; a separate profile is insufficient isolation.
	if running, pid, err := p.targetRunning(exe); err != nil {
		t.Fatal(err)
	} else if running {
		t.Skipf("target package is already running (pid %d); refusing activation/cleanup tests", pid)
	}
	options := settings.Defaults("")
	if value := os.Getenv("CPL_TEST_PACKAGE_TIMEZONE"); value != "" {
		options.Timezone = value
	}
	if value := os.Getenv("CPL_TEST_PACKAGE_LANGUAGE"); value != "" {
		options.Language = value
	}
	if value := os.Getenv("CPL_TEST_PACKAGE_HELPER"); value != "" {
		p.helperExecutable = func() (string, error) { return filepath.Abs(value) }
	}
	if err := settings.Prepare(&options); err != nil {
		t.Fatal(err)
	}
	env := settings.Environment(options, os.Environ())
	appID := "OpenAI.Codex_2p2nqsd0c76g0!CodexCoreCommandRunner"
	if value := os.Getenv("CPL_TEST_PACKAGE_APPID"); value != "" {
		appID = value
	}
	command := []string{exe, "--help"}
	if os.Getenv("CPL_TEST_ISOLATED_CHATGPT") == "1" {
		var debugPort int
		p.timezoneCommand = func(command []string, zone string) ([]string, int, error) {
			prepared, port, err := packageTimezoneCommand(command, zone)
			debugPort = port
			return prepared, port, err
		}
		profile := t.TempDir()
		command = []string{exe, "--user-data-dir=" + profile, "--proxy-server=" + options.Proxy, "--lang=" + options.Language}
		p.startupConfirmed = func(result packageDebugResult) {
			if !result.TimezoneVerified {
				t.Error("page timezone not verified")
			}
			t.Logf("package identity and environment verified; page timezone verified; pid=%d", result.PID)
			t.Cleanup(func() {
				process, err := syscall.OpenProcess(0x0001, false, result.PID)
				if err == nil {
					_ = syscall.TerminateProcess(process, 0)
					_ = syscall.CloseHandle(process)
				}
			})
			if !waitForVisiblePackageWindow(result.PID) {
				t.Error("isolated ChatGPT did not show an uncloaked main window")
			} else {
				t.Log("isolated ChatGPT main window visible without tray interaction")
			}
			verifyFuturePackageWindow(t, debugPort, options.Timezone, options.Language)
		}
	} else {
		env = settings.SetValue(env, settings.EnvSpoofTimezone, "")
	}
	if err := p.Launch(appID, command, env, false); err != nil {
		t.Fatal(err)
	}
}

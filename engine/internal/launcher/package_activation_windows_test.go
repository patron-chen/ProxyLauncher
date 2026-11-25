//go:build windows

package launcher

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"codex-proxy-launcher/internal/discovery"
)

func TestPackageStartupRejectsDifferentActivatedVersionWithoutTimeout(t *testing.T) {
	p := newPackageLauncher(discovery.NewResolver(nil))
	expected := "OpenAI.Codex_26.928.4866.0_x64__testpublisher"
	actual := "OpenAI.Codex_26.928.3736.0_x64__testpublisher"
	p.activatedPackageName = func(pid uint32) (string, error) {
		if pid != 123 {
			t.Errorf("queried pid %d", pid)
		}
		return actual, nil
	}
	activation := make(chan packageActivationResult, 1)
	activation <- packageActivationResult{pid: 123}
	request := packageDebugRequest{Package: expected, ResultPath: filepath.Join(t.TempDir(), "missing-result.json")}
	started := time.Now()
	_, err := p.waitForStartup(request, activation)
	if err == nil || !strings.Contains(err.Error(), expected) || !strings.Contains(err.Error(), actual) || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("expected both mismatched versions, got %v", err)
	}
	if elapsed := time.Since(started); elapsed >= packageActivationTimeout {
		t.Fatalf("mismatch waited for activation timeout: %v", elapsed)
	}
}

func TestPackageStartupRequiresVerifiedHelperResult(t *testing.T) {
	p := newPackageLauncher(discovery.NewResolver(nil))
	p.activatedPackageName = func(uint32) (string, error) { return "registered-package", nil }
	path := filepath.Join(t.TempDir(), "result.json")
	request := packageDebugRequest{Package: "registered-package", ResultPath: path}
	activation := make(chan packageActivationResult, 1)
	activation <- packageActivationResult{pid: 123}
	go func() {
		time.Sleep(50 * time.Millisecond)
		if err := writePackageDebugResult(path, packageDebugResult{PID: 123, Phase: "completed", TimezoneVerified: true}); err != nil {
			t.Error(err)
		}
	}()
	result, err := p.waitForStartup(request, activation)
	if err != nil || result.PID != 123 || !result.TimezoneVerified {
		t.Fatalf("result=%+v error=%v", result, err)
	}
}

func TestPackageStartupRejectsHelperPIDMismatch(t *testing.T) {
	p := newPackageLauncher(discovery.NewResolver(nil))
	p.activatedPackageName = func(uint32) (string, error) { return "registered-package", nil }
	path := filepath.Join(t.TempDir(), "result.json")
	if err := writePackageDebugResult(path, packageDebugResult{PID: 456, Phase: "completed"}); err != nil {
		t.Fatal(err)
	}
	activation := make(chan packageActivationResult, 1)
	activation <- packageActivationResult{pid: 123}
	_, err := p.waitForStartup(packageDebugRequest{Package: "registered-package", ResultPath: path}, activation)
	if err == nil || !strings.Contains(err.Error(), "differs from verified target") {
		t.Fatalf("expected PID mismatch, got %v", err)
	}
}

func TestPackageStartupPreservesActivationFailure(t *testing.T) {
	p := newPackageLauncher(discovery.NewResolver(nil))
	failure := errors.New("activation failed")
	activation := make(chan packageActivationResult, 1)
	activation <- packageActivationResult{err: failure}
	_, err := p.waitForStartup(packageDebugRequest{}, activation)
	if !errors.Is(err, failure) {
		t.Fatalf("activation error lost: %v", err)
	}
}

func TestPackageStartupAcceptsVerifiedShortLivedTarget(t *testing.T) {
	p := newPackageLauncher(discovery.NewResolver(nil))
	p.activatedPackageName = func(uint32) (string, error) {
		t.Fatal("completed helper result already verifies identity; target may have exited")
		return "", nil
	}
	path := filepath.Join(t.TempDir(), "result.json")
	if err := writePackageDebugResult(path, packageDebugResult{PID: 123, Phase: "completed"}); err != nil {
		t.Fatal(err)
	}
	activation := make(chan packageActivationResult, 1)
	activation <- packageActivationResult{pid: 123}
	result, err := p.waitForStartup(packageDebugRequest{Package: "registered-package", ResultPath: path}, activation)
	if err != nil || result.PID != 123 {
		t.Fatalf("verified short-lived target rejected: result=%+v error=%v", result, err)
	}
}

func TestPackageStartupAcceptsVerificationCompletedDuringActivation(t *testing.T) {
	p := newPackageLauncher(discovery.NewResolver(nil))
	path := filepath.Join(t.TempDir(), "result.json")
	p.activatedPackageName = func(uint32) (string, error) {
		if err := writePackageDebugResult(path, packageDebugResult{PID: 123, Phase: "completed"}); err != nil {
			t.Fatal(err)
		}
		return "", syscall.Errno(87) // ERROR_INVALID_PARAMETER after the process exits.
	}
	activation := make(chan packageActivationResult, 1)
	activation <- packageActivationResult{pid: 123}
	result, err := p.waitForStartup(packageDebugRequest{Package: "registered-package", ResultPath: path}, activation)
	if err != nil || result.PID != 123 {
		t.Fatalf("late helper verification rejected: result=%+v error=%v", result, err)
	}
}

func TestPackageStartupRejectsExitedTargetWithoutMatchingVerification(t *testing.T) {
	p := newPackageLauncher(discovery.NewResolver(nil))
	path := filepath.Join(t.TempDir(), "result.json")
	p.activatedPackageName = func(uint32) (string, error) {
		if err := writePackageDebugResult(path, packageDebugResult{PID: 456, Phase: "completed"}); err != nil {
			t.Fatal(err)
		}
		return "", syscall.Errno(87)
	}
	activation := make(chan packageActivationResult, 1)
	activation <- packageActivationResult{pid: 123}
	_, err := p.waitForStartup(packageDebugRequest{Package: "registered-package", ResultPath: path}, activation)
	if !errors.Is(err, syscall.Errno(87)) {
		t.Fatalf("unverified exited target accepted: %v", err)
	}
}

func TestWindowsProcessPackageNameMatchesCurrentIdentity(t *testing.T) {
	// Tests launched from the repaired app can inherit its package identity.
	current := syscall.NewLazyDLL("kernel32.dll").NewProc("GetCurrentPackageFullName")
	var length uint32
	result, _, _ := current.Call(uintptr(unsafe.Pointer(&length)), 0)
	name, err := windowsProcessPackageName(uint32(os.Getpid()))
	if result == 15700 {
		if err == nil || !strings.Contains(err.Error(), "15700") {
			t.Fatalf("expected APPMODEL_ERROR_NO_PACKAGE, got %v", err)
		}
		return
	}
	if result != uintptr(syscall.ERROR_INSUFFICIENT_BUFFER) {
		t.Fatalf("query current identity: %d", result)
	}
	buffer := make([]uint16, length)
	result, _, _ = current.Call(uintptr(unsafe.Pointer(&length)), uintptr(unsafe.Pointer(&buffer[0])))
	if result != 0 || err != nil || name != syscall.UTF16ToString(buffer) {
		t.Fatalf("package identity mismatch: current=%d queried=%q error=%v", result, name, err)
	}
}

func TestPackageActivationArgumentQuoting(t *testing.T) {
	args := []string{"--proxy-server=socks5://127.0.0.1:1080", "", `C:\project space\`, `say "hello"`}
	want := `--proxy-server=socks5://127.0.0.1:1080 "" "C:\project space\\" "say \"hello\""`
	if got := commandLineArguments(args); got != want {
		t.Fatalf("arguments=%q, want %q", got, want)
	}
}

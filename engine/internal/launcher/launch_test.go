package launcher

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	settings "codex-proxy-launcher/internal/options"
)

func TestShouldActivatePackagedAppPreservesIdentityWhenExecutableAvailable(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("packaged app activation is Windows-only")
	}
	appDir := filepath.Join(t.TempDir(), "WindowsApps", "OpenAI.Codex_1.2.3.0_x64__abc123", "app")
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(appDir, "Codex.exe")
	if err := os.WriteFile(executable, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}

	if !shouldActivatePackagedApp(appDir, []string{executable}) {
		t.Fatal("expected package activation for accessible executable")
	}
}

func TestShouldActivatePackagedAppKeepsIdentityWhenExecutableMissing(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("packaged app activation is Windows-only")
	}
	appDir := filepath.Join(t.TempDir(), "WindowsApps", "OpenAI.Codex_1.2.3.0_x64__abc123", "app")
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		t.Fatal(err)
	}

	if !shouldActivatePackagedApp(appDir, []string{filepath.Join(appDir, "codex.exe")}) {
		t.Fatal("expected packaged app activation without direct fallback")
	}
}

func TestPackagedLaunchPassesEnvironmentWithoutDirectFallback(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("packaged app activation is Windows-only")
	}
	appDir := filepath.Join(t.TempDir(), "WindowsApps", "OpenAI.Codex_1.2.3.0_x64__abc123", "app")
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "ChatGPT.exe"), []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}
	r := newRunner()
	for _, spoof := range []bool{false, true} {
		for _, detach := range []bool{false, true} {
			options := settings.Options{App: "codex", AppPath: appDir, Proxy: "socks5://127.0.0.1:1080", Detach: detach}
			wantArgs := []string{"--proxy-server=socks5://127.0.0.1:1080"}
			if spoof {
				options.Timezone = "America/Los_Angeles"
				options.Language = "en-US"
				wantArgs = append(wantArgs, "--lang=en-US")
			}
			failure := errors.New("activation failed")
			called := false
			r.activatePackage = func(id string, command, env []string, wait bool) error {
				called = true
				args := command[1:]
				if id != "OpenAI.Codex_abc123!App" || !reflect.DeepEqual(args, wantArgs) || wait != !detach {
					t.Fatalf("activation id=%q args=%q wait=%t", id, args, wait)
				}
				values := settings.EnvironMap(env)
				if values["HTTP_PROXY"] != options.Proxy {
					t.Fatal("proxy environment lost")
				}
				if spoof && values["TZ"] != options.Timezone {
					t.Fatal("timezone environment lost")
				}
				return failure
			}
			if err := r.launch(options); !called || !errors.Is(err, failure) {
				t.Fatalf("called=%t error=%v", called, err)
			}
		}
	}
}

func TestShouldActivatePackagedAppLeavesStandaloneExecutableDirect(t *testing.T) {
	appDir := t.TempDir()
	if shouldActivatePackagedApp(appDir, []string{filepath.Join(appDir, "ChatGPT.exe")}) {
		t.Fatal("standalone executable must not use package activation")
	}
	if shouldActivatePackagedApp(appDir, nil) {
		t.Fatal("empty command must not activate")
	}
	appDir = filepath.Join(appDir, "OpenAI.Codex_1.2.3.0_x64__abc123", "app")
	if shouldActivatePackagedApp(appDir, []string{filepath.Join(appDir, "ChatGPT.exe")}) {
		t.Fatal("a package-like directory name outside WindowsApps must not activate")
	}
}

func TestAppendProxyServerArgument(t *testing.T) {
	got := appendProxyServerArgument([]string{"Codex.exe", "--enable-gpu"}, "127.0.0.1:7890")
	want := []string{"Codex.exe", "--enable-gpu", "--proxy-server=http://127.0.0.1:7890"}
	if len(got) != len(want) {
		t.Fatalf("args = %#v, want %#v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("args = %#v, want %#v", got, want)
		}
	}
}

func TestAppendProxyServerArgumentKeepsExplicitProxyServer(t *testing.T) {
	command := []string{"Codex.exe", "--proxy-server=socks5://127.0.0.1:7890"}
	got := appendProxyServerArgument(command, "127.0.0.1:1080")
	if len(got) != len(command) {
		t.Fatalf("args = %#v, want %#v", got, command)
	}
	for i := range command {
		if got[i] != command[i] {
			t.Fatalf("args = %#v, want %#v", got, command)
		}
	}
}

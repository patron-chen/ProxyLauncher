package options

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestResolveLaunchOptionsUsesConfigDefaultApp(t *testing.T) {
	configPath := writeTestConfig(t, `{
		"defaultApp": "codex",
		"apps": {
			"codex": {
				"appPath": "C:/Codex/app",
				"proxy": "127.0.0.1:7890",
				"timezone": "Asia/Hong_Kong",
				"language": "zh-HK",
				"detach": false,
				"strictChildInjection": false,
				"args": ["--enable-gpu"]
			}
		}
	}`)

	options, err := (Resolver{}).Resolve([]string{"--config", configPath})
	if err != nil {
		t.Fatal(err)
	}
	if options.App != "codex" {
		t.Fatalf("app = %q, want codex", options.App)
	}
	if options.AppPath != "C:/Codex/app" {
		t.Fatalf("appPath = %q", options.AppPath)
	}
	if options.Proxy != "127.0.0.1:7890" {
		t.Fatalf("proxy = %q", options.Proxy)
	}
	if options.Timezone != "Asia/Hong_Kong" || options.WindowsTZ != "China Standard Time" || options.Territory != "HK" {
		t.Fatalf("timezone mapping = %q/%q/%q", options.Timezone, options.WindowsTZ, options.Territory)
	}
	if options.Language != "zh-HK" {
		t.Fatalf("language = %q", options.Language)
	}
	if options.Detach {
		t.Fatal("expected wait mode from config")
	}
	if options.StrictChildInjection {
		t.Fatal("expected fail-open child injection from config")
	}
	wantArgs := []string{"--enable-gpu"}
	if !reflect.DeepEqual(options.Args, wantArgs) {
		t.Fatalf("args = %#v, want %#v", options.Args, wantArgs)
	}
}

func TestResolveLaunchOptionsCommandLineOverridesConfig(t *testing.T) {
	configPath := writeTestConfig(t, `{
		"defaultApp": "claude",
		"apps": {
			"codex": {
				"appPath": "C:/Codex/config",
				"proxy": "127.0.0.1:7890",
				"detach": false,
				"args": ["--from-config"]
			},
			"claude": {
				"appPath": "C:/Claude/config",
				"proxy": "127.0.0.1:1080"
			}
		}
	}`)

	options, err := (Resolver{}).Resolve([]string{
		"--config", configPath,
		"--codex",
		"--app-path", "C:/Codex/cli",
		"--proxy", "127.0.0.1:9999",
		"--detach",
		"--",
		"--from-cli",
	})
	if err != nil {
		t.Fatal(err)
	}
	if options.App != "codex" {
		t.Fatalf("app = %q, want codex", options.App)
	}
	if options.AppPath != "C:/Codex/cli" {
		t.Fatalf("appPath = %q", options.AppPath)
	}
	if options.Proxy != "127.0.0.1:9999" {
		t.Fatalf("proxy = %q", options.Proxy)
	}
	if !options.Detach {
		t.Fatal("expected detach from CLI")
	}
	wantArgs := []string{"--from-cli"}
	if !reflect.DeepEqual(options.Args, wantArgs) {
		t.Fatalf("args = %#v, want %#v", options.Args, wantArgs)
	}
}

func TestResolveLaunchOptionsBuiltInAppIgnoresConfigDefaultApp(t *testing.T) {
	configPath := writeTestConfig(t, `{
		"defaultApp": "claude",
		"apps": {
			"codex": {
				"appPath": "C:/Codex/config",
				"proxy": "socks5://127.0.0.1:1080"
			},
			"claude": {
				"appPath": "C:/Claude/config",
				"proxy": "socks5://127.0.0.1:1080"
			}
		}
	}`)

	options, err := (Resolver{BuiltInDefaultApp: "codex"}).Resolve([]string{"--config", configPath})
	if err != nil {
		t.Fatal(err)
	}
	if options.App != "codex" {
		t.Fatalf("app = %q, want codex", options.App)
	}
	if options.AppPath != "C:/Codex/config" {
		t.Fatalf("appPath = %q", options.AppPath)
	}
}

func TestResolveLaunchOptionsMissingConfigUsesDefaults(t *testing.T) {
	options, err := (Resolver{}).Resolve([]string{"--config", filepath.Join(t.TempDir(), "missing.json")})
	if err != nil {
		t.Fatal(err)
	}
	if options.App != "claude" {
		t.Fatalf("app = %q, want claude", options.App)
	}
	if options.Proxy != "socks5://127.0.0.1:1080" {
		t.Fatalf("proxy = %q", options.Proxy)
	}
	if options.Timezone != "America/Los_Angeles" || options.WindowsTZ != "Pacific Standard Time" {
		t.Fatalf("default timezone = %q/%q", options.Timezone, options.WindowsTZ)
	}
	if options.Language != "en-US" {
		t.Fatalf("default language = %q", options.Language)
	}
	if !options.Detach {
		t.Fatal("expected detach default")
	}
	if !options.StrictChildInjection {
		t.Fatal("expected strict child injection default")
	}
}

func TestResolveLaunchOptionsMalformedConfigReturnsError(t *testing.T) {
	configPath := writeTestConfig(t, `{`)

	_, err := (Resolver{}).Resolve([]string{"--config", configPath})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "parse config") {
		t.Fatalf("error = %q, want parse config", err)
	}
}

func TestApplyConfigForAppAllowsEmptyProxy(t *testing.T) {
	empty := ""
	options := applyConfigForApp(Defaults(""), launcherConfig{
		DefaultApp: "claude",
		Apps: map[string]appConfig{
			"claude": {Proxy: &empty},
		},
	})

	if options.Proxy != "" {
		t.Fatalf("proxy = %q, want empty", options.Proxy)
	}
}

func TestApplyConfigForAppAllowsEmptyTimezoneAndLanguage(t *testing.T) {
	empty := ""
	options := applyConfigForApp(Defaults(""), launcherConfig{Apps: map[string]appConfig{
		"claude": {Timezone: &empty, Language: &empty},
	}})
	if options.Timezone != "" || options.Language != "" {
		t.Fatalf("timezone/language = %q/%q", options.Timezone, options.Language)
	}
}

func writeTestConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), launcherConfigFileName)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

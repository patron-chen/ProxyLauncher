package options

import (
	"reflect"
	"testing"
)

func TestResolveLaunchOptionsAcceptsAppPathAndForwardedArgs(t *testing.T) {
	options, err := (Resolver{}).Resolve([]string{
		"--app-path",
		"C:/Codex/app",
		"--proxy",
		"127.0.0.1:7890",
		"--wait",
		"--",
		"--force_high_performance_gpu",
		"--enable-gpu",
	})
	if err != nil {
		t.Fatal(err)
	}

	if options.AppPath != "C:/Codex/app" {
		t.Fatalf("appPath = %q", options.AppPath)
	}
	if options.App != "claude" {
		t.Fatalf("app = %q", options.App)
	}
	if options.Proxy != "127.0.0.1:7890" {
		t.Fatalf("proxy = %q", options.Proxy)
	}
	if options.Timezone != "America/Los_Angeles" {
		t.Fatalf("timezone = %q", options.Timezone)
	}
	if options.Language != "en-US" {
		t.Fatalf("language = %q", options.Language)
	}
	if options.Detach {
		t.Fatal("expected wait mode")
	}
	want := []string{"--force_high_performance_gpu", "--enable-gpu"}
	if !reflect.DeepEqual(options.Args, want) {
		t.Fatalf("args = %#v, want %#v", options.Args, want)
	}
}

func TestResolveLaunchOptionsForwardsUnknownArgs(t *testing.T) {
	options, err := (Resolver{}).Resolve([]string{"--enable-gpu"})
	if err != nil {
		t.Fatal(err)
	}

	if options.AppPath != "" {
		t.Fatalf("appPath = %q", options.AppPath)
	}
	want := []string{"--enable-gpu"}
	if !reflect.DeepEqual(options.Args, want) {
		t.Fatalf("args = %#v, want %#v", options.Args, want)
	}
	if options.Proxy != "socks5://127.0.0.1:1080" {
		t.Fatalf("proxy = %q", options.Proxy)
	}
	if options.App != "claude" {
		t.Fatalf("app = %q", options.App)
	}
	if !options.Detach {
		t.Fatal("expected detach by default")
	}
}

func TestResolveLaunchOptionsAcceptsCodexShortcut(t *testing.T) {
	options, err := (Resolver{}).Resolve([]string{"--codex"})
	if err != nil {
		t.Fatal(err)
	}

	if options.App != "codex" {
		t.Fatalf("app = %q", options.App)
	}
}

func TestResolveLaunchOptionsAcceptsClaudeApp(t *testing.T) {
	options, err := (Resolver{}).Resolve([]string{
		"--app",
		"claude",
		"--app-path",
		"C:/Program Files/WindowsApps/Anthropic.Claude_1.2.3.0_x64__abc/app",
		"--",
		"--new-window",
	})
	if err != nil {
		t.Fatal(err)
	}

	if options.App != "claude" {
		t.Fatalf("app = %q", options.App)
	}
	if options.AppPath != "C:/Program Files/WindowsApps/Anthropic.Claude_1.2.3.0_x64__abc/app" {
		t.Fatalf("appPath = %q", options.AppPath)
	}
	want := []string{"--new-window"}
	if !reflect.DeepEqual(options.Args, want) {
		t.Fatalf("args = %#v, want %#v", options.Args, want)
	}
}

func TestResolveLaunchOptionsAcceptsClaudeShortcut(t *testing.T) {
	options, err := (Resolver{}).Resolve([]string{"--claude"})
	if err != nil {
		t.Fatal(err)
	}

	if options.App != "claude" {
		t.Fatalf("app = %q", options.App)
	}
}

func TestResolveLaunchOptionsAcceptsTimezoneAndLanguage(t *testing.T) {
	options, err := (Resolver{}).Resolve([]string{"--timezone", "Asia/Hong_Kong", "--language", "zh-HK"})
	if err != nil {
		t.Fatal(err)
	}
	if options.Timezone != "Asia/Hong_Kong" || options.Language != "zh-HK" {
		t.Fatalf("timezone/language = %q/%q", options.Timezone, options.Language)
	}
}

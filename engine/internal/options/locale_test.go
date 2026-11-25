package options

import (
	"os"
	"strings"
	"testing"
)

func TestPrepareSpoofOptionsMapsCLDRTimezone(t *testing.T) {
	options := Options{Timezone: "America/New_York", Language: "en-US"}
	if err := Prepare(&options); err != nil {
		t.Fatal(err)
	}
	if options.WindowsTZ != "Eastern Standard Time" || options.Territory != "US" {
		t.Fatalf("mapping = %q/%q", options.WindowsTZ, options.Territory)
	}
}

func TestPrepareSpoofOptionsRejectsInvalidValues(t *testing.T) {
	for _, options := range []Options{
		{Timezone: "Mars/Olympus"},
		{Language: "not_a_locale"},
	} {
		if err := Prepare(&options); err == nil {
			t.Fatalf("expected validation error for %#v", options)
		}
	}
}

func TestLaunchEnvironmentAddsSpoofValues(t *testing.T) {
	options := Options{
		Proxy:                "",
		StrictChildInjection: true,
		Timezone:             "Asia/Hong_Kong", WindowsTZ: "China Standard Time", Territory: "HK",
		Language: "zh-HK",
	}
	env := EnvironMap(Environment(options, os.Environ()))
	for key, want := range map[string]string{
		"TZ": "Asia/Hong_Kong", EnvSpoofTimezone: "Asia/Hong_Kong",
		EnvSpoofWindowsTZ: "China Standard Time", EnvSpoofTerritory: "HK",
		EnvSpoofLanguage: "zh-HK", "LANG": "zh_HK.UTF-8", "LC_ALL": "zh_HK.UTF-8",
		EnvStrictChildInjection: "1",
	} {
		if env[key] != want {
			t.Fatalf("%s = %q, want %q", key, env[key], want)
		}
	}
}

func TestLaunchEnvironmentAllowsFailOpenChildInjection(t *testing.T) {
	options := Options{StrictChildInjection: false}
	env := EnvironMap(Environment(options, os.Environ()))
	if env[EnvStrictChildInjection] != "0" {
		t.Fatalf("%s = %q, want 0", EnvStrictChildInjection, env[EnvStrictChildInjection])
	}
}

func TestAppendLanguageArgument(t *testing.T) {
	command, err := AppendLanguageArgument([]string{"ChatGPT.exe"}, "codex", "en-US")
	if err != nil || command[len(command)-1] != "--lang=en-US" {
		t.Fatalf("command=%#v err=%v", command, err)
	}
	command, err = AppendLanguageArgument([]string{"ChatGPT.exe", "--lang=en-US"}, "codex", "en-US")
	if err != nil || len(command) != 2 {
		t.Fatalf("same language command=%#v err=%v", command, err)
	}
	_, err = AppendLanguageArgument([]string{"ChatGPT.exe", "--lang=ja-JP"}, "codex", "en-US")
	if err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("conflict error = %v", err)
	}
}

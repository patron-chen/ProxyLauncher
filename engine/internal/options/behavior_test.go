package options

import (
	"reflect"
	"testing"
)

func TestCLIEmptyValuesClearConfiguredArgsAndSpoofing(t *testing.T) {
	config := writeTestConfig(t, `{"apps":{"claude":{"timezone":"Asia/Hong_Kong","language":"zh-HK","args":["--configured"]}}}`)
	got, err := (Resolver{}).Resolve([]string{"--config", config, "--timezone", "", "--language", "", "--"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Timezone != "" || got.WindowsTZ != "" || got.Territory != "" || got.Language != "" || len(got.Args) != 0 {
		t.Fatalf("explicit empty overrides lost: %+v", got)
	}
}

func TestCLIAppSelectsItsConfigOverBuiltInDefault(t *testing.T) {
	config := writeTestConfig(t, `{"defaultApp":"claude","apps":{"codex":{"proxy":"http://codex.invalid"},"claude":{"proxy":"http://claude.invalid","detach":false}}}`)
	got, err := (Resolver{BuiltInDefaultApp: "codex"}).Resolve([]string{"--config", config, "--claude"})
	if err != nil {
		t.Fatal(err)
	}
	if got.App != "claude" || got.Proxy != "http://claude.invalid" || got.Detach {
		t.Fatalf("selected application's config lost: %+v", got)
	}
}

func TestEnvironmentUsesExplicitParentWithoutChangingIt(t *testing.T) {
	parent := []string{"HTTP_PROXY=http://old.invalid", "https_proxy=http://old.invalid", "TZ=UTC", "LANG=old", "KEEP=日本語"}
	before := append([]string(nil), parent...)
	got := EnvironMap(Environment(Options{}, parent))
	for _, key := range []string{"HTTP_PROXY", "https_proxy", "TZ", "LANG", "LC_ALL", "LANGUAGE"} {
		if _, exists := got[key]; exists {
			t.Fatalf("disabled value %s inherited", key)
		}
	}
	if got["KEEP"] != "日本語" || got[EnvStrictChildInjection] != "0" || !reflect.DeepEqual(parent, before) {
		t.Fatal("parent environment or unrelated values changed")
	}
}

func TestResolversDoNotShareBuildDefaults(t *testing.T) {
	missing := writeTestConfig(t, `{}`)
	for _, app := range []string{"codex", "claude", "codex"} {
		got, err := (Resolver{BuiltInDefaultApp: app}).Resolve([]string{"--config", missing})
		if err != nil || got.App != app {
			t.Fatalf("app=%q options=%+v error=%v", app, got, err)
		}
	}
}

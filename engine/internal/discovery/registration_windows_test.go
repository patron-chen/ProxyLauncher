//go:build windows

package discovery

import (
	"strings"
	"testing"
)

func TestRegisteredPackageNamesNative(t *testing.T) {
	names, err := registeredPackageNames("CodexProxyLauncher.Missing_2p2nqsd0c76g0")
	if err != nil || len(names) != 0 {
		t.Fatalf("missing family returned names=%q error=%v", names, err)
	}
	names, err = registeredPackageNames("OpenAI.Codex_2p2nqsd0c76g0")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		family, _, _ := strings.Cut(PackageUserModelID(name), "!")
		if family != "OpenAI.Codex_2p2nqsd0c76g0" {
			t.Fatalf("native registration query returned an unrelated package: %q", name)
		}
	}
	t.Logf("native current-user registered packages: %q", names)
	if len(names) != 0 {
		path, ok := NewResolver(nil).findLatestWindowsCodexAppDir()
		if !ok {
			t.Fatal("installed registered application was not discovered")
		}
		name, err := PackageFullNameForExecutable(buildCodexExecutable(path))
		if err != nil || !containsPackageName(names, name) {
			t.Fatalf("discovered unregistered application: path=%q package=%q error=%v", path, name, err)
		}
		t.Logf("registered application path: %s", path)
	}
}

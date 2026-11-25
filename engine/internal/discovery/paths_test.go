package discovery

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFindWindowsCodexUsesRegisteredVersionAfterFailedUpdate(t *testing.T) {
	r := NewResolver(nil)
	root := t.TempDir()
	t.Setenv("ProgramFiles", root)
	t.Setenv("ProgramW6432", root)
	oldName := "OpenAI.Codex_26.928.3736.0_x64__testpublisher"
	newName := "OpenAI.Codex_26.928.4866.0_x64__testpublisher"
	paths := map[string]string{}
	for _, name := range []string{oldName, newName} {
		path := filepath.Join(root, "WindowsApps", name, "app")
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "ChatGPT.exe"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		paths[name] = path
	}
	var registered []string
	var lookupErr error
	r.RegisteredPackageNames = func(family string) ([]string, error) {
		if family == "OpenAI.Codex_testpublisher" {
			return registered, lookupErr
		}
		return nil, nil
	}
	for _, test := range []struct {
		name       string
		registered []string
		err        error
		want       string
	}{
		{"staged update is ignored", []string{oldName}, nil, paths[oldName]},
		{"successful update becomes eligible", []string{newName}, nil, paths[newName]},
		{"unregistered files are ignored", nil, nil, ""},
		{"lookup failure cannot fall back to staged files", nil, errors.New("registration unavailable"), ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			registered, lookupErr = test.registered, test.err
			got, ok := r.findLatestWindowsCodexAppDir()
			if got != test.want || ok != (test.want != "") {
				t.Fatalf("path=%q ok=%t, want %q", got, ok, test.want)
			}
		})
	}
}

func TestPackagedAppLaunchIDReadsActualManifestEntryPoint(t *testing.T) {
	packageDir := filepath.Join(t.TempDir(), "Anthropic.Claude_1.2.3.0_x64__abc123")
	appDir := filepath.Join(packageDir, "app")
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `<Package xmlns="http://schemas.microsoft.com/appx/manifest/foundation/windows10"><Applications><Application Id="Claude" Executable="app\Claude.exe"/><Application Id="SshProxy" Executable="app\resources\proxy.exe"/></Applications></Package>`
	manifestPath := filepath.Join(packageDir, "AppxManifest.xml")
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := PackageLaunchID(appDir, filepath.Join(appDir, "Claude.exe"))
	if err != nil || got != "Anthropic.Claude_abc123!Claude" {
		t.Fatalf("id=%q error=%v", got, err)
	}
	if _, err := PackageLaunchID(appDir, filepath.Join(appDir, "unknown.exe")); err == nil {
		t.Fatal("must reject an executable not declared in the manifest")
	}
	if err := os.WriteFile(manifestPath, []byte("invalid XML"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := PackageLaunchID(appDir, filepath.Join(appDir, "Claude.exe")); err == nil {
		t.Fatal("must reject a corrupt manifest")
	}
}

func TestResolveGenericAppUsesExplicitExecutable(t *testing.T) {
	r := NewResolver(nil)
	path := filepath.Join(t.TempDir(), "probe.exe")
	if err := os.WriteFile(path, []byte("probe"), 0o600); err != nil {
		t.Fatal(err)
	}
	resolved, ok := r.ResolveDir("probe", path)
	if !ok || resolved != path {
		t.Fatalf("resolved = %q ok=%t", resolved, ok)
	}
	if executable := Executable("probe", resolved); executable != path {
		t.Fatalf("executable = %q", executable)
	}
}

func TestPackagedAppUserModelID(t *testing.T) {
	got := PackageUserModelID(`C:\Program Files\WindowsApps\OpenAI.Codex_1.2.3.0_x64__abc123\app`)
	want := "OpenAI.Codex_abc123!App"
	if got != want {
		t.Fatalf("PackageUserModelID = %q, want %q", got, want)
	}
}

func TestPackagedAppUserModelIDSupportsClaudePackage(t *testing.T) {
	got := PackageUserModelID(`C:\Program Files\WindowsApps\Anthropic.Claude_1.2.3.0_x64__abc123\app`)
	want := "Anthropic.Claude_abc123!App"
	if got != want {
		t.Fatalf("PackageUserModelID = %q, want %q", got, want)
	}
}

func TestCodexPackageVersion(t *testing.T) {
	got, ok := codexPackageVersion("OpenAI.Codex_26.429.8261.0_x64__abc")
	if !ok {
		t.Fatal("expected version")
	}
	want := []int{26, 429, 8261, 0}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("version = %#v, want %#v", got, want)
		}
	}
}

func TestCodexPackageVersionSupportsChatGPTPackage(t *testing.T) {
	got, ok := codexPackageVersion("OpenAI.ChatGPT_1.2.3.0_x64__abc")
	if !ok {
		t.Fatal("expected version")
	}
	want := []int{1, 2, 3, 0}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("version = %#v, want %#v", got, want)
		}
	}
}

func TestPackagedAppVersionSupportsClaudePrefix(t *testing.T) {
	got, ok := packagedAppVersion("Anthropic.Claude_1.2.3.0_x64__abc", []string{"Anthropic.Claude_"})
	if !ok {
		t.Fatal("expected version")
	}
	want := []int{1, 2, 3, 0}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("version = %#v, want %#v", got, want)
		}
	}
}

func TestCompareVersion(t *testing.T) {
	if compareVersion([]int{26, 429, 8261, 0}, []int{1, 2, 3, 0}) <= 0 {
		t.Fatal("expected left version to be newer")
	}
}

func TestBuildCodexExecutableFindsAppRootExecutable(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "Codex.exe")
	if err := os.WriteFile(executable, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}

	got := buildCodexExecutable(dir)
	if got != executable {
		t.Fatalf("buildCodexExecutable = %q, want %q", got, executable)
	}
}

func TestBuildCodexExecutableFindsChatGPTExecutable(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "ChatGPT.exe")
	if err := os.WriteFile(executable, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}

	got := buildCodexExecutable(dir)
	if got != executable {
		t.Fatalf("buildCodexExecutable = %q, want %q", got, executable)
	}
}

func TestBuildCodexExecutableFindsResourcesExecutable(t *testing.T) {
	dir := t.TempDir()
	resources := filepath.Join(dir, "resources")
	if err := os.Mkdir(resources, 0o700); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(resources, "codex.exe")
	if err := os.WriteFile(executable, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}

	got := buildCodexExecutable(dir)
	if got != executable {
		t.Fatalf("buildCodexExecutable = %q, want %q", got, executable)
	}
}

func TestNormalizeCodexAppPathAcceptsChatGPTExecutable(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "ChatGPT.exe")
	if err := os.WriteFile(executable, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}

	got, ok := normalizeCodexAppPath(executable)
	if !ok {
		t.Fatal("expected path")
	}
	if got != dir {
		t.Fatalf("normalizeCodexAppPath = %q, want %q", got, dir)
	}
}

func TestNormalizeCodexAppPathMapsResourcesExecutableToAppRoot(t *testing.T) {
	dir := t.TempDir()
	resources := filepath.Join(dir, "resources")
	if err := os.Mkdir(resources, 0o700); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(resources, "codex.exe")

	got, ok := normalizeCodexAppPath(executable)
	if !ok {
		t.Fatal("expected path")
	}
	if got != dir {
		t.Fatalf("normalizeCodexAppPath = %q, want %q", got, dir)
	}
}

func TestNormalizeClaudeAppPathFindsNestedWindowsAppsApp(t *testing.T) {
	dir := t.TempDir()
	packageDir := filepath.Join(dir, "Anthropic.Claude_1.2.3.0_x64__abc")
	appDir := filepath.Join(packageDir, "app")
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(appDir, "Claude.exe")
	if err := os.WriteFile(executable, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}

	got, ok := normalizeClaudeAppPath(packageDir)
	if !ok {
		t.Fatal("expected path")
	}
	if got != appDir {
		t.Fatalf("normalizeClaudeAppPath = %q, want %q", got, appDir)
	}
}

func TestBuildClaudeExecutableFindsAppRootExecutable(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "Claude.exe")
	if err := os.WriteFile(executable, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}

	got := buildClaudeExecutable(dir)
	if got != executable {
		t.Fatalf("buildClaudeExecutable = %q, want %q", got, executable)
	}
}

func TestBuildCodexExecutableFallsBackToChatGPTExecutable(t *testing.T) {
	dir := t.TempDir()
	want := filepath.Join(dir, "ChatGPT.exe")

	got := buildCodexExecutable(dir)
	if got != want {
		t.Fatalf("buildCodexExecutable = %q, want %q", got, want)
	}
}

package discovery

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Resolver keeps system calls local to a discovery attempt and its tests.
type Resolver struct {
	LookPath               func(string) (string, error)
	RegisteredPackageNames func(string) ([]string, error)
	Logf                   func(string, ...any)
}

func NewResolver(logf func(string, ...any)) *Resolver {
	return &Resolver{LookPath: exec.LookPath, RegisteredPackageNames: registeredPackageNames, Logf: logf}
}

func (r *Resolver) logDebug(format string, args ...any) {
	if r.Logf != nil {
		r.Logf(format, args...)
	}
}

var codexExecutableNames = []string{
	"ChatGPT.exe",
	"chatgpt.exe",
	"Codex.exe",
	"codex.exe",
}

var codexPackagePrefixes = []string{
	"OpenAI.ChatGPT_",
	"OpenAI.ChatGPT-Desktop_",
	"OpenAI.Codex_",
}

func (r *Resolver) ResolveDir(app string, appPath string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(app)) {
	case "", "codex":
		return r.resolveCodexAppDir(appPath)
	case "claude":
		return r.resolveClaudeAppDir(appPath)
	default:
		return normalizeGenericAppPath(appPath)
	}
}

func Executable(app string, appDir string) string {
	switch strings.ToLower(strings.TrimSpace(app)) {
	case "", "codex":
		return buildCodexExecutable(appDir)
	case "claude":
		return buildClaudeExecutable(appDir)
	default:
		return appDir
	}
}

func normalizeGenericAppPath(path string) (string, bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", false
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", false
	}
	if info.IsDir() {
		return "", false
	}
	return path, true
}

func DisplayName(app string) string {
	switch strings.ToLower(strings.TrimSpace(app)) {
	case "", "codex":
		return "Codex"
	case "claude":
		return "Claude"
	default:
		return fmt.Sprintf("app %q", app)
	}
}

func (r *Resolver) resolveCodexAppDir(appPath string) (string, bool) {
	if appPath != "" {
		return normalizeCodexAppPath(appPath)
	}
	if runtime.GOOS == "darwin" {
		return findMacOSCodexApp()
	}
	return r.findLatestWindowsCodexAppDir()
}

func (r *Resolver) resolveClaudeAppDir(appPath string) (string, bool) {
	if appPath != "" {
		return normalizeClaudeAppPath(appPath)
	}
	if runtime.GOOS == "darwin" {
		return findMacOSClaudeApp()
	}
	return r.findWindowsClaudeAppDir()
}

func normalizeCodexAppPath(path string) (string, bool) {
	if strings.TrimSpace(path) == "" {
		return "", false
	}
	info, err := os.Stat(path)
	base := filepath.Base(path)
	if isCodexExecutableName(base) {
		return codexAppDirFromExecutablePath(path), true
	}
	if strings.EqualFold(filepath.Ext(path), ".app") {
		return path, true
	}
	if err == nil && !info.IsDir() {
		return codexAppDirFromExecutablePath(path), true
	}
	if hasCodexExecutable(path) {
		return path, true
	}
	nested := filepath.Join(path, "app")
	if dirExists(nested) && hasCodexExecutable(nested) {
		return nested, true
	}
	if err == nil && info.IsDir() {
		return path, true
	}
	return "", false
}

func normalizeClaudeAppPath(path string) (string, bool) {
	if strings.TrimSpace(path) == "" {
		return "", false
	}
	info, err := os.Stat(path)
	base := filepath.Base(path)
	if strings.EqualFold(base, "Claude.exe") || strings.EqualFold(base, "claude.exe") {
		return filepath.Dir(path), true
	}
	if strings.EqualFold(filepath.Ext(path), ".app") {
		return path, true
	}
	if err == nil && !info.IsDir() {
		return filepath.Dir(path), true
	}
	if FileExists(filepath.Join(path, "Claude.exe")) || FileExists(filepath.Join(path, "claude.exe")) {
		return path, true
	}
	nested := filepath.Join(path, "app")
	if dirExists(nested) && (FileExists(filepath.Join(nested, "Claude.exe")) || FileExists(filepath.Join(nested, "claude.exe"))) {
		return nested, true
	}
	if err == nil && info.IsDir() {
		return path, true
	}
	return "", false
}

func buildCodexExecutable(appDir string) string {
	if strings.EqualFold(filepath.Ext(appDir), ".app") {
		return filepath.Join(appDir, "Contents", "MacOS", "Codex")
	}
	if executable, ok := findCodexExecutable(appDir); ok {
		return executable
	}
	return filepath.Join(appDir, "ChatGPT.exe")
}

func buildClaudeExecutable(appDir string) string {
	if strings.EqualFold(filepath.Ext(appDir), ".app") {
		return filepath.Join(appDir, "Contents", "MacOS", "Claude")
	}
	for _, name := range []string{
		"Claude.exe",
		"claude.exe",
		filepath.Join("resources", "claude.exe"),
	} {
		candidate := filepath.Join(appDir, name)
		if FileExists(candidate) {
			return candidate
		}
	}
	return filepath.Join(appDir, "claude.exe")
}

func codexPackageScore(name string, appDir string) int {
	if hasAnyExecutable(appDir, []string{"ChatGPT.exe", "chatgpt.exe"}) ||
		hasAnyExecutable(filepath.Join(appDir, "resources"), []string{"ChatGPT.exe", "chatgpt.exe"}) {
		return 3
	}
	for _, prefix := range []string{"OpenAI.ChatGPT_", "OpenAI.ChatGPT-Desktop_"} {
		if strings.HasPrefix(name, prefix) {
			return 2
		}
	}
	if hasCodexExecutable(appDir) {
		return 1
	}
	return 0
}

func isCodexExecutableName(name string) bool {
	for _, candidate := range codexExecutableNames {
		if strings.EqualFold(name, candidate) {
			return true
		}
	}
	return false
}

func codexAppDirFromExecutablePath(path string) string {
	dir := filepath.Dir(path)
	if strings.EqualFold(filepath.Base(dir), "resources") {
		return filepath.Dir(dir)
	}
	return dir
}

func findCodexExecutable(path string) (string, bool) {
	if executable, ok := findAnyExecutable(path, codexExecutableNames); ok {
		return executable, true
	}
	return findAnyExecutable(filepath.Join(path, "resources"), codexExecutableNames)
}

func hasCodexExecutable(path string) bool {
	_, ok := findCodexExecutable(path)
	return ok
}

func hasAnyExecutable(path string, names []string) bool {
	_, ok := findAnyExecutable(path, names)
	return ok
}

func findAnyExecutable(path string, names []string) (string, bool) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return "", false
	}
	byName := map[string]string{}
	for _, entry := range entries {
		if !entry.IsDir() {
			byName[entry.Name()] = filepath.Join(path, entry.Name())
		}
	}
	for _, name := range names {
		if candidate, ok := byName[name]; ok {
			return candidate, true
		}
	}
	for _, name := range names {
		for entryName, candidate := range byName {
			if strings.EqualFold(entryName, name) {
				return candidate, true
			}
		}
	}
	return "", false
}

func FileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

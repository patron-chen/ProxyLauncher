package guard

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExpandPatternsAndDeterministicRuleNames(t *testing.T) {
	dir := t.TempDir()
	v1 := filepath.Join(dir, "app-1.0")
	v2 := filepath.Join(dir, "app-2.0")
	if err := os.MkdirAll(v1, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(v2, 0o755); err != nil {
		t.Fatal(err)
	}
	exe1 := filepath.Join(v1, "demo.exe")
	exe2 := filepath.Join(v2, "demo.exe")
	if err := os.WriteFile(exe1, []byte("mz"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe2, []byte("mz"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("CPL_TEST_GUARD_DIR", dir)
	matched, roots := ExpandPatterns([]string{`%CPL_TEST_GUARD_DIR%\app-*\demo.exe`})
	if len(matched) != 2 {
		t.Fatalf("expected 2 matched files, got %v", matched)
	}
	if len(roots) != 1 || roots[0] != filepath.Clean(dir) {
		t.Fatalf("expected watch root %q, got %v", dir, roots)
	}

	if RuleNameForPath(exe1) != RuleNameForPath(filepath.Clean(exe1)) {
		t.Fatal("RuleNameForPath is not deterministic")
	}
	if RuleNameForPath(exe1) == RuleNameForPath(exe2) {
		t.Fatal("distinct paths produced colliding rule names")
	}
}

func TestDirectoryWatcherDetectsNewMatchingExecutable(t *testing.T) {
	dir := t.TempDir()
	ctrl := NewController()
	defer ctrl.Close()

	alerts := make(chan string, 4)
	status := ctrl.Configure(true, []string{filepath.Join(dir, "*.exe")}, true, func(msg string) {
		alerts <- msg
	})
	if !status.Monitoring {
		t.Fatal("expected watcher to be monitoring")
	}

	// 模拟软件更新写入新 EXE
	newExe := filepath.Join(dir, "updated-app.exe")
	if err := os.WriteFile(newExe, []byte("mz"), 0o644); err != nil {
		t.Fatal(err)
	}

	select {
	case msg := <-alerts:
		if msg == "" {
			t.Fatal("expected non-empty alert message")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for DirectGuard directory change alert")
	}
}

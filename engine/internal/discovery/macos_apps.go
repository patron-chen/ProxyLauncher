package discovery

import (
	"os"
	"path/filepath"
)

func findMacOSCodexApp() (string, bool) {
	roots := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, "Applications"))
	}
	names := []string{"Codex.app", "OpenAI Codex.app", "OpenAI.Codex.app"}
	for _, root := range roots {
		for _, name := range names {
			path := filepath.Join(root, name)
			if dirExists(path) {
				return path, true
			}
		}
	}
	return "", false
}

func findMacOSClaudeApp() (string, bool) {
	roots := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, "Applications"))
	}
	for _, root := range roots {
		path := filepath.Join(root, "Claude.app")
		if dirExists(path) {
			return path, true
		}
	}
	return "", false
}

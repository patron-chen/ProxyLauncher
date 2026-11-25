package discovery

import (
	"os"
	"path/filepath"
	"strings"
)

func (r *Resolver) findLatestWindowsCodexAppDir() (string, bool) {
	roots := []string{}
	for _, key := range []string{"ProgramFiles", "ProgramW6432"} {
		if value := os.Getenv(key); value != "" {
			roots = append(roots, filepath.Join(value, "WindowsApps"))
		}
	}
	roots = append(roots, `C:\Program Files\WindowsApps`)

	var best string
	var bestVersion []int
	bestScore := -1
	registered := map[string][]string{}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			version, ok := codexPackageVersion(entry.Name())
			if !ok {
				continue
			}
			family, _, _ := strings.Cut(PackageUserModelID(entry.Name()), "!")
			names, queried := registered[family]
			if !queried {
				var err error
				names, err = r.RegisteredPackageNames(family)
				if err != nil {
					r.logDebug("query registered packages family=%q: %v", family, err)
				}
				registered[family] = names
			}
			// Staged update files can be newer than the package Windows actually activates.
			if !containsPackageName(names, entry.Name()) {
				continue
			}
			candidate := filepath.Join(root, entry.Name())
			nested := filepath.Join(candidate, "app")
			if dirExists(nested) {
				candidate = nested
			}
			if !hasCodexExecutable(candidate) {
				continue
			}
			score := codexPackageScore(entry.Name(), candidate)
			if score < bestScore || (score == bestScore && compareVersion(version, bestVersion) <= 0) {
				continue
			}
			best = candidate
			bestVersion = version
			bestScore = score
		}
	}
	return best, best != ""
}

func (r *Resolver) findWindowsClaudeAppDir() (string, bool) {
	paths := []string{}
	if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
		paths = append(paths, filepath.Join(localAppData, "Programs", "Claude", "Claude.exe"))
	}
	if programFiles := os.Getenv("ProgramFiles"); programFiles != "" {
		paths = append(paths, filepath.Join(programFiles, "Claude", "Claude.exe"))
	}
	if programFilesX86 := os.Getenv("ProgramFiles(x86)"); programFilesX86 != "" {
		paths = append(paths, filepath.Join(programFilesX86, "Claude", "Claude.exe"))
	}
	if path, err := r.LookPath("claude.exe"); err == nil {
		paths = append(paths, path)
	}
	if path, err := r.LookPath("claude"); err == nil {
		paths = append(paths, path)
	}
	for _, path := range paths {
		if FileExists(path) {
			return filepath.Dir(path), true
		}
	}
	return findLatestWindowsPackagedAppDir([]string{
		"Anthropic.Claude_",
		"Claude_",
		"ClaudeAI.Claude_",
	})
}

func findLatestWindowsPackagedAppDir(prefixes []string) (string, bool) {
	roots := []string{}
	for _, key := range []string{"ProgramFiles", "ProgramW6432"} {
		if value := os.Getenv(key); value != "" {
			roots = append(roots, filepath.Join(value, "WindowsApps"))
		}
	}
	roots = append(roots, `C:\Program Files\WindowsApps`)

	var best string
	var bestVersion []int
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			version, ok := packagedAppVersion(entry.Name(), prefixes)
			if !ok || compareVersion(version, bestVersion) <= 0 {
				continue
			}
			candidate := filepath.Join(root, entry.Name())
			nested := filepath.Join(candidate, "app")
			if dirExists(nested) {
				candidate = nested
			}
			best = candidate
			bestVersion = version
		}
	}
	return best, best != ""
}

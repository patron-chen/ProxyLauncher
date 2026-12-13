package guard

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const RuleNamePrefix = "ProxyLauncherGui.DirectGuard."

// GuardApplyPlan 是普通进程写给提权子进程 (--guard-apply) 的规则同步计划。
type GuardApplyPlan struct {
	Enabled    bool     `json:"enabled"`
	BlockPaths []string `json:"blockPaths"`
}

// ExpandWindowsEnv 展开类似 %LOCALAPPDATA%\OpenAI\*.exe 的 Windows 环境变量语法。
func ExpandWindowsEnv(pattern string) string {
	s := strings.TrimSpace(pattern)
	for {
		start := strings.IndexByte(s, '%')
		if start < 0 {
			break
		}
		end := strings.IndexByte(s[start+1:], '%')
		if end < 0 {
			break
		}
		end += start + 1
		key := s[start+1 : end]
		if key == "" {
			break
		}
		val, ok := os.LookupEnv(key)
		if !ok {
			break
		}
		s = s[:start] + val + s[end+1:]
	}
	return s
}

// RuleNameForPath 生成确定性的防火墙规则名称（仅作用于本应用前缀命名空间）。
func RuleNameForPath(exePath string) string {
	normalized := strings.ToLower(filepath.Clean(exePath))
	sum := sha256.Sum256([]byte(normalized))
	return RuleNamePrefix + hex.EncodeToString(sum[:6])
}

// ExpandPatterns 将精确路径与通配符模式展开为现有目标文件集合及需监听的根目录列表。
func ExpandPatterns(patterns []string) (matched []string, watchRoots []string) {
	seenFiles := map[string]struct{}{}
	seenRoots := map[string]struct{}{}

	addFile := func(path string) {
		abs, err := filepath.Abs(path)
		if err != nil {
			return
		}
		info, err := os.Stat(abs)
		if err != nil || info.IsDir() {
			return
		}
		key := strings.ToLower(filepath.Clean(abs))
		if _, exists := seenFiles[key]; !exists {
			seenFiles[key] = struct{}{}
			matched = append(matched, filepath.Clean(abs))
		}
	}

	addRoot := func(dir string) {
		if dir == "" {
			return
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			return
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			return
		}
		key := strings.ToLower(filepath.Clean(abs))
		if _, exists := seenRoots[key]; !exists {
			seenRoots[key] = struct{}{}
			watchRoots = append(watchRoots, filepath.Clean(abs))
		}
	}

	for _, raw := range patterns {
		expanded := ExpandWindowsEnv(raw)
		if expanded == "" {
			continue
		}
		expanded = filepath.Clean(expanded)
		if hasWildcard(expanded) {
			if matches, err := filepath.Glob(expanded); err == nil {
				for _, m := range matches {
					addFile(m)
				}
			}
			addRoot(staticPrefixDir(expanded))
		} else {
			addFile(expanded)
			addRoot(filepath.Dir(expanded))
		}
	}

	sort.Strings(matched)
	sort.Strings(watchRoots)
	return matched, watchRoots
}

func hasWildcard(path string) bool {
	return strings.ContainsAny(path, "*?[")
}

// staticPrefixDir 提取通配符出现之前最深的有效目录路径，供目录变更监听使用。
func staticPrefixDir(pattern string) string {
	dir := filepath.Dir(pattern)
	for hasWildcard(dir) {
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
	return dir
}

package discovery

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	settings "codex-proxy-launcher/internal/options"
)

func PackageUserModelID(appDir string) string {
	slashed := strings.ReplaceAll(filepath.ToSlash(appDir), "\\", "/")
	parts := strings.Split(slashed, "/")
	for i := len(parts) - 1; i >= 0; i-- {
		part := parts[i]
		if strings.Contains(part, "_") && strings.Contains(part, "__") {
			identity, _, ok := strings.Cut(part, "_")
			if !ok {
				return ""
			}
			_, publisher, ok := strings.Cut(part, "__")
			if !ok || publisher == "" {
				return ""
			}
			return identity + "_" + publisher + "!App"
		}
	}
	return ""
}

func PackageLaunchID(appDir, executable string) (string, error) {
	fallback := PackageUserModelID(appDir)
	if fallback == "" {
		return "", fmt.Errorf("package identity not found for %q", appDir)
	}
	// Read the registered entry point rather than assuming every package uses !App.
	for dir := filepath.Clean(appDir); ; dir = filepath.Dir(dir) {
		data, err := os.ReadFile(filepath.Join(dir, "AppxManifest.xml"))
		if err == nil {
			var manifest struct {
				Applications []struct {
					ID         string `xml:"Id,attr"`
					Executable string `xml:"Executable,attr"`
				} `xml:"Applications>Application"`
			}
			if err := xml.Unmarshal(data, &manifest); err != nil {
				return "", fmt.Errorf("parse package manifest: %w", err)
			}
			for _, app := range manifest.Applications {
				path := filepath.Join(dir, strings.ReplaceAll(app.Executable, "\\", string(filepath.Separator)))
				if app.ID != "" && settings.SamePath(path, executable) {
					family, _, _ := strings.Cut(fallback, "!")
					return family + "!" + app.ID, nil
				}
			}
			return "", fmt.Errorf("executable %q is not an application entry point in package manifest", executable)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("read package manifest: %w", err)
		}
		if filepath.Dir(dir) == dir {
			return fallback, nil
		}
	}
}

func containsPackageName(names []string, name string) bool {
	for _, registered := range names {
		if strings.EqualFold(registered, name) {
			return true
		}
	}
	return false
}

func codexPackageVersion(name string) ([]int, bool) {
	return packagedAppVersion(name, codexPackagePrefixes)
}

func packagedAppVersion(name string, prefixes []string) ([]int, bool) {
	var rest string
	var ok bool
	for _, prefix := range prefixes {
		rest, ok = strings.CutPrefix(name, prefix)
		if ok {
			break
		}
	}
	if !ok {
		return nil, false
	}
	versionText, _, ok := strings.Cut(rest, "_")
	if !ok || versionText == "" {
		return nil, false
	}
	parts := strings.Split(versionText, ".")
	version := make([]int, 0, len(parts))
	for _, part := range parts {
		value, err := strconv.Atoi(part)
		if err != nil {
			return nil, false
		}
		version = append(version, value)
	}
	return version, len(version) > 0
}

func compareVersion(left []int, right []int) int {
	maxLen := len(left)
	if len(right) > maxLen {
		maxLen = len(right)
	}
	for i := 0; i < maxLen; i++ {
		var l, r int
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		if l > r {
			return 1
		}
		if l < r {
			return -1
		}
	}
	return 0
}

// RequireRegisteredPackage rejects staged files that Windows cannot activate.
func (r *Resolver) RequireRegisteredPackage(packageName string) error {
	family, _, _ := strings.Cut(PackageUserModelID(packageName), "!")
	names, err := r.RegisteredPackageNames(family)
	if err != nil {
		return fmt.Errorf("query registration for package %q: %w", packageName, err)
	}
	if !containsPackageName(names, packageName) {
		return fmt.Errorf("package %q is not registered for the current user (registered packages: %q); complete the application update or clear appPath to use the registered version", packageName, names)
	}
	return nil
}

func PackageFullNameForExecutable(executable string) (string, error) {
	for dir := filepath.Dir(executable); ; dir = filepath.Dir(dir) {
		if strings.EqualFold(filepath.Base(filepath.Dir(dir)), "WindowsApps") {
			return filepath.Base(dir), nil
		}
		if filepath.Dir(dir) == dir {
			return "", fmt.Errorf("executable is outside WindowsApps: %q", executable)
		}
	}
}

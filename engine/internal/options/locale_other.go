//go:build !windows

package options

func normalizeWindowsLocale(value string) (string, error) {
	return value, nil
}

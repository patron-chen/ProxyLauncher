//go:build !windows

package discovery

import "fmt"

func registeredPackageNames(family string) ([]string, error) {
	return nil, fmt.Errorf("package registration is only supported on Windows")
}

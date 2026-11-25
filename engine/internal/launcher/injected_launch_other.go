//go:build !windows

package launcher

import "fmt"

func launchAppInjected(command []string, env []string, detach bool, dllPath string) error {
	return fmt.Errorf("timezone/language spoofing is supported on Windows x64 only")
}

//go:build !windows

package launcher

import "fmt"

func extractEmbeddedSpoofDLL() (string, error) {
	return "", fmt.Errorf("embedded spoof DLL is available on Windows x64 only")
}

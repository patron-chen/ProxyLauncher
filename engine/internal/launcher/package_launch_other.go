//go:build !windows

package launcher

import (
	"fmt"

	"codex-proxy-launcher/internal/discovery"
)

type packageLauncher struct{}

func newPackageLauncher(_ *discovery.Resolver) *packageLauncher { return &packageLauncher{} }
func (*packageLauncher) Launch(appID string, command, env []string, wait bool) error {
	return fmt.Errorf("packaged app activation is only supported on Windows")
}
func (p *packageLauncher) launch(appID string, command, env []string, wait, pageTimezone bool) error {
	return p.Launch(appID, command, env, wait)
}
func runPackageHelper(args []string) (bool, error) { return false, nil }

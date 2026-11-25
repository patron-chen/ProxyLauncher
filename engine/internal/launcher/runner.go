package launcher

import (
	"codex-proxy-launcher/internal/discovery"
	settings "codex-proxy-launcher/internal/options"
)

type runner struct {
	apps            *discovery.Resolver
	activatePackage func(string, []string, []string, bool) error
}

func newRunner() *runner {
	apps := discovery.NewResolver(logDebug)
	return &runner{apps: apps, activatePackage: newPackageLauncher(apps).Launch}
}

// Run handles the private package debugger before resolving user launch options.
func Run(args []string, builtInDefaultApp string) error {
	if handled, err := runPackageHelper(args); handled {
		if err != nil {
			logDebug("package helper error: %v", err)
		}
		return err
	}
	logDebug("start args=%q", args)
	options, err := (settings.Resolver{BuiltInDefaultApp: builtInDefaultApp, Logf: logDebug}).Resolve(args)
	if err == nil {
		logDebug("launch app=%q appPath=%q proxy=%q timezone=%q windowsTZ=%q territory=%q language=%q detach=%t strictChildInjection=%t args=%q config=%q", options.App, options.AppPath, options.Proxy, options.Timezone, options.WindowsTZ, options.Territory, options.Language, options.Detach, options.StrictChildInjection, options.Args, options.ConfigPath)
		err = newRunner().launch(options)
	}
	if err != nil {
		logDebug("error: %v", err)
		return err
	}
	logDebug("launch request completed")
	return nil
}

package options

import (
	"strings"
)

type Options struct {
	App                  string
	AppPath              string
	Proxy                string
	Timezone             string
	Language             string
	WindowsTZ            string
	Territory            string
	Detach               bool
	StrictChildInjection bool
	Args                 []string
	ConfigPath           string
}

type launchOptionOverrides struct {
	App        bool
	AppPath    bool
	Proxy      bool
	Timezone   bool
	Language   bool
	Detach     bool
	Args       bool
	ConfigPath bool
}

// Resolver owns the build default and optional diagnostic callback.
type Resolver struct {
	BuiltInDefaultApp string
	Logf              func(string, ...any)
}

func (r Resolver) logDebug(format string, args ...any) {
	if r.Logf != nil {
		r.Logf(format, args...)
	}
}

func Defaults(builtInDefaultApp string) Options {
	return Options{
		App:                  defaultAppName(builtInDefaultApp),
		Proxy:                "socks5://127.0.0.1:1080",
		Timezone:             "America/Los_Angeles",
		Language:             "en-US",
		Detach:               true,
		StrictChildInjection: true,
	}
}

func defaultAppName(builtInDefaultApp string) string {
	if app := strings.TrimSpace(builtInDefaultApp); app != "" {
		return app
	}
	return "claude"
}

func (r Resolver) Resolve(args []string) (Options, error) {
	cliOptions, overrides := parseCommandLineOptions(args)
	options := Defaults(r.BuiltInDefaultApp)

	config, err := r.loadLauncherConfig(cliOptions.ConfigPath)
	if err != nil {
		return options, err
	}
	if config.DefaultApp != "" && strings.TrimSpace(r.BuiltInDefaultApp) == "" {
		options.App = strings.TrimSpace(config.DefaultApp)
	}
	if overrides.App {
		options.App = cliOptions.App
	}
	options = applyConfigForApp(options, config)
	options = applyCommandLineOptions(options, cliOptions, overrides)
	if err := Prepare(&options); err != nil {
		return options, err
	}
	return options, nil
}

func parseCommandLineOptions(args []string) (Options, launchOptionOverrides) {
	var options Options
	var overrides launchOptionOverrides
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--app":
			if i+1 < len(args) {
				i++
				options.App = args[i]
				overrides.App = true
			}
		case "--codex":
			options.App = "codex"
			overrides.App = true
		case "--claude":
			options.App = "claude"
			overrides.App = true
		case "--app-path":
			if i+1 < len(args) {
				i++
				options.AppPath = args[i]
				overrides.AppPath = true
			}
		case "--proxy":
			if i+1 < len(args) {
				i++
				options.Proxy = args[i]
				overrides.Proxy = true
			}
		case "--timezone":
			if i+1 < len(args) {
				i++
				options.Timezone = args[i]
				overrides.Timezone = true
			}
		case "--language":
			if i+1 < len(args) {
				i++
				options.Language = args[i]
				overrides.Language = true
			}
		case "--detach":
			options.Detach = true
			overrides.Detach = true
		case "--wait":
			options.Detach = false
			overrides.Detach = true
		case "--config":
			if i+1 < len(args) {
				i++
				options.ConfigPath = args[i]
				overrides.ConfigPath = true
			}
		case "--":
			options.Args = append(options.Args, args[i+1:]...)
			overrides.Args = true
			return options, overrides
		default:
			options.Args = append(options.Args, args[i])
			overrides.Args = true
		}
	}
	return options, overrides
}

func applyCommandLineOptions(options Options, cliOptions Options, overrides launchOptionOverrides) Options {
	if overrides.App {
		options.App = cliOptions.App
	}
	if overrides.AppPath {
		options.AppPath = cliOptions.AppPath
	}
	if overrides.Proxy {
		options.Proxy = cliOptions.Proxy
	}
	if overrides.Timezone {
		options.Timezone = cliOptions.Timezone
	}
	if overrides.Language {
		options.Language = cliOptions.Language
	}
	if overrides.Detach {
		options.Detach = cliOptions.Detach
	}
	if overrides.Args {
		options.Args = append([]string{}, cliOptions.Args...)
	}
	if overrides.ConfigPath {
		options.ConfigPath = cliOptions.ConfigPath
	}
	return options
}

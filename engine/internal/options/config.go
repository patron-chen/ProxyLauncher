package options

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const launcherConfigFileName = "launcher-config.json"

type launcherConfig struct {
	DefaultApp string               `json:"defaultApp"`
	Apps       map[string]appConfig `json:"apps"`
}

type appConfig struct {
	AppPath              *string  `json:"appPath"`
	Proxy                *string  `json:"proxy"`
	Timezone             *string  `json:"timezone"`
	Language             *string  `json:"language"`
	Detach               *bool    `json:"detach"`
	StrictChildInjection *bool    `json:"strictChildInjection"`
	Args                 []string `json:"args"`
}

func (r Resolver) loadLauncherConfig(path string) (launcherConfig, error) {
	var config launcherConfig
	for _, candidate := range launcherConfigCandidates(path) {
		data, err := os.ReadFile(candidate)
		if errors.Is(err, os.ErrNotExist) {
			r.logDebug("config not found: %s", candidate)
			continue
		}
		if err != nil {
			return config, fmt.Errorf("read config %s: %w", candidate, err)
		}
		if err := json.Unmarshal(data, &config); err != nil {
			return config, fmt.Errorf("parse config %s: %w", candidate, err)
		}
		r.logDebug("config loaded: %s", candidate)
		return config, nil
	}
	r.logDebug("config missing; using built-in defaults")
	return config, nil
}

func launcherConfigCandidates(path string) []string {
	if strings.TrimSpace(path) != "" {
		return []string{path}
	}

	candidates := []string{}
	if executable, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(executable), launcherConfigFileName))
	}
	if cwd, err := os.Getwd(); err == nil {
		cwdConfig := filepath.Join(cwd, launcherConfigFileName)
		if len(candidates) == 0 || !SamePath(candidates[0], cwdConfig) {
			candidates = append(candidates, cwdConfig)
		}
	}
	return candidates
}

func applyConfigForApp(options Options, config launcherConfig) Options {
	apps := config.Apps
	if len(apps) == 0 {
		return options
	}
	appConfig, ok := findAppConfig(apps, options.App)
	if !ok {
		return options
	}
	if appConfig.AppPath != nil {
		options.AppPath = *appConfig.AppPath
	}
	if appConfig.Proxy != nil {
		options.Proxy = *appConfig.Proxy
	}
	if appConfig.Timezone != nil {
		options.Timezone = *appConfig.Timezone
	}
	if appConfig.Language != nil {
		options.Language = *appConfig.Language
	}
	if appConfig.Detach != nil {
		options.Detach = *appConfig.Detach
	}
	if appConfig.StrictChildInjection != nil {
		options.StrictChildInjection = *appConfig.StrictChildInjection
	}
	if appConfig.Args != nil {
		options.Args = append([]string{}, appConfig.Args...)
	}
	return options
}

func findAppConfig(apps map[string]appConfig, app string) (appConfig, bool) {
	app = strings.TrimSpace(app)
	if appConfig, ok := apps[strings.ToLower(app)]; ok {
		return appConfig, true
	}
	if appConfig, ok := apps[app]; ok {
		return appConfig, true
	}
	for name, appConfig := range apps {
		if strings.EqualFold(strings.TrimSpace(name), app) {
			return appConfig, true
		}
	}
	return appConfig{}, false
}

func SamePath(left string, right string) bool {
	leftAbs, leftErr := filepath.Abs(left)
	rightAbs, rightErr := filepath.Abs(right)
	if leftErr == nil {
		left = leftAbs
	}
	if rightErr == nil {
		right = rightAbs
	}
	return strings.EqualFold(filepath.Clean(left), filepath.Clean(right))
}

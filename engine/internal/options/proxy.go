package options

import (
	"sort"
	"strings"
)

func proxyEnvironment(proxy string, inherited []string) []string {
	env := EnvironMap(inherited)
	proxy = NormalizeProxyURL(proxy)
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		if proxy == "" {
			delete(env, key)
			continue
		}
		env[key] = proxy
	}
	return mapToEnviron(env)
}

func NormalizeProxyURL(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.Contains(value, "://") {
		return value
	}
	return "http://" + value
}

func EnvironMap(values []string) map[string]string {
	env := make(map[string]string, len(values))
	for _, value := range values {
		key, val, ok := strings.Cut(value, "=")
		if ok {
			env[key] = val
		}
	}
	return env
}

func mapToEnviron(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	values := make([]string, 0, len(env))
	for _, key := range keys {
		values = append(values, key+"="+env[key])
	}
	return values
}

// SetValue returns an environment with a single launcher-owned value replaced.
func SetValue(values []string, key, value string) []string {
	env := EnvironMap(values)
	env[key] = value
	return mapToEnviron(env)
}

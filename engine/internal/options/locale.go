package options

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

const (
	EnvSpoofTimezone        = "CPL_SPOOF_TIMEZONE"
	EnvSpoofWindowsTZ       = "CPL_SPOOF_WINDOWS_TZ"
	EnvSpoofTerritory       = "CPL_SPOOF_TERRITORY"
	EnvSpoofLanguage        = "CPL_SPOOF_LANGUAGE"
	EnvSpoofDLL             = "CPL_SPOOF_DLL"
	EnvStrictChildInjection = "CPL_SPOOF_STRICT_CHILD_INJECTION"
	EnvHookDLLX64           = "CPL_HOOK_DLL_X64"
	EnvHookDLLX86           = "CPL_HOOK_DLL_X86"
	EnvInjectorX64          = "CPL_INJECTOR_X64"
	EnvInjectorX86          = "CPL_INJECTOR_X86"
	EnvProxyMode            = "CPL_PROXY_MODE"
	EnvRelayPort            = "CPL_RELAY_PORT"
	EnvControlPipe          = "CPL_CONTROL_PIPE"
	EnvSessionID            = "CPL_SESSION_ID"
	EnvRemoteDNS            = "CPL_REMOTE_DNS"
	EnvBlockUDP             = "CPL_BLOCK_UDP"
	EnvBlockIPv6            = "CPL_BLOCK_IPV6"
	EnvFakeIPNet            = "CPL_FAKEIP_NET"
	EnvFakeIPMask           = "CPL_FAKEIP_MASK"
)

type windowsZone struct {
	Other     string
	Territory string
}

var languagePattern = regexp.MustCompile(`^[A-Za-z]{2,8}(?:-[A-Za-z0-9]{1,8})*$`)

func Timezones() []string {
	result := make([]string, 0, len(generatedWindowsZones))
	for name := range generatedWindowsZones {
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}

func Prepare(options *Options) error {
	options.Timezone = strings.TrimSpace(options.Timezone)
	options.Language = strings.TrimSpace(options.Language)
	options.WindowsTZ = ""
	options.Territory = ""

	if options.Timezone != "" {
		zone, ok := generatedWindowsZones[options.Timezone]
		if !ok {
			return fmt.Errorf("invalid or unmapped IANA timezone %q", options.Timezone)
		}
		options.WindowsTZ = zone.Other
		options.Territory = zone.Territory
	}

	if options.Language != "" {
		if !languagePattern.MatchString(options.Language) {
			return fmt.Errorf("invalid BCP-47 language %q", options.Language)
		}
		normalized, err := normalizeWindowsLocale(options.Language)
		if err != nil {
			return err
		}
		options.Language = normalized
	}
	return nil
}

func Environment(options Options, inherited []string) []string {
	env := EnvironMap(proxyEnvironment(options.Proxy, inherited))
	setOrDelete := func(key, value string) {
		if value == "" {
			delete(env, key)
		} else {
			env[key] = value
		}
	}
	setOrDelete(EnvSpoofTimezone, options.Timezone)
	setOrDelete(EnvSpoofWindowsTZ, options.WindowsTZ)
	setOrDelete(EnvSpoofTerritory, options.Territory)
	setOrDelete(EnvSpoofLanguage, options.Language)
	if options.StrictChildInjection {
		env[EnvStrictChildInjection] = "1"
	} else {
		env[EnvStrictChildInjection] = "0"
	}
	setOrDelete("TZ", options.Timezone)
	if options.Language == "" {
		for _, key := range []string{"LANG", "LC_ALL", "LANGUAGE"} {
			delete(env, key)
		}
	} else {
		posix := strings.ReplaceAll(options.Language, "-", "_") + ".UTF-8"
		env["LANG"] = posix
		env["LC_ALL"] = posix
		env["LANGUAGE"] = options.Language
	}
	return mapToEnviron(env)
}

func AppendLanguageArgument(command []string, app string, language string) ([]string, error) {
	if !strings.EqualFold(app, "codex") && !strings.EqualFold(app, "claude") {
		return command, nil
	}
	return AppendChromiumLanguageArgument(command, language)
}

func AppendChromiumLanguageArgument(command []string, language string) ([]string, error) {
	if language == "" {
		return command, nil
	}
	want := "--lang=" + language
	for i := 1; i < len(command); i++ {
		arg := command[i]
		if arg == "--lang" {
			if i+1 >= len(command) || !strings.EqualFold(command[i+1], language) {
				return nil, fmt.Errorf("configured language %q conflicts with app argument --lang", language)
			}
			return command, nil
		}
		if strings.HasPrefix(arg, "--lang=") {
			if !strings.EqualFold(strings.TrimPrefix(arg, "--lang="), language) {
				return nil, fmt.Errorf("configured language %q conflicts with app argument %q", language, arg)
			}
			return command, nil
		}
	}
	return append(command, want), nil
}

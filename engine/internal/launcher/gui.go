package launcher

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"codex-proxy-launcher/internal/discovery"
	settings "codex-proxy-launcher/internal/options"
)

type guiValues struct {
	Proxy                string `json:"proxy"`
	Timezone             string `json:"timezone"`
	Language             string `json:"language"`
	StrictChildInjection *bool  `json:"strictChildInjection,omitempty"`
}

type guiRequest struct {
	Operation    string    `json:"operation"`
	Values       guiValues `json:"values"`
	Executable   string    `json:"executable"`
	PackageAppID string    `json:"packageAppId"`
	Chromium     bool      `json:"chromium"`
	Arguments    []string  `json:"arguments"`
}

type guiResponse struct {
	Error     string     `json:"error,omitempty"`
	ErrorCode string     `json:"errorCode,omitempty"`
	Values    *guiValues `json:"values,omitempty"`
	Timezones []string   `json:"timezones,omitempty"`
}

var errTargetAlreadyRunning = errors.New("target application is already running")

// RunGUI receives one local request. A private pipe keeps the settings out of
// the engine's own process arguments and independent of legacy config files.
func RunGUI(input io.Reader, output io.Writer) error {
	var request guiRequest
	response := guiResponse{}
	if err := json.NewDecoder(input).Decode(&request); err != nil {
		response.Error = "无法读取启动请求"
	} else if err := handleGUIRequest(request, &response); err != nil {
		response = guiErrorResponse(err)
	}
	return json.NewEncoder(output).Encode(response)
}

func guiErrorResponse(err error) guiResponse {
	result := guiResponse{Error: err.Error()}
	if errors.Is(err, errTargetAlreadyRunning) {
		result.ErrorCode = "target_already_running"
	}
	return result
}

func ValidateGUIValues(proxy, timezone, language string, strict *bool, chromium bool, arguments []string) (*guiValues, error) {
	options := settings.Defaults("")
	normalizedProxy, err := guiProxy(proxy)
	if err != nil {
		return nil, err
	}
	options.Proxy = normalizedProxy
	options.Timezone = timezone
	options.Language = language
	if strict != nil {
		options.StrictChildInjection = *strict
	}
	if err := settings.Prepare(&options); err != nil {
		return nil, fmt.Errorf("时区或语言无效：%w", err)
	}
	if _, err := guiCommand(guiRequest{Executable: "probe.exe", Chromium: chromium, Arguments: arguments}, options); err != nil {
		return nil, err
	}
	return &guiValues{
		Proxy:                options.Proxy,
		Timezone:             options.Timezone,
		Language:             options.Language,
		StrictChildInjection: &options.StrictChildInjection,
	}, nil
}

func LaunchFromGUI(executable, packageAppID, proxy, timezone, language string, strict, chromium bool, arguments []string) (string, error) {
	req := guiRequest{
		Operation:    "launch",
		Executable:   executable,
		PackageAppID: packageAppID,
		Chromium:     chromium,
		Arguments:    arguments,
		Values: guiValues{
			Proxy:                proxy,
			Timezone:             timezone,
			Language:             language,
			StrictChildInjection: &strict,
		},
	}
	var resp guiResponse
	if err := handleGUIRequest(req, &resp); err != nil {
		errResp := guiErrorResponse(err)
		return errResp.ErrorCode, err
	}
	return "", nil
}

func LaunchPackagedWithEnv(appID string, command, env []string, pageTimezone bool) error {
	packaged := newPackageLauncher(discovery.NewResolver(logDebug))
	return packaged.launch(appID, command, env, false, pageTimezone)
}

func handleGUIRequest(request guiRequest, response *guiResponse) error {
	if request.Operation == "timezones" {
		response.Timezones = settings.Timezones()
		return nil
	}
	if request.Operation != "validate" && request.Operation != "launch" {
		return fmt.Errorf("未知启动请求")
	}
	options := settings.Defaults("")
	proxy, err := guiProxy(request.Values.Proxy)
	if err != nil {
		return err
	}
	options.Proxy = proxy
	options.Timezone = request.Values.Timezone
	options.Language = request.Values.Language
	if request.Values.StrictChildInjection != nil {
		options.StrictChildInjection = *request.Values.StrictChildInjection
	}
	if err := settings.Prepare(&options); err != nil {
		return fmt.Errorf("时区或语言无效：%w", err)
	}

	command, err := guiCommand(request, options)
	if err != nil {
		return err
	}
	if request.Operation == "validate" {
		response.Values = &guiValues{
			Proxy:                options.Proxy,
			Timezone:             options.Timezone,
			Language:             options.Language,
			StrictChildInjection: &options.StrictChildInjection,
		}
		return nil
	}

	return launchGUICommand(request, options, command)
}

func guiProxy(value string) (string, error) {
	value = settings.NormalizeProxyURL(value)
	if value == "" {
		return "", nil
	}
	proxy, err := url.Parse(value)
	if err != nil || proxy.Hostname() == "" ||
		(proxy.Path != "" && proxy.Path != "/") || proxy.ForceQuery || proxy.RawQuery != "" ||
		strings.Contains(value, "#") ||
		(proxy.Scheme != "http" && proxy.Scheme != "https" && proxy.Scheme != "socks5") {
		return "", fmt.Errorf("请输入 HTTP、HTTPS 或 SOCKS5 代理地址和端口")
	}
	port, err := strconv.Atoi(proxy.Port())
	if err != nil || port < 1 || port > 65535 {
		return "", fmt.Errorf("代理端口须在 1–65535 之间")
	}
	if proxy.User != nil {
		return proxy.Scheme + "://" + proxy.User.String() + "@" + proxy.Host, nil
	}
	return proxy.Scheme + "://" + proxy.Host, nil
}

func guiCommand(request guiRequest, options settings.Options) ([]string, error) {
	command := append([]string{request.Executable}, request.Arguments...)
	for _, argument := range command {
		if strings.ContainsRune(argument, 0) {
			return nil, fmt.Errorf("路径和启动参数不能包含 NUL 字符")
		}
	}
	if request.Chromium {
		command = appendProxyServerArgument(command, options.Proxy)
		return settings.AppendChromiumLanguageArgument(command, options.Language)
	}
	return command, nil
}

func launchGUICommand(request guiRequest, options settings.Options, command []string) error {
	path := command[0]
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".exe") || !discovery.FileExists(path) {
		return fmt.Errorf("找不到可执行文件：%s", path)
	}
	env := settings.Environment(options, os.Environ())
	appDir := filepath.Dir(path)
	if request.PackageAppID != "" {
		appID, err := discovery.PackageLaunchID(appDir, path)
		if err != nil {
			return err
		}
		if !strings.EqualFold(appID, request.PackageAppID) {
			return fmt.Errorf("商店应用入口已变化，请刷新应用列表")
		}
		packaged := newPackageLauncher(discovery.NewResolver(logDebug))
		return packaged.launch(appID, command, env, false, request.Chromium)
	}
	if shouldActivatePackagedApp(appDir, command) {
		return fmt.Errorf("请从「已安装应用」添加此商店应用")
	}

	return launchExecutable(options, command, env, resolveSpoofDLLPath)
}

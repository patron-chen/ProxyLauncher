#pragma once

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>
#include <winnls.h>
#include <timezoneapi.h>

#include <cstdint>
#include <string>

namespace HookCore
{

// 所有需要跨子进程重建与传播的环境键
constexpr const wchar_t* kManagedEnvironmentKeys[] = {
    L"CPL_SPOOF_TIMEZONE",
    L"CPL_SPOOF_WINDOWS_TZ",
    L"CPL_SPOOF_TERRITORY",
    L"CPL_SPOOF_LANGUAGE",
    L"CPL_SPOOF_DLL",
    L"CPL_SPOOF_STRICT_CHILD_INJECTION",
    L"CPL_HOOK_DLL_X64",
    L"CPL_HOOK_DLL_X86",
    L"CPL_INJECTOR_X64",
    L"CPL_INJECTOR_X86",
    L"CPL_PROXY_MODE",
    L"CPL_RELAY_PORT",
    L"CPL_CONTROL_PIPE",
    L"CPL_SESSION_ID",
    L"CPL_REMOTE_DNS",
    L"CPL_BLOCK_UDP",
    L"CPL_BLOCK_IPV6",
    L"CPL_FAKEIP_NET",
    L"CPL_FAKEIP_MASK",
    L"TZ",
    L"LANG",
    L"LC_ALL",
    L"LANGUAGE"
};

constexpr const wchar_t* kDeferredCigEnvKey = L"CPL_DEFERRED_CIG";
constexpr const wchar_t* kManagedLaunchMarkerKey = L"CPL_MANAGED_LAUNCH";

struct HookConfig
{
    wchar_t current_dll_path[MAX_PATH]{};
    wchar_t hook_dll_x64[MAX_PATH]{};
    wchar_t hook_dll_x86[MAX_PATH]{};
    wchar_t injector_x64[MAX_PATH]{};
    wchar_t injector_x86[MAX_PATH]{};

    DYNAMIC_TIME_ZONE_INFORMATION zone{};
    wchar_t language[LOCALE_NAME_MAX_LENGTH]{};
    LCID lcid = 0;
    LANGID langid = 0;
    bool timezone_enabled = false;
    bool language_enabled = false;
    bool strict_child_injection = true;

    // 透明代理配置（Phase 2 完整启用）
    bool transparent_proxy_enabled = false;
    uint16_t relay_port = 0;
    wchar_t control_pipe[256]{};
    char session_id[128]{};
    bool remote_dns_fakeip = true;
    bool block_udp = true;
    bool block_ipv6 = true;
    uint32_t fakeip_net_host = 0xC6120000u;   // 198.18.0.0
    uint32_t fakeip_mask_host = 0xFFFF0000u;  // /16
};

extern HookConfig g_config;

bool ReadEnvironment(const wchar_t* name, wchar_t* value, DWORD capacity);
bool ReadBoolEnvironment(const wchar_t* name, bool default_value);

// 诊断日志接口（同时写 OutputDebugStringW、本地日志文件及可选控制管道）
void LogDiagnostic(const wchar_t* stage, DWORD error_code, const wchar_t* detail);
void LogInfo(const wchar_t* message);

// 各子模块 Detours 挂接入口（需在 DetourTransactionBegin/Commit 事务内调用）
bool AttachLocaleHooks();
bool AttachProcessHooks();
bool AttachNetworkHooks();
bool IsProcessHooksInstalled();
void MarkProcessHooksInstalled();

// 加载当前配置（环境变量）
bool LoadLocaleConfig();
void LoadProcessAndProxyConfig();
void SetProcessHookEnvFromConfig();

}  // namespace HookCore

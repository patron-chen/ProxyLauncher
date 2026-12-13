#include "hook_common.h"
#include "deferred_mitigation.h"

#include "../third_party/detours/detours.h"

namespace
{

bool InstallAllHooks()
{
    const bool need_locale = HookCore::g_config.timezone_enabled || HookCore::g_config.language_enabled;
    const bool need_net = HookCore::g_config.transparent_proxy_enabled;
    if (!need_locale && !need_net)
    {
        return true;
    }

    LONG status = DetourTransactionBegin();
    if (status != NO_ERROR)
    {
        HookCore::LogDiagnostic(L"DetourTransactionBegin", static_cast<DWORD>(status), L"begin transaction failed");
        return false;
    }

    bool attached = true;
    if (need_locale && !HookCore::AttachLocaleHooks())
    {
        attached = false;
    }
    if (attached && !HookCore::AttachProcessHooks())
    {
        attached = false;
    }
    if (attached && need_net && !HookCore::AttachNetworkHooks())
    {
        attached = false;
    }

    if (!attached)
    {
        DetourTransactionAbort();
        return false;
    }

    status = DetourTransactionCommit();
    if (status != NO_ERROR)
    {
        HookCore::LogDiagnostic(L"DetourTransactionCommit", static_cast<DWORD>(status), L"commit transaction failed");
        return false;
    }

    if (HookCore::g_config.language_enabled)
    {
        ULONG count = 0;
        SetProcessPreferredUILanguages(MUI_LANGUAGE_NAME, HookCore::g_config.language, &count);
    }

    HookCore::LogInfo(L"Detours hooks installed");
    return true;
}

}  // namespace

BOOL WINAPI DllMain(HINSTANCE instance, DWORD reason, LPVOID)
{
    if (reason == DLL_PROCESS_ATTACH)
    {
        DisableThreadLibraryCalls(instance);
        GetModuleFileNameW(instance, HookCore::g_config.current_dll_path, ARRAYSIZE(HookCore::g_config.current_dll_path));

        // 固定模块防止运行期被意外卸载导致 trampoline 悬空
        HMODULE pinned = nullptr;
        GetModuleHandleExW(
            GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS | GET_MODULE_HANDLE_EX_FLAG_PIN,
            reinterpret_cast<LPCWSTR>(&DllMain),
            &pinned);

        HookCore::LoadProcessAndProxyConfig();
        if (!HookCore::LoadLocaleConfig())
        {
            DeferredMitigation::RestoreCigPolicy();
            return FALSE;
        }

        const bool ok = InstallAllHooks();

        // 无论 Hook 安装结果如何，初始化完毕立即恢复被延迟的 CIG 策略，保障子进程原始安全性
        DeferredMitigation::RestoreCigPolicy();
        return ok ? TRUE : FALSE;
    }
    return TRUE;
}

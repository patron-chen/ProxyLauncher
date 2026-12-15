#include "hook_common.h"
#include "deferred_mitigation.h"

#include <strsafe.h>

#include <atomic>
#include <string>
#include <unordered_map>
#include <vector>

#include "../third_party/detours/detours.h"

namespace HookCore
{

namespace
{

using CreateProcessInternalWFn = BOOL(WINAPI*)(
    HANDLE hUserToken,
    LPCWSTR lpApplicationName,
    LPWSTR lpCommandLine,
    LPSECURITY_ATTRIBUTES lpProcessAttributes,
    LPSECURITY_ATTRIBUTES lpThreadAttributes,
    BOOL bInheritHandles,
    DWORD dwCreationFlags,
    LPVOID lpEnvironment,
    LPCWSTR lpCurrentDirectory,
    LPSTARTUPINFOW lpStartupInfo,
    LPPROCESS_INFORMATION lpProcessInformation,
    PHANDLE hRestrictedUserToken);

using IsWow64Process2Fn = BOOL(WINAPI*)(HANDLE, USHORT*, USHORT*);

CreateProcessInternalWFn RealCreateProcessInternalW = nullptr;
decltype(&CreateProcessW) RealCreateProcessW = nullptr;
decltype(&ResumeThread) RealResumeThread = nullptr;

// 调用方以 CREATE_SUSPENDED 启动的子进程信息，延迟至 ResumeThread 时注入，
// 避免提前通过 CreateRemoteThread 唤醒 LdrInitializeThunk 破坏 Chromium/WebView2 沙箱初始化。
struct PendingSuspendedChild
{
    DWORD pid = 0;
    bool has_user_token = false;
    bool cig_deferred = false;
    std::wstring target_desc;
};

SRWLOCK g_pending_lock = SRWLOCK_INIT;
std::unordered_map<DWORD, PendingSuspendedChild> g_pending_children;
std::atomic<size_t> g_pending_count{0};

enum class TargetArch
{
    Unknown,
    X64,
    X86
};

struct InjectionResult
{
    bool succeeded = false;
    const wchar_t* stage = L"unknown";
    DWORD error = ERROR_SUCCESS;
    DWORD remote_exit_code = 0;
};

TargetArch DetectProcessArch(HANDLE process)
{
    HMODULE kernel32 = GetModuleHandleW(L"kernel32.dll");
    auto is_wow64_2 = kernel32
        ? reinterpret_cast<IsWow64Process2Fn>(GetProcAddress(kernel32, "IsWow64Process2"))
        : nullptr;
    if (is_wow64_2)
    {
        USHORT process_machine = 0;
        USHORT native_machine = 0;
        if (is_wow64_2(process, &process_machine, &native_machine))
        {
            if (process_machine == IMAGE_FILE_MACHINE_I386)
            {
                return TargetArch::X86;
            }
            if (process_machine == IMAGE_FILE_MACHINE_UNKNOWN && native_machine == IMAGE_FILE_MACHINE_AMD64)
            {
                return TargetArch::X64;
            }
            return TargetArch::Unknown;
        }
    }

    BOOL is_wow64 = FALSE;
    if (IsWow64Process(process, &is_wow64))
    {
        return is_wow64 ? TargetArch::X86 : TargetArch::X64;
    }
    return TargetArch::Unknown;
}

TargetArch CurrentProcessArch()
{
#ifdef _WIN64
    return TargetArch::X64;
#else
    return TargetArch::X86;
#endif
}

const wchar_t* DllPathForArch(TargetArch arch)
{
    if (arch == TargetArch::X64)
    {
        return g_config.hook_dll_x64[0] ? g_config.hook_dll_x64 : g_config.current_dll_path;
    }
    if (arch == TargetArch::X86)
    {
        return g_config.hook_dll_x86[0] ? g_config.hook_dll_x86 : g_config.current_dll_path;
    }
    return nullptr;
}

const wchar_t* InjectorPathForArch(TargetArch arch)
{
    if (arch == TargetArch::X64 && g_config.injector_x64[0])
    {
        return g_config.injector_x64;
    }
    if (arch == TargetArch::X86 && g_config.injector_x86[0])
    {
        return g_config.injector_x86;
    }
    return nullptr;
}

// 同架构直接远程 LoadLibraryW 注入
InjectionResult InjectSameArch(HANDLE process, const wchar_t* dll_path)
{
    InjectionResult result{};
    if (!dll_path || dll_path[0] == L'\0')
    {
        result.stage = L"ResolveDllPath";
        result.error = ERROR_FILE_NOT_FOUND;
        return result;
    }

    const SIZE_T bytes = (wcslen(dll_path) + 1) * sizeof(wchar_t);
    void* remote = VirtualAllocEx(process, nullptr, bytes, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    if (!remote)
    {
        result.stage = L"VirtualAllocEx";
        result.error = GetLastError();
        return result;
    }
    if (!WriteProcessMemory(process, remote, dll_path, bytes, nullptr))
    {
        result.stage = L"WriteProcessMemory";
        result.error = GetLastError();
        VirtualFreeEx(process, remote, 0, MEM_RELEASE);
        return result;
    }

    HMODULE kernel32 = GetModuleHandleW(L"kernel32.dll");
    auto load_library_w = kernel32
        ? reinterpret_cast<LPTHREAD_START_ROUTINE>(GetProcAddress(kernel32, "LoadLibraryW"))
        : nullptr;
    if (!load_library_w)
    {
        result.stage = L"GetProcAddress(LoadLibraryW)";
        result.error = GetLastError();
        VirtualFreeEx(process, remote, 0, MEM_RELEASE);
        return result;
    }

    HANDLE thread = CreateRemoteThread(process, nullptr, 0, load_library_w, remote, 0, nullptr);
    if (!thread)
    {
        result.stage = L"CreateRemoteThread";
        result.error = GetLastError();
        VirtualFreeEx(process, remote, 0, MEM_RELEASE);
        return result;
    }

    const DWORD wait = WaitForSingleObject(thread, 15000);
    if (wait != WAIT_OBJECT_0)
    {
        result.stage = L"WaitForSingleObject";
        result.error = wait == WAIT_FAILED ? GetLastError() : ERROR_TIMEOUT;
        CloseHandle(thread);
        VirtualFreeEx(process, remote, 0, MEM_RELEASE);
        return result;
    }

    if (!GetExitCodeThread(thread, &result.remote_exit_code))
    {
        result.stage = L"GetExitCodeThread";
        result.error = GetLastError();
        CloseHandle(thread);
        VirtualFreeEx(process, remote, 0, MEM_RELEASE);
        return result;
    }

    CloseHandle(thread);
    VirtualFreeEx(process, remote, 0, MEM_RELEASE);
    if (result.remote_exit_code == 0)
    {
        result.stage = L"LoadLibraryW/DllMain";
        result.error = ERROR_DLL_INIT_FAILED;
        return result;
    }

    result.succeeded = true;
    result.stage = L"complete";
    return result;
}

// 跨架构通过目标位数原生轻量注入器注入，避开汇编 shellcode
InjectionResult InjectCrossArch(DWORD target_pid, TargetArch target_arch, const wchar_t* dll_path)
{
    InjectionResult result{};
    const wchar_t* injector = InjectorPathForArch(target_arch);
    if (!injector || !dll_path || dll_path[0] == L'\0')
    {
        result.stage = L"CrossArchAssetMissing";
        result.error = ERROR_FILE_NOT_FOUND;
        return result;
    }

    wchar_t cmdline[1024]{};
    StringCchPrintfW(
        cmdline,
        ARRAYSIZE(cmdline),
        L"\"%s\" --pid %lu --dll \"%s\"",
        injector,
        target_pid,
        dll_path);

    STARTUPINFOW si{};
    si.cb = sizeof(si);
    PROCESS_INFORMATION pi{};
    BOOL started = FALSE;
    if (RealCreateProcessInternalW)
    {
        started = RealCreateProcessInternalW(
            nullptr,
            injector,
            cmdline,
            nullptr,
            nullptr,
            FALSE,
            CREATE_NO_WINDOW,
            nullptr,
            nullptr,
            &si,
            &pi,
            nullptr);
    }
    else if (RealCreateProcessW)
    {
        started = RealCreateProcessW(
            injector,
            cmdline,
            nullptr,
            nullptr,
            FALSE,
            CREATE_NO_WINDOW,
            nullptr,
            nullptr,
            &si,
            &pi);
    }

    if (!started)
    {
        result.stage = L"LaunchCrossArchInjector";
        result.error = GetLastError();
        return result;
    }

    const DWORD wait = WaitForSingleObject(pi.hProcess, 15000);
    if (wait != WAIT_OBJECT_0)
    {
        result.stage = L"WaitCrossArchInjector";
        result.error = wait == WAIT_FAILED ? GetLastError() : ERROR_TIMEOUT;
        TerminateProcess(pi.hProcess, 1);
        CloseHandle(pi.hThread);
        CloseHandle(pi.hProcess);
        return result;
    }

    DWORD exit_code = 1;
    GetExitCodeProcess(pi.hProcess, &exit_code);
    CloseHandle(pi.hThread);
    CloseHandle(pi.hProcess);

    result.remote_exit_code = exit_code;
    if (exit_code != 0)
    {
        result.stage = L"CrossArchInjectorExit";
        result.error = exit_code;
        return result;
    }

    result.succeeded = true;
    result.stage = L"cross-arch-complete";
    return result;
}

InjectionResult InjectChildProcess(HANDLE process, DWORD pid)
{
    const TargetArch target_arch = DetectProcessArch(process);
    if (target_arch == TargetArch::Unknown)
    {
        InjectionResult unsupported{};
        unsupported.stage = L"UnsupportedTargetArch";
        unsupported.error = ERROR_NOT_SUPPORTED;
        return unsupported;
    }
    const wchar_t* dll_path = DllPathForArch(target_arch);
    if (target_arch == CurrentProcessArch())
    {
        return InjectSameArch(process, dll_path);
    }
    return InjectCrossArch(pid, target_arch, dll_path);
}

bool IsManagedEnvironmentEntry(const wchar_t* entry, bool include_deferred_cig)
{
    const wchar_t* equals = wcschr(entry, L'=');
    if (!equals)
    {
        return false;
    }
    const size_t length = static_cast<size_t>(equals - entry);
    if (wcslen(kManagedLaunchMarkerKey) == length &&
        _wcsnicmp(entry, kManagedLaunchMarkerKey, length) == 0)
    {
        return true;
    }
    if (include_deferred_cig &&
        wcslen(kDeferredCigEnvKey) == length &&
        _wcsnicmp(entry, kDeferredCigEnvKey, length) == 0)
    {
        return true;
    }
    for (const wchar_t* key : kManagedEnvironmentKeys)
    {
        if (wcslen(key) == length && _wcsnicmp(entry, key, length) == 0)
        {
            return true;
        }
    }
    return false;
}

void AppendEntry(std::vector<wchar_t>& block, const wchar_t* key, const wchar_t* value)
{
    std::wstring entry = std::wstring(key) + L"=" + value;
    block.insert(block.end(), entry.begin(), entry.end());
    block.push_back(L'\0');
}

void AppendCurrentEnvironment(std::vector<wchar_t>& block, const wchar_t* key)
{
    wchar_t value[512]{};
    const DWORD length = GetEnvironmentVariableW(key, value, ARRAYSIZE(value));
    if (length == 0 || length >= ARRAYSIZE(value))
    {
        return;
    }
    AppendEntry(block, key, value);
}

bool BuildChildEnvironment(
    LPVOID original,
    DWORD& creation_flags,
    bool has_deferred_cig,
    DWORD deferred_cig_flags,
    std::vector<wchar_t>& out_block,
    LPVOID* out_effective)
{
    *out_effective = original;
    if (!original && !has_deferred_cig)
    {
        return true;
    }

    if (original && (creation_flags & CREATE_UNICODE_ENVIRONMENT) == 0)
    {
        // 若调用方传入自定义 ANSI 环境块，仅在严格模式报错，宽松模式透传
        if (g_config.strict_child_injection)
        {
            SetLastError(ERROR_NOT_SUPPORTED);
            LogDiagnostic(L"BuildChildEnvironment", ERROR_NOT_SUPPORTED, L"custom ANSI child environment unsupported");
            return false;
        }
        return true;
    }

    if (original)
    {
        const wchar_t* cursor = static_cast<const wchar_t*>(original);
        while (*cursor)
        {
            const size_t len = wcslen(cursor);
            if (!IsManagedEnvironmentEntry(cursor, true))
            {
                out_block.insert(out_block.end(), cursor, cursor + len + 1);
            }
            cursor += len + 1;
        }
        for (const wchar_t* key : kManagedEnvironmentKeys)
        {
            AppendCurrentEnvironment(out_block, key);
        }
    }
    else
    {
        // 无自定义环境但需要传递 CPL_DEFERRED_CIG：复制当前环境块保证线程安全
        LPWCH current_env = GetEnvironmentStringsW();
        if (!current_env)
        {
            return false;
        }
        const wchar_t* cursor = current_env;
        while (*cursor)
        {
            const size_t len = wcslen(cursor);
            const wchar_t* equals = wcschr(cursor, L'=');
            bool skip = false;
            if (equals)
            {
                const size_t key_len = static_cast<size_t>(equals - cursor);
                if ((wcslen(kDeferredCigEnvKey) == key_len && _wcsnicmp(cursor, kDeferredCigEnvKey, key_len) == 0) ||
                    (wcslen(kManagedLaunchMarkerKey) == key_len && _wcsnicmp(cursor, kManagedLaunchMarkerKey, key_len) == 0))
                {
                    skip = true;
                }
            }
            if (!skip)
            {
                out_block.insert(out_block.end(), cursor, cursor + len + 1);
            }
            cursor += len + 1;
        }
        FreeEnvironmentStringsW(current_env);
        creation_flags |= CREATE_UNICODE_ENVIRONMENT;
    }

    if (has_deferred_cig && deferred_cig_flags != 0)
    {
        wchar_t flag_text[32]{};
        StringCchPrintfW(flag_text, ARRAYSIZE(flag_text), L"%lu", deferred_cig_flags);
        AppendEntry(out_block, kDeferredCigEnvKey, flag_text);
    }

    out_block.push_back(L'\0');
    *out_effective = out_block.data();
    return true;
}

// 检查调用方是否显式以新的 ProxyLauncher 托管配置启动子进程（避免嵌套启动互相覆盖配置）
bool HasManagedLaunchOverride(LPVOID environment, DWORD creation_flags)
{
    if (!environment || (creation_flags & CREATE_UNICODE_ENVIRONMENT) == 0)
    {
        return false;
    }
    const wchar_t* cursor = static_cast<const wchar_t*>(environment);
    const size_t key_len = wcslen(kManagedLaunchMarkerKey);
    while (*cursor)
    {
        const size_t len = wcslen(cursor);
        if (len > key_len &&
            _wcsnicmp(cursor, kManagedLaunchMarkerKey, key_len) == 0 &&
            cursor[key_len] == L'=' &&
            wcscmp(cursor + key_len + 1, L"1") == 0)
        {
            return true;
        }
        cursor += len + 1;
    }
    return false;
}

BOOL HandleChildCreation(
    bool use_internal,
    HANDLE user_token,
    LPCWSTR application_name,
    LPWSTR command_line,
    LPSECURITY_ATTRIBUTES process_attributes,
    LPSECURITY_ATTRIBUTES thread_attributes,
    BOOL inherit_handles,
    DWORD creation_flags,
    LPVOID environment,
    LPCWSTR current_directory,
    LPSTARTUPINFOW startup_info,
    LPPROCESS_INFORMATION process_info,
    PHANDLE restricted_token)
{
    // 嵌套启动了另一个由 ProxyLauncher 管理的进程：尊重其自带的新环境与注入流程，不覆盖也不重复注入
    if (HasManagedLaunchOverride(environment, creation_flags))
    {
        if (use_internal)
        {
            return RealCreateProcessInternalW(
                user_token,
                application_name,
                command_line,
                process_attributes,
                thread_attributes,
                inherit_handles,
                creation_flags,
                environment,
                current_directory,
                startup_info,
                process_info,
                restricted_token);
        }
        return RealCreateProcessW(
            application_name,
            command_line,
            process_attributes,
            thread_attributes,
            inherit_handles,
            creation_flags,
            environment,
            current_directory,
            startup_info,
            process_info);
    }

    // Chromium/Edge/WebView2 沙箱 Broker 通过 CreateProcessAsUserW (user_token != nullptr) 创建受限令牌子进程
    // （如 renderer / StorageService / gpu-process），并在返回后立即对其执行 DisableAppHelp 与 ntdll 拦截器补丁。
    // 此类沙箱子进程在远程线程注入下会触发 SBOX_ERROR_DISABLING_APPHELP 或主线程未初始化前崩死；
    // 除明确需要透明代理的 NetworkService 外，直接原样透传以保持沙箱完整性。
    if (use_internal && (user_token != nullptr || restricted_token != nullptr))
    {
        const bool is_network_service = g_config.transparent_proxy_enabled &&
            command_line != nullptr &&
            wcsstr(command_line, L"network.mojom.NetworkService") != nullptr;
        if (!is_network_service)
        {
            return RealCreateProcessInternalW(
                user_token,
                application_name,
                command_line,
                process_attributes,
                thread_attributes,
                inherit_handles,
                creation_flags,
                environment,
                current_directory,
                startup_info,
                process_info,
                restricted_token);
        }
    }

    const bool caller_suspended = (creation_flags & CREATE_SUSPENDED) != 0;

    // 检查并在创建期间临时剥离 CIG (BLOCK_NON_MICROSOFT_BINARIES)
    SIZE_T policy_size = 0;
    DWORD64* policy_ptr = DeferredMitigation::FindMitigationPolicyInStartupInfo(startup_info, &policy_size);
    DeferredMitigation::ScopedMitigationDeferral cig_deferral(policy_ptr, policy_size);

    std::vector<wchar_t> child_env;
    LPVOID effective_env = environment;
    DWORD effective_flags = creation_flags;
    if (!BuildChildEnvironment(
            environment,
            effective_flags,
            cig_deferral.IsDeferred(),
            cig_deferral.DeferredSignatureFlags(),
            child_env,
            &effective_env))
    {
        return FALSE;
    }

    BOOL created = FALSE;
    if (use_internal)
    {
        created = RealCreateProcessInternalW(
            user_token,
            application_name,
            command_line,
            process_attributes,
            thread_attributes,
            inherit_handles,
            effective_flags | CREATE_SUSPENDED,
            effective_env,
            current_directory,
            startup_info,
            process_info,
            restricted_token);
    }
    else
    {
        created = RealCreateProcessW(
            application_name,
            command_line,
            process_attributes,
            thread_attributes,
            inherit_handles,
            effective_flags | CREATE_SUSPENDED,
            effective_env,
            current_directory,
            startup_info,
            process_info);
    }

    // 子进程已创建（或失败），立即恢复调用方属性列表内存中的原始策略值
    cig_deferral.Restore();
    if (!created)
    {
        return FALSE;
    }

    // 调用方主动以 CREATE_SUSPENDED 启动子进程（如 Chromium/Edge/WebView2 沙箱 Broker）时，
    // 禁止在 CreateProcess 返回前执行 CreateRemoteThread，以免提前运行 LdrInitializeThunk
    // 导致 DisableAppHelp / ntdll 拦截器初始化失败（SBOX_ERROR_DISABLING_APPHELP）。
    // 将其登记后延后到 ResumeThread 时再注入；若未能挂接 ResumeThread 则仅在非受限令牌子进程上立即注入。
    if (caller_suspended && RealResumeThread && process_info && process_info->dwThreadId != 0)
    {
        PendingSuspendedChild pending{};
        pending.pid = process_info->dwProcessId;
        pending.has_user_token = (user_token != nullptr) || (restricted_token != nullptr);
        pending.cig_deferred = cig_deferral.IsDeferred();
        if (application_name && application_name[0] != L'\0')
        {
            pending.target_desc = application_name;
        }
        else if (command_line && command_line[0] != L'\0')
        {
            pending.target_desc = command_line;
        }
        else
        {
            pending.target_desc = L"(null)";
        }

        AcquireSRWLockExclusive(&g_pending_lock);
        if (g_pending_children.size() > 256)
        {
            g_pending_children.clear();
        }
        g_pending_children[process_info->dwThreadId] = std::move(pending);
        g_pending_count.store(g_pending_children.size(), std::memory_order_release);
        ReleaseSRWLockExclusive(&g_pending_lock);
        return TRUE;
    }

    const InjectionResult injection = InjectChildProcess(process_info->hProcess, process_info->dwProcessId);
    if (!injection.succeeded)
    {
        wchar_t detail[1024]{};
        StringCchPrintfW(
            detail,
            ARRAYSIZE(detail),
            L"child injection failed (%s) childPid=%lu cigDeferred=%d remoteExit=0x%08lX app=%s",
            g_config.strict_child_injection ? L"terminated" : L"continued",
            process_info->dwProcessId,
            cig_deferral.IsDeferred() ? 1 : 0,
            injection.remote_exit_code,
            application_name ? application_name : (command_line ? command_line : L"(null)"));
        LogDiagnostic(injection.stage, injection.error, detail);

        if (g_config.strict_child_injection)
        {
            TerminateProcess(process_info->hProcess, ERROR_DLL_INIT_FAILED);
            CloseHandle(process_info->hThread);
            CloseHandle(process_info->hProcess);
            ZeroMemory(process_info, sizeof(*process_info));
            SetLastError(ERROR_DLL_INIT_FAILED);
            return FALSE;
        }
    }

    if (!caller_suspended && ResumeThread(process_info->hThread) == static_cast<DWORD>(-1))
    {
        const DWORD resume_err = GetLastError();
        TerminateProcess(process_info->hProcess, ERROR_DLL_INIT_FAILED);
        CloseHandle(process_info->hThread);
        CloseHandle(process_info->hProcess);
        ZeroMemory(process_info, sizeof(*process_info));
        SetLastError(resume_err);
        return FALSE;
    }

    return TRUE;
}

DWORD WINAPI HookResumeThread(HANDLE hThread)
{
    if (g_pending_count.load(std::memory_order_acquire) > 0 && hThread)
    {
        const DWORD tid = GetThreadId(hThread);
        if (tid != 0)
        {
            PendingSuspendedChild pending{};
            bool found = false;
            AcquireSRWLockExclusive(&g_pending_lock);
            auto it = g_pending_children.find(tid);
            if (it != g_pending_children.end())
            {
                pending = std::move(it->second);
                g_pending_children.erase(it);
                g_pending_count.store(g_pending_children.size(), std::memory_order_release);
                found = true;
            }
            ReleaseSRWLockExclusive(&g_pending_lock);

            if (found)
            {
                // 对使用受限/沙箱令牌（CreateProcessAsUserW）创建的子进程（如 WebView2 renderer / StorageService），
                // 若此时已完成沙箱 ntdll 拦截器布置，仍尝试注入；但沙箱受限进程若因 ACG/受限令牌失败，
                // 避免在 ResumeThread 阶段误杀沙箱渲染或存储进程。
                const DWORD access = PROCESS_CREATE_THREAD | PROCESS_QUERY_LIMITED_INFORMATION |
                    PROCESS_VM_OPERATION | PROCESS_VM_WRITE | PROCESS_VM_READ | PROCESS_TERMINATE;
                HANDLE proc = OpenProcess(access, FALSE, pending.pid);
                if (!proc)
                {
                    proc = OpenProcess(
                        PROCESS_CREATE_THREAD | PROCESS_QUERY_LIMITED_INFORMATION |
                            PROCESS_VM_OPERATION | PROCESS_VM_WRITE | PROCESS_VM_READ,
                        FALSE,
                        pending.pid);
                }

                if (proc)
                {
                    const InjectionResult injection = InjectChildProcess(proc, pending.pid);
                    if (!injection.succeeded)
                    {
                        const bool should_terminate = g_config.strict_child_injection && !pending.has_user_token;
                        wchar_t detail[1024]{};
                        StringCchPrintfW(
                            detail,
                            ARRAYSIZE(detail),
                            L"deferred child injection failed (%s) childPid=%lu userToken=%d cigDeferred=%d remoteExit=0x%08lX app=%s",
                            should_terminate ? L"terminated" : L"continued",
                            pending.pid,
                            pending.has_user_token ? 1 : 0,
                            pending.cig_deferred ? 1 : 0,
                            injection.remote_exit_code,
                            pending.target_desc.c_str());
                        LogDiagnostic(injection.stage, injection.error, detail);

                        if (should_terminate)
                        {
                            TerminateProcess(proc, ERROR_DLL_INIT_FAILED);
                            CloseHandle(proc);
                            SetLastError(ERROR_DLL_INIT_FAILED);
                            return static_cast<DWORD>(-1);
                        }
                    }
                    CloseHandle(proc);
                }
                else
                {
                    LogDiagnostic(L"OpenProcess(DeferredResume)", GetLastError(), pending.target_desc.c_str());
                }
            }
        }
    }
    return RealResumeThread(hThread);
}

BOOL WINAPI HookCreateProcessInternalW(
    HANDLE hUserToken,
    LPCWSTR lpApplicationName,
    LPWSTR lpCommandLine,
    LPSECURITY_ATTRIBUTES lpProcessAttributes,
    LPSECURITY_ATTRIBUTES lpThreadAttributes,
    BOOL bInheritHandles,
    DWORD dwCreationFlags,
    LPVOID lpEnvironment,
    LPCWSTR lpCurrentDirectory,
    LPSTARTUPINFOW lpStartupInfo,
    LPPROCESS_INFORMATION lpProcessInformation,
    PHANDLE hRestrictedUserToken)
{
    return HandleChildCreation(
        true,
        hUserToken,
        lpApplicationName,
        lpCommandLine,
        lpProcessAttributes,
        lpThreadAttributes,
        bInheritHandles,
        dwCreationFlags,
        lpEnvironment,
        lpCurrentDirectory,
        lpStartupInfo,
        lpProcessInformation,
        hRestrictedUserToken);
}

BOOL WINAPI HookCreateProcessW(
    LPCWSTR lpApplicationName,
    LPWSTR lpCommandLine,
    LPSECURITY_ATTRIBUTES lpProcessAttributes,
    LPSECURITY_ATTRIBUTES lpThreadAttributes,
    BOOL bInheritHandles,
    DWORD dwCreationFlags,
    LPVOID lpEnvironment,
    LPCWSTR lpCurrentDirectory,
    LPSTARTUPINFOW lpStartupInfo,
    LPPROCESS_INFORMATION lpProcessInformation)
{
    return HandleChildCreation(
        false,
        nullptr,
        lpApplicationName,
        lpCommandLine,
        lpProcessAttributes,
        lpThreadAttributes,
        bInheritHandles,
        dwCreationFlags,
        lpEnvironment,
        lpCurrentDirectory,
        lpStartupInfo,
        lpProcessInformation,
        nullptr);
}

}  // namespace

void LoadProcessAndProxyConfig()
{
    // 消费并清除宿主启动标记，防止子进程复制父环境块时误触发 HasManagedLaunchOverride 跳过注入
    SetEnvironmentVariableW(kManagedLaunchMarkerKey, nullptr);

    g_config.strict_child_injection = ReadBoolEnvironment(L"CPL_SPOOF_STRICT_CHILD_INJECTION", true);
    ReadEnvironment(L"CPL_HOOK_DLL_X64", g_config.hook_dll_x64, ARRAYSIZE(g_config.hook_dll_x64));
    ReadEnvironment(L"CPL_HOOK_DLL_X86", g_config.hook_dll_x86, ARRAYSIZE(g_config.hook_dll_x86));
    ReadEnvironment(L"CPL_INJECTOR_X64", g_config.injector_x64, ARRAYSIZE(g_config.injector_x64));
    ReadEnvironment(L"CPL_INJECTOR_X86", g_config.injector_x86, ARRAYSIZE(g_config.injector_x86));

    // 若未显式传入同架构 DLL 路径，使用当前模块自身路径兜底
#ifdef _WIN64
    if (g_config.hook_dll_x64[0] == L'\0')
    {
        StringCchCopyW(g_config.hook_dll_x64, ARRAYSIZE(g_config.hook_dll_x64), g_config.current_dll_path);
    }
#else
    if (g_config.hook_dll_x86[0] == L'\0')
    {
        StringCchCopyW(g_config.hook_dll_x86, ARRAYSIZE(g_config.hook_dll_x86), g_config.current_dll_path);
    }
#endif

    // 透明代理基础配置解析（Phase 2 完整消费）
    wchar_t proxy_mode[32]{};
    if (ReadEnvironment(L"CPL_PROXY_MODE", proxy_mode, ARRAYSIZE(proxy_mode)) &&
        _wcsicmp(proxy_mode, L"transparent") == 0)
    {
        wchar_t port_buf[16]{};
        if (ReadEnvironment(L"CPL_RELAY_PORT", port_buf, ARRAYSIZE(port_buf)))
        {
            const unsigned long port = wcstoul(port_buf, nullptr, 10);
            if (port > 0 && port <= 65535)
            {
                g_config.relay_port = static_cast<uint16_t>(port);
                g_config.transparent_proxy_enabled = true;
            }
        }
    }

    ReadEnvironment(L"CPL_CONTROL_PIPE", g_config.control_pipe, ARRAYSIZE(g_config.control_pipe));
    wchar_t session_w[128]{};
    if (ReadEnvironment(L"CPL_SESSION_ID", session_w, ARRAYSIZE(session_w)))
    {
        WideCharToMultiByte(CP_UTF8, 0, session_w, -1, g_config.session_id, sizeof(g_config.session_id), nullptr, nullptr);
    }

    g_config.remote_dns_fakeip = ReadBoolEnvironment(L"CPL_REMOTE_DNS", true);
    g_config.block_udp = ReadBoolEnvironment(L"CPL_BLOCK_UDP", true);
    g_config.block_ipv6 = ReadBoolEnvironment(L"CPL_BLOCK_IPV6", true);

    wchar_t fake_net[32]{};
    if (ReadEnvironment(L"CPL_FAKEIP_NET", fake_net, ARRAYSIZE(fake_net)))
    {
        g_config.fakeip_net_host = wcstoul(fake_net, nullptr, 10);
    }
    wchar_t fake_mask[32]{};
    if (ReadEnvironment(L"CPL_FAKEIP_MASK", fake_mask, ARRAYSIZE(fake_mask)))
    {
        g_config.fakeip_mask_host = wcstoul(fake_mask, nullptr, 10);
    }
}

bool g_process_hooks_installed = false;

bool AttachProcessHooks()
{
    if (g_process_hooks_installed)
    {
        return true;
    }
    // 挂接 ResumeThread 以延迟注入调用方以 CREATE_SUSPENDED 启动的子进程（兼容 Chromium/WebView2 沙箱）
    HMODULE kernelbase = GetModuleHandleW(L"kernelbase.dll");
    FARPROC resume_proc = kernelbase ? GetProcAddress(kernelbase, "ResumeThread") : nullptr;
    if (!resume_proc)
    {
        HMODULE kernel32 = GetModuleHandleW(L"kernel32.dll");
        resume_proc = kernel32 ? GetProcAddress(kernel32, "ResumeThread") : nullptr;
    }
    if (resume_proc)
    {
        RealResumeThread = reinterpret_cast<decltype(&ResumeThread)>(resume_proc);
        const LONG resume_status = DetourAttach(
            reinterpret_cast<PVOID*>(&RealResumeThread),
            reinterpret_cast<PVOID>(HookResumeThread));
        if (resume_status != NO_ERROR)
        {
            LogDiagnostic(L"DetourAttach(ResumeThread)", static_cast<DWORD>(resume_status), L"resume hook attach failed");
            RealResumeThread = nullptr;
        }
    }

    // 优先挂接底层 kernelbase!CreateProcessInternalW 以统一覆盖 CreateProcessA/W/AsUser
    FARPROC proc = kernelbase ? GetProcAddress(kernelbase, "CreateProcessInternalW") : nullptr;
    if (proc)
    {
        RealCreateProcessInternalW = reinterpret_cast<CreateProcessInternalWFn>(proc);
        const LONG status = DetourAttach(
            reinterpret_cast<PVOID*>(&RealCreateProcessInternalW),
            reinterpret_cast<PVOID>(HookCreateProcessInternalW));
        if (status == NO_ERROR)
        {
            g_process_hooks_installed = true;
            return true;
        }
        LogDiagnostic(L"DetourAttach(CreateProcessInternalW)", static_cast<DWORD>(status), L"fallback to CreateProcessW");
        RealCreateProcessInternalW = nullptr;
    }

    HMODULE kernel32 = GetModuleHandleW(L"kernel32.dll");
    FARPROC cpw = kernel32 ? GetProcAddress(kernel32, "CreateProcessW") : nullptr;
    if (!cpw)
    {
        LogDiagnostic(L"GetProcAddress(CreateProcessW)", GetLastError(), L"process hook export not found");
        return false;
    }
    RealCreateProcessW = reinterpret_cast<decltype(&CreateProcessW)>(cpw);
    const LONG status = DetourAttach(
        reinterpret_cast<PVOID*>(&RealCreateProcessW),
        reinterpret_cast<PVOID>(HookCreateProcessW));
    if (status != NO_ERROR)
    {
        LogDiagnostic(L"DetourAttach(CreateProcessW)", static_cast<DWORD>(status), L"process hook attach failed");
        return false;
    }
    g_process_hooks_installed = true;
    return true;
}

bool IsProcessHooksInstalled()
{
    return g_process_hooks_installed;
}

void MarkProcessHooksInstalled()
{
    g_process_hooks_installed = true;
}

void SetProcessHookEnvFromConfig()
{
    if (g_config.hook_dll_x64[0]) SetEnvironmentVariableW(L"CPL_HOOK_DLL_X64", g_config.hook_dll_x64);
    if (g_config.hook_dll_x86[0]) SetEnvironmentVariableW(L"CPL_HOOK_DLL_X86", g_config.hook_dll_x86);
    if (g_config.injector_x64[0]) SetEnvironmentVariableW(L"CPL_INJECTOR_X64", g_config.injector_x64);
    if (g_config.injector_x86[0]) SetEnvironmentVariableW(L"CPL_INJECTOR_X86", g_config.injector_x86);
    if (g_config.transparent_proxy_enabled)
    {
        SetEnvironmentVariableW(L"CPL_PROXY_MODE", L"transparent");
        wchar_t buf[32]{};
        StringCchPrintfW(buf, ARRAYSIZE(buf), L"%u", static_cast<unsigned>(g_config.relay_port));
        SetEnvironmentVariableW(L"CPL_RELAY_PORT", buf);
        SetEnvironmentVariableW(L"CPL_CONTROL_PIPE", g_config.control_pipe);
        wchar_t sid_w[128]{};
        MultiByteToWideChar(CP_UTF8, 0, g_config.session_id, -1, sid_w, ARRAYSIZE(sid_w));
        SetEnvironmentVariableW(L"CPL_SESSION_ID", sid_w);
        SetEnvironmentVariableW(L"CPL_REMOTE_DNS", g_config.remote_dns_fakeip ? L"1" : L"0");
        SetEnvironmentVariableW(L"CPL_BLOCK_UDP", g_config.block_udp ? L"1" : L"0");
        SetEnvironmentVariableW(L"CPL_BLOCK_IPV6", g_config.block_ipv6 ? L"1" : L"0");
        StringCchPrintfW(buf, ARRAYSIZE(buf), L"%lu", static_cast<unsigned long>(g_config.fakeip_net_host));
        SetEnvironmentVariableW(L"CPL_FAKEIP_NET", buf);
        StringCchPrintfW(buf, ARRAYSIZE(buf), L"%lu", static_cast<unsigned long>(g_config.fakeip_mask_host));
        SetEnvironmentVariableW(L"CPL_FAKEIP_MASK", buf);
    }
}

}  // namespace HookCore

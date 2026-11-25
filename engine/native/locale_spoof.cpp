#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <winnls.h>
#include <timezoneapi.h>
#include <strsafe.h>

#include <string>
#include <vector>

#include "third_party/minhook/include/MinHook.h"

namespace {

// BEGIN | Codex | locale spoof | Share the inherited spoof environment keys across filtering and rebuilding.
constexpr const wchar_t* kSpoofEnvironmentKeys[] = {
    L"CPL_SPOOF_TIMEZONE", L"CPL_SPOOF_WINDOWS_TZ", L"CPL_SPOOF_TERRITORY",
    L"CPL_SPOOF_LANGUAGE", L"CPL_SPOOF_DLL", L"CPL_SPOOF_STRICT_CHILD_INJECTION",
    L"TZ", L"LANG", L"LC_ALL", L"LANGUAGE"
};
// END

DYNAMIC_TIME_ZONE_INFORMATION g_zone{};
wchar_t g_language[LOCALE_NAME_MAX_LENGTH]{};
LCID g_lcid = 0;
LANGID g_langid = 0;
wchar_t g_dll_path[MAX_PATH]{};
bool g_timezone_enabled = false;
bool g_language_enabled = false;
// BEGIN | Codex | locale spoof | Allow protected Electron children to continue when explicitly configured fail-open.
bool g_strict_child_injection = true;
// END

decltype(&GetTimeZoneInformationForYear) RealGetTimeZoneInformationForYear = nullptr;
decltype(&SystemTimeToTzSpecificLocalTime) RealSystemTimeToTzSpecificLocalTime = nullptr;
decltype(&SystemTimeToTzSpecificLocalTimeEx) RealSystemTimeToTzSpecificLocalTimeEx = nullptr;
decltype(&TzSpecificLocalTimeToSystemTime) RealTzSpecificLocalTimeToSystemTime = nullptr;
decltype(&TzSpecificLocalTimeToSystemTimeEx) RealTzSpecificLocalTimeToSystemTimeEx = nullptr;
decltype(&GetLocaleInfoEx) RealGetLocaleInfoEx = nullptr;
decltype(&GetLocaleInfoW) RealGetLocaleInfoW = nullptr;
decltype(&CreateProcessW) RealCreateProcessW = nullptr;

void Log(const wchar_t* message) {
    wchar_t output[640]{};
    StringCchPrintfW(output, ARRAYSIZE(output), L"[locale-spoof pid=%lu] %s\n", GetCurrentProcessId(), message);
    OutputDebugStringW(output);

    wchar_t path[MAX_PATH]{};
    StringCchCopyW(path, ARRAYSIZE(path), g_dll_path);
    wchar_t* slash = wcsrchr(path, L'\\');
    if (slash) {
        StringCchCopyW(slash + 1, ARRAYSIZE(path) - static_cast<size_t>(slash + 1 - path), L"locale-spoof.log");
        HANDLE file = CreateFileW(path, FILE_APPEND_DATA, FILE_SHARE_READ | FILE_SHARE_WRITE, nullptr, OPEN_ALWAYS, FILE_ATTRIBUTE_NORMAL, nullptr);
        if (file != INVALID_HANDLE_VALUE) {
            int bytes_needed = WideCharToMultiByte(CP_UTF8, 0, output, -1, nullptr, 0, nullptr, nullptr);
            if (bytes_needed > 1) {
                char buffer[2048]{};
                if (bytes_needed <= static_cast<int>(ARRAYSIZE(buffer))) {
                    WideCharToMultiByte(CP_UTF8, 0, output, -1, buffer, bytes_needed, nullptr, nullptr);
                    DWORD written = 0;
                    WriteFile(file, buffer, static_cast<DWORD>(bytes_needed - 1), &written, nullptr);
                }
            }
            CloseHandle(file);
        }
    }
}

bool ReadEnvironment(const wchar_t* name, wchar_t* value, DWORD capacity) {
    DWORD length = GetEnvironmentVariableW(name, value, capacity);
    return length > 0 && length < capacity;
}

// BEGIN | Codex | locale spoof | Read the launcher-selected child injection failure policy.
void LoadChildInjectionMode() {
    wchar_t value[16]{};
    if (!ReadEnvironment(L"CPL_SPOOF_STRICT_CHILD_INJECTION", value, ARRAYSIZE(value))) return;
    g_strict_child_injection = _wcsicmp(value, L"0") != 0 && _wcsicmp(value, L"false") != 0;
}
// END

bool LoadConfiguredTimeZone() {
    wchar_t requested[128]{};
    if (!ReadEnvironment(L"CPL_SPOOF_WINDOWS_TZ", requested, ARRAYSIZE(requested))) {
        return true;
    }
    for (DWORD index = 0;; ++index) {
        DYNAMIC_TIME_ZONE_INFORMATION candidate{};
        DWORD result = EnumDynamicTimeZoneInformation(index, &candidate);
        if (result == ERROR_NO_MORE_ITEMS) {
            break;
        }
        if (result != ERROR_SUCCESS) {
            Log(L"EnumDynamicTimeZoneInformation failed");
            return false;
        }
        if (_wcsicmp(candidate.TimeZoneKeyName, requested) == 0) {
            g_zone = candidate;
            g_timezone_enabled = true;
            return true;
        }
    }
    Log(L"configured Windows timezone was not found");
    return false;
}

bool LoadConfiguredLanguage() {
    if (!ReadEnvironment(L"CPL_SPOOF_LANGUAGE", g_language, ARRAYSIZE(g_language))) {
        return true;
    }
    g_lcid = LocaleNameToLCID(g_language, LOCALE_ALLOW_NEUTRAL_NAMES);
    if (!g_lcid) {
        Log(L"configured locale is not supported by Windows");
        return false;
    }
    g_langid = LANGIDFROMLCID(g_lcid);
    g_language_enabled = true;
    return true;
}

DWORD ZoneIDForUTC(const SYSTEMTIME& utc) {
    SYSTEMTIME local{};
    if (!RealSystemTimeToTzSpecificLocalTimeEx(&g_zone, &utc, &local)) {
        return TIME_ZONE_ID_UNKNOWN;
    }
    FILETIME utc_file{}, local_file{};
    if (!SystemTimeToFileTime(&utc, &utc_file) || !SystemTimeToFileTime(&local, &local_file)) {
        return TIME_ZONE_ID_UNKNOWN;
    }
    ULARGE_INTEGER utc_ticks{}, local_ticks{};
    utc_ticks.LowPart = utc_file.dwLowDateTime;
    utc_ticks.HighPart = utc_file.dwHighDateTime;
    local_ticks.LowPart = local_file.dwLowDateTime;
    local_ticks.HighPart = local_file.dwHighDateTime;
    LONGLONG offset_minutes = (static_cast<LONGLONG>(local_ticks.QuadPart) - static_cast<LONGLONG>(utc_ticks.QuadPart)) / 600000000LL;
    LONG effective_bias = static_cast<LONG>(-offset_minutes);
    if (g_zone.DaylightDate.wMonth && effective_bias == g_zone.Bias + g_zone.DaylightBias) {
        return TIME_ZONE_ID_DAYLIGHT;
    }
    if (effective_bias == g_zone.Bias + g_zone.StandardBias) {
        return TIME_ZONE_ID_STANDARD;
    }
    return TIME_ZONE_ID_UNKNOWN;
}

DWORD WINAPI HookGetDynamicTimeZoneInformation(PDYNAMIC_TIME_ZONE_INFORMATION info) {
    if (!info) {
        SetLastError(ERROR_INVALID_PARAMETER);
        return TIME_ZONE_ID_INVALID;
    }
    *info = g_zone;
    SYSTEMTIME now{};
    GetSystemTime(&now);
    return ZoneIDForUTC(now);
}

DWORD WINAPI HookGetTimeZoneInformation(LPTIME_ZONE_INFORMATION info) {
    if (!info) {
        SetLastError(ERROR_INVALID_PARAMETER);
        return TIME_ZONE_ID_INVALID;
    }
    SYSTEMTIME now{};
    GetSystemTime(&now);
    if (!RealGetTimeZoneInformationForYear(now.wYear, &g_zone, info)) {
        return TIME_ZONE_ID_INVALID;
    }
    return ZoneIDForUTC(now);
}

BOOL WINAPI HookGetTimeZoneInformationForYear(USHORT year, PDYNAMIC_TIME_ZONE_INFORMATION, LPTIME_ZONE_INFORMATION info) {
    return RealGetTimeZoneInformationForYear(year, &g_zone, info);
}

VOID WINAPI HookGetLocalTime(LPSYSTEMTIME local_time) {
    SYSTEMTIME utc{};
    GetSystemTime(&utc);
    if (!RealSystemTimeToTzSpecificLocalTimeEx(&g_zone, &utc, local_time)) {
        *local_time = utc;
    }
}

BOOL WINAPI HookSystemTimeToTzSpecificLocalTime(const TIME_ZONE_INFORMATION* zone, const SYSTEMTIME* utc, LPSYSTEMTIME local) {
    if (zone) {
        return RealSystemTimeToTzSpecificLocalTime(zone, utc, local);
    }
    SYSTEMTIME current{};
    GetSystemTime(&current);
    TIME_ZONE_INFORMATION yearly{};
    if (!RealGetTimeZoneInformationForYear(current.wYear, &g_zone, &yearly)) {
        return FALSE;
    }
    return RealSystemTimeToTzSpecificLocalTime(&yearly, utc, local);
}

BOOL WINAPI HookSystemTimeToTzSpecificLocalTimeEx(const DYNAMIC_TIME_ZONE_INFORMATION* zone, const SYSTEMTIME* utc, LPSYSTEMTIME local) {
    return RealSystemTimeToTzSpecificLocalTimeEx(zone ? zone : &g_zone, utc, local);
}

BOOL WINAPI HookTzSpecificLocalTimeToSystemTime(const TIME_ZONE_INFORMATION* zone, const SYSTEMTIME* local, LPSYSTEMTIME utc) {
    if (zone) {
        return RealTzSpecificLocalTimeToSystemTime(zone, local, utc);
    }
    SYSTEMTIME current{};
    GetSystemTime(&current);
    TIME_ZONE_INFORMATION yearly{};
    if (!RealGetTimeZoneInformationForYear(current.wYear, &g_zone, &yearly)) {
        return FALSE;
    }
    return RealTzSpecificLocalTimeToSystemTime(&yearly, local, utc);
}

BOOL WINAPI HookTzSpecificLocalTimeToSystemTimeEx(const DYNAMIC_TIME_ZONE_INFORMATION* zone, const SYSTEMTIME* local, LPSYSTEMTIME utc) {
    return RealTzSpecificLocalTimeToSystemTimeEx(zone ? zone : &g_zone, local, utc);
}

int CopyLocaleName(LPWSTR output, int capacity) {
    int required = static_cast<int>(wcslen(g_language) + 1);
    if (!output || capacity < required) {
        SetLastError(ERROR_INSUFFICIENT_BUFFER);
        return 0;
    }
    StringCchCopyW(output, static_cast<size_t>(capacity), g_language);
    return required;
}

int WINAPI HookGetUserDefaultLocaleName(LPWSTR output, int capacity) { return CopyLocaleName(output, capacity); }
int WINAPI HookGetSystemDefaultLocaleName(LPWSTR output, int capacity) { return CopyLocaleName(output, capacity); }
LCID WINAPI HookGetUserDefaultLCID() { return g_lcid; }
LCID WINAPI HookGetSystemDefaultLCID() { return g_lcid; }
LCID WINAPI HookGetThreadLocale() { return g_lcid; }
LANGID WINAPI HookGetUserDefaultLangID() { return g_langid; }
LANGID WINAPI HookGetSystemDefaultLangID() { return g_langid; }
LANGID WINAPI HookGetUserDefaultUILanguage() { return g_langid; }
LANGID WINAPI HookGetSystemDefaultUILanguage() { return g_langid; }
LANGID WINAPI HookGetThreadUILanguage() { return g_langid; }

BOOL CopyPreferredLanguages(PULONG count, PZZWSTR buffer, PULONG chars) {
    if (!count || !chars) {
        SetLastError(ERROR_INVALID_PARAMETER);
        return FALSE;
    }
    ULONG required = static_cast<ULONG>(wcslen(g_language) + 2);
    *count = 1;
    if (!buffer || *chars < required) {
        *chars = required;
        if (!buffer) {
            return TRUE;
        }
        SetLastError(ERROR_INSUFFICIENT_BUFFER);
        return FALSE;
    }
    StringCchCopyW(buffer, *chars, g_language);
    buffer[wcslen(g_language) + 1] = L'\0';
    *chars = required;
    return TRUE;
}

BOOL WINAPI HookGetUserPreferredUILanguages(DWORD, PULONG count, PZZWSTR buffer, PULONG chars) {
    return CopyPreferredLanguages(count, buffer, chars);
}
BOOL WINAPI HookGetSystemPreferredUILanguages(DWORD, PULONG count, PZZWSTR buffer, PULONG chars) {
    return CopyPreferredLanguages(count, buffer, chars);
}
BOOL WINAPI HookGetThreadPreferredUILanguages(DWORD, PULONG count, PZZWSTR buffer, PULONG chars) {
    return CopyPreferredLanguages(count, buffer, chars);
}

int WINAPI HookGetLocaleInfoEx(LPCWSTR locale, LCTYPE type, LPWSTR data, int capacity) {
    return RealGetLocaleInfoEx(locale ? locale : g_language, type, data, capacity);
}

int WINAPI HookGetLocaleInfoW(LCID locale, LCTYPE type, LPWSTR data, int capacity) {
    if (locale == LOCALE_USER_DEFAULT || locale == LOCALE_SYSTEM_DEFAULT) {
        locale = g_lcid;
    }
    return RealGetLocaleInfoW(locale, type, data, capacity);
}

// BEGIN | Codex | locale spoof | Preserve the exact remote-injection failure for actionable child-process diagnostics.
struct InjectionResult {
    bool succeeded = false;
    const wchar_t* stage = L"unknown";
    DWORD error = ERROR_SUCCESS;
    DWORD wait_result = WAIT_OBJECT_0;
    DWORD remote_exit_code = 0;
};

InjectionResult InjectLibrary(HANDLE process) {
    InjectionResult result{};
    const SIZE_T bytes = (wcslen(g_dll_path) + 1) * sizeof(wchar_t);
    void* remote = VirtualAllocEx(process, nullptr, bytes, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
    if (!remote) {
        result.stage = L"VirtualAllocEx";
        result.error = GetLastError();
        return result;
    }
    if (!WriteProcessMemory(process, remote, g_dll_path, bytes, nullptr)) {
        result.stage = L"WriteProcessMemory";
        result.error = GetLastError();
        VirtualFreeEx(process, remote, 0, MEM_RELEASE);
        return result;
    }
    HANDLE thread = CreateRemoteThread(process, nullptr, 0,
        reinterpret_cast<LPTHREAD_START_ROUTINE>(LoadLibraryW), remote, 0, nullptr);
    if (!thread) {
        result.stage = L"CreateRemoteThread";
        result.error = GetLastError();
        VirtualFreeEx(process, remote, 0, MEM_RELEASE);
        return result;
    }
    result.wait_result = WaitForSingleObject(thread, 15000);
    if (result.wait_result != WAIT_OBJECT_0) {
        result.stage = L"WaitForSingleObject";
        result.error = result.wait_result == WAIT_FAILED ? GetLastError() : ERROR_TIMEOUT;
        CloseHandle(thread);
        VirtualFreeEx(process, remote, 0, MEM_RELEASE);
        return result;
    }
    if (!GetExitCodeThread(thread, &result.remote_exit_code)) {
        result.stage = L"GetExitCodeThread";
        result.error = GetLastError();
        CloseHandle(thread);
        VirtualFreeEx(process, remote, 0, MEM_RELEASE);
        return result;
    }
    CloseHandle(thread);
    VirtualFreeEx(process, remote, 0, MEM_RELEASE);
    if (!result.remote_exit_code) {
        result.stage = L"LoadLibraryW/DllMain";
        result.error = ERROR_DLL_INIT_FAILED;
        return result;
    }
    result.succeeded = true;
    result.stage = L"complete";
    return result;
}
// END

// BEGIN | Codex | locale spoof | Filter exactly the keys rebuilt for custom child environments.
bool IsSpoofEnvironmentEntry(const wchar_t* entry) {
    const wchar_t* equals = wcschr(entry, L'=');
    if (!equals) return false;
    size_t length = static_cast<size_t>(equals - entry);
    for (const wchar_t* key : kSpoofEnvironmentKeys) {
        if (wcslen(key) == length && _wcsnicmp(entry, key, length) == 0) return true;
    }
    return false;
}

// END

void AppendCurrentEnvironment(std::vector<wchar_t>& block, const wchar_t* key) {
    wchar_t value[512]{};
    DWORD length = GetEnvironmentVariableW(key, value, ARRAYSIZE(value));
    if (!length || length >= ARRAYSIZE(value)) return;
    std::wstring entry = std::wstring(key) + L"=" + value;
    block.insert(block.end(), entry.begin(), entry.end());
    block.push_back(L'\0');
}

bool BuildChildEnvironment(LPVOID original, DWORD flags, std::vector<wchar_t>& block, LPVOID* result) {
    *result = original;
    if (!original) return true;
    if ((flags & CREATE_UNICODE_ENVIRONMENT) == 0) {
        SetLastError(ERROR_NOT_SUPPORTED);
        Log(L"custom ANSI child environment is not supported in fail-closed spoof mode");
        return false;
    }
    const wchar_t* cursor = static_cast<const wchar_t*>(original);
    while (*cursor) {
        size_t length = wcslen(cursor);
        if (!IsSpoofEnvironmentEntry(cursor)) {
            block.insert(block.end(), cursor, cursor + length + 1);
        }
        cursor += length + 1;
    }
    // BEGIN | Codex | locale spoof | Rebuild child overrides from the same key list used to filter them.
    for (const wchar_t* key : kSpoofEnvironmentKeys) AppendCurrentEnvironment(block, key);
    // END
    block.push_back(L'\0');
    *result = block.data();
    return true;
}

BOOL WINAPI HookCreateProcessW(LPCWSTR application_name, LPWSTR command_line,
    LPSECURITY_ATTRIBUTES process_attributes, LPSECURITY_ATTRIBUTES thread_attributes,
    BOOL inherit_handles, DWORD creation_flags, LPVOID environment, LPCWSTR current_directory,
    LPSTARTUPINFOW startup_info, LPPROCESS_INFORMATION process_info) {
    const bool caller_suspended = (creation_flags & CREATE_SUSPENDED) != 0;
    std::vector<wchar_t> child_environment;
    LPVOID effective_environment = environment;
    if (!BuildChildEnvironment(environment, creation_flags, child_environment, &effective_environment)) return FALSE;
    BOOL created = RealCreateProcessW(application_name, command_line, process_attributes, thread_attributes,
        inherit_handles, creation_flags | CREATE_SUSPENDED, effective_environment, current_directory, startup_info, process_info);
    if (!created) return FALSE;
    // BEGIN | Codex | locale spoof | Preserve strict termination or explicitly fail open for protected Electron children.
    InjectionResult injection = InjectLibrary(process_info->hProcess);
    if (!injection.succeeded) {
        wchar_t message[2048]{};
        const wchar_t* action = g_strict_child_injection ? L"child terminated" : L"child continued without native hooks";
        StringCchPrintfW(message, ARRAYSIZE(message),
            L"child process injection failed; %s pid=%lu stage=%s error=%lu wait=0x%08lX remoteExit=0x%08lX app=%s command=%s",
            action, process_info->dwProcessId, injection.stage, injection.error, injection.wait_result,
            injection.remote_exit_code, application_name ? application_name : L"(null)",
            command_line ? command_line : L"(null)");
        Log(message);
        if (g_strict_child_injection) {
            TerminateProcess(process_info->hProcess, ERROR_DLL_INIT_FAILED);
            CloseHandle(process_info->hThread);
            CloseHandle(process_info->hProcess);
            ZeroMemory(process_info, sizeof(*process_info));
            SetLastError(ERROR_DLL_INIT_FAILED);
            return FALSE;
        }
    }
    // END
    if (!caller_suspended && ResumeThread(process_info->hThread) == static_cast<DWORD>(-1)) {
        TerminateProcess(process_info->hProcess, ERROR_DLL_INIT_FAILED);
        SetLastError(ERROR_DLL_INIT_FAILED);
        return FALSE;
    }
    return TRUE;
}

// BEGIN | Codex | locale spoof | Group Hook registration by responsibility without changing its order.
bool HookApi(LPCWSTR module, const char* name, LPVOID detour, LPVOID* original = nullptr) {
    MH_STATUS status = MH_CreateHookApi(module, name, detour, original);
    return status == MH_OK || status == MH_ERROR_ALREADY_CREATED;
}

#define HOOK_API(module, name, hook, original) \
    do { if (!HookApi(module, name, reinterpret_cast<LPVOID>(hook), reinterpret_cast<LPVOID*>(&(original)))) return false; } while (0)

bool InstallTimezoneHooks() {
    if (!HookApi(L"kernel32", "GetDynamicTimeZoneInformation", reinterpret_cast<LPVOID>(HookGetDynamicTimeZoneInformation))) return false;
    if (!HookApi(L"kernel32", "GetTimeZoneInformation", reinterpret_cast<LPVOID>(HookGetTimeZoneInformation))) return false;
    HOOK_API(L"kernel32", "GetTimeZoneInformationForYear", HookGetTimeZoneInformationForYear, RealGetTimeZoneInformationForYear);
    if (!HookApi(L"kernel32", "GetLocalTime", reinterpret_cast<LPVOID>(HookGetLocalTime))) return false;
    HOOK_API(L"kernel32", "SystemTimeToTzSpecificLocalTime", HookSystemTimeToTzSpecificLocalTime, RealSystemTimeToTzSpecificLocalTime);
    HOOK_API(L"kernel32", "SystemTimeToTzSpecificLocalTimeEx", HookSystemTimeToTzSpecificLocalTimeEx, RealSystemTimeToTzSpecificLocalTimeEx);
    HOOK_API(L"kernel32", "TzSpecificLocalTimeToSystemTime", HookTzSpecificLocalTimeToSystemTime, RealTzSpecificLocalTimeToSystemTime);
    HOOK_API(L"kernel32", "TzSpecificLocalTimeToSystemTimeEx", HookTzSpecificLocalTimeToSystemTimeEx, RealTzSpecificLocalTimeToSystemTimeEx);
    return true;
}

bool InstallLanguageHooks() {
    if (!HookApi(L"kernel32", "GetUserDefaultLocaleName", reinterpret_cast<LPVOID>(HookGetUserDefaultLocaleName))) return false;
    if (!HookApi(L"kernel32", "GetSystemDefaultLocaleName", reinterpret_cast<LPVOID>(HookGetSystemDefaultLocaleName))) return false;
    HOOK_API(L"kernel32", "GetLocaleInfoEx", HookGetLocaleInfoEx, RealGetLocaleInfoEx);
    HOOK_API(L"kernel32", "GetLocaleInfoW", HookGetLocaleInfoW, RealGetLocaleInfoW);
    if (!HookApi(L"kernel32", "GetUserDefaultLCID", reinterpret_cast<LPVOID>(HookGetUserDefaultLCID))) return false;
    if (!HookApi(L"kernel32", "GetSystemDefaultLCID", reinterpret_cast<LPVOID>(HookGetSystemDefaultLCID))) return false;
    if (!HookApi(L"kernel32", "GetThreadLocale", reinterpret_cast<LPVOID>(HookGetThreadLocale))) return false;
    if (!HookApi(L"kernel32", "GetUserDefaultLangID", reinterpret_cast<LPVOID>(HookGetUserDefaultLangID))) return false;
    if (!HookApi(L"kernel32", "GetSystemDefaultLangID", reinterpret_cast<LPVOID>(HookGetSystemDefaultLangID))) return false;
    if (!HookApi(L"kernel32", "GetUserDefaultUILanguage", reinterpret_cast<LPVOID>(HookGetUserDefaultUILanguage))) return false;
    if (!HookApi(L"kernel32", "GetSystemDefaultUILanguage", reinterpret_cast<LPVOID>(HookGetSystemDefaultUILanguage))) return false;
    if (!HookApi(L"kernel32", "GetThreadUILanguage", reinterpret_cast<LPVOID>(HookGetThreadUILanguage))) return false;
    if (!HookApi(L"kernel32", "GetUserPreferredUILanguages", reinterpret_cast<LPVOID>(HookGetUserPreferredUILanguages))) return false;
    if (!HookApi(L"kernel32", "GetSystemPreferredUILanguages", reinterpret_cast<LPVOID>(HookGetSystemPreferredUILanguages))) return false;
    if (!HookApi(L"kernel32", "GetThreadPreferredUILanguages", reinterpret_cast<LPVOID>(HookGetThreadPreferredUILanguages))) return false;
    return true;
}

bool InstallHooks() {
    if (MH_Initialize() != MH_OK) {
        Log(L"MH_Initialize failed");
        return false;
    }
    if (g_timezone_enabled && !InstallTimezoneHooks()) return false;
    if (g_language_enabled && !InstallLanguageHooks()) return false;
    HOOK_API(L"kernel32", "CreateProcessW", HookCreateProcessW, RealCreateProcessW);
    if (MH_EnableHook(MH_ALL_HOOKS) != MH_OK) {
        Log(L"MH_EnableHook failed");
        return false;
    }
    if (g_language_enabled) {
        ULONG count = 0;
        SetProcessPreferredUILanguages(MUI_LANGUAGE_NAME, g_language, &count);
    }
    Log(L"hooks installed");
    return true;
}

// END

}  // namespace

BOOL WINAPI DllMain(HINSTANCE instance, DWORD reason, LPVOID) {
    if (reason == DLL_PROCESS_ATTACH) {
        // BEGIN | Codex | locale spoof | Keep only the DLL path needed by child injection and diagnostics.
        DisableThreadLibraryCalls(instance);
        GetModuleFileNameW(instance, g_dll_path, ARRAYSIZE(g_dll_path));
        // END
        // BEGIN | Codex | locale spoof | Apply child injection policy before installing process creation hooks.
        LoadChildInjectionMode();
        // END
        if (!LoadConfiguredTimeZone() || !LoadConfiguredLanguage()) {
            return FALSE;
        }
        if (!g_timezone_enabled && !g_language_enabled) {
            return TRUE;
        }
        return InstallHooks() ? TRUE : FALSE;
    }
    return TRUE;
}

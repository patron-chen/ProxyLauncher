#include "hook_common.h"

#include <strsafe.h>

#include "../third_party/detours/detours.h"

namespace HookCore
{

namespace
{

// 时区原函数指针（由 Detours 在提交事务后更新为 trampoline）
decltype(&GetDynamicTimeZoneInformation) RealGetDynamicTimeZoneInformation = nullptr;
decltype(&GetTimeZoneInformation) RealGetTimeZoneInformation = nullptr;
decltype(&GetTimeZoneInformationForYear) RealGetTimeZoneInformationForYear = nullptr;
decltype(&GetLocalTime) RealGetLocalTime = nullptr;
decltype(&SystemTimeToTzSpecificLocalTime) RealSystemTimeToTzSpecificLocalTime = nullptr;
decltype(&SystemTimeToTzSpecificLocalTimeEx) RealSystemTimeToTzSpecificLocalTimeEx = nullptr;
decltype(&TzSpecificLocalTimeToSystemTime) RealTzSpecificLocalTimeToSystemTime = nullptr;
decltype(&TzSpecificLocalTimeToSystemTimeEx) RealTzSpecificLocalTimeToSystemTimeEx = nullptr;

// 语言/区域原函数指针
decltype(&GetUserDefaultLocaleName) RealGetUserDefaultLocaleName = nullptr;
decltype(&GetSystemDefaultLocaleName) RealGetSystemDefaultLocaleName = nullptr;
decltype(&GetLocaleInfoEx) RealGetLocaleInfoEx = nullptr;
decltype(&GetLocaleInfoW) RealGetLocaleInfoW = nullptr;
decltype(&GetUserDefaultLCID) RealGetUserDefaultLCID = nullptr;
decltype(&GetSystemDefaultLCID) RealGetSystemDefaultLCID = nullptr;
decltype(&GetThreadLocale) RealGetThreadLocale = nullptr;
decltype(&GetUserDefaultLangID) RealGetUserDefaultLangID = nullptr;
decltype(&GetSystemDefaultLangID) RealGetSystemDefaultLangID = nullptr;
decltype(&GetUserDefaultUILanguage) RealGetUserDefaultUILanguage = nullptr;
decltype(&GetSystemDefaultUILanguage) RealGetSystemDefaultUILanguage = nullptr;
decltype(&GetThreadUILanguage) RealGetThreadUILanguage = nullptr;
decltype(&GetUserPreferredUILanguages) RealGetUserPreferredUILanguages = nullptr;
decltype(&GetSystemPreferredUILanguages) RealGetSystemPreferredUILanguages = nullptr;
decltype(&GetThreadPreferredUILanguages) RealGetThreadPreferredUILanguages = nullptr;

DWORD ZoneIDForUTC(const SYSTEMTIME& utc)
{
    SYSTEMTIME local{};
    if (!RealSystemTimeToTzSpecificLocalTimeEx(&g_config.zone, &utc, &local))
    {
        return TIME_ZONE_ID_UNKNOWN;
    }
    FILETIME utc_file{};
    FILETIME local_file{};
    if (!SystemTimeToFileTime(&utc, &utc_file) || !SystemTimeToFileTime(&local, &local_file))
    {
        return TIME_ZONE_ID_UNKNOWN;
    }
    ULARGE_INTEGER utc_ticks{};
    ULARGE_INTEGER local_ticks{};
    utc_ticks.LowPart = utc_file.dwLowDateTime;
    utc_ticks.HighPart = utc_file.dwHighDateTime;
    local_ticks.LowPart = local_file.dwLowDateTime;
    local_ticks.HighPart = local_file.dwHighDateTime;
    const LONGLONG offset_minutes =
        (static_cast<LONGLONG>(local_ticks.QuadPart) - static_cast<LONGLONG>(utc_ticks.QuadPart)) / 600000000LL;
    const LONG effective_bias = static_cast<LONG>(-offset_minutes);
    if (g_config.zone.DaylightDate.wMonth && effective_bias == g_config.zone.Bias + g_config.zone.DaylightBias)
    {
        return TIME_ZONE_ID_DAYLIGHT;
    }
    if (effective_bias == g_config.zone.Bias + g_config.zone.StandardBias)
    {
        return TIME_ZONE_ID_STANDARD;
    }
    return TIME_ZONE_ID_UNKNOWN;
}

DWORD WINAPI HookGetDynamicTimeZoneInformation(PDYNAMIC_TIME_ZONE_INFORMATION info)
{
    if (!info)
    {
        SetLastError(ERROR_INVALID_PARAMETER);
        return TIME_ZONE_ID_INVALID;
    }
    *info = g_config.zone;
    SYSTEMTIME now{};
    GetSystemTime(&now);
    return ZoneIDForUTC(now);
}

DWORD WINAPI HookGetTimeZoneInformation(LPTIME_ZONE_INFORMATION info)
{
    if (!info)
    {
        SetLastError(ERROR_INVALID_PARAMETER);
        return TIME_ZONE_ID_INVALID;
    }
    SYSTEMTIME now{};
    GetSystemTime(&now);
    if (!RealGetTimeZoneInformationForYear(now.wYear, &g_config.zone, info))
    {
        return TIME_ZONE_ID_INVALID;
    }
    return ZoneIDForUTC(now);
}

BOOL WINAPI HookGetTimeZoneInformationForYear(USHORT year, PDYNAMIC_TIME_ZONE_INFORMATION, LPTIME_ZONE_INFORMATION info)
{
    return RealGetTimeZoneInformationForYear(year, &g_config.zone, info);
}

VOID WINAPI HookGetLocalTime(LPSYSTEMTIME local_time)
{
    SYSTEMTIME utc{};
    GetSystemTime(&utc);
    if (!RealSystemTimeToTzSpecificLocalTimeEx(&g_config.zone, &utc, local_time))
    {
        *local_time = utc;
    }
}

BOOL WINAPI HookSystemTimeToTzSpecificLocalTime(const TIME_ZONE_INFORMATION* zone, const SYSTEMTIME* utc, LPSYSTEMTIME local)
{
    if (zone)
    {
        return RealSystemTimeToTzSpecificLocalTime(zone, utc, local);
    }
    SYSTEMTIME current{};
    GetSystemTime(&current);
    TIME_ZONE_INFORMATION yearly{};
    if (!RealGetTimeZoneInformationForYear(current.wYear, &g_config.zone, &yearly))
    {
        return FALSE;
    }
    return RealSystemTimeToTzSpecificLocalTime(&yearly, utc, local);
}

BOOL WINAPI HookSystemTimeToTzSpecificLocalTimeEx(const DYNAMIC_TIME_ZONE_INFORMATION* zone, const SYSTEMTIME* utc, LPSYSTEMTIME local)
{
    return RealSystemTimeToTzSpecificLocalTimeEx(zone ? zone : &g_config.zone, utc, local);
}

BOOL WINAPI HookTzSpecificLocalTimeToSystemTime(const TIME_ZONE_INFORMATION* zone, const SYSTEMTIME* local, LPSYSTEMTIME utc)
{
    if (zone)
    {
        return RealTzSpecificLocalTimeToSystemTime(zone, local, utc);
    }
    SYSTEMTIME current{};
    GetSystemTime(&current);
    TIME_ZONE_INFORMATION yearly{};
    if (!RealGetTimeZoneInformationForYear(current.wYear, &g_config.zone, &yearly))
    {
        return FALSE;
    }
    return RealTzSpecificLocalTimeToSystemTime(&yearly, local, utc);
}

BOOL WINAPI HookTzSpecificLocalTimeToSystemTimeEx(const DYNAMIC_TIME_ZONE_INFORMATION* zone, const SYSTEMTIME* local, LPSYSTEMTIME utc)
{
    return RealTzSpecificLocalTimeToSystemTimeEx(zone ? zone : &g_config.zone, local, utc);
}

int CopyLocaleName(LPWSTR output, int capacity)
{
    const int required = static_cast<int>(wcslen(g_config.language) + 1);
    if (!output || capacity < required)
    {
        SetLastError(ERROR_INSUFFICIENT_BUFFER);
        return 0;
    }
    StringCchCopyW(output, static_cast<size_t>(capacity), g_config.language);
    return required;
}

int WINAPI HookGetUserDefaultLocaleName(LPWSTR output, int capacity)
{
    return CopyLocaleName(output, capacity);
}

int WINAPI HookGetSystemDefaultLocaleName(LPWSTR output, int capacity)
{
    return CopyLocaleName(output, capacity);
}

LCID WINAPI HookGetUserDefaultLCID()
{
    return g_config.lcid;
}

LCID WINAPI HookGetSystemDefaultLCID()
{
    return g_config.lcid;
}

LCID WINAPI HookGetThreadLocale()
{
    return g_config.lcid;
}

LANGID WINAPI HookGetUserDefaultLangID()
{
    return g_config.langid;
}

LANGID WINAPI HookGetSystemDefaultLangID()
{
    return g_config.langid;
}

LANGID WINAPI HookGetUserDefaultUILanguage()
{
    return g_config.langid;
}

LANGID WINAPI HookGetSystemDefaultUILanguage()
{
    return g_config.langid;
}

LANGID WINAPI HookGetThreadUILanguage()
{
    return g_config.langid;
}

BOOL CopyPreferredLanguages(PULONG count, PZZWSTR buffer, PULONG chars)
{
    if (!count || !chars)
    {
        SetLastError(ERROR_INVALID_PARAMETER);
        return FALSE;
    }
    const ULONG required = static_cast<ULONG>(wcslen(g_config.language) + 2);
    *count = 1;
    if (!buffer || *chars < required)
    {
        *chars = required;
        if (!buffer)
        {
            return TRUE;
        }
        SetLastError(ERROR_INSUFFICIENT_BUFFER);
        return FALSE;
    }
    StringCchCopyW(buffer, *chars, g_config.language);
    buffer[wcslen(g_config.language) + 1] = L'\0';
    *chars = required;
    return TRUE;
}

BOOL WINAPI HookGetUserPreferredUILanguages(DWORD, PULONG count, PZZWSTR buffer, PULONG chars)
{
    return CopyPreferredLanguages(count, buffer, chars);
}

BOOL WINAPI HookGetSystemPreferredUILanguages(DWORD, PULONG count, PZZWSTR buffer, PULONG chars)
{
    return CopyPreferredLanguages(count, buffer, chars);
}

BOOL WINAPI HookGetThreadPreferredUILanguages(DWORD, PULONG count, PZZWSTR buffer, PULONG chars)
{
    return CopyPreferredLanguages(count, buffer, chars);
}

int WINAPI HookGetLocaleInfoEx(LPCWSTR locale, LCTYPE type, LPWSTR data, int capacity)
{
    return RealGetLocaleInfoEx(locale ? locale : g_config.language, type, data, capacity);
}

int WINAPI HookGetLocaleInfoW(LCID locale, LCTYPE type, LPWSTR data, int capacity)
{
    if (locale == LOCALE_USER_DEFAULT || locale == LOCALE_SYSTEM_DEFAULT)
    {
        locale = g_config.lcid;
    }
    return RealGetLocaleInfoW(locale, type, data, capacity);
}

template <typename Fn>
bool AttachExport(HMODULE module, const char* name, Fn& real_fn, Fn hook_fn)
{
    FARPROC proc = GetProcAddress(module, name);
    if (!proc)
    {
        LogDiagnostic(L"GetProcAddress", GetLastError(), L"locale export not found");
        return false;
    }
    real_fn = reinterpret_cast<Fn>(proc);
    const LONG status = DetourAttach(reinterpret_cast<PVOID*>(&real_fn), reinterpret_cast<PVOID>(hook_fn));
    if (status != NO_ERROR)
    {
        LogDiagnostic(L"DetourAttach", static_cast<DWORD>(status), L"locale hook attach failed");
        return false;
    }
    return true;
}

}  // namespace

bool LoadLocaleConfig()
{
    wchar_t requested_tz[128]{};
    if (ReadEnvironment(L"CPL_SPOOF_WINDOWS_TZ", requested_tz, ARRAYSIZE(requested_tz)))
    {
        bool found = false;
        for (DWORD index = 0;; ++index)
        {
            DYNAMIC_TIME_ZONE_INFORMATION candidate{};
            const DWORD result = EnumDynamicTimeZoneInformation(index, &candidate);
            if (result == ERROR_NO_MORE_ITEMS)
            {
                break;
            }
            if (result != ERROR_SUCCESS)
            {
                LogDiagnostic(L"EnumDynamicTimeZoneInformation", result, L"failed to enumerate Windows timezones");
                return false;
            }
            if (_wcsicmp(candidate.TimeZoneKeyName, requested_tz) == 0)
            {
                g_config.zone = candidate;
                g_config.timezone_enabled = true;
                found = true;
                break;
            }
        }
        if (!found)
        {
            LogDiagnostic(L"LoadLocaleConfig", ERROR_NOT_FOUND, requested_tz);
            return false;
        }
    }

    if (ReadEnvironment(L"CPL_SPOOF_LANGUAGE", g_config.language, ARRAYSIZE(g_config.language)))
    {
        g_config.lcid = LocaleNameToLCID(g_config.language, LOCALE_ALLOW_NEUTRAL_NAMES);
        if (!g_config.lcid)
        {
            LogDiagnostic(L"LocaleNameToLCID", GetLastError(), g_config.language);
            return false;
        }
        g_config.langid = LANGIDFROMLCID(g_config.lcid);
        g_config.language_enabled = true;
    }
    return true;
}

bool AttachLocaleHooks()
{
    HMODULE kernel32 = GetModuleHandleW(L"kernel32.dll");
    if (!kernel32)
    {
        return false;
    }

    if (g_config.timezone_enabled)
    {
        if (!AttachExport(kernel32, "GetDynamicTimeZoneInformation", RealGetDynamicTimeZoneInformation, HookGetDynamicTimeZoneInformation)) return false;
        if (!AttachExport(kernel32, "GetTimeZoneInformation", RealGetTimeZoneInformation, HookGetTimeZoneInformation)) return false;
        if (!AttachExport(kernel32, "GetTimeZoneInformationForYear", RealGetTimeZoneInformationForYear, HookGetTimeZoneInformationForYear)) return false;
        if (!AttachExport(kernel32, "GetLocalTime", RealGetLocalTime, HookGetLocalTime)) return false;
        if (!AttachExport(kernel32, "SystemTimeToTzSpecificLocalTime", RealSystemTimeToTzSpecificLocalTime, HookSystemTimeToTzSpecificLocalTime)) return false;
        if (!AttachExport(kernel32, "SystemTimeToTzSpecificLocalTimeEx", RealSystemTimeToTzSpecificLocalTimeEx, HookSystemTimeToTzSpecificLocalTimeEx)) return false;
        if (!AttachExport(kernel32, "TzSpecificLocalTimeToSystemTime", RealTzSpecificLocalTimeToSystemTime, HookTzSpecificLocalTimeToSystemTime)) return false;
        if (!AttachExport(kernel32, "TzSpecificLocalTimeToSystemTimeEx", RealTzSpecificLocalTimeToSystemTimeEx, HookTzSpecificLocalTimeToSystemTimeEx)) return false;
    }

    if (g_config.language_enabled)
    {
        if (!AttachExport(kernel32, "GetUserDefaultLocaleName", RealGetUserDefaultLocaleName, HookGetUserDefaultLocaleName)) return false;
        if (!AttachExport(kernel32, "GetSystemDefaultLocaleName", RealGetSystemDefaultLocaleName, HookGetSystemDefaultLocaleName)) return false;
        if (!AttachExport(kernel32, "GetLocaleInfoEx", RealGetLocaleInfoEx, HookGetLocaleInfoEx)) return false;
        if (!AttachExport(kernel32, "GetLocaleInfoW", RealGetLocaleInfoW, HookGetLocaleInfoW)) return false;
        if (!AttachExport(kernel32, "GetUserDefaultLCID", RealGetUserDefaultLCID, HookGetUserDefaultLCID)) return false;
        if (!AttachExport(kernel32, "GetSystemDefaultLCID", RealGetSystemDefaultLCID, HookGetSystemDefaultLCID)) return false;
        if (!AttachExport(kernel32, "GetThreadLocale", RealGetThreadLocale, HookGetThreadLocale)) return false;
        if (!AttachExport(kernel32, "GetUserDefaultLangID", RealGetUserDefaultLangID, HookGetUserDefaultLangID)) return false;
        if (!AttachExport(kernel32, "GetSystemDefaultLangID", RealGetSystemDefaultLangID, HookGetSystemDefaultLangID)) return false;
        if (!AttachExport(kernel32, "GetUserDefaultUILanguage", RealGetUserDefaultUILanguage, HookGetUserDefaultUILanguage)) return false;
        if (!AttachExport(kernel32, "GetSystemDefaultUILanguage", RealGetSystemDefaultUILanguage, HookGetSystemDefaultUILanguage)) return false;
        if (!AttachExport(kernel32, "GetThreadUILanguage", RealGetThreadUILanguage, HookGetThreadUILanguage)) return false;
        if (!AttachExport(kernel32, "GetUserPreferredUILanguages", RealGetUserPreferredUILanguages, HookGetUserPreferredUILanguages)) return false;
        if (!AttachExport(kernel32, "GetSystemPreferredUILanguages", RealGetSystemPreferredUILanguages, HookGetSystemPreferredUILanguages)) return false;
        if (!AttachExport(kernel32, "GetThreadPreferredUILanguages", RealGetThreadPreferredUILanguages, HookGetThreadPreferredUILanguages)) return false;
    }

    return true;
}

}  // namespace HookCore

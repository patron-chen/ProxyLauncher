#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <filesystem>
#include <fstream>
#include <iostream>

// BEGIN | Codex | native probe | Report parent and child results separately for inheritance verification.
int wmain(int argc, wchar_t** argv)
{
    const bool is_child = argc > 1 && wcscmp(argv[1], L"--child") == 0;
    const bool write_file = argc == 3 && wcscmp(argv[1], L"--result") == 0;
    std::wofstream result_file;
    wchar_t proxy[256]{};
    wchar_t strict_child_injection[8]{};
    if (write_file)
    {
        result_file.open(std::filesystem::path(argv[2]));
        if (!result_file)
        {
            return 3;
        }
        GetEnvironmentVariableW(L"HTTPS_PROXY", proxy, ARRAYSIZE(proxy));
        GetEnvironmentVariableW(L"CPL_SPOOF_STRICT_CHILD_INJECTION", strict_child_injection, ARRAYSIZE(strict_child_injection));
    }
    std::wostream& output = write_file ? result_file : std::wcout;
    SYSTEMTIME utc{}, local{};
    GetSystemTime(&utc);
    GetLocalTime(&local);
    DYNAMIC_TIME_ZONE_INFORMATION zone{};
    DWORD zone_result = GetDynamicTimeZoneInformation(&zone);
    wchar_t user_locale[LOCALE_NAME_MAX_LENGTH]{};
    wchar_t system_locale[LOCALE_NAME_MAX_LENGTH]{};
    GetUserDefaultLocaleName(user_locale, LOCALE_NAME_MAX_LENGTH);
    GetSystemDefaultLocaleName(system_locale, LOCALE_NAME_MAX_LENGTH);
    SYSTEMTIME winter_utc{2026, 1, 0, 15, 12, 0, 0, 0};
    SYSTEMTIME summer_utc{2026, 7, 0, 15, 12, 0, 0, 0};
    SYSTEMTIME winter_local{}, summer_local{};
    SystemTimeToTzSpecificLocalTime(nullptr, &winter_utc, &winter_local);
    SystemTimeToTzSpecificLocalTime(nullptr, &summer_utc, &summer_local);

    output << L"{\n"
               << L"  \"processRole\": \"" << (is_child ? L"child" : L"parent") << L"\",\n"
               << L"  \"utc\": \"" << utc.wYear << L"-" << utc.wMonth << L"-" << utc.wDay << L" " << utc.wHour << L":" << utc.wMinute << L"\",\n"
               << L"  \"local\": \"" << local.wYear << L"-" << local.wMonth << L"-" << local.wDay << L" " << local.wHour << L":" << local.wMinute << L"\",\n"
               << L"  \"timezoneKey\": \"" << zone.TimeZoneKeyName << L"\",\n"
               << L"  \"timezoneResult\": " << zone_result << L",\n"
               << L"  \"winterLocalHour\": " << winter_local.wHour << L",\n"
               << L"  \"summerLocalHour\": " << summer_local.wHour << L",\n"
               << L"  \"userLocale\": \"" << user_locale << L"\",\n"
               << L"  \"systemLocale\": \"" << system_locale << L"\",\n"
               << L"  \"proxy\": \"" << proxy << L"\",\n"
               << L"  \"strictChildInjection\": \"" << strict_child_injection << L"\",\n"
               << L"  \"userLCID\": " << GetUserDefaultLCID() << L",\n"
               << L"  \"userUILanguage\": " << GetUserDefaultUILanguage() << L"\n"
               << L"}\n";
    output.flush();
    // File output is used for detached GUI launches.
    if (!is_child && !write_file)
    {
        wchar_t executable[MAX_PATH]{};
        GetModuleFileNameW(nullptr, executable, MAX_PATH);
        std::wstring command = L"\"" + std::wstring(executable) + L"\" --child";
        STARTUPINFOW startup{};
        startup.cb = sizeof(startup);
        PROCESS_INFORMATION process{};
        wchar_t child_environment[] = L"PROBE_CUSTOM=1\0\0";
        if (!CreateProcessW(executable, &command[0], nullptr, nullptr, TRUE, CREATE_UNICODE_ENVIRONMENT, child_environment, nullptr, &startup, &process)) {
            std::wcerr << L"child CreateProcessW failed: " << GetLastError() << L"\n";
            return 2;
        }
        WaitForSingleObject(process.hProcess, 15000);
        DWORD exit_code = 0;
        GetExitCodeProcess(process.hProcess, &exit_code);
        CloseHandle(process.hThread);
        CloseHandle(process.hProcess);
        if (exit_code != 0) return static_cast<int>(exit_code);
    }
    return 0;
}
// END

#include "hook_common.h"

#include <strsafe.h>

namespace HookCore
{

HookConfig g_config{};

bool ReadEnvironment(const wchar_t* name, wchar_t* value, DWORD capacity)
{
    if (!name || !value || capacity == 0)
    {
        return false;
    }
    const DWORD length = GetEnvironmentVariableW(name, value, capacity);
    return length > 0 && length < capacity;
}

bool ReadBoolEnvironment(const wchar_t* name, bool default_value)
{
    wchar_t value[16]{};
    if (!ReadEnvironment(name, value, ARRAYSIZE(value)))
    {
        return default_value;
    }
    return _wcsicmp(value, L"0") != 0 && _wcsicmp(value, L"false") != 0;
}

namespace
{

const wchar_t* CurrentArchTag()
{
#ifdef _WIN64
    return L"x64";
#else
    return L"x86";
#endif
}

void WriteLogLine(const wchar_t* line)
{
    OutputDebugStringW(line);

    if (g_config.current_dll_path[0] == L'\0')
    {
        return;
    }
    wchar_t path[MAX_PATH]{};
    StringCchCopyW(path, ARRAYSIZE(path), g_config.current_dll_path);
    wchar_t* slash = wcsrchr(path, L'\\');
    if (!slash)
    {
        return;
    }
    StringCchCopyW(slash + 1, ARRAYSIZE(path) - static_cast<size_t>(slash + 1 - path), L"proxy-hook.log");
    HANDLE file = CreateFileW(
        path,
        FILE_APPEND_DATA,
        FILE_SHARE_READ | FILE_SHARE_WRITE,
        nullptr,
        OPEN_ALWAYS,
        FILE_ATTRIBUTE_NORMAL,
        nullptr);
    if (file == INVALID_HANDLE_VALUE)
    {
        // AppContainer 沙箱进程可能对 DLL 目录仅具只读权限，忽略写入失败
        return;
    }
    const int bytes_needed = WideCharToMultiByte(CP_UTF8, 0, line, -1, nullptr, 0, nullptr, nullptr);
    if (bytes_needed > 1)
    {
        char buffer[2048]{};
        if (bytes_needed <= static_cast<int>(ARRAYSIZE(buffer)))
        {
            WideCharToMultiByte(CP_UTF8, 0, line, -1, buffer, bytes_needed, nullptr, nullptr);
            DWORD written = 0;
            WriteFile(file, buffer, static_cast<DWORD>(bytes_needed - 1), &written, nullptr);
        }
    }
    CloseHandle(file);
}

}  // namespace

void LogDiagnostic(const wchar_t* stage, DWORD error_code, const wchar_t* detail)
{
    wchar_t output[1024]{};
    StringCchPrintfW(
        output,
        ARRAYSIZE(output),
        L"[proxy-hook pid=%lu arch=%s stage=%s error=%lu] %s\n",
        GetCurrentProcessId(),
        CurrentArchTag(),
        stage ? stage : L"unknown",
        error_code,
        detail ? detail : L"");
    WriteLogLine(output);
}

void LogInfo(const wchar_t* message)
{
    wchar_t output[768]{};
    StringCchPrintfW(
        output,
        ARRAYSIZE(output),
        L"[proxy-hook pid=%lu arch=%s] %s\n",
        GetCurrentProcessId(),
        CurrentArchTag(),
        message ? message : L"");
    WriteLogLine(output);
}

}  // namespace HookCore

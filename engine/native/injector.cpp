#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <tlhelp32.h>

#include <cstdlib>
#include <cwchar>
#include <iostream>
#include <string>

namespace
{

// 通过加载本地同名 DLL 计算导出函数相对 RVA，再结合远端模块基址定位目标地址
FARPROC ResolveRemoteExport(DWORD pid, const wchar_t* dll_path, const char* export_name)
{
    HMODULE local_module = LoadLibraryExW(dll_path, nullptr, DONT_RESOLVE_DLL_REFERENCES);
    if (!local_module)
    {
        return nullptr;
    }
    FARPROC local_proc = GetProcAddress(local_module, export_name);
    if (!local_proc)
    {
        FreeLibrary(local_module);
        return nullptr;
    }
    const uintptr_t offset = reinterpret_cast<uintptr_t>(local_proc) - reinterpret_cast<uintptr_t>(local_module);
    FreeLibrary(local_module);

    HANDLE snap = CreateToolhelp32Snapshot(TH32CS_SNAPMODULE, pid);
    if (snap == INVALID_HANDLE_VALUE)
    {
        return nullptr;
    }
    MODULEENTRY32W entry{};
    entry.dwSize = sizeof(entry);
    uintptr_t remote_base = 0;
    if (Module32FirstW(snap, &entry))
    {
        do
        {
            if (_wcsicmp(entry.szExePath, dll_path) == 0)
            {
                remote_base = reinterpret_cast<uintptr_t>(entry.modBaseAddr);
                break;
            }
        }
        while (Module32NextW(snap, &entry));
    }
    CloseHandle(snap);
    if (remote_base == 0)
    {
        return nullptr;
    }
    return reinterpret_cast<FARPROC>(remote_base + offset);
}

DWORD RunRemoteCall(HANDLE process, LPTHREAD_START_ROUTINE routine, const wchar_t* arg_text, DWORD* out_exit_code)
{
    const SIZE_T bytes = arg_text ? (wcslen(arg_text) + 1) * sizeof(wchar_t) : 0;
    void* remote_mem = nullptr;
    if (bytes > 0)
    {
        remote_mem = VirtualAllocEx(process, nullptr, bytes, MEM_COMMIT | MEM_RESERVE, PAGE_READWRITE);
        if (!remote_mem)
        {
            return GetLastError();
        }
        if (!WriteProcessMemory(process, remote_mem, arg_text, bytes, nullptr))
        {
            const DWORD err = GetLastError();
            VirtualFreeEx(process, remote_mem, 0, MEM_RELEASE);
            return err;
        }
    }

    HANDLE thread = CreateRemoteThread(process, nullptr, 0, routine, remote_mem, 0, nullptr);
    if (!thread)
    {
        const DWORD err = GetLastError();
        if (remote_mem)
        {
            VirtualFreeEx(process, remote_mem, 0, MEM_RELEASE);
        }
        return err;
    }

    const DWORD wait = WaitForSingleObject(thread, 15000);
    if (wait != WAIT_OBJECT_0)
    {
        const DWORD err = wait == WAIT_FAILED ? GetLastError() : ERROR_TIMEOUT;
        CloseHandle(thread);
        if (remote_mem)
        {
            VirtualFreeEx(process, remote_mem, 0, MEM_RELEASE);
        }
        return err;
    }

    DWORD exit_code = 0;
    if (!GetExitCodeThread(thread, &exit_code))
    {
        const DWORD err = GetLastError();
        CloseHandle(thread);
        if (remote_mem)
        {
            VirtualFreeEx(process, remote_mem, 0, MEM_RELEASE);
        }
        return err;
    }

    CloseHandle(thread);
    if (remote_mem)
    {
        VirtualFreeEx(process, remote_mem, 0, MEM_RELEASE);
    }
    if (out_exit_code)
    {
        *out_exit_code = exit_code;
    }
    return ERROR_SUCCESS;
}

}  // namespace

// 轻量原生同架构注入器（分别编译为 x64/x86 版本，避免跨位数手写 shellcode）
int wmain(int argc, wchar_t** argv)
{
    DWORD pid = 0;
    std::wstring dll_path;
    std::string export_name;
    std::wstring export_arg;

    for (int i = 1; i < argc; ++i)
    {
        if (wcscmp(argv[i], L"--pid") == 0 && i + 1 < argc)
        {
            pid = static_cast<DWORD>(wcstoul(argv[++i], nullptr, 10));
        }
        else if (wcscmp(argv[i], L"--dll") == 0 && i + 1 < argc)
        {
            dll_path = argv[++i];
        }
        else if (wcscmp(argv[i], L"--export") == 0 && i + 1 < argc)
        {
            const wchar_t* wide = argv[++i];
            const int len = WideCharToMultiByte(CP_UTF8, 0, wide, -1, nullptr, 0, nullptr, nullptr);
            if (len > 1)
            {
                export_name.resize(static_cast<size_t>(len - 1));
                WideCharToMultiByte(CP_UTF8, 0, wide, -1, &export_name[0], len, nullptr, nullptr);
            }
        }
        else if (wcscmp(argv[i], L"--arg") == 0 && i + 1 < argc)
        {
            export_arg = argv[++i];
        }
    }

    if (pid == 0 || dll_path.empty())
    {
        std::wcerr << L"usage: proxy-injector --pid <pid> --dll <path> [--export <name> --arg <text>]\n";
        return ERROR_INVALID_PARAMETER;
    }

    HANDLE process = OpenProcess(
        PROCESS_CREATE_THREAD | PROCESS_QUERY_INFORMATION | PROCESS_VM_OPERATION | PROCESS_VM_WRITE | PROCESS_VM_READ,
        FALSE,
        pid);
    if (!process)
    {
        return static_cast<int>(GetLastError());
    }

    HMODULE kernel32 = GetModuleHandleW(L"kernel32.dll");
    auto load_library_w = kernel32
        ? reinterpret_cast<LPTHREAD_START_ROUTINE>(GetProcAddress(kernel32, "LoadLibraryW"))
        : nullptr;
    if (!load_library_w)
    {
        const DWORD err = GetLastError();
        CloseHandle(process);
        return static_cast<int>(err ? err : ERROR_PROC_NOT_FOUND);
    }

    DWORD load_exit = 0;
    DWORD err = RunRemoteCall(process, load_library_w, dll_path.c_str(), &load_exit);
    if (err != ERROR_SUCCESS)
    {
        CloseHandle(process);
        return static_cast<int>(err);
    }
    if (load_exit == 0)
    {
        CloseHandle(process);
        return ERROR_DLL_INIT_FAILED;
    }

    // 热接管模式：可选调用目标 DLL 导出初始化函数
    if (!export_name.empty())
    {
        FARPROC remote_export = ResolveRemoteExport(pid, dll_path.c_str(), export_name.c_str());
        if (!remote_export)
        {
            CloseHandle(process);
            return ERROR_PROC_NOT_FOUND;
        }
        DWORD call_exit = 0;
        err = RunRemoteCall(
            process,
            reinterpret_cast<LPTHREAD_START_ROUTINE>(remote_export),
            export_arg.empty() ? nullptr : export_arg.c_str(),
            &call_exit);
        CloseHandle(process);
        if (err != ERROR_SUCCESS)
        {
            return static_cast<int>(err);
        }
        return static_cast<int>(call_exit);
    }

    CloseHandle(process);
    return 0;
}

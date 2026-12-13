#define WIN32_LEAN_AND_MEAN
#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>

#include <filesystem>
#include <fstream>
#include <iostream>
#include <string>
#include <vector>

#ifndef PROC_THREAD_ATTRIBUTE_MITIGATION_POLICY
#define PROC_THREAD_ATTRIBUTE_MITIGATION_POLICY 0x00020007
#endif

#ifndef PROCESS_CREATION_MITIGATION_POLICY_BLOCK_NON_MICROSOFT_BINARIES_ALWAYS_ON
#define PROCESS_CREATION_MITIGATION_POLICY_BLOCK_NON_MICROSOFT_BINARIES_ALWAYS_ON (0x00000001ULL << 44)
#endif

namespace
{

bool QueryCigEnabled()
{
    PROCESS_MITIGATION_BINARY_SIGNATURE_POLICY policy{};
    if (!GetProcessMitigationPolicy(GetCurrentProcess(), ProcessSignaturePolicy, &policy, sizeof(policy)))
    {
        return false;
    }
    return policy.MicrosoftSignedOnly != 0;
}

int SpawnChild(const std::wstring& child_exe, const std::wstring& child_args, bool enable_cig)
{
    std::wstring command = L"\"" + child_exe + L"\" " + child_args;
    PROCESS_INFORMATION process{};
    wchar_t child_environment[] = L"PROBE_CUSTOM=1\0\0";

    if (!enable_cig)
    {
        STARTUPINFOW startup{};
        startup.cb = sizeof(startup);
        if (!CreateProcessW(
                child_exe.c_str(),
                &command[0],
                nullptr,
                nullptr,
                TRUE,
                CREATE_UNICODE_ENVIRONMENT,
                child_environment,
                nullptr,
                &startup,
                &process))
        {
            std::wcerr << L"child CreateProcessW failed: " << GetLastError() << L"\n";
            return 2;
        }
    }
    else
    {
        SIZE_T attr_size = 0;
        InitializeProcThreadAttributeList(nullptr, 1, 0, &attr_size);
        std::vector<BYTE> attr_buffer(attr_size);
        auto* attr_list = reinterpret_cast<LPPROC_THREAD_ATTRIBUTE_LIST>(attr_buffer.data());
        if (!InitializeProcThreadAttributeList(attr_list, 1, 0, &attr_size))
        {
            std::wcerr << L"InitializeProcThreadAttributeList failed: " << GetLastError() << L"\n";
            return 4;
        }
        DWORD64 mitigation = PROCESS_CREATION_MITIGATION_POLICY_BLOCK_NON_MICROSOFT_BINARIES_ALWAYS_ON;
        if (!UpdateProcThreadAttribute(
                attr_list,
                0,
                PROC_THREAD_ATTRIBUTE_MITIGATION_POLICY,
                &mitigation,
                sizeof(mitigation),
                nullptr,
                nullptr))
        {
            DeleteProcThreadAttributeList(attr_list);
            std::wcerr << L"UpdateProcThreadAttribute failed: " << GetLastError() << L"\n";
            return 5;
        }
        STARTUPINFOEXW startup_ex{};
        startup_ex.StartupInfo.cb = sizeof(startup_ex);
        startup_ex.lpAttributeList = attr_list;
        const BOOL ok = CreateProcessW(
            child_exe.c_str(),
            &command[0],
            nullptr,
            nullptr,
            TRUE,
            EXTENDED_STARTUPINFO_PRESENT | CREATE_UNICODE_ENVIRONMENT,
            child_environment,
            nullptr,
            &startup_ex.StartupInfo,
            &process);
        DeleteProcThreadAttributeList(attr_list);
        if (!ok)
        {
            std::wcerr << L"CIG child CreateProcessW failed: " << GetLastError() << L"\n";
            return 6;
        }
    }

    WaitForSingleObject(process.hProcess, 15000);
    DWORD exit_code = 0;
    GetExitCodeProcess(process.hProcess, &exit_code);
    CloseHandle(process.hThread);
    CloseHandle(process.hProcess);
    return static_cast<int>(exit_code);
}

int RunNetProbe(const std::wstring& host_w, const std::wstring& port_w, const std::wstring& result_path)
{
    WSADATA wsa{};
    if (WSAStartup(MAKEWORD(2, 2), &wsa) != 0)
    {
        return 10;
    }

    char host[256]{};
    char port[32]{};
    WideCharToMultiByte(CP_UTF8, 0, host_w.c_str(), -1, host, sizeof(host), nullptr, nullptr);
    WideCharToMultiByte(CP_UTF8, 0, port_w.c_str(), -1, port, sizeof(port), nullptr, nullptr);

    addrinfo hints{};
    hints.ai_family = AF_INET;
    hints.ai_socktype = SOCK_STREAM;
    addrinfo* res = nullptr;
    std::string resolved_ip;
    std::string tcp_reply;
    std::string peer_ip;
    int tcp_err = 0;

    if (getaddrinfo(host, port, &hints, &res) == 0 && res)
    {
        auto* v4 = reinterpret_cast<sockaddr_in*>(res->ai_addr);
        char ip_buf[64]{};
        inet_ntop(AF_INET, &v4->sin_addr, ip_buf, sizeof(ip_buf));
        resolved_ip = ip_buf;

        SOCKET s = socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
        if (s != INVALID_SOCKET)
        {
            if (connect(s, res->ai_addr, static_cast<int>(res->ai_addrlen)) == 0)
            {
                sockaddr_in peer{};
                int peer_len = sizeof(peer);
                if (getpeername(s, reinterpret_cast<sockaddr*>(&peer), &peer_len) == 0)
                {
                    char pbuf[64]{};
                    inet_ntop(AF_INET, &peer.sin_addr, pbuf, sizeof(pbuf));
                    peer_ip = pbuf;
                }
                const char* msg = "ping-transparent";
                send(s, msg, static_cast<int>(strlen(msg)), 0);
                char rbuf[256]{};
                const int n = recv(s, rbuf, sizeof(rbuf) - 1, 0);
                if (n > 0)
                {
                    rbuf[n] = '\0';
                    tcp_reply = rbuf;
                }
            }
            else
            {
                tcp_err = WSAGetLastError();
            }
            closesocket(s);
        }
        freeaddrinfo(res);
    }

    // 验证禁 UDP 生效
    int udp_err = 0;
    SOCKET udp = socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP);
    if (udp != INVALID_SOCKET)
    {
        sockaddr_in dst{};
        dst.sin_family = AF_INET;
        dst.sin_port = htons(53);
        inet_pton(AF_INET, "8.8.8.8", &dst.sin_addr);
        const char dummy[4] = {'t', 'e', 's', 't'};
        if (sendto(udp, dummy, sizeof(dummy), 0, reinterpret_cast<const sockaddr*>(&dst), sizeof(dst)) == SOCKET_ERROR)
        {
            udp_err = WSAGetLastError();
        }
        closesocket(udp);
    }

    // 验证阻断 IPv6 生效
    int ipv6_err = 0;
    SOCKET s6 = socket(AF_INET6, SOCK_STREAM, IPPROTO_TCP);
    if (s6 != INVALID_SOCKET)
    {
        sockaddr_in6 dst6{};
        dst6.sin6_family = AF_INET6;
        dst6.sin6_port = htons(443);
        inet_pton(AF_INET6, "2606:4700:4700::1111", &dst6.sin6_addr);
        if (connect(s6, reinterpret_cast<const sockaddr*>(&dst6), sizeof(dst6)) == SOCKET_ERROR)
        {
            ipv6_err = WSAGetLastError();
        }
        closesocket(s6);
    }

    WSACleanup();

    std::ofstream out{std::filesystem::path(result_path)};
    if (!out)
    {
        return 11;
    }
    out << "{\n"
        << "  \"resolvedIp\": \"" << resolved_ip << "\",\n"
        << "  \"peerIp\": \"" << peer_ip << "\",\n"
        << "  \"tcpReply\": \"" << tcp_reply << "\",\n"
        << "  \"tcpErr\": " << tcp_err << ",\n"
        << "  \"udpErr\": " << udp_err << ",\n"
        << "  \"ipv6Err\": " << ipv6_err << "\n"
        << "}\n";
    return 0;
}

}  // namespace

// 支持常规父子校验、--cig-child 受保护子进程校验、--spawn <exe> 跨架构子进程校验以及 --result <path> 落盘校验
int wmain(int argc, wchar_t** argv)
{
    bool is_child = false;
    bool is_cig_parent = false;
    bool write_file = false;
    bool spawn_custom = false;
    bool net_probe = false;
    std::wstring result_path;
    std::wstring spawn_path;
    std::wstring net_host;
    std::wstring net_port;

    for (int i = 1; i < argc; ++i)
    {
        if (wcscmp(argv[i], L"--child") == 0)
        {
            is_child = true;
        }
        else if (wcscmp(argv[i], L"--cig-child") == 0)
        {
            is_cig_parent = true;
        }
        else if (wcscmp(argv[i], L"--result") == 0 && i + 1 < argc)
        {
            write_file = true;
            result_path = argv[++i];
        }
        else if (wcscmp(argv[i], L"--spawn") == 0 && i + 1 < argc)
        {
            spawn_custom = true;
            spawn_path = argv[++i];
        }
        else if (wcscmp(argv[i], L"--net-probe") == 0 && i + 2 < argc)
        {
            net_probe = true;
            net_host = argv[++i];
            net_port = argv[++i];
        }
    }

    if (net_probe && write_file)
    {
        return RunNetProbe(net_host, net_port, result_path);
    }

    std::wofstream result_file;
    wchar_t proxy[256]{};
    wchar_t strict_child_injection[8]{};
    if (write_file)
    {
        result_file.open(std::filesystem::path(result_path));
        if (!result_file)
        {
            return 3;
        }
        GetEnvironmentVariableW(L"HTTPS_PROXY", proxy, ARRAYSIZE(proxy));
        GetEnvironmentVariableW(L"CPL_SPOOF_STRICT_CHILD_INJECTION", strict_child_injection, ARRAYSIZE(strict_child_injection));
    }

    std::wostream& output = write_file ? result_file : std::wcout;
    SYSTEMTIME utc{};
    SYSTEMTIME local{};
    GetSystemTime(&utc);
    GetLocalTime(&local);
    DYNAMIC_TIME_ZONE_INFORMATION zone{};
    const DWORD zone_result = GetDynamicTimeZoneInformation(&zone);
    wchar_t user_locale[LOCALE_NAME_MAX_LENGTH]{};
    wchar_t system_locale[LOCALE_NAME_MAX_LENGTH]{};
    GetUserDefaultLocaleName(user_locale, LOCALE_NAME_MAX_LENGTH);
    GetSystemDefaultLocaleName(system_locale, LOCALE_NAME_MAX_LENGTH);
    SYSTEMTIME winter_utc{2026, 1, 0, 15, 12, 0, 0, 0};
    SYSTEMTIME summer_utc{2026, 7, 0, 15, 12, 0, 0, 0};
    SYSTEMTIME winter_local{};
    SYSTEMTIME summer_local{};
    SystemTimeToTzSpecificLocalTime(nullptr, &winter_utc, &winter_local);
    SystemTimeToTzSpecificLocalTime(nullptr, &summer_utc, &summer_local);
    const bool cig_enabled = QueryCigEnabled();

#ifdef _WIN64
    const wchar_t* arch = L"x64";
#else
    const wchar_t* arch = L"x86";
#endif

    output << L"{\n"
           << L"  \"processRole\": \"" << (is_child ? L"child" : L"parent") << L"\",\n"
           << L"  \"arch\": \"" << arch << L"\",\n"
           << L"  \"cigEnabled\": " << (cig_enabled ? L"true" : L"false") << L",\n"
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

    if (!is_child && !write_file)
    {
        wchar_t executable[MAX_PATH]{};
        GetModuleFileNameW(nullptr, executable, MAX_PATH);
        const std::wstring target_exe = spawn_custom ? spawn_path : std::wstring(executable);
        return SpawnChild(target_exe, L"--child", is_cig_parent);
    }
    return 0;
}

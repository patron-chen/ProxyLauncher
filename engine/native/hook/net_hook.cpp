#include "hook_common.h"

#include <mswsock.h>
#include <strsafe.h>

#include <algorithm>
#include <atomic>
#include <cstdio>
#include <cstring>
#include <string>
#include <unordered_map>
#include <vector>

#include "../third_party/detours/detours.h"

namespace HookCore
{

namespace
{

struct ProxiedSocketState
{
    sockaddr_storage original_peer{};
    int original_peer_len = 0;
    std::vector<char> route_header;
    bool header_sent = false;
};

SRWLOCK g_net_lock = SRWLOCK_INIT;
SRWLOCK g_sock_lock = SRWLOCK_INIT;
SRWLOCK g_dns_lock = SRWLOCK_INIT;
bool g_net_hooks_installed = false;
bool g_loader_hook_installed = false;
std::atomic<bool> g_process_registered{false};

std::unordered_map<SOCKET, ProxiedSocketState> g_proxied_sockets;
std::unordered_map<std::string, std::string> g_fakeip_cache;

// Winsock 原函数指针
decltype(&connect) RealConnect = nullptr;
decltype(&WSAConnect) RealWSAConnect = nullptr;
decltype(&WSAIoctl) RealWSAIoctl = nullptr;
decltype(&getpeername) RealGetPeerName = nullptr;
decltype(&closesocket) RealCloseSocket = nullptr;
decltype(&send) RealSend = nullptr;
decltype(&WSASend) RealWSASend = nullptr;
decltype(&recv) RealRecv = nullptr;
decltype(&WSARecv) RealWSARecv = nullptr;
decltype(&sendto) RealSendTo = nullptr;
decltype(&WSASendTo) RealWSASendTo = nullptr;
decltype(&getaddrinfo) RealGetAddrInfo = nullptr;
decltype(&GetAddrInfoW) RealGetAddrInfoW = nullptr;
decltype(&GetAddrInfoExW) RealGetAddrInfoExW = nullptr;
decltype(&gethostbyname) RealGetHostByName = nullptr;
LPFN_CONNECTEX RealConnectEx = nullptr;
decltype(&LoadLibraryExW) RealLoadLibraryExW = nullptr;

// 每线程重入守卫，确保 Hook 内部访问 Go 控制面时不再次进入代理逻辑
thread_local int g_bypass_depth = 0;

struct BypassGuard
{
    BypassGuard() { ++g_bypass_depth; }
    ~BypassGuard() { --g_bypass_depth; }
};

bool ParseControlEndpoint(uint16_t& out_port, std::string& out_token)
{
    if (g_config.control_pipe[0] == L'\0')
    {
        return false;
    }
    char utf8[512]{};
    const int len = WideCharToMultiByte(CP_UTF8, 0, g_config.control_pipe, -1, utf8, sizeof(utf8), nullptr, nullptr);
    if (len <= 1)
    {
        return false;
    }
    const std::string raw(utf8);
    const size_t sep = raw.find('|');
    if (sep == std::string::npos)
    {
        return false;
    }
    const std::string addr = raw.substr(0, sep);
    out_token = raw.substr(sep + 1);
    const size_t colon = addr.rfind(':');
    if (colon == std::string::npos)
    {
        return false;
    }
    const unsigned long port = strtoul(addr.c_str() + colon + 1, nullptr, 10);
    if (port == 0 || port > 65535)
    {
        return false;
    }
    out_port = static_cast<uint16_t>(port);
    return true;
}

std::string UrlEncode(const std::string& input)
{
    static const char* kHex = "0123456789ABCDEF";
    std::string out;
    out.reserve(input.size() * 2);
    for (unsigned char c : input)
    {
        if ((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
            c == '-' || c == '_' || c == '.' || c == '~')
        {
            out.push_back(static_cast<char>(c));
        }
        else
        {
            out.push_back('%');
            out.push_back(kHex[(c >> 4) & 0xF]);
            out.push_back(kHex[c & 0xF]);
        }
    }
    return out;
}

// 通过原 Winsock 函数直接向本机 Go 控制面发送轻量 HTTP GET 请求
bool ControlHttpGet(const std::string& path_and_query, std::string& out_body)
{
    uint16_t ctrl_port = 0;
    std::string token;
    if (!ParseControlEndpoint(ctrl_port, token))
    {
        return false;
    }

    BypassGuard bypass;
    SOCKET s = socket(AF_INET, SOCK_STREAM, IPPROTO_TCP);
    if (s == INVALID_SOCKET)
    {
        return false;
    }

    DWORD timeout_ms = 3000;
    setsockopt(s, SOL_SOCKET, SO_RCVTIMEO, reinterpret_cast<const char*>(&timeout_ms), sizeof(timeout_ms));
    setsockopt(s, SOL_SOCKET, SO_SNDTIMEO, reinterpret_cast<const char*>(&timeout_ms), sizeof(timeout_ms));

    sockaddr_in addr{};
    addr.sin_family = AF_INET;
    addr.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
    addr.sin_port = htons(ctrl_port);

    auto do_connect = RealConnect ? RealConnect : &connect;
    auto do_send = RealSend ? RealSend : &send;
    auto do_recv = RealRecv ? RealRecv : &recv;
    auto do_close = RealCloseSocket ? RealCloseSocket : &closesocket;

    if (do_connect(s, reinterpret_cast<const sockaddr*>(&addr), sizeof(addr)) != 0)
    {
        do_close(s);
        return false;
    }

    std::string req = "GET " + path_and_query + " HTTP/1.0\r\nHost: 127.0.0.1\r\nX-CPL-Token: " + token + "\r\nConnection: close\r\n\r\n";
    size_t sent = 0;
    while (sent < req.size())
    {
        const int n = do_send(s, req.data() + sent, static_cast<int>(req.size() - sent), 0);
        if (n <= 0)
        {
            do_close(s);
            return false;
        }
        sent += static_cast<size_t>(n);
    }

    std::string response;
    char buf[512];
    for (;;)
    {
        const int n = do_recv(s, buf, sizeof(buf), 0);
        if (n <= 0)
        {
            break;
        }
        response.append(buf, static_cast<size_t>(n));
        if (response.size() > 8192)
        {
            break;
        }
    }
    do_close(s);

    if (response.find("200 OK") == std::string::npos)
    {
        return false;
    }
    const size_t body_pos = response.find("\r\n\r\n");
    if (body_pos == std::string::npos)
    {
        return false;
    }
    out_body = response.substr(body_pos + 4);
    while (!out_body.empty() && (out_body.back() == '\r' || out_body.back() == '\n' || out_body.back() == ' '))
    {
        out_body.pop_back();
    }
    return true;
}

// 首次产生网络活动时向 Go 常驻引擎登记当前子进程 PID（避开 DllMain Loader Lock）
void EnsureRegisteredWithDaemon()
{
    if (!g_config.transparent_proxy_enabled || g_config.session_id[0] == '\0')
    {
        return;
    }
    bool expected = false;
    if (!g_process_registered.compare_exchange_strong(expected, true))
    {
        return;
    }
#ifdef _WIN64
    const char* arch = "x64";
#else
    const char* arch = "x86";
#endif
    char path[384]{};
    snprintf(
        path,
        sizeof(path),
        "/hook/register?sid=%s&pid=%lu&arch=%s",
        g_config.session_id,
        static_cast<unsigned long>(GetCurrentProcessId()),
        arch);
    std::string ignored;
    ControlHttpGet(path, ignored);
}

bool IsLoopbackOrLocalHost(const std::string& host_lower)
{
    if (host_lower.empty() || host_lower == "localhost" || host_lower == "localhost.localdomain")
    {
        return true;
    }
    if (host_lower.size() > 6 && host_lower.compare(host_lower.size() - 6, 6, ".local") == 0)
    {
        return true;
    }
    in_addr v4{};
    if (inet_pton(AF_INET, host_lower.c_str(), &v4) == 1)
    {
        return true;
    }
    in6_addr v6{};
    if (inet_pton(AF_INET6, host_lower.c_str(), &v6) == 1)
    {
        return true;
    }
    return false;
}

bool ResolveFakeIPForHost(const std::string& host, std::string& out_ip)
{
    std::string lower = host;
    std::transform(lower.begin(), lower.end(), lower.begin(), [](unsigned char c) {
        return static_cast<char>(c >= 'A' && c <= 'Z' ? c - 'A' + 'a' : c);
    });
    while (!lower.empty() && lower.back() == '.')
    {
        lower.pop_back();
    }
    if (IsLoopbackOrLocalHost(lower))
    {
        return false;
    }

    EnsureRegisteredWithDaemon();

    AcquireSRWLockShared(&g_dns_lock);
    auto it = g_fakeip_cache.find(lower);
    if (it != g_fakeip_cache.end())
    {
        out_ip = it->second;
        ReleaseSRWLockShared(&g_dns_lock);
        return true;
    }
    ReleaseSRWLockShared(&g_dns_lock);

    char path[768]{};
    snprintf(
        path,
        sizeof(path),
        "/hook/fakeip?sid=%s&pid=%lu&host=%s",
        g_config.session_id,
        static_cast<unsigned long>(GetCurrentProcessId()),
        UrlEncode(lower).c_str());

    std::string body;
    if (!ControlHttpGet(path, body) || body.empty())
    {
        return false;
    }
    in_addr check{};
    if (inet_pton(AF_INET, body.c_str(), &check) != 1)
    {
        return false;
    }

    AcquireSRWLockExclusive(&g_dns_lock);
    if (g_fakeip_cache.size() > 4096)
    {
        g_fakeip_cache.clear();
    }
    g_fakeip_cache[lower] = body;
    ReleaseSRWLockExclusive(&g_dns_lock);

    out_ip = body;
    return true;
}

bool IsFakeIPv4HostOrder(uint32_t ip_host)
{
    return g_config.fakeip_mask_host != 0 && ((ip_host & g_config.fakeip_mask_host) == g_config.fakeip_net_host);
}

bool IsLoopbackIPv4HostOrder(uint32_t ip_host)
{
    const uint8_t first = static_cast<uint8_t>((ip_host >> 24) & 0xFF);
    return first == 127 || ip_host == 0;
}

bool IsBypassIPv4HostOrder(uint32_t ip_host)
{
    if (IsFakeIPv4HostOrder(ip_host))
    {
        return false;
    }
    const uint8_t first = static_cast<uint8_t>((ip_host >> 24) & 0xFF);
    return first == 0 || first == 127 || first >= 224;
}

bool IsIPv4MappedIPv6(const in6_addr& addr, uint32_t& out_ipv4_net_order)
{
    static const uint8_t kPrefix[12] = {0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xFF, 0xFF};
    if (memcmp(addr.u.Byte, kPrefix, 12) == 0)
    {
        memcpy(&out_ipv4_net_order, addr.u.Byte + 12, 4);
        return true;
    }
    return false;
}

bool IsLoopbackOrUnspecifiedIPv6(const in6_addr& addr)
{
    static const uint8_t kZero[16] = {};
    static const uint8_t kLoopback[16] = {0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1};
    return memcmp(addr.u.Byte, kZero, 16) == 0 || memcmp(addr.u.Byte, kLoopback, 16) == 0;
}

bool IsSocketType(SOCKET s, int expected_type)
{
    int sock_type = 0;
    int opt_len = sizeof(sock_type);
    if (getsockopt(s, SOL_SOCKET, SO_TYPE, reinterpret_cast<char*>(&sock_type), &opt_len) != 0)
    {
        return false;
    }
    return sock_type == expected_type;
}

bool ShouldBlockUdpDestination(const sockaddr* to, int tolen)
{
    if (!g_config.transparent_proxy_enabled || !g_config.block_udp || !to || tolen < static_cast<int>(sizeof(sockaddr_in)))
    {
        return false;
    }
    if (to->sa_family == AF_INET)
    {
        const auto* v4 = reinterpret_cast<const sockaddr_in*>(to);
        const uint32_t ip_host = ntohl(v4->sin_addr.s_addr);
        return !IsLoopbackIPv4HostOrder(ip_host);
    }
    if (to->sa_family == AF_INET6 && tolen >= static_cast<int>(sizeof(sockaddr_in6)))
    {
        const auto* v6 = reinterpret_cast<const sockaddr_in6*>(to);
        uint32_t mapped_net = 0;
        if (IsIPv4MappedIPv6(v6->sin6_addr, mapped_net))
        {
            return !IsLoopbackIPv4HostOrder(ntohl(mapped_net));
        }
        return !IsLoopbackOrUnspecifiedIPv6(v6->sin6_addr);
    }
    return false;
}

// 构造发给本地 Go TCP 中继的 CPL1 路由头
std::vector<char> BuildRelayRouteHeader(const sockaddr* target, int target_len)
{
    std::vector<char> header;
    const size_t sid_len = strlen(g_config.session_id);
    if (sid_len > 255)
    {
        return header;
    }

    header.reserve(4 + 1 + sid_len + 4 + 1 + 16 + 2);
    header.push_back('C');
    header.push_back('P');
    header.push_back('L');
    header.push_back('1');
    header.push_back(static_cast<char>(sid_len));
    header.insert(header.end(), g_config.session_id, g_config.session_id + sid_len);

    const uint32_t pid_be = htonl(GetCurrentProcessId());
    const char* pid_bytes = reinterpret_cast<const char*>(&pid_be);
    header.insert(header.end(), pid_bytes, pid_bytes + 4);

    if (target->sa_family == AF_INET && target_len >= static_cast<int>(sizeof(sockaddr_in)))
    {
        const auto* v4 = reinterpret_cast<const sockaddr_in*>(target);
        header.push_back(0x01);
        const char* ip_bytes = reinterpret_cast<const char*>(&v4->sin_addr.s_addr);
        header.insert(header.end(), ip_bytes, ip_bytes + 4);
        const char* port_bytes = reinterpret_cast<const char*>(&v4->sin_port);
        header.insert(header.end(), port_bytes, port_bytes + 2);
    }
    else if (target->sa_family == AF_INET6 && target_len >= static_cast<int>(sizeof(sockaddr_in6)))
    {
        const auto* v6 = reinterpret_cast<const sockaddr_in6*>(target);
        uint32_t mapped_net = 0;
        if (IsIPv4MappedIPv6(v6->sin6_addr, mapped_net))
        {
            header.push_back(0x01);
            const char* ip_bytes = reinterpret_cast<const char*>(&mapped_net);
            header.insert(header.end(), ip_bytes, ip_bytes + 4);
        }
        else
        {
            header.push_back(0x04);
            const char* ip_bytes = reinterpret_cast<const char*>(v6->sin6_addr.u.Byte);
            header.insert(header.end(), ip_bytes, ip_bytes + 16);
        }
        const char* port_bytes = reinterpret_cast<const char*>(&v6->sin6_port);
        header.insert(header.end(), port_bytes, port_bytes + 2);
    }
    else
    {
        header.clear();
    }
    return header;
}

enum class RedirectDecision
{
    Bypass,
    Block,
    Proxy
};

RedirectDecision ClassifyConnectTarget(
    SOCKET s,
    const sockaddr* name,
    int namelen,
    sockaddr_storage& out_relay_addr,
    int& out_relay_len,
    int& out_block_error)
{
    out_block_error = WSAEACCES;
    if (!g_config.transparent_proxy_enabled || g_config.relay_port == 0 || !name || namelen < static_cast<int>(sizeof(sockaddr_in)))
    {
        return RedirectDecision::Bypass;
    }

    if (IsSocketType(s, SOCK_DGRAM))
    {
        if (ShouldBlockUdpDestination(name, namelen))
        {
            out_block_error = WSAEACCES;
            return RedirectDecision::Block;
        }
        return RedirectDecision::Bypass;
    }

    if (!IsSocketType(s, SOCK_STREAM))
    {
        return RedirectDecision::Bypass;
    }

    if (name->sa_family == AF_INET)
    {
        const auto* v4 = reinterpret_cast<const sockaddr_in*>(name);
        if (v4->sin_port == 0)
        {
            return RedirectDecision::Bypass;
        }
        const uint32_t ip_host = ntohl(v4->sin_addr.s_addr);
        if (IsBypassIPv4HostOrder(ip_host))
        {
            return RedirectDecision::Bypass;
        }

        ZeroMemory(&out_relay_addr, sizeof(out_relay_addr));
        auto* relay_v4 = reinterpret_cast<sockaddr_in*>(&out_relay_addr);
        relay_v4->sin_family = AF_INET;
        relay_v4->sin_addr.s_addr = htonl(INADDR_LOOPBACK);
        relay_v4->sin_port = htons(g_config.relay_port);
        out_relay_len = sizeof(sockaddr_in);
        return RedirectDecision::Proxy;
    }

    if (name->sa_family == AF_INET6 && namelen >= static_cast<int>(sizeof(sockaddr_in6)))
    {
        const auto* v6 = reinterpret_cast<const sockaddr_in6*>(name);
        if (v6->sin6_port == 0 || IsLoopbackOrUnspecifiedIPv6(v6->sin6_addr))
        {
            return RedirectDecision::Bypass;
        }
        uint32_t mapped_net = 0;
        const bool is_v4_mapped = IsIPv4MappedIPv6(v6->sin6_addr, mapped_net);
        if (is_v4_mapped)
        {
            if (IsBypassIPv4HostOrder(ntohl(mapped_net)))
            {
                return RedirectDecision::Bypass;
            }
        }
        else if (g_config.block_ipv6)
        {
            out_block_error = WSAEHOSTUNREACH;
            return RedirectDecision::Block;
        }

        // 双栈 AF_INET6 套接字重定向到 ::ffff:127.0.0.1:relay_port
        ZeroMemory(&out_relay_addr, sizeof(out_relay_addr));
        auto* relay_v6 = reinterpret_cast<sockaddr_in6*>(&out_relay_addr);
        relay_v6->sin6_family = AF_INET6;
        relay_v6->sin6_port = htons(g_config.relay_port);
        relay_v6->sin6_addr.u.Byte[10] = 0xFF;
        relay_v6->sin6_addr.u.Byte[11] = 0xFF;
        relay_v6->sin6_addr.u.Byte[12] = 127;
        relay_v6->sin6_addr.u.Byte[13] = 0;
        relay_v6->sin6_addr.u.Byte[14] = 0;
        relay_v6->sin6_addr.u.Byte[15] = 1;
        out_relay_len = sizeof(sockaddr_in6);
        return RedirectDecision::Proxy;
    }

    return RedirectDecision::Bypass;
}

void RecordProxiedSocket(SOCKET s, const sockaddr* target, int target_len, const std::vector<char>& header)
{
    ProxiedSocketState state{};
    memcpy(&state.original_peer, target, static_cast<size_t>(target_len));
    state.original_peer_len = target_len;
    state.route_header = header;
    state.header_sent = false;

    AcquireSRWLockExclusive(&g_sock_lock);
    g_proxied_sockets[s] = std::move(state);
    ReleaseSRWLockExclusive(&g_sock_lock);
}

// 确保透明代理套接字在首个业务收发前完整送达 CPL1 路由头（兼容非阻塞与 IOCP 套接字）
bool EnsureHeaderSent(SOCKET s)
{
    std::vector<char> pending_header;
    AcquireSRWLockShared(&g_sock_lock);
    auto it = g_proxied_sockets.find(s);
    if (it == g_proxied_sockets.end() || it->second.header_sent)
    {
        ReleaseSRWLockShared(&g_sock_lock);
        return true;
    }
    pending_header = it->second.route_header;
    ReleaseSRWLockShared(&g_sock_lock);

    if (pending_header.empty())
    {
        return true;
    }

    auto do_send = RealSend ? RealSend : &send;
    size_t sent = 0;
    while (sent < pending_header.size())
    {
        const int n = do_send(s, pending_header.data() + sent, static_cast<int>(pending_header.size() - sent), 0);
        if (n > 0)
        {
            sent += static_cast<size_t>(n);
            continue;
        }
        const int err = WSAGetLastError();
        if (err == WSAEWOULDBLOCK)
        {
            fd_set write_fds{};
            FD_ZERO(&write_fds);
            FD_SET(s, &write_fds);
            timeval tv{};
            tv.tv_sec = 0;
            tv.tv_usec = 200000;
            if (select(0, nullptr, &write_fds, nullptr, &tv) > 0)
            {
                continue;
            }
        }
        return false;
    }

    AcquireSRWLockExclusive(&g_sock_lock);
    auto found = g_proxied_sockets.find(s);
    if (found != g_proxied_sockets.end())
    {
        found->second.header_sent = true;
    }
    ReleaseSRWLockExclusive(&g_sock_lock);
    return true;
}

int WSAAPI HookConnect(SOCKET s, const sockaddr* name, int namelen)
{
    if (g_bypass_depth > 0)
    {
        return RealConnect(s, name, namelen);
    }

    sockaddr_storage relay_addr{};
    int relay_len = 0;
    int block_err = WSAEACCES;
    const RedirectDecision decision = ClassifyConnectTarget(s, name, namelen, relay_addr, relay_len, block_err);
    if (decision == RedirectDecision::Bypass)
    {
        return RealConnect(s, name, namelen);
    }
    if (decision == RedirectDecision::Block)
    {
        WSASetLastError(block_err);
        return SOCKET_ERROR;
    }

    EnsureRegisteredWithDaemon();
    const std::vector<char> header = BuildRelayRouteHeader(name, namelen);
    if (header.empty())
    {
        return RealConnect(s, name, namelen);
    }
    RecordProxiedSocket(s, name, namelen, header);

    const int rc = RealConnect(s, reinterpret_cast<const sockaddr*>(&relay_addr), relay_len);
    if (rc == 0)
    {
        if (!EnsureHeaderSent(s))
        {
            WSASetLastError(WSAECONNRESET);
            return SOCKET_ERROR;
        }
        return 0;
    }
    const int err = WSAGetLastError();
    if (err != WSAEWOULDBLOCK && err != WSAEINPROGRESS)
    {
        AcquireSRWLockExclusive(&g_sock_lock);
        g_proxied_sockets.erase(s);
        ReleaseSRWLockExclusive(&g_sock_lock);
    }
    WSASetLastError(err);
    return rc;
}

int WSAAPI HookWSAConnect(
    SOCKET s,
    const sockaddr* name,
    int namelen,
    LPWSABUF lpCallerData,
    LPWSABUF lpCalleeData,
    LPQOS lpSQOS,
    LPQOS lpGQOS)
{
    if (g_bypass_depth > 0)
    {
        return RealWSAConnect(s, name, namelen, lpCallerData, lpCalleeData, lpSQOS, lpGQOS);
    }

    sockaddr_storage relay_addr{};
    int relay_len = 0;
    int block_err = WSAEACCES;
    const RedirectDecision decision = ClassifyConnectTarget(s, name, namelen, relay_addr, relay_len, block_err);
    if (decision == RedirectDecision::Bypass)
    {
        return RealWSAConnect(s, name, namelen, lpCallerData, lpCalleeData, lpSQOS, lpGQOS);
    }
    if (decision == RedirectDecision::Block)
    {
        WSASetLastError(block_err);
        return SOCKET_ERROR;
    }

    EnsureRegisteredWithDaemon();
    const std::vector<char> header = BuildRelayRouteHeader(name, namelen);
    if (header.empty())
    {
        return RealWSAConnect(s, name, namelen, lpCallerData, lpCalleeData, lpSQOS, lpGQOS);
    }
    RecordProxiedSocket(s, name, namelen, header);

    const int rc = RealWSAConnect(s, reinterpret_cast<const sockaddr*>(&relay_addr), relay_len, lpCallerData, lpCalleeData, lpSQOS, lpGQOS);
    if (rc == 0)
    {
        if (!EnsureHeaderSent(s))
        {
            WSASetLastError(WSAECONNRESET);
            return SOCKET_ERROR;
        }
        return 0;
    }
    const int err = WSAGetLastError();
    if (err != WSAEWOULDBLOCK && err != WSAEINPROGRESS)
    {
        AcquireSRWLockExclusive(&g_sock_lock);
        g_proxied_sockets.erase(s);
        ReleaseSRWLockExclusive(&g_sock_lock);
    }
    WSASetLastError(err);
    return rc;
}

BOOL PASCAL HookConnectEx(
    SOCKET s,
    const sockaddr* name,
    int namelen,
    PVOID lpSendBuffer,
    DWORD dwSendDataLength,
    LPDWORD lpdwBytesSent,
    LPOVERLAPPED lpOverlapped)
{
    if (!RealConnectEx)
    {
        WSASetLastError(WSAEOPNOTSUPP);
        return FALSE;
    }
    if (g_bypass_depth > 0)
    {
        return RealConnectEx(s, name, namelen, lpSendBuffer, dwSendDataLength, lpdwBytesSent, lpOverlapped);
    }

    sockaddr_storage relay_addr{};
    int relay_len = 0;
    int block_err = WSAEACCES;
    const RedirectDecision decision = ClassifyConnectTarget(s, name, namelen, relay_addr, relay_len, block_err);
    if (decision == RedirectDecision::Bypass)
    {
        return RealConnectEx(s, name, namelen, lpSendBuffer, dwSendDataLength, lpdwBytesSent, lpOverlapped);
    }
    if (decision == RedirectDecision::Block)
    {
        WSASetLastError(block_err);
        return FALSE;
    }

    EnsureRegisteredWithDaemon();
    const std::vector<char> header = BuildRelayRouteHeader(name, namelen);
    if (header.empty())
    {
        return RealConnectEx(s, name, namelen, lpSendBuffer, dwSendDataLength, lpdwBytesSent, lpOverlapped);
    }
    RecordProxiedSocket(s, name, namelen, header);

    // 若调用方未附带初始载荷，直接走原生异步 ConnectEx 保留 IOCP 完成事件，首个 send/recv 自动补发路由头
    const BOOL ok = RealConnectEx(
        s,
        reinterpret_cast<const sockaddr*>(&relay_addr),
        relay_len,
        lpSendBuffer,
        dwSendDataLength,
        lpdwBytesSent,
        lpOverlapped);
    if (ok)
    {
        EnsureHeaderSent(s);
        return TRUE;
    }
    const int err = WSAGetLastError();
    if (err != WSA_IO_PENDING && err != WSAEWOULDBLOCK)
    {
        AcquireSRWLockExclusive(&g_sock_lock);
        g_proxied_sockets.erase(s);
        ReleaseSRWLockExclusive(&g_sock_lock);
    }
    WSASetLastError(err);
    return FALSE;
}

int WSAAPI HookWSAIoctl(
    SOCKET s,
    DWORD dwIoControlCode,
    LPVOID lpvInBuffer,
    DWORD cbInBuffer,
    LPVOID lpvOutBuffer,
    DWORD cbOutBuffer,
    LPDWORD lpcbBytesReturned,
    LPWSAOVERLAPPED lpOverlapped,
    LPWSAOVERLAPPED_COMPLETION_ROUTINE lpCompletionRoutine)
{
    const int rc = RealWSAIoctl(
        s,
        dwIoControlCode,
        lpvInBuffer,
        cbInBuffer,
        lpvOutBuffer,
        cbOutBuffer,
        lpcbBytesReturned,
        lpOverlapped,
        lpCompletionRoutine);

    if (rc == 0 &&
        dwIoControlCode == SIO_GET_EXTENSION_FUNCTION_POINTER &&
        lpvInBuffer && cbInBuffer >= sizeof(GUID) &&
        lpvOutBuffer && cbOutBuffer >= sizeof(LPFN_CONNECTEX))
    {
        static const GUID kConnectExGuid = WSAID_CONNECTEX;
        if (memcmp(lpvInBuffer, &kConnectExGuid, sizeof(GUID)) == 0)
        {
            auto* out_fn = reinterpret_cast<LPFN_CONNECTEX*>(lpvOutBuffer);
            if (*out_fn && *out_fn != HookConnectEx)
            {
                RealConnectEx = *out_fn;
                *out_fn = HookConnectEx;
            }
        }
    }
    return rc;
}

int WSAAPI HookGetPeerName(SOCKET s, sockaddr* name, int* namelen)
{
    if (g_bypass_depth == 0 && name && namelen)
    {
        AcquireSRWLockShared(&g_sock_lock);
        auto it = g_proxied_sockets.find(s);
        if (it != g_proxied_sockets.end())
        {
            if (*namelen < it->second.original_peer_len)
            {
                ReleaseSRWLockShared(&g_sock_lock);
                WSASetLastError(WSAEFAULT);
                return SOCKET_ERROR;
            }
            memcpy(name, &it->second.original_peer, static_cast<size_t>(it->second.original_peer_len));
            *namelen = it->second.original_peer_len;
            ReleaseSRWLockShared(&g_sock_lock);
            return 0;
        }
        ReleaseSRWLockShared(&g_sock_lock);
    }
    return RealGetPeerName(s, name, namelen);
}

int WSAAPI HookCloseSocket(SOCKET s)
{
    AcquireSRWLockExclusive(&g_sock_lock);
    g_proxied_sockets.erase(s);
    ReleaseSRWLockExclusive(&g_sock_lock);
    return RealCloseSocket(s);
}

int WSAAPI HookSend(SOCKET s, const char* buf, int len, int flags)
{
    if (g_bypass_depth == 0)
    {
        if (!EnsureHeaderSent(s))
        {
            WSASetLastError(WSAECONNRESET);
            return SOCKET_ERROR;
        }
    }
    return RealSend(s, buf, len, flags);
}

int WSAAPI HookWSASend(
    SOCKET s,
    LPWSABUF lpBuffers,
    DWORD dwBufferCount,
    LPDWORD lpNumberOfBytesSent,
    DWORD dwFlags,
    LPWSAOVERLAPPED lpOverlapped,
    LPWSAOVERLAPPED_COMPLETION_ROUTINE lpCompletionRoutine)
{
    if (g_bypass_depth == 0)
    {
        if (!EnsureHeaderSent(s))
        {
            WSASetLastError(WSAECONNRESET);
            return SOCKET_ERROR;
        }
    }
    return RealWSASend(s, lpBuffers, dwBufferCount, lpNumberOfBytesSent, dwFlags, lpOverlapped, lpCompletionRoutine);
}

int WSAAPI HookRecv(SOCKET s, char* buf, int len, int flags)
{
    if (g_bypass_depth == 0)
    {
        EnsureHeaderSent(s);
    }
    return RealRecv(s, buf, len, flags);
}

int WSAAPI HookWSARecv(
    SOCKET s,
    LPWSABUF lpBuffers,
    DWORD dwBufferCount,
    LPDWORD lpNumberOfBytesRecvd,
    LPDWORD lpFlags,
    LPWSAOVERLAPPED lpOverlapped,
    LPWSAOVERLAPPED_COMPLETION_ROUTINE lpCompletionRoutine)
{
    if (g_bypass_depth == 0)
    {
        EnsureHeaderSent(s);
    }
    return RealWSARecv(s, lpBuffers, dwBufferCount, lpNumberOfBytesRecvd, lpFlags, lpOverlapped, lpCompletionRoutine);
}

int WSAAPI HookSendTo(SOCKET s, const char* buf, int len, int flags, const sockaddr* to, int tolen)
{
    if (g_bypass_depth == 0 && IsSocketType(s, SOCK_DGRAM) && ShouldBlockUdpDestination(to, tolen))
    {
        WSASetLastError(WSAEACCES);
        return SOCKET_ERROR;
    }
    return RealSendTo(s, buf, len, flags, to, tolen);
}

int WSAAPI HookWSASendTo(
    SOCKET s,
    LPWSABUF lpBuffers,
    DWORD dwBufferCount,
    LPDWORD lpNumberOfBytesSent,
    DWORD dwFlags,
    const sockaddr* lpTo,
    int iToLen,
    LPWSAOVERLAPPED lpOverlapped,
    LPWSAOVERLAPPED_COMPLETION_ROUTINE lpCompletionRoutine)
{
    if (g_bypass_depth == 0 && IsSocketType(s, SOCK_DGRAM) && ShouldBlockUdpDestination(lpTo, iToLen))
    {
        WSASetLastError(WSAEACCES);
        return SOCKET_ERROR;
    }
    return RealWSASendTo(s, lpBuffers, dwBufferCount, lpNumberOfBytesSent, dwFlags, lpTo, iToLen, lpOverlapped, lpCompletionRoutine);
}

int WSAAPI HookGetAddrInfo(PCSTR nodename, PCSTR servname, const addrinfo* hints, addrinfo** res)
{
    if (g_bypass_depth == 0 && g_config.transparent_proxy_enabled && nodename && nodename[0] != '\0')
    {
        if (g_config.block_ipv6 && hints && hints->ai_family == AF_INET6 && !IsLoopbackOrLocalHost(nodename))
        {
            return WSAHOST_NOT_FOUND;
        }
        if (g_config.remote_dns_fakeip)
        {
            std::string fake_ip;
            if (ResolveFakeIPForHost(nodename, fake_ip))
            {
                addrinfo numeric_hints{};
                if (hints)
                {
                    numeric_hints = *hints;
                }
                numeric_hints.ai_family = AF_INET;
                numeric_hints.ai_flags = (numeric_hints.ai_flags & ~AI_CANONNAME) | AI_NUMERICHOST;
                return RealGetAddrInfo(fake_ip.c_str(), servname, &numeric_hints, res);
            }
        }
    }
    return RealGetAddrInfo(nodename, servname, hints, res);
}

int WSAAPI HookGetAddrInfoW(PCWSTR nodename, PCWSTR servname, const ADDRINFOW* hints, PADDRINFOW* res)
{
    if (g_bypass_depth == 0 && g_config.transparent_proxy_enabled && nodename && nodename[0] != L'\0')
    {
        char host_utf8[512]{};
        const int len = WideCharToMultiByte(CP_UTF8, 0, nodename, -1, host_utf8, sizeof(host_utf8), nullptr, nullptr);
        if (len > 1)
        {
            if (g_config.block_ipv6 && hints && hints->ai_family == AF_INET6 && !IsLoopbackOrLocalHost(host_utf8))
            {
                return WSAHOST_NOT_FOUND;
            }
            if (g_config.remote_dns_fakeip)
            {
                std::string fake_ip;
                if (ResolveFakeIPForHost(host_utf8, fake_ip))
                {
                    wchar_t fake_ip_w[64]{};
                    MultiByteToWideChar(CP_UTF8, 0, fake_ip.c_str(), -1, fake_ip_w, ARRAYSIZE(fake_ip_w));
                    ADDRINFOW numeric_hints{};
                    if (hints)
                    {
                        numeric_hints = *hints;
                    }
                    numeric_hints.ai_family = AF_INET;
                    numeric_hints.ai_flags = (numeric_hints.ai_flags & ~AI_CANONNAME) | AI_NUMERICHOST;
                    return RealGetAddrInfoW(fake_ip_w, servname, &numeric_hints, res);
                }
            }
        }
    }
    return RealGetAddrInfoW(nodename, servname, hints, res);
}

int WSAAPI HookGetAddrInfoExW(
    PCWSTR pName,
    PCWSTR pServiceName,
    DWORD dwNameSpace,
    LPGUID lpNspId,
    const ADDRINFOEXW* hints,
    PADDRINFOEXW* ppResult,
    timeval* timeout,
    LPOVERLAPPED lpOverlapped,
    LPLOOKUPSERVICE_COMPLETION_ROUTINE lpCompletionRoutine,
    LPHANDLE lpHandle)
{
    if (g_bypass_depth == 0 && g_config.transparent_proxy_enabled && pName && pName[0] != L'\0')
    {
        char host_utf8[512]{};
        const int len = WideCharToMultiByte(CP_UTF8, 0, pName, -1, host_utf8, sizeof(host_utf8), nullptr, nullptr);
        if (len > 1)
        {
            if (g_config.block_ipv6 && hints && hints->ai_family == AF_INET6 && !IsLoopbackOrLocalHost(host_utf8))
            {
                return WSAHOST_NOT_FOUND;
            }
            if (g_config.remote_dns_fakeip)
            {
                std::string fake_ip;
                if (ResolveFakeIPForHost(host_utf8, fake_ip))
                {
                    wchar_t fake_ip_w[64]{};
                    MultiByteToWideChar(CP_UTF8, 0, fake_ip.c_str(), -1, fake_ip_w, ARRAYSIZE(fake_ip_w));
                    ADDRINFOEXW numeric_hints{};
                    if (hints)
                    {
                        numeric_hints = *hints;
                    }
                    numeric_hints.ai_family = AF_INET;
                    numeric_hints.ai_flags = (numeric_hints.ai_flags & ~AI_CANONNAME) | AI_NUMERICHOST;
                    return RealGetAddrInfoExW(
                        fake_ip_w,
                        pServiceName,
                        dwNameSpace,
                        lpNspId,
                        &numeric_hints,
                        ppResult,
                        timeout,
                        nullptr,
                        nullptr,
                        nullptr);
                }
            }
        }
    }
    return RealGetAddrInfoExW(pName, pServiceName, dwNameSpace, lpNspId, hints, ppResult, timeout, lpOverlapped, lpCompletionRoutine, lpHandle);
}

hostent* WSAAPI HookGetHostByName(const char* name)
{
    if (g_bypass_depth == 0 && g_config.transparent_proxy_enabled && g_config.remote_dns_fakeip && name && name[0] != '\0')
    {
        std::string fake_ip;
        if (ResolveFakeIPForHost(name, fake_ip))
        {
            return RealGetHostByName(fake_ip.c_str());
        }
    }
    return RealGetHostByName(name);
}

template <typename Fn>
bool AttachWinsockExport(HMODULE ws2, const char* name, Fn& real_fn, Fn hook_fn, bool required)
{
    FARPROC proc = GetProcAddress(ws2, name);
    if (!proc)
    {
        if (required)
        {
            LogDiagnostic(L"GetProcAddress(ws2_32)", GetLastError(), L"required Winsock export missing");
            return false;
        }
        return true;
    }
    real_fn = reinterpret_cast<Fn>(proc);
    const LONG status = DetourAttach(reinterpret_cast<PVOID*>(&real_fn), reinterpret_cast<PVOID>(hook_fn));
    if (status != NO_ERROR)
    {
        LogDiagnostic(L"DetourAttach(ws2_32)", static_cast<DWORD>(status), L"Winsock hook attach failed");
        return !required;
    }
    return true;
}

bool AttachWinsockExportsInTransaction(HMODULE ws2)
{
    if (!AttachWinsockExport(ws2, "connect", RealConnect, HookConnect, true)) return false;
    if (!AttachWinsockExport(ws2, "WSAConnect", RealWSAConnect, HookWSAConnect, true)) return false;
    if (!AttachWinsockExport(ws2, "WSAIoctl", RealWSAIoctl, HookWSAIoctl, true)) return false;
    if (!AttachWinsockExport(ws2, "getpeername", RealGetPeerName, HookGetPeerName, true)) return false;
    if (!AttachWinsockExport(ws2, "closesocket", RealCloseSocket, HookCloseSocket, true)) return false;
    if (!AttachWinsockExport(ws2, "send", RealSend, HookSend, true)) return false;
    if (!AttachWinsockExport(ws2, "WSASend", RealWSASend, HookWSASend, true)) return false;
    if (!AttachWinsockExport(ws2, "recv", RealRecv, HookRecv, true)) return false;
    if (!AttachWinsockExport(ws2, "WSARecv", RealWSARecv, HookWSARecv, true)) return false;
    if (!AttachWinsockExport(ws2, "sendto", RealSendTo, HookSendTo, true)) return false;
    if (!AttachWinsockExport(ws2, "WSASendTo", RealWSASendTo, HookWSASendTo, true)) return false;
    if (!AttachWinsockExport(ws2, "getaddrinfo", RealGetAddrInfo, HookGetAddrInfo, true)) return false;
    if (!AttachWinsockExport(ws2, "GetAddrInfoW", RealGetAddrInfoW, HookGetAddrInfoW, true)) return false;
    if (!AttachWinsockExport(ws2, "GetAddrInfoExW", RealGetAddrInfoExW, HookGetAddrInfoExW, false)) return false;
    if (!AttachWinsockExport(ws2, "gethostbyname", RealGetHostByName, HookGetHostByName, false)) return false;
    return true;
}

HMODULE WINAPI HookLoadLibraryExW(LPCWSTR lpLibFileName, HANDLE hFile, DWORD dwFlags)
{
    HMODULE mod = RealLoadLibraryExW(lpLibFileName, hFile, dwFlags);
    if (mod && g_config.transparent_proxy_enabled && !g_net_hooks_installed && lpLibFileName)
    {
        if (wcsstr(lpLibFileName, L"ws2_32") || wcsstr(lpLibFileName, L"WS2_32"))
        {
            AcquireSRWLockExclusive(&g_net_lock);
            if (!g_net_hooks_installed)
            {
                HMODULE ws2 = GetModuleHandleW(L"ws2_32.dll");
                if (ws2 && DetourTransactionBegin() == NO_ERROR)
                {
                    if (AttachWinsockExportsInTransaction(ws2) && DetourTransactionCommit() == NO_ERROR)
                    {
                        g_net_hooks_installed = true;
                        LogInfo(L"deferred Winsock hooks installed after ws2_32 load");
                    }
                    else
                    {
                        DetourTransactionAbort();
                    }
                }
            }
            ReleaseSRWLockExclusive(&g_net_lock);
        }
    }
    return mod;
}

std::vector<std::wstring> SplitPipeDelimited(const wchar_t* text)
{
    std::vector<std::wstring> parts;
    if (!text)
    {
        return parts;
    }
    const wchar_t* start = text;
    const wchar_t* p = text;
    while (*p)
    {
        if (*p == L'|')
        {
            parts.emplace_back(start, static_cast<size_t>(p - start));
            start = p + 1;
        }
        ++p;
    }
    parts.emplace_back(start, static_cast<size_t>(p - start));
    return parts;
}

}  // namespace

bool AttachNetworkHooks()
{
    if (!g_config.transparent_proxy_enabled)
    {
        return true;
    }
    if (g_net_hooks_installed)
    {
        return true;
    }

    HMODULE ws2 = GetModuleHandleW(L"ws2_32.dll");
    if (ws2)
    {
        if (!AttachWinsockExportsInTransaction(ws2))
        {
            return false;
        }
        g_net_hooks_installed = true;
        return true;
    }

    // 目标进程尚未加载 ws2_32.dll 时，挂接 LoadLibraryExW 实现延迟安装，绝不在 DllMain 中 LoadLibrary
    if (!g_loader_hook_installed)
    {
        HMODULE kernelbase = GetModuleHandleW(L"kernelbase.dll");
        FARPROC proc = kernelbase ? GetProcAddress(kernelbase, "LoadLibraryExW") : nullptr;
        if (proc)
        {
            RealLoadLibraryExW = reinterpret_cast<decltype(&LoadLibraryExW)>(proc);
            if (DetourAttach(reinterpret_cast<PVOID*>(&RealLoadLibraryExW), reinterpret_cast<PVOID>(HookLoadLibraryExW)) == NO_ERROR)
            {
                g_loader_hook_installed = true;
            }
        }
    }
    return true;
}

}  // namespace HookCore

// 导出热接管入口：支持对已运行进程动态安装或重绑定透明代理（仅影响新建 TCP 连接）
extern "C" __declspec(dllexport) DWORD WINAPI AttachTransparentProxyW(LPCWSTR arg)
{
    if (!arg || arg[0] == L'\0')
    {
        return ERROR_INVALID_PARAMETER;
    }
    const auto parts = HookCore::SplitPipeDelimited(arg);
    if (parts.size() < 9)
    {
        return ERROR_INVALID_PARAMETER;
    }

    AcquireSRWLockExclusive(&HookCore::g_net_lock);

    const unsigned long relay_port = wcstoul(parts[0].c_str(), nullptr, 10);
    if (relay_port == 0 || relay_port > 65535)
    {
        ReleaseSRWLockExclusive(&HookCore::g_net_lock);
        return ERROR_INVALID_PARAMETER;
    }
    HookCore::g_config.relay_port = static_cast<uint16_t>(relay_port);
    HookCore::g_config.transparent_proxy_enabled = true;

    std::wstring ctrl_pipe = parts[1] + L"|" + parts[2];
    StringCchCopyW(HookCore::g_config.control_pipe, ARRAYSIZE(HookCore::g_config.control_pipe), ctrl_pipe.c_str());
    WideCharToMultiByte(CP_UTF8, 0, parts[3].c_str(), -1, HookCore::g_config.session_id, sizeof(HookCore::g_config.session_id), nullptr, nullptr);

    HookCore::g_config.remote_dns_fakeip = (parts[4] != L"0");
    HookCore::g_config.block_udp = (parts[5] != L"0");
    HookCore::g_config.block_ipv6 = (parts[6] != L"0");
    HookCore::g_config.fakeip_net_host = wcstoul(parts[7].c_str(), nullptr, 10);
    HookCore::g_config.fakeip_mask_host = wcstoul(parts[8].c_str(), nullptr, 10);

    if (parts.size() >= 13)
    {
        if (!parts[9].empty()) StringCchCopyW(HookCore::g_config.hook_dll_x64, ARRAYSIZE(HookCore::g_config.hook_dll_x64), parts[9].c_str());
        if (!parts[10].empty()) StringCchCopyW(HookCore::g_config.hook_dll_x86, ARRAYSIZE(HookCore::g_config.hook_dll_x86), parts[10].c_str());
        if (!parts[11].empty()) StringCchCopyW(HookCore::g_config.injector_x64, ARRAYSIZE(HookCore::g_config.injector_x64), parts[11].c_str());
        if (!parts[12].empty()) StringCchCopyW(HookCore::g_config.injector_x86, ARRAYSIZE(HookCore::g_config.injector_x86), parts[12].c_str());
    }

    // 清空旧 FakeIP 缓存以便重绑定到新 Session
    AcquireSRWLockExclusive(&HookCore::g_dns_lock);
    HookCore::g_fakeip_cache.clear();
    ReleaseSRWLockExclusive(&HookCore::g_dns_lock);
    HookCore::g_process_registered.store(false);

    // 同步写入当前进程环境变量，确保热接管后派生的子进程自动继承透明代理
    HookCore::SetProcessHookEnvFromConfig();

    DWORD result = ERROR_SUCCESS;
    if (!HookCore::g_net_hooks_installed || !HookCore::IsProcessHooksInstalled())
    {
        // 热接管阶段处于普通远程线程（非 DllMain），可安全加载 ws2_32.dll
        if (!GetModuleHandleW(L"ws2_32.dll"))
        {
            LoadLibraryW(L"ws2_32.dll");
        }
        LONG status = DetourTransactionBegin();
        if (status != NO_ERROR)
        {
            result = static_cast<DWORD>(status);
        }
        else
        {
            bool ok = true;
            if (!HookCore::IsProcessHooksInstalled() && !HookCore::AttachProcessHooks())
            {
                ok = false;
            }
            if (ok && !HookCore::AttachNetworkHooks())
            {
                ok = false;
            }
            if (!ok)
            {
                DetourTransactionAbort();
                result = ERROR_DLL_INIT_FAILED;
            }
            else
            {
                status = DetourTransactionCommit();
                if (status != NO_ERROR)
                {
                    result = static_cast<DWORD>(status);
                }
            }
        }
    }

    ReleaseSRWLockExclusive(&HookCore::g_net_lock);

    if (result == ERROR_SUCCESS)
    {
        HookCore::EnsureRegisteredWithDaemon();
        HookCore::LogInfo(L"hot-attach transparent proxy active");
    }
    return result;
}

using System.ComponentModel;
using System.Diagnostics;
using System.IO;
using System.Net.Http;
using System.Text;
using System.Text.Json;

namespace ProxyLauncherGui;

internal sealed record ManagedProcessInfo(
    uint Pid,
    uint ParentPid,
    string SessionId,
    string AppName,
    string PresetName,
    string Proxy,
    string ProxyMode,
    string ImagePath,
    string Arch,
    bool HotAttached,
    long ActiveConns,
    long TotalConns,
    long BytesUp,
    long BytesDown,
    string StartedAt)
{
    public string ModeLabel => HotAttached ? "热接管 · 透明" : "透明代理";
    public string ProxyLabel => string.IsNullOrWhiteSpace(Proxy) ? "直连 (NOPROXY)" : Proxy;
    public string TrafficSummary => $"连接 {ActiveConns}/{TotalConns} · ↑{FormatBytes(BytesUp)} ↓{FormatBytes(BytesDown)}";

    private static string FormatBytes(long bytes)
    {
        if (bytes < 1024) return $"{bytes}B";
        if (bytes < 1024 * 1024) return $"{bytes / 1024.0:F1}KB";
        return $"{bytes / (1024.0 * 1024.0):F1}MB";
    }
}

internal sealed record SystemProcessInfo(
    uint Pid,
    uint ParentPid,
    string Name,
    string ImagePath,
    string Arch,
    bool Managed)
{
    public string StatusText => Managed ? "已接管" : "未接管";
}

internal sealed record DaemonLogEntry(
    ulong Seq,
    string Timestamp,
    string Level,
    string Category,
    uint Pid,
    string? SessionId,
    string Message);

internal sealed record ProxyTestResult(
    bool Ok,
    long LatencyMs,
    string Target,
    string? Error);

internal sealed record GuardStatusInfo(
    bool Enabled,
    bool Monitoring,
    int Active,
    int Pending,
    string[]? Patterns,
    string[]? Matched,
    string? Error);

internal sealed record DaemonEventPacket(
    string Type,
    DaemonLogEntry? Log,
    ManagedProcessInfo[]? Processes,
    string? GuardMsg);

internal sealed class TargetAlreadyRunningWithPidsException(string message, uint[] pids)
    : TargetAlreadyRunningException(message)
{
    public uint[] Pids { get; } = pids;
}

internal sealed record DaemonLaunchRequest(
    string AppName,
    string PresetName,
    string Executable,
    string? PackageAppId,
    string ProxyMode,
    string Proxy,
    string Timezone,
    string Language,
    bool StrictChildInjection,
    bool Chromium,
    string[] Arguments,
    bool RemoteDnsFakeIp,
    bool BlockUdp,
    bool BlockIpv6,
    string? FakeIpCidr);

// 托管常驻 Go 引擎的生命周期、HTTP/JSON 控制通道与实时 NDJSON 事件流
internal sealed class DaemonClient : IDisposable
{
    private static readonly JsonSerializerOptions JsonOptions = new(JsonSerializerDefaults.Web);
    private readonly string _enginePath = Path.Combine(AppContext.BaseDirectory, "engine", "ProxyLaunchEngine.exe");
    private readonly SemaphoreSlim _startLock = new(1, 1);
    private readonly HttpClient _http = new() { Timeout = TimeSpan.FromSeconds(25) };
    private readonly HttpClient _streamHttp = new() { Timeout = Timeout.InfiniteTimeSpan };

    private Process? _daemonProcess;
    private string? _baseUrl;
    private string? _token;
    private CancellationTokenSource? _eventCts;
    private IReadOnlyList<string>? _timezones;
    private bool _disposed;

    public event Action<DaemonLogEntry>? LogReceived;
    public event Action<ManagedProcessInfo[]>? ManagedProcessesChanged;
    public event Action<string>? GuardAlertReceived;

    public ushort RelayPort { get; private set; }
    public bool IsRunning => _daemonProcess is { HasExited: false } && _baseUrl is not null;

    public async Task EnsureStartedAsync()
    {
        if (IsRunning)
        {
            return;
        }
        await _startLock.WaitAsync();
        try
        {
            if (IsRunning)
            {
                return;
            }
            if (!File.Exists(_enginePath))
            {
                throw new FileNotFoundException("找不到启动核心，请从完整的运行目录启动。", _enginePath);
            }

            var startInfo = new ProcessStartInfo(_enginePath)
            {
                UseShellExecute = false,
                CreateNoWindow = true,
                RedirectStandardOutput = true,
                RedirectStandardError = true,
                StandardOutputEncoding = Encoding.UTF8,
                StandardErrorEncoding = Encoding.UTF8,
                WorkingDirectory = Path.GetDirectoryName(_enginePath)!
            };
            startInfo.ArgumentList.Add("--daemon");
            startInfo.ArgumentList.Add("--parent-pid");
            startInfo.ArgumentList.Add(Environment.ProcessId.ToString());

            var process = Process.Start(startInfo) ?? throw new Win32Exception("无法启动常驻代理引擎。");
            using var timeoutCts = new CancellationTokenSource(TimeSpan.FromSeconds(8));
            var handshakeLine = await process.StandardOutput.ReadLineAsync(timeoutCts.Token);
            if (string.IsNullOrWhiteSpace(handshakeLine))
            {
                var errText = await process.StandardError.ReadToEndAsync();
                try { process.Kill(); } catch { }
                throw new InvalidOperationException(string.IsNullOrWhiteSpace(errText) ? "常驻引擎握手失败。" : errText.Trim());
            }

            var handshake = JsonSerializer.Deserialize<HandshakePayload>(handshakeLine, JsonOptions)
                ?? throw new InvalidOperationException("无法解析常驻引擎握手数据。");
            _daemonProcess = process;
            _baseUrl = "http://" + handshake.ControlAddr;
            _token = handshake.Token;
            RelayPort = handshake.RelayPort;

            StartEventStreamLoop();
        }
        finally
        {
            _startLock.Release();
        }
    }

    private void StartEventStreamLoop()
    {
        _eventCts?.Cancel();
        _eventCts = new CancellationTokenSource();
        var ct = _eventCts.Token;
        _ = Task.Run(async () =>
        {
            while (!ct.IsCancellationRequested && IsRunning)
            {
                try
                {
                    using var req = CreateRequest(HttpMethod.Get, "/api/events");
                    using var resp = await _streamHttp.SendAsync(req, HttpCompletionOption.ResponseHeadersRead, ct);
                    resp.EnsureSuccessStatusCode();
                    await using var stream = await resp.Content.ReadAsStreamAsync(ct);
                    using var reader = new StreamReader(stream, Encoding.UTF8);
                    while (!ct.IsCancellationRequested)
                    {
                        var line = await reader.ReadLineAsync(ct);
                        if (line is null)
                        {
                            break;
                        }
                        if (string.IsNullOrWhiteSpace(line))
                        {
                            continue;
                        }
                        var evt = JsonSerializer.Deserialize<DaemonEventPacket>(line, JsonOptions);
                        if (evt is null)
                        {
                            continue;
                        }
                        if (evt.Type == "log" && evt.Log is not null)
                        {
                            LogReceived?.Invoke(evt.Log);
                        }
                        else if (evt.Type == "processes" && evt.Processes is not null)
                        {
                            ManagedProcessesChanged?.Invoke(evt.Processes);
                        }
                        else if (evt.Type == "guard" && !string.IsNullOrWhiteSpace(evt.GuardMsg))
                        {
                            GuardAlertReceived?.Invoke(evt.GuardMsg);
                        }
                    }
                }
                catch (OperationCanceledException)
                {
                    return;
                }
                catch
                {
                    await Task.Delay(800, ct);
                }
            }
        }, ct);
    }

    public async Task<IReadOnlyList<string>> GetTimezonesAsync()
    {
        if (_timezones is not null)
        {
            return _timezones;
        }
        var resp = await GetJsonAsync<TimezonesReply>("/api/timezones");
        return _timezones = resp.Timezones ?? throw new InvalidOperationException("启动核心未返回时区列表。");
    }

    public async Task<LaunchValues> ValidateAsync(LaunchValues values, string[]? arguments = null, bool chromium = false)
    {
        var resp = await PostJsonAsync<ValidateReply>("/api/validate", new
        {
            proxy = values.Proxy,
            timezone = values.Timezone,
            language = values.Language,
            strictChildInjection = values.StrictChildInjection,
            chromium,
            arguments = arguments ?? [],
            fakeIpCidr = values.FakeIpCidr ?? string.Empty
        });
        if (!string.IsNullOrWhiteSpace(resp.Error))
        {
            throw new InvalidOperationException(resp.Error);
        }
        if (resp.Values is null)
        {
            throw new InvalidOperationException("启动核心未返回校验结果。");
        }
        return values with
        {
            Proxy = resp.Values.Proxy,
            Timezone = resp.Values.Timezone,
            Language = resp.Values.Language,
            StrictChildInjection = resp.Values.StrictChildInjection
        };
    }

    public async Task<ProxyTestResult> TestProxyAsync(string proxyUrl, string? probeHost = null, ushort probePort = 0)
    {
        return await PostJsonAsync<ProxyTestResult>("/api/test-proxy", new
        {
            proxy = proxyUrl,
            probeHost = probeHost ?? string.Empty,
            probePort
        });
    }

    public async Task LaunchAsync(DaemonLaunchRequest request)
    {
        var resp = await PostJsonAsync<LaunchReply>("/api/launch", request);
        if (resp.ErrorCode == "target_already_running")
        {
            throw new TargetAlreadyRunningWithPidsException(resp.Error ?? "目标应用已在运行。", resp.Pids ?? []);
        }
        if (!string.IsNullOrWhiteSpace(resp.Error))
        {
            throw new InvalidOperationException(resp.Error);
        }
    }

    public async Task<int> HotAttachAsync(uint[] pids, DaemonLaunchRequest config)
    {
        var resp = await PostJsonAsync<AttachReply>("/api/attach", new { pids, config });
        if (!string.IsNullOrWhiteSpace(resp.Error))
        {
            throw new InvalidOperationException(resp.Error);
        }
        return resp.Attached;
    }

    public async Task<(ManagedProcessInfo[] Managed, SystemProcessInfo[] System)> ListProcessesAsync(bool includeSystem)
    {
        var resp = await GetJsonAsync<ProcessesReply>(includeSystem ? "/api/processes?system=1" : "/api/processes");
        return (resp.Managed ?? [], resp.System ?? []);
    }

    public async Task<SystemProcessInfo[]> FindRunningByPathAsync(string executablePath)
    {
        var resp = await GetJsonAsync<RunningByPathReply>("/api/processes/running-by-path?path=" + Uri.EscapeDataString(executablePath));
        return resp.Processes ?? [];
    }

    public async Task<int> TerminateProcessesAsync(uint[]? pids = null, bool all = false)
    {
        var resp = await PostJsonAsync<TerminateReply>("/api/processes/terminate", new { pids = pids ?? [], all });
        return resp.Terminated;
    }

    public async Task<DaemonLogEntry[]> GetLogsAsync()
    {
        var resp = await GetJsonAsync<LogsReply>("/api/logs");
        return resp.Logs ?? [];
    }

    public async Task ClearLogsAsync()
    {
        await PostJsonAsync<SimpleReply>("/api/logs/clear", new { });
    }

    public async Task<GuardStatusInfo> GetGuardStatusAsync()
    {
        return await GetJsonAsync<GuardStatusInfo>("/api/guard/status");
    }

    public async Task<GuardStatusInfo> ConfigureGuardAsync(DirectGuardSettings guard)
    {
        return await PostJsonAsync<GuardStatusInfo>("/api/guard/configure", new
        {
            enabled = guard.Enabled,
            patterns = guard.Patterns,
            watch = guard.WatchDirectoryUpdates
        });
    }

    public async Task<GuardStatusInfo> ApplyGuardElevatedAsync()
    {
        var resp = await PostJsonAsync<GuardApplyReply>("/api/guard/apply", new { });
        if (!string.IsNullOrWhiteSpace(resp.Error))
        {
            throw new InvalidOperationException(resp.Error);
        }
        return resp.Status ?? await GetGuardStatusAsync();
    }

    public async Task ShutdownAsync()
    {
        _eventCts?.Cancel();
        if (!IsRunning)
        {
            return;
        }
        try
        {
            using var cts = new CancellationTokenSource(TimeSpan.FromSeconds(2));
            using var req = CreateRequest(HttpMethod.Post, "/api/shutdown");
            req.Content = new StringContent("{}", Encoding.UTF8, "application/json");
            await _http.SendAsync(req, cts.Token);
        }
        catch
        {
            // 忽略退出期间的通讯断开
        }
        try
        {
            if (_daemonProcess is { HasExited: false })
            {
                if (!_daemonProcess.WaitForExit(1500))
                {
                    _daemonProcess.Kill();
                }
            }
        }
        catch
        {
        }
    }

    private HttpRequestMessage CreateRequest(HttpMethod method, string path)
    {
        var req = new HttpRequestMessage(method, _baseUrl + path);
        req.Headers.Add("X-CPL-Token", _token);
        return req;
    }

    private async Task<T> GetJsonAsync<T>(string path)
    {
        await EnsureStartedAsync();
        using var req = CreateRequest(HttpMethod.Get, path);
        using var resp = await _http.SendAsync(req);
        var body = await resp.Content.ReadAsStringAsync();
        if (!resp.IsSuccessStatusCode)
        {
            throw new InvalidOperationException($"引擎请求失败 ({(int)resp.StatusCode})：{body}");
        }
        return JsonSerializer.Deserialize<T>(body, JsonOptions)
            ?? throw new InvalidOperationException("无法解析引擎返回的数据。");
    }

    private async Task<T> PostJsonAsync<T>(string path, object payload)
    {
        await EnsureStartedAsync();
        using var req = CreateRequest(HttpMethod.Post, path);
        req.Content = new StringContent(JsonSerializer.Serialize(payload, JsonOptions), Encoding.UTF8, "application/json");
        using var resp = await _http.SendAsync(req);
        var body = await resp.Content.ReadAsStringAsync();
        if (!resp.IsSuccessStatusCode)
        {
            throw new InvalidOperationException($"引擎请求失败 ({(int)resp.StatusCode})：{body}");
        }
        return JsonSerializer.Deserialize<T>(body, JsonOptions)
            ?? throw new InvalidOperationException("无法解析引擎返回的数据。");
    }

    public void Dispose()
    {
        if (_disposed)
        {
            return;
        }
        _disposed = true;
        _eventCts?.Cancel();
        _eventCts?.Dispose();
        try
        {
            if (_daemonProcess is { HasExited: false })
            {
                _daemonProcess.Kill();
            }
        }
        catch
        {
        }
        _daemonProcess?.Dispose();
        _http.Dispose();
        _streamHttp.Dispose();
        _startLock.Dispose();
    }

    private sealed record HandshakePayload(string ControlAddr, ushort RelayPort, string Token, int Pid);
    private sealed record TimezonesReply(string[]? Timezones);
    private sealed record ValidateReply(string? Error, LaunchValues? Values);
    private sealed record LaunchReply(bool Ok, string? Error, string? ErrorCode, uint[]? Pids, uint Pid, string? SessionId);
    private sealed record AttachReply(bool Ok, int Attached, string? Error, string? SessionId);
    private sealed record ProcessesReply(ManagedProcessInfo[]? Managed, SystemProcessInfo[]? System, string? Error);
    private sealed record RunningByPathReply(SystemProcessInfo[]? Processes, string? Error);
    private sealed record TerminateReply(int Terminated, string? Warning);
    private sealed record LogsReply(DaemonLogEntry[]? Logs);
    private sealed record GuardApplyReply(bool Ok, GuardStatusInfo? Status, string? Error);
    private sealed record SimpleReply(bool Ok);
}

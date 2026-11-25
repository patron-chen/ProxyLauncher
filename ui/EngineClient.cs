using System.ComponentModel;
using System.Diagnostics;
using System.IO;
using System.Text;
using System.Text.Json;

namespace ProxyLauncherGui;

internal sealed class TargetAlreadyRunningException(string message) : InvalidOperationException(message)
{
}

internal sealed class EngineClient
{
    private static readonly JsonSerializerOptions JsonOptions = new(JsonSerializerDefaults.Web);
    private static readonly UTF8Encoding Utf8 = new(false);
    private readonly string _engine = Path.Combine(AppContext.BaseDirectory, "engine", "ProxyLaunchEngine.exe");
    private IReadOnlyList<string>? _timezones;

    public async Task<IReadOnlyList<string>> GetTimezonesAsync()
    {
        return _timezones ??= (await SendAsync(new("timezones"))).Timezones
            ?? throw new InvalidOperationException("启动核心未返回时区列表。");
    }

    public async Task<LaunchValues> ValidateAsync(LaunchValues values, string[]? arguments = null, bool chromium = false)
    {
        return (await SendAsync(new("validate", values, Chromium: chromium, Arguments: arguments))).Values
            ?? throw new InvalidOperationException("启动核心未返回校验结果。");
    }

    public async Task LaunchAsync(string executable, string? appUserModelId, LaunchValues values, string[] arguments, bool chromium)
    {
        await SendAsync(new("launch", values, executable, appUserModelId, chromium, arguments),
            Path.GetDirectoryName(executable));
    }

    private async Task<EngineResponse> SendAsync(EngineRequest request, string? directory = null)
    {
        if (!File.Exists(_engine))
        {
            throw new FileNotFoundException("找不到启动核心，请从完整的运行目录启动。", _engine);
        }

        var info = new ProcessStartInfo(_engine)
        {
            UseShellExecute = false,
            CreateNoWindow = true,
            RedirectStandardInput = true,
            RedirectStandardOutput = true,
            RedirectStandardError = true,
            StandardInputEncoding = Utf8,
            StandardOutputEncoding = Utf8,
            StandardErrorEncoding = Utf8,
            WorkingDirectory = directory is not null && Directory.Exists(directory)
                ? directory
                : AppContext.BaseDirectory
        };
        info.ArgumentList.Add("--gui-request");

        using var process = Process.Start(info) ?? throw new Win32Exception("无法运行启动核心。");
        var output = process.StandardOutput.ReadToEndAsync();
        var errors = process.StandardError.ReadToEndAsync();
        await process.StandardInput.WriteAsync(JsonSerializer.Serialize(request, JsonOptions));
        process.StandardInput.Close();
        await process.WaitForExitAsync();
        var details = await errors;
        var json = await output;
        if (process.ExitCode != 0)
        {
            throw new InvalidOperationException(string.IsNullOrWhiteSpace(details)
                ? $"启动核心退出，代码 {process.ExitCode}。"
                : details.Trim());
        }

        var result = JsonSerializer.Deserialize<EngineResponse>(json, JsonOptions)
            ?? throw new InvalidOperationException("无法读取启动核心响应。");
        if (result.ErrorCode == "target_already_running")
        {
            throw new TargetAlreadyRunningException(result.Error ?? "目标应用已在运行。");
        }

        if (!string.IsNullOrWhiteSpace(result.Error))
        {
            throw new InvalidOperationException(result.Error);
        }

        return result;
    }

    private sealed record EngineRequest(string Operation, LaunchValues? Values = null, string? Executable = null,
        string? PackageAppId = null, bool Chromium = false, string[]? Arguments = null);

    private sealed record EngineResponse(string? Error, string? ErrorCode, LaunchValues? Values, string[]? Timezones);
}

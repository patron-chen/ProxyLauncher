using System.IO;
using System.Text.Json;
using System.Text.Json.Serialization;

namespace ProxyLauncherGui;

internal static class ProxyModes
{
    public const string Inherit = "inherit";
    public const string Soft = "soft";
    public const string Transparent = "transparent";
    public const string Off = "off";

    public static string Normalize(string? value, bool allowInherit)
    {
        var normalized = value?.Trim().ToLowerInvariant();
        return normalized switch
        {
            Soft => Soft,
            Transparent => Transparent,
            Off => Off,
            Inherit when allowInherit => Inherit,
            _ => allowInherit ? Inherit : Soft
        };
    }

    public static string GetDisplayName(string? mode)
    {
        return Normalize(mode, true) switch
        {
            Transparent => "透明代理",
            Soft => "软代理",
            Off => "关闭代理",
            _ => "继承默认"
        };
    }
}

internal sealed record ProxyPreset(
    Guid Id,
    string Name,
    string Address,
    bool RemoteDnsFakeIp = true,
    bool BlockUdp = true,
    bool BlockIpv6 = true,
    string? FakeIpCidr = null);

internal sealed record DirectGuardSettings(
    bool Enabled,
    string[] Patterns,
    bool WatchDirectoryUpdates = true)
{
    public static DirectGuardSettings Initial { get; } = new(false, [], true);
}

internal sealed record LaunchValues(string Proxy, string Timezone, string Language)
{
    public bool StrictChildInjection { get; init; } = true;
    public string ProxyMode { get; init; } = ProxyModes.Soft;
    public Guid? ProxyPresetId { get; init; }
    public bool RemoteDnsFakeIp { get; init; } = true;
    public bool BlockUdp { get; init; } = true;
    public bool BlockIpv6 { get; init; } = true;
    public string? FakeIpCidr { get; init; }

    public static LaunchValues Initial { get; } = new("socks5://127.0.0.1:1080", "America/Los_Angeles", "en-US");
}

internal sealed record AppOverrides(
    string? Proxy = null,
    string? Timezone = null,
    string? Language = null,
    bool? StrictChildInjection = null,
    string? ProxyMode = null,
    Guid? ProxyPresetId = null,
    bool? RemoteDnsFakeIp = null,
    bool? BlockUdp = null,
    bool? BlockIpv6 = null,
    string? FakeIpCidr = null)
{
    public LaunchValues Resolve(LaunchValues defaults, ProxyPreset[]? presets = null)
    {
        var effectiveMode = ProxyModes.Normalize(ProxyMode, true) == ProxyModes.Inherit
            ? ProxyModes.Normalize(defaults.ProxyMode, false)
            : ProxyModes.Normalize(ProxyMode, false);

        var presetId = ProxyPresetId ?? (Proxy is null ? defaults.ProxyPresetId : null);
        var preset = presetId is { } id && presets is not null
            ? presets.FirstOrDefault(p => p.Id == id)
            : null;

        var resolvedProxy = effectiveMode == ProxyModes.Off
            ? string.Empty
            : Proxy ?? preset?.Address ?? defaults.Proxy;

        return new(resolvedProxy, Timezone ?? defaults.Timezone, Language ?? defaults.Language)
        {
            StrictChildInjection = StrictChildInjection ?? defaults.StrictChildInjection,
            ProxyMode = effectiveMode,
            ProxyPresetId = preset?.Id,
            RemoteDnsFakeIp = RemoteDnsFakeIp ?? preset?.RemoteDnsFakeIp ?? defaults.RemoteDnsFakeIp,
            BlockUdp = BlockUdp ?? preset?.BlockUdp ?? defaults.BlockUdp,
            BlockIpv6 = BlockIpv6 ?? preset?.BlockIpv6 ?? defaults.BlockIpv6,
            FakeIpCidr = FakeIpCidr ?? preset?.FakeIpCidr ?? defaults.FakeIpCidr
        };
    }

    public AppOverrides Normalize(LaunchValues validated)
    {
        return this with
        {
            Proxy = Proxy is null ? null : validated.Proxy,
            Timezone = Timezone is null ? null : validated.Timezone,
            Language = Language is null ? null : validated.Language
        };
    }
}

internal sealed record AppTarget(string? Executable, string? AppUserModelId)
{
    [JsonIgnore]
    public string Location => Executable ?? AppUserModelId ?? string.Empty;

    public bool IsValid()
    {
        return Executable is null
            ? AppUserModelId is not null && AppUserModelId.Split('!') is [var family, var id]
                && family.Length > 0 && id.Length > 0
            : AppUserModelId is null && Path.IsPathFullyQualified(Executable)
                && Path.GetExtension(Executable).Equals(".exe", StringComparison.OrdinalIgnoreCase);
    }
}

internal sealed record AppProfile(
    Guid Id,
    string Name,
    AppTarget Target,
    byte[]? CustomIcon,
    string[] Arguments,
    AppOverrides Overrides,
    bool Chromium);

internal sealed record LauncherSettings(
    LaunchValues Defaults,
    int Rows,
    int Columns,
    AppProfile[] Apps,
    string? Theme = null,
    ProxyPreset[]? Presets = null,
    DirectGuardSettings? DirectGuard = null,
    bool MinimizeToTrayOnClose = true,
    bool LaunchAtStartup = false)
{
    public const int MaxGridSize = 8;

    public static ProxyPreset[] DefaultPresets(string defaultProxy)
    {
        return
        [
            new(Guid.NewGuid(), "本地默认代理", string.IsNullOrWhiteSpace(defaultProxy) ? "socks5://127.0.0.1:1080" : defaultProxy),
            new(Guid.NewGuid(), "直连监视 (NOPROXY)", string.Empty, RemoteDnsFakeIp: false, BlockUdp: false, BlockIpv6: false)
        ];
    }

    public static LauncherSettings Initial { get; } = new(
        LaunchValues.Initial,
        3,
        4,
        [],
        ThemeManager.SystemMode,
        DefaultPresets(LaunchValues.Initial.Proxy),
        DirectGuardSettings.Initial,
        MinimizeToTrayOnClose: true,
        LaunchAtStartup: false);
}

internal sealed class SettingsStore
{
    public static readonly JsonSerializerOptions JsonOptions = new(JsonSerializerDefaults.Web)
    {
        WriteIndented = true,
        NewLine = "\r\n"
    };

    public static string PortableFlagPath => System.IO.Path.Combine(AppContext.BaseDirectory, "portable.flag");
    public static string PortableSettingsPath => System.IO.Path.Combine(AppContext.BaseDirectory, "settings.json");
    public static string UserSettingsPath => System.IO.Path.Combine(
        Environment.GetEnvironmentVariable("LOCALAPPDATA")
            ?? Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
        "ProxyLauncherGui", "settings.json");

    public bool IsPortable => File.Exists(PortableFlagPath);

    public string Path => IsPortable ? PortableSettingsPath : UserSettingsPath;

    public LauncherSettings Read()
    {
        return ReadFrom(Path);
    }

    public LauncherSettings ReadFrom(string filePath)
    {
        try
        {
            using var stream = File.OpenRead(filePath);
            var settings = JsonSerializer.Deserialize<LauncherSettings>(stream, JsonOptions);
            return NormalizeAndValidate(settings);
        }
        catch (FileNotFoundException)
        {
            return LauncherSettings.Initial;
        }
        catch (DirectoryNotFoundException)
        {
            return LauncherSettings.Initial;
        }
    }

    public static LauncherSettings NormalizeAndValidate(LauncherSettings? settings)
    {
        if (settings?.Defaults is not { Proxy: not null, Timezone: not null, Language: not null }
            || settings.Apps is null
            || settings.Rows is < 1 or > LauncherSettings.MaxGridSize
            || settings.Columns is < 1 or > LauncherSettings.MaxGridSize
            || settings.Apps.Any(app => app is null || app.Id == Guid.Empty
                || string.IsNullOrWhiteSpace(app.Name) || app.Target?.IsValid() != true
                || app.Overrides is null || app.Arguments is null || app.Arguments.Any(arg => arg is null))
            || settings.Apps.Select(app => app.Id).Distinct().Count() != settings.Apps.Length)
        {
            throw new InvalidDataException("设置文件包含无效的应用或布局。");
        }

        var presets = settings.Presets is { Length: > 0 }
            ? settings.Presets.Where(p => p is not null && p.Id != Guid.Empty && !string.IsNullOrWhiteSpace(p.Name)).ToArray()
            : LauncherSettings.DefaultPresets(settings.Defaults.Proxy);

        var guard = settings.DirectGuard ?? DirectGuardSettings.Initial;
        guard = guard with
        {
            Patterns = (guard.Patterns ?? []).Where(p => !string.IsNullOrWhiteSpace(p)).Select(p => p.Trim()).Distinct(StringComparer.OrdinalIgnoreCase).ToArray()
        };

        var normalizedDefaults = settings.Defaults with
        {
            ProxyMode = ProxyModes.Normalize(settings.Defaults.ProxyMode, false)
        };

        return settings with
        {
            Defaults = normalizedDefaults,
            Theme = ThemeManager.NormalizeMode(settings.Theme),
            Presets = presets,
            DirectGuard = guard
        };
    }

    public void Save(LauncherSettings settings)
    {
        SaveTo(Path, settings);
    }

    public void SaveTo(string targetPath, LauncherSettings settings)
    {
        Directory.CreateDirectory(System.IO.Path.GetDirectoryName(targetPath)!);
        var temporary = targetPath + "." + Guid.NewGuid().ToString("N") + ".tmp";
        try
        {
            File.WriteAllText(temporary, JsonSerializer.Serialize(settings, JsonOptions) + "\r\n");
            File.Move(temporary, targetPath, overwrite: true);
        }
        finally
        {
            if (File.Exists(temporary))
            {
                File.Delete(temporary);
            }
        }
    }

    // 全量导入配置：先校验，再备份旧文件，再原子替换，失败回滚
    public LauncherSettings ImportAll(string sourcePath)
    {
        var imported = ReadFrom(sourcePath);
        string? backupPath = null;
        if (File.Exists(Path))
        {
            backupPath = Path + "." + DateTime.Now.ToString("yyyyMMdd-HHmmss") + ".bak";
            File.Copy(Path, backupPath, overwrite: true);
        }
        try
        {
            Save(imported);
            return imported;
        }
        catch
        {
            if (backupPath is not null && File.Exists(backupPath))
            {
                File.Copy(backupPath, Path, overwrite: true);
            }
            throw;
        }
    }

    public void ExportAll(string destinationPath, LauncherSettings settings)
    {
        SaveTo(destinationPath, settings);
    }

    // 切换便携模式仅创建或删除 portable.flag，不覆盖目标目录现有配置文件
    public bool SetPortableMode(bool enable)
    {
        if (enable)
        {
            if (!File.Exists(PortableFlagPath))
            {
                File.WriteAllText(PortableFlagPath, string.Empty);
            }
            return true;
        }

        if (File.Exists(PortableFlagPath))
        {
            File.Delete(PortableFlagPath);
        }
        return false;
    }
}

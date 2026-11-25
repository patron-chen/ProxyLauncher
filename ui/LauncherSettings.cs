using System.IO;
using System.Text.Json;
using System.Text.Json.Serialization;

namespace ProxyLauncherGui;

internal sealed record LaunchValues(string Proxy, string Timezone, string Language)
{
    public bool StrictChildInjection { get; init; } = true;
    public static LaunchValues Initial { get; } = new("socks5://127.0.0.1:1080", "America/Los_Angeles", "en-US");
}

internal sealed record AppOverrides(string? Proxy = null, string? Timezone = null, string? Language = null,
    bool? StrictChildInjection = null)
{
    public LaunchValues Resolve(LaunchValues defaults)
    {
        return new(Proxy ?? defaults.Proxy, Timezone ?? defaults.Timezone, Language ?? defaults.Language)
        {
            StrictChildInjection = StrictChildInjection ?? defaults.StrictChildInjection
        };
    }

    public AppOverrides Normalize(LaunchValues validated)
    {
        return new(Proxy is null ? null : validated.Proxy, Timezone is null ? null : validated.Timezone,
            Language is null ? null : validated.Language, StrictChildInjection);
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

internal sealed record AppProfile(Guid Id, string Name, AppTarget Target, byte[]? CustomIcon,
    string[] Arguments, AppOverrides Overrides, bool Chromium);

internal sealed record LauncherSettings(LaunchValues Defaults, int Rows, int Columns, AppProfile[] Apps,
    string? Theme = null)
{
    public const int MaxGridSize = 8;
    public static LauncherSettings Initial { get; } = new(LaunchValues.Initial, 3, 4, [], ThemeManager.SystemMode);
}

internal sealed class SettingsStore
{
    private static readonly JsonSerializerOptions JsonOptions = new(JsonSerializerDefaults.Web)
    {
        WriteIndented = true,
        NewLine = "\r\n"
    };

    public string Path { get; } = System.IO.Path.Combine(
        Environment.GetEnvironmentVariable("LOCALAPPDATA")
            ?? Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
        "ProxyLauncherGui", "settings.json");

    public LauncherSettings Read()
    {
        try
        {
            using var stream = File.OpenRead(Path);
            var settings = JsonSerializer.Deserialize<LauncherSettings>(stream, JsonOptions);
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

            return settings with { Theme = ThemeManager.NormalizeMode(settings.Theme) };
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

    public void Save(LauncherSettings settings)
    {
        Directory.CreateDirectory(System.IO.Path.GetDirectoryName(Path)!);
        var temporary = Path + "." + Guid.NewGuid().ToString("N") + ".tmp";
        try
        {
            File.WriteAllText(temporary, JsonSerializer.Serialize(settings, JsonOptions) + "\r\n");
            // Replace only after the complete document is on disk.
            File.Move(temporary, Path, overwrite: true);
        }
        finally
        {
            File.Delete(temporary);
        }
    }
}

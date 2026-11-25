using System.IO;
using System.Runtime.InteropServices;
using System.Xml;
using System.Xml.Linq;
using Windows.ApplicationModel;
using Windows.ApplicationModel.Core;
using Windows.Management.Deployment;

namespace ProxyLauncherGui;

internal sealed record InstalledApp(string Name, AppListEntry Entry, string? Executable, bool SupportsOptions, bool Chromium)
{
    public string AppUserModelId => Entry.AppUserModelId;
    public string Mode => Chromium ? "页面时区和语言" : SupportsOptions ? "进程环境" : "系统启动";

    public async Task LaunchWithWindowsAsync()
    {
        if (!await Entry.LaunchAsync())
        {
            throw new InvalidOperationException("Windows 未能打开此应用。");
        }
    }
}

internal sealed class InstalledAppsCatalog
{
    private static readonly HashSet<string> SupportedChromiumPackages = new(StringComparer.OrdinalIgnoreCase)
    {
        "OpenAI.ChatGPT", "OpenAI.ChatGPT-Desktop", "OpenAI.Codex", "Anthropic.Claude", "Claude", "ClaudeAI.Claude"
    };
    private static readonly XNamespace Windows10V10 = "http://schemas.microsoft.com/appx/manifest/uap/windows10/10";

    public Task<IReadOnlyList<InstalledApp>> ListAsync()
    {
        return Task.Run<IReadOnlyList<InstalledApp>>(async () =>
        {
            var packages = new PackageManager().FindPackagesForUserWithPackageTypes(
                string.Empty, PackageTypes.Main | PackageTypes.Optional);
            var apps = new Dictionary<string, InstalledApp>(StringComparer.OrdinalIgnoreCase);
            foreach (var package in NewestFirst(packages))
            {
                foreach (var app in await ReadApplicationsAsync(package))
                {
                    apps.TryAdd(app.AppUserModelId, app);
                }
            }

            return apps.Values.OrderBy(app => app.Name, StringComparer.CurrentCultureIgnoreCase).ToArray();
        });
    }

    public Task<InstalledApp?> FindAsync(string appUserModelId)
    {
        return Task.Run(async () =>
        {
            // The persisted app ID stays stable when the installed version changes.
            var family = appUserModelId.Split('!')[0];
            var packages = new PackageManager().FindPackagesForUser(string.Empty, family);
            foreach (var package in NewestFirst(packages))
            {
                var match = (await ReadApplicationsAsync(package)).FirstOrDefault(app =>
                    app.AppUserModelId.Equals(appUserModelId, StringComparison.OrdinalIgnoreCase));
                if (match is not null)
                {
                    return match;
                }
            }

            return null;
        });
    }

    internal static bool IsPackageExecutablePath(string path)
    {
        for (var directory = Directory.GetParent(path); directory?.Parent is not null; directory = directory.Parent)
        {
            if (directory.Parent.Name.Equals("WindowsApps", StringComparison.OrdinalIgnoreCase)
                && directory.Name.Contains("__", StringComparison.Ordinal))
            {
                return true;
            }
        }

        return false;
    }

    private static IOrderedEnumerable<Package> NewestFirst(IEnumerable<Package> packages)
    {
        return packages.OrderByDescending(package =>
        {
            var version = package.Id.Version;
            return (version.Major, version.Minor, version.Build, version.Revision);
        });
    }

    private static async Task<IReadOnlyList<InstalledApp>> ReadApplicationsAsync(Package package)
    {
        IReadOnlyList<AppListEntry> entries;
        try
        {
            entries = await package.GetAppListEntriesAsync();
        }
        catch (Exception error) when (error is COMException or UnauthorizedAccessException or IOException)
        {
            // Individual packages may be servicing an update while the catalog is read.
            return [];
        }

        if (entries.Count == 0)
        {
            return [];
        }

        var executables = ReadManifestExecutables(package);
        var apps = new List<InstalledApp>(entries.Count);
        foreach (var entry in entries)
        {
            var id = entry.AppUserModelId;
            var name = entry.DisplayInfo.DisplayName;
            executables.TryGetValue(id, out var executable);
            apps.Add(new(string.IsNullOrWhiteSpace(name) ? id : name, entry, executable.Path, executable.SupportsOptions,
                executable.SupportsOptions && SupportedChromiumPackages.Contains(package.Id.Name)));
        }

        return apps;
    }

    private static Dictionary<string, (string? Path, bool SupportsOptions)> ReadManifestExecutables(Package package)
    {
        var result = new Dictionary<string, (string?, bool)>(StringComparer.OrdinalIgnoreCase);
        try
        {
            var root = Path.GetFullPath(package.InstalledPath);
            var manifest = XDocument.Load(Path.Combine(root, "AppxManifest.xml"));
            foreach (var app in manifest.Root?.Elements().FirstOrDefault(node => node.Name.LocalName == "Applications")?.Elements() ?? [])
            {
                var id = (string?)app.Attribute("Id");
                var exe = (string?)app.Attribute("Executable");
                if (app.Name.LocalName != "Application" || string.IsNullOrWhiteSpace(id) || string.IsNullOrWhiteSpace(exe))
                {
                    continue;
                }

                var path = Path.GetFullPath(exe, root);
                var relativePath = Path.GetRelativePath(root, path);
                if (!Path.IsPathRooted(relativePath) && relativePath != ".."
                    && !relativePath.StartsWith(@"..\", StringComparison.Ordinal)
                    && Path.GetExtension(path).Equals(".exe", StringComparison.OrdinalIgnoreCase) && File.Exists(path))
                {
                    result.Add($"{package.Id.FamilyName}!{id}", (path, IsDesktopApplication(app) && IsPackageExecutablePath(path)));
                }
            }
        }
        catch (Exception error) when (error is COMException or UnauthorizedAccessException or IOException or XmlException)
        {
            // The package remains available through the Windows activation API.
        }

        return result;
    }

    private static bool IsDesktopApplication(XElement app)
    {
        return string.Equals((string?)app.Attribute("EntryPoint"), "Windows.FullTrustApplication", StringComparison.OrdinalIgnoreCase)
            || ((string?)app.Attribute(Windows10V10 + "RuntimeBehavior") is "packagedClassicApp" or "win32App"
                && (string?)app.Attribute(Windows10V10 + "TrustLevel") == "mediumIL");
    }
}

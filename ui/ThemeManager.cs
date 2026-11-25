using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Interop;
using System.Windows.Media;
using Microsoft.Win32;

namespace ProxyLauncherGui;

/// <summary>
/// 管理浅色/深色主题切换、Windows 系统主题跟随及 Win11 DWM 沉浸标题栏外观。
/// </summary>
internal static class ThemeManager
{
    public const string SystemMode = "System";
    public const string LightMode = "Light";
    public const string DarkMode = "Dark";

    private const int DwmwaUseImmersiveDarkMode = 20;
    private const int DwmwaCaptionColor = 35;
    private const int DwmwaTextColor = 36;
    private const string PersonalizeKeyPath = @"Software\Microsoft\Windows\CurrentVersion\Themes\Personalize";

    private static readonly Uri LightThemeUri = new("Themes/Light.xaml", UriKind.Relative);
    private static readonly Uri DarkThemeUri = new("Themes/Dark.xaml", UriKind.Relative);

    private static string _currentMode = SystemMode;
    private static bool _listening;

    public static event EventHandler? ThemeChanged;

    public static string CurrentMode => _currentMode;

    public static string NormalizeMode(string? mode)
    {
        if (string.Equals(mode, LightMode, StringComparison.OrdinalIgnoreCase))
        {
            return LightMode;
        }

        if (string.Equals(mode, DarkMode, StringComparison.OrdinalIgnoreCase))
        {
            return DarkMode;
        }

        return SystemMode;
    }

    /// <summary>
    /// 在浅色与深色之间直接切换，若当前为跟随系统则切换至相反外观。
    /// </summary>
    public static string ToggleLightDark(string? mode)
    {
        return IsDarkActive(mode) ? LightMode : DarkMode;
    }

    public static string GetModeLabel(string? mode)
    {
        return NormalizeMode(mode) switch
        {
            LightMode => "浅色",
            DarkMode => "深色",
            _ => "跟随系统"
        };
    }

    public static bool IsDarkActive(string? mode = null)
    {
        return NormalizeMode(mode ?? _currentMode) switch
        {
            DarkMode => true,
            LightMode => false,
            _ => IsSystemDarkTheme()
        };
    }

    public static void StartSystemThemeListener()
    {
        if (_listening)
        {
            return;
        }

        SystemEvents.UserPreferenceChanged += OnUserPreferenceChanged;
        _listening = true;
    }

    public static void StopSystemThemeListener()
    {
        if (!_listening)
        {
            return;
        }

        SystemEvents.UserPreferenceChanged -= OnUserPreferenceChanged;
        _listening = false;
    }

    /// <summary>
    /// 切换应用程序的资源字典并刷新所有已打开窗口的标题栏外观。
    /// </summary>
    public static void Apply(string? mode)
    {
        _currentMode = NormalizeMode(mode);
        var isDark = IsDarkActive(_currentMode);
        var app = Application.Current;
        if (app is null)
        {
            return;
        }

        var dictionaries = app.Resources.MergedDictionaries;
        var targetUri = isDark ? DarkThemeUri : LightThemeUri;
        var existingIndex = -1;
        for (var i = 0; i < dictionaries.Count; i++)
        {
            var source = dictionaries[i].Source?.OriginalString;
            if (source is not null && (source.EndsWith("Themes/Light.xaml", StringComparison.OrdinalIgnoreCase)
                || source.EndsWith("Themes/Dark.xaml", StringComparison.OrdinalIgnoreCase)))
            {
                existingIndex = i;
                break;
            }
        }

        var nextDictionary = new ResourceDictionary { Source = targetUri };
        if (existingIndex >= 0)
        {
            dictionaries[existingIndex] = nextDictionary;
        }
        else
        {
            dictionaries.Insert(0, nextDictionary);
        }

        foreach (Window window in app.Windows)
        {
            ApplyWindowChrome(window, isDark);
        }

        ThemeChanged?.Invoke(null, EventArgs.Empty);
    }

    /// <summary>
    /// 为窗口挂载句柄就绪回调，以便在显示前同步 Win11 DWM 标题栏深浅色。
    /// </summary>
    public static void Attach(Window window)
    {
        window.SourceInitialized += (_, _) => ApplyWindowChrome(window, IsDarkActive());
        if (new WindowInteropHelper(window).Handle != IntPtr.Zero)
        {
            ApplyWindowChrome(window, IsDarkActive());
        }
    }

    private static void OnUserPreferenceChanged(object sender, UserPreferenceChangedEventArgs e)
    {
        if (e.Category != UserPreferenceCategory.General || _currentMode != SystemMode)
        {
            return;
        }

        Application.Current?.Dispatcher.BeginInvoke(() => Apply(SystemMode));
    }

    private static bool IsSystemDarkTheme()
    {
        try
        {
            using var key = Registry.CurrentUser.OpenSubKey(PersonalizeKeyPath);
            return key?.GetValue("AppsUseLightTheme") is int value && value == 0;
        }
        catch (Exception)
        {
            return false;
        }
    }

    private static void ApplyWindowChrome(Window window, bool isDark)
    {
        var handle = new WindowInteropHelper(window).Handle;
        if (handle == IntPtr.Zero)
        {
            return;
        }

        var useDarkMode = isDark ? 1 : 0;
        _ = DwmSetWindowAttribute(handle, DwmwaUseImmersiveDarkMode, ref useDarkMode, sizeof(int));

        // 仅在 Windows 11 及以上版本设置标题栏与标题文字颜色，Win10 下安全跳过。
        if (OperatingSystem.IsWindowsVersionAtLeast(10, 0, 22000))
        {
            var captionColor = ToColorRef(GetResourceColor("CanvasColor", isDark ? Color.FromRgb(0x11, 0x16, 0x1B) : Color.FromRgb(0xF3, 0xF6, 0xF8)));
            var textColor = ToColorRef(GetResourceColor("InkColor", isDark ? Color.FromRgb(0xE8, 0xEE, 0xF4) : Color.FromRgb(0x14, 0x23, 0x33)));
            _ = DwmSetWindowAttribute(handle, DwmwaCaptionColor, ref captionColor, sizeof(int));
            _ = DwmSetWindowAttribute(handle, DwmwaTextColor, ref textColor, sizeof(int));
        }
    }

    private static Color GetResourceColor(string key, Color fallback)
    {
        return Application.Current?.TryFindResource(key) is Color color ? color : fallback;
    }

    private static int ToColorRef(Color color)
    {
        return color.R | (color.G << 8) | (color.B << 16);
    }

    [DllImport("dwmapi.dll")]
    private static extern int DwmSetWindowAttribute(IntPtr hwnd, int attribute, ref int value, int size);
}

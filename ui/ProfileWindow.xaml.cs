using System.IO;
using System.Windows;
using System.Windows.Media;
using Microsoft.Win32;

namespace ProxyLauncherGui;

public partial class ProfileWindow : Window
{
    private readonly AppProfile _initial;
    private readonly LaunchValues _defaults;
    private readonly EngineClient _engine;
    private readonly InstalledAppsCatalog _catalog;
    private AppTarget _target;
    private InstalledApp? _installed;
    private byte[]? _customIcon;

    internal AppProfile? Result { get; private set; }

    internal ProfileWindow(AppProfile profile, bool isNew, LaunchValues defaults, InstalledAppsCatalog catalog,
        EngineClient engine, InstalledApp? installed)
    {
        InitializeComponent();
        ThemeManager.Attach(this);
        Title = isNew ? "添加应用" : "编辑应用";
        _initial = profile;
        _target = profile.Target;
        _defaults = defaults;
        _catalog = catalog;
        _engine = engine;
        _installed = installed;
        _customIcon = profile.CustomIcon;

        NameBox.Text = profile.Name;
        ArgumentsBox.Text = string.Join(Environment.NewLine, profile.Arguments);
        ChromiumBox.IsChecked = profile.Chromium;
        Advanced.IsExpanded = profile.Arguments.Length > 0 || profile.Chromium;
        ProxyRow.Configure("代理", "socks5://127.0.0.1:1080", profile.Overrides.Proxy, defaults.Proxy);
        TimezoneRow.Configure("时区", "America/Los_Angeles", profile.Overrides.Timezone, defaults.Timezone);
        LanguageRow.Configure("语言", "zh-HK、en-US", profile.Overrides.Language, defaults.Language);
        StrictInherit.Content = defaults.StrictChildInjection ? "继承默认（开启）" : "继承默认（关闭）";
        StrictInherit.IsChecked = profile.Overrides.StrictChildInjection is null;
        StrictEnable.IsChecked = profile.Overrides.StrictChildInjection is true;
        StrictDisable.IsChecked = profile.Overrides.StrictChildInjection is false;
        RefreshTarget();
        Loaded += OnLoaded;
    }

    internal static AppTarget? BrowseExecutable(Window owner)
    {
        var dialog = new OpenFileDialog
        {
            Title = "选择应用程序",
            Filter = "应用程序 (*.exe)|*.exe",
            CheckFileExists = true
        };
        if (dialog.ShowDialog(owner) != true)
        {
            return null;
        }

        var target = new AppTarget(dialog.FileName, null);
        if (!target.IsValid())
        {
            MessageBox.Show(owner, "请选择现有的 EXE 文件。", "选择应用程序", MessageBoxButton.OK, MessageBoxImage.Warning);
            return null;
        }

        if (InstalledAppsCatalog.IsPackageExecutablePath(dialog.FileName))
        {
            MessageBox.Show(owner, "请通过「已安装应用」添加此商店应用。", "选择应用程序",
                MessageBoxButton.OK, MessageBoxImage.Information);
            return null;
        }

        return target;
    }

    private bool SupportsOptions => _target.Executable is not null || _installed?.SupportsOptions == true;

    private async void OnLoaded(object sender, RoutedEventArgs e)
    {
        NameBox.Focus();
        NameBox.SelectAll();
        await RefreshIconAsync();
        try
        {
            TimezoneRow.SetSuggestions(await _engine.GetTimezonesAsync());
        }
        catch (Exception error)
        {
            ErrorText.Text = error.Message;
        }
    }

    private async void ChooseExeClick(object sender, RoutedEventArgs e)
    {
        if (BrowseExecutable(this) is { } target)
        {
            await ChangeTargetAsync(target, null);
        }
    }

    private async void ChooseInstalledClick(object sender, RoutedEventArgs e)
    {
        var dialog = new InstalledAppsWindow(_catalog) { Owner = this };
        if (dialog.ShowDialog() == true && dialog.Selected is { } app)
        {
            await ChangeTargetAsync(new(null, app.AppUserModelId), app);
        }
    }

    private async Task ChangeTargetAsync(AppTarget target, InstalledApp? installed)
    {
        var oldName = _installed?.Name ?? Path.GetFileNameWithoutExtension(_target.Location);
        if (string.IsNullOrWhiteSpace(NameBox.Text) || NameBox.Text == oldName)
        {
            NameBox.Text = installed?.Name ?? Path.GetFileNameWithoutExtension(target.Location);
        }

        _target = target;
        _installed = installed;
        RefreshTarget();
        await RefreshIconAsync();
    }

    private void RefreshTarget()
    {
        TargetText.Text = _target.Location;
        TargetMode.Text = _target.Executable is not null
            ? string.Empty
            : _installed?.Mode ?? "商店应用当前不可用";
        TargetMode.Visibility = TargetMode.Text.Length == 0 ? Visibility.Collapsed : Visibility.Visible;
        var supportsOptions = SupportsOptions;
        LaunchOptions.Visibility = supportsOptions ? Visibility.Visible : Visibility.Collapsed;
        ChromiumBox.Visibility = _target.Executable is not null ? Visibility.Visible : Visibility.Collapsed;
        StrictChildInjectionRow.Visibility = ChromiumBox.Visibility;
        MinHeight = supportsOptions ? 480 : 360;
        if (!supportsOptions || Height < MinHeight)
        {
            Height = supportsOptions ? 760 : 420;
        }
    }

    private async void ChooseIconClick(object sender, RoutedEventArgs e)
    {
        var dialog = new OpenFileDialog
        {
            Title = "选择快捷方式图标",
            Filter = "图标文件 (*.ico;*.png)|*.ico;*.png",
            CheckFileExists = true
        };
        if (dialog.ShowDialog(this) != true)
        {
            return;
        }

        try
        {
            _customIcon = IconImages.ReadCustom(dialog.FileName);
            ErrorText.Text = string.Empty;
            await RefreshIconAsync();
        }
        catch (Exception error)
        {
            ErrorText.Text = "无法读取图标。 " + error.Message;
        }
    }

    private async void ResetIconClick(object sender, RoutedEventArgs e)
    {
        _customIcon = null;
        ErrorText.Text = string.Empty;
        await RefreshIconAsync();
    }

    private async Task RefreshIconAsync()
    {
        var target = _target;
        var custom = _customIcon;
        ResetIconButton.IsEnabled = custom is not null;
        try
        {
            var image = custom is null
                ? await IconImages.AutomaticAsync(target.Executable ?? _installed?.Executable, _installed)
                : IconImages.FromBytes(custom);
            if (ReferenceEquals(target, _target) && ReferenceEquals(custom, _customIcon))
            {
                IconPreview.Source = image ?? (ImageSource)FindResource("FallbackIcon");
            }
        }
        catch (Exception error)
        {
            ErrorText.Text = "无法预览图标。 " + error.Message;
        }
    }

    private async void SaveClick(object sender, RoutedEventArgs e)
    {
        SaveButton.IsEnabled = Form.IsEnabled = false;
        ErrorText.Text = string.Empty;
        try
        {
            var name = NameBox.Text.Trim();
            if (name.Length == 0)
            {
                throw new InvalidOperationException("请输入应用名称。");
            }

            var overrides = _initial.Overrides;
            var arguments = _initial.Arguments;
            var chromium = ChromiumBox.IsChecked == true;
            if (SupportsOptions)
            {
                bool? strictChildInjection = StrictInherit.IsChecked == true ? null : StrictEnable.IsChecked == true;
                overrides = new(ProxyRow.Read(), TimezoneRow.Read(), LanguageRow.Read(), strictChildInjection);
                // Use an argument per line so paths and values with spaces stay together.
                arguments = [.. ArgumentsBox.Text.Split(new[] { "\r\n", "\n" }, StringSplitOptions.RemoveEmptyEntries)];
                var validated = await _engine.ValidateAsync(overrides.Resolve(_defaults), arguments, _installed?.Chromium ?? chromium);
                overrides = overrides.Normalize(validated);
            }

            Result = new(_initial.Id, name, _target, _customIcon, arguments, overrides, chromium);
            if (IsLoaded)
            {
                DialogResult = true;
            }
        }
        catch (Exception error)
        {
            ErrorText.Text = error.Message;
        }
        finally
        {
            SaveButton.IsEnabled = Form.IsEnabled = true;
        }
    }
}

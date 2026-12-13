using System.IO;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
using Microsoft.Win32;

namespace ProxyLauncherGui;

public partial class ProfileWindow : Window
{
    private sealed record PresetChoice(Guid? Id, string Display, ProxyPreset? Preset);

    private readonly AppProfile _initial;
    private readonly LaunchValues _defaults;
    private readonly ProxyPreset[] _presets;
    private readonly DaemonClient _daemon;
    private readonly InstalledAppsCatalog _catalog;
    private readonly Action<string>? _onAddGuardPattern;
    private AppTarget _target;
    private InstalledApp? _installed;
    private byte[]? _customIcon;
    private bool _initializing = true;

    internal AppProfile? Result { get; private set; }

    internal ProfileWindow(
        AppProfile profile,
        bool isNew,
        LaunchValues defaults,
        ProxyPreset[] presets,
        InstalledAppsCatalog catalog,
        DaemonClient daemon,
        InstalledApp? installed,
        Action<string>? onAddGuardPattern = null)
    {
        InitializeComponent();
        ThemeManager.Attach(this);
        Title = isNew ? "添加应用" : "编辑应用";
        _initial = profile;
        _target = profile.Target;
        _defaults = defaults;
        _presets = presets;
        _catalog = catalog;
        _daemon = daemon;
        _installed = installed;
        _customIcon = profile.CustomIcon;
        _onAddGuardPattern = onAddGuardPattern;

        NameBox.Text = profile.Name;
        ArgumentsBox.Text = string.Join(Environment.NewLine, profile.Arguments);
        ChromiumBox.IsChecked = profile.Chromium;
        Advanced.IsExpanded = profile.Arguments.Length > 0 || profile.Chromium;

        var mode = ProxyModes.Normalize(profile.Overrides.ProxyMode, true);
        ModeInherit.Content = $"继承默认（{ProxyModes.GetDisplayName(defaults.ProxyMode)}）";
        ModeInherit.IsChecked = mode == ProxyModes.Inherit;
        ModeSoft.IsChecked = mode == ProxyModes.Soft;
        ModeTransparent.IsChecked = mode == ProxyModes.Transparent;
        ModeOff.IsChecked = mode == ProxyModes.Off;

        var choices = new List<PresetChoice> { new(null, "不绑定预设（继承默认或手动填写）", null) };
        foreach (var preset in presets)
        {
            var addr = string.IsNullOrWhiteSpace(preset.Address) ? "直连" : preset.Address;
            choices.Add(new(preset.Id, $"{preset.Name} ({addr})", preset));
        }
        PresetCombo.ItemsSource = choices;
        PresetCombo.SelectedItem = choices.FirstOrDefault(c => c.Id == profile.Overrides.ProxyPresetId) ?? choices[0];

        var resolved = profile.Overrides.Resolve(defaults, presets);
        ProxyRow.Configure("代理", "socks5://127.0.0.1:1080", profile.Overrides.Proxy, defaults.Proxy);
        TimezoneRow.Configure("时区", "America/Los_Angeles", profile.Overrides.Timezone, defaults.Timezone);
        LanguageRow.Configure("语言", "zh-HK、en-US", profile.Overrides.Language, defaults.Language);

        RemoteDnsBox.IsChecked = resolved.RemoteDnsFakeIp;
        BlockUdpBox.IsChecked = resolved.BlockUdp;
        BlockIpv6Box.IsChecked = resolved.BlockIpv6;
        FakeIpBox.Text = profile.Overrides.FakeIpCidr ?? resolved.FakeIpCidr ?? string.Empty;

        StrictInherit.Content = defaults.StrictChildInjection ? "继承默认（开启）" : "继承默认（关闭）";
        StrictInherit.IsChecked = profile.Overrides.StrictChildInjection is null;
        StrictEnable.IsChecked = profile.Overrides.StrictChildInjection is true;
        StrictDisable.IsChecked = profile.Overrides.StrictChildInjection is false;

        _initializing = false;
        RefreshTarget();
        UpdateTransparentPanelVisibility();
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
            TimezoneRow.SetSuggestions(await _daemon.GetTimezonesAsync());
        }
        catch (Exception error)
        {
            ErrorText.Text = error.Message;
        }
    }

    private string ReadSelectedMode()
    {
        if (ModeSoft.IsChecked == true) return ProxyModes.Soft;
        if (ModeTransparent.IsChecked == true) return ProxyModes.Transparent;
        if (ModeOff.IsChecked == true) return ProxyModes.Off;
        return ProxyModes.Inherit;
    }

    private void ProxyModeChanged(object sender, RoutedEventArgs e)
    {
        if (!_initializing)
        {
            UpdateTransparentPanelVisibility();
        }
    }

    private void UpdateTransparentPanelVisibility()
    {
        var mode = ReadSelectedMode();
        var effective = mode == ProxyModes.Inherit ? ProxyModes.Normalize(_defaults.ProxyMode, false) : mode;
        TransparentOptionsPanel.Visibility = effective == ProxyModes.Transparent ? Visibility.Visible : Visibility.Collapsed;
    }

    private void PresetSelectionChanged(object sender, SelectionChangedEventArgs e)
    {
        if (_initializing)
        {
            return;
        }
        if (PresetCombo.SelectedItem is PresetChoice { Preset: { } preset })
        {
            RemoteDnsBox.IsChecked = preset.RemoteDnsFakeIp;
            BlockUdpBox.IsChecked = preset.BlockUdp;
            BlockIpv6Box.IsChecked = preset.BlockIpv6;
            FakeIpBox.Text = preset.FakeIpCidr ?? string.Empty;
        }
    }

    private async void TestProxyClick(object sender, RoutedEventArgs e)
    {
        TestProxyButton.IsEnabled = false;
        ProxyTestStatus.Visibility = Visibility.Visible;
        ProxyTestStatus.SetResourceReference(ForegroundProperty, "Muted");
        ProxyTestStatus.Text = "正在测试代理连通性…";
        try
        {
            var effectiveProxy = ResolveCurrentProxyForTest();
            var result = await _daemon.TestProxyAsync(effectiveProxy);
            if (result.Ok)
            {
                ProxyTestStatus.SetResourceReference(ForegroundProperty, "Success");
                ProxyTestStatus.Text = $"连接成功 · 延迟 {result.LatencyMs} ms（目标 {result.Target}）";
            }
            else
            {
                ProxyTestStatus.SetResourceReference(ForegroundProperty, "Error");
                ProxyTestStatus.Text = $"测试失败（{result.LatencyMs} ms）：{result.Error}";
            }
        }
        catch (Exception error)
        {
            ProxyTestStatus.SetResourceReference(ForegroundProperty, "Error");
            ProxyTestStatus.Text = "测试异常：" + error.Message;
        }
        finally
        {
            TestProxyButton.IsEnabled = true;
        }
    }

    private string ResolveCurrentProxyForTest()
    {
        var manual = ProxyRow.Read();
        if (!string.IsNullOrWhiteSpace(manual))
        {
            return manual;
        }
        if (PresetCombo.SelectedItem is PresetChoice { Preset: { } preset })
        {
            return preset.Address;
        }
        return _defaults.Proxy;
    }

    private void AddGuardRuleClick(object sender, RoutedEventArgs e)
    {
        var exe = _target.Executable ?? _installed?.Executable;
        if (string.IsNullOrWhiteSpace(exe))
        {
            MessageBox.Show(this, "当前目标无可用的 EXE 路径。", "防直连保护", MessageBoxButton.OK, MessageBoxImage.Information);
            return;
        }
        _onAddGuardPattern?.Invoke(exe);
        MessageBox.Show(this, $"已将以下路径加入 DirectGuard 规则：\n{exe}\n\n请在「设置 → 防直连保护」中点击「应用防直连规则」完成 UAC 授权。",
            "防直连保护", MessageBoxButton.OK, MessageBoxImage.Information);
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
        AddGuardRuleButton.Visibility = (_target.Executable ?? _installed?.Executable) is not null && _onAddGuardPattern is not null
            ? Visibility.Visible
            : Visibility.Collapsed;
        ChromiumBox.Visibility = _target.Executable is not null ? Visibility.Visible : Visibility.Collapsed;
        StrictChildInjectionRow.Visibility = ChromiumBox.Visibility;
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
                var selectedMode = ReadSelectedMode();
                var presetId = (PresetCombo.SelectedItem as PresetChoice)?.Id;
                var fakeIp = FakeIpBox.Text.Trim();
                overrides = new AppOverrides(
                    Proxy: ProxyRow.Read(),
                    Timezone: TimezoneRow.Read(),
                    Language: LanguageRow.Read(),
                    StrictChildInjection: strictChildInjection,
                    ProxyMode: selectedMode == ProxyModes.Inherit ? null : selectedMode,
                    ProxyPresetId: presetId,
                    RemoteDnsFakeIp: RemoteDnsBox.IsChecked == true,
                    BlockUdp: BlockUdpBox.IsChecked == true,
                    BlockIpv6: BlockIpv6Box.IsChecked == true,
                    FakeIpCidr: string.IsNullOrEmpty(fakeIp) ? null : fakeIp);

                arguments = [.. ArgumentsBox.Text.Split(new[] { "\r\n", "\n" }, StringSplitOptions.RemoveEmptyEntries)];
                var resolved = overrides.Resolve(_defaults, _presets);
                var validated = await _daemon.ValidateAsync(resolved, arguments, _installed?.Chromium ?? chromium);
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

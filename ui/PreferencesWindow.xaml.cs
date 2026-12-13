using System.Diagnostics;
using System.IO;
using System.Windows;
using System.Windows.Controls;
using Microsoft.Win32;

namespace ProxyLauncherGui;

public partial class PreferencesWindow : Window
{
    private readonly LauncherSettings _initial;
    private readonly SettingsStore _store;
    private readonly DaemonClient _daemon;
    private readonly List<ProxyPreset> _presets;
    private bool _updatingPresetFields;

    internal LauncherSettings? Result { get; private set; }
    internal bool ImportedNewSettings { get; private set; }

    internal PreferencesWindow(LauncherSettings initial, SettingsStore store, DaemonClient daemon)
    {
        InitializeComponent();
        ThemeManager.Attach(this);
        _initial = initial;
        _store = store;
        _daemon = daemon;
        _presets = [.. (initial.Presets ?? LauncherSettings.DefaultPresets(initial.Defaults.Proxy))];

        DefaultModeSoft.IsChecked = ProxyModes.Normalize(initial.Defaults.ProxyMode, false) == ProxyModes.Soft;
        DefaultModeTransparent.IsChecked = ProxyModes.Normalize(initial.Defaults.ProxyMode, false) == ProxyModes.Transparent;

        ProxyRow.Configure("代理", "socks5://127.0.0.1:1080", initial.Defaults.Proxy, allowInherit: false);
        TimezoneRow.Configure("时区", "America/Los_Angeles", initial.Defaults.Timezone, allowInherit: false);
        LanguageRow.Configure("语言", "zh-HK、en-US", initial.Defaults.Language, allowInherit: false);
        StrictChildInjectionBox.IsChecked = initial.Defaults.StrictChildInjection;
        RowsBox.Text = initial.Rows.ToString();
        ColumnsBox.Text = initial.Columns.ToString();

        var themeMode = ThemeManager.NormalizeMode(initial.Theme);
        ThemeSystemRadio.IsChecked = themeMode == ThemeManager.SystemMode;
        ThemeLightRadio.IsChecked = themeMode == ThemeManager.LightMode;
        ThemeDarkRadio.IsChecked = themeMode == ThemeManager.DarkMode;

        MinimizeToTrayBox.IsChecked = initial.MinimizeToTrayOnClose;
        LaunchAtStartupBox.IsChecked = StartupManager.IsEnabled() || initial.LaunchAtStartup;

        var guard = initial.DirectGuard ?? DirectGuardSettings.Initial;
        GuardEnabledBox.IsChecked = guard.Enabled;
        GuardWatchBox.IsChecked = guard.WatchDirectoryUpdates;
        GuardPatternsBox.Text = string.Join(Environment.NewLine, guard.Patterns);

        RefreshPresetList(0);
        RefreshPortableUi();

        Loaded += OnLoaded;
    }

    private async void OnLoaded(object sender, RoutedEventArgs e)
    {
        try
        {
            TimezoneRow.SetSuggestions(await _daemon.GetTimezonesAsync());
        }
        catch (Exception error)
        {
            ErrorText.Text = error.Message;
        }
        await RefreshGuardStatusAsync();
    }

    private void RefreshPresetList(int selectIndex)
    {
        PresetList.ItemsSource = null;
        PresetList.ItemsSource = _presets;
        if (_presets.Count > 0)
        {
            PresetList.SelectedIndex = Math.Clamp(selectIndex, 0, _presets.Count - 1);
        }
        PresetEditorPanel.IsEnabled = PresetList.SelectedItem is ProxyPreset;
    }

    private void PresetListSelectionChanged(object sender, SelectionChangedEventArgs e)
    {
        if (PresetList.SelectedItem is not ProxyPreset preset)
        {
            PresetEditorPanel.IsEnabled = false;
            return;
        }
        _updatingPresetFields = true;
        PresetEditorPanel.IsEnabled = true;
        PresetNameBox.Text = preset.Name;
        PresetAddressBox.Text = preset.Address;
        PresetRemoteDnsBox.IsChecked = preset.RemoteDnsFakeIp;
        PresetBlockUdpBox.IsChecked = preset.BlockUdp;
        PresetBlockIpv6Box.IsChecked = preset.BlockIpv6;
        PresetFakeIpBox.Text = preset.FakeIpCidr ?? string.Empty;
        PresetActionStatus.Text = string.Empty;
        _updatingPresetFields = false;
    }

    private void AddPresetClick(object sender, RoutedEventArgs e)
    {
        var created = new ProxyPreset(Guid.NewGuid(), $"新预设 {_presets.Count + 1}", "socks5://127.0.0.1:1080");
        _presets.Add(created);
        RefreshPresetList(_presets.Count - 1);
        PresetNameBox.Focus();
        PresetNameBox.SelectAll();
    }

    private void DeletePresetClick(object sender, RoutedEventArgs e)
    {
        if (PresetList.SelectedIndex < 0)
        {
            return;
        }
        if (_presets.Count <= 1)
        {
            PresetActionStatus.Text = "至少保留一个代理预设。";
            return;
        }
        var idx = PresetList.SelectedIndex;
        _presets.RemoveAt(idx);
        RefreshPresetList(Math.Max(0, idx - 1));
    }

    private async void SavePresetItemClick(object sender, RoutedEventArgs e)
    {
        if (_updatingPresetFields || PresetList.SelectedIndex < 0)
        {
            return;
        }
        var name = PresetNameBox.Text.Trim();
        if (string.IsNullOrEmpty(name))
        {
            PresetActionStatus.Text = "预设名称不能为空。";
            return;
        }
        try
        {
            var address = PresetAddressBox.Text.Trim();
            var fakeIp = PresetFakeIpBox.Text.Trim();
            var check = new LaunchValues(address, string.Empty, string.Empty)
            {
                FakeIpCidr = string.IsNullOrEmpty(fakeIp) ? null : fakeIp
            };
            var validated = await _daemon.ValidateAsync(check);
            var idx = PresetList.SelectedIndex;
            _presets[idx] = _presets[idx] with
            {
                Name = name,
                Address = validated.Proxy,
                RemoteDnsFakeIp = PresetRemoteDnsBox.IsChecked == true,
                BlockUdp = PresetBlockUdpBox.IsChecked == true,
                BlockIpv6 = PresetBlockIpv6Box.IsChecked == true,
                FakeIpCidr = string.IsNullOrEmpty(fakeIp) ? null : fakeIp
            };
            RefreshPresetList(idx);
            PresetActionStatus.SetResourceReference(ForegroundProperty, "Success");
            PresetActionStatus.Text = "预设已更新（点击底部「保存」写入磁盘）。";
        }
        catch (Exception error)
        {
            PresetActionStatus.SetResourceReference(ForegroundProperty, "Error");
            PresetActionStatus.Text = error.Message;
        }
    }

    private async void TestPresetClick(object sender, RoutedEventArgs e)
    {
        TestPresetButton.IsEnabled = false;
        PresetActionStatus.SetResourceReference(ForegroundProperty, "Muted");
        PresetActionStatus.Text = "正在测试代理连通性…";
        try
        {
            var result = await _daemon.TestProxyAsync(PresetAddressBox.Text.Trim());
            if (result.Ok)
            {
                PresetActionStatus.SetResourceReference(ForegroundProperty, "Success");
                PresetActionStatus.Text = $"代理连通正常 · 延迟 {result.LatencyMs} ms（目标 {result.Target}）";
            }
            else
            {
                PresetActionStatus.SetResourceReference(ForegroundProperty, "Error");
                PresetActionStatus.Text = $"代理不可用（{result.LatencyMs} ms）：{result.Error}";
            }
        }
        catch (Exception error)
        {
            PresetActionStatus.SetResourceReference(ForegroundProperty, "Error");
            PresetActionStatus.Text = error.Message;
        }
        finally
        {
            TestPresetButton.IsEnabled = true;
        }
    }

    private void CopyShareCodeClick(object sender, RoutedEventArgs e)
    {
        var name = PresetNameBox.Text.Trim();
        if (string.IsNullOrEmpty(name))
        {
            PresetActionStatus.Text = "请先填写预设名称。";
            return;
        }
        var fakeIp = PresetFakeIpBox.Text.Trim();
        var current = new ProxyPreset(
            Guid.NewGuid(),
            name,
            PresetAddressBox.Text.Trim(),
            PresetRemoteDnsBox.IsChecked == true,
            PresetBlockUdpBox.IsChecked == true,
            PresetBlockIpv6Box.IsChecked == true,
            string.IsNullOrEmpty(fakeIp) ? null : fakeIp);
        var code = ProfileShareCodec.EncodePreset(current);
        Clipboard.SetText(code);
        PresetActionStatus.SetResourceReference(ForegroundProperty, "Success");
        PresetActionStatus.Text = "已复制分享码到剪贴板（plaunch://profile/v1/…）。注意：分享码未加密，请勿发给不可信对象。";
    }

    private void PasteShareCodeClick(object sender, RoutedEventArgs e)
    {
        try
        {
            var text = Clipboard.GetText();
            if (string.IsNullOrWhiteSpace(text))
            {
                throw new InvalidOperationException("剪贴板为空。");
            }
            var preset = ProfileShareCodec.DecodePreset(text);
            _presets.Add(preset);
            RefreshPresetList(_presets.Count - 1);
            PresetActionStatus.SetResourceReference(ForegroundProperty, "Success");
            PresetActionStatus.Text = $"已校验并导入预设「{preset.Name}」（点击底部「保存」写入磁盘）。";
        }
        catch (Exception error)
        {
            PresetActionStatus.SetResourceReference(ForegroundProperty, "Error");
            PresetActionStatus.Text = "导入失败：" + error.Message;
        }
    }

    private DirectGuardSettings ReadGuardSettingsFromUi()
    {
        var patterns = GuardPatternsBox.Text
            .Split(new[] { "\r\n", "\n" }, StringSplitOptions.RemoveEmptyEntries)
            .Select(p => p.Trim())
            .Where(p => p.Length > 0)
            .Distinct(StringComparer.OrdinalIgnoreCase)
            .ToArray();
        return new DirectGuardSettings(GuardEnabledBox.IsChecked == true, patterns, GuardWatchBox.IsChecked == true);
    }

    private async Task RefreshGuardStatusAsync()
    {
        try
        {
            var status = await _daemon.GetGuardStatusAsync();
            RenderGuardStatus(status);
        }
        catch (Exception error)
        {
            GuardStatusText.Text = "无法读取防火墙状态：" + error.Message;
        }
    }

    private void RenderGuardStatus(GuardStatusInfo status)
    {
        var watchLabel = status.Monitoring ? "目录监听运行中" : "未监听目录";
        var summary = $"状态：{(status.Enabled ? "已启用" : "未启用")} · {watchLabel} · 匹配程序 {status.Matched?.Length ?? 0} 个 · 防火墙已生效 {status.Active} 条 · 待同步 {status.Pending} 条";
        if (!string.IsNullOrWhiteSpace(status.Error))
        {
            summary += $"\n提示：{status.Error}";
        }
        GuardStatusText.Text = summary;
    }

    private async void RefreshGuardStatusClick(object sender, RoutedEventArgs e)
    {
        var configured = await _daemon.ConfigureGuardAsync(ReadGuardSettingsFromUi());
        RenderGuardStatus(configured);
    }

    private async void ApplyGuardClick(object sender, RoutedEventArgs e)
    {
        ApplyGuardButton.IsEnabled = false;
        ErrorText.Text = string.Empty;
        try
        {
            await _daemon.ConfigureGuardAsync(ReadGuardSettingsFromUi());
            var status = await _daemon.ApplyGuardElevatedAsync();
            RenderGuardStatus(status);
        }
        catch (Exception error)
        {
            ErrorText.Text = error.Message;
            await RefreshGuardStatusAsync();
        }
        finally
        {
            ApplyGuardButton.IsEnabled = true;
        }
    }

    private void RefreshPortableUi()
    {
        var isPortable = _store.IsPortable;
        ConfigPathText.Text = $"当前模式：{(isPortable ? "便携模式（程序目录）" : "用户目录模式")}\n配置文件：{_store.Path}";
        TogglePortableButton.Content = isPortable ? "改用用户目录配置" : "改用程序目录配置（便携模式）";
    }

    private void TogglePortableClick(object sender, RoutedEventArgs e)
    {
        try
        {
            var targetPortable = !_store.IsPortable;
            _store.SetPortableMode(targetPortable);
            RefreshPortableUi();
            StorageStatusText.SetResourceReference(ForegroundProperty, "Success");
            StorageStatusText.Text = targetPortable
                ? "已创建 portable.flag，重新启动应用启动器后将使用程序目录配置。"
                : "已移除 portable.flag，重新启动应用启动器后将恢复用户目录配置。";
        }
        catch (Exception error)
        {
            StorageStatusText.SetResourceReference(ForegroundProperty, "Error");
            StorageStatusText.Text = "切换便携模式失败：" + error.Message;
        }
    }

    private void OpenConfigFolderClick(object sender, RoutedEventArgs e)
    {
        var dir = Path.GetDirectoryName(_store.Path);
        if (!string.IsNullOrWhiteSpace(dir))
        {
            Directory.CreateDirectory(dir);
            Process.Start(new ProcessStartInfo("explorer.exe", dir) { UseShellExecute = true });
        }
    }

    private void ExportConfigClick(object sender, RoutedEventArgs e)
    {
        var dialog = new SaveFileDialog
        {
            Title = "导出全部配置",
            Filter = "JSON 配置文件 (*.json)|*.json",
            FileName = "settings-backup.json"
        };
        if (dialog.ShowDialog(this) != true)
        {
            return;
        }
        try
        {
            _store.ExportAll(dialog.FileName, _initial);
            StorageStatusText.SetResourceReference(ForegroundProperty, "Success");
            StorageStatusText.Text = $"已导出配置到：{dialog.FileName}";
        }
        catch (Exception error)
        {
            StorageStatusText.SetResourceReference(ForegroundProperty, "Error");
            StorageStatusText.Text = "导出失败：" + error.Message;
        }
    }

    private void ImportConfigClick(object sender, RoutedEventArgs e)
    {
        var dialog = new OpenFileDialog
        {
            Title = "导入全部配置",
            Filter = "JSON 配置文件 (*.json)|*.json",
            CheckFileExists = true
        };
        if (dialog.ShowDialog(this) != true)
        {
            return;
        }
        if (MessageBox.Show(this, "导入前将自动备份当前 settings.json 并替换为所选配置，确认继续？",
            "导入全部配置", MessageBoxButton.YesNo, MessageBoxImage.Question) != MessageBoxResult.Yes)
        {
            return;
        }
        try
        {
            Result = _store.ImportAll(dialog.FileName);
            ImportedNewSettings = true;
            DialogResult = true;
        }
        catch (Exception error)
        {
            StorageStatusText.SetResourceReference(ForegroundProperty, "Error");
            StorageStatusText.Text = "导入失败（已保留原配置）：" + error.Message;
        }
    }

    private async void SaveClick(object sender, RoutedEventArgs e)
    {
        SaveButton.IsEnabled = false;
        ErrorText.Text = string.Empty;
        try
        {
            var defaultMode = DefaultModeTransparent.IsChecked == true ? ProxyModes.Transparent : ProxyModes.Soft;
            var values = new LaunchValues(ProxyRow.Read()!, TimezoneRow.Read()!, LanguageRow.Read()!)
            {
                StrictChildInjection = StrictChildInjectionBox.IsChecked == true,
                ProxyMode = defaultMode
            };
            var rows = ReadSize(RowsBox.Text, "行数");
            var columns = ReadSize(ColumnsBox.Text, "列数");
            var theme = ThemeLightRadio.IsChecked == true
                ? ThemeManager.LightMode
                : ThemeDarkRadio.IsChecked == true
                    ? ThemeManager.DarkMode
                    : ThemeManager.SystemMode;
            var validated = await _daemon.ValidateAsync(values);

            var launchAtStartup = LaunchAtStartupBox.IsChecked == true;
            StartupManager.SetEnabled(launchAtStartup);

            var guard = ReadGuardSettingsFromUi();
            await _daemon.ConfigureGuardAsync(guard);

            Result = _initial with
            {
                Defaults = validated,
                Rows = rows,
                Columns = columns,
                Theme = theme,
                Presets = [.. _presets],
                DirectGuard = guard,
                MinimizeToTrayOnClose = MinimizeToTrayBox.IsChecked == true,
                LaunchAtStartup = launchAtStartup
            };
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
            SaveButton.IsEnabled = true;
        }
    }

    private static int ReadSize(string text, string label)
    {
        if (!int.TryParse(text, out int value) || value is < 1 or > LauncherSettings.MaxGridSize)
        {
            throw new InvalidOperationException($"{label}须为 1–{LauncherSettings.MaxGridSize}。");
        }
        return value;
    }
}

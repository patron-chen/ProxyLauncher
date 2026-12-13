using System.Collections.ObjectModel;
using System.ComponentModel;
using System.IO;
using System.Text;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Shapes;
using Path = System.IO.Path;

namespace ProxyLauncherGui;

public partial class MainWindow : Window
{
    private const string ShortcutDragFormat = "ProxyLauncherGui.Shortcut";
    private const int MaxUiLogs = 2000;

    private sealed record AttachPresetOption(ProxyPreset Preset, string Display);

    private readonly SettingsStore _store;
    private readonly DaemonClient _daemon = new();
    private readonly InstalledAppsCatalog _catalog = new();
    private readonly TrayIconManager _tray;
    private readonly HashSet<Guid> _starting = [];
    private readonly ObservableCollection<ManagedProcessInfo> _managedProcesses = [];
    private readonly List<SystemProcessInfo> _systemSnapshot = [];
    private readonly List<DaemonLogEntry> _allLogs = [];
    private readonly ObservableCollection<DaemonLogEntry> _filteredLogs = [];

    private LauncherSettings _settings;
    private int _page;
    private int _activeNav; // 0=Launchpad, 1=Processes, 2=Logs
    private bool _exiting;
    private (Button Button, Point Position)? _dragStart;
    private Guid? _draggedShortcut;
    private Button? _dropTarget;

    internal MainWindow(SettingsStore store, LauncherSettings settings, bool startMinimized = false)
    {
        InitializeComponent();
        ThemeManager.Attach(this);
        ThemeManager.ThemeChanged += OnThemeChanged;
        _store = store;
        _settings = settings;

        _tray = new TrayIconManager(this, RestoreFromTray, RequestApplicationExit);
        ManagedProcessList.ItemsSource = _managedProcesses;
        LogsList.ItemsSource = _filteredLogs;

        _daemon.LogReceived += OnDaemonLogReceived;
        _daemon.ManagedProcessesChanged += OnManagedProcessesChanged;
        _daemon.GuardAlertReceived += OnGuardAlertReceived;

        UpdateThemeButton();
        RefreshAttachPresets();
        SwitchNav(0);
        RenderPage();

        if (startMinimized)
        {
            _tray.Initialize();
            Hide();
            _ = InitializeDaemonAsync();
        }
        else
        {
            Loaded += OnLoaded;
        }
    }

    private async void OnLoaded(object sender, RoutedEventArgs e)
    {
        _tray.Initialize();
        await InitializeDaemonAsync();
    }

    private async Task InitializeDaemonAsync()
    {
        try
        {
            await _daemon.EnsureStartedAsync();
            if (_settings.DirectGuard is { } guard)
            {
                await _daemon.ConfigureGuardAsync(guard);
            }
            var initialLogs = await _daemon.GetLogsAsync();
            Dispatcher.Invoke(() =>
            {
                _allLogs.Clear();
                _allLogs.AddRange(initialLogs);
                ApplyLogFilter();
            });
            await RefreshProcessesAsync(includeSystem: false);
            SetStatus($"常驻代理引擎就绪（本地中继端口 {_daemon.RelayPort}）");
        }
        catch (Exception error)
        {
            SetStatus("常驻代理引擎初始化失败：" + error.Message, true);
        }
    }

    protected override void OnClosing(CancelEventArgs e)
    {
        if (!_exiting && _settings.MinimizeToTrayOnClose)
        {
            e.Cancel = true;
            Hide();
            return;
        }
        base.OnClosing(e);
    }

    protected override void OnClosed(EventArgs e)
    {
        ThemeManager.ThemeChanged -= OnThemeChanged;
        _daemon.LogReceived -= OnDaemonLogReceived;
        _daemon.ManagedProcessesChanged -= OnManagedProcessesChanged;
        _daemon.GuardAlertReceived -= OnGuardAlertReceived;
        _tray.Dispose();
        _daemon.Dispose();
        base.OnClosed(e);
    }

    private void RestoreFromTray()
    {
        Dispatcher.Invoke(() =>
        {
            Show();
            if (WindowState == WindowState.Minimized)
            {
                WindowState = WindowState.Normal;
            }
            Activate();
        });
    }

    private async void RequestApplicationExit()
    {
        await Dispatcher.InvokeAsync(async () =>
        {
            if (_managedProcesses.Count > 0)
            {
                RestoreFromTray();
                var names = string.Join("\n", _managedProcesses.Take(8).Select(p => $"• [{p.Pid}] {p.AppName} ({p.Arch})"));
                var more = _managedProcesses.Count > 8 ? $"\n…等共 {_managedProcesses.Count} 个受管进程" : string.Empty;
                var choice = MessageBox.Show(
                    this,
                    $"仍有 {_managedProcesses.Count} 个透明代理受管进程正在运行：\n\n{names}{more}\n\n" +
                    "选择「是」：结束所有受管进程并退出（推荐，防止断网残留）\n" +
                    "选择「否」：仅退出启动器（受管进程将失去本地中继）\n" +
                    "选择「取消」：继续运行",
                    "退出清理确认",
                    MessageBoxButton.YesNoCancel,
                    MessageBoxImage.Warning,
                    MessageBoxResult.Cancel);

                if (choice == MessageBoxResult.Cancel)
                {
                    return;
                }
                if (choice == MessageBoxResult.Yes)
                {
                    try
                    {
                        await _daemon.TerminateProcessesAsync(all: true);
                    }
                    catch
                    {
                    }
                }
            }

            _exiting = true;
            await _daemon.ShutdownAsync();
            Close();
            Application.Current.Shutdown();
        });
    }

    private void OnDaemonLogReceived(DaemonLogEntry entry)
    {
        Dispatcher.BeginInvoke(() =>
        {
            if (_allLogs.Count >= MaxUiLogs)
            {
                _allLogs.RemoveAt(0);
            }
            _allLogs.Add(entry);
            if (MatchesLogFilter(entry))
            {
                if (_filteredLogs.Count >= MaxUiLogs)
                {
                    _filteredLogs.RemoveAt(0);
                }
                _filteredLogs.Add(entry);
            }
        });
    }

    private void OnManagedProcessesChanged(ManagedProcessInfo[] processes)
    {
        Dispatcher.BeginInvoke(() =>
        {
            _managedProcesses.Clear();
            foreach (var p in processes)
            {
                _managedProcesses.Add(p);
            }
            NavProcessesBtn.Content = $"活跃进程 ({_managedProcesses.Count})";
            _tray.UpdateSummary(_managedProcesses.Count);
        });
    }

    private void OnGuardAlertReceived(string message)
    {
        Dispatcher.BeginInvoke(() => SetStatus(message, true));
    }

    private void NavLaunchpadClick(object sender, RoutedEventArgs e) => SwitchNav(0);

    private async void NavProcessesClick(object sender, RoutedEventArgs e)
    {
        SwitchNav(1);
        await RefreshProcessesAsync(includeSystem: true);
    }

    private void NavLogsClick(object sender, RoutedEventArgs e) => SwitchNav(2);

    private void SwitchNav(int index)
    {
        _activeNav = index;
        LaunchpadView.Visibility = index == 0 ? Visibility.Visible : Visibility.Collapsed;
        ProcessesView.Visibility = index == 1 ? Visibility.Visible : Visibility.Collapsed;
        LogsView.Visibility = index == 2 ? Visibility.Visible : Visibility.Collapsed;
        PagingBar.Visibility = index == 0 ? Visibility.Visible : Visibility.Collapsed;
        AddExeButton.Visibility = index == 0 ? Visibility.Visible : Visibility.Collapsed;
        AddInstalledButton.Visibility = index == 0 ? Visibility.Visible : Visibility.Collapsed;

        ApplyNavButtonState(NavLaunchpadBtn, index == 0);
        ApplyNavButtonState(NavProcessesBtn, index == 1);
        ApplyNavButtonState(NavLogsBtn, index == 2);
    }

    private static void ApplyNavButtonState(Button btn, bool active)
    {
        if (active)
        {
            btn.SetResourceReference(BackgroundProperty, "AccentSoft");
            btn.SetResourceReference(ForegroundProperty, "AccentBright");
            btn.FontWeight = FontWeights.SemiBold;
        }
        else
        {
            btn.Background = Brushes.Transparent;
            btn.SetResourceReference(ForegroundProperty, "Muted");
            btn.FontWeight = FontWeights.Normal;
        }
    }

    private int PageSize => _settings.Rows * _settings.Columns;
    private int PageCount => Math.Max(1, (_settings.Apps.Length + PageSize - 1) / PageSize);
    private ProxyPreset[] Presets => _settings.Presets ?? LauncherSettings.DefaultPresets(_settings.Defaults.Proxy);

    private void RefreshAttachPresets()
    {
        var items = Presets.Select(p =>
        {
            var addr = string.IsNullOrWhiteSpace(p.Address) ? "直连" : p.Address;
            return new AttachPresetOption(p, $"{p.Name} ({addr})");
        }).ToList();
        AttachPresetCombo.ItemsSource = items;
        if (items.Count > 0)
        {
            AttachPresetCombo.SelectedIndex = 0;
        }
    }

    private void OnThemeChanged(object? sender, EventArgs e)
    {
        UpdateThemeButton();
    }

    private void UpdateThemeButton()
    {
        var isDark = ThemeManager.IsDarkActive();
        ThemeIcon.Data = TryFindResource(isDark ? "IconThemeDark" : "IconThemeLight") as Geometry;
        ThemeButton.ToolTip = isDark ? "当前：深色主题（点击切换到浅色）" : "当前：浅色主题（点击切换到深色）";
    }

    private void ThemeToggleClick(object sender, RoutedEventArgs e)
    {
        var next = ThemeManager.ToggleLightDark(_settings.Theme);
        ThemeManager.Apply(next);
        if (Save(_settings with { Theme = next }, _page))
        {
            UpdateThemeButton();
            SetStatus($"已切换外观主题：{ThemeManager.GetModeLabel(next)}");
        }
    }

    private void RenderPage()
    {
        _page = Math.Clamp(_page, 0, PageCount - 1);
        var offset = _page * PageSize;
        var presets = Presets;
        var tiles = _settings.Apps.Skip(offset).Take(PageSize)
            .Select((app, index) => new AppTile(app, _settings.Defaults, presets, _starting.Contains(app.Id), offset + index > 0,
                offset + index + 1 < _settings.Apps.Length)).ToArray();
        CardList.DataContext = _settings;
        CardList.ItemsSource = tiles;
        CardScroll.ScrollToTop();
        CardScroll.Visibility = tiles.Length > 0 ? Visibility.Visible : Visibility.Collapsed;
        EmptyState.Visibility = tiles.Length == 0 ? Visibility.Visible : Visibility.Collapsed;
        var portableTag = _store.IsPortable ? " · 便携模式" : string.Empty;
        SummaryText.Text = _settings.Apps.Length == 0
            ? $"混合透明代理 · 时区 · 语言环境{portableTag}"
            : $"共 {_settings.Apps.Length} 个应用 · {_settings.Rows}×{_settings.Columns} 布局{portableTag}";
        PageNumber.Text = $"{_page + 1} / {PageCount}";
        PreviousPage.IsEnabled = _page > 0;
        NextPage.IsEnabled = _page + 1 < PageCount;
        foreach (var tile in tiles)
        {
            _ = LoadTileAsync(tile);
        }
    }

    private async Task LoadTileAsync(AppTile tile)
    {
        var profile = tile.Profile;
        InstalledApp? installed = null;
        try
        {
            if (profile.Target.AppUserModelId is { } appId)
            {
                installed = await _catalog.FindAsync(appId);
                tile.SetMode(installed?.Mode ?? "应用不可用");
            }

            var image = profile.CustomIcon is { } custom
                ? IconImages.FromBytes(custom)
                : await IconImages.AutomaticAsync(profile.Target.Executable ?? installed?.Executable, installed);
            tile.SetImage(image);
        }
        catch (Exception)
        {
            if (profile.Target.AppUserModelId is not null && installed is null)
            {
                tile.SetMode("应用不可用");
            }
        }
    }

    private void AddExeClick(object sender, RoutedEventArgs e)
    {
        if (ProfileWindow.BrowseExecutable(this) is { } target)
        {
            AddProfile(target, Path.GetFileNameWithoutExtension(target.Location), null);
        }
    }

    private void AddInstalledClick(object sender, RoutedEventArgs e)
    {
        var dialog = new InstalledAppsWindow(_catalog) { Owner = this };
        if (dialog.ShowDialog() == true && dialog.Selected is { } app)
        {
            AddProfile(new(null, app.AppUserModelId), app.Name, app);
        }
    }

    private void AddProfile(AppTarget target, string name, InstalledApp? installed)
    {
        var profile = new AppProfile(Guid.NewGuid(), name, target, null, [], new(), false);
        var editor = new ProfileWindow(profile, true, _settings.Defaults, Presets, _catalog, _daemon, installed, AddGuardPatternFromCard)
        {
            Owner = this
        };
        if (editor.ShowDialog() == true && editor.Result is { } result
            && Save(_settings with { Apps = [.. _settings.Apps, result] }, _settings.Apps.Length / PageSize))
        {
            SetStatus($"已添加「{result.Name}」");
        }
    }

    private void AddGuardPatternFromCard(string exePath)
    {
        var current = _settings.DirectGuard ?? DirectGuardSettings.Initial;
        if (current.Patterns.Contains(exePath, StringComparer.OrdinalIgnoreCase))
        {
            return;
        }
        var updated = current with { Enabled = true, Patterns = [.. current.Patterns, exePath] };
        if (Save(_settings with { DirectGuard = updated }))
        {
            _ = _daemon.ConfigureGuardAsync(updated);
        }
    }

    private void SettingsClick(object sender, RoutedEventArgs e)
    {
        var dialog = new PreferencesWindow(_settings, _store, _daemon) { Owner = this };
        if (dialog.ShowDialog() == true && dialog.Result is { } changed)
        {
            ThemeManager.Apply(changed.Theme);
            if (dialog.ImportedNewSettings)
            {
                _settings = changed;
                _page = 0;
                RenderPage();
                RefreshAttachPresets();
                UpdateThemeButton();
                SetStatus("已导入全部配置并生效");
                return;
            }
            if (Save(changed, 0))
            {
                RefreshAttachPresets();
                UpdateThemeButton();
                SetStatus("已保存设置");
            }
        }
    }

    private DaemonLaunchRequest BuildLaunchRequest(AppProfile app, LaunchValues values, string executable, string? packageAppId, bool chromium)
    {
        var presetName = values.ProxyPresetId is { } id
            ? Presets.FirstOrDefault(p => p.Id == id)?.Name ?? string.Empty
            : string.Empty;
        return new DaemonLaunchRequest(
            AppName: app.Name,
            PresetName: presetName,
            Executable: executable,
            PackageAppId: packageAppId,
            ProxyMode: values.ProxyMode,
            Proxy: values.Proxy,
            Timezone: values.Timezone,
            Language: values.Language,
            StrictChildInjection: values.StrictChildInjection,
            Chromium: chromium,
            Arguments: app.Arguments,
            RemoteDnsFakeIp: values.RemoteDnsFakeIp,
            BlockUdp: values.BlockUdp,
            BlockIpv6: values.BlockIpv6,
            FakeIpCidr: values.FakeIpCidr);
    }

    private async void LaunchClick(object sender, RoutedEventArgs e)
    {
        var tile = (AppTile)((FrameworkElement)sender).DataContext;
        var app = tile.Profile;
        if (!_starting.Add(app.Id))
        {
            return;
        }

        tile.SetStarting(true);
        SetStatus($"正在启动「{app.Name}」…");
        var values = app.Overrides.Resolve(_settings.Defaults, Presets);
        try
        {
            if (app.Target.AppUserModelId is { } appId)
            {
                var installed = await _catalog.FindAsync(appId)
                    ?? throw new InvalidOperationException("该商店应用当前用户未安装。请编辑快捷方式重新选择。");
                if (installed is { SupportsOptions: true, Executable: { } packagedExe })
                {
                    var req = BuildLaunchRequest(app, values, packagedExe, appId, installed.Chromium);
                    try
                    {
                        await _daemon.LaunchAsync(req);
                    }
                    catch (TargetAlreadyRunningException)
                    {
                        var running = await _daemon.FindRunningByPathAsync(packagedExe);
                        await HandleRunningConflictAsync(app.Name, req, running.Select(p => p.Pid).ToArray(), installed);
                        return;
                    }
                }
                else
                {
                    await installed.LaunchWithWindowsAsync();
                }
            }
            else
            {
                var exePath = app.Target.Executable!;
                var req = BuildLaunchRequest(app, values, exePath, null, app.Chromium);
                try
                {
                    await _daemon.LaunchAsync(req);
                }
                catch (TargetAlreadyRunningException ex)
                {
                    var pids = ex is TargetAlreadyRunningWithPidsException withPids && withPids.Pids.Length > 0
                        ? withPids.Pids
                        : (await _daemon.FindRunningByPathAsync(exePath)).Select(p => p.Pid).ToArray();
                    await HandleRunningConflictAsync(app.Name, req, pids, null);
                    return;
                }
            }

            SetStatus($"已启动「{app.Name}」（{ProxyModes.GetDisplayName(values.ProxyMode)}）");
        }
        catch (Exception error)
        {
            SetStatus($"无法启动「{app.Name}」。 {error.Message}", true);
        }
        finally
        {
            _starting.Remove(app.Id);
            tile.SetStarting(false);
            if (CardList.ItemsSource is AppTile[] visible)
            {
                visible.FirstOrDefault(item => item.Profile.Id == app.Id)?.SetStarting(false);
            }
        }
    }

    private async Task HandleRunningConflictAsync(string appName, DaemonLaunchRequest request, uint[] pids, InstalledApp? packagedApp)
    {
        var allowHotAttach = request.ProxyMode != ProxyModes.Off;
        var dialog = new RunningConflictDialog(appName, pids, allowHotAttach, packagedApp is not null) { Owner = this };
        if (dialog.ShowDialog() != true)
        {
            SetStatus($"已取消启动「{appName}」");
            return;
        }

        switch (dialog.Choice)
        {
            case RunningConflictChoice.TerminateAndRestart:
                await _daemon.TerminateProcessesAsync(pids);
                await Task.Delay(500);
                await _daemon.LaunchAsync(request);
                SetStatus($"已结束旧进程并重新启动「{appName}」");
                break;

            case RunningConflictChoice.HotAttach:
                var attached = await _daemon.HotAttachAsync(pids, request with { ProxyMode = ProxyModes.Transparent });
                SetStatus($"已热接管「{appName}」的 {attached} 个进程（仅新建 TCP 连接生效）");
                break;

            case RunningConflictChoice.OpenExisting when packagedApp is not null:
                await packagedApp.LaunchWithWindowsAsync();
                SetStatus($"已打开「{appName}」现有窗口");
                break;
        }
    }

    // 活跃进程与热接管操作
    private async void RefreshProcessesClick(object sender, RoutedEventArgs e)
    {
        await RefreshProcessesAsync(includeSystem: true);
    }

    private async Task RefreshProcessesAsync(bool includeSystem)
    {
        try
        {
            var (managed, system) = await _daemon.ListProcessesAsync(includeSystem);
            _managedProcesses.Clear();
            foreach (var p in managed)
            {
                _managedProcesses.Add(p);
            }
            NavProcessesBtn.Content = $"活跃进程 ({_managedProcesses.Count})";
            _tray.UpdateSummary(_managedProcesses.Count);

            if (includeSystem)
            {
                _systemSnapshot.Clear();
                _systemSnapshot.AddRange(system);
                ApplyProcessFilter();
            }
        }
        catch (Exception error)
        {
            SetStatus("刷新进程列表失败：" + error.Message, true);
        }
    }

    private void ProcessFilterChanged(object sender, RoutedEventArgs e)
    {
        ApplyProcessFilter();
    }

    private void ApplyProcessFilter()
    {
        var query = ProcessFilterBox.Text.Trim();
        var onlyManaged = OnlyManagedFilterBox.IsChecked == true;
        var filtered = _systemSnapshot.Where(p =>
        {
            if (onlyManaged && !p.Managed)
            {
                return false;
            }
            if (string.IsNullOrEmpty(query))
            {
                return true;
            }
            return p.Name.Contains(query, StringComparison.OrdinalIgnoreCase)
                || p.ImagePath.Contains(query, StringComparison.OrdinalIgnoreCase)
                || p.Pid.ToString().Contains(query, StringComparison.Ordinal);
        }).ToList();
        SystemProcessList.ItemsSource = filtered;
    }

    private async void TerminateManagedClick(object sender, RoutedEventArgs e)
    {
        var selected = ManagedProcessList.SelectedItems.OfType<ManagedProcessInfo>().Select(p => p.Pid).ToArray();
        if (selected.Length == 0)
        {
            return;
        }
        var count = await _daemon.TerminateProcessesAsync(selected);
        SetStatus($"已结束 {count} 个受管进程");
        await RefreshProcessesAsync(includeSystem: true);
    }

    private async void TerminateAllManagedClick(object sender, RoutedEventArgs e)
    {
        if (_managedProcesses.Count == 0)
        {
            return;
        }
        if (MessageBox.Show(this, $"确认结束全部 {_managedProcesses.Count} 个受管进程？", "全部结束",
            MessageBoxButton.YesNo, MessageBoxImage.Warning) != MessageBoxResult.Yes)
        {
            return;
        }
        var count = await _daemon.TerminateProcessesAsync(all: true);
        SetStatus($"已结束 {count} 个受管进程");
        await RefreshProcessesAsync(includeSystem: true);
    }

    private void CopySystemProcessPathClick(object sender, RoutedEventArgs e)
    {
        var paths = SystemProcessList.SelectedItems.OfType<SystemProcessInfo>()
            .Select(p => p.ImagePath)
            .Where(p => !string.IsNullOrWhiteSpace(p))
            .ToArray();
        if (paths.Length > 0)
        {
            Clipboard.SetText(string.Join(Environment.NewLine, paths));
            SetStatus($"已复制 {paths.Length} 条进程完整路径");
        }
    }

    private async void HotAttachSelectedClick(object sender, RoutedEventArgs e)
    {
        var selected = SystemProcessList.SelectedItems.OfType<SystemProcessInfo>().ToArray();
        if (selected.Length == 0)
        {
            SetStatus("请先在下方列表选中至少一个进程。", true);
            return;
        }
        if (AttachPresetCombo.SelectedItem is not AttachPresetOption { Preset: { } preset })
        {
            SetStatus("请先选择用于热接管的代理预设。", true);
            return;
        }
        try
        {
            var req = new DaemonLaunchRequest(
                AppName: selected.Length == 1 ? selected[0].Name : $"{selected[0].Name} 等 {selected.Length} 进程",
                PresetName: preset.Name,
                Executable: selected[0].ImagePath,
                PackageAppId: null,
                ProxyMode: ProxyModes.Transparent,
                Proxy: preset.Address,
                Timezone: string.Empty,
                Language: string.Empty,
                StrictChildInjection: false,
                Chromium: false,
                Arguments: [],
                RemoteDnsFakeIp: preset.RemoteDnsFakeIp,
                BlockUdp: preset.BlockUdp,
                BlockIpv6: preset.BlockIpv6,
                FakeIpCidr: preset.FakeIpCidr);

            var count = await _daemon.HotAttachAsync(selected.Select(p => p.Pid).ToArray(), req);
            SetStatus($"热接管成功：{count} 个进程已接入「{preset.Name}」（仅新建 TCP 连接生效）");
            await RefreshProcessesAsync(includeSystem: true);
        }
        catch (Exception error)
        {
            SetStatus("热接管失败：" + error.Message, true);
        }
    }

    // 日志与诊断视图操作
    private void LogFilterChanged(object sender, RoutedEventArgs e)
    {
        ApplyLogFilter();
    }

    private bool MatchesLogFilter(DaemonLogEntry entry)
    {
        var category = (LogCategoryFilter.SelectedItem as ComboBoxItem)?.Tag as string ?? string.Empty;
        if (!string.IsNullOrEmpty(category) && !entry.Category.Equals(category, StringComparison.OrdinalIgnoreCase))
        {
            return false;
        }
        var search = LogSearchBox.Text.Trim();
        if (string.IsNullOrEmpty(search))
        {
            return true;
        }
        return entry.Message.Contains(search, StringComparison.OrdinalIgnoreCase)
            || entry.Category.Contains(search, StringComparison.OrdinalIgnoreCase)
            || entry.Pid.ToString().Contains(search, StringComparison.Ordinal);
    }

    private void ApplyLogFilter()
    {
        _filteredLogs.Clear();
        foreach (var entry in _allLogs)
        {
            if (MatchesLogFilter(entry))
            {
                _filteredLogs.Add(entry);
            }
        }
    }

    private void CopyLogsClick(object sender, RoutedEventArgs e)
    {
        var sb = new StringBuilder();
        foreach (var entry in _filteredLogs)
        {
            sb.AppendLine($"[{entry.Timestamp}] [{entry.Level}] [{entry.Category}] [pid={entry.Pid}] {entry.Message}");
        }
        Clipboard.SetText(sb.ToString());
        SetStatus($"已复制 {_filteredLogs.Count} 条诊断与连接日志");
    }

    private async void ClearLogsClick(object sender, RoutedEventArgs e)
    {
        await _daemon.ClearLogsAsync();
        _allLogs.Clear();
        _filteredLogs.Clear();
        SetStatus("已清空日志");
    }

    // 快捷卡片编辑、拖拽与分页
    private void OpenTileMenu(object sender, RoutedEventArgs e)
    {
        var button = (Button)sender;
        button.ContextMenu.PlacementTarget = button;
        button.ContextMenu.IsOpen = true;
    }

    private async void EditClick(object sender, RoutedEventArgs e)
    {
        var profile = ((AppTile)((FrameworkElement)sender).DataContext).Profile;
        InstalledApp? installed = null;
        if (profile.Target.AppUserModelId is { } appId)
        {
            try
            {
                installed = await _catalog.FindAsync(appId);
            }
            catch (Exception error)
            {
                SetStatus("无法读取商店应用。 " + error.Message, true);
            }
        }

        var editor = new ProfileWindow(profile, false, _settings.Defaults, Presets, _catalog, _daemon, installed, AddGuardPatternFromCard)
        {
            Owner = this
        };
        if (editor.ShowDialog() == true && editor.Result is { } result)
        {
            Save(_settings with { Apps = _settings.Apps.Select(app => app.Id == result.Id ? result : app).ToArray() });
        }
    }

    private void RemoveClick(object sender, RoutedEventArgs e)
    {
        var profile = ((AppTile)((FrameworkElement)sender).DataContext).Profile;
        if (MessageBox.Show(this, $"移除「{profile.Name}」的快捷方式？", "移除快捷方式",
            MessageBoxButton.YesNo, MessageBoxImage.Question) == MessageBoxResult.Yes)
        {
            Save(_settings with { Apps = _settings.Apps.Where(app => app.Id != profile.Id).ToArray() });
        }
    }

    private void TileMouseDown(object sender, MouseButtonEventArgs e)
    {
        _dragStart = ((Button)sender, e.GetPosition(this));
    }

    private void TileMouseUp(object sender, MouseButtonEventArgs e) => _dragStart = null;

    private void TileMouseMove(object sender, MouseEventArgs e)
    {
        if (_dragStart is not { } start || start.Button != sender || e.LeftButton != MouseButtonState.Pressed)
        {
            return;
        }

        var delta = e.GetPosition(this) - start.Position;
        if (Math.Abs(delta.X) < SystemParameters.MinimumHorizontalDragDistance
            && Math.Abs(delta.Y) < SystemParameters.MinimumVerticalDragDistance)
        {
            return;
        }

        var profile = ((AppTile)start.Button.DataContext).Profile;
        _dragStart = null;
        _draggedShortcut = profile.Id;
        e.Handled = true;
        start.Button.ReleaseMouseCapture();
        try
        {
            DragDrop.DoDragDrop(start.Button, new DataObject(ShortcutDragFormat, profile.Id.ToString()), DragDropEffects.Move);
        }
        finally
        {
            _draggedShortcut = null;
            HighlightDropTarget(null);
        }
    }

    private void ShortcutDragOver(object sender, DragEventArgs e)
    {
        var target = (Button)sender;
        var canMove = TryDropPosition(target, e, out _, out _);
        HighlightDropTarget(canMove ? target : null);
        e.Effects = canMove ? DragDropEffects.Move : DragDropEffects.None;
        e.Handled = true;
    }

    private void ShortcutDragLeave(object sender, DragEventArgs e)
    {
        if (sender == _dropTarget)
        {
            HighlightDropTarget(null);
        }
    }

    private void ShortcutDrop(object sender, DragEventArgs e)
    {
        var canMove = TryDropPosition((Button)sender, e, out var index, out var destination);
        e.Effects = canMove && MoveShortcut(index, destination) ? DragDropEffects.Move : DragDropEffects.None;
        e.Handled = true;
    }

    private bool TryDropPosition(Button target, DragEventArgs e, out int index, out int destination)
    {
        index = -1;
        destination = -1;
        if (_draggedShortcut is not { } shortcut || !e.Data.GetDataPresent(ShortcutDragFormat, autoConvert: false))
        {
            return false;
        }

        index = IndexOfShortcut(shortcut);
        if (index < 0)
        {
            return false;
        }

        if (target.DataContext is AppTile tile)
        {
            destination = IndexOfShortcut(tile.Profile.Id);
        }
        else
        {
            var adjacentPage = _page + (target == PreviousPage ? -1 : 1);
            if (adjacentPage >= 0 && adjacentPage < PageCount)
            {
                destination = Math.Min(adjacentPage * PageSize + index % PageSize, _settings.Apps.Length - 1);
            }
        }

        return destination >= 0 && destination != index;
    }

    private void HighlightDropTarget(Button? target)
    {
        if (_dropTarget != target)
        {
            _dropTarget?.ClearValue(BackgroundProperty);
            _dropTarget?.ClearValue(BorderBrushProperty);
            _dropTarget = target;
            _dropTarget?.SetResourceReference(BackgroundProperty, "Hover");
            _dropTarget?.SetResourceReference(BorderBrushProperty, "Focus");
        }
    }

    private void MoveEarlierClick(object sender, RoutedEventArgs e) => MoveRelative(sender, -1);
    private void MoveLaterClick(object sender, RoutedEventArgs e) => MoveRelative(sender, 1);

    private int IndexOfShortcut(Guid id) => Array.FindIndex(_settings.Apps, item => item.Id == id);

    private void MoveRelative(object sender, int change)
    {
        var profile = ((AppTile)((FrameworkElement)sender).DataContext).Profile;
        var index = IndexOfShortcut(profile.Id);
        MoveShortcut(index, index + change);
    }

    private bool MoveShortcut(int index, int destination)
    {
        if (index < 0 || destination < 0 || destination >= _settings.Apps.Length || destination == index)
        {
            return false;
        }

        var apps = _settings.Apps.ToList();
        var profile = apps[index];
        apps.RemoveAt(index);
        apps.Insert(destination, profile);
        if (!Save(_settings with { Apps = [.. apps] }, destination / PageSize))
        {
            return false;
        }

        SetStatus($"已移动「{profile.Name}」");
        return true;
    }

    private void PreviousClick(object sender, RoutedEventArgs e)
    {
        --_page;
        RenderPage();
    }

    private void NextClick(object sender, RoutedEventArgs e)
    {
        ++_page;
        RenderPage();
    }

    private bool Save(LauncherSettings settings, int? page = null)
    {
        try
        {
            _store.Save(settings);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            SetStatus("无法保存设置。 " + error.Message, true);
            return false;
        }

        _settings = settings;
        _page = page ?? _page;
        RenderPage();
        return true;
    }

    private void SetStatus(string message, bool error = false)
    {
        StatusText.Text = message;
        StatusText.ToolTip = message;
        StatusText.SetResourceReference(ForegroundProperty, error ? "Error" : "Muted");
        StatusDot.Visibility = string.IsNullOrWhiteSpace(message) ? Visibility.Collapsed : Visibility.Visible;
        StatusDot.SetResourceReference(Shape.FillProperty, error ? "Error" : "AccentBright");
    }

    private sealed class AppTile(
        AppProfile profile,
        LaunchValues defaults,
        ProxyPreset[] presets,
        bool starting,
        bool canMoveEarlier,
        bool canMoveLater) : INotifyPropertyChanged
    {
        private bool _starting = starting;
        private string _mode = string.Empty;

        public AppProfile Profile { get; } = profile;
        public string Name => Profile.Name;
        public string MenuName => $"{Name}的选项";
        public bool CanLaunch => !_starting;
        public bool CanMoveEarlier { get; } = canMoveEarlier;
        public bool CanMoveLater { get; } = canMoveLater;
        public string Mode => _starting ? "启动中…" : _mode;
        public ImageSource? Image { get; private set; }

        public string StatusLabel
        {
            get
            {
                if (_starting) return "启动中…";
                if (_mode is "应用不可用") return "不可用";
                if (_mode is "系统启动") return "系统启动";

                var values = Profile.Overrides.Resolve(defaults, presets);
                var presetName = values.ProxyPresetId is { } id
                    ? presets.FirstOrDefault(p => p.Id == id)?.Name
                    : null;

                if (values.ProxyMode == ProxyModes.Transparent)
                {
                    return string.IsNullOrWhiteSpace(presetName) ? "透明代理" : $"透明 · {presetName}";
                }
                if (!string.IsNullOrWhiteSpace(values.Proxy))
                {
                    return string.IsNullOrWhiteSpace(presetName) ? "软代理" : $"软代理 · {presetName}";
                }
                if (!string.IsNullOrWhiteSpace(values.Timezone) || !string.IsNullOrWhiteSpace(values.Language))
                {
                    return "环境伪装";
                }
                return "直连启动";
            }
        }

        public string StatusTone
        {
            get
            {
                if (_starting) return "Starting";
                if (_mode is "应用不可用") return "Unavailable";
                if (_mode is "系统启动") return "Neutral";

                var values = Profile.Overrides.Resolve(defaults, presets);
                if (values.ProxyMode == ProxyModes.Transparent) return "Transparent";
                if (!string.IsNullOrWhiteSpace(values.Proxy)) return "Proxy";
                return !string.IsNullOrWhiteSpace(values.Timezone) || !string.IsNullOrWhiteSpace(values.Language)
                    ? "EnvOnly"
                    : "Neutral";
            }
        }

        public string Details
        {
            get
            {
                if (_mode is "系统启动" or "应用不可用")
                {
                    return $"{Name}\n{Profile.Target.Location}\n{_mode}\n拖动卡片调整顺序";
                }

                var values = Profile.Overrides.Resolve(defaults, presets);
                return $"{Name}\n{Profile.Target.Location}\n模式 · {ProxyModes.GetDisplayName(values.ProxyMode)}\n代理 · {ValueLabel(values.Proxy)}\n时区 · {ValueLabel(values.Timezone)}\n语言 · {ValueLabel(values.Language)}\n拖动卡片调整顺序";
            }
        }

        public event PropertyChangedEventHandler? PropertyChanged;

        public void SetStarting(bool starting)
        {
            _starting = starting;
            Notify(nameof(CanLaunch));
            Notify(nameof(Mode));
            Notify(nameof(StatusLabel));
            Notify(nameof(StatusTone));
        }

        public void SetMode(string mode)
        {
            _mode = mode;
            Notify(nameof(Mode));
            Notify(nameof(StatusLabel));
            Notify(nameof(StatusTone));
            Notify(nameof(Details));
        }

        public void SetImage(ImageSource? image)
        {
            Image = image;
            Notify(nameof(Image));
        }

        private void Notify(string name) => PropertyChanged?.Invoke(this, new(name));
        private static string ValueLabel(string value) => value.Length == 0 ? "关闭" : value;
    }
}

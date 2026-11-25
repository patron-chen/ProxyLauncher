using System.ComponentModel;
using System.IO;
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
    private readonly SettingsStore _store;
    private readonly EngineClient _engine = new();
    private readonly InstalledAppsCatalog _catalog = new();
    private readonly HashSet<Guid> _starting = [];
    private LauncherSettings _settings;
    private int _page;
    private (Button Button, Point Position)? _dragStart;
    private Guid? _draggedShortcut;
    private Button? _dropTarget;

    internal MainWindow(SettingsStore store, LauncherSettings settings)
    {
        InitializeComponent();
        ThemeManager.Attach(this);
        ThemeManager.ThemeChanged += OnThemeChanged;
        _store = store;
        _settings = settings;
        UpdateThemeButton();
        RenderPage();
    }

    protected override void OnClosed(EventArgs e)
    {
        ThemeManager.ThemeChanged -= OnThemeChanged;
        base.OnClosed(e);
    }

    private int PageSize => _settings.Rows * _settings.Columns;
    private int PageCount => Math.Max(1, (_settings.Apps.Length + PageSize - 1) / PageSize);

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
        var tiles = _settings.Apps.Skip(offset).Take(PageSize)
            .Select((app, index) => new AppTile(app, _settings.Defaults, _starting.Contains(app.Id), offset + index > 0,
                offset + index + 1 < _settings.Apps.Length)).ToArray();
        CardList.DataContext = _settings;
        CardList.ItemsSource = tiles;
        CardScroll.ScrollToTop();
        CardScroll.Visibility = tiles.Length > 0 ? Visibility.Visible : Visibility.Collapsed;
        EmptyState.Visibility = tiles.Length == 0 ? Visibility.Visible : Visibility.Collapsed;
        SummaryText.Text = _settings.Apps.Length == 0
            ? "独立代理 · 时区 · 语言环境启动"
            : $"共 {_settings.Apps.Length} 个快捷方式 · {_settings.Rows}×{_settings.Columns} 布局";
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
            // A missing app or unusable icon should not prevent editing the shortcut.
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
        var editor = new ProfileWindow(profile, true, _settings.Defaults, _catalog, _engine, installed) { Owner = this };
        if (editor.ShowDialog() == true && editor.Result is { } result
            && Save(_settings with { Apps = [.. _settings.Apps, result] }, _settings.Apps.Length / PageSize))
        {
            SetStatus($"已添加「{result.Name}」");
        }
    }

    private void SettingsClick(object sender, RoutedEventArgs e)
    {
        var dialog = new PreferencesWindow(_settings, _engine) { Owner = this };
        if (dialog.ShowDialog() == true && dialog.Result is { } changed)
        {
            ThemeManager.Apply(changed.Theme);
            if (Save(changed, 0))
            {
                UpdateThemeButton();
                SetStatus("已保存设置");
            }
        }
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
        var values = app.Overrides.Resolve(_settings.Defaults);
        try
        {
            if (app.Target.AppUserModelId is { } appId)
            {
                var installed = await _catalog.FindAsync(appId)
                    ?? throw new InvalidOperationException("该商店应用当前用户未安装。请编辑快捷方式重新选择。");
                if (installed is { SupportsOptions: true, Executable: { } packagedExe })
                {
                    try
                    {
                        await _engine.LaunchAsync(packagedExe, appId, values, app.Arguments, installed.Chromium);
                    }
                    catch (TargetAlreadyRunningException)
                    {
                        await OfferOpenRunningAppAsync(app.Name, installed);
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
                await _engine.LaunchAsync(app.Target.Executable!, null, values, app.Arguments, app.Chromium);
            }

            SetStatus($"已启动「{app.Name}」");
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

    private async Task OfferOpenRunningAppAsync(string name, InstalledApp app)
    {
        var message = $"「{name}」已在运行。完全退出后，从启动器重新打开即可应用新配置。";
        SetStatus(message);
        if (MessageBox.Show(this, message + "\n\n现在打开已运行的应用？", "应用已在运行",
            MessageBoxButton.YesNo, MessageBoxImage.Information, MessageBoxResult.No) == MessageBoxResult.Yes)
        {
            await app.LaunchWithWindowsAsync();
            SetStatus($"已打开「{name}」。当前实例沿用启动时的配置。");
        }
    }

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

        var editor = new ProfileWindow(profile, false, _settings.Defaults, _catalog, _engine, installed) { Owner = this };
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
        // Clear the button's pressed state so releasing a dragged shortcut cannot launch it.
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

    private sealed class AppTile(AppProfile profile, LaunchValues defaults, bool starting, bool canMoveEarlier, bool canMoveLater)
        : INotifyPropertyChanged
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

        /// <summary>
        /// 为磁贴底部状态胶囊提供紧凑可读的标签（不修改任何启动行为）。
        /// </summary>
        public string StatusLabel
        {
            get
            {
                if (_starting)
                {
                    return "启动中…";
                }

                if (_mode is "应用不可用")
                {
                    return "不可用";
                }

                if (_mode is "系统启动")
                {
                    return "系统启动";
                }

                var values = Profile.Overrides.Resolve(defaults);
                if (!string.IsNullOrWhiteSpace(values.Proxy))
                {
                    return "代理已启用";
                }

                if (!string.IsNullOrWhiteSpace(values.Timezone) || !string.IsNullOrWhiteSpace(values.Language))
                {
                    return "环境伪装";
                }

                return "直连启动";
            }
        }

        /// <summary>
        /// 决定状态胶囊的配色语义（Proxy / EnvOnly / Starting / Unavailable / Neutral）。
        /// </summary>
        public string StatusTone
        {
            get
            {
                if (_starting)
                {
                    return "Starting";
                }

                if (_mode is "应用不可用")
                {
                    return "Unavailable";
                }

                if (_mode is "系统启动")
                {
                    return "Neutral";
                }

                var values = Profile.Overrides.Resolve(defaults);
                if (!string.IsNullOrWhiteSpace(values.Proxy))
                {
                    return "Proxy";
                }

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

                var values = Profile.Overrides.Resolve(defaults);
                return $"{Name}\n{Profile.Target.Location}\n代理 · {ValueLabel(values.Proxy)}\n时区 · {ValueLabel(values.Timezone)}\n语言 · {ValueLabel(values.Language)}\n拖动卡片调整顺序";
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

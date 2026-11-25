using System.ComponentModel;
using System.IO;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;

namespace ProxyLauncherGui;

public partial class MainWindow : Window
{
    private readonly SettingsStore _store;
    private readonly EngineClient _engine = new();
    private readonly InstalledAppsCatalog _catalog = new();
    private readonly HashSet<Guid> _starting = [];
    private LauncherSettings _settings;
    private int _page;

    internal MainWindow(SettingsStore store, LauncherSettings settings)
    {
        InitializeComponent();
        _store = store;
        _settings = settings;
        RenderPage();
    }

    private int PageSize => _settings.Rows * _settings.Columns;
    private int PageCount => Math.Max(1, (_settings.Apps.Length + PageSize - 1) / PageSize);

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
        EmptyText.Visibility = tiles.Length == 0 ? Visibility.Visible : Visibility.Collapsed;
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
        if (dialog.ShowDialog() == true && dialog.Result is { } changed && Save(changed, 0))
        {
            SetStatus("已保存设置");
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
                    await _engine.LaunchAsync(packagedExe, appId, values, app.Arguments, installed.Chromium);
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

    private void MoveEarlierClick(object sender, RoutedEventArgs e) => Move(sender, -1);
    private void MoveLaterClick(object sender, RoutedEventArgs e) => Move(sender, 1);

    private void Move(object sender, int change)
    {
        var profile = ((AppTile)((FrameworkElement)sender).DataContext).Profile;
        var index = Array.FindIndex(_settings.Apps, item => item.Id == profile.Id);
        var destination = index + change;
        if (index >= 0 && destination >= 0 && destination < _settings.Apps.Length)
        {
            var apps = _settings.Apps.ToArray();
            (apps[index], apps[destination]) = (apps[destination], apps[index]);
            Save(_settings with { Apps = apps }, destination / PageSize);
        }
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
        StatusText.Foreground = (Brush)FindResource(error ? "Error" : "Muted");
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

        public string Details
        {
            get
            {
                if (_mode is "系统启动" or "应用不可用")
                {
                    return $"{Name}\n{Profile.Target.Location}\n{_mode}";
                }

                var values = Profile.Overrides.Resolve(defaults);
                return $"{Name}\n{Profile.Target.Location}\n代理 · {ValueLabel(values.Proxy)}\n时区 · {ValueLabel(values.Timezone)}\n语言 · {ValueLabel(values.Language)}";
            }
        }

        public event PropertyChangedEventHandler? PropertyChanged;

        public void SetStarting(bool starting)
        {
            _starting = starting;
            Notify(nameof(CanLaunch));
            Notify(nameof(Mode));
        }

        public void SetMode(string mode)
        {
            _mode = mode;
            Notify(nameof(Mode));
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

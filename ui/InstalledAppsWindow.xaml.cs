using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;

namespace ProxyLauncherGui;

public partial class InstalledAppsWindow : Window
{
    private readonly InstalledAppsCatalog _catalog;
    private IReadOnlyList<InstalledApp>? _apps;

    internal InstalledApp? Selected { get; private set; }

    internal InstalledAppsWindow(InstalledAppsCatalog catalog)
    {
        InitializeComponent();
        ThemeManager.Attach(this);
        _catalog = catalog;
        Loaded += LoadApps;
    }

    private async void LoadApps(object sender, RoutedEventArgs e)
    {
        SearchBox.Focus();
        try
        {
            _apps = await _catalog.ListAsync();
            Filter();
        }
        catch (Exception error)
        {
            Notice.Text = "无法读取已安装应用。\n" + error.Message;
        }
    }

    private void SearchChanged(object sender, TextChangedEventArgs e) => Filter();

    private void Filter()
    {
        if (_apps is null)
        {
            return;
        }

        var query = SearchBox.Text.Trim();
        var matches = _apps.Where(app => app.Name.Contains(query, StringComparison.CurrentCultureIgnoreCase)
            || app.AppUserModelId.Contains(query, StringComparison.OrdinalIgnoreCase)).ToArray();
        AppsList.ItemsSource = matches;
        Notice.Visibility = matches.Length == 0 ? Visibility.Visible : Visibility.Collapsed;
        Notice.Text = query.Length == 0 ? "未找到当前用户的商店应用。" : "没有匹配的应用。";
    }

    private void SelectionChanged(object sender, SelectionChangedEventArgs e)
    {
        ChooseButton.IsEnabled = AppsList.SelectedItem is InstalledApp;
    }

    private void AppDoubleClick(object sender, MouseButtonEventArgs e)
    {
        if (ItemsControl.ContainerFromElement(AppsList, e.OriginalSource as DependencyObject) is ListBoxItem)
        {
            Choose();
        }
    }

    private void ChooseClick(object sender, RoutedEventArgs e) => Choose();

    private void Choose()
    {
        if (AppsList.SelectedItem is InstalledApp app)
        {
            Selected = app;
            DialogResult = true;
        }
    }
}

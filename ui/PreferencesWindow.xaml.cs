using System.Windows;

namespace ProxyLauncherGui;

public partial class PreferencesWindow : Window
{
    private readonly LauncherSettings _initial;
    private readonly EngineClient _engine;

    internal LauncherSettings? Result { get; private set; }

    internal PreferencesWindow(LauncherSettings initial, EngineClient engine)
    {
        InitializeComponent();
        ThemeManager.Attach(this);
        _initial = initial;
        _engine = engine;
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

        Loaded += LoadSuggestions;
    }

    private async void LoadSuggestions(object sender, RoutedEventArgs e)
    {
        try
        {
            TimezoneRow.SetSuggestions(await _engine.GetTimezonesAsync());
        }
        catch (Exception error)
        {
            ErrorText.Text = error.Message;
        }
    }

    private async void SaveClick(object sender, RoutedEventArgs e)
    {
        SaveButton.IsEnabled = false;
        ErrorText.Text = string.Empty;
        try
        {
            var values = new LaunchValues(ProxyRow.Read()!, TimezoneRow.Read()!, LanguageRow.Read()!)
            {
                StrictChildInjection = StrictChildInjectionBox.IsChecked == true
            };
            var rows = ReadSize(RowsBox.Text, "行数");
            var columns = ReadSize(ColumnsBox.Text, "列数");
            var theme = ThemeLightRadio.IsChecked == true
                ? ThemeManager.LightMode
                : ThemeDarkRadio.IsChecked == true
                    ? ThemeManager.DarkMode
                    : ThemeManager.SystemMode;
            var validated = await _engine.ValidateAsync(values);
            Result = _initial with
            {
                Defaults = validated,
                Rows = rows,
                Columns = columns,
                Theme = theme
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

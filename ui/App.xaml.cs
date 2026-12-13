using System.Security.Principal;
using System.Windows;

namespace ProxyLauncherGui;

public partial class App : Application
{
    private Mutex? _instance;

    protected override void OnStartup(StartupEventArgs e)
    {
        base.OnStartup(e);
        try
        {
            using var identity = WindowsIdentity.GetCurrent();
            _instance = new Mutex(false, $@"Local\ProxyLauncherGui.{identity.User!.Value}", out var first);
            if (!first)
            {
                MessageBox.Show("应用启动器已在运行（可检查系统托盘）。", "应用启动器", MessageBoxButton.OK, MessageBoxImage.Information);
                Shutdown();
                return;
            }

            var store = new SettingsStore();
            var settings = store.Read();
            ThemeManager.StartSystemThemeListener();
            ThemeManager.Apply(settings.Theme);
            ShutdownMode = ShutdownMode.OnExplicitShutdown;

            var startMinimized = e.Args.Any(a => a.Equals("--minimized", StringComparison.OrdinalIgnoreCase));
            var main = new MainWindow(store, settings, startMinimized);
            MainWindow = main;
            if (!startMinimized)
            {
                main.Show();
            }
        }
        catch (Exception error)
        {
            MessageBox.Show($"无法打开应用启动器。\n\n{error.Message}\n\n设置文件：{new SettingsStore().Path}",
                "应用启动器", MessageBoxButton.OK, MessageBoxImage.Error);
            Shutdown(1);
        }
    }

    protected override void OnExit(ExitEventArgs e)
    {
        ThemeManager.StopSystemThemeListener();
        _instance?.Dispose();
        base.OnExit(e);
    }
}

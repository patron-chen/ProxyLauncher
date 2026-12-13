using System.Windows;

namespace ProxyLauncherGui;

internal enum RunningConflictChoice
{
    Cancel,
    TerminateAndRestart,
    HotAttach,
    OpenExisting
}

public partial class RunningConflictDialog : Window
{
    internal RunningConflictChoice Choice { get; private set; } = RunningConflictChoice.Cancel;

    internal RunningConflictDialog(string appName, uint[] pids, bool allowHotAttach, bool allowOpenExisting)
    {
        InitializeComponent();
        ThemeManager.Attach(this);

        HeadlineText.Text = $"「{appName}」已在运行";
        DetailText.Text = pids.Length > 0
            ? $"检测到 {pids.Length} 个同路径运行中进程（PID：{string.Join(", ", pids.Take(8))}{(pids.Length > 8 ? " …" : "")}）。如应用在关闭窗口后驻留后台，直接打开会复用旧实例导致新配置不生效。"
            : "目标应用存在运行中实例。请先保存应用内的未保存工作后再选择处理方式。";

        HotAttachButton.Visibility = allowHotAttach && pids.Length > 0 ? Visibility.Visible : Visibility.Collapsed;
        RestartButton.Visibility = pids.Length > 0 ? Visibility.Visible : Visibility.Collapsed;
        OpenExistingButton.Visibility = allowOpenExisting ? Visibility.Visible : Visibility.Collapsed;
    }

    private void RestartClick(object sender, RoutedEventArgs e)
    {
        Choice = RunningConflictChoice.TerminateAndRestart;
        DialogResult = true;
    }

    private void HotAttachClick(object sender, RoutedEventArgs e)
    {
        Choice = RunningConflictChoice.HotAttach;
        DialogResult = true;
    }

    private void OpenExistingClick(object sender, RoutedEventArgs e)
    {
        Choice = RunningConflictChoice.OpenExisting;
        DialogResult = true;
    }
}

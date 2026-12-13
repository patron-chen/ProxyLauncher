using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Interop;

namespace ProxyLauncherGui;

// 纯 Win32 Shell_NotifyIconW 托盘管理器，零 WinForms 依赖
internal sealed class TrayIconManager : IDisposable
{
    private const int WmUser = 0x0400;
    private const int WmTrayCallback = WmUser + 0x101;
    private const int WmLButtonUp = 0x0202;
    private const int WmLButtonDblClk = 0x0203;
    private const int WmRButtonUp = 0x0205;

    private const uint NimAdd = 0x00000000;
    private const uint NimModify = 0x00000001;
    private const uint NimDelete = 0x00000002;

    private const uint NifMessage = 0x00000001;
    private const uint NifIcon = 0x00000002;
    private const uint NifTip = 0x00000004;

    private readonly Window _window;
    private readonly Action _onShow;
    private readonly Action _onExit;
    private readonly ContextMenu _menu;
    private readonly MenuItem _statusItem;
    private HwndSource? _source;
    private IntPtr _iconHandle;
    private bool _added;
    private bool _disposed;

    public TrayIconManager(Window window, Action onShow, Action onExit)
    {
        _window = window;
        _onShow = onShow;
        _onExit = onExit;

        _statusItem = new MenuItem { Header = "透明代理待命中", IsEnabled = false };
        var showItem = new MenuItem { Header = "打开应用启动器" };
        showItem.Click += (_, _) => _onShow();
        var exitItem = new MenuItem { Header = "退出应用启动器" };
        exitItem.Click += (_, _) => _onExit();

        _menu = new ContextMenu();
        _menu.Items.Add(_statusItem);
        _menu.Items.Add(new Separator());
        _menu.Items.Add(showItem);
        _menu.Items.Add(exitItem);
    }

    public void Initialize()
    {
        if (_added)
        {
            return;
        }
        var helper = new WindowInteropHelper(_window);
        if (helper.Handle == IntPtr.Zero)
        {
            helper.EnsureHandle();
        }
        _source = HwndSource.FromHwnd(helper.Handle);
        _source?.AddHook(WndProc);

        var exePath = Environment.ProcessPath ?? string.Empty;
        _iconHandle = ExtractIconW(IntPtr.Zero, exePath, 0);
        if (_iconHandle == IntPtr.Zero || _iconHandle == (IntPtr)1)
        {
            _iconHandle = LoadIconW(IntPtr.Zero, (IntPtr)32512); // IDI_APPLICATION
        }

        var data = CreateData(helper.Handle, "应用启动器 · 混合透明代理");
        _added = Shell_NotifyIconW(NimAdd, ref data);
    }

    public void UpdateSummary(int activeManagedCount)
    {
        var tip = activeManagedCount > 0
            ? $"应用启动器 · {activeManagedCount} 个进程受管"
            : "应用启动器 · 混合透明代理";
        _statusItem.Header = activeManagedCount > 0
            ? $"活跃受管进程：{activeManagedCount} 个"
            : "暂无活跃透明代理进程";

        if (!_added)
        {
            return;
        }
        var handle = new WindowInteropHelper(_window).Handle;
        if (handle == IntPtr.Zero)
        {
            return;
        }
        var data = CreateData(handle, tip);
        Shell_NotifyIconW(NimModify, ref data);
    }

    private NotifyIconData CreateData(IntPtr hwnd, string tip)
    {
        return new NotifyIconData
        {
            cbSize = (uint)Marshal.SizeOf<NotifyIconData>(),
            hWnd = hwnd,
            uID = 1,
            uFlags = NifMessage | NifIcon | NifTip,
            uCallbackMessage = WmTrayCallback,
            hIcon = _iconHandle,
            szTip = tip.Length > 127 ? tip[..127] : tip
        };
    }

    private IntPtr WndProc(IntPtr hwnd, int msg, IntPtr wParam, IntPtr lParam, ref bool handled)
    {
        if (msg == WmTrayCallback)
        {
            var eventId = lParam.ToInt32();
            if (eventId is WmLButtonDblClk or WmLButtonUp)
            {
                _onShow();
                handled = true;
            }
            else if (eventId == WmRButtonUp)
            {
                SetForegroundWindow(hwnd);
                _menu.IsOpen = true;
                handled = true;
            }
        }
        return IntPtr.Zero;
    }

    public void Dispose()
    {
        if (_disposed)
        {
            return;
        }
        _disposed = true;
        if (_added)
        {
            var handle = new WindowInteropHelper(_window).Handle;
            if (handle != IntPtr.Zero)
            {
                var data = CreateData(handle, string.Empty);
                Shell_NotifyIconW(NimDelete, ref data);
            }
            _added = false;
        }
        _source?.RemoveHook(WndProc);
        if (_iconHandle != IntPtr.Zero)
        {
            DestroyIcon(_iconHandle);
            _iconHandle = IntPtr.Zero;
        }
    }

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    private struct NotifyIconData
    {
        public uint cbSize;
        public IntPtr hWnd;
        public uint uID;
        public uint uFlags;
        public uint uCallbackMessage;
        public IntPtr hIcon;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 128)]
        public string szTip;
    }

    [DllImport("shell32.dll", CharSet = CharSet.Unicode)]
    private static extern bool Shell_NotifyIconW(uint dwMessage, ref NotifyIconData lpData);

    [DllImport("shell32.dll", CharSet = CharSet.Unicode)]
    private static extern IntPtr ExtractIconW(IntPtr hInst, string lpszExeFileName, uint nIconIndex);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern IntPtr LoadIconW(IntPtr hInstance, IntPtr lpIconName);

    [DllImport("user32.dll")]
    private static extern bool DestroyIcon(IntPtr hIcon);

    [DllImport("user32.dll")]
    private static extern bool SetForegroundWindow(IntPtr hWnd);
}

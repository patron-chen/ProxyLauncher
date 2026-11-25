using System.IO;
using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Interop;
using System.Windows.Media.Imaging;

namespace ProxyLauncherGui;

internal static class IconImages
{
    public static byte[] ReadCustom(string path)
    {
        using var file = File.OpenRead(path);
        var frame = ReadFrame(file);
        double scale = Math.Min(1, 256.0 / Math.Max(frame.PixelWidth, frame.PixelHeight));
        BitmapSource bitmap = scale < 1
            ? new TransformedBitmap(frame, new System.Windows.Media.ScaleTransform(scale, scale))
            : frame;
        var encoder = new PngBitmapEncoder();
        encoder.Frames.Add(BitmapFrame.Create(bitmap));
        using var output = new MemoryStream();
        encoder.Save(output);
        return output.ToArray();
    }

    public static BitmapSource FromBytes(byte[] bytes)
    {
        using var stream = new MemoryStream(bytes, writable: false);
        return ReadFrame(stream);
    }

    public static async Task<BitmapSource?> AutomaticAsync(string? executable, InstalledApp? app)
    {
        var fromExe = await Task.Run(() => FromExecutable(executable));
        if (fromExe is not null || app is null)
        {
            return fromExe;
        }

        try
        {
            var logo = app.Entry.DisplayInfo.GetLogo(new Windows.Foundation.Size(96, 96));
            using var stream = await logo.OpenReadAsync();
            using var file = stream.AsStreamForRead();
            return ReadFrame(file);
        }
        catch (Exception error) when (error is COMException or UnauthorizedAccessException or IOException or NotSupportedException)
        {
            return null;
        }
    }

    private static BitmapSource? FromExecutable(string? path)
    {
        if (path is null || !File.Exists(path))
        {
            return null;
        }

        ExtractIconEx(path, 0, out var icon, IntPtr.Zero, 1);
        if (icon == IntPtr.Zero)
        {
            return null;
        }

        try
        {
            var bitmap = Imaging.CreateBitmapSourceFromHIcon(icon, Int32Rect.Empty, BitmapSizeOptions.FromEmptyOptions());
            bitmap.Freeze();
            return bitmap;
        }
        finally
        {
            DestroyIcon(icon);
        }
    }

    private static BitmapFrame ReadFrame(Stream stream)
    {
        var decoder = BitmapDecoder.Create(stream, BitmapCreateOptions.PreservePixelFormat, BitmapCacheOption.OnLoad);
        var frame = decoder.Frames.MaxBy(frame => (long)frame.PixelWidth * frame.PixelHeight)
            ?? throw new InvalidDataException("图标文件没有可用的图像。");
        frame.Freeze();
        return frame;
    }

    [DllImport("shell32.dll", EntryPoint = "ExtractIconExW", CharSet = CharSet.Unicode)]
    private static extern uint ExtractIconEx(string file, int index, out IntPtr large, IntPtr small, uint count);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool DestroyIcon(IntPtr icon);
}

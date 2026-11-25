# 应用启动器

Windows x64 桌面快捷栏。双击 `ProxyLauncherGui.exe`，添加 EXE 或从当前用户的商店应用中选择。点击卡片启动，拖到另一张卡片可调整顺序，拖到翻页按钮可移到相邻页。卡片右上角的菜单也可编辑、移动或移除。

- 图标优先从 EXE 提取，再选用商店标志或通用图标。支持自选 ICO、PNG 和恢复自动图标。
- 在「设置」中编辑默认代理、IANA 时区、BCP-47 语言及快捷栏行列。每个应用可逐项继承、自定义或关闭。代理支持 HTTP、HTTPS、SOCKS5，`主机:端口` 按 HTTP 处理。
- 设置、布局和自选图标保存在 `%LOCALAPPDATA%\ProxyLauncherGui\settings.json`。

## 启动设置

- 普通 EXE 接收进程级配置。独立安装版的原生时区和语言适配面向 x64 目标，其他架构使用应用支持的环境值。Chromium 或 Electron 应用可在「启动参数」中启用兼容模式。
- 「严格子进程注入」对应 `strictChildInjection`，默认开启。独立 EXE 可继承或覆盖。开启时，无法应用原生时区或语言设置的子进程会被终止。关闭时子进程继续运行，并保留环境变量。
- 商店应用通过 AUMID 定位当前已注册的版本。可验证入口的桌面 MSIX 接收进程环境。已适配的商店版 ChatGPT 和 Claude 保留页面时区、语言支持。「系统启动」卡片由 Windows 激活。
- 代理作用取决于应用的网络实现。商店应用已在运行时，可从启动器提示中打开现有窗口。要应用新配置，请完全退出应用后从启动器重新打开。应用参数每行一项，直接填写包含空格的值。

## 一键打包

双击 `package.bat`。脚本构建并校验 Windows x64 ZIP，在 `dist` 中生成 `ProxyLauncherGui-win-x64.zip` 和同名 `.sha256` 文件。解压后双击 `ProxyLauncherGui/ProxyLauncherGui.exe`。

通过 `package.bat -Output "dist\自定义名称.zip"` 指定文件名，相对路径以项目根目录为基准。

## 构建与验证

构建和打包需要 .NET 10 SDK、Go、MSVC x64 工具和 Windows SDK。运行需要 .NET 10 Desktop Runtime x64 和 Visual C++ x64 Redistributable。直接构建的程序位于 `dist/ProxyLauncherGui`。

```bat
build.bat
tools\test-engine.bat
engine\tools\test-native-spoof.bat
```

可用 `engine\tools\generate-windows-zones.bat` 更新时区表，并通过 `engine\build.bat -Icon 文件.png` 生成带自选图标的启动核心。

Go 启动核心来自 `codex-proxy-launcher` 的 `3912c2235c623622958fe379c4b0a0f7ebee306d`。其第三方许可记录在 [engine/THIRD_PARTY_NOTICES.md](engine/THIRD_PARTY_NOTICES.md)。

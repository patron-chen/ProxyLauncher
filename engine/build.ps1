param(
    [string]$Output = "ProxyLauncher.exe",
    [string]$Icon = "assets/icons/proxy-color.ico",
    [ValidateSet("", "ChatGPT", "codex", "claude")][string]$App = ""
)

$ErrorActionPreference = "Stop"
Import-Module (Join-Path $PSScriptRoot 'tools\build\Launcher.Build.psm1') -Force
$context = New-LauncherBuildContext
Build-LauncherExecutable -Context $context -Output $Output -Icon $Icon -App $App

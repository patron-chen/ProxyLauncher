param(
    [string]$OutputDirectory = (Join-Path $PSScriptRoot 'dist\ProxyLauncherGui')
)

$ErrorActionPreference = 'Stop'
$output = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputDirectory)
$engine = Join-Path $PSScriptRoot 'engine'
$engineOutput = Join-Path $output 'engine'
$licenses = Join-Path $output 'licenses'
[void][IO.Directory]::CreateDirectory($engineOutput)
[void][IO.Directory]::CreateDirectory($licenses)

& dotnet publish (Join-Path $PSScriptRoot 'ui\ProxyLauncherGui.csproj') -c Release -r win-x64 --self-contained false -o $output
if ($LASTEXITCODE -ne 0)
{
    throw 'WPF publish failed.'
}

$previousGoOs = $env:GOOS
$previousGoArch = $env:GOARCH
try
{
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    & (Join-Path $engine 'build.ps1') -Output (Join-Path $engineOutput 'ProxyLaunchEngine.exe')
    Push-Location $engine
    try
    {
        $websocketModule = & go list -m -f '{{.Dir}}' github.com/gorilla/websocket
        if ($LASTEXITCODE -ne 0 -or -not $websocketModule)
        {
            throw 'Gorilla WebSocket license location is unavailable.'
        }
    }
    finally
    {
        Pop-Location
    }
}
finally
{
    $env:GOOS = $previousGoOs
    $env:GOARCH = $previousGoArch
}

Copy-Item -LiteralPath (Join-Path $engine 'THIRD_PARTY_NOTICES.md') -Destination $output
Copy-Item -LiteralPath (Join-Path $engine 'native\third_party\minhook\LICENSE.txt') -Destination (Join-Path $licenses 'MinHook.txt')
Copy-Item -LiteralPath (Join-Path $engine 'data\LICENSE.txt') -Destination (Join-Path $licenses 'Unicode.txt')
Copy-Item -LiteralPath (Join-Path $websocketModule 'LICENSE') -Destination (Join-Path $licenses 'Gorilla-WebSocket.txt') -Force
Write-Host "Launch: $(Join-Path $output 'ProxyLauncherGui.exe')"

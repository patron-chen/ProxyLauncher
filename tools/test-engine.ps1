param(
    [string]$OutputDirectory = (Join-Path $PSScriptRoot '..\dist\ProxyLauncherGui')
)

$ErrorActionPreference = 'Stop'
$engine = Join-Path $OutputDirectory 'engine\ProxyLaunchEngine.exe'
$build = Join-Path $PSScriptRoot '..\engine\native\build'
$probe = (Resolve-Path -LiteralPath (Join-Path $build 'spoof-probe.exe')).Path
$scratch = Join-Path $build "probe results $([Guid]::NewGuid().ToString('N'))"
[void][IO.Directory]::CreateDirectory($scratch)

function Invoke-Probe($name, $values, [bool]$direct = $false)
{
    $output = [IO.Path]::GetFullPath((Join-Path $scratch "$name.json"))
    if ($direct)
    {
        & $probe '--result' $output
        if ($LASTEXITCODE -ne 0) { throw 'Could not start baseline probe.' }
    }
    else
    {
        $request = @{
            operation = 'launch'
            executable = $probe
            values = $values
            arguments = @('--result', $output)
        } | ConvertTo-Json -Depth 4 -Compress
        $reply = ($request | & $engine '--gui-request' | Out-String) | ConvertFrom-Json
        if ($LASTEXITCODE -ne 0 -or $reply.error) { throw "Launch failed: $($reply.error)" }
    }

    $timeout = [Diagnostics.Stopwatch]::StartNew()
    while ($timeout.Elapsed.TotalSeconds -lt 8)
    {
        if (Test-Path -LiteralPath $output)
        {
            $data = Get-Content -LiteralPath $output -Raw
            if ($data -and $data.TrimEnd().EndsWith('}'))
            {
                return $data | ConvertFrom-Json
            }
        }
        Start-Sleep -Milliseconds 100
    }
    throw "No probe output: $name"
}

$originalAppData = $env:LOCALAPPDATA
$originalProxy = $env:HTTPS_PROXY
try
{
    $env:LOCALAPPDATA = $scratch
    $env:HTTPS_PROXY = 'http://127.0.0.1:9999'
    $baseline = Invoke-Probe 'baseline' $null -direct $true
    $default = Invoke-Probe 'default' @{ proxy = 'socks5://127.0.0.1:1080'; timezone = 'America/Los_Angeles'; language = 'en-US' }
    $custom = Invoke-Probe 'custom' @{ proxy = 'http://127.0.0.1:8888'; timezone = 'Europe/London'; language = 'en-GB'; strictChildInjection = $false }
    $off = Invoke-Probe 'off' @{ proxy = ''; timezone = ''; language = '' }

    if ($default.proxy -ne 'socks5://127.0.0.1:1080' -or $default.timezoneKey -ne 'Pacific Standard Time' -or
        $default.winterLocalHour -ne 4 -or $default.summerLocalHour -ne 5 -or $default.userLocale -ne 'en-US' -or
        $default.strictChildInjection -ne '1')
    {
        throw 'Default values did not reach the probe.'
    }
    if ($custom.proxy -ne 'http://127.0.0.1:8888' -or $custom.timezoneKey -ne 'GMT Standard Time' -or
        $custom.winterLocalHour -ne 12 -or $custom.summerLocalHour -ne 13 -or $custom.userLocale -ne 'en-GB' -or
        $custom.strictChildInjection -ne '0')
    {
        throw 'Custom values did not reach the probe.'
    }
    if ($off.proxy -ne '' -or $off.timezoneKey -ne $baseline.timezoneKey -or $off.userLocale -ne $baseline.userLocale)
    {
        throw 'Disabled values did not restore the process defaults.'
    }

    Write-Host 'Launch probe passed: default, custom, and disabled settings.'
}
finally
{
    $env:LOCALAPPDATA = $originalAppData
    $env:HTTPS_PROXY = $originalProxy
}

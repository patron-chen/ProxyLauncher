$ErrorActionPreference = "Stop"

$root = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$launcher = Join-Path $root 'native\build\test-launcher.exe'
$probe = Join-Path $root 'native\build\spoof-probe.exe'

& (Join-Path $root 'build.ps1') -Output $launcher
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

$cases = @(
    @{ Timezone = 'America/New_York'; Language = 'en-US'; Zone = 'Eastern Standard Time'; Winter = 7; Summer = 8 },
    @{ Timezone = 'Asia/Hong_Kong'; Language = 'zh-HK'; Zone = 'China Standard Time'; Winter = 20; Summer = 20 },
    @{ Timezone = 'Europe/London'; Language = 'en-GB'; Zone = 'GMT Standard Time'; Winter = 12; Summer = 13 }
)

$failOpenConfig = Join-Path $root 'native\build\probe-fail-open.json'
[IO.File]::WriteAllText($failOpenConfig, '{"apps":{"probe":{"strictChildInjection":false}}}' + "`r`n", [Text.UTF8Encoding]::new($false))

foreach ($strict in @($true, $false)) {
    foreach ($case in $cases) {
        $arguments = @('--app', 'probe', '--app-path', $probe, '--wait', '--timezone', $case.Timezone, '--language', $case.Language)
        if (-not $strict) { $arguments += @('--config', $failOpenConfig) }
        $output = & $launcher @arguments 2>&1 | Out-String
        if ($LASTEXITCODE -ne 0) { throw $output }
        $results = @([regex]::Matches($output, '(?ms)^\{\r?\n.*?^\}') | ForEach-Object { $_.Value | ConvertFrom-Json })
        if ($results.Count -ne 2 -or @($results | Where-Object processRole -eq 'parent').Count -ne 1 -or @($results | Where-Object processRole -eq 'child').Count -ne 1) {
            throw "Probe must report exactly one parent and one child: $output"
        }
        foreach ($result in $results) {
            if ($result.timezoneKey -ne $case.Zone -or $result.winterLocalHour -ne $case.Winter -or $result.summerLocalHour -ne $case.Summer -or $result.userLocale -ne $case.Language -or $result.systemLocale -ne $case.Language) {
                throw "Probe $($result.processRole) mismatch for $($case.Timezone): $output"
            }
        }
        Write-Host "Passed parent + child: $($case.Timezone) + $($case.Language), strictChildInjection=$strict"
    }
}

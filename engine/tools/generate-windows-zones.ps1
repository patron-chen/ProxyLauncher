param(
    [string]$InputPath = (Join-Path $PSScriptRoot "..\data\windowsZones.xml"),
    [string]$OutputPath = (Join-Path $PSScriptRoot "..\internal\options\windows_zones_generated.go")
)

$ErrorActionPreference = "Stop"
[xml]$document = Get-Content -Raw -LiteralPath $InputPath
$mapping = @{}

foreach ($zone in $document.supplementalData.windowsZones.mapTimezones.mapZone) {
    foreach ($name in ([string]$zone.type -split ' ')) {
        if (-not $name) { continue }
        $candidate = [pscustomobject]@{
            Other = [string]$zone.other
            Territory = [string]$zone.territory
        }
        if (-not $mapping.ContainsKey($name) -or
            ($mapping[$name].Territory -eq '001' -and $candidate.Territory -ne '001')) {
            $mapping[$name] = $candidate
        }
    }
}

$lines = [System.Collections.Generic.List[string]]::new()
$lines.Add('// Code generated from data/windowsZones.xml; DO NOT EDIT.')
$lines.Add('package options')
$lines.Add('')
$lines.Add('var generatedWindowsZones = map[string]windowsZone{')
# Keep generated source ordering independent of the host culture.
[string[]]$zoneNames = $mapping.Keys
[Array]::Sort($zoneNames, [StringComparer]::Ordinal)
foreach ($name in $zoneNames) {
    $key = $name.Replace('\', '\\').Replace('"', '\"')
    $other = $mapping[$name].Other.Replace('\', '\\').Replace('"', '\"')
    $territory = $mapping[$name].Territory.Replace('\', '\\').Replace('"', '\"')
    $lines.Add(('    "{0}": {{Other: "{1}", Territory: "{2}"}},' -f $key, $other, $territory))
}
$lines.Add('}')
[IO.File]::WriteAllLines((Resolve-Path (Split-Path $OutputPath)).Path + '\' + (Split-Path $OutputPath -Leaf), $lines, [Text.UTF8Encoding]::new($false))

$gofmt = (Get-Command gofmt -ErrorAction SilentlyContinue).Source
if ($gofmt) {
    & $gofmt -w $OutputPath
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}

# gofmt emits LF; project-owned Windows sources use CRLF.
$text = [IO.File]::ReadAllText($OutputPath).Replace("`r`n", "`n").Replace("`n", "`r`n")
[IO.File]::WriteAllText($OutputPath, $text, [Text.UTF8Encoding]::new($false))

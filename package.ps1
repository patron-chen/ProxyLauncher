param(
    [ValidateNotNullOrEmpty()]
    [string]$Output = 'dist\ProxyLauncherGui-win-x64.zip'
)

$ErrorActionPreference = 'Stop'

function Publish-PackageFile([string]$Source, [string]$Destination)
{
    if ([IO.File]::Exists($Destination))
    {
        [IO.File]::Replace($Source, $Destination, [NullString]::Value)
    }
    else
    {
        [IO.File]::Move($Source, $Destination)
    }
}

if (-not [IO.Path]::IsPathRooted($Output))
{
    $Output = Join-Path $PSScriptRoot $Output
}
$outputPath = [IO.Path]::GetFullPath($Output)
if ([IO.Path]::GetExtension($outputPath) -ine '.zip')
{
    throw 'The package output must have a .zip extension.'
}

Push-Location (Join-Path $PSScriptRoot 'engine')
try
{
    # Packaging runs the automated suite without the installed-app smoke test.
    & go test -skip '^TestInstalledPackageDebugLaunch$' ./...
    if ($LASTEXITCODE -ne 0) { throw 'Go regression tests failed.' }
    & go vet ./...
    if ($LASTEXITCODE -ne 0) { throw 'Go static checks failed.' }
}
finally
{
    Pop-Location
}

$packageId = [Guid]::NewGuid().ToString('N')
$payload = Join-Path $PSScriptRoot "engine\native\build\package-$packageId\ProxyLauncherGui"
& (Join-Path $PSScriptRoot 'build.ps1') -OutputDirectory $payload
foreach ($name in 'README.md', 'CHANGELOG.md')
{
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot $name) -Destination $payload
}

$files = @(
    'ProxyLauncherGui.exe'
    'ProxyLauncherGui.dll'
    'ProxyLauncherGui.deps.json'
    'ProxyLauncherGui.runtimeconfig.json'
    'Microsoft.Windows.SDK.NET.dll'
    'WinRT.Runtime.dll'
    'engine/ProxyLaunchEngine.exe'
    'README.md'
    'CHANGELOG.md'
    'THIRD_PARTY_NOTICES.md'
    'licenses/Gorilla-WebSocket.txt'
    'licenses/MinHook.txt'
    'licenses/Unicode.txt'
)

Add-Type -AssemblyName System.IO.Compression
Add-Type -AssemblyName System.IO.Compression.FileSystem
$outputDirectory = [IO.Path]::GetDirectoryName($outputPath)
[void][IO.Directory]::CreateDirectory($outputDirectory)
$candidate = Join-Path $outputDirectory ".package-$packageId.zip"
$candidateHash = $candidate + '.sha256'
try
{
    $archive = [IO.Compression.ZipFile]::Open($candidate, [IO.Compression.ZipArchiveMode]::Create)
    try
    {
        foreach ($file in $files)
        {
            $source = Join-Path $payload $file
            [void][IO.Compression.ZipFileExtensions]::CreateEntryFromFile(
                $archive, $source, "ProxyLauncherGui/$file", [IO.Compression.CompressionLevel]::Optimal)
        }
    }
    finally
    {
        $archive.Dispose()
    }

    $archive = [IO.Compression.ZipFile]::OpenRead($candidate)
    try
    {
        if ($archive.Entries.Count -ne $files.Count) { throw 'Unexpected number of ZIP entries.' }
        foreach ($file in $files)
        {
            $entry = $archive.GetEntry("ProxyLauncherGui/$file")
            if ($null -eq $entry) { throw "Missing ZIP entry: $file" }
            $stream = $entry.Open()
            try
            {
                $packed = (Get-FileHash -InputStream $stream -Algorithm SHA256).Hash
            }
            finally
            {
                $stream.Dispose()
            }

            $source = (Get-FileHash -LiteralPath (Join-Path $payload $file) -Algorithm SHA256).Hash
            if ($packed -ne $source) { throw "ZIP content hash mismatch: $file" }
        }
    }
    finally
    {
        $archive.Dispose()
    }

    # Publish only the verified ZIP and the checksum computed from those same bytes.
    $hash = (Get-FileHash -LiteralPath $candidate -Algorithm SHA256).Hash
    $checksum = "$hash  $([IO.Path]::GetFileName($outputPath))`r`n"
    [IO.File]::WriteAllText($candidateHash, $checksum, [Text.UTF8Encoding]::new($false))
    Publish-PackageFile $candidate $outputPath
    Publish-PackageFile $candidateHash ($outputPath + '.sha256')
}
finally
{
    [IO.File]::Delete($candidate)
    [IO.File]::Delete($candidateHash)
}

Write-Host "Package: $outputPath"
Write-Host "SHA-256: $outputPath.sha256"
Write-Host "Verified $($files.Count) ZIP entries."

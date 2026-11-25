$ErrorActionPreference = "Stop"
Import-Module (Join-Path $PSScriptRoot "..\icons\Launcher.Icons.psm1") -Force
$script:LauncherRoot = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..'))

function Import-VisualStudioEnvironment {
    $installation = ""
    foreach ($edition in @("Enterprise", "Professional", "Community", "BuildTools")) {
        $candidate = Join-Path ${env:ProgramFiles} "Microsoft Visual Studio\2022\$edition"
        if (Test-Path -LiteralPath (Join-Path $candidate "Common7\Tools\VsDevCmd.bat")) {
            $installation = $candidate
            break
        }
    }
    if (-not $installation) {
        $vswhere = Join-Path ${env:ProgramFiles(x86)} "Microsoft Visual Studio\Installer\vswhere.exe"
        if (-not (Test-Path -LiteralPath $vswhere)) {
            throw "Visual Studio C++ x64 tools are not installed"
        }
        $installation = & $vswhere -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath
    }
    if (-not $installation) {
        throw "Visual Studio C++ x64 tools are not installed"
    }
    $vsdev = Join-Path $installation "Common7\Tools\VsDevCmd.bat"
    $previousErrorActionPreference = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    $lines = & $env:ComSpec /d /v:on /s /c "`"$vsdev`" -no_logo -arch=x64 -host_arch=x64 && echo PATH=!PATH!&& echo INCLUDE=!INCLUDE!&& echo LIB=!LIB!&& echo LIBPATH=!LIBPATH!" 2>$null
    $vsDevCmdExitCode = $LASTEXITCODE
    $ErrorActionPreference = $previousErrorActionPreference
    if ($vsDevCmdExitCode -ne 0) {
        throw "failed to initialize Visual Studio build environment"
    }
    foreach ($line in $lines) {
        if ($line -match '^([^=]+)=(.*)$') {
            [Environment]::SetEnvironmentVariable($matches[1], $matches[2], 'Process')
        }
    }
}

function Build-NativeArtifacts {
    Import-VisualStudioEnvironment
    $root = $script:LauncherRoot
    $native = Join-Path $root "native"
    $build = Join-Path $native "build"
    New-Item -ItemType Directory -Force -Path $build | Out-Null

    $include = Join-Path $native "third_party\minhook\include"
    $source = Join-Path $native "third_party\minhook\src"
    $common = @('/nologo', '/c', '/O2', '/MD', '/DUNICODE', '/D_UNICODE', "/I$include", "/I$source", "/I$(Join-Path $source 'hde')")
    $objects = @()
    $sources = @(
        (Join-Path $source 'buffer.c'),
        (Join-Path $source 'hook.c'),
        (Join-Path $source 'trampoline.c'),
        (Join-Path $source 'hde\hde64.c')
    )
    foreach ($file in $sources) {
        $object = Join-Path $build (([IO.Path]::GetFileNameWithoutExtension($file)) + '.obj')
        & cl.exe @common "/Fo$object" $file | Out-Host
        if ($LASTEXITCODE -ne 0) { throw "failed to compile $file" }
        $objects += $object
    }

    $spoofObject = Join-Path $build 'locale_spoof.obj'
    & cl.exe @common '/EHsc' "/Fo$spoofObject" (Join-Path $native 'locale_spoof.cpp') | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "failed to compile locale_spoof.cpp" }
    $dll = Join-Path $root 'locale-spoof-x64.dll'
    & link.exe /nologo /DLL "/OUT:$dll" $spoofObject @objects kernel32.lib user32.lib advapi32.lib | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "failed to link locale-spoof-x64.dll" }

    $probe = Join-Path $build 'spoof-probe.exe'
    $probeObject = Join-Path $build 'spoof_probe.obj'
    & cl.exe /nologo /O2 /MD /EHsc /std:c++17 /DUNICODE /D_UNICODE (Join-Path $native 'spoof_probe.cpp') "/Fo$probeObject" "/Fe$probe" | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "failed to build spoof-probe.exe" }

    $resourceEmbedder = Join-Path $build 'resource-embedder.exe'
    $resourceObject = Join-Path $build 'resource_embedder.obj'
    & cl.exe /nologo /O2 /MD /EHsc /DUNICODE /D_UNICODE (Join-Path $native 'resource_embedder.cpp') "/Fo$resourceObject" "/Fe$resourceEmbedder" | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "failed to build resource-embedder.exe" }
    return [pscustomobject]@{ Root = $root; BuildDirectory = $build; SpoofDLL = $dll; ResourceEmbedder = $resourceEmbedder }
}


function Get-LauncherGo {
    $go = (Get-Command go -ErrorAction SilentlyContinue).Source
    if (-not $go) {
        $defaultGo = "C:\Program Files\Go\bin\go.exe"
        if (Test-Path -LiteralPath $defaultGo) {
            $go = $defaultGo
        }
    }
    if (-not $go) {
        throw "go.exe not found"
    }
    return $go
}

function Resolve-IconPath {
    param([string]$IconInput)

    $candidate = $IconInput
    if (-not (Test-Path -LiteralPath $candidate)) {
        $candidate = Join-Path $script:LauncherRoot $IconInput
    }
    if (-not (Test-Path -LiteralPath $candidate)) {
        $candidate = Join-Path (Join-Path $script:LauncherRoot 'assets\icons') $IconInput
    }
    $iconPath = (Resolve-Path -LiteralPath $candidate).Path
    $extension = [System.IO.Path]::GetExtension($iconPath).ToLowerInvariant()
    if ($extension -eq ".ico") {
        return $iconPath
    }
    if ($extension -eq ".png") {
        $iconBuild = Join-Path $script:LauncherRoot 'native\build\icons'
        New-Item -ItemType Directory -Force -Path $iconBuild | Out-Null
        $hash = (Get-FileHash -LiteralPath $iconPath -Algorithm SHA256).Hash.Substring(0, 16)
        $icoPath = Join-Path $iconBuild ([IO.Path]::GetFileNameWithoutExtension($iconPath) + "-$hash.ico")
        Convert-PngToIco -PngPath $iconPath -IcoPath $icoPath
        return $icoPath
    }
    throw "Unsupported icon file type: $extension"
}

function Resolve-BuiltInApp {
    param(
        [string]$OutputPath,
        [string]$AppInput
    )

    if ($AppInput) {
        if ($AppInput -ieq "ChatGPT") { return "codex" }
        return $AppInput
    }

    $name = [System.IO.Path]::GetFileNameWithoutExtension($OutputPath).ToLowerInvariant()
    if ($name -eq "chatgpt") { return "codex" }
    if ($name -eq "codex" -or $name -eq "claude") {
        return $name
    }

    return ""
}

function New-LauncherBuildContext {
    $go = Get-LauncherGo
    $context = Build-NativeArtifacts
    $context | Add-Member -NotePropertyName Go -NotePropertyValue $go
    return $context
}

function Build-LauncherExecutable {
    param(
        [Parameter(Mandatory)]$Context,
        [string]$Output = "ProxyLauncher.exe",
        [string]$Icon = "assets/icons/proxy-color.ico",
        [ValidateSet("", "ChatGPT", "codex", "claude")][string]$App = ""
    )
    $outputPath = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Output)
    $builtInApp = Resolve-BuiltInApp -OutputPath $outputPath -AppInput $App
    $linkFlags = "-H=windowsgui"
    if ($builtInApp) { $linkFlags += " -X main.builtInDefaultApp=$builtInApp" }
    Push-Location $Context.Root
    try {
        & $Context.Go build -buildvcs=false -o $outputPath -ldflags $linkFlags . | Out-Host
        if ($LASTEXITCODE -ne 0) { throw "Go launcher build failed" }
    } finally { Pop-Location }
    $iconPath = Resolve-IconPath $Icon
    & $Context.ResourceEmbedder $outputPath $iconPath $Context.SpoofDLL | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "failed to embed icon and spoof DLL resources" }
    Write-Host "Built $outputPath with icon $iconPath and embedded spoof DLL $($Context.SpoofDLL)"
}

Export-ModuleMember -Function New-LauncherBuildContext, Build-LauncherExecutable

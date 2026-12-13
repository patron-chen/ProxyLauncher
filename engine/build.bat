@echo off
setlocal DisableDelayedExpansion
set "ROOT=%~dp0"
set "OUTPUT=ProxyLauncher.exe"
set "ICON=assets\icons\proxy-color.ico"
set "APP="

:options
if "%~1"=="" goto build
if "%~2"=="" goto usage
if /i "%~1"=="-Output" (
    set "OUTPUT=%~2"
) else if /i "%~1"=="-Icon" (
    set "ICON=%~2"
) else if /i "%~1"=="-App" (
    if /i not "%~2"=="ChatGPT" if /i not "%~2"=="codex" if /i not "%~2"=="claude" goto usage
    set "APP=%~2"
) else (
    goto usage
)
shift /1
shift /1
goto options

:build
for %%F in ("%OUTPUT%") do (
    set "OUTPUT=%%~fF"
    if not defined APP set "APP=%%~nF"
)
set "BUILTIN_APP="
if /i "%APP%"=="ChatGPT" set "BUILTIN_APP=codex"
if /i "%APP%"=="codex" set "BUILTIN_APP=codex"
if /i "%APP%"=="claude" set "BUILTIN_APP=claude"
set "LINK_FLAGS=-H=windowsgui"
if defined BUILTIN_APP set "LINK_FLAGS=%LINK_FLAGS% -X main.builtInDefaultApp=%BUILTIN_APP%"

set "ICON_PATH=%ICON%"
if not exist "%ICON_PATH%" set "ICON_PATH=%ROOT%%ICON%"
if not exist "%ICON_PATH%" set "ICON_PATH=%ROOT%assets\icons\%ICON%"
if not exist "%ICON_PATH%" (
    >&2 echo Could not find icon "%ICON%".
    exit /b 1
)
for %%F in ("%ICON_PATH%") do (
    set "ICON_PATH=%%~fF"
    set "ICON_EXT=%%~xF"
)
if /i not "%ICON_EXT%"==".png" if /i not "%ICON_EXT%"==".ico" (
    >&2 echo Icon must be a PNG or ICO file.
    exit /b 1
)

where.exe go.exe >nul 2>&1
if errorlevel 1 set "PATH=%ProgramFiles%\Go\bin;%PATH%"
where.exe go.exe >nul 2>&1 || exit /b 1
set "GOOS=windows"
set "GOARCH=amd64"
call "%ROOT%tools\build\Launcher.Build.bat" || exit /b 1
if /i "%ICON_EXT%"==".png" (
    for %%F in ("%OUTPUT%") do set "GENERATED_ICON=%ROOT%native\build\icons\%%~nF.ico"
    goto convertIcon
)
goto buildLauncher

:convertIcon
call "%ROOT%tools\icons\Launcher.Icons.bat" "%ICON_PATH%" "%GENERATED_ICON%" || exit /b 1
set "ICON_PATH=%GENERATED_ICON%"

:buildLauncher
pushd "%ROOT%" || exit /b 1
go build -buildvcs=false -o "%OUTPUT%" -ldflags "%LINK_FLAGS%" . || goto buildError
"%ROOT%native\build\resource-embedder.exe" "%OUTPUT%" "%ICON_PATH%" "%ROOT%proxy-hook-x64.dll" || goto buildError
for %%F in ("%OUTPUT%") do set "OUT_DIR=%%~dpF"
copy /y "%ROOT%proxy-hook-x64.dll" "%OUT_DIR%" >nul || goto buildError
copy /y "%ROOT%proxy-hook-x86.dll" "%OUT_DIR%" >nul || goto buildError
copy /y "%ROOT%proxy-injector-x64.exe" "%OUT_DIR%" >nul || goto buildError
copy /y "%ROOT%proxy-injector-x86.exe" "%OUT_DIR%" >nul || goto buildError
popd
echo Built "%OUTPUT%" with x64/x86 Detours hook DLLs and native injectors.
exit /b 0

:buildError
popd
exit /b 1

:usage
>&2 echo Usage: build.bat [-Output file.exe] [-Icon file.ico or file.png] [-App ChatGPT^|codex^|claude]
exit /b 1

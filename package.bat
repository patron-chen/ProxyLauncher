@echo off
setlocal DisableDelayedExpansion
set "ROOT=%~dp0"
set "OUTPUT=dist\ProxyLauncherGui-win-x64.zip"
set "PAUSE_AFTER="
if "%~1"=="" (
    set "PAUSE_AFTER=1"
    goto package
)
if /i not "%~1"=="-Output" goto usage
if "%~2"=="" goto usage
if not "%~3"=="" goto usage
set "OUTPUT=%~2"

:package
pushd "%ROOT%" || exit /b 1
for %%F in ("%OUTPUT%") do set "OUTPUT=%%~fF"
popd
call :buildPackage
set "RESULT=%errorlevel%"
if not "%RESULT%"=="0" echo Packaging failed with exit code %RESULT%.
if defined PAUSE_AFTER pause
exit /b %RESULT%

:buildPackage
for %%F in ("%OUTPUT%") do if /i not "%%~xF"==".zip" (
    >&2 echo The package output must have a .zip extension.
    exit /b 1
)

pushd "%ROOT%engine" || exit /b 1
rem The installed-app smoke test requires a separate desktop session.
go test -skip "^TestInstalledPackageDebugLaunch$" ./... || goto engineError
go vet ./... || goto engineError
popd

set "PAYLOAD=%ROOT%engine\native\build\package-%RANDOM%-%RANDOM%\ProxyLauncherGui"
mkdir "%PAYLOAD%" || exit /b 1
call "%ROOT%build.bat" -OutputDirectory "%PAYLOAD%" || exit /b 1
copy /y "%ROOT%README.md" "%PAYLOAD%\" >nul || exit /b 1
copy /y "%ROOT%CHANGELOG.md" "%PAYLOAD%\" >nul || exit /b 1

pushd "%ROOT%engine" || exit /b 1
go run ./tools/buildtool package "%PAYLOAD%" "%OUTPUT%" || goto engineError
popd
exit /b 0

:engineError
popd
exit /b 1

:usage
>&2 echo Usage: package.bat [-Output file.zip]
exit /b 1

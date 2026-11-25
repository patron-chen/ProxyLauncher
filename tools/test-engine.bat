@echo off
setlocal DisableDelayedExpansion
set "OUTPUT=%~dp0..\dist\ProxyLauncherGui"
if "%~1"=="" goto test
if /i not "%~1"=="-OutputDirectory" goto usage
if "%~2"=="" goto usage
if not "%~3"=="" goto usage
set "OUTPUT=%~f2"

:test
pushd "%~dp0..\engine" || exit /b 1
go run ./tools/buildtool test-engine "%OUTPUT%\engine\ProxyLaunchEngine.exe" "%CD%\native\build\spoof-probe.exe"
set "RESULT=%errorlevel%"
popd
exit /b %RESULT%

:usage
>&2 echo Usage: test-engine.bat [-OutputDirectory directory]
exit /b 1

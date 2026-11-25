@echo off
setlocal DisableDelayedExpansion
set "ENGINE=%~dp0.."
set "BUILD=%ENGINE%\native\build"
call "%ENGINE%\build.bat" -Output "%BUILD%\test-launcher.exe" || exit /b 1

pushd "%ENGINE%" || exit /b 1
go run ./tools/buildtool test-native "%BUILD%\test-launcher.exe" "%BUILD%\spoof-probe.exe"
set "RESULT=%errorlevel%"
popd
exit /b %RESULT%

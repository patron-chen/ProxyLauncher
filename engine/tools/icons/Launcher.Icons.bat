@echo off
setlocal DisableDelayedExpansion
if "%~1"=="" goto usage
if "%~2"=="" goto usage
if not "%~4"=="" goto usage
set "INPUT=%~f1"
set "OUTPUT=%~f2"
set "SIZES=%~3"
if not defined SIZES set "SIZES=16,32,48,64,128,256"
pushd "%~dp0..\.." || exit /b 1
go run ./tools/buildtool icon "%INPUT%" "%OUTPUT%" "%SIZES%"
set "RESULT=%errorlevel%"
popd
exit /b %RESULT%

:usage
>&2 echo Usage: Launcher.Icons.bat input.png output.ico [sizes-separated-by-commas]
exit /b 1

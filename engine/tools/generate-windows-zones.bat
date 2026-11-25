@echo off
setlocal DisableDelayedExpansion
set "INPUT=%~dp0..\data\windowsZones.xml"
set "OUTPUT=%~dp0..\internal\options\windows_zones_generated.go"

:options
if "%~1"=="" goto generate
if "%~2"=="" goto usage
if /i "%~1"=="-InputPath" (
    set "INPUT=%~f2"
) else if /i "%~1"=="-OutputPath" (
    set "OUTPUT=%~f2"
) else (
    goto usage
)
shift /1
shift /1
goto options

:generate
pushd "%~dp0.." || exit /b 1
go run ./tools/buildtool zones "%INPUT%" "%OUTPUT%"
set "RESULT=%errorlevel%"
popd
exit /b %RESULT%

:usage
>&2 echo Usage: generate-windows-zones.bat [-InputPath file.xml] [-OutputPath file.go]
exit /b 1

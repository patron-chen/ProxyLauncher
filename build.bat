@echo off
setlocal DisableDelayedExpansion
set "ROOT=%~dp0"
set "OUTPUT=%ROOT%dist\ProxyLauncherGui"
if "%~1"=="" goto build
if /i not "%~1"=="-OutputDirectory" goto usage
if "%~2"=="" goto usage
if not "%~3"=="" goto usage
set "OUTPUT=%~f2"

:build
if not exist "%OUTPUT%\engine\." mkdir "%OUTPUT%\engine" || exit /b 1
if not exist "%OUTPUT%\licenses\." mkdir "%OUTPUT%\licenses" || exit /b 1
dotnet publish "%ROOT%ui\ProxyLauncherGui.csproj" -c Release -r win-x64 --self-contained false -o "%OUTPUT%" || exit /b 1
call "%ROOT%engine\build.bat" -Output "%OUTPUT%\engine\ProxyLaunchEngine.exe" || exit /b 1

pushd "%ROOT%engine" || exit /b 1
set "WEBSOCKET_MODULE="
for /f "delims=" %%D in ('go list -m -f "{{.Dir}}" github.com/gorilla/websocket') do set "WEBSOCKET_MODULE=%%D"
popd
if not defined WEBSOCKET_MODULE (
    >&2 echo Could not locate the Gorilla WebSocket license.
    exit /b 1
)

copy /y "%ROOT%engine\THIRD_PARTY_NOTICES.md" "%OUTPUT%\" >nul || exit /b 1
copy /y "%ROOT%engine\native\third_party\minhook\LICENSE.txt" "%OUTPUT%\licenses\MinHook.txt" >nul || exit /b 1
copy /y "%ROOT%engine\data\LICENSE.txt" "%OUTPUT%\licenses\Unicode.txt" >nul || exit /b 1
if exist "%OUTPUT%\licenses\Gorilla-WebSocket.txt" attrib -r "%OUTPUT%\licenses\Gorilla-WebSocket.txt" || exit /b 1
copy /y "%WEBSOCKET_MODULE%\LICENSE" "%OUTPUT%\licenses\Gorilla-WebSocket.txt" >nul || exit /b 1
echo Launch: "%OUTPUT%\ProxyLauncherGui.exe"
exit /b 0

:usage
>&2 echo Usage: build.bat [-OutputDirectory directory]
exit /b 1

@echo off
setlocal DisableDelayedExpansion
for %%D in ("%~dp0..\..") do set "ROOT=%%~fD"
set "NATIVE=%ROOT%\native"
set "BUILD=%NATIVE%\build"
set "INCLUDE_DIR=%NATIVE%\third_party\minhook\include"
set "HOOK_SOURCE=%NATIVE%\third_party\minhook\src"
set "VSWHERE=%ProgramFiles(x86)%\Microsoft Visual Studio\Installer\vswhere.exe"
set "VS_ROOT="

if not exist "%VSWHERE%" goto checkFixedPath
for /f "usebackq delims=" %%D in (`"%VSWHERE%" -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath`) do set "VS_ROOT=%%D"

:checkFixedPath
if not defined VS_ROOT for %%E in (Enterprise Professional Community BuildTools) do if not defined VS_ROOT if exist "%ProgramFiles%\Microsoft Visual Studio\2022\%%E\Common7\Tools\VsDevCmd.bat" set "VS_ROOT=%ProgramFiles%\Microsoft Visual Studio\2022\%%E"
if not defined VS_ROOT (
    >&2 echo Visual Studio C++ x64 tools are required.
    exit /b 1
)

call "%VS_ROOT%\Common7\Tools\VsDevCmd.bat" -no_logo -arch=x64 -host_arch=x64 || exit /b 1
if not exist "%BUILD%\." mkdir "%BUILD%" || exit /b 1
for %%S in (buffer.c hook.c trampoline.c hde\hde64.c) do (
    cl.exe /nologo /c /O2 /MD /DUNICODE /D_UNICODE "/I%INCLUDE_DIR%" "/I%HOOK_SOURCE%" "/I%HOOK_SOURCE%\hde" "/Fo%BUILD%\%%~nS.obj" "%HOOK_SOURCE%\%%S" || exit /b 1
)
cl.exe /nologo /c /O2 /MD /EHsc /DUNICODE /D_UNICODE "/I%INCLUDE_DIR%" "/I%HOOK_SOURCE%" "/I%HOOK_SOURCE%\hde" "/Fo%BUILD%\locale_spoof.obj" "%NATIVE%\locale_spoof.cpp" || exit /b 1
link.exe /nologo /DLL "/OUT:%ROOT%\locale-spoof-x64.dll" "%BUILD%\locale_spoof.obj" "%BUILD%\buffer.obj" "%BUILD%\hook.obj" "%BUILD%\trampoline.obj" "%BUILD%\hde64.obj" kernel32.lib user32.lib advapi32.lib || exit /b 1
cl.exe /nologo /O2 /MD /EHsc /std:c++17 /DUNICODE /D_UNICODE "/Fo%BUILD%\spoof_probe.obj" "/Fe%BUILD%\spoof-probe.exe" "%NATIVE%\spoof_probe.cpp" || exit /b 1
cl.exe /nologo /O2 /MD /EHsc /DUNICODE /D_UNICODE "/Fo%BUILD%\resource_embedder.obj" "/Fe%BUILD%\resource-embedder.exe" "%NATIVE%\resource_embedder.cpp" || exit /b 1
exit /b 0

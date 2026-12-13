@echo off
setlocal DisableDelayedExpansion
for %%D in ("%~dp0..\..") do set "ROOT=%%~fD"
set "NATIVE=%ROOT%\native"
set "BUILD=%NATIVE%\build"
set "BUILD_X64=%BUILD%\x64"
set "BUILD_X86=%BUILD%\x86"
set "DETOURS=%NATIVE%\third_party\detours"
set "HOOK=%NATIVE%\hook"
set "VSWHERE=%ProgramFiles(x86)%\Microsoft Visual Studio\Installer\vswhere.exe"
set "VS_ROOT="

if not exist "%VSWHERE%" goto checkFixedPath
for /f "usebackq delims=" %%D in (`"%VSWHERE%" -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath`) do set "VS_ROOT=%%D"

:checkFixedPath
if not defined VS_ROOT for %%E in (Enterprise Professional Community BuildTools) do if not defined VS_ROOT if exist "%ProgramFiles%\Microsoft Visual Studio\2022\%%E\Common7\Tools\VsDevCmd.bat" set "VS_ROOT=%ProgramFiles%\Microsoft Visual Studio\2022\%%E"
if not defined VS_ROOT (
    >&2 echo Visual Studio C++ x86/x64 tools are required.
    exit /b 1
)

if not exist "%BUILD_X64%\." mkdir "%BUILD_X64%" || exit /b 1
if not exist "%BUILD_X86%\." mkdir "%BUILD_X86%" || exit /b 1

call :buildX64 || exit /b 1
call :buildX86 || exit /b 1
exit /b 0

:buildX64
setlocal
call "%VS_ROOT%\Common7\Tools\VsDevCmd.bat" -no_logo -arch=x64 -host_arch=x64 || exit /b 1
for %%S in (detours.cpp disasm.cpp modules.cpp) do (
    cl.exe /nologo /c /O2 /MD /EHsc /DUNICODE /D_UNICODE /DWIN32_LEAN_AND_MEAN "/I%DETOURS%" "/Fo%BUILD_X64%\%%~nS.obj" "%DETOURS%\%%S" || exit /b 1
)
for %%S in (diagnostics.cpp locale_hook.cpp process_hook.cpp net_hook.cpp dll_main.cpp) do (
    cl.exe /nologo /c /O2 /MD /EHsc /std:c++17 /DUNICODE /D_UNICODE /DWIN32_LEAN_AND_MEAN "/I%DETOURS%" "/I%HOOK%" "/Fo%BUILD_X64%\%%~nS.obj" "%HOOK%\%%S" || exit /b 1
)
link.exe /nologo /DLL "/OUT:%ROOT%\proxy-hook-x64.dll" "/IMPLIB:%BUILD_X64%\proxy-hook-x64.lib" ^
    "%BUILD_X64%\dll_main.obj" "%BUILD_X64%\diagnostics.obj" "%BUILD_X64%\locale_hook.obj" "%BUILD_X64%\process_hook.obj" "%BUILD_X64%\net_hook.obj" ^
    "%BUILD_X64%\detours.obj" "%BUILD_X64%\disasm.obj" "%BUILD_X64%\modules.obj" ^
    kernel32.lib user32.lib advapi32.lib ws2_32.lib || exit /b 1
cl.exe /nologo /O2 /MD /EHsc /std:c++17 /DUNICODE /D_UNICODE "/Fo%BUILD_X64%\injector.obj" "/Fe%ROOT%\proxy-injector-x64.exe" "%NATIVE%\injector.cpp" kernel32.lib || exit /b 1
cl.exe /nologo /O2 /MD /EHsc /std:c++17 /DUNICODE /D_UNICODE "/Fo%BUILD_X64%\spoof_probe.obj" "/Fe%BUILD%\spoof-probe.exe" "%NATIVE%\spoof_probe.cpp" ws2_32.lib || exit /b 1
cl.exe /nologo /O2 /MD /EHsc /DUNICODE /D_UNICODE "/Fo%BUILD_X64%\resource_embedder.obj" "/Fe%BUILD%\resource-embedder.exe" "%NATIVE%\resource_embedder.cpp" || exit /b 1
endlocal
exit /b 0

:buildX86
setlocal
call "%VS_ROOT%\Common7\Tools\VsDevCmd.bat" -no_logo -arch=x86 -host_arch=x64 || exit /b 1
for %%S in (detours.cpp disasm.cpp modules.cpp) do (
    cl.exe /nologo /c /O2 /MD /EHsc /DUNICODE /D_UNICODE /DWIN32_LEAN_AND_MEAN "/I%DETOURS%" "/Fo%BUILD_X86%\%%~nS.obj" "%DETOURS%\%%S" || exit /b 1
)
for %%S in (diagnostics.cpp locale_hook.cpp process_hook.cpp net_hook.cpp dll_main.cpp) do (
    cl.exe /nologo /c /O2 /MD /EHsc /std:c++17 /DUNICODE /D_UNICODE /DWIN32_LEAN_AND_MEAN "/I%DETOURS%" "/I%HOOK%" "/Fo%BUILD_X86%\%%~nS.obj" "%HOOK%\%%S" || exit /b 1
)
link.exe /nologo /DLL "/OUT:%ROOT%\proxy-hook-x86.dll" "/IMPLIB:%BUILD_X86%\proxy-hook-x86.lib" ^
    "%BUILD_X86%\dll_main.obj" "%BUILD_X86%\diagnostics.obj" "%BUILD_X86%\locale_hook.obj" "%BUILD_X86%\process_hook.obj" "%BUILD_X86%\net_hook.obj" ^
    "%BUILD_X86%\detours.obj" "%BUILD_X86%\disasm.obj" "%BUILD_X86%\modules.obj" ^
    kernel32.lib user32.lib advapi32.lib ws2_32.lib || exit /b 1
cl.exe /nologo /O2 /MD /EHsc /std:c++17 /DUNICODE /D_UNICODE "/Fo%BUILD_X86%\injector.obj" "/Fe%ROOT%\proxy-injector-x86.exe" "%NATIVE%\injector.cpp" kernel32.lib || exit /b 1
cl.exe /nologo /O2 /MD /EHsc /std:c++17 /DUNICODE /D_UNICODE "/Fo%BUILD_X86%\spoof_probe.obj" "/Fe%BUILD%\spoof-probe-x86.exe" "%NATIVE%\spoof_probe.cpp" ws2_32.lib || exit /b 1
endlocal
exit /b 0

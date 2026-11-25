@echo off
setlocal
where.exe pwsh.exe >nul 2>&1
if errorlevel 1 (
    powershell.exe -NoLogo -NoProfile -File "%~dp0package.ps1" %*
) else (
    pwsh.exe -NoLogo -NoProfile -File "%~dp0package.ps1" %*
)
set "result=%errorlevel%"
if not "%result%"=="0" echo Packaging failed with exit code %result%.
if "%~1"=="" pause
exit /b %result%

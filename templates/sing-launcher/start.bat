@echo off
cd /d "%~dp0"

:: Check for Administrator privileges (required for TUN interface)
net session >nul 2>&1
if %errorLevel% neq 0 (
    echo Requesting Administrator privileges...
    powershell -Command "Start-Process '%~f0' -Verb RunAs"
    exit /b
)

echo Starting sing-box launcher...
powershell -ExecutionPolicy Bypass -File "%~dp0launch.ps1"
if %ERRORLEVEL% NEQ 0 (
    echo.
    echo Script ended with error code %ERRORLEVEL%.
    pause
)

@echo off
setlocal EnableExtensions
rem feedstock-connector-managed: v1
rem feedstock connector Windows uninstall entry.
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%~dp0uninstall-connector-windows.ps1" %*
set "RC=%ERRORLEVEL%"
endlocal & exit /b %RC%

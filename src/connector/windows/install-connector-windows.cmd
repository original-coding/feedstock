@echo off
setlocal EnableExtensions
rem feedstock connector Windows install/update entry.
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%~dp0install-connector-windows.ps1" %*
set "RC=%ERRORLEVEL%"
endlocal & exit /b %RC%

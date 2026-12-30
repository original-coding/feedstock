@echo off
setlocal EnableExtensions
rem feedstock-connector-managed: v1
rem Start the feedstock connector tray app without keeping a console window open.
set "TRAY=%~dp0feedstock-connector-tray.ps1"
if not exist "%TRAY%" (
  echo feedstock-connector-tray: script not found at "%TRAY%" 1>&2
  exit /b 1
)
start "" powershell.exe -NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "%TRAY%" -NotifyStarted
exit /b %ERRORLEVEL%

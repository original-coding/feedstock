@echo off
setlocal EnableExtensions
rem feedstock-connector-managed: v1
rem feedstock connector instance control entry (Windows).
rem Forwards every argument to connector.ps1 next to this script and returns its exit code.
set "PS1=%~dp0connector.ps1"
if not exist "%PS1%" (
  echo feedstock-connector: instance control script not found at "%PS1%" 1>&2
  echo feedstock-connector: reinstall the connector package to restore the control entry. 1>&2
  exit /b 2
)
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%PS1%" %*
set "RC=%ERRORLEVEL%"
endlocal & exit /b %RC%

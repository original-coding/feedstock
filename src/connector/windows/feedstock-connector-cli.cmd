@echo off
rem feedstock-connector-managed: v1
rem feedstock global CLI entry for Windows: forwards arguments to feedstock-connector-cli.ps1.
setlocal EnableExtensions
set "CLI_PS1=%~dp0feedstock-connector-cli.ps1"
if not exist "%CLI_PS1%" (
  echo feedstock-connector: helper script not found: "%CLI_PS1%" 1>&2
  echo feedstock-connector: reinstall the connector package to restore the global CLI. 1>&2
  exit /b 2
)
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%CLI_PS1%" %*
exit /b %ERRORLEVEL%

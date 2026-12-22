# feedstock connector Windows uninstall script.
# Removes the per-user installation, shortcuts and uninstall registration.
# Data under <InstallDir>\data is kept unless -PurgeData is supplied.
[CmdletBinding()]
param(
  [string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'feedstock-connector'),
  [switch]$PurgeData
)

$ErrorActionPreference = 'Stop'
$InstallDir = [IO.Path]::GetFullPath($InstallDir)
$AppDir = Join-Path $InstallDir 'app'
$DataDir = Join-Path $InstallDir 'data'
$LogDir = Join-Path $InstallDir 'logs'
$ConfigPath = Join-Path $DataDir 'connector.json'
$TrayScript = Join-Path $AppDir 'feedstock-connector-tray.ps1'

function Stop-ProcessFromPidFile {
  param([string]$Path)
  if (-not (Test-Path -LiteralPath $Path)) { return }
  $raw = Get-Content -LiteralPath $Path -ErrorAction SilentlyContinue | Select-Object -First 1
  if ($raw -and $raw.Trim() -match '^\d+$') {
    $processId = [int]$raw.Trim()
    $proc = Get-Process -Id $processId -ErrorAction SilentlyContinue
    if ($proc) { Stop-Process -Id $processId -Force -ErrorAction SilentlyContinue }
  }
  Remove-Item -LiteralPath $Path -Force -ErrorAction SilentlyContinue
}

function Stop-Existing {
  param([string]$LogDir, [string]$ConfigPath, [string]$TrayScript)
  Stop-ProcessFromPidFile (Join-Path $LogDir 'tray.pid')
  Stop-ProcessFromPidFile (Join-Path $LogDir 'connector.pid')
  try {
    $pattern = '*' + [Management.Automation.WildcardPattern]::Escape($ConfigPath) + '*'
    Get-CimInstance Win32_Process -Filter "Name = 'node.exe'" -ErrorAction SilentlyContinue |
      Where-Object { $_.CommandLine -and $_.CommandLine -like $pattern } |
      ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
  } catch {}
  try {
    $trayPattern = '*' + [Management.Automation.WildcardPattern]::Escape($TrayScript) + '*'
    Get-CimInstance Win32_Process -Filter "Name = 'powershell.exe'" -ErrorAction SilentlyContinue |
      Where-Object { $_.CommandLine -and $_.CommandLine -like $trayPattern } |
      ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
  } catch {}
}

try {
  Stop-Existing -LogDir $LogDir -ConfigPath $ConfigPath -TrayScript $TrayScript
  Start-Sleep -Milliseconds 300

  $programs = [Environment]::GetFolderPath('Programs')
  if ($programs) {
    foreach ($name in @('feedstock-connector-tray.lnk', 'Uninstall feedstock connector.lnk')) {
      $shortcut = Join-Path $programs $name
      if (Test-Path -LiteralPath $shortcut) { Remove-Item -LiteralPath $shortcut -Force -ErrorAction SilentlyContinue }
    }
  }
  $startup = [Environment]::GetFolderPath('Startup')
  if ($startup) {
    $startupShortcut = Join-Path $startup 'feedstock-connector-tray.lnk'
    if (Test-Path -LiteralPath $startupShortcut) { Remove-Item -LiteralPath $startupShortcut -Force -ErrorAction SilentlyContinue }
  }

  $uninstallKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\feedstock-connector'
  if (Test-Path -LiteralPath $uninstallKey) { Remove-Item -LiteralPath $uninstallKey -Recurse -Force -ErrorAction SilentlyContinue }

  # SKILLs are delivered separately; remove any legacy skills directory and interim copies.
  foreach ($dir in @($InstallDir, (Join-Path $InstallDir 'data'))) {
    foreach ($stale in @(Get-ChildItem -LiteralPath $dir -Force -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -like '.skills.new.*' -or $_.Name -like '.skills.old.*' })) {
      Remove-Item -LiteralPath $stale.FullName -Recurse -Force -ErrorAction SilentlyContinue
    }
  }
  foreach ($path in @(
    $AppDir,
    (Join-Path $InstallDir 'skills'),
    (Join-Path $InstallDir 'data\skills'),
    $LogDir,
    (Join-Path $InstallDir 'install.env'),
    (Join-Path $InstallDir 'install-info.txt'),
    (Join-Path $InstallDir 'uninstall-connector-windows.ps1'),
    (Join-Path $InstallDir 'uninstall-connector-windows.cmd')
  )) {
    if (Test-Path -LiteralPath $path) { Remove-Item -LiteralPath $path -Recurse -Force -ErrorAction SilentlyContinue }
  }

  if ($PurgeData) {
    if (Test-Path -LiteralPath $DataDir) { Remove-Item -LiteralPath $DataDir -Recurse -Force }
    Write-Host "Data directory removed: $DataDir"
  } else {
    Write-Host "Data directory kept:  $DataDir"
    Write-Host "Run uninstall-connector-windows.cmd -PurgeData to remove it as well."
  }

  if ((Test-Path -LiteralPath $InstallDir) -and -not (Get-ChildItem -LiteralPath $InstallDir -Force -ErrorAction SilentlyContinue)) {
    Remove-Item -LiteralPath $InstallDir -Force -ErrorAction SilentlyContinue
  }
  Write-Host 'feedstock connector uninstalled.'
} catch {
  Write-Host ('ERROR: ' + $_.Exception.Message) -ForegroundColor Red
  exit 1
}

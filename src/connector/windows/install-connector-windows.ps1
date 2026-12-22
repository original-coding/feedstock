# feedstock connector Windows install/update script (per-user, no administrator required).
# Installs the package under %LOCALAPPDATA%\feedstock-connector by default, keeps the
# persistent data directory, optionally runs setup, and creates a Start Menu shortcut.
# The tray app is started by the user; use -Start to launch it immediately after install.
# Auto-start at login is optional (-AutoStart or the tray menu).
[CmdletBinding()]
param(
  [string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'feedstock-connector'),
  [switch]$AutoStart,
  [switch]$NoAutoStart,
  [switch]$Start,
  [switch]$Reconfigure,
  [string[]]$SetupArgs = @()
)

$ErrorActionPreference = 'Stop'
$PackageDir = $PSScriptRoot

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

function New-Shortcut {
  param(
    [string]$Path,
    [string]$Target,
    [string]$Arguments,
    [string]$WorkingDirectory,
    [string]$Description
  )
  $shell = New-Object -ComObject WScript.Shell
  $shortcut = $shell.CreateShortcut($Path)
  $shortcut.TargetPath = $Target
  $shortcut.Arguments = $Arguments
  $shortcut.WorkingDirectory = $WorkingDirectory
  $shortcut.WindowStyle = 7
  $shortcut.Description = $Description
  $shortcut.Save()
}

function Update-App {
  param([string]$PackageDir, [string]$InstallDir, [string]$AppDir)
  $newApp = Join-Path $InstallDir ('.app.new.' + [Guid]::NewGuid().ToString('N'))
  $oldApp = Join-Path $InstallDir ('.app.old.' + [Guid]::NewGuid().ToString('N'))
  if (Test-Path -LiteralPath $newApp) { Remove-Item -LiteralPath $newApp -Recurse -Force }
  New-Item -ItemType Directory -Force -Path $newApp | Out-Null
  foreach ($entry in @(
    'dist',
    'runtime',
    'bin',
    'feedstock-connector.cmd',
    'feedstock-connector.ps1',
    'feedstock-connector-tray.cmd',
    'feedstock-connector-tray.ps1'
  )) {
    $source = Join-Path $PackageDir $entry
    if (-not (Test-Path -LiteralPath $source)) {
      throw "Package is missing $entry."
    }
    Copy-Item -LiteralPath $source -Destination $newApp -Recurse -Force
  }
  try {
    if (Test-Path -LiteralPath $AppDir) {
      Move-Item -LiteralPath $AppDir -Destination $oldApp -Force
    }
    Move-Item -LiteralPath $newApp -Destination $AppDir -Force
    if (Test-Path -LiteralPath $oldApp) {
      Remove-Item -LiteralPath $oldApp -Recurse -Force -ErrorAction SilentlyContinue
    }
  } catch {
    if ((-not (Test-Path -LiteralPath $AppDir)) -and (Test-Path -LiteralPath $oldApp)) {
      Move-Item -LiteralPath $oldApp -Destination $AppDir -Force
    }
    throw
  }
}

function Update-Skills {
  param([string]$PackageDir, [string]$InstallDir)
  $source = Join-Path $PackageDir 'skills'
  foreach ($skill in @('feedstock-data-governance', 'feedstock-retrieval')) {
    if (-not (Test-Path -LiteralPath (Join-Path (Join-Path $source $skill) 'SKILL.md'))) {
      throw "Package is missing skills\$skill\SKILL.md."
    }
  }
  $target = Join-Path $InstallDir 'skills'
  $newSkills = Join-Path $InstallDir ('.skills.new.' + [Guid]::NewGuid().ToString('N'))
  $oldSkills = Join-Path $InstallDir ('.skills.old.' + [Guid]::NewGuid().ToString('N'))
  if (Test-Path -LiteralPath $newSkills) { Remove-Item -LiteralPath $newSkills -Recurse -Force }
  Copy-Item -LiteralPath $source -Destination $newSkills -Recurse -Force
  try {
    if (Test-Path -LiteralPath $target) {
      Move-Item -LiteralPath $target -Destination $oldSkills -Force
    }
    Move-Item -LiteralPath $newSkills -Destination $target -Force
    if (Test-Path -LiteralPath $oldSkills) {
      Remove-Item -LiteralPath $oldSkills -Recurse -Force -ErrorAction SilentlyContinue
    }
  } catch {
    if ((-not (Test-Path -LiteralPath $target)) -and (Test-Path -LiteralPath $oldSkills)) {
      Move-Item -LiteralPath $oldSkills -Destination $target -Force
    }
    throw
  }
}

try {
  if (-not (Test-Path -LiteralPath (Join-Path $PackageDir 'BUILD-INFO.json'))) {
    throw 'Run this script from the extracted feedstock-connector package.'
  }

  $InstallDir = [IO.Path]::GetFullPath($InstallDir)
  $AppDir = Join-Path $InstallDir 'app'
  $DataDir = Join-Path $InstallDir 'data'
  $LogDir = Join-Path $InstallDir 'logs'
  $SkillsDir = Join-Path $InstallDir 'skills'
  $ConfigPath = Join-Path $DataDir 'connector.json'
  $TrayScript = Join-Path $AppDir 'feedstock-connector-tray.ps1'
  $UninstallScript = Join-Path $InstallDir 'uninstall-connector-windows.ps1'
  $existingPidLogs = Join-Path $InstallDir 'logs'

  $pkgFull = [IO.Path]::GetFullPath($PackageDir).TrimEnd('\')
  $installFull = [IO.Path]::GetFullPath($InstallDir).TrimEnd('\')
  if ($pkgFull -eq $installFull -or $pkgFull.StartsWith($installFull + '\') -or $installFull.StartsWith($pkgFull + '\')) {
    throw 'Extract the package outside the install directory, then run install-connector-windows.cmd.'
  }
  if ($AutoStart -and $NoAutoStart) { throw 'Use either -AutoStart or -NoAutoStart, not both.' }

  New-Item -ItemType Directory -Force -Path $InstallDir, $DataDir, $existingPidLogs | Out-Null
  Stop-Existing -LogDir $existingPidLogs -ConfigPath $ConfigPath -TrayScript $TrayScript
  Start-Sleep -Milliseconds 300
  Update-App -PackageDir $PackageDir -InstallDir $InstallDir -AppDir $AppDir
  Update-Skills -PackageDir $PackageDir -InstallDir $InstallDir
  foreach ($name in @('uninstall-connector-windows.ps1', 'uninstall-connector-windows.cmd')) {
    $source = Join-Path $PackageDir $name
    if (-not (Test-Path -LiteralPath $source)) { throw "Package is missing $name." }
    Copy-Item -LiteralPath $source -Destination (Join-Path $InstallDir $name) -Force
  }

  $needSetup = $Reconfigure -or (-not (Test-Path -LiteralPath $ConfigPath))
  if ($needSetup) {
    $node = Join-Path $AppDir 'runtime\node.exe'
    $cli = Join-Path $AppDir 'dist\cli.js'
    $setup = @($cli, 'setup', '--install-dir', $DataDir) + $SetupArgs
    $env:FEEDSTOCK_CONNECTOR_SKIP_SKILLS = '1'
    & $node @setup
    $setupExit = $LASTEXITCODE
    Remove-Item Env:FEEDSTOCK_CONNECTOR_SKIP_SKILLS -ErrorAction SilentlyContinue
    if ($setupExit -ne 0) {
      throw "Connector setup failed with exit code $setupExit."
    }
  }

  $powershell = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
  $trayArgs = '-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "' + $TrayScript + '"'
  $programs = [Environment]::GetFolderPath('Programs')
  if ($programs) {
    New-Item -ItemType Directory -Force -Path $programs | Out-Null
    New-Shortcut -Path (Join-Path $programs 'feedstock-connector-tray.lnk') -Target $powershell -Arguments $trayArgs -WorkingDirectory $InstallDir -Description 'feedstock connector tray'
    $uninstallArgs = '-NoProfile -ExecutionPolicy Bypass -File "' + $UninstallScript + '"'
    New-Shortcut -Path (Join-Path $programs 'Uninstall feedstock connector.lnk') -Target $powershell -Arguments $uninstallArgs -WorkingDirectory $InstallDir -Description 'Uninstall feedstock connector'
  }
  $startup = [Environment]::GetFolderPath('Startup')
  if ($AutoStart -and $startup) {
    New-Item -ItemType Directory -Force -Path $startup | Out-Null
    New-Shortcut -Path (Join-Path $startup 'feedstock-connector-tray.lnk') -Target $powershell -Arguments $trayArgs -WorkingDirectory $InstallDir -Description 'feedstock connector tray (autostart)'
  } elseif ($NoAutoStart -and $startup) {
    Remove-Item -LiteralPath (Join-Path $startup 'feedstock-connector-tray.lnk') -Force -ErrorAction SilentlyContinue
  }

  if ($Start) {
    Start-Process -FilePath $powershell -ArgumentList $trayArgs -WindowStyle Hidden -WorkingDirectory $InstallDir
    Start-Sleep -Milliseconds 500
  }

  $buildInfo = Get-Content -LiteralPath (Join-Path $PackageDir 'BUILD-INFO.json') -Raw | ConvertFrom-Json
  $now = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')

  $uninstallKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\feedstock-connector'
  New-Item -Path $uninstallKey -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name DisplayName -Value 'feedstock connector' -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name DisplayVersion -Value $buildInfo.version -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name Publisher -Value 'feedstock' -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name InstallLocation -Value $InstallDir -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name UninstallString -Value ('powershell.exe -NoProfile -ExecutionPolicy Bypass -File "' + $UninstallScript + '"') -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name NoModify -Value 1 -PropertyType DWord -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name NoRepair -Value 1 -PropertyType DWord -Force | Out-Null
  $stateLines = @(
    'INSTALL_FORMAT=1',
    "INSTALL_DIR=$InstallDir",
    "APP_DIR=$AppDir",
    "DATA_DIR=$DataDir",
    "SKILLS_DIR=$SkillsDir",
    "SOURCE_VERSION=$($buildInfo.version)",
    "SOURCE_COMMIT=$($buildInfo.commit)",
    "UPDATED_AT=$now"
  )
  Set-Content -LiteralPath (Join-Path $InstallDir 'install.env') -Value $stateLines -Encoding UTF8
  $infoLines = @(
    'feedstock connector (Windows tray)',
    "Install dir: $InstallDir",
    "App dir:     $AppDir",
    "Data dir:    $DataDir",
    "Skills dir:  $SkillsDir",
    "Config:      $ConfigPath",
    "Tray:        $TrayScript",
    "Uninstall:   $UninstallScript",
    "Version:     $($buildInfo.version)",
    "Commit:      $($buildInfo.commit)",
    'Tray start:  Start Menu shortcut, or app\feedstock-connector-tray.cmd (user-started)',
    'Auto-start:  optional: install -AutoStart, or tray menu "Start with Windows"',
    'CLI:         app\feedstock-connector.cmd setup|serve|ingest ...'
  )
  Set-Content -LiteralPath (Join-Path $InstallDir 'install-info.txt') -Value $infoLines -Encoding UTF8

  Write-Host 'feedstock connector installed.'
  Write-Host "  Install dir: $InstallDir"
  Write-Host "  App dir:     $AppDir"
  Write-Host "  Data dir:    $DataDir"
  Write-Host "  Skills dir:  $SkillsDir"
  Write-Host "  Tray:        $TrayScript"
  Write-Host "  Uninstall:   $UninstallScript"
  if ($needSetup) { Write-Host '  Setup:       completed' } else { Write-Host '  Setup:       existing configuration kept' }
  if ($Start) {
    Write-Host '  Tray:        started'
  } else {
    Write-Host '  Tray:        not started; launch the Start Menu shortcut or app\feedstock-connector-tray.cmd'
  }
  Write-Host '  Auto-start:  optional; use -AutoStart or the tray menu "Start with Windows"'
} catch {
  Write-Host ('ERROR: ' + $_.Exception.Message) -ForegroundColor Red
  exit 1
}

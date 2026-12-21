# feedstock connector tray app (Windows, per-user).
# Starts the bundled Node runtime in the background, shows a tray icon, and offers
# status/log/restart/exit controls. It does not require administrator privileges.
[CmdletBinding()]
param(
  [string]$InstallDir = ''
)

$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing

function Resolve-InstallDir {
  param([string]$Requested)
  if ($Requested -and $Requested.Trim().Length -gt 0) {
    return [IO.Path]::GetFullPath($Requested)
  }
  $scriptDir = $PSScriptRoot
  if ((Split-Path -Leaf $scriptDir) -ieq 'app') {
    return [IO.Path]::GetFullPath((Split-Path -Parent $scriptDir))
  }
  return [IO.Path]::GetFullPath($scriptDir)
}

$InstallDir = Resolve-InstallDir $InstallDir
$AppDir = Join-Path $InstallDir 'app'
if (-not (Test-Path -LiteralPath (Join-Path $AppDir 'runtime\node.exe'))) {
  $AppDir = $PSScriptRoot
}
$DataDir = Join-Path $InstallDir 'data'
$ConfigPath = Join-Path $DataDir 'connector.json'
$LogDir = Join-Path $InstallDir 'logs'
$NodeExe = Join-Path $AppDir 'runtime\node.exe'
$ServerJs = Join-Path $AppDir 'dist\server.js'
$StdoutLog = Join-Path $LogDir 'connector.out.log'
$StderrLog = Join-Path $LogDir 'connector.err.log'
$ConnectorPid = Join-Path $LogDir 'connector.pid'
$TrayPid = Join-Path $LogDir 'tray.pid'

if (-not (Test-Path -LiteralPath $NodeExe)) {
  [System.Windows.Forms.MessageBox]::Show("Bundled Node runtime not found: $NodeExe", 'feedstock connector') | Out-Null
  exit 1
}
if (-not (Test-Path -LiteralPath $ConfigPath)) {
  [System.Windows.Forms.MessageBox]::Show("Connector configuration not found: $ConfigPath`nRun setup first.", 'feedstock connector') | Out-Null
  exit 1
}
New-Item -ItemType Directory -Force -Path $LogDir | Out-Null

$script:connectorProc = $null
$script:exiting = $false
$script:notifiedStopped = $false
$script:notify = $null
$script:timer = $null
$script:mutex = $null

function Start-Connector {
  if ($script:connectorProc -and -not $script:connectorProc.HasExited) { return }
  $argLine = '"{0}" --config "{1}"' -f $ServerJs, $ConfigPath
  $script:connectorProc = Start-Process -FilePath $NodeExe -ArgumentList $argLine -WorkingDirectory $AppDir -WindowStyle Hidden -PassThru -RedirectStandardOutput $StdoutLog -RedirectStandardError $StderrLog
  Set-Content -LiteralPath $ConnectorPid -Value ([string]$script:connectorProc.Id) -Encoding ASCII
  $script:notifiedStopped = $false
}

function Stop-Connector {
  if ($script:connectorProc -and -not $script:connectorProc.HasExited) {
    try { $script:connectorProc.Kill() } catch {}
    try { [void]$script:connectorProc.WaitForExit(5000) } catch {}
  }
  Remove-Item -LiteralPath $ConnectorPid -Force -ErrorAction SilentlyContinue
}

function Show-ConnectorStatus {
  if ($script:connectorProc -and -not $script:connectorProc.HasExited) {
    $message = "Status: running (PID $($script:connectorProc.Id))`nConfig: $ConfigPath"
    $icon = [System.Windows.Forms.ToolTipIcon]::Info
  } else {
    $message = "Status: stopped`nConfig: $ConfigPath"
    $icon = [System.Windows.Forms.ToolTipIcon]::Warning
  }
  [void]$script:notify.ShowBalloonTip(4000, 'feedstock connector', $message, $icon)
}

function Open-ConnectorLog {
  if (Test-Path -LiteralPath $StdoutLog) {
    Start-Process -FilePath 'notepad.exe' -ArgumentList ('"' + $StdoutLog + '"')
  } else {
    [System.Windows.Forms.MessageBox]::Show("Log file not found: $StdoutLog", 'feedstock connector') | Out-Null
  }
}

function Open-DataDirectory {
  Start-Process -FilePath 'explorer.exe' -ArgumentList ('"' + $DataDir + '"')
}

try {
  $sha = [System.Security.Cryptography.SHA256]::Create()
  $bytes = $sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($InstallDir.ToLowerInvariant()))
  $hash = -join ($bytes | ForEach-Object { $_.ToString('x2') })
  $mutexName = 'Local\FeedstockConnectorTray-' + $hash.Substring(0, 24)
  $script:mutex = New-Object -TypeName System.Threading.Mutex -ArgumentList @($false, $mutexName)
  if (-not $script:mutex.WaitOne(0)) { exit 0 }
} catch {
  # A missing mutex must not prevent the tray from running; the installer uses pid files.
}

Set-Content -LiteralPath $TrayPid -Value ([string]$PID) -Encoding ASCII

try {
  $script:notify = New-Object -TypeName System.Windows.Forms.NotifyIcon
  $script:notify.Icon = [System.Drawing.SystemIcons]::Application
  $script:notify.Text = 'feedstock connector'
  $script:notify.Visible = $true

  $menu = New-Object -TypeName System.Windows.Forms.ContextMenuStrip
  $itemStatus = New-Object -TypeName System.Windows.Forms.ToolStripMenuItem -ArgumentList 'Status'
  $itemStatus.Add_Click({ Show-ConnectorStatus })
  $itemLog = New-Object -TypeName System.Windows.Forms.ToolStripMenuItem -ArgumentList 'Open log'
  $itemLog.Add_Click({ Open-ConnectorLog })
  $itemData = New-Object -TypeName System.Windows.Forms.ToolStripMenuItem -ArgumentList 'Open data directory'
  $itemData.Add_Click({ Open-DataDirectory })
  $itemRestart = New-Object -TypeName System.Windows.Forms.ToolStripMenuItem -ArgumentList 'Restart connector'
  $itemRestart.Add_Click({ Stop-Connector; Start-Connector })
  $itemExit = New-Object -TypeName System.Windows.Forms.ToolStripMenuItem -ArgumentList 'Exit'
  $itemExit.Add_Click({
    $script:exiting = $true
    Stop-Connector
    if ($script:timer) { $script:timer.Stop() }
    if ($script:notify) { $script:notify.Visible = $false }
    [System.Windows.Forms.Application]::Exit()
  })
  [void]$menu.Items.Add($itemStatus)
  [void]$menu.Items.Add($itemLog)
  [void]$menu.Items.Add($itemData)
  [void]$menu.Items.Add($itemRestart)
  [void]$menu.Items.Add((New-Object -TypeName System.Windows.Forms.ToolStripSeparator))
  [void]$menu.Items.Add($itemExit)
  $script:notify.ContextMenuStrip = $menu
  $script:notify.Add_DoubleClick({ Show-ConnectorStatus })

  try {
    Start-Connector
  } catch {
    [System.Windows.Forms.MessageBox]::Show("Failed to start connector: $($_.Exception.Message)", 'feedstock connector') | Out-Null
  }

  $script:timer = New-Object -TypeName System.Windows.Forms.Timer
  $script:timer.Interval = 5000
  $script:timer.Add_Tick({
    if ($script:exiting) { return }
    if ((-not $script:connectorProc) -or $script:connectorProc.HasExited) {
      if ($script:notify) { $script:notify.Text = 'feedstock connector - stopped' }
      if (-not $script:notifiedStopped) {
        $script:notifiedStopped = $true
        if ($script:notify) {
          [void]$script:notify.ShowBalloonTip(4000, 'feedstock connector', 'Connector process exited. Check the log and restart.', [System.Windows.Forms.ToolTipIcon]::Warning)
        }
      }
    } else {
      if ($script:notify) { $script:notify.Text = 'feedstock connector - running' }
      $script:notifiedStopped = $false
    }
  })
  $script:timer.Start()

  $context = New-Object -TypeName System.Windows.Forms.ApplicationContext
  [System.Windows.Forms.Application]::Run($context)
} finally {
  $script:exiting = $true
  if ($script:timer) { try { $script:timer.Stop() } catch {} }
  Stop-Connector
  if ($script:notify) {
    try { $script:notify.Visible = $false } catch {}
    try { $script:notify.Dispose() } catch {}
  }
  Remove-Item -LiteralPath $TrayPid -Force -ErrorAction SilentlyContinue
  if ($script:mutex) { try { $script:mutex.ReleaseMutex() } catch {} }
}

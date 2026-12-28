# feedstock connector tray app (Windows, per-user).
# Starts the bundled Node runtime in the background, shows a tray icon, and offers
# status/log/restart/MCP copy/exit controls. It does not require administrator privileges.
[CmdletBinding()]
param(
  [string]$InstallDir = '',
  [switch]$NotifyStarted
)

$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing

# UI text follows the Windows display language: Chinese for zh-* (UI culture), English otherwise.
$script:IsChinese = $false
try {
  $uiCulture = [System.Globalization.CultureInfo]::CurrentUICulture.Name
  if ([string]::IsNullOrWhiteSpace($uiCulture)) { $uiCulture = [System.Globalization.CultureInfo]::InstalledUICulture.Name }
  $script:IsChinese = ([string]$uiCulture).ToLowerInvariant().StartsWith('zh')
} catch {
  $script:IsChinese = $false
}

if ($script:IsChinese) {
  $script:T = @{
    MenuStatus = '状态'
    MenuOpenLog = '打开日志'
    MenuOpenData = '打开数据目录'
    MenuRestart = '重启连接器'
    MenuAutoStart = '随 Windows 启动'
    MenuCopyMcp = '复制 MCP 服务器信息'
    MenuExit = '退出'
  }
} else {
  $script:T = @{
    MenuStatus = 'Status'
    MenuOpenLog = 'Open log'
    MenuOpenData = 'Open data directory'
    MenuRestart = 'Restart connector'
    MenuAutoStart = 'Start with Windows'
    MenuCopyMcp = 'Copy MCP server info'
    MenuExit = 'Exit'
  }
}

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
$IconPath = Join-Path $AppDir 'feedstock-connector.ico'
$StdoutLog = Join-Path $LogDir 'connector.out.log'
$StderrLog = Join-Path $LogDir 'connector.err.log'
$ConnectorPid = Join-Path $LogDir 'connector.pid'
$TrayPid = Join-Path $LogDir 'tray.pid'
$script:powershellExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$script:trayScriptPath = $PSCommandPath
if (-not $script:trayScriptPath) { $script:trayScriptPath = Join-Path $AppDir 'feedstock-connector-tray.ps1' }
$script:startupShortcut = $null
$startupDir = [Environment]::GetFolderPath('Startup')
if ($startupDir) { $script:startupShortcut = Join-Path $startupDir 'feedstock-connector-tray.lnk' }

function Show-Message {
  param([string]$Message, [System.Windows.Forms.MessageBoxIcon]$Icon = [System.Windows.Forms.MessageBoxIcon]::Information)
  [void][System.Windows.Forms.MessageBox]::Show($Message, 'feedstock connector', [System.Windows.Forms.MessageBoxButtons]::OK, $Icon)
}

if (-not (Test-Path -LiteralPath $NodeExe)) {
  Show-Message (('Bundled Node runtime not found: {0}' -f $NodeExe)) ([System.Windows.Forms.MessageBoxIcon]::Error)
  exit 1
}
if (-not (Test-Path -LiteralPath $ConfigPath)) {
  Show-Message (("Connector configuration not found: {0}`nRun setup first." -f $ConfigPath)) ([System.Windows.Forms.MessageBoxIcon]::Error)
  exit 1
}
New-Item -ItemType Directory -Force -Path $LogDir | Out-Null

$script:connectorProc = $null
$script:exiting = $false
$script:notifiedStopped = $false
$script:notify = $null
$script:trayIcon = $null
$script:timer = $null
$script:mutex = $null

function Get-McpEndpoint {
  try {
    if (-not (Test-Path -LiteralPath $ConfigPath)) { return '' }
    $cfg = Get-Content -LiteralPath $ConfigPath -Raw -ErrorAction Stop | ConvertFrom-Json
    $listenPort = 0
    $mcpPort = 0
    if ($null -ne $cfg.listen_port) { [void][int]::TryParse([string]$cfg.listen_port, [ref]$listenPort) }
    if ($null -ne $cfg.mcp_listen_port) { [void][int]::TryParse([string]$cfg.mcp_listen_port, [ref]$mcpPort) }
    if ($mcpPort -le 0 -and $listenPort -gt 0 -and $listenPort -lt 65535) { $mcpPort = $listenPort + 1 }
    if ($mcpPort -gt 0) { return "http://127.0.0.1:$mcpPort/mcp" }
  } catch {}
  return ''
}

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
    $message = ("Status: running (PID {0})`nConfig: {1}" -f $script:connectorProc.Id, $ConfigPath)
    $icon = [System.Windows.Forms.MessageBoxIcon]::Information
  } else {
    $message = ("Status: stopped`nConfig: {0}" -f $ConfigPath)
    $icon = [System.Windows.Forms.MessageBoxIcon]::Warning
  }
  Show-Message $message $icon
}

function Set-ClipboardText {
  param([string]$Text)
  $lastError = $null
  for ($attempt = 0; $attempt -lt 4; $attempt++) {
    try {
      [System.Windows.Forms.Clipboard]::SetDataObject($Text, $true, 10, 100)
      return
    } catch {
      $lastError = $_
    }
    try {
      [System.Windows.Forms.Clipboard]::SetText($Text, [System.Windows.Forms.TextDataFormat]::UnicodeText)
      return
    } catch {
      $lastError = $_
    }
    Start-Sleep -Milliseconds 200
  }
  if ($lastError) {
    throw ('The clipboard is busy or unavailable. Please try again. (' + $lastError.Exception.Message + ')')
  }
}

function Copy-McpServerInfo {
  $controlCmd = Join-Path $InstallDir 'connector.cmd'
  try {
    if (-not (Test-Path -LiteralPath $controlCmd)) { throw (('Connector control entry not found: {0}' -f $controlCmd)) }
    $psi = New-Object System.Diagnostics.ProcessStartInfo
    if ($env:ComSpec) { $psi.FileName = $env:ComSpec } else { $psi.FileName = 'cmd.exe' }
    $psi.Arguments = '/d /s /c ""' + $controlCmd + '" mcp config --client"'
    $psi.WorkingDirectory = $InstallDir
    $psi.UseShellExecute = $false
    $psi.CreateNoWindow = $true
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.StandardOutputEncoding = [System.Text.Encoding]::UTF8
    $psi.StandardErrorEncoding = [System.Text.Encoding]::UTF8
    $proc = [System.Diagnostics.Process]::Start($psi)
    $stdout = $proc.StandardOutput.ReadToEnd()
    $stderr = $proc.StandardError.ReadToEnd()
    $proc.WaitForExit()
    if ($proc.ExitCode -ne 0) {
      $detail = [string]$stderr
      if ([string]::IsNullOrWhiteSpace($detail)) { $detail = [string]$stdout }
      $detail = $detail.Trim()
      throw (('Connector control entry exited with code {0}: {1}' -f $proc.ExitCode, $detail))
    }
    $json = ([string]$stdout).Trim()
    if ([string]::IsNullOrWhiteSpace($json)) { throw 'MCP configuration output was empty.' }
    Set-ClipboardText $json
    Show-Message "MCP server information copied to the clipboard.`n`nIt contains an access token (PAT); do not share it or write it to public logs." ([System.Windows.Forms.MessageBoxIcon]::Information)
  } catch {
    Show-Message (('Unable to copy MCP server information: {0}' -f $_.Exception.Message)) ([System.Windows.Forms.MessageBoxIcon]::Error)
  }
}

function Open-ConnectorLog {
  if (Test-Path -LiteralPath $StdoutLog) {
    Start-Process -FilePath 'notepad.exe' -ArgumentList ('"' + $StdoutLog + '"')
  } else {
    Show-Message (('Log file not found: {0}' -f $StdoutLog)) ([System.Windows.Forms.MessageBoxIcon]::Warning)
  }
}

function Open-DataDirectory {
  Start-Process -FilePath 'explorer.exe' -ArgumentList ('"' + $DataDir + '"')
}

function Set-TrayAutoStart {
  param([bool]$Enabled)
  if (-not $script:startupShortcut) { return $false }
  if ($Enabled) {
    $parent = Split-Path -Parent $script:startupShortcut
    if ($parent) { New-Item -ItemType Directory -Force -Path $parent | Out-Null }
    $arguments = '-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "' + $script:trayScriptPath + '"'
    $shell = New-Object -ComObject WScript.Shell
    $shortcut = $shell.CreateShortcut($script:startupShortcut)
    $shortcut.TargetPath = $script:powershellExe
    $shortcut.Arguments = $arguments
    $shortcut.WorkingDirectory = $InstallDir
    $shortcut.WindowStyle = 7
    $shortcut.Description = 'feedstock connector tray (autostart)'
    if (Test-Path -LiteralPath $IconPath) { $shortcut.IconLocation = $IconPath }
    $shortcut.Save()
    return $true
  }
  Remove-Item -LiteralPath $script:startupShortcut -Force -ErrorAction SilentlyContinue
  return $false
}

try {
  $sha = [System.Security.Cryptography.SHA256]::Create()
  $bytes = $sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($InstallDir.ToLowerInvariant()))
  $hash = -join ($bytes | ForEach-Object { $_.ToString('x2') })
  $mutexName = 'Local\FeedstockConnectorTray-' + $hash.Substring(0, 24)
  $script:mutex = New-Object -TypeName System.Threading.Mutex -ArgumentList @($false, $mutexName)
  if (-not $script:mutex.WaitOne(0)) {
    if ($NotifyStarted) { Show-Message 'The feedstock connector tray is already running.' ([System.Windows.Forms.MessageBoxIcon]::Information) }
    exit 0
  }
} catch {
  # A missing mutex must not prevent the tray from running; the installer uses pid files.
}

Set-Content -LiteralPath $TrayPid -Value ([string]$PID) -Encoding ASCII

try {
  $script:notify = New-Object -TypeName System.Windows.Forms.NotifyIcon
  try {
    if (Test-Path -LiteralPath $IconPath) {
      $script:trayIcon = New-Object System.Drawing.Icon($IconPath)
      $script:notify.Icon = $script:trayIcon
    } else {
      $script:notify.Icon = [System.Drawing.SystemIcons]::Application
    }
  } catch {
    $script:notify.Icon = [System.Drawing.SystemIcons]::Application
  }
  $script:notify.Text = 'feedstock connector - running'
  $script:notify.Visible = $true

  $menu = New-Object -TypeName System.Windows.Forms.ContextMenuStrip
  $itemStatus = New-Object -TypeName System.Windows.Forms.ToolStripMenuItem -ArgumentList $script:T.MenuStatus
  $itemStatus.Add_Click({ Show-ConnectorStatus })
  $itemLog = New-Object -TypeName System.Windows.Forms.ToolStripMenuItem -ArgumentList $script:T.MenuOpenLog
  $itemLog.Add_Click({ Open-ConnectorLog })
  $itemData = New-Object -TypeName System.Windows.Forms.ToolStripMenuItem -ArgumentList $script:T.MenuOpenData
  $itemData.Add_Click({ Open-DataDirectory })
  $itemRestart = New-Object -TypeName System.Windows.Forms.ToolStripMenuItem -ArgumentList $script:T.MenuRestart
  $itemRestart.Add_Click({ Stop-Connector; Start-Connector })
  $itemAutoStart = New-Object -TypeName System.Windows.Forms.ToolStripMenuItem -ArgumentList $script:T.MenuAutoStart
  if ($script:startupShortcut) { $itemAutoStart.Checked = Test-Path -LiteralPath $script:startupShortcut }
  $itemAutoStart.Add_Click({
    if (-not $script:startupShortcut) { return }
    $newState = -not $script:autoStartItem.Checked
    try {
      [void](Set-TrayAutoStart -Enabled $newState)
      $script:autoStartItem.Checked = $newState
    } catch {
      Show-Message (('Unable to update auto-start: {0}' -f $_.Exception.Message)) ([System.Windows.Forms.MessageBoxIcon]::Error)
    }
  })
  $script:autoStartItem = $itemAutoStart
  $itemCopyMcp = New-Object -TypeName System.Windows.Forms.ToolStripMenuItem -ArgumentList $script:T.MenuCopyMcp
  $itemCopyMcp.Add_Click({ Copy-McpServerInfo })
  $itemExit = New-Object -TypeName System.Windows.Forms.ToolStripMenuItem -ArgumentList $script:T.MenuExit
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
  [void]$menu.Items.Add($itemAutoStart)
  [void]$menu.Items.Add($itemCopyMcp)
  [void]$menu.Items.Add((New-Object -TypeName System.Windows.Forms.ToolStripSeparator))
  [void]$menu.Items.Add($itemExit)
  $script:notify.ContextMenuStrip = $menu
  $script:notify.Add_DoubleClick({ Show-ConnectorStatus })

  $started = $false
  try {
    Start-Connector
    $started = $true
  } catch {
    Show-Message (('Failed to start connector: {0}' -f $_.Exception.Message)) ([System.Windows.Forms.MessageBoxIcon]::Error)
  }
  if ($started -and $NotifyStarted) {
    Start-Sleep -Milliseconds 400
    if ($script:connectorProc -and -not $script:connectorProc.HasExited) {
      $mcpEndpoint = Get-McpEndpoint
      if ($mcpEndpoint) { Show-Message (("feedstock connector has been installed and started.`n`nMCP endpoint: {0}`nUse the tray menu to copy the MCP server information." -f $mcpEndpoint)) ([System.Windows.Forms.MessageBoxIcon]::Information) }
      else { Show-Message "feedstock connector has been installed and started.`n`nUse the tray menu to copy the MCP server information." ([System.Windows.Forms.MessageBoxIcon]::Information) }
    }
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
  if ($script:trayIcon) { try { $script:trayIcon.Dispose() } catch {} }
  Remove-Item -LiteralPath $TrayPid -Force -ErrorAction SilentlyContinue
  if ($script:mutex) { try { $script:mutex.ReleaseMutex() } catch {} }
}

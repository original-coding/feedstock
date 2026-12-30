# feedstock-connector-managed: v1
# feedstock 连接器托盘应用（Windows，当前用户；由连接器安装器安装为 <InstallDir>\app\feedstock-connector-tray.ps1）。
# 启动并守护 app\bin\feedstock-connector.exe serve --config <data>\connector.json（后台、无控制台窗口），
# 提供状态/日志/数据目录/重启/自启/MCP 信息/退出菜单。菜单中的状态与 MCP 信息通过控制入口调用 Go 二进制。
# 不注册 Windows Service；不依赖 Node（pid/命令行归属核对兼容基线 Node 进程）。编码：UTF-8（带 BOM）+ CRLF。
[CmdletBinding()]
param(
  [string]$InstallDir = '',
  [switch]$NotifyStarted
)

$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing

# UI 文本跟随 Windows 显示语言：中文界面用中文，其他用英文。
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
    Title = 'feedstock 连接器'
    Running = 'feedstock connector - running'
    Stopped = 'feedstock connector - stopped'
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
    Title = 'feedstock connector'
    Running = 'feedstock connector - running'
    Stopped = 'feedstock connector - stopped'
  }
}

function Resolve-InstallDir {
  param([string]$Requested)
  if (-not [string]::IsNullOrWhiteSpace($Requested)) {
    return [System.IO.Path]::GetFullPath($Requested).TrimEnd('\')
  }
  $scriptDir = $PSScriptRoot
  if ((Split-Path -Leaf $scriptDir) -ieq 'app') {
    return [System.IO.Path]::GetFullPath((Split-Path -Parent $scriptDir)).TrimEnd('\')
  }
  if (Test-Path -LiteralPath (Join-Path $scriptDir 'app\bin\feedstock-connector.exe') -PathType Leaf) {
    return [System.IO.Path]::GetFullPath($scriptDir).TrimEnd('\')
  }
  return [System.IO.Path]::GetFullPath($scriptDir).TrimEnd('\')
}

$InstallDir = Resolve-InstallDir $InstallDir
$AppDir = Join-Path $InstallDir 'app'
$DataDir = Join-Path $InstallDir 'data'
$ConfigPath = Join-Path $DataDir 'connector.json'
$LogDir = Join-Path $InstallDir 'logs'
$Exe = Join-Path $AppDir 'bin\feedstock-connector.exe'
$IconPath = Join-Path $AppDir 'feedstock-connector.ico'
$StdoutLog = Join-Path $LogDir 'connector.out.log'
$StderrLog = Join-Path $LogDir 'connector.err.log'
$ConnectorPid = Join-Path $LogDir 'connector.pid'
$TrayPid = Join-Path $LogDir 'tray.pid'
$script:powershellExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$script:trayScriptPath = $PSCommandPath
if ([string]::IsNullOrEmpty($script:trayScriptPath)) { $script:trayScriptPath = Join-Path $AppDir 'feedstock-connector-tray.ps1' }
$script:startupShortcut = $null
$startupDir = [Environment]::GetFolderPath('Startup')
if ($startupDir) { $script:startupShortcut = Join-Path $startupDir 'feedstock-connector-tray.lnk' }

function Show-Message {
  param([string]$Message, [System.Windows.Forms.MessageBoxIcon]$Icon = [System.Windows.Forms.MessageBoxIcon]::Information)
  [void][System.Windows.Forms.MessageBox]::Show($Message, $script:T.Title, [System.Windows.Forms.MessageBoxButtons]::OK, $Icon)
}

if (-not (Test-Path -LiteralPath $Exe -PathType Leaf)) {
  Show-Message (("Connector binary not found: {0}`nReinstall the connector package." -f $Exe)) ([System.Windows.Forms.MessageBoxIcon]::Error)
  exit 1
}
if (-not (Test-Path -LiteralPath $ConfigPath -PathType Leaf)) {
  Show-Message (("Connector configuration not found: {0}`nRun setup first." -f $ConfigPath)) ([System.Windows.Forms.MessageBoxIcon]::Error)
  exit 1
}
New-Item -ItemType Directory -Force -Path $LogDir | Out-Null

$script:connectorProc = $null
$script:connectorPid = 0
$script:exiting = $false
$script:notifiedStopped = $false
$script:notify = $null
$script:trayIcon = $null
$script:timer = $null
$script:mutex = $null
$script:autoStartItem = $null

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

# 读取 connector.pid 并按命令行核对归属：owned / foreign / unknown；CIM 不可用时返回 unknown（保守）。
function Get-ConnectorPidOwnership {
  $result = @{ Pid = 0; State = 'none' }
  if (-not (Test-Path -LiteralPath $ConnectorPid -PathType Leaf)) { return $result }
  $raw = ''
  try { $raw = ([string](Get-Content -LiteralPath $ConnectorPid -Raw -ErrorAction Stop)).Trim() } catch { return $result }
  if ($raw -notmatch '^\d+$') { return $result }
  $procId = [int]$raw
  if ($procId -le 1) { return $result }
  $result.Pid = $procId
  $alive = $false
  try { $alive = $null -ne (Get-Process -Id $procId -ErrorAction SilentlyContinue) } catch { $alive = $false }
  if (-not $alive) { $result.State = 'stale'; return $result }
  try {
    $proc = Get-CimInstance Win32_Process -Filter ("ProcessId = " + $procId) -ErrorAction Stop
    if ($null -eq $proc) { $result.State = 'stale'; return $result }
    $cmd = [string]$proc.CommandLine
    if ([string]::IsNullOrWhiteSpace($cmd)) { $result.State = 'unknown'; return $result }
    $cfg = $ConfigPath.ToLowerInvariant()
    $cmdLower = $cmd.ToLowerInvariant()
    $marker = ($cmdLower.Contains('feedstock-connector') -or $cmdLower.Contains('server.js'))
    if ($cmdLower.Contains($cfg) -and $marker) { $result.State = 'owned' } else { $result.State = 'foreign' }
  } catch {
    $result.State = 'unknown'
  }
  return $result
}

function Start-Connector {
  if ($script:connectorProc -and -not $script:connectorProc.HasExited) { return }
  $state = Get-ConnectorPidOwnership
  if ($state.State -eq 'owned' -or $state.State -eq 'unknown') {
    # 已有本实例连接器在运行（或无法核对归属）：不重复启动。
    $script:connectorPid = [int]$state.Pid
    return
  }
  if ($state.State -eq 'stale' -or $state.State -eq 'foreign') {
    Remove-Item -LiteralPath $ConnectorPid -Force -ErrorAction SilentlyContinue
  }
  $argLine = 'serve --config "' + $ConfigPath + '"'
  $script:connectorProc = Start-Process -FilePath $Exe -ArgumentList $argLine -WorkingDirectory $AppDir -WindowStyle Hidden -PassThru -RedirectStandardOutput $StdoutLog -RedirectStandardError $StderrLog
  $script:connectorPid = $script:connectorProc.Id
  Set-Content -LiteralPath $ConnectorPid -Value ([string]$script:connectorProc.Id) -Encoding ASCII
  $script:notifiedStopped = $false
}

function Stop-Connector {
  $stopped = $false
  if ($script:connectorProc -and -not $script:connectorProc.HasExited) {
    try { $script:connectorProc.Kill() } catch {}
    try { [void]$script:connectorProc.WaitForExit(5000) } catch {}
    $stopped = $true
  } elseif ($script:connectorPid -gt 0) {
    $state = Get-ConnectorPidOwnership
    if ($state.State -eq 'owned') {
      try { Stop-Process -Id ([int]$state.Pid) -Force -ErrorAction Stop; $stopped = $true } catch {}
    } elseif ($state.State -eq 'unknown') {
      # CIM 不可用：不杀无法核对归属的进程，只清理陈旧 pid 文件。
      $stopped = $false
    }
  }
  $script:connectorProc = $null
  $script:connectorPid = 0
  Remove-Item -LiteralPath $ConnectorPid -Force -ErrorAction SilentlyContinue
  return $stopped
}

# 通过控制入口模式调用 Go 二进制并捕获输出（不经过 cmd/PowerShell 转发）。
function Invoke-ControlCommand {
  param([string]$Arguments, [int]$TimeoutMs = 20000)
  $psi = New-Object System.Diagnostics.ProcessStartInfo
  $psi.FileName = $Exe
  $psi.Arguments = $Arguments
  $psi.WorkingDirectory = $InstallDir
  $psi.UseShellExecute = $false
  $psi.CreateNoWindow = $true
  $psi.RedirectStandardOutput = $true
  $psi.RedirectStandardError = $true
  $psi.StandardOutputEncoding = [System.Text.Encoding]::UTF8
  $psi.StandardErrorEncoding = [System.Text.Encoding]::UTF8
  $psi.EnvironmentVariables['FEEDSTOCK_CONNECTOR_CONTROL_ENTRY'] = '1'
  $psi.EnvironmentVariables['FEEDSTOCK_CONNECTOR_INSTALL_DIR'] = $InstallDir
  $proc = [System.Diagnostics.Process]::Start($psi)
  $stdout = $proc.StandardOutput.ReadToEnd()
  $stderr = $proc.StandardError.ReadToEnd()
  if (-not $proc.WaitForExit($TimeoutMs)) {
    try { $proc.Kill() } catch {}
    return @{ ExitCode = 1; Stdout = $stdout; Stderr = 'command timed out' }
  }
  return @{ ExitCode = $proc.ExitCode; Stdout = $stdout; Stderr = $stderr }
}

function Show-ConnectorStatus {
  try {
    $res = Invoke-ControlCommand -Arguments 'status'
    $text = ([string]$res.Stdout).Trim()
    if ($res.ExitCode -eq 0 -and $text.Length -gt 0) {
      Show-Message $text ([System.Windows.Forms.MessageBoxIcon]::Information)
      return
    }
    $detail = ([string]$res.Stderr).Trim()
    if ($detail.Length -eq 0) { $detail = 'status unavailable' }
    Show-Message $detail ([System.Windows.Forms.MessageBoxIcon]::Warning)
  } catch {
    Show-Message (('Unable to read connector status: {0}' -f $_.Exception.Message)) ([System.Windows.Forms.MessageBoxIcon]::Error)
  }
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
  try {
    $res = Invoke-ControlCommand -Arguments 'mcp config --client'
    if ($res.ExitCode -ne 0) {
      $detail = ([string]$res.Stderr).Trim()
      if ($detail.Length -eq 0) { $detail = ([string]$res.Stdout).Trim() }
      throw (('mcp config --client exited with code {0}: {1}' -f $res.ExitCode, $detail))
    }
    $json = ([string]$res.Stdout).Trim()
    if ([string]::IsNullOrWhiteSpace($json)) { throw 'MCP configuration output was empty.' }
    Set-ClipboardText $json
    if ($script:IsChinese) {
      Show-Message "MCP 服务器信息已复制到剪贴板。`n`n其中包含访问令牌（PAT），请勿分享或写入公开日志。" ([System.Windows.Forms.MessageBoxIcon]::Information)
    } else {
      Show-Message "MCP server information copied to the clipboard.`n`nIt contains an access token (PAT); do not share it or write it to public logs." ([System.Windows.Forms.MessageBoxIcon]::Information)
    }
  } catch {
    Show-Message (('Unable to copy MCP server information: {0}' -f $_.Exception.Message)) ([System.Windows.Forms.MessageBoxIcon]::Error)
  }
}

function Open-ConnectorLog {
  if (Test-Path -LiteralPath $StdoutLog) {
    Start-Process -FilePath 'notepad.exe' -ArgumentList ('"' + $StdoutLog + '"')
  } elseif (Test-Path -LiteralPath $StderrLog) {
    Start-Process -FilePath 'notepad.exe' -ArgumentList ('"' + $StderrLog + '"')
  } else {
    Show-Message (("Log file not found: {0}" -f $StdoutLog)) ([System.Windows.Forms.MessageBoxIcon]::Warning)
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
    if ($NotifyStarted) {
      if ($script:IsChinese) { Show-Message 'feedstock 连接器托盘已在运行。' } else { Show-Message 'The feedstock connector tray is already running.' }
    }
    exit 0
  }
} catch {
  # 互斥量创建失败不应阻止托盘运行；安装器使用 pid 文件。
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
  $script:notify.Text = $script:T.Running
  $script:notify.Visible = $true

  $menu = New-Object -TypeName System.Windows.Forms.ContextMenuStrip
  $itemStatus = New-Object -TypeName System.Windows.Forms.ToolStripMenuItem -ArgumentList $script:T.MenuStatus
  $itemStatus.Add_Click({ Show-ConnectorStatus })
  $itemLog = New-Object -TypeName System.Windows.Forms.ToolStripMenuItem -ArgumentList $script:T.MenuOpenLog
  $itemLog.Add_Click({ Open-ConnectorLog })
  $itemData = New-Object -TypeName System.Windows.Forms.ToolStripMenuItem -ArgumentList $script:T.MenuOpenData
  $itemData.Add_Click({ Open-DataDirectory })
  $itemRestart = New-Object -TypeName System.Windows.Forms.ToolStripMenuItem -ArgumentList $script:T.MenuRestart
  $itemRestart.Add_Click({ [void](Stop-Connector); Start-Connector })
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
    [void](Stop-Connector)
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
    $mcpEndpoint = Get-McpEndpoint
    if ($script:IsChinese) {
      if ($mcpEndpoint) { Show-Message ("feedstock 连接器已安装并启动。`n`nMCP 地址：{0}`n可在托盘菜单中复制 MCP 服务器信息。" -f $mcpEndpoint) } else { Show-Message "feedstock 连接器已安装并启动。`n`n可在托盘菜单中复制 MCP 服务器信息。" }
    } else {
      if ($mcpEndpoint) { Show-Message (("feedstock connector has been installed and started.`n`nMCP endpoint: {0}`nUse the tray menu to copy the MCP server information." -f $mcpEndpoint)) } else { Show-Message "feedstock connector has been installed and started.`n`nUse the tray menu to copy the MCP server information." }
    }
  }

  $script:timer = New-Object -TypeName System.Windows.Forms.Timer
  $script:timer.Interval = 5000
  $script:timer.Add_Tick({
    if ($script:exiting) { return }
    $running = $false
    if ($script:connectorProc -and -not $script:connectorProc.HasExited) {
      $running = $true
    } else {
      $state = Get-ConnectorPidOwnership
      if ($state.State -eq 'owned' -or $state.State -eq 'unknown') { $running = $true }
    }
    if ($running) {
      if ($script:notify) { $script:notify.Text = $script:T.Running }
      $script:notifiedStopped = $false
    } else {
      if ($script:notify) { $script:notify.Text = $script:T.Stopped }
      if (-not $script:notifiedStopped) {
        $script:notifiedStopped = $true
        if ($script:notify) {
          [void]$script:notify.ShowBalloonTip(4000, $script:T.Title, 'Connector process exited. Check the log and restart.', [System.Windows.Forms.ToolTipIcon]::Warning)
        }
      }
    }
  })
  $script:timer.Start()

  $context = New-Object -TypeName System.Windows.Forms.ApplicationContext
  [System.Windows.Forms.Application]::Run($context)
} finally {
  $script:exiting = $true
  if ($script:timer) { try { $script:timer.Stop() } catch {} }
  [void](Stop-Connector)
  if ($script:notify) {
    try { $script:notify.Visible = $false } catch {}
    try { $script:notify.Dispose() } catch {}
  }
  if ($script:trayIcon) { try { $script:trayIcon.Dispose() } catch {} }
  Remove-Item -LiteralPath $TrayPid -Force -ErrorAction SilentlyContinue
  if ($script:mutex) { try { $script:mutex.ReleaseMutex() } catch {} }
}

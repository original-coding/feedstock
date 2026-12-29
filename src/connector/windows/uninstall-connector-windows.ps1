# feedstock 连接器 Windows 卸载脚本。
# 移除当前用户安装：实例控制入口、app\、日志、旧 skills、install.env/install-info.txt、卸载脚本自身；
# 仅在安全时移除全局 CLI（含配套 feedstock-connector-cli.ps1）、当前实例指针、用户 PATH 中本安装
# 新增的精确条目、快捷方式与卸载注册项。默认保留 data\；-PurgeData 在非交互模式下删除安装目录内的数据目录。
# 交互模式先确认卸载，再询问是否同时清除数据目录（默认否）；非交互（stdin 被重定向）必须显式 -Yes。
# 编码：UTF-8（带 BOM）+ CRLF，供 Windows PowerShell 5.1 正确解析中文。
[CmdletBinding()]
param(
  [string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'feedstock-connector'),
  [switch]$PurgeData,
  [switch]$Yes
)

$ErrorActionPreference = 'Stop'
$CliMarker = 'rem feedstock-connector-managed: v1'
$GlobalCliCmdName = 'feedstock-connector.cmd'
$GlobalCliHelperName = 'feedstock-connector-cli.ps1'

function Fail-Usage {
  param([string]$Message, [string]$Hint = '运行 feedstock-connector uninstall --help 查看用法。')
  [Console]::Error.WriteLine("错误：$Message")
  [Console]::Error.WriteLine("下一步：$Hint")
  exit 2
}

function Test-Interactive {
  try { return (-not [Console]::IsInputRedirected) } catch { return $false }
}

function Read-Confirm {
  param([string]$Prompt)
  if (-not (Test-Interactive)) { return $false }
  try {
    $answer = Read-Host ($Prompt + ' [y/N]')
  } catch {
    return $false
  }
  if ($null -eq $answer) { return $false }
  $text = ([string]$answer).Trim().ToLowerInvariant()
  return ($text -eq 'y' -or $text -eq 'yes' -or $text -eq '是')
}

function Get-ItemIfExists {
  param([string]$Path)
  if ([string]::IsNullOrEmpty($Path)) { return $null }
  try {
    return (Get-Item -LiteralPath $Path -Force -ErrorAction Stop)
  } catch {
    return $null
  }
}

function Test-IsReparsePoint {
  param([string]$Path)
  $item = Get-ItemIfExists $Path
  if ($null -eq $item) { return $false }
  return (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0)
}

function Normalize-WinPath {
  param([string]$Path)
  if ([string]::IsNullOrWhiteSpace($Path)) { return '' }
  $full = [System.IO.Path]::GetFullPath($Path)
  if ($full.Length -gt 3) { $full = $full.TrimEnd('\') }
  return $full
}

function Test-SamePath {
  param([string]$Left, [string]$Right)
  if ([string]::IsNullOrEmpty($Left) -or [string]::IsNullOrEmpty($Right)) { return $false }
  try {
    $a = Normalize-WinPath $Left
    $b = Normalize-WinPath $Right
  } catch {
    return $false
  }
  if ($a.Length -eq 0 -or $b.Length -eq 0) { return $false }
  return [string]::Equals($a, $b, [System.StringComparison]::OrdinalIgnoreCase)
}

function Test-PathInsideDir {
  param([string]$Parent, [string]$Child)
  try {
    $p = Normalize-WinPath $Parent
    $c = Normalize-WinPath $Child
  } catch {
    return $false
  }
  if ($p.Length -eq 0 -or $c.Length -eq 0) { return $false }
  if ([string]::Equals($p, $c, [System.StringComparison]::OrdinalIgnoreCase)) { return $false }
  $prefix = $p
  if (-not $prefix.EndsWith('\')) { $prefix = $prefix + '\' }
  return $c.StartsWith($prefix, [System.StringComparison]::OrdinalIgnoreCase)
}

function Remove-PathSafe {
  param([string]$Path)
  if ([string]::IsNullOrEmpty($Path)) { return }
  $item = Get-ItemIfExists $Path
  if ($null -eq $item) { return }
  if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
    if ($item.PSIsContainer) {
      [System.IO.Directory]::Delete($Path, $false)
    } else {
      [System.IO.File]::Delete($Path)
    }
    return
  }
  Remove-Item -LiteralPath $Path -Recurse -Force -ErrorAction SilentlyContinue
}

function Read-InstallEnv {
  param([string]$Path)
  $map = @{}
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return $map }
  try {
    $text = [System.IO.File]::ReadAllText($Path, [System.Text.Encoding]::UTF8)
  } catch {
    return $map
  }
  if ($text.Length -gt 0 -and [int]$text[0] -eq 0xFEFF) { $text = $text.Substring(1) }
  foreach ($line in ($text -split "`r?`n")) {
    if ($null -eq $line) { continue }
    $l = $line.Trim()
    if ($l.Length -eq 0 -or $l.StartsWith('#')) { continue }
    $idx = $l.IndexOf('=')
    if ($idx -lt 1) { continue }
    $key = $l.Substring(0, $idx).Trim()
    $val = $l.Substring($idx + 1)
    if ($val.Length -ge 2 -and $val.StartsWith('"') -and $val.EndsWith('"')) {
      $val = $val.Substring(1, $val.Length - 2)
      $val = $val.Replace('\\', '\').Replace('\"', '"').Replace('$$', '$')
    } elseif ($val.Length -ge 2 -and $val.StartsWith("'") -and $val.EndsWith("'")) {
      $val = $val.Substring(1, $val.Length - 2)
    }
    $map[$key] = $val
  }
  return $map
}

function Get-EnvValue {
  param([hashtable]$Map, [string]$Key, [string]$Default = '')
  if ($null -ne $Map -and $Map.ContainsKey($Key)) {
    $value = [string]$Map[$Key]
    if ($value.Length -gt 0) { return $value }
  }
  return $Default
}

function Get-UserPathRaw {
  $result = @{ Exists = $false; Value = ''; Kind = [Microsoft.Win32.RegistryValueKind]::ExpandString }
  try {
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $false)
    if ($null -eq $key) { return $result }
    try {
      $value = $key.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
      $kind = $key.GetValueKind('Path')
    } catch {
      $value = $key.GetValue('Path', $null, [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
      $kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
    } finally {
      $key.Close()
    }
    if ($null -eq $value) { return $result }
    return @{ Exists = $true; Value = [string]$value; Kind = $kind }
  } catch {
    return $result
  }
}

function Set-UserPathRaw {
  param([string]$Value, [Microsoft.Win32.RegistryValueKind]$Kind)
  $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
  if ($null -eq $key) { throw '无法打开用户环境变量注册表项 HKCU\Environment' }
  try {
    $key.SetValue('Path', $Value, $Kind)
  } finally {
    $key.Close()
  }
}

function Test-ManagedCliFile {
  param([string]$Path, [string]$Kind)
  $item = Get-ItemIfExists $Path
  if ($null -eq $item -or $item.PSIsContainer) { return $false }
  if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { return $false }
  try {
    $text = [System.IO.File]::ReadAllText($Path, [System.Text.Encoding]::UTF8)
  } catch {
    return $false
  }
  if ($text.Length -gt 0 -and [int]$text[0] -eq 0xFEFF) { $text = $text.Substring(1) }
  if ($Kind -eq 'cmd') {
    return ($text -match '(?im)^\s*rem feedstock-connector-managed: v1\s*$')
  }
  $first = ''
  foreach ($line in ($text -split "`r?`n")) {
    $first = ([string]$line).Trim()
    break
  }
  $hasFirst = [string]::Equals($first, '# feedstock-connector-managed: v1', [System.StringComparison]::Ordinal)
  return ($hasFirst -and ($text.IndexOf($CliMarker, [System.StringComparison]::Ordinal) -ge 0))
}

function Test-ManagedAgentTool {
  param([string]$Path, [string]$ToolName)
  $item = Get-ItemIfExists $Path
  if ($null -eq $item -or $item.PSIsContainer) { return $false }
  if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { return $false }
  try {
    $out = & $Path --version 2>$null
    if ($LASTEXITCODE -ne 0) { return $false }
    $lines = @($out)
    if ($lines.Count -eq 0) { return $false }
    return ([string]$lines[0]).Trim().StartsWith($ToolName + ' ', [System.StringComparison]::Ordinal)
  } catch {
    return $false
  }
}

function Get-PointerState {
  $local = $env:LOCALAPPDATA
  if ([string]::IsNullOrEmpty($local)) {
    return @{ Status = 'invalid'; Path = ''; Value = ''; Reason = 'LOCALAPPDATA 未设置' }
  }
  $dir = Join-Path $local 'feedstock-connector'
  $ptr = Join-Path $dir 'current'
  if (Test-IsReparsePoint $dir) {
    return @{ Status = 'invalid'; Path = $ptr; Value = ''; Reason = "指针目录是符号链接（重解析点）：$dir" }
  }
  $dirItem = Get-ItemIfExists $dir
  if ($null -eq $dirItem) { return @{ Status = 'missing'; Path = $ptr; Value = ''; Reason = '' } }
  if (-not $dirItem.PSIsContainer) {
    return @{ Status = 'invalid'; Path = $ptr; Value = ''; Reason = "指针路径不是目录：$dir" }
  }
  if (Test-IsReparsePoint $ptr) {
    return @{ Status = 'invalid'; Path = $ptr; Value = ''; Reason = "指针文件是符号链接（重解析点）：$ptr" }
  }
  $ptrItem = Get-ItemIfExists $ptr
  if ($null -eq $ptrItem) { return @{ Status = 'missing'; Path = $ptr; Value = ''; Reason = '' } }
  if ($ptrItem.PSIsContainer) {
    return @{ Status = 'invalid'; Path = $ptr; Value = ''; Reason = "指针路径不是普通文件：$ptr" }
  }
  try {
    $raw = [System.IO.File]::ReadAllText($ptr, [System.Text.Encoding]::UTF8)
  } catch {
    return @{ Status = 'invalid'; Path = $ptr; Value = ''; Reason = "无法读取当前实例指针：$ptr" }
  }
  if ($raw.IndexOf([char]0) -ge 0) {
    return @{ Status = 'invalid'; Path = $ptr; Value = ''; Reason = "当前实例指针包含非法 NUL 字节：$ptr" }
  }
  if ($raw.EndsWith("`r`n")) {
    $raw = $raw.Substring(0, $raw.Length - 2)
  } elseif ($raw.EndsWith("`n")) {
    $raw = $raw.Substring(0, $raw.Length - 1)
  }
  if ($raw.Length -eq 0) {
    return @{ Status = 'invalid'; Path = $ptr; Value = ''; Reason = "当前实例指针内容为空：$ptr" }
  }
  foreach ($ch in $raw.ToCharArray()) {
    $code = [int]$ch
    if ($code -lt 32 -or $code -eq 127) {
      return @{ Status = 'invalid'; Path = $ptr; Value = ''; Reason = "当前实例指针内容非法（必须是单行绝对路径）：$ptr" }
    }
  }
  if (-not [System.IO.Path]::IsPathRooted($raw)) {
    return @{ Status = 'invalid'; Path = $ptr; Value = ''; Reason = "当前实例指针不是绝对路径：$ptr" }
  }
  $norm = Normalize-WinPath $raw
  if (-not [string]::Equals($norm, $raw.TrimEnd('\'), [System.StringComparison]::OrdinalIgnoreCase)) {
    return @{ Status = 'invalid'; Path = $ptr; Value = ''; Reason = "当前实例指针包含非规范路径：$ptr" }
  }
  if (Test-SamePath $norm $InstallDir) { return @{ Status = 'self'; Path = $ptr; Value = $norm; Reason = '' } }
  return @{ Status = 'other'; Path = $ptr; Value = $norm; Reason = '' }
}

function Get-ConnectorCommandPatterns {
  param([string]$ConfigPath)
  $escapedConfig = [Management.Automation.WildcardPattern]::Escape($ConfigPath)
  return @('*server.js*', ('*' + $escapedConfig + '*'))
}

function Get-TrayCommandPatterns {
  param([string]$TrayScript, [string]$InstallDir)
  $escapedTray = [Management.Automation.WildcardPattern]::Escape($TrayScript)
  $escapedInstall = [Management.Automation.WildcardPattern]::Escape($InstallDir)
  return @(('*' + $escapedTray + '*'), ('*' + $escapedInstall + '*'))
}

function Stop-ProcessFromPidFile {
  param([string]$Path, [string]$ProcessName, [string[]]$CommandPatterns)
  if (-not (Test-Path -LiteralPath $Path)) { return }
  $raw = Get-Content -LiteralPath $Path -ErrorAction SilentlyContinue | Select-Object -First 1
  if ($raw -and ([string]$raw).Trim() -match '^\d+$') {
    $processId = [int](([string]$raw).Trim())
    if ($processId -gt 1) {
      $owned = $false
      # 按命令行核对归属，避免 pid 被复用后误杀其他进程；CIM 不可用时保守不杀，仅清理 pid 文件。
      try {
        $info = Get-CimInstance Win32_Process -Filter "ProcessId = $processId" -ErrorAction Stop
        if ($null -ne $info -and $info.Name -and $info.CommandLine) {
          $nameOk = ([string]$info.Name -ieq $ProcessName)
          $matchOk = $true
          foreach ($pattern in $CommandPatterns) {
            if (([string]$info.CommandLine) -notlike $pattern) { $matchOk = $false }
          }
          if ($nameOk -and $matchOk) { $owned = $true }
        }
      } catch {
        $owned = $false
      }
      if ($owned) { Stop-Process -Id $processId -Force -ErrorAction SilentlyContinue }
    }
  }
  Remove-Item -LiteralPath $Path -Force -ErrorAction SilentlyContinue
}

function Stop-Existing {
  param([string]$LogDir, [string]$ConfigPath, [string]$TrayScript, [string]$InstallDir)
  Stop-ProcessFromPidFile (Join-Path $LogDir 'tray.pid') -ProcessName 'powershell.exe' -CommandPatterns (Get-TrayCommandPatterns -TrayScript $TrayScript -InstallDir $InstallDir)
  Stop-ProcessFromPidFile (Join-Path $LogDir 'connector.pid') -ProcessName 'node.exe' -CommandPatterns (Get-ConnectorCommandPatterns -ConfigPath $ConfigPath)
  try {
    $pattern = '*' + [Management.Automation.WildcardPattern]::Escape($ConfigPath) + '*'
    Get-CimInstance Win32_Process -Filter "Name = 'node.exe'" -ErrorAction SilentlyContinue |
      Where-Object { $_.CommandLine -and $_.CommandLine -like $pattern } |
      ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
  } catch {
  }
  try {
    $trayPattern = '*' + [Management.Automation.WildcardPattern]::Escape($TrayScript) + '*'
    Get-CimInstance Win32_Process -Filter "Name = 'powershell.exe'" -ErrorAction SilentlyContinue |
      Where-Object { $_.CommandLine -and $_.CommandLine -like $trayPattern } |
      ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
  } catch {
  }
}

function Test-ShortcutOwnedByInstall {
  param([string]$ShortcutPath, [string]$TrayScript, [string]$UninstallScript, [string]$InstallDir)
  $item = Get-ItemIfExists $ShortcutPath
  if ($null -eq $item -or $item.PSIsContainer) { return $false }
  try {
    $shell = New-Object -ComObject WScript.Shell
    $shortcut = $shell.CreateShortcut($ShortcutPath)
    $text = ([string]$shortcut.TargetPath) + ' ' + ([string]$shortcut.Arguments) + ' ' + ([string]$shortcut.WorkingDirectory)
  } catch {
    return $false
  }
  if ($text.IndexOf($TrayScript, [System.StringComparison]::OrdinalIgnoreCase) -ge 0) { return $true }
  if ($text.IndexOf($UninstallScript, [System.StringComparison]::OrdinalIgnoreCase) -ge 0) { return $true }
  if ($text.IndexOf(('"' + $InstallDir + '"'), [System.StringComparison]::OrdinalIgnoreCase) -ge 0) { return $true }
  return $false
}

function Remove-ShortcutIfOwned {
  param([string]$Path, [string]$Label, [string]$TrayScript, [string]$UninstallScript, [string]$InstallDir)
  $item = Get-ItemIfExists $Path
  if ($null -eq $item) { return }
  if (Test-ShortcutOwnedByInstall -ShortcutPath $Path -TrayScript $TrayScript -UninstallScript $UninstallScript -InstallDir $InstallDir) {
    Remove-Item -LiteralPath $Path -Force -ErrorAction SilentlyContinue
    if (-not (Test-Path -LiteralPath $Path)) { Write-Host "已移除快捷方式：$Label" }
  } else {
    Write-Host "保留非本安装的快捷方式：$Path"
  }
}

if ([string]::IsNullOrWhiteSpace($InstallDir)) {
  Fail-Usage '安装目录不能为空。' '请传入 -InstallDir <目录>。'
}
$InstallDir = Normalize-WinPath $InstallDir
if (Test-IsReparsePoint $InstallDir) {
  Fail-Usage "安装目录是符号链接（重解析点），已拒绝卸载：$InstallDir" '请手动检查并移除该链接后重试。'
}

$AppDir = Join-Path $InstallDir 'app'
$LogDir = Join-Path $InstallDir 'logs'
$LegacySkillsDir = Join-Path $InstallDir 'skills'
$envFile = Join-Path $InstallDir 'install.env'
$TrayScript = Join-Path $AppDir 'feedstock-connector-tray.ps1'
$UninstallScript = Join-Path $InstallDir 'uninstall-connector-windows.ps1'
$UninstallCmd = Join-Path $InstallDir 'uninstall-connector-windows.cmd'
$ControlCmd = Join-Path $InstallDir 'connector.cmd'
$ControlPs1 = Join-Path $InstallDir 'connector.ps1'
$LegacyDataSkillsDir = Join-Path $InstallDir 'data\skills'

$envMap = @{}
if (Test-IsReparsePoint $envFile) {
  $envMap = @{}
} else {
  $envMap = Read-InstallEnv -Path $envFile
}

$DataDir = Join-Path $InstallDir 'data'
$dataDirRaw = Get-EnvValue -Map $envMap -Key 'CONNECTOR_DATA_DIR'
if ($dataDirRaw.Length -eq 0) { $dataDirRaw = Get-EnvValue -Map $envMap -Key 'DATA_DIR' }
if ($dataDirRaw.Length -gt 0) {
  try {
    if ([System.IO.Path]::IsPathRooted($dataDirRaw)) {
      $DataDir = Normalize-WinPath $dataDirRaw
    } else {
      $DataDir = Normalize-WinPath (Join-Path $InstallDir $dataDirRaw)
    }
  } catch {
    $DataDir = Join-Path $InstallDir 'data'
  }
}
$DataDir = Normalize-WinPath $DataDir
$dataInside = Test-PathInsideDir -Parent $InstallDir -Child $DataDir
if ($PurgeData -and (-not $dataInside)) {
  Fail-Usage "拒绝删除不在安装目录内的数据目录：$DataDir" '请确认数据位于安装目录下；如数据在外部，请手动备份/删除，或先不带 -PurgeData 卸载。'
}

if (-not $Yes) {
  if (-not (Test-Interactive)) {
    Fail-Usage '非交互模式卸载需要显式确认：请追加 -Yes（如需删除数据再加 -PurgeData）' '示例：feedstock-connector uninstall --yes'
  }
  Write-Host '确认卸载 feedstock 连接器实例？'
  Write-Host "  安装目录: $InstallDir"
  Write-Host "  数据目录: $DataDir（后续可选择是否清除，默认保留）"
  if (-not (Read-Confirm '继续卸载？')) {
    Write-Host '已取消，未做任何更改。'
    exit 0
  }
  Write-Host '是否同时清除数据目录？默认保留（不删除）。'
  Write-Host "  数据目录: $DataDir"
  Write-Host '  清除后 connector.json、PAT、TLS 私钥、原文存储将永久删除且不可恢复。'
  Write-Host '  输入 y 才会删除数据目录；直接回车或输入 n 保留。'
  if (Read-Confirm '清除数据目录？（默认保留）') {
    $PurgeData = $true
  } else {
    $PurgeData = $false
    Write-Host '已选择保留数据目录。'
  }
  if ($PurgeData -and (-not $dataInside)) {
    Fail-Usage "拒绝删除不在安装目录内的数据目录：$DataDir" '请确认数据位于安装目录下；如数据在外部，请手动备份/删除，或重新卸载并选择保留数据。'
  }
}

try {
  $pointer = Get-PointerState
  Stop-Existing -LogDir $LogDir -ConfigPath (Join-Path $DataDir 'connector.json') -TrayScript $TrayScript -InstallDir $InstallDir
  Start-Sleep -Milliseconds 300

  $programs = [Environment]::GetFolderPath('Programs')
  if ($programs) {
    Remove-ShortcutIfOwned -Path (Join-Path $programs 'feedstock-connector-tray.lnk') -Label 'feedstock-connector-tray.lnk' -TrayScript $TrayScript -UninstallScript $UninstallScript -InstallDir $InstallDir
    Remove-ShortcutIfOwned -Path (Join-Path $programs 'Uninstall feedstock connector.lnk') -Label 'Uninstall feedstock connector.lnk' -TrayScript $TrayScript -UninstallScript $UninstallScript -InstallDir $InstallDir
  }
  $startup = [Environment]::GetFolderPath('Startup')
  if ($startup) {
    Remove-ShortcutIfOwned -Path (Join-Path $startup 'feedstock-connector-tray.lnk') -Label 'startup feedstock-connector-tray.lnk' -TrayScript $TrayScript -UninstallScript $UninstallScript -InstallDir $InstallDir
  }

  $uninstallKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\feedstock-connector'
  if (Test-Path -LiteralPath $uninstallKey) {
    $owned = $false
    $installLocation = ''
    $uninstallString = ''
    try {
      $props = Get-ItemProperty -Path $uninstallKey -ErrorAction SilentlyContinue
      if ($null -ne $props) {
        if ($null -ne $props.InstallLocation) { $installLocation = [string]$props.InstallLocation }
        if ($null -ne $props.UninstallString) { $uninstallString = [string]$props.UninstallString }
      }
    } catch {
    }
    if ($installLocation.Length -gt 0 -and (Test-SamePath $installLocation $InstallDir)) {
      $owned = $true
    } elseif ($installLocation.Length -eq 0 -and $uninstallString.Length -gt 0 -and $uninstallString.IndexOf($UninstallScript, [System.StringComparison]::OrdinalIgnoreCase) -ge 0) {
      $owned = $true
    }
    if ($owned) {
      Remove-Item -LiteralPath $uninstallKey -Recurse -Force -ErrorAction SilentlyContinue
      Write-Host '已移除卸载注册项。'
    } else {
      Write-Host "保留非本安装的卸载注册项（InstallLocation=$installLocation）：$uninstallKey"
    }
  }

  # 清理旧 skills 与临时残留（含 data\skills、.skills.*、.app.*），不跟随重解析点。
  foreach ($dir in @($InstallDir, $DataDir)) {
    if (-not (Test-PathInsideDir -Parent $InstallDir -Child $dir)) { continue }
    foreach ($stale in @(Get-ChildItem -LiteralPath $dir -Force -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -like '.skills.new.*' -or $_.Name -like '.skills.old.*' -or $_.Name -like '.app.new.*' -or $_.Name -like '.app.old.*' })) {
      Remove-PathSafe $stale.FullName
    }
  }
  if (Test-PathInsideDir -Parent $InstallDir -Child $LegacySkillsDir) {
    if (Test-Path -LiteralPath $LegacySkillsDir) { Remove-PathSafe $LegacySkillsDir }
  }
  if (Test-PathInsideDir -Parent $InstallDir -Child $LegacyDataSkillsDir) {
    if (Test-Path -LiteralPath $LegacyDataSkillsDir) { Remove-PathSafe $LegacyDataSkillsDir }
  }
  if ($dataInside) {
    $dataSkills = Join-Path $DataDir 'skills'
    if (Test-Path -LiteralPath $dataSkills) { Remove-PathSafe $dataSkills }
  }

  foreach ($path in @(
    $AppDir,
    $LogDir,
    $ControlCmd,
    $ControlPs1,
    (Join-Path $InstallDir 'install.env'),
    (Join-Path $InstallDir 'install-info.txt'),
    $UninstallScript,
    $UninstallCmd
  )) {
    if (-not (Test-PathInsideDir -Parent $InstallDir -Child $path)) { continue }
    if (Test-Path -LiteralPath $path) { Remove-PathSafe $path }
  }

  $globalCliPath = Get-EnvValue -Map $envMap -Key 'GLOBAL_CLI_PATH'
  $cliDirRecorded = Get-EnvValue -Map $envMap -Key 'CLI_DIR'
  $pathEntryAdded = ((Get-EnvValue -Map $envMap -Key 'PATH_ENTRY_ADDED') -eq '1')
  $cliDirForPath = $cliDirRecorded
  if ($cliDirForPath.Length -eq 0 -and $globalCliPath.Length -gt 0) {
    try { $cliDirForPath = Split-Path -Parent $globalCliPath } catch { $cliDirForPath = '' }
  }
  if ($cliDirForPath.Length -eq 0) { $cliDirForPath = Join-Path $InstallDir 'bin' }

  if ($pointer.Status -eq 'other') {
    Write-Host "已保留全局 CLI 与当前实例指针：当前指针指向其他安装（$($pointer.Value)），避免影响其他实例。"
    Write-Host '下一步：确认没有其他实例使用同一 CLI 后，可手动删除本项目全局 CLI 与配套 feedstock-connector-cli.ps1。'
  } elseif ($pointer.Status -eq 'invalid') {
    Write-Host "已保留全局 CLI 与当前实例指针：指针文件无效（$($pointer.Reason)），为避免误删其他实例保留。如有需要请手动检查：$($pointer.Path)"
    Write-Host '下一步：修复或移除该指针文件后，再决定是否手动删除本项目全局 CLI 与配套 feedstock-connector-cli.ps1。'
  } elseif ($pointer.Status -eq 'missing') {
    Write-Host "已保留全局 CLI 与用户 PATH：当前实例指针缺失（$($pointer.Path)），无法确认是否还有其他实例依赖同一 CLI；为避免误删其他实例，未删除全局 CLI、配套 feedstock-connector-cli.ps1 或 PATH 项。"
    Write-Host '下一步：确认没有其他连接器实例使用同一 CLI 后，再手动删除本项目全局 CLI（记录于 install.env 的 GLOBAL_CLI_PATH）与配套 feedstock-connector-cli.ps1。'
  } else {
    $cliCandidates = @()
    if ($globalCliPath.Length -gt 0) {
      $cliCandidates += $globalCliPath
    } else {
      # 旧安装/记录缺失时保守探测默认位置（仍要求 marker 与指针安全）。
      if (-not [string]::IsNullOrEmpty($env:LOCALAPPDATA)) {
        $cliCandidates += (Join-Path $env:LOCALAPPDATA 'Microsoft\WindowsApps\feedstock-connector.cmd')
      }
      $cliCandidates += (Join-Path $InstallDir 'bin\feedstock-connector.cmd')
    }
    $seenCli = @()
    foreach ($rawCandidate in $cliCandidates) {
      if ([string]::IsNullOrWhiteSpace($rawCandidate)) { continue }
      $candidate = ''
      try { $candidate = Normalize-WinPath $rawCandidate } catch { continue }
      if ($candidate.Length -eq 0) { continue }
      if ($seenCli -contains $candidate) { continue }
      $seenCli += $candidate
      $parent = Split-Path -Parent $candidate
      $leaf = Split-Path -Leaf $candidate
      if (-not [string]::Equals($leaf, $GlobalCliCmdName, [System.StringComparison]::OrdinalIgnoreCase)) {
        if (Test-Path -LiteralPath $candidate) { Write-Host "保留非本项目约定的全局 CLI 路径：$candidate" }
        continue
      }
      if ($cliDirRecorded.Length -gt 0 -and (-not (Test-SamePath $cliDirRecorded $parent))) {
        if (Test-Path -LiteralPath $candidate) {
          Write-Host "保留全局 CLI：记录的 GLOBAL_CLI_PATH 与 CLI_DIR 不一致，可能属于其他安装：$candidate"
        }
        continue
      }
      if (Test-ManagedCliFile -Path $candidate -Kind 'cmd') {
        Remove-Item -LiteralPath $candidate -Force -ErrorAction SilentlyContinue
        if (-not (Test-Path -LiteralPath $candidate)) { Write-Host "已移除全局 CLI：$candidate" }
        $helper = Join-Path $parent $GlobalCliHelperName
        $recordedHelper = Get-EnvValue -Map $envMap -Key 'GLOBAL_CLI_HELPER'
        if ($recordedHelper.Length -gt 0 -and (-not (Test-SamePath $recordedHelper $helper))) {
          if (Test-Path -LiteralPath $helper) { Write-Host "保留全局 CLI 辅助脚本：记录的 GLOBAL_CLI_HELPER 与预期不一致：$helper" }
        } elseif (Test-ManagedCliFile -Path $helper -Kind 'helper') {
          Remove-Item -LiteralPath $helper -Force -ErrorAction SilentlyContinue
          if (-not (Test-Path -LiteralPath $helper)) { Write-Host "已移除全局 CLI 辅助脚本：$helper" }
        } elseif (Test-Path -LiteralPath $helper) {
          Write-Host "保留非本项目生成的全局 CLI 辅助脚本：$helper"
        }
        $agentTools = @(
          @{ Name = 'feedstock-connector-download.exe'; Tool = 'feedstock-connector-download' },
          @{ Name = 'feedstock-connector-ingest.exe'; Tool = 'feedstock-connector-ingest' }
        )
        foreach ($agentTool in $agentTools) {
          $toolPath = Join-Path $parent $agentTool.Name
          if (-not (Test-Path -LiteralPath $toolPath)) { continue }
          if (Test-ManagedAgentTool -Path $toolPath -ToolName $agentTool.Tool) {
            Remove-Item -LiteralPath $toolPath -Force -ErrorAction SilentlyContinue
            if (-not (Test-Path -LiteralPath $toolPath)) { Write-Host "已移除 agent 工具：$toolPath" }
          } else {
            Write-Host "保留非本项目生成的 agent 工具：$toolPath"
          }
        }
        if ((Test-PathInsideDir -Parent $InstallDir -Child $parent) -and (Test-Path -LiteralPath $parent -PathType Container)) {
          $remaining = @(Get-ChildItem -LiteralPath $parent -Force -ErrorAction SilentlyContinue)
          if ($remaining.Count -eq 0) {
            try { [System.IO.Directory]::Delete($parent, $false) } catch {
            }
          }
        }
      } elseif (Test-Path -LiteralPath $candidate) {
        Write-Host "保留非本项目生成的全局 CLI：$candidate"
      }
    }

    $pathDirConsistent = $true
    if ($cliDirRecorded.Length -gt 0 -and $globalCliPath.Length -gt 0) {
      $globalParent = ''
      try { $globalParent = Split-Path -Parent $globalCliPath } catch { $globalParent = '' }
      if ($globalParent.Length -gt 0 -and (-not (Test-SamePath $cliDirRecorded $globalParent))) {
        $pathDirConsistent = $false
      }
    }
    if ($pathEntryAdded -and (-not $pathDirConsistent)) {
      Write-Host '保留用户 PATH：CLI_DIR 与 GLOBAL_CLI_PATH 记录不一致，为避免误删其他实例条目未修改 PATH。'
    } elseif ($pathEntryAdded) {
      $pathState = Get-UserPathRaw
      if ($pathState.Exists) {
        $kept = New-Object System.Collections.Generic.List[string]
        $removedCount = 0
        foreach ($part in ([string]$pathState.Value -split ';')) {
          $entry = ([string]$part).Trim()
          $check = $entry
          if ($check.Length -ge 2 -and $check.StartsWith('"') -and $check.EndsWith('"')) {
            $check = $check.Substring(1, $check.Length - 2)
          }
          $norm = ''
          if ($check.Length -gt 0) {
            try {
              $expanded = [Environment]::ExpandEnvironmentVariables($check)
              $norm = Normalize-WinPath $expanded
            } catch {
              $norm = ''
            }
          }
          if ($norm.Length -gt 0 -and (Test-SamePath $norm $cliDirForPath)) {
            $removedCount += 1
            continue
          }
          $kept.Add([string]$part)
        }
        if ($removedCount -gt 0) {
          $newValue = ($kept.ToArray() -join ';')
          try {
            $kind = $pathState.Kind
            if ($kind -ne [Microsoft.Win32.RegistryValueKind]::ExpandString -and $kind -ne [Microsoft.Win32.RegistryValueKind]::String) {
              $kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
            }
            Set-UserPathRaw -Value $newValue -Kind $kind
            Write-Host "已从用户 PATH 移除本安装添加的条目：$cliDirForPath（已打开的终端需重新打开）"
          } catch {
            Write-Host "警告：无法更新用户 PATH（$($_.Exception.Message)）；请手动移除条目：$cliDirForPath" -ForegroundColor Yellow
          }
        }
      }
    }

    if ($pointer.Status -eq 'self') {
      $ptrItem = Get-ItemIfExists $pointer.Path
      if ($null -ne $ptrItem -and (-not $ptrItem.PSIsContainer)) {
        Remove-Item -LiteralPath $pointer.Path -Force -ErrorAction SilentlyContinue
        if (-not (Test-Path -LiteralPath $pointer.Path)) {
          Write-Host "已移除当前实例指针：$($pointer.Path)"
        } else {
          Write-Host "警告：无法移除当前实例指针：$($pointer.Path)" -ForegroundColor Yellow
        }
      }
      $pointerDir = Split-Path -Parent $pointer.Path
      if ($pointerDir.Length -gt 0 -and (-not (Test-SamePath $pointerDir $InstallDir)) -and (Test-Path -LiteralPath $pointerDir -PathType Container)) {
        $remainingInPointerDir = @(Get-ChildItem -LiteralPath $pointerDir -Force -ErrorAction SilentlyContinue)
        if ($remainingInPointerDir.Count -eq 0) {
          try { [System.IO.Directory]::Delete($pointerDir, $false) } catch {
          }
        }
      }
    }
  }

  if ($PurgeData) {
    if ((Test-Path -LiteralPath $DataDir) -or (Test-IsReparsePoint $DataDir)) {
      if (-not (Test-PathInsideDir -Parent $InstallDir -Child $DataDir)) {
        throw "拒绝删除不在安装目录内的数据目录：$DataDir"
      }
      Remove-PathSafe $DataDir
    }
    Write-Host "数据目录已删除：$DataDir"
  } else {
    if (Test-Path -LiteralPath $DataDir) { Write-Host "数据目录已保留：$DataDir" }
    if (Test-PathInsideDir -Parent $InstallDir -Child $DataDir) {
      Write-Host '下一步：数据目录已保留；如需重新安装，请运行连接器安装器；如需删除，请手动删除该目录。'
    } else {
      Write-Host '下一步：数据目录位于安装目录之外，未自动删除；如需清理请手动操作。'
    }
  }

  foreach ($leftover in @($ControlCmd, $ControlPs1, $UninstallScript, $UninstallCmd)) {
    if (Test-Path -LiteralPath $leftover) {
      Write-Host "警告：无法移除文件（可能正在运行）：$leftover；请关闭终端后手动删除。" -ForegroundColor Yellow
    }
  }

  $rootBin = Join-Path $InstallDir 'bin'
  if ((Test-PathInsideDir -Parent $InstallDir -Child $rootBin) -and (Test-Path -LiteralPath $rootBin -PathType Container)) {
    $remainingBin = @(Get-ChildItem -LiteralPath $rootBin -Force -ErrorAction SilentlyContinue)
    if ($remainingBin.Count -eq 0) {
      try { [System.IO.Directory]::Delete($rootBin, $false) } catch {
      }
    }
  }

  if ((Test-Path -LiteralPath $InstallDir -PathType Container) -and (-not (Test-IsReparsePoint $InstallDir))) {
    $remainingInstall = @(Get-ChildItem -LiteralPath $InstallDir -Force -ErrorAction SilentlyContinue)
    if ($remainingInstall.Count -eq 0) {
      try { [System.IO.Directory]::Delete($InstallDir, $false) } catch {
      }
    }
  }

  if ($PurgeData) {
    Write-Host '卸载完成。'
  } else {
    Write-Host '卸载完成（数据目录已保留）。'
  }
  Write-Host '下一步：如需重新安装，请运行连接器安装器。'
} catch {
  Write-Host ('错误：' + $_.Exception.Message) -ForegroundColor Red
  Write-Host '下一步：请根据上面的提示修正后重试；数据目录默认保留，可先手动检查安装目录。'
  exit 1
}

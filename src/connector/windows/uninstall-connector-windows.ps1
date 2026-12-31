# feedstock-connector-managed: v1
# feedstock 连接器 Windows 卸载脚本（当前用户安装）。
# 交互模式先确认卸载，再询问是否同时清除数据目录（默认否）；非交互必须显式 -Yes；
# -PurgeData 在非交互下配合 -Yes 删除安装目录内的 data\；交互模式仍会询问是否清除数据。
# 清理动作交给 Go 二进制（停止托盘/连接器、清理 app\、入口、日志、旧 skills、全局 CLI/agent CLI、
# 旧版 agent 工具残留、指针、PATH 项、快捷方式与卸载注册项）；本脚本负责确认、参数映射、运行临时副本
# （避免运行中的 app 二进制无法删除自身）、清理 helper exe/agent CLI 兜底与自删除提示。默认保留 data\。
# 编码：UTF-8（带 BOM）+ CRLF，供 Windows PowerShell 5.1 正确解析中文。
[CmdletBinding()]
param(
  [string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'feedstock-connector'),
  [switch]$PurgeData,
  [switch]$Yes
)

$ErrorActionPreference = 'Stop'
$GlobalCliHelperName = 'feedstock-connector-cli.ps1'
$GlobalCliBinaryName = 'feedstock-connector-cli.exe'
$AgentName = 'feedstock-connector-agent.exe'
# 旧版 agent 工具仅用于卸载兜底清理，不安装、不提供命令入口。
$LegacyAgentNames = @('feedstock-connector-download.exe', 'feedstock-connector-ingest.exe')

function Write-ErrorLine {
  param([string]$Message)
  [Console]::Error.WriteLine($Message)
}

function Fail-Usage {
  param([string]$Message, [string]$Hint = '运行 feedstock-connector uninstall --help 查看用法。')
  Write-ErrorLine ("错误：" + $Message)
  Write-ErrorLine ("下一步：" + $Hint)
  exit 2
}

function Test-Interactive {
  try { return (-not [Console]::IsInputRedirected) } catch { return $false }
}

function Read-Confirm {
  param([string]$Prompt, [bool]$DefaultYes = $false)
  if (-not (Test-Interactive)) { return $false }
  $suffix = '[y/N]'
  if ($DefaultYes) { $suffix = '[Y/n]' }
  try { $answer = Read-Host ($Prompt + ' ' + $suffix) } catch { return $false }
  if ($null -eq $answer) { return $false }
  $text = ([string]$answer).Trim().ToLowerInvariant()
  if ($text.Length -eq 0) { return $DefaultYes }
  return ($text -eq 'y' -or $text -eq 'yes' -or $text -eq '是')
}

function Get-ItemIfExists {
  param([string]$Path)
  if ([string]::IsNullOrEmpty($Path)) { return $null }
  try { return (Get-Item -LiteralPath $Path -Force -ErrorAction Stop) } catch { return $null }
}

function Get-VersionLine {
  param([string]$Path)
  try {
    $out = & $Path --version 2>$null
    if ($null -eq $out) { return '' }
    if ($LASTEXITCODE -ne 0) { return '' }
    $lines = @($out)
    if ($lines.Count -eq 0) { return '' }
    return ([string]$lines[0]).Trim()
  } catch {
    return ''
  }
}

function Test-ManagedAgentTool {
  param([string]$Path, [string]$Name)
  $item = Get-ItemIfExists $Path
  if ($null -eq $item -or $item.PSIsContainer) { return $false }
  if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { return $false }
  $prefix = [System.IO.Path]::GetFileNameWithoutExtension($Name) + ' '
  if ((Get-VersionLine $Path).StartsWith($prefix, [System.StringComparison]::Ordinal)) { return $true }
  try {
    $text = [System.IO.File]::ReadAllText($Path, [System.Text.Encoding]::UTF8)
    if ($text.IndexOf('feedstock-connector-managed: v1', [System.StringComparison]::Ordinal) -ge 0) { return $true }
  } catch {}
  return $false
}

function Test-IsReparsePoint {
  param([string]$Path)
  $item = Get-ItemIfExists $Path
  if ($null -eq $item) { return $false }
  return (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0)
}

function Normalize-WinPath {
  param([string]$Path)
  $value = ([string]$Path).Trim()
  if ($value.Length -eq 0) { return '' }
  $full = [System.IO.Path]::GetFullPath($value).TrimEnd('\')
  if ($full -match '^[A-Za-z]:$') { $full = $full + '\' }
  return $full
}

function Read-EnvMap {
  param([string]$Path)
  $map = @{}
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return $map }
  try { $lines = @(Get-Content -LiteralPath $Path -Encoding UTF8 -ErrorAction Stop) } catch { return $map }
  foreach ($line in $lines) {
    $text = [string]$line
    if ($text.Length -gt 0 -and $text[0] -eq [char]0xFEFF) { $text = $text.Substring(1) }
    $trimmed = $text.Trim()
    if ($trimmed.Length -eq 0 -or $trimmed.StartsWith('#')) { continue }
    $idx = $text.IndexOf('=')
    if ($idx -le 0) { continue }
    $key = $text.Substring(0, $idx).Trim()
    if ($key.Length -eq 0) { continue }
    if ($map.ContainsKey($key)) { continue }
    $rawValue = $text.Substring($idx + 1).Trim()
    if ($rawValue.Length -ge 2 -and $rawValue.StartsWith('"') -and $rawValue.EndsWith('"')) {
      $rawValue = $rawValue.Substring(1, $rawValue.Length - 2).Replace('\\', '\').Replace('\"', '"').Replace('$$', '$')
    }
    $map[$key] = $rawValue
  }
  return $map
}

function Get-EnvValue {
  param([hashtable]$Map, [string]$Key)
  if ($null -eq $Map) { return '' }
  if ($Map.ContainsKey($Key)) { return [string]$Map[$Key] }
  return ''
}

function Get-ConnectorCommandPatterns {
  param([string]$ConfigPath)
  return @('*server.js*', ('*' + [Management.Automation.WildcardPattern]::Escape($ConfigPath) + '*'))
}

function Stop-Existing {
  param([string]$InstallDir, [string]$ConfigPath)
  $logDir = Join-Path $InstallDir 'logs'
  $stopped = $false
  # 连接器进程：Go 二进制或基线 Node（server.js + 本安装 connector.json）。
  foreach ($image in @('feedstock-connector.exe', 'node.exe')) {
    try {
      $pattern = '*' + [Management.Automation.WildcardPattern]::Escape($ConfigPath) + '*'
      $list = @(Get-CimInstance Win32_Process -Filter ("Name = '" + $image + "'") -ErrorAction Stop)
      foreach ($proc in $list) {
        $cmd = [string]$proc.CommandLine
        if ([string]::IsNullOrWhiteSpace($cmd)) { continue }
        $lower = $cmd.ToLowerInvariant()
        if ($lower.Contains($ConfigPath.ToLowerInvariant()) -and ($lower.Contains('feedstock-connector') -or $lower.Contains('server.js') -or $lower.Contains(' serve'))) {
          try { Stop-Process -Id ([int]$proc.ProcessId) -Force -ErrorAction Stop; $stopped = $true } catch {}
        }
      }
    } catch {}
  }
  # CIM 不可用时按 pid 文件保守处理：仅当进程属于本安装可确认时才停止。
  if (-not $stopped) {
    $pidFile = Join-Path $logDir 'connector.pid'
    if (Test-Path -LiteralPath $pidFile -PathType Leaf) {
      $raw = ''
      try { $raw = ([string](Get-Content -LiteralPath $pidFile -Raw -ErrorAction SilentlyContinue)).Trim() } catch {}
      if ($raw -match '^\d+$') {
        $procId = [int]$raw
        try {
          $info = Get-CimInstance Win32_Process -Filter ("ProcessId = " + $procId) -ErrorAction Stop
          $cmd = [string]$info.CommandLine
          if ($null -ne $info -and $cmd.ToLowerInvariant().Contains($ConfigPath.ToLowerInvariant()) -and ($cmd.ToLowerInvariant().Contains('feedstock-connector') -or $cmd.ToLowerInvariant().Contains('server.js'))) {
            Stop-Process -Id $procId -Force -ErrorAction SilentlyContinue
            $stopped = $true
          }
        } catch {}
      }
    }
  }
  return $stopped
}

try {
  if ([string]::IsNullOrWhiteSpace($InstallDir)) { Fail-Usage '安装目录不能为空。' '示例：uninstall-connector-windows.cmd -InstallDir "$env:LOCALAPPDATA\feedstock-connector"' }
  $InstallDir = Normalize-WinPath $InstallDir
  if ($InstallDir.Length -eq 0 -or $InstallDir -eq '\') { Fail-Usage ("安装目录非法：" + $InstallDir) }
  $envFile = Join-Path $InstallDir 'install.env'
  $envItem = Get-ItemIfExists $envFile
  if ($null -eq $envItem -or $envItem.PSIsContainer) {
    Fail-Usage ("不是有效的 feedstock 连接器安装目录（缺少 install.env）：" + $InstallDir) '请确认 -InstallDir 指向连接器安装目录，或改用全局 CLI：feedstock-connector uninstall。'
  }
  if (Test-IsReparsePoint $envFile) { Fail-Usage ("install.env 是符号链接（重解析点），已拒绝：" + $envFile) }
  $envMap = Read-EnvMap $envFile
  if ((Get-EnvValue $envMap 'INSTALL_FORMAT') -ne '1') { Fail-Usage ("安装状态无效（INSTALL_FORMAT 必须为 1）：" + $envFile) }
  $kind = Get-EnvValue $envMap 'INSTALL_KIND'
  if ($kind.Length -gt 0 -and $kind -ne 'windows') { Fail-Usage ("安装类型为 " + $kind + "，不能使用 Windows 卸载脚本：" + $InstallDir) '请使用对应形态的卸载入口（feedstock-connector uninstall）。' }
  $dataDir = Get-EnvValue $envMap 'CONNECTOR_DATA_DIR'
  if ($dataDir.Length -eq 0) { $dataDir = Get-EnvValue $envMap 'DATA_DIR' }
  if ($dataDir.Length -eq 0) { $dataDir = Join-Path $InstallDir 'data' }
  $globalCliPath = Get-EnvValue $envMap 'GLOBAL_CLI_PATH'
  $globalCliHelper = Get-EnvValue $envMap 'GLOBAL_CLI_HELPER'
  $globalCliBinary = Get-EnvValue $envMap 'GLOBAL_CLI_BINARY'
  $cliDir = Get-EnvValue $envMap 'CLI_DIR'
  if ($cliDir.Length -eq 0 -and $globalCliPath.Length -gt 0) {
    try { $cliDir = Split-Path -Parent $globalCliPath } catch { $cliDir = '' }
  }
  if ($globalCliBinary.Length -eq 0 -and $cliDir.Length -gt 0) { $globalCliBinary = Join-Path $cliDir $GlobalCliBinaryName }
  if ($globalCliHelper.Length -eq 0 -and $cliDir.Length -gt 0) { $globalCliHelper = Join-Path $cliDir $GlobalCliHelperName }
  $configPath = Join-Path $dataDir 'connector.json'

  $interactive = Test-Interactive
  $purge = [bool]$PurgeData
  if (-not $Yes) {
    if (-not $interactive) {
      Fail-Usage '非交互模式卸载需要显式确认：请追加 -Yes（如需同时删除 data\ 再加 -PurgeData）' '示例：uninstall-connector-windows.cmd -InstallDir "<目录>" -Yes'
    }
    $confirmed = Read-Confirm ("确认卸载 feedstock 连接器实例？`n  安装目录: " + $InstallDir + "`n  数据目录: " + $dataDir + "（后续可选择是否清除，默认保留）") $false
    if (-not $confirmed) {
      Write-Host '已取消，未做任何更改。'
      exit 0
    }
    $purgeAnswer = Read-Confirm ("是否同时清除数据目录？默认保留（不删除）。`n  数据目录: " + $dataDir + "`n  清除后 connector.json、PAT、TLS 私钥、原文存储将永久删除且不可恢复。") $false
    $purge = [bool]$purgeAnswer
  }

  # 在临时目录运行 Go 卸载（避免运行中的 app\bin 二进制无法删除自身）。使用 --home 显式选择本实例，
  # 这样即使当前实例指针指向其他安装也能正确卸载指定目录并保护其他实例的 CLI/指针。
  $tempDir = Join-Path $env:TEMP ('feedstock-connector-uninstall-' + [Guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory -Force -Path $tempDir | Out-Null
  $tempExe = Join-Path $tempDir 'feedstock-connector.exe'
  $sourceExe = Join-Path $InstallDir 'app\bin\feedstock-connector.exe'
  $usedTemp = $false
  try {
    if (Test-Path -LiteralPath $sourceExe -PathType Leaf) {
      Copy-Item -LiteralPath $sourceExe -Destination $tempExe -Force
      $usedTemp = $true
    } elseif ($globalCliBinary.Length -gt 0 -and (Test-Path -LiteralPath $globalCliBinary -PathType Leaf)) {
      $tempExe = $globalCliBinary
    } else {
      throw "未找到连接器程序（" + $sourceExe + "），无法完成安全卸载。"
    }

    # 先用绑定进程核对并停止托盘/连接器（Go 卸载内部也会再次安全停止）。
    [void](Stop-Existing -InstallDir $InstallDir -ConfigPath $configPath)

    $goArgs = @('--home', $InstallDir, 'uninstall', '--yes')
    if ($purge) { $goArgs += '--purge-data' }
    $rc = 1
    try {
      & $tempExe @goArgs
      $rc = $LASTEXITCODE
      if ($null -eq $rc) { $rc = 1 }
    } catch {
      Write-ErrorLine ("错误：运行卸载程序失败：" + $_.Exception.Message)
      $rc = 1
    }
    if ($rc -ne 0) {
      Write-ErrorLine ("错误：卸载失败（退出码 " + $rc + "）；安装文件可能未完全清理。")
      Write-ErrorLine '下一步：按上方提示处理（如关闭占用文件的程序）后重新运行 uninstall-connector-windows.cmd。'
      exit $rc
    }

    # Go 卸载仅在指针指向本安装时删除受管 .cmd/.ps1 与 agent CLI；若主入口 .cmd 已被移除，
    # 兜底清理 helper exe、agent CLI 与旧版 agent 工具残留（仅移除可确认属于本项目的文件）。
    $cmdStillExists = ($globalCliPath.Length -gt 0) -and (Test-Path -LiteralPath $globalCliPath -PathType Leaf)
    if ((-not $cmdStillExists) -and $globalCliBinary.Length -gt 0 -and (Test-Path -LiteralPath $globalCliBinary -PathType Leaf)) {
      for ($attempt = 0; $attempt -lt 10; $attempt++) {
        try { Remove-Item -LiteralPath $globalCliBinary -Force -ErrorAction Stop; break } catch { Start-Sleep -Milliseconds 200 }
      }
    }
    if ((-not $cmdStillExists) -and $cliDir.Length -gt 0) {
      foreach ($toolName in @($AgentName) + $LegacyAgentNames) {
        $toolPath = Join-Path $cliDir $toolName
        if ((Test-Path -LiteralPath $toolPath -PathType Leaf) -and (Test-ManagedAgentTool -Path $toolPath -Name $toolName)) {
          try { Remove-Item -LiteralPath $toolPath -Force -ErrorAction Stop } catch {}
        }
      }
    }

    if (-not $purge -and (Test-Path -LiteralPath $dataDir)) {
      Write-Host ('数据目录已保留：' + $dataDir)
      Write-Host '下一步：如需重新安装，请运行连接器安装器；如需删除数据，请手动删除该目录。'
    }
    if (Test-Path -LiteralPath (Join-Path $InstallDir 'uninstall-connector-windows.cmd')) {
      Write-Host '提示：卸载脚本文件仍在占用中；请关闭当前终端后手动删除安装目录中的 uninstall-connector-windows.*。'
    }
    Write-Host '卸载完成。'
    if ($usedTemp) {
      try { if (Test-Path -LiteralPath $tempDir) { Remove-Item -LiteralPath $tempDir -Recurse -Force -ErrorAction SilentlyContinue } } catch {}
    }
    exit 0
  } finally {
    if ($usedTemp) {
      try { if (Test-Path -LiteralPath $tempDir) { Remove-Item -LiteralPath $tempDir -Recurse -Force -ErrorAction SilentlyContinue } } catch {}
    }
  }
} catch {
  Write-ErrorLine ("错误：" + $_.Exception.Message)
  Write-ErrorLine '下一步：请根据上面的提示修正后重新运行卸载脚本，或运行 feedstock-connector uninstall --help 查看用法。'
  exit 1
}

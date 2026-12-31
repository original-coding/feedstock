# feedstock 连接器 Windows 安装/更新脚本（当前用户安装，无需管理员权限）。
# 默认安装到 %LOCALAPPDATA%\feedstock-connector；升级时保留 data\。
# 连接器 HTTPS 默认端口 9045；本地 MCP 另监听 127.0.0.1:<MCP_PORT>（默认连接器端口 + 1，即 9046）。
# 只做引导与 OS 必需动作（目录/端口/文件/PATH/快捷方式/注册项/托盘/自删除安全）；setup、CA 信任、
# 实例控制与卸载逻辑由 app\bin\feedstock-connector.exe 承担；全局 CLI 为
# feedstock-connector.cmd + feedstock-connector-cli.ps1 + feedstock-connector-cli.exe 与 agent CLI（feedstock-connector-agent.exe）。
# 首次/重配 setup 以 FEEDSTOCK_CONNECTOR_BOOTSTRAP=1 调用二进制（传 --install-dir/--listen-port/--mcp-port/
# --no-install-system-ca），宿主系统信任由安装器随后调用 ca trust 处理。
# 编码：UTF-8（带 BOM）+ CRLF，供 Windows PowerShell 5.1 正确解析中文。
[CmdletBinding()]
param(
  [string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'feedstock-connector'),
  [string]$CliDir = '',
  [string]$ListenPort = '',
  [string]$McpPort = '',
  [switch]$ForceCli,
  [switch]$AutoStart,
  [switch]$NoAutoStart,
  [switch]$Start,
  [switch]$Reconfigure,
  [switch]$TrustSystemCa,
  [switch]$NoTrustSystemCa,
  [switch]$NoPrompt,
  [switch]$Status,
  [string[]]$SetupArgs = @()
)

$ErrorActionPreference = 'Stop'
$PackageDir = $PSScriptRoot
$CliMarker = 'rem feedstock-connector-managed: v1'
$MarkerText = 'feedstock-connector-managed: v1'
$DefaultPort = '9045'
$GlobalCliCmdName = 'feedstock-connector.cmd'
$GlobalCliHelperName = 'feedstock-connector-cli.ps1'
$GlobalCliBinaryName = 'feedstock-connector-cli.exe'
$AgentName = 'feedstock-connector-agent.exe'
# 旧版 agent 工具仅用于安装/升级后的残留清理，不安装、不提供命令入口。
$LegacyAgentNames = @('feedstock-connector-download.exe', 'feedstock-connector-ingest.exe')

function Write-ErrorLine {
  param([string]$Message)
  [Console]::Error.WriteLine($Message)
}

function Fail-Usage {
  param([string]$Message, [string]$Hint = '')
  Write-ErrorLine ("错误：" + $Message)
  if (-not [string]::IsNullOrEmpty($Hint)) { Write-ErrorLine ("下一步：" + $Hint) }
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
  $full = [System.IO.Path]::GetFullPath($value)
  $full = $full.TrimEnd('\')
  if ($full -match '^[A-Za-z]:$') { $full = $full + '\' }
  return $full
}

function Test-SamePath {
  param([string]$Left, [string]$Right)
  if ([string]::IsNullOrWhiteSpace($Left) -or [string]::IsNullOrWhiteSpace($Right)) { return $false }
  try {
    return [string]::Equals((Normalize-WinPath $Left), (Normalize-WinPath $Right), [System.StringComparison]::OrdinalIgnoreCase)
  } catch { return $false }
}

function Test-PathInsideDir {
  param([string]$Parent, [string]$Child)
  $p = Normalize-WinPath $Parent
  $c = Normalize-WinPath $Child
  if ($p.Length -eq 0 -or $c.Length -eq 0) { return $false }
  $prefix = $p.TrimEnd('\') + '\'
  return $c.StartsWith($prefix, [System.StringComparison]::OrdinalIgnoreCase)
}

function Test-DirectoryWritable {
  param([string]$Dir)
  if (-not (Test-Path -LiteralPath $Dir -PathType Container)) { return $false }
  $probe = Join-Path $Dir ('.feedstock-write-probe.' + [Guid]::NewGuid().ToString('N'))
  try {
    [System.IO.File]::WriteAllText($probe, 'probe', (New-Object System.Text.UTF8Encoding($false)))
    [System.IO.File]::Delete($probe)
    return $true
  } catch {
    try { if (Test-Path -LiteralPath $probe) { [System.IO.File]::Delete($probe) } } catch {}
    return $false
  }
}

# ---------------------------------------------------------------------------
# install.env / 发布元数据 / 包完整性
# ---------------------------------------------------------------------------
function ConvertFrom-EnvValue {
  param([string]$Raw)
  $v = ([string]$Raw).Trim()
  if ($v.Length -ge 2 -and $v.StartsWith('"') -and $v.EndsWith('"')) {
    $inner = $v.Substring(1, $v.Length - 2)
    $inner = $inner.Replace('\\', '\').Replace('\"', '"').Replace('$$', '$')
    return $inner
  }
  if ($v.Length -ge 2 -and $v.StartsWith("'") -and $v.EndsWith("'")) {
    return $v.Substring(1, $v.Length - 2)
  }
  return $v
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
    $map[$key] = ConvertFrom-EnvValue ($text.Substring($idx + 1))
  }
  return $map
}

function Get-EnvValue {
  param([hashtable]$Map, [string]$Key)
  if ($null -eq $Map) { return '' }
  if ($Map.ContainsKey($Key)) { return [string]$Map[$Key] }
  foreach ($k in $Map.Keys) {
    if ([string]::Equals([string]$k, $Key, [System.StringComparison]::OrdinalIgnoreCase)) { return [string]$Map[$k] }
  }
  return ''
}

function Read-ReleaseInfo {
  param([string]$Path)
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { throw "不是完整的连接器 Windows 发布包（缺少 RELEASE-INFO）：$Path" }
  $map = @{}
  foreach ($line in @(Get-Content -LiteralPath $Path -Encoding UTF8 -ErrorAction Stop)) {
    $text = [string]$line
    if ($text.Length -gt 0 -and $text[0] -eq [char]0xFEFF) { $text = $text.Substring(1) }
    $trimmed = $text.Trim()
    if ($trimmed.Length -eq 0 -or $trimmed.StartsWith('#')) { continue }
    $idx = $trimmed.IndexOf('=')
    if ($idx -le 0) { continue }
    $map[$trimmed.Substring(0, $idx).Trim()] = $trimmed.Substring($idx + 1).Trim()
  }
  if ([string]$map['name'] -ne 'feedstock-connector') { throw '发布包 RELEASE-INFO 的 name 非法。' }
  if ([string]$map['format'] -ne '1') { throw '发布包 RELEASE-INFO 的 format 非法（需要 1）。' }
  $version = [string]$map['version']
  $release = [string]$map['release_version']
  $project = [string]$map['project_version']
  $commit = [string]$map['commit']
  if ($version -notmatch '^[A-Za-z0-9][A-Za-z0-9_.-]*$') { throw "发布包 RELEASE-INFO 的应用版本非法：$version" }
  if ($commit -notmatch '^[0-9a-f]{40}$') { throw "发布包 RELEASE-INFO 的 commit 非法：$commit" }
  if ($release -ne ($version + '-' + $commit.Substring(0, 9))) { throw "发布包 RELEASE-INFO 的 release_version 与应用版本/commit 不一致：$release" }
  if ($project.Length -eq 0) { throw '发布包 RELEASE-INFO 缺少 project_version。' }
  if ([string]$map['pattern'] -ne 'windows') { throw "发布包 RELEASE-INFO 的 pattern 不是 windows：$($map['pattern'])" }
  if ([string]$map['platform'] -ne 'windows-x64') { throw "发布包 RELEASE-INFO 的 platform 不是 windows-x64：$($map['platform'])" }
  return @{ Version = $version; Release = $release; Project = $project; Commit = $commit }
}

function Test-PackageIntegrity {
  param([string]$Dir, [hashtable]$Release)
  $required = @(
    'RELEASE-INFO', 'SHA256SUMS',
    'install-connector-windows.cmd', 'install-connector-windows.ps1',
    'uninstall-connector-windows.cmd', 'uninstall-connector-windows.ps1',
    'feedstock-connector.cmd', 'feedstock-connector.ps1',
    'connector.cmd', 'connector.ps1',
    'feedstock-connector-cli.cmd', 'feedstock-connector-cli.ps1',
    'feedstock-connector-tray.cmd', 'feedstock-connector-tray.ps1',
    'feedstock-connector.ico',
    'bin\feedstock-connector.exe', 'bin\feedstock-connector-agent.exe',
    'config.example.json', 'README.md'
  )
  foreach ($rel in $required) {
    if (-not (Test-Path -LiteralPath (Join-Path $Dir $rel) -PathType Leaf)) {
      throw "不是完整的连接器 Windows 发布包（缺少 $rel）：$Dir"
    }
  }
  $sumsPath = Join-Path $Dir 'SHA256SUMS'
  $listed = @{}
  foreach ($line in @(Get-Content -LiteralPath $sumsPath -Encoding UTF8 -ErrorAction Stop)) {
    $text = ([string]$line).Trim()
    if ($text.Length -eq 0) { continue }
    if ($text -notmatch '^([0-9a-fA-F]{64})  (.+)$') { throw "SHA256SUMS 格式无效：$text" }
    $hash = $Matches[1].ToLowerInvariant()
    $rel = ($Matches[2] -replace '/', '\')
    if ($rel.StartsWith('\') -or $rel -match '^[A-Za-z]:' -or (($rel -split '\\') -contains '..')) { throw "SHA256SUMS 包含不安全路径：$rel" }
    $key = $rel.ToLowerInvariant()
    if ($listed.ContainsKey($key)) { throw "SHA256SUMS 包含重复路径：$rel" }
    $listed[$key] = @{ Rel = $rel; Hash = $hash }
  }
  $actual = @{}
  foreach ($file in @(Get-ChildItem -LiteralPath $Dir -Recurse -File -Force -ErrorAction Stop)) {
    $rel = $file.FullName.Substring($Dir.TrimEnd('\').Length).TrimStart('\')
    if ($rel -ieq 'SHA256SUMS') { continue }
    $actual[$rel.ToLowerInvariant()] = $rel
  }
  foreach ($key in $listed.Keys) {
    $item = $listed[$key]
    if (-not $actual.ContainsKey($key)) { throw "SHA256SUMS 列出的文件不存在：$($item.Rel)" }
    $full = Join-Path $Dir $item.Rel
    $actualHash = (Get-FileHash -LiteralPath $full -Algorithm SHA256 -ErrorAction Stop).Hash.ToLowerInvariant()
    if ($actualHash -ne $item.Hash) { throw "包文件完整性校验失败（SHA-256 不匹配）：$($item.Rel)" }
  }
  foreach ($key in $actual.Keys) {
    if (-not $listed.ContainsKey($key)) { throw "SHA256SUMS 未覆盖包内文件：$($actual[$key])" }
  }
}

# ---------------------------------------------------------------------------
# 全局 CLI 目标选择、冲突判定与安装辅助
# ---------------------------------------------------------------------------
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

function Get-TargetState {
  param([string]$Path, [string]$Kind, [string]$Prefix = '')
  $item = Get-ItemIfExists $Path
  if ($null -eq $item) { return 'missing' }
  if ($item.PSIsContainer) { return 'directory' }
  if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { return 'reparse' }
  if ($Kind -eq 'marker') {
    try { $text = [System.IO.File]::ReadAllText($Path, [System.Text.Encoding]::UTF8) } catch { return 'unknown' }
    if ($text.IndexOf($MarkerText, [System.StringComparison]::Ordinal) -ge 0) { return 'managed' }
    return 'unknown'
  }
  if ($Kind -eq 'exe') {
    $line = Get-VersionLine $Path
    if ($line.StartsWith($Prefix, [System.StringComparison]::Ordinal)) { return 'managed' }
    return 'unknown'
  }
  return 'unknown'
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
  param([string]$Value, [Microsoft.Win32.RegistryValueKind]$Kind, [bool]$Create = $false)
  $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
  if ($null -eq $key) {
    if (-not $Create) { throw '无法打开用户环境变量注册表项 HKCU\Environment' }
    $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
  }
  try {
    $key.SetValue('Path', $Value, $Kind)
  } finally {
    $key.Close()
  }
}

function Test-PathListContainsDir {
  param([string]$PathValue, [string]$Dir)
  if ([string]::IsNullOrEmpty($PathValue) -or [string]::IsNullOrWhiteSpace($Dir)) { return $false }
  $target = ''
  try { $target = Normalize-WinPath $Dir } catch { return $false }
  if ($target.Length -eq 0) { return $false }
  foreach ($part in ($PathValue -split ';')) {
    $entry = ([string]$part).Trim()
    if ($entry.Length -ge 2 -and $entry.StartsWith('"') -and $entry.EndsWith('"')) { $entry = $entry.Substring(1, $entry.Length - 2) }
    if ($entry.Length -eq 0) { continue }
    try { $entry = [Environment]::ExpandEnvironmentVariables($entry) } catch { continue }
    if ($entry.Length -eq 0) { continue }
    try { $norm = Normalize-WinPath $entry } catch { continue }
    if ([string]::Equals($norm, $target, [System.StringComparison]::OrdinalIgnoreCase)) { return $true }
  }
  return $false
}

function Get-CliCandidateDirs {
  $result = @()
  $seen = @()
  $userPath = ''
  try { $userPath = [string](Get-UserPathRaw).Value } catch { $userPath = '' }
  $windowsApps = ''
  if (-not [string]::IsNullOrEmpty($env:LOCALAPPDATA)) { $windowsApps = Join-Path $env:LOCALAPPDATA 'Microsoft\WindowsApps' }
  if ($windowsApps.Length -gt 0 -and (Test-Path -LiteralPath $windowsApps -PathType Container) -and (Test-PathListContainsDir $userPath $windowsApps)) {
    if ($seen -notcontains $windowsApps.ToLowerInvariant()) { $seen += $windowsApps.ToLowerInvariant(); $result += $windowsApps }
  }
  foreach ($part in ($userPath -split ';')) {
    $entry = ([string]$part).Trim()
    if ($entry.Length -ge 2 -and $entry.StartsWith('"') -and $entry.EndsWith('"')) { $entry = $entry.Substring(1, $entry.Length - 2) }
    if ($entry.Length -eq 0) { continue }
    try { $entry = [Environment]::ExpandEnvironmentVariables($entry) } catch { continue }
    if ($entry.Length -eq 0) { continue }
    try { $norm = Normalize-WinPath $entry } catch { continue }
    if ($norm.Length -eq 0) { continue }
    if ($seen -notcontains $norm.ToLowerInvariant()) { $seen += $norm.ToLowerInvariant(); $result += $norm }
  }
  return $result
}

function Get-LegacyCliDir {
  param([hashtable]$OldEnv)
  $candidates = @()
  $oldGlobalCli = Get-EnvValue $OldEnv 'GLOBAL_CLI_PATH'
  if ($oldGlobalCli.Length -gt 0) {
    try { $parent = Split-Path -Parent $oldGlobalCli; if ($parent) { $candidates += $parent } } catch {}
  }
  $oldCliDir = Get-EnvValue $OldEnv 'CLI_DIR'
  if ($oldCliDir.Length -gt 0) { $candidates += $oldCliDir }
  $seen = @()
  foreach ($raw in $candidates) {
    if ([string]::IsNullOrWhiteSpace($raw)) { continue }
    try { $dir = Normalize-WinPath $raw } catch { continue }
    if ($dir.Length -eq 0) { continue }
    if ($seen -contains $dir.ToLowerInvariant()) { continue }
    $seen += $dir.ToLowerInvariant()
    if (Test-IsReparsePoint $dir) { continue }
    if (-not (Test-Path -LiteralPath $dir -PathType Container)) { continue }
    if (-not (Test-DirectoryWritable $dir)) { continue }
    $cmdState = Get-TargetState -Path (Join-Path $dir $GlobalCliCmdName) -Kind 'marker'
    if ($cmdState -eq 'managed') { return $dir }
  }
  return ''
}

function Select-CliDir {
  param([string]$Requested, [string]$InstallDir, [string]$LegacyDir = '')
  if (-not [string]::IsNullOrWhiteSpace($Requested)) {
    if (-not [System.IO.Path]::IsPathRooted($Requested)) { throw "无效的 -CliDir：$Requested（需要绝对路径目录）。" }
    $dir = Normalize-WinPath $Requested
    if ($dir.Length -eq 0) { throw "无效的 -CliDir：$Requested" }
    if (Test-IsReparsePoint $dir) { throw "CLI 目标目录是符号链接（重解析点），已拒绝：$dir。请传入真实目录。" }
    $item = Get-ItemIfExists $dir
    if ($null -ne $item -and (-not $item.PSIsContainer)) { throw "CLI 目标路径已存在且不是目录：$dir。请传入目录。" }
    return $dir
  }
  if (-not [string]::IsNullOrWhiteSpace($LegacyDir)) { return $LegacyDir }
  $candidates = @(Get-CliCandidateDirs)
  foreach ($candidate in $candidates) {
    if (Test-IsReparsePoint $candidate) { continue }
    if (-not (Test-Path -LiteralPath $candidate -PathType Container)) { continue }
    if (-not (Test-DirectoryWritable $candidate)) { continue }
    $cmdState = Get-TargetState -Path (Join-Path $candidate $GlobalCliCmdName) -Kind 'marker'
    if ($cmdState -eq 'missing' -or $cmdState -eq 'managed') { return $candidate }
  }
  foreach ($candidate in $candidates) {
    if (Test-IsReparsePoint $candidate) { continue }
    if ((Test-Path -LiteralPath $candidate -PathType Container) -and (Test-DirectoryWritable $candidate)) { return $candidate }
  }
  $fallback = Join-Path $InstallDir 'bin'
  if (Test-IsReparsePoint $fallback) { throw "回退 CLI 目录是符号链接（重解析点），已拒绝：$fallback。请改用 -CliDir <目录> 指定真实目录。" }
  $item = Get-ItemIfExists $fallback
  if ($null -ne $item -and (-not $item.PSIsContainer)) { throw "回退 CLI 路径已存在且不是目录：$fallback。请改用 -CliDir <目录>。" }
  return $fallback
}

function Resolve-CliConflicts {
  param([string]$CliDir, [bool]$AllowOverwrite)
  $targets = @(
    @{ Path = (Join-Path $CliDir $GlobalCliCmdName); Kind = 'marker'; Prefix = ''; Label = '全局 CLI 主文件' },
    @{ Path = (Join-Path $CliDir $GlobalCliHelperName); Kind = 'marker'; Prefix = ''; Label = '全局 CLI 辅助脚本' },
    @{ Path = (Join-Path $CliDir $GlobalCliBinaryName); Kind = 'exe'; Prefix = 'feedstock-connector '; Label = '全局 CLI 可执行文件' },
    @{ Path = (Join-Path $CliDir $AgentName); Kind = 'exe'; Prefix = 'feedstock-connector-agent '; Label = 'agent CLI' }
  )
  $blocked = @()
  foreach ($t in $targets) {
    $state = Get-TargetState -Path $t.Path -Kind $t.Kind -Prefix $t.Prefix
    if ($state -eq 'directory') {
      throw ("CLI 目标同名路径是目录，无法安装（即使 -ForceCli 也不覆盖）：" + $t.Path + "。请改用 -CliDir <目录> 指定其他目录。")
    }
    if ($state -eq 'missing' -or $state -eq 'managed') { continue }
    $blocked += $t
  }
  if ($blocked.Count -eq 0) { return }
  if ($AllowOverwrite) { return }
  $paths = @($blocked | ForEach-Object { $_.Path })
  if (-not (Test-Interactive)) {
    Write-ErrorLine ("错误：全局 CLI/agent CLI 命令目标位置存在非本项目文件：" + ($paths -join '；'))
    Write-ErrorLine "下一步：改用 -CliDir <目录> 安装到其他位置，或确认覆盖后加 -ForceCli 重试。"
    exit 3
  }
  $replace = Read-Confirm ("以下同名文件不是本项目生成的全局 CLI/agent CLI 命令：" + ($paths -join '；') + "。是否清空并替换？") $false
  if (-not $replace) {
    Write-ErrorLine ("已取消安装，未修改目标文件：" + ($paths -join '；'))
    Write-ErrorLine "下一步：可改用 -CliDir <目录> 安装到其他位置，或使用 -ForceCli 显式覆盖。"
    exit 3
  }
}

function Add-CliDirToUserPath {
  param([string]$CliDir)
  $state = Get-UserPathRaw
  $userPath = [string]$state.Value
  if (Test-PathListContainsDir $userPath $CliDir) {
    return @{ Added = $false; Reopen = $false; Error = '' }
  }
  # 目录已在当前会话 PATH（例如机器级 PATH）时不改写 HKCU Path，卸载时也不应移除。
  if (Test-PathListContainsDir ([string]$env:PATH) $CliDir) {
    return @{ Added = $false; Reopen = $false; Error = '' }
  }
  $newValue = $CliDir
  if (-not [string]::IsNullOrEmpty($userPath)) {
    $trimmed = $userPath.TrimEnd(';')
    if ($trimmed.Length -gt 0) { $newValue = $trimmed + ';' + $CliDir }
  }
  $kind = $state.Kind
  if ($kind -ne [Microsoft.Win32.RegistryValueKind]::ExpandString -and $kind -ne [Microsoft.Win32.RegistryValueKind]::String) {
    $kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
  }
  try {
    Set-UserPathRaw -Value $newValue -Kind $kind -Create $true
    return @{ Added = $true; Reopen = $true; Error = '' }
  } catch {
    return @{ Added = $false; Reopen = $true; Error = [string]$_.Exception.Message }
  }
}

function Write-Utf8Atomic {
  param([string]$Path, [string]$Content, [bool]$WithBom)
  $dir = Split-Path -Parent $Path
  if (-not (Test-Path -LiteralPath $dir -PathType Container)) { New-Item -ItemType Directory -Force -Path $dir | Out-Null }
  $tmp = Join-Path $dir ('.feedstock-tmp.' + [Guid]::NewGuid().ToString('N'))
  $encoding = New-Object System.Text.UTF8Encoding($WithBom)
  try {
    [System.IO.File]::WriteAllText($tmp, $Content, $encoding)
    $existing = Get-ItemIfExists $Path
    if ($null -ne $existing) {
      if ($existing.PSIsContainer) { throw "目标同名路径是目录：$Path" }
      if (($existing.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { [System.IO.File]::Delete($Path) }
    }
    if (Test-Path -LiteralPath $Path) { Remove-Item -LiteralPath $Path -Force -ErrorAction SilentlyContinue }
    Move-Item -LiteralPath $tmp -Destination $Path -Force
  } finally {
    try { if (Test-Path -LiteralPath $tmp) { Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue } } catch {}
  }
}

function Copy-FileAtomic {
  param([string]$Source, [string]$Destination)
  $dir = Split-Path -Parent $Destination
  if (-not (Test-Path -LiteralPath $dir -PathType Container)) { New-Item -ItemType Directory -Force -Path $dir | Out-Null }
  $tmp = Join-Path $dir ('.feedstock-tmp.' + [Guid]::NewGuid().ToString('N'))
  try {
    [System.IO.File]::Copy($Source, $tmp, $true)
    $existing = Get-ItemIfExists $Destination
    if ($null -ne $existing) {
      if ($existing.PSIsContainer) { throw "目标同名路径是目录：$Destination" }
      if (($existing.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { [System.IO.File]::Delete($Destination) }
    }
    if (Test-Path -LiteralPath $Destination) { Remove-Item -LiteralPath $Destination -Force -ErrorAction SilentlyContinue }
    Move-Item -LiteralPath $tmp -Destination $Destination -Force
  } finally {
    try { if (Test-Path -LiteralPath $tmp) { Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue } } catch {}
  }
}

# ---------------------------------------------------------------------------
# 当前实例指针（当前用户 ACL、原子写、拒绝重解析点）
# ---------------------------------------------------------------------------
function Protect-PointerAcl {
  param([string]$Dir, [string]$File)
  try {
    $owner = [System.Security.Principal.WindowsIdentity]::GetCurrent().Name
    if ([string]::IsNullOrEmpty($owner)) { return }
    & icacls.exe $Dir /inheritance:r /grant:r "${owner}:(OI)(CI)F" 2>$null | Out-Null
    & icacls.exe $File /inheritance:r /grant:r "${owner}:F" 2>$null | Out-Null
  } catch {}
}

function Get-PointerPaths {
  $local = $env:LOCALAPPDATA
  if ([string]::IsNullOrEmpty($local)) { return @{ Ok = $false; Dir = ''; File = '' } }
  $dir = Join-Path $local 'feedstock-connector'
  return @{ Ok = $true; Dir = $dir; File = (Join-Path $dir 'current') }
}

function Write-Pointer {
  param([string]$TargetDir)
  $paths = Get-PointerPaths
  if (-not $paths.Ok) { throw 'LOCALAPPDATA 未设置，无法写入当前实例指针。请设置 LOCALAPPDATA 后重试。' }
  $dir = $paths.Dir
  $ptr = $paths.File
  if (Test-IsReparsePoint $dir) { throw "当前实例指针目录是符号链接（重解析点），已拒绝写入：$dir。请移除该链接后重试。" }
  $dirItem = Get-ItemIfExists $dir
  if ($null -ne $dirItem) {
    if (-not $dirItem.PSIsContainer) { throw "当前实例指针路径不是目录：$dir。请检查并移除该路径后重试。" }
  } else {
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
  }
  if (Test-IsReparsePoint $ptr) { throw "当前实例指针是符号链接（重解析点），已拒绝覆盖：$ptr。请移除该链接后重试。" }
  $ptrItem = Get-ItemIfExists $ptr
  if ($null -ne $ptrItem -and $ptrItem.PSIsContainer) { throw "当前实例指针不是普通文件：$ptr。请检查并移除该路径后重试。" }
  $canonical = Normalize-WinPath $TargetDir
  if ($canonical.Length -eq 0 -or (-not [System.IO.Path]::IsPathRooted($canonical))) { throw "安装目录必须是绝对路径，无法写入当前实例指针：$TargetDir" }
  if ($canonical.IndexOf([char]0) -ge 0 -or $canonical.IndexOf("`r") -ge 0 -or $canonical.IndexOf("`n") -ge 0) { throw '安装目录包含非法控制字符，无法写入当前实例指针。' }
  if (-not (Test-Path -LiteralPath (Join-Path $canonical 'install.env') -PathType Leaf)) { throw "安装目录不是有效安装（缺少 install.env）：$canonical" }
  if (-not (Test-Path -LiteralPath (Join-Path $canonical 'connector.cmd') -PathType Leaf)) { throw "安装目录不是有效安装（缺少 connector.cmd）：$canonical" }
  $tmp = Join-Path $dir ('.current.' + [Guid]::NewGuid().ToString('N'))
  $utf8 = New-Object System.Text.UTF8Encoding($false)
  try {
    [System.IO.File]::WriteAllText($tmp, ($canonical + "`n"), $utf8)
    try {
      Move-Item -LiteralPath $tmp -Destination $ptr -Force -ErrorAction Stop
    } catch {
      if (Test-Path -LiteralPath $ptr) { Remove-Item -LiteralPath $ptr -Force -ErrorAction Stop }
      Move-Item -LiteralPath $tmp -Destination $ptr -Force -ErrorAction Stop
    }
  } catch {
    try { if (Test-Path -LiteralPath $tmp) { Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue } } catch {}
    throw "更新当前实例指针失败：$ptr。请检查目录权限后重试。"
  }
  Protect-PointerAcl -Dir $dir -File $ptr
}

# ---------------------------------------------------------------------------
# 安装目录校验、端口与进程归属
# ---------------------------------------------------------------------------
function Assert-InstallDirUsable {
  param([string]$Dir)
  $item = Get-ItemIfExists $Dir
  if ($null -eq $item) { return }
  if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { throw "安装目录是符号链接（重解析点），已拒绝：$Dir。请使用真实目录。" }
  if (-not $item.PSIsContainer) { throw "安装路径已存在且不是目录：$Dir。请改用其他 -InstallDir 或移除该文件。" }
  $envFile = Join-Path $Dir 'install.env'
  $envItem = Get-ItemIfExists $envFile
  if ($null -ne $envItem) {
    if (($envItem.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { throw "install.env 是符号链接（重解析点），已拒绝：$envFile。请修复或改用其他安装目录。" }
    if (-not $envItem.PSIsContainer) {
      $existing = Read-EnvMap $envFile
      if ((Get-EnvValue $existing 'INSTALL_FORMAT') -ne '1') { throw "已有安装状态无效（INSTALL_FORMAT 必须为 1）：$envFile。请修复或改用其他安装目录。" }
      $oldKind = Get-EnvValue $existing 'INSTALL_KIND'
      if ($oldKind.Length -gt 0 -and $oldKind -ne 'windows') { throw "目标目录已存在其它类型（$oldKind）的连接器安装：$Dir。请改用独立的安装目录。" }
      $stateDir = Get-EnvValue $existing 'INSTALL_DIR'
      if ($stateDir.Length -gt 0) {
        $stateFull = $stateDir
        if (-not [System.IO.Path]::IsPathRooted($stateFull)) { $stateFull = Join-Path $Dir $stateFull }
        if (-not (Test-SamePath $stateFull $Dir)) { throw "已有安装的 INSTALL_DIR（$stateDir）与当前安装目录（$Dir）不一致。请使用原安装目录或改用新目录。" }
      }
      $dataState = Get-EnvValue $existing 'CONNECTOR_DATA_DIR'
      if ($dataState.Length -eq 0) { $dataState = Get-EnvValue $existing 'DATA_DIR' }
      if ($dataState.Length -gt 0 -and (-not (Test-SamePath $dataState (Join-Path $Dir 'data')))) {
        throw "已有安装的数据目录不在 <InstallDir>\data（$dataState），拒绝接管：$Dir。请使用原安装器管理该安装，或改用新安装目录。"
      }
      return
    }
  }
  $entries = @(Get-ChildItem -LiteralPath $Dir -Force -ErrorAction SilentlyContinue)
  foreach ($entry in $entries) {
    $name = [string]$entry.Name
    if ($name -ieq 'current' -or $name -ieq 'data' -or $name -ieq 'logs' -or $name -ieq 'app' -or $name -ieq 'bin' -or $name -ieq 'skills') { continue }
    if ($name -like '.skills.new.*' -or $name -like '.skills.old.*' -or $name -like '.app.new.*' -or $name -like '.app.old.*') { continue }
    throw "目标目录非空且不是已有安装：$Dir（发现 $name）。请改用空目录或清理现有文件。"
  }
}

function Test-PortAvailable {
  param([int]$Port)
  if ($Port -lt 1 -or $Port -gt 65535) { return $false }
  try {
    $listeners = @(Get-NetTCPConnection -State Listen -LocalPort $Port -ErrorAction Stop)
    if ($listeners.Count -gt 0) { return $false }
  } catch {}
  $listener = $null
  try {
    $listener = New-Object System.Net.Sockets.TcpListener ([System.Net.IPAddress]::Any), $Port
    $listener.Start()
    return $true
  } catch {
    return $false
  } finally {
    if ($null -ne $listener) { try { $listener.Stop() } catch {} }
  }
}

function Get-CimProcessList {
  param([string]$ImageName)
  try {
    return @(Get-CimInstance Win32_Process -Filter ("Name = '" + $ImageName.Replace("'", "''") + "'") -ErrorAction Stop)
  } catch {
    return $null
  }
}

function Test-CommandBelongsToInstall {
  param([string]$CommandLine, [string]$InstallDir, [string]$ConfigPath, [string]$Kind)
  if ([string]::IsNullOrWhiteSpace($CommandLine)) { return $false }
  $cmd = $CommandLine.ToLowerInvariant()
  $dir = $InstallDir.ToLowerInvariant()
  if ($Kind -eq 'tray') {
    $trayPs1 = (Join-Path $InstallDir 'app\feedstock-connector-tray.ps1').ToLowerInvariant()
    $trayCmd = (Join-Path $InstallDir 'app\feedstock-connector-tray.cmd').ToLowerInvariant()
    if ($cmd.Contains($trayPs1) -or $cmd.Contains($trayCmd)) { return $true }
    return ($cmd.Contains($dir) -and ($cmd.Contains('tray') -or $cmd.Contains('powershell')))
  }
  if ([string]::IsNullOrWhiteSpace($ConfigPath)) { return $false }
  $cfg = $ConfigPath.ToLowerInvariant()
  if (-not $cmd.Contains($cfg)) { return $false }
  return ($cmd.Contains('feedstock-connector') -or $cmd.Contains('server.js') -or $cmd.Contains('node.exe') -or $cmd.Contains(' serve'))
}

function Stop-Existing {
  param([string]$InstallDir, [string]$ConfigPath)
  $logDir = Join-Path $InstallDir 'logs'
  $trayPid = Join-Path $logDir 'tray.pid'
  $connectorPid = Join-Path $logDir 'connector.pid'
  $stoppedTray = $false
  $stoppedConnector = $false

  # 优先调用旧控制入口 stop（兼容基线 Node 脚本与当前 Go 控制入口）；失败/超时后按 pid + CIM 命令行核对兜底。
  $controlCmd = Join-Path $InstallDir 'connector.cmd'
  if (Test-Path -LiteralPath $controlCmd -PathType Leaf) {
    try {
      $psi = New-Object System.Diagnostics.ProcessStartInfo
      if ([string]::IsNullOrWhiteSpace($env:ComSpec)) { $psi.FileName = 'cmd.exe' } else { $psi.FileName = $env:ComSpec }
      $psi.Arguments = '/d /s /c ""' + $controlCmd + '" stop"'
      $psi.WorkingDirectory = $InstallDir
      $psi.UseShellExecute = $false
      $psi.CreateNoWindow = $true
      $psi.RedirectStandardOutput = $true
      $psi.RedirectStandardError = $true
      $ctrl = [System.Diagnostics.Process]::Start($psi)
      [void]$ctrl.StandardOutput.ReadToEnd()
      [void]$ctrl.StandardError.ReadToEnd()
      if (-not $ctrl.WaitForExit(20000)) { try { $ctrl.Kill() } catch {} }
    } catch {}
  }

  # 托盘进程：只杀命令行明确归属本安装的 powershell 进程。
  $psList = Get-CimProcessList 'powershell.exe'
  if ($null -ne $psList) {
    foreach ($proc in $psList) {
      if ([int]$proc.ProcessId -eq $PID) { continue }
      if (Test-CommandBelongsToInstall -CommandLine ([string]$proc.CommandLine) -InstallDir $InstallDir -ConfigPath $ConfigPath -Kind 'tray') {
        try { Stop-Process -Id ([int]$proc.ProcessId) -Force -ErrorAction Stop; $stoppedTray = $true } catch {}
      }
    }
  }

  # 连接器进程：Go 二进制或基线 Node（server.js + 本安装 connector.json）。
  foreach ($image in @('feedstock-connector.exe', 'node.exe')) {
    $list = Get-CimProcessList $image
    if ($null -eq $list) { continue }
    foreach ($proc in $list) {
      if (Test-CommandBelongsToInstall -CommandLine ([string]$proc.CommandLine) -InstallDir $InstallDir -ConfigPath $ConfigPath -Kind 'connector') {
        try { Stop-Process -Id ([int]$proc.ProcessId) -Force -ErrorAction Stop; $stoppedConnector = $true } catch {}
      }
    }
  }

  # 清理 pid 文件：仅删除已不存在/非本安装归属的陈旧文件；CIM 不可用时保守只清陈旧 pid。
  foreach ($pidFile in @($trayPid, $connectorPid)) {
    if (-not (Test-Path -LiteralPath $pidFile -PathType Leaf)) { continue }
    $rawPid = ''
    try { $rawPid = ([string](Get-Content -LiteralPath $pidFile -Raw -ErrorAction SilentlyContinue)).Trim() } catch {}
    if ($rawPid -notmatch '^\d+$') { Remove-Item -LiteralPath $pidFile -Force -ErrorAction SilentlyContinue; continue }
    $procId = [int]$rawPid
    $alive = $false
    try { $alive = $null -ne (Get-Process -Id $procId -ErrorAction SilentlyContinue) } catch { $alive = $false }
    if (-not $alive) { Remove-Item -LiteralPath $pidFile -Force -ErrorAction SilentlyContinue }
  }
  Start-Sleep -Milliseconds 300
  return $stoppedTray
}

# ---------------------------------------------------------------------------
# app 替换、旧残留清理与宿主系统信任
# ---------------------------------------------------------------------------
function Update-App {
  param([string]$PackageDir, [string]$InstallDir, [string]$AppDir)
  $newApp = Join-Path $InstallDir ('.app.new.' + [Guid]::NewGuid().ToString('N'))
  $oldApp = Join-Path $InstallDir ('.app.old.' + [Guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory -Force -Path (Join-Path $newApp 'bin') | Out-Null
  try {
    foreach ($name in @('feedstock-connector.exe', 'feedstock-connector-agent.exe')) {
      Copy-Item -LiteralPath (Join-Path $PackageDir ('bin\' + $name)) -Destination (Join-Path $newApp ('bin\' + $name)) -Force
    }
    foreach ($name in @('feedstock-connector.cmd', 'feedstock-connector.ps1', 'feedstock-connector-tray.cmd', 'feedstock-connector-tray.ps1', 'feedstock-connector.ico')) {
      Copy-Item -LiteralPath (Join-Path $PackageDir $name) -Destination (Join-Path $newApp $name) -Force
    }
    if (Test-Path -LiteralPath $AppDir) {
      if (Test-IsReparsePoint $AppDir) { throw "安装目录中的 app 是符号链接（重解析点），拒绝覆盖：$AppDir。" }
      Move-Item -LiteralPath $AppDir -Destination $oldApp -Force
    }
    Move-Item -LiteralPath $newApp -Destination $AppDir -Force
    if (Test-Path -LiteralPath $oldApp) { Remove-Item -LiteralPath $oldApp -Recurse -Force -ErrorAction SilentlyContinue }
  } catch {
    if ((-not (Test-Path -LiteralPath $AppDir)) -and (Test-Path -LiteralPath $oldApp)) {
      try { Move-Item -LiteralPath $oldApp -Destination $AppDir -Force } catch {}
    }
    throw
  } finally {
    try { if (Test-Path -LiteralPath $newApp) { Remove-Item -LiteralPath $newApp -Recurse -Force -ErrorAction SilentlyContinue } } catch {}
  }
}

function Remove-LegacyArtifacts {
  param([string]$InstallDir)
  foreach ($legacy in @((Join-Path $InstallDir 'skills'), (Join-Path $InstallDir 'data\skills'), (Join-Path $InstallDir 'data\.download-tmp'))) {
    if (Test-Path -LiteralPath $legacy) { Remove-Item -LiteralPath $legacy -Recurse -Force -ErrorAction SilentlyContinue }
  }
  foreach ($dir in @($InstallDir, (Join-Path $InstallDir 'data'))) {
    if (-not (Test-Path -LiteralPath $dir -PathType Container)) { continue }
    foreach ($stale in @(Get-ChildItem -LiteralPath $dir -Force -ErrorAction SilentlyContinue | Where-Object { $_.Name -like '.skills.new.*' -or $_.Name -like '.skills.old.*' -or $_.Name -like '.app.new.*' -or $_.Name -like '.app.old.*' })) {
      Remove-Item -LiteralPath $stale.FullName -Recurse -Force -ErrorAction SilentlyContinue
    }
  }
}

function Remove-LegacyCliTools {
  param([string]$CliDir)
  if ([string]::IsNullOrWhiteSpace($CliDir)) { return }
  foreach ($name in $LegacyAgentNames) {
    $path = Join-Path $CliDir $name
    $item = Get-ItemIfExists $path
    if ($null -eq $item -or $item.PSIsContainer) { continue }
    if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { continue }
    $prefix = [System.IO.Path]::GetFileNameWithoutExtension($name) + ' '
    $line = Get-VersionLine $path
    if ($line.StartsWith($prefix, [System.StringComparison]::Ordinal)) {
      try { Remove-Item -LiteralPath $path -Force -ErrorAction Stop } catch {}
    }
  }
}

function Set-EnvFileValue {
  param([string]$Path, [string]$Key, [string]$Value)
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return }
  $raw = [System.IO.File]::ReadAllText($Path, [System.Text.Encoding]::UTF8)
  $bom = ''
  if ($raw.Length -gt 0 -and $raw[0] -eq [char]0xFEFF) { $bom = [string][char]0xFEFF; $raw = $raw.Substring(1) }
  $normalized = $raw.Replace("`r`n", "`n")
  $keepTrailing = $normalized.EndsWith("`n")
  if ($keepTrailing) { $normalized = $normalized.Substring(0, $normalized.Length - 1) }
  $lines = @()
  if ($normalized.Length -gt 0) { $lines = @($normalized -split "`n") }
  $replaced = $false
  for ($i = 0; $i -lt $lines.Count; $i++) {
    if (([string]$lines[$i]).StartsWith($Key + '=')) { $lines[$i] = $Key + '=' + $Value; $replaced = $true; break }
  }
  if (-not $replaced) { $lines += ($Key + '=' + $Value) }
  $content = $bom + (($lines -join "`r`n") + "`r`n")
  Write-Utf8Atomic -Path $Path -Content $content -WithBom $true
}

function Invoke-HostSystemTrust {
  param([string]$InstallDir, [string]$DataDir, [string]$Mode, [bool]$NonInteractive)
  $envFile = Join-Path $InstallDir 'install.env'
  $exe = Join-Path $InstallDir 'app\bin\feedstock-connector.exe'
  $caFile = Join-Path $DataDir 'secrets\ca.crt'
  if ($Mode -eq 'no') {
    Set-EnvFileValue -Path $envFile -Key 'CA_TRUST_STATE' -Value 'skipped'
    return @{ State = 'skipped'; Store = ''; Summary = '已跳过系统信任检查与安装（未检查/未安装）' }
  }
  if (-not (Test-Path -LiteralPath $caFile -PathType Leaf)) {
    Set-EnvFileValue -Path $envFile -Key 'CA_TRUST_STATE' -Value 'missing'
    return @{ State = 'missing'; Store = ''; Summary = '跳过系统信任检查：未找到本地 CA 文件（系统信任模式或 CA 文件缺失）；未检查/未安装' }
  }
  $trustArgs = @('--home', $InstallDir, 'ca', 'trust')
  if ($Mode -eq 'yes' -or $NonInteractive) { $trustArgs += '--yes' }
  try { & $exe @trustArgs | Out-Host } catch {}
  $map = Read-EnvMap $envFile
  $state = Get-EnvValue $map 'CA_TRUST_STATE'
  $store = Get-EnvValue $map 'CA_TRUST_STORE'
  if ($state.Length -eq 0) { $state = 'not_installed' }
  $summary = '未安装（可按上方提示与手工命令处理）'
  switch ($state) {
    'trusted' { $summary = '已受系统信任（' + $store + '）' }
    'installed' { $summary = '已安装到系统受信任根证书存储（' + $store + '）' }
    'skipped' { $summary = '已跳过系统信任检查与安装（未检查/未安装）' }
    'declined' { $summary = '未安装（已取消）' }
    'missing' { $summary = '未检查（无本地 CA 文件）' }
  }
  return @{ State = $state; Store = $store; Summary = $summary }
}

# ---------------------------------------------------------------------------
# 快捷方式、卸载注册项与状态展示
# ---------------------------------------------------------------------------
function New-Shortcut {
  param([string]$Path, [string]$Target, [string]$Arguments, [string]$WorkingDirectory, [string]$Description, [string]$IconLocation = '')
  $shell = New-Object -ComObject WScript.Shell
  $shortcut = $shell.CreateShortcut($Path)
  $shortcut.TargetPath = $Target
  $shortcut.Arguments = $Arguments
  $shortcut.WorkingDirectory = $WorkingDirectory
  $shortcut.WindowStyle = 7
  $shortcut.Description = $Description
  if (-not [string]::IsNullOrEmpty($IconLocation)) { $shortcut.IconLocation = $IconLocation }
  $shortcut.Save()
}

function Test-ShortcutBelongsToInstall {
  param([string]$Path, [string]$TrayScript, [string]$UninstallScript, [string]$InstallDir)
  $item = Get-ItemIfExists $Path
  if ($null -eq $item -or $item.PSIsContainer) { return $false }
  try {
    $shell = New-Object -ComObject WScript.Shell
    $shortcut = $shell.CreateShortcut($Path)
    $text = ([string]$shortcut.TargetPath) + ' ' + ([string]$shortcut.Arguments) + ' ' + ([string]$shortcut.WorkingDirectory)
  } catch { return $false }
  if ($text.IndexOf($TrayScript, [System.StringComparison]::OrdinalIgnoreCase) -ge 0) { return $true }
  if ($text.IndexOf($UninstallScript, [System.StringComparison]::OrdinalIgnoreCase) -ge 0) { return $true }
  if ($text.IndexOf(('"' + $InstallDir + '"'), [System.StringComparison]::OrdinalIgnoreCase) -ge 0) { return $true }
  return $false
}

function Show-InstallStatus {
  param([string]$StatusDir)
  $stateFile = Join-Path $StatusDir 'install.env'
  $appDir = Join-Path $StatusDir 'app'
  $dataDir = Join-Path $StatusDir 'data'
  $configPath = Join-Path $dataDir 'connector.json'
  $trayScript = Join-Path $appDir 'feedstock-connector-tray.ps1'
  $envMap = Read-EnvMap $stateFile
  $hasEnv = Test-Path -LiteralPath $stateFile -PathType Leaf
  $hasConfig = Test-Path -LiteralPath $configPath -PathType Leaf
  Write-Host '当前安装/配置状态：'
  Write-Host ("  安装目录:     " + $StatusDir)
  Write-Host ("  数据目录:     " + $dataDir)
  Write-Host ("  实例状态:     " + $(if ($hasEnv -or $hasConfig) { '已安装/已配置' } else { '未发现安装或配置' }))
  if ($hasEnv) {
    foreach ($pair in @(
      @('安装类型', 'INSTALL_KIND'), @('已安装版本', 'SOURCE_VERSION'), @('应用版本', 'SOURCE_APP_VERSION'),
      @('Commit', 'SOURCE_COMMIT'), @('更新时间', 'UPDATED_AT'), @('全局 CLI', 'GLOBAL_CLI_PATH'),
      @('系统信任状态', 'CA_TRUST_STATE'), @('系统信任存储', 'CA_TRUST_STORE')
    )) {
      $value = Get-EnvValue $envMap $pair[1]
      if ($value.Length -gt 0) { Write-Host ("  " + $pair[0] + ": " + $value) }
    }
  } else {
    Write-Host '  安装记录:     未发现 install.env'
  }
  if ($hasConfig) {
    try {
      $cfg = Get-Content -LiteralPath $configPath -Raw -ErrorAction Stop | ConvertFrom-Json
      Write-Host '  配置文件:     存在（connector.json）'
      if ($null -ne $cfg.center_url) { Write-Host ("  中心地址:     " + [string]$cfg.center_url) }
      if ($null -ne $cfg.listen_port) { Write-Host ("  HTTPS 端口:   " + [string]$cfg.listen_port) }
      if ($null -ne $cfg.mcp_listen_port) { Write-Host ("  MCP 端口:     " + [string]$cfg.mcp_listen_port) }
    } catch {
      Write-Host '  配置文件:     存在但无法解析'
    }
  } else {
    Write-Host '  配置文件:     不存在'
  }
  $trayRunning = $false
  $psList = Get-CimProcessList 'powershell.exe'
  if ($null -ne $psList) {
    foreach ($proc in $psList) {
      if (Test-CommandBelongsToInstall -CommandLine ([string]$proc.CommandLine) -InstallDir $StatusDir -ConfigPath $configPath -Kind 'tray') { $trayRunning = $true }
    }
  }
  Write-Host ("  托盘状态:     " + $(if ($trayRunning) { '运行中' } else { '未运行' }))
  $pointer = Get-PointerPaths
  if ($pointer.Ok) {
    $pointerTarget = ''
    if (Test-Path -LiteralPath $pointer.File -PathType Leaf) {
      try { $pointerTarget = ([string](Get-Content -LiteralPath $pointer.File -Raw -ErrorAction Stop)).Trim() } catch { $pointerTarget = '' }
    }
    Write-Host ("  当前实例指针: " + $(if ($pointerTarget.Length -gt 0) { $pointerTarget } else { '未设置' }))
  }
}

function Test-ConnectorPidOwned {
  param([string]$InstallDir, [string]$ConfigPath)
  $pidFile = Join-Path $InstallDir 'logs\connector.pid'
  if (-not (Test-Path -LiteralPath $pidFile -PathType Leaf)) { return $false }
  $raw = ''
  try { $raw = ([string](Get-Content -LiteralPath $pidFile -Raw -ErrorAction SilentlyContinue)).Trim() } catch { return $false }
  if ($raw -notmatch '^\d+$') { return $false }
  $procId = [int]$raw
  $alive = $false
  try { $alive = $null -ne (Get-Process -Id $procId -ErrorAction SilentlyContinue) } catch { $alive = $false }
  if (-not $alive) { return $false }
  $list = Get-CimProcessList 'feedstock-connector.exe'
  if ($null -eq $list) { return $false }
  foreach ($proc in $list) {
    if ([int]$proc.ProcessId -eq $procId -and (Test-CommandBelongsToInstall -CommandLine ([string]$proc.CommandLine) -InstallDir $InstallDir -ConfigPath $ConfigPath -Kind 'connector')) { return $true }
  }
  return $false
}

function Show-CompleteDialog {
  param([string]$Message, [bool]$OfferStart)
  try {
    Add-Type -AssemblyName System.Windows.Forms -ErrorAction Stop
    Add-Type -AssemblyName System.Drawing -ErrorAction Stop
    $form = New-Object System.Windows.Forms.Form
    $form.Text = 'feedstock 连接器'
    $form.StartPosition = 'CenterScreen'
    $form.FormBorderStyle = 'FixedDialog'
    $form.MaximizeBox = $false
    $form.MinimizeBox = $false
    $form.TopMost = $true
    $form.ClientSize = New-Object System.Drawing.Size(520, 220)
    $label = New-Object System.Windows.Forms.Label
    $label.Text = $Message
    $label.SetBounds(16, 16, 488, 136)
    $form.Controls.Add($label)
    $btnClose = New-Object System.Windows.Forms.Button
    $btnClose.Text = '关闭'
    $btnClose.SetBounds(318, 170, 90, 30)
    $btnClose.DialogResult = [System.Windows.Forms.DialogResult]::OK
    $form.Controls.Add($btnClose)
    $btnStart = $null
    if ($OfferStart) {
      $btnStart = New-Object System.Windows.Forms.Button
      $btnStart.Text = '立即启动'
      $btnStart.SetBounds(414, 170, 90, 30)
      $btnStart.DialogResult = [System.Windows.Forms.DialogResult]::Yes
      $form.Controls.Add($btnStart)
    }
    $form.AcceptButton = $btnClose
    $result = $form.ShowDialog()
    $form.Dispose()
    return ($result -eq [System.Windows.Forms.DialogResult]::Yes)
  } catch {
    return $false
  }
}

# ---------------------------------------------------------------------------
# 主流程
# ---------------------------------------------------------------------------
try {
  $interactive = Test-Interactive
  if ($AutoStart -and $NoAutoStart) { Fail-Usage '不能同时使用 -AutoStart 与 -NoAutoStart。' }
  if ($TrustSystemCa -and $NoTrustSystemCa) { Fail-Usage '-TrustSystemCa 与 -NoTrustSystemCa 不能同时使用。' }

  # 1. 发布包完整性（版本/commit/文件集合/SHA-256）。
  $release = Read-ReleaseInfo (Join-Path $PackageDir 'RELEASE-INFO')
  $version = $release.Version
  $appVersion = $release.Version
  $commit = $release.Commit
  $releaseVersion = $release.Release
  Test-PackageIntegrity -Dir $PackageDir -Release $release

  # 2. 安装目录与已有安装状态。
  if ([string]::IsNullOrWhiteSpace($InstallDir)) { Fail-Usage '安装目录不能为空。' '示例：-InstallDir "$env:LOCALAPPDATA\feedstock-connector"' }
  $InstallDir = Normalize-WinPath $InstallDir
  if ($InstallDir.Length -eq 0 -or $InstallDir -eq '\') { Fail-Usage ("安装目录非法：" + $InstallDir) }
  $pkgFull = Normalize-WinPath $PackageDir
  if ((Test-SamePath $pkgFull $InstallDir) -or (Test-PathInsideDir $InstallDir $pkgFull) -or (Test-PathInsideDir $pkgFull $InstallDir)) {
    Fail-Usage '请将安装包解压到安装目录之外，再运行 install-connector-windows.cmd。'
  }
  $AppDir = Join-Path $InstallDir 'app'
  $DataDir = Join-Path $InstallDir 'data'
  $LogDir = Join-Path $InstallDir 'logs'
  $ConfigPath = Join-Path $DataDir 'connector.json'
  $StateFile = Join-Path $InstallDir 'install.env'
  $TrayScript = Join-Path $AppDir 'feedstock-connector-tray.ps1'
  $UninstallScript = Join-Path $InstallDir 'uninstall-connector-windows.ps1'
  $ControlCmd = Join-Path $InstallDir 'connector.cmd'
  $ControlPs1 = Join-Path $InstallDir 'connector.ps1'
  $oldEnv = Read-EnvMap $StateFile
  $oldCliDirValue = Get-EnvValue $oldEnv 'CLI_DIR'
  $oldGlobalCli = Get-EnvValue $oldEnv 'GLOBAL_CLI_PATH'
  $oldPathAdded = ((Get-EnvValue $oldEnv 'PATH_ENTRY_ADDED') -eq '1')
  $oldInstalledAt = Get-EnvValue $oldEnv 'INSTALLED_AT'
  if ($oldCliDirValue.Length -eq 0 -and $oldGlobalCli.Length -gt 0) {
    try { $oldCliDirValue = Split-Path -Parent $oldGlobalCli } catch { $oldCliDirValue = '' }
  }

  if ($Status) {
    Show-InstallStatus -StatusDir $InstallDir
    exit 0
  }
  Assert-InstallDirUsable -Dir $InstallDir

  # 3. `--` 后的 setup 参数过滤与信任模式映射。
  $mappedTrust = ''
  $filteredSetupArgs = @()
  foreach ($arg in @($SetupArgs)) {
    $text = [string]$arg
    $flag = $text
    $eq = $text.IndexOf('=')
    if ($eq -gt 0) { $flag = $text.Substring(0, $eq) }
    if (@('--install-dir', '--config', '--secrets-dir', '--storage-dir', '--listen-port', '--mcp-port') -contains $flag) {
      Fail-Usage ("setup 参数 " + $flag + " 由安装器管理（数据目录固定为 <InstallDir>\data，端口由 -ListenPort/-McpPort 指定）") '请去掉该参数后重试。'
    }
    if ($text -eq '--install-system-ca') {
      if ($mappedTrust -eq 'no') { Fail-Usage '--install-system-ca 与 --no-install-system-ca 不能同时使用。' }
      $mappedTrust = 'yes'
      continue
    }
    if ($text -eq '--no-install-system-ca') {
      if ($mappedTrust -eq 'yes') { Fail-Usage '--install-system-ca 与 --no-install-system-ca 不能同时使用。' }
      $mappedTrust = 'no'
      continue
    }
    if ($text -like '--install-system-ca=*' -or $text -like '--no-install-system-ca=*') {
      Fail-Usage ("setup 参数 " + $text + " 不接受赋值形式") '请直接使用 --install-system-ca 或 --no-install-system-ca。'
    }
    $filteredSetupArgs += $text
  }
  $SetupArgs = $filteredSetupArgs
  $trustMode = 'auto'
  $envTrust = [string]$env:CONNECTOR_INSTALL_TRUST_CA
  if (-not [string]::IsNullOrWhiteSpace($envTrust)) {
    switch ($envTrust.Trim().ToLowerInvariant()) {
      '1' { $trustMode = 'yes' }
      'true' { $trustMode = 'yes' }
      'yes' { $trustMode = 'yes' }
      'on' { $trustMode = 'yes' }
      '0' { $trustMode = 'no' }
      'false' { $trustMode = 'no' }
      'no' { $trustMode = 'no' }
      'off' { $trustMode = 'no' }
      'auto' { $trustMode = 'auto' }
      default { Fail-Usage ("CONNECTOR_INSTALL_TRUST_CA 非法：" + $envTrust) '请使用 1 或 0，或不设置该环境变量。' }
    }
  }
  if ($mappedTrust.Length -gt 0) { $trustMode = $mappedTrust }
  if ($TrustSystemCa) { $trustMode = 'yes' }
  if ($NoTrustSystemCa) { $trustMode = 'no' }

  # 4. 全局 CLI 位置与冲突判定（在改动安装目录前完成；冲突退出 3）。
  $legacyCliDir = ''
  if ([string]::IsNullOrWhiteSpace($CliDir)) { $legacyCliDir = Get-LegacyCliDir -OldEnv $oldEnv }
  $resolvedCliDir = Select-CliDir -Requested $CliDir -InstallDir $InstallDir -LegacyDir $legacyCliDir
  if (Test-IsReparsePoint $resolvedCliDir) { Fail-Usage ("CLI 目标目录是符号链接（重解析点），已拒绝：" + $resolvedCliDir) '请改用真实目录或 -CliDir <目录>。' }
  $resolvedCliItem = Get-ItemIfExists $resolvedCliDir
  if ($null -ne $resolvedCliItem -and (-not $resolvedCliItem.PSIsContainer)) { Fail-Usage ("CLI 目标路径已存在且不是目录：" + $resolvedCliDir) '请传入目录或改用 -CliDir <目录>。' }
  Resolve-CliConflicts -CliDir $resolvedCliDir -AllowOverwrite ([bool]$ForceCli)

  $cliCmdSource = [System.IO.File]::ReadAllText((Join-Path $PackageDir 'feedstock-connector-cli.cmd'), [System.Text.Encoding]::UTF8) -replace "`r?`n", "`r`n"
  $cliPs1Source = [System.IO.File]::ReadAllText((Join-Path $PackageDir 'feedstock-connector-cli.ps1'), [System.Text.Encoding]::UTF8) -replace "`r?`n", "`r`n"
  if ($cliCmdSource.IndexOf($MarkerText, [System.StringComparison]::Ordinal) -lt 0) { throw '全局 CLI .cmd 模板缺少所有权 marker。' }
  if ($cliPs1Source.IndexOf($MarkerText, [System.StringComparison]::Ordinal) -lt 0) { throw '全局 CLI .ps1 模板缺少所有权 marker。' }

  # 5. 交互式整理安装目录/端口：先停止旧服务再判定端口可用性。
  $hasExisting = (Test-Path -LiteralPath $StateFile -PathType Leaf) -or (Test-Path -LiteralPath $ConfigPath -PathType Leaf)
  New-Item -ItemType Directory -Force -Path $InstallDir, $DataDir, $LogDir | Out-Null
  New-Item -ItemType Directory -Force -Path $resolvedCliDir | Out-Null
  if (-not (Test-DirectoryWritable $resolvedCliDir)) { throw "CLI 目标目录不可写：$resolvedCliDir。请改用 -CliDir <目录> 指定可写目录。" }

  $trayWasRunning = $false
  $psList = Get-CimProcessList 'powershell.exe'
  if ($null -ne $psList) {
    foreach ($proc in $psList) {
      if (Test-CommandBelongsToInstall -CommandLine ([string]$proc.CommandLine) -InstallDir $InstallDir -ConfigPath $ConfigPath -Kind 'tray') { $trayWasRunning = $true }
    }
  }
  [void](Stop-Existing -InstallDir $InstallDir -ConfigPath $ConfigPath)

  # 6. 替换 app/ 与入口脚本，清理旧残留（保留 data/）。
  Update-App -PackageDir $PackageDir -InstallDir $InstallDir -AppDir $AppDir
  Remove-LegacyArtifacts -InstallDir $InstallDir
  New-Item -ItemType Directory -Force -Path (Join-Path $InstallDir 'data') | Out-Null
  Copy-FileAtomic -Source (Join-Path $PackageDir 'connector.cmd') -Destination $ControlCmd
  Copy-FileAtomic -Source (Join-Path $PackageDir 'connector.ps1') -Destination $ControlPs1
  foreach ($name in @('uninstall-connector-windows.cmd', 'uninstall-connector-windows.ps1')) {
    Copy-FileAtomic -Source (Join-Path $PackageDir $name) -Destination (Join-Path $InstallDir $name)
  }

  $exe = Join-Path $AppDir 'bin\feedstock-connector.exe'
  if (-not (Test-Path -LiteralPath $exe -PathType Leaf)) { throw "安装后未找到连接器程序：$exe" }

  # 7. 端口：显式参数/已有配置/install.env 优先，交互冲突重输，非交互报错。
  $existingListenPort = 0
  $existingMcpPort = 0
  $existingConfig = $null
  if (Test-Path -LiteralPath $ConfigPath -PathType Leaf) {
    try {
      $existingConfig = Get-Content -LiteralPath $ConfigPath -Raw -ErrorAction Stop | ConvertFrom-Json
      if ($null -ne $existingConfig.listen_port) {
        $text = [string]$existingConfig.listen_port
        if ($text -match '^\d+$' -and [int]$text -ge 1 -and [int]$text -le 65535) { $existingListenPort = [int]$text }
      }
      if ($null -ne $existingConfig.mcp_listen_port) {
        $text = [string]$existingConfig.mcp_listen_port
        if ($text -match '^\d+$' -and [int]$text -ge 1 -and [int]$text -le 65535 -and [int]$text -ne $existingListenPort) { $existingMcpPort = [int]$text }
      }
    } catch {}
  }
  $oldPortValue = Get-EnvValue $oldEnv 'CONNECTOR_PORT'
  if ($existingListenPort -eq 0 -and $oldPortValue -match '^\d+$' -and [int]$oldPortValue -ge 1 -and [int]$oldPortValue -le 65535) { $existingListenPort = [int]$oldPortValue }
  if ($existingListenPort -eq 0) { $existingListenPort = [int]$DefaultPort }
  $oldMcpValue = Get-EnvValue $oldEnv 'MCP_PORT'
  if ($hasExisting -and $existingMcpPort -eq 0 -and $oldMcpValue -match '^\d+$' -and [int]$oldMcpValue -ge 1 -and [int]$oldMcpValue -le 65535 -and [int]$oldMcpValue -ne $existingListenPort) { $existingMcpPort = [int]$oldMcpValue }
  if ($hasExisting -and $existingMcpPort -eq 0 -and $existingListenPort -lt 65535) { $existingMcpPort = $existingListenPort + 1 }

  $port = $existingListenPort
  $requestedListen = ''
  if (-not [string]::IsNullOrWhiteSpace($ListenPort)) { $requestedListen = ([string]$ListenPort).Trim() }
  if ($requestedListen.Length -gt 0) {
    if ($requestedListen -notmatch '^\d+$' -or [int]$requestedListen -lt 1 -or [int]$requestedListen -gt 65535) { Fail-Usage ("连接器 HTTPS 端口非法：" + $requestedListen) '请使用 1..65535 的整数端口（默认 9045）。' }
    if ($hasExisting -and ([int]$requestedListen -ne $existingListenPort) -and (-not $Reconfigure)) {
      Fail-Usage "变更连接器 HTTPS 端口需要同时重新运行 setup：请追加 -Reconfigure。" ("示例：-ListenPort " + $requestedListen + " -Reconfigure")
    }
    $port = [int]$requestedListen
  } elseif ($interactive) {
    $attempts = 0
    while ($true) {
      $attempts += 1
      if ($attempts -gt 5) { Fail-Usage '未提供可用的连接器 HTTPS 端口。' '请重新运行安装器并使用 -ListenPort 指定 1..65535 的可用端口。' }
      $answer = Read-Host ("连接器 HTTPS 端口 [" + $port + "]")
      $candidate = ([string]$answer).Trim()
      if ([string]::IsNullOrEmpty($candidate)) { $candidate = [string]$port }
      if ($candidate -notmatch '^\d+$' -or [int]$candidate -lt 1 -or [int]$candidate -gt 65535) { Write-Host ("连接器 HTTPS 端口非法：" + $candidate + "（需要 1..65535 的整数），请重试。"); continue }
      if ($hasExisting -and ([int]$candidate -ne $existingListenPort) -and (-not $Reconfigure)) { Write-Host '变更连接器 HTTPS 端口需要 -Reconfigure 重新运行 setup；请直接回车沿用已有端口或加 -Reconfigure。'; continue }
      if (-not (Test-PortAvailable ([int]$candidate))) { Write-Host ("连接器 HTTPS 端口 " + $candidate + " 已被占用，请重试或先停止占用进程。"); continue }
      $port = [int]$candidate
      break
    }
  }

  $mcpDefault = $existingMcpPort
  if ($mcpDefault -eq 0) {
    if ($port -ge 65535) { Fail-Usage '无法推导 MCP 端口：连接器端口为 65535 时 +1 超出范围。' '请使用 -McpPort 指定 1..65535 且不同于连接器端口的 MCP 端口。' }
    $mcpDefault = $port + 1
  }
  $mcpPort = $mcpDefault
  $requestedMcp = ''
  if (-not [string]::IsNullOrWhiteSpace($McpPort)) { $requestedMcp = ([string]$McpPort).Trim() }
  elseif (-not [string]::IsNullOrWhiteSpace([string]$env:CONNECTOR_MCP_PORT)) { $requestedMcp = ([string]$env:CONNECTOR_MCP_PORT).Trim() }
  if ($requestedMcp.Length -gt 0) {
    if ($requestedMcp -notmatch '^\d+$' -or [int]$requestedMcp -lt 1 -or [int]$requestedMcp -gt 65535) { Fail-Usage ("MCP 端口非法：" + $requestedMcp) '请使用 1..65535 的整数端口（默认连接器端口 + 1）。' }
    if ([int]$requestedMcp -eq $port) { Fail-Usage ("MCP 端口不能与连接器端口相同：" + $requestedMcp) '请使用 -McpPort 指定不同端口。' }
    if ($hasExisting -and $existingMcpPort -gt 0 -and ([int]$requestedMcp -ne $existingMcpPort) -and (-not $Reconfigure)) {
      Fail-Usage "变更 MCP 端口需要同时重新运行 setup：请追加 -Reconfigure。" ("示例：-McpPort " + $requestedMcp + " -Reconfigure")
    }
    $mcpPort = [int]$requestedMcp
  } elseif ($interactive) {
    $attempts = 0
    while ($true) {
      $attempts += 1
      if ($attempts -gt 5) { Fail-Usage '未提供可用的 MCP 端口。' '请重新运行安装器并使用 -McpPort 指定 1..65535 的可用端口。' }
      $answer = Read-Host ("本地 MCP HTTP 回环端口（仅 127.0.0.1，需与连接器端口不同） [" + $mcpDefault + "]")
      $candidate = ([string]$answer).Trim()
      if ([string]::IsNullOrEmpty($candidate)) { $candidate = [string]$mcpDefault }
      if ($candidate -notmatch '^\d+$' -or [int]$candidate -lt 1 -or [int]$candidate -gt 65535) { Write-Host ("MCP 端口非法：" + $candidate + "（需要 1..65535 的整数），请重试。"); continue }
      if ([int]$candidate -eq $port) { Write-Host ("MCP 端口不能与连接器端口相同（" + $port + "），请重试。"); continue }
      if ($hasExisting -and $existingMcpPort -gt 0 -and ([int]$candidate -ne $existingMcpPort) -and (-not $Reconfigure)) { Write-Host '变更 MCP 端口需要 -Reconfigure 重新运行 setup；请直接回车沿用已有端口或加 -Reconfigure。'; continue }
      if (-not (Test-PortAvailable ([int]$candidate))) { Write-Host ("MCP 端口 " + $candidate + " 已被占用，请重试或先停止占用进程。"); continue }
      $mcpPort = [int]$candidate
      break
    }
  } else {
    $mcpPort = $mcpDefault
  }
  if ($mcpPort -eq $port) { Fail-Usage ("MCP 端口不能与连接器端口相同：" + $mcpPort) '请使用 -McpPort 指定不同端口。' }
  if ($hasExisting) {
    $portWait = (Get-Date).AddSeconds(8)
    while ((Get-Date) -lt $portWait -and ((-not (Test-PortAvailable $port)) -or (-not (Test-PortAvailable $mcpPort)))) { Start-Sleep -Milliseconds 300 }
  }
  if (-not (Test-PortAvailable $port)) { Fail-Usage ("连接器 HTTPS 端口 " + $port + " 已被占用。") '请停止占用该端口的进程，或使用 -ListenPort 选择其他端口。' }
  if (-not (Test-PortAvailable $mcpPort)) { Fail-Usage ("MCP 端口 " + $mcpPort + " 已被占用。") '请停止占用该端口的进程，或使用 -McpPort 选择其他端口。' }

  $now = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
  $installedAt = $oldInstalledAt
  if ([string]::IsNullOrWhiteSpace($installedAt)) { $installedAt = $now }
  $nonInteractive = $NoPrompt -or (-not $interactive)

  # 8. 初步安装状态（供 bootstrap setup 同步 MCP 端口、ca trust 写入 CA_TRUST_*）。
  $preliminary = @(
    'INSTALL_FORMAT=1',
    'INSTALL_KIND=windows',
    ('INSTALL_DIR=' + $InstallDir),
    ('APP_DIR=' + $AppDir),
    ('DATA_DIR=' + $DataDir),
    ('CONNECTOR_DATA_DIR=' + $DataDir),
    ('CONNECTOR_PORT=' + $port),
    ('MCP_PORT=' + $mcpPort),
    ('CONTROL_ENTRY=' + $ControlCmd),
    ('SOURCE_VERSION=' + $releaseVersion),
    ('SOURCE_APP_VERSION=' + $appVersion),
    ('SOURCE_COMMIT=' + $commit),
    ('INSTALLED_AT=' + $installedAt),
    ('UPDATED_AT=' + $now)
  )
  if ($oldGlobalCli.Length -gt 0) { $preliminary += ('GLOBAL_CLI_PATH=' + $oldGlobalCli) }
  Write-Utf8Atomic -Path $StateFile -Content ((($preliminary -join "`r`n") + "`r`n")) -WithBom $true

  # 9. 首次安装/重配：bootstrap setup（--no-install-system-ca，宿主信任随后处理）。
  $needSetup = $Reconfigure -or (-not (Test-Path -LiteralPath $ConfigPath -PathType Leaf))
  if ($needSetup) {
    $setupArgList = @('setup', '--install-dir', $DataDir, '--listen-port', [string]$port, '--mcp-port', [string]$mcpPort, '--no-install-system-ca')
    $hasNonInteractive = $false
    foreach ($arg in @($SetupArgs)) { if ([string]$arg -eq '--non-interactive') { $hasNonInteractive = $true } }
    if ($nonInteractive -and (-not $hasNonInteractive)) { $setupArgList = @('setup', '--non-interactive', '--install-dir', $DataDir, '--listen-port', [string]$port, '--mcp-port', [string]$mcpPort, '--no-install-system-ca') }
    $setupArgList += @($SetupArgs)
    $env:FEEDSTOCK_CONNECTOR_BOOTSTRAP = '1'
    $setupExit = 1
    try {
      & $exe @setupArgList
      $setupExit = $LASTEXITCODE
      if ($null -eq $setupExit) { $setupExit = 1 }
    } finally {
      Remove-Item Env:FEEDSTOCK_CONNECTOR_BOOTSTRAP -ErrorAction SilentlyContinue
    }
    if ($setupExit -ne 0) {
      Write-ErrorLine ("错误：连接器 setup 失败（退出码 " + $setupExit + "）。安装文件已写入，但配置未完成。")
      Write-ErrorLine "下一步：按上方提示修正后重新运行安装器（缺少 connector.json 时会重新运行 setup）。"
      exit $setupExit
    }
    # setup 后回读 connector.json 校准实际端口。
    if (Test-Path -LiteralPath $ConfigPath -PathType Leaf) {
      try {
        $written = Get-Content -LiteralPath $ConfigPath -Raw -ErrorAction Stop | ConvertFrom-Json
        if ($null -ne $written.listen_port) {
          $text = [string]$written.listen_port
          if ($text -match '^\d+$' -and [int]$text -ge 1 -and [int]$text -le 65535) { $port = [int]$text }
        }
        if ($null -ne $written.mcp_listen_port) {
          $text = [string]$written.mcp_listen_port
          if ($text -match '^\d+$' -and [int]$text -ge 1 -and [int]$text -le 65535 -and [int]$text -ne $port) { $mcpPort = [int]$text }
        }
      } catch {}
    }
    if ($mcpPort -eq $port) { throw ("setup 后 connector.json 的 mcp_listen_port 与 listen_port 相同（" + $port + "）；请使用 -McpPort 指定不同端口后重试。") }
  } else {
    Write-Host ('  复用已有配置（' + $ConfigPath + '），跳过 setup。')
  }

  # 10. 宿主侧系统信任（失败/拒绝/无权限不改变安装结果）。
  $trust = Invoke-HostSystemTrust -InstallDir $InstallDir -DataDir $DataDir -Mode $trustMode -NonInteractive $nonInteractive
  if ($trust.State -eq 'trusted' -or $trust.State -eq 'installed') { Write-Host ('系统信任: ' + $trust.Summary) }
  else { Write-Host ('提示：系统信任: ' + $trust.Summary) -ForegroundColor Yellow }

  # 11. 安装全局 CLI（.cmd/.ps1/helper exe/agent CLI）+ 清理旧版 agent 工具 + 记录 + PATH。
  $cliCmdPath = Join-Path $resolvedCliDir $GlobalCliCmdName
  $cliHelperPath = Join-Path $resolvedCliDir $GlobalCliHelperName
  $cliBinaryPath = Join-Path $resolvedCliDir $GlobalCliBinaryName
  $agentPath = Join-Path $resolvedCliDir $AgentName
  Write-Utf8Atomic -Path $cliCmdPath -Content $cliCmdSource -WithBom $false
  Write-Utf8Atomic -Path $cliHelperPath -Content $cliPs1Source -WithBom $true
  Copy-FileAtomic -Source (Join-Path $PackageDir 'bin\feedstock-connector.exe') -Destination $cliBinaryPath
  Copy-FileAtomic -Source (Join-Path $PackageDir 'bin\feedstock-connector-agent.exe') -Destination $agentPath
  Remove-LegacyCliTools -CliDir $resolvedCliDir
  if ((Get-TargetState -Path $cliCmdPath -Kind 'marker') -ne 'managed') { throw "全局 CLI 主文件写入后缺少所有权 marker：$cliCmdPath" }
  if ((Get-TargetState -Path $cliHelperPath -Kind 'marker') -ne 'managed') { throw "全局 CLI 辅助脚本写入后缺少所有权 marker：$cliHelperPath" }
  $pathResult = Add-CliDirToUserPath -CliDir $resolvedCliDir
  $pathAdded = [bool]$pathResult.Added
  $pathError = [string]$pathResult.Error
  if ($oldPathAdded -and (Test-SamePath $oldCliDirValue $resolvedCliDir)) { $pathAdded = $true }
  if ($pathError.Length -gt 0) {
    Write-Host ('警告：无法自动写入用户 PATH：' + $pathError) -ForegroundColor Yellow
    Write-Host ('      请手动把目录加入用户环境变量 Path：' + $resolvedCliDir)
  }
  $pathAddedFlag = '0'
  if ($pathAdded) { $pathAddedFlag = '1' }
  $reopenNeeded = -not (Test-PathListContainsDir ([string]$env:PATH) $resolvedCliDir)

  # 12. 快捷方式、卸载注册项与自启动。
  $powershell = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
  $trayArgs = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-WindowStyle', 'Hidden', '-File', $TrayScript, '-InstallDir', $InstallDir)
  $trayArgsText = '-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "' + $TrayScript + '" -InstallDir "' + $InstallDir + '"'
  $programs = [Environment]::GetFolderPath('Programs')
  if ($programs) {
    New-Item -ItemType Directory -Force -Path $programs | Out-Null
    New-Shortcut -Path (Join-Path $programs 'feedstock-connector-tray.lnk') -Target $powershell -Arguments $trayArgsText -WorkingDirectory $InstallDir -Description 'feedstock connector tray' -IconLocation (Join-Path $AppDir 'feedstock-connector.ico')
    $uninstallArgsText = '-NoProfile -ExecutionPolicy Bypass -File "' + $UninstallScript + '" -InstallDir "' + $InstallDir + '"'
    New-Shortcut -Path (Join-Path $programs 'Uninstall feedstock connector.lnk') -Target $powershell -Arguments $uninstallArgsText -WorkingDirectory $InstallDir -Description 'Uninstall feedstock connector'
  }
  $startup = [Environment]::GetFolderPath('Startup')
  if ($AutoStart -and $startup) {
    New-Item -ItemType Directory -Force -Path $startup | Out-Null
    New-Shortcut -Path (Join-Path $startup 'feedstock-connector-tray.lnk') -Target $powershell -Arguments $trayArgsText -WorkingDirectory $InstallDir -Description 'feedstock connector tray (autostart)' -IconLocation (Join-Path $AppDir 'feedstock-connector.ico')
  } elseif ($NoAutoStart -and $startup) {
    $startupShortcut = Join-Path $startup 'feedstock-connector-tray.lnk'
    if (Test-Path -LiteralPath $startupShortcut) {
      if (Test-ShortcutBelongsToInstall -Path $startupShortcut -TrayScript $TrayScript -UninstallScript $UninstallScript -InstallDir $InstallDir) {
        Remove-Item -LiteralPath $startupShortcut -Force -ErrorAction SilentlyContinue
      } else {
        Write-Host ('保留非本安装的启动快捷方式：' + $startupShortcut) -ForegroundColor Yellow
      }
    }
  }
  $uninstallKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\feedstock-connector'
  $uninstallCommand = 'powershell.exe -NoProfile -ExecutionPolicy Bypass -File "' + $UninstallScript + '" -InstallDir "' + $InstallDir + '"'
  New-Item -Path $uninstallKey -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name DisplayName -Value 'feedstock connector' -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name DisplayVersion -Value $releaseVersion -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name Publisher -Value 'feedstock' -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name InstallLocation -Value $InstallDir -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name UninstallString -Value $uninstallCommand -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name QuietUninstallString -Value ($uninstallCommand + ' -Yes') -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name NoModify -Value 1 -PropertyType DWord -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name NoRepair -Value 1 -PropertyType DWord -Force | Out-Null

  # 13. 写入最终安装状态、安装摘要与当前实例指针。
  $postTrust = Read-EnvMap $StateFile
  $trustStateOut = [string]$trust.State
  $trustStoreOut = [string]$trust.Store
  if ($trustStateOut.Length -eq 0) { $trustStateOut = 'not_installed' }
  $stateLines = @(
    'INSTALL_FORMAT=1',
    'INSTALL_KIND=windows',
    ('INSTALL_DIR=' + $InstallDir),
    ('APP_DIR=' + $AppDir),
    ('DATA_DIR=' + $DataDir),
    ('CONNECTOR_DATA_DIR=' + $DataDir),
    ('CONNECTOR_PORT=' + $port),
    ('MCP_PORT=' + $mcpPort),
    ('CONTROL_ENTRY=' + $ControlCmd),
    ('SOURCE_VERSION=' + $releaseVersion),
    ('SOURCE_APP_VERSION=' + $appVersion),
    ('SOURCE_COMMIT=' + $commit),
    ('INSTALLED_AT=' + $installedAt),
    ('UPDATED_AT=' + $now),
    ('GLOBAL_CLI_PATH=' + $cliCmdPath),
    ('GLOBAL_CLI_HELPER=' + $cliHelperPath),
    ('GLOBAL_CLI_BINARY=' + $cliBinaryPath),
    ('CLI_DIR=' + $resolvedCliDir),
    ('PATH_ENTRY_ADDED=' + $pathAddedFlag),
    ('CA_TRUST_STATE=' + $trustStateOut),
    ('CA_TRUST_STORE=' + $trustStoreOut)
  )
  Write-Utf8Atomic -Path $StateFile -Content ((($stateLines -join "`r`n") + "`r`n")) -WithBom $true

  $pointerPaths = Get-PointerPaths
  $pointerDisplay = $pointerPaths.File
  $infoLines = @(
    'feedstock 连接器（Windows）',
    ('安装目录:     ' + $InstallDir),
    ('数据目录:     ' + $DataDir),
    ('实例控制入口: ' + $ControlCmd),
    ('MCP 地址:     http://127.0.0.1:' + $mcpPort + '/mcp（HTTP 回环，仅 127.0.0.1；无需 CA）'),
    ('系统信任:     ' + $trust.Summary),
    ('全局 CLI:     ' + $cliCmdPath),
    ('当前实例指针: ' + $pointerDisplay),
    ('托盘程序:     ' + $TrayScript),
    '卸载命令:     feedstock-connector uninstall（或 uninstall-connector-windows.cmd -PurgeData -Yes）',
    '卸载参数:     交互模式会询问是否清除数据（默认保留）；-PurgeData 配合 -Yes 非交互删除；-Yes 跳过交互确认',
    '常用命令:     feedstock-connector status / start / stop / restart / logs / setup / mcp config / ca',
    ('agent CLI:    feedstock-connector-agent --work-root ' + $DataDir + ' guide | validate | ingest | download'),
    ('版本:         ' + $releaseVersion),
    ('应用版本:     ' + $appVersion),
    ('Commit:       ' + $commit),
    '托盘启动:     开始菜单快捷方式或 app\feedstock-connector-tray.cmd（用户启动）',
    '自动启动:     可选：安装时传 -AutoStart，或托盘菜单 "随 Windows 启动/Start with Windows"'
  )
  Write-Utf8Atomic -Path (Join-Path $InstallDir 'install-info.txt') -Content ((($infoLines -join "`r`n") + "`r`n")) -WithBom $true
  Write-Pointer -TargetDir $InstallDir

  # 14. 启动托盘并等待连接器就绪（-Start 或升级前托盘在运行）。
  $trayNotice = '未启动'
  if ($Start -or $trayWasRunning) {
    try { Start-Process -FilePath $powershell -ArgumentList $trayArgsText -WindowStyle Hidden -WorkingDirectory $InstallDir | Out-Null } catch {}
    $deadline = (Get-Date).AddSeconds(25)
    $ready = $false
    while ((Get-Date) -lt $deadline) {
      Start-Sleep -Milliseconds 400
      if (Test-ConnectorPidOwned -InstallDir $InstallDir -ConfigPath $ConfigPath) { $ready = $true; break }
    }
    if ($Start) { $trayNotice = '已启动' } else { $trayNotice = '已恢复运行' }
    if (-not $ready) {
      Write-Host '提示：未在 25 秒内检测到连接器就绪；请查看日志（feedstock-connector logs --lines 100）。' -ForegroundColor Yellow
    }
  }

  Write-Host 'feedstock 连接器安装完成。'
  Write-Host ('  版本:         ' + $releaseVersion)
  Write-Host ('  应用版本:     ' + $appVersion)
  Write-Host ('  Commit:       ' + $commit)
  Write-Host ('  安装目录:     ' + $InstallDir)
  Write-Host ('  数据目录:     ' + $DataDir)
  Write-Host ('  MCP 地址:     http://127.0.0.1:' + $mcpPort + '/mcp（HTTP 回环，仅 127.0.0.1）')
  Write-Host ('  系统信任:     ' + $trust.Summary)
  Write-Host ('  实例控制入口: ' + $ControlCmd)
  Write-Host ('  全局 CLI:     ' + $cliCmdPath)
  if ($pathError.Length -gt 0) {
    Write-Host ('  请手动将目录加入用户 PATH：' + $resolvedCliDir)
  } elseif ($reopenNeeded) {
    Write-Host '  请重新打开终端，使 feedstock-connector 命令进入 PATH。'
  }
  if ($needSetup) { Write-Host '  Setup:        已完成' } else { Write-Host '  Setup:        保留现有配置' }
  Write-Host ('  托盘:         ' + $trayNotice)
  Write-Host '  下一步:       feedstock-connector status'
  Write-Host ('  agent CLI:    feedstock-connector-agent --work-root ' + $DataDir + ' guide')
  Write-Host '  卸载:         feedstock-connector uninstall（交互模式询问是否清除数据，默认保留 data\）'

  if ((-not $NoPrompt) -and $interactive) {
    $offerStart = -not ($Start -or $trayWasRunning)
    $message = "feedstock 连接器安装/更新完成。`n`n版本：" + $releaseVersion + "`n安装目录：" + $InstallDir + "`nMCP 地址：http://127.0.0.1:" + $mcpPort + "/mcp`n托盘：" + $trayNotice
    if ($offerStart) { $message += "`n`n可点击“立即启动”在后台启动托盘应用。" } else { $message += "`n`n可在托盘菜单中查看状态、复制 MCP 服务器信息或退出。" }
    $wantStart = Show-CompleteDialog -Message $message -OfferStart $offerStart
    if ($wantStart) {
      try {
        Start-Process -FilePath $powershell -ArgumentList $trayArgsText -WindowStyle Hidden -WorkingDirectory $InstallDir | Out-Null
        Start-Sleep -Milliseconds 700
      } catch {}
    }
  }
  exit 0
} catch {
  $errorMessage = $_.Exception.Message
  Write-Host ('错误：' + $errorMessage) -ForegroundColor Red
  Write-Host '下一步：请根据上面的提示修正后重新运行 install-connector-windows.cmd。'
  if ((-not $NoPrompt) -and (Test-Interactive)) {
    try {
      Add-Type -AssemblyName System.Windows.Forms -ErrorAction Stop
      $message = "feedstock 连接器安装/更新失败。`n`n" + $errorMessage + "`n`n请根据控制台提示修正后重新运行 install-connector-windows.cmd。"
      [void][System.Windows.Forms.MessageBox]::Show($message, 'feedstock 连接器', [System.Windows.Forms.MessageBoxButtons]::OK, [System.Windows.Forms.MessageBoxIcon]::Error)
    } catch {}
  }
  exit 1
}

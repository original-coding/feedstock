# feedstock 连接器 Windows 安装/更新脚本（当前用户安装，无需管理员权限）。
# 默认安装到 %LOCALAPPDATA%\feedstock-connector；升级时保留 data\。
# 连接器 HTTPS 默认端口 9045；本地 MCP 另监听 127.0.0.1:<MCP_PORT>（默认连接器端口 + 1，即 9046），
# 可用 -ListenPort 覆盖 HTTPS 端口（默认沿用已有配置/9045），-McpPort 或环境变量 CONNECTOR_MCP_PORT
# 覆盖 MCP 端口，写入 install.env 的 CONNECTOR_PORT / MCP_PORT；安装前预检两端口可用且不等。
# 安装实例控制入口 <InstallDir>\connector.cmd 与全局 CLI feedstock-connector.cmd（优先当前用户
# PATH 中可写目录，优先 %LOCALAPPDATA%\Microsoft\WindowsApps；否则回退 <InstallDir>\bin 并追加
# HKCU Path），更新当前实例指针 %LOCALAPPDATA%\feedstock-connector\current，并按需执行 setup。
# 部署 CA 系统信任默认处理：先检查 CurrentUser\Root/LocalMachine\Root（SHA-1 指纹）；已信任不提示；
# 未信任交互确认（默认是）或非交互尝试（普通用户 certutil -user 进当前用户根，管理员进本机根；不弹 UAC）；
# 失败/拒绝给出手工命令并继续完成安装。安装器调用 setup 时传 --no-install-system-ca，由宿主统一处理。
# 可用 -TrustSystemCa / -NoTrustSystemCa（或 CONNECTOR_INSTALL_TRUST_CA=1|0）显式安装/跳过。
# 编码：UTF-8（带 BOM）+ CRLF，供 Windows PowerShell 5.1 正确解析中文。
# 本脚本不安装 Agent SKILL；升级时会清理旧 <InstallDir>\skills 与 <InstallDir>\data\skills。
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
$VersionPlaceholder = '@FEEDSTOCK_CONNECTOR_VERSION@'
$DefaultPort = '9045'
$GlobalCliCmdName = 'feedstock-connector.cmd'
$GlobalCliHelperName = 'feedstock-connector-cli.ps1'
$AgentDownloadName = 'feedstock-connector-download.exe'
$AgentIngestName = 'feedstock-connector-ingest.exe'

function Test-Interactive {
  try { return (-not [Console]::IsInputRedirected) } catch { return $false }
}

function Show-InstallCompleteDialog {
  param([string]$Message, [bool]$OfferStart, [string]$IconPath = '')
  try {
    Add-Type -AssemblyName System.Windows.Forms -ErrorAction Stop
    Add-Type -AssemblyName System.Drawing -ErrorAction Stop
    $form = New-Object System.Windows.Forms.Form
    $form.Text = 'feedstock 连接器'
    $form.StartPosition = [System.Windows.Forms.FormStartPosition]::CenterScreen
    $form.FormBorderStyle = [System.Windows.Forms.FormBorderStyle]::FixedDialog
    $form.MaximizeBox = $false
    $form.MinimizeBox = $false
    $form.ShowInTaskbar = $false
    $form.TopMost = $true
    $form.AutoScaleMode = [System.Windows.Forms.AutoScaleMode]::Font
    $form.ClientSize = New-Object System.Drawing.Size(560, 250)
    if ($IconPath -and (Test-Path -LiteralPath $IconPath)) {
      try { $form.Icon = New-Object System.Drawing.Icon($IconPath) } catch {}
    }

    $iconBox = New-Object System.Windows.Forms.PictureBox
    $iconBox.Location = New-Object System.Drawing.Point(20, 23)
    $iconBox.Size = New-Object System.Drawing.Size(32, 32)
    $iconBox.Image = [System.Drawing.SystemIcons]::Information.ToBitmap()
    $iconBox.SizeMode = [System.Windows.Forms.PictureBoxSizeMode]::CenterImage
    [void]$form.Controls.Add($iconBox)

    $label = New-Object System.Windows.Forms.Label
    $label.Text = $Message
    $label.Location = New-Object System.Drawing.Point(64, 20)
    $label.Size = New-Object System.Drawing.Size(476, 170)
    $label.AutoSize = $false
    $label.UseMnemonic = $false
    [void]$form.Controls.Add($label)

    $close = New-Object System.Windows.Forms.Button
    $close.Text = if ($OfferStart) { '关闭' } else { '确定' }
    $close.Size = New-Object System.Drawing.Size(96, 30)
    $close.Location = New-Object System.Drawing.Point(440, 200)
    [void]$form.Controls.Add($close)
    $form.CancelButton = $close

    if ($OfferStart) {
      $start = New-Object System.Windows.Forms.Button
      $start.Text = '立即启动'
      $start.Size = New-Object System.Drawing.Size(96, 30)
      $start.Location = New-Object System.Drawing.Point(330, 200)
      $start.DialogResult = [System.Windows.Forms.DialogResult]::Yes
      [void]$form.Controls.Add($start)
      $form.AcceptButton = $start
      $close.DialogResult = [System.Windows.Forms.DialogResult]::No
    } else {
      $close.DialogResult = [System.Windows.Forms.DialogResult]::OK
      $form.AcceptButton = $close
    }

    $result = $form.ShowDialog()
    $form.Dispose()
    return ($OfferStart -and ($result -eq [System.Windows.Forms.DialogResult]::Yes))
  } catch {
    try {
      [void][System.Windows.Forms.MessageBox]::Show($Message, 'feedstock 连接器', [System.Windows.Forms.MessageBoxButtons]::OK, [System.Windows.Forms.MessageBoxIcon]::Information)
    } catch {}
    return $false
  }
}

function Test-PortAvailable {
  param([int]$Port)
  if ($Port -lt 1 -or $Port -gt 65535) { return $false }
  try {
    $listeners = @(Get-NetTCPConnection -State Listen -LocalPort $Port -ErrorAction Stop)
    if ($listeners.Count -gt 0) { return $false }
  } catch {
  }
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

function Test-IsAdministrator {
  try {
    $identity = [System.Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object System.Security.Principal.WindowsPrincipal($identity)
    return $principal.IsInRole([System.Security.Principal.WindowsBuiltInRole]::Administrator)
  } catch {
    return $false
  }
}

function Get-FirstPemCertificate {
  param([string]$Path)
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return $null }
  try {
    $text = [System.IO.File]::ReadAllText($Path)
    $pemBegin = '-----BEGIN ' + 'CERTIFICATE-----'
    $pemEnd = '-----END ' + 'CERTIFICATE-----'
    $match = [regex]::Match($text, [regex]::Escape($pemBegin) + '\s*([A-Za-z0-9+/=\r\n]+?)\s*' + [regex]::Escape($pemEnd))
    if (-not $match.Success) { return $null }
    $b64 = ($match.Groups[1].Value -replace '\s', '')
    $bytes = [Convert]::FromBase64String($b64)
    return (New-Object System.Security.Cryptography.X509Certificates.X509Certificate2 -ArgumentList (,$bytes))
  } catch {
    return $null
  }
}

function Test-CertificateInStore {
  param([string]$Thumbprint, [string]$Location)
  $store = $null
  try {
    $loc = [System.Security.Cryptography.X509Certificates.StoreLocation]::CurrentUser
    if ($Location -eq 'LocalMachine') { $loc = [System.Security.Cryptography.X509Certificates.StoreLocation]::LocalMachine }
    $store = New-Object System.Security.Cryptography.X509Certificates.X509Store('Root', $loc)
    $store.Open([System.Security.Cryptography.X509Certificates.OpenFlags]::ReadOnly)
    foreach ($cert in $store.Certificates) {
      if ($null -ne $cert.Thumbprint -and $cert.Thumbprint.ToUpperInvariant() -eq $Thumbprint) { return $true }
    }
    return $false
  } catch {
    return $false
  } finally {
    if ($null -ne $store) { try { $store.Close() } catch {} }
  }
}

function Get-WindowsSystemTrustState {
  param([string]$CaFile)
  $elevated = Test-IsAdministrator
  $manual = if ($elevated) { 'certutil -addstore Root "' + $CaFile + '"' } else { 'certutil -user -addstore Root "' + $CaFile + '"' }
  $result = @{ Trusted = $false; Store = ''; Manual = $manual; Detail = '' }
  if (-not (Test-Path -LiteralPath $CaFile -PathType Leaf)) {
    $result.Detail = 'CA 文件缺失'
    return $result
  }
  $cert = Get-FirstPemCertificate -Path $CaFile
  if ($null -eq $cert) {
    $result.Detail = 'CA 文件无效（无法解析证书）'
    return $result
  }
  $thumb = $cert.Thumbprint.ToUpperInvariant()
  if (Test-CertificateInStore -Thumbprint $thumb -Location 'CurrentUser') {
    $result.Trusted = $true
    $result.Store = 'CurrentUser\Root'
    return $result
  }
  if (Test-CertificateInStore -Thumbprint $thumb -Location 'LocalMachine') {
    $result.Trusted = $true
    $result.Store = 'LocalMachine\Root'
    return $result
  }
  $result.Detail = '部署 CA 不在 CurrentUser\Root 或 LocalMachine\Root 中'
  return $result
}

function Install-WindowsSystemTrust {
  param([string]$CaFile)
  $elevated = Test-IsAdministrator
  $manual = if ($elevated) { 'certutil -addstore Root "' + $CaFile + '"' } else { 'certutil -user -addstore Root "' + $CaFile + '"' }
  $certutilArgs = if ($elevated) { @('-addstore', 'Root', $CaFile) } else { @('-user', '-addstore', 'Root', $CaFile) }
  $rc = 1
  try {
    & certutil.exe @certutilArgs 2>&1 | Out-Null
    $rc = $LASTEXITCODE
    if ($null -eq $rc) { $rc = 1 }
  } catch {
    $rc = 1
  }
  if ($rc -ne 0) {
    return @{ Installed = $false; Store = ''; Message = ('安装到 Windows 受信任根证书存储失败（certutil 退出码 ' + $rc + '）；未安装'); Manual = $manual }
  }
  $after = Get-WindowsSystemTrustState -CaFile $CaFile
  if ($after.Trusted) {
    return @{ Installed = $true; Store = $after.Store; Message = ('部署 CA 已安装到 Windows 受信任根证书存储（' + $after.Store + '）'); Manual = '' }
  }
  return @{ Installed = $false; Store = ''; Message = '安装后复检未在 Windows 受信任根证书存储中找到该 CA；未安装'; Manual = $manual }
}

function Invoke-HostSystemTrust {
  param([string]$CaFile, [string]$Mode)
  $elevated = Test-IsAdministrator
  $manual = if ($elevated) { 'certutil -addstore Root "' + $CaFile + '"' } else { 'certutil -user -addstore Root "' + $CaFile + '"' }
  $targetStore = if ($elevated) { 'LocalMachine\Root' } else { 'CurrentUser\Root' }
  $state = @{
    Action = ''; State = 'not_installed'; Store = ''; Summary = ''; Manual = ''
  }
  if (-not (Test-Path -LiteralPath $CaFile -PathType Leaf)) {
    $state.Action = 'missing'
    $state.State = 'missing'
    $state.Summary = '未安装（系统信任模式或无本地 CA 文件，跳过自动检查与安装）'
    return $state
  }
  if ($Mode -eq 'no') {
    # 真正跳过检查：不查询证书存储；仅给出跳过说明、目标 store 与手工命令。
    $state.Action = 'skipped'
    $state.State = 'skipped'
    $state.Store = $targetStore
    $state.Summary = '已跳过（未检查系统信任；已通过 -NoTrustSystemCa / --no-trust-system-ca 跳过检查与安装；可手动导入 CA 或运行 feedstock-connector ca trust）'
    $state.Manual = $manual
    return $state
  }
  $check = Get-WindowsSystemTrustState -CaFile $CaFile
  if ([string]::IsNullOrEmpty($check.Manual)) { $check.Manual = $manual }
  if ($check.Trusted) {
    $state.Action = 'already_trusted'
    $state.State = 'trusted'
    $state.Store = $check.Store
    $state.Summary = '已信任（无需安装；' + $check.Store + '）'
    return $state
  }
  $state.Manual = $check.Manual
  $state.Store = $targetStore
  $doInstall = $true
  $declinedReason = '已选择不安装'
  if ($Mode -eq 'auto' -and (Test-Interactive)) {
    $readFailed = $false
    $answer = ''
    try {
      $answer = [string](Read-Host '系统信任：未检测到部署 CA 已受信任。是否尝试把部署 CA 安装到系统信任库？（默认是） [Y/n]')
    } catch {
      $readFailed = $true
    }
    if ($readFailed) {
      # EOF/读取失败不能按默认“是”安装；取消并如实报告。
      $doInstall = $false
      $declinedReason = '未读取到确认输入（EOF 或读取失败），已取消安装'
    } else {
      $answerText = $answer.Trim().ToLowerInvariant()
      if ($answerText -eq 'n' -or $answerText -eq 'no' -or $answerText -eq '否') { $doInstall = $false }
    }
  }
  if (-not $doInstall) {
    $state.Action = 'declined'
    $state.State = 'declined'
    $state.Summary = '未安装（' + $declinedReason + '；可手动导入 CA 或运行 feedstock-connector ca trust）'
    return $state
  }
  $install = Install-WindowsSystemTrust -CaFile $CaFile
  if ($install.Installed) {
    $state.Action = 'installed'
    $state.State = 'installed'
    $state.Store = $install.Store
    $state.Summary = '已安装（' + $install.Store + '）'
    $state.Manual = ''
  } else {
    $state.Action = 'failed'
    $state.State = 'not_installed'
    $state.Summary = '未安装（' + $install.Message + '）'
    if (-not [string]::IsNullOrEmpty($install.Manual)) { $state.Manual = $install.Manual }
  }
  return $state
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

# 读取 HKCU\Environment\Path 的原始值（不展开 %VAR%）与值类型，写入时保留 REG_EXPAND_SZ/REG_SZ。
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
    if ($entry.Length -ge 2 -and $entry.StartsWith('"') -and $entry.EndsWith('"')) {
      $entry = $entry.Substring(1, $entry.Length - 2)
    }
    if ($entry.Length -eq 0) { continue }
    try { $entry = [Environment]::ExpandEnvironmentVariables($entry) } catch { continue }
    if ($entry.Length -eq 0) { continue }
    try { $norm = Normalize-WinPath $entry } catch { continue }
    if ([string]::Equals($norm, $target, [System.StringComparison]::OrdinalIgnoreCase)) { return $true }
  }
  return $false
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
    try {
      if (Test-Path -LiteralPath $probe) { [System.IO.File]::Delete($probe) }
    } catch {
    }
    return $false
  }
}

function Get-CliCandidateDirs {
  $result = @()
  $seen = @()
  $userPath = ''
  try { $userPath = [string](Get-UserPathRaw).Value } catch { $userPath = '' }
  $windowsApps = ''
  if (-not [string]::IsNullOrEmpty($env:LOCALAPPDATA)) {
    $windowsApps = Join-Path $env:LOCALAPPDATA 'Microsoft\WindowsApps'
  }
  if ($windowsApps.Length -gt 0 -and (Test-Path -LiteralPath $windowsApps -PathType Container) -and (Test-PathListContainsDir $userPath $windowsApps)) {
    if ($seen -notcontains $windowsApps) { $seen += $windowsApps; $result += $windowsApps }
  }
  foreach ($part in ($userPath -split ';')) {
    $entry = ([string]$part).Trim()
    if ($entry.Length -ge 2 -and $entry.StartsWith('"') -and $entry.EndsWith('"')) {
      $entry = $entry.Substring(1, $entry.Length - 2)
    }
    if ($entry.Length -eq 0) { continue }
    try { $entry = [Environment]::ExpandEnvironmentVariables($entry) } catch { continue }
    if ($entry.Length -eq 0) { continue }
    try { $norm = Normalize-WinPath $entry } catch { continue }
    if ($norm.Length -eq 0) { continue }
    if ($seen -notcontains $norm) { $seen += $norm; $result += $norm }
  }
  return $result
}

function Select-CliDir {
  param([string]$Requested, [string]$InstallDir, [string]$LegacyDir = '')
  if (-not [string]::IsNullOrWhiteSpace($Requested)) {
    $dir = Normalize-WinPath $Requested
    if ($dir.Length -eq 0) { throw "无效的 -CliDir：$Requested" }
    if (Test-IsReparsePoint $dir) { throw "CLI 目标目录是符号链接（重解析点），已拒绝：$dir。请传入真实目录。" }
    $item = Get-ItemIfExists $dir
    if ($null -ne $item -and (-not $item.PSIsContainer)) { throw "CLI 目标路径已存在且不是目录：$dir。请传入目录。" }
    return @{ Dir = $dir; Source = 'explicit' }
  }
  # 升级且未显式指定 -CliDir：旧 install.env 记录的 CLI 位置存在且为本项目 marker CLI 时沿用，
  # 避免升级后把 CLI 装到默认位置、留下旧的 marker CLI/PATH 项。
  if (-not [string]::IsNullOrWhiteSpace($LegacyDir)) {
    return @{ Dir = $LegacyDir; Source = 'legacy' }
  }
  foreach ($candidate in @(Get-CliCandidateDirs)) {
    if ([string]::IsNullOrWhiteSpace($candidate)) { continue }
    if (Test-IsReparsePoint $candidate) { continue }
    if (-not (Test-Path -LiteralPath $candidate -PathType Container)) { continue }
    if (Test-DirectoryWritable $candidate) { return @{ Dir = $candidate; Source = 'path' } }
  }
  $fallback = Join-Path $InstallDir 'bin'
  if (Test-IsReparsePoint $fallback) { throw "回退 CLI 目录是符号链接（重解析点），已拒绝：$fallback。请改用 -CliDir <目录> 指定真实目录。" }
  $item = Get-ItemIfExists $fallback
  if ($null -ne $item -and (-not $item.PSIsContainer)) { throw "回退 CLI 路径已存在且不是目录：$fallback。请改用 -CliDir <目录>。" }
  return @{ Dir = $fallback; Source = 'fallback' }
}

function Get-ConflictState {
  param([string]$Path)
  $item = Get-ItemIfExists $Path
  if ($null -eq $item) { return 'missing' }
  if ($item.PSIsContainer) { return 'directory' }
  if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { return 'reparse' }
  try {
    $text = [System.IO.File]::ReadAllText($Path, [System.Text.Encoding]::UTF8)
  } catch {
    return 'unreadable'
  }
  if ($text.IndexOf($CliMarker, [System.StringComparison]::Ordinal) -ge 0) { return 'managed' }
  return 'unknown'
}

function Get-LegacyCliDir {
  param([hashtable]$OldEnv)
  $candidates = @()
  $oldGlobalCli = Get-EnvValue -Map $OldEnv -Key 'GLOBAL_CLI_PATH'
  if ($oldGlobalCli.Length -gt 0) {
    try {
      $globalParent = Split-Path -Parent $oldGlobalCli
      if ($globalParent.Length -gt 0) { $candidates += $globalParent }
    } catch {
    }
  }
  $oldCliDir = Get-EnvValue -Map $OldEnv -Key 'CLI_DIR'
  if ($oldCliDir.Length -gt 0) { $candidates += $oldCliDir }
  $seen = @()
  foreach ($raw in $candidates) {
    if ([string]::IsNullOrWhiteSpace($raw)) { continue }
    $dir = ''
    try {
      $dir = Normalize-WinPath $raw
    } catch {
      continue
    }
    if ($dir.Length -eq 0) { continue }
    if ($seen -contains $dir) { continue }
    $seen += $dir
    if (Test-IsReparsePoint $dir) { continue }
    if (-not (Test-Path -LiteralPath $dir -PathType Container)) { continue }
    if (-not (Test-DirectoryWritable $dir)) { continue }
    $legacyCmd = Join-Path $dir $GlobalCliCmdName
    if ((Get-ConflictState $legacyCmd) -ne 'managed') { continue }
    return $dir
  }
  return ''
}

function Resolve-CliConflicts {
  param([string]$CmdPath, [string]$HelperPath, [bool]$AllowOverwrite)
  $targets = @($CmdPath, $HelperPath)
  $states = @{}
  foreach ($target in $targets) {
    $states[$target] = Get-ConflictState $target
    if ($states[$target] -eq 'directory') {
      throw "全局 CLI 目标同名路径是目录，无法安装（即使 -ForceCli 也不覆盖）：$target。请改用 -CliDir <目录> 指定其他目录。"
    }
  }
  $blocked = @()
  foreach ($target in $targets) {
    $state = [string]$states[$target]
    if ($state -eq 'missing' -or $state -eq 'managed') { continue }
    $blocked += $target
  }
  if ($blocked.Count -eq 0) { return }
  if ($AllowOverwrite) {
    foreach ($target in $blocked) {
      if (Test-IsReparsePoint $target) { [System.IO.File]::Delete($target) }
    }
    return
  }
  if (-not (Test-Interactive)) {
    throw ("全局 CLI 目标位置存在非本项目文件：" + ($blocked -join '；') + "。非交互安装不会覆盖未知文件；请改用 -CliDir <目录>，或确认后加 -ForceCli。")
  }
  $replace = Read-Confirm ("以下同名文件不是本项目生成的全局 CLI：" + ($blocked -join '；') + "。是否清空并替换？选择否则不改动")
  if (-not $replace) {
    throw ("已取消全局 CLI 安装：目标位置存在非本项目文件（" + ($blocked -join '；') + "）。请改用 -CliDir <目录>，或确认后加 -ForceCli。")
  }
  foreach ($target in $blocked) {
    if (Test-IsReparsePoint $target) { [System.IO.File]::Delete($target) }
  }
}

function Get-AgentToolState {
  param([string]$Path, [string]$ToolName)
  $item = Get-ItemIfExists $Path
  if ($null -eq $item) { return 'missing' }
  if ($item.PSIsContainer) { return 'directory' }
  if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) { return 'reparse' }
  try {
    $out = & $Path --version 2>$null
    if ($LASTEXITCODE -eq 0) {
      $lines = @($out)
      $first = ''
      if ($lines.Count -gt 0) { $first = ([string]$lines[0]).Trim() }
      if ($first.StartsWith($ToolName + ' ', [System.StringComparison]::Ordinal)) { return 'managed' }
    }
  } catch {
  }
  return 'unknown'
}

function Resolve-AgentToolConflicts {
  param([string[]]$ToolPaths, [string[]]$ToolNames, [bool]$AllowOverwrite)
  $blocked = @()
  for ($i = 0; $i -lt $ToolPaths.Count; $i++) {
    $state = Get-AgentToolState -Path $ToolPaths[$i] -ToolName $ToolNames[$i]
    if ($state -eq 'directory') {
      throw "agent 工具目标同名路径是目录，无法安装（即使 -ForceCli 也不覆盖）：$($ToolPaths[$i])。请改用 -CliDir <目录> 指定其他目录。"
    }
    if ($state -eq 'missing' -or $state -eq 'managed') { continue }
    $blocked += $ToolPaths[$i]
  }
  if ($blocked.Count -eq 0) { return }
  if ($AllowOverwrite) {
    foreach ($target in $blocked) {
      if (Test-IsReparsePoint $target) { [System.IO.File]::Delete($target) }
    }
    return
  }
  if (-not (Test-Interactive)) {
    throw ("agent 工具目标位置存在非本项目文件：" + ($blocked -join '；') + "。非交互安装不会覆盖未知文件；请改用 -CliDir <目录>，或确认后加 -ForceCli。")
  }
  $replace = Read-Confirm ("以下同名文件不是本项目生成的 agent 工具：" + ($blocked -join '；') + "。是否清空并替换？选择否则不改动")
  if (-not $replace) {
    throw ("已取消 agent 工具安装：目标位置存在非本项目文件（" + ($blocked -join '；') + "）。请改用 -CliDir <目录>，或确认后加 -ForceCli。")
  }
  foreach ($target in $blocked) {
    if (Test-IsReparsePoint $target) { [System.IO.File]::Delete($target) }
  }
}

function Write-Utf8Atomic {
  param([string]$Path, [string]$Content, [bool]$WithBom)
  $dir = Split-Path -Parent $Path
  $tmp = Join-Path $dir ('.feedstock-cli.' + [Guid]::NewGuid().ToString('N') + '.tmp')
  $encoding = New-Object System.Text.UTF8Encoding($WithBom)
  try {
    [System.IO.File]::WriteAllText($tmp, $Content, $encoding)
    $existing = Get-ItemIfExists $Path
    if ($null -ne $existing) {
      if (($existing.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
        if ($existing.PSIsContainer) { throw "目标同名路径是目录：$Path" }
        [System.IO.File]::Delete($Path)
      }
    }
    Move-Item -LiteralPath $tmp -Destination $Path -Force -ErrorAction Stop
  } catch {
    try {
      if (Test-Path -LiteralPath $tmp) { Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue }
    } catch {
    }
    throw
  }
}

function Copy-FileAtomic {
  param([string]$Source, [string]$Destination)
  $dir = Split-Path -Parent $Destination
  $tmp = Join-Path $dir ('.feedstock-copy.' + [Guid]::NewGuid().ToString('N') + '.tmp')
  try {
    [System.IO.File]::Copy($Source, $tmp, $true)
    $existing = Get-ItemIfExists $Destination
    if ($null -ne $existing) {
      if (($existing.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
        if ($existing.PSIsContainer) { throw "目标同名路径是目录：$Destination" }
        [System.IO.File]::Delete($Destination)
      }
    }
    Move-Item -LiteralPath $tmp -Destination $Destination -Force -ErrorAction Stop
  } catch {
    try {
      if (Test-Path -LiteralPath $tmp) { Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue }
    } catch {
    }
    throw
  }
}

function Assert-InstallDirUsable {
  param([string]$Dir)
  $item = Get-ItemIfExists $Dir
  if ($null -eq $item) { return }
  if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
    throw "安装目录是符号链接（重解析点），已拒绝：$Dir。请使用真实目录。"
  }
  if (-not $item.PSIsContainer) {
    throw "安装路径已存在且不是目录：$Dir。请改用其他 -InstallDir 或移除该文件。"
  }
  $envFile = Join-Path $Dir 'install.env'
  $envItem = Get-ItemIfExists $envFile
  if ($null -ne $envItem) {
    if (($envItem.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
      throw "install.env 是符号链接（重解析点），已拒绝：$envFile。请修复或改用其他安装目录。"
    }
    if (-not $envItem.PSIsContainer) {
      $existing = Read-InstallEnv -Path $envFile
      $format = Get-EnvValue -Map $existing -Key 'INSTALL_FORMAT'
      if ($format -ne '1') {
        throw "已有安装状态无效（INSTALL_FORMAT 必须为 1）：$envFile。请修复或改用其他安装目录。"
      }
      $oldKind = Get-EnvValue -Map $existing -Key 'INSTALL_KIND'
      if ($oldKind.Length -gt 0 -and $oldKind -ne 'windows') {
        throw "目标目录已存在其它类型（$oldKind）的连接器安装：$Dir。请改用独立的安装目录。"
      }
      return
    }
  }
  $entries = @(Get-ChildItem -LiteralPath $Dir -Force -ErrorAction SilentlyContinue)
  foreach ($entry in $entries) {
    $name = [string]$entry.Name
    # 默认安装目录与当前实例指针同目录：允许 current；也允许卸载后保留的 data 与旧布局/临时残留。
    if ($name -ieq 'current' -or $name -ieq 'data' -or $name -ieq 'logs' -or $name -ieq 'app' -or $name -ieq 'bin' -or $name -ieq 'skills') { continue }
    if ($name -like '.skills.new.*' -or $name -like '.skills.old.*' -or $name -like '.app.new.*' -or $name -like '.app.old.*') { continue }
    throw "目标目录非空且不是已有安装：$Dir（发现 $name）。请改用空目录或清理现有文件。"
  }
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

function Test-OwnedTrayRunning {
  param([string]$TrayScript)
  try {
    $pattern = '*' + [Management.Automation.WildcardPattern]::Escape($TrayScript) + '*'
    $procs = @(Get-CimInstance Win32_Process -Filter "Name = 'powershell.exe'" -ErrorAction Stop | Where-Object { $_.CommandLine -and $_.CommandLine -like $pattern })
    return ($procs.Count -gt 0)
  } catch {
    return $false
  }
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

function New-Shortcut {
  param(
    [string]$Path,
    [string]$Target,
    [string]$Arguments,
    [string]$WorkingDirectory,
    [string]$Description,
    [string]$IconLocation = ''
  )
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
  } catch {
    return $false
  }
  if ($text.IndexOf($TrayScript, [System.StringComparison]::OrdinalIgnoreCase) -ge 0) { return $true }
  if ($text.IndexOf($UninstallScript, [System.StringComparison]::OrdinalIgnoreCase) -ge 0) { return $true }
  if ($text.IndexOf(('"' + $InstallDir + '"'), [System.StringComparison]::OrdinalIgnoreCase) -ge 0) { return $true }
  return $false
}

function Update-App {
  param([string]$PackageDir, [string]$InstallDir, [string]$AppDir)
  $newApp = Join-Path $InstallDir ('.app.new.' + [Guid]::NewGuid().ToString('N'))
  $oldApp = Join-Path $InstallDir ('.app.old.' + [Guid]::NewGuid().ToString('N'))
  Remove-PathSafe $newApp
  New-Item -ItemType Directory -Force -Path $newApp | Out-Null
  foreach ($entry in @(
    'dist',
    'runtime',
    'bin',
    'feedstock-connector.cmd',
    'feedstock-connector.ps1',
    'feedstock-connector-tray.cmd',
    'feedstock-connector-tray.ps1',
    'feedstock-connector.ico'
  )) {
    $source = Join-Path $PackageDir $entry
    if (-not (Test-Path -LiteralPath $source)) {
      throw "安装包缺少 $entry。请重新解压完整的连接器包。"
    }
    Copy-Item -LiteralPath $source -Destination $newApp -Recurse -Force
  }
  try {
    if (Test-Path -LiteralPath $AppDir) {
      Move-Item -LiteralPath $AppDir -Destination $oldApp -Force
    }
    Move-Item -LiteralPath $newApp -Destination $AppDir -Force
    if (Test-Path -LiteralPath $oldApp) {
      Remove-PathSafe $oldApp
    }
  } catch {
    if ((-not (Test-Path -LiteralPath $AppDir)) -and (Test-Path -LiteralPath $oldApp)) {
      Move-Item -LiteralPath $oldApp -Destination $AppDir -Force
    }
    throw
  }
}

function Remove-LegacySkills {
  param([string]$InstallDir)
  $removed = $false
  foreach ($legacy in @((Join-Path $InstallDir 'skills'), (Join-Path $InstallDir 'data\skills'))) {
    if (Test-Path -LiteralPath $legacy) {
      Remove-PathSafe $legacy
      $removed = $true
    }
  }
  foreach ($dir in @($InstallDir, (Join-Path $InstallDir 'data'))) {
    foreach ($stale in @(Get-ChildItem -LiteralPath $dir -Force -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -like '.skills.new.*' -or $_.Name -like '.skills.old.*' })) {
      Remove-PathSafe $stale.FullName
    }
  }
  if ($removed) {
    Write-Host '  已移除旧的 skills 目录（Agent SKILL 已独立交付）。'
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

function Protect-PointerAcl {
  param([string]$Dir, [string]$File)
  try {
    $owner = [System.Security.Principal.WindowsIdentity]::GetCurrent().Name
    if ([string]::IsNullOrEmpty($owner)) { return }
    & icacls.exe $Dir /inheritance:r /grant:r "${owner}:(OI)(CI)F" 2>$null | Out-Null
    & icacls.exe $File /inheritance:r /grant:r "${owner}:F" 2>$null | Out-Null
  } catch {
  }
}

function Get-PointerPaths {
  $local = $env:LOCALAPPDATA
  if ([string]::IsNullOrEmpty($local)) { return @{ Ok = $false; Dir = ''; File = '' } }
  $dir = Join-Path $local 'feedstock-connector'
  return @{ Ok = $true; Dir = $dir; File = (Join-Path $dir 'current') }
}

function Write-Pointer {
  param([string]$InstallDir)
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
  $canonical = Normalize-WinPath $InstallDir
  if ($canonical.Length -eq 0 -or (-not [System.IO.Path]::IsPathRooted($canonical))) { throw "安装目录必须是绝对路径，无法写入当前实例指针：$InstallDir" }
  if ($canonical.IndexOf([char]0) -ge 0 -or $canonical.IndexOf("`r") -ge 0 -or $canonical.IndexOf("`n") -ge 0) {
    throw '安装目录包含非法控制字符，无法写入当前实例指针。'
  }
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
    try {
      if (Test-Path -LiteralPath $tmp) { Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue }
    } catch {
    }
    throw "更新当前实例指针失败：$ptr。请检查目录权限后重试。"
  }
  Protect-PointerAcl -Dir $dir -File $ptr
}

function Show-InstallStatus {
  param(
    [string]$StatusDir,
    [string]$NewVersion = '',
    [string]$NewAppVersion = '',
    [string]$NewCommit = '',
    [switch]$Reconfigure
  )
  $stateFile = Join-Path $StatusDir 'install.env'
  $appDir = Join-Path $StatusDir 'app'
  $dataDir = Join-Path $StatusDir 'data'
  $configPath = Join-Path $dataDir 'connector.json'
  $trayScript = Join-Path $appDir 'feedstock-connector-tray.ps1'
  $hasEnv = Test-Path -LiteralPath $stateFile -PathType Leaf
  $hasConfig = Test-Path -LiteralPath $configPath -PathType Leaf
  $envMap = Read-InstallEnv -Path $stateFile

  Write-Host '当前安装/配置状态：'
  Write-Host ("  安装目录:     " + $StatusDir)
  Write-Host ("  数据目录:     " + $dataDir)
  if ($hasEnv -or $hasConfig) {
    Write-Host '  实例状态:     已安装/已配置'
  } else {
    Write-Host '  实例状态:     未发现安装或配置'
  }

  if ($hasEnv) {
    $kind = Get-EnvValue -Map $envMap -Key 'INSTALL_KIND'
    $installedVersion = Get-EnvValue -Map $envMap -Key 'SOURCE_VERSION'
    $installedAppVersion = Get-EnvValue -Map $envMap -Key 'SOURCE_APP_VERSION'
    $installedCommit = Get-EnvValue -Map $envMap -Key 'SOURCE_COMMIT'
    $updatedAt = Get-EnvValue -Map $envMap -Key 'UPDATED_AT'
    $globalCli = Get-EnvValue -Map $envMap -Key 'GLOBAL_CLI_PATH'
    $trustState = Get-EnvValue -Map $envMap -Key 'CA_TRUST_STATE'
    $trustStore = Get-EnvValue -Map $envMap -Key 'CA_TRUST_STORE'
    if ($kind) { Write-Host ("  安装类型:     " + $kind) }
    if ($installedVersion) {
      Write-Host ("  已安装版本:   " + [string]$installedVersion)
    }
    if ($installedAppVersion) {
      Write-Host ("  应用版本:     " + [string]$installedAppVersion)
    }
    if ($installedCommit) {
      Write-Host ("  Commit:       " + [string]$installedCommit)
    }
    if ($updatedAt) { Write-Host ("  更新时间:     " + $updatedAt) }
    if ($globalCli) { Write-Host ("  全局 CLI:     " + $globalCli) }
    if ($trustState -or $trustStore) {
      $trustLine = [string]$trustState
      if ($trustStore) { $trustLine = $trustLine + ' (' + $trustStore + ')' }
      Write-Host ("  系统信任记录: " + $trustLine)
    }
  } else {
    Write-Host '  安装记录:     未发现 install.env'
  }

  if ($NewVersion -or $NewAppVersion -or $NewCommit) {
    Write-Host ("  待安装版本:   " + [string]$NewVersion)
    if ($NewAppVersion) { Write-Host ("  待安装应用:   " + [string]$NewAppVersion) }
    if ($NewCommit) { Write-Host ("  待安装 Commit: " + [string]$NewCommit) }
  }

  $cfg = $null
  if ($hasConfig) {
    try { $cfg = Get-Content -LiteralPath $configPath -Raw -ErrorAction Stop | ConvertFrom-Json } catch { $cfg = $null }
  }
  if ($null -ne $cfg) {
    Write-Host '  配置文件:     存在（connector.json）'
    if ($null -ne $cfg.center_url) { Write-Host ("  中心地址:     " + [string]$cfg.center_url) }
    if ($null -ne $cfg.listen_port) { Write-Host ("  HTTPS 端口:   " + [string]$cfg.listen_port) }
    if ($null -ne $cfg.mcp_listen_port) { Write-Host ("  MCP 端口:     " + [string]$cfg.mcp_listen_port) }
    if ($null -ne $cfg.connector_id) { Write-Host ("  连接器 ID:    " + [string]$cfg.connector_id) }
  } elseif ($hasConfig) {
    Write-Host '  配置文件:     存在但无法解析'
  } else {
    Write-Host '  配置文件:     不存在'
  }

  $trayRunning = Test-OwnedTrayRunning -TrayScript $trayScript
  Write-Host ("  托盘状态:     " + $(if ($trayRunning) { '运行中' } else { '未运行' }))
  $pointer = Get-PointerPaths
  if ($pointer.Ok) {
    $pointerTarget = ''
    if (Test-Path -LiteralPath $pointer.File -PathType Leaf) {
      try { $pointerTarget = ([string](Get-Content -LiteralPath $pointer.File -Raw -ErrorAction Stop)).Trim() } catch { $pointerTarget = '' }
    }
    if ($pointerTarget) { Write-Host ("  当前实例指针: " + $pointerTarget) } else { Write-Host '  当前实例指针: 未设置' }
  }

  if ($hasConfig) {
    if ($Reconfigure) { Write-Host '  重装配置:     将重新运行 setup（保留 data 目录）' }
    else { Write-Host '  重装配置:     保留现有 connector.json；修改中心/凭据/端口请使用 -Reconfigure' }
  } elseif ($hasEnv) {
    Write-Host '  重装配置:     未发现 connector.json，安装时将运行 setup'
  }
}

try {
  if ($Status) {
    if ([string]::IsNullOrWhiteSpace($InstallDir)) { throw '安装目录不能为空。请传入 -InstallDir <目录>。' }
    $statusDir = Normalize-WinPath $InstallDir
    if ($statusDir.Length -eq 0) { throw '安装目录非法。请传入 -InstallDir <目录>。' }
    Show-InstallStatus -StatusDir $statusDir
    exit 0
  }
  if ([string]::IsNullOrEmpty($env:LOCALAPPDATA)) {
    throw 'LOCALAPPDATA 未设置，无法确定默认安装目录、当前实例指针与用户 PATH。请设置 LOCALAPPDATA 后重试。'
  }
  if ([string]::IsNullOrWhiteSpace($InstallDir)) { throw '安装目录不能为空。请传入 -InstallDir <目录>。' }
  $buildInfoPath = Join-Path $PackageDir 'BUILD-INFO.json'
  if (-not (Test-Path -LiteralPath $buildInfoPath -PathType Leaf)) {
    throw '请从解压后的 feedstock 连接器包目录运行本脚本（缺少 BUILD-INFO.json）。'
  }
  $buildInfo = Get-Content -LiteralPath $buildInfoPath -Raw | ConvertFrom-Json
  $appVersion = [string]$buildInfo.version
  if ([string]::IsNullOrWhiteSpace($appVersion)) { throw 'BUILD-INFO.json 缺少 version。' }
  if ($appVersion -match '[\r\n\x00]') { throw 'BUILD-INFO.json 的 version 含非法字符。' }
  $commit = [string]$buildInfo.commit
  if ([string]::IsNullOrWhiteSpace($commit)) { $commit = 'unknown' }
  $releaseVersion = [string]$buildInfo.release_version
  if ([string]::IsNullOrWhiteSpace($releaseVersion)) {
    if ($commit -match '^[0-9a-fA-F]{7,40}$') {
      $shortCommit = if ($commit.Length -ge 9) { $commit.Substring(0, 9) } else { $commit }
      $releaseVersion = $appVersion + '-' + $shortCommit
    } else {
      $releaseVersion = $appVersion
    }
  }
  if ($releaseVersion -match '[\r\n\x00]') { throw 'BUILD-INFO.json 的 release_version 含非法字符。' }
  $version = $releaseVersion

  foreach ($requiredEntry in @('connector.cmd', 'connector.ps1', 'feedstock-connector-cli.cmd', 'feedstock-connector-cli.ps1', 'feedstock-connector-download.exe', 'feedstock-connector-ingest.exe', 'feedstock-connector.ico', 'uninstall-connector-windows.ps1', 'uninstall-connector-windows.cmd')) {
    if (-not (Test-Path -LiteralPath (Join-Path $PackageDir $requiredEntry) -PathType Leaf)) {
      throw "安装包缺少文件：$requiredEntry。请重新解压完整的连接器包。"
    }
  }
  $cliCmdTemplate = Join-Path $PackageDir 'feedstock-connector-cli.cmd'
  $cliHelperTemplate = Join-Path $PackageDir 'feedstock-connector-cli.ps1'
  $cliCmdTemplateText = [System.IO.File]::ReadAllText($cliCmdTemplate, [System.Text.Encoding]::UTF8)
  if ($cliCmdTemplateText.IndexOf($CliMarker, [System.StringComparison]::Ordinal) -lt 0) {
    throw "全局 CLI 模板缺少所有权 marker：$cliCmdTemplate"
  }
  if ($cliCmdTemplateText -match '[^\x00-\x7F]') {
    throw "全局 CLI 模板应为 ASCII：$cliCmdTemplate"
  }
  $cliHelperTemplateText = [System.IO.File]::ReadAllText($cliHelperTemplate, [System.Text.Encoding]::UTF8)
  if ($cliHelperTemplateText.Length -gt 0 -and [int]$cliHelperTemplateText[0] -eq 0xFEFF) {
    $cliHelperTemplateText = $cliHelperTemplateText.Substring(1)
  }
  $placeholderCount = ([regex]::Matches($cliHelperTemplateText, [regex]::Escape($VersionPlaceholder))).Count
  if ($placeholderCount -ne 1) {
    throw "全局 CLI 模板版本占位符数量异常（期望 1，实际 $placeholderCount）：$cliHelperTemplate"
  }

  $InstallDir = Normalize-WinPath $InstallDir
  if ($InstallDir.Length -eq 0) { throw '安装目录非法。请传入 -InstallDir <目录>。' }
  if ($AutoStart -and $NoAutoStart) { throw '不能同时使用 -AutoStart 与 -NoAutoStart。' }
  $AppDir = Join-Path $InstallDir 'app'
  $DataDir = Join-Path $InstallDir 'data'
  $LogDir = Join-Path $InstallDir 'logs'
  $ConfigPath = Join-Path $DataDir 'connector.json'
  $TrayScript = Join-Path $AppDir 'feedstock-connector-tray.ps1'
  $UninstallScript = Join-Path $InstallDir 'uninstall-connector-windows.ps1'
  $ControlCmd = Join-Path $InstallDir 'connector.cmd'
  $ControlPs1 = Join-Path $InstallDir 'connector.ps1'

  $pkgFull = [IO.Path]::GetFullPath($PackageDir).TrimEnd('\')
  if ((Test-SamePath $pkgFull $InstallDir) -or (Test-PathInsideDir -Parent $InstallDir -Child $pkgFull) -or (Test-PathInsideDir -Parent $pkgFull -Child $InstallDir)) {
    throw '请将安装包解压到安装目录之外，再运行 install-connector-windows.cmd。'
  }

  Assert-InstallDirUsable -Dir $InstallDir
  $envFile = Join-Path $InstallDir 'install.env'
  $oldEnv = Read-InstallEnv -Path $envFile
  $hasExistingRecord = (Test-Path -LiteralPath $envFile -PathType Leaf) -or (Test-Path -LiteralPath $ConfigPath -PathType Leaf)
  if ((Test-Interactive) -and $hasExistingRecord) {
    Show-InstallStatus -StatusDir $InstallDir -NewVersion $version -NewAppVersion $appVersion -NewCommit $commit -Reconfigure:$Reconfigure
  }

  # 先完成 CLI 目标目录与冲突判定（含交互确认），避免装了一半才发现冲突；此时尚未改动安装目录。
  $legacyCliDir = ''
  if ([string]::IsNullOrWhiteSpace($CliDir)) {
    $legacyCliDir = Get-LegacyCliDir -OldEnv $oldEnv
  }
  $cliPlan = Select-CliDir -Requested $CliDir -InstallDir $InstallDir -LegacyDir $legacyCliDir
  $resolvedCliDir = [string]$cliPlan.Dir
  $cliCmdPath = Join-Path $resolvedCliDir $GlobalCliCmdName
  $cliHelperPath = Join-Path $resolvedCliDir $GlobalCliHelperName
  Resolve-CliConflicts -CmdPath $cliCmdPath -HelperPath $cliHelperPath -AllowOverwrite ([bool]$ForceCli)
  $downloadToolPath = Join-Path $resolvedCliDir $AgentDownloadName
  $ingestToolPath = Join-Path $resolvedCliDir $AgentIngestName
  Resolve-AgentToolConflicts -ToolPaths @($downloadToolPath, $ingestToolPath) -ToolNames @('feedstock-connector-download', 'feedstock-connector-ingest') -AllowOverwrite ([bool]$ForceCli)
  if (-not (Test-Path -LiteralPath $resolvedCliDir)) {
    New-Item -ItemType Directory -Force -Path $resolvedCliDir | Out-Null
  }
  if (-not (Test-Path -LiteralPath $resolvedCliDir -PathType Container)) {
    throw "CLI 目标目录不可用：$resolvedCliDir。请改用 -CliDir <目录>。"
  }
  if (-not (Test-DirectoryWritable $resolvedCliDir)) {
    throw "CLI 目标目录不可写：$resolvedCliDir。请改用 -CliDir <目录> 指定可写目录。"
  }

  $oldCliDir = Get-EnvValue -Map $oldEnv -Key 'CLI_DIR'
  if ($oldCliDir.Length -eq 0) {
    $oldGlobalCli = Get-EnvValue -Map $oldEnv -Key 'GLOBAL_CLI_PATH'
    if ($oldGlobalCli.Length -gt 0) {
      try { $oldCliDir = Split-Path -Parent $oldGlobalCli } catch { $oldCliDir = '' }
    }
  }
  $oldPathAdded = ((Get-EnvValue -Map $oldEnv -Key 'PATH_ENTRY_ADDED') -eq '1')

  New-Item -ItemType Directory -Force -Path $InstallDir, $DataDir, $LogDir | Out-Null
  $trayWasRunning = Test-OwnedTrayRunning -TrayScript $TrayScript
  Stop-Existing -LogDir $LogDir -ConfigPath $ConfigPath -TrayScript $TrayScript -InstallDir $InstallDir
  Start-Sleep -Milliseconds 300
  Update-App -PackageDir $PackageDir -InstallDir $InstallDir -AppDir $AppDir
  Remove-LegacySkills -InstallDir $InstallDir
  Copy-FileAtomic -Source (Join-Path $PackageDir 'connector.cmd') -Destination $ControlCmd
  Copy-FileAtomic -Source (Join-Path $PackageDir 'connector.ps1') -Destination $ControlPs1
  foreach ($name in @('uninstall-connector-windows.ps1', 'uninstall-connector-windows.cmd')) {
    Copy-FileAtomic -Source (Join-Path $PackageDir $name) -Destination (Join-Path $InstallDir $name)
  }

  # `--` 后的 --install-system-ca/--no-install-system-ca 映射为宿主系统信任请求并剥离。
  $mappedTrust = ''
  $filteredSetupArgs = @()
  foreach ($arg in $SetupArgs) {
    if ($arg -eq '--mcp-port' -or $arg -like '--mcp-port=*') {
      throw 'setup 参数 --mcp-port 由安装器管理：请使用 -McpPort <端口> 指定 MCP 端口。'
    }
    if ($arg -eq '--listen-port' -or $arg -like '--listen-port=*') {
      throw 'setup 参数 --listen-port 由安装器管理：请使用 -ListenPort <端口> 指定连接器 HTTPS 端口。'
    }
    if ($arg -eq '--install-system-ca') {
      if ($mappedTrust -eq 'no') { throw '--install-system-ca 与 --no-install-system-ca 不能同时使用。' }
      $mappedTrust = 'yes'
      continue
    }
    if ($arg -eq '--no-install-system-ca') {
      if ($mappedTrust -eq 'yes') { throw '--install-system-ca 与 --no-install-system-ca 不能同时使用。' }
      $mappedTrust = 'no'
      continue
    }
    if ($arg -like '--install-system-ca=*' -or $arg -like '--no-install-system-ca=*') {
      throw "setup 参数 $arg 不接受赋值形式；请使用 --install-system-ca 或 --no-install-system-ca。"
    }
    $filteredSetupArgs += $arg
  }
  $SetupArgs = $filteredSetupArgs

  if ($TrustSystemCa -and $NoTrustSystemCa) {
    throw '-TrustSystemCa 与 -NoTrustSystemCa 不能同时使用。'
  }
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
      default { throw "CONNECTOR_INSTALL_TRUST_CA 非法：$envTrust（需为 1 或 0；未设置=自动）" }
    }
  }
  if ($mappedTrust.Length -gt 0) { $trustMode = $mappedTrust }
  if ($TrustSystemCa) { $trustMode = 'yes' }
  if ($NoTrustSystemCa) { $trustMode = 'no' }

  # 连接器 HTTPS 端口与本地 MCP HTTP 回环端口：显式参数/-McpPort/CONNECTOR_MCP_PORT > 已有配置/install.env > 默认。
  # 两端口在停旧服务后统一校验范围、不等、可用；交互式冲突允许重输；setup 后回读 connector.json 校准。
  $port = $DefaultPort
  $oldPort = Get-EnvValue -Map $oldEnv -Key 'CONNECTOR_PORT'
  if ($oldPort -match '^\d+$' -and [int]$oldPort -ge 1 -and [int]$oldPort -le 65535) { $port = [string][int]$oldPort }
  $oldMcpPort = Get-EnvValue -Map $oldEnv -Key 'MCP_PORT'
  $existingConfig = $null
  $existingMcpPort = ''
  if (Test-Path -LiteralPath $ConfigPath -PathType Leaf) {
    try {
      $existingConfig = Get-Content -LiteralPath $ConfigPath -Raw -ErrorAction Stop | ConvertFrom-Json
      if ($null -ne $existingConfig.listen_port) {
        $portText = [string]$existingConfig.listen_port
        if ($portText -match '^\d+$' -and [int]$portText -ge 1 -and [int]$portText -le 65535) { $port = [string][int]$portText }
      }
    } catch {
    }
  }
  $existingListenPort = $port
  if ($null -ne $existingConfig -and $null -ne $existingConfig.mcp_listen_port) {
    $mcpText = [string]$existingConfig.mcp_listen_port
    if ($mcpText -match '^\d+$' -and [int]$mcpText -ge 1 -and [int]$mcpText -le 65535 -and [int]$mcpText -ne [int]$port) {
      $existingMcpPort = [string][int]$mcpText
    }
  }
  $hasExistingInstall = (Test-Path -LiteralPath $envFile -PathType Leaf) -or (Test-Path -LiteralPath $ConfigPath -PathType Leaf)
  if ($hasExistingInstall -and $existingMcpPort.Length -eq 0 -and $oldMcpPort -match '^\d+$' -and [int]$oldMcpPort -ge 1 -and [int]$oldMcpPort -le 65535 -and [int]$oldMcpPort -ne [int]$port) {
    $existingMcpPort = [string][int]$oldMcpPort
  }
  if ($hasExistingInstall -and $existingMcpPort.Length -eq 0 -and [int]$port -lt 65535) {
    $existingMcpPort = [string]([int]$port + 1)
  }

  # 连接器 HTTPS 端口：-ListenPort 显式覆盖；交互式询问（默认沿用已有/9045）；非交互用已有/默认。
  $requestedListenPort = ''
  if (-not [string]::IsNullOrWhiteSpace($ListenPort)) { $requestedListenPort = ([string]$ListenPort).Trim() }
  if ($requestedListenPort.Length -gt 0) {
    if ($requestedListenPort -notmatch '^\d+$' -or [int]$requestedListenPort -lt 1 -or [int]$requestedListenPort -gt 65535) {
      throw "连接器 HTTPS 端口非法：$requestedListenPort（需要 1..65535 的整数）。"
    }
    if ($hasExistingInstall -and ([int]$requestedListenPort -ne [int]$existingListenPort) -and (-not $Reconfigure)) {
      throw "变更连接器 HTTPS 端口需要同时重新运行 setup：请追加 -Reconfigure（例如 -ListenPort $requestedListenPort -Reconfigure）。"
    }
    $port = [string][int]$requestedListenPort
  } elseif (Test-Interactive) {
    $listenAttempts = 0
    while ($true) {
      $listenAttempts += 1
      if ($listenAttempts -gt 5) { throw '未提供可用的连接器 HTTPS 端口：请重新运行安装器并使用 -ListenPort 指定 1..65535 的可用端口。' }
      $answer = Read-Host ("连接器 HTTPS 端口 [" + $port + "]")
      $candidate = ([string]$answer).Trim()
      if ([string]::IsNullOrEmpty($candidate)) { $candidate = $port }
      if ($candidate -notmatch '^\d+$' -or [int]$candidate -lt 1 -or [int]$candidate -gt 65535) {
        Write-Host "连接器 HTTPS 端口非法：$candidate（需要 1..65535 的整数），请重试。"
        continue
      }
      if (-not (Test-PortAvailable ([int]$candidate))) {
        Write-Host "连接器 HTTPS 端口 $candidate 已被占用，请重试或先停止占用进程。"
        continue
      }
      if ($hasExistingInstall -and ([int]$candidate -ne [int]$existingListenPort) -and (-not $Reconfigure)) {
        Write-Host "变更连接器 HTTPS 端口需要 -Reconfigure 重新运行 setup；请直接回车沿用已有端口或重新运行安装器加 -Reconfigure。"
        continue
      }
      $port = [string][int]$candidate
      break
    }
  }

  $effectiveMcpPort = $existingMcpPort
  $mcpDefault = $existingMcpPort
  if ([string]::IsNullOrEmpty($mcpDefault)) {
    if ([int]$port -ge 65535) { throw '无法推导 MCP 端口：连接器端口为 65535 时 +1 超出范围；请使用 -McpPort 指定。' }
    $mcpDefault = [string]([int]$port + 1)
  }
  $requestedMcpPort = ''
  if (-not [string]::IsNullOrWhiteSpace($McpPort)) { $requestedMcpPort = ([string]$McpPort).Trim() }
  elseif (-not [string]::IsNullOrWhiteSpace([string]$env:CONNECTOR_MCP_PORT)) { $requestedMcpPort = ([string]$env:CONNECTOR_MCP_PORT).Trim() }
  if ($requestedMcpPort.Length -gt 0) {
    if ($requestedMcpPort -notmatch '^\d+$' -or [int]$requestedMcpPort -lt 1 -or [int]$requestedMcpPort -gt 65535) {
      throw "MCP 端口非法：$requestedMcpPort（需要 1..65535 的整数；默认连接器端口 + 1）。"
    }
    if ([int]$requestedMcpPort -eq [int]$port) {
      throw "MCP 端口不能与连接器端口相同：$requestedMcpPort（请使用 -McpPort 指定不同端口）。"
    }
    $effectiveMcpPort = [string][int]$requestedMcpPort
  } elseif (Test-Interactive) {
    $mcpAttempts = 0
    while ($true) {
      $mcpAttempts += 1
      if ($mcpAttempts -gt 5) { throw '未提供可用的 MCP 端口：请重新运行安装器并使用 -McpPort 指定 1..65535 的可用端口。' }
      $answer = Read-Host ("本地 MCP HTTP 回环端口（仅 127.0.0.1，需与连接器端口不同） [" + $mcpDefault + "]")
      $candidate = ([string]$answer).Trim()
      if ([string]::IsNullOrEmpty($candidate)) { $candidate = $mcpDefault }
      if ($candidate -notmatch '^\d+$' -or [int]$candidate -lt 1 -or [int]$candidate -gt 65535) {
        Write-Host "MCP 端口非法：$candidate（需要 1..65535 的整数），请重试。"
        continue
      }
      if ([int]$candidate -eq [int]$port) {
        Write-Host "MCP 端口不能与连接器端口相同（$port），请重试。"
        continue
      }
      $candidateChanged = ($hasExistingInstall -and $existingMcpPort.Length -gt 0 -and ([string][int]$candidate -ne $existingMcpPort))
      if ($candidateChanged -and (-not $Reconfigure)) {
        Write-Host "变更 MCP 端口需要 -Reconfigure 重新运行 setup；请直接回车沿用已有端口或重新运行安装器加 -Reconfigure。"
        continue
      }
      if (-not (Test-PortAvailable ([int]$candidate))) {
        Write-Host "MCP 端口 $candidate 已被占用，请重试或先停止占用进程。"
        continue
      }
      $effectiveMcpPort = [string][int]$candidate
      break
    }
  } elseif ($effectiveMcpPort.Length -eq 0) {
    if ([int]$port -ge 65535) { throw '无法推导 MCP 端口：连接器端口为 65535 时 +1 超出范围；请使用 -McpPort 指定。' }
    $effectiveMcpPort = [string]([int]$port + 1)
  }
  if ($effectiveMcpPort.Length -eq 0) { throw '无法确定 MCP 端口：请使用 -McpPort 或 CONNECTOR_MCP_PORT 指定 1..65535 的端口。' }
  if ($hasExistingInstall -and $existingMcpPort.Length -gt 0 -and $effectiveMcpPort -ne $existingMcpPort -and (-not $Reconfigure)) {
    throw "变更 MCP 端口需要同时重新运行 setup：请追加 -Reconfigure（例如 -McpPort $effectiveMcpPort -Reconfigure）。"
  }
  if ($hasExistingInstall -and $Reconfigure -and ([string][int]$port -ne $existingListenPort)) {
    throw "变更连接器 HTTPS 端口需要同时重新运行 setup：请追加 -Reconfigure（例如 -ListenPort $port -Reconfigure）。"
  }
  if ([int]$effectiveMcpPort -eq [int]$port) {
    throw "MCP 端口不能与连接器端口相同：$effectiveMcpPort（请使用 -McpPort 指定不同端口）。"
  }
  # 两端口可用性预检（停旧服务后执行；显式参数/非交互冲突直接报错，交互式已在询问中重输）。
  if (-not (Test-PortAvailable ([int]$port))) {
    throw "连接器 HTTPS 端口 $port 已被占用。请停止占用该端口的进程，或使用 -ListenPort 选择其他端口。"
  }
  if (-not (Test-PortAvailable ([int]$effectiveMcpPort))) {
    throw "MCP 端口 $effectiveMcpPort 已被占用。请停止占用该端口的进程，或使用 -McpPort 选择其他端口。"
  }

  $needSetup = $Reconfigure -or (-not (Test-Path -LiteralPath $ConfigPath))
  if ($needSetup) {
    $node = Join-Path $AppDir 'runtime\node.exe'
    $cli = Join-Path $AppDir 'dist\cli.js'
    $setup = @($cli, 'setup', '--install-dir', $DataDir, '--listen-port', $port, '--mcp-port', $effectiveMcpPort, '--no-install-system-ca') + $SetupArgs
    & $node @setup
    $setupExit = $LASTEXITCODE
    if ($null -eq $setupExit) { $setupExit = 1 }
    if ($setupExit -ne 0) {
      throw "连接器 setup 失败（退出码 $setupExit）。请根据上方提示修正后重新运行安装器。"
    }
    # setup 后回读 connector.json 校准实际端口，保证 install.env 的 CONNECTOR_PORT/MCP_PORT 与运行配置一致。
    if (Test-Path -LiteralPath $ConfigPath -PathType Leaf) {
      try {
        $written = Get-Content -LiteralPath $ConfigPath -Raw -ErrorAction Stop | ConvertFrom-Json
        if ($null -ne $written.listen_port) {
          $lpText = [string]$written.listen_port
          if ($lpText -match '^\d+$' -and [int]$lpText -ge 1 -and [int]$lpText -le 65535) { $port = [string][int]$lpText }
        }
        if ($null -ne $written.mcp_listen_port) {
          $mpText = [string]$written.mcp_listen_port
          if ($mpText -match '^\d+$' -and [int]$mpText -ge 1 -and [int]$mpText -le 65535 -and [int]$mpText -ne [int]$port) { $effectiveMcpPort = [string][int]$mpText }
        }
      } catch {
      }
    }
    if ([int]$port -eq [int]$effectiveMcpPort) {
      throw "setup 后 connector.json 的 mcp_listen_port 仍与 listen_port 相同（$port）；请重新运行安装器并使用 -McpPort 指定不同端口。"
    }
  }

  # 宿主侧系统信任：检查 CurrentUser\Root / LocalMachine\Root；未信任时交互确认（默认是）或非交互尝试。
  $caFile = Join-Path $DataDir 'secrets\ca.crt'
  $trust = Invoke-HostSystemTrust -CaFile $caFile -Mode $trustMode
  if ($trust.Action -eq 'already_trusted' -or $trust.Action -eq 'installed') {
    Write-Host ('系统信任: ' + $trust.Summary)
  } else {
    Write-Host ('提示：系统信任: ' + $trust.Summary) -ForegroundColor Yellow
    if (-not [string]::IsNullOrEmpty($trust.Manual)) { Write-Host ('手工命令: ' + $trust.Manual) }
  }

  $powershell = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
  $trayArgs = '-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "' + $TrayScript + '" -InstallDir "' + $InstallDir + '"'
  $trayNotifyArgs = $trayArgs + ' -NotifyStarted'
  $programs = [Environment]::GetFolderPath('Programs')
  if ($programs) {
    New-Item -ItemType Directory -Force -Path $programs | Out-Null
    New-Shortcut -Path (Join-Path $programs 'feedstock-connector-tray.lnk') -Target $powershell -Arguments $trayNotifyArgs -WorkingDirectory $InstallDir -Description 'feedstock connector tray' -IconLocation (Join-Path $AppDir 'feedstock-connector.ico')
    $uninstallArgs = '-NoProfile -ExecutionPolicy Bypass -File "' + $UninstallScript + '" -InstallDir "' + $InstallDir + '"'
    New-Shortcut -Path (Join-Path $programs 'Uninstall feedstock connector.lnk') -Target $powershell -Arguments $uninstallArgs -WorkingDirectory $InstallDir -Description 'Uninstall feedstock connector'
  }
  $startup = [Environment]::GetFolderPath('Startup')
  if ($AutoStart -and $startup) {
    New-Item -ItemType Directory -Force -Path $startup | Out-Null
    New-Shortcut -Path (Join-Path $startup 'feedstock-connector-tray.lnk') -Target $powershell -Arguments $trayArgs -WorkingDirectory $InstallDir -Description 'feedstock connector tray (autostart)' -IconLocation (Join-Path $AppDir 'feedstock-connector.ico')
  } elseif ($NoAutoStart -and $startup) {
    $startupShortcut = Join-Path $startup 'feedstock-connector-tray.lnk'
    if (Test-Path -LiteralPath $startupShortcut) {
      if (Test-ShortcutBelongsToInstall -Path $startupShortcut -TrayScript $TrayScript -UninstallScript $UninstallScript -InstallDir $InstallDir) {
        Remove-Item -LiteralPath $startupShortcut -Force -ErrorAction SilentlyContinue
      } else {
        Write-Host "保留非本安装的启动快捷方式：$startupShortcut" -ForegroundColor Yellow
      }
    }
  }

  $uninstallKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\feedstock-connector'
  $uninstallCommand = 'powershell.exe -NoProfile -ExecutionPolicy Bypass -File "' + $UninstallScript + '" -InstallDir "' + $InstallDir + '"'
  New-Item -Path $uninstallKey -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name DisplayName -Value 'feedstock connector' -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name DisplayVersion -Value $version -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name Publisher -Value 'feedstock' -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name InstallLocation -Value $InstallDir -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name UninstallString -Value $uninstallCommand -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name QuietUninstallString -Value ($uninstallCommand + ' -Yes') -PropertyType String -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name NoModify -Value 1 -PropertyType DWord -Force | Out-Null
  New-ItemProperty -Path $uninstallKey -Name NoRepair -Value 1 -PropertyType DWord -Force | Out-Null

  # 安装全局 CLI：主文件保持 ASCII 字节（CRLF），辅助脚本替换版本占位符并保留 UTF-8 BOM + CRLF。
  $cliCmdSource = $cliCmdTemplateText -replace "`r?`n", "`r`n"
  Write-Utf8Atomic -Path $cliCmdPath -Content $cliCmdSource -WithBom $false
  $helperSource = $cliHelperTemplateText.Replace($VersionPlaceholder, $version)
  $helperSource = $helperSource -replace "`r?`n", "`r`n"
  if ($helperSource.IndexOf($VersionPlaceholder, [System.StringComparison]::Ordinal) -ge 0) {
    throw '全局 CLI 辅助脚本版本占位符替换失败。'
  }
  Write-Utf8Atomic -Path $cliHelperPath -Content $helperSource -WithBom $true
  if ((Get-ConflictState $cliCmdPath) -ne 'managed') { throw "全局 CLI 主文件写入后缺少所有权 marker：$cliCmdPath" }
  if ((Get-ConflictState $cliHelperPath) -ne 'managed') { throw "全局 CLI 辅助脚本写入后缺少所有权 marker：$cliHelperPath" }
  Copy-FileAtomic -Source (Join-Path $PackageDir $AgentDownloadName) -Destination $downloadToolPath
  Copy-FileAtomic -Source (Join-Path $PackageDir $AgentIngestName) -Destination $ingestToolPath
  if (-not (Test-Path -LiteralPath $downloadToolPath -PathType Leaf)) { throw "agent 下载工具安装失败：$downloadToolPath" }
  if (-not (Test-Path -LiteralPath $ingestToolPath -PathType Leaf)) { throw "agent 接入工具安装失败：$ingestToolPath" }

  $pathResult = Add-CliDirToUserPath -CliDir $resolvedCliDir
  $pathAdded = [bool]$pathResult.Added
  $pathError = [string]$pathResult.Error
  if ($oldPathAdded -and (Test-SamePath $oldCliDir $resolvedCliDir)) { $pathAdded = $true }
  if ($pathError.Length -gt 0) {
    Write-Host ("警告：无法自动写入用户 PATH：" + $pathError) -ForegroundColor Yellow
    Write-Host ("      请手动把目录加入用户环境变量 Path：" + $resolvedCliDir)
  }
  $pathAddedFlag = '0'
  if ($pathAdded) { $pathAddedFlag = '1' }
  $reopenNeeded = -not (Test-PathListContainsDir ([string]$env:PATH) $resolvedCliDir)

  $now = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
  $stateLines = @(
    'INSTALL_FORMAT=1',
    'INSTALL_KIND=windows',
    "INSTALL_DIR=$InstallDir",
    "APP_DIR=$AppDir",
    "DATA_DIR=$DataDir",
    "CONNECTOR_DATA_DIR=$DataDir",
    "CONNECTOR_PORT=$port",
    "MCP_PORT=$effectiveMcpPort",
    "CONTROL_ENTRY=$ControlCmd",
    "SOURCE_VERSION=$version",
    "SOURCE_APP_VERSION=$appVersion",
    "SOURCE_COMMIT=$commit",
    "UPDATED_AT=$now",
    "GLOBAL_CLI_PATH=$cliCmdPath",
    "GLOBAL_CLI_HELPER=$cliHelperPath",
    "CLI_DIR=$resolvedCliDir",
    "PATH_ENTRY_ADDED=$pathAddedFlag",
    "CA_TRUST_STATE=$($trust.State)",
    "CA_TRUST_STORE=$($trust.Store)"
  )
  $utf8Bom = New-Object System.Text.UTF8Encoding($true)
  [System.IO.File]::WriteAllText($envFile, (($stateLines -join "`r`n") + "`r`n"), $utf8Bom)

  $pointerPaths = Get-PointerPaths
  $pointerDisplay = $pointerPaths.File
  $infoLines = @(
    'feedstock 连接器（Windows）',
    "安装目录:     $InstallDir",
    "数据目录:     $DataDir",
    "实例控制入口: $ControlCmd",
    "MCP 地址:     http://127.0.0.1:$effectiveMcpPort/mcp（HTTP 回环，仅 127.0.0.1；无需 CA）",
    "系统信任:     $($trust.Summary)",
    "手工命令:     $(if ([string]::IsNullOrEmpty($trust.Manual)) { '无' } else { $trust.Manual })",
    "全局 CLI:     $cliCmdPath",
    "当前实例指针: $pointerDisplay",
    "托盘程序:     $TrayScript",
    '卸载命令:     feedstock-connector uninstall（或 uninstall-connector-windows.cmd -PurgeData -Yes）',
    '卸载参数:     交互模式会询问是否清除数据（默认保留）；--purge-data 配合 --yes 非交互删除；--yes 跳过交互确认',
    '常用命令:     feedstock-connector status / start / stop / restart / logs / setup / ingest',
    "版本:         $version",
    "应用版本:     $appVersion",
    "Commit:       $commit",
    '托盘启动:     开始菜单快捷方式或 app\feedstock-connector-tray.cmd（用户启动）',
    '自动启动:     可选：安装时传 -AutoStart，或托盘菜单 "随 Windows 启动/Start with Windows"'
  )
  [System.IO.File]::WriteAllText((Join-Path $InstallDir 'install-info.txt'), (($infoLines -join "`r`n") + "`r`n"), $utf8Bom)

  Write-Pointer -InstallDir $InstallDir

  if ($Start -or $trayWasRunning) {
    Start-Process -FilePath $powershell -ArgumentList $trayArgs -WindowStyle Hidden -WorkingDirectory $InstallDir
    Start-Sleep -Milliseconds 500
  }

  Write-Host 'feedstock 连接器安装完成。'
  Write-Host "  版本:         $version"
  Write-Host "  应用版本:     $appVersion"
  Write-Host "  Commit:       $commit"
  Write-Host "  安装目录:     $InstallDir"
  Write-Host "  数据目录:     $DataDir"
  Write-Host "  MCP 地址:     http://127.0.0.1:$effectiveMcpPort/mcp（HTTP 回环，仅 127.0.0.1）"
  Write-Host "  系统信任:     $($trust.Summary)"
  if (-not [string]::IsNullOrEmpty($trust.Manual)) { Write-Host "  手工命令:     $($trust.Manual)" }
  Write-Host "  实例控制入口: $ControlCmd"
  Write-Host "  全局 CLI:     $cliCmdPath"
  if ($pathError.Length -gt 0) {
    Write-Host ("  请手动将目录加入用户 PATH：" + $resolvedCliDir)
  } elseif ($reopenNeeded) {
    Write-Host '  请重新打开终端，使 feedstock-connector 命令进入 PATH。'
  }
  if ($needSetup) { Write-Host '  Setup:        已完成' } else { Write-Host '  Setup:        保留现有配置' }
  if ($Start) {
    Write-Host '  托盘:         已启动'
  } elseif ($trayWasRunning) {
    Write-Host '  托盘:         已恢复运行'
  } else {
    Write-Host '  托盘:         未启动；请通过开始菜单快捷方式或 app\feedstock-connector-tray.cmd 启动'
  }
  Write-Host '  Auto-start:   可选；使用 -AutoStart 或托盘菜单 "随 Windows 启动/Start with Windows"'
  Write-Host '  下一步:       feedstock-connector status'
  Write-Host '  卸载:         feedstock-connector uninstall（交互模式询问是否清除数据，默认保留 data\）'
  if ((-not $NoPrompt) -and (Test-Interactive)) {
    $offerStart = -not ($Start -or $trayWasRunning)
    $trayNotice = if ($Start) { '已启动' } elseif ($trayWasRunning) { '已恢复运行' } elseif ($offerStart) { '未启动（可点击“立即启动”）' } else { '未启动' }
    $nextStep = if ($offerStart) { '启动后可在托盘菜单中查看状态、复制 MCP 服务器信息或退出。' } else { '可在托盘菜单中查看状态、复制 MCP 服务器信息或退出。' }
    $message = "feedstock 连接器安装/更新完成。`n`n版本：$version`n安装目录：$InstallDir`nMCP 地址：http://127.0.0.1:$effectiveMcpPort/mcp`n托盘：$trayNotice`n`n$nextStep"
    $startRequested = Show-InstallCompleteDialog -Message $message -OfferStart $offerStart -IconPath (Join-Path $AppDir 'feedstock-connector.ico')
    if ($startRequested) {
      try {
        Start-Process -FilePath $powershell -ArgumentList $trayArgs -WindowStyle Hidden -WorkingDirectory $InstallDir
        Start-Sleep -Milliseconds 700
        [void][System.Windows.Forms.MessageBox]::Show('feedstock 连接器托盘已启动。', 'feedstock 连接器', [System.Windows.Forms.MessageBoxButtons]::OK, [System.Windows.Forms.MessageBoxIcon]::Information)
      } catch {
        [void][System.Windows.Forms.MessageBox]::Show(('启动托盘失败：' + $_.Exception.Message), 'feedstock 连接器', [System.Windows.Forms.MessageBoxButtons]::OK, [System.Windows.Forms.MessageBoxIcon]::Error)
      }
    }
  }
} catch {
  $errorMessage = $_.Exception.Message
  Write-Host ('错误：' + $errorMessage) -ForegroundColor Red
  Write-Host '下一步：请根据上面的提示修正后重新运行 install-connector-windows.cmd。'
  if ((-not $NoPrompt) -and (Test-Interactive)) {
    try {
      Add-Type -AssemblyName System.Windows.Forms -ErrorAction Stop
      $message = "feedstock 连接器安装/更新失败。`n`n$errorMessage`n`n请根据控制台提示修正后重新运行 install-connector-windows.cmd。"
      [void][System.Windows.Forms.MessageBox]::Show($message, 'feedstock 连接器', [System.Windows.Forms.MessageBoxButtons]::OK, [System.Windows.Forms.MessageBoxIcon]::Error)
    } catch {
    }
  }
  exit 1
}

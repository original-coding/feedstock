# connector.ps1 — feedstock 连接器实例控制入口（Windows；由连接器安装器安装为 <InstallDir>\connector.ps1，
# 与同目录的 connector.cmd 一起提供统一命令面）。不新增 Windows Service：start/stop 复用托盘应用与 pid/进程管理。
# 只读取自身所在安装目录的 install.env、data\ 与 logs\；不打印 PAT、连接器凭据、私钥或证书内容。
# 编码：UTF-8（带 BOM）+ CRLF，供 Windows PowerShell 5.1 正确解析中文。
# 安装布局：<InstallDir>\app\runtime\node.exe、<InstallDir>\app\dist\server.js、
#           <InstallDir>\app\dist\instance.js、<InstallDir>\app\dist\cli.js、
#           <InstallDir>\app\feedstock-connector-tray.ps1、<InstallDir>\connector.cmd、
#           <InstallDir>\connector.ps1。

$ErrorActionPreference = 'Stop'
try { [Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false) } catch {}

$script:InstallDir = $PSScriptRoot
if ((Split-Path -Leaf $script:InstallDir) -ieq 'app') {
  $script:InstallDir = Split-Path -Parent $script:InstallDir
}
$script:StateFile = Join-Path $script:InstallDir 'install.env'
$script:AppDir = Join-Path $script:InstallDir 'app'
$script:LogDir = Join-Path $script:InstallDir 'logs'
$script:DataDir = Join-Path $script:InstallDir 'data'
$script:NodeExe = Join-Path $script:AppDir 'runtime\node.exe'
$script:InstanceJs = Join-Path $script:AppDir 'dist\instance.js'
$script:CliJs = Join-Path $script:AppDir 'dist\cli.js'
$script:ServerJs = Join-Path $script:AppDir 'dist\server.js'
$script:TrayScript = Join-Path $script:AppDir 'feedstock-connector-tray.ps1'
$script:UninstallScript = Join-Path $script:InstallDir 'uninstall-connector-windows.ps1'
$script:ControlCmd = Join-Path $script:InstallDir 'connector.cmd'
$script:ConnectorPid = Join-Path $script:LogDir 'connector.pid'
$script:TrayPid = Join-Path $script:LogDir 'tray.pid'
$script:StdoutLog = Join-Path $script:LogDir 'connector.out.log'
$script:StderrLog = Join-Path $script:LogDir 'connector.err.log'
$script:State = @{}
$script:InstallKind = ''
$script:SourceVersion = ''
$script:GlobalCliPath = ''
$script:ProjectName = ''

# ---------------------------------------------------------------------------
# install.env parsing (UTF-8 BOM tolerant; tolerates quoted values written by installers)
# ---------------------------------------------------------------------------

function ConvertFrom-EnvValue {
  param([string]$Raw)
  $v = $Raw.Trim()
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

function Read-InstallEnv {
  param([string]$Path)
  $map = @{}
  if (-not (Test-Path -LiteralPath $Path)) { return $map }
  $lines = @(Get-Content -LiteralPath $Path -Encoding UTF8 -ErrorAction SilentlyContinue)
  foreach ($line in $lines) {
    if ($null -eq $line) { continue }
    $trimmed = ([string]$line).Trim()
    if ($trimmed.Length -eq 0 -or $trimmed.StartsWith('#')) { continue }
    $eq = ([string]$line).IndexOf('=')
    if ($eq -le 0) { continue }
    $key = ([string]$line).Substring(0, $eq).Trim()
    if ($key -notmatch '^[A-Za-z_][A-Za-z0-9_]*$') { continue }
    $map[$key] = ConvertFrom-EnvValue -Raw ([string]$line).Substring($eq + 1)
  }
  return $map
}

function Update-InstallEnvTrust {
  param([string]$State, [string]$Store)
  if (-not (Test-Path -LiteralPath $script:StateFile)) { return }
  $lines = @()
  try {
    $lines = @(Get-Content -LiteralPath $script:StateFile -Encoding UTF8 -ErrorAction Stop)
  } catch {
    return
  }
  $quote = {
    param([string]$v)
    if ($v -match '[\s"''$]') {
      return '"' + ($v.Replace('\', '\\').Replace('"', '\"').Replace('$', '$$')) + '"'
    }
    return $v
  }
  $out = New-Object System.Collections.Generic.List[string]
  $foundState = $false
  $foundStore = $false
  foreach ($line in $lines) {
    $text = [string]$line
    if ($text.StartsWith('CA_TRUST_STATE=')) {
      $out.Add('CA_TRUST_STATE=' + (& $quote $State))
      $foundState = $true
      continue
    }
    if ($text.StartsWith('CA_TRUST_STORE=')) {
      if (-not [string]::IsNullOrEmpty($Store)) {
        $out.Add('CA_TRUST_STORE=' + (& $quote $Store))
        $foundStore = $true
      }
      continue
    }
    $out.Add($text)
  }
  if (-not $foundState) { $out.Add('CA_TRUST_STATE=' + (& $quote $State)) }
  if (-not $foundStore -and -not [string]::IsNullOrEmpty($Store)) { $out.Add('CA_TRUST_STORE=' + (& $quote $Store)) }
  $utf8Bom = New-Object System.Text.UTF8Encoding($true)
  $tmp = $script:StateFile + '.tmp.' + [Guid]::NewGuid().ToString('N')
  try {
    [System.IO.File]::WriteAllText($tmp, (($out -join "`r`n") + "`r`n"), $utf8Bom)
    Move-Item -LiteralPath $tmp -Destination $script:StateFile -Force
  } catch {
    try { Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue } catch {}
  }
}

function Get-StateValue {
  param([string]$Key, [string]$Default = '')
  if ($script:State.ContainsKey($Key)) {
    $value = [string]$script:State[$Key]
    if ($value.Length -gt 0) { return $value }
  }
  return $Default
}

function Initialize-State {
  $script:State = Read-InstallEnv -Path $script:StateFile
  $script:InstallKind = Get-StateValue -Key 'INSTALL_KIND'
  $script:SourceVersion = Get-StateValue -Key 'SOURCE_VERSION'
  $script:GlobalCliPath = Get-StateValue -Key 'GLOBAL_CLI_PATH'
  $script:ProjectName = Get-StateValue -Key 'PROJECT_NAME'
  $dataDir = Get-StateValue -Key 'CONNECTOR_DATA_DIR'
  if ($dataDir.Length -eq 0) { $dataDir = Get-StateValue -Key 'DATA_DIR' $script:DataDir }
  if (-not [IO.Path]::IsPathRooted($dataDir)) { $dataDir = Join-Path $script:InstallDir $dataDir }
  $script:DataDir = [IO.Path]::GetFullPath($dataDir)
  $script:ConfigPath = Join-Path $script:DataDir 'connector.json'
  $script:PatFile = Join-Path $script:DataDir 'secrets\pat.txt'
}

function Fail-Usage {
  param([string]$Message, [string]$NextStep = '运行 feedstock-connector help 查看用法。')
  [Console]::Error.WriteLine("错误：$Message")
  [Console]::Error.WriteLine("下一步：$NextStep")
  exit 2
}

function Fail-Runtime {
  param([string]$Message, [string]$NextStep = '请查看日志或重新运行连接器安装器。')
  [Console]::Error.WriteLine("错误：$Message")
  [Console]::Error.WriteLine("下一步：$NextStep")
  exit 1
}

function Require-ValidInstall {
  if (-not (Test-Path -LiteralPath $script:StateFile)) {
    Fail-Usage "不是有效的 feedstock 连接器安装目录（缺少 install.env）：$($script:InstallDir)" '请使用连接器安装器安装；若已安装，请检查安装目录是否正确。'
  }
  if ((Get-StateValue -Key 'INSTALL_FORMAT') -ne '1') {
    Fail-Usage "安装状态文件无效（INSTALL_FORMAT 必须为 1）：$($script:StateFile)" '请重新运行连接器安装器升级/修复安装。'
  }
  if ($script:InstallKind -ne 'windows') {
    Fail-Usage "安装状态缺少或包含非法的 INSTALL_KIND（需要 windows）：$($script:StateFile)" '请使用新版连接器安装器重新安装/升级。'
  }
  if (-not (Test-Path -LiteralPath $script:ControlCmd)) {
    Fail-Usage "缺少实例控制入口：$($script:ControlCmd)" '请重新运行连接器安装器恢复安装。'
  }
}

function Require-Configured {
  if (-not (Test-Path -LiteralPath $script:ConfigPath)) {
    Fail-Usage "连接器尚未完成 setup（缺少配置文件：$($script:ConfigPath)）" '请先完成配置：feedstock-connector setup'
  }
}

# ---------------------------------------------------------------------------
# Process helpers (tray app + connector pid; no Windows Service)
# ---------------------------------------------------------------------------

function Get-ConnectorCommandPatterns {
  $escapedConfig = [Management.Automation.WildcardPattern]::Escape($script:ConfigPath)
  return @('*server.js*', ('*' + $escapedConfig + '*'))
}

function Get-TrayCommandPatterns {
  $escapedTray = [Management.Automation.WildcardPattern]::Escape($script:TrayScript)
  $escapedInstall = [Management.Automation.WildcardPattern]::Escape($script:InstallDir)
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

function Stop-TrayProcess {
  Stop-ProcessFromPidFile -Path $script:TrayPid -ProcessName 'powershell.exe' -CommandPatterns (Get-TrayCommandPatterns)
  try {
    $trayPattern = '*' + [Management.Automation.WildcardPattern]::Escape($script:TrayScript) + '*'
    Get-CimInstance Win32_Process -Filter "Name = 'powershell.exe'" -ErrorAction SilentlyContinue |
      Where-Object { $_.CommandLine -and $_.CommandLine -like $trayPattern } |
      ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
  } catch {}
}

function Stop-ConnectorProcesses {
  Stop-ProcessFromPidFile -Path $script:TrayPid -ProcessName 'powershell.exe' -CommandPatterns (Get-TrayCommandPatterns)
  Stop-ProcessFromPidFile -Path $script:ConnectorPid -ProcessName 'node.exe' -CommandPatterns (Get-ConnectorCommandPatterns)
  try {
    $pattern = '*' + [Management.Automation.WildcardPattern]::Escape($script:ConfigPath) + '*'
    Get-CimInstance Win32_Process -Filter "Name = 'node.exe'" -ErrorAction SilentlyContinue |
      Where-Object { $_.CommandLine -and $_.CommandLine -like $pattern } |
      ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
  } catch {}
  try {
    $trayPattern = '*' + [Management.Automation.WildcardPattern]::Escape($script:TrayScript) + '*'
    Get-CimInstance Win32_Process -Filter "Name = 'powershell.exe'" -ErrorAction SilentlyContinue |
      Where-Object { $_.CommandLine -and $_.CommandLine -like $trayPattern } |
      ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
  } catch {}
}

function Get-RemainingProcessCount {
  $count = 0
  try {
    $pattern = '*' + [Management.Automation.WildcardPattern]::Escape($script:ConfigPath) + '*'
    $count += @(Get-CimInstance Win32_Process -Filter "Name = 'node.exe'" -ErrorAction SilentlyContinue |
      Where-Object { $_.CommandLine -and $_.CommandLine -like $pattern }).Count
  } catch {}
  try {
    $trayPattern = '*' + [Management.Automation.WildcardPattern]::Escape($script:TrayScript) + '*'
    $count += @(Get-CimInstance Win32_Process -Filter "Name = 'powershell.exe'" -ErrorAction SilentlyContinue |
      Where-Object { $_.CommandLine -and $_.CommandLine -like $trayPattern }).Count
  } catch {}
  return $count
}

function Get-ProcessState {
  if (-not (Test-Path -LiteralPath $script:ConnectorPid)) { return 'stopped' }
  $raw = Get-Content -LiteralPath $script:ConnectorPid -ErrorAction SilentlyContinue | Select-Object -First 1
  if (-not $raw) { return 'stopped' }
  $processId = 0
  if (-not [int]::TryParse(([string]$raw).Trim(), [ref]$processId)) { return 'stopped' }
  if ($processId -le 1) { return 'stopped' }
  $proc = Get-Process -Id $processId -ErrorAction SilentlyContinue
  if (-not $proc) { return 'stopped' }
  try {
    $info = Get-CimInstance Win32_Process -Filter "ProcessId = $processId" -ErrorAction SilentlyContinue
    if ($info -and $info.CommandLine -and ($info.CommandLine -notlike '*server.js*')) { return 'stopped' }
  } catch {}
  return 'running'
}

function Get-StartTimeout {
  param([string[]]$Arguments, [int]$Default)
  $timeout = $Default
  $index = 0
  while ($index -lt $Arguments.Count) {
    $arg = [string]$Arguments[$index]
    if ($arg -eq '--timeout') {
      if ($index + 1 -ge $Arguments.Count) { Fail-Usage '--timeout 需要秒数' '示例：feedstock-connector start --timeout 30' }
      $value = [string]$Arguments[$index + 1]
      $parsed = 0
      if (-not [int]::TryParse($value, [ref]$parsed)) { Fail-Usage "--timeout 需要正整数秒数：$value" '示例：feedstock-connector start --timeout 30' }
      $timeout = $parsed
      $index += 2
    } elseif ($arg -like '--timeout=*') {
      $value = $arg.Substring('--timeout='.Length)
      $parsed = 0
      if (-not [int]::TryParse($value, [ref]$parsed)) { Fail-Usage "--timeout 需要正整数秒数：$value" '示例：feedstock-connector start --timeout 30' }
      $timeout = $parsed
      $index += 1
    } else {
      Fail-Usage "未知参数：$arg" "运行 feedstock-connector $($script:CurrentCommand) --help 查看用法。"
    }
  }
  if ($timeout -lt 1 -or $timeout -gt 3600) {
    Fail-Usage "--timeout 必须在 1..3600 秒之间：$timeout" '示例：feedstock-connector start --timeout 30'
  }
  return $timeout
}

function Start-ConnectorService {
  param([int]$Timeout = 30)
  if (-not (Test-Path -LiteralPath $script:NodeExe)) { Fail-Runtime "缺少连接器 Node 运行时：$($script:NodeExe)" '请重新运行连接器安装器恢复安装。' }
  if (-not (Test-Path -LiteralPath $script:TrayScript)) { Fail-Runtime "缺少托盘程序：$($script:TrayScript)" '请重新运行连接器安装器恢复安装。' }
  Require-Configured
  if ((Get-ProcessState) -eq 'running') {
    [Console]::Out.WriteLine('连接器已在运行；数据目录已保留。')
    return $true
  }
  New-Item -ItemType Directory -Force -Path $script:LogDir | Out-Null
  # A stale tray process (without a running connector) would hold the tray mutex; stop it first.
  Stop-TrayProcess
  $powershellExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
  $trayArgs = '-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "' + $script:TrayScript + '" -InstallDir "' + $script:InstallDir + '"'
  Start-Process -FilePath $powershellExe -ArgumentList $trayArgs -WindowStyle Hidden -WorkingDirectory $script:InstallDir | Out-Null
  $deadline = (Get-Date).AddSeconds($Timeout)
  while ((Get-Date) -lt $deadline) {
    Start-Sleep -Milliseconds 500
    if ((Get-ProcessState) -eq 'running') {
      [Console]::Out.WriteLine('连接器已启动（托盘应用已在后台运行）。')
      [Console]::Out.WriteLine('下一步：feedstock-connector status')
      return $true
    }
  }
  [Console]::Error.WriteLine("错误：连接器在 $Timeout 秒内未启动。")
  [Console]::Error.WriteLine('下一步：查看日志：feedstock-connector logs --lines 100')
  return $false
}

function Stop-ConnectorService {
  $wasRunning = $false
  if ((Get-ProcessState) -eq 'running') { $wasRunning = $true }
  if (Test-Path -LiteralPath $script:TrayPid) { $wasRunning = $true }
  if ((Get-RemainingProcessCount) -gt 0) { $wasRunning = $true }
  Stop-ConnectorProcesses
  $deadline = (Get-Date).AddSeconds(15)
  while ((Get-Date) -lt $deadline) {
    $alive = $false
    if (Test-Path -LiteralPath $script:ConnectorPid) { $alive = $true }
    if ((Get-ProcessState) -eq 'running') { $alive = $true }
    if ((Get-RemainingProcessCount) -gt 0) { $alive = $true }
    if (-not $alive) { break }
    Start-Sleep -Milliseconds 300
  }
  if ((Get-ProcessState) -eq 'running' -or (Get-RemainingProcessCount) -gt 0) {
    [Console]::Error.WriteLine('错误：无法停止连接器进程。')
    [Console]::Error.WriteLine('下一步：请检查任务管理器后重试：feedstock-connector stop')
    return $false
  }
  if ($wasRunning) {
    [Console]::Out.WriteLine('连接器已停止；数据目录已保留：' + $script:DataDir)
  } else {
    [Console]::Out.WriteLine('连接器未运行；数据目录已保留：' + $script:DataDir)
  }
  return $true
}

# ---------------------------------------------------------------------------
# status / info
# ---------------------------------------------------------------------------

function Invoke-InstanceQuery {
  param([string]$Command, [bool]$Json)
  if (-not (Test-Path -LiteralPath $script:NodeExe)) { Fail-Runtime "缺少连接器 Node 运行时：$($script:NodeExe)" '请重新运行连接器安装器恢复安装。' }
  if (-not (Test-Path -LiteralPath $script:InstanceJs)) { Fail-Runtime "缺少状态查询组件：$($script:InstanceJs)" '请重新运行连接器安装器恢复安装。' }
  $state = Get-ProcessState
  $nodeArgs = @($script:InstanceJs, $Command, '--install-dir', $script:InstallDir, '--process-state', $state, '--install-kind', 'windows', '--source-version', $script:SourceVersion)
  if ($Json) { $nodeArgs += '--json' }
  & $script:NodeExe @nodeArgs
  $code = $LASTEXITCODE
  if ($null -eq $code) { $code = 1 }
  exit $code
}

# ---------------------------------------------------------------------------
# setup
# ---------------------------------------------------------------------------

function Get-SetupHelpText {
  return @'
feedstock-connector setup — 配置/重新配置当前连接器

用法:
  feedstock-connector setup [setup 参数...]

说明:
  - 如连接器正在运行会先停止；在数据目录上运行 setup；若配置前服务正在运行，成功后自动重启。
  - 参数原样透传给连接器 setup；以下路径/端口参数由实例控制入口管理，不能覆盖：
    --install-dir、--config、--secrets-dir、--storage-dir、--listen-port
  - 交互模式需要 TTY；自动化请显式传入 --non-interactive。

常用参数:
  --non-interactive                 非交互配置
  --username <用户>                 中心用户名（或 FEEDSTOCK_USERNAME）
  --password-file <文件>            从文件读取登录密码
  --ca-fingerprint <hex>            期望的部署 CA SHA-256 指纹
  --connector-id <uuid>             复用已有连接器
  --pat-file <文件>                 复用已有 PAT
  --help, -h                        显示本帮助

完整选项:
  <InstallDir>\app\feedstock-connector.cmd setup --help

下一步:
  启动服务：feedstock-connector start
  查看状态：feedstock-connector status
'@
}

function Invoke-Setup {
  param([string[]]$Arguments)
  $managed = @('--install-dir', '--config', '--secrets-dir', '--storage-dir', '--listen-port')
  $forwarded = @()
  $literalSeen = $false
  foreach ($arg in $Arguments) {
    $name = [string]$arg
    if (-not $literalSeen -and $name -eq '--') {
      # Consume the first literal `--` forwarded by the global CLI; it is not passed to cli.js.
      $literalSeen = $true
      continue
    }
    if ($name -like '--*=*') { $name = $name.Substring(0, $name.IndexOf('=')) }
    if ($managed -contains $name) {
      Fail-Usage "setup 参数 $arg 由实例控制入口管理（数据目录固定为 $($script:DataDir)，监听端口由安装器配置）" '请去掉该参数后重试：feedstock-connector setup'
    }
    $forwarded += [string]$arg
  }
  if ($forwarded -contains '--help' -or $forwarded -contains '-h') {
    # `setup -- --help`: show setup help instead of failing the interactive TTY requirement.
    Show-CommandHelp -Topic 'setup'
    exit 0
  }
  $nonInteractive = $forwarded -contains '--non-interactive'
  if (-not $nonInteractive) {
    if ([Console]::IsInputRedirected -or [Console]::IsOutputRedirected) {
      Fail-Usage '交互式 setup 需要 TTY；自动化请传入 --non-interactive 与所需参数（例如 --ca-fingerprint/--username/--password-file）' '示例：feedstock-connector setup --non-interactive --username <用户> --password-file <文件> --ca-fingerprint <指纹>'
    }
  }
  if (-not (Test-Path -LiteralPath $script:NodeExe)) { Fail-Runtime "缺少连接器 Node 运行时：$($script:NodeExe)" '请重新运行连接器安装器恢复安装。' }
  if (-not (Test-Path -LiteralPath $script:CliJs)) { Fail-Runtime "缺少连接器 CLI：$($script:CliJs)" '请重新运行连接器安装器恢复安装。' }
  $wasRunning = ((Get-ProcessState) -eq 'running') -or (Test-Path -LiteralPath $script:TrayPid)
  if ($wasRunning) {
    if (-not (Stop-ConnectorService)) { exit 1 }
  }
  $setupArgs = @($script:CliJs, 'setup', '--install-dir', $script:DataDir) + $forwarded
  & $script:NodeExe @setupArgs
  $code = $LASTEXITCODE
  if ($null -eq $code) { $code = 1 }
  if ($code -ne 0) {
    [Console]::Error.WriteLine("错误：setup 失败（退出码 $code）。")
    [Console]::Error.WriteLine('下一步：检查上面的错误信息并重新运行：feedstock-connector setup')
    exit $code
  }
  if ($wasRunning) {
    if (-not (Start-ConnectorService -Timeout 30)) { exit 1 }
    [Console]::Out.WriteLine('连接器已重新配置并重启。')
  } else {
    [Console]::Out.WriteLine('连接器已完成配置。')
    [Console]::Out.WriteLine('下一步：feedstock-connector start')
  }
  exit 0
}

# ---------------------------------------------------------------------------
# ingest
# ---------------------------------------------------------------------------

function Invoke-Ingest {
  param([string[]]$Arguments)
  if ($Arguments -contains '--help' -or $Arguments -contains '-h') {
    # `ingest -- --help`: show ingest help instead of treating --help as an unknown option.
    Show-CommandHelp -Topic 'ingest'
    exit 0
  }
  $request = ''
  $requestSet = $false
  $pat = ''
  $patSet = $false
  $patFile = ''
  $patFileSet = $false
  $literalSeen = $false
  $index = 0
  while ($index -lt $Arguments.Count) {
    $arg = [string]$Arguments[$index]
    if (-not $literalSeen -and $arg -eq '--') {
      # Consume the first literal `--` forwarded by the global CLI; it is not passed to cli.js.
      $literalSeen = $true
      $index += 1
      continue
    }
    if ($arg -eq '--request') {
      if ($index + 1 -ge $Arguments.Count) { Fail-Usage '--request 需要文件路径' '示例：feedstock-connector ingest --request request.json' }
      $request = [string]$Arguments[$index + 1]; $requestSet = $true; $index += 2
    } elseif ($arg -like '--request=*') {
      $request = $arg.Substring('--request='.Length); $requestSet = $true; $index += 1
    } elseif ($arg -eq '--pat-file') {
      if ($index + 1 -ge $Arguments.Count) { Fail-Usage '--pat-file 需要文件路径' '示例：feedstock-connector ingest --request request.json --pat-file pat.txt' }
      $patFile = [string]$Arguments[$index + 1]; $patFileSet = $true; $index += 2
    } elseif ($arg -like '--pat-file=*') {
      $patFile = $arg.Substring('--pat-file='.Length); $patFileSet = $true; $index += 1
    } elseif ($arg -eq '--pat') {
      if ($index + 1 -ge $Arguments.Count) { Fail-Usage '--pat 需要一个 PAT 值' '更推荐使用 --pat-file 或默认的 data\secrets\pat.txt。' }
      $pat = [string]$Arguments[$index + 1]; $patSet = $true; $index += 2
    } elseif ($arg -like '--pat=*') {
      $pat = $arg.Substring('--pat='.Length); $patSet = $true; $index += 1
    } elseif ($arg -eq '--config' -or $arg -like '--config=*') {
      Fail-Usage 'ingest 的 --config 由实例控制入口管理' '请去掉 --config 后重试：feedstock-connector ingest --request <文件>'
    } else {
      Fail-Usage "ingest 未知参数：$arg" '运行 feedstock-connector ingest --help 查看用法。'
    }
  }
  if (-not $requestSet -or $request.Length -eq 0) {
    Fail-Usage 'ingest 需要 --request <请求 JSON 文件>（或 - 从 stdin 读取）' '示例：feedstock-connector ingest --request request.json'
  }
  if ($request -ne '-' -and -not (Test-Path -LiteralPath $request)) {
    Fail-Runtime "接入请求文件不存在：$request" '请检查路径后重试：feedstock-connector ingest --request <文件>'
  }
  if (-not (Test-Path -LiteralPath $script:NodeExe)) { Fail-Runtime "缺少连接器 Node 运行时：$($script:NodeExe)" '请重新运行连接器安装器恢复安装。' }
  if (-not (Test-Path -LiteralPath $script:CliJs)) { Fail-Runtime "缺少连接器 CLI：$($script:CliJs)" '请重新运行连接器安装器恢复安装。' }
  Require-Configured
  $ingestArgs = @($script:CliJs, 'ingest', '--config', $script:ConfigPath, '--request', $request)
  if ($patSet) { $ingestArgs += @('--pat', $pat) }
  if ($patFileSet) {
    if (-not (Test-Path -LiteralPath $patFile)) { Fail-Usage "PAT 文件不存在：$patFile" '请先完成 setup，或使用 --pat-file 指定存在的 PAT 文件。' }
    $ingestArgs += @('--pat-file', $patFile)
  } elseif (-not $patSet) {
    if (-not (Test-Path -LiteralPath $script:PatFile)) { Fail-Usage "未找到 PAT 文件：$($script:PatFile)" '请先完成 setup，或使用 --pat-file 指定 PAT 文件。' }
    $ingestArgs += @('--pat-file', $script:PatFile)
  }
  & $script:NodeExe @ingestArgs
  $code = $LASTEXITCODE
  if ($null -eq $code) { $code = 1 }
  exit $code
}

# ---------------------------------------------------------------------------
# download
# ---------------------------------------------------------------------------

function Invoke-Download {
  param([string[]]$Arguments, [bool]$Json)
  if ($Arguments -contains '--help' -or $Arguments -contains '-h') {
    # `download -- --help`: show download help instead of treating --help as an unknown option.
    Show-CommandHelp -Topic 'download'
    exit 0
  }
  $projectId = ''
  $fileId = ''
  $out = ''
  $force = $false
  $sawProject = $false
  $sawFile = $false
  $sawOut = $false
  $index = 0
  while ($index -lt $Arguments.Count) {
    $arg = [string]$Arguments[$index]
    if ($arg -eq '--project-id') {
      if ($index + 1 -ge $Arguments.Count) { Fail-Usage '--project-id 需要一个 UUID' '示例：feedstock-connector download --project-id <uuid> --file-id <uuid> --out <路径>' }
      $v = [string]$Arguments[$index + 1]
      if ([string]::IsNullOrEmpty($v) -or $v.StartsWith('--')) { Fail-Usage '--project-id 需要一个 UUID' '示例：feedstock-connector download --project-id <uuid> --file-id <uuid> --out <路径>' }
      $projectId = $v; $sawProject = $true; $index += 2
    } elseif ($arg -like '--project-id=*') {
      $projectId = $arg.Substring('--project-id='.Length)
      if ([string]::IsNullOrEmpty($projectId)) { Fail-Usage '--project-id 不能为空' '示例：feedstock-connector download --project-id <uuid> --file-id <uuid> --out <路径>' }
      $sawProject = $true; $index += 1
    } elseif ($arg -eq '--file-id') {
      if ($index + 1 -ge $Arguments.Count) { Fail-Usage '--file-id 需要一个 UUID' '示例：feedstock-connector download --project-id <uuid> --file-id <uuid> --out <路径>' }
      $v = [string]$Arguments[$index + 1]
      if ([string]::IsNullOrEmpty($v) -or $v.StartsWith('--')) { Fail-Usage '--file-id 需要一个 UUID' '示例：feedstock-connector download --project-id <uuid> --file-id <uuid> --out <路径>' }
      $fileId = $v; $sawFile = $true; $index += 2
    } elseif ($arg -like '--file-id=*') {
      $fileId = $arg.Substring('--file-id='.Length)
      if ([string]::IsNullOrEmpty($fileId)) { Fail-Usage '--file-id 不能为空' '示例：feedstock-connector download --project-id <uuid> --file-id <uuid> --out <路径>' }
      $sawFile = $true; $index += 1
    } elseif ($arg -eq '--out') {
      if ($index + 1 -ge $Arguments.Count) { Fail-Usage '--out 需要一个文件路径' '示例：feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md' }
      $v = [string]$Arguments[$index + 1]
      if ([string]::IsNullOrEmpty($v) -or $v.StartsWith('--')) { Fail-Usage '--out 需要一个文件路径' '示例：feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md' }
      $out = $v; $sawOut = $true; $index += 2
    } elseif ($arg -like '--out=*') {
      $out = $arg.Substring('--out='.Length)
      if ([string]::IsNullOrEmpty($out)) { Fail-Usage '--out 必须是非空文件路径' '示例：feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md' }
      $sawOut = $true; $index += 1
    } elseif ($arg -eq '--force') {
      $force = $true; $index += 1
    } elseif ($arg.StartsWith('-')) {
      Fail-Usage "download 未知参数：$arg" '运行 feedstock-connector download --help 查看用法。'
    } else {
      Fail-Usage "download 不接受位置参数：$arg" '运行 feedstock-connector download --help 查看用法。'
    }
  }
  if (-not $sawProject) { Fail-Usage 'download 需要 --project-id <uuid>' '运行 feedstock-connector download --help 查看用法。' }
  if (-not $sawFile) { Fail-Usage 'download 需要 --file-id <uuid>' '运行 feedstock-connector download --help 查看用法。' }
  if (-not $sawOut) { Fail-Usage 'download 需要 --out <目标文件路径>' '运行 feedstock-connector download --help 查看用法。' }
  $uuidPattern = '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
  if ($projectId -notmatch $uuidPattern -or $fileId -notmatch $uuidPattern) {
    Fail-Usage 'download 的项目/文件 ID 必须是 UUID' '请传入合法的 UUID 后重试：feedstock-connector download --help'
  }
  if ($out -match '[\x00-\x1f]') {
    Fail-Usage 'download --out 包含不允许的控制字符' '请改用不含控制字符的文件路径后重试。'
  }
  if ($out -eq '.' -or $out -eq '..' -or $out.EndsWith('/') -or $out.EndsWith('\')) {
    Fail-Usage "--out 必须是文件路径（不能是目录或以分隔符结尾）：$out" '请将 --out 改为具体文件路径后重试。'
  }
  $leaf = [System.IO.Path]::GetFileName($out)
  if ([string]::IsNullOrEmpty($leaf) -or $leaf -eq '.' -or $leaf -eq '..') {
    Fail-Usage "--out 必须是文件路径（不能是目录）：$out" '请将 --out 改为具体文件路径后重试。'
  }
  $target = $out
  if (-not [System.IO.Path]::IsPathRooted($out)) {
    $target = [System.IO.Path]::GetFullPath((Join-Path (Get-Location).Path $out))
  } else {
    $target = [System.IO.Path]::GetFullPath($out)
  }

  # Local target preconditions (same rules as the runtime download command).
  $item = $null
  try { $item = Get-Item -LiteralPath $target -Force -ErrorAction Stop } catch { $item = $null }
  if ($null -ne $item) {
    $isReparse = (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0)
    $isDir = [bool]$item.PSIsContainer
    if ($isDir -and -not $isReparse) { Fail-Runtime "目标路径是目录，无法保存文件：$target" '请将 --out 改为具体文件路径后重试。' }
    if (-not $isDir -and -not $isReparse -and -not ($item -is [System.IO.FileInfo])) { Fail-Runtime "目标路径不是普通文件：$target" '请更换目标路径后重试。' }
    if (-not $force) { Fail-Runtime "目标文件已存在：$target" '如需覆盖请加 --force 后重试：feedstock-connector download ... --out <路径> --force' }
  }

  Require-Configured
  if ((Get-ProcessState) -ne 'running') {
    Fail-Runtime '连接器未运行；无法下载文件' '请先启动连接器：feedstock-connector start'
  }
  if (-not (Test-Path -LiteralPath $script:NodeExe)) { Fail-Runtime "缺少连接器 Node 运行时：$($script:NodeExe)" '请重新运行连接器安装器恢复安装。' }
  if (-not (Test-Path -LiteralPath $script:CliJs)) { Fail-Runtime "缺少连接器 CLI：$($script:CliJs)" '请重新运行连接器安装器恢复安装。' }
  $downloadArgs = @($script:CliJs, 'download', '--config', $script:ConfigPath, '--project-id', $projectId, '--file-id', $fileId, '--out', $target)
  if ($force) { $downloadArgs += '--force' }
  if ($Json) { $downloadArgs += '--json' }
  & $script:NodeExe @downloadArgs
  $code = $LASTEXITCODE
  if ($null -eq $code) { $code = 1 }
  exit $code
}

# ---------------------------------------------------------------------------
# mcp config（离线；不启动托盘/连接器）
# ---------------------------------------------------------------------------

function Invoke-McpConfig {
  param([string[]]$Arguments, [bool]$Json)
  if ($Arguments -contains '--help' -or $Arguments -contains '-h') {
    Show-CommandHelp -Topic 'mcp'
    exit 0
  }
  if ($Arguments.Count -eq 0) { Fail-Usage 'mcp 需要子命令 config' '示例：feedstock-connector mcp config [--client | --json]' }
  if ([string]$Arguments[0] -ne 'config') { Fail-Usage "mcp 未知子命令：$($Arguments[0])" '示例：feedstock-connector mcp config [--client | --json]' }
  $clientMode = $false
  if ($Arguments.Count -gt 1) {
    if ([string]$Arguments[1] -eq '--client') { $clientMode = $true }
    else { Fail-Usage "mcp config 未知参数：$($Arguments[1])" '运行 feedstock-connector mcp --help 查看用法。' }
  }
  if ($Arguments.Count -gt 2) { Fail-Usage "mcp config 未知参数：$($Arguments[2])" '运行 feedstock-connector mcp --help 查看用法。' }
  if ($clientMode -and $Json) {
    Fail-Usage 'mcp config 不能同时使用 --client 与 --json' '请只选择一种输出方式：--client 可直接粘贴到本机客户端，--json 用于诊断/自动化。'
  }
  Require-Configured

  $patNext = '请先完成配置（feedstock-connector setup），或检查数据目录下的 secrets\pat.txt。'
  if (-not (Test-Path -LiteralPath $script:PatFile -PathType Leaf)) {
    Fail-Usage "未找到可用的 PAT 文件：$($script:PatFile)" $patNext
  }
  $patBytes = $null
  try {
    $patBytes = [System.IO.File]::ReadAllBytes($script:PatFile)
  } catch {
    Fail-Usage "未找到可用的 PAT 文件：$($script:PatFile)" $patNext
  }
  if ($patBytes.Length -gt 8192) {
    Fail-Usage "PAT 文件内容无效（文件过大）：$($script:PatFile)" '请重新完成配置：feedstock-connector setup'
  }
  $patRaw = ''
  try {
    $strictUtf8 = New-Object System.Text.UTF8Encoding($false, $true)
    $patRaw = $strictUtf8.GetString($patBytes)
  } catch {
    Fail-Usage "PAT 文件内容无效（应为单个不含空白或控制字符的令牌）：$($script:PatFile)" '请重新完成配置：feedstock-connector setup'
  }
  $pat = $patRaw.Trim()
  if ($pat.Length -eq 0) { Fail-Usage "PAT 文件内容为空：$($script:PatFile)" $patNext }
  if ([System.Text.Encoding]::UTF8.GetByteCount($pat) -gt 4096) {
    Fail-Usage "PAT 文件内容无效（令牌超过 4096 字节）：$($script:PatFile)" '请重新完成配置：feedstock-connector setup'
  }
  foreach ($ch in $pat.ToCharArray()) {
    $codePoint = [int]$ch
    if ([char]::IsWhiteSpace($ch) -or $codePoint -le 31 -or ($codePoint -ge 127 -and $codePoint -le 159)) {
      Fail-Usage "PAT 文件内容无效（应为单个不含空白或控制字符的令牌）：$($script:PatFile)" '请重新完成配置：feedstock-connector setup'
    }
  }

  $cfg = $null
  try {
    $cfg = Get-Content -LiteralPath $script:ConfigPath -Raw -Encoding UTF8 | ConvertFrom-Json
  } catch {
    Fail-Usage "连接器配置无法解析：$($script:ConfigPath)" '请重新运行：feedstock-connector setup'
  }
  if ($null -eq $cfg) { Fail-Usage "连接器配置无法解析：$($script:ConfigPath)" '请重新运行：feedstock-connector setup' }

  $port = 0
  $candidate = 0
  if ($null -ne $cfg.listen_port -and [int]::TryParse([string]$cfg.listen_port, [ref]$candidate) -and $candidate -ge 1 -and $candidate -le 65535) {
    $port = $candidate
  }
  if ($port -eq 0) {
    $envPort = Get-StateValue -Key 'CONNECTOR_PORT' ''
    $candidate = 0
    if ([int]::TryParse([string]$envPort, [ref]$candidate) -and $candidate -ge 1 -and $candidate -le 65535) { $port = $candidate }
  }
  if ($port -eq 0) { $port = 9044 }
  # 本地 MCP 走独立的 HTTP 回环端口：connector.json 的 mcp_listen_port > listen_port + 1。
  $mcpPort = 0
  if ($null -ne $cfg.mcp_listen_port) {
    $mcpText = ([string]$cfg.mcp_listen_port).Trim()
    if ($mcpText.Length -gt 0) {
      $mcpCandidate = 0
      if (-not [int]::TryParse($mcpText, [ref]$mcpCandidate) -or $mcpCandidate -lt 1 -or $mcpCandidate -gt 65535) {
        Fail-Usage "连接器配置无效：mcp_listen_port 必须是 1..65535 的整数：$mcpText" '请修改 data\connector.json 后重试，或重新运行 feedstock-connector setup。'
      }
      if ($mcpCandidate -eq $port) {
        Fail-Usage "连接器配置无效：mcp_listen_port 不能与 listen_port 相同（$port）" '请修改 data\connector.json 后重试，或重新运行 feedstock-connector setup。'
      }
      $mcpPort = $mcpCandidate
    }
  }
  if ($mcpPort -eq 0) {
    if ($port -ge 65535) {
      Fail-Usage '连接器配置无效：listen_port=65535 时必须显式设置 mcp_listen_port' '请修改 data\connector.json 后重试，或重新运行 feedstock-connector setup。'
    }
    $mcpPort = $port + 1
  }
  $url = "http://127.0.0.1:$mcpPort/mcp"

  $caFile = $null
  $caFp = $null
  $caRaw = ''
  if ($null -ne $cfg.ca_cert_file) { $caRaw = [string]$cfg.ca_cert_file }
  if ($caRaw.Length -gt 0) {
    $caHost = $caRaw
    if ($caRaw -eq '/data') { $caHost = $script:DataDir }
    elseif ($caRaw.StartsWith('/data/')) { $caHost = Join-Path $script:DataDir ($caRaw.Substring(6)) }
    elseif (-not [System.IO.Path]::IsPathRooted($caRaw)) { $caHost = Join-Path $script:DataDir $caRaw }
    if (Test-Path -LiteralPath $caHost -PathType Leaf) {
      # ca_file/ca_fingerprint 仅在 CA 文件可读时输出；读取失败按不可用处理为 null。
      $pem = $null
      try {
        $pem = [System.IO.File]::ReadAllText($caHost, [System.Text.Encoding]::UTF8)
        $caFile = $caHost
      } catch {
        $caFile = $null
        $caFp = $null
      }
      if ($null -ne $pem) {
        try {
          $beginMarker = '-----BEGIN ' + 'CERTIFICATE-----'
          $endMarker = '-----END ' + 'CERTIFICATE-----'
          $pemPattern = [regex]::Escape($beginMarker) + '\s*([\s\S]*?)\s*' + [regex]::Escape($endMarker)
          $m = [regex]::Match($pem, $pemPattern)
          if ($m.Success) {
            $b64 = ($m.Groups[1].Value -replace '\s', '')
            $der = [Convert]::FromBase64String($b64)
            $sha = [System.Security.Cryptography.SHA256]::Create()
            $hashBytes = $sha.ComputeHash($der)
            $caFp = -join ($hashBytes | ForEach-Object { $_.ToString('x2') })
          }
        } catch {
          $caFp = $null
        }
      }
    }
  }

  $dataDir = $script:DataDir
  $downloadCommand = 'feedstock-connector-download --project-id <uuid> --file-id <uuid> --out <path>'
  $instructions = '本地 MCP（HTTP 回环，无需 CA）：检索/详情/申请走 MCP；下载请在本机运行 feedstock-connector-download；如需浏览器/HTTPS 客户端信任部署 CA，可运行 feedstock-connector ca trust；仅同主机本地使用。'
  $serverEntry = [ordered]@{
    url = $url
    headers = [ordered]@{ Authorization = "Bearer $pat" }
  }
  $serverMap = [ordered]@{ feedstock_mcp = $serverEntry }

  if ($clientMode) {
    $clientDoc = [ordered]@{ mcpServers = $serverMap }
    [Console]::Out.WriteLine(($clientDoc | ConvertTo-Json -Depth 8))
    exit 0
  }

  if ($Json) {
    $doc = [ordered]@{
      transport = 'streamable-http'
      url = $url
      headers = [ordered]@{ Authorization = "Bearer $pat" }
      ca_file = $caFile
      ca_fingerprint = $caFp
      data_dir = $dataDir
      download_command = $downloadCommand
      mcpServers = $serverMap
      instructions = $instructions
    }
    [Console]::Out.WriteLine(($doc | ConvertTo-Json -Depth 8))
    exit 0
  }

  [Console]::Out.WriteLine('feedstock 本地 MCP 配置（仅同主机本地使用）')
  [Console]::Out.WriteLine("  MCP 地址:      $url")
  [Console]::Out.WriteLine("  MCP 端口:      $mcpPort（仅 127.0.0.1；Host 白名单 127.0.0.1/localhost/[::1]:$mcpPort）")
  [Console]::Out.WriteLine('  传输方式:      streamable-http（明文 HTTP 回环，无需 CA）')
  [Console]::Out.WriteLine("  Authorization: Bearer $pat")
  [Console]::Out.WriteLine('  PAT（敏感）:   上述 Authorization 含数据源账户 PAT 明文；请勿写入日志或提交仓库。')
  if ($null -ne $caFile) { [Console]::Out.WriteLine("  CA 文件:       $caFile") } else { [Console]::Out.WriteLine('  CA 文件:       系统信任（未配置文件型 CA，或 CA 文件不存在）') }
  if ($null -ne $caFp) { [Console]::Out.WriteLine("  CA 指纹:       $caFp") } else { [Console]::Out.WriteLine('  CA 指纹:       （无法计算）') }
  [Console]::Out.WriteLine("  数据目录:      $dataDir")
  [Console]::Out.WriteLine("  下载命令:      $downloadCommand")
  [Console]::Out.WriteLine('  mcpServers 示例（可直接粘贴到本机 MCP 客户端）:')
  $example = [ordered]@{ mcpServers = $serverMap }
  [Console]::Out.WriteLine(($example | ConvertTo-Json -Depth 8))
  [Console]::Out.WriteLine('  提示: 运行 feedstock-connector mcp config --client 可直接输出上述纯 JSON（stdout 无其他内容）。')
  [Console]::Out.WriteLine("  说明:          $instructions")
  [Console]::Out.WriteLine('  提示: MCP 走明文 HTTP 回环，无需 CA；如需浏览器/HTTPS 客户端信任部署 CA，可运行 feedstock-connector ca trust。')
  [Console]::Out.WriteLine('  提示: 输出含敏感 PAT，请勿写入日志或提交仓库；PAT 过期/撤销需重新运行 feedstock-connector setup。')
  exit 0
}

# ---------------------------------------------------------------------------
# ca download / ca trust（宿主侧获取/导出/信任部署 CA；不要求连接器运行）
# ---------------------------------------------------------------------------

function Get-FirstPemCertificate {
  param([string]$Path)
  if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return $null }
  try {
    $rawText = [System.IO.File]::ReadAllText($Path)
    $pemBegin = '-----BEGIN ' + 'CERTIFICATE-----'
    $pemEnd = '-----END ' + 'CERTIFICATE-----'
    $match = [regex]::Match($rawText, [regex]::Escape($pemBegin) + '\s*([A-Za-z0-9+/=\r\n]+?)\s*' + [regex]::Escape($pemEnd))
    if (-not $match.Success) { return $null }
    $b64 = ($match.Groups[1].Value -replace '\s', '')
    $bytes = [Convert]::FromBase64String($b64)
    return (New-Object System.Security.Cryptography.X509Certificates.X509Certificate2 -ArgumentList (,$bytes))
  } catch {
    return $null
  }
}

function Get-CaSha256Hex {
  param([System.Security.Cryptography.X509Certificates.X509Certificate2]$Cert)
  $sha = [System.Security.Cryptography.SHA256]::Create()
  try {
    $hash = $sha.ComputeHash($Cert.RawData)
    return (($hash | ForEach-Object { $_.ToString('x2') }) -join '')
  } finally {
    $sha.Dispose()
  }
}

function Test-IsTrustAdministrator {
  try {
    $identity = [System.Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object System.Security.Principal.WindowsPrincipal($identity)
    return $principal.IsInRole([System.Security.Principal.WindowsBuiltInRole]::Administrator)
  } catch {
    return $false
  }
}

function Test-WindowsCertInStore {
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
  $elevated = Test-IsTrustAdministrator
  $manual = if ($elevated) { 'certutil -addstore Root "' + $CaFile + '"' } else { 'certutil -user -addstore Root "' + $CaFile + '"' }
  $result = @{ Trusted = $false; Store = ''; Manual = $manual; Detail = '' }
  $cert = Get-FirstPemCertificate -Path $CaFile
  if ($null -eq $cert) {
    $result.Detail = 'CA 文件无效（无法解析证书）'
    return $result
  }
  $thumb = $cert.Thumbprint.ToUpperInvariant()
  if (Test-WindowsCertInStore -Thumbprint $thumb -Location 'CurrentUser') {
    $result.Trusted = $true
    $result.Store = 'CurrentUser\Root'
    return $result
  }
  if (Test-WindowsCertInStore -Thumbprint $thumb -Location 'LocalMachine') {
    $result.Trusted = $true
    $result.Store = 'LocalMachine\Root'
    return $result
  }
  $result.Detail = '部署 CA 不在 CurrentUser\Root 或 LocalMachine\Root 中'
  return $result
}

function Install-WindowsSystemTrust {
  param([string]$CaFile)
  $elevated = Test-IsTrustAdministrator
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

function Get-InstanceCa {
  param([switch]$PersistCenter)
  $cfgPath = Join-Path $script:DataDir 'connector.json'
  if (-not (Test-Path -LiteralPath $cfgPath -PathType Leaf)) {
    Fail-Usage "连接器尚未完成 setup（缺少配置文件：$cfgPath）" '请先完成配置：feedstock-connector setup'
  }
  $localCa = Join-Path $script:DataDir 'secrets\ca.crt'
  if (Test-Path -LiteralPath $localCa -PathType Leaf) {
    $rawBytes = [System.IO.File]::ReadAllBytes($localCa)
    if ($rawBytes.Length -eq 0) {
      Fail-Usage "本地 CA 文件为空：$localCa" '请重新运行 feedstock-connector setup 或放入有效的部署 CA。'
    }
    $localText = [System.Text.Encoding]::UTF8.GetString($rawBytes)
    if ($localText.IndexOf('PRIVATE KEY', [System.StringComparison]::Ordinal) -ge 0) {
      Fail-Usage "本地 CA 文件包含私钥标记；拒绝处理：$localCa" '请只放入部署 CA 证书（PEM）；私钥不应位于 ca.crt。'
    }
    $cert = Get-FirstPemCertificate -Path $localCa
    if ($null -eq $cert) {
      Fail-Usage "本地 CA 文件无效（无法解析部署 CA 证书）：$localCa" '请重新运行 feedstock-connector setup 或放入有效的部署 CA。'
    }
    return @{ Source = 'instance'; File = $localCa; Fingerprint = (Get-CaSha256Hex -Cert $cert); Bytes = [long]$rawBytes.Length }
  }

  if (-not (Test-Path -LiteralPath $script:NodeExe -PathType Leaf)) {
    Fail-Usage "缺少连接器 Node 运行时：$($script:NodeExe)；无法从中心获取部署 CA" "请重新运行连接器安装器恢复运行时，或把部署 CA 放到 $localCa 后重试。"
  }
  $cfg = $null
  try {
    $cfg = Get-Content -LiteralPath $cfgPath -Raw -ErrorAction Stop | ConvertFrom-Json
  } catch {
    Fail-Usage "连接器配置无法解析：$cfgPath" '请重新运行 feedstock-connector setup。'
  }
  $center = ''
  if ($null -ne $cfg.center_url) { $center = ([string]$cfg.center_url).Trim() }
  if ([string]::IsNullOrEmpty($center) -or (-not $center.StartsWith('https://', [System.StringComparison]::OrdinalIgnoreCase))) {
    Fail-Usage "本地 CA 文件缺失（$localCa），且实例未配置有效的 HTTPS 中心地址（connector.json center_url）" "请重新运行 feedstock-connector setup，或把部署 CA 放到 $localCa 后重试。"
  }
  $center = $center.TrimEnd('/')
  $caTls = ''
  if ($null -ne $cfg.ca_cert_file -and -not [string]::IsNullOrWhiteSpace([string]$cfg.ca_cert_file)) {
    $candidate = [string]$cfg.ca_cert_file
    if (Test-Path -LiteralPath $candidate -PathType Leaf) { $caTls = $candidate }
  }
  $tmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ('feedstock-ca-' + [Guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory -Force -Path $tmpDir | Out-Null
  $script:CaTmpDir = $tmpDir
  $bodyPath = Join-Path $tmpDir 'ca.crt'
  $headersPath = Join-Path $tmpDir 'headers.txt'
  $jsPath = Join-Path $tmpDir 'fetch-ca.cjs'
  $fetchScript = @'
'use strict';
const https = require('node:https');
const fs = require('node:fs');
const [url, bodyPath, headersPath, caPath] = process.argv.slice(2);
const options = { timeout: 20000 };
if (caPath) {
  try { options.ca = fs.readFileSync(caPath); } catch { process.exit(1); }
}
const req = https.get(url, options, (res) => {
  const chunks = [];
  res.on('data', (chunk) => chunks.push(chunk));
  res.on('end', () => {
    if (res.statusCode !== 200) process.exit(2);
    try {
      fs.writeFileSync(bodyPath, Buffer.concat(chunks));
      const raw = res.headers['x-feedstock-ca-sha256'];
      const fp = Array.isArray(raw) ? (raw[0] || '') : (raw || '');
      fs.writeFileSync(headersPath, 'X-Feedstock-CA-SHA256: ' + fp + '\n');
    } catch { process.exit(1); }
    process.exit(0);
  });
});
req.on('timeout', () => { req.destroy(); process.exit(1); });
req.on('error', () => process.exit(1));
'@
  [System.IO.File]::WriteAllText($jsPath, $fetchScript, (New-Object System.Text.UTF8Encoding($false)))
  $fetchArgs = @($jsPath, ($center + '/api/v1/ca'), $bodyPath, $headersPath, $caTls)
  $rc = 1
  try {
    & $script:NodeExe @fetchArgs 2>$null | Out-Null
    $rc = $LASTEXITCODE
  } catch {
    $rc = 1
  }
  if ($null -eq $rc) { $rc = 1 }
  if ($rc -ne 0 -or -not (Test-Path -LiteralPath $bodyPath -PathType Leaf)) {
    Fail-Usage "从中心获取部署 CA 失败：$center/api/v1/ca（TLS 校验或网络不可达）" '请确认中心可达且本机信任其 TLS（实例 CA 或系统信任）；也可先把部署 CA 放到 <data>\secrets\ca.crt 后重试。'
  }
  $headerText = ''
  try { $headerText = [System.IO.File]::ReadAllText($headersPath) } catch { $headerText = '' }
  $headerMatch = [regex]::Match($headerText, '(?im)^X-Feedstock-CA-SHA256:\s*([0-9a-fA-F]{64})\s*$')
  if (-not $headerMatch.Success) {
    Fail-Usage '中心 CA 响应缺少或包含无效的 X-Feedstock-CA-SHA256 指纹响应头；拒绝信任' '请确认中心版本包含部署 CA 接口（GET /api/v1/ca）后重试。'
  }
  $hdr = $headerMatch.Groups[1].Value.ToLowerInvariant()
  $bodyBytes = [System.IO.File]::ReadAllBytes($bodyPath)
  if ($bodyBytes.Length -eq 0) {
    Fail-Usage '中心返回的部署 CA 为空；拒绝信任' '请确认中心部署 CA 配置后重试。'
  }
  $bodyText = [System.Text.Encoding]::UTF8.GetString($bodyBytes)
  if ($bodyText.IndexOf('PRIVATE KEY', [System.StringComparison]::Ordinal) -ge 0) {
    Fail-Usage '中心返回内容包含私钥标记；拒绝信任' '请检查中心部署 CA 配置；不要返回私钥。'
  }
  $bodyCert = Get-FirstPemCertificate -Path $bodyPath
  if ($null -eq $bodyCert) {
    Fail-Usage '中心返回的部署 CA 无效（无法解析证书）；拒绝信任' '请确认中心部署 CA 配置后重试。'
  }
  $fp = Get-CaSha256Hex -Cert $bodyCert
  if ($fp -ne $hdr) {
    Fail-Usage "中心 CA 响应头中的指纹与响应体证书独立计算结果不一致；拒绝信任（期望 $hdr，实际 $fp）" '请确认中心与响应未被篡改，或改从本地 CA 文件获取。'
  }
  if ($PersistCenter) {
    # ca trust 从中心获取的 CA 保存到 <data>\deployment-ca.crt（稳定路径，不覆盖 secrets\ca.crt），
    # 使失败/拒绝/EOF 时的手工命令与 JSON ca_file 在进程退出后仍可用。
    $stable = Join-Path $script:DataDir 'deployment-ca.crt'
    if (Test-Path -LiteralPath $stable -PathType Container) {
      Fail-Usage "稳定 CA 路径是目录，无法保存：$stable" '请移除该目录后重试。'
    }
    $stableTmp = Join-Path $script:DataDir ('.deployment-ca.' + [Guid]::NewGuid().ToString('N'))
    try {
      [System.IO.File]::WriteAllBytes($stableTmp, $bodyBytes)
      Move-Item -LiteralPath $stableTmp -Destination $stable -Force -ErrorAction Stop
    } catch {
      try { Remove-Item -LiteralPath $stableTmp -Force -ErrorAction SilentlyContinue } catch {}
      Fail-Usage "无法保存稳定 CA 副本：$stable" '请检查数据目录权限与磁盘空间后重试。'
    }
    return @{ Source = 'center'; File = $stable; Fingerprint = $fp; Bytes = [long]$bodyBytes.Length; Center = $center }
  }
  return @{ Source = 'center'; File = $bodyPath; Fingerprint = $fp; Bytes = [long]$bodyBytes.Length; Center = $center }
}

function Write-CaTrustResult {
  param(
    [bool]$Json,
    [string]$CaFile,
    [string]$Fingerprint,
    [string]$Platform,
    [bool]$Trusted,
    [string]$Action,
    [string]$Store,
    [string]$ManualCommand,
    [string]$Message
  )
  $manualValue = $null
  if (-not [string]::IsNullOrEmpty($ManualCommand)) { $manualValue = $ManualCommand }
  $envState = 'not_installed'
  if ($Action -eq 'already_trusted') { $envState = 'trusted' }
  elseif ($Action -eq 'installed') { $envState = 'installed' }
  Update-InstallEnvTrust -State $envState -Store $Store
  if ($Json) {
    $doc = [ordered]@{
      ca_file = $CaFile
      ca_fingerprint = $Fingerprint
      platform = $Platform
      trusted = $Trusted
      action = $Action
      store = $Store
      manual_command = $manualValue
      message = $Message
    }
    [Console]::Out.WriteLine(($doc | ConvertTo-Json -Compress))
    return
  }
  if ($Action -eq 'already_trusted') {
    [Console]::Out.WriteLine("部署 CA 已受系统信任（$Store），无需安装。")
  } elseif ($Action -eq 'installed') {
    [Console]::Out.WriteLine("部署 CA 已安装到系统受信任根证书存储（$Store）。")
  } else {
    [Console]::Error.WriteLine("错误：$Message")
    if (-not [string]::IsNullOrEmpty($ManualCommand)) { [Console]::Error.WriteLine("手工命令: $ManualCommand") }
  }
}

function Invoke-CaDownload {
  param([string[]]$Arguments, [bool]$Json)
  $out = ''
  $sawOut = $false
  $force = $false
  $index = 0
  while ($index -lt $Arguments.Count) {
    $arg = [string]$Arguments[$index]
    if ($arg -eq '--out') {
      if ($index + 1 -ge $Arguments.Count) { Fail-Usage 'ca download --out 需要一个文件路径' '示例：feedstock-connector ca download --out .\feedstock-deployment-ca.crt' }
      $v = [string]$Arguments[$index + 1]
      if ([string]::IsNullOrEmpty($v) -or $v.StartsWith('--')) { Fail-Usage 'ca download --out 需要一个文件路径' '示例：feedstock-connector ca download --out .\feedstock-deployment-ca.crt' }
      $out = $v; $sawOut = $true; $index += 2
    } elseif ($arg -like '--out=*') {
      $out = $arg.Substring('--out='.Length)
      if ([string]::IsNullOrEmpty($out)) { Fail-Usage 'ca download --out 必须是非空文件路径' '示例：feedstock-connector ca download --out .\feedstock-deployment-ca.crt' }
      $sawOut = $true; $index += 1
    } elseif ($arg -eq '--force') {
      $force = $true; $index += 1
    } else {
      Fail-Usage "ca download 未知参数：$arg" '运行 feedstock-connector ca --help 查看用法。'
    }
  }
  if ($sawOut) {
    if ($out.IndexOfAny([char[]]@([char]0, [char]10, [char]13)) -ge 0) { Fail-Usage 'ca download --out 包含不允许的控制字符' '请改用不含控制字符的文件路径后重试。' }
    if ($out.EndsWith('\') -or $out.EndsWith('/')) { Fail-Usage "ca download --out 必须是文件路径（不能是目录或以分隔符结尾）：$out" '请将 --out 改为具体文件路径后重试。' }
    $leaf = Split-Path -Leaf $out
    if ([string]::IsNullOrEmpty($leaf) -or $leaf -eq '.' -or $leaf -eq '..') { Fail-Usage "ca download --out 必须是文件路径（不能是目录）：$out" '请将 --out 改为具体文件路径后重试。' }
    $target = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($out)
  } else {
    $target = Join-Path (Get-Location).Path 'feedstock-deployment-ca.crt'
  }
  $target = [System.IO.Path]::GetFullPath($target)

  $ca = Get-InstanceCa
  if ($ca.Source -eq 'instance' -and [string]::Equals([System.IO.Path]::GetFullPath($ca.File), $target, [System.StringComparison]::OrdinalIgnoreCase)) {
    Fail-Runtime "目标文件与实例 CA 文件相同：$target" '请改用其他 --out 路径；ca download 不会覆盖实例 CA。'
  }
  if (Test-Path -LiteralPath $target -PathType Container) {
    Fail-Runtime "目标路径是目录，无法保存 CA：$target" '请将 --out 改为具体文件路径后重试。'
  }
  if (-not $force -and (Test-Path -LiteralPath $target)) {
    Fail-Runtime "目标文件已存在：$target" '如需覆盖请加 --force 后重试：feedstock-connector ca download --out <路径> --force'
  }
  $dir = Split-Path -Parent $target
  if (-not [string]::IsNullOrEmpty($dir) -and -not (Test-Path -LiteralPath $dir -PathType Container)) {
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
  }
  if (Test-Path -LiteralPath $target -PathType Container) {
    Fail-Runtime "目标路径是目录，无法保存 CA：$target" '请将 --out 改为具体文件路径后重试。'
  }
  if (-not $force -and (Test-Path -LiteralPath $target)) {
    Fail-Runtime "目标文件已存在：$target" '如需覆盖请加 --force 后重试：feedstock-connector ca download --out <路径> --force'
  }
  $tmp = Join-Path $dir ('.feedstock-ca.' + [Guid]::NewGuid().ToString('N'))
  try {
    [System.IO.File]::Copy($ca.File, $tmp, $true)
    if ($force -and (Test-Path -LiteralPath $target)) {
      # 仅删除目标本身（若为符号链接则删除链接，不写穿链接指向的文件）。
      [System.IO.File]::Delete($target)
    }
    [System.IO.File]::Move($tmp, $target)
  } catch {
    try { if (Test-Path -LiteralPath $tmp) { [System.IO.File]::Delete($tmp) } } catch {}
    Fail-Runtime "无法写入目标文件：$target" '请检查目标目录权限与磁盘空间后重试。'
  }

  if ($Json) {
    $doc = [ordered]@{
      ca_file = $target
      sha256 = $ca.Fingerprint
      source = $ca.Source
      bytes = [long]$ca.Bytes
    }
    [Console]::Out.WriteLine(($doc | ConvertTo-Json -Compress))
    return
  }
  [Console]::Out.WriteLine("已导出部署 CA 到：$target")
  [Console]::Out.WriteLine("  SHA-256: $($ca.Fingerprint)")
  if ($ca.Source -eq 'instance') {
    [Console]::Out.WriteLine("  来源:    实例 CA 文件（$($ca.File)）")
  } else {
    [Console]::Out.WriteLine("  来源:    中心 $(($ca.Center).TrimEnd('/'))/api/v1/ca")
  }
  [Console]::Out.WriteLine("  大小:    $($ca.Bytes) 字节")
  [Console]::Out.WriteLine('  说明:    仅写入本机文件；未修改系统信任与实例 CA。')
  [Console]::Out.WriteLine('下一步: 安装到系统受信任根证书存储：feedstock-connector ca trust')
}

function Invoke-CaTrust {
  param([string[]]$Arguments, [bool]$Json)
  $yes = $false
  $index = 0
  while ($index -lt $Arguments.Count) {
    $arg = [string]$Arguments[$index]
    if ($arg -eq '--yes') { $yes = $true; $index += 1 }
    else { Fail-Usage "ca trust 未知参数：$arg" '运行 feedstock-connector ca --help 查看用法。' }
  }
  $ca = Get-InstanceCa -PersistCenter
  $caFile = $ca.File
  $platform = 'windows'
  $elevated = Test-IsAdministrator
  $targetStore = if ($elevated) { 'LocalMachine\Root' } else { 'CurrentUser\Root' }
  $check = Get-WindowsSystemTrustState -CaFile $caFile
  if ($check.Trusted) {
    Write-CaTrustResult -Json $Json -CaFile $caFile -Fingerprint $ca.Fingerprint -Platform $platform -Trusted $true -Action 'already_trusted' -Store $check.Store -ManualCommand '' -Message '部署 CA 已受系统信任，无需安装'
    exit 0
  }
  $manual = $check.Manual
  $store = $check.Store
  if ([string]::IsNullOrEmpty($store)) { $store = $targetStore }
  $interactive = $true
  try { $interactive = -not [Console]::IsInputRedirected } catch { $interactive = $false }
  if (-not $yes) {
    if (-not $interactive) {
      $message = '部署 CA 尚未受系统信任；标准输入不是终端，无法交互确认。请加 --yes 非交互安装，或手动执行手工命令'
      Write-CaTrustResult -Json $Json -CaFile $caFile -Fingerprint $ca.Fingerprint -Platform $platform -Trusted $false -Action 'failed' -Store $store -ManualCommand $manual -Message $message
      exit 2
    }
    $readFailed = $false
    $answer = ''
    try {
      $answer = [string](Read-Host '系统信任：未检测到部署 CA 已受信任。是否将部署 CA 安装到系统受信任根证书存储？[Y/n]')
    } catch {
      $readFailed = $true
    }
    if ($readFailed) {
      # EOF/读取失败不能按默认“是”安装；取消并如实报告。
      Write-CaTrustResult -Json $Json -CaFile $caFile -Fingerprint $ca.Fingerprint -Platform $platform -Trusted $false -Action 'failed' -Store $store -ManualCommand $manual -Message '已取消（未读取到确认输入，EOF 或读取失败）；未安装；部署 CA 仍未受系统信任'
      exit 1
    }
    $answerText = $answer.Trim().ToLowerInvariant()
    if ($answerText -eq 'n' -or $answerText -eq 'no' -or $answerText -eq '否') {
      Write-CaTrustResult -Json $Json -CaFile $caFile -Fingerprint $ca.Fingerprint -Platform $platform -Trusted $false -Action 'failed' -Store $store -ManualCommand $manual -Message '已取消，未安装；部署 CA 仍未受系统信任'
      exit 1
    }
  }
  $install = Install-WindowsSystemTrust -CaFile $caFile
  if ($install.Installed) {
    Write-CaTrustResult -Json $Json -CaFile $caFile -Fingerprint $ca.Fingerprint -Platform $platform -Trusted $true -Action 'installed' -Store $install.Store -ManualCommand '' -Message $install.Message
    exit 0
  }
  $failedManual = $manual
  if (-not [string]::IsNullOrEmpty($install.Manual)) { $failedManual = $install.Manual }
  $failedStore = $store
  if (-not [string]::IsNullOrEmpty($install.Store)) { $failedStore = $install.Store }
  Write-CaTrustResult -Json $Json -CaFile $caFile -Fingerprint $ca.Fingerprint -Platform $platform -Trusted $false -Action 'failed' -Store $failedStore -ManualCommand $failedManual -Message $install.Message
  exit 1
}

function Invoke-Ca {
  param([string[]]$Arguments, [bool]$Json)
  if ($Arguments.Count -eq 0) { Fail-Usage 'ca 需要子命令 download 或 trust' '运行 feedstock-connector ca --help 查看用法。' }
  $sub = [string]$Arguments[0]
  $rest = @()
  if ($Arguments.Count -gt 1) { $rest = @($Arguments[1..($Arguments.Count - 1)]) }
  $script:CaTmpDir = ''
  try {
    if ($sub -eq 'download') {
      Invoke-CaDownload -Arguments $rest -Json $Json
    } elseif ($sub -eq 'trust') {
      Invoke-CaTrust -Arguments $rest -Json $Json
    } else {
      Fail-Usage "ca 未知子命令：$sub" '运行 feedstock-connector ca --help 查看用法。'
    }
  } finally {
    if (-not [string]::IsNullOrEmpty($script:CaTmpDir)) {
      try { if (Test-Path -LiteralPath $script:CaTmpDir) { Remove-Item -LiteralPath $script:CaTmpDir -Recurse -Force -ErrorAction SilentlyContinue } } catch {}
      $script:CaTmpDir = ''
    }
  }
}

# ---------------------------------------------------------------------------
# logs
# ---------------------------------------------------------------------------

function Invoke-Logs {
  param([string[]]$Arguments)
  $lines = 100
  $follow = $false
  $index = 0
  while ($index -lt $Arguments.Count) {
    $arg = [string]$Arguments[$index]
    if ($arg -eq '--lines') {
      if ($index + 1 -ge $Arguments.Count) { Fail-Usage '--lines 需要行数' '示例：feedstock-connector logs --lines 100' }
      $lines = [string]$Arguments[$index + 1]; $index += 2
    } elseif ($arg -like '--lines=*') {
      $lines = $arg.Substring('--lines='.Length); $index += 1
    } elseif ($arg -eq '-f' -or $arg -eq '--follow') {
      $follow = $true; $index += 1
    } else {
      Fail-Usage "logs 未知参数：$arg" '运行 feedstock-connector logs --help 查看用法。'
    }
  }
  $parsed = -1
  if (-not [int]::TryParse([string]$lines, [ref]$parsed) -or $parsed -lt 0) {
    Fail-Usage "--lines 需要非负整数：$lines" '示例：feedstock-connector logs --lines 100'
  }
  $files = @()
  if (Test-Path -LiteralPath $script:StdoutLog) { $files += $script:StdoutLog }
  if (Test-Path -LiteralPath $script:StderrLog) { $files += $script:StderrLog }
  if ($files.Count -eq 0) {
    [Console]::Out.WriteLine('暂无日志文件（连接器尚未启动或尚未产生日志）：' + $script:LogDir)
    exit 0
  }
  if ($follow) {
    Get-Content -LiteralPath $files -Tail $parsed -Wait
  } else {
    Get-Content -LiteralPath $files -Tail $parsed
  }
  exit 0
}

# ---------------------------------------------------------------------------
# uninstall (delegates to the installer's uninstall script; passes -PurgeData / -Yes)
# ---------------------------------------------------------------------------

function Invoke-Uninstall {
  param([string[]]$Arguments)
  $purge = $false
  $yes = $false
  foreach ($arg in $Arguments) {
    $name = [string]$arg
    if ($name -eq '--purge-data') { $purge = $true }
    elseif ($name -eq '--yes') { $yes = $true }
    else { Fail-Usage "uninstall 未知参数：$arg" '运行 feedstock-connector uninstall --help 查看用法。' }
  }
  if (-not (Test-Path -LiteralPath $script:UninstallScript)) {
    Fail-Runtime "缺少 Windows 卸载脚本：$($script:UninstallScript)" '请重新运行连接器安装器恢复安装，或手动删除安装目录。'
  }
  $powershellExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
  $uninstallArgs = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $script:UninstallScript, '-InstallDir', $script:InstallDir)
  if ($purge) { $uninstallArgs += '-PurgeData' }
  if ($yes) { $uninstallArgs += '-Yes' }
  & $powershellExe @uninstallArgs
  $code = $LASTEXITCODE
  if ($null -eq $code) { $code = 1 }
  exit $code
}

# ---------------------------------------------------------------------------
# Help text
# ---------------------------------------------------------------------------

function Show-Help {
  [Console]::Out.WriteLine('feedstock 连接器实例控制入口（Windows）')
  [Console]::Out.WriteLine("安装目录: $($script:InstallDir)")
  if (Test-Path -LiteralPath $script:StateFile) {
    [Console]::Out.WriteLine("安装类型: $($script:InstallKind)")
    [Console]::Out.WriteLine("数据目录: $($script:DataDir)")
    [Console]::Out.WriteLine("版本:     $($script:SourceVersion)")
  } else {
    [Console]::Out.WriteLine('当前安装: 无法读取（缺少 install.env）')
  }
  $__help1 = @'

用法:
  feedstock-connector <命令> [选项]              # 全局 CLI（推荐；任意目录可用）
  <InstallDir>\connector.cmd <命令> [选项]        # 直接调用当前实例入口

全局参数（由 feedstock-connector 全局 CLI 提供）:
  --home <安装目录>   临时选择其他实例（不修改当前实例指针）
  --json              status/info/download/mcp config/ca 以 JSON 输出（stdout 仅 JSON；也可写在命令后）
  --help, -h          显示帮助；每个子命令都支持 <命令> --help
  --version           显示当前安装版本

命令:
  status [--json]                   显示安装信息、进程状态与中心在线状态
  info [--json]                     显示安装基本信息（版本、路径、控制入口）
  start [--timeout <秒>]            启动托盘/连接器（不删除数据）
  stop                              停止连接器与托盘（保留数据）
  restart [--timeout <秒>]          重启连接器（保留数据）
  logs [--lines <N>] [-f]           查看日志（默认 100 行；-f 持续跟随）
  setup [setup 参数...]             配置/重新配置连接器（参数透传给 setup）
  ingest --request <文件|-> [选项]  提交本机接入请求
  download --project-id <uuid> --file-id <uuid> --out <路径> [--force] [--json]
                                    下载已获授权的文件到本机路径（需要连接器运行中）
  mcp config [--client|--json]      输出本地 MCP 配置（HTTP 回环 URL；--client 可直接粘贴到本机客户端；离线可用）
  ca download [--out <文件>] [--force] [--json]
                                    导出部署 CA 到本机文件（默认当前目录 feedstock-deployment-ca.crt）
  ca trust [--yes] [--json]         检查并安装部署 CA 到系统受信任根证书存储（宿主侧执行；不要求连接器运行）
  uninstall [--purge-data] [--yes]  卸载（交互模式询问是否清除数据，默认保留 data/）
  help [命令]                       显示本帮助或某个命令的帮助

常用示例:
  feedstock-connector status
  feedstock-connector status --json
  feedstock-connector info
  feedstock-connector start
  feedstock-connector setup --non-interactive --username <用户> --password-file <文件> --ca-fingerprint <指纹>
  feedstock-connector ingest --request request.json
  feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md
  feedstock-connector mcp config --client
  feedstock-connector mcp config --json
  feedstock-connector ca download --out .\feedstock-deployment-ca.crt
  feedstock-connector ca trust
  feedstock-connector ca trust --yes --json
  feedstock-connector logs --lines 100
  feedstock-connector uninstall            # 交互确认，并询问是否清除 data/（默认保留）
  feedstock-connector uninstall --purge-data --yes

说明:
  - start/stop/restart 不会删除 data/；删除数据可通过 uninstall 交互询问或 --purge-data（自动化需配合 --yes），或手动操作。
  - download 需要连接器运行中；mcp config 离线输出本地 MCP 配置（HTTP 回环端口，默认 listen_port + 1；含敏感 PAT，按设计输出，勿写入日志或仓库）。
  - ca download/trust 在宿主侧执行（不要求连接器运行）：优先实例 data\secrets\ca.crt，缺失时从中心获取；ca trust 已信任不提示，未信任交互确认（默认是）或 --yes。
  - start 启动托盘应用（复用现有托盘/pid 进程管理，不新增 Windows Service）；stop 同时停止托盘与连接器。
  - 卸载委托 uninstall-connector-windows.ps1；移除 app\、日志、connector.cmd/connector.ps1、install.env、
    install-info.txt、旧 skills\、快捷方式、卸载注册项、全局 CLI（仅本项目生成）与当前指针（仅指向本实例）。
  - 实例选择（--home / FEEDSTOCK_CONNECTOR_HOME / 当前指针 / 默认目录）由全局 CLI 处理。
  - 退出码：帮助/版本 0；未知命令或参数 2；命令失败非零并在 stderr 给出下一步。
'@
      [Console]::Out.WriteLine($__help1)
}

function Show-CommandHelp {
  param([string]$Topic)
  switch ($Topic) {
    'status' {
      $__help2 = @'
用法:
  feedstock-connector status [--json]
  <InstallDir>\connector.cmd status [--json]

显示安装信息、本机进程状态与中心在线状态。
  --json      输出固定字段 JSON（stdout 仅 JSON）：install_kind、install_dir、config_path、
              pat_file、center_url、process_state、online、control_entry。
  --help, -h  显示本帮助

退出码:
  0  状态查询成功（进程未运行或 online 为 false/unknown 仍是成功）
  2  参数错误、安装不完整或尚未完成 setup（此时不输出 JSON）

下一步示例:
  未运行:   feedstock-connector start
  查看日志: feedstock-connector logs --lines 100
  重新配置: feedstock-connector setup
'@
      [Console]::Out.WriteLine($__help2)
      return
    }
    'info' {
      $__help3 = @'
用法:
  feedstock-connector info [--json]
  <InstallDir>\connector.cmd info [--json]

显示安装基本信息：安装格式/类型、安装目录、配置文件、PAT 文件、中心地址、控制入口、本地 MCP 地址与版本。
  --json      输出 JSON（stdout 仅 JSON），字段：install_format、install_kind、install_dir、
              config_path、pat_file、center_url、control_entry、source_version、mcp_url。
  --help, -h  显示本帮助

退出码:
  0  成功
  2  参数错误、安装不完整或尚未完成 setup
'@
      [Console]::Out.WriteLine($__help3)
      return
    }
    'start' {
      $__help4 = @'
用法:
  feedstock-connector start [--timeout <秒>]

启动当前连接器实例（复用托盘应用与 pid/进程管理，不新增 Windows Service）并等待连接器进程就绪。
不会删除 data/；已在运行时直接返回成功。

  --timeout <秒>  等待就绪的超时时间（默认 30）
  --help, -h      显示本帮助

下一步:
  查看状态：feedstock-connector status
  查看日志：feedstock-connector logs --lines 100
'@
      [Console]::Out.WriteLine($__help4)
      return
    }
    'stop' {
      $__help5 = @'
用法:
  feedstock-connector stop

停止连接器与托盘应用（按 logs\connector.pid、logs\tray.pid 与进程命令行匹配），不会删除 data/。
未运行时返回成功。

  --help, -h  显示本帮助

下一步:
  查看状态：feedstock-connector status
  重启：    feedstock-connector restart
'@
      [Console]::Out.WriteLine($__help5)
      return
    }
    'restart' {
      $__help6 = @'
用法:
  feedstock-connector restart [--timeout <秒>]

先停止再启动当前连接器实例；不会删除 data/。

  --timeout <秒>  启动就绪等待时间（默认 30）
  --help, -h      显示本帮助

下一步:
  查看状态：feedstock-connector status
'@
      [Console]::Out.WriteLine($__help6)
      return
    }
    'download' {
      $__help10 = @'
用法:
  feedstock-connector download --project-id <uuid> --file-id <uuid> --out <目标文件路径> [--force] [--json]
  <InstallDir>\connector.cmd download --project-id <uuid> --file-id <uuid> --out <目标文件路径> [--force] [--json]

下载已获授权的文件到本机指定路径：经中心校验并申请一次性 ticket，直连连接器取数并校验 SHA-256 后原子落盘。
需要连接器正在运行。

选项:
  --project-id <uuid>  项目 ID（必填）
  --file-id <uuid>     文件 ID（必填；必须属于该项目且当前账户有权取数）
  --out <路径>         目标文件路径（必填；相对路径按当前工作目录解析，父目录自动创建）
  --force              覆盖已存在的目标文件（仅替换目标本身，不写穿符号链接）
  --json               以 JSON 输出（stdout 仅 JSON）：file_id、project_id、path、bytes、sha256、content_hash
  --help, -h           显示本帮助

说明:
  - 目标已存在且未加 --force、目标是目录或不是普通文件时失败；失败不破坏旧目标。
  - 输出不包含 PAT、连接器凭据或 ticket；未 setup/未运行会给出下一步提示。
  - 全局参数: --home <安装目录> 临时选择实例；--json 适用于 status、info、download、mcp config 与 ca。

示例:
  feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md
  feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md --force --json
'@
      [Console]::Out.WriteLine($__help10)
      return
    }
    'mcp' {
      $__help10 = @'
用法: feedstock-connector mcp config [--client | --json]
<InstallDir>\connector.cmd mcp config [--client | --json]

输出本地 MCP 配置：连接器内建本地 MCP 端点的 HTTP 回环 URL、Authorization（数据源账户 PAT）、
CA 文件/指纹（供 CLI/HTTPS 调用与手动 CA 信任，不用于 MCP）、数据目录、下载命令、mcpServers 片段与使用说明。
MCP 仅同主机本地使用：明文 HTTP、只监听 127.0.0.1，不需要部署 CA；旧 HTTPS /mcp 已移除。

选项:
  --client          输出可直接粘贴到本机 MCP 客户端的完整 JSON（stdout 仅 JSON）：顶层 mcpServers，
                    服务 feedstock_mcp 仅含 url（http://127.0.0.1:<mcp_port>/mcp）与 headers（默认不输出
                    type、无 CA 字段）；与 --json 互斥
  --json            以 JSON 输出完整诊断字段（stdout 仅 JSON）：transport、url、headers、ca_file、
                    ca_fingerprint、data_dir、download_command、mcpServers、instructions；
                    用于诊断/自动化，不保证整段可直接粘贴
  --home <安装目录>  仅本次调用临时选择实例，不修改当前实例指针
  --help, -h        显示本帮助

说明:
  - 不要求连接器、托盘或中心在线；从安装目录读取 install.env、connector.json、PAT 与 CA。
  - MCP 端口取自 connector.json 的 mcp_listen_port；未配置时按 listen_port + 1 推导（Windows 默认 9046）。
    MCP 端口只绑定 127.0.0.1，不受 listen_host 影响；mcp_listen_port 不得与 listen_port 相同。
  - 客户端请求 Host 必须为 127.0.0.1:<mcp_port>、localhost:<mcp_port> 或 [::1]:<mcp_port>
    （大小写不敏感、端口精确）；缺失或其他 Host 返回 403 access.denied。
  - PAT 缺失、不可读或为空时退出 2 并提示先完成 setup；PAT 过期/撤销无法离线判断，工具调用时由中心校验。
  - 输出（--client、--json 与人类可读）含 PAT 明文，属于敏感信息：请勿写入日志或提交仓库。
  - CA 字段（--json 的 ca_file、ca_fingerprint）保留供 CLI HTTPS 与手动 CA 信任（feedstock-connector
    ca trust）；MCP 走 HTTP 回环，无需 CA。
  - 下载不在 MCP 中提供；请在本机运行 feedstock-connector download（见 download_command）。
  - 全局参数: --home <安装目录> 临时选择实例；--json 适用于 status、info、download、mcp config 与 ca。

示例:
  feedstock-connector mcp config --client
  feedstock-connector mcp config
  feedstock-connector mcp config --json
  feedstock-connector --home "D:\feedstock-connector" mcp config --client
'@
      [Console]::Out.WriteLine($__help10)
      return
    }
    'ca' {
      $__help10 = @'
用法: feedstock-connector ca download [--out <文件>] [--force] [--json]
      feedstock-connector ca trust [--yes] [--json]
      <InstallDir>\connector.cmd ca download [--out <文件>] [--force] [--json]
      <InstallDir>\connector.cmd ca trust [--yes] [--json]

获取/导出/信任部署 CA（宿主侧执行；不要求连接器运行；要求实例已完成 setup）。
CA 来源：优先实例 data\secrets\ca.crt；本地缺失时从实例配置中心 GET /api/v1/ca 获取，并用实例 CA
或系统信任校验 TLS；校验 X-Feedstock-CA-SHA256 指纹响应头与证书 SHA-256 一致后才使用。
ca trust 从中心获取时保存稳定副本到 data\deployment-ca.crt（不覆盖 secrets\ca.crt），失败/拒绝/EOF 的
手工命令与 JSON ca_file 指向该持久路径，进程退出后仍可使用。
不提供 ca status；不修改实例 CA 或连接器配置；不打印 PAT、凭据、私钥或证书内容。

ca download:
  --out <文件>   精确目标路径；默认当前目录 feedstock-deployment-ca.crt；父目录自动创建
  --force        目标已存在时覆盖（不写穿符号链接）
  --json         输出 JSON（stdout 仅 JSON）：ca_file、sha256、source（instance|center）、bytes
  只写本机文件，不修改系统信任与实例 CA。

ca trust:
  先检查系统是否已信任（CurrentUser\Root / LocalMachine\Root，SHA-1 指纹）；已信任输出 already_trusted
  并退出 0（不提示、不修改）。
  未信任时交互确认（默认是，空回车=是）；EOF/读取失败按取消处理（退出 1，不安装）；--yes 跳过确认；
  标准输入非 TTY 且未传 --yes 时不等待输入，退出 2。
  普通用户使用 certutil -user -addstore Root 安装到当前用户根（不弹 UAC）；管理员使用
  certutil -addstore Root 安装到本机根；安装后复检；失败/拒绝给出手工命令。
  结果写入 install.env 的 CA_TRUST_STATE（trusted|installed|not_installed）与 CA_TRUST_STORE。
  --yes          非交互安装（跳过确认）
  --json         输出 JSON（stdout 仅 JSON）：ca_file、ca_fingerprint、platform（windows）、trusted（布尔）、
                 action（already_trusted|installed|failed）、store、manual_command（失败时为命令，否则 null）、message。

退出码:
  0 导出成功 / 已受信任 / 安装并复检成功
  1 导出目标已存在（未加 --force）、目标不可写，或安装/复检失败（含交互拒绝）
  2 用法错误、实例未配置、CA 不可用（本地与中心均不可用）、非 TTY 未加 --yes

示例:
  feedstock-connector ca download
  feedstock-connector ca download --out .\certs\deployment-ca.crt --force --json
  feedstock-connector ca trust
  feedstock-connector ca trust --yes --json
  feedstock-connector --home "D:\feedstock-connector" ca trust --yes

  - 全局参数: --home <安装目录> 临时选择实例；--json 适用于 status、info、download、mcp config 与 ca。
'@
      [Console]::Out.WriteLine($__help10)
      return
    }
    'uninstall' {
      $__help9 = @'
用法:
  feedstock-connector uninstall [--purge-data] [--yes]

卸载当前连接器实例（委托 uninstall-connector-windows.ps1 执行具体清理）：
  - 交互模式先确认卸载，再询问是否同时清除数据目录（默认否）。
  - 非交互模式必须显式 --yes；保留数据是默认行为，删除数据需再显式提供 --purge-data。
  - --purge-data 在交互模式下仍会询问是否清除数据（默认否）。
  - 移除：实例控制入口 connector.cmd/connector.ps1、app\、日志、旧 skills\、install.env、
    install-info.txt、卸载脚本、快捷方式、卸载注册项、全局 CLI（仅本项目生成）与当前指针（仅指向本实例）。
  - 当前指针指向其他安装时不会删除全局 CLI 或指针。

选项:
  --purge-data   同时删除 data/（connector.json、PAT、TLS 私钥、原文存储；不可恢复）
  --yes          跳过交互确认（自动化必须显式提供）
  --help, -h     显示本帮助

示例:
  feedstock-connector uninstall                       # 交互确认；是否清除数据默认否
  feedstock-connector uninstall --yes                 # 自动化，保留数据
  feedstock-connector uninstall --purge-data --yes    # 自动化，删除数据
'@
      [Console]::Out.WriteLine($__help9)
      return
    }
    'help' {
      Show-Help
      return
    }
    default {
      Show-Help
      return
    }
  }
}

# ---------------------------------------------------------------------------
# Dispatch
# ---------------------------------------------------------------------------

$CliArgs = @($args)
$GlobalJson = $false
$HelpRequested = $false
$VersionRequested = $false
$Rest = @()
$scanIndex = 0
while ($scanIndex -lt $CliArgs.Count) {
  $token = [string]$CliArgs[$scanIndex]
  if ($token -eq '--') {
    # A literal `--` ends global option scanning; keep it and all following tokens as command args.
    while ($scanIndex -lt $CliArgs.Count) {
      $Rest += [string]$CliArgs[$scanIndex]
      $scanIndex += 1
    }
    break
  }
  if ($token -eq '--json') { $GlobalJson = $true }
  elseif ($token -eq '--help' -or $token -eq '-h') { $HelpRequested = $true }
  elseif ($token -eq '--version' -or $token -eq '-V') { $VersionRequested = $true }
  else { $Rest += $token }
  $scanIndex += 1
}

try {
  Initialize-State

  if ($VersionRequested -and -not $HelpRequested -and -not $GlobalJson) {
    if ($Rest.Count -gt 0 -and $Rest[0] -ne 'help') {
      Fail-Usage "无法同时使用 --version 与命令参数：$($Rest -join ' ')" '运行 feedstock-connector --help 查看用法。'
    }
    $version = if ($script:SourceVersion) { $script:SourceVersion } else { 'unknown' }
    [Console]::Out.WriteLine("feedstock-connector $version")
    exit 0
  }

  if ($HelpRequested) {
    if ($Rest.Count -eq 0) { Show-Help; exit 0 }
    $topic = [string]$Rest[0]
    if ($topic -eq 'help' -or $topic -eq '--help' -or $topic -eq '-h') { Show-Help; exit 0 }
    if ($topic -in @('status', 'info', 'start', 'stop', 'restart', 'setup', 'ingest', 'download', 'mcp', 'ca', 'logs', 'uninstall')) {
      Show-CommandHelp -Topic $topic
      exit 0
    }
    Fail-Usage "未知命令：$topic" '运行 feedstock-connector help 查看用法。'
  }

  if ($Rest.Count -eq 0) { Show-Help; exit 0 }

  $cmd = [string]$Rest[0]
  $CmdArgs = @()
  if ($Rest.Count -gt 1) { $CmdArgs = @($Rest[1..($Rest.Count - 1)]) }

  if ($cmd -eq 'help') {
    if ($CmdArgs.Count -eq 0 -or $CmdArgs[0] -eq '--help' -or $CmdArgs[0] -eq '-h') { Show-Help; exit 0 }
    $topic = [string]$CmdArgs[0]
    if ($topic -in @('status', 'info', 'start', 'stop', 'restart', 'setup', 'ingest', 'download', 'mcp', 'ca', 'logs', 'uninstall', 'help')) {
      Show-CommandHelp -Topic $topic
      exit 0
    }
    Fail-Usage "未知帮助主题：$topic" '运行 feedstock-connector help 查看用法。'
  }

  $known = @('status', 'info', 'start', 'stop', 'restart', 'setup', 'ingest', 'download', 'mcp', 'ca', 'logs', 'uninstall')
  if ($known -notcontains $cmd) {
    Fail-Usage "未知命令：$cmd" '运行 feedstock-connector help 查看用法。'
  }
  if ($GlobalJson -and $cmd -notin @('status', 'info', 'download', 'mcp', 'ca')) {
    Fail-Usage '--json 仅支持 status、info、download、mcp config 与 ca' '请去掉 --json，或改用 feedstock-connector status --json / ca trust --json。'
  }
  if (($cmd -eq 'status' -or $cmd -eq 'info') -and $CmdArgs.Count -gt 0) {
    Fail-Usage "$cmd 未知参数：$($CmdArgs[0])" "运行 feedstock-connector $cmd --help 查看用法。"
  }

  $script:CurrentCommand = $cmd
  Require-ValidInstall

  switch ($cmd) {
    'status' {
      Invoke-InstanceQuery -Command 'status' -Json $GlobalJson
    }
    'info' {
      Invoke-InstanceQuery -Command 'info' -Json $GlobalJson
    }
    'start' {
      $timeout = Get-StartTimeout -Arguments $CmdArgs -Default 30
      $ok = Start-ConnectorService -Timeout $timeout
      if ($ok) { exit 0 } else { exit 1 }
    }
    'stop' {
      if ($CmdArgs.Count -gt 0) { Fail-Usage "stop 不接受参数：$($CmdArgs[0])" '运行 feedstock-connector stop --help 查看用法。' }
      $ok = Stop-ConnectorService
      if ($ok) { exit 0 } else { exit 1 }
    }
    'restart' {
      $timeout = Get-StartTimeout -Arguments $CmdArgs -Default 30
      Require-Configured
      if (-not (Stop-ConnectorService)) { exit 1 }
      $ok = Start-ConnectorService -Timeout $timeout
      if ($ok) { exit 0 } else { exit 1 }
    }
    'setup' {
      Invoke-Setup -Arguments $CmdArgs
    }
    'ingest' {
      Invoke-Ingest -Arguments $CmdArgs
    }
    'download' {
      Invoke-Download -Arguments $CmdArgs -Json $GlobalJson
    }
    'mcp' {
      Invoke-McpConfig -Arguments $CmdArgs -Json $GlobalJson
    }
    'ca' {
      Invoke-Ca -Arguments $CmdArgs -Json $GlobalJson
    }
    'logs' {
      Invoke-Logs -Arguments $CmdArgs
    }
    'uninstall' {
      Invoke-Uninstall -Arguments $CmdArgs
    }
  }
} catch {
  [Console]::Error.WriteLine("错误：$($_.Exception.Message)")
  [Console]::Error.WriteLine('下一步：请查看日志（feedstock-connector logs --lines 100）或重新运行连接器安装器。')
  exit 1
}

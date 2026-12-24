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
  $url = "https://127.0.0.1:$port/mcp"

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
  $instructions = '本地 MCP：检索/详情/申请走 MCP；下载请在本机运行 feedstock-connector-download；仅同主机本地使用。'
  $loopbackHosts = @('0.0.0.0', '::', '127.0.0.1', '::1', 'localhost', '::ffff:127.0.0.1')
  $listenHost = ''
  if ($null -ne $cfg.listen_host) { $listenHost = ([string]$cfg.listen_host).Trim() }
  if ($listenHost.Length -gt 0 -and -not ($loopbackHosts -contains $listenHost)) {
    $instructions = "$instructions；注意：listen_host=$listenHost 未覆盖 loopback，本地 MCP 不可用。"
    [Console]::Error.WriteLine("注意：connector.json 的 listen_host=$listenHost 未覆盖 loopback（0.0.0.0/::/127.0.0.1/::1/localhost），本地 MCP 不可用；请修改后重启连接器。")
  }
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
  [Console]::Out.WriteLine('  传输方式:      streamable-http（仅 loopback 本机可访问）')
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
  [Console]::Out.WriteLine('  提示: 输出含敏感 PAT，请勿写入日志或提交仓库；PAT 过期/撤销需重新运行 feedstock-connector setup。')
  exit 0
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
  --json              status/info/download/mcp config 以 JSON 输出（stdout 仅 JSON；也可写在命令后）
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
  mcp config [--client|--json]      输出本地 MCP 配置（--client 可直接粘贴到本机客户端；离线可用）
  uninstall [--purge-data] [--yes]  卸载（默认保留 data/；--purge-data 删除数据）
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
  feedstock-connector logs --lines 100
  feedstock-connector uninstall            # 交互确认；默认保留 data/
  feedstock-connector uninstall --purge-data --yes

说明:
  - start/stop/restart 不会删除 data/；删除数据只能通过 uninstall --purge-data 或手动操作。
  - download 需要连接器运行中；mcp config 离线输出本地 MCP 配置（含敏感 PAT，按设计输出，勿写入日志或仓库）。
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

显示安装基本信息：安装格式/类型、安装目录、配置文件、PAT 文件、中心地址、控制入口与版本。
  --json      输出 JSON（stdout 仅 JSON），字段：install_format、install_kind、install_dir、
              config_path、pat_file、center_url、control_entry、source_version。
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
  - 全局参数: --home <安装目录> 临时选择实例；--json 适用于 status、info、download、mcp config。

示例:
  feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md
  feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md --force --json
'@
      [Console]::Out.WriteLine($__help10)
      return
    }
    'mcp' {
      $__help11 = @'
用法:
  feedstock-connector mcp config [--client | --json]
  <InstallDir>\connector.cmd mcp config [--client | --json]

输出本地 MCP 配置：连接器内建端点（POST /mcp）的 URL、Authorization（数据源账户 PAT）、CA 文件/指纹、
数据目录、下载命令、mcpServers 片段与使用说明。仅同主机本地使用。

选项:
  --client          输出可直接粘贴到本机 MCP 客户端的完整 JSON（stdout 仅 JSON）：顶层 mcpServers，
                    服务 feedstock_mcp 仅含 url 与 headers（默认不输出 type）；与 --json 互斥
  --json            以 JSON 输出完整诊断字段（stdout 仅 JSON）：transport、url、headers、ca_file、
                    ca_fingerprint、data_dir、download_command、mcpServers、instructions；
                    用于诊断/自动化，不保证整段可直接粘贴
  --help, -h        显示本帮助

说明:
  - 不要求连接器、Docker 或中心在线；从安装目录读取 install.env、connector.json、PAT 与 CA。
  - PAT 缺失/不可读/为空时退出 2 并提示先完成 setup；PAT 过期/撤销由中心在工具调用时校验。
  - listen_host 必须覆盖 loopback（0.0.0.0/::/127.0.0.1/::1/localhost），否则本地 MCP 不可用；
    mcp config 会在 stderr 给出提示（--client 的 stdout 仍只有 JSON）。
  - 如客户端要求显式声明传输类型，可按其文档补 "type": "http"；字段名/结构不同时按客户端文档映射。
  - 输出含 PAT 明文，属于敏感信息：请勿写入日志或提交仓库。
  - 全局参数: --home <安装目录> 临时选择实例；--json 适用于 status、info、download、mcp config。

示例:
  feedstock-connector mcp config --client
  feedstock-connector mcp config
  feedstock-connector mcp config --json
'@
      [Console]::Out.WriteLine($__help11)
      return
    }
    'logs' {
      $__help7 = @'
用法:
  feedstock-connector logs [--lines <N>] [-f]

查看当前连接器日志（读取 logs\connector.out.log 与 logs\connector.err.log）。
  --lines <N>   显示最后 N 行（默认 100）
  -f, --follow  持续跟随新日志
  --help, -h    显示本帮助

示例:
  feedstock-connector logs --lines 100
  feedstock-connector logs --lines 50 -f
'@
      [Console]::Out.WriteLine($__help7)
      return
    }
    'setup' {
      if ((Test-Path -LiteralPath $script:NodeExe) -and (Test-Path -LiteralPath $script:CliJs)) {
        & $script:NodeExe $script:CliJs 'setup' '--help'
        $code = $LASTEXITCODE
        if ($null -eq $code) { $code = 0 }
        exit $code
      }
      [Console]::Out.WriteLine((Get-SetupHelpText))
      return
    }
    'ingest' {
      $__help8 = @'
feedstock-connector ingest — 通过当前连接器提交数据接入请求

用法:
  feedstock-connector ingest --request <请求 JSON 文件|-> [--pat-file <路径>] [--pat <PAT>]

说明:
  - 使用本实例的 data\connector.json 与 data\secrets\pat.txt；无需也不能覆盖 --config。
  - --request - 从 stdin 读取请求 JSON。

参数:
  --request <文件|->   接入请求 JSON（必填）
  --pat-file <路径>    PAT 文件（默认 <InstallDir>\data\secrets\pat.txt）
  --pat <PAT>          直接在命令行传 PAT（不推荐；会出现在进程参数中）
  --help, -h           显示本帮助

退出码:
  0 成功（stdout 输出接入结果 JSON）
  1 请求/网络/中心错误
  2 用法、PAT 或配置错误

示例:
  feedstock-connector ingest --request request.json
  feedstock-connector ingest --request - < request.json

下一步:
  未完成配置：feedstock-connector setup
  查看日志：  feedstock-connector logs --lines 100
'@
      [Console]::Out.WriteLine($__help8)
      return
    }
    'uninstall' {
      $__help9 = @'
用法:
  feedstock-connector uninstall [--purge-data] [--yes]

卸载当前连接器实例（委托 uninstall-connector-windows.ps1 执行具体清理）：
  - 默认保留 data/；只有显式 --purge-data 才删除数据目录。
  - 默认交互确认（默认否）；自动化（非交互）必须显式 --yes。
  - 移除：实例控制入口 connector.cmd/connector.ps1、app\、日志、旧 skills\、install.env、
    install-info.txt、卸载脚本、快捷方式、卸载注册项、全局 CLI（仅本项目生成）与当前指针（仅指向本实例）。
  - 当前指针指向其他安装时不会删除全局 CLI 或指针。

选项:
  --purge-data   同时删除 data/（connector.json、PAT、TLS 私钥、原文存储；不可恢复）
  --yes          跳过交互确认（自动化必须显式提供）
  --help, -h     显示本帮助

示例:
  feedstock-connector uninstall                       # 交互确认，保留数据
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
    if ($topic -in @('status', 'info', 'start', 'stop', 'restart', 'setup', 'ingest', 'download', 'mcp', 'logs', 'uninstall')) {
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
    if ($topic -in @('status', 'info', 'start', 'stop', 'restart', 'setup', 'ingest', 'download', 'mcp', 'logs', 'uninstall', 'help')) {
      Show-CommandHelp -Topic $topic
      exit 0
    }
    Fail-Usage "未知帮助主题：$topic" '运行 feedstock-connector help 查看用法。'
  }

  $known = @('status', 'info', 'start', 'stop', 'restart', 'setup', 'ingest', 'download', 'mcp', 'logs', 'uninstall')
  if ($known -notcontains $cmd) {
    Fail-Usage "未知命令：$cmd" '运行 feedstock-connector help 查看用法。'
  }
  if ($GlobalJson -and $cmd -notin @('status', 'info', 'download', 'mcp')) {
    Fail-Usage '--json 仅支持 status、info、download 与 mcp config' '请去掉 --json，或改用 feedstock-connector status --json。'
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

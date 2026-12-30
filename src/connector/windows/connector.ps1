# feedstock-connector-managed: v1
# feedstock 连接器实例控制入口（Windows；安装为 <InstallDir>\connector.ps1，与同目录 connector.cmd 配套）。
# 只做最小引导：设置控制入口环境变量后转发到 app\bin\feedstock-connector.exe；所有命令逻辑在 Go 二进制。
# uninstall 委托同目录的 uninstall-connector-windows.ps1（避免运行中的 app 二进制无法自删除）。
# 不打印 PAT、连接器凭据、私钥或证书内容。编码：UTF-8（带 BOM）+ CRLF。
$ErrorActionPreference = 'Stop'

$installDir = $PSScriptRoot
if ((Split-Path -Leaf $installDir) -ieq 'app') {
  $installDir = Split-Path -Parent $installDir
}
$installDir = [System.IO.Path]::GetFullPath($installDir)
$exe = Join-Path $installDir 'app\bin\feedstock-connector.exe'

if (-not (Test-Path -LiteralPath $exe -PathType Leaf)) {
  [Console]::Error.WriteLine("错误：未找到连接器程序：$exe")
  [Console]::Error.WriteLine('下一步：请重新运行连接器安装器恢复安装。')
  exit 2
}

$forward = @($args)
$first = ''
if ($forward.Count -gt 0) { $first = [string]$forward[0] }

if ($first -ieq 'uninstall') {
  # 仅当参数属于文档化的卸载选项时委托卸载脚本；--help/未知参数交给 Go 输出帮助或用法错误。
  $delegate = $true
  $purge = $false
  $yes = $false
  $index = 1
  while ($index -lt $forward.Count) {
    switch ([string]$forward[$index]) {
      '--purge-data' { $purge = $true }
      '--yes' { $yes = $true }
      '--help' { $delegate = $false }
      '-h' { $delegate = $false }
      default { $delegate = $false }
    }
    $index += 1
  }
  $uninstallScript = Join-Path $installDir 'uninstall-connector-windows.ps1'
  if ($delegate -and (Test-Path -LiteralPath $uninstallScript -PathType Leaf)) {
    $uninstallArgs = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $uninstallScript, '-InstallDir', $installDir)
    if ($purge) { $uninstallArgs += '-PurgeData' }
    if ($yes) { $uninstallArgs += '-Yes' }
    & powershell.exe @uninstallArgs
    exit $LASTEXITCODE
  }
}

$env:FEEDSTOCK_CONNECTOR_CONTROL_ENTRY = '1'
$env:FEEDSTOCK_CONNECTOR_INSTALL_DIR = $installDir
& $exe @forward
exit $LASTEXITCODE

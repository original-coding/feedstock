# feedstock-connector-managed: v1
# rem feedstock-connector-managed: v1 （与 .cmd 的 rem marker 等价，便于统一的 marker 子串检测）
# feedstock 连接器全局 CLI（Windows）薄转发脚本。
# 由安装器安装为 PATH 目录中的 feedstock-connector.cmd + feedstock-connector-cli.ps1 +
# feedstock-connector-cli.exe（Go 主二进制副本）与 agent CLI（feedstock-connector-agent.exe）。
# 本脚本只定位同目录的 feedstock-connector-cli.exe 并转发全部参数与退出码；
# 实例选择/校验/命令逻辑全部在 Go 二进制中实现，不读取配置、PAT 或私钥。
# 编码：UTF-8（带 BOM）+ CRLF，供 Windows PowerShell 5.1 正确解析中文。
$ErrorActionPreference = 'Stop'

$cliArgs = @($args)
$helper = Join-Path $PSScriptRoot 'feedstock-connector-cli.exe'
if (-not (Test-Path -LiteralPath $helper -PathType Leaf)) {
  [Console]::Error.WriteLine("feedstock-connector: global CLI helper not found: $helper")
  [Console]::Error.WriteLine('feedstock-connector: reinstall the connector package to restore the global CLI.')
  exit 2
}

# 判断本次调用是否为 uninstall（全局参数 --home/--json 可在命令前）。
$isUninstall = $false
$index = 0
while ($index -lt $cliArgs.Count) {
  $arg = [string]$cliArgs[$index]
  if ($arg -eq '--home') { $index += 2; continue }
  if ($arg -like '--home=*') { $index += 1; continue }
  if ($arg -eq '--json') { $index += 1; continue }
  if ($arg -like '-*') { break }
  if ($arg -ieq 'uninstall') { $isUninstall = $true }
  break
}

& $helper @cliArgs
$rc = $LASTEXITCODE
if ($rc -ne 0) { exit $rc }

if ($isUninstall) {
  # Go 卸载仅在当前指针指向本安装时删除受管 .cmd/.ps1；若主入口 .cmd 已被移除，
  # 说明本次卸载归属当前安装，此时清理仍被占用的 helper 二进制（其进程已退出）。
  $cmdPath = Join-Path $PSScriptRoot 'feedstock-connector.cmd'
  if (-not (Test-Path -LiteralPath $cmdPath)) {
    for ($attempt = 0; $attempt -lt 10; $attempt++) {
      try {
        if (Test-Path -LiteralPath $helper) { Remove-Item -LiteralPath $helper -Force -ErrorAction Stop }
        break
      } catch {
        Start-Sleep -Milliseconds 200
      }
    }
  }
}
exit 0

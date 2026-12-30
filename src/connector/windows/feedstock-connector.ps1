# feedstock 连接器命令入口（包根与安装后 app\ 内使用）。
# 只定位并转发到 bin\feedstock-connector.exe（安装后为 app\bin\feedstock-connector.exe），
# 透传全部参数与退出码；不读取配置/PAT，不打印秘密。
$ErrorActionPreference = 'Stop'

$candidates = @(
  (Join-Path $PSScriptRoot 'bin\feedstock-connector.exe'),
  (Join-Path $PSScriptRoot 'app\bin\feedstock-connector.exe'),
  (Join-Path $PSScriptRoot 'feedstock-connector.exe')
)
$exe = $null
foreach ($candidate in $candidates) {
  if (Test-Path -LiteralPath $candidate -PathType Leaf) { $exe = $candidate; break }
}
if ($null -eq $exe) {
  [Console]::Error.WriteLine('错误：未找到连接器程序 feedstock-connector.exe。')
  [Console]::Error.WriteLine('下一步：请重新解压完整发布包，或重新运行连接器安装器恢复安装。')
  exit 2
}

& $exe @args
exit $LASTEXITCODE

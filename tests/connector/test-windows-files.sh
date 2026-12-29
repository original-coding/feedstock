#!/usr/bin/env bash
# tests/connector/test-windows-files.sh
#
# Windows 连接器包模板/安装器/卸载器的静态测试：
#   - 编码：.cmd 为 ASCII + CRLF；含中文的 .ps1 为 UTF-8 BOM + CRLF；无裸 LF/CR、无 NUL
#   - 全局 CLI/实例控制入口模板：marker、占位符、命令转发与路径定位
#   - 安装器：-CliDir/-ForceCli、PATH 选择与回退、HKCU Path 保留类型、冲突处理、
#     指针安全/ACL、install.env 字段、无 SKILL、卸载注册项/快捷方式
#   - 卸载器：-Yes/-PurgeData/交互确认并询问是否清除数据（默认否）、默认保留数据、CLI/指针/PATH 仅清本安装、归属核对、旧 skills 清理
#   - 打包与校验配置：WINDOWS_EXTRA_ENTRIES、BOM 保留、verify-package Windows 断言、package-connector.sh
#   - 不含秘密（PAT/凭据/私钥/证书内容）
#
# 本环境没有 Windows/PowerShell：以上均为静态断言；Windows 原生执行保留人工验收。
# 仅依赖 bash + coreutils + node；不访问网络、不触碰人工验收环境。
#
# 用法（仓库根目录）：
#   bash tests/connector/test-windows-files.sh

set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd -P)"
NODE_BIN="$(command -v node || true)"
if [ -z "$NODE_BIN" ]; then
  echo "node is required for tests/connector/test-windows-files.sh" >&2
  exit 1
fi

"$NODE_BIN" - "$ROOT" <<'NODE_EOF'
'use strict';

const fs = require('node:fs');
const path = require('node:path');
const { pathToFileURL } = require('node:url');

const root = process.argv[2];
const winDir = path.join(root, 'src/connector/windows');

let passed = 0;
let failed = 0;
const failures = [];

function pass(name) {
  passed += 1;
  console.log(`ok ${passed + failed} - ${name}`);
}

function fail(name, detail) {
  failed += 1;
  failures.push(name);
  console.log(`not ok ${passed + failed} - ${name}`);
  if (detail) console.log(`    ${String(detail).replace(/\r?\n/g, ' ').slice(0, 900)}`);
}

function check(name, condition, detail) {
  if (condition) pass(name);
  else fail(name, detail);
}

function readWindowFile(name) {
  const file = path.join(winDir, name);
  const buf = fs.readFileSync(file);
  const raw = buf.toString('utf8');
  const hasBom = buf.length >= 3 && buf[0] === 0xef && buf[1] === 0xbb && buf[2] === 0xbf;
  return { buf, raw, text: hasBom ? raw.slice(1) : raw, hasBom };
}

function checkCrlf(name, text) {
  const crlf = text.includes('\r\n');
  const stripped = text.replace(/\r\n/g, '');
  check(`${name}: CRLF 行尾且无裸 LF/CR`, crlf && !/[\r\n]/.test(stripped), 'found bare LF or CR');
}

function checkContains(text, needles, label) {
  const missing = needles.filter((needle) => !text.includes(needle));
  check(label, missing.length === 0, `missing: ${missing.join(' | ')}`);
}

function checkAbsent(text, needles, label) {
  const found = needles.filter((needle) => text.includes(needle));
  check(label, found.length === 0, `unexpected: ${found.join(' | ')}`);
}

function checkRegex(text, regex, label) {
  check(label, regex.test(text), `pattern not found: ${regex}`);
}

function checkNoSecrets(text, label) {
  const forbidden = ['fspat_', 'fsc_', 'BEGIN PRIVATE KEY', 'BEGIN CERTIFICATE', 'BEGIN RSA PRIVATE KEY'];
  const found = forbidden.filter((needle) => text.includes(needle));
  check(label, found.length === 0, `secret-looking material: ${found.join(' | ')}`);
}

function checkOrder(text, first, second, label) {
  const a = text.indexOf(first);
  const b = text.lastIndexOf(second);
  check(label, a >= 0 && b >= 0 && a < b, `expected <${first}> (index ${a}) before <${second}> (index ${b})`);
}

function main() {
  const expectedEntries = [
    'connector.cmd',
    'connector.ps1',
    'feedstock-connector-cli.cmd',
    'feedstock-connector-cli.ps1',
    'feedstock-connector-tray.cmd',
    'feedstock-connector-tray.ps1',
    'install-connector-windows.cmd',
    'install-connector-windows.ps1',
    'uninstall-connector-windows.cmd',
    'uninstall-connector-windows.ps1',
  ];
  const expectedBomEntries = [
    'connector.ps1',
    'feedstock-connector-cli.ps1',
    'feedstock-connector-tray.ps1',
    'install-connector-windows.ps1',
    'uninstall-connector-windows.ps1',
  ];
  const expectedBinaryEntries = ['feedstock-connector.ico'];

  // -------------------------------------------------------------------------
  // 1. 文件存在与编码
  // -------------------------------------------------------------------------
  const missingFiles = expectedEntries.filter((name) => !fs.existsSync(path.join(winDir, name)));
  check('Windows 模板/安装器/卸载器文件齐全', missingFiles.length === 0, `missing: ${missingFiles.join(', ')}`);
  const missingBinary = expectedBinaryEntries.filter((name) => !fs.existsSync(path.join(winDir, name)));
  check('Windows 托盘图标文件齐全', missingBinary.length === 0, `missing: ${missingBinary.join(', ')}`);
  for (const name of expectedBinaryEntries) {
    const p = path.join(winDir, name);
    if (!fs.existsSync(p)) continue;
    const buf = fs.readFileSync(p);
    const valid = buf.length >= 6 && buf.readUInt16LE(0) === 0 && buf.readUInt16LE(2) === 1 && buf.readUInt16LE(4) > 0;
    check(`${name}: 有效 ICO`, valid, 'invalid ICO header');
  }

  for (const name of expectedEntries) {
    if (!fs.existsSync(path.join(winDir, name))) continue;
    const { buf, raw, text, hasBom } = readWindowFile(name);
    const controlBytes = [];
    for (let i = 0; i < buf.length; i += 1) {
      if (buf[i] < 0x20 && buf[i] !== 0x09 && buf[i] !== 0x0a && buf[i] !== 0x0d) {
        controlBytes.push(`0x${buf[i].toString(16).padStart(2, '0')}@${i}`);
        if (controlBytes.length >= 8) break;
      }
    }
    check(`${name}: 不含 TAB/CR/LF 之外的 C0 控制字符`, controlBytes.length === 0, `found: ${controlBytes.join(', ')}`);
    if (name.endsWith('.cmd')) {
      check(`${name}: ASCII-only 且无 BOM`, !/[^\x00-\x7F]/.test(raw) && !hasBom, 'non-ASCII bytes or BOM');
      check(`${name}: 无 NUL`, !buf.includes(0), 'NUL byte');
      checkCrlf(name, raw);
    } else {
      check(`${name}: 无 NUL`, !buf.includes(0), 'NUL byte');
      checkCrlf(name, raw);
      if (expectedBomEntries.includes(name)) {
        check(`${name}: UTF-8 BOM + 中文（PowerShell 5.1）`, hasBom && /[^\x00-\x7F]/.test(text), 'expected UTF-8 BOM and non-ASCII (Chinese) content');
      } else {
        check(`${name}: ASCII-only（无 BOM）`, !/[^\x00-\x7F]/.test(raw) && !hasBom, 'tray script should stay ASCII without BOM');
      }
    }
  }

  const connectorCmd = readWindowFile('connector.cmd');
  const connectorPs1 = readWindowFile('connector.ps1');
  const cliCmd = readWindowFile('feedstock-connector-cli.cmd');
  const cliPs1 = readWindowFile('feedstock-connector-cli.ps1');
  const trayPs1 = readWindowFile('feedstock-connector-tray.ps1');
  const installCmd = readWindowFile('install-connector-windows.cmd');
  const installPs1 = readWindowFile('install-connector-windows.ps1');
  const uninstallCmd = readWindowFile('uninstall-connector-windows.cmd');
  const uninstallPs1 = readWindowFile('uninstall-connector-windows.ps1');

  // -------------------------------------------------------------------------
  // 2. 实例控制入口与全局 CLI 模板
  // -------------------------------------------------------------------------
  checkContains(connectorCmd.text, ['%~dp0connector.ps1', '%*', 'exit /b', 'ERRORLEVEL', 'powershell.exe', '-ExecutionPolicy Bypass'], 'connector.cmd: 转发到 connector.ps1 并透传参数/退出码');
  checkContains(connectorPs1.text, [
    'feedstock 连接器实例控制入口',
    'uninstall-connector-windows.ps1',
    '-PurgeData',
    '-Yes',
    'dist\\instance.js',
    'app\\runtime\\node.exe',
  ], 'connector.ps1: 公共命令/卸载映射/状态查询接线');
  checkAbsent(connectorPs1.text, ['New-Service', 'Start-Service', 'sc.exe', '--volumes'], 'connector.ps1: 不注册 Windows Service、不删数据卷');
  checkContains(connectorPs1.text, [
    'function Stop-ProcessFromPidFile',
    '-ProcessName',
    'CommandPatterns',
    'Get-ConnectorCommandPatterns',
    'Get-TrayCommandPatterns',
    "'node.exe'",
    "'powershell.exe'",
    "'*server.js*'",
    '$script:ConfigPath',
    '$script:TrayScript',
    '$script:InstallDir',
    '保守不杀',
    'if ($owned) { Stop-Process',
    'Get-CimInstance Win32_Process -Filter "ProcessId = $processId" -ErrorAction Stop',
  ], 'connector.ps1: pid 文件杀进程前按命令行核对归属（connector/tray 分别匹配），CIM 不可用保守不杀');
  checkRegex(connectorPs1.text, /function Stop-ProcessFromPidFile[\s\S]{0,1800}?Win32_Process -Filter "ProcessId = \$processId"[\s\S]{0,1200}?CommandLine[\s\S]{0,600}?if \(\$owned\) \{ Stop-Process/, 'connector.ps1: Stop-ProcessFromPidFile 仅在命令行归属匹配后调用 Stop-Process');
  checkContains(connectorPs1.text, [
    'if ($token -eq \'--\')',
    '$scanIndex',
    'if (-not $literalSeen -and $name -eq \'--\')',
    'if (-not $literalSeen -and $arg -eq \'--\')',
    "if ($forwarded -contains '--help' -or $forwarded -contains '-h')",
    "if ($Arguments -contains '--help' -or $Arguments -contains '-h')",
    "Show-CommandHelp -Topic 'setup'",
    "Show-CommandHelp -Topic 'ingest'",
  ], 'connector.ps1: 全局扫描遇字面 -- 停止；setup/ingest 消费首个 -- 并处理 --help');
  checkNoSecrets(connectorPs1.text, 'connector.ps1: 无秘密');
  checkContains(connectorPs1.text, ['feedstock-connector ca download --out .\\feedstock-deployment-ca.crt'], 'connector.ps1: ca download 帮助示例路径为完整中文文件名（无控制字符）');
  checkAbsent(connectorPs1.text, ['deployment-ca.crt\x0c', '.\\\x0c'], 'connector.ps1: 帮助示例不含 C0 控制字符');

  // download / mcp config：Windows 控制入口与全局 CLI 模板静态契约。
  checkContains(connectorPs1.text, [
    'function Invoke-Download',
    'function Invoke-McpConfig',
    "Show-CommandHelp -Topic 'download'",
    "Show-CommandHelp -Topic 'mcp'",
    "'download'", "'mcp'",
    'feedstock-connector download --project-id <uuid> --file-id <uuid> --out',
    'feedstock-connector mcp config', 'feedstock-connector mcp config --client',
    '--force', '--json', '--client',
    "Invoke-Download -Arguments $CmdArgs -Json $GlobalJson",
    "Invoke-McpConfig -Arguments $CmdArgs -Json $GlobalJson",
    '--json 仅支持 status、info、download、mcp config 与 ca',
    'mcp config 不能同时使用 --client 与 --json',
    'streamable-http', 'mcpServers', 'feedstock_mcp', 'ca_fingerprint', 'download_command',
    'PAT（敏感）', '勿写入日志',
    'feedstock-connector start',
    'HTTP 回环', 'Host 白名单', 'mcp_listen_port', 'ca trust', '无需 CA',
    '127.0.0.1/localhost/[::1]',
    'ReadAllBytes', 'UTF8Encoding($false, $true)', '令牌超过 4096 字节', 'IsWhiteSpace',
  ], 'connector.ps1: download 与 mcp config 命令映射/帮助/敏感提示/--json 白名单');
  checkRegex(connectorPs1.text, /try \{\s*\$pem = \[System\.IO\.File\]::ReadAllText\(\$caHost[\s\S]{0,160}?\$caFile = \$caHost[\s\S]{0,160}?\} catch \{[\s\S]{0,120}?\$caFile = \$null/, 'connector.ps1: mcp config 仅在 CA 文件可读时输出 ca_file，读取失败回落 null');
  checkRegex(connectorPs1.text, /\$mcpPort = \$port \+ 1[\s\S]{0,200}?\$url = "http:\/\/127\.0\.0\.1:\$mcpPort\/mcp"/, 'connector.ps1: mcp config 默认按 listen_port + 1 推导并输出 HTTP 回环 URL');
  checkRegex(connectorPs1.text, /\$cfg\.mcp_listen_port[\s\S]{0,900}?mcp_listen_port 不能与 listen_port 相同/, 'connector.ps1: mcp config 校验 mcp_listen_port 且不得与 listen_port 相同');
  checkAbsent(connectorPs1.text, ['listen_host 必须覆盖 loopback', '未覆盖 loopback', '本地 MCP 不可用', 'loopbackHosts'], 'connector.ps1: mcp config 不再输出 listen_host 覆盖 loopback 警告');
  checkRegex(connectorPs1.text, /function Invoke-Download[\s\S]{0,7000}?\$downloadArgs = @\(\$script:CliJs, 'download', '--config', \$script:ConfigPath, '--project-id', \$projectId, '--file-id', \$fileId, '--out', \$target\)/, 'connector.ps1: Invoke-Download 调用 app dist/cli.js download 到宿主目标');
  checkRegex(connectorPs1.text, /function Invoke-McpConfig[\s\S]{0,9000}?ConvertTo-Json -Depth 8/, 'connector.ps1: Invoke-McpConfig 离线输出 JSON（含敏感 PAT 按设计）');
  // --client：顶层 mcpServers，feedstock_mcp 仅 url/headers（无 type）；--json 字段为 mcpServers 且无 mcp_servers。
  checkRegex(connectorPs1.text, /\$serverEntry = \[ordered\]@\{\s*url = \$url\s*headers = \[ordered\]@\{ Authorization = "Bearer \$pat" \}\s*\}/, 'connector.ps1: mcp 服务条目只含 url 与 headers（无 type）');
  checkRegex(connectorPs1.text, /if \(\$clientMode\) \{[\s\S]{0,500}?\$clientDoc = \[ordered\]@\{ mcpServers = \$serverMap \}[\s\S]{0,200}?ConvertTo-Json -Depth 8/, 'connector.ps1: --client 输出顶层 mcpServers 的完整 JSON');
  checkRegex(connectorPs1.text, /mcpServers = \$serverMap/, 'connector.ps1: --json/人读示例使用 mcpServers 字段');
  checkAbsent(connectorPs1.text, ['mcp_servers', "type = 'http'"], 'connector.ps1: 不再输出 mcp_servers 或条目 type');
  checkAbsent(connectorPs1.text, ['fspat_', 'fsc_', 'BEGIN PRIVATE KEY', 'BEGIN CERTIFICATE', '.download-tmp'], 'connector.ps1: download/mcp config 模板不含秘密/不写下载临时目录字样');
  // ca trust：统一写 install.env 的 CA_TRUST_STATE/CA_TRUST_STORE；EOF 不按默认是；未知字段不得回退旧字段。
  checkContains(connectorPs1.text, [
    'function Update-InstallEnvTrust',
    "CA_TRUST_STATE=",
    "CA_TRUST_STORE=",
    "Update-InstallEnvTrust -State $envState -Store $Store",
    "if ($Action -eq 'already_trusted') { $envState = 'trusted' }",
    "elseif ($Action -eq 'installed') { $envState = 'installed' }",
    '未读取到确认输入，EOF 或读取失败',
    '系统信任：未检测到部署 CA 已受信任。是否将部署 CA 安装到系统受信任根证书存储？[Y/n]',
    'function Get-InstanceCa',
    'param([switch]$PersistCenter)',
    'Get-InstanceCa -PersistCenter',
    '$stable = Join-Path $script:DataDir \'deployment-ca.crt\'',
    'ca trust 从中心获取时保存稳定副本到 data\\deployment-ca.crt',
  ], 'connector.ps1: ca trust 统一写 install.env 的 CA_TRUST_STATE/CA_TRUST_STORE 且 EOF 取消');
  checkAbsent(connectorPs1.text, ['CA_TRUST_INSTALLED', 'CA_TRUST_FILE'], 'connector.ps1: ca trust 不再写旧字段 CA_TRUST_INSTALLED/CA_TRUST_FILE');
  checkRegex(connectorPs1.text, /if \(\$readFailed\) \{[\s\S]{0,400}?未读取到确认输入，EOF 或读取失败[\s\S]{0,300}?exit 1/, 'connector.ps1: 交互 EOF 取消退出 1，不按默认是安装');

  checkContains(cliPs1.text, [
    "'download', 'mcp'",
    'function Test-DownloadArgs',
    'function Test-McpArgs',
    '用法: feedstock-connector download --project-id <uuid> --file-id <uuid> --out',
    '用法: feedstock-connector mcp config',
    '--client',
    'mcp config --client',
    'mcp config 不能同时使用 --client 与 --json',
    "($cmdArgs -contains '--client')",
    '--json 仅适用于 status、info、download、mcp config 与 ca 命令',
    "($cmd -eq 'download' -or $cmd -eq 'mcp' -or $cmd -eq 'ca')",
    'download 需要 --project-id <uuid>',
    'mcp 需要子命令 config',
    'HTTP 回环', 'Host', 'mcp_listen_port', 'ca trust', '无需 CA', '旧 HTTPS /mcp 已移除',
  ], 'feedstock-connector-cli.ps1: download/mcp config 帮助、参数校验、--json 白名单、--client 与转发');
  checkAbsent(cliPs1.text, ['listen_host 必须覆盖 loopback', '未覆盖 loopback'], 'feedstock-connector-cli.ps1: 帮助不再要求 listen_host 覆盖 loopback');
  checkAbsent(cliPs1.text, ['mcp_servers'], 'feedstock-connector-cli.ps1: 帮助不再出现 mcp_servers');

  const cliCmdLines = cliCmd.text.split('\r\n');
  check(cliCmdLines[1] === 'rem feedstock-connector-managed: v1', 'feedstock-connector-cli.cmd: 第 2 行含项目 marker');
  checkContains(cliCmd.text, ['%~dp0feedstock-connector-cli.ps1', '%*', 'exit /b', 'powershell.exe'], 'feedstock-connector-cli.cmd: 定位同目录辅助脚本并转发参数');
  check(!cliCmd.text.includes('@FEEDSTOCK_CONNECTOR_VERSION@'), 'feedstock-connector-cli.cmd: 不含版本占位符');

  const cliPs1Lines = cliPs1.text.split('\r\n');
  check(cliPs1Lines[0] === '# feedstock-connector-managed: v1', 'feedstock-connector-cli.ps1: 首行含项目 marker');
  check(cliPs1.text.includes('rem feedstock-connector-managed: v1'), 'feedstock-connector-cli.ps1: 含 rem marker 子串（统一所有权判定）');
  const placeholderCount = cliPs1.text.split('@FEEDSTOCK_CONNECTOR_VERSION@').length - 1;
  check(placeholderCount === 1, 'feedstock-connector-cli.ps1: 版本占位符恰好 1 处', `found ${placeholderCount}`);
  checkContains(cliPs1.text, [
    'feedstock-connector.cmd',
    'LOCALAPPDATA',
    'current',
    'INSTALL_KIND',
    'connector.cmd',
    '--home',
    '--json',
    'use',
    'uninstall',
  ], 'feedstock-connector-cli.ps1: 实例选择/指针/校验/命令面');
  checkContains(cliPs1.text, [
    "$script:AgentDownloadName = 'feedstock-connector-download.exe'",
    "$script:AgentIngestName = 'feedstock-connector-ingest.exe'",
    "@('--home', $res.Dir)",
    '& $tool @toolArgs',
  ], 'feedstock-connector-cli.ps1: download/ingest 委托同目录 agent .exe 并传实例');
  checkNoSecrets(cliPs1.text, 'feedstock-connector-cli.ps1: 无秘密');

  // -------------------------------------------------------------------------
  // 3. 安装器静态断言
  // -------------------------------------------------------------------------
  checkContains(installPs1.text, [
    '[string]$InstallDir',
    '[string]$CliDir',
    '[string]$ListenPort',
    '[string]$McpPort',
    '[switch]$ForceCli',
    '[switch]$AutoStart',
    '[switch]$NoAutoStart',
    '[switch]$Start',
    '[switch]$Reconfigure',
    '[string[]]$SetupArgs',
  ], 'install: 保留现有参数并新增 -CliDir/-ForceCli');
  checkContains(installPs1.text, [
    'BUILD-INFO.json',
    '--install-dir',
    'runtime\\node.exe',
    'dist\\cli.js',
    'SetupArgs',
  ], 'install: 首次 setup 仍按需执行（app 运行时 + dist/cli.js）');

  checkContains(installPs1.text, [
    "'INSTALL_FORMAT=1'",
    "'INSTALL_KIND=windows'",
    'INSTALL_DIR=',
    'APP_DIR=',
    'DATA_DIR=',
    'CONNECTOR_DATA_DIR=',
    'CONNECTOR_PORT=',
    'MCP_PORT=',
    'CONTROL_ENTRY=',
    'SOURCE_VERSION=',
    'SOURCE_APP_VERSION=',
    'SOURCE_COMMIT=',
    'UPDATED_AT=',
    'GLOBAL_CLI_PATH=',
    'GLOBAL_CLI_HELPER=',
    'CLI_DIR=',
    'PATH_ENTRY_ADDED=',
  ], 'install: install.env 写入 INSTALL_KIND=windows/GLOBAL_CLI_PATH/CLI_DIR/PATH_ENTRY_ADDED/端口等字段');
  checkContains(installPs1.text, ['9045', 'CONNECTOR_PORT=', 'MCP_PORT=', '--mcp-port', '--listen-port', 'CONNECTOR_MCP_PORT', '本地 MCP HTTP 回环端口', 'MCP 地址'], 'install: Windows 生产默认端口 9045/9046 与 MCP 端口传递/记录');
  checkContains(installPs1.text, [
    'function Test-PortAvailable',
    'Get-NetTCPConnection -State Listen -LocalPort',
    'TcpListener',
    '连接器 HTTPS 端口非法',
    '连接器 HTTPS 端口 $candidate 已被占用',
    'MCP 端口 $candidate 已被占用',
    '未提供可用的连接器 HTTPS 端口',
    '未提供可用的 MCP 端口',
    'setup 参数 --listen-port 由安装器管理',
    "setup = @($cli, 'setup', '--install-dir', $DataDir, '--listen-port', $port, '--mcp-port', $effectiveMcpPort, '--no-install-system-ca')",
    'setup 后回读 connector.json 校准实际端口',
    '$written.listen_port',
    '$written.mcp_listen_port',
  ], 'install: 两端口显式传递/setup 后回读校准/范围与不等校验/占用预检/交互重输');
  checkContains(installPs1.text, [
    'CA_TRUST_STATE=$($trust.State)',
    'CA_TRUST_STORE=$($trust.Store)',
    '已跳过（未检查系统信任；已通过 -NoTrustSystemCa / --no-trust-system-ca 跳过检查与安装',
  ], 'install: 统一写 CA_TRUST_STATE/CA_TRUST_STORE 且跳过模式不检查系统信任');
  checkAbsent(installPs1.text, ['CA_TRUST_INSTALLED', 'CA_TRUST_FILE'], 'install: 不再写旧字段 CA_TRUST_INSTALLED/CA_TRUST_FILE');
  checkOrder(installPs1.text, "'INSTALL_FORMAT=1'", 'Write-Pointer -InstallDir', 'install: 先写 install.env 再更新当前实例指针');

  checkContains(installPs1.text, [
    "'connector.cmd'",
    "'connector.ps1'",
    'feedstock-connector.cmd',
    'feedstock-connector-cli.ps1',
    'feedstock-connector-cli.cmd',
    'connector.cmd',
    'connector.ps1',
  ], 'install: 安装实例控制入口与全局 CLI 主文件/辅助脚本');
  checkContains(installPs1.text, ['@FEEDSTOCK_CONNECTOR_VERSION@', "'rem feedstock-connector-managed: v1'"], 'install: 替换版本占位符并识别项目 marker');
  checkRegex(installPs1.text, /version|Version/i, 'install: 读取/校验 BUILD-INFO 版本');
  checkContains(installPs1.text, ['feedstock-connector-managed: v1', 'Resolve-CliConflicts'], 'install: 冲突处理使用项目 marker 判定所有权');

  checkContains(installPs1.text, [
    'Microsoft\\WindowsApps',
    'OpenSubKey(\'Environment\'',
    'SetValue(\'Path\'',
    'GetValueKind',
    'ExpandString',
    'DoNotExpandEnvironmentNames',
    'Test-DirectoryWritable',
    'Test-PathListContainsDir',
    'Add-CliDirToUserPath',
  ], 'install: 优先 WindowsApps/用户 PATH，回退 <InstallDir>\\bin 并保留 HKCU Path 类型/顺序');
  checkContains(installPs1.text, ['LOCALAPPDATA', 'WindowsApps'], 'install: 使用 %LOCALAPPDATA% 定位默认目录与 WindowsApps');
  checkContains(installPs1.text, ['-CliDir', '-ForceCli', '清空并替换', '非交互', 'IsInputRedirected', 'Read-Host'], 'install: 非交互拒绝未知文件并提示 -CliDir/-ForceCli；交互默认取消');
  checkRegex(installPs1.text, /function Read-Confirm[\s\S]{0,500}?if \(-not \(Test-Interactive\)\) \{ return \$false \}/, 'install: Read-Confirm 非交互默认返回否');
  checkContains(installPs1.text, ['重新打开终端', '已取消'], 'install: 中文提示（重开终端/取消不改动）');

  checkContains(installPs1.text, [
    'LOCALAPPDATA',
    "'current'",
    'Write-Pointer',
    'Protect-PointerAcl',
    'icacls',
    'UTF8Encoding($false)',
    'Test-IsReparsePoint',
    'Normalize-WinPath',
    'Test-PathInsideDir',
    'Test-SamePath',
  ], 'install: 当前实例指针（UTF-8 无 BOM、规范绝对路径、重解析点校验、icacls ACL）');
  checkContains(installPs1.text, ['非空且不是已有安装', "'current'"], 'install: 非空目录检测允许与指针同目录的 current 文件');
  checkContains(installPs1.text, ['Remove-PathSafe', 'PSIsContainer', 'ReparsePoint'], 'install: 不写穿重解析点（删除仅移除链接本身）');

  checkContains(installPs1.text, [
    'Remove-LegacySkills',
    "Join-Path $InstallDir 'skills'",
    "Join-Path $InstallDir 'data\\skills'",
    '.skills.new.*',
    '.skills.old.*',
  ], 'install: 升级清理旧 <InstallDir>\\skills、data\\skills 与临时目录');
  checkAbsent(installPs1.text, [
    'Update-Skills',
    'FEEDSTOCK_CONNECTOR_SKIP_SKILLS',
    'SKILLS_DIR',
    '$SkillsDir',
    'setx',
    'New-Service',
    'Start-Service',
    'sc.exe',
    '--volumes',
  ], 'install: 无 SKILL 逻辑、无 setx/Windows Service/数据卷删除');

  checkContains(trayPs1.text, [
    'NotifyStarted',
    'Copy MCP server info',
    '复制 MCP 服务器信息',
    'Get-McpEndpoint',
    'SetDataObject',
    'Show-ConnectorStatus',
    'MessageBox',
    'Start with Windows',
    'feedstock-connector.ico',
  ], 'tray: 中英文菜单、可见状态、启动提示、复制 MCP 配置、自定义图标与已有实例提示');
  checkContains(installPs1.text, [
    'WScript.Shell',
    'Startup',
    'Uninstall feedstock connector.lnk',
    'feedstock-connector-tray.ps1',
    'Start with Windows',
    '$trayNotifyArgs',
    '-NotifyStarted',
    '$NoPrompt',
    'feedstock-connector.ico',
    '安装/更新完成',
    '立即启动',
    'Show-InstallCompleteDialog',
    'Show-InstallStatus',
    '当前安装/配置状态',
    '$Status',
    'InstallLocation',
    'UninstallString',
    'QuietUninstallString',
    "Uninstall\\feedstock-connector",
    'uninstall-connector-windows.ps1',
    'uninstall-connector-windows.cmd',
    '-PurgeData',
    '-Yes',
  ], 'install: 快捷方式/卸载注册项（UninstallString/QuietUninstallString 指向卸载器与参数）');
  checkContains(installPs1.text, ['全局 CLI', '实例控制入口', '当前实例指针', '下一步'], 'install: 中文输出/install-info 覆盖新命令面');
  checkContains(installPs1.text, [
    'function Stop-ProcessFromPidFile',
    '-ProcessName',
    'CommandPatterns',
    'Get-ConnectorCommandPatterns',
    'Get-TrayCommandPatterns',
    "'node.exe'",
    "'powershell.exe'",
    "'*server.js*'",
    '保守不杀',
    'if ($owned) { Stop-Process',
    'Get-CimInstance Win32_Process -Filter "ProcessId = $processId" -ErrorAction Stop',
    'Stop-Existing -LogDir $LogDir -ConfigPath $ConfigPath -TrayScript $TrayScript -InstallDir $InstallDir',
  ], 'install: 升级/重装停旧进程前按 pid 命令行归属核对，CIM 不可用保守不杀');
  checkContains(installPs1.text, [
    'Get-LegacyCliDir',
    '$OldEnv',
    "Get-EnvValue -Map $OldEnv -Key 'GLOBAL_CLI_PATH'",
    "Get-EnvValue -Map $OldEnv -Key 'CLI_DIR'",
    "(Get-ConflictState $legacyCmd) -ne 'managed'",
    "Source = 'legacy'",
    'Select-CliDir -Requested $CliDir -InstallDir $InstallDir -LegacyDir $legacyCliDir',
    'if ([string]::IsNullOrWhiteSpace($CliDir)) {',
    'Get-LegacyCliDir -OldEnv $oldEnv',
  ], 'install: 升级未传 -CliDir 时沿用旧 marker CLI 位置（显式 -CliDir 优先）');
  checkRegex(installPs1.text, /Select-CliDir -Requested \$CliDir -InstallDir \$InstallDir -LegacyDir \$legacyCliDir/, 'install: Select-CliDir 接收旧 CLI 位置并保持显式 -CliDir 优先');
  checkContains(installPs1.text, [
    "$AgentDownloadName = 'feedstock-connector-download.exe'",
    "$AgentIngestName = 'feedstock-connector-ingest.exe'",
    'Resolve-AgentToolConflicts',
    'Copy-FileAtomic -Source (Join-Path $PackageDir $AgentDownloadName)',
    'Copy-FileAtomic -Source (Join-Path $PackageDir $AgentIngestName)',
  ], 'install: 安装 agent 下载/接入工具并做归属冲突检查');
  checkNoSecrets(installPs1.text, 'install: 无秘密');

  checkContains(installCmd.text, ['%~dp0install-connector-windows.ps1', '%*', 'powershell.exe', 'ERRORLEVEL'], 'install-connector-windows.cmd: 透传参数与退出码');

  // -------------------------------------------------------------------------
  // 4. 卸载器静态断言
  // -------------------------------------------------------------------------
  checkContains(uninstallPs1.text, [
    '[string]$InstallDir',
    '[switch]$PurgeData',
    '[switch]$Yes',
  ], 'uninstall: 支持 -InstallDir/-PurgeData/-Yes');
  checkContains(uninstallPs1.text, [
    'IsInputRedirected',
    'Read-Host',
    '非交互模式卸载需要显式确认',
    '-Yes',
    '确认卸载',
    '已取消，未做任何更改',
    '是否同时清除数据目录',
    '默认保留（不删除）',
    '输入 y 才会删除数据目录',
    '清除数据目录？（默认保留）',
    '数据目录已保留',
    '数据目录已删除',
    '下一步',
  ], 'uninstall: 交互确认默认否、非交互未 -Yes 拒绝、交互询问是否清除数据（默认否）、中文提示');
  checkContains(uninstallPs1.text, ['$PurgeData = $true', '$PurgeData = $false', '-PurgeData', '-Yes'], 'uninstall: 交互回答清除数据后置 true、回答否改为保留数据；帮助/提示给出参数');
  checkOrder(uninstallPs1.text, '非交互模式卸载需要显式确认', 'Stop-Existing -LogDir', 'uninstall: 确认通过后才停止进程/开始清理');
  checkRegex(uninstallPs1.text, /function Read-Confirm[\s\S]{0,500}?if \(-not \(Test-Interactive\)\) \{ return \$false \}/, 'uninstall: Read-Confirm 非交互默认返回否');

  checkContains(uninstallPs1.text, [
    'install.env',
    'install-info.txt',
    'connector.cmd',
    'connector.ps1',
    'uninstall-connector-windows.ps1',
    'uninstall-connector-windows.cmd',
    'app',
    'logs',
    "Join-Path $InstallDir 'data'",
    "'self'",
    "'other'",
    "'invalid'",
    "'missing'",
  ], 'uninstall: 移除安装文件/控制入口，区分指针状态');

  checkContains(uninstallPs1.text, [
    "Join-Path $InstallDir 'skills'",
    "Join-Path $InstallDir 'data\\skills'",
    '.skills.new.*',
    '.skills.old.*',
    '.app.new.*',
    '.app.old.*',
  ], 'uninstall: 清理旧 skills/data\\skills 与临时残留');
  checkContains(uninstallPs1.text, ['Remove-PathSafe', 'PSIsContainer', 'ReparsePoint', 'Test-PathInsideDir'], 'uninstall: 递归删除校验目录边界且不跟随重解析点');
  checkContains(uninstallPs1.text, ['$PurgeData', 'Test-PathInsideDir', '拒绝删除不在安装目录内的数据目录'], 'uninstall: 仅删除安装目录内 data\\；默认保留');
  checkOrder(uninstallPs1.text, '是否同时清除数据目录', '数据目录已删除', 'uninstall: 数据删除发生在确认之后');

  checkContains(uninstallPs1.text, [
    'GLOBAL_CLI_PATH',
    'GLOBAL_CLI_HELPER',
    'CLI_DIR',
    'PATH_ENTRY_ADDED',
    'rem feedstock-connector-managed: v1',
    'feedstock-connector.cmd',
    'feedstock-connector-cli.ps1',
    'Test-ManagedCliFile',
  ], 'uninstall: 按 marker 清理 GLOBAL_CLI_PATH 主文件与配套 feedstock-connector-cli.ps1');
  checkContains(uninstallPs1.text, ['保留全局 CLI', '保留非本项目', '当前实例指针'], 'uninstall: 指针指向其他实例/无效时保留全局 CLI 与指针');
  checkContains(uninstallPs1.text, [
    'OpenSubKey(\'Environment\'',
    'SetValue(\'Path\'',
    'GetValueKind',
    'ExpandString',
    'DoNotExpandEnvironmentNames',
  ], 'uninstall: 仅移除本安装记录的 PATH 精确项，保留其他项/顺序/类型');
  checkOrder(uninstallPs1.text, 'PATH_ENTRY_ADDED', '已从用户 PATH 移除本安装添加的条目', 'uninstall: PATH 清理以安装记录为条件');
  checkContains(uninstallPs1.text, ["'current'", 'Test-SamePath', 'Split-Path -Parent $pointer.Path'], 'uninstall: 当前指针单独处理（仅指向本安装时删除）');

  checkContains(uninstallPs1.text, [
    'InstallLocation',
    'UninstallString',
    "Uninstall\\feedstock-connector",
    'Startup',
    'WScript.Shell',
    'Uninstall feedstock connector.lnk',
    'feedstock-connector-tray.ps1',
    'Test-ShortcutOwnedByInstall',
    '保留非本安装',
  ], 'uninstall: 快捷方式与卸载注册项按 InstallLocation/目标核对归属，避免多实例误删');
  checkContains(uninstallPs1.text, ['全局 CLI', '当前实例指针', '数据目录'], 'uninstall: 中文输出说明 CLI/指针/数据保留');
  checkContains(uninstallPs1.text, [
    'function Stop-ProcessFromPidFile',
    '-ProcessName',
    'CommandPatterns',
    'Get-ConnectorCommandPatterns',
    'Get-TrayCommandPatterns',
    "'node.exe'",
    "'powershell.exe'",
    "'*server.js*'",
    '保守不杀',
    'if ($owned) { Stop-Process',
    'Get-CimInstance Win32_Process -Filter "ProcessId = $processId" -ErrorAction Stop',
    'Stop-Existing -LogDir $LogDir -ConfigPath (Join-Path $DataDir \'connector.json\') -TrayScript $TrayScript -InstallDir $InstallDir',
  ], 'uninstall: 卸载停进程前按 pid 命令行归属核对，CIM 不可用保守不杀');
  checkContains(uninstallPs1.text, [
    "elseif ($pointer.Status -eq 'missing')",
    '当前实例指针缺失',
    '已保留全局 CLI 与用户 PATH',
    '未删除全局 CLI',
    '确认没有其他连接器实例使用同一 CLI',
  ], 'uninstall: 指针缺失时保守保留全局 CLI/配套 ps1/PATH 并提示下一步');
  checkRegex(uninstallPs1.text, /elseif \(\$pointer\.Status -eq 'missing'\)[\s\S]{0,1200}?\} else \{[\s\S]{0,2000}?Test-ManagedCliFile/, 'uninstall: 仅指针 self 分支删除全局 CLI；missing 分支不进入清理');
  checkAbsent(uninstallPs1.text, [
    'SKILLS_DIR',
    'setx',
    'Update-Skills',
    'FEEDSTOCK_CONNECTOR_SKIP_SKILLS',
    'New-Service',
    'Start-Service',
    'sc.exe',
    '--volumes',
  ], 'uninstall: 无 SKILL/Service/setx/旧数据卷逻辑');
  checkContains(uninstallPs1.text, [
    'Test-ManagedAgentTool',
    "feedstock-connector-download.exe",
    "feedstock-connector-ingest.exe",
  ], 'uninstall: 按归属移除 agent 下载/接入工具');
  checkNoSecrets(uninstallPs1.text, 'uninstall: 无秘密');

  checkContains(uninstallCmd.text, ['%~dp0uninstall-connector-windows.ps1', '%*', 'powershell.exe', 'ERRORLEVEL'], 'uninstall-connector-windows.cmd: 透传参数与退出码');

  // -------------------------------------------------------------------------
  // 5. 打包与校验配置
  // -------------------------------------------------------------------------
  const packageModulePath = path.join(root, 'src/connector/scripts/package.mjs');
  const verifyPackagePath = path.join(root, 'src/connector/scripts/verify-package.ts');
  const packageScriptPath = path.join(root, 'scripts/package-connector.sh');
  return import(pathToFileURL(packageModulePath).href).then((pkg) => {
    const entries = [...(pkg.WINDOWS_EXTRA_ENTRIES || [])].sort();
    check(
      'package.mjs: WINDOWS_EXTRA_ENTRIES 包含实例控制入口与全局 CLI 模板',
      JSON.stringify(entries) === JSON.stringify([...expectedEntries].sort()),
      `got: ${JSON.stringify(entries)}`,
    );
    const binaryEntries = [...(pkg.WINDOWS_BINARY_ENTRIES || [])].sort();
    check(
      'package.mjs: WINDOWS_BINARY_ENTRIES 包含托盘图标',
      JSON.stringify(binaryEntries) === JSON.stringify([...expectedBinaryEntries].sort()),
      `got: ${JSON.stringify(binaryEntries)}`,
    );
    const bomEntries = [...(pkg.WINDOWS_BOM_ENTRIES || [])].sort();
    check(
      'package.mjs: WINDOWS_BOM_ENTRIES 与含中文的 .ps1 一致',
      JSON.stringify(bomEntries) === JSON.stringify([...expectedBomEntries].sort()),
      `got: ${JSON.stringify(bomEntries)}`,
    );
    const packageSource = fs.readFileSync(packageModulePath, 'utf8');
    checkContains(packageSource, ['WINDOWS_EXTRA_ENTRIES', 'WINDOWS_BINARY_ENTRIES', 'WINDOWS_BOM_ENTRIES', 'must keep a UTF-8 BOM', 'CRLF', '--platform'], 'package.mjs: Windows staging 保留 BOM/二进制图标并规范 CRLF，并支持 --platform');

    const verifySource = fs.readFileSync(verifyPackagePath, 'utf8');
    checkContains(verifySource, [
      'connector.cmd',
      'connector.ps1',
      'feedstock-connector-cli.cmd',
      'feedstock-connector-cli.ps1',
      '-CliDir',
      '-ForceCli',
      '-Yes',
      'PATH_ENTRY_ADDED',
      'GLOBAL_CLI_PATH',
      'QuietUninstallString',
      'InstallLocation',
      'WindowsApps',
      'icacls',
      'feedstock-connector-managed: v1',
      'WINDOWS_BOM_ENTRIES',
      'must not contain',
      'skills',
      '是否同时清除数据目录',
      '默认保留（不删除）',
      '清除数据目录？（默认保留）',
      '$PurgeData = $true',
    ], 'verify-package.ts: Windows 必需项/静态检查覆盖新模板、marker、PATH/指针/ACL/-Yes、卸载数据询问与无 skills');
    check('verify-package.ts: 不再要求旧卸载数据提示', !verifySource.includes('确认删除数据'), 'still requires 确认删除数据');
    checkContains(verifySource, ['requires Windows', 'SKIPPED'], 'verify-package.ts: Windows 原生行为明确跳过（人工验收）');

    const packageScript = fs.readFileSync(packageScriptPath, 'utf8');
    const winRequiredStart = packageScript.indexOf("required = [");
    const winRequiredEnd = packageScript.indexOf(']', winRequiredStart);
    const winRequiredBlock = winRequiredStart >= 0 && winRequiredEnd > winRequiredStart
      ? packageScript.slice(winRequiredStart, winRequiredEnd)
      : '';
    checkContains(packageScript, ['--platform', '--rebuild', 'WANT_LINUX', 'WANT_WINDOWS', 'connector_packages_reusable'], 'package-connector.sh: 支持按 --platform 选择目标平台，并复用兼容历史构建');
    checkContains(winRequiredBlock, [
      'connector.cmd',
      'connector.ps1',
      'feedstock-connector-cli.cmd',
      'feedstock-connector-cli.ps1',
    ], 'package-connector.sh: Windows 必需清单包含控制入口与全局 CLI 模板');
    checkContains(packageScript, ['skills'], 'package-connector.sh: 保留 Windows 包禁止 skills 检查');
  });
}

main().then(() => {
  console.log(`\n${passed} passed, ${failed} failed`);
  if (failed > 0) process.exit(1);
}).catch((err) => {
  console.error(`test-windows-files: unexpected error: ${err && err.stack ? err.stack : err}`);
  process.exit(1);
});
NODE_EOF

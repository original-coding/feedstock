// Behavior of the packaged entrypoints: Linux shell wrapper and the Windows launcher.
// The launcher is the shared dispatch layer invoked by the Windows .cmd/.ps1 entries; it is
// exercised with the host Node runtime so argument forwarding and exit codes are verified on Linux.
// Windows .cmd/.ps1 content is checked structurally; executing them requires Windows.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { chmodSync, mkdirSync, readFileSync, symlinkSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { makeTempDir, removeDir } from './helpers/tmp';
import {
  linuxWrapperSource,
  packageHelpText,
  windowsCmdSource,
  windowsLauncherSource,
  windowsPs1Source,
  WINDOWS_BINARY_ENTRIES,
  WINDOWS_BOM_ENTRIES,
  WINDOWS_EXTRA_ENTRIES,
} from '../scripts/package.mjs';

const VERSION = '9.8.7';

function writeStub(file: string, name: string): void {
  mkdirSync(join(file, '..'), { recursive: true });
  writeFileSync(
    file,
    [
      `'use strict';`,
      `const code = Number(process.env.STUB_EXIT || '0');`,
      `process.stdout.write(JSON.stringify({ entry: ${JSON.stringify(name)}, argv: process.argv.slice(2) }) + '\\n');`,
      `process.exit(Number.isFinite(code) ? code : 0);`,
      '',
    ].join('\n'),
  );
}

function run(file: string, args: string[], env: NodeJS.ProcessEnv = {}) {
  const res = spawnSync(file, args, {
    encoding: 'utf8',
    env: { ...process.env, STUB_EXIT: '0', ...env },
  });
  return { status: res.status, stdout: res.stdout, stderr: res.stderr };
}

function stageLinuxWrapper(): string {
  const dir = makeTempDir('pkg-linux-wrapper-');
  mkdirSync(join(dir, 'bin'), { recursive: true });
  mkdirSync(join(dir, 'runtime', 'bin'), { recursive: true });
  const wrapper = join(dir, 'bin', 'feedstock-connector');
  writeFileSync(wrapper, linuxWrapperSource(VERSION));
  chmodSync(wrapper, 0o755);
  symlinkSync(process.execPath, join(dir, 'runtime', 'bin', 'node'));
  writeStub(join(dir, 'dist', 'server.js'), 'server');
  writeStub(join(dir, 'dist', 'cli.js'), 'cli');
  return join(dir, 'bin', 'feedstock-connector');
}

function stageWindowsLauncher(): { dir: string; launcher: string } {
  const dir = makeTempDir('pkg-win-launcher-');
  mkdirSync(join(dir, 'bin'), { recursive: true });
  const launcher = join(dir, 'bin', 'feedstock-connector.cjs');
  writeFileSync(launcher, windowsLauncherSource(VERSION));
  chmodSync(launcher, 0o755);
  writeStub(join(dir, 'dist', 'server.js'), 'server');
  writeStub(join(dir, 'dist', 'cli.js'), 'cli');
  return { dir, launcher };
}

test('package help lists setup, serve and ingest and the package version', () => {
  const help = packageHelpText(VERSION);
  for (const word of ['setup', 'serve', 'ingest', '--config', '--request']) {
    assert.ok(help.includes(word), `missing ${word}`);
  }
  assert.ok(help.includes(VERSION));
});

test('Linux wrapper dispatches serve, setup, ingest and help without requiring system Node', () => {
  const dir = makeTempDir('pkg-linux-wrapper-test-');
  let wrapper: string | undefined;
  try {
    wrapper = stageLinuxWrapper();
    const serveCfg = '/opt/feed stock/connector.json';
    const serve = run(wrapper, ['serve', '--config', serveCfg]);
    assert.equal(serve.status, 0, serve.stderr);
    assert.deepEqual(JSON.parse(serve.stdout), { entry: 'server', argv: ['--config', serveCfg] });
    assert.equal(serve.stderr, '');

    const setup = run(wrapper, ['setup', '--non-interactive', '--install-dir', '/opt/feed stock']);
    assert.deepEqual(JSON.parse(setup.stdout), {
      entry: 'cli',
      argv: ['setup', '--non-interactive', '--install-dir', '/opt/feed stock'],
    });

    const ingest = run(wrapper, ['ingest', '--config', serveCfg, '--request', 'req.json', '--pat-file', 'pat.txt']);
    assert.deepEqual(JSON.parse(ingest.stdout), {
      entry: 'cli',
      argv: ['ingest', '--config', serveCfg, '--request', 'req.json', '--pat-file', 'pat.txt'],
    });

    const help = run(wrapper, ['--help']);
    assert.equal(help.status, 0, help.stderr);
    assert.ok(help.stdout.includes('setup') && help.stdout.includes('serve') && help.stdout.includes('ingest'));

    const version = run(wrapper, ['--version']);
    assert.deepEqual(JSON.parse(version.stdout), { entry: 'cli', argv: ['--version'] });
  } finally {
    removeDir(dir);
  }
});

test('Linux wrapper propagates exit codes and reports a missing bundled runtime', () => {
  const dir = makeTempDir('pkg-linux-wrapper-exit-');
  let wrapper: string | undefined;
  try {
    wrapper = stageLinuxWrapper();
    const code2 = run(wrapper, ['setup', '--bogus'], { STUB_EXIT: '2' });
    assert.equal(code2.status, 2);
    assert.equal(JSON.parse(code2.stdout).entry, 'cli');
    const code7 = run(wrapper, ['serve', '--config', 'x'], { STUB_EXIT: '7' });
    assert.equal(code7.status, 7);
  } finally {
    removeDir(dir);
  }

  const broken = makeTempDir('pkg-linux-wrapper-broken-');
  try {
    mkdirSync(join(broken, 'bin'), { recursive: true });
    const brokenWrapper = join(broken, 'bin', 'feedstock-connector');
    writeFileSync(brokenWrapper, linuxWrapperSource(VERSION));
    chmodSync(brokenWrapper, 0o755);
    const res = run(brokenWrapper, ['--help']);
    assert.equal(res.status, 1);
    assert.match(res.stderr, /bundled node runtime not found/);
  } finally {
    removeDir(broken);
  }
});

test('Windows launcher forwards setup/serve/ingest and args with spaces, preserving exit codes', () => {
  const { dir, launcher } = stageWindowsLauncher();
  try {
    const cfg = 'C:\\Program Files\\feedstock connector\\connector.json';
    const serve = run(launcher, ['serve', '--config', cfg]);
    assert.equal(serve.status, 0, serve.stderr);
    assert.deepEqual(JSON.parse(serve.stdout), { entry: 'server', argv: ['--config', cfg] });

    const setup = run(launcher, ['setup', '--non-interactive', '--install-dir', cfg]);
    assert.deepEqual(JSON.parse(setup.stdout), {
      entry: 'cli',
      argv: ['setup', '--non-interactive', '--install-dir', cfg],
    });

    const ingest = run(launcher, ['ingest', '--config', cfg, '--request', 'req file.json', '--pat-file', 'pat file.txt']);
    assert.deepEqual(JSON.parse(ingest.stdout), {
      entry: 'cli',
      argv: ['ingest', '--config', cfg, '--request', 'req file.json', '--pat-file', 'pat file.txt'],
    });

    const help = run(launcher, ['--help']);
    assert.equal(help.status, 0, help.stderr);
    assert.ok(help.stdout.includes('setup') && help.stdout.includes('serve') && help.stdout.includes('ingest'));

    const version = run(launcher, ['--version']);
    assert.deepEqual(JSON.parse(version.stdout), { entry: 'cli', argv: ['--version'] });

    const exit2 = run(launcher, ['setup', '--bogus'], { STUB_EXIT: '2' });
    assert.equal(exit2.status, 2);
    const exit7 = run(launcher, ['serve', '--config', 'x'], { STUB_EXIT: '7' });
    assert.equal(exit7.status, 7);
  } finally {
    removeDir(dir);
  }
});

test('Windows cmd and PowerShell entries locate the bundled runtime and forward raw arguments', () => {
  const cmd = windowsCmdSource();
  assert.ok(cmd.includes('%~dp0'), 'cmd should resolve relative to the package root');
  assert.ok(cmd.includes('runtime\\node.exe'));
  assert.ok(cmd.includes('bin\\feedstock-connector.cjs'));
  assert.ok(cmd.includes('%*'), 'cmd should forward the raw argument list');
  assert.ok(cmd.includes('"%NODE%" "%LAUNCHER%" %*'), 'paths should be quoted while raw %* stays unquoted');
  assert.ok(cmd.includes('exit /b %RC%'), 'cmd should return the child exit code');
  assert.ok(cmd.includes('bundled node runtime not found'));
  assert.ok(cmd.includes('\r\n'), 'cmd should use CRLF line endings');

  const ps1 = windowsPs1Source();
  assert.ok(ps1.includes('$PSScriptRoot'));
  assert.ok(ps1.includes('runtime\\node.exe'));
  assert.ok(ps1.includes('bin\\feedstock-connector.cjs'));
  assert.ok(ps1.includes('@args'), 'PowerShell should forward arguments as an array');
  assert.ok(ps1.includes('exit $LASTEXITCODE'), 'PowerShell should propagate the exit code');
  assert.ok(ps1.includes('Test-Path -LiteralPath'));

  const launcher = windowsLauncherSource(VERSION);
  assert.ok(launcher.includes("require('node:child_process')"));
  assert.ok(launcher.includes('spawn('));
  assert.ok(launcher.includes('dist/server.js'));
  assert.ok(launcher.includes('dist/cli.js'));
  assert.ok(launcher.includes("argv[0] === 'serve'"));
  assert.ok(launcher.includes('process.execPath'));
});

const WINDOWS_UTF8_PS1 = new Set([
  'connector.ps1',
  'feedstock-connector-cli.ps1',
  'feedstock-connector-tray.ps1',
  'install-connector-windows.ps1',
  'uninstall-connector-windows.ps1',
]);

function readWindowsEntry(name: string): { raw: string; text: string; hasBom: boolean } {
  const buf = readFileSync(join(fileURLToPath(new URL('../windows/', import.meta.url)), name));
  const raw = buf.toString('utf8');
  const hasBom = buf.length >= 3 && buf[0] === 0xef && buf[1] === 0xbb && buf[2] === 0xbf;
  return { raw, text: hasBom ? raw.slice(1) : raw, hasBom };
}

test('Windows tray, control-entry, global-CLI and install/update entries carry Windows encodings', () => {
  assert.deepEqual(
    WINDOWS_EXTRA_ENTRIES.slice().sort(),
    [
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
    ],
  );
  assert.deepEqual(
    WINDOWS_BOM_ENTRIES.slice().sort(),
    ['connector.ps1', 'feedstock-connector-cli.ps1', 'feedstock-connector-tray.ps1', 'install-connector-windows.ps1', 'uninstall-connector-windows.ps1'].sort(),
  );
  assert.deepEqual(WINDOWS_BINARY_ENTRIES.slice().sort(), ['feedstock-connector.ico']);
  const trayIcon = readFileSync(join(fileURLToPath(new URL('../windows/', import.meta.url)), 'feedstock-connector.ico'));
  assert.ok(trayIcon.length > 6, 'tray icon must not be empty');
  assert.equal(trayIcon.readUInt16LE(0), 0, 'ICO reserved field');
  assert.equal(trayIcon.readUInt16LE(2), 1, 'ICO type must be icon');
  assert.ok(trayIcon.readUInt16LE(4) >= 1, 'ICO must contain at least one image');
  for (const name of WINDOWS_EXTRA_ENTRIES) {
    const { raw, text, hasBom } = readWindowsEntry(name);
    assert.ok(!raw.includes('\0'), `${name} must not contain NUL`);
    assert.ok(raw.includes('\r\n'), `${name} should use CRLF line endings`);
    assert.ok(!/[\r\n]/.test(raw.replace(/\r\n/g, '')), `${name} should not contain bare LF or CR`);
    if (name.endsWith('.cmd')) {
      assert.ok(!/[^\x00-\x7F]/.test(raw), `${name} (.cmd) must be ASCII-only`);
      assert.equal(hasBom, false, `${name} (.cmd) must not carry a UTF-8 BOM`);
    } else if (WINDOWS_UTF8_PS1.has(name)) {
      assert.equal(hasBom, true, `${name} needs a UTF-8 BOM for Chinese text under PowerShell 5.1`);
      assert.ok(/[^\x00-\x7F]/.test(text), `${name} should carry Chinese help/messages`);
    } else {
      assert.ok(!/[^\x00-\x7F]/.test(raw), `${name} should stay ASCII-only`);
      assert.equal(hasBom, false, `${name} should not carry a UTF-8 BOM`);
    }
  }

  const tray = readWindowsEntry('feedstock-connector-tray.ps1').text;
  for (const needle of [
    'NotifyIcon',
    'Application]::Run',
    'runtime\\node.exe',
    'connector.json',
    'ShowBalloonTip',
    'Copy MCP server info',
    'NotifyStarted',
    'SetDataObject',
    'Get-McpEndpoint',
    'Show-ConnectorStatus',
    'feedstock-connector.ico',
  ]) {
    assert.ok(tray.includes(needle), `tray script should contain ${needle}`);
  }
  const trayCmd = readWindowsEntry('feedstock-connector-tray.cmd').text;
  assert.ok(trayCmd.includes('powershell.exe') && trayCmd.includes('-WindowStyle Hidden'));
  const installCmd = readWindowsEntry('install-connector-windows.cmd').text;
  assert.ok(installCmd.includes('install-connector-windows.ps1'));

  const connectorCmd = readWindowsEntry('connector.cmd');
  for (const needle of ['%~dp0connector.ps1', '%*', 'exit /b', 'ERRORLEVEL', 'powershell.exe', '-ExecutionPolicy Bypass']) {
    assert.ok(connectorCmd.text.includes(needle), `connector.cmd should contain ${needle}`);
  }
  const connectorPs1 = readWindowsEntry('connector.ps1').text;
  for (const needle of [
    'feedstock 连接器实例控制入口',
    'connector.cmd',
    'uninstall-connector-windows.ps1',
    '-PurgeData',
    '-Yes',
    'dist\\instance.js',
    'app\\runtime\\node.exe',
  ]) {
    assert.ok(connectorPs1.includes(needle), `connector.ps1 should contain ${needle}`);
  }

  const cliCmd = readWindowsEntry('feedstock-connector-cli.cmd');
  assert.equal(cliCmd.text.split('\r\n')[1], 'rem feedstock-connector-managed: v1');
  assert.deepEqual(cliCmd.text.split('@FEEDSTOCK_CONNECTOR_VERSION@'), [cliCmd.text]);
  for (const needle of ['%~dp0feedstock-connector-cli.ps1', '%*', 'exit /b', 'powershell.exe']) {
    assert.ok(cliCmd.text.includes(needle), `feedstock-connector-cli.cmd should contain ${needle}`);
  }
  const cliPs1 = readWindowsEntry('feedstock-connector-cli.ps1').text;
  assert.equal(cliPs1.split('\r\n')[0], '# feedstock-connector-managed: v1');
  assert.ok(cliPs1.includes('rem feedstock-connector-managed: v1'));
  assert.equal(cliPs1.split('@FEEDSTOCK_CONNECTOR_VERSION@').length - 1, 1, 'version placeholder must occur exactly once');
  for (const needle of [
    'feedstock-connector.cmd',
    'LOCALAPPDATA',
    'current',
    'INSTALL_KIND',
    'connector.cmd',
    '--home',
    '--json',
    'use',
    'uninstall',
  ]) {
    assert.ok(cliPs1.includes(needle), `feedstock-connector-cli.ps1 should contain ${needle}`);
  }
});

test('Windows installer wires control entry, global CLI, pointer, PATH and install.env', () => {
  const install = readWindowsEntry('install-connector-windows.ps1').text;
  for (const needle of [
    '[string]$InstallDir',
    '[string]$CliDir',
    '[switch]$ForceCli',
    '[switch]$AutoStart',
    '[switch]$NoAutoStart',
    '[switch]$Start',
    '[switch]$Reconfigure',
    '[string[]]$SetupArgs',
    'BUILD-INFO.json',
    '--install-dir',
    'WScript.Shell',
    'Startup',
    'feedstock-connector-tray.ps1',
    'Start with Windows',
    'Uninstall feedstock connector.lnk',
    'UninstallString',
    'QuietUninstallString',
    'InstallLocation',
    'uninstall-connector-windows.ps1',
    'uninstall-connector-windows.cmd',
    "'INSTALL_FORMAT=1'",
    "'INSTALL_KIND=windows'",
    'INSTALL_DIR=',
    'APP_DIR=',
    'DATA_DIR=',
    'CONNECTOR_DATA_DIR=',
    'CONNECTOR_PORT=',
    'MCP_PORT=',
    '[string]$McpPort',
    '--mcp-port',
    'CONNECTOR_MCP_PORT',
    'CONTROL_ENTRY=',
    'SOURCE_VERSION=',
    'SOURCE_COMMIT=',
    'UPDATED_AT=',
    'GLOBAL_CLI_PATH=',
    'GLOBAL_CLI_HELPER=',
    'CLI_DIR=',
    'PATH_ENTRY_ADDED=',
    '9045',
    "Join-Path $InstallDir 'skills'",
    "Join-Path $InstallDir 'data\\skills'",
    'Microsoft\\WindowsApps',
    "OpenSubKey('Environment'",
    "SetValue('Path'",
    'GetValueKind',
    'ExpandString',
    'DoNotExpandEnvironmentNames',
    'LOCALAPPDATA',
    "'current'",
    'icacls',
    'UTF8Encoding($false)',
    'rem feedstock-connector-managed: v1',
    '@FEEDSTOCK_CONNECTOR_VERSION@',
    'feedstock-connector.cmd',
    'feedstock-connector-cli.ps1',
    'feedstock-connector-cli.cmd',
    'connector.cmd',
    'connector.ps1',
    '-ForceCli',
    '-CliDir',
    '-PurgeData',
    '-Yes',
    '清空并替换',
    'IsInputRedirected',
    'Read-Host',
    '重新打开终端',
  ]) {
    assert.ok(install.includes(needle), `installer should contain ${needle}`);
  }
  for (const removed of [
    'Update-Skills',
    'FEEDSTOCK_CONNECTOR_SKIP_SKILLS',
    'SKILLS_DIR',
    '$SkillsDir',
    'setx',
    'New-Service',
    'Start-Service',
    'sc.exe',
    '--volumes',
  ]) {
    assert.equal(install.includes(removed), false, `installer should no longer contain ${removed}`);
  }
  assert.ok(install.indexOf("'INSTALL_FORMAT=1'") < install.lastIndexOf('Write-Pointer -InstallDir'), 'install.env must be written before the pointer');
});

test('Windows uninstaller supports -Yes/-PurgeData, confirms, and cleans CLI/pointer/PATH safely', () => {
  const uninstall = readWindowsEntry('uninstall-connector-windows.ps1').text;
  for (const needle of [
    '[string]$InstallDir',
    '[switch]$PurgeData',
    '[switch]$Yes',
    'IsInputRedirected',
    'Read-Host',
    '非交互模式卸载需要显式确认',
    '确认卸载',
    '已取消，未做任何更改',
    '是否同时清除数据目录',
    '默认保留（不删除）',
    '清除数据目录？（默认保留）',
    '$PurgeData = $true',
    '$PurgeData = $false',
    '数据目录已保留',
    '数据目录已删除',
    'GLOBAL_CLI_PATH',
    'CLI_DIR',
    'PATH_ENTRY_ADDED',
    'rem feedstock-connector-managed: v1',
    'feedstock-connector.cmd',
    'feedstock-connector-cli.ps1',
    "'self'",
    "'other'",
    "'invalid'",
    "'missing'",
    '保留全局 CLI',
    '当前实例指针',
    "'current'",
    'InstallLocation',
    'UninstallString',
    "Uninstall\\feedstock-connector",
    'Startup',
    'WScript.Shell',
    'Uninstall feedstock connector.lnk',
    'feedstock-connector-tray.ps1',
    '保留非本安装',
    'connector.cmd',
    'connector.ps1',
    'install.env',
    'install-info.txt',
    'uninstall-connector-windows.ps1',
    'uninstall-connector-windows.cmd',
    "Join-Path $InstallDir 'skills'",
    "Join-Path $InstallDir 'data\\skills'",
    '.skills.new.*',
    '.skills.old.*',
    "Join-Path $InstallDir 'data'",
    "OpenSubKey('Environment'",
    "SetValue('Path'",
    'GetValueKind',
    'ExpandString',
    'DoNotExpandEnvironmentNames',
    'Test-PathInsideDir',
    'Remove-PathSafe',
    '非交互',
    '下一步',
  ]) {
    assert.ok(uninstall.includes(needle), `uninstaller should contain ${needle}`);
  }
  for (const removed of [
    'SKILLS_DIR',
    'setx',
    'Update-Skills',
    'FEEDSTOCK_CONNECTOR_SKIP_SKILLS',
    'New-Service',
    'Start-Service',
    'sc.exe',
    '--volumes',
  ]) {
    assert.equal(uninstall.includes(removed), false, `uninstaller should no longer contain ${removed}`);
  }
});

test('Windows install/uninstall scripts no longer bundle skills and clean up the legacy skills directory', () => {
  const install = readWindowsEntry('install-connector-windows.ps1').text;
  for (const removed of [
    'Update-Skills',
    'FEEDSTOCK_CONNECTOR_SKIP_SKILLS',
    'SKILLS_DIR',
    "Join-Path $PackageDir 'skills'",
    'skills\\$skill\\SKILL.md',
  ]) {
    assert.equal(install.includes(removed), false, `installer should no longer contain ${removed}`);
  }
  for (const cleanup of ["Join-Path $InstallDir 'skills'", "Join-Path $InstallDir 'data\\skills'", '.skills.new.*', '.skills.old.*']) {
    assert.ok(install.includes(cleanup), `installer should clean legacy skills via ${cleanup}`);
  }
  const uninstall = readWindowsEntry('uninstall-connector-windows.ps1').text;
  assert.equal(uninstall.includes('SKILLS_DIR'), false);
  for (const cleanup of ["Join-Path $InstallDir 'skills'", "Join-Path $InstallDir 'data\\skills'", '.skills.new.*', '.skills.old.*']) {
    assert.ok(uninstall.includes(cleanup), `uninstaller should clean legacy skills via ${cleanup}`);
  }
});

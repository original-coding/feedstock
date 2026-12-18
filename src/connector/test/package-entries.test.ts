// Behavior of the packaged entrypoints: Linux shell wrapper and the Windows launcher.
// The launcher is the shared dispatch layer invoked by the Windows .cmd/.ps1 entries; it is
// exercised with the host Node runtime so argument forwarding and exit codes are verified on Linux.
// Windows .cmd/.ps1 content is checked structurally; executing them requires Windows.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { chmodSync, mkdirSync, symlinkSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { makeTempDir, removeDir } from './helpers/tmp';
import {
  linuxWrapperSource,
  packageHelpText,
  windowsCmdSource,
  windowsLauncherSource,
  windowsPs1Source,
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

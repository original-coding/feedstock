import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { makeTempDir, removeDir } from './helpers/tmp';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { getFreePort } from './helpers/stack';
import {
  baseSetupArgs,
  caFingerprintOf,
  runSetupWithIo,
  startFakeCenter,
  type RunOptions,
} from './helpers/setup-testkit';
import { loadConfig } from '../src/config';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('setup-trust-certs-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

async function withDir<T>(fn: (dir: string) => Promise<T>): Promise<T> {
  const dir = makeTempDir('setup-trust-');
  try {
    return await fn(dir);
  } finally {
    removeDir(dir);
  }
}

interface TrustFixture {
  root: string;
  bundle: string;
  anchor: string;
  anchorDir: string;
}

function makeTrustFixture(dir: string, options: { trusted?: boolean; distro?: 'ubuntu' | 'fedora' } = {}): TrustFixture {
  const root = join(dir, 'trust-root');
  const distro = options.distro ?? 'ubuntu';
  let bundle: string;
  let anchorDir: string;
  if (distro === 'fedora') {
    bundle = join(root, 'etc', 'pki', 'ca-trust', 'extracted', 'pem', 'tls-ca-bundle.pem');
    anchorDir = join(root, 'etc', 'pki', 'ca-trust', 'source', 'anchors');
  } else {
    bundle = join(root, 'etc', 'ssl', 'certs', 'ca-certificates.crt');
    anchorDir = join(root, 'usr', 'local', 'share', 'ca-certificates');
  }
  mkdirSync(join(root, 'etc'), { recursive: true });
  mkdirSync(join(bundle, '..'), { recursive: true });
  mkdirSync(anchorDir, { recursive: true });
  writeFileSync(join(root, 'etc', 'os-release'), distro === 'fedora' ? 'ID=fedora\n' : 'ID=ubuntu\n');
  // "other" cert: a valid certificate that is not the deployment CA.
  writeFileSync(bundle, options.trusted === true ? readFileSync(certs.caCert, 'utf8') : readFileSync(certs.connectorCert, 'utf8'));
  return { root, bundle, anchor: join(anchorDir, 'feedstock-connector-ca.crt'), anchorDir };
}

interface CommandState {
  commands: Array<{ command: string; args: string[]; interactive: boolean }>;
  sudoOk: boolean;
  winStore: 'none' | 'CurrentUser' | 'LocalMachine';
}

function makeRunCommand(fixture: TrustFixture, state: CommandState) {
  return (command: string, args: string[], options?: { interactive?: boolean }): { status: number | null } => {
    state.commands.push({ command, args: [...args], interactive: options?.interactive === true });
    let target = command;
    let rest = [...args];
    if (target === 'powershell.exe') {
      const script = rest[rest.length - 1] ?? '';
      const want = script.includes('CurrentUser') ? 'CurrentUser' : 'LocalMachine';
      return { status: state.winStore === want ? 0 : 1 };
    }
    if (target === 'certutil') {
      state.winStore = rest.includes('-user') ? 'CurrentUser' : 'LocalMachine';
      return { status: 0 };
    }
    if (target === 'sudo') {
      if (rest[0] === '-n') rest = rest.slice(1);
      if (!state.sudoOk) return { status: 1 };
      target = rest.shift() as string;
    }
    if (target === 'install') {
      const sep = rest.indexOf('--');
      const operands = sep >= 0 ? rest.slice(sep + 1) : rest.filter((part) => !part.startsWith('-') && part !== '0644');
      copyFileSync(operands[0] as string, operands[1] as string);
      return { status: 0 };
    }
    if (target === 'update-ca-certificates') {
      writeFileSync(fixture.bundle, readFileSync(fixture.bundle, 'utf8') + readFileSync(fixture.anchor, 'utf8'));
      return { status: 0 };
    }
    return { status: 1 };
  };
}

function interactiveArgs(center: { url: string }, dir: string, port: number): string[] {
  return [
    '--install-dir',
    dir,
    '--center-url',
    center.url,
    '--listen-host',
    '127.0.0.1',
    '--listen-port',
    String(port),
    '--public-fetch-origin',
    `https://127.0.0.1:${port}/v1/files/content`,
    '--local-api-url',
    `https://127.0.0.1:${port}`,
    '--storage-dir',
    join(dir, 'storage'),
    '--allowed-origins',
    center.url,
    '--software-version',
    '0.1.0',
    '--heartbeat-interval-ms',
    '15000',
    '--ca-file',
    certs.caCert,
  ];
}

function interactiveAnswers(trustAnswer?: string): Record<string, string> {
  return {
    '连接器对外固定 IP': '127.0.0.1',
    '额外 SAN': '',
    'MCP HTTP 回环端口': '',
    'CA SHA-256 指纹': 'yes',
    ...(trustAnswer !== undefined ? { '安装到系统信任': trustAnswer } : {}),
    'TLS 证书来源': '',
    '连接器身份': '',
    'PAT 来源': '',
    '中心用户名': 'alice',
    '密码（不回显）': 'AlicePassw0rd!',
  };
}

function outputOf(out: { stdout: string; stderr: string }): string {
  return out.stdout + out.stderr;
}

test('non-interactive default: untrusted CA is installed via sudo -n and rechecked', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const pat = center.mintPat('alice', 'trust-auto');
      const fixture = makeTrustFixture(dir);
      const state: CommandState = { commands: [], sudoOk: true, winStore: 'none' };
      const runCommand = makeRunCommand(fixture, state);
      const out = await runSetupWithIo(
        baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs), systemTrust: 'auto', extra: ['--pat', pat] }),
        { env: { CONNECTOR_CA_TRUST_ROOT: fixture.root }, runCommand } satisfies RunOptions,
      );
      assert.equal(out.code, 0, out.stderr);
      assert.equal(out.stderr, '');
      assert.equal(out.prompts.some((q) => q.includes('安装到系统信任')), false, 'non-interactive mode must not prompt');
      assert.match(out.stdout, /系统信任:\s+已安装 — 部署 CA 已安装到系统受信任根证书存储/);
      assert.match(out.stdout, /feedstock-connector ca trust/);
      assert.equal(existsSync(fixture.anchor), true);
      assert.equal(readFileSync(fixture.bundle, 'utf8').includes(readFileSync(certs.caCert, 'utf8').split('\n')[1] ?? ''), true);
      assert.deepEqual(state.commands[0], {
        command: 'sudo',
        args: ['-n', 'install', '-m', '0644', '--', join(dir, 'secrets', 'ca.crt'), fixture.anchor],
        interactive: false,
      });
      assert.deepEqual(state.commands[1], {
        command: 'sudo',
        args: ['-n', 'update-ca-certificates'],
        interactive: false,
      });
      assert.equal(loadConfig(join(dir, 'connector.json')).ca_cert_file, join(dir, 'secrets', 'ca.crt'));
    });
  } finally {
    await center.stop();
  }
});

test('non-interactive default: failed/unauthorized trust installation warns with manual command and still completes setup', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const pat = center.mintPat('alice', 'trust-fail');
      const fixture = makeTrustFixture(dir);
      const state: CommandState = { commands: [], sudoOk: false, winStore: 'none' };
      const out = await runSetupWithIo(
        baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs), systemTrust: 'auto', extra: ['--pat', pat] }),
        { env: { CONNECTOR_CA_TRUST_ROOT: fixture.root }, runCommand: makeRunCommand(fixture, state) },
      );
      assert.equal(out.code, 0, out.stderr);
      assert.equal(out.stderr, '');
      assert.match(out.stdout, /系统信任:\s+未安装 — 需要 root 或免密 sudo 权限/);
      assert.match(out.stdout, /手工命令: sudo install -m 0644 ".*secrets\/ca\.crt" ".*feedstock-connector-ca\.crt" && sudo update-ca-certificates/);
      assert.equal(out.stdout.includes('系统信任:    已安装'), false);
      assert.equal(out.stdout.includes('系统信任:    已信任'), false);
      assert.equal(existsSync(join(dir, 'connector.json')), true);
      assert.equal(existsSync(join(dir, 'secrets', 'ca.crt')), true);
      assert.equal(existsSync(fixture.anchor), false);
    });
  } finally {
    await center.stop();
  }
});

test('non-interactive default: an already trusted CA is reported without prompting or running commands', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const pat = center.mintPat('alice', 'trust-already');
      const fixture = makeTrustFixture(dir, { trusted: true });
      const state: CommandState = { commands: [], sudoOk: false, winStore: 'none' };
      const out = await runSetupWithIo(
        baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs), systemTrust: 'auto', extra: ['--pat', pat] }),
        { env: { CONNECTOR_CA_TRUST_ROOT: fixture.root }, runCommand: makeRunCommand(fixture, state) },
      );
      assert.equal(out.code, 0, out.stderr);
      assert.equal(out.stderr, '');
      assert.match(out.stdout, /系统信任: 部署 CA 已受系统信任/);
      assert.match(out.stdout, /系统信任:\s+已信任 — 部署 CA 已受系统信任/);
      assert.equal(out.prompts.some((q) => q.includes('安装到系统信任')), false);
      assert.equal(state.commands.length, 0, 'already trusted must not run trust commands');
    });
  } finally {
    await center.stop();
  }
});

test('--no-install-system-ca truly skips checks and installation, reports skipped and the manual command', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const pat = center.mintPat('alice', 'trust-skip');
      const fixture = makeTrustFixture(dir);
      const state: CommandState = { commands: [], sudoOk: true, winStore: 'none' };
      const out = await runSetupWithIo(
        baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs), systemTrust: 'no', extra: ['--pat', pat] }),
        { env: { CONNECTOR_CA_TRUST_ROOT: fixture.root }, runCommand: makeRunCommand(fixture, state) },
      );
      assert.equal(out.code, 0, out.stderr);
      assert.match(out.stdout, /系统信任:\s+已跳过 — 已跳过系统信任检查与安装（--no-install-system-ca）；未检查是否已受信任/);
      assert.match(out.stdout, /手工命令: sudo install -m 0644/);
      assert.equal(out.stdout.includes('系统信任:    已信任'), false, 'skip must not report already trusted');
      assert.equal(state.commands.length, 0, 'skip must not inspect the store or run trust commands');
      assert.equal(existsSync(fixture.anchor), false);
    });
  } finally {
    await center.stop();
  }
});

test('--no-install-system-ca does not inspect the host store even when the CA would be trusted', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const pat = center.mintPat('alice', 'trust-skip-trusted');
      const fixture = makeTrustFixture(dir, { trusted: true });
      const state: CommandState = { commands: [], sudoOk: false, winStore: 'none' };
      const out = await runSetupWithIo(
        baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs), systemTrust: 'no', extra: ['--pat', pat] }),
        { env: { CONNECTOR_CA_TRUST_ROOT: fixture.root }, runCommand: makeRunCommand(fixture, state) },
      );
      assert.equal(out.code, 0, out.stderr);
      assert.match(out.stdout, /系统信任:\s+已跳过 — /);
      assert.equal(out.stdout.includes('系统信任:    已信任'), false, 'skip must not report already trusted');
      assert.equal(out.stdout.includes('部署 CA 已受系统信任'), false, 'skip must not print the trusted inspection message');
      assert.equal(state.commands.length, 0);
    });
  } finally {
    await center.stop();
  }
});

test('interactive: untrusted CA prompts with default yes (empty answer) and uses interactive sudo', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const fixture = makeTrustFixture(dir);
      const state: CommandState = { commands: [], sudoOk: true, winStore: 'none' };
      const out = await runSetupWithIo(interactiveArgs(center, dir, port), {
        interactive: true,
        answers: interactiveAnswers(''),
        env: { CONNECTOR_CA_TRUST_ROOT: fixture.root },
        runCommand: makeRunCommand(fixture, state),
      });
      assert.equal(out.code, 0, out.stderr);
      assert.equal(out.stderr, '');
      const trustPrompt = out.prompts.find((q) => q.includes('安装到系统信任'));
      assert.equal(trustPrompt !== undefined, true, 'trust prompt must be shown when untrusted');
      assert.match(trustPrompt ?? '', /\[Y\/n\]/);
      assert.match(out.stdout, /系统信任:\s+已安装 — 部署 CA 已安装到系统受信任根证书存储/);
      assert.deepEqual(state.commands[0]?.args.slice(0, 1), ['install']);
      assert.equal(state.commands[0]?.command, 'sudo');
      assert.equal(state.commands[0]?.interactive, true, 'interactive sudo may prompt for a password');
      assert.equal(existsSync(fixture.anchor), true);
    });
  } finally {
    await center.stop();
  }
});

test('interactive: answering n leaves trust uninstalled, prints manual command, and still completes setup', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const fixture = makeTrustFixture(dir);
      const state: CommandState = { commands: [], sudoOk: true, winStore: 'none' };
      const out = await runSetupWithIo(interactiveArgs(center, dir, port), {
        interactive: true,
        answers: interactiveAnswers('n'),
        env: { CONNECTOR_CA_TRUST_ROOT: fixture.root },
        runCommand: makeRunCommand(fixture, state),
      });
      assert.equal(out.code, 0, out.stderr);
      assert.equal(out.stderr, '');
      assert.match(out.stdout, /系统信任:\s+未安装 — 未安装（已选择不安装/);
      assert.match(out.stdout, /手工命令: sudo install -m 0644/);
      assert.equal(state.commands.length, 0);
      assert.equal(existsSync(fixture.anchor), false);
      assert.equal(existsSync(join(dir, 'connector.json')), true);
    });
  } finally {
    await center.stop();
  }
});

test('interactive: an already trusted CA does not prompt about system trust', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const fixture = makeTrustFixture(dir, { trusted: true });
      const state: CommandState = { commands: [], sudoOk: false, winStore: 'none' };
      // No trust answer is scripted: if setup prompted, TestIo would throw for the missing answer.
      const out = await runSetupWithIo(interactiveArgs(center, dir, port), {
        interactive: true,
        answers: interactiveAnswers(),
        env: { CONNECTOR_CA_TRUST_ROOT: fixture.root },
        runCommand: makeRunCommand(fixture, state),
      });
      assert.equal(out.code, 0, out.stderr);
      assert.equal(out.stderr, '');
      assert.equal(out.prompts.some((q) => q.includes('安装到系统信任')), false);
      assert.match(out.stdout, /系统信任:\s+已信任 — 部署 CA 已受系统信任/);
      assert.equal(state.commands.length, 0);
    });
  } finally {
    await center.stop();
  }
});

test('Windows: non-interactive default installs into CurrentUser Root via certutil -user and rechecks', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const pat = center.mintPat('alice', 'trust-win');
      const state: CommandState = { commands: [], sudoOk: false, winStore: 'none' };
      const runCommand = (command: string, args: string[], options?: { interactive?: boolean }) => {
        state.commands.push({ command, args: [...args], interactive: options?.interactive === true });
        if (command === 'powershell.exe') {
          const want = (args[args.length - 1] ?? '').includes('CurrentUser') ? 'CurrentUser' : 'LocalMachine';
          return { status: state.winStore === want ? 0 : 1 };
        }
        if (command === 'certutil') {
          state.winStore = args.includes('-user') ? 'CurrentUser' : 'LocalMachine';
          return { status: 0 };
        }
        return { status: 1 };
      };
      const out = await runSetupWithIo(
        baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs), systemTrust: 'auto', extra: ['--pat', pat] }),
        { platform: 'win32', elevated: false, runCommand },
      );
      assert.equal(out.code, 0, out.stderr);
      assert.equal(out.stderr, '');
      assert.match(out.stdout, /系统信任:\s+已安装 — 部署 CA 已安装到 Windows 受信任根证书存储（CurrentUser\\Root）/);
      const certutilCall = state.commands.find((entry) => entry.command === 'certutil');
      assert.deepEqual(certutilCall?.args, ['-user', '-addstore', 'Root', join(dir, 'secrets', 'ca.crt')]);
      assert.equal(state.commands.some((entry) => entry.command === 'sudo'), false);
    });
  } finally {
    await center.stop();
  }
});

test('Windows: elevated install uses the LocalMachine Root store', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const pat = center.mintPat('alice', 'trust-win-admin');
      const state: CommandState = { commands: [], sudoOk: false, winStore: 'none' };
      const runCommand = (command: string, args: string[], options?: { interactive?: boolean }) => {
        state.commands.push({ command, args: [...args], interactive: options?.interactive === true });
        if (command === 'powershell.exe') {
          const want = (args[args.length - 1] ?? '').includes('CurrentUser') ? 'CurrentUser' : 'LocalMachine';
          return { status: state.winStore === want ? 0 : 1 };
        }
        if (command === 'certutil') {
          state.winStore = args.includes('-user') ? 'CurrentUser' : 'LocalMachine';
          return { status: 0 };
        }
        return { status: 1 };
      };
      const out = await runSetupWithIo(
        baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs), systemTrust: 'auto', extra: ['--pat', pat] }),
        { platform: 'win32', elevated: true, runCommand },
      );
      assert.equal(out.code, 0, out.stderr);
      assert.match(out.stdout, /系统信任:\s+已安装 — 部署 CA 已安装到 Windows 受信任根证书存储（LocalMachine\\Root）/);
      const certutilCall = state.commands.find((entry) => entry.command === 'certutil');
      assert.deepEqual(certutilCall?.args, ['-addstore', 'Root', join(dir, 'secrets', 'ca.crt')]);
    });
  } finally {
    await center.stop();
  }
});

test('--install-system-ca and --no-install-system-ca are mutually exclusive', async () => {
  const out = await runSetupWithIo(['--install-system-ca', '--no-install-system-ca']);
  assert.equal(out.code, 2);
  assert.match(out.stderr, /不能同时使用/);
  assert.equal(outputOf(out).includes('BEGIN CERTIFICATE'), false);
});

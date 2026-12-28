// Tests for the instance status/info helper (`dist/instance.js`) used by instance control entries.
// The helper reads an install directory (install.env + data/connector.json + data/secrets/pat.txt),
// merges local process state with the center's connector online state, and never prints secrets.

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import https from 'node:https';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { CONNECTOR_ROOT, makeTempDir, removeDir } from './helpers/tmp';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { getFreePort } from './helpers/stack';
import { startFakeCenter } from './helpers/setup-testkit';
import { FakeSetupCenter } from './helpers/fake-setup-center';
import { parseInstallEnv, runInstance } from '../src/instance';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('instance-certs-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

const INSTANCE_ENTRY = join(CONNECTOR_ROOT, 'dist', 'instance.js');

interface CapturedIo {
  stdout: string;
  stderr: string;
  io: { stdout: (text: string) => void; stderr: (text: string) => void };
}

function captureIo(): CapturedIo {
  const captured: CapturedIo = {
    stdout: '',
    stderr: '',
    io: {
      stdout: (text) => {
        captured.stdout += text;
      },
      stderr: (text) => {
        captured.stderr += text;
      },
    },
  };
  return captured;
}

interface Fixture {
  root: string;
  dataDir: string;
  configPath: string;
  patFile: string;
  controlEntry: string;
}

interface FixtureOptions {
  kind?: 'standalone' | 'container' | 'windows';
  sourceVersion?: string;
  pat?: string | null;
  connector?: { connector_id: string; credential: string; online?: boolean };
  centerUrl?: string;
  caCertFile?: string | null;
  envText?: string | ((fixture: Fixture) => string);
  configOverrides?: Record<string, unknown>;
}

function writeConfig(fixture: Fixture, options: FixtureOptions): void {
  const port = 19044;
  const raw: Record<string, unknown> = {
    connector_id: options.connector?.connector_id ?? '11111111-1111-4111-8111-111111111111',
    credential: options.connector?.credential ?? 'fsc_instance_status_test_credential',
    center_url: options.centerUrl ?? 'https://127.0.0.1:1',
    listen_host: '127.0.0.1',
    listen_port: port,
    tls_cert_file: join(fixture.dataDir, 'secrets', 'tls.crt'),
    tls_key_file: join(fixture.dataDir, 'secrets', 'tls.key'),
    public_fetch_url: `https://127.0.0.1:${port}/v1/files/content`,
    local_api_url: `https://127.0.0.1:${port}`,
    storage_dir: join(fixture.dataDir, 'storage'),
    allowed_origins: [],
    software_version: '0.1.0',
    heartbeat_interval_ms: 15000,
    ...(options.caCertFile === undefined ? {} : options.caCertFile === null ? {} : { ca_cert_file: options.caCertFile }),
    ...(options.configOverrides ?? {}),
  };
  writeFileSync(fixture.configPath, JSON.stringify(raw, null, 2), { mode: 0o600 });
}

function installEnvText(fixture: Fixture, options: FixtureOptions): string {
  if (typeof options.envText === 'function') return options.envText(fixture);
  if (options.envText !== undefined) return options.envText;
  const kind = options.kind ?? 'standalone';
  return [
    '# feedstock 连接器安装状态（测试）',
    'INSTALL_FORMAT=1',
    `INSTALL_DIR=${fixture.root}`,
    `INSTALL_KIND=${kind}`,
    `CONNECTOR_DATA_DIR=${fixture.dataDir}`,
    `CONNECTOR_PORT=19044`,
    `SOURCE_VERSION=${options.sourceVersion ?? '1.2.3'}`,
    'GLOBAL_CLI_PATH=/tmp/feedstock-connector-test-cli',
    '',
  ].join('\n');
}

function createFixture(baseDir: string, options: FixtureOptions = {}): Fixture {
  const root = join(baseDir, 'install dir with spaces');
  const dataDir = join(root, 'data');
  const secretsDir = join(dataDir, 'secrets');
  mkdirSync(secretsDir, { recursive: true });
  const fixture: Fixture = {
    root,
    dataDir,
    configPath: join(dataDir, 'connector.json'),
    patFile: join(secretsDir, 'pat.txt'),
    controlEntry: join(root, (options.kind ?? 'standalone') === 'windows' ? 'connector.cmd' : 'connector.sh'),
  };
  writeConfig(fixture, options);
  writeFileSync(fixture.controlEntry, '#!/usr/bin/env bash\n# test control entry\n', { mode: 0o755 });
  writeFileSync(join(root, 'install.env'), installEnvText(fixture, options), { mode: 0o644 });
  if (typeof options.pat === 'string') writeFileSync(fixture.patFile, `${options.pat}\n`, { mode: 0o600 });
  return fixture;
}

async function withFixture<T>(
  options: FixtureOptions,
  fn: (fixture: Fixture, baseDir: string) => Promise<T> | T,
): Promise<T> {
  const baseDir = makeTempDir('instance-status-');
  try {
    const fixture = createFixture(baseDir, options);
    return await fn(fixture, baseDir);
  } finally {
    removeDir(baseDir);
  }
}

interface InstanceRun {
  code: number;
  stdout: string;
  stderr: string;
}

async function runInProcess(args: string[], options: { onlineTimeoutMs?: number } = {}): Promise<InstanceRun> {
  const captured = captureIo();
  const code = await runInstance(args, captured.io, {
    ...(options.onlineTimeoutMs !== undefined ? { onlineTimeoutMs: options.onlineTimeoutMs } : {}),
  });
  return { code, stdout: captured.stdout, stderr: captured.stderr };
}

function runEntry(args: string[], env: NodeJS.ProcessEnv = {}): Promise<InstanceRun> {
  return new Promise<InstanceRun>((resolvePromise, reject) => {
    const child = spawn(process.execPath, [INSTANCE_ENTRY, ...args], {
      cwd: CONNECTOR_ROOT,
      env: { ...process.env, ...env },
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (chunk: Buffer) => {
      stdout += chunk.toString('utf8');
    });
    child.stderr.on('data', (chunk: Buffer) => {
      stderr += chunk.toString('utf8');
    });
    const timer = setTimeout(() => {
      child.kill('SIGKILL');
      reject(new Error(`instance entry timed out: ${args.join(' ')}`));
    }, 30_000);
    child.on('error', (err) => {
      clearTimeout(timer);
      reject(err);
    });
    child.on('close', (code) => {
      clearTimeout(timer);
      resolvePromise({ code: code ?? -1, stdout, stderr });
    });
  });
}

function expectJson(stdout: string): any {
  assert.equal(stdout.trim().startsWith('{'), true, `stdout must be JSON only: ${stdout}`);
  return JSON.parse(stdout);
}

function assertNoSecrets(output: string, secrets: string[]): void {
  for (const secret of secrets) {
    assert.equal(output.includes(secret), false, `output must not contain secret ${secret.slice(0, 10)}...`);
  }
}

test('status --json: fixed fields, online confirmed by center, and no secret material', async () => {
  const center = await startFakeCenter(certs);
  try {
    const connector = center.mintConnector('alice');
    connector.online = true;
    const pat = center.mintPat('alice');
    const credential = connector.credential;
    const tlsKeyMarker = 'TLS_PRIVATE_KEY_SECRET_MARKER_7f3a';
    const tlsCertMarker = 'TLS_CERTIFICATE_SECRET_MARKER_9b2c';
    const caMarker = 'CA_CERTIFICATE_SECRET_MARKER_4d1e';

    await withFixture(
      {
        pat,
        connector: { connector_id: connector.connector_id, credential, online: true },
        centerUrl: center.url,
        caCertFile: certs.caCert,
        configOverrides: {},
      },
      async (fixture) => {
        writeFileSync(
          join(fixture.dataDir, 'secrets', 'tls.key'),
          `-----BEGIN PRIVATE KEY-----\n${tlsKeyMarker}\n-----END PRIVATE KEY-----\n`,
          { mode: 0o600 },
        );
        writeFileSync(
          join(fixture.dataDir, 'secrets', 'tls.crt'),
          `-----BEGIN CERTIFICATE-----\n${tlsCertMarker}\n-----END CERTIFICATE-----\n`,
          { mode: 0o600 },
        );
        const caText = readFileSync(certs.caCert, 'utf8');
        const caBody = caText.replace(/-----[^-]+-----/g, '').replace(/\s+/g, '');
        assert.equal(caBody.includes(caMarker), false, 'sanity: fixture CA does not contain marker');
        assert.equal(caText.length > 100, true);

        const start = Date.now();
        const result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
        assert.equal(result.code, 0, result.stderr);
        assert.equal(result.stderr, '');
        const json = expectJson(result.stdout);
        assert.deepEqual(Object.keys(json), [
          'install_kind',
          'install_dir',
          'config_path',
          'pat_file',
          'center_url',
          'process_state',
          'online',
          'control_entry',
        ]);
        assert.equal(json.install_kind, 'standalone');
        assert.equal(json.install_dir, fixture.root);
        assert.equal(json.config_path, fixture.configPath);
        assert.equal(json.pat_file, fixture.patFile);
        assert.equal(json.center_url, center.url);
        assert.equal(json.process_state, 'stopped');
        assert.equal(json.online, true);
        assert.equal(json.control_entry, fixture.controlEntry);
        assert.equal(Date.now() - start < 5000, true, 'status must not hang on the center query');
        assertNoSecrets(result.stdout + result.stderr, [pat, credential, tlsKeyMarker, tlsCertMarker, caBody.slice(0, 80)]);
        assert.equal(center.requestsFor('/api/v1/connectors/detail').length, 1);
        const detailRequest = center.requestsFor('/api/v1/connectors/detail')[0];
        assert.equal(detailRequest.headers.authorization, `Bearer ${pat}`);
      },
    );
  } finally {
    await center.stop();
  }
});

// ---------------------------------------------------------------------------
// online matrix: true / false / unknown (the center query must never fail status)
// ---------------------------------------------------------------------------

async function withRawCenter<T>(
  handler: (req: import('node:http').IncomingMessage, res: import('node:http').ServerResponse) => void,
  fn: (url: string) => Promise<T>,
): Promise<T> {
  const server = https.createServer(
    { cert: readFileSync(certs.centerCert), key: readFileSync(certs.centerKey) },
    handler,
  );
  await new Promise<void>((resolvePromise, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => resolvePromise());
  });
  const address = server.address();
  assert.ok(address && typeof address === 'object');
  try {
    return await fn(`https://127.0.0.1:${address.port}`);
  } finally {
    await new Promise<void>((resolvePromise) => {
      server.close(() => resolvePromise());
      server.closeAllConnections?.();
    });
  }
}

test('status --json: online=false when the center confirms the connector is offline', async () => {
  const center = await startFakeCenter(certs);
  try {
    const connector = center.mintConnector('alice');
    connector.online = false;
    const pat = center.mintPat('alice');
    await withFixture({ pat, connector, centerUrl: center.url, caCertFile: certs.caCert }, async (fixture) => {
      const result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
      assert.equal(result.code, 0, result.stderr);
      const json = expectJson(result.stdout);
      assert.equal(json.online, false);
      assert.equal(center.requestsFor('/api/v1/connectors/detail').length, 1);
    });
  } finally {
    await center.stop();
  }
});

test('status --json: online=unknown with no PAT, and the center is not contacted', async () => {
  const center = await startFakeCenter(certs);
  try {
    const connector = center.mintConnector('alice');
    connector.online = true;
    await withFixture({ pat: null, connector, centerUrl: center.url, caCertFile: certs.caCert }, async (fixture) => {
      const result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
      assert.equal(result.code, 0, result.stderr);
      const json = expectJson(result.stdout);
      assert.equal(json.online, 'unknown');
      assert.equal(json.process_state, 'stopped');
      assert.equal(center.requestsFor('/api/v1/connectors/detail').length, 0);
    });
  } finally {
    await center.stop();
  }
});

test('status --json: online=unknown for invalid PAT files, wrong-owner PAT, unreachable center and missing CA', async () => {
  const center = await startFakeCenter(certs);
  try {
    const connector = center.mintConnector('alice');
    connector.online = true;
    const alicePat = center.mintPat('alice');
    const bobPat = center.mintPat('bob');

    // PAT file containing a control character / whitespace is treated as invalid, never queried.
    await withFixture(
      { pat: `${alicePat} extra`, connector, centerUrl: center.url, caCertFile: certs.caCert },
      async (fixture) => {
        const result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
        assert.equal(result.code, 0, result.stderr);
        assert.equal(expectJson(result.stdout).online, 'unknown');
        assert.equal(result.stdout.includes(alicePat), false);
      },
    );
    assert.equal(center.requestsFor('/api/v1/connectors/detail').length, 0);

    // PAT belonging to another user: the center answers 404 -> unknown (never false).
    await withFixture({ pat: bobPat, connector, centerUrl: center.url, caCertFile: certs.caCert }, async (fixture) => {
      const result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
      assert.equal(result.code, 0, result.stderr);
      const json = expectJson(result.stdout);
      assert.equal(json.online, 'unknown');
      assert.equal(result.stdout.includes(bobPat), false);
      assert.equal(result.stderr.includes(bobPat), false);
    });
    assert.equal(center.requestsFor('/api/v1/connectors/detail').length, 1);

    // Unknown token -> 401 -> unknown.
    await withFixture(
      { pat: 'fspat_unknown_token_0123456789', connector, centerUrl: center.url, caCertFile: certs.caCert },
      async (fixture) => {
        const result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
        assert.equal(result.code, 0, result.stderr);
        assert.equal(expectJson(result.stdout).online, 'unknown');
      },
    );

    // Unreachable center (closed port) -> unknown.
    const closedPort = await getFreePort('127.0.0.1');
    await withFixture(
      { pat: alicePat, connector, centerUrl: `https://127.0.0.1:${closedPort}`, caCertFile: certs.caCert },
      async (fixture) => {
        const result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
        assert.equal(result.code, 0, result.stderr);
        assert.equal(expectJson(result.stdout).online, 'unknown');
        assert.equal(result.stdout.includes(alicePat), false);
      },
    );

    // Missing CA file referenced by config -> unknown (never skip TLS verification).
    await withFixture(
      {
        pat: alicePat,
        connector,
        centerUrl: center.url,
        caCertFile: join(certDir, 'missing-ca.crt'),
      },
      async (fixture) => {
        const result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
        assert.equal(result.code, 0, result.stderr);
        assert.equal(expectJson(result.stdout).online, 'unknown');
      },
    );
    // None of the failure paths leaked secrets.
    const serialized = JSON.stringify([...center.connectors.values()]);
    assert.equal(serialized.includes('fspat_'), false);
  } finally {
    await center.stop();
  }
});

test('status --json: malformed 200, 500, 401 and timeout responses all map to online=unknown', async () => {
  const connectorId = '22222222-2222-4222-8222-222222222222';
  const connector = { connector_id: connectorId, credential: 'fsc_unknown_matrix_credential' };
  const pat = 'fspat_unknown_matrix_pat_0123456789';

  const modes: Array<{
    name: string;
    expectedReason: string;
    handler: (req: import('node:http').IncomingMessage, res: import('node:http').ServerResponse) => void;
  }> = [
    {
      name: 'malformed 200 without boolean online',
      expectedReason: 'protocol',
      handler: (_req, res) => {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ connector_id: connectorId, owner: { user_id: 'u', display_name: 'U' } }));
      },
    },
    {
      name: '500 problem',
      expectedReason: 'center_error',
      handler: (_req, res) => {
        res.writeHead(500, { 'Content-Type': 'application/problem+json' });
        res.end(JSON.stringify({ code: 'service.unavailable', status: 500, title: 'Unavailable' }));
      },
    },
    {
      name: '401 token rejected',
      expectedReason: 'token_rejected',
      handler: (_req, res) => {
        res.writeHead(401, { 'Content-Type': 'application/problem+json' });
        res.end(JSON.stringify({ code: 'auth.token_invalid', status: 401, title: 'Invalid' }));
      },
    },
    {
      name: 'non-JSON 200',
      expectedReason: 'protocol',
      handler: (_req, res) => {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end('not json');
      },
    },
  ];

  for (const mode of modes) {
    await withRawCenter(mode.handler, async (url) => {
      await withFixture(
        { pat, connector, centerUrl: url, caCertFile: certs.caCert },
        async (fixture) => {
          const result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
          assert.equal(result.code, 0, `${mode.name}: ${result.stderr}`);
          const json = expectJson(result.stdout);
          assert.equal(json.online, 'unknown', mode.name);
          assert.equal(result.stdout.includes(pat), false, mode.name);
          assert.equal(result.stderr.includes(pat), false, mode.name);
          assert.equal(result.stderr.includes(connector.credential), false, mode.name);
        },
      );
    });
  }

  // Timeout: the server accepts the request but never answers; a short injected timeout keeps
  // the test fast and proves the helper degrades to unknown instead of hanging or failing.
  await withRawCenter(
    () => {
      /* never respond */
    },
    async (url) => {
      await withFixture({ pat, connector, centerUrl: url, caCertFile: certs.caCert }, async (fixture) => {
        const start = Date.now();
        const result = await runInProcess(['status', '--json', '--install-dir', fixture.root], {
          onlineTimeoutMs: 150,
        });
        assert.equal(result.code, 0, result.stderr);
        assert.equal(expectJson(result.stdout).online, 'unknown');
        assert.equal(Date.now() - start < 3000, true, 'short timeout must bound the online query');
      });
    },
  );
});

// ---------------------------------------------------------------------------
// info --json and human output
// ---------------------------------------------------------------------------

test('info --json: installation metadata, no center query, no secrets; human output is Chinese', async () => {
  const center = await startFakeCenter(certs);
  try {
    const connector = center.mintConnector('alice');
    const pat = center.mintPat('alice');
    const credential = connector.credential;
    await withFixture(
      { pat, connector, centerUrl: center.url, caCertFile: certs.caCert, sourceVersion: '9.9.9' },
      async (fixture) => {
        const result = await runInProcess(['info', '--json', '--install-dir', fixture.root]);
        assert.equal(result.code, 0, result.stderr);
        assert.equal(result.stderr, '');
        const json = expectJson(result.stdout);
        assert.deepEqual(Object.keys(json), [
          'install_format',
          'install_kind',
          'install_dir',
          'config_path',
          'pat_file',
          'center_url',
          'control_entry',
          'source_version',
          'mcp_url',
        ]);
        assert.equal(json.install_format, 1);
        assert.equal(json.install_kind, 'standalone');
        assert.equal(json.install_dir, fixture.root);
        assert.equal(json.config_path, fixture.configPath);
        assert.equal(json.pat_file, fixture.patFile);
        assert.equal(json.center_url, center.url);
        assert.equal(json.control_entry, fixture.controlEntry);
        assert.equal(json.source_version, '9.9.9');
        assert.equal(json.mcp_url, 'http://127.0.0.1:19045/mcp');
        assert.equal(center.requests.length, 0, 'info must not contact the center');
        assertNoSecrets(result.stdout, [pat, credential]);

        const human = await runInProcess(['info', '--install-dir', fixture.root]);
        assert.equal(human.code, 0, human.stderr);
        assert.equal(human.stderr, '');
        for (const expected of ['feedstock 连接器安装信息', '安装类型', '安装目录', '配置文件', 'PAT 文件', '中心地址', '控制入口', 'MCP 地址', 'http://127.0.0.1:19045/mcp', '版本', '9.9.9', 'feedstock-connector status']) {
          assert.equal(human.stdout.includes(expected), true, `info human output missing ${expected}`);
        }
        assertNoSecrets(human.stdout + human.stderr, [pat, credential]);
      },
    );
  } finally {
    await center.stop();
  }
});

test('status human output: Chinese status labels and actionable next steps for stopped/offline/unknown', async () => {
  const center = await startFakeCenter(certs);
  try {
    const connector = center.mintConnector('alice');
    connector.online = false;
    const pat = center.mintPat('alice');
    await withFixture({ pat, connector, centerUrl: center.url, caCertFile: certs.caCert }, async (fixture) => {
      const stopped = await runInProcess(['status', '--install-dir', fixture.root]);
      assert.equal(stopped.code, 0, stopped.stderr);
      assert.equal(stopped.stderr, '');
      for (const expected of [
        'feedstock 连接器状态',
        '进程状态:   未运行 (stopped)',
        '中心在线:   离线（中心尚未确认在线） (false)',
        'feedstock-connector start',
      ]) {
        assert.equal(stopped.stdout.includes(expected), true, `status human output missing ${expected}`);
      }
      assertNoSecrets(stopped.stdout, [pat, connector.credential]);
    });

    // Running process + offline center: next steps point at logs/status, not start.
    const runningCenter = await startFakeCenter(certs);
    try {
      const runningConnector = runningCenter.mintConnector('alice');
      runningConnector.online = false;
      const runningPat = runningCenter.mintPat('alice');
      await withFixture(
        { pat: runningPat, connector: runningConnector, centerUrl: runningCenter.url, caCertFile: certs.caCert },
        async (fixture) => {
          const child = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)', 'server.js'], {
            stdio: 'ignore',
          });
          try {
            mkdirSync(join(fixture.root, '.run'), { recursive: true });
            writeFileSync(join(fixture.root, '.run', 'connector.pid'), `${child.pid}\n`);
            // Give the child a moment to appear in /proc.
            await new Promise((resolvePromise) => setTimeout(resolvePromise, 100));
            const running = await runInProcess(['status', '--install-dir', fixture.root]);
            assert.equal(running.code, 0, running.stderr);
            assert.equal(running.stdout.includes('进程状态:   运行中 (running)'), true, running.stdout);
            assert.equal(running.stdout.includes('中心在线:   离线（中心尚未确认在线） (false)'), true, running.stdout);
            assert.equal(running.stdout.includes('feedstock-connector logs --lines 100'), true, running.stdout);
            assert.equal(running.stdout.includes('连接器进程已运行，但中心尚未确认在线'), true, running.stdout);
          } finally {
            child.kill('SIGKILL');
            await new Promise((resolvePromise) => child.once('exit', () => resolvePromise(undefined)));
          }
        },
      );
    } finally {
      await runningCenter.stop();
    }
  } finally {
    await center.stop();
  }
});

test('status human output: missing PAT and unreachable center give accurate troubleshooting hints without secrets', async () => {
  const closedPort = await getFreePort('127.0.0.1');
  await withFixture(
    { pat: null, connector: { connector_id: '33333333-3333-4333-8333-333333333333', credential: 'fsc_missing_pat_credential' }, centerUrl: `https://127.0.0.1:${closedPort}`, caCertFile: certs.caCert },
    async (fixture) => {
      const missingPat = await runInProcess(['status', '--install-dir', fixture.root]);
      assert.equal(missingPat.code, 0, missingPat.stderr);
      assert.equal(missingPat.stdout.includes('未找到可用的 PAT 文件'), true, missingPat.stdout);
      assert.equal(missingPat.stdout.includes('feedstock-connector setup'), true, missingPat.stdout);
      assertNoSecrets(missingPat.stdout, ['fsc_missing_pat_credential']);
    },
  );

  await withFixture(
    { pat: 'fspat_unreachable_center_pat_0123456789', connector: { connector_id: '44444444-4444-4444-8444-444444444444', credential: 'fsc_unreachable_credential' }, centerUrl: `https://127.0.0.1:${closedPort}`, caCertFile: certs.caCert },
    async (fixture) => {
      const unreachable = await runInProcess(['status', '--install-dir', fixture.root]);
      assert.equal(unreachable.code, 0, unreachable.stderr);
      assert.equal(unreachable.stdout.includes('无法连接中心'), true, unreachable.stdout);
      assert.equal(unreachable.stdout.includes('feedstock-connector logs --lines 100'), true, unreachable.stdout);
      assertNoSecrets(unreachable.stdout + unreachable.stderr, ['fspat_unreachable_center_pat_0123456789', 'fsc_unreachable_credential']);
    },
  );
});

// ---------------------------------------------------------------------------
// Process state detection
// ---------------------------------------------------------------------------

async function withServerLikeChild<T>(fn: (pid: number) => Promise<T>): Promise<T> {
  const child = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)', 'server.js'], { stdio: 'ignore' });
  try {
    await new Promise((resolvePromise) => setTimeout(resolvePromise, 100));
    assert.ok(child.pid);
    return await fn(child.pid);
  } finally {
    child.kill('SIGKILL');
    await new Promise((resolvePromise) => child.once('exit', () => resolvePromise(undefined)));
  }
}

test('process_state: derived from pid file for standalone/windows, guarded against stale pid reuse', async () => {
  await withFixture({ pat: null }, async (fixture) => {
    // No pid file -> stopped.
    let result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
    assert.equal(expectJson(result.stdout).process_state, 'stopped');

    // Missing pid file directory is fine.
    mkdirSync(join(fixture.root, '.run'), { recursive: true });
    await withServerLikeChild(async (pid) => {
      writeFileSync(join(fixture.root, '.run', 'connector.pid'), `${pid}\n`);
      result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
      assert.equal(expectJson(result.stdout).process_state, 'running');

      // Explicit --process-state overrides local detection.
      const override = await runInProcess(['status', '--json', '--install-dir', fixture.root, '--process-state', 'stopped']);
      assert.equal(expectJson(override.stdout).process_state, 'stopped');
    });
    // The child is gone now; the stale pid file must not report running.
    result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
    assert.equal(expectJson(result.stdout).process_state, 'stopped');

    // A live pid that is not the connector (pid reuse) must not report running.
    await withFixtureUnrelatedChild(async (pid) => {
      writeFileSync(join(fixture.root, '.run', 'connector.pid'), `${pid}\n`);
      result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
      assert.equal(expectJson(result.stdout).process_state, 'stopped');
    });

    // Corrupt / symlinked pid files are never treated as running.
    writeFileSync(join(fixture.root, '.run', 'connector.pid'), 'not-a-pid\n');
    result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
    assert.equal(expectJson(result.stdout).process_state, 'stopped');

    // Invalid explicit state is a usage error (exit 2, no JSON).
    const invalid = await runInProcess(['status', '--json', '--install-dir', fixture.root, '--process-state', 'bogus']);
    assert.equal(invalid.code, 2);
    assert.equal(invalid.stdout, '');
    assert.match(invalid.stderr, /--process-state/);
  });
});

async function withFixtureUnrelatedChild<T>(fn: (pid: number) => Promise<T>): Promise<T> {
  const child = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], { stdio: 'ignore' });
  try {
    await new Promise((resolvePromise) => setTimeout(resolvePromise, 100));
    assert.ok(child.pid);
    return await fn(child.pid);
  } finally {
    child.kill('SIGKILL');
    await new Promise((resolvePromise) => child.once('exit', () => resolvePromise(undefined)));
  }
}

test('windows install kind: installer-style install.env (BOM/CRLF/quoted DATA_DIR) and logs pid file', async () => {
  const connector = { connector_id: '55555555-5555-4555-8555-555555555555', credential: 'fsc_windows_kind_credential' };
  await withFixture(
    {
      kind: 'windows',
      connector,
      centerUrl: 'https://127.0.0.1:1',
      caCertFile: certs.caCert,
      pat: null,
      envText: (fixture) =>
        [
          '\uFEFF# feedstock 连接器安装状态（Windows）',
          'INSTALL_FORMAT=1',
          `INSTALL_DIR="${fixture.root}"`,
          'INSTALL_KIND=windows',
          `DATA_DIR="${fixture.dataDir}"`,
          'SOURCE_VERSION="2.0.0"',
          'GLOBAL_CLI_PATH=C:\\Users\\alice\\AppData\\Local\\feedstock-connector\\bin\\feedstock-connector.cmd',
          '',
        ].join('\r\n'),
    },
    async (fixture) => {
      const info = await runInProcess(['info', '--json', '--install-dir', fixture.root]);
      assert.equal(info.code, 0, info.stderr);
      const infoJson = expectJson(info.stdout);
      assert.equal(infoJson.install_kind, 'windows');
      assert.equal(infoJson.control_entry, join(fixture.root, 'connector.cmd'));
      assert.equal(infoJson.config_path, join(fixture.dataDir, 'connector.json'));
      assert.equal(infoJson.pat_file, join(fixture.dataDir, 'secrets', 'pat.txt'));
      assert.equal(infoJson.source_version, '2.0.0');

      // No logs/connector.pid -> stopped.
      const stopped = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
      assert.equal(stopped.code, 0, stopped.stderr);
      assert.equal(expectJson(stopped.stdout).process_state, 'stopped');

      // logs/connector.pid pointing at a server-like node process -> running.
      mkdirSync(join(fixture.root, 'logs'), { recursive: true });
      await withServerLikeChild(async (pid) => {
        writeFileSync(join(fixture.root, 'logs', 'connector.pid'), `${pid}\n`);
        const running = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
        assert.equal(expectJson(running.stdout).process_state, 'running');
      });
    },
  );
});

// ---------------------------------------------------------------------------
// install.env parsing and invalid installation handling
// ---------------------------------------------------------------------------

test('parseInstallEnv: BOM, CRLF, comments, quoted values and installer escaping', () => {
  const text = [
    '\uFEFF# comment',
    'INSTALL_FORMAT=1',
    'INSTALL_KIND=standalone',
    'INSTALL_DIR="/opt/feed stock/connector"',
    'QUOTED="a\\\\b\\"c$$d"',
    "SINGLE='q v'",
    'PLAIN=value with spaces ',
    '',
    'NO_EQUALS',
    '=bad',
  ].join('\r\n');
  const parsed = parseInstallEnv(text);
  assert.equal(parsed.INSTALL_FORMAT, '1');
  assert.equal(parsed.INSTALL_KIND, 'standalone');
  assert.equal(parsed.INSTALL_DIR, '/opt/feed stock/connector');
  assert.equal(parsed.QUOTED, 'a\\b"c$d');
  assert.equal(parsed.SINGLE, 'q v');
  assert.equal(parsed.PLAIN, 'value with spaces');
  assert.equal('NO_EQUALS' in parsed, false);
  assert.equal('' in parsed, false);
});

test('status/info reject incomplete or corrupted installations with exit 2 and no JSON', async () => {
  const emptyDir = makeTempDir('instance-empty-');
  try {
    const missing = await runInProcess(['status', '--json', '--install-dir', emptyDir]);
    assert.equal(missing.code, 2);
    assert.equal(missing.stdout, '');
    assert.match(missing.stderr, /缺少 install\.env/);
    assert.match(missing.stderr, /下一步/);

    const missingInfo = await runInProcess(['info', '--json', '--install-dir', emptyDir]);
    assert.equal(missingInfo.code, 2);
    assert.equal(missingInfo.stdout, '');
  } finally {
    removeDir(emptyDir);
  }

  // Bad INSTALL_FORMAT.
  await withFixture({ pat: null, envText: (fixture) => `INSTALL_FORMAT=2\nINSTALL_DIR=${fixture.root}\nINSTALL_KIND=standalone\n` }, async (fixture) => {
    const result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
    assert.equal(result.code, 2);
    assert.equal(result.stdout, '');
    assert.match(result.stderr, /INSTALL_FORMAT/);
  });

  // Missing INSTALL_KIND (old layout is explicitly unsupported).
  await withFixture(
    {
      pat: null,
      envText: (fixture) => `INSTALL_FORMAT=1\nINSTALL_DIR=${fixture.root}\nCONNECTOR_DATA_DIR=${fixture.dataDir}\n`,
    },
    async (fixture) => {
      const result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
      assert.equal(result.code, 2);
      assert.equal(result.stdout, '');
      assert.match(result.stderr, /INSTALL_KIND/);
      assert.match(result.stderr, /重装|升级/);
    },
  );

  // Invalid INSTALL_KIND.
  await withFixture(
    { pat: null, envText: (fixture) => `INSTALL_FORMAT=1\nINSTALL_DIR=${fixture.root}\nINSTALL_KIND=bogus\n` },
    async (fixture) => {
      const result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
      assert.equal(result.code, 2);
      assert.match(result.stderr, /INSTALL_KIND/);
    },
  );

  // INSTALL_DIR mismatch (install directory moved/copied incorrectly).
  await withFixture(
    { pat: null, envText: (fixture) => `INSTALL_FORMAT=1\nINSTALL_DIR=/somewhere/else\nINSTALL_KIND=standalone\n` },
    async (fixture) => {
      const result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
      assert.equal(result.code, 2);
      assert.match(result.stderr, /INSTALL_DIR/);
    },
  );

  // --install-kind conflicting with install.env.
  await withFixture({ pat: null }, async (fixture) => {
    const result = await runInProcess(['status', '--json', '--install-dir', fixture.root, '--install-kind', 'container']);
    assert.equal(result.code, 2);
    assert.equal(result.stdout, '');
  });

  // Missing control entry.
  await withFixture({ pat: null }, async (fixture) => {
    const { rmSync } = await import('node:fs');
    rmSync(fixture.controlEntry);
    const result = await runInProcess(['status', '--json', '--install-dir', fixture.root]);
    assert.equal(result.code, 2);
    assert.equal(result.stdout, '');
    assert.match(result.stderr, /控制入口/);
  });

  // Missing connector.json -> not configured; both status and info fail with setup hint.
  await withFixture({ pat: 'fspat_marker_secret_pat_0123456789' }, async (fixture) => {
    const { rmSync } = await import('node:fs');
    rmSync(fixture.configPath);
    for (const command of ['status', 'info']) {
      const result = await runInProcess([command, '--json', '--install-dir', fixture.root]);
      assert.equal(result.code, 2, command);
      assert.equal(result.stdout, '', command);
      assert.match(result.stderr, /尚未完成 setup/);
      assert.match(result.stderr, /feedstock-connector setup/);
      assert.equal(result.stderr.includes('fspat_marker_secret_pat_0123456789'), false);
    }
  });

  // Invalid connector.json: no raw config content / secrets in stderr.
  await withFixture({ pat: null }, async (fixture) => {
    writeFileSync(fixture.configPath, '{"credential":"fsc_invalid_config_secret_marker","broken":');
    for (const command of ['status', 'info']) {
      const result = await runInProcess([command, '--json', '--install-dir', fixture.root]);
      assert.equal(result.code, 2, command);
      assert.equal(result.stdout, '', command);
      assert.match(result.stderr, /配置无效/);
      assert.equal(result.stderr.includes('fsc_invalid_config_secret_marker'), false);
    }
  });
});

test('container-internal mode: install.env is absent while --install-kind/--data-dir/--control-entry/--source-version are passed', async () => {
  const center = await startFakeCenter(certs);
  try {
    const connector = center.mintConnector('alice');
    connector.online = true;
    const pat = center.mintPat('alice');
    const baseDir = makeTempDir('instance-container-internal-');
    try {
      // Simulates the host install dir path as seen from the host, not mounted in the container.
      const hostRoot = join(baseDir, 'host install');
      const dataDir = join(baseDir, 'mounted-data');
      mkdirSync(join(dataDir, 'secrets'), { recursive: true });
      const hostControlEntry = join(hostRoot, 'connector.sh');
      const rawConfig = {
        connector_id: connector.connector_id,
        credential: connector.credential,
        center_url: center.url,
        ca_cert_file: join(dataDir, 'secrets', 'ca.crt'),
        listen_host: '0.0.0.0',
        listen_port: 19443,
        tls_cert_file: '/data/secrets/tls.crt',
        tls_key_file: '/data/secrets/tls.key',
        public_fetch_url: 'https://localhost:19443/v1/files/content',
        local_api_url: 'https://127.0.0.1:19443',
        storage_dir: '/data/storage',
        allowed_origins: [],
        software_version: '0.1.0',
        heartbeat_interval_ms: 15000,
      };
      writeFileSync(join(dataDir, 'connector.json'), JSON.stringify(rawConfig, null, 2));
      writeFileSync(join(dataDir, 'secrets', 'ca.crt'), readFileSync(certs.caCert));
      writeFileSync(join(dataDir, 'secrets', 'pat.txt'), `${pat}\n`, { mode: 0o600 });

      const hostDataDir = join(hostRoot, 'data');
      const result = await runInProcess([
        'status',
        '--json',
        '--install-dir',
        hostRoot,
        '--data-dir',
        dataDir,
        '--display-data-dir',
        hostDataDir,
        '--install-kind',
        'container',
        '--control-entry',
        hostControlEntry,
        '--process-state',
        'running',
        '--source-version',
        '3.2.1',
      ]);
      assert.equal(result.code, 0, result.stderr);
      const json = expectJson(result.stdout);
      assert.equal(json.install_kind, 'container');
      assert.equal(json.install_dir, hostRoot);
      assert.equal(json.config_path, join(hostDataDir, 'connector.json'), 'config_path reports the host path');
      assert.equal(json.pat_file, join(hostDataDir, 'secrets', 'pat.txt'), 'pat_file reports the host path');
      assert.equal(json.center_url, center.url);
      assert.equal(json.process_state, 'running');
      assert.equal(json.online, true);
      assert.equal(json.control_entry, hostControlEntry);
      assert.equal(result.stdout.includes(pat), false);

      const info = await runInProcess([
        'info',
        '--json',
        '--install-dir',
        hostRoot,
        '--data-dir',
        dataDir,
        '--display-data-dir',
        hostDataDir,
        '--install-kind',
        'container',
        '--control-entry',
        hostControlEntry,
        '--source-version',
        '3.2.1',
      ]);
      assert.equal(info.code, 0, info.stderr);
      const infoJson = expectJson(info.stdout);
      assert.equal(infoJson.install_kind, 'container');
      assert.equal(infoJson.source_version, '3.2.1');
      assert.equal(infoJson.config_path, join(hostDataDir, 'connector.json'));

      // Without --data-dir and without install.env the call must be rejected.
      const bad = await runInProcess([
        'status',
        '--json',
        '--install-dir',
        hostRoot,
        '--install-kind',
        'container',
        '--control-entry',
        hostControlEntry,
      ]);
      assert.equal(bad.code, 2);
      assert.equal(bad.stdout, '');
      assert.match(bad.stderr, /--data-dir/);
    } finally {
      removeDir(baseDir);
    }
  } finally {
    await center.stop();
  }
});

// ---------------------------------------------------------------------------
// Executable entrypoint (dist/instance.js)
// ---------------------------------------------------------------------------

test('dist/instance.js: help/version/unknown command/option exit codes and JSON-only stdout', async () => {
  const help = await runEntry(['--help']);
  assert.equal(help.code, 0, help.stderr);
  assert.equal(help.stderr, '');
  for (const word of ['status', 'info', '--json', '--install-dir', '--home', '--help']) {
    assert.equal(help.stdout.includes(word), true, `help missing ${word}`);
  }

  const noArgs = await runEntry([]);
  assert.equal(noArgs.code, 0, noArgs.stderr);
  assert.equal(noArgs.stdout, help.stdout);

  const helpCmd = await runEntry(['help']);
  assert.equal(helpCmd.code, 0, helpCmd.stderr);
  assert.equal(helpCmd.stdout, help.stdout);

  for (const cmd of ['status', 'info']) {
    const cmdHelp = await runEntry([cmd, '--help']);
    assert.equal(cmdHelp.code, 0, cmdHelp.stderr);
    assert.equal(cmdHelp.stdout.includes('--json'), true);
    assert.equal(cmdHelp.stdout.includes(cmd), true);
  }

  const helpStatus = await runEntry(['help', 'status']);
  assert.equal(helpStatus.code, 0, helpStatus.stderr);
  assert.equal(helpStatus.stdout.includes('--json'), true);

  const version = await runEntry(['--version']);
  assert.equal(version.code, 0, version.stderr);
  assert.match(version.stdout, /^feedstock-connector \d+\.\d+\.\d+(?:-[0-9a-f]{7,40})?\n$/);

  for (const argv of [['bogus'], ['help', 'bogus'], ['status', '--bogus'], ['status', 'extra'], ['--version', 'extra']]) {
    const res = await runEntry(argv);
    assert.equal(res.code, 2, `${argv.join(' ')}: ${res.stderr}`);
    assert.equal(res.stdout, '', `${argv.join(' ')} must not write to stdout`);
    assert.match(res.stderr, /错误：|下一步：/, argv.join(' '));
  }

  // A valid status call through the compiled entrypoint: stdout is JSON only, exit 0, online known.
  const center = await startFakeCenter(certs);
  try {
    const connector = center.mintConnector('alice');
    connector.online = true;
    const pat = center.mintPat('alice');
    await withFixture(
      { pat, connector, centerUrl: center.url, caCertFile: certs.caCert },
      async (fixture) => {
        const res = await runEntry(['status', '--json', '--install-dir', fixture.root]);
        assert.equal(res.code, 0, res.stderr);
        assert.equal(res.stderr, '');
        const json = expectJson(res.stdout);
        assert.equal(json.online, true);
        assert.equal(res.stdout.includes(pat), false);
        assert.equal(res.stdout.includes(connector.credential), false);
      },
    );
  } finally {
    await center.stop();
  }
});

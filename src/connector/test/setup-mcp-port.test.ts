// setup --mcp-port / CONNECTOR_MCP_PORT: default derivation, custom port, env override,
// conflict/occupied/invalid validation, and preservation on reconfigure.

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import net from 'node:net';
import { join } from 'node:path';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { FakeSetupCenter } from './helpers/fake-setup-center';
import { baseSetupArgs, caFingerprintOf, runSetupWithIo, writePatFile } from './helpers/setup-testkit';
import { getFreePort } from './helpers/stack';
import { makeTempDir, removeDir } from './helpers/tmp';
import { loadConfig } from '../src/config';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('setup-mcp-certs-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

async function withSetupCase(
  fn: (context: { center: FakeSetupCenter; dir: string; port: number; patFile: string; installDir: string }) => Promise<void>,
): Promise<void> {
  const center = new FakeSetupCenter({ certs });
  await center.start();
  const dir = makeTempDir('setup-mcp-');
  try {
    const patToken = center.mintPat('alice', 'setup-mcp-port');
    const patFile = writePatFile(dir, patToken);
    const port = await getFreePort('127.0.0.1');
    await fn({ center, dir, port, patFile, installDir: join(dir, 'install') });
  } finally {
    await center.stop();
    removeDir(dir);
  }
}

function rawConfigOf(installDir: string): Record<string, any> {
  return JSON.parse(readFileSync(join(installDir, 'connector.json'), 'utf8'));
}

test('non-interactive setup defaults mcp_listen_port to listen_port + 1 and reports the MCP address', async () => {
  await withSetupCase(async ({ center, port, patFile, installDir }) => {
    const out = await runSetupWithIo(baseSetupArgs({ center, dir: installDir, port, caFingerprint: caFingerprintOf(certs), extra: ['--pat-file', patFile] }));
    assert.equal(out.code, 0, out.stderr);
    assert.equal(out.stderr, '');
    const raw = rawConfigOf(installDir);
    assert.equal(raw.listen_port, port);
    assert.equal(raw.mcp_listen_port, port + 1);
    assert.equal(loadConfig(join(installDir, 'connector.json')).mcp_listen_port, port + 1);
    assert.match(out.stdout, new RegExp(`MCP 地址:\\s+http://127\\.0\\.0\\.1:${port + 1}/mcp`));
    assert.match(out.stdout, /无需 CA/);
    assert.match(out.stdout, /mcp config --client/);
  });
});

test('--mcp-port sets a custom MCP port and must differ from listen_port', async () => {
  await withSetupCase(async ({ center, dir, port, patFile, installDir }) => {
    let customMcpPort = await getFreePort('127.0.0.1');
    while (customMcpPort === port) customMcpPort = await getFreePort('127.0.0.1');
    const out = await runSetupWithIo([
      ...baseSetupArgs({ center, dir: installDir, port, mcpPort: customMcpPort, caFingerprint: caFingerprintOf(certs), extra: ['--pat-file', patFile] }),
    ]);
    assert.equal(out.code, 0, out.stderr);
    const raw = rawConfigOf(installDir);
    assert.equal(raw.mcp_listen_port, customMcpPort);
    assert.equal(loadConfig(join(installDir, 'connector.json')).mcp_listen_port, customMcpPort);
    assert.match(out.stdout, new RegExp(`http://127\\.0\\.0\\.1:${customMcpPort}/mcp`));
    assert.equal(center.requestsFor('/api/v1/connectors/create').length, 1);

    // Same as listen_port is rejected before any center request or file write.
    const conflictDir = join(dir, 'conflict');
    const conflict = await runSetupWithIo([
      ...baseSetupArgs({ center, dir: conflictDir, port, mcpPort: port, caFingerprint: caFingerprintOf(certs), extra: ['--pat-file', patFile] }),
    ]);
    assert.equal(conflict.code, 2);
    assert.match(conflict.stderr, /MCP 端口不能与连接器监听端口相同/);
    assert.equal(existsSync(join(conflictDir, 'connector.json')), false);
    assert.equal(center.requestsFor('/api/v1/connectors/create').length, 1, 'conflict must not reach the center');
  });
});

test('CONNECTOR_MCP_PORT is used when --mcp-port is absent and --mcp-port takes precedence', async () => {
  await withSetupCase(async ({ center, dir, port, patFile, installDir }) => {
    let envPort = await getFreePort('127.0.0.1');
    while (envPort === port) envPort = await getFreePort('127.0.0.1');
    const out = await runSetupWithIo(
      baseSetupArgs({ center, dir: installDir, port, caFingerprint: caFingerprintOf(certs), extra: ['--pat-file', patFile] }),
      { env: { CONNECTOR_MCP_PORT: String(envPort) } },
    );
    assert.equal(out.code, 0, out.stderr);
    assert.equal(rawConfigOf(installDir).mcp_listen_port, envPort);

    // --mcp-port wins over the environment variable.
    let flagPort = await getFreePort('127.0.0.1');
    while (flagPort === port || flagPort === envPort) flagPort = await getFreePort('127.0.0.1');
    const reconfigureDir = join(dir, 'flag');
    const out2 = await runSetupWithIo(
      baseSetupArgs({ center, dir: reconfigureDir, port, mcpPort: flagPort, caFingerprint: caFingerprintOf(certs), extra: ['--pat-file', patFile] }),
      { env: { CONNECTOR_MCP_PORT: String(envPort) } },
    );
    assert.equal(out2.code, 0, out2.stderr);
    assert.equal(rawConfigOf(reconfigureDir).mcp_listen_port, flagPort);

    // Invalid env value is a usage error.
    const badDir = join(dir, 'bad-env');
    const bad = await runSetupWithIo(
      baseSetupArgs({ center, dir: badDir, port, caFingerprint: caFingerprintOf(certs), extra: ['--pat-file', patFile] }),
      { env: { CONNECTOR_MCP_PORT: '70000' } },
    );
    assert.equal(bad.code, 2);
    assert.match(bad.stderr, /CONNECTOR_MCP_PORT/);
    assert.equal(existsSync(join(badDir, 'connector.json')), false);
  });
});

test('non-interactive setup rejects an occupied or invalid MCP port without touching the center', async () => {
  await withSetupCase(async ({ center, dir, port, patFile, installDir }) => {
    const blocker = net.createServer();
    let blockedPort = await getFreePort('127.0.0.1');
    while (blockedPort === port) blockedPort = await getFreePort('127.0.0.1');
    await new Promise<void>((resolvePromise, reject) => {
      blocker.once('error', reject);
      blocker.listen(blockedPort, '127.0.0.1', () => resolvePromise());
    });
    try {
      const occupied = await runSetupWithIo(
        baseSetupArgs({ center, dir: installDir, port, mcpPort: blockedPort, caFingerprint: caFingerprintOf(certs), extra: ['--pat-file', patFile] }),
      );
      assert.equal(occupied.code, 2);
      assert.match(occupied.stderr, /MCP HTTP 回环端口/);
      assert.match(occupied.stderr, /已被占用/);
      assert.match(occupied.stderr, /--mcp-port/);
      assert.equal(existsSync(join(installDir, 'connector.json')), false);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
    } finally {
      await new Promise<void>((resolvePromise) => blocker.close(() => resolvePromise()));
    }

    for (const bad of ['0', '70000', 'abc', '-1']) {
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir: installDir, port, caFingerprint: caFingerprintOf(certs), extra: ['--pat-file', patFile] }),
        '--mcp-port',
        bad,
      ]);
      assert.equal(out.code, 2, `--mcp-port ${bad} should exit 2`);
      assert.match(out.stderr, /--mcp-port/);
      assert.equal(existsSync(join(installDir, 'connector.json')), false);
    }
    assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
  });
});

test('a saved mcp_listen_port is preserved on reconfigure and can be changed with --mcp-port', async () => {
  await withSetupCase(async ({ center, dir, port, patFile, installDir }) => {
    let firstMcpPort = await getFreePort('127.0.0.1');
    while (firstMcpPort === port) firstMcpPort = await getFreePort('127.0.0.1');
    const first = await runSetupWithIo(
      baseSetupArgs({ center, dir: installDir, port, mcpPort: firstMcpPort, caFingerprint: caFingerprintOf(certs), extra: ['--pat-file', patFile] }),
    );
    assert.equal(first.code, 0, first.stderr);
    assert.equal(rawConfigOf(installDir).mcp_listen_port, firstMcpPort);

    // Reconfigure without --mcp-port keeps the saved MCP port (not listen_port + 1).
    const second = await runSetupWithIo(['--non-interactive', '--no-install-system-ca', '--install-dir', installDir]);
    assert.equal(second.code, 0, second.stderr);
    assert.equal(rawConfigOf(installDir).mcp_listen_port, firstMcpPort);
    assert.equal(center.requestsFor('/api/v1/connectors/create').length, 1);

    // Reconfigure with a new --mcp-port applies it.
    let nextMcpPort = await getFreePort('127.0.0.1');
    while (nextMcpPort === port || nextMcpPort === firstMcpPort) nextMcpPort = await getFreePort('127.0.0.1');
    const third = await runSetupWithIo(['--non-interactive', '--no-install-system-ca', '--install-dir', installDir, '--mcp-port', String(nextMcpPort)]);
    assert.equal(third.code, 0, third.stderr);
    assert.equal(rawConfigOf(installDir).mcp_listen_port, nextMcpPort);
    assert.equal(center.requestsFor('/api/v1/connectors/create').length, 1);
    assert.equal(existsSync(join(installDir, 'connector.json')), true);
  });
});

test('listen_port 65535 without mcp_listen_port fails clearly instead of deriving an invalid port', async () => {
  await withSetupCase(async ({ center, patFile, installDir }) => {
    const out = await runSetupWithIo(
      baseSetupArgs({ center, dir: installDir, port: 65535, caFingerprint: caFingerprintOf(certs), extra: ['--pat-file', patFile] }),
    );
    assert.equal(out.code, 2);
    assert.match(out.stderr, /无法推导 MCP 端口/);
    assert.match(out.stderr, /--mcp-port/);
    assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
    assert.equal(existsSync(join(installDir, 'connector.json')), false);
  });
});

test('non-interactive setup tolerates a stale saved mcp_listen_port that equals the new listen_port by deriving listen_port + 1', async () => {
  await withSetupCase(async ({ center, dir, port, patFile, installDir }) => {
    const first = await runSetupWithIo(
      baseSetupArgs({ center, dir: installDir, port, caFingerprint: caFingerprintOf(certs), extra: ['--pat-file', patFile] }),
    );
    assert.equal(first.code, 0, first.stderr);
    const initial = rawConfigOf(installDir);
    // Simulate a config whose saved MCP port collides with a newly chosen listen port.
    let newListenPort = await getFreePort('127.0.0.1');
    while (newListenPort === port || newListenPort === initial.mcp_listen_port) newListenPort = await getFreePort('127.0.0.1');
    const raw = rawConfigOf(installDir);
    raw.listen_port = newListenPort;
    raw.mcp_listen_port = newListenPort;
    writeFileSync(join(installDir, 'connector.json'), JSON.stringify(raw, null, 2));

    const second = await runSetupWithIo(['--non-interactive', '--no-install-system-ca', '--install-dir', installDir, '--listen-port', String(newListenPort)]);
    // setup must not keep mcp_listen_port == listen_port; it derives listen_port + 1.
    assert.equal(second.code, 0, second.stderr);
    const next = rawConfigOf(installDir);
    assert.equal(next.listen_port, newListenPort);
    assert.notEqual(next.mcp_listen_port, newListenPort);
    assert.equal(next.mcp_listen_port, newListenPort + 1);
  });
});

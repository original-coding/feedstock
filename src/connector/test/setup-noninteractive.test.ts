import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { existsSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { CONNECTOR_ROOT, makeTempDir, removeDir } from './helpers/tmp';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { FakeSetupCenter } from './helpers/fake-setup-center';
import { makeTestIo } from './helpers/setup-io';
import { getFreePort, sha256 } from './helpers/stack';
import { runSetup } from '../src/setup';
import { certificateFingerprint } from '../src/setup-tls';
import { loadConfig } from '../src/config';
import { startConnector, type ConnectorHandle } from '../src/app';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('setup-certs-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

const CLI_ENTRY = join(CONNECTOR_ROOT, 'dist', 'cli.js');

function sleep(ms: number): Promise<void> {
  return new Promise((resolvePromise) => setTimeout(resolvePromise, ms));
}

async function waitFor(predicate: () => boolean, timeoutMs = 5000, label = 'condition'): Promise<void> {
  const start = Date.now();
  while (!predicate()) {
    if (Date.now() - start > timeoutMs) throw new Error(`timed out waiting for ${label}`);
    await sleep(20);
  }
}

interface ChildResult {
  status: number | null;
  stdout: string;
  stderr: string;
}

function runNode(args: string[], env: NodeJS.ProcessEnv = {}): Promise<ChildResult> {
  return new Promise<ChildResult>((resolvePromise, reject) => {
    const child = spawn(process.execPath, args, {
      cwd: CONNECTOR_ROOT,
      env: { ...process.env, FEEDSTOCK_PAT: '', FEEDSTOCK_PAT_FILE: '', ...env },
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
      reject(new Error(`child timed out: ${args.join(' ')}`));
    }, 30_000);
    child.on('error', (err) => {
      clearTimeout(timer);
      reject(err);
    });
    child.on('close', (code) => {
      clearTimeout(timer);
      resolvePromise({ status: code, stdout, stderr });
    });
  });
}

test('non-interactive setup: existing PAT + new connector + auto-issued cert writes 0600 artifacts and a startable config', async () => {
  const center = new FakeSetupCenter({ certs });
  await center.start();
  const dir = makeTempDir('setup-happy-');
  let handle: ConnectorHandle | undefined;
  try {
    const alice = center.userByUsername('alice')!;
    const patToken = center.mintPat('alice', 'pre-existing');
    const patPath = join(dir, 'existing.pat');
    writeFileSync(patPath, `${patToken}\n`, { mode: 0o600 });
    const port = await getFreePort('127.0.0.1');
    const caFingerprint = certificateFingerprint(readFileSync(certs.caCert, 'utf8'));
    const testIo = makeTestIo({ env: {} });

    const code = await runSetup(
      [
        '--non-interactive',
        '--no-install-system-ca',
        '--install-dir',
        dir,
        '--center-url',
        center.url,
        '--ca-fingerprint',
        caFingerprint,
        '--listen-host',
        '127.0.0.1',
        '--listen-port',
        String(port),
        '--pat-file',
        patPath,
        '--software-version',
        '0.1.0-setup-test',
      ],
      testIo.io,
    );
    assert.equal(code, 0, testIo.stderr());

    // Center side: only a connector was created; the pre-existing PAT was reused.
    assert.equal(center.connectors.size, 1);
    const connector = [...center.connectors.values()][0];
    assert.equal(connector.owner.user_id, alice.user_id);
    assert.equal(center.patsForUser(alice.user_id).length, 1);
    assert.equal(center.requestsFor('/api/v1/pats/create').length, 0);
    assert.equal(center.requestsFor('/api/v1/connectors/create').length, 1);
    assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 1);
    assert.equal(center.heartbeats.length, 0, 'setup must not start the connector service');

    const configPath = join(dir, 'connector.json');
    const patOut = join(dir, 'secrets', 'pat.txt');
    const caOut = join(dir, 'secrets', 'ca.crt');
    const certOut = join(dir, 'secrets', 'tls.crt');
    const keyOut = join(dir, 'secrets', 'tls.key');
    for (const file of [configPath, patOut, caOut, certOut, keyOut]) {
      assert.equal(existsSync(file), true, `missing ${file}`);
      assert.equal(statSync(file).mode & 0o777, 0o600, `mode of ${file}`);
    }
    assert.equal(existsSync(join(dir, 'storage')), true);

    assert.equal(readFileSync(patOut, 'utf8').trim(), patToken);
    assert.equal(certificateFingerprint(readFileSync(caOut, 'utf8')), caFingerprint);

    const rawConfig = JSON.parse(readFileSync(configPath, 'utf8'));
    assert.equal('pat' in rawConfig, false, 'connector.json must not contain a PAT');
    assert.equal(rawConfig.connector_id, connector.connector_id);
    assert.equal(rawConfig.credential, connector.credential);
    assert.equal(rawConfig.center_url, center.url);
    assert.equal(rawConfig.ca_cert_file, caOut);
    assert.equal(rawConfig.listen_host, '127.0.0.1');
    assert.equal(rawConfig.listen_port, port);
    assert.equal(rawConfig.mcp_listen_port, port + 1);
    assert.equal(rawConfig.tls_cert_file, certOut);
    assert.equal(rawConfig.tls_key_file, keyOut);
    assert.equal(rawConfig.public_fetch_origin, `https://127.0.0.1:${port}`);
    assert.equal(rawConfig.local_api_url, `https://127.0.0.1:${port}`);
    assert.equal(rawConfig.storage_dir, join(dir, 'storage'));
    assert.equal(rawConfig.allowed_origins.includes(center.url), true);
    assert.equal(rawConfig.allowed_origins.includes(`https://localhost:${new URL(center.url).port}`), true);
    assert.equal(rawConfig.software_version, '0.1.0-setup-test');
    assert.equal(rawConfig.heartbeat_interval_ms, 15000);

    const config = loadConfig(configPath);
    assert.equal(config.connector_id, connector.connector_id);
    assert.equal(config.credential, connector.credential);
    assert.equal(config.mcp_listen_port, port + 1);

    // Output never contains secrets or private key material.
    const output = testIo.stdout() + testIo.stderr();
    for (const secret of [patToken, connector.credential, 'BEGIN PRIVATE KEY', 'BEGIN RSA PRIVATE KEY', 'fspat_']) {
      assert.equal(output.includes(secret), false, `output leaked ${secret}`);
    }
    assert.match(output, /Setup 完成/);
    assert.match(output, /serve --config/);
    assert.match(output, new RegExp(configPath.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')));
    assert.equal(testIo.stderr(), '');

    // Generated config and TLS material can actually start the connector and heartbeat.
    handle = await startConnector(config, { logSink: () => undefined });
    await waitFor(() => center.heartbeats.length > 0, 5000, 'connector heartbeat');
    assert.equal(center.heartbeats[0].connector_id, connector.connector_id);
    assert.equal(center.heartbeats[0].json.fetch_url, `${config.public_fetch_origin}/v1/files/content`);
    assert.equal(center.heartbeats[0].json.software_version, '0.1.0-setup-test');

    // The setup-generated PAT file is directly usable by the ingest CLI.
    const content = 'setup-generated PAT ingest content';
    const sourceFile = join(dir, 'source.md');
    writeFileSync(sourceFile, content);
    const requestFile = join(dir, 'request.json');
    writeFileSync(
      requestFile,
      JSON.stringify({
        schema_version: '1',
        project: { name: 'setup-project', summary: 'Project ingested through setup output', tags: ['setup'] },
        files: [
          {
            path: 'docs/source.md',
            local_disk_path: sourceFile,
            summary: 'Source file',
            content_hash: sha256(content),
            classification: 'L1',
          },
        ],
      }),
    );
    const ingestResult = await runNode([CLI_ENTRY, 'ingest', '--config', configPath, '--request', requestFile, '--pat-file', patOut]);
    assert.equal(ingestResult.status, 0, ingestResult.stderr);
    assert.equal(JSON.parse(ingestResult.stdout).status, 'created');
    assert.equal(center.ingests.length, 1);
    assert.equal(center.ingests[0].connector_id, connector.connector_id);
    assert.equal(center.ingests[0].pat, patToken);
    assert.equal(ingestResult.stderr.includes(patToken), false);
    assert.equal(ingestResult.stdout.includes(patToken), false);
  } finally {
    if (handle) await handle.stop();
    await center.stop();
    removeDir(dir);
  }
});


test('non-interactive reconfigure reuses existing connector, PAT and stored config defaults', async () => {
  const center = new FakeSetupCenter({ certs });
  await center.start();
  const dir = makeTempDir('setup-reconfigure-');
  try {
    const patToken = center.mintPat('alice', 'reconfigure-pat');
    const patPath = join(dir, 'existing.pat');
    writeFileSync(patPath, `${patToken}\n`, { mode: 0o600 });
    const port = await getFreePort('127.0.0.1');
    const caFingerprint = certificateFingerprint(readFileSync(certs.caCert, 'utf8'));
    const firstIo = makeTestIo({ env: {} });
    const firstCode = await runSetup(
      [
        '--non-interactive',
        '--no-install-system-ca',
        '--install-dir',
        dir,
        '--center-url',
        center.url,
        '--ca-fingerprint',
        caFingerprint,
        '--listen-host',
        '127.0.0.1',
        '--listen-port',
        String(port),
        '--pat-file',
        patPath,
        '--software-version',
        '0.1.0-setup-test',
      ],
      firstIo.io,
    );
    assert.equal(firstCode, 0, firstIo.stderr());
    assert.equal(center.connectors.size, 1);
    const connector = [...center.connectors.values()][0];
    const configPath = join(dir, 'connector.json');
    const patOut = join(dir, 'secrets', 'pat.txt');
    const firstConfig = JSON.parse(readFileSync(configPath, 'utf8'));

    const secondIo = makeTestIo({ env: {} });
    const secondCode = await runSetup(['--non-interactive', '--no-install-system-ca', '--install-dir', dir], secondIo.io);
    assert.equal(secondCode, 0, secondIo.stderr());

    assert.equal(center.connectors.size, 1, 'reconfigure must not create another connector');
    assert.equal(center.requestsFor('/api/v1/connectors/create').length, 1);
    assert.equal(center.requestsFor('/api/v1/pats/create').length, 0);
    assert.equal(center.requestsFor('/api/v1/auth/login').length, 0);
    const secondConfig = JSON.parse(readFileSync(configPath, 'utf8'));
    assert.equal(secondConfig.connector_id, connector.connector_id);
    assert.equal(secondConfig.credential, connector.credential);
    assert.equal(secondConfig.connector_id, firstConfig.connector_id);
    assert.equal(secondConfig.center_url, firstConfig.center_url);
    assert.equal(secondConfig.listen_host, firstConfig.listen_host);
    assert.equal(secondConfig.listen_port, firstConfig.listen_port);
    assert.equal(secondConfig.mcp_listen_port, firstConfig.mcp_listen_port);
    assert.equal(secondConfig.public_fetch_origin, firstConfig.public_fetch_origin);
    assert.equal(secondConfig.local_api_url, firstConfig.local_api_url);
    assert.equal(secondConfig.storage_dir, firstConfig.storage_dir);
    assert.deepEqual(secondConfig.allowed_origins, firstConfig.allowed_origins);
    assert.equal(secondConfig.software_version, firstConfig.software_version);
    assert.equal(secondConfig.heartbeat_interval_ms, firstConfig.heartbeat_interval_ms);
    assert.equal(readFileSync(patOut, 'utf8').trim(), patToken);
    assert.equal(center.requestsFor('/api/v1/ca').length, 1, 'reconfigure should reuse the existing CA file');
    const output = secondIo.stdout() + secondIo.stderr();
    assert.equal(output.includes(patToken), false, 'reconfigure output must not leak the PAT');
    assert.equal(output.includes(connector.credential), false, 'reconfigure output must not leak the connector credential');
  } finally {
    await center.stop();
    removeDir(dir);
  }
});

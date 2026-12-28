import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { chmodSync, existsSync, mkdirSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { join } from 'node:path';
import { makeTempDir, removeDir } from './helpers/tmp';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { getFreePort } from './helpers/stack';
import {
  baseSetupArgs,
  runSetupWithIo,
  startFakeCenter,
  writePatFile,
} from './helpers/setup-testkit';
import { loadConfig } from '../src/config';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('setup-preflight-certs-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

async function withDir<T>(fn: (dir: string) => Promise<T>): Promise<T> {
  const dir = makeTempDir('setup-preflight-');
  try {
    return await fn(dir);
  } finally {
    removeDir(dir);
  }
}

function outputOf(out: { stdout: string; stderr: string }): string {
  return out.stdout + out.stderr;
}

function baseArgsFor(dir: string, extra: string[] = []): string[] {
  return [
    '--non-interactive',
    '--no-install-system-ca',
    '--install-dir',
    dir,
    '--center-url',
    'https://127.0.0.1:1',
    '--listen-host',
    '127.0.0.1',
    ...extra,
  ];
}

test('center URL validation rejects non-https and embedded credentials without echoing the URL', async () => {
  await withDir(async (dir) => {
    const http = await runSetupWithIo([
      '--non-interactive',
      '--no-install-system-ca',
      '--install-dir',
      dir,
      '--center-url',
      'http://127.0.0.1:1',
    ]);
    assert.equal(http.code, 2);
    assert.match(http.stderr, /https/);
    assert.equal(existsSync(join(dir, 'connector.json')), false);

    const secret = 'TopSecretPassw0rd';
    const creds = await runSetupWithIo([
      '--non-interactive',
      '--no-install-system-ca',
      '--install-dir',
      dir,
      '--center-url',
      `https://user:${secret}@127.0.0.1:1`,
    ]);
    assert.equal(creds.code, 2);
    assert.match(creds.stderr, /不得包含凭据/);
    assert.equal(outputOf(creds).includes(secret), false);
    assert.equal(existsSync(join(dir, 'connector.json')), false);
  });
});

test('local configuration validation fails before any center request', async () => {
  await withDir(async (dir) => {
    const cases: Array<{ name: string; args: string[]; pattern: RegExp }> = [
      {
        name: 'public fetch path',
        args: baseArgsFor(dir, ['--public-fetch-origin', 'https://localhost:9443/not-the-api']),
        pattern: /\/v1\/files\/content/,
      },
      {
        name: 'public fetch scheme',
        args: baseArgsFor(dir, ['--public-fetch-origin', 'http://localhost:9443/v1/files/content']),
        pattern: /https/,
      },
      {
        name: 'public fetch invalid host',
        args: baseArgsFor(dir, ['--public-fetch-origin', 'https://bad_host.example:9443/v1/files/content']),
        pattern: /public_fetch_origin/,
      },
      {
        name: 'local API outside SAN scope',
        args: baseArgsFor(dir, ['--listen-port', '19443', '--local-api-url', 'https://192.168.9.9:19443']),
        pattern: /local_api_url/,
      },
      {
        name: 'listen host',
        args: baseArgsFor(dir, ['--listen-host', 'bad host', '--listen-port', '19443']),
        pattern: /listen_host/,
      },
      {
        name: 'allowed origins path',
        args: baseArgsFor(dir, ['--listen-port', '19443', '--allowed-origins', 'https://localhost:8443/path']),
        pattern: /allowed_origins/,
      },
      {
        name: 'software version length',
        args: baseArgsFor(dir, ['--listen-port', '19443', '--software-version', 'x'.repeat(129)]),
        pattern: /software_version/,
      },
      {
        name: 'listen port parse',
        args: ['--non-interactive', '--no-install-system-ca', '--install-dir', dir, '--listen-port', '70000'],
        pattern: /--listen-port/,
      },
      {
        name: 'heartbeat parse',
        args: baseArgsFor(dir, ['--listen-port', '19443', '--heartbeat-interval-ms', 'abc']),
        pattern: /--heartbeat-interval-ms/,
      },
    ];
    for (const entry of cases) {
      const out = await runSetupWithIo(entry.args);
      assert.equal(out.code, 2, `${entry.name}: ${out.stderr}`);
      assert.match(out.stderr, entry.pattern, entry.name);
      assert.equal(existsSync(join(dir, 'connector.json')), false, `${entry.name} wrote config`);
    }
  });
});

test('an occupied listen port fails preflight before contacting the center', async () => {
  const center = await startFakeCenter(certs);
  const blocker = createServer();
  try {
    await new Promise<void>((resolvePromise, reject) => {
      blocker.once('error', reject);
      blocker.listen(0, '127.0.0.1', () => resolvePromise());
    });
    const address = blocker.address();
    assert.ok(address && typeof address === 'object');
    const occupiedPort = address.port;
    await withDir(async (dir) => {
      const out = await runSetupWithIo(
        baseSetupArgs({
          center,
          dir,
          port: occupiedPort,
          extra: ['--ca-file', certs.caCert, '--pat', 'fspat_unused_0123456789'],
        }),
      );
      assert.equal(out.code, 2);
      assert.match(out.stderr, /已被占用/);
      assert.equal(center.requests.length, 0, 'preflight must run before CA/center requests');
      assert.equal(existsSync(join(dir, 'connector.json')), false);
    });
  } finally {
    await new Promise<void>((resolvePromise) => blocker.close(() => resolvePromise()));
    await center.stop();
  }
});

test('filesystem preflight rejects unusable install/storage/config targets before contacting the center', async () => {
  await withDir(async (dir) => {
    const filePath = join(dir, 'a-file');
    writeFileSync(filePath, 'x');

    // install dir is an existing file
    const installAsFile = await runSetupWithIo(baseArgsFor(filePath));
    assert.equal(installAsFile.code, 2);
    assert.match(installAsFile.stderr, /安装目录/);

    // storage dir is an existing file
    const storageAsFile = await runSetupWithIo(baseArgsFor(join(dir, 'install'), ['--listen-port', '19443', '--storage-dir', filePath]));
    assert.equal(storageAsFile.code, 2);
    assert.match(storageAsFile.stderr, /存储目录/);
    assert.equal(existsSync(join(dir, 'install', 'connector.json')), false);

    // config path is an existing directory
    const configDir = join(dir, 'config-dir');
    mkdirSync(configDir);
    const configAsDir = await runSetupWithIo(
      ['--non-interactive', '--no-install-system-ca', '--config', configDir, '--center-url', 'https://127.0.0.1:1', '--listen-port', '19443'],
    );
    assert.equal(configAsDir.code, 2);
    assert.match(configAsDir.stderr, /配置文件/);

    // unwritable parent directory
    const locked = join(dir, 'locked');
    mkdirSync(locked);
    chmodSync(locked, 0o500);
    try {
      const lockedOut = await runSetupWithIo(baseArgsFor(join(locked, 'install'), ['--listen-port', '19443']));
      assert.equal(lockedOut.code, 2);
      assert.match(lockedOut.stderr, /不可写/);
    } finally {
      chmodSync(locked, 0o700);
    }

    // existing but unwritable secrets directory
    const readOnlySecrets = join(dir, 'read-only-secrets');
    mkdirSync(readOnlySecrets);
    chmodSync(readOnlySecrets, 0o500);
    try {
      const secretsOut = await runSetupWithIo(
        baseArgsFor(join(dir, 'install-secrets'), ['--listen-port', '19443', '--secrets-dir', readOnlySecrets]),
      );
      assert.equal(secretsOut.code, 2);
      assert.match(secretsOut.stderr, /秘密文件目录/);
      assert.equal(existsSync(join(dir, 'install-secrets')), false);
    } finally {
      chmodSync(readOnlySecrets, 0o700);
    }
  });
});

test('non-interactive mode requires PAT or login credentials and fails before authentication side effects', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const out = await runSetupWithIo(
        baseSetupArgs({ center, dir, port, extra: ['--ca-file', certs.caCert] }),
      );
      assert.equal(out.code, 2);
      assert.match(out.stderr, /--pat/);
      assert.match(out.stderr, /--username/);
      assert.equal(center.requestsFor('/api/v1/auth/login').length, 0);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/detail').length, 0);
      assert.equal(existsSync(join(dir, 'connector.json')), false);
    });
  } finally {
    await center.stop();
  }
});

test('artifact paths may not collide; the check runs before any authentication side effect', async () => {
  const center = await startFakeCenter(certs);
  try {
    const pat = center.mintPat('alice', 'collision-pat');
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const configPath = join(dir, 'connector.json');
      const patFile = writePatFile(dir, pat);
      const out = await runSetupWithIo(
        baseSetupArgs({
          center,
          dir,
          port,
          extra: [
            '--ca-file',
            certs.caCert,
            '--pat-file',
            patFile,
            '--config',
            configPath,
            '--pat-output-file',
            configPath,
          ],
        }),
      );
      assert.equal(out.code, 2);
      assert.match(out.stderr, /同一路径/);
      assert.equal(center.requestsFor('/api/v1/auth/login').length, 0);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
      assert.equal(existsSync(configPath), false);
    });
  } finally {
    await center.stop();
  }
});

test('missing nested install directories (including spaces) are created; --config alone places defaults next to it', async () => {
  const center = await startFakeCenter(certs);
  try {
    const pat = center.mintPat('alice', 'nested-pat');
    await withDir(async (dir) => {
      const installDir = join(dir, 'new nested', 'install dir');
      const port = await getFreePort('127.0.0.1');
      const patFile = writePatFile(dir, pat);
      const out = await runSetupWithIo(
        baseSetupArgs({
          center,
          dir: installDir,
          port,
          extra: ['--ca-file', certs.caCert, '--pat-file', patFile],
        }),
      );
      assert.equal(out.code, 0, out.stderr);
      const config = loadConfig(join(installDir, 'connector.json'));
      assert.equal(config.storage_dir, join(installDir, 'storage'));
      assert.equal(config.ca_cert_file, join(installDir, 'secrets', 'ca.crt'));
      assert.equal(existsSync(join(installDir, 'storage')), true);
      assert.match(out.stdout, /feedstock-connector serve --config/);
      assert.equal(outputOf(out).includes(pat), false);
    });

    await withDir(async (dir) => {
      const configPath = join(dir, 'cfg dir', 'connector.json');
      const port = await getFreePort('127.0.0.1');
      const patFile = writePatFile(dir, pat);
      const out = await runSetupWithIo([
        '--non-interactive',
        '--no-install-system-ca',
        '--config',
        configPath,
        '--center-url',
        center.url,
        '--listen-host',
        '127.0.0.1',
        '--listen-port',
        String(port),
        '--ca-file',
        certs.caCert,
        '--pat-file',
        patFile,
      ]);
      assert.equal(out.code, 0, out.stderr);
      const config = loadConfig(configPath);
      assert.equal(config.storage_dir, join(dir, 'cfg dir', 'storage'));
      assert.equal(config.ca_cert_file, join(dir, 'cfg dir', 'secrets', 'ca.crt'));
      assert.equal(config.tls_cert_file, join(dir, 'cfg dir', 'secrets', 'tls.crt'));
      assert.equal(existsSync(join(dir, 'cfg dir', 'secrets', 'pat.txt')), true);
    });
  } finally {
    await center.stop();
  }
});

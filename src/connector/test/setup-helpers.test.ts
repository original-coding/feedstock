import { test } from 'node:test';
import assert from 'node:assert/strict';
import { join, win32 } from 'node:path';
import {
  deriveSubjectAltNames,
  normalizeFingerprint,
  parseCertificatePemBlocks,
  systemTrustPlan,
  installSystemTrust,
  type SystemTrustEnv,
} from '../src/setup-tls';
import { defaultListenPortFor, resolveSetupLayout } from '../src/setup';

const LOOPBACK = ['dns:localhost', 'ip:127.0.0.1'];

test('生产默认端口按平台隔离：Linux 9044、Windows 9045', () => {
  assert.equal(defaultListenPortFor('linux'), 9044);
  assert.equal(defaultListenPortFor('win32'), 9045);
  assert.notEqual(defaultListenPortFor('linux'), defaultListenPortFor('win32'));
});

test('SAN derivation: loopback defaults and public/listen/local API hosts', () => {
  assert.deepEqual(
    deriveSubjectAltNames({
      publicFetchUrl: 'https://localhost:9443/v1/files/content',
      listenHost: '0.0.0.0',
      localApiUrl: 'https://127.0.0.1:9443',
    }),
    LOOPBACK,
  );

  assert.deepEqual(
    deriveSubjectAltNames({
      publicFetchUrl: 'https://connector.example.test:9443/v1/files/content',
      listenHost: '0.0.0.0',
      localApiUrl: 'https://127.0.0.1:9443',
    }),
    [...LOOPBACK, 'dns:connector.example.test'],
  );

  assert.deepEqual(
    deriveSubjectAltNames({
      publicFetchUrl: 'https://192.168.1.20:9443/v1/files/content',
      listenHost: '0.0.0.0',
      localApiUrl: 'https://127.0.0.1:9443',
    }),
    [...LOOPBACK, 'ip:192.168.1.20'],
  );

  // A specific non-loopback listen address is derived, and the local API URL can use it.
  assert.deepEqual(
    deriveSubjectAltNames({
      publicFetchUrl: 'https://localhost:9443/v1/files/content',
      listenHost: '192.168.1.21',
      localApiUrl: 'https://192.168.1.21:9443',
    }),
    [...LOOPBACK, 'ip:192.168.1.21'],
  );

  // IPv6 literals are canonicalized; wildcard listen hosts are not added.
  assert.deepEqual(
    deriveSubjectAltNames({
      publicFetchUrl: 'https://[2001:DB8:0:0:0:0:0:1]:9443/v1/files/content',
      listenHost: '::',
      localApiUrl: 'https://[::1]:9443',
    }),
    [...LOOPBACK, 'ip:2001:db8::1', 'ip:::1'],
  );
});

test('SAN derivation: rejects local API hosts outside the derived scope and invalid names', () => {
  assert.throws(
    () =>
      deriveSubjectAltNames({
        publicFetchUrl: 'https://localhost:9443/v1/files/content',
        listenHost: '0.0.0.0',
        localApiUrl: 'https://192.168.1.30:9443',
      }),
    /local_api_url/,
  );

  assert.throws(
    () =>
      deriveSubjectAltNames({
        publicFetchUrl: 'https://bad_host.example:9443/v1/files/content',
        listenHost: '0.0.0.0',
        localApiUrl: 'https://127.0.0.1:9443',
      }),
    /public_fetch_url/,
  );

  assert.throws(
    () =>
      deriveSubjectAltNames({
        publicFetchUrl: 'https://localhost:9443/v1/files/content',
        listenHost: 'bad host',
        localApiUrl: 'https://127.0.0.1:9443',
      }),
    /listen_host/,
  );
});

test('fingerprint normalization accepts canonical, uppercase/colon and prefixed forms', () => {
  const canonical = 'a'.repeat(64);
  assert.equal(normalizeFingerprint(canonical), canonical);
  assert.equal(normalizeFingerprint(canonical.toUpperCase()), canonical);
  assert.equal(
    normalizeFingerprint(canonical.toUpperCase().replace(/(..)(?=.)/g, '$1:')),
    canonical,
  );
  assert.equal(normalizeFingerprint(`sha256:${canonical}`), canonical);
  assert.equal(normalizeFingerprint('  ' + canonical + '\n'), canonical);
  assert.equal(normalizeFingerprint('a'.repeat(63)), undefined);
  assert.equal(normalizeFingerprint('g'.repeat(64)), undefined);
  assert.equal(normalizeFingerprint(''), undefined);
});

test('PEM parsing accepts certificate chains (CRLF tolerant) and rejects non-certificate blocks', () => {
  const certA = '-----BEGIN CERTIFICATE-----\nQUFB\n-----END CERTIFICATE-----\n';
  const certB = '-----BEGIN CERTIFICATE-----\nQkJC\n-----END CERTIFICATE-----\n';
  assert.deepEqual(parseCertificatePemBlocks(certA), [certA]);
  assert.deepEqual(parseCertificatePemBlocks(certA.replace(/\n/g, '\r\n')), [certA]);
  assert.deepEqual(parseCertificatePemBlocks(certA + certB), [certA, certB]);
  assert.throws(() => parseCertificatePemBlocks(''), /证书/);
  assert.throws(() => parseCertificatePemBlocks(`${certA}trailing`), /证书/);
  assert.throws(
    () => parseCertificatePemBlocks(`-----BEGIN PRIVATE KEY-----\nQUFB\n-----END PRIVATE KEY-----\n`),
    /证书/,
  );
  assert.throws(() => parseCertificatePemBlocks(`-----BEGIN PUBLIC KEY-----\nQUFB\n-----END PUBLIC KEY-----\n`), /证书/);
});

test('setup layout defaults and Windows-style path resolution', () => {
  const posix = resolveSetupLayout({ installDir: '/opt/feedstock-connector' });
  assert.equal(posix.installDir, '/opt/feedstock-connector');
  assert.equal(posix.configPath, '/opt/feedstock-connector/connector.json');
  assert.equal(posix.secretsDir, '/opt/feedstock-connector/secrets');
  assert.equal(posix.storageDir, '/opt/feedstock-connector/storage');
  assert.equal(posix.patOutputFile, '/opt/feedstock-connector/secrets/pat.txt');
  assert.equal(posix.caOutputFile, join(posix.secretsDir, 'ca.crt'));
  assert.equal(posix.tlsCertOutputFile, join(posix.secretsDir, 'tls.crt'));
  assert.equal(posix.tlsKeyOutputFile, join(posix.secretsDir, 'tls.key'));

  const fromConfig = resolveSetupLayout({ configPath: '/etc/feedstock/connector.json' });
  assert.equal(fromConfig.installDir, '/etc/feedstock');
  assert.equal(fromConfig.secretsDir, '/etc/feedstock/secrets');
  assert.equal(fromConfig.storageDir, '/etc/feedstock/storage');

  const win = resolveSetupLayout(
    { installDir: 'C:\\feedstock\\connector', patOutputFile: 'D:\\secrets\\pat.txt' },
    win32,
  );
  assert.equal(win.configPath, 'C:\\feedstock\\connector\\connector.json');
  assert.equal(win.secretsDir, 'C:\\feedstock\\connector\\secrets');
  assert.equal(win.storageDir, 'C:\\feedstock\\connector\\storage');
  assert.equal(win.patOutputFile, 'D:\\secrets\\pat.txt');
  assert.equal(win.tlsCertOutputFile, 'C:\\feedstock\\connector\\secrets\\tls.crt');
  assert.equal(win.caOutputFile.includes('/'), false);

  const winFromConfig = resolveSetupLayout({ configPath: 'C:\\ProgramData\\feedstock\\connector.json' }, win32);
  assert.equal(winFromConfig.installDir, 'C:\\ProgramData\\feedstock');
  assert.equal(winFromConfig.configPath, 'C:\\ProgramData\\feedstock\\connector.json');
});

test('system trust plan: Linux uses update-ca-certificates, Windows uses certutil', () => {
  const linux = systemTrustPlan('linux', '/etc/feedstock/secrets/ca.crt');
  assert.equal(linux.supported, true);
  assert.match(linux.manual, /update-ca-certificates/);
  assert.match(linux.manual, /\/etc\/feedstock\/secrets\/ca\.crt/);
  assert.equal(linux.requiresElevation, true);

  const win = systemTrustPlan('win32', 'C:\\feedstock\\secrets\\ca.crt');
  assert.equal(win.supported, true);
  assert.match(win.manual, /certutil -user -addstore Root/);
  assert.equal(win.requiresElevation, false);

  const mac = systemTrustPlan('darwin', '/tmp/ca.crt');
  assert.equal(mac.supported, false);
  assert.match(mac.manual, /钥匙串|keychain|manual|手工/i);
});

test('system trust installation: non-root reports clearly, elevated success/failure are reported accurately', () => {
  const base = (overrides: Partial<SystemTrustEnv>): SystemTrustEnv => ({
    platform: 'linux',
    elevated: false,
    pathExists: () => true,
    copyFile: () => undefined,
    run: () => ({ status: 0 }),
    ...overrides,
  });

  const nonRoot = installSystemTrust('/tmp/ca.crt', base({}));
  assert.equal(nonRoot.installed, false);
  assert.match(nonRoot.message, /root|权限/);
  assert.match(nonRoot.manual ?? '', /update-ca-certificates/);

  const copies: Array<[string, string]> = [];
  const runs: Array<[string, string[]]> = [];
  const ok = installSystemTrust(
    '/tmp/ca.crt',
    base({
      elevated: true,
      copyFile: (src, dst) => copies.push([src, dst]),
      run: (cmd, args) => {
        runs.push([cmd, args]);
        return { status: 0 };
      },
    }),
  );
  assert.equal(ok.installed, true);
  assert.match(ok.message, /已安装|installed/i);
  assert.deepEqual(copies, [['/tmp/ca.crt', '/usr/local/share/ca-certificates/feedstock-connector-ca.crt']]);
  assert.deepEqual(runs.map(([cmd]) => cmd), ['update-ca-certificates']);

  const failed = installSystemTrust(
    '/tmp/ca.crt',
    base({
      elevated: true,
      copyFile: () => undefined,
      run: () => ({ status: 1 }),
    }),
  );
  assert.equal(failed.installed, false);
  assert.match(failed.message, /失败|failed|未安装/i);

  const unsupported = installSystemTrust('/tmp/ca.crt', base({ elevated: true, pathExists: () => false }));
  assert.equal(unsupported.installed, false);
  assert.match(unsupported.message, /不支持|手动|manual/i);

  // Windows: user-root store through certutil is attempted and its exit status is honored.
  const winRuns: string[][] = [];
  const winOk = installSystemTrust(
    'C:\\ca.crt',
    base({
      platform: 'win32',
      elevated: false,
      run: (cmd, args) => {
        winRuns.push([cmd, ...args]);
        return { status: 0 };
      },
    }),
  );
  assert.equal(winOk.installed, true);
  assert.deepEqual(winRuns, [['certutil', '-user', '-addstore', 'Root', 'C:\\ca.crt']]);

  const winFail = installSystemTrust(
    'C:\\ca.crt',
    base({
      platform: 'win32',
      run: () => ({ status: 1 }),
    }),
  );
  assert.equal(winFail.installed, false);
  assert.match(winFail.message, /失败|failed|未安装/i);
});

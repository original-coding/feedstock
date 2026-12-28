import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { X509Certificate } from 'node:crypto';
import { existsSync, mkdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { isIP } from 'node:net';
import { join } from 'node:path';
import { makeTempDir, removeDir } from './helpers/tmp';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { getFreePort } from './helpers/stack';
import { createExternalLeaf, createSelfSignedCa, generateExternalKey } from './helpers/setup-certs';
import {
  baseSetupArgs,
  caFingerprintOf,
  runSetupWithIo,
  sleep,
  startFakeCenter,
  writePatFile,
  writeSecretFile,
} from './helpers/setup-testkit';
import { loadConfig } from '../src/config';
import { startConnector } from '../src/app';
import { certificateFingerprint } from '../src/setup-tls';
import { connectorDomainFor } from '../src/endpoints';
import type { IssueFault } from './helpers/fake-setup-center';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('setup-ca-certs-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

async function withDir<T>(fn: (dir: string) => Promise<T>): Promise<T> {
  const dir = makeTempDir('setup-ca-');
  try {
    return await fn(dir);
  } finally {
    removeDir(dir);
  }
}

function outputOf(out: { stdout: string; stderr: string }): string {
  return out.stdout + out.stderr;
}

function assertNoArtifacts(dir: string): void {
  for (const path of [
    join(dir, 'connector.json'),
    join(dir, 'secrets', 'pat.txt'),
    join(dir, 'secrets', 'ca.crt'),
    join(dir, 'secrets', 'tls.crt'),
    join(dir, 'secrets', 'tls.key'),
  ]) {
    assert.equal(existsSync(path), false, `unexpected artifact ${path}`);
  }
}

// ---------------------------------------------------------------------------
// CA trust bootstrap
// ---------------------------------------------------------------------------

test('CA download: non-interactive mode refuses to trust a downloaded CA without an expected fingerprint', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const out = await runSetupWithIo([
        '--non-interactive',
        '--no-install-system-ca',
        '--install-dir',
        dir,
        '--center-url',
        center.url,
        '--listen-host',
        '127.0.0.1',
        '--listen-port',
        String(port),
      ]);
      assert.equal(out.code, 2);
      assert.match(out.stderr, /--ca-fingerprint/);
      assert.match(out.stderr, /--ca-file/);
      assert.equal(center.requestsFor('/api/v1/ca').length, 1);
      assert.equal(center.requestsFor('/api/v1/auth/login').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 0);
      assertNoArtifacts(dir);
    });
  } finally {
    await center.stop();
  }
});

test('CA download: a mismatched expected fingerprint aborts before any authentication or file write', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const wrong = '0'.repeat(64);
      assert.notEqual(wrong, caFingerprintOf(certs));
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port, caFingerprint: wrong }),
        '--pat',
        'fspat_unused_0123456789',
      ]);
      assert.equal(out.code, 1);
      assert.match(out.stderr, /CA 指纹不匹配/);
      assert.equal(center.requestsFor('/api/v1/auth/login').length, 0);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
      assertNoArtifacts(dir);
    });
  } finally {
    await center.stop();
  }
});

test('CA download: header/body fingerprint mismatch is rejected', async () => {
  const center = await startFakeCenter(certs, { caFault: { kind: 'header_mismatch' } });
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      // The expected fingerprint matches the body, so only the inconsistent header can fail.
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs) }),
        '--pat',
        'fspat_unused_0123456789',
      ]);
      assert.equal(out.code, 1);
      assert.match(out.stderr, /响应头|指纹/);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
      assertNoArtifacts(dir);
    });
  } finally {
    await center.stop();
  }
});

test('CA download: /ca 503 gives an actionable error and does not write trust or config', async () => {
  const center = await startFakeCenter(certs, { caFault: { kind: 'unavailable' } });
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs) }),
        '--pat',
        'fspat_unused_0123456789',
      ]);
      assert.equal(out.code, 1);
      assert.match(out.stderr, /--ca-file/);
      assert.match(out.stderr, /CONNECTOR_CA_CERT_FILE/);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
      assertNoArtifacts(dir);
    });
  } finally {
    await center.stop();
  }
});

test('CA file mode: an explicit trusted CA file is copied to 0600 and used without downloading /ca', async () => {
  const center = await startFakeCenter(certs);
  try {
    const pat = center.mintPat('alice', 'ca-file-pat');
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const patFile = writePatFile(dir, pat);
      const caFile = writeSecretFile(dir, 'installer-ca.crt', readFileSync(certs.caCert, 'utf8'));
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port }),
        '--ca-file',
        caFile,
        '--pat-file',
        patFile,
      ]);
      assert.equal(out.code, 0, out.stderr);
      assert.equal(center.requestsFor('/api/v1/ca').length, 0);
      const copied = join(dir, 'secrets', 'ca.crt');
      assert.equal(existsSync(copied), true);
      assert.equal(statSync(copied).mode & 0o777, 0o600);
      assert.equal(certificateFingerprint(readFileSync(copied, 'utf8')), caFingerprintOf(certs));
      const config = loadConfig(join(dir, 'connector.json'));
      assert.equal(config.ca_cert_file, copied);
    });
  } finally {
    await center.stop();
  }
});

test('CA file mode: expected fingerprint mismatch and invalid CA PEM are rejected as input errors', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const caFile = writeSecretFile(dir, 'installer-ca.crt', readFileSync(certs.caCert, 'utf8'));
      const mismatch = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port, caFingerprint: '0'.repeat(64) }),
        '--ca-file',
        caFile,
      ]);
      assert.equal(mismatch.code, 2);
      assert.match(mismatch.stderr, /CA 指纹不匹配/);
      assert.equal(center.requests.length, 0);
      assertNoArtifacts(dir);

      const badFile = writeSecretFile(dir, 'bad-ca.crt', 'not a certificate\n');
      const bad = await runSetupWithIo([...baseSetupArgs({ center, dir, port }), '--ca-file', badFile]);
      assert.equal(bad.code, 2);
      assert.match(bad.stderr, /CA 文件无效/);
      assert.equal(center.requests.length, 0);
      assertNoArtifacts(dir);
    });
  } finally {
    await center.stop();
  }
});

test('CA source selection: file mode without a CA file and conflicting options are input errors', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const noFile = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port }),
        '--ca-source',
        'file',
        '--pat',
        'fspat_unused_0123456789',
      ]);
      assert.equal(noFile.code, 2);
      assert.match(noFile.stderr, /FEEDSTOCK_CA_FILE|--ca-file/);
      assert.equal(center.requests.length, 0);
      assertNoArtifacts(dir);

      const conflict = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port }),
        '--ca-source',
        'download',
        '--ca-file',
        certs.caCert,
      ]);
      assert.equal(conflict.code, 2);
      assert.match(conflict.stderr, /--ca-source download/);
      assert.equal(center.requests.length, 0);
    });
  } finally {
    await center.stop();
  }
});

test('system trust mode fails closed when the center certificate is not trusted by the OS store', async () => {
  const center = await startFakeCenter(certs);
  try {
    const pat = center.mintPat('alice', 'system-pat');
    const connector = center.mintConnector('alice');
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const patFile = writePatFile(dir, pat);
      const credFile = writeSecretFile(dir, 'credential.txt', connector.credential);
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port }),
        '--ca-source',
        'system',
        '--pat-file',
        patFile,
        '--connector-id',
        connector.connector_id,
        '--connector-credential-file',
        credFile,
      ]);
      assert.equal(out.code, 1);
      assert.match(out.stderr, /系统信任/);
      assert.match(out.stderr, /TLS/);
      assert.equal(center.requestsFor('/api/v1/auth/login').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 0);
      assertNoArtifacts(dir);
    });
  } finally {
    await center.stop();
  }
});

test('--install-system-ca attempts sudo -n without privileges and reports system trust was not installed', async () => {
  const center = await startFakeCenter(certs);
  try {
    const pat = center.mintPat('alice', 'trust-pat');
    const connector = center.mintConnector('alice');
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const patFile = writePatFile(dir, pat);
      const credFile = writeSecretFile(dir, 'credential.txt', connector.credential);
      const trustRoot = join(dir, 'trust-root');
      mkdirSync(join(trustRoot, 'etc', 'ssl', 'certs'), { recursive: true });
      mkdirSync(join(trustRoot, 'usr', 'local', 'share', 'ca-certificates'), { recursive: true });
      writeFileSync(join(trustRoot, 'etc', 'os-release'), 'ID=ubuntu\n');
      writeFileSync(join(trustRoot, 'etc', 'ssl', 'certs', 'ca-certificates.crt'), readFileSync(certs.connectorCert, 'utf8'));
      const ran: string[][] = [];
      const out = await runSetupWithIo(
        [
          ...baseSetupArgs({ center, dir, port, systemTrust: 'yes' }),
          '--ca-source',
          'file',
          '--ca-file',
          certs.caCert,
          '--pat-file',
          patFile,
          '--connector-id',
          connector.connector_id,
          '--connector-credential-file',
          credFile,
        ],
        {
          env: { CONNECTOR_CA_TRUST_ROOT: trustRoot },
          elevated: false,
          runCommand: (command, args) => {
            ran.push([command, ...args]);
            // Non-interactive non-root without passwordless sudo: sudo -n fails.
            return command === 'sudo' ? { status: 1 } : { status: 0 };
          },
        },
      );
      assert.equal(out.code, 0, out.stderr);
      assert.equal(out.stderr, '');
      assert.deepEqual(ran[0], ['sudo', '-n', 'install', '-m', '0644', '--', join(dir, 'secrets', 'ca.crt'), join(trustRoot, 'usr', 'local', 'share', 'ca-certificates', 'feedstock-connector-ca.crt')]);
      assert.match(out.stdout, /系统信任:\s+未安装/);
      assert.match(out.stdout, /需要 root 或免密 sudo 权限/);
      assert.match(out.stdout, /手工命令: sudo install -m 0644/);
      assert.match(out.stdout, /update-ca-certificates/);
      assert.equal(out.stdout.includes('系统信任:    已安装'), false);
      assert.equal(out.stdout.includes('系统信任:    已信任'), false);
      assert.equal(existsSync(join(dir, 'connector.json')), true);
      assert.equal(existsSync(join(dir, 'secrets', 'ca.crt')), true);
    });
  } finally {
    await center.stop();
  }
});

// ---------------------------------------------------------------------------
// Certificate issuance
// ---------------------------------------------------------------------------

test('certificate issuance 503 gives actionable fallback guidance and never degrades silently', async () => {
  const center = await startFakeCenter(certs, { issueFault: { kind: 'unavailable' } });
  try {
    const pat = center.mintPat('alice', 'issue-503-pat');
    const connector = center.mintConnector('alice');
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const patFile = writePatFile(dir, pat);
      const credFile = writeSecretFile(dir, 'credential.txt', connector.credential);
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs) }),
        '--pat-file',
        patFile,
        '--connector-id',
        connector.connector_id,
        '--connector-credential-file',
        credFile,
      ]);
      assert.equal(out.code, 1);
      assert.match(out.stderr, /503/);
      assert.match(out.stderr, /connector\.certificate_unavailable/);
      assert.match(out.stderr, /--tls-cert-file/);
      assert.match(out.stderr, /CONNECTOR_CA_CERT_FILE/);
      assert.match(out.stderr, /不会/);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 1);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 0);
      assertNoArtifacts(dir);
    });
  } finally {
    await center.stop();
  }
});

test('certificate issuance SAN rejection reports the offending SAN with loopback / connector-hostname guidance', async () => {
  const identityHost = certs.localIPv4[0] ?? 'connector.example.test';
  const center = await startFakeCenter(certs, certs.localIPv4.length === 0 ? { centerIdentityHosts: [identityHost] } : {});
  try {
    const pat = center.mintPat('alice', 'san-pat');
    const connector = center.mintConnector('alice');
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const patFile = writePatFile(dir, pat);
      const credFile = writeSecretFile(dir, 'credential.txt', connector.credential);
      const publicUrl = `https://${identityHost}:${port}/v1/files/content`;
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs) }),
        '--listen-host',
        '0.0.0.0',
        '--extra-san',
        `${isIP(identityHost) === 0 ? 'dns' : 'ip'}:${identityHost}`,
        '--public-fetch-origin',
        publicUrl,
        '--pat-file',
        patFile,
        '--connector-id',
        connector.connector_id,
        '--connector-credential-file',
        credFile,
      ]);
      assert.equal(out.code, 1);
      assert.match(out.stderr, /中心拒绝了请求的 SAN/);
      assert.match(out.stderr, /center_identity/);
      assert.match(out.stderr, /属于中心自身访问主机名/);
      assert.match(out.stderr, /loopback/);
      assert.match(out.stderr, /CONNECTOR_CERT_ALLOWED_DOMAINS/);
      assert.match(out.stderr, /--tls-cert-file/);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 1);
      assertNoArtifacts(dir);
    });
  } finally {
    await center.stop();
  }
});

test('certificate issuance SAN not allowed reports the domain and actionable hints', async () => {
  const center = await startFakeCenter(certs);
  try {
    const pat = center.mintPat('alice', 'san-domain-pat');
    const connector = center.mintConnector('alice');
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const patFile = writePatFile(dir, pat);
      const credFile = writeSecretFile(dir, 'credential.txt', connector.credential);
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs) }),
        '--listen-host',
        '0.0.0.0',
        '--extra-san',
        'dns:connector.example.test',
        '--public-fetch-origin',
        `https://connector.example.test:${port}/v1/files/content`,
        '--pat-file',
        patFile,
        '--connector-id',
        connector.connector_id,
        '--connector-credential-file',
        credFile,
      ]);
      assert.equal(out.code, 1);
      assert.match(out.stderr, /center|SAN/);
      assert.match(out.stderr, /connector\.example\.test/);
      assert.match(out.stderr, /not_allowed/);
      assert.match(out.stderr, /CONNECTOR_CERT_ALLOWED_DOMAINS/);
      assertNoArtifacts(dir);
    });
  } finally {
    await center.stop();
  }
});

test('certificate issuance succeeds for an allowed independent connector hostname and records it in the SAN', async () => {
  const center = await startFakeCenter(certs, { allowedDomains: ['connector.example.test'] });
  try {
    const pat = center.mintPat('alice', 'allowed-domain-pat');
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const patFile = writePatFile(dir, pat);
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs) }),
        '--listen-host',
        '0.0.0.0',
        '--extra-san',
        'dns:connector.example.test',
        '--public-fetch-origin',
        `https://connector.example.test:${port}/v1/files/content`,
        '--pat-file',
        patFile,
      ]);
      assert.equal(out.code, 0, out.stderr);
      const config = loadConfig(join(dir, 'connector.json'));
      assert.equal(config.public_fetch_origin, `https://connector.example.test:${port}`);
      const cert = new X509Certificate(readFileSync(join(dir, 'secrets', 'tls.crt')));
      assert.match(cert.subjectAltName ?? '', /DNS:connector\.example\.test/);
      assert.match(cert.subjectAltName ?? '', /IP Address:127\.0\.0\.1/);
      assert.equal(outputOf(out).includes('BEGIN PRIVATE KEY'), false);
    });
  } finally {
    await center.stop();
  }
});

test('certificate issuance validation catches every malformed or inconsistent response without writing artifacts', async () => {
  const center = await startFakeCenter(certs);
  try {
    const pat = center.mintPat('alice', 'fault-pat');
    const connector = center.mintConnector('alice');
    const cases: Array<{ fault: IssueFault; pattern: RegExp }> = [
      { fault: { kind: 'wrong_fingerprint' }, pattern: /fingerprint_sha256/ },
      { fault: { kind: 'wrong_expires_at' }, pattern: /expires_at/ },
      { fault: { kind: 'wrong_ca' }, pattern: /CA 证书与已信任的部署 CA 指纹不一致/ },
      { fault: { kind: 'wrong_key' }, pattern: /公钥与本机私钥不匹配/ },
      { fault: { kind: 'missing_san' }, pattern: /SAN 与请求不一致/ },
      { fault: { kind: 'bad_chain' }, pattern: /证书链校验失败/ },
      { fault: { kind: 'malformed' }, pattern: /缺少字段 ca_certificate_pem/ },
    ];
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const patFile = writePatFile(dir, pat);
      const credFile = writeSecretFile(dir, 'credential.txt', connector.credential);
      for (const entry of cases) {
        center.issueFault = entry.fault;
        const out = await runSetupWithIo([
          ...baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs) }),
          '--pat-file',
          patFile,
          '--connector-id',
          connector.connector_id,
          '--connector-credential-file',
          credFile,
        ]);
        assert.equal(out.code, 1, `fault ${entry.fault.kind}: expected exit 1`);
        assert.match(out.stderr, entry.pattern, `fault ${entry.fault.kind}`);
        assert.match(out.stderr, /未写入/);
        assertNoArtifacts(dir);
      }
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, cases.length);
    });
  } finally {
    await center.stop();
  }
});

// ---------------------------------------------------------------------------
// Existing certificate path (organization CA / manually issued)
// ---------------------------------------------------------------------------

test('existing certificate path: validates an external certificate, copies it, skips issuance, and starts the connector', async () => {
  const center = await startFakeCenter(certs);
  const keyDir = makeTempDir('setup-existing-key-');
  try {
    const pat = center.mintPat('alice', 'existing-cert-pat');
    const connector = center.mintConnector('alice');
    const connectorDomain = connectorDomainFor(connector.connector_id);
    const leaf = createExternalLeaf({
      dir: keyDir,
      name: 'existing',
      caCert: certs.caCert,
      caKey: certs.caKey,
      sans: ['dns:localhost', 'ip:127.0.0.1', `dns:${connectorDomain}`],
    });
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const patFile = writePatFile(dir, pat);
      const credFile = writeSecretFile(dir, 'credential.txt', connector.credential);
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port }),
        '--ca-file',
        certs.caCert,
        '--pat-file',
        patFile,
        '--connector-id',
        connector.connector_id,
        '--connector-credential-file',
        credFile,
        '--tls-cert-file',
        leaf.certPath,
        '--tls-key-file',
        leaf.keyPath,
      ]);
      assert.equal(out.code, 0, out.stderr);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 0);
      assert.match(out.stdout, /已有证书/);
      const certOut = join(dir, 'secrets', 'tls.crt');
      const keyOut = join(dir, 'secrets', 'tls.key');
      assert.equal(statSync(certOut).mode & 0o777, 0o600);
      assert.equal(statSync(keyOut).mode & 0o777, 0o600);
      assert.equal(readFileSync(certOut, 'utf8').trim(), leaf.certPem.trim());
      assert.equal(outputOf(out).includes('BEGIN PRIVATE KEY'), false);

      const config = loadConfig(join(dir, 'connector.json'));
      const handle = await startConnector(config, { logSink: () => undefined });
      try {
        const start = Date.now();
        while (center.heartbeats.length === 0 && Date.now() - start < 5000) await sleep(20);
        assert.equal(center.heartbeats.length >= 1, true, 'existing-cert connector did not heartbeat');
      } finally {
        await handle.stop();
      }
    });
  } finally {
    await center.stop();
    removeDir(keyDir);
  }
});

test('existing certificate path: missing SAN, key mismatch, wrong CA, expired cert and missing key are input errors', async () => {
  const center = await startFakeCenter(certs);
  const workDir = makeTempDir('setup-existing-neg-');
  try {
    const pat = center.mintPat('alice', 'existing-neg-pat');
    const connector = center.mintConnector('alice');
    const connectorDomain = connectorDomainFor(connector.connector_id);
    const goodKey = generateExternalKey(workDir, 'good-key');
    const otherKey = generateExternalKey(workDir, 'other-key');
    const missingSan = createExternalLeaf({
      dir: workDir,
      name: 'missing-san',
      caCert: certs.caCert,
      caKey: certs.caKey,
      sans: ['dns:localhost'],
      key: goodKey,
    });
    const wrongKeyCert = createExternalLeaf({
      dir: workDir,
      name: 'wrong-key',
      caCert: certs.caCert,
      caKey: certs.caKey,
      sans: ['dns:localhost', 'ip:127.0.0.1', `dns:${connectorDomain}`],
      key: otherKey,
    });
    const alternateCa = createSelfSignedCa(workDir, 'alt-ca');
    const wrongCa = createExternalLeaf({
      dir: workDir,
      name: 'wrong-ca',
      caCert: alternateCa.certPath,
      caKey: alternateCa.keyPath,
      sans: ['dns:localhost', 'ip:127.0.0.1', `dns:${connectorDomain}`],
    });
    const expired = createExternalLeaf({
      dir: workDir,
      name: 'expired',
      caCert: certs.caCert,
      caKey: certs.caKey,
      sans: ['dns:localhost', 'ip:127.0.0.1', `dns:${connectorDomain}`],
      days: 0,
    });
    await sleep(1100);

    const cases: Array<{ name: string; cert: string; key: string; pattern: RegExp }> = [
      { name: 'missing-san', cert: missingSan.certPath, key: goodKey.keyPath, pattern: /SAN 未覆盖实际访问地址/ },
      { name: 'key-mismatch', cert: wrongKeyCert.certPath, key: goodKey.keyPath, pattern: /公钥与私钥不匹配/ },
      { name: 'wrong-ca', cert: wrongCa.certPath, key: wrongCa.keyPath, pattern: /证书链校验失败/ },
      { name: 'expired', cert: expired.certPath, key: expired.keyPath, pattern: /已过期/ },
    ];
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const patFile = writePatFile(dir, pat);
      const credFile = writeSecretFile(dir, 'credential.txt', connector.credential);
      for (const entry of cases) {
        const out = await runSetupWithIo([
          ...baseSetupArgs({ center, dir, port }),
          '--ca-file',
          certs.caCert,
          '--pat-file',
          patFile,
          '--connector-id',
          connector.connector_id,
          '--connector-credential-file',
          credFile,
          '--tls-cert-file',
          entry.cert,
          '--tls-key-file',
          entry.key,
        ]);
        assert.equal(out.code, 2, `case ${entry.name}: ${out.stderr}`);
        assert.match(out.stderr, entry.pattern, `case ${entry.name}`);
        assert.match(out.stderr, /未写入任何配置/);
        assertNoArtifacts(dir);
      }

      // Cert without a key is rejected before any network call.
      const missingKey = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port }),
        '--ca-file',
        certs.caCert,
        '--pat-file',
        patFile,
        '--connector-id',
        connector.connector_id,
        '--connector-credential-file',
        credFile,
        '--tls-cert-file',
        missingSan.certPath,
      ]);
      assert.equal(missingKey.code, 2);
      assert.match(missingKey.stderr, /--tls-key-file/);
      assertNoArtifacts(dir);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 0);
    });
  } finally {
    await center.stop();
    removeDir(workDir);
  }
});

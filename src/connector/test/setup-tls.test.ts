import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { createPrivateKey, createPublicKey, X509Certificate } from 'node:crypto';
import { mkdtempSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { makeTempDir, removeDir } from './helpers/tmp';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { createCaChain, createExternalLeaf, createSelfSignedCa, generateExternalKey } from './helpers/setup-certs';
import {
  certificateFingerprint,
  generateTlsKeyPair,
  isValidSpkiPublicKeyPem,
  normalizeHost,
  parseCaPem,
  sha256Hex,
  validateExistingCertificate,
  validateIssuedCertificate,
  TlsValidationError,
} from '../src/setup-tls';

let certDir: string;
let certs: TestCerts;
let workDir: string;

before(() => {
  certDir = makeTempDir('setup-tls-certs-');
  certs = generateTestCerts(certDir);
  workDir = makeTempDir('setup-tls-work-');
});
after(() => {
  removeDir(certDir);
  removeDir(workDir);
});

interface IssuedFixture {
  certificatePem: string;
  caPem: string;
  keyPem: string;
  publicKeyPem: string;
  cert: X509Certificate;
  response: Record<string, unknown>;
}

function makeIssuedFixture(name: string, options: { sans?: string[]; days?: number; caCert?: string; caKey?: string } = {}): IssuedFixture {
  const dir = mkdtempSync(join(workDir, `${name}-`));
  const key = generateExternalKey(dir, `${name}-key`);
  const leaf = createExternalLeaf({
    dir,
    name,
    caCert: options.caCert ?? certs.caCert,
    caKey: options.caKey ?? certs.caKey,
    sans: options.sans ?? ['dns:localhost', 'ip:127.0.0.1'],
    key,
    days: options.days ?? 30,
  });
  const cert = new X509Certificate(leaf.certPem);
  const caPem = readFileSync(options.caCert ?? certs.caCert, 'utf8');
  const publicKeyPem = readFileSync(key.publicKeyPath, 'utf8');
  const response: Record<string, unknown> = {
    schema_version: '1',
    certificate_pem: leaf.certPem,
    ca_certificate_pem: caPem,
    fingerprint_sha256: sha256Hex(cert.raw),
    expires_at: cert.validToDate.toISOString(),
  };
  return { certificatePem: leaf.certPem, caPem, keyPem: leaf.keyPem, publicKeyPem, cert, response };
}

test('generateTlsKeyPair: RSA 2048 SPKI public key matches the private key and is accepted by the request schema', () => {
  const pair = generateTlsKeyPair();
  assert.equal(/^-----BEGIN PRIVATE KEY-----\n/.test(pair.privateKeyPem), true);
  assert.equal(isValidSpkiPublicKeyPem(pair.publicKeyPem), true);
  assert.equal(/^-----BEGIN PUBLIC KEY-----\n/.test(pair.publicKeyPem), true);
  const privateKey = createPrivateKey(pair.privateKeyPem);
  assert.equal(privateKey.asymmetricKeyType, 'rsa');
  assert.equal(privateKey.asymmetricKeyDetails?.modulusLength, 2048);
  const derived = createPublicKey(privateKey).export({ type: 'spki', format: 'pem' });
  assert.equal(derived, pair.publicKeyPem);
});

test('normalizeHost: DNS/IP normalization, IPv6 canonicalization and loopback/mapped forms', () => {
  assert.deepEqual(normalizeHost('LocalHost'), { kind: 'dns', value: 'localhost', san: 'dns:localhost' });
  assert.deepEqual(normalizeHost('connector.example.test'), {
    kind: 'dns',
    value: 'connector.example.test',
    san: 'dns:connector.example.test',
  });
  assert.deepEqual(normalizeHost('192.168.1.20'), { kind: 'ip', value: '192.168.1.20', san: 'ip:192.168.1.20' });
  assert.deepEqual(normalizeHost('[2001:DB8:0:0:0:0:0:1]'), { kind: 'ip', value: '2001:db8::1', san: 'ip:2001:db8::1' });
  assert.deepEqual(normalizeHost('::ffff:127.0.0.1'), { kind: 'ip', value: '127.0.0.1', san: 'ip:127.0.0.1' });
  assert.deepEqual(normalizeHost('[::ffff:7f00:1]'), { kind: 'ip', value: '127.0.0.1', san: 'ip:127.0.0.1' });
  for (const invalid of ['bad_host.example', 'example.com.', '*.example.com', 'host:443', 'exa mple.com', '']) {
    assert.equal(normalizeHost(invalid), undefined, invalid);
  }
});

test('parseCaPem rejects non-CA certificates and stray content', () => {
  const leaf = makeIssuedFixture('non-ca');
  assert.throws(() => parseCaPem(leaf.certificatePem), /非 CA 证书/);
  assert.throws(() => parseCaPem(`${leaf.caPem}garbage`), /无法识别/);
  const parsed = parseCaPem(leaf.caPem);
  assert.equal(parsed.fingerprint, certificateFingerprint(leaf.caPem));
});

test('validateIssuedCertificate: accepts a valid response and returns normalized certificate metadata', () => {
  const fixture = makeIssuedFixture('valid');
  const result = validateIssuedCertificate({
    response: fixture.response,
    trustedCaPem: fixture.caPem,
    expectedSans: ['dns:localhost', 'ip:127.0.0.1'],
    privateKeyPem: fixture.keyPem,
  });
  assert.equal(result.leafFingerprint, sha256Hex(fixture.cert.raw));
  assert.equal(result.caFingerprint, certificateFingerprint(fixture.caPem));
  assert.equal(result.expiresAt, fixture.response.expires_at);
  assert.deepEqual(result.sans, ['dns:localhost', 'ip:127.0.0.1']);
  assert.equal(result.certificatePem.trim(), fixture.certificatePem.trim());
  assert.equal(result.notAfter, fixture.cert.validToDate.toISOString());
});

test('validateIssuedCertificate: rejects SAN mismatches, wrong CA, fingerprint/expires mismatches and malformed responses', () => {
  const extra = makeIssuedFixture('extra-san', { sans: ['dns:localhost', 'ip:127.0.0.1', 'dns:extra.example.test'] });
  assert.throws(
    () =>
      validateIssuedCertificate({
        response: extra.response,
        trustedCaPem: extra.caPem,
        expectedSans: ['dns:localhost', 'ip:127.0.0.1'],
        privateKeyPem: extra.keyPem,
      }),
    /SAN 与请求不一致.*多出 dns:extra\.example\.test/,
  );

  const missing = makeIssuedFixture('missing-san', { sans: ['dns:localhost'] });
  assert.throws(
    () =>
      validateIssuedCertificate({
        response: missing.response,
        trustedCaPem: missing.caPem,
        expectedSans: ['dns:localhost', 'ip:127.0.0.1'],
        privateKeyPem: missing.keyPem,
      }),
    /SAN 与请求不一致.*缺少 ip:127\.0\.0\.1/,
  );

  const valid = makeIssuedFixture('ca-mismatch');
  const alternate = createSelfSignedCa(workDir, 'mismatch-ca');
  assert.throws(
    () =>
      validateIssuedCertificate({
        response: valid.response,
        trustedCaPem: alternate.pem,
        expectedSans: ['dns:localhost', 'ip:127.0.0.1'],
        privateKeyPem: valid.keyPem,
      }),
    /CA 证书与已信任的部署 CA 指纹不一致/,
  );

  const wrongFp = makeIssuedFixture('wrong-fp');
  assert.throws(
    () =>
      validateIssuedCertificate({
        response: { ...wrongFp.response, fingerprint_sha256: '0'.repeat(64) },
        trustedCaPem: wrongFp.caPem,
        expectedSans: ['dns:localhost', 'ip:127.0.0.1'],
        privateKeyPem: wrongFp.keyPem,
      }),
    /fingerprint_sha256/,
  );

  const wrongExpires = makeIssuedFixture('wrong-exp');
  assert.throws(
    () =>
      validateIssuedCertificate({
        response: { ...wrongExpires.response, expires_at: new Date(Date.parse(wrongExpires.cert.validToDate.toISOString()) + 60_000).toISOString() },
        trustedCaPem: wrongExpires.caPem,
        expectedSans: ['dns:localhost', 'ip:127.0.0.1'],
        privateKeyPem: wrongExpires.keyPem,
      }),
    /expires_at/,
  );

  const wrongKey = makeIssuedFixture('wrong-key');
  const otherKey = generateExternalKey(join(workDir, 'wrong-key-other'), 'other');
  assert.throws(
    () =>
      validateIssuedCertificate({
        response: wrongKey.response,
        trustedCaPem: wrongKey.caPem,
        expectedSans: ['dns:localhost', 'ip:127.0.0.1'],
        privateKeyPem: readFileSync(otherKey.keyPath, 'utf8'),
      }),
    /公钥与本机私钥不匹配/,
  );

  assert.throws(
    () =>
      validateIssuedCertificate({
        response: { ...wrongKey.response, schema_version: '2' },
        trustedCaPem: wrongKey.caPem,
        expectedSans: ['dns:localhost', 'ip:127.0.0.1'],
        privateKeyPem: wrongKey.keyPem,
      }),
    /schema_version/,
  );
  assert.throws(
    () =>
      validateIssuedCertificate({
        response: { ...wrongKey.response, extra: true },
        trustedCaPem: wrongKey.caPem,
        expectedSans: ['dns:localhost', 'ip:127.0.0.1'],
        privateKeyPem: wrongKey.keyPem,
      }),
    /未知字段/,
  );
  assert.throws(
    () =>
      validateIssuedCertificate({
        response: { ...wrongKey.response, ca_certificate_pem: undefined },
        trustedCaPem: wrongKey.caPem,
        expectedSans: ['dns:localhost', 'ip:127.0.0.1'],
        privateKeyPem: wrongKey.keyPem,
      }),
    /缺少字段 ca_certificate_pem/,
  );
});

test('validateIssuedCertificate: rejects expired leaf certificates using an injected clock', () => {
  const expired = makeIssuedFixture('issued-expired', { days: 0 });
  assert.throws(
    () =>
      validateIssuedCertificate({
        response: expired.response,
        trustedCaPem: expired.caPem,
        expectedSans: ['dns:localhost', 'ip:127.0.0.1'],
        privateKeyPem: expired.keyPem,
        now: new Date(Date.now() + 5000),
      }),
    /已过期/,
  );
});

test('validateExistingCertificate: accepts a CA chain, allows extra SANs, and rejects expired/missing SANs and wrong keys', () => {
  const chain = createCaChain(workDir, 'existing-chain');
  const key = generateExternalKey(join(workDir, 'chain-leaf-keys'), 'chain-leaf');
  const leaf = createExternalLeaf({
    dir: join(workDir, 'chain-leaf'),
    name: 'chain-leaf',
    caCert: chain.intermediate.certPath,
    caKey: chain.intermediate.keyPath,
    sans: ['dns:localhost', 'ip:127.0.0.1', 'dns:extra.example.test'],
    key,
    days: 30,
  });
  const result = validateExistingCertificate({
    certificatePem: leaf.certPem,
    privateKeyPem: leaf.keyPem,
    caPem: chain.chainPem,
    requiredSans: ['dns:localhost', 'ip:127.0.0.1'],
  });
  assert.equal(result.caFingerprint, certificateFingerprint(chain.intermediate.pem));
  assert.equal(result.sans.includes('dns:extra.example.test'), true);

  // Reversed chain order is rejected (leaf is not issued by the root).
  assert.throws(
    () =>
      validateExistingCertificate({
        certificatePem: leaf.certPem,
        privateKeyPem: leaf.keyPem,
        caPem: `${chain.root.pem}${chain.intermediate.pem}`,
        requiredSans: ['dns:localhost', 'ip:127.0.0.1'],
      }),
    /证书链校验失败/,
  );

  // A non-CA certificate as trust anchor is rejected.
  assert.throws(
    () =>
      validateExistingCertificate({
        certificatePem: leaf.certPem,
        privateKeyPem: leaf.keyPem,
        caPem: leaf.certPem,
        requiredSans: ['dns:localhost', 'ip:127.0.0.1'],
      }),
    /CA 证书无效/,
  );

  // Missing required SAN.
  assert.throws(
    () =>
      validateExistingCertificate({
        certificatePem: leaf.certPem,
        privateKeyPem: leaf.keyPem,
        caPem: chain.chainPem,
        requiredSans: ['dns:localhost', 'ip:127.0.0.1', 'dns:missing.example.test'],
      }),
    /SAN 未覆盖实际访问地址.*missing\.example\.test/,
  );

  // Wrong private key.
  const otherKey = generateExternalKey(join(workDir, 'chain-leaf-other'), 'other');
  assert.throws(
    () =>
      validateExistingCertificate({
        certificatePem: leaf.certPem,
        privateKeyPem: readFileSync(otherKey.keyPath, 'utf8'),
        caPem: chain.chainPem,
        requiredSans: ['dns:localhost', 'ip:127.0.0.1'],
      }),
    /公钥与私钥不匹配/,
  );

  // Expired leaf (injected clock); the CA chain itself is still valid.
  const expiredKey = generateExternalKey(join(workDir, 'expired-existing-keys'), 'expired-existing');
  const expiredLeaf = createExternalLeaf({
    dir: join(workDir, 'expired-existing'),
    name: 'expired-existing',
    caCert: certs.caCert,
    caKey: certs.caKey,
    sans: ['dns:localhost', 'ip:127.0.0.1'],
    key: expiredKey,
    days: 0,
  });
  assert.throws(
    () =>
      validateExistingCertificate({
        certificatePem: expiredLeaf.certPem,
        privateKeyPem: expiredLeaf.keyPem,
        caPem: readFileSync(certs.caCert, 'utf8'),
        requiredSans: ['dns:localhost', 'ip:127.0.0.1'],
        now: new Date(Date.now() + 5000),
      }),
    /已过期/,
  );
});

test('private key validation rejects unsupported key types and malformed PEM', () => {
  const fixture = makeIssuedFixture('key-type');
  assert.throws(
    () =>
      validateIssuedCertificate({
        response: fixture.response,
        trustedCaPem: fixture.caPem,
        expectedSans: ['dns:localhost', 'ip:127.0.0.1'],
        privateKeyPem: 'not a private key',
      }),
    TlsValidationError,
  );
  assert.throws(
    () =>
      validateIssuedCertificate({
        response: fixture.response,
        trustedCaPem: fixture.caPem,
        expectedSans: ['dns:localhost', 'ip:127.0.0.1'],
        privateKeyPem: '-----BEGIN ENCRYPTED PRIVATE KEY-----\nAAAA\n-----END ENCRYPTED PRIVATE KEY-----\n',
      }),
    /私钥无法解析/,
  );
});

// Test-only TLS material generated on the fly with openssl into the package tmp/ dir.

import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { networkInterfaces } from 'node:os';
import { join } from 'node:path';

export interface TestCerts {
  dir: string;
  caCert: string;
  caKey: string;
  centerCert: string;
  centerKey: string;
  connectorCert: string;
  connectorKey: string;
  /** Local non-loopback IPv4 addresses included in the connector/center SANs. */
  localIPv4: string[];
}

function openssl(args: string[]): void {
  execFileSync('openssl', args, { stdio: ['ignore', 'ignore', 'pipe'] });
}

function localNonLoopbackIPv4(): string[] {
  const result = new Set<string>();
  for (const entries of Object.values(networkInterfaces())) {
    for (const entry of entries ?? []) {
      if (entry.family === 'IPv4' && !entry.internal) result.add(entry.address);
    }
  }
  return [...result];
}

function waitForCertValidity(path: string): void {
  const text = execFileSync('openssl', ['x509', '-in', path, '-noout', '-startdate'], { encoding: 'utf8' });
  const match = /notBefore=(.+)/.exec(text);
  if (match === null) return;
  const notBefore = Date.parse(match[1].trim());
  if (Number.isNaN(notBefore)) return;
  // Extra margin tolerates small backward clock steps on virtualized hosts.
  for (;;) {
    const remaining = notBefore + 5000 - Date.now();
    if (remaining <= 0) return;
    Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, Math.min(remaining, 1000));
  }
}

export function generateTestCerts(dir: string): TestCerts {
  mkdirSync(dir, { recursive: true });
  const caKey = join(dir, 'ca.key');
  const caCert = join(dir, 'ca.crt');
  const centerKey = join(dir, 'center.key');
  const centerCert = join(dir, 'center.crt');
  const connectorKey = join(dir, 'connector.key');
  const connectorCert = join(dir, 'connector.crt');
  const localIPv4 = localNonLoopbackIPv4();

  if (!existsSync(caCert)) {
    openssl([
      'req', '-x509', '-newkey', 'rsa:2048', '-nodes',
      '-keyout', caKey, '-out', caCert, '-days', '2', '-sha256',
      '-subj', '/CN=feedstock-test-ca',
    ]);
  }

  const san = ['DNS:localhost', 'IP:127.0.0.1', 'IP:::1', ...localIPv4.map((ip) => `IP:${ip}`)].join(',');
  const extPath = join(dir, 'leaf.ext.cnf');
  writeFileSync(
    extPath,
    [
      'basicConstraints=CA:FALSE',
      'keyUsage=digitalSignature,keyEncipherment',
      'extendedKeyUsage=serverAuth',
      `subjectAltName=${san}`,
      '',
    ].join('\n'),
  );

  for (const [name, keyPath, certPath] of [
    ['center', centerKey, centerCert],
    ['connector', connectorKey, connectorCert],
  ] as const) {
    if (existsSync(certPath) && existsSync(keyPath)) continue;
    const csr = join(dir, `${name}.csr`);
    openssl([
      'req', '-newkey', 'rsa:2048', '-nodes',
      '-keyout', keyPath, '-out', csr,
      '-subj', `/CN=${name === 'center' ? 'localhost' : 'localhost'}`,
    ]);
    openssl([
      'x509', '-req', '-in', csr,
      '-CA', caCert, '-CAkey', caKey, '-CAcreateserial',
      '-out', certPath, '-days', '2', '-sha256', '-extfile', extPath,
    ]);
  }
  // OpenSSL sets notBefore to the issuing second; virtualized clocks can also step back
  // slightly. Wait until all generated certs are valid before running TLS/verification.
  for (const certPath of [caCert, centerCert, connectorCert]) waitForCertValidity(certPath);
  // Sanity: leaf certificates verify against the generated CA.
  openssl(['verify', '-CAfile', caCert, centerCert]);
  openssl(['verify', '-CAfile', caCert, connectorCert]);

  return { dir, caCert, caKey, centerCert, centerKey, connectorCert, connectorKey, localIPv4 };
}

export function readCertPem(path: string): Buffer {
  return readFileSync(path);
}

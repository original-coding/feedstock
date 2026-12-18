// Test-only helpers that create external CA / leaf certificates with openssl. Used by
// setup tests for the "existing certificate / organization CA" path.

import { execFileSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

function openssl(args: string[]): void {
  execFileSync('openssl', args, { stdio: ['ignore', 'ignore', 'pipe'] });
}

function opensslExt(sans: string[]): string {
  return sans
    .map((san) => (san.startsWith('dns:') ? `DNS:${san.slice(4)}` : san.startsWith('ip:') ? `IP:${san.slice(3)}` : san))
    .join(',');
}

export interface ExternalKey {
  keyPath: string;
  publicKeyPath: string;
}

export function generateExternalKey(dir: string, name: string): ExternalKey {
  mkdirSync(dir, { recursive: true });
  const keyPath = join(dir, `${name}.key`);
  const publicKeyPath = join(dir, `${name}.pub`);
  openssl(['genpkey', '-algorithm', 'RSA', '-pkeyopt', 'rsa_keygen_bits:2048', '-out', keyPath]);
  openssl(['pkey', '-in', keyPath, '-pubout', '-out', publicKeyPath]);
  return { keyPath, publicKeyPath };
}

export function createSelfSignedCa(dir: string, name = 'alternate-ca'): { certPath: string; keyPath: string; pem: string } {
  mkdirSync(dir, { recursive: true });
  const certPath = join(dir, `${name}.crt`);
  const keyPath = join(dir, `${name}.key`);
  openssl([
    'req', '-x509', '-newkey', 'rsa:2048', '-nodes',
    '-keyout', keyPath, '-out', certPath, '-days', '2', '-sha256',
    '-subj', `/CN=${name}`,
  ]);
  return { certPath, keyPath, pem: readFileSync(certPath, 'utf8') };
}

export interface ExternalLeafOptions {
  dir: string;
  name: string;
  caCert: string;
  caKey: string;
  sans: string[];
  /** Key used to sign the CSR (and therefore bound to the certificate). Defaults to a new key. */
  key?: ExternalKey;
  days?: number;
}

export interface ExternalLeaf {
  certPath: string;
  keyPath: string;
  certPem: string;
  keyPem: string;
}

export function createExternalLeaf(options: ExternalLeafOptions): ExternalLeaf {
  const { dir, name } = options;
  mkdirSync(dir, { recursive: true });
  const key = options.key ?? generateExternalKey(dir, name);
  const csrPath = join(dir, `${name}.csr`);
  const extPath = join(dir, `${name}.ext.cnf`);
  const certPath = join(dir, `${name}.crt`);
  openssl(['req', '-new', '-key', key.keyPath, '-out', csrPath, '-subj', '/CN=feedstock-connector']);
  writeFileSync(
    extPath,
    [
      'basicConstraints=CA:FALSE',
      'keyUsage=digitalSignature,keyEncipherment',
      'extendedKeyUsage=serverAuth',
      `subjectAltName=${opensslExt(options.sans)}`,
      '',
    ].join('\n'),
  );
  const serial = `0x${randomBytes(8).toString('hex')}`;
  openssl([
    'x509', '-req', '-in', csrPath,
    '-CA', options.caCert, '-CAkey', options.caKey,
    '-set_serial', serial,
    '-out', certPath, '-days', String(options.days ?? 2), '-sha256',
    '-extfile', extPath,
  ]);
  return {
    certPath,
    keyPath: key.keyPath,
    certPem: readFileSync(certPath, 'utf8'),
    keyPem: readFileSync(key.keyPath, 'utf8'),
  };
}

export interface CaChainFiles {
  root: { certPath: string; keyPath: string; pem: string };
  intermediate: { certPath: string; keyPath: string; pem: string };
  /** Issuer-first trust chain PEM (intermediate followed by root). */
  chainPem: string;
}

/** Root CA -> intermediate CA (both CA:TRUE); leaves signed by the intermediate. */
export function createCaChain(dir: string, name = 'chain'): CaChainFiles {
  mkdirSync(dir, { recursive: true });
  const root = createSelfSignedCa(dir, `${name}-root`);
  const intKeyPath = join(dir, `${name}-intermediate.key`);
  const intCsrPath = join(dir, `${name}-intermediate.csr`);
  const intCertPath = join(dir, `${name}-intermediate.crt`);
  const intExtPath = join(dir, `${name}-intermediate.ext.cnf`);
  openssl(['genpkey', '-algorithm', 'RSA', '-pkeyopt', 'rsa_keygen_bits:2048', '-out', intKeyPath]);
  openssl(['req', '-new', '-key', intKeyPath, '-out', intCsrPath, '-subj', `/CN=${name}-intermediate`]);
  writeFileSync(
    intExtPath,
    ['basicConstraints=critical,CA:TRUE', 'keyUsage=critical,keyCertSign,cRLSign', ''].join('\n'),
  );
  openssl([
    'x509', '-req', '-in', intCsrPath,
    '-CA', root.certPath, '-CAkey', root.keyPath,
    '-set_serial', `0x${randomBytes(8).toString('hex')}`,
    '-out', intCertPath, '-days', '2', '-sha256',
    '-extfile', intExtPath,
  ]);
  const intPem = readFileSync(intCertPath, 'utf8');
  return {
    root,
    intermediate: { certPath: intCertPath, keyPath: intKeyPath, pem: intPem },
    chainPem: `${intPem}${root.pem}`,
  };
}

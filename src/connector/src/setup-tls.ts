// TLS, CA trust and certificate validation helpers for `feedstock-connector setup`.
// Undefined behavior is deliberate: every helper fails closed with a message that never
// embeds key material, certificate bodies or other secrets.

import {
  createHash,
  createPrivateKey,
  createPublicKey,
  generateKeyPairSync,
  X509Certificate,
  type KeyObject,
} from 'node:crypto';
import { isIP } from 'node:net';

export const SERVER_AUTH_OID = '1.3.6.1.5.5.7.3.1';
export const CA_FINGERPRINT_PATTERN = /^[a-f0-9]{64}$/;
const RFC3339_UTC_PATTERN = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?Z$/;
const CLOCK_SKEW_MS = 5 * 60 * 1000;
const MAX_DNS_LENGTH = 253;

export class TlsValidationError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'TlsValidationError';
  }
}

export function sha256Hex(data: Buffer | string): string {
  return createHash('sha256').update(data).digest('hex');
}

/** Normalize a user-supplied SHA-256 fingerprint (accepts uppercase, colons and `sha256:` prefix). */
export function normalizeFingerprint(input: string): string | undefined {
  let value = input.trim().toLowerCase();
  if (value.startsWith('sha256:')) value = value.slice('sha256:'.length);
  value = value.replace(/[:\s]/g, '');
  return CA_FINGERPRINT_PATTERN.test(value) ? value : undefined;
}

/** Extract PEM CERTIFICATE blocks; rejects private/public keys, other block types and stray text. */
export function parseCertificatePemBlocks(pem: string): string[] {
  const normalized = pem.replace(/\r\n/g, '\n').trim();
  if (normalized.length === 0) throw new TlsValidationError('证书 PEM 内容为空');
  const blockPattern = /-----BEGIN ([A-Z0-9 ]+)-----\n([A-Za-z0-9+/=\n]+?)-----END \1-----/g;
  const blocks: string[] = [];
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  while ((match = blockPattern.exec(normalized)) !== null) {
    if (normalized.slice(lastIndex, match.index).trim().length > 0) {
      throw new TlsValidationError('证书 PEM 含无法识别的非证书内容');
    }
    if (match[1] !== 'CERTIFICATE') {
      throw new TlsValidationError('证书 PEM 只能包含 CERTIFICATE 块（不得包含私钥或公钥块）');
    }
    blocks.push(`${match[0]}\n`);
    lastIndex = match.index + match[0].length;
  }
  if (normalized.slice(lastIndex).trim().length > 0) {
    throw new TlsValidationError('证书 PEM 含无法识别的非证书内容');
  }
  if (blocks.length === 0) throw new TlsValidationError('证书 PEM 未包含 CERTIFICATE 块');
  return blocks;
}

export function normalizePem(blocks: string[]): string {
  return blocks.join('');
}

export function certificateFingerprint(pem: string): string {
  const blocks = parseCertificatePemBlocks(pem);
  const cert = new X509Certificate(blocks[0]);
  return sha256Hex(cert.raw);
}

export interface CaChain {
  blocks: string[];
  pems: string[];
  certs: X509Certificate[];
  /** Canonical fingerprint of the first certificate (the issuing/trust-anchor CA). */
  fingerprint: string;
}

/** Parse and stably validate a CA / trust-chain PEM (issuer first). */
export function parseCaPem(pem: string): CaChain {
  const blocks = parseCertificatePemBlocks(pem);
  const certs: X509Certificate[] = [];
  for (const block of blocks) {
    let cert: X509Certificate;
    try {
      cert = new X509Certificate(block);
    } catch {
      throw new TlsValidationError('CA 证书无法解析');
    }
    if (cert.ca !== true) {
      throw new TlsValidationError('CA 信任链中包含非 CA 证书');
    }
    certs.push(cert);
  }
  return { blocks, pems: blocks, certs, fingerprint: sha256Hex(certs[0].raw) };
}

export interface NormalizedHost {
  kind: 'dns' | 'ip';
  value: string;
  san: string;
}

function ipv6MappedToIpv4(host: string): string | undefined {
  // Accept both dotted (`::ffff:127.0.0.1`) and canonical hex (`::ffff:7f00:1`) forms.
  const dotted = /^::ffff:(\d{1,3}(?:\.\d{1,3}){3})$/i.exec(host);
  if (dotted) return isIP(dotted[1]) === 4 ? dotted[1] : undefined;
  const hex = /^::ffff:([0-9a-f]{1,4}):([0-9a-f]{1,4})$/i.exec(host);
  if (hex) {
    const high = parseInt(hex[1], 16);
    const low = parseInt(hex[2], 16);
    return `${(high >> 8) & 0xff}.${high & 0xff}.${(low >> 8) & 0xff}.${low & 0xff}`;
  }
  return undefined;
}

function canonicalIpv6(host: string): string | undefined {
  const stripped = host.startsWith('[') && host.endsWith(']') ? host.slice(1, -1) : host;
  if (stripped.includes('%')) return undefined;
  if (isIP(stripped) !== 6) return undefined;
  try {
    const url = new URL(`https://[${stripped}]/`);
    const canonical = url.hostname.startsWith('[') ? url.hostname.slice(1, -1) : url.hostname;
    return isIP(canonical) === 6 ? canonical.toLowerCase() : undefined;
  } catch {
    return undefined;
  }
}

/** Normalize a DNS name or IP literal into an allowed certificate SAN (`dns:` / `ip:`). */
export function normalizeHost(raw: string): NormalizedHost | undefined {
  const host = raw.trim();
  if (host.length === 0 || host.length > 512) return undefined;
  const unbracketed = host.startsWith('[') && host.endsWith(']') ? host.slice(1, -1) : host;

  if (isIP(unbracketed) === 4) {
    return { kind: 'ip', value: unbracketed, san: `ip:${unbracketed}` };
  }
  if (isIP(unbracketed) === 6) {
    const mapped = ipv6MappedToIpv4(unbracketed);
    if (mapped !== undefined) return { kind: 'ip', value: mapped, san: `ip:${mapped}` };
    const canonical = canonicalIpv6(unbracketed);
    if (canonical === undefined) return undefined;
    return { kind: 'ip', value: canonical, san: `ip:${canonical}` };
  }
  // DNS: only lowercase LDH labels; no wildcard, trailing dot, port, underscore or non-ASCII.
  const dns = unbracketed.toLowerCase();
  if (dns.length === 0 || dns.length > MAX_DNS_LENGTH || dns.endsWith('.')) return undefined;
  const labels = dns.split('.');
  for (const label of labels) {
    if (label.length < 1 || label.length > 63) return undefined;
    if (!/^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(label)) return undefined;
  }
  return { kind: 'dns', value: dns, san: `dns:${dns}` };
}

export function isLoopbackHost(host: NormalizedHost): boolean {
  if (host.kind === 'dns') return host.value === 'localhost' || host.value.endsWith('.localhost');
  if (host.value === '::1') return true;
  const octets = host.value.split('.').map((part) => Number(part));
  return octets.length === 4 && octets[0] === 127;
}

function hostFromUrl(value: string, field: string): NormalizedHost {
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    throw new TlsValidationError(`${field} 不是合法的 https URL`);
  }
  if (url.protocol !== 'https:') throw new TlsValidationError(`${field} 必须使用 https://`);
  if (url.username.length > 0 || url.password.length > 0) {
    throw new TlsValidationError(`${field} 不得包含凭据`);
  }
  const normalized = normalizeHost(url.hostname);
  if (normalized === undefined) throw new TlsValidationError(`${field} 的主机名不是合法 DNS 名称或 IP 地址`);
  return normalized;
}

export interface SanDerivationInput {
  publicFetchUrl: string;
  listenHost: string;
  localApiUrl: string;
}

/**
 * Derive the certificate SAN set from the actual public fetch URL host, listen address and
 * loopback. There is deliberately no arbitrary SAN input: a local API host outside this scope
 * is rejected instead of silently added.
 */
export function deriveSubjectAltNames(input: SanDerivationInput): string[] {
  const publicHost = hostFromUrl(input.publicFetchUrl, 'public_fetch_url');
  const localApiHost = hostFromUrl(input.localApiUrl, 'local_api_url');

  const required = new Map<string, NormalizedHost>();
  const add = (host: NormalizedHost): void => {
    required.set(host.san, host);
  };
  // Loopback is always reachable from the connector host and is required for local access.
  add({ kind: 'dns', value: 'localhost', san: 'dns:localhost' });
  add({ kind: 'ip', value: '127.0.0.1', san: 'ip:127.0.0.1' });
  add(publicHost);

  const rawListen = input.listenHost.trim();
  const listenHost = rawListen.replace(/^\[|\]$/g, '');
  if (rawListen.length > 0 && listenHost !== '0.0.0.0' && listenHost !== '::') {
    const normalizedListen = normalizeHost(rawListen);
    if (normalizedListen === undefined) {
      throw new TlsValidationError('listen_host 不是合法的主机名或 IP 地址');
    }
    add(normalizedListen);
  }

  if (isLoopbackHost(localApiHost)) {
    add(localApiHost);
  } else if (!required.has(localApiHost.san)) {
    throw new TlsValidationError(
      'local_api_url 的主机既不是 loopback，也不在 public_fetch_url / listen_host 派生范围内；' +
        '请让 local_api_url 使用 127.0.0.1/localhost，或与 public_fetch_url 使用同一主机',
    );
  }

  if (required.size > 8) {
    throw new TlsValidationError('派生的证书 SAN 超过 8 项，请简化 public_fetch_url / listen_host');
  }

  const values = [...required.values()];
  const loopbackOrder = ['dns:localhost', 'ip:127.0.0.1'];
  const head = loopbackOrder
    .map((san) => required.get(san))
    .filter((host): host is NormalizedHost => host !== undefined);
  const tail = values
    .filter((host) => !loopbackOrder.includes(host.san))
    .sort((a, b) => (a.san < b.san ? -1 : a.san > b.san ? 1 : 0));
  return [...head, ...tail].map((host) => host.san);
}

export interface GeneratedTlsKeyPair {
  privateKeyPem: string;
  publicKeyPem: string;
}

/** Generate a fresh RSA 2048 key pair locally; only the SPKI public key is sent to the center. */
export function generateTlsKeyPair(): GeneratedTlsKeyPair {
  const { privateKey, publicKey } = generateKeyPairSync('rsa', {
    modulusLength: 2048,
    publicKeyEncoding: { type: 'spki', format: 'pem' },
    privateKeyEncoding: { type: 'pkcs8', format: 'pem' },
  });
  return { privateKeyPem: String(privateKey), publicKeyPem: String(publicKey) };
}

export function isValidSpkiPublicKeyPem(pem: string): boolean {
  return /^-----BEGIN PUBLIC KEY-----\n[A-Za-z0-9+/=\n]+-----END PUBLIC KEY-----\n?$/.test(pem);
}

function loadPrivateKey(pem: string): KeyObject {
  let key: KeyObject;
  try {
    key = createPrivateKey(pem);
  } catch {
    throw new TlsValidationError('私钥无法解析（需为未加密的 PEM 私钥，不支持的格式或已加密私钥将被拒绝）');
  }
  if (key.asymmetricKeyType === 'rsa') {
    const bits = key.asymmetricKeyDetails?.modulusLength ?? 0;
    if (bits !== 2048 && bits !== 3072 && bits !== 4096) {
      throw new TlsValidationError('RSA 私钥长度必须为 2048/3072/4096 位');
    }
  } else if (key.asymmetricKeyType === 'ec') {
    const curve = key.asymmetricKeyDetails?.namedCurve ?? '';
    if (curve !== 'prime256v1' && curve !== 'secp384r1') {
      throw new TlsValidationError('ECDSA 私钥曲线必须为 P-256（prime256v1）或 P-384（secp384r1）');
    }
  } else {
    throw new TlsValidationError('私钥类型不受支持（仅支持 RSA 2048/3072/4096 或 ECDSA P-256/P-384）');
  }
  return key;
}

interface ParsedX509Sans {
  sans: Set<string>;
  unknown: string[];
}

function parseX509Sans(cert: X509Certificate): ParsedX509Sans {
  const sans = new Set<string>();
  const unknown: string[] = [];
  const raw = cert.subjectAltName;
  if (raw === undefined || raw.length === 0) return { sans, unknown };
  for (const entry of raw.split(/,\s*/)) {
    if (entry.startsWith('DNS:')) {
      const normalized = normalizeHost(entry.slice('DNS:'.length));
      if (normalized !== undefined && normalized.kind === 'dns') sans.add(normalized.san);
      else unknown.push('DNS');
    } else if (entry.startsWith('IP Address:')) {
      const normalized = normalizeHost(entry.slice('IP Address:'.length));
      if (normalized !== undefined && normalized.kind === 'ip') sans.add(normalized.san);
      else unknown.push('IP');
    } else if (entry.startsWith('IP:')) {
      const normalized = normalizeHost(entry.slice('IP:'.length));
      if (normalized !== undefined && normalized.kind === 'ip') sans.add(normalized.san);
      else unknown.push('IP');
    } else {
      unknown.push(entry.split(':')[0] ?? 'unknown');
    }
  }
  return { sans, unknown };
}

// Node 20 的 X509Certificate 只提供 validFrom/validTo 字符串；Node 22 才提供
// validFromDate/validToDate。连接器包声明 Node >=20，这里做兼容回退。
function certValidFromDate(cert: X509Certificate): Date {
  const value = (cert as X509Certificate & { validFromDate?: Date }).validFromDate;
  return value ?? new Date(cert.validFrom);
}

function certValidToDate(cert: X509Certificate): Date {
  const value = (cert as X509Certificate & { validToDate?: Date }).validToDate;
  return value ?? new Date(cert.validTo);
}

function leafValidityError(cert: X509Certificate, now: Date, label: string): string | undefined {
  const validTo = certValidToDate(cert);
  const validFrom = certValidFromDate(cert);
  if (validTo.getTime() <= now.getTime()) return `${label}已过期（notAfter ${validTo.toISOString()}）`;
  if (validFrom.getTime() > now.getTime() + CLOCK_SKEW_MS) {
    return `${label}尚未生效（notBefore ${validFrom.toISOString()}）`;
  }
  return undefined;
}

function verifyChainAgainstCa(leaf: X509Certificate, caChain: CaChain, now: Date): void {
  if (caChain.certs.length === 0) throw new TlsValidationError('CA 信任链为空');
  for (const ca of caChain.certs) {
    if (certValidToDate(ca).getTime() <= now.getTime()) throw new TlsValidationError('CA 证书已过期');
    if (certValidFromDate(ca).getTime() > now.getTime() + CLOCK_SKEW_MS) throw new TlsValidationError('CA 证书尚未生效');
  }
  const issuer = caChain.certs[0];
  let issued = false;
  let verified = false;
  try {
    issued = leaf.checkIssued(issuer);
    verified = leaf.verify(issuer.publicKey);
  } catch {
    issued = false;
    verified = false;
  }
  if (!issued || !verified) {
    throw new TlsValidationError('证书链校验失败：叶子证书不是由受信任的部署 CA 签发的');
  }
  for (let index = 0; index < caChain.certs.length - 1; index += 1) {
    const child = caChain.certs[index];
    const parent = caChain.certs[index + 1];
    let ok = false;
    try {
      ok = child.checkIssued(parent) && child.verify(parent.publicKey);
    } catch {
      ok = false;
    }
    if (!ok) throw new TlsValidationError('CA 证书链不完整或顺序错误（签发 CA 必须在最前，上级 CA 在后）');
  }
}

function assertPlainObject(value: unknown, label: string): Record<string, unknown> {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) {
    throw new TlsValidationError(`${label}必须是 JSON 对象`);
  }
  return value as Record<string, unknown>;
}

const ISSUED_RESPONSE_KEYS = new Set([
  'schema_version',
  'certificate_pem',
  'ca_certificate_pem',
  'fingerprint_sha256',
  'expires_at',
]);

export interface ValidatedCertificate {
  certificatePem: string;
  caPem?: string;
  leafFingerprint: string;
  caFingerprint?: string;
  notBefore: string;
  notAfter: string;
  expiresAt?: string;
  sans: string[];
}

export interface ValidateIssuedInput {
  /** Raw JSON body returned by POST /connectors/certificate/issue. */
  response: unknown;
  trustedCaPem: string;
  expectedSans: string[];
  privateKeyPem: string;
  now?: Date;
}

/**
 * Validate an auto-issued certificate response end to end before anything is written:
 * response schema, CA fingerprint, chain, leaf profile, fingerprint, expires_at, SAN set,
 * key match and validity.
 */
export function validateIssuedCertificate(input: ValidateIssuedInput): ValidatedCertificate {
  const now = input.now ?? new Date();
  const raw = assertPlainObject(input.response, '签发响应');
  for (const key of Object.keys(raw)) {
    if (!ISSUED_RESPONSE_KEYS.has(key)) throw new TlsValidationError('签发响应包含未知字段');
  }
  for (const key of ISSUED_RESPONSE_KEYS) {
    if (!(key in raw) || raw[key] === undefined) throw new TlsValidationError(`签发响应缺少字段 ${key}`);
  }
  if (raw.schema_version !== '1') throw new TlsValidationError('签发响应 schema_version 不受支持');
  if (typeof raw.certificate_pem !== 'string' || raw.certificate_pem.length === 0) {
    throw new TlsValidationError('签发响应 certificate_pem 无效');
  }
  if (typeof raw.ca_certificate_pem !== 'string' || raw.ca_certificate_pem.length === 0) {
    throw new TlsValidationError('签发响应 ca_certificate_pem 无效');
  }
  if (typeof raw.fingerprint_sha256 !== 'string' || !CA_FINGERPRINT_PATTERN.test(raw.fingerprint_sha256)) {
    throw new TlsValidationError('签发响应 fingerprint_sha256 不是 64 位小写十六进制');
  }
  if (typeof raw.expires_at !== 'string' || !RFC3339_UTC_PATTERN.test(raw.expires_at)) {
    throw new TlsValidationError('签发响应 expires_at 不是 RFC 3339 UTC 时间');
  }

  let trustedChain: CaChain;
  try {
    trustedChain = parseCaPem(input.trustedCaPem);
  } catch (err) {
    if (err instanceof TlsValidationError) throw new TlsValidationError(`已信任的部署 CA 无法解析：${err.message}`);
    throw new TlsValidationError('已信任的部署 CA 无法解析');
  }

  let responseChain: CaChain;
  try {
    responseChain = parseCaPem(raw.ca_certificate_pem);
  } catch (err) {
    if (err instanceof TlsValidationError) throw new TlsValidationError(`签发响应中的 CA 证书无效：${err.message}`);
    throw new TlsValidationError('签发响应中的 CA 证书无效');
  }
  if (responseChain.fingerprint !== trustedChain.fingerprint) {
    throw new TlsValidationError('签发响应中的 CA 证书与已信任的部署 CA 指纹不一致');
  }

  const leafBlocks = parseCertificatePemBlocks(raw.certificate_pem);
  if (leafBlocks.length !== 1) throw new TlsValidationError('签发响应应只包含一张叶子证书');
  let leaf: X509Certificate;
  try {
    leaf = new X509Certificate(leafBlocks[0]);
  } catch {
    throw new TlsValidationError('签发响应 certificate_pem 无法解析');
  }

  verifyChainAgainstCa(leaf, responseChain, now);

  if (leaf.ca === true) throw new TlsValidationError('签发的叶子证书不得是 CA 证书（basicConstraints CA:TRUE）');
  const eku = leaf.keyUsage;
  if (!Array.isArray(eku) || !eku.includes(SERVER_AUTH_OID)) {
    throw new TlsValidationError('签发的叶子证书缺少 serverAuth 扩展密钥用法');
  }

  const leafFingerprint = sha256Hex(leaf.raw);
  if (raw.fingerprint_sha256 !== leafFingerprint) {
    throw new TlsValidationError('签发响应的 fingerprint_sha256 与叶子证书独立计算结果不一致');
  }

  const expiresMs = Date.parse(raw.expires_at);
  if (!Number.isFinite(expiresMs) || expiresMs !== certValidToDate(leaf).getTime()) {
    throw new TlsValidationError('签发响应的 expires_at 与叶子证书 notAfter 不一致');
  }

  const expected = new Set(input.expectedSans);
  const parsed = parseX509Sans(leaf);
  const missing = [...expected].filter((san) => !parsed.sans.has(san));
  const extra = [...parsed.sans].filter((san) => !expected.has(san));
  if (parsed.unknown.length > 0 || missing.length > 0 || extra.length > 0) {
    const parts: string[] = [];
    if (missing.length > 0) parts.push(`缺少 ${missing.join(', ')}`);
    if (extra.length > 0) parts.push(`多出 ${extra.join(', ')}`);
    if (parsed.unknown.length > 0) parts.push(`含不支持的 SAN 类型 ${parsed.unknown.join(', ')}`);
    throw new TlsValidationError(`签发的证书 SAN 与请求不一致（${parts.join('；')}）`);
  }

  let privateKey: KeyObject;
  try {
    privateKey = loadPrivateKey(input.privateKeyPem);
  } catch (err) {
    if (err instanceof TlsValidationError) throw err;
    throw new TlsValidationError('私钥无法解析');
  }
  let keyMatches = false;
  try {
    keyMatches = leaf.checkPrivateKey(privateKey);
  } catch {
    keyMatches = false;
  }
  if (!keyMatches) {
    // Fall back to SPKI comparison so the diagnostic is unambiguous.
    try {
      const leafSpki = leaf.publicKey.export({ type: 'spki', format: 'der' });
      const keySpki = createPublicKey(privateKey).export({ type: 'spki', format: 'der' });
      keyMatches = leafSpki.equals(keySpki);
    } catch {
      keyMatches = false;
    }
  }
  if (!keyMatches) throw new TlsValidationError('签发的叶子证书公钥与本机私钥不匹配');

  const validity = leafValidityError(leaf, now, '签发的叶子证书');
  if (validity !== undefined) throw new TlsValidationError(validity);

  return {
    certificatePem: leafBlocks[0],
    caPem: normalizePem(responseChain.blocks),
    leafFingerprint,
    caFingerprint: responseChain.fingerprint,
    notBefore: certValidFromDate(leaf).toISOString(),
    notAfter: certValidToDate(leaf).toISOString(),
    expiresAt: raw.expires_at,
    sans: [...parsed.sans].sort(),
  };
}

export interface ValidateExistingInput {
  certificatePem: string;
  privateKeyPem: string;
  caPem: string;
  requiredSans: string[];
  now?: Date;
}

/**
 * Validate a caller-provided certificate/key pair (organization CA pre-signed or manually
 * issued). The certificate must chain to the trusted CA, cover all required SANs, match the
 * private key and be valid now.
 */
export function validateExistingCertificate(input: ValidateExistingInput): ValidatedCertificate {
  const now = input.now ?? new Date();
  let caChain: CaChain;
  try {
    caChain = parseCaPem(input.caPem);
  } catch (err) {
    if (err instanceof TlsValidationError) throw new TlsValidationError(`CA 证书无效：${err.message}`);
    throw new TlsValidationError('CA 证书无效');
  }
  const blocks = parseCertificatePemBlocks(input.certificatePem);
  if (blocks.length !== 1) throw new TlsValidationError('TLS 证书文件应只包含一张叶子证书');
  let leaf: X509Certificate;
  try {
    leaf = new X509Certificate(blocks[0]);
  } catch {
    throw new TlsValidationError('TLS 证书无法解析');
  }
  verifyChainAgainstCa(leaf, caChain, now);

  if (leaf.ca === true) throw new TlsValidationError('TLS 叶子证书不得是 CA 证书（basicConstraints CA:TRUE）');
  const eku = leaf.keyUsage;
  if (Array.isArray(eku) && eku.length > 0 && !eku.includes(SERVER_AUTH_OID)) {
    throw new TlsValidationError('TLS 叶子证书缺少 serverAuth 扩展密钥用法');
  }

  const required = new Set(input.requiredSans);
  const parsed = parseX509Sans(leaf);
  const missing = [...required].filter((san) => !parsed.sans.has(san));
  if (missing.length > 0) {
    throw new TlsValidationError(`TLS 证书 SAN 未覆盖实际访问地址（缺少 ${missing.join(', ')}）`);
  }

  let privateKey: KeyObject;
  try {
    privateKey = loadPrivateKey(input.privateKeyPem);
  } catch (err) {
    if (err instanceof TlsValidationError) throw err;
    throw new TlsValidationError('私钥无法解析');
  }
  let keyMatches = false;
  try {
    keyMatches = leaf.checkPrivateKey(privateKey);
  } catch {
    keyMatches = false;
  }
  if (!keyMatches) {
    try {
      const leafSpki = leaf.publicKey.export({ type: 'spki', format: 'der' });
      const keySpki = createPublicKey(privateKey).export({ type: 'spki', format: 'der' });
      keyMatches = leafSpki.equals(keySpki);
    } catch {
      keyMatches = false;
    }
  }
  if (!keyMatches) throw new TlsValidationError('TLS 证书公钥与私钥不匹配');

  const validity = leafValidityError(leaf, now, 'TLS 证书');
  if (validity !== undefined) throw new TlsValidationError(validity);

  return {
    certificatePem: blocks[0],
    caPem: normalizePem(caChain.blocks),
    leafFingerprint: sha256Hex(leaf.raw),
    caFingerprint: caChain.fingerprint,
    notBefore: certValidFromDate(leaf).toISOString(),
    notAfter: certValidToDate(leaf).toISOString(),
    sans: [...parsed.sans].sort(),
  };
}

// ---------------------------------------------------------------------------
// System trust store installation (optional, best effort, never silently "succeeds").
// ---------------------------------------------------------------------------

export interface SystemTrustPlan {
  supported: boolean;
  requiresElevation: boolean;
  manual: string;
}

export function systemTrustPlan(platform: NodeJS.Platform, caFile: string): SystemTrustPlan {
  if (platform === 'linux') {
    return {
      supported: true,
      requiresElevation: true,
      manual: `sudo cp "${caFile}" /usr/local/share/ca-certificates/feedstock-connector-ca.crt && sudo update-ca-certificates`,
    };
  }
  if (platform === 'win32') {
    return {
      supported: true,
      requiresElevation: false,
      manual: `certutil -user -addstore Root "${caFile}"`,
    };
  }
  if (platform === 'darwin') {
    return {
      supported: false,
      requiresElevation: true,
      manual: `sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain "${caFile}"`,
    };
  }
  return {
    supported: false,
    requiresElevation: true,
    manual: `请手动将 "${caFile}" 导入当前系统的受信任根证书存储`,
  };
}

export interface SystemTrustCommandResult {
  status: number | null;
  error?: string;
}

export interface SystemTrustEnv {
  platform: NodeJS.Platform;
  elevated: boolean;
  pathExists: (path: string) => boolean;
  copyFile: (source: string, destination: string) => void;
  run: (command: string, args: string[]) => SystemTrustCommandResult;
}

export interface SystemTrustResult {
  installed: boolean;
  message: string;
  manual?: string;
}

const LINUX_DEBIAN_DIR = '/usr/local/share/ca-certificates';
const LINUX_DEBIAN_TARGET = `${LINUX_DEBIAN_DIR}/feedstock-connector-ca.crt`;
const LINUX_RHEL_DIR = '/etc/pki/ca-trust/source/anchors';
const LINUX_RHEL_TARGET = `${LINUX_RHEL_DIR}/feedstock-connector-ca.crt`;

function describeCommandFailure(result: SystemTrustCommandResult): string {
  if (result.error !== undefined && result.error.length > 0) return `命令无法执行（${result.error}）`;
  return `命令退出码 ${result.status ?? '未知'}`;
}

/**
 * Attempt to add the deployment CA to the OS trust store. A failure is reported explicitly
 * (with a manual command) and returns installed=false; callers must not claim success.
 */
export function installSystemTrust(caFile: string, env: SystemTrustEnv): SystemTrustResult {
  const plan = systemTrustPlan(env.platform, caFile);

  if (env.platform === 'win32') {
    // Current-user Root store normally does not require elevation; machine store would.
    const result = env.run('certutil', ['-user', '-addstore', 'Root', caFile]);
    if (result.error === undefined && result.status === 0) {
      return { installed: true, message: '部署 CA 已安装到当前用户受信任根证书存储（certutil -user）' };
    }
    return {
      installed: false,
      message: `安装到 Windows 受信任根证书存储失败（${describeCommandFailure(result)}）；未安装`,
      manual: plan.manual,
    };
  }

  if (env.platform !== 'linux') {
    return {
      installed: false,
      message: '当前平台不支持自动安装系统信任，未安装；请按提示手工导入 CA 证书',
      manual: plan.manual,
    };
  }

  if (!env.elevated) {
    return {
      installed: false,
      message: '安装到系统信任需要 root 权限（当前用户不是 root），未安装；可手工执行提示命令',
      manual: plan.manual,
    };
  }

  let target: string;
  let updateCommands: Array<[string, string[]]>;
  if (env.pathExists(LINUX_DEBIAN_DIR)) {
    target = LINUX_DEBIAN_TARGET;
    updateCommands = [['update-ca-certificates', []]];
  } else if (env.pathExists(LINUX_RHEL_DIR)) {
    target = LINUX_RHEL_TARGET;
    updateCommands = [['update-ca-trust', ['extract']]];
  } else {
    return {
      installed: false,
      message: '当前 Linux 发行版的系统信任目录不支持自动安装，未安装；请手动导入 CA 证书',
      manual: plan.manual,
    };
  }

  try {
    env.copyFile(caFile, target);
  } catch {
    return {
      installed: false,
      message: `复制 CA 到系统信任目录失败（${target}）；未安装`,
      manual: plan.manual,
    };
  }
  for (const [command, args] of updateCommands) {
    const result = env.run(command, args);
    if (result.error !== undefined || result.status !== 0) {
      return {
        installed: false,
        message: `更新系统信任库失败（${command}: ${describeCommandFailure(result)}）；未安装，CA 文件仍写入本地`,
        manual: plan.manual,
      };
    }
  }
  return { installed: true, message: '部署 CA 已安装到系统受信任根证书存储' };
}

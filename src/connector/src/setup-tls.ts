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
  publicFetchOrigin: string;
  connectorDomain: string;
  externalIp: string;
  listenHost: string;
  localApiUrl: string;
  extraSans?: string[];
}

function addSanEntry(
  required: Map<string, NormalizedHost>,
  value: string,
  field: string,
): void {
  const match = /^(dns|ip):(.+)$/.exec(value.trim());
  if (match === null) throw new TlsValidationError(`${field} 必须使用 dns:<主机名> 或 ip:<IP>`);
  const normalized = normalizeHost(match[2]);
  if (normalized === undefined || normalized.kind !== match[1]) {
    throw new TlsValidationError(`${field} 不是合法的 SAN 项`);
  }
  required.set(normalized.san, normalized);
}

/**
 * Derive the certificate SAN set. The primary external identity is the deterministic connector
 * domain plus the configured external IP; the chosen public fetch origin must be one of these
 * (or an explicit extra SAN), because clients validate the server certificate against that URL.
 */
export function deriveSubjectAltNames(input: SanDerivationInput): string[] {
  const publicHost = hostFromUrl(input.publicFetchOrigin, 'public_fetch_origin');
  const localApiHost = hostFromUrl(input.localApiUrl, 'local_api_url');
  const connectorHost = normalizeHost(input.connectorDomain);
  if (connectorHost === undefined || connectorHost.kind !== 'dns') {
    throw new TlsValidationError('连接器自动域名无效');
  }
  const externalHost = normalizeHost(input.externalIp);
  if (externalHost === undefined || externalHost.kind !== 'ip') {
    throw new TlsValidationError('external_ip 必须是 IPv4 或 IPv6 地址');
  }

  const required = new Map<string, NormalizedHost>();
  const add = (host: NormalizedHost): void => {
    required.set(host.san, host);
  };
  // Loopback is always reachable from the connector host and is required for local access.
  add({ kind: 'dns', value: 'localhost', san: 'dns:localhost' });
  add({ kind: 'ip', value: '127.0.0.1', san: 'ip:127.0.0.1' });
  add(connectorHost);
  add(externalHost);
  for (let i = 0; i < (input.extraSans ?? []).length; i += 1) {
    addSanEntry(required, (input.extraSans ?? [])[i], `extra_sans[${i}]`);
  }

  const rawListen = input.listenHost.trim();
  const listenHost = rawListen.replace(/^\[|\]$/g, '');
  if (rawListen.length > 0 && listenHost !== '0.0.0.0' && listenHost !== '::') {
    const normalizedListen = normalizeHost(rawListen);
    if (normalizedListen === undefined) {
      throw new TlsValidationError('listen_host 不是合法的主机名或 IP 地址');
    }
    add(normalizedListen);
  }

  if (!required.has(publicHost.san)) {
    throw new TlsValidationError(
      'public_fetch_origin 的主机不在证书 SAN 中：请使用自动连接器域名、external_ip，' +
        '或将该主机加入 extra_sans',
    );
  }
  if (isLoopbackHost(localApiHost)) {
    add(localApiHost);
  } else if (!required.has(localApiHost.san)) {
    throw new TlsValidationError(
      'local_api_url 的主机既不是 loopback，也不在证书 SAN 范围内；' +
        '请让 local_api_url 使用 127.0.0.1/localhost，或使用已包含的主机',
    );
  }

  if (required.size > 8) {
    throw new TlsValidationError('派生的证书 SAN 超过 8 项，请简化额外 SAN 或 listen_host');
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
// System trust store inspection / installation (best effort, never silently "succeeds").
// ---------------------------------------------------------------------------

export type LinuxDistro = 'debian' | 'alpine' | 'rhel' | 'suse' | 'arch' | 'unknown';

export interface SystemTrustTarget {
  platform: 'linux' | 'win32' | 'other';
  distro: LinuxDistro;
  label: string;
  supported: boolean;
  bundle?: string;
  anchorDir?: string;
  anchor?: string;
  updateCommand?: string[];
  /** Concrete certificate store/anchor path shown to the user. */
  store: string;
  /** Manual command shown when installation is skipped or fails. */
  manual: string;
}

export interface SystemTrustCommandResult {
  status: number | null;
  error?: string;
}

export interface SystemTrustEnv {
  platform: NodeJS.Platform;
  elevated: boolean;
  /** Test seam: prefix for /etc, /usr, ... paths (empty in production). */
  rootPrefix?: string;
  pathExists: (path: string) => boolean;
  readFile: (path: string) => Buffer;
  run: (command: string, args: string[], options?: { interactive?: boolean }) => SystemTrustCommandResult;
}

export interface SystemTrustInspection {
  status: 'trusted' | 'untrusted' | 'ca_missing' | 'unsupported';
  trusted: boolean;
  target: SystemTrustTarget;
  detail: string;
  store: string;
  manual: string;
}

export interface SystemTrustResult {
  installed: boolean;
  /** True when the CA was already trusted and nothing was written. */
  already?: boolean;
  message: string;
  manual?: string;
  store?: string;
}

export interface SystemTrustCaInput {
  /** Path of the CA file (used for manual commands and reading when caPem is absent). */
  caFile?: string;
  /** CA PEM already in memory (used before setup writes the CA file). */
  caPem?: string;
}

const LINUX_ANCHOR_NAME = 'feedstock-connector-ca.crt';
const LINUX_DISTRO_TABLE: Record<
  Exclude<LinuxDistro, 'unknown'>,
  { label: string; anchorDir: string; update: string[]; bundles: string[] }
> = {
  debian: {
    label: 'Debian/Ubuntu',
    anchorDir: '/usr/local/share/ca-certificates',
    update: ['update-ca-certificates'],
    bundles: ['/etc/ssl/certs/ca-certificates.crt'],
  },
  alpine: {
    label: 'Alpine',
    anchorDir: '/usr/local/share/ca-certificates',
    update: ['update-ca-certificates'],
    bundles: ['/etc/ssl/cert.pem', '/etc/ssl/certs/ca-certificates.crt'],
  },
  rhel: {
    label: 'RHEL/Fedora',
    anchorDir: '/etc/pki/ca-trust/source/anchors',
    update: ['update-ca-trust', 'extract'],
    bundles: ['/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem', '/etc/pki/tls/certs/ca-bundle.crt'],
  },
  suse: {
    label: 'SUSE',
    anchorDir: '/etc/pki/trust/anchors',
    update: ['update-ca-certificates'],
    bundles: ['/etc/ssl/ca-bundle.pem', '/var/lib/ca-certificates/ca-bundle.pem'],
  },
  arch: {
    label: 'Arch',
    anchorDir: '/etc/ca-certificates/trust-source/anchors',
    update: ['trust', 'extract-compat'],
    bundles: ['/etc/ca-certificates/extracted/tls-ca-bundle.pem', '/etc/ssl/certs/ca-certificates.crt'],
  },
};

export function systemTrustRootPrefix(env: Pick<SystemTrustEnv, 'rootPrefix'>): string {
  return (env.rootPrefix ?? '').replace(/\/+$/, '');
}

function readTextIfExists(path: string, env: SystemTrustEnv): string | undefined {
  try {
    if (!env.pathExists(path)) return undefined;
    return env.readFile(path).toString('utf8');
  } catch {
    return undefined;
  }
}

export function detectLinuxDistro(rootPrefix: string, env: SystemTrustEnv): LinuxDistro {
  const root = rootPrefix;
  const osRelease = readTextIfExists(`${root}/etc/os-release`, env) ?? '';
  const field = (name: string): string => {
    const match = new RegExp(`^${name}=(.+)$`, 'm').exec(osRelease);
    if (match === null) return '';
    return match[1].trim().replace(/^["']|["']$/g, '').trim();
  };
  const idLike = `${field('ID')} ${field('ID_LIKE')}`.toLowerCase();
  if (/debian|ubuntu|linuxmint|raspbian|kali|pop_os|pop!_os/.test(idLike)) return 'debian';
  if (/alpine/.test(idLike)) return 'alpine';
  if (/rhel|fedora|centos|rocky|almalinux|amzn|\bol\b/.test(idLike)) return 'rhel';
  if (/suse|sles|opensuse/.test(idLike)) return 'suse';
  if (/arch|manjaro|endeavouros/.test(idLike)) return 'arch';

  if (env.pathExists(`${root}/etc/alpine-release`)) return 'alpine';
  if (env.pathExists(`${root}/etc/debian_version`)) return 'debian';
  if (env.pathExists(`${root}/etc/redhat-release`)) return 'rhel';
  if (env.pathExists(`${root}/etc/arch-release`)) return 'arch';
  if (env.pathExists(`${root}/etc/SuSE-release`)) return 'suse';

  // Last resort: anchor directories under the (possibly prefixed) root.
  if (env.pathExists(`${root}/etc/ca-certificates/trust-source/anchors`)) return 'arch';
  if (env.pathExists(`${root}/etc/pki/trust/anchors`)) return 'suse';
  if (env.pathExists(`${root}/etc/pki/ca-trust/source/anchors`)) return 'rhel';
  if (env.pathExists(`${root}/usr/local/share/ca-certificates`)) return 'debian';
  return 'unknown';
}

/** Resolve the platform store/anchor target and the manual command for a CA file. */
export function detectSystemTrustTarget(
  env: Pick<SystemTrustEnv, 'platform' | 'elevated' | 'rootPrefix' | 'pathExists' | 'readFile'>,
  caFile: string,
): SystemTrustTarget {
  if (env.platform === 'win32') {
    const elevated = env.elevated;
    return {
      platform: 'win32',
      distro: 'unknown',
      label: 'Windows 证书存储',
      supported: true,
      store: elevated ? 'LocalMachine\\Root' : 'CurrentUser\\Root',
      manual: elevated ? `certutil -addstore Root "${caFile}"` : `certutil -user -addstore Root "${caFile}"`,
    };
  }
  if (env.platform === 'linux') {
    const root = systemTrustRootPrefix(env);
    const distro = detectLinuxDistro(root, {
      platform: env.platform,
      elevated: env.elevated,
      ...(env.rootPrefix !== undefined ? { rootPrefix: env.rootPrefix } : {}),
      pathExists: env.pathExists,
      readFile: env.readFile,
      run: () => ({ status: 0 }),
    });
    if (distro === 'unknown') {
      return {
        platform: 'linux',
        distro: 'unknown',
        label: '未知 Linux 发行版',
        supported: false,
        store: '',
        manual: '请手动将部署 CA 导入当前 Linux 发行版的系统受信任根证书存储（未识别发行版）',
      };
    }
    const spec = LINUX_DISTRO_TABLE[distro];
    let bundle: string | undefined;
    for (const candidate of spec.bundles) {
      if (env.pathExists(`${root}${candidate}`)) {
        bundle = `${root}${candidate}`;
        break;
      }
    }
    const anchor = `${root}${spec.anchorDir}/${LINUX_ANCHOR_NAME}`;
    return {
      platform: 'linux',
      distro,
      label: spec.label,
      supported: true,
      ...(bundle !== undefined ? { bundle } : {}),
      anchorDir: `${root}${spec.anchorDir}`,
      anchor,
      updateCommand: spec.update,
      store: anchor,
      manual: `sudo install -m 0644 "${caFile}" "${anchor}" && sudo ${spec.update.join(' ')}`,
    };
  }
  if (env.platform === 'darwin') {
    return {
      platform: 'other',
      distro: 'unknown',
      label: 'macOS',
      supported: false,
      store: '',
      manual: `sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain "${caFile}"`,
    };
  }
  return {
    platform: 'other',
    distro: 'unknown',
    label: '当前系统',
    supported: false,
    store: '',
    manual: `请手动将 "${caFile}" 导入当前系统的受信任根证书存储`,
  };
}

function caInputPem(input: SystemTrustCaInput, env: SystemTrustEnv): { pem?: string; missing: boolean } {
  if (input.caPem !== undefined && input.caPem.length > 0) return { pem: input.caPem, missing: false };
  if (input.caFile === undefined) return { missing: true };
  if (!env.pathExists(input.caFile)) return { missing: true };
  try {
    const text = env.readFile(input.caFile).toString('utf8');
    if (text.trim().length === 0) return { missing: true };
    return { pem: text, missing: false };
  } catch {
    return { missing: true };
  }
}

function firstCertificate(pem: string): X509Certificate | undefined {
  try {
    const blocks = parseCertificatePemBlocks(pem);
    return new X509Certificate(blocks[0]);
  } catch {
    return undefined;
  }
}

function certificateStillValid(cert: X509Certificate, now: Date): boolean {
  return certValidToDate(cert).getTime() > now.getTime() && certValidFromDate(cert).getTime() <= now.getTime() + CLOCK_SKEW_MS;
}

function bundleTrustsCa(caCert: X509Certificate, bundlePem: string, now: Date): boolean | undefined {
  // Parse the bundle's CERTIFICATE blocks; unrelated/malformed blocks are ignored like openssl does.
  const blockPattern = /-----BEGIN CERTIFICATE-----[\s\S]*?-----END CERTIFICATE-----/g;
  const matches = bundlePem.match(blockPattern);
  if (matches === null) return undefined;
  let sawValidCert = false;
  for (const block of matches) {
    let candidate: X509Certificate;
    try {
      candidate = new X509Certificate(block);
    } catch {
      continue;
    }
    sawValidCert = true;
    if (!certificateStillValid(candidate, now) || !certificateStillValid(caCert, now)) continue;
    if (candidate.raw.equals(caCert.raw)) return true;
    // Mirror `openssl verify -CAfile bundle <first-cert>`: the first CA cert may be signed by a
    // trust anchor present in the bundle.
    if (candidate.ca === true) {
      try {
        if (caCert.checkIssued(candidate) && caCert.verify(candidate.publicKey)) return true;
      } catch {
        /* not issued by this bundle cert */
      }
    }
  }
  return sawValidCert ? false : undefined;
}

function anchorMatchesCa(caCert: X509Certificate, anchorPath: string, env: SystemTrustEnv): boolean {
  if (!env.pathExists(anchorPath)) return false;
  try {
    const anchorCert = firstCertificate(env.readFile(anchorPath).toString('utf8'));
    return anchorCert !== undefined && anchorCert.raw.equals(caCert.raw);
  } catch {
    return false;
  }
}

function windowsThumbprint(cert: X509Certificate): string {
  return cert.fingerprint.replace(/:/g, '').toUpperCase();
}

function windowsStoreState(
  thumbprint: string,
  store: 'CurrentUser' | 'LocalMachine',
  env: SystemTrustEnv,
): 'found' | 'missing' | 'error' {
  if (!/^[0-9A-F]{40}$/.test(thumbprint)) return 'error';
  const script = `if (Get-ChildItem 'Cert:\\${store}\\Root' | Where-Object { $_.Thumbprint -eq '${thumbprint}' }) { exit 0 } else { exit 1 }`;
  const result = env.run('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', script]);
  if (result.error !== undefined) return 'error';
  if (result.status === 0) return 'found';
  if (result.status === 1) return 'missing';
  return 'error';
}

/**
 * Inspect whether the deployment CA is trusted by the OS store:
 *   Linux: openssl-equivalent check of the first CA certificate against the system CA bundle,
 *          falling back to the installed anchor file when the bundle is unavailable; unknown = untrusted.
 *   Windows: SHA-1 thumbprint in CurrentUser\Root or LocalMachine\Root.
 * Never mutates the system store or prints certificate material.
 */
export function inspectSystemTrust(input: SystemTrustCaInput | string, env: SystemTrustEnv): SystemTrustInspection {
  const caInput: SystemTrustCaInput = typeof input === 'string' ? { caFile: input } : input;
  const caFile = caInput.caFile ?? '';
  const target = detectSystemTrustTarget(env, caFile);
  const missing = (detail: string): SystemTrustInspection => ({
    status: 'ca_missing',
    trusted: false,
    target,
    detail,
    store: target.store,
    manual: target.manual,
  });
  const { pem, missing: isMissing } = caInputPem(caInput, env);
  if (isMissing || pem === undefined) return missing('CA 文件缺失或不可读');
  const caCert = firstCertificate(pem);
  if (caCert === undefined) return missing('CA 文件无效（未找到 CERTIFICATE 证书块）');

  const manualTarget = target.manual;
  if (target.platform === 'win32') {
    const thumbprint = windowsThumbprint(caCert);
    const current = windowsStoreState(thumbprint, 'CurrentUser', env);
    if (current === 'found') {
      return {
        status: 'trusted',
        trusted: true,
        target,
        detail: '部署 CA 已在当前用户受信任根证书存储中',
        store: 'CurrentUser\\Root',
        manual: manualTarget,
      };
    }
    const machine = windowsStoreState(thumbprint, 'LocalMachine', env);
    if (machine === 'found') {
      return {
        status: 'trusted',
        trusted: true,
        target,
        detail: '部署 CA 已在本机受信任根证书存储中',
        store: 'LocalMachine\\Root',
        manual: manualTarget,
      };
    }
    if (current === 'error' || machine === 'error') {
      return {
        status: 'untrusted',
        trusted: false,
        target,
        detail: '无法检查 Windows 受信任根证书存储（PowerShell 不可用或执行失败）',
        store: target.store,
        manual: manualTarget,
      };
    }
    return {
      status: 'untrusted',
      trusted: false,
      target,
      detail: '部署 CA 不在 CurrentUser\\Root 或 LocalMachine\\Root 中',
      store: target.store,
      manual: manualTarget,
    };
  }

  if (target.platform !== 'linux' || !target.supported) {
    return {
      status: 'unsupported',
      trusted: false,
      target,
      detail: `当前平台/发行版不支持自动检查系统信任（${target.label}）`,
      store: target.store,
      manual: manualTarget,
    };
  }

  const now = new Date();
  let bundlePem: string | undefined;
  if (target.bundle !== undefined && env.pathExists(target.bundle)) {
    try {
      bundlePem = env.readFile(target.bundle).toString('utf8');
    } catch {
      bundlePem = undefined;
    }
  }
  if (bundlePem !== undefined) {
    const verdict = bundleTrustsCa(caCert, bundlePem, now);
    if (verdict === true) {
      return {
        status: 'trusted',
        trusted: true,
        target,
        detail: 'CA 首张证书已在系统 CA bundle 中',
        store: target.store,
        manual: manualTarget,
      };
    }
    if (verdict === false) {
      return {
        status: 'untrusted',
        trusted: false,
        target,
        detail: 'CA 首张证书不在系统 CA bundle 中',
        store: target.store,
        manual: manualTarget,
      };
    }
  }
  // Fallback: the system bundle is missing/unreadable (or unparseable) — accept a matching anchor.
  if (target.anchor !== undefined && anchorMatchesCa(caCert, target.anchor, env)) {
    return {
      status: 'trusted',
      trusted: true,
      target,
      detail: '系统 CA bundle 不可用；已安装锚文件内容与 CA 首张证书一致',
      store: target.store,
      manual: manualTarget,
    };
  }
  return {
    status: 'untrusted',
    trusted: false,
    target,
    detail: '无法确认系统信任（缺少可读的系统 CA bundle，且未找到匹配的锚文件）',
    store: target.store,
    manual: manualTarget,
  };
}

function describeCommandFailure(result: SystemTrustCommandResult): string {
  if (result.error !== undefined && result.error.length > 0) return `命令无法执行（${result.error}）`;
  return `命令退出码 ${result.status ?? '未知'}`;
}

/**
 * Attempt to add the deployment CA to the OS trust store, then re-inspect and report honestly.
 * On failure installed=false with a manual command; callers must not claim success.
 * `allowPassword` allows an interactive `sudo` prompt (TTY); false uses `sudo -n` only.
 */
export function installSystemTrust(
  caFile: string,
  env: SystemTrustEnv,
  options: { allowPassword?: boolean } = {},
): SystemTrustResult {
  const allowPassword = options.allowPassword === true;
  const before = inspectSystemTrust({ caFile }, env);
  const target = before.target;
  const manual = before.manual;
  if (before.status === 'trusted') {
    return {
      installed: true,
      already: true,
      message: `部署 CA 已受系统信任（${before.store}），无需安装`,
      store: before.store,
    };
  }
  if (before.status === 'ca_missing') {
    return { installed: false, message: `CA 文件不可用：${before.detail}；未安装`, ...(manual ? { manual } : {}) };
  }
  if (before.status === 'unsupported' || !target.supported) {
    return {
      installed: false,
      message: `当前平台/发行版不支持自动安装系统信任（${target.label}），未安装；请按提示手工导入 CA 证书`,
      ...(manual ? { manual } : {}),
    };
  }

  if (target.platform === 'win32') {
    const args = env.elevated
      ? ['-addstore', 'Root', caFile]
      : ['-user', '-addstore', 'Root', caFile];
    const copy = env.run('certutil', args);
    if (copy.error !== undefined || copy.status !== 0) {
      return {
        installed: false,
        message: `安装到 Windows 受信任根证书存储失败（${describeCommandFailure(copy)}）；未安装`,
        ...(manual ? { manual } : {}),
        store: target.store,
      };
    }
    const after = inspectSystemTrust({ caFile }, env);
    if (after.status === 'trusted') {
      return {
        installed: true,
        message: `部署 CA 已安装到 Windows 受信任根证书存储（${after.store}）`,
        store: after.store,
      };
    }
    return {
      installed: false,
      message: '安装后复检未在 Windows 受信任根证书存储中找到该 CA；未安装',
      ...(manual ? { manual } : {}),
      store: target.store,
    };
  }

  // Linux
  const anchorDir = target.anchorDir;
  const anchor = target.anchor;
  const updateWords = target.updateCommand;
  if (anchorDir === undefined || anchor === undefined || updateWords === undefined || updateWords.length === 0) {
    return { installed: false, message: '系统信任目标不完整，未安装', ...(manual ? { manual } : {}) };
  }
  if (!env.pathExists(anchorDir)) {
    return {
      installed: false,
      message: `系统信任锚目录不存在：${anchorDir}；未安装`,
      ...(manual ? { manual } : {}),
    };
  }
  const interactive = !env.elevated && allowPassword;
  const sudoPrefix = env.elevated ? [] : allowPassword ? ['sudo'] : ['sudo', '-n'];
  const result = runPrivileged(env, sudoPrefix, ['install', '-m', '0644', '--', caFile, anchor], interactive);
  if (result.error !== undefined || result.status !== 0) {
    const detail = describeCommandFailure(result);
    const message =
      !env.elevated && !allowPassword
        ? `需要 root 或免密 sudo 权限（${detail}）；未安装，请执行提示命令或使用 root/sudo 重试`
        : `复制 CA 到系统信任锚文件失败（${detail}）；未安装`;
    return { installed: false, message, ...(manual ? { manual } : {}), store: target.store };
  }
  const updateResult = runPrivileged(env, sudoPrefix, updateWords, interactive);
  if (updateResult.error !== undefined || updateResult.status !== 0) {
    return {
      installed: false,
      message: `更新系统信任库失败（${updateWords.join(' ')}: ${describeCommandFailure(updateResult)}）；未安装，锚文件已写入 ${anchor}`,
      ...(manual ? { manual } : {}),
      store: target.store,
    };
  }
  const after = inspectSystemTrust({ caFile }, env);
  if (after.status === 'trusted') {
    return {
      installed: true,
      message: `部署 CA 已安装到系统受信任根证书存储（${after.store}）`,
      store: after.store,
    };
  }
  return {
    installed: false,
    message: '安装后复检仍未在系统信任中找到该 CA；未安装',
    ...(manual ? { manual } : {}),
    store: target.store,
  };
}

function runPrivileged(
  env: SystemTrustEnv,
  prefix: string[],
  commandArgs: string[],
  interactive: boolean,
): SystemTrustCommandResult {
  const [command, ...rest] = commandArgs;
  if (prefix.length === 0) return env.run(command as string, rest, { interactive });
  return env.run(prefix[0] as string, [...prefix.slice(1), command as string, ...rest], { interactive });
}

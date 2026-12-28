// Local fake HTTPS center for `setup` tests. Implements the user-facing center endpoints
// used by setup (login/password/me/PATs/connectors/certificate issuance/CA download) plus
// the connector heartbeat/ingest endpoints so generated configs can be started for real.
// Certificate signing uses openssl with a temporary CA; no real credentials are involved.

import https from 'node:https';
import type { IncomingHttpHeaders, IncomingMessage, ServerResponse } from 'node:http';
import { execFileSync } from 'node:child_process';
import { createHash, createPublicKey, generateKeyPairSync, randomBytes, randomUUID, X509Certificate } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';
import { isIP } from 'node:net';
import { join } from 'node:path';
import type { TestCerts } from './certs';
import { makeTempDir, removeDir } from './tmp';

const UUID_PATTERN = /^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/;
const PASSWORD_PATTERN = /^(?=.*[A-Za-z])(?=.*[0-9])[\x20-\x7E]{8,}$/;
const PUBLIC_KEY_PATTERN = /^-----BEGIN PUBLIC KEY-----\n[A-Za-z0-9+/=\n]+-----END PUBLIC KEY-----\n?$/;

function sha256Hex(data: Buffer | string): string {
  return createHash('sha256').update(data).digest('hex');
}

function fingerprintOfPem(pem: string): string {
  const match = /-----BEGIN CERTIFICATE-----[\s\S]*?-----END CERTIFICATE-----/.exec(pem);
  if (!match) throw new Error('fake center: no certificate in PEM');
  return sha256Hex(new X509Certificate(match[0]).raw);
}

function headerString(headers: IncomingHttpHeaders, name: string): string | undefined {
  const value = headers[name.toLowerCase()];
  if (Array.isArray(value)) return value[0];
  return value;
}

function publicProblem(status: number, code: string, detail?: string, errors?: Array<Record<string, unknown>>): Record<string, unknown> {
  const title = code
    .split('.')
    .pop()!
    .replace(/_/g, ' ')
    .replace(/^./, (c) => c.toUpperCase());
  const body: Record<string, unknown> = {
    type: `urn:feedstock:error:${code}`,
    title,
    status,
    instance: 'req_fake_setup_center',
    code,
    request_id: 'req_fake_setup_center',
  };
  if (detail !== undefined) body.detail = detail;
  if (errors !== undefined) body.errors = errors;
  return body;
}

export interface FakeSetupUserInput {
  username: string;
  password: string;
  display_name?: string;
  is_admin?: boolean;
  password_change_required?: boolean;
}

export interface FakeSetupUser {
  user_id: string;
  username: string;
  display_name: string;
  enabled: boolean;
  is_admin: boolean;
  created_at: string;
  password: string;
  password_change_required: boolean;
}

export interface FakeSetupConnector {
  connector_id: string;
  owner: { user_id: string; display_name: string };
  online: boolean;
  created_at: string;
  credential: string;
  fetch_url?: string;
  software_version?: string;
}

export type IssueFault =
  | { kind: 'unavailable' }
  | { kind: 'san_not_allowed'; errors?: Array<{ field: string; message: string; code: string }> }
  | { kind: 'internal' }
  | { kind: 'wrong_fingerprint' }
  | { kind: 'wrong_expires_at' }
  | { kind: 'wrong_ca' }
  | { kind: 'wrong_key' }
  | { kind: 'missing_san' }
  | { kind: 'bad_chain' }
  | { kind: 'malformed' };

export type CaFault =
  | { kind: 'unavailable' }
  | { kind: 'header_mismatch' }
  | { kind: 'header_missing' }
  | { kind: 'not_pem' };

export interface FakeSetupCenterOptions {
  certs: TestCerts;
  users?: FakeSetupUserInput[];
  allowedDomains?: string[];
  allowedCidrs?: string[];
  issueFault?: IssueFault | null;
  caFault?: CaFault | null;
  issueTtlDays?: number;
  centerIdentityHosts?: string[];
}

export interface RecordedSetupRequest {
  method: string;
  path: string;
  pathname: string;
  headers: IncomingHttpHeaders;
  bodyText: string;
  json: any;
}

export interface FakeSetupPat {
  pat_id: string;
  name: string;
  token: string;
  user_id: string;
  created_at: string;
  expires_at: string;
}

const DEFAULT_USERS: FakeSetupUserInput[] = [
  { username: 'alice', password: 'AlicePassw0rd!', display_name: 'Alice' },
  { username: 'bob', password: 'BobPassw0rd!', display_name: 'Bob' },
  { username: 'admin', password: 'AdminPassw0rd!', display_name: 'Administrator', is_admin: true },
];

function normalizeSanEntry(raw: string): string | undefined {
  if (raw.startsWith('dns:')) {
    const name = raw.slice(4);
    if (!/^(?=.{1,253}$)(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$/.test(name)) return undefined;
    return `dns:${name}`;
  }
  if (raw.startsWith('ip:')) {
    const value = raw.slice(3);
    if (isIP(value) === 0) return undefined;
    if (value.includes('%')) return undefined;
    if (isIP(value) === 6) {
      const canonical = new URL(`https://[${value}]/`).hostname.replace(/^\[|\]$/g, '').toLowerCase();
      return `ip:${canonical}`;
    }
    return `ip:${value}`;
  }
  return undefined;
}

function ipv4InCidr(ip: string, cidr: string): boolean {
  const [network, prefixRaw] = cidr.split('/');
  const prefix = Number(prefixRaw);
  const toInt = (value: string): number =>
    value.split('.').reduce((acc, part) => (acc << 8) + Number(part), 0) >>> 0;
  const mask = prefix === 0 ? 0 : (0xffffffff << (32 - prefix)) >>> 0;
  return (toInt(ip) & mask) === (toInt(network) & mask);
}

export class FakeSetupCenter {
  readonly certs: TestCerts;
  readonly users = new Map<string, FakeSetupUser>();
  readonly sessions = new Map<string, { user_id: string }>();
  readonly pats = new Map<string, FakeSetupPat>();
  readonly connectors = new Map<string, FakeSetupConnector>();
  readonly requests: RecordedSetupRequest[] = [];
  readonly heartbeats: any[] = [];
  readonly ingests: any[] = [];
  readonly passwordChanges: Array<{ username: string; new_password: string }> = [];
  issueFault: IssueFault | null;
  caFault: CaFault | null;
  allowedDomains: string[];
  allowedCidrs: string[];
  centerIdentityHosts: Set<string>;
  server?: https.Server;
  port = 0;
  url = '';
  readonly workDir: string;
  private readonly serverCert: Buffer;
  private readonly serverKey: Buffer;
  private readonly caCertPem: string;
  private alternateCa?: { certPath: string; keyPath: string; pem: string };
  private serialCounter = 1;
  private readonly issueTtlDays: number;
  private readonly centerIdentity: Set<string>;

  constructor(options: FakeSetupCenterOptions) {
    this.certs = options.certs;
    this.issueFault = options.issueFault ?? null;
    this.caFault = options.caFault ?? null;
    this.allowedDomains = [...(options.allowedDomains ?? []), 'feedstock-connector.internal'];
    this.allowedCidrs = options.allowedCidrs ?? [];
    this.issueTtlDays = options.issueTtlDays ?? 30;
    this.serverCert = readFileSync(options.certs.centerCert);
    this.serverKey = readFileSync(options.certs.centerKey);
    this.caCertPem = readFileSync(options.certs.caCert, 'utf8');
    this.workDir = makeTempDir('fake-setup-center-');
    for (const user of options.users ?? DEFAULT_USERS) this.addUser(user);
    this.centerIdentity = this.computeCenterIdentity(options.centerIdentityHosts ?? []);
  }

  private computeCenterIdentity(extra: string[]): Set<string> {
    const identity = new Set<string>();
    for (const host of extra) {
      let normalized = normalizeSanEntry(host);
      if (normalized === undefined && isIP(host) !== 0) normalized = normalizeSanEntry(`ip:${host}`);
      if (normalized === undefined && !host.includes(':')) normalized = normalizeSanEntry(`dns:${host.toLowerCase()}`);
      if (normalized !== undefined) identity.add(normalized);
    }
    const cert = new X509Certificate(this.serverCert);
    const raw = cert.subjectAltName ?? '';
    for (const entry of raw.split(/,\s*/)) {
      let normalized: string | undefined;
      if (entry.startsWith('DNS:')) normalized = normalizeSanEntry(`dns:${entry.slice(4)}`);
      else if (entry.startsWith('IP Address:')) normalized = normalizeSanEntry(`ip:${entry.slice('IP Address:'.length)}`);
      if (normalized === undefined) continue;
      if (this.isLoopbackSan(normalized)) continue;
      identity.add(normalized);
    }
    return identity;
  }

  addUser(input: FakeSetupUserInput): FakeSetupUser {
    const user: FakeSetupUser = {
      user_id: randomUUID(),
      username: input.username,
      display_name: input.display_name ?? input.username,
      enabled: true,
      is_admin: input.is_admin ?? false,
      created_at: new Date().toISOString(),
      password: input.password,
      password_change_required: input.password_change_required ?? false,
    };
    this.users.set(user.username, user);
    return user;
  }

  userByUsername(username: string): FakeSetupUser | undefined {
    return this.users.get(username);
  }

  mintPat(username: string, name = 'test-pat'): string {
    const user = this.users.get(username);
    if (!user) throw new Error(`fake center: unknown user ${username}`);
    const token = `fspat_${randomBytes(18).toString('hex')}`;
    const now = new Date();
    this.pats.set(token, {
      pat_id: randomUUID(),
      name,
      token,
      user_id: user.user_id,
      created_at: now.toISOString(),
      expires_at: new Date(now.getTime() + 30 * 24 * 3600 * 1000).toISOString(),
    });
    return token;
  }

  mintConnector(ownerUsername: string, credential?: string): FakeSetupConnector {
    const owner = this.users.get(ownerUsername);
    if (!owner) throw new Error(`fake center: unknown user ${ownerUsername}`);
    const connector: FakeSetupConnector = {
      connector_id: randomUUID(),
      owner: { user_id: owner.user_id, display_name: owner.display_name },
      online: false,
      created_at: new Date().toISOString(),
      credential: credential ?? `fsc_${randomBytes(16).toString('hex')}`,
    };
    this.connectors.set(connector.connector_id, connector);
    return connector;
  }

  patsForUser(userId: string): FakeSetupPat[] {
    return [...this.pats.values()].filter((pat) => pat.user_id === userId);
  }

  requestsFor(pathname: string): RecordedSetupRequest[] {
    return this.requests.filter((request) => request.pathname === pathname);
  }

  async start(port = 0): Promise<void> {
    if (this.server) return;
    const server = https.createServer({ cert: this.serverCert, key: this.serverKey }, (req, res) => {
      void this.handle(req, res);
    });
    this.server = server;
    await new Promise<void>((resolvePromise, reject) => {
      server.once('error', reject);
      server.listen(port, '127.0.0.1', () => {
        server.removeListener('error', reject);
        resolvePromise();
      });
    });
    const address = server.address();
    if (address && typeof address === 'object') this.port = address.port;
    this.url = `https://127.0.0.1:${this.port}`;
    server.on('error', () => undefined);
  }

  async stop(): Promise<void> {
    const server = this.server;
    this.server = undefined;
    if (server) {
      await new Promise<void>((resolvePromise) => {
        server.close(() => resolvePromise());
        server.closeAllConnections?.();
      });
    }
    removeDir(this.workDir);
  }

  // -------------------------------------------------------------------------
  // Certificate helpers (openssl; tests only)
  // -------------------------------------------------------------------------

  private openssl(args: string[]): void {
    execFileSync('openssl', args, { stdio: ['ignore', 'ignore', 'pipe'] });
  }

  private ensureAlternateCa(): { certPath: string; keyPath: string; pem: string } {
    if (this.alternateCa) return this.alternateCa;
    const certPath = join(this.workDir, 'alternate-ca.crt');
    const keyPath = join(this.workDir, 'alternate-ca.key');
    this.openssl([
      'req', '-x509', '-newkey', 'rsa:2048', '-nodes',
      '-keyout', keyPath, '-out', certPath, '-days', '2', '-sha256',
      '-subj', '/CN=fake-alternate-ca',
    ]);
    this.alternateCa = { certPath, keyPath, pem: readFileSync(certPath, 'utf8') };
    return this.alternateCa;
  }

  private signLeaf(options: {
    publicKeyPem: string;
    sans: string[];
    caCertPath?: string;
    caKeyPath?: string;
    days?: number;
  }): { pem: string; fingerprint: string; expiresAt: string } {
    const dummyKey = join(this.workDir, 'dummy.key');
    const dummyCsr = join(this.workDir, 'dummy.csr');
    if (!this.exists(dummyCsr)) {
      this.openssl(['req', '-newkey', 'rsa:2048', '-nodes', '-keyout', dummyKey, '-out', dummyCsr, '-subj', '/CN=dummy']);
    }
    const serial = ++this.serialCounter;
    const serialHex = `0x${randomBytes(8).toString('hex')}${serial.toString(16)}`;
    const publicKeyPath = join(this.workDir, `leaf-pub-${serial}.pem`);
    const extPath = join(this.workDir, `leaf-ext-${serial}.cnf`);
    const outPath = join(this.workDir, `leaf-${serial}.crt`);
    writeFileSync(publicKeyPath, options.publicKeyPem, { mode: 0o600 });
    const sanLine = options.sans
      .map((san) => (san.startsWith('dns:') ? `DNS:${san.slice(4)}` : san.startsWith('ip:') ? `IP:${san.slice(3)}` : san))
      .join(',');
    writeFileSync(
      extPath,
      [
        'basicConstraints=CA:FALSE',
        'keyUsage=digitalSignature,keyEncipherment',
        'extendedKeyUsage=serverAuth',
        `subjectAltName=${sanLine}`,
        '',
      ].join('\n'),
    );
    this.openssl([
      'x509', '-req', '-in', dummyCsr,
      '-force_pubkey', publicKeyPath,
      '-CA', options.caCertPath ?? this.certs.caCert,
      '-CAkey', options.caKeyPath ?? this.certs.caKey,
      '-set_serial', serialHex,
      '-out', outPath, '-days', String(options.days ?? this.issueTtlDays), '-sha256',
      '-extfile', extPath,
    ]);
    const pem = readFileSync(outPath, 'utf8');
    const cert = new X509Certificate(pem);
    return {
      pem,
      fingerprint: sha256Hex(cert.raw),
      expiresAt: cert.validToDate.toISOString(),
    };
  }

  private exists(path: string): boolean {
    try {
      readFileSync(path);
      return true;
    } catch {
      return false;
    }
  }

  // -------------------------------------------------------------------------
  // HTTP handling
  // -------------------------------------------------------------------------

  private async handle(req: IncomingMessage, res: ServerResponse): Promise<void> {
    try {
      const chunks: Buffer[] = [];
      let size = 0;
      for await (const chunk of req) {
        const buf = chunk as Buffer;
        size += buf.length;
        if (size > 2 * 1024 * 1024) {
          this.sendProblem(res, 422, 'validation.failed', 'request body too large');
          return;
        }
        chunks.push(buf);
      }
      const bodyText = Buffer.concat(chunks).toString('utf8');
      let json: any;
      try {
        json = bodyText.length > 0 ? JSON.parse(bodyText) : undefined;
      } catch {
        json = undefined;
      }
      const url = new URL(req.url ?? '/', 'https://center.local');
      const record: RecordedSetupRequest = {
        method: req.method ?? 'GET',
        path: req.url ?? '/',
        pathname: url.pathname,
        headers: req.headers,
        bodyText,
        json,
      };
      this.requests.push(record);
      const pathname = url.pathname;

      if (req.method === 'GET') {
        if (pathname === '/api/v1/health') {
          this.sendJson(res, 200, { status: 'ok' });
          return;
        }
        if (pathname === '/api/v1/ca') {
          this.handleCa(res);
          return;
        }
        this.sendProblem(res, 404, 'resource.not_found');
        return;
      }
      if (req.method !== 'POST') {
        this.sendProblem(res, 404, 'resource.not_found');
        return;
      }
      switch (pathname) {
        case '/api/v1/auth/login':
          this.handleLogin(res, json);
          return;
        case '/api/v1/auth/password':
          this.handlePasswordChange(req, res, json);
          return;
        case '/api/v1/auth/me':
          this.handleMe(req, res);
          return;
        case '/api/v1/pats/create':
          this.handlePatCreate(req, res, json);
          return;
        case '/api/v1/connectors/create':
          this.handleConnectorCreate(req, res);
          return;
        case '/api/v1/connectors/detail':
          this.handleConnectorDetail(req, res, url);
          return;
        case '/api/v1/connectors/certificate/issue':
          this.handleCertificateIssue(req, res, url, json);
          return;
        case '/api/v1/connector/heartbeat':
          this.handleHeartbeat(req, res, json);
          return;
        case '/api/v1/connector/ingest':
          this.handleIngest(req, res, json);
          return;
        default:
          this.sendProblem(res, 404, 'resource.not_found');
      }
    } catch {
      if (!res.headersSent) this.sendProblem(res, 500, 'internal.error');
      else res.destroy();
    }
  }

  private sendJson(res: ServerResponse, status: number, body: unknown, headers: Record<string, string | string[]> = {}): void {
    if (res.destroyed || res.writableEnded) return;
    const text = JSON.stringify(body);
    res.writeHead(status, {
      'Content-Type': 'application/json',
      'Content-Length': String(Buffer.byteLength(text)),
      ...headers,
    });
    res.end(text);
  }

  private sendNoContent(res: ServerResponse, headers: Record<string, string | string[]> = {}): void {
    if (res.destroyed || res.writableEnded) return;
    res.writeHead(204, headers);
    res.end();
  }

  private sendProblem(
    res: ServerResponse,
    status: number,
    code: string,
    detail?: string,
    errors?: Array<Record<string, unknown>>,
  ): void {
    this.sendJson(res, status, publicProblem(status, code, detail, errors), { 'Content-Type': 'application/problem+json' });
  }

  private handleCa(res: ServerResponse): void {
    if (this.caFault?.kind === 'unavailable') {
      this.sendProblem(res, 503, 'connector.certificate_unavailable', 'deployment CA is not configured');
      return;
    }
    const fingerprint = fingerprintOfPem(this.caCertPem);
    const headers: Record<string, string> = {
      'Content-Type': 'application/pem-certificate-chain',
      'Cache-Control': 'no-store',
    };
    if (this.caFault?.kind !== 'header_missing') {
      headers['X-Feedstock-CA-SHA256'] = this.caFault?.kind === 'header_mismatch' ? 'f'.repeat(64) : fingerprint;
    }
    const body = this.caFault?.kind === 'not_pem' ? 'this is not a certificate chain\n' : this.caCertPem;
    res.writeHead(200, {
      ...headers,
      'Content-Length': String(Buffer.byteLength(body)),
    });
    res.end(body);
  }

  private publicUser(user: FakeSetupUser): Record<string, unknown> {
    return {
      user_id: user.user_id,
      username: user.username,
      display_name: user.display_name,
      enabled: user.enabled,
      is_admin: user.is_admin,
      created_at: user.created_at,
    };
  }

  private publicConnector(connector: FakeSetupConnector): Record<string, unknown> {
    return {
      connector_id: connector.connector_id,
      owner: connector.owner,
      online: connector.online,
      created_at: connector.created_at,
      ...(connector.fetch_url !== undefined ? { fetch_url: connector.fetch_url } : {}),
      ...(connector.software_version !== undefined ? { software_version: connector.software_version } : {}),
    };
  }

  private publicPat(pat: FakeSetupPat): Record<string, unknown> {
    return {
      pat_id: pat.pat_id,
      name: pat.name,
      created_at: pat.created_at,
      expires_at: pat.expires_at,
    };
  }

  private parseCookies(req: IncomingMessage): Map<string, string> {
    const cookies = new Map<string, string>();
    const raw = headerString(req.headers, 'cookie') ?? '';
    for (const part of raw.split(';')) {
      const index = part.indexOf('=');
      if (index <= 0) continue;
      cookies.set(part.slice(0, index).trim(), part.slice(index + 1).trim());
    }
    return cookies;
  }

  private authenticate(
    req: IncomingMessage,
    options: { allowPasswordChange?: boolean } = {},
  ): { user: FakeSetupUser } | { error: { status: number; code: string } } {
    const authz = req.headers.authorization;
    let user: FakeSetupUser | undefined;
    if (authz !== undefined && authz !== '') {
      const match = /^Bearer\s+(\S+)$/.exec(authz);
      const token = match?.[1];
      const pat = token !== undefined ? this.pats.get(token) : undefined;
      if (!pat) return { error: { status: 401, code: 'auth.token_invalid' } };
      user = [...this.users.values()].find((candidate) => candidate.user_id === pat.user_id);
      if (!user) return { error: { status: 401, code: 'auth.token_invalid' } };
    } else {
      const sessionToken = this.parseCookies(req).get('feedstock_session');
      const session = sessionToken !== undefined ? this.sessions.get(sessionToken) : undefined;
      if (!session) return { error: { status: 401, code: 'auth.login_required' } };
      user = [...this.users.values()].find((candidate) => candidate.user_id === session.user_id);
      if (!user) return { error: { status: 401, code: 'auth.login_required' } };
    }
    if (!user.enabled) return { error: { status: 403, code: 'auth.account_disabled' } };
    if (user.password_change_required && !options.allowPasswordChange) {
      return { error: { status: 403, code: 'auth.password_change_required' } };
    }
    return { user };
  }

  private handleLogin(res: ServerResponse, json: any): void {
    if (typeof json !== 'object' || json === null || typeof json.username !== 'string' || typeof json.password !== 'string') {
      this.sendProblem(res, 422, 'validation.failed', 'invalid login request');
      return;
    }
    const user = this.users.get(json.username);
    if (!user || user.password !== json.password) {
      this.sendProblem(res, 401, 'auth.invalid_credentials', 'invalid username or password');
      return;
    }
    if (!user.enabled) {
      this.sendProblem(res, 403, 'auth.account_disabled');
      return;
    }
    const sessionToken = randomBytes(24).toString('hex');
    this.sessions.set(sessionToken, { user_id: user.user_id });
    this.sendJson(
      res,
      200,
      { password_change_required: user.password_change_required, user: this.publicUser(user) },
      { 'Set-Cookie': `feedstock_session=${sessionToken}; Path=/api/v1; HttpOnly; SameSite=Strict` },
    );
  }

  private handlePasswordChange(req: IncomingMessage, res: ServerResponse, json: any): void {
    const auth = this.authenticate(req, { allowPasswordChange: true });
    if ('error' in auth) {
      this.sendProblem(res, auth.error.status, auth.error.code);
      return;
    }
    if (
      typeof json !== 'object' ||
      json === null ||
      typeof json.current_password !== 'string' ||
      typeof json.new_password !== 'string'
    ) {
      this.sendProblem(res, 422, 'validation.failed', 'invalid password change request');
      return;
    }
    if (auth.user.password !== json.current_password) {
      this.sendProblem(res, 401, 'auth.invalid_credentials', 'current password is invalid');
      return;
    }
    if (!PASSWORD_PATTERN.test(json.new_password)) {
      this.sendProblem(res, 422, 'validation.failed', 'new password does not meet the policy', [
        { field: 'new_password', message: 'must be at least 8 ASCII characters with letters and digits' },
      ]);
      return;
    }
    auth.user.password = json.new_password;
    auth.user.password_change_required = false;
    this.passwordChanges.push({ username: auth.user.username, new_password: json.new_password });
    // Changing the password revokes all login sessions; a new login is required.
    this.sessions.clear();
    this.sendNoContent(res, {
      'Set-Cookie': [
        'feedstock_session=; Path=/api/v1; HttpOnly; Max-Age=0',
        'feedstock_refresh=; Path=/api/v1; HttpOnly; Max-Age=0',
      ],
    });
  }

  private handleMe(req: IncomingMessage, res: ServerResponse): void {
    const auth = this.authenticate(req, { allowPasswordChange: true });
    if ('error' in auth) {
      this.sendProblem(res, auth.error.status, auth.error.code);
      return;
    }
    this.sendJson(res, 200, this.publicUser(auth.user));
  }

  private handlePatCreate(req: IncomingMessage, res: ServerResponse, json: any): void {
    const auth = this.authenticate(req);
    if ('error' in auth) {
      this.sendProblem(res, auth.error.status, auth.error.code);
      return;
    }
    if (typeof json !== 'object' || json === null || typeof json.name !== 'string') {
      this.sendProblem(res, 422, 'validation.failed', 'PAT name is required');
      return;
    }
    if (json.name.length < 1 || json.name.length > 64) {
      this.sendProblem(res, 422, 'validation.failed', 'PAT name must be 1..64 characters', [
        { field: 'name', message: 'must be at most 64 characters' },
      ]);
      return;
    }
    const token = `fspat_${randomBytes(18).toString('hex')}`;
    const now = new Date();
    const pat: FakeSetupPat = {
      pat_id: randomUUID(),
      name: json.name,
      token,
      user_id: auth.user.user_id,
      created_at: now.toISOString(),
      expires_at: new Date(now.getTime() + 30 * 24 * 3600 * 1000).toISOString(),
    };
    this.pats.set(token, pat);
    this.sendJson(res, 201, { pat: this.publicPat(pat), token });
  }

  private handleConnectorCreate(req: IncomingMessage, res: ServerResponse): void {
    const auth = this.authenticate(req);
    if ('error' in auth) {
      this.sendProblem(res, auth.error.status, auth.error.code);
      return;
    }
    const connector: FakeSetupConnector = {
      connector_id: randomUUID(),
      owner: { user_id: auth.user.user_id, display_name: auth.user.display_name },
      online: false,
      created_at: new Date().toISOString(),
      credential: `fsc_${randomBytes(16).toString('hex')}`,
    };
    this.connectors.set(connector.connector_id, connector);
    this.sendJson(res, 201, { connector: this.publicConnector(connector), credential: connector.credential });
  }

  private handleConnectorDetail(req: IncomingMessage, res: ServerResponse, url: URL): void {
    const auth = this.authenticate(req);
    if ('error' in auth) {
      this.sendProblem(res, auth.error.status, auth.error.code);
      return;
    }
    const connectorId = url.searchParams.get('connector_id') ?? '';
    if (!UUID_PATTERN.test(connectorId)) {
      this.sendProblem(res, 422, 'validation.failed', 'connector_id must be a UUID', [
        { field: 'connector_id', message: 'must be a UUID' },
      ]);
      return;
    }
    const connector = this.connectors.get(connectorId);
    const isOwner = connector !== undefined && connector.owner.user_id === auth.user.user_id;
    if (!connector || (!isOwner && !auth.user.is_admin)) {
      this.sendProblem(res, 404, 'resource.not_found');
      return;
    }
    this.sendJson(res, 200, this.publicConnector(connector));
  }

  private isLoopbackSan(san: string): boolean {
    if (san.startsWith('dns:')) {
      const name = san.slice(4);
      return name === 'localhost' || name.endsWith('.localhost');
    }
    const value = san.slice(3);
    if (value === '::1') return true;
    if (isIP(value) === 4) {
      const first = Number(value.split('.')[0]);
      return first === 127;
    }
    return false;
  }

  private isReservedSan(san: string): boolean {
    if (san.startsWith('dns:')) {
      const name = san.slice(4);
      return new Set([
        'center',
        'feedstock-center',
        'feedstock',
        'db',
        'embedding',
        'postgres',
        'host.docker.internal',
        'gateway.docker.internal',
        'metadata',
        'metadata.google.internal',
      ]).has(name);
    }
    const value = san.slice(3);
    if (isIP(value) === 4) {
      for (const cidr of ['0.0.0.0/8', '169.254.0.0/16', '224.0.0.0/4', '240.0.0.0/4']) {
        if (ipv4InCidr(value, cidr)) return true;
      }
      return false;
    }
    if (value === '::') return true;
    const firstGroup = value.split(':')[0];
    if (firstGroup.length > 0) {
      const prefix = parseInt(firstGroup, 16);
      if ((prefix & 0xffc0) === 0xfe80) return true; // fe80::/10
      if ((prefix & 0xff00) === 0xff00) return true; // ff00::/8
    }
    return false;
  }

  private sanAllowed(
    san: string,
    sourceIp: string,
  ): { allowed: boolean; code?: 'center_identity' | 'reserved_name' | 'not_allowed' } {
    if (this.isReservedSan(san)) return { allowed: false, code: 'reserved_name' };
    if (this.isLoopbackSan(san)) return { allowed: true };
    if (this.centerIdentity.has(san)) return { allowed: false, code: 'center_identity' };
    if (san.startsWith('ip:') && sourceIp.length > 0 && san === `ip:${sourceIp}`) return { allowed: true };
    if (san.startsWith('dns:')) {
      const name = san.slice(4);
      for (const domain of this.allowedDomains) {
        if (name === domain || name.endsWith(`.${domain}`)) return { allowed: true };
      }
    }
    if (san.startsWith('ip:') && isIP(san.slice(3)) === 4) {
      for (const cidr of this.allowedCidrs) {
        if (ipv4InCidr(san.slice(3), cidr)) return { allowed: true };
      }
    }
    return { allowed: false, code: 'not_allowed' };
  }

  private validatePublicKey(publicKeyPem: string): boolean {
    if (typeof publicKeyPem !== 'string' || publicKeyPem.length < 100 || publicKeyPem.length > 8192) return false;
    if (!PUBLIC_KEY_PATTERN.test(publicKeyPem)) return false;
    try {
      const key = createPublicKey(publicKeyPem);
      if (key.asymmetricKeyType === 'rsa') {
        const bits = key.asymmetricKeyDetails?.modulusLength ?? 0;
        return bits === 2048 || bits === 3072 || bits === 4096;
      }
      if (key.asymmetricKeyType === 'ec') {
        const curve = key.asymmetricKeyDetails?.namedCurve ?? '';
        return curve === 'prime256v1' || curve === 'secp384r1';
      }
      return false;
    } catch {
      return false;
    }
  }

  private handleCertificateIssue(req: IncomingMessage, res: ServerResponse, url: URL, json: any): void {
    const auth = this.authenticate(req);
    if ('error' in auth) {
      this.sendProblem(res, auth.error.status, auth.error.code);
      return;
    }
    const connectorId = url.searchParams.get('connector_id') ?? '';
    if (!UUID_PATTERN.test(connectorId)) {
      this.sendProblem(res, 422, 'validation.failed', 'connector_id must be a UUID', [
        { field: 'connector_id', message: 'must be a UUID' },
      ]);
      return;
    }
    const connector = this.connectors.get(connectorId);
    const isOwner = connector !== undefined && connector.owner.user_id === auth.user.user_id;
    if (!connector || (!isOwner && !auth.user.is_admin)) {
      this.sendProblem(res, 404, 'resource.not_found');
      return;
    }
    if (this.issueFault?.kind === 'unavailable') {
      this.sendProblem(res, 503, 'connector.certificate_unavailable', 'certificate issuance is not enabled');
      return;
    }
    if (this.issueFault?.kind === 'internal') {
      this.sendProblem(res, 500, 'internal.error');
      return;
    }
    if (typeof json !== 'object' || json === null || Array.isArray(json)) {
      this.sendProblem(res, 422, 'validation.failed', 'request body must be a JSON object');
      return;
    }
    if (json.schema_version !== '1') {
      this.sendProblem(res, 422, 'version.unsupported', 'unsupported schema_version');
      return;
    }
    const fields: Array<{ field: string; message: string; code: string }> = [];
    if (!this.validatePublicKey(json.public_key_pem)) {
      fields.push({ field: 'public_key_pem', message: 'must be a supported SPKI public key PEM', code: 'invalid_public_key' });
    }
    const rawSans: unknown = json.subject_alt_names;
    const normalizedSans: string[] = [];
    if (!Array.isArray(rawSans) || rawSans.length < 1 || rawSans.length > 8) {
      fields.push({ field: 'subject_alt_names', message: 'must contain 1..8 SAN entries', code: 'invalid_format' });
    } else {
      rawSans.forEach((entry, index) => {
        const normalized = typeof entry === 'string' ? normalizeSanEntry(entry) : undefined;
        if (normalized === undefined) {
          fields.push({ field: `subject_alt_names[${index}]`, message: 'must be dns:<lowercase LDH> or ip:<literal>', code: 'invalid_format' });
          return;
        }
        if (normalizedSans.includes(normalized)) {
          fields.push({ field: `subject_alt_names[${index}]`, message: 'duplicate SAN', code: 'duplicate' });
          return;
        }
        normalizedSans.push(normalized);
      });
    }
    if (fields.length > 0) {
      this.sendProblem(res, 422, 'validation.failed', 'invalid certificate request', fields);
      return;
    }
    if (this.issueFault?.kind === 'san_not_allowed') {
      this.sendProblem(
        res,
        422,
        'connector.certificate_san_not_allowed',
        'one or more subject alternative names are not allowed',
        this.issueFault.errors ?? [{ field: 'subject_alt_names[0]', message: 'not allowed', code: 'not_allowed' }],
      );
      return;
    }
    const sourceIp = this.sourceIp(req);
    const rejected: Array<{ field: string; message: string; code: string }> = [];
    rawSans.forEach((entry: string, index: number) => {
      const normalized = normalizeSanEntry(entry)!;
      const verdict = this.sanAllowed(normalized, sourceIp);
      if (!verdict.allowed) {
        rejected.push({
          field: `subject_alt_names[${index}]`,
          message: `SAN ${normalized} is not allowed`,
          code: verdict.code ?? 'not_allowed',
        });
      }
    });
    if (rejected.length > 0) {
      this.sendProblem(res, 422, 'connector.certificate_san_not_allowed', 'one or more subject alternative names are not allowed', rejected);
      return;
    }

    let signingPublicKey = json.public_key_pem as string;
    let caCertPath = this.certs.caCert;
    let caKeyPath = this.certs.caKey;
    let caPem = this.caCertPem;
    let sans = normalizedSans;
    if (this.issueFault?.kind === 'wrong_key') {
      const pair = generateKeyPairSync('rsa', {
        modulusLength: 2048,
        publicKeyEncoding: { type: 'spki', format: 'pem' },
        privateKeyEncoding: { type: 'pkcs8', format: 'pem' },
      });
      signingPublicKey = String(pair.publicKey);
    } else if (this.issueFault?.kind === 'missing_san') {
      sans = normalizedSans.length > 1 ? normalizedSans.slice(0, -1) : normalizedSans;
    }
    if (this.issueFault?.kind === 'wrong_ca' || this.issueFault?.kind === 'bad_chain') {
      const alternate = this.ensureAlternateCa();
      caCertPath = alternate.certPath;
      caKeyPath = alternate.keyPath;
      caPem = this.issueFault.kind === 'wrong_ca' ? alternate.pem : this.caCertPem;
    }
    let signed;
    try {
      signed = this.signLeaf({ publicKeyPem: signingPublicKey, sans, caCertPath, caKeyPath });
    } catch {
      this.sendProblem(res, 500, 'internal.error', 'signing failed');
      return;
    }
    const body: Record<string, unknown> = {
      schema_version: '1',
      certificate_pem: signed.pem,
      ca_certificate_pem: caPem,
      fingerprint_sha256: signed.fingerprint,
      expires_at: signed.expiresAt,
    };
    if (this.issueFault?.kind === 'wrong_fingerprint') {
      body.fingerprint_sha256 = signed.fingerprint.startsWith('0') ? `1${signed.fingerprint.slice(1)}` : `0${signed.fingerprint.slice(1)}`;
    } else if (this.issueFault?.kind === 'wrong_expires_at') {
      body.expires_at = new Date(Date.parse(signed.expiresAt) + 3600_000).toISOString();
    } else if (this.issueFault?.kind === 'malformed') {
      delete body.ca_certificate_pem;
      delete body.fingerprint_sha256;
    }
    this.sendJson(res, 200, body);
  }

  private sourceIp(req: IncomingMessage): string {
    const remote = req.socket.remoteAddress ?? '';
    const mapped = /^::ffff:(\d+\.\d+\.\d+\.\d+)$/.exec(remote);
    if (mapped) return mapped[1];
    if (isIP(remote) === 4) return remote;
    return remote;
  }

  private findConnectorByCredential(token: string | undefined): FakeSetupConnector | undefined {
    if (token === undefined) return undefined;
    return [...this.connectors.values()].find((connector) => connector.credential === token);
  }

  private handleHeartbeat(req: IncomingMessage, res: ServerResponse, json: any): void {
    const token = headerString(req.headers, 'x-feedstock-connector-token');
    const connector = this.findConnectorByCredential(token);
    if (!connector) {
      this.sendProblem(res, 401, 'connector.credential_invalid');
      return;
    }
    connector.online = true;
    if (typeof json?.fetch_url === 'string') connector.fetch_url = json.fetch_url;
    if (typeof json?.software_version === 'string') connector.software_version = json.software_version;
    this.heartbeats.push({ connector_id: connector.connector_id, json });
    this.sendNoContent(res);
  }

  private handleIngest(req: IncomingMessage, res: ServerResponse, json: any): void {
    const token = headerString(req.headers, 'x-feedstock-connector-token');
    const connector = this.findConnectorByCredential(token);
    if (!connector) {
      this.sendProblem(res, 401, 'connector.credential_invalid');
      return;
    }
    const auth = headerString(req.headers, 'authorization');
    const match = auth !== undefined ? /^Bearer\s+(\S+)$/.exec(auth) : null;
    if (!match || !this.pats.has(match[1])) {
      this.sendProblem(res, 401, 'auth.token_invalid');
      return;
    }
    if (typeof json !== 'object' || json === null || json.schema_version !== '1' || typeof json.snapshot_hash !== 'string') {
      this.sendProblem(res, 422, 'validation.failed', 'invalid ingest manifest');
      return;
    }
    this.ingests.push({ connector_id: connector.connector_id, pat: match[1], json });
    this.sendJson(res, 200, {
      schema_version: '1',
      status: 'created',
      project_id: randomUUID(),
      snapshot_hash: json.snapshot_hash,
    });
  }
}

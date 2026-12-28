// HTTPS client for the center's user-facing endpoints used by `feedstock-connector setup`.
// Only bootstrap `GET /api/v1/ca` may skip TLS verification (the CA is verified out of band by
// fingerprint before it is trusted). Every authentication and issuance call verifies TLS.

import { X509Certificate } from 'node:crypto';
import https from 'node:https';
import type { IncomingHttpHeaders } from 'node:http';
import type { TLSSocket } from 'node:tls';

const DEFAULT_TIMEOUT_MS = 20_000;
const ISSUE_TIMEOUT_MS = 40_000;
const MAX_JSON_BYTES = 1024 * 1024;
const MAX_CA_BYTES = 256 * 1024;
const PROBLEM_CODE_PATTERN = /^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$/;
// Field-level codes in errors[] are short identifiers such as `center_identity` / `not_allowed`.
const FIELD_CODE_PATTERN = /^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$/;

export class SetupNetworkError extends Error {
  readonly code?: string;

  constructor(message: string, code?: string) {
    super(message);
    this.name = 'SetupNetworkError';
    this.code = code;
  }
}

export interface SetupProblemField {
  field: string;
  message: string;
  code?: string;
}

export class SetupHttpError extends Error {
  readonly status: number;
  readonly code: string;
  readonly title?: string;
  readonly detail?: string;
  readonly errors: SetupProblemField[];
  readonly requestId?: string;

  constructor(status: number, code: string, options: { title?: string; detail?: string; errors?: SetupProblemField[]; requestId?: string } = {}) {
    super(`center rejected the request (HTTP ${status}, ${code})`);
    this.name = 'SetupHttpError';
    this.status = status;
    this.code = code;
    this.title = options.title;
    this.detail = options.detail;
    this.errors = options.errors ?? [];
    this.requestId = options.requestId;
  }
}

export class SetupProtocolError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'SetupProtocolError';
  }
}

export interface SetupApiResponse {
  status: number;
  headers: IncomingHttpHeaders;
  bodyText: string;
  json: unknown;
  /** Subject Alternative Name text from the center's TLS server certificate, when available. */
  serverSubjectAltName?: string;
}

export type SetupAuth = { kind: 'bearer'; token: string } | { kind: 'session'; cookie: string };

export interface CenterUser {
  user_id: string;
  username: string;
  display_name: string;
  is_admin: boolean;
  enabled: boolean;
}

export interface CenterConnector {
  connector_id: string;
  owner: { user_id: string; display_name: string };
  online?: boolean;
}

export interface CenterPatCreated {
  pat_id: string;
  name: string;
  expires_at: string;
  token: string;
}

export interface CenterConnectorCreated {
  connector: CenterConnector;
  credential: string;
}

export interface LoginResult {
  user: CenterUser;
  passwordChangeRequired: boolean;
  sessionCookie: string;
}

interface RequestOptions {
  method: 'GET' | 'POST';
  pathname: string;
  query?: Record<string, string>;
  auth?: SetupAuth;
  body?: unknown;
  ca?: Buffer;
  /** Only for the bootstrap CA download; never used for authenticated calls. */
  insecure?: boolean;
  timeoutMs?: number;
  maxBytes?: number;
}

function sanitizeText(value: unknown, maxLength: number): string | undefined {
  if (typeof value !== 'string') return undefined;
  const cleaned = value.replace(/[\u0000-\u001f\u007f]/g, ' ').trim();
  if (cleaned.length === 0) return undefined;
  return cleaned.length > maxLength ? `${cleaned.slice(0, maxLength)}…` : cleaned;
}

function parseProblem(response: SetupApiResponse): SetupHttpError {
  const json = response.json;
  if (typeof json === 'object' && json !== null && !Array.isArray(json)) {
    const raw = json as Record<string, unknown>;
    const code = typeof raw.code === 'string' && PROBLEM_CODE_PATTERN.test(raw.code) ? raw.code : undefined;
    if (code !== undefined) {
      const fields: SetupProblemField[] = [];
      if (Array.isArray(raw.errors)) {
        for (const entry of raw.errors.slice(0, 32)) {
          if (typeof entry !== 'object' || entry === null) continue;
          const fieldRaw = entry as Record<string, unknown>;
          const field = sanitizeText(fieldRaw.field, 256) ?? '';
          const message = sanitizeText(fieldRaw.message, 512) ?? '';
          if (field.length === 0 && message.length === 0) continue;
          const fieldCode = typeof fieldRaw.code === 'string' && FIELD_CODE_PATTERN.test(fieldRaw.code) ? fieldRaw.code : undefined;
          fields.push({ field, message, ...(fieldCode !== undefined ? { code: fieldCode } : {}) });
        }
      }
      return new SetupHttpError(response.status, code, {
        title: sanitizeText(raw.title, 200),
        detail: sanitizeText(raw.detail, 1000),
        errors: fields,
        requestId: sanitizeText(raw.request_id, 128),
      });
    }
  }
  const fallback: Record<number, string> = {
    400: 'validation.failed',
    401: 'auth.token_invalid',
    403: 'access.denied',
    404: 'resource.not_found',
    422: 'validation.failed',
    503: 'service.unavailable',
  };
  return new SetupHttpError(response.status, fallback[response.status] ?? (response.status >= 500 ? 'service.unavailable' : 'internal.error'));
}

function headerValue(headers: IncomingHttpHeaders, name: string): string | undefined {
  const value = headers[name.toLowerCase()];
  if (Array.isArray(value)) return value[0];
  return value;
}

function extractSessionCookie(headers: IncomingHttpHeaders): string | undefined {
  const raw = headers['set-cookie'];
  const entries = Array.isArray(raw) ? raw : raw !== undefined ? [raw] : [];
  for (const entry of entries) {
    const match = /^feedstock_session=([^;]+)/.exec(entry.trim());
    if (match && match[1].length > 0) return match[1];
  }
  return undefined;
}

function assertRecord(value: unknown, label: string): Record<string, unknown> {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) {
    throw new SetupProtocolError(`${label}格式无效`);
  }
  return value as Record<string, unknown>;
}

function parseUser(raw: unknown): CenterUser {
  const obj = assertRecord(raw, '用户信息');
  if (
    typeof obj.user_id !== 'string' ||
    obj.user_id.length === 0 ||
    typeof obj.username !== 'string' ||
    obj.username.length === 0 ||
    typeof obj.display_name !== 'string' ||
    typeof obj.is_admin !== 'boolean' ||
    typeof obj.enabled !== 'boolean'
  ) {
    throw new SetupProtocolError('用户信息格式无效');
  }
  return {
    user_id: obj.user_id,
    username: obj.username,
    display_name: obj.display_name,
    is_admin: obj.is_admin,
    enabled: obj.enabled,
  };
}

function parseConnector(raw: unknown): CenterConnector {
  const obj = assertRecord(raw, '连接器信息');
  const owner = assertRecord(obj.owner, '连接器所有者信息');
  if (
    typeof obj.connector_id !== 'string' ||
    obj.connector_id.length === 0 ||
    typeof owner.user_id !== 'string' ||
    owner.user_id.length === 0 ||
    typeof owner.display_name !== 'string'
  ) {
    throw new SetupProtocolError('连接器信息格式无效');
  }
  return {
    connector_id: obj.connector_id,
    owner: { user_id: owner.user_id, display_name: owner.display_name },
    ...(typeof obj.online === 'boolean' ? { online: obj.online } : {}),
  };
}

function parseJsonBody(response: SetupApiResponse): unknown {
  try {
    return response.bodyText.length > 0 ? JSON.parse(response.bodyText) : undefined;
  } catch {
    throw new SetupProtocolError('center 响应不是合法 JSON');
  }
}

export class SetupCenterClient {
  private readonly baseUrl: URL;
  /** Trust anchor for verified calls; undefined uses the OS trust store. */
  private readonly ca?: Buffer;

  constructor(centerUrl: string, ca?: Buffer) {
    this.baseUrl = new URL(centerUrl);
    this.ca = ca;
  }

  private joinPath(suffix: string): string {
    const basePath = this.baseUrl.pathname === '/' ? '' : this.baseUrl.pathname.replace(/\/+$/, '');
    return `${basePath}${suffix}`;
  }

  private requestJson(options: RequestOptions): Promise<SetupApiResponse> {
    const pathname = this.joinPath(options.pathname);
    const bodyText = options.body === undefined ? undefined : JSON.stringify(options.body);
    const body = bodyText === undefined ? undefined : Buffer.from(bodyText, 'utf8');
    const headers: Record<string, string> = { Accept: 'application/json' };
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
      headers['Content-Length'] = String(body.length);
    }
    if (options.auth !== undefined) {
      if (options.auth.kind === 'bearer') headers.Authorization = `Bearer ${options.auth.token}`;
      else headers.Cookie = `feedstock_session=${options.auth.cookie}`;
    }
    const timeoutMs = options.timeoutMs ?? DEFAULT_TIMEOUT_MS;
    const maxBytes = options.maxBytes ?? MAX_JSON_BYTES;

    const url = new URL(this.baseUrl.toString());
    url.pathname = pathname;
    url.search = '';
    if (options.query !== undefined) {
      for (const [key, value] of Object.entries(options.query)) url.searchParams.set(key, value);
    }
    url.hash = '';

    return new Promise<SetupApiResponse>((resolvePromise, reject) => {
      let settled = false;
      const finish = (fn: () => void): void => {
        if (settled) return;
        settled = true;
        fn();
      };
      const fail = (err: unknown): void => {
        finish(() => {
          if (err instanceof SetupNetworkError) reject(err);
          else {
            const code = err && typeof err === 'object' ? (err as { code?: unknown }).code : undefined;
            reject(new SetupNetworkError('center request failed', typeof code === 'string' ? code : undefined));
          }
        });
      };
      let req: ReturnType<typeof https.request>;
      const ca = options.ca ?? this.ca;
      try {
        req = https.request(
          url,
          {
            method: options.method,
            agent: false,
            ...(options.insecure ? { rejectUnauthorized: false } : {}),
            ...(ca !== undefined && !options.insecure ? { ca } : {}),
            headers,
          },
          (res) => {
            let serverSubjectAltName: string | undefined;
            try {
              const socket = res.socket as TLSSocket | null;
              const peer = socket?.getPeerCertificate?.();
              if (peer !== undefined && peer.raw !== undefined) {
                serverSubjectAltName = new X509Certificate(peer.raw).subjectAltName;
              }
            } catch {
              serverSubjectAltName = undefined;
            }
            const chunks: Buffer[] = [];
            let size = 0;
            res.on('data', (chunk: Buffer) => {
              size += chunk.length;
              if (size > maxBytes) {
                res.destroy();
                fail(new SetupNetworkError('center response is too large', 'RESPONSE_TOO_LARGE'));
                return;
              }
              chunks.push(chunk);
            });
            res.on('error', (err) => fail(err));
            res.on('end', () => {
              finish(() =>
                resolvePromise({
                  status: res.statusCode ?? 0,
                  headers: res.headers,
                  bodyText: Buffer.concat(chunks).toString('utf8'),
                  json: undefined,
                  ...(serverSubjectAltName !== undefined ? { serverSubjectAltName } : {}),
                }),
              );
            });
          },
        );
      } catch (err) {
        fail(err);
        return;
      }
      req.setTimeout(timeoutMs, () => {
        req.destroy(Object.assign(new Error('center request timed out'), { code: 'ETIMEDOUT' }));
      });
      req.on('error', (err) => fail(err));
      if (body !== undefined) req.end(body);
      else req.end();
    });
  }

  private async request(options: RequestOptions): Promise<SetupApiResponse> {
    const response = await this.requestJson(options);
    try {
      response.json = response.bodyText.length > 0 ? JSON.parse(response.bodyText) : undefined;
    } catch {
      response.json = undefined;
    }
    return response;
  }

  private async expectJson(options: RequestOptions, okStatuses: number[]): Promise<{ response: SetupApiResponse; json: unknown }> {
    const response = await this.request(options);
    if (!okStatuses.includes(response.status)) throw parseProblem(response);
    return { response, json: parseJsonBody(response) };
  }

  /** GET /api/v1/ca without TLS verification: used only to bootstrap the trusted CA. */
  async downloadCaUnverified(): Promise<{ pem: string; headerFingerprint?: string }> {
    const response = await this.request({ method: 'GET', pathname: '/api/v1/ca', insecure: true, maxBytes: MAX_CA_BYTES });
    if (response.status !== 200) throw parseProblem(response);
    return { pem: response.bodyText, headerFingerprint: headerValue(response.headers, 'x-feedstock-ca-sha256') };
  }

  /** GET /api/v1/ca over verified TLS (system trust or explicit CA bundle). */
  async downloadCaVerified(ca?: Buffer): Promise<{ pem: string; headerFingerprint?: string }> {
    const response = await this.request({ method: 'GET', pathname: '/api/v1/ca', ...(ca !== undefined ? { ca } : {}), maxBytes: MAX_CA_BYTES });
    if (response.status !== 200) throw parseProblem(response);
    return { pem: response.bodyText, headerFingerprint: headerValue(response.headers, 'x-feedstock-ca-sha256') };
  }

  async health(ca?: Buffer): Promise<string | undefined> {
    const response = await this.request({ method: 'GET', pathname: '/api/v1/health', ...(ca !== undefined ? { ca } : {}) });
    if (response.status !== 200) throw parseProblem(response);
    return response.serverSubjectAltName;
  }

  async login(username: string, password: string): Promise<LoginResult> {
    const { response, json } = await this.expectJson(
      { method: 'POST', pathname: '/api/v1/auth/login', body: { username, password } },
      [200],
    );
    const obj = assertRecord(json, '登录响应');
    if (typeof obj.password_change_required !== 'boolean') throw new SetupProtocolError('登录响应格式无效');
    const user = parseUser(obj.user);
    const sessionCookie = extractSessionCookie(response.headers);
    if (sessionCookie === undefined) throw new SetupProtocolError('登录响应未设置会话 cookie');
    return { user, passwordChangeRequired: obj.password_change_required, sessionCookie };
  }

  async changePassword(sessionCookie: string, currentPassword: string, newPassword: string): Promise<void> {
    const response = await this.request({
      method: 'POST',
      pathname: '/api/v1/auth/password',
      auth: { kind: 'session', cookie: sessionCookie },
      body: { current_password: currentPassword, new_password: newPassword },
    });
    if (response.status !== 204 && !(response.status >= 200 && response.status < 300)) throw parseProblem(response);
  }

  async me(auth: SetupAuth): Promise<CenterUser> {
    const { json } = await this.expectJson({ method: 'POST', pathname: '/api/v1/auth/me', auth }, [200]);
    return parseUser(json);
  }

  async createPat(auth: SetupAuth, name: string): Promise<CenterPatCreated> {
    const { json } = await this.expectJson({ method: 'POST', pathname: '/api/v1/pats/create', auth, body: { name } }, [201]);
    const obj = assertRecord(json, 'PAT 创建响应');
    const pat = assertRecord(obj.pat, 'PAT 信息');
    if (
      typeof obj.token !== 'string' ||
      obj.token.length === 0 ||
      /[\s\u0000-\u001f\u007f]/.test(obj.token) ||
      typeof pat.pat_id !== 'string' ||
      typeof pat.name !== 'string' ||
      typeof pat.expires_at !== 'string'
    ) {
      throw new SetupProtocolError('PAT 创建响应格式无效');
    }
    return { pat_id: pat.pat_id, name: pat.name, expires_at: pat.expires_at, token: obj.token };
  }

  async createConnector(auth: SetupAuth): Promise<CenterConnectorCreated> {
    const { json } = await this.expectJson({ method: 'POST', pathname: '/api/v1/connectors/create', auth }, [201]);
    const obj = assertRecord(json, '连接器创建响应');
    if (typeof obj.credential !== 'string' || obj.credential.length === 0) {
      throw new SetupProtocolError('连接器创建响应缺少凭据');
    }
    return { connector: parseConnector(obj.connector), credential: obj.credential };
  }

  async connectorDetail(
    auth: SetupAuth,
    connectorId: string,
    options: { timeoutMs?: number } = {},
  ): Promise<CenterConnector> {
    const { json } = await this.expectJson(
      {
        method: 'POST',
        pathname: '/api/v1/connectors/detail',
        auth,
        query: { connector_id: connectorId },
        ...(options.timeoutMs !== undefined ? { timeoutMs: options.timeoutMs } : {}),
      },
      [200],
    );
    return parseConnector(json);
  }

  /** POST /api/v1/connectors/certificate/issue; returns the raw JSON body for strict validation. */
  async issueCertificate(auth: SetupAuth, connectorId: string, payload: unknown): Promise<unknown> {
    const { json } = await this.expectJson(
      {
        method: 'POST',
        pathname: '/api/v1/connectors/certificate/issue',
        auth,
        query: { connector_id: connectorId },
        body: payload,
        timeoutMs: ISSUE_TIMEOUT_MS,
      },
      [200],
    );
    return json;
  }
}

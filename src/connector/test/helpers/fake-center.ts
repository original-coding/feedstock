// Local fake HTTPS center for connector tests. It implements only the three
// connector-protocol endpoints and never talks to a real center.

import https from 'node:https';
import type { IncomingHttpHeaders, IncomingMessage, ServerResponse } from 'node:http';
import { randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { canonicalSnapshot, snapshotHash } from '../../src/canonical';
import { isPlainObject, isSha256Hex, isUuid } from '../../src/validation';
import type { TestCerts } from './certs';
import { MCP_USER_ID, mcpGrant, mcpProjectDetail, mcpSearchPage, mcpUser } from './mcp-fixtures';

export const FAKE_CENTER_REQUEST_ID = 'req_fake_center';
export const DEFAULT_TEST_USER_ID = 'aaaaaaaa-1111-4111-8111-111111111111';
export const DEFAULT_TEST_PROJECT_ID = 'bbbbbbbb-2222-4222-8222-222222222222';
export const DEFAULT_TEST_FILE_ID = 'cccccccc-3333-4333-8333-333333333333';

export function fakeProblem(status: number, code: string, detail?: string): Record<string, unknown> {
  const title = code
    .split('.')
    .pop()!
    .replace(/_/g, ' ')
    .replace(/^./, (c) => c.toUpperCase());
  const body: Record<string, unknown> = {
    type: `urn:feedstock:error:${code}`,
    title,
    status,
    instance: FAKE_CENTER_REQUEST_ID,
    code,
    request_id: FAKE_CENTER_REQUEST_ID,
  };
  if (detail !== undefined) body.detail = detail;
  return body;
}

export type FailureMode =
  | { kind: 'error'; status: number; body?: unknown; rawBody?: string; contentType?: string }
  | { kind: 'destroy' }
  | { kind: 'malformed'; rawBody: string; status?: number; contentType?: string };

export function errorFailure(status: number, code: string, detail?: string): FailureMode {
  return { kind: 'error', status, body: fakeProblem(status, code, detail) };
}

export interface RecordedCenterRequest {
  method: string;
  /** Raw request target (path + query). */
  path: string;
  headers: IncomingHttpHeaders;
  bodyText: string;
  json: any;
}

export interface TicketRegistration {
  ticket: string;
  file_id: string;
  project_name: string;
  path: string;
  content_hash: string;
  project_id?: string;
  user_id?: string;
  expired?: boolean;
  used?: boolean;
  /** Return this JSON object (HTTP 200) instead of the normal redemption response. */
  responseOverride?: unknown;
  /** Return this raw body (HTTP 200 unless responseStatus is set). */
  rawResponse?: string;
  responseStatus?: number;
}

export interface FakeTicket extends TicketRegistration {
  used: boolean;
  expired: boolean;
  redeemAttempts: number;
}

export interface FakeProjectFile {
  file_id: string;
  content_hash: string;
  summary: string;
  classification: string;
}

export interface FakeProject {
  project_id: string;
  snapshot_hash: string;
  manifest: any;
  current: Map<string, FakeProjectFile>;
  /** Every path ever seen, mapped to its stable file_id. */
  allFiles: Map<string, string>;
  ingestCount: number;
  history: Array<{ snapshot_hash: string; paths: string[] }>;
}

export interface FakeCenterOptions {
  certs: TestCerts;
  credential: string;
  pats?: string[];
  /** Current user returned by POST /api/v1/auth/me (default MCP_USER_ID). */
  userId?: string;
}

export interface FakeProblemOptions {
  detail?: string;
  title?: string;
  requestId?: string;
  xRequestId?: string;
  headers?: Record<string, string>;
}

/** Helper surface passed to a custom route handler; writes the response directly. */
export interface FakeCenterExchange {
  req: IncomingMessage;
  res: ServerResponse;
  record: RecordedCenterRequest;
  url: URL;
  sendJson(status: number, body: unknown, headers?: Record<string, string>): void;
  sendRaw(status: number, raw: string | Buffer, contentType: string, headers?: Record<string, string>): void;
  sendProblem(status: number, code: string, options?: FakeProblemOptions): void;
}

export type FakeRouteHandler = (exchange: FakeCenterExchange) => void | Promise<void>;

const REQUEST_ID_PATTERN = /^[A-Za-z0-9_.-]{1,128}$/;

function headerString(headers: IncomingHttpHeaders, name: string): string | undefined {
  const value = headers[name.toLowerCase()];
  if (Array.isArray(value)) return value[0];
  return value;
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolvePromise) => setTimeout(resolvePromise, ms));
}

export class FakeCenter {
  readonly certs: TestCerts;
  credential: string;
  pats: Set<string>;
  userId: string;
  requests: RecordedCenterRequest[] = [];
  private readonly routeHandlers = new Map<string, FakeRouteHandler>();
  projects = new Map<string, FakeProject>();
  tickets = new Map<string, FakeTicket>();
  ingestFailureQueue: FailureMode[] = [];
  redeemFailureQueue: FailureMode[] = [];
  ingestDelayMs = 0;
  /** Number of ingest requests currently inside the fake center handler (before response). */
  ingestActive = 0;
  /** Highest observed ingest concurrency; used to prove project locks do not serialize projects. */
  maxConcurrentIngest = 0;
  redeemDelayMs = 0;
  heartbeatFailuresRemaining = 0;
  heartbeatFailureMode: 'error' | 'destroy' = 'error';
  heartbeatAlwaysFail = false;
  server?: https.Server;
  port = 0;
  url = '';
  private readonly serverCert: Buffer;
  private readonly serverKey: Buffer;

  constructor(options: FakeCenterOptions) {
    this.certs = options.certs;
    this.credential = options.credential;
    this.pats = new Set(options.pats ?? []);
    this.userId = options.userId ?? MCP_USER_ID;
    this.serverCert = readFileSync(options.certs.centerCert);
    this.serverKey = readFileSync(options.certs.centerKey);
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
    if (!server) return;
    this.server = undefined;
    await new Promise<void>((resolvePromise) => {
      server.close(() => resolvePromise());
      server.closeAllConnections?.();
    });
  }

  acceptPat(pat: string): void {
    this.pats.add(pat);
  }

  /** Override the response for one center API path (e.g. /api/v1/search); pass null to clear. */
  setRoute(pathname: string, handler: FakeRouteHandler | null): void {
    if (handler === null) this.routeHandlers.delete(pathname);
    else this.routeHandlers.set(pathname, handler);
  }

  clearRoutes(): void {
    this.routeHandlers.clear();
  }

  requestsFor(pathname: string): RecordedCenterRequest[] {
    return this.requests.filter((r) => r.path.split('?')[0] === pathname);
  }

  failNextIngest(mode: FailureMode): void {
    this.ingestFailureQueue.push(mode);
  }

  failNextRedeem(mode: FailureMode): void {
    this.redeemFailureQueue.push(mode);
  }

  setIngestDelay(ms: number): void {
    this.ingestDelayMs = ms;
  }

  setRedeemDelay(ms: number): void {
    this.redeemDelayMs = ms;
  }

  setHeartbeatFailures(count: number, mode: 'error' | 'destroy' = 'error'): void {
    this.heartbeatFailuresRemaining = count;
    this.heartbeatFailureMode = mode;
  }

  setHeartbeatAlwaysFail(fail: boolean): void {
    this.heartbeatAlwaysFail = fail;
  }

  registerTicket(reg: TicketRegistration): FakeTicket {
    const ticket: FakeTicket = {
      ...reg,
      used: reg.used ?? false,
      expired: reg.expired ?? false,
      redeemAttempts: 0,
    };
    this.tickets.set(reg.ticket, ticket);
    return ticket;
  }

  ingestRequests(): RecordedCenterRequest[] {
    return this.requests.filter((r) => r.path.split('?')[0] === '/api/v1/connector/ingest');
  }

  redeemRequests(): RecordedCenterRequest[] {
    return this.requests.filter((r) => r.path.split('?')[0] === '/api/v1/connector/tickets/redeem');
  }

  heartbeatRequests(): RecordedCenterRequest[] {
    return this.requests.filter((r) => r.path.split('?')[0] === '/api/v1/connector/heartbeat');
  }

  private async handle(req: IncomingMessage, res: ServerResponse): Promise<void> {
    try {
      const chunks: Buffer[] = [];
      let size = 0;
      for await (const chunk of req) {
        const buf = chunk as Buffer;
        size += buf.length;
        if (size > 32 * 1024 * 1024) {
          res.writeHead(413, { 'Content-Type': 'application/problem+json' });
          res.end(JSON.stringify(fakeProblem(413, 'validation.failed', 'body too large')));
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
      const record: RecordedCenterRequest = {
        method: req.method ?? 'GET',
        path: req.url ?? '/',
        headers: req.headers,
        bodyText,
        json,
      };
      this.requests.push(record);
      const url = new URL(req.url ?? '/', 'https://center.local');
      const pathname = url.pathname;
      if (req.method !== 'POST') {
        this.sendJson(res, 404, fakeProblem(404, 'resource.not_found'));
        return;
      }
      const exchange = this.exchangeFor(req, res, record, url);
      const custom = this.routeHandlers.get(pathname);
      if (custom) {
        await custom(exchange);
        return;
      }
      switch (pathname) {
        case '/api/v1/connector/heartbeat':
          await this.handleHeartbeat(req, res, json);
          return;
        case '/api/v1/connector/ingest':
          await this.handleIngest(req, res, json, bodyText);
          return;
        case '/api/v1/connector/tickets/redeem':
          await this.handleRedeem(req, res, json);
          return;
        case '/api/v1/auth/me':
          exchange.sendJson(200, mcpUser(this.userId), { 'X-Request-Id': this.echoRequestId(record) });
          return;
        case '/api/v1/search':
          exchange.sendJson(200, mcpSearchPage(), { 'X-Request-Id': this.echoRequestId(record) });
          return;
        case '/api/v1/projects/detail':
          exchange.sendJson(200, mcpProjectDetail(), { 'X-Request-Id': this.echoRequestId(record) });
          return;
        case '/api/v1/grants/create':
          this.defaultGrantsCreate(exchange);
          return;
        default:
          this.sendJson(res, 404, fakeProblem(404, 'resource.not_found'));
      }
    } catch {
      if (!res.headersSent) {
        this.sendJson(res, 500, fakeProblem(500, 'internal.error'));
      } else {
        res.destroy();
      }
    }
  }

  private echoRequestId(record: RecordedCenterRequest): string {
    const rid = headerString(record.headers, 'x-request-id');
    return rid !== undefined && REQUEST_ID_PATTERN.test(rid) ? rid : FAKE_CENTER_REQUEST_ID;
  }

  private exchangeFor(
    req: IncomingMessage,
    res: ServerResponse,
    record: RecordedCenterRequest,
    url: URL,
  ): FakeCenterExchange {
    return {
      req,
      res,
      record,
      url,
      sendJson: (status, body, headers) => this.sendJson(res, status, body, headers),
      sendRaw: (status, raw, contentType, headers) => {
        const buf = Buffer.isBuffer(raw) ? raw : Buffer.from(raw, 'utf8');
        res.writeHead(status, {
          'Content-Type': contentType,
          'Content-Length': String(buf.length),
          ...(headers ?? {}),
        });
        res.end(buf);
      },
      sendProblem: (status, code, options = {}) => {
        const fallbackRid = this.echoRequestId(record);
        const rid = options.requestId ?? fallbackRid;
        const body = fakeProblem(status, code, options.detail);
        body.request_id = rid;
        body.instance = rid;
        if (options.title !== undefined) body.title = options.title;
        this.sendJson(res, status, body, {
          'Content-Type': 'application/problem+json',
          'X-Request-Id': options.xRequestId ?? rid,
          ...(options.headers ?? {}),
        });
      },
    };
  }

  private defaultGrantsCreate(exchange: FakeCenterExchange): void {
    const body = exchange.record.json;
    const resource = isPlainObject(body) && Array.isArray(body.resources) ? body.resources[0] : undefined;
    const subject = isPlainObject(body) && isPlainObject(body.subject) ? body.subject : undefined;
    if (
      !isPlainObject(resource) ||
      typeof resource.type !== 'string' ||
      typeof resource.id !== 'string' ||
      !subject ||
      typeof subject.id !== 'string' ||
      typeof body.action !== 'string' ||
      typeof body.purpose !== 'string'
    ) {
      exchange.sendProblem(422, 'validation.failed', { detail: 'invalid grant request' });
      return;
    }
    const grant = mcpGrant({
      resourceType: resource.type,
      resourceId: resource.id,
      subjectId: subject.id,
      action: body.action,
      purpose: body.purpose,
    });
    exchange.sendJson(201, grant, { 'X-Request-Id': this.echoRequestId(exchange.record) });
  }

  private sendJson(res: ServerResponse, status: number, body: unknown, headers: Record<string, string> = {}): void {
    if (res.destroyed || res.writableEnded) return;
    const text = JSON.stringify(body);
    res.writeHead(status, {
      'Content-Type': 'application/json',
      'Content-Length': String(Buffer.byteLength(text)),
      ...headers,
    });
    res.end(text);
  }

  private sendFailure(res: ServerResponse, mode: FailureMode, req: IncomingMessage): boolean {
    if (mode.kind === 'destroy') {
      req.socket.destroy();
      return true;
    }
    if (mode.kind === 'error') {
      if (mode.rawBody !== undefined) {
        res.writeHead(mode.status, {
          'Content-Type': mode.contentType ?? 'text/plain',
          'Content-Length': String(Buffer.byteLength(mode.rawBody)),
        });
        res.end(mode.rawBody);
      } else {
        const body = mode.body ?? fakeProblem(mode.status, 'internal.error');
        this.sendJson(res, mode.status, body, mode.contentType ? { 'Content-Type': mode.contentType } : {});
      }
      return true;
    }
    const raw = mode.rawBody;
    res.writeHead(mode.status ?? 200, {
      'Content-Type': mode.contentType ?? 'application/json',
      'Content-Length': String(Buffer.byteLength(raw)),
    });
    res.end(raw);
    return true;
  }

  private checkConnector(req: IncomingMessage, res: ServerResponse): boolean {
    const token = headerString(req.headers, 'x-feedstock-connector-token');
    if (token !== this.credential) {
      this.sendJson(res, 401, fakeProblem(401, 'connector.credential_invalid', 'The connector credential is invalid.'));
      return false;
    }
    return true;
  }

  private checkPat(req: IncomingMessage, res: ServerResponse): boolean {
    const auth = headerString(req.headers, 'authorization') ?? '';
    const match = /^Bearer\s+(\S+)$/.exec(auth);
    const pat = match?.[1];
    if (pat === undefined || !this.pats.has(pat)) {
      this.sendJson(res, 401, fakeProblem(401, 'auth.token_invalid', 'The user token is invalid or expired.'));
      return false;
    }
    return true;
  }

  private async handleHeartbeat(req: IncomingMessage, res: ServerResponse, json: any): Promise<void> {
    if (!this.checkConnector(req, res)) return;
    const fail = this.heartbeatAlwaysFail || this.heartbeatFailuresRemaining > 0;
    if (fail) {
      if (this.heartbeatFailuresRemaining > 0) this.heartbeatFailuresRemaining -= 1;
      if (this.heartbeatFailureMode === 'destroy') {
        req.socket.destroy();
      } else {
        this.sendJson(res, 500, fakeProblem(500, 'internal.error', 'temporary heartbeat failure'));
      }
      return;
    }
    if (
      !isPlainObject(json) ||
      json.schema_version !== '1' ||
      typeof json.fetch_url !== 'string' ||
      !json.fetch_url.startsWith('https://') ||
      typeof json.software_version !== 'string' ||
      json.software_version.length === 0 ||
      !Number.isInteger(json.disk_capacity_bytes) ||
      json.disk_capacity_bytes < 0 ||
      !Number.isInteger(json.disk_used_bytes) ||
      json.disk_used_bytes < 0
    ) {
      this.sendJson(res, 422, fakeProblem(422, 'validation.failed', 'invalid heartbeat'));
      return;
    }
    res.writeHead(204, { 'X-Request-Id': headerString(req.headers, 'x-request-id') ?? FAKE_CENTER_REQUEST_ID });
    res.end();
  }

  private async handleIngest(
    req: IncomingMessage,
    res: ServerResponse,
    json: any,
    _bodyText: string,
  ): Promise<void> {
    this.ingestActive += 1;
    if (this.ingestActive > this.maxConcurrentIngest) this.maxConcurrentIngest = this.ingestActive;
    try {
      await this.handleIngestRequest(req, res, json, _bodyText);
    } finally {
      this.ingestActive -= 1;
    }
  }

  private async handleIngestRequest(
    req: IncomingMessage,
    res: ServerResponse,
    json: any,
    _bodyText: string,
  ): Promise<void> {
    if (!this.checkConnector(req, res)) return;
    if (!this.checkPat(req, res)) return;
    const failure = this.ingestFailureQueue.shift();
    if (failure) {
      this.sendFailure(res, failure, req);
      return;
    }
    if (this.ingestDelayMs > 0) await sleep(this.ingestDelayMs);

    if (!isPlainObject(json) || json.schema_version !== '1' || json.snapshot_hash_algorithm !== 'sha256-jcs-v1') {
      this.sendJson(res, 422, fakeProblem(422, 'version.unsupported', 'unsupported snapshot version or algorithm'));
      return;
    }
    const allowed = new Set(['schema_version', 'snapshot_hash_algorithm', 'snapshot_hash', 'project', 'files']);
    if (Object.keys(json).some((key) => !allowed.has(key)) || !isPlainObject(json.project) || !Array.isArray(json.files)) {
      this.sendJson(res, 422, fakeProblem(422, 'ingest.invalid_snapshot', 'manifest shape is invalid'));
      return;
    }
    const project = json.project;
    const files = json.files;
    if (
      typeof project.name !== 'string' ||
      typeof project.summary !== 'string' ||
      !Array.isArray(project.tags) ||
      project.tags.some((t: unknown) => typeof t !== 'string') ||
      files.length === 0 ||
      files.some((f: any) => {
        if (!isPlainObject(f)) return true;
        const allowedFile = new Set(['path', 'content_hash', 'summary', 'classification']);
        return (
          Object.keys(f).some((k) => !allowedFile.has(k)) ||
          typeof f.path !== 'string' ||
          !isSha256Hex(f.content_hash) ||
          typeof f.summary !== 'string' ||
          (f.classification !== 'L1' && f.classification !== 'L2')
        );
      }) ||
      !isSha256Hex(json.snapshot_hash)
    ) {
      this.sendJson(res, 422, fakeProblem(422, 'ingest.invalid_snapshot', 'manifest fields are invalid'));
      return;
    }
    const computed = snapshotHash(canonicalSnapshot(project as any, files as any));
    if (computed !== json.snapshot_hash) {
      this.sendJson(res, 422, fakeProblem(422, 'ingest.hash_mismatch', 'Snapshot hash does not match the canonical snapshot.'));
      return;
    }

    const existing = this.projects.get(project.name);
    if (!existing) {
      const projectId = randomUUID();
      const current = new Map<string, FakeProjectFile>();
      const allFiles = new Map<string, string>();
      for (const f of files as any[]) {
        const fileId = randomUUID();
        allFiles.set(f.path, fileId);
        current.set(f.path, {
          file_id: fileId,
          content_hash: f.content_hash,
          summary: f.summary,
          classification: f.classification,
        });
      }
      this.projects.set(project.name, {
        project_id: projectId,
        snapshot_hash: computed,
        manifest: json,
        current,
        allFiles,
        ingestCount: 1,
        history: [{ snapshot_hash: computed, paths: files.map((f: any) => f.path) }],
      });
      this.sendJson(res, 200, {
        schema_version: '1',
        status: 'created',
        project_id: projectId,
        snapshot_hash: computed,
      });
      return;
    }

    existing.ingestCount += 1;
    existing.manifest = json;
    if (existing.snapshot_hash === computed) {
      this.sendJson(res, 200, {
        schema_version: '1',
        status: 'unchanged',
        project_id: existing.project_id,
        snapshot_hash: computed,
      });
      return;
    }
    const current = new Map<string, FakeProjectFile>();
    for (const f of files as any[]) {
      let fileId = existing.allFiles.get(f.path);
      if (fileId === undefined) {
        fileId = randomUUID();
        existing.allFiles.set(f.path, fileId);
      }
      current.set(f.path, {
        file_id: fileId,
        content_hash: f.content_hash,
        summary: f.summary,
        classification: f.classification,
      });
    }
    existing.current = current;
    existing.snapshot_hash = computed;
    existing.history.push({ snapshot_hash: computed, paths: files.map((f: any) => f.path) });
    this.sendJson(res, 200, {
      schema_version: '1',
      status: 'updated',
      project_id: existing.project_id,
      snapshot_hash: computed,
    });
  }

  private async handleRedeem(req: IncomingMessage, res: ServerResponse, json: any): Promise<void> {
    if (!this.checkConnector(req, res)) return;
    const failure = this.redeemFailureQueue.shift();
    if (failure) {
      this.sendFailure(res, failure, req);
      return;
    }
    if (
      !isPlainObject(json) ||
      json.schema_version !== '1' ||
      typeof json.ticket !== 'string' ||
      json.ticket.length === 0 ||
      !isUuid(json.file_id)
    ) {
      this.sendJson(res, 422, fakeProblem(422, 'validation.failed', 'invalid ticket redemption request'));
      return;
    }
    const ticket = this.tickets.get(json.ticket);
    if (!ticket || ticket.file_id !== json.file_id) {
      this.sendJson(res, 401, fakeProblem(401, 'ticket.invalid', 'The ticket is invalid or does not match this request.'));
      return;
    }
    ticket.redeemAttempts += 1;
    if (ticket.used) {
      this.sendJson(res, 409, fakeProblem(409, 'ticket.used', 'The ticket has already been used.'));
      return;
    }
    if (ticket.expired) {
      this.sendJson(res, 401, fakeProblem(401, 'ticket.expired', 'The ticket has expired.'));
      return;
    }
    // Consume atomically (single-threaded) before any delay so concurrent callers see used.
    ticket.used = true;
    if (this.redeemDelayMs > 0) await sleep(this.redeemDelayMs);

    if (ticket.rawResponse !== undefined) {
      const text = ticket.rawResponse;
      res.writeHead(ticket.responseStatus ?? 200, {
        'Content-Type': 'application/json',
        'Content-Length': String(Buffer.byteLength(text)),
      });
      res.end(text);
      return;
    }
    if (ticket.responseOverride !== undefined) {
      this.sendJson(res, ticket.responseStatus ?? 200, ticket.responseOverride);
      return;
    }
    const projectId =
      ticket.project_id ?? this.projects.get(ticket.project_name)?.project_id ?? DEFAULT_TEST_PROJECT_ID;
    this.sendJson(res, 200, {
      schema_version: '1',
      user_id: ticket.user_id ?? DEFAULT_TEST_USER_ID,
      action: 'fetch_raw',
      file: {
        file_id: ticket.file_id,
        project_id: projectId,
        project_name: ticket.project_name,
        path: ticket.path,
        content_hash: ticket.content_hash,
      },
    });
  }
}

// HTTPS request handler for the connector's single port:
//   POST /v1/projects/ingest  (loopback only, PAT + connector credential)
//   POST /v1/files/content    (one-time ticket, CORS, streaming download)
//   POST /mcp                 (loopback only, connector PAT, local MCP surface)
// Everything else is 404. Errors are RFC 9457 problem+json with X-Request-Id.

import { createHash, timingSafeEqual } from 'node:crypto';
import { createReadStream } from 'node:fs';
import type { IncomingMessage, ServerResponse } from 'node:http';
import type { ConnectorConfig } from './config';
import type { FetchService } from './fetch';
import type { IngestService } from './ingest';
import { Logger, errorMeta } from './logger';
import { createMcpEndpoint } from './mcp';
import { ProblemError, buildProblem, sendProblem } from './problem';
import { requestIdFromRequest } from './request-id';
import { isLoopbackPeer, isUuid } from './validation';

export const MAX_INGEST_BODY_BYTES = 32 * 1024 * 1024;
const MAX_BEARER_LENGTH = 4096;

type MetaResponse = ServerResponse & { __problemCode?: string };

export class BodyTooLargeError extends Error {
  constructor() {
    super('request body is too large');
    this.name = 'BodyTooLargeError';
  }
}

function headerString(req: IncomingMessage, name: string): string | undefined {
  const value = req.headers[name.toLowerCase()];
  if (Array.isArray(value)) return value[0];
  return value;
}

function safeEqual(a: string, b: string): boolean {
  const ha = createHash('sha256').update(a, 'utf8').digest();
  const hb = createHash('sha256').update(b, 'utf8').digest();
  return timingSafeEqual(ha, hb);
}

/** RFC 5987 attr-char encoding for filename*. */
export function encodeRFC5987(value: string): string {
  return encodeURIComponent(value).replace(/['()*]/g, (ch) => `%${ch.charCodeAt(0).toString(16).toUpperCase()}`);
}

/**
 * CORS response headers for the fetch endpoint. Only an exact, configured Origin
 * receives CORS headers; requests without Origin (CLI/non-browser clients) are served
 * normally without CORS, and unknown Origins are not rejected server-side (the browser
 * enforces CORS by the missing header).
 */
export function corsHeadersFor(
  origin: string | undefined,
  allowedOrigins: readonly string[],
): Record<string, string> {
  if (origin === undefined || origin.length === 0) return {};
  if (!allowedOrigins.includes(origin)) return {};
  return {
    'Access-Control-Allow-Origin': origin,
    'Access-Control-Expose-Headers': 'Content-Disposition, X-Feedstock-Content-Hash',
    'Vary': 'Origin',
  };
}

function sendJson(
  res: ServerResponse,
  status: number,
  body: unknown,
  extraHeaders: Record<string, string>,
  requestId: string,
): void {
  const text = JSON.stringify(body);
  res.writeHead(status, {
    ...extraHeaders,
    'Content-Type': 'application/json',
    'Content-Length': String(Buffer.byteLength(text)),
    'X-Request-Id': requestId,
    'Cache-Control': 'no-store',
  });
  res.end(text);
}

function readBody(req: IncomingMessage, limit: number): Promise<Buffer> {
  return new Promise<Buffer>((resolvePromise, reject) => {
    const chunks: Buffer[] = [];
    let size = 0;
    let settled = false;
    const cleanup = () => {
      req.off('data', onData);
      req.off('end', onEnd);
      req.off('error', onError);
      req.off('aborted', onAborted);
    };
    const fail = (err: Error) => {
      if (settled) return;
      settled = true;
      cleanup();
      reject(err);
    };
    const onData = (chunk: Buffer) => {
      if (settled) return;
      size += chunk.length;
      if (size > limit) {
        fail(new BodyTooLargeError());
        req.resume();
        return;
      }
      chunks.push(chunk);
    };
    const onEnd = () => {
      if (settled) return;
      settled = true;
      cleanup();
      resolvePromise(Buffer.concat(chunks));
    };
    const onError = (err: Error) => fail(err);
    const onAborted = () => fail(new Error('request aborted'));
    req.on('data', onData);
    req.on('end', onEnd);
    req.on('error', onError);
    req.on('aborted', onAborted);
  });
}

export interface RequestHandlerDeps {
  config: ConnectorConfig;
  /** Path of the loaded connector.json; its directory is `<data>` for the PAT file. */
  configPath?: string;
  ingest: IngestService;
  fetch: FetchService;
  logger: Logger;
}

interface RequestContext {
  requestId: string;
  method: string;
  pathname: string;
  url: URL;
}

export type RequestHandler = (req: IncomingMessage, res: ServerResponse) => void;

export function createRequestHandler(deps: RequestHandlerDeps): RequestHandler {
  const { config, ingest, fetch, logger } = deps;
  const mcp = createMcpEndpoint({ config, configPath: deps.configPath, logger });

  async function handleIngest(req: IncomingMessage, res: ServerResponse, ctx: RequestContext): Promise<void> {
    // 1. Direct TCP peer must be loopback; proxy headers are never trusted.
    if (!isLoopbackPeer(req.socket.remoteAddress)) {
      throw new ProblemError({
        status: 403,
        code: 'access.denied',
        detail: 'Ingest is only accepted from a direct loopback connection.',
      });
    }
    // 2. Connector credential (local authentication boundary).
    const provided = headerString(req, 'x-feedstock-connector-token');
    if (provided === undefined || !safeEqual(provided, config.credential)) {
      throw new ProblemError({
        status: 401,
        code: 'connector.credential_invalid',
        detail: 'A valid X-Feedstock-Connector-Token header is required.',
      });
    }
    // 3. User PAT (forwarded to the center; presence/shape validated here).
    const auth = headerString(req, 'authorization');
    if (auth === undefined || auth.trim().length === 0) {
      throw new ProblemError({
        status: 401,
        code: 'auth.login_required',
        detail: 'A user personal access token is required in Authorization: Bearer <PAT>.',
      });
    }
    const match = /^Bearer\s+(\S+)$/.exec(auth.trim());
    if (!match) {
      throw new ProblemError({
        status: 401,
        code: 'auth.token_invalid',
        detail: 'Authorization must use the Bearer scheme with a personal access token.',
      });
    }
    const pat = match[1];
    if (pat.length > MAX_BEARER_LENGTH) {
      throw new ProblemError({
        status: 401,
        code: 'auth.token_invalid',
        detail: 'The personal access token is invalid.',
      });
    }

    let body: Buffer;
    try {
      body = await readBody(req, MAX_INGEST_BODY_BYTES);
    } catch (err) {
      if (err instanceof BodyTooLargeError) {
        throw new ProblemError({
          status: 422,
          code: 'ingest.invalid_snapshot',
          detail: 'Request body is too large.',
          errors: [{ field: 'body', message: 'request body is too large' }],
        });
      }
      throw err;
    }

    const result = await ingest.ingest(body.toString('utf8'), pat, ctx.requestId);
    sendJson(res, 200, result, {}, ctx.requestId);
  }

  function handlePreflight(req: IncomingMessage, res: ServerResponse, ctx: RequestContext): void {
    const cors = corsHeadersFor(headerString(req, 'origin'), config.allowed_origins);
    res.writeHead(204, {
      ...cors,
      'Access-Control-Allow-Methods': 'POST',
      'Access-Control-Allow-Headers': 'Authorization, Content-Type',
      'Access-Control-Max-Age': '600',
      'X-Request-Id': ctx.requestId,
      'Cache-Control': 'no-store',
    });
    res.end();
  }

  async function handleFetch(req: IncomingMessage, res: ServerResponse, ctx: RequestContext): Promise<void> {
    const auth = headerString(req, 'authorization');
    if (auth === undefined || auth.trim().length === 0) {
      throw new ProblemError({
        status: 401,
        code: 'ticket.invalid',
        detail: 'A one-time fetch ticket is required in Authorization: Bearer <ticket>.',
      });
    }
    const match = /^Bearer\s+(\S+)$/.exec(auth.trim());
    if (!match || match[1].length > MAX_BEARER_LENGTH) {
      throw new ProblemError({
        status: 401,
        code: 'ticket.invalid',
        detail: 'Authorization must use the Bearer scheme with a one-time fetch ticket.',
      });
    }
    const ticket = match[1];

    const ids = ctx.url.searchParams.getAll('file_id');
    if (ids.length !== 1 || !isUuid(ids[0])) {
      throw new ProblemError({
        status: 422,
        code: 'validation.failed',
        detail: 'file_id must be supplied exactly once as a UUID query parameter.',
        errors: [{ field: 'file_id', message: 'must be a single UUID' }],
      });
    }
    const fileId = ids[0];

    // Redeem + resolve + verify before touching the response.
    const plan = await fetch.prepare(ticket, fileId, ctx.requestId);
    const cors = corsHeadersFor(headerString(req, 'origin'), config.allowed_origins);
    res.writeHead(200, {
      ...cors,
      'Content-Type': 'application/octet-stream',
      'Content-Length': String(plan.size),
      'Content-Disposition': `attachment; filename*=UTF-8''${encodeRFC5987(plan.filename)}`,
      'X-Feedstock-Content-Hash': plan.contentHash,
      'X-Request-Id': ctx.requestId,
      'Accept-Ranges': 'none',
      'Cache-Control': 'no-store',
      'X-Content-Type-Options': 'nosniff',
    });

    await new Promise<void>((resolvePromise) => {
      const stream = createReadStream(plan.blobPath);
      let settled = false;
      const finish = () => {
        if (settled) return;
        settled = true;
        resolvePromise();
      };
      stream.on('error', (err) => {
        logger.error('blob stream failed', {
          request_id: ctx.requestId,
          ...errorMeta(err),
        });
        if (!res.destroyed) res.destroy();
        finish();
      });
      res.on('close', () => {
        stream.destroy();
        finish();
      });
      res.on('finish', finish);
      stream.pipe(res);
    });
  }

  async function route(req: IncomingMessage, res: ServerResponse, ctx: RequestContext): Promise<void> {
    if (ctx.pathname === '/mcp') {
      await mcp.handle(req, res, ctx.requestId);
      return;
    }
    if (ctx.pathname === '/v1/projects/ingest') {
      if (ctx.method !== 'POST') {
        throw new ProblemError({ status: 404, code: 'resource.not_found', detail: 'The requested resource was not found.' });
      }
      await handleIngest(req, res, ctx);
      return;
    }
    if (ctx.pathname === '/v1/files/content') {
      if (ctx.method === 'OPTIONS') {
        handlePreflight(req, res, ctx);
        return;
      }
      if (ctx.method !== 'POST') {
        throw new ProblemError({ status: 404, code: 'resource.not_found', detail: 'The requested resource was not found.' });
      }
      await handleFetch(req, res, ctx);
      return;
    }
    throw new ProblemError({ status: 404, code: 'resource.not_found', detail: 'The requested resource was not found.' });
  }

  return (req: IncomingMessage, res: ServerResponse) => {
    const startedAt = process.hrtime.bigint();
    const requestId = requestIdFromRequest(req);
    const method = req.method ?? 'GET';
    let url: URL;
    try {
      url = new URL(req.url ?? '/', 'https://connector.local');
    } catch {
      url = new URL('https://connector.local/');
    }
    const pathname = url.pathname;
    const ctx: RequestContext = { requestId, method, pathname, url };
    res.setHeader('X-Request-Id', requestId);

    res.on('finish', () => {
      const durationMs = Number(process.hrtime.bigint() - startedAt) / 1e6;
      const fields: Record<string, unknown> = {
        request_id: requestId,
        method,
        path: pathname,
        status: res.statusCode,
        duration_ms: Math.round(durationMs * 1000) / 1000,
      };
      const code = (res as MetaResponse).__problemCode;
      if (code !== undefined) fields.code = code;
      const level = res.statusCode >= 500 ? 'error' : res.statusCode >= 400 ? 'warn' : 'info';
      logger.log(level, 'request completed', fields);
    });

    const fetchCors = () => {
      if (pathname !== '/v1/files/content' || method === 'OPTIONS') return {};
      return corsHeadersFor(headerString(req, 'origin'), config.allowed_origins);
    };

    void route(req, res, ctx).catch((err: unknown) => {
      if (err instanceof ProblemError) {
        const problem = buildProblem(err, requestId);
        const extraHeaders: Record<string, string> = { ...fetchCors(), ...(err.headers ?? {}) };
        const metaRes = res as MetaResponse;
        metaRes.__problemCode = problem.code;
        sendProblem(res, problem, extraHeaders);
        return;
      }
      logger.error('request failed', {
        request_id: requestId,
        method,
        path: pathname,
        ...errorMeta(err),
      });
      if (!res.headersSent) {
        const problem = buildProblem(
          new ProblemError({ status: 500, code: 'internal.error', detail: 'An internal error occurred.' }),
          requestId,
        );
        (res as MetaResponse).__problemCode = problem.code;
        sendProblem(res, problem, fetchCors());
      } else {
        res.destroy();
      }
    });
  };
}

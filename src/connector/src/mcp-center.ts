// Outbound HTTPS client for the center's public API used by the local MCP tools.
// Uses only Node built-ins, verifies TLS against the connector's configured CA, never
// follows redirects and never reads proxy environment variables.

import { readFileSync } from 'node:fs';
import https from 'node:https';
import { TextDecoder } from 'node:util';
import {
  MCP_CODE_PATTERN,
  safeMessageForCode,
  sanitizeMessage,
  validRequestId,
  type ToolError,
} from './mcp-contract';
import { normalizeUuid } from './mcp-schema';

export const MCP_CENTER_TIMEOUT_MS = 15_000;
const MAX_CENTER_RESPONSE_BYTES = 64 * 1024 * 1024;
const PROBLEM_TYPE_PATTERN = /^urn:feedstock:error:[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$/;

export interface McpCenterOptions {
  centerUrl: string;
  caCertFile?: string;
  timeoutMs?: number;
}

export interface McpCenterResponse {
  status: number;
  body: Buffer;
  contentType?: string;
  xRequestId?: string;
}

export class CenterUnreachableError extends Error {
  constructor() {
    super('center request failed');
    this.name = 'CenterUnreachableError';
  }
}

export interface CenterProblem {
  code: string;
  title: string;
  status: number;
  detail?: string;
  requestId: string;
}

function joinUrlPath(basePath: string, suffix: string): string {
  const prefix = basePath === '/' ? '' : basePath.replace(/\/+$/, '');
  return prefix + suffix;
}

function headerString(headers: Record<string, string | string[] | undefined>, name: string): string | undefined {
  const value = headers[name];
  if (Array.isArray(value)) return value[0];
  return value;
}

function decodeUtf8Fatal(buffer: Buffer): string | undefined {
  try {
    return new TextDecoder('utf-8', { fatal: true }).decode(buffer);
  } catch {
    return undefined;
  }
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

export class McpCenterClient {
  private readonly baseUrl: URL;
  private readonly ca?: Buffer;
  private readonly timeoutMs: number;

  constructor(options: McpCenterOptions) {
    this.baseUrl = new URL(options.centerUrl);
    this.ca = options.caCertFile !== undefined ? readFileSync(options.caCertFile) : undefined;
    this.timeoutMs = options.timeoutMs ?? MCP_CENTER_TIMEOUT_MS;
  }

  /**
   * POST a center API endpoint. Resolves with status/body/headers for any HTTP response;
   * rejects with CenterUnreachableError when no complete response was received, when the
   * total timeout elapses (including slow trickling bodies), or when `signal` aborts.
   *
   * The timeout is a deadline for the whole request, not a socket idle timeout.
   */
  async post(
    pat: string,
    suffix: string,
    query: URLSearchParams | undefined,
    body: unknown,
    requestId: string,
    signal?: AbortSignal,
  ): Promise<McpCenterResponse> {
    const url = new URL(this.baseUrl.toString());
    url.pathname = joinUrlPath(url.pathname, suffix);
    url.search = query !== undefined && query.toString().length > 0 ? query.toString() : '';
    url.hash = '';
    const bodyBuffer =
      body === undefined ? undefined : Buffer.from(JSON.stringify(body), 'utf8');
    const headers: Record<string, string> = {
      Accept: 'application/json',
      'X-Request-Id': requestId,
      Authorization: `Bearer ${pat}`,
    };
    if (bodyBuffer !== undefined) {
      headers['Content-Type'] = 'application/json';
      headers['Content-Length'] = String(bodyBuffer.length);
    }

    return await new Promise<McpCenterResponse>((resolvePromise, reject) => {
      let settled = false;
      let timer: NodeJS.Timeout | undefined;
      let req: ReturnType<typeof https.request> | undefined;
      const cleanup = () => {
        if (timer !== undefined) {
          clearTimeout(timer);
          timer = undefined;
        }
        signal?.removeEventListener('abort', onAbort);
      };
      const finish = (fn: () => void) => {
        if (settled) return;
        settled = true;
        cleanup();
        fn();
      };
      const fail = () => finish(() => reject(new CenterUnreachableError()));
      const onAbort = () => {
        if (settled) return;
        req?.destroy(Object.assign(new Error('center request aborted'), { code: 'ABORT_ERR' }));
        fail();
      };
      if (signal?.aborted) {
        fail();
        return;
      }
      try {
        req = https.request(
          url,
          {
            method: 'POST',
            agent: false,
            ca: this.ca,
            minVersion: 'TLSv1.2',
            headers,
          },
          (res) => {
            const chunks: Buffer[] = [];
            let size = 0;
            const onData = (chunk: Buffer) => {
              size += chunk.length;
              if (size > MAX_CENTER_RESPONSE_BYTES) {
                res.destroy();
                fail();
                return;
              }
              chunks.push(chunk);
            };
            res.on('data', onData);
            res.on('error', fail);
            res.on('aborted', fail);
            res.on('close', () => {
              if (!res.complete) fail();
            });
            res.on('end', () => {
              if (!res.complete) {
                fail();
                return;
              }
              const rawXRequestId = headerString(res.headers, 'x-request-id')?.trim();
              finish(() =>
                resolvePromise({
                  status: res.statusCode ?? 0,
                  body: Buffer.concat(chunks),
                  contentType: headerString(res.headers, 'content-type'),
                  xRequestId:
                    rawXRequestId !== undefined && validRequestId(rawXRequestId) ? rawXRequestId : undefined,
                }),
              );
            });
          },
        );
      } catch {
        fail();
        return;
      }
      timer = setTimeout(() => {
        req?.destroy(Object.assign(new Error('center request timed out'), { code: 'ETIMEDOUT' }));
        fail();
      }, this.timeoutMs);
      timer.unref?.();
      signal?.addEventListener('abort', onAbort, { once: true });
      req.on('error', fail);
      req.on('close', () => {
        if (!settled) fail();
      });
      req.end(bodyBuffer);
    });
  }
}

/** Parse a strict center problem+json response; returns null for anything malformed. */
export function parseCenterProblem(res: McpCenterResponse): CenterProblem | null {
  if (res.status < 400 || res.status > 599) return null;
  const mediaType = (res.contentType ?? '').split(';')[0].trim().toLowerCase();
  if (mediaType !== 'application/problem+json') return null;
  const text = decodeUtf8Fatal(res.body);
  if (text === undefined) return null;
  let raw: unknown;
  try {
    raw = JSON.parse(text);
  } catch {
    return null;
  }
  if (!isPlainObject(raw)) return null;
  if (
    typeof raw.type !== 'string' ||
    typeof raw.title !== 'string' ||
    typeof raw.status !== 'number' ||
    !Number.isInteger(raw.status) ||
    typeof raw.code !== 'string' ||
    typeof raw.request_id !== 'string'
  ) {
    return null;
  }
  if (!MCP_CODE_PATTERN.test(raw.code)) return null;
  if (raw.type !== `urn:feedstock:error:${raw.code}`) return null;
  if (raw.title.length === 0 || raw.request_id.length === 0) return null;
  if (raw.status < 400 || raw.status > 599) return null;
  if (raw.detail !== undefined && raw.detail !== null && typeof raw.detail !== 'string') return null;
  return {
    code: raw.code,
    title: raw.title,
    status: raw.status,
    ...(typeof raw.detail === 'string' ? { detail: raw.detail } : {}),
    requestId: raw.request_id,
  };
}

/** Safe tool message from a validated center problem: detail, else title, else fallback. */
export function safeProblemMessage(problem: CenterProblem): string {
  const fallback = safeMessageForCode(problem.code);
  if (typeof problem.detail === 'string' && problem.detail.trim().length > 0) {
    return sanitizeMessage(problem.detail, fallback);
  }
  if (problem.title.trim().length > 0) return sanitizeMessage(problem.title, fallback);
  return fallback;
}

/** Prefer problem.request_id, then response X-Request-Id, then the caller's request id. */
export function preferredRequestId(
  problem: CenterProblem | null,
  res: McpCenterResponse | null,
  fallback: string,
): string {
  if (problem !== null && validRequestId(problem.requestId)) return problem.requestId;
  if (res !== null && res.xRequestId !== undefined && validRequestId(res.xRequestId)) return res.xRequestId;
  return fallback;
}

/** Map a non-success center response to a tool error (problem passthrough or invalid response). */
export function toolFailureFromCenter(res: McpCenterResponse, fallbackRid: string): ToolError {
  const problem = parseCenterProblem(res);
  if (problem !== null) {
    return {
      code: problem.code,
      message: safeProblemMessage(problem),
      request_id: preferredRequestId(problem, res, fallbackRid),
    };
  }
  return { code: 'mcp.center_invalid_response', request_id: preferredRequestId(null, res, fallbackRid) };
}

/** Decode a center JSON object strictly; returns undefined on invalid UTF-8/JSON or non-object. */
export function decodeCenterObject(body: Buffer): Record<string, unknown> | undefined {
  const text = decodeUtf8Fatal(body);
  if (text === undefined) return undefined;
  let raw: unknown;
  try {
    raw = JSON.parse(text);
  } catch {
    return undefined;
  }
  return isPlainObject(raw) ? raw : undefined;
}

/** Parse the current user id from a 200 /auth/me response (non-zero UUID, normalized). */
export function parseUserResponse(body: Buffer): string | undefined {
  const doc = decodeCenterObject(body);
  if (doc === undefined || typeof doc.user_id !== 'string') return undefined;
  return normalizeUuid(doc.user_id);
}

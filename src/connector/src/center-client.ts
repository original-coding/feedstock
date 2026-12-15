// Minimal HTTPS client for the center's connector protocol endpoints.
// Uses only Node built-ins. Non-2xx responses are returned to the caller for
// problem mapping; transport/TLS/timeout failures raise CenterUnavailableError.

import { readFileSync } from 'node:fs';
import https from 'node:https';
import type { Heartbeat, RedemptionRequest, SnapshotManifest } from './types';

export const HEARTBEAT_TIMEOUT_MS = 10_000;
export const REDEEM_TIMEOUT_MS = 15_000;
export const INGEST_TIMEOUT_MS = 60_000;
const MAX_RESPONSE_BYTES = 8 * 1024 * 1024;

export class CenterUnavailableError extends Error {
  readonly code?: string;

  constructor(message: string, code?: string) {
    super(message);
    this.name = 'CenterUnavailableError';
    this.code = code;
  }
}

export interface CenterResponse {
  status: number;
  bodyText: string;
}

export interface CenterClientOptions {
  centerUrl: string;
  caCertFile?: string;
  credential: string;
  heartbeatTimeoutMs?: number;
  redeemTimeoutMs?: number;
  ingestTimeoutMs?: number;
}

function joinUrlPath(basePath: string, suffix: string): string {
  const prefix = basePath === '/' ? '' : basePath.replace(/\/+$/, '');
  return prefix + suffix;
}

function errorCode(err: unknown): string | undefined {
  if (err && typeof err === 'object') {
    const code = (err as { code?: unknown }).code;
    if (typeof code === 'string') return code;
  }
  return undefined;
}

export class CenterClient {
  private readonly baseUrl: URL;
  private readonly ca?: Buffer;
  private readonly credential: string;
  private readonly heartbeatTimeoutMs: number;
  private readonly redeemTimeoutMs: number;
  private readonly ingestTimeoutMs: number;

  constructor(options: CenterClientOptions) {
    this.baseUrl = new URL(options.centerUrl);
    this.credential = options.credential;
    this.ca = options.caCertFile !== undefined ? readFileSync(options.caCertFile) : undefined;
    this.heartbeatTimeoutMs = options.heartbeatTimeoutMs ?? HEARTBEAT_TIMEOUT_MS;
    this.redeemTimeoutMs = options.redeemTimeoutMs ?? REDEEM_TIMEOUT_MS;
    this.ingestTimeoutMs = options.ingestTimeoutMs ?? INGEST_TIMEOUT_MS;
  }

  async heartbeat(body: Heartbeat, requestId: string): Promise<CenterResponse> {
    return this.post('/api/v1/connector/heartbeat', body, requestId, {
      'X-Feedstock-Connector-Token': this.credential,
    }, this.heartbeatTimeoutMs);
  }

  async ingest(manifest: SnapshotManifest, pat: string, requestId: string): Promise<CenterResponse> {
    return this.post('/api/v1/connector/ingest', manifest, requestId, {
      Authorization: `Bearer ${pat}`,
      'X-Feedstock-Connector-Token': this.credential,
    }, this.ingestTimeoutMs);
  }

  async redeem(request: RedemptionRequest, requestId: string): Promise<CenterResponse> {
    return this.post('/api/v1/connector/tickets/redeem', request, requestId, {
      'X-Feedstock-Connector-Token': this.credential,
    }, this.redeemTimeoutMs);
  }

  private async post(
    suffix: string,
    payload: unknown,
    requestId: string,
    headers: Record<string, string>,
    timeoutMs: number,
  ): Promise<CenterResponse> {
    const url = new URL(this.baseUrl.toString());
    url.pathname = joinUrlPath(url.pathname, suffix);
    url.search = '';
    url.hash = '';
    const body = Buffer.from(JSON.stringify(payload), 'utf8');

    return await new Promise<CenterResponse>((resolvePromise, reject) => {
      let settled = false;
      const finish = (fn: () => void) => {
        if (settled) return;
        settled = true;
        fn();
      };
      const fail = (err: unknown) => {
        finish(() => {
          const code = errorCode(err);
          if (err instanceof CenterUnavailableError) reject(err);
          else reject(new CenterUnavailableError('center request failed', code));
        });
      };
      let req: ReturnType<typeof https.request>;
      try {
        req = https.request(
          url,
          {
            method: 'POST',
            agent: false,
            ca: this.ca,
            headers: {
              'Content-Type': 'application/json',
              'Accept': 'application/json',
              'Content-Length': String(body.length),
              'X-Request-Id': requestId,
              ...headers,
            },
          },
          (res) => {
            const chunks: Buffer[] = [];
            let size = 0;
            res.on('data', (chunk: Buffer) => {
              size += chunk.length;
              if (size > MAX_RESPONSE_BYTES) {
                res.destroy();
                fail(new CenterUnavailableError('center response is too large'));
                return;
              }
              chunks.push(chunk);
            });
            res.on('error', (err) => fail(err));
            res.on('end', () => {
              finish(() =>
                resolvePromise({
                  status: res.statusCode ?? 0,
                  bodyText: Buffer.concat(chunks).toString('utf8'),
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
      req.end(body);
    });
  }
}

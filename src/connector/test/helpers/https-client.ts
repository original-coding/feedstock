// Tiny HTTPS/HTTP clients for tests (HTTPS verifies the connector's certificate against the test CA).

import http from 'node:http';
import https from 'node:https';
import { isIP } from 'node:net';
import type { IncomingHttpHeaders } from 'node:http';

export interface HttpResult {
  status: number;
  headers: IncomingHttpHeaders;
  body: Buffer;
  text: string;
  json: any;
}

export interface HttpsRequestOptions {
  method?: string;
  headers?: Record<string, string>;
  body?: string | Buffer;
  ca: string | Buffer;
  timeoutMs?: number;
  /** Override the TCP connect address while keeping the URL host for Host/SNI (unused by default). */
  connectHost?: string;
  connectPort?: number;
  /** Send the body with chunked transfer encoding (no Content-Length header). */
  chunked?: boolean;
}

export function headerValue(
  headers: IncomingHttpHeaders,
  name: string,
): string | undefined {
  const value = headers[name.toLowerCase()];
  if (Array.isArray(value)) return value[0];
  return value;
}

export async function httpsRequest(url: string, options: HttpsRequestOptions): Promise<HttpResult> {
  const parsed = new URL(url);
  const body = options.body === undefined ? undefined : Buffer.isBuffer(options.body) ? options.body : Buffer.from(options.body, 'utf8');
  const headers: Record<string, string> = {
    ...(options.headers ?? {}),
  };
  if (
    body !== undefined &&
    options.chunked !== true &&
    headers['Content-Length'] === undefined &&
    headers['content-length'] === undefined
  ) {
    headers['Content-Length'] = String(body.length);
  }
  return await new Promise<HttpResult>((resolvePromise, reject) => {
    const req = https.request(
      {
        hostname: options.connectHost ?? parsed.hostname,
        port: options.connectPort ?? (parsed.port ? Number(parsed.port) : 443),
        path: parsed.pathname + parsed.search,
        method: options.method ?? 'GET',
        headers,
        ca: options.ca,
        agent: false,
        ...(isIP(parsed.hostname) === 0 ? { servername: parsed.hostname } : {}),
      },
      (res) => {
        const chunks: Buffer[] = [];
        res.on('data', (chunk: Buffer) => chunks.push(chunk));
        res.on('error', reject);
        res.on('end', () => {
          const buf = Buffer.concat(chunks);
          const text = buf.toString('utf8');
          let json: any;
          try {
            json = text.length > 0 ? JSON.parse(text) : undefined;
          } catch {
            json = undefined;
          }
          resolvePromise({ status: res.statusCode ?? 0, headers: res.headers, body: buf, text, json });
        });
      },
    );
    req.setTimeout(options.timeoutMs ?? 30_000, () => {
      req.destroy(Object.assign(new Error('request timed out'), { code: 'ETIMEDOUT' }));
    });
    req.on('error', reject);
    if (body !== undefined) {
      if (options.chunked === true) {
        for (let offset = 0; offset < body.length; offset += 64 * 1024) {
          req.write(body.subarray(offset, offset + 64 * 1024));
        }
      } else {
        req.write(body);
      }
    }
    req.end();
  });
}

export interface HttpRequestOptions {
  method?: string;
  headers?: Record<string, string>;
  body?: string | Buffer;
  timeoutMs?: number;
  /** Send the body with chunked transfer encoding (no Content-Length header). */
  chunked?: boolean;
  /** Let Node derive the Host header from the URL (default true). Set false to omit Host. */
  setHost?: boolean;
}

/** Plain HTTP client used by the local MCP HTTP loopback endpoint tests. */
export async function httpRequest(url: string, options: HttpRequestOptions = {}): Promise<HttpResult> {
  const parsed = new URL(url);
  const body = options.body === undefined ? undefined : Buffer.isBuffer(options.body) ? options.body : Buffer.from(options.body, 'utf8');
  const headers: Record<string, string> = {
    ...(options.headers ?? {}),
  };
  if (
    body !== undefined &&
    options.chunked !== true &&
    headers['Content-Length'] === undefined &&
    headers['content-length'] === undefined
  ) {
    headers['Content-Length'] = String(body.length);
  }
  return await new Promise<HttpResult>((resolvePromise, reject) => {
    const req = http.request(
      {
        hostname: parsed.hostname,
        port: parsed.port ? Number(parsed.port) : 80,
        path: parsed.pathname + parsed.search,
        method: options.method ?? 'GET',
        headers,
        agent: false,
        ...(options.setHost === false ? { setHost: false } : {}),
      },
      (res) => {
        const chunks: Buffer[] = [];
        res.on('data', (chunk: Buffer) => chunks.push(chunk));
        res.on('error', reject);
        res.on('end', () => {
          const buf = Buffer.concat(chunks);
          const text = buf.toString('utf8');
          let json: any;
          try {
            json = text.length > 0 ? JSON.parse(text) : undefined;
          } catch {
            json = undefined;
          }
          resolvePromise({ status: res.statusCode ?? 0, headers: res.headers, body: buf, text, json });
        });
      },
    );
    req.setTimeout(options.timeoutMs ?? 30_000, () => {
      req.destroy(Object.assign(new Error('request timed out'), { code: 'ETIMEDOUT' }));
    });
    req.on('error', reject);
    if (body !== undefined) {
      if (options.chunked === true) {
        for (let offset = 0; offset < body.length; offset += 64 * 1024) {
          req.write(body.subarray(offset, offset + 64 * 1024));
        }
      } else {
        req.write(body);
      }
    }
    req.end();
  });
}

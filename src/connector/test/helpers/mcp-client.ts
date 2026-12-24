// Test helpers for the connector-hosted local MCP endpoint (POST /mcp on the HTTP loopback port).

import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { headerValue, type HttpResult } from './https-client';
import { TEST_PAT, type Stack } from './stack';
import { REPO_ROOT } from './tmp';

export const MCP_PATH = '/mcp';

export interface McpContract {
  server: any;
  tools: any;
  errors: any;
}

export function loadMcpContract(): McpContract {
  const dir = join(REPO_ROOT, 'spec', 'mcp');
  return {
    server: JSON.parse(readFileSync(join(dir, 'server.json'), 'utf8')),
    tools: JSON.parse(readFileSync(join(dir, 'tools.json'), 'utf8')),
    errors: JSON.parse(readFileSync(join(dir, 'errors.json'), 'utf8')),
  };
}

export interface McpPostOptions {
  /** PAT used for Authorization; default TEST_PAT; null omits the header. */
  pat?: string | null;
  /** Raw Authorization value override (takes precedence over pat). */
  authorization?: string | null;
  /** MCP-Protocol-Version; default '2025-11-25'; null omits the header. */
  protocolVersion?: string | null;
  /** Origin header value; undefined/null omits it. */
  origin?: string | null;
  /** Accept header; default 'application/json, text/event-stream'; null omits it. */
  accept?: string | null;
  /** Content-Type header; default 'application/json'; null omits it. */
  contentType?: string | null;
  headers?: Record<string, string>;
  method?: string;
  /** Exact Host header override (default 127.0.0.1:<mcp_port>). */
  host?: string;
  /** Omit the Host header entirely. */
  omitHost?: boolean;
  rawBody?: string | Buffer;
  /** Send the body with chunked transfer encoding. */
  chunked?: boolean;
}

function authHeader(options: McpPostOptions): string | null {
  if (options.authorization !== undefined) return options.authorization;
  if (options.pat === null) return null;
  return `Bearer ${options.pat ?? TEST_PAT}`;
}

export async function postMcp(
  stack: Stack,
  payload: unknown,
  options: McpPostOptions = {},
): Promise<HttpResult> {
  const headers: Record<string, string> = {};
  const contentType = options.contentType === undefined ? 'application/json' : options.contentType;
  if (contentType !== null) headers['Content-Type'] = contentType;
  const accept = options.accept === undefined ? 'application/json, text/event-stream' : options.accept;
  if (accept !== null) headers['Accept'] = accept;
  const auth = authHeader(options);
  if (auth !== null) headers['Authorization'] = auth;
  const protocolVersion = options.protocolVersion === undefined ? '2025-11-25' : options.protocolVersion;
  if (protocolVersion !== null) headers['MCP-Protocol-Version'] = protocolVersion;
  if (options.origin !== undefined && options.origin !== null) headers['Origin'] = options.origin;
  Object.assign(headers, options.headers ?? {});

  let body: string | Buffer | undefined;
  if (options.rawBody !== undefined) {
    body = options.rawBody;
  } else if (typeof payload === 'string' || Buffer.isBuffer(payload)) {
    body = payload;
  } else if (payload !== undefined) {
    body = JSON.stringify(payload);
  }
  return stack.mcpRequest(MCP_PATH, {
    method: options.method ?? 'POST',
    headers,
    body,
    host: options.host,
    chunked: options.chunked,
    omitHost: options.omitHost,
  });
}

export function initializeRequest(protocolVersion = '2025-11-25', id: string | number = 1): Record<string, unknown> {
  return {
    jsonrpc: '2.0',
    id,
    method: 'initialize',
    params: {
      protocolVersion,
      capabilities: {},
      clientInfo: { name: 'example-agent', title: 'Example Agent', version: '1.0.0' },
    },
  };
}

export interface McpToolOptions extends McpPostOptions {
  id?: string | number;
}

export async function callTool(
  stack: Stack,
  name: string,
  args?: unknown,
  options: McpToolOptions = {},
): Promise<HttpResult> {
  const params: Record<string, unknown> = { name };
  if (args !== undefined) params.arguments = args;
  return postMcp(
    stack,
    { jsonrpc: '2.0', id: options.id ?? 1, method: 'tools/call', params },
    options,
  );
}

export function expectProblem(
  res: HttpResult,
  status: number,
  code: string,
  options: { wwwAuth?: boolean } = {},
): any {
  assert.equal(res.status, status, `expected HTTP ${status} (${code}), got ${res.status}: ${res.text.slice(0, 300)}`);
  assert.equal(headerValue(res.headers, 'content-type'), 'application/problem+json');
  assert.equal(headerValue(res.headers, 'cache-control'), 'no-store');
  const rid = headerValue(res.headers, 'x-request-id');
  assert.ok(rid, 'problem responses must carry X-Request-Id');
  assert.ok(res.json && typeof res.json === 'object', 'problem response must be a JSON object');
  assert.equal(res.json.status, status);
  assert.equal(res.json.code, code);
  assert.equal(res.json.type, `urn:feedstock:error:${code}`);
  assert.equal(res.json.request_id, rid);
  assert.equal(res.json.instance, rid);
  assert.ok(typeof res.json.title === 'string' && res.json.title.length > 0, 'problem must carry a title');
  if (code === 'access.denied' || code === 'resource.not_found') {
    assert.equal(headerValue(res.headers, 'www-authenticate'), undefined);
  }
  if (options.wwwAuth) {
    assert.match(headerValue(res.headers, 'www-authenticate') ?? '', /^Bearer\b/);
  }
  for (const name of Object.keys(res.headers)) {
    assert.equal(name.startsWith('access-control-'), false, `MCP must not emit CORS header ${name}`);
  }
  return res.json;
}

export function expectJsonRpc(res: HttpResult, status = 200): any {
  assert.equal(res.status, status, `expected HTTP ${status}, got ${res.status}: ${res.text.slice(0, 300)}`);
  assert.equal(headerValue(res.headers, 'content-type'), 'application/json');
  assert.ok(headerValue(res.headers, 'x-request-id'), 'JSON-RPC responses must carry X-Request-Id');
  assert.equal(headerValue(res.headers, 'cache-control'), 'no-store');
  assert.equal(headerValue(res.headers, 'mcp-session-id'), undefined, 'MCP must not issue a session id');
  for (const name of Object.keys(res.headers)) {
    assert.equal(name.startsWith('access-control-'), false, `MCP must not emit CORS header ${name}`);
  }
  assert.ok(res.json && typeof res.json === 'object' && !Array.isArray(res.json), 'response must be a JSON object');
  assert.equal(res.json.jsonrpc, '2.0');
  return res.json;
}

export function toolErrorText(res: HttpResult): { code: string; message: string; request_id: string } {
  const result = res.json?.result;
  assert.ok(result && result.isError === true, `expected tool error result, got: ${res.text.slice(0, 400)}`);
  assert.equal('structuredContent' in result, false, 'tool error must not carry structuredContent');
  assert.equal(result.content.length, 1);
  assert.equal(result.content[0].type, 'text');
  return JSON.parse(result.content[0].text);
}

export function structuredContent(res: HttpResult): any {
  const result = res.json?.result;
  assert.ok(result && result.isError === false, `expected tool success, got: ${res.text.slice(0, 400)}`);
  assert.equal(result.content.length, 1);
  assert.equal(result.content[0].type, 'text');
  assert.deepEqual(JSON.parse(result.content[0].text), result.structuredContent, 'content[0].text must equal structuredContent');
  return result.structuredContent;
}

/** Center requests other than the connector's background heartbeat. */
export function mcpCenterRequests(stack: Stack): Stack['center']['requests'] {
  return stack.center.requests.filter((r) => r.path.split('?')[0] !== '/api/v1/connector/heartbeat');
}

/** First non-loopback IPv4 of this host (certs include it in SANs); undefined when none exists. */
export function nonLoopbackIPv4(certs: { localIPv4: string[] }): string | undefined {
  return certs.localIPv4[0];
}

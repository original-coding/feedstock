// Connector-hosted local MCP endpoint: POST /mcp on the dedicated HTTP loopback port
// (127.0.0.1:<mcp_listen_port>). Streamable HTTP, stateless, no session/SSE/CORS; the
// direct TCP peer must be loopback and the Host header must name the local MCP port;
// every request is authenticated against the connector PAT file before JSON-RPC dispatch.
// Path routing (only /mcp; other paths 404) happens in mcp-http.ts before this handler.

import { createHash, timingSafeEqual } from 'node:crypto';
import type { IncomingMessage, ServerResponse } from 'node:http';
import { TextDecoder } from 'node:util';
import type { ConnectorConfig } from './config';
import { errorMeta, type Logger } from './logger';
import { McpCenterClient } from './mcp-center';
import {
  initializeResultFor,
  isAllowedMcpHost,
  isSupportedProtocolVersion,
  MCP_CODE_PATTERN,
  MCP_ENDPOINT_DETAILS,
  MCP_MAX_BEARER_LENGTH,
  MCP_MAX_BODY_BYTES,
  MCP_PROTOCOL_VERSIONS,
  MCP_TOOL_BY_NAME,
  MCP_TOOLS,
  MCP_WWW_AUTHENTICATE,
  safeMessageForCode,
  sanitizeMessage,
  validRequestId,
  type ToolError,
} from './mcp-contract';
import { executeTool, type ToolExecutionResult } from './mcp-tools';
import { connectorPatFilePath, readConnectorPatFile } from './pat-file';
import { ProblemError } from './problem';
import { generateRequestId } from './request-id';
import { isLoopbackPeer } from './validation';

function problem(
  status: number,
  code: string,
  detail: string,
  headers?: Record<string, string>,
): ProblemError {
  return new ProblemError({ status, code, detail, ...(headers !== undefined ? { headers } : {}) });
}

function rawHeaderValues(req: IncomingMessage, lowerName: string): string[] {
  const values: string[] = [];
  for (let i = 0; i + 1 < req.rawHeaders.length; i += 2) {
    if (req.rawHeaders[i].toLowerCase() === lowerName) values.push(req.rawHeaders[i + 1]);
  }
  return values;
}

function firstHeader(req: IncomingMessage, lowerName: string): string | undefined {
  return rawHeaderValues(req, lowerName)[0];
}

function safeEqual(a: string, b: string): boolean {
  const ha = createHash('sha256').update(a, 'utf8').digest();
  const hb = createHash('sha256').update(b, 'utf8').digest();
  return timingSafeEqual(ha, hb);
}

/** Parse `Authorization: Bearer <token>` per the MCP endpoint contract. */
export function parseBearerAuthorization(
  raw: string | undefined,
): { token: string } | { error: 'auth.login_required' | 'auth.token_invalid' } {
  const value = raw === undefined ? '' : raw.trim();
  if (value.length === 0) return { error: 'auth.login_required' };
  const scheme = 'Bearer';
  if (value.length < scheme.length || value.slice(0, scheme.length).toLowerCase() !== 'bearer') {
    return { error: 'auth.token_invalid' };
  }
  const rest = value.slice(scheme.length);
  if (rest.length === 0 || (rest[0] !== ' ' && rest[0] !== '\t')) return { error: 'auth.token_invalid' };
  const token = rest.replace(/^[ \t]+/, '');
  if (token.length === 0 || /[ \t\r\n]/.test(token)) return { error: 'auth.token_invalid' };
  if (Buffer.byteLength(token, 'utf8') > MCP_MAX_BEARER_LENGTH) return { error: 'auth.token_invalid' };
  return { token };
}

interface ParsedMediaType {
  type: string;
  params: Map<string, string>;
}

function parseMediaType(raw: string): ParsedMediaType | undefined {
  const segments = raw.split(';');
  const type = (segments[0] ?? '').trim().toLowerCase();
  if (!/^[a-z0-9!#$&^_.+-]+\/[a-z0-9!#$&^_.+-]+$/.test(type)) return undefined;
  const params = new Map<string, string>();
  for (const segment of segments.slice(1)) {
    const trimmed = segment.trim();
    if (trimmed.length === 0) continue;
    const eq = trimmed.indexOf('=');
    if (eq <= 0) return undefined;
    const key = trimmed.slice(0, eq).trim().toLowerCase();
    let value = trimmed.slice(eq + 1).trim();
    if (value.startsWith('"')) {
      if (value.length < 2 || !value.endsWith('"')) return undefined;
      value = value.slice(1, -1).replace(/\\(.)/g, '$1');
    }
    if (!/^[a-z0-9!#$%&'*+.^_`|~-]+$/.test(key)) return undefined;
    params.set(key, value);
  }
  return { type, params };
}

function validRequestContentType(raw: string | undefined): boolean {
  if (raw === undefined || raw.trim().length === 0) return false;
  const parsed = parseMediaType(raw);
  if (parsed === undefined || parsed.type !== 'application/json') return false;
  const charset = parsed.params.get('charset');
  if (charset !== undefined && charset.trim().toLowerCase() !== 'utf-8') return false;
  return true;
}

/** Whether the Accept headers make `application/json` acceptable (most specific match wins). */
export function acceptsJson(values: readonly string[]): boolean {
  if (values.length === 0) return false;
  let bestSpecificity = -1;
  let bestQ = 0;
  let found = false;
  for (const header of values) {
    for (const part of header.split(',')) {
      const trimmed = part.trim();
      if (trimmed.length === 0) continue;
      const segments = trimmed.split(';');
      const mediaRange = (segments[0] ?? '').trim().toLowerCase();
      const slash = mediaRange.indexOf('/');
      if (slash <= 0 || slash === mediaRange.length - 1) continue;
      const type = mediaRange.slice(0, slash);
      const subtype = mediaRange.slice(slash + 1);
      let specificity = -1;
      if (type === 'application' && subtype === 'json') specificity = 2;
      else if (type === 'application' && subtype === '*') specificity = 1;
      else if (type === '*' && subtype === '*') specificity = 0;
      if (specificity < 0) continue;
      let q = 1;
      let valid = true;
      for (const param of segments.slice(1)) {
        const entry = param.trim();
        if (entry.length === 0) continue;
        const eq = entry.indexOf('=');
        if (eq > 0) {
          const key = entry.slice(0, eq).trim().toLowerCase();
          if (key === 'q') {
            const parsedQ = Number(entry.slice(eq + 1).trim());
            if (!Number.isFinite(parsedQ) || parsedQ < 0 || parsedQ > 1) {
              valid = false;
              break;
            }
            q = parsedQ;
          }
        }
      }
      if (!valid) continue;
      if (!found || specificity > bestSpecificity || (specificity === bestSpecificity && q > bestQ)) {
        found = true;
        bestSpecificity = specificity;
        bestQ = q;
      }
    }
  }
  return found && bestQ > 0;
}

function acceptableContentEncoding(values: readonly string[]): boolean {
  if (values.length === 0) return true;
  return values.every((value) => value.trim().toLowerCase() === 'identity');
}

function contentLengthTooLarge(req: IncomingMessage): boolean {
  const raw = req.headers['content-length'];
  const value = Array.isArray(raw) ? raw[0] : raw;
  if (value === undefined || !/^\d+$/.test(value.trim())) return false;
  const length = Number(value.trim());
  return Number.isFinite(length) && length > MCP_MAX_BODY_BYTES;
}

class BodyTooLargeError extends Error {
  constructor() {
    super('request body is too large');
    this.name = 'BodyTooLargeError';
  }
}

function readBodyLimited(req: IncomingMessage, limit: number): Promise<Buffer> {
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

type RpcId = string | number;

interface RpcEnvelope {
  hasId: boolean;
  id?: RpcId;
  method: string;
  paramsPresent: boolean;
  params?: unknown;
}

interface RpcError {
  code: number;
  message: string;
  data?: unknown;
}

const RPC_PARSE_ERROR = -32700;
const RPC_INVALID_REQUEST = -32600;
const RPC_METHOD_NOT_FOUND = -32601;
const RPC_INVALID_PARAMS = -32602;
const RPC_INTERNAL_ERROR = -32603;

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function decodeUtf8Fatal(buffer: Buffer): string | undefined {
  try {
    return new TextDecoder('utf-8', { fatal: true }).decode(buffer);
  } catch {
    return undefined;
  }
}

function parseEnvelope(
  raw: Buffer,
): { envelope: RpcEnvelope } | { error: RpcError; id: RpcId | null } {
  const text = decodeUtf8Fatal(raw);
  if (text === undefined) return { error: { code: RPC_PARSE_ERROR, message: 'Parse error' }, id: null };
  const trimmed = text.trim();
  if (trimmed.length === 0) return { error: { code: RPC_PARSE_ERROR, message: 'Parse error' }, id: null };
  let parsed: unknown;
  try {
    parsed = JSON.parse(trimmed);
  } catch {
    return { error: { code: RPC_PARSE_ERROR, message: 'Parse error' }, id: null };
  }
  if (!isPlainObject(parsed)) {
    return { error: { code: RPC_INVALID_REQUEST, message: 'Invalid Request' }, id: null };
  }

  let hasId = false;
  let id: RpcId | undefined;
  if ('id' in parsed) {
    const candidate = parsed.id;
    const validId =
      typeof candidate === 'string' ||
      (typeof candidate === 'number' && Number.isSafeInteger(candidate));
    if (!validId) {
      return { error: { code: RPC_INVALID_REQUEST, message: 'Invalid Request' }, id: null };
    }
    hasId = true;
    id = candidate as RpcId;
  }
  const echoId: RpcId | null = hasId ? (id as RpcId) : null;

  if (parsed.jsonrpc !== '2.0') {
    return { error: { code: RPC_INVALID_REQUEST, message: 'Invalid Request' }, id: echoId };
  }
  if (typeof parsed.method !== 'string' || parsed.method.length === 0) {
    return { error: { code: RPC_INVALID_REQUEST, message: 'Invalid Request' }, id: echoId };
  }
  return {
    envelope: {
      hasId,
      ...(hasId ? { id: id as RpcId } : {}),
      method: parsed.method,
      paramsPresent: 'params' in parsed,
      ...('params' in parsed ? { params: parsed.params } : {}),
    },
  };
}

function sendJsonRpc(
  res: ServerResponse,
  status: number,
  body: unknown,
  requestId: string,
): void {
  if (res.destroyed || res.writableEnded) return;
  const text = JSON.stringify(body);
  res.writeHead(status, {
    'Content-Type': 'application/json',
    'Content-Length': String(Buffer.byteLength(text)),
    'X-Request-Id': requestId,
    'Cache-Control': 'no-store',
  });
  res.end(text);
}

function sendRpcError(
  res: ServerResponse,
  status: number,
  id: RpcId | null,
  error: RpcError,
  requestId: string,
): void {
  sendJsonRpc(res, status, { jsonrpc: '2.0', id, error }, requestId);
}

function sendNotificationAccepted(res: ServerResponse, requestId: string): void {
  if (res.destroyed || res.writableEnded) return;
  res.writeHead(202, { 'X-Request-Id': requestId, 'Cache-Control': 'no-store' });
  res.end();
}

function validateInitializeParams(env: RpcEnvelope): { protocolVersion: string } | { message: string } {
  if (!isPlainObject(env.params)) return { message: 'params must be an object' };
  const params = env.params;
  if (!('protocolVersion' in params)) return { message: 'protocolVersion is required' };
  if (typeof params.protocolVersion !== 'string') return { message: 'protocolVersion must be a string' };
  if (!('capabilities' in params)) return { message: 'capabilities is required' };
  if (!isPlainObject(params.capabilities)) return { message: 'capabilities must be an object' };
  if (!('clientInfo' in params)) return { message: 'clientInfo is required' };
  if (!isPlainObject(params.clientInfo)) return { message: 'clientInfo must be an object' };
  const clientInfo = params.clientInfo;
  if (!('name' in clientInfo)) return { message: 'clientInfo.name is required' };
  if (typeof clientInfo.name !== 'string') return { message: 'clientInfo.name must be a string' };
  if (!('version' in clientInfo)) return { message: 'clientInfo.version is required' };
  if (typeof clientInfo.version !== 'string') return { message: 'clientInfo.version must be a string' };
  if ('title' in clientInfo && typeof clientInfo.title !== 'string') {
    return { message: 'clientInfo.title must be a string' };
  }
  return { protocolVersion: params.protocolVersion };
}

function validateToolsListParams(env: RpcEnvelope): string | undefined {
  if (!env.paramsPresent) return undefined;
  if (!isPlainObject(env.params)) return 'params must be an object';
  for (const key of Object.keys(env.params).sort()) {
    if (key !== '_meta') return `unexpected field: ${key}`;
    if (!isPlainObject(env.params[key])) return '_meta must be an object';
  }
  return undefined;
}

interface ToolCallParams {
  name: string;
  arguments: Record<string, unknown>;
}

function parseToolCallParams(
  env: RpcEnvelope,
): { params: ToolCallParams } | { message: string } {
  if (!isPlainObject(env.params)) return { message: 'params must be an object' };
  const raw = env.params;
  for (const key of Object.keys(raw).sort()) {
    if (key !== 'name' && key !== 'arguments' && key !== '_meta') {
      return { message: `unexpected field: ${key}` };
    }
    if (key === '_meta' && !isPlainObject(raw[key])) return { message: '_meta must be an object' };
  }
  if (!('name' in raw)) return { message: 'name is required' };
  if (typeof raw.name !== 'string') return { message: 'name must be a string' };
  let args: Record<string, unknown> = {};
  if ('arguments' in raw) {
    if (!isPlainObject(raw.arguments)) return { message: 'arguments must be an object' };
    args = raw.arguments;
  }
  return { params: { name: raw.name, arguments: args } };
}

function normalizeToolError(err: ToolError | undefined, fallbackRid: string): { code: string; message: string; request_id: string } {
  let code = err?.code ?? '';
  let message = err?.message ?? '';
  if (!MCP_CODE_PATTERN.test(code)) {
    code = 'mcp.internal_error';
    message = '';
  }
  let requestId = err?.request_id;
  if (!validRequestId(requestId)) requestId = fallbackRid;
  if (!validRequestId(requestId)) requestId = generateRequestId();
  const fallback = safeMessageForCode(code);
  return { code, message: sanitizeMessage(message, fallback), request_id: requestId };
}

export interface McpEndpointOptions {
  config: ConnectorConfig;
  logger: Logger;
  /** Path of the loaded connector.json; its directory is `<data>` for the PAT file. */
  configPath?: string;
  /** Override the PAT file path (tests); defaults to `<data>/secrets/pat.txt`. */
  patFile?: string;
  /** Override the center client (tests); defaults to one built from the connector config. */
  center?: McpCenterClient;
}

export interface McpEndpoint {
  handle(req: IncomingMessage, res: ServerResponse, requestId: string): Promise<void>;
}

export function createMcpEndpoint(options: McpEndpointOptions): McpEndpoint {
  const { config, logger } = options;
  const center =
    options.center ??
    new McpCenterClient({ centerUrl: config.center_url, caCertFile: config.ca_cert_file });
  const patFile = options.patFile ?? connectorPatFilePath(config, options.configPath);

  async function handle(req: IncomingMessage, res: ServerResponse, requestId: string): Promise<void> {
    // Client disconnect cancels the in-flight tool call (and its center request).
    const abortController = new AbortController();
    const abortIfDisconnected = () => {
      if (!res.writableEnded) abortController.abort();
    };
    res.on('close', abortIfDisconnected);
    req.on('aborted', abortIfDisconnected);

    // 1. Local-only: direct TCP peer must be loopback; proxy headers are never trusted.
    if (!isLoopbackPeer(req.socket.remoteAddress)) {
      throw problem(403, 'access.denied', MCP_ENDPOINT_DETAILS.nonLoopback);
    }
    // 2. Host allowlist: exactly one Host header naming the current MCP port on a loopback alias.
    const hostValues = rawHeaderValues(req, 'host');
    if (hostValues.length !== 1 || !isAllowedMcpHost(hostValues[0], config.mcp_listen_port)) {
      throw problem(403, 'access.denied', MCP_ENDPOINT_DETAILS.host);
    }
    // 3. Only POST is served (no GET stream, no DELETE session, no OPTIONS preflight).
    if ((req.method ?? 'GET') !== 'POST') {
      throw problem(405, 'mcp.method_not_allowed', MCP_ENDPOINT_DETAILS.methodNotAllowed, { Allow: 'POST' });
    }
    // 4. Any Origin header is rejected; no CORS support.
    if (rawHeaderValues(req, 'origin').length > 0) {
      throw problem(403, 'access.denied', MCP_ENDPOINT_DETAILS.origin);
    }
    // 5. Media type, Accept and Content-Encoding checks.
    if (!validRequestContentType(firstHeader(req, 'content-type'))) {
      throw problem(415, 'mcp.unsupported_media_type', MCP_ENDPOINT_DETAILS.unsupportedMediaType);
    }
    if (!acceptsJson(rawHeaderValues(req, 'accept'))) {
      throw problem(406, 'mcp.not_acceptable', MCP_ENDPOINT_DETAILS.notAcceptable);
    }
    if (!acceptableContentEncoding(rawHeaderValues(req, 'content-encoding'))) {
      throw problem(415, 'mcp.unsupported_media_type', MCP_ENDPOINT_DETAILS.unsupportedMediaType);
    }
    // 6. Declared body size limit checked before auth; chunked overflow is checked while reading.
    if (contentLengthTooLarge(req)) {
      throw problem(413, 'mcp.request_too_large', MCP_ENDPOINT_DETAILS.requestTooLarge);
    }
    // 7. Authorization header presence/format, then the connector PAT file, then constant-time compare.
    const auth = parseBearerAuthorization(firstHeader(req, 'authorization'));
    if ('error' in auth) {
      const detail =
        auth.error === 'auth.login_required'
          ? MCP_ENDPOINT_DETAILS.loginRequired
          : MCP_ENDPOINT_DETAILS.tokenInvalid;
      throw problem(401, auth.error, detail, { 'WWW-Authenticate': MCP_WWW_AUTHENTICATE });
    }
    const patResult = readConnectorPatFile(patFile);
    if (!('pat' in patResult)) {
      throw problem(503, 'service.unavailable', MCP_ENDPOINT_DETAILS.patNotConfigured);
    }
    if (!safeEqual(auth.token, patResult.pat)) {
      throw problem(401, 'auth.token_invalid', MCP_ENDPOINT_DETAILS.tokenInvalid, {
        'WWW-Authenticate': MCP_WWW_AUTHENTICATE,
      });
    }

    // 8. Read the request body (≤ 1 MiB) and parse the JSON-RPC envelope.
    let rawBody: Buffer;
    try {
      rawBody = await readBodyLimited(req, MCP_MAX_BODY_BYTES);
    } catch (err) {
      if (err instanceof BodyTooLargeError) {
        throw problem(413, 'mcp.request_too_large', MCP_ENDPOINT_DETAILS.requestTooLarge);
      }
      sendRpcError(res, 400, null, { code: RPC_PARSE_ERROR, message: 'Parse error' }, requestId);
      return;
    }
    const parsed = parseEnvelope(rawBody);
    if ('error' in parsed) {
      sendRpcError(res, 400, parsed.id, parsed.error, requestId);
      return;
    }
    const env = parsed.envelope;

    // 9. MCP-Protocol-Version: required on non-initialize requests, optional but validated on initialize.
    const versionValues = rawHeaderValues(req, 'mcp-protocol-version');
    const headerPresent = versionValues.length > 0;
    const requestedVersion = headerPresent ? (versionValues[0] ?? '').trim() : '';
    const versionOk =
      env.method === 'initialize'
        ? !headerPresent || isSupportedProtocolVersion(requestedVersion)
        : headerPresent && isSupportedProtocolVersion(requestedVersion);
    if (!versionOk) {
      sendRpcError(
        res,
        400,
        env.hasId ? (env.id as RpcId) : null,
        {
          code: RPC_INVALID_PARAMS,
          message: 'Unsupported or missing MCP-Protocol-Version',
          data: { supported: [...MCP_PROTOCOL_VERSIONS], requested: headerPresent ? requestedVersion : null },
        },
        requestId,
      );
      return;
    }

    // 10. Notifications are accepted and produce no response body.
    if (!env.hasId) {
      sendNotificationAccepted(res, requestId);
      return;
    }
    const rpcId = env.id as RpcId;

    try {
      switch (env.method) {
        case 'initialize': {
          const validated = validateInitializeParams(env);
          if ('message' in validated) {
            sendRpcError(res, 200, rpcId, { code: RPC_INVALID_PARAMS, message: validated.message }, requestId);
            return;
          }
          sendJsonRpc(res, 200, { jsonrpc: '2.0', id: rpcId, result: initializeResultFor(validated.protocolVersion) }, requestId);
          return;
        }
        case 'ping': {
          sendJsonRpc(res, 200, { jsonrpc: '2.0', id: rpcId, result: {} }, requestId);
          return;
        }
        case 'tools/list': {
          const message = validateToolsListParams(env);
          if (message !== undefined) {
            sendRpcError(res, 200, rpcId, { code: RPC_INVALID_PARAMS, message }, requestId);
            return;
          }
          sendJsonRpc(res, 200, { jsonrpc: '2.0', id: rpcId, result: { tools: MCP_TOOLS } }, requestId);
          return;
        }
        case 'tools/call': {
          await handleToolsCall(res, env, rpcId, requestId, auth.token, abortController.signal);
          return;
        }
        default: {
          sendRpcError(res, 200, rpcId, { code: RPC_METHOD_NOT_FOUND, message: 'Method not found' }, requestId);
        }
      }
    } catch (err) {
      logger.error('mcp dispatch failed', { request_id: requestId, ...errorMeta(err) });
      sendRpcError(res, 200, rpcId, { code: RPC_INTERNAL_ERROR, message: 'Internal error' }, requestId);
    }
  }

  async function handleToolsCall(
    res: ServerResponse,
    env: RpcEnvelope,
    rpcId: RpcId,
    requestId: string,
    pat: string,
    signal: AbortSignal,
  ): Promise<void> {
    const parsedParams = parseToolCallParams(env);
    if ('message' in parsedParams) {
      sendRpcError(res, 200, rpcId, { code: RPC_INVALID_PARAMS, message: parsedParams.message }, requestId);
      return;
    }
    const { name, arguments: args } = parsedParams.params;
    if (!MCP_TOOL_BY_NAME.has(name)) {
      sendRpcError(res, 200, rpcId, { code: RPC_INVALID_PARAMS, message: `Unknown tool: ${name}` }, requestId);
      return;
    }
    if (signal.aborted) return;
    const startedAt = process.hrtime.bigint();
    let execution: ToolExecutionResult;
    try {
      execution = await executeTool(name, args, { pat, requestId, center, signal });
    } catch (err) {
      logger.error('mcp tool failed', { request_id: requestId, tool: name, ...errorMeta(err) });
      execution = { error: { code: 'mcp.internal_error', request_id: requestId }, requestId };
    }
    const durationMs = Math.round((Number(process.hrtime.bigint() - startedAt) / 1e6) * 1000) / 1000;

    // The client disconnected while the tool was running: the center request was cancelled and
    // no JSON-RPC response is written. Only safe metadata is logged.
    if (signal.aborted || res.destroyed || res.writableEnded) {
      logger.info('mcp tool call', { request_id: requestId, tool: name, duration_ms: durationMs });
      return;
    }

    if (execution.error !== undefined) {
      const normalized = normalizeToolError(execution.error, execution.requestId);
      logger.info('mcp tool call', {
        request_id: normalized.request_id,
        tool: name,
        code: normalized.code,
        duration_ms: durationMs,
      });
      const errorText = JSON.stringify({ code: normalized.code, message: normalized.message, request_id: normalized.request_id });
      sendJsonRpc(
        res,
        200,
        {
          jsonrpc: '2.0',
          id: rpcId,
          result: { content: [{ type: 'text', text: errorText }], isError: true },
        },
        requestId,
      );
      return;
    }

    const structured = execution.structured as Record<string, unknown>;
    logger.info('mcp tool call', {
      request_id: execution.requestId,
      tool: name,
      duration_ms: durationMs,
    });
    const text = JSON.stringify(structured);
    sendJsonRpc(
      res,
      200,
      {
        jsonrpc: '2.0',
        id: rpcId,
        result: {
          content: [{ type: 'text', text }],
          structuredContent: structured,
          isError: false,
        },
      },
      requestId,
    );
  }

  return { handle };
}

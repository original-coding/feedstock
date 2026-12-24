// Constants, embedded tool definitions, endpoint error details and safe-message
// helpers for the connector-hosted local MCP surface (spec/mcp).

import type { JsonSchema } from './mcp-schema';
import { MCP_TOOLS } from './mcp-tools-data';
import { VERSION } from './version';

export { MCP_TOOLS };

export const MCP_SERVER_NAME = 'feedstock_mcp';
export const MCP_SERVER_TITLE = 'feedstock MCP';
export const MCP_PROTOCOL_VERSIONS = ['2025-11-25', '2025-06-18'] as const;
export const MCP_DEFAULT_PROTOCOL_VERSION = '2025-11-25';

export const MCP_MAX_BODY_BYTES = 1024 * 1024;
export const MCP_MAX_PAT_BYTES = 4096;
export const MCP_MAX_BEARER_LENGTH = 4096;
export const MCP_MAX_TOOL_MESSAGE_CHARS = 512;
export const MCP_WWW_AUTHENTICATE = 'Bearer realm="feedstock-mcp"';

export const MCP_REQUEST_ID_PATTERN = /^[A-Za-z0-9_.-]{1,128}$/;
export const MCP_CODE_PATTERN = /^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$/;

export const MCP_TOOL_BY_NAME: ReadonlyMap<string, (typeof MCP_TOOLS)[number]> = new Map(
  MCP_TOOLS.map((tool) => [tool.name, tool]),
);

export function toolOutputSchema(name: string): JsonSchema | undefined {
  return MCP_TOOL_BY_NAME.get(name)?.outputSchema;
}

export function toolInputSchema(name: string): JsonSchema | undefined {
  return MCP_TOOL_BY_NAME.get(name)?.inputSchema;
}

export const MCP_LOOPBACK_HOST = '127.0.0.1';

/** Local MCP HTTP endpoint URL (loopback IPv4, independent of the connector HTTPS port). */
export function mcpEndpointUrl(mcpPort: number): string {
  return `http://${MCP_LOOPBACK_HOST}:${mcpPort}/mcp`;
}

/** Host header values accepted by the local MCP HTTP endpoint (case-insensitive, exact port). */
export function mcpAllowedHosts(mcpPort: number): readonly string[] {
  return [`127.0.0.1:${mcpPort}`, `localhost:${mcpPort}`, `[::1]:${mcpPort}`];
}

export function isAllowedMcpHost(hostHeader: string | undefined, mcpPort: number): boolean {
  if (hostHeader === undefined || hostHeader.length === 0) return false;
  return mcpAllowedHosts(mcpPort).includes(hostHeader.toLowerCase());
}

export const MCP_INSTRUCTIONS =
  'feedstock MCP 是由本机 feedstock 连接器提供的本地 MCP 服务：在本机 HTTP 回环地址 127.0.0.1 的独立端口提供（无需部署 CA），仅接受同主机回环连接与允许的 Host，使用连接器保存的数据源账户 PAT 认证，只提供受中心服务端裁决的三个工具——feedstock_search_projects（检索）、feedstock_get_project（项目详情）、feedstock_request_access（访问申请）。先检索并查看 access_status：L1 可直接取数；L2 需资源所有者批准 fetch_raw 授权，申请后查看状态，不要重复申请。MCP 不提供下载工具、不返回原文；需要下载文件时，请在本机执行 feedstock-connector-download --project-id <uuid> --file-id <uuid> --out <path>，从检索或详情结果取得 project_id 与 file_id，并指定宿主机目标文件路径。如需浏览器或其他 HTTPS 客户端信任部署 CA，可在本机运行 feedstock-connector ca trust。不要尝试自报角色、代他人申请或绕过权限；失败时按错误码与 request_id 排查。';

export interface InitializeResult {
  protocolVersion: string;
  capabilities: { tools: { listChanged: false } };
  serverInfo: { name: string; title: string; version: string };
  instructions: string;
}

export function isSupportedProtocolVersion(value: string): boolean {
  return (MCP_PROTOCOL_VERSIONS as readonly string[]).includes(value);
}

/** Build the initialize result; supported requested versions are echoed, others fall back. */
export function initializeResultFor(requested: string): InitializeResult {
  return {
    protocolVersion: isSupportedProtocolVersion(requested) ? requested : MCP_DEFAULT_PROTOCOL_VERSION,
    capabilities: { tools: { listChanged: false } },
    serverInfo: { name: MCP_SERVER_NAME, title: MCP_SERVER_TITLE, version: VERSION },
    instructions: MCP_INSTRUCTIONS,
  };
}

export const MCP_SAFE_MESSAGES: Record<string, string> = {
  'mcp.invalid_arguments': 'The tool arguments are invalid.',
  'mcp.center_unreachable': 'The center service could not be reached.',
  'mcp.center_invalid_response': 'The center returned an invalid response.',
  'mcp.internal_error': 'An internal error occurred while executing the tool.',
  'mcp.method_not_allowed': 'The HTTP method is not allowed for this endpoint.',
  'mcp.not_acceptable': 'The Accept header does not allow an application/json response.',
  'mcp.request_too_large': 'The request body exceeds the maximum allowed size.',
  'mcp.unsupported_media_type': 'The request media type or content encoding is not supported.',
};

export const MCP_ENDPOINT_DETAILS = {
  nonLoopback: 'MCP only accepts direct loopback connections.',
  host: 'The Host header is not allowed for the local MCP endpoint.',
  origin: 'Requests with an Origin header are not accepted.',
  loginRequired: 'A connector personal access token is required in Authorization: Bearer <PAT>.',
  tokenInvalid: 'The connector personal access token is invalid.',
  patNotConfigured: 'The connector PAT is not configured. Complete connector setup or write the connector PAT file.',
  methodNotAllowed: 'The HTTP method is not allowed for this endpoint.',
  notAcceptable: 'The Accept header does not allow an application/json response.',
  unsupportedMediaType: 'The request media type or content encoding is not supported.',
  requestTooLarge: 'The request body exceeds the maximum allowed size.',
} as const;

export interface ToolError {
  code: string;
  message?: string;
  request_id?: string;
}

export function validRequestId(value: unknown): value is string {
  return typeof value === 'string' && MCP_REQUEST_ID_PATTERN.test(value);
}

function wellFormed(value: string): string {
  let out = '';
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code >= 0xd800 && code <= 0xdbff) {
      const next = i + 1 < value.length ? value.charCodeAt(i + 1) : 0;
      if (next >= 0xdc00 && next <= 0xdfff) {
        out += value[i] + value[i + 1];
        i += 1;
      } else {
        out += '\ufffd';
      }
    } else if (code >= 0xdc00 && code <= 0xdfff) {
      out += '\ufffd';
    } else {
      out += value[i];
    }
  }
  return out;
}

/**
 * Sanitize a center-provided message for tool errors / problem details: replace control
 * characters with spaces, trim, truncate to 512 code points and fall back when empty.
 */
export function sanitizeMessage(raw: string, fallback: string): string {
  const safeFallback = fallback.length > 0 ? fallback : 'The request failed.';
  if (typeof raw !== 'string') return safeFallback;
  const cleaned = wellFormed(raw).replace(/\p{Cc}/gu, ' ').trim();
  const codePoints = [...cleaned];
  const truncated = (codePoints.length > MCP_MAX_TOOL_MESSAGE_CHARS
    ? codePoints.slice(0, MCP_MAX_TOOL_MESSAGE_CHARS).join('')
    : cleaned
  ).trim();
  return truncated.length > 0 ? truncated : safeFallback;
}

/** Fixed safe fallback message for a tool code (local `mcp.*` codes have dedicated text). */
export function safeMessageForCode(code: string): string {
  return MCP_SAFE_MESSAGES[code] ?? 'The request failed.';
}

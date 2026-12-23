// Internal `download` command for the connector runtime.
//
// The user-facing entry is the global CLI (`feedstock-connector download ...`), which selects the
// instance and forwards to the instance control entry. The control entry invokes this module
// through `dist/cli.js download --config <data>/connector.json ...`:
//
//   - standalone / Windows: the runtime writes directly to the host target path;
//   - Linux container: the control entry runs this module inside a one-shot container writing to
//     <data>/.download-tmp/<task>/payload, then verifies and atomically copies it to the host target.
//
// Flow: project detail (file belongs to project) -> one-time fetch ticket -> direct connector fetch
// with `Authorization: Bearer <ticket>` -> SHA-256 / response header / size checks -> temp file in
// the target directory + fsync + atomic rename. The PAT is read from the instance data directory
// (`<dirname storage_dir>/secrets/pat.txt`) and is only ever sent to the center; it is never
// printed, passed to the connector, or written to the target.

import { createHash, randomBytes } from 'node:crypto';
import {
  closeSync,
  fchmodSync,
  fsyncSync,
  lstatSync,
  mkdirSync,
  openSync,
  readFileSync,
  renameSync,
  unlinkSync,
  writeSync,
  type Stats,
} from 'node:fs';
import https from 'node:https';
import type { IncomingHttpHeaders } from 'node:http';
import { dirname, isAbsolute, join, resolve } from 'node:path';
import { ConfigError, loadConfig, type ConnectorConfig } from './config';
import { defaultTitle, isProblemCode } from './problem';
import { REQUEST_ID_PATTERN, generateRequestId } from './request-id';
import { isSha256Hex, isUuid } from './validation';

export const DOWNLOAD_USAGE = `Usage:
  feedstock-connector download --project-id <uuid> --file-id <uuid> --out <目标文件路径> [--force] [--json]

下载已获授权的文件到本机指定路径（由实例控制入口调用；运行时内部命令）。

Options:
  --config <path>     连接器配置（必填；由实例控制入口传入实例数据目录的 connector.json）
  --project-id <uuid> 项目 ID（必填）
  --file-id <uuid>    文件 ID（必填；必须属于该项目且当前账户有权取数）
  --out <path>        目标文件路径（必填；相对路径按当前工作目录解析，父目录自动创建）
  --force             覆盖已存在的目标文件（只替换目标本身，不写穿符号链接）
  --json              以 JSON 输出（stdout 仅 JSON）：file_id、project_id、path、bytes、sha256、content_hash
  --help, -h          显示本帮助

Notes:
  - 下载需要连接器正在运行（一次性 ticket 由连接器核销并取数）；未完成 setup 或未运行会给出下一步提示。
  - 目标已存在、目标为目录或目标不是普通文件时失败；使用 --force 时通过同目录临时文件 + SHA-256 校验 +
    fsync + 原子重命名替换目标，失败会清理临时文件并保留旧目标。
  - 输出不包含 PAT、连接器凭据或 ticket；只有 --json 会输出结果 JSON，其余诊断写 stderr。
`;

const CENTER_TIMEOUT_MS = 15_000;
const CONNECTOR_IDLE_TIMEOUT_MS = 30_000;
const MAX_CENTER_RESPONSE_BYTES = 64 * 1024 * 1024;
const MAX_ERROR_BODY_BYTES = 1024 * 1024;
const MAX_DOWNLOAD_BYTES = 1024 * 1024 * 1024;
const MAX_PAT_FILE_BYTES = 64 * 1024;
const TEMP_PREFIX = '.feedstock-download-';

const UUID_PATTERN = /^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/;
const RFC3339_PATTERN = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;
const HEX_HASH_PATTERN = /^[0-9a-fA-F]{64}$/;

export interface DownloadResult {
  file_id: string;
  project_id: string;
  path: string;
  bytes: number;
  sha256: string;
  content_hash: string;
}

export interface DownloadIo {
  stdout: (text: string) => void;
  stderr: (text: string) => void;
  cwd?: string;
}

export interface ParsedDownloadArgs {
  configPath?: string;
  projectId?: string;
  fileId?: string;
  out?: string;
  force: boolean;
  json: boolean;
  help: boolean;
  error?: string;
}

interface DownloadContext {
  requestId: string;
}

class DownloadFailure extends Error {
  readonly code: string;
  readonly nextStep: string;
  readonly requestId?: string;

  constructor(code: string, message: string, nextStep: string, requestId?: string) {
    super(message);
    this.name = 'DownloadFailure';
    this.code = code;
    this.nextStep = nextStep;
    if (requestId !== undefined) this.requestId = requestId;
  }
}

class UsageError extends Error {
  readonly nextStep: string;

  constructor(message: string, nextStep: string) {
    super(message);
    this.name = 'UsageError';
    this.nextStep = nextStep;
  }
}

function takeValue(argv: string[], index: number, flag: string): { value?: string; next: number; error?: string } {
  const arg = argv[index];
  const eq = arg.indexOf('=');
  if (eq >= 0) {
    const value = arg.slice(eq + 1);
    if (value.length === 0) return { next: index, error: `--${flag} 需要一个非空值` };
    return { value, next: index };
  }
  const value = argv[index + 1];
  if (value === undefined || value.startsWith('--')) {
    return { next: index, error: `--${flag} 需要一个值` };
  }
  return { value, next: index + 1 };
}

export function parseDownloadArgs(argv: string[]): ParsedDownloadArgs {
  const result: ParsedDownloadArgs = { force: false, json: false, help: false };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === '--help' || arg === '-h') {
      result.help = true;
      continue;
    }
    if (arg === '--force') {
      result.force = true;
      continue;
    }
    if (arg === '--json') {
      result.json = true;
      continue;
    }
    if (arg === '--config' || arg.startsWith('--config=')) {
      const taken = takeValue(argv, i, 'config');
      if (taken.error !== undefined) return { ...result, error: taken.error };
      result.configPath = taken.value;
      i = taken.next;
      continue;
    }
    if (arg === '--project-id' || arg.startsWith('--project-id=')) {
      const taken = takeValue(argv, i, 'project-id');
      if (taken.error !== undefined) return { ...result, error: taken.error };
      result.projectId = taken.value;
      i = taken.next;
      continue;
    }
    if (arg === '--file-id' || arg.startsWith('--file-id=')) {
      const taken = takeValue(argv, i, 'file-id');
      if (taken.error !== undefined) return { ...result, error: taken.error };
      result.fileId = taken.value;
      i = taken.next;
      continue;
    }
    if (arg === '--out' || arg.startsWith('--out=')) {
      const taken = takeValue(argv, i, 'out');
      if (taken.error !== undefined) return { ...result, error: taken.error };
      result.out = taken.value;
      i = taken.next;
      continue;
    }
    return {
      ...result,
      error: arg.startsWith('-') ? `download 未知参数：${arg}` : 'download 不接受位置参数',
    };
  }
  return result;
}

function normalizeUuid(value: string): string {
  return value.toLowerCase();
}

function writeError(io: DownloadIo, message: string, nextStep: string): number {
  io.stderr(`错误：${message}\n下一步：${nextStep}\n`);
  return 1;
}

function writeUsageError(io: DownloadIo, message: string, nextStep = '运行 feedstock-connector download --help 查看用法。'): number {
  io.stderr(`错误：${message}\n下一步：${nextStep}\n`);
  return 2;
}

function nextStepForProblem(code: string): string {
  switch (code) {
    case 'auth.token_invalid':
    case 'auth.token_expired':
    case 'auth.login_required':
      return '请重新完成配置以更新数据源账户 PAT：feedstock-connector setup';
    case 'auth.forbidden':
    case 'access.denied':
      return '请确认当前账户对该项目/文件有访问权限；需要时先申请访问后重试。';
    case 'resource.not_found':
      return '请确认 --project-id 与 --file-id 是否正确，或先通过 MCP 检索/详情确认；无权限时请先申请访问。';
    case 'connector.offline':
      return '请先启动连接器：feedstock-connector start';
    case 'ticket.invalid':
    case 'ticket.expired':
    case 'ticket.used':
      return '请稍后重试；若连接器刚启动，请等待就绪：feedstock-connector status';
    case 'service.unavailable':
      return '请确认连接器正在运行并已加载最新数据；查看日志：feedstock-connector logs --lines 100';
    case 'validation.failed':
      return '请检查 --project-id/--file-id 等参数后重试：feedstock-connector download --help';
    default:
      return '请稍后重试；查看连接器日志：feedstock-connector logs --lines 100';
  }
}

function defaultNextStep(kind: 'center' | 'connector'): string {
  if (kind === 'center') return '请检查网络、中心地址与 CA 配置后重试；查看连接器日志：feedstock-connector logs --lines 100';
  return '请确认连接器正在运行：feedstock-connector start；如已运行请查看日志：feedstock-connector logs --lines 100';
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function sanitizeMessage(value: string, fallback: string): string {
  const cleaned = value
    .replace(/[\u0000-\u001f\u007f]+/g, ' ')
    .replace(/\s+/g, ' ')
    .trim();
  const text = cleaned.length > 0 ? cleaned : fallback;
  const points = Array.from(text);
  return points.length > 512 ? `${points.slice(0, 511).join('')}…` : text;
}

function headerString(headers: IncomingHttpHeaders, name: string): string | undefined {
  const value = headers[name.toLowerCase()];
  if (Array.isArray(value)) return value[0];
  return value;
}

function headerValues(headers: IncomingHttpHeaders, name: string): string[] {
  const value = headers[name.toLowerCase()];
  if (value === undefined) return [];
  return Array.isArray(value) ? value : [value];
}

// ---------------------------------------------------------------------------
// Target path rules
// ---------------------------------------------------------------------------

type TargetProblem = 'directory' | 'not_regular' | 'unreadable';

interface TargetProbe {
  exists: boolean;
  problem?: TargetProblem;
}

function inspectTarget(target: string): TargetProbe {
  let info: Stats;
  try {
    info = lstatSync(target);
  } catch (err) {
    const code = (err as NodeJS.ErrnoException).code;
    if (code === 'ENOENT' || code === 'ENOTDIR') return { exists: false };
    return { exists: true, problem: 'unreadable' };
  }
  if (info.isDirectory()) return { exists: true, problem: 'directory' };
  if (!info.isFile() && !info.isSymbolicLink()) return { exists: true, problem: 'not_regular' };
  return { exists: true };
}

function targetPathError(problem: TargetProblem | 'exists', target: string): { message: string; nextStep: string } {
  switch (problem) {
    case 'directory':
      return {
        message: `目标路径是目录，无法保存文件：${target}`,
        nextStep: '请将 --out 改为具体文件路径后重试。',
      };
    case 'not_regular':
      return {
        message: `目标路径不是普通文件：${target}`,
        nextStep: '请更换目标路径后重试（仅支持普通文件或符号链接目标）。',
      };
    case 'unreadable':
      return {
        message: `无法检查目标路径：${target}`,
        nextStep: '请检查目标路径与父目录权限后重试。',
      };
    default:
      return {
        message: `目标文件已存在：${target}`,
        nextStep: '如需覆盖请加 --force 后重试：feedstock-connector download ... --out <路径> --force',
      };
  }
}

function validateTarget(target: string, force: boolean): void {
  const probe = inspectTarget(target);
  if (probe.problem !== undefined) {
    const mapped = targetPathError(probe.problem, target);
    throw new DownloadFailure(
      probe.problem === 'directory'
        ? 'download.target_is_directory'
        : probe.problem === 'not_regular'
          ? 'download.target_not_regular'
          : 'download.write_failed',
      mapped.message,
      mapped.nextStep,
    );
  }
  if (probe.exists && !force) {
    const mapped = targetPathError('exists', target);
    throw new DownloadFailure('download.target_exists', mapped.message, mapped.nextStep);
  }
}

function validateOutValue(raw: string): string {
  if (raw.length === 0 || raw.includes('\u0000')) {
    throw new UsageError('--out 必须是非空文件路径', '请传入目标文件路径后重试：feedstock-connector download --out <路径>');
  }
  if (raw.endsWith('/') || raw.endsWith('\\') || raw === '.' || raw === '..') {
    throw new UsageError(`--out 必须是文件路径（不能是目录或以分隔符结尾）：${raw}`, '请将 --out 改为具体文件路径后重试。');
  }
  const base = raw.slice(Math.max(raw.lastIndexOf('/'), raw.lastIndexOf('\\')) + 1);
  if (base === '.' || base === '..' || base.length === 0) {
    throw new UsageError(`--out 必须是文件路径（不能是目录）：${raw}`, '请将 --out 改为具体文件路径后重试。');
  }
  return raw;
}

// ---------------------------------------------------------------------------
// PAT / config loading
// ---------------------------------------------------------------------------

const PAT_MISSING_NEXT = '请先完成配置（feedstock-connector setup），或检查数据目录下的 secrets/pat.txt。';

function readPatFile(patFile: string): string {
  let text: string;
  try {
    const info = lstatSync(patFile);
    if (!info.isFile() || info.size > MAX_PAT_FILE_BYTES) {
      throw new Error('invalid pat file');
    }
    text = readFileSync(patFile, 'utf8');
  } catch {
    throw new UsageError(`未找到可用的 PAT 文件：${patFile}`, PAT_MISSING_NEXT);
  }
  const pat = text.trim();
  if (pat.length === 0) {
    throw new UsageError(`PAT 文件内容为空：${patFile}`, PAT_MISSING_NEXT);
  }
  if (/[\s\u0000-\u001f\u007f]/.test(pat)) {
    throw new UsageError(`PAT 文件内容无效（应为单个不含空白或控制字符的令牌）：${patFile}`, PAT_MISSING_NEXT);
  }
  return pat;
}

function loadDownloadConfig(
  configPath: string,
  cwd: string,
): { config: ConnectorConfig; patFile: string; ca?: Buffer } {
  let config: ConnectorConfig;
  try {
    config = loadConfig(resolve(cwd, configPath));
  } catch (err) {
    const detail = err instanceof ConfigError ? err.message : '无法读取配置';
    throw new UsageError(`无法加载连接器配置：${detail}`, '请确认已完成 setup，或重新运行：feedstock-connector setup');
  }
  // Match the local MCP endpoint / runtime layout: <data>/secrets/pat.txt where <data> is the
  // parent of the configured storage_dir (normally `<data>/storage`).
  const dataDir = dirname(config.storage_dir);
  const patFile = join(dataDir, 'secrets', 'pat.txt');
  let ca: Buffer | undefined;
  if (config.ca_cert_file !== undefined) {
    try {
      ca = readFileSync(config.ca_cert_file);
    } catch {
      throw new UsageError(
        `无法读取 CA 证书文件：${config.ca_cert_file}`,
        '请检查配置中的 ca_cert_file，或重新运行：feedstock-connector setup',
      );
    }
  }
  return { config, patFile, ...(ca !== undefined ? { ca } : {}) };
}

// ---------------------------------------------------------------------------
// Center HTTP JSON client (strict problem parsing, no redirects, CA verified)
// ---------------------------------------------------------------------------

interface CenterJsonResponse {
  status: number;
  headers: IncomingHttpHeaders;
  body: Buffer;
  requestId?: string;
}

function requestJson(
  url: string,
  pat: string,
  requestId: string,
  ca: Buffer | undefined,
): Promise<CenterJsonResponse> {
  return new Promise<CenterJsonResponse>((resolvePromise, reject) => {
    let settled = false;
    const finish = (fn: () => void): void => {
      if (settled) return;
      settled = true;
      fn();
    };
    let req: ReturnType<typeof https.request>;
    try {
      req = https.request(
        url,
        {
          method: 'POST',
          agent: false,
          ...(ca !== undefined ? { ca } : {}),
          headers: {
            Accept: 'application/json',
            Authorization: `Bearer ${pat}`,
            'X-Request-Id': requestId,
          },
        },
        (res) => {
          const chunks: Buffer[] = [];
          let size = 0;
          res.on('data', (chunk: Buffer) => {
            size += chunk.length;
            if (size > MAX_CENTER_RESPONSE_BYTES) {
              res.destroy();
              finish(() => reject(new Error('center response too large')));
              return;
            }
            chunks.push(chunk);
          });
          res.on('error', (err) => finish(() => reject(err)));
          res.on('aborted', () => finish(() => reject(new Error('center response aborted'))));
          res.on('end', () => {
            if (settled) return;
            const headers = res.headers;
            const rid = headerString(headers, 'x-request-id');
            finish(() =>
              resolvePromise({
                status: res.statusCode ?? 0,
                headers,
                body: Buffer.concat(chunks),
                ...(rid !== undefined && REQUEST_ID_PATTERN.test(rid.trim()) ? { requestId: rid.trim() } : {}),
              }),
            );
          });
        },
      );
    } catch (err) {
      finish(() => reject(err));
      return;
    }
    req.setTimeout(CENTER_TIMEOUT_MS, () => {
      req.destroy(Object.assign(new Error('center request timed out'), { code: 'ETIMEDOUT' }));
    });
    req.on('error', (err) => finish(() => reject(err)));
    req.end();
  });
}

interface ParsedProblem {
  code: string;
  message: string;
  requestId?: string;
}

function parseProblemResponse(res: CenterJsonResponse): ParsedProblem | null {
  if (res.status < 400 || res.status > 599) return null;
  const contentType = headerString(res.headers, 'content-type') ?? '';
  const mediaType = contentType.split(';', 1)[0].trim().toLowerCase();
  if (mediaType !== 'application/problem+json') return null;
  let text: string;
  try {
    text = new TextDecoder('utf-8', { fatal: true }).decode(res.body);
  } catch {
    return null;
  }
  let doc: unknown;
  try {
    doc = JSON.parse(text);
  } catch {
    return null;
  }
  if (!isPlainRecord(doc)) return null;
  const { type, title, status, code, request_id: rid } = doc;
  if (typeof type !== 'string' || type.length === 0) return null;
  if (typeof title !== 'string' || title.length === 0) return null;
  if (typeof status !== 'number' || !Number.isInteger(status) || status < 400 || status > 599) return null;
  if (!isProblemCode(code)) return null;
  if (typeof rid !== 'string' || rid.length === 0) return null;
  const fallback = defaultTitle(code);
  const detail = typeof doc.detail === 'string' && doc.detail.trim().length > 0 ? doc.detail : '';
  const message = sanitizeMessage(detail.length > 0 ? detail : title, fallback);
  return {
    code,
    message,
    ...(REQUEST_ID_PATTERN.test(rid) ? { requestId: rid } : {}),
  };
}

function failureFromResponse(
  res: CenterJsonResponse,
  kind: 'center' | 'connector',
  context: DownloadContext,
): DownloadFailure {
  const problem = parseProblemResponse(res);
  if (problem !== null) {
    const rid = problem.requestId ?? res.requestId ?? context.requestId;
    context.requestId = rid;
    return new DownloadFailure(problem.code, problem.message, nextStepForProblem(problem.code), rid);
  }
  const code = kind === 'center' ? 'mcp.center_invalid_response' : 'mcp.connector_invalid_response';
  const message = kind === 'center' ? '中心返回了非预期的响应' : '连接器返回了非预期的取数响应';
  const rid = res.requestId ?? context.requestId;
  context.requestId = rid;
  return new DownloadFailure(code, message, defaultNextStep(kind), rid);
}

function applyResponseRequestId(res: CenterJsonResponse, context: DownloadContext): void {
  if (res.requestId !== undefined) context.requestId = res.requestId;
}

// ---------------------------------------------------------------------------
// Project detail / fetch ticket validation
// ---------------------------------------------------------------------------

interface FileMembership {
  fileId: string;
  path: string;
  contentHash?: string;
}

function validateDetail(raw: unknown, projectId: string, fileId: string): FileMembership | null {
  if (!isPlainRecord(raw)) return null;
  if (!isUuid(raw.project_id) || normalizeUuid(raw.project_id) !== projectId) return null;
  if (!Array.isArray(raw.files)) return null;
  for (const entry of raw.files) {
    if (!isPlainRecord(entry)) continue;
    if (!isUuid(entry.file_id)) continue;
    if (normalizeUuid(entry.file_id) !== fileId) continue;
    if (typeof entry.path !== 'string' || entry.path.length === 0) return null;
    const membership: FileMembership = { fileId, path: entry.path };
    if (isSha256Hex(entry.content_hash)) membership.contentHash = entry.content_hash;
    return membership;
  }
  return null;
}

interface TicketInfo {
  ticket: string;
  connectorUrl: string;
  fileHash: string;
}

function normalizeConnectorUrl(raw: unknown, fileId: string): string | null {
  if (typeof raw !== 'string') return null;
  const trimmed = raw.trim();
  if (trimmed.length === 0 || trimmed.length > 2048) return null;
  if (trimmed.includes('#')) return null;
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return null;
  }
  if (parsed.protocol !== 'https:' || parsed.hostname.length === 0) return null;
  if (parsed.username.length > 0 || parsed.password.length > 0) return null;
  if (parsed.hash.length > 0) return null;
  if (parsed.searchParams.has('file_id')) return null;
  let base = trimmed;
  if (base.includes('?')) {
    if (base.endsWith('?') || base.endsWith('&')) base += `file_id=${fileId}`;
    else base += `&file_id=${fileId}`;
  } else {
    base += `?file_id=${fileId}`;
  }
  if (base.length > 4096) return null;
  return base;
}

function validateTicket(raw: unknown, fileId: string): TicketInfo | null {
  if (!isPlainRecord(raw)) return null;
  if (raw.schema_version !== '1') return null;
  if (typeof raw.ticket !== 'string' || raw.ticket.length < 32 || raw.ticket.length > 512) return null;
  if (/[\s\u0000-\u001f\u007f]/.test(raw.ticket)) return null;
  if (typeof raw.file_id !== 'string' || !isUuid(raw.file_id) || normalizeUuid(raw.file_id) !== fileId) return null;
  if (typeof raw.file_hash !== 'string' || !isSha256Hex(raw.file_hash)) return null;
  const connectorUrl = normalizeConnectorUrl(raw.connector_url, fileId);
  if (connectorUrl === null) return null;
  if (typeof raw.expires_at !== 'string' || !RFC3339_PATTERN.test(raw.expires_at)) return null;
  if (!Number.isFinite(Date.parse(raw.expires_at))) return null;
  return { ticket: raw.ticket, connectorUrl, fileHash: raw.file_hash };
}

// ---------------------------------------------------------------------------
// Connector fetch + atomic write
// ---------------------------------------------------------------------------

interface FetchWriteResult {
  bytes: number;
  sha256: string;
  path: string;
}

interface ConnectorResponse {
  res: import('node:http').IncomingMessage;
  req: ReturnType<typeof https.request>;
}

function openConnectorFetch(
  url: string,
  ticket: string,
  requestId: string,
  ca: Buffer | undefined,
): Promise<ConnectorResponse> {
  return new Promise<ConnectorResponse>((resolvePromise, reject) => {
    let settled = false;
    const finish = (fn: () => void): void => {
      if (settled) return;
      settled = true;
      fn();
    };
    let req: ReturnType<typeof https.request>;
    try {
      req = https.request(
        url,
        {
          method: 'POST',
          agent: false,
          ...(ca !== undefined ? { ca } : {}),
          headers: {
            Authorization: `Bearer ${ticket}`,
            Accept: 'application/octet-stream',
            'Accept-Encoding': 'identity',
            'X-Request-Id': requestId,
          },
        },
        (res) => {
          finish(() => resolvePromise({ res, req }));
        },
      );
    } catch (err) {
      finish(() => reject(err));
      return;
    }
    req.setTimeout(CONNECTOR_IDLE_TIMEOUT_MS, () => {
      req.destroy(Object.assign(new Error('connector request timed out'), { code: 'ETIMEDOUT' }));
    });
    req.on('error', (err) => finish(() => reject(err)));
    req.end();
  });
}

async function readLimitedBody(res: import('node:http').IncomingMessage, maxBytes: number): Promise<Buffer | null> {
  const chunks: Buffer[] = [];
  let size = 0;
  try {
    for await (const chunk of res) {
      const buf = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk);
      size += buf.length;
      if (size > maxBytes) return null;
      chunks.push(buf);
    }
  } catch {
    return null;
  }
  return Buffer.concat(chunks);
}

function connectorUnreachable(err: unknown, context: DownloadContext): DownloadFailure {
  const code = err && typeof err === 'object' ? (err as { code?: unknown }).code : undefined;
  const tlsLike =
    typeof code === 'string' &&
    (code.startsWith('ERR_TLS') ||
      code.startsWith('DEPTH_') ||
      code.includes('CERT') ||
      code === 'EPROTO' ||
      code === 'UNABLE_TO_VERIFY_LEAF_SIGNATURE' ||
      code === 'SELF_SIGNED_CERT_IN_CHAIN');
  return new DownloadFailure(
    'mcp.connector_unreachable',
    tlsLike ? '无法连接连接器取数接口（TLS/证书校验失败或连接器未运行）' : '无法连接连接器取数接口（连接器可能未运行）',
    defaultNextStep('connector'),
    context.requestId,
  );
}

function checkResponseHeaders(
  res: import('node:http').IncomingMessage,
  ticket: TicketInfo,
  context: DownloadContext,
): { contentLength?: number } {
  const contentType = headerString(res.headers, 'content-type') ?? '';
  const mediaType = contentType.split(';', 1)[0].trim().toLowerCase();
  if (mediaType !== 'application/octet-stream') {
    throw new DownloadFailure(
      'mcp.connector_invalid_response',
      '连接器返回了非预期的取数响应（Content-Type 不是 application/octet-stream）',
      defaultNextStep('connector'),
      context.requestId,
    );
  }
  for (const value of headerValues(res.headers, 'content-encoding')) {
    for (const part of value.split(',')) {
      const enc = part.trim().toLowerCase();
      if (enc.length > 0 && enc !== 'identity') {
        throw new DownloadFailure(
          'mcp.connector_invalid_response',
          '连接器返回了非预期的取数响应（Content-Encoding 不是 identity）',
          defaultNextStep('connector'),
          context.requestId,
        );
      }
    }
  }
  const hashHeaders = headerValues(res.headers, 'x-feedstock-content-hash');
  if (hashHeaders.length > 0) {
    const headerHash = hashHeaders[0].trim();
    if (hashHeaders.length !== 1 || !HEX_HASH_PATTERN.test(headerHash) || headerHash.toLowerCase() !== ticket.fileHash) {
      throw new DownloadFailure(
        'mcp.download_hash_mismatch',
        '文件内容校验失败（响应头中的 X-Feedstock-Content-Hash 与预期不一致），未写入目标',
        '请重试；若持续失败，请查看连接器日志：feedstock-connector logs --lines 100',
        context.requestId,
      );
    }
  }
  let contentLength: number | undefined;
  const rawLength = headerString(res.headers, 'content-length');
  if (rawLength !== undefined) {
    if (!/^\d+$/.test(rawLength.trim())) {
      throw new DownloadFailure(
        'mcp.connector_invalid_response',
        '连接器返回了非预期的取数响应（Content-Length 无效）',
        defaultNextStep('connector'),
        context.requestId,
      );
    }
    contentLength = Number(rawLength.trim());
    if (!Number.isSafeInteger(contentLength)) {
      throw new DownloadFailure(
        'mcp.connector_invalid_response',
        '连接器返回了非预期的取数响应（Content-Length 无效）',
        defaultNextStep('connector'),
        context.requestId,
      );
    }
    if (contentLength > MAX_DOWNLOAD_BYTES) {
      throw new DownloadFailure(
        'mcp.download_too_large',
        '文件超过下载大小上限（1 GiB），未写入目标',
        '请确认文件大小；如需下载大文件请通过其他受控方式获取。',
        context.requestId,
      );
    }
  }
  return contentLength !== undefined ? { contentLength } : {};
}

function createTempFile(dir: string): { path: string; fd: number } {
  for (let attempt = 0; attempt < 8; attempt += 1) {
    const name = `${TEMP_PREFIX}${randomBytes(16).toString('hex')}.tmp`;
    const path = join(dir, name);
    try {
      const fd = openSync(path, 'wx', 0o600);
      return { path, fd };
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code === 'EEXIST') continue;
      throw err;
    }
  }
  throw new Error('unable to create a unique temporary file');
}

function writeFailed(target: string, error?: unknown): DownloadFailure {
  const reason = error instanceof Error && error.message.length > 0 ? `（${error.message}）` : '';
  return new DownloadFailure(
    'mcp.download_write_failed',
    `写入目标文件失败：${target}${reason}`,
    '请检查目标目录权限与磁盘空间后重试。',
  );
}

async function fetchAndWrite(
  ticket: TicketInfo,
  target: string,
  force: boolean,
  context: DownloadContext,
  ca: Buffer | undefined,
): Promise<FetchWriteResult> {
  const { res } = await (async () => {
    try {
      return await openConnectorFetch(ticket.connectorUrl, ticket.ticket, context.requestId, ca);
    } catch (err) {
      throw connectorUnreachable(err, context);
    }
  })();

  const responseRequestId = headerString(res.headers, 'x-request-id');
  if (responseRequestId !== undefined && REQUEST_ID_PATTERN.test(responseRequestId.trim())) {
    context.requestId = responseRequestId.trim();
  }

  if (res.statusCode !== 200) {
    const body = await readLimitedBody(res, MAX_ERROR_BODY_BYTES);
    if (body === null) {
      throw new DownloadFailure(
        'mcp.connector_invalid_response',
        '连接器返回了非预期的取数响应',
        defaultNextStep('connector'),
        context.requestId,
      );
    }
    const synthetic: CenterJsonResponse = {
      status: res.statusCode ?? 0,
      headers: res.headers,
      body,
      ...(res.headers['x-request-id'] !== undefined && typeof res.headers['x-request-id'] === 'string' && REQUEST_ID_PATTERN.test(res.headers['x-request-id'])
        ? { requestId: res.headers['x-request-id'] }
        : {}),
    };
    throw failureFromResponse(synthetic, 'connector', context);
  }

  const { contentLength } = checkResponseHeaders(res, ticket, context);

  let fd = -1;
  let tmpPath = '';
  let renamed = false;
  let total = 0;
  let actualHash = '';
  try {
    try {
      mkdirSync(dirname(target), { recursive: true });
    } catch (err) {
      throw writeFailed(target, err);
    }
    try {
      const created = createTempFile(dirname(target));
      tmpPath = created.path;
      fd = created.fd;
    } catch (err) {
      throw writeFailed(target, err);
    }
    const hasher = createHash('sha256');
    let streamFailed = false;
    try {
      for await (const chunk of res) {
        const buf = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk);
        if (total + buf.length > MAX_DOWNLOAD_BYTES) {
          throw new DownloadFailure(
            'mcp.download_too_large',
            '文件超过下载大小上限（1 GiB），未写入目标',
            '请确认文件大小；如需下载大文件请通过其他受控方式获取。',
            context.requestId,
          );
        }
        try {
          writeSync(fd, buf);
        } catch (err) {
          throw writeFailed(target, err);
        }
        hasher.update(buf);
        total += buf.length;
      }
    } catch (err) {
      if (err instanceof DownloadFailure) throw err;
      streamFailed = true;
    }
    if (streamFailed) {
      throw new DownloadFailure(
        'mcp.download_incomplete',
        '下载内容不完整（连接中断或响应提前结束），未写入目标',
        '请重试；若持续失败，请查看连接器日志：feedstock-connector logs --lines 100',
        context.requestId,
      );
    }
    if (contentLength !== undefined && total !== contentLength) {
      throw new DownloadFailure(
        'mcp.download_incomplete',
        '下载内容不完整（实际字节数与 Content-Length 不一致），未写入目标',
        '请重试；若持续失败，请查看连接器日志：feedstock-connector logs --lines 100',
        context.requestId,
      );
    }
    actualHash = hasher.digest('hex');
    if (actualHash !== ticket.fileHash) {
      throw new DownloadFailure(
        'mcp.download_hash_mismatch',
        '文件内容校验失败（SHA-256 与预期不一致），未写入目标',
        '请重试；若持续失败，请查看连接器日志：feedstock-connector logs --lines 100',
        context.requestId,
      );
    }
    try {
      fsyncSync(fd);
      fchmodSync(fd, 0o600);
      closeSync(fd);
      fd = -1;
    } catch (err) {
      throw writeFailed(target, err);
    }
    // Re-check the target just before the atomic rename; never replace a directory or an
    // unexpected target that appeared while the download was in flight.
    validateTarget(target, force);
    try {
      renameSync(tmpPath, target);
      renamed = true;
    } catch (err) {
      throw writeFailed(target, err);
    }
    return { bytes: total, sha256: actualHash, path: target };
  } finally {
    if (fd >= 0) {
      try {
        closeSync(fd);
      } catch {
        // ignore
      }
    }
    if (!renamed && tmpPath.length > 0) {
      try {
        unlinkSync(tmpPath);
      } catch {
        // ignore
      }
    }
  }
}

// ---------------------------------------------------------------------------
// Main command
// ---------------------------------------------------------------------------

function formatResultHuman(result: DownloadResult): string {
  return [
    `已下载文件到：${result.path}`,
    `  项目 ID: ${result.project_id}`,
    `  文件 ID: ${result.file_id}`,
    `  大小:    ${result.bytes} 字节`,
    `  SHA-256: ${result.sha256}`,
    '',
  ].join('\n');
}

export async function runDownload(argv: string[], io: DownloadIo): Promise<number> {
  const cwd = io.cwd ?? process.cwd();
  const parsed = parseDownloadArgs(argv);
  if (parsed.help) {
    io.stdout(DOWNLOAD_USAGE);
    return 0;
  }
  if (parsed.error !== undefined) {
    return writeUsageError(io, parsed.error);
  }
  if (parsed.configPath === undefined) return writeUsageError(io, 'download 需要 --config <路径>');
  if (parsed.projectId === undefined || parsed.projectId.length === 0) {
    return writeUsageError(io, 'download 需要 --project-id <uuid>');
  }
  if (parsed.fileId === undefined || parsed.fileId.length === 0) {
    return writeUsageError(io, 'download 需要 --file-id <uuid>');
  }
  if (parsed.out === undefined) return writeUsageError(io, 'download 需要 --out <目标文件路径>');
  if (!UUID_PATTERN.test(parsed.projectId)) {
    return writeUsageError(io, `--project-id 必须是 UUID：${parsed.projectId}`, '请传入合法的项目 UUID 后重试：feedstock-connector download --help');
  }
  if (!UUID_PATTERN.test(parsed.fileId)) {
    return writeUsageError(io, `--file-id 必须是 UUID：${parsed.fileId}`, '请传入合法的文件 UUID 后重试：feedstock-connector download --help');
  }
  const projectId = normalizeUuid(parsed.projectId);
  const fileId = normalizeUuid(parsed.fileId);

  let target: string;
  try {
    validateOutValue(parsed.out);
    target = isAbsolute(parsed.out) ? resolve(parsed.out) : resolve(cwd, parsed.out);
  } catch (err) {
    if (err instanceof UsageError) return writeUsageError(io, err.message, err.nextStep);
    throw err;
  }

  // Fail fast on local target preconditions before contacting the center or connector.
  try {
    validateTarget(target, parsed.force);
  } catch (err) {
    if (err instanceof DownloadFailure) {
      return writeError(io, `${err.message}（错误码：${err.code}）`, err.nextStep);
    }
    throw err;
  }

  let config: ConnectorConfig;
  let pat: string;
  let ca: Buffer | undefined;
  try {
    const loaded = loadDownloadConfig(parsed.configPath, cwd);
    config = loaded.config;
    ca = loaded.ca;
    pat = readPatFile(loaded.patFile);
  } catch (err) {
    if (err instanceof UsageError) return writeUsageError(io, err.message, err.nextStep);
    throw err;
  }

  const context: DownloadContext = { requestId: generateRequestId() };
  const run = async (): Promise<DownloadResult> => {
    // 1. Project detail: verify the file belongs to the requested project.
    const centerBase = config.center_url.replace(/\/+$/, '');
    let detailRes: CenterJsonResponse;
    try {
      const url = new URL(`${centerBase}/api/v1/projects/detail`);
      url.searchParams.set('project_id', projectId);
      detailRes = await requestJson(url.toString(), pat, context.requestId, ca);
    } catch {
      throw new DownloadFailure(
        'mcp.center_unreachable',
        '无法连接中心服务',
        defaultNextStep('center'),
        context.requestId,
      );
    }
    applyResponseRequestId(detailRes, context);
    if (detailRes.status !== 200) throw failureFromResponse(detailRes, 'center', context);
    let detailJson: unknown;
    try {
      detailJson = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(detailRes.body));
    } catch {
      throw new DownloadFailure(
        'mcp.center_invalid_response',
        '中心返回了非预期的项目详情响应',
        defaultNextStep('center'),
        context.requestId,
      );
    }
    const membership = validateDetail(detailJson, projectId, fileId);
    if (membership === null) {
      const hasProject = isPlainRecord(detailJson) && isUuid(detailJson.project_id) && normalizeUuid(detailJson.project_id) === projectId;
      if (hasProject) {
        throw new DownloadFailure(
          'resource.not_found',
          '文件不存在或不属于该项目，或当前账户无权查看',
          nextStepForProblem('resource.not_found'),
          context.requestId,
        );
      }
      throw new DownloadFailure(
        'mcp.center_invalid_response',
        '中心返回了非预期的项目详情响应',
        defaultNextStep('center'),
        context.requestId,
      );
    }

    // 2. One-time fetch ticket (the center decides visibility/authorization/connector online state).
    let ticketRes: CenterJsonResponse;
    try {
      const url = new URL(`${centerBase}/api/v1/files/fetch-ticket`);
      url.searchParams.set('file_id', fileId);
      ticketRes = await requestJson(url.toString(), pat, context.requestId, ca);
    } catch {
      throw new DownloadFailure(
        'mcp.center_unreachable',
        '无法连接中心服务',
        defaultNextStep('center'),
        context.requestId,
      );
    }
    applyResponseRequestId(ticketRes, context);
    if (ticketRes.status !== 200) throw failureFromResponse(ticketRes, 'center', context);
    let ticketJson: unknown;
    try {
      ticketJson = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(ticketRes.body));
    } catch {
      throw new DownloadFailure(
        'mcp.center_invalid_response',
        '中心返回了非预期的取数 ticket 响应',
        defaultNextStep('center'),
        context.requestId,
      );
    }
    const ticket = validateTicket(ticketJson, fileId);
    if (ticket === null) {
      throw new DownloadFailure(
        'mcp.center_invalid_response',
        '中心返回了非预期的取数 ticket 响应',
        defaultNextStep('center'),
        context.requestId,
      );
    }

    // 3. Fetch directly from the connector using the ticket (never the PAT) and write atomically.
    const written = await fetchAndWrite(ticket, target, parsed.force, context, ca);
    return {
      file_id: fileId,
      project_id: projectId,
      path: written.path,
      bytes: written.bytes,
      sha256: written.sha256,
      content_hash: written.sha256,
    };
  };

  try {
    const result = await run();
    if (parsed.json) io.stdout(`${JSON.stringify(result)}\n`);
    else io.stdout(formatResultHuman(result));
    return 0;
  } catch (err) {
    if (err instanceof DownloadFailure) {
      const suffix = `${err.code}${err.requestId !== undefined ? `；请求 ID：${err.requestId}` : ''}`;
      return writeError(io, `${err.message}（错误码：${suffix}）`, err.nextStep);
    }
    return writeError(
      io,
      '下载失败（内部错误）',
      '请重试；若持续失败，请查看连接器日志：feedstock-connector logs --lines 100',
    );
  }
}

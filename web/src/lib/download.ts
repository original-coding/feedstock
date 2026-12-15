// 原文下载：中心签发一次性 ticket → 浏览器直连连接器（Authorization: Bearer ticket，中心不代理原文）
// → WebCrypto SHA-256 校验 == ticket.file_hash → 校验通过后才触发浏览器保存。
// 安全约束：ticket 只在请求头与内存中出现，不写入 URL / 存储 / 日志；校验失败不保存文件。

import { ApiError, HASH_MISMATCH_CODE, describeError, readProblem } from './problem';
import type { Ticket } from '../types';

export type { Ticket };

export type DownloadStage = 'ticket' | 'connector' | 'verify' | 'save';

export interface DownloadSuccess {
  ok: true;
  filename: string;
  sha256: string;
  bytes: number;
}

export interface DownloadFailure {
  ok: false;
  stage: DownloadStage;
  message: string;
  code?: string;
  status?: number;
  requestId?: string;
}

export type DownloadOutcome = DownloadSuccess | DownloadFailure;

export interface DownloadOptions {
  /** 文件路径，用于在连接器未返回 Content-Disposition 时推导文件名。 */
  fileNameHint?: string;
  /** 由调用方注入：POST /files/fetch-ticket?file_id=...（使用内存 access token）。 */
  requestTicket: (fileId: string) => Promise<Ticket>;
  fetchImpl?: typeof fetch;
  subtle?: SubtleCrypto;
  saveBlob?: (blob: Blob, filename: string) => void;
  onStage?: (stage: DownloadStage) => void;
}

function toHex(buffer: ArrayBuffer): string {
  return [...new Uint8Array(buffer)].map((b) => b.toString(16).padStart(2, '0')).join('');
}

/** SHA-256 十六进制（小写）。 */
export async function sha256Hex(
  data: ArrayBuffer | Uint8Array | string,
  subtle: SubtleCrypto = globalThis.crypto.subtle,
): Promise<string> {
  let bytes: BufferSource;
  if (typeof data === 'string') bytes = new TextEncoder().encode(data);
  else if (data instanceof Uint8Array) bytes = data as unknown as BufferSource;
  else bytes = data;
  return toHex(await subtle.digest('SHA-256', bytes));
}

export function connectorFetchUrl(connectorUrl: string, fileId: string): string {
  const sep = connectorUrl.includes('?') ? '&' : '?';
  return `${connectorUrl}${sep}file_id=${encodeURIComponent(fileId)}`;
}

/** 取路径最后一段作为文件名。 */
export function filenameFromPath(path: string | undefined | null): string | null {
  if (!path) return null;
  const parts = path.replace(/\\/g, '/').split('/').filter((p) => p.length > 0);
  const last = parts[parts.length - 1];
  return last && last !== '.' && last !== '..' ? last : null;
}

function sanitizeFilename(name: string | undefined | null): string | null {
  if (!name) return null;
  const base = filenameFromPath(name.trim());
  if (!base) return null;
  // 去除控制字符；限制长度，避免怪异文件名。
  const cleaned = base.replace(/[\u0000-\u001f\u007f]/g, '').trim();
  if (!cleaned) return null;
  return cleaned.length > 200 ? cleaned.slice(0, 200) : cleaned;
}

/** 解析 Content-Disposition：优先 RFC 5987 filename*，回退 filename，再回退路径末段/file-<id>。 */
export function filenameFromDisposition(
  header: string | null | undefined,
  pathHint: string | undefined | null,
  fileId: string,
): string {
  if (header) {
    const extended = /filename\*\s*=\s*(?:UTF-8|utf-8)''([^;]+)/i.exec(header);
    if (extended) {
      let decoded = extended[1].trim();
      if (decoded.startsWith('"') && decoded.endsWith('"')) decoded = decoded.slice(1, -1);
      try {
        const safe = sanitizeFilename(decodeURIComponent(decoded));
        if (safe) return safe;
      } catch {
        // 非法百分号编码：回退到其他来源
      }
    }
    const quoted = /filename\s*=\s*"([^"]*)"/i.exec(header);
    if (quoted) {
      const safe = sanitizeFilename(quoted[1]);
      if (safe) return safe;
    }
    const plain = /filename\s*=\s*([^;]+)/i.exec(header);
    if (plain) {
      const safe = sanitizeFilename(plain[1].replace(/^"|"$/g, ''));
      if (safe) return safe;
    }
  }
  return sanitizeFilename(pathHint) ?? `file-${fileId}`;
}

function defaultSaveBlob(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = filename;
  anchor.rel = 'noopener';
  anchor.style.display = 'none';
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  // 延迟释放，避免部分浏览器在下载开始前对象 URL 被回收
  globalThis.setTimeout(() => URL.revokeObjectURL(url), 2000);
}

function failure(
  stage: DownloadStage,
  message: string,
  extra: { code?: string; status?: number; requestId?: string } = {},
): DownloadFailure {
  return { ok: false, stage, message, ...extra };
}

/**
 * 执行完整下载流程：ticket → 直连连接器 → SHA-256 校验 → 保存。
 * 任何阶段失败都返回可展示的 problem 信息；SHA-256 不匹配时不保存。
 */
export async function downloadFile(fileId: string, options: DownloadOptions): Promise<DownloadOutcome> {
  const fetchImpl = options.fetchImpl ?? ((input, init) => globalThis.fetch(input, init));
  const subtle = options.subtle ?? globalThis.crypto.subtle;
  const saveBlob = options.saveBlob ?? defaultSaveBlob;
  const stage = options.onStage;

  // 1) 向中心申请一次性取数 ticket
  stage?.('ticket');
  let ticket: Ticket;
  try {
    ticket = await options.requestTicket(fileId);
  } catch (err) {
    if (err instanceof ApiError) {
      return failure('ticket', describeError(err), {
        code: err.code,
        status: err.status,
        requestId: err.requestId,
      });
    }
    return failure('ticket', describeError(err));
  }
  if (!ticket || typeof ticket.ticket !== 'string' || typeof ticket.connector_url !== 'string') {
    return failure('ticket', '中心返回的取数凭证不完整，无法下载');
  }

  // 2) 浏览器直连连接器；ticket 只放 Authorization 头，不进 URL；不带中心 cookie。
  stage?.('connector');
  let response: Response;
  try {
    response = await fetchImpl(connectorFetchUrl(ticket.connector_url, fileId), {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${ticket.ticket}`,
        Accept: 'application/octet-stream',
      },
      credentials: 'omit',
      cache: 'no-store',
    });
  } catch {
    return failure(
      'connector',
      '无法直连连接器：请确认连接器在线、浏览器已信任测试 CA（docker/certs/test-ca.crt）、连接器已允许当前 Web 来源（CORS），且 WSL 的 9443/9444 端口对 Windows 可达（可运行 scripts/windows-demo-setup.ps1 检查）。',
      { code: 'connector.unreachable' },
    );
  }

  if (!response.ok) {
    const err = await readProblem(response);
    return failure('connector', describeError(err), {
      code: err.code,
      status: err.status,
      requestId: err.requestId,
    });
  }

  // 3) 读取字节并校验 SHA-256；不匹配绝不保存。
  stage?.('verify');
  const buffer = await response.arrayBuffer().catch(() => null);
  if (buffer === null) {
    return failure('connector', '读取连接器返回的文件内容失败，请重试');
  }
  const actualHash = await sha256Hex(buffer, subtle);
  const expectedHash = String(ticket.file_hash ?? '').trim().toLowerCase();
  if (actualHash !== expectedHash) {
    return failure(
      'verify',
      `文件完整性校验失败：SHA-256 与中心记录不一致，未保存文件（期望 ${expectedHash.slice(0, 12)}…，实际 ${actualHash.slice(0, 12)}…）。`,
      { code: HASH_MISMATCH_CODE },
    );
  }

  // 4) 校验通过，触发浏览器保存。
  stage?.('save');
  const filename = filenameFromDisposition(response.headers.get('content-disposition'), options.fileNameHint, fileId);
  try {
    const blob = new Blob([buffer], { type: 'application/octet-stream' });
    saveBlob(blob, filename);
  } catch {
    return failure('save', '保存文件失败：浏览器阻止了下载，请检查下载设置后重试', { code: 'save.failed' });
  }
  return { ok: true, filename, sha256: actualHash, bytes: buffer.byteLength };
}

import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  connectorFetchUrl,
  downloadFile,
  filenameFromDisposition,
  filenameFromPath,
  sha256Hex,
  type Ticket,
} from '../src/lib/download';
import { ApiError } from '../src/lib/problem';

const CONTENT = new TextEncoder().encode('收入周报\n本周回款 120 万元。\n');
const CONTENT_HASH = 'e2a4a7cbb4bcd6b0adf5a5e7f5f0b17d1e0b8c7e6f6b3c2d1e0f9a8b7c6d5e4f';
const KNOWN_HASH = 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad'; // sha256("abc")

function hex(buffer: ArrayBuffer): string {
  return [...new Uint8Array(buffer)].map((b) => b.toString(16).padStart(2, '0')).join('');
}

async function realHash(bytes: Uint8Array): Promise<string> {
  return hex(await crypto.subtle.digest('SHA-256', bytes as unknown as BufferSource));
}

function makeTicket(overrides: Partial<Ticket> = {}): Ticket {
  return {
    schema_version: '1',
    ticket: 'fst_secret_ticket_value',
    file_id: 'file-1',
    file_hash: CONTENT_HASH,
    connector_url: 'https://localhost:9443/v1/files/content',
    expires_at: '2026-12-15T12:00:00Z',
    ...overrides,
  };
}

interface ConnectorCall {
  url: string;
  method: string;
  headers: Record<string, string>;
  credentials: RequestCredentials | undefined;
  body: BodyInit | null | undefined;
}

function connectorFetch(handler: (call: ConnectorCall) => Response | Promise<Response>) {
  const calls: ConnectorCall[] = [];
  const fetchImpl = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const headers: Record<string, string> = {};
    new Headers(init?.headers ?? {}).forEach((v, k) => {
      headers[k.toLowerCase()] = v;
    });
    const call: ConnectorCall = {
      url: String(input),
      method: init?.method ?? 'GET',
      headers,
      credentials: init?.credentials,
      body: init?.body,
    };
    calls.push(call);
    return handler(call);
  }) as typeof fetch;
  return { fetchImpl, calls };
}

test('sha256Hex 对已知向量输出正确 64 位小写十六进制', async () => {
  assert.equal(await sha256Hex('abc'), KNOWN_HASH);
  assert.equal(await sha256Hex(new TextEncoder().encode('abc')), KNOWN_HASH);
  const bytes = new TextEncoder().encode('abc');
  assert.equal(await sha256Hex(bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength)), KNOWN_HASH);
});

test('connectorFetchUrl 保留已有 query 并只把 file_id 放 query（ticket 不进 URL）', () => {
  assert.equal(
    connectorFetchUrl('https://localhost:9443/v1/files/content', 'f-1'),
    'https://localhost:9443/v1/files/content?file_id=f-1',
  );
  assert.equal(
    connectorFetchUrl('https://localhost:9443/v1/files/content?x=1', 'f-1'),
    'https://localhost:9443/v1/files/content?x=1&file_id=f-1',
  );
  const url = connectorFetchUrl('https://localhost:9443/v1/files/content', 'file id/1');
  assert.equal(new URL(url).searchParams.get('file_id'), 'file id/1');
});

test('filenameFromDisposition 优先 filename*，支持 UTF-8 编码、引号与路径清理', () => {
  assert.equal(filenameFromDisposition("attachment; filename*=UTF-8''%E5%91%A8%E6%8A%A5.md", '收入/周报.md', 'f1'), '周报.md');
  assert.equal(filenameFromDisposition('attachment; filename="report.md"', undefined, 'f1'), 'report.md');
  assert.equal(
    filenameFromDisposition('attachment; filename="fallback.md"; filename*=UTF-8\'\'%E6%94%B6%E5%85%A5.md', undefined, 'f1'),
    '收入.md',
  );
  assert.equal(filenameFromDisposition('attachment; filename="../../etc/passwd"', undefined, 'f1'), 'passwd');
  assert.equal(filenameFromDisposition(null, '收入/周报.md', 'f1'), '周报.md');
  assert.equal(filenameFromDisposition(undefined, undefined, 'f1'), 'file-f1');
  assert.equal(filenameFromDisposition('attachment', 'a\\b\\c.txt', 'f1'), 'c.txt');
  assert.equal(filenameFromPath('a/b/'), 'b');
});

test('下载成功：签发 ticket → 直连连接器 POST（Authorization Bearer ticket）→ SHA-256 校验 → 保存', async () => {
  const expected = await realHash(CONTENT);
  const ticket = makeTicket({ file_hash: expected });
  let ticketRequests = 0;
  const { fetchImpl, calls } = connectorFetch(
    () =>
      new Response(CONTENT, {
        status: 200,
        headers: {
          'content-type': 'application/octet-stream',
          'content-disposition': "attachment; filename*=UTF-8''%E5%91%A8%E6%8A%A5.md",
        },
      }),
  );
  const saved: Array<{ blob: Blob; filename: string }> = [];
  const stages: string[] = [];
  const outcome = await downloadFile('file-1', {
    fileNameHint: '收入/周报.md',
    requestTicket: async (fileId) => {
      ticketRequests += 1;
      assert.equal(fileId, 'file-1');
      return ticket;
    },
    fetchImpl,
    saveBlob: (blob, filename) => saved.push({ blob, filename }),
    onStage: (s) => stages.push(s),
  });
  assert.equal(ticketRequests, 1);
  assert.equal(outcome.ok, true);
  if (!outcome.ok) throw new Error('unreachable');
  assert.equal(outcome.filename, '周报.md');
  assert.equal(outcome.sha256, expected);
  assert.equal(outcome.bytes, CONTENT.byteLength);
  assert.deepEqual(stages, ['ticket', 'connector', 'verify', 'save']);

  assert.equal(calls.length, 1);
  assert.equal(calls[0].method, 'POST');
  assert.equal(calls[0].url, 'https://localhost:9443/v1/files/content?file_id=file-1');
  assert.equal(calls[0].headers['authorization'], 'Bearer fst_secret_ticket_value');
  assert.equal(calls[0].credentials, 'omit');
  assert.equal(calls[0].url.includes('fst_secret_ticket_value'), false);
  assert.equal(calls[0].body, undefined);

  assert.equal(saved.length, 1);
  assert.equal(saved[0].filename, '周报.md');
  assert.equal(saved[0].blob.size, CONTENT.byteLength);
  assert.deepEqual(new Uint8Array(await saved[0].blob.arrayBuffer()), CONTENT);
});

test('SHA-256 不匹配时不保存文件并给出校验失败提示', async () => {
  const ticket = makeTicket({ file_hash: '0'.repeat(64) });
  const { fetchImpl, calls } = connectorFetch(() => new Response(CONTENT, { status: 200 }));
  let saved = 0;
  const outcome = await downloadFile('file-1', {
    fileNameHint: '收入/周报.md',
    requestTicket: async () => ticket,
    fetchImpl,
    saveBlob: () => {
      saved += 1;
    },
  });
  assert.equal(calls.length, 1);
  assert.equal(saved, 0);
  assert.equal(outcome.ok, false);
  if (outcome.ok) throw new Error('unreachable');
  assert.equal(outcome.stage, 'verify');
  assert.equal(outcome.code, 'hash.mismatch');
  assert.match(outcome.message, /SHA-256/);
  assert.match(outcome.message, /未保存/);
});

test('ticket 签发失败展示 problem 信息（连接器离线），不直连连接器也不保存', async () => {
  const { fetchImpl, calls } = connectorFetch(() => new Response('should not be called', { status: 500 }));
  let saved = 0;
  const outcome = await downloadFile('file-1', {
    requestTicket: async () => {
      throw new ApiError({ status: 409, code: 'connector.offline', title: 'Connector offline', detail: 'offline' });
    },
    fetchImpl,
    saveBlob: () => {
      saved += 1;
    },
  });
  assert.equal(calls.length, 0);
  assert.equal(saved, 0);
  assert.equal(outcome.ok, false);
  if (outcome.ok) throw new Error('unreachable');
  assert.equal(outcome.stage, 'ticket');
  assert.equal(outcome.code, 'connector.offline');
  assert.equal(outcome.status, 409);
  assert.match(outcome.message, /连接器离线/);
});

test('连接器返回 ticket.expired/ticket.used problem 时透传错误码与提示，不保存', async () => {
  for (const [status, code, pattern] of [
    [401, 'ticket.expired', /过期/],
    [409, 'ticket.used', /已被使用/],
    [403, 'access.denied', /无权限/],
  ] as const) {
    const { fetchImpl } = connectorFetch(
      () =>
        new Response(
          JSON.stringify({
            type: `urn:feedstock:error:${code}`,
            title: code,
            status,
            detail: `connector problem ${code}`,
            instance: 'req_c',
            code,
            request_id: 'req_c',
          }),
          { status, headers: { 'content-type': 'application/problem+json' } },
        ),
    );
    let saved = 0;
    const outcome = await downloadFile('file-1', {
      requestTicket: async () => makeTicket(),
      fetchImpl,
      saveBlob: () => {
        saved += 1;
      },
    });
    assert.equal(saved, 0);
    assert.equal(outcome.ok, false);
    if (outcome.ok) throw new Error('unreachable');
    assert.equal(outcome.stage, 'connector');
    assert.equal(outcome.code, code);
    assert.equal(outcome.status, status);
    assert.match(outcome.message, pattern, code);
  }
});

test('连接器不可达（网络/CORS/证书）时给出可操作提示且不保存', async () => {
  const fetchImpl = (async () => {
    throw new TypeError('Failed to fetch');
  }) as typeof fetch;
  let saved = 0;
  const outcome = await downloadFile('file-1', {
    requestTicket: async () => makeTicket(),
    fetchImpl,
    saveBlob: () => {
      saved += 1;
    },
  });
  assert.equal(saved, 0);
  assert.equal(outcome.ok, false);
  if (outcome.ok) throw new Error('unreachable');
  assert.equal(outcome.stage, 'connector');
  assert.match(outcome.message, /无法直连连接器/);
  assert.match(outcome.message, /CA|证书|CORS|在线/);
});

test('连接器返回非 problem 的 5xx 时回退为 HTTP 状态提示', async () => {
  const { fetchImpl } = connectorFetch(
    () => new Response('<html>bad gateway</html>', { status: 502, headers: { 'content-type': 'text/html' } }),
  );
  const outcome = await downloadFile('file-1', {
    requestTicket: async () => makeTicket(),
    fetchImpl,
    saveBlob: () => undefined,
  });
  assert.equal(outcome.ok, false);
  if (outcome.ok) throw new Error('unreachable');
  assert.equal(outcome.stage, 'connector');
  assert.equal(outcome.status, 502);
  assert.match(outcome.message, /502|连接器返回错误/);
});

test('保存阶段异常返回 save 失败且不影响已校验结论的语义', async () => {
  const expected = await realHash(CONTENT);
  const { fetchImpl } = connectorFetch(() => new Response(CONTENT, { status: 200 }));
  const outcome = await downloadFile('file-1', {
    requestTicket: async () => makeTicket({ file_hash: expected }),
    fetchImpl,
    saveBlob: () => {
      throw new Error('download blocked');
    },
  });
  assert.equal(outcome.ok, false);
  if (outcome.ok) throw new Error('unreachable');
  assert.equal(outcome.stage, 'save');
  assert.match(outcome.message, /保存|下载/);
});

test('默认文件名：无 Content-Disposition 时取路径末段，再回退 file-<id>', async () => {
  const expected = await realHash(CONTENT);
  const { fetchImpl } = connectorFetch(() => new Response(CONTENT, { status: 200 }));
  const saved: string[] = [];
  const a = await downloadFile('f1', {
    fileNameHint: '项目/计划.md',
    requestTicket: async () => makeTicket({ file_hash: expected }),
    fetchImpl,
    saveBlob: (_b, name) => saved.push(name),
  });
  assert.equal(a.ok, true);
  assert.equal(saved[0], '计划.md');
  const b = await downloadFile('f2', {
    requestTicket: async () => makeTicket({ file_hash: expected }),
    fetchImpl,
    saveBlob: (_b, name) => saved.push(name),
  });
  assert.equal(b.ok, true);
  assert.equal(saved[1], 'file-f2');
});

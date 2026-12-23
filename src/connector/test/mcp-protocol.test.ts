// Streamable HTTP protocol rules for POST /mcp: media types, limits, protocol version
// negotiation, JSON-RPC envelopes, notifications and parameter validation.

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { headerValue } from './helpers/https-client';
import {
  callTool,
  expectJsonRpc,
  expectProblem,
  initializeRequest,
  loadMcpContract,
  MCP_PATH,
  postMcp,
  structuredContent,
  toolErrorText,
  type McpPostOptions,
} from './helpers/mcp-client';
import { startStack, TEST_PAT, type Stack } from './helpers/stack';
import { makeTempDir, removeDir } from './helpers/tmp';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('certs-mcp-protocol-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

async function withStack(fn: (stack: Stack) => Promise<void>): Promise<void> {
  const stack = await startStack({ certs, heartbeatIntervalMs: 3_600_000 });
  try {
    await fn(stack);
  } finally {
    await stack.cleanup();
  }
}

function rawPost(stack: Stack, raw: string | Buffer, options: McpPostOptions = {}) {
  return postMcp(stack, undefined, { ...options, rawBody: raw });
}

test('Content-Type, Accept and Content-Encoding are validated before authentication', async () => {
  await withStack(async (stack) => {
    const ping = JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'ping' });

    // Missing / wrong Content-Type → 415 (even without Authorization).
    for (const contentType of [null, 'text/plain', 'application/x-www-form-urlencoded']) {
      const res = await rawPost(stack, ping, { contentType, pat: null, protocolVersion: null });
      expectProblem(res, 415, 'mcp.unsupported_media_type');
    }
    const wrongCharset = await rawPost(stack, ping, {
      contentType: 'application/json; charset=latin-1',
      pat: null,
    });
    expectProblem(wrongCharset, 415, 'mcp.unsupported_media_type');
    for (const contentType of ['application/json; charset=utf-8', 'Application/JSON']) {
      const res = await rawPost(stack, ping, { contentType });
      expectJsonRpc(res);
    }

    // Accept must make application/json acceptable.
    for (const accept of [null, 'text/event-stream', 'text/html', 'application/json;q=0', 'application/*;q=0', 'application/json;q=0, */*;q=0']) {
      const res = await rawPost(stack, ping, { accept, pat: null });
      expectProblem(res, 406, 'mcp.not_acceptable');
    }
    for (const accept of [
      'application/json',
      'application/json, text/event-stream',
      '*/*',
      'application/*',
      'text/event-stream, application/json;q=0.5',
      'application/json, */*;q=0',
    ]) {
      const res = await rawPost(stack, ping, { accept });
      expectJsonRpc(res);
    }

    // Content-Encoding must be absent or identity.
    for (const encoding of ['gzip', 'identity, gzip']) {
      const res = await rawPost(stack, ping, { headers: { 'Content-Encoding': encoding }, pat: null });
      expectProblem(res, 415, 'mcp.unsupported_media_type');
    }
    const identity = await rawPost(stack, ping, { headers: { 'Content-Encoding': 'identity' } });
    expectJsonRpc(identity);

    // Origin precedes media checks; media checks precede auth.
    const originFirst = await rawPost(stack, ping, { origin: 'https://evil.example', contentType: 'text/plain', pat: null });
    expectProblem(originFirst, 403, 'access.denied');
  });
});

test('request body is limited to 1 MiB (Content-Length and chunked), before auth when declared', async () => {
  await withStack(async (stack) => {
    const big = Buffer.from(
      JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'ping', params: { pad: 'x'.repeat(1024 * 1024) } }),
      'utf8',
    );
    assert.ok(big.length > 1024 * 1024);

    // Declared size over the limit → 413 even without Authorization.
    const declared = await rawPost(stack, big, { pat: null });
    expectProblem(declared, 413, 'mcp.request_too_large');

    // Chunked body over the limit → 413 while reading.
    const chunked = await rawPost(stack, big, { chunked: true });
    expectProblem(chunked, 413, 'mcp.request_too_large');

    // Exactly 1 MiB is accepted.
    const base = JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'ping', params: { pad: '' } });
    const padLength = 1024 * 1024 - Buffer.byteLength(base, 'utf8');
    const exact = JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'ping', params: { pad: 'x'.repeat(padLength) } });
    assert.equal(Buffer.byteLength(exact, 'utf8'), 1024 * 1024);
    const accepted = await rawPost(stack, Buffer.from(exact, 'utf8'));
    const doc = expectJsonRpc(accepted);
    assert.deepEqual(doc.result, {});
  });
});

test('MCP-Protocol-Version is negotiated per contract', async () => {
  const contract = loadMcpContract();
  const supported = contract.server.protocol_versions;
  await withStack(async (stack) => {
    const ping = { jsonrpc: '2.0', id: 1, method: 'ping' };

    // Non-initialize without the header → 400 -32602 with requested null.
    const missing = await postMcp(stack, ping, { protocolVersion: null });
    let doc = expectJsonRpc(missing, 400);
    assert.equal(doc.error.code, -32602);
    assert.deepEqual(doc.error.data, { supported, requested: null });
    assert.equal(doc.id, 1);

    // Unsupported versions → 400 -32602, requested echoed.
    for (const bad of ['2026-07-28', '2025-03-26', 'bogus']) {
      const res = await postMcp(stack, ping, { protocolVersion: bad });
      doc = expectJsonRpc(res, 400);
      assert.equal(doc.error.code, -32602);
      assert.deepEqual(doc.error.data, { supported, requested: bad });
    }

    // Both supported versions are accepted.
    for (const version of supported) {
      const res = await postMcp(stack, ping, { protocolVersion: version });
      doc = expectJsonRpc(res);
      assert.deepEqual(doc.result, {});
    }

    // initialize: header optional; when present it must be supported; result version comes from the body.
    const initBody = initializeRequest('2025-06-18', 2);
    const initOk = await postMcp(stack, initBody, { protocolVersion: null });
    doc = expectJsonRpc(initOk);
    assert.equal(doc.result.protocolVersion, '2025-06-18');
    const initWithHeader = await postMcp(stack, initBody, { protocolVersion: '2025-11-25' });
    doc = expectJsonRpc(initWithHeader);
    assert.equal(doc.result.protocolVersion, '2025-06-18');
    const initBadHeader = await postMcp(stack, initBody, { protocolVersion: '2026-07-28' });
    doc = expectJsonRpc(initBadHeader, 400);
    assert.equal(doc.error.code, -32602);
    assert.equal(doc.error.data.requested, '2026-07-28');

    // Notifications also require the header.
    const note = await postMcp(stack, { jsonrpc: '2.0', method: 'notifications/initialized' }, { protocolVersion: null });
    doc = expectJsonRpc(note, 400);
    assert.equal(doc.error.code, -32602);
    assert.equal(doc.id, null);
  });
});

test('malformed JSON, invalid UTF-8 and invalid JSON-RPC envelopes are rejected with 400', async () => {
  await withStack(async (stack) => {
    const auth: McpPostOptions = { protocolVersion: null };

    // Parse errors (before version checks).
    for (const raw of [Buffer.from('{oops', 'utf8'), Buffer.from([0xff, 0xfe, 0xfd]), Buffer.from('', 'utf8'), Buffer.from('   ', 'utf8')]) {
      const res = await rawPost(stack, raw, auth);
      const doc = expectJsonRpc(res, 400);
      assert.equal(doc.error.code, -32700);
      assert.equal(doc.id, null);
    }

    // Batch arrays and non-object payloads → -32600.
    for (const raw of [
      '[{"jsonrpc":"2.0","id":1,"method":"ping"}]',
      '"just-a-string"',
      'null',
      '42',
    ]) {
      const res = await rawPost(stack, raw, auth);
      const doc = expectJsonRpc(res, 400);
      assert.equal(doc.error.code, -32600, raw);
      assert.equal(doc.id, null, raw);
    }

    // Envelope / id / method errors; id is echoed when it is a valid id.
    const cases: Array<[string, string | number | null]> = [
      ['{"jsonrpc":"2.0","id":true,"method":"ping"}', null],
      ['{"jsonrpc":"2.0","id":1.5,"method":"ping"}', null],
      ['{"jsonrpc":"2.0","id":null,"method":"ping"}', null],
      ['{"jsonrpc":"2.0","id":{},"method":"ping"}', null],
      ['{"jsonrpc":"2.0","id":5,"method":""}', 5],
      ['{"jsonrpc":"2.0","id":6}', 6],
      ['{"id":6,"method":"ping"}', 6],
      ['{"jsonrpc":"1.0","id":7,"method":"ping"}', 7],
    ];
    for (const [raw, expectedId] of cases) {
      const res = await rawPost(stack, raw, auth);
      const doc = expectJsonRpc(res, 400);
      assert.equal(doc.error.code, -32600, raw);
      assert.equal(doc.id, expectedId, raw);
    }

    // Envelope errors precede the version check: same malformed payload with a valid version still -32700/-32600.
    const malformedWithVersion = await rawPost(stack, '{oops');
    assert.equal(expectJsonRpc(malformedWithVersion, 400).error.code, -32700);
    const envelopeWithVersion = await rawPost(stack, '{"jsonrpc":"2.0","id":true,"method":"ping"}');
    assert.equal(expectJsonRpc(envelopeWithVersion, 400).error.code, -32600);
    // A valid envelope missing the version header is -32602.
    const noVersion = await rawPost(stack, '{"jsonrpc":"2.0","id":7,"method":"ping"}', { protocolVersion: null });
    const noVersionDoc = expectJsonRpc(noVersion, 400);
    assert.equal(noVersionDoc.error.code, -32602);
    assert.equal(noVersionDoc.id, 7);

    // Valid string/integer ids are echoed with their type; unknown top-level fields are ignored.
    const stringId = await postMcp(stack, { jsonrpc: '2.0', id: 'abc', method: 'ping', extra: true });
    assert.equal(expectJsonRpc(stringId).id, 'abc');
    const zeroId = await postMcp(stack, { jsonrpc: '2.0', id: 0, method: 'ping' });
    assert.equal(expectJsonRpc(zeroId).id, 0);
  });
});

test('notifications return 202 with no body or Content-Type; ping and unknown methods behave per contract', async () => {
  await withStack(async (stack) => {
    for (const payload of [
      { jsonrpc: '2.0', method: 'notifications/initialized' },
      { jsonrpc: '2.0', method: 'notifications/cancelled', params: { requestId: 1 } },
      { jsonrpc: '2.0', method: 'notifications/whatever', params: { x: 1 } },
      { jsonrpc: '2.0', method: 'initialize', params: { protocolVersion: '2025-11-25' } },
    ]) {
      const res = await postMcp(stack, payload);
      assert.equal(res.status, 202, JSON.stringify(payload));
      assert.equal(res.body.length, 0);
      assert.equal(headerValue(res.headers, 'content-type'), undefined);
      assert.ok(headerValue(res.headers, 'x-request-id'));
      assert.equal(headerValue(res.headers, 'cache-control'), 'no-store');
    }

    const ping = await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'ping', params: { ignored: true } });
    assert.deepEqual(expectJsonRpc(ping).result, {});

    const unknown = await postMcp(stack, { jsonrpc: '2.0', id: 2, method: 'no/such/method' });
    const doc = expectJsonRpc(unknown);
    assert.equal(doc.error.code, -32601);
    assert.equal(doc.error.message, 'Method not found');
  });
});

test('initialize params are validated; supported and unsupported requested versions negotiate', async () => {
  await withStack(async (stack) => {
    const cases: Array<[Record<string, unknown>, string]> = [
      [{}, 'params must be an object'],
      [{ params: null }, 'params must be an object'],
      [{ params: [] }, 'params must be an object'],
      [{ params: {} }, 'protocolVersion is required'],
      [{ params: { protocolVersion: 5 } }, 'protocolVersion must be a string'],
      [{ params: { protocolVersion: '2025-11-25' } }, 'capabilities is required'],
      [{ params: { protocolVersion: '2025-11-25', capabilities: [] } }, 'capabilities must be an object'],
      [{ params: { protocolVersion: '2025-11-25', capabilities: {} } }, 'clientInfo is required'],
      [{ params: { protocolVersion: '2025-11-25', capabilities: {}, clientInfo: 'x' } }, 'clientInfo must be an object'],
      [{ params: { protocolVersion: '2025-11-25', capabilities: {}, clientInfo: {} } }, 'clientInfo.name is required'],
      [{ params: { protocolVersion: '2025-11-25', capabilities: {}, clientInfo: { name: 1 } } }, 'clientInfo.name must be a string'],
      [{ params: { protocolVersion: '2025-11-25', capabilities: {}, clientInfo: { name: 'a' } } }, 'clientInfo.version is required'],
      [{ params: { protocolVersion: '2025-11-25', capabilities: {}, clientInfo: { name: 'a', version: 1 } } }, 'clientInfo.version must be a string'],
      [{ params: { protocolVersion: '2025-11-25', capabilities: {}, clientInfo: { name: 'a', version: '1', title: 1 } } }, 'clientInfo.title must be a string'],
    ];
    for (const [payload, message] of cases) {
      const res = await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'initialize', ...payload });
      const doc = expectJsonRpc(res);
      assert.equal(doc.error?.code, -32602, JSON.stringify(payload));
      assert.equal(doc.error?.message, message, JSON.stringify(payload));
    }

    const valid = await postMcp(stack, {
      jsonrpc: '2.0',
      id: 2,
      method: 'initialize',
      params: {
        protocolVersion: '2025-06-18',
        capabilities: { roots: {} },
        clientInfo: { name: 'client', version: '1.0', title: 'Client', extra: 'ignored' },
        unknownField: true,
      },
    });
    const doc = expectJsonRpc(valid);
    assert.equal(doc.result.protocolVersion, '2025-06-18');
  });
});

test('tools/list and tools/call parameter structure is validated as JSON-RPC errors', async () => {
  await withStack(async (stack) => {
    // tools/list accepts omitted/empty/_meta params only.
    for (const params of [undefined, {}, { _meta: {} }, { _meta: { progressToken: 1 } }]) {
      const payload: Record<string, unknown> = { jsonrpc: '2.0', id: 1, method: 'tools/list' };
      if (params !== undefined) payload.params = params;
      const doc = expectJsonRpc(await postMcp(stack, payload));
      assert.ok(Array.isArray(doc.result.tools));
    }
    for (const [params, message] of [
      [{ cursor: 'x' }, 'unexpected field: cursor'],
      [{ _meta: 1 }, '_meta must be an object'],
      [{ _meta: {}, extra: 1 }, 'unexpected field: extra'],
      [[], 'params must be an object'],
    ] as Array<[unknown, string]>) {
      const doc = expectJsonRpc(await postMcp(stack, { jsonrpc: '2.0', id: 2, method: 'tools/list', params }));
      assert.equal(doc.error?.code, -32602);
      assert.equal(doc.error?.message, message);
    }

    // tools/call structural errors are -32602; argument-schema errors are tool errors.
    const structural: Array<[Record<string, unknown>, string]> = [
      [{ jsonrpc: '2.0', id: 3, method: 'tools/call' }, 'params must be an object'],
      [{ jsonrpc: '2.0', id: 3, method: 'tools/call', params: null }, 'params must be an object'],
      [{ jsonrpc: '2.0', id: 3, method: 'tools/call', params: {} }, 'name is required'],
      [{ jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 5 } }, 'name must be a string'],
      [{ jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 'nope' } }, 'Unknown tool: nope'],
      [
        { jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 'feedstock_download_file', arguments: {} } },
        'Unknown tool: feedstock_download_file',
      ],
      [
        { jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 'feedstock_get_project', arguments: [] } },
        'arguments must be an object',
      ],
      [
        { jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 'feedstock_search_projects', extra: 1 } },
        'unexpected field: extra',
      ],
      [
        { jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 'feedstock_search_projects', _meta: 1 } },
        '_meta must be an object',
      ],
    ];
    for (const [payload, message] of structural) {
      const doc = expectJsonRpc(await postMcp(stack, payload));
      assert.equal(doc.error?.code, -32602, JSON.stringify(payload));
      assert.equal(doc.error?.message, message, JSON.stringify(payload));
    }

    // _meta is ignored; omitted arguments default to {}.
    const withMeta = await postMcp(stack, {
      jsonrpc: '2.0',
      id: 4,
      method: 'tools/call',
      params: { name: 'feedstock_search_projects', arguments: {}, _meta: { progressToken: 9 } },
    });
    structuredContent(withMeta);
    const defaults = await postMcp(stack, {
      jsonrpc: '2.0',
      id: 5,
      method: 'tools/call',
      params: { name: 'feedstock_search_projects' },
    });
    structuredContent(defaults);

    // Argument-schema failures are HTTP 200 tool errors, not JSON-RPC errors.
    const bad = await callTool(stack, 'feedstock_search_projects', { rrf_k: 7 });
    const doc = expectJsonRpc(bad);
    assert.equal('error' in doc, false);
    const err = toolErrorText(bad);
    assert.equal(err.code, 'mcp.invalid_arguments');
    assert.equal(err.message, 'invalid arguments: rrf_k: unknown argument');
  });
});

test('request ids follow connector X-Request-Id rules and correlate with center calls', async () => {
  await withStack(async (stack) => {
    // Valid client-supplied id is echoed, logged and forwarded to the center.
    const custom = await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name: 'feedstock_search_projects', arguments: { q: 'x' } } }, {
      headers: { 'X-Request-Id': 'client-req-123' },
    });
    assert.equal(headerValue(custom.headers, 'x-request-id'), 'client-req-123');
    assert.equal(structuredContent(custom).request_id, 'client-req-123');
    assert.equal(headerValue(stack.center.requestsFor('/api/v1/search')[0].headers, 'x-request-id'), 'client-req-123');

    // Invalid id is replaced by a generated connector request id.
    const injected = await postMcp(stack, { jsonrpc: '2.0', id: 2, method: 'tools/call', params: { name: 'feedstock_search_projects', arguments: { q: 'x' } } }, {
      headers: { 'X-Request-Id': 'bad id {"injected":true}' },
    });
    const rid = headerValue(injected.headers, 'x-request-id') ?? '';
    assert.match(rid, /^req_[0-9a-f]{32}$/);
    assert.equal(rid.includes('injected'), false);
    assert.equal(structuredContent(injected).request_id, rid);
    assert.equal(headerValue(stack.center.requestsFor('/api/v1/search')[1].headers, 'x-request-id'), rid);

    // No session or SSE headers are ever issued.
    for (const name of Object.keys(injected.headers)) {
      assert.notEqual(name, 'mcp-session-id');
      assert.equal(name.startsWith('access-control-'), false);
    }
  });
});

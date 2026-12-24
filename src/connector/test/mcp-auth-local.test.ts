// Local-only restriction, Host allowlist and connector-PAT authentication for POST /mcp
// on the dedicated HTTP loopback listener.

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { chmodSync, mkdirSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import net from 'node:net';
import { join } from 'node:path';
import { createMcpEndpoint } from '../src/mcp';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { headerValue } from './helpers/https-client';
import {
  callTool,
  expectJsonRpc,
  expectProblem,
  initializeRequest,
  mcpCenterRequests,
  MCP_PATH,
  postMcp,
} from './helpers/mcp-client';
import { startStack, TEST_ORIGIN, TEST_PAT, type Stack } from './helpers/stack';
import { makeTempDir, removeDir } from './helpers/tmp';

const SECOND_PAT = 'fspat_second_valid_pat_0123456789abcdef';
const WRONG_PAT = 'fspat_wrong_pat_0123456789abcdef';
const Q_MARKER = 'UNIQUE-Q-MARKER-91';
const ALLOWED_LOG_KEYS = new Set([
  'time',
  'level',
  'msg',
  'request_id',
  'method',
  'path',
  'status',
  'duration_ms',
  'code',
  'tool',
  'error_name',
  'error_code',
  // Connector startup events share the same JSON-lines log.
  'listen_host',
  'listen_port',
  'mcp_listen_host',
  'mcp_listen_port',
  'connector_id',
  'software_version',
]);

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('certs-mcp-auth-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

async function withStack(
  options: Partial<Parameters<typeof startStack>[0]> = {},
  fn: (stack: Stack) => Promise<void>,
): Promise<void> {
  const stack = await startStack({ certs, heartbeatIntervalMs: 3_600_000, ...options });
  try {
    await fn(stack);
  } finally {
    await stack.cleanup();
  }
}

test('loopback requests are accepted with no session, SSE or CORS; query strings are ignored', async () => {
  await withStack({}, async (stack) => {
    const res = await postMcp(stack, initializeRequest(), { protocolVersion: null });
    const doc = expectJsonRpc(res);
    assert.equal(doc.result.serverInfo.name, 'feedstock_mcp');
    assert.ok(headerValue(res.headers, 'x-request-id'));
    assert.equal(headerValue(res.headers, 'cache-control'), 'no-store');
    assert.equal(headerValue(res.headers, 'mcp-session-id'), undefined);
    assert.equal(headerValue(res.headers, 'access-control-allow-origin'), undefined);

    // Session / last-event / modern-revision headers are ignored and never echoed.
    const withSession = await postMcp(stack, { jsonrpc: '2.0', id: 2, method: 'tools/list' }, {
      headers: {
        'Mcp-Session-Id': 'client-session-1',
        'Last-Event-ID': 'evt-1',
        'Mcp-Protocol-Version': '2025-11-25',
        'Mcp-Method': 'tools/list',
        'Mcp-Name': 'feedstock_search_projects',
      },
    });
    const listDoc = expectJsonRpc(withSession);
    assert.equal(headerValue(withSession.headers, 'mcp-session-id'), undefined);
    assert.equal(listDoc.result.tools.length, 3);

    // Query strings are not used by /mcp.
    const queryRes = await stack.mcpRequest('/mcp?foo=bar', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'application/json',
        Authorization: `Bearer ${TEST_PAT}`,
        'MCP-Protocol-Version': '2025-11-25',
      },
      body: JSON.stringify({ jsonrpc: '2.0', id: 3, method: 'ping' }),
    });
    assert.equal(queryRes.status, 200);
    assert.deepEqual(queryRes.json.result, {});
  });
});

test('the MCP listener binds loopback IPv4 only; non-loopback peers are rejected before auth or dispatch', async () => {
  const ip = certs.localIPv4[0];
  await withStack({ listenHost: '0.0.0.0' }, async (stack) => {
    // The MCP port must not accept connections on a non-loopback address of this host.
    if (ip !== undefined) {
      const refused = await new Promise<boolean>((resolvePromise) => {
        const socket = net.connect({ host: ip, port: stack.mcpPort });
        const timer = setTimeout(() => {
          socket.destroy();
          resolvePromise(false);
        }, 1500);
        socket.once('connect', () => {
          clearTimeout(timer);
          socket.destroy();
          resolvePromise(false);
        });
        socket.once('error', () => {
          clearTimeout(timer);
          resolvePromise(true);
        });
      });
      assert.equal(refused, true, `MCP port ${stack.mcpPort} must not accept connections on ${ip}`);
    }

    // Handler-level check: a direct non-loopback peer is rejected before Host/auth/dispatch.
    const endpoint = createMcpEndpoint({ config: stack.config, configPath: stack.configPath, logger: stack.connector!.logger });
    const fakeReq = {
      socket: { remoteAddress: ip ?? '192.0.2.10' },
      rawHeaders: ['Host', `127.0.0.1:${stack.mcpPort}`, 'X-Forwarded-For', '127.0.0.1'],
      headers: { host: `127.0.0.1:${stack.mcpPort}`, 'x-forwarded-for': '127.0.0.1' },
      method: 'POST',
      on() {},
      off() {},
    } as any;
    const fakeRes = { on() {}, off() {}, writableEnded: false, destroyed: false } as any;
    await assert.rejects(endpoint.handle(fakeReq, fakeRes, 'req_non_loopback'), (err: any) => {
      assert.equal(err.status, 403);
      assert.equal(err.code, 'access.denied');
      return true;
    });
    assert.equal(mcpCenterRequests(stack).length, 0, 'rejected local check must not call the center');

    // The same token/body is accepted from loopback with an allowed Host.
    const ok = await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'ping' });
    expectJsonRpc(ok);
  });
});

test('Host allowlist accepts only loopback aliases with the exact MCP port and is checked before method/Origin/auth', async () => {
  await withStack({}, async (stack) => {
    const mcpPort = stack.mcpPort;
    for (const host of [
      `127.0.0.1:${mcpPort}`,
      `localhost:${mcpPort}`,
      `LOCALHOST:${mcpPort}`,
      `[::1]:${mcpPort}`,
      `[::1]:${mcpPort}`.toUpperCase(),
    ]) {
      const res = await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'ping' }, { host });
      const doc = expectJsonRpc(res);
      assert.deepEqual(doc.result, {});
    }

    for (const host of [
      `127.0.0.1:${mcpPort + 1}`,
      `127.0.0.1:${stack.port}`,
      `localhost:${stack.port}`,
      `evil.example:${mcpPort}`,
      '127.0.0.1',
      'localhost',
      '[::1]',
      `127.0.0.1:0${mcpPort}`,
      `localhost.:${mcpPort}`,
      `127.0.0.1:${mcpPort},evil.example`,
    ]) {
      const res = await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'ping' }, { host });
      try {
        expectProblem(res, 403, 'access.denied');
      } catch (err) {
        throw new Error(`disallowed host ${JSON.stringify(host)}: ${(err as Error).message}`);
      }
      assert.equal(headerValue(res.headers, 'www-authenticate'), undefined);
      assert.equal(headerValue(res.headers, 'access-control-allow-origin'), undefined);
      assert.equal(res.text.includes(host), false, 'problem must not echo the rejected Host value');
    }

    // Missing Host header.
    const missing = await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'ping' }, { omitHost: true });
    expectProblem(missing, 403, 'access.denied');

    // Order: Host is checked before method, Origin and auth.
    const badHostGet = await postMcp(stack, undefined, {
      method: 'GET',
      host: 'evil.example',
      pat: null,
      protocolVersion: null,
      contentType: null,
      accept: null,
    });
    expectProblem(badHostGet, 403, 'access.denied');
    assert.equal(headerValue(badHostGet.headers, 'allow'), undefined);
    const badHostOrigin = await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'ping' }, {
      host: `127.0.0.1:${mcpPort + 1}`,
      origin: 'https://evil.example',
      pat: null,
    });
    expectProblem(badHostOrigin, 403, 'access.denied');
    // Allowed Host still reaches the method check and Origin check.
    const allowedHostGet = await postMcp(stack, undefined, {
      method: 'GET',
      pat: null,
      protocolVersion: null,
      contentType: null,
      accept: null,
    });
    expectProblem(allowedHostGet, 405, 'mcp.method_not_allowed');
    const allowedHostOrigin = await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'ping' }, {
      origin: 'https://evil.example',
      pat: null,
    });
    expectProblem(allowedHostOrigin, 403, 'access.denied');
    assert.equal(mcpCenterRequests(stack).length, 0);
  });
});

test('any Origin header is rejected with 403 access.denied and no CORS headers', async () => {
  await withStack({}, async (stack) => {
    for (const origin of ['https://evil.example', 'null', 'http://127.0.0.1:3000', TEST_ORIGIN, '   ', '']) {
      const res = await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'ping' }, { origin });
      expectProblem(res, 403, 'access.denied');
      assert.equal(headerValue(res.headers, 'www-authenticate'), undefined);
      assert.equal(headerValue(res.headers, 'access-control-allow-origin'), undefined);
    }
    // Origin is checked before auth and before body parsing: no token and malformed body still 403.
    const noAuth = await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'initialize' }, {
      origin: 'https://evil.example',
      pat: null,
      protocolVersion: null,
    });
    expectProblem(noAuth, 403, 'access.denied');
    const garbage = await postMcp(stack, '{oops', {
      origin: 'https://evil.example',
      contentType: 'text/plain',
      pat: null,
    });
    expectProblem(garbage, 403, 'access.denied');
    assert.equal(mcpCenterRequests(stack).length, 0);
  });
});

test('non-POST methods return 405 with Allow: POST; unknown paths stay 404', async () => {
  await withStack({}, async (stack) => {
    for (const method of ['GET', 'DELETE', 'OPTIONS', 'PUT', 'PATCH']) {
      const res = await postMcp(stack, undefined, { method, pat: null, protocolVersion: null, contentType: null, accept: null });
      expectProblem(res, 405, 'mcp.method_not_allowed');
      assert.equal(headerValue(res.headers, 'allow'), 'POST');
    }
    // HEAD carries no response body by HTTP semantics; status and Allow still apply.
    const head = await postMcp(stack, undefined, { method: 'HEAD', pat: null, protocolVersion: null, contentType: null, accept: null });
    assert.equal(head.status, 405);
    assert.equal(headerValue(head.headers, 'allow'), 'POST');
    assert.equal(headerValue(head.headers, 'content-type'), 'application/problem+json');
    // Method is checked before Origin/auth: OPTIONS with Origin is still 405.
    const options = await postMcp(stack, undefined, { method: 'OPTIONS', origin: 'https://evil.example', pat: null });
    expectProblem(options, 405, 'mcp.method_not_allowed');
    assert.equal(headerValue(options.headers, 'allow'), 'POST');

    for (const path of ['/mcp/', '/mcp/extra', '/other', '/']) {
      const res = await stack.mcpRequest(path, { method: 'POST', headers: { Accept: 'application/json' } });
      expectProblem(res, 404, 'resource.not_found');
    }
  });
});

test('Authorization header is required and must be a valid Bearer token', async () => {
  await withStack({}, async (stack) => {
    const missing = await postMcp(stack, initializeRequest(), { pat: null, protocolVersion: null });
    expectProblem(missing, 401, 'auth.login_required', { wwwAuth: true });
    assert.equal(headerValue(missing.headers, 'www-authenticate'), 'Bearer realm="feedstock-mcp"');

    for (const value of [
      'Basic abc',
      'Bearer',
      'Bearer ',
      'Bearer a b',
      'Token abc',
      'Bearer\tabc def',
      `Bearer ${'x'.repeat(5000)}`,
    ]) {
      const res = await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'ping' }, { authorization: value });
      expectProblem(res, 401, 'auth.token_invalid', { wwwAuth: true });
      assert.equal(headerValue(res.headers, 'www-authenticate'), 'Bearer realm="feedstock-mcp"');
    }

    // tools/list and tools/call require auth too (no unauthenticated exception).
    for (const payload of [
      { jsonrpc: '2.0', id: 1, method: 'tools/list' },
      { jsonrpc: '2.0', id: 2, method: 'tools/call', params: { name: 'feedstock_search_projects', arguments: {} } },
    ]) {
      const res = await postMcp(stack, payload, { pat: null });
      expectProblem(res, 401, 'auth.login_required', { wwwAuth: true });
    }

    // Bearer scheme is case-insensitive and surrounding whitespace is ignored.
    const mixed = await postMcp(stack, { jsonrpc: '2.0', id: 3, method: 'ping' }, {
      authorization: `bEaReR ${TEST_PAT}`,
    });
    expectJsonRpc(mixed);
    assert.equal(mcpCenterRequests(stack).length, 0, 'endpoint auth must not call the center');
  });
});

test('a PAT that does not match the connector PAT is rejected with 401 and never reaches the center', async () => {
  await withStack({}, async (stack) => {
    for (const payload of [
      initializeRequest(),
      { jsonrpc: '2.0', id: 2, method: 'tools/list' },
      { jsonrpc: '2.0', id: 3, method: 'tools/call', params: { name: 'feedstock_search_projects', arguments: { q: Q_MARKER } } },
    ]) {
      const res = await postMcp(stack, payload, { pat: WRONG_PAT });
      expectProblem(res, 401, 'auth.token_invalid', { wwwAuth: true });
      assert.equal(res.text.includes(WRONG_PAT), false);
      assert.equal(res.text.includes(TEST_PAT), false);
    }
    assert.equal(mcpCenterRequests(stack).length, 0);
    assert.equal(stack.logs.join('\n').includes(WRONG_PAT), false, 'wrong PAT must not be logged');
    assert.equal(stack.logs.join('\n').includes(TEST_PAT), false, 'valid PAT must not be logged');
  });
});

test('PAT rotation is picked up immediately; tool calls forward the rotated PAT', async () => {
  await withStack({}, async (stack) => {
    const first = await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'ping' }, { pat: TEST_PAT });
    expectJsonRpc(first);
    stack.writePat(SECOND_PAT);
    const old = await postMcp(stack, { jsonrpc: '2.0', id: 2, method: 'ping' }, { pat: TEST_PAT });
    expectProblem(old, 401, 'auth.token_invalid', { wwwAuth: true });
    const rotated = await postMcp(stack, { jsonrpc: '2.0', id: 3, method: 'ping' }, { pat: SECOND_PAT });
    expectJsonRpc(rotated);

    const search = await callTool(stack, 'feedstock_search_projects', { q: 'x' }, { pat: SECOND_PAT });
    expectJsonRpc(search);
    const req = stack.center.requestsFor('/api/v1/search')[0];
    assert.equal(headerValue(req.headers, 'authorization'), `Bearer ${SECOND_PAT}`);
  });
});

test('missing PAT file returns 503 service.unavailable until a PAT is written; unreadable/empty PAT files are rejected', async () => {
  await withStack({ mcpPat: null }, async (stack) => {
    const missing = await postMcp(stack, initializeRequest(), { pat: TEST_PAT, protocolVersion: null });
    const problem = expectProblem(missing, 503, 'service.unavailable');
    assert.match(problem.detail, /setup|PAT/i, 'detail should point to setup / writing the PAT file');
    assert.equal(problem.detail.includes(stack.patFile), false, 'detail must not leak the PAT file path');
    assert.equal(headerValue(missing.headers, 'www-authenticate'), undefined);
    assert.equal(mcpCenterRequests(stack).length, 0);

    // Writing the PAT file makes the endpoint available without restarting.
    stack.writePat(TEST_PAT);
    expectJsonRpc(await postMcp(stack, { jsonrpc: '2.0', id: 2, method: 'ping' }));

    // Removing it again returns to 503.
    stack.removePat();
    expectProblem(await postMcp(stack, { jsonrpc: '2.0', id: 3, method: 'ping' }), 503, 'service.unavailable');

    // Empty / whitespace-only files.
    for (const content of ['', '   \n\t\r\n']) {
      writeFileSync(stack.patFile, content);
      expectProblem(await postMcp(stack, { jsonrpc: '2.0', id: 4, method: 'ping' }), 503, 'service.unavailable');
    }
    // Control characters, invalid UTF-8 and oversized files.
    writeFileSync(stack.patFile, 'fspat_has\x00null\n');
    expectProblem(await postMcp(stack, { jsonrpc: '2.0', id: 5, method: 'ping' }), 503, 'service.unavailable');
    writeFileSync(stack.patFile, Buffer.from([0xff, 0xfe, 0xfd]));
    expectProblem(await postMcp(stack, { jsonrpc: '2.0', id: 6, method: 'ping' }), 503, 'service.unavailable');
    writeFileSync(stack.patFile, `${'p'.repeat(4097)}\n`);
    expectProblem(await postMcp(stack, { jsonrpc: '2.0', id: 7, method: 'ping' }), 503, 'service.unavailable');

    // A directory where the PAT file should be is unreadable as a PAT file.
    stack.removePat();
    mkdirSync(stack.patFile, { mode: 0o700 });
    expectProblem(await postMcp(stack, { jsonrpc: '2.0', id: 8, method: 'ping' }), 503, 'service.unavailable');
    rmSync(stack.patFile, { recursive: true, force: true });

    // Boundary: a 4096-byte PAT is accepted.
    const longPat = 'p'.repeat(4096);
    stack.writePat(longPat);
    expectJsonRpc(await postMcp(stack, { jsonrpc: '2.0', id: 9, method: 'ping' }, { pat: longPat }));
    // Whitespace around the file content is trimmed before comparison.
    writeFileSync(stack.patFile, `  ${TEST_PAT}  \r\n`);
    expectJsonRpc(await postMcp(stack, { jsonrpc: '2.0', id: 10, method: 'ping' }, { pat: TEST_PAT }));
  });
});

test('PAT is read from the connector.json directory even when storage_dir is configured elsewhere', async () => {
  const externalRoot = makeTempDir('mcp-external-storage-');
  const externalStorage = join(externalRoot, 'nested', 'storage');
  // The previous storage_dir-parent derivation would have looked here; this decoy must be ignored.
  const decoyDir = join(externalRoot, 'nested', 'secrets');
  try {
    await withStack({ storageDir: externalStorage }, async (stack) => {
      assert.equal(stack.config.storage_dir, externalStorage);
      mkdirSync(decoyDir, { recursive: true });
      writeFileSync(join(decoyDir, 'pat.txt'), `${WRONG_PAT}\n`, { mode: 0o600 });

      expectProblem(
        await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'ping' }, { pat: WRONG_PAT }),
        401,
        'auth.token_invalid',
        { wwwAuth: true },
      );
      expectJsonRpc(await postMcp(stack, { jsonrpc: '2.0', id: 2, method: 'ping' }, { pat: TEST_PAT }));

      // Without the real data-directory PAT, the decoy PAT must not make the endpoint available.
      stack.removePat();
      expectProblem(
        await postMcp(stack, { jsonrpc: '2.0', id: 3, method: 'ping' }, { pat: TEST_PAT }),
        503,
        'service.unavailable',
      );
    });
  } finally {
    removeDir(externalRoot);
  }
});

test('PAT symlinks are followed to a readable regular file; dangling links, directories, unreadable files and internal whitespace are rejected', async () => {
  await withStack({}, async (stack) => {
    const realPat = join(stack.dataDir, 'secrets', 'real-pat.txt');
    writeFileSync(realPat, `${TEST_PAT}\n`, { mode: 0o600 });
    rmSync(stack.patFile, { force: true });
    symlinkSync('real-pat.txt', stack.patFile);
    expectJsonRpc(await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'ping' }, { pat: TEST_PAT }));

    // Rotation through the symlink target takes effect immediately.
    writeFileSync(realPat, `${SECOND_PAT}\n`);
    expectProblem(
      await postMcp(stack, { jsonrpc: '2.0', id: 2, method: 'ping' }, { pat: TEST_PAT }),
      401,
      'auth.token_invalid',
      { wwwAuth: true },
    );
    expectJsonRpc(await postMcp(stack, { jsonrpc: '2.0', id: 3, method: 'ping' }, { pat: SECOND_PAT }));

    // Dangling symlink.
    rmSync(stack.patFile, { force: true });
    symlinkSync('missing-pat.txt', stack.patFile);
    expectProblem(await postMcp(stack, { jsonrpc: '2.0', id: 4, method: 'ping' }), 503, 'service.unavailable');

    // Symlink to a directory is not a PAT file.
    const dirTarget = join(stack.dataDir, 'secrets', 'pat-dir');
    mkdirSync(dirTarget);
    rmSync(stack.patFile, { force: true });
    symlinkSync('pat-dir', stack.patFile);
    expectProblem(await postMcp(stack, { jsonrpc: '2.0', id: 5, method: 'ping' }), 503, 'service.unavailable');
    rmSync(stack.patFile, { force: true });
    rmSync(dirTarget, { recursive: true, force: true });

    // Internal whitespace is not a valid single-token PAT.
    writeFileSync(stack.patFile, 'fspat_has internal space\n');
    expectProblem(await postMcp(stack, { jsonrpc: '2.0', id: 6, method: 'ping' }), 503, 'service.unavailable');

    // A real file with no read permission is unavailable (skip when running as root).
    if (typeof process.getuid === 'function' && process.getuid() !== 0) {
      writeFileSync(stack.patFile, `${TEST_PAT}\n`, { mode: 0o600 });
      chmodSync(stack.patFile, 0o000);
      expectProblem(await postMcp(stack, { jsonrpc: '2.0', id: 7, method: 'ping' }), 503, 'service.unavailable');
      chmodSync(stack.patFile, 0o600);
      expectJsonRpc(await postMcp(stack, { jsonrpc: '2.0', id: 8, method: 'ping' }, { pat: TEST_PAT }));
    }
  });
});

test('MCP logs carry only safe metadata: no PAT, Authorization, q, purpose or bodies', async () => {
  await withStack({}, async (stack) => {
    // initialize, a search with a marker query, an invalid-args tool error and an auth failure.
    await postMcp(stack, initializeRequest(), { protocolVersion: null });
    await callTool(stack, 'feedstock_search_projects', { q: Q_MARKER, tags: ['SECRET-TAG-77'] });
    await callTool(stack, 'feedstock_search_projects', { q: Q_MARKER, rrf_k: 7 });
    await postMcp(stack, { jsonrpc: '2.0', id: 9, method: 'tools/call', params: { name: 'feedstock_request_access', arguments: { resource_type: 'file', resource_id: '00000000-0000-0000-0000-000000000000', action: 'view', purpose: 'SECRET-PURPOSE-88' } } });
    await postMcp(stack, { jsonrpc: '2.0', id: 10, method: 'ping' }, { pat: WRONG_PAT });
    const injection = await postMcp(stack, { jsonrpc: '2.0', id: 11, method: 'ping' }, {
      headers: { 'X-Request-Id': 'bad id {"injected":true}' },
    });
    expectJsonRpc(injection);
    assert.equal(headerValue(injection.headers, 'x-request-id')?.includes('injected'), false);

    const logs = stack.logs.join('\n');
    for (const secret of [TEST_PAT, WRONG_PAT, Q_MARKER, 'SECRET-TAG-77', 'SECRET-PURPOSE-88', 'Bearer ', 'Authorization', 'injected']) {
      assert.equal(logs.includes(secret), false, `MCP logs must not contain ${secret}`);
    }

    const records = stack.logRecords();
    assert.ok(records.length > 0);
    const mcpRecords = records.filter(
      (record) =>
        record.msg.startsWith('mcp ') || (record.msg === 'request completed' && record.path === MCP_PATH),
    );
    assert.ok(mcpRecords.length >= 6);
    for (const record of mcpRecords) {
      for (const key of Object.keys(record)) {
        assert.ok(ALLOWED_LOG_KEYS.has(key), `unexpected log field ${key}`);
      }
    }
    const requestLogs = records.filter((record) => record.msg === 'request completed' && record.path === MCP_PATH);
    assert.ok(requestLogs.length >= 6, 'every /mcp request must produce a request log');
    for (const log of requestLogs) {
      assert.equal(log.method, 'POST');
      assert.match(log.request_id, /^[A-Za-z0-9_.-]{1,128}$/);
      assert.equal(typeof log.status, 'number');
      assert.equal(typeof log.duration_ms, 'number');
    }
    const toolLogs = records.filter((record) => record.msg === 'mcp tool call');
    assert.ok(toolLogs.length >= 3, 'tool calls must be logged with safe metadata');
    for (const log of toolLogs) {
      assert.equal(typeof log.tool, 'string');
      assert.match(log.request_id, /^[A-Za-z0-9_.-]{1,128}$/);
    }
    const errorLogs = toolLogs.filter((log) => log.code === 'mcp.invalid_arguments');
    assert.ok(errorLogs.length >= 1, 'tool errors must log the error code');

    // A valid client-supplied request id is echoed and used in logs.
    const custom = await postMcp(stack, { jsonrpc: '2.0', id: 12, method: 'ping' }, {
      headers: { 'X-Request-Id': 'client-req-123' },
    });
    assert.equal(headerValue(custom.headers, 'x-request-id'), 'client-req-123');
    assert.ok(stack.logRecords().some((record) => record.request_id === 'client-req-123'));
  });
});

test('existing /v1 ingest and fetch routes keep working on the HTTPS port while /mcp is served only on the HTTP MCP port', async () => {
  await withStack({}, async (stack) => {
    const { request } = stack.snapshot({ name: 'mcp-regression-project', tags: [] }, [
      { path: 'doc.md', content: 'mcp regression', summary: 'doc', classification: 'L1' },
    ]);
    const ingested = await stack.ingest(request);
    assert.equal(ingested.status, 200, ingested.text);
    const project = stack.center.projects.get('mcp-regression-project')!;
    const file = project.current.get('doc.md')!;
    stack.center.registerTicket({
      ticket: 'fst_mcp_regression_ticket_0123456789abcdef',
      file_id: file.file_id,
      project_name: 'mcp-regression-project',
      project_id: project.project_id,
      path: 'doc.md',
      content_hash: file.content_hash,
    });
    const fetched = await stack.fetch(file.file_id, 'fst_mcp_regression_ticket_0123456789abcdef');
    assert.equal(fetched.status, 200, fetched.text);
    assert.equal(fetched.text, 'mcp regression');

    // The HTTPS connector port no longer serves /mcp: 404 resource.not_found for POST or GET.
    for (const method of ['POST', 'GET']) {
      const onHttps = await stack.request('/mcp', {
        method,
        headers: {
          'Content-Type': 'application/json',
          Accept: 'application/json',
          Authorization: `Bearer ${TEST_PAT}`,
          'MCP-Protocol-Version': '2025-11-25',
        },
        body: method === 'POST' ? JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'ping' }) : undefined,
      });
      expectProblem(onHttps, 404, 'resource.not_found');
    }
    // The MCP HTTP port serves only POST /mcp: no /v1/*, no /health, no CORS.
    for (const path of ['/v1/projects/ingest', '/v1/files/content', '/health']) {
      const res = await stack.mcpRequest(path, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
        body: '{}',
      });
      expectProblem(res, 404, 'resource.not_found');
    }
    // /mcp still answers on its HTTP loopback port after /v1 traffic.
    expectJsonRpc(await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'ping' }));
  });
});

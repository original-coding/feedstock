// Local MCP center client: total request deadline (not socket idle), tool error mapping and
// cancellation when the MCP client disconnects.

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import https from 'node:https';
import { readFileSync } from 'node:fs';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { FakeCenter } from './helpers/fake-center';
import { expectJsonRpc, postMcp } from './helpers/mcp-client';
import { startStack, TEST_PAT } from './helpers/stack';
import { makeTempDir, removeDir } from './helpers/tmp';
import { CenterUnreachableError, McpCenterClient } from '../src/mcp-center';
import { executeTool } from '../src/mcp-tools';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('certs-mcp-center-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

const sleep = (ms: number): Promise<void> => new Promise((resolvePromise) => setTimeout(resolvePromise, ms));

test('center requests time out on the total deadline even when the response trickles slowly', async () => {
  const center = new FakeCenter({ certs, credential: 'fsc_test_credential_0123456789abcdef', pats: [TEST_PAT] });
  await center.start();
  let interval: NodeJS.Timeout | undefined;
  try {
    // Write a small chunk every 75ms and never finish: an idle timeout would keep resetting.
    center.setRoute('/api/v1/search', (exchange) => {
      exchange.res.writeHead(200, { 'Content-Type': 'application/json' });
      exchange.res.write('{"schema_version":"1"');
      interval = setInterval(() => {
        if (!exchange.res.destroyed && !exchange.res.writableEnded) exchange.res.write(' ');
      }, 75);
      exchange.res.on('close', () => {
        if (interval !== undefined) {
          clearInterval(interval);
          interval = undefined;
        }
      });
    });
    const client = new McpCenterClient({ centerUrl: center.url, caCertFile: certs.caCert, timeoutMs: 300 });

    const started = Date.now();
    const outcome = await Promise.race([
      client.post(TEST_PAT, '/api/v1/search', undefined, undefined, 'req_deadline').then(
        () => 'resolved',
        (err: unknown) => err,
      ),
      sleep(3_000).then(() => 'guard-timeout'),
    ]);
    const elapsed = Date.now() - started;
    assert.ok(outcome instanceof CenterUnreachableError, `expected CenterUnreachableError, got ${String(outcome)}`);
    assert.ok(elapsed >= 250, `deadline fired too early (${elapsed}ms)`);
    assert.ok(elapsed < 1_500, `deadline should cover the whole request, not reset per chunk (${elapsed}ms)`);

    // The same failure maps to the documented tool error code.
    const executed = await Promise.race([
      executeTool('feedstock_search_projects', { q: 'x' }, { pat: TEST_PAT, requestId: 'req_tool_deadline', center: client }),
      sleep(3_000).then(() => undefined),
    ]);
    assert.ok(executed !== undefined, 'tool call must not hang past the deadline');
    assert.equal(executed.error?.code, 'mcp.center_unreachable');
    assert.equal(executed.error?.request_id, 'req_tool_deadline');
  } finally {
    if (interval !== undefined) clearInterval(interval);
    await center.stop();
  }
});

test('an aborted signal cancels a pending center request immediately', async () => {
  const center = new FakeCenter({ certs, credential: 'fsc_test_credential_0123456789abcdef', pats: [TEST_PAT] });
  await center.start();
  try {
    center.setRoute('/api/v1/projects/detail', () => {
      // Accept the request and never answer it.
    });
    const client = new McpCenterClient({ centerUrl: center.url, caCertFile: certs.caCert, timeoutMs: 15_000 });

    // Pre-aborted signal rejects without issuing a request.
    const preAborted = new AbortController();
    preAborted.abort();
    await assert.rejects(
      () => client.post(TEST_PAT, '/api/v1/projects/detail', undefined, undefined, 'req_pre', preAborted.signal),
      CenterUnreachableError,
    );
    assert.equal(center.requestsFor('/api/v1/projects/detail').length, 0);

    const controller = new AbortController();
    const started = Date.now();
    const pending = client.post(TEST_PAT, '/api/v1/projects/detail', undefined, undefined, 'req_abort', controller.signal);
    while (center.requestsFor('/api/v1/projects/detail').length === 0 && Date.now() - started < 3_000) await sleep(20);
    assert.equal(center.requestsFor('/api/v1/projects/detail').length, 1, 'center request should be in flight');
    controller.abort();
    await assert.rejects(() => pending, CenterUnreachableError);
    assert.ok(Date.now() - started < 1_500, 'abort should settle promptly');
  } finally {
    await center.stop();
  }
});

test('MCP client disconnect cancels the in-flight center request and leaves the endpoint responsive', async () => {
  const stack = await startStack({ certs, heartbeatIntervalMs: 3_600_000 });
  try {
    let centerStartedAt = 0;
    let centerAbortedAt = 0;
    stack.center.setRoute('/api/v1/search', (exchange) => {
      centerStartedAt = Date.now();
      exchange.res.on('close', () => {
        if (!exchange.res.writableEnded) centerAbortedAt = Date.now();
      });
      // Never respond: only a client cancellation should end this request.
    });

    const body = JSON.stringify({
      jsonrpc: '2.0',
      id: 1,
      method: 'tools/call',
      params: { name: 'feedstock_search_projects', arguments: { q: 'x' } },
    });
    const req = https.request(
      {
        hostname: '127.0.0.1',
        port: stack.port,
        path: '/mcp',
        method: 'POST',
        agent: false,
        ca: readFileSync(certs.caCert),
        headers: {
          'Content-Type': 'application/json',
          Accept: 'application/json, text/event-stream',
          Authorization: `Bearer ${TEST_PAT}`,
          'MCP-Protocol-Version': '2025-11-25',
          'Content-Length': String(Buffer.byteLength(body)),
        },
      },
      () => undefined,
    );
    req.on('error', () => undefined);
    req.end(body);

    const waitStart = Date.now();
    while (stack.center.requestsFor('/api/v1/search').length === 0 && Date.now() - waitStart < 3_000) await sleep(20);
    assert.equal(stack.center.requestsFor('/api/v1/search').length, 1, 'center search request should be in flight');

    req.destroy();
    const abortWaitStart = Date.now();
    while (centerAbortedAt === 0 && Date.now() - abortWaitStart < 3_000) await sleep(20);
    assert.ok(centerAbortedAt > 0, 'in-flight center request must be cancelled after the MCP client disconnects');
    assert.ok(centerAbortedAt - centerStartedAt < 2_000, 'cancellation should be prompt');

    // No response was sent for the cancelled call and the endpoint keeps serving new requests.
    const ping = await postMcp(stack, { jsonrpc: '2.0', id: 2, method: 'ping' });
    expectJsonRpc(ping);
    // The cancelled tool call is logged with safe metadata only (no PAT or query value).
    const toolLogs = stack.logRecords().filter((record) => record.msg === 'mcp tool call');
    assert.ok(toolLogs.length >= 1, 'cancelled tool call should be logged');
    assert.equal(toolLogs[0].tool, 'feedstock_search_projects');
    assert.equal(stack.logs.join('\n').includes(TEST_PAT), false);
    assert.equal(stack.logs.join('\n').includes('"q"'), false);
  } finally {
    await stack.cleanup();
  }
});

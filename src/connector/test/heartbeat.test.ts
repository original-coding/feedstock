import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { headerValue } from './helpers/https-client';
import { startStack, sha256, TEST_CREDENTIAL, TEST_PAT, type Stack } from './helpers/stack';
import { makeTempDir, removeDir } from './helpers/tmp';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('certs-heartbeat-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

function sleep(ms: number): Promise<void> {
  return new Promise((resolvePromise) => setTimeout(resolvePromise, ms));
}

async function waitFor(predicate: () => boolean, timeoutMs = 3000, label = 'condition'): Promise<void> {
  const start = Date.now();
  while (!predicate()) {
    if (Date.now() - start > timeoutMs) throw new Error(`timed out waiting for ${label}`);
    await sleep(10);
  }
}

test('heartbeat: sent immediately on startup with the documented fields, then every configured interval', async () => {
  const stack = await startStack({ certs, heartbeatIntervalMs: 70 });
  try {
    await waitFor(() => stack.center.heartbeatRequests().length >= 1, 2000, 'first heartbeat');
    const first = stack.center.heartbeatRequests()[0];
    assert.equal(first.method, 'POST');
    assert.equal(first.path, '/api/v1/connector/heartbeat');
    assert.equal(first.headers.authorization, undefined, 'heartbeat never sends a user token');
    assert.equal(first.headers['x-feedstock-connector-token'], TEST_CREDENTIAL);
    assert.match(headerValue(first.headers, 'x-request-id') ?? '', /^[A-Za-z0-9_.-]{1,128}$/);
    assert.deepEqual(Object.keys(first.json).sort(), [
      'disk_capacity_bytes',
      'disk_used_bytes',
      'fetch_url',
      'schema_version',
      'software_version',
    ]);
    assert.equal(first.json.schema_version, '1');
    assert.equal(first.json.fetch_url, `https://localhost:${stack.port}/v1/files/content`);
    assert.equal(first.json.software_version, '0.1.0-test');
    assert.ok(Number.isInteger(first.json.disk_capacity_bytes));
    assert.ok(first.json.disk_capacity_bytes > 0, 'disk capacity comes from statfs on storage_dir');
    assert.ok(Number.isInteger(first.json.disk_used_bytes));
    assert.ok(first.json.disk_used_bytes >= 0);
    assert.ok(first.json.disk_used_bytes <= first.json.disk_capacity_bytes);

    // The interval is configurable (70ms here): several more heartbeats arrive promptly.
    await waitFor(() => stack.center.heartbeatRequests().length >= 4, 2000, 'periodic heartbeats');
    const timestamps = stack.center.heartbeatRequests().map((r) => r.headers['x-request-id']);
    assert.equal(new Set(timestamps).size, timestamps.length, 'each heartbeat has its own request id');

    // After stop, no further heartbeats are sent.
    await stack.stopConnector();
    const countAfterStop = stack.center.heartbeatRequests().length;
    await sleep(250);
    assert.equal(stack.center.heartbeatRequests().length, countAfterStop, 'stopped connector sends no heartbeats');
  } finally {
    await stack.cleanup();
  }
});

test('heartbeat failures are logged and retried on the next interval without breaking ingest/fetch', async () => {
  const stack = await startStack({ certs, heartbeatIntervalMs: 60 });
  try {
    const initial = stack.snapshot({ name: 'hb-resilient', tags: [] }, [
      { path: 'a.md', content: 'hello', summary: 'A', classification: 'L1' },
    ]);
    const ingested = await stack.ingest(initial.request);
    assert.equal(ingested.status, 200, ingested.text);

    // Center rejects heartbeats with HTTP 500...
    stack.center.setHeartbeatAlwaysFail(true);
    await waitFor(
      () => stack.logRecords().filter((r) => r.msg === 'heartbeat rejected by center').length >= 1,
      2000,
      'heartbeat rejection log',
    );
    const rejectedLog = stack.logRecords().find((r) => r.msg === 'heartbeat rejected by center')!;
    assert.equal(rejectedLog.level, 'warn');
    assert.equal(rejectedLog.status, 500);
    assert.equal(rejectedLog.code, 'internal.error');
    assert.match(rejectedLog.request_id, /^[A-Za-z0-9_.-]{1,128}$/);

    // ...while ingest and fetch keep working.
    const second = stack.snapshot({ name: 'hb-resilient', tags: [] }, [
      { path: 'a.md', content: 'hello two', summary: 'A2', classification: 'L1' },
    ]);
    const updated = await stack.ingest(second.request);
    assert.equal(updated.status, 200, updated.text);
    assert.equal(updated.json.status, 'updated');
    const fileId = stack.center.projects.get('hb-resilient')!.current.get('a.md')!.file_id;
    const ticket = 'fst_heartbeat_ticket_0123456789abcdef0123456789';
    stack.center.registerTicket({
      ticket,
      file_id: fileId,
      project_name: 'hb-resilient',
      path: 'a.md',
      content_hash: sha256('hello two'),
    });
    const fetched = await stack.fetch(fileId, ticket);
    assert.equal(fetched.status, 200, fetched.text);
    assert.equal(fetched.text, 'hello two');

    // When the center recovers, the next interval succeeds (no more rejection logs, requests continue).
    stack.center.setHeartbeatAlwaysFail(false);
    const rejectedBefore = stack.logRecords().filter((r) => r.msg === 'heartbeat rejected by center').length;
    const requestsBefore = stack.center.heartbeatRequests().length;
    await waitFor(() => stack.center.heartbeatRequests().length >= requestsBefore + 3, 2000, 'recovered heartbeats');
    assert.equal(
      stack.logRecords().filter((r) => r.msg === 'heartbeat rejected by center').length,
      rejectedBefore,
      'no rejection after the center recovers',
    );

    // A dropped connection is logged as a transport failure and also retried.
    stack.center.setHeartbeatFailures(2, 'destroy');
    await waitFor(
      () => stack.logRecords().filter((r) => r.msg === 'heartbeat failed').length >= 2,
      2000,
      'heartbeat transport failure logs',
    );
    const failedLog = stack.logRecords().find((r) => r.msg === 'heartbeat failed')!;
    assert.equal(failedLog.level, 'warn');
    assert.equal(failedLog.error_name, 'CenterUnavailableError');
    const requestsAfterDrop = stack.center.heartbeatRequests().length;
    await waitFor(
      () => stack.center.heartbeatRequests().length >= requestsAfterDrop + 2,
      2000,
      'recovery after transport failures',
    );
    assert.equal(stack.logRecords().filter((r) => r.msg === 'heartbeat failed').length, 2);

    // Logs never contain credentials, PATs, tickets or file content.
    const allLogs = stack.logs.join('\n');
    assert.equal(allLogs.includes(TEST_CREDENTIAL), false);
    assert.equal(allLogs.includes(TEST_PAT), false);
    assert.equal(allLogs.includes(ticket), false);
    assert.equal(allLogs.includes('hello two'), false);
    for (const line of stack.logs) assert.doesNotThrow(() => JSON.parse(line));
  } finally {
    await stack.cleanup();
  }
});

test('heartbeat survives the center being unreachable at startup and resumes when it returns', async () => {
  const stack = await startStack({ certs, heartbeatIntervalMs: 60 });
  try {
    const port = stack.center.port;
    await waitFor(() => stack.center.heartbeatRequests().length >= 1, 2000, 'initial heartbeat');
    const initialHeartbeats = stack.center.heartbeatRequests().length;
    await stack.center.stop();
    stack.center.requests = [];
    await waitFor(
      () => stack.logRecords().filter((r) => r.msg === 'heartbeat failed').length >= 1,
      2000,
      'heartbeat failure while center down',
    );
    // The connector process stays healthy: local validation still answers (422 for a bad body).
    const local = await stack.ingest(null, { rawBody: '{bad' });
    assert.equal(local.status, 422, local.text);
    assert.equal(local.json.code, 'ingest.invalid_snapshot');

    // Bring the center back on the same address; the next interval reconnects.
    await stack.center.start(port);
    await waitFor(
      () => stack.center.heartbeatRequests().length >= 1,
      2500,
      'heartbeat after center restart',
    );
    const recovered = stack.center.heartbeatRequests()[0];
    assert.equal(recovered.path, '/api/v1/connector/heartbeat');
    assert.ok(initialHeartbeats >= 1);
  } finally {
    await stack.cleanup();
  }
});

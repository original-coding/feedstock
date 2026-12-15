import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { errorFailure } from './helpers/fake-center';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { headerValue, type HttpResult } from './helpers/https-client';
import { startStack, TEST_CREDENTIAL, TEST_PAT } from './helpers/stack';
import { makeTempDir, removeDir } from './helpers/tmp';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('certs-sensitive-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

const CONTENT_MARKER = 'TOP_SECRET_FILE_CONTENT_MARKER_9f3a';
const SUMMARY_MARKER = 'SECRET_SUMMARY_MARKER_7c21';
const TICKET_OK = 'fst_sensitive_ticket_ok_0123456789abcdef0123456789';
const TICKET_UNKNOWN = 'fst_sensitive_ticket_unknown_0123456789abcdef0123';
const WRONG_CREDENTIAL = 'fsc_SECRET_WRONG_CREDENTIAL_0123456789';
const WRONG_PAT = 'fspat_SECRET_WRONG_PAT_0123456789abcdef';
const SECOND_PAT = 'fspat_SECOND_VALID_PAT_0123456789abcdef';

function sleep(ms: number): Promise<void> {
  return new Promise((resolvePromise) => setTimeout(resolvePromise, ms));
}

test('logs, problems and headers never disclose PATs, connector credentials, tickets, request bodies or file content', async () => {
  const stack = await startStack({ certs, heartbeatIntervalMs: 60 });
  const problems: HttpResult[] = [];
  const isProblem = (res: HttpResult) => res.status >= 400;
  const record = (res: HttpResult) => {
    if (isProblem(res)) problems.push(res);
    return res;
  };
  try {
    stack.center.acceptPat(SECOND_PAT);

    // 1. Successful ingest with secret file content.
    const published = stack.snapshot(
      { name: 'sensitive-project', summary: 'public summary', tags: ['t'] },
      [{ path: 'secret/doc.md', content: CONTENT_MARKER, summary: 'doc', classification: 'L2' }],
    );
    const created = record(await stack.ingest(published.request, { headers: { 'X-Request-Id': 'req-sensitive-1' } }));
    assert.equal(created.status, 200, created.text);
    const project = stack.center.projects.get('sensitive-project')!;
    const fileId = project.current.get('secret/doc.md')!.file_id;
    const contentHash = project.current.get('secret/doc.md')!.content_hash;

    // 2. Local validation failure whose request body embeds sensitive markers.
    const badRequest = JSON.parse(JSON.stringify(published.request));
    badRequest.files[0].path = '../outside.md';
    badRequest.files[0].summary = SUMMARY_MARKER;
    badRequest.project.summary = SUMMARY_MARKER;
    const bad = record(await stack.ingest(null, { rawBody: JSON.stringify(badRequest) }));
    assert.equal(bad.status, 422, bad.text);
    assert.equal(bad.json.code, 'validation.failed');
    assert.equal(bad.text.includes(SUMMARY_MARKER), false, 'validation problems do not echo request values');
    assert.equal(bad.text.includes(CONTENT_MARKER), false);

    // 3. Auth failures with attacker-supplied secrets (must not be echoed into problems or logs).
    const wrongConnector = record(await stack.ingest(published.request, { credential: WRONG_CREDENTIAL }));
    assert.equal(wrongConnector.status, 401);
    assert.equal(wrongConnector.json.code, 'connector.credential_invalid');
    const malformedAuth = record(
      await stack.ingest(published.request, { pat: null, headers: { Authorization: `Bearer ${WRONG_PAT} extra` } }),
    );
    assert.equal(malformedAuth.status, 401);
    const wrongPat = record(await stack.ingest(published.request, { pat: WRONG_PAT }));
    assert.equal(wrongPat.status, 401, wrongPat.text);
    assert.equal(wrongPat.json.code, 'auth.token_invalid');

    // 4. Request id that tries to inject fields into logs: invalid, so it is replaced.
    const injected = record(
      await stack.ingest(published.request, { headers: { 'X-Request-Id': 'bad id {"injected":true}' } }),
    );
    assert.equal(injected.status, 200, injected.text);
    assert.equal(headerValue(injected.headers, 'x-request-id')?.includes('injected'), false);

    // 5. Fetch success, unknown ticket, and local blob failure.
    stack.center.registerTicket({
      ticket: TICKET_OK,
      file_id: fileId,
      project_name: 'sensitive-project',
      project_id: project.project_id,
      path: 'secret/doc.md',
      content_hash: contentHash,
    });
    const fetched = await stack.fetch(fileId, TICKET_OK, { origin: 'https://web.test' });
    assert.equal(fetched.status, 200, fetched.text);
    assert.equal(fetched.text, CONTENT_MARKER, 'the authorized caller still receives the bytes');

    const unknown = record(await stack.fetch(fileId, TICKET_UNKNOWN, { origin: 'https://web.test' }));
    assert.equal(unknown.status, 401, unknown.text);
    assert.equal(unknown.text.includes(TICKET_UNKNOWN), false);
    assert.equal(unknown.text.includes(CONTENT_MARKER), false);

    // Tamper with the blob: the failure problem must not contain file content or the hash preimage.
    const blob = join(stack.storageDir, 'blobs', 'sha256', contentHash);
    writeFileSync(blob, 'TAMPERED_SECRET_BYTES_5555');
    const ticketBadBlob = 'fst_sensitive_ticket_badblob_0123456789abcdef0123';
    stack.center.registerTicket({
      ticket: ticketBadBlob,
      file_id: fileId,
      project_name: 'sensitive-project',
      project_id: project.project_id,
      path: 'secret/doc.md',
      content_hash: contentHash,
    });
    const badBlob = record(await stack.fetch(fileId, ticketBadBlob, { origin: 'https://web.test' }));
    assert.equal(badBlob.status, 503, badBlob.text);
    assert.equal(badBlob.text.includes('TAMPERED_SECRET_BYTES_5555'), false);
    assert.equal(badBlob.text.includes(CONTENT_MARKER), false);
    writeFileSync(blob, CONTENT_MARKER);

    // 6. Center error passthrough: center detail is forwarded, but connector adds no secrets.
    stack.center.failNextIngest(errorFailure(422, 'ingest.hash_mismatch', 'Snapshot hash does not match.'));
    const next = stack.snapshot(
      { name: 'sensitive-project', summary: 'public summary', tags: ['t'] },
      [{ path: 'secret/doc.md', content: `${CONTENT_MARKER}-2`, summary: 'doc', classification: 'L2' }],
    );
    const centerError = record(await stack.ingest(next.request, { headers: { 'X-Request-Id': 'req-sensitive-center' } }));
    assert.equal(centerError.status, 422);
    assert.equal(centerError.json.code, 'ingest.hash_mismatch');
    assert.equal(centerError.json.detail, 'Snapshot hash does not match.');
    assert.equal(centerError.text.includes(CONTENT_MARKER), false);

    // 7. Heartbeat failure logs (temporary) to cover that code path for leaks.
    stack.center.setHeartbeatAlwaysFail(true);
    const deadline = Date.now() + 2000;
    while (
      Date.now() < deadline &&
      stack.logRecords().filter((r) => r.msg === 'heartbeat rejected by center').length === 0
    ) {
      await sleep(15);
    }
    stack.center.setHeartbeatAlwaysFail(false);
    assert.ok(stack.logRecords().some((r) => r.msg === 'heartbeat rejected by center'));
    await sleep(100);

    // --- Assertions on logs ---
    const allLogs = stack.logs.join('\n');
    const forbiddenSecrets = [
      TEST_PAT,
      TEST_CREDENTIAL,
      SECOND_PAT,
      WRONG_PAT,
      WRONG_CREDENTIAL,
      TICKET_OK,
      TICKET_UNKNOWN,
      ticketBadBlob,
      CONTENT_MARKER,
      SUMMARY_MARKER,
      'TAMPERED_SECRET_BYTES_5555',
      'Bearer ',
      'Authorization',
      'X-Feedstock-Connector-Token',
      'injected',
      stack.dataDir,
      stack.storageDir,
    ];
    for (const secret of forbiddenSecrets) {
      assert.equal(allLogs.includes(secret), false, `logs must not contain ${secret.slice(0, 24)}...`);
    }
    // Logs are JSON lines with request metadata and error codes only.
    for (const line of stack.logs) {
      const rec = JSON.parse(line);
      assert.equal(typeof rec.time, 'string');
      assert.ok(['info', 'warn', 'error'].includes(rec.level));
      assert.equal(typeof rec.msg, 'string');
    }
    const requestLogs = stack.logRecords().filter((r) => r.msg === 'request completed');
    assert.ok(requestLogs.length >= 8);
    for (const log of requestLogs) {
      assert.equal(typeof log.request_id, 'string');
      assert.match(log.request_id, /^[A-Za-z0-9_.-]{1,128}$/);
      assert.equal(typeof log.method, 'string');
      assert.equal(typeof log.path, 'string');
      assert.ok(!log.path.includes('?'), 'query strings are not logged (ticket/file ids stay out of logs)');
      assert.equal(typeof log.status, 'number');
      assert.equal(typeof log.duration_ms, 'number');
    }
    const problemLogs = requestLogs.filter((r) => r.status >= 400);
    assert.ok(problemLogs.every((r) => typeof r.code === 'string' && r.code.length > 0), 'error request logs include an error code');
    assert.ok(requestLogs.some((r) => r.path === '/v1/projects/ingest' && r.status === 200));
    assert.ok(requestLogs.some((r) => r.path === '/v1/files/content' && r.status === 200));
    assert.ok(requestLogs.some((r) => r.path === '/v1/files/content' && r.status === 401));
    // The generated request id is echoed and logged, and never contains injected content.
    const injectedLog = requestLogs.find((r) => r.request_id === headerValue(injected.headers, 'x-request-id'));
    assert.ok(injectedLog);
    assert.match(injectedLog.request_id, /^req_[a-f0-9]{32}$/);

    // --- Assertions on error responses ---
    assert.ok(problems.length >= 6);
    for (const p of problems) {
      assert.equal(headerValue(p.headers, 'content-type'), 'application/problem+json');
      assert.equal(headerValue(p.headers, 'x-feedstock-content-hash'), undefined);
      const rid = headerValue(p.headers, 'x-request-id');
      assert.ok(rid);
      assert.equal(p.json.request_id, rid);
      for (const secret of [
        TEST_PAT,
        TEST_CREDENTIAL,
        WRONG_PAT,
        WRONG_CREDENTIAL,
        TICKET_OK,
        TICKET_UNKNOWN,
        ticketBadBlob,
        CONTENT_MARKER,
        SUMMARY_MARKER,
        'TAMPERED_SECRET_BYTES_5555',
      ]) {
        assert.equal(p.text.includes(secret), false, `problem response must not contain ${secret.slice(0, 24)}...`);
      }
    }

    // Nothing sensitive leaked into the local storage JSON either (only hashes/content-addressed blobs).
    const currentText = readFileSync(
      join(stack.storageDir, 'current', `${require('node:crypto').createHash('sha256').update('sensitive-project').digest('hex')}.json`),
      'utf8',
    );
    assert.equal(currentText.includes(CONTENT_MARKER), false);
    assert.equal(currentText.includes(TEST_PAT), false);
  } finally {
    await stack.cleanup();
  }
});

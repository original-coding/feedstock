import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, unlinkSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { projectKey } from '../src/canonical';
import { encodeRFC5987 } from '../src/http';
import type { SnapshotManifest } from '../src/types';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { errorFailure } from './helpers/fake-center';
import { headerValue } from './helpers/https-client';
import { startStack, sha256, TEST_CREDENTIAL, TEST_ORIGIN, type Stack } from './helpers/stack';
import { makeTempDir, removeDir } from './helpers/tmp';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('certs-fetch-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

const TICKET_A = 'fst_ticket_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa';
const TICKET_B = 'fst_ticket_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb';
const TICKET_C = 'fst_ticket_cccccccccccccccccccccccccccccccccccccccc';

interface PublishedFile {
  path: string;
  content: Buffer;
  contentHash: string;
  summary: string;
  fileId: string;
}

interface Published {
  projectName: string;
  projectId: string;
  snapshotHash: string;
  file: PublishedFile;
}

async function publish(
  stack: Stack,
  options: { projectName?: string; path?: string; content?: Buffer; classification?: string } = {},
): Promise<Published> {
  const projectName = options.projectName ?? 'fetch-project';
  const filePath = options.path ?? '收入/周报 2026.md';
  const content = options.content ?? Buffer.from([0x00, 0x01, 0x02, 0xfe, 0xff, 0x0a]);
  const { request } = stack.snapshot({ name: projectName, summary: 'Fetch test', tags: [] }, [
    { path: filePath, content, summary: 'Weekly report', classification: options.classification ?? 'L2' },
  ]);
  const res = await stack.ingest(request);
  assert.equal(res.status, 200, res.text);
  const project = stack.center.projects.get(projectName)!;
  const current = project.current.get(filePath)!;
  return {
    projectName,
    projectId: project.project_id,
    snapshotHash: res.json.snapshot_hash,
    file: {
      path: filePath,
      content,
      contentHash: current.content_hash,
      summary: 'Weekly report',
      fileId: current.file_id,
    },
  };
}

function blobPath(stack: Stack, hash: string): string {
  return join(stack.storageDir, 'blobs', 'sha256', hash);
}

function registerTicket(
  stack: Stack,
  ticket: string,
  published: Published,
  overrides: Partial<Parameters<Stack['center']['registerTicket']>[0]> = {},
): void {
  stack.center.registerTicket({
    ticket,
    file_id: published.file.fileId,
    project_name: published.projectName,
    project_id: published.projectId,
    path: published.file.path,
    content_hash: published.file.contentHash,
    ...overrides,
  });
}

function expectProblemHeaders(res: { headers: any }): void {
  assert.equal(headerValue(res.headers, 'content-type'), 'application/problem+json');
  assert.match(headerValue(res.headers, 'x-request-id') ?? '', /^[A-Za-z0-9_.-]{1,128}$/);
  assert.equal(headerValue(res.headers, 'x-feedstock-content-hash'), undefined);
}

test('fetch success: streams the full verified bytes with required headers, CORS and one center redemption', async () => {
  const stack = await startStack({ certs });
  try {
    const published = await publish(stack);
    const ticket = TICKET_A;
    registerTicket(stack, ticket, published);
    const beforeRequests = stack.center.requests.length;

    const res = await stack.fetch(published.file.fileId, ticket, {
      origin: TEST_ORIGIN,
      headers: { 'X-Request-Id': 'req-fetch-1' },
    });
    assert.equal(res.status, 200, res.text);
    assert.equal(headerValue(res.headers, 'content-type'), 'application/octet-stream');
    assert.equal(headerValue(res.headers, 'content-length'), String(published.file.content.length));
    assert.equal(headerValue(res.headers, 'x-feedstock-content-hash'), published.file.contentHash);
    const basename = '周报 2026.md';
    assert.equal(
      headerValue(res.headers, 'content-disposition'),
      `attachment; filename*=UTF-8''${encodeRFC5987(basename)}`,
    );
    assert.equal(decodeURIComponent(headerValue(res.headers, 'content-disposition')!.split("UTF-8''")[1]), basename);
    assert.equal(headerValue(res.headers, 'accept-ranges'), 'none');
    assert.equal(headerValue(res.headers, 'cache-control'), 'no-store');
    assert.equal(headerValue(res.headers, 'x-request-id'), 'req-fetch-1');
    assert.equal(headerValue(res.headers, 'access-control-allow-origin'), TEST_ORIGIN);
    assert.equal(
      headerValue(res.headers, 'access-control-expose-headers'),
      'Content-Disposition, X-Feedstock-Content-Hash',
    );
    assert.equal(headerValue(res.headers, 'vary'), 'Origin');
    assert.deepEqual(res.body, published.file.content, 'bytes must be served exactly');

    // Center redemption happened exactly once, with the connector credential and the bound body.
    const redeemReqs = stack.center.redeemRequests();
    assert.equal(redeemReqs.length, 1);
    const redeemReq = redeemReqs[0];
    assert.equal(redeemReq.path, '/api/v1/connector/tickets/redeem');
    assert.equal(redeemReq.headers['x-feedstock-connector-token'], TEST_CREDENTIAL);
    assert.equal(redeemReq.headers.authorization, undefined, 'ticket auth is not forwarded to the center');
    assert.equal(redeemReq.headers['x-request-id'], 'req-fetch-1');
    assert.deepEqual(redeemReq.json, {
      schema_version: '1',
      ticket,
      file_id: published.file.fileId,
    });
    assert.ok(!redeemReq.path.includes(ticket), 'ticket never appears in a URL');
    const fakeTicket = stack.center.tickets.get(ticket)!;
    assert.equal(fakeTicket.used, true);
    assert.equal(fakeTicket.redeemAttempts, 1);

    // The connector does not report download success/failure back to the center.
    await new Promise((resolvePromise) => setTimeout(resolvePromise, 80));
    assert.equal(stack.center.requests.length, beforeRequests + 1, 'exactly one new center request (redeem)');
    assert.equal(stack.center.ingestRequests().length, 1);
    assert.equal(stack.center.redeemRequests().length, 1);
    assert.equal(
      stack.center.requests.filter((r) => r.path.split('?')[0] !== '/api/v1/connector/tickets/redeem').length,
      beforeRequests,
    );
  } finally {
    await stack.cleanup();
  }
});

test('fetch is rejected when the center rejects the ticket; no file bytes are returned', async () => {
  const stack = await startStack({ certs });
  try {
    const published = await publish(stack);
    const fileId = published.file.fileId;

    const cases: Array<{
      label: string;
      ticket: string;
      setup?: () => void;
      status: number;
      code: string;
      detailIncludes?: string;
    }> = [
      {
        label: 'unknown ticket',
        ticket: 'fst_unknown_ticket_0123456789abcdef0123456789',
        status: 401,
        code: 'ticket.invalid',
        detailIncludes: 'invalid or does not match',
      },
      {
        label: 'ticket bound to another file',
        ticket: 'fst_bound_elsewhere_0123456789abcdef0123456789',
        setup: () =>
          registerTicket(stack, 'fst_bound_elsewhere_0123456789abcdef0123456789', published, {
            file_id: 'dddddddd-4444-4444-8444-444444444444',
          }),
        status: 401,
        code: 'ticket.invalid',
      },
      {
        label: 'expired ticket',
        ticket: 'fst_expired_ticket_0123456789abcdef0123456789',
        setup: () =>
          registerTicket(stack, 'fst_expired_ticket_0123456789abcdef0123456789', published, { expired: true }),
        status: 401,
        code: 'ticket.expired',
        detailIncludes: 'expired',
      },
      {
        label: 'already used ticket',
        ticket: 'fst_used_ticket_0123456789abcdef0123456789',
        setup: () =>
          registerTicket(stack, 'fst_used_ticket_0123456789abcdef0123456789', published, { used: true }),
        status: 409,
        code: 'ticket.used',
        detailIncludes: 'already been used',
      },
      {
        label: 'center ticket dependency unavailable',
        ticket: TICKET_C,
        setup: () => {
          registerTicket(stack, TICKET_C, published);
          stack.center.failNextRedeem(errorFailure(503, 'service.unavailable', 'ticket store is down'));
        },
        status: 503,
        code: 'service.unavailable',
        detailIncludes: 'ticket store is down',
      },
    ];

    for (let i = 0; i < cases.length; i += 1) {
      const c = cases[i];
      c.setup?.();
      const requestId = `req-reject-${i}`;
      const res = await stack.fetch(fileId, c.ticket, {
        origin: TEST_ORIGIN,
        headers: { 'X-Request-Id': requestId },
      });
      assert.equal(res.status, c.status, `${c.label}: ${res.text}`);
      expectProblemHeaders(res);
      assert.equal(res.json.code, c.code, `${c.label}: ${res.text}`);
      assert.equal(res.json.request_id, requestId);
      assert.equal(res.json.instance, requestId);
      assert.notEqual(res.json.request_id, 'req_fake_center');
      if (c.detailIncludes) assert.ok(res.json.detail.includes(c.detailIncludes), res.text);
      // CORS headers are present on fetch errors for an allowed origin.
      assert.equal(headerValue(res.headers, 'access-control-allow-origin'), TEST_ORIGIN);
      assert.equal(
        headerValue(res.headers, 'access-control-expose-headers'),
        'Content-Disposition, X-Feedstock-Content-Hash',
      );
      // Never leak file bytes in an error response.
      assert.equal(res.text.includes('Weekly report'), false);
      assert.equal(res.body.includes(published.file.content), false);
      // The local current snapshot is unchanged and the blob is untouched.
      assert.equal(readFileSync(blobPath(stack, published.file.contentHash)).length, published.file.content.length);
    }
    // No local validation happened: all five attempts reached redeem.
    assert.equal(stack.center.redeemRequests().length, 5);
  } finally {
    await stack.cleanup();
  }
});

test('connector credential rejected by the center is passed through as 401 connector.credential_invalid', async () => {
  const stack = await startStack({ certs });
  try {
    const published = await publish(stack);
    registerTicket(stack, TICKET_A, published);
    const original = stack.center.credential;
    stack.center.credential = 'fsc_different_center_side_credential';
    try {
      const res = await stack.fetch(published.file.fileId, TICKET_A, { origin: TEST_ORIGIN });
      assert.equal(res.status, 401, res.text);
      expectProblemHeaders(res);
      assert.equal(res.json.code, 'connector.credential_invalid');
      assert.equal(res.json.request_id, headerValue(res.headers, 'x-request-id'));
      assert.equal(res.body.includes(published.file.content), false);
      assert.equal(headerValue(res.headers, 'access-control-allow-origin'), TEST_ORIGIN);
    } finally {
      stack.center.credential = original;
    }
  } finally {
    await stack.cleanup();
  }
});

test('fetch request validation: ticket header and file_id are checked before contacting the center', async () => {
  const stack = await startStack({ certs });
  try {
    const published = await publish(stack);
    const fileId = published.file.fileId;

    const missingAuth = await stack.fetch(fileId, '');
    assert.equal(missingAuth.status, 401, missingAuth.text);
    expectProblemHeaders(missingAuth);
    assert.equal(missingAuth.json.code, 'ticket.invalid');

    for (const auth of ['Basic dXNlcjpwYXNz', 'Token abc', 'Bearer']) {
      const res = await stack.request(`/v1/files/content?file_id=${fileId}`, {
        method: 'POST',
        headers: { Authorization: auth },
      });
      assert.equal(res.status, 401, res.text);
      assert.equal(res.json.code, 'ticket.invalid');
    }

    const noFileId = await stack.request('/v1/files/content', {
      method: 'POST',
      headers: { Authorization: 'Bearer some-ticket-value-0123456789abcdef' },
    });
    assert.equal(noFileId.status, 422, noFileId.text);
    expectProblemHeaders(noFileId);
    assert.equal(noFileId.json.code, 'validation.failed');
    assert.ok((noFileId.json.errors ?? []).some((e: any) => e.field === 'file_id'));

    const badFileId = await stack.fetch('not-a-uuid', 'some-ticket-value-0123456789abcdef');
    assert.equal(badFileId.status, 422, badFileId.text);
    assert.equal(badFileId.json.code, 'validation.failed');

    // Multiple file ids are not accepted: the connector serves one complete file per request, no ZIP/multi.
    const multi = await stack.request(
      `/v1/files/content?file_id=${fileId}&file_id=dddddddd-4444-4444-8444-444444444444`,
      { method: 'POST', headers: { Authorization: 'Bearer some-ticket-value-0123456789abcdef' } },
    );
    assert.equal(multi.status, 422, multi.text);
    assert.equal(multi.json.code, 'validation.failed');
    assert.ok((multi.json.errors ?? []).some((e: any) => e.field === 'file_id'));

    assert.equal(stack.center.redeemRequests().length, 0, 'invalid fetch requests never reach the center');
  } finally {
    await stack.cleanup();
  }
});

test('local blob missing or tampered fails with 503 and no data; ticket was already redeemed', async () => {
  const stack = await startStack({ certs });
  try {
    const published = await publish(stack);
    const fileId = published.file.fileId;
    const hash = published.file.contentHash;

    // Missing blob.
    unlinkSync(blobPath(stack, hash));
    registerTicket(stack, TICKET_A, published);
    const missing = await stack.fetch(fileId, TICKET_A, { origin: TEST_ORIGIN });
    assert.equal(missing.status, 503, missing.text);
    expectProblemHeaders(missing);
    assert.equal(missing.json.code, 'service.unavailable');
    assert.equal(headerValue(missing.headers, 'access-control-allow-origin'), TEST_ORIGIN);
    assert.equal(missing.body.includes(published.file.content), false);
    assert.equal(stack.center.tickets.get(TICKET_A)!.used, true, 'ticket is consumed before local verification');

    // Tampered blob.
    writeFileSync(blobPath(stack, hash), Buffer.from('tampered bytes, same filename'));
    registerTicket(stack, TICKET_B, published);
    const tampered = await stack.fetch(fileId, TICKET_B, { origin: TEST_ORIGIN });
    assert.equal(tampered.status, 503, tampered.text);
    assert.equal(tampered.json.code, 'service.unavailable');
    expectProblemHeaders(tampered);
    assert.equal(tampered.body.includes(Buffer.from('tampered bytes')), false);
    assert.equal(tampered.body.includes(published.file.content), false);

    // Restoring the original blob makes a fresh ticket succeed.
    writeFileSync(blobPath(stack, hash), published.file.content);
    registerTicket(stack, TICKET_C, published);
    const ok = await stack.fetch(fileId, TICKET_C, { origin: TEST_ORIGIN });
    assert.equal(ok.status, 200, ok.text);
    assert.deepEqual(ok.body, published.file.content);
    assert.equal(stack.center.redeemRequests().length, 3);
  } finally {
    await stack.cleanup();
  }
});

test('concurrent redemption: the fake center allows only one success; the other gets 409 ticket.used; no double bytes', async () => {
  const stack = await startStack({ certs });
  try {
    const published = await publish(stack);
    const ticket = TICKET_A;
    registerTicket(stack, ticket, published);
    stack.center.setRedeemDelay(150);

    const [a, b] = await Promise.all([
      stack.fetch(published.file.fileId, ticket, { origin: TEST_ORIGIN }),
      stack.fetch(published.file.fileId, ticket, { origin: TEST_ORIGIN }),
    ]);
    const results = [a, b];
    const ok = results.filter((r) => r.status === 200);
    const conflict = results.filter((r) => r.status === 409);
    assert.equal(ok.length, 1, `exactly one download succeeds: ${results.map((r) => r.status)}`);
    assert.equal(conflict.length, 1);
    assert.deepEqual(ok[0].body, published.file.content);
    expectProblemHeaders(conflict[0]);
    assert.equal(conflict[0].json.code, 'ticket.used');
    assert.equal(stack.center.redeemRequests().length, 2);
    assert.equal(stack.center.tickets.get(ticket)!.used, true);
    assert.equal(stack.center.tickets.get(ticket)!.redeemAttempts, 2);

    // Two distinct tickets for the same file can proceed concurrently.
    const t1 = 'fst_ticket_parallel_1111111111111111111111111111';
    const t2 = 'fst_ticket_parallel_2222222222222222222222222222';
    registerTicket(stack, t1, published);
    registerTicket(stack, t2, published);
    stack.center.setRedeemDelay(80);
    const [p1, p2] = await Promise.all([
      stack.fetch(published.file.fileId, t1),
      stack.fetch(published.file.fileId, t2),
    ]);
    assert.equal(p1.status, 200, p1.text);
    assert.equal(p2.status, 200, p2.text);
    assert.deepEqual(p1.body, published.file.content);
    assert.deepEqual(p2.body, published.file.content);
  } finally {
    await stack.cleanup();
  }
});

test('redemption response mismatches or malformed center responses fail closed with 503 and no data', async () => {
  const stack = await startStack({ certs });
  try {
    const published = await publish(stack);
    const fileId = published.file.fileId;
    const ticketBase = 'fst_mismatch_ticket_0123456789abcdef0123456789';
    let n = 0;
    const nextTicket = () => `${ticketBase.slice(0, -2)}${String(n++).padStart(2, '0')}`;

    // Build cases explicitly to keep each scenario readable.
    const scenarios: Array<{ label: string; ticket: string; register: (t: string) => void }> = [
      {
        label: 'different content hash in redemption',
        ticket: nextTicket(),
        register: (t) =>
          registerTicket(stack, t, published, { content_hash: sha256('some other content') }),
      },
      {
        label: 'path not present in the current snapshot',
        ticket: nextTicket(),
        register: (t) => registerTicket(stack, t, published, { path: 'missing/file.md' }),
      },
      {
        label: 'project not present locally',
        ticket: nextTicket(),
        register: (t) => registerTicket(stack, t, published, { project_name: 'unknown-project' }),
      },
      {
        label: 'malformed redemption body',
        ticket: nextTicket(),
        register: (t) => registerTicket(stack, t, published, { rawResponse: 'not json' }),
      },
      {
        label: 'redemption response for a different file id',
        ticket: nextTicket(),
        register: (t) =>
          registerTicket(stack, t, published, {
            responseOverride: {
              schema_version: '1',
              user_id: 'aaaaaaaa-1111-4111-8111-111111111111',
              action: 'fetch_raw',
              file: {
                file_id: 'eeeeeeee-5555-4555-8555-555555555555',
                project_id: published.projectId,
                project_name: published.projectName,
                path: published.file.path,
                content_hash: published.file.contentHash,
              },
            },
          }),
      },
    ];
    for (const s of scenarios) {
      s.register(s.ticket);
      const res = await stack.fetch(fileId, s.ticket, { origin: TEST_ORIGIN });
      assert.equal(res.status, 503, `${s.label}: ${res.text}`);
      expectProblemHeaders(res);
      assert.equal(res.json.code, 'service.unavailable', s.label);
      assert.equal(res.body.includes(published.file.content), false, s.label);
      assert.equal(headerValue(res.headers, 'access-control-allow-origin'), TEST_ORIGIN);
      assert.equal(stack.center.tickets.get(s.ticket)!.used, true, s.label);
    }
    assert.equal(stack.center.redeemRequests().length, scenarios.length);
  } finally {
    await stack.cleanup();
  }
});

test('no Range/ZIP: Range is ignored (full 200, no 206/Content-Range), no archive endpoint, unknown routes are 404', async () => {
  const stack = await startStack({ certs });
  try {
    const published = await publish(stack);
    registerTicket(stack, TICKET_A, published);
    const ranged = await stack.fetch(published.file.fileId, TICKET_A, {
      headers: { Range: 'bytes=0-2', 'X-Request-Id': 'req-range' },
    });
    assert.equal(ranged.status, 200, ranged.text);
    assert.equal(headerValue(ranged.headers, 'content-range'), undefined);
    assert.equal(headerValue(ranged.headers, 'content-length'), String(published.file.content.length));
    assert.deepEqual(ranged.body, published.file.content, 'the complete file is returned, not a partial range');
    assert.equal(headerValue(ranged.headers, 'accept-ranges'), 'none');
    assert.equal(stack.center.redeemRequests().length, 1);

    // There is no ZIP/archive endpoint and no multi-file endpoint.
    for (const path of ['/v1/files/zip', '/v1/projects/zip', '/v1/files/content/zip', '/v1/files/archive']) {
      const res = await stack.request(path, { method: 'POST', headers: { Authorization: `Bearer ${TICKET_A}` } });
      assert.equal(res.status, 404, `${path}: ${res.text}`);
      assert.equal(res.json.code, 'resource.not_found');
    }
    // Wrong method on the fetch route is 404 (never a partial/HEAD/GET download).
    for (const method of ['GET', 'PUT', 'DELETE']) {
      const res = await stack.request(`/v1/files/content?file_id=${published.file.fileId}`, {
        method,
        headers: { Authorization: `Bearer ${TICKET_A}`, Origin: TEST_ORIGIN },
      });
      assert.equal(res.status, 404, `${method}: ${res.text}`);
      assert.equal(res.json.code, 'resource.not_found');
      assert.equal(headerValue(res.headers, 'access-control-allow-origin'), TEST_ORIGIN);
    }
    // None of the rejected requests reached the center.
    assert.equal(stack.center.redeemRequests().length, 1);
  } finally {
    await stack.cleanup();
  }
});

test('CORS: preflight and allowed origins on success/errors; disallowed origins get no CORS headers', async () => {
  const stack = await startStack({ certs });
  try {
    const published = await publish(stack);
    const fileId = published.file.fileId;

    // Preflight for an allowed origin: 204 with the documented CORS headers, no auth required.
    const preflight = await stack.request('/v1/files/content', {
      method: 'OPTIONS',
      headers: {
        Origin: TEST_ORIGIN,
        'Access-Control-Request-Method': 'POST',
        'Access-Control-Request-Headers': 'authorization, content-type',
      },
    });
    assert.equal(preflight.status, 204);
    assert.equal(preflight.text, '');
    assert.equal(headerValue(preflight.headers, 'access-control-allow-origin'), TEST_ORIGIN);
    assert.equal(headerValue(preflight.headers, 'access-control-allow-methods'), 'POST');
    assert.equal(headerValue(preflight.headers, 'access-control-allow-headers'), 'Authorization, Content-Type');
    assert.equal(headerValue(preflight.headers, 'vary'), 'Origin');
    assert.match(headerValue(preflight.headers, 'x-request-id') ?? '', /^[A-Za-z0-9_.-]{1,128}$/);

    // Preflight for a disallowed origin: no ACAO header.
    const badPreflight = await stack.request('/v1/files/content', {
      method: 'OPTIONS',
      headers: { Origin: 'https://evil.test', 'Access-Control-Request-Method': 'POST' },
    });
    assert.equal(badPreflight.status, 204);
    assert.equal(headerValue(badPreflight.headers, 'access-control-allow-origin'), undefined);

    // Success without Origin: served, no CORS headers.
    registerTicket(stack, TICKET_A, published);
    const noOrigin = await stack.fetch(fileId, TICKET_A);
    assert.equal(noOrigin.status, 200, noOrigin.text);
    assert.equal(headerValue(noOrigin.headers, 'access-control-allow-origin'), undefined);
    assert.equal(headerValue(noOrigin.headers, 'access-control-expose-headers'), undefined);

    // Success with a disallowed Origin: served (CORS is browser-enforced), but no CORS headers.
    registerTicket(stack, TICKET_B, published);
    const badOrigin = await stack.fetch(fileId, TICKET_B, { origin: 'https://evil.test' });
    assert.equal(badOrigin.status, 200, badOrigin.text);
    assert.deepEqual(badOrigin.body, published.file.content);
    assert.equal(headerValue(badOrigin.headers, 'access-control-allow-origin'), undefined);
    assert.equal(headerValue(badOrigin.headers, 'access-control-expose-headers'), undefined);

    // Error with an allowed Origin carries CORS headers (so the Web UI can read the problem).
    const errAllowed = await stack.fetch(fileId, 'fst_unknown_for_cors_0123456789abcdef', {
      origin: TEST_ORIGIN,
    });
    assert.equal(errAllowed.status, 401, errAllowed.text);
    assert.equal(headerValue(errAllowed.headers, 'access-control-allow-origin'), TEST_ORIGIN);
    assert.equal(
      headerValue(errAllowed.headers, 'access-control-expose-headers'),
      'Content-Disposition, X-Feedstock-Content-Hash',
    );

    // Error with a disallowed Origin: no CORS headers.
    const errBad = await stack.fetch(fileId, 'fst_unknown_for_cors_0123456789abcdef', {
      origin: 'https://evil.test',
    });
    assert.equal(errBad.status, 401, errBad.text);
    assert.equal(headerValue(errBad.headers, 'access-control-allow-origin'), undefined);
  } finally {
    await stack.cleanup();
  }
});

test('fetch locates the file via the current snapshot: after an update, only the new version is served', async () => {
  const stack = await startStack({ certs });
  try {
    const projectName = 'evolving';
    const path = 'doc.md';
    const v1 = Buffer.from('version one');
    const v2 = Buffer.from('version two');
    const first = await publish(stack, { projectName, path, content: v1, classification: 'L1' });
    // Second ingest updates the same path.
    const { request } = stack.snapshot({ name: projectName, summary: 'Fetch test', tags: [] }, [
      { path, content: v2, summary: 'Updated', classification: 'L1' },
    ]);
    const update = await stack.ingest(request);
    assert.equal(update.status, 200, update.text);
    assert.equal(update.json.status, 'updated');
    const project = stack.center.projects.get(projectName)!;
    const newFile = project.current.get(path)!;
    assert.equal(newFile.file_id, first.file.fileId, 'same path keeps the same file id');

    // A ticket redeemed for the current hash succeeds and returns v2.
    const ticketNew = 'fst_new_version_0123456789abcdef0123456789';
    stack.center.registerTicket({
      ticket: ticketNew,
      file_id: newFile.file_id,
      project_name: projectName,
      path,
      content_hash: newFile.content_hash,
    });
    const ok = await stack.fetch(newFile.file_id, ticketNew);
    assert.equal(ok.status, 200, ok.text);
    assert.deepEqual(ok.body, v2);

    // A redemption that names the old hash no longer matches the current manifest -> 503, no stale bytes.
    const ticketOld = 'fst_old_version_0123456789abcdef0123456789';
    stack.center.registerTicket({
      ticket: ticketOld,
      file_id: newFile.file_id,
      project_name: projectName,
      path,
      content_hash: first.file.contentHash,
    });
    const stale = await stack.fetch(newFile.file_id, ticketOld);
    assert.equal(stale.status, 503, stale.text);
    assert.equal(stale.json.code, 'service.unavailable');
    assert.equal(stale.body.includes(v1), false);
    assert.equal(stale.body.includes(v2), false);
  } finally {
    await stack.cleanup();
  }
});

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { projectKey } from '../src/canonical';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { headerValue } from './helpers/https-client';
import {
  startStack,
  sha256,
  TEST_CONNECTOR_ID,
  TEST_CREDENTIAL,
  TEST_PAT,
  type Stack,
} from './helpers/stack';
import { makeTempDir, removeDir } from './helpers/tmp';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('certs-ingest-negative-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

function emptyDirEntries(path: string): string[] {
  return existsSync(path) ? readdirSync(path) : [];
}

function blobs(stack: Stack): string[] {
  return emptyDirEntries(join(stack.storageDir, 'blobs', 'sha256'));
}

function currentHash(stack: Stack, name: string): string | null {
  const p = join(stack.storageDir, 'current', `${projectKey(name)}.json`);
  return existsSync(p) ? JSON.parse(readFileSync(p, 'utf8')).snapshot_hash : null;
}

function expectProblem(
  res: { status: number; text: string; json: any; headers: any },
  status: number,
  code: string,
  field?: string,
): void {
  assert.equal(res.status, status, res.text);
  assert.equal(headerValue(res.headers, 'content-type'), 'application/problem+json');
  assert.match(headerValue(res.headers, 'x-request-id') ?? '', /^[A-Za-z0-9_.-]{1,128}$/);
  assert.equal(res.json.code, code, res.text);
  assert.equal(res.json.status, status);
  assert.equal(res.json.type, `urn:feedstock:error:${code}`);
  assert.equal(res.json.request_id, headerValue(res.headers, 'x-request-id'));
  assert.equal(res.json.instance, res.json.request_id);
  assert.ok(typeof res.json.title === 'string' && res.json.title.length > 0);
  if (field !== undefined) {
    assert.ok(
      (res.json.errors ?? []).some((issue: any) => issue.field === field),
      `expected error field ${field}, got ${JSON.stringify(res.json.errors)}`,
    );
  }
}

test('local source: non-loopback peers are rejected even with spoofed forwarding headers; loopback ignores those headers', async (t) => {
  const ip = certs.localIPv4[0];
  if (ip === undefined) {
    t.skip('no non-loopback IPv4 address available in this environment');
    return;
  }
  const stack = await startStack({ certs, listenHost: '0.0.0.0' });
  try {
    const { request } = stack.snapshot({ name: 'source-check', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L1' },
    ]);
    const headers = {
      'Content-Type': 'application/json',
      Authorization: `Bearer ${TEST_PAT}`,
      'X-Feedstock-Connector-Token': TEST_CREDENTIAL,
      'X-Forwarded-For': '127.0.0.1',
      'Forwarded': 'for=127.0.0.1;proto=https',
      'X-Real-IP': '127.0.0.1',
    };
    const viaRemote = await stack.request(`https://${ip}:${stack.port}/v1/projects/ingest`, {
      method: 'POST',
      headers,
      body: JSON.stringify(request),
      host: ip,
      connectHost: ip,
    });
    expectProblem(viaRemote, 403, 'access.denied');
    assert.equal(stack.center.ingestRequests().length, 0, 'non-loopback request never reaches the center');
    assert.equal(currentHash(stack, 'source-check'), null);
    assert.deepEqual(emptyDirEntries(join(stack.storageDir, 'manifests')), []);
    // Without spoofed headers it is likewise rejected.
    const bareHeaders = { ...headers };
    delete (bareHeaders as any)['X-Forwarded-For'];
    delete (bareHeaders as any)['Forwarded'];
    const bare = await stack.request(`https://${ip}:${stack.port}/v1/projects/ingest`, {
      method: 'POST',
      headers: bareHeaders,
      body: JSON.stringify(request),
      host: ip,
      connectHost: ip,
    });
    expectProblem(bare, 403, 'access.denied');

    // Loopback is accepted even when the request carries misleading forwarding headers.
    const viaLoopback = await stack.ingest(request, {
      headers: {
        'X-Forwarded-For': '203.0.113.9',
        'Forwarded': 'for=203.0.113.9',
        'X-Real-IP': '203.0.113.9',
      },
    });
    assert.equal(viaLoopback.status, 200, viaLoopback.text);
    assert.equal(viaLoopback.json.status, 'created');
    assert.equal(stack.center.ingestRequests().length, 1);
  } finally {
    await stack.cleanup();
  }
});

test('auth: missing/wrong connector credential and missing/malformed PAT are rejected locally; wrong PAT is forwarded', async () => {
  const stack = await startStack({ certs });
  try {
    const { request } = stack.snapshot({ name: 'auth-check', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L1' },
    ]);

    const missingConnector = await stack.ingest(request, { credential: null });
    expectProblem(missingConnector, 401, 'connector.credential_invalid');
    assert.ok(!missingConnector.text.includes(TEST_PAT));
    assert.ok(!missingConnector.text.includes(TEST_CREDENTIAL));

    const wrongConnector = await stack.ingest(request, { credential: 'fsc_wrong_credential_0123456789' });
    expectProblem(wrongConnector, 401, 'connector.credential_invalid');
    assert.ok(!wrongConnector.text.includes('fsc_wrong_credential_0123456789'));

    const missingPat = await stack.ingest(request, { pat: null });
    expectProblem(missingPat, 401, 'auth.login_required');
    assert.ok(!missingPat.text.includes(TEST_CREDENTIAL));

    const malformedAuth = await stack.ingest(request, {
      pat: null,
      headers: { Authorization: 'Basic dXNlcjpwYXNz' },
    });
    expectProblem(malformedAuth, 401, 'auth.token_invalid');
    const emptyBearer = await stack.ingest(request, { pat: null, headers: { Authorization: 'Bearer' } });
    expectProblem(emptyBearer, 401, 'auth.token_invalid');
    const tokenScheme = await stack.ingest(request, { pat: null, headers: { Authorization: 'Token abc' } });
    expectProblem(tokenScheme, 401, 'auth.token_invalid');

    const bothMissing = await stack.ingest(request, { pat: null, credential: null });
    expectProblem(bothMissing, 401, 'connector.credential_invalid');

    assert.equal(stack.center.ingestRequests().length, 0, 'requests failing local auth never reach the center');
    assert.equal(currentHash(stack, 'auth-check'), null);

    // A well-formed but unknown PAT is decided by the center; its 401 problem is passed through.
    const wrongPat = await stack.ingest(request, { pat: 'fspat_unknown_pat_value_1234567890' });
    expectProblem(wrongPat, 401, 'auth.token_invalid');
    assert.equal(stack.center.ingestRequests().length, 1);
    assert.equal(
      stack.center.ingestRequests()[0].headers.authorization,
      'Bearer fspat_unknown_pat_value_1234567890',
    );
    assert.ok(!wrongPat.text.includes('fspat_unknown_pat_value_1234567890'));
    assert.equal(currentHash(stack, 'auth-check'), null);
  } finally {
    await stack.cleanup();
  }
});

test('local validation: structure, version, empty files, classification and field errors are rejected before any center call or write', async () => {
  const stack = await startStack({ certs });
  try {
    const base = stack.snapshot({ name: 'valid-project', tags: ['t'] }, [
      { path: 'docs/a.md', content: 'A', summary: 'A', classification: 'L1' },
    ]).request;
    const clone = (): any => JSON.parse(JSON.stringify(base));

    // [description, raw body or mutated request, status, code, optional expected field]
    const cases: Array<[string, string | ((r: any) => void), number, string, string?]> = [
      ['malformed JSON', '{not json', 422, 'ingest.invalid_snapshot', 'body'],
      ['empty body', '', 422, 'ingest.invalid_snapshot', 'body'],
      ['JSON null', 'null', 422, 'ingest.invalid_snapshot', 'body'],
      ['JSON array', '[]', 422, 'ingest.invalid_snapshot', 'body'],
      ['missing schema_version', (r) => { delete r.schema_version; }, 422, 'ingest.invalid_snapshot', 'schema_version'],
      ['non-string schema_version', (r) => { r.schema_version = 1; }, 422, 'ingest.invalid_snapshot', 'schema_version'],
      ['unsupported schema_version', (r) => { r.schema_version = '2'; }, 422, 'version.unsupported'],
      ['unknown top-level field', (r) => { r.snapshot_hash = 'a'.repeat(64); }, 422, 'ingest.invalid_snapshot', 'snapshot_hash'],
      ['missing project', (r) => { delete r.project; }, 422, 'ingest.invalid_snapshot', 'project'],
      ['project not object', (r) => { r.project = []; }, 422, 'ingest.invalid_snapshot', 'project'],
      ['missing files', (r) => { delete r.files; }, 422, 'ingest.invalid_snapshot', 'files'],
      ['files not array', (r) => { r.files = {}; }, 422, 'ingest.invalid_snapshot', 'files'],
      ['empty files', (r) => { r.files = []; }, 422, 'ingest.empty_files'],
      ['L3', (r) => { r.files[0].classification = 'L3'; }, 422, 'ingest.unsupported_classification', 'files[0].classification'],
      ['L4', (r) => { r.files[0].classification = 'L4'; }, 422, 'ingest.unsupported_classification', 'files[0].classification'],
      ['unknown classification', (r) => { r.files[0].classification = 'secret'; }, 422, 'ingest.unsupported_classification', 'files[0].classification'],
      ['null classification', (r) => { r.files[0].classification = null; }, 422, 'ingest.unsupported_classification', 'files[0].classification'],
      ['project name empty', (r) => { r.project.name = ''; }, 422, 'validation.failed', 'project.name'],
      ['project name slash', (r) => { r.project.name = 'a/b'; }, 422, 'validation.failed', 'project.name'],
      ['project name dotdot', (r) => { r.project.name = '..'; }, 422, 'validation.failed', 'project.name'],
      ['project name too long', (r) => { r.project.name = 'n'.repeat(201); }, 422, 'validation.failed', 'project.name'],
      ['project summary empty', (r) => { r.project.summary = ''; }, 422, 'validation.failed', 'project.summary'],
      ['project summary too long', (r) => { r.project.summary = 's'.repeat(4097); }, 422, 'validation.failed', 'project.summary'],
      ['too many tags (local max 10)', (r) => { r.project.tags = Array.from({ length: 11 }, (_, i) => `t${i}`); }, 422, 'validation.failed', 'project.tags'],
      ['tag empty', (r) => { r.project.tags = ['']; }, 422, 'validation.failed', 'project.tags[0]'],
      ['tag too long', (r) => { r.project.tags = ['t'.repeat(65)]; }, 422, 'validation.failed', 'project.tags[0]'],
      ['unknown project field', (r) => { r.project.extra = 1; }, 422, 'validation.failed', 'project.extra'],
      ['unknown file field', (r) => { r.files[0].extra = 1; }, 422, 'validation.failed', 'files[0].extra'],
      ['path leading slash', (r) => { r.files[0].path = '/a.md'; }, 422, 'validation.failed', 'files[0].path'],
      ['path trailing slash', (r) => { r.files[0].path = 'a/'; }, 422, 'validation.failed', 'files[0].path'],
      ['path dotdot', (r) => { r.files[0].path = 'a/../b.md'; }, 422, 'validation.failed', 'files[0].path'],
      ['path double slash', (r) => { r.files[0].path = 'a//b.md'; }, 422, 'validation.failed', 'files[0].path'],
      ['file summary empty', (r) => { r.files[0].summary = ''; }, 422, 'validation.failed', 'files[0].summary'],
      ['content hash uppercase', (r) => { r.files[0].content_hash = 'A'.repeat(64); }, 422, 'validation.failed', 'files[0].content_hash'],
      ['content hash short', (r) => { r.files[0].content_hash = 'abc'; }, 422, 'validation.failed', 'files[0].content_hash'],
      ['missing local_disk_path', (r) => { delete r.files[0].local_disk_path; }, 422, 'validation.failed', 'files[0].local_disk_path'],
      ['duplicate path', (r) => { r.files.push({ ...r.files[0] }); }, 422, 'validation.failed', 'files[1].path'],
    ];

    for (const [label, mutation, status, code, field] of cases) {
      let rawBody: string;
      if (typeof mutation === 'string') {
        rawBody = mutation;
      } else {
        const req = clone();
        mutation(req);
        rawBody = JSON.stringify(req);
      }
      const res = await stack.ingest(null, { rawBody, headers: { 'X-Request-Id': 'req-validation-case' } });
      try {
        expectProblem(res, status, code, field);
      } catch (err) {
        assert.fail(`case "${label}": ${(err as Error).message}`);
      }
      assert.equal(res.json.request_id, 'req-validation-case');
    }

    assert.equal(stack.center.ingestRequests().length, 0, 'no invalid request reaches the center');
    assert.equal(currentHash(stack, 'valid-project'), null);
    assert.deepEqual(emptyDirEntries(join(stack.storageDir, 'manifests')), []);
    assert.deepEqual(blobs(stack), [], 'no blob is written for locally invalid requests');
    assert.deepEqual(emptyDirEntries(join(stack.storageDir, 'pending')), []);
    assert.deepEqual(emptyDirEntries(join(stack.storageDir, 'tmp')), []);
  } finally {
    await stack.cleanup();
  }
});

test('local source failures: missing/unreadable file and content hash mismatch fail the whole ingest without touching state', async () => {
  const stack = await startStack({ certs });
  try {
    const good = stack.snapshot({ name: 'srcfail', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L1' },
      { path: 'b.md', content: 'B', summary: 'B', classification: 'L2' },
    ]);
    const r1 = await stack.ingest(good.request);
    assert.equal(r1.status, 200, r1.text);
    const hashA = r1.json.snapshot_hash as string;
    const key = projectKey('srcfail');
    const before = {
      current: currentHash(stack, 'srcfail'),
      manifests: readdirSync(join(stack.storageDir, 'manifests', key)),
      blobs: blobs(stack),
    };

    // Missing local file (new file defaults to L2, which is allowed by project max L2).
    const missing = stack.snapshot({ name: 'srcfail', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L1' },
      { path: 'b.md', content: 'B', summary: 'B', classification: 'L2' },
      { path: 'missing.md', content: 'x', summary: 'X', localDiskPath: join(stack.dataDir, 'does-not-exist.md') },
    ]);
    const rMissing = await stack.ingest(missing.request);
    expectProblem(rMissing, 422, 'validation.failed', 'files[2].local_disk_path');

    // Unreadable local path (a directory).
    const dirLocal = join(stack.dataDir, 'a-directory');
    mkdirSync(dirLocal, { recursive: true });
    const unreadable = stack.snapshot({ name: 'srcfail', tags: [] }, [
      { path: 'a.md', content: 'A2', summary: 'A2', classification: 'L1', localDiskPath: dirLocal },
      { path: 'b.md', content: 'B', summary: 'B', classification: 'L2' },
    ]);
    const rDir = await stack.ingest(unreadable.request);
    expectProblem(rDir, 422, 'validation.failed', 'files[0].local_disk_path');

    // Content hash mismatch (declared hash does not match file bytes).
    const mismatch = stack.snapshot({ name: 'srcfail', tags: [] }, [
      { path: 'a.md', content: 'changed bytes', summary: 'A2', classification: 'L1', contentHash: sha256('other bytes') },
    ]);
    const rMismatch = await stack.ingest(mismatch.request);
    expectProblem(rMismatch, 422, 'ingest.hash_mismatch', 'files[0].content_hash');
    // The blob of the declared (wrong) hash must not exist, nor the actual content's blob.
    assert.equal(existsSync(join(stack.storageDir, 'blobs', 'sha256', sha256('other bytes'))), false);
    assert.equal(existsSync(join(stack.storageDir, 'blobs', 'sha256', sha256('changed bytes'))), false);

    // A valid file + an invalid file in one request writes no blobs at all.
    const mixed = stack.snapshot({ name: 'srcfail', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L1' },
      { path: 'b.md', content: 'B', summary: 'B', classification: 'L2' },
      { path: 'd.md', content: 'B-new', summary: 'D', classification: 'L1' },
      { path: 'c.md', content: 'C', summary: 'C', classification: 'L2', contentHash: sha256('not C') },
    ]);
    const rMixed = await stack.ingest(mixed.request);
    expectProblem(rMixed, 422, 'ingest.hash_mismatch', 'files[3].content_hash');
    assert.equal(existsSync(join(stack.storageDir, 'blobs', 'sha256', sha256('B-new'))), false);

    assert.equal(stack.center.ingestRequests().length, 1, 'only the initial successful ingest reached the center');
    assert.equal(currentHash(stack, 'srcfail'), before.current);
    assert.equal(currentHash(stack, 'srcfail'), hashA);
    assert.deepEqual(readdirSync(join(stack.storageDir, 'manifests', key)), before.manifests);
    assert.deepEqual(blobs(stack), before.blobs);
    assert.deepEqual(emptyDirEntries(join(stack.storageDir, 'pending')), []);
    assert.deepEqual(emptyDirEntries(join(stack.storageDir, 'tmp')), []);
  } finally {
    await stack.cleanup();
  }
});

test('classification change and local validation precedence', async () => {
  const stack = await startStack({ certs });
  try {
    const first = stack.snapshot({ name: 'class-change', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L1' },
      { path: 'b.md', content: 'B', summary: 'B', classification: 'L2' },
    ]);
    const r1 = await stack.ingest(first.request);
    assert.equal(r1.status, 200, r1.text);
    const hash1 = r1.json.snapshot_hash as string;

    // Existing L1 -> explicit L2: classification_change, whole snapshot rejected.
    const up = stack.snapshot({ name: 'class-change', tags: [] }, [
      { path: 'a.md', content: 'A2', summary: 'A2', classification: 'L2' },
      { path: 'b.md', content: 'B', summary: 'B', classification: 'L2' },
    ]);
    const rUp = await stack.ingest(up.request);
    expectProblem(rUp, 422, 'ingest.classification_change', 'files[0].classification');
    assert.equal(stack.center.ingestRequests().length, 1);
    assert.equal(currentHash(stack, 'class-change'), hash1);

    // Existing L2 -> explicit L1: classification_change.
    const down = stack.snapshot({ name: 'class-change', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L1' },
      { path: 'b.md', content: 'B', summary: 'B', classification: 'L1' },
    ]);
    const rDown = await stack.ingest(down.request);
    expectProblem(rDown, 422, 'ingest.classification_change', 'files[1].classification');
    assert.equal(currentHash(stack, 'class-change'), hash1);

    // Classification change is decided before local file reads (missing file does not mask it).
    const missing = stack.snapshot({ name: 'class-change', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L2', localDiskPath: join(stack.dataDir, 'nope.md') },
    ]);
    const rMissing = await stack.ingest(missing.request);
    expectProblem(rMissing, 422, 'ingest.classification_change', 'files[0].classification');

    // L3 is decided before field/local checks too.
    const l3 = stack.snapshot({ name: 'class-change', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L3', localDiskPath: join(stack.dataDir, 'nope.md') },
    ]);
    l3.request.project.name = '';
    const rL3 = await stack.ingest(l3.request);
    expectProblem(rL3, 422, 'ingest.unsupported_classification', 'files[0].classification');

    // L3/L4 on an existing path is unsupported_classification, never silently downgraded or treated as a change.
    const l4 = stack.snapshot({ name: 'class-change', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L4' },
    ]);
    const rL4 = await stack.ingest(l4.request);
    expectProblem(rL4, 422, 'ingest.unsupported_classification', 'files[0].classification');
    assert.equal(stack.center.ingestRequests().length, 1);
    assert.equal(currentHash(stack, 'class-change'), hash1);
  } finally {
    await stack.cleanup();
  }
});

test('request id: valid ids are echoed and forwarded; invalid ones are replaced by a generated id', async () => {
  const stack = await startStack({ certs });
  try {
    const first = stack.snapshot({ name: 'reqid', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L1' },
    ]);
    const good = await stack.ingest(first.request, { headers: { 'X-Request-Id': 'client.req-42_A' } });
    assert.equal(good.status, 200, good.text);
    assert.equal(headerValue(good.headers, 'x-request-id'), 'client.req-42_A');
    assert.equal(stack.center.ingestRequests()[0].headers['x-request-id'], 'client.req-42_A');

    const second = stack.snapshot({ name: 'reqid2', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L1' },
    ]);
    const bad = await stack.ingest(second.request, { headers: { 'X-Request-Id': 'bad id with spaces!' } });
    assert.equal(bad.status, 200, bad.text);
    const generated = headerValue(bad.headers, 'x-request-id');
    assert.match(generated ?? '', /^req_[a-f0-9]{32}$/);
    assert.equal(stack.center.ingestRequests()[1].headers['x-request-id'], generated);

    // Generated ids also appear on errors.
    const invalid = await stack.ingest(null, { rawBody: '{', headers: { 'X-Request-Id': 'x'.repeat(200) } });
    expectProblem(invalid, 422, 'ingest.invalid_snapshot', 'body');
    assert.match(invalid.json.request_id, /^req_[a-f0-9]{32}$/);
    assert.equal(invalid.json.request_id, headerValue(invalid.headers, 'x-request-id'));
  } finally {
    await stack.cleanup();
  }
});

test('ingest endpoint has no CORS headers and rejects unsupported methods with 404 problem+json', async () => {
  const stack = await startStack({ certs });
  try {
    const opts = await stack.request('/v1/projects/ingest', {
      method: 'OPTIONS',
      headers: { Origin: 'https://web.test', 'Access-Control-Request-Method': 'POST' },
    });
    assert.equal(opts.status, 404, opts.text);
    assert.equal(headerValue(opts.headers, 'access-control-allow-origin'), undefined);
    expectProblem(opts, 404, 'resource.not_found');

    const get = await stack.request('/v1/projects/ingest', {
      method: 'GET',
      headers: { Origin: 'https://web.test' },
    });
    assert.equal(get.status, 404);
    assert.equal(headerValue(get.headers, 'access-control-allow-origin'), undefined);
    expectProblem(get, 404, 'resource.not_found');

    const unknown = await stack.request('/v1/unknown', { method: 'POST' });
    expectProblem(unknown, 404, 'resource.not_found');
    assert.equal(headerValue(unknown.headers, 'access-control-allow-origin'), undefined);

    // Even a successful ingest with an allowed Origin gets no CORS headers (ingest is not a CORS endpoint).
    const { request } = stack.snapshot({ name: 'cors-ingest', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L1' },
    ]);
    const ok = await stack.ingest(request, { headers: { Origin: 'https://web.test' } });
    assert.equal(ok.status, 200, ok.text);
    assert.equal(headerValue(ok.headers, 'access-control-allow-origin'), undefined);
    assert.equal(headerValue(ok.headers, 'access-control-expose-headers'), undefined);
  } finally {
    await stack.cleanup();
  }
});

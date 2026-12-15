import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { projectKey } from '../src/canonical';
import type { SnapshotManifest } from '../src/types';
import { errorFailure, fakeProblem } from './helpers/fake-center';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { headerValue } from './helpers/https-client';
import { startStack, sha256, TEST_CREDENTIAL, TEST_PAT, type Stack } from './helpers/stack';
import { makeTempDir, removeDir } from './helpers/tmp';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('certs-ingest-positive-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

function readJson<T = any>(path: string): T {
  return JSON.parse(readFileSync(path, 'utf8')) as T;
}

function manifestFiles(stack: Stack, name: string): string[] {
  const dir = join(stack.storageDir, 'manifests', projectKey(name));
  return existsSync(dir) ? readdirSync(dir).sort() : [];
}

function currentHash(stack: Stack, name: string): string | null {
  const p = join(stack.storageDir, 'current', `${projectKey(name)}.json`);
  return existsSync(p) ? readJson<{ snapshot_hash: string }>(p).snapshot_hash : null;
}

function pendingFiles(stack: Stack): string[] {
  return readdirSync(join(stack.storageDir, 'pending'));
}

function tmpFiles(stack: Stack): string[] {
  return readdirSync(join(stack.storageDir, 'tmp'));
}

function baseProject(name = '运营周会') {
  return {
    name,
    summary: '公司级运营管理周会材料',
    tags: ['项目', '收入', '人员'],
  };
}

test('created: full ingest writes blobs, manifest, current and submits the canonical manifest to the center', async () => {
  const stack = await startStack({ certs });
  try {
    const contentA = '收入周报正文\n';
    const contentB = '项目计划正文\n';
    const hashA = sha256(contentA);
    const hashB = sha256(contentB);
    const { request } = stack.snapshot(baseProject(), [
      { path: '收入/周报.md', content: contentA, summary: '收入周报', classification: 'L2' },
      { path: '项目/计划.md', content: contentB, summary: '项目计划', classification: 'L1' },
    ]);

    const res = await stack.ingest(request, { headers: { 'X-Request-Id': 'req-client-001' } });
    assert.equal(res.status, 200, res.text);
    assert.equal(headerValue(res.headers, 'content-type'), 'application/json');
    assert.equal(headerValue(res.headers, 'x-request-id'), 'req-client-001');
    assert.equal(res.json.schema_version, '1');
    assert.equal(res.json.status, 'created');
    assert.match(res.json.project_id, /^[0-9a-f-]{36}$/);
    assert.match(res.json.snapshot_hash, /^[a-f0-9]{64}$/);

    // Independent expectation: hand-written canonical JSON from spec/canonicalization.md.
    const expectedCanonical =
      '{"files":[{"classification":"L2","content_hash":"' + hashA + '","path":"收入/周报.md","summary":"收入周报"},' +
      '{"classification":"L1","content_hash":"' + hashB + '","path":"项目/计划.md","summary":"项目计划"}],' +
      '"project":{"name":"运营周会","summary":"公司级运营管理周会材料","tags":["人员","收入","项目"]}}';
    const expectedHash = sha256(expectedCanonical);
    assert.equal(res.json.snapshot_hash, expectedHash);

    // Center received exactly the canonical manifest with both credentials and the request id.
    const ingestReqs = stack.center.ingestRequests();
    assert.equal(ingestReqs.length, 1);
    const centerReq = ingestReqs[0];
    assert.equal(centerReq.headers.authorization, `Bearer ${TEST_PAT}`);
    assert.equal(centerReq.headers['x-feedstock-connector-token'], TEST_CREDENTIAL);
    assert.equal(centerReq.headers['x-request-id'], 'req-client-001');
    const expectedManifest: SnapshotManifest = {
      schema_version: '1',
      snapshot_hash_algorithm: 'sha256-jcs-v1',
      snapshot_hash: expectedHash,
      project: { name: '运营周会', summary: '公司级运营管理周会材料', tags: ['人员', '收入', '项目'] },
      files: [
        { path: '收入/周报.md', content_hash: hashA, summary: '收入周报', classification: 'L2' },
        { path: '项目/计划.md', content_hash: hashB, summary: '项目计划', classification: 'L1' },
      ],
    };
    assert.deepEqual(centerReq.json, expectedManifest);
    assert.equal(centerReq.json.snapshot_hash, expectedHash);

    // Local storage: content-addressed blobs, immutable manifest, current pointer, clean pending/tmp.
    const key = projectKey('运营周会');
    assert.equal(readFileSync(join(stack.storageDir, 'blobs', 'sha256', hashA), 'utf8'), contentA);
    assert.equal(readFileSync(join(stack.storageDir, 'blobs', 'sha256', hashB), 'utf8'), contentB);
    const manifestPath = join(stack.storageDir, 'manifests', key, `${expectedHash}.json`);
    assert.deepEqual(readJson(manifestPath), expectedManifest);
    assert.deepEqual(readJson(join(stack.storageDir, 'current', `${key}.json`)), { snapshot_hash: expectedHash });
    assert.deepEqual(manifestFiles(stack, '运营周会'), [`${expectedHash}.json`]);
    assert.deepEqual(pendingFiles(stack), []);
    assert.deepEqual(tmpFiles(stack), []);

    // Fake center recorded the project and stable file ids.
    const project = stack.center.projects.get('运营周会');
    assert.ok(project);
    assert.equal(project.project_id, res.json.project_id);
    assert.equal(project.snapshot_hash, expectedHash);
    assert.equal(project.current.size, 2);
    assert.ok(project.allFiles.get('收入/周报.md'));
    assert.ok(project.allFiles.get('项目/计划.md'));
  } finally {
    await stack.cleanup();
  }
});

test('classification: omitted existing file inherits its recorded level; new files default to L2', async () => {
  const stack = await startStack({ certs });
  try {
    const first = stack.snapshot({ name: 'inherit', tags: [] }, [
      { path: 'a.md', content: 'a', summary: 'A', classification: 'L1' },
      { path: 'b.md', content: 'b', summary: 'B' }, // omitted -> L2
    ]);
    const r1 = await stack.ingest(first.request);
    assert.equal(r1.status, 200);
    assert.equal(r1.json.status, 'created');
    let manifest = readJson<SnapshotManifest>(
      join(stack.storageDir, 'manifests', projectKey('inherit'), `${r1.json.snapshot_hash}.json`),
    );
    assert.deepEqual(
      manifest.files.map((f) => [f.path, f.classification]),
      [
        ['a.md', 'L1'],
        ['b.md', 'L2'],
      ],
    );

    // Omit classification for existing a.md and b.md; add a new c.md without classification.
    const second = stack.snapshot({ name: 'inherit', tags: [] }, [
      { path: 'b.md', content: 'b', summary: 'B' },
      { path: 'a.md', content: 'a2', summary: 'A2' },
      { path: 'c.md', content: 'c', summary: 'C' },
    ]);
    const r2 = await stack.ingest(second.request);
    assert.equal(r2.status, 200, r2.text);
    assert.equal(r2.json.status, 'updated');
    manifest = readJson<SnapshotManifest>(
      join(stack.storageDir, 'manifests', projectKey('inherit'), `${r2.json.snapshot_hash}.json`),
    );
    assert.deepEqual(
      manifest.files.map((f) => [f.path, f.classification]),
      [
        ['a.md', 'L1'],
        ['b.md', 'L2'],
        ['c.md', 'L2'],
      ],
    );
    assert.equal(stack.center.ingestRequests().length, 2);
  } finally {
    await stack.cleanup();
  }
});

test('classification: an L1-only project inherits L1 and rejects new higher-classification files', async () => {
  const stack = await startStack({ certs });
  try {
    const first = stack.snapshot({ name: 'l1only', tags: [] }, [
      { path: 'a.md', content: 'a', summary: 'A', classification: 'L1' },
    ]);
    const r1 = await stack.ingest(first.request);
    assert.equal(r1.status, 200, r1.text);
    assert.equal(r1.json.status, 'created');
    const currentAfterFirst = currentHash(stack, 'l1only');

    // Existing a.md keeps L1 when omitted; another explicit L1 file is allowed.
    const second = stack.snapshot({ name: 'l1only', tags: [] }, [
      { path: 'a.md', content: 'a2', summary: 'A2' },
      { path: 'b.md', content: 'b', summary: 'B', classification: 'L1' },
    ]);
    const r2 = await stack.ingest(second.request);
    assert.equal(r2.status, 200, r2.text);
    assert.equal(r2.json.status, 'updated');
    const currentAfterSecond = currentHash(stack, 'l1only');

    // New file with omitted classification defaults to L2, which exceeds project max L1.
    const third = stack.snapshot({ name: 'l1only', tags: [] }, [
      { path: 'a.md', content: 'a2', summary: 'A2' },
      { path: 'b.md', content: 'b', summary: 'B', classification: 'L1' },
      { path: 'c.md', content: 'c', summary: 'C' },
    ]);
    const r3 = await stack.ingest(third.request);
    assert.equal(r3.status, 422, r3.text);
    assert.equal(r3.json.code, 'ingest.unsupported_classification');
    assert.ok((r3.json.errors ?? []).some((e: any) => e.field === 'files[2].classification'));
    // Explicit L2 is also rejected.
    const fourth = stack.snapshot({ name: 'l1only', tags: [] }, [
      { path: 'a.md', content: 'a2', summary: 'A2' },
      { path: 'c.md', content: 'c', summary: 'C', classification: 'L2' },
    ]);
    const r4 = await stack.ingest(fourth.request);
    assert.equal(r4.status, 422);
    assert.equal(r4.json.code, 'ingest.unsupported_classification');

    assert.equal(stack.center.ingestRequests().length, 2, 'rejected ingests never reach the center');
    assert.equal(currentHash(stack, 'l1only'), currentAfterSecond);
    assert.notEqual(currentAfterFirst, currentAfterSecond);
    assert.equal(tmpFiles(stack).length, 0);
    assert.equal(pendingFiles(stack).length, 0);
  } finally {
    await stack.cleanup();
  }
});

test('updated: content and summary changes produce a new snapshot and keep old blobs/manifests', async () => {
  const stack = await startStack({ certs });
  try {
    const first = stack.snapshot({ name: 'versions', tags: ['t1'] }, [
      { path: 'a.md', content: 'version one', summary: 'A v1', classification: 'L1' },
      { path: 'b.md', content: 'stable', summary: 'B', classification: 'L2' },
    ]);
    const r1 = await stack.ingest(first.request);
    assert.equal(r1.status, 200, r1.text);
    const oldHash = r1.json.snapshot_hash as string;
    const oldContentHash = sha256('version one');
    const stableHash = sha256('stable');

    // Change a.md content + summary; b.md unchanged. b.md's blob must be reused.
    const second = stack.snapshot({ name: 'versions', tags: ['t1'] }, [
      { path: 'a.md', content: 'version two', summary: 'A v2' },
      { path: 'b.md', content: 'stable', summary: 'B', classification: 'L2' },
    ]);
    const r2 = await stack.ingest(second.request);
    assert.equal(r2.status, 200, r2.text);
    assert.equal(r2.json.status, 'updated');
    assert.equal(r2.json.project_id, r1.json.project_id);
    const newHash = r2.json.snapshot_hash as string;
    assert.notEqual(newHash, oldHash);
    assert.equal(currentHash(stack, 'versions'), newHash);

    const key = projectKey('versions');
    // Both old and new manifests are retained; old blob and new blob both exist.
    assert.deepEqual(manifestFiles(stack, 'versions'), [oldHash, newHash].sort().map((h) => `${h}.json`));
    assert.equal(readFileSync(join(stack.storageDir, 'blobs', 'sha256', oldContentHash), 'utf8'), 'version one');
    assert.equal(readFileSync(join(stack.storageDir, 'blobs', 'sha256', sha256('version two')), 'utf8'), 'version two');
    assert.equal(readFileSync(join(stack.storageDir, 'blobs', 'sha256', stableHash), 'utf8'), 'stable');
    assert.equal(readJson(join(stack.storageDir, 'manifests', key, `${newHash}.json`)).files[0].summary, 'A v2');

    // A summary-only change alters the snapshot hash but reuses the same blobs.
    const third = stack.snapshot({ name: 'versions', tags: ['t1'] }, [
      { path: 'a.md', content: 'version two', summary: 'A v2 renamed' },
      { path: 'b.md', content: 'stable', summary: 'B', classification: 'L2' },
    ]);
    const r3 = await stack.ingest(third.request);
    assert.equal(r3.status, 200, r3.text);
    assert.equal(r3.json.status, 'updated');
    assert.notEqual(r3.json.snapshot_hash, newHash);
    assert.equal(stack.center.ingestRequests().length, 3);
  } finally {
    await stack.cleanup();
  }
});

test('unchanged: identical snapshot is idempotent regardless of tag/file order, formatting or request id', async () => {
  const stack = await startStack({ certs });
  try {
    const first = stack.snapshot({ name: 'idem', tags: ['a', 'b'] }, [
      { path: 'x.md', content: 'x', summary: 'X', classification: 'L1' },
      { path: 'y.md', content: 'y', summary: 'Y', classification: 'L2' },
    ]);
    const r1 = await stack.ingest(first.request, { headers: { 'X-Request-Id': 'req-first' } });
    assert.equal(r1.status, 200, r1.text);
    assert.equal(r1.json.status, 'created');
    const hash = r1.json.snapshot_hash as string;
    const currentBefore = currentHash(stack, 'idem');

    // Same snapshot: reordered tags and files, different request id, different JSON formatting.
    const second = stack.snapshot({ name: 'idem', tags: ['b', 'a'] }, [
      { path: 'y.md', content: 'y', summary: 'Y', classification: 'L2' },
      { path: 'x.md', content: 'x', summary: 'X', classification: 'L1' },
    ]);
    const r2 = await stack.ingest(second.request, {
      headers: { 'X-Request-Id': 'req-second' },
      rawBody: JSON.stringify(second.request, null, 4) + '\n',
    });
    assert.equal(r2.status, 200, r2.text);
    assert.equal(r2.json.status, 'unchanged');
    assert.equal(r2.json.snapshot_hash, hash);
    assert.equal(r2.json.project_id, r1.json.project_id);
    assert.equal(currentHash(stack, 'idem'), currentBefore);
    assert.equal(manifestFiles(stack, 'idem').length, 1);
    assert.equal(stack.center.ingestRequests().length, 2);
    assert.equal(stack.center.projects.get('idem')?.ingestCount, 2);
    // Both center requests carry the same canonical manifest body.
    const [reqA, reqB] = stack.center.ingestRequests();
    assert.equal(reqA.bodyText, reqB.bodyText);
    assert.equal(reqA.headers['x-request-id'], 'req-first');
    assert.equal(reqB.headers['x-request-id'], 'req-second');
    assert.deepEqual(pendingFiles(stack), []);
    assert.deepEqual(tmpFiles(stack), []);
  } finally {
    await stack.cleanup();
  }
});

test('remove and re-add: removed files leave the snapshot but keep blobs; re-appearing paths recover the same file', async () => {
  const stack = await startStack({ certs });
  try {
    const first = stack.snapshot({ name: 'reappear', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L1' },
      { path: 'b.md', content: 'B', summary: 'B' }, // default L2
      { path: 'c.md', content: 'C', summary: 'C', classification: 'L2' },
    ]);
    const r1 = await stack.ingest(first.request);
    assert.equal(r1.status, 200, r1.text);
    const pid = r1.json.project_id;
    const fileIds = new Map(stack.center.projects.get('reappear')!.allFiles);
    const blobsBefore = readdirSync(join(stack.storageDir, 'blobs', 'sha256')).sort();
    const hashB = sha256('B');

    // Remove a.md and b.md; only c.md remains in the snapshot.
    const second = stack.snapshot({ name: 'reappear', tags: [] }, [
      { path: 'c.md', content: 'C', summary: 'C', classification: 'L2' },
    ]);
    const r2 = await stack.ingest(second.request);
    assert.equal(r2.status, 200, r2.text);
    assert.equal(r2.json.status, 'updated');
    assert.equal(r2.json.project_id, pid);
    const centerAfterRemove = stack.center.projects.get('reappear')!;
    assert.deepEqual([...centerAfterRemove.current.keys()], ['c.md']);
    assert.equal(centerAfterRemove.allFiles.get('a.md'), fileIds.get('a.md'));
    // Local blobs are not cleaned up, old manifest retained.
    assert.deepEqual(readdirSync(join(stack.storageDir, 'blobs', 'sha256')).sort(), blobsBefore);
    assert.ok(existsSync(join(stack.storageDir, 'blobs', 'sha256', hashB)));
    assert.ok(existsSync(join(stack.storageDir, 'blobs', 'sha256', sha256('A'))));
    const removedManifest = readJson<SnapshotManifest>(
      join(stack.storageDir, 'manifests', projectKey('reappear'), `${r2.json.snapshot_hash}.json`),
    );
    assert.deepEqual(removedManifest.files.map((f) => f.path), ['c.md']);

    // Re-add a.md and b.md with omitted classifications: they must inherit L1 / L2 from history.
    const third = stack.snapshot({ name: 'reappear', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A' },
      { path: 'b.md', content: 'B', summary: 'B' },
      { path: 'c.md', content: 'C', summary: 'C' },
    ]);
    const r3 = await stack.ingest(third.request);
    assert.equal(r3.status, 200, r3.text);
    assert.equal(r3.json.status, 'updated');
    assert.equal(r3.json.project_id, pid);
    const manifest = readJson<SnapshotManifest>(
      join(stack.storageDir, 'manifests', projectKey('reappear'), `${r3.json.snapshot_hash}.json`),
    );
    assert.deepEqual(
      manifest.files.map((f) => [f.path, f.classification]),
      [
        ['a.md', 'L1'],
        ['b.md', 'L2'],
        ['c.md', 'L2'],
      ],
    );
    const centerAfterReadd = stack.center.projects.get('reappear')!;
    assert.equal(centerAfterReadd.current.size, 3);
    for (const p of ['a.md', 'b.md', 'c.md']) {
      assert.equal(centerAfterReadd.current.get(p)!.file_id, fileIds.get(p), `${p} recovered the same file_id`);
    }
    assert.equal(centerAfterReadd.history.length, 3);
    // The re-added snapshot is identical to the original one, so it reuses the same
    // content-addressed manifest and snapshot hash (2 distinct manifests retained).
    assert.equal(r3.json.snapshot_hash, r1.json.snapshot_hash);
    assert.equal(manifestFiles(stack, 'reappear').length, 2);
  } finally {
    await stack.cleanup();
  }
});

test('center errors are passed through with connector request id; current snapshot stays unchanged and retry works', async () => {
  const stack = await startStack({ certs });
  try {
    const initial = stack.snapshot({ name: 'passthrough', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L1' },
    ]);
    const r0 = await stack.ingest(initial.request);
    assert.equal(r0.status, 200, r0.text);
    const hashA = r0.json.snapshot_hash as string;
    const centerProjectId = r0.json.project_id;
    const key = projectKey('passthrough');
    const oldManifest = readFileSync(join(stack.storageDir, 'manifests', key, `${hashA}.json`), 'utf8');

    const cases: Array<{ status: number; code: string; detail: string }> = [
      { status: 409, code: 'connector.conflict', detail: 'project is being processed by another request' },
      { status: 422, code: 'ingest.hash_mismatch', detail: 'center recomputed a different hash' },
      { status: 422, code: 'ingest.classification_change', detail: 'center detected a classification change' },
      { status: 422, code: 'ingest.invalid_snapshot', detail: 'center rejected the snapshot' },
      { status: 403, code: 'access.denied', detail: 'user may not update this project' },
      { status: 401, code: 'auth.token_invalid', detail: 'pat is invalid at the center' },
      { status: 503, code: 'service.unavailable', detail: 'center dependency is down' },
    ];

    for (let i = 0; i < cases.length; i += 1) {
      const c = cases[i];
      stack.center.failNextIngest(errorFailure(c.status, c.code, c.detail));
      const changed = stack.snapshot({ name: 'passthrough', tags: [] }, [
        { path: 'a.md', content: `A${i}`, summary: `A${i}`, classification: 'L1' },
      ]);
      const requestId = `req-center-${i}`;
      const res = await stack.ingest(changed.request, { headers: { 'X-Request-Id': requestId } });
      assert.equal(res.status, c.status, `${c.code}: ${res.text}`);
      assert.equal(res.json.code, c.code);
      assert.equal(res.json.status, c.status);
      assert.equal(res.json.detail, c.detail);
      assert.equal(res.json.request_id, requestId, 'connector request id replaces the center request id');
      assert.equal(res.json.instance, requestId);
      assert.equal(res.json.type, `urn:feedstock:error:${c.code}`);
      assert.equal(headerValue(res.headers, 'x-request-id'), requestId);
      assert.equal(res.json.request_id === 'req_fake_center', false);
      // Previous snapshot remains current and untouched; no new manifest/pending.
      assert.equal(currentHash(stack, 'passthrough'), hashA);
      assert.deepEqual(manifestFiles(stack, 'passthrough'), [`${hashA}.json`]);
      assert.equal(readFileSync(join(stack.storageDir, 'manifests', key, `${hashA}.json`), 'utf8'), oldManifest);
      assert.deepEqual(pendingFiles(stack), []);
      assert.deepEqual(tmpFiles(stack), []);
    }

    // Retry now succeeds and produces an update; ownership is preserved by the center.
    const retry = stack.snapshot({ name: 'passthrough', tags: [] }, [
      { path: 'a.md', content: 'A-retry', summary: 'A retry', classification: 'L1' },
    ]);
    const ok = await stack.ingest(retry.request);
    assert.equal(ok.status, 200, ok.text);
    assert.equal(ok.json.status, 'updated');
    assert.equal(ok.json.project_id, centerProjectId);
    assert.equal(currentHash(stack, 'passthrough'), ok.json.snapshot_hash);
    assert.equal(stack.center.ingestRequests().length, cases.length + 2);
    assert.equal(stack.center.projects.get('passthrough')?.history.length, 2);
  } finally {
    await stack.cleanup();
  }
});

test('center malformed success responses never switch current and are reported as 503', async () => {
  const stack = await startStack({ certs });
  try {
    const initial = stack.snapshot({ name: 'malformed', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L1' },
    ]);
    const r0 = await stack.ingest(initial.request);
    assert.equal(r0.status, 200, r0.text);
    const hashA = r0.json.snapshot_hash as string;

    const malformedBodies: unknown[] = [
      { kind: 'malformed', rawBody: 'not json at all' },
      { kind: 'malformed', rawBody: '{}' },
      {
        kind: 'malformed',
        rawBody: JSON.stringify({
          schema_version: '1',
          status: 'weird',
          project_id: '11111111-2222-4333-8444-555555555555',
          snapshot_hash: 'a'.repeat(64),
        }),
      },
      {
        kind: 'malformed',
        rawBody: JSON.stringify({
          schema_version: '1',
          status: 'updated',
          project_id: '11111111-2222-4333-8444-555555555555',
          snapshot_hash: '0'.repeat(64),
          extra: 1,
        }),
      },
    ];
    for (const body of malformedBodies) {
      stack.center.failNextIngest(body as any);
      const changed = stack.snapshot({ name: 'malformed', tags: [] }, [
        { path: 'a.md', content: `A-${Math.random()}`, summary: 'A', classification: 'L1' },
      ]);
      const res = await stack.ingest(changed.request);
      assert.equal(res.status, 503, res.text);
      assert.equal(res.json.code, 'service.unavailable');
      assert.equal(currentHash(stack, 'malformed'), hashA);
      assert.deepEqual(manifestFiles(stack, 'malformed'), [`${hashA}.json`]);
      assert.deepEqual(pendingFiles(stack), []);
    }

    // A well-formed response with a different snapshot hash is also rejected without switching.
    stack.center.failNextIngest({
      kind: 'error',
      status: 200,
      body: {
        schema_version: '1',
        status: 'updated',
        project_id: '11111111-2222-4333-8444-555555555555',
        snapshot_hash: 'f'.repeat(64),
      },
    });
    const changed = stack.snapshot({ name: 'malformed', tags: [] }, [
      { path: 'a.md', content: 'A-different', summary: 'A', classification: 'L1' },
    ]);
    const res = await stack.ingest(changed.request);
    assert.equal(res.status, 503, res.text);
    assert.equal(res.json.code, 'service.unavailable');
    assert.equal(currentHash(stack, 'malformed'), hashA);
    assert.deepEqual(pendingFiles(stack), []);
  } finally {
    await stack.cleanup();
  }
});

test('center network failure maps to 503 service.unavailable and retry succeeds; wrong PAT is passed through', async () => {
  const stack = await startStack({ certs });
  try {
    // First ingest: center drops the connection -> 503, no state changes.
    stack.center.failNextIngest({ kind: 'destroy' });
    const first = stack.snapshot({ name: 'netfail', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L1' },
    ]);
    const failed = await stack.ingest(first.request);
    assert.equal(failed.status, 503, failed.text);
    assert.equal(failed.json.code, 'service.unavailable');
    assert.equal(headerValue(failed.headers, 'x-request-id'), failed.json.request_id);
    assert.equal(existsSync(join(stack.storageDir, 'current', `${projectKey('netfail')}.json`)), false);
    assert.deepEqual(manifestFiles(stack, 'netfail'), []);
    assert.deepEqual(pendingFiles(stack), []);

    // Retrying the same snapshot after the center recovers succeeds.
    const retried = await stack.ingest(first.request);
    assert.equal(retried.status, 200, retried.text);
    assert.equal(retried.json.status, 'created');
    assert.equal(currentHash(stack, 'netfail'), retried.json.snapshot_hash);

    // Wrong (but well-formed) PAT: forwarded to the center, whose 401 problem is passed through.
    stack.center.failNextIngest(errorFailure(401, 'auth.token_invalid', 'The user token is invalid or expired.'));
    const second = stack.snapshot({ name: 'netfail', tags: [] }, [
      { path: 'a.md', content: 'A2', summary: 'A2', classification: 'L1' },
    ]);
    const unauthorized = await stack.ingest(second.request, { pat: 'fspat_wrong_token_value' });
    assert.equal(unauthorized.status, 401, unauthorized.text);
    assert.equal(unauthorized.json.code, 'auth.token_invalid');
    assert.equal(unauthorized.json.detail, 'The user token is invalid or expired.');
    assert.equal(currentHash(stack, 'netfail'), retried.json.snapshot_hash);
    assert.equal(stack.center.ingestRequests().length, 3);
  } finally {
    await stack.cleanup();
  }
});

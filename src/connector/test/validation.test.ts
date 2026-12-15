import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ProblemError } from '../src/problem';
import {
  isLoopbackPeer,
  isValidFilePath,
  isValidProjectName,
  validateIngestRequest,
  validateIngestResult,
  validateRedemptionResponse,
} from '../src/validation';

const HASH = 'a'.repeat(64);

function baseRequest(): Record<string, any> {
  return {
    schema_version: '1',
    project: { name: 'alpha', summary: 'Alpha project', tags: ['a', 'b'] },
    files: [
      {
        path: 'docs/a.md',
        local_disk_path: '/data/a.md',
        summary: 'Alpha doc',
        content_hash: HASH,
        classification: 'L1',
      },
    ],
  };
}

function expectProblem(fn: () => unknown, code: string, status: number, field?: string): ProblemError {
  try {
    fn();
  } catch (err) {
    assert.ok(err instanceof ProblemError, `expected ProblemError, got ${String(err)}`);
    assert.equal(err.code, code);
    assert.equal(err.status, status);
    if (field) {
      assert.ok(
        (err.errors ?? []).some((issue) => issue.field === field),
        `expected error field ${field}, got ${JSON.stringify(err.errors)}`,
      );
    }
    return err;
  }
  assert.fail('expected ProblemError');
}

test('accepts a valid ingest request and preserves values verbatim', () => {
  const raw = baseRequest();
  raw.project.name = ' 运营周会 ';
  raw.files[0].classification = undefined;
  delete raw.files[0].classification;
  const value = validateIngestRequest(raw);
  assert.equal(value.project.name, ' 运营周会 ');
  assert.equal(value.files[0].classification, undefined);
  assert.equal(value.files[0].content_hash, HASH);
});

test('malformed top-level bodies are ingest.invalid_snapshot', () => {
  expectProblem(() => validateIngestRequest(null), 'ingest.invalid_snapshot', 422, 'body');
  expectProblem(() => validateIngestRequest([]), 'ingest.invalid_snapshot', 422, 'body');
  expectProblem(() => validateIngestRequest('x'), 'ingest.invalid_snapshot', 422, 'body');
  expectProblem(() => validateIngestRequest({ ...baseRequest(), extra: 1 }), 'ingest.invalid_snapshot', 422, 'extra');
  const missing = baseRequest();
  delete missing.schema_version;
  expectProblem(() => validateIngestRequest(missing), 'ingest.invalid_snapshot', 422, 'schema_version');
  const noProject = baseRequest();
  delete noProject.project;
  expectProblem(() => validateIngestRequest(noProject), 'ingest.invalid_snapshot', 422, 'project');
  const noFiles = baseRequest();
  delete noFiles.files;
  expectProblem(() => validateIngestRequest(noFiles), 'ingest.invalid_snapshot', 422, 'files');
  expectProblem(() => validateIngestRequest({ ...baseRequest(), files: {} }), 'ingest.invalid_snapshot', 422, 'files');
});

test('unsupported schema_version is version.unsupported', () => {
  expectProblem(() => validateIngestRequest({ ...baseRequest(), schema_version: '2' }), 'version.unsupported', 422);
  expectProblem(() => validateIngestRequest({ ...baseRequest(), schema_version: 1 }), 'ingest.invalid_snapshot', 422, 'schema_version');
});

test('empty file list is ingest.empty_files', () => {
  expectProblem(() => validateIngestRequest({ ...baseRequest(), files: [] }), 'ingest.empty_files', 422);
});

test('classification outside L1/L2 is ingest.unsupported_classification before field checks', () => {
  for (const bad of ['L3', 'L4', 'L0', 'l1', '', null, 2]) {
    const raw = baseRequest();
    raw.files[0].classification = bad;
    // Even with another invalid field, classification is rejected first.
    raw.project.summary = '';
    expectProblem(
      () => validateIngestRequest(raw),
      'ingest.unsupported_classification',
      422,
      'files[0].classification',
    );
  }
});

test('field constraints produce validation.failed with precise fields', () => {
  const cases: Array<[string, (raw: any) => void, string]> = [
    ['project name empty', (r) => { r.project.name = ''; }, 'project.name'],
    ['project name too long', (r) => { r.project.name = 'n'.repeat(201); }, 'project.name'],
    ['project name slash', (r) => { r.project.name = 'a/b'; }, 'project.name'],
    ['project name dot', (r) => { r.project.name = '.'; }, 'project.name'],
    ['project name dotdot', (r) => { r.project.name = '..'; }, 'project.name'],
    ['project name NUL', (r) => { r.project.name = 'a\u0000b'; }, 'project.name'],
    ['project summary empty', (r) => { r.project.summary = ''; }, 'project.summary'],
    ['project summary too long', (r) => { r.project.summary = 's'.repeat(4097); }, 'project.summary'],
    ['tags not array', (r) => { r.project.tags = 'a'; }, 'project.tags'],
    ['too many tags', (r) => { r.project.tags = Array.from({ length: 11 }, (_, i) => `t${i}`); }, 'project.tags'],
    ['empty tag', (r) => { r.project.tags = ['']; }, 'project.tags[0]'],
    ['tag too long', (r) => { r.project.tags = ['t'.repeat(65)]; }, 'project.tags[0]'],
    ['tag NUL', (r) => { r.project.tags = ['a\u0000b']; }, 'project.tags[0]'],
    ['unknown project field', (r) => { r.project.extra = 1; }, 'project.extra'],
    ['file not object', (r) => { r.files[0] = 'x'; }, 'files[0]'],
    ['unknown file field', (r) => { r.files[0].extra = 1; }, 'files[0].extra'],
    ['missing path', (r) => { delete r.files[0].path; }, 'files[0].path'],
    ['path leading slash', (r) => { r.files[0].path = '/a.md'; }, 'files[0].path'],
    ['path trailing slash', (r) => { r.files[0].path = 'a/'; }, 'files[0].path'],
    ['path empty segment', (r) => { r.files[0].path = 'a//b'; }, 'files[0].path'],
    ['path dot segment', (r) => { r.files[0].path = 'a/./b'; }, 'files[0].path'],
    ['path dotdot segment', (r) => { r.files[0].path = 'a/../b'; }, 'files[0].path'],
    ['path NUL', (r) => { r.files[0].path = 'a\u0000b'; }, 'files[0].path'],
    ['path too long', (r) => { r.files[0].path = 'a'.repeat(4097); }, 'files[0].path'],
    ['missing local_disk_path', (r) => { delete r.files[0].local_disk_path; }, 'files[0].local_disk_path'],
    ['empty local_disk_path', (r) => { r.files[0].local_disk_path = ''; }, 'files[0].local_disk_path'],
    ['local_disk_path too long', (r) => { r.files[0].local_disk_path = 'p'.repeat(4097); }, 'files[0].local_disk_path'],
    ['file summary empty', (r) => { r.files[0].summary = ''; }, 'files[0].summary'],
    ['file summary too long', (r) => { r.files[0].summary = 's'.repeat(4097); }, 'files[0].summary'],
    ['bad hash uppercase', (r) => { r.files[0].content_hash = 'A'.repeat(64); }, 'files[0].content_hash'],
    ['bad hash short', (r) => { r.files[0].content_hash = 'a'.repeat(63); }, 'files[0].content_hash'],
    ['bad hash type', (r) => { r.files[0].content_hash = 42; }, 'files[0].content_hash'],
    ['duplicate path', (r) => { r.files.push({ ...r.files[0] }); }, 'files[1].path'],
  ];
  for (const [label, mutate, field] of cases) {
    const raw = baseRequest();
    mutate(raw);
    try {
      validateIngestRequest(raw);
      assert.fail(`expected validation failure for ${label}`);
    } catch (err) {
      assert.ok(err instanceof ProblemError, label);
      assert.equal(err.code, 'validation.failed', label);
      assert.equal(err.status, 422, label);
      assert.ok(
        (err.errors ?? []).some((issue) => issue.field === field),
        `${label}: expected field ${field}, got ${JSON.stringify(err.errors)}`,
      );
    }
  }
});

test('field constraints count Unicode code points, not UTF-16 units', () => {
  const raw = baseRequest();
  raw.project.summary = '😀'.repeat(4096);
  assert.equal(validateIngestRequest(raw).project.summary.length, 8192);
  raw.project.summary = '😀'.repeat(4097);
  expectProblem(() => validateIngestRequest(raw), 'validation.failed', 422, 'project.summary');
});

test('path and project name helpers', () => {
  assert.equal(isValidFilePath('a/b/c.md'), true);
  assert.equal(isValidFilePath('中/文.md'), true);
  assert.equal(isValidFilePath('.hidden'), true);
  assert.equal(isValidFilePath('a/.hidden/b'), true);
  assert.equal(isValidFilePath('a/..b/c'), true);
  assert.equal(isValidFilePath('a/b..'), true);
  for (const bad of ['', '/a', 'a/', 'a//b', '.', '..', 'a/./b', 'a/../b', 'a\u0000b']) {
    assert.equal(isValidFilePath(bad), false, bad);
  }
  assert.equal(isValidProjectName('alpha'), true);
  assert.equal(isValidProjectName('运营周会'), true);
  assert.equal(isValidProjectName('a b'), true);
  for (const bad of ['', '.', '..', 'a/b', 'a\u0000b']) {
    assert.equal(isValidProjectName(bad), false, bad);
  }
});

test('loopback peer detection accepts only 127.0.0.1, ::1 and IPv4-mapped loopback', () => {
  assert.equal(isLoopbackPeer('127.0.0.1'), true);
  assert.equal(isLoopbackPeer('::1'), true);
  assert.equal(isLoopbackPeer('::ffff:127.0.0.1'), true);
  for (const addr of ['127.0.0.2', '10.0.0.1', '172.27.152.155', '::ffff:10.0.0.1', '::2', 'localhost', '', undefined, null]) {
    assert.equal(isLoopbackPeer(addr), false, String(addr));
  }
});

test('validateIngestResult accepts only schema-conformant center results', () => {
  const good = {
    schema_version: '1',
    status: 'created',
    project_id: '11111111-2222-4333-8444-555555555555',
    snapshot_hash: HASH,
  };
  assert.deepEqual(validateIngestResult(good), good);
  for (const mutate of [
    (r: any) => { r.status = 'ok'; },
    (r: any) => { r.project_id = 'x'; },
    (r: any) => { r.snapshot_hash = 'X'; },
    (r: any) => { delete r.schema_version; },
    (r: any) => { r.extra = true; },
  ]) {
    const raw = { ...good };
    mutate(raw);
    expectProblem(() => validateIngestResult(raw), 'service.unavailable', 503);
  }
});

test('validateRedemptionResponse accepts only schema-conformant redemption responses', () => {
  const good = {
    schema_version: '1',
    user_id: '11111111-2222-4333-8444-555555555555',
    action: 'fetch_raw',
    file: {
      file_id: '11111111-2222-4333-8444-555555555555',
      project_id: '22222222-2222-4333-8444-555555555555',
      project_name: 'alpha',
      path: 'docs/a.md',
      content_hash: HASH,
    },
  };
  assert.deepEqual(validateRedemptionResponse(good), good);
  for (const mutate of [
    (r: any) => { r.action = 'view'; },
    (r: any) => { r.file.path = ''; },
    (r: any) => { r.file.content_hash = 'bad'; },
    (r: any) => { r.file.extra = 1; },
    (r: any) => { r.extra = 1; },
    (r: any) => { r.file = null; },
  ]) {
    const raw = JSON.parse(JSON.stringify(good));
    mutate(raw);
    expectProblem(() => validateRedemptionResponse(raw), 'service.unavailable', 503);
  }
});

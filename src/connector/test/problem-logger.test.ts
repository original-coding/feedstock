import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  ProblemError,
  buildProblem,
  defaultTitle,
  isProblemCode,
  parseProblemBody,
  problemFromCenterError,
  sendProblem,
  ERROR_TITLES,
} from '../src/problem';
import { Logger, serializeLogLine } from '../src/logger';
import { generateRequestId, resolveRequestId } from '../src/request-id';

const CODES = [
  'auth.login_required',
  'auth.token_invalid',
  'access.denied',
  'resource.not_found',
  'validation.failed',
  'version.unsupported',
  'connector.credential_invalid',
  'connector.conflict',
  'ingest.empty_files',
  'ingest.invalid_snapshot',
  'ingest.hash_mismatch',
  'ingest.classification_change',
  'ingest.unsupported_classification',
  'ticket.invalid',
  'ticket.expired',
  'ticket.used',
  'service.unavailable',
  'internal.error',
];

test('every error code has a title and produces a schema-shaped problem body', () => {
  const requestId = 'req_test_123';
  for (const code of CODES) {
    const problem = buildProblem(new ProblemError({ status: 422, code }), requestId);
    assert.equal(problem.code, code);
    assert.equal(problem.type, `urn:feedstock:error:${code}`);
    assert.match(problem.type, /^urn:feedstock:error:[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$/);
    assert.equal(problem.status, 422);
    assert.equal(problem.request_id, requestId);
    assert.equal(problem.instance, requestId);
    assert.ok(problem.title.length > 0);
    assert.equal(problem.title, defaultTitle(code));
    assert.ok(ERROR_TITLES[code]);
    const allowed = new Set(['type', 'title', 'status', 'detail', 'instance', 'code', 'request_id', 'errors']);
    assert.deepEqual(Object.keys(problem).filter((k) => !allowed.has(k)), []);
  }
});

test('buildProblem keeps detail and errors, omitting absent optional fields', () => {
  const problem = buildProblem(
    new ProblemError({
      status: 422,
      code: 'validation.failed',
      detail: 'bad input',
      errors: [{ field: 'project.name', message: 'is required' }],
    }),
    'req_1',
  );
  assert.equal(problem.detail, 'bad input');
  assert.deepEqual(problem.errors, [{ field: 'project.name', message: 'is required' }]);
  const bare = buildProblem(new ProblemError({ status: 404, code: 'resource.not_found' }), 'req_2');
  assert.equal('detail' in bare, false);
  assert.equal('errors' in bare, false);
});

test('problem code and request id validation helpers', () => {
  assert.equal(isProblemCode('ingest.hash_mismatch'), true);
  assert.equal(isProblemCode('weird'), false);
  assert.equal(isProblemCode('UPPER.case'), false);
  assert.equal(isProblemCode(42), false);
  assert.equal(isProblemCode('method.not_allowed'), true);
});

test('center error bodies are parsed defensively and sanitized', () => {
  const center = {
    type: 'urn:feedstock:error:ingest.hash_mismatch',
    title: 'Hash mismatch',
    status: 422,
    detail: 'Snapshot hash does not match.',
    instance: 'req_center',
    code: 'ingest.hash_mismatch',
    request_id: 'req_center',
    errors: [{ field: 'snapshot_hash', message: 'mismatch' }],
    extra: 'ignored',
  };
  const parsed = parseProblemBody(center);
  assert.ok(parsed);
  assert.equal(parsed.code, 'ingest.hash_mismatch');
  assert.equal(parsed.status, 422);
  assert.equal(parsed.detail, 'Snapshot hash does not match.');
  assert.deepEqual(parsed.errors, [{ field: 'snapshot_hash', message: 'mismatch' }]);
  assert.equal(parseProblemBody('nope'), null);
  assert.equal(parseProblemBody(null), null);
  assert.equal(parseProblemBody({ code: 'not a code' }), null);
  // Unsafe shapes are dropped rather than forwarded verbatim.
  const dirty = parseProblemBody({
    code: 'ingest.invalid_snapshot',
    status: 422,
    detail: 42,
    title: '',
    errors: [{ field: '', message: 'x' }, { field: 'files[0].path', message: 'bad' }, 'junk'],
  });
  assert.ok(dirty);
  assert.equal(dirty.detail, undefined);
  assert.equal(dirty.title, undefined);
  assert.deepEqual(dirty.errors, [{ field: 'files[0].path', message: 'bad' }]);
});

test('problemFromCenterError preserves center code/status/title/detail/errors but uses connector request id', () => {
  const centerBody = {
    type: 'urn:feedstock:error:connector.conflict',
    title: 'Connector conflict',
    status: 409,
    detail: 'Project is being processed.',
    instance: 'req_center',
    code: 'connector.conflict',
    request_id: 'req_center',
    errors: [{ field: 'project.name', message: 'busy' }],
  };
  const problem = problemFromCenterError(centerBody, 409, 'req_local');
  assert.equal(problem.code, 'connector.conflict');
  assert.equal(problem.status, 409);
  assert.equal(problem.title, 'Connector conflict');
  assert.equal(problem.detail, 'Project is being processed.');
  assert.equal(problem.request_id, 'req_local');
  assert.equal(problem.instance, 'req_local');
  assert.equal(problem.type, 'urn:feedstock:error:connector.conflict');
  assert.deepEqual(problem.errors, [{ field: 'project.name', message: 'busy' }]);
});

test('problemFromCenterError maps non-problem responses to stable fallback codes', () => {
  // [center HTTP status, kind, expected code, expected connector HTTP status]
  const cases: Array<[number, string, string, number]> = [
    [401, 'ingest', 'auth.token_invalid', 401],
    [403, 'ingest', 'access.denied', 403],
    [404, 'ingest', 'resource.not_found', 404],
    [409, 'ingest', 'connector.conflict', 409],
    [422, 'ingest', 'validation.failed', 422],
    [500, 'ingest', 'service.unavailable', 503],
    [503, 'ingest', 'service.unavailable', 503],
    [401, 'redeem', 'ticket.invalid', 401],
    [409, 'redeem', 'ticket.used', 409],
    [422, 'redeem', 'validation.failed', 422],
    [503, 'redeem', 'service.unavailable', 503],
    [418, 'ingest', 'service.unavailable', 503],
  ];
  for (const [status, kind, code, expectedStatus] of cases) {
    const problem = problemFromCenterError(null, status, 'req_x', kind as 'ingest' | 'redeem');
    assert.equal(problem.code, code, `${status}/${kind}`);
    assert.equal(problem.status, expectedStatus, `${status}/${kind}`);
    assert.equal(problem.request_id, 'req_x');
    assert.ok(problem.title.length > 0);
  }
});

test('sendProblem writes application/problem+json with X-Request-Id', async () => {
  let written: any = null;
  const res: any = {
    headersSent: false,
    writeHead(status: number, headers: Record<string, string>) {
      written = { status, headers };
      this.headersSent = true;
    },
    end(body: string) {
      written.body = body;
    },
  };
  const problem = buildProblem(new ProblemError({ status: 401, code: 'ticket.invalid' }), 'req_9');
  sendProblem(res, problem, { 'Access-Control-Allow-Origin': 'https://web.test' });
  assert.equal(written.status, 401);
  assert.equal(written.headers['Content-Type'], 'application/problem+json');
  assert.equal(written.headers['X-Request-Id'], 'req_9');
  assert.equal(written.headers['Access-Control-Allow-Origin'], 'https://web.test');
  assert.deepEqual(JSON.parse(written.body), problem);
});

test('request id resolution echoes valid ids and generates safe ones otherwise', () => {
  assert.equal(resolveRequestId('abc.DEF_1-2'), 'abc.DEF_1-2');
  for (const invalid of [undefined, '', 'has space', 'semi;colon', 'a'.repeat(129), ['a', 'b'] as any]) {
    const id = resolveRequestId(invalid as any);
    assert.match(id, /^[A-Za-z0-9_.-]{1,128}$/);
    assert.notEqual(id, invalid);
  }
  assert.notEqual(generateRequestId(), generateRequestId());
  assert.match(generateRequestId(), /^req_[a-f0-9]{32}$/);
});

test('logger emits JSON lines with required request metadata and never logs raw objects', () => {
  const lines: string[] = [];
  const logger = new Logger((line) => lines.push(line));
  logger.info('request completed', {
    request_id: 'req_1',
    method: 'POST',
    path: '/v1/projects/ingest',
    status: 200,
    duration_ms: 12.5,
  });
  logger.warn('center call failed', { request_id: 'req_2', code: 'service.unavailable' });
  assert.equal(lines.length, 2);
  const first = JSON.parse(lines[0]);
  assert.equal(first.level, 'info');
  assert.equal(first.msg, 'request completed');
  assert.equal(first.request_id, 'req_1');
  assert.equal(first.method, 'POST');
  assert.equal(first.path, '/v1/projects/ingest');
  assert.equal(first.status, 200);
  assert.equal(first.duration_ms, 12.5);
  assert.match(first.time, /^\d{4}-\d{2}-\d{2}T/);
  const second = JSON.parse(lines[1]);
  assert.equal(second.level, 'warn');
  assert.equal(second.code, 'service.unavailable');
  // Non-serializable/undefined fields are dropped, and a message containing a newline stays on one line.
  const line = serializeLogLine({ time: 't', level: 'info', msg: 'a\nb', x: undefined });
  assert.equal(line.includes('\n'), false);
  assert.equal(JSON.parse(line).x, undefined);
});

// Behavior of the three local MCP tools: center mapping, output projection/provenance,
// error mapping, request_id correlation, invalid arguments and log hygiene.

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { headerValue } from './helpers/https-client';
import type { FakeCenterExchange, RecordedCenterRequest } from './helpers/fake-center';
import {
  MCP_CONNECTOR_ID,
  MCP_DEFAULT_HASH,
  MCP_EXPIRES_AT,
  MCP_FILE_ID,
  MCP_GRANT_ID,
  MCP_OTHER_FILE_ID,
  MCP_OTHER_PROJECT_ID,
  MCP_OTHER_USER_ID,
  MCP_PROJECT_ID,
  MCP_UPDATED_AT,
  MCP_USER_ID,
  mcpFile,
  mcpGrant,
  mcpMatchedFile,
  mcpProjectCard,
  mcpProjectDetail,
  mcpSearchPage,
  mcpUser,
  sha256Hex,
} from './helpers/mcp-fixtures';
import {
  callTool,
  expectJsonRpc,
  mcpCenterRequests,
  postMcp,
  structuredContent,
  toolErrorText,
} from './helpers/mcp-client';
import { getFreePort, startStack, TEST_PAT, type Stack } from './helpers/stack';
import { makeTempDir, removeDir } from './helpers/tmp';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('certs-mcp-tools-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

async function withStack(
  options: Partial<Parameters<typeof startStack>[0]>,
  fn: (stack: Stack) => Promise<void>,
): Promise<void> {
  const stack = await startStack({ certs, heartbeatIntervalMs: 3_600_000, ...options });
  try {
    await fn(stack);
  } finally {
    await stack.cleanup();
  }
}

function queryOf(record: RecordedCenterRequest): URLSearchParams {
  const url = new URL(record.path, 'https://center.local');
  return url.searchParams;
}

/** Register a center response that echoes the request's X-Request-Id. */
function echoRid(exchange: FakeCenterExchange): string {
  const rid = headerValue(exchange.req.headers, 'x-request-id');
  return rid ?? 'req_fake_center';
}

async function expectToolSuccess(res: Parameters<typeof expectJsonRpc>[0]): Promise<any> {
  const doc = expectJsonRpc(res);
  assert.equal('error' in doc, false, `unexpected JSON-RPC error: ${JSON.stringify(doc.error)}`);
  return structuredContent(res);
}

test('feedstock_search_projects maps filters and pagination onto the center search query', async () => {
  await withStack({}, async (stack) => {
    const qMarker = '季度 回款 UNIQUE-Q-MARKER-91';
    const args = {
      q: `  ${qMarker}  `,
      search_mode: 'semantic',
      connector_id: MCP_CONNECTOR_ID.toUpperCase(),
      tags: ['财务', '年度报告', '财务', '  保留空格  '],
      classification: 'L2',
      project_name: '2026 年度经营分析',
      path: 'reports/2026',
      updated_from: '2026-12-18T16:30:00+08:00',
      updated_to: '2026-12-18T17:00:00.123456789+08:00',
      access_status: 'granted',
      top_k: 5,
      page: 1,
    };
    const res = await callTool(stack, 'feedstock_search_projects', args);
    const structured = await expectToolSuccess(res);
    const transportRid = headerValue(res.headers, 'x-request-id') ?? '';
    const reqs = stack.center.requestsFor('/api/v1/search');
    assert.equal(reqs.length, 1);
    const req = reqs[0];
    assert.equal(req.method, 'POST');
    assert.equal(req.bodyText, '', 'search must send no request body');
    assert.equal(headerValue(req.headers, 'authorization'), `Bearer ${TEST_PAT}`);
    assert.equal(headerValue(req.headers, 'x-request-id'), transportRid);
    assert.equal(structured.request_id, transportRid);

    const query = queryOf(req);
    assert.equal(query.get('q'), qMarker, 'q is trimmed');
    assert.equal(query.get('search_mode'), 'semantic');
    assert.equal(query.get('connector_id'), MCP_CONNECTOR_ID.toLowerCase(), 'UUID is normalized to lowercase');
    assert.deepEqual(query.getAll('tag'), ['财务', '年度报告', '  保留空格  '], 'tags are deduped in order');
    assert.equal(query.get('classification'), 'L2');
    assert.equal(query.get('project_name'), '2026 年度经营分析');
    assert.equal(query.get('path'), 'reports/2026');
    assert.equal(query.get('updated_from'), '2026-12-18T08:30:00Z');
    assert.equal(query.get('updated_to'), '2026-12-18T09:00:00.123456789Z');
    assert.equal(query.get('access_status'), 'granted');
    assert.equal(query.get('top_k'), '5');
    assert.equal(query.get('page'), null);
    assert.equal(query.get('page_size'), null);

    // Page 2: page + page_size, no top_k.
    await expectToolSuccess(await callTool(stack, 'feedstock_search_projects', { q: 'x', top_k: 7, page: 2 }));
    let q2 = queryOf(stack.center.requestsFor('/api/v1/search').at(-1)!);
    assert.equal(q2.get('page'), '2');
    assert.equal(q2.get('page_size'), '7');
    assert.equal(q2.get('top_k'), null);

    // Defaults: only top_k=10; no q/search_mode when q is omitted or blank.
    await expectToolSuccess(await callTool(stack, 'feedstock_search_projects', {}));
    let q3 = queryOf(stack.center.requestsFor('/api/v1/search').at(-1)!);
    assert.deepEqual([...q3.entries()], [['top_k', '10']]);
    await expectToolSuccess(await callTool(stack, 'feedstock_search_projects', { q: '   ', search_mode: 'semantic', page: 1 }));
    let q4 = queryOf(stack.center.requestsFor('/api/v1/search').at(-1)!);
    assert.deepEqual([...q4.entries()], [['top_k', '10']]);

    // q active: default search_mode=hybrid; explicit page=1 maps to top_k.
    await expectToolSuccess(await callTool(stack, 'feedstock_search_projects', { q: '收入', top_k: 3, page: 1 }));
    const q5 = queryOf(stack.center.requestsFor('/api/v1/search').at(-1)!);
    assert.equal(q5.get('q'), '收入');
    assert.equal(q5.get('search_mode'), 'hybrid');
    assert.equal(q5.get('top_k'), '3');
    assert.equal(q5.get('page'), null);

    // Integer-valued JSON numbers (5.0) are accepted; tags empty is allowed; negative offsets normalize.
    const rawArgs = '{"q":"x","top_k":5.0,"page":2.0,"tags":[],"connector_id":"' + MCP_CONNECTOR_ID + '","updated_from":"2026-12-17T23:00:00-02:00"}';
    const rawPayload = `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"feedstock_search_projects","arguments":${rawArgs}}}`;
    const rawCall = await postMcp(stack, rawPayload);
    await expectToolSuccess(rawCall);
    const q6 = queryOf(stack.center.requestsFor('/api/v1/search').at(-1)!);
    assert.equal(q6.get('page'), '2');
    assert.equal(q6.get('page_size'), '5');
    assert.equal(q6.get('top_k'), null);
    assert.equal(q6.get('updated_from'), '2026-12-18T01:00:00Z');
    assert.equal(q6.get('tag'), null);
    assert.equal(q6.get('connector_id'), MCP_CONNECTOR_ID);

    // The query text is never echoed into results or logs.
    const blob = JSON.stringify(structured);
    assert.equal(blob.includes('UNIQUE-Q-MARKER-91'), false);
    assert.equal(stack.logs.join('\n').includes('UNIQUE-Q-MARKER-91'), false);
  });
});

test('feedstock_search_projects preserves provenance and projects off-schema center fields', async () => {
  await withStack({}, async (stack) => {
    stack.center.setRoute('/api/v1/search', (exchange) => {
      const page = mcpSearchPage({
        items: [
          mcpProjectCard({
            matchedFiles: [mcpMatchedFile({ extra: { rrf_score: 0.87, internal_rank: 1 } })],
            extra: { internal_debug: 'must-not-leak-card', rrf_k: 60, candidate_k: 50 },
          }),
        ],
        extra: { internal_page_debug: 'must-not-leak-page' },
      });
      exchange.sendJson(200, page, { 'X-Request-Id': echoRid(exchange) });
    });
    const res = await callTool(stack, 'feedstock_search_projects', { q: '年度报告' });
    const structured = await expectToolSuccess(res);
    const rid = structured.request_id;
    const expected = { ...mcpSearchPage(), request_id: rid };
    assert.deepEqual(structured, expected);
    const item = structured.items[0];
    assert.equal(item.connector_id, MCP_CONNECTOR_ID);
    assert.equal(item.connector_online, true);
    assert.equal(item.project_max_classification, 'L1');
    assert.equal(item.updated_at, MCP_UPDATED_AT);
    assert.equal(item.access_summary, 'direct');
    const file = item.matched_files[0];
    assert.equal(file.file_id, MCP_FILE_ID);
    assert.equal(file.path, 'reports/2026/annual-report.md');
    assert.equal(file.content_hash, MCP_DEFAULT_HASH);
    assert.equal(file.classification, 'L1');
    assert.equal(file.discoverability, 'public');
    assert.equal(file.access_status, 'direct');
    assert.equal(file.updated_at, MCP_UPDATED_AT);
    assert.equal(file.matched_by, 'keyword');
    const blob = JSON.stringify(structured);
    for (const leaked of ['must-not-leak-card', 'must-not-leak-page', 'internal_debug', 'rrf_k', 'candidate_k', 'rrf_score', 'internal_rank']) {
      assert.equal(blob.includes(leaked), false, `undeclared center field leaked: ${leaked}`);
    }

    // Browsing without q: empty matched_files and no matched_by; project-level provenance kept.
    stack.center.setRoute('/api/v1/search', (exchange) => {
      exchange.sendJson(200, mcpSearchPage({ items: [mcpProjectCard()] }), { 'X-Request-Id': echoRid(exchange) });
    });
    const browse = await expectToolSuccess(await callTool(stack, 'feedstock_search_projects', {}));
    assert.deepEqual(browse.items[0].matched_files, []);
    assert.equal(JSON.stringify(browse).includes('matched_by'), false);
    assert.equal(browse.items[0].connector_id, MCP_CONNECTOR_ID);
  });
});

test('feedstock_search_projects rejects invalid arguments as tool errors without calling the center', async () => {
  await withStack({}, async (stack) => {
    const tags129 = Array.from({ length: 129 }, () => 't');
    const cases: Array<[string, Record<string, unknown>]> = [
      ['rrf_k', { q: 'x', rrf_k: 7 }],
      ['candidate_k', { candidate_k: 10 }],
      ['semantic_min_score', { semantic_min_score: 0.5 }],
      ['metadata_min_score', { metadata_min_score: 0.5 }],
      ['lexical_weight', { lexical_weight: 1 }],
      ['metadata_weight', { metadata_weight: 1 }],
      ['semantic_weight', { semantic_weight: 1 }],
      ['page_size', { page_size: 20 }],
      ['role', { role: 'admin' }],
      ['permissions', { permissions: ['manage_grants'] }],
      ['user_id', { user_id: MCP_OTHER_USER_ID }],
      ['actor', { actor: MCP_OTHER_USER_ID }],
      ['subject', { subject: { type: 'user', id: MCP_OTHER_USER_ID } }],
      ['owner', { owner: MCP_OTHER_USER_ID }],
      ['manage_grants', { manage_grants: true }],
      ['top_k low', { top_k: 0 }],
      ['top_k high', { top_k: 201 }],
      ['top_k string', { top_k: '5' }],
      ['top_k bool', { top_k: true }],
      ['top_k fraction', { top_k: 1.5 }],
      ['page low', { page: 0 }],
      ['page negative', { page: -1 }],
      ['page overflow', { page: 1e20 }],
      ['q too long', { q: 'q'.repeat(2049) }],
      ['q null', { q: null }],
      ['tags wrong type', { tags: 'a' }],
      ['tags too many', { tags: tags129 }],
      ['tag too long', { tags: ['t'.repeat(65)] }],
      ['tag empty', { tags: [''] }],
      ['tag NUL', { tags: ['a\u0000b'] }],
      ['tag NUL second', { tags: ['ok', 'a\u0000b'] }],
      ['connector bad', { connector_id: 'bad' }],
      ['connector zero', { connector_id: '00000000-0000-0000-0000-000000000000' }],
      ['classification', { classification: 'L3' }],
      ['search_mode', { search_mode: 'fuzzy' }],
      ['access_status', { access_status: 'nope' }],
      ['updated_from format', { updated_from: '2026-12-18' }],
      ['updated_from invalid date', { updated_from: '2026-13-01T00:00:00Z' }],
      ['updated_to invalid date', { updated_to: '2026-02-30T00:00:00Z' }],
      ['updated range', { updated_from: '2026-12-19T00:00:00Z', updated_to: '2026-12-18T00:00:00Z' }],
      ['project_name empty', { project_name: '' }],
      ['path empty', { path: '' }],
      ['multiple', { top_k: 0, page: 0 }],
    ];
    const expectedMessages: Record<string, string> = {
      rrf_k: 'invalid arguments: rrf_k: unknown argument',
      candidate_k: 'invalid arguments: candidate_k: unknown argument',
      semantic_min_score: 'invalid arguments: semantic_min_score: unknown argument',
      metadata_min_score: 'invalid arguments: metadata_min_score: unknown argument',
      lexical_weight: 'invalid arguments: lexical_weight: unknown argument',
      metadata_weight: 'invalid arguments: metadata_weight: unknown argument',
      semantic_weight: 'invalid arguments: semantic_weight: unknown argument',
      page_size: 'invalid arguments: page_size: unknown argument',
      role: 'invalid arguments: role: unknown argument',
      permissions: 'invalid arguments: permissions: unknown argument',
      user_id: 'invalid arguments: user_id: unknown argument',
      actor: 'invalid arguments: actor: unknown argument',
      subject: 'invalid arguments: subject: unknown argument',
      owner: 'invalid arguments: owner: unknown argument',
      manage_grants: 'invalid arguments: manage_grants: unknown argument',
      'top_k low': 'invalid arguments: top_k: must be >= 1',
      'top_k high': 'invalid arguments: top_k: must be <= 200',
      'top_k string': 'invalid arguments: top_k: must be an integer',
      'top_k bool': 'invalid arguments: top_k: must be an integer',
      'top_k fraction': 'invalid arguments: top_k: must be an integer',
      'page low': 'invalid arguments: page: must be >= 1',
      'page negative': 'invalid arguments: page: must be >= 1',
      'page overflow': 'invalid arguments: page: must be an integer',
      'q too long': 'invalid arguments: q: must be at most 2048 characters',
      'q null': 'invalid arguments: q: must be a string',
      'tags wrong type': 'invalid arguments: tags: must be an array',
      'tags too many': 'invalid arguments: tags: must contain at most 128 items',
      'tag too long': 'invalid arguments: tags[0]: must be at most 64 characters',
      'tag empty': 'invalid arguments: tags[0]: must be at least 1 characters',
      'tag NUL': 'invalid arguments: tags[0]: must not contain NUL',
      'tag NUL second': 'invalid arguments: tags[1]: must not contain NUL',
      'connector bad': 'invalid arguments: connector_id: invalid UUID',
      'connector zero': 'invalid arguments: connector_id: invalid UUID',
      classification: 'invalid arguments: classification: must be one of ["L1","L2"]',
      search_mode: 'invalid arguments: search_mode: must be one of ["hybrid","keyword","semantic"]',
      access_status: 'invalid arguments: access_status: must be one of ["owner","direct","granted","pending","requestable"]',
      'updated_from format': 'invalid arguments: updated_from: invalid date-time',
      'updated_from invalid date': 'invalid arguments: updated_from: invalid date-time',
      'updated_to invalid date': 'invalid arguments: updated_to: invalid date-time',
      'updated range': 'invalid arguments: updated_from: must not be after updated_to',
      'project_name empty': 'invalid arguments: project_name: must be at least 1 characters',
      'path empty': 'invalid arguments: path: must be at least 1 characters',
      multiple: 'invalid arguments: page: must be >= 1; top_k: must be >= 1',
    };
    for (const [label, args] of cases) {
      const res = await callTool(stack, 'feedstock_search_projects', args);
      const err = toolErrorText(res);
      assert.equal(err.code, 'mcp.invalid_arguments', label);
      assert.equal(err.message, expectedMessages[label], label);
      assert.ok(err.message.length <= 512, label);
      assert.match(err.request_id, /^[A-Za-z0-9_.-]{1,128}$/, label);
    }
    assert.equal(mcpCenterRequests(stack).length, 0, 'invalid arguments must not call the center');
    assert.equal(stack.logs.join('\n').includes(TEST_PAT), false);
  });
});

test('feedstock_search_projects maps center problems, invalid responses and unreachable centers', async () => {
  await withStack({}, async (stack) => {
    // Valid problem passthrough: code, safe detail and center request_id win; transport header stays local.
    stack.center.setRoute('/api/v1/search', (exchange) => {
      exchange.sendProblem(403, 'auth.password_change_required', {
        title: 'Password change required',
        detail: 'A password change is required before using this API.',
        requestId: 'center-search-rid-001',
      });
    });
    const problemRes = await callTool(stack, 'feedstock_search_projects', { q: 'x' });
    const transportRid = headerValue(problemRes.headers, 'x-request-id') ?? '';
    assert.equal(problemRes.status, 200);
    const problemErr = toolErrorText(problemRes);
    assert.equal(problemErr.code, 'auth.password_change_required');
    assert.equal(problemErr.message, 'A password change is required before using this API.');
    assert.equal(problemErr.request_id, 'center-search-rid-001');
    assert.notEqual(transportRid, 'center-search-rid-001');
    assert.equal(headerValue(stack.center.requestsFor('/api/v1/search')[0].headers, 'x-request-id'), transportRid);

    // Problem without detail falls back to title.
    stack.center.setRoute('/api/v1/search', (exchange) => {
      exchange.sendProblem(500, 'internal.error', { title: 'Internal error', requestId: echoRid(exchange) });
    });
    const titleErr = toolErrorText(await callTool(stack, 'feedstock_search_projects', { q: 'x' }));
    assert.equal(titleErr.code, 'internal.error');
    assert.equal(titleErr.message, 'Internal error');

    // Control characters are sanitized and messages are truncated to 512 code points.
    stack.center.setRoute('/api/v1/search', (exchange) => {
      exchange.sendProblem(422, 'validation.failed', {
        title: 'Validation failed',
        detail: `bad\u0000detail\nwith\tcontrol ${'x'.repeat(700)}`,
        requestId: echoRid(exchange),
      });
    });
    const sanitized = toolErrorText(await callTool(stack, 'feedstock_search_projects', { q: 'x' }));
    assert.equal(sanitized.code, 'validation.failed');
    assert.ok([...sanitized.message].length <= 512);
    assert.equal(/[\u0000-\u001f\u007f]/.test(sanitized.message), false);
    assert.ok(sanitized.message.startsWith('bad detail with control'));

    // Non-problem 500 with internal trace → mcp.center_invalid_response; trace never leaks.
    const trace = 'UPSTREAM-TRACE-SECRET-9271';
    stack.center.setRoute('/api/v1/search', (exchange) => {
      exchange.sendRaw(500, trace, 'text/plain', { 'X-Request-Id': 'req-badresp-1' });
    });
    const nonProblem = await callTool(stack, 'feedstock_search_projects', { q: 'x' });
    const nonProblemErr = toolErrorText(nonProblem);
    assert.equal(nonProblemErr.code, 'mcp.center_invalid_response');
    assert.equal(nonProblemErr.message, 'The center returned an invalid response.');
    assert.equal(nonProblemErr.request_id, 'req-badresp-1', 'response X-Request-Id is preferred for invalid responses');
    assert.equal(nonProblem.text.includes(trace), false);
    assert.equal(stack.logs.join('\n').includes(trace), false);

    // Malformed problem request_id falls back to the response X-Request-Id (then the transport id).
    stack.center.setRoute('/api/v1/search', (exchange) => {
      exchange.sendProblem(403, 'access.denied', {
        detail: 'The resource is not visible to the caller.',
        requestId: 'bad request id with spaces',
        xRequestId: 'req-header-valid-1',
      });
    });
    const fallbackErr = toolErrorText(await callTool(stack, 'feedstock_search_projects', { q: 'x' }));
    assert.equal(fallbackErr.code, 'access.denied');
    assert.equal(fallbackErr.request_id, 'req-header-valid-1');
    stack.center.setRoute('/api/v1/search', (exchange) => {
      exchange.sendProblem(403, 'access.denied', {
        detail: 'The resource is not visible to the caller.',
        requestId: 'bad request id with spaces',
        xRequestId: 'also bad',
      });
    });
    const fallbackRes = await callTool(stack, 'feedstock_search_projects', { q: 'x' });
    const fallbackLocal = toolErrorText(fallbackRes);
    assert.equal(fallbackLocal.request_id, headerValue(fallbackRes.headers, 'x-request-id'));

    // Redirects are not followed.
    stack.center.setRoute('/api/v1/search', (exchange) => {
      exchange.sendRaw(302, '', 'text/plain', { Location: '/api/v1/search-redirected' });
    });
    stack.center.setRoute('/api/v1/search-redirected', (exchange) => {
      exchange.sendJson(200, mcpSearchPage(), { 'X-Request-Id': echoRid(exchange) });
    });
    const redirectErr = toolErrorText(await callTool(stack, 'feedstock_search_projects', { q: 'x' }));
    assert.equal(redirectErr.code, 'mcp.center_invalid_response');
    assert.equal(stack.center.requestsFor('/api/v1/search-redirected').length, 0);

    // 200 with invalid JSON / unsupported schema_version / missing or invalid fields.
    const invalidBodies: Array<(exchange: FakeCenterExchange) => void> = [
      (exchange) => exchange.sendRaw(200, '{bad-json', 'application/json'),
      (exchange) => exchange.sendJson(200, { ...mcpSearchPage(), schema_version: '2' }),
      (exchange) => exchange.sendJson(200, { schema_version: '1', items: [], page: 1, page_size: 10 }),
      (exchange) => exchange.sendJson(200, { ...mcpSearchPage(), items: [{ project_id: MCP_PROJECT_ID }] }),
      (exchange) => exchange.sendJson(200, { ...mcpSearchPage(), page: 0 }),
      (exchange) => exchange.sendJson(200, []),
    ];
    for (const respond of invalidBodies) {
      stack.center.setRoute('/api/v1/search', respond);
      const err = toolErrorText(await callTool(stack, 'feedstock_search_projects', { q: 'x' }));
      assert.equal(err.code, 'mcp.center_invalid_response');
    }
  });

  // Unreachable center: connection refused maps to mcp.center_unreachable without leaking the URL.
  const deadPort = await getFreePort('127.0.0.1');
  await withStack({ configOverrides: { center_url: `https://127.0.0.1:${deadPort}` } }, async (stack) => {
    const res = await callTool(stack, 'feedstock_search_projects', { q: 'x' });
    const err = toolErrorText(res);
    assert.equal(err.code, 'mcp.center_unreachable');
    assert.equal(err.message, 'The center service could not be reached.');
    assert.equal(err.message.includes(String(deadPort)), false);
    assert.equal(err.message.includes('127.0.0.1'), false);
    assert.match(err.request_id, /^[A-Za-z0-9_.-]{1,128}$/);
  });
});

test('feedstock_get_project maps project detail, preserves provenance and drops undeclared fields', async () => {
  await withStack({}, async (stack) => {
    const file1 = { fileId: MCP_FILE_ID, path: 'reports/2026/annual-report.md', classification: 'L1', accessStatus: 'direct' };
    const file2 = {
      fileId: MCP_OTHER_FILE_ID,
      path: 'reports/2026/board-minutes.md',
      classification: 'L2',
      discoverability: 'restricted',
      accessStatus: 'pending',
      contentHash: sha256Hex('minutes'),
    };
    stack.center.setRoute('/api/v1/projects/detail', (exchange) => {
      exchange.sendJson(
        200,
        mcpProjectDetail({
          files: [
            mcpFile(file1),
            mcpFile({ ...file2, extra: { internal_file_note: 'must-not-leak-file' } }),
          ],
          discoverability: 'restricted',
          projectMaxClassification: 'L2',
          connectorOnline: false,
          extra: { internal_project_note: 'must-not-leak-project', grant_count: 9 },
        }),
        { 'X-Request-Id': echoRid(exchange) },
      );
    });
    const res = await callTool(stack, 'feedstock_get_project', { project_id: MCP_PROJECT_ID.toUpperCase() });
    const structured = await expectToolSuccess(res);
    const reqs = stack.center.requestsFor('/api/v1/projects/detail');
    assert.equal(reqs.length, 1);
    const req = reqs[0];
    assert.equal(req.method, 'POST');
    assert.equal(req.bodyText, '');
    assert.equal(headerValue(req.headers, 'authorization'), `Bearer ${TEST_PAT}`);
    assert.equal(headerValue(req.headers, 'x-request-id'), headerValue(res.headers, 'x-request-id'));
    assert.equal(queryOf(req).get('project_id'), MCP_PROJECT_ID.toLowerCase());

    const expected = {
      ...mcpProjectDetail({
        files: [mcpFile(file1), mcpFile(file2)],
        discoverability: 'restricted',
        projectMaxClassification: 'L2',
        connectorOnline: false,
      }),
      schema_version: '1',
      request_id: structured.request_id,
    };
    assert.deepEqual(structured, expected);
    assert.equal(structured.project_id, MCP_PROJECT_ID);
    assert.equal(structured.connector_id, MCP_CONNECTOR_ID);
    assert.equal(structured.connector_online, false);
    assert.equal(structured.project_max_classification, 'L2');
    assert.equal(structured.discoverability, 'restricted');
    assert.equal(structured.updated_at, MCP_UPDATED_AT);
    assert.deepEqual(structured.files.map((file: any) => file.file_id), [MCP_FILE_ID, MCP_OTHER_FILE_ID]);
    assert.equal(structured.files[1].content_hash, sha256Hex('minutes'));
    assert.equal(structured.files[1].access_status, 'pending');
    const blob = JSON.stringify(structured);
    for (const leaked of ['must-not-leak-project', 'must-not-leak-file', 'internal_project_note', 'internal_file_note', 'grant_count']) {
      assert.equal(blob.includes(leaked), false, `undeclared center field leaked: ${leaked}`);
    }
  });
});

test('feedstock_get_project rejects invalid arguments, maps center errors and detects invalid detail bodies', async () => {
  await withStack({}, async (stack) => {
    // Invalid arguments never call the center.
    const invalid: Array<[Record<string, unknown>, string]> = [
      [{}, 'invalid arguments: project_id: required'],
      [{ project_id: 'not-a-uuid' }, 'invalid arguments: project_id: invalid UUID'],
      [{ project_id: '00000000-0000-0000-0000-000000000000' }, 'invalid arguments: project_id: invalid UUID'],
      [{ project_id: 123 }, 'invalid arguments: project_id: must be a string'],
      [{ project_id: MCP_PROJECT_ID, role: 'admin' }, 'invalid arguments: role: unknown argument'],
      [{ project_id: MCP_PROJECT_ID, permissions: ['view'] }, 'invalid arguments: permissions: unknown argument'],
      [{ project_id: MCP_PROJECT_ID, user_id: MCP_OTHER_USER_ID }, 'invalid arguments: user_id: unknown argument'],
      [{ project_id: MCP_PROJECT_ID, manage_grants: true }, 'invalid arguments: manage_grants: unknown argument'],
      [{ project_id: MCP_PROJECT_ID, subject: { type: 'user', id: MCP_OTHER_USER_ID } }, 'invalid arguments: subject: unknown argument'],
    ];
    for (const [args, message] of invalid) {
      const err = toolErrorText(await callTool(stack, 'feedstock_get_project', args));
      assert.equal(err.code, 'mcp.invalid_arguments');
      assert.equal(err.message, message, JSON.stringify(args));
    }
    assert.equal(mcpCenterRequests(stack).length, 0);

    // Not found / invisibility are safe: message does not echo the project id.
    stack.center.setRoute('/api/v1/projects/detail', (exchange) => {
      exchange.sendProblem(404, 'resource.not_found', {
        detail: 'The resource does not exist or is not visible to the caller.',
        requestId: 'center-proj-rid-9',
      });
    });
    const notFound = toolErrorText(await callTool(stack, 'feedstock_get_project', { project_id: MCP_OTHER_PROJECT_ID }));
    assert.equal(notFound.code, 'resource.not_found');
    assert.equal(notFound.message, 'The resource does not exist or is not visible to the caller.');
    assert.equal(notFound.request_id, 'center-proj-rid-9');
    assert.equal(notFound.message.includes(MCP_OTHER_PROJECT_ID), false);

    // access.denied passthrough.
    stack.center.setRoute('/api/v1/projects/detail', (exchange) => {
      exchange.sendProblem(403, 'access.denied', { detail: 'The resource is visible but the requested action is not allowed.' });
    });
    assert.equal(toolErrorText(await callTool(stack, 'feedstock_get_project', { project_id: MCP_PROJECT_ID })).code, 'access.denied');

    // Invalid detail bodies → mcp.center_invalid_response.
    const mutations: Array<[string, (doc: Record<string, any>) => void]> = [
      ['missing files', (doc) => delete doc.files],
      ['missing owner', (doc) => delete doc.owner],
      ['bad file hash', (doc) => { doc.files[0].content_hash = 'XYZ'; }],
      ['bad classification', (doc) => { doc.project_max_classification = 'L3'; }],
      ['bad connector_online', (doc) => { doc.connector_online = 'yes'; }],
      ['files wrong type', (doc) => { doc.files = 'none'; }],
      ['empty project name', (doc) => { doc.project_name = ''; }],
    ];
    for (const [label, mutate] of mutations) {
      stack.center.setRoute('/api/v1/projects/detail', (exchange) => {
        const doc = mcpProjectDetail() as Record<string, any>;
        mutate(doc);
        exchange.sendJson(200, doc, { 'X-Request-Id': echoRid(exchange) });
      });
      const err = toolErrorText(await callTool(stack, 'feedstock_get_project', { project_id: MCP_PROJECT_ID }));
      assert.equal(err.code, 'mcp.center_invalid_response', label);
    }

    // Redirect and non-problem responses → invalid response; redirect target is not requested.
    stack.center.setRoute('/api/v1/projects/detail', (exchange) => {
      exchange.sendRaw(307, '', 'text/plain', { Location: 'https://elsewhere.example/' });
    });
    assert.equal(toolErrorText(await callTool(stack, 'feedstock_get_project', { project_id: MCP_PROJECT_ID })).code, 'mcp.center_invalid_response');
    stack.center.setRoute('/api/v1/projects/detail', (exchange) => {
      exchange.sendRaw(500, 'boom', 'text/plain');
    });
    assert.equal(toolErrorText(await callTool(stack, 'feedstock_get_project', { project_id: MCP_PROJECT_ID })).code, 'mcp.center_invalid_response');
  });
});

test('feedstock_request_access resolves the current user and submits a self-only grant for the current user', async () => {
  await withStack({}, async (stack) => {
    const purposeMarker = '用于复盘年度重点客户案例 UNIQUE-PURPOSE-55';
    stack.center.setRoute('/api/v1/grants/create', (exchange) => {
      const body = exchange.record.json;
      const grant = mcpGrant({
        resourceType: body.resources[0].type,
        resourceId: body.resources[0].id,
        subjectId: body.subject.id,
        action: body.action,
        purpose: body.purpose,
        extra: { internal_debug: 'must-not-be-forwarded' },
      });
      exchange.sendJson(201, grant, { 'X-Request-Id': echoRid(exchange) });
    });
    stack.center.requests = [];
    const res = await callTool(stack, 'feedstock_request_access', {
      resource_type: 'file',
      resource_id: MCP_FILE_ID.toUpperCase(),
      action: 'fetch_raw',
      purpose: purposeMarker,
      expires_in_days: 30,
    });
    const structured = await expectToolSuccess(res);
    const reqs = mcpCenterRequests(stack);
    assert.deepEqual(reqs.map((r) => r.path), ['/api/v1/auth/me', '/api/v1/grants/create']);
    const [meReq, grantReq] = reqs;
    const transportRid = headerValue(res.headers, 'x-request-id');
    assert.equal(structured.request_id, transportRid);
    for (const req of reqs) {
      assert.equal(headerValue(req.headers, 'authorization'), `Bearer ${TEST_PAT}`);
      assert.equal(headerValue(req.headers, 'x-request-id'), transportRid);
    }
    assert.equal(meReq.method, 'POST');
    assert.equal(meReq.bodyText, '');
    assert.equal(grantReq.method, 'POST');
    assert.equal(headerValue(grantReq.headers, 'content-type'), 'application/json');
    assert.deepEqual(grantReq.json, {
      resources: [{ type: 'file', id: MCP_FILE_ID }],
      subject: { type: 'user', id: MCP_USER_ID },
      action: 'fetch_raw',
      purpose: purposeMarker,
      expires_in_days: 30,
    });
    const expected = {
      ...mcpGrant({
        resourceType: 'file',
        resourceId: MCP_FILE_ID,
        subjectId: MCP_USER_ID,
        action: 'fetch_raw',
        purpose: purposeMarker,
      }),
      schema_version: '1',
      request_id: transportRid,
    };
    assert.deepEqual(structured, expected);
    assert.equal(structured.state, 'pending');
    assert.equal(structured.subject.type, 'user');
    assert.equal(structured.grant_id, MCP_GRANT_ID);
    assert.equal(structured.created_at, MCP_UPDATED_AT);
    assert.equal(structured.expires_at, MCP_EXPIRES_AT);
    assert.equal('internal_debug' in structured, false);
    // Purpose is part of the result by contract but must never be logged.
    assert.equal(stack.logs.join('\n').includes('UNIQUE-PURPOSE-55'), false);

    // Omitting expires_in_days omits the field; project/view requests are supported.
    stack.center.requests = [];
    await expectToolSuccess(await callTool(stack, 'feedstock_request_access', {
      resource_type: 'project',
      resource_id: MCP_PROJECT_ID,
      action: 'view',
      purpose: '查阅项目',
    }));
    const body2 = stack.center.requestsFor('/api/v1/grants/create')[0].json;
    assert.equal('expires_in_days' in body2, false);
    assert.deepEqual(body2.resources, [{ type: 'project', id: MCP_PROJECT_ID }]);
    assert.deepEqual(body2.subject, { type: 'user', id: MCP_USER_ID });
    assert.equal(body2.action, 'view');
    assert.equal(body2.purpose, '查阅项目');

    // Whitespace in purpose is preserved when sent; blank purpose is rejected locally.
    await expectToolSuccess(await callTool(stack, 'feedstock_request_access', {
      resource_type: 'project',
      resource_id: MCP_PROJECT_ID,
      action: 'view',
      purpose: ' 用于测试项目申请 ',
    }));
    assert.equal(stack.center.requestsFor('/api/v1/grants/create').at(-1)!.json.purpose, ' 用于测试项目申请 ');
  });
});

test('feedstock_request_access accepts a 200 grant and propagates response request ids', async () => {
  await withStack({}, async (stack) => {
    stack.center.setRoute('/api/v1/auth/me', (exchange) => {
      exchange.sendJson(200, mcpUser(), { 'X-Request-Id': 'req-auth-me-1' });
    });
    let grantSeenRequestId: string | undefined;
    stack.center.setRoute('/api/v1/grants/create', (exchange) => {
      grantSeenRequestId = headerValue(exchange.req.headers, 'x-request-id');
      const body = exchange.record.json;
      exchange.sendJson(
        200,
        mcpGrant({
          resourceType: body.resources[0].type,
          resourceId: body.resources[0].id,
          subjectId: body.subject.id,
          action: body.action,
          purpose: body.purpose,
          state: 'active',
        }),
        { 'X-Request-Id': 'req-grant-2' },
      );
    });
    const res = await callTool(stack, 'feedstock_request_access', {
      resource_type: 'file',
      resource_id: MCP_FILE_ID,
      action: 'fetch_raw',
      purpose: 'p',
      expires_in_days: 14,
    });
    const structured = await expectToolSuccess(res);
    assert.equal(grantSeenRequestId, 'req-auth-me-1', 'auth/me response id is propagated to grants/create');
    assert.equal(structured.request_id, 'req-grant-2', 'grant response X-Request-Id wins');
    assert.equal(structured.state, 'active');
    const transportRid = headerValue(res.headers, 'x-request-id');
    assert.ok(transportRid);
    assert.notEqual(transportRid, 'req-grant-2', 'transport X-Request-Id stays the local request id');
    assert.equal(headerValue(stack.center.requestsFor('/api/v1/auth/me')[0].headers, 'x-request-id'), transportRid);

    // A grant without expires_at/decided_* fields is still valid output.
    stack.center.setRoute('/api/v1/grants/create', (exchange) => {
      const body = exchange.record.json;
      exchange.sendJson(201, mcpGrant({
        resourceType: body.resources[0].type,
        resourceId: body.resources[0].id,
        subjectId: body.subject.id,
        action: body.action,
        purpose: body.purpose,
        expiresAt: null,
      }));
    });
    const noExpiry = await expectToolSuccess(await callTool(stack, 'feedstock_request_access', {
      resource_type: 'project',
      resource_id: MCP_PROJECT_ID,
      action: 'view',
      purpose: 'p',
    }));
    assert.equal('expires_at' in noExpiry, false);
  });
});

test('feedstock_request_access rejects impersonation/escalation and invalid arguments without calling the center', async () => {
  await withStack({}, async (stack) => {
    const base = { resource_type: 'file', resource_id: MCP_FILE_ID, action: 'fetch_raw', purpose: 'x' };
    const cases: Array<[string, Record<string, unknown>, string]> = [
      ['missing all', {}, 'invalid arguments: resource_type: required; resource_id: required; action: required; purpose: required'],
      ['manage_grants action', { ...base, action: 'manage_grants' }, 'invalid arguments: action: must be one of ["view","fetch_raw"]'],
      ['bad resource type', { ...base, resource_type: 'group' }, 'invalid arguments: resource_type: must be one of ["project","file"]'],
      ['zero resource', { ...base, resource_id: '00000000-0000-0000-0000-000000000000' }, 'invalid arguments: resource_id: invalid UUID'],
      ['bad resource', { ...base, resource_id: 'bad' }, 'invalid arguments: resource_id: invalid UUID'],
      ['manage_grants flag', { ...base, manage_grants: true }, 'invalid arguments: manage_grants: unknown argument'],
      ['subject self-report', { ...base, subject: { type: 'user', id: MCP_OTHER_USER_ID } }, 'invalid arguments: subject: unknown argument'],
      ['user_id self-report', { ...base, user_id: MCP_OTHER_USER_ID }, 'invalid arguments: user_id: unknown argument'],
      ['actor self-report', { ...base, actor: MCP_OTHER_USER_ID }, 'invalid arguments: actor: unknown argument'],
      ['on_behalf_of self-report', { ...base, on_behalf_of: MCP_OTHER_USER_ID }, 'invalid arguments: on_behalf_of: unknown argument'],
      ['owner self-report', { ...base, owner: MCP_OTHER_USER_ID }, 'invalid arguments: owner: unknown argument'],
      ['role self-report', { ...base, role: 'admin' }, 'invalid arguments: role: unknown argument'],
      ['permissions', { ...base, permissions: ['manage_grants'] }, 'invalid arguments: permissions: unknown argument'],
      ['resources', { ...base, resources: [{ type: 'file', id: MCP_FILE_ID }] }, 'invalid arguments: resources: unknown argument'],
      ['grant_id', { ...base, grant_id: MCP_GRANT_ID }, 'invalid arguments: grant_id: unknown argument'],
      ['blank purpose', { ...base, purpose: '   ' }, 'invalid arguments: purpose: must not be blank'],
      ['empty purpose', { ...base, purpose: '' }, 'invalid arguments: purpose: must be at least 1 characters'],
      ['purpose too long', { ...base, purpose: 'p'.repeat(1025) }, 'invalid arguments: purpose: must be at most 1024 characters'],
      ['purpose wrong type', { ...base, purpose: 5 }, 'invalid arguments: purpose: must be a string'],
      ['expires 0', { ...base, expires_in_days: 0 }, 'invalid arguments: expires_in_days: must be >= 1'],
      ['expires 3651', { ...base, expires_in_days: 3651 }, 'invalid arguments: expires_in_days: must be <= 3650'],
      ['expires fraction', { ...base, expires_in_days: 1.5 }, 'invalid arguments: expires_in_days: must be an integer'],
    ];
    for (const [label, args, message] of cases) {
      const err = toolErrorText(await callTool(stack, 'feedstock_request_access', args));
      assert.equal(err.code, 'mcp.invalid_arguments', label);
      assert.equal(err.message, message, label);
    }
    assert.equal(mcpCenterRequests(stack).length, 0);
    assert.equal(stack.logs.join('\n').includes(MCP_OTHER_USER_ID), false);
  });
});

test('feedstock_request_access maps center errors, mismatched grants and unreachable centers safely', async () => {
  await withStack({}, async (stack) => {
    const args = { resource_type: 'file', resource_id: MCP_FILE_ID, action: 'fetch_raw', purpose: 'x' };
    const resetRoutes = () => {
      stack.center.setRoute('/api/v1/auth/me', null);
      stack.center.setRoute('/api/v1/grants/create', null);
    };

    // /auth/me problem stops before grants/create.
    stack.center.requests = [];
    stack.center.setRoute('/api/v1/auth/me', (exchange) => {
      exchange.sendProblem(401, 'auth.token_invalid', { detail: 'The access token is invalid.', requestId: 'req-auth-401' });
    });
    let err = toolErrorText(await callTool(stack, 'feedstock_request_access', args));
    assert.equal(err.code, 'auth.token_invalid');
    assert.equal(err.message, 'The access token is invalid.');
    assert.equal(err.request_id, 'req-auth-401');
    assert.equal(stack.center.requestsFor('/api/v1/grants/create').length, 0);

    // /auth/me 200 without a valid user_id → invalid response, no grants call.
    for (const body of [{ username: 'tester' }, { user_id: 'bad' }, { user_id: '00000000-0000-0000-0000-000000000000' }, { user_id: 5 }]) {
      stack.center.requests = [];
      stack.center.setRoute('/api/v1/auth/me', (exchange) => exchange.sendJson(200, body));
      err = toolErrorText(await callTool(stack, 'feedstock_request_access', args));
      assert.equal(err.code, 'mcp.center_invalid_response', JSON.stringify(body));
      assert.equal(stack.center.requestsFor('/api/v1/grants/create').length, 0);
    }

    // /grants/create problem passthrough.
    resetRoutes();
    stack.center.setRoute('/api/v1/grants/create', (exchange) => {
      exchange.sendProblem(422, 'validation.failed', {
        detail: 'The resource owner cannot request access to their own resource.',
        requestId: 'req-grant-422',
      });
    });
    err = toolErrorText(await callTool(stack, 'feedstock_request_access', args));
    assert.equal(err.code, 'validation.failed');
    assert.equal(err.message, 'The resource owner cannot request access to their own resource.');
    assert.equal(err.request_id, 'req-grant-422');

    // Mismatched grants are treated as invalid center responses.
    const mismatchMutations: Array<[string, (grant: Record<string, any>) => void]> = [
      ['subject other', (grant) => { grant.subject.id = MCP_OTHER_USER_ID; }],
      ['subject type group', (grant) => { grant.subject.type = 'group'; }],
      ['action wrong', (grant) => { grant.action = 'view'; }],
      ['resource wrong', (grant) => { grant.resources[0].id = MCP_OTHER_FILE_ID; }],
      ['resource type wrong', (grant) => { grant.resources[0].type = 'project'; }],
      ['resource count', (grant) => { grant.resources.push({ type: 'file', id: MCP_OTHER_FILE_ID }); }],
      ['action manage_grants', (grant) => { grant.action = 'manage_grants'; }],
    ];
    for (const [label, mutate] of mismatchMutations) {
      stack.center.setRoute('/api/v1/grants/create', (exchange) => {
        const body = exchange.record.json;
        const grant = mcpGrant({
          resourceType: body.resources[0].type,
          resourceId: body.resources[0].id,
          subjectId: body.subject.id,
          action: body.action,
          purpose: body.purpose,
        }) as Record<string, any>;
        mutate(grant);
        exchange.sendJson(201, grant, { 'X-Request-Id': echoRid(exchange) });
      });
      err = toolErrorText(await callTool(stack, 'feedstock_request_access', args));
      assert.equal(err.code, 'mcp.center_invalid_response', label);
    }

    // Invalid JSON, redirect, non-problem and unreachable grants stage.
    stack.center.setRoute('/api/v1/grants/create', (exchange) => exchange.sendRaw(201, '{bad', 'application/json'));
    assert.equal(toolErrorText(await callTool(stack, 'feedstock_request_access', args)).code, 'mcp.center_invalid_response');
    stack.center.setRoute('/api/v1/grants/create', (exchange) => exchange.sendRaw(302, '', 'text/plain', { Location: '/elsewhere' }));
    assert.equal(toolErrorText(await callTool(stack, 'feedstock_request_access', args)).code, 'mcp.center_invalid_response');
    stack.center.setRoute('/api/v1/grants/create', (exchange) => exchange.sendRaw(500, 'boom', 'text/plain'));
    assert.equal(toolErrorText(await callTool(stack, 'feedstock_request_access', args)).code, 'mcp.center_invalid_response');
    stack.center.setRoute('/api/v1/grants/create', (exchange) => {
      exchange.req.socket.destroy();
    });
    err = toolErrorText(await callTool(stack, 'feedstock_request_access', args));
    assert.equal(err.code, 'mcp.center_unreachable');
    assert.equal(err.message, 'The center service could not be reached.');

    // Unreachable auth/me stage.
    stack.center.setRoute('/api/v1/auth/me', (exchange) => {
      exchange.req.socket.destroy();
    });
    err = toolErrorText(await callTool(stack, 'feedstock_request_access', args));
    assert.equal(err.code, 'mcp.center_unreachable');
  });
});

test('MCP tool responses and logs do not leak PATs, queries, tags or request bodies', async () => {
  await withStack({}, async (stack) => {
    const qMarker = 'UNIQUE-Q-MARKER-91';
    const tagMarker = 'SECRET-TAG-77';
    const purposeMarker = 'SECRET-PURPOSE-88';
    const searchRes = await callTool(stack, 'feedstock_search_projects', { q: qMarker, tags: [tagMarker] });
    const search = await expectToolSuccess(searchRes);
    const projectRes = await callTool(stack, 'feedstock_get_project', { project_id: MCP_PROJECT_ID });
    const project = await expectToolSuccess(projectRes);
    const accessRes = await callTool(stack, 'feedstock_request_access', {
      resource_type: 'file',
      resource_id: MCP_FILE_ID,
      action: 'fetch_raw',
      purpose: purposeMarker,
    });
    const access = await expectToolSuccess(accessRes);

    for (const res of [searchRes, projectRes, accessRes]) {
      assert.equal(res.text.includes(TEST_PAT), false);
      assert.equal(res.text.includes('Bearer '), false);
      assert.equal(res.text.includes('Authorization'), false);
      assert.equal(res.text.includes('UPSTREAM-TRACE'), false);
    }
    for (const blob of [JSON.stringify(search), JSON.stringify(project), JSON.stringify(access)]) {
      assert.equal(blob.includes(qMarker), false);
      assert.equal(blob.includes(tagMarker), false);
      assert.equal(blob.includes(TEST_PAT), false);
    }
    // Search/project responses never carry q/tags; access keeps purpose by contract.
    assert.equal(JSON.stringify(search).includes(purposeMarker), false);
    assert.equal(JSON.stringify(project).includes(purposeMarker), false);
    assert.equal(access.purpose, purposeMarker);

    const logs = stack.logs.join('\n');
    for (const secret of [TEST_PAT, qMarker, tagMarker, purposeMarker, 'Bearer ', 'Authorization']) {
      assert.equal(logs.includes(secret), false, `logs must not contain ${secret}`);
    }
    const toolLogs = stack.logRecords().filter((record) => record.msg === 'mcp tool call');
    assert.equal(toolLogs.length, 3);
    for (const log of toolLogs) {
      for (const key of Object.keys(log)) {
        assert.ok(['time', 'level', 'msg', 'request_id', 'tool', 'code', 'duration_ms'].includes(key), `unexpected tool log field ${key}`);
      }
      assert.match(log.request_id, /^[A-Za-z0-9_.-]{1,128}$/);
      assert.equal(typeof log.tool, 'string');
      assert.equal(typeof log.duration_ms, 'number');
    }
  });
});

test('POST /mcp rejects unknown tool names, including the removed download tool', async () => {
  await withStack({}, async (stack) => {
    const res = await postMcp(stack, {
      jsonrpc: '2.0',
      id: 1,
      method: 'tools/call',
      params: { name: 'feedstock_download_file', arguments: { file_id: MCP_FILE_ID, project_id: MCP_PROJECT_ID } },
    });
    const doc = expectJsonRpc(res);
    assert.equal(doc.error.code, -32602);
    assert.equal(doc.error.message, 'Unknown tool: feedstock_download_file');
    assert.equal(mcpCenterRequests(stack).length, 0);
  });
});

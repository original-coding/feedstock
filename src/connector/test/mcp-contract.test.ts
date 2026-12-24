// Contract-sync tests for the connector-hosted local MCP: the live endpoint must match
// spec/mcp/{server,tools,errors}.json, the examples and the connector version.

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { join } from 'node:path';
import { validateSchemaValue } from '../src/mcp-schema';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import {
  expectJsonRpc,
  expectProblem,
  initializeRequest,
  loadMcpContract,
  postMcp,
  MCP_PATH,
} from './helpers/mcp-client';
import { startStack, type Stack } from './helpers/stack';
import { makeTempDir, removeDir, REPO_ROOT } from './helpers/tmp';

const CONNECTOR_ROOT = join(REPO_ROOT, 'src', 'connector');
const SPEC_DIR = join(REPO_ROOT, 'spec', 'mcp');
const README = readFileSync(join(SPEC_DIR, 'README.md'), 'utf8');

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('certs-mcp-contract-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

const TOOL_NAMES = ['feedstock_search_projects', 'feedstock_get_project', 'feedstock_request_access'];

async function withStack(fn: (stack: Stack) => Promise<void>): Promise<void> {
  const stack = await startStack({ certs, heartbeatIntervalMs: 3_600_000 });
  try {
    await fn(stack);
  } finally {
    await stack.cleanup();
  }
}

test('tools/list returns exactly the three-tool contract from spec/mcp/tools.json in fixed order', async () => {
  const contract = loadMcpContract();
  await withStack(async (stack) => {
    const res = await postMcp(stack, { jsonrpc: '2.0', id: 2, method: 'tools/list' });
    const doc = expectJsonRpc(res);
    assert.deepEqual(doc.result, contract.tools);
    assert.deepEqual(doc.result.tools.map((tool: any) => tool.name), TOOL_NAMES);
    assert.equal('nextCursor' in doc.result, false, 'tools/list must not paginate');
    const blob = JSON.stringify(doc.result);
    assert.equal(blob.includes('saved_path'), false, 'download fields must not appear');
    assert.equal(doc.result.tools.some((tool: any) => tool.name.includes('download')), false);
  });
});

test('initialize matches spec/mcp/server.json and points downloads to the host CLI', async () => {
  const contract = loadMcpContract();
  await withStack(async (stack) => {
    const res = await postMcp(stack, initializeRequest('2025-11-25', 1), { protocolVersion: null });
    const doc = expectJsonRpc(res);
    assert.deepEqual(doc.result, contract.server.initialize_result);
    assert.equal(doc.result.serverInfo.name, 'feedstock_mcp');
    assert.equal(doc.result.serverInfo.version, contract.server.initialize_result.serverInfo.version);
    assert.equal(doc.result.capabilities.tools.listChanged, false);
    for (const tool of TOOL_NAMES) assert.ok(doc.result.instructions.includes(tool), `instructions must mention ${tool}`);
    assert.ok(
      doc.result.instructions.includes('feedstock-connector-download --project-id <uuid> --file-id <uuid> --out <path>'),
      'instructions must point downloads to the host CLI',
    );
    assert.match(doc.result.instructions, /PAT/);
    assert.match(doc.result.instructions, /本地|loopback/i);
    assert.match(doc.result.instructions, /HTTP 回环/);
    assert.match(doc.result.instructions, /ca trust/);
    assert.equal(doc.result.instructions.includes('feedstock_download_file'), false);
    assert.equal(README.includes('feedstock_download_file'), false, 'README should not name the removed download tool');
  });
});

test('initialize negotiates supported revisions and falls back to the default', async () => {
  await withStack(async (stack) => {
    for (const version of ['2025-11-25', '2025-06-18']) {
      const res = await postMcp(stack, initializeRequest(version, 1), { protocolVersion: null });
      const doc = expectJsonRpc(res);
      assert.equal(doc.result.protocolVersion, version);
    }
    const unsupported = await postMcp(stack, initializeRequest('2026-07-28', 1), { protocolVersion: null });
    const doc = expectJsonRpc(unsupported);
    assert.equal(doc.result.protocolVersion, '2025-11-25');
  });
});

test('spec/mcp machine-readable files, examples and README are internally consistent', () => {
  const contract = loadMcpContract();
  const tools = contract.tools.tools as any[];
  const server = contract.server;
  const errors = contract.errors;

  // server.json
  assert.deepEqual(server.tool_order, TOOL_NAMES);
  assert.deepEqual(tools.map((tool) => tool.name), TOOL_NAMES);
  assert.equal(server.tools_file, 'tools.json');
  assert.deepEqual(server.protocol_versions, ['2025-11-25', '2025-06-18']);
  assert.equal(server.default_protocol_version, '2025-11-25');
  assert.ok(server.protocol_versions.includes(server.default_protocol_version));
  assert.equal(server.initialize_result.protocolVersion, server.default_protocol_version);
  assert.equal(server.endpoint.path, MCP_PATH);
  assert.equal(server.endpoint.method, 'POST');
  assert.equal(server.endpoint.scheme, 'http');
  assert.equal(server.endpoint.bind_host, '127.0.0.1');
  assert.equal(server.endpoint.port_field, 'mcp_listen_port');
  assert.equal(server.endpoint.default_port, 'listen_port + 1');
  assert.equal(server.endpoint.tls, false);
  assert.equal(server.endpoint.ca_required, false);
  assert.deepEqual(server.endpoint.host_header_allowlist, [
    '127.0.0.1:<mcp_listen_port>',
    'localhost:<mcp_listen_port>',
    '[::1]:<mcp_listen_port>',
  ]);
  assert.deepEqual(server.endpoint.https_connector_port, { path: '/mcp', served: false });
  assert.equal(server.endpoint.loopback_only, true);
  assert.equal(server.endpoint.origin, 'forbidden');
  assert.equal(server.endpoint.stateless, true);
  assert.equal(server.endpoint.sse, false);
  assert.equal(server.endpoint.max_body_bytes, 1048576);
  assert.match(server.endpoint.pat_file, /secrets\/pat\.txt$/);
  assert.match(server.endpoint.www_authenticate, /^Bearer\b/);

  // Connector version follows package.json.
  const packageVersion = JSON.parse(readFileSync(join(CONNECTOR_ROOT, 'package.json'), 'utf8')).version;
  assert.equal(server.initialize_result.serverInfo.version, packageVersion);

  // errors.json: local codes and endpoint errors are the current surface only.
  assert.deepEqual(Object.keys(errors.local_tool_codes).sort(), [
    'mcp.center_invalid_response',
    'mcp.center_unreachable',
    'mcp.internal_error',
    'mcp.invalid_arguments',
  ]);
  assert.equal(JSON.stringify(errors).includes('download'), false);
  assert.equal(JSON.stringify(errors).includes('mcp.connector_'), false);
  assert.equal(errors.endpoint_errors.non_loopback.code, 'access.denied');
  assert.equal(errors.endpoint_errors.host_not_allowed.code, 'access.denied');
  assert.equal(errors.endpoint_errors.origin_present.code, 'access.denied');
  assert.equal(errors.endpoint_errors.method_not_post.status, 405);
  assert.equal(errors.endpoint_errors.method_not_post.allow, 'POST');
  assert.equal(errors.endpoint_errors.authorization_missing.code, 'auth.login_required');
  assert.equal(errors.endpoint_errors.pat_mismatch.code, 'auth.token_invalid');
  assert.equal(errors.endpoint_errors.pat_not_configured.status, 503);
  assert.equal(errors.endpoint_errors.pat_not_configured.code, 'service.unavailable');
  assert.equal(errors.transport_problem.reused_codes['access.denied'], 403);
  assert.equal(errors.transport_problem.reused_codes['auth.login_required'], 401);
  assert.equal(errors.transport_problem.reused_codes['auth.token_invalid'], 401);
  assert.equal(errors.transport_problem.reused_codes['service.unavailable'], 503);
  assert.equal(errors.transport_problem.mcp_codes['mcp.origin_forbidden'], undefined);

  // tools.json schemas are 2020-12 and carry no download surface.
  for (const tool of tools) {
    assert.equal(tool.inputSchema.$schema, 'https://json-schema.org/draft/2020-12/schema');
    assert.equal(tool.outputSchema.$schema, 'https://json-schema.org/draft/2020-12/schema');
    assert.equal(tool.inputSchema.additionalProperties, false);
    assert.equal(tool.outputSchema.additionalProperties, false);
    assert.equal(tool.name.includes('download'), false);
    assert.equal(JSON.stringify(tool).includes('saved_path'), false);
  }

  // README mirrors the endpoint, auth, versions and CLI download guidance.
  for (const needle of [
    'POST /mcp',
    'Host',
    'HTTP 回环',
    '127.0.0.1',
    'mcp_listen_port',
    'ca trust',
    'access.denied',
    'auth.login_required',
    'auth.token_invalid',
    'service.unavailable',
    '2025-11-25',
    '2025-06-18',
    'feedstock-connector-download --project-id <uuid> --file-id <uuid> --out <path>',
    'loopback',
    ...TOOL_NAMES,
  ]) {
    assert.ok(README.includes(needle), `spec/mcp/README.md must mention ${needle}`);
  }

  // initialize example mirrors server.json.
  const initReq = JSON.parse(readFileSync(join(SPEC_DIR, 'examples', 'initialize.request.json'), 'utf8'));
  const initRes = JSON.parse(readFileSync(join(SPEC_DIR, 'examples', 'initialize.result.json'), 'utf8'));
  assert.equal(initReq.method, 'initialize');
  assert.deepEqual(initRes.result, server.initialize_result);

  // Tool request/result examples validate against the machine-readable schemas.
  for (const tool of tools) {
    const base = tool.name === 'feedstock_search_projects'
      ? 'search_projects'
      : tool.name === 'feedstock_get_project'
        ? 'get_project'
        : 'request_access';
    const req = JSON.parse(readFileSync(join(SPEC_DIR, 'examples', `${base}.request.json`), 'utf8'));
    const res = JSON.parse(readFileSync(join(SPEC_DIR, 'examples', `${base}.result.json`), 'utf8'));
    assert.equal(req.method, 'tools/call');
    assert.equal(req.params.name, tool.name);
    assert.deepEqual(validateSchemaValue(tool.inputSchema, req.params.arguments), [], `${base} request example must satisfy inputSchema`);
    assert.equal(res.result.isError, false);
    const structured = res.result.structuredContent;
    assert.deepEqual(JSON.parse(res.result.content[0].text), structured);
    assert.deepEqual(validateSchemaValue(tool.outputSchema, structured), [], `${base} result example must satisfy outputSchema`);
    assert.equal(structured.schema_version, '1');
    assert.match(structured.request_id, /^[A-Za-z0-9_.-]{1,128}$/);
  }

  // Error examples validate against schemas/tool-error.json and the local codes.
  const toolErrorSchema = JSON.parse(readFileSync(join(SPEC_DIR, 'schemas', 'tool-error.json'), 'utf8'));
  for (const base of ['invalid_arguments', 'resource_not_found']) {
    const res = JSON.parse(readFileSync(join(SPEC_DIR, 'examples', `${base}.result.json`), 'utf8'));
    assert.equal(res.result.isError, true);
    assert.equal('structuredContent' in res.result, false);
    const err = JSON.parse(res.result.content[0].text);
    assert.deepEqual(validateSchemaValue(toolErrorSchema, err), [], `${base} error example must satisfy tool-error schema`);
    assert.ok(err.message.length <= 512);
  }
  const invalidArgs = JSON.parse(
    readFileSync(join(SPEC_DIR, 'examples', 'invalid_arguments.result.json'), 'utf8'),
  ).result.content[0].text;
  assert.equal(JSON.parse(invalidArgs).code, 'mcp.invalid_arguments');
  assert.equal(JSON.parse(invalidArgs).message, 'invalid arguments: rrf_k: unknown argument');
  const notFound = JSON.parse(
    readFileSync(join(SPEC_DIR, 'examples', 'resource_not_found.result.json'), 'utf8'),
  ).result.content[0].text;
  assert.equal(JSON.parse(notFound).code, 'resource.not_found');

  // Example file set: no orphan download examples remain.
  const examples = readdirSync(join(SPEC_DIR, 'examples'));
  assert.equal(examples.some((name) => name.includes('download')), false);
});

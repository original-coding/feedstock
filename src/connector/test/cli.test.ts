import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { projectKey } from '../src/canonical';
import { CONNECTOR_ROOT, makeTempDir, removeDir } from './helpers/tmp';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { getFreePort, sha256, startStack, TEST_CREDENTIAL, TEST_PAT, type Stack } from './helpers/stack';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('certs-cli-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

const CLI_ENTRY = join(CONNECTOR_ROOT, 'dist', 'cli.js');
const SERVER_ENTRY = join(CONNECTOR_ROOT, 'dist', 'server.js');
const PACKAGE_VERSION = JSON.parse(readFileSync(join(CONNECTOR_ROOT, 'package.json'), 'utf8')).version as string;

interface CliRun {
  status: number | null;
  stdout: string;
  stderr: string;
}

function cleanEnv(extra: Record<string, string | undefined> = {}): NodeJS.ProcessEnv {
  const env: NodeJS.ProcessEnv = { ...process.env };
  delete env.FEEDSTOCK_PAT;
  for (const [key, value] of Object.entries(extra)) {
    if (value === undefined) delete env[key];
    else env[key] = value;
  }
  return env;
}

// Must be async: the connector and fake center run inside this test process, so a
// synchronous child would deadlock their event loop while the CLI waits for a response.
function runCli(
  args: string[],
  options: { env?: Record<string, string | undefined>; input?: string } = {},
): Promise<CliRun> {
  return new Promise<CliRun>((resolvePromise, reject) => {
    const child = spawn(process.execPath, [CLI_ENTRY, ...args], {
      cwd: CONNECTOR_ROOT,
      env: cleanEnv(options.env),
      stdio: ['pipe', 'pipe', 'pipe'],
    });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (chunk: Buffer) => { stdout += chunk.toString('utf8'); });
    child.stderr.on('data', (chunk: Buffer) => { stderr += chunk.toString('utf8'); });
    const timer = setTimeout(() => {
      child.kill('SIGKILL');
      reject(new Error(`CLI timed out: ${args.join(' ')}`));
    }, 30_000);
    child.on('error', (err) => {
      clearTimeout(timer);
      reject(err);
    });
    child.on('close', (code) => {
      clearTimeout(timer);
      resolvePromise({ status: code, stdout, stderr });
    });
    if (options.input !== undefined) child.stdin.end(options.input);
    else child.stdin.end();
  });
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolvePromise) => setTimeout(resolvePromise, ms));
}

async function waitFor(predicate: () => boolean, timeoutMs = 4000, label = 'condition'): Promise<void> {
  const start = Date.now();
  while (!predicate()) {
    if (Date.now() - start > timeoutMs) throw new Error(`timed out waiting for ${label}`);
    await sleep(15);
  }
}

function writeRequest(stack: Stack, project: string, content: string): { file: string; request: Record<string, any> } {
  const snap = stack.snapshot({ name: project, tags: [] }, [
    { path: 'a.md', content, summary: 'A', classification: 'L1' },
  ]);
  const file = join(stack.baseDir, `request-${project.replace(/[^a-z0-9_-]/gi, '_')}.json`);
  writeFileSync(file, JSON.stringify(snap.request));
  return { file, request: snap.request };
}

test('CLI surface: help/version and only the ingest command are exposed', async () => {
  const help = await runCli(['--help']);
  assert.equal(help.status, 0, help.stderr);
  assert.match(help.stdout, /ingest/);
  assert.match(help.stdout, /--config <path>/);
  assert.match(help.stdout, /--request <path\|->/);
  assert.match(help.stdout, /--direct/);
  assert.match(help.stdout, /FEEDSTOCK_PAT/);
  // No retrieval/status/remote-management commands are advertised.
  for (const word of ['fetch', 'status', 'serve', 'download', 'upload']) {
    assert.equal(new RegExp(`\\b${word}\\b`, 'i').test(help.stdout), false, `help must not advertise ${word}`);
  }

  const version = await runCli(['--version']);
  assert.equal(version.status, 0, version.stderr);
  assert.equal(version.stdout.trim(), `feedstock-connector ${PACKAGE_VERSION}`);

  const ingestHelp = await runCli(['ingest', '--help']);
  assert.equal(ingestHelp.status, 0, ingestHelp.stderr);
  assert.match(ingestHelp.stdout, /ingest --config <path> --request <path\|->/);

  for (const command of ['fetch', 'status', 'serve', 'list', 'download', 'remote']) {
    const res = await runCli([command, '--config', 'x']);
    assert.equal(res.status, 2, `${command}: ${res.stderr}`);
    assert.match(res.stderr, /unknown command/);
    assert.equal(res.stdout, '');
  }

  const noArgs = await runCli([]);
  assert.equal(noArgs.status, 2);
  assert.equal(noArgs.stdout, '');
  assert.match(noArgs.stderr, /error:/);

  const missingConfig = await runCli(['ingest', '--request', 'r.json']);
  assert.equal(missingConfig.status, 2);
  assert.match(missingConfig.stderr, /--config <path> is required/);

  const missingRequest = await runCli(['ingest', '--config', 'c.json']);
  assert.equal(missingRequest.status, 2);
  assert.match(missingRequest.stderr, /--request <path\|-> is required/);

  const missingPat = await runCli(['ingest', '--config', 'c.json', '--request', 'r.json']);
  assert.equal(missingPat.status, 2);
  assert.match(missingPat.stderr, /personal access token is required/);

  const secret = 'fspat_must_not_be_echoed_1234567890';
  const unknownOption = await runCli(['ingest', '--config', 'c.json', '--request', 'r.json', '--pat', secret, '--bogus', 'value']);
  assert.equal(unknownOption.status, 2);
  assert.match(unknownOption.stderr, /unknown option: --bogus/);
  assert.equal(unknownOption.stderr.includes(secret), false);
  assert.equal(unknownOption.stdout.includes(secret), false);

  const positional = await runCli(['ingest', '--config', 'c.json', '--request', 'r.json', '--pat', secret, 'extra']);
  assert.equal(positional.status, 2);
  assert.equal(positional.stderr.includes(secret), false);
  assert.equal(positional.stderr.includes('extra'), false, 'positional argument values are not echoed');
});

test('CLI end-to-end: ingest via file, --request -, FEEDSTOCK_PAT and --pat, with result JSON on stdout', async () => {
  const stack = await startStack({ certs });
  try {
    // Default local_api_url (https://127.0.0.1:<listen_port>) is used: the stack config omits it.
    assert.equal(stack.config.local_api_url, `https://127.0.0.1:${stack.port}`);
    assert.equal(stack.configPath.length > 0, true);

    const first = writeRequest(stack, 'cli-project', 'cli content one');
    const r1 = await runCli(['ingest', '--config', stack.configPath, '--request', first.file], {
      env: { FEEDSTOCK_PAT: TEST_PAT },
    });
    assert.equal(r1.status, 0, r1.stderr);
    assert.equal(r1.stderr, '');
    const result1 = JSON.parse(r1.stdout);
    assert.equal(result1.schema_version, '1');
    assert.equal(result1.status, 'created');
    assert.equal(stack.center.projects.get('cli-project')?.project_id, result1.project_id);
    assert.equal(
      JSON.parse(readFileSync(join(stack.storageDir, 'current', `${require('node:crypto').createHash('sha256').update('cli-project').digest('hex')}.json`), 'utf8')).snapshot_hash,
      result1.snapshot_hash,
    );
    const centerReq = stack.center.ingestRequests()[0];
    assert.equal(centerReq.headers.authorization, `Bearer ${TEST_PAT}`);
    assert.equal(centerReq.headers['x-feedstock-connector-token'], TEST_CREDENTIAL);
    assert.equal(r1.stdout.includes(TEST_PAT), false);
    assert.equal(r1.stdout.includes(TEST_CREDENTIAL), false);
    assert.equal(r1.stderr.includes(TEST_PAT), false);

    // Repeating the same request reports unchanged.
    const r2 = await runCli(['ingest', '--config', stack.configPath, '--request', first.file], {
      env: { FEEDSTOCK_PAT: TEST_PAT },
    });
    assert.equal(r2.status, 0, r2.stderr);
    assert.equal(JSON.parse(r2.stdout).status, 'unchanged');

    // --pat overrides a wrong FEEDSTOCK_PAT environment value.
    const second = writeRequest(stack, 'cli-stdin', 'cli content two');
    const r3 = await runCli(
      ['ingest', '--config', stack.configPath, '--request', '-', '--pat', TEST_PAT],
      { env: { FEEDSTOCK_PAT: 'fspat_wrong_env_token_0123456789' }, input: JSON.stringify(second.request) },
    );
    assert.equal(r3.status, 0, r3.stderr);
    assert.equal(JSON.parse(r3.stdout).status, 'created');
    assert.equal(stack.center.ingestRequests()[2].headers.authorization, `Bearer ${TEST_PAT}`);

    // A wrong --pat is decided by the center; the CLI exits 1 and prints the problem JSON on stderr.
    const wrong = await runCli(
      ['ingest', '--config', stack.configPath, '--request', first.file, '--pat', 'fspat_wrong_pat_0123456789'],
      { env: { FEEDSTOCK_PAT: TEST_PAT } },
    );
    assert.equal(wrong.status, 1, wrong.stderr);
    assert.equal(wrong.stdout, '');
    const problem = JSON.parse(wrong.stderr);
    assert.equal(problem.code, 'auth.token_invalid');
    assert.equal(problem.status, 401);
    assert.equal(wrong.stderr.includes('fspat_wrong_pat_0123456789'), false);

    // Argument forms with "=" also work.
    const eq = writeRequest(stack, 'cli-equals', 'cli content three');
    const r4 = await runCli(
      [`ingest`, `--config=${stack.configPath}`, `--request=${eq.file}`],
      { env: { FEEDSTOCK_PAT: TEST_PAT } },
    );
    assert.equal(r4.status, 0, r4.stderr);
    assert.equal(JSON.parse(r4.stdout).status, 'created');
  } finally {
    await stack.cleanup();
  }
});

test('CLI error exit codes: usage/config=2, request/API/network=1; secrets are never leaked', async () => {
  const stack = await startStack({ certs });
  try {
    const secretPat = 'fspat_secret_pat_for_error_paths_0123456789';
    const missingConfig = await runCli(['ingest', '--config', join(stack.baseDir, 'nope.json'), '--request', 'r.json'], {
      env: { FEEDSTOCK_PAT: secretPat },
    });
    assert.equal(missingConfig.status, 2);
    assert.match(missingConfig.stderr, /configuration file is missing or unreadable/);
    assert.equal(missingConfig.stderr.includes(secretPat), false);
    assert.equal(missingConfig.stderr.includes(TEST_CREDENTIAL), false);

    const badConfigPath = join(stack.baseDir, 'bad-config.json');
    writeFileSync(badConfigPath, `{"credential": "${TEST_CREDENTIAL}", "connector_id": 42}`);
    const badConfig = await runCli(['ingest', '--config', badConfigPath, '--request', 'r.json'], {
      env: { FEEDSTOCK_PAT: secretPat },
    });
    assert.equal(badConfig.status, 2);
    assert.match(badConfig.stderr, /invalid connector configuration/);
    assert.equal(badConfig.stderr.includes(TEST_CREDENTIAL), false);

    const missingRequestFile = await runCli(
      ['ingest', '--config', stack.configPath, '--request', join(stack.baseDir, 'missing-request.json')],
      { env: { FEEDSTOCK_PAT: secretPat } },
    );
    assert.equal(missingRequestFile.status, 1);
    assert.match(missingRequestFile.stderr, /request file is missing or unreadable/);
    assert.equal(missingRequestFile.stderr.includes(secretPat), false);

    // Invalid JSON request -> connector 422 problem on stderr, exit 1.
    const invalidRequestFile = join(stack.baseDir, 'invalid-request.json');
    writeFileSync(invalidRequestFile, '{not json');
    const invalidRequest = await runCli(['ingest', '--config', stack.configPath, '--request', invalidRequestFile], {
      env: { FEEDSTOCK_PAT: secretPat },
    });
    assert.equal(invalidRequest.status, 1);
    assert.equal(invalidRequest.stdout, '');
    const invalidProblem = JSON.parse(invalidRequest.stderr);
    assert.equal(invalidProblem.code, 'ingest.invalid_snapshot');
    assert.equal(invalidProblem.status, 422);
    assert.equal(invalidRequest.stderr.includes(secretPat), false);

    // Local hash mismatch -> 422 ingest.hash_mismatch, exit 1.
    const badHash = stack.snapshot({ name: 'cli-hash', tags: [] }, [
      { path: 'a.md', content: 'actual', summary: 'A', classification: 'L1', contentHash: sha256('declared') },
    ]);
    const badHashFile = join(stack.baseDir, 'bad-hash.json');
    writeFileSync(badHashFile, JSON.stringify(badHash.request));
    const hashMismatch = await runCli(['ingest', '--config', stack.configPath, '--request', badHashFile], {
      env: { FEEDSTOCK_PAT: secretPat },
    });
    assert.equal(hashMismatch.status, 1);
    assert.equal(JSON.parse(hashMismatch.stderr).code, 'ingest.hash_mismatch');
    assert.equal(hashMismatch.stderr.includes(secretPat), false);

    // Unreachable local API -> exit 1 with a network-level message, no secret.
    const closedPort = await getFreePort('127.0.0.1');
    const unreachableStack = await startStack({
      certs,
      configOverrides: { local_api_url: `https://127.0.0.1:${closedPort}` },
    });
    try {
      const req = writeRequest(unreachableStack, 'cli-unreachable', 'x');
      const unreachable = await runCli(
        ['ingest', '--config', unreachableStack.configPath, '--request', req.file],
        { env: { FEEDSTOCK_PAT: secretPat } },
      );
      assert.equal(unreachable.status, 1, unreachable.stderr);
      assert.equal(unreachable.stdout, '');
      assert.match(unreachable.stderr, /unable to reach the local connector API/);
      assert.equal(unreachable.stderr.includes(secretPat), false);
      assert.equal(unreachable.stderr.includes(unreachableStack.config.credential), false);
    } finally {
      await unreachableStack.cleanup();
    }
    // None of the rejected CLI calls reached the center.
    assert.equal(stack.center.ingestRequests().length, 0, 'invalid CLI requests never reached the center');
  } finally {
    await stack.cleanup();
  }
});

test('server entrypoint: starts via dist/server.js, serves CLI ingest and fetch, logs JSON lines and shuts down cleanly', async () => {
  const stack = await startStack({ certs, autoStart: false });
  let child: ReturnType<typeof spawn> | undefined;
  let stdout = '';
  let stderr = '';
  try {
    child = spawn(process.execPath, [SERVER_ENTRY, '--config', stack.configPath], {
      cwd: CONNECTOR_ROOT,
      env: cleanEnv(),
    });
    child.stdout!.on('data', (chunk: Buffer) => { stdout += chunk.toString('utf8'); });
    child.stderr!.on('data', (chunk: Buffer) => { stderr += chunk.toString('utf8'); });
    const exitPromise = new Promise<number | null>((resolvePromise) => child!.on('exit', (code) => resolvePromise(code)));

    await waitFor(() => stack.center.heartbeatRequests().length >= 1, 5000, 'server heartbeat');
    assert.match(stdout, /"msg":"connector listening"/);

    // Ingest through the packaged entrypoint's CLI path.
    const req = writeRequest(stack, 'server-project', 'served via server.js');
    const cli = await runCli(['ingest', '--config', stack.configPath, '--request', req.file], {
      env: { FEEDSTOCK_PAT: TEST_PAT },
    });
    assert.equal(cli.status, 0, cli.stderr);
    const result = JSON.parse(cli.stdout);
    assert.equal(result.status, 'created');

    // Fetch through the server process.
    const project = stack.center.projects.get('server-project')!;
    const file = project.current.get('a.md')!;
    const ticket = 'fst_server_ticket_0123456789abcdef0123456789';
    stack.center.registerTicket({
      ticket,
      file_id: file.file_id,
      project_name: 'server-project',
      path: 'a.md',
      content_hash: file.content_hash,
    });
    const fetched = await stack.fetch(file.file_id, ticket);
    assert.equal(fetched.status, 200, fetched.text);
    assert.equal(fetched.text, 'served via server.js');

    // Graceful SIGTERM: exit code 0 and a stopped log line.
    child.kill('SIGTERM');
    const code = await Promise.race([exitPromise, sleep(5000).then(() => 'timeout' as const)]);
    assert.equal(code, 0, `server exit code (stderr: ${stderr})`);
    child = undefined;

    const lines = stdout.trim().split('\n').filter((l) => l.length > 0);
    assert.ok(lines.length >= 3);
    const records = lines.map((line) => JSON.parse(line));
    const messages = records.map((r) => r.msg);
    assert.ok(messages.includes('connector listening'));
    assert.ok(messages.includes('connector stopped'));
    for (const record of records) {
      assert.equal(typeof record.time, 'string');
      assert.ok(['info', 'warn', 'error'].includes(record.level));
      assert.equal(typeof record.msg, 'string');
    }
    const requestLogs = records.filter((r) => r.msg === 'request completed');
    assert.ok(requestLogs.length >= 2, 'ingest and fetch produce request logs');
    for (const log of requestLogs) {
      assert.equal(typeof log.request_id, 'string');
      assert.equal(typeof log.method, 'string');
      assert.equal(typeof log.path, 'string');
      assert.equal(typeof log.status, 'number');
      assert.equal(typeof log.duration_ms, 'number');
    }
    assert.ok(requestLogs.some((r) => r.path === '/v1/projects/ingest' && r.status === 200));
    assert.ok(requestLogs.some((r) => r.path === '/v1/files/content' && r.status === 200));
    // Logs never contain credentials, PATs, tickets or file content.
    for (const secret of [TEST_PAT, TEST_CREDENTIAL, ticket, 'served via server.js']) {
      assert.equal(stdout.includes(secret), false, `server logs must not contain ${secret.slice(0, 8)}...`);
    }
    assert.equal(stderr, '');
  } finally {
    if (child) {
      child.kill('SIGKILL');
      await new Promise((resolvePromise) => child!.once('exit', () => resolvePromise(undefined)));
    }
    await stack.cleanup();
  }
});

test('ingest --direct runs the pipeline in the CLI process without the local API', async () => {
  const stack = await startStack({ certs, autoStart: false });
  try {
    const snap = stack.snapshot({ name: 'direct-cli', tags: [] }, [
      { path: 'a.md', content: 'direct-content', summary: 'A', classification: 'L1' },
    ]);
    const requestFile = join(stack.baseDir, 'direct-request.json');
    writeFileSync(requestFile, JSON.stringify(snap.request));
    const result = await runCli(
      ['ingest', '--config', stack.configPath, '--request', requestFile, '--direct'],
      { env: { FEEDSTOCK_PAT: TEST_PAT } },
    );
    assert.equal(result.status, 0, result.stderr);
    const out = JSON.parse(result.stdout);
    assert.equal(out.status, 'created');
    assert.equal(stack.center.ingestRequests().length, 1);
    assert.equal(
      existsSync(join(stack.storageDir, 'current', `${projectKey('direct-cli')}.json`)),
      true,
      'direct ingest must switch the current snapshot in shared storage',
    );
    assert.equal(
      existsSync(join(stack.storageDir, 'locks', projectKey('direct-cli'))),
      false,
      'direct ingest must release the cross-process project lock',
    );
  } finally {
    await stack.cleanup();
  }
});

test('ingest --direct shares the cross-process project lock with the serving local API', async () => {
  const stack = await startStack({ certs });
  try {
    stack.center.setIngestDelay(2500);
    const firstSnap = stack.snapshot({ name: 'direct-lock', tags: [] }, [
      { path: 'a.md', content: 'A1', summary: 'A1', classification: 'L1' },
    ]);
    const firstPromise = stack.ingest(firstSnap.request);
    await waitFor(() => stack.center.ingestRequests().length === 1, 4000, 'HTTP ingest to reach center');

    const secondSnap = stack.snapshot({ name: 'direct-lock', tags: [] }, [
      { path: 'a.md', content: 'A2', summary: 'A2', classification: 'L1' },
    ]);
    const requestFile = join(stack.baseDir, 'direct-lock-request.json');
    writeFileSync(requestFile, JSON.stringify(secondSnap.request));
    const conflict = await runCli(
      ['ingest', '--config', stack.configPath, '--request', requestFile, '--direct'],
      { env: { FEEDSTOCK_PAT: TEST_PAT } },
    );
    assert.equal(conflict.status, 1, conflict.stdout + conflict.stderr);
    const problem = JSON.parse(conflict.stderr.trim());
    assert.equal(problem.status, 409);
    assert.equal(problem.code, 'connector.conflict');
    assert.equal(stack.center.ingestRequests().length, 1, 'conflicting direct ingest must not reach the center');

    const firstResult = await firstPromise;
    assert.equal(firstResult.status, 200, firstResult.text);
    assert.equal(firstResult.json.status, 'created');

    // After the serving ingest releases the lock, a direct retry is accepted.
    const retry = await runCli(
      ['ingest', '--config', stack.configPath, '--request', requestFile, '--direct'],
      { env: { FEEDSTOCK_PAT: TEST_PAT } },
    );
    assert.equal(retry.status, 0, retry.stderr);
    assert.equal(JSON.parse(retry.stdout).status, 'updated');
  } finally {
    await stack.cleanup();
  }
});

test('server entrypoint: --help/--version and invalid arguments', () => {
  const runServer = (args: string[]) => {
    const res = spawnSync(process.execPath, [SERVER_ENTRY, ...args], {
      cwd: CONNECTOR_ROOT,
      env: cleanEnv(),
      encoding: 'utf8',
      timeout: 10_000,
    });
    if (res.error) throw res.error;
    return { status: res.status, stdout: res.stdout ?? '', stderr: res.stderr ?? '' };
  };
  const help = runServer(['--help']);
  assert.equal(help.status, 0);
  assert.match(help.stdout, /serve --config <path>/);
  assert.match(help.stdout, /node dist\/server.js --config <path>/);

  const version = runServer(['--version']);
  assert.equal(version.status, 0);
  assert.equal(version.stdout.trim(), `feedstock-connector ${PACKAGE_VERSION}`);

  const noArgs = runServer([]);
  assert.equal(noArgs.status, 2);
  assert.match(noArgs.stderr, /--config <path> is required/);

  const unknown = runServer(['--bogus']);
  assert.equal(unknown.status, 2);
  assert.match(unknown.stderr, /unknown argument/);

  const missing = runServer(['--config', join(certDir, 'missing.json')]);
  assert.equal(missing.status, 2);
  assert.match(missing.stderr, /configuration file is missing or unreadable/);
});

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import https from 'node:https';
import type { IncomingMessage, ServerResponse } from 'node:http';
import {
  chmodSync,
  existsSync,
  lstatSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { dirname, join } from 'node:path';
import { CONNECTOR_ROOT, makeTempDir, removeDir } from './helpers/tmp';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { sha256, startStack, TEST_CONNECTOR_ID, TEST_CREDENTIAL, TEST_PAT, type Stack } from './helpers/stack';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('certs-download-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

const CLI_ENTRY = join(CONNECTOR_ROOT, 'dist', 'cli.js');
const TICKET = 'ticket_download_test_0123456789abcdef0123456789abcdef';

interface CliRun {
  status: number | null;
  stdout: string;
  stderr: string;
}

function cleanEnv(): NodeJS.ProcessEnv {
  const env: NodeJS.ProcessEnv = { ...process.env };
  // Download must read the PAT from <data>/secrets/pat.txt, never from the environment.
  delete env.FEEDSTOCK_PAT;
  delete env.FEEDSTOCK_PAT_FILE;
  return env;
}

function runDownload(
  args: string[],
  options: { cwd?: string; timeoutMs?: number } = {},
): Promise<CliRun> {
  return new Promise<CliRun>((resolvePromise, reject) => {
    const child = spawn(process.execPath, [CLI_ENTRY, 'download', ...args], {
      cwd: options.cwd ?? CONNECTOR_ROOT,
      env: cleanEnv(),
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (chunk: Buffer) => { stdout += chunk.toString('utf8'); });
    child.stderr.on('data', (chunk: Buffer) => { stderr += chunk.toString('utf8'); });
    const timer = setTimeout(() => {
      child.kill('SIGKILL');
      reject(new Error(`download CLI timed out: ${args.join(' ')}`));
    }, options.timeoutMs ?? 30_000);
    child.on('error', (err) => {
      clearTimeout(timer);
      reject(err);
    });
    child.on('close', (code) => {
      clearTimeout(timer);
      resolvePromise({ status: code, stdout, stderr });
    });
  });
}

interface FixtureOptions {
  content?: string | Buffer;
  filePath?: string;
  projectName?: string;
  /** Override file_hash in the fetch-ticket response (to test hash mismatch). */
  ticketFileHash?: string;
  /** Override connector_url in the fetch-ticket response (e.g. a fake connector server). */
  ticketConnectorUrl?: string;
  /** Whether to register the ticket for redemption by the connector (default true). */
  registerTicket?: boolean;
  /** Customise routes after the default download routes are installed. */
  configure?: (ctx: FixtureContext) => void;
  /** Override storage_dir (default `<data>/storage`); the PAT stays at `<data>/secrets/pat.txt`. */
  storageDir?: string;
}

interface FixtureContext {
  stack: Stack;
  projectId: string;
  fileId: string;
  filePath: string;
  projectName: string;
  content: Buffer;
  hash: string;
  ticket: string;
  workDir: string;
}

interface Fixture extends FixtureContext {
  cleanup: () => Promise<void>;
}

let projectSeq = 0;

async function setupFixture(options: FixtureOptions = {}): Promise<Fixture> {
  const stack = await startStack({
    certs,
    ...(options.storageDir !== undefined ? { storageDir: options.storageDir } : {}),
  });
  const workDir = makeTempDir('download-work-');
  try {
    projectSeq += 1;
    const projectName = options.projectName ?? `download-project-${projectSeq}`;
    const filePath = options.filePath ?? 'reports/2026/annual-report.md';
    const content = Buffer.isBuffer(options.content) ? options.content : Buffer.from(options.content ?? 'download content\n', 'utf8');
    const hash = sha256(content);
    const snap = stack.snapshot({ name: projectName, tags: [] }, [
      { path: filePath, content, summary: '下载测试文件', classification: 'L1' },
    ]);
    const ingest = await stack.ingest(snap.request);
    assert.equal(ingest.status, 200, ingest.text);
    const projectId = ingest.json.project_id as string;
    const project = stack.center.projects.get(projectName);
    assert.ok(project, 'fake center project must exist after ingest');
    const fileId = project.current.get(filePath)?.file_id;
    assert.ok(fileId, 'fake center file_id must exist after ingest');

    const fetchTicket = (): Record<string, unknown> => ({
      schema_version: '1',
      ticket: TICKET,
      connector_url: options.ticketConnectorUrl ?? `${stack.baseUrl}/v1/files/content`,
      expires_at: '2099-01-01T00:00:00Z',
      file_id: fileId,
      file_hash: options.ticketFileHash ?? hash,
    });

    stack.center.setRoute('/api/v1/projects/detail', (exchange) => {
      exchange.sendJson(
        200,
        {
          project_id: projectId,
          connector_id: TEST_CONNECTOR_ID,
          project_name: projectName,
          project_summary: '下载测试项目',
          tags: [],
          project_max_classification: 'L1',
          owner: { user_id: '1f2e3d4c-5b6a-4798-8a9b-0c1d2e3f4a5b', display_name: '数据所有者' },
          discoverability: 'public',
          updated_at: '2026-12-18T08:30:00Z',
          connector_online: true,
          files: [
            {
              file_id: fileId,
              path: filePath,
              summary: '下载测试文件',
              content_hash: hash,
              classification: 'L1',
              discoverability: 'public',
              access_status: 'direct',
              updated_at: '2026-12-18T08:30:00Z',
            },
          ],
        },
        { 'X-Request-Id': exchange.record.headers['x-request-id'] as string },
      );
    });
    stack.center.setRoute('/api/v1/files/fetch-ticket', (exchange) => {
      // Every issuance is a fresh one-time ticket, so repeated downloads in one test each work.
      if (options.registerTicket !== false) {
        stack.center.registerTicket({
          ticket: TICKET,
          file_id: fileId,
          project_name: projectName,
          path: filePath,
          content_hash: hash,
          project_id: projectId,
        });
      }
      exchange.sendJson(200, fetchTicket(), { 'X-Request-Id': exchange.record.headers['x-request-id'] as string });
    });

    const ctx: FixtureContext = { stack, projectId, fileId, filePath, projectName, content, hash, ticket: TICKET, workDir };
    if (options.configure) options.configure(ctx);
    return {
      ...ctx,
      cleanup: async () => {
        await stack.cleanup();
        removeDir(workDir);
      },
    };
  } catch (err) {
    await stack.cleanup();
    removeDir(workDir);
    throw err;
  }
}

function extraTempEntries(dir: string): string[] {
  return readdirSync(dir).filter((name) => name.startsWith('.feedstock-download-'));
}

function downloadArgs(f: FixtureContext, out: string, extra: string[] = []): string[] {
  return [
    '--config', f.stack.configPath,
    '--project-id', f.projectId,
    '--file-id', f.fileId,
    '--out', out,
    ...extra,
  ];
}

test('download --json: fetches through the center ticket, verifies hash and writes the target atomically', async () => {
  const f = await setupFixture();
  try {
    const target = join(f.workDir, 'annual-report.md');
    const res = await runDownload(downloadArgs(f, target, ['--json']));
    assert.equal(res.status, 0, res.stderr);
    assert.equal(res.stderr, '');
    const result = JSON.parse(res.stdout);
    assert.deepEqual(Object.keys(result).sort(), ['bytes', 'content_hash', 'file_id', 'path', 'project_id', 'sha256']);
    assert.equal(result.file_id, f.fileId);
    assert.equal(result.project_id, f.projectId);
    assert.equal(result.path, target);
    assert.equal(result.bytes, f.content.length);
    assert.equal(result.sha256, f.hash);
    assert.equal(result.content_hash, f.hash);
    assert.deepEqual(readFileSync(target), f.content);
    assert.equal(statSync(target).mode & 0o777, 0o600, 'target file mode must be 0600');
    assert.deepEqual(extraTempEntries(f.workDir), [], 'no temporary files may remain');
    assert.equal(res.stdout.includes(TEST_PAT), false, 'PAT must not be printed');
    assert.equal(res.stderr.includes(TEST_PAT), false);
    assert.equal(res.stdout.includes(TEST_CREDENTIAL), false, 'connector credential must not be printed');
    assert.equal(res.stdout.includes(TICKET), false, 'ticket must not be printed');
    assert.equal(res.stderr.includes(TICKET), false);

    // Center requests carry the connector PAT and a request id; no ticket is sent to the center.
    const detailReq = f.stack.center.requestsFor('/api/v1/projects/detail');
    const ticketReq = f.stack.center.requestsFor('/api/v1/files/fetch-ticket');
    assert.equal(detailReq.length, 1);
    assert.equal(ticketReq.length, 1);
    assert.equal(detailReq[0].headers.authorization, `Bearer ${TEST_PAT}`);
    assert.equal(ticketReq[0].headers.authorization, `Bearer ${TEST_PAT}`);
    assert.match(String(ticketReq[0].path), /file_id=/);
    assert.equal(detailReq[0].bodyText.includes(TICKET), false);
    assert.equal(ticketReq[0].bodyText.includes(TICKET), false);
    // The connector redeemed the one-time ticket exactly once (the ticket only travels from the
    // connector to the center's redemption endpoint, never from the CLI to the center).
    assert.equal(f.stack.center.redeemRequests().length, 1);
    const redeem = f.stack.center.redeemRequests()[0];
    assert.equal(redeem.json.ticket, TICKET);
    assert.equal(redeem.json.file_id, f.fileId);
  } finally {
    await f.cleanup();
  }
});

test('download human output: Chinese summary on stdout, target written, no secrets', async () => {
  const f = await setupFixture();
  try {
    const target = join(f.workDir, 'human.md');
    const res = await runDownload(downloadArgs(f, target));
    assert.equal(res.status, 0, res.stderr);
    assert.equal(res.stderr, '');
    assert.match(res.stdout, /已下载/);
    assert.match(res.stdout, /annual-report|human\.md/);
    assert.equal(res.stdout.includes(target), true);
    assert.equal(res.stdout.includes(String(f.content.length)), true);
    assert.equal(res.stdout.includes(f.hash), true);
    assert.deepEqual(readFileSync(target), f.content);
    assert.equal(res.stdout.includes(TEST_PAT), false);
    assert.equal(res.stderr.includes(TEST_PAT), false);
    assert.equal(res.stdout.includes(TICKET), false);
  } finally {
    await f.cleanup();
  }
});

test('download relative --out: resolves against cwd and creates missing parent directories', async () => {
  const f = await setupFixture();
  try {
    const res = await runDownload(downloadArgs(f, 'nested/dir/out.bin', ['--json']), { cwd: f.workDir });
    assert.equal(res.status, 0, res.stderr);
    const result = JSON.parse(res.stdout);
    const expected = join(f.workDir, 'nested', 'dir', 'out.bin');
    assert.equal(result.path, expected);
    assert.deepEqual(readFileSync(expected), f.content);
    assert.equal(statSync(expected).mode & 0o777, 0o600);
  } finally {
    await f.cleanup();
  }
});

test('download --help and argument errors: usage errors exit 2, stdout stays empty', async () => {
  const f = await setupFixture();
  try {
    const help = await runDownload(['--help']);
    assert.equal(help.status, 0);
    assert.match(help.stdout, /download --project-id <uuid> --file-id <uuid> --out/);
    assert.match(help.stdout, /--force/);
    assert.match(help.stdout, /--json/);
    assert.equal(help.stderr, '');

    const noArgs = await runDownload([]);
    assert.equal(noArgs.status, 2);
    assert.equal(noArgs.stdout, '');
    assert.match(noArgs.stderr, /--config/);

    const missingProject = await runDownload(['--config', f.stack.configPath, '--file-id', f.fileId, '--out', join(f.workDir, 'x')]);
    assert.equal(missingProject.status, 2);
    assert.match(missingProject.stderr, /--project-id/);

    const unknown = await runDownload([...downloadArgs(f, join(f.workDir, 'x')), '--bogus']);
    assert.equal(unknown.status, 2);
    assert.equal(unknown.stdout, '');
    assert.match(unknown.stderr, /未知参数/);
    assert.equal(unknown.stderr.includes(TEST_PAT), false);

    const badUuid = await runDownload([
      '--config', f.stack.configPath,
      '--project-id', 'not-a-uuid',
      '--file-id', f.fileId,
      '--out', join(f.workDir, 'x'),
    ]);
    assert.equal(badUuid.status, 2);
    assert.match(badUuid.stderr, /UUID/);

    const trailingSlash = await runDownload(downloadArgs(f, `${join(f.workDir, 'dir')}/`));
    assert.equal(trailingSlash.status, 2);
    assert.match(trailingSlash.stderr, /--out/);

    const missingConfig = await runDownload([
      '--config', join(f.workDir, 'missing-connector.json'),
      '--project-id', f.projectId,
      '--file-id', f.fileId,
      '--out', join(f.workDir, 'x'),
    ]);
    assert.equal(missingConfig.status, 2);
    assert.equal(missingConfig.stdout, '');
    assert.match(missingConfig.stderr, /无法加载连接器配置/);
    assert.match(missingConfig.stderr, /feedstock-connector setup/);
    assert.equal(f.stack.center.requestsFor('/api/v1/projects/detail').length, 0);
  } finally {
    await f.cleanup();
  }
});

test('download target rules: existing target needs --force, target directory fails, symlinks are not followed', async () => {
  const f = await setupFixture({ content: 'new content\n' });
  try {
    // Existing regular file without --force: fail fast (no center call), old content preserved.
    const existing = join(f.workDir, 'existing.md');
    writeFileSync(existing, 'old content\n');
    const noForce = await runDownload(downloadArgs(f, existing));
    assert.equal(noForce.status, 1, noForce.stderr);
    assert.equal(noForce.stdout, '');
    assert.match(noForce.stderr, /目标文件已存在/);
    assert.match(noForce.stderr, /--force/);
    assert.equal(readFileSync(existing, 'utf8'), 'old content\n');
    assert.deepEqual(extraTempEntries(f.workDir), []);
    assert.equal(f.stack.center.requestsFor('/api/v1/projects/detail').length, 0, 'target precondition must fail before network calls');

    // --force replaces the regular file in place.
    const forced = await runDownload(downloadArgs(f, existing, ['--force', '--json']));
    assert.equal(forced.status, 0, forced.stderr);
    assert.equal(JSON.parse(forced.stdout).path, existing);
    assert.equal(readFileSync(existing, 'utf8'), 'new content\n');
    assert.equal(statSync(existing).mode & 0o777, 0o600);
    assert.deepEqual(extraTempEntries(f.workDir), []);

    // A target that is a directory always fails, even with --force.
    const dirTarget = join(f.workDir, 'a-directory');
    mkdirSync(dirTarget);
    for (const extra of [[], ['--force']]) {
      const res = await runDownload(downloadArgs(f, dirTarget, extra));
      assert.equal(res.status, 1, res.stderr);
      assert.equal(res.stdout, '');
      assert.match(res.stderr, /目标路径是目录/);
      assert.equal(existsSync(dirTarget), true);
    }

    // Symlink target: without --force fail; with --force replace the link itself, never the real file.
    const realFile = join(f.workDir, 'real.txt');
    writeFileSync(realFile, 'real content must survive\n');
    const link = join(f.workDir, 'link.txt');
    symlinkSync(realFile, link);
    const linkNoForce = await runDownload(downloadArgs(f, link));
    assert.equal(linkNoForce.status, 1, linkNoForce.stderr);
    assert.match(linkNoForce.stderr, /目标文件已存在/);
    assert.equal(lstatSync(link).isSymbolicLink(), true);
    assert.equal(readFileSync(realFile, 'utf8'), 'real content must survive\n');

    const linkForced = await runDownload(downloadArgs(f, link, ['--force', '--json']));
    assert.equal(linkForced.status, 0, linkForced.stderr);
    assert.equal(lstatSync(link).isSymbolicLink(), false, '--force must replace the symlink itself');
    assert.equal(readFileSync(link, 'utf8'), 'new content\n');
    assert.equal(readFileSync(realFile, 'utf8'), 'real content must survive\n');
    assert.equal(JSON.parse(linkForced.stdout).path, link);
  } finally {
    await f.cleanup();
  }
});

test('download local error codes: non-regular target, unreadable target path and write failure', async () => {
  const f = await setupFixture({ content: 'local errors\n' });
  try {
    // A FIFO is not a regular file or symlink: download.target_not_regular (no center call).
    const fifo = join(f.workDir, 'a-fifo');
    const made = spawnSync('mkfifo', [fifo]);
    if (made.status === 0) {
      const res = await runDownload(downloadArgs(f, fifo));
      assert.equal(res.status, 1, res.stderr);
      assert.match(res.stderr, /download\.target_not_regular/);
      assert.equal(f.stack.center.requestsFor('/api/v1/projects/detail').length, 0);
    }

    if (typeof process.getuid === 'function' && process.getuid() !== 0) {
      // An unreadable target parent cannot be inspected: download.write_failed (no center call).
      const locked = join(f.workDir, 'locked');
      mkdirSync(locked);
      chmodSync(locked, 0o000);
      const unreadable = await runDownload(downloadArgs(f, join(locked, 'file.md')));
      chmodSync(locked, 0o700);
      assert.equal(unreadable.status, 1, unreadable.stderr);
      assert.equal(unreadable.stdout, '');
      assert.match(unreadable.stderr, /download\.write_failed/);
      assert.equal(unreadable.stderr.includes(TEST_PAT), false);
      assert.equal(f.stack.center.requestsFor('/api/v1/projects/detail').length, 0);

      // A read-only target directory passes preconditions but fails when creating the temp file.
      const readOnly = join(f.workDir, 'read-only');
      mkdirSync(readOnly);
      chmodSync(readOnly, 0o555);
      const writeFail = await runDownload(downloadArgs(f, join(readOnly, 'file.md')));
      chmodSync(readOnly, 0o700);
      assert.equal(writeFail.status, 1, writeFail.stderr);
      assert.equal(writeFail.stdout, '');
      assert.match(writeFail.stderr, /mcp\.download_write_failed/);
      assert.equal(existsSync(join(readOnly, 'file.md')), false);
      assert.equal(writeFail.stderr.includes(TEST_PAT), false);
      assert.equal(writeFail.stderr.includes(TICKET), false);
    }
  } finally {
    await f.cleanup();
  }
});

test('download hash mismatch: fails without touching an existing target and cleans up temporary files', async () => {
  const f = await setupFixture({ ticketFileHash: sha256('a different file hash') });
  try {
    const target = join(f.workDir, 'keep-me.bin');
    writeFileSync(target, 'old target bytes\n');
    const res = await runDownload(downloadArgs(f, target, ['--force']));
    assert.equal(res.status, 1, res.stderr);
    assert.equal(res.stdout, '');
    assert.match(res.stderr, /mcp\.download_hash_mismatch/);
    assert.match(res.stderr, /校验失败/);
    assert.equal(readFileSync(target, 'utf8'), 'old target bytes\n', 'old target must be preserved on failure');
    assert.deepEqual(extraTempEntries(f.workDir), [], 'temporary file must be removed on failure');

    // No target existed yet: still no partial target is left behind.
    const fresh = join(f.workDir, 'never-created.bin');
    const res2 = await runDownload(downloadArgs(f, fresh));
    assert.equal(res2.status, 1, res2.stderr);
    assert.equal(existsSync(fresh), false);
    assert.deepEqual(extraTempEntries(f.workDir), []);
    assert.equal(res.stderr.includes(TEST_PAT), false);
    assert.equal(res.stderr.includes(TICKET), false);
  } finally {
    await f.cleanup();
  }
});

test('download center errors: problem codes/messages are mapped with Chinese next steps', async () => {
  const f = await setupFixture();
  try {
    f.stack.center.setRoute('/api/v1/projects/detail', (exchange) => {
      exchange.sendProblem(403, 'access.denied', { detail: '当前账户无权访问该项目' });
    });
    const target = join(f.workDir, 'denied.bin');
    const denied = await runDownload(downloadArgs(f, target));
    assert.equal(denied.status, 1, denied.stderr);
    assert.equal(denied.stdout, '');
    assert.match(denied.stderr, /access\.denied/);
    assert.match(denied.stderr, /当前账户无权访问该项目/);
    assert.match(denied.stderr, /请求 ID/);
    assert.match(denied.stderr, /下一步：/);
    assert.equal(existsSync(target), false);
    assert.equal(denied.stderr.includes(TEST_PAT), false);
    assert.equal(denied.stderr.includes('Bearer'), false);

    // A connector.offline ticket refusal points at `feedstock-connector start`.
    f.stack.center.setRoute('/api/v1/projects/detail', (exchange) => {
      exchange.sendJson(200, {
        project_id: f.projectId,
        connector_id: TEST_CONNECTOR_ID,
        project_name: f.projectName,
        project_summary: '下载测试项目',
        tags: [],
        project_max_classification: 'L1',
        owner: { user_id: '1f2e3d4c-5b6a-4798-8a9b-0c1d2e3f4a5b', display_name: '数据所有者' },
        discoverability: 'public',
        updated_at: '2026-12-18T08:30:00Z',
        connector_online: false,
        files: [{ file_id: f.fileId, path: f.filePath, summary: 'S', content_hash: f.hash, classification: 'L1', discoverability: 'public', access_status: 'direct', updated_at: '2026-12-18T08:30:00Z' }],
      });
    });
    f.stack.center.setRoute('/api/v1/files/fetch-ticket', (exchange) => {
      exchange.sendProblem(409, 'connector.offline', { detail: '连接器当前不在线' });
    });
    const offline = await runDownload(downloadArgs(f, target));
    assert.equal(offline.status, 1, offline.stderr);
    assert.match(offline.stderr, /connector\.offline/);
    assert.match(offline.stderr, /feedstock-connector start/);
    assert.equal(existsSync(target), false);

    // Malformed ticket response -> mcp.center_invalid_response, no connector request.
    f.stack.center.setRoute('/api/v1/files/fetch-ticket', (exchange) => {
      exchange.sendJson(200, { schema_version: '1', ticket: 'short', connector_url: 'http://insecure.example/fetch' });
    });
    const badTicket = await runDownload(downloadArgs(f, target));
    assert.equal(badTicket.status, 1, badTicket.stderr);
    assert.match(badTicket.stderr, /mcp\.center_invalid_response/);
    assert.equal(existsSync(target), false);
    assert.equal(badTicket.stderr.includes('insecure.example'), false, 'error messages must not leak connector URLs');
  } finally {
    await f.cleanup();
  }
});

test('download rejects a file that is not part of the requested project before requesting a ticket', async () => {
  const f = await setupFixture();
  try {
    f.stack.center.setRoute('/api/v1/projects/detail', (exchange) => {
      exchange.sendJson(200, {
        project_id: f.projectId,
        connector_id: TEST_CONNECTOR_ID,
        project_name: f.projectName,
        project_summary: '下载测试项目',
        tags: [],
        project_max_classification: 'L1',
        owner: { user_id: '1f2e3d4c-5b6a-4798-8a9b-0c1d2e3f4a5b', display_name: '数据所有者' },
        discoverability: 'public',
        updated_at: '2026-12-18T08:30:00Z',
        connector_online: true,
        files: [],
      });
    });
    const target = join(f.workDir, 'not-in-project.bin');
    const res = await runDownload(downloadArgs(f, target));
    assert.equal(res.status, 1, res.stderr);
    assert.match(res.stderr, /resource\.not_found/);
    assert.equal(f.stack.center.requestsFor('/api/v1/files/fetch-ticket').length, 0);
    assert.equal(existsSync(target), false);
  } finally {
    await f.cleanup();
  }
});

test('download connector not running: clear error with feedstock-connector start next step, no partial target', async () => {
  const f = await setupFixture();
  try {
    await f.stack.stopConnector();
    const target = join(f.workDir, 'connector-down.bin');
    const res = await runDownload(downloadArgs(f, target));
    assert.equal(res.status, 1, res.stderr);
    assert.equal(res.stdout, '');
    assert.match(res.stderr, /mcp\.connector_unreachable/);
    assert.match(res.stderr, /feedstock-connector start/);
    assert.match(res.stderr, /下一步：/);
    assert.equal(existsSync(target), false);
    assert.deepEqual(extraTempEntries(f.workDir), []);
    assert.equal(res.stderr.includes(TEST_PAT), false);
    assert.equal(res.stderr.includes(TICKET), false);
  } finally {
    await f.cleanup();
  }
});

test('download PAT/config errors: missing, empty or invalid PAT exits 2 with setup guidance and no network call', async () => {
  const f = await setupFixture();
  try {
    const target = join(f.workDir, 'pat.bin');

    f.stack.removePat();
    const missing = await runDownload(downloadArgs(f, target));
    assert.equal(missing.status, 2, missing.stderr);
    assert.equal(missing.stdout, '');
    assert.match(missing.stderr, /PAT/);
    assert.match(missing.stderr, /feedstock-connector setup/);
    assert.equal(f.stack.center.requestsFor('/api/v1/projects/detail').length, 0, 'PAT errors must fail before network calls');

    writeFileSync(f.stack.patFile, '\n');
    const empty = await runDownload(downloadArgs(f, target));
    assert.equal(empty.status, 2, empty.stderr);
    assert.match(empty.stderr, /PAT 文件内容为空/);
    assert.equal(f.stack.center.requestsFor('/api/v1/projects/detail').length, 0);

    writeFileSync(f.stack.patFile, 'fspat_has whitespace\n');
    const invalid = await runDownload(downloadArgs(f, target));
    assert.equal(invalid.status, 2, invalid.stderr);
    assert.match(invalid.stderr, /PAT 文件内容无效/);
    assert.equal(invalid.stderr.includes('fspat_has whitespace'), false);
    assert.equal(f.stack.center.requestsFor('/api/v1/projects/detail').length, 0);

    // Restore a valid PAT: the runtime must read it from the data dir, not from env.
    f.stack.writePat(TEST_PAT);
    const ok = await runDownload(downloadArgs(f, target, ['--json']));
    assert.equal(ok.status, 0, ok.stderr);
    assert.equal(JSON.parse(ok.stdout).path, target);
  } finally {
    await f.cleanup();
  }
});


test('download reads the PAT from the connector.json directory even when storage_dir is configured elsewhere', async () => {
  const externalRoot = makeTempDir('download-external-storage-');
  const externalStorage = join(externalRoot, 'nested', 'storage');
  // The previous storage_dir-parent derivation would have looked here; this decoy must be ignored.
  const decoyPat = join(externalRoot, 'nested', 'secrets', 'pat.txt');
  let f: Fixture | undefined;
  try {
    mkdirSync(dirname(decoyPat), { recursive: true });
    writeFileSync(decoyPat, 'fspat_decoy_pat_must_not_be_used\n', { mode: 0o600 });
    f = await setupFixture({ storageDir: externalStorage });
    assert.equal(f.stack.config.storage_dir, externalStorage);

    const target = join(f.workDir, 'custom-storage.md');
    const res = await runDownload(downloadArgs(f, target, ['--json']));
    assert.equal(res.status, 0, res.stderr);
    assert.equal(JSON.parse(res.stdout).path, target);
    assert.equal(f.stack.center.requestsFor('/api/v1/projects/detail')[0].headers.authorization, `Bearer ${TEST_PAT}`);

    // With the real data-directory PAT removed, the decoy must not make download work.
    const before = f.stack.center.requestsFor('/api/v1/projects/detail').length;
    f.stack.removePat();
    const missing = await runDownload(downloadArgs(f, join(f.workDir, 'no-pat.md')));
    assert.equal(missing.status, 2, missing.stderr);
    assert.match(missing.stderr, /PAT/);
    assert.equal(missing.stderr.includes(decoyPat), false, 'PAT error must not leak the decoy path');
    assert.equal(f.stack.center.requestsFor('/api/v1/projects/detail').length, before, 'missing PAT must not touch the center');
  } finally {
    if (f !== undefined) await f.cleanup();
    removeDir(externalRoot);
  }
});

test('download follows a PAT symlink to a readable regular file and rejects dangling links, directories, unreadable files and internal whitespace', async () => {
  const f = await setupFixture();
  try {
    const realPat = join(f.stack.dataDir, 'secrets', 'real-pat.txt');
    const target = join(f.workDir, 'symlink-pat.md');
    writeFileSync(realPat, `${TEST_PAT}\n`, { mode: 0o600 });
    rmSync(f.stack.patFile, { force: true });
    symlinkSync('real-pat.txt', f.stack.patFile);
    const ok = await runDownload(downloadArgs(f, target, ['--json']));
    assert.equal(ok.status, 0, ok.stderr);
    assert.equal(JSON.parse(ok.stdout).path, target);

    // Dangling symlink -> missing PAT (exit 2, no network).
    rmSync(f.stack.patFile, { force: true });
    symlinkSync('missing-pat.txt', f.stack.patFile);
    const requestsBefore = f.stack.center.requestsFor('/api/v1/projects/detail').length;
    const dangling = await runDownload(downloadArgs(f, join(f.workDir, 'dangling.md')));
    assert.equal(dangling.status, 2, dangling.stderr);
    assert.match(dangling.stderr, /PAT/);
    assert.equal(f.stack.center.requestsFor('/api/v1/projects/detail').length, requestsBefore);

    // Symlink to a directory is not a PAT file.
    const dirTarget = join(f.stack.dataDir, 'secrets', 'pat-dir');
    mkdirSync(dirTarget);
    rmSync(f.stack.patFile, { force: true });
    symlinkSync('pat-dir', f.stack.patFile);
    const dirRes = await runDownload(downloadArgs(f, join(f.workDir, 'dir.md')));
    assert.equal(dirRes.status, 2, dirRes.stderr);
    assert.match(dirRes.stderr, /PAT/);
    rmSync(f.stack.patFile, { force: true });
    rmSync(dirTarget, { recursive: true, force: true });

    // Internal whitespace is invalid.
    writeFileSync(f.stack.patFile, 'fspat_has internal space\n');
    const spaced = await runDownload(downloadArgs(f, join(f.workDir, 'spaced.md')));
    assert.equal(spaced.status, 2, spaced.stderr);
    assert.match(spaced.stderr, /PAT 文件内容无效/);
    assert.equal(spaced.stderr.includes('fspat_has internal space'), false);

    // A real file with no read permission is unavailable (skip when running as root).
    if (typeof process.getuid === 'function' && process.getuid() !== 0) {
      writeFileSync(f.stack.patFile, `${TEST_PAT}\n`, { mode: 0o600 });
      chmodSync(f.stack.patFile, 0o000);
      const unreadable = await runDownload(downloadArgs(f, join(f.workDir, 'unreadable.md')));
      assert.equal(unreadable.status, 2, unreadable.stderr);
      assert.match(unreadable.stderr, /PAT/);
      chmodSync(f.stack.patFile, 0o600);
    }
  } finally {
    await f.cleanup();
  }
});

interface FakeConnector {
  url: string;
  close: () => Promise<void>;
}

function startFakeConnector(handler: (req: IncomingMessage, res: ServerResponse) => void): Promise<FakeConnector> {
  const server = https.createServer(
    { cert: readFileSync(certs.connectorCert), key: readFileSync(certs.connectorKey) },
    handler,
  );
  server.on('clientError', () => undefined);
  return new Promise<FakeConnector>((resolvePromise, reject) => {
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => {
      server.removeListener('error', reject);
      const address = server.address();
      const port = address && typeof address === 'object' ? address.port : 0;
      resolvePromise({
        url: `https://127.0.0.1:${port}/v1/files/content`,
        close: async () => {
          server.closeAllConnections?.();
          await new Promise<void>((done) => server.close(() => done()));
        },
      });
    });
  });
}

test('download connector response checks: content type, header hash, streamed SHA-256, truncation and size limit', async () => {
  const cases: Array<{
    name: string;
    ticketFileHash?: string;
    handler: (req: IncomingMessage, res: ServerResponse) => void;
    expectCode: string;
  }> = [
    {
      name: 'unexpected content type',
      handler: (_req, res) => {
        res.writeHead(200, { 'Content-Type': 'text/plain', 'Content-Length': '5' });
        res.end('hello');
      },
      expectCode: 'mcp.connector_invalid_response',
    },
    {
      name: 'wrong X-Feedstock-Content-Hash header',
      handler: (_req, res) => {
        const body = Buffer.from('content');
        res.writeHead(200, {
          'Content-Type': 'application/octet-stream',
          'Content-Length': String(body.length),
          'X-Feedstock-Content-Hash': sha256('some other content'),
        });
        res.end(body);
      },
      expectCode: 'mcp.download_hash_mismatch',
    },
    {
      name: 'streamed body SHA-256 mismatch (header matches ticket, body differs)',
      ticketFileHash: sha256('expected content'),
      handler: (_req, res) => {
        const body = Buffer.from('tampered content');
        res.writeHead(200, {
          'Content-Type': 'application/octet-stream',
          'Content-Length': String(body.length),
          'X-Feedstock-Content-Hash': sha256('expected content'),
        });
        res.end(body);
      },
      expectCode: 'mcp.download_hash_mismatch',
    },
    {
      name: 'truncated body (Content-Length mismatch)',
      handler: (_req, res) => {
        res.writeHead(200, {
          'Content-Type': 'application/octet-stream',
          'Content-Length': '100',
          'X-Feedstock-Content-Hash': sha256('download content\n'),
        });
        res.write(Buffer.from('short'));
        setTimeout(() => res.destroy(), 30);
      },
      expectCode: 'mcp.download_incomplete',
    },
    {
      name: 'declared size above the download limit',
      handler: (_req, res) => {
        res.writeHead(200, {
          'Content-Type': 'application/octet-stream',
          'Content-Length': String(1024 * 1024 * 1024 + 1),
        });
        res.end();
      },
      expectCode: 'mcp.download_too_large',
    },
  ];

  for (const c of cases) {
    const server = await startFakeConnector(c.handler);
    const f = await setupFixture({
      ticketConnectorUrl: server.url,
      registerTicket: false,
      ...(c.ticketFileHash !== undefined ? { ticketFileHash: c.ticketFileHash } : {}),
    });
    try {
      const target = join(f.workDir, 'checked.bin');
      writeFileSync(target, 'old target must survive\n');
      const res = await runDownload(downloadArgs(f, target, ['--force']));
      assert.equal(res.status, 1, `${c.name}: ${res.stderr}`);
      assert.equal(res.stdout, '', c.name);
      assert.match(res.stderr, new RegExp(c.expectCode), `${c.name}: ${res.stderr}`);
      assert.match(res.stderr, /下一步：/);
      assert.equal(readFileSync(target, 'utf8'), 'old target must survive\n', `${c.name}: old target preserved`);
      assert.deepEqual(extraTempEntries(f.workDir), [], `${c.name}: temp cleanup`);
      assert.equal(res.stderr.includes(TEST_PAT), false, `${c.name}: no PAT`);
      assert.equal(res.stderr.includes(TICKET), false, `${c.name}: no ticket`);
      // Never leak the ticket in output or on disk.
      assert.equal(existsSync(join(f.workDir, '.feedstock-download-ticket')), false);
    } finally {
      await f.cleanup();
      await server.close();
    }
  }
});

// End-to-end verification of the packaged connector tar.gz:
//   - extract the tar.gz
//   - run the bundled wrapper: --help / --version / ingest --help
//   - start `serve` with the bundled Node runtime against a local fake HTTPS center
//   - ingest a project with the bundled CLI (env PAT), verify created/unchanged
//   - redeem a ticket via the fake center and fetch the file over HTTPS
//   - gracefully stop the server and check JSON logs contain no secrets
//
// Usage: node --import tsx scripts/verify-package.ts [path/to/feedstock-connector-*.tar.gz]

import { execFileSync, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import {
  existsSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { basename, dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { generateTestCerts } from '../test/helpers/certs';
import { FakeCenter } from '../test/helpers/fake-center';
import { headerValue, httpsRequest } from '../test/helpers/https-client';
import { getFreePort } from '../test/helpers/stack';
import { makeTempDir, removeDir } from '../test/helpers/tmp';

const scriptDir = dirname(fileURLToPath(import.meta.url));
const root = resolve(scriptDir, '..');
const pkg = JSON.parse(readFileSync(join(root, 'package.json'), 'utf8')) as { version: string };
const distPackageDir = join(root, 'dist-package');
const verifyRoot = join(distPackageDir, 'verify');

const PKG_CREDENTIAL = 'fsc_package_verify_credential_0123456789';
const PKG_PAT = 'fspat_package_verify_pat_0123456789abcdef';
const CONTENT = 'packaged connector verification content\n';
const CONTENT_MARKER = 'PACKAGE_SECRET_CONTENT_MARKER_4b7e';

function sleep(ms: number): Promise<void> {
  return new Promise((resolvePromise) => setTimeout(resolvePromise, ms));
}

async function waitFor(predicate: () => boolean, timeoutMs: number, label: string): Promise<void> {
  const start = Date.now();
  while (!predicate()) {
    if (Date.now() - start > timeoutMs) throw new Error(`timed out waiting for ${label}`);
    await sleep(20);
  }
}

interface RunResult {
  status: number | null;
  stdout: string;
  stderr: string;
}

function spawnCapture(
  command: string,
  args: string[],
  options: { cwd?: string; env?: NodeJS.ProcessEnv; timeoutMs?: number } = {},
): Promise<RunResult> {
  return new Promise<RunResult>((resolvePromise, reject) => {
    const child = spawn(command, args, {
      cwd: options.cwd,
      env: options.env ?? process.env,
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (chunk: Buffer) => { stdout += chunk.toString('utf8'); });
    child.stderr.on('data', (chunk: Buffer) => { stderr += chunk.toString('utf8'); });
    const timer = setTimeout(() => {
      child.kill('SIGKILL');
      reject(new Error(`command timed out: ${command} ${args.join(' ')}`));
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

async function main(): Promise<void> {
  const argPath = process.argv[2];
  let tarPath: string;
  if (argPath !== undefined) {
    tarPath = resolve(argPath);
  } else {
    const artifacts = existsSync(distPackageDir)
      ? readdirSync(distPackageDir).filter((name) => name.endsWith('.tar.gz')).sort()
      : [];
    if (artifacts.length === 0) throw new Error('no tar.gz found under dist-package/; run "npm run package" first');
    tarPath = join(distPackageDir, artifacts[artifacts.length - 1]);
  }
  if (!existsSync(tarPath)) throw new Error(`artifact not found: ${tarPath}`);

  rmSync(verifyRoot, { recursive: true, force: true });
  mkdirSync(verifyRoot, { recursive: true });
  execFileSync('tar', ['-xzf', tarPath, '-C', verifyRoot]);
  const extractedDirs = readdirSync(verifyRoot).filter((name) => name.startsWith('feedstock-connector-'));
  if (extractedDirs.length !== 1) throw new Error('unexpected tar layout');
  const packageDir = join(verifyRoot, extractedDirs[0]);
  const wrapper = join(packageDir, 'bin', 'feedstock-connector');
  if (!existsSync(wrapper)) throw new Error('wrapper missing from package');
  if (!existsSync(join(packageDir, 'runtime', 'bin', 'node'))) throw new Error('bundled node runtime missing from package');

  const baseDir = makeTempDir('pkgverify-');
  const certs = generateTestCerts(join(baseDir, 'certs'));
  const center = new FakeCenter({ certs, credential: PKG_CREDENTIAL, pats: [PKG_PAT] });
  let serverChild: ReturnType<typeof spawn> | undefined;
  try {
    await center.start();
    const port = await getFreePort('127.0.0.1');
    const storageDir = join(baseDir, 'storage');
    const configPath = join(baseDir, 'connector.json');
    const config = {
      connector_id: '99999999-8888-4777-8666-555555555555',
      credential: PKG_CREDENTIAL,
      center_url: center.url,
      ca_cert_file: certs.caCert,
      listen_host: '127.0.0.1',
      listen_port: port,
      tls_cert_file: certs.connectorCert,
      tls_key_file: certs.connectorKey,
      public_fetch_url: `https://localhost:${port}/v1/files/content`,
      storage_dir: storageDir,
      allowed_origins: ['https://web.test'],
      software_version: pkg.version,
      heartbeat_interval_ms: 120,
    };
    writeFileSync(configPath, JSON.stringify(config, null, 2));

    const dataDir = join(baseDir, 'data');
    mkdirSync(dataDir, { recursive: true });
    const sourcePath = join(dataDir, 'hello.md');
    const content = `${CONTENT}${CONTENT_MARKER}\n`;
    writeFileSync(sourcePath, content);
    const contentHash = createHash('sha256').update(content).digest('hex');
    const requestPath = join(baseDir, 'request.json');
    writeFileSync(
      requestPath,
      JSON.stringify({
        schema_version: '1',
        project: { name: 'packaged-project', summary: 'Package verification project', tags: ['pkg', 'verify'] },
        files: [
          {
            path: 'docs/hello.md',
            local_disk_path: sourcePath,
            summary: 'Packaged verification doc',
            content_hash: contentHash,
            classification: 'L1',
          },
        ],
      }),
    );

    const env = { ...process.env };
    delete env.FEEDSTOCK_PAT;

    // --- wrapper CLI surface
    const help = await spawnCapture(wrapper, ['--help'], { cwd: packageDir, env });
    if (help.status !== 0 || !help.stdout.includes('ingest')) {
      throw new Error(`packaged --help failed: status=${help.status} stderr=${help.stderr}`);
    }
    const version = await spawnCapture(wrapper, ['--version'], { cwd: packageDir, env });
    if (version.status !== 0 || version.stdout.trim() !== `feedstock-connector ${pkg.version}`) {
      throw new Error(`packaged --version failed: ${version.stdout} ${version.stderr}`);
    }
    const ingestHelp = await spawnCapture(wrapper, ['ingest', '--help'], { cwd: packageDir, env });
    if (ingestHelp.status !== 0 || !ingestHelp.stdout.includes('--request')) {
      throw new Error('packaged ingest --help failed');
    }
    console.log(`verify: wrapper CLI surface ok (--help / --version ${pkg.version} / ingest --help)`);

    // --- start the packaged server via the wrapper (`serve` -> dist/server.js with bundled node)
    let serverStdout = '';
    let serverStderr = '';
    serverChild = spawn(wrapper, ['serve', '--config', configPath], { cwd: packageDir, env });
    serverChild.stdout!.on('data', (chunk: Buffer) => { serverStdout += chunk.toString('utf8'); });
    serverChild.stderr!.on('data', (chunk: Buffer) => { serverStderr += chunk.toString('utf8'); });
    const serverExit = new Promise<number | null>((resolvePromise) => {
      serverChild!.on('exit', (code) => resolvePromise(code));
    });
    await waitFor(
      () => center.heartbeatRequests().length >= 1 && serverStdout.includes('connector listening'),
      8000,
      'packaged server heartbeat + listening log',
    );
    console.log(`verify: packaged server listening on 127.0.0.1:${port} (bundled runtime) and heartbeat accepted`);

    // --- packaged CLI ingest (env PAT)
    const ingestEnv = { ...env, FEEDSTOCK_PAT: PKG_PAT };
    const ingest1 = await spawnCapture(wrapper, ['ingest', '--config', configPath, '--request', requestPath], {
      cwd: packageDir,
      env: ingestEnv,
    });
    if (ingest1.status !== 0) throw new Error(`packaged ingest failed: ${ingest1.status} ${ingest1.stderr}`);
    const result1 = JSON.parse(ingest1.stdout);
    if (result1.status !== 'created') throw new Error(`expected created, got ${ingest1.stdout}`);
    if (result1.snapshot_hash !== center.projects.get('packaged-project')?.snapshot_hash) {
      throw new Error('ingest result snapshot_hash does not match the center state');
    }
    if (ingest1.stdout.includes(PKG_PAT) || ingest1.stdout.includes(PKG_CREDENTIAL)) {
      throw new Error('CLI output leaked a secret');
    }
    const ingest2 = await spawnCapture(wrapper, ['ingest', '--config', configPath, '--request', requestPath], {
      cwd: packageDir,
      env: ingestEnv,
    });
    if (ingest2.status !== 0 || JSON.parse(ingest2.stdout).status !== 'unchanged') {
      throw new Error(`packaged re-ingest should be unchanged: ${ingest2.stdout} ${ingest2.stderr}`);
    }
    console.log('verify: packaged CLI ingest created + unchanged ok');

    // --- fetch through the packaged server using a ticket registered at the fake center
    const project = center.projects.get('packaged-project')!;
    const file = project.current.get('docs/hello.md')!;
    const ticket = 'fst_package_verify_ticket_0123456789abcdef0123456789';
    center.registerTicket({
      ticket,
      file_id: file.file_id,
      project_name: 'packaged-project',
      project_id: project.project_id,
      path: 'docs/hello.md',
      content_hash: file.content_hash,
    });
    const fetched = await httpsRequest(`https://127.0.0.1:${port}/v1/files/content?file_id=${file.file_id}`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${ticket}`, Origin: 'https://web.test' },
      ca: readFileSync(certs.caCert),
    });
    if (fetched.status !== 200) throw new Error(`packaged fetch failed: ${fetched.status} ${fetched.text}`);
    if (fetched.text !== content) throw new Error('packaged fetch returned different bytes');
    if (headerValue(fetched.headers, 'x-feedstock-content-hash') !== contentHash) {
      throw new Error('packaged fetch content hash header mismatch');
    }
    if (headerValue(fetched.headers, 'access-control-allow-origin') !== 'https://web.test') {
      throw new Error('packaged fetch CORS header missing');
    }
    if (center.tickets.get(ticket)?.used !== true) throw new Error('ticket was not redeemed');
    console.log('verify: packaged ticket redemption + streaming fetch ok (bytes and headers match)');

    // --- graceful shutdown + log hygiene
    serverChild.kill('SIGTERM');
    const exitCode = await Promise.race([serverExit, sleep(5000).then(() => 'timeout' as const)]);
    if (exitCode !== 0) throw new Error(`packaged server did not exit cleanly: ${String(exitCode)} (stderr: ${serverStderr})`);
    serverChild = undefined;
    const logLines = serverStdout.trim().split('\n').filter((l) => l.length > 0);
    for (const line of logLines) JSON.parse(line);
    const messages = logLines.map((line) => JSON.parse(line).msg);
    if (!messages.includes('connector listening') || !messages.includes('connector stopped')) {
      throw new Error('packaged server logs missing lifecycle messages');
    }
    for (const secret of [PKG_PAT, PKG_CREDENTIAL, ticket, CONTENT_MARKER]) {
      if (serverStdout.includes(secret) || serverStderr.includes(secret)) {
        throw new Error('packaged server logs leaked a secret');
      }
    }
    if (serverStderr.trim().length > 0) throw new Error(`packaged server wrote to stderr: ${serverStderr}`);
    console.log('verify: graceful shutdown + JSON log hygiene ok');
    console.log(`verify: PASS (${basename(tarPath)} extracted at ${packageDir})`);
  } finally {
    if (serverChild) {
      serverChild.kill('SIGKILL');
      await new Promise((resolvePromise) => serverChild!.once('exit', () => resolvePromise(undefined)));
    }
    await center.stop();
    removeDir(baseDir);
  }
}

void main().catch((err) => {
  console.error(`verify: FAIL: ${err instanceof Error ? err.message : String(err)}`);
  process.exitCode = 1;
});

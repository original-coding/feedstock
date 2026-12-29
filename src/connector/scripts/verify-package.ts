// Verification of the packaged connector artifacts:
//   Linux tar.gz:
//     - extract, check layout/required files/BUILD-INFO hashes and that no tests, dependencies,
//       secrets or host paths are packaged;
//     - run wrapper --help/--version/setup --help/serve --help/ingest --help and config-reading failures;
//     - run non-interactive `setup` against a local fake HTTPS center, then start `serve` with the
//       generated config, verify heartbeat, run packaged CLI `ingest` with the setup PAT file, stop
//       cleanly and scan JSON logs for secrets;
//     - run a second lifecycle with a fake center: serve, heartbeat, ingest (created + unchanged),
//       ticket redemption + HTTPS fetch, graceful stop and log hygiene.
//   Windows zip:
//     - check archive layout, required entries, BUILD-INFO file/runtime hashes, official runtime
//       checksum chain (when the build cache is present), PE header, entry scripts and launcher behavior
//       with the host Node runtime (argument forwarding, paths with spaces, exit codes);
//     - native Windows execution (.cmd/.ps1, bundled node.exe, certificate store, interactive TTY)
//       cannot run on Linux and is explicitly reported as skipped, never as passed.
//
// Usage: node --import tsx scripts/verify-package.ts [--linux-only|--windows-only] [tar.gz] [zip]
// With no positional paths, the newest Linux tar.gz and Windows zip under dist-package/ are verified
// and both are required.

import { execFileSync, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import {
  existsSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import { homedir } from 'node:os';
import { basename, dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { generateTestCerts, type TestCerts } from '../test/helpers/certs';
import { FakeCenter } from '../test/helpers/fake-center';
import { FakeSetupCenter } from '../test/helpers/fake-setup-center';
import { headerValue, httpsRequest } from '../test/helpers/https-client';
import { getFreePort } from '../test/helpers/stack';
import { makeTempDir, removeDir } from '../test/helpers/tmp';
import { loadConfig } from '../src/config';
import { certificateFingerprint } from '../src/setup-tls';
import { fetchUrlFromOrigin } from '../src/endpoints';
import {
  expectedArchiveSha256,
  forbiddenPackageViolations,
  LINUX_INSTALLER_FILES,
  normalizeNodeVersion,
  parseShasums,
  runtimeArchiveName,
  runtimeBinaryPath,
  runtimeVersionTag,
  RUNTIME_VERSION,
  WINDOWS_BINARY_ENTRIES,
  WINDOWS_BOM_ENTRIES,
  WINDOWS_EXTRA_ENTRIES,
} from './package.mjs';

const scriptDir = dirname(fileURLToPath(import.meta.url));
const root = resolve(scriptDir, '..');
const repoRoot = resolve(root, '../..');
const pkg = JSON.parse(readFileSync(join(root, 'package.json'), 'utf8')) as { version: string };
const projectVersionPath = join(repoRoot, 'VERSION');
const projectVersion = existsSync(projectVersionPath) ? readFileSync(projectVersionPath, 'utf8').trim() : '';
const distPackageDir = join(root, 'dist-package');

const PKG_CREDENTIAL = 'fsc_package_verify_credential_0123456789';
const PKG_PAT = 'fspat_package_verify_pat_0123456789abcdef';
const TICKET = 'fst_package_verify_ticket_0123456789abcdef0123456789';
const CONTENT_MARKER = 'PACKAGE_SECRET_CONTENT_MARKER_4b7e';
const SETUP_CONTENT_MARKER = 'PACKAGE_SETUP_CONTENT_MARKER_9c2d';

const COMMON_REQUIRED = [
  'dist/server.js',
  'dist/cli.js',
  'config.example.json',
  'README.md',
  'docs/connector.md',
  'docs/connector-setup.md',
  'BUILD-INFO.json',
];
const LINUX_REQUIRED = [
  ...COMMON_REQUIRED,
  ...LINUX_INSTALLER_FILES,
  'feedstock-connector-download',
  'feedstock-connector-ingest',
  'bin/feedstock-connector',
  'dist/instance.js',
  'runtime/bin/node',
  'runtime/LICENSE',
];
const WINDOWS_REQUIRED = [
  ...COMMON_REQUIRED,
  'feedstock-connector.cmd',
  'feedstock-connector.ps1',
  'connector.cmd',
  'connector.ps1',
  'feedstock-connector-cli.cmd',
  'feedstock-connector-cli.ps1',
  'feedstock-connector-download.exe',
  'feedstock-connector-ingest.exe',
  'feedstock-connector-tray.cmd',
  'feedstock-connector-tray.ps1',
  'install-connector-windows.cmd',
  'install-connector-windows.ps1',
  'uninstall-connector-windows.cmd',
  'uninstall-connector-windows.ps1',
  'bin/feedstock-connector.cjs',
  'runtime/node.exe',
  'runtime/LICENSE',
];

const WINDOWS_SKIPPED_ON_LINUX = [
  'feedstock-connector.cmd/connector.cmd/feedstock-connector-cli.cmd execution (requires Windows cmd.exe)',
  'feedstock-connector.ps1/connector.ps1/feedstock-connector-cli.ps1 execution (requires Windows PowerShell 5.1)',
  'tray app (WinForms NotifyIcon), installer/update script and startup shortcut (requires Windows PowerShell)',
  'runtime/node.exe execution (Windows PE runtime)',
  'feedstock-connector-download.exe/feedstock-connector-ingest.exe execution (Windows PE binaries)',
  'Windows certificate store / system trust installation (certutil)',
  'interactive setup TTY prompts and Windows path behavior',
  'global CLI target selection (WindowsApps/user PATH), HKCU Path update, -CliDir/-ForceCli conflict prompts (requires Windows PowerShell)',
  'current-instance pointer ACL (icacls) and pointer reparse-point checks (requires Windows)',
  'uninstall confirmation, -Yes/-PurgeData semantics, PATH/CLI/pointer cleanup and shortcut/registry ownership checks (requires Windows PowerShell)',
];

async function getDistinctFreePort(exclude: number[] = []): Promise<number> {
  for (let attempt = 0; attempt < 20; attempt += 1) {
    const candidate = await getFreePort('127.0.0.1');
    if (!exclude.includes(candidate)) return candidate;
  }
  throw new Error('unable to allocate a distinct free port');
}

const USAGE = `Usage: node --import tsx scripts/verify-package.ts [--linux-only|--windows-only] [tar.gz] [zip]

Verifies connector packages produced by scripts/package.mjs.
  - No positional paths: verify the newest Linux tar.gz and Windows zip under dist-package/ (both required).
  - Positional paths: verify exactly the given artifacts (.tar.gz -> Linux smoke, .zip -> Windows structure/entry).
  - Native Windows execution is not possible on Linux and is always reported as SKIPPED.
`;

// ---------------------------------------------------------------------------
// Generic helpers
// ---------------------------------------------------------------------------

function log(message: string): void {
  console.log(`verify: ${message}`);
}

function skip(scope: string, message: string): void {
  console.log(`verify: [${scope}] SKIPPED: ${message}`);
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolvePromise) => setTimeout(resolvePromise, ms));
}

function tail(text: string, limit = 400): string {
  const cleaned = text.replace(/\s+/g, ' ').trim();
  return cleaned.length > limit ? `${cleaned.slice(0, limit)}...` : cleaned;
}

function sha256File(path: string): string {
  return createHash('sha256').update(readFileSync(path)).digest('hex');
}

function walkFiles(dir: string, base = dir): string[] {
  const files: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name))) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) files.push(...walkFiles(full, base));
    else if (entry.isFile()) files.push(full.slice(base.length + 1).split('\\').join('/'));
  }
  return files.sort();
}

function cleanEnv(extra: NodeJS.ProcessEnv = {}): NodeJS.ProcessEnv {
  const env = { ...process.env };
  for (const key of [
    'FEEDSTOCK_PAT',
    'FEEDSTOCK_PAT_FILE',
    'FEEDSTOCK_CENTER_URL',
    'FEEDSTOCK_CA_FILE',
    'FEEDSTOCK_CA_FINGERPRINT',
    'FEEDSTOCK_USERNAME',
  ]) {
    delete env[key];
  }
  return { ...env, ...extra };
}

interface RunResult {
  status: number | null;
  stdout: string;
  stderr: string;
}

function runCapture(command: string, args: string[], options: { cwd?: string; env?: NodeJS.ProcessEnv; timeoutMs?: number } = {}): Promise<RunResult> {
  return new Promise<RunResult>((resolvePromise, reject) => {
    const child = spawn(command, args, {
      cwd: options.cwd,
      env: options.env ?? process.env,
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    let stdout = '';
    let stderr = '';
    child.stdout!.on('data', (chunk: Buffer) => { stdout += chunk.toString('utf8'); });
    child.stderr!.on('data', (chunk: Buffer) => { stderr += chunk.toString('utf8'); });
    const timer = setTimeout(() => {
      child.kill('SIGKILL');
      reject(new Error(`command timed out after ${options.timeoutMs ?? 30_000}ms: ${basename(command)} ${args.join(' ')}`));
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

async function waitFor(predicate: () => boolean, timeoutMs: number, label: string): Promise<void> {
  const start = Date.now();
  while (!predicate()) {
    if (Date.now() - start > timeoutMs) throw new Error(`timed out waiting for ${label}`);
    await sleep(20);
  }
}

interface RunningServer {
  stdout: () => string;
  stderr: () => string;
  stop: () => Promise<number | null>;
  kill: () => Promise<void>;
}

function startServer(command: string, args: string[], options: { cwd: string; env: NodeJS.ProcessEnv }): RunningServer {
  const child = spawn(command, args, { cwd: options.cwd, env: options.env, stdio: ['ignore', 'pipe', 'pipe'] });
  let out = '';
  let err = '';
  child.stdout!.on('data', (chunk: Buffer) => { out += chunk.toString('utf8'); });
  child.stderr!.on('data', (chunk: Buffer) => { err += chunk.toString('utf8'); });
  const exited = new Promise<number | null>((resolvePromise) => {
    child.once('exit', (code) => resolvePromise(code));
  });
  return {
    stdout: () => out,
    stderr: () => err,
    async stop() {
      if (child.exitCode !== null) return child.exitCode;
      child.kill('SIGTERM');
      const result = await Promise.race([exited, sleep(6000).then(() => 'timeout' as const)]);
      if (result === 'timeout') {
        child.kill('SIGKILL');
        await exited;
        throw new Error('server did not exit within 6s after SIGTERM');
      }
      return result;
    },
    async kill() {
      if (child.exitCode !== null) return;
      child.kill('SIGKILL');
      await exited;
    },
  };
}

function verifyServerLogs(label: string, stdout: string, stderr: string, secrets: string[]): void {
  if (stderr.trim().length > 0) throw new Error(`${label} server wrote to stderr: ${tail(stderr)}`);
  const lines = stdout.trim().split('\n').filter((line) => line.length > 0);
  if (lines.length === 0) throw new Error(`${label} server produced no JSON logs`);
  const records: Array<Record<string, unknown>> = [];
  for (const line of lines) {
    try {
      records.push(JSON.parse(line) as Record<string, unknown>);
    } catch {
      throw new Error(`${label} server emitted a non-JSON log line: ${tail(line)}`);
    }
  }
  const messages = records.map((record) => record.msg);
  if (!messages.includes('connector listening')) throw new Error(`${label} server logs missing "connector listening"`);
  if (!messages.includes('connector stopped')) throw new Error(`${label} server logs missing "connector stopped"`);
  for (const secret of secrets) {
    if (secret.length === 0) continue;
    if (stdout.includes(secret) || stderr.includes(secret)) throw new Error(`${label} server logs leaked a test secret`);
  }
}

// ---------------------------------------------------------------------------
// Package inspection
// ---------------------------------------------------------------------------

function assertAllowedEntries(entries: string[], label: string): void {
  const violations = forbiddenPackageViolations(entries);
  if (violations.length > 0) {
    throw new Error(`${label} contains forbidden entries:\n  - ${violations.join('\n  - ')}`);
  }
}

function assertRequiredEntries(packageDir: string, required: string[], label: string): void {
  for (const rel of required) {
    if (!existsSync(join(packageDir, rel))) throw new Error(`${label} is missing required file: ${rel}`);
  }
}

function scanPackageLeaks(packageDir: string, label: string): void {
  const needles = [repoRoot, root, homedir()].filter((needle) => needle.length > 3);
  for (const rel of walkFiles(packageDir)) {
    if (rel === runtimeBinaryPath('linux') || rel === runtimeBinaryPath('windows')) continue;
    const bytes = readFileSync(join(packageDir, rel));
    if (bytes.includes(0)) continue;
    const text = bytes.toString('utf8');
    for (const needle of needles) {
      if (text.includes(needle)) throw new Error(`${label} file ${rel} leaks a host path`);
    }
    if (/-----BEGIN (?:RSA |EC |)PRIVATE KEY-----/.test(text)) {
      throw new Error(`${label} file ${rel} contains private key material`);
    }
  }
}

function verifyExampleConfig(packageDir: string, label: string): void {
  const rawPath = join(packageDir, 'config.example.json');
  const raw = JSON.parse(readFileSync(rawPath, 'utf8')) as Record<string, unknown>;
  if ('pat' in raw || 'credential_file' in raw) throw new Error(`${label} config.example.json must not contain PAT/secret fields`);
  const text = readFileSync(rawPath, 'utf8');
  if (/fspat_[A-Za-z0-9_-]{8,}/.test(text)) throw new Error(`${label} config.example.json contains a PAT-like value`);
  const cfg = loadConfig(rawPath);
  if (!cfg.connector_id || !cfg.credential.startsWith('fsc_')) throw new Error(`${label} config.example.json is not loadable by loadConfig`);
}

/**
 * Verify BUILD-INFO.json against the files on disk and cross-check the bundled runtime against the
 * cached official Node archive/SHASUMS256.txt. Returns the parsed build info and cross-check notes.
 */
function verifyBuildInfo(packageDir: string, platform: 'linux' | 'windows', label: string): { info: any; crossCheck: string[] } {
  const infoPath = join(packageDir, 'BUILD-INFO.json');
  if (!existsSync(infoPath)) throw new Error(`${label} is missing BUILD-INFO.json`);
  const info = JSON.parse(readFileSync(infoPath, 'utf8')) as any;
  const expectedRuntime = normalizeNodeVersion(process.env.FEEDSTOCK_NODE_VERSION || RUNTIME_VERSION);
  const expectedTag = runtimeVersionTag(expectedRuntime);
  const expectedArchive = runtimeArchiveName(expectedRuntime, platform);

  const checks: Array<[string, unknown, unknown]> = [
    ['package', info.package, 'feedstock-connector'],
    ['version', info.version, pkg.version],
    ['project_version', info.project_version, projectVersion],
    ['platform', info.platform, platform],
    ['arch', info.arch, 'x64'],
    ['node_version', info.node_version, expectedTag],
    ['node_binary', info.node_binary, runtimeBinaryPath(platform)],
    ['entrypoint', info.entrypoint, platform === 'linux' ? 'bin/feedstock-connector' : 'feedstock-connector.cmd'],
    ['runtime.name', info.runtime?.name, 'node'],
    ['runtime.version', info.runtime?.version, expectedTag],
    ['runtime.archive', info.runtime?.archive, expectedArchive],
    ['runtime.binary', info.runtime?.binary, runtimeBinaryPath(platform)],
    ['runtime.source', info.runtime?.source, `https://nodejs.org/dist/${expectedTag}/${expectedArchive}`],
  ];
  for (const [field, actual, expected] of checks) {
    if (actual !== expected) throw new Error(`${label} BUILD-INFO ${field} mismatch: expected ${String(expected)}, got ${String(actual)}`);
  }
  if (typeof info.commit !== 'string' || !/^[0-9a-f]{40}$|^unknown$/.test(info.commit)) {
    throw new Error(`${label} BUILD-INFO commit is missing or invalid`);
  }
  const expectedCommitShort = info.commit === 'unknown' ? 'unknown' : info.commit.slice(0, 9);
  if (info.commit_short !== expectedCommitShort) {
    throw new Error(`${label} BUILD-INFO commit_short mismatch: expected ${expectedCommitShort}, got ${String(info.commit_short)}`);
  }
  const expectedReleaseVersion = info.commit === 'unknown' ? pkg.version : `${pkg.version}-${expectedCommitShort}`;
  if (info.release_version !== expectedReleaseVersion) {
    throw new Error(`${label} BUILD-INFO release_version mismatch: expected ${expectedReleaseVersion}, got ${String(info.release_version)}`);
  }
  if (typeof info.built_at !== 'string' || Number.isNaN(Date.parse(info.built_at))) {
    throw new Error(`${label} BUILD-INFO built_at is missing or invalid`);
  }
  for (const field of ['archive_sha256', 'binary_sha256'] as const) {
    if (typeof info.runtime[field] !== 'string' || !/^[0-9a-f]{64}$/.test(info.runtime[field])) {
      throw new Error(`${label} BUILD-INFO runtime.${field} is not a sha256 hex digest`);
    }
  }

  // File digest map: exact set of files except BUILD-INFO.json itself.
  const actualFiles = walkFiles(packageDir).filter((rel) => rel !== 'BUILD-INFO.json');
  const recordedFiles = (info.files ?? {}) as Record<string, string>;
  const recordedKeys = Object.keys(recordedFiles).sort();
  if (JSON.stringify(recordedKeys) !== JSON.stringify(actualFiles)) {
    const missing = actualFiles.filter((rel) => !(rel in recordedFiles));
    const extra = recordedKeys.filter((rel) => !actualFiles.includes(rel));
    throw new Error(`${label} BUILD-INFO file list mismatch (missing: ${missing.join(', ') || 'none'}; extra: ${extra.join(', ') || 'none'})`);
  }
  for (const rel of actualFiles) {
    const actual = sha256File(join(packageDir, rel));
    if (recordedFiles[rel] !== actual) throw new Error(`${label} BUILD-INFO hash mismatch for ${rel}`);
  }

  const binaryPath = join(packageDir, runtimeBinaryPath(platform));
  const actualBinaryHash = sha256File(binaryPath);
  if (actualBinaryHash !== info.runtime.binary_sha256) {
    throw new Error(`${label} bundled runtime hash does not match BUILD-INFO runtime.binary_sha256`);
  }

  // Independent checksum chain from the build cache, when present.
  const crossCheck: string[] = [];
  const cacheBase = process.env.FEEDSTOCK_NODE_CACHE_DIR
    ? resolve(process.env.FEEDSTOCK_NODE_CACHE_DIR)
    : join(root, 'tmp', 'node-runtime-cache');
  const cacheDir = join(cacheBase, `v${expectedRuntime}`);
  const shasumsPath = join(cacheDir, 'SHASUMS256.txt');
  if (!existsSync(shasumsPath)) {
    crossCheck.push('official checksum cross-check skipped: cached SHASUMS256.txt not found');
  } else {
    const shasums = parseShasums(readFileSync(shasumsPath, 'utf8'));
    const officialArchiveHash = expectedArchiveSha256(shasums, expectedArchive);
    if (info.runtime.archive_sha256 !== officialArchiveHash) {
      throw new Error(`${label} BUILD-INFO archive hash does not match cached official SHASUMS256.txt`);
    }
    const archivePath = join(cacheDir, expectedArchive);
    if (!existsSync(archivePath)) {
      crossCheck.push('official archive hash matches cached SHASUMS256.txt; cached archive not present for member comparison');
    } else {
      if (sha256File(archivePath) !== officialArchiveHash) {
        throw new Error(`${label} cached official archive ${expectedArchive} does not match cached SHASUMS256.txt`);
      }
      let memberSha: string;
      if (platform === 'linux') {
        const member = `node-${expectedTag}-linux-x64/bin/node`;
        const extracted = execFileSync('tar', ['-xOzf', archivePath, member], { maxBuffer: 512 * 1024 * 1024 });
        memberSha = createHash('sha256').update(extracted).digest('hex');
      } else {
        const member = `node-${expectedTag}-win-x64/node.exe`;
        const script = [
          'import hashlib, sys, zipfile',
          'with zipfile.ZipFile(sys.argv[1]) as zf:',
          '    print(hashlib.sha256(zf.read(sys.argv[2])).hexdigest())',
        ].join('\n');
        memberSha = execFileSync('python3', ['-c', script, archivePath, member], {
          encoding: 'utf8',
          maxBuffer: 16 * 1024 * 1024,
        }).trim();
      }
      if (memberSha !== info.runtime.binary_sha256) {
        throw new Error(`${label} bundled runtime does not match the official archive member`);
      }
      crossCheck.push('official archive hash matches cached SHASUMS256.txt; bundled runtime matches the official archive member');
    }
  }
  return { info, crossCheck };
}

function collectSharedDigests(packageDir: string): Record<string, string> {
  const digests: Record<string, string> = {};
  for (const rel of walkFiles(packageDir)) {
    if (rel === 'BUILD-INFO.json') continue;
    if (rel.startsWith('dist/') || rel.startsWith('docs/') || rel === 'README.md' || rel === 'config.example.json') {
      digests[rel] = sha256File(join(packageDir, rel));
    }
  }
  return digests;
}

// ---------------------------------------------------------------------------
// Linux package
// ---------------------------------------------------------------------------

interface VerifyResult {
  platform: 'linux' | 'windows';
  artifactPath: string;
  packageDir: string;
  info: any;
  sharedDigests: Record<string, string>;
  crossCheck: string[];
}

async function verifyLinux(tarPath: string, certs: TestCerts): Promise<VerifyResult> {
  log(`[linux] artifact ${tarPath} (${statSync(tarPath).size} bytes, sha256 ${sha256File(tarPath)})`);
  const verifyRoot = join(distPackageDir, 'verify-linux');
  rmSync(verifyRoot, { recursive: true, force: true });
  mkdirSync(verifyRoot, { recursive: true });

  const tarEntries = execFileSync('tar', ['-tzf', tarPath], { encoding: 'utf8', maxBuffer: 128 * 1024 * 1024 })
    .trim()
    .split('\n')
    .filter((entry) => entry.length > 0);
  for (const entry of tarEntries) {
    if (entry.startsWith('/') || entry.split('/').includes('..')) throw new Error(`unsafe tar entry: ${entry}`);
  }
  const topLevel = new Set(tarEntries.map((entry) => entry.split('/')[0]));
  if (topLevel.size !== 1) {
    throw new Error(`unexpected Linux tar layout: top-level ${[...topLevel].join(', ')}`);
  }
  const actualTop = [...topLevel][0];
  assertAllowedEntries(tarEntries, 'Linux package');

  execFileSync('tar', ['-xzf', tarPath, '-C', verifyRoot]);
  const packageDir = join(verifyRoot, actualTop);
  if (!existsSync(packageDir)) throw new Error('extracted Linux package directory missing');
  const preliminaryInfo = JSON.parse(readFileSync(join(packageDir, 'BUILD-INFO.json'), 'utf8')) as { release_version?: string };
  const expectedTop = `feedstock-connector-${String(preliminaryInfo.release_version)}-linux-x64`;
  if (actualTop !== expectedTop) {
    throw new Error(`unexpected Linux tar layout: top-level ${actualTop} (expected ${expectedTop})`);
  }
  const files = walkFiles(packageDir);
  assertAllowedEntries(files, 'Linux package');
  assertRequiredEntries(packageDir, LINUX_REQUIRED, 'Linux package');
  scanPackageLeaks(packageDir, 'Linux package');
  verifyExampleConfig(packageDir, 'Linux package');
  log(`[linux] layout ok (${files.length} files; no tests, dependencies, secrets or host paths)`);

  const { info, crossCheck } = verifyBuildInfo(packageDir, 'linux', 'Linux package');
  for (const note of crossCheck) log(`[linux] runtime checksum: ${note}`);
  log(`[linux] BUILD-INFO ok (node ${info.node_version}, commit ${String(info.commit).slice(0, 12)}, ${Object.keys(info.files).length} file hashes)`);

  const runtimeNode = join(packageDir, 'runtime', 'bin', 'node');
  if ((statSync(runtimeNode).mode & 0o111) === 0) throw new Error('Linux package runtime/bin/node is not executable');
  const nodeVersion = execFileSync(runtimeNode, ['--version'], { encoding: 'utf8' }).trim();
  if (nodeVersion !== info.node_version) {
    throw new Error(`bundled Linux runtime reports ${nodeVersion}, expected ${info.node_version}`);
  }
  log(`[linux] bundled runtime executes and reports ${nodeVersion}`);

  const wrapper = join(packageDir, 'bin', 'feedstock-connector');
  if ((statSync(wrapper).mode & 0o111) === 0) throw new Error('Linux package wrapper is not executable');
  const env = cleanEnv();

  for (const [tool, expected] of [
    ['feedstock-connector-download', ['--project-id', '--file-id', '--out']],
    ['feedstock-connector-ingest', ['--request']],
  ] as const) {
    const toolPath = join(packageDir, tool);
    if ((statSync(toolPath).mode & 0o111) === 0) throw new Error(`Linux package ${tool} is not executable`);
    const toolVersion = await runCapture(toolPath, ['--version'], { cwd: packageDir, env });
    if (toolVersion.status !== 0 || !toolVersion.stdout.startsWith(tool)) {
      throw new Error(`packaged ${tool} --version failed: ${tail(toolVersion.stdout)} ${tail(toolVersion.stderr)}`);
    }
    const toolHelp = await runCapture(toolPath, ['--help'], { cwd: packageDir, env });
    if (toolHelp.status !== 0) throw new Error(`packaged ${tool} --help failed: status=${toolHelp.status} ${tail(toolHelp.stderr)}`);
    for (const option of expected) {
      if (!toolHelp.stdout.includes(option)) throw new Error(`packaged ${tool} --help missing ${option}`);
    }
    if (toolHelp.stdout.includes('feedstock-connector status') || toolHelp.stdout.includes('feedstock-connector start')) {
      throw new Error(`packaged ${tool} --help must not expose operator commands`);
    }
  }
  log('[linux] agent CLIs ok (download/ingest executables, help and version)');

  // --- wrapper CLI surface and config-reading failures (paths contain spaces)
  const help = await runCapture(wrapper, ['--help'], { cwd: packageDir, env });
  if (help.status !== 0) throw new Error(`packaged --help failed: status=${help.status} stderr=${tail(help.stderr)}`);
  for (const word of ['setup', 'serve', 'ingest']) {
    if (!help.stdout.includes(word)) throw new Error(`packaged --help does not list ${word}`);
  }
  if (!help.stdout.includes(info.release_version)) throw new Error('packaged --help does not include the package release version');
  const version = await runCapture(wrapper, ['--version'], { cwd: packageDir, env });
  if (version.status !== 0 || version.stdout.trim() !== `feedstock-connector ${info.release_version}`) {
    throw new Error(`packaged --version failed: ${tail(version.stdout)} ${tail(version.stderr)}`);
  }
  const setupHelp = await runCapture(wrapper, ['setup', '--help'], { cwd: packageDir, env });
  if (setupHelp.status !== 0) throw new Error(`packaged setup --help failed: status=${setupHelp.status} ${tail(setupHelp.stderr)}`);
  for (const option of ['--non-interactive', '--ca-fingerprint', '--pat-file', 'serve --config']) {
    if (!setupHelp.stdout.includes(option)) throw new Error(`packaged setup --help missing ${option}`);
  }
  const serveHelp = await runCapture(wrapper, ['serve', '--help'], { cwd: packageDir, env });
  if (serveHelp.status !== 0 || !serveHelp.stdout.includes('serve --config')) {
    throw new Error(`packaged serve --help failed: status=${serveHelp.status} ${tail(serveHelp.stderr)}`);
  }
  const ingestHelp = await runCapture(wrapper, ['ingest', '--help'], { cwd: packageDir, env });
  if (ingestHelp.status !== 0 || !ingestHelp.stdout.includes('--request') || !ingestHelp.stdout.includes('--pat-file')) {
    throw new Error(`packaged ingest --help failed: status=${ingestHelp.status} ${tail(ingestHelp.stderr)}`);
  }
  const unknown = await runCapture(wrapper, ['definitely-not-a-command'], { cwd: packageDir, env });
  if (unknown.status !== 2) throw new Error(`packaged unknown command should exit 2, got ${unknown.status}`);
  const badSetup = await runCapture(wrapper, ['setup', '--bogus-option'], { cwd: packageDir, env });
  if (badSetup.status !== 2) throw new Error(`packaged setup with an unknown option should exit 2, got ${badSetup.status}`);
  const spaceBase = makeTempDir('pkgverify-space-');
  try {
    const spaceDir = join(spaceBase, 'config dir with spaces');
    mkdirSync(spaceDir, { recursive: true });
    const missingConfig = join(spaceDir, 'missing connector.json');
    const serveMissing = await runCapture(wrapper, ['serve', '--config', missingConfig], { cwd: packageDir, env });
    if (serveMissing.status !== 2 || !/configuration file is missing or unreadable/.test(serveMissing.stderr)) {
      throw new Error(`packaged serve config-reading check failed: status=${serveMissing.status} stderr=${tail(serveMissing.stderr)}`);
    }
  } finally {
    removeDir(spaceBase);
  }
  log('[linux] wrapper surface ok (--help lists setup/serve/ingest, --version, setup/serve/ingest --help, exit codes 2, config-reading)');

  // --- Top-level standalone installer and helper templates
  const installer = join(packageDir, 'install-connector.sh');
  for (const script of LINUX_INSTALLER_FILES) {
    const file = join(packageDir, script);
    if ((statSync(file).mode & 0o111) === 0) throw new Error(`Linux package ${script} is not executable`);
    try {
      execFileSync('bash', ['-n', file], { stdio: 'pipe' });
    } catch {
      throw new Error(`Linux package ${script} has a bash syntax error`);
    }
  }
  const installerHelp = await runCapture('bash', [installer, '--help'], { cwd: packageDir, env });
  if (installerHelp.status !== 0) {
    throw new Error(`packaged install-connector.sh --help failed: status=${installerHelp.status} stderr=${tail(installerHelp.stderr)}`);
  }
  for (const needle of ['--install-dir', '--port', '--reconfigure', '--non-interactive', '--cli-dir', '--force-cli', 'feedstock-connector', 'uninstall', '-- <setup 参数', '--trust-system-ca', '--no-trust-system-ca']) {
    if (!installerHelp.stdout.includes(needle)) throw new Error(`packaged install-connector.sh --help missing ${needle}`);
  }
  if (/skills|技能/.test(installerHelp.stdout)) throw new Error('packaged install-connector.sh --help must not mention skills');
  const installerUnknown = await runCapture('bash', [installer, '--definitely-not-an-option'], { cwd: packageDir, env });
  if (installerUnknown.status !== 2) {
    throw new Error(`packaged install-connector.sh unknown option should exit 2, got ${installerUnknown.status}`);
  }
  const guardBase = makeTempDir('pkgverify-installer-guard-');
  try {
    const guardedTarget = join(guardBase, 'never created');
    const guarded = await runCapture(
      'bash',
      [
        installer,
        '--non-interactive',
        '--install-dir',
        guardedTarget,
        '--port',
        String(await getFreePort('127.0.0.1')),
        '--',
        '--listen-port',
        '1234',
      ],
      { cwd: packageDir, env },
    );
    if (guarded.status !== 2) {
      throw new Error(`packaged install-connector.sh should reject installer-managed setup args with exit 2, got ${guarded.status}`);
    }
    if (existsSync(guardedTarget)) throw new Error('packaged install-connector.sh created its target before rejecting installer-managed setup args');
  } finally {
    removeDir(guardBase);
  }
  log('[linux] installer surface ok (--help, exit codes, managed setup args rejected; helper scripts syntax ok)');

  // --- Setup lifecycle against a fake setup center (install dir and PAT path contain spaces)
  const setupBase = makeTempDir('pkgverify-setup-');
  const setupCenter = new FakeSetupCenter({ certs });
  let setupServer: RunningServer | undefined;
  try {
    await setupCenter.start();
    const setupPat = setupCenter.mintPat('alice', 'package-verify');
    const installDir = join(setupBase, 'install dir with spaces');
    const patDir = join(setupBase, 'existing pat');
    mkdirSync(patDir, { recursive: true });
    const patFile = join(patDir, 'alice pat.txt');
    writeFileSync(patFile, `${setupPat}\n`, { mode: 0o600 });
    const port = await getFreePort('127.0.0.1');
    const mcpPort = await getDistinctFreePort([port]);
    const caFingerprint = certificateFingerprint(readFileSync(certs.caCert, 'utf8'));
    // Simulate an upgrade from the old layout where skills/ lived next to connector.json.
    mkdirSync(join(installDir, 'skills', 'feedstock-retrieval'), { recursive: true });
    writeFileSync(join(installDir, 'skills', 'feedstock-retrieval', 'SKILL.md'), 'legacy skill\n');

    // 显式跳过系统信任并指向隔离 fake root：包校验不得在 root/免密 sudo 环境改写宿主信任。
    const setupEnv = { ...env, CONNECTOR_CA_TRUST_ROOT: join(setupBase, 'fake-trust-root') };
    const setup = await runCapture(
      wrapper,
      [
        'setup',
        '--non-interactive',
        '--no-install-system-ca',
        '--install-dir',
        installDir,
        '--center-url',
        setupCenter.url,
        '--ca-fingerprint',
        caFingerprint,
        '--pat-file',
        patFile,
        '--listen-host',
        '127.0.0.1',
        '--listen-port',
        String(port),
        '--mcp-port',
        String(mcpPort),
        '--software-version',
        '0.1.0-package-verify',
      ],
      { cwd: packageDir, env: setupEnv, timeoutMs: 60_000 },
    );
    if (setup.status !== 0) {
      throw new Error(`packaged setup failed: status=${setup.status} stderr=${tail(setup.stderr)}`);
    }
    if (setup.stderr.trim().length > 0) throw new Error(`packaged setup wrote to stderr: ${tail(setup.stderr)}`);
    if (!setup.stdout.includes('Setup 完成')) throw new Error('packaged setup did not print its completion summary');
    if (!/系统信任:\s+已跳过 — 已跳过系统信任检查与安装（--no-install-system-ca）/.test(setup.stdout)) {
      throw new Error('packaged setup must skip system trust checks/installation when --no-install-system-ca is passed');
    }
    if (setup.stdout.includes('系统信任:    已信任') || setup.stdout.includes('系统信任:    已安装')) {
      throw new Error('packaged setup must not report trusted/installed when system trust is skipped');
    }
    if (setupCenter.heartbeats.length !== 0) throw new Error('packaged setup must not start the connector service');
    const connectors = [...setupCenter.connectors.values()];
    if (connectors.length !== 1) throw new Error(`packaged setup should create one connector, got ${connectors.length}`);
    const connector = connectors[0];
    const alice = setupCenter.userByUsername('alice');
    if (!alice || connector.owner.user_id !== alice.user_id) throw new Error('packaged setup created a connector with the wrong owner');
    for (const secret of [setupPat, connector.credential, 'BEGIN PRIVATE KEY', 'BEGIN RSA PRIVATE KEY']) {
      if (setup.stdout.includes(secret) || setup.stderr.includes(secret)) throw new Error('packaged setup output leaked a secret');
    }

    const configPath = join(installDir, 'connector.json');
    const patOut = join(installDir, 'secrets', 'pat.txt');
    const caOut = join(installDir, 'secrets', 'ca.crt');
    const tlsCert = join(installDir, 'secrets', 'tls.crt');
    const tlsKey = join(installDir, 'secrets', 'tls.key');
    for (const file of [configPath, patOut, caOut, tlsCert, tlsKey]) {
      if (!existsSync(file)) throw new Error(`packaged setup did not write ${file}`);
      if ((statSync(file).mode & 0o777) !== 0o600) throw new Error(`packaged setup output ${basename(file)} is not 0600`);
    }
    if (existsSync(join(installDir, 'skills'))) {
      throw new Error('packaged setup must not install skills or keep a legacy <install-dir>/skills directory');
    }
    if (readFileSync(patOut, 'utf8').trim() !== setupPat) throw new Error('packaged setup PAT file does not match the center-issued PAT');
    const rawConfigText = readFileSync(configPath, 'utf8');
    if (rawConfigText.includes(setupPat) || rawConfigText.includes('fspat_')) throw new Error('connector.json must not contain the PAT');
    const cfg = loadConfig(configPath);
    if (cfg.connector_id !== connector.connector_id || cfg.credential !== connector.credential) {
      throw new Error('generated connector.json does not match the center-created connector');
    }
    if (cfg.center_url !== setupCenter.url || cfg.listen_port !== port || cfg.mcp_listen_port !== mcpPort || cfg.software_version !== '0.1.0-package-verify') {
      throw new Error('generated connector.json does not reflect the setup options');
    }
    log('[linux] non-interactive setup ok (0600 artifacts, PAT file, generated config loads; no secret output)');

    setupServer = startServer(wrapper, ['serve', '--config', configPath], { cwd: packageDir, env });
    await waitFor(
      () => setupCenter.heartbeats.length >= 1 && setupServer!.stdout().includes('connector listening'),
      10_000,
      'packaged serve with setup-generated config',
    );
    const hb = setupCenter.heartbeats[0];
    if (hb.connector_id !== connector.connector_id) throw new Error('heartbeat used the wrong connector id');
    if (hb.json?.fetch_url !== fetchUrlFromOrigin(cfg.public_fetch_origin)) throw new Error('heartbeat fetch_url does not match connector.json');

    const setupDataDir = join(setupBase, 'ingest files');
    mkdirSync(setupDataDir, { recursive: true });
    const setupSource = join(setupDataDir, 'hello setup.md');
    const setupContent = `setup generated config ingest\n${SETUP_CONTENT_MARKER}\n`;
    writeFileSync(setupSource, setupContent);
    const setupRequest = join(setupDataDir, 'request.json');
    writeFileSync(
      setupRequest,
      JSON.stringify({
        schema_version: '1',
        project: { name: 'packaged-setup-project', summary: 'Ingested through a setup-generated config', tags: ['pkg', 'setup'] },
        files: [
          {
            path: 'docs/hello-setup.md',
            local_disk_path: setupSource,
            summary: 'Setup verification doc',
            content_hash: sha256File(setupSource),
            classification: 'L1',
          },
        ],
      }),
    );
    const setupIngest = await runCapture(
      wrapper,
      ['ingest', '--config', configPath, '--request', setupRequest, '--pat-file', patOut],
      { cwd: packageDir, env },
    );
    if (setupIngest.status !== 0) throw new Error(`packaged ingest with setup config failed: status=${setupIngest.status} ${tail(setupIngest.stderr)}`);
    const setupIngestJson = JSON.parse(setupIngest.stdout) as any;
    if (setupIngestJson.status !== 'created') throw new Error(`expected created from setup config ingest, got ${tail(setupIngest.stdout)}`);
    if (setupCenter.ingests.length !== 1) throw new Error(`fake setup center received ${setupCenter.ingests.length} ingests`);
    if (setupCenter.ingests[0].connector_id !== connector.connector_id || setupCenter.ingests[0].pat !== setupPat) {
      throw new Error('packaged ingest did not use the setup connector/PAT');
    }
    for (const secret of [setupPat, connector.credential, SETUP_CONTENT_MARKER]) {
      if (setupIngest.stdout.includes(secret) || setupIngest.stderr.includes(secret)) throw new Error('packaged ingest output leaked a secret');
    }

    const exitCode = await setupServer.stop();
    if (exitCode !== 0) throw new Error(`packaged serve (setup config) did not exit cleanly: ${String(exitCode)}`);
    verifyServerLogs('setup-config', setupServer.stdout(), setupServer.stderr(), [setupPat, connector.credential, SETUP_CONTENT_MARKER]);
    setupServer = undefined;
    log('[linux] setup-generated config: serve + heartbeat + ingest + graceful stop + log hygiene ok');
  } finally {
    if (setupServer) await setupServer.kill();
    await setupCenter.stop();
    removeDir(setupBase);
  }

  // --- Ticket redemption + fetch lifecycle against the protocol fake center
  const fetchBase = makeTempDir('pkgverify-fetch-');
  const center = new FakeCenter({ certs, credential: PKG_CREDENTIAL, pats: [PKG_PAT] });
  let fetchServer: RunningServer | undefined;
  try {
    await center.start();
    const port = await getFreePort('127.0.0.1');
    const mcpPort = await getDistinctFreePort([port]);
    const configDir = join(fetchBase, 'config dir with spaces');
    mkdirSync(configDir, { recursive: true });
    const storageDir = join(fetchBase, 'storage dir');
    mkdirSync(storageDir, { recursive: true });
    const configPath = join(configDir, 'connector config.json');
    const config = {
      connector_id: '99999999-8888-4777-8666-555555555555',
      credential: PKG_CREDENTIAL,
      center_url: center.url,
      ca_cert_file: certs.caCert,
      listen_host: '127.0.0.1',
      listen_port: port,
      mcp_listen_port: mcpPort,
      tls_cert_file: certs.connectorCert,
      tls_key_file: certs.connectorKey,
      public_fetch_origin: `https://127.0.0.1:${port}`,
      storage_dir: storageDir,
      allowed_origins: ['https://web.test'],
      software_version: pkg.version,
      heartbeat_interval_ms: 120,
    };
    writeFileSync(configPath, JSON.stringify(config, null, 2), { mode: 0o600 });

    const dataDir = join(fetchBase, 'data');
    mkdirSync(dataDir, { recursive: true });
    const sourcePath = join(dataDir, 'hello.md');
    const content = `packaged connector verification content\n${CONTENT_MARKER}\n`;
    writeFileSync(sourcePath, content);
    const requestPath = join(fetchBase, 'request.json');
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
            content_hash: sha256File(sourcePath),
            classification: 'L1',
          },
        ],
      }),
    );

    fetchServer = startServer(wrapper, ['serve', '--config', configPath], { cwd: packageDir, env });
    await waitFor(
      () => center.heartbeatRequests().length >= 1 && fetchServer!.stdout().includes('connector listening'),
      10_000,
      'packaged server heartbeat + listening log',
    );
    log(`[linux] packaged server listening on 127.0.0.1:${port} (bundled runtime) and heartbeat accepted`);

    const ingestEnv = cleanEnv({ FEEDSTOCK_PAT: PKG_PAT });
    const ingest1 = await runCapture(wrapper, ['ingest', '--config', configPath, '--request', requestPath], {
      cwd: packageDir,
      env: ingestEnv,
    });
    if (ingest1.status !== 0) throw new Error(`packaged ingest failed: ${ingest1.status} ${tail(ingest1.stderr)}`);
    const result1 = JSON.parse(ingest1.stdout) as any;
    if (result1.status !== 'created') throw new Error(`expected created, got ${tail(ingest1.stdout)}`);
    if (result1.snapshot_hash !== center.projects.get('packaged-project')?.snapshot_hash) {
      throw new Error('ingest result snapshot_hash does not match the center state');
    }
    if (ingest1.stdout.includes(PKG_PAT) || ingest1.stdout.includes(PKG_CREDENTIAL)) throw new Error('CLI output leaked a secret');
    const ingest2 = await runCapture(wrapper, ['ingest', '--config', configPath, '--request', requestPath], {
      cwd: packageDir,
      env: ingestEnv,
    });
    if (ingest2.status !== 0 || (JSON.parse(ingest2.stdout) as any).status !== 'unchanged') {
      throw new Error(`packaged re-ingest should be unchanged: ${tail(ingest2.stdout)} ${tail(ingest2.stderr)}`);
    }
    log('[linux] packaged CLI ingest created + unchanged ok');

    const project = center.projects.get('packaged-project')!;
    const file = project.current.get('docs/hello.md')!;
    center.registerTicket({
      ticket: TICKET,
      file_id: file.file_id,
      project_name: 'packaged-project',
      project_id: project.project_id,
      path: 'docs/hello.md',
      content_hash: file.content_hash,
    });
    const fetched = await httpsRequest(`https://127.0.0.1:${port}/v1/files/content?file_id=${file.file_id}`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${TICKET}`, Origin: 'https://web.test' },
      ca: readFileSync(certs.caCert),
    });
    if (fetched.status !== 200) throw new Error(`packaged fetch failed: ${fetched.status} ${tail(fetched.text)}`);
    if (fetched.text !== content) throw new Error('packaged fetch returned different bytes');
    if (headerValue(fetched.headers, 'x-feedstock-content-hash') !== sha256File(sourcePath)) {
      throw new Error('packaged fetch content hash header mismatch');
    }
    if (headerValue(fetched.headers, 'access-control-allow-origin') !== 'https://web.test') {
      throw new Error('packaged fetch CORS header missing');
    }
    if (center.tickets.get(TICKET)?.used !== true) throw new Error('ticket was not redeemed');
    log('[linux] packaged ticket redemption + streaming fetch ok (bytes and headers match)');

    const exitCode = await fetchServer.stop();
    if (exitCode !== 0) throw new Error(`packaged server did not exit cleanly: ${String(exitCode)} (stderr: ${tail(fetchServer.stderr())})`);
    verifyServerLogs('fetch', fetchServer.stdout(), fetchServer.stderr(), [PKG_PAT, PKG_CREDENTIAL, TICKET, CONTENT_MARKER]);
    fetchServer = undefined;
    log('[linux] graceful shutdown + JSON log hygiene ok');
  } finally {
    if (fetchServer) await fetchServer.kill();
    await center.stop();
    removeDir(fetchBase);
  }

  // --- Standalone installer lifecycle: top-level install-connector.sh -> app/data/connector.sh/install.env,
  //     global CLI + current instance pointer, background start/stop/restart, upgrade preserving data/, uninstall.
  const installerBase = makeTempDir('pkgverify-installer-');
  const installerCenter = new FakeSetupCenter({ certs });
  let installerInstallDir = '';
  let installerPid = 0;
  try {
    await installerCenter.start();
    const installerPat = installerCenter.mintPat('alice', 'package-installer-verify');
    const home = join(installerBase, 'home');
    const xdg = join(home, '.config');
    const cliDir = join(home, '.local', 'bin');
    mkdirSync(cliDir, { recursive: true });
    const patFile = join(installerBase, 'alice pat.txt');
    writeFileSync(patFile, `${installerPat}\n`, { mode: 0o600 });
    const installDir = join(installerBase, 'install dir with spaces');
    installerInstallDir = installDir;
    const dataDir = join(installDir, 'data');
    const port = await getFreePort('127.0.0.1');
    const mcpPort = await getDistinctFreePort([port]);
    const caFingerprint = certificateFingerprint(readFileSync(certs.caCert, 'utf8'));
    const installerEnv = cleanEnv({
      HOME: home,
      XDG_CONFIG_HOME: xdg,
      PATH: `${cliDir}:${process.env.PATH ?? ''}`,
      // 隔离 fake root：即使 --no-trust-system-ca 回归或未来默认行为变化，也不触碰宿主信任。
      CONNECTOR_CA_TRUST_ROOT: join(installerBase, 'fake-trust-root'),
    });
    const cli = join(cliDir, 'feedstock-connector');
    const control = join(installDir, 'connector.sh');
    const pidFile = join(installDir, '.run', 'connector.pid');
    const pointer = join(xdg, 'feedstock-connector', 'current');

    const installRes = await runCapture(
      'bash',
      [
        installer,
        '--non-interactive',
        '--install-dir',
        installDir,
        '--port',
        String(port),
        '--mcp-port',
        String(mcpPort),
        '--no-trust-system-ca',
        '--cli-dir',
        cliDir,
        '--',
        '--center-url',
        installerCenter.url,
        '--ca-fingerprint',
        caFingerprint,
        '--pat-file',
        patFile,
        '--listen-host',
        '127.0.0.1',
        '--software-version',
        '0.1.0-package-verify',
      ],
      { cwd: installerBase, env: installerEnv, timeoutMs: 120_000 },
    );
    if (installRes.status !== 0) {
      throw new Error(`packaged installer failed: status=${installRes.status} stderr=${tail(installRes.stderr)} stdout=${tail(installRes.stdout)}`);
    }
    const installOut = `${installRes.stdout}\n${installRes.stderr}`;
    if (!installOut.includes('系统信任') || !installOut.includes('跳过') || !installOut.includes('--no-trust-system-ca')) {
      throw new Error('packaged installer must report skipped system trust when --no-trust-system-ca is passed');
    }
    for (const secret of [installerPat, 'fspat_', 'BEGIN PRIVATE KEY', 'BEGIN RSA PRIVATE KEY']) {
      if (installRes.stdout.includes(secret) || installRes.stderr.includes(secret)) {
        throw new Error('packaged installer output leaked a secret');
      }
    }
    for (const rel of [
      'app/dist/server.js',
      'app/dist/cli.js',
      'app/dist/instance.js',
      'app/runtime/bin/node',
      'app/bin/feedstock-connector',
      'app/docs/connector.md',
      'app/config.example.json',
      'data/connector.json',
      'data/secrets/pat.txt',
      'connector.sh',
      'install.env',
    ]) {
      if (!existsSync(join(installDir, rel))) throw new Error(`packaged installer layout missing ${rel}`);
    }
    if ((statSync(control).mode & 0o111) === 0) throw new Error('installer connector.sh is not executable');
    const envText = readFileSync(join(installDir, 'install.env'), 'utf8');
    for (const needle of [
      'INSTALL_FORMAT=1',
      'INSTALL_KIND=standalone',
      `CONNECTOR_PORT=${port}`,
      `MCP_PORT=${mcpPort}`,
      `SOURCE_VERSION=${info.release_version}`,
      `SOURCE_APP_VERSION=${pkg.version}`,
      `GLOBAL_CLI_PATH=${cli}`,
      'CA_TRUST_STATE=skipped',
    ]) {
      if (!envText.includes(needle)) throw new Error(`installer install.env missing ${needle}`);
    }
    if (!existsSync(cli)) throw new Error('installer did not install the global CLI');
    if (!readFileSync(cli, 'utf8').includes('# feedstock-connector-managed: v1')) {
      throw new Error('installed global CLI is missing the ownership marker');
    }
    const installedCliDir = dirname(cli);
    const installedDownload = join(installedCliDir, 'feedstock-connector-download');
    const installedIngest = join(installedCliDir, 'feedstock-connector-ingest');
    for (const tool of [installedDownload, installedIngest]) {
      if (!existsSync(tool)) throw new Error(`installer did not install agent tool ${tool}`);
      if ((statSync(tool).mode & 0o111) === 0) throw new Error(`installed agent tool is not executable: ${tool}`);
    }
    if (!existsSync(pointer) || readFileSync(pointer, 'utf8').trim() !== installDir) {
      throw new Error('installer did not update the current instance pointer');
    }
    if (!existsSync(pidFile)) throw new Error('installer did not start the background connector (missing pid file)');
    installerPid = Number(readFileSync(pidFile, 'utf8').trim());
    if (!Number.isInteger(installerPid) || installerPid <= 1) {
      throw new Error(`installer wrote an invalid pid: ${String(installerPid)}`);
    }
    await waitFor(() => installerCenter.heartbeats.length >= 1, 10_000, 'installer-started connector heartbeat');
    log('[linux] installer layout ok (app/data/connector.sh/install.env, global CLI, current pointer, background pid)');

    const statusRes = await runCapture(cli, ['status', '--json'], { cwd: installerBase, env: installerEnv });
    if (statusRes.status !== 0) {
      throw new Error(`installer status --json failed: status=${statusRes.status} stderr=${tail(statusRes.stderr)}`);
    }
    let installerStatus: any;
    try {
      installerStatus = JSON.parse(statusRes.stdout);
    } catch {
      throw new Error(`installer status --json did not print JSON: ${tail(statusRes.stdout)}`);
    }
    if (
      installerStatus.install_kind !== 'standalone' ||
      installerStatus.install_dir !== installDir ||
      installerStatus.config_path !== join(dataDir, 'connector.json') ||
      installerStatus.pat_file !== join(dataDir, 'secrets', 'pat.txt') ||
      installerStatus.center_url !== installerCenter.url ||
      installerStatus.process_state !== 'running' ||
      installerStatus.online !== true ||
      installerStatus.control_entry !== control
    ) {
      throw new Error(`installer status --json unexpected: ${tail(statusRes.stdout)}`);
    }
    for (const secret of [installerPat, 'fspat_', 'fsc_']) {
      if (statusRes.stdout.includes(secret) || statusRes.stderr.includes(secret)) {
        throw new Error('installer status output leaked a secret');
      }
    }
    const infoRes = await runCapture(cli, ['info', '--json'], { cwd: installerBase, env: installerEnv });
    if (infoRes.status !== 0) {
      throw new Error(`installer info --json failed: status=${infoRes.status} stderr=${tail(infoRes.stderr)}`);
    }
    const installerInfo = JSON.parse(infoRes.stdout) as any;
    if (
      installerInfo.install_kind !== 'standalone' ||
      installerInfo.source_version !== info.release_version ||
      installerInfo.mcp_url !== `http://127.0.0.1:${mcpPort}/mcp`
    ) {
      throw new Error(`installer info --json unexpected: ${tail(infoRes.stdout)}`);
    }
    log('[linux] installer status/info --json ok (running, online true, no secrets)');

    // stop/start/restart through the global CLI must keep data/.
    const stopRes = await runCapture(cli, ['stop'], { cwd: installerBase, env: installerEnv });
    if (stopRes.status !== 0) throw new Error(`installer stop failed: status=${stopRes.status} ${tail(stopRes.stderr)}`);
    if (!existsSync(join(dataDir, 'connector.json'))) throw new Error('installer stop removed data/connector.json');
    if (existsSync(pidFile)) throw new Error('installer stop left a stale pid file');
    const stoppedStatus = await runCapture(cli, ['status', '--json'], { cwd: installerBase, env: installerEnv });
    if (stoppedStatus.status !== 0 || (JSON.parse(stoppedStatus.stdout) as any).process_state !== 'stopped') {
      throw new Error(`installer status after stop unexpected: ${tail(stoppedStatus.stdout)} ${tail(stoppedStatus.stderr)}`);
    }
    const hbBeforeStart = installerCenter.heartbeats.length;
    const startRes = await runCapture(cli, ['start'], { cwd: installerBase, env: installerEnv });
    if (startRes.status !== 0) throw new Error(`installer start failed: status=${startRes.status} ${tail(startRes.stderr)}`);
    await waitFor(() => installerCenter.heartbeats.length > hbBeforeStart, 10_000, 'heartbeat after installer start');
    const pidAfterStart = Number(readFileSync(pidFile, 'utf8').trim());
    if (!Number.isInteger(pidAfterStart) || pidAfterStart <= 1 || pidAfterStart === installerPid) {
      throw new Error('installer start did not launch a new background process');
    }
    const restartRes = await runCapture(cli, ['restart'], { cwd: installerBase, env: installerEnv });
    if (restartRes.status !== 0) throw new Error(`installer restart failed: status=${restartRes.status} ${tail(restartRes.stderr)}`);
    const pidAfterRestart = Number(readFileSync(pidFile, 'utf8').trim());
    if (!Number.isInteger(pidAfterRestart) || pidAfterRestart <= 1 || pidAfterRestart === pidAfterStart) {
      throw new Error('installer restart did not replace the connector process');
    }
    installerPid = pidAfterRestart;
    if (!existsSync(join(dataDir, 'connector.json')) || !existsSync(join(dataDir, 'secrets', 'pat.txt'))) {
      throw new Error('installer restart removed data/ files');
    }
    log('[linux] installer stop/start/restart ok (pid/log lifecycle; data/ preserved)');

    // Upgrade in place: data/ is retained, legacy skills directories are removed, config is not regenerated.
    const configBefore = readFileSync(join(dataDir, 'connector.json'), 'utf8');
    const connectorsBefore = installerCenter.connectors.size;
    const pidBeforeUpgrade = installerPid;
    mkdirSync(join(installDir, 'skills', 'legacy'), { recursive: true });
    writeFileSync(join(installDir, 'skills', 'legacy', 'SKILL.md'), 'legacy skill\n');
    mkdirSync(join(dataDir, 'skills', 'legacy'), { recursive: true });
    writeFileSync(join(dataDir, 'skills', 'legacy', 'SKILL.md'), 'legacy skill\n');
    const hbBeforeUpgrade = installerCenter.heartbeats.length;
    const upgradeRes = await runCapture('bash', [installer, '--non-interactive', '--install-dir', installDir, '--no-trust-system-ca'], {
      cwd: installerBase,
      env: installerEnv,
      timeoutMs: 120_000,
    });
    if (upgradeRes.status !== 0) {
      throw new Error(`packaged installer upgrade failed: status=${upgradeRes.status} stderr=${tail(upgradeRes.stderr)} stdout=${tail(upgradeRes.stdout)}`);
    }
    if (readFileSync(join(dataDir, 'connector.json'), 'utf8') !== configBefore) {
      throw new Error('installer upgrade changed data/connector.json instead of reusing the existing config');
    }
    if (!readFileSync(join(installDir, 'install.env'), 'utf8').includes(`MCP_PORT=${mcpPort}`)) {
      throw new Error('installer upgrade did not preserve MCP_PORT in install.env');
    }
    if (existsSync(join(installDir, 'skills')) || existsSync(join(dataDir, 'skills'))) {
      throw new Error('installer upgrade kept legacy skills directories');
    }
    if (installerCenter.connectors.size !== connectorsBefore) throw new Error('installer upgrade created a new connector');
    const pidAfterUpgrade = Number(readFileSync(pidFile, 'utf8').trim());
    if (!Number.isInteger(pidAfterUpgrade) || pidAfterUpgrade <= 1 || pidAfterUpgrade === pidBeforeUpgrade) {
      throw new Error('installer upgrade did not restart the background connector');
    }
    installerPid = pidAfterUpgrade;
    await waitFor(() => installerCenter.heartbeats.length > hbBeforeUpgrade, 10_000, 'heartbeat after installer upgrade');
    const upgradeStatus = await runCapture(cli, ['status', '--json'], { cwd: installerBase, env: installerEnv });
    if (upgradeStatus.status !== 0 || (JSON.parse(upgradeStatus.stdout) as any).process_state !== 'running') {
      throw new Error(`installer status after upgrade unexpected: ${tail(upgradeStatus.stdout)} ${tail(upgradeStatus.stderr)}`);
    }
    log('[linux] installer upgrade ok (data/ retained, connector reused, legacy skills dirs removed)');

    // Uninstall defaults to keeping data/ and removes the app, control entry, global CLI and pointer.
    const uninstallRes = await runCapture(cli, ['uninstall', '--yes'], { cwd: installerBase, env: installerEnv, timeoutMs: 60_000 });
    if (uninstallRes.status !== 0) {
      throw new Error(`installer uninstall failed: status=${uninstallRes.status} stderr=${tail(uninstallRes.stderr)} stdout=${tail(uninstallRes.stdout)}`);
    }
    for (const rel of ['app', 'connector.sh', 'install.env', 'logs', '.run']) {
      if (existsSync(join(installDir, rel))) throw new Error(`installer uninstall left ${rel}`);
    }
    if (!existsSync(join(dataDir, 'connector.json')) || !existsSync(join(dataDir, 'secrets', 'pat.txt'))) {
      throw new Error('installer uninstall --yes did not preserve data/');
    }
    if (readdirSync(installDir).sort().join(',') !== 'data') {
      throw new Error(`installer uninstall left unexpected entries in ${installDir}`);
    }
    if (existsSync(cli) || existsSync(pointer)) {
      throw new Error('installer uninstall did not remove its global CLI and current pointer');
    }
    if (existsSync(installedDownload) || existsSync(installedIngest)) {
      throw new Error('installer uninstall did not remove its agent tools');
    }
    installerPid = 0;
    log('[linux] installer uninstall ok (data/ preserved; app/control entry/CLI/pointer removed)');
  } finally {
    if (installerPid > 1) {
      try {
        process.kill(installerPid, 'SIGTERM');
        await sleep(300);
        process.kill(installerPid, 'SIGKILL');
      } catch {
        // already stopped
      }
    }
    if (installerInstallDir) {
      try {
        const pidPath = join(installerInstallDir, '.run', 'connector.pid');
        if (existsSync(pidPath)) {
          const pid = Number(readFileSync(pidPath, 'utf8').trim());
          if (Number.isInteger(pid) && pid > 1) process.kill(pid, 'SIGKILL');
        }
      } catch {
        // already stopped
      }
    }
    await installerCenter.stop();
    removeDir(installerBase);
  }

  return {
    platform: 'linux',
    artifactPath: tarPath,
    packageDir,
    info,
    sharedDigests: collectSharedDigests(packageDir),
    crossCheck,
  };
}

// ---------------------------------------------------------------------------
// Windows package
// ---------------------------------------------------------------------------

function readZipEntries(zipPath: string): string[] {
  const script = [
    'import json, sys, zipfile',
    'with zipfile.ZipFile(sys.argv[1]) as zf:',
    '    bad = zf.testzip()',
    '    if bad:',
    '        raise SystemExit("corrupt zip member: " + bad)',
    '    print(json.dumps([i.filename for i in zf.infolist()]))',
  ].join('\n');
  const out = execFileSync('python3', ['-c', script, zipPath], { encoding: 'utf8', maxBuffer: 32 * 1024 * 1024 });
  const names = JSON.parse(out) as string[];
  for (const name of names) {
    if (name.startsWith('/') || name.includes('\\') || name.split('/').includes('..')) {
      throw new Error(`unsafe zip entry: ${name}`);
    }
  }
  return names;
}

function checkPeExecutable(path: string): void {
  const bytes = readFileSync(path);
  if (bytes.length < 10 * 1024 * 1024) throw new Error('runtime/node.exe is unexpectedly small');
  if (bytes[0] !== 0x4d || bytes[1] !== 0x5a) throw new Error('runtime/node.exe is not a PE executable (missing MZ header)');
  if (bytes.subarray(0, 4).toString('latin1') === '\x7fELF') throw new Error('runtime/node.exe is an ELF binary, not a Windows PE binary');
  const peOffset = bytes.readUInt32LE(0x3c);
  if (peOffset + 4 > bytes.length || bytes.subarray(peOffset, peOffset + 4).toString('latin1') !== 'PE\0\0') {
    throw new Error('runtime/node.exe is not a valid PE executable (missing PE signature)');
  }
}

async function verifyWindows(zipPath: string): Promise<VerifyResult> {
  log(`[windows] artifact ${zipPath} (${statSync(zipPath).size} bytes, sha256 ${sha256File(zipPath)})`);
  const verifyRoot = join(distPackageDir, 'verify-windows');
  rmSync(verifyRoot, { recursive: true, force: true });
  mkdirSync(verifyRoot, { recursive: true });

  const entries = readZipEntries(zipPath);
  for (const entry of entries) {
    if (entry.split('/').includes('..')) throw new Error(`unsafe zip entry: ${entry}`);
  }
  const topLevel = new Set(entries.map((entry) => entry.split('/')[0]));
  if (topLevel.size !== 1) {
    throw new Error(`unexpected Windows zip layout: top-level ${[...topLevel].join(', ')}`);
  }
  const actualTop = [...topLevel][0];
  assertAllowedEntries(entries, 'Windows package');

  const extract = execFileSync('python3', ['-m', 'zipfile', '-e', zipPath, verifyRoot], { encoding: 'utf8' });
  void extract;
  const packageDir = join(verifyRoot, actualTop);
  if (!existsSync(packageDir)) throw new Error('extracted Windows package directory missing');
  const preliminaryInfo = JSON.parse(readFileSync(join(packageDir, 'BUILD-INFO.json'), 'utf8')) as { release_version?: string };
  const expectedTop = `feedstock-connector-${String(preliminaryInfo.release_version)}-windows-x64`;
  if (actualTop !== expectedTop) {
    throw new Error(`unexpected Windows zip layout: top-level ${actualTop} (expected ${expectedTop})`);
  }
  const files = walkFiles(packageDir);
  assertAllowedEntries(files, 'Windows package');
  assertRequiredEntries(packageDir, WINDOWS_REQUIRED, 'Windows package');
  scanPackageLeaks(packageDir, 'Windows package');
  verifyExampleConfig(packageDir, 'Windows package');
  log(`[windows] layout ok (${files.length} files; no tests, dependencies, secrets or host paths)`);

  const { info, crossCheck } = verifyBuildInfo(packageDir, 'windows', 'Windows package');
  for (const note of crossCheck) log(`[windows] runtime checksum: ${note}`);
  log(`[windows] BUILD-INFO ok (node ${info.node_version}, commit ${String(info.commit).slice(0, 12)}, ${Object.keys(info.files).length} file hashes)`);

  const nodeExe = join(packageDir, 'runtime', 'node.exe');
  if (sha256File(nodeExe) !== info.runtime.binary_sha256) throw new Error('Windows runtime/node.exe hash mismatch');
  checkPeExecutable(nodeExe);
  log(`[windows] bundled runtime/node.exe is a Windows PE executable matching BUILD-INFO (${info.runtime.binary_sha256.slice(0, 12)}...)`);

  // --- encodings, control entry, global CLI, tray and install/uninstall content
  const skillEntries = files.filter((rel) => rel.split('/').includes('skills'));
  if (skillEntries.length > 0) {
    throw new Error(`Windows package must not contain skills/ (found ${skillEntries.slice(0, 3).join(', ')})`);
  }
  const windowsEntry = (name: string): { raw: string; text: string; hasBom: boolean } => {
    const raw = readFileSync(join(packageDir, name), 'utf8');
    const hasBom = raw.startsWith('\uFEFF');
    return { raw, text: hasBom ? raw.slice(1) : raw, hasBom };
  };
  for (const name of [...WINDOWS_EXTRA_ENTRIES, 'feedstock-connector.cmd', 'feedstock-connector.ps1']) {
    const { raw, text, hasBom } = windowsEntry(name);
    if (/[\x00-\x08\x0b\x0c\x0e-\x1f]/.test(raw)) {
      throw new Error(`Windows ${name} contains C0 control characters other than TAB/CR/LF`);
    }
    if (!raw.includes('\r\n') || /[\r\n]/.test(raw.replace(/\r\n/g, ''))) {
      throw new Error(`Windows ${name} must use CRLF line endings only`);
    }
    if (name.endsWith('.cmd')) {
      if (/[^\x00-\x7F]/.test(raw)) throw new Error(`Windows ${name} (.cmd) must be ASCII-only`);
      if (hasBom) throw new Error(`Windows ${name} (.cmd) must not carry a UTF-8 BOM`);
      continue;
    }
    if (WINDOWS_BOM_ENTRIES.includes(name)) {
      if (!hasBom) throw new Error(`Windows ${name} must keep its UTF-8 BOM for PowerShell 5.1`);
      if (!/[^\x00-\x7F]/.test(text)) throw new Error(`Windows ${name} should contain the Chinese messages that need the BOM`);
    } else {
      if (hasBom) throw new Error(`Windows ${name} should not carry a UTF-8 BOM`);
      if (/[^\x00-\x7F]/.test(text)) throw new Error(`Windows ${name} contains non-ASCII text without a BOM`);
    }
  }

  for (const name of WINDOWS_BINARY_ENTRIES) {
    const file = join(packageDir, name);
    if (!existsSync(file)) throw new Error(`Windows package missing ${name}`);
    const buf = readFileSync(file);
    if (name.endsWith('.ico') && (buf.length < 6 || buf.readUInt16LE(0) !== 0 || buf.readUInt16LE(2) !== 1 || buf.readUInt16LE(4) === 0)) {
      throw new Error(`Windows ${name} is not a valid multi-icon ICO file`);
    }
  }

  const cmd = windowsEntry('feedstock-connector.cmd').text;
  for (const required of [
    '%~dp0',
    'runtime\\node.exe',
    'bin\\feedstock-connector.cjs',
    '"%NODE%" "%LAUNCHER%" %*',
    'set "RC=%ERRORLEVEL%"',
    'exit /b %RC%',
    'bundled node runtime not found',
  ]) {
    if (!cmd.includes(required)) throw new Error(`Windows feedstock-connector.cmd missing ${required}`);
  }
  const ps1 = windowsEntry('feedstock-connector.ps1').text;
  for (const required of [
    '$PSScriptRoot',
    'Test-Path -LiteralPath',
    'runtime\\node.exe',
    'bin\\feedstock-connector.cjs',
    '@args',
    'exit $LASTEXITCODE',
  ]) {
    if (!ps1.includes(required)) throw new Error(`Windows feedstock-connector.ps1 missing ${required}`);
  }
  const connectorCmd = windowsEntry('connector.cmd').text;
  for (const required of [
    '%~dp0connector.ps1',
    '%*',
    'set "RC=%ERRORLEVEL%"',
    'exit /b %RC%',
    'powershell.exe',
    '-ExecutionPolicy Bypass',
  ]) {
    if (!connectorCmd.includes(required)) throw new Error(`Windows connector.cmd missing ${required}`);
  }
  const connectorPs1 = windowsEntry('connector.ps1').text;
  for (const required of [
    'feedstock 连接器实例控制入口',
    'connector.cmd',
    'uninstall-connector-windows.ps1',
    '-PurgeData',
    '-Yes',
    'dist\\instance.js',
    'app\\runtime\\node.exe',
    'connector.pid',
    'tray.pid',
    'Win32_Process',
    'Invoke-Ca',
    'ca download',
    'ca trust',
    'CurrentUser\\Root',
    'LocalMachine\\Root',
    'certutil.exe',
    '--yes',
  ]) {
    if (!connectorPs1.includes(required)) throw new Error(`Windows connector.ps1 missing ${required}`);
  }
  for (const forbidden of ['New-Service', 'Start-Service', 'sc.exe', '--volumes']) {
    if (connectorPs1.includes(forbidden)) throw new Error(`Windows connector.ps1 must not contain ${forbidden} (no Windows Service, no data volume removal)`);
  }
  const cliCmd = windowsEntry('feedstock-connector-cli.cmd');
  if (cliCmd.text.split(/\r\n/)[1] !== 'rem feedstock-connector-managed: v1') {
    throw new Error('Windows feedstock-connector-cli.cmd must carry the project marker on line 2');
  }
  for (const required of ['%~dp0feedstock-connector-cli.ps1', '%*', 'exit /b', 'powershell.exe']) {
    if (!cliCmd.text.includes(required)) throw new Error(`Windows feedstock-connector-cli.cmd missing ${required}`);
  }
  if (cliCmd.text.includes('@FEEDSTOCK_CONNECTOR_VERSION@')) {
    throw new Error('Windows feedstock-connector-cli.cmd must not contain the version placeholder');
  }
  const cliPs1 = windowsEntry('feedstock-connector-cli.ps1');
  if (cliPs1.text.split(/\r\n/)[0] !== '# feedstock-connector-managed: v1') {
    throw new Error('Windows feedstock-connector-cli.ps1 must carry the project marker on line 1');
  }
  if (!cliPs1.text.includes('rem feedstock-connector-managed: v1')) {
    throw new Error('Windows feedstock-connector-cli.ps1 must keep the rem marker substring for ownership checks');
  }
  if (cliPs1.text.split('@FEEDSTOCK_CONNECTOR_VERSION@').length - 1 !== 1) {
    throw new Error('Windows feedstock-connector-cli.ps1 must contain exactly one @FEEDSTOCK_CONNECTOR_VERSION@ placeholder');
  }
  for (const required of [
    'feedstock-connector.cmd',
    'LOCALAPPDATA',
    'current',
    'INSTALL_KIND',
    'connector.cmd',
    '--home',
    '--json',
    'ca',
    'ca download',
    'ca trust',
    'use',
    'uninstall',
    'feedstock-connector-download.exe',
    'feedstock-connector-ingest.exe',
  ]) {
    if (!cliPs1.text.includes(required)) throw new Error(`Windows feedstock-connector-cli.ps1 missing ${required}`);
  }
  const trayCmd = windowsEntry('feedstock-connector-tray.cmd').text;
  for (const required of [
    '%~dp0',
    'feedstock-connector-tray.ps1',
    'powershell.exe',
    '-ExecutionPolicy Bypass',
    '-WindowStyle Hidden',
  ]) {
    if (!trayCmd.includes(required)) throw new Error(`Windows feedstock-connector-tray.cmd missing ${required}`);
  }
  const trayPs1 = windowsEntry('feedstock-connector-tray.ps1').text;
  for (const required of [
    'System.Windows.Forms.NotifyIcon',
    'Application]::Run',
    'runtime\\node.exe',
    'dist\\server.js',
    'connector.json',
    'Start-Process',
    'ShowBalloonTip',
    'Start with Windows',
    'Copy MCP server info',
    'NotifyStarted',
    'Get-McpEndpoint',
    'SetDataObject',
    'feedstock-connector.ico',
    'WScript.Shell',
  ]) {
    if (!trayPs1.includes(required)) throw new Error(`Windows feedstock-connector-tray.ps1 missing ${required}`);
  }
  const installCmd = windowsEntry('install-connector-windows.cmd').text;
  for (const required of ['%~dp0', 'install-connector-windows.ps1', 'powershell.exe', '-ExecutionPolicy Bypass', '%*']) {
    if (!installCmd.includes(required)) throw new Error(`Windows install-connector-windows.cmd missing ${required}`);
  }
  const installPs1 = windowsEntry('install-connector-windows.ps1').text;
  for (const required of [
    'LOCALAPPDATA',
    'BUILD-INFO.json',
    'install.env',
    'install-info.txt',
    '--install-dir',
    'WScript.Shell',
    'Startup',
    'feedstock-connector-tray.ps1',
    '[switch]$Start',
    '-NotifyStarted',
    '$NoPrompt',
    '立即启动',
    'Show-InstallCompleteDialog',
    'Show-InstallStatus',
    '当前安装/配置状态',
    '$Status',
    'feedstock-connector.ico',
    '[string]$CliDir',
    '[switch]$ForceCli',
    'Start with Windows',
    "Join-Path $InstallDir 'skills'",
    "Join-Path $InstallDir 'data\\skills'",
    'uninstall-connector-windows.ps1',
    'Uninstall feedstock connector.lnk',
    'InstallLocation',
    'UninstallString',
    'QuietUninstallString',
    "'INSTALL_FORMAT=1'",
    "'INSTALL_KIND=windows'",
    'INSTALL_DIR=',
    'APP_DIR=',
    'DATA_DIR=',
    'CONNECTOR_DATA_DIR=',
    'CONNECTOR_PORT=',
    'MCP_PORT=',
    '[string]$ListenPort',
    '[string]$McpPort',
    '--listen-port',
    '--mcp-port',
    'Test-PortAvailable',
    'setup 后回读 connector.json 校准实际端口',
    'CONNECTOR_MCP_PORT',
    '[switch]$TrustSystemCa',
    '[switch]$NoTrustSystemCa',
    'CONNECTOR_INSTALL_TRUST_CA',
    'CA_TRUST_STATE=',
    'CA_TRUST_STORE=',
    '--no-install-system-ca',
    'certutil.exe',
    'CurrentUser\\Root',
    'LocalMachine\\Root',
    'CONTROL_ENTRY=',
    'release_version',
    'SOURCE_VERSION=',
    'SOURCE_APP_VERSION=',
    'SOURCE_COMMIT=',
    'UPDATED_AT=',
    'GLOBAL_CLI_PATH=',
    'GLOBAL_CLI_HELPER=',
    'CLI_DIR=',
    'PATH_ENTRY_ADDED=',
    '9045',
    'feedstock-connector.cmd',
    'feedstock-connector-cli.ps1',
    'feedstock-connector-cli.cmd',
    'connector.cmd',
    'connector.ps1',
    'Microsoft\\WindowsApps',
    "OpenSubKey('Environment'",
    "SetValue('Path'",
    'GetValueKind',
    'ExpandString',
    'DoNotExpandEnvironmentNames',
    'icacls',
    'UTF8Encoding($false)',
    '@FEEDSTOCK_CONNECTOR_VERSION@',
    'rem feedstock-connector-managed: v1',
    '-CliDir',
    '-ForceCli',
    '清空并替换',
    'IsInputRedirected',
    'Read-Host',
    '重新打开终端',
    '-PurgeData',
    '-Yes',
  ]) {
    if (!installPs1.includes(required)) throw new Error(`Windows install-connector-windows.ps1 missing ${required}`);
  }
  for (const removed of [
    'Update-Skills',
    'FEEDSTOCK_CONNECTOR_SKIP_SKILLS',
    'SKILLS_DIR',
    '$SkillsDir',
    'setx',
    'New-Service',
    'Start-Service',
    'sc.exe',
    '--volumes',
  ]) {
    if (installPs1.includes(removed)) {
      throw new Error(`Windows install-connector-windows.ps1 must not contain ${removed} (no SKILL handling, no setx, no Windows Service)`);
    }
  }
  const uninstallCmd = windowsEntry('uninstall-connector-windows.cmd').text;
  for (const required of ['%~dp0', 'uninstall-connector-windows.ps1', 'powershell.exe', '-ExecutionPolicy Bypass', '%*']) {
    if (!uninstallCmd.includes(required)) throw new Error(`Windows uninstall-connector-windows.cmd missing ${required}`);
  }
  const uninstallPs1 = windowsEntry('uninstall-connector-windows.ps1').text;
  for (const required of [
    '$PurgeData',
    '[switch]$Yes',
    'Uninstall\\feedstock-connector',
    'feedstock-connector-tray.ps1',
    "Join-Path $InstallDir 'skills'",
    "Join-Path $InstallDir 'data\\skills'",
    'Startup',
    'Remove-Item',
    'IsInputRedirected',
    'Read-Host',
    '非交互模式卸载需要显式确认',
    '是否同时清除数据目录',
    '默认保留（不删除）',
    '清除数据目录？（默认保留）',
    '$PurgeData = $true',
    '$PurgeData = $false',
    'GLOBAL_CLI_PATH',
    'CLI_DIR',
    'PATH_ENTRY_ADDED',
    'rem feedstock-connector-managed: v1',
    'feedstock-connector.cmd',
    'feedstock-connector-cli.ps1',
    "'self'",
    "'other'",
    "'invalid'",
    "'missing'",
    '保留全局 CLI',
    '当前实例指针',
    'InstallLocation',
    'UninstallString',
    "OpenSubKey('Environment'",
    "SetValue('Path'",
    'GetValueKind',
    'ExpandString',
    'DoNotExpandEnvironmentNames',
    'Test-PathInsideDir',
    'Remove-PathSafe',
    'Test-ManagedCliFile',
    'Test-ShortcutOwnedByInstall',
    '保留非本安装',
    '数据目录已保留',
    '数据目录已删除',
  ]) {
    if (!uninstallPs1.includes(required)) throw new Error(`Windows uninstall-connector-windows.ps1 missing ${required}`);
  }
  for (const removed of [
    'SKILLS_DIR',
    'setx',
    'Update-Skills',
    'FEEDSTOCK_CONNECTOR_SKIP_SKILLS',
    'New-Service',
    'Start-Service',
    'sc.exe',
    '--volumes',
  ]) {
    if (uninstallPs1.includes(removed)) {
      throw new Error(`Windows uninstall-connector-windows.ps1 must not contain ${removed} (no SKILL handling, no setx, no Windows Service)`);
    }
  }
  const launcherPath = join(packageDir, 'bin', 'feedstock-connector.cjs');
  const launcherText = readFileSync(launcherPath, 'utf8');
  for (const required of [
    "require('node:child_process')",
    'spawn(',
    'dist/server.js',
    'dist/cli.js',
    "argv[0] === 'serve'",
    'process.execPath',
    'process.exit',
  ]) {
    if (!launcherText.includes(required)) throw new Error(`Windows launcher missing ${required}`);
  }
  const syntax = execFileSync(process.execPath, ['--check', launcherPath], { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });
  void syntax;
  log('[windows] control entry, global CLI, tray and install/uninstall scripts ok (encodings, markers, mappings, CRLF)');

  // --- launcher behavior cross-check with the host Node runtime (the shared dispatch layer only;
  //     this is not a Windows runtime test).
  const env = cleanEnv();
  const runLauncher = (args: string[]) => runCapture(process.execPath, [launcherPath, ...args], { cwd: packageDir, env });
  const help = await runLauncher(['--help']);
  if (help.status !== 0) throw new Error(`Windows launcher --help failed: status=${help.status} ${tail(help.stderr)}`);
  for (const word of ['setup', 'serve', 'ingest', info.release_version]) {
    if (!help.stdout.includes(word)) throw new Error(`Windows launcher --help missing ${word}`);
  }
  const version = await runLauncher(['--version']);
  if (version.status !== 0 || version.stdout.trim() !== `feedstock-connector ${info.release_version}`) {
    throw new Error(`Windows launcher --version failed: ${tail(version.stdout)} ${tail(version.stderr)}`);
  }
  const setupHelp = await runLauncher(['setup', '--help']);
  if (setupHelp.status !== 0 || !setupHelp.stdout.includes('--non-interactive') || !setupHelp.stdout.includes('--ca-fingerprint')) {
    throw new Error(`Windows launcher setup --help failed: status=${setupHelp.status} ${tail(setupHelp.stderr)}`);
  }
  const serveHelp = await runLauncher(['serve', '--help']);
  if (serveHelp.status !== 0 || !serveHelp.stdout.includes('serve --config')) {
    throw new Error(`Windows launcher serve --help failed: status=${serveHelp.status} ${tail(serveHelp.stderr)}`);
  }
  const ingestHelp = await runLauncher(['ingest', '--help']);
  if (ingestHelp.status !== 0 || !ingestHelp.stdout.includes('--request') || !ingestHelp.stdout.includes('--pat-file')) {
    throw new Error(`Windows launcher ingest --help failed: status=${ingestHelp.status} ${tail(ingestHelp.stderr)}`);
  }
  const unknown = await runLauncher(['definitely-not-a-command']);
  if (unknown.status !== 2) throw new Error(`Windows launcher unknown command should exit 2, got ${unknown.status}`);
  const badSetup = await runLauncher(['setup', '--bogus-option']);
  if (badSetup.status !== 2) throw new Error(`Windows launcher setup with an unknown option should exit 2, got ${badSetup.status}`);

  const spaceBase = makeTempDir('pkgverify-win-space-');
  try {
    const spaceDir = join(spaceBase, 'config dir with spaces');
    mkdirSync(spaceDir, { recursive: true });
    const missingConfig = join(spaceDir, 'missing connector.json');
    const serveMissing = await runLauncher(['serve', '--config', missingConfig]);
    if (serveMissing.status !== 2 || !/configuration file is missing or unreadable/.test(serveMissing.stderr)) {
      throw new Error(`Windows launcher config-reading check failed: status=${serveMissing.status} stderr=${tail(serveMissing.stderr)}`);
    }
  } finally {
    removeDir(spaceBase);
  }
  log('[windows] launcher cross-check with host Node ok (--help/--version/setup/serve/ingest, exit codes, paths with spaces)');

  for (const item of WINDOWS_SKIPPED_ON_LINUX) skip('windows', item);
  log('[windows] structure/hash/entry checks PASS; native Windows execution NOT verified on Linux (manual acceptance required)');

  return {
    platform: 'windows',
    artifactPath: zipPath,
    packageDir,
    info,
    sharedDigests: collectSharedDigests(packageDir),
    crossCheck,
  };
}

// ---------------------------------------------------------------------------
// Shared cross-package checks + CLI
// ---------------------------------------------------------------------------

function comparePackages(linux: VerifyResult, windows: VerifyResult): void {
  const linuxKeys = Object.keys(linux.sharedDigests).sort();
  const windowsKeys = Object.keys(windows.sharedDigests).sort();
  if (JSON.stringify(linuxKeys) !== JSON.stringify(windowsKeys)) {
    throw new Error('Linux and Windows packages ship different dist/docs/README/config file sets');
  }
  for (const rel of linuxKeys) {
    if (linux.sharedDigests[rel] !== windows.sharedDigests[rel]) {
      throw new Error(`Linux and Windows packages differ in shared file ${rel}`);
    }
  }
  if (linux.info.node_version !== windows.info.node_version) {
    throw new Error('Linux and Windows packages bundle different Node runtime versions');
  }
  log(`[cross] shared dist/docs/README/config identical across Linux and Windows (${linuxKeys.length} files); same Node runtime ${linux.info.node_version}`);
}

interface VerifyArgs {
  help: boolean;
  linuxOnly: boolean;
  windowsOnly: boolean;
  linuxTar?: string;
  windowsZip?: string;
}

function parseArgs(argv: string[]): VerifyArgs {
  const result: VerifyArgs = { help: false, linuxOnly: false, windowsOnly: false };
  for (const arg of argv) {
    if (arg === '--help' || arg === '-h') result.help = true;
    else if (arg === '--linux-only') result.linuxOnly = true;
    else if (arg === '--windows-only') result.windowsOnly = true;
    else if (arg.endsWith('.tar.gz')) {
      if (result.linuxTar !== undefined) throw new Error('multiple Linux tar.gz arguments given');
      result.linuxTar = resolve(arg);
    } else if (arg.endsWith('.zip')) {
      if (result.windowsZip !== undefined) throw new Error('multiple Windows zip arguments given');
      result.windowsZip = resolve(arg);
    } else {
      throw new Error(`unknown argument: ${arg}`);
    }
  }
  if (result.linuxOnly && result.windowsOnly) throw new Error('--linux-only and --windows-only are mutually exclusive');
  if (result.linuxOnly && result.windowsZip !== undefined) throw new Error('--linux-only does not accept a Windows zip');
  if (result.windowsOnly && result.linuxTar !== undefined) throw new Error('--windows-only does not accept a Linux tar.gz');
  return result;
}

function newestArtifact(pattern: RegExp): string | undefined {
  if (!existsSync(distPackageDir)) return undefined;
  const candidates = readdirSync(distPackageDir)
    .filter((name) => pattern.test(name))
    .map((name) => ({ name, mtime: statSync(join(distPackageDir, name)).mtimeMs }))
    .sort((a, b) => b.mtime - a.mtime);
  const preferred = candidates.find((c) => c.name.startsWith(`feedstock-connector-${pkg.version}-`));
  const chosen = preferred ?? candidates[0];
  return chosen ? join(distPackageDir, chosen.name) : undefined;
}

async function main(): Promise<void> {
  const args = parseArgs(process.argv.slice(2));
  if (args.help) {
    console.log(USAGE);
    return;
  }

  let linuxTarget = args.linuxTar;
  let windowsTarget = args.windowsZip;
  let wantLinux = true;
  let wantWindows = true;
  const explicitPaths = linuxTarget !== undefined || windowsTarget !== undefined;
  if (args.linuxOnly) {
    wantLinux = true;
    wantWindows = false;
  } else if (args.windowsOnly) {
    wantLinux = false;
    wantWindows = true;
  } else if (explicitPaths) {
    wantLinux = linuxTarget !== undefined;
    wantWindows = windowsTarget !== undefined;
  }
  if (!explicitPaths) {
    if (wantLinux && linuxTarget === undefined) linuxTarget = newestArtifact(/^feedstock-connector-\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?-linux-x64\.tar\.gz$/);
    if (wantWindows && windowsTarget === undefined) windowsTarget = newestArtifact(/^feedstock-connector-\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?-windows-x64\.zip$/);
    if (wantLinux && linuxTarget === undefined) {
      throw new Error('no Linux tar.gz found under dist-package/; run "npm run package" first');
    }
    if (wantWindows && windowsTarget === undefined) {
      throw new Error('no Windows zip found under dist-package/; the Windows package is required (run "npm run package")');
    }
  }
  if (linuxTarget !== undefined && !existsSync(linuxTarget)) throw new Error(`Linux artifact not found: ${linuxTarget}`);
  if (windowsTarget !== undefined && !existsSync(windowsTarget)) throw new Error(`Windows artifact not found: ${windowsTarget}`);

  const certDir = makeTempDir('pkgverify-certs-');
  const certs = generateTestCerts(certDir);
  let linuxResult: VerifyResult | undefined;
  let windowsResult: VerifyResult | undefined;
  const failures: string[] = [];
  try {
    if (wantLinux && linuxTarget !== undefined) {
      try {
        linuxResult = await verifyLinux(linuxTarget, certs);
        log('[linux] PASS (full unpacked smoke: setup/serve/ingest/ticket fetch/log hygiene)');
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        failures.push(`linux: ${message}`);
        log(`[linux] FAIL: ${message}`);
      }
    } else {
      skip('linux', 'not requested');
    }
    if (wantWindows && windowsTarget !== undefined) {
      try {
        windowsResult = await verifyWindows(windowsTarget);
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        failures.push(`windows: ${message}`);
        log(`[windows] FAIL: ${message}`);
      }
    } else {
      skip('windows', 'not requested');
    }
    if (linuxResult && windowsResult) {
      try {
        comparePackages(linuxResult, windowsResult);
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        failures.push(`cross: ${message}`);
        log(`[cross] FAIL: ${message}`);
      }
    }
    if (failures.length === 0) {
      for (const result of [linuxResult, windowsResult]) {
        if (!result) continue;
        log(
          `artifacts: [${result.platform}] ${basename(result.artifactPath)} size=${statSync(result.artifactPath).size} sha256=${sha256File(result.artifactPath)} runtime=${result.info.node_version} commit=${String(result.info.commit).slice(0, 12)}`,
        );
      }
      const runtimeVersion = linuxResult?.info.node_version ?? windowsResult?.info.node_version ?? 'unknown';
      const linuxState = linuxResult ? 'full-smoke PASS' : 'not requested';
      const windowsState = windowsResult
        ? `structure/hash/entry PASS, native execution SKIPPED (requires Windows manual acceptance)`
        : 'not requested';
      log(`summary: runtime=node ${runtimeVersion}; linux=${linuxState}; windows=${windowsState}`);
      if (windowsResult) {
        log('Windows native execution is NOT verified by this run; see the SKIPPED items above and task 18 manual acceptance.');
      }
      log('PASS');
    }
  } finally {
    removeDir(certDir);
  }
  if (failures.length > 0) {
    throw new Error(`verification failed: ${failures.join('; ')}`);
  }
}

void main().catch((err) => {
  console.error(`verify: FAIL: ${err instanceof Error ? err.message : String(err)}`);
  process.exitCode = 1;
});

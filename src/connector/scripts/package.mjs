#!/usr/bin/env node
// Build self-contained connector packages under dist-package/:
//   - Linux: feedstock-connector-<release-version>-linux-x64.tar.gz (bundled official Linux x64 Node runtime)
//   - Windows: feedstock-connector-<release-version>-windows-x64.zip (bundled official Windows x64 Node runtime)
// then verify them end to end with scripts/verify-package.ts.
//
// Usage: node scripts/package.mjs [--platform <all|linux|windows>] [--skip-verify]
// (normally invoked as `npm run package`, which builds first)
//
// Runtime acquisition (network + cache):
//   - Default runtime: official Node.js LTS 22.22.2 (override: FEEDSTOCK_NODE_VERSION).
//   - Checksums: official SHASUMS256.txt, cached under src/connector/tmp/node-runtime-cache/.
//   - Archives: cached there too; cached files are re-hashed on every build and re-downloaded on mismatch.
//   - Mirrors: nodejs.org first, then npmmirror and TUNA. Override/try-first: FEEDSTOCK_NODE_MIRROR or
//     NODE_DIST_MIRROR (comma separated).
//   - If the network is unavailable and the cache is incomplete, packaging fails with a clear error and a
//     non-zero exit; a requested platform package is never silently omitted.
//   - FEEDSTOCK_NODE_OFFLINE=1 builds from the cache only (fails clearly if the cache is incomplete).

import { execFileSync, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { createReadStream, createWriteStream } from 'node:fs';
import {
  chmodSync,
  copyFileSync,
  cpSync,
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  renameSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import { dirname, join, relative, resolve, sep } from 'node:path';
import { Readable } from 'node:stream';
import { pipeline } from 'node:stream/promises';
import { fileURLToPath, pathToFileURL } from 'node:url';

const scriptDir = dirname(fileURLToPath(import.meta.url));
const root = resolve(scriptDir, '..');
const repoRoot = resolve(root, '../..');
const pkg = JSON.parse(readFileSync(join(root, 'package.json'), 'utf8'));
const projectVersionPath = join(repoRoot, 'VERSION');
const projectVersion = existsSync(projectVersionPath) ? readFileSync(projectVersionPath, 'utf8').trim() : '';

/** Official Node.js LTS runtime bundled into both packages. */
export const RUNTIME_VERSION = '22.22.2';
export const DEFAULT_NODE_MIRRORS = [
  'https://nodejs.org/dist',
  'https://npmmirror.com/mirrors/node',
  'https://mirrors.tuna.tsinghua.edu.cn/nodejs-release',
];
const RUNTIME_PLATFORMS = new Set(['linux', 'windows']);
/**
 * Windows-only entries copied into the Windows package root (CRLF normalized):
 * instance control entry, global CLI templates, tray app and install/update/uninstall scripts.
 */
export const WINDOWS_EXTRA_ENTRIES = [
  'connector.cmd',
  'connector.ps1',
  'feedstock-connector-cli.cmd',
  'feedstock-connector-cli.ps1',
  'feedstock-connector-tray.ps1',
  'feedstock-connector-tray.cmd',
  'install-connector-windows.ps1',
  'install-connector-windows.cmd',
  'uninstall-connector-windows.ps1',
  'uninstall-connector-windows.cmd',
];

/** Windows binary entries copied byte-for-byte (no CRLF/BOM text normalization). */
export const WINDOWS_BINARY_ENTRIES = ['feedstock-connector.ico'];

/** Windows `.ps1` entries with Chinese text whose leading UTF-8 BOM must survive staging (PowerShell 5.1). */
export const WINDOWS_BOM_ENTRIES = [
  'connector.ps1',
  'feedstock-connector-cli.ps1',
  'feedstock-connector-tray.ps1',
  'install-connector-windows.ps1',
  'uninstall-connector-windows.ps1',
];

/** Top-level Linux installer/control/CLI scripts staged at the package root (never in the Windows zip). */
export const LINUX_INSTALLER_FILES = [
  'install-connector.sh',
  'connector-control.sh',
  'connector-cli.sh',
  'connector-cli-install.sh',
  'connector-ca-trust.sh',
];

const LINUX_INSTALLER_SOURCES = new Map([
  ['install-connector.sh', 'scripts/install-connector-standalone.sh'],
  ['connector-control.sh', 'scripts/connector-control.sh'],
  ['connector-cli.sh', 'scripts/connector-cli.sh'],
  ['connector-cli-install.sh', 'scripts/connector-cli-install.sh'],
  ['connector-ca-trust.sh', 'scripts/connector-ca-trust.sh'],
]);
// ---------------------------------------------------------------------------
// Pure helpers (exported for tests and for scripts/verify-package.ts)
// ---------------------------------------------------------------------------

/** Accepts `22.22.2` or `v22.22.2`; rejects anything that could alter download paths. */
export function normalizeNodeVersion(input) {
  const raw = String(input ?? '').trim();
  const match = /^v?(\d+\.\d+\.\d+)$/.exec(raw);
  if (!match) throw new Error(`invalid Node runtime version: ${JSON.stringify(raw)} (expected x.y.z)`);
  return match[1];
}

export function runtimeVersionTag(version) {
  return `v${normalizeNodeVersion(version)}`;
}

export function runtimeArchiveName(version, platform) {
  if (!RUNTIME_PLATFORMS.has(platform)) throw new Error(`unsupported runtime platform: ${platform}`);
  const tag = runtimeVersionTag(version);
  return platform === 'linux' ? `node-${tag}-linux-x64.tar.gz` : `node-${tag}-win-x64.zip`;
}

/** URL of one file under a Node.js distribution mirror root. */
export function runtimeMirrorUrl(mirror, version, file) {
  return `${String(mirror).replace(/\/+$/, '')}/${runtimeVersionTag(version)}/${file}`;
}

export function runtimeBinaryPath(platform) {
  if (platform === 'linux') return 'runtime/bin/node';
  if (platform === 'windows') return 'runtime/node.exe';
  throw new Error(`unsupported runtime platform: ${platform}`);
}

export function runtimeArchiveMember(version, platform, name) {
  const tag = runtimeVersionTag(version);
  const dir = platform === 'linux' ? `node-${tag}-linux-x64` : `node-${tag}-win-x64`;
  if (name === 'binary') return platform === 'linux' ? `${dir}/bin/node` : `${dir}/node.exe`;
  if (name === 'license') return `${dir}/LICENSE`;
  throw new Error(`unknown runtime member: ${name}`);
}

/** Parse SHASUMS256.txt (`<64 hex>  <filename>`); malformed lines are rejected. */
export function parseShasums(text) {
  const result = new Map();
  for (const rawLine of String(text ?? '').split(/\r?\n/)) {
    const line = rawLine.trim();
    if (line.length === 0) continue;
    const match = /^([0-9a-f]{64})\s+\*?(\S+)$/.exec(line);
    if (!match) throw new Error('malformed SHASUMS256.txt line');
    result.set(match[2], match[1]);
  }
  return result;
}

export function expectedArchiveSha256(shasums, archive) {
  const checksums = shasums instanceof Map ? shasums : parseShasums(shasums);
  const hash = checksums.get(archive);
  if (hash === undefined) throw new Error(`missing official checksum for ${archive}`);
  return hash;
}

export function resolveNodeMirrors(env = process.env) {
  if (String(env.FEEDSTOCK_NODE_OFFLINE ?? '') === '1') return [];
  const configured = String(env.FEEDSTOCK_NODE_MIRROR ?? env.NODE_DIST_MIRROR ?? '')
    .split(',')
    .map((item) => item.trim().replace(/\/+$/, ''))
    .filter((item) => item.length > 0);
  const mirrors = [];
  for (const item of [...configured, ...DEFAULT_NODE_MIRRORS]) {
    if (!mirrors.includes(item)) mirrors.push(item);
  }
  return mirrors;
}

export function packageHelpText(version) {
  return `${pkg.name} ${version} (self-contained package)

Usage:
  feedstock-connector serve --config <path>
  feedstock-connector setup [options]
  feedstock-connector ingest --config <path> --request <path|-> [--pat <PAT> | --pat-file <path>]
  feedstock-connector --help
  feedstock-connector --version

Commands:
  serve     Start the connector HTTPS service and local MCP HTTP loopback listener (dist/server.js)
  setup     Configure a connector in the terminal (run 'feedstock-connector setup --help')
  ingest    Submit a project snapshot to the local connector ingest API

Run 'feedstock-connector <command> --help' for command-specific options.
`;
}

export function linuxWrapperSource(version) {
  const help = packageHelpText(version).trimEnd().split('\n').map((line) => `  ${line}`).join('\n');
  return `#!/bin/sh
# feedstock-connector launcher (bundled Node runtime).
#   feedstock-connector setup [options]                    configure connector.json + secrets
#   feedstock-connector serve --config <path>              start HTTPS + local MCP HTTP loopback
#   feedstock-connector ingest --config <path> --request <path|-> [--pat <PAT> | --pat-file <path>]
#   feedstock-connector --help | --version
set -eu
DIR=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
NODE="$DIR/runtime/bin/node"
if [ ! -x "$NODE" ]; then
  echo "feedstock-connector: bundled node runtime not found at $NODE" >&2
  exit 1
fi
case "\${1:-}" in
  serve)
    shift
    exec "$NODE" "$DIR/dist/server.js" "$@"
    ;;
  setup|ingest)
    exec "$NODE" "$DIR/dist/cli.js" "$@"
    ;;
  --help|-h)
    cat <<'FEEDSTOCK_HELP_EOF'
${help}
FEEDSTOCK_HELP_EOF
    ;;
  *)
    exec "$NODE" "$DIR/dist/cli.js" "$@"
    ;;
esac
`;
}

export function windowsCmdSource() {
  const lines = [
    '@echo off',
    'setlocal EnableExtensions',
    'rem feedstock-connector launcher (bundled Node runtime, Windows x64).',
    'set "ROOT=%~dp0"',
    'set "NODE=%ROOT%runtime\\node.exe"',
    'set "LAUNCHER=%ROOT%bin\\feedstock-connector.cjs"',
    'if not exist "%NODE%" (',
    '  echo feedstock-connector: bundled node runtime not found at "%NODE%" 1>&2',
    '  exit /b 1',
    ')',
    'if not exist "%LAUNCHER%" (',
    '  echo feedstock-connector: launcher not found at "%LAUNCHER%" 1>&2',
    '  exit /b 1',
    ')',
    'rem %* forwards the raw argument list; quoted paths with spaces stay intact.',
    '"%NODE%" "%LAUNCHER%" %*',
    'set "RC=%ERRORLEVEL%"',
    'endlocal & exit /b %RC%',
    '',
  ];
  return lines.join('\r\n');
}

export function windowsPs1Source() {
  const lines = [
    '# feedstock-connector launcher (bundled Node runtime, Windows x64).',
    '$root = $PSScriptRoot',
    "$node = Join-Path $root 'runtime\\node.exe'",
    "$launcher = Join-Path $root 'bin\\feedstock-connector.cjs'",
    'if (-not (Test-Path -LiteralPath $node)) {',
    '  [Console]::Error.WriteLine("feedstock-connector: bundled node runtime not found at $node")',
    '  exit 1',
    '}',
    'if (-not (Test-Path -LiteralPath $launcher)) {',
    '  [Console]::Error.WriteLine("feedstock-connector: launcher not found at $launcher")',
    '  exit 1',
    '}',
    '& $node $launcher @args',
    'exit $LASTEXITCODE',
    '',
  ];
  return lines.join('\r\n');
}

export function windowsLauncherSource(version) {
  const help = packageHelpText(version);
  return `#!/usr/bin/env node
'use strict';
// Shared launcher used by the Windows .cmd and PowerShell entries.
// First argument 'serve' starts dist/server.js; setup/ingest/--help/--version and others run dist/cli.js.
// Arguments are passed as an array (never through a shell) so quoted paths with spaces stay intact,
// and the child's exit code is returned unchanged.
const { spawn } = require('node:child_process');
const path = require('node:path');

const PACKAGE_HELP = ${JSON.stringify(help)};
const root = path.resolve(__dirname, '..');
const argv = process.argv.slice(2);

if (argv[0] === '--help' || argv[0] === '-h') {
  process.stdout.write(PACKAGE_HELP);
  process.exit(0);
}

const isServe = argv[0] === 'serve';
const target = isServe ? path.join(root, 'dist', 'server.js') : path.join(root, 'dist', 'cli.js');
const args = isServe ? argv.slice(1) : argv;
const child = spawn(process.execPath, [target, ...args], { stdio: 'inherit' });

// Let the child handle Ctrl+C (the service shuts down gracefully); keep the launcher alive until then.
process.on('SIGINT', () => {});
process.on('SIGTERM', () => {
  child.kill('SIGTERM');
});

child.on('error', (err) => {
  process.stderr.write(\`feedstock-connector: failed to start bundled entrypoint: \${err.message}\\n\`);
  process.exit(1);
});
child.on('exit', (code) => {
  process.exit(code === null ? 1 : code);
});
`;
}

const FORBIDDEN_SEGMENTS = new Map([
  ['node_modules', 'node_modules must not be packaged'],
  ['test', 'test files or test directories must not be packaged'],
  ['tests', 'test files or test directories must not be packaged'],
  ['__tests__', 'test files or test directories must not be packaged'],
  ['.git', 'VCS metadata must not be packaged'],
  ['tmp', 'temporary files must not be packaged'],
  ['secrets', 'secret material must not be packaged'],
  ['src', 'TypeScript sources must not be packaged (only compiled dist/)'],
  ['skills', 'agent skills are delivered in the separate SKILL package and must not be bundled'],
]);

/** Returns human-readable violations for package entries (files or directories). */
export function forbiddenPackageViolations(entries) {
  const violations = [];
  for (const raw of entries) {
    const entry = String(raw).replace(/\\/g, '/').replace(/^\.\//, '').replace(/\/+$/, '');
    if (entry.length === 0) continue;
    const segments = entry.split('/');
    const base = segments[segments.length - 1];
    const matched = new Set();
    for (const segment of segments) {
      if (FORBIDDEN_SEGMENTS.has(segment)) matched.add(FORBIDDEN_SEGMENTS.get(segment));
    }
    if (base === 'package-lock.json' || base === 'npm-shrinkwrap.json') matched.add('lockfile must not be packaged');
    if (/\.(test|spec)\.[a-z]+$/i.test(base)) matched.add('test files or test directories must not be packaged');
    if (/\.(ts|tsx)$/i.test(base)) matched.add('TypeScript sources must not be packaged (only compiled dist/)');
    if (base.startsWith('.env')) matched.add('secret/environment files must not be packaged');
    if (/\.(pem|crt|cer|p12|pfx|jks)$/i.test(base)) matched.add('certificate material must not be packaged');
    if (/\.(key|p8)$/i.test(base) || /^id_(rsa|dsa|ecdsa|ed25519)/i.test(base)) {
      matched.add('private key material must not be packaged');
    }
    if (/\.(log|part|tmp)$/i.test(base)) matched.add('temporary or log files must not be packaged');
    for (const message of matched) violations.push(`${entry}: ${message}`);
  }
  return violations;
}

function listFilesRecursive(dir, base = dir) {
  const files = [];
  for (const entry of readdirSync(dir, { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name))) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) files.push(...listFilesRecursive(full, base));
    else if (entry.isFile()) files.push(relative(base, full).split(sep).join('/'));
  }
  return files.sort();
}

function collectEntryPaths(dir, base = dir) {
  const entries = [];
  for (const entry of readdirSync(dir, { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name))) {
    const full = join(dir, entry.name);
    const rel = relative(base, full).split(sep).join('/');
    if (entry.isDirectory()) {
      entries.push(`${rel}/`);
      entries.push(...collectEntryPaths(full, base));
    } else if (entry.isFile()) {
      entries.push(rel);
    }
  }
  return entries;
}

// ---------------------------------------------------------------------------
// Build implementation
// ---------------------------------------------------------------------------

function log(message) {
  console.log(`package: ${message}`);
}

function fail(message) {
  throw new Error(message);
}

function tail(text, limit = 300) {
  const cleaned = String(text ?? '').replace(/\s+/g, ' ').trim();
  return cleaned.length > limit ? `${cleaned.slice(0, limit)}...` : cleaned;
}

function requireTool(command, args, purpose) {
  const result = spawnSync(command, args, { encoding: 'utf8' });
  if (result.error || result.status !== 0) {
    fail(`${command} is required ${purpose} (${result.error ? result.error.message : tail(result.stderr || result.stdout)})`);
  }
}

async function sha256File(path) {
  const hash = createHash('sha256');
  await pipeline(createReadStream(path), hash);
  return hash.digest('hex');
}

function sha256FileSync(path) {
  return createHash('sha256').update(readFileSync(path)).digest('hex');
}

async function fetchText(url, timeoutMs) {
  const response = await fetch(url, {
    redirect: 'follow',
    signal: AbortSignal.timeout(timeoutMs),
    headers: { 'User-Agent': 'feedstock-connector-packager' },
  });
  if (!response.ok) throw new Error(`HTTP ${response.status}`);
  return await response.text();
}

async function downloadFile(url, dest, timeoutMs) {
  const part = `${dest}.part`;
  try {
    const response = await fetch(url, {
      redirect: 'follow',
      signal: AbortSignal.timeout(timeoutMs),
      headers: { 'User-Agent': 'feedstock-connector-packager' },
    });
    if (!response.ok || response.body === null) throw new Error(`HTTP ${response.status}`);
    await pipeline(Readable.fromWeb(response.body), createWriteStream(part, { mode: 0o600 }));
    return part;
  } catch (err) {
    rmSync(part, { force: true });
    throw err;
  }
}

function writeAtomic(dest, data) {
  const part = `${dest}.part-${process.pid}`;
  writeFileSync(part, data, { mode: 0o600 });
  renameSync(part, dest);
}

function runtimeCacheDir(version, env = process.env) {
  const base = env.FEEDSTOCK_NODE_CACHE_DIR
    ? resolve(env.FEEDSTOCK_NODE_CACHE_DIR)
    : join(root, 'tmp', 'node-runtime-cache');
  return join(base, `v${version}`);
}

async function loadShasums({ version, mirrors, cacheDir }) {
  const tag = runtimeVersionTag(version);
  const errors = [];
  for (const mirror of mirrors) {
    const url = runtimeMirrorUrl(mirror, version, 'SHASUMS256.txt');
    try {
      const text = await fetchText(url, 20_000);
      parseShasums(text);
      writeAtomic(join(cacheDir, 'SHASUMS256.txt'), text);
      log(`official checksums: ${url}`);
      return { text, source: url, cached: false };
    } catch (err) {
      errors.push(`${mirror}: ${tail(err instanceof Error ? err.message : String(err))}`);
    }
  }
  const reason = errors.length > 0 ? errors.join('; ') : 'offline mode enabled (FEEDSTOCK_NODE_OFFLINE=1)';
  const cachedPath = join(cacheDir, 'SHASUMS256.txt');
  if (existsSync(cachedPath)) {
    const text = readFileSync(cachedPath, 'utf8');
    parseShasums(text);
    log(`WARN unable to download SHASUMS256.txt (${reason}); using cached ${cachedPath}`);
    return { text, source: cachedPath, cached: true };
  }
  fail(
    `unable to download Node ${tag} checksums from any mirror (network unavailable or mirrors unreachable): ${reason}. ` +
      `No cached SHASUMS256.txt exists under ${cacheDir}, so neither the Linux nor the Windows package can be built. ` +
      'Retry with network access or set FEEDSTOCK_NODE_MIRROR to a reachable mirror.',
  );
}

async function ensureRuntimeArchive({ version, platform, shasums, mirrors, cacheDir }) {
  const archive = runtimeArchiveName(version, platform);
  const expected = expectedArchiveSha256(shasums, archive);
  const cached = join(cacheDir, archive);
  if (existsSync(cached)) {
    const actual = await sha256File(cached);
    if (actual === expected) {
      log(`runtime ${archive}: cached (sha256 verified)`);
      return { archive, sha256: expected, path: cached };
    }
    log(`WARN cached ${archive} checksum mismatch; discarding and re-downloading`);
    rmSync(cached, { force: true });
  }
  const tag = runtimeVersionTag(version);
  const errors = [];
  for (const mirror of mirrors) {
    const url = runtimeMirrorUrl(mirror, version, archive);
    log(`runtime ${archive}: downloading from ${url}`);
    try {
      const part = await downloadFile(url, cached, 300_000);
      const actual = await sha256File(part);
      if (actual !== expected) {
        rmSync(part, { force: true });
        errors.push(`${mirror}: checksum mismatch (got ${actual})`);
        continue;
      }
      renameSync(part, cached);
      log(`runtime ${archive}: downloaded and verified (sha256 ${expected})`);
      return { archive, sha256: expected, path: cached };
    } catch (err) {
      errors.push(`${mirror}: ${tail(err instanceof Error ? err.message : String(err))}`);
    }
  }
  const reason = errors.length > 0 ? errors.join('; ') : 'offline mode enabled (FEEDSTOCK_NODE_OFFLINE=1)';
  fail(
    `unable to obtain official Node runtime archive ${archive} (official sha256 ${expected}): ${reason}. ` +
      `Cache ${cached} was not usable and network access failed; no requested package was produced. ` +
      'Retry with network access or set FEEDSTOCK_NODE_MIRROR to a reachable mirror.',
  );
}

function gitValue(args) {
  try {
    return execFileSync('git', args, { cwd: repoRoot, encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] }).trim();
  } catch {
    return undefined;
  }
}

function extractZipMembers(zipPath, members, outDir) {
  const script = [
    'import os, sys, zipfile',
    'zip_path, out_dir = sys.argv[1], sys.argv[2]',
    'members = sys.argv[3:]',
    'os.makedirs(out_dir, exist_ok=True)',
    'with zipfile.ZipFile(zip_path) as zf:',
    '    for member in members:',
    '        data = zf.read(member)',
    '        target = os.path.join(out_dir, os.path.basename(member))',
    '        with open(target, "wb") as fh:',
    '            fh.write(data)',
  ].join('\n');
  const result = spawnSync('python3', ['-c', script, zipPath, outDir, ...members], { encoding: 'utf8' });
  if (result.error || result.status !== 0) {
    fail(`unable to extract ${members.join(', ')} from ${zipPath}: ${tail(result.error ? result.error.message : result.stderr)}`);
  }
}

function createZip(srcDir, destZip, topName) {
  const script = [
    'import os, sys, zipfile',
    'src, out, top = sys.argv[1], sys.argv[2], sys.argv[3]',
    'part = out + ".part"',
    'with zipfile.ZipFile(part, "w", zipfile.ZIP_DEFLATED, compresslevel=6) as zf:',
    '    for root, dirs, files in os.walk(src):',
    '        dirs.sort()',
    '        for name in sorted(files):',
    '            full = os.path.join(root, name)',
    '            rel = os.path.relpath(full, src).replace(os.sep, "/")',
    '            zf.write(full, top + "/" + rel)',
    'os.replace(part, out)',
  ].join('\n');
  const result = spawnSync('python3', ['-c', script, srcDir, destZip, topName], { encoding: 'utf8' });
  if (result.error || result.status !== 0) {
    rmSync(`${destZip}.part`, { force: true });
    fail(`python3 zip creation failed: ${tail(result.error ? result.error.message : result.stderr)}`);
  }
}

function checkPeExecutable(path) {
  const bytes = readFileSync(path);
  if (bytes.length < 0x40 || bytes[0] !== 0x4d || bytes[1] !== 0x5a) fail('runtime/node.exe is not a PE executable (missing MZ header)');
  const peOffset = bytes.readUInt32LE(0x3c);
  if (peOffset + 4 > bytes.length || bytes.subarray(peOffset, peOffset + 4).toString('latin1') !== 'PE\0\0') {
    fail('runtime/node.exe is not a valid PE executable (missing PE signature)');
  }
}

async function stageCommon(stagingDir, version) {
  mkdirSync(stagingDir, { recursive: true });
  cpSync(join(root, 'dist'), join(stagingDir, 'dist'), { recursive: true });
  mkdirSync(join(stagingDir, 'docs'), { recursive: true });
  copyFileSync(join(root, 'config.example.json'), join(stagingDir, 'config.example.json'));
  copyFileSync(join(root, 'README.md'), join(stagingDir, 'README.md'));
  for (const doc of ['connector.md', 'connector-setup.md']) {
    const source = join(repoRoot, 'docs', doc);
    if (!existsSync(source)) fail(`missing docs/${doc}`);
    copyFileSync(source, join(stagingDir, 'docs', doc));
  }
  chmodSync(join(stagingDir, 'config.example.json'), 0o644);
  chmodSync(join(stagingDir, 'README.md'), 0o644);
  return stagingDir;
}

async function finalizePackage({ stagingDir, stagingParent, platform, runtime, commit, builtAt, entrypoint }) {
  const files = listFilesRecursive(stagingDir);
  const violations = forbiddenPackageViolations([...collectEntryPaths(stagingDir), ...files]);
  if (violations.length > 0) fail(`package contains forbidden entries: ${violations.join('; ')}`);
  const fileDigests = {};
  for (const rel of files) {
    if (rel === 'BUILD-INFO.json') continue;
    fileDigests[rel] = await sha256File(join(stagingDir, rel));
  }
  const nodeBinary = runtimeBinaryPath(platform);
  const info = {
    package: pkg.name,
    version: pkg.version,
    release_version: releaseVersionFor(commit),
    project_version: projectVersion,
    platform,
    arch: 'x64',
    node_version: runtimeVersionTag(runtime.version),
    node_binary: nodeBinary,
    entrypoint,
    commit: commit.full,
    commit_short: commit.short,
    built_at: builtAt,
    runtime: {
      name: 'node',
      version: runtimeVersionTag(runtime.version),
      source: `https://nodejs.org/dist/${runtimeVersionTag(runtime.version)}/${runtime.archive}`,
      archive: runtime.archive,
      archive_sha256: runtime.archive_sha256,
      binary: nodeBinary,
      binary_sha256: runtime.binary_sha256,
    },
    files: fileDigests,
  };
  writeFileSync(join(stagingDir, 'BUILD-INFO.json'), `${JSON.stringify(info, null, 2)}\n`, { mode: 0o644 });
  const top = relative(stagingParent, stagingDir);
  return { info, top };
}

function releaseVersionFor(commit) {
  return commit && commit.short && commit.short !== 'unknown' ? `${pkg.version}-${commit.short}` : pkg.version;
}

function buildAgentCLI(stagingDir, goos, version) {
  const script = join(repoRoot, 'scripts', 'build-agent-cli.sh');
  if (!existsSync(script)) fail('missing scripts/build-agent-cli.sh');
  const result = spawnSync('bash', [script, '--out-dir', stagingDir, '--goos', goos, '--version', version], {
    encoding: 'utf8',
  });
  if (result.error || result.status !== 0) {
    fail(`unable to build agent CLI (${goos}): ${tail(result.error ? result.error.message : result.stderr || result.stdout)}`);
  }
  const suffix = goos === 'windows' ? '.exe' : '';
  for (const name of ['feedstock-connector-download', 'feedstock-connector-ingest']) {
    const file = join(stagingDir, name + suffix);
    if (!existsSync(file)) fail(`agent CLI build did not create ${name}${suffix}`);
    chmodSync(file, 0o755);
  }
}

async function buildLinuxPackage({ stagingParent, runtime, commit, builtAt, extractRoot }) {
  const releaseVersion = releaseVersionFor(commit);
  const packageName = `feedstock-connector-${releaseVersion}-linux-x64`;
  const stagingDir = join(stagingParent, packageName);
  await stageCommon(stagingDir, releaseVersion);

  // Extract the official Linux runtime binary and license, then verify the binary runs.
  const extractDir = join(extractRoot, 'linux');
  rmSync(extractDir, { recursive: true, force: true });
  mkdirSync(extractDir, { recursive: true });
  const binaryMember = runtimeArchiveMember(runtime.version, 'linux', 'binary');
  const licenseMember = runtimeArchiveMember(runtime.version, 'linux', 'license');
  const tar = spawnSync('tar', ['-xzf', runtime.archivePath, '-C', extractDir, binaryMember, licenseMember], {
    encoding: 'utf8',
  });
  if (tar.error || tar.status !== 0) {
    fail(`unable to extract bundled Linux Node runtime: ${tail(tar.error ? tar.error.message : tar.stderr)}`);
  }
  mkdirSync(join(stagingDir, 'runtime', 'bin'), { recursive: true });
  const stagedNode = join(stagingDir, 'runtime', 'bin', 'node');
  copyFileSync(join(extractDir, binaryMember), stagedNode);
  chmodSync(stagedNode, 0o755);
  copyFileSync(join(extractDir, licenseMember), join(stagingDir, 'runtime', 'LICENSE'));
  chmodSync(join(stagingDir, 'runtime', 'LICENSE'), 0o644);

  const versionCheck = spawnSync(stagedNode, ['--version'], { encoding: 'utf8' });
  if (versionCheck.error || versionCheck.status !== 0 || versionCheck.stdout.trim() !== runtimeVersionTag(runtime.version)) {
    fail(
      `bundled Linux Node runtime failed its version check (expected ${runtimeVersionTag(runtime.version)}, got ${tail(
        versionCheck.error ? versionCheck.error.message : versionCheck.stdout || versionCheck.stderr,
      )})`,
    );
  }
  const binarySha = await sha256File(stagedNode);
  log(`runtime ${runtime.archive}: linux binary sha256 ${binarySha}`);
  rmSync(extractDir, { recursive: true, force: true });

  const wrapper = join(stagingDir, 'bin', 'feedstock-connector');
  mkdirSync(join(stagingDir, 'bin'), { recursive: true });
  writeFileSync(wrapper, linuxWrapperSource(releaseVersion));
  chmodSync(wrapper, 0o755);

  // Top-level standalone installer, instance control entry and global CLI templates (Linux only).
  for (const name of LINUX_INSTALLER_FILES) {
    const sourceRel = LINUX_INSTALLER_SOURCES.get(name);
    if (!sourceRel) fail(`missing installer source mapping for ${name}`);
    const source = join(repoRoot, sourceRel);
    if (!existsSync(source)) fail(`missing installer source ${sourceRel}`);
    copyFileSync(source, join(stagingDir, name));
    chmodSync(join(stagingDir, name), 0o755);
  }
  buildAgentCLI(stagingDir, 'linux', releaseVersion);

  const { info } = await finalizePackage({
    stagingDir,
    stagingParent,
    platform: 'linux',
    runtime: { ...runtime, version: runtime.version, archive_sha256: runtime.sha256, binary_sha256: binarySha },
    commit,
    builtAt,
    entrypoint: 'bin/feedstock-connector',
  });
  const artifactPath = join(dirname(stagingParent), `${packageName}.tar.gz`);
  rmSync(artifactPath, { force: true });
  const tarResult = spawnSync('tar', ['-czf', artifactPath, '-C', stagingParent, packageName], { stdio: 'inherit' });
  if (tarResult.error || tarResult.status !== 0) fail('tar failed (is tar installed?)');
  return { platform: 'linux', artifactPath, packageName, info };
}

async function buildWindowsPackage({ stagingParent, runtime, commit, builtAt, extractRoot }) {
  const releaseVersion = releaseVersionFor(commit);
  const packageName = `feedstock-connector-${releaseVersion}-windows-x64`;
  const stagingDir = join(stagingParent, packageName);
  await stageCommon(stagingDir, releaseVersion);

  const extractDir = join(extractRoot, 'windows');
  rmSync(extractDir, { recursive: true, force: true });
  mkdirSync(extractDir, { recursive: true });
  const binaryMember = runtimeArchiveMember(runtime.version, 'windows', 'binary');
  const licenseMember = runtimeArchiveMember(runtime.version, 'windows', 'license');
  extractZipMembers(runtime.archivePath, [binaryMember, licenseMember], extractDir);
  const stagedNode = join(stagingDir, 'runtime', 'node.exe');
  mkdirSync(join(stagingDir, 'runtime'), { recursive: true });
  copyFileSync(join(extractDir, 'node.exe'), stagedNode);
  chmodSync(stagedNode, 0o755);
  copyFileSync(join(extractDir, 'LICENSE'), join(stagingDir, 'runtime', 'LICENSE'));
  chmodSync(join(stagingDir, 'runtime', 'LICENSE'), 0o644);
  checkPeExecutable(stagedNode);
  const binarySha = await sha256File(stagedNode);
  log(`runtime ${runtime.archive}: windows binary sha256 ${binarySha}`);
  rmSync(extractDir, { recursive: true, force: true });

  writeFileSync(join(stagingDir, 'feedstock-connector.cmd'), windowsCmdSource());
  chmodSync(join(stagingDir, 'feedstock-connector.cmd'), 0o644);
  writeFileSync(join(stagingDir, 'feedstock-connector.ps1'), windowsPs1Source());
  chmodSync(join(stagingDir, 'feedstock-connector.ps1'), 0o644);
  mkdirSync(join(stagingDir, 'bin'), { recursive: true });
  writeFileSync(join(stagingDir, 'bin', 'feedstock-connector.cjs'), windowsLauncherSource(releaseVersion));
  chmodSync(join(stagingDir, 'bin', 'feedstock-connector.cjs'), 0o755);
  for (const name of WINDOWS_EXTRA_ENTRIES) {
    const source = join(root, 'windows', name);
    if (!existsSync(source)) fail(`missing windows/${name}`);
    const raw = readFileSync(source, 'utf8');
    // readFileSync keeps a leading U+FEFF; writing the string back re-emits the UTF-8 BOM bytes.
    const hasBom = raw.charCodeAt(0) === 0xfeff;
    if (WINDOWS_BOM_ENTRIES.includes(name) && !hasBom) {
      fail(`windows/${name} must keep a UTF-8 BOM (PowerShell 5.1 parses Chinese text as ANSI without it)`);
    }
    if (name.endsWith('.cmd') && /[^\x00-\x7F]/.test(raw)) {
      fail(`windows/${name} must stay ASCII-only`);
    }
    const content = raw.replace(/\r?\n/g, '\r\n');
    writeFileSync(join(stagingDir, name), content);
    chmodSync(join(stagingDir, name), 0o644);
  }
  for (const name of WINDOWS_BINARY_ENTRIES) {
    const source = join(root, 'windows', name);
    if (!existsSync(source)) fail(`missing windows/${name}`);
    const content = readFileSync(source);
    if (name.endsWith('.ico') && (content.length < 6 || content.readUInt16LE(0) !== 0 || content.readUInt16LE(2) !== 1)) {
      fail(`windows/${name} is not a valid ICO file`);
    }
    writeFileSync(join(stagingDir, name), content);
    chmodSync(join(stagingDir, name), 0o644);
  }
  buildAgentCLI(stagingDir, 'windows', releaseVersion);

  const { info } = await finalizePackage({
    stagingDir,
    stagingParent,
    platform: 'windows',
    runtime: { ...runtime, version: runtime.version, archive_sha256: runtime.sha256, binary_sha256: binarySha },
    commit,
    builtAt,
    entrypoint: 'feedstock-connector.cmd',
  });
  const artifactPath = join(dirname(stagingParent), `${packageName}.zip`);
  rmSync(artifactPath, { force: true });
  createZip(stagingDir, artifactPath, packageName);
  return { platform: 'windows', artifactPath, packageName, info };
}

export function normalizePackagePlatform(value) {
  const raw = String(value ?? '').trim().toLowerCase();
  if (raw === 'all' || raw === 'linux' || raw === 'windows') return raw;
  throw new Error(`invalid --platform value: ${JSON.stringify(value)} (expected all, linux, or windows)`);
}

async function main() {
  const args = process.argv.slice(2);
  if (args.includes('--help') || args.includes('-h')) {
    console.log('Usage: node scripts/package.mjs [--platform <all|linux|windows>] [--skip-verify]');
    console.log('Builds connector packages under dist-package/ with bundled official Node runtime (default: all; linux/windows builds one platform).');
    return;
  }

  let skipVerify = false;
  let targetPlatform = 'all';
  for (let i = 0; i < args.length; i += 1) {
    const arg = args[i];
    if (arg === '--skip-verify') {
      skipVerify = true;
      continue;
    }
    if (arg === '--platform') {
      const value = args[i + 1];
      if (value === undefined || value.startsWith('--')) fail('--platform requires one of: all, linux, windows');
      targetPlatform = normalizePackagePlatform(value);
      i += 1;
      continue;
    }
    if (arg.startsWith('--platform=')) {
      targetPlatform = normalizePackagePlatform(arg.slice('--platform='.length));
      continue;
    }
    fail(`unknown argument: ${arg}`);
  }
  const wantLinux = targetPlatform === 'all' || targetPlatform === 'linux';
  const wantWindows = targetPlatform === 'all' || targetPlatform === 'windows';

  const platform = process.platform;
  const arch = process.arch;
  if (platform !== 'linux' || arch !== 'x64') {
    fail(`packaging targets linux-x64 and windows-x64 and must run on Linux x64 (current: ${platform}-${arch})`);
  }
  if (!existsSync(join(root, 'dist', 'server.js')) || !existsSync(join(root, 'dist', 'cli.js'))) {
    fail('dist/ is missing; run "npm run build" first');
  }
  if (wantLinux) requireTool('tar', ['--version'], 'to build the Linux tar.gz package');
  if (wantWindows) requireTool('python3', ['--version'], 'to build and inspect the Windows zip package');

  const version = normalizeNodeVersion(process.env.FEEDSTOCK_NODE_VERSION || RUNTIME_VERSION);
  const mirrors = resolveNodeMirrors(process.env);
  const cacheDir = runtimeCacheDir(version);
  mkdirSync(cacheDir, { recursive: true });

  const distPackageDir = join(root, 'dist-package');
  rmSync(distPackageDir, { recursive: true, force: true });
  const stagingParent = join(distPackageDir, 'staging');
  const extractRoot = join(distPackageDir, '.extract');
  mkdirSync(stagingParent, { recursive: true });
  mkdirSync(extractRoot, { recursive: true });

  const shasums = await loadShasums({ version, mirrors, cacheDir });
  const commit = {
    full: gitValue(['rev-parse', 'HEAD']) ?? 'unknown',
    short: gitValue(['rev-parse', '--short=9', 'HEAD']) ?? 'unknown',
  };
  const builtAt = new Date().toISOString();

  const results = [];
  if (wantLinux) {
    const linuxRuntime = await ensureRuntimeArchive({ version, platform: 'linux', shasums: shasums.text, mirrors, cacheDir });
    results.push(
      await buildLinuxPackage({
        stagingParent,
        runtime: { version, archive: linuxRuntime.archive, archivePath: linuxRuntime.path, sha256: linuxRuntime.sha256 },
        commit,
        builtAt,
        extractRoot,
      }),
    );
  }
  if (wantWindows) {
    const windowsRuntime = await ensureRuntimeArchive({ version, platform: 'windows', shasums: shasums.text, mirrors, cacheDir });
    results.push(
      await buildWindowsPackage({
        stagingParent,
        runtime: { version, archive: windowsRuntime.archive, archivePath: windowsRuntime.path, sha256: windowsRuntime.sha256 },
        commit,
        builtAt,
        extractRoot,
      }),
    );
  }
  rmSync(extractRoot, { recursive: true, force: true });

  for (const result of results) {
    const bytes = readFileSync(result.artifactPath);
    const sha256 = createHash('sha256').update(bytes).digest('hex');
    const sizeBytes = statSync(result.artifactPath).size;
    log(`built ${result.artifactPath}`);
    log(`  platform=${result.platform} size=${sizeBytes} bytes sha256=${sha256}`);
    log(
      `  runtime=node ${result.info.runtime.version} archive=${result.info.runtime.archive} archive_sha256=${result.info.runtime.archive_sha256}`,
    );
  }

  if (skipVerify) {
    log('verification skipped (--skip-verify)');
    return;
  }
  const verifyScript = join(scriptDir, 'verify-package.ts');
  const verify = spawnSync(process.execPath, ['--import', 'tsx', verifyScript, ...results.map((result) => result.artifactPath)], {
    cwd: root,
    stdio: 'inherit',
  });
  if (verify.error || verify.status !== 0) fail('package verification failed');
  log('done');
}

const invokedDirectly = process.argv[1] !== undefined && pathToFileURL(resolve(process.argv[1])).href === import.meta.url;
if (invokedDirectly) {
  main().catch((err) => {
    console.error(`package: ${err instanceof Error ? err.message : String(err)}`);
    process.exit(1);
  });
}

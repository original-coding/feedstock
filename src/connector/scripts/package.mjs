#!/usr/bin/env node
// Build a self-contained connector tar.gz under dist-package/ and verify the extracted
// package end-to-end (bundled Node runtime + wrapper + CLI ingest + fetch).
//
// Usage: node scripts/package.mjs [--skip-verify]
// (normally invoked as `npm run package`, which builds first)

import { execFileSync, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import {
  chmodSync,
  copyFileSync,
  cpSync,
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const scriptDir = dirname(fileURLToPath(import.meta.url));
const root = resolve(scriptDir, '..');
const repoRoot = resolve(root, '../..');
const pkg = JSON.parse(readFileSync(join(root, 'package.json'), 'utf8'));
const version = pkg.version;
const arch = process.arch;
const platform = process.platform;
if (platform !== 'linux') {
  console.error(`error: packaging/verification is only validated on Linux (current platform: ${platform})`);
  process.exit(1);
}
const packageName = `feedstock-connector-${version}-linux-${arch}`;
const distPackageDir = join(root, 'dist-package');
const stagingParent = join(distPackageDir, 'staging');
const stagingDir = join(stagingParent, packageName);
const artifactPath = join(distPackageDir, `${packageName}.tar.gz`);
const skipVerify = process.argv.includes('--skip-verify');

function fail(message) {
  console.error(`package: ${message}`);
  process.exit(1);
}

if (!existsSync(join(root, 'dist', 'server.js')) || !existsSync(join(root, 'dist', 'cli.js'))) {
  fail('dist/ is missing; run "npm run build" first');
}

// --- staging
rmSync(stagingParent, { recursive: true, force: true });
rmSync(artifactPath, { force: true });
mkdirSync(join(stagingDir, 'bin'), { recursive: true });
mkdirSync(join(stagingDir, 'runtime', 'bin'), { recursive: true });
mkdirSync(join(stagingDir, 'docs'), { recursive: true });

// dist/
cpSync(join(root, 'dist'), join(stagingDir, 'dist'), { recursive: true });

// Current Node runtime (resolved real path, no symlink), executed by the wrapper.
const nodeBinary = process.execPath;
copyFileSync(nodeBinary, join(stagingDir, 'runtime', 'bin', 'node'));
chmodSync(join(stagingDir, 'runtime', 'bin', 'node'), 0o755);

// wrapper
const wrapper = `#!/bin/sh
# feedstock-connector launcher (bundled Node runtime).
#   feedstock-connector serve --config <path>     start the HTTPS service
#   feedstock-connector ingest --config <path> --request <path|-> [--pat <PAT>]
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
  *)
    exec "$NODE" "$DIR/dist/cli.js" "$@"
    ;;
esac
`;
const wrapperPath = join(stagingDir, 'bin', 'feedstock-connector');
writeFileSync(wrapperPath, wrapper);
chmodSync(wrapperPath, 0o755);

// example config, README, full docs
copyFileSync(join(root, 'config.example.json'), join(stagingDir, 'config.example.json'));
copyFileSync(join(root, 'README.md'), join(stagingDir, 'README.md'));
const docsSource = join(repoRoot, 'docs', 'connector.md');
if (existsSync(docsSource)) copyFileSync(docsSource, join(stagingDir, 'docs', 'connector.md'));

let commit = 'unknown';
try {
  commit = execFileSync('git', ['rev-parse', '--short', 'HEAD'], { cwd: repoRoot, encoding: 'utf8' }).trim();
} catch {
  /* not a git checkout; keep unknown */
}
writeFileSync(
  join(stagingDir, 'BUILD-INFO.json'),
  JSON.stringify(
    {
      package: pkg.name,
      version,
      platform,
      arch,
      node_version: process.version,
      node_binary: nodeBinary,
      commit,
      built_at: new Date().toISOString(),
    },
    null,
    2,
  ) + '\n',
);

// --- tar.gz
const tarResult = spawnSync('tar', ['-czf', artifactPath, '-C', stagingParent, packageName], {
  stdio: 'inherit',
});
if (tarResult.error || tarResult.status !== 0) fail('tar failed (is tar installed?)');

// --- checksum + contents summary
const tarBytes = readFileSync(artifactPath);
const sha256 = createHash('sha256').update(tarBytes).digest('hex');
const sizeBytes = statSync(artifactPath).size;
const topLevel = readdirSync(stagingDir).sort();
console.log(`package: built ${artifactPath}`);
console.log(`package: size=${sizeBytes} bytes sha256=${sha256}`);
console.log(`package: contents=${topLevel.join(', ')}`);

// --- verify extracted package
if (!skipVerify) {
  const verifyScript = join(scriptDir, 'verify-package.ts');
  const verify = spawnSync(
    process.execPath,
    ['--import', 'tsx', verifyScript, artifactPath],
    { cwd: root, stdio: 'inherit' },
  );
  if (verify.error || verify.status !== 0) fail('package verification failed');
}

console.log('package: done');

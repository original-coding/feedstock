// Packaging runtime selection and checksum parsing (no network; uses fixed official SHASUMS entries).

import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  DEFAULT_NODE_MIRRORS,
  RUNTIME_VERSION,
  expectedArchiveSha256,
  normalizeNodeVersion,
  normalizePackagePlatform,
  parseShasums,
  resolveNodeMirrors,
  runtimeArchiveName,
  runtimeBinaryPath,
  runtimeMirrorUrl,
  runtimeVersionTag,
} from '../scripts/package.mjs';

// Values from the official Node.js release SHASUMS256.txt for the pinned LTS version.
const OFFICIAL_LINUX_SHA = '978978a635eef872fa68beae09f0aad0bbbae6757e444da80b570964a97e62a3';
const OFFICIAL_WIN_SHA = '7c93e9d92bf68c07182b471aa187e35ee6cd08ef0f24ab060dfff605fcc1c57c';
const OFFICIAL_SHASUMS = [
  '1111111111111111111111111111111111111111111111111111111111111111  node-v22.22.2-darwin-arm64.tar.gz',
  `${OFFICIAL_LINUX_SHA}  node-v22.22.2-linux-x64.tar.gz`,
  `${OFFICIAL_WIN_SHA}  node-v22.22.2-win-x64.zip`,
  '',
].join('\n');

test('runtime selection pins official Node LTS archives for linux-x64 and win-x64', () => {
  assert.equal(RUNTIME_VERSION, '22.22.2');
  assert.equal(runtimeVersionTag('v22.22.2'), 'v22.22.2');
  assert.equal(normalizeNodeVersion('v22.22.2'), '22.22.2');
  assert.equal(runtimeArchiveName('22.22.2', 'linux'), 'node-v22.22.2-linux-x64.tar.gz');
  assert.equal(runtimeArchiveName('22.22.2', 'windows'), 'node-v22.22.2-win-x64.zip');
  assert.equal(runtimeBinaryPath('linux'), 'runtime/bin/node');
  assert.equal(runtimeBinaryPath('windows'), 'runtime/node.exe');
  assert.equal(
    runtimeMirrorUrl('https://nodejs.org/dist/', '22.22.2', 'node-v22.22.2-linux-x64.tar.gz'),
    'https://nodejs.org/dist/v22.22.2/node-v22.22.2-linux-x64.tar.gz',
  );
  assert.equal(
    runtimeMirrorUrl('https://mirror.example/node', 'v22.22.2', 'SHASUMS256.txt'),
    'https://mirror.example/node/v22.22.2/SHASUMS256.txt',
  );
  assert.throws(() => runtimeArchiveName('22.22.2', 'darwin'), /unsupported/i);
  assert.throws(() => runtimeBinaryPath('darwin'), /unsupported/i);
});

test('package platform selection accepts only all, linux and windows', () => {
  assert.equal(normalizePackagePlatform('all'), 'all');
  assert.equal(normalizePackagePlatform('linux'), 'linux');
  assert.equal(normalizePackagePlatform('WINDOWS'), 'windows');
  for (const bad of ['', 'darwin', 'win', 'linux windows', '--platform']) {
    assert.throws(() => normalizePackagePlatform(bad), /platform/i, bad);
  }
});

test('runtime version input rejects non-semver values so download paths cannot be injected', () => {
  for (const bad of ['', 'latest', '22', 'v22.22', '22.22.2/../../x', '22.22.2 extra', 'v22.22.2-win-x64']) {
    assert.throws(() => normalizeNodeVersion(bad), /version/i, bad);
  }
});

test('parseShasums reads the official format and rejects malformed checksum files', () => {
  const parsed = parseShasums(OFFICIAL_SHASUMS);
  assert.equal(parsed.get('node-v22.22.2-linux-x64.tar.gz'), OFFICIAL_LINUX_SHA);
  assert.equal(parsed.get('node-v22.22.2-win-x64.zip'), OFFICIAL_WIN_SHA);
  assert.equal(parsed.get('node-v22.22.2-linux-arm64.tar.gz'), undefined);
  assert.equal(expectedArchiveSha256(parsed, 'node-v22.22.2-linux-x64.tar.gz'), OFFICIAL_LINUX_SHA);
  assert.throws(() => expectedArchiveSha256(parsed, 'node-v22.22.2-linux-arm64.tar.gz'), /missing/i);

  assert.throws(() => parseShasums('not a checksum line'), /malformed/i);
  assert.throws(() => parseShasums('abc123  node-v22.22.2-linux-x64.tar.gz'), /malformed/i);
  assert.throws(() => parseShasums('zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz  file'), /malformed/i);
  assert.equal(parseShasums('').size, 0);
});

test('mirror resolution tries the configured mirror first and keeps the official source as fallback', () => {
  assert.equal(DEFAULT_NODE_MIRRORS[0], 'https://nodejs.org/dist');
  const mirrors = resolveNodeMirrors({ FEEDSTOCK_NODE_MIRROR: 'https://mirror.example/node/ , https://nodejs.org/dist/' });
  assert.equal(mirrors[0], 'https://mirror.example/node');
  assert.equal(mirrors.filter((m) => m === 'https://nodejs.org/dist').length, 1);
  assert.ok(mirrors.includes('https://npmmirror.com/mirrors/node'));
  const fallback = resolveNodeMirrors({});
  assert.deepEqual(fallback.slice(0, DEFAULT_NODE_MIRRORS.length), DEFAULT_NODE_MIRRORS);
  assert.deepEqual(resolveNodeMirrors({ FEEDSTOCK_NODE_OFFLINE: '1', FEEDSTOCK_NODE_MIRROR: 'https://x' }), []);
});

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { existsSync, mkdirSync, readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import {
  BlobHashMismatchError,
  SourceReadError,
  Storage,
  StorageError,
  writeFileAtomic,
} from '../src/storage';
import { projectKey } from '../src/canonical';
import type { SnapshotManifest } from '../src/types';
import { makeTempDir, removeDir } from './helpers/tmp';

const sha = (data: string | Buffer) => createHash('sha256').update(data).digest('hex');

function manifest(hash: string, name = 'alpha'): SnapshotManifest {
  return {
    schema_version: '1',
    snapshot_hash_algorithm: 'sha256-jcs-v1',
    snapshot_hash: hash,
    project: { name, summary: 'Alpha project', tags: ['a'] },
    files: [
      { path: 'a.md', content_hash: 'b'.repeat(64), summary: 'A', classification: 'L1' },
    ],
  };
}

async function withStorage(fn: (ctx: { storage: Storage; dir: string }) => Promise<void>): Promise<void> {
  const dir = makeTempDir('storage-test-');
  try {
    const storage = new Storage(dir);
    await storage.init();
    await fn({ storage, dir });
  } finally {
    removeDir(dir);
  }
}

test('init creates the documented layout and cleans leftover tmp files', async () => {
  const dir = makeTempDir('storage-test-');
  try {
    // Simulate a crash that left half-written temp files behind.
    mkdirSync(join(dir, 'tmp'), { recursive: true });
    writeFileSync(join(dir, 'tmp', 'deadbeef.123.tmp'), 'partial');
    mkdirSync(join(dir, 'tmp', 'nested'), { recursive: true });
    writeFileSync(join(dir, 'tmp', 'nested', 'x.tmp'), 'partial');
    const storage = new Storage(dir);
    const report = await storage.init();
    for (const sub of ['blobs/sha256', 'manifests', 'current', 'pending', 'tmp']) {
      assert.equal(statSync(join(dir, sub)).isDirectory(), true, sub);
    }
    assert.equal(existsSync(join(dir, 'locks')), false, 'storage must not create a cross-process locks/ layout');
    assert.deepEqual(readdirSync(join(dir, 'tmp')), []);
    assert.equal(report.tmpEntriesRemoved, 2);
  } finally {
    removeDir(dir);
  }
});

test('layout paths: blobs by hash, manifests by projectKey + snapshot hash, current/pending by projectKey', async () => {
  await withStorage(async ({ storage, dir }) => {
    const key = projectKey('运营周会');
    assert.equal(storage.blobPath('a'.repeat(64)), join(dir, 'blobs', 'sha256', 'a'.repeat(64)));
    assert.equal(storage.manifestPath(key, 'b'.repeat(64)), join(dir, 'manifests', key, `${'b'.repeat(64)}.json`));
    assert.equal(storage.currentPath(key), join(dir, 'current', `${key}.json`));
    assert.equal(storage.pendingPath(key), join(dir, 'pending', `${key}.json`));
    assert.equal('lockPath' in storage, false, 'cross-process project locks are not part of storage');
  });
});

test('ensureBlobFromSource writes content-addressed blob atomically and reuses valid blobs', async () => {
  const dir = makeTempDir('storage-test-');
  try {
    const storage = new Storage(dir);
    await storage.init();
    const src = join(dir, 'source.bin');
    const content = Buffer.from('hello feedstock\n');
    writeFileSync(src, content);
    const hash = sha(content);

    assert.equal(await storage.blobExists(hash), false);
    const first = await storage.ensureBlobFromSource(src, hash);
    assert.equal(first.reused, false);
    assert.equal(first.bytes, content.length);
    assert.equal(readFileSync(storage.blobPath(hash)).toString(), content.toString());
    assert.deepEqual(readdirSync(join(dir, 'tmp')), [], 'no temp files remain after atomic rename');

    // A second ingest of the same content reuses the valid blob without rewriting it.
    const before = statSync(storage.blobPath(hash));
    const second = await storage.ensureBlobFromSource(src, hash);
    assert.equal(second.reused, true);
    const after = statSync(storage.blobPath(hash));
    assert.equal(after.ino, before.ino);
    assert.equal(after.mtimeMs, before.mtimeMs);

    // A corrupted existing blob is detected and rewritten from the source.
    writeFileSync(storage.blobPath(hash), 'tampered');
    assert.equal(await storage.verifyBlob(hash), false);
    const third = await storage.ensureBlobFromSource(src, hash);
    assert.equal(third.reused, false);
    assert.equal(readFileSync(storage.blobPath(hash)).toString(), content.toString());
    assert.equal(await storage.verifyBlob(hash), true);
  } finally {
    removeDir(dir);
  }
});

test('ensureBlobFromSource rejects a content hash mismatch and leaves no blob or temp file', async () => {
  await withStorage(async ({ storage, dir }) => {
    const src = join(dir, 'source.bin');
    writeFileSync(src, 'actual content');
    const requested = sha('different content');
    await assert.rejects(
      () => storage.ensureBlobFromSource(src, requested),
      (err: unknown) => err instanceof BlobHashMismatchError,
    );
    assert.equal(existsSync(storage.blobPath(requested)), false);
    assert.deepEqual(readdirSync(join(dir, 'tmp')), []);
  });
});

test('ensureBlobFromSource reports unreadable/missing source files as SourceReadError', async () => {
  await withStorage(async ({ storage, dir }) => {
    const missing = join(dir, 'nope.bin');
    await assert.rejects(
      () => storage.ensureBlobFromSource(missing, 'a'.repeat(64)),
      (err: unknown) => err instanceof SourceReadError,
    );
    const dirPath = join(dir, 'somedir');
    mkdirSync(dirPath);
    await assert.rejects(
      () => storage.ensureBlobFromSource(dirPath, 'a'.repeat(64)),
      (err: unknown) => err instanceof SourceReadError,
    );
    assert.deepEqual(readdirSync(join(dir, 'tmp')), []);
  });
});

test('manifests are immutable: existing manifest content is kept', async () => {
  await withStorage(async ({ storage }) => {
    const key = projectKey('alpha');
    const hash = 'c'.repeat(64);
    await storage.writeManifest(manifest(hash));
    const p = storage.manifestPath(key, hash);
    const first = readFileSync(p, 'utf8');
    await storage.writeManifest({ ...manifest(hash), project: { name: 'alpha', summary: 'changed', tags: [] } });
    assert.equal(readFileSync(p, 'utf8'), first);
    const loaded = await storage.readManifest(key, hash);
    assert.deepEqual(loaded, manifest(hash));
    assert.deepEqual((await storage.listManifests(key)).map((m) => m.snapshot_hash), [hash]);
    assert.deepEqual(await storage.listManifests(projectKey('unknown')), []);
  });
});

test('current and pending pointers are atomic JSON files', async () => {
  await withStorage(async ({ storage, dir }) => {
    const key = projectKey('alpha');
    const hash = 'd'.repeat(64);
    assert.equal(await storage.readCurrent(key), null);
    assert.equal(await storage.readPending(key), null);
    await storage.writeCurrent(key, hash);
    assert.deepEqual(JSON.parse(readFileSync(storage.currentPath(key), 'utf8')), { snapshot_hash: hash });
    assert.equal(await storage.readCurrent(key), hash);
    await storage.writePending(key, hash, 'prepared');
    assert.deepEqual(JSON.parse(readFileSync(storage.pendingPath(key), 'utf8')), {
      snapshot_hash: hash,
      phase: 'prepared',
    });
    assert.deepEqual(await storage.readPending(key), { snapshot_hash: hash, phase: 'prepared' });
    await storage.writePending(key, hash, 'submitted');
    assert.deepEqual(await storage.readPending(key), { snapshot_hash: hash, phase: 'submitted' });
    await storage.removePending(key);
    assert.equal(await storage.readPending(key), null);
    assert.deepEqual(readdirSync(join(dir, 'tmp')), []);
  });
});

test('recovery: submitted pending with manifest switches current and deletes pending', async () => {
  const dir = makeTempDir('storage-test-');
  try {
    const key = projectKey('alpha');
    const oldHash = '1'.repeat(64);
    const newHash = '2'.repeat(64);
    // Build committed state (old snapshot is current; new snapshot manifest exists).
    const s1 = new Storage(dir);
    await s1.init();
    await s1.writeManifest(manifest(oldHash));
    await s1.writeCurrent(key, oldHash);
    await s1.writeManifest(manifest(newHash));
    await s1.writePending(key, newHash, 'submitted');
    // Leftover temp from the interrupted switch.
    writeFileSync(join(dir, 'tmp', `current.json.${Date.now()}.tmp`), '{"snapshot_hash":');

    const s2 = new Storage(dir);
    const report = await s2.init();
    assert.equal(await s2.readCurrent(key), newHash);
    assert.equal(await s2.readPending(key), null);
    assert.deepEqual(readdirSync(join(dir, 'tmp')), []);
    assert.deepEqual(report.recovered, [key]);
    assert.deepEqual(report.discarded, []);
    assert.equal(report.tmpEntriesRemoved, 1);
    // Historical manifest is retained.
    assert.equal(existsSync(s2.manifestPath(key, oldHash)), true);
  } finally {
    removeDir(dir);
  }
});

test('recovery: prepared pending is discarded and current is unchanged', async () => {
  const dir = makeTempDir('storage-test-');
  try {
    const key = projectKey('alpha');
    const oldHash = '3'.repeat(64);
    const newHash = '4'.repeat(64);
    const s1 = new Storage(dir);
    await s1.init();
    await s1.writeManifest(manifest(oldHash));
    await s1.writeCurrent(key, oldHash);
    await s1.writePending(key, newHash, 'prepared');

    const s2 = new Storage(dir);
    const report = await s2.init();
    assert.equal(await s2.readCurrent(key), oldHash);
    assert.equal(await s2.readPending(key), null);
    assert.deepEqual(report.recovered, []);
    assert.deepEqual(report.discarded, [key]);
  } finally {
    removeDir(dir);
  }
});

test('recovery: submitted pending with missing manifest is discarded; corrupt pending is removed', async () => {
  const dir = makeTempDir('storage-test-');
  try {
    const key = projectKey('alpha');
    const oldHash = '5'.repeat(64);
    const s1 = new Storage(dir);
    await s1.init();
    await s1.writeManifest(manifest(oldHash));
    await s1.writeCurrent(key, oldHash);
    await s1.writePending(key, '6'.repeat(64), 'submitted');
    const otherKey = projectKey('beta');
    writeFileSync(join(dir, 'pending', `${otherKey}.json`), '{not json');

    const s2 = new Storage(dir);
    const report = await s2.init();
    assert.equal(await s2.readCurrent(key), oldHash);
    assert.equal(await s2.readPending(key), null);
    assert.equal(existsSync(join(dir, 'pending', `${otherKey}.json`)), false);
    assert.deepEqual(report.recovered, []);
    assert.deepEqual(report.discarded.sort(), [key, otherKey].sort());
  } finally {
    removeDir(dir);
  }
});

test('recoverProjectPending reconciles only the requested project (crash before current switch)', async () => {
  await withStorage(async ({ storage, dir }) => {
    const key = projectKey('alpha');
    const other = projectKey('beta');
    const oldHash = '7'.repeat(64);
    const newHash = '8'.repeat(64);
    await storage.writeManifest(manifest(oldHash));
    await storage.writeManifest(manifest(newHash));
    await storage.writeManifest(manifest(oldHash, 'beta'));
    await storage.writeCurrent(key, oldHash);
    await storage.writePending(key, newHash, 'submitted');
    await storage.writePending(other, oldHash, 'submitted');
    assert.equal(await storage.recoverProjectPending(key), 'recovered');
    assert.equal(await storage.readCurrent(key), newHash);
    assert.equal(await storage.readPending(key), null);
    // The other project's pending state is untouched until its own recovery runs.
    assert.equal((await storage.readPending(other))?.phase, 'submitted');
    assert.equal(await storage.recoverProjectPending(key), 'none');
    assert.equal(await storage.recoverProjectPending(other), 'recovered');
    assert.deepEqual(readdirSync(join(dir, 'tmp')), []);
  });
});

test('writeFileAtomic leaves no temp file and preserves the existing target when rename fails', async () => {
  const dir = makeTempDir('storage-test-');
  try {
    const tmpDir = join(dir, 'tmp');
    mkdirSync(tmpDir, { recursive: true });
    const target = join(dir, 'target.json');
    writeFileSync(target, 'old');
    await writeFileAtomic(target, 'new\n', tmpDir);
    assert.equal(readFileSync(target, 'utf8'), 'new\n');
    assert.deepEqual(readdirSync(tmpDir), []);

    // Target is a non-empty directory: rename must fail; the temp file must be cleaned up
    // and the existing directory left intact.
    const dirTarget = join(dir, 'dir-target');
    mkdirSync(dirTarget);
    writeFileSync(join(dirTarget, 'keep'), 'keep');
    await assert.rejects(writeFileAtomic(dirTarget, 'data', tmpDir));
    assert.deepEqual(readdirSync(tmpDir), []);
    assert.equal(readFileSync(join(dirTarget, 'keep'), 'utf8'), 'keep');
  } finally {
    removeDir(dir);
  }
});

test('readManifest rejects corrupt or mismatched manifests with StorageError', async () => {
  await withStorage(async ({ storage, dir }) => {
    const key = projectKey('alpha');
    const hash = '9'.repeat(64);
    mkdirSync(join(dir, 'manifests', key), { recursive: true });
    writeFileSync(storage.manifestPath(key, hash), '{bad');
    await assert.rejects(() => storage.readManifest(key, hash), (e: unknown) => e instanceof StorageError);
    writeFileSync(storage.manifestPath(key, hash), JSON.stringify({ ...manifest('e'.repeat(64)), snapshot_hash: 'e'.repeat(64) }));
    await assert.rejects(() => storage.readManifest(key, hash), (e: unknown) => e instanceof StorageError);
  });
});

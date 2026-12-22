// Local content-addressed storage for the connector.
//
// Layout under storage_dir:
//   blobs/sha256/<sha256>                  immutable raw file bytes
//   manifests/<projectKey>/<snapshot>.json immutable snapshot manifest
//   current/<projectKey>.json              {"snapshot_hash": "..."} current pointer
//   pending/<projectKey>.json              {"snapshot_hash": "...", "phase": "prepared"|"submitted"}
//   locks/<projectKey>/                    cross-process per-project ingest lock (owner token + lease mtime)
//   tmp/                                   half-written files; cleaned on startup
//
// projectKey = SHA-256(project_name) lowercase hex.

import { randomBytes } from 'node:crypto';
import { createHash } from 'node:crypto';
import { createReadStream } from 'node:fs';
import {
  copyFile,
  mkdir,
  open,
  readFile,
  readdir,
  rename,
  rm,
  stat,
  unlink,
  utimes,
} from 'node:fs/promises';
import { basename, dirname, join } from 'node:path';
import { projectKey } from './canonical';
import type { Classification, PendingPhase, PendingState, SnapshotManifest } from './types';
import { isPlainObject, isSha256Hex } from './validation';
import { SNAPSHOT_HASH_ALGORITHM } from './types';

export class StorageError extends Error {
  readonly code: string;

  constructor(code: string, message: string) {
    super(message);
    this.name = 'StorageError';
    this.code = code;
  }
}

/** The source file on local disk is missing or unreadable. */
export class SourceReadError extends Error {
  constructor() {
    super('local source file is missing or unreadable');
    this.name = 'SourceReadError';
  }
}

/** The bytes read from the local source do not match the requested content hash. */
export class BlobHashMismatchError extends Error {
  constructor() {
    super('content hash does not match the local source file');
    this.name = 'BlobHashMismatchError';
  }
}

export interface RecoveryReport {
  tmpEntriesRemoved: number;
  recovered: string[];
  discarded: string[];
}

async function fsyncDir(dir: string): Promise<void> {
  try {
    const handle = await open(dir, 'r');
    try {
      await handle.sync();
    } finally {
      await handle.close();
    }
  } catch {
    // Directory fsync is best-effort (not supported on every filesystem/platform).
  }
}

function tempName(target: string, tmpDir: string): string {
  return join(tmpDir, `${basename(target)}.${Date.now()}.${randomBytes(4).toString('hex')}.tmp`);
}

/**
 * Atomically replace/install a small file: write a temp file in tmpDir, fsync it,
 * rename over the target, fsync the target directory. On failure the temp file is
 * removed and the previous target is untouched.
 */
export async function writeFileAtomic(target: string, data: string | Buffer, tmpDir: string): Promise<void> {
  const tmp = tempName(target, tmpDir);
  let handle: Awaited<ReturnType<typeof open>> | undefined;
  try {
    handle = await open(tmp, 'wx', 0o600);
    await handle.writeFile(data);
    await handle.sync();
    await handle.close();
    handle = undefined;
    await rename(tmp, target);
    await fsyncDir(dirname(target));
  } catch (err) {
    if (handle) {
      try {
        await handle.close();
      } catch {
        /* ignore */
      }
    }
    try {
      await unlink(tmp);
    } catch {
      /* ignore */
    }
    throw err;
  }
}

async function hashFile(path: string): Promise<string> {
  return await new Promise<string>((resolvePromise, reject) => {
    const hash = createHash('sha256');
    const stream = createReadStream(path);
    stream.on('error', (err) => reject(err));
    stream.on('data', (chunk) => hash.update(chunk));
    stream.on('end', () => resolvePromise(hash.digest('hex')));
  });
}

function validateManifestShape(value: unknown, expectedKey: string, expectedHash: string): SnapshotManifest {
  if (!isPlainObject(value)) throw new StorageError('corrupt_manifest', 'manifest is not an object');
  if (value.schema_version !== '1') throw new StorageError('corrupt_manifest', 'manifest schema_version is invalid');
  if (value.snapshot_hash_algorithm !== SNAPSHOT_HASH_ALGORITHM) {
    throw new StorageError('corrupt_manifest', 'manifest hash algorithm is invalid');
  }
  if (!isSha256Hex(value.snapshot_hash) || value.snapshot_hash !== expectedHash) {
    throw new StorageError('corrupt_manifest', 'manifest snapshot hash does not match its path');
  }
  const project = value.project;
  if (!isPlainObject(project) || typeof project.name !== 'string' || typeof project.summary !== 'string') {
    throw new StorageError('corrupt_manifest', 'manifest project is invalid');
  }
  if (projectKey(project.name) !== expectedKey) {
    throw new StorageError('corrupt_manifest', 'manifest project does not match its directory');
  }
  if (!Array.isArray(project.tags) || project.tags.some((tag) => typeof tag !== 'string')) {
    throw new StorageError('corrupt_manifest', 'manifest tags are invalid');
  }
  if (!Array.isArray(value.files) || value.files.length === 0) {
    throw new StorageError('corrupt_manifest', 'manifest files are invalid');
  }
  const files = value.files.map((entry) => {
    if (!isPlainObject(entry)) throw new StorageError('corrupt_manifest', 'manifest file entry is invalid');
    const { path, content_hash: contentHash, summary, classification } = entry;
    if (
      typeof path !== 'string' ||
      !isSha256Hex(contentHash) ||
      typeof summary !== 'string' ||
      (classification !== 'L1' && classification !== 'L2')
    ) {
      throw new StorageError('corrupt_manifest', 'manifest file entry is invalid');
    }
    return { path, content_hash: contentHash, summary, classification: classification as Classification };
  });
  const allowed = new Set([
    'schema_version',
    'snapshot_hash_algorithm',
    'snapshot_hash',
    'project',
    'files',
  ]);
  if (Object.keys(value).some((key) => !allowed.has(key))) {
    throw new StorageError('corrupt_manifest', 'manifest has unknown fields');
  }
  return {
    schema_version: '1',
    snapshot_hash_algorithm: SNAPSHOT_HASH_ALGORITHM,
    snapshot_hash: value.snapshot_hash,
    project: { name: project.name, summary: project.summary, tags: [...project.tags] },
    files,
  };
}

export const DEFAULT_PROJECT_LOCK_LEASE_MS = 30_000;

export interface ProjectLockOptions {
  /** A lock whose lease mtime is older than this is considered abandoned and may be reclaimed. */
  leaseMs?: number;
}

export interface ProjectLockHandle {
  readonly key: string;
  /** Release the lock; only removes the lock when this handle still owns it. */
  release(): Promise<void>;
}

export class Storage {
  readonly root: string;
  readonly blobsDir: string;
  readonly manifestsDir: string;
  readonly currentDir: string;
  readonly pendingDir: string;
  readonly locksDir: string;
  readonly tmpDir: string;

  constructor(root: string) {
    this.root = root;
    this.blobsDir = join(root, 'blobs', 'sha256');
    this.manifestsDir = join(root, 'manifests');
    this.currentDir = join(root, 'current');
    this.pendingDir = join(root, 'pending');
    this.locksDir = join(root, 'locks');
    this.tmpDir = join(root, 'tmp');
  }

  /** Create the layout, clean tmp/, and apply pending recovery. */
  async init(): Promise<RecoveryReport> {
    await mkdir(this.blobsDir, { recursive: true });
    await mkdir(this.manifestsDir, { recursive: true });
    await mkdir(this.currentDir, { recursive: true });
    await mkdir(this.pendingDir, { recursive: true });
    await mkdir(this.locksDir, { recursive: true });
    await mkdir(this.tmpDir, { recursive: true });
    return this.recover();
  }

  lockPath(key: string): string {
    return join(this.locksDir, key);
  }

  /**
   * Acquire the cross-process per-project ingest lock.
   *
   * The lock is an atomically created directory under locks/<projectKey>/. Its mtime is the lease
   * timestamp and is refreshed periodically while held; a crashed holder's lock becomes reclaimable
   * after leaseMs. An owner token file guards release/takeover so an old holder never deletes a lock
   * that another process acquired after the lease expired. Returns null when another live holder
   * owns the lock (callers map this to 409 connector.conflict).
   */
  async acquireProjectLock(key: string, options: ProjectLockOptions = {}): Promise<ProjectLockHandle | null> {
    const leaseMs = options.leaseMs ?? DEFAULT_PROJECT_LOCK_LEASE_MS;
    if (!Number.isFinite(leaseMs) || leaseMs < 1) throw new StorageError('invalid_lock_lease', 'lock lease must be positive');
    const lockDir = this.lockPath(key);
    const token = randomBytes(16).toString('hex');
    await mkdir(this.locksDir, { recursive: true });
    await mkdir(this.tmpDir, { recursive: true });

    for (let attempt = 0; attempt < 5; attempt += 1) {
      try {
        await mkdir(lockDir);
      } catch (err) {
        if ((err as NodeJS.ErrnoException).code !== 'EEXIST') throw err;
        let info;
        try {
          info = await stat(lockDir);
        } catch (statErr) {
          if ((statErr as NodeJS.ErrnoException).code === 'ENOENT') continue;
          throw statErr;
        }
        const ageMs = Date.now() - info.mtimeMs;
        if (ageMs <= leaseMs) return null;
        // Move the abandoned lock aside atomically: only one contender wins the rename, so a fresh
        // lock created by another contender is never deleted by a slower stale reclaimer.
        const stale = `${lockDir}.stale.${randomBytes(6).toString('hex')}`;
        try {
          await rename(lockDir, stale);
        } catch (renameErr) {
          if ((renameErr as NodeJS.ErrnoException).code === 'ENOENT') continue;
          throw renameErr;
        }
        await rm(stale, { recursive: true, force: true }).catch(() => undefined);
        continue;
      }

      try {
        await writeFileAtomic(join(lockDir, 'owner'), `${token}\n`, this.tmpDir);
      } catch (err) {
        await rm(lockDir, { recursive: true, force: true }).catch(() => undefined);
        throw err;
      }
      const now = new Date();
      await utimes(lockDir, now, now).catch(() => undefined);
      const refreshMs = Math.max(20, Math.floor(leaseMs / 3));
      const timer = setInterval(() => {
        const stamp = new Date();
        void utimes(lockDir, stamp, stamp).catch(() => undefined);
      }, refreshMs);
      timer.unref?.();

      let released = false;
      return {
        key,
        release: async () => {
          if (released) return;
          released = true;
          clearInterval(timer);
          let owner = '';
          try {
            owner = (await readFile(join(lockDir, 'owner'), 'utf8')).trim();
          } catch {
            return;
          }
          if (owner !== token) return;
          await rm(lockDir, { recursive: true, force: true }).catch(() => undefined);
        },
      };
    }
    return null;
  }

  blobPath(hash: string): string {
    return join(this.blobsDir, hash);
  }

  manifestPath(key: string, snapshotHash: string): string {
    return join(this.manifestsDir, key, `${snapshotHash}.json`);
  }

  currentPath(key: string): string {
    return join(this.currentDir, `${key}.json`);
  }

  pendingPath(key: string): string {
    return join(this.pendingDir, `${key}.json`);
  }

  async hashLocalFile(path: string): Promise<string> {
    return hashFile(path);
  }

  async blobExists(hash: string): Promise<boolean> {
    if (!isSha256Hex(hash)) return false;
    try {
      const info = await stat(this.blobPath(hash));
      return info.isFile();
    } catch {
      return false;
    }
  }

  /** True only when the blob exists and its bytes hash to its name. */
  async verifyBlob(hash: string): Promise<boolean> {
    if (!isSha256Hex(hash)) return false;
    const path = this.blobPath(hash);
    try {
      const info = await stat(path);
      if (!info.isFile()) return false;
    } catch {
      return false;
    }
    try {
      return (await hashFile(path)) === hash;
    } catch {
      return false;
    }
  }

  /**
   * Validate `localPath` against `expectedHash` and make sure the blob exists and is
   * valid. Writes via tmp/<hash>.<ts>.<rand>.tmp -> fsync -> verify -> rename.
   * Throws SourceReadError or BlobHashMismatchError; on failure no temp/blob remains.
   */
  async ensureBlobFromSource(
    localPath: string,
    expectedHash: string,
  ): Promise<{ reused: boolean; bytes: number }> {
    // 1. Always validate the local source itself (even if a blob is already present).
    let sourceHash: string;
    try {
      sourceHash = await hashFile(localPath);
    } catch {
      throw new SourceReadError();
    }
    if (sourceHash !== expectedHash) throw new BlobHashMismatchError();
    let sourceInfo;
    try {
      sourceInfo = await stat(localPath);
    } catch {
      throw new SourceReadError();
    }
    if (!sourceInfo.isFile()) throw new SourceReadError();

    // 2. Reuse a valid existing blob.
    if (await this.verifyBlob(expectedHash)) {
      return { reused: true, bytes: sourceInfo.size };
    }

    // 3. Copy to a temp file, fsync, verify, then atomically rename into place.
    const tmp = join(this.tmpDir, `${expectedHash}.${Date.now()}.${randomBytes(4).toString('hex')}.tmp`);
    let handle: Awaited<ReturnType<typeof open>> | undefined;
    try {
      try {
        await copyFile(localPath, tmp);
      } catch {
        throw new SourceReadError();
      }
      handle = await open(tmp, 'r+');
      await handle.sync();
      await handle.close();
      handle = undefined;
      const copiedHash = await hashFile(tmp);
      if (copiedHash !== expectedHash) throw new BlobHashMismatchError();
      const target = this.blobPath(expectedHash);
      try {
        await rename(tmp, target);
      } catch (err) {
        // Another writer may have installed the same content concurrently (or the
        // platform refuses to replace an existing file). Reuse the target if valid.
        if (await this.verifyBlob(expectedHash)) {
          await unlink(tmp).catch(() => undefined);
          return { reused: true, bytes: sourceInfo.size };
        }
        throw err;
      }
      await fsyncDir(this.blobsDir);
      return { reused: false, bytes: sourceInfo.size };
    } catch (err) {
      if (handle) {
        try {
          await handle.close();
        } catch {
          /* ignore */
        }
      }
      await unlink(tmp).catch(() => undefined);
      throw err;
    }
  }

  /** Write an immutable manifest; an existing manifest at the same path is left untouched. */
  async writeManifest(manifest: SnapshotManifest): Promise<void> {
    const key = projectKey(manifest.project.name);
    const target = this.manifestPath(key, manifest.snapshot_hash);
    try {
      await stat(target);
      return;
    } catch {
      /* not present yet */
    }
    await mkdir(dirname(target), { recursive: true });
    await writeFileAtomic(target, JSON.stringify(manifest, null, 2) + '\n', this.tmpDir);
  }

  async readManifest(key: string, snapshotHash: string): Promise<SnapshotManifest> {
    let text: string;
    try {
      text = await readFile(this.manifestPath(key, snapshotHash), 'utf8');
    } catch {
      throw new StorageError('manifest_missing', 'manifest is missing');
    }
    let raw: unknown;
    try {
      raw = JSON.parse(text);
    } catch {
      throw new StorageError('corrupt_manifest', 'manifest is not valid JSON');
    }
    return validateManifestShape(raw, key, snapshotHash);
  }

  async listManifests(key: string): Promise<SnapshotManifest[]> {
    let entries: string[];
    try {
      entries = await readdir(join(this.manifestsDir, key));
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code === 'ENOENT') return [];
      throw err;
    }
    const hashes = entries
      .filter((name) => name.endsWith('.json'))
      .map((name) => name.slice(0, -'.json'.length))
      .filter((hash) => isSha256Hex(hash))
      .sort();
    const manifests: SnapshotManifest[] = [];
    for (const hash of hashes) {
      manifests.push(await this.readManifest(key, hash));
    }
    return manifests;
  }

  async readCurrent(key: string): Promise<string | null> {
    let text: string;
    try {
      text = await readFile(this.currentPath(key), 'utf8');
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code === 'ENOENT') return null;
      throw new StorageError('current_unreadable', 'current pointer is unreadable');
    }
    let raw: unknown;
    try {
      raw = JSON.parse(text);
    } catch {
      throw new StorageError('corrupt_current', 'current pointer is not valid JSON');
    }
    if (!isPlainObject(raw) || !isSha256Hex(raw.snapshot_hash)) {
      throw new StorageError('corrupt_current', 'current pointer is invalid');
    }
    return raw.snapshot_hash;
  }

  async writeCurrent(key: string, snapshotHash: string): Promise<void> {
    await writeFileAtomic(
      this.currentPath(key),
      JSON.stringify({ snapshot_hash: snapshotHash }) + '\n',
      this.tmpDir,
    );
  }

  async readPending(key: string): Promise<PendingState | null> {
    let text: string;
    try {
      text = await readFile(this.pendingPath(key), 'utf8');
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code === 'ENOENT') return null;
      throw new StorageError('pending_unreadable', 'pending state is unreadable');
    }
    let raw: unknown;
    try {
      raw = JSON.parse(text);
    } catch {
      throw new StorageError('corrupt_pending', 'pending state is not valid JSON');
    }
    if (
      !isPlainObject(raw) ||
      !isSha256Hex(raw.snapshot_hash) ||
      (raw.phase !== 'prepared' && raw.phase !== 'submitted')
    ) {
      throw new StorageError('corrupt_pending', 'pending state is invalid');
    }
    return { snapshot_hash: raw.snapshot_hash, phase: raw.phase };
  }

  async writePending(key: string, snapshotHash: string, phase: PendingPhase): Promise<void> {
    await writeFileAtomic(
      this.pendingPath(key),
      JSON.stringify({ snapshot_hash: snapshotHash, phase }) + '\n',
      this.tmpDir,
    );
  }

  async removePending(key: string): Promise<void> {
    try {
      await unlink(this.pendingPath(key));
      await fsyncDir(this.pendingDir);
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code !== 'ENOENT') throw err;
    }
  }

  /** Clean tmp/ and reconcile every pending marker (startup recovery). */
  async recover(): Promise<RecoveryReport> {
    const report: RecoveryReport = { tmpEntriesRemoved: 0, recovered: [], discarded: [] };
    let tmpEntries: string[] = [];
    try {
      tmpEntries = await readdir(this.tmpDir);
    } catch {
      tmpEntries = [];
    }
    for (const entry of tmpEntries) {
      try {
        await rm(join(this.tmpDir, entry), { recursive: true, force: true });
        report.tmpEntriesRemoved += 1;
      } catch {
        /* best effort */
      }
    }
    let pendingEntries: string[] = [];
    try {
      pendingEntries = await readdir(this.pendingDir);
    } catch {
      pendingEntries = [];
    }
    for (const entry of pendingEntries.sort()) {
      if (!entry.endsWith('.json')) continue;
      const key = entry.slice(0, -'.json'.length);
      if (!isSha256Hex(key)) continue;
      const outcome = await this.recoverProjectPending(key);
      if (outcome === 'recovered') report.recovered.push(key);
      else if (outcome === 'discarded') report.discarded.push(key);
    }
    return report;
  }

  /**
   * Reconcile one project's pending marker.
   *   submitted + manifest present -> switch current, delete pending ("recovered")
   *   submitted + manifest missing -> delete pending ("discarded")
   *   prepared                     -> delete pending ("discarded")
   *   corrupt pending              -> delete pending ("discarded")
   */
  async recoverProjectPending(key: string): Promise<'none' | 'recovered' | 'discarded'> {
    let pending: PendingState | null;
    try {
      pending = await this.readPending(key);
    } catch {
      await this.removePending(key).catch(() => undefined);
      return 'discarded';
    }
    if (pending === null) return 'none';
    if (pending.phase === 'submitted') {
      let manifest: SnapshotManifest | null = null;
      try {
        manifest = await this.readManifest(key, pending.snapshot_hash);
      } catch {
        manifest = null;
      }
      if (manifest !== null) {
        await this.writeCurrent(key, pending.snapshot_hash);
        await this.removePending(key);
        return 'recovered';
      }
      await this.removePending(key);
      return 'discarded';
    }
    await this.removePending(key);
    return 'discarded';
  }
}

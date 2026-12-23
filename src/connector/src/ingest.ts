// Ingest pipeline: local validation, classification resolution, blob/manifest
// preparation, center submission and atomic current-pointer switch.

import {
  canonicalSnapshot,
  projectKey,
  snapshotHash,
} from './canonical';
import type { CenterClient } from './center-client';
import { CenterUnavailableError } from './center-client';
import { Logger, errorMeta } from './logger';
import { ProblemError, problemFromCenterError, problemToError } from './problem';
import { Storage, SourceReadError, BlobHashMismatchError } from './storage';
import type {
  Classification,
  IngestRequest,
  IngestResult,
  ResolvedIngestFile,
  SnapshotManifest,
  ValidationIssue,
} from './types';
import { SNAPSHOT_HASH_ALGORITHM } from './types';
import {
  validateIngestRequest,
  validateIngestResult,
} from './validation';

export interface IngestHooks {
  /**
   * Test-only fault injection: invoked after the pending marker is "submitted"
   * and the manifest is written, before the current pointer switches. Throwing
   * simulates a crash in that window; the pending marker and manifest are left
   * in place for restart recovery.
   */
  beforeCurrentSwitch?: (info: { projectKey: string; snapshotHash: string }) => void | Promise<void>;
}

export interface IngestServiceDeps {
  storage: Storage;
  center: CenterClient;
  logger: Logger;
  hooks?: IngestHooks;
}

const RANK: Record<Classification, number> = { L1: 1, L2: 2 };

function parseBody(raw: string): unknown {
  try {
    return JSON.parse(raw);
  } catch {
    throw new ProblemError({
      status: 422,
      code: 'ingest.invalid_snapshot',
      detail: 'Request body is not valid JSON.',
      errors: [{ field: 'body', message: 'must be valid JSON' }],
    });
  }
}

function parseJsonOrNull(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return null;
  }
}

export class IngestService {
  private readonly storage: Storage;
  private readonly center: CenterClient;
  private readonly logger: Logger;
  private readonly hooks?: IngestHooks;
  /** In-process project locks: a project currently ingesting rejects concurrent requests. */
  private readonly locks = new Set<string>();

  constructor(deps: IngestServiceDeps) {
    this.storage = deps.storage;
    this.center = deps.center;
    this.logger = deps.logger;
    this.hooks = deps.hooks;
  }

  isLocked(key: string): boolean {
    return this.locks.has(key);
  }

  /** Handle one local ingest request body (already authenticated by the HTTP layer). */
  async ingest(rawBody: string, pat: string, requestId: string): Promise<IngestResult> {
    const request = validateIngestRequest(parseBody(rawBody));
    const key = projectKey(request.project.name);
    // The serving connector is the only ingest process (one-shot ingest containers call its local
    // API), so an in-process project lock is sufficient for the 409 connector.conflict semantics.
    if (this.locks.has(key)) {
      throw new ProblemError({
        status: 409,
        code: 'connector.conflict',
        detail: 'Another ingest for this project is already in progress; retry later.',
        headers: { 'Retry-After': '1' },
      });
    }
    this.locks.add(key);
    try {
      return await this.runLocked(key, request, pat, requestId);
    } finally {
      this.locks.delete(key);
    }
  }

  private async runLocked(
    key: string,
    request: IngestRequest,
    pat: string,
    requestId: string,
  ): Promise<IngestResult> {
    // Reconcile a leftover pending marker for this project (e.g. a previous switch failed).
    const recovered = await this.storage.recoverProjectPending(key);
    if (recovered !== 'none') {
      this.logger.info('reconciled pending snapshot before ingest', {
        request_id: requestId,
        outcome: recovered,
        project_key: key,
      });
    }

    // --- committed history (only manifests that were acknowledged by the center)
    const currentHash = await this.storage.readCurrent(key);
    const currentManifest =
      currentHash !== null ? await this.storage.readManifest(key, currentHash) : null;
    const history = await this.storage.listManifests(key);
    const allManifests = currentManifest && !history.some((m) => m.snapshot_hash === currentManifest.snapshot_hash)
      ? [currentManifest, ...history]
      : history;

    const recorded = new Map<string, Classification>();
    if (currentManifest) {
      for (const file of currentManifest.files) recorded.set(file.path, file.classification);
    }
    let projectMax: Classification | null = null;
    for (const manifest of allManifests) {
      for (const file of manifest.files) {
        if (!recorded.has(file.path)) recorded.set(file.path, file.classification);
        if (projectMax === null || RANK[file.classification] > RANK[projectMax]) {
          projectMax = file.classification;
        }
      }
    }

    // --- classification resolution (docs/catalog-search.md step 10 / section 4 step 2)
    const changeIssues: ValidationIssue[] = [];
    for (let i = 0; i < request.files.length; i += 1) {
      const file = request.files[i];
      const recordedClass = recorded.get(file.path);
      if (recordedClass !== undefined && file.classification !== undefined && file.classification !== recordedClass) {
        changeIssues.push({
          field: `files[${i}].classification`,
          message: `existing files cannot change classification (recorded ${recordedClass}, requested ${file.classification})`,
        });
      }
    }
    if (changeIssues.length > 0) {
      throw new ProblemError({
        status: 422,
        code: 'ingest.classification_change',
        detail: 'Existing files cannot change classification; the snapshot was not changed.',
        errors: changeIssues,
      });
    }

    const resolved: ResolvedIngestFile[] = [];
    const maxIssues: ValidationIssue[] = [];
    for (let i = 0; i < request.files.length; i += 1) {
      const file = request.files[i];
      const recordedClass = recorded.get(file.path);
      let classification: Classification;
      if (recordedClass !== undefined) {
        classification = file.classification ?? recordedClass;
      } else {
        classification = file.classification ?? 'L2';
        if (projectMax !== null && RANK[classification] > RANK[projectMax]) {
          maxIssues.push({
            field: `files[${i}].classification`,
            message: `new file classification ${classification} exceeds the project maximum ${projectMax}`,
          });
        }
      }
      resolved.push({
        path: file.path,
        local_disk_path: file.local_disk_path,
        summary: file.summary,
        content_hash: file.content_hash,
        classification,
      });
    }
    if (maxIssues.length > 0) {
      throw new ProblemError({
        status: 422,
        code: 'ingest.unsupported_classification',
        detail: 'New files cannot exceed the project maximum classification; the snapshot was not changed.',
        errors: maxIssues,
      });
    }

    // --- validate local source files (readable + content hash), before writing any blob
    const readIssues: ValidationIssue[] = [];
    const mismatchIssues: ValidationIssue[] = [];
    for (let i = 0; i < resolved.length; i += 1) {
      const file = resolved[i];
      let actual: string;
      try {
        actual = await this.storage.hashLocalFile(file.local_disk_path);
      } catch {
        readIssues.push({
          field: `files[${i}].local_disk_path`,
          message: 'local file is missing or unreadable',
        });
        continue;
      }
      if (actual !== file.content_hash) {
        mismatchIssues.push({
          field: `files[${i}].content_hash`,
          message: 'does not match the content of local_disk_path',
        });
      }
    }
    if (readIssues.length > 0) {
      throw new ProblemError({
        status: 422,
        code: 'validation.failed',
        detail: 'One or more local source files are missing or unreadable; the snapshot was not changed.',
        errors: readIssues,
      });
    }
    if (mismatchIssues.length > 0) {
      throw new ProblemError({
        status: 422,
        code: 'ingest.hash_mismatch',
        detail: 'The local file content does not match the declared content hash; the snapshot was not changed.',
        errors: mismatchIssues,
      });
    }

    // --- ensure content-addressed blobs (atomic write + verify; reuse valid existing blobs)
    const ensured = new Set<string>();
    for (let i = 0; i < resolved.length; i += 1) {
      const file = resolved[i];
      if (ensured.has(file.content_hash)) continue;
      try {
        await this.storage.ensureBlobFromSource(file.local_disk_path, file.content_hash);
        ensured.add(file.content_hash);
      } catch (err) {
        if (err instanceof SourceReadError) {
          throw new ProblemError({
            status: 422,
            code: 'validation.failed',
            detail: 'One or more local source files are missing or unreadable; the snapshot was not changed.',
            errors: [{ field: `files[${i}].local_disk_path`, message: 'local file is missing or unreadable' }],
          });
        }
        if (err instanceof BlobHashMismatchError) {
          throw new ProblemError({
            status: 422,
            code: 'ingest.hash_mismatch',
            detail: 'The local file content changed while preparing the snapshot; the snapshot was not changed.',
            errors: [{ field: `files[${i}].content_hash`, message: 'does not match the local file content' }],
          });
        }
        throw err;
      }
    }

    // --- canonical snapshot + manifest (hash covers resolved classifications only)
    const canonical = canonicalSnapshot(request.project, resolved);
    const hash = snapshotHash(canonical);
    const manifest: SnapshotManifest = {
      schema_version: '1',
      snapshot_hash_algorithm: SNAPSHOT_HASH_ALGORITHM,
      snapshot_hash: hash,
      project: canonical.project,
      files: canonical.files,
    };

    // --- pending(prepared) -> submit center -> pending(submitted) -> manifest -> current -> rm pending
    await this.storage.writePending(key, hash, 'prepared');

    let result: IngestResult;
    try {
      let response;
      try {
        response = await this.center.ingest(manifest, pat, requestId);
      } catch (err) {
        if (err instanceof CenterUnavailableError) {
          this.logger.warn('center ingest call failed', {
            request_id: requestId,
            project_key: key,
            ...errorMeta(err),
          });
          throw new ProblemError({
            status: 503,
            code: 'service.unavailable',
            detail: 'The center is unavailable; the current snapshot was not changed and the request can be retried.',
          });
        }
        throw err;
      }
      if (response.status < 200 || response.status >= 300) {
        const mapped = problemFromCenterError(parseJsonOrNull(response.bodyText), response.status, requestId, 'ingest');
        throw problemToError(mapped);
      }
      const parsed = parseJsonOrNull(response.bodyText);
      try {
        result = validateIngestResult(parsed);
      } catch (err) {
        if (err instanceof ProblemError) throw err;
        throw new ProblemError({
          status: 503,
          code: 'service.unavailable',
          detail: 'The center returned an invalid ingest response; the current snapshot was not changed.',
        });
      }
      if (result.snapshot_hash !== hash) {
        throw new ProblemError({
          status: 503,
          code: 'service.unavailable',
          detail: 'The center acknowledged a different snapshot hash; the current snapshot was not changed.',
        });
      }
    } catch (err) {
      // Center did not acknowledge (or returned a problem): discard the prepared marker.
      await this.storage.removePending(key).catch((cleanupErr) => {
        this.logger.warn('failed to clear pending marker after ingest error', {
          request_id: requestId,
          project_key: key,
          ...errorMeta(cleanupErr),
        });
      });
      throw err;
    }

    // Center acknowledged the snapshot. Write the immutable manifest and switch current.
    // A failure in this region leaves pending="submitted" + manifest for startup recovery
    // (and for reconciliation at the start of the next ingest for this project).
    try {
      await this.storage.writePending(key, hash, 'submitted');
      await this.storage.writeManifest(manifest);
      if (this.hooks?.beforeCurrentSwitch) {
        await this.hooks.beforeCurrentSwitch({ projectKey: key, snapshotHash: hash });
      }
      await this.storage.writeCurrent(key, hash);
    } catch (err) {
      this.logger.error('failed to switch current snapshot after center acknowledgement', {
        request_id: requestId,
        project_key: key,
        ...errorMeta(err),
      });
      throw err;
    }

    await this.storage.removePending(key).catch((err) => {
      this.logger.warn('failed to clear pending marker after snapshot switch', {
        request_id: requestId,
        project_key: key,
        ...errorMeta(err),
      });
    });

    this.logger.info('snapshot committed', {
      request_id: requestId,
      project_key: key,
      status: result.status,
      file_count: manifest.files.length,
    });
    return result;
  }
}

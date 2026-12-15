// Fetch pipeline: redeem the one-time ticket with the center, resolve the current
// local snapshot, verify the local blob, and return a plan for streaming.

import { stat } from 'node:fs/promises';
import { projectKey } from './canonical';
import type { CenterClient } from './center-client';
import { CenterUnavailableError } from './center-client';
import { Logger, errorMeta } from './logger';
import {
  ProblemError,
  problemFromCenterError,
  problemToError,
} from './problem';
import { Storage } from './storage';
import { validateRedemptionResponse } from './validation';

export interface FetchPlan {
  projectKey: string;
  path: string;
  contentHash: string;
  blobPath: string;
  size: number;
  /** Basename used for Content-Disposition. */
  filename: string;
}

export interface FetchServiceDeps {
  storage: Storage;
  center: CenterClient;
  logger: Logger;
}

function unavailable(detail: string): ProblemError {
  return new ProblemError({ status: 503, code: 'service.unavailable', detail });
}

function parseJsonOrNull(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return null;
  }
}

export class FetchService {
  private readonly storage: Storage;
  private readonly center: CenterClient;
  private readonly logger: Logger;

  constructor(deps: FetchServiceDeps) {
    this.storage = deps.storage;
    this.center = deps.center;
    this.logger = deps.logger;
  }

  /**
   * Redeem `ticket` for `fileId` at the center and validate that this connector can
   * serve the exact file version. No file bytes are read/returned until this resolves.
   */
  async prepare(ticket: string, fileId: string, requestId: string): Promise<FetchPlan> {
    // 1. Redeem with the center before touching local data.
    let response;
    try {
      response = await this.center.redeem(
        { schema_version: '1', ticket, file_id: fileId },
        requestId,
      );
    } catch (err) {
      if (err instanceof CenterUnavailableError) {
        this.logger.warn('center ticket redemption failed', {
          request_id: requestId,
          ...errorMeta(err),
        });
        throw unavailable('The center is unavailable; the file was not served.');
      }
      throw err;
    }
    if (response.status < 200 || response.status >= 300) {
      const mapped = problemFromCenterError(parseJsonOrNull(response.bodyText), response.status, requestId, 'redeem');
      throw problemToError(mapped);
    }
    const redemption = validateRedemptionResponse(parseJsonOrNull(response.bodyText));
    const file = redemption.file;
    if (file.file_id !== fileId) {
      throw unavailable('The center redemption response does not match the requested file.');
    }

    // 2. Resolve the current local snapshot for the returned project/path/hash.
    let key: string;
    let currentHash: string | null;
    try {
      key = projectKey(file.project_name);
      currentHash = await this.storage.readCurrent(key);
    } catch (err) {
      this.logger.warn('failed to read current snapshot pointer', {
        request_id: requestId,
        ...errorMeta(err),
      });
      throw unavailable('The requested file is not available from this connector.');
    }
    if (currentHash === null) {
      throw unavailable('The requested file is not available from this connector.');
    }
    let manifest;
    try {
      manifest = await this.storage.readManifest(key, currentHash);
    } catch (err) {
      this.logger.warn('failed to read current manifest', {
        request_id: requestId,
        ...errorMeta(err),
      });
      throw unavailable('The requested file is not available from this connector.');
    }
    if (manifest.snapshot_hash !== currentHash || manifest.project.name !== file.project_name) {
      throw unavailable('The requested file is not available from this connector.');
    }
    const entry = manifest.files.find((candidate) => candidate.path === file.path);
    if (entry === undefined || entry.content_hash !== file.content_hash) {
      throw unavailable('The requested file version is not available from this connector.');
    }

    // 3. Verify the local blob's SHA-256 before any bytes are sent.
    const blobPath = this.storage.blobPath(entry.content_hash);
    let valid = false;
    try {
      valid = await this.storage.verifyBlob(entry.content_hash);
    } catch {
      valid = false;
    }
    if (!valid) {
      this.logger.warn('local blob missing or failed hash verification', {
        request_id: requestId,
        project_key: key,
        content_hash: entry.content_hash,
      });
      throw unavailable('The local file content is missing or failed verification; the file was not served.');
    }
    let info;
    try {
      info = await stat(blobPath);
    } catch {
      throw unavailable('The local file content is missing or failed verification; the file was not served.');
    }
    if (!info.isFile()) {
      throw unavailable('The local file content is missing or failed verification; the file was not served.');
    }

    const slash = entry.path.lastIndexOf('/');
    const filename = slash >= 0 ? entry.path.slice(slash + 1) : entry.path;
    return {
      projectKey: key,
      path: entry.path,
      contentHash: entry.content_hash,
      blobPath,
      size: info.size,
      filename,
    };
  }
}

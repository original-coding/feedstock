// Local request/response validation for the connector (spec/schemas + canonicalization.md).

import { ProblemError } from './problem';
import type {
  Classification,
  IngestFileInput,
  IngestRequest,
  IngestResult,
  RedemptionResponse,
  ValidationIssue,
} from './types';

export const LOCAL_MAX_TAGS = 10;
export const MAX_PROJECT_NAME = 200;
export const MAX_SUMMARY = 4096;
export const MAX_TAG = 64;
export const MAX_PATH = 4096;
export const MAX_LOCAL_PATH = 4096;

export const SHA256_HEX_PATTERN = /^[a-f0-9]{64}$/;
const UUID_PATTERN = /^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/;

export function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

export function isUuid(value: unknown): value is string {
  return typeof value === 'string' && UUID_PATTERN.test(value);
}

export function isSha256Hex(value: unknown): value is string {
  return typeof value === 'string' && SHA256_HEX_PATTERN.test(value);
}

/** Count Unicode code points (JSON Schema length semantics), not UTF-16 units. */
export function codePointLength(value: string): number {
  let count = 0;
  for (const _ of value) count += 1;
  return count;
}

/**
 * Only a direct TCP peer on 127.0.0.1, ::1 or the IPv4-mapped ::ffff:127.0.0.1 is
 * considered local. Proxy headers are never consulted.
 */
export function isLoopbackPeer(address: string | undefined | null): boolean {
  if (typeof address !== 'string') return false;
  return address === '127.0.0.1' || address === '::1' || address === '::ffff:127.0.0.1';
}

export function isValidProjectName(value: string): boolean {
  if (value.length === 0 || value === '.' || value === '..') return false;
  if (value.includes('/') || value.includes('\u0000')) return false;
  return codePointLength(value) <= MAX_PROJECT_NAME;
}

/**
 * Relative POSIX path: no leading/trailing slash, no empty, "." or ".." segments,
 * no NUL, at most 4096 code points.
 */
export function isValidFilePath(value: string): boolean {
  if (value.length === 0) return false;
  if (codePointLength(value) > MAX_PATH) return false;
  if (value.includes('\u0000')) return false;
  if (value.startsWith('/') || value.endsWith('/')) return false;
  for (const segment of value.split('/')) {
    if (segment.length === 0 || segment === '.' || segment === '..') return false;
  }
  return true;
}

function isValidTag(value: string): boolean {
  if (value.length === 0 || value.includes('\u0000')) return false;
  return codePointLength(value) <= MAX_TAG;
}

function isValidSummary(value: string): boolean {
  if (value.length === 0) return false;
  return codePointLength(value) <= MAX_SUMMARY;
}

function isValidCodePointString(value: unknown, min: number, max: number): value is string {
  if (typeof value !== 'string') return false;
  const len = codePointLength(value);
  return len >= min && len <= max;
}

function invalidSnapshot(errors: ValidationIssue[], detail = 'The ingest snapshot is invalid.'): ProblemError {
  return new ProblemError({ status: 422, code: 'ingest.invalid_snapshot', detail, errors });
}

function validationFailed(errors: ValidationIssue[]): ProblemError {
  return new ProblemError({
    status: 422,
    code: 'validation.failed',
    detail: 'The ingest request failed validation.',
    errors,
  });
}

const TOP_LEVEL_KEYS = new Set(['schema_version', 'project', 'files']);
const PROJECT_KEYS = new Set(['name', 'summary', 'tags']);
const FILE_KEYS = new Set(['path', 'local_disk_path', 'summary', 'content_hash', 'classification']);

/**
 * Validate a local ingest request (schema ingest-request.json + connector-local
 * constraints) and return a typed copy.
 *
 * Order (matching notes/implementation.md 3.4/4):
 *   structure -> schema version -> empty files -> unsupported classification ->
 *   field constraints (validation.failed, including duplicate paths).
 */
export function validateIngestRequest(raw: unknown): IngestRequest {
  if (!isPlainObject(raw)) {
    throw invalidSnapshot([{ field: 'body', message: 'must be a JSON object' }], 'Request body must be a JSON object.');
  }

  // --- structure (schema_version presence is part of structure: missing => invalid snapshot)
  if (!('schema_version' in raw) || raw.schema_version === undefined) {
    throw invalidSnapshot([{ field: 'schema_version', message: 'is required' }], 'The ingest snapshot is missing schema_version.');
  }
  const unknownTop = Object.keys(raw).filter((key) => !TOP_LEVEL_KEYS.has(key));
  if (unknownTop.length > 0) {
    throw invalidSnapshot(unknownTop.map((field) => ({ field, message: 'unknown field' })));
  }
  if (typeof raw.schema_version !== 'string') {
    throw invalidSnapshot([{ field: 'schema_version', message: 'must be the string "1"' }]);
  }
  if (raw.schema_version !== '1') {
    throw new ProblemError({
      status: 422,
      code: 'version.unsupported',
      detail: 'schema_version is not supported; expected "1".',
    });
  }
  if (!isPlainObject(raw.project)) {
    throw invalidSnapshot([{ field: 'project', message: 'must be an object' }]);
  }
  if (!Array.isArray(raw.files)) {
    throw invalidSnapshot([{ field: 'files', message: 'must be an array' }]);
  }
  if (raw.files.length === 0) {
    throw new ProblemError({
      status: 422,
      code: 'ingest.empty_files',
      detail: 'The file list must not be empty.',
    });
  }

  // --- classification scan before field constraints: any value outside L1/L2 is rejected
  // (L3/L4, unknown strings, null, numbers); never downgraded.
  const classificationErrors: ValidationIssue[] = [];
  for (let i = 0; i < raw.files.length; i += 1) {
    const entry = raw.files[i];
    if (!isPlainObject(entry) || !('classification' in entry) || entry.classification === undefined) continue;
    const value = entry.classification;
    if (value !== 'L1' && value !== 'L2') {
      classificationErrors.push({
        field: `files[${i}].classification`,
        message: 'only L1 and L2 classifications are supported',
      });
    }
  }
  if (classificationErrors.length > 0) {
    throw new ProblemError({
      status: 422,
      code: 'ingest.unsupported_classification',
      detail: 'Only L1 and L2 classifications are supported.',
      errors: classificationErrors,
    });
  }

  // --- field constraints
  const issues: ValidationIssue[] = [];
  const project = raw.project;

  const unknownProject = Object.keys(project).filter((key) => !PROJECT_KEYS.has(key));
  for (const key of unknownProject) issues.push({ field: `project.${key}`, message: 'unknown field' });

  if (typeof project.name !== 'string') {
    issues.push({ field: 'project.name', message: 'must be a string' });
  } else if (!isValidProjectName(project.name)) {
    issues.push({
      field: 'project.name',
      message: `must be 1..${MAX_PROJECT_NAME} characters, must not be "." or "..", and must not contain "/" or NUL`,
    });
  }

  if (typeof project.summary !== 'string') {
    issues.push({ field: 'project.summary', message: 'must be a string' });
  } else if (!isValidSummary(project.summary)) {
    issues.push({ field: 'project.summary', message: `must be 1..${MAX_SUMMARY} characters` });
  }

  if (!Array.isArray(project.tags)) {
    issues.push({ field: 'project.tags', message: 'must be an array' });
  } else {
    if (project.tags.length > LOCAL_MAX_TAGS) {
      issues.push({
        field: 'project.tags',
        message: `must contain at most ${LOCAL_MAX_TAGS} tags on the local ingest API`,
      });
    }
    for (let i = 0; i < project.tags.length; i += 1) {
      const tag = project.tags[i];
      if (typeof tag !== 'string') {
        issues.push({ field: `project.tags[${i}]`, message: 'must be a string' });
      } else if (!isValidTag(tag)) {
        issues.push({ field: `project.tags[${i}]`, message: `must be 1..${MAX_TAG} characters and must not contain NUL` });
      }
    }
  }

  const seenPaths = new Map<string, number>();
  const normalizedFiles: IngestFileInput[] = [];
  for (let i = 0; i < raw.files.length; i += 1) {
    const entry = raw.files[i];
    if (!isPlainObject(entry)) {
      issues.push({ field: `files[${i}]`, message: 'must be an object' });
      continue;
    }
    const unknownFile = Object.keys(entry).filter((key) => !FILE_KEYS.has(key));
    for (const key of unknownFile) issues.push({ field: `files[${i}].${key}`, message: 'unknown field' });

    let pathValue: string | undefined;
    if (typeof entry.path !== 'string') {
      issues.push({ field: `files[${i}].path`, message: 'must be a string' });
    } else if (!isValidFilePath(entry.path)) {
      issues.push({
        field: `files[${i}].path`,
        message: `must be a relative POSIX path of 1..${MAX_PATH} characters without empty, "." or ".." segments and without NUL`,
      });
    } else {
      pathValue = entry.path;
      const first = seenPaths.get(entry.path);
      if (first !== undefined) {
        issues.push({ field: `files[${i}].path`, message: `duplicate path (first seen at files[${first}])` });
      } else {
        seenPaths.set(entry.path, i);
      }
    }

    if (typeof entry.local_disk_path !== 'string') {
      issues.push({ field: `files[${i}].local_disk_path`, message: 'must be a string' });
    } else if (!isValidCodePointString(entry.local_disk_path, 1, MAX_LOCAL_PATH)) {
      issues.push({ field: `files[${i}].local_disk_path`, message: `must be 1..${MAX_LOCAL_PATH} characters` });
    }

    if (typeof entry.summary !== 'string') {
      issues.push({ field: `files[${i}].summary`, message: 'must be a string' });
    } else if (!isValidSummary(entry.summary)) {
      issues.push({ field: `files[${i}].summary`, message: `must be 1..${MAX_SUMMARY} characters` });
    }

    if (typeof entry.content_hash !== 'string') {
      issues.push({ field: `files[${i}].content_hash`, message: 'must be a string' });
    } else if (!isSha256Hex(entry.content_hash)) {
      issues.push({ field: `files[${i}].content_hash`, message: 'must be 64 lowercase hexadecimal characters' });
    }

    // classification values were already validated above; absent means "inherit/default".
    const file: IngestFileInput = {
      path: pathValue ?? (typeof entry.path === 'string' ? entry.path : ''),
      local_disk_path: typeof entry.local_disk_path === 'string' ? entry.local_disk_path : '',
      summary: typeof entry.summary === 'string' ? entry.summary : '',
      content_hash: typeof entry.content_hash === 'string' ? entry.content_hash : '',
    };
    if (entry.classification !== undefined) file.classification = entry.classification as Classification;
    normalizedFiles.push(file);
  }

  if (issues.length > 0) throw validationFailed(issues);

  return {
    schema_version: '1',
    project: {
      name: project.name as string,
      summary: project.summary as string,
      tags: [...(project.tags as string[])],
    },
    files: normalizedFiles,
  };
}

function invalidCenterResponse(detail: string): ProblemError {
  return new ProblemError({ status: 503, code: 'service.unavailable', detail });
}

/** Validate the center's ingest result (spec/schemas/ingest-result.json). */
export function validateIngestResult(raw: unknown): IngestResult {
  if (!isPlainObject(raw)) throw invalidCenterResponse('The center returned an invalid ingest response.');
  const allowed = new Set(['schema_version', 'status', 'project_id', 'snapshot_hash']);
  if (Object.keys(raw).some((key) => !allowed.has(key))) {
    throw invalidCenterResponse('The center returned an invalid ingest response.');
  }
  const status = raw.status;
  if (
    raw.schema_version !== '1' ||
    (status !== 'created' && status !== 'updated' && status !== 'unchanged') ||
    !isUuid(raw.project_id) ||
    !isSha256Hex(raw.snapshot_hash)
  ) {
    throw invalidCenterResponse('The center returned an invalid ingest response.');
  }
  return {
    schema_version: '1',
    status,
    project_id: raw.project_id,
    snapshot_hash: raw.snapshot_hash,
  };
}

/** Validate the center's ticket redemption response (spec/schemas/ticket-redemption.json). */
export function validateRedemptionResponse(raw: unknown): RedemptionResponse {
  const bad = () => invalidCenterResponse('The center returned an invalid ticket redemption response.');
  if (!isPlainObject(raw)) throw bad();
  const allowed = new Set(['schema_version', 'user_id', 'action', 'file']);
  if (Object.keys(raw).some((key) => !allowed.has(key))) throw bad();
  if (raw.schema_version !== '1' || raw.action !== 'fetch_raw' || !isUuid(raw.user_id)) throw bad();
  const file = raw.file;
  if (!isPlainObject(file)) throw bad();
  const allowedFile = new Set(['file_id', 'project_id', 'project_name', 'path', 'content_hash']);
  if (Object.keys(file).some((key) => !allowedFile.has(key))) throw bad();
  if (
    !isUuid(file.file_id) ||
    !isUuid(file.project_id) ||
    !isValidCodePointString(file.project_name, 1, MAX_PROJECT_NAME) ||
    !isValidCodePointString(file.path, 1, MAX_PATH) ||
    !isSha256Hex(file.content_hash)
  ) {
    throw bad();
  }
  return {
    schema_version: '1',
    user_id: raw.user_id,
    action: 'fetch_raw',
    file: {
      file_id: file.file_id,
      project_id: file.project_id,
      project_name: file.project_name,
      path: file.path,
      content_hash: file.content_hash,
    },
  };
}

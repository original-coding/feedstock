// Snapshot canonicalization and hashing: spec/canonicalization.md (`sha256-jcs-v1`).
//
// Canonical snapshot = project {name, summary, sorted tags} + files sorted by path,
// each {path, content_hash, summary, resolved classification}. JSON is serialized
// with RFC 8785 JCS (UTF-8) and hashed with SHA-256.

import { createHash } from 'node:crypto';
import type {
  CanonicalFile,
  CanonicalProject,
  CanonicalSnapshot,
  Classification,
  IngestFileInput,
} from './types';

function compareUtf8(a: string, b: string): number {
  return Buffer.compare(Buffer.from(a, 'utf8'), Buffer.from(b, 'utf8'));
}

/** Sort tags by UTF-8 byte order; duplicates are preserved. */
export function sortTags(tags: readonly string[]): string[] {
  return [...tags].sort(compareUtf8);
}

/** Sort file entries by path UTF-8 byte order. */
export function sortFiles<T extends { path: string }>(files: readonly T[]): T[] {
  return [...files].sort((a, b) => compareUtf8(a.path, b.path));
}

export interface SnapshotProjectLike {
  name: string;
  summary: string;
  tags: readonly string[];
}

export interface SnapshotFileLike {
  path: string;
  content_hash: string;
  summary: string;
  classification: string;
}

/**
 * Build the canonical snapshot (the exact structure that enters the hash) from a
 * validated project and file list. Text values are used verbatim (no trim/case/Unicode
 * normalization). File input order and tag input order are irrelevant.
 */
export function canonicalSnapshot(
  project: SnapshotProjectLike,
  files: readonly SnapshotFileLike[],
): CanonicalSnapshot {
  const canonicalProject: CanonicalProject = {
    name: project.name,
    summary: project.summary,
    tags: sortTags(project.tags),
  };
  const canonicalFiles: CanonicalFile[] = sortFiles(files).map((file) => ({
    path: file.path,
    content_hash: file.content_hash,
    summary: file.summary,
    classification: file.classification as Classification,
  }));
  return { project: canonicalProject, files: canonicalFiles };
}

/** Build the canonical snapshot for resolved ingest input (used by the ingest pipeline). */
export function canonicalSnapshotFromInputs(
  project: SnapshotProjectLike,
  files: ReadonlyArray<IngestFileInput & { classification: Classification }>,
): CanonicalSnapshot {
  return canonicalSnapshot(project, files);
}

/**
 * RFC 8785 JSON Canonicalization Scheme serializer.
 *
 * The snapshot only contains strings, arrays and objects, but the implementation also
 * covers null/booleans/finite numbers so it can be reused for the hash preimage and in
 * tests. Object properties are ordered by UTF-16 code units; strings use JSON escaping
 * (minimal escaping, non-ASCII emitted as UTF-8); numbers use ECMAScript serialization.
 */
export function jcs(value: unknown): string {
  if (value === null) return 'null';
  switch (typeof value) {
    case 'boolean':
      return value ? 'true' : 'false';
    case 'number':
      if (!Number.isFinite(value)) throw new Error('JCS: non-finite numbers are not allowed');
      if (Object.is(value, -0)) return '0';
      return JSON.stringify(value);
    case 'string':
      return JSON.stringify(value);
    case 'object': {
      if (Array.isArray(value)) {
        return '[' + value.map((item) => jcs(item)).join(',') + ']';
      }
      const record = value as Record<string, unknown>;
      const keys = Object.keys(record)
        .filter((key) => record[key] !== undefined)
        .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
      return (
        '{' +
        keys.map((key) => JSON.stringify(key) + ':' + jcs(record[key])).join(',') +
        '}'
      );
    }
    default:
      throw new Error(`JCS: unsupported value type ${typeof value}`);
  }
}

export function sha256Hex(data: Buffer | string): string {
  return createHash('sha256').update(data).digest('hex');
}

/** SHA-256 of the JCS canonical JSON (UTF-8), lowercase hex. */
export function snapshotHash(snapshot: CanonicalSnapshot): string {
  return sha256Hex(Buffer.from(jcs(snapshot), 'utf8'));
}

/** Local storage key for a project: SHA-256(project_name) lowercase hex. */
export function projectKey(projectName: string): string {
  return sha256Hex(Buffer.from(projectName, 'utf8'));
}

/** Canonical JSON of a canonical snapshot (exposed for tests/diagnostics). */
export function canonicalJson(snapshot: CanonicalSnapshot): string {
  return jcs(snapshot);
}

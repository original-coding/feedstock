// Shared protocol and configuration types for the feedstock connector.
// Values marked with `schema_version: "1"` follow the v1 contract in spec/.

export type Classification = 'L1' | 'L2';

export const SUPPORTED_CLASSIFICATIONS: readonly Classification[] = ['L1', 'L2'];

export interface ProjectInput {
  name: string;
  summary: string;
  tags: string[];
}

export interface IngestFileInput {
  path: string;
  local_disk_path: string;
  summary: string;
  content_hash: string;
  classification?: Classification;
}

export interface IngestRequest {
  schema_version: '1';
  project: ProjectInput;
  files: IngestFileInput[];
}

export interface CanonicalProject {
  name: string;
  summary: string;
  tags: string[];
}

export interface CanonicalFile {
  path: string;
  content_hash: string;
  summary: string;
  classification: Classification;
}

/** Logical snapshot that enters the `sha256-jcs-v1` hash. */
export interface CanonicalSnapshot {
  project: CanonicalProject;
  files: CanonicalFile[];
}

export const SNAPSHOT_HASH_ALGORITHM = 'sha256-jcs-v1' as const;

/** Immutable snapshot manifest submitted to the center and stored locally. */
export interface SnapshotManifest extends CanonicalSnapshot {
  schema_version: '1';
  snapshot_hash_algorithm: typeof SNAPSHOT_HASH_ALGORITHM;
  snapshot_hash: string;
}

export type IngestStatus = 'created' | 'updated' | 'unchanged';

export interface IngestResult {
  schema_version: '1';
  status: IngestStatus;
  project_id: string;
  snapshot_hash: string;
}

export interface Heartbeat {
  schema_version: '1';
  fetch_url: string;
  software_version: string;
  disk_capacity_bytes: number;
  disk_used_bytes: number;
}

export interface RedemptionRequest {
  schema_version: '1';
  ticket: string;
  file_id: string;
}

export interface RedemptionFile {
  file_id: string;
  project_id: string;
  project_name: string;
  path: string;
  content_hash: string;
}

export interface RedemptionResponse {
  schema_version: '1';
  user_id: string;
  action: 'fetch_raw';
  file: RedemptionFile;
}

export interface ValidationIssue {
  field: string;
  message: string;
  code?: string;
}

export interface CurrentPointer {
  snapshot_hash: string;
}

export type PendingPhase = 'prepared' | 'submitted';

export interface PendingState {
  snapshot_hash: string;
  phase: PendingPhase;
}

/** Resolved per-file ingest input after validation and classification resolution. */
export interface ResolvedIngestFile {
  path: string;
  local_disk_path: string;
  summary: string;
  content_hash: string;
  classification: Classification;
}

// Connector PAT file location and reading rules shared by the local MCP endpoint,
// the download CLI and the instance control entry.
//
// The PAT always lives at `<data>/secrets/pat.txt`, where `<data>` is the directory that
// contains `connector.json` (not necessarily the parent of a custom `storage_dir`).
// Symlinks are followed; the final target must be a readable regular file containing a
// single UTF-8 token (no whitespace or control characters, at most 4096 bytes).

import { readFileSync, statSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { TextDecoder } from 'node:util';

export const CONNECTOR_PAT_MAX_BYTES = 4096;
// Surrounding whitespace/newlines are allowed around the token; cap the raw file read.
const CONNECTOR_PAT_FILE_MAX_BYTES = 8192;

/** Resolve the PAT path from the connector config file directory (or storage_dir parent fallback). */
export function connectorPatFilePath(config: { storage_dir: string }, configPath?: string): string {
  const dataDir = configPath !== undefined ? dirname(resolve(configPath)) : dirname(config.storage_dir);
  return join(dataDir, 'secrets', 'pat.txt');
}

export type ConnectorPatRead =
  | { pat: string }
  | { problem: 'missing' | 'empty' | 'invalid' };

/**
 * Read and validate the connector PAT file.
 * - `missing`: absent, unreadable, not a regular file (including symlinks to directories) or too large;
 * - `empty`: empty or whitespace-only;
 * - `invalid`: invalid UTF-8, contains whitespace/control characters, or exceeds 4096 bytes.
 */
export function readConnectorPatFile(patFile: string): ConnectorPatRead {
  let info;
  try {
    info = statSync(patFile);
  } catch {
    return { problem: 'missing' };
  }
  if (!info.isFile()) return { problem: 'missing' };
  if (info.size > CONNECTOR_PAT_FILE_MAX_BYTES) return { problem: 'invalid' };
  let raw: Buffer;
  try {
    raw = readFileSync(patFile);
  } catch {
    return { problem: 'missing' };
  }
  let text: string;
  try {
    text = new TextDecoder('utf-8', { fatal: true }).decode(raw);
  } catch {
    return { problem: 'invalid' };
  }
  const trimmed = text.trim();
  if (trimmed.length === 0) return { problem: 'empty' };
  if (/[\s\u0000-\u001f\u007f-\u009f]/.test(trimmed)) return { problem: 'invalid' };
  if (Buffer.byteLength(trimmed, 'utf8') > CONNECTOR_PAT_MAX_BYTES) return { problem: 'invalid' };
  return { pat: trimmed };
}

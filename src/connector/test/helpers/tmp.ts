import { mkdirSync, mkdtempSync, rmSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';

/** src/connector (the package root). */
export const CONNECTOR_ROOT = resolve(__dirname, '../..');
/** Repository root (worktree root). */
export const REPO_ROOT = resolve(CONNECTOR_ROOT, '../..');
/** Scratch directory inside the package (gitignored); never rely on system /tmp. */
export const TMP_ROOT = join(CONNECTOR_ROOT, 'tmp');

export function makeTempDir(prefix: string): string {
  mkdirSync(TMP_ROOT, { recursive: true });
  return mkdtempSync(join(TMP_ROOT, prefix));
}

export function removeDir(dir: string): void {
  rmSync(dir, { recursive: true, force: true });
}

export function ensureDir(dir: string): void {
  mkdirSync(dirname(dir), { recursive: true });
}

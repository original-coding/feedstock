// Shared helpers for setup test files.

import { spawn } from 'node:child_process';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { CONNECTOR_ROOT } from './tmp';
import { FakeSetupCenter, type FakeSetupCenterOptions } from './fake-setup-center';
import { makeTestIo, type TestIo } from './setup-io';
import { runSetup } from '../../src/setup';
import { certificateFingerprint } from '../../src/setup-tls';
import type { TestCerts } from './certs';

export const CLI_ENTRY = join(CONNECTOR_ROOT, 'dist', 'cli.js');

export function sleep(ms: number): Promise<void> {
  return new Promise((resolvePromise) => setTimeout(resolvePromise, ms));
}

export async function waitFor(predicate: () => boolean, timeoutMs = 5000, label = 'condition'): Promise<void> {
  const start = Date.now();
  while (!predicate()) {
    if (Date.now() - start > timeoutMs) throw new Error(`timed out waiting for ${label}`);
    await sleep(20);
  }
}

export interface ChildResult {
  status: number | null;
  stdout: string;
  stderr: string;
}

export function runNode(args: string[], env: NodeJS.ProcessEnv = {}): Promise<ChildResult> {
  return new Promise<ChildResult>((resolvePromise, reject) => {
    const child = spawn(process.execPath, args, {
      cwd: CONNECTOR_ROOT,
      env: { ...process.env, FEEDSTOCK_PAT: '', FEEDSTOCK_PAT_FILE: '', ...env },
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (chunk: Buffer) => {
      stdout += chunk.toString('utf8');
    });
    child.stderr.on('data', (chunk: Buffer) => {
      stderr += chunk.toString('utf8');
    });
    const timer = setTimeout(() => {
      child.kill('SIGKILL');
      reject(new Error(`child timed out: ${args.join(' ')}`));
    }, 30_000);
    child.on('error', (err) => {
      clearTimeout(timer);
      reject(err);
    });
    child.on('close', (code) => {
      clearTimeout(timer);
      resolvePromise({ status: code, stdout, stderr });
    });
  });
}

export function caFingerprintOf(certs: TestCerts): string {
  return certificateFingerprint(readFileSync(certs.caCert, 'utf8'));
}

export function writePatFile(dir: string, token: string, name = 'existing.pat'): string {
  const path = join(dir, name);
  writeFileSync(path, `${token}\n`, { mode: 0o600 });
  return path;
}

export function writeSecretFile(dir: string, name: string, content: string): string {
  const path = join(dir, name);
  writeFileSync(path, content, { mode: 0o600 });
  return path;
}

export interface RunOptions {
  env?: NodeJS.ProcessEnv;
  interactive?: boolean;
  answers?: Record<string, string | ((question: string) => string)>;
  stdin?: string;
  elevated?: boolean;
  platform?: NodeJS.Platform;
  runCommand?: (command: string, args: string[], options?: { interactive?: boolean }) => { status: number | null; error?: string };
}

export interface RunOutcome {
  code: number;
  stdout: string;
  stderr: string;
  prompts: string[];
  io: TestIo;
}

export async function runSetupWithIo(argv: string[], options: RunOptions = {}): Promise<RunOutcome> {
  const io = makeTestIo({
    env: options.env ?? {},
    interactive: options.interactive ?? false,
    answers: options.answers ?? {},
    stdin: options.stdin ?? '',
    elevated: options.elevated ?? false,
    ...(options.platform !== undefined ? { platform: options.platform } : {}),
    ...(options.runCommand !== undefined ? { runCommand: options.runCommand } : {}),
  });
  const code = await runSetup(argv, io.io);
  return { code, stdout: io.stdout(), stderr: io.stderr(), prompts: io.prompts, io };
}

export interface FakeTrustRoot {
  root: string;
  bundle: string;
  anchor: string;
  anchorDir: string;
}

/**
 * Isolated fake Linux trust root for setup tests: points CONNECTOR_CA_TRUST_ROOT at a temp
 * directory with Ubuntu markers and a bundle that either trusts `certs.caCert` or not, so tests
 * never read or modify the host trust store. Pair with a fake `runCommand` for install paths.
 */
export function makeFakeTrustRoot(
  dir: string,
  certs: TestCerts,
  options: { trusted?: boolean } = {},
): FakeTrustRoot {
  const root = join(dir, 'trust-root');
  const bundle = join(root, 'etc', 'ssl', 'certs', 'ca-certificates.crt');
  const anchorDir = join(root, 'usr', 'local', 'share', 'ca-certificates');
  mkdirSync(join(root, 'etc'), { recursive: true });
  mkdirSync(join(bundle, '..'), { recursive: true });
  mkdirSync(anchorDir, { recursive: true });
  writeFileSync(join(root, 'etc', 'os-release'), 'ID=ubuntu\n');
  writeFileSync(bundle, readFileSync(options.trusted === true ? certs.caCert : certs.connectorCert, 'utf8'));
  return { root, bundle, anchor: join(anchorDir, 'feedstock-connector-ca.crt'), anchorDir };
}

export interface BaseArgsOptions {
  center: FakeSetupCenter;
  dir: string;
  port: number;
  caFingerprint?: string;
  listenHost?: string;
  mcpPort?: number;
  /**
   * System trust handling passed to setup tests: `no` (default; skip automatic trust so unit tests
   * never touch the host store), `yes` (`--install-system-ca`), or `auto` (omit the flag).
   */
  systemTrust?: 'auto' | 'yes' | 'no';
  extra?: string[];
}

export function baseSetupArgs(options: BaseArgsOptions): string[] {
  const args = [
    '--non-interactive',
    '--install-dir',
    options.dir,
    '--center-url',
    options.center.url,
    '--listen-host',
    options.listenHost ?? '127.0.0.1',
    '--listen-port',
    String(options.port),
  ];
  if (options.mcpPort !== undefined) args.push('--mcp-port', String(options.mcpPort));
  if (options.caFingerprint !== undefined) args.push('--ca-fingerprint', options.caFingerprint);
  const systemTrust = options.systemTrust ?? 'no';
  if (systemTrust === 'no') args.push('--no-install-system-ca');
  else if (systemTrust === 'yes') args.push('--install-system-ca');
  if (options.extra !== undefined) args.push(...options.extra);
  return args;
}

export async function startFakeCenter(certs: TestCerts, options: Partial<FakeSetupCenterOptions> = {}): Promise<FakeSetupCenter> {
  const center = new FakeSetupCenter({ certs, ...options });
  await center.start();
  return center;
}

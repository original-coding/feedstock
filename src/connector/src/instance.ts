#!/usr/bin/env node
// Instance status/info helper used by the instance control entries
// (`<install-dir>/connector.sh` and `<InstallDir>\connector.cmd`).
//
// It reads the installation layout (install.env, data/connector.json, data/secrets/pat.txt),
// merges the local process state supplied by the control entry with the center's connector
// online state, and prints either fixed, secret-free JSON or Chinese human output.
//
// This is deliberately separate from dist/cli.js: the setup/ingest CLI surface stays unchanged,
// while the public `feedstock-connector status|info` commands are dispatched by the global CLI
// to the instance control entry and then to this helper.

import { existsSync, lstatSync, readFileSync, realpathSync, statSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { ConfigError, loadConfig, type ConnectorConfig } from './config';
import { mcpEndpointUrl } from './mcp-contract';
import {
  SetupCenterClient,
  SetupHttpError,
  SetupNetworkError,
  SetupProtocolError,
} from './setup-center';
import { PACKAGE_NAME, RELEASE_VERSION } from './version';

export type InstallKind = 'container' | 'standalone' | 'windows';
export type ProcessState = 'running' | 'stopped' | 'unknown';
export type OnlineState = boolean | 'unknown';
export type OnlineReason =
  | 'ok'
  | 'pat_missing'
  | 'pat_invalid'
  | 'ca_unreadable'
  | 'token_rejected'
  | 'not_found'
  | 'center_error'
  | 'unreachable'
  | 'protocol';

export const INSTALL_KINDS: readonly InstallKind[] = ['container', 'standalone', 'windows'];
export const PROCESS_STATES: readonly ProcessState[] = ['running', 'stopped', 'unknown'];
export const DEFAULT_ONLINE_TIMEOUT_MS = 5_000;

export interface InstanceLayout {
  installFormat: number;
  installKind: InstallKind;
  /** Installation root: contains app/, data/, connector.sh|connector.cmd, install.env. */
  installDir: string;
  /** Data directory read by this process: contains connector.json, secrets/, storage/. Container-internal runs use /data. */
  dataDir: string;
  /** Data directory shown in status/info output (host path for container-internal runs). */
  displayDataDir: string;
  configPath: string;
  patFile: string;
  controlEntry: string;
  sourceVersion: string;
  pidFile: string;
}

export interface StatusJson {
  install_kind: InstallKind;
  install_dir: string;
  config_path: string;
  pat_file: string;
  center_url: string;
  process_state: ProcessState;
  online: OnlineState;
  control_entry: string;
}

export interface InfoJson {
  install_format: number;
  install_kind: InstallKind;
  install_dir: string;
  config_path: string;
  pat_file: string;
  center_url: string;
  control_entry: string;
  source_version: string;
  /** Local MCP HTTP loopback endpoint URL derived from the connector config. */
  mcp_url: string;
}

export interface OnlineQueryResult {
  online: OnlineState;
  reason: OnlineReason;
}

export interface OnlineClient {
  connectorDetail(
    auth: { kind: 'bearer'; token: string },
    connectorId: string,
    options?: { timeoutMs?: number },
  ): Promise<{ connector_id: string; online?: boolean }>;
}

export type OnlineClientFactory = (centerUrl: string, ca: Buffer | undefined) => OnlineClient;

export type InstanceErrorKind = 'usage' | 'invalid_install' | 'not_configured';

export class InstanceError extends Error {
  readonly kind: InstanceErrorKind;
  readonly nextStep: string;

  constructor(kind: InstanceErrorKind, message: string, nextStep: string) {
    super(message);
    this.name = 'InstanceError';
    this.kind = kind;
    this.nextStep = nextStep;
  }
}

const USAGE_HINT = '运行 feedstock-connector help 或 <install-dir>/connector.sh help 查看用法。';
const REINSTALL_HINT = '请重新运行连接器安装器升级/修复安装。';

// ---------------------------------------------------------------------------
// install.env parsing
// ---------------------------------------------------------------------------

function unquoteEnvValue(raw: string): string {
  const trimmed = raw.trim();
  if (trimmed.length >= 2 && trimmed.startsWith('"') && trimmed.endsWith('"')) {
    const inner = trimmed.slice(1, -1);
    let out = '';
    for (let i = 0; i < inner.length; i += 1) {
      const ch = inner[i];
      if (ch === '\\' && i + 1 < inner.length) {
        const next = inner[i + 1];
        if (next === '\\' || next === '"') {
          out += next;
          i += 1;
          continue;
        }
      }
      if (ch === '$' && inner[i + 1] === '$') {
        out += '$';
        i += 1;
        continue;
      }
      out += ch;
    }
    return out;
  }
  if (trimmed.length >= 2 && trimmed.startsWith("'") && trimmed.endsWith("'")) {
    return trimmed.slice(1, -1);
  }
  return trimmed;
}

/**
 * Parse a KEY=VALUE install state file. Tolerates a UTF-8 BOM, CRLF line endings, comments,
 * and the double-quoted escaping used by the Linux installer (`\\`, `\"`, `$$`).
 */
export function parseInstallEnv(text: string): Record<string, string> {
  const result: Record<string, string> = {};
  const body = text.startsWith('\uFEFF') ? text.slice(1) : text;
  for (const line of body.split(/\r?\n/)) {
    const trimmed = line.trim();
    if (trimmed.length === 0 || trimmed.startsWith('#')) continue;
    const eq = line.indexOf('=');
    if (eq <= 0) continue;
    const key = line.slice(0, eq).trim();
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(key)) continue;
    result[key] = unquoteEnvValue(line.slice(eq + 1));
  }
  return result;
}

// ---------------------------------------------------------------------------
// Layout resolution
// ---------------------------------------------------------------------------

export interface InstanceOptions {
  installDir?: string;
  dataDir?: string;
  /** Directory reported as config_path/pat_file; defaults to dataDir. Used by container-internal runs. */
  displayDataDir?: string;
  installKind?: string;
  controlEntry?: string;
  processState?: string;
  sourceVersion?: string;
  cwd?: string;
}

export function normalizeInstallKind(value: string | undefined): InstallKind | undefined {
  const trimmed = (value ?? '').trim();
  return (INSTALL_KINDS as readonly string[]).includes(trimmed) ? (trimmed as InstallKind) : undefined;
}

export function normalizeProcessState(value: string | undefined): ProcessState | undefined {
  const trimmed = (value ?? '').trim();
  return (PROCESS_STATES as readonly string[]).includes(trimmed) ? (trimmed as ProcessState) : undefined;
}

function defaultControlEntryName(kind: InstallKind): string {
  return kind === 'windows' ? 'connector.cmd' : 'connector.sh';
}

function canonicalPath(value: string): string {
  try {
    return realpathSync(value);
  } catch {
    return resolve(value);
  }
}

function sameDirectory(a: string, b: string): boolean {
  const left = canonicalPath(a);
  const right = canonicalPath(b);
  // Windows paths are case-insensitive; compare them accordingly so a different drive-letter or
  // directory casing recorded by an installer does not reject a valid installation.
  return process.platform === 'win32' ? left.toLowerCase() === right.toLowerCase() : left === right;
}

function requireControlEntry(pathValue: string): void {
  let isFile = false;
  try {
    isFile = statSync(pathValue).isFile();
  } catch {
    isFile = false;
  }
  if (!isFile) {
    throw new InstanceError(
      'invalid_install',
      `缺少实例控制入口：${pathValue}`,
      '请重新运行连接器安装器恢复安装（connector.sh 或 connector.cmd 应位于安装目录）。',
    );
  }
}

function readEnvFile(envFile: string): Record<string, string> | undefined {
  if (!existsSync(envFile)) return undefined;
  let text: string;
  try {
    text = readFileSync(envFile, 'utf8');
  } catch {
    throw new InstanceError('invalid_install', `无法读取安装状态文件：${envFile}`, REINSTALL_HINT);
  }
  return parseInstallEnv(text);
}

/**
 * Resolve and validate the installation layout.
 *
 * Normal (host) runs read `<install-dir>/install.env`. Container-internal runs (the data
 * directory is mounted at /data and install.env is not visible) may omit install.env when
 * both `--install-kind` and `--data-dir` are given explicitly by the control entry.
 */
export function resolveInstanceLayout(options: InstanceOptions = {}): InstanceLayout {
  const cwd = resolve(options.cwd ?? process.cwd());
  const root = resolve(cwd, options.installDir ?? '.');
  const envFile = join(root, 'install.env');
  const env = readEnvFile(envFile);

  let flagKind: InstallKind | undefined;
  if (options.installKind !== undefined && options.installKind.trim().length > 0) {
    flagKind = normalizeInstallKind(options.installKind);
    if (flagKind === undefined) {
      throw new InstanceError(
        'usage',
        `--install-kind 非法：${options.installKind}（可选 container|standalone|windows）`,
        USAGE_HINT,
      );
    }
  }

  if (env !== undefined) {
    const format = (env.INSTALL_FORMAT ?? '').trim();
    if (format !== '1') {
      throw new InstanceError(
        'invalid_install',
        `安装状态文件无效（INSTALL_FORMAT 必须为 1）：${envFile}`,
        REINSTALL_HINT,
      );
    }
    const envInstallDir = (env.INSTALL_DIR ?? '').trim();
    if (envInstallDir.length > 0 && !sameDirectory(root, resolve(cwd, envInstallDir))) {
      throw new InstanceError(
        'invalid_install',
        `安装状态与当前目录不一致（install.env 的 INSTALL_DIR=${envInstallDir}，当前安装目录=${root}）`,
        '请使用安装目录对应的路径执行，或重新运行连接器安装器。',
      );
    }
    const envKind = normalizeInstallKind(env.INSTALL_KIND);
    if (envKind === undefined) {
      throw new InstanceError(
        'invalid_install',
        `安装状态缺少或包含非法的 INSTALL_KIND（需要 container|standalone|windows）：${envFile}`,
        '请使用新版连接器安装器重新安装/升级（旧安装布局不再支持）。',
      );
    }
    if (flagKind !== undefined && flagKind !== envKind) {
      throw new InstanceError(
        'invalid_install',
        `--install-kind=${flagKind} 与 install.env 中的 INSTALL_KIND=${envKind} 不一致`,
        '请通过实例控制入口调用，或检查安装目录是否正确。',
      );
    }
    const kind = envKind;

    let dataDir: string;
    if (options.dataDir !== undefined && options.dataDir.trim().length > 0) {
      dataDir = resolve(cwd, options.dataDir);
    } else {
      const rawDataDir = (env.CONNECTOR_DATA_DIR ?? env.DATA_DIR ?? '').trim();
      dataDir = resolve(root, rawDataDir.length > 0 ? rawDataDir : 'data');
    }

    let controlEntry: string;
    if (options.controlEntry !== undefined && options.controlEntry.trim().length > 0) {
      controlEntry = resolve(cwd, options.controlEntry);
    } else {
      controlEntry = join(root, defaultControlEntryName(kind));
      requireControlEntry(controlEntry);
    }

    const sourceVersion = (options.sourceVersion ?? env.SOURCE_VERSION ?? '').trim();
    const displayDataDir =
      options.displayDataDir !== undefined && options.displayDataDir.trim().length > 0
        ? resolve(cwd, options.displayDataDir)
        : dataDir;
    const pidFile =
      kind === 'windows' ? join(root, 'logs', 'connector.pid') : join(root, '.run', 'connector.pid');
    return {
      installFormat: 1,
      installKind: kind,
      installDir: root,
      dataDir,
      displayDataDir,
      configPath: join(dataDir, 'connector.json'),
      patFile: join(dataDir, 'secrets', 'pat.txt'),
      controlEntry,
      sourceVersion,
      pidFile,
    };
  }

  // No install.env: only container-internal (or explicitly overridden) status calls are allowed.
  if (flagKind === undefined) {
    throw new InstanceError(
      'invalid_install',
      `不是有效的 feedstock 连接器安装目录（缺少 install.env）：${root}`,
      '请使用连接器安装器安装；若已安装，请检查 --install-dir/--home 是否指向安装目录。',
    );
  }
  if (options.dataDir === undefined || options.dataDir.trim().length === 0) {
    throw new InstanceError(
      'invalid_install',
      '缺少安装状态文件（install.env）时必须提供 --data-dir',
      '请通过实例控制入口调用，或重新运行连接器安装器。',
    );
  }
  const dataDir = resolve(cwd, options.dataDir);
  let controlEntry: string;
  if (options.controlEntry !== undefined && options.controlEntry.trim().length > 0) {
    controlEntry = resolve(cwd, options.controlEntry);
  } else {
    controlEntry = join(root, defaultControlEntryName(flagKind));
    requireControlEntry(controlEntry);
  }
  const displayDataDir =
    options.displayDataDir !== undefined && options.displayDataDir.trim().length > 0
      ? resolve(cwd, options.displayDataDir)
      : dataDir;
  const pidFile =
    flagKind === 'windows' ? join(root, 'logs', 'connector.pid') : join(root, '.run', 'connector.pid');
  return {
    installFormat: 1,
    installKind: flagKind,
    installDir: root,
    dataDir,
    displayDataDir,
    configPath: join(dataDir, 'connector.json'),
    patFile: join(dataDir, 'secrets', 'pat.txt'),
    controlEntry,
    sourceVersion: (options.sourceVersion ?? '').trim(),
    pidFile,
  };
}

// ---------------------------------------------------------------------------
// Local process state
// ---------------------------------------------------------------------------

function readPidFile(pidFile: string): number | undefined {
  let info;
  try {
    info = lstatSync(pidFile);
  } catch {
    return undefined;
  }
  if (!info.isFile() || info.isSymbolicLink()) return undefined;
  let text: string;
  try {
    text = readFileSync(pidFile, 'utf8');
  } catch {
    return undefined;
  }
  const trimmed = text.trim();
  if (!/^\d+$/.test(trimmed)) return undefined;
  const pid = Number(trimmed);
  if (!Number.isSafeInteger(pid) || pid <= 1) return undefined;
  return pid;
}

function processAlive(pid: number): boolean | 'unknown' {
  try {
    process.kill(pid, 0);
    return true;
  } catch (err) {
    const code = (err as NodeJS.ErrnoException).code;
    if (code === 'ESRCH') return false;
    if (code === 'EPERM') return true;
    return 'unknown';
  }
}

function cmdlineLooksLikeConnector(pid: number): boolean | 'unknown' {
  // Guard against stale pid files that now point at an unrelated process. Only Linux exposes
  // /proc; elsewhere fall back to the liveness probe.
  if (process.platform !== 'linux') return 'unknown';
  let raw: Buffer;
  try {
    raw = readFileSync(`/proc/${pid}/cmdline`);
  } catch (err) {
    const code = (err as NodeJS.ErrnoException).code;
    if (code === 'ENOENT' || code === 'ESRCH') return false;
    return 'unknown';
  }
  if (raw.length === 0) return false;
  return raw.toString('utf8').includes('server.js');
}

export function detectProcessState(layout: InstanceLayout): ProcessState {
  if (layout.installKind === 'container') return 'unknown';
  const pid = readPidFile(layout.pidFile);
  if (pid === undefined) return 'stopped';
  const alive = processAlive(pid);
  if (alive === false) return 'stopped';
  if (alive === 'unknown') return 'unknown';
  const looksLikeConnector = cmdlineLooksLikeConnector(pid);
  if (looksLikeConnector === false) return 'stopped';
  return 'running';
}

// ---------------------------------------------------------------------------
// PAT and online query
// ---------------------------------------------------------------------------

const MAX_PAT_FILE_BYTES = 64 * 1024;

export interface PatReadResult {
  pat?: string;
  problem?: 'pat_missing' | 'pat_invalid';
}

export function readPatFile(patFile: string): PatReadResult {
  let info;
  try {
    info = statSync(patFile);
  } catch {
    return { problem: 'pat_missing' };
  }
  if (!info.isFile() || info.size > MAX_PAT_FILE_BYTES) return { problem: 'pat_invalid' };
  let text: string;
  try {
    text = readFileSync(patFile, 'utf8');
  } catch {
    return { problem: 'pat_missing' };
  }
  const pat = text.trim();
  if (pat.length === 0) return { problem: 'pat_missing' };
  if (/[\s\u0000-\u001f\u007f]/.test(pat)) return { problem: 'pat_invalid' };
  return { pat };
}

export interface OnlineQueryOptions {
  timeoutMs?: number;
  clientFactory?: OnlineClientFactory;
}

const defaultClientFactory: OnlineClientFactory = (centerUrl, ca) => new SetupCenterClient(centerUrl, ca);

/**
 * Ask the center whether the connector is online. Any failure (missing/invalid PAT, unreadable
 * CA, 401/403/404/5xx, unreachable center, malformed response, timeout) yields "unknown";
 * only a 200 response with a boolean `online` produces true/false.
 */
export async function queryOnline(
  config: ConnectorConfig,
  pat: string | undefined,
  options: OnlineQueryOptions = {},
): Promise<OnlineQueryResult> {
  if (pat === undefined || pat.trim().length === 0) return { online: 'unknown', reason: 'pat_missing' };
  let ca: Buffer | undefined;
  if (config.ca_cert_file !== undefined) {
    try {
      ca = readFileSync(config.ca_cert_file);
    } catch {
      return { online: 'unknown', reason: 'ca_unreadable' };
    }
  }
  let client: OnlineClient;
  try {
    client = (options.clientFactory ?? defaultClientFactory)(config.center_url, ca);
  } catch {
    return { online: 'unknown', reason: 'unreachable' };
  }
  try {
    const detail = await client.connectorDetail(
      { kind: 'bearer', token: pat.trim() },
      config.connector_id,
      { timeoutMs: options.timeoutMs ?? DEFAULT_ONLINE_TIMEOUT_MS },
    );
    if (detail.online === true) return { online: true, reason: 'ok' };
    if (detail.online === false) return { online: false, reason: 'ok' };
    return { online: 'unknown', reason: 'protocol' };
  } catch (err) {
    if (err instanceof SetupHttpError) {
      if (err.status === 401 || err.status === 403) return { online: 'unknown', reason: 'token_rejected' };
      if (err.status === 404) return { online: 'unknown', reason: 'not_found' };
      return { online: 'unknown', reason: 'center_error' };
    }
    if (err instanceof SetupNetworkError) return { online: 'unknown', reason: 'unreachable' };
    if (err instanceof SetupProtocolError) return { online: 'unknown', reason: 'protocol' };
    return { online: 'unknown', reason: 'unreachable' };
  }
}

// ---------------------------------------------------------------------------
// Status / info collection
// ---------------------------------------------------------------------------

function loadInstanceConfig(layout: InstanceLayout): ConnectorConfig {
  if (!existsSync(layout.configPath)) {
    throw new InstanceError(
      'not_configured',
      `连接器尚未完成 setup（缺少配置文件：${layout.configPath}）`,
      '请先完成配置：feedstock-connector setup',
    );
  }
  try {
    return loadConfig(layout.configPath);
  } catch (err) {
    const detail = err instanceof ConfigError ? err.message : '无法读取配置';
    throw new InstanceError(
      'not_configured',
      `连接器配置无效：${detail}`,
      '请重新运行：feedstock-connector setup',
    );
  }
}

export interface CollectStatusOptions extends OnlineQueryOptions {
  processState?: ProcessState;
}

export interface StatusResult {
  status: StatusJson;
  reason: OnlineReason;
}

export async function collectStatus(
  layout: InstanceLayout,
  options: CollectStatusOptions = {},
): Promise<StatusResult> {
  const config = loadInstanceConfig(layout);
  const processState = options.processState ?? detectProcessState(layout);
  const patResult = readPatFile(layout.patFile);
  let online: OnlineState = 'unknown';
  let reason: OnlineReason = patResult.problem ?? 'pat_missing';
  if (patResult.pat !== undefined) {
    const query = await queryOnline(config, patResult.pat, {
      ...(options.timeoutMs !== undefined ? { timeoutMs: options.timeoutMs } : {}),
      ...(options.clientFactory !== undefined ? { clientFactory: options.clientFactory } : {}),
    });
    online = query.online;
    reason = query.reason;
  }
  return {
    status: {
      install_kind: layout.installKind,
      install_dir: layout.installDir,
      config_path: join(layout.displayDataDir, 'connector.json'),
      pat_file: join(layout.displayDataDir, 'secrets', 'pat.txt'),
      center_url: config.center_url,
      process_state: processState,
      online,
      control_entry: layout.controlEntry,
    },
    reason,
  };
}

export function collectInfo(layout: InstanceLayout): InfoJson {
  const config = loadInstanceConfig(layout);
  return {
    install_format: layout.installFormat,
    install_kind: layout.installKind,
    install_dir: layout.installDir,
    config_path: join(layout.displayDataDir, 'connector.json'),
    pat_file: join(layout.displayDataDir, 'secrets', 'pat.txt'),
    center_url: config.center_url,
    control_entry: layout.controlEntry,
    source_version: layout.sourceVersion || config.software_version || 'unknown',
    mcp_url: mcpEndpointUrl(config.mcp_listen_port),
  };
}

// ---------------------------------------------------------------------------
// Human output
// ---------------------------------------------------------------------------

function processStateLabel(state: ProcessState): string {
  if (state === 'running') return '运行中';
  if (state === 'stopped') return '未运行';
  return '未知';
}

function onlineStateLabel(online: OnlineState): string {
  if (online === true) return '在线（中心已确认）';
  if (online === false) return '离线（中心尚未确认在线）';
  return '未知（无法向中心确认）';
}

export function statusNextSteps(status: StatusJson, reason: OnlineReason): string[] {
  const steps: string[] = [];
  if (status.process_state === 'stopped') {
    steps.push('启动连接器：feedstock-connector start');
  } else if (status.process_state === 'unknown') {
    steps.push('确认进程/容器状态；需要时启动：feedstock-connector start');
    steps.push('查看日志：feedstock-connector logs --lines 100');
  }
  if (status.online === 'unknown') {
    switch (reason) {
      case 'pat_missing':
        steps.push(`未找到可用的 PAT 文件（${status.pat_file}）；请重新完成配置：feedstock-connector setup`);
        break;
      case 'pat_invalid':
        steps.push('PAT 文件内容无效；请重新完成配置：feedstock-connector setup');
        break;
      case 'ca_unreadable':
        steps.push('无法读取配置中的 CA 证书文件；请检查配置或重新运行：feedstock-connector setup');
        break;
      case 'token_rejected':
        steps.push('中心拒绝了状态查询（PAT 可能无效、过期或被停用）；请重新运行：feedstock-connector setup');
        break;
      case 'not_found':
        steps.push('中心未找到该连接器，或当前 PAT 无权查看该连接器；请确认账户与连接器归属，或重新运行：feedstock-connector setup');
        break;
      case 'center_error':
        steps.push('中心返回异常响应；请稍后重试：feedstock-connector status');
        break;
      case 'protocol':
        steps.push('中心响应格式异常；请确认 center_url 与 CA 配置，或查看日志：feedstock-connector logs --lines 100');
        break;
      default:
        steps.push('无法连接中心；请检查网络、中心地址与 CA 信任，或查看日志：feedstock-connector logs --lines 100');
        break;
    }
  } else if (status.online === false) {
    if (status.process_state === 'running') {
      steps.push('连接器进程已运行，但中心尚未确认在线（首次心跳前或心跳失败）；稍后重试：feedstock-connector status');
      steps.push('若持续离线，请查看日志：feedstock-connector logs --lines 100');
    } else {
      steps.push('中心当前未确认该连接器在线；启动连接器后稍等片刻再查看：feedstock-connector start');
    }
  } else if (status.online === true && status.process_state === 'stopped') {
    steps.push('中心仍在宽限期内显示在线（最多约 60 秒）；连接器进程未运行，需要时启动：feedstock-connector start');
  }
  if (steps.length === 0) {
    steps.push('查看日志：feedstock-connector logs --lines 100');
    steps.push('查看机器可读状态：feedstock-connector status --json');
  }
  return steps;
}

export function formatStatusHuman(result: StatusResult): string {
  const { status, reason } = result;
  const lines = [
    'feedstock 连接器状态',
    `  安装类型:   ${status.install_kind}`,
    `  安装目录:   ${status.install_dir}`,
    `  配置文件:   ${status.config_path}`,
    `  PAT 文件:   ${status.pat_file}`,
    `  中心地址:   ${status.center_url}`,
    `  控制入口:   ${status.control_entry}`,
    `  进程状态:   ${processStateLabel(status.process_state)} (${status.process_state})`,
    `  中心在线:   ${onlineStateLabel(status.online)} (${String(status.online)})`,
    '',
    '下一步:',
    ...statusNextSteps(status, reason).map((step) => `  - ${step}`),
  ];
  return `${lines.join('\n')}\n`;
}

export function formatInfoHuman(info: InfoJson): string {
  const lines = [
    'feedstock 连接器安装信息',
    `  安装格式:   ${info.install_format}`,
    `  安装类型:   ${info.install_kind}`,
    `  安装目录:   ${info.install_dir}`,
    `  配置文件:   ${info.config_path}`,
    `  PAT 文件:   ${info.pat_file}`,
    `  中心地址:   ${info.center_url}`,
    `  控制入口:   ${info.control_entry}`,
    `  MCP 地址:   ${info.mcp_url}（仅本机 HTTP 回环；无需 CA）`,
    `  版本:       ${info.source_version}`,
    '',
    '下一步:',
    '  - 查看运行状态：feedstock-connector status',
    '  - 查看日志：feedstock-connector logs --lines 100',
  ];
  return `${lines.join('\n')}\n`;
}

// ---------------------------------------------------------------------------
// Help text
// ---------------------------------------------------------------------------

export const INSTANCE_USAGE = `${PACKAGE_NAME} 实例状态查询（由实例控制入口调用）

用法:
  node dist/instance.js status [--json] [选项]
  node dist/instance.js info [--json] [选项]
  node dist/instance.js help [命令]
  node dist/instance.js --version

命令:
  status   显示安装信息、本机进程状态与中心在线状态（--json 输出固定字段）
  info     显示安装基本信息（版本、路径、控制入口与本地 MCP 地址）
  help     显示本帮助

选项（status/info）:
  --json                  以 JSON 输出（stdout 仅 JSON，提示与错误写 stderr）
  --install-dir <目录>    安装根目录（默认当前目录；通常由实例控制入口传入）
  --data-dir <目录>       实际读取的数据目录（默认读取 install.env；容器内为 /data）
  --display-data-dir <目录> status/info 输出中显示的宿主数据目录（默认同 --data-dir）
  --install-kind <类型>   container|standalone|windows（默认读取 install.env）
  --control-entry <路径>  实例控制入口路径（仅展示；缺省时按安装目录推导并校验存在）
  --process-state <状态>  running|stopped|unknown（由实例控制入口探测后传入）
  --source-version <版本> 安装版本（缺省读取 install.env）
  --help, -h              显示本帮助

说明:
  - status --json 固定字段：install_kind、install_dir、config_path、pat_file、center_url、
    process_state、online、control_entry；不包含 PAT、连接器凭据、私钥或证书内容。
  - 安装不完整或未完成 setup 时退出码 2 且不输出 JSON；状态查询成功（包括进程未运行、
    online 为 false 或 unknown）退出码 0；未知命令/选项退出码 2。
  - 面向用户的入口是全局 CLI：feedstock-connector status|info（支持 --home <安装目录> 与
    --json），由全局 CLI 选择实例后调用 <install-dir>/connector.sh 或 connector.cmd。
`;

export const STATUS_USAGE = `用法:
  feedstock-connector status [--json]
  <install-dir>/connector.sh status [--json]        # Windows: connector.cmd status [--json]

显示安装信息、本机进程/容器状态与中心在线状态。
  --json    输出固定字段 JSON（stdout 仅 JSON）：install_kind、install_dir、config_path、
            pat_file、center_url、process_state、online、control_entry。
  --help, -h  显示本帮助

退出码:
  0  状态查询成功（进程未运行或 online 为 false/unknown 仍是成功）
  2  参数错误、安装不完整或尚未完成 setup（此时不输出 JSON）

下一步示例:
  未运行:   feedstock-connector start
  查看日志: feedstock-connector logs --lines 100
  重新配置: feedstock-connector setup
`;

export const INFO_USAGE = `用法:
  feedstock-connector info [--json]
  <install-dir>/connector.sh info [--json]          # Windows: connector.cmd info [--json]

显示安装基本信息：安装格式/类型、安装目录、配置文件、PAT 文件、中心地址、控制入口、本地 MCP 地址与版本。
  --json    输出 JSON（stdout 仅 JSON），字段：install_format、install_kind、install_dir、
            config_path、pat_file、center_url、control_entry、source_version、mcp_url。
  --help, -h  显示本帮助

退出码:
  0  成功
  2  参数错误、安装不完整或尚未完成 setup
`;

function helpForTopic(topic: string | undefined): string {
  if (topic === undefined || topic === 'help' || topic === 'version') return INSTANCE_USAGE;
  if (topic === 'status') return STATUS_USAGE;
  if (topic === 'info') return INFO_USAGE;
  throw new InstanceError('usage', `未知帮助主题：${topic}`, USAGE_HINT);
}

// ---------------------------------------------------------------------------
// Argument parsing and entrypoint
// ---------------------------------------------------------------------------

export interface ParsedInstanceArgs {
  command: 'status' | 'info' | 'help' | 'version';
  help?: boolean;
  helpTopic?: string;
  json?: boolean;
  layout?: InstanceOptions;
  error?: string;
}

function takeOptionValue(
  argv: string[],
  index: number,
  flag: string,
): { value?: string; next: number; error?: string } {
  const arg = argv[index];
  const eq = arg.indexOf('=');
  if (eq >= 0) {
    const value = arg.slice(eq + 1);
    if (value.length === 0) return { next: index, error: `选项 ${flag} 需要一个值` };
    return { value, next: index };
  }
  const value = argv[index + 1];
  if (value === undefined || value.startsWith('--')) {
    return { next: index, error: `选项 ${flag} 需要一个值` };
  }
  return { value, next: index + 1 };
}

export function parseInstanceArgs(argv: string[]): ParsedInstanceArgs {
  if (argv.length === 0) return { command: 'help' };
  const first = argv[0];
  if (first === '--help' || first === '-h') return { command: 'help' };
  if (first === 'help') {
    const topic = argv[1];
    if (topic === undefined || topic === '--help' || topic === '-h') return { command: 'help' };
    return { command: 'help', helpTopic: topic };
  }
  if (first === '--version' || first === '-V') {
    if (argv.length > 1) return { command: 'version', error: `--version 不接受额外参数` };
    return { command: 'version' };
  }
  if (first !== 'status' && first !== 'info') {
    return { command: 'help', error: `未知命令：${first}` };
  }
  const command = first;
  const layout: InstanceOptions = {};
  let json = false;
  for (let i = 1; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === '--help' || arg === '-h') return { command, help: true };
    if (arg === '--json') {
      json = true;
      continue;
    }
    const flags: Array<[string, keyof InstanceOptions]> = [
      ['--install-dir', 'installDir'],
      ['--data-dir', 'dataDir'],
      ['--display-data-dir', 'displayDataDir'],
      ['--install-kind', 'installKind'],
      ['--control-entry', 'controlEntry'],
      ['--process-state', 'processState'],
      ['--source-version', 'sourceVersion'],
    ];
    let matched = false;
    for (const [flag, key] of flags) {
      if (arg === flag || arg.startsWith(`${flag}=`)) {
        const taken = takeOptionValue(argv, i, flag);
        if (taken.error !== undefined) return { command, error: taken.error };
        (layout as Record<string, string>)[key] = taken.value as string;
        i = taken.next;
        matched = true;
        break;
      }
    }
    if (matched) continue;
    if (arg.startsWith('-')) return { command, error: `未知选项：${arg}` };
    return { command, error: `多余的参数：${arg}` };
  }
  return { command, json, layout };
}

export interface InstanceIo {
  stdout: (text: string) => void;
  stderr: (text: string) => void;
}

const defaultIo: InstanceIo = {
  stdout: (text) => process.stdout.write(text),
  stderr: (text) => process.stderr.write(text),
};

export interface InstanceRunOptions {
  cwd?: string;
  onlineTimeoutMs?: number;
  clientFactory?: OnlineClientFactory;
}

function writeError(io: InstanceIo, message: string, nextStep: string): void {
  io.stderr(`错误：${message}\n下一步：${nextStep}\n`);
}

function writeJson(io: InstanceIo, value: unknown): void {
  io.stdout(`${JSON.stringify(value, null, 2)}\n`);
}

export async function runInstance(
  argv: string[],
  io: InstanceIo = defaultIo,
  options: InstanceRunOptions = {},
): Promise<number> {
  const parsed = parseInstanceArgs(argv);
  if (parsed.error !== undefined) {
    writeError(io, parsed.error, USAGE_HINT);
    return 2;
  }
  if (parsed.command === 'help') {
    try {
      io.stdout(helpForTopic(parsed.helpTopic));
      return 0;
    } catch (err) {
      if (err instanceof InstanceError) {
        writeError(io, err.message, err.nextStep);
        return 2;
      }
      throw err;
    }
  }
  if (parsed.command === 'version') {
    io.stdout(`${PACKAGE_NAME} ${RELEASE_VERSION}\n`);
    return 0;
  }
  if (parsed.help === true) {
    io.stdout(parsed.command === 'status' ? STATUS_USAGE : INFO_USAGE);
    return 0;
  }
  try {
    const rawProcessState = parsed.layout?.processState;
    let processState: ProcessState | undefined;
    if (rawProcessState !== undefined) {
      processState = normalizeProcessState(rawProcessState);
      if (processState === undefined) {
        throw new InstanceError(
          'usage',
          `--process-state 非法：${rawProcessState}（可选 running|stopped|unknown）`,
          USAGE_HINT,
        );
      }
    }
    const layout = resolveInstanceLayout({
      ...(parsed.layout ?? {}),
      ...(options.cwd !== undefined ? { cwd: options.cwd } : {}),
    });
    if (parsed.command === 'info') {
      const info = collectInfo(layout);
      if (parsed.json === true) writeJson(io, info);
      else io.stdout(formatInfoHuman(info));
      return 0;
    }
    const result = await collectStatus(layout, {
      ...(processState !== undefined ? { processState } : {}),
      ...(options.onlineTimeoutMs !== undefined ? { timeoutMs: options.onlineTimeoutMs } : {}),
      ...(options.clientFactory !== undefined ? { clientFactory: options.clientFactory } : {}),
    });
    if (parsed.json === true) writeJson(io, result.status);
    else io.stdout(formatStatusHuman(result));
    return 0;
  } catch (err) {
    if (err instanceof InstanceError) {
      writeError(io, err.message, err.nextStep);
      return 2;
    }
    writeError(io, '状态查询失败（内部错误）。', '请查看日志（feedstock-connector logs --lines 100）或重新运行安装器。');
    return 1;
  }
}

if (require.main === module) {
  void runInstance(process.argv.slice(2)).then((code) => {
    process.exitCode = code;
  });
}

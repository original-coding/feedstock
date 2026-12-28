// Interactive/non-interactive connector setup: obtains center credentials and TLS material,
// then writes a startable connector.json plus 0600 secret files. Never starts the service.

import { spawnSync } from 'node:child_process';
import {
  accessSync,
  chmodSync,
  constants,
  existsSync,
  mkdirSync,
  readFileSync,
  renameSync,
  rmSync,
  statSync,
  unlinkSync,
  writeFileSync,
} from 'node:fs';
import { randomBytes } from 'node:crypto';
import { isIP } from 'node:net';
import { createServer as createNetServer } from 'node:net';
import { hostname } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { createInterface } from 'node:readline';
import { ConfigError, deriveMcpListenPort, loadConfig, parseConfig } from './config';
import { CONNECTOR_DOMAIN_SUFFIX, DEFAULT_EXTERNAL_IP, connectorDomainFor, fetchUrlFromOrigin, isConnectorDomainCandidate } from './endpoints';
import {
  SetupCenterClient,
  SetupHttpError,
  SetupNetworkError,
  SetupProtocolError,
  type CenterConnector,
  type CenterUser,
  type LoginResult,
  type SetupAuth,
} from './setup-center';
import {
  TlsValidationError,
  deriveSubjectAltNames,
  detectSystemTrustTarget,
  generateTlsKeyPair,
  inspectSystemTrust,
  installSystemTrust,
  normalizeFingerprint,
  normalizeHost,
  normalizePem,
  parseCaPem,
  validateExistingCertificate,
  validateIssuedCertificate,
  type SystemTrustEnv,
  type SystemTrustInspection,
  type SystemTrustResult,
  type ValidatedCertificate,
} from './setup-tls';
import { MCP_LOOPBACK_HOST, mcpEndpointUrl } from './mcp-contract';
import { RELEASE_VERSION } from './version';

const UUID_PATTERN = /^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/;
const CREDENTIAL_PATTERN = /^fsc_[A-Za-z0-9_-]+$/;
const MAX_CREDENTIAL_LENGTH = 512;
const MAX_PAT_LENGTH = 1024;
const PASSWORD_POLICY = /^(?=.*[A-Za-z])(?=.*[0-9])[\x20-\x7E]{8,}$/;
const DEFAULT_CENTER_URL = 'https://localhost:9043';
const CENTER_PUBLIC_DOMAIN = 'center.feedstock.internal';
const CENTER_PUBLIC_URL = `https://${CENTER_PUBLIC_DOMAIN}:9043`;
const DEFAULT_LISTEN_HOST = '0.0.0.0';
const DEFAULT_HEARTBEAT_MS = 15_000;
// Linux 容器生产端口；Windows 独立包使用 9045，避免与 Linux 生产/各环境端口冲突。
const DEFAULT_LISTEN_PORT_LINUX = 9044;
const DEFAULT_LISTEN_PORT_WINDOWS = 9045;

export function defaultListenPortFor(platform: NodeJS.Platform): number {
  return platform === 'win32' ? DEFAULT_LISTEN_PORT_WINDOWS : DEFAULT_LISTEN_PORT_LINUX;
}
const MAX_HEARTBEAT_MS = 3_600_000;

// ---------------------------------------------------------------------------
// Errors and IO
// ---------------------------------------------------------------------------

export class SetupError extends Error {
  readonly exitCode: number;

  constructor(message: string, exitCode = 1) {
    super(message);
    this.name = 'SetupError';
    this.exitCode = exitCode;
  }
}

export interface CommandResult {
  status: number | null;
  error?: string;
}

export interface SetupIo {
  stdout(text: string): void;
  stderr(text: string): void;
  env: NodeJS.ProcessEnv;
  /** Whether interactive prompts may be used (stdin is a TTY and not --non-interactive). */
  stdinIsTty: boolean;
  prompt(question: string): Promise<string>;
  promptSecret(question: string): Promise<string>;
  readStdin(): Buffer;
  platform: NodeJS.Platform;
  isElevated(): boolean;
  runCommand(command: string, args: string[], options?: { interactive?: boolean }): CommandResult;
}

function promptLine(question: string): Promise<string> {
  process.stdout.write(question);
  return new Promise<string>((resolvePromise, rejectPromise) => {
    const rl = createInterface({
      input: process.stdin,
      output: process.stdout,
      terminal: process.stdin.isTTY === true,
    });
    let settled = false;
    const finish = (fn: () => void): void => {
      if (settled) return;
      settled = true;
      rl.close();
      fn();
    };
    const cancel = (): void => {
      process.stdout.write('\n');
      finish(() => rejectPromise(new SetupError('已取消（未写入任何配置）', 2)));
    };
    rl.once('line', (line) => finish(() => resolvePromise(line)));
    // EOF（Ctrl-D/输入流关闭）不是空回车：确认提示不得因此采用默认值，统一按取消处理。
    rl.once('close', () => finish(() => rejectPromise(new SetupError('已取消（未读取到输入，未写入任何配置）', 2))));
    rl.once('SIGINT', cancel);
    rl.once('SIGTSTP', cancel);
  });
}

function promptSecretLine(question: string): Promise<string> {
  process.stdout.write(question);
  const stdin = process.stdin;
  if (stdin.isTTY !== true) {
    return new Promise<string>((resolvePromise, rejectPromise) => {
      const rl = createInterface({ input: stdin, output: process.stdout, terminal: false });
      let settled = false;
      rl.once('line', (line) => {
        settled = true;
        rl.close();
        resolvePromise(line);
      });
      rl.once('close', () => {
        if (!settled) rejectPromise(new SetupError('已取消（未读取到输入，未写入任何配置）', 2));
      });
    });
  }
  return new Promise<string>((resolvePromise, rejectPromise) => {
    let value = '';
    const wasRaw = stdin.isRaw;
    stdin.setRawMode(true);
    stdin.resume();
    stdin.setEncoding('utf8');
    const cleanup = (): void => {
      stdin.removeListener('data', onData);
      stdin.setRawMode(Boolean(wasRaw));
      stdin.pause();
    };
    const onData = (chunk: string): void => {
      const cleaned = chunk.replace(/\u001b\[[0-9;]*[A-Za-z]/g, '');
      for (const ch of cleaned) {
        if (ch === '\u0003' || ch === '\u001a' || ch === '\u0004') {
          cleanup();
          process.stdout.write('\n');
          rejectPromise(new SetupError('已取消（未写入任何配置）', 2));
          return;
        }
        if (ch === '\r' || ch === '\n') {
          cleanup();
          process.stdout.write('\n');
          resolvePromise(value);
          return;
        }
        if (ch === '\u007f' || ch === '\b') {
          value = value.slice(0, -1);
          continue;
        }
        if (ch === '\u001b') continue;
        value += ch;
      }
    };
    stdin.on('data', onData);
  });
}

function windowsProcessElevated(): boolean {
  // `net session` succeeds only for an elevated administrator token on Windows.
  const result = spawnSync('net', ['session'], { stdio: 'ignore', windowsHide: true });
  return result.error === undefined && result.status === 0;
}

export function defaultSetupIo(): SetupIo {
  return {
    stdout: (text) => process.stdout.write(text),
    stderr: (text) => process.stderr.write(text),
    env: process.env,
    stdinIsTty: process.stdin.isTTY === true,
    prompt: promptLine,
    promptSecret: promptSecretLine,
    readStdin: () => readFileSync(0),
    platform: process.platform,
    isElevated: () =>
      process.platform === 'win32'
        ? windowsProcessElevated()
        : typeof process.getuid === 'function' && process.getuid() === 0,
    runCommand: (command, args, options) => {
      const result = spawnSync(command, args, {
        stdio: options?.interactive === true ? 'inherit' : 'ignore',
        windowsHide: true,
      });
      const errorCode = result.error ? (result.error as NodeJS.ErrnoException).code ?? 'ERROR' : undefined;
      return { status: result.status, ...(errorCode !== undefined ? { error: errorCode } : {}) };
    },
  };
}

// ---------------------------------------------------------------------------
// Argument parsing
// ---------------------------------------------------------------------------

export type SystemTrustMode = 'auto' | 'yes' | 'no';

export interface SetupArgs {
  help: boolean;
  nonInteractive: boolean;
  /** System trust handling: auto (default), explicit install (`--install-system-ca`) or skip (`--no-install-system-ca`). */
  installSystemCa: SystemTrustMode;
  passwordStdin: boolean;
  installDir?: string;
  configPath?: string;
  secretsDir?: string;
  centerUrl?: string;
  caSource?: 'download' | 'file' | 'system';
  caFile?: string;
  caFingerprint?: string;
  listenHost?: string;
  listenPort?: number;
  mcpPort?: number;
  publicFetchOrigin?: string;
  externalIp?: string;
  extraSans?: string[];
  localApiUrl?: string;
  storageDir?: string;
  allowedOrigins?: string[];
  softwareVersion?: string;
  heartbeatIntervalMs?: number;
  connectorId?: string;
  connectorCredential?: string;
  connectorCredentialFile?: string;
  pat?: string;
  patFile?: string;
  patName?: string;
  patOutputFile?: string;
  username?: string;
  passwordFile?: string;
  newPasswordFile?: string;
  tlsCertFile?: string;
  tlsKeyFile?: string;
}

class ArgError extends Error {}

function parseIntOption(value: string, flag: string, min: number, max: number): number {
  if (!/^[0-9]+$/.test(value)) throw new ArgError(`选项 ${flag} 需要一个整数`);
  const parsed = Number(value);
  if (!Number.isSafeInteger(parsed) || parsed < min || parsed > max) {
    throw new ArgError(`选项 ${flag} 必须在 ${min}..${max} 之间`);
  }
  return parsed;
}

export function parseSetupArgs(argv: string[]): SetupArgs {
  const args: SetupArgs = {
    help: false,
    nonInteractive: false,
    installSystemCa: 'auto',
    passwordStdin: false,
  };
  if (argv.length === 0) return args;

  const takeValue = (flag: string, inline: string | undefined, index: number): { value: string; next: number } => {
    if (inline !== undefined) {
      if (inline.length === 0) throw new ArgError(`选项 ${flag} 需要一个值`);
      return { value: inline, next: index };
    }
    const next = argv[index + 1];
    if (next === undefined || next.startsWith('--')) throw new ArgError(`选项 ${flag} 需要一个值`);
    return { value: next, next: index + 1 };
  };

  for (let index = 0; index < argv.length; index += 1) {
    const arg = argv[index];
    if (arg === '--help' || arg === '-h') {
      args.help = true;
      return args;
    }
    if (arg === '--non-interactive') {
      args.nonInteractive = true;
      continue;
    }
    if (arg === '--install-system-ca') {
      if (args.installSystemCa === 'no') throw new ArgError('--install-system-ca 与 --no-install-system-ca 不能同时使用');
      args.installSystemCa = 'yes';
      continue;
    }
    if (arg === '--no-install-system-ca') {
      if (args.installSystemCa === 'yes') throw new ArgError('--install-system-ca 与 --no-install-system-ca 不能同时使用');
      args.installSystemCa = 'no';
      continue;
    }
    if (arg === '--password-stdin') {
      args.passwordStdin = true;
      continue;
    }
    if (!arg.startsWith('--')) {
      throw new ArgError('setup 不接受位置参数');
    }
    const eq = arg.indexOf('=');
    const flag = eq >= 0 ? arg.slice(0, eq) : arg;
    const inline = eq >= 0 ? arg.slice(eq + 1) : undefined;
    switch (flag) {
      case '--config':
      case '--install-dir':
      case '--secrets-dir':
      case '--center-url':
      case '--ca-file':
      case '--ca-fingerprint':
      case '--listen-host':
      case '--external-ip':
      case '--public-fetch-origin':
      case '--local-api-url':
      case '--storage-dir':
      case '--software-version':
      case '--connector-id':
      case '--connector-credential':
      case '--connector-credential-file':
      case '--pat':
      case '--pat-file':
      case '--pat-name':
      case '--pat-output-file':
      case '--username':
      case '--password-file':
      case '--new-password-file':
      case '--tls-cert-file':
      case '--tls-key-file': {
        const taken = takeValue(flag, inline, index);
        index = taken.next;
        switch (flag) {
          case '--config':
            args.configPath = taken.value;
            break;
          case '--install-dir':
            args.installDir = taken.value;
            break;
          case '--secrets-dir':
            args.secretsDir = taken.value;
            break;
          case '--center-url':
            args.centerUrl = taken.value;
            break;
          case '--ca-file':
            args.caFile = taken.value;
            break;
          case '--ca-fingerprint':
            args.caFingerprint = taken.value;
            break;
          case '--listen-host':
            args.listenHost = taken.value;
            break;
          case '--external-ip':
            args.externalIp = taken.value;
            break;
          case '--public-fetch-origin':
            args.publicFetchOrigin = taken.value;
            break;
          case '--local-api-url':
            args.localApiUrl = taken.value;
            break;
          case '--storage-dir':
            args.storageDir = taken.value;
            break;
          case '--software-version':
            args.softwareVersion = taken.value;
            break;
          case '--connector-id':
            args.connectorId = taken.value;
            break;
          case '--connector-credential':
            args.connectorCredential = taken.value;
            break;
          case '--connector-credential-file':
            args.connectorCredentialFile = taken.value;
            break;
          case '--pat':
            args.pat = taken.value;
            break;
          case '--pat-file':
            args.patFile = taken.value;
            break;
          case '--pat-name':
            args.patName = taken.value;
            break;
          case '--pat-output-file':
            args.patOutputFile = taken.value;
            break;
          case '--username':
            args.username = taken.value;
            break;
          case '--password-file':
            args.passwordFile = taken.value;
            break;
          case '--new-password-file':
            args.newPasswordFile = taken.value;
            break;
          case '--tls-cert-file':
            args.tlsCertFile = taken.value;
            break;
          case '--tls-key-file':
            args.tlsKeyFile = taken.value;
            break;
        }
        break;
      }
      case '--ca-source': {
        const taken = takeValue(flag, inline, index);
        index = taken.next;
        if (taken.value !== 'download' && taken.value !== 'file' && taken.value !== 'system') {
          throw new ArgError('选项 --ca-source 只能是 download、file 或 system');
        }
        args.caSource = taken.value;
        break;
      }
      case '--listen-port': {
        const taken = takeValue(flag, inline, index);
        index = taken.next;
        args.listenPort = parseIntOption(taken.value, '--listen-port', 1, 65535);
        break;
      }
      case '--mcp-port': {
        const taken = takeValue(flag, inline, index);
        index = taken.next;
        args.mcpPort = parseIntOption(taken.value, '--mcp-port', 1, 65535);
        break;
      }
      case '--heartbeat-interval-ms': {
        const taken = takeValue(flag, inline, index);
        index = taken.next;
        args.heartbeatIntervalMs = parseIntOption(taken.value, '--heartbeat-interval-ms', 1, MAX_HEARTBEAT_MS);
        break;
      }
      case '--allowed-origins': {
        const taken = takeValue(flag, inline, index);
        index = taken.next;
        const list = args.allowedOrigins ?? [];
        list.push(taken.value);
        args.allowedOrigins = list;
        break;
      }
      case '--extra-san': {
        const taken = takeValue(flag, inline, index);
        index = taken.next;
        const list = args.extraSans ?? [];
        list.push(taken.value);
        args.extraSans = list;
        break;
      }
      default:
        throw new ArgError(`未知选项: ${flag}`);
    }
  }

  if (args.passwordFile !== undefined && args.passwordStdin) {
    throw new ArgError('--password-file 与 --password-stdin 不能同时使用');
  }
  if (args.caSource === 'download' && args.caFile !== undefined) {
    throw new ArgError('--ca-source download 不能与 --ca-file 同时使用');
  }
  if (args.caSource === 'system' && args.caFile !== undefined) {
    throw new ArgError('--ca-source system 不能与 --ca-file 同时使用');
  }
  return args;
}

export const SETUP_USAGE = `feedstock-connector setup — 连接器终端配置

用法:
  feedstock-connector setup [选项]

交互式配置连接器并生成可启动的 connector.json 与配套秘密文件；不启动服务。
交互模式需要 TTY；使用 --non-interactive 或非 TTY 输入时按非交互模式执行。

连接器身份（二选一）:
  --connector-id <uuid>                 复用已有连接器（必须是当前账户所有的连接器）
  --connector-credential <secret>       已有连接器凭据（建议改用 --connector-credential-file）
  --connector-credential-file <path>    从文件读取已有连接器凭据（fsc_...）
  默认: 登录后新建连接器

数据接入 PAT（默认登录后创建；也可复用已有 PAT）:
  --pat <token>                         已有用户 PAT（不推荐放命令行；优先文件/环境变量）
  --pat-file <path>                     从文件读取已有 PAT（环境变量 FEEDSTOCK_PAT_FILE）
  --pat-name <name>                     新建 PAT 的名称（默认 feedstock-connector-<hostname>）
  --pat-output-file <path>              写入 PAT 的路径（默认 <secrets-dir>/pat.txt）
  --username <name>                     中心用户名（环境变量 FEEDSTOCK_USERNAME）；必须是连接器所属数据源账户
  --password-file <path>                从文件读取登录密码（非交互）
  --password-stdin                      从 stdin 读取登录密码（非交互）
  --new-password-file <path>            账户被要求改密时，从文件读取新密码（非交互）

中心与 CA 信任:
  --center-url <url>                    中心基地址（默认 ${DEFAULT_CENTER_URL}；环境变量 FEEDSTOCK_CENTER_URL）
                                        交互模式可选 localhost、${CENTER_PUBLIC_DOMAIN} 或自定义 URL
  --ca-source <download|file|system>    部署 CA 信任来源（默认: 有 --ca-file 用 file，否则 download）
  --ca-file <path>                      已有部署 CA/信任链 PEM（环境变量 FEEDSTOCK_CA_FILE）
  --ca-fingerprint <hex>                期望的部署 CA SHA-256 指纹（64 位十六进制；环境变量 FEEDSTOCK_CA_FINGERPRINT）
  --install-system-ca                   显式把部署 CA 安装到系统信任库（不询问确认；权限不足时如实提示未安装）
  --no-install-system-ca                跳过系统信任检查与安装（安装器/自动化调用 setup 时使用，避免重复提示）
  默认行为: 先检查系统是否已信任；已信任不提示；未信任时交互确认（默认是），非交互模式尝试安装
  （Linux 仅 root 或 sudo -n，不等待密码；Windows 当前用户或管理员本机）；失败/拒绝时给出
  手工命令并继续完成配置，不误报已安装。系统信任模式（--ca-source system）跳过自动安装。

监听、取数与本地配置:
  --install-dir <dir>                   安装目录（默认当前目录；只给 --config 时取配置文件所在目录）
  --config <path>                       输出 connector.json 路径（默认 <install-dir>/connector.json）
  --secrets-dir <dir>                   CA/证书/私钥目录（默认 <install-dir>/secrets）
  --listen-host <host>                  监听地址（默认 ${DEFAULT_LISTEN_HOST}）
  --listen-port <port>                  监听端口（默认 Linux 9044 / Windows 9045）
  --mcp-port <port>                     本地 MCP HTTP 回环端口（默认 listen_port + 1；仅绑定 127.0.0.1；
                                        不得与 --listen-port 相同；Linux 默认 9045 / Windows 默认 9046）
  --external-ip <ip>                    连接器对外固定 IP（默认 ${DEFAULT_EXTERNAL_IP}；写入证书 SAN，并作为默认对外取数地址主机）
  --public-fetch-origin <url>           对外取数 origin（只填 https://主机:端口；固定路径 /v1/files/content 由程序补全）
  --extra-san <dns:<host>|ip:<ip>>      额外证书 SAN（可重复）；用于多个可达地址，需在中心允许范围内
  --local-api-url <url>                 本机 API 地址（默认 https://127.0.0.1:<port> 或监听地址）
  --storage-dir <dir>                   本地存储目录（默认 <install-dir>/storage）
  --allowed-origins <list>              浏览器 CORS 允许来源，逗号分隔（默认从中心证书 SAN 推导全部中心 Web origins）
  --software-version <ver>              心跳中的软件版本（默认 ${RELEASE_VERSION}）
  --heartbeat-interval-ms <ms>          心跳周期（默认 ${DEFAULT_HEARTBEAT_MS}）

TLS 证书:
  --tls-cert-file <path>                使用已有证书（组织 CA 预签/手动签发）而非自动申请
  --tls-key-file <path>                 已有证书对应的私钥（必须与 --tls-cert-file 同时提供）
  默认: 本机生成密钥对，向部署 CA 申请证书（SAN 自动包含 loopback、连接器自动域名、external_ip 与可选额外 SAN）

环境变量:
  FEEDSTOCK_CENTER_URL                  中心基地址（--center-url 优先）
  FEEDSTOCK_CA_FILE                     已有部署 CA/信任链 PEM（--ca-file 优先）
  FEEDSTOCK_CA_FINGERPRINT              期望的部署 CA SHA-256 指纹（--ca-fingerprint 优先）
  CONNECTOR_MCP_PORT                    本地 MCP HTTP 回环端口（--mcp-port 优先）
  FEEDSTOCK_USERNAME                    中心用户名（--username 优先）
  FEEDSTOCK_PAT / FEEDSTOCK_PAT_FILE    已有 PAT / PAT 文件（--pat、--pat-file 优先）
  密码与新密码只从文件、stdin 或交互式不回显提示读取，不接受环境变量或命令行明文。

其他:
  --non-interactive                     不提示；缺少必需输入或非交互下未提供 CA 指纹时直接失败
  --help, -h                            显示本帮助

产物:
  connector.json (0600, 不含 PAT)、secrets/pat.txt (0600)、secrets/ca.crt (0600)、
  secrets/tls.crt (0600)、secrets/tls.key (0600)、storage/；写入后重新加载配置做本地校验。
  终端输出不显示密码、PAT、连接器凭据、私钥或 CA 私钥。

退出码:
  0 成功；1 中心/认证/所有权/CA 信任/TLS 签发失败；2 用法、输入、本地路径/端口或已有证书校验错误
  系统信任安装失败不改变退出码：setup 继续完成配置并在摘要中如实显示未安装与手工命令。

下一步:
  启动服务: feedstock-connector serve --config <connector.json>
  本机接入: feedstock-connector ingest --config <connector.json> --request <request.json> --pat-file <pat.txt>
`;

// ---------------------------------------------------------------------------
// Layout
// ---------------------------------------------------------------------------

export interface SetupLayoutInput {
  installDir?: string;
  configPath?: string;
  secretsDir?: string;
  storageDir?: string;
  patOutputFile?: string;
}

export interface SetupLayout {
  installDir: string;
  configPath: string;
  secretsDir: string;
  storageDir: string;
  patOutputFile: string;
  caOutputFile: string;
  tlsCertOutputFile: string;
  tlsKeyOutputFile: string;
}

type PathApi = Pick<typeof import('node:path'), 'resolve' | 'join' | 'dirname'>;

/**
 * Resolve all setup output locations with `node:path` so the same logic works on Linux and
 * Windows (tests exercise the win32 path implementation). `--config` alone places the
 * install directory at the config file's directory.
 */
export function resolveSetupLayout(input: SetupLayoutInput, pathApi: PathApi = { resolve, join, dirname }): SetupLayout {
  const cwd = process.cwd();
  let installDir: string;
  if (input.installDir !== undefined && input.installDir.length > 0) {
    installDir = pathApi.resolve(cwd, input.installDir);
  } else if (input.configPath !== undefined && input.configPath.length > 0) {
    installDir = pathApi.dirname(pathApi.resolve(cwd, input.configPath));
  } else {
    installDir = pathApi.resolve(cwd);
  }
  const configPath =
    input.configPath !== undefined && input.configPath.length > 0
      ? pathApi.resolve(cwd, input.configPath)
      : pathApi.join(installDir, 'connector.json');
  const baseDir = installDir;
  const secretsDir =
    input.secretsDir !== undefined && input.secretsDir.length > 0
      ? pathApi.resolve(cwd, input.secretsDir)
      : pathApi.join(baseDir, 'secrets');
  const storageDir =
    input.storageDir !== undefined && input.storageDir.length > 0
      ? pathApi.resolve(cwd, input.storageDir)
      : pathApi.join(baseDir, 'storage');
  const patOutputFile =
    input.patOutputFile !== undefined && input.patOutputFile.length > 0
      ? pathApi.resolve(cwd, input.patOutputFile)
      : pathApi.join(secretsDir, 'pat.txt');
  return {
    installDir,
    configPath,
    secretsDir,
    storageDir,
    patOutputFile,
    caOutputFile: pathApi.join(secretsDir, 'ca.crt'),
    tlsCertOutputFile: pathApi.join(secretsDir, 'tls.crt'),
    tlsKeyOutputFile: pathApi.join(secretsDir, 'tls.key'),
  };
}

interface ExistingSetupConfig {
  connectorId?: string;
  connectorCredential?: string;
  patFileExists: boolean;
  defaults: {
    centerUrl?: string;
    listenHost?: string;
    listenPort?: number;
    mcpListenPort?: number;
    publicFetchOrigin?: string;
    externalIp?: string;
    extraSans?: string[];
    localApiUrl?: string;
    storageDir?: string;
    allowedOrigins?: string[];
    softwareVersion?: string;
    heartbeatIntervalMs?: number;
    caCertFile?: string;
    tlsCertFile?: string;
    tlsKeyFile?: string;
  };
}

function readExistingSetupConfig(layout: SetupLayout): ExistingSetupConfig {
  const result: ExistingSetupConfig = { patFileExists: existsSync(layout.patOutputFile), defaults: {} };
  let raw: Record<string, unknown>;
  try {
    if (!existsSync(layout.configPath)) return result;
    const parsed: unknown = JSON.parse(readFileSync(layout.configPath, 'utf8'));
    if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) return result;
    raw = parsed as Record<string, unknown>;
  } catch {
    return result;
  }
  const safe = <T>(fn: () => T): T | undefined => {
    try {
      return fn();
    } catch {
      return undefined;
    }
  };
  const defaults = result.defaults;
  if (typeof raw.center_url === 'string') defaults.centerUrl = safe(() => normalizeCenterUrl(raw.center_url as string));
  if (typeof raw.listen_host === 'string') defaults.listenHost = safe(() => normalizeListenHost(raw.listen_host as string));
  if (typeof raw.listen_port === 'number' && Number.isInteger(raw.listen_port) && raw.listen_port >= 1 && raw.listen_port <= 65535) {
    defaults.listenPort = raw.listen_port;
  }
  if (typeof raw.mcp_listen_port === 'number' && Number.isInteger(raw.mcp_listen_port) && raw.mcp_listen_port >= 1 && raw.mcp_listen_port <= 65535) {
    defaults.mcpListenPort = raw.mcp_listen_port;
  }
  if (typeof raw.public_fetch_origin === 'string') defaults.publicFetchOrigin = safe(() => normalizePublicFetchOrigin(raw.public_fetch_origin as string));
  if (typeof raw.external_ip === 'string') defaults.externalIp = safe(() => normalizeExternalIp(raw.external_ip as string));
  if (Array.isArray(raw.extra_sans) && raw.extra_sans.every((item) => typeof item === 'string')) {
    defaults.extraSans = safe(() => normalizeExtraSans(raw.extra_sans as string[]));
  }
  if (typeof raw.local_api_url === 'string') defaults.localApiUrl = safe(() => normalizeLocalApiUrl(raw.local_api_url as string));
  if (typeof raw.storage_dir === 'string' && raw.storage_dir.length > 0) defaults.storageDir = raw.storage_dir;
  if (Array.isArray(raw.allowed_origins) && raw.allowed_origins.every((item) => typeof item === 'string')) {
    defaults.allowedOrigins = safe(() => parseAllowedOrigins(raw.allowed_origins as string[]));
  }
  if (typeof raw.ca_cert_file === 'string' && raw.ca_cert_file.length > 0) {
    const candidate = resolve(dirname(layout.configPath), raw.ca_cert_file);
    if (existsSync(candidate)) defaults.caCertFile = candidate;
  }
  if (typeof raw.tls_cert_file === 'string' && typeof raw.tls_key_file === 'string') {
    const certCandidate = resolve(dirname(layout.configPath), raw.tls_cert_file);
    const keyCandidate = resolve(dirname(layout.configPath), raw.tls_key_file);
    if (existsSync(certCandidate) && existsSync(keyCandidate)) {
      defaults.tlsCertFile = certCandidate;
      defaults.tlsKeyFile = keyCandidate;
    }
  }
  if (typeof raw.software_version === 'string') defaults.softwareVersion = safe(() => validateSoftwareVersion(raw.software_version as string));
  if (typeof raw.heartbeat_interval_ms === 'number' && Number.isInteger(raw.heartbeat_interval_ms)) {
    const value = raw.heartbeat_interval_ms;
    if (value >= 1 && value <= MAX_HEARTBEAT_MS) defaults.heartbeatIntervalMs = value;
  }
  if (typeof raw.connector_id === 'string') result.connectorId = safe(() => validateConnectorId(raw.connector_id as string));
  if (typeof raw.credential === 'string') result.connectorCredential = safe(() => validateCredentialValue(raw.credential as string));
  return result;
}

// ---------------------------------------------------------------------------
// Small validation / prompt helpers
// ---------------------------------------------------------------------------

function envValue(io: SetupIo, name: string): string | undefined {
  const value = io.env[name];
  if (value === undefined) return undefined;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : undefined;
}

function resolveCwd(io: SetupIo, value: string): string {
  return resolve(process.cwd(), value);
}

async function promptWithDefault(io: SetupIo, canPrompt: boolean, question: string, defaultValue: string): Promise<string> {
  if (!canPrompt) return defaultValue;
  const answer = (await io.prompt(`${question} [${defaultValue}]: `)).trim();
  return answer.length > 0 ? answer : defaultValue;
}

async function promptRequired(io: SetupIo, canPrompt: boolean, question: string, missingMessage: string): Promise<string> {
  if (!canPrompt) throw new SetupError(missingMessage, 2);
  for (let attempt = 0; attempt < 5; attempt += 1) {
    const answer = (await io.prompt(question)).trim();
    if (answer.length > 0) return answer;
    io.stdout('输入不能为空，请重试。\n');
  }
  throw new SetupError(missingMessage, 2);
}

async function promptSecretRequired(io: SetupIo, canPrompt: boolean, question: string, missingMessage: string): Promise<string> {
  if (!canPrompt) throw new SetupError(missingMessage, 2);
  for (let attempt = 0; attempt < 5; attempt += 1) {
    const answer = (await io.promptSecret(question)).trim();
    if (answer.length > 0) return answer;
    io.stdout('输入不能为空，请重试。\n');
  }
  throw new SetupError(missingMessage, 2);
}

async function promptSecretRaw(io: SetupIo, canPrompt: boolean, question: string, missingMessage: string): Promise<string> {
  if (!canPrompt) throw new SetupError(missingMessage, 2);
  for (let attempt = 0; attempt < 5; attempt += 1) {
    const answer = await io.promptSecret(question);
    if (answer.length > 0) return answer;
    io.stdout('输入不能为空，请重试。\n');
  }
  throw new SetupError(missingMessage, 2);
}

async function promptChoice(
  io: SetupIo,
  canPrompt: boolean,
  question: string,
  options: Array<{ value: string; label: string }>,
  defaultIndex = 0,
): Promise<string> {
  if (!canPrompt) return options[defaultIndex].value;
  const rendered = options.map((option, index) => `[${index + 1}] ${option.label}`).join('；');
  for (let attempt = 0; attempt < 5; attempt += 1) {
    const answer = (await io.prompt(`${question} ${rendered}（默认 ${defaultIndex + 1}）: `)).trim();
    if (answer === '') return options[defaultIndex].value;
    const index = Number(answer);
    if (Number.isInteger(index) && index >= 1 && index <= options.length) return options[index - 1].value;
    const direct = options.find((option) => option.value === answer);
    if (direct !== undefined) return direct.value;
    io.stdout('输入无效，请输入选项编号。\n');
  }
  throw new SetupError('未选择有效选项', 2);
}

function normalizeCenterUrl(raw: string): string {
  const value = raw.trim();
  if (value.length === 0 || value.length > 2048) throw new SetupError('center_url 必须是非空 https URL（最长 2048）', 2);
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    throw new SetupError('center_url 不是合法 URL', 2);
  }
  if (url.protocol !== 'https:') throw new SetupError('center_url 必须使用 https://', 2);
  if (url.username.length > 0 || url.password.length > 0) throw new SetupError('center_url 不得包含凭据', 2);
  if (url.search.length > 0 || url.hash.length > 0) throw new SetupError('center_url 不得包含查询串或片段', 2);
  if (url.hostname.length === 0) throw new SetupError('center_url 必须包含主机', 2);
  const path = url.pathname === '/' ? '' : url.pathname.replace(/\/+$/, '');
  return `${url.origin}${path}`;
}

function normalizeListenHost(raw: string): string {
  const value = raw.trim();
  if (value.length === 0 || value.length > 255 || value.includes('\u0000')) {
    throw new SetupError('listen_host 必须是非空的主机名或 IP 地址', 2);
  }
  if (value === '0.0.0.0' || value === '::') return value;
  if (value.startsWith('[') || value.endsWith(']')) throw new SetupError('listen_host 请直接填 IPv6 地址，不要加方括号', 2);
  if (/^[0-9.]+$/.test(value) || value.includes(':')) {
    const normalized = normalizeIpLiteral(value);
    if (normalized === undefined) throw new SetupError('listen_host 不是合法的 IP 地址', 2);
    return normalized;
  }
  const host = value.toLowerCase();
  if (!/^(?=.{1,253}$)(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$/.test(host)) {
    throw new SetupError('listen_host 不是合法的主机名或 IP 地址', 2);
  }
  return host;
}

function normalizeIpLiteral(value: string): string | undefined {
  if (isIP(value) === 4) return value;
  if (isIP(value) !== 6 || value.includes('%')) return undefined;
  try {
    const url = new URL(`https://[${value}]/`);
    return url.hostname.replace(/^\[|\]$/g, '').toLowerCase();
  } catch {
    return undefined;
  }
}

function defaultPublicFetchOrigin(externalIp: string, listenPort: number): string {
  const host = isIP(externalIp) === 6 ? `[${externalIp}]` : externalIp;
  return `https://${host}:${listenPort}`;
}

function normalizePublicFetchOrigin(raw: string): string {
  const value = raw.trim();
  if (value.length === 0 || value.length > 2048) throw new SetupError('public_fetch_origin 必须是非空 https URL（最长 2048）', 2);
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    throw new SetupError('public_fetch_origin 不是合法 URL', 2);
  }
  if (url.protocol !== 'https:') throw new SetupError('public_fetch_origin 必须使用 https://', 2);
  if (url.username.length > 0 || url.password.length > 0) throw new SetupError('public_fetch_origin 不得包含凭据', 2);
  if (url.search.length > 0 || url.hash.length > 0) throw new SetupError('public_fetch_origin 不得包含查询串或片段', 2);
  if (url.hostname.length === 0) throw new SetupError('public_fetch_origin 必须包含主机', 2);
  const path = url.pathname.replace(/\/+$/, '');
  if (path !== '' && path !== '/' && path !== '/v1/files/content') {
    throw new SetupError('public_fetch_origin 只能填写 https://主机:端口；路径 /v1/files/content 由程序自动补全', 2);
  }
  if (normalizeHost(url.hostname) === undefined) {
    throw new SetupError('public_fetch_origin 的主机名不是合法 DNS 名称或 IP 地址', 2);
  }
  return url.origin;
}

function normalizeExternalIp(raw: string): string {
  const value = raw.trim();
  const normalized = normalizeHost(value);
  if (normalized === undefined || normalized.kind !== 'ip') {
    throw new SetupError('external_ip 必须是 IPv4 或 IPv6 地址', 2);
  }
  return normalized.value;
}

function normalizeExtraSans(rawList: string[]): string[] {
  const result: string[] = [];
  for (const raw of rawList) {
    for (const part of raw.split(',')) {
      const value = part.trim();
      if (value.length === 0) continue;
      const match = /^(dns|ip):(.+)$/.exec(value);
      if (match === null) throw new SetupError('额外 SAN 必须使用 dns:<主机名> 或 ip:<IP>', 2);
      const host = normalizeHost(match[2]);
      if (host === undefined || host.kind !== match[1]) throw new SetupError(`额外 SAN 无效：${value}`, 2);
      if (!result.includes(host.san)) result.push(host.san);
    }
  }
  return result;
}

function defaultLocalApiUrl(listenHost: string, listenPort: number): string {
  const loopbackHosts = new Set(['0.0.0.0', '::', '127.0.0.1', 'localhost', '::1']);
  if (loopbackHosts.has(listenHost)) return `https://127.0.0.1:${listenPort}`;
  const host = listenHost.includes(':') ? `[${listenHost}]` : listenHost;
  return `https://${host}:${listenPort}`;
}

function normalizeLocalApiUrl(raw: string): string {
  const value = raw.trim();
  if (value.length === 0 || value.length > 2048) throw new SetupError('local_api_url 必须是非空 https URL（最长 2048）', 2);
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    throw new SetupError('local_api_url 不是合法 URL', 2);
  }
  if (url.protocol !== 'https:') throw new SetupError('local_api_url 必须使用 https://', 2);
  if (url.username.length > 0 || url.password.length > 0) throw new SetupError('local_api_url 不得包含凭据', 2);
  if (url.search.length > 0 || url.hash.length > 0) throw new SetupError('local_api_url 不得包含查询串或片段', 2);
  if (url.pathname !== '/' && url.pathname !== '') throw new SetupError('local_api_url 只能是 scheme://host[:port]，不得包含路径', 2);
  if (url.hostname.length === 0) throw new SetupError('local_api_url 必须包含主机', 2);
  return url.origin;
}

async function promptCenterUrl(io: SetupIo, canPrompt: boolean, defaultUrl: string): Promise<string> {
  if (!canPrompt) return defaultUrl;
  const answer = (
    await io.prompt(
      `中心 URL（1=localhost，2=${CENTER_PUBLIC_URL}，3=自定义 URL）[${defaultUrl}]: `,
    )
  ).trim();
  if (answer === '') return defaultUrl;
  if (answer === '1') return DEFAULT_CENTER_URL;
  if (answer === '2') return CENTER_PUBLIC_URL;
  if (answer === '3') {
    const custom = (await io.prompt('自定义中心 URL: ')).trim();
    if (custom.length === 0) throw new SetupError('自定义中心 URL 不能为空', 2);
    return custom;
  }
  return answer;
}

function centerOriginsFromSubjectAltName(centerUrl: string, subjectAltName: string | undefined): string[] {
  const base = new URL(centerUrl);
  const origins = new Set<string>([base.origin]);
  if (subjectAltName !== undefined) {
    for (const part of subjectAltName.split(',')) {
      const match = /^\s*(DNS|IP Address|IP):(.+?)\s*$/.exec(part);
      if (match === null) continue;
      const host = normalizeHost(match[2]);
      if (host === undefined) continue;
      const hostPart = host.kind === 'ip' && host.value.includes(':') ? `[${host.value}]` : host.value;
      origins.add(`${base.protocol}//${hostPart}${base.port !== '' ? `:${base.port}` : ''}`);
    }
  }
  return [...origins];
}

function hostsFileHint(platform: NodeJS.Platform): string {
  if (platform === 'win32') {
    return 'Windows hosts 文件：C:\\Windows\\System32\\drivers\\etc\\hosts（Administrator 编辑，添加 "<IP> <域名>"）';
  }
  return 'hosts 文件：/etc/hosts（Linux/macOS，添加 "<IP> <域名>"）';
}

function parseAllowedOrigins(rawList: string[]): string[] {
  const entries = rawList
    .flatMap((entry) => entry.split(','))
    .map((entry) => entry.trim())
    .filter((entry) => entry.length > 0);
  const result: string[] = [];
  for (const entry of entries) {
    let url: URL;
    try {
      url = new URL(entry);
    } catch {
      throw new SetupError('allowed_origins 中存在非法 origin', 2);
    }
    if (url.protocol !== 'https:' && url.protocol !== 'http:') throw new SetupError('allowed_origins 每项必须使用 http:// 或 https://', 2);
    if (url.username.length > 0 || url.password.length > 0) throw new SetupError('allowed_origins 不得包含凭据', 2);
    if (url.pathname !== '/' || url.search.length > 0 || url.hash.length > 0) {
      throw new SetupError('allowed_origins 每项必须是 origin（不含路径、查询串或片段）', 2);
    }
    if (!result.includes(url.origin)) result.push(url.origin);
  }
  return result;
}

function validatePatValue(value: string, label: string): string {
  const trimmed = value.trim();
  if (trimmed.length === 0) throw new SetupError(`${label}为空`, 2);
  if (trimmed.length > MAX_PAT_LENGTH) throw new SetupError(`${label}过长`, 2);
  if (/[\s\u0000-\u001f\u007f]/.test(trimmed)) throw new SetupError(`${label}包含空白或控制字符`, 2);
  return trimmed;
}

function validateCredentialValue(value: string): string {
  const trimmed = value.trim();
  if (trimmed.length === 0 || trimmed.length > MAX_CREDENTIAL_LENGTH || !CREDENTIAL_PATTERN.test(trimmed)) {
    throw new SetupError('连接器凭据格式无效（应为 fsc_ 开头的可打印字符）', 2);
  }
  return trimmed;
}

function validateConnectorId(value: string): string {
  const trimmed = value.trim();
  if (!UUID_PATTERN.test(trimmed)) throw new SetupError('connector_id 必须是 UUID', 2);
  // UUID 大小写不敏感；自动连接器域名按中心规范的小写 connector_id 计算。
  return trimmed.toLowerCase();
}

function validateSoftwareVersion(raw: string): string {
  const value = raw.trim();
  if (value.length === 0) throw new SetupError('software_version 不能为空', 2);
  let codePoints = 0;
  for (const _ of value) codePoints += 1;
  if (codePoints > 128) throw new SetupError('software_version 最长为 128 个字符', 2);
  if (/[\u0000-\u001f\u007f]/.test(value)) throw new SetupError('software_version 不得包含控制字符', 2);
  return value;
}

function validatePatName(value: string): string {
  const trimmed = value.trim();
  if (trimmed.length < 1 || trimmed.length > 64 || /[\u0000-\u001f\u007f]/.test(trimmed)) {
    throw new SetupError('PAT 名称必须为 1..64 个字符且不含控制字符', 2);
  }
  return trimmed;
}

function defaultPatName(): string {
  const rawHost = hostname()
    .toLowerCase()
    .replace(/[^a-z0-9.-]/g, '-')
    .replace(/^-+|-+$/g, '');
  const suffix = rawHost.length > 0 ? rawHost : 'host';
  const name = `feedstock-connector-${suffix}`;
  return name.length > 64 ? name.slice(0, 64).replace(/-+$/g, '') : name;
}

function stripTrailingNewlines(value: string): string {
  return value.replace(/[\r\n]+$/, '');
}

function readUtf8File(io: SetupIo, pathValue: string, label: string): string {
  const path = resolveCwd(io, pathValue);
  try {
    return readFileSync(path, 'utf8');
  } catch {
    throw new SetupError(`无法读取${label}：${path}`, 2);
  }
}

function readSecretFromFile(io: SetupIo, pathValue: string, label: string): string {
  const raw = stripTrailingNewlines(readUtf8File(io, pathValue, label));
  if (raw.length === 0) throw new SetupError(`${label}为空`, 2);
  if (/[\r\n\u0000]/.test(raw)) throw new SetupError(`${label}只能包含单行密码`, 2);
  return raw;
}

function readPatFile(io: SetupIo, pathValue: string): string {
  const raw = readUtf8File(io, pathValue, 'PAT 文件');
  return validatePatValue(raw, 'PAT 文件内容');
}

function readCredentialFile(io: SetupIo, pathValue: string): string {
  const raw = readUtf8File(io, pathValue, '连接器凭据文件');
  return validateCredentialValue(raw);
}

// ---------------------------------------------------------------------------
// Local preflight: directories, targets and listen port
// ---------------------------------------------------------------------------

function nearestExistingAncestor(target: string): string {
  let current = target;
  for (let depth = 0; depth < 64; depth += 1) {
    if (existsSync(current)) return current;
    const parent = dirname(current);
    if (parent === current) return current;
    current = parent;
  }
  return current;
}

function assertDirectoryUsable(path: string, label: string): void {
  if (path.length === 0 || path.includes('\u0000')) throw new SetupError(`${label}路径无效`, 2);
  if (existsSync(path)) {
    let stat;
    try {
      stat = statSync(path);
    } catch {
      throw new SetupError(`${label}无法访问：${path}`, 2);
    }
    if (!stat.isDirectory()) throw new SetupError(`${label}已存在但不是目录：${path}`, 2);
    try {
      accessSync(path, constants.W_OK | constants.X_OK);
    } catch {
      throw new SetupError(`${label}不可写：${path}`, 2);
    }
    return;
  }
  const ancestor = nearestExistingAncestor(path);
  let ancestorStat;
  try {
    ancestorStat = statSync(ancestor);
  } catch {
    throw new SetupError(`${label}无法创建：上级路径不可访问（${ancestor}）`, 2);
  }
  if (!ancestorStat.isDirectory()) {
    throw new SetupError(`${label}无法创建：上级路径不是目录（${ancestor}）`, 2);
  }
  try {
    accessSync(ancestor, constants.W_OK | constants.X_OK);
  } catch {
    throw new SetupError(`${label}无法创建：上级目录不可写（${ancestor}）`, 2);
  }
}

function assertFileTargetUsable(path: string, label: string): void {
  if (path.length === 0 || path.includes('\u0000')) throw new SetupError(`${label}路径无效`, 2);
  if (existsSync(path)) {
    let stat;
    try {
      stat = statSync(path);
    } catch {
      throw new SetupError(`${label}无法访问：${path}`, 2);
    }
    if (stat.isDirectory()) throw new SetupError(`${label}目标路径是一个目录：${path}`, 2);
    if (!stat.isFile()) throw new SetupError(`${label}目标路径不是普通文件：${path}`, 2);
  }
  assertDirectoryUsable(dirname(path), `${label}所在目录`);
}

function preflightLocalTargets(layout: SetupLayout, storageDir: string, writeCaFile: boolean): void {
  assertDirectoryUsable(layout.installDir, '安装目录');
  assertDirectoryUsable(layout.secretsDir, '秘密文件目录');
  assertDirectoryUsable(storageDir, '存储目录');
  assertFileTargetUsable(layout.configPath, '配置文件');
  assertFileTargetUsable(layout.patOutputFile, 'PAT 文件');
  if (writeCaFile) assertFileTargetUsable(layout.caOutputFile, 'CA 文件');
  assertFileTargetUsable(layout.tlsCertOutputFile, 'TLS 证书文件');
  assertFileTargetUsable(layout.tlsKeyOutputFile, 'TLS 私钥文件');
}

function assertDistinctArtifactPaths(layout: SetupLayout, writeCaFile: boolean): void {
  const entries: Array<[string, string]> = [
    ['connector.json', layout.configPath],
    ['PAT 文件', layout.patOutputFile],
    ['TLS 证书', layout.tlsCertOutputFile],
    ['TLS 私钥', layout.tlsKeyOutputFile],
  ];
  if (writeCaFile) entries.push(['CA 文件', layout.caOutputFile]);
  const seen = new Map<string, string>();
  for (const [label, path] of entries) {
    const existing = seen.get(path);
    if (existing !== undefined) throw new SetupError(`${label}与${existing}不能使用同一路径`, 2);
    seen.set(path, label);
  }
}

async function assertPortAvailable(
  host: string,
  port: number,
  options: { label?: string; flag?: string; hostFlag?: string } = {},
): Promise<void> {
  const label = options.label ?? '监听端口';
  const flag = options.flag ?? '--listen-port';
  const hostFlag = options.hostFlag ?? '--listen-host';
  await new Promise<void>((resolvePromise, rejectPromise) => {
    const server = createNetServer();
    server.once('error', (err: NodeJS.ErrnoException) => {
      const code = err.code;
      let message: string;
      if (code === 'EADDRINUSE') {
        message = `${label} ${port}（${host}）已被占用：请停止占用该端口的进程，或使用 ${flag} 选择其他端口`;
      } else if (code === 'EACCES') {
        message = `没有权限绑定${label} ${port}（${host}）`;
      } else if (code === 'EADDRNOTAVAIL') {
        message = `本机不存在监听地址 ${host}：请检查 ${hostFlag} 是否为本机地址`;
      } else {
        message = `无法绑定监听地址 ${host}:${port}${code ? `（${code}）` : ''}`;
      }
      rejectPromise(new SetupError(message, 2));
    });
    server.listen({ port, host, exclusive: true }, () => {
      server.close(() => resolvePromise());
    });
  });
}

// ---------------------------------------------------------------------------
// Error formatting
// ---------------------------------------------------------------------------

const TLS_ERROR_CODES = new Set([
  'DEPTH_ZERO_SELF_SIGNED_CERT',
  'SELF_SIGNED_CERT_IN_CHAIN',
  'UNABLE_TO_VERIFY_LEAF_SIGNATURE',
  'UNABLE_TO_GET_ISSUER_CERT_LOCALLY',
  'UNABLE_TO_GET_ISSUER_CERT',
  'CERT_HAS_EXPIRED',
  'CERT_NOT_YET_VALID',
  'CERT_UNTRUSTED',
  'ERR_TLS_CERT_ALTNAME_INVALID',
  'ERR_TLS_HANDSHAKE_TIMEOUT',
  'HOSTNAME_MISMATCH',
]);

function describeNetworkFailure(err: SetupNetworkError): string {
  const code = err.code;
  if (code !== undefined && TLS_ERROR_CODES.has(code)) {
    return `TLS 校验失败（${code}）：请核对中心 URL、部署 CA 文件/指纹、系统时间与主机名`;
  }
  switch (code) {
    case 'ECONNREFUSED':
      return '无法连接中心（ECONNREFUSED）：请确认中心已启动、地址/端口正确，且跨设备/WSL 端口转发与防火墙已放行';
    case 'ENOTFOUND':
    case 'EAI_AGAIN':
      return '无法解析中心主机名（ENOTFOUND/EAI_AGAIN）：请检查 --center-url 与 DNS；若使用固定域名，请在客户端 hosts 添加解析（Windows: C:\\Windows\\System32\\drivers\\etc\\hosts；Linux/macOS: /etc/hosts）';
    case 'ETIMEDOUT':
      return '连接中心超时（ETIMEDOUT）：请检查网络与防火墙';
    case 'ECONNRESET':
      return '连接中心被重置（ECONNRESET）';
    case 'RESPONSE_TOO_LARGE':
      return '中心响应过大';
    default:
      return `无法连接中心${code ? `（${code}）` : ''}`;
  }
}

function formatHttpError(err: SetupHttpError): string {
  const head = `HTTP ${err.status} ${err.code}`;
  const detail = err.detail !== undefined ? `：${err.detail}` : '';
  let fields = '';
  if (err.errors.length > 0) {
    const rendered = err.errors
      .map((entry) => `${entry.field.length > 0 ? `${entry.field}: ` : ''}${entry.message}${entry.code !== undefined ? ` [${entry.code}]` : ''}`)
      .join('；');
    fields = `（${rendered}）`;
  }
  const requestId = err.requestId !== undefined ? `（request_id ${err.requestId}）` : '';
  return `${head}${detail}${fields}${requestId}`;
}

function caUnavailableHint(): string {
  return (
    '中心未提供部署 CA（GET /api/v1/ca 返回 503 connector.certificate_unavailable）。' +
    '请使用 --ca-file 提供中心安装器输出的 CA 文件，或联系部署管理员配置 CONNECTOR_CA_CERT_FILE。'
  );
}

function certificateIssueErrorMessage(err: SetupHttpError, connectorId: string, requestedSans: string[]): string {
  if (err.code === 'connector.certificate_unavailable') {
    return (
      '中心未启用连接器证书自动签发（503 connector.certificate_unavailable）。' +
      '可改用已有/组织 CA 预签证书（--tls-cert-file 与 --tls-key-file），或由部署管理员在中心配置 ' +
      'CONNECTOR_CA_CERT_FILE 与 CONNECTOR_CA_KEY_FILE 后重试。setup 不会跳过校验或静默降级。'
    );
  }
  if (err.code === 'connector.certificate_san_not_allowed') {
    const reasons: string[] = [];
    for (const entry of err.errors) {
      let sanLabel = entry.field;
      const match = /^subject_alt_names\[(\d+)\]$/.exec(entry.field);
      if (match) {
        const requested = requestedSans[Number(match[1])];
        if (requested !== undefined) sanLabel = requested;
      }
      const why =
        entry.code === 'center_identity'
          ? '属于中心自身访问主机名/IP'
          : entry.code === 'reserved_name'
            ? '是保留名/保留 IP'
            : entry.code === 'not_allowed'
              ? '不在部署允许范围'
              : entry.message.length > 0
                ? entry.message
                : '不被允许';
      reasons.push(`${sanLabel}：${why}${entry.code !== undefined ? `（${entry.code}）` : ''}`);
    }
    const detail = reasons.length > 0 ? `：${reasons.join('；')}` : '';
    return (
      `中心拒绝了请求的 SAN${detail}。可采取：同机部署请把 public_fetch_origin 改为 loopback` +
      '（https://localhost:<port>/v1/files/content）；跨设备请使用部署域名下独立的连接器主机名' +
      '（如 connector.<domain>）或部署允许 CIDR 内的主机 IP，并请管理员配置 ' +
      'CONNECTOR_CERT_ALLOWED_DOMAINS / CONNECTOR_CERT_ALLOWED_CIDRS；也可以改用已有/组织 CA ' +
      '预签证书（--tls-cert-file/--tls-key-file）。setup 不会静默降级。'
    );
  }
  if (err.status === 404 || err.code === 'resource.not_found') {
    return `连接器 ${connectorId} 不存在或当前账户无权为其签发证书（非所有者）。复用与签发必须使用连接器所有者的数据源账户。`;
  }
  if (err.code === 'auth.password_change_required') {
    return '当前账户必须先修改密码才能签发证书；请先登录中心修改密码，或不带 --pat 交互运行 setup 完成改密后重新登录。';
  }
  if (err.code === 'auth.account_disabled') return '当前账户已停用，无法签发证书。';
  if (err.status === 401) return `认证失败（${formatHttpError(err)}）；请检查 PAT / 登录状态后重试。`;
  if (err.code === 'validation.failed' || err.code === 'version.unsupported') {
    return `证书签发请求被中心拒绝（${formatHttpError(err)}）；请检查请求字段与契约版本。`;
  }
  return `证书签发失败（${formatHttpError(err)}）；未写入证书或配置。`;
}

// ---------------------------------------------------------------------------
// CA trust bootstrap
// ---------------------------------------------------------------------------

interface TrustedCa {
  source: 'download' | 'file' | 'system';
  caPem: string;
  fingerprint: string;
  /** Trust bundle passed to the HTTPS client; undefined means the OS trust store. */
  tlsCa?: Buffer;
  writeFile: boolean;
  /** Subject Alternative Name text from the center's TLS certificate, when available. */
  centerSubjectAltName?: string;
}

function validateCaResponse(pem: string, headerFingerprint: string | undefined): { caPem: string; fingerprint: string } {
  if (headerFingerprint === undefined || !/^[a-f0-9]{64}$/.test(headerFingerprint)) {
    throw new SetupError(
      '中心 /api/v1/ca 响应缺少或包含无效的 X-Feedstock-CA-SHA256 指纹响应头；拒绝信任下载到的 CA',
      1,
    );
  }
  let chain;
  try {
    chain = parseCaPem(pem);
  } catch (err) {
    const reason = err instanceof TlsValidationError ? err.message : '证书内容无效';
    throw new SetupError(`中心返回的部署 CA 无效：${reason}；拒绝信任`, 1);
  }
  if (chain.fingerprint !== headerFingerprint) {
    throw new SetupError(
      '中心 CA 响应头中的指纹与响应体证书独立计算的 SHA-256 不一致；拒绝信任（可能响应被篡改或配置不一致）',
      1,
    );
  }
  return { caPem: normalizePem(chain.blocks), fingerprint: chain.fingerprint };
}

async function verifyCenterHealth(client: SetupCenterClient, tlsCa: Buffer | undefined, systemTrust: boolean): Promise<string | undefined> {
  try {
    return await client.health(tlsCa);
  } catch (err) {
    if (err instanceof SetupNetworkError) {
      const prefix = systemTrust
        ? '无法用系统信任库验证中心 TLS'
        : '无法与中心建立可信的 HTTPS 连接';
      throw new SetupError(`${prefix}：${describeNetworkFailure(err)}。setup 不会默认跳过 TLS 校验。`, 1);
    }
    if (err instanceof SetupHttpError) {
      throw new SetupError(`中心健康检查失败（${formatHttpError(err)}）`, 1);
    }
    throw err;
  }
}

async function confirmDownloadedFingerprint(
  io: SetupIo,
  canPrompt: boolean,
  actual: string,
  expected: string | undefined,
): Promise<void> {
  io.stdout(`部署 CA SHA-256 指纹：${actual}\n`);
  if (expected !== undefined) {
    if (expected !== actual) {
      throw new SetupError(
        `CA 指纹不匹配：期望 ${expected}，下载到的部署 CA 为 ${actual}；已中止，未写入任何信任或配置`,
        1,
      );
    }
    return;
  }
  if (!canPrompt) {
    throw new SetupError(
      '非交互模式不会仅凭下载成功就信任 CA：请通过 --ca-fingerprint（或环境变量 FEEDSTOCK_CA_FINGERPRINT）' +
        '提供期望指纹，或使用 --ca-file <path> / --ca-source system',
      2,
    );
  }
  const answer = (await io.prompt('请与中心安装器输出的 CA SHA-256 指纹核对：输入该指纹或 yes 确认一致（其他输入取消）: '))
    .trim()
    .toLowerCase();
  if (answer === 'yes' || answer === 'y' || normalizeFingerprint(answer) === actual) return;
  throw new SetupError('未确认部署 CA 指纹，已取消（未写入任何信任或配置）', 2);
}

async function acquireTrustedCa(
  io: SetupIo,
  canPrompt: boolean,
  args: SetupArgs,
  centerUrl: string,
  existingCaFile?: string,
): Promise<TrustedCa> {
  const client = new SetupCenterClient(centerUrl);
  const envCaFile = args.caFile ?? envValue(io, 'FEEDSTOCK_CA_FILE');
  const expectedRaw = args.caFingerprint ?? envValue(io, 'FEEDSTOCK_CA_FINGERPRINT');
  let expected: string | undefined;
  if (expectedRaw !== undefined) {
    expected = normalizeFingerprint(expectedRaw);
    if (expected === undefined) {
      throw new SetupError('CA 期望指纹格式无效：需为 64 位十六进制 SHA-256（可带冒号或大写）', 2);
    }
  }

  let mode: 'download' | 'file' | 'system';
  if (args.caSource !== undefined) {
    mode = args.caSource;
  } else if (envCaFile !== undefined) {
    mode = 'file';
  } else if (canPrompt && expected === undefined) {
    mode = (await promptChoice(
      io,
      canPrompt,
      'CA 信任来源',
      existingCaFile !== undefined
        ? [
            { value: 'file', label: '复用安装目录中的已有 CA 文件（默认）' },
            { value: 'download', label: '从中心下载部署 CA 并核对指纹' },
            { value: 'system', label: '使用系统信任库（部署 CA 已安装到系统信任）' },
          ]
        : [
            { value: 'download', label: '从中心下载部署 CA 并核对指纹' },
            { value: 'file', label: '使用已有 CA 文件' },
            { value: 'system', label: '使用系统信任库（部署 CA 已安装到系统信任）' },
          ],
      0,
    )) as 'download' | 'file' | 'system';
  } else if (existingCaFile !== undefined && expected === undefined) {
    mode = 'file';
  } else {
    mode = 'download';
  }

  if (mode === 'file') {
    let caFile = envCaFile ?? existingCaFile;
    if (caFile === undefined) {
      caFile = await promptRequired(
        io,
        canPrompt,
        'CA 文件路径: ',
        '使用 --ca-source file 时需要 --ca-file <path> 或环境变量 FEEDSTOCK_CA_FILE',
      );
    }
    const rawPem = readUtf8File(io, caFile, 'CA 文件');
    let chain;
    try {
      chain = parseCaPem(rawPem);
    } catch (err) {
      const reason = err instanceof TlsValidationError ? err.message : '证书内容无效';
      throw new SetupError(`CA 文件无效：${reason}`, 2);
    }
    io.stdout(`部署 CA SHA-256 指纹：${chain.fingerprint}\n`);
    if (expected !== undefined) {
      if (expected !== chain.fingerprint) {
        throw new SetupError(
          `CA 指纹不匹配：期望 ${expected}，CA 文件 ${chain.fingerprint}；已中止，未写入任何配置`,
          2,
        );
      }
    } else if (canPrompt) {
      const answer = (await io.prompt('请与中心安装器输出的 CA SHA-256 指纹核对：输入该指纹或 yes 确认一致（其他输入取消）: '))
        .trim()
        .toLowerCase();
      if (!(answer === 'yes' || answer === 'y' || normalizeFingerprint(answer) === chain.fingerprint)) {
        throw new SetupError('未确认部署 CA 指纹，已取消（未写入任何信任或配置）', 2);
      }
    }
    const caPem = normalizePem(chain.blocks);
    const tlsCa = Buffer.from(caPem, 'utf8');
    const centerSubjectAltName = await verifyCenterHealth(client, tlsCa, false);
    return { source: 'file', caPem, fingerprint: chain.fingerprint, tlsCa, writeFile: true, centerSubjectAltName };
  }

  if (mode === 'system') {
    io.stdout('使用系统信任库：部署 CA 必须已安装到当前操作系统的受信任根证书存储，setup 不会写入 ca_cert_file。\n');
    const centerSubjectAltName = await verifyCenterHealth(client, undefined, true);
    let downloaded: { pem: string; headerFingerprint?: string };
    try {
      downloaded = await client.downloadCaVerified(undefined);
    } catch (err) {
      if (err instanceof SetupHttpError) {
        if (err.code === 'connector.certificate_unavailable' || err.status === 503) {
          throw new SetupError(
            '系统信任模式下需要 GET /api/v1/ca 返回部署 CA 以校验证书链；当前不可用（503 connector.certificate_unavailable）。' +
              '请改用 --ca-file 或 --ca-fingerprint 提供部署 CA。',
            1,
          );
        }
        if (err.status === 404 || err.code === 'resource.not_found') {
          throw new SetupError(
            '中心未提供 GET /api/v1/ca（HTTP 404 resource.not_found）：请确认中心 URL 只包含协议/主机/端口，' +
              '且中心版本包含部署 CA 接口；如中心仍在旧版本，请先升级中心。',
            1,
          );
        }
        throw new SetupError(`获取部署 CA 失败（${formatHttpError(err)}）；无法校验证书链`, 1);
      }
      if (err instanceof SetupNetworkError) {
        throw new SetupError(`获取部署 CA 失败：${describeNetworkFailure(err)}`, 1);
      }
      throw err;
    }
    const validated = validateCaResponse(downloaded.pem, downloaded.headerFingerprint);
    io.stdout(`部署 CA SHA-256 指纹：${validated.fingerprint}\n`);
    if (expected !== undefined && expected !== validated.fingerprint) {
      throw new SetupError(
        `CA 指纹不匹配：期望 ${expected}，中心提供的部署 CA 为 ${validated.fingerprint}；已中止，未写入任何配置`,
        1,
      );
    }
    return { source: 'system', caPem: validated.caPem, fingerprint: validated.fingerprint, writeFile: false, centerSubjectAltName };
  }

  // Download bootstrap: the CA itself is not yet trusted, so this single GET is unverified and
  // the result is trusted only after the out-of-band fingerprint check below.
  let downloaded: { pem: string; headerFingerprint?: string } | undefined;
  let lastError: unknown;
  for (let attempt = 0; attempt < 2; attempt += 1) {
    try {
      downloaded = await client.downloadCaUnverified();
      lastError = undefined;
      break;
    } catch (err) {
      lastError = err;
      if (err instanceof SetupHttpError) break;
    }
  }
  if (downloaded === undefined) {
    if (lastError instanceof SetupHttpError) {
      if (lastError.code === 'connector.certificate_unavailable' || lastError.status === 503) {
        throw new SetupError(caUnavailableHint(), 1);
      }
      if (lastError.status === 404 || lastError.code === 'resource.not_found') {
        throw new SetupError(
          '中心未提供 GET /api/v1/ca（HTTP 404 resource.not_found）：请确认中心 URL 只包含协议/主机/端口，' +
            '且中心版本包含部署 CA 接口；如中心仍在旧版本，请先升级中心。',
          1,
        );
      }
      throw new SetupError(`获取部署 CA 失败（${formatHttpError(lastError)}）`, 1);
    }
    if (lastError instanceof SetupNetworkError) {
      throw new SetupError(`无法访问中心 CA 下载地址：${describeNetworkFailure(lastError)}`, 1);
    }
    throw new SetupError('获取部署 CA 失败', 1);
  }
  const validated = validateCaResponse(downloaded.pem, downloaded.headerFingerprint);
  await confirmDownloadedFingerprint(io, canPrompt, validated.fingerprint, expected);
  const tlsCa = Buffer.from(validated.caPem, 'utf8');
  const centerSubjectAltName = await verifyCenterHealth(client, tlsCa, false);
  return { source: 'download', caPem: validated.caPem, fingerprint: validated.fingerprint, tlsCa, writeFile: true, centerSubjectAltName };
}

// ---------------------------------------------------------------------------
// Login, password change and ownership
// ---------------------------------------------------------------------------

function requirePasswordPolicy(password: string, label: string): void {
  if (!PASSWORD_POLICY.test(password)) {
    throw new SetupError(`${label}不符合策略：至少 8 位 ASCII 字符，且同时包含字母和数字`, 2);
  }
}

interface LoginContext {
  user: CenterUser;
  sessionCookie: string;
  actingAuth: SetupAuth;
}

async function loginWithPassword(
  io: SetupIo,
  canPrompt: boolean,
  client: SetupCenterClient,
  username: string,
  password: string,
  newPasswordFile: string | undefined,
): Promise<LoginContext> {
  let currentPassword = password;
  let loginResult: LoginResult;
  try {
    loginResult = await client.login(username, currentPassword);
  } catch (err) {
    if (err instanceof SetupHttpError) {
      if (err.code === 'auth.invalid_credentials' || err.status === 401) {
        throw new SetupError('登录失败：用户名或密码错误（setup 不会保存密码，也不会回显密码）', 1);
      }
      if (err.code === 'auth.account_disabled') throw new SetupError('登录失败：账户已停用', 1);
      throw new SetupError(`登录失败（${formatHttpError(err)}）`, 1);
    }
    if (err instanceof SetupNetworkError) throw new SetupError(`登录请求失败：${describeNetworkFailure(err)}`, 1);
    throw err;
  }

  if (loginResult.passwordChangeRequired) {
    io.stdout('该账户首次登录或管理员重置后必须先修改密码；修改完成后需要重新登录，setup 不会保存密码。\n');
    let newPassword: string | undefined;
    if (newPasswordFile !== undefined) {
      newPassword = readSecretFromFile(io, newPasswordFile, '新密码文件');
      requirePasswordPolicy(newPassword, '新密码');
    } else if (canPrompt) {
      for (let attempt = 0; attempt < 3; attempt += 1) {
        const first = await io.promptSecret('新密码（至少 8 位，含字母和数字，不回显）: ');
        const second = await io.promptSecret('再次输入新密码: ');
        if (first !== second) {
          io.stdout('两次输入不一致，请重试。\n');
          continue;
        }
        try {
          requirePasswordPolicy(first, '新密码');
        } catch (err) {
          io.stdout(`${err instanceof Error ? err.message : '新密码不符合策略'}\n`);
          continue;
        }
        newPassword = first;
        break;
      }
      if (newPassword === undefined) throw new SetupError('未提供符合策略的新密码，无法继续', 2);
    } else {
      throw new SetupError('该账户必须先修改密码；非交互模式请通过 --new-password-file <path> 提供新密码', 2);
    }
    try {
      await client.changePassword(loginResult.sessionCookie, currentPassword, newPassword);
    } catch (err) {
      if (err instanceof SetupHttpError) {
        if (err.code === 'auth.invalid_credentials' || err.status === 401) {
          throw new SetupError('修改密码失败：当前密码不正确', 1);
        }
        throw new SetupError(`修改密码失败（${formatHttpError(err)}）`, 1);
      }
      if (err instanceof SetupNetworkError) throw new SetupError(`修改密码请求失败：${describeNetworkFailure(err)}`, 1);
      throw err;
    }
    currentPassword = newPassword;
    try {
      loginResult = await client.login(username, currentPassword);
    } catch (err) {
      if (err instanceof SetupHttpError) {
        throw new SetupError(`改密后重新登录失败（${formatHttpError(err)}）`, 1);
      }
      if (err instanceof SetupNetworkError) throw new SetupError(`改密后重新登录失败：${describeNetworkFailure(err)}`, 1);
      throw err;
    }
    if (loginResult.passwordChangeRequired) {
      throw new SetupError('改密后重新登录仍要求修改密码；请检查中心账户状态', 1);
    }
  }

  if (!loginResult.user.enabled) throw new SetupError('登录失败：账户已停用', 1);
  return {
    user: loginResult.user,
    sessionCookie: loginResult.sessionCookie,
    actingAuth: { kind: 'session', cookie: loginResult.sessionCookie },
  };
}

async function verifyConnectorOwner(
  client: SetupCenterClient,
  auth: SetupAuth,
  connectorId: string,
  user: CenterUser,
): Promise<CenterConnector> {
  let connector: CenterConnector;
  try {
    connector = await client.connectorDetail(auth, connectorId);
  } catch (err) {
    if (err instanceof SetupHttpError) {
      if (err.status === 404 || err.code === 'resource.not_found') {
        throw new SetupError(
          `无法复用连接器 ${connectorId}：连接器不存在，或当前账户不是其所有者（非所有者不可见）。` +
            '请使用连接器所属数据源账户运行 setup；管理员也不能借此接管他人连接器或获取其凭据。',
          1,
        );
      }
      if (err.code === 'auth.password_change_required') {
        throw new SetupError(
          '当前账户必须先修改密码，无法校验连接器所有权；请先改密（或不带 --pat 交互运行 setup 完成改密）后重试。',
          1,
        );
      }
      if (err.code === 'auth.account_disabled') throw new SetupError('当前账户已停用，无法复用连接器', 1);
      if (err.status === 401) throw new SetupError(`认证失败（${formatHttpError(err)}）；请检查 PAT / 登录状态`, 1);
      throw new SetupError(`查询连接器所有权失败（${formatHttpError(err)}）`, 1);
    }
    if (err instanceof SetupNetworkError) throw new SetupError(`查询连接器所有权失败：${describeNetworkFailure(err)}`, 1);
    throw err;
  }
  if (connector.owner.user_id !== user.user_id) {
    if (user.is_admin) {
      throw new SetupError(
        `连接器 ${connectorId} 属于账户「${connector.owner.display_name}」，不属于当前管理员账户。` +
          '管理员不能通过 setup 复用或接管他人连接器，也不能获取其凭据明文；请改用连接器所有者的数据源账户运行 setup。',
        1,
      );
    }
    throw new SetupError(
      `连接器 ${connectorId} 的所有者不是当前登录账户（所有者：「${connector.owner.display_name}」）。` +
        '请改用连接器所有者的数据源账户运行 setup；管理员也不能绕过所有权绑定。',
      1,
    );
  }
  return connector;
}

// ---------------------------------------------------------------------------
// Artifact commit and summary
// ---------------------------------------------------------------------------

interface Artifact {
  path: string;
  content: string;
  label: string;
}

// Agent SKILLs are delivered in a separate package; setup never installs them. Upgrades drop the
// legacy <install-dir>/skills directory that earlier versions copied next to the config.
function removeLegacySkills(layout: SetupLayout): void {
  rmSync(join(layout.installDir, 'skills'), { recursive: true, force: true });
}

function commitArtifacts(artifacts: Artifact[], storageDir: string): void {
  try {
    mkdirSync(storageDir, { recursive: true, mode: 0o700 });
  } catch (err) {
    const code = err && typeof err === 'object' ? (err as { code?: unknown }).code : undefined;
    throw new SetupError(`无法创建存储目录 ${storageDir}${typeof code === 'string' ? `（${code}）` : ''}；未写入配置`, 2);
  }
  const tempPaths: Array<string | undefined> = [];
  try {
    for (const artifact of artifacts) {
      const dir = dirname(artifact.path);
      mkdirSync(dir, { recursive: true, mode: 0o700 });
      const tempPath = `${artifact.path}.tmp-${process.pid}-${randomBytes(4).toString('hex')}`;
      writeFileSync(tempPath, artifact.content, { mode: 0o600 });
      chmodSync(tempPath, 0o600);
      tempPaths.push(tempPath);
    }
    for (let index = 0; index < artifacts.length; index += 1) {
      const tempPath = tempPaths[index];
      if (tempPath === undefined) continue;
      renameSync(tempPath, artifacts[index].path);
      tempPaths[index] = undefined;
    }
  } catch (err) {
    for (const tempPath of tempPaths) {
      if (tempPath === undefined) continue;
      try {
        unlinkSync(tempPath);
      } catch {
        /* best effort cleanup */
      }
    }
    const code = err && typeof err === 'object' ? (err as { code?: unknown }).code : undefined;
    throw new SetupError(
      `写入配置/秘密文件失败${typeof code === 'string' ? `（${code}）` : ''}；若中心侧已创建 PAT 或连接器，请撤销 PAT 或重置连接器凭据后重试`,
      2,
    );
  }
}

export interface SystemTrustSummary {
  state: 'already_trusted' | 'installed' | 'skipped' | 'not_installed';
  message: string;
  manual?: string;
}

function buildSummary(options: {
  centerUrl: string;
  layout: SetupLayout;
  storageDir: string;
  trusted: TrustedCa;
  connectorId: string;
  connectorCreated: boolean;
  username: string;
  publicFetchOrigin: string;
  externalIp: string;
  connectorDomain: string;
  hostsHint: string;
  tlsInfo: ValidatedCertificate;
  tlsMode: 'issue' | 'existing';
  mcpPort: number;
  systemTrust?: SystemTrustSummary;
}): string {
  const lines: string[] = [];
  lines.push('Setup 完成。');
  lines.push(`  中心:        ${options.centerUrl}`);
  lines.push(`  配置:        ${options.layout.configPath} (0600)`);
  lines.push(`  PAT 文件:    ${options.layout.patOutputFile} (0600) — 使用 --pat-file 或 FEEDSTOCK_PAT_FILE 传给 ingest`);
  if (options.trusted.writeFile) {
    lines.push(`  CA 文件:     ${options.layout.caOutputFile} (0600) — SHA-256 ${options.trusted.fingerprint}`);
  } else {
    lines.push(`  CA 信任:     系统信任库（未写入 ca_cert_file）— SHA-256 ${options.trusted.fingerprint}`);
  }
  lines.push(
    `  TLS 证书:    ${options.layout.tlsCertOutputFile} (0600) — ${options.tlsMode === 'existing' ? '已有证书' : '自动签发'}；SAN: ${options.tlsInfo.sans.join(', ')}；有效期至 ${options.tlsInfo.notAfter}`,
  );
  lines.push(`  TLS 私钥:    ${options.layout.tlsKeyOutputFile} (0600)`);
  lines.push(`  存储目录:    ${options.storageDir}`);
  lines.push(`  MCP 地址:    ${mcpEndpointUrl(options.mcpPort)}（仅本机 HTTP 回环；无需 CA）`);
  lines.push(`  对外取数:    ${fetchUrlFromOrigin(options.publicFetchOrigin)}`);
  lines.push(`  对外 IP:     ${options.externalIp}`);
  lines.push(`  自动域名:    ${options.connectorDomain}（可选；需要在客户端添加 hosts 解析）`);
  lines.push(`  hosts 提示:  ${options.hostsHint}`);
  lines.push(`  连接器:      ${options.connectorId}（${options.connectorCreated ? '新建' : '复用'}）；账户 <${options.username}>`);
  if (options.trusted.source === 'system') {
    lines.push('  系统信任:    使用系统信任库作为 CA 来源（无需再安装）');
  } else if (options.systemTrust !== undefined) {
    const label =
      options.systemTrust.state === 'already_trusted'
        ? '已信任'
        : options.systemTrust.state === 'installed'
          ? '已安装'
          : options.systemTrust.state === 'skipped'
            ? '已跳过'
            : '未安装';
    lines.push(`  系统信任:    ${label} — ${options.systemTrust.message}`);
    if (
      (options.systemTrust.state === 'not_installed' || options.systemTrust.state === 'skipped') &&
      options.systemTrust.manual !== undefined
    ) {
      lines.push(`              手工命令: ${options.systemTrust.manual}`);
    }
  } else {
    lines.push('  系统信任:    未安装（未执行系统信任检查或安装）');
  }
  lines.push('');
  lines.push('下一步：');
  lines.push('  启动连接器服务（setup 不会自动启动）：');
  lines.push(`    feedstock-connector serve --config "${options.layout.configPath}"`);
  lines.push(`    # 或: node dist/server.js --config "${options.layout.configPath}"`);
  lines.push('  本机接入（PAT 从文件读取，不进入命令行参数或日志）：');
  lines.push(
    `    feedstock-connector ingest --config "${options.layout.configPath}" --request <request.json> --pat-file "${options.layout.patOutputFile}"`,
  );
  lines.push('  本地 MCP 客户端配置（HTTP 回环，无需 CA）：');
  lines.push('    feedstock-connector mcp config --client');
  lines.push('  如需浏览器/HTTPS 客户端信任部署 CA（MCP 不需要）：');
  lines.push('    feedstock-connector ca trust');
  return lines.join('\n') + '\n';
}

function buildSystemTrustEnv(io: SetupIo): SystemTrustEnv {
  return {
    platform: io.platform,
    elevated: io.isElevated(),
    rootPrefix: io.env.CONNECTOR_CA_TRUST_ROOT ?? '',
    pathExists: (path) => existsSync(path),
    readFile: (path) => readFileSync(path),
    run: (command, args, options) => io.runCommand(command, args, options),
  };
}

// ---------------------------------------------------------------------------
// Main flow
// ---------------------------------------------------------------------------

async function executeSetup(args: SetupArgs, io: SetupIo): Promise<void> {
  const canPrompt = !args.nonInteractive && io.stdinIsTty;
  const installDirInput =
    args.installDir ??
    (canPrompt && args.configPath === undefined
      ? await promptWithDefault(io, canPrompt, '安装目录（install-dir）', process.cwd())
      : undefined);
  const layout = resolveSetupLayout({
    ...(installDirInput !== undefined ? { installDir: installDirInput } : {}),
    ...(args.configPath !== undefined ? { configPath: args.configPath } : {}),
    ...(args.secretsDir !== undefined ? { secretsDir: args.secretsDir } : {}),
    ...(args.storageDir !== undefined ? { storageDir: args.storageDir } : {}),
    ...(args.patOutputFile !== undefined ? { patOutputFile: args.patOutputFile } : {}),
  });
  const existing = readExistingSetupConfig(layout);

  // --- center URL
  const centerInput =
    args.centerUrl ??
    envValue(io, 'FEEDSTOCK_CENTER_URL') ??
    (await promptCenterUrl(io, canPrompt, existing.defaults.centerUrl ?? DEFAULT_CENTER_URL));
  const centerUrl = normalizeCenterUrl(centerInput);
  const centerHost = new URL(centerUrl).hostname;
  if (centerHost !== 'localhost' && centerHost !== '127.0.0.1' && centerHost !== '::1' && isIP(centerHost) === 0) {
    io.stdout(
      `中心域名 ${centerHost} 需要客户端能够解析；如使用 hosts 映射，请添加一条中心 IP 到该域名的解析。${hostsFileHint(io.platform)}\n`,
    );
  }

  // --- listen / fetch / storage configuration and SAN derivation
  const listenHost = normalizeListenHost(
    args.listenHost ??
      (await promptWithDefault(io, canPrompt, '监听地址（listen_host）', existing.defaults.listenHost ?? DEFAULT_LISTEN_HOST)),
  );
  const defaultListenPort = defaultListenPortFor(io.platform);
  let listenPort: number;
  if (args.listenPort !== undefined) {
    listenPort = args.listenPort;
  } else if (canPrompt) {
    const answer = await promptWithDefault(
      io,
      canPrompt,
      '监听端口（listen_port）',
      String(existing.defaults.listenPort ?? defaultListenPort),
    );
    listenPort = parseIntOption(answer, '监听端口', 1, 65535);
  } else {
    listenPort = existing.defaults.listenPort ?? defaultListenPort;
  }

  // --- local MCP HTTP loopback port: --mcp-port > CONNECTOR_MCP_PORT > existing/default
  const envMcpPort = envValue(io, 'CONNECTOR_MCP_PORT');
  const derivedMcpPort = deriveMcpListenPort(listenPort);
  const savedMcpPort =
    existing.defaults.mcpListenPort !== undefined && existing.defaults.mcpListenPort !== listenPort
      ? existing.defaults.mcpListenPort
      : undefined;
  let mcpPort: number | undefined;
  if (args.mcpPort !== undefined) {
    if (args.mcpPort === listenPort) {
      throw new SetupError(`MCP 端口不能与连接器监听端口相同（${listenPort}）：请使用 --mcp-port 指定其他端口`, 2);
    }
    mcpPort = args.mcpPort;
  } else if (envMcpPort !== undefined) {
    let parsed: number;
    try {
      parsed = parseIntOption(envMcpPort, 'CONNECTOR_MCP_PORT', 1, 65535);
    } catch (err) {
      if (err instanceof ArgError) throw new SetupError(err.message, 2);
      throw err;
    }
    if (parsed === listenPort) {
      throw new SetupError(`CONNECTOR_MCP_PORT 不能与连接器监听端口相同（${listenPort}）：请指定其他端口`, 2);
    }
    mcpPort = parsed;
  } else if (canPrompt) {
    const fallbackDefault = savedMcpPort ?? derivedMcpPort;
    for (let attempt = 0; attempt < 5 && mcpPort === undefined; attempt += 1) {
      let answer: string;
      if (fallbackDefault !== undefined) {
        answer = await promptWithDefault(
          io,
          canPrompt,
          'MCP HTTP 回环端口（mcp_listen_port，仅绑定 127.0.0.1）',
          String(fallbackDefault),
        );
      } else {
        answer = (
          await io.prompt(
            'MCP HTTP 回环端口（mcp_listen_port，仅绑定 127.0.0.1；listen_port + 1 超出范围，请显式指定）: ',
          )
        ).trim();
      }
      let candidate: number;
      try {
        candidate = parseIntOption(answer, 'MCP 端口', 1, 65535);
      } catch (err) {
        if (err instanceof ArgError) {
          io.stdout(`${err.message}，请重试。\n`);
          continue;
        }
        throw err;
      }
      if (candidate === listenPort) {
        io.stdout(`MCP 端口不能与连接器监听端口相同（${listenPort}），请重试。\n`);
        continue;
      }
      try {
        await assertPortAvailable(MCP_LOOPBACK_HOST, candidate, {
          label: 'MCP HTTP 回环端口',
          flag: '--mcp-port',
        });
      } catch (err) {
        if (err instanceof SetupError) {
          io.stdout(`${err.message}\n`);
          continue;
        }
        throw err;
      }
      mcpPort = candidate;
    }
    if (mcpPort === undefined) {
      throw new SetupError('未提供可用的 MCP 端口：请使用 --mcp-port 或 CONNECTOR_MCP_PORT 指定 1..65535 的可用端口', 2);
    }
  } else if (savedMcpPort !== undefined) {
    mcpPort = savedMcpPort;
  } else if (derivedMcpPort !== undefined) {
    mcpPort = derivedMcpPort;
  } else {
    throw new SetupError(
      `无法推导 MCP 端口：listen_port=${listenPort} 时 listen_port + 1 超出 1..65535；请使用 --mcp-port 或 CONNECTOR_MCP_PORT 指定`,
      2,
    );
  }

  const externalIpInput =
    args.externalIp ??
    (await promptWithDefault(
      io,
      canPrompt,
      '连接器对外固定 IP（external_ip）',
      existing.defaults.externalIp ?? DEFAULT_EXTERNAL_IP,
    ));
  const externalIp = normalizeExternalIp(externalIpInput);

  const publicFetchInput =
    args.publicFetchOrigin ??
    (await promptWithDefault(
      io,
      canPrompt,
      '对外取数地址（仅 https://主机:端口，/v1/files/content 自动补全）',
      existing.defaults.publicFetchOrigin ?? defaultPublicFetchOrigin(externalIp, listenPort),
    ));
  const publicFetchOrigin = normalizePublicFetchOrigin(publicFetchInput);

  let extraSans: string[];
  if (args.extraSans !== undefined) {
    extraSans = normalizeExtraSans(args.extraSans);
  } else if (canPrompt) {
    const answer = await promptWithDefault(
      io,
      canPrompt,
      '额外 SAN（可选，逗号分隔 dns:<主机> 或 ip:<IP>）',
      existing.defaults.extraSans?.join(',') ?? '',
    );
    extraSans = normalizeExtraSans([answer]);
  } else {
    extraSans = existing.defaults.extraSans ?? [];
  }

  const localApiInput =
    args.localApiUrl ??
    (await promptWithDefault(
      io,
      canPrompt,
      '本机 API 地址（local_api_url）',
      existing.defaults.localApiUrl ?? defaultLocalApiUrl(listenHost, listenPort),
    ));
  const localApiUrl = normalizeLocalApiUrl(localApiInput);

  // Validate explicit allowed origins early as well; defaults are derived from the center certificate
  // only after the CA trust step.
  if (args.allowedOrigins !== undefined) parseAllowedOrigins(args.allowedOrigins);

  // Validate endpoint/SAN scope before contacting the center. The connector ID (and therefore its
  // automatic domain) is only known after connector creation, so accept the automatic-domain shape
  // here; the exact SAN set is validated again once the connector ID is known.
  try {
    const publicHost = normalizeHost(new URL(publicFetchOrigin).hostname);
    const earlyDomain =
      publicHost !== undefined && publicHost.kind === 'dns' && isConnectorDomainCandidate(publicHost.value)
        ? publicHost.value
        : `00000000.${CONNECTOR_DOMAIN_SUFFIX}`;
    deriveSubjectAltNames({ publicFetchOrigin, connectorDomain: earlyDomain, externalIp, listenHost, localApiUrl, extraSans });
  } catch (err) {
    if (err instanceof TlsValidationError) throw new SetupError(err.message, 2);
    throw err;
  }

  const storageInput =
    args.storageDir ?? (await promptWithDefault(io, canPrompt, '存储目录（storage_dir）', existing.defaults.storageDir ?? layout.storageDir));
  const storageDir = resolveCwd(io, storageInput);

  const softwareVersionInput =
    args.softwareVersion ??
    (await promptWithDefault(io, canPrompt, '软件版本（software_version）', existing.defaults.softwareVersion ?? RELEASE_VERSION));
  const softwareVersion = validateSoftwareVersion(softwareVersionInput);

  let heartbeatIntervalMs: number;
  if (args.heartbeatIntervalMs !== undefined) {
    heartbeatIntervalMs = args.heartbeatIntervalMs;
  } else if (canPrompt) {
    const answer = await promptWithDefault(
      io,
      canPrompt,
      '心跳间隔毫秒（heartbeat_interval_ms）',
      String(existing.defaults.heartbeatIntervalMs ?? DEFAULT_HEARTBEAT_MS),
    );
    heartbeatIntervalMs = parseIntOption(answer, '心跳间隔', 1, MAX_HEARTBEAT_MS);
  } else {
    heartbeatIntervalMs = existing.defaults.heartbeatIntervalMs ?? DEFAULT_HEARTBEAT_MS;
  }

  // --- preflight local paths and ports before contacting the center or creating side effects
  preflightLocalTargets(layout, storageDir, false);
  await assertPortAvailable(listenHost, listenPort);
  await assertPortAvailable(MCP_LOOPBACK_HOST, mcpPort, { label: 'MCP HTTP 回环端口', flag: '--mcp-port' });

  // --- CA trust (download fingerprint check, existing file, or system trust) + center TLS check
  const trusted = await acquireTrustedCa(io, canPrompt, args, centerUrl, existing.defaults.caCertFile);
  if (trusted.writeFile) assertFileTargetUsable(layout.caOutputFile, 'CA 文件');
  assertDistinctArtifactPaths(layout, trusted.writeFile);

  // --- browser origins: derive all center origins from its TLS certificate SANs.
  const certOrigins = centerOriginsFromSubjectAltName(centerUrl, trusted.centerSubjectAltName);
  const defaultOrigins = [...new Set([...(existing.defaults.allowedOrigins ?? []), ...certOrigins])];
  let allowedOrigins: string[];
  if (args.allowedOrigins !== undefined) {
    allowedOrigins = parseAllowedOrigins(args.allowedOrigins);
  } else if (canPrompt) {
    const answer = await promptWithDefault(
      io,
      canPrompt,
      '允许的浏览器来源（allowed_origins，逗号分隔；默认来自中心证书 SAN）',
      defaultOrigins.join(','),
    );
    allowedOrigins = parseAllowedOrigins([answer]);
  } else {
    allowedOrigins = defaultOrigins;
  }

  // --- system trust decision: inspect first; prompt only when untrusted and interactive.
  // A trust failure never aborts setup; the summary reports the real outcome and manual command.
  let systemTrustDecision: 'already' | 'install' | 'declined' | 'skip' | undefined;
  let systemTrustInspection: SystemTrustInspection | undefined;
  let systemTrustSkipManual: string | undefined;
  if (trusted.writeFile) {
    if (args.installSystemCa === 'no') {
      // 真正跳过系统信任检查：不调用 inspectSystemTrust（不读系统 bundle、不查询 Windows 证书存储），
      // 仅解析目标以给出手工命令；摘要明确输出“已跳过/未检查”，不得误报已信任。
      systemTrustDecision = 'skip';
      const target = detectSystemTrustTarget(buildSystemTrustEnv(io), layout.caOutputFile);
      systemTrustSkipManual = target.manual;
    } else {
      const trustEnv = buildSystemTrustEnv(io);
      systemTrustInspection = inspectSystemTrust({ caFile: layout.caOutputFile, caPem: trusted.caPem }, trustEnv);
      if (systemTrustInspection.status === 'trusted') {
        io.stdout(`系统信任: 部署 CA 已受系统信任（${systemTrustInspection.store}），无需安装。\n`);
        systemTrustDecision = 'already';
      } else if (args.installSystemCa === 'yes') {
        systemTrustDecision = 'install';
      } else if (canPrompt) {
        const answer = (
          await io.prompt('系统信任：未检测到部署 CA 已受信任。是否尝试把部署 CA 安装到系统信任库？（默认是；可能需要 root/管理员权限）[Y/n]: ')
        )
          .trim()
          .toLowerCase();
        systemTrustDecision = answer === '' || answer === 'y' || answer === 'yes' || answer === '是' ? 'install' : 'declined';
      } else {
        systemTrustDecision = 'install';
      }
    }
  }

  // --- TLS source decision and validation of caller-provided certificate/key
  let tlsMode: 'issue' | 'existing';
  let tlsCertPath = args.tlsCertFile;
  let tlsKeyPath = args.tlsKeyFile;
  const existingTlsReady = existing.defaults.tlsCertFile !== undefined && existing.defaults.tlsKeyFile !== undefined;
  if (args.tlsCertFile !== undefined || args.tlsKeyFile !== undefined) {
    tlsMode = 'existing';
  } else if (canPrompt) {
    if (existingTlsReady) {
      const choice = await promptChoice(
        io,
        canPrompt,
        'TLS 证书来源',
        [
          { value: 'reuse', label: '复用安装目录中的已有证书（默认）' },
          { value: 'issue', label: '自动向部署 CA 申请/续期证书' },
          { value: 'existing', label: '使用其他已有证书和私钥' },
        ],
        0,
      );
      if (choice === 'reuse') {
        tlsMode = 'existing';
        tlsCertPath = existing.defaults.tlsCertFile;
        tlsKeyPath = existing.defaults.tlsKeyFile;
      } else {
        tlsMode = choice === 'issue' ? 'issue' : 'existing';
      }
    } else {
      const choice = await promptChoice(
        io,
        canPrompt,
        'TLS 证书来源',
        [
          { value: 'issue', label: '自动向部署 CA 申请证书（默认）' },
          { value: 'existing', label: '使用已有证书和私钥（组织 CA 预签或手动签发）' },
        ],
        0,
      );
      tlsMode = choice === 'existing' ? 'existing' : 'issue';
    }
  } else {
    tlsMode = 'issue';
  }

  let existingCertPem: string | undefined;
  let existingKeyPem: string | undefined;
  let existingTlsInfo: ValidatedCertificate | undefined;
  if (tlsMode === 'existing') {
    let certPath = tlsCertPath;
    let keyPath = tlsKeyPath;
    if (certPath === undefined || keyPath === undefined) {
      if (!canPrompt) {
        throw new SetupError('使用已有 TLS 证书时必须同时提供 --tls-cert-file 与 --tls-key-file', 2);
      }
      certPath ??= await promptRequired(io, canPrompt, 'TLS 证书文件路径: ', '需要 TLS 证书文件路径');
      keyPath ??= await promptRequired(io, canPrompt, 'TLS 私钥文件路径: ', '需要 TLS 私钥文件路径');
    }
    existingCertPem = readUtf8File(io, certPath, 'TLS 证书文件');
    existingKeyPem = readUtf8File(io, keyPath, 'TLS 私钥文件');
  }

  // --- connector identity decision (create vs reuse)
  let connectorId: string | undefined = args.connectorId;
  let connectorCredential: string | undefined;
  let connectorCreated = false;
  if (args.connectorCredential !== undefined) {
    connectorCredential = validateCredentialValue(args.connectorCredential);
  } else if (args.connectorCredentialFile !== undefined) {
    connectorCredential = readCredentialFile(io, args.connectorCredentialFile);
  }
  if (connectorId !== undefined && connectorId.trim().length > 0) {
    connectorId = validateConnectorId(connectorId);
    if (connectorCredential === undefined) {
      if (canPrompt) {
        connectorCredential = validateCredentialValue(
          await promptSecretRequired(io, canPrompt, '连接器凭据（fsc_...，不回显）: ', '复用已有连接器需要连接器凭据'),
        );
      } else {
        throw new SetupError(
          '复用已有连接器需要同时提供 --connector-id 与 --connector-credential（或 --connector-credential-file）',
          2,
        );
      }
    }
  } else if (connectorCredential !== undefined) {
    if (canPrompt) {
      connectorId = validateConnectorId(await promptRequired(io, canPrompt, 'connector_id（UUID）: ', '需要 connector_id'));
    } else {
      throw new SetupError('提供连接器凭据时必须同时提供 --connector-id', 2);
    }
  } else if (canPrompt) {
    if (existing.connectorId !== undefined && existing.connectorCredential !== undefined) {
      const choice = await promptChoice(
        io,
        canPrompt,
        '连接器身份',
        [
          { value: 'reuse', label: '复用安装目录中的已有连接器（connector_id + 凭据，默认）' },
          { value: 'create', label: '新建连接器（生成新的连接器身份与凭据）' },
        ],
        0,
      );
      if (choice === 'reuse') {
        connectorId = existing.connectorId;
        connectorCredential = existing.connectorCredential;
        io.stdout(`复用安装目录中的连接器: ${connectorId}\n`);
      }
    } else {
      const choice = await promptChoice(
        io,
        canPrompt,
        '连接器身份',
        [
          { value: 'create', label: '新建连接器（默认）' },
          { value: 'reuse', label: '复用已有连接器（connector_id + 凭据）' },
        ],
        0,
      );
      if (choice === 'reuse') {
        connectorId = validateConnectorId(await promptRequired(io, canPrompt, 'connector_id（UUID）: ', '需要 connector_id'));
        if (connectorCredential === undefined) {
          connectorCredential = validateCredentialValue(
            await promptSecretRequired(io, canPrompt, '连接器凭据（fsc_...，不回显）: ', '需要连接器凭据'),
          );
        }
      }
    }
  } else if (existing.connectorId !== undefined && existing.connectorCredential !== undefined) {
    connectorId = existing.connectorId;
    connectorCredential = existing.connectorCredential;
  }
  const reuseConnector = connectorId !== undefined;

  // --- PAT source decision
  let patToken: string | undefined;
  let interactivePatSource: 'login' | 'file' | 'paste' = existing.patFileExists ? 'file' : 'login';
  const loginRequested = (args.username ?? envValue(io, 'FEEDSTOCK_USERNAME')) !== undefined;
  if (args.pat !== undefined) {
    patToken = validatePatValue(args.pat, 'PAT');
  } else if (args.patFile !== undefined) {
    patToken = readPatFile(io, args.patFile);
  } else if (envValue(io, 'FEEDSTOCK_PAT') !== undefined) {
    patToken = validatePatValue(envValue(io, 'FEEDSTOCK_PAT')!, 'PAT');
  } else if (envValue(io, 'FEEDSTOCK_PAT_FILE') !== undefined) {
    patToken = readPatFile(io, envValue(io, 'FEEDSTOCK_PAT_FILE')!);
  } else if (canPrompt) {
    interactivePatSource = (await promptChoice(
      io,
      canPrompt,
      'PAT 来源',
      existing.patFileExists
        ? [
            { value: 'file', label: '复用安装目录中的 PAT 文件（默认）' },
            { value: 'login', label: '登录后创建新 PAT' },
            { value: 'paste', label: '直接粘贴已有 PAT' },
          ]
        : [
            { value: 'login', label: '登录后创建新 PAT（默认）' },
            { value: 'file', label: '从文件读取已有 PAT' },
            { value: 'paste', label: '直接粘贴已有 PAT' },
          ],
      0,
    )) as 'login' | 'file' | 'paste';
    if (interactivePatSource === 'file') {
      if (existing.patFileExists) {
        patToken = readPatFile(io, layout.patOutputFile);
      } else {
        const filePath = await promptRequired(io, canPrompt, 'PAT 文件路径: ', '需要 PAT 文件路径');
        patToken = readPatFile(io, filePath);
      }
    } else if (interactivePatSource === 'paste') {
      patToken = validatePatValue(await promptSecretRequired(io, canPrompt, '粘贴 PAT（不回显）: ', '需要 PAT'), 'PAT');
    }
  } else if (existing.patFileExists && !loginRequested) {
    patToken = readPatFile(io, layout.patOutputFile);
  }

  let username = args.username ?? envValue(io, 'FEEDSTOCK_USERNAME');
  const needsLogin = patToken === undefined;
  let password: string | undefined;
  if (needsLogin) {
    if (!canPrompt && username === undefined) {
      throw new SetupError(
        '缺少用户凭据：请提供 --pat / --pat-file（或 FEEDSTOCK_PAT / FEEDSTOCK_PAT_FILE），' +
          '或提供 --username 与 --password-file/--password-stdin 以登录创建 PAT',
        2,
      );
    }
    if (username === undefined || username.trim().length === 0) {
      username = await promptRequired(io, canPrompt, '中心用户名（连接器所属数据源账户）: ', '需要登录时请提供 --username');
    }
    username = username.trim();
    if (args.passwordStdin) {
      password = stripTrailingNewlines(io.readStdin().toString('utf8'));
      if (password.length === 0) throw new SetupError('stdin 中的密码为空', 2);
      if (/[\r\n\u0000]/.test(password)) throw new SetupError('stdin 中只能包含单行密码', 2);
    } else if (args.passwordFile !== undefined) {
      password = readSecretFromFile(io, args.passwordFile, '密码文件');
    } else if (canPrompt) {
      password = await promptSecretRaw(io, canPrompt, '密码（不回显）: ', '非交互模式需要登录密码：请提供 --password-file 或 --password-stdin');
    } else {
      throw new SetupError('非交互模式需要登录密码：请提供 --password-file <path> 或 --password-stdin', 2);
    }
  }

  const client = new SetupCenterClient(centerUrl, trusted.tlsCa);
  let actingUser: CenterUser;
  let actingAuth: SetupAuth;
  let patCreatedName: string | undefined;
  let ownerVerified = false;

  if (patToken !== undefined) {
    io.stdout('使用已有 PAT：请确认该 PAT 属于连接器所属数据源账户（setup 会校验连接器所有者与 PAT 账户一致）。\n');
    try {
      actingUser = await client.me({ kind: 'bearer', token: patToken });
    } catch (err) {
      if (err instanceof SetupHttpError) {
        if (err.status === 401 || err.code === 'auth.token_invalid' || err.code === 'auth.token_expired') {
          throw new SetupError('已有 PAT 无效或已过期（401）；请提供有效 PAT 或改用用户名/密码登录创建新 PAT', 1);
        }
        if (err.code === 'auth.account_disabled') throw new SetupError('PAT 所属账户已停用', 1);
        if (err.code === 'auth.password_change_required') {
          throw new SetupError('PAT 所属账户必须先修改密码；请先登录中心修改密码，或不带 --pat 交互运行 setup 完成改密', 1);
        }
        throw new SetupError(`校验 PAT 失败（${formatHttpError(err)}）`, 1);
      }
      if (err instanceof SetupNetworkError) throw new SetupError(`校验 PAT 失败：${describeNetworkFailure(err)}`, 1);
      throw err;
    }
    actingAuth = { kind: 'bearer', token: patToken };
  } else {
    io.stdout('提示：请使用连接器所属数据源账户登录中心（连接器与 PAT 都归属该账户）；不要使用管理员账号或共享服务账号。setup 不会保存密码。\n');
    const loginContext = await loginWithPassword(
      io,
      canPrompt,
      client,
      username as string,
      password as string,
      args.newPasswordFile,
    );
    actingUser = loginContext.user;
    const sessionAuth: SetupAuth = { kind: 'session', cookie: loginContext.sessionCookie };
    if (reuseConnector && connectorId !== undefined) {
      // Verify ownership before creating any persistent resource (PAT).
      await verifyConnectorOwner(client, sessionAuth, connectorId, actingUser);
      ownerVerified = true;
    }
    const patName = validatePatName(args.patName ?? defaultPatName());
    let createdPat;
    try {
      createdPat = await client.createPat(sessionAuth, patName);
    } catch (err) {
      if (err instanceof SetupHttpError) {
        if (err.code === 'auth.password_change_required') {
          throw new SetupError('当前账户必须先修改密码才能创建 PAT；请重新运行 setup 完成改密', 1);
        }
        if (err.status === 401) throw new SetupError(`创建 PAT 失败：认证已失效（${formatHttpError(err)}）；请重试`, 1);
        throw new SetupError(`创建 PAT 失败（${formatHttpError(err)}）；未创建连接器，未写入配置`, 1);
      }
      if (err instanceof SetupNetworkError) throw new SetupError(`创建 PAT 失败：${describeNetworkFailure(err)}`, 1);
      throw err;
    }
    patToken = createdPat.token;
    patCreatedName = createdPat.name;
    actingAuth = { kind: 'bearer', token: patToken };
    io.stdout(`已创建命名 PAT「${createdPat.name}」（有效期至 ${createdPat.expires_at}）；PAT 将写入 ${layout.patOutputFile}（不显示 token）。\n`);
  }

  if (actingUser.is_admin) {
    io.stdout(
      '提示：当前账户是系统管理员。setup 不会转移连接器所有权或获取他人凭据；请确认你使用的是连接器所属数据源账户，而不是用管理员账号代替数据所有者。\n',
    );
  }

  // --- connector identity: reuse requires owner == acting user, even for administrators
  if (reuseConnector && connectorId !== undefined) {
    if (connectorCredential === undefined) throw new SetupError('缺少连接器凭据', 2);
    if (!ownerVerified) await verifyConnectorOwner(client, actingAuth, connectorId, actingUser);
    io.stdout(`复用连接器 ${connectorId}（所有者与当前账户一致）。\n`);
  } else {
    let created;
    try {
      created = await client.createConnector(actingAuth);
    } catch (err) {
      if (err instanceof SetupHttpError) {
        const patNote =
          patCreatedName !== undefined
            ? `（已创建的 PAT「${patCreatedName}」可能未保存；可在中心撤销后重试）`
            : '';
        if (err.code === 'auth.password_change_required') {
          throw new SetupError(`创建连接器失败：当前账户必须先修改密码${patNote}`, 1);
        }
        throw new SetupError(`创建连接器失败（${formatHttpError(err)}）${patNote}`, 1);
      }
      if (err instanceof SetupNetworkError) {
        const patNote =
          patCreatedName !== undefined
            ? `（已创建的 PAT「${patCreatedName}」可能未保存；可在中心撤销后重试）`
            : '';
        throw new SetupError(`创建连接器失败：${describeNetworkFailure(err)}${patNote}`, 1);
      }
      throw err;
    }
    connectorId = created.connector.connector_id;
    if (!UUID_PATTERN.test(connectorId)) throw new SetupError('中心返回的 connector_id 不是 UUID', 1);
    connectorCredential = validateCredentialValue(created.credential);
    connectorCreated = true;
    io.stdout(`已创建连接器 ${connectorId}；凭据已写入 connector.json（不显示凭据）。\n`);
  }
  if (connectorCredential === undefined) throw new SetupError('缺少连接器凭据', 2);
  if (patToken === undefined) throw new SetupError('缺少 PAT', 2);
  if (connectorId === undefined) throw new SetupError('缺少连接器身份', 2);

  // --- Certificate SAN set (the connector ID is now known, so its automatic domain is stable).
  const connectorDomain = connectorDomainFor(connectorId);
  let sans: string[];
  try {
    sans = deriveSubjectAltNames({
      publicFetchOrigin,
      connectorDomain,
      externalIp,
      listenHost,
      localApiUrl,
      extraSans,
    });
  } catch (err) {
    if (err instanceof TlsValidationError) throw new SetupError(err.message, 2);
    throw err;
  }
  io.stdout(`证书 SAN（自动派生，无需填写）：${sans.join(', ')}\n`);

  if (tlsMode === 'existing') {
    if (existingCertPem === undefined || existingKeyPem === undefined) {
      throw new SetupError('已有 TLS 证书未完成读取', 2);
    }
    try {
      existingTlsInfo = validateExistingCertificate({
        certificatePem: existingCertPem,
        privateKeyPem: existingKeyPem,
        caPem: trusted.caPem,
        requiredSans: sans,
      });
    } catch (err) {
      if (err instanceof TlsValidationError) {
        throw new SetupError(`已有 TLS 证书校验失败：${err.message}；未写入任何配置`, 2);
      }
      throw err;
    }
    io.stdout(`已有 TLS 证书校验通过（SHA-256 ${existingTlsInfo.leafFingerprint}）；SAN: ${existingTlsInfo.sans.join(', ')}\n`);
  }

  // --- TLS material: auto-issue or already validated
  let tlsCertPem: string;
  let tlsKeyPem: string;
  let tlsInfo: ValidatedCertificate;
  if (tlsMode === 'existing') {
    if (existingCertPem === undefined || existingKeyPem === undefined || existingTlsInfo === undefined) {
      throw new SetupError('已有 TLS 证书未完成校验', 2);
    }
    tlsCertPem = existingCertPem.trimEnd() + '\n';
    tlsKeyPem = existingKeyPem.trimEnd() + '\n';
    tlsInfo = existingTlsInfo;
  } else {
    const pair = generateTlsKeyPair();
    let issuedResponse: unknown;
    try {
      issuedResponse = await client.issueCertificate(actingAuth, connectorId, {
        schema_version: '1',
        public_key_pem: pair.publicKeyPem,
        subject_alt_names: sans,
      });
    } catch (err) {
      if (err instanceof SetupHttpError) {
        throw new SetupError(certificateIssueErrorMessage(err, connectorId, sans), 1);
      }
      if (err instanceof SetupNetworkError) {
        throw new SetupError(`证书签发请求失败：${describeNetworkFailure(err)}；未写入证书或配置`, 1);
      }
      if (err instanceof SetupProtocolError) {
        throw new SetupError(`证书签发响应无法解析：${err.message}；未写入证书或配置`, 1);
      }
      throw err;
    }
    try {
      tlsInfo = validateIssuedCertificate({
        response: issuedResponse,
        trustedCaPem: trusted.caPem,
        expectedSans: sans,
        privateKeyPem: pair.privateKeyPem,
      });
    } catch (err) {
      if (err instanceof TlsValidationError) {
        throw new SetupError(`签发的证书校验失败：${err.message}；已中止，未写入证书或配置`, 1);
      }
      throw err;
    }
    tlsCertPem = tlsInfo.certificatePem;
    tlsKeyPem = pair.privateKeyPem;
    io.stdout(`已向部署 CA 申请并校验证书（SHA-256 ${tlsInfo.leafFingerprint}）；有效期至 ${tlsInfo.notAfter}。\n`);
  }

  // --- build and locally validate connector.json before writing
  const rawConfig: Record<string, unknown> = {
    connector_id: connectorId,
    credential: connectorCredential,
    center_url: centerUrl,
    ...(trusted.writeFile ? { ca_cert_file: layout.caOutputFile } : {}),
    listen_host: listenHost,
    listen_port: listenPort,
    mcp_listen_port: mcpPort,
    tls_cert_file: layout.tlsCertOutputFile,
    tls_key_file: layout.tlsKeyOutputFile,
    public_fetch_origin: publicFetchOrigin,
    external_ip: externalIp,
    extra_sans: extraSans,
    local_api_url: localApiUrl,
    storage_dir: storageDir,
    allowed_origins: allowedOrigins,
    software_version: softwareVersion,
    heartbeat_interval_ms: heartbeatIntervalMs,
  };
  try {
    parseConfig(rawConfig, { baseDir: dirname(layout.configPath) });
  } catch (err) {
    if (err instanceof ConfigError) throw new SetupError(`生成的配置未通过本地校验：${err.message}`, 2);
    throw err;
  }

  const artifacts: Artifact[] = [];
  if (trusted.writeFile) {
    artifacts.push({ path: layout.caOutputFile, content: trusted.caPem, label: 'CA 文件' });
  }
  artifacts.push({ path: layout.tlsCertOutputFile, content: tlsCertPem, label: 'TLS 证书' });
  artifacts.push({ path: layout.tlsKeyOutputFile, content: tlsKeyPem, label: 'TLS 私钥' });
  artifacts.push({ path: layout.patOutputFile, content: `${patToken}\n`, label: 'PAT 文件' });
  artifacts.push({
    path: layout.configPath,
    content: `${JSON.stringify(rawConfig, null, 2)}\n`,
    label: '配置文件',
  });
  commitArtifacts(artifacts, storageDir);

  // Re-load the written configuration with the service loader as the final local check.
  try {
    loadConfig(layout.configPath);
  } catch (err) {
    if (err instanceof ConfigError) throw new SetupError(`写入后的配置校验失败：${err.message}`, 2);
    throw err;
  }

  removeLegacySkills(layout);

  // --- system trust installation (best effort, reported honestly; never blocks setup)
  let systemTrustSummary: SystemTrustSummary | undefined;
  if (trusted.writeFile && systemTrustDecision === 'skip') {
    systemTrustSummary = {
      state: 'skipped',
      message:
        '已跳过系统信任检查与安装（--no-install-system-ca）；未检查是否已受信任；可手动导入 CA 或运行 feedstock-connector ca trust',
      ...(systemTrustSkipManual !== undefined && systemTrustSkipManual.length > 0
        ? { manual: systemTrustSkipManual }
        : {}),
    };
  } else if (trusted.writeFile && systemTrustInspection !== undefined) {
    const trustEnv = buildSystemTrustEnv(io);
    if (systemTrustDecision === 'already') {
      systemTrustSummary = {
        state: 'already_trusted',
        message: `部署 CA 已受系统信任（${systemTrustInspection.store}），无需安装`,
      };
    } else if (systemTrustDecision === 'install') {
      const result: SystemTrustResult = installSystemTrust(layout.caOutputFile, trustEnv, {
        allowPassword: canPrompt,
      });
      if (result.installed) {
        systemTrustSummary = {
          state: result.already === true ? 'already_trusted' : 'installed',
          message: result.message,
        };
      } else {
        systemTrustSummary = {
          state: 'not_installed',
          message: result.message,
          ...(result.manual !== undefined ? { manual: result.manual } : {}),
        };
      }
    } else {
      const manual = systemTrustInspection.manual;
      systemTrustSummary = {
        state: 'not_installed',
        message: '未安装（已选择不安装；可手动导入 CA 或运行 feedstock-connector ca trust）',
        ...(manual !== undefined && manual.length > 0 ? { manual } : {}),
      };
    }
  }

  io.stdout(
    buildSummary({
      centerUrl,
      layout: { ...layout, storageDir },
      storageDir,
      trusted,
      connectorId,
      connectorCreated,
      username: actingUser.username,
      publicFetchOrigin,
      externalIp,
      connectorDomain,
      hostsHint: `${hostsFileHint(io.platform)}；示例：${externalIp} ${connectorDomain}`,
      tlsInfo,
      tlsMode,
      mcpPort,
      ...(systemTrustSummary !== undefined ? { systemTrust: systemTrustSummary } : {}),
    }),
  );
}

export async function runSetup(argv: string[], overrides: Partial<SetupIo> = {}): Promise<number> {
  const io: SetupIo = { ...defaultSetupIo(), ...overrides };
  let args: SetupArgs;
  try {
    args = parseSetupArgs(argv);
  } catch (err) {
    if (err instanceof ArgError) {
      io.stderr(`error: ${err.message}\n\n使用 ${'feedstock-connector setup --help'} 查看用法。\n`);
      return 2;
    }
    throw err;
  }
  if (args.help) {
    io.stdout(SETUP_USAGE);
    return 0;
  }
  try {
    await executeSetup(args, io);
    return 0;
  } catch (err) {
    if (err instanceof SetupError) {
      io.stderr(`error: ${err.message}\n`);
      return err.exitCode;
    }
    if (err instanceof SetupHttpError) {
      io.stderr(`error: 中心请求失败（${formatHttpError(err)}）\n`);
      return 1;
    }
    if (err instanceof SetupNetworkError) {
      io.stderr(`error: ${describeNetworkFailure(err)}\n`);
      return 1;
    }
    if (err instanceof SetupProtocolError) {
      io.stderr(`error: 中心响应无效：${err.message}\n`);
      return 1;
    }
    if (err instanceof TlsValidationError) {
      io.stderr(`error: ${err.message}\n`);
      return 1;
    }
    if (err instanceof ConfigError) {
      io.stderr(`error: ${err.message}\n`);
      return 2;
    }
    const message = err instanceof Error && err.message.length > 0 ? err.message : 'setup 失败';
    io.stderr(`error: ${message}\n`);
    return 1;
  }
}

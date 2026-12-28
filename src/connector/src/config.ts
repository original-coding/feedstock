// Connector configuration loading and validation (JSON, `--config <path>`).

import { readFileSync } from 'node:fs';
import { dirname, isAbsolute, resolve } from 'node:path';
import { DEFAULT_EXTERNAL_IP } from './endpoints';
import { normalizeHost } from './setup-tls';
import type { ValidationIssue } from './types';

export const DEFAULT_HEARTBEAT_INTERVAL_MS = 15_000;
export const MAX_CONFIG_URL_LENGTH = 2048;

const UUID_PATTERN = /^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/;
const CREDENTIAL_PATTERN = /^fsc_[A-Za-z0-9_-]+$/;
const MAX_CREDENTIAL_LENGTH = 512;
const MAX_SOFTWARE_VERSION = 128;
const MAX_HEARTBEAT_INTERVAL_MS = 3_600_000;

export interface ConnectorConfig {
  connector_id: string;
  credential: string;
  center_url: string;
  ca_cert_file?: string;
  listen_host: string;
  listen_port: number;
  /** Local MCP HTTP loopback port (always bound on 127.0.0.1); defaults to listen_port + 1. */
  mcp_listen_port: number;
  tls_cert_file: string;
  tls_key_file: string;
  public_fetch_origin: string;
  external_ip: string;
  extra_sans: string[];
  local_api_url: string;
  storage_dir: string;
  allowed_origins: string[];
  software_version: string;
  heartbeat_interval_ms: number;
}

export class ConfigError extends Error {
  readonly issues: ValidationIssue[];

  constructor(issues: ValidationIssue[]) {
    const summary = issues
      .map((issue) => (issue.field ? `${issue.field}: ${issue.message}` : issue.message))
      .join('; ');
    super(`invalid connector configuration: ${summary}`);
    this.name = 'ConfigError';
    this.issues = issues;
  }
}

const ALLOWED_KEYS = new Set([
  'connector_id',
  'credential',
  'center_url',
  'ca_cert_file',
  'listen_host',
  'listen_port',
  'mcp_listen_port',
  'tls_cert_file',
  'tls_key_file',
  'public_fetch_origin',
  'external_ip',
  'extra_sans',
  'local_api_url',
  'storage_dir',
  'allowed_origins',
  'software_version',
  'heartbeat_interval_ms',
]);

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function codePointLength(value: string): number {
  let count = 0;
  for (const _ of value) count += 1;
  return count;
}

function isNonEmptyString(value: unknown): value is string {
  return typeof value === 'string' && value.length > 0;
}

function checkHttpsUrl(
  value: unknown,
  field: string,
  issues: ValidationIssue[],
  options: { allowCredentials?: boolean } = {},
): string | undefined {
  if (typeof value !== 'string' || value.length === 0) {
    issues.push({ field, message: 'must be a non-empty https URL' });
    return undefined;
  }
  if (value.length > MAX_CONFIG_URL_LENGTH) {
    issues.push({ field, message: `must be at most ${MAX_CONFIG_URL_LENGTH} characters` });
    return undefined;
  }
  let parsed: URL;
  try {
    parsed = new URL(value);
  } catch {
    issues.push({ field, message: 'must be a valid https URL' });
    return undefined;
  }
  if (parsed.protocol !== 'https:') {
    issues.push({ field, message: 'must use https://' });
    return undefined;
  }
  if (parsed.hostname.length === 0) {
    issues.push({ field, message: 'must include a host' });
    return undefined;
  }
  if (!options.allowCredentials && (parsed.username.length > 0 || parsed.password.length > 0)) {
    issues.push({ field, message: 'must not embed credentials' });
    return undefined;
  }
  return value;
}

function checkHttpsOrigin(
  value: unknown,
  field: string,
  issues: ValidationIssue[],
): string | undefined {
  const checked = checkHttpsUrl(value, field, issues);
  if (checked === undefined) return undefined;
  const parsed = new URL(checked);
  if (parsed.pathname !== '/' || parsed.search.length > 0 || parsed.hash.length > 0) {
    issues.push({ field, message: 'must be an origin (scheme://host[:port]) without path, query or fragment' });
    return undefined;
  }
  return parsed.origin;
}

function checkPath(value: unknown, field: string, issues: ValidationIssue[]): string | undefined {
  if (typeof value !== 'string' || value.length === 0) {
    issues.push({ field, message: 'must be a non-empty path' });
    return undefined;
  }
  if (value.includes('\u0000')) {
    issues.push({ field, message: 'must not contain NUL' });
    return undefined;
  }
  if (codePointLength(value) > 4096) {
    issues.push({ field, message: 'must be at most 4096 characters' });
    return undefined;
  }
  return value;
}

function resolvePathValue(value: string, baseDir: string): string {
  return isAbsolute(value) ? resolve(value) : resolve(baseDir, value);
}

/** Default local MCP loopback port: the connector HTTPS port + 1 when representable. */
export function deriveMcpListenPort(listenPort: number): number | undefined {
  const candidate = listenPort + 1;
  return Number.isInteger(candidate) && candidate >= 1 && candidate <= 65535 ? candidate : undefined;
}

export interface ParseConfigOptions {
  /** Directory used to resolve relative file paths; usually the config file's directory. */
  baseDir?: string;
}

/** Validate a raw JSON config object and return a normalized ConnectorConfig. */
export function parseConfig(raw: unknown, options: ParseConfigOptions = {}): ConnectorConfig {
  const baseDir = options.baseDir ?? process.cwd();
  if (!isPlainObject(raw)) {
    throw new ConfigError([{ field: 'config', message: 'must be a JSON object' }]);
  }
  const issues: ValidationIssue[] = [];

  for (const key of Object.keys(raw)) {
    if (!ALLOWED_KEYS.has(key)) issues.push({ field: key, message: 'unknown field' });
  }

  // connector_id
  let connectorId = '';
  if (!isNonEmptyString(raw.connector_id)) {
    issues.push({ field: 'connector_id', message: 'is required and must be a UUID string' });
  } else if (!UUID_PATTERN.test(raw.connector_id)) {
    issues.push({ field: 'connector_id', message: 'must be a UUID string' });
  } else {
    connectorId = raw.connector_id;
  }

  // credential
  let credential = '';
  if (!isNonEmptyString(raw.credential)) {
    issues.push({ field: 'credential', message: 'is required' });
  } else if (!CREDENTIAL_PATTERN.test(raw.credential) || raw.credential.length > MAX_CREDENTIAL_LENGTH) {
    issues.push({ field: 'credential', message: 'must be a connector credential (fsc_...) with printable ASCII characters' });
  } else {
    credential = raw.credential;
  }

  // URLs and connector endpoint addresses
  const centerUrl = checkHttpsUrl(raw.center_url, 'center_url', issues);
  const publicFetchOrigin = checkHttpsOrigin(raw.public_fetch_origin, 'public_fetch_origin', issues);

  let externalIp = DEFAULT_EXTERNAL_IP;
  if (raw.external_ip !== undefined) {
    if (typeof raw.external_ip !== 'string') {
      issues.push({ field: 'external_ip', message: 'must be an IPv4 or IPv6 literal' });
    } else {
      const normalized = normalizeHost(raw.external_ip);
      if (normalized === undefined || normalized.kind !== 'ip') {
        issues.push({ field: 'external_ip', message: 'must be an IPv4 or IPv6 literal' });
      } else {
        externalIp = normalized.value;
      }
    }
  }

  const extraSans: string[] = [];
  if (raw.extra_sans !== undefined) {
    if (!Array.isArray(raw.extra_sans)) {
      issues.push({ field: 'extra_sans', message: 'must be an array of dns:<host> or ip:<literal> SAN entries' });
    } else {
      raw.extra_sans.forEach((entry, index) => {
        const field = `extra_sans[${index}]`;
        if (typeof entry !== 'string' || entry.length === 0) {
          issues.push({ field, message: 'must be a dns:<host> or ip:<literal> SAN entry' });
          return;
        }
        let kind: 'dns' | 'ip';
        let rawHost: string;
        if (entry.startsWith('dns:')) {
          kind = 'dns';
          rawHost = entry.slice('dns:'.length);
        } else if (entry.startsWith('ip:')) {
          kind = 'ip';
          rawHost = entry.slice('ip:'.length);
        } else {
          issues.push({ field, message: 'must start with dns: or ip:' });
          return;
        }
        const normalized = normalizeHost(rawHost);
        if (normalized === undefined || normalized.kind !== kind) {
          issues.push({ field, message: 'is not a valid SAN entry' });
          return;
        }
        extraSans.push(normalized.san);
      });
    }
  }

  // TLS / CA paths
  let caCertFile: string | undefined;
  if (raw.ca_cert_file !== undefined) {
    const checked = checkPath(raw.ca_cert_file, 'ca_cert_file', issues);
    if (checked !== undefined) caCertFile = resolvePathValue(checked, baseDir);
  }
  const tlsCertRaw = checkPath(raw.tls_cert_file, 'tls_cert_file', issues);
  const tlsKeyRaw = checkPath(raw.tls_key_file, 'tls_key_file', issues);
  const storageRaw = checkPath(raw.storage_dir, 'storage_dir', issues);

  // listen host/port
  let listenHost = '';
  if (!isNonEmptyString(raw.listen_host)) {
    issues.push({ field: 'listen_host', message: 'must be a non-empty host or IP address' });
  } else if (raw.listen_host.includes('\u0000') || raw.listen_host.length > 255) {
    issues.push({ field: 'listen_host', message: 'is not a valid host' });
  } else {
    listenHost = raw.listen_host;
  }
  let listenPort = 0;
  if (typeof raw.listen_port !== 'number' || !Number.isInteger(raw.listen_port)) {
    issues.push({ field: 'listen_port', message: 'must be an integer between 1 and 65535' });
  } else if (raw.listen_port < 1 || raw.listen_port > 65535) {
    issues.push({ field: 'listen_port', message: 'must be between 1 and 65535' });
  } else {
    listenPort = raw.listen_port;
  }

  // mcp_listen_port (optional; defaults to listen_port + 1 and must differ from listen_port)
  let mcpListenPort = 0;
  if (raw.mcp_listen_port !== undefined) {
    if (typeof raw.mcp_listen_port !== 'number' || !Number.isInteger(raw.mcp_listen_port)) {
      issues.push({ field: 'mcp_listen_port', message: 'must be an integer between 1 and 65535' });
    } else if (raw.mcp_listen_port < 1 || raw.mcp_listen_port > 65535) {
      issues.push({ field: 'mcp_listen_port', message: 'must be between 1 and 65535' });
    } else if (listenPort > 0 && raw.mcp_listen_port === listenPort) {
      issues.push({ field: 'mcp_listen_port', message: 'must not equal listen_port' });
    } else {
      mcpListenPort = raw.mcp_listen_port;
    }
  } else if (listenPort > 0) {
    const derived = deriveMcpListenPort(listenPort);
    if (derived === undefined) {
      issues.push({
        field: 'mcp_listen_port',
        message: 'must be set explicitly when listen_port + 1 exceeds 65535',
      });
    } else {
      mcpListenPort = derived;
    }
  }

  // local_api_url (optional; defaults to https://127.0.0.1:<listen_port>)
  let localApiUrl: string | undefined;
  if (raw.local_api_url !== undefined) {
    localApiUrl = checkHttpsUrl(raw.local_api_url, 'local_api_url', issues);
  } else if (listenPort > 0) {
    localApiUrl = `https://127.0.0.1:${listenPort}`;
  }

  // allowed_origins
  const allowedOrigins: string[] = [];
  if (raw.allowed_origins !== undefined) {
    if (!Array.isArray(raw.allowed_origins)) {
      issues.push({ field: 'allowed_origins', message: 'must be an array of origins' });
    } else {
      raw.allowed_origins.forEach((entry, index) => {
        const field = `allowed_origins[${index}]`;
        if (typeof entry !== 'string' || entry.length === 0) {
          issues.push({ field, message: 'must be a non-empty origin string' });
          return;
        }
        let parsed: URL;
        try {
          parsed = new URL(entry);
        } catch {
          issues.push({ field, message: 'must be a valid origin (scheme://host[:port])' });
          return;
        }
        if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') {
          issues.push({ field, message: 'must use http:// or https://' });
          return;
        }
        if (parsed.username.length > 0 || parsed.password.length > 0) {
          issues.push({ field, message: 'must not embed credentials' });
          return;
        }
        if (parsed.pathname !== '/' || parsed.search.length > 0 || parsed.hash.length > 0) {
          issues.push({ field, message: 'must be an origin without path, query or fragment' });
          return;
        }
        allowedOrigins.push(parsed.origin);
      });
    }
  }

  // software_version
  let softwareVersion = '';
  if (!isNonEmptyString(raw.software_version)) {
    issues.push({ field: 'software_version', message: 'must be a non-empty string' });
  } else if (codePointLength(raw.software_version) > MAX_SOFTWARE_VERSION) {
    issues.push({ field: 'software_version', message: `must be at most ${MAX_SOFTWARE_VERSION} characters` });
  } else if (/[\u0000-\u001f\u007f]/.test(raw.software_version)) {
    issues.push({ field: 'software_version', message: 'must not contain control characters' });
  } else {
    softwareVersion = raw.software_version;
  }

  // heartbeat_interval_ms (optional; default 15000)
  let heartbeatInterval = DEFAULT_HEARTBEAT_INTERVAL_MS;
  if (raw.heartbeat_interval_ms !== undefined) {
    if (
      typeof raw.heartbeat_interval_ms !== 'number' ||
      !Number.isInteger(raw.heartbeat_interval_ms) ||
      raw.heartbeat_interval_ms < 1 ||
      raw.heartbeat_interval_ms > MAX_HEARTBEAT_INTERVAL_MS
    ) {
      issues.push({
        field: 'heartbeat_interval_ms',
        message: `must be an integer between 1 and ${MAX_HEARTBEAT_INTERVAL_MS}`,
      });
    } else {
      heartbeatInterval = raw.heartbeat_interval_ms;
    }
  }

  if (issues.length > 0) throw new ConfigError(issues);

  return {
    connector_id: connectorId,
    credential,
    center_url: centerUrl as string,
    ...(caCertFile !== undefined ? { ca_cert_file: caCertFile } : {}),
    listen_host: listenHost,
    listen_port: listenPort,
    mcp_listen_port: mcpListenPort,
    tls_cert_file: resolvePathValue(tlsCertRaw as string, baseDir),
    tls_key_file: resolvePathValue(tlsKeyRaw as string, baseDir),
    public_fetch_origin: publicFetchOrigin as string,
    external_ip: externalIp,
    extra_sans: extraSans,
    local_api_url: localApiUrl as string,
    storage_dir: resolvePathValue(storageRaw as string, baseDir),
    allowed_origins: allowedOrigins,
    software_version: softwareVersion,
    heartbeat_interval_ms: heartbeatInterval,
  };
}

/** Read and validate a connector config file. Relative paths resolve against its directory. */
export function loadConfig(configPath: string): ConnectorConfig {
  const absolutePath = resolve(configPath);
  let text: string;
  try {
    text = readFileSync(absolutePath, 'utf8');
  } catch {
    throw new ConfigError([{ field: 'config', message: 'configuration file is missing or unreadable' }]);
  }
  let raw: unknown;
  try {
    raw = JSON.parse(text);
  } catch {
    throw new ConfigError([{ field: 'config', message: 'configuration file is not valid JSON' }]);
  }
  return parseConfig(raw, { baseDir: dirname(absolutePath) });
}

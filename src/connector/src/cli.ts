#!/usr/bin/env node
// Connector runtime CLI. It wraps the connector's loopback ingest endpoint and provides the
// internal download command invoked by the instance control entry:
//   feedstock-connector ingest --config <path> --request <path|-> [--pat <PAT>] [--pat-file <path>]
//   feedstock-connector download --config <path> --project-id <uuid> --file-id <uuid> --out <path>
// plus setup, --help and --version. There are deliberately no fetch/status/remote commands.

import { readFileSync } from 'node:fs';
import https from 'node:https';
import { resolve } from 'node:path';
import { ConfigError, loadConfig, type ConnectorConfig } from './config';
import { runDownload } from './download';
import { runSetup } from './setup';
import { PACKAGE_NAME, RELEASE_VERSION } from './version';

export const CLI_USAGE = `${PACKAGE_NAME} ${RELEASE_VERSION}

Usage:
  ${PACKAGE_NAME} ingest --config <path> --request <path|-> [--pat <PAT> | --pat-file <path>]
  ${PACKAGE_NAME} download --config <path> --project-id <uuid> --file-id <uuid> --out <path> [--force] [--json]
  ${PACKAGE_NAME} setup [options]
  ${PACKAGE_NAME} --help
  ${PACKAGE_NAME} --version

Commands:
  ingest    Submit a project snapshot to the local connector ingest API (loopback HTTPS)
  download  Download an authorized file via the center ticket flow and save it to a local path
            (internal command invoked by the instance control entry / global CLI)
  setup     Configure a connector in the terminal and write connector.json, PAT and TLS files
            (run 'feedstock-connector setup --help' for setup options)

Options for ingest:
  --config <path>    Connector JSON configuration (required; provides connector credential
                     and the local API address)
  --request <path>   Ingest request JSON file, or "-" to read the request from stdin (required)
  --pat <PAT>        User personal access token; prefer the FEEDSTOCK_PAT environment variable
  --pat-file <path>  Read the user personal access token from a file (0600 recommended)
  --help, -h         Show this help

Options for download:
  --config <path>      Connector JSON configuration (required; PAT is read from
                       <data>/secrets/pat.txt next to the configured storage directory)
  --project-id <uuid>  Project ID (required)
  --file-id <uuid>     File ID inside that project (required)
  --out <path>         Target file path (required; relative paths resolve against the cwd)
  --force              Replace an existing target file (never follows through symlinks)
  --json               Print machine-readable result JSON on stdout
  --help, -h           Show the download help

Environment:
  FEEDSTOCK_PAT       User personal access token used when --pat/--pat-file is not given
  FEEDSTOCK_PAT_FILE  Path to a PAT file used when FEEDSTOCK_PAT is not set

Exit codes:
  0  snapshot created, updated or unchanged (ingest result JSON on stdout)
  1  request/API/network error (problem+json on stderr when available)
  2  usage or configuration error

Notes:
  This CLI wraps the local ingest API and the internal download flow (used by the instance
  control entry). It does not expose local retrieval or remote management commands; retrieval
  is provided by the local MCP endpoint / center API / Web UI.
`;

export const INGEST_USAGE = `Usage:
  ${PACKAGE_NAME} ingest --config <path> --request <path|-> [--pat <PAT> | --pat-file <path>]

Reads the ingest request JSON (from a file or stdin), sends it to the connector's
local HTTPS ingest endpoint with the connector credential from the config and the
user PAT, and prints the ingest result JSON on stdout.

PAT source precedence:
  --pat <PAT> > --pat-file <path> > FEEDSTOCK_PAT > FEEDSTOCK_PAT_FILE

A PAT file is read as UTF-8 and trimmed; it must contain a single token without
whitespace or control characters. Setup writes such a file (0600) at
<secrets-dir>/pat.txt. Prefer --pat-file or an environment variable so the token
does not appear in shell history or process arguments.
`;

export interface ParsedCliArgs {
  command: 'ingest' | 'download' | 'setup' | 'help' | 'version';
  configPath?: string;
  requestPath?: string;
  pat?: string;
  patFile?: string;
  /** Raw arguments after `setup`; parsed by the setup command itself. */
  setupArgv?: string[];
  /** Raw arguments after `download`; parsed by the download command itself. */
  downloadArgv?: string[];
  help?: boolean;
  error?: string;
}

function takeValue(argv: string[], index: number, flag: string): { value?: string; next: number; error?: string } {
  const arg = argv[index];
  const eq = arg.indexOf('=');
  if (eq >= 0) {
    const value = arg.slice(eq + 1);
    if (value.length === 0) return { next: index, error: `${flag} requires a value` };
    return { value, next: index };
  }
  const value = argv[index + 1];
  if (value === undefined || value.startsWith('--')) {
    return { next: index, error: `${flag} requires a value` };
  }
  return { value, next: index + 1 };
}

export function parseCliArgs(argv: string[]): ParsedCliArgs {
  if (argv.length === 0) return { command: 'help', error: 'missing command' };
  const first = argv[0];
  if (first === '--help' || first === '-h') return { command: 'help' };
  if (first === '--version' || first === '-V') return { command: 'version' };
  if (first === 'setup') return { command: 'setup', setupArgv: argv.slice(1) };
  if (first === 'download') return { command: 'download', downloadArgv: argv.slice(1) };
  if (first !== 'ingest') {
    return { command: 'help', error: `unknown command: ${first}` };
  }
  const result: ParsedCliArgs = { command: 'ingest' };
  for (let i = 1; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === '--help' || arg === '-h') {
      result.help = true;
      continue;
    }
    if (arg === '--config' || arg.startsWith('--config=')) {
      const taken = takeValue(argv, i, '--config');
      if (taken.error) return { command: 'ingest', error: taken.error };
      result.configPath = taken.value;
      i = taken.next;
      continue;
    }
    if (arg === '--request' || arg.startsWith('--request=')) {
      const taken = takeValue(argv, i, '--request');
      if (taken.error) return { command: 'ingest', error: taken.error };
      result.requestPath = taken.value;
      i = taken.next;
      continue;
    }
    if (arg === '--pat' || arg.startsWith('--pat=')) {
      const taken = takeValue(argv, i, '--pat');
      if (taken.error) return { command: 'ingest', error: taken.error };
      result.pat = taken.value;
      i = taken.next;
      continue;
    }
    if (arg === '--pat-file' || arg.startsWith('--pat-file=')) {
      const taken = takeValue(argv, i, '--pat-file');
      if (taken.error) return { command: 'ingest', error: taken.error };
      result.patFile = taken.value;
      i = taken.next;
      continue;
    }
    return {
      command: 'ingest',
      error: arg.startsWith('-') ? `unknown option: ${arg}` : 'unexpected positional argument',
    };
  }
  return result;
}

interface CliIo {
  stdout: (text: string) => void;
  stderr: (text: string) => void;
  env: NodeJS.ProcessEnv;
  readStdin: () => Buffer;
}

const defaultIo: CliIo = {
  stdout: (text) => process.stdout.write(text),
  stderr: (text) => process.stderr.write(text),
  env: process.env,
  readStdin: () => readFileSync(0),
};

function fail(io: CliIo, message: string, code: number): number {
  io.stderr(`error: ${message}\n`);
  return code;
}

function readPatFromFile(pathValue: string): { pat: string; error?: string } {
  let text: string;
  try {
    text = readFileSync(resolve(process.cwd(), pathValue), 'utf8');
  } catch {
    return { pat: '', error: 'the PAT file is missing or unreadable' };
  }
  const pat = text.trim();
  if (pat.length === 0) return { pat: '', error: 'the PAT file is empty' };
  return { pat };
}

function readRequest(requestPath: string, io: CliIo): { body?: Buffer; error?: string } {
  if (requestPath === '-') {
    try {
      return { body: io.readStdin() };
    } catch {
      return { error: 'unable to read the ingest request from stdin' };
    }
  }
  try {
    return { body: readFileSync(resolve(process.cwd(), requestPath)) };
  } catch {
    return { error: 'request file is missing or unreadable' };
  }
}

interface LocalApiResponse {
  status: number;
  bodyText: string;
}

function postIngest(
  config: ConnectorConfig,
  pat: string,
  body: Buffer,
  ca: Buffer | undefined,
): Promise<LocalApiResponse> {
  const base = config.local_api_url.replace(/\/+$/, '');
  const target = new URL(`${base}/v1/projects/ingest`);
  return new Promise<LocalApiResponse>((resolvePromise, reject) => {
    let settled = false;
    const finish = (fn: () => void) => {
      if (settled) return;
      settled = true;
      fn();
    };
    const req = https.request(
      target,
      {
        method: 'POST',
        agent: false,
        ca,
        headers: {
          'Authorization': `Bearer ${pat}`,
          'X-Feedstock-Connector-Token': config.credential,
          'Content-Type': 'application/json',
          'Accept': 'application/json',
          'Content-Length': String(body.length),
        },
      },
      (res) => {
        const chunks: Buffer[] = [];
        res.on('data', (chunk: Buffer) => chunks.push(chunk));
        res.on('error', (err) => finish(() => reject(err)));
        res.on('end', () => {
          finish(() =>
            resolvePromise({
              status: res.statusCode ?? 0,
              bodyText: Buffer.concat(chunks).toString('utf8'),
            }),
          );
        });
      },
    );
    req.setTimeout(120_000, () => {
      req.destroy(Object.assign(new Error('request timed out'), { code: 'ETIMEDOUT' }));
    });
    req.on('error', (err) => finish(() => reject(err)));
    req.end(body);
  });
}

function errorCodeOf(err: unknown): string | undefined {
  if (err && typeof err === 'object') {
    const code = (err as { code?: unknown }).code;
    if (typeof code === 'string') return code;
  }
  return undefined;
}

export async function runCli(argv: string[], io: CliIo = defaultIo): Promise<number> {
  const parsed = parseCliArgs(argv);
  if (parsed.error !== undefined) {
    io.stderr(`error: ${parsed.error}\n\n${CLI_USAGE}`);
    return 2;
  }
  if (parsed.command === 'help') {
    io.stdout(CLI_USAGE);
    return 0;
  }
  if (parsed.command === 'version') {
    io.stdout(`${PACKAGE_NAME} ${RELEASE_VERSION}\n`);
    return 0;
  }
  if (parsed.command === 'setup') {
    return await runSetup(parsed.setupArgv ?? []);
  }
  if (parsed.command === 'download') {
    return await runDownload(parsed.downloadArgv ?? [], { stdout: io.stdout, stderr: io.stderr });
  }
  if (parsed.help) {
    io.stdout(INGEST_USAGE);
    return 0;
  }
  if (parsed.configPath === undefined) {
    io.stderr(`error: --config <path> is required\n\n${INGEST_USAGE}`);
    return 2;
  }
  if (parsed.requestPath === undefined) {
    io.stderr(`error: --request <path|-> is required\n\n${INGEST_USAGE}`);
    return 2;
  }
  const envPatFile = (io.env.FEEDSTOCK_PAT_FILE ?? '').trim();
  let pat = '';
  if (parsed.pat !== undefined) {
    pat = parsed.pat.trim();
  } else if (parsed.patFile !== undefined) {
    const fromFile = readPatFromFile(parsed.patFile);
    if (fromFile.error !== undefined) return fail(io, fromFile.error, 2);
    pat = fromFile.pat;
  } else if ((io.env.FEEDSTOCK_PAT ?? '').trim().length > 0) {
    pat = (io.env.FEEDSTOCK_PAT ?? '').trim();
  } else if (envPatFile.length > 0) {
    const fromFile = readPatFromFile(envPatFile);
    if (fromFile.error !== undefined) return fail(io, fromFile.error, 2);
    pat = fromFile.pat;
  }
  if (pat.length === 0) {
    return fail(
      io,
      'a personal access token is required (set FEEDSTOCK_PAT/FEEDSTOCK_PAT_FILE or pass --pat/--pat-file)',
      2,
    );
  }
  if (/[\s\u0000-\u001f\u007f]/.test(pat)) {
    return fail(io, 'the personal access token contains invalid characters', 2);
  }

  let config: ConnectorConfig;
  try {
    config = loadConfig(parsed.configPath);
  } catch (err) {
    if (err instanceof ConfigError) return fail(io, err.message, 2);
    return fail(io, 'unable to load configuration', 2);
  }
  let ca: Buffer | undefined;
  if (config.ca_cert_file !== undefined) {
    try {
      ca = readFileSync(config.ca_cert_file);
    } catch {
      return fail(io, 'unable to read ca_cert_file', 2);
    }
  }

  const request = readRequest(parsed.requestPath, io);
  if (request.body === undefined) {
    return fail(io, request.error ?? 'unable to read the ingest request', 1);
  }

  let response: LocalApiResponse;
  try {
    response = await postIngest(config, pat, request.body, ca);
  } catch (err) {
    const code = errorCodeOf(err);
    return fail(io, `unable to reach the local connector API${code ? ` (${code})` : ''}`, 1);
  }

  if (response.status >= 200 && response.status < 300) {
    const text = response.bodyText.endsWith('\n') ? response.bodyText : response.bodyText + '\n';
    io.stdout(text);
    return 0;
  }
  const body = response.bodyText.trim();
  if (body.length > 0 && body.length <= 4096) {
    io.stderr(body.endsWith('\n') ? body : body + '\n');
  } else {
    io.stderr(`error: the local connector API rejected the request (HTTP ${response.status})\n`);
  }
  return 1;
}

if (require.main === module) {
  if (process.argv[2] === 'setup') {
    const abort = (code: number): void => {
      process.stderr.write('\n已取消 setup。\n');
      process.exit(code);
    };
    process.once('SIGINT', () => abort(130));
    process.once('SIGTERM', () => abort(143));
    if (process.platform !== 'win32') process.once('SIGTSTP', () => abort(130));
  }
  void runCli(process.argv.slice(2)).then((code) => {
    process.exitCode = code;
  });
}

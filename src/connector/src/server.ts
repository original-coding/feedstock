#!/usr/bin/env node
// Connector process entrypoint: `node dist/server.js --config <path>`.
// (The packaged wrapper also accepts `feedstock-connector serve --config <path>`.)

import { resolve } from 'node:path';
import { startConnector, type ConnectorHandle } from './app';
import { ConfigError, loadConfig } from './config';
import { Logger } from './logger';
import { PACKAGE_NAME, RELEASE_VERSION } from './version';

export const SERVER_USAGE = `Usage:
  ${PACKAGE_NAME} serve --config <path>     Start the connector service
  node dist/server.js --config <path>       Same, using the bundled server entrypoint

Options:
  --config <path>   Path to the connector JSON configuration file (required)
  --help, -h        Show this help
  --version, -V     Show the version

The server listens on the configured HTTPS port (ingest, ticket-based fetch and browser
download) and on a separate HTTP loopback port 127.0.0.1:<mcp_listen_port> that serves only
POST /mcp for the local MCP surface. The MCP port defaults to listen_port + 1.
`;

interface ServerArgs {
  configPath?: string;
  help: boolean;
  version: boolean;
  error?: string;
}

export function parseServerArgs(argv: string[]): ServerArgs {
  const result: ServerArgs = { help: false, version: false };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === '--help' || arg === '-h') {
      result.help = true;
    } else if (arg === '--version' || arg === '-V') {
      result.version = true;
    } else if (arg === '--config') {
      const value = argv[i + 1];
      if (value === undefined || value.startsWith('--')) {
        result.error = '--config requires a path';
        return result;
      }
      result.configPath = value;
      i += 1;
    } else if (arg.startsWith('--config=')) {
      const value = arg.slice('--config='.length);
      if (value.length === 0) {
        result.error = '--config requires a path';
        return result;
      }
      result.configPath = value;
    } else {
      result.error = `unknown argument: ${arg.startsWith('-') ? arg : 'positional argument'}`;
      return result;
    }
  }
  return result;
}

async function main(): Promise<number> {
  const args = parseServerArgs(process.argv.slice(2));
  if (args.error !== undefined) {
    process.stderr.write(`error: ${args.error}\n\n${SERVER_USAGE}`);
    return 2;
  }
  if (args.help) {
    process.stdout.write(SERVER_USAGE);
    return 0;
  }
  if (args.version) {
    process.stdout.write(`${PACKAGE_NAME} ${RELEASE_VERSION}\n`);
    return 0;
  }
  if (args.configPath === undefined) {
    process.stderr.write(`error: --config <path> is required\n\n${SERVER_USAGE}`);
    return 2;
  }

  const logger = new Logger();
  let config;
  try {
    config = loadConfig(args.configPath);
  } catch (err) {
    if (err instanceof ConfigError) {
      process.stderr.write(`error: ${err.message}\n`);
      return 2;
    }
    process.stderr.write('error: unable to load configuration\n');
    return 2;
  }

  let handle: ConnectorHandle;
  try {
    handle = await startConnector(config, { configPath: resolve(args.configPath) });
  } catch (err) {
    const reason = err instanceof Error ? err.message : 'unknown error';
    logger.error('failed to start connector', { reason });
    return 1;
  }

  let shuttingDown = false;
  const shutdown = (signal: string) => {
    if (shuttingDown) return;
    shuttingDown = true;
    logger.info('connector stopping', { signal });
    void handle
      .stop()
      .then(() => {
        logger.info('connector stopped');
        process.exit(0);
      })
      .catch(() => process.exit(1));
  };
  process.on('SIGINT', () => shutdown('SIGINT'));
  process.on('SIGTERM', () => shutdown('SIGTERM'));

  return await new Promise<number>(() => {
    // Keep running until a signal triggers exit.
  });
}

if (require.main === module) {
  void main().then((code) => {
    if (code !== 0) process.exitCode = code;
  });
}

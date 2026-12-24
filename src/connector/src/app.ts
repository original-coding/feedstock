// Connector application wiring: storage recovery, the HTTPS service port (ingest, fetch,
// browser download) and the dedicated local MCP HTTP loopback port, plus heartbeat.
// `server.ts` is the process entrypoint; tests import this.

import { readFileSync } from 'node:fs';
import http from 'node:http';
import https from 'node:https';
import { CenterClient } from './center-client';
import type { ConnectorConfig } from './config';
import { FetchService } from './fetch';
import { HeartbeatScheduler } from './heartbeat';
import { createRequestHandler } from './http';
import { IngestService, type IngestHooks } from './ingest';
import { Logger, type LogSink } from './logger';
import { createMcpEndpoint } from './mcp';
import { MCP_LOOPBACK_HOST } from './mcp-contract';
import { createMcpHttpHandler } from './mcp-http';
import { Storage } from './storage';

export interface StartConnectorOptions {
  /** Log sink; defaults to JSON lines on stdout. Tests inject a collector. */
  logSink?: LogSink;
  /** Test-only fault injection hooks. */
  hooks?: IngestHooks;
  /**
   * Path of the loaded connector.json. Its directory is the data directory used to locate
   * `secrets/pat.txt`; when omitted, the parent of `storage_dir` is used as a fallback.
   */
  configPath?: string;
}

export interface ConnectorHandle {
  readonly config: ConnectorConfig;
  /** Bound connector HTTPS port. */
  readonly port: number;
  /** Bound local MCP HTTP loopback port. */
  readonly mcpPort: number;
  readonly storage: Storage;
  readonly logger: Logger;
  readonly server: https.Server;
  readonly mcpServer: http.Server;
  readonly heartbeat: HeartbeatScheduler;
  stop(): Promise<void>;
}

type ListenableServer = http.Server | https.Server;

function listen(server: ListenableServer, port: number, host: string, label: string): Promise<void> {
  return new Promise<void>((resolvePromise, reject) => {
    const onError = (err: NodeJS.ErrnoException) => {
      server.off('listening', onListening);
      reject(new Error(`failed to listen on ${label} ${host}:${port} (${err.code ?? 'listen error'})`));
    };
    const onListening = () => {
      server.off('error', onError);
      resolvePromise();
    };
    server.once('error', onError);
    server.once('listening', onListening);
    server.listen(port, host);
  });
}

function closeServer(server: ListenableServer): Promise<void> {
  return new Promise<void>((resolvePromise) => {
    server.close(() => resolvePromise());
    server.closeAllConnections?.();
  });
}

/**
 * Start the connector: recover local state, open the HTTPS listener and the local MCP HTTP
 * loopback listener, then start heartbeats (immediately, then every heartbeat_interval_ms).
 *
 * The MCP listener binds 127.0.0.1:<mcp_listen_port> only. If either listener cannot bind the
 * start fails with an explicit error; there is no port fallback and no HTTPS-only degradation.
 */
export async function startConnector(
  config: ConnectorConfig,
  options: StartConnectorOptions = {},
): Promise<ConnectorHandle> {
  const logger = new Logger(options.logSink);

  if (config.mcp_listen_port === config.listen_port) {
    throw new Error(
      `invalid configuration: mcp_listen_port must not equal listen_port (${config.listen_port})`,
    );
  }
  if (
    !Number.isInteger(config.mcp_listen_port) ||
    config.mcp_listen_port < 1 ||
    config.mcp_listen_port > 65535
  ) {
    throw new Error(
      `invalid configuration: mcp_listen_port must be an integer between 1 and 65535 (got ${String(config.mcp_listen_port)})`,
    );
  }

  let tlsCert: Buffer;
  let tlsKey: Buffer;
  try {
    tlsCert = readFileSync(config.tls_cert_file);
  } catch {
    throw new Error('unable to read tls_cert_file');
  }
  try {
    tlsKey = readFileSync(config.tls_key_file);
  } catch {
    throw new Error('unable to read tls_key_file');
  }
  let center: CenterClient;
  try {
    center = new CenterClient({
      centerUrl: config.center_url,
      caCertFile: config.ca_cert_file,
      credential: config.credential,
    });
  } catch {
    throw new Error('unable to initialize the center client (check ca_cert_file and center_url)');
  }

  const storage = new Storage(config.storage_dir);
  const report = await storage.init();
  if (report.tmpEntriesRemoved > 0 || report.recovered.length > 0 || report.discarded.length > 0) {
    logger.info('storage recovery completed', {
      tmp_entries_removed: report.tmpEntriesRemoved,
      recovered_projects: report.recovered.length,
      discarded_pending: report.discarded.length,
    });
  }

  const ingest = new IngestService({ storage, center, logger, hooks: options.hooks });
  const fetchService = new FetchService({ storage, center, logger });
  const handler = createRequestHandler({
    config,
    configPath: options.configPath,
    ingest,
    fetch: fetchService,
    logger,
  });
  const server = https.createServer({ cert: tlsCert, key: tlsKey, minVersion: 'TLSv1.2' }, handler);

  const mcpEndpoint = createMcpEndpoint({ config, configPath: options.configPath, logger });
  const mcpHandler = createMcpHttpHandler({ config, endpoint: mcpEndpoint, logger });
  // requireHostHeader: false lets requests without a Host header reach our allowlist check,
  // which rejects them with 403 access.denied (instead of Node's generic 400).
  const mcpServer = http.createServer({ requireHostHeader: false }, mcpHandler);

  try {
    await listen(server, config.listen_port, config.listen_host, 'HTTPS');
  } catch (err) {
    server.close();
    throw err;
  }
  try {
    await listen(mcpServer, config.mcp_listen_port, MCP_LOOPBACK_HOST, 'local MCP HTTP');
  } catch (err) {
    await closeServer(server);
    mcpServer.close();
    throw new Error(
      `failed to start local MCP HTTP listener on ${MCP_LOOPBACK_HOST}:${config.mcp_listen_port}: ${err instanceof Error ? err.message : String(err)}; free the port or configure another mcp_listen_port (no automatic fallback)`,
    );
  }
  const address = server.address();
  const port = address && typeof address === 'object' ? address.port : config.listen_port;
  const mcpAddress = mcpServer.address();
  const mcpPort = mcpAddress && typeof mcpAddress === 'object' ? mcpAddress.port : config.mcp_listen_port;

  const heartbeat = new HeartbeatScheduler({ center, config, logger });
  heartbeat.start();

  logger.info('connector listening', {
    listen_host: config.listen_host,
    listen_port: port,
    mcp_listen_host: MCP_LOOPBACK_HOST,
    mcp_listen_port: mcpPort,
    connector_id: config.connector_id,
    software_version: config.software_version,
  });

  let stopped = false;
  const stop = async (): Promise<void> => {
    if (stopped) return;
    stopped = true;
    heartbeat.stop();
    await Promise.all([closeServer(server), closeServer(mcpServer)]);
  };

  return { config, port, mcpPort, storage, logger, server, mcpServer, heartbeat, stop };
}

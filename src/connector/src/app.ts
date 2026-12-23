// Connector application wiring: storage recovery, HTTPS single-port server, ingest,
// fetch and heartbeat. `server.ts` is the process entrypoint; tests import this.

import { readFileSync } from 'node:fs';
import https from 'node:https';
import { CenterClient } from './center-client';
import type { ConnectorConfig } from './config';
import { FetchService } from './fetch';
import { HeartbeatScheduler } from './heartbeat';
import { createRequestHandler } from './http';
import { IngestService, type IngestHooks } from './ingest';
import { Logger, type LogSink } from './logger';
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
  readonly port: number;
  readonly storage: Storage;
  readonly logger: Logger;
  readonly server: https.Server;
  readonly heartbeat: HeartbeatScheduler;
  stop(): Promise<void>;
}

function listen(server: https.Server, port: number, host: string): Promise<void> {
  return new Promise<void>((resolvePromise, reject) => {
    const onError = (err: NodeJS.ErrnoException) => {
      server.off('listening', onListening);
      reject(new Error(`failed to listen on ${host}:${port} (${err.code ?? 'listen error'})`));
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

/**
 * Start the connector: recover local state, open the single HTTPS listener, then
 * start heartbeats (immediately, then every heartbeat_interval_ms).
 */
export async function startConnector(
  config: ConnectorConfig,
  options: StartConnectorOptions = {},
): Promise<ConnectorHandle> {
  const logger = new Logger(options.logSink);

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

  try {
    await listen(server, config.listen_port, config.listen_host);
  } catch (err) {
    server.close();
    throw err;
  }
  const address = server.address();
  const port = address && typeof address === 'object' ? address.port : config.listen_port;

  const heartbeat = new HeartbeatScheduler({ center, config, logger });
  heartbeat.start();

  logger.info('connector listening', {
    listen_host: config.listen_host,
    listen_port: port,
    connector_id: config.connector_id,
    software_version: config.software_version,
  });

  let stopped = false;
  const stop = async (): Promise<void> => {
    if (stopped) return;
    stopped = true;
    heartbeat.stop();
    await new Promise<void>((resolvePromise) => {
      server.close(() => resolvePromise());
      server.closeAllConnections?.();
    });
  };

  return { config, port, storage, logger, server, heartbeat, stop };
}

// Connector heartbeat: immediate on startup, then every heartbeat_interval_ms.
// Failures are logged and retried on the next interval; they never affect serve/fetch.

import { statfs } from 'node:fs/promises';
import type { CenterClient } from './center-client';
import type { ConnectorConfig } from './config';
import { Logger, errorMeta } from './logger';
import { parseProblemBody } from './problem';
import { generateRequestId } from './request-id';
import type { Heartbeat } from './types';
import { fetchUrlFromOrigin } from './endpoints';

export interface DiskStats {
  capacity: number;
  used: number;
}

const MAX_SAFE = Number.MAX_SAFE_INTEGER;

function clampBigInt(value: bigint): number {
  if (value < 0n) return 0;
  if (value > BigInt(MAX_SAFE)) return MAX_SAFE;
  return Number(value);
}

/** Capacity/used bytes of the filesystem containing `dir` (storage_dir). */
export async function collectDiskStats(dir: string): Promise<DiskStats> {
  try {
    const stats = await statfs(dir);
    const bsize = BigInt(stats.bsize);
    const blocks = BigInt(stats.blocks);
    const bfree = BigInt(stats.bfree);
    const capacity = blocks * bsize;
    const used = (blocks - bfree) * bsize;
    return { capacity: clampBigInt(capacity), used: clampBigInt(used) };
  } catch {
    return { capacity: 0, used: 0 };
  }
}

export interface HeartbeatSchedulerDeps {
  center: CenterClient;
  config: ConnectorConfig;
  logger: Logger;
}

export class HeartbeatScheduler {
  private readonly center: CenterClient;
  private readonly config: ConnectorConfig;
  private readonly logger: Logger;
  private timer: NodeJS.Timeout | null = null;
  private stopped = false;
  private inFlight = false;

  constructor(deps: HeartbeatSchedulerDeps) {
    this.center = deps.center;
    this.config = deps.config;
    this.logger = deps.logger;
  }

  /** Send an immediate heartbeat and schedule subsequent ones. */
  start(): void {
    if (this.timer !== null || this.stopped) return;
    void this.sendOnce();
    this.timer = setInterval(() => {
      void this.sendOnce();
    }, this.config.heartbeat_interval_ms);
    // Do not keep the event loop alive solely for heartbeats (the HTTPS server does that).
    this.timer.unref?.();
  }

  stop(): void {
    this.stopped = true;
    if (this.timer !== null) {
      clearInterval(this.timer);
      this.timer = null;
    }
  }

  /** One heartbeat attempt. Never throws; failures are logged and retried next interval. */
  async sendOnce(): Promise<void> {
    if (this.stopped || this.inFlight) return;
    this.inFlight = true;
    const requestId = generateRequestId();
    try {
      const disk = await collectDiskStats(this.config.storage_dir);
      const body: Heartbeat = {
        schema_version: '1',
        fetch_url: fetchUrlFromOrigin(this.config.public_fetch_origin),
        software_version: this.config.software_version,
        disk_capacity_bytes: disk.capacity,
        disk_used_bytes: disk.used,
      };
      const response = await this.center.heartbeat(body, requestId);
      if (response.status < 200 || response.status >= 300) {
        let code: string | undefined;
        try {
          code = parseProblemBody(JSON.parse(response.bodyText))?.code;
        } catch {
          code = undefined;
        }
        this.logger.warn('heartbeat rejected by center', {
          request_id: requestId,
          status: response.status,
          ...(code !== undefined ? { code } : {}),
        });
      }
    } catch (err) {
      this.logger.warn('heartbeat failed', {
        request_id: requestId,
        ...errorMeta(err),
      });
    } finally {
      this.inFlight = false;
    }
  }
}

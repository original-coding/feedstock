// Minimal JSON-lines logger. Logs contain metadata only: never headers, request
// bodies, credentials, tickets or file content.

export type LogSink = (line: string) => void;

export type LogLevel = 'info' | 'warn' | 'error';

export interface LogRecord {
  time: string;
  level: LogLevel;
  msg: string;
  [key: string]: unknown;
}

function defaultSink(line: string): void {
  process.stdout.write(line + '\n');
}

/** Serialize one record as a single JSON line; throws only for non-serializable input. */
export function serializeLogLine(record: Record<string, unknown>): string {
  return JSON.stringify(record);
}

export class Logger {
  private readonly sink: LogSink;

  constructor(sink?: LogSink) {
    this.sink = sink ?? defaultSink;
  }

  log(level: LogLevel, msg: string, fields: Record<string, unknown> = {}): void {
    const record: LogRecord = {
      time: new Date().toISOString(),
      level,
      msg,
      ...fields,
    };
    let line: string;
    try {
      line = serializeLogLine(record);
    } catch {
      line = serializeLogLine({ time: record.time, level, msg: 'log serialization failed' });
    }
    this.sink(line);
  }

  info(msg: string, fields: Record<string, unknown> = {}): void {
    this.log('info', msg, fields);
  }

  warn(msg: string, fields: Record<string, unknown> = {}): void {
    this.log('warn', msg, fields);
  }

  error(msg: string, fields: Record<string, unknown> = {}): void {
    this.log('error', msg, fields);
  }
}

/** Safe metadata for an unexpected error: no stack, no message (which may contain host paths). */
export function errorMeta(err: unknown): Record<string, unknown> {
  if (err && typeof err === 'object') {
    const rec = err as { name?: unknown; code?: unknown };
    const meta: Record<string, unknown> = {};
    if (typeof rec.name === 'string') meta.error_name = rec.name;
    if (typeof rec.code === 'string') meta.error_code = rec.code;
    return meta;
  }
  return {};
}

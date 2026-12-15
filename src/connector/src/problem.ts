// RFC 9457 Problem Details helpers and stable error codes (spec/errors.md).

import type { ServerResponse } from 'node:http';
import type { ValidationIssue } from './types';

export const PROBLEM_CODE_PATTERN = /^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$/;

/** Human-readable titles for the stable v1 error codes. */
export const ERROR_TITLES: Record<string, string> = {
  'auth.login_required': 'Authentication required',
  'auth.invalid_credentials': 'Invalid credentials',
  'auth.password_change_required': 'Password change required',
  'auth.token_invalid': 'Token is invalid',
  'auth.token_expired': 'Token has expired',
  'auth.account_disabled': 'Account is disabled',
  'auth.forbidden': 'Forbidden',
  'access.denied': 'Access denied',
  'resource.not_found': 'Resource not found',
  'validation.failed': 'Validation failed',
  'version.unsupported': 'Version is not supported',
  'connector.credential_invalid': 'Connector credential is invalid',
  'connector.offline': 'Connector is offline',
  'connector.conflict': 'Connector conflict',
  'ingest.empty_files': 'File list is empty',
  'ingest.invalid_snapshot': 'Snapshot is invalid',
  'ingest.hash_mismatch': 'Hash mismatch',
  'ingest.classification_change': 'Classification cannot be changed',
  'ingest.unsupported_classification': 'Classification is not supported',
  'grant.invalid_state': 'Grant state does not allow this operation',
  'grant.expired': 'Grant has expired',
  'ticket.invalid': 'Ticket is invalid',
  'ticket.expired': 'Ticket has expired',
  'ticket.used': 'Ticket has already been used',
  'service.unavailable': 'Service is unavailable',
  'internal.error': 'Internal error',
};

export interface ProblemBody {
  type: string;
  title: string;
  status: number;
  detail?: string;
  instance: string;
  code: string;
  request_id: string;
  errors?: ValidationIssue[];
}

export interface ProblemSpec {
  status: number;
  code: string;
  title?: string;
  detail?: string;
  errors?: ValidationIssue[];
  headers?: Record<string, string>;
}

/** Internal control-flow error carrying a problem response specification. */
export class ProblemError extends Error {
  readonly status: number;
  readonly code: string;
  readonly title?: string;
  readonly detail?: string;
  readonly errors?: ValidationIssue[];
  readonly headers?: Record<string, string>;

  constructor(spec: ProblemSpec) {
    super(spec.detail ?? spec.title ?? spec.code);
    this.name = 'ProblemError';
    this.status = spec.status;
    this.code = spec.code;
    this.title = spec.title;
    this.detail = spec.detail;
    this.errors = spec.errors;
    this.headers = spec.headers;
  }
}

export function isProblemCode(value: unknown): value is string {
  return typeof value === 'string' && PROBLEM_CODE_PATTERN.test(value);
}

export function defaultTitle(code: string): string {
  const known = ERROR_TITLES[code];
  if (known) return known;
  const tail = code.split('.').pop() ?? code;
  const text = tail.replace(/_/g, ' ');
  return text.length > 0 ? text[0].toUpperCase() + text.slice(1) : 'Request failed';
}

export function buildProblem(error: ProblemError, requestId: string): ProblemBody {
  const body: ProblemBody = {
    type: `urn:feedstock:error:${error.code}`,
    title: error.title && error.title.length > 0 ? error.title : defaultTitle(error.code),
    status: error.status,
    instance: requestId,
    code: error.code,
    request_id: requestId,
  };
  if (error.detail !== undefined && error.detail.length > 0) body.detail = error.detail;
  if (error.errors !== undefined && error.errors.length > 0) {
    body.errors = error.errors.map((issue) => {
      const out: ValidationIssue = { field: issue.field, message: issue.message };
      if (issue.code !== undefined && issue.code.length > 0) out.code = issue.code;
      return out;
    });
  }
  return body;
}

/** Re-wrap an already-mapped problem body as a throwable ProblemError. */
export function problemToError(problem: ProblemBody): ProblemError {
  return new ProblemError({
    status: problem.status,
    code: problem.code,
    title: problem.title,
    detail: problem.detail,
    errors: problem.errors,
  });
}

export interface ParsedCenterProblem {
  code: string;
  status?: number;
  title?: string;
  detail?: string;
  errors?: ValidationIssue[];
}

const MAX_DETAIL = 2048;
const MAX_TITLE = 256;
const MAX_ERRORS = 100;

function clip(value: string, max: number): string {
  return value.length > max ? value.slice(0, max) : value;
}

/**
 * Defensively parse a center problem+json body. Only the fields that are safe to
 * forward are kept; malformed or oversized/unsafe shapes are dropped.
 */
export function parseProblemBody(raw: unknown): ParsedCenterProblem | null {
  if (typeof raw !== 'object' || raw === null || Array.isArray(raw)) return null;
  const rec = raw as Record<string, unknown>;
  if (!isProblemCode(rec.code)) return null;
  const parsed: ParsedCenterProblem = { code: rec.code };
  if (typeof rec.status === 'number' && Number.isInteger(rec.status) && rec.status >= 400 && rec.status <= 599) {
    parsed.status = rec.status;
  }
  if (typeof rec.title === 'string' && rec.title.length > 0) {
    parsed.title = clip(rec.title, MAX_TITLE);
  }
  if (typeof rec.detail === 'string' && rec.detail.length > 0) {
    parsed.detail = clip(rec.detail, MAX_DETAIL);
  }
  if (Array.isArray(rec.errors)) {
    const errors: ValidationIssue[] = [];
    for (const item of rec.errors) {
      if (errors.length >= MAX_ERRORS) break;
      if (typeof item !== 'object' || item === null || Array.isArray(item)) continue;
      const entry = item as Record<string, unknown>;
      if (typeof entry.field !== 'string' || entry.field.length === 0) continue;
      if (typeof entry.message !== 'string' || entry.message.length === 0) continue;
      const issue: ValidationIssue = {
        field: clip(entry.field, 512),
        message: clip(entry.message, 1024),
      };
      if (typeof entry.code === 'string' && entry.code.length > 0) issue.code = clip(entry.code, 128);
      errors.push(issue);
    }
    if (errors.length > 0) parsed.errors = errors;
  }
  return parsed;
}

function fallbackCode(status: number, kind: 'ingest' | 'redeem'): { code: string; status: number } {
  switch (status) {
    case 400:
      return { code: 'validation.failed', status: 400 };
    case 422:
      return { code: 'validation.failed', status: 422 };
    case 401:
      return { code: kind === 'redeem' ? 'ticket.invalid' : 'auth.token_invalid', status: 401 };
    case 403:
      return { code: 'access.denied', status: 403 };
    case 404:
      return { code: 'resource.not_found', status: 404 };
    case 409:
      return {
        code: kind === 'redeem' ? 'ticket.used' : 'connector.conflict',
        status: 409,
      };
    default:
      return { code: 'service.unavailable', status: 503 };
  }
}

/**
 * Convert a failed center call into a connector problem. A valid center problem
 * keeps its code, HTTP status (when usable), title, detail and errors, while
 * request_id/instance always identify the connector request.
 */
export function problemFromCenterError(
  centerBody: unknown,
  httpStatus: number,
  requestId: string,
  kind: 'ingest' | 'redeem' = 'ingest',
): ProblemBody {
  const parsed = parseProblemBody(centerBody);
  if (parsed) {
    const status =
      httpStatus >= 400 && httpStatus <= 599
        ? httpStatus
        : parsed.status !== undefined
          ? parsed.status
          : 503;
    const spec: ProblemSpec = {
      status,
      code: parsed.code,
      title: parsed.title ?? defaultTitle(parsed.code),
      detail: parsed.detail ?? `The center rejected the request with code ${parsed.code}.`,
    };
    if (parsed.errors) spec.errors = parsed.errors;
    return buildProblem(new ProblemError(spec), requestId);
  }
  const fallback = fallbackCode(httpStatus, kind);
  return buildProblem(
    new ProblemError({
      status: fallback.status,
      code: fallback.code,
      detail: `The center returned an unexpected response (HTTP ${httpStatus}).`,
    }),
    requestId,
  );
}

export function sendProblem(
  res: ServerResponse,
  problem: ProblemBody,
  extraHeaders: Record<string, string> = {},
): void {
  if (res.headersSent) {
    res.end();
    return;
  }
  const headers: Record<string, string> = {
    ...extraHeaders,
    'Content-Type': 'application/problem+json',
    'X-Request-Id': problem.request_id,
    'Cache-Control': 'no-store',
  };
  res.writeHead(problem.status, headers);
  res.end(JSON.stringify(problem));
}

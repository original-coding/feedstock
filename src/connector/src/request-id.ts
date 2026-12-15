// X-Request-Id handling: accept a caller-supplied safe id or generate one.

import { randomBytes } from 'node:crypto';
import type { IncomingMessage } from 'node:http';

export const REQUEST_ID_PATTERN = /^[A-Za-z0-9_.-]{1,128}$/;

export function generateRequestId(): string {
  return `req_${randomBytes(16).toString('hex')}`;
}

/** Use the incoming X-Request-Id if it matches the contract pattern; otherwise generate. */
export function resolveRequestId(value: string | string[] | undefined): string {
  if (typeof value === 'string' && REQUEST_ID_PATTERN.test(value)) return value;
  return generateRequestId();
}

export function requestIdFromRequest(req: IncomingMessage): string {
  return resolveRequestId(req.headers['x-request-id']);
}

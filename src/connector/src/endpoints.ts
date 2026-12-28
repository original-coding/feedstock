// Shared connector endpoint conventions.
// The file-content path is defined by the connector release, not by connector.json.
import { createHash } from 'node:crypto';

export const FETCH_CONTENT_PATH = '/v1/files/content';
export const CONNECTOR_DOMAIN_SUFFIX = 'feedstock-connector.internal';
export const DEFAULT_EXTERNAL_IP = '127.0.0.1';

/** Build the full file-content URL reported to the center from a configured origin. */
export function fetchUrlFromOrigin(origin: string): string {
  return `${origin}${FETCH_CONTENT_PATH}`;
}

/** Deterministic connector label: first 8 lowercase hex chars of SHA-256(connector_id). */
export function connectorDomainLabel(connectorId: string): string {
  return createHash('sha256').update(connectorId).digest('hex').slice(0, 8);
}

/** Deterministic private connector domain used by multi-node deployments. */
export function connectorDomainFor(connectorId: string): string {
  return `${connectorDomainLabel(connectorId)}.${CONNECTOR_DOMAIN_SUFFIX}`;
}

/** Whether host has the automatic connector-domain shape (8 hex label + reserved suffix). */
export function isConnectorDomainCandidate(host: string): boolean {
  const lower = host.toLowerCase();
  const suffix = `.${CONNECTOR_DOMAIN_SUFFIX}`;
  if (!lower.endsWith(suffix)) return false;
  const label = lower.slice(0, -suffix.length);
  return /^[0-9a-f]{8}$/.test(label);
}

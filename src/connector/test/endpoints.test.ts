import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  CONNECTOR_DOMAIN_SUFFIX,
  FETCH_CONTENT_PATH,
  connectorDomainFor,
  connectorDomainLabel,
  fetchUrlFromOrigin,
  isConnectorDomainCandidate,
} from '../src/endpoints';

test('endpoint conventions: fixed content path and reported fetch URL', () => {
  assert.equal(FETCH_CONTENT_PATH, '/v1/files/content');
  assert.equal(fetchUrlFromOrigin('https://127.0.0.1:9443'), 'https://127.0.0.1:9443/v1/files/content');
  assert.equal(fetchUrlFromOrigin('https://[::1]:9443'), 'https://[::1]:9443/v1/files/content');
});

test('connector automatic domain is deterministic and derived from connector_id', () => {
  const id = '11111111-2222-4333-8444-555555555555';
  assert.equal(connectorDomainLabel(id), 'cf4c4732');
  assert.equal(connectorDomainFor(id), `cf4c4732.${CONNECTOR_DOMAIN_SUFFIX}`);
  assert.equal(connectorDomainFor(id), 'cf4c4732.feedstock-connector.internal');
  // Stable across calls and independent of casing only for the domain label shape.
  assert.equal(connectorDomainFor(id), connectorDomainFor(id));
  assert.equal(connectorDomainLabel('00000000-0000-4000-8000-000000000000'), 'db8055e0');
});

test('automatic-domain candidate check accepts only 8 hex labels in the reserved suffix', () => {
  assert.equal(isConnectorDomainCandidate('cf4c4732.feedstock-connector.internal'), true);
  assert.equal(isConnectorDomainCandidate('CF4C4732.FEEDSTOCK-CONNECTOR.INTERNAL'), true);
  assert.equal(isConnectorDomainCandidate('cf4c473.feedstock-connector.internal'), false);
  assert.equal(isConnectorDomainCandidate('zzzzzzzz.feedstock-connector.internal'), false);
  assert.equal(isConnectorDomainCandidate('cf4c4732.example.test'), false);
  assert.equal(isConnectorDomainCandidate('connector.feedstock-connector.internal'), false);
});

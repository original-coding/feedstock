import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { projectKey } from '../src/canonical';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { headerValue } from './helpers/https-client';
import { startStack, type Stack } from './helpers/stack';
import { makeTempDir, removeDir } from './helpers/tmp';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('certs-ingest-concurrency-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

function currentHash(stack: Stack, name: string): string | null {
  const p = join(stack.storageDir, 'current', `${projectKey(name)}.json`);
  return existsSync(p) ? JSON.parse(readFileSync(p, 'utf8')).snapshot_hash : null;
}

async function waitFor(predicate: () => boolean, timeoutMs = 2000): Promise<void> {
  const start = Date.now();
  while (!predicate()) {
    if (Date.now() - start > timeoutMs) throw new Error('timed out waiting for condition');
    await new Promise((resolvePromise) => setTimeout(resolvePromise, 5));
  }
}

test('same project: an in-flight ingest makes a concurrent submission fail fast with 409 connector.conflict', async () => {
  const stack = await startStack({ certs });
  try {
    stack.center.setIngestDelay(300);
    const first = stack.snapshot({ name: 'serial', tags: [] }, [
      { path: 'a.md', content: 'A1', summary: 'A1', classification: 'L1' },
    ]);
    const firstPromise = stack.ingest(first.request, { headers: { 'X-Request-Id': 'req-first-ingest' } });
    // Wait until the first request is inside the center call (project lock held, current not switched yet).
    await waitFor(() => stack.center.ingestRequests().length === 1);
    assert.equal(
      existsSync(join(stack.storageDir, 'locks')),
      false,
      'the in-process project lock must not create a storage/locks/ layout',
    );
    assert.equal(currentHash(stack, 'serial'), null, 'current must not switch before the center acknowledges');
    assert.deepEqual(
      JSON.parse(readFileSync(join(stack.storageDir, 'pending', `${projectKey('serial')}.json`), 'utf8')),
      { snapshot_hash: stack.center.ingestRequests()[0].json.snapshot_hash, phase: 'prepared' },
    );

    const second = stack.snapshot({ name: 'serial', tags: [] }, [
      { path: 'a.md', content: 'A2', summary: 'A2', classification: 'L1' },
    ]);
    const startedAt = Date.now();
    const conflict = await stack.ingest(second.request, { headers: { 'X-Request-Id': 'req-conflict' } });
    const elapsed = Date.now() - startedAt;
    assert.equal(conflict.status, 409, conflict.text);
    assert.equal(headerValue(conflict.headers, 'content-type'), 'application/problem+json');
    assert.equal(conflict.json.code, 'connector.conflict');
    assert.equal(conflict.json.request_id, 'req-conflict');
    assert.equal(headerValue(conflict.headers, 'retry-after'), '1');
    assert.ok(elapsed < 200, `conflict should return immediately, took ${elapsed}ms`);

    const firstResult = await firstPromise;
    assert.equal(firstResult.status, 200, firstResult.text);
    assert.equal(firstResult.json.status, 'created');
    assert.equal(currentHash(stack, 'serial'), firstResult.json.snapshot_hash);
    assert.equal(stack.center.ingestRequests().length, 1, 'the conflicting request never reached the center');

    // The lock is released: a retry after completion is accepted and reports unchanged.
    const retry = await stack.ingest(first.request);
    assert.equal(retry.status, 200, retry.text);
    assert.equal(retry.json.status, 'unchanged');
    assert.equal(stack.center.ingestRequests().length, 2);

    // A later update still works.
    const update = stack.snapshot({ name: 'serial', tags: [] }, [
      { path: 'a.md', content: 'A3', summary: 'A3', classification: 'L1' },
    ]);
    const updated = await stack.ingest(update.request);
    assert.equal(updated.status, 200, updated.text);
    assert.equal(updated.json.status, 'updated');
  } finally {
    await stack.cleanup();
  }
});

test('different projects ingest in parallel (different project locks do not serialize each other)', async () => {
  const stack = await startStack({ certs });
  try {
    stack.center.setIngestDelay(350);
    const alpha = stack.snapshot({ name: 'alpha', tags: [] }, [
      { path: 'a.md', content: 'alpha', summary: 'A', classification: 'L1' },
    ]);
    const beta = stack.snapshot({ name: 'beta', tags: [] }, [
      { path: 'b.md', content: 'beta', summary: 'B', classification: 'L2' },
    ]);
    const [ra, rb] = await Promise.all([stack.ingest(alpha.request), stack.ingest(beta.request)]);
    assert.equal(ra.status, 200, ra.text);
    assert.equal(rb.status, 200, rb.text);
    assert.equal(ra.json.status, 'created');
    assert.equal(rb.json.status, 'created');
    assert.equal(
      stack.center.maxConcurrentIngest >= 2,
      true,
      `parallel ingests should overlap at the center handler; max concurrent=${stack.center.maxConcurrentIngest}`,
    );
    assert.equal(currentHash(stack, 'alpha'), ra.json.snapshot_hash);
    assert.equal(currentHash(stack, 'beta'), rb.json.snapshot_hash);
    assert.equal(stack.center.ingestRequests().length, 2);
  } finally {
    await stack.cleanup();
  }
});

test('a failed ingest releases the project lock so the retry is not blocked', async () => {
  const stack = await startStack({ certs });
  try {
    stack.center.failNextIngest({ kind: 'destroy' });
    const first = stack.snapshot({ name: 'retry-lock', tags: [] }, [
      { path: 'a.md', content: 'A', summary: 'A', classification: 'L1' },
    ]);
    const failed = await stack.ingest(first.request);
    assert.equal(failed.status, 503, failed.text);
    const retried = await stack.ingest(first.request);
    assert.equal(retried.status, 200, retried.text);
    assert.equal(retried.json.status, 'created');
    assert.equal(stack.center.ingestRequests().length, 2);
  } finally {
    await stack.cleanup();
  }
});

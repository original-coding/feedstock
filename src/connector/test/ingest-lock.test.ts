import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, mkdirSync, utimesSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { projectKey } from '../src/canonical';
import { CenterClient } from '../src/center-client';
import { IngestService } from '../src/ingest';
import { Logger } from '../src/logger';
import { ProblemError } from '../src/problem';
import { Storage } from '../src/storage';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { startStack, TEST_CREDENTIAL, TEST_PAT, type Stack } from './helpers/stack';
import { makeTempDir, removeDir } from './helpers/tmp';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('certs-ingest-lock-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

function sleep(ms: number): Promise<void> {
  return new Promise((resolvePromise) => setTimeout(resolvePromise, ms));
}

async function waitFor(predicate: () => boolean, timeoutMs = 4000, label = 'condition'): Promise<void> {
  const start = Date.now();
  while (!predicate()) {
    if (Date.now() - start > timeoutMs) throw new Error(`timed out waiting for ${label}`);
    await sleep(10);
  }
}

/** Build an IngestService with its own Storage/CenterClient objects (simulates another process). */
function makeService(stack: Stack): IngestService {
  const storage = new Storage(stack.storageDir);
  const center = new CenterClient({
    centerUrl: stack.config.center_url,
    caCertFile: stack.config.ca_cert_file,
    credential: TEST_CREDENTIAL,
  });
  const logger = new Logger(() => undefined);
  return new IngestService({ storage, center, logger });
}

function lockDirOf(stack: Stack, projectName: string): string {
  return join(stack.storageDir, 'locks', projectKey(projectName));
}

test('cross-instance project lock: a second IngestService gets 409 connector.conflict with Retry-After and never reaches the center', async () => {
  const stack = await startStack({ certs, autoStart: false });
  try {
    const serviceA = makeService(stack);
    const serviceB = makeService(stack);
    stack.center.setIngestDelay(300);
    const first = stack.snapshot({ name: 'lock-shared', tags: [] }, [
      { path: 'a.md', content: 'A1', summary: 'A1', classification: 'L1' },
    ]);
    const firstPromise = serviceA.ingest(JSON.stringify(first.request), TEST_PAT, 'req-lock-a');
    await waitFor(() => stack.center.ingestRequests().length === 1, 4000, 'first ingest to reach the center');
    assert.equal(existsSync(lockDirOf(stack, 'lock-shared')), true, 'lock directory is held while ingesting');

    const second = stack.snapshot({ name: 'lock-shared', tags: [] }, [
      { path: 'a.md', content: 'A2', summary: 'A2', classification: 'L1' },
    ]);
    const startedAt = Date.now();
    await assert.rejects(
      serviceB.ingest(JSON.stringify(second.request), TEST_PAT, 'req-lock-b'),
      (err: unknown) => {
        assert.ok(err instanceof ProblemError, `expected ProblemError, got ${String(err)}`);
        assert.equal(err.status, 409);
        assert.equal(err.code, 'connector.conflict');
        assert.equal(err.headers?.['Retry-After'], '1');
        return true;
      },
    );
    assert.ok(Date.now() - startedAt < 200, 'conflict must fail fast without waiting for the in-flight ingest');
    assert.equal(stack.center.ingestRequests().length, 1, 'the conflicting direct ingest must not reach the center');

    const firstResult = await firstPromise;
    assert.equal(firstResult.status, 'created');
    assert.equal(existsSync(lockDirOf(stack, 'lock-shared')), false, 'lock is released after the ingest completes');

    // A later ingest through the other instance is accepted and reported unchanged.
    const retry = await serviceB.ingest(JSON.stringify(first.request), TEST_PAT, 'req-lock-retry');
    assert.equal(retry.status, 'unchanged');
    assert.equal(stack.center.ingestRequests().length, 2);
    assert.equal(existsSync(lockDirOf(stack, 'lock-shared')), false, 'lock is released after the retry');
  } finally {
    await stack.cleanup();
  }
});

test('cross-instance project lock: different projects still ingest in parallel', async () => {
  const stack = await startStack({ certs, autoStart: false });
  try {
    const serviceA = makeService(stack);
    const serviceB = makeService(stack);
    stack.center.setIngestDelay(300);
    const alpha = stack.snapshot({ name: 'lock-alpha', tags: [] }, [
      { path: 'a.md', content: 'alpha', summary: 'A', classification: 'L1' },
    ]);
    const beta = stack.snapshot({ name: 'lock-beta', tags: [] }, [
      { path: 'b.md', content: 'beta', summary: 'B', classification: 'L2' },
    ]);
    const startedAt = Date.now();
    const [ra, rb] = await Promise.all([
      serviceA.ingest(JSON.stringify(alpha.request), TEST_PAT, 'req-alpha'),
      serviceB.ingest(JSON.stringify(beta.request), TEST_PAT, 'req-beta'),
    ]);
    const elapsed = Date.now() - startedAt;
    assert.equal(ra.status, 'created');
    assert.equal(rb.status, 'created');
    assert.ok(elapsed < 550, `parallel ingests should overlap; took ${elapsed}ms (serial would be >= 600ms)`);
    assert.equal(stack.center.ingestRequests().length, 2);
    assert.equal(existsSync(lockDirOf(stack, 'lock-alpha')), false);
    assert.equal(existsSync(lockDirOf(stack, 'lock-beta')), false);
  } finally {
    await stack.cleanup();
  }
});

test('cross-instance project lock: an abandoned (older than lease) lock is reclaimed and the ingest succeeds', async () => {
  const stack = await startStack({ certs, autoStart: false });
  try {
    const service = makeService(stack);
    const key = projectKey('lock-stale');
    const lockDir = lockDirOf(stack, 'lock-stale');
    mkdirSync(lockDir, { recursive: true });
    writeFileSync(join(lockDir, 'owner'), 'crashed-process-token\n');
    const old = new Date(Date.now() - 5 * 60_000);
    utimesSync(lockDir, old, old);

    const snap = stack.snapshot({ name: 'lock-stale', tags: [] }, [
      { path: 'a.md', content: 'stale', summary: 'A', classification: 'L1' },
    ]);
    const result = await service.ingest(JSON.stringify(snap.request), TEST_PAT, 'req-stale');
    assert.equal(result.status, 'created');
    assert.equal(existsSync(lockDir), false, 'reclaimed lock is released after the ingest');
    assert.equal(existsSync(join(stack.storageDir, 'locks', `${key}.stale`)), false);
  } finally {
    await stack.cleanup();
  }
});

test('cross-instance project lock: a failed ingest releases the lock for a retry', async () => {
  const stack = await startStack({ certs, autoStart: false });
  try {
    const service = makeService(stack);
    stack.center.failNextIngest({ kind: 'destroy' });
    const snap = stack.snapshot({ name: 'lock-retry', tags: [] }, [
      { path: 'a.md', content: 'retry', summary: 'A', classification: 'L1' },
    ]);
    await assert.rejects(
      service.ingest(JSON.stringify(snap.request), TEST_PAT, 'req-fail'),
      (err: unknown) => {
        assert.ok(err instanceof ProblemError);
        assert.equal(err.status, 503);
        return true;
      },
    );
    assert.equal(existsSync(lockDirOf(stack, 'lock-retry')), false, 'failed ingest must release the lock');
    const retried = await service.ingest(JSON.stringify(snap.request), TEST_PAT, 'req-retry');
    assert.equal(retried.status, 'created');
    assert.equal(existsSync(lockDirOf(stack, 'lock-retry')), false);
  } finally {
    await stack.cleanup();
  }
});

test('storage lock lease: an active holder refreshes the lease; a stale lease is reclaimable after release', async () => {
  const stack = await startStack({ certs, autoStart: false });
  try {
    const storageA = new Storage(stack.storageDir);
    const storageB = new Storage(stack.storageDir);
    const key = projectKey('lease-refresh');
    const held = await storageA.acquireProjectLock(key, { leaseMs: 150 });
    assert.ok(held, 'first acquire should succeed');
    await sleep(320);
    assert.equal(await storageB.acquireProjectLock(key, { leaseMs: 150 }), null, 'refreshed lease must still be held');
    await held.release();
    const again = await storageB.acquireProjectLock(key, { leaseMs: 150 });
    assert.ok(again, 'released lock should be acquirable');
    await again!.release();
    assert.equal(existsSync(storageA.lockPath(key)), false);
  } finally {
    await stack.cleanup();
  }
});

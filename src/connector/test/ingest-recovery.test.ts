import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import {
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  writeFileSync,
} from 'node:fs';
import { join } from 'node:path';
import { projectKey } from '../src/canonical';
import type { PendingState, SnapshotManifest } from '../src/types';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { startStack, sha256, type Stack } from './helpers/stack';
import { makeTempDir, removeDir } from './helpers/tmp';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('certs-ingest-recovery-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

function currentHash(stack: Stack, name: string): string | null {
  const p = join(stack.storageDir, 'current', `${projectKey(name)}.json`);
  return existsSync(p) ? JSON.parse(readFileSync(p, 'utf8')).snapshot_hash : null;
}

function pending(stack: Stack, name: string): PendingState | null {
  const p = join(stack.storageDir, 'pending', `${projectKey(name)}.json`);
  return existsSync(p) ? JSON.parse(readFileSync(p, 'utf8')) : null;
}

function manifestNames(stack: Stack, name: string): string[] {
  const dir = join(stack.storageDir, 'manifests', projectKey(name));
  return existsSync(dir) ? readdirSync(dir).sort() : [];
}

function readManifest(stack: Stack, name: string, hash: string): SnapshotManifest {
  return JSON.parse(
    readFileSync(join(stack.storageDir, 'manifests', projectKey(name), `${hash}.json`), 'utf8'),
  );
}

function writeManualArtifacts(
  stack: Stack,
  name: string,
  snapshotHash: string,
  contentHash: string,
): SnapshotManifest {
  const key = projectKey(name);
  const dir = join(stack.storageDir, 'manifests', key);
  mkdirSync(dir, { recursive: true });
  const manifest: SnapshotManifest = {
    schema_version: '1',
    snapshot_hash_algorithm: 'sha256-jcs-v1',
    snapshot_hash: snapshotHash,
    project: { name, summary: 'manual manifest', tags: [] },
    files: [{ path: 'manual.md', content_hash: contentHash, summary: 'manual', classification: 'L1' }],
  };
  writeFileSync(join(dir, `${snapshotHash}.json`), JSON.stringify(manifest, null, 2) + '\n');
  return manifest;
}

test('crash after center acknowledgement before current switch: restart recovers the snapshot without resubmitting', async () => {
  let hookCalls = 0;
  const stack = await startStack({
    certs,
    hooks: {
      beforeCurrentSwitch: () => {
        hookCalls += 1;
        if (hookCalls === 2) throw new Error('simulated crash before current switch');
      },
    },
  });
  try {
    // First ingest commits normally.
    const first = stack.snapshot({ name: 'crash', tags: [] }, [
      { path: 'a.md', content: 'A-old', summary: 'A old', classification: 'L1' },
    ]);
    const r1 = await stack.ingest(first.request);
    assert.equal(r1.status, 200, r1.text);
    const hashOld = r1.json.snapshot_hash as string;
    const centerPid = r1.json.project_id;

    // Second ingest: the center acknowledges, manifest + pending(submitted) are written,
    // then the process "crashes" before current switches.
    const second = stack.snapshot({ name: 'crash', tags: [] }, [
      { path: 'a.md', content: 'A-new', summary: 'A new', classification: 'L1' },
    ]);
    const r2 = await stack.ingest(second.request);
    assert.equal(r2.status, 500, r2.text);
    assert.equal(r2.json.code, 'internal.error');
    assert.equal(hookCalls, 2);
    const hashNew = stack.center.projects.get('crash')!.snapshot_hash;
    assert.notEqual(hashNew, hashOld);
    // Pre-restart state: current still the old snapshot; pending=submitted; manifest exists.
    assert.equal(currentHash(stack, 'crash'), hashOld);
    assert.deepEqual(pending(stack, 'crash'), { snapshot_hash: hashNew, phase: 'submitted' });
    assert.ok(manifestNames(stack, 'crash').includes(`${hashNew}.json`));
    assert.equal(stack.center.ingestRequests().length, 2);

    // Simulate a half-written temp file left behind by the crash, then restart the connector.
    writeFileSync(join(stack.storageDir, 'tmp', 'leftover.tmp'), 'partial');
    await stack.restartConnector();

    // Startup recovery switches current to the submitted manifest and removes pending/tmp.
    assert.equal(currentHash(stack, 'crash'), hashNew);
    assert.equal(pending(stack, 'crash'), null);
    assert.deepEqual(readdirSync(join(stack.storageDir, 'tmp')), []);
    assert.deepEqual(manifestNames(stack, 'crash'), [hashOld, hashNew].sort().map((h) => `${h}.json`));
    assert.equal(readManifest(stack, 'crash', hashNew).files[0].content_hash, sha256('A-new'));
    assert.equal(stack.center.ingestRequests().length, 2, 'restart recovery does not resubmit to the center');

    // The recovered current snapshot is immediately fetchable using the redeemed ticket.
    const fileId = stack.center.projects.get('crash')!.current.get('a.md')!.file_id;
    const ticket = 'fst_recovery_ticket_0123456789abcdef';
    stack.center.registerTicket({
      ticket,
      file_id: fileId,
      project_name: 'crash',
      path: 'a.md',
      content_hash: sha256('A-new'),
      project_id: centerPid,
    });
    const fetched = await stack.fetch(fileId, ticket);
    assert.equal(fetched.status, 200, fetched.text);
    assert.equal(fetched.text, 'A-new');
  } finally {
    await stack.cleanup();
  }
});

test('startup recovery: submitted pending switches current and cleans tmp; prepared pending is discarded', async () => {
  const stack = await startStack({ certs, autoStart: false });
  try {
    const key = projectKey('recover-start');
    const hashA = 'a'.repeat(64);
    const hashB = 'b'.repeat(64);
    const hashC = 'c'.repeat(64);
    const contentA = sha256('manual-a');
    const contentB = sha256('manual-b');

    // Committed state: A is current. B has a manifest + submitted pending. C is prepared only.
    writeManualArtifacts(stack, 'recover-start', hashA, contentA);
    writeManualArtifacts(stack, 'recover-start', hashB, contentB);
    writeFileSync(
      join(stack.storageDir, 'current', `${key}.json`),
      JSON.stringify({ snapshot_hash: hashA }) + '\n',
    );
    writeFileSync(
      join(stack.storageDir, 'pending', `${key}.json`),
      JSON.stringify({ snapshot_hash: hashB, phase: 'submitted' }) + '\n',
    );
    const otherKey = projectKey('prepared-only');
    writeFileSync(
      join(stack.storageDir, 'pending', `${otherKey}.json`),
      JSON.stringify({ snapshot_hash: hashC, phase: 'prepared' }) + '\n',
    );
    const corruptKey = projectKey('corrupt-pending');
    writeFileSync(join(stack.storageDir, 'pending', `${corruptKey}.json`), '{broken');
    mkdirSync(join(stack.storageDir, 'tmp'), { recursive: true });
    writeFileSync(join(stack.storageDir, 'tmp', 'half.tmp'), 'partial');

    await stack.startConnector();
    assert.equal(currentHash(stack, 'recover-start'), hashB);
    assert.equal(pending(stack, 'recover-start'), null);
    assert.equal(pending(stack, 'prepared-only'), null);
    assert.equal(pending(stack, 'corrupt-pending'), null);
    assert.deepEqual(readdirSync(join(stack.storageDir, 'tmp')), []);
    // History retained: both A and B manifests still exist.
    assert.deepEqual(manifestNames(stack, 'recover-start'), [`${hashA}.json`, `${hashB}.json`].sort());
    // Recovery was logged without sensitive values.
    const recoveryLog = stack.logRecords().find((r) => r.msg === 'storage recovery completed');
    assert.ok(recoveryLog);
    assert.equal(recoveryLog.tmp_entries_removed, 1);
    assert.equal(recoveryLog.recovered_projects, 1);
    assert.equal(recoveryLog.discarded_pending, 2);
  } finally {
    await stack.cleanup();
  }
});

test('startup recovery: submitted pending without a manifest is discarded and the connector still starts', async () => {
  const stack = await startStack({ certs, autoStart: false });
  try {
    const key = projectKey('missing-manifest');
    const hashA = 'd'.repeat(64);
    const hashB = 'e'.repeat(64);
    writeManualArtifacts(stack, 'missing-manifest', hashA, sha256('m-a'));
    writeFileSync(
      join(stack.storageDir, 'current', `${key}.json`),
      JSON.stringify({ snapshot_hash: hashA }) + '\n',
    );
    // Submitted pending whose manifest never made it to disk.
    writeFileSync(
      join(stack.storageDir, 'pending', `${key}.json`),
      JSON.stringify({ snapshot_hash: hashB, phase: 'submitted' }) + '\n',
    );

    await stack.startConnector();
    assert.equal(currentHash(stack, 'missing-manifest'), hashA);
    assert.equal(pending(stack, 'missing-manifest'), null);
    assert.deepEqual(manifestNames(stack, 'missing-manifest'), [`${hashA}.json`]);
    // The connector is serving: a heartbeat reaches the center and a fresh ingest works.
    const { request } = stack.snapshot({ name: 'after-recovery', tags: [] }, [
      { path: 'x.md', content: 'X', summary: 'X', classification: 'L1' },
    ]);
    const res = await stack.ingest(request);
    assert.equal(res.status, 200, res.text);
    assert.equal(res.json.status, 'created');
  } finally {
    await stack.cleanup();
  }
});

test('atomic current switching: concurrent readers never observe a missing/partial current pointer or manifest', async () => {
  const stack = await startStack({ certs });
  try {
    const initial = stack.snapshot({ name: 'atomic', tags: [] }, [
      { path: 'a.md', content: 'v0', summary: 'v0', classification: 'L1' },
    ]);
    const r0 = await stack.ingest(initial.request);
    assert.equal(r0.status, 200, r0.text);
    const seen = new Set<string>([r0.json.snapshot_hash]);
    const key = projectKey('atomic');
    const currentPath = join(stack.storageDir, 'current', `${key}.json`);
    const errors: string[] = [];
    let reading = true;
    const reader = (async () => {
      while (reading) {
        try {
          const raw = readFileSync(currentPath, 'utf8');
          const parsed = JSON.parse(raw);
          if (typeof parsed.snapshot_hash !== 'string' || !/^[a-f0-9]{64}$/.test(parsed.snapshot_hash)) {
            errors.push(`invalid current pointer: ${raw}`);
          } else {
            const manifestPath = join(stack.storageDir, 'manifests', key, `${parsed.snapshot_hash}.json`);
            if (!existsSync(manifestPath)) errors.push(`current points to missing manifest ${parsed.snapshot_hash}`);
            else JSON.parse(readFileSync(manifestPath, 'utf8'));
            seen.add(parsed.snapshot_hash);
          }
        } catch (err) {
          errors.push(String(err));
        }
        await new Promise((resolvePromise) => setTimeout(resolvePromise, 1));
      }
    })();

    for (let i = 1; i <= 6; i += 1) {
      const next = stack.snapshot({ name: 'atomic', tags: [] }, [
        { path: 'a.md', content: `v${i}`, summary: `v${i}`, classification: 'L1' },
      ]);
      const r = await stack.ingest(next.request);
      assert.equal(r.status, 200, r.text);
      assert.notEqual(r.json.status, 'unchanged');
      seen.add(r.json.snapshot_hash);
      assert.equal(pending(stack, 'atomic'), null);
      // No temp files linger after each atomic switch.
      assert.deepEqual(readdirSync(join(stack.storageDir, 'tmp')), []);
    }
    reading = false;
    await reader;

    const finalHash = currentHash(stack, 'atomic');
    assert.ok(finalHash);
    assert.equal(seen.size, 7, 'reader observed initial + 6 updated snapshots');
    assert.ok(seen.has(finalHash!));
    assert.deepEqual(errors, [], 'reader must never see a partial/inconsistent current pointer or manifest');
    assert.equal(manifestNames(stack, 'atomic').length, 7);
    // Every manifest the reader observed is retained.
    for (const hash of seen) {
      assert.ok(manifestNames(stack, 'atomic').includes(`${hash}.json`));
    }
  } finally {
    await stack.cleanup();
  }
});

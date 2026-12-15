import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import {
  canonicalSnapshot,
  jcs,
  projectKey,
  sha256Hex,
  snapshotHash,
} from '../src/canonical';
import type { CanonicalFile, CanonicalProject, CanonicalSnapshot } from '../src/types';

interface Vector {
  id: string;
  input: {
    project: { name: string; summary: string; tags: string[] };
    files: Array<{ path: string; content_hash: string; summary: string; classification: string }>;
  };
  canonical_snapshot: CanonicalSnapshot;
  canonical_json: string;
  snapshot_hash: string;
}

const fixturePath = resolve(__dirname, '../../../spec/fixtures/snapshot-hash-v1.json');
const fixture = JSON.parse(readFileSync(fixturePath, 'utf8')) as { algorithm: string; vectors: Vector[] };

test('contract fixture: algorithm id and both vectors are present', () => {
  assert.equal(fixture.algorithm, 'sha256-jcs-v1');
  assert.deepEqual(
    fixture.vectors.map((v) => v.id),
    ['snapshot-v1-alpha', 'snapshot-v1-cn'],
  );
});

for (const vector of fixture.vectors) {
  test(`fixed vector ${vector.id}: canonical snapshot, canonical JSON and hash match the contract`, () => {
    const canonical = canonicalSnapshot(vector.input.project, vector.input.files as never);
    assert.deepEqual(canonical, vector.canonical_snapshot);
    assert.equal(jcs(canonical), vector.canonical_json);
    assert.equal(snapshotHash(canonical), vector.snapshot_hash);
    // Independent cross-check: expected hash is the SHA-256 of the contract's canonical JSON.
    const independent = createHash('sha256').update(Buffer.from(vector.canonical_json, 'utf8')).digest('hex');
    assert.equal(independent, vector.snapshot_hash);
  });

  test(`fixed vector ${vector.id}: tags and files in any input order hash identically`, () => {
    const project = {
      ...vector.input.project,
      tags: [...vector.input.project.tags].reverse(),
    };
    const files = [...vector.input.files].reverse();
    const canonical = canonicalSnapshot(project, files as never);
    assert.equal(jcs(canonical), vector.canonical_json);
    assert.equal(snapshotHash(canonical), vector.snapshot_hash);
  });
}

test('tags are sorted by UTF-8 bytes, not UTF-16 code units', () => {
  // U+E000 is ee 80 80 in UTF-8, U+1F600 is f0 9f 98 80. UTF-8 puts U+E000 first,
  // while UTF-16 code units (0xE000 vs 0xD83D) put the emoji first.
  const canonical = canonicalSnapshot(
    { name: 'p', summary: 's', tags: ['😀', '\uE000', 'a'] },
    [],
  );
  assert.deepEqual(canonical.project.tags, ['a', '\uE000', '😀']);
  assert.deepEqual(
    [...canonical.project.tags].sort(),
    ['a', '😀', '\uE000'],
    'sanity: default JS sort would give a different order',
  );
});

test('files are sorted by path UTF-8 bytes and duplicate tags are preserved', () => {
  const files: CanonicalFile[] = [
    { path: 'b.txt', content_hash: 'a'.repeat(64), summary: 'B', classification: 'L2' },
    { path: 'a.txt', content_hash: 'b'.repeat(64), summary: 'A', classification: 'L1' },
    { path: '中.txt', content_hash: 'c'.repeat(64), summary: 'C', classification: 'L1' },
  ];
  const canonical = canonicalSnapshot(
    { name: 'p', summary: 's', tags: ['x', 'a', 'x'] },
    files,
  );
  assert.deepEqual(canonical.files.map((f) => f.path), ['a.txt', 'b.txt', '中.txt']);
  assert.deepEqual(canonical.project.tags, ['a', 'x', 'x']);
});

test('hash does not depend on request metadata or original JSON formatting', () => {
  const project: CanonicalProject = { name: 'p', summary: 's', tags: ['b', 'a'] };
  const files: CanonicalFile[] = [
    { path: 'z.md', content_hash: 'f'.repeat(64), summary: 'Z', classification: 'L1' },
    { path: 'a.md', content_hash: '0'.repeat(64), summary: 'A', classification: 'L2' },
  ];
  const base = snapshotHash(canonicalSnapshot(project, files));
  const reordered = snapshotHash(
    canonicalSnapshot({ ...project, tags: ['a', 'b'] }, [...files].reverse()),
  );
  assert.equal(base, reordered);
  // The hash is over the canonical form, which never contains request/transport fields.
  const canonicalJson = jcs(canonicalSnapshot(project, files));
  assert.ok(!canonicalJson.includes('request_id'));
  assert.ok(!canonicalJson.includes('timestamp'));
  assert.equal(base, sha256Hex(Buffer.from(canonicalJson, 'utf8')));
});

test('jcs sorts object keys by UTF-16 code units and follows JSON string escaping', () => {
  assert.equal(jcs({ b: 1, a: 2, A: 3 }), '{"A":3,"a":2,"b":1}');
  assert.equal(jcs({ '\uE000': 1, '😀': 2 }), '{"😀":2,"\uE000":1}');
  assert.equal(jcs([1, 'x', null, true, false]), '[1,"x",null,true,false]');
  assert.equal(jcs('a"b\\c\n\u0000'), '"a\\"b\\\\c\\n\\u0000"');
  assert.equal(jcs({ z: [3, { y: 'é', x: '中' }], a: {} }), '{"a":{},"z":[3,{"x":"中","y":"é"}]}');
  // Non-ASCII text is emitted as UTF-8, not escaped.
  assert.equal(jcs({ name: '运营周会' }), '{"name":"运营周会"}');
});

test('projectKey is the lowercase hex SHA-256 of the UTF-8 project name', () => {
  const expected = createHash('sha256').update(Buffer.from('运营周会', 'utf8')).digest('hex');
  assert.equal(projectKey('运营周会'), expected);
  assert.match(projectKey('alpha'), /^[a-f0-9]{64}$/);
  assert.notEqual(projectKey('alpha'), projectKey('alpha '));
});

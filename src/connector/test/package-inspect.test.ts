// Package content guards: reject tests, dependencies, repository sources and secret material.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { forbiddenPackageViolations } from '../scripts/package.mjs';

test('forbiddenPackageViolations accepts only distributable runtime, dist, docs and entry files', () => {
  const allowed = [
    'bin/feedstock-connector',
    'bin/feedstock-connector.cjs',
    'feedstock-connector.cmd',
    'feedstock-connector.ps1',
    'runtime/bin/node',
    'runtime/node.exe',
    'runtime/LICENSE',
    'dist/cli.js',
    'dist/server.js',
    'docs/connector.md',
    'docs/connector-setup.md',
    'config.example.json',
    'README.md',
    'BUILD-INFO.json',
  ];
  assert.deepEqual(forbiddenPackageViolations(allowed), []);
});

test('forbiddenPackageViolations rejects bundled agent skills', () => {
  for (const entry of [
    'skills/',
    'skills/feedstock-data-governance/SKILL.md',
    'skills/feedstock-retrieval/SKILL.md',
    'dist/skills/feedstock-data-governance/SKILL.md',
  ]) {
    const violations = forbiddenPackageViolations([entry]);
    assert.ok(violations.length >= 1, `expected a violation for ${entry}`);
    assert.ok(
      violations.some((violation) => /skill/i.test(violation)),
      `expected a skills violation for ${entry}: [${violations.join('; ')}]`,
    );
  }
});

test('forbiddenPackageViolations flags node_modules, tests, sources, secrets and VCS metadata', () => {
  const cases: Array<[string, RegExp]> = [
    ['node_modules/typescript/index.js', /node_modules/i],
    ['dist/node_modules/foo.js', /node_modules/i],
    ['test/setup.test.ts', /test/i],
    ['tests/connector/README.md', /test/i],
    ['dist/cli.test.js', /test/i],
    ['src/connector/cli.ts', /source|TypeScript/i],
    ['package-lock.json', /lockfile/i],
    ['.git/config', /VCS/i],
    ['.env', /secret/i],
    ['secrets/pat.txt', /secret/i],
    ['runtime/ca.crt', /certificate|secret/i],
    ['runtime/tls.key', /private key|secret/i],
    ['tmp/cache.bin', /temporary/i],
  ];
  for (const [entry, pattern] of cases) {
    const violations = forbiddenPackageViolations([entry]);
    assert.ok(violations.length >= 1, `expected a violation for ${entry}`);
    assert.ok(
      violations.some((violation) => pattern.test(violation)),
      `expected ${pattern} in [${violations.join('; ')}] for ${entry}`,
    );
  }
});

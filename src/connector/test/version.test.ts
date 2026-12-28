import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { CONNECTOR_ROOT } from './helpers/tmp';
import { COMMIT, COMMIT_SHORT, PROJECT_VERSION, RELEASE_VERSION, VERSION } from '../src/version';

test('generated connector version follows package.json and review commit', () => {
  const pkg = JSON.parse(readFileSync(join(CONNECTOR_ROOT, 'package.json'), 'utf8')) as { version: string };
  assert.equal(VERSION, pkg.version);
  assert.match(COMMIT, /^[0-9a-f]{40}$/);
  assert.equal(COMMIT_SHORT, COMMIT.slice(0, 9));
  assert.equal(RELEASE_VERSION, `${VERSION}-${COMMIT_SHORT}`);
  assert.match(PROJECT_VERSION, /^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$/);
});

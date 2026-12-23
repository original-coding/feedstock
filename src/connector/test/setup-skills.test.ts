// Setup no longer installs bundled agent skills; upgrades drop the legacy <install-dir>/skills directory.

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { makeTempDir, removeDir } from './helpers/tmp';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { getFreePort } from './helpers/stack';
import { baseSetupArgs, caFingerprintOf, runSetupWithIo, startFakeCenter, writePatFile } from './helpers/setup-testkit';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('setup-cert-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

test('setup does not install bundled skills and removes a legacy <install-dir>/skills directory', async () => {
  const center = await startFakeCenter(certs);
  const dir = makeTempDir('setup-legacy-');
  try {
    for (const name of ['feedstock-data-governance', 'feedstock-retrieval']) {
      mkdirSync(join(dir, 'skills', name), { recursive: true });
      writeFileSync(join(dir, 'skills', name, 'SKILL.md'), `legacy ${name}\n`);
    }
    const port = await getFreePort('127.0.0.1');
    const patFile = writePatFile(dir, center.mintPat('alice', 'setup-skills-legacy'), 'existing.pat');
    const out = await runSetupWithIo([
      ...baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs) }),
      '--pat-file',
      patFile,
      '--software-version',
      '0.1.0-setup-skills-test',
    ]);
    assert.equal(out.code, 0, out.stderr);
    assert.equal(existsSync(join(dir, 'connector.json')), true, 'setup should still write connector.json');
    assert.equal(existsSync(join(dir, 'secrets', 'pat.txt')), true, 'setup should still write the PAT file');
    assert.equal(existsSync(join(dir, 'skills')), false, 'setup must not keep or create <install-dir>/skills');
    const output = out.stdout + out.stderr;
    for (const removed of ['已安装技能目录', '技能目录', 'feedstock-data-governance', 'feedstock-retrieval']) {
      assert.equal(output.includes(removed), false, `setup output must not mention ${removed}`);
    }
  } finally {
    removeDir(dir);
    await center.stop();
  }
});

test('setup on a fresh install directory does not create a skills directory', async () => {
  const center = await startFakeCenter(certs);
  const dir = makeTempDir('setup-fresh-');
  try {
    const port = await getFreePort('127.0.0.1');
    const patFile = writePatFile(dir, center.mintPat('alice', 'setup-skills-fresh'), 'existing.pat');
    const out = await runSetupWithIo([
      ...baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs) }),
      '--pat-file',
      patFile,
      '--software-version',
      '0.1.0-setup-skills-test',
    ]);
    assert.equal(out.code, 0, out.stderr);
    assert.equal(existsSync(join(dir, 'skills')), false, 'setup must not create <install-dir>/skills');
  } finally {
    removeDir(dir);
    await center.stop();
  }
});

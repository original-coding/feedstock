import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { CONNECTOR_ROOT, makeTempDir, removeDir } from './helpers/tmp';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { getFreePort, startStack, TEST_PAT } from './helpers/stack';
import { CLI_ENTRY, caFingerprintOf, runNode, startFakeCenter, writePatFile } from './helpers/setup-testkit';
import { loadConfig } from '../src/config';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('setup-cli-certs-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

test('CLI surface: setup help documents interactive/non-interactive options; unknown setup options do not echo values', async () => {
  const help = await runNode([CLI_ENTRY, '--help']);
  assert.equal(help.status, 0, help.stderr);
  assert.match(help.stdout, /setup/);
  assert.match(help.stdout, /--pat-file <path>/);
  assert.match(help.stdout, /FEEDSTOCK_PAT_FILE/);

  const setupHelp = await runNode([CLI_ENTRY, 'setup', '--help']);
  assert.equal(setupHelp.status, 0, setupHelp.stderr);
  for (const option of [
    '--non-interactive',
    '--ca-fingerprint',
    '--ca-file',
    '--install-system-ca',
    '--pat-file',
    '--pat-output-file',
    '--username',
    '--password-file',
    '--new-password-file',
    '--tls-cert-file',
    '--tls-key-file',
    '--connector-id',
    '--connector-credential-file',
  ]) {
    assert.equal(setupHelp.stdout.includes(option), true, `setup help missing ${option}`);
  }
  assert.match(setupHelp.stdout, /serve --config/);
  assert.match(setupHelp.stdout, /退出码/);

  const secret = 'fspat_setup_secret_should_not_be_echoed_0123456789';
  const bad = await runNode([CLI_ENTRY, 'setup', '--bogus', secret]);
  assert.equal(bad.status, 2);
  assert.match(bad.stderr, /未知选项: --bogus/);
  assert.equal(bad.stdout.includes(secret), false);
  assert.equal(bad.stderr.includes(secret), false);

  const badValue = await runNode([CLI_ENTRY, 'setup', '--listen-port', 'not-a-port']);
  assert.equal(badValue.status, 2);
  assert.match(badValue.stderr, /--listen-port/);
  assert.equal(badValue.stderr.includes('not-a-port'), false);
});

test('CLI: node dist/cli.js setup --non-interactive runs end to end against a fake center', async () => {
  const center = await startFakeCenter(certs);
  const dir = makeTempDir('setup-cli-spawn-');
  try {
    const patToken = center.mintPat('alice', 'cli-pat');
    const patFile = writePatFile(dir, patToken);
    const port = await getFreePort('127.0.0.1');
    const args = [
      CLI_ENTRY,
      'setup',
      '--non-interactive',
      '--no-install-system-ca',
      '--install-dir',
      dir,
      '--center-url',
      center.url,
      '--ca-fingerprint',
      caFingerprintOf(certs),
      '--listen-host',
      '127.0.0.1',
      '--listen-port',
      String(port),
      '--pat-file',
      patFile,
    ];
    // 显式跳过系统信任并指向隔离 fake root：即使以 root/免密 sudo 运行测试也不会改写宿主信任。
    const res = await runNode(args, { CONNECTOR_CA_TRUST_ROOT: join(dir, 'fake-trust-root') });
    assert.equal(res.status, 0, res.stderr);
    assert.equal(res.stderr, '');
    assert.match(res.stdout, /系统信任:\s+已跳过 — 已跳过系统信任检查与安装（--no-install-system-ca）/);
    assert.equal(res.stdout.includes('系统信任:    已信任'), false, 'setup must not inspect/report trusted when skipped');
    assert.equal(res.stdout.includes('系统信任:    已安装'), false, 'setup must not install system trust when skipped');
    const config = loadConfig(join(dir, 'connector.json'));
    assert.equal(center.connectors.size, 1);
    const connector = [...center.connectors.values()][0];
    assert.equal(config.connector_id, connector.connector_id);
    assert.equal(config.credential, connector.credential);
    assert.equal(readFileSync(join(dir, 'secrets', 'pat.txt'), 'utf8').trim(), patToken);
    for (const secret of [patToken, connector.credential, 'BEGIN PRIVATE KEY']) {
      assert.equal((res.stdout + res.stderr).includes(secret), false, `CLI leaked ${secret}`);
    }
    assert.match(res.stdout, /Setup 完成/);
  } finally {
    await center.stop();
    removeDir(dir);
  }
});

test('ingest: --pat-file and FEEDSTOCK_PAT_FILE work with setup PAT files; precedence and error handling are unchanged otherwise', async () => {
  const stack = await startStack({ certs });
  const dir = makeTempDir('setup-ingest-cli-');
  try {
    const snap = stack.snapshot({ name: 'pat-file-project', tags: [] }, [
      { path: 'a.md', content: 'pat file content', summary: 'A', classification: 'L1' },
    ]);
    const requestFile = join(dir, 'request.json');
    writeFileSync(requestFile, JSON.stringify(snap.request));
    const correctPat = writePatFile(dir, TEST_PAT, 'correct.pat');
    const wrongPat = writePatFile(dir, 'fspat_wrong_pat_0123456789', 'wrong.pat');
    const emptyPat = join(dir, 'empty.pat');
    writeFileSync(emptyPat, '\n');
    const invalidPat = join(dir, 'invalid.pat');
    writeFileSync(invalidPat, 'fspat_bad value with spaces\n');
    const baseArgs = [CLI_ENTRY, 'ingest', '--config', stack.configPath, '--request', requestFile];

    // --pat-file with the setup-style PAT file succeeds.
    const fromFile = await runNode([...baseArgs, '--pat-file', correctPat]);
    assert.equal(fromFile.status, 0, fromFile.stderr);
    assert.equal(JSON.parse(fromFile.stdout).status, 'created');
    assert.equal(fromFile.stderr, '');

    // --pat-file takes precedence over FEEDSTOCK_PAT (explicit file wins).
    const fileOverEnv = await runNode([...baseArgs, '--pat-file', wrongPat], { FEEDSTOCK_PAT: TEST_PAT });
    assert.equal(fileOverEnv.status, 1, fileOverEnv.stderr);
    assert.equal(JSON.parse(fileOverEnv.stderr).code, 'auth.token_invalid');
    assert.equal((fileOverEnv.stdout + fileOverEnv.stderr).includes('fspat_wrong_pat_0123456789'), false);

    // --pat takes precedence over --pat-file.
    const patOverFile = await runNode([...baseArgs, '--pat', TEST_PAT, '--pat-file', wrongPat]);
    assert.equal(patOverFile.status, 0, patOverFile.stderr);
    assert.equal(JSON.parse(patOverFile.stdout).status, 'unchanged');

    // FEEDSTOCK_PAT_FILE works when no explicit PAT option is given.
    const fromEnvFile = await runNode(baseArgs, { FEEDSTOCK_PAT_FILE: correctPat });
    assert.equal(fromEnvFile.status, 0, fromEnvFile.stderr);
    assert.equal(JSON.parse(fromEnvFile.stdout).status, 'unchanged');

    // Missing or empty PAT files are usage errors (exit 2), never echoed.
    const missing = await runNode([...baseArgs, '--pat-file', join(dir, 'nope.pat')]);
    assert.equal(missing.status, 2);
    assert.match(missing.stderr, /PAT file is missing or unreadable/);
    assert.equal(missing.stdout, '');

    const empty = await runNode([...baseArgs, '--pat-file', emptyPat]);
    assert.equal(empty.status, 2);
    assert.match(empty.stderr, /PAT file is empty/);

    const invalid = await runNode([...baseArgs, '--pat-file', invalidPat]);
    assert.equal(invalid.status, 2);
    assert.match(invalid.stderr, /invalid characters/);
    assert.equal((invalid.stdout + invalid.stderr).includes('fspat_bad value with spaces'), false);

    const missingEnvFile = await runNode(baseArgs, { FEEDSTOCK_PAT_FILE: join(dir, 'missing-env.pat') });
    assert.equal(missingEnvFile.status, 2);
    assert.match(missingEnvFile.stderr, /PAT file is missing or unreadable/);
  } finally {
    await stack.cleanup();
    removeDir(dir);
  }
});

test('ingest help mentions --pat-file and FEEDSTOCK_PAT_FILE', async () => {
  const help = await runNode([CLI_ENTRY, 'ingest', '--help']);
  assert.equal(help.status, 0, help.stderr);
  assert.match(help.stdout, /--pat-file <path>/);
  assert.match(help.stdout, /FEEDSTOCK_PAT_FILE/);
  assert.match(help.stdout, /ingest --config <path> --request <path\|->/);
});

test('dist/server.js remains the service entrypoint and is unaffected by setup', async () => {
  const help = await runNode([join(CONNECTOR_ROOT, 'dist', 'server.js'), '--help']);
  assert.equal(help.status, 0, help.stderr);
  assert.match(help.stdout, /serve --config <path>/);
  assert.equal(help.stdout.includes('setup'), false);
});

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { makeTempDir, removeDir } from './helpers/tmp';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { getFreePort } from './helpers/stack';
import {
  baseSetupArgs,
  caFingerprintOf,
  runSetupWithIo,
  startFakeCenter,
  writePatFile,
  writeSecretFile,
} from './helpers/setup-testkit';
import { loadConfig } from '../src/config';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('setup-auth-certs-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

async function withDir<T>(fn: (dir: string) => Promise<T>): Promise<T> {
  const dir = makeTempDir('setup-auth-');
  try {
    return await fn(dir);
  } finally {
    removeDir(dir);
  }
}

function outputOf(out: { stdout: string; stderr: string }): string {
  return out.stdout + out.stderr;
}

test('login: forced password change is handled, then a named PAT and connector are created without leaking secrets', async () => {
  const center = await startFakeCenter(certs, {
    users: [
      { username: 'alice', password: 'InitialPass1', display_name: 'Alice', password_change_required: true },
      { username: 'admin', password: 'AdminPassw0rd!', display_name: 'Administrator', is_admin: true },
    ],
  });
  try {
    const alice = center.userByUsername('alice')!;
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const pwFile = writeSecretFile(dir, 'old.pw', 'InitialPass1\n');
      const newPwFile = writeSecretFile(dir, 'new.pw', 'NewAlicePass2\n');
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs) }),
        '--username',
        'alice',
        '--password-file',
        pwFile,
        '--new-password-file',
        newPwFile,
        '--pat-name',
        'setup-test-pat',
      ]);
      assert.equal(out.code, 0, out.stderr);

      assert.equal(center.passwordChanges.length, 1);
      assert.equal(center.userByUsername('alice')!.password, 'NewAlicePass2');
      assert.equal(center.userByUsername('alice')!.password_change_required, false);
      assert.equal(center.requestsFor('/api/v1/auth/login').length, 2, 'must re-login after changing the password');
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 1);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 1);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 1);
      assert.equal(center.connectors.size, 1);
      const connector = [...center.connectors.values()][0];
      assert.equal(connector.owner.user_id, alice.user_id);
      const pats = center.patsForUser(alice.user_id);
      assert.equal(pats.length, 1);
      assert.equal(pats[0].name, 'setup-test-pat');

      const patOut = join(dir, 'secrets', 'pat.txt');
      assert.equal(readFileSync(patOut, 'utf8').trim(), pats[0].token);
      assert.equal(statSync(patOut).mode & 0o777, 0o600);
      const config = loadConfig(join(dir, 'connector.json'));
      assert.equal(config.connector_id, connector.connector_id);
      assert.equal(config.credential, connector.credential);

      const output = outputOf(out);
      for (const secret of [
        'InitialPass1',
        'NewAlicePass2',
        pats[0].token,
        connector.credential,
        'BEGIN PRIVATE KEY',
        'BEGIN RSA PRIVATE KEY',
      ]) {
        assert.equal(output.includes(secret), false, `output leaked secret: ${secret}`);
      }
      assert.match(out.stdout, /已创建命名 PAT「setup-test-pat」/);
      assert.equal(out.stderr, '');
    });
  } finally {
    await center.stop();
  }
});

test('login: forced password change without a new password file fails without persistent side effects', async () => {
  const center = await startFakeCenter(certs, {
    users: [{ username: 'alice', password: 'InitialPass1', display_name: 'Alice', password_change_required: true }],
  });
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const pwFile = writeSecretFile(dir, 'old.pw', 'InitialPass1\n');
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs) }),
        '--username',
        'alice',
        '--password-file',
        pwFile,
      ]);
      assert.equal(out.code, 2);
      assert.match(out.stderr, /--new-password-file/);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 0);
      assert.equal(existsSync(join(dir, 'connector.json')), false);
      assert.equal(existsSync(join(dir, 'secrets')), false);
      assert.equal(outputOf(out).includes('InitialPass1'), false);
    });
  } finally {
    await center.stop();
  }
});

test('login: wrong password fails with exit 1 and never echoes the password', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const pwFile = writeSecretFile(dir, 'wrong.pw', 'WrongPassw0rd!\n');
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs) }),
        '--username',
        'alice',
        '--password-file',
        pwFile,
      ]);
      assert.equal(out.code, 1);
      assert.match(out.stderr, /用户名或密码错误/);
      assert.equal(outputOf(out).includes('WrongPassw0rd!'), false);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
      assert.equal(existsSync(join(dir, 'connector.json')), false);
    });
  } finally {
    await center.stop();
  }
});

test('reuse connector with an existing PAT verifies ownership and skips connector/PAT creation', async () => {
  const center = await startFakeCenter(certs);
  try {
    const alice = center.userByUsername('alice')!;
    const patToken = center.mintPat('alice', 'existing-pat');
    const existing = center.mintConnector('alice', 'fsc_existing_credential_0123456789');
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const patFile = writePatFile(dir, patToken);
      const credFile = writeSecretFile(dir, 'credential.txt', `${existing.credential}\n`);
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs) }),
        '--pat-file',
        patFile,
        '--connector-id',
        existing.connector_id,
        '--connector-credential-file',
        credFile,
      ]);
      assert.equal(out.code, 0, out.stderr);
      assert.equal(center.requestsFor('/api/v1/connectors/detail').length, 1);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 1);
      assert.equal(center.connectors.size, 1);
      assert.equal(center.patsForUser(alice.user_id).length, 1);

      const config = loadConfig(join(dir, 'connector.json'));
      assert.equal(config.connector_id, existing.connector_id);
      assert.equal(config.credential, existing.credential);
      assert.equal(readFileSync(join(dir, 'secrets', 'pat.txt'), 'utf8').trim(), patToken);
      assert.equal(outputOf(out).includes(patToken), false);
      assert.equal(outputOf(out).includes(existing.credential), false);
      assert.match(out.stdout, /复用连接器/);
    });
  } finally {
    await center.stop();
  }
});

test('reuse connector while logging in: ownership is checked before creating the PAT', async () => {
  const center = await startFakeCenter(certs);
  try {
    const alice = center.userByUsername('alice')!;
    const existing = center.mintConnector('alice', 'fsc_reused_via_login_0123456789');
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const pwFile = writeSecretFile(dir, 'alice.pw', 'AlicePassw0rd!\n');
      const credFile = writeSecretFile(dir, 'credential.txt', existing.credential);
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs) }),
        '--username',
        'alice',
        '--password-file',
        pwFile,
        '--connector-id',
        existing.connector_id,
        '--connector-credential-file',
        credFile,
      ]);
      assert.equal(out.code, 0, out.stderr);
      const loginIndex = center.requests.findIndex((r) => r.pathname === '/api/v1/auth/login');
      const detailIndex = center.requests.findIndex((r) => r.pathname === '/api/v1/connectors/detail');
      const patIndex = center.requests.findIndex((r) => r.pathname === '/api/v1/pats/create');
      assert.ok(loginIndex >= 0 && detailIndex > loginIndex, 'ownership must be checked after login');
      assert.ok(patIndex > detailIndex, 'PAT must be created only after ownership is verified');
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 1);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
      assert.equal(center.patsForUser(alice.user_id).length, 1);
      assert.equal(center.connectors.size, 1);
      const config = loadConfig(join(dir, 'connector.json'));
      assert.equal(config.connector_id, existing.connector_id);
      assert.equal(config.credential, existing.credential);
    });
  } finally {
    await center.stop();
  }
});

test('owner mismatch: a non-owner account is rejected with no PAT/connector/issue side effects and no files', async () => {
  const center = await startFakeCenter(certs);
  try {
    const bobConnector = center.mintConnector('bob', 'fsc_bob_credential_0123456789');
    const alicePat = center.mintPat('alice', 'alice-pat');
    await withDir(async (dir) => {
      const installDir = join(dir, 'install');
      const port = await getFreePort('127.0.0.1');
      const patFile = writePatFile(dir, alicePat);
      const credFile = writeSecretFile(dir, 'credential.txt', bobConnector.credential);
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir: installDir, port, caFingerprint: caFingerprintOf(certs) }),
        '--pat-file',
        patFile,
        '--connector-id',
        bobConnector.connector_id,
        '--connector-credential-file',
        credFile,
      ]);
      assert.equal(out.code, 1);
      assert.match(out.stderr, /所有者|无权/);
      assert.equal(center.requestsFor('/api/v1/connectors/detail').length, 1);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 0);
      assert.equal(existsSync(installDir), false, 'no files or directories may be written');
      assert.equal(outputOf(out).includes(bobConnector.credential), false);
      assert.equal(outputOf(out).includes(alicePat), false);
    });
  } finally {
    await center.stop();
  }
});

test('owner mismatch: an administrator cannot reuse another account connector or create a PAT for it', async () => {
  const center = await startFakeCenter(certs);
  try {
    const aliceConnector = center.mintConnector('alice', 'fsc_alice_credential_0123456789');
    await withDir(async (dir) => {
      const installDir = join(dir, 'install');
      const port = await getFreePort('127.0.0.1');
      const adminPw = writeSecretFile(dir, 'admin.pw', 'AdminPassw0rd!\n');
      const credFile = writeSecretFile(dir, 'credential.txt', aliceConnector.credential);
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir: installDir, port, caFingerprint: caFingerprintOf(certs) }),
        '--username',
        'admin',
        '--password-file',
        adminPw,
        '--connector-id',
        aliceConnector.connector_id,
        '--connector-credential-file',
        credFile,
      ]);
      assert.equal(out.code, 1);
      assert.match(out.stderr, /管理员/);
      assert.match(out.stderr, /所有者/);
      assert.equal(center.requestsFor('/api/v1/connectors/detail').length, 1);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 0, 'no PAT may be created before ownership passes');
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 0);
      assert.equal(existsSync(installDir), false);
      assert.equal(outputOf(out).includes(aliceConnector.credential), false);
      assert.equal(outputOf(out).includes('AdminPassw0rd!'), false);
    });
  } finally {
    await center.stop();
  }
});

test('owner mismatch: an administrator PAT cannot reuse another account connector', async () => {
  const center = await startFakeCenter(certs);
  try {
    const aliceConnector = center.mintConnector('alice', 'fsc_alice_credential_2_0123456789');
    const adminPat = center.mintPat('admin', 'admin-pat');
    await withDir(async (dir) => {
      const installDir = join(dir, 'install');
      const port = await getFreePort('127.0.0.1');
      const patFile = writePatFile(dir, adminPat);
      const credFile = writeSecretFile(dir, 'credential.txt', aliceConnector.credential);
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir: installDir, port, caFingerprint: caFingerprintOf(certs) }),
        '--pat-file',
        patFile,
        '--connector-id',
        aliceConnector.connector_id,
        '--connector-credential-file',
        credFile,
      ]);
      assert.equal(out.code, 1);
      assert.match(out.stderr, /管理员/);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
      assert.equal(existsSync(installDir), false);
    });
  } finally {
    await center.stop();
  }
});

test('reuse of a missing connector is rejected without issuing a certificate', async () => {
  const center = await startFakeCenter(certs);
  try {
    const alicePat = center.mintPat('alice', 'alice-pat');
    await withDir(async (dir) => {
      const installDir = join(dir, 'install');
      const port = await getFreePort('127.0.0.1');
      const patFile = writePatFile(dir, alicePat);
      const credFile = writeSecretFile(dir, 'credential.txt', 'fsc_some_credential_0123456789');
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir: installDir, port, caFingerprint: caFingerprintOf(certs) }),
        '--pat-file',
        patFile,
        '--connector-id',
        '99999999-2222-4333-8444-555555555555',
        '--connector-credential-file',
        credFile,
      ]);
      assert.equal(out.code, 1);
      assert.match(out.stderr, /不存在|所有者/);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 0);
      assert.equal(existsSync(installDir), false);
    });
  } finally {
    await center.stop();
  }
});

test('environment fallbacks: center URL, CA fingerprint, PAT and username can come from env', async () => {
  const center = await startFakeCenter(certs);
  try {
    const alice = center.userByUsername('alice')!;
    const patToken = center.mintPat('alice', 'env-pat');
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const out = await runSetupWithIo(
        [
          '--non-interactive',
          '--no-install-system-ca',
          '--install-dir',
          dir,
          '--listen-host',
          '127.0.0.1',
          '--listen-port',
          String(port),
        ],
        {
          env: {
            FEEDSTOCK_CENTER_URL: center.url,
            FEEDSTOCK_CA_FINGERPRINT: caFingerprintOf(certs),
            FEEDSTOCK_PAT: patToken,
            FEEDSTOCK_USERNAME: 'alice',
          },
        },
      );
      assert.equal(out.code, 0, out.stderr);
      assert.equal(center.requestsFor('/api/v1/auth/login').length, 0);
      assert.equal(center.patsForUser(alice.user_id).length, 1);
      assert.equal(center.patsForUser(alice.user_id)[0].name, 'env-pat');
      const config = loadConfig(join(dir, 'connector.json'));
      assert.equal(config.center_url, center.url);
      assert.equal(readFileSync(join(dir, 'secrets', 'pat.txt'), 'utf8').trim(), patToken);
      assert.equal(outputOf(out).includes(patToken), false);
    });
  } finally {
    await center.stop();
  }
});

test('invalid PAT or connector credential input is rejected without echoing the value', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const badPat = 'fspat_bad value with spaces';
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs) }),
        '--pat',
        badPat,
      ]);
      assert.equal(out.code, 2);
      assert.match(out.stderr, /PAT/);
      assert.equal(outputOf(out).includes(badPat), false);
      assert.equal(existsSync(join(dir, 'connector.json')), false);

      const badCred = 'not-a-valid-credential-secret';
      const out2 = await runSetupWithIo([
        ...baseSetupArgs({ center, dir, port, caFingerprint: caFingerprintOf(certs) }),
        '--connector-id',
        '99999999-2222-4333-8444-555555555555',
        '--connector-credential',
        badCred,
      ]);
      assert.equal(out2.code, 2);
      assert.match(out2.stderr, /凭据/);
      assert.equal(outputOf(out2).includes(badCred), false);
      assert.equal(center.requestsFor('/api/v1/connectors/detail').length, 0);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 0);
    });
  } finally {
    await center.stop();
  }
});


test('an invalid existing PAT is rejected before ownership lookup or any artifact write', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const installDir = join(dir, 'install');
      const port = await getFreePort('127.0.0.1');
      const badToken = 'fspat_not_accepted_by_center_0123456789';
      const patFile = writePatFile(dir, badToken);
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir: installDir, port, caFingerprint: caFingerprintOf(certs) }),
        '--pat-file',
        patFile,
      ]);
      assert.equal(out.code, 1);
      assert.match(out.stderr, /PAT 无效|PAT 已过期|401/);
      assert.equal(center.requestsFor('/api/v1/auth/me').length, 1);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 0);
      assert.equal(existsSync(installDir), false);
      assert.equal(outputOf(out).includes(badToken), false);
    });
  } finally {
    await center.stop();
  }
});


test('login via --password-stdin reads a single-line password without echoing it', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const out = await runSetupWithIo(
        [
          '--non-interactive',
          '--no-install-system-ca',
          '--install-dir',
          dir,
          '--center-url',
          center.url,
          '--ca-file',
          certs.caCert,
          '--listen-host',
          '127.0.0.1',
          '--listen-port',
          String(port),
          '--username',
          'alice',
          '--password-stdin',
        ],
        { stdin: 'AlicePassw0rd!\n' },
      );
      assert.equal(out.code, 0, out.stderr);
      assert.equal(center.requestsFor('/api/v1/auth/login').length, 1);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 1);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 1);
      assert.equal(center.connectors.size, 1);
      assert.equal(outputOf(out).includes('AlicePassw0rd!'), false);
      assert.equal(existsSync(join(dir, 'connector.json')), true);
    });
  } finally {
    await center.stop();
  }
});


test('owner mismatch: a non-owner data source account logging in is rejected before PAT creation', async () => {
  const center = await startFakeCenter(certs);
  try {
    const bobConnector = center.mintConnector('bob', 'fsc_bob_credential_login_0123456789');
    await withDir(async (dir) => {
      const installDir = join(dir, 'install');
      const port = await getFreePort('127.0.0.1');
      const alicePw = writeSecretFile(dir, 'alice.pw', 'AlicePassw0rd!\n');
      const credFile = writeSecretFile(dir, 'credential.txt', bobConnector.credential);
      const out = await runSetupWithIo([
        ...baseSetupArgs({ center, dir: installDir, port, caFingerprint: caFingerprintOf(certs) }),
        '--username',
        'alice',
        '--password-file',
        alicePw,
        '--connector-id',
        bobConnector.connector_id,
        '--connector-credential-file',
        credFile,
      ]);
      assert.equal(out.code, 1);
      assert.match(out.stderr, /所有者|无权/);
      assert.equal(center.requestsFor('/api/v1/connectors/detail').length, 1);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 0);
      assert.equal(existsSync(installDir), false);
      assert.equal(outputOf(out).includes('AlicePassw0rd!'), false);
      assert.equal(outputOf(out).includes(bobConnector.credential), false);
    });
  } finally {
    await center.stop();
  }
});

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync, statSync } from 'node:fs';
import net from 'node:net';
import { join } from 'node:path';
import { makeTempDir, removeDir } from './helpers/tmp';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { getFreePort } from './helpers/stack';
import { createExternalLeaf } from './helpers/setup-certs';
import { connectorDomainFor } from '../src/endpoints';
import { caFingerprintOf, makeFakeTrustRoot, runSetupWithIo, startFakeCenter, writeSecretFile } from './helpers/setup-testkit';
import { loadConfig } from '../src/config';
import { RELEASE_VERSION } from '../src/version';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('setup-interactive-certs-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

async function withDir<T>(fn: (dir: string) => Promise<T>): Promise<T> {
  const dir = makeTempDir('setup-interactive-');
  try {
    return await fn(dir);
  } finally {
    removeDir(dir);
  }
}

function outputOf(out: { stdout: string; stderr: string }): string {
  return out.stdout + out.stderr;
}

test('interactive flow: defaults, CA fingerprint confirmation, forced password change, PAT + connector creation and auto-issued TLS', async () => {
  const center = await startFakeCenter(certs, {
    users: [
      { username: 'alice', password: 'AlicePassw0rd!', display_name: 'Alice', password_change_required: true },
      { username: 'admin', password: 'AdminPassw0rd!', display_name: 'Administrator', is_admin: true },
    ],
  });
  try {
    const alice = center.userByUsername('alice')!;
    const caFingerprint = caFingerprintOf(certs);
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const out = await runSetupWithIo(['--install-dir', dir], {
        interactive: true,
        env: { CONNECTOR_CA_TRUST_ROOT: makeFakeTrustRoot(dir, certs).root },
        answers: {
          '连接器对外固定 IP': '127.0.0.1',
          '额外 SAN': '',
          '自定义中心 URL': center.url,
          '中心 URL': '3',
          '监听地址': '127.0.0.1',
          '监听端口': String(port),
          'MCP HTTP 回环端口': '',
          '对外取数地址': '',
          '本机 API 地址': '',
          '存储目录': '',
          '允许的浏览器来源': '',
          '软件版本': '',
          '心跳间隔': '',
          'CA 信任来源': '',
          'CA SHA-256 指纹': caFingerprint,
          '安装到系统信任': 'n',
          'TLS 证书来源': '',
          '连接器身份': '',
          'PAT 来源': '',
          '中心用户名': 'alice',
          '密码（不回显）': 'AlicePassw0rd!',
          '新密码（至少': 'NewAlicePass2',
          '再次输入新密码': 'NewAlicePass2',
        },
      });
      assert.equal(out.code, 0, out.stderr);
      assert.equal(out.stderr, '');
      assert.equal(out.prompts.length >= 20, true, `expected at least 20 prompts, got ${out.prompts.length}`);
      assert.equal(
        out.prompts.some((question) => question.includes('1=localhost') && question.includes('center.feedstock.internal')),
        true,
        'center URL prompt should present localhost, center.feedstock.internal and custom choices',
      );
      for (const fragment of ['中心 URL', '监听端口', 'MCP HTTP 回环端口', '对外取数地址', 'CA 信任来源', 'CA SHA-256 指纹', '安装到系统信任', '密码（不回显）', '新密码', '再次输入新密码']) {
        assert.equal(
          out.prompts.some((question) => question.includes(fragment)),
          true,
          `missing prompt: ${fragment}`,
        );
      }

      assert.equal(center.passwordChanges.length, 1);
      assert.equal(center.userByUsername('alice')!.password, 'NewAlicePass2');
      assert.equal(center.requestsFor('/api/v1/auth/login').length, 2);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 1);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 1);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 1);
      const pats = center.patsForUser(alice.user_id);
      assert.equal(pats.length, 1);
      assert.match(pats[0].name, /^feedstock-connector-/);
      const connector = [...center.connectors.values()][0];
      assert.equal(connector.owner.user_id, alice.user_id);

      const rawConfig = JSON.parse(readFileSync(join(dir, 'connector.json'), 'utf8'));
      assert.equal(rawConfig.listen_host, '127.0.0.1');
      assert.equal(rawConfig.listen_port, port);
      assert.equal(rawConfig.mcp_listen_port, port + 1, 'interactive default MCP port is connector port + 1');
      assert.equal(rawConfig.public_fetch_origin, `https://127.0.0.1:${port}`);
      assert.equal(rawConfig.local_api_url, `https://127.0.0.1:${port}`);
      assert.equal(rawConfig.storage_dir, join(dir, 'storage'));
      assert.equal(rawConfig.allowed_origins.includes(center.url), true);
      assert.equal(rawConfig.allowed_origins.includes(`https://localhost:${new URL(center.url).port}`), true);
      assert.equal(rawConfig.software_version, RELEASE_VERSION);
      assert.equal(rawConfig.heartbeat_interval_ms, 15000);
      assert.equal(rawConfig.connector_id, connector.connector_id);
      assert.equal(rawConfig.credential, connector.credential);
      assert.equal(loadConfig(join(dir, 'connector.json')).connector_id, connector.connector_id);

      for (const path of [join(dir, 'connector.json'), join(dir, 'secrets', 'pat.txt'), join(dir, 'secrets', 'tls.crt'), join(dir, 'secrets', 'tls.key'), join(dir, 'secrets', 'ca.crt')]) {
        assert.equal(existsSync(path), true, `missing ${path}`);
        assert.equal(statSync(path).mode & 0o777, 0o600, `mode of ${path}`);
      }
      assert.equal(readFileSync(join(dir, 'secrets', 'pat.txt'), 'utf8').trim(), pats[0].token);

      const output = outputOf(out);
      for (const secret of ['AlicePassw0rd!', 'NewAlicePass2', pats[0].token, connector.credential, 'BEGIN PRIVATE KEY']) {
        assert.equal(output.includes(secret), false, `output leaked secret: ${secret}`);
      }
    });
  } finally {
    await center.stop();
  }
});

test('interactive flow: existing CA confirmation, pasted PAT, reused connector and existing certificate', async () => {
  const center = await startFakeCenter(certs);
  const keyDir = makeTempDir('setup-interactive-keys-');
  try {
    const patToken = center.mintPat('alice', 'pasted-pat');
    const connector = center.mintConnector('alice', 'fsc_interactive_existing_0123456789');
    const connectorDomain = connectorDomainFor(connector.connector_id);
    const leaf = createExternalLeaf({
      dir: keyDir,
      name: 'interactive-existing',
      caCert: certs.caCert,
      caKey: certs.caKey,
      sans: ['dns:localhost', 'ip:127.0.0.1', `dns:${connectorDomain}`],
    });
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const out = await runSetupWithIo(
        [
          '--install-dir',
          dir,
          '--center-url',
          center.url,
          '--listen-host',
          '127.0.0.1',
          '--listen-port',
          String(port),
          '--public-fetch-origin',
          `https://127.0.0.1:${port}/v1/files/content`,
          '--local-api-url',
          `https://127.0.0.1:${port}`,
          '--storage-dir',
          join(dir, 'storage'),
          '--allowed-origins',
          center.url,
          '--software-version',
          '0.1.0',
          '--heartbeat-interval-ms',
          '15000',
          '--ca-file',
          certs.caCert,
        ],
        {
          interactive: true,
          env: { CONNECTOR_CA_TRUST_ROOT: makeFakeTrustRoot(dir, certs).root },
          answers: {
          '连接器对外固定 IP': '127.0.0.1',
          '额外 SAN': '',
            'MCP HTTP 回环端口': '',
            'CA SHA-256 指纹': 'yes',
            '安装到系统信任': 'n',
            'TLS 证书来源': '2',
            'TLS 证书文件路径': leaf.certPath,
            'TLS 私钥文件路径': leaf.keyPath,
            '连接器身份': '2',
            'connector_id': connector.connector_id,
            '连接器凭据': connector.credential,
            'PAT 来源': '3',
            '粘贴 PAT': patToken,
          },
        },
      );
      assert.equal(out.code, 0, out.stderr);
      assert.equal(out.stderr, '');
      assert.equal(center.requestsFor('/api/v1/ca').length, 0);
      assert.equal(center.requestsFor('/api/v1/auth/login').length, 0);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/detail').length, 1);
      // Only the connector id, credential, PAT and existing certificate paths were prompted (no login/config prompts).
      assert.equal(out.prompts.some((q) => q.includes('中心 URL')), false);
      assert.equal(out.prompts.some((q) => q.includes('监听端口')), false);
      assert.equal(out.prompts.some((q) => q.includes('中心用户名')), false);

      const config = loadConfig(join(dir, 'connector.json'));
      assert.equal(config.connector_id, connector.connector_id);
      assert.equal(config.credential, connector.credential);
      assert.equal(config.mcp_listen_port, port + 1);
      assert.equal(readFileSync(join(dir, 'secrets', 'pat.txt'), 'utf8').trim(), patToken);
      assert.equal(readFileSync(join(dir, 'secrets', 'tls.crt'), 'utf8').trim(), leaf.certPem.trim());
      assert.match(out.stdout, /已有证书/);
      assert.match(out.stdout, /复用连接器/);
      for (const secret of [patToken, connector.credential, 'BEGIN PRIVATE KEY']) {
        assert.equal(outputOf(out).includes(secret), false);
      }
    });
  } finally {
    await center.stop();
    removeDir(keyDir);
  }
});

test('interactive flow: declining the CA fingerprint confirmation aborts before login or file writes', async () => {
  const center = await startFakeCenter(certs);
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const out = await runSetupWithIo(['--install-dir', dir], {
        interactive: true,
        answers: {
          '连接器对外固定 IP': '127.0.0.1',
          '额外 SAN': '',
          '中心 URL': center.url,
          '监听地址': '127.0.0.1',
          '监听端口': String(port),
          'MCP HTTP 回环端口': '',
          '对外取数地址': '',
          '本机 API 地址': '',
          '存储目录': '',
          '允许的浏览器来源': '',
          '软件版本': '',
          '心跳间隔': '',
          'CA 信任来源': '1',
          'CA SHA-256 指纹': 'no',
        },
      });
      assert.equal(out.code, 2);
      assert.match(out.stderr, /未确认部署 CA 指纹/);
      assert.equal(center.requestsFor('/api/v1/auth/login').length, 0);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 0);
      assert.equal(existsSync(join(dir, 'connector.json')), false);
      assert.equal(existsSync(join(dir, 'secrets')), false);
    });
  } finally {
    await center.stop();
  }
});

test('interactive flow: a weak new password is rejected and re-prompted before the forced change succeeds', async () => {
  const center = await startFakeCenter(certs, {
    users: [{ username: 'alice', password: 'AlicePassw0rd!', display_name: 'Alice', password_change_required: true }],
  });
  try {
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      let newAttempts = 0;
      let confirmAttempts = 0;
      const out = await runSetupWithIo(
        [
          '--install-dir',
          dir,
          '--center-url',
          center.url,
          '--listen-host',
          '127.0.0.1',
          '--listen-port',
          String(port),
          '--public-fetch-origin',
          `https://127.0.0.1:${port}/v1/files/content`,
          '--local-api-url',
          `https://127.0.0.1:${port}`,
          '--storage-dir',
          join(dir, 'storage'),
          '--allowed-origins',
          center.url,
          '--software-version',
          '0.1.0',
          '--heartbeat-interval-ms',
          '15000',
          '--ca-fingerprint',
          caFingerprintOf(certs),
          '--username',
          'alice',
        ],
        {
          interactive: true,
          env: { CONNECTOR_CA_TRUST_ROOT: makeFakeTrustRoot(dir, certs).root },
          answers: {
          '连接器对外固定 IP': '127.0.0.1',
          '额外 SAN': '',
            'MCP HTTP 回环端口': '',
            '安装到系统信任': 'n',
            '密码（不回显）': 'AlicePassw0rd!',
            'TLS 证书来源': '',
            '连接器身份': '',
            'PAT 来源': '',
            '新密码（至少': () => {
              newAttempts += 1;
              return newAttempts === 1 ? 'short' : 'NewAlicePass2';
            },
            '再次输入新密码': () => {
              confirmAttempts += 1;
              return confirmAttempts === 1 ? 'short' : 'NewAlicePass2';
            },
          },
        },
      );
      assert.equal(out.code, 0, out.stderr);
      assert.equal(newAttempts, 2);
      assert.equal(confirmAttempts, 2);
      assert.equal(center.passwordChanges.length, 1);
      assert.equal(center.userByUsername('alice')!.password, 'NewAlicePass2');
      assert.match(out.stdout, /新密码不符合策略/);
      assert.equal(outputOf(out).includes('NewAlicePass2'), false);
      assert.equal(outputOf(out).includes('short'), false);
    });
  } finally {
    await center.stop();
  }
});


test('interactive flow: choosing an existing PAT file skips login and PAT creation', async () => {
  const center = await startFakeCenter(certs);
  try {
    const alice = center.userByUsername('alice')!;
    const patToken = center.mintPat('alice', 'interactive-file-pat');
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      const patFile = writeSecretFile(dir, 'input.pat', `${patToken}\n`);
      const out = await runSetupWithIo(
        [
          '--install-dir',
          dir,
          '--center-url',
          center.url,
          '--listen-host',
          '127.0.0.1',
          '--listen-port',
          String(port),
          '--public-fetch-origin',
          `https://127.0.0.1:${port}/v1/files/content`,
          '--local-api-url',
          `https://127.0.0.1:${port}`,
          '--storage-dir',
          join(dir, 'storage'),
          '--allowed-origins',
          center.url,
          '--software-version',
          '0.1.0',
          '--heartbeat-interval-ms',
          '15000',
          '--ca-fingerprint',
          caFingerprintOf(certs),
        ],
        {
          interactive: true,
          env: { CONNECTOR_CA_TRUST_ROOT: makeFakeTrustRoot(dir, certs).root },
          answers: {
          '连接器对外固定 IP': '127.0.0.1',
          '额外 SAN': '',
            'MCP HTTP 回环端口': '',
            '安装到系统信任': 'n',
            'TLS 证书来源': '',
            '连接器身份': '',
            'PAT 来源': '2',
            'PAT 文件路径': patFile,
          },
        },
      );
      assert.equal(out.code, 0, out.stderr);
      assert.equal(center.requestsFor('/api/v1/auth/login').length, 0);
      assert.equal(center.requestsFor('/api/v1/pats/create').length, 0);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 1);
      assert.equal(center.requestsFor('/api/v1/connectors/certificate/issue').length, 1);
      assert.equal(center.patsForUser(alice.user_id).length, 1);
      assert.equal(readFileSync(join(dir, 'secrets', 'pat.txt'), 'utf8').trim(), patToken);
      assert.equal(out.prompts.some((q) => q.includes('PAT 文件路径')), true);
      assert.equal(outputOf(out).includes(patToken), false);
    });
  } finally {
    await center.stop();
  }
});


test('interactive flow: MCP port defaults to listen_port + 1, rejects conflicts/busy ports and re-prompts', async () => {
  const center = await startFakeCenter(certs);
  const blocker = net.createServer();
  try {
    const patToken = center.mintPat('alice', 'interactive-mcp-port');
    await withDir(async (dir) => {
      const port = await getFreePort('127.0.0.1');
      let blockedPort = await getFreePort('127.0.0.1');
      while (blockedPort === port || blockedPort === port + 1) blockedPort = await getFreePort('127.0.0.1');
      let chosenPort = await getFreePort('127.0.0.1');
      while (chosenPort === port || chosenPort === blockedPort || chosenPort === port + 1) {
        chosenPort = await getFreePort('127.0.0.1');
      }
      await new Promise<void>((resolvePromise, reject) => {
        blocker.once('error', reject);
        blocker.listen(blockedPort, '127.0.0.1', () => resolvePromise());
      });
      const patFile = writeSecretFile(dir, 'input.pat', `${patToken}\n`);
      let mcpAttempts = 0;
      const out = await runSetupWithIo(
        [
          '--install-dir',
          dir,
          '--center-url',
          center.url,
          '--listen-host',
          '127.0.0.1',
          '--listen-port',
          String(port),
          '--public-fetch-origin',
          `https://127.0.0.1:${port}/v1/files/content`,
          '--local-api-url',
          `https://127.0.0.1:${port}`,
          '--storage-dir',
          join(dir, 'storage'),
          '--allowed-origins',
          center.url,
          '--software-version',
          '0.1.0',
          '--heartbeat-interval-ms',
          '15000',
          '--ca-file',
          certs.caCert,
          '--pat-file',
          patFile,
        ],
        {
          interactive: true,
          env: { CONNECTOR_CA_TRUST_ROOT: makeFakeTrustRoot(dir, certs).root },
          answers: {
          '连接器对外固定 IP': '127.0.0.1',
          '额外 SAN': '',
            'MCP HTTP 回环端口': (question) => {
              mcpAttempts += 1;
              assert.ok(question.includes(`[${port + 1}]`), `default MCP port should be listen_port + 1 in ${question}`);
              if (mcpAttempts === 1) return String(port);
              if (mcpAttempts === 2) return String(blockedPort);
              return String(chosenPort);
            },
            'CA SHA-256 指纹': 'yes',
            '安装到系统信任': 'n',
            'TLS 证书来源': '',
            '连接器身份': '',
          },
        },
      );
      assert.equal(out.code, 0, out.stderr);
      assert.equal(out.stderr, '');
      assert.equal(mcpAttempts, 3);
      assert.match(out.stdout, /MCP 端口不能与连接器监听端口相同/);
      assert.match(out.stdout, /MCP HTTP 回环端口 \d+（127\.0\.0\.1）已被占用/);
      const rawConfig = JSON.parse(readFileSync(join(dir, 'connector.json'), 'utf8'));
      assert.equal(rawConfig.listen_port, port);
      assert.equal(rawConfig.mcp_listen_port, chosenPort);
      assert.equal(loadConfig(join(dir, 'connector.json')).mcp_listen_port, chosenPort);
      assert.equal(center.requestsFor('/api/v1/connectors/create').length, 1);
      assert.equal(outputOf(out).includes(patToken), false);
    });
  } finally {
    await new Promise<void>((resolvePromise) => blocker.close(() => resolvePromise()));
    await center.stop();
  }
});

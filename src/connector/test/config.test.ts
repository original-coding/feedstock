import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { ConfigError, deriveMcpListenPort, loadConfig, parseConfig } from '../src/config';
import { makeTempDir, removeDir } from './helpers/tmp';

const VALID = {
  connector_id: '11111111-2222-4333-8444-555555555555',
  credential: 'fsc_test_credential_0123456789',
  center_url: 'https://localhost:8443',
  ca_cert_file: '/abs/ca.crt',
  listen_host: '0.0.0.0',
  listen_port: 9443,
  tls_cert_file: '/abs/connector.crt',
  tls_key_file: '/abs/connector.key',
  public_fetch_origin: 'https://127.0.0.1:9443',
  external_ip: '127.0.0.1',
  extra_sans: [],
  local_api_url: 'https://127.0.0.1:9443',
  storage_dir: '/abs/storage',
  allowed_origins: ['https://localhost:8443'],
  software_version: '0.1.0',
  heartbeat_interval_ms: 15000,
};

function parse(overrides: Record<string, unknown> = {}) {
  return parseConfig({ ...VALID, ...overrides });
}

function expectConfigError(fn: () => unknown, field: string): ConfigError {
  try {
    fn();
  } catch (err) {
    assert.ok(err instanceof ConfigError, `expected ConfigError, got ${String(err)}`);
    assert.ok(
      err.issues.some((issue) => issue.field === field),
      `expected issue for field ${field}, got ${JSON.stringify(err.issues)}`,
    );
    return err;
  }
  assert.fail('expected ConfigError');
}

test('valid config parses and keeps all fields', () => {
  const config = parse();
  assert.equal(config.connector_id, VALID.connector_id);
  assert.equal(config.center_url, 'https://localhost:8443');
  assert.equal(config.listen_port, 9443);
  assert.deepEqual(config.allowed_origins, ['https://localhost:8443']);
  assert.equal(config.heartbeat_interval_ms, 15000);
  assert.equal(config.public_fetch_origin, 'https://127.0.0.1:9443');
  assert.equal(config.external_ip, '127.0.0.1');
  assert.equal(config.local_api_url, 'https://127.0.0.1:9443');
  assert.equal(config.storage_dir, '/abs/storage');
  assert.equal(config.mcp_listen_port, 9444, 'mcp_listen_port defaults to listen_port + 1');
});

test('config.example.json is valid', () => {
  const raw = JSON.parse(readFileSync(join(__dirname, '../config.example.json'), 'utf8'));
  const config = parseConfig(raw);
  assert.equal(config.listen_port, 9044);
  assert.equal(config.mcp_listen_port, 9045);
  assert.equal(config.heartbeat_interval_ms, 15000);
  assert.equal(config.local_api_url, 'https://127.0.0.1:9044');
  assert.deepEqual(config.allowed_origins, ['https://localhost:9043']);
});

test('optional fields get documented defaults', () => {
  const raw: Record<string, unknown> = { ...VALID };
  delete raw.local_api_url;
  delete raw.heartbeat_interval_ms;
  delete raw.allowed_origins;
  delete raw.ca_cert_file;
  const config = parseConfig(raw);
  assert.equal(config.public_fetch_origin, 'https://127.0.0.1:9443');
  assert.equal(config.external_ip, '127.0.0.1');
  assert.equal(config.local_api_url, 'https://127.0.0.1:9443');
  assert.equal(config.heartbeat_interval_ms, 15000);
  assert.deepEqual(config.allowed_origins, []);
  assert.equal(config.ca_cert_file, undefined);
  assert.equal(config.mcp_listen_port, 9444);
});

test('mcp_listen_port accepts a custom loopback port and rejects invalid or conflicting values', () => {
  const custom = parse({ mcp_listen_port: 19045 });
  assert.equal(custom.mcp_listen_port, 19045);
  // 65535 is a valid connector port only when mcp_listen_port is explicit.
  const top = parse({ listen_port: 65535, mcp_listen_port: 1 });
  assert.equal(top.mcp_listen_port, 1);
  assert.equal(deriveMcpListenPort(65535), undefined);
  for (const bad of [0, 65536, 9444.5, '9444', null, true, -1]) {
    expectConfigError(() => parse({ mcp_listen_port: bad }), 'mcp_listen_port');
  }
  // mcp_listen_port must not equal listen_port.
  const conflict = expectConfigError(() => parse({ mcp_listen_port: 9443 }), 'mcp_listen_port');
  assert.match(conflict.message, /must not equal listen_port/);
  // listen_port + 1 cannot be represented: require an explicit mcp_listen_port.
  const overflow = expectConfigError(() => parse({ listen_port: 65535 }), 'mcp_listen_port');
  assert.match(overflow.message, /listen_port \+ 1/);
  // An explicit mcp_listen_port next to listen_port 65535 is fine.
  expectConfigError(() => parseConfig({ ...VALID, listen_port: 65535, mcp_listen_port: 65535 }), 'mcp_listen_port');
});

test('relative file paths resolve against the config file directory', () => {
  const raw = {
    ...VALID,
    ca_cert_file: 'certs/ca.crt',
    tls_cert_file: 'certs/connector.crt',
    tls_key_file: 'certs/connector.key',
    storage_dir: 'data/storage',
  };
  const config = parseConfig(raw, { baseDir: '/srv/feedstock/connector' });
  assert.equal(config.ca_cert_file, '/srv/feedstock/connector/certs/ca.crt');
  assert.equal(config.tls_cert_file, '/srv/feedstock/connector/certs/connector.crt');
  assert.equal(config.tls_key_file, '/srv/feedstock/connector/certs/connector.key');
  assert.equal(config.storage_dir, '/srv/feedstock/connector/data/storage');
});

test('loadConfig reads JSON from disk relative to the config location', () => {
  const dir = makeTempDir('config-test-');
  try {
    mkdirSync(join(dir, 'conf'), { recursive: true });
    const file = join(dir, 'conf', 'connector.json');
    writeFileSync(
      file,
      JSON.stringify({ ...VALID, storage_dir: 'storage', ca_cert_file: undefined }),
    );
    const config = loadConfig(file);
    assert.equal(config.storage_dir, join(dir, 'conf', 'storage'));
    assert.equal(config.ca_cert_file, undefined);
    assert.equal(config.center_url, 'https://localhost:8443');
  } finally {
    removeDir(dir);
  }
});

test('loadConfig reports malformed JSON and missing files without echoing contents', () => {
  const dir = makeTempDir('config-test-');
  try {
    const bad = join(dir, 'bad.json');
    writeFileSync(bad, '{ "credential": "fsc_secret_should_not_leak", ');
    try {
      loadConfig(bad);
      assert.fail('expected ConfigError');
    } catch (err) {
      assert.ok(err instanceof ConfigError);
      assert.ok(!err.message.includes('fsc_secret_should_not_leak'));
      assert.ok(!JSON.stringify(err.issues).includes('fsc_secret_should_not_leak'));
    }
    expectConfigError(() => loadConfig(join(dir, 'missing.json')), 'config');
  } finally {
    removeDir(dir);
  }
});

test('rejects missing required fields', () => {
  for (const field of [
    'connector_id',
    'credential',
    'center_url',
    'listen_host',
    'listen_port',
    'tls_cert_file',
    'tls_key_file',
    'public_fetch_origin',
    'storage_dir',
    'software_version',
  ]) {
    const raw: Record<string, unknown> = { ...VALID };
    delete raw[field];
    expectConfigError(() => parseConfig(raw), field);
  }
});

test('rejects unknown fields (typos) and never echoes credential values', () => {
  const err = expectConfigError(() => parse({ centr_url: 'https://localhost:8443' }), 'centr_url');
  assert.ok(!err.message.includes(VALID.credential));
});

test('rejects non-https endpoints and malformed URLs', () => {
  expectConfigError(() => parse({ center_url: 'http://localhost:8443' }), 'center_url');
  expectConfigError(() => parse({ center_url: 'not a url' }), 'center_url');
  expectConfigError(() => parse({ public_fetch_origin: 'http://127.0.0.1:9443' }), 'public_fetch_origin');
  expectConfigError(() => parse({ public_fetch_origin: 'https://127.0.0.1:9443/' + 'a'.repeat(2100) }), 'public_fetch_origin');
  expectConfigError(() => parse({ public_fetch_origin: 'https://127.0.0.1:9443/v1/files/content' }), 'public_fetch_origin');
  expectConfigError(() => parse({ external_ip: 'not-an-ip' }), 'external_ip');
  expectConfigError(() => parse({ extra_sans: ['connector.example.test'] }), 'extra_sans[0]');
  expectConfigError(() => parse({ local_api_url: 'http://127.0.0.1:9443' }), 'local_api_url');
  expectConfigError(() => parse({ local_api_url: 'not a url' }), 'local_api_url');
});

test('rejects invalid ports, hosts, UUID, credential, and software version', () => {
  expectConfigError(() => parse({ listen_port: 0 }), 'listen_port');
  expectConfigError(() => parse({ listen_port: 70000 }), 'listen_port');
  expectConfigError(() => parse({ listen_port: 9443.5 }), 'listen_port');
  expectConfigError(() => parse({ listen_port: '9443' }), 'listen_port');
  expectConfigError(() => parse({ listen_host: '' }), 'listen_host');
  expectConfigError(() => parse({ connector_id: 'not-a-uuid' }), 'connector_id');
  expectConfigError(() => parse({ credential: '' }), 'credential');
  expectConfigError(() => parse({ credential: 'not-a-connector-credential' }), 'credential');
  expectConfigError(() => parse({ credential: 'fsc_has space' }), 'credential');
  expectConfigError(() => parse({ software_version: '' }), 'software_version');
  expectConfigError(() => parse({ software_version: 'v'.repeat(129) }), 'software_version');
});

test('rejects invalid heartbeat interval and storage paths', () => {
  expectConfigError(() => parse({ heartbeat_interval_ms: 0 }), 'heartbeat_interval_ms');
  expectConfigError(() => parse({ heartbeat_interval_ms: -5 }), 'heartbeat_interval_ms');
  expectConfigError(() => parse({ heartbeat_interval_ms: 1.5 }), 'heartbeat_interval_ms');
  expectConfigError(() => parse({ heartbeat_interval_ms: '15000' }), 'heartbeat_interval_ms');
  expectConfigError(() => parse({ storage_dir: '' }), 'storage_dir');
  expectConfigError(() => parse({ tls_cert_file: '' }), 'tls_cert_file');
  expectConfigError(() => parse({ ca_cert_file: '' }), 'ca_cert_file');
});

test('validates and normalizes allowed_origins', () => {
  const config = parse({ allowed_origins: ['https://localhost:8443/', 'https://web.example.test'] });
  assert.deepEqual(config.allowed_origins, ['https://localhost:8443', 'https://web.example.test']);
  expectConfigError(() => parse({ allowed_origins: 'https://localhost:8443' }), 'allowed_origins');
  expectConfigError(() => parse({ allowed_origins: ['not a url'] }), 'allowed_origins[0]');
  expectConfigError(() => parse({ allowed_origins: ['https://localhost:8443/path'] }), 'allowed_origins[0]');
  expectConfigError(() => parse({ allowed_origins: ['https://user:pass@localhost:8443'] }), 'allowed_origins[0]');
});

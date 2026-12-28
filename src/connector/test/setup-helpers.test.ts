import { test } from 'node:test';
import assert from 'node:assert/strict';
import { X509Certificate } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { join, win32 } from 'node:path';
import {
  deriveSubjectAltNames,
  detectLinuxDistro,
  detectSystemTrustTarget,
  inspectSystemTrust,
  installSystemTrust,
  normalizeFingerprint,
  parseCertificatePemBlocks,
  type SystemTrustEnv,
} from '../src/setup-tls';
import { defaultListenPortFor, resolveSetupLayout } from '../src/setup';
import { makeTempDir, removeDir } from './helpers/tmp';
import { createSelfSignedCa } from './helpers/setup-certs';

const LOOPBACK = ['dns:localhost', 'ip:127.0.0.1'];

test('生产默认端口按平台隔离：Linux 9044、Windows 9045', () => {
  assert.equal(defaultListenPortFor('linux'), 9044);
  assert.equal(defaultListenPortFor('win32'), 9045);
  assert.notEqual(defaultListenPortFor('linux'), defaultListenPortFor('win32'));
});

const CONNECTOR_DOMAIN = 'a1b2c3d4.feedstock-connector.internal';

test('SAN derivation: required connector identity, loopback and listen/local API hosts', () => {
  assert.deepEqual(
    deriveSubjectAltNames({
      publicFetchOrigin: 'https://127.0.0.1:9443',
      connectorDomain: CONNECTOR_DOMAIN,
      externalIp: '127.0.0.1',
      listenHost: '0.0.0.0',
      localApiUrl: 'https://127.0.0.1:9443',
    }),
    [...LOOPBACK, `dns:${CONNECTOR_DOMAIN}`],
  );

  assert.deepEqual(
    deriveSubjectAltNames({
      publicFetchOrigin: `https://${CONNECTOR_DOMAIN}:9443`,
      connectorDomain: CONNECTOR_DOMAIN,
      externalIp: '127.0.0.1',
      listenHost: '0.0.0.0',
      localApiUrl: 'https://127.0.0.1:9443',
    }),
    [...LOOPBACK, `dns:${CONNECTOR_DOMAIN}`],
  );

  assert.deepEqual(
    deriveSubjectAltNames({
      publicFetchOrigin: 'https://192.168.1.20:9443',
      connectorDomain: CONNECTOR_DOMAIN,
      externalIp: '192.168.1.20',
      listenHost: '0.0.0.0',
      localApiUrl: 'https://127.0.0.1:9443',
    }),
    [...LOOPBACK, `dns:${CONNECTOR_DOMAIN}`, 'ip:192.168.1.20'],
  );

  assert.deepEqual(
    deriveSubjectAltNames({
      publicFetchOrigin: 'https://127.0.0.1:9443',
      connectorDomain: CONNECTOR_DOMAIN,
      externalIp: '127.0.0.1',
      listenHost: '192.168.1.21',
      localApiUrl: 'https://192.168.1.21:9443',
    }),
    [...LOOPBACK, `dns:${CONNECTOR_DOMAIN}`, 'ip:192.168.1.21'],
  );

  // IPv6 literals are canonicalized; wildcard listen hosts are not added.
  assert.deepEqual(
    deriveSubjectAltNames({
      publicFetchOrigin: 'https://[2001:DB8::1]:9443',
      connectorDomain: CONNECTOR_DOMAIN,
      externalIp: '2001:DB8::1',
      listenHost: '::',
      localApiUrl: 'https://[::1]:9443',
    }),
    [...LOOPBACK, `dns:${CONNECTOR_DOMAIN}`, 'ip:2001:db8::1', 'ip:::1'],
  );

  // Optional extra SANs are accepted only when explicitly supplied.
  assert.deepEqual(
    deriveSubjectAltNames({
      publicFetchOrigin: 'https://connector.example.test:9443',
      connectorDomain: CONNECTOR_DOMAIN,
      externalIp: '192.168.1.20',
      listenHost: '0.0.0.0',
      localApiUrl: 'https://127.0.0.1:9443',
      extraSans: ['dns:connector.example.test'],
    }),
    [...LOOPBACK, `dns:${CONNECTOR_DOMAIN}`, 'dns:connector.example.test', 'ip:192.168.1.20'],
  );
});

test('SAN derivation: rejects public/local API hosts outside the derived scope and invalid names', () => {
  assert.throws(
    () =>
      deriveSubjectAltNames({
        publicFetchOrigin: 'https://127.0.0.1:9443',
        connectorDomain: CONNECTOR_DOMAIN,
        externalIp: '127.0.0.1',
        listenHost: '0.0.0.0',
        localApiUrl: 'https://192.168.1.30:9443',
      }),
    /local_api_url/,
  );

  assert.throws(
    () =>
      deriveSubjectAltNames({
        publicFetchOrigin: 'https://connector.example.test:9443',
        connectorDomain: CONNECTOR_DOMAIN,
        externalIp: '127.0.0.1',
        listenHost: '0.0.0.0',
        localApiUrl: 'https://127.0.0.1:9443',
      }),
    /public_fetch_origin.*SAN/,
  );

  assert.throws(
    () =>
      deriveSubjectAltNames({
        publicFetchOrigin: 'https://127.0.0.1:9443',
        connectorDomain: CONNECTOR_DOMAIN,
        externalIp: '127.0.0.1',
        listenHost: 'bad host',
        localApiUrl: 'https://127.0.0.1:9443',
      }),
    /listen_host/,
  );
});

test('fingerprint normalization accepts canonical, uppercase/colon and prefixed forms', () => {
  const canonical = 'a'.repeat(64);
  assert.equal(normalizeFingerprint(canonical), canonical);
  assert.equal(normalizeFingerprint(canonical.toUpperCase()), canonical);
  assert.equal(
    normalizeFingerprint(canonical.toUpperCase().replace(/(..)(?=.)/g, '$1:')),
    canonical,
  );
  assert.equal(normalizeFingerprint(`sha256:${canonical}`), canonical);
  assert.equal(normalizeFingerprint('  ' + canonical + '\n'), canonical);
  assert.equal(normalizeFingerprint('a'.repeat(63)), undefined);
  assert.equal(normalizeFingerprint('g'.repeat(64)), undefined);
  assert.equal(normalizeFingerprint(''), undefined);
});

test('PEM parsing accepts certificate chains (CRLF tolerant) and rejects non-certificate blocks', () => {
  const certA = '-----BEGIN CERTIFICATE-----\nQUFB\n-----END CERTIFICATE-----\n';
  const certB = '-----BEGIN CERTIFICATE-----\nQkJC\n-----END CERTIFICATE-----\n';
  assert.deepEqual(parseCertificatePemBlocks(certA), [certA]);
  assert.deepEqual(parseCertificatePemBlocks(certA.replace(/\n/g, '\r\n')), [certA]);
  assert.deepEqual(parseCertificatePemBlocks(certA + certB), [certA, certB]);
  assert.throws(() => parseCertificatePemBlocks(''), /证书/);
  assert.throws(() => parseCertificatePemBlocks(`${certA}trailing`), /证书/);
  assert.throws(
    () => parseCertificatePemBlocks(`-----BEGIN PRIVATE KEY-----\nQUFB\n-----END PRIVATE KEY-----\n`),
    /证书/,
  );
  assert.throws(() => parseCertificatePemBlocks(`-----BEGIN PUBLIC KEY-----\nQUFB\n-----END PUBLIC KEY-----\n`), /证书/);
});

test('setup layout defaults and Windows-style path resolution', () => {
  const posix = resolveSetupLayout({ installDir: '/opt/feedstock-connector' });
  assert.equal(posix.installDir, '/opt/feedstock-connector');
  assert.equal(posix.configPath, '/opt/feedstock-connector/connector.json');
  assert.equal(posix.secretsDir, '/opt/feedstock-connector/secrets');
  assert.equal(posix.storageDir, '/opt/feedstock-connector/storage');
  assert.equal(posix.patOutputFile, '/opt/feedstock-connector/secrets/pat.txt');
  assert.equal(posix.caOutputFile, join(posix.secretsDir, 'ca.crt'));
  assert.equal(posix.tlsCertOutputFile, join(posix.secretsDir, 'tls.crt'));
  assert.equal(posix.tlsKeyOutputFile, join(posix.secretsDir, 'tls.key'));

  const fromConfig = resolveSetupLayout({ configPath: '/etc/feedstock/connector.json' });
  assert.equal(fromConfig.installDir, '/etc/feedstock');
  assert.equal(fromConfig.secretsDir, '/etc/feedstock/secrets');
  assert.equal(fromConfig.storageDir, '/etc/feedstock/storage');

  const win = resolveSetupLayout(
    { installDir: 'C:\\feedstock\\connector', patOutputFile: 'D:\\secrets\\pat.txt' },
    win32,
  );
  assert.equal(win.configPath, 'C:\\feedstock\\connector\\connector.json');
  assert.equal(win.secretsDir, 'C:\\feedstock\\connector\\secrets');
  assert.equal(win.storageDir, 'C:\\feedstock\\connector\\storage');
  assert.equal(win.patOutputFile, 'D:\\secrets\\pat.txt');
  assert.equal(win.tlsCertOutputFile, 'C:\\feedstock\\connector\\secrets\\tls.crt');
  assert.equal(win.caOutputFile.includes('/'), false);

  const winFromConfig = resolveSetupLayout({ configPath: 'C:\\ProgramData\\feedstock\\connector.json' }, win32);
  assert.equal(winFromConfig.installDir, 'C:\\ProgramData\\feedstock');
  assert.equal(winFromConfig.configPath, 'C:\\ProgramData\\feedstock\\connector.json');
});

test('system trust target: Linux distros, Windows certutil and unsupported platforms', () => {
  const envFor = (root: string, platform: NodeJS.Platform = 'linux', elevated = false): SystemTrustEnv => ({
    platform,
    elevated,
    rootPrefix: root,
    pathExists: () => true,
    readFile: () => Buffer.from(''),
    run: () => ({ status: 0 }),
  });

  // Debian/Ubuntu, RHEL/Fedora, SUSE, Arch and Alpine targets use their own anchor/update commands.
  const cases: Array<[string, string, string, string]> = [
    ['debian', 'ID=ubuntu\n', 'update-ca-certificates', '/usr/local/share/ca-certificates/feedstock-connector-ca.crt'],
    ['rhel', 'ID=fedora\n', 'update-ca-trust extract', '/etc/pki/ca-trust/source/anchors/feedstock-connector-ca.crt'],
    ['suse', 'ID=opensuse-leap\n', 'update-ca-certificates', '/etc/pki/trust/anchors/feedstock-connector-ca.crt'],
    ['arch', 'ID=arch\n', 'trust extract-compat', '/etc/ca-certificates/trust-source/anchors/feedstock-connector-ca.crt'],
    ['alpine', 'ID=alpine\n', 'update-ca-certificates', '/usr/local/share/ca-certificates/feedstock-connector-ca.crt'],
  ];
  for (const [distro, osRelease, update, anchor] of cases) {
    const root = `/fake-root-${distro}`;
    const files = new Map<string, string>([
      [`${root}/etc/os-release`, osRelease],
      [`${root}${anchor}`, 'x'],
    ]);
    const env: SystemTrustEnv = {
      ...envFor(root),
      pathExists: (p) => files.has(p),
      readFile: (p) => Buffer.from(files.get(p) ?? ''),
    };
    assert.equal(detectLinuxDistro(root, env), distro);
    const target = detectSystemTrustTarget(env, '/tmp/ca.crt');
    assert.equal(target.supported, true);
    assert.equal(target.label.length > 0, true);
    assert.equal(target.anchor, `${root}${anchor}`);
    assert.equal(target.updateCommand?.join(' '), update);
    assert.match(target.manual, /sudo install -m 0644 "\/tmp\/ca\.crt"/);
    assert.match(target.manual, new RegExp(update.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')));
  }

  const win = detectSystemTrustTarget(envFor('', 'win32', false), 'C:\\feedstock\\secrets\\ca.crt');
  assert.equal(win.supported, true);
  assert.equal(win.store, 'CurrentUser\\Root');
  assert.match(win.manual, /certutil -user -addstore Root/);
  const winAdmin = detectSystemTrustTarget(envFor('', 'win32', true), 'C:\\feedstock\\secrets\\ca.crt');
  assert.equal(winAdmin.store, 'LocalMachine\\Root');
  assert.match(winAdmin.manual, /certutil -addstore Root/);

  const mac = detectSystemTrustTarget(envFor('', 'darwin'), '/tmp/ca.crt');
  assert.equal(mac.supported, false);
  assert.match(mac.manual, /keychain|钥匙串/i);

  // Unknown distro: unsupported and never claims trust.
  const unknown = detectSystemTrustTarget({ ...envFor('/empty-root'), pathExists: () => false }, '/tmp/ca.crt');
  assert.equal(unknown.supported, false);
  assert.equal(unknown.distro, 'unknown');
});

test('system trust inspection: Linux bundle, anchor fallback, Windows stores and missing CA', () => {
  const tmp = makeTempDir('trust-inspect-');
  try {
    const ca = createSelfSignedCa(tmp, 'deploy-ca');
    const other = createSelfSignedCa(tmp, 'other-ca');
    const caPem = readFileSync(ca.certPath, 'utf8');
    const otherPem = readFileSync(other.certPath, 'utf8');
    const root = '/fake-root';
    const anchor = `${root}/usr/local/share/ca-certificates/feedstock-connector-ca.crt`;
    const bundle = `${root}/etc/ssl/certs/ca-certificates.crt`;

    const makeEnv = (files: Map<string, string>, overrides: Partial<SystemTrustEnv> = {}): SystemTrustEnv => ({
      platform: 'linux',
      elevated: false,
      rootPrefix: root,
      pathExists: (p) => files.has(p),
      readFile: (p) => Buffer.from(files.get(p) ?? ''),
      run: () => ({ status: 0 }),
      ...overrides,
    });
    const baseFiles = (): Map<string, string> =>
      new Map([
        [`${root}/etc/os-release`, 'ID=ubuntu\n'],
        [bundle, otherPem],
        [`${root}/usr/local/share/ca-certificates/.keep`, ''],
      ]);

    // Bundle contains the CA -> trusted; bundle contains only another CA -> untrusted.
    const trustedFiles = baseFiles();
    trustedFiles.set(bundle, caPem);
    const trusted = inspectSystemTrust({ caFile: '/tmp/ca.crt', caPem }, makeEnv(trustedFiles));
    assert.equal(trusted.status, 'trusted');
    assert.equal(trusted.store, anchor);
    assert.match(trusted.detail, /系统 CA bundle/);

    const untrusted = inspectSystemTrust({ caFile: '/tmp/ca.crt', caPem }, makeEnv(baseFiles()));
    assert.equal(untrusted.status, 'untrusted');
    assert.match(untrusted.detail, /不在系统 CA bundle/);
    assert.match(untrusted.manual, /update-ca-certificates/);

    // Bundle missing -> fallback to a matching anchor file.
    const fallbackFiles = baseFiles();
    fallbackFiles.delete(bundle);
    fallbackFiles.set(anchor, caPem);
    const fallback = inspectSystemTrust({ caFile: '/tmp/ca.crt', caPem }, makeEnv(fallbackFiles));
    assert.equal(fallback.status, 'trusted');
    assert.match(fallback.detail, /锚文件/);
    fallbackFiles.set(anchor, otherPem);
    const fallbackMismatch = inspectSystemTrust({ caFile: '/tmp/ca.crt', caPem }, makeEnv(fallbackFiles));
    assert.equal(fallbackMismatch.status, 'untrusted');

    // Missing / invalid CA files never report trusted.
    assert.equal(inspectSystemTrust({ caFile: '/nonexistent/ca.crt' }, makeEnv(baseFiles())).status, 'ca_missing');
    assert.equal(inspectSystemTrust({ caFile: '/tmp/ca.crt', caPem: 'not a cert' }, makeEnv(baseFiles())).status, 'ca_missing');

    // Windows: CurrentUser or LocalMachine Root containing the thumbprint -> trusted; else untrusted.
    const caCert = new X509Certificate(caPem);
    const thumbprint = caCert.fingerprint.replace(/:/g, '').toUpperCase();
    const winRuns: Array<{ command: string; args: string[] }> = [];
    const winEnv = (current: boolean, machine: boolean): SystemTrustEnv => ({
      platform: 'win32',
      elevated: false,
      pathExists: (p) => p === 'C:\\ca.crt',
      readFile: () => Buffer.from(caPem),
      run: (command, args) => {
        winRuns.push({ command, args });
        const script = args[args.length - 1] ?? '';
        if (!args.includes('-Command')) return { status: 1 };
        assert.equal(script.includes(thumbprint), true, 'thumbprint must be checked');
        if (script.includes('CurrentUser')) return { status: current ? 0 : 1 };
        if (script.includes('LocalMachine')) return { status: machine ? 0 : 1 };
        return { status: 1 };
      },
    });
    const winCurrent = inspectSystemTrust('C:\\ca.crt', winEnv(true, false));
    assert.equal(winCurrent.status, 'trusted');
    assert.equal(winCurrent.store, 'CurrentUser\\Root');
    const winMachine = inspectSystemTrust('C:\\ca.crt', winEnv(false, true));
    assert.equal(winMachine.status, 'trusted');
    assert.equal(winMachine.store, 'LocalMachine\\Root');
    const winNone = inspectSystemTrust('C:\\ca.crt', winEnv(false, false));
    assert.equal(winNone.status, 'untrusted');
    assert.match(winNone.detail, /CurrentUser\\Root|LocalMachine\\Root/);
    assert.equal(inspectSystemTrust('C:\\missing.crt', winEnv(false, false)).status, 'ca_missing');
  } finally {
    removeDir(tmp);
  }
});

test('system trust installation: non-root, sudo, recheck failures and Windows certutil are reported accurately', () => {
  const tmp = makeTempDir('trust-install-');
  try {
    const ca = createSelfSignedCa(tmp, 'deploy-ca');
    const other = createSelfSignedCa(tmp, 'other-ca');
    const caPem = readFileSync(ca.certPath, 'utf8');
    const otherPem = readFileSync(other.certPath, 'utf8');
    const root = '/fake-root';
    const anchor = `${root}/usr/local/share/ca-certificates/feedstock-connector-ca.crt`;
    const bundle = `${root}/etc/ssl/certs/ca-certificates.crt`;
    const anchorDir = `${root}/usr/local/share/ca-certificates`;

    const cleanFiles = (): Map<string, string> =>
      new Map([
        [`${root}/etc/os-release`, 'ID=ubuntu\n'],
        [bundle, otherPem],
      ]);
    const makeEnv = (
      files: Map<string, string>,
      runs: string[][],
      options: { elevated?: boolean; failCopy?: boolean; failUpdate?: boolean; allowPassword?: boolean } = {},
    ): SystemTrustEnv => ({
      platform: 'linux',
      elevated: options.elevated ?? false,
      rootPrefix: root,
      pathExists: (p) => p === '/tmp/ca.crt' || p === anchorDir || files.has(p),
      readFile: (p) => Buffer.from(p === '/tmp/ca.crt' ? caPem : (files.get(p) ?? '')),
      run: (command, args, runOptions) => {
        runs.push([command, ...args, ...(runOptions?.interactive === true ? ['<interactive>'] : [])]);
        let rest = [...args];
        if (command === 'sudo') {
          while (rest[0] === '-n' || rest[0] === '-u') rest = rest.slice(rest[0] === '-n' ? 1 : 2);
          command = rest.shift() as string;
        }
        if (command === 'install') {
          if (options.failCopy === true) return { status: 1 };
          const sep = rest.indexOf('--');
          const operands = sep >= 0 ? rest.slice(sep + 1) : rest.filter((part) => !part.startsWith('-') && part !== '0644');
          files.set(operands[1] as string, caPem);
          return { status: 0 };
        }
        if (command === 'update-ca-certificates') {
          if (options.failUpdate === true) return { status: 1 };
          files.set(bundle, `${files.get(bundle) ?? ''}\n${files.get(anchor) ?? ''}`);
          return { status: 0 };
        }
        return { status: 1 };
      },
    });

    // Non-root non-interactive: `sudo -n` copy failure -> not installed, manual command, no false success.
    {
      const runs: string[][] = [];
      const files = cleanFiles();
      const result = installSystemTrust('/tmp/ca.crt', makeEnv(files, runs, { failCopy: true }));
      assert.equal(result.installed, false);
      assert.match(result.message, /root|权限/);
      assert.match(result.manual ?? '', /update-ca-certificates/);
      assert.deepEqual(runs[0], ['sudo', '-n', 'install', '-m', '0644', '--', '/tmp/ca.crt', anchor]);
      assert.equal(files.has(bundle) && files.get(bundle) === otherPem, true, 'bundle must be untouched on failure');
    }

    // Non-root non-interactive: `sudo -n` success and recheck passes -> installed.
    {
      const runs: string[][] = [];
      const files = cleanFiles();
      const result = installSystemTrust('/tmp/ca.crt', makeEnv(files, runs));
      assert.equal(result.installed, true, result.message);
      assert.equal(result.store, anchor);
      assert.deepEqual(runs[0]?.slice(0, 3), ['sudo', '-n', 'install']);
      assert.deepEqual(runs[1], ['sudo', '-n', 'update-ca-certificates']);
      assert.equal(files.get(bundle)?.includes(caPem), true);
    }

    // Interactive: bare `sudo` is used and marked interactive so it may prompt for a password.
    {
      const runs: string[][] = [];
      const files = cleanFiles();
      const result = installSystemTrust('/tmp/ca.crt', makeEnv(files, runs), { allowPassword: true });
      assert.equal(result.installed, true, result.message);
      assert.deepEqual(runs[0]?.slice(0, 2), ['sudo', 'install']);
      assert.equal(runs[0]?.includes('<interactive>'), true);
    }

    // Elevated: no sudo prefix; update failure is reported honestly.
    {
      const runs: string[][] = [];
      const files = cleanFiles();
      const failed = installSystemTrust('/tmp/ca.crt', makeEnv(files, runs, { elevated: true, failUpdate: true }));
      assert.equal(failed.installed, false);
      assert.match(failed.message, /更新系统信任库失败/);
      assert.match(failed.manual ?? '', /update-ca-certificates/);
      assert.deepEqual(runs[0]?.slice(0, 3), ['install', '-m', '0644']);
    }

    // Update command "succeeds" but recheck still misses the CA -> not installed.
    {
      const runs: string[][] = [];
      const files = cleanFiles();
      const env: SystemTrustEnv = {
        ...makeEnv(files, runs, { elevated: true }),
        run: (command, args) => {
          runs.push([command, ...args]);
          if (command === 'install') {
            files.set(anchor, caPem);
            return { status: 0 };
          }
          return { status: 0 };
        },
      };
      const result = installSystemTrust('/tmp/ca.crt', env);
      assert.equal(result.installed, false);
      assert.match(result.message, /安装后复检/);
    }

    // Windows non-elevated: current-user store via `certutil -user`; recheck through PowerShell.
    {
      const runs: Array<{ command: string; args: string[] }> = [];
      let storeSet: 'none' | 'CurrentUser' | 'LocalMachine' = 'none';
      const env: SystemTrustEnv = {
        platform: 'win32',
        elevated: false,
        pathExists: (p) => p === 'C:\\ca.crt',
        readFile: () => Buffer.from(caPem),
        run: (command, args) => {
          runs.push({ command, args });
          if (command === 'certutil') {
            storeSet = args.includes('-user') ? 'CurrentUser' : 'LocalMachine';
            return { status: 0 };
          }
          if (command === 'powershell.exe') {
            const script = args[args.length - 1] ?? '';
            const want = script.includes('CurrentUser') ? 'CurrentUser' : 'LocalMachine';
            return { status: storeSet === want ? 0 : 1 };
          }
          return { status: 1 };
        },
      };
      const result = installSystemTrust('C:\\ca.crt', env);
      assert.equal(result.installed, true, result.message);
      assert.equal(result.store, 'CurrentUser\\Root');
      const certutilRun = runs.find((entry) => entry.command === 'certutil');
      assert.deepEqual(certutilRun?.args, ['-user', '-addstore', 'Root', 'C:\\ca.crt']);
    }

    // Windows elevated: machine store via `certutil -addstore`; failure is reported.
    {
      const runs: Array<{ command: string; args: string[] }> = [];
      let machineSet = false;
      const env: SystemTrustEnv = {
        platform: 'win32',
        elevated: true,
        pathExists: () => true,
        readFile: () => Buffer.from(caPem),
        run: (command, args) => {
          runs.push({ command, args });
          if (command === 'certutil') {
            machineSet = true;
            return { status: 0 };
          }
          if (command === 'powershell.exe') return { status: machineSet && args[args.length - 1]?.includes('LocalMachine') ? 0 : 1 };
          return { status: 1 };
        },
      };
      const result = installSystemTrust('C:\\ca.crt', env);
      assert.equal(result.installed, true, result.message);
      assert.equal(result.store, 'LocalMachine\\Root');
      const certutilRun = runs.find((entry) => entry.command === 'certutil');
      assert.deepEqual(certutilRun?.args, ['-addstore', 'Root', 'C:\\ca.crt']);

      const failEnv: SystemTrustEnv = {
        ...env,
        run: (command, args) => {
          runs.push({ command, args });
          return command === 'certutil' ? { status: 1 } : { status: 1 };
        },
      };
      const failed = installSystemTrust('C:\\ca.crt', failEnv);
      assert.equal(failed.installed, false);
      assert.match(failed.message, /失败|未安装/);
      assert.match(failed.manual ?? '', /certutil/);
    }

    // Already trusted: nothing is executed and no false install is reported.
    {
      const runs: string[][] = [];
      const files = cleanFiles();
      files.set(bundle, caPem);
      const result = installSystemTrust('/tmp/ca.crt', makeEnv(files, runs));
      assert.equal(result.installed, true);
      assert.equal(result.already, true);
      assert.equal(runs.length, 0);
      assert.match(result.message, /无需安装/);
    }
  } finally {
    removeDir(tmp);
  }
});

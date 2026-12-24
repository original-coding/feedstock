// Local MCP HTTP port configuration, startup failure and shutdown behaviour:
// default listen_port + 1 derivation, explicit mcp_listen_port, occupied-port startup failure
// (no fallback, HTTPS listener closed), conflict guard, and closing both listeners.

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import net from 'node:net';
import { startConnector } from '../src/app';
import { generateTestCerts, type TestCerts } from './helpers/certs';
import { expectJsonRpc, initializeRequest, postMcp } from './helpers/mcp-client';
import { getFreePort, startStack } from './helpers/stack';
import { makeTempDir, removeDir } from './helpers/tmp';

let certDir: string;
let certs: TestCerts;

before(() => {
  certDir = makeTempDir('certs-mcp-port-');
  certs = generateTestCerts(certDir);
});
after(() => removeDir(certDir));

function bindServer(port: number, host = '127.0.0.1'): Promise<net.Server> {
  return new Promise<net.Server>((resolvePromise, reject) => {
    const server = net.createServer();
    server.once('error', reject);
    server.listen(port, host, () => resolvePromise(server));
  });
}

function canBind(port: number, host = '127.0.0.1'): Promise<boolean> {
  return new Promise<boolean>((resolvePromise) => {
    const server = net.createServer();
    server.once('error', () => resolvePromise(false));
    server.listen(port, host, () => server.close(() => resolvePromise(true)));
  });
}

function connectable(port: number, host = '127.0.0.1', timeoutMs = 1000): Promise<boolean> {
  return new Promise<boolean>((resolvePromise) => {
    const socket = net.connect({ host, port });
    const timer = setTimeout(() => {
      socket.destroy();
      resolvePromise(false);
    }, timeoutMs);
    socket.once('connect', () => {
      clearTimeout(timer);
      socket.destroy();
      resolvePromise(true);
    });
    socket.once('error', () => {
      clearTimeout(timer);
      resolvePromise(false);
    });
  });
}

test('mcp_listen_port defaults to listen_port + 1 when omitted from connector.json', async () => {
  // Pick a base port whose successor is free so the derived MCP port can bind.
  let basePort = 0;
  for (let attempt = 0; attempt < 20; attempt += 1) {
    const candidate = await getFreePort('127.0.0.1');
    if (candidate < 65535 && (await canBind(candidate + 1))) {
      basePort = candidate;
      break;
    }
  }
  assert.ok(basePort > 0, 'could not find an adjacent free port pair');
  const stack = await startStack({ certs, listenPort: basePort, mcpPort: null, heartbeatIntervalMs: 3_600_000 });
  try {
    const raw = JSON.parse(readFileSync(stack.configPath, 'utf8'));
    assert.equal('mcp_listen_port' in raw, false, 'test config must omit mcp_listen_port');
    assert.equal(stack.config.mcp_listen_port, stack.port + 1);
    assert.equal(stack.mcpPort, stack.port + 1);
    assert.equal(await connectable(stack.mcpPort), true, 'default MCP port must be listening');

    const res = await postMcp(stack, initializeRequest(), { protocolVersion: null });
    expectJsonRpc(res);
  } finally {
    await stack.cleanup();
  }
});

test('an explicit mcp_listen_port binds only that loopback port while HTTPS keeps its own port', async () => {
  const customMcpPort = await getFreePort('127.0.0.1');
  const stack = await startStack({ certs, mcpPort: customMcpPort, heartbeatIntervalMs: 3_600_000 });
  try {
    assert.equal(stack.config.mcp_listen_port, customMcpPort);
    assert.notEqual(customMcpPort, stack.port);
    assert.equal(await connectable(stack.port), true, 'HTTPS port must be listening');
    assert.equal(await connectable(stack.mcpPort), true, 'custom MCP port must be listening');
    // Default port (listen_port + 1) is not bound when an explicit MCP port is configured.
    if (customMcpPort !== stack.port + 1) {
      assert.equal(await connectable(stack.port + 1, '127.0.0.1', 400), false);
    }
    // A plain-HTTP request with the default Host reaches the MCP endpoint.
    expectJsonRpc(await postMcp(stack, { jsonrpc: '2.0', id: 1, method: 'ping' }));
  } finally {
    await stack.cleanup();
  }
});

test('an occupied mcp_listen_port fails startup with a clear error, no fallback and HTTPS closed', async () => {
  const stack = await startStack({ certs, autoStart: false, heartbeatIntervalMs: 3_600_000 });
  let blocker: net.Server | undefined;
  try {
    blocker = await bindServer(stack.mcpPort);
    await assert.rejects(
      stack.startConnector(),
      (err: Error) => {
        assert.match(err.message, /failed to start local MCP HTTP listener/);
        assert.match(err.message, new RegExp(`127\\.0\\.0\\.1:${stack.mcpPort}`));
        assert.match(err.message, /EADDRINUSE/);
        assert.match(err.message, /mcp_listen_port/);
        assert.match(err.message, /no automatic fallback/, 'must not silently fall back to another port or HTTPS-only');
        return true;
      },
    );
    // Neither listener is left open: the HTTPS port can be bound again and no MCP fallback port exists.
    assert.equal(await canBind(stack.port), true, 'HTTPS listener must be closed after the MCP bind failure');
    assert.equal(stack.connector, undefined, 'no connector handle is returned on startup failure');
  } finally {
    if (blocker) await new Promise<void>((resolvePromise) => blocker!.close(() => resolvePromise()));
    await stack.cleanup();
  }
});

test('mcp_listen_port equal to listen_port is rejected before any listener starts', async () => {
  const stack = await startStack({ certs, autoStart: false, heartbeatIntervalMs: 3_600_000 });
  try {
    const conflicting = { ...stack.config, mcp_listen_port: stack.port };
    await assert.rejects(
      startConnector(conflicting, { configPath: stack.configPath }),
      /mcp_listen_port must not equal listen_port/,
    );
    assert.equal(await canBind(stack.port), true);
    assert.equal(await canBind(stack.mcpPort), true);
  } finally {
    await stack.cleanup();
  }
});

test('stopping the connector closes both the HTTPS and MCP HTTP listeners', async () => {
  const stack = await startStack({ certs, heartbeatIntervalMs: 3_600_000 });
  try {
    assert.equal(await connectable(stack.port), true);
    assert.equal(await connectable(stack.mcpPort), true);
    await stack.stopConnector();
    assert.equal(await canBind(stack.port), true, 'HTTPS listener must be closed on stop');
    assert.equal(await canBind(stack.mcpPort), true, 'MCP HTTP listener must be closed on stop');
    assert.equal(await connectable(stack.port, '127.0.0.1', 400), false);
    assert.equal(await connectable(stack.mcpPort, '127.0.0.1', 400), false);
  } finally {
    await stack.cleanup();
  }
});

'use strict';
// 供 run.sh 探测 e2e-state 对应的状态连接器是否在线（不打印任何秘密）：
//  - 中心 /connectors/list 的 online 受 60s 离线宽限期影响：连接器进程刚停止时仍可能短暂显示 online；
//  - 因此对 state connector_config 的本地 HTTPS 监听再做一次实际请求（用 state 的部署 CA 校验证书），
//    避免把已停止的连接器误判为在线而跳过启动。非本地监听地址仅依赖中心在线状态。
const fs = require('node:fs');
const https = require('node:https');
const { loadState, stateConnector } = require('./env.cjs');
const { isConnectorOnline } = require('./api.cjs');

function localTarget(cfg) {
  if (!cfg || !Number.isInteger(cfg.listen_port) || cfg.listen_port < 1 || cfg.listen_port > 65535) return null;
  let host = cfg.listen_host || '127.0.0.1';
  if (host === '0.0.0.0' || host === '::' || host === '') host = '127.0.0.1';
  if (!['127.0.0.1', 'localhost', '::1'].includes(host)) return null;
  return { host, port: cfg.listen_port };
}

// 任意 HTTP 响应（含 404 problem）都说明连接器 HTTPS 监听存活且证书链可信；只在超时/连接失败/证书不匹配时为 false。
function probeHttps(state, target, timeoutMs = 2000) {
  return new Promise((resolve) => {
    let ca;
    try {
      ca = state.ca_cert ? fs.readFileSync(state.ca_cert) : undefined;
    } catch {
      ca = undefined;
    }
    let done = false;
    const finish = (ok) => {
      if (done) return;
      done = true;
      resolve(ok);
    };
    let req;
    try {
      req = https.request(
        {
          host: target.host,
          port: target.port,
          path: '/',
          method: 'GET',
          ca,
          rejectUnauthorized: Boolean(ca),
          timeout: timeoutMs,
          headers: { Connection: 'close' },
        },
        (res) => {
          res.resume();
          res.once('end', () => finish(true));
          res.once('error', () => finish(false));
        },
      );
    } catch {
      finish(false);
      return;
    }
    req.once('timeout', () => {
      req.destroy();
      finish(false);
    });
    req.once('error', () => finish(false));
    req.end();
  });
}

(async () => {
  const state = loadState();
  let connectorId = null;
  let cfg = null;
  if (state.connector_config && fs.existsSync(state.connector_config)) {
    try {
      cfg = JSON.parse(fs.readFileSync(state.connector_config, 'utf8'));
      if (cfg && cfg.connector_id) connectorId = cfg.connector_id;
    } catch {
      cfg = null;
      // 配置损坏时回退到 state.connectors.alice
    }
  }
  if (!connectorId) {
    connectorId = stateConnector(state, 'alice').connector_id;
  }
  const online = await isConnectorOnline(state, connectorId);
  if (!online) {
    console.log(`offline ${connectorId}`);
    process.exit(1);
  }
  const target = localTarget(cfg);
  if (target && !(await probeHttps(state, target))) {
    console.log(`offline ${connectorId}（中心仍显示在线，但本地 ${target.host}:${target.port} 不可达）`);
    process.exit(1);
  }
  console.log(`online ${connectorId}`);
  process.exit(0);
})().catch((err) => {
  console.error(`connector-online: ${err.message}`);
  process.exit(2);
});

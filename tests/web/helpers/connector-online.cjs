'use strict';
// 供 run.sh 探测 e2e-state 对应的状态连接器是否在线（不打印任何秘密）。
const fs = require('node:fs');
const { loadState, stateConnector } = require('./env.cjs');
const { isConnectorOnline } = require('./api.cjs');

(async () => {
  const state = loadState();
  let connectorId = null;
  if (state.connector_config && fs.existsSync(state.connector_config)) {
    try {
      const cfg = JSON.parse(fs.readFileSync(state.connector_config, 'utf8'));
      if (cfg && cfg.connector_id) connectorId = cfg.connector_id;
    } catch {
      // 配置损坏时回退到 state.connectors.alice
    }
  }
  if (!connectorId) {
    connectorId = stateConnector(state, 'alice').connector_id;
  }
  const online = await isConnectorOnline(state, connectorId);
  console.log(online ? `online ${connectorId}` : `offline ${connectorId}`);
  process.exit(online ? 0 : 1);
})().catch((err) => {
  console.error(`connector-online: ${err.message}`);
  process.exit(2);
});

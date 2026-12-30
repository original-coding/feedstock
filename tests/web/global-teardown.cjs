'use strict';
// 清理：结束测试专用 Go 连接器进程（SIGTERM 等优雅退出，超时才强杀）；尽力撤销 setup PAT（避免遗留凭据）。
const fs = require('node:fs');
const env = require('./helpers/env.cjs');
const api = require('./helpers/api.cjs');
const { stopConnectorProcess } = require('./helpers/connector-process.cjs');

module.exports = async () => {
  let setup = null;
  try {
    setup = env.loadSetup();
  } catch {
    return;
  }
  if (setup.connector && setup.connector.pid) {
    const result = await stopConnectorProcess(setup.connector.pid, {
      configPath: setup.connector.config,
      binary: setup.connector.binary,
    });
    if (result.stopped) {
      console.log(`[web-e2e] global-teardown: 已停止测试连接器 pid=${setup.connector.pid}（${result.reason}）`);
    } else if (result.reason === 'not-connector') {
      console.warn(
        `[web-e2e] global-teardown: pid=${setup.connector.pid} 已不是本次测试连接器进程，跳过停止（避免误杀）`,
      );
    }
  }
  // 尽力撤销 setup PAT（不输出 token）
  try {
    const state = env.loadState();
    const alice = await api.loginAs(state, 'alice');
    const list = await api.apiPost(state.base_url, alice.accessToken, '/pats/list');
    if (list.status === 200 && Array.isArray(list.body)) {
      const name = `web-e2e-setup-${setup.runId}`;
      const pat = list.body.find((p) => p.name === name);
      if (pat) {
        await api.apiPost(state.base_url, alice.accessToken, '/pats/revoke', { query: { pat_id: pat.pat_id } });
        console.log('[web-e2e] global-teardown: 已撤销 setup PAT');
      }
    }
  } catch (err) {
    console.warn(`[web-e2e] global-teardown: 撤销 setup PAT 失败（忽略）：${err.message}`);
  }
  // 保留产物（截图/报告）供验收引用
  if (setup.connector?.config && fs.existsSync(setup.connector.config)) {
    try {
      fs.chmodSync(setup.connector.config, 0o600);
    } catch {
      // 忽略
    }
  }
};

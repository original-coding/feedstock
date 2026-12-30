'use strict';
// Web E2E 全局准备（真实中心 + 真实 Go 连接器）：
//  1. 创建测试专用连接器（alice 所有）并启动第二个真实连接器进程（`feedstock-connector serve`，独立 HTTPS/MCP 端口/存储）；
//  2. 用 alice 的 PAT 通过连接器本机接入接口创建 6 个唯一前缀测试项目（L1/L2、离线、管理权限、隐藏、分页）；
//  3. 由管理员创建两个测试用户（首次登录强制改密 / 停用立即失效）。
// 所有测试数据使用唯一 runId 前缀，可重复运行；不修改 e2e state 中已有项目/连接器/用户（除测试自建数据）。
const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');
const { spawn } = require('node:child_process');
const env = require('./helpers/env.cjs');
const api = require('./helpers/api.cjs');
const { resolveConnectorBinary } = require('./helpers/connector-binary.cjs');
const { stopConnectorProcess } = require('./helpers/connector-process.cjs');

function buildProjectDefs(runId) {
  return [
    {
      key: 'p1',
      name: `WebE2E-${runId}-回款周报`,
      summary: `WebE2E ${runId} 运营回款分析：本周收入与回款进度汇总，包含周报与计划，用于关键词/语义检索、L2 申请与下载。`,
      tags: ['web-e2e', runId, '回款'],
      files: [
        {
          key: 'weeklyReport',
          path: '收入/周报.md',
          classification: 'L2',
          summary: `运营回款周报：本周回款 88 万元，含收入明细与回款进度（${runId}）。`,
          content: `# WebE2E 周报\n项目 ${runId} 本周回款 88 万元，用于浏览器直连取数与 SHA-256 校验。\n`,
        },
        {
          key: 'plan',
          path: '计划/安排.md',
          classification: 'L1',
          summary: `运营计划与里程碑安排（${runId}）。`,
          content: `# WebE2E 计划\n里程碑与人员安排 ${runId}。\n`,
        },
      ],
    },
    {
      key: 'p2',
      name: `WebE2E-${runId}-离线文档`,
      summary: `WebE2E ${runId} 离线场景验证文档：用于连接器离线时的取数失败提示。`,
      tags: ['web-e2e', runId],
      files: [
        {
          key: 'offlineDoc',
          path: '离线/说明.md',
          classification: 'L1',
          summary: `离线文档：连接器离线时取数失败验证（${runId}）。`,
          content: `# WebE2E 离线文档\n${runId} 用于离线下载失败测试。\n`,
        },
      ],
    },
    {
      key: 'p3',
      name: `WebE2E-${runId}-回款指标`,
      summary: `WebE2E ${runId} 回款指标分析：回款率与收入趋势，用于申请/拒绝/撤回流程。`,
      tags: ['web-e2e', runId, '回款'],
      files: [
        {
          key: 'metrics',
          path: '数据/指标.md',
          classification: 'L2',
          summary: `回款指标与收入趋势（${runId}）。`,
          content: `# WebE2E 指标\n${runId} 回款指标 92%。\n`,
        },
      ],
    },
    {
      key: 'p4',
      name: `WebE2E-${runId}-管理权限`,
      summary: `WebE2E ${runId} 管理权限边界验证项目（L1）：用于 manage_grants 委托管理（仅可改摘要/标签，不可改 discoverability）。`,
      tags: ['web-e2e', runId],
      files: [
        {
          key: 'permDoc',
          path: '说明/权限.md',
          classification: 'L1',
          summary: `管理权限验证文件（${runId}）。`,
          content: `# WebE2E 权限\n${runId} 管理权限测试文件。\n`,
        },
      ],
    },
    {
      key: 'p5',
      name: `WebE2E-${runId}-隐藏验证`,
      summary: `WebE2E ${runId} 隐藏验证项目：切换为 hidden 后普通用户不可见，所有者与管理员仍可见。`,
      tags: ['web-e2e', runId],
      files: [
        {
          key: 'hiddenDoc',
          path: '隐藏/内容.md',
          classification: 'L1',
          summary: `隐藏验证项目文件（${runId}）。`,
          content: `# WebE2E 隐藏\n${runId} 隐藏项目内容。\n`,
        },
      ],
    },
    {
      key: 'p6',
      name: `WebE2E-${runId}-分页验证`,
      summary: `WebE2E ${runId} 分页验证项目：用于发现页分页（第 2 页）。`,
      tags: ['web-e2e', runId],
      files: [
        {
          key: 'pageDoc',
          path: '分页/记录.md',
          classification: 'L1',
          summary: `分页验证文件（${runId}）。`,
          content: `# WebE2E 分页\n${runId} 分页测试记录。\n`,
        },
      ],
    },
  ];
}

function tailFile(file, lines = 20) {
  try {
    const content = fs.readFileSync(file, 'utf8').trim().split('\n');
    return content.slice(-lines).join('\n');
  } catch {
    return '';
  }
}

module.exports = async () => {
  const state = env.loadState();
  const baseUrl = state.base_url;
  const outDir = env.ensureDir(env.OUT_DIR);
  env.ensureDir(env.SCREENSHOT_DIR);
  const runId = `we2e${Date.now().toString(36)}${crypto.randomBytes(2).toString('hex')}`;
  let connectorPid = null;
  let connectorLog = null;
  let connectorConfig = null;
  let connectorBinary = null;

  const failCleanup = async () => {
    if (connectorPid) {
      await stopConnectorProcess(connectorPid, { configPath: connectorConfig, binary: connectorBinary });
    }
  };

  try {
    console.log(`[web-e2e] global-setup: runId=${runId}`);
    // 0) 先解析/按需构建 Go 连接器二进制，避免后续在中心留下半成品测试连接器
    connectorBinary = resolveConnectorBinary();
    console.log(`[web-e2e] 连接器 Go 二进制：${connectorBinary}`);
    const admin = await api.loginAs(state, 'admin');
    const alice = await api.loginAs(state, 'alice');

    // 1) 测试专用连接器（alice 所有；带名称，供名称展示/连接器筛选/管理树验证）
    const testConnectorName = `WebE2E 测试连接器 ${runId}`;
    const createdConn = await api.apiPost(baseUrl, alice.accessToken, '/connectors/create', {
      body: { name: testConnectorName },
    });
    if (createdConn.status !== 201 || !createdConn.body?.connector?.connector_id || !createdConn.body?.credential) {
      throw new Error(`创建测试连接器失败：HTTP ${createdConn.status} ${createdConn.body?.code || ''} ${createdConn.body?.detail || ''}`);
    }
    const testConnectorId = createdConn.body.connector.connector_id;
    const testCredential = createdConn.body.credential;
    if (createdConn.body.connector.name !== testConnectorName) {
      throw new Error(
        `创建测试连接器未回显名称：期望 ${testConnectorName}，实际 ${createdConn.body.connector.name ?? '<未返回>'}（后端需支持 Connector.name）`,
      );
    }

    // 2) 生成第二个连接器配置（克隆 e2e state 的 connector_config，改 ID/凭据/HTTPS+MCP 端口/存储/CORS/版本）
    if (!state.connector_config || !fs.existsSync(state.connector_config)) {
      throw new Error(`e2e-state.json 的 connector_config 不存在：${state.connector_config}`);
    }
    const baseCfg = JSON.parse(fs.readFileSync(state.connector_config, 'utf8'));
    // Go 连接器同时打开 HTTPS（listen_port）与本地 MCP（mcp_listen_port）：成对分配两个空闲端口并显式写入配置，
    // 避免派生端口 listen_port+1 被占用或与克隆配置中的旧值冲突。
    const [port, mcpPort] = await api.findFreePorts(2, '0.0.0.0');
    const storageDir = env.ensureDir(path.join(outDir, 'web-e2e-storage'));
    const baseOrigin = new URL(baseUrl).origin;
    const allowedOrigins = new Set(Array.isArray(baseCfg.allowed_origins) ? baseCfg.allowed_origins : []);
    allowedOrigins.add(baseOrigin);
    if (baseUrl.includes('127.0.0.1')) allowedOrigins.add(baseOrigin.replace('127.0.0.1', 'localhost'));
    if (baseUrl.includes('localhost')) allowedOrigins.add(baseOrigin.replace('localhost', '127.0.0.1'));
    const testCfg = {
      ...baseCfg,
      connector_id: testConnectorId,
      credential: testCredential,
      listen_host: '0.0.0.0',
      listen_port: port,
      mcp_listen_port: mcpPort,
      public_fetch_origin: `https://127.0.0.1:${port}`,
      external_ip: '127.0.0.1',
      storage_dir: storageDir,
      allowed_origins: [...allowedOrigins],
      heartbeat_interval_ms: baseCfg.heartbeat_interval_ms || 15000,
      software_version: `web-e2e-${runId}`,
    };
    delete testCfg.local_api_url;
    // 若原配置使用相对证书路径，按原配置文件目录解析为绝对路径（测试配置写到 .browser-tmp/out）
    const baseCfgDir = path.dirname(state.connector_config);
    for (const key of ['ca_cert_file', 'tls_cert_file', 'tls_key_file']) {
      if (testCfg[key] && !path.isAbsolute(testCfg[key])) {
        testCfg[key] = path.resolve(baseCfgDir, testCfg[key]);
      }
    }
    connectorConfig = path.join(outDir, 'connector-web.json');
    fs.writeFileSync(connectorConfig, JSON.stringify(testCfg, null, 2) + '\n', { mode: 0o600 });

    connectorLog = path.join(outDir, 'test-connector.log');
    const logFd = fs.openSync(connectorLog, 'a');
    let child;
    try {
      child = spawn(connectorBinary, ['serve', '--config', connectorConfig], {
        cwd: env.REPO_ROOT,
        detached: true,
        stdio: ['ignore', logFd, logFd],
        env: { ...process.env },
      });
      await new Promise((resolve, reject) => {
        child.once('error', reject);
        child.once('spawn', resolve);
      });
    } catch (err) {
      fs.closeSync(logFd);
      throw new Error(`启动测试连接器失败（${connectorBinary} serve --config ${connectorConfig}）：${err.message}`);
    }
    fs.closeSync(logFd);
    child.unref();
    connectorPid = child.pid;
    console.log(
      `[web-e2e] 已启动测试连接器 pid=${connectorPid} port=${port} mcp_port=${mcpPort}（Go 二进制：${connectorBinary}，日志：${connectorLog}）`,
    );

    await api.waitFor(
      async () => {
        try {
          return await api.isConnectorOnline(state, testConnectorId);
        } catch {
          return false;
        }
      },
      { timeoutMs: 30000, intervalMs: 500, label: '测试连接器上线' },
    ).catch((err) => {
      throw new Error(`${err.message}\n连接器日志尾部：\n${tailFile(connectorLog)}`);
    });

    // 3) alice 的 setup PAT + 通过连接器本机接入接口创建测试项目
    const patRes = await api.apiPost(baseUrl, alice.accessToken, '/pats/create', {
      body: { name: `web-e2e-setup-${runId}`, expires_in_days: 1 },
    });
    if (patRes.status !== 201 || !patRes.body?.token) {
      throw new Error(`创建 setup PAT 失败：HTTP ${patRes.status} ${patRes.body?.code || ''}`);
    }
    const alicePat = patRes.body.token;

    const filesRoot = env.ensureDir(path.join(outDir, 'web-files', runId));
    const projectDefs = buildProjectDefs(runId);
    const ingestUrl = `https://127.0.0.1:${port}/v1/projects/ingest`;
    const projects = {};

    for (const def of projectDefs) {
      const ingestFiles = [];
      for (const f of def.files) {
        const rel = path.join(def.key, ...f.path.split('/'));
        const diskPath = path.join(filesRoot, rel);
        fs.mkdirSync(path.dirname(diskPath), { recursive: true });
        const bytes = Buffer.from(f.content, 'utf8');
        fs.writeFileSync(diskPath, bytes);
        f.local_disk_path = diskPath;
        f.content_hash = api.sha256Hex(bytes);
        ingestFiles.push({
          path: f.path,
          local_disk_path: diskPath,
          summary: f.summary,
          content_hash: f.content_hash,
          classification: f.classification,
        });
      }
      const body = {
        schema_version: '1',
        project: { name: def.name, summary: def.summary, tags: def.tags },
        files: ingestFiles,
      };
      let res;
      try {
        res = await fetch(ingestUrl, {
          method: 'POST',
          headers: {
            'Content-Type': 'application/json',
            Authorization: `Bearer ${alicePat}`,
            'X-Feedstock-Connector-Token': testCredential,
          },
          body: JSON.stringify(body),
        });
      } catch (err) {
        throw new Error(`连接器本机接入失败（${def.name}）：${err.message}\n连接器日志尾部：\n${tailFile(connectorLog)}`);
      }
      const text = await res.text();
      let parsed = null;
      try {
        parsed = JSON.parse(text);
      } catch {
        parsed = null;
      }
      if (res.status !== 200 || !parsed || !parsed.project_id) {
        throw new Error(
          `接入测试项目失败（${def.name}）：HTTP ${res.status} ${parsed?.code || ''} ${parsed?.detail || text.slice(0, 300)}\n连接器日志尾部：\n${tailFile(connectorLog)}`,
        );
      }
      const detail = await api.apiPost(baseUrl, alice.accessToken, '/projects/detail', { query: { project_id: parsed.project_id } });
      if (detail.status !== 200) {
        throw new Error(`读取测试项目详情失败（${def.name}）：HTTP ${detail.status} ${detail.body?.code || ''}`);
      }
      const byPath = new Map(detail.body.files.map((f) => [f.path, f]));
      const storedFiles = def.files.map((f) => {
        const remote = byPath.get(f.path);
        if (!remote) throw new Error(`测试项目 ${def.name} 详情缺少文件 ${f.path}`);
        if (remote.content_hash !== f.content_hash) throw new Error(`测试项目 ${def.name} 文件 ${f.path} content_hash 不一致`);
        return {
          key: f.key,
          file_id: remote.file_id,
          path: f.path,
          basename: f.path.split('/').pop(),
          classification: remote.classification,
          summary: remote.summary,
          content_hash: remote.content_hash,
          content: f.content,
        };
      });
      projects[def.key] = {
        project_id: parsed.project_id,
        name: def.name,
        summary: def.summary,
        tags: def.tags,
        connector_id: testConnectorId,
        files: storedFiles,
      };
      console.log(`[web-e2e] 已接入测试项目 ${def.key}: ${def.name} (${parsed.project_id})`);
    }

    // 4) 管理员创建两个测试用户
    async function makeUser(suffix, displayName) {
      const username = `we2e-${runId}-${suffix}`;
      const res = await api.apiPost(baseUrl, admin.accessToken, '/users/create', {
        body: { username, display_name: displayName },
      });
      if (res.status !== 201 || !res.body?.user || !res.body?.initial_password) {
        throw new Error(`创建测试用户失败（${username}）：HTTP ${res.status} ${res.body?.code || ''} ${res.body?.detail || ''}`);
      }
      return {
        user_id: res.body.user.user_id,
        username,
        display_name: displayName,
        initial_password: res.body.initial_password,
      };
    }
    const newuser = await makeUser('new', 'WebE2E 新用户');
    const blkuser = await makeUser('blk', 'WebE2E 停用用户');

    // 5) 保存 setup 供 specs 使用（不包含 access/refresh token；测试用户初始密码为一次性夹具，仅存于未跟踪产物）
    const setup = {
      runId,
      baseUrl,
      createdAt: new Date().toISOString(),
      connector: {
        connector_id: testConnectorId,
        name: testConnectorName,
        port,
        mcp_port: mcpPort,
        binary: connectorBinary,
        config: connectorConfig,
        pid: connectorPid,
        log: connectorLog,
      },
      projects,
      users: { newuser, blkuser },
      stateConnectorIds: {
        alice: (() => {
          try {
            return env.stateConnector(state, 'alice').connector_id;
          } catch {
            return null;
          }
        })(),
        bob: (() => {
          try {
            return env.stateConnector(state, 'bob').connector_id;
          } catch {
            return null;
          }
        })(),
      },
    };
    const setupFile = env.SETUP_FILE;
    fs.writeFileSync(setupFile, JSON.stringify(setup, null, 2) + '\n', { mode: 0o600 });
    console.log(`[web-e2e] global-setup 完成：6 个测试项目、测试连接器 ${testConnectorId}、2 个测试用户；setup=${setupFile}`);
    connectorPid = null; // 交给 globalTeardown 清理
  } catch (err) {
    await failCleanup();
    throw err;
  }
};

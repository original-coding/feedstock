Status: ready-for-agent
Type: task
Area: mcp-runtime
Blocked by: none
Write scope: `src/connector/src/**`、`src/connector/test/**`、`scripts/connector-control.sh`、`scripts/connector-cli.sh`、`scripts/install-connector.sh`、`scripts/install-connector-standalone.sh`、`src/connector/windows/connector.ps1`、`src/connector/windows/feedstock-connector-cli.ps1`、`src/connector/windows/install-connector-windows.ps1`、`src/connector/scripts/package.mjs`、`src/connector/scripts/verify-package.ts`、`scripts/package-connector.sh`、`scripts/package-connector-container.sh`、`spec/mcp/**`、`docs/mcp.md`、`docs/connector.md`、`docs/connector-container.md`、`docs/connector-setup.md`、`docs/windows-connector-acceptance.md`、`docs/deployment.md`、`tests/connector/**`、`tests/connector/README.md`、`.scratch/mcp-http-ca-trust/**`

# 01 MCP 独立 HTTP 回环端口

## 目标

按 [spec.md](../spec.md) §2.1 把连接器本地 MCP 从 HTTPS 端口拆到独立 HTTP 回环端口；HTTPS `/v1/*` 与浏览器行为不变；更新配置/安装器/CLI `mcp config`/文档与测试。**不实现** CA 信任/`ca` 命令（任务 02 负责）。

## 交付

1. **运行时双监听**：
   - 连接器同进程新增 HTTP 监听 `127.0.0.1:<mcp_listen_port>`，只处理 `POST /mcp`；其他路径 404、非 POST 405、无 `/v1/*`、无 `/health`、无 CORS、无 TLS。
   - 原 HTTPS 端口移除 `/mcp`（路径返回 404 `resource.not_found`）；`/v1/projects/ingest`、`/v1/files/content`、CORS、`public_fetch_url` 等保持不变。
   - 保留全部 MCP 契约/协议/三工具/错误码/request_id/PAT（`<data>/secrets/pat.txt`，路径规则不变）/15s 总超时/断连取消/日志脱敏；新增 **Host 白名单**（`127.0.0.1:<mcp_port>`、`localhost:<mcp_port>`、`[::1]:<mcp_port>`；大小写不敏感、端口精确；非法/缺失/其他 Host → 403 `access.denied`）并写入 `spec/mcp/README.md`；直接对端回环、拒绝任意 Origin、无 CORS 等保留；明确处理顺序。
   - 启动失败：MCP 端口被占用/不可绑定/与 HTTPS 端口相同 → 启动失败并输出明确错误（不自动换端口/不降级/不静默跳过）；优雅退出同时关闭两个监听器。
   - 配置：`connector.json` 可选 `mcp_listen_port`（1..65535，不能等于 `listen_port`）；默认 `listen_port + 1`；缺省/旧配置自动推导；校验错误明确。
2. **setup/安装器/`mcp config`/`info`**：
   - `setup --mcp-port`（及环境变量 `CONNECTOR_MCP_PORT`）：交互式询问 MCP 端口（默认连接器端口+1；校验范围/不同端口/可用；冲突允许重输），非交互用参数/env/默认；写入 `connector.json` 的 `mcp_listen_port`；`--reconfigure` 可改；升级未传时保留已有 MCP 端口/推导。
   - Linux 容器/独立包安装器新增 `--mcp-port`；Windows 安装器新增 `-McpPort`；默认连接器端口+1（Linux 9044→9045；Windows 9045→9046）；预检两端口；交互式询问；写入/保存 `install.env` 的 `MCP_PORT`；升级保留；非交互冲突报错。
   - `scripts/connector-control.sh`：启动使用配置/默认推导；`info` 人读显示 MCP 地址；`mcp config --client/--json` URL 改为 `http://127.0.0.1:<mcp_port>/mcp`；`--json` 字段顺序保持 `transport,url,headers,ca_file,ca_fingerprint,data_dir,download_command,mcpServers,instructions`（`url`/`mcpServers` 为 HTTP；CA 字段保留）；`--client` 无 type/无 CA；移除 `listen_host` 警告；`mcp config` 离线、PAT 缺失/未 setup/`--client`+`--json` 互斥等原行为保持；并提示 `feedstock-connector ca trust`（可先写在帮助/instructions，命令由任务 02 实现；若 02 未合入前测试需兼容，可只在文字中说明）。
   - 全局 CLI `connector-cli.sh`/`feedstock-connector-cli.ps1` 允许/转发 `mcp config --mcp-port`？不需要参数；确保 `mcp config` 转发正常；`mcp --help`/`mcp config --help` 更新 URL/端口/Host/旧 HTTPS 说明。
   - Windows `connector.ps1` 的 `mcp config`/`info` 与帮助同步；安装器 `-McpPort` 与 setup 传参/`install.env`。
   - `status --json` 保持 8 字段不变；`info`/`mcp config` 显示 MCP 地址。
3. **契约/文档**：
   - `spec/mcp/README.md`、`spec/mcp/server.json`（端点/传输/URL 描述）、相关示例/契约测试更新：HTTP 回环独立端口、Host 白名单、移除 HTTPS `/mcp`、无 CA 要求；`src/connector/src/mcp-contract.ts` 镜像同步。
   - `docs/mcp.md` 重写接入流程：URL HTTP、无需 CA、PAT、Host/Origin、`mcp config --client` 示例（`http://127.0.0.1:<port>/mcp`）、`--json` 字段说明、CA 字段用途（CLI/手动信任）、`ca trust` 提示、旧 HTTPS 不再可用、端口/升级说明。
   - `docs/connector.md`、`docs/connector-container.md`、`docs/connector-setup.md`、`docs/deployment.md`、`docs/windows-connector-acceptance.md`、`docs/current.md`/`AGENTS.md`/`README.md` 中 MCP 端口/URL/CA 依赖/`--mcp-port`/`MCP_PORT` 同步（最小必要；E2E/验收记录留给任务 03）。
4. **测试（任务 01 自行完成；e2e 实栈由任务 03 更新）**：
   - `src/connector/test/mcp-*.test.ts`：HTTP 端口路由/Host 白名单/回环/PAT/Origin/非 POST/其他路径/旧 HTTPS 404；`mcp-contract`/协议/工具/认证/超时；配置 `mcp_listen_port` 默认/自定义/冲突/端口占用启动失败；优雅退出；旧测试全部改到新端口并保持覆盖（含 request_id、断连取消等）。
   - `tests/connector/test-control-entry.sh`、`test-global-cli.sh`、`test-container-install.sh`、`test-standalone-install.sh`、`test-windows-files.sh`：`mcp config --client/--json` 新 URL/字段、`--home`、离线/PAT/未 setup/互斥、`--mcp-port` 交互/非交互/冲突/升级保留、`install.env`/安装输出、`info`、旧 HTTPS `/mcp` 拒绝、Windows 静态。
   - 打包/校验：`src/connector/scripts/package.mjs`、`verify-package.ts`、`package-connector.sh`、`package-connector-container.sh` 及测试中的顶层/脚本检查按需要更新；确认包内运行时/帮助可启动 MCP HTTP 端口（如 `--help`/smoke 可覆盖）。
   - 门禁：`cd src/connector && npm test && npm run typecheck`；6 个 `tests/connector/test-*.sh`；`bash scripts/check-docs.sh`；`bash scripts/package-connector.sh`；`bash scripts/package-connector-container.sh`（如包输入变化，按需 `--rebuild`/复用）；`git -c core.whitespace=cr-at-eol diff --check`。**不要求**更新/跑 `tests/deploy` 实栈或 `e2e.sh`（任务 03 负责；当前 e2e 脚本可能因旧 HTTPS MCP 暂时不匹配，需在 Comments 明确列出待任务 03 更新的文件/断言）。
5. 收尾：Comments 记录交付/测试/未覆盖项/给任务 02/03 的接口要点（`mcp_listen_port` 配置、`MCP_PORT`、`mcp config` 输出、Host 顺序、`ca trust` 提示位置、密码/secret 边界）；中文 commit；合并集成分支 `integration/mcp-http-ca-trust` 最新提交并重跑关键检查；不要 push/PR；不删 worktree。

## Comments

Status: done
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
## Comments

### 交付摘要（实现提交 `d13983e`，README 同步 `5e8de01`；分支 `m01-mcp-http`，worktree `tmp/worktrees/m01-mcp-http`）

**运行时（`src/connector/src/{app,http,mcp,mcp-http,mcp-contract,config,server,instance}.ts`）**
- 同进程双监听：HTTPS `listen_host:listen_port`（`/v1/projects/ingest`、`/v1/files/content`、浏览器下载、CORS、`public_fetch_url` 不变）与新增 `http.createServer` 固定绑定 `127.0.0.1:<mcp_listen_port>`，仅处理 `POST /mcp`；无 TLS/CA、`requireHostHeader: false` 让缺失 `Host` 进入端点返回 `403 access.denied`（而不是 Node 的 400）。
- 处理顺序固定为：路径 `/mcp`（MCP 端口其余路径 `404 resource.not_found`）→ 直接对端 loopback → `Host` 白名单（`127.0.0.1:<port>`、`localhost:<port>`、`[::1]:<port>`，大小写不敏感、端口精确、缺失/重复/其他 → `403 access.denied`）→ 方法 POST（否则 `405` + `Allow: POST`）→ `Origin`（任意值 `403`）→ 媒体类型/Accept/Encoding → 大小 → Authorization 格式 → PAT 文件 → PAT 比较 → body/JSON-RPC → 协议版本 → 分发。`X-Forwarded-*` 不信任；PAT/超时/断连取消/request_id/日志脱敏沿用原实现；`initialize.instructions` 增加“HTTP 回环、无需 CA、`feedstock-connector ca trust`”文案（与 `spec/mcp/server.json` 镜像一致）。
- HTTPS 端口 `/mcp` 返回 `404 resource.not_found`；MCP 端口不提供 `/v1/*`、`/health`、CORS；`OPTIONS` 仍 `405`。
- 启动：先绑 HTTPS、再绑 MCP；MCP 端口被占用/不可绑定或 `mcp_listen_port == listen_port` → 启动失败并输出明确错误（含 `local MCP HTTP`、`127.0.0.1:<port>`、`EADDRINUSE`、`no automatic fallback`），关闭已开的 HTTPS 监听器，不自动换端口/不降级。`stop()` 同时关闭两个监听器并 `closeAllConnections`。
- `ConnectorHandle` 新增 `mcpPort`、`mcpServer`；`connector listening` 日志新增 `mcp_listen_host`/`mcp_listen_port`。

**配置（`config.ts`）**
- `connector.json` 新增可选 `mcp_listen_port`（整数 1..65535，不得等于 `listen_port`）；未配置时默认 `listen_port + 1`（`deriveMcpListenPort`）；`listen_port=65535` 且未显式配置 MCP 端口 → 配置校验错误并提示显式设置；`config.example.json` 示例为 9045。
- `loadConfig` 归一化出的 `ConnectorConfig.mcp_listen_port` 恒为有效值；`startConnector` 对直接构造的冲突配置再做一次防御性检查。

**`mcp config` / `info` / `status`**
- `mcp config --client`：`mcpServers.feedstock_mcp` 仅 `url`（`http://127.0.0.1:<mcp_port>/mcp`）与 `headers`，无 `type`、无 CA 字段。示例（Linux 默认）：
  ```json
  {"mcpServers":{"feedstock_mcp":{"url":"http://127.0.0.1:9045/mcp","headers":{"Authorization":"Bearer <PAT>"}}}}
  ```
- `mcp config --json`：9 字段顺序不变 `transport,url,headers,ca_file,ca_fingerprint,data_dir,download_command,mcpServers,instructions`；`url`、`mcpServers.feedstock_mcp.url` 为 HTTP；`ca_file`/`ca_fingerprint` 保留（供 CLI HTTPS 与手动 CA 信任，不用于 MCP）；端口取 `mcp_listen_port`，否则 `listen_port`（配置 > `install.env CONNECTOR_PORT` > 9044）+ 1（Linux 默认 9045，Windows 默认 9046）；配置的 `mcp_listen_port` 非法/等于 `listen_port`/`listen_port=65535` 无法推导时退出 2 且 stdout 为空。
- 删除 `listen_host` 未覆盖 loopback 的警告与 instructions 说明；人读输出增加 MCP 端口与 Host 白名单提示、`ca trust` 提示；保留 PAT 敏感提示、`--home`、离线、PAT 缺失退出 2、`--client`/`--json` 互斥。
- `status --json` 保持 8 字段不变；`info` 人读新增 `MCP 地址: http://127.0.0.1:<mcp_port>/mcp（仅本机 HTTP 回环；无需 CA）`，`info --json` 在 `source_version` 后新增 `mcp_url`；容器 fallback `info` 同样输出 `mcp_url`（字段顺序一致）。

**setup（`src/connector/src/setup.ts`）**
- 新增 `--mcp-port <port>`（解析同其它端口）、环境变量 `CONNECTOR_MCP_PORT`（`--mcp-port` 优先）。交互式在连接器端口后询问 `MCP HTTP 回环端口`，默认 `listen_port + 1`（已有配置优先沿用已保存的 `mcp_listen_port`），校验 1..65535、不等于 `listen_port`、127.0.0.1 可绑定；冲突/非法/占用允许重输（最多 5 次后明确报错）。非交互按 参数/env > 已保存 > `listen_port + 1` 推导；`listen_port=65535` 无显式值时退出 2 并提示 `--mcp-port`。
- 预检同时检查 `listen_host:listen_port` 与 `127.0.0.1:<mcp_port>`，失败不访问中心、不落盘；写入 `connector.json` 的 `mcp_listen_port`；`--reconfigure` 不传 `--mcp-port` 时沿用已保存端口，显式传参则更新。
- 输出摘要增加 `MCP 地址`、`mcp config --client` 与 `ca trust`（仅文字提示，未实现 CA 信任）下一步；`SETUP_USAGE` 增加 `--mcp-port` 与 `CONNECTOR_MCP_PORT`。

**安装器与全局 CLI / 实例控制入口**
- Linux 容器（`scripts/install-connector.sh`）与独立包（`scripts/install-connector-standalone.sh`）：新增 `--mcp-port` 与环境变量 `CONNECTOR_MCP_PORT`；交互式询问 MCP 端口（默认连接器端口 + 1；非法/相同/被占用允许重输）；`--` 后传 `--mcp-port` 视为安装器管理参数并拒绝；`run_setup` 传 `--mcp-port`；`install.env` 写入 `MCP_PORT`；`install-info.txt`/安装输出显示 MCP 地址；首次安装预检 HTTPS 与 MCP 两端口（`/dev/tcp` 连接探测，不支持的环境静默跳过，由 setup/启动再校验）；已有安装升级未传 `--mcp-port` 沿用 `connector.json mcp_listen_port` > `install.env MCP_PORT` > `listen_port + 1`，无 `--reconfigure` 变更 MCP 端口报错（与 HTTPS 端口变更一致）；`--reconfigure --mcp-port` 更新并重启。
- `scripts/connector-control.sh`：`load_state` 读取 `MCP_PORT`；start 就绪探测同时验证 HTTPS 与 MCP 端口；`mcp config` 按上述规则输出 HTTP URL/字段/帮助（移除 listen_host 要求，增加 Host 白名单、`mcp_listen_port`、`ca trust`、旧 HTTPS `/mcp` 不再提供说明）；`info` fallback 输出 `mcp_url`/MCP 地址；`setup` 允许透传 `--mcp-port`，成功后把解析出的 MCP 端口同步回 `install.env MCP_PORT`。
- `scripts/connector-cli.sh`：帮助与 `mcp`/`info`/`setup` 说明同步 HTTP MCP、`mcp_listen_port`、Host 白名单、`ca trust`、`--mcp-port` 透传；参数校验/转发逻辑不变（`mcp config --client/--json`、`--home`、`--json` 白名单保持）。
- Windows：`install-connector-windows.ps1` 新增 `-McpPort`/`CONNECTOR_MCP_PORT`（显式 > 已有配置/`MCP_PORT` > 端口+1）、交互式询问、`--mcp-port` 由安装器管理（`-SetupArgs` 中拒绝）、setup 传 `--mcp-port`、`install.env MCP_PORT`、安装信息/摘要 MCP 地址、无 `-Reconfigure` 变更 MCP 端口拒绝（仅已有安装判定）；`connector.ps1` 的 `mcp config` 改为 HTTP URL/`mcp_listen_port` 推导与校验/移除 listen_host 警告/`ca trust` 提示，帮助同步；`feedstock-connector-cli.ps1` 帮助同步。PowerShell 未在本机实跑（无 pwsh），仅静态契约与编码检查。
- `scripts/package-connector.sh`：`--smoke` 复制的 E2E 配置若缺 `mcp_listen_port` 则分配空闲回环端口，避免与开发栈 9444 等端口冲突；installer `--help` 断言新增 `--mcp-port`。

**契约/文档/打包**
- `spec/mcp/README.md`、`server.json`、`errors.json`（新增 `host_not_allowed`）、`examples/initialize.result.json` 更新为 HTTP 回环端点、Host 白名单、无 TLS/CA、HTTPS `/mcp` 不提供、处理顺序、`mcp_listen_port` 与 `mcp config` 字段/说明；`src/connector/src/mcp-contract.ts` 镜像同步。
- `docs/mcp.md` 重写接入/端口/Host/无 CA/`mcp config --client`/`--json`/CA 字段用途/`ca trust`/排障；`docs/connector.md`、`docs/connector-container.md`、`docs/connector-setup.md`、`docs/deployment.md`、`docs/windows-connector-acceptance.md`、`docs/current.md`、`docs/README.md`、`docs/design/**`（connector/contract/platform/acceptance/windows-tray/README）、`docs/adr/0013`、`spec/README.md`、`AGENTS.md`、`README.md`、`src/connector/README.md`、`tests/connector/README.md` 最小同步；`docs/acceptance-record.md`、`tests/deploy/**`、`tests/e2e/**`、`scripts/e2e*.sh`、`scripts/e2e.sh`、`docs/acceptance-record.md` 未改。
- `src/connector/scripts/{package.mjs,verify-package.ts}`：`serve` 帮助说明双监听；`verify-package` 的 setup/取数/安装器生命周期显式分配 MCP 端口并断言 `connector.json mcp_listen_port`、`install.env MCP_PORT`、`info mcp_url`、升级保留；Windows 静态必需项加入 `MCP_PORT=`、`[string]$McpPort`、`--mcp-port`、`CONNECTOR_MCP_PORT`。

### 测试与门禁（均退出码 0；本机 worktree `tmp/worktrees/m01-mcp-http`，工具链 `tmp/.toolchain`）
| 命令 | 结果 | 耗时 |
| --- | --- | --- |
| `cd src/connector && npm test` | 262/262 通过（新增 `mcp-http-port.test.ts` 5 项、`setup-mcp-port.test.ts` 6 项；更新 MCP/config/instance/setup/package 测试） | 9s |
| `cd src/connector && npm run typecheck` | 通过 | 1s |
| `bash tests/connector/test-global-cli.sh` | 799 通过 / 0 失败 | 7s |
| `bash tests/connector/test-control-entry.sh` | 870 通过 / 0 失败 | 25s |
| `bash tests/connector/test-container-install.sh` | 563 通过 / 0 失败 | 7s |
| `bash tests/connector/test-standalone-install.sh` | 419 通过 / 0 失败 | 20s |
| `bash tests/connector/test-windows-files.sh` | 117 通过 / 0 失败 | <1s |
| `bash tests/connector/test-skill-package.sh` | 全部通过（未改 SKILL 逻辑，仅回归） | 1s |
| `bash scripts/check-docs.sh` | OK（79 Markdown，786 链接；README 87/120，AGENTS 100/180） | 1s |
| `bash scripts/package-connector.sh` | 通过（含 verify-package 全生命周期） | 21s |
| `bash scripts/package-connector-container.sh` | 通过（从提交 `5e8de01` 构建镜像与离线包） | 10s |
| `git -c core.whitespace=cr-at-eol diff --check` | 通过 | <1s |

- 连接器包（提交 `5e8de01`）：Linux `feedstock-connector-linux-x86_64.tar.gz` 44,126,707 字节，sha256 `ae6b218e7f2c596847c46a942c8d3bd301c03b31ed00edcac313a3d9d7f6fea4`；Windows `feedstock-connector-windows-x64.zip` 33,422,546 字节，sha256 `7b01eba5f17ba4229d9596687c139460f12e4c9c4d0525e62fb1e836cf2b98f1`。
- 容器离线包（提交 `5e8de01`）：`feedstock-connector-5e8de0188-linux-amd64.tar.gz` 70,634,660 字节，sha256 `2fd3612d1c4f0a2a4062d811b67e41b450a669441f53aa4cc1a0f5ae2cee31ee`（镜像 `feedstock-connector:5e8de0188`）。
- 新增覆盖要点：HTTP MCP 默认/自定义端口、仅 loopback 绑定、Host 白名单（大小写/端口精确/缺失/非法/重复/顺序先于方法/Origin/认证）、HTTPS `/mcp` 404、MCP 端口 `/v1`/`/health` 404、端口占用启动失败且关闭 HTTPS、`mcp_listen_port == listen_port` 拒绝、优雅关闭双监听；setup `--mcp-port`/`CONNECTOR_MCP_PORT`/交互重输/占用/非法/`listen_port=65535`/重配置保留；两安装器 `--mcp-port`/env/预检/`MCP_PORT`/升级保留/未 `--reconfigure` 拒绝/`--reconfigure --mcp-port`；`mcp config` HTTP URL、`--client` 无 CA/type、`--json` 9 字段与 CA 保留、`mcp_listen_port` 非法/冲突/无法推导退出 2、listen_host 不再影响；`info` 的 `mcp_url` 与 `status --json` 8 字段；Windows `-McpPort`/`MCP_PORT`/HTTP URL/帮助静态。

### 未覆盖 / 未执行（按任务边界）
- 未运行/未修改 `scripts/e2e-installers.sh`、`scripts/e2e-offline-packages.sh`、`scripts/e2e.sh`、`tests/deploy/**`、`tests/e2e/**`、`docs/acceptance-record.md`（任务 03）。当前这些脚本仍按 HTTPS `/mcp` 断言，预期在任务 03 前不匹配。
- Windows 原生运行（`-McpPort`、交互提示、`mcp config`、托盘、本地 HTTP `/mcp`）未实机执行，仅静态检查；无 `pwsh` 可做语法解析。
- 容器/独立包安装器的真实 MCP HTTP 实栈通话（initialize/tools/call）由任务 03 的实栈 E2E 覆盖；本任务由 TS 连接器测试（真实 HTTP 连接器进程 + fake center）与安装器/控制入口 shell 测试覆盖端口、监听、配置与启动失败。
- 未实现 CA 系统信任/`ca` 命令（任务 02）；当前 `ca trust` 仅为 `instructions`、`mcp config` 人读/帮助、`setup` 摘要与文档中的文字提示。

### 给任务 02（CA 信任/`ca` 命令）的要点
- `connector.json` 可选 `mcp_listen_port`；`install.env` 新增 `MCP_PORT`；`setup` 支持 `--mcp-port`/`CONNECTOR_MCP_PORT`；`ca` 实现勿改变这些语义。
- `mcp config --json` 的 `ca_file`/`ca_fingerprint` 保留在固定位置（第 4/5 字段）供 CLI HTTPS 与手动信任；`--client` 明确无 CA/type。MCP URL 固定 `http://127.0.0.1:<mcp_port>/mcp`，MCP 不需要 CA。
- `ca trust` 文字提示已出现于：`MCP_INSTRUCTIONS`（`spec/mcp/server.json` 与 `mcp-contract.ts` 必须同步）、`mcp config` 的 `instructions`/人读/`--help`（Linux 控制入口、全局 CLI、Windows 两个 ps1）、`setup` 完成摘要下一步、`docs/mcp.md`/`docs/connector*.md`/`docs/current.md`/验收文档；实现命令后请把这些提示与退出码/`--json` 行为对齐。
- Host 校验顺序与错误详情在 `src/connector/src/mcp.ts` + `MCP_ENDPOINT_DETAILS`（loopback→Host→method→Origin→…）；`spec/mcp/errors.json` 已新增 `host_not_allowed`；`ca` 功能不要放宽 MCP 本地限制。
- 系统信任检查/安装若改 `setup` 流程，请保留两端口预检与 `mcp_listen_port` 写入/重配置保留，以及 `CONNECTOR_MCP_PORT` 与 `--mcp-port`。

### 给任务 03（E2E/验收）的要点与待改文件
- 待更新实栈断言/脚本：`tests/deploy/mcp_checks.py`（改从 `mcp config --client` 解析 `http://127.0.0.1:<mcp_port>/mcp`；Host 白名单/Origin/旧 HTTPS `/mcp` 404/MCP 端口 `/v1`、`/health` 404；`--json` URL HTTP、CA 保留）、`tests/deploy/run_deploy_verification.py`、`tests/deploy/run_offline_package_verification.py`、`tests/deploy/deploy_helpers.py`、`tests/deploy/README.md`、`scripts/e2e-installers.sh`、`tests/e2e/backend.py`。
- `run_deploy_verification.py` 两实例场景：B 端口由 `free_port_near(connector_port + 1)` 取得，可能等于 A 的默认 MCP 端口（`connector_port + 1`）；请为 A/B 显式传不同 `--mcp-port` 或确保默认 MCP 与 B 的 HTTPS 端口不冲突（同样适用于 `run_offline_package_verification.py` 的端口预留）。
- `tests/e2e/backend.py` 连接器配置缺 `mcp_listen_port` 时默认 MCP=9444；单独 E2E 栈可用，但若开发栈 9444 被第二个演示连接器占用会冲突，建议显式设置 `mcp_listen_port` 并在 `12.1` 增加断言。
- **演示栈多连接器**：`scripts/seed-demo.py` 写两个连接器配置（9443/9444，演示 9543/9544）且当前未设置 `mcp_listen_port`；默认 `+1` 会使 9443 的 MCP 端口与第二个连接器 HTTPS 9444 冲突。该文件不在任务 01 写范围，未修改；请为两个连接器显式分配不冲突的 MCP 端口（如 9445/9446、9545/9546，并同步 `scripts/demo.sh` 的端口占用校验/文档）或由 lead 决定归属。
- `scripts/package-connector.sh --smoke`：已为 E2E 配置在缺 `mcp_listen_port` 时分配空闲回环端口，避免 9444 冲突；`e2e.sh` 的 package smoke 可直接复用。
- 旧 HTTPS `/mcp` 断言：HTTPS 端口 `/mcp` 应断言 `404 resource.not_found`；MCP 端口非 POST `405`、未知路径 `404`、Host 不在白名单 `403`、Origin `403`；`info --json` 新增 `mcp_url`；`status --json` 仍 8 字段；非 MCP `/v1/*`、浏览器下载、CLI `ingest`/`download`、SKILL、升级/卸载按原回归。
- `docs/acceptance-record.md` 与验收记录中的旧 HTTPS MCP/端口/测试数量需按最终 HEAD 刷新；本任务未改。

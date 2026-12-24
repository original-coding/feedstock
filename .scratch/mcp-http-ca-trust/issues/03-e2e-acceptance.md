Status: done
Type: task
Area: e2e-acceptance
Blocked by: 01, 02（需先合入任务 01/02）
Write scope: `tests/deploy/**`、`scripts/e2e-installers.sh`、`scripts/e2e-offline-packages.sh`、`scripts/e2e.sh`、`tests/connector/**`（如 e2e 相关问题的最小修复）、`tests/connector/README.md`、`tests/deploy/README.md`、`docs/acceptance-record.md`、`docs/**`（仅跨文档一致性/链接/遗留口径必要最小同步）、`.scratch/mcp-http-ca-trust/**`

# 03 实栈 E2E、门禁与验收记录

## 目标

按 [spec.md](../spec.md) §5 更新部署/离线实栈验证，覆盖 MCP 独立 HTTP 回环端口与 CA 系统信任/CLI `ca` 流程；跑全量门禁并刷新验收记录。基于任务 01/02 合入后的集成分支。

## 交付

1. **E2E 脚本更新**：
   - `tests/deploy/mcp_checks.py` / `run_deploy_verification.py` / `run_offline_package_verification.py` / `deploy_helpers.py`：
     * MCP 改用独立 HTTP 回环端口（`http://127.0.0.1:<mcp_port>/mcp`；从 `mcp config --client` 解析 URL/headers 后调用）；旧 HTTPS `/mcp` 断言 404；MCP 端口 `/v1/*`/`/health` 404、非 POST 405、Host 白名单/Origin/非回环（如可构造）拒绝；真实中心三工具/search/get/request access；`mcp config --client` 新 URL、无 CA/type；`--json` 9 字段 HTTP URL + CA 保留；`--home`/未 setup/PAT 缺失；`info` 显示 MCP 地址；`status --json` 仍 8 字段。
     * 自定义 `--mcp-port` 安装/升级保留默认/自定义端口；多实例不同 MCP 端口；端口占用启动失败（可隔离构造）；容器 host 网络下 host 可访问 MCP HTTP，容器内不重复端口映射；无旧 HTTPS `/mcp` 双端点。
     * CA 信任：非交互连接器安装默认尝试（在测试环境无 root/免密 sudo 时应快速失败/警告且不挂起），显式 `--no-trust-system-ca` 跳过；断言输出信任状态（已/未安装/跳过/系统信任模式）与手动命令；交互式确认（如可安全用 PTY/fake，不得真实改宿主系统信任）；`--trust-system-ca` 失败不误报；中心安装器默认/跳过/已信任检查与输出；连接器容器/独立包/Windows 静态/升级/重装行为；不真实写系统信任库（测试用 `--no-trust-system-ca` 或保留无需修改的断言）。
     * CLI `ca download` / `ca trust`：真实安装后（独立包/容器/Windows 静态视能力）：`ca download` 默认/`--out`/`--force`/`--json`、本地优先/缺失从中心、只落文件不改系统；`ca trust` 已信任/`--yes`/非 TTY 退出 2/失败退出 1+手动命令/`--json`/`--home`/未配置实例/不要求连接器运行；容器形态宿主执行；测试不得真实修改宿主系统信任（可用 `--json`/fake 或只验证已信任/失败路径；成功安装路径可用模拟或留人工并如实记录）。
     * 非 MCP 不回归：`/v1/projects/ingest`、`/v1/files/content`、浏览器 Web 下载、CLI ingest/download、MCP 三工具、升级/卸载、SKILL 包。
   - `scripts/e2e-installers.sh`、`e2e-offline-packages.sh`：包复用输入/期望（新 helper `connector-ca-trust.sh`、顶层文件清单、`--mcp-port`/`--no-trust-system-ca` 传参、MCP HTTP 端口检查）；非交互 e2e 安装显式传 `--no-trust-system-ca`（若默认尝试在测试环境产生不必要警告/失败）；确保隔离 HOME/端口/目录、不修改宿主系统信任。
   - 包/部署断言：Linux 包顶层 5 文件（含 helper）、容器包文件清单/package-info、Windows 包模板/安装器参数/静态检查、`BUILD-INFO`/复用兼容逻辑。
2. **文档**：
   - `tests/deploy/README.md`、`tests/connector/README.md` 测试矩阵/数量/覆盖面更新。
   - 跨文档一致性：`docs/mcp.md`/`docs/connector*.md`/`docs/deployment.md`/`docs/windows-connector-acceptance.md`/`docs/current.md`/`AGENTS.md`/`README.md` 中 MCP 地址/端口、CA 默认信任、`ca` 命令、未完成项（Windows 原生/真实 sudo 提权成功路径等如实）；不把远端 MCP/远端文件系统/远端下载列为待办。
   - `docs/acceptance-record.md` 按最终 HEAD 全部重写/刷新：MCP HTTP 端口、CA 默认/非交互/手动 CLI、E2E、全量门禁、包文件数/大小/sha256、测试数/链接数、未完成项；旧验收记录中 HTTPS MCP/旧 CA 描述更新。
3. **门禁（在最终 HEAD 全跑，记录命令/退出码/耗时/脱敏摘要/包摘要）**：
   - `cd src/connector && npm test && npm run typecheck`
   - 全部 `tests/connector/test-*.sh`（含 `test-windows-files.sh`、`test-skill-package.sh`）
   - `cd web && npm run check`（如 Web 未变更也应通过）
   - `bash scripts/check-docs.sh`
   - `bash scripts/package-skills.sh`（如 data-governance 文档变更）
   - `bash scripts/package-connector.sh`、`bash scripts/package-connector-container.sh`（按需 `--rebuild`/复用）
   - `bash scripts/e2e-installers.sh`、`bash scripts/e2e-offline-packages.sh --rebuild`（按需）、`bash scripts/e2e.sh --with-gates`（重置开发栈 `feedstock`，约 5 分钟；不并行）
   - `git -c core.whitespace=cr-at-eol diff --check`
   - 包/中心/连接器哈希随 commit/时间变化，以最终输出为准记录。
4. 收尾：Comments 记录门禁/失败与修复/包摘要/未覆盖项/给评审的接口与测试要点；中文 commit；合并集成分支 `integration/mcp-http-ca-trust` 最新提交并重跑关键检查；不要 push/PR；不删 worktree。

## Comments

### 交付摘要（实现提交 `24f5cf2c1`，基于 `integration/mcp-http-ca-trust@bf71bad`；分支 `m03-e2e-acceptance`）

**代码/测试（`tests/deploy/**`、`tests/connector/**`、`scripts/e2e*.sh`、`scripts/demo.sh`、`scripts/seed-demo.py`、`scripts/dev-up.sh`、`scripts/demo-up.sh`、`docs/**`）**
- `tests/deploy/mcp_checks.py`：MCP 探针改为明文 HTTP 回环（`http://127.0.0.1:<mcp_port>/mcp`，无 CA）；新增原始 HTTP 请求助手（精确控制 Host）与断言：Host 白名单（允许 `127.0.0.1`/`localhost`/`LOCALHOST`/`[::1]:<port>`；缺失/其他主机/其他端口/缺端口/重复 → `403 host_not_allowed`）、MCP 端口仅 `POST /mcp`（`/health`、`/v1/*`、`/`、`/mcp/`、`/MCP` → 404）、旧 HTTPS `/mcp` POST/GET → 404、仅回环监听（`ss -ltnH` 仅 `127.0.0.1:<port>` + 非 loopback TCP 连接拒绝）；`mcp config --client/--json` 断言 HTTP URL、`--client` 无 CA/type、`--json` CA 字段保留、instructions 含 HTTP 回环/无需 CA/`ca trust`；`mcp_probe` 更新。
- `tests/deploy/deploy_helpers.py`：包输入加入 `scripts/connector-ca-trust.sh`；新增 `make_fake_trust_root`、`make_fake_sudo`、`CA_DOWNLOAD_JSON_FIELDS`/`CA_TRUST_JSON_FIELDS` 与 `assert_ca_download_json`/`assert_ca_trust_json`（fake root/fake sudo，不触碰宿主信任）。
- `tests/deploy/run_deploy_verification.py`：A 默认 MCP 端口 = 连接器端口 + 1，B 显式自定义 `--mcp-port`；新增/更新用例 2.3（跳过信任状态、`MCP_PORT`/`mcp_listen_port`、MCP 地址、helper 安装）、2.4（`info` 9 字段含 `mcp_url`）、**2.4b**（占用 MCP 端口启动失败：`local MCP HTTP`/`127.0.0.1:<port>`/`EADDRINUSE`/`no automatic fallback`、HTTPS 不残留监听、释放后恢复）、2.7（HTTP 端点契约/Host/表面/旧 HTTPS/仅回环）、2.11（升级保留默认 MCP 端口；`--trust-system-ca` + fake root/fake sudo/EUID 失败不误报、`CA_TRUST_STATE=not_installed`）、2.12（B 自定义端口、fake root 已信任默认路径、B 旧 HTTPS 404、A/B 独立可用）、2.13（HTTP URL、旧配置缺 `mcp_listen_port` 按 `listen_port+1` 推导、非法/冲突/越界/65535 退出 2、`--home`、离线、未 setup、`--client` 驱动 `/mcp`）、**2.13b**（`ca download` 默认/`--out`/`--force`/已存在/拒绝覆盖实例 CA/本地 CA/中心获取/只落文件；`ca trust` 非 TTY 退出 2、fake root+fake sudo `--yes` 失败退出 1+手工命令、fake root 已信任 `already_trusted`、`--home` 未配置退出 2、帮助/`ca status`；连接器停止时可用）、2.14（卸载释放 HTTPS 与 MCP 端口）；中心安装显式 `--no-trust-system-ca`、重跑 fake root 已信任（`CA_TRUST_STATE=trusted`/`CA_TRUST_INSTALLED=1`）、组织 CA `CENTER_INSTALL_TRUST_CA=0` 跳过；敏感扫描/报告/summary 同步。
- `tests/deploy/run_offline_package_verification.py`：容器包清单加 `connector-ca-trust.sh`（12 文件）；`--mcp-port` 默认 9665（自定义）；中心 `--no-trust-system-ca`；容器安装/升级（`CONNECTOR_INSTALL_TRUST_CA=0`）/重装（fake root 已信任）信任状态；HTTP MCP 契约/Host/旧 HTTPS 404/MCP 端口表面/`ss` 仅回环/LAN 拒绝/容器 `NetworkMode=host`、无端口映射、宿主直达；`mcp config` 人读含 MCP 端口/Host 白名单/明文 HTTP 回环无需 CA/`ca trust`；宿主侧 `ca download`/`ca trust`（连接器停止时执行、实例/中心获取、fake root 已信任/失败、`--home` 未配置、容器不启动）；升级与重装保留自定义 MCP 端口；`info` 9 字段；卸载释放 MCP/HTTPS 端口；敏感扫描/报告/print 同步。
- `scripts/e2e-installers.sh`：纳入 `tests/connector/test-ca-trust.sh`（7 脚本）；包输入加 `scripts/connector-ca-trust.sh`；保留端口加 9445/9446/9545/9546；默认 MCP 端口预检/清理校验（9645）；帮助同步。
- `tests/connector/test-standalone-install.sh`：新增“从保留 `data/` 重装未传 `--mcp-port` 时沿用 `connector.json` 的 MCP 端口”断言（489 pass）。
- 产品最小修复：`scripts/install-connector.sh`、`scripts/install-connector-standalone.sh` 在 `install.env` 已随卸载移除但 `data/connector.json` 仍存在时，重装未传 `--mcp-port` 沿用已保存的 MCP 端口（避免静默回落到 `listen_port + 1`）；由离线实栈重装与 standalone shell 测试覆盖。
- 演示双连接器 MCP 端口：`scripts/seed-demo.py` 两个连接器显式 `mcp_listen_port`（开发 9445/9446、独立演示 9545/9546）并校验与中心/HTTPS 端口不冲突；`scripts/dev-up.sh` 写入 `DEMO_CONNECTOR_MCP_PORTS`；`scripts/demo.sh` 新增 `--connector-mcp-ports`、默认 9545/9546、端口占用/保留端口校验、`deploy.env`/manifest/`DEPLOY-INFO`/帮助/状态输出；`scripts/demo-up.sh` 输出/注释同步；`docs/demo.md`/`docs/demo-deploy.md`/`docs/deployment.md`/`docs/connector-setup.md`/`AGENTS.md` 同步。
- 文档：`tests/deploy/README.md`、`tests/connector/README.md` 矩阵/数量/覆盖更新；`docs/connector.md` 修正本地 MCP 端口描述；`docs/acceptance-record.md` 全量刷新（MCP HTTP/CA/CLI ca/包摘要/测试数/未完成项；Windows 原生与真实 root/免密 sudo 成功路径列为人工项；不把远端 MCP 列为待办）。

**门禁（最终实现提交 `24f5cf2c1`；均为退出码 0）**
| 命令 | 结果 | 耗时 |
| --- | --- | --- |
| `cd src/connector && npm test` | 273/273 通过（首次出现随机端口被并行测试占用的环境抖动，单独重跑 273/273；`e2e.sh` 内 contract-check 再跑通过） | 约 8s |
| `cd src/connector && npm run typecheck` | 通过 | 1s |
| `cd web && npm run check` | 通过 | 4s |
| `bash tests/connector/test-ca-trust.sh` | 75 通过 / 0 失败 | 1s |
| `bash tests/connector/test-control-entry.sh` | 1018 通过 / 0 失败 | 29s |
| `bash tests/connector/test-global-cli.sh` | pass: 858 / fail: 0 | 8s |
| `bash tests/connector/test-container-install.sh` | pass: 619 / fail: 0 | 9s |
| `bash tests/connector/test-standalone-install.sh` | pass: 489 / fail: 0 | 26s |
| `bash tests/connector/test-windows-files.sh` | 117 通过 / 0 失败 | <1s |
| `bash tests/connector/test-skill-package.sh` | 全部通过（38/38 固定用例） | 1s |
| `bash scripts/check-docs.sh` | OK（79 Markdown、794 链接；README 87/120、AGENTS 101/180） | 1s |
| `bash scripts/package-skills.sh` | 9 文件；53,080 字节；sha256 `24a3ae2b…` | <1s |
| `bash scripts/package-connector.sh` | 通过（含 verify-package 全生命周期） | 21s |
| `bash scripts/package-connector-container.sh` | 通过（镜像 `feedstock-connector:24f5cf2c1`） | 10s |
| `bash scripts/e2e-installers.sh` | 29/29 用例通过；敏感扫描 167 目标/16 秘密/5 模式 → 0 命中；无残留；端口 9143/9644/9645 空闲 | 155s（验证 75.0s） |
| `bash scripts/e2e-offline-packages.sh --rebuild` | 通过；敏感扫描 85 目标（mcp config 12 仅 PAT 例外）/15 秘密/5 模式 → 0 命中；无残留；端口 9153/9654/9665 空闲 | 192s |
| `bash scripts/contract-check.sh` | 通过（首次独立运行同因端口抖动失败，重跑通过） | 20s |
| `bash scripts/e2e.sh --with-gates` | 全绿：reset 2s/dev-up 16s/后端 60/60 49s/连接器包+smoke 24s/Web 80s/日志扫描 0 命中/docs 1s/Go 72s/contract 20s/embedding 3s/web check 4s | 273s |
| `git -c core.whitespace=cr-at-eol diff --check` | 通过 | <1s |

- 连接器包（`24f5cf2`）：Linux `feedstock-connector-linux-x86_64.tar.gz` 43 文件、44,146,228 字节、sha256 `695833e4c58d31e34713ba6456f581a2bf5df7bd264d7f10ee35ad72f40c3b05`（`e2e.sh` 最终重建；同 commit/输入的 `a2c52b50…` 用于 e2e-installers 29/29 验证）；Windows `feedstock-connector-windows-x64.zip` 50 文件、33,441,106 字节、sha256 `caa29ed2f3d89b29e0346afa8e6405a39d5f55026c4ad82087e4bef682ebc19a`（`11b734ce…` 用于验证）。
- 中心源码发布包（`24f5cf2`）：`feedstock-center-24f5cf2c1.tar.gz` 348 文件、6,074,891 字节、sha256 `1112f61c3cd9ab399b8c2a6f213597c95bac3d8de940f2b54e2fe99d22ee4381`（e2e-installers 现场构建的 `9c82b817…` 已验证）。
- 中心离线包：`feedstock-center-24f5cf2c1-linux-amd64.tar.gz` 10 文件、390,990,412 字节、sha256 `01c455b3…`；容器离线包：`feedstock-connector-24f5cf2c1-linux-amd64.tar.gz` 12 文件、70,656,452 字节、sha256 `d7ff5110…`（`image_tar_sha256=8af16c47…`）。
- 未覆盖/人工项：Windows 原生安装/托盘/CLI PATH/指针 ACL/卸载、Windows 本地 HTTP `/mcp`/`mcp config`/`download`/`ca`/证书存储（静态与单测）；Linux 真实 root/免密 sudo 写入系统信任成功路径（fake root/fake sudo 覆盖已信任/失败/跳过）；交互式 sudo 密码输入；真实多机/NAT、浏览器人工信任、CRL/OCSP、systemd/Windows Service；L5 真实业务语料；人工验收环境 `feedstock-demo` 未更新。
- 评审要点：`mcp_checks.py` 的 Host 断言使用原始 `http.client`（不自动补 Host）与 `ss -ltnH`；`ca` 测试全部落在 fake root + fake sudo + `CONNECTOR_CA_TRUST_EUID=1000`，不读写真实 `/etc`/`/usr`；`e2e-installers` 验证包与最终包因构建时间戳不同哈希不同但同 commit/输入；`npm test` 与 `contract-check` 的随机端口抖动来自测试 `getFreePort` 在并行文件间被抢占，非本次改动引入，重跑与 `e2e.sh` 内均通过。

### 最终复核（实现提交 `7f20540a9`；在端口分配加固后全量重跑，取代上文 `24f5cf2c1` 的包摘要与耗时）

- 追加提交：`24f41bf`（状态轮询固定目标实例与跳过信任断言修正）、`0ed3839`（从保留 `data/` 重装沿用已保存 MCP 端口的产品最小修复）、`24f5cf2`（standalone 重装断言）、`7f20540`（测试端口分配加固：`src/connector/test/helpers/stack.ts` 的 `getFreePort` 按进程分配互不重叠端口段并校验 `+1`；`test-standalone-install.sh`/`test-control-entry.sh` 的 `free_port` 校验 `+1..+4` 并持久化序号）；随后仅验收记录/题单文字提交。
- 最终门禁（均退出码 0，实现提交 `7f20540`）：
  - `cd src/connector && npm test`：273/273（加固后连续 3 次运行通过；`e2e.sh` 内 contract-check 再通过）；`npm run typecheck` 通过。
  - 7 个 shell 脚本：ca 75、control 1018、global 858、container 619、standalone 489、windows 117、skill 38/38 均通过（e2e-installers 内 7/7 通过）。
  - `bash scripts/package-skills.sh`：9 文件、53,080 字节、sha256 `24a3ae2b…`。
  - `bash scripts/package-connector.sh`：22s 通过；`bash scripts/package-connector-container.sh`：11s 通过。
  - `bash scripts/e2e-installers.sh`：157s（验证 74.9s）；29/29；敏感扫描 167 目标/16 秘密/5 模式 → 0 命中；端口 9143/9644/9645 空闲；验证包 Linux `6daadca4…` / Windows `de8dee4e…`、中心包 `f3705695…`。
  - `bash scripts/e2e-offline-packages.sh --rebuild`：189s；通过；85 目标（mcp config 12 仅 PAT 例外）/15 秘密/5 模式 → 0 命中；端口 9153/9654/9665 空闲。
  - `bash scripts/contract-check.sh`：21s 通过；`bash scripts/e2e.sh --with-gates`：269s 全绿（reset 2s、dev-up 16s、后端 60/60 49s、连接器包+smoke 24s、Web 80s、日志扫描 0 命中、docs 1s、Go 69s、contract 21s、embedding 2s、web check 3s）。
  - `bash scripts/check-docs.sh`：OK（79 Markdown/794 链接；README 87/120、AGENTS 101/180）；`git -c core.whitespace=cr-at-eol diff --check` 通过。
- 最终包摘要（`7f20540`）：连接器 Linux 43 文件、44,146,888 字节、sha256 `a3cd0fcf1eb1c27dbcabe2ca8bb09d7adc59fd955ed1a411a5f31675d6d29c17`（`e2e.sh` 最终重建；`6daadca4…` 用于验证）；Windows 50 文件、33,441,106 字节、sha256 `045affb107c07aa0dcc1a899d1df4afd82d140b1422b2aa1ed9726f8729c66b1`（`de8dee4e…` 用于验证）；中心源码包 `feedstock-center-7f20540a9.tar.gz` 348 文件、6,072,937 字节、sha256 `87d46de1…`；中心离线包 `feedstock-center-7f20540a9-linux-amd64.tar.gz` 10 文件、390,990,315 字节、sha256 `ee64c151…`；容器离线包 `feedstock-connector-7f20540a9-linux-amd64.tar.gz` 12 文件、70,656,181 字节、sha256 `1facd510…`（`image_tar_sha256=1853fcf0…`）。
- 最终 HEAD 复跑（验收记录/题单文字提交）：复用 `tmp/center-package/feedstock-center-7f20540a9.tar.gz` 与最终连接器包执行 `bash scripts/e2e-installers.sh --no-build` 通过；`bash scripts/check-docs.sh`、`cd src/connector && npm test`、`npm run typecheck`、`git -c core.whitespace=cr-at-eol diff --check` 均通过。
- 说明：上文章节中 `24f5cf2c1` 的包摘要/耗时已被本节 `7f20540` 重跑结果取代；产品行为、测试断言与文档口径一致。

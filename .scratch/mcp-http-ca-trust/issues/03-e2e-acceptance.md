Status: ready-for-agent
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

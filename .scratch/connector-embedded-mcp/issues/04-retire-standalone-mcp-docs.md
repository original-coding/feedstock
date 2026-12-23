Status: ready-for-agent
Type: task
Area: integration
Blocked by: 01, 03
Write scope: `src/mcp/**`（删除）、`scripts/package-mcp.sh`（删除）、`scripts/e2e-mcp.sh`（删除）、`tests/mcp/**`（删除）、`docs/mcp.md`、`spec/README.md`、`docs/README.md`、`README.md`、`AGENTS.md`、`docs/current.md`、`docs/deployment.md`、`docs/connector.md`、`docs/connector-container.md`、`docs/connector-setup.md`、`docs/windows-connector-acceptance.md`、`docs/data-governance.md`、`docs/design/**`、`docs/adr/**`、`docs/backlog.md`、`src/connector/README.md`、`tests/connector/README.md`、`.scratch/connector-embedded-mcp/issues/04-retire-standalone-mcp-docs.md`；`docs/acceptance-record.md` 由 T05 负责

# 04 旧独立 MCP 退役与文档/ADR/入口收口

## 背景

按 `.scratch/connector-embedded-mcp/spec.md`（先完整阅读）§3.5，MCP 改为连接器内嵌本地 MCP：三工具、同端口 `/mcp`、loopback、连接器 PAT、下载走全局 CLI；旧独立 `feedstock-mcp` Go 进程/stdio/共享 HTTP/发布包/测试/文档全部退役，不再保留兼容层。

前置：T01（新 `spec/mcp` 契约与实现）和 T03（CLI `download`/`mcp config`）已合并；T02（容器 ingest 临时目录/移除 direct/锁）已合并。先读 01/02/03 的 Comments 与 `spec/mcp`。

## 交付

1. 删除旧独立 MCP 资产：
   - `src/mcp/**`、`scripts/package-mcp.sh`、`scripts/e2e-mcp.sh`、`tests/mcp/**`、`src/mcp/README.md`；清理仓库中仍引用这些路径/命令的脚本、README、文档、测试、CI/验收命令（保留 `.scratch/` 历史工单/spec；搜索 `feedstock-mcp`、`package-mcp`、`e2e-mcp`、`tests/mcp`、`src/mcp`、`feedstock_download_file`、`stdio` MCP、独立 MCP 进程等）。
   - 旧 `docs/mcp.md` 重写为“连接器内嵌本地 MCP 使用指南”：MCP 由连接器提供；同机 agent；`feedstock-connector mcp config [--json]` 获取 URL/PAT/CA/下载命令；`/mcp` 认证/loopback；三工具；`feedstock-connector download` 下载闭环；示例配置（通用 `mcpServers` + PAT header）；限制（仅本地、单用户、无 stdio/远程）；旧独立 MCP 不再存在。
   - 新增 ADR（建议 `docs/adr/0013-connector-hosted-local-mcp.md`）：记录连接器内嵌本地 MCP、单用户连接器 PAT、三工具、CLI 下载、容器 ingest 任务临时目录/移除 `--direct` 与跨进程锁的决策及后果；修订/取代 ADR-0010 的相关决策（保留 ADR-0010 历史文件但更新状态/引用/范围说明；按仓库 ADR 惯例处理），更新 ADR/设计文档索引。
2. 更新共享入口与范围文档：
   - `README.md`、`AGENTS.md`、`docs/README.md`：MCP 描述改为连接器内嵌本地 MCP + CLI 下载；移除 `feedstock-mcp` 独立包/`package-mcp.sh`/`e2e-mcp.sh`/`tests/mcp` 命令与导航；更新测试命令（连接器 MCP 测试、`tests/connector/test-*.sh`）；保持 README≤120、AGENTS≤180 行与 `check-docs` 通过。
   - `docs/current.md`：当前范围改为连接器内嵌 MCP（三工具、本地 loopback、PAT、CLI 下载）；不再包含独立 agent 侧 MCP/stdio/共享 HTTP；明确不提供数据治理 MCP、检索 CLI；MCP 不改变权限/审批等。不要把“远端 MCP/远端文件系统/远端下载”列为未完成或待办。
   - `docs/deployment.md`：移除 MCP 独立打包/stdio/HTTP 共享部署命令/门禁；更新连接器部署后 `mcp config`/`download`/本地 MCP 配置与验收命令；§8.4 与实际脚本一致。
   - `docs/connector.md`、`docs/connector-container.md`、`docs/connector-setup.md`：补充内嵌 MCP 端点/认证/三工具/CLI 下载/`mcp config`；更新容器 ingest（任务临时目录复制+路径改写，无宿主挂载/`--direct`/跨进程锁；存储不再有 `locks/`）；下载容器任务临时目录+宿主复制；删除旧 direct/锁/挂载描述；保持命令/路径/端口一致。
   - `docs/windows-connector-acceptance.md`：新增 Windows 下本地 MCP（`/mcp` loopback/PAT）、`mcp config`、`download`（宿主路径/覆盖/原子性）、容器无（Windows 独立包）、旧 skills/旧 MCP 无残留等人工验收项；明确未实机验证。
   - `docs/data-governance.md`：如引用检索/下载，更新为 MCP 检索/申请 + CLI 下载（数据治理仍 SKILL+CLI）；保持业务规则与 `docs/current.md` 一致；若修改需重跑 `bash scripts/package-skills.sh` 并记录摘要。
   - `docs/design/**`（systems/connector/platform/contract、acceptance、README 等）、`docs/adr/**`（ADR-0010 引用/状态、新 ADR、ADR 索引）、`docs/backlog.md`、`docs/design/windows-connector-tray.md`、`src/connector/README.md`、`tests/connector/README.md` 等：清理独立 MCP/旧下载/旧锁/旧 direct 描述；补充新测试/结构/命令。
   - `docs/acceptance-record.md` 由 T05 更新；本任务不要改该文件。
3. 验证：`bash scripts/check-docs.sh` 必须通过（链接、README/AGENTS 预算、历史词）；`grep` 确认旧 MCP 资产/命令/文档残留（允许 `.scratch` 历史）；`bash scripts/package-skills.sh`（若改 data-governance）；与 T01/T03 的契约/CLI 输出逐项核对一致。运行 `bash tests/connector/test-*.sh` 确认删除旧 MCP 后无坏引用（T05 会再全量跑）。
4. Comments 记录：删除/修改文件清单、ADR 路径与决策、文档一致性检查、残留说明、给 T05 的测试/验收记录要点（哪些 MCP 测试/命令被删、新测试入口/门禁、未完成项）。

## 验收

- 仓库中旧独立 MCP（`src/mcp`、`package-mcp`、`e2e-mcp`、`tests/mcp`、独立 stdio/共享 HTTP 文档/命令、`feedstock_download_file`、`--direct`/跨进程锁/宿主挂载说明）不再作为当前实现/待办出现；历史 `.scratch` 可保留。
- 文档准确描述：连接器内嵌本地 MCP、三工具、`/mcp` 认证/loopback、`mcp config`、CLI `download`、容器 ingest 临时目录；不把远端 MCP/远端文件系统/远端下载写成未完成项。
- 新 ADR 记录决策并更新索引/引用；`check-docs.sh` 通过；README/AGENTS 预算满足；无秘密/本机路径泄漏。

## 验证

- `bash scripts/check-docs.sh`
- `bash scripts/package-skills.sh`（如涉及 `docs/data-governance.md`）
- `grep -rn` 残留检查（`src/mcp`、`package-mcp`、`e2e-mcp`、`tests/mcp`、`feedstock_download_file`、`--direct`、`storage/locks`、`远端 MCP`、`stdio` MCP、`共享 HTTP` 等）
- `bash tests/connector/test-global-cli.sh`、`test-control-entry.sh`、`test-container-install.sh`、`test-standalone-install.sh`、`test-windows-files.sh`、`test-skill-package.sh`（若受影响）
- 在 Comments 记录结果、残留/例外、给 T05/lead 要点。

## Comments

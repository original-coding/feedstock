Status: ready-for-agent
Type: task
Area: integration
Blocked by: 01, 02, 03, 04
Write scope: `tests/deploy/**`、`scripts/e2e-installers.sh`、`scripts/e2e-offline-packages.sh`、`scripts/e2e.sh`（如需）、`tests/connector/README.md`（如需）、`docs/acceptance-record.md`、`.scratch/connector-embedded-mcp/issues/05-e2e-tests-acceptance.md`

# 05 测试/实栈门禁与验收记录

## 背景

按 `.scratch/connector-embedded-mcp/spec.md`（先完整阅读），T01–T04 已实现连接器内嵌本地 MCP、三工具、CLI `download`/`mcp config`、容器 ingest 临时目录与旧 MCP 退役/文档。本任务把这些能力纳入自动化测试与实栈门禁，更新 `tests/deploy/**`/e2e 脚本与 `docs/acceptance-record.md`，并跑通全部门禁。

前置：T01–T04 已合并；先读它们的 Comments 与当前测试脚本。T04 已改其他 docs；本任务只负责测试/门禁与 `docs/acceptance-record.md`（可最小修测试相关 `tests/connector/README.md`）。

## 交付

1. 更新部署验证与 e2e：
   - `scripts/e2e-installers.sh`、`tests/deploy/run_deploy_verification.py`、`tests/deploy/run_offline_package_verification.py`、`tests/deploy/README.md`：
     - 删除旧 `tests/mcp`/`e2e-mcp`/旧 MCP 独立进程依赖/命令；确保 e2e 入口不再引用被删资产。
     - 新增实栈断言（独立包与容器）：
       - 安装后从宿主机访问 `https://127.0.0.1:<connector-port>/mcp`：loopback 正常；非 loopback/Origin/无 PAT/错 PAT 按契约拒绝；`initialize`/`tools/list` 精确三工具（无 download）；`initialize.instructions` 指引用 CLI `download`；真实中心/连接器下 `feedstock_search_projects`/`get_project`/`request_access`（至少搜索/详情；申请可覆盖 pending/权限或复用既有授权流程）成功；无敏感日志。
       - `feedstock-connector mcp config --json`：字段/URL/PAT/CA/data_dir/download_command/mcp_servers；`--home`；PAT 缺失/未 setup 错误（可在隔离目录/失败路径覆盖）；输出含 PAT 按设计，新增敏感扫描目标需谨慎不误报（或只扫描其他日志/文件，不扫描该命令输出中的 PAT；文档说明）。
       - `feedstock-connector download`：用 MCP 搜索/详情拿到的 `project_id`/`file_id`，下载到临时目标目录，校验 SHA-256/字节与源文件一致；`--force` 覆盖/无 `--force` 拒绝；目标已存在/失败清理；容器形态验证 `.download-tmp` 临时路径与最终宿主目标、`.download-tmp` 清理、无 agent 目标目录挂载；独立包直接落盘；下载路径可用。
       - 容器 `ingest`：使用宿主绝对/相对 `local_disk_path` 成功接入（验证 `.ingest-tmp` 复制+路径改写+清理，无 `--direct`/宿主挂载；数据目录无 `storage/locks`）；`/data/...` 兼容（如适用）；旧 `--direct`/跨进程锁测试已移除。
       - 旧 MCP/旧 skills 无残留、连接器包内容/测试门禁更新；`e2e-installers.sh` 包复用检查覆盖新/删除的源码路径（如删除 `src/mcp` 不再导致误判；安装相关脚本/文档变更时重建）。
     - `scripts/e2e.sh` / 其它门禁若引用 `package-mcp`/`e2e-mcp`/`tests/mcp` 需清理；全量 `e2e.sh --with-gates` 在最终 HEAD 跑通。
   - 如现有 `tests/connector/test-*.sh` 已覆盖部分单测，e2e 重点覆盖真实安装/中心/连接器/CLI/MCP/下载/接入闭环；避免重复跑两套临时栈（e2e-installers 与 e2e-offline 顺序执行）。
2. 测试/门禁运行与记录：
   - `bash tests/connector/test-control-entry.sh`、`test-global-cli.sh`、`test-container-install.sh`、`test-standalone-install.sh`、`test-windows-files.sh`、`test-skill-package.sh`
   - `cd src/connector && npm test && npm run typecheck`
   - `bash scripts/check-docs.sh`
   - `bash scripts/package-skills.sh`
   - `bash scripts/package-connector.sh`
   - `bash scripts/e2e-installers.sh`
   - `bash scripts/e2e-offline-packages.sh`（必要时 `--rebuild` 构建当前 HEAD 容器包/镜像）
   - 全量 `bash scripts/e2e.sh --with-gates`（会重置开发栈 `feedstock`，允许；不要与上述 e2e 并行）
   - `git -c core.whitespace=cr-at-eol diff --check`
   - 记录退出码/耗时/脱敏摘要/包文件数/大小/sha256/敏感扫描结果。
3. `docs/acceptance-record.md`：
   - 按最终 HEAD 实测刷新：本轮连接器内嵌 MCP/三工具/CLI download/mcp config/容器 ingest 临时目录/旧 MCP 退役/连接器包/中心安装器/全量 E2E/文档/测试数量/包摘要；明确记录 MCP 测试与旧 `tests/mcp`/`e2e-mcp`/`package-mcp` 已退役；未完成项如实保留（Windows 原生实机、系统信任 root、L5 等）。
   - 不把“远端 MCP/远端文件系统/远端下载交付”写成未完成项或待办（不属于本设计）；必要时一句说明 MCP 仅同主机本地使用。
   - 不照抄旧数字；确保 `check-docs.sh` 最终通过（若最后编辑改变链接数，按最终输出修正并复跑）。
4. 发现产品/测试缺陷：优先最小修复并在 Comments 记录（改 T01–T04 代码需最小、说明）；重大缺陷回报 lead。不要用放宽断言/文档掩盖。
5. Comments 记录：改动文件、门禁命令/退出码/耗时/脱敏摘要、包摘要、失败与修复、未覆盖项、最终验收结论。提交信息中文。

## 验收

- `tests/deploy` 与 e2e 入口不再依赖旧 MCP；新增实栈覆盖 MCP `/mcp`（本地/PAT/三工具/无 download/instructions）、CLI `download`、`mcp config`、容器 ingest 临时目录/路径改写/清理、无旧 `--direct`/锁。
- 上述全部门禁在当前 HEAD 通过；`docs/acceptance-record.md` 与最终结果一致、未完成项如实；不把远端能力列为待办。
- 无秘密/大产物入库；不触碰人工验收环境。

## 验证

- 执行上述命令并记录在 Comments；`git diff --check`（含 CRLF 文件用 `-c core.whitespace=cr-at-eol`）；复核 `git diff --stat` 与秘密扫描。
- 在 Comments 给 lead 最终摘要与未完成/风险。

## Comments

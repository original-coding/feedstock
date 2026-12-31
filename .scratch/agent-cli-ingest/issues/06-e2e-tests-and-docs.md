Status: ready-for-agent
Type: task
Area: tests-docs
Blocked by: 02, 03, 04, 05
Write scope: `tests/e2e/**`、`tests/deploy/**`、`tests/connector/README.md`、`tests/deploy/README.md`、`docs/**`（除 04 已改的 data-governance/current/AGENTS/README 外）、`docs/acceptance-record.md`（仅追加）、`spec/README.md`、`spec/mcp/README.md`（若 01 未改完）、`scripts/check-deploy-static.py`（若 05 未改完）、`scripts/e2e-installers.sh`/`e2e-offline-packages.sh`（e2e 断言）、`scripts/demo*`、`scripts/seed-demo.py`（文档/命令引用）

# 06 更新部署/后端 E2E、静态门禁与全部技术文档

先读 spec §3、§4、§6，以及 issue 02/03/04/05 的 Comments。本 issue 把剩余测试/部署验证/文档全部迁到新模型，并让常规门禁通过。最终全量与临时混合验证分别在 07/08。

## 1. 后端/部署 E2E 迁到 agent CLI + work-root

- `tests/e2e/e2e_common.py`：
  - 删除/替换 `CONNECTOR_DOWNLOAD_BIN`/`CONNECTOR_INGEST_BIN`、旧三二进制 preflight；改为发现/使用 `feedstock-connector-agent`（或包安装后的 CLI 路径）。
  - 提供准备 work-root 的小工具（`connector.json` + `secrets/pat.txt` + CA 映射），供未安装/直跑类测试使用；不要复用旧 `--config/--pat`。
- `tests/e2e/backend.py`：
  - 所有 `feedstock-connector-ingest --config ...`/`FEEDSTOCK_PAT` 调用改为 agent CLI `--work-root <root> ingest --request ...`；`download` 调用改为 `--work-root`；准备每个实例的数据根/PAT 目录，避免把凭据放入请求/日志。
  - 启动/预检检查两二进制（主 + agent），不再检查旧两工具；帮助/退出码/错误断言更新（agent CLI 错误不出现自身凭据）。
  - 测试新增/保留：预检阻断（业务凭据/坏 hash/字段）、容器映射（如有）、下载成功/失败；按现有后端测试范围，不重写无关业务断言。
  - 日志/输出扫描：自身凭据不出现（`[REDACTED]`/类别计数），业务原文/秘密仍不落日志。
- `scripts/package-connector.sh --smoke` 由 05 改；本 issue 确认 e2e/backend 不再依赖直跑模式。`tests/connector` 中如有直跑引用也一并清理。

## 2. 部署验证与 MCP 检查

- `tests/deploy/deploy_helpers.py`：
  - `CONNECTOR_PACKAGE_INPUT_PATHS` 增删（`src/cmd/feedstock-connector-agent`、`src/internal/agentguide`；删除旧 cmd）；Linux/Windows/container 文件集合 8/19/11；包内容/大小/版本断言；不再把 SKILL 当包输入/产物。
- `tests/deploy/mcp_checks.py`：
  - `TOOL_ORDER` 5 个；tools/list 精确 5；MCP 工具数/顺序断言；“三工具”文案改五工具/3 访问+2 接入指引。
  - `initialize.instructions` 断言更新：含“feedstock 数据接入”、`feedstock_get_ingest_guide`、`feedstock_get_ingest_work_root`、agent CLI 下载；不含 `PAT`/`ca trust`/“无需部署 CA”/旧 `feedstock-connector-download`（按 01 最终文本）；`MCP_DOWNLOAD_COMMAND` 来源更新。
  - 本地工具结果包络断言：guide raw Markdown（无 structuredContent）、root minimal JSON（无 schema_version/request_id）、无中心调用、错误 `mcp.work_root_unavailable`；与 Go 测试一致。
  - `mcp config` 相关断言：容器数据路径、download_command 新 agent CLI/`--work-root`；如 03 更新了 `mcp config` instructions，则同步；注意区分 operator 输出与 agent 工具结果，不要误删 PAT/CA 运维字段。
- `tests/deploy/run_deploy_verification.py`、`run_offline_package_verification.py`：
  - 包文件集合/app/bin/CLI 目录（主 + agent）、Windows exe 列表、卸载/旧残留清理、MCP 5 工具、instructions、download_command、agent 安装/版本。
  - 所有主 CLI `feedstock-connector ingest/download` 调用改 agent CLI `--work-root`；setup 的下一步提示/帮助断言更新。
  - 容器验证：`FEEDSTOCK_CONNECTOR_WORK_ROOT` env 与工具返回宿主数据目录；不得返回 `/data`；缺失 env 的失败路径（可在 Go 单测/容器测试覆盖）。
  - 不再调用/断言旧两工具/旧 SKILL；`CONNECTOR_TEST_SCRIPTS`/e2e-installers 由 05/本 issue 对齐。
- `scripts/e2e-installers.sh`/`e2e-offline-packages.sh`：
  - 测试脚本列表（删除 skill）、包输入路径、旧二进制/计数/MCP 3 工具/instructions 断言；e2e 流程中 MCP 工具调用更新；如 05 已改部分，本 issue 确认整体通过。
- `scripts/check-deploy-static.py`（如 05 未完成）：两二进制/8·11·19 文件/两 exe/MCP 5 工具/新 instructions/无旧 PAT/CA/旧下载命令、Compose env、旧名清理；确保与实际包一致。
- 真实容器/独立包验证依赖 Docker/构建；如网络/镜像不可用，按现有 e2e 约定记录未运行项，不用假结果替代。

## 3. 文档（当前状态，历史不改）

逐文件更新以下范围（以 01/02/03/05 最终实现为准；全部命令/工具名/数量/流程一致）：

- `docs/mcp.md`：5 工具（3 访问 + guide/root）、guide/root 用法与最小包络、工作根/容器 env/多实例、initialize 文案/无自身凭据、下载走 agent CLI、loopback/PAT 说明保留；不再写“三工具/不做治理 MCP/旧下载命令”；不把 operator 的 `mcp config` PAT/CA 运维说明误删，但说明其不属于 agent 工具结果。
- `docs/connector.md`：两二进制/命令面（主 CLI 无 ingest/download；agent CLI 工作根/guide/validate/ingest/download）、agent 指南源、旧直跑/旧工具退场、包布局/安装/卸载/清理、MCP 5 工具/工作根、升级；链接 `docs/data-governance.md`/`src/internal/agentguide`（或说明源位置）。
- `docs/connector-setup.md`：安装后命令/下一步、agent CLI/工作根、MCP 工具/指南、旧直跑示例替换；身份/PAT/CA/信任流程业务内容保留。
- `docs/connector-container.md`：两二进制/容器 env `FEEDSTOCK_CONNECTOR_WORK_ROOT`、工作根/多实例、MCP guide/root、离线包文件数/镜像、卸载清理旧残留。
- `docs/deployment.md`：构建/包文件数/测试命令（删 skill 测试、加 agent CLI）、e2e/验收、旧二进制/直跑/三工具更新；安装/服务/端口/CA 内容保留。
- `docs/windows-connector-acceptance.md`：包文件数/两 exe/agent CLI/清理旧工具/MCP 新工具；人工验收清单更新；历史实机结果不篡改（标注仍需复验项）。
- `docs/demo.md`、`docs/demo-deploy.md`：演示 raw serve 数据目录=host work-root；agent CLI `--work-root`/MCP guide/root；旧 `feedstock-connector-ingest`/旧 MCP 三工具/旧下载命令更新；演示 MCP 说明保留。
- `docs/design/**`、`docs/README.md`、`docs/backlog.md`：工具数/二进制/SKILL/旧命令/当前范围/索引更新；不改历史设计事实时应加当前注记；避免与 01/04 的 ADR/current 冲突。
- `docs/data-governance.md`（04 已改，复核）：命令/工作根/校验脚本引用与 03 一致；人类规范完整；不误把业务规则改没。
- `docs/adr/**`：04 新增 0016；06 核对旧 ADR 索引/引用，必要时加 superseded 注记。
- `docs/acceptance-record.md`：保留历史；本阶段验收记录在 08 追加（不要在本 issue 先写入未完成结果）。
- `tests/connector/README.md`、`tests/deploy/README.md`：测试清单/命令/文件数/MCP 工具/SKILL 删除/agent CLI/work-root/混合测试（临时说明仅 07）；不再列已删测试。
- `spec/README.md`、`spec/versioning.md`（04 若未改）、`spec/mcp/README.md`（01 若未完整）：当前状态与工具/版本一致。
- `src/connector/README.md`（05 已改，复核）。
- 文档只描述当前状态；不写本计划/issue 编号/过程历史；提交信息/验收记录除外。

## 4. 验证

```bash
bash scripts/check-docs.sh
python3 scripts/check-deploy-static.py
bash scripts/contract-check.sh
bash scripts/e2e-installers.sh
bash scripts/e2e-offline-packages.sh
# 后端 E2E（按现有入口/环境）
bash scripts/e2e-backend.sh    # 或 e2e.sh 中对应阶段，按 docs/deployment 实际命令
```

- 若某些真实 Docker 构建/网络不可用，明确记录未运行/原因，不能以静态检查冒充实跑；07 的混合验证另行补足真实栈证据。
- 在 Comments 记录命令/结果、修改的文档/测试清单、剩余未运行项、给 07/08 的入口说明。

## 验收

- 后端/部署/静态/文档门禁通过；主/agent CLI、MCP 5 工具、工作根、容器 env、下载/预检/清理断言与实现一致；无旧二进制/旧直跑/旧 SKILL/三工具 reference（历史记录除外）。
- 文档当前状态一致、无死链、README/AGENTS 预算通过；测试 README 不生僻。
- 不篡改历史验收记录；新阶段结果留 08 追加。

## Comments

（实施后追加：门禁结果、文档清单/预算、未运行项、给 07/08 的入口与注意事项。）

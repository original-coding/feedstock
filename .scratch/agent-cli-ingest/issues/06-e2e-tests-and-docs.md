Status: done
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

- **06a 实施结果（e2e/部署测试/静态门禁/脚本）**：分支 `agent-cli/06a-e2e-deploy-tests`，提交 `0c019fb`（迁移后端/部署验证到 agent CLI 与五工具模型）、`9678642`、`eb87b3c`、`b16c53a`、`2801932`（e2e-installers 包定位/构建后路径修复与帮助断言校准）、`05f1a8d`（部署日志扫描文档）；最终 HEAD 为 ticket 记录提交（仅 `.scratch` 变更）。包/实栈验证基于 `05f1a8d89`（中心离线包/连接器包/容器离线包均 `0.2.0-05f1a8d89`）。
- **改动清单**（14 文件；`git diff --stat 7835a7d..05f1a8d`）：
  - `tests/e2e/e2e_common.py`：删除 `CONNECTOR_DOWNLOAD_BIN`/`CONNECTOR_INGEST_BIN` 与三二进制注释；新增 `CONNECTOR_AGENT_BIN`、`OLD_CONNECTOR_BINS`、`AGENT_OWN_FORBIDDEN_RE`、`prepare_work_root`/`write_work_root_pat`（`connector.json`+`secrets/pat.txt`、0600/0700，供未安装/raw serve 夹具）；保留脱敏/HTTP/断言/Compose/连接器进程辅助。
  - `tests/e2e/backend.py`：raw serve 工作根改为 `tmp/e2e/connector-data/`；`cli_ingest` 改 `feedstock-connector-agent --work-root <root> ingest --request`（alice 主工作根；admin 用独立工作根夹具，不替换运行中 serve 的 PAT）；新增 0.2 agent CLI 命令面/退出码/旧参数/无效工作根；新增 4.9 预检阻断（业务凭据（云访问密钥形态）/坏 hash/未知字段/缺文件/缺 PAT：退出 1/2、不产生 `ingest.submit` 审计、连接器 `/v1/projects/ingest` 计数不变、不建 `.ingest-tmp`、不回显匹配内容）；新增 7.14 agent CLI download 成功/失败（六字段/字节/hash/0600/`--force`/已存在/目录/错误文件/缺 PAT/无效工作根）；11.1 日志扫描加入 `agent-cli-output.log`（`--extra-log`）与 agent 输出自身凭据/类别计数扫描；12.1 产物路径更新；既有业务断言保留。
  - `tests/deploy/deploy_helpers.py`：包输入增 `src/cmd/feedstock-connector-agent`、`src/internal/agentguide`，删旧 cmd；文件集合 Linux 8 / Windows 19 / 容器 11。
  - `tests/deploy/mcp_checks.py`：`TOOL_ORDER` 5 工具；`initialize.instructions` 断言改为“feedstock 数据接入”/guide/root/agent CLI 且禁用 PAT/CA/`ca trust`/旧下载命令；新增 `expect_local_guide`/`expect_local_work_root`/`expect_local_work_root_unavailable`（guide 原始 Markdown 无 structuredContent、root 最小 `{"work_root":...}`、`mcp.work_root_unavailable`）；`MCP_DOWNLOAD_COMMAND` 改 agent CLI；`mcp config` 断言保留 PAT/CA 运维字段并更新 `download_command`/instructions。
  - `tests/deploy/run_deploy_verification.py`：预检/2.1/2.3 包文件数 8/19、两 exe、agent CLI 安装；新增 2.3b agent CLI 面；2.5 validate/ingest 改 agent CLI 并断言不建 `.ingest-tmp`；2.7 本地 guide/root（root=`<install>/data`，审计总数不变）；2.8 日志含本地工具安全元数据且不含指南/工作根；2.9 download 改 agent 并覆盖缺 PAT/错误/停止；2.10 缺 PAT 下 ingest/download 通用投影；2.11 预置旧 agent 工具/helper/skills 并断言清理；2.12 B 实例工作根 ingest；2.14 CLI/agent 入口保留/移除与旧残留断言；phase_scan 增加 agent 捕获自身凭据/路径扫描；报告与敏感扫描保留。
  - `tests/deploy/run_offline_package_verification.py`：容器包 11 文件/两二进制/Compose work-root env；布局/CLI 目录两入口/旧工具不存在；agent CLI 帮助/版本/guide/旧参数/无效工作根；MCP guide/root 最小包络（`work_root`=宿主数据目录、非 `/data`、容器 env、审计总数不变、日志不含指南/工作根）；`validate` 无工作根非阻断提示/容器工作根映射/坏 `/data` hash 阻断；`ingest` 改 agent CLI（`/data` + 宿主绝对/相对/重名、原请求不变、`.ingest-tmp` 清理）；download 改 agent CLI 并新增工作根不可用分支；升级预置旧工具/helper/skills；卸载两入口；agent 输出自身凭据扫描。
  - `scripts/e2e-installers.sh`：连接器包首次构建后刷新产物路径；要求 Linux/Windows 包均来自当前 HEAD 并按当前发布版本精确选择（修复旧包按字典序误选）；`--no-build` 同样要求两包均当前 HEAD；升级说明补旧 agent 工具/helper。
  - `scripts/check-deploy-static.py`：新增 `check_tests_and_scripts_migrated`（包输入/文件集合、MCP 5 工具/本地包络、部署/E2E/后端脚本、e2e-installers 清单、seed-demo、测试 README）。
  - `scripts/e2e-backend.sh`：注释/产物更新为 `connector-data` 工作根与 `agent-cli-output.log`；`scripts/seed-demo.py`：三二进制→两二进制文案（demo raw serve 数据目录=工作根模型不变，无旧 agent CLI 调用）。
  - 文档定向修订：`docs/connector.md`（三二进制→两二进制措辞；§7.4 覆盖归属：`--smoke` 仅 validate/ingest unchanged，ticket 取数/取数后校验归部署实栈+Go 测试）、`docs/deployment.md`（e2e-installers 分项测试显式含独立包/容器安装器；§8.2 后端 E2E 工作根/预检/下载/agent 输出扫描/产物权限；§9 日志扫描）、`docs/README.md`（措辞）；`tests/deploy/README.md` 校准 PAT/升级/容器 ingest/卸载/下载行；`tests/connector/README.md` 复核无需改。未改 `docs/acceptance-record.md`、历史 ADR/验收记录。
- **06b 记录**：§3 技术文档已由 `cf0d04f`（`docs: 更新技术文档为两二进制、五工具与工作根模型`，22 文件，`check-docs` 通过）完成并合入；06a 仅做上述定向修正，不重写广泛文档。
- **验证命令与结果**（最终代码/包提交 `05f1a8d`；ticket 提交仅 `.scratch`）：
  - `python3 -m py_compile tests/e2e/*.py tests/deploy/*.py scripts/seed-demo.py scripts/check-deploy-static.py`：通过；`bash -n scripts/{e2e-backend,e2e-installers,e2e-offline-packages,demo,demo-up,demo-down}.sh`：通过；`python3 tests/e2e/backend.py --self-test`：通过。
  - `bash scripts/check-docs.sh`：OK（80 个 Markdown / 893 条相对链接；README 91/120 行，AGENTS 100/180 行）。
  - `python3 scripts/check-deploy-static.py`：OK（含新增测试/脚本迁移断言）。
  - `bash scripts/contract-check.sh`：全部通过。
  - `bash scripts/e2e-installers.sh --center-port 9143 --connector-port 9647`：**通过（EXIT=0）**；5 个连接器分项脚本通过；中心离线包/连接器包 `0.2.0-05f1a8d89`；部署验证 **30/0**；敏感扫描 188 目标/16 秘密/5 模式 0 命中；清理无残留、9143/9647/9648 空闲、开发/演示栈保持健康。（默认 9644/9645/9646 当时被本机其他进程占用，故用非保留端口 9647；默认 9644 未被脚本改动。）
  - `bash scripts/e2e-offline-packages.sh`：**通过（EXIT=0）**；复用 `0.2.0-05f1a8d89` 中心包并构建容器离线包；容器安装/升级/卸载、work-root env、MCP 5 工具/本地指南/root、validate/ingest（含 `/data` 混合请求）、agent download、ca、敏感扫描（102 目标/15 秘密/5 模式 0 命中）、agent CLI 输出（21 段）0 命中；临时资源清理。
  - 修复的脚本/测试缺陷（非产品实现缺陷）：`scripts/e2e-installers.sh` 首次构建后未刷新包路径、连接器分项测试只重建 Linux 包后旧 Windows 包被误选、多旧包时未按当前 HEAD 版本选择；`tests/deploy/run_deploy_verification.py` 安装器帮助断言误把“清理旧 skills 残留”当技能宣传。均已在测试/脚本侧修复；未发现需要修改 `src/**` 的实现缺陷。
- **未运行项与原因**：
  - `bash scripts/e2e-backend.sh`/`--fresh` 与 `bash scripts/e2e.sh --with-gates`：**未运行**；会重置 `feedstock` 开发栈（8443/9443）数据卷并占用 9443，按任务要求留给 08 在用户确认后执行。`tests/e2e/backend.py` 已通过 py_compile、`--self-test`、Ctx/agent helper 离线冒烟与代码审查；真实栈后端 E2E 待 08 复跑。
  - `scripts/package-connector.sh --smoke`：未在本独立验证中运行（依赖开发栈 9443 连接器）；包构建与真实接入由隔离的 `e2e-installers`/`e2e-offline-packages` 覆盖，交 08 在隔离栈执行。
  - Windows 实机安装/升级/托盘/本地 MCP/`mcp config`/agent CLI/`ca` 仍为人工项；07 临时混合多实例验证按计划另行执行。
- **给 07/08 的入口与注意**：
  - 后端 E2E 工作根在 `tmp/e2e/connector-data/`（`connector.json` + `secrets/pat.txt`），`e2e-state.json.connector_config` 已指向该路径；Web E2E 按 state 读取即可；admin 的 CLI 接入使用独立工作根夹具（`tmp/e2e/workroots/pat-*`）。
  - 容器 MCP 工作根来自 `FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}`；容器 `ingest` 的 `/data` 映射与 `.ingest-tmp` 由 `e2e-offline-packages.sh` 实栈覆盖；独立包不创建 `.ingest-tmp`。
  - `e2e-installers.sh` 默认 9143/9644/9645；如端口被占用用 `--connector-port <空闲端口>`（MCP 自动 +1，第二实例另取空闲端口）；`--no-build` 现要求 Linux/Windows 连接器包均由当前 HEAD 构建。`e2e-offline-packages.sh` 默认 9153/9654/9665，自动复用当前 HEAD 已有中心包/镜像，`--rebuild` 强制重建。两者均不触碰 `feedstock`/`feedstock-demo`/baseline 栈。
  - 08 全量门禁按 `docs/deployment.md` §8；本阶段验收记录由 08 追加到 `docs/acceptance-record.md`。

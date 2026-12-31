# Agent CLI 合并与 MCP 数据接入指引

> 状态：**已实施**于集成分支 `engineering/binary-delivery`。任务 01–08 已完成并合并；最终门禁与证据见 `docs/acceptance-record.md` 第 0.1 节与 `issues/08-final-review-and-commit.md`。本文件保留范围、接口、依赖和验收口径；各任务交付记录见 `issues/` 的 `## Comments`。
> 日期：2026-12-31
> 分支：`engineering/binary-delivery`（worktree `.worktrees/engineering-binary-delivery`）
> 基线：HEAD `5ddc9c7`；`main` 保持 `7afe3cb`，不得提交到 `main`
> 阅读顺序：先读本 spec，再按 `issues/01` → `issues/08` 实施。
> 前置背景：`.scratch/binary-delivery/spec.md` 记录了上一阶段“Go 二进制交付”的基线；其中“三二进制 / 独立 SKILL 包 / MCP 只有三个工具”的决策由本 spec 取代。

## 1. 目标

在既有 Go 二进制交付的基础上，做一次范围收敛：

1. 取消独立数据治理 SKILL 包及其打包/发布；把 agent 需要的治理规则、接入指引和离线检查收敛进 **agent CLI**。
2. 把 `feedstock-connector-ingest` 与 `feedstock-connector-download` 合并成一个宿主机安装的 agent CLI：`feedstock-connector-agent`。
3. 连接器本地 MCP 增加两个只读工具：`feedstock_get_ingest_guide`（精简的 feedstock 数据接入指南）与 `feedstock_get_ingest_work_root`（当前实例的宿主数据目录），支持同设备多实例显式选择。
4. 所有 agent 可见的 MCP/agent CLI 文本不暴露它们**自身实例**的凭据、CA、配置/secrets 路径或认证参数；业务数据里的凭据/秘密仍是治理检查对象。
5. 用一次临时混合部署验证：同一宿主机上同时运行 **独立包实例** 与 **容器实例**，各实例经 MCP 获取接入指引与工作根，再用宿主机 agent CLI 完成接入，并通过 MCP 完成查询。

## 2. 已确认决策（实施不得自行更改）

### 2.1 交付与 CLI

- 连接器交付**两个 Go 二进制**：
  - `feedstock-connector`：运行时/运维/全局 CLI：`serve`、`health`、`setup`、`status`、`info`、`start`、`stop`、`restart`、`logs`、`use`、`uninstall`、`mcp config`、`ca download/trust`。**不再提供 `ingest`/`download` 子命令**。
  - `feedstock-connector-agent`：agent CLI：`guide`、`validate`、`ingest`、`download`，**仅在宿主机安装/运行**。
- 删除 `feedstock-connector-ingest`、`feedstock-connector-download` 两个二进制、主 CLI 的 `ingest`/`download` 子命令、两个工具的 `--config`/`--pat`/`--pat-file`/`--home` 直跑/实例模式；**不保留旧命令别名**（预发布，无兼容层）。
- `feedstock-connector-agent` 只接受 `--work-root <宿主数据目录>` 作为实例选择；不读取 `install.env`、当前实例指针、`FEEDSTOCK_CONNECTOR_HOME`，也没有默认实例。
  - `guide`、`validate` 不强制 `--work-root`。
  - `ingest`、`download` 必须提供 `--work-root`。
  - 工作根是**数据目录**（含 `connector.json` 与 `secrets/pat.txt`）：独立包/Windows 为 `<install>/data`，容器为宿主侧数据目录（容器内 `/data` 的宿主映射），演示 raw `serve` 为宿主配置目录。
  - CLI 内部读取 `connector.json`、PAT、CA；agent 不传、不读、不打印这些信息。容器实例下，CLI 自行把配置中的 `/data/...` 路径映射到工作根，并在接入时把宿主源文件复制到 `<work-root>/.ingest-tmp/<task>/` 后改写为 `/data/.ingest-tmp/...`；独立包/Windows 直接读取宿主路径，不复制。
- `feedstock-connector` 的 `install.env` 仍由主 CLI/安装器/实例控制/升级卸载使用，**保留**；agent CLI 不读它。
- 预发布策略：不保留旧参数、旧二进制、旧 SKILL 包兼容；升级/卸载可以清理旧的 `feedstock-connector-download`/`-ingest` 及旧 `skills` 残留，但不提供旧命令执行入口。

### 2.2 治理检查与 agent 指南

- 检查由 `feedstock-connector-agent` 的 Go 实现提供，逻辑从 `.agents/skills/feedstock-data-governance/scripts/check_ingest_request.py` 迁移，保持同等覆盖：
  - 请求顶层/`project`/`files` 字段与未知字段、`schema_version:"1"`、长度/字符/路径/标签/密级约束、`files` 非空、重复路径、`content_hash` 格式、`content_hash` 与本地源文件 SHA-256 一致性、请求文本中的业务凭据/敏感信息模式。
  - **不**调用中心做归属/最高密级预检；**不**扫描源文件全文；归属、权限、项目最高密级、已有路径密级、discoverability 等仍由连接器/中心裁决。描述符语义质量、原文样本/未脱敏个人信息判断仍由 agent 与资源所有者负责。
- `validate`：只读、离线运行上述检查；通过退出 0，校验失败退出 1，用法/读取/JSON 错误退出 2；不要求 `--work-root`。
- `ingest`：提交前**自动运行同一套检查**；发现错误直接拒绝、不提交；不提供 agent 可见的 `--skip-preflight` 跳过开关。之后按现有逻辑提交到 `{local_api_url}/v1/projects/ingest` 并输出既有 ingest result JSON。
- `download`：沿用现有下载/覆盖/哈希/原子写行为，改为 `--work-root` 取实例配置；不做 preflight。
- `guide`：输出唯一一份精简 agent 指南（见 §2.3），不要求 `--work-root`。
- 自身凭据边界：
  - agent 可见的 MCP 工具描述/结果、`initialize.instructions`、agent CLI 的 `--help`/`guide`/`validate`/`ingest`/`download` 输出及错误文本，**不得**出现当前实例的 PAT、连接器凭据、CA/私钥、`connector.json`/`secrets` 路径、`--pat`/`--pat-file`/`--config`/`--home`/`FEEDSTOCK_PAT*`、`install.env`、`ca trust` 等自身凭据/配置信息。
  - 实例/认证/配置类错误统一为通用“当前实例不可用/需要运维处理”等文案，可保留 `request_id`；业务校验错误（含业务凭据/敏感信息）保留并阻断。
  - 业务数据中的密码、访问令牌、连接器凭据、私钥、ticket 等**仍属于**治理检查对象，指南和 `validate`/`ingest` 的错误可以提示“疑似敏感信息/凭据”，但不得显示匹配内容。
  - 主 `feedstock-connector` 的 `mcp config`/`ca` 属于运维配置面，可能输出 PAT/CA；不在上述 agent 自身凭据限制内。其 `download_command` 与 MCP 相关说明仍须更新为新 agent CLI/新工具，避免把 agent 引向已删除命令。
- 指南内容（唯一一份，见 §3.4）尽可能精简、自包含，覆盖流程/硬约束/请求字段/业务凭据规则/命令/停止条件；不复制完整规范；完整人类/所有者规范仍在 `docs/data-governance.md`。

### 2.3 指南来源与分发

- **唯一 agent 指南源**：`src/internal/agentguide/guide.md`（Go `//go:embed` 到 `agentguide` 包）。`feedstock-connector-agent guide` 与 MCP `feedstock_get_ingest_guide` 返回**同一份文本**。
- 不再有独立 SKILL 包；删除 `.agents/skills/feedstock-data-governance/`、`.agents/skills/.gitkeep`、`scripts/package-skills.sh`、`tests/connector/test-skill-package.sh`；不从其他包/目录复制指南。
- `docs/data-governance.md` 保留为人类/所有者完整规范（可包含自身凭据/运维说明），更新其中的旧 SKILL/旧 CLI/旧校验脚本引用；不再保留 Python `check_ingest_request.py` 与 `.agents/skills` 资源/示例/测试，`docs/data-governance.md` 的脚本附录改为指向 agent CLI `validate` 或相应规范说明。
- `docs/mcp.md`、`docs/connector.md`、`docs/current.md`、`AGENTS.md`、`README.md`、`spec/mcp/README.md` 等按新工具数/二进制数/agent CLI 更新；新增/更新 ADR 记录本次取代三二进制/独立 SKILL/三工具模型的决定。

### 2.4 MCP

- 保留现有三个工具：`feedstock_search_projects`、`feedstock_get_project`、`feedstock_request_access`。
- 新增两个只读工具，顺序为现有三个之后：
  1. `feedstock_get_ingest_guide`：无参数；返回**精简 Markdown** 指南（`content[0].text` 即指南正文），不含工作根、不含自身凭据；工具名/描述/`initialize.instructions` 强调“feedstock 数据接入”；不调用中心。
  2. `feedstock_get_ingest_work_root`：无参数；返回 `{"work_root":"<宿主数据目录>"}`；不含版本号/schema/请求 ID 等额外字段；不调用中心；工作根不可用时返回工具错误。
- 两个新工具沿用现有 MCP 的 PAT 认证与回环/Host/Origin 等传输限制，但结果/描述不暴露任何自身凭据信息；工具为只读、无写操作、无业务数据查询。
- 新增工具的结果包络与现有三个中心工具不同（它们是本地只读工具）：
  - `feedstock_get_ingest_guide`：`content[0].text` 为指南 Markdown，无 `structuredContent`，无 `outputSchema`；`isError:false`。
  - `feedstock_get_ingest_work_root`：`content[0].text` 为紧凑 JSON `{"work_root":"..."}`，`structuredContent` 为同一对象；无 `schema_version`/`request_id` 字段；`isError:false`。
  - 错误仍按工具错误格式 `{code,message,request_id}` + `isError:true`；工作根未配置使用新错误码 `mcp.work_root_unavailable`（需同步 `spec/mcp/errors.json`、安全消息表、README 与测试）。
  - 现有三个工具继续保留 `schema_version`/`request_id`；契约测试/示例需区分中心工具与本地工具，不能把新工具强行套入旧 envelope。
- `initialize.instructions` 重写：强调“feedstock 数据接入”，说明先调用 `feedstock_get_ingest_guide`、调用 `feedstock_get_ingest_work_root` 取得工作根、再使用宿主机 `feedstock-connector-agent` 的 `guide`/`validate`/`ingest`；保留检索/访问申请说明；下载改为 agent CLI 的 `download` 子命令；**不出现** PAT/CA/“无需 CA”/`ca trust` 等自身凭据或运维指引。现有工具描述中引用旧 `feedstock-connector-download` 的地方同步改为 agent CLI。
- 工作根解析：
  - 环境变量 `FEEDSTOCK_CONNECTOR_WORK_ROOT` 存在时，返回该宿主数据目录（容器实例必须由 compose 注入）。
  - 无该环境变量且 MCP 数据目录不是容器 `/data` 时，返回该数据目录（独立包/Windows 安装的 `<install>/data`、演示宿主配置目录）。
  - 容器数据目录为 `/data` 且无 `FEEDSTOCK_CONNECTOR_WORK_ROOT` 时，**不得**返回 `/data`；返回 `mcp.work_root_unavailable` 工具错误。
- 容器注入：`docker/connector-compose.yaml` 的 `connector` 服务增加 `FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}`（`CONNECTOR_DATA_DIR` 已在 `connector.env` 中，由安装器写入）。
- 同设备多实例：每个连接器 MCP 的 guide/root 只对应自身实例；调用方通过 `--work-root` 选择 CLI 实例，不再依赖指针/默认实例。

## 3. 外部契约（规范性）

### 3.1 Agent CLI 命令面

```text
feedstock-connector-agent
  guide   [--work-root <目录>]                    # 可选；输出同一份 agent 指南（Markdown），退出 0
  validate --request <文件|->                     # 可选 --work-root；离线预检；0/1/2
  ingest --work-root <目录> --request <文件|->    # 必须 --work-root；自动预检；成功输出 ingest result JSON
  download --work-root <目录> --project-id <uuid> --file-id <uuid> --out <路径> [--force] [--json]
  --help / -h
  --version
```

- 不提供 `--config`、`--pat`、`--pat-file`、`--home`、环境变量凭据覆盖；不提供 skip-preflight；不包含运维命令。
- 成功/失败退出码沿用现有 agent 工具：0 成功；1 业务/校验/API/网络失败；2 用法/输入/实例/配置错误；下载/校验失败按现有约定。
- 主 CLI 的 `--version` 输出 `feedstock-connector <version>`；agent CLI 的 `--version` 输出 `feedstock-connector-agent <version>`；二者版本源一致（发布版本，见 issue 05）。
- 所有 agent 可见帮助/错误需满足 §2.2 自身凭据边界；实现时集中做错误投影/脱敏，避免在 agentcli 各层遗漏。

### 3.2 工作根与容器映射

- `--work-root` 必须指向一个包含可读 `connector.json` 和 `secrets/pat.txt` 的宿主数据目录。
- 配置加载：保留现有字段/HTTPS/URL/必需字段校验；若配置中的 `ca_cert_file`/`tls_cert_file`/`tls_key_file`/`storage_dir` 为 `/data` 或 `/data/...`，说明实例是容器形态：
  - 把上述路径映射到 `<work-root>/...`；
  - `ingest` 时按现有 `prepareContainerIngest` 语义把宿主普通可读源文件复制到 `<work-root>/.ingest-tmp/<task>/`，请求中改写为 `/data/.ingest-tmp/...`；任务目录 0700、文件 0600；成功后清理；不在独立包/Windows/演示 raw serve 上触发复制。
- 容器形态判定不得依赖 `install.env`；用配置中的 `/data` 路径视图判定即可；独立包/Windows 的路径保持宿主绝对路径。
- `.ingest-tmp` 的归属：agent CLI 在宿主机执行；非 root 时依赖宿主用户与容器运行用户一致；root 时按工作根目录的 owner UID/GID 调整复制文件归属（不读取 `install.env`）。需有对应单测/说明。
- 工作根缺失/不可读、配置不可用、PAT 缺失/无效、CA 不可读等均不得把 PAT/CA/config/secrets 路径或内容打印到 agent 输出；统一返回通用实例不可用错误（可带 request_id），并提示交运维/用户处理。

### 3.3 MCP 工具结果

| 工具 | 输入 | 成功结果 | 失败 |
| --- | --- | --- | --- |
| `feedstock_get_ingest_guide` | `{}` | `content[0].text` = 指南 Markdown；无 `structuredContent`；无 outputSchema；`isError:false` | 传输/认证错误；工具本身不失败 |
| `feedstock_get_ingest_work_root` | `{}` | `content[0].text` = `{"work_root":"..."}`，`structuredContent` 同对象；`isError:false` | `mcp.work_root_unavailable` 等（`isError:true`，`{code,message,request_id}`） |

- 其余三个工具契约保持不变（仅描述中下载命令/工具数引用更新）。
- `tools/list` 精确等于 `spec/mcp/tools.json`，顺序 5 个；`initialize` 精确等于 `spec/mcp/server.json`；嵌入镜像 `src/internal/connector/mcp/contract/{tools,server}.json` 与 `spec/mcp/` 同步。
- 本地工具不调用中心、不产生业务查询/审计；可测试断言 center 调用计数为 0。
- 新工具描述/结果/initialize 必须不含自身凭据/CA/配置/secrets 信息；**必须**包含“feedstock 数据接入”的明确限定。

### 3.4 Agent 指南内容边界

唯一指南（`src/internal/agentguide/guide.md`）按以下 7 块精简组织，目标 ≤ 约 100 行/8 KB（以少而完整为准，不复制完整规范）：

1. 范围：仅 feedstock 数据接入/更新；不覆盖检索、访问申请、下载（下载用 agent CLI `download`）。
2. 前置/实例：调用 `feedstock_get_ingest_work_root`（或使用已提供的工作根）；只用当前实例工作根，不切换其他账户/实例；不凭空猜测/读取实例内部信息。
3. 流程：盘点/选择文件 → 编写项目与文件描述符（名称/摘要/标签/路径）→ 密级（L1/L2）与 discoverability 计划 → 业务凭据/敏感信息/原文样本检查 → 计算 `content_hash` 并编写 `ingest-request` → `validate` → `ingest` → 确认 `status`/`project_id`/`snapshot_hash`（更新/幂等/重试要点）。
4. 硬约束：全量非空快照；项目/文件摘要与标签质量；业务凭据、私钥、未脱敏个人信息、原文样本、内部路径不得进入描述符/请求/日志/报告；L2/首次最高密级/discoverability 不能随意改；归属/权限/密级由实例与服务端裁决；不得绕过。
5. 命令：`feedstock-connector-agent --work-root <work_root> validate --request <file>`、`... ingest --request <file>`；`guide` 可再次查看；`download` 不在本指南范围。
6. 错误/停止：工作根/实例不可用 → 转告运维；校验/字段错误 → 修正后重试；`409 conflict` 等按返回处理；不盲目重试 `422`；不输出敏感内容。
7. 自身凭据边界：不出现自身 PAT/CA/配置/secrets/flag；业务凭据规则保留。

禁止在指南/MCP 工具/agent CLI 输出中出现：`secrets/pat.txt`、`connector.json`、`install.env`、`--pat`、`--pat-file`、`--config`、`--home`、`FEEDSTOCK_PAT*`、`ca trust`、`ca_cert_file`、`tls.key`、自身 PAT 读取/传递说明；允许为治理目的提及“业务数据中的密码/访问令牌/连接器凭据/私钥/ticket”等。

### 3.5 不变量 / 非目标

- 不改中心 HTTP API、数据库、检索、权限/审批/审计业务规则。
- 不改连接器本地存储布局、快照 hash、`/v1/projects/ingest` 语义、下载协议、MCP 传输认证/回环/Host/Origin 规则。
- 不新增检索/访问/治理写工具；MCP 仍不提供下载工具、不返回原文。
- 不改 `install.env` 字段/语义；不删除主 CLI 运维/CA/实例控制能力。
- 不做代码签名/自动更新；不新增 CI/workflow（当前分支不含 `.github`，无 workflow scope）。
- 不保留旧 agent 二进制/命令别名；升级/卸载清理旧残留即可。
- 不把临时混合部署测试提交为长期测试/CI 门禁。

## 4. 当前事实与改动面（实施前核对）

- 仓库当前是**三二进制**：`src/cmd/{feedstock-connector,feedstock-connector-ingest,feedstock-connector-download}`；主 CLI 在 `src/internal/connector/instance` 中委托两个工具。
- 当前 agent 逻辑在 `src/internal/agentcli`：`ingest.go`/`download.go` 各自解析参数；`config.go` 同时有实例模式（`--home`/install.env/pointer）与直跑模式（`--config`/`--pat`/`--pat-file`/env）；`instance.go` 复制了实例解析；`direct.go` 负责直跑 PAT 优先级。合并时需保留容器 `/data` 映射、`.ingest-tmp`、下载原子性/哈希/目标保护与错误退出码。
- 当前本地 MCP：`src/internal/connector/mcp/handler.go` 的 `NewHandler(cfg, dataDir, ...)` 只保留 PAT 路径，不保存 dataDir；工具结果统一走 `finishOutput`（JSON + `structuredContent` + `schema_version`/`request_id`）；`executeTool` 只支持三个中心工具；`contract.go` 用 `//go:embed contract/{tools,server}.json`；没有生成器，`spec/mcp` 与 `contract/` 手工镜像并由 `contract_test.go`/`check-deploy-static.py` 比对。
- 当前 `dataDir` 来自 `instance/serve.go` 的 `filepath.Dir(configPath)`：独立包/Windows/演示是宿主数据目录；容器内是 `/data`。`docker/connector-compose.yaml` 当前无 `environment:`；`CONNECTOR_DATA_DIR` 已在 `connector.env`，Compose 已用 `--env-file`。
- 当前 MCP 契约/测试/静态门禁硬编码：三个工具、旧下载命令、`initialize.instructions` 中的 PAT/CA/`ca trust` 文案；`spec/mcp`、`contract/`、`examples/initialize.result.json`、`docs/mcp.md`、`docs/current.md`、`tests/deploy/mcp_checks.py`、`scripts/check-deploy-static.py` 等同步修改。
- 当前单独 SKILL：`.agents/skills/feedstock-data-governance/` 10 个文件；`scripts/package-skills.sh`；`tests/connector/test-skill-package.sh`；文档/打包/测试大量引用。`check_ingest_request.py` 为 Python 3.8+ 离线检查，逻辑需迁 Go。
- 当前打包/测试硬编码：Linux 包 9 文件、容器 12 文件、Windows 20 文件、三二进制；`scripts/build-connector-binaries.sh`、`package-connector.sh`、`package-connector-container.sh`、`connector-container-package-files.txt`、`check-connector-package.py`、`check-deploy-static.py`、`install-connector.sh`、Windows 安装/卸载脚本、`tests/connector/test-*.sh`、`tests/deploy/deploy_helpers.py`、`tests/deploy/run_deploy_verification.py`、`run_offline_package_verification.py` 等都需同步。
- 当前 E2E/demo/package smoke 依赖直跑模式：`tests/e2e/backend.py` 以 `--config` + `FEEDSTOCK_PAT` 接入；`scripts/package-connector.sh --smoke` 用 `--config --pat-file`；`scripts/lib.sh`/`e2e-backend.sh`/`demo-up.sh` 检查三二进制；`scripts/e2e-installers.sh` 还运行 `test-skill-package.sh` 并断言三工具/旧 instructions。
- 当前 `install.env` 仍被主 CLI、安装器、实例控制、升级/卸载、`mcp config` 使用；agent CLI 不应读取它。
- 当前主 CLI `mcp config` 的 `download_command`/instructions 仍指向 `feedstock-connector-download` 与 CA；`setup` 的下一步提示仍用直跑 `--config`；这些属于 MCP/agent 引用，需更新。

## 5. 实施顺序与 issue 地图

| Issue | 内容 | 前置 |
| --- | --- | --- |
| [01](issues/01-guide-and-mcp-contract.md) | 唯一指南源 + MCP 契约/spec/示例（5 工具、本地工具 envelope、新 instructions） | 无 |
| [02](issues/02-mcp-ingest-tools.md) | 实现两个 MCP 工具、工作根解析、容器 env、MCP 测试 | 01 |
| [03](issues/03-agent-cli-merge.md) | 合并为 `feedstock-connector-agent`、work-root、Go 预检、命令/错误脱敏、删除旧入口 | 01 |
| [04](issues/04-remove-skill-and-docs.md) | 删除独立 SKILL/打包/测试、迁移指南、更新 docs/AGENTS/current/spec/ADR | 01, 03 |
| [05](issues/05-packaging-and-installers.md) | 两二进制构建/打包/安装器/Windows/包门禁/旧残留清理 | 03 |
| [06](issues/06-e2e-tests-and-docs.md) | 更新 e2e/deploy/backend/demo/static gates/测试与文档，跑分项门禁 | 02, 03, 04, 05 |
| [07](issues/07-temporary-mixed-validation.md) | 临时混合部署（独立包+容器、同机同中心）MCP 接入/查询验证；不长期保留 | 05, 06 |
| [08](issues/08-final-review-and-commit.md) | 代码/契约/文档复核、全量门禁、分支提交推送、验收/清理 | 07 |

实现必须按依赖推进；每个 issue 完成时在文件 Comments 记录命令/结果/遗留。打包类验证注意 `package-connector.sh` 从 git HEAD 归档构建，相关源码/路径改动需先提交到分支（或使用相应的临时提交/工作树策略）后再打包；不要用未提交工作树误判“包已最新”。

## 6. 测试策略

### 6.1 常规门禁（必须跑）

```bash
# Go（按实际包路径）
bash scripts/run.sh go test ./src/internal/agentcli/... ./src/internal/agentguide/... \
  ./src/internal/connector/mcp/... ./src/internal/connector/instance/... \
  ./src/internal/connector/setup/... ./src/cmd/feedstock-connector/... \
  ./src/cmd/feedstock-connector-agent/... -count=1
bash scripts/run.sh go test ./src/internal/... -count=1
bash scripts/contract-check.sh
python3 scripts/check-deploy-static.py
bash scripts/check-docs.sh
bash scripts/package-connector.sh --rebuild
bash scripts/package-connector-container.sh --rebuild
bash tests/connector/test-package-content.sh
bash tests/connector/test-standalone-install.sh
bash tests/connector/test-container-install.sh
bash tests/connector/test-windows-files.sh
bash tests/connector/test-center-ca-trust.sh
bash scripts/e2e-installers.sh
bash scripts/e2e-offline-packages.sh
```

最终全量门禁 `bash scripts/e2e.sh --with-gates`（会重置开发栈数据卷；在隔离/确认后运行）。不运行已删除的 `test-skill-package.sh`/`package-skills.sh`。

### 6.2 新增/变更重点测试

- **Agent CLI**：五个命令（guide/validate/ingest/download）的 help/version/退出码；`--work-root` 必填/可选规则；无 `--config/--pat/--home`；容器 `/data` 映射与 `.ingest-tmp` 复制/清理；独立包直读路径；预检覆盖全部旧 Python 规则（含业务凭据模式、hash 不一致、字段/路径/标签/密级、未知字段、空 files）；`ingest` 自动阻断不触达连接器；错误脱敏（不含自身 PAT/CA/config/secrets）；business 校验错误保留；下载行为不回归。
- **MCP**：5 工具顺序/契约；guide 返回统一 Markdown 且无自身凭据；root 返回 minimal `work_root`；独立包/Windows `dataDir` 推导；容器 env 成功/缺失错误（不返回 `/data`）；本地工具不调用中心；initialize 文案强调 feedstock 数据接入、无自身凭据/CA；旧三工具/输出不变；contract/spec 镜像同步。
- **指南/契约一致性**：MCP guide 与 CLI guide 文本逐字节/语义一致；指南包含 7 块必需内容；禁止的自身凭据模式扫描；未复制完整 docs；文档/工具描述无旧命令/三工具/三二进制残留（历史验收记录除外）。
- **打包/安装**：Linux 8 / 容器 11 / Windows 19 文件清单；两二进制可执行/版本；CLI 目录安装两个入口；卸载清理两个入口及旧 agent 残留；升级保持 data/、install.env、PAT/CA；容器 env 注入/健康检查；Windows 静态断言；`--smoke` 使用 work-root 工作根夹具（非直跑）。
- **E2E/演示**：后端/部署/演示使用新 agent CLI + work-root；MCP 新工具/新 instructions；package smoke；不再引用已删除二进制/SKILL/旧直跑参数。
- **文档**：`check-docs.sh` 通过；README/AGENTS 预算；无死链；当前状态文档与最终代码一致；历史验收记录不篡改，按需追加新记录。

### 6.3 临时混合部署验证（issue 07，非长期）

- 目的：证明同一宿主机的 **独立包实例** 与 **容器实例** 都可通过自身 MCP 得到工作根/指南，并经宿主机 agent CLI 完成接入、再经 MCP 查询。
- 形式：临时脚本/夹具放 `tmp/agent-cli-mixed/`（gitignored），**不提交、不加 CI、不加入 `tests/` 长期套件**；验证后删除/停栈。
- 布局建议（端口/项目名可调整但不得占用既有保留端口）：
  - 临时中心：独立 Compose 项目 `feedstock-mixed-center`（或经现有 deploy helpers 起隔离中心），端口如 9343；数据/卷全部临时。
  - 独立包实例：`--install-dir tmp/.../standalone --port 9744 --mcp-port 9745 --non-interactive --cli-dir tmp/.../cli-standalone`，用户 A（如 alice）。
  - 容器实例：`--install-dir tmp/.../container --project-name feedstock-mixed-container --port 9746 --mcp-port 9747 --non-interactive --cli-dir tmp/.../cli-container`，用户 B（如 bob）；宿主数据目录与独立包不同。
  - 隔离 `HOME`/`XDG_CONFIG_HOME`；可让当前指针指向独立包以验证容器实例仍用显式工作根。
- 验证步骤：
  1. 两实例 `initialize`/`tools/list`（5 工具）；调用 `feedstock_get_ingest_guide`（含“feedstock 数据接入”、无自身凭据）与 `feedstock_get_ingest_work_root`（分别等于各自宿主数据目录，互不相同；容器值不是 `/data`）。
  2. 检查容器实际环境含 `FEEDSTOCK_CONNECTOR_WORK_ROOT` 且等于其宿主数据目录；独立包无需该 env。
  3. 对每个实例：用该 MCP 返回的工作根和安装的 `feedstock-connector-agent` 执行 `validate`、`ingest` 一个合成项目（独立包与容器各一个）；断言成功 ingest result、容器 `.ingest-tmp` 行为/清理、独立包无 `.ingest-tmp`。命令中不出现凭据。
  4. 对每个实例：用该实例 MCP 调用 `feedstock_search_projects`、`feedstock_get_project` 查询刚接入的项目；断言命中/详情、归属/访问状态；确认查询走对应实例 PAT（中心可见）。
  5. 检查工具结果/agent CLI 输出/日志无自身凭据；必要时检查错误脱敏（如错误工作根/缺 env），确认不出现 `/data` 工作根。
  6. 清理：卸载/停止两实例，移除临时中心/卷/镜像/目录，确认无残留容器/进程/端口；删除临时脚本。
- 通过标准：两实例均完成“MCP 指南/工作根 → 宿主机 agent CLI 接入 → MCP 查询”，且多实例工作根/实例选择无串扰；不保留测试资产。

## 7. 验收 / 完成定义

- 交付物只有两个连接器二进制 + 既有安装内容；无 `feedstock-connector-ingest`/`download`/独立 SKILL 包/打包脚本/测试；agent CLI 名称/命令/工作根行为与 §3 一致。
- MCP 精确 5 工具；guide/root 满足 §3.3；初始化/工具描述强调 feedstock 数据接入且无自身凭据；容器工作根注入/缺失错误正确。
- 指南唯一来源，MCP/CLI 共用；内容足够 agent 完成接入且不含自身凭据；业务凭据检查保留；`docs/data-governance.md` 为完整人类规范。
- 打包/安装/卸载/升级/Windows 静态/包内容/部署 E2E 全部门禁通过；文档/契约/静态检查通过；全量 `e2e.sh --with-gates` 通过（按需在隔离栈）。
- 临时混合部署验证通过并清理；测试脚本不进入仓库。
- 分支仅 `engineering/binary-delivery` 有新提交，`main` 未动；不引入 CI/workflow/签名；提交说明与变更一致；最终向用户报告改动/验证/遗留（含 Windows 实机等人工项）。

## 8. 已知风险与实施注意

- 契约联动面大：`initialize.instructions`/工具数/下载命令/包文件数/旧二进制名同时被 Go 测试、静态检查、部署 Python、文档、安装器断言；必须成批修改并逐层跑门禁，避免只修一处。
- `package-connector.sh`/`package-connector-container.sh` 从 git HEAD 归档构建；未提交改动不会被包包含。打包前先提交或将测试所用源码与提交对齐。
- 旧直跑模式被 package smoke/backend E2E 依赖；改为 work-root 夹具（config + `secrets/pat.txt`）时，注意独立包/容器路径、PAT 文件权限与不泄漏。
- 容器无 env 时不得回退 `/data`；环境变量注入要同时覆盖安装器/升级/手动 compose 的 `connector.env` 路径。
- 升级/卸载旧二进制、旧 skills、旧 `.download-tmp` 的清理要保留/更新，避免旧主机残留；不要因“无兼容层”而跳过清理。
- MCP 工具 envelope 例外需同步 contract tests、`spec/mcp/examples`、`spec/mcp/README`、`docs/mcp.md`、`tests/deploy/mcp_checks.py` 与静态检查；现有 `finishOutput` 假设所有成功结果都是 JSON 对象，需显式本地工具路径。
- 指南/CLI 输出脱敏要覆盖配置加载错误、PAT/CA 读取错误、中心/连接器问题 `code`（如 `auth.token_invalid`/`connector.credential_invalid`）与 transport 错误；不要只在 help 层做表面清洗。
- 文档历史记录/ADR：`docs/acceptance-record.md` 保留历史；新增本阶段结果/ADR，不篡改旧证据；`AGENTS.md`/README 行数预算。
- 人工项不在本计划自动化范围：Windows 实机验收、Linux 真实 root/sudo 系统信任成功路径、真实 GitHub runner 等按既有记录处理。

Status: done
Type: task
Area: validation
Blocked by: 05, 06
Write scope: `tmp/agent-cli-mixed/**`（临时、gitignored；不得提交到仓库）、本 issue Comments；必要时修复代码时回写对应 issue 的源码范围

# 07 临时混合多实例验证：独立包 + 容器（同机同中心）

先读 spec §6.3。本 issue 是**一次性临时验证**：不新增长期测试、不提交临时脚本/夹具、不接入 CI/`tests/` 套件；验证后清理全部临时资源。验收重点是“同一宿主机上，独立包实例与容器实例各自经 MCP 获得指南/工作根 → 宿主机 agent CLI 完成接入 → 经 MCP 查询”，证明多实例选择不串扰。

## 1. 环境与约束

- 工作树：`engineering/binary-delivery`；先完成 01–06 且相关门禁通过；构建最新包/镜像（注意 `package-connector.sh` 从 HEAD 归档，先提交源码改动或使用与提交一致的构建）。
- 隔离：所有临时内容放 `tmp/agent-cli-mixed/`（gitignored）；独立 `HOME`/`XDG_CONFIG_HOME`/CLI dir；不要触碰开发栈（`feedstock`，8443/9443）与人工验收环境（`tmp/acceptance/feedstock-demo`，8543/9543）。
- 临时中心：优先启独立 Compose 项目（如 `feedstock-mixed-center`）与临时数据卷/端口（如 9343），用当前 HEAD 的中心离线包/镜像或既有 deploy helpers；不要用仓库固定测试 CA 之外的生产 CA；结束时删除容器/卷/网络/临时目录。若环境无法起独立中心，可复用已有的临时 e2e 中心，但必须确认不触碰人工验收/开发栈，并在 Comments 说明。
- 实例：
  - 独立包：临时 `install-dir`，`--non-interactive`，显式 `--port`/`--mcp-port`（如 9744/9745），`--cli-dir` 隔离；用户 A（如 alice）。
  - 容器包：独立 Compose 项目（如 `feedstock-mixed-container`，禁止 `feedstock`/`feedstock-demo`），临时 `install-dir`，显式 `--port`/`--mcp-port`（如 9746/9747），`--cli-dir` 隔离；用户 B（如 bob）；确认容器 `FEEDSTOCK_CONNECTOR_WORK_ROOT` 为宿主数据目录。
  - 两实例连接同一临时中心；数据目录、端口、CLI dir、work root 均不同；可把当前实例指针指向独立包，验证容器仍可由 MCP 工作根显式选择。
- 凭据/秘密：只使用临时测试账号/PAT/合成数据；不打印 PAT/连接器凭据/CA 私钥/原文到终端/日志/报告；临时脚本可读取文件但输出脱敏；结束后清理。测试脚本若必须保存 PAT，放临时目录 0600，不提交。

## 2. 临时验证脚本/步骤

建议用 Python 或 bash 临时脚本（`tmp/agent-cli-mixed/run.py|sh`），可复用 `tests/deploy/mcp_checks.py` 的 MCP 调用方式，但不要修改长期测试文件。至少完成：

1. **准备临时中心与两个用户**：安装/启动中心；创建 alice/bob 或使用临时初始化；为每个实例取得 PAT/登录创建连接器；记录账号与端口映射（输出脱敏）。
2. **安装并启动独立包实例**：从 `tmp/connector-package/` 最新 Linux 独立包安装到临时目录；非交互 setup 连接临时中心；启动；`feedstock-connector status --json`/health 确认；取得其宿主数据目录绝对路径。
3. **安装并启动容器实例**：从 `tmp/connector-container-package/` 最新容器离线包安装到临时目录（独立 compose project）；确认镜像/容器运行、健康检查、宿主数据目录、`connector.env` 的 `CONNECTOR_DATA_DIR`；确认 compose env 注入 `FEEDSTOCK_CONNECTOR_WORK_ROOT`。
4. **MCP 能力检查（每个实例）**：
   - `initialize`（协议版本按契约）→ `tools/list` 精确 5 个、顺序符合 spec；
   - `feedstock_get_ingest_guide`：返回指南 Markdown，含“feedstock 数据接入”/`feedstock_get_ingest_work_root`/`feedstock-connector-agent`/`validate`/`ingest`，不含自身 PAT/CA/配置/secrets/旧命令；
   - `feedstock_get_ingest_work_root`：返回 `{"work_root":"..."}`（root 工具无 schema_version/request_id 等额外字段）；独立包值=其宿主数据目录；容器值=其宿主数据目录且**不是 `/data`**；两者不同；
   - 确认本地工具未触发中心业务请求（如可观测）且未返回自身凭据。
5. **工作根 → 宿主机 agent CLI 接入（每个实例）**：
   - 用 MCP 返回的 `work_root` 与安装的 `feedstock-connector-agent`（宿主机二进制）对合成项目运行 `validate`、`ingest`（请求含 `content_hash`、L1/L2、描述符合规；不出现凭据）；断言 exit 0、ingest result 有 `status/project_id/snapshot_hash`。
   - 独立包：验证直接读取宿主源文件，不产生 `.ingest-tmp` 复制；容器：验证 `.ingest-tmp` 使用（或按实现确认任务目录已清理）、请求路径 `/data/...` 映射正确、容器内可读到源文件；两者都成功。
   - 断言命令/输出无自身 PAT/CA/config/secrets；ingest 结果/日志无原文/秘密。
6. **MCP 查询（每个实例）**：
   - 用该实例 MCP 调 `feedstock_search_projects`（按项目名/标签/查询词）与 `feedstock_get_project`；断言刚接入项目命中、摘要/文件/访问状态正确；确认查询使用对应实例 PAT（用户/连接器归属正确）。
   - 可验证跨实例：在独立包 MCP 查询也能看到中心可见项目，但在容器 MCP 查询同样可见；关键是各实例均能用自身 MCP 完成“接入+查询”。不要用错误的实例工作根/CLI 混用。
7. **失败/脱敏抽检**：
   - 用不存在/不可读工作根或（若可构造）容器缺 env 的路径调用 root/agent CLI，确认返回通用实例错误且不暴露自身凭据/`/data` 作为工作根；不要求破坏已成功实例。
   - 可选：在请求描述符中放一个合成业务凭据模式，确认 `validate`/`ingest` 阻断且不显示匹配内容；不提交真实秘密。
8. **清理**：
   - 停止/卸载两个实例（含容器/项目/卷/网络/临时 CLI/安装目录）；关闭临时中心；删除临时目录/脚本；确认无残留容器/进程/端口；确认未触碰开发栈/人工验收环境。
   - 临时脚本/夹具不提交；删除后 `git status` 不得出现临时测试文件（若需保留证据，只把脱敏结果摘要写入本 issue Comments）。

## 3. 通过标准

- 独立包与容器均完成：`MCP guide/root` → `agent CLI validate/ingest`（使用 MCP 工作根）→ `MCP search/get` 查询成功。
- 两实例工作根互不相同、独立包/容器形态正确；容器根为宿主数据目录（非 `/data`）；多实例显式 `--work-root` 无串扰；当前指针不干扰容器。
- 指南/结果/CLI 输出/日志无自身凭据；业务凭据检查行为符合预期；容器 `.ingest-tmp`/独立包直读符合设计。
- 清理完成，无长期测试资产/提交。

## 4. 失败处理

- 若发现实现缺陷：先在对应源码 issue 的范围修复并补/更新 Go 或部署测试（不要用临时脚本掩盖），重跑相关门禁后重做本验证；在 Comments 记录问题/修复/重跑结果。
- 若某一步受环境限制（如 Docker/网络/临时中心不可用）：尽量隔离/换端口；不能完成时明确记录未完成项与原因，不宣称通过。

## 验证

- 记录临时中心/实例/端口/用户（脱敏）、两步安装/启动、MCP 工具结果摘要、agent CLI 命令/退出码、MCP 查询命中、清理检查。
- 建议保留临时执行日志于 `tmp/agent-cli-mixed/`（随后删除或按脱敏摘要写入 Comments）；不提交。

## Comments

- **性质**：一次性临时混合部署验证，**未提交任何长期测试/脚本/夹具**；临时脚本、日志、夹具仅放在 `tmp/agent-cli-mixed/`（gitignored），验证后已整体删除；`tests/**`、`src/**`、CI 均未改动。分支 `agent-cli/07-temporary-mixed-validation`，验证基于当前 HEAD `a06fc11`（`a06fc11425…`），未发现需要修改源码的实现缺陷。
- **构建与包**（均从当前 HEAD 构建并核对 `RELEASE-INFO.commit == a06fc11425b83088849346636e7bf1fa7baeb768`）：
  - 中心离线包 `0.2.0-a06fc1142`（sha256 `2597f61b…`，`offline-images`）；
  - 连接器 Linux 独立包 `0.2.0-a06fc1142`（sha256 `bdcbbd75…`，8 文件）；
  - 连接器容器离线包 `0.2.0-a06fc1142`（sha256 `c42cffe0…`，11 文件，镜像 `feedstock-connector:0.2.0-a06fc1142`）。
  - 包构建产物保留在工作树 `tmp/`（gitignored，未提交），供 08 复用或重建。
- **临时环境（端口/项目/用户，已清理）**：临时中心 Compose 项目 `feedstock-mixed-center` @ `https://127.0.0.1:9343`（离线镜像、自签部署 CA、启用签发、`--no-trust-system-ca`，`CA_TRUST_STATE=skipped`）；用户 `alice`（`343b5399-…`，独立包）与 `bob`（`3b1eb936-…`，容器）。隔离 `HOME`/`XDG_*` 位于 `tmp/agent-cli-mixed/`，CLI dir 分设 `cli-standalone`/`cli-container`；未触碰 `feedstock`（8443/9443）、`feedstock-demo`（`tmp/acceptance/feedstock-demo`）、`feedstock-baseline`（8643）。
- **独立包实例**：`feedstock-mixed standalone`，install `tmp/agent-cli-mixed/standalone`，端口 9744 / MCP 9745，`--non-interactive --no-trust-system-ca --cli-dir …/cli-standalone`；`status --json` = running/online，`INSTALL_KIND=standalone`，数据目录 = 宿主 `…/standalone/data`；PAT 文件 0600；进程不依赖 `FEEDSTOCK_CONNECTOR_WORK_ROOT`；connector_id `4f3003ca-670c-45e9-84af-f2c337c562aa`。
- **容器实例**：Compose 项目 `feedstock-mixed-container`，install `tmp/agent-cli-mixed/container`，端口 9746 / MCP 9747，`--non-interactive --no-trust-system-ca --project-name feedstock-mixed-container --cli-dir …/cli-container`；`status --json` = running/online，容器 `healthy`，`INSTALL_KIND=container`，宿主数据目录 = `…/container/data`（`CONNECTOR_DATA_DIR` 一致）；容器 `host` 网络、仅挂载 `<data>:/data`；`connector.env` 的 `CONNECTOR_DATA_DIR` 与 compose 注入 `FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}` 一致，`docker inspect` 实际 env 为 `FEEDSTOCK_CONNECTOR_WORK_ROOT=<宿主数据目录>`（**不是 `/data`**）；`connector.json` 的 `ca_cert_file`/`tls_*`/`storage_dir` 为 `/data/...` 视图；connector_id `bf53cdaf-f963-48da-9e32-8e10b13435f2`。
- **MCP 能力检查（每实例）**：
  - `initialize`/`tools/list` 通过完整端点契约断言：server `feedstock_mcp` 0.2.0；工具精确 5 个且顺序为 `feedstock_search_projects` → `feedstock_get_project` → `feedstock_request_access` → `feedstock_get_ingest_guide` → `feedstock_get_ingest_work_root`；无下载工具；缺失/错误/非 Bearer PAT 均 401（`authorization_missing`/`pat_mismatch`）；Host 白名单、仅回环、Origin/方法/媒体类型/协议版本拒绝等与契约一致。
  - `feedstock_get_ingest_guide`：原始 Markdown（7340 B，无 `structuredContent`/`schema_version`/`request_id`），与 `src/internal/agentguide/guide.md` 及该实例 `feedstock-connector-agent guide` 输出逐字节一致；含“feedstock 数据接入”标题、`feedstock_get_ingest_work_root`、`feedstock-connector-agent`、`validate`、`ingest`；不含自身 PAT/连接器凭据/CA/配置/secrets/旧命令。
  - `feedstock_get_ingest_work_root`：最小 `{"work_root":"..."}`，`structuredContent` 与 `text` 相同，无 `schema_version`/`request_id`；独立包 = `…/standalone/data`，容器 = `…/container/data`（**非 `/data`**），两值不同；`/auth/me` 证实两实例 PAT 分别归属 alice/bob。
  - 本地只读工具不触达中心：guide/root 调用前后管理员 `/audit/query` 总数不变（两实例增量均为 0）。
- **工作根 → 宿主机 agent CLI validate/ingest**：
  - 独立包（合成 L1 项目“混合验证独立包项目-09e1c268”，宿主绝对路径源文件在 data 目录外）：`validate --work-root <MCP root>` exit 0（`[OK]` + hash 一致），`ingest` exit 0，结果 `status=created`、`project_id=4c1f7cb9-98eb-4f1f-a295-ffd0cc6dd3c6`、`snapshot_hash=579c09ae…`；未创建 `.ingest-tmp`（直读宿主源文件，请求与源文件字节不变）。
  - 容器（合成 L1 项目“混合验证容器项目-f0c93fc1”，**混合 `/data/fixtures/data-…md` + 宿主绝对路径 `fixtures/host-…md`**）：`validate` 不传工作根 exit 0 且对 `/data` 视图给非阻断 `[INFO]`；传容器工作根 exit 0（2 个文件 hash 均核对）；`ingest` exit 0，`status=created`、`project_id=6f69e4ed-f7ea-4c01-b5b7-0e99d29a8d01`、`snapshot_hash=8f6c0c2a…`；轮询观测到 `.ingest-tmp` 任务目录出现（任务目录 `0700`、复制文件 `0600`，最多 1 个任务目录），结束后任务目录与复制文件已清理（空根目录可保留），请求/源文件字节不变；宿主绝对路径成功提交证明容器映射与 `.ingest-tmp` 复制+改写生效。
  - 输出/日志脱敏：两实例 validate/ingest/guide 的 stdout/stderr 均不含自身 PAT/连接器凭据/CA/配置/secrets/工作根路径/原文标记，`--work-root` 未出现在错误文本；独立包与容器连接器日志、中心日志扫描均为 0 命中（自身秘密/模式/原文标记）。
- **MCP 查询（每实例）**：`feedstock_search_projects`（`q=<唯一后缀>` + `tags=[唯一标签]` + keyword）命中刚接入项目；卡片 owner 分别为 alice/bob、`connector_id` 与本实例一致、`connector_online=true`、`project_max_classification=L1`、`access_summary=direct`、`matched_files` 含全部夹具路径与 hash；`feedstock_get_project` 返回 `project_id/name/owner/connector_id/connector_online/L1`，独立包 1 个文件、容器 2 个文件，`access_status=owner`、`classification=L1`、`content_hash` 与源文件一致、file_id 非空；搜索/详情的 `request_id` 与传输头一致、`schema_version=1`。
- **失败/脱敏抽检**：
  - 无效工作根（独立包 agent CLI）：`missing`、`empty`、`unreadable`（chmod 000）→ validate/ingest 均 exit 2 且输出“当前实例不可用，请交由运维处理。”，不回显工作根路径、不含 `/data`、无自身凭据/秘密模式；`config_without_pat`（仅 config+CA、无 PAT）→ validate 离线通过 exit 0（设计如此：validate 不读 PAT），ingest exit 2 同一通用错误且无路径/凭据泄漏。
  - 合成业务凭据模式（描述符 summary 中放入合成“云访问密钥形态”探针，非真实凭据）：容器实例 validate 与 ingest 均 exit 1，仅提示“疑似包含云访问密钥形态…不显示匹配内容”；匹配内容未回显、无 `.ingest-tmp` 任务/复制文件、中心审计总数不变、项目未出现在中心检索（未提交、未触达连接器）；输出无自身凭据。
  - 当前实例指针指向独立包：容器 MCP `work_root` 仍返回容器宿主数据目录，容器 agent CLI 显式 `--work-root` validate 仍 exit 0（指针不干扰显式选择与容器 MCP）。
  - 容器缺 `FEEDSTOCK_CONNECTOR_WORK_ROOT`：停止工作容器后，用同一镜像/同一数据目录/同一用户、不注入该 env 的一次性容器（`--network host`）验证：`feedstock_get_ingest_work_root` 返回 `isError=true`、`code=mcp.work_root_unavailable`、安全消息 `The ingest work root is unavailable for this instance.`，结果不含 `/data`；`feedstock_get_ingest_guide` 仍正常；`feedstock_search_projects` 仍命中已接入项目（三中心工具可用）。随后移除一次性容器并 `feedstock-connector --home … start` 恢复工作容器：running/healthy/online，`work_root` 恢复为容器宿主数据目录。
- **清理校验**：两实例 uninstall（`--purge-data --yes`）/容器移除、临时中心 `center.sh down --volumes`；项目容器/网络/卷/项目镜像及本次 `0.2.0-a06fc1142` 基础镜像（未被占用）全部移除；`tmp/agent-cli-mixed` 已删除；9343/9744–9747 均空闲；无 `feedstock-mixed-*` 容器/网络/卷/镜像与残留连接器进程；`feedstock`、`feedstock-demo`、`feedstock-baseline` 各容器状态与验证前一致且健康（8443/8543/8643 `/health` 均 200）；`git status` 干净。
- **过程说明**：临时脚本首两次运行仅因脚本自身断言过严失败（①`config_without_pat` 的 validate 按设计离线通过、不应要求 exit 2；②成功 ingest 后允许保留空 `.ingest-tmp` 根目录，业务凭据阻断只需无任务目录/复制文件），修正临时脚本后一次完整重跑通过；非产品缺陷，未改源码/测试。Windows 实机、Linux 真实 root/sudo 系统信任等人工项不在本次范围。
- **遗留**：无 ticket 07 范围内未完成项；本次为一次性临时验证，不作为长期测试/CI 门禁提交。

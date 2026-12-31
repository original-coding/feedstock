Status: ready-for-agent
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

（实施后追加：环境/端口、MCP guide/root 结果摘要、独立包/容器接入与查询、失败/修复、清理校验；明确“临时验证、未提交长期测试”。）

# feedstock

面向 LLM 与 agent 的数据供给层：原始数据留在本域、受控访问；中心侧只用摘要描述完成集中检索；通过统一接入标准与 SDK（HTTP API、MCP、agent CLI）把治理后的数据精确、安全地交给 agent。

当前为 MVP（v1）实现：检索中心、连接器（Go 两二进制交付：`feedstock-connector` 与 `feedstock-connector-agent`；含内嵌本地 MCP 5 工具与唯一 agent 接入指南）、Web 管理台（主流程以名称展示、不要求 UUID）、自有 embedding 服务、本地验收栈，以及中心 Linux 离线镜像安装/更新包（Web 产物嵌入中心二进制、运行镜像无 Node）、连接器全局 CLI 与 Linux 容器/独立包、Windows 安装包（连接器包不含 Node、可读源码、实现文档或技能）；不再独立分发数据治理 SKILL 包。业务范围与未完成项见 [docs/current.md](docs/current.md)、[docs/acceptance-record.md](docs/acceptance-record.md)；技术迭代方向见 [docs/roadmap.md](docs/roadmap.md)。

## 核心概念

- **数据源（Source）**：原始数据的拥有者与存储域；原始字节留在数据源，权限由数据源裁决。
- **描述符（Descriptor）**：原始数据的摘要与契约，包含语义摘要、结构、定位方式、访问策略、版本与新鲜度、质量信号。
- **目录（Catalog）**：描述符的集中索引与检索面。
- **连接器（Connector）**：实现接入标准、把数据源注册进目录的适配器。
- **上下文包（Context Package）**：在授权后交给 LLM 的最终输入，含摘要、片段或引用、出处、时效与权限标记。
- **本地 MCP 表面**：由本机连接器在独立 HTTP 回环端口提供的本地 MCP（`POST /mcp`，仅 `127.0.0.1`、Host 白名单、无需 CA），提供检索、项目详情、访问申请，以及只读的接入指南与工作根 5 个工具；只做协议适配，业务裁决仍在中心；下载由宿主机 `feedstock-connector-agent --work-root <数据目录> download` 完成，不提供独立 MCP 进程或远端接入。
- **Agent CLI 与接入指南**：`feedstock-connector-agent` 提供 `guide`、`validate`、`ingest`、`download`，实例只由 `--work-root <数据目录>` 选择（无直跑模式）；唯一精简接入指南由 `feedstock-connector-agent guide` 与 MCP `feedstock_get_ingest_guide` 共用（源 `src/internal/agentguide/guide.md`），完整人类规范见 [docs/data-governance.md](docs/data-governance.md)；不再独立分发数据治理 SKILL 包，也不提供检索 SKILL。

接入标准需要回答的问题（身份与出处、语义摘要、结构、访问、时效、质量）与字段约定见 [docs/design/systems/contract.md](docs/design/systems/contract.md) 与 [spec/README.md](spec/README.md)。

## 快速开始

前置环境（Linux/WSL2、Docker Compose、Go/Node/Python 工具链）见 [docs/deployment.md](docs/deployment.md) 第 1–2 节；Node 仅用于 Web/中心构建，连接器构建与打包只需 Go 工具链。独立部署中心见 [docs/center-install.md](docs/center-install.md)，连接器配置见 [docs/connector-setup.md](docs/connector-setup.md)，MCP 接入见 [docs/mcp.md](docs/mcp.md)。

```bash
bash scripts/setup-env.sh         # 准备项目内 Go/Node/uv/Python → tmp/.toolchain，Web E2E Playwright → tmp/playwright
# 新机器缺少 Docker/curl/git 等系统依赖时可选：bash scripts/setup-env.sh --full
bash scripts/dev-up.sh           # 构建并启动开发栈 → https://localhost:8443
bash scripts/e2e.sh --with-gates # 全量自动化验收（会重置开发数据卷）
bash scripts/package-center-offline.sh  # 中心离线镜像安装/更新包 → tmp/center-package-offline/（唯一正式安装路径）
# 目标机：tar -xzf 离线包 && cd 解压目录 && bash install-center.sh
bash scripts/build-connector-binaries.sh    # 连接器 Go 两二进制 → tmp/connector-binaries/
bash scripts/package-connector.sh  # 连接器 Linux 独立包 / Windows 安装包 → tmp/connector-package/
bash scripts/package-connector-container.sh  # 连接器 Linux 容器离线包 → tmp/connector-container-package/
```

版本号：项目版本见 [VERSION](VERSION)；中心与连接器的应用版本唯一来源及发布版本格式（`<应用版本>-<短提交>`）见 [spec/versioning.md](spec/versioning.md) 第 5 节（`feedstock-connector` 与 `feedstock-connector-agent` 共用连接器版本来源）。安装包/镜像名称和安装器终端输出均使用发布版本。

连接器安装后使用全局 CLI 管理当前实例（`--home`/指针选择实例；详见 [docs/connector.md](docs/connector.md) 第 6 节）；数据接入与下载使用宿主机 agent CLI，实例只由 `--work-root` 选择（工作根由 MCP `feedstock_get_ingest_work_root` 或运维提供）：

```bash
feedstock-connector status --json
feedstock-connector start
feedstock-connector-agent guide  # 唯一 agent 接入指南（与 MCP feedstock_get_ingest_guide 同一文本）
feedstock-connector-agent --work-root <数据目录> validate --request ./ingest-request.json
feedstock-connector-agent --work-root <数据目录> ingest --request ./ingest-request.json
feedstock-connector-agent --work-root <数据目录> download --project-id <uuid> --file-id <uuid> --out ./report.md
feedstock-connector mcp config --json  # 本地 MCP 配置（含敏感 PAT；勿写入日志/仓库）
feedstock-connector ca trust           # 检查并安装部署 CA 到系统信任（已信任不提示）
feedstock-connector uninstall --yes    # 默认保留 data/；--purge-data --yes 同时删除数据
```

- 项目脚本会自动加载 `tmp/.toolchain/env.sh`；交互式直接执行 `npm`/`go`/`uv` 时用 `source scripts/env.sh`，或用 `bash scripts/run.sh <命令>`（如 `bash scripts/run.sh go version`）。
- 人工验收环境（独立部署、与开发栈隔离，默认 `tmp/acceptance/feedstock-demo`，访问 <https://localhost:8543/>；仅在明确要求时创建或更新）：`bash scripts/demo.sh deploy`，账号与管理命令见 `./demo.sh --help` 或 [docs/demo-deploy.md](docs/demo-deploy.md)。
- 完整部署、脚本、故障排查与 Windows 访问：[docs/deployment.md](docs/deployment.md)、[docs/demo.md](docs/demo.md)、[docs/windows-connector-acceptance.md](docs/windows-connector-acceptance.md)。
- 开发约定、不变量、改动流程、测试分项与 issue tracker：[AGENTS.md](AGENTS.md)。

## 仓库结构

```text
spec/          接口事实源：OpenAPI、JSON Schema、错误码、审计动作、MCP 契约（spec/mcp/）、固定向量
src/           中心（cmd/center、core、surfaces/http）、连接器（cmd/feedstock-connector、cmd/feedstock-connector-agent、internal/connector、internal/agentcli、internal/agentguide；含内嵌本地 MCP）、SDK 生成物、embedding 服务
web/           React + TypeScript + Vite 管理与发现界面
docker/        Compose、Center/Embedding/连接器镜像、连接器 CA 覆盖、固定测试 CA
scripts/       启动/停止、中心与连接器安装器、连接器两二进制构建与打包、离线包打包、部署验证、评测、文档检查
tests/         契约、中心、连接器（Go 测试；安装器/包内容/Windows 静态/本地 MCP/agent CLI）、embedding、部署安装、检索评测、后端 E2E、Web Playwright
docs/          业务规则、数据治理规范、设计与 ADR、部署安装与验收、实现说明
```

## 文档导航

| 想了解 | 入口 |
| --- | --- |
| 业务规则、权限、审计、当前边界 | [docs/current.md](docs/current.md)（唯一业务规则来源） · [docs/roadmap.md](docs/roadmap.md) · [docs/backlog.md](docs/backlog.md) |
| 接口、字段、错误码、版本与审计动作 | [spec/README.md](spec/README.md) · [spec/versioning.md](spec/versioning.md) · [spec/mcp/README.md](spec/mcp/README.md) · [docs/catalog-search.md](docs/catalog-search.md) |
| 系统设计、技术基线、ADR | [docs/design/README.md](docs/design/README.md) · [docs/adr/](docs/adr/) |
| 本地 MCP 接入与连接器实现 | [docs/mcp.md](docs/mcp.md) · [spec/mcp/README.md](spec/mcp/README.md) · [docs/connector.md](docs/connector.md) · [tests/connector/README.md](tests/connector/README.md) |
| 数据治理与 agent 接入指南 | [docs/data-governance.md](docs/data-governance.md)（人类/所有者规范）· `feedstock-connector-agent guide` / MCP `feedstock_get_ingest_guide`（精简指南） |
| 中心安装、连接器安装/全局 CLI 与 Windows 验收 | [docs/center-install.md](docs/center-install.md) · [docs/connector-setup.md](docs/connector-setup.md) · [docs/connector-container.md](docs/connector-container.md) · [docs/connector.md](docs/connector.md) · [docs/design/windows-connector-tray.md](docs/design/windows-connector-tray.md) · [docs/windows-connector-acceptance.md](docs/windows-connector-acceptance.md) |
| 语义召回设计、评测与基线 | [docs/design/semantic-recall.md](docs/design/semantic-recall.md) · [docs/semantic-recall.md](docs/semantic-recall.md) · [tests/semantic-recall/README.md](tests/semantic-recall/README.md) · [docs/embedding-eval.md](docs/embedding-eval.md) |
| 部署、演示、运维与排障 | [docs/deployment.md](docs/deployment.md) · [docs/demo-deploy.md](docs/demo-deploy.md) · [docs/demo.md](docs/demo.md) |
| 连接器 / Embedding / Web 实现 | [docs/connector.md](docs/connector.md) · [docs/embedding.md](docs/embedding.md) · [docs/web.md](docs/web.md) |
| 验收方式与验收记录 | [docs/design/acceptance.md](docs/design/acceptance.md) · [docs/acceptance-record.md](docs/acceptance-record.md) · [tests/deploy/README.md](tests/deploy/README.md) |
| Agent 全流程参与的全栈项目落地方法论（通用、可复用） | [docs/playbooks/agent-fullstack-delivery.md](docs/playbooks/agent-fullstack-delivery.md) |
| 全部文档索引 | [docs/README.md](docs/README.md) |

## 当前状态与约定

- 当前只发布 v1；**稳定版本发布前不做历史版本/旧数据兼容**，破坏性变更直接重置数据并重新接入（完整约定见 [AGENTS.md](AGENTS.md)）。
- 当前已交付：检索中心与 Web 管理台（授权、待办、审计、连接器与项目详情以人读名称展示，原始 ID 收进详情/高级筛选，主流程不要求 UUID）、连接器 Go 两二进制（`feedstock-connector` 运行时/运维/全局 CLI；`feedstock-connector-agent` 宿主机 agent CLI：`guide`/`validate`/`ingest`/`download`，实例只由 `--work-root` 选择、无直跑模式；含内嵌本地 MCP 5 工具：检索/详情/申请 + 只读接入指南/工作根；独立 HTTP 回环端口、仅同主机 loopback、Host 白名单、连接器 PAT、服务端裁决、不代理原文、不提供下载工具或治理写操作）、唯一一份精简 agent 接入指南（`feedstock-connector-agent guide` 与 MCP `feedstock_get_ingest_guide` 共用，源 `src/internal/agentguide/guide.md`）、`health` 健康探测、部署 CA 系统信任默认处理与手动 CLI（`feedstock-connector ca download`/`ca trust`；安装器/`setup` 已信任不提示、未信任默认确认是或非交互尝试安装、失败给出手工命令并继续；不修改浏览器 NSS）、embedding 服务、连接器全局 CLI 与统一实例控制入口、中心 Linux 离线镜像安装/更新包（Web 产物嵌入二进制；运行镜像无 Node；安装器随包交付，仅离线镜像正式路径）与部署 CA/连接器证书自动签发、连接器终端 `setup`、连接器 Linux 容器离线包与独立包、Windows 安装包与托盘后台应用（含安装/升级/卸载与全局 CLI；升级清理旧 agent 工具与旧 `skills` 残留（含 `<data>/skills`），卸载清理 `<install>/skills` 与旧 agent 工具残留；连接器包仅含两二进制、必要引导脚本、最小说明、配置示例与 `RELEASE-INFO`/`SHA256SUMS`，不含 Node、可读源码、实现文档或技能）；不再独立分发数据治理 SKILL 包。
- 语义检索仅覆盖中文，采用确定性词法归一化、CJK 二元 n-gram 覆盖与 BM25；默认参数保持，不默认引入 LLM 重排、查询改写或新 embedding 模型。
- 尚未完成/未验证：2026-12-30 三设备验收覆盖的是当时交付的 Windows 安装包（Node 内置运行时实现）的安装、CA 信任、接入与跨节点取数主链路；当前 Go 两二进制 Windows 包仅完成 Linux 侧包结构/静态检查，实机安装、CA 信任、接入与跨节点取数需按清单复验，复验前不宣称 Go 版 Windows 主链路已实机通过。Windows 其余人工验收项（托盘、全局 CLI PATH、指针 ACL、旧 Node 同目录升级、卸载、本地 `/mcp`、`mcp config`、`feedstock-connector-agent download`、`ca` 命令等）也仍待逐项执行；Linux 真实 root/免密 sudo 下的系统信任自动写入成功路径需在目标主机补测（自动化以 fake root/命令验证检查、确认、安装、复检与失败分支）；NAT/复杂网络未验证；真实业务语料检索验收（L5）未完成；不提供检索 CLI、治理写操作（MCP 仅提供只读接入指引与工作根）、stdio/远端 MCP、systemd/Windows Service、CRL/OCSP、项目 ZIP、HTTP Range、L3/L4、备份恢复、SSO/MFA（详见 [docs/backlog.md](docs/backlog.md)）。
- 参与开发、运行测试或使用 coding agent 时，先读 [AGENTS.md](AGENTS.md)。

# feedstock 技术设计（MVP）

> 状态：已确认 · 2026-12-17
> 业务规则：[docs/current.md](../current.md)
> 决策记录：[docs/adr/](../adr/)
> 范围：feedstock 本仓库的 MVP 系统与技术验收

本文记录系统划分、实现约束、验收方式和并行开发规则。架构取舍和明确不做的事项以 ADR 为准；本文与 ADR 冲突时，以 ADR 和 `docs/current.md` 为准。

## 1. 范围

当前版本覆盖 feedstock 本仓库的以下工作流：

- **契约**：OpenAPI、JSON Schema、快照与协议、错误码、示例、MCP 工具契约和契约测试。
- **检索中心**：账号与登录、用户组、项目/文件模型、接入处理、索引检索、授权审批、策略裁决、ticket、审计、连接器管理与部署 CA/连接器证书签发。
- **连接器**：数据源一侧的本机组件，负责项目快照、本地原文、接入 CLI、终端 `setup`、状态上报、ticket 核销、受控取数、内嵌本地 MCP 表面（独立 HTTP 回环端口 `POST /mcp`）与宿主机 agent CLI `feedstock-connector-agent`（`guide`/`validate`/`ingest`/`download`），以及安装后的实例控制入口与全局 CLI `feedstock-connector`（安装/升级/启停/状态/卸载）；Linux 以容器或独立包后台运行，Windows 以托盘应用后台运行，设计见 [windows-connector-tray.md](windows-connector-tray.md) 与 [connector.md](../connector.md)。
- **Embedding**：feedstock 自有的语义向量推理服务。
- **Web**：数据发现、数据管理、审批、账户管理和审计查询界面。
- **MCP 与 Agent 接入资产**：连接器内嵌本地 MCP（独立 HTTP 回环端口 `POST /mcp`、仅 loopback、Host 白名单、连接器 PAT、无需 CA，提供检索/项目详情/访问申请 3 个中心工具 + 只读接入指南/工作根 2 个本地工具；下载由宿主机 `feedstock-connector-agent --work-root <数据目录> download` 完成）与唯一一份精简 agent 接入指南（`feedstock-connector-agent guide` 与 MCP `feedstock_get_ingest_guide` 共用，源 `src/internal/agentguide/guide.md`；完整人类规范见 [data-governance.md](../data-governance.md)；不独立分发 SKILL 包）。
- **平台与部署**：Docker Compose、本地验证脚本、端到端测试环境、中心 Linux 离线镜像安装/更新包（安装器随包交付；Web 产物嵌入二进制、运行镜像无 Node）、连接器 Go 两二进制与 Linux 容器/独立包及 Windows 安装包、部署说明。

整体解决方案中的数据质量评估、流程编排、模型网关、Agent 资产管理和其他业务系统接入不在本轮范围。

当前版本包含连接器内嵌本地 MCP（5 工具：检索/详情/申请 + 只读接入指南/工作根）、宿主机 agent CLI `feedstock-connector-agent`（`guide`/`validate`/`ingest`/`download`，仅 `--work-root` 选择实例）与唯一 agent 接入指南、中心 Linux 离线镜像安装/更新包（Web 嵌入中心二进制；运行镜像无 Node）、部署 CA 与连接器证书签发、连接器终端 `setup`、连接器 Go 两二进制与 Linux 容器/独立包及 Windows 安装包（含全局 CLI、实例控制入口与卸载、升级清理旧 `skills`（含 `<data>/skills`）、卸载清理 `<install>/skills` 与旧 agent 工具残留）、Windows 连接器托盘后台应用；不含独立 SKILL 包、检索 CLI、治理写操作（MCP 仅提供只读接入指引与工作根）、systemd/Windows Service、备份恢复、登录失败锁定、CRL/OCSP、L3/L4 与 L5 真实语料验收。具体边界见 [ADR-0007](../adr/0007-mvp-deployment-and-verification-scope.md)、[ADR-0016](../adr/0016-agent-cli-and-mcp-ingest-guide.md)（取代 [ADR-0013](../adr/0013-connector-hosted-local-mcp.md)、[ADR-0014](../adr/0014-agent-cli-boundary.md)、[ADR-0015](../adr/0015-connector-binary-delivery.md) 的相关决策）、[ADR-0011](../adr/0011-deployment-ca-and-connector-enrollment.md) 与 [docs/current.md](../current.md)。

## 2. 系统划分与依赖

| 工作流 | 交付物 | 主要负责 | 不负责 | 目录 |
| --- | --- | --- | --- | --- |
| 契约 | `spec/`、生成客户端、契约测试、`spec/mcp/` | 唯一事实源、协议一致性、固定测试向量 | 业务逻辑、存储实现 | `spec/`、`src/sdk/`、`tests/contract/`、`src/internal/connector/mcp/`（MCP 契约测试） |
| 检索中心 | 中心服务、PostgreSQL schema、HTTP API、部署 CA 签发 | 控制面：身份、授权、目录、检索、ticket、审计、证书签发 | 保存原文、直连外部业务系统、运行 MCP 协议 | `src/core/`、`src/surfaces/http/` |
| 连接器 | Linux 容器/独立安装包、Windows 安装包、托盘应用、本机存储、终端 `setup`、内嵌本地 MCP、agent CLI 接入/下载、全局 CLI 与实例控制入口 | 数据面：快照、原文、取数、状态上报、接入 CLI、终端配置与证书申请、本地 MCP 协议适配、agent CLI 预检/接入/下载落盘与校验、安装/升级/启停/卸载 | 全局授权裁决、搜索 | `src/cmd/feedstock-connector`、`src/cmd/feedstock-connector-agent`、`src/internal/connector/`、`src/internal/agentcli/`、`src/internal/agentguide/`、`src/connector/`（打包资产）、`scripts/install-connector*.sh`、`scripts/package-connector*.sh` |
| MCP 与 Agent 接入资产 | 连接器内嵌本地 MCP（`/mcp`，5 工具）、宿主机 agent CLI `feedstock-connector-agent`、唯一 agent 接入指南（`src/internal/agentguide/guide.md`） | 协议适配、参数映射、离线预检、接入/下载落盘与校验、工作流指引 | 业务裁决、直连数据库、保存原文、治理写操作 | `src/internal/connector/mcp/`、`src/internal/agentcli/`、`src/internal/agentguide/` |
| Embedding | Python 推理服务 | 文本向量、模型版本和内部 HTTP 接口 | 业务索引、授权和检索裁决 | `src/embedding/` |
| Web | 浏览器管理台 | 交互与展示、调用中心 API | 业务裁决、原文持久化 | `web/` |
| 平台 | Compose、中心离线镜像包与安装器、连接器 Go 二进制打包与安装器、全局 CLI、测试脚本、E2E | 可重复部署、安装与本地验收 | 产品业务能力 | `docker/`、`scripts/`、`tests/e2e/`、`tests/deploy/`、`tests/connector/` |

```mermaid
flowchart LR
  W["Web 管理台"] -->|"HTTPS / OAuth2 + JWT"| C["检索中心"]
  A["Web / API 调用方"] -->|"HTTPS / PAT 或 JWT"| C
  L["本地 agent / feedstock-connector-agent"] -->|"HTTPS / PAT"| C
  L -->|"HTTP / PAT（loopback /mcp）"| K
  K["连接器（内嵌本地 MCP 与取数）"] -->|"HTTPS / 连接器凭据 + 用户 PAT"| C
  C -->|"元数据、索引、ticket、审计"| DB[("PostgreSQL + pgvector")]
  C -->|"内部 HTTP"| E["Embedding 服务"]
  A -->|"HTTPS / 一次性 ticket"| K
  L -->|"HTTPS / 一次性 ticket（agent CLI download）"| K
  K -->|"本地快照与原文"| S[("数据源本机存储")]
```

中心、连接器、Web 与本地 agent 之间的执行边界：中心不保存原文；连接器只读取数据源本机文件；取数由调用方（Web、API 或宿主机 `feedstock-connector-agent --work-root <数据目录> download`）凭中心签发的 ticket 直连连接器完成；连接器在开始取数前向中心核销 ticket。本地 MCP 由连接器内嵌提供（独立 HTTP 回环端口 `POST /mcp`，仅 loopback、Host 白名单、连接器 PAT、无需 CA），只做协议适配、参数映射与中心调用，不复制业务裁决；下载不由 MCP 提供。两个本地只读工具（接入指南/工作根）不调用中心；接入由宿主机 agent CLI 预检后提交。

## 3. 已确认基线

| 主题 | 已确认 | 记录 |
| --- | --- | --- |
| 运行时 | 中心 Go/Linux 容器离线镜像；连接器 Go 两二进制（`feedstock-connector`、`feedstock-connector-agent`），Linux/Windows 自包含安装包，无 Node 运行时与可读 JS 源码 | [ADR-0001](../adr/0001-runtime-and-connector-delivery.md)（中心部分）、[ADR-0016](../adr/0016-agent-cli-and-mcp-ingest-guide.md)（连接器两二进制与 agent CLI，取代 [ADR-0015](../adr/0015-connector-binary-delivery.md) 的三二进制部分） |
| 中心存储与检索 | PostgreSQL + pgvector，同库完成元数据、全文、向量、授权和审计；质量不达标再评估独立搜索服务 | [ADR-0002](../adr/0002-postgres-and-vector-search.md) |
| 身份与 Web | 中心内嵌 OAuth2/OIDC；Web 为 React + TypeScript + Vite SPA；access 只放内存，refresh 放 HttpOnly cookie | [ADR-0003](../adr/0003-embedded-auth-and-web-session.md) |
| 连接器 | HTTPS 服务端口 + 独立本地 MCP HTTP 回环端口、部署 CA/组织 CA、本地磁盘、内容寻址 blob + 不可变清单、本机接入 CLI 与终端 `setup` | [ADR-0004](../adr/0004-connector-architecture.md) |
| 取数审计 | 连接器不回传下载结果；中心只审计 ticket 操作；连接器凭据只做状态、接入、ticket 核销 | [ADR-0005](../adr/0005-fetch-audit-and-connector-credentials.md) |
| 契约与描述符 | OpenAPI 3.1 + JSON Schema；v1 和 schema_version 预留；MVP 只需定位与取数 | [ADR-0006](../adr/0006-contract-and-descriptor-scope.md) |
| 部署与验证 | 只用 Docker Compose；本地脚本验收；开发期 Linux 自动化，Windows 连接器实机待人工；不做备份/锁定 | [ADR-0007](../adr/0007-mvp-deployment-and-verification-scope.md) |
| Embedding | feedstock 自有 Python 服务，同 Compose 独立容器；模型先对比再定 | [ADR-0008](../adr/0008-feedstock-own-embedding-service.md) |
| 语义召回 | 描述符即 chunk：摘要向量 + 元数据向量（项目名称+标签、文件路径）+ 名称/标签/路径词法；8 通道加权 RRF（身份元数据权重 > 摘要语义，通用摘要关键词 0.5）；`top_k`/`candidate_k`/`rrf_k`/floors/组权重可按请求覆盖；仅中文语义；按字段重嵌入；当前版本无历史兼容/无回填工具，换模型或向量方案时重置数据卷并重新接入 | [ADR-0009](../adr/0009-descriptor-multivector-rrf-recall.md)、[语义召回设计](semantic-recall.md) |
| 混合检索质量 | 确定性中文词法归一化与多 token 覆盖；摘要关键词字段隔离 + CJK 二元 n-gram 覆盖 + BM25（`k1=1.2`、`b=0`）；默认参数保持；三集冻结门禁；Ecom 公开集仅既有离线脚本校准复跑（不经过中心新词法，新代码未在 Ecom live 重测） | [ADR-0012](../adr/0012-hybrid-retrieval-quality.md)、[召回评测](../semantic-recall.md) |
| 本地 MCP | 连接器内嵌、独立 HTTP 回环端口 `POST /mcp`、仅 loopback、Host 白名单、连接器 PAT、无 TLS/CA、无状态 Streamable HTTP；5 工具（检索/详情/申请 + 只读接入指南/工作根）；本地工具不调用中心、最小包络（无 `schema_version`/`request_id`）；工作根由 `FEEDSTOCK_CONNECTOR_WORK_ROOT` 或非容器数据目录解析，容器缺 env 返回 `mcp.work_root_unavailable` 而非 `/data`；下载由宿主机 `feedstock-connector-agent` 完成；中心不代理原文；不提供治理写操作 | [ADR-0016](../adr/0016-agent-cli-and-mcp-ingest-guide.md)（取代 [ADR-0013](../adr/0013-connector-hosted-local-mcp.md) 的相关决策）、[MCP 接入指南](../mcp.md) |
| Agent CLI 边界 | 单一宿主机 `feedstock-connector-agent`（`guide`/`validate`/`ingest`/`download`）；仅 `--work-root <数据目录>` 选择实例（不读 `install.env`/指针/环境变量，无默认实例、无直跑模式）；`guide`/`validate` 可选工作根、`ingest`/`download` 必填；`validate` 离线预检，`ingest` 自动预检；容器 ingest 写 `<work-root>/.ingest-tmp` 并改写请求；无运维命令、无 Docker/Node 依赖；主 CLI 不再提供 `ingest`/`download`；唯一指南由 CLI 与 MCP 共用 | [ADR-0016](../adr/0016-agent-cli-and-mcp-ingest-guide.md)（取代 [ADR-0014](../adr/0014-agent-cli-boundary.md) 的相关决策） |
| 部署 CA 与证书签发 | 自签部署 CA 或组织 CA；中心受认证签发连接器短期 TLS 证书；公开 `GET /api/v1/ca` 与指纹核对；SAN 受限策略；无 CRL/OCSP | [ADR-0011](../adr/0011-deployment-ca-and-connector-enrollment.md)、[中心安装](../center-install.md) |
| 中心二进制交付 | 中心 Web 产物嵌入 Go 二进制；运行镜像为 `debian:bookworm-slim` + `ca-certificates`（无 Node、无外置 `web/dist`）；删除源码包，正式安装仅离线镜像包 | [中心安装](../center-install.md)、[部署手册](../deployment.md) |
| 连接器二进制交付 | 连接器改用 Go 两二进制交付（`feedstock-connector`、`feedstock-connector-agent`），包只含两二进制、必要引导脚本、最小说明、配置示例与 `RELEASE-INFO`/`SHA256SUMS`；无 Node 运行时/可读 JS 源码/实现文档/旧 helper；旧 Node 实现不保留双运行/双打包/回退路径；同目录升级保留 `data/`；不独立分发 SKILL 包；升级清理旧 agent 工具与旧 `skills` 残留（含 `<data>/skills`），卸载清理 `<install>/skills` 与旧 agent 工具残留 | [ADR-0016](../adr/0016-agent-cli-and-mcp-ingest-guide.md)、[ADR-0015](../adr/0015-connector-binary-delivery.md)（Go 交付基础） |

## 4. 尚未定稿的技术事项

以下事项不阻塞当前契约与实现，但会影响后续发布或验收结论：

- 连接器包的发布细节：连接器已改用 Go 两二进制交付（[ADR-0016](../adr/0016-agent-cli-and-mcp-ingest-guide.md)，取代 [ADR-0015](../adr/0015-connector-binary-delivery.md) 的三二进制部分）；Linux 容器/独立包与 Windows 安装包的安装/升级/卸载与结构检查按当前实现验证；Windows 实机验收（安装/全局 CLI PATH/指针 ACL/托盘/卸载自删除）、代码签名与服务化仍需完成。
- 中文关键词路线：已采用确定性词法归一化、名称/标签/路径多 token 覆盖与摘要关键词 CJK 二元 n-gram + BM25，不做词典/统计中文分词（[ADR-0012](../adr/0012-hybrid-retrieval-quality.md)）；真实业务语料到位后再评估分词、下推或查询改写。
- Embedding 模型：已选定 `BAAI/bge-small-zh-v1.5`（[ADR-0008](../adr/0008-feedstock-own-embedding-service.md)、[embedding-eval.md](../embedding-eval.md)）；模型版本随索引记录，更换模型/版本后需重置数据卷并重新接入（当前版本不保留旧数据兼容，见 [deployment.md](../deployment.md) 第 6.4 节与 [ADR-0009](../adr/0009-descriptor-multivector-rrf-recall.md)）。
- 契约默认值：内容 hash 算法、规范化 JSON 细节、错误响应模型、ticket 令牌形态、审计事件字段、证书签发与 SAN 策略已在 `spec` 与实现中确认。
- 真实业务语料：已用公开集 EcomRetrieval 与演示/挑战/留出集校准默认权重/k/floors；真实业务语料（L5）仍需由使用方按接入标准组织并重新标定，在此之前不能宣称领域检索验收通过。
- 部署与信任：自签部署 CA 与连接器证书自动签发已在 Linux 自动化验证；跨设备真实多机主链路与 TLS 数据链路已由 2026-12-30 三设备验收验证（当时为 Node 内置运行时包；Go 两二进制 Windows 包待实机复验）；系统信任自动写入成功路径需 root/免密 sudo 环境，CRL/OCSP、反向代理/TLS 终止、NAT/复杂网络与组织 CA 轮换策略仍待验证或另行设计。

## 5. 工作流与并行推进

开发与验证统一在当前仓库工作区完成；分支与提交历史由 git 管理，不在文档中保留过程记录。

## 6. 文档索引

- [系统技术选项与验收](systems/README.md)
  - [契约](systems/contract.md)
  - [检索中心](systems/center.md)
  - [连接器](systems/connector.md)
  - [Embedding](systems/embedding.md)
  - [Web](systems/web.md)
  - [平台](systems/platform.md)
- [语义召回设计](semantic-recall.md)：描述符多向量、8 通道加权 RRF、中文词法与 BM25、查询参数、重嵌入与数据生命周期、评测与限制。
- [功能验收方式](acceptance.md)
- [架构决策记录](../adr/)：MVP 基线 0001–0009；MCP 表面 [0010](../adr/0010-mcp-surface.md)（已由 [0013](../adr/0013-connector-hosted-local-mcp.md) 取代）、部署 CA 与连接器证书签发 [0011](../adr/0011-deployment-ca-and-connector-enrollment.md)、混合检索质量 [0012](../adr/0012-hybrid-retrieval-quality.md)、连接器内嵌本地 MCP [0013](../adr/0013-connector-hosted-local-mcp.md)、agent CLI 边界 [0014](../adr/0014-agent-cli-boundary.md)、连接器 Go 二进制交付 [0015](../adr/0015-connector-binary-delivery.md)、agent CLI 合并与 MCP 数据接入指南 [0016](../adr/0016-agent-cli-and-mcp-ingest-guide.md)（当前决策，部分取代 0013/0014/0015）。
- [MCP 接入指南](../mcp.md) · [数据治理规范](../data-governance.md) · [中心 Linux 安装](../center-install.md) · [连接器终端配置](../connector-setup.md) · [Windows 连接器人工验收清单](../windows-connector-acceptance.md)
- [验收记录](../acceptance-record.md)、[部署与验收手册](../deployment.md)、[文档总索引](../README.md)

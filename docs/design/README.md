# feedstock 技术设计（MVP）

> 状态：草案，等待项目负责人评审
> 基线：[docs/current.md](../current.md)、[docs/roadmap.md](../roadmap.md)、[docs/architecture/README.md](../architecture/README.md)
> 日期：2026-12-15

本文定义 feedstock MVP 的系统划分、技术选项、功能验收方式和并行开发方式。业务规则仍以 [docs/current.md](../current.md) 为唯一事实源；本文不改变当前版本范围。建议基线在确认后转成 `docs/adr/` 中的 ADR，再成为实现约束。

## 1. 范围

本文的“各系统”指 feedstock 本仓库内需要独立交付和并行推进的工作流：

- **契约**：接入标准、HTTP API、快照与票据协议、错误码、版本策略、示例和契约测试。
- **检索中心**：账号与登录、用户组、项目/文件模型、快照接入处理、描述符索引、检索、授权审批、策略裁决、ticket、审计和连接器管理。
- **连接器**：运行在数据源一侧的本机组件，负责项目快照、本地原文存储、状态上报、ticket 核销和受控取数。
- **Web**：数据发现、数据管理、授权审批、用户/组/连接器管理和审计查询界面。
- **平台**：部署、CI、端到端测试环境和验收脚手架。

整体解决方案中的其他软件系统（数据质量评估、流程编排执行引擎、模型网关、Agent 资产管理应用体系、各业务系统接入资产）不在本仓库本轮设计范围；需要时另立设计。

MVP 边界以 `docs/current.md` 为准。`docs/backlog.md` 中的 SSO/MFA、L3/L4、字段级脱敏、连接器 IP 白名单、ZIP/Range、数据检索 CLI/MCP/SKILL 等不进入本轮。若这些能力进入范围，应先改业务规则，再进入契约和实现。

## 2. 系统划分与依赖

| 工作流 | 交付物 | 主要负责 | 不负责 | 建议目录 |
| --- | --- | --- | --- | --- |
| 契约 | `spec/`、生成客户端、契约测试 | 唯一事实源、协议兼容、固定测试向量 | 业务逻辑、存储模型实现 | `spec/`、`src/sdk/`、`tests/contract/` |
| 检索中心 | 中心服务、PostgreSQL schema、HTTP API | 控制面：身份、授权、目录、检索、ticket、审计 | 保存原文、直连外部业务系统 | `src/core/`、`src/surfaces/http/` |
| 连接器 | 本机单二进制/服务、本地存储 | 数据面：快照、原文、取数、状态上报 | 全局授权裁决、跨项目搜索 | `src/connector/` |
| Web | 浏览器管理界面 | 交互与展示、调用中心 API | 业务裁决、原文持久化 | `web/` |
| 平台 | Compose、CI、E2E 脚手架 | 可重复部署、测试环境、验收执行 | 产品业务能力 | `docker/`、`.github/`、`tests/e2e/` |

中心内部的身份/授权、资源/接入、检索、ticket 和审计模块放在同一个部署单元和同一个 worktree 中实现。MCP/CLI 表面进入范围前，不为它们单独拆服务或 worktree。

```mermaid
flowchart LR
  W["Web 管理台"] -->|"HTTPS / OAuth2 + JWT"| C["检索中心"]
  A["用户 CLI / Agent 调用方"] -->|"HTTPS / PAT"| C
  K["连接器"] -->|"HTTPS / 连接器凭据 + 用户 PAT"| C
  C -->|"仅元数据、索引、ticket、审计"| DB[("PostgreSQL + pgvector")]
  C -->|"embedding 请求"| E["Embedding 服务"]
  A -->|"HTTPS / 一次性 ticket"| K
  K -->|"本地快照与原文"| S[("数据源本机存储")]
  C -.->|"不保存原文"| S
```

## 3. 建议基线

以下为当前建议，不是已批准决策。选项与取舍见各系统文档。

| 编号 | 决策点 | 建议基线 | 主要备选 | 详见 |
| --- | --- | --- | --- | --- |
| D1 | 中心与连接器语言/运行时 | Go：中心服务与连接器共用一套后端语言 | TypeScript 全栈、Python、Java | [systems/center.md](systems/center.md)、[systems/connector.md](systems/connector.md) |
| D2 | 中心持久化与检索 | PostgreSQL + pgvector，关键词/语义混合检索 | 独立搜索服务 + 向量库 | [systems/center.md](systems/center.md) |
| D3 | 身份与鉴权实现 | 中心内嵌 OAuth2/OIDC（PKCE）+ JWT + PAT，使用成熟协议库 | 独立 IdP（如 Keycloak） | [systems/center.md](systems/center.md) |
| D4 | 连接器交付形态 | 原生单二进制，内容寻址原文 + 不可变清单 | 容器优先、路径快照副本 | [systems/connector.md](systems/connector.md) |
| D5 | Web 技术栈 | React + TypeScript + Vite + Ant Design，静态资源与中心同源 | Next.js、Vue | [systems/web.md](systems/web.md) |
| D6 | 契约形式 | OpenAPI 3.1 + JSON Schema 2020-12，代码由契约生成 | GraphQL、gRPC/Protobuf | [systems/contract.md](systems/contract.md) |
| D7 | 部署与验收 | 中心用 Compose，连接器原生服务；CI + Playwright/E2E | Kubernetes、仅手工部署 | [systems/platform.md](systems/platform.md)、[acceptance.md](acceptance.md) |

## 4. 需确认的高影响事项

这些事项会影响 ADR、契约或实现范围，建议先确认：

1. **开发栈**：是否采用 D1/D3/D5 的建议基线，还是公司已有标准技术栈或身份服务。
2. **检索质量门槛**：是否接受“先用 PostgreSQL + pgvector，中文分词以固定评测集验证；不达标再引入独立搜索服务”的路线。
3. **连接器取数 TLS 与浏览器下载**：MVP 是否要求用户在 Web 中直接下载原文；若要求，连接器证书必须被浏览器信任，且涉及跨域/CORS 设计。详见 [systems/connector.md](systems/connector.md) 和 [systems/web.md](systems/web.md)。
4. **MCP 范围冲突**：`docs/backlog.md` 将数据检索 CLI/MCP/SKILL 列为候选，而 `AGENTS.md` 的完成标准包含“一次 MCP 端到端检索”。需要明确 MVP 是否包含最小 MCP 表面，或调整本轮验收口径。详见 [acceptance.md](acceptance.md)。
5. **描述符字段缺口**：`docs/current.md` 的接入请求字段尚不能填满 `README.md` 要求的描述符六类内容；需要在契约 v1 中决定哪些字段为必需、哪些作为可选，或先改业务规则。详见 [systems/contract.md](systems/contract.md)。
6. **规则细节缺口**：登录失败锁定阈值与时长、连接器“数据管理端口”与“一个对外监听端口”的关系、管理员对他人连接器的管理范围等，当前业务规则未给出精确口径。详见 [acceptance.md](acceptance.md) 的“待确认的验收缺口”。

其余低影响实现细节可以按建议推进，在契约或 ADR 中固定。

## 5. 并行推进方式

已按系统创建独立 worktree（本地路径 `.worktrees/<系统>`），具体分支、写入范围和集成规则见 [worktrees.md](worktrees.md)。

基本顺序：

1. 确认本设计与高影响决策。
2. `spec` 工作流先落契约 v1、固定测试向量和生成客户端。
3. `center`、`connector`、`web` 基于契约 v1 并行实现；`platform` 同步建立 CI、Compose 和 E2E 脚手架。
4. 每次集成都跑契约测试、系统测试和端到端主链路；越权请求必须被拒绝并留下审计。

## 6. 文档索引

- [系统技术选项与各自验收](systems/README.md)
  - [契约](systems/contract.md)
  - [检索中心](systems/center.md)
  - [连接器](systems/connector.md)
  - [Web](systems/web.md)
  - [平台](systems/platform.md)
- [功能验收方式](acceptance.md)
- [Worktree 与分支推进规则](worktrees.md)

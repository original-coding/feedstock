# feedstock 技术设计（MVP）

> 状态：已确认 · 2026-12-15（2026-12-16 增补 T22 语义召回基线）
> 业务规则：[docs/current.md](../current.md)
> 决策记录：[docs/adr/](../adr/)
> 范围：feedstock 本仓库的 MVP 系统与技术验收

本文记录系统划分、实现约束、验收方式和并行开发规则。架构取舍和明确不做的事项以 ADR 为准；本文与 ADR 冲突时，以 ADR 和 `docs/current.md` 为准。

## 1. 范围

本轮只覆盖 feedstock 本仓库的六个工作流：

- **契约**：OpenAPI、JSON Schema、快照与协议、错误码、示例和契约测试。
- **检索中心**：账号与登录、用户组、项目/文件模型、接入处理、索引检索、授权审批、策略裁决、ticket、审计和连接器管理。
- **连接器**：数据源一侧的本机组件，负责项目快照、本地原文、接入 CLI、状态上报、ticket 核销和受控取数。
- **Embedding**：feedstock 自有的语义向量推理服务。
- **Web**：数据发现、数据管理、审批、账户管理和审计查询界面。
- **平台**：Docker Compose、本地验证脚本、端到端测试环境和部署说明。

整体解决方案中的数据质量评估、流程编排、模型网关、Agent 资产管理和其他业务系统接入不在本轮范围。

MVP 不含 MCP、检索 CLI、检索 SKILL、备份恢复和登录失败锁定；连接器包内的本机接入 CLI 不属于检索 CLI。具体边界见 [ADR-0007](../adr/0007-mvp-deployment-and-verification-scope.md)。

## 2. 系统划分与依赖

| 工作流 | 交付物 | 主要负责 | 不负责 | 目录 |
| --- | --- | --- | --- | --- |
| 契约 | `spec/`、生成客户端、契约测试 | 唯一事实源、协议一致性、固定测试向量 | 业务逻辑、存储实现 | `spec/`、`src/sdk/`、`tests/contract/` |
| 检索中心 | 中心服务、PostgreSQL schema、HTTP API | 控制面：身份、授权、目录、检索、ticket、审计 | 保存原文、直连外部业务系统 | `src/core/`、`src/surfaces/http/` |
| 连接器 | 三平台自包含安装包、本机存储 | 数据面：快照、原文、取数、状态上报、接入 CLI | 全局授权裁决、搜索 | `src/connector/` |
| Embedding | Python 推理服务 | 文本向量、模型版本和内部 HTTP 接口 | 业务索引、授权和检索裁决 | `src/embedding/` |
| Web | 浏览器管理台 | 交互与展示、调用中心 API | 业务裁决、原文持久化 | `web/` |
| 平台 | Compose、测试脚本、E2E | 可重复部署与本地验收 | 产品业务能力 | `docker/`、`scripts/`、`tests/e2e/` |

```mermaid
flowchart LR
  W["Web 管理台"] -->|"HTTPS / OAuth2 + JWT"| C["检索中心"]
  A["Web / API 调用方"] -->|"HTTPS / PAT 或 JWT"| C
  K["连接器"] -->|"HTTPS / 连接器凭据 + 用户 PAT"| C
  C -->|"元数据、索引、ticket、审计"| DB[("PostgreSQL + pgvector")]
  C -->|"内部 HTTP"| E["Embedding 服务"]
  A -->|"HTTPS / 一次性 ticket"| K
  K -->|"本地快照与原文"| S[("数据源本机存储")]
```

中心、连接器和 Web 之间的执行边界：中心不保存原文；连接器只读取数据源本机文件；取数由调用方凭中心签发的 ticket 直连连接器完成；连接器在开始取数前向中心核销 ticket。

## 3. 已确认基线

| 主题 | 已确认 | 记录 |
| --- | --- | --- |
| 运行时 | 中心 Go/Linux；连接器 TypeScript/Node，三平台零运行时依赖自包含安装包 | [ADR-0001](../adr/0001-runtime-and-connector-delivery.md) |
| 中心存储与检索 | PostgreSQL + pgvector，同库完成元数据、全文、向量、授权和审计；质量不达标再评估独立搜索服务 | [ADR-0002](../adr/0002-postgres-and-vector-search.md) |
| 身份与 Web | 中心内嵌 OAuth2/OIDC；Web 为 React + TypeScript + Vite SPA；access 只放内存，refresh 放 HttpOnly cookie | [ADR-0003](../adr/0003-embedded-auth-and-web-session.md) |
| 连接器 | 单端口统一 HTTPS、组织 CA、本地磁盘、内容寻址 blob + 不可变清单、仅本地接入 CLI | [ADR-0004](../adr/0004-connector-architecture.md) |
| 取数审计 | 连接器不回传下载结果；中心只审计 ticket 操作；连接器凭据只做状态、接入、ticket 核销 | [ADR-0005](../adr/0005-fetch-audit-and-connector-credentials.md) |
| 契约与描述符 | OpenAPI 3.1 + JSON Schema；v1 和 schema_version 预留；MVP 只需定位与取数 | [ADR-0006](../adr/0006-contract-and-descriptor-scope.md) |
| 部署与验证 | 只用 Docker Compose；本地脚本验收；开发期只验证 Linux；不做备份/锁定/MCP | [ADR-0007](../adr/0007-mvp-deployment-and-verification-scope.md) |
| Embedding | feedstock 自有 Python 服务，同 Compose 独立容器；模型先对比再定 | [ADR-0008](../adr/0008-feedstock-own-embedding-service.md) |
| 语义召回（T22） | 描述符即 chunk：摘要向量 + 元数据向量（项目名称+标签、文件路径）+ 名称/标签/路径词法；8 通道加权 RRF（身份元数据权重 > 摘要语义，通用摘要关键词 0.5）；`top_k`/`candidate_k`/`rrf_k`/floors/组权重可按请求覆盖；仅中文语义；按字段重嵌入；当前版本无历史兼容/无回填工具，换模型或向量方案时重置数据卷并重新接入 | [ADR-0009](../adr/0009-descriptor-multivector-rrf-recall.md)、[语义召回设计](semantic-recall.md) |

## 4. 尚未定稿的技术事项

以下事项不阻塞契约草案和工程脚手架，但会阻塞对应实现或验收锁定：

- 连接器自包含安装包的发布细节：形式已定为内置官方 Node LTS 运行时、不要求单文件；安装/升级、服务化和代码签名仍需验证。
- 中文关键词分词实现：T22 先沿用空白 token 子串匹配（摘要关键词）与名称/标签/路径规则，不做中文分词；在公开基准、真实业务语料和回归用例对比后再决定是否引入分词或下推 SQL。
- Embedding 模型：已选定 `BAAI/bge-small-zh-v1.5`（[ADR-0008](../adr/0008-feedstock-own-embedding-service.md)、[embedding-eval.md](../embedding-eval.md)）；模型版本随索引记录，更换模型/版本后需重置数据卷并重新接入（当前版本不保留旧数据兼容，见 [deployment.md](../deployment.md) 第 6.4 节与 [ADR-0009](../adr/0009-descriptor-multivector-rrf-recall.md)）。
- 契约默认值：内容 hash 算法、规范化 JSON 细节、错误响应模型、ticket 令牌形态、审计事件字段已在 `spec` 与实现中确认。
- 真实业务语料：T22 已用公开集 EcomRetrieval 与演示集校准默认权重/k/floors；真实业务语料（L5）仍需由使用方按接入标准组织并重新标定，在此之前不能宣称领域检索验收通过。

## 5. 工作流与并行推进

设计阶段规划了 6 个系统 worktree（`spec`、`center`、`connector`、`embedding`、`web`、`platform`）；实现期实际采用 `integration/mvp-v1` 集成分支 + 每 ticket 一个 worktree/分支（`tNN-*`），由 lead/merger 合入集成分支。旧 6 个系统 worktree 已移除，对应旧分支保留在 `a3d9917` 作为历史。具体写入范围、依赖顺序、清理方式与实际状态见 [worktrees.md](worktrees.md)。

## 6. 文档索引

- [系统技术选项与验收](systems/README.md)
  - [契约](systems/contract.md)
  - [检索中心](systems/center.md)
  - [连接器](systems/connector.md)
  - [Embedding](systems/embedding.md)
  - [Web](systems/web.md)
  - [平台](systems/platform.md)
- [语义召回设计（T22）](semantic-recall.md)：描述符多向量、8 通道加权 RRF、查询参数、重嵌入与数据生命周期、评测与限制。
- [功能验收方式](acceptance.md)
- [Worktree 与分支规则](worktrees.md)
- [架构决策记录](../adr/)
- [验收记录](../acceptance-record.md)、[部署与验收手册](../deployment.md)、[文档总索引](../README.md)

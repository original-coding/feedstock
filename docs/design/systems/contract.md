# 契约（spec）：实现约束与验收

[返回技术设计](../README.md)

## 1. 职责

`spec/` 是接入、接口和协议的**唯一事实源**，负责：

- 中心 HTTP API、连接器本地 API、embedding 内部 API、连接器与中心之间的协议。
- 项目/文件描述、快照清单、ticket、审计事件和错误格式的 schema。
- 字段命名、错误码、版本预留和示例。
- 生成 Go 与 TypeScript 类型/客户端；`src/sdk/` 中的生成物不手工维护。
- 固定测试向量和契约测试；契约变更同批更新 schema、SDK、示例和测试。

契约不实现身份、授权、索引、存储或连接器逻辑。

## 2. 已确认的契约选择

- 接口：HTTP/JSON。OAuth2 标准要求的 authorize 保留 GET，其余业务端点统一 POST；路径不包含变量，资源 ID 和过滤条件通过查询参数传递，请求体承载对象和快照数据。使用 OpenAPI 3.1 描述 HTTP API。
- 共享数据：JSON Schema 2020-12，供描述符、快照、审计事件、embedding 等复用。
- 客户端：由契约生成 Go 服务/客户端类型和 TypeScript 类型/客户端；生成命令与无漂移检查见 `src/sdk/README.md` 与 `scripts/contract-check.sh`。
- 版本：API 路径带 `/api/v1`；payload 预留 `schema_version` 字段。MVP 只发布 v1，暂不展开跨版本兼容、旧版本窗口或兼容测试。
- 描述符：MVP 只验收“按描述定位数据源和位置，再完成受控取数”；六类完整描述符是长期目标，不在本轮强制。
- 连接器凭据动作：状态上报、接入提交、ticket 核销；不能用于搜索、授权、审批或单独读取原文。
- 实现期补充（已落定）：`User.is_admin`、`FileDetail.access_status`、审计动作 `project.update`/`file.update`、中心 `GET /api/v1/health`、embedding 内部契约（`spec/openapi/embedding-v1.yaml`，仅内部网络、无认证）以及 `X-Request-Id` 约定；明细见 `spec/README.md` 第 8 节。
- 部署 CA 与连接器证书签发：公开 `GET /api/v1/ca`、受认证 `POST /api/v1/connectors/certificate/issue`、错误码 `connector.certificate_unavailable`/`connector.certificate_san_not_allowed`、审计动作 `connector.certificate_issue` 与证书请求/响应 schema（[ADR-0011](../../adr/0011-deployment-ca-and-connector-enrollment.md)、[spec/README.md](../../../spec/README.md) 第 8 节）。
- 本地 MCP：连接器内嵌 HTTP 回环 `POST /mcp`（无状态 Streamable HTTP、仅 loopback、Host 白名单、连接器 PAT、无需 CA）的协议契约位于 `spec/mcp/`；五工具（检索/项目详情/访问申请 3 个中心工具 + 只读接入指南/工作根 2 个本地工具，后者使用最小包络）、`mcp.*` 错误（含 `mcp.work_root_unavailable`）、工作根解析与安全边界；下载由宿主机 agent CLI `feedstock-connector-agent --work-root <数据目录> download` 完成，不属于 MCP 工具；数据接入/更新由同一 agent CLI 的 `validate`/`ingest` 完成，唯一 agent 指南由 CLI `guide` 与 MCP `feedstock_get_ingest_guide` 共用（[ADR-0016](../../adr/0016-agent-cli-and-mcp-ingest-guide.md)，取代 [ADR-0013](../../adr/0013-connector-hosted-local-mcp.md)/[ADR-0014](../../adr/0014-agent-cli-boundary.md) 的相关决策）。MCP 只复用中心现有 API，不新增中心端点、权限或审计动作；面向 Web 的人读名称增补（`GrantResource`/`GrantSubject`、`Connector.name`、检索/详情 `connector_name`/`connector_owner`、审计显示名与 `actor_username` 过滤）是向后兼容的可选响应字段与查询参数，见 [spec/README.md](../../../spec/README.md) 第 8 节。

详见 [ADR-0006](../../adr/0006-contract-and-descriptor-scope.md) 和 [ADR-0005](../../adr/0005-fetch-audit-and-connector-credentials.md)。

## 3. MVP 描述符范围

MVP 检索结果和接入快照至少要让调用方完成定位和取数：

- 身份与出处：`connector_id`/source id、项目、文件路径（locator）、所有者。
- 版本与时效：内容 hash 或版本、更新时间、连接器在线状态（freshness）。
- 访问：密级、discoverability、访问状态（policy）。
- 语义辅助：项目名称、业务标签、项目摘要、文件摘要。

这些字段来自 `docs/current.md` 的现有接入数据，不要求接入方额外填写结构、质量、适用场景等尚未定义的字段。后续扩展为可选字段或新版本时，按业务规则再定。

## 4. 契约细节（v1 实现基线）

下列细节已在 v1 实现基线中确定，写入 `spec/` 并由契约测试校验：

- 内容 hash 和快照 hash 的算法标识、编码及规范化 JSON 规则：`sha256-jcs-v1`（RFC 8785 JCS、SHA-256）；规范化快照的字段集合与排序与 `docs/current.md` 一致，固定向量见 `spec/fixtures/snapshot-hash-v1.json`。
- 错误响应模型、稳定错误码、`X-Request-Id`/`request_id` 字段；错误体不得包含原文、凭据、SQL、堆栈或未脱敏个人信息（`spec/errors.md`）。
- ticket 令牌形态和保存方式：不透明随机 token（如 `fst_` + 32 字节 base64url），中心只存哈希；一次性、5 分钟有效、绑定用户/连接器/文件/hash/动作（`spec/auth.md`）。
- 审计事件字段与最小披露规则；取数审计只覆盖 ticket 操作（`spec/audit-actions.md`、`spec/schemas/audit-event.json`）。
- 版本字段的存在和命名；MVP 不实现跨版本兼容行为（`spec/versioning.md`）。
- Embedding 内部契约（`spec/openapi/embedding-v1.yaml`）：仅内部网络、无认证；默认模型 `BAAI/bge-small-zh-v1.5`；批量 1..64、每项文本 1..4096 字符、向量 L2 归一化；错误使用 `application/problem+json`。
- 部署 CA 与证书签发契约：`GET /api/v1/ca` 返回公开 CA/信任链 PEM 与 `X-Feedstock-CA-SHA256`；`POST /api/v1/connectors/certificate/issue?connector_id=<uuid>` 仅所有者/管理员可调用，请求 SPKI 公钥与受限 SAN，响应叶子证书、CA 链、指纹与有效期；SAN 按 loopback、请求来源 IP、部署允许域名/CIDR 放行并排除中心自身身份与保留名；未启用签发返回 503，不持久化证书、不提供吊销（`spec/openapi/center-v1.yaml`、`spec/schemas/connector-certificate-*.json`、`spec/errors.md`）。
- 人读名称增补：`Grant` 响应资源/主体补充可见名称、`created_by` 与 `requested_days`；`Connector` 可选 `name` 与创建请求体；检索卡片/项目详情补充 `connector_name`/`connector_owner`；审计响应补充 `actor`/`resource` 显示名并支持 `actor_username` 过滤。仅对调用方可见对象补充、不存名称快照、不用于授权裁决、不扩大枚举范围（`spec/README.md` 第 8 节、`spec/openapi/center-v1.yaml`、`spec/schemas/audit-event.json`、`spec/schemas/search-result.json`）。

跨语言输入包括 Go 中心与连接器、TypeScript Web、Python embedding 服务与契约测试；任何共享语义（尤其是快照规范化）都要有语言无关的测试向量。

## 5. 功能验收方式

| 验收项 | 方式 | 通过标准 |
| --- | --- | --- |
| schema/OpenAPI 有效性 | `scripts/contract-check.sh`（`openapi-spec-validator` + `jsonschema` 2020-12） | 无错误；引用可解析；正/负例符合预期 |
| 生成客户端 | `src/sdk/` 生成命令 + `scripts/contract-check.sh` 无漂移与编译检查 | Go `go build ./...`、TypeScript `tsc --noEmit` 通过；重新生成不产生 diff |
| 跨语言 hash | 在中心（`go test ./src/core/canonical/`）、连接器（`go test ./src/internal/connector/...`、`./src/internal/agentcli/...`）和 Python 契约测试中运行同一组固定向量 | 相同规范化输入得到相同 hash；请求时间、请求 ID、文件顺序等不影响结果 |
| 正向/反向请求 | 契约测试（`tests/contract/`） | 合法示例通过；空文件列表、L3/L4、错误字段、错误 hash 等被拒绝 |
| 错误语义 | 契约测试 | 状态码和错误码稳定；错误体不泄露敏感信息；`X-Request-Id` 回显并用于 problem |
| 连接器凭据动作 | 三类主体（网页用户、PAT、连接器凭据）的动作矩阵测试 | 连接器凭据不能搜索/授权/审批或单独取原文；未授权动作被拒绝 |
| 结果可追溯 | 检索结果契约测试 | source id、locator、version/hash、freshness、policy 标记齐全 |
| 协议流 | 中心与连接器集成测试 | 接入、幂等/冲突、心跳、ticket 签发与核销符合契约 |

MVP 不做跨版本兼容验收；只验证当前 v1 契约本身。

## 6. 当前待验证与遗留

- 真实业务语料（L5）上的检索质量验收与默认参数重标定；当前结论基于合成演示/挑战/留出集与 EcomRetrieval 公开集。
- 部署 CA/证书运维：跨设备真实多机主链路与 TLS 数据链路已由 2026-12-30 三设备验收覆盖（当时为 Node 内置运行时包；Go 两二进制 Windows 包待实机复验）；系统信任自动写入成功路径、CRL/OCSP、部署 CA 轮换、反向代理/TLS 终止与 NAT/复杂网络验收仍待完成。
- 描述符长期字段扩展和稳定版之后的兼容策略以后另行设计。
- 系统配置 API 待业务规则明确后补契约。
- 连接器内嵌本地 MCP 契约位于 `spec/mcp/`（独立 HTTP 回环端口，HTTPS 端口不提供 `/mcp`）；不支持 `2026-07-28` 无握手修订，不提供 stdio、远端 MCP 或远端下载交付；治理写操作/检索 CLI 不在当前契约范围（MCP 仅提供只读接入指南与工作根）。

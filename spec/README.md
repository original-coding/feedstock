# feedstock 接口与接入契约 v1（草案）

> 状态：草案，待评审 · 2026-12-15
> 业务规则：[docs/current.md](../docs/current.md)
> 设计背景：[docs/design/systems/contract.md](../docs/design/systems/contract.md)

本目录是中心、连接器和 Web 之间的接口事实源。当前只发布 **v1**；API 路径带主版本，payload 预留 `schema_version`。MVP 暂不实现跨版本兼容。

## 1. 内容

| 文件 | 内容 |
| --- | --- |
| [openapi/center-v1.yaml](openapi/center-v1.yaml) | 中心 HTTP API 和连接器到中心的协议 |
| [openapi/connector-v1.yaml](openapi/connector-v1.yaml) | 连接器本机接入与取数 API |
| [auth.md](auth.md) | 认证、会话、PAT、连接器凭据和 ticket 的使用约定 |
| [canonicalization.md](canonicalization.md) | 内容 hash、快照规范化和快照 hash |
| [versioning.md](versioning.md) | 版本字段与兼容边界 |
| [errors.md](errors.md) | 错误响应和错误码 |
| [audit-actions.md](audit-actions.md) | 审计动作命名表 |
| [schemas/](schemas/) | 共享 JSON Schema（2020-12） |
| [fixtures/](fixtures/) | 固定测试向量 |

## 2. 基本约定

- 传输：HTTPS；JSON 使用 UTF-8。时间使用 RFC 3339，统一 UTC。
- 接口风格：HTTP/JSON。OAuth2 标准要求的 `/oauth/authorize` 保留 `GET`；其余业务端点统一使用 `POST`。路径只使用静态资源名和动作名，不包含路径变量；资源 ID 和过滤条件通过查询参数传递，请求体承载对象和快照数据。错误响应使用 `application/problem+json`。
- ID：`user_id`、`group_id`、`connector_id`、`project_id`、`file_id`、`grant_id`、`pat_id` 使用服务端生成的 UUID 字符串；客户端不解析其内部结构。
- 分页：`page` 从 1 开始，`page_size` 有上限；响应包含 `page`、`page_size`、`total`。
- 所有请求/响应和日志都不得包含原文、凭据明文、token 明文或未脱敏个人信息。
- 资源不可见时按 `errors.md` 的规则处理，不在响应中泄露其存在。
- 结果溯源字段映射（v1）：source id = `connector_id`；locator = `path`；version/hash = `content_hash`；freshness = `updated_at` + `connector_online`；policy = `classification`/`discoverability`/`access_status`。

## 3. 认证主体与请求头

| 主体 | 携带方式 | 说明 |
| --- | --- | --- |
| 网页用户 | `Authorization: Bearer <access JWT>` | OAuth2 Authorization Code + PKCE 签发的 access token |
| CLI / 数据接入用户 | `Authorization: Bearer <PAT>` | 用户自行创建的命名 personal access token |
| 连接器 | `X-Feedstock-Connector-Token: <credential>` | 连接器凭据；只用于连接器控制面和协议操作 |
| 取数 ticket | `Authorization: Bearer <ticket>` | 只在连接器取数接口使用；中心接口使用 ticket 时必须由连接器核销 |

`Authorization` 中的用户 token 可以是 access JWT 或 PAT，服务端按当前接口要求区分。连接器凭据不放进 `Authorization`，不得与用户 token 混用。

OAuth 登录端点、会话 cookie、refresh token 和密码规则见 [auth.md](auth.md)。这些 cookie 名称和参数是草案默认值，评审后锁定。

## 4. 版本与版本字段

- 中心 API 路径前缀 `/api/v1`；连接器本机 API 路径前缀 `/v1`。
- 跨组件或持久化的结构化 payload（快照、检索结果、审计事件、ticket、心跳、核销、接入结果）使用 `schema_version` 字段；v1 当前值为字符串 `"1"`。普通 REST 资源对象由 API 路径的 `v1` 版本化。
- 快照 hash 使用 `snapshot_hash_algorithm` 标识算法；v1 为 `sha256-jcs-v1`。
- 当前不定义 v1 之外的兼容、迁移或旧客户端支持窗口。详细边界见 [versioning.md](versioning.md)。

## 5. 草案默认值（本轮评审重点）

以下内容是为了让契约可执行而先给出的默认值，不代表已逐项批准：

- 用户 token、连接器凭据分别使用 `Authorization` 和 `X-Feedstock-Connector-Token` 两个位置。
- 网页登录会话 cookie 名称 `feedstock_session`，refresh cookie 名称 `feedstock_refresh`；Web OAuth client id 为 `feedstock-web`。
- 密码哈希、PAT/refresh token 和 ticket 的存储使用不可逆哈希或等价安全机制；ticket 为不透明随机 token。
- 内容 hash 和快照 hash 使用 SHA-256；规范化 JSON 使用 RFC 8785 JCS；快照按规范排序后计算。
- 错误响应使用 RFC 9457 Problem Details，并带稳定 `code` 与 `request_id`。
- 审计事件字段采用 [schemas/audit-event.json](schemas/audit-event.json)。
- 资源不可见返回 `404` 以避免泄露存在性；可见但无动作权限返回 `403`。

这些默认值在评审中确认或调整后，再更新对应 schema、fixtures 和实现。

## 6. 范围边界

本轮不定义 MCP、检索 CLI、检索 SKILL、备份恢复和登录失败锁定；这些不在 MVP 契约内。连接器包内的本机接入 CLI 是 `connector-v1.yaml` 的客户端封装，不是检索表面。

已知缺口：当前业务规则提到系统配置，但未定义配置项和操作；v1 不提供系统配置 API，待规则明确后补契约。

## 7. 校验方式

- JSON Schema 文件按 JSON Schema 2020-12 校验输入/输出示例。
- OpenAPI 文件用 OpenAPI 3.1 工具校验，并生成 Go/TypeScript 类型；`spec` 变更必须同批更新 fixtures 和客户端生成物。
- 快照 hash 使用 [fixtures/snapshot-hash-v1.json](fixtures/snapshot-hash-v1.json) 固定向量，在所有实现语言上运行。
- 当前没有最终工具链命令；引入后把本地命令写入仓库根 `README.md`。

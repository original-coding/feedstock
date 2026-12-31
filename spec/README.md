# feedstock 接口与接入契约 v1（草案）

> 状态：v1 实现基线（草案 + 已确认实现期补充）· 2026-12-18
> 业务规则：[docs/current.md](../docs/current.md)
> 设计背景：[docs/design/systems/contract.md](../docs/design/systems/contract.md) · [ADR-0016 本地 MCP 五工具与 agent CLI](../docs/adr/0016-agent-cli-and-mcp-ingest-guide.md)（当前决策，取代 [ADR-0013](../docs/adr/0013-connector-hosted-local-mcp.md)/[ADR-0014](../docs/adr/0014-agent-cli-boundary.md)/[ADR-0015](../docs/adr/0015-connector-binary-delivery.md) 中关于三工具/旧 agent 工具/三二进制的相关决策；[ADR-0010](../docs/adr/0010-mcp-surface.md) 为更早被取代的历史决策）· [ADR-0011 部署 CA 与连接器证书签发](../docs/adr/0011-deployment-ca-and-connector-enrollment.md)

本目录是中心、连接器、MCP 和 Web 之间的接口事实源。当前只发布 **v1**；API 路径带主版本，payload 预留 `schema_version`。暂不实现跨版本兼容。

## 1. 内容

| 文件 | 内容 |
| --- | --- |
| [openapi/center-v1.yaml](openapi/center-v1.yaml) | 中心 HTTP API 和连接器到中心的协议（含公开 CA 下载与连接器证书签发） |
| [openapi/connector-v1.yaml](openapi/connector-v1.yaml) | 连接器本机接入与取数 API |
| [openapi/embedding-v1.yaml](openapi/embedding-v1.yaml) | embedding 服务内部 HTTP 契约（仅内部网络、无认证，不对外暴露） |
| [mcp/](mcp/) | 连接器内嵌本地 MCP 契约：独立 HTTP 回环端口上的 `/mcp` 端点、Host 白名单、loopback/PAT 认证、五工具（3 中心工具 + 只读接入指南/工作根）`tools.json`、`server.json`、`errors.json`、工具错误 schema 与示例（见 [mcp/README.md](mcp/README.md)） |
| [auth.md](auth.md) | 认证、会话、PAT、连接器凭据、ticket 与证书签发调用主体的使用约定 |
| [canonicalization.md](canonicalization.md) | 内容 hash、快照规范化和快照 hash |
| [versioning.md](versioning.md) | 版本字段、MCP 协议/服务版本、证书端点与兼容边界 |
| [errors.md](errors.md) | 错误响应、错误码与证书签发/SAN 错误边界 |
| [audit-actions.md](audit-actions.md) | 审计动作命名表（含 `connector.certificate_issue`） |
| [schemas/](schemas/) | 共享 JSON Schema（2020-12），含 embedding 请求/响应/健康（`embedding-request.json`、`embedding-response.json`、`embedding-health.json`）与 `connector-certificate-request.json`、`connector-certificate-response.json` |
| [fixtures/](fixtures/) | 固定测试向量 |

## 2. 基本约定

- 传输：HTTPS；JSON 使用 UTF-8。时间使用 RFC 3339，统一 UTC。
- 接口风格：HTTP/JSON。OAuth2 标准要求的 `/oauth/authorize` 保留 `GET`；其余业务端点统一使用 `POST`；公开 CA 下载 `GET /api/v1/ca` 是唯一返回 PEM 证书链的只读 `GET`（无认证、不写审计）。路径只使用静态资源名和动作名，不包含路径变量；资源 ID 和过滤条件通过查询参数传递，请求体承载对象和快照数据。错误响应使用 `application/problem+json`。
- ID：`user_id`、`group_id`、`connector_id`、`project_id`、`file_id`、`grant_id`、`pat_id` 使用服务端生成的 UUID 字符串；客户端不解析其内部结构。
- 分页：`page` 从 1 开始，`page_size` 有上限；响应包含 `page`、`page_size`、`total`。
- 所有请求/响应和日志都不得包含原文、凭据明文、token 明文或未脱敏个人信息。
- 资源不可见时按 `errors.md` 的规则处理，不在响应中泄露其存在。
- 结果溯源字段映射（v1）：source id = `connector_id`；locator = `path`；version/hash = `content_hash`；freshness = `updated_at` + `connector_online`；policy = `classification`/`discoverability`/`access_status`。
- 健康检查：中心 `GET /api/v1/health` 无认证，数据库可用返回 `200 {"status":"ok"}`，数据库不可用返回 `503 service.unavailable`；用于容器/编排健康探针与运维检查，不写审计。Embedding 内部服务使用 `GET /healthz`，模型未就绪时返回 `503 service.unavailable`。
- 请求 ID：中心与连接器接受可选的 `X-Request-Id` 请求头，取值必须匹配 `^[A-Za-z0-9_.-]{1,128}$`；缺失或不合法时由服务端生成。响应回显 `X-Request-Id`，并作为 problem 的 `request_id` 与 `instance` 值；日志、审计和错误响应使用同一 ID 关联。Embedding 服务是内部组件，不强制该头。
- Embedding 内部契约：`openapi/embedding-v1.yaml` 仅供内部网络调用、无认证；不对外暴露，也不经中心 API 网关暴露。服务不记录请求文本，错误 detail 不回显文本。

## 3. 认证主体与请求头

| 主体 | 携带方式 | 说明 |
| --- | --- | --- |
| 网页用户 | `Authorization: Bearer <access JWT>` | OAuth2 Authorization Code + PKCE 签发的 access token |
| CLI / 数据接入用户 / 本地 MCP | `Authorization: Bearer <PAT>` | 用户自行创建的命名 personal access token；本地 MCP 工具以当前 PAT 用户身份调用中心 API |
| 连接器 | `X-Feedstock-Connector-Token: <credential>` | 连接器凭据；只用于连接器控制面和协议操作 |
| 取数 ticket | `Authorization: Bearer <ticket>` | 只在连接器取数接口使用；中心接口使用 ticket 时必须由连接器核销 |
| 本地 MCP 调用方 | `Authorization: Bearer <PAT>` | 连接器本地 MCP（`http://127.0.0.1:<mcp_listen_port>/mcp`）的每个请求（含 `initialize`/`tools/list`）都比对连接器 `<data>/secrets/pat.txt` 中的同一 PAT；端点不调用中心 `/auth/me`，工具调用中心时由中心校验；仅接受 loopback 与 Host 白名单，无 TLS/CA、无 stdio/共享 HTTP |
| 公开 CA 下载 | 无认证 | `GET /api/v1/ca` 返回公开部署 CA/信任链 PEM；非秘密、不写审计 |

`Authorization` 中的用户 token 可以是 access JWT 或 PAT，服务端按当前接口要求区分。连接器凭据不放进 `Authorization`，不得与用户 token 混用。连接器证书签发（`POST /api/v1/connectors/certificate/issue`）是用户操作，只接受 access JWT 或 PAT，连接器凭据不能调用（见 [auth.md](auth.md)）。

OAuth 登录端点、会话 cookie、refresh token 和密码规则见 [auth.md](auth.md)。这些 cookie 名称和参数是 v1 实现基线默认值；后续调整必须同批更新契约、生成物与测试。

## 4. 版本与版本字段

- 中心 API 路径前缀 `/api/v1`；连接器本机 API 路径前缀 `/v1`。
- 跨组件或持久化的结构化 payload（快照、检索结果、审计事件、ticket、心跳、核销、接入结果、embedding 请求/响应、连接器证书签发请求/响应）使用 `schema_version` 字段；v1 当前值为字符串 `"1"`。普通 REST 资源对象由 API 路径的 `v1` 版本化；中心 `/api/v1/health` 与 embedding `/healthz` 是运维探针，不携带版本字段；`GET /api/v1/ca` 返回 PEM 证书链，不携带 `schema_version`。
- 快照 hash 使用 `snapshot_hash_algorithm` 标识算法；v1 为 `sha256-jcs-v1`。
- 连接器内嵌本地 MCP 不改变中心/连接器 API 版本：协议修订仅支持初始化握手时代的 `2025-11-25`（默认）与 `2025-06-18`，不支持 `2026-07-28` 无握手修订；`serverInfo.name` 为 `feedstock_mcp`，`serverInfo.version` 跟随连接器版本（当前 `0.2.0`），工具列表与 schema 每个连接器版本固定；三个中心工具结果带 `schema_version: "1"` 与 `request_id`，两个本地只读工具（接入指南/工作根）使用最小包络（无 `schema_version`/`request_id`，指南无 `outputSchema`）。详见 [mcp/README.md](mcp/README.md) 与 [versioning.md](versioning.md)。
- 当前不定义 v1 之外的兼容、迁移或旧客户端支持窗口。详细边界见 [versioning.md](versioning.md)。

## 5. 草案默认值（v1 实现基线）

以下内容是为了让契约可执行而先给出的默认值；v1 实现基线按此执行：

- 用户 token、连接器凭据分别使用 `Authorization` 和 `X-Feedstock-Connector-Token` 两个位置。
- 网页登录会话 cookie 名称 `feedstock_session`，refresh cookie 名称 `feedstock_refresh`；Web OAuth client id 为 `feedstock-web`。
- 密码哈希、PAT/refresh token 和 ticket 的存储使用不可逆哈希或等价安全机制；ticket 为不透明随机 token。
- 内容 hash 和快照 hash 使用 SHA-256；规范化 JSON 使用 RFC 8785 JCS；快照按规范排序后计算。
- 错误响应使用 RFC 9457 Problem Details，并带稳定 `code` 与 `request_id`。
- 审计事件字段采用 [schemas/audit-event.json](schemas/audit-event.json)。
- 资源不可见返回 `404` 以避免泄露存在性；可见但无动作权限返回 `403`。

如后续评审调整这些默认值，必须同批更新对应 schema、fixtures、SDK 生成物与契约测试。

## 6. 范围边界

- 当前契约覆盖中心/连接器/embedding HTTP API 与连接器内嵌本地 MCP（`spec/mcp/`）；本地 MCP 提供 5 个工具（3 个中心工具复用既有中心 API，2 个本地只读接入工具不调用中心），下载由宿主机 agent CLI `feedstock-connector-agent --work-root <数据目录> download` 按既有 ticket 流程完成；不新增中心业务字段、权限或审计动作，也不提供远端 MCP/远端下载交付。
- 当前不定义：数据检索 CLI、治理写操作（MCP 仅提供只读接入指南与工作根）、备份恢复、登录失败锁定、CRL/OCSP、systemd/Windows Service。连接器的本机接入工具（`feedstock-connector-agent` 的 `guide`/`validate`/`ingest`/`download`）与 `setup` 是 `connector-v1.yaml` 与中心 API 的客户端封装，不是检索表面；数据治理通过 `docs/data-governance.md` 与 `feedstock-connector-agent` 的 `validate`/`ingest` 完成，agent 指南由 `feedstock-connector-agent guide` 与 MCP `feedstock_get_ingest_guide` 提供。
- 部署 CA 与连接器证书签发已进入 v1 契约：`GET /api/v1/ca`、`POST /api/v1/connectors/certificate/issue`、`connector.certificate_unavailable`、`connector.certificate_san_not_allowed`、审计动作 `connector.certificate_issue` 与对应 schema（详见 [ADR-0011](../docs/adr/0011-deployment-ca-and-connector-enrollment.md)）。

已知缺口：当前业务规则提到系统配置，但未定义配置项和操作；v1 不提供系统配置 API，待规则明确后补契约。

## 7. 校验方式

- JSON Schema 文件按 JSON Schema 2020-12 校验，正/负例位于 `tests/contract/fixtures/`。
- OpenAPI 文件用 OpenAPI 3.1 工具（`openapi-spec-validator`）校验，外部 `$ref` 与内部引用必须全部可解析；`spec` 变更必须同批更新 fixtures、契约测试与 `src/sdk/` 生成物。
- 生成物由 `src/sdk/` 的脚本可重复生成（TypeScript 用 `openapi-typescript`；Go 用 `oapi-codegen`，生成前做 3.1 → 3.0 兼容打包以处理外部 `$ref`/`$defs`），并在 `scripts/contract-check.sh` 中检查无漂移与编译。
- 快照 hash 使用 [fixtures/snapshot-hash-v1.json](fixtures/snapshot-hash-v1.json) 固定向量，在所有实现语言上运行；Python 契约测试独立重算规范化和 hash；Go 中心与 Go 连接器各自运行同一组向量。
- 统一入口：`bash scripts/contract-check.sh` 依次运行 Python 契约测试、生成物无漂移检查与跨语言向量（Go 中心 `go test ./src/core/canonical/`、Go 连接器测试）。依赖实现尚未合入时可设 `CONTRACT_SKIP_IMPL=1` 仅运行契约测试与生成物检查；依赖合入后不得跳过。
- 本地 MCP 契约（`spec/mcp/`）由连接器 Go 测试校验：`src/internal/connector/mcp` 读取 `tools.json`、`server.json`、`errors.json`、schema 与示例，核对连接器 HTTP 回环 `/mcp` 的 `initialize`/`tools/list`、本地限制、Host 白名单、PAT 认证、五个工具（含两个本地只读工具的最小包络、工作根解析与 `mcp.work_root_unavailable`）行为；`mcp config` 与 agent CLI（`guide`/`validate`/`ingest`/`download`）由 `src/internal/connector/instance`、`src/internal/agentcli`、`src/internal/agentguide` 的 Go 测试、`tests/connector/test-*.sh` 与部署实栈门禁覆盖（见 [tests/deploy/README.md](../tests/deploy/README.md)）。
- 生成命令、工具版本与无漂移说明见 `src/sdk/README.md`。

## 8. 实现期补充

MVP 实现期在 v1 草案上确认了以下增量；不新增业务错误码：

- `User` 增加必填 `is_admin: boolean`，用于界面判断管理入口；角色仍由服务端裁决。`UserRef` 不变。
- 授权受益人候选人 `POST /api/v1/grants/subject-candidates`：任意登录用户可调用，仅资源所有者、系统管理员或有效 `manage_grants` 持有者获得结果（其他 403 `access.denied`）；返回启用、非本人的用户，按 username/user_id 升序，只读不写审计。
- `FileDetail` 增加必填 `access_status` 枚举（`owner`/`direct`/`granted`/`pending`/`requestable`），不新增其他字段。
- 审计动作增加 `project.update`、`file.update`（成功 allow、失败 deny）：`audit-actions.md`、`audit-event.json` 与 `/audit/query` 的 action 枚举同批更新。
- 中心健康检查 `GET /api/v1/health` 与 embedding 内部契约（`openapi/embedding-v1.yaml`）纳入契约与测试。
- `X-Request-Id` 请求/响应约定（见第 2 节）。
- 部署 CA 与连接器证书签发：`GET /api/v1/ca`（公开、`application/pem-certificate-chain`、`X-Feedstock-CA-SHA256`、`Cache-Control: no-store`）、`POST /api/v1/connectors/certificate/issue?connector_id=<uuid>`（仅所有者或管理员；请求 `connector-certificate-request.json`、响应 `connector-certificate-response.json`）、错误码 `connector.certificate_unavailable` 与 `connector.certificate_san_not_allowed`、审计动作 `connector.certificate_issue`（详见 [ADR-0011](../docs/adr/0011-deployment-ca-and-connector-enrollment.md) 与 [errors.md](errors.md)）。
- 本地 MCP：连接器内嵌 HTTP 回环 `POST /mcp`（无状态 Streamable HTTP、仅 loopback、Host 白名单、连接器 PAT、无需 CA）的五个工具输入/输出（3 个中心工具 + 只读 `feedstock_get_ingest_guide`/`feedstock_get_ingest_work_root`）、`mcp.*` 错误（含 `mcp.work_root_unavailable`）、工作根解析与安全边界，见 [mcp/README.md](mcp/README.md)；下载由宿主机 agent CLI `feedstock-connector-agent --work-root <数据目录> download` 完成（不新增中心端点）。
- 人读名称增补（仅向后兼容的可选响应字段；不改变权限、范围或枚举边界；名称在查询时按当前记录解析，不存名称快照，不用于授权裁决）：
  - `Grant` 响应：`resources[]` 改用 `GrantResource`（`type`/`id` 必填；可见资源补充 `project_id`、`project_name`、`file_path`（仅 file）、`classification`、`owner`），`subject` 改用 `GrantSubject`（补充 `display_name`、user 的 `username`），顶层补充 `created_by`（`UserRef`）与 `requested_days`。`GrantCreateRequest` 的 `resources`/`subject` 仍为 `ResourceRef`/`SubjectRef`，请求体不变。`/grants/list` 与 `create|approve|reject|revoke` 使用同一 `Grant` schema；不可见、hidden、已删除或已移出快照的资源只保留 `type`/`id`。`/grants/list` 的资源过滤（与权限可见范围 AND，不扩大可见范围）：`resource_type=project` 或仅传 `resource_id` 时按 `grant_resources.resource_id` 或 `grant_resources.project_id` 匹配（按项目筛选包含该项目下的文件级授权）；`resource_type=file` 时仅按文件 `resource_id` 匹配。`/grants/subject-candidates` 的权限边界不变，不新增按名称枚举用户的能力。
  - `Connector` 增加可选 `name`（1..128 字符，不要求唯一；未命名时省略）；`POST /api/v1/connectors/create` 接受可选的 `ConnectorCreateRequest` 请求体 `{name}`，空请求体/`{}` 行为与旧客户端一致，非法名称返回 422 `validation.failed`；连接器列表、详情与创建响应回显 `name`。`/search` 的 `projectCard` 与 `/projects/detail` 的 `ProjectDetail` 补充 `connector_name`（连接器已命名时）与 `connector_owner`（`UserRef`），仅对调用方可见项目返回，不扩大连接器枚举范围。
  - `AuditEvent` 查询响应按当前记录补充 `actor.display_name`/`actor.connector_name`、`resource.display_name`/`resource.project_name`/`resource.connector_name`；`POST /api/v1/audit/query` 增加可选 `actor_username` 过滤（去首尾空白后与当前用户记录精确匹配、区分大小写，仅匹配 user actor，空白/超长返回 422）。仅对已可见事件与调用方当前可见资源补充名称；不可见/已删除资源与已移出快照的文件不返回名称或父项目名；不改变审计范围 SQL，不开放用户/连接器/隐藏资源枚举。

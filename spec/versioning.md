# 版本与兼容边界

> 状态：草案，待评审 · 2026-12-15

## 1. 当前版本

| 对象 | v1 取值 |
| --- | --- |
| 中心 HTTP API | 路径前缀 `/api/v1`（含部署 CA 下载 `GET /api/v1/ca` 与连接器证书签发 `POST /api/v1/connectors/certificate/issue`） |
| 连接器本机 API | 路径前缀 `/v1` |
| Embedding 内部 API | 路径前缀 `/v1`（仅 `POST /v1/embed`；健康检查为 `/healthz`） |
| 跨组件/持久化 payload | `schema_version: "1"`（快照、检索结果、审计事件、ticket、心跳、核销、接入结果、embedding 请求/响应、连接器证书签发请求/响应） |
| 快照 hash | `snapshot_hash_algorithm: "sha256-jcs-v1"` |
| 本地 MCP 协议修订 | 初始化握手时代：`2025-11-25`（默认）或 `2025-06-18`；不支持 `2026-07-28` 无握手修订（见 [mcp/README.md](mcp/README.md) 第 4.1、4.4 节） |
| 本地 MCP 服务版本 | `0.2.0`（`serverInfo.version` 与连接器版本一致）；工具列表与 schema 在每个连接器版本内固定（见 [mcp/README.md](mcp/README.md) 第 4.2、8 节） |

中心 `/api/v1/health` 与 embedding `/healthz` 是运维探针，不携带 `schema_version`。Embedding 服务契约见 `openapi/embedding-v1.yaml`（仅内部网络、无认证）。

`/v1` 只表示当前实现范围，不代表已承诺长期兼容多个主版本。

## 2. v1 行为

- 跨组件/持久化 payload 中带版本字段的，客户端必须发送 `schema_version`；当前只接受 `"1"`。普通 REST 资源对象由 URL 的 `v1` 版本化，不在每个资源对象中重复版本字段。
- 服务端遇到不支持的 API 主版本时返回版本错误，不按其他版本规则猜测处理。
- 服务端遇到不支持的 `schema_version` 时返回 `422 version.unsupported`，不静默降级。
- 服务端遇到不支持的 `snapshot_hash_algorithm` 时拒绝接入，不尝试用其他算法验证。
- **本地 MCP 协议版本策略**：连接器内嵌本地 MCP 只实现初始化握手时代的修订 `2025-11-25`（默认）与 `2025-06-18`；`initialize` 按 MCP 协商语义回显受支持版本，HTTP 非 `initialize` 请求的 `MCP-Protocol-Version` 必须精确属于受支持集合，否则返回 `400` + JSON-RPC `-32602`。不支持 `2026-07-28` 及之后的「无握手、逐请求 `_meta` 元数据」修订（不实现 `server/discover`、`resultType`、`Mcp-Method`/`Mcp-Name` 等）。协议版本只约束本地 MCP JSON-RPC 表面，不改变中心/连接器 v1 HTTP API 的版本。
- **本地 MCP 服务版本与工具列表**：`serverInfo.version` 跟随连接器版本（当前 `0.2.0`），`--version` 输出连接器包版本；工具名称、顺序、描述与输入/输出 schema 在每个连接器版本内固定，与 [mcp/tools.json](mcp/tools.json) 完全一致，不随用户或连接状态变化、不分页、不发送 `listChanged` 通知。工具集合或 schema 变化必须发布新的连接器版本并同批更新 `spec/mcp/`；三个中心工具成功结果继续带 `schema_version: "1"`，两个本地只读工具（接入指南/工作根）按 [mcp/README.md](mcp/README.md) 第 5.6 节的最小包络返回、不带 `schema_version`/`request_id`；新增可选输出字段为同版本增量。详见 [mcp/README.md](mcp/README.md) 第 4.2、5.6、8 节。
- **部署 CA 与连接器证书端点**：`GET /api/v1/ca`（公开 PEM 证书链 + `X-Feedstock-CA-SHA256` 响应头）与 `POST /api/v1/connectors/certificate/issue`（请求 `connector-certificate-request.json`、响应 `connector-certificate-response.json`，均带 `schema_version: "1"`）属于 v1 中心 API；`/api/v1/ca` 返回 PEM 而非 JSON，不携带 `schema_version`。签发请求的 `schema_version` 缺失或不等于 `"1"` 返回 `422 version.unsupported`；新增可选响应字段或说明性字段可作为同版本增量，删除/改义字段或改变 SAN 安全边界属于破坏性变更。
- **错误码与审计动作的版本说明**：`connector.certificate_unavailable`、`connector.certificate_san_not_allowed` 与证书字段级 `errors[].code`（如 `invalid_public_key`、`invalid_format`、`duplicate`、`too_many`、`center_identity`、`reserved_name`、`not_allowed`）是 v1 内新增的稳定错误码/字段码；审计动作 `connector.certificate_issue` 是 v1 内新增动作。新增错误码、字段级错误码或审计动作属于同主版本增量，必须同批更新 [errors.md](errors.md)、[audit-actions.md](audit-actions.md)、schema、fixtures 与契约测试，且不得改变已有错误码或动作的语义；本地 MCP 不新增中心错误码或审计动作（`mcp.*` 为 MCP 本地错误码，见 [mcp/README.md](mcp/README.md)）。
- 当前不提供 v1 以外的兼容层、迁移器或旧客户端支持窗口；这些在引入 v2 时另行设计。
- **稳定版本发布前不做兼容**：当前处于稳定版本发布前，不保留历史版本/旧数据兼容层、旧参数别名或旧数据迁移/回填工具；破坏性变更通过新主版本/重置数据并重新接入处理。稳定版本发布后再定义兼容窗口、迁移器与旧客户端支持策略。

## 3. 未来变更

后续如发生以下变化，属于破坏性变更，需要新主版本或新的算法标识，并由 ADR 记录：

- 删除字段、改变字段语义或必填性。
- 改变规范化规则或快照 hash 算法。
- 改变 token 主体、凭据动作或权限裁决语义。
- 改变资源身份规则或审计边界。

新增可选字段、补充不影响语义的错误码和说明性字段可以作为同主版本的增量变更。

## 4. 生成物

契约变更必须同批更新：

- JSON Schema 和 OpenAPI。
- Go/TypeScript 生成客户端或类型。
- 示例和固定测试向量。
- 契约测试及需要的兼容性测试。

在工具链引入前，先生成物以手工评审和固定向量检查为准；引入工具链后由本地命令验证生成物无漂移。

## 5. 项目与应用发布版本

本节定义项目与应用包的发布版本；它与上文的 API/schema 版本相互独立。

| 对象 | 应用版本唯一来源 | 项目/应用版本说明 |
| --- | --- | --- |
| feedstock 项目 | 仓库根 `VERSION` | 项目自身版本，不取代各应用版本 |
| 中心 | `src/cmd/center/VERSION` | 中心应用版本；二进制 `feedstock-center --version` 输出发布版本 |
| 连接器 | `src/cmd/feedstock-connector/VERSION` | 连接器应用版本；`feedstock-connector`（运行时/全局 CLI）与 `feedstock-connector-agent` 共用该来源，构建时派生发布版本 |

- **发布版本**统一为 `<应用版本>-<短提交>`；短提交取 git commit 的前 9 位。例如 `0.2.0-1a2b3c4d5`。
- 构建/发布元数据（中心 `RELEASE-INFO`、连接器与容器包 `RELEASE-INFO`）同时记录 `version`（应用版本）、`release_version`（发布版本）、`project_version`（项目版本）与 `commit`（完整提交）；连接器包另附 `SHA256SUMS` 校验包内文件。
- 中心/连接器安装包、容器离线包的归档名使用发布版本；构建主机镜像标签也使用发布版本。中心/连接器安装器的 `SOURCE_VERSION` 记录发布版本，`SOURCE_APP_VERSION` 记录应用版本；安装输出同时展示应用版本、发布版本与 commit。
- 连接器主 CLI/实例控制入口 `--version` 与 `feedstock-connector-agent --version` 输出发布版本（`feedstock-connector-agent` 与主 CLI 共用连接器版本来源，不单独设应用版本）；连接器配置的默认 `software_version` 使用发布版本。本地 MCP 的 `serverInfo.version` 仍跟随连接器的应用版本（当前 `0.2.0`），以保证 MCP 契约示例稳定。
- `web/package.json`、`src/embedding/pyproject.toml` 与 `src/sdk/package.json` 是内部组件/库版本来源，各自独立；中心离线镜像包属于中心应用，其归档名以中心应用发布版本为准，不以这些组件版本命名。
- 发布前不得在多个文件手工复制同一应用版本；修改版本时只改对应唯一来源，由构建与打包脚本派生发布版本。

# 错误响应与错误码

> 状态：草案，待评审 · 2026-12-15

## 1. 错误模型

错误响应使用 `application/problem+json`，字段符合 RFC 9457：

- `type`：错误的稳定 URI；本契约为 `urn:feedstock:error:<code>`。
- `title`：简短的错误类别，面向人阅读。
- `status`：HTTP 状态码。
- `detail`：面向调用方的说明，不含原文、凭据或未脱敏个人信息。
- `instance`：请求实例标识。
- `code`：稳定错误码；客户端按此判断。
- `request_id`：请求 ID，与日志、审计可关联。
- `errors`：可选；校验错误列表，每项包含 `field`、`message`，可选 `code`。

## 2. 成功/失败边界

- 资源不存在或调用方不可见：返回 `404 resource.not_found`，不泄露资源是否隐藏。
- 资源可见但调用方没有该动作权限：返回 `403 access.denied`，原因写入审计。
- 未认证、token 无效或过期：返回 `401`；不返回具体 token 内容。
- 认证通过但必须先改密：返回 `403 auth.password_change_required`。
- 请求字段不合法：返回 `422 validation.failed`，用 `errors` 列出字段。
- 并发状态变化：返回 `409` 的具体业务错误码，不静默覆盖。

## 3. 初始错误码

| code | HTTP | 适用场景 |
| --- | --- | --- |
| `auth.login_required` | 401 | 需要登录但当前没有有效登录会话 |
| `auth.invalid_credentials` | 401 | 用户名/密码错误 |
| `auth.password_change_required` | 403 | 当前会话必须先修改密码 |
| `auth.token_invalid` | 401 | access/PAT/refresh token 无效 |
| `auth.token_expired` | 401 | token 已过期 |
| `pat.expired` | 409 | PAT 已过期，不能延期 |
| `auth.account_disabled` | 403 | 用户已停用 |
| `auth.forbidden` | 403 | 已认证但没有全局管理权限 |
| `access.denied` | 403 | 资源可见但没有所需动作权限 |
| `resource.not_found` | 404 | 资源不存在或对调用方不可见 |
| `validation.failed` | 422 | 请求字段、路径、标签或查询参数不合法 |
| `version.unsupported` | 422 | API/schema/算法版本不受支持 |
| `connector.credential_invalid` | 401 | 连接器凭据无效或已撤销 |
| `connector.offline` | 409 | 连接器离线，无法完成取数或接入 |
| `connector.conflict` | 409 | 同一项目正在处理或状态冲突 |
| `connector.certificate_unavailable` | 503 | 部署 CA 未配置、未启用连接器证书签发或 CA 材料不可用；不得静默签发或降级 |
| `connector.certificate_san_not_allowed` | 422 | 请求的 SAN 超出部署允许范围，或属于中心自身访问身份/保留名/IP |
| `ingest.empty_files` | 422 | 文件列表为空 |
| `ingest.invalid_snapshot` | 422 | 快照结构、字段或 hash 算法不合法 |
| `ingest.hash_mismatch` | 422 | 内容或快照 hash 校验失败 |
| `ingest.classification_change` | 422 | 已有文件尝试变更密级 |
| `ingest.unsupported_classification` | 422 | 出现 L3/L4 或不支持的密级 |
| `grant.invalid_state` | 409 | 授权状态不允许当前操作 |
| `grant.expired` | 409 | 授权已过期 |
| `ticket.invalid` | 401 | ticket 不存在、绑定不匹配或已失效 |
| `ticket.expired` | 401 | ticket 超过 5 分钟有效期 |
| `ticket.used` | 409 | ticket 已被核销 |
| `service.unavailable` | 503 | 依赖服务不可用或暂时无法处理 |
| `internal.error` | 500 | 服务内部错误；不返回内部细节 |

错误码会随契约评审补充；新增码不得改变已有码的语义。错误 `detail` 仅作辅助说明，客户端应以 `code` 和 `status` 为准。

### 3.1 连接器证书签发错误

`POST /api/v1/connectors/certificate/issue` 的错误边界（SAN 策略与信任模型见 `docs/adr/0011-deployment-ca-and-connector-enrollment.md`）：

- `503 connector.certificate_unavailable`：部署未同时配置 CA 证书与私钥（未启用签发），或 CA 材料不可用。调用方应改用已有/组织 CA 预签证书或联系部署管理员，**不得**静默跳过校验或降级为明文；`GET /api/v1/ca` 在未配置 CA 证书时同样返回该码。
- `422 connector.certificate_san_not_allowed`：请求格式合法，但一个或多个 SAN 落在允许范围（loopback、请求 TCP 对端来源 IP、部署允许域名后缀、部署允许 CIDR）之外，或等于中心自身访问身份、保留名/IP。`errors[]` 逐项给出 `field`（`subject_alt_names[i]`）、`message` 与 `code`：`center_identity`（中心自身访问主机名/IP）、`reserved_name`（保留名/保留 IP）或 `not_allowed`（不在允许范围）。
- `422 validation.failed`：字段、公钥 PEM 或 SAN 语法/数量/重复不合法；`errors[]` 逐项给出 `field`：`public_key_pem`（`code=invalid_public_key`）、`subject_alt_names[i]`（`code=invalid_format`；`code=duplicate` 时定位到重复出现的索引，`message` 指向首次出现的索引）、`subject_alt_names`（`code=too_many`，仅整体数量超过上限时不逐项；空数组无 `code`）。未启用签发时的错误不是字段校验错误，不得混用 `validation.failed`。
- `422 version.unsupported`：`schema_version` 缺失或不等于 `"1"`。
- 认证、所有权与可见性沿用通用规则：未认证 401；需先改密/账号停用等 403；连接器不存在或非所有者且非管理员 404 `resource.not_found`（不泄露存在性；管理员可为任意连接器签发）。

### 3.2 CLI 下载本地错误码与限制

`feedstock-connector-agent --work-root <数据目录> download` 是连接器主机上的宿主机 agent CLI 子命令（`feedstock-connector-agent` 的命令面为 `guide`/`validate`/`ingest`/`download`，仅由 `--work-root` 选择实例），不是 HTTP 端点，也不在 MCP 工具列表中；主 CLI `feedstock-connector` 不再提供 `download`/`ingest` 子命令。失败时以中文诊断写 stderr（`错误：<message>（错误码：<code>[；请求 ID：<request_id>]）`），stdout 不输出结果；agent CLI 的错误与帮助不包含运维命令名，也不包含当前实例的 PAT、CA、配置/secrets 路径或已移除参数；实例/认证类错误统一提示“当前实例不可用，请交由运维处理”。退出码：`0` 成功；`1` 运行期/目标/中心/连接器/校验/写入/连接器未运行错误；`2` 用法/输入/实例/配置错误（含工作根不可用、PAT/CA 不可读）。

下载命令使用的错误码分为三类：

- **CLI 本地目标/写入码**（仅 CLI 使用，不在 `/mcp` 端点出现）：`download.target_exists`（目标已存在且未 `--force`）、`download.target_is_directory`（目标为目录）、`download.target_not_regular`（目标不是普通文件/符号链接）、`download.write_failed`（无法检查目标路径或路径权限错误）。
- **下载本地校验/传输码**（沿用 `mcp.*` 命名，但仅出现在 CLI stderr，不属于 `spec/mcp/errors.json` 的 MCP 端点或工具错误码）：`mcp.download_too_large`（文件超过 1 GiB 上限：`1,073,741,824` 字节，`Content-Length` 或实际流式字节超限）、`mcp.download_incomplete`（响应中断或字节数与 `Content-Length` 不符）、`mcp.download_hash_mismatch`（响应头或实际 SHA-256 与 ticket `file_hash` 不符）、`mcp.download_write_failed`（创建临时文件、写入、`fsync` 或原子重命名失败）、`mcp.center_unreachable`/`mcp.center_invalid_response`（访问中心失败或响应非法）、`mcp.connector_unreachable`/`mcp.connector_invalid_response`（直连连接器取数失败或响应非法）。
- **透传码**：中心或连接器返回合法 problem 时保留其稳定 `code` 与安全 `message`（如 `resource.not_found`、`access.denied`、`connector.offline`、`ticket.invalid`/`ticket.expired`/`ticket.used`、`auth.*`、`validation.failed`、`service.unavailable`）；这些码的语义见第 3 节，不改写。文件不属于请求项目时使用 `resource.not_found`。

`spec/mcp/errors.json` 只描述 `/mcp` 端点错误与 MCP 工具错误；CLI 下载错误码、1 GiB 上限与退出码以本小节和 `docs/mcp.md` 第 7 节为准。超限、校验失败、写入失败或响应中断均不写入最终目标、清理临时文件并保留旧目标。

## 4. 示例

```json
{
  "type": "urn:feedstock:error:ticket.invalid",
  "title": "Ticket is invalid",
  "status": 401,
  "detail": "The ticket is invalid, expired, or does not match this request.",
  "instance": "req_01J...",
  "code": "ticket.invalid",
  "request_id": "req_01J..."
}
```

## 5. 禁止内容

错误响应、日志和审计不得包含：

- 原文、文件内容或完整请求体。
- 密码、PAT、连接器凭据、refresh token、ticket 明文。
- 数据库语句、堆栈、内部主机路径或未脱敏个人信息。

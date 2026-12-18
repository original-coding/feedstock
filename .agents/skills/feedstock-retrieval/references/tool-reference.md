# MCP 工具速查

四个工具的权威定义见 [MCP 契约](../../../../spec/mcp/README.md) 与 [示例](../../../../spec/mcp/examples/)；仓库中的 `spec/mcp/tools.json` 为机器可读 schema，[errors.json](../../../../spec/mcp/errors.json) 为错误码表。本页只列执行时最常用的参数、结果与限制，不复制完整 schema。

## 通用约定

- 工具：`feedstock_search_projects`、`feedstock_get_project`、`feedstock_request_access`、`feedstock_download_file`。调用方式为 MCP `tools/call`；参数放在 `params.arguments`。
- 身份：stdio 使用启动配置的 PAT，HTTP 使用请求的 `Authorization: Bearer <PAT>`；当前 PAT 用户即调用用户，没有代他人操作或自报角色参数。
- 参数：顶层输入对象均拒绝未知字段（`additionalProperties:false`）；未知字段、非法 UUID、越界值返回 `mcp.invalid_arguments`，不会发起中心/连接器请求。
- 成功结果：`content[0].text` 是 `structuredContent` 的 JSON 文本；`structuredContent` 含 `schema_version:"1"` 与 `request_id`，字段按工具输出 schema；`isError:false`。
- 工具错误：`isError:true`，`content[0].text` 为 `{"code","message","request_id"}`；中心/连接器 problem 的稳定 `code` 透传，本地失败用 `mcp.*`；完整码表见 [errors.json](../../../../spec/mcp/errors.json) 与契约第 5 节。
- 结果保留溯源：连接器、路径、hash、更新时间/在线状态、密级、可见性、访问状态；不返回原文。`request_id` 用于关联日志/审计，不要把它当授权凭证。

## `feedstock_search_projects`

按当前用户可见范围检索项目；省略 `q`（或 `q` 去空白后为空）时按项目更新时间倒序浏览。项目级命中即可返回项目卡片；`matched_files` 可以为空。

| 参数 | 说明 |
| --- | --- |
| `q` | 可选，≤2048 字符；混合检索查询词。 |
| `search_mode` | `hybrid`（默认）/ `keyword` / `semantic`；仅在 `q` 生效时使用。 |
| `connector_id` | 可选，UUID，按来源连接器精确过滤。 |
| `tags` | 可选，≤128 项，每项 1..64 字符；AND 过滤，重复值去重。 |
| `classification` | 可选，`L1`/`L2`。 |
| `project_name` | 可选，1..200 字符，精确匹配。 |
| `path` | 可选，1..4096 字符，包含匹配。 |
| `updated_from` / `updated_to` | 可选，RFC 3339；同时提供时要求前者不晚于后者。 |
| `access_status` | 可选，`owner`/`direct`/`granted`/`pending`/`requestable`。 |
| `top_k` | 默认 10，范围 1..200；`page=1` 时映射为 `top_k`。 |
| `page` | 默认 1，≥1；`page>=2` 时与 `top_k` 一起映射为 `page`/`page_size`。 |

不接受的参数：`rrf_k`、`candidate_k`、`semantic_min_score`、`metadata_min_score`、`lexical_weight`、`metadata_weight`、`semantic_weight`、`page_size` 等诊断/底层参数；传入即 `mcp.invalid_arguments`。

输出关键字段：`items[]`（`project_id`、`project_name`、`project_summary`、`tags`、`owner`、`connector_id`、`connector_online`、`updated_at`、`project_max_classification`、`access_summary`、`matched_files[]`）、`page`、`page_size`、`total`。`matched_files[]` 保留 `file_id`、`path`、`summary`、`content_hash`、`classification`、`discoverability`、`snippet`、`access_status`、`updated_at`、`matched_by`。

示例参数（合成数据）：

```json
{
  "q": "招聘 面试题",
  "search_mode": "hybrid",
  "tags": ["招聘"],
  "access_status": "requestable",
  "top_k": 5
}
```

## `feedstock_get_project`

按 `project_id` 返回当前用户可见的项目详情与可见文件列表。

| 参数 | 说明 |
| --- | --- |
| `project_id` | 必填，UUID。 |

输出关键字段：项目级 `project_id`、`project_name`、`project_summary`、`tags`、`owner`、`connector_id`、`connector_online`、`discoverability`、`project_max_classification`、`updated_at`；`files[]` 保留 `file_id`、`path`、`summary`、`content_hash`、`classification`、`discoverability`、`access_status`、`updated_at`。不返回原文。

项目或文件不可见/不存在时返回 `resource.not_found`（不泄露存在性）；`hidden` 资源对非所有者/管理员不可见。`files` 只包含当前用户可见文件，不能据此推断被隐藏文件是否存在。

## `feedstock_request_access`

以当前 PAT 所属用户身份提交访问申请；受益人固定为当前用户，不提供代他人申请、审批/拒绝/撤销或 `manage_grants`。

| 参数 | 说明 |
| --- | --- |
| `resource_type` | 必填，`project` 或 `file`。 |
| `resource_id` | 必填，UUID；与 `resource_type` 对应。 |
| `action` | 必填，仅 `view` 或 `fetch_raw`。 |
| `purpose` | 必填，1..1024 字符，去空白后非空；写清业务用途供所有者审批。 |
| `expires_in_days` | 可选，1..3650；省略由中心按默认 90 天处理；最终是否批准与有效期由中心/所有者决定。 |

动作语义（业务规则见仓库 `docs/current.md` 第 3、8 节）：

- `view`：查看描述符与搜索结果；用于开放 `restricted` 资源的可见性。
- `fetch_raw`：获取原文，自动包含 `view`；仅针对 L2 原文（普通申请通常 `pending`，需所有者批准）；L1 原文通过可见性检查后可直接取，无需申请密级授权。

输出关键字段：`grant_id`、`resources`（1 项）、`subject`（固定为当前用户）、`action`、`state`、`purpose`、`created_at`、可选 `expires_at`、`decided_at`、`decided_by`。`state` 常见 `pending`/`active`，也可能因中心规则出现拒绝/撤回/过期；只有 `active` 授权产生访问权，`pending` 不产生访问权。

常见错误：`resource.not_found`（不可见/不存在）、`access.denied`、`validation.failed`（如所有者为自己申请、参数不合法、混合密级）、`grant.*`、`auth.password_change_required`、`mcp.invalid_arguments`。

示例参数（合成数据）：

```json
{
  "resource_type": "file",
  "resource_id": "9c8b7a65-4321-4fed-8cba-0123456789ab",
  "action": "fetch_raw",
  "purpose": "用于年度经营分析。",
  "expires_in_days": 30
}
```

## `feedstock_download_file`

向中心申请 `file_id` 的一次性 ticket，再直连连接器下载单个完整文件，保存到 MCP 启动时配置的下载目录；MCP 负责安全文件名归一化、临时文件、流式 SHA-256 校验与原子重命名。必须同时提供 `project_id`，因为中心没有按 `file_id` 查询描述符的接口，详情快照用于结果中的路径、密级、可见性与访问状态。

| 参数 | 说明 |
| --- | --- |
| `file_id` | 必填，UUID；必须是 `project_id` 的可见文件。 |
| `project_id` | 必填，UUID；文件所属项目。 |

不接受自定义目标文件名/路径、URL、ticket 或 PAT 参数。输出关键字段：`file_id`、`project_id`、`project_name`、`connector_id`、`owner`、`path`、`content_hash`、`bytes`、`filename`、`saved_path`、`classification`、`discoverability`、`access_status`、`updated_at`、`connector_online`。`content_hash` 与实际落盘字节的 SHA-256、`ticket.file_hash` 一致；`path`/`classification` 等来自详情快照，若两次读取间更新版本，以 `content_hash` 与实际校验值为准。

下载相关错误（契约第 5.6、6.4 节）：

| code | 含义与处理 |
| --- | --- |
| `connector.offline` | 中心签发 ticket 前即判定连接器离线；等连接器在线后重试，不绕过。 |
| `mcp.connector_unreachable` | 直连连接器失败或 TLS 校验失败；检查网络/信任锚后重试，不关闭 TLS。 |
| `mcp.download_hash_mismatch` | 响应头 hash 或实际字节 SHA-256 不匹配；MCP 不保留半成品；不使用目标文件，确认后最多重下一次。 |
| `mcp.download_path_invalid` | 连接器文件名不安全或目标路径越界；不要改用自定义路径，报告并检查连接器响应。 |
| `mcp.download_too_large` | 超过 MCP `--max-download-bytes`（默认 1 GiB）；报告限制，不绕过上限。 |
| `mcp.download_incomplete` | 读取中断/超时或字节数不足；重试下载；不信任不完整文件。 |
| `mcp.download_write_failed` | 临时文件/权限/重命名/磁盘失败；检查下载目录（POSIX 需 `0700`）与空间；不自行指定目录。 |
| `mcp.center_unreachable` / `mcp.center_invalid_response` | 中心不可达或响应非法；确认中心/网络/TLS/CA 后重试。 |
| `resource.not_found` / `access.denied` | 资源不可见或当前用户无权限；回到第 2/3 步确认状态与授权；不绕过。 |
| `ticket.expired` / `ticket.used` | ticket 单次、短期有效；MCP 每次调用申请新 ticket；若出现可按下载失败重试一次，不重复核销。 |

示例参数（合成数据）：

```json
{
  "file_id": "9c8b7a65-4321-4fed-8cba-0123456789ab",
  "project_id": "0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01"
}
```

## 结果溯源字段对照

| 语义 | 字段 | 出现位置 |
| --- | --- | --- |
| 来源连接器 | `connector_id` | 检索卡片、详情、下载结果 |
| 定位 | `path`、`file_id`、`project_id` | 检索 `matched_files`、详情、下载结果 |
| 版本/完整性 | `content_hash`、`bytes` | 检索 `matched_files`、详情、下载结果（实际校验值） |
| 时效/在线 | `updated_at`、`connector_online` | 项目卡片、详情、下载结果 |
| 策略/访问 | `classification`、`discoverability`、`access_status`；项目级 `project_max_classification`、`access_summary` | 检索卡片与匹配文件、详情、下载结果 |

若结果缺少上述任一字段，不作为可交付的溯源结果；报告缺失项，不自行补造。

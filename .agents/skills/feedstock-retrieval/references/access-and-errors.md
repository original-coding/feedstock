# 访问状态与错误处理

权限、可见性、密级、审批与取数由中心与连接器裁决；本页只解释如何根据工具结果与错误码决定下一步。契约依据见 [MCP 契约](../../../../spec/mcp/README.md)、[工具速查](tool-reference.md)、[errors.json](../../../../spec/mcp/errors.json)，业务规则见仓库 `docs/current.md` 第 3、8、9 节。

## 访问状态（`access_status`）

`feedstock_search_projects` 的 `matched_files[].access_status` 与 `feedstock_get_project` 的 `files[].access_status` 取值：

| 状态 | 含义 | 下一步 |
| --- | --- | --- |
| `owner` | 当前用户是资源所有者 | 可直接取数（含 L2 与 hidden 自有文件）；仍需 `connector_online=true`。 |
| `direct` | L1 且通过可见性检查，可直接取原文 | 可直接下载；无需申请。 |
| `granted` | 已有有效授权（含 L2 `fetch_raw`） | 可直接下载；注意授权有效期与 `connector_online`。 |
| `pending` | 已有待审批申请 | 等待资源所有者审批；`pending` 不产生访问权，不重复申请或绕过。 |
| `requestable` | 当前用户可申请 | 按所需动作调用 `feedstock_request_access`（L2 原文用 `fetch_raw`；受限资源仅需查看描述符用 `view`）。 |

项目卡片的 `access_summary`：`direct`（可直接获取）/ `partial`（部分可获取）/ `requestable`（需申请）。项目汇总不代表每个文件都可取；以文件级 `access_status` 为准。

不可见场景：

- `restricted`：仅所有者、系统管理员和持有有效 `view`/`fetch_raw` 授权的人可见；无授权时不出现在检索与详情中。
- `hidden`：除所有者/管理员外不可见，且对任何密级都阻断非所有者取数；不能通过申请解除隐藏，只能由所有者/管理员恢复可见。
- `resource.not_found`：统一表示“不存在或对调用方不可见”；不得据此判断资源是否存在，不枚举或猜测 ID。
- L1 原文：通过可见性检查后即可取；`restricted` 的 L1 文件若只有 `view` 授权，可见后可直接取原文；若需限制原文，应由所有者使用 L2。
- L2 原文：必须存在有效 `fetch_raw` 授权（或为所有者）；`view` 只开放描述符，不授予原文。

## 申请动作与授权状态

- `view`：查看描述符与搜索结果；用于开放 `restricted` 资源的可见性。
- `fetch_raw`：获取原文，自动包含 `view`；仅适用于 L2 原文（对 L1 提交 `fetch_raw` 会被中心拒绝），普通申请通常为 `pending`，由所有者批准后生效。L1 原文无需密级授权，通过可见性检查后即可取。
- 优先按文件申请；项目级申请只适合需要项目内全部文件且文件密级一致的场景（混合密级需按文件或按密级拆开）。只申请真正需要的文件，不批量囤积授权。
- 申请结果 `state`：

| 状态 | 含义 | 下一步 |
| --- | --- | --- |
| `pending` | 等待所有者审批（待审批默认 7 天过期） | 告知用户等待；稍后重新调用 `feedstock_get_project` 看 `access_status` 是否变为 `granted`；不要重复提交或催促式绕过。 |
| `active` | 授权已生效（可能由中心规则直接生效） | 重新查看详情确认 `access_status` 后下载；记录 `grant_id`/`expires_at`。 |
| `rejected` | 所有者拒绝 | 停止；说明拒绝与原因（若有）；仅业务仍需要且与所有者确认后重新申请。 |
| `revoked` | 申请/授权被撤回 | 停止；不继续取数；需要时与所有者确认后重新申请。 |
| `expired` | 待审批或授权过期 | 停止；需要时重新申请；不尝试使用过期授权。 |

- 普通用户只能为自己申请；`manage_grants`、他人或用户组作为受益人不在本 MCP 范围，也不应通过其他入口绕过。
- 中心对 L2 待审批授权默认 7 天过期，生效授权默认 90 天有效（可在申请时指定期限）；到期自动失效。授权被撤销、文件变 hidden 或用户停用后立即不能取数。

## 失败与重试矩阵

| 阶段/现象 | 稳定 code 或结果 | 处理 |
| --- | --- | --- |
| 申请待审批 | `state:"pending"` / `access_status:"pending"` | 等待所有者审批；可继续查看描述符（若可见）；未获批前不下载原文、不重复申请。 |
| 申请被拒绝/撤回/过期 | `state:"rejected"` / `revoked` / `expired`；`grant.invalid_state`、`grant.expired` | 停止；向用户说明；确认业务必要性并与所有者沟通后再申请；不绕过。 |
| 资源不可见或不存在 | `resource.not_found` | 不推断存在性、不枚举 ID；报告不可见；请所有者/管理员确认或授予可见性；`hidden` 只能由所有者/管理员恢复。 |
| 无所需动作权限 | `access.denied` | 回到详情确认 `access_status`、密级与授权动作（`view` 与 `fetch_raw` 不同）；提交正确申请或请所有者处理；不绕过。 |
| 参数不合法 | `mcp.invalid_arguments`、`validation.failed` | 按提示修正 UUID、必填字段、范围、未知字段或 `purpose`；不要发送诊断参数、角色或身份字段。 |
| 尚未改密 | `auth.password_change_required` | 请用户先完成改密，再重试；不要绕过或换用他人 PAT。 |
| PAT/会话问题 | `auth.token_invalid`、`auth.token_expired`、`auth.login_required`、`auth.account_disabled` | 请用户更新/续期 PAT 或联系管理员；不借用、共享或硬编码 PAT。 |
| 连接器离线 | `connector.offline`、`connector_online:false` | 可继续检索、查看描述符和申请授权；不能取数；待连接器恢复在线后重新下载；不要求绕过。 |
| 直连连接器失败或 TLS 失败 | `mcp.connector_unreachable` | 检查网络、防火墙、连接器地址与 CA 信任；确认 MCP 的 `--ca-file`/系统信任配置；重试；不关闭 TLS 校验、不自行拼取数 URL。 |
| 中心不可达/响应非法 | `mcp.center_unreachable`、`mcp.center_invalid_response`、`service.unavailable` | 检查中心服务、网络、TLS/CA 与时间；稍后重试；不把非 problem 响应当成功。 |
| 下载 hash 不一致 | `mcp.download_hash_mismatch` | 不使用目标文件（MCP 不保留半成品）；确认文件是否被更新、连接器/网络是否异常；必要时重下一次并复验；仍失败则报告完整性异常。 |
| 本地复核 hash 不一致 | 本地 SHA-256 ≠ 结果 `content_hash` | 隔离/删除本地副本；重新下载一次并复验；仍不一致则报告本地存储或传输完整性问题，不交付该文件。 |
| 文件超过上限 | `mcp.download_too_large` | 报告 MCP `--max-download-bytes` 限制（默认 1 GiB）；由部署方调整配置或改用其他合规方式；不绕过上限。 |
| 下载不完整/超时 | `mcp.download_incomplete` | 重试下载；不信任不完整内容；持续失败则检查连接器与网络并报告。 |
| 文件名/路径不安全 | `mcp.download_path_invalid` | 不自定义目标路径或文件名；报告连接器响应异常；检查连接器版本与响应头。 |
| 写盘失败 | `mcp.download_write_failed` | 检查 MCP 下载目录权限（POSIX `0700`）、磁盘空间与目标是否为普通文件；修复后重试；不自行指定目录。 |
| ticket 问题 | `ticket.expired`、`ticket.used`、`ticket.invalid` | ticket 短期且单次有效；MCP 每次下载重新申请 ticket；若透出此类错误，确认状态后重新调用下载一次，不重复使用旧 ticket。 |
| 资源在下载前更新版本 | 详情 `content_hash` ≠ 下载结果 `content_hash` | 以结果 `content_hash`、`bytes` 与实际校验值为准；报告版本变化与 `updated_at`，不要按旧 hash 判失败。 |
| 项目或文件在过程中被隐藏/移除 | `resource.not_found`、`access.denied` 或详情不再列出 | 停止取数；重新查看详情确认当前状态；报告变化；不绕过可见性。 |

## 重试原则

- 只对可恢复的瞬时问题重试：网络/TLS 连接失败、`service.unavailable`、连接器刚恢复在线、ticket 过期/已用；重试次数保持克制（例如同一操作最多 1–2 次），不要把失败循环成刷请求。
- 对确定性结果不重试：`pending`、`rejected`、`revoked`、`expired`、`access.denied`、`resource.not_found`（在状态未变时）、`mcp.invalid_arguments`、`mcp.download_path_invalid`；需要改变权限、状态或参数后再行动。
- 不对已校验失败的文件做“先使用再说”；不以 `curl`/直连连接器/关闭 TLS/借用管理员账号等方式绕过 MCP、中心或连接器校验。
- 每次失败在报告或操作记录中保留 `code`、`request_id` 与脱敏后的现象；不粘贴 PAT、ticket、原文或完整响应体。

## 下载后独立校验

MCP 已在落盘前校验 SHA-256 并原子替换；调用方仍应对 `saved_path` 做一次独立校验：

```bash
# Linux / WSL
sha256sum "<saved_path>"
# macOS（无 sha256sum 时）
shasum -a 256 "<saved_path>"
```

```powershell
# Windows PowerShell：Get-FileHash 默认大写，转小写
(Get-FileHash -Algorithm SHA256 "<saved_path>").Hash.ToLower()
```

结果必须等于下载结果中的 `content_hash`；再与下载前详情中的 `content_hash` 对比以识别版本变化。报告模板见[报告模板](../assets/report-template.md)。

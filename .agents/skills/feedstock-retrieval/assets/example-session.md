# 示例会话：从检索到下载与报告

以下为合成走查（项目、ID、路径与摘要均为示例），用于串联 `feedstock-retrieval` 的工作流；不代表真实业务数据。工具参数与结果字段以 [MCP 契约](../../../../spec/mcp/README.md) 为准。

## 1. 检索

调用 `feedstock_search_projects`：

```json
{
  "q": "年度 经营 报告",
  "search_mode": "hybrid",
  "tags": ["年度报告"],
  "top_k": 5
}
```

返回项目卡片（节选）：`project_id=0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01`，`project_name=2026 年度经营分析`，`connector_online=true`，`access_summary=partial`，`matched_files[0].file_id=9c8b7a65-4321-4fed-8cba-0123456789ab`，`access_status=granted`（若为 `requestable` 则进入第 3 步）。

## 2. 查看详情与访问状态

调用 `feedstock_get_project`（`project_id=0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01`）：

- 项目：`owner` 为所有者，`project_max_classification=L2`，`discoverability=public`，`connector_online=true`。
- 文件 `reports/2026/annual-summary.pdf`：`file_id=9c8b7a65-4321-4fed-8cba-0123456789ab`，`content_hash=6db23940dd6bb612ae795b188cb2542a5c6eca991ba35e467f7f66d088f0aaa7`，`classification=L2`，`access_status=requestable`。

结论：需要 L2 原文，当前为 `requestable`，申请 `fetch_raw`。

## 3. 申请授权

调用 `feedstock_request_access`：

```json
{
  "resource_type": "file",
  "resource_id": "9c8b7a65-4321-4fed-8cba-0123456789ab",
  "action": "fetch_raw",
  "purpose": "用于年度经营分析。",
  "expires_in_days": 30
}
```

返回 `grant_id=4d5e6f70-8a9b-4c1d-9e2f-3a4b5c6d7e8f`，`state=pending`，`subject` 为当前用户固定为 `type:"user"`，`action:"fetch_raw"`，`expires_at` 为待审批过期时间。

此时向用户报告：申请已提交，等待资源所有者审批；`pending` 不产生访问权，不下载原文。稍后重新调用 `feedstock_get_project`，若 `access_status` 变为 `granted` 再继续；若申请被拒绝/撤回/过期，停止并说明。

## 4. 下载并校验

授权生效后，调用 `feedstock_download_file`：

```json
{
  "file_id": "9c8b7a65-4321-4fed-8cba-0123456789ab",
  "project_id": "0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01"
}
```

结果（节选）：`saved_path=<download-dir>/annual-summary.pdf`，`bytes=31`，`filename=annual-summary.pdf`，`content_hash=6db23940...`，`path=reports/2026/annual-summary.pdf`，`classification=L2`，`discoverability=public`，`access_status=granted`，`updated_at=2026-12-18T08:25:00Z`，`connector_online=true`，`request_id=6f4d2051-...`。

独立复核本地文件 SHA-256，必须等于结果中的 `content_hash`；再与下载前详情对比。若 hash 不一致，见下方失败分支。

## 5. 报告

按[报告模板](report-template.md)交付：项目/文件/连接器/路径/`saved_path`/`bytes`、`content_hash` 与本地复核结果、`updated_at`、`classification`/`discoverability`/`access_status`、授权 `grant_id`/有效期、`request_id` 与任何访问限制。

## 失败分支

- **申请待审批**：`state=pending` → 等待所有者审批；不重复申请、不绕过。
- **被拒绝/撤回/过期**：`state=rejected|revoked|expired` → 停止，说明结论；业务仍需且与所有者确认后再申请。
- **资源不可见**：详情或下载返回 `resource.not_found`、项目为 `restricted`/`hidden` → 不推断存在性、不枚举 ID；请所有者处理可见性/授权。
- **连接器离线**：`connector_online=false` 或 `connector.offline` → 仍可查看/申请，等连接器恢复在线后重试下载。
- **hash 失败**：`mcp.download_hash_mismatch` 或本地复核不一致 → 不使用目标文件；检查状态后最多重下一次并复验；仍失败则报告完整性异常。
- **连接器不可达/TLS 失败**：`mcp.connector_unreachable` → 检查网络与 CA 信任后重试；不关闭 TLS、不自行拼接取数地址。
- **文件在两次读取间更新**：下载结果 `content_hash` 与详情不同 → 以结果与实际校验值为准，在报告中说明版本变化。
- **超过大小上限/不完整/写盘失败**：`mcp.download_too_large` / `mcp.download_incomplete` / `mcp.download_write_failed` → 不绕过，检查限额、网络、下载目录权限（POSIX `0700`）与空间后重试或报告。

# 数据获取报告（模板）

> 由 `feedstock-retrieval` 生成的合成模板。填写真实调用结果；删除未使用的占位行。报告只含元数据、来源与校验结论，不含原文、PAT、ticket 或未脱敏个人信息。

## 请求摘要

- 时间：`<YYYY-MM-DDTHH:MM:SSZ>`
- 用户目标或查询：`<目标/查询词>`
- 使用工具与关键参数：`<feedstock_search_projects / feedstock_get_project / feedstock_request_access / feedstock_download_file 及关键参数>`
- `request_id`：`<最近一次关键调用的 request_id>`

## 来源与定位

| 字段 | 值 |
| --- | --- |
| 项目 | `<project_name>`（`project_id=<uuid>`） |
| 文件 | `<path>`（`file_id=<uuid>`） |
| 连接器 | `connector_id=<uuid>`；`connector_online=<true/false>` |
| 所有者 | `<owner.display_name>`（`user_id=<uuid>`） |
| 本地保存 | `<saved_path>`（`filename=<filename>`，`bytes=<N>`） |

## 完整性与版本

- 内容 hash（下载结果）：`<content_hash>`
- 本地复核 SHA-256：`<local_sha256>`；结论：`<一致 / 不一致>`
- 下载前详情 hash：`<detail_content_hash>`；结论：`<一致 / 版本在两次读取之间更新>`
- 更新时间：`<updated_at>`
- 说明：`<若版本变化或校验异常，写清前后 hash 与处理；否则写“无异常”>`

## 访问与时效

| 字段 | 值 |
| --- | --- |
| 密级 | `<classification>` |
| discoverability | `<discoverability>` |
| 访问状态 | `<access_status>` |
| 授权 | `grant_id=<uuid 或 N/A>`；`state=<pending/active/...>`；`expires_at=<... 或 N/A>` |
| 连接器在线 | `<connector_online>`；`updated_at=<项目/文件更新时间>` |

访问限制与下一步：

- `pending`：等待资源所有者审批；未获批前不能取原文。
- `rejected` / `revoked` / `expired`：授权未生效；按需与所有者确认后重新申请。
- 连接器离线：可检索与申请授权，取数需等连接器恢复在线。
- 不可见（`resource.not_found` / `restricted` / `hidden`）：不推断存在性；请所有者/管理员确认可见性或授权。
- 其他异常：`<错误 code + request_id + 脱敏现象>`。

## 交付结论

- 状态：`<已下载并校验 / 待审批 / 被拒绝或不可见 / 连接器离线 / 校验失败 / 其他>`
- 已交付文件：`<saved_path 或 N/A>`
- 后续建议：`<下一步动作或无需动作>`

## 合规检查

- [ ] 未在报告、日志或文件名中写入原文、PAT、ticket 或未脱敏个人信息。
- [ ] 未绕过服务端权限、连接器在线要求或 SHA-256 校验。
- [ ] 报告含来源、路径、hash、时效、访问状态与请求 ID；缺失字段已说明。

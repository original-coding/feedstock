# MCP 表面：独立 agent 侧进程与直连取数

> 状态：已被 [ADR-0013](0013-connector-hosted-local-mcp.md) 取代（2026-12-23）· 原接受日期 2026-12-18
> 说明：本文是历史决策记录。当前实现为连接器内嵌本地 MCP（5 工具：3 个中心工具 + 只读接入指南/工作根）与宿主机 agent CLI 的接入/下载，以 [ADR-0016](0016-agent-cli-and-mcp-ingest-guide.md)（取代 [ADR-0013](0013-connector-hosted-local-mcp.md) 的三工具/旧下载决策）与 [spec/mcp/README.md](../../spec/mcp/README.md) 为准；本文中的独立进程、stdio、共享 HTTP 部署、四工具与 `feedstock_download_file` 均不再实现。
> 契约：[spec/mcp/README.md](../../spec/mcp/README.md) · 业务规则：[docs/current.md](../current.md) · 相关决策：[ADR-0005](0005-fetch-audit-and-connector-credentials.md) · [ADR-0007](0007-mvp-deployment-and-verification-scope.md)

**决策**

1. **独立 agent 侧进程**：MCP 由独立进程 `feedstock-mcp` 提供，不内嵌中心，不直连数据库，不在 MCP 内复制检索、可见性、L2 授权、审批或 ticket 逻辑。所有操作只调用现有中心 HTTP API 与连接器取数接口；MCP 只做协议适配、参数映射、结果封装与下载落盘。实现基线为仓库根模块的 Go 单文件二进制（标准库优先）。
2. **中心不代理原文**：下载必须由 MCP 向中心申请一次性 ticket，再直连中心返回的 `connector_url`，在调用方配置的目录落盘并校验 SHA-256。中心只签发 ticket 并由连接器核销，不接收、不缓存、不转发文件字节；MCP 不把原文或 PAT 发给连接器。
3. **两种传输形态**：支持本地 MCP 客户端启动的 stdio 与受信网络内的 Streamable HTTP。stdio 的 PAT 来自环境变量或文件，不放在命令行参数；HTTP 的每个请求使用 `Authorization: Bearer <PAT>`，通过中心 `/auth/me` 验证身份。HTTP 端点固定为 `POST /mcp`，无会话、无 SSE、无服务端发起请求；`GET`/`DELETE` 返回 `405`，仅回单个 JSON 响应。
4. **TLS 与监听边界**：默认只监听回环 `127.0.0.1:8765`；非回环监听必须由 MCP 直接提供 TLS 证书与私钥。出站连接（中心与连接器）一律 HTTPS 并校验证书链与主机名，默认使用系统信任根；设置 `--ca-file` 时只信任该 CA。CA 文件由部署方从中心公开 CA 下载接口获取并核对指纹后显式提供（或使用系统信任），MCP 不自动下载/信任 CA，也不修改系统信任库。不提供跳过 TLS 校验的开关或默认回退；不信任转发头；不读取代理环境变量。`Origin` 只在显式允许列表中通过，不实现浏览器 CORS。
5. **协议版本与能力**：按初始化握手时代的 MCP 修订实现，支持 `2025-11-25`（默认）与 `2025-06-18`，通过 `initialize` 协商；不实现 `2026-07-28` 的逐请求元数据、`server/discover`、`resultType` 与 `subscriptions/listen`。服务端只声明 `tools` 能力（`listChanged:false`），工具集合随二进制版本固定、无分页、无变更通知；不使用 sampling、elicitation、roots、tasks、logging 或 progress。
6. **工具边界**：只提供 `feedstock_search_projects`、`feedstock_get_project`、`feedstock_request_access`、`feedstock_download_file` 四个工具。不做数据治理 MCP（接入、快照更新、描述符修改、连接器/用户管理）、不做检索 CLI、不提供审批/拒绝/撤销/`manage_grants`、不代他人申请、不接受客户端自报角色/权限/身份；`feedstock_request_access` 的受益人固定为当前 PAT 用户。不新增中心 API、权限、角色或审计动作；中心与连接器错误码原样透传，MCP 本地失败使用独立的 `mcp.*` 错误码。
7. **溯源与请求关联**：结果保留连接器、路径、hash、更新时间/在线状态、密级、可见性与访问状态，不以摘要文本替代；所有成功结果与工具错误携带 `request_id`，并作为 `X-Request-Id` 透传到中心与连接器。下载要求同时提供 `file_id` 与 `project_id`，因为中心没有按 `file_id` 查询描述符的接口；项目详情用于结果中的路径、密级、可见性与访问状态，ticket 与实际字节摘要作为内容 hash 的最终依据。
8. **下载安全**：下载目录必须显式配置且由 MCP 校验/创建为 `0700`；文件名从连接器 `Content-Disposition` 与中心路径安全归一化，目录穿越尝试直接失败或被限制在目录内；写入使用唯一临时文件、流式 SHA-256 校验、`0600` 权限与同目录原子重命名；任何失败都清理临时文件且不覆盖既有目标；限制最大下载字节数与超时；临时文件与原文不得进入日志、错误或结果。
9. **最小披露**：stdio 的 stdout 只写协议消息，日志只写 stderr；日志、错误与工具结果不包含 PAT、ticket、连接器凭据、原文、查询词、用途或请求体。ticket 只在内存与发往连接器的 `Authorization` 头中出现。

**后果**

- 本 ADR 在 ADR-0007 的 MVP 范围之外新增独立的 agent 接入表面；中心部署、数据模型与权限模型不变，MCP 作为独立组件交付。
- 共享 HTTP 模式下，文件落在 MCP 服务主机的下载目录，调用方需能访问该目录；远程文件交付与多租户隔离不在本表面范围，受信网络内的共享部署仍需配合文件系统权限与部署隔离。
- HTTP 模式的每个请求（包括 `initialize` 与 `tools/list`）依赖中心 `/auth/me` 验证 PAT；中心不可用时 HTTP 入口不可用。stdio 的初始化与工具列表可离线完成，工具调用时由中心裁决鉴权。
- 不支持 `2026-07-28` 无握手修订；仅支持该修订的 MCP 客户端不能直接接入本表面，需要支持初始化握手的客户端或后续契约版本。
- 不提供取消、进度通知、会话、任务或服务端推送；长时间下载是同步工具调用，受固定总超时与最大字节数约束。
- 下载结果中的 `path`/`classification`/`discoverability`/`access_status`/`updated_at`/`connector_online` 是项目详情读取时的快照；`content_hash` 与 `bytes` 以 ticket 和实际校验值为准，并发更新窗口内的最终版本由 ticket 与审计记录约束。
- MCP 是独立于中心 MVP 部署与权限模型的 agent 接入表面：中心仍按现有角色、授权、审批、ticket 与审计规则运行，MCP 只增加协议适配与下载落盘。

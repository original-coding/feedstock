---
name: feedstock-retrieval
description: 通过 feedstock MCP 发现、申请并下载数据时使用：先用 feedstock_search_projects 检索项目，再用 feedstock_get_project 查看项目详情、可见文件与访问状态；需要权限时用 feedstock_request_access 申请 view/fetch_raw 并处理待审批或拒绝；获批后用 feedstock_download_file 下载并校验 SHA-256 哈希，最后报告来源、时效与访问限制。当用户要查找 feedstock 中的数据、确认能否访问/下载、申请授权、读取原文或核对已下载文件 hash 时使用；不用于数据接入或更新（用 feedstock-data-governance）。
---

# feedstock 检索、授权申请与下载

本技能通过 feedstock MCP 工具检索、查看项目详情、申请访问授权、下载并校验原文。MCP 只做协议适配与下载落盘；检索、可见性、L2 授权、审批与 ticket 由服务端裁决。工具名、参数、结果字段与错误码以 [MCP 契约](../../../spec/mcp/README.md) 为准；仓库中的 `spec/mcp/tools.json` 提供机器可读镜像；本技能不复制 schema，只给执行顺序、示例与失败处理。

**贯穿全部步骤的硬约束**

- 身份是当前 MCP 配置的 PAT 所属用户；不代他人申请、不请求 `manage_grants`、不接受或伪造角色/权限/身份声明。
- 先检索、看访问状态，再按状态申请或下载；`pending` 状态不产生访问权，未获批前不反复提交或尝试绕过。
- 下载必须同时提供 `project_id` 与 `file_id`；只调用 `feedstock_download_file` 落盘，不自行拼连接器地址，不绕过 MCP 的 SHA-256 校验与路径安全规则。
- 报告保留来源、路径、hash、更新时间/在线状态、密级/可见性与访问状态；不把原文、PAT、ticket 或未脱敏信息写入日志、文件或报告。
- 服务端返回 `resource.not_found` 时不推断资源是否存在，不枚举 ID；`hidden` 资源不能通过授权解除隐藏。

## 技能位置与配置（跟随连接器安装目录）

本技能随连接器安装包安装到 `<连接器安装目录>/skills/feedstock-retrieval/`。本技能只调用 MCP 工具，不自行读取或保存配置：中心 URL、PAT、CA 与下载目录由 MCP 客户端配置（参数或环境变量）提供。

- 若 MCP 与连接器安装在同一主机，可从安装目录参考中心地址与 PAT 文件：`<安装目录>/data/connector.json` 的 `center_url`、`<安装目录>/data/secrets/pat.txt`；不要把 PAT 复制到技能、仓库、日志或报告。
- 外部通过技能目录符号链接使用时，可从技能真实路径定位安装目录：

  ```bash
  SKILL_REAL="$(readlink -f "<本技能 SKILL.md 的绝对路径>")"
  CONNECTOR_HOME="$(cd "$(dirname "$SKILL_REAL")/../.." && pwd -P)"
  ```

- MCP 客户端配置由调用方维护，不随连接器包自动改写；连接器升级不会修改已写入的 MCP 配置。

## 资源入口

- [MCP 契约](../../../spec/mcp/README.md)：工具名/参数/结果/错误映射的权威定义；[请求/结果示例](../../../spec/mcp/examples/) 为 JSON-RPC 示例；仓库中的 `spec/mcp/tools.json` 为机器可读镜像。
- [工具速查](references/tool-reference.md)：四个工具的关键参数、默认值、结果字段与调用示例。
- [访问状态与错误处理](references/access-and-errors.md)：申请、待审批、拒绝、连接器离线与 hash 失败的处理矩阵。
- [示例会话](assets/example-session.md)：从检索到下载、校验与报告的合成走查（不含真实数据）。
- [报告模板](assets/report-template.md)：交付给用户的来源、时效、访问限制与校验结果。
- 业务规则（权限、密级、审批、取数）：仓库 `docs/current.md`；MCP 启动、认证与 CA 配置见 MCP 契约第 3 节。

## 工作流

按顺序执行；每一步的“完成条件”满足后再进入下一步。用户只要求查找或确认能否访问时，可停在第 2 或第 3 步并报告状态。

### 1. 检索候选项目（`feedstock_search_projects`）

- 优先用 `q` 搜索：`search_mode` 默认 `hybrid`；需要精确词面时用 `keyword`，只做语义时用 `semantic`。可加精确过滤：`tags`、`project_name`、`path`、`classification`、`access_status`、`connector_id`、`updated_from`/`updated_to`。
- 分页：`top_k` 默认 10、范围 1..200；`page` 从 1 开始；`page>=2` 时 `top_k` 映射为 `page_size`。不传 `rrf_k`、`candidate_k`、权重或 `page_size` 等诊断参数（会被拒绝）。
- 阅读项目卡片：`project_id`、`project_name`、`connector_online`、`updated_at`、`owner`、`access_summary`、`matched_files`（`file_id`、`path`、`content_hash`、`classification`、`discoverability`、`access_status`、`snippet`）。
- 无结果时先放宽：去掉过滤、换同义/别名、省略 `q` 按更新时间浏览；仍无结果则如实报告，不猜 ID。

完成条件：得到候选项目/文件清单，记录 `project_id`、`file_id`（若有）、`access_status` 与 `connector_online`；能说明选中的候选与查询依据。

### 2. 查看详情与访问状态（`feedstock_get_project`）

- 用 `project_id` 查看项目详情：项目级保留 `owner`、`project_max_classification`、`discoverability`、`updated_at`、`connector_online`；`files` 是当前用户可见文件，逐项保留 `file_id`、`path`、`summary`、`content_hash`、`classification`、`discoverability`、`access_status`、`updated_at`。
- 判断访问状态：`owner`（自己的资源）、`direct`（L1 且可见）、`granted`（已有有效授权，含 L2）可继续取数；`requestable` 需要申请；`pending` 等待审批。
- 不可见资源：项目/文件不在结果中、详情返回 `resource.not_found`，或用户只知道一个受限资源 ID。`resource.not_found` 同时覆盖“不存在”和“不可见”，不得据此推断存在性；`restricted` 需要 `view` 或 `fetch_raw` 授权，`hidden` 只能由所有者/管理员恢复可见，不能通过申请解除。
- 确定需要的文件、动作与范围：只要原文则目标是 `fetch_raw`；只需让受限资源描述符可见时是 `view`。优先按文件申请；项目级申请仅适合需要项目内全部文件且文件密级一致的情况（混合密级按文件或按密级拆开）。

完成条件：已记录目标 `project_id`/`file_id`、当前 `access_status`、所需动作（`fetch_raw` 或 `view`）、`connector_online`，并判断是“可直接下载”“需申请”还是“不可见/需所有者先处理”。

### 3. 需要时申请授权（`feedstock_request_access`）

- 仅当目标为 `requestable`（或受限资源需要先开放可见性）时调用；受益人固定为当前 PAT 用户。
- 参数：`resource_type`（`project`/`file`）、`resource_id`、`action`（仅 `view`/`fetch_raw`）、`purpose`（1..1024 字符，去空白后非空，写清业务用途，供所有者审批）、可选 `expires_in_days`（1..3650；省略按中心默认 90 天）。
- 选择动作：`public` + L2 文件申请文件级 `fetch_raw`；`restricted` 且需要原文的 L2 文件申请 `fetch_raw`（当前规则下 `fetch_raw` 包含 `view`，使受限资源可见）；`restricted` 的 L1 文件只需 `view`，获批后原文为 `direct`；只查看受限描述符则申请 `view`。
- 结果记录：`grant_id`、`resources`、`subject`、`action`、`state`、`purpose`、`created_at`、`expires_at`。`pending` 表示等待资源所有者审批，不产生访问权；`active` 可继续；`rejected`/`revoked`/`expired` 需停止并按错误处理矩阵报告。
- 不要通过管理员、共享账号、他人 PAT 或任何“加快审批”的方式绕过；不要重复提交同一申请刷状态；所有者拒绝或申请过期后，仅在业务仍需且与所有者确认后重新申请。

完成条件：已拿到 `grant_id` 与 `state` 并记录；`pending` 已告知用户需等待所有者审批；`active` 或已有 `granted` 可进入下载；失败按矩阵处理。

### 4. 下载并校验 hash（`feedstock_download_file`）

- 下载前确认：`file_id` 属于当前 `project_id` 的可见文件；`access_status` 为 `owner`/`direct`/`granted`；`connector_online=true`。L2 原文必须存在有效 `fetch_raw` 授权；连接器离线时先停下等待在线，不绕过。
- 调用 `feedstock_download_file`，同时传 `file_id` 与 `project_id`。MCP 会向中心申请一次性 ticket、直连连接器下载单个完整文件，先写临时文件、校验 SHA-256 后原子保存到配置的下载目录；不接受自定义文件名或路径。
- 读取结果：`saved_path`、`bytes`、`filename`、`content_hash`、`path`、`project_name`、`connector_id`、`owner`、`classification`、`discoverability`、`access_status`、`updated_at`、`connector_online`、`request_id`。
- 独立复核：对 `saved_path` 的字节再计算一次 SHA-256（Linux `sha256sum`、macOS `shasum -a 256`、Windows `Get-FileHash -Algorithm SHA256` 后转小写），必须等于结果中的 `content_hash`。再与下载前详情中的 `content_hash` 对比：
  - 一致：校验通过。
  - 下载前详情与结果不同：文件在两次读取之间更新了版本；以结果中的 `content_hash` 与 `updated_at` 为准，在报告中说明版本变化。
  - 本地文件 hash 与结果不同：不要使用该文件；删除或隔离本地副本，重新下载一次并复验；仍不一致则报告完整性异常，不绕过校验。
- MCP 报告 `mcp.download_hash_mismatch` 时：按失败处理，不使用目标文件（MCP 不会留下半成品或覆盖成功校验的文件）；确认文件/连接器状态后再决定是否重下一次，不跳过校验。

完成条件：`saved_path` 存在且字节数符合预期；本地 SHA-256 等于结果 `content_hash`；已记录校验结论与版本/更新时间；失败时没有使用未校验或不完整文件，并已按矩阵报告。

### 5. 报告来源、时效与访问限制

按[报告模板](assets/report-template.md)交付，至少包含：

- 来源与定位：`project_id`/项目名、`file_id`、`connector_id`、`path`、`saved_path`、`bytes`；`request_id`。
- 完整性与版本：`content_hash`、本地 SHA-256 复核结果、`updated_at`；若版本变化，说明前后 hash。
- 访问与时效：`classification`、`discoverability`、`access_status`、`connector_online`、`owner`；授权 `grant_id`/`state`/`expires_at`（若有）；`pending`、连接器离线、受限不可见等限制与下一步。
- 只报告定位、元数据与校验结论；不在报告或日志中粘贴原文、PAT、ticket 或未脱敏信息；用户需要原文时给出 `saved_path` 由其在权限内读取。

完成条件：报告含上述来源、时效、访问限制与校验字段；待审批/拒绝/离线/失败场景给出明确下一步；无秘密与原文泄露。

## 失败与停止条件速查

| 现象 | 处理 |
| --- | --- |
| 申请返回 `state:"pending"`，或详情为 `access_status:"pending"` | 等待资源所有者审批；不产生访问权，不重复申请或绕过。审批通过后重新查看详情再下载。 |
| 申请被拒绝（`state:"rejected"`）、撤回（`revoked`）或过期（`expired`） | 停止；向用户说明并记录结论；仅业务仍需要且与所有者确认后重新申请。 |
| `access.denied`、`resource.not_found`、`restricted` 不可见或 `hidden` | 不绕过、不枚举 ID；说明不可见/无权限，请所有者/管理员处理可见性或授权；`hidden` 不能通过授权解除。 |
| `connector.offline` 或 `connector_online=false` | 仍可检索、查看描述符与申请授权；取数失败，待连接器恢复在线后重新下载，不绕过。 |
| `mcp.download_hash_mismatch` 或本地 SHA-256 不符 | 不使用该文件；确认状态后最多重下一次并复验，仍失败则报告完整性异常。 |
| `mcp.connector_unreachable`、`mcp.center_unreachable`、`service.unavailable` | 检查网络/TLS/服务状态后重试；不关闭 TLS 校验、不直连绕过 MCP。 |
| `mcp.download_too_large`、`mcp.download_incomplete`、`mcp.download_path_invalid`、`mcp.download_write_failed` | 文件大小/传输/路径/写盘失败；不自定义下载路径，检查下载目录权限与空间，或报告限制；不绕过校验。 |
| `mcp.invalid_arguments` | 修正参数（UUID、必填、范围、未知字段）；不发送诊断参数或角色字段。 |
| `resource.not_found`（下载/详情） | 资源不可见、被隐藏或不在该项目；不推断存在性；报告并请所有者确认。 |

更完整的错误码、授权状态与重试判断见[访问状态与错误处理](references/access-and-errors.md)。

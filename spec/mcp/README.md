# feedstock 本地 MCP 表面契约 v1

> 状态：连接器内嵌本地 MCP 实现契约 · 2026-12-31
> 业务规则：[docs/current.md](../../docs/current.md)（唯一业务规则来源）
> 基础契约：[spec/README.md](../README.md) · [中心 API](../openapi/center-v1.yaml) · [连接器 API](../openapi/connector-v1.yaml) · [错误模型](../errors.md) · [认证](../auth.md)
> 架构决策：[docs/adr/0013-connector-hosted-local-mcp.md](../../docs/adr/0013-connector-hosted-local-mcp.md) · [docs/adr/](../../docs/adr/)

本文定义**连接器进程内建的本地 MCP 表面**：连接器在独立的明文 HTTP 回环端口 `127.0.0.1:<mcp_listen_port>` 上提供 `POST /mcp`，只接受同一主机上的回环连接与允许的 `Host`，使用连接器保存的数据源账户 PAT 做端点认证，提供五个工具：三个受中心服务端裁决的工具（检索、项目详情、访问申请）与两个本地只读的 feedstock 数据接入工具（接入指南、工作根）。MCP 不依赖 TLS/部署 CA；连接器既有 HTTPS 端口（`/v1/*` 与浏览器下载）不提供 `/mcp`。文件下载不通过 MCP 提供，由连接器主机上的 agent CLI `feedstock-connector-agent` 的 `download` 子命令完成；数据接入由同一 agent CLI 的 `guide`/`validate`/`ingest` 配合工作根完成。MCP 只是协议适配表面，不复制业务裁决；检索、可见性、L2 授权、审批、ticket 与审计仍由中心与连接器按现有契约裁决。

本文是规范正文；[server.json](server.json)、[tools.json](tools.json)、[errors.json](errors.json)、[schemas/tool-error.json](schemas/tool-error.json) 与 [examples/](examples/) 是本文的机器可读镜像。工具名称、描述、输入/输出 schema 以 `tools.json` 为准，错误码表以 `errors.json` 为准；两者与本文必须同步更新。

## 1. 范围与边界

### 1.1 提供的能力

- **传输**：独立的明文 HTTP 回环端口 `POST http://127.0.0.1:<mcp_listen_port>/mcp`（与连接器 HTTPS 端口分离；仅监听 IPv4 回环，无 TLS、无 CA）；Streamable HTTP，无状态、无会话、无 SSE、无 CORS。
- **本地限制**：仅接受直接 TCP 对端为 loopback（`127.0.0.1`、`::1`、`::ffff:127.0.0.1`）且 `Host` 属于白名单（`127.0.0.1:<mcp_port>`、`localhost:<mcp_port>`、`[::1]:<mcp_port>`）的请求；不接受任何带 `Origin` 头的请求。
- **身份**：每个 `/mcp` 请求（包括 `initialize` 与 `tools/list`）必须携带 `Authorization: Bearer <connector PAT>`；PAT 来自连接器 `<data>/secrets/pat.txt`，与连接器数据接入使用的是同一数据源账户 PAT。PAT 所属用户即调用用户。
- **工具**：中心工具 `feedstock_search_projects`、`feedstock_get_project`、`feedstock_request_access`；本地只读接入工具 `feedstock_get_ingest_guide`（feedstock 数据接入指南）、`feedstock_get_ingest_work_root`（当前实例宿主数据目录/工作根）。MCP 不提供下载工具、不提供治理写操作。
- **接入指引与工作根**：`feedstock_get_ingest_guide` 返回唯一 agent 指南（Markdown，与 `feedstock-connector-agent guide` 同一文本）；`feedstock_get_ingest_work_root` 返回当前实例的宿主工作根，调用方据此在宿主机执行 `feedstock-connector-agent --work-root <work_root> validate --request <file>` 与 `... ingest --request <file>`。两个工具只读、本地执行，不调用中心。
- **下载**：需要原文时由调用方在连接器主机执行 `feedstock-connector-agent --work-root <work_root> download --project-id <uuid> --file-id <uuid> --out <path>`；MCP 结果提供 `project_id`、`file_id`、`path`、`access_status` 等选择与溯源信息。
- **溯源**：所有结果保留连接器、路径、hash、更新时间/在线状态、密级、可见性与访问状态。

### 1.2 明确不做

- **不提供独立 MCP 进程、独立容器/端口映射、stdio 或共享 HTTP 部署**：MCP 随连接器进程启动/停止，由连接器同进程监听独立的 HTTP 回环端口；不读取额外 MCP 配置文件，也不需要 systemd/Windows Service。
- **不提供远程 MCP、远端文件系统描述或远端文件下载交付**：仅同主机本地 agent/CLI 使用；容器形态依赖 host 网络，宿主 agent 访问 `127.0.0.1:<mcp_listen_port>`，其他网络命名空间、其他主机或其他容器不在支持范围。
- **不提供下载工具**：MCP 不接收目标路径、不写本地文件、不申请取数 ticket；原文下载由宿主机 agent CLI 的 `download` 子命令完成。
- **不提供治理写操作**：MCP 只提供只读的接入指引与工作根，不提供接入提交、快照提交、项目/文件更新、discoverability 修改、连接器或用户管理工具。写入类数据治理由宿主机 `feedstock-connector-agent` 的 `validate`/`ingest` 完成；完整人类规范见 [docs/data-governance.md](../../docs/data-governance.md)，agent 指南由本 MCP 工具与 `feedstock-connector-agent guide` 提供。
- **不做检索 CLI**：MCP 不是命令行检索工具。
- **不代他人操作**：不提供代他人申请、主动给他人/用户组授权、审批、拒绝、撤销或 `manage_grants` 入口；`feedstock_request_access` 的受益人固定为当前 PAT 所属用户。
- **不接受客户端自报角色或权限**：不接收 role、permissions、owner、actor、subject、user_id 等身份参数；任何权限、密级、可见性与访问状态都由服务端按当前数据裁决。
- **不新增中心 API、权限、角色或审计动作**：只调用现有中心端点；审计仍由中心按 [audit-actions.md](../audit-actions.md) 记录。
- **MCP 回环端口不提供 TLS 或 CA 信任**：MCP 仅绑定 `127.0.0.1` 的明文 HTTP，不需要也不使用部署 CA；其他 HTTPS 接口仍由 CLI 按实例 CA 或系统信任校验。出站到中心必须 HTTPS 并校验证书链与主机名；没有关闭校验的参数、环境变量或默认回退路径。
- **不实现治理/管理类 MCP 协议特性**：不使用服务端发起请求、sampling、elicitation、roots、tasks、logging、progress、subscriptions 或 `listChanged` 通知；不实现 SSE 响应流、GET 流或会话。
- **不支持浏览器 CORS 预检**：不返回 CORS 响应头；任何带 `Origin` 的请求直接拒绝；`OPTIONS` 返回 `405`。
- **不在连接器 HTTPS 端口提供 `/mcp`**：旧 HTTPS 端点已移除；HTTPS 端口上的 `/mcp` 返回 `404 resource.not_found`，不保留双端点。MCP 端口也不提供 `/v1/*`、`/health` 或 CORS。
- **不支持 MCP `2026-07-28` 无握手修订**：见 4.1 节版本策略。

### 1.3 与现有契约的关系

- 业务规则以 [docs/current.md](../../docs/current.md) 为准；本契约不改变权限、可见性、密级、审批、ticket 或审计语义。
- 中心与连接器的字段、错误码沿用 [spec/README.md](../README.md)、[errors.md](../errors.md)、[auth.md](../auth.md) 与两份 OpenAPI；MCP 只新增传输/协议适配、`mcp.*` 本地错误码和结果封装。
- 连接器既有 `/v1/projects/ingest` 与 `/v1/files/content` 的路径、认证、CORS 与浏览器下载语义不因 MCP 独立端口改变；两者仍在连接器 HTTPS 端口，`/mcp` 已从该端口移除。

## 2. 机器可读文件与示例

| 文件 | 内容 |
| --- | --- |
| [server.json](server.json) | 协议版本策略、端点与本地限制、`initialize_result` 模板（`protocolVersion`、`capabilities`、`serverInfo`、`instructions`）、工具顺序 |
| [tools.json](tools.json) | `tools/list` 结果的精确镜像：五个工具（3 个中心工具 + 2 个本地只读工具）的名称、标题、描述、`inputSchema`、`outputSchema`（`feedstock_get_ingest_guide` 无 `outputSchema`）、annotations |
| [errors.json](errors.json) | 端点错误（非 loopback、Origin、方法、PAT）、工具错误文本结构、`mcp.*` 本地工具错误码（含 `mcp.work_root_unavailable`）与传输 problem 码 |
| [schemas/tool-error.json](schemas/tool-error.json) | 工具错误结果 `content[0].text` 中 JSON 对象的 2020-12 Schema |
| [examples/](examples/) | `initialize`、五个工具与错误结果的 JSON-RPC 请求/结果示例（含本地工具最小包络与 `mcp.work_root_unavailable`） |

- `tools.json` 就是 `tools/list` 的 `result`（`{"tools":[...]}`），顺序固定；`tools/list` 不得返回 `nextCursor` 或额外工具，也不包含下载工具或治理写工具。
- 中心工具示例中的 `content[0].text` 是 `structuredContent` 的紧凑 JSON 序列化；测试应解析后比较 JSON 值。本地只读工具例外见 §5.6：`get_ingest_guide` 的 `content[0].text` 是指南 Markdown 且无 `structuredContent`；`get_ingest_work_root` 的 `content[0].text` 是紧凑 JSON 且与 `structuredContent` 相同（无 `schema_version`/`request_id`）。
- 示例为合成数据，不含真实 PAT、ticket、密码或项目数据；`get_ingest_work_root` 示例中的 `/host/data` 为占位工作根。

## 3. 端点、认证与运行前提

### 3.1 端点与本地限制

- **端点**：`http://127.0.0.1:<mcp_listen_port>/mcp`，`POST`；明文 HTTP、无 TLS/CA。MCP 监听器只绑定 IPv4 回环 `127.0.0.1`，不随 `listen_host` 改变，也不绑定 `0.0.0.0`；容器/独立包/Windows 形态一致。`mcp_listen_port` 来自 `connector.json`（可选字段，1..65535），未配置时默认 `listen_port + 1`（Linux 默认 9044→9045，Windows 默认 9045→9046），且不得等于 `listen_port`。
- **单端点**：路径必须精确为 `/mcp`（`/mcp/`、`/mcp/extra` 等其他路径为 `404 resource.not_found`）；查询字符串不使用。MCP 端口不提供 `/v1/*`、`/health` 或 CORS；连接器 HTTPS 端口不提供 `/mcp`（`404 resource.not_found`）。
- **仅 loopback**：仅当直接 TCP 对端地址为 `127.0.0.1`、`::1` 或 IPv4-mapped `::ffff:127.0.0.1` 时接受；其他对端返回 `403 access.denied`。不信任 `X-Forwarded-For`、`Forwarded` 等代理头。
- **Host 白名单**：`Host` 必须存在且恰为 `127.0.0.1:<mcp_port>`、`localhost:<mcp_port>` 或 `[::1]:<mcp_port>` 之一（大小写不敏感；端口必须精确等于当前 `mcp_listen_port`，不接受缺端口、前导零、其他端口、其他主机或重复 `Host`）；`Host` 存在但为空、非法或不在白名单时由 MCP handler 返回 `403 access.denied`。**协议层例外**：`Host` 缺失或重复等 HTTP/1.1 畸形请求由 Go `net/http` 服务器在进入 handler 前直接以 `400` 拒绝（可能无 problem body）；这属于 Go HTTP 标准库行为，请求仍被拒绝，安全边界不变（只有白名单 `Host` 可达）。`[::1]` 仅为客户端兼容列入白名单，实际监听仍为 `127.0.0.1`。
- **仅 POST**：`GET`、`DELETE`、`OPTIONS`、`PUT`、`HEAD` 等非 `POST` 方法返回 `405 mcp.method_not_allowed` + `Allow: POST`。
- **拒绝 Origin**：任何携带 `Origin` 请求头的请求（含 `Origin: null`、重复 Origin 或空值）返回 `403 access.denied`；不实现 CORS、不返回 `Access-Control-*` 响应头。
- **无状态、无会话**：不签发 `Mcp-Session-Id`；请求中的 `Mcp-Session-Id`、`Last-Event-ID` 忽略。不维护连接级或会话级状态；每个 POST 独立认证与处理。重复 `initialize` 或未先 `initialize` 就调用 `tools/list`/`tools/call` 均可处理（客户端仍应先 `initialize` 并发送协商后的 `MCP-Protocol-Version`）。
- **只返回单个 JSON 对象**（`Content-Type: application/json`）；不提供 SSE 流，不返回 `text/event-stream`，不发送服务端通知或请求。`GET` 不提供 SSE 流 → `405`；`DELETE` 不支持会话终止 → `405`。

### 3.2 连接器 PAT 认证

- **每个请求都认证**：`/mcp` 的所有请求（含 `initialize`、`tools/list`、`notifications/*`、`ping`）都必须带 `Authorization: Bearer <connector PAT>`。不提供未认证的 `initialize`/`tools/list` 例外。
- **PAT 来源**：连接器数据目录下的 `<data>/secrets/pat.txt`（与 `connector.json`、`storage/` 同属数据目录；容器内为 `/data/secrets/pat.txt`，Windows/独立包为安装数据目录下的 `secrets\pat.txt`）。`<data>` 是 `connector.json` 所在目录：连接器运行期由配置文件路径推导（不依赖 `storage_dir` 的父目录，自定义 `storage_dir` 时仍读取 `<data>/secrets/pat.txt`）；`mcp config` 与实例控制入口读取同一路径；宿主机 agent CLI 通过 `--work-root` 指向的数据目录读取同一 PAT（见 §3.4）。该 PAT 即连接器接入使用的数据源账户 PAT，不另设 MCP 专用 PAT。
- **读取与比较**：每次请求读取 PAT 文件（不缓存），因此 setup 写入或轮换 PAT 后立即生效；PAT 文件跟随符号链接，最终目标必须是可读普通文件（悬空链接、指向目录或不可读文件按未配置处理）。按 UTF-8 读取，去除首尾空白与 CR/LF 后与 Bearer token 做常量时间比较；令牌必须是单个不含空白/控制字符的令牌，且不超过 4096 字节。
- **错误**：缺少 `Authorization`（或为空白）→ `401 auth.login_required`；`Authorization` 不是合法 `Bearer <token>`（scheme 不匹配、缺 token、token 含空白或超过 4096 字节）或不匹配连接器 PAT → `401 auth.token_invalid`；两者均带 `WWW-Authenticate: Bearer realm="feedstock-mcp"`。
- **PAT 未配置**：PAT 文件缺失、不可读（含悬空或指向目录的符号链接）、为空/仅空白、含空白/控制字符、非法 UTF-8 或令牌超过 4096 字节 → `503 service.unavailable`，detail 明确提示先完成 setup 或写入 PAT 文件；不泄露文件路径。
- **端点不调用中心 `/auth/me`**：`/mcp` 的传输层认证只比对本地 PAT 文件，不请求中心。PAT 过期/撤销/账号禁用等状态由工具调用中心时由中心裁决，并以工具错误（`auth.*` 等中心错误码）返回。
- **请求头解析**：`Authorization` scheme 大小写不敏感（`Bearer`/`bearer`）；`Bearer` 后为一个或多个空白加一个非空 token（不含空白）。校验顺序：先检查头存在与格式（401），再读取 PAT 文件（503），再比较（401）。

### 3.3 运行前提与配置

- `/mcp` 随连接器运行；连接器未运行时不可用。MCP 监听器绑定 `127.0.0.1:<mcp_listen_port>`，不依赖 `listen_host` 覆盖 loopback。MCP 端口被占用、不可绑定或与 `listen_port` 相同时连接器启动失败并给出明确错误，不自动换端口、不降级为仅 HTTPS。
- 本地 MCP 的客户端配置由全局 CLI `feedstock-connector mcp config [--client | --json]` 输出：`--client` 在 stdout 输出可直接粘贴的完整客户端 JSON（顶层 `mcpServers`，`feedstock_mcp` 仅含 `url`（`http://127.0.0.1:<mcp_port>/mcp`）与 `headers`，默认不输出 `type`、无 CA 字段）；`--json` 输出完整诊断字段（`transport`、`url`、`headers`、`ca_file`、`ca_fingerprint`、`data_dir`、`download_command`、`mcpServers` 与 `instructions`），用于诊断/自动化；两者互斥。`ca_file`/`ca_fingerprint` 不属于 MCP 传输，供 CLI HTTPS 调用与手动 CA 信任（`feedstock-connector ca trust`）使用。该命令离线读取安装目录与 PAT 文件，不要求连接器或中心在线；旧配置无 `mcp_listen_port` 时按 `listen_port + 1` 推导。
- **出站 TLS/CA**：工具调用中心沿用连接器配置的 `center_url` 与 `ca_cert_file`（未配置时为系统信任根）；校验证书链与主机名，最低 TLS 1.2；不跟随重定向、不读取代理环境变量。中心不可达返回工具错误 `mcp.center_unreachable`，不泄露 URL 或网络细节。MCP 回环传输本身不需要 TLS/CA；如需浏览器或其他 HTTPS 客户端信任部署 CA，可运行 `feedstock-connector ca trust`。

### 3.4 工作根（宿主数据目录）解析

- **定义**：工作根是连接器的宿主机数据目录（含 `connector.json` 与 `secrets/pat.txt`）：独立包/Windows 为 `<install>/data`，容器为容器内 `/data` 在宿主侧的数据目录映射，演示 raw `serve` 为宿主配置目录。宿主机 `feedstock-connector-agent` 通过 `--work-root <工作根>` 选择实例，不读取指针、`install.env` 或默认实例。
- **`feedstock_get_ingest_work_root` 解析规则**（只读、本地，不调用中心；不读取 `install.env`/指针/PAT/CA；候选路径返回前先做路径清理）：
  1. 环境变量 `FEEDSTOCK_CONNECTOR_WORK_ROOT` 非空时，其值必须为绝对路径、不含控制字符（含 NUL），且清理后不得恰为 `/data`；合法时返回清理后的宿主数据目录（容器实例必须由 Compose 注入），非法时**不返回路径、不回退**到数据目录，直接返回工具错误 `mcp.work_root_unavailable`；
  2. 否则，若 MCP 数据目录（`connector.json` 所在目录，即 `dataDir`）清理后不是容器 `/data` 且为合法绝对路径，返回清理后的该数据目录（独立包/Windows 安装的 `<install>/data`、`/data/other` 等非容器根目录、演示宿主配置目录）；
  3. 否则（MCP 数据目录为 `/data` 且未注入环境变量，或候选路径非法），**不得**返回 `/data`，返回工具错误 `mcp.work_root_unavailable`。
- **永不返回 `/data`**：任何候选工作根（环境变量、数据目录或显式注入值）清理后恰为 `/data` 均视为不可用；`/data/other` 不是容器根目录，仍可作为宿主工作根返回。工作根只做路径语法校验，不检查存在性（由宿主机 `feedstock-connector-agent` 使用时校验）。
- **容器注入**：`docker/connector-compose.yaml` 的 `connector` 服务注入 `FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}`；`CONNECTOR_DATA_DIR` 已由 `connector.env`（安装器写入）提供。独立包/Windows 不需要该环境变量。
- **同设备多实例**：每个连接器 MCP 的 guide/root 只对应自身实例；调用方通过 `--work-root` 选择 agent CLI 实例，不再依赖当前实例指针或默认实例。
- `feedstock_get_ingest_guide` 不依赖工作根；工作根不可用不影响 guide 或其余三个中心工具。

## 4. 协议、传输与版本

### 4.1 支持的协议修订

- 本表面实现**初始化握手时代**的 MCP 修订：`2025-11-25`（默认）与 `2025-06-18`。两个修订在本表面所需的传输、生命周期与 tools 能力上一致；差异不影响本契约。
- 不支持 `2026-07-28` 及之后的「无握手、逐请求 `_meta` 元数据」修订：不实现 `server/discover`、`resultType`、`Mcp-Method`/`Mcp-Name` 请求头、`subscriptions/listen` 或逐请求版本校验。客户端必须以 `initialize` 握手接入；仅支持现代修订的客户端不会获得工具能力：缺少/发送不支持的 `MCP-Protocol-Version` 的非 `initialize` 请求返回 `400` + JSON-RPC `-32602`，未知方法（如 `server/discover`）返回 `-32601`。服务端无状态，不强制先调用 `initialize`（见 §3.1），但客户端仍应按 MCP 生命周期先握手并发送协商后的版本头。
- 协议修订只约束 MCP JSON-RPC 表面；中心/连接器仍是 v1 HTTP API（`/api/v1`、`/v1`）。

### 4.2 能力、生命周期与工具列表版本策略

- 服务端只声明 `tools` 能力：`{"tools":{"listChanged":false}}`。不声明 `resources`、`prompts`、`logging`、`completions`、`experimental`、`tasks` 或任何扩展；不发送 `notifications/tools/list_changed`。
- 服务端不向客户端发起任何 JSON-RPC 请求或通知（除对客户端请求的响应外）；不使用 sampling、elicitation、roots、progress 或 logging。客户端声明的 capabilities 只做结构校验，不启用任何功能。
- 工具列表在每个连接器版本内固定：名称、顺序、描述与输入/输出 schema 必须与 [tools.json](tools.json) 完全一致；不随用户、角色或连接状态变化，不分页，不返回 `nextCursor`。工具集合变化必须发布新的连接器版本并同批更新 `spec/mcp/`。
- 每用户可见的工具集合相同；某个用户能检索/申请哪些资源完全由中心裁决，不由工具列表表达。
- 结果契约版本：中心工具（`feedstock_search_projects`、`feedstock_get_project`、`feedstock_request_access`）成功结果包含 `schema_version: "1"` 与 `request_id`；两个本地只读工具为最小包络例外（`feedstock_get_ingest_guide` 无 `outputSchema`/`structuredContent`/`schema_version`/`request_id`，`feedstock_get_ingest_work_root` 仅 `work_root`、无 `schema_version`/`request_id`；见 §5.6 与 §6.4–§6.5）。新增可选输出字段可作为同版本增量；删除/改义字段、改变必填性或错误语义属于破坏性变更，需要新的契约主版本。
- `serverInfo.name` 固定为 `feedstock_mcp`；`serverInfo.version` 跟随连接器应用版本（`src/cmd/feedstock-connector/VERSION`，当前 `0.2.0`）；客户端可用版本变化判断是否重新读取 `tools/list`（无 `listChanged` 通知）。`instructions` 与 [server.json](server.json) 一致：强调 feedstock 数据接入，说明先调用 `feedstock_get_ingest_guide`、再调用 `feedstock_get_ingest_work_root` 取得工作根，然后在宿主机使用 `feedstock-connector-agent` 的 `guide`/`validate`/`ingest`；保留检索与访问申请说明；下载使用 agent CLI `download`；不出现当前实例的 PAT、CA、配置或 secrets 信息，也不出现已移除的旧下载命令。

### 4.3 Streamable HTTP 传输

**请求体**

- 单个 JSON-RPC 请求或通知，UTF-8，≤ 1 MiB（`1048576` 字节）；不支持 JSON-RPC 批处理数组。`Content-Encoding` 必须缺省或为 `identity`。

**请求头**

| 头 | 要求 | 说明 |
| --- | --- | --- |
| `Content-Type` | 必须 | `application/json`（可带 `charset=utf-8`）；否则 `415` |
| `Accept` | 必须 | 必须使 `application/json` 可接受（通常为 `application/json, text/event-stream`）；否则 `406` |
| `Authorization` | 每个请求必须 | `Bearer <connector PAT>`；缺失或格式非法 → `401` |
| `MCP-Protocol-Version` | 非 `initialize` 请求必须；`initialize` 可选 | 值必须是受支持修订；见 4.4 |
| `Host` | 必须 | `127.0.0.1:<mcp_port>`、`localhost:<mcp_port>` 或 `[::1]:<mcp_port>`；存在但为空/非法/不在白名单 → `403 access.denied`；缺失/重复等协议层畸形请求由 Go HTTP 服务器直接 `400` |
| `Origin` | 禁止 | 存在即 `403 access.denied` |
| `Mcp-Session-Id` / `Last-Event-ID` | 不使用 | 忽略；不签发、不回显 |
| `Mcp-Method` / `Mcp-Name` | 不使用 | 不是本修订要求；忽略 |

- 请求 ID 沿用连接器 `X-Request-Id` 规则：客户端可发送匹配 `^[A-Za-z0-9_.-]{1,128}$` 的 `X-Request-Id`，否则由连接器生成 `req_<32 位十六进制>`；服务端在响应头 `X-Request-Id` 返回传输请求 ID（见第 5 节）。
- 处理顺序固定为（`Host` 缺失/重复等 HTTP/1.1 畸形请求在进入 handler 前即由 Go HTTP 服务器以 `400` 拒绝）：路径 `/mcp`（否则 `404`）→ 直接对端 loopback 校验（否则 `403 access.denied`）→ `Host` 白名单（`Host` 存在但为空/非法/不在白名单 → `403 access.denied`）→ 方法 `POST`（否则 `405 mcp.method_not_allowed` + `Allow: POST`）→ `Origin`（存在即 `403 access.denied`）→ `Content-Type`/`Accept`/`Content-Encoding`（`415`/`406`/`415`）→ `Content-Length` 超限检查（`413`）→ `Authorization` 头存在与格式（`401`）→ PAT 文件可用性（`503`）→ PAT 比较（`401`）→ 读取请求体（分块读取超限 `413`）与 JSON 解析/JSON-RPC 信封（`400`）→ `MCP-Protocol-Version`（`400`）→ 方法分发。
- 所有 HTTP 响应（含 problem、`202` 与 JSON-RPC 响应）带 `X-Request-Id` 与 `Cache-Control: no-store`；传输 problem 还带 `request_id`。
- problem 的 `type` 为 `urn:feedstock:error:<code>`，`instance` 等于 `request_id`；不返回原始异常、堆栈或上游响应体。
- 不支持 CORS：不返回 CORS 响应头，`OPTIONS` 返回 `405`。
- 客户端断开连接时，服务端取消该请求上下文：中止进行中的中心请求（含 `feedstock_request_access` 的 `/auth/me`/`/grants/create` 阶段），不发送 JSON-RPC 响应；已取消的工具调用只记录安全的元数据日志。

**响应状态**

| 场景 | HTTP | 响应体 |
| --- | --- | --- |
| JSON-RPC 请求的普通结果、工具成功或 `isError:true`、`-32601`、`-32602`、`-32603` | `200` | JSON-RPC 响应（`application/json`） |
| 已接受的通知 | `202` | 空 |
| 非法 JSON / 非法 UTF-8 | `400` | JSON-RPC 错误 `-32700`，`id: null` |
| 非法 JSON-RPC 信封、批处理、非法 `id` | `400` | JSON-RPC 错误 `-32600`；可确定时回显 `id`，否则 `null` |
| 非 `initialize` 请求缺少/使用不支持的 `MCP-Protocol-Version`；`initialize` 携带不支持的该头 | `400` | JSON-RPC 错误 `-32602`，`data: {"supported":[...],"requested":...}`；`id` 为请求 `id` 或 `null` |
| 非 loopback 对端；`Host` 存在但为空/非法/不在白名单；任何带 `Origin` 的请求 | `403` | problem `access.denied` |
| `Host` 缺失/重复等 HTTP/1.1 畸形请求（Go HTTP 服务器协议层） | `400` | 可能无 problem body（标准库直接拒绝） |
| 缺少/非法 `Authorization`；PAT 不匹配 | `401` | problem `auth.login_required` / `auth.token_invalid` + `WWW-Authenticate` |
| PAT 文件缺失/不可读/为空/格式非法 | `503` | problem `service.unavailable` |
| `Accept` 不可接受 | `406` | problem `mcp.not_acceptable` |
| `Content-Type`/`Content-Encoding` 不支持 | `415` | problem `mcp.unsupported_media_type` |
| 请求体超过 1 MiB | `413` | problem `mcp.request_too_large` |
| 路径为 `/mcp` 且方法非 `POST`（含 `GET`/`DELETE`/`OPTIONS`） | `405` | problem `mcp.method_not_allowed` + `Allow: POST` |
| 路径不是 `/mcp`（含 MCP 端口上的 `/v1/*`、`/health`） | `404` | problem `resource.not_found` |
| 传输层未预期错误 | `500` | problem `internal.error` |

请求示例（`<PAT>` 为实际令牌占位；`initialize` 上 `MCP-Protocol-Version` 可省略）：

```http
POST /mcp HTTP/1.1
Host: 127.0.0.1:9045
Content-Type: application/json
Accept: application/json, text/event-stream
Authorization: Bearer <PAT>

{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"example-agent","version":"1.0.0"}}}
```

```http
POST /mcp HTTP/1.1
Host: 127.0.0.1:9045
Content-Type: application/json
Accept: application/json, text/event-stream
Authorization: Bearer <PAT>
MCP-Protocol-Version: 2025-11-25

{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"feedstock_search_projects","arguments":{"q":"年度报告","top_k":5}}}
```

- 以上示例使用 Linux 默认 MCP 端口 `9045`（`listen_port 9044 + 1`）；实际端口以实例的 `mcp_listen_port` 为准，`Host` 必须与之精确匹配。

- 上述两个请求分别返回 `200` + JSON-RPC（无 `Mcp-Session-Id`）；后续请求必须带 `MCP-Protocol-Version`。通知（如 `notifications/initialized`）返回 `202` 空响应体。

### 4.4 协议版本协商与 JSON-RPC 方法

**版本协商**

- `initialize` 请求的 `params.protocolVersion`：若为 `2025-11-25` 或 `2025-06-18`，`result.protocolVersion` 原样回显；否则返回服务端最新支持版本 `2025-11-25`（MCP 版本协商语义；客户端若不支持返回版本应断开）。`initialize` 不对不支持的请求版本返回 JSON-RPC 错误。
- HTTP 上，`MCP-Protocol-Version` 在非 `initialize` 请求中必须存在，且去除首尾空白后精确属于 `{2025-11-25, 2025-06-18}`；缺失或值不支持 → `400` + JSON-RPC `-32602`，`data.supported` 列出服务端支持版本，`data.requested` 为请求头值（缺失时为 `null`）。服务端无会话，不核对它是否与某次 `initialize` 的结果一致；客户端必须发送协商出的版本。
- `initialize` 上该头可选；若存在，必须属于支持集合（否则同样 `400 -32602`），但结果版本仍按请求体协商。
- 例：`MCP-Protocol-Version: 2026-07-28` → `400` + `-32602`，`data.supported` 为 `["2025-11-25","2025-06-18"]`。

**方法表**

| 方法 | 类型 | 行为 |
| --- | --- | --- |
| `initialize` | 请求 | 校验参数；返回 `protocolVersion`、`capabilities`、`serverInfo`、`instructions`（字段来自 [server.json](server.json)）。HTTP 无状态可任意时刻调用。 |
| `notifications/initialized` | 通知 | 接受；HTTP `202`。 |
| `ping` | 请求 | 返回 `{}`；忽略 `params`；无副作用。 |
| `tools/list` | 请求 | 返回 `{"tools":[...]}`，与 [tools.json](tools.json) 完全一致；无分页。 |
| `tools/call` | 请求 | 校验 `params`；执行工具；成功或工具错误都返回 `result`（见第 5、6 节）。 |
| `notifications/cancelled` | 通知 | 接受并忽略；不取消在途调用（客户端断开连接才会取消，见 §4.3）；HTTP `202`。 |
| 其他通知 | 通知 | 接受并忽略；HTTP `202`。 |
| 其他请求方法 | 请求 | `-32601`（Method not found）；HTTP `200` + JSON-RPC 错误。 |

**参数校验**

- JSON-RPC 信封：`jsonrpc` 必须为 `"2.0"`，`method` 为非空字符串。请求 `id` 必须是字符串或整数（不接受 `null`、布尔、对象、数组或非整数）；缺 `id` 为通知。响应原样回显请求 `id` 与类型；无 `id` 的非法信封返回 `-32600`/`id: null`。
- `initialize`：`params` 必须为对象，含 `protocolVersion`（字符串）、`capabilities`（对象）、`clientInfo`（对象，含 `name`、`version` 字符串，可选 `title`）；未知字段忽略；缺失或类型错误 → `-32602`。
- `ping`：忽略 `params`（可为空或任意值）。
- `tools/list`：`params` 可省略、为空对象，或仅含被忽略的 `_meta` 对象；出现 `cursor` 或其他字段 → `-32602`。
- `tools/call`：`params` 必须为对象，含 `name`（字符串）与可选 `arguments`（对象，缺省 `{}`）；允许被忽略的 `_meta`；其他字段 → `-32602`。未知工具（包括任何下载类工具）→ `-32602`（`Unknown tool: <name>`）。`arguments` 不是对象 → `-32602`；是对象但不符合工具 schema/语义 → 工具错误 `mcp.invalid_arguments`（`isError:true`），不是 JSON-RPC 错误。`feedstock_get_ingest_guide` 与 `feedstock_get_ingest_work_root` 的 `arguments` 必须为 `{}`（出现任何字段即 `mcp.invalid_arguments`）。
- 通知：`params` 结构与内容忽略。

**JSON-RPC 错误码**

| 码 | 含义 | 使用场景 |
| --- | --- | --- |
| `-32700` | Parse error | 非法 JSON/UTF-8 |
| `-32600` | Invalid Request | 非法信封、批处理、非法 `id` |
| `-32601` | Method not found | 未知请求方法 |
| `-32602` | Invalid params | 方法参数结构不合法、未知工具、`tools/list` 含 `cursor`、协议版本头不支持 |
| `-32603` | Internal error | JSON-RPC 分发层未预期错误；不返回内部细节 |

工具执行失败不使用这些码，而使用 `isError:true` 的工具结果（第 5 节）。

### 4.5 日志与最小披露

- MCP 请求日志进入连接器日志（JSON 行）；允许记录的字段：时间、级别、事件名、`request_id`、HTTP 方法/路径/状态/耗时、工具名、错误码、`error_name`/`error_code` 等安全元数据。
- **不得**写入日志、错误文本或响应：PAT、`Authorization` 头、查询词 `q`、`purpose`、`tags`、请求或响应体、原文或片段、文件路径、ticket、`connector_url`、中心原始错误体、堆栈或数据库语句。
- 工具错误文本只包含 `code`、`message`（安全说明，≤512 字符）与 `request_id`；不回显参数值、请求体或原始响应。中心 problem 的 `detail` 仅在为约定问题字段时可用于 `message`，并须截断、去除控制字符。
- PAT 只发往中心（作为 Bearer）并在本机 `/mcp` 端点用于认证；不写入日志、URL 或结果。结果不含原文内容。

### 4.6 固定超时与上限

| 项 | 值 |
| --- | --- |
| JSON-RPC 消息 / HTTP 请求体上限 | 1 MiB |
| 中心 API 单次请求总超时 | 15 秒（从发出到读完响应的总时限；慢滴流响应同样在超时后中止并映射 `mcp.center_unreachable`） |
| 中心响应体读取上限 | 64 MiB |
| 入站连接/读写超时 | 沿用连接器服务默认设置 |

## 5. 请求 ID、结果封装与错误映射

### 5.1 `request_id`

- 每个 `/mcp` HTTP 请求有一个传输 `request_id`：沿用连接器 `X-Request-Id` 规则（客户端可提供匹配 `^[A-Za-z0-9_.-]{1,128}$` 的合法值，否则生成 `req_<32 位十六进制>`），在响应头 `X-Request-Id` 返回，并写入连接器请求日志。
- 工具调用对中心的每次 HTTP 请求都发送 `X-Request-Id: <当前 request_id>`，并默认以本次传输请求 ID 作为工具结果 `request_id`；若中心响应返回合法 `request_id`（problem 的 `request_id` 或 `X-Request-Id`），以响应值为准，并传递给后续中心请求（如 `request_access` 的 `/auth/me` → `/grants/create`）。此时工具结果 `request_id` 可能与 HTTP 响应头 `X-Request-Id` 不同（传输头保持传输 ID）。
- 中心工具成功结果与所有工具错误都包含 `request_id`；本地只读工具成功结果不带 `request_id`（最小包络，见 §5.6）；传输 problem 也包含。它用于关联中心日志/审计与连接器日志。
- 默认生成值为 `req_<32 位十六进制>`；示例中的 UUID 形式 `request_id` 表示客户端提供的合法 `X-Request-Id`（或中心返回值），同样符合本规则。

### 5.2 成功结果

本节适用于三个中心工具。两个本地只读工具使用 §5.6 的最小包络，不套用本节的 `schema_version`/`request_id` 约定。

```json
{
  "content": [{"type": "text", "text": "<structuredContent 的紧凑 JSON>"}],
  "structuredContent": { "...": "按对应 outputSchema" },
  "isError": false
}
```

- `content` 恰有一个 `text` 块，内容为 `structuredContent` 的 JSON 序列化；`structuredContent` 必须是对象并符合对应工具的 `outputSchema`。
- 只输出 `outputSchema` 声明的字段；不原样透传中心响应中未声明的额外字段（新增字段须先更新契约与 schema）。
- 不返回图片、音频、资源链接、嵌入资源或其他 content 块；不返回原文。
- `structuredContent` 顶层含 `schema_version:"1"` 与 `request_id`；其余字段来自中心响应并保持字段名不变。

### 5.3 工具错误结果

```json
{
  "content": [
    {
      "type": "text",
      "text": "{\"code\":\"resource.not_found\",\"message\":\"The resource does not exist or is not visible to the caller.\",\"request_id\":\"7a6b5c4d-3e2f-4a1b-9c8d-7e6f5a4b3c2d\"}"
    }
  ],
  "isError": true
}
```

- 错误结果**不含** `structuredContent`，不按工具 `outputSchema` 校验；`content` 恰有一个 `text` 块，其内容是符合 [schemas/tool-error.json](schemas/tool-error.json) 的 JSON 对象，字段恰为 `code`、`message`、`request_id`。
- `code` 使用中心返回的稳定错误码，或 [errors.json](errors.json) 的 `mcp.*` 本地码；不新增中心错误码。
- `message` 为安全说明，≤512 字符，不含参数值、凭据、ticket、原文或原始响应体。中心 problem 优先使用其 `detail`，否则 `title`，否则固定安全说明；本地校验使用 `invalid arguments: <field>: <reason>[; ...]`。
- 工具错误仍是 HTTP `200` 的 JSON-RPC 响应（`result.isError=true`）；只有传输层失败（非 loopback、Host、Origin、鉴权、媒体类型、版本头、请求体过大、方法/路径）使用非 200 或 problem。
- 本地只读工具的错误同样使用上述结构（`{code,message,request_id}` + `isError:true`，不含 `structuredContent`）；`feedstock_get_ingest_work_root` 无法取得工作根时返回 `mcp.work_root_unavailable`（安全消息见 §5.5 与 §5.6），不返回 `/data` 或具体路径。

### 5.4 中心 problem 映射

工具调用期间中心返回的 `application/problem+json`：

- 保留中心 `code` 与 `request_id`；`message` 取安全的 `detail`/`title`（去除控制字符、截断到 512 码点、空则回退安全说明）；不转发 `errors` 列表、原始 body、堆栈或内部字段。
- 覆盖中心全部现有错误码（[errors.md](../errors.md)），包括 `auth.*`、`access.denied`、`resource.not_found`、`validation.failed`、`connector.offline`、`grant.*`、`ticket.*`、`service.unavailable`、`internal.error` 等。不新增映射表；不把中心 4xx/5xx 转成 JSON-RPC 错误。
- 中心返回非 2xx 且不是合法 problem、`3xx`（不跟随）、2xx 但 JSON 非法/缺少必需字段/`schema_version` 不是 `"1"`（适用处）或响应字段不符合输出 schema → `mcp.center_invalid_response`。
- 连接中心失败（DNS/TCP/TLS 校验/超时/连接中断，未收到完整响应）→ `mcp.center_unreachable`；不泄露 TLS 细节或 URL。

### 5.5 本地错误码

完整定义与触发条件以 [errors.json](errors.json) 为准：

| code | 触发 |
| --- | --- |
| `mcp.invalid_arguments` | 工具参数未通过 schema 或语义校验（含未知字段、`manage_grants`、范围/长度/UUID/时间范围错误、空白 `purpose`、tag 含 NUL） |
| `mcp.center_unreachable` | 调中心时未收到完整 HTTP 响应 |
| `mcp.center_invalid_response` | 中心响应非法、重定向、缺字段或字段不符合输出 schema |
| `mcp.internal_error` | 工具执行期间未预期的内部错误 |
| `mcp.work_root_unavailable` | 本地工作根工具无法取得宿主工作根（容器实例未注入 `FEEDSTOCK_CONNECTOR_WORK_ROOT`、环境变量非法且不回退、数据目录为 `/data` 或候选工作根不可用）；不得返回 `/data` |

- `mcp.work_root_unavailable` 的固定安全消息为 `The ingest work root is unavailable for this instance.`；不返回容器内 `/data`、具体路径或凭据。
- 参数校验不通过时不发起任何中心请求；`request_id` 为本次工具调用使用的 ID。
- 未预期的内部错误不返回堆栈、内部路径或原始错误；只返回 `mcp.internal_error`、安全说明与 `request_id`。

### 5.6 本地只读工具结果包络（例外）

`feedstock_get_ingest_guide` 与 `feedstock_get_ingest_work_root` 是本地只读工具（不调用中心、不产生业务数据或审计），成功结果不套用 §5.2 的 `schema_version`/`request_id` 约定。

`feedstock_get_ingest_guide` 成功结果（无 `outputSchema`、无 `structuredContent`；`content[0].text` 即指南 Markdown，不是 JSON）：

```json
{
  "content": [{"type": "text", "text": "<agentguide.Text() 返回的指南 Markdown>"}],
  "isError": false
}
```

`feedstock_get_ingest_work_root` 成功结果（`content[0].text` 为紧凑 JSON，与 `structuredContent` 相同；无 `schema_version`/`request_id`）：

```json
{
  "content": [{"type": "text", "text": "{\"work_root\":\"/host/data\"}"}],
  "structuredContent": {"work_root": "/host/data"},
  "isError": false
}
```

- `feedstock_get_ingest_guide`：`content[0].text` 即唯一 agent 指南 Markdown（与 `src/internal/agentguide/guide.md`、`feedstock-connector-agent guide` 逐字节一致）；不提供 `outputSchema`，不返回 `structuredContent`，`content[0].text` 不是 JSON。
- `feedstock_get_ingest_work_root`：只返回 `work_root` 字符串字段；`content[0].text` 为紧凑 JSON `{"work_root":"..."}`，`structuredContent` 为同一对象；不含 `schema_version`、`request_id` 或任何其他字段；`outputSchema` 的 `required` 仅 `work_root`。
- 失败时仍按 §5.3 返回 `isError:true` 与 `{code,message,request_id}`，不含 `structuredContent`；工作根不可用返回 `mcp.work_root_unavailable`（安全消息 `The ingest work root is unavailable for this instance.`），不得返回 `/data`。
- 两个工具都不依赖中心；`feedstock_get_ingest_guide` 不依赖工作根；`feedstock_get_ingest_work_root` 不可用不影响 guide 或其余三个中心工具。
- 示例：[get_ingest_guide.request.json](examples/get_ingest_guide.request.json)、[get_ingest_guide.result.json](examples/get_ingest_guide.result.json)、[get_ingest_work_root.request.json](examples/get_ingest_work_root.request.json)、[get_ingest_work_root.result.json](examples/get_ingest_work_root.result.json)、[work_root_unavailable.request.json](examples/work_root_unavailable.request.json)、[work_root_unavailable.result.json](examples/work_root_unavailable.result.json)。

## 6. 工具契约

通用约定：

- 工具名、标题、描述、输入/输出 schema 与顺序以 [tools.json](tools.json) 为准；所有顶层输入对象 `additionalProperties:false`，未知字段一律 `mcp.invalid_arguments`。`annotations` 只是给客户端的提示，不构成权限或安全保证；安全边界以本契约与中心裁决为准。两个本地只读工具使用 §5.6 的最小包络，与三个中心工具不同。
- 参数校验顺序：先按 `inputSchema` 校验（必填字段按 schema 顺序；对象键按字典序，先属性后未知字段；数组先计数后逐项）；通过后再做语义校验（非全零 UUID、`purpose` 去空白非空、`tags` 不含 NUL、`updated_from <= updated_to`），语义错误追加在后。任一失败合并为一条 `mcp.invalid_arguments`。
- 字符串长度按 Unicode 码点计；JSON 整数接受零小数部分的数字（如 `1.0`、`1e2`），拒绝布尔/字符串/非整数/超出安全整数范围；UUID 接受 8-4-4-4-12 十六进制（大小写不敏感），全零 UUID 视为非法参数，有效 UUID 发送前归一为小写规范形式；RFC 3339 时间解析后归一为 UTC 的 RFC 3339 字符串（`Z`；含小数秒则保留并去除尾随零，最多纳秒），非法日历日期（如 `2026-02-30`）视为非法参数。
- 中心工具返回结果中的字段名、枚举与数值语义沿用现有 schema；MCP 只增加 `schema_version` 与 `request_id`（检索结果本身已有 `schema_version`）。
- 成功与错误封装见第 5 节（本地只读工具见 §5.6）；示例见 `examples/<tool>.request.json` 与 `examples/<tool>.result.json`，本地工具示例见 §5.6。

### 6.1 `feedstock_search_projects`

**调用端点**：`POST {center_url}/api/v1/search?<query>`，无请求体；头 `Authorization: Bearer <PAT>`、`Accept: application/json`、`X-Request-Id`；成功 `200` + `SearchPage`。

**输入与映射**

| 工具参数 | 对应中心查询参数 | 默认/约束与映射 |
| --- | --- | --- |
| `q` | `q` | 可选，≤2048 字符；先去首尾空白，为空则按未提供处理并不发送 `q`；非空发送去空白后的值 |
| `search_mode` | `search_mode` | `hybrid`/`keyword`/`semantic`，默认 `hybrid`；仅在 `q` 生效时发送 |
| `connector_id` | `connector_id` | 可选；UUID |
| `tags` | `tag`（重复） | 可选，≤128 项，每项 1..64 字符且不含 NUL；重复值按首次出现去重；按数组顺序发送 |
| `classification` | `classification` | 可选；`L1`/`L2` |
| `project_name` | `project_name` | 可选，1..200 字符 |
| `path` | `path` | 可选，1..4096 字符；中心按包含匹配处理 |
| `updated_from` | `updated_from` | 可选；RFC 3339；归一为 UTC 发送 |
| `updated_to` | `updated_to` | 可选；RFC 3339；归一为 UTC 发送；与 `updated_from` 同时存在时要求 `updated_from <= updated_to` |
| `access_status` | `access_status` | 可选；`owner`/`direct`/`granted`/`pending`/`requestable` |
| `top_k` | `top_k` 或 `page_size` | 默认 `10`，范围 1..200；`page=1` 时发送 `top_k=<top_k>`；`page>=2` 时发送 `page_size=<top_k>` |
| `page` | `page` | 默认 `1`，≥1；`page=1` 时不发送；`page>=2` 时发送 `page=<page>&page_size=<top_k>` |

- 不发送 `q` 时，可发送精确过滤条件与分页参数，中心按更新时间倒序返回可见项目；`matched_files` 为空数组、无 `matched_by`。
- 输入不暴露 `candidate_k`、`rrf_k`、`semantic_min_score`、`metadata_min_score`、`lexical_weight`、`metadata_weight`、`semantic_weight` 或 `page_size` 参数；传入这些字段按未知参数返回 `mcp.invalid_arguments`。
- `top_k` 默认 10 以控制模型上下文规模；上限 200 与中心一致。`page=1` 的显式传入与省略等价。`top_k` 与 `page` 只影响本次请求的返回条数与页码，不改变可见性、权限与中心上限。

**输出**：`SearchPage` 全部字段 + `request_id`。项目卡片与匹配文件保留连接器、路径、hash、更新时间、在线状态、密级、可见性、访问状态与访问汇总（字段定义见 `outputSchema` 与 [search-result.json](../schemas/search-result.json)）。

**错误**：参数校验 → `mcp.invalid_arguments`；中心错误码透传（如 `auth.*`、`validation.failed`、`service.unavailable`）；连接失败 → `mcp.center_unreachable`；响应非法 → `mcp.center_invalid_response`。

### 6.2 `feedstock_get_project`

**调用端点**：`POST {center_url}/api/v1/projects/detail?project_id=<uuid>`，无请求体；头同上；成功 `200` + `ProjectDetail`。

**输入**：`project_id`（必填 UUID）。

**输出**：`ProjectDetail` 全部字段 + `schema_version:"1"` + `request_id`。`files` 为当前用户可见文件，逐项保留 `file_id`、`path`、`summary`、`content_hash`、`classification`、`discoverability`、`access_status`、`updated_at`；项目级保留 `connector_id`、`connector_online`、`owner`、`project_max_classification`、`discoverability`、`updated_at`。

**错误**：项目或文件不可见/不存在 → 中心 `resource.not_found`（不泄露存在性）；参数非法 → `mcp.invalid_arguments`；其余中心错误码透传。

### 6.3 `feedstock_request_access`

**输入**：`resource_type`（`project`/`file`）、`resource_id`（UUID）、`action`（仅 `view`/`fetch_raw`）、`purpose`（1..1024 字符，去空白后非空）、可选 `expires_in_days`（1..3650；未提供时不发送，由中心按默认 90 天处理）。

**调用流程**：

1. 获取当前用户 `user_id`：调用 `POST {center_url}/api/v1/auth/me`（无请求体，带用户 PAT 与 `X-Request-Id`），响应 `User.user_id`。`/mcp` 传输层不预认证中心身份，因此每次 `feedstock_request_access` 都调用一次 `/auth/me`；结果必须与当前 PAT 用户一致，不接受调用方提供的身份。
2. 调用 `POST {center_url}/api/v1/grants/create`，头 `Authorization: Bearer <PAT>`、`Content-Type: application/json`、`Accept: application/json`、`X-Request-Id`，请求体：

```json
{
  "resources": [{"type": "<resource_type>", "id": "<resource_id>"}],
  "subject": {"type": "user", "id": "<current user_id>"},
  "action": "<view|fetch_raw>",
  "purpose": "<purpose>"
}
```

`expires_in_days` 仅在调用方提供时加入请求体。MCP 不发送 `manage_grants`，不发送他人或用户组作为 `subject`，不调用审批/拒绝/撤销端点。

**输出**：中心 `201`（兼容 `200`）返回的 `Grant` 的可见字段 + `schema_version:"1"` + `request_id`：`grant_id`、`resources`（恰 1 项）、`subject`（固定 `type:"user"` 的当前用户）、`action`（`view`/`fetch_raw`）、`state`、`purpose`、`created_at` 与可选 `expires_at`、`decided_at`、`decided_by`。普通申请通常返回 `state:"pending"` 与待审批过期时间；是否 pending/active 或拒绝由中心裁决，MCP 不修改状态。中心返回的资源、受益人、动作与请求不一致时 → `mcp.center_invalid_response`。

**错误**：中心错误码透传（如 `resource.not_found`、`access.denied`、`validation.failed`、`grant.*`、`auth.password_change_required`）；例如所有者为自己申请时中心返回 `validation.failed`，MCP 原样返回。参数非法（含 `manage_grants`、他人 subject 类字段）→ `mcp.invalid_arguments`。

### 6.4 `feedstock_get_ingest_guide`

**输入**：空对象 `{}`（`additionalProperties:false`）；出现任何字段 → `mcp.invalid_arguments`。

**输出**：`content[0].text` 为唯一 agent 指南 Markdown（`src/internal/agentguide/guide.md`，经 `agentguide.Text()` 嵌入）；无 `structuredContent`、无 `outputSchema`、无 `schema_version`/`request_id`；`isError:false`。结果与 `feedstock-connector-agent guide` 返回同一份文本。

**指南边界**：按 spec §3.4 的 7 块组织（范围、前置/实例、流程、硬约束、命令、错误/停止、自身凭据边界），覆盖工作根、`feedstock-connector-agent --work-root <work_root>` 的 `validate`/`ingest`、`content_hash`、`L1`/`L2`、`discoverability`、完整快照、业务凭据/敏感信息/原文样本禁入、`guide` 再次查看与下载不在范围；不包含当前实例的 PAT、CA、配置、secrets 或已移除命令，不复制完整 `docs/data-governance.md`。`docs/data-governance.md` 仍是人类/所有者完整规范。

**调用**：只读、本地执行，不调用中心、不产生业务查询/审计；不依赖工作根；仍受 `/mcp` 端点认证与 loopback/Host/Origin 限制。返回的指南不包含工作根；工作根由 `feedstock_get_ingest_work_root` 单独返回。工具本身不因工作根缺失而失败。

**错误**：参数非空 → `mcp.invalid_arguments`；传输/认证错误按第 3、4 节。

### 6.5 `feedstock_get_ingest_work_root`

**输入**：空对象 `{}`（`additionalProperties:false`）；出现任何字段 → `mcp.invalid_arguments`。

**输出**：`content[0].text` 为紧凑 JSON `{"work_root":"<宿主数据目录>"}`，`structuredContent` 为同一对象；`outputSchema` 仅含字符串字段 `work_root` 且 `required` 仅 `work_root`；无 `schema_version`/`request_id`；`isError:false`。结果用于宿主机 `feedstock-connector-agent --work-root <work_root> validate/ingest/download`。

**解析规则**：见 §3.4。环境变量 `FEEDSTOCK_CONNECTOR_WORK_ROOT` 非空时优先，其值必须为绝对路径、不含控制字符且清理后不得恰为 `/data`，非法值不回退数据目录而直接返回 `mcp.work_root_unavailable`；否则数据目录清理后不是 `/data` 时返回该目录；容器 `/data` 且无环境变量时返回 `mcp.work_root_unavailable`。任何候选工作根清理后恰为 `/data` 均不得返回；`/data/other` 仍允许。不读取 `install.env`、当前实例指针、PAT 或 CA。

**调用**：只读、本地执行，不调用中心、不产生业务查询/审计；仍受 `/mcp` 端点认证与 loopback/Host/Origin 限制。与 `feedstock_get_ingest_guide` 配合：先阅读指南，再取工作根。

**错误**：工作根不可用 → `mcp.work_root_unavailable`（`{code,message,request_id}` + `isError:true`，安全消息 `The ingest work root is unavailable for this instance.`，不含路径或凭据）；参数非空 → `mcp.invalid_arguments`。

### 6.6 下载不通过 MCP

MCP 不提供任何下载/取数工具，也不接受目标路径。需要原文时，调用方使用检索（`feedstock_search_projects`）或详情（`feedstock_get_project`）结果中的 `project_id`、`file_id` 与 `access_status`，在连接器主机执行宿主机 agent CLI：

```text
feedstock-connector-agent --work-root <work_root> download --project-id <uuid> --file-id <uuid> --out <path> [--force] [--json]
```

- `--work-root` 是当前实例的宿主数据目录（可由 MCP `feedstock_get_ingest_work_root` 返回或由调用方提供）；`download` 必须提供 `--work-root`，不读取当前实例指针、`install.env` 或默认实例，不接受已移除的配置/PAT 参数；实例配置、PAT 与 CA 由 agent CLI 自行读取，不出现在输出中。
- 下载命令校验文件属于项目、向中心申请一次性 ticket、直连连接器取数并校验 SHA-256 后写入宿主机目标文件；权限、L2 授权与连接器在线状态仍由中心/连接器裁决。具体目标路径、覆盖与原子写入规则由连接器 CLI 契约定义（见 [docs/connector.md](../../docs/connector.md) 与 [docs/mcp.md](../../docs/mcp.md)）。
- `feedstock-connector mcp config --client` 输出可直接粘贴的 `mcpServers` 客户端 JSON（URL 为 `http://127.0.0.1:<mcp_port>/mcp`，无 `type`、无 CA 字段）；`--json` 输出 `download_command`（新的 agent CLI 命令）与同构 `mcpServers` 片段及诊断字段（`ca_file`/`ca_fingerprint` 保留供 CLI HTTPS 与手动 CA 信任），供本地客户端与调用方配置。

## 7. 溯源字段

工具结果不是纯摘要文本；每条可定位结果必须保留以下字段：

| 语义 | 字段 | 出现位置 |
| --- | --- | --- |
| source id（来源连接器） | `connector_id` | 检索卡片、项目详情 |
| locator（路径） | `path` | 检索 `matched_files`、项目详情 `files` |
| version / hash | `content_hash` | 检索 `matched_files`、项目详情 `files` |
| freshness（时效/在线状态） | `updated_at`、`connector_online` | 项目卡片、项目详情；文件级 `updated_at` |
| policy（密级/可见性/访问状态） | `classification`、`discoverability`、`access_status`；项目级 `project_max_classification`、`access_summary` | 检索卡片与匹配文件、项目详情与文件 |

- `request_id` 关联中心日志/审计与连接器日志；不把 `q`、`purpose`、`tags` 或查询参数回显到结果中。
- 检索结果的项目卡片即使 `matched_files` 为空也保留连接器、项目级时效/在线状态、密级与访问汇总；文件级溯源来自文件自身通道命中项。未提供 `q` 时卡片不含文件级 locator/hash，文件级信息通过 `feedstock_get_project` 或带 `q` 的检索命中项获得（与中心检索语义一致）。
- 工具调用不新增审计动作：检索按中心规则写 `search.execute`，项目详情写 `project.view`/`file.view`，申请写 `grant.request`（或中心规则判定的 `grant.create`）；两个本地只读工具不调用中心、不产生审计。下载审计由宿主机 `feedstock-connector-agent` 的 `download` 触发的 `ticket.issue` 与连接器核销 `ticket.redeem` 记录。

## 8. 版本策略汇总

- MCP 协议修订：`2025-11-25`（默认）与 `2025-06-18`；以 `initialize` 协商。`2026-07-28` 无握手修订不在本表面范围。
- 工具契约：`spec/mcp/` v1；中心工具结果 `schema_version:"1"`；本地只读工具使用最小包络（无 `schema_version`/`request_id`，guide 无 `outputSchema`）；工具集合与 schema 每个连接器版本固定，无 `listChanged`，不分页。
- 中心/连接器 API：`/api/v1`、`/v1`；MCP 不改变其版本与字段。
- 变更规则：新增可选输出字段属于同版本增量（需更新 `spec/mcp/`、`serverInfo.version` 与测试）；删除/改义字段、改变必填性或错误语义属于破坏性变更，需新契约主版本。稳定版本发布前不提供旧客户端兼容窗口。
- 客户端应在 `serverInfo.version` 变化后重新读取 `tools/list`，并分别校验中心工具的 `schema_version` 与本地只读工具的最小包络。

## 9. 校验点（供实现与测试）

1. 解析 `spec/mcp/**/*.json`；对每个工具的 `inputSchema`、有 `outputSchema` 的工具的 `outputSchema` 与 `schemas/tool-error.json` 执行 JSON Schema 2020-12 `check_schema`。
2. 将实时 `tools/list` 的 `result.tools` 与 `tools.json` 的 `tools` 做 JSON 深度相等比较（含名称、顺序、标题、描述、输入/输出 schema、annotations），且恰含五个工具（3 个中心工具 + 2 个本地只读工具）、无下载工具与治理写工具；嵌入镜像 `src/internal/connector/mcp/contract/{tools,server}.json` 与 `spec/mcp/` 字节一致。
3. `initialize` 结果按 [server.json](server.json) 的 `initialize_result` 校验 `protocolVersion`、`capabilities`、`serverInfo`、`instructions`；`serverInfo.version` 与连接器版本一致；协商逻辑按 4.4 节覆盖 `2025-11-25`、`2025-06-18` 与不支持版本。`instructions` 含“feedstock 数据接入”、`feedstock_get_ingest_guide`、`feedstock_get_ingest_work_root` 与 `feedstock-connector-agent` 的 `guide`/`validate`/`ingest`/`download`，且不含 PAT、CA、`ca trust`、已移除的旧下载二进制命令或实例配置/secrets 文案；示例 `examples/initialize.result.json` 与 `server.json` 一致。
4. 对每个中心工具：用 `examples/<tool>.request.json` 的 `params.arguments` 校验 `inputSchema`；用 `examples/<tool>.result.json` 的 `structuredContent` 校验 `outputSchema` 并确认 `content[0].text` 解析后等于 `structuredContent`；`schema_version:"1"` 与合法 `request_id`。对本地只读工具：guide 的 `content[0].text` 等于 `agentguide.Text()` 且无 `structuredContent`/`outputSchema`；root 的 `content[0].text` 解析后等于 `structuredContent` 且只含 `work_root`、无 `schema_version`/`request_id`，并校验 `outputSchema` 的 `required` 仅 `work_root`。错误示例（含 `work_root_unavailable`）的文本校验 `schemas/tool-error.json`，且错误结果无 `structuredContent`。
5. 端点：`http://127.0.0.1:<mcp_port>/mcp` loopback 允许；非 loopback 对端 `403 access.denied`；`Host` 白名单（大小写不敏感、端口精确）允许 `127.0.0.1:<mcp_port>`/`localhost:<mcp_port>`/`[::1]:<mcp_port>`，`Host` 存在但为空/其他/非法 `403 access.denied`；`Host` 缺失/重复等 HTTP/1.1 畸形请求由 Go HTTP 服务器协议层直接 `400`（仍被拒绝，安全边界不变）；任意 `Origin` `403 access.denied`；`GET`/`DELETE`/`OPTIONS` `405` + `Allow: POST`；`/mcp/` 与 MCP 端口上其他路径 `404`；连接器 HTTPS 端口 `/mcp` 为 `404`；MCP 端口不提供 `/v1/*`、`/health` 与 CORS；`mcp_listen_port` 默认 `listen_port + 1`、不得与 `listen_port` 相同、端口不可绑定时启动失败。
6. 认证：缺失/非法 `Authorization` `401` + `WWW-Authenticate`；错误 PAT `401 auth.token_invalid`；PAT 文件缺失、不可读（含悬空/目录符号链接）、为空或格式非法 `503 service.unavailable`；指向可读普通文件的符号链接可用；自定义 `storage_dir` 时仍按 `connector.json` 目录读取 `<data>/secrets/pat.txt`；错误 PAT 与未配置 PAT 均不调用中心；`initialize`/`tools/list` 同样认证；轮换 PAT 文件后立即生效。
7. 协议：`Accept`/`Content-Type`/`Content-Encoding` 与大小/媒体类型顺序；不支持或缺失 `MCP-Protocol-Version` → `400` + `-32602` + `data.supported`；通知 → `202`；工具错误为 HTTP `200` + `isError:true`；所有响应带 `X-Request-Id` 与 `Cache-Control: no-store`；无 `Mcp-Session-Id`、无 SSE、无 CORS 头。
8. 工具：三个中心工具成功与中心 problem 映射、`request_id` 关联与中心响应 `request_id` 优先、输出字段/溯源字段、未知字段投影丢弃、参数校验失败不访问中心、无下载工具；两个本地只读工具结果形状（guide 原始 Markdown、root 最小 `work_root`）、指南文本与 `agentguide.Text()` 一致、工作根解析矩阵（env 合法/非法不回退、env 或显式覆盖值清理为 `/data` 时不可用、非 `/data` 数据目录含 `/data/other`、容器 `/data` 无 env 返回 `mcp.work_root_unavailable` 且不返回 `/data`）、中心调用计数为 0、仍要求 PAT 与 loopback/Host/Origin 认证、参数必须为空对象；中心慢响应按 15 秒总超时映射 `mcp.center_unreachable`；客户端断开连接时取消进行中的中心请求且不写响应。
9. 敏感信息扫描：日志与错误文本中不出现 PAT、`Authorization`、`q`、`purpose`、`tags`、请求/响应体、原文标记与 `connector_url`；指南、工具描述/结果与 `instructions` 不出现当前实例的凭据/CA/配置/secrets 路径或已移除命令（业务凭据/敏感信息治理规则必须保留在指南与校验错误中），`mcp.work_root_unavailable` 不泄露路径或凭据。
10. 连接器既有 `/v1/projects/ingest`、`/v1/files/content` 行为不回归；连接器 MCP 测试位于 `src/internal/connector/mcp`（`bash scripts/run.sh go test ./src/internal/connector/mcp/... -count=1`，或作为连接器 Go 测试套件的一部分运行）。

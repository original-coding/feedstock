# feedstock MCP 表面契约 v1

> 状态：v1 实现契约 · 2026-12-18
> 业务规则：[docs/current.md](../../docs/current.md)（唯一业务规则来源）
> 基础契约：[spec/README.md](../README.md) · [中心 API](../openapi/center-v1.yaml) · [连接器 API](../openapi/connector-v1.yaml) · [错误模型](../errors.md) · [认证](../auth.md)
> 架构决策：[docs/adr/0010-mcp-surface.md](../../docs/adr/0010-mcp-surface.md)

本文定义独立 agent 侧进程 `feedstock-mcp` 的对外契约：启动配置、stdio 与 Streamable HTTP 传输、认证、协议版本与能力协商、四个工具的输入/输出、错误映射、溯源字段和下载安全边界。MCP 只是新表面，不复制业务裁决；检索、可见性、L2 授权、审批、ticket 与审计仍由中心与连接器按现有契约裁决。

本文是规范正文；[server.json](server.json)、[tools.json](tools.json)、[errors.json](errors.json)、[schemas/tool-error.json](schemas/tool-error.json) 与 [examples/](examples/) 是本文的机器可读镜像。工具名称、描述、输入/输出 schema 以 `tools.json` 为准，错误码表以 `errors.json` 为准；两者与本文必须同步更新。

## 1. 范围与边界

### 1.1 提供的能力

- 传输：本地 MCP 客户端启动的 **stdio** 进程，以及受信网络内的 **Streamable HTTP** 服务。
- 工具：`feedstock_search_projects`、`feedstock_get_project`、`feedstock_request_access`、`feedstock_download_file`。
- 身份：stdio 使用启动时配置的 PAT；HTTP 使用每个请求的 `Authorization: Bearer <PAT>`。PAT 所属用户即调用用户。
- 取数：MCP 向中心申请一次性 ticket，再**直连中心返回的连接器**下载单个完整文件；中心不代理原文。
- 溯源：所有结果保留连接器、路径、hash、更新时间/在线状态、密级、可见性与访问状态。

### 1.2 明确不做

- **不做数据治理 MCP**：不提供接入、快照提交、项目/文件更新、discoverability 修改、连接器或用户管理工具。数据治理由连接器接入流程（`ingest`）与数据治理规范/SKILL 承担，不在本表面。
- **不做检索 CLI 或检索 SKILL**：`feedstock-mcp` 只是 MCP 服务，不提供命令行检索子命令。
- **不代他人操作**：不提供代他人申请、主动给他人/用户组授权、审批、拒绝、撤销或 `manage_grants` 入口；`feedstock_request_access` 的受益人固定为当前 PAT 所属用户。
- **不接受客户端自报角色或权限**：不接收 role、permissions、owner、actor、subject、user_id 等身份参数；任何权限、密级、可见性与访问状态都由服务端按当前数据裁决。
- **中心不代理原文**：不新增中心取数端点、不让中心缓存或转发文件字节；MCP 不把原文上传给中心，也不通过中心转发下载。
- **不新增中心 API、权限、角色或审计动作**：只调用现有中心与连接器端点；审计仍由中心与连接器按 [audit-actions.md](../audit-actions.md) 记录。
- **不默认跳过 TLS 校验**：不提供关闭证书/主机名校验的参数或环境变量；非回环监听必须提供 TLS 证书。
- **不实现治理/管理类 MCP 协议特性**：不使用服务端发起请求、sampling、elicitation、roots、tasks、logging、progress、subscriptions 或 `listChanged` 通知；不实现 SSE 响应流、GET 流或会话。
- **不支持项目 ZIP、HTTP Range 或断点续传**：每次下载只取单个完整文件。
- **不支持浏览器 CORS 预检**：不支持 `OPTIONS` 预检；浏览器直连不在支持范围，需通过后端代理或本地 stdio。
- **不做共享下载目录的多租户隔离或远程文件交付**：HTTP 共享模式下所有调用写入服务主机同一 `--download-dir`，文件访问控制由部署方通过主机权限负责；远程交付与多租户隔离不在本表面范围。
- **不支持 MCP `2026-07-28` 无握手修订**：见第 4.1、4.2 节版本策略。

### 1.3 与现有契约的关系

- 业务规则以 [docs/current.md](../../docs/current.md) 为准；本契约不改变权限、可见性、密级、审批、ticket 或审计语义。
- 中心与连接器的字段、错误码沿用 [spec/README.md](../README.md)、[errors.md](../errors.md)、[auth.md](../auth.md) 与两份 OpenAPI；MCP 只新增传输与协议适配、`mcp.*` 本地错误码和结果封装。
- 本目录自包含本表面的完整契约；业务规则、权限模型与审计动作仍以既有文档为准，不因本契约改变。

## 2. 机器可读文件与示例

| 文件 | 内容 |
| --- | --- |
| [server.json](server.json) | 协议版本策略、`initialize_result` 模板（`protocolVersion`、`capabilities`、`serverInfo`、`instructions`）、工具顺序 |
| [tools.json](tools.json) | `tools/list` 结果的精确镜像：四个工具的名称、标题、描述、`inputSchema`、`outputSchema`、annotations |
| [errors.json](errors.json) | 工具错误文本结构、`mcp.*` 本地工具错误码、HTTP 传输 problem 码与复用码映射 |
| [schemas/tool-error.json](schemas/tool-error.json) | 工具错误结果 `content[0].text` 中 JSON 对象的 2020-12 Schema |
| [examples/](examples/) | `initialize` 与四个工具的 JSON-RPC 请求/结果示例，以及中心错误与参数错误示例 |

- `tools.json` 就是 `tools/list` 的 `result`（`{"tools":[...]}`），顺序固定；`tools/list` 不得返回 `nextCursor` 或额外工具。
- 示例中的 `content[0].text` 是 `structuredContent` 的紧凑 JSON 序列化；测试应解析后比较 JSON 值。
- 示例为合成数据，不含真实 PAT、ticket、密码或项目数据。

## 3. 进程、CLI 与配置

### 3.1 二进制与命令行

构建产物为 `feedstock-mcp`；服务端 `serverInfo.name` 固定为 `feedstock_mcp`，工具名使用下划线连接（`feedstock_search_projects` 等），不提供中划线工具名。版本以 [server.json](server.json) 的 `server_info.version` 为准（当前 `0.1.0`）。

```text
feedstock-mcp [--transport stdio|http] [options]
feedstock-mcp --help
feedstock-mcp --version
```

- 默认 `--transport stdio`；值只允许 `stdio` 或 `http`。
- 值型参数同时支持 `--flag value` 与 `--flag=value`；`--allowed-origin` 可重复。
- 不支持位置参数；未知参数、非法枚举或缺失值 → 退出码 `2`，错误说明写 stderr，不打印秘密。
- `--version` 向 stdout 输出一行 `feedstock-mcp 0.1.0` 后以 `0` 退出；版本必须与 `serverInfo.version`、发布包 BUILD-INFO 一致。
- `--help` 向 stdout 输出用法、全部参数与环境变量、默认值和安全约束后以 `0` 退出；`--help` 不输出任何配置值或秘密。`--help`/`--version` 不要求中心地址、PAT 或下载目录等配置，也不发起网络请求。
- 启动配置校验失败 → 退出码 `2`；启动后运行期致命错误（如监听失败）→ 退出码 `1`；正常关闭、stdin EOF、`--help`、`--version` → `0`。
- `SIGINT`/`SIGTERM`：尽力优雅关闭后以 `0` 退出；stdio 在 stdin EOF 时以 `0` 退出。

### 3.2 参数与环境变量

| 配置 | 启动参数 | 环境变量 | 默认 | 适用与约束 |
| --- | --- | --- | --- | --- |
| 传输 | `--transport` | `FEEDSTOCK_MCP_TRANSPORT` | `stdio` | `stdio` 或 `http` |
| 中心基地址 | `--center-url` | `FEEDSTOCK_CENTER_URL` | 无（必填） | 仅 `https://` 源站；见 3.3 |
| PAT 文件 | `--pat-file` | `FEEDSTOCK_MCP_PAT_FILE` | 无 | 仅 stdio；PAT 来源之一 |
| PAT 值 | 不提供 | `FEEDSTOCK_MCP_PAT` | 无 | 仅 stdio；PAT 来源之一；不提供 `--pat` 参数 |
| CA 信任锚 | `--ca-file` | `FEEDSTOCK_MCP_CA_FILE` | 无 | 可选；PEM；设置后作为唯一信任锚 |
| 下载目录 | `--download-dir` | `FEEDSTOCK_MCP_DOWNLOAD_DIR` | 无（必填） | 两种传输均必填；专用目录；见 3.4 与第 7 节 |
| HTTP 监听 | `--listen` | `FEEDSTOCK_MCP_LISTEN` | `127.0.0.1:8765` | 仅 http；`host:port`；见 3.5 |
| 入站 TLS 证书 | `--tls-cert` | `FEEDSTOCK_MCP_TLS_CERT` | 无 | 仅 http；PEM；非回环监听必填 |
| 入站 TLS 私钥 | `--tls-key` | `FEEDSTOCK_MCP_TLS_KEY` | 无 | 仅 http；PEM；与 `--tls-cert` 成对 |
| 允许的 Origin | `--allowed-origin`（可重复） | `FEEDSTOCK_MCP_ALLOWED_ORIGINS`（逗号分隔） | 空 | 仅 http；空表示拒绝任何带 `Origin` 的请求 |
| 最大下载字节数 | `--max-download-bytes` | `FEEDSTOCK_MCP_MAX_DOWNLOAD_BYTES` | `1073741824`（1 GiB） | 两种传输；整数 `1..9223372036854775807` |

约定：

- 优先级：启动参数 > 环境变量。PAT 采用「文件来源 > `FEEDSTOCK_MCP_PAT`」：若存在 PAT 文件配置（`--pat-file` 或 `FEEDSTOCK_MCP_PAT_FILE`），只读取该文件；否则读取 `FEEDSTOCK_MCP_PAT`；两者同时存在时文件优先，不视为错误。`FEEDSTOCK_MCP_PAT` 同样去除首尾空白；去空白后为空视为未提供；长度与字符规则同 PAT 文件。
- PAT 文件：必须是可读普通文件；按 UTF-8/ASCII 读取，去除首尾空白与 CR/LF 后必须为 1..4096 字节且不含控制字符；空文件、目录、不可读或含控制字符 → 退出码 `2`。建议 POSIX 权限 `0600`；MCP 不修改该文件权限，也不读取 PAT 文件后将其写回。
- stdio 模式必须提供 PAT（文件或环境变量）；两者都没有 → 退出码 `2`。stdio 不在启动时向中心验证 PAT：初始化与工具列表可离线完成（仍须通过 center URL 语法、PAT 存在性与下载目录校验），工具调用时的鉴权结果由中心决定。
- HTTP 模式忽略 `FEEDSTOCK_MCP_PAT` 与 `FEEDSTOCK_MCP_PAT_FILE`，不使用任何启动期 PAT 作为回退身份；每个请求必须自带 `Authorization: Bearer <PAT>`。显式传入 `--pat-file` 的 HTTP 启动 → 退出码 `2`。
- 与当前传输无关的**显式**启动参数 → 退出码 `2`（例如 stdio 模式传 `--listen`、`--tls-cert`、`--tls-key`、`--allowed-origin`，或 http 模式传 `--pat-file`）。与当前传输无关的环境变量被忽略，不参与校验。
- 不提供配置文件、配置发现、自动生成证书或自动下载 CA。超时与请求体/消息上限为固定契约值（见 4.7），不提供调优参数。

### 3.3 中心地址与出站 TLS / CA 信任

- `--center-url` / `FEEDSTOCK_CENTER_URL`：绝对 `https://` URL，必须含 host；不得含 userinfo、query、fragment 或非 `/` 路径；长度 ≤ 2048；末尾 `/` 忽略。MCP 在其后拼接 `/api/v1/...`（例：`https://localhost:8443`）。不满足 → 退出码 `2`。
- 所有出站连接（中心 API 与连接器取数）**必须**使用 HTTPS，并校验证书链与主机名；最低 TLS 1.2。没有关闭校验的参数、环境变量或默认回退路径；禁止 `InsecureSkipVerify` 等价行为。
- 信任锚：设置了 `--ca-file` 时，只使用该 PEM 文件中的证书作为信任锚（不叠加系统根）；未设置时使用系统信任根（遵循运行平台/运行时的系统信任配置）。中心与连接器共用同一组信任锚（部署 CA 同时签发中心与连接器证书）。
- CA 文件不可读、无有效 PEM 证书或解析失败 → 退出码 `2`。MCP 不自动从中心下载或安装 CA，也不修改系统信任库；运维/使用者可从中心公开的 `GET /api/v1/ca` 获取部署 CA 证书，核对 `X-Feedstock-CA-SHA256` 指纹后保存为文件并通过 `--ca-file` 配置（或在已由系统信任时依赖系统根）。首次信任不能仅凭一次未验证的下载静默建立。
- 出站请求不跟随 HTTP 重定向（`3xx` 按无效响应处理）；不读取 `HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY` 等代理环境变量；需要代理时由部署层透明转发。
- 连接器地址来自中心签发的 ticket 响应（`connector_url`），MCP 只校验其为合法 `https://` 取数地址（无 userinfo、无 fragment），不把它当作信任锚来源。

### 3.4 下载目录校验

- `--download-dir` / `FEEDSTOCK_MCP_DOWNLOAD_DIR` 必须显式提供，两种传输都必填；没有默认目录，不使用 cwd、临时目录或 `$HOME`。
- 相对路径按进程 cwd 解析为绝对路径；解析符号链接后必须指向目录。
- 目录不存在：以 `0700` 创建（必要时递归创建父目录），并确保最终目录权限为 `0700`；后续 `saved_path` 使用解析后的绝对路径。
- 目录已存在：POSIX 上必须是当前有效用户拥有的目录且权限恰为 `0700`（不得有 group/other 位）；否则启动失败、退出码 `2`，不擅自修改既有目录权限。Windows 上跳过 POSIX 属主/权限位检查，按用户配置目录与 ACL 管理。
- 目录必须是专用于 MCP 下载的目录；不得指向文件系统根目录（`/`）或与其他进程共享的通用目录。启动失败与工具错误均不泄露下载目录外的路径。

### 3.5 HTTP 监听与入站 TLS

- `--listen` 格式 `host:port`（IPv6 用 `[addr]:port`），端口 `1..65535`；默认为回环 `127.0.0.1:8765`。
- 回环判断：host 为 `localhost`（大小写不敏感）或回环 IP（`127.0.0.0/8`、`::1`）；空 host、`0.0.0.0`、`::` 及其他地址均视为非回环。
- 非回环监听**必须**同时提供 `--tls-cert` 与 `--tls-key`，由 MCP 直接提供 HTTPS；缺少任一或只有其一 → 退出码 `2`。回环监听可省略 TLS（仅本机明文 HTTP）；回环监听同时提供证书与私钥时也以 HTTPS 提供服务。
- 入站 TLS：PEM 证书与私钥必须匹配且可解析；最低 TLS 1.2；不要求客户端证书。不支持通过 `X-Forwarded-*`、`Forwarded` 等转发头推断外部协议、来源或 TLS 状态；如由反向代理终止 TLS，应让 MCP 只监听回环。
- `--allowed-origin` / `FEEDSTOCK_MCP_ALLOWED_ORIGINS`：每项必须是 `scheme://host[:port]` 形式的源（可带末尾 `/`，不得含路径、userinfo、query 或 fragment）；比较时对 scheme 与 host 大小写不敏感、端口精确匹配、忽略末尾 `/`。空列表表示拒绝任何携带 `Origin` 的请求；`Origin: null` 视为不允许。
- 监听失败（端口占用、无权限）→ 退出码 `1`。

## 4. 协议、传输与版本

### 4.1 支持的协议修订

- 本表面实现**初始化握手时代**的 MCP 修订：`2025-11-25`（该时代最新、默认）与 `2025-06-18`。两个修订在本表面所需的传输、生命周期与 tools 能力上一致；差异不影响本契约。
- 不支持 `2026-07-28` 及之后的「无握手、逐请求 `_meta` 元数据」修订：不实现 `server/discover`、`resultType`、`Mcp-Method`/`Mcp-Name` 请求头、`subscriptions/listen` 或逐请求版本校验。客户端必须以 `initialize` 握手接入；仅支持现代修订的客户端会收到版本不支持或未初始化错误。
- 协议修订只约束 MCP JSON-RPC 表面；中心/连接器仍是 v1 HTTP API（`/api/v1`、`/v1`）。

### 4.2 能力、生命周期与工具列表版本策略

- 服务端只声明 `tools` 能力：`{"tools":{"listChanged":false}}`。不声明 `resources`、`prompts`、`logging`、`completions`、`experimental`、`tasks` 或任何扩展；不发送 `notifications/tools/list_changed`。
- 服务端不向客户端发起任何 JSON-RPC 请求或通知（除对客户端请求的响应外）；不使用 sampling、elicitation、roots、progress 或 logging。客户端声明的 capabilities 只做结构校验，不启用任何功能。
- 工具列表在每个二进制版本内固定：名称、顺序、描述与输入/输出 schema 必须与 [tools.json](tools.json) 完全一致；不随用户、角色或连接状态变化，不分页，不返回 `nextCursor`。工具集合变化必须发布新的 MCP 服务版本并同批更新 `spec/mcp/`。
- 每用户可见的工具集合相同；某个用户能检索/申请/下载哪些资源完全由中心与连接器裁决，不由工具列表表达。
- 结果契约版本：所有成功工具结果包含 `schema_version: "1"`。新增可选输出字段可作为同版本增量；删除/改义字段、改变必填性或错误语义属于破坏性变更，需要新的契约主版本与 ADR。当前不承诺稳定版本发布前的旧客户端兼容。
- `serverInfo.version`、`--version` 与发布包版本一致；客户端可用版本变化判断是否重新读取 `tools/list`（无 `listChanged` 通知）。`instructions` 与 [server.json](server.json) 一致。

### 4.3 stdio 传输

- 客户端启动 `feedstock-mcp`（默认 stdio），通过 stdin/stdout 交换 JSON-RPC 2.0；**每条消息一行 UTF-8 JSON，不得含内嵌换行**；stdout 只写协议消息，每条响应一行并以换行结束、及时刷新。
- stderr 可写日志（见 4.6）；stdout 不得出现日志、横幅、进度或调试文本。`--help`/`--version` 是仅有的非协议 stdout 输出。
- 单行上限 1 MiB（含换行前的 JSON 字节）；超限行丢弃并向 stdout 写一个 `-32700` 错误（`id: null`），继续处理后续行。空行/纯空白行忽略；非法 JSON 行写 `-32700`；非法 UTF-8 视为非法 JSON。
- 生命周期：第一个非 `ping` 请求必须是 `initialize`；在此之前只接受 `initialize` 与 `ping`，其他请求返回 `-32600`（未初始化），通知按 4.5 处理。`initialize` 成功后接受 `tools/list`、`tools/call`、`ping`；即使尚未收到 `notifications/initialized` 也接受工具请求（避免客户端时序差异）。重复 `initialize` 返回 `-32600`。
- 消息按到达顺序处理；工具调用可串行或并发执行（由实现决定），响应按 JSON-RPC `id` 关联，客户端不得依赖响应顺序。`notifications/cancelled` 被接受并忽略，不中断已在执行的工具调用（本表面不提供取消语义）；不发送进度通知。
- stdin EOF 时停止读取、等待/中止在途调用后以 `0` 退出。stdout 写失败（如管道关闭）按运行期错误以 `1` 退出。

### 4.4 Streamable HTTP 传输

**端点与形态**

- 单个 MCP 端点：`POST /mcp`（监听地址来自 `--listen`）。其他路径返回 `404`；非 `POST` 方法返回 `405` 且带 `Allow: POST`。查询字符串不使用。
- **无状态、无会话**：不签发 `Mcp-Session-Id`；请求中的 `Mcp-Session-Id`、`Last-Event-ID` 忽略。不维护连接级或会话级状态；每个 POST 独立鉴权与处理。重复 `initialize` 或未先 `initialize` 就调用 `tools/list`/`tools/call` 均可处理（客户端仍应先 `initialize` 并发送协商后的 `MCP-Protocol-Version`）。
- 只返回单个 JSON 对象（`Content-Type: application/json`）；**不提供 SSE 流**，不返回 `text/event-stream`，不发送服务端通知或请求。因此 `GET` 不提供 SSE 流 → `405`（`Allow: POST`）；`DELETE` 不支持会话终止 → `405`（`Allow: POST`）。客户端必须容忍服务端始终返回 JSON。
- 请求体：单个 JSON-RPC 请求或通知，UTF-8，≤ 1 MiB；不支持 JSON-RPC 批处理数组。`Content-Encoding` 必须缺省或为 `identity`。

**请求头**

| 头 | 要求 | 说明 |
| --- | --- | --- |
| `Content-Type` | 必须 | `application/json`（可带 `charset=utf-8`）；否则 `415` |
| `Accept` | 必须 | 必须使 `application/json` 可接受（通常为 `application/json, text/event-stream`）；否则 `406` |
| `Authorization` | 每个 POST 必须 | `Bearer <PAT>`；缺失或格式非法 → `401` |
| `MCP-Protocol-Version` | 非 `initialize` 请求必须；`initialize` 可选 | 值必须是受支持修订；见 4.5 |
| `Origin` | 可选 | 若存在必须匹配 `--allowed-origin` 之一；否则 `403` |
| `Mcp-Session-Id` | 不使用 | 忽略；不签发、不回显 |
| `Mcp-Method` / `Mcp-Name` | 不使用 | 不是本修订要求；忽略 |

- 不支持 CORS：不返回 CORS 响应头，`OPTIONS` 返回 `405`。
- 客户端可发送 `X-Request-Id`，服务端不使用；服务端为每个 HTTP 请求生成传输 `request_id`，在响应头 `X-Request-Id` 返回（见第 5 节）。
- `Authorization` 按 HTTP Bearer 规则解析：scheme 大小写不敏感，`Bearer` 后为一个或多个空白加一个非空 token（token 不含空白），否则按非法格式处理；不校验 token 前缀。认证顺序：先校验 Authorization 头存在与格式，再调用中心 `POST /api/v1/auth/me` 验证 PAT；不缓存验证结果。`tools/list` 也要求有效 PAT；`tools/call` 的权限仍由中心逐次裁决。`/auth/me` 对需改密用户返回成功，因此该类用户可列工具，但工具调用会收到中心 `auth.password_change_required` 工具错误。
- 传输层鉴权失败响应：使用 `application/problem+json`（字段与 [problem.json](../schemas/problem.json) 一致）。缺少 `Authorization` → `401 auth.login_required`；`Authorization` 不是合法 `Bearer <token>` → `401 auth.token_invalid`；两者都带 `WWW-Authenticate: Bearer realm="feedstock-mcp"`。中心 `/auth/me` 返回 4xx/5xx problem 时，镜像其 HTTP 状态、`code`、`request_id` 与安全说明；`401` 同样带 `WWW-Authenticate`。`/auth/me` 不可达、非 problem 响应或缺少合法 `user_id` → `503 service.unavailable`（安全说明，不泄露内部细节）。

**响应状态**

| 场景 | HTTP | 响应体 |
| --- | --- | --- |
| JSON-RPC 请求的普通结果、工具成功或 `isError:true`、`-32601`、`-32602`、`-32603` | `200` | JSON-RPC 响应（`application/json`） |
| 已接受的通知 | `202` | 空 |
| 非法 JSON / 非法 UTF-8 | `400` | JSON-RPC 错误 `-32700`，`id: null` |
| 非法 JSON-RPC 信封、批处理、非法 `id` | `400` | JSON-RPC 错误 `-32600`；可确定时回显 `id`，否则 `null` |
| 非 `initialize` 请求缺少/使用不支持的 `MCP-Protocol-Version`；`initialize` 携带不支持的该头 | `400` | JSON-RPC 错误 `-32602`，`data: {"supported":[...],"requested":...}`；`id` 为请求 `id` 或 `null` |
| 缺少/非法 `Authorization`；中心鉴权拒绝；中心鉴权不可用 | `401`/`403`/`5xx` | `application/problem+json`（见上） |
| `Origin` 不在允许列表 | `403` | problem `mcp.origin_forbidden` |
| `Accept` 不可接受 | `406` | problem `mcp.not_acceptable` |
| `Content-Type`/`Content-Encoding` 不支持 | `415` | problem `mcp.unsupported_media_type` |
| 请求体超过 1 MiB | `413` | problem `mcp.request_too_large` |
| 路径为 `/mcp` 且方法非 `POST`（含 `GET`/`DELETE`/`OPTIONS`） | `405` | problem `mcp.method_not_allowed` + `Allow: POST` |
| 路径不是 `/mcp`（先于方法检查） | `404` | problem `resource.not_found` |
| 传输层未预期错误 | `500` | problem `internal.error` |

- 处理顺序固定为：路径/方法 → `Origin` → `Content-Type`/`Accept`/`Content-Encoding` → `Content-Length` 超限检查（`413`）→ Authorization 头存在与格式 → 中心 `/auth/me` 鉴权 → 读取请求体（分块读取超限时 `413`）与 JSON 解析/JSON-RPC 信封 → `MCP-Protocol-Version` → 方法分发。
- 所有 HTTP 响应（含 problem 与 `202`）带 `X-Request-Id` 响应头与 `Cache-Control: no-store`；传输 problem 还带 `request_id`。`202` 无响应体，不设 `Content-Type`。
- problem 的 `type` 为 `urn:feedstock:error:<code>`，`instance` 可等于 `request_id`；不返回原始异常、堆栈或上游响应体。

请求示例（`<PAT>` 为实际令牌占位；`initialize` 上 `MCP-Protocol-Version` 可省略）：

```http
POST /mcp HTTP/1.1
Host: 127.0.0.1:8765
Content-Type: application/json
Accept: application/json, text/event-stream
Authorization: Bearer <PAT>

{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"example-agent","version":"1.0.0"}}}
```

```http
POST /mcp HTTP/1.1
Host: 127.0.0.1:8765
Content-Type: application/json
Accept: application/json, text/event-stream
Authorization: Bearer <PAT>
MCP-Protocol-Version: 2025-11-25

{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"feedstock_search_projects","arguments":{"q":"年度报告","top_k":5}}}
```

- 上述两个请求分别返回 `200` + JSON-RPC（无 `Mcp-Session-Id`）；后续请求必须带 `MCP-Protocol-Version`。通知（如 `notifications/initialized`）返回 `202` 空响应体。
- HTTP 客户端断开连接时，服务端取消该请求的上下文并尽力停止在途工具调用（下载失败路径同样清理临时文件），不发送 JSON-RPC 响应；MCP 不发送进度或结果通知。

### 4.5 协议版本协商与 JSON-RPC 方法

**版本协商**

- `initialize` 请求的 `params.protocolVersion`：若为 `2025-11-25` 或 `2025-06-18`，`result.protocolVersion` 原样回显；否则返回服务端最新支持版本 `2025-11-25`（MCP 版本协商语义；客户端若不支持返回版本应断开）。`initialize` 不对不支持的请求版本返回 JSON-RPC 错误。
- HTTP 上，`MCP-Protocol-Version` 在非 `initialize` 请求中必须存在，且去除首尾空白后精确属于 `{2025-11-25, 2025-06-18}`；缺失或值不支持 → `400` + JSON-RPC `-32602`，`data.supported` 列出服务端支持版本，`data.requested` 为请求头值（缺失时为 `null`）。服务端无会话，不核对它是否与某次 `initialize` 的结果一致；客户端必须发送协商出的版本。
- `initialize` 上该头可选；若存在，必须属于支持集合（否则同样 `400 -32602`），但结果版本仍按请求体协商。
- 例：`MCP-Protocol-Version: 2026-07-28` → `400` + `-32602`，`data.supported` 为 `["2025-11-25","2025-06-18"]`。

**方法表**

| 方法 | 类型 | 行为 |
| --- | --- | --- |
| `initialize` | 请求 | 校验参数；返回 `protocolVersion`、`capabilities`、`serverInfo`、`instructions`（字段来自 [server.json](server.json)）。stdio 必须最先调用；HTTP 无状态可任意时刻调用。 |
| `notifications/initialized` | 通知 | 接受；stdio 不输出；HTTP `202`。 |
| `ping` | 请求 | 返回 `{}`；stdio 在 `initialize` 前也接受；无副作用。 |
| `tools/list` | 请求 | 返回 `{"tools":[...]}`，与 [tools.json](tools.json) 完全一致；无分页。 |
| `tools/call` | 请求 | 校验 `params`；执行工具；成功或工具错误都返回 `result`（见第 5、6 节）。 |
| `notifications/cancelled` | 通知 | 接受并忽略；不取消在途调用；HTTP `202`。 |
| 其他通知 | 通知 | 接受并忽略；stdio 不输出；HTTP `202`。 |
| 其他请求方法 | 请求 | `-32601`（Method not found）；stdio 输出一行错误；HTTP `200` + JSON-RPC 错误。 |

**参数校验**

- JSON-RPC 信封：`jsonrpc` 必须为 `"2.0"`，`method` 为非空字符串。请求 `id` 必须是字符串或整数（不接受 `null`、布尔、对象、数组、小数）；缺 `id` 为通知。响应原样回显请求 `id` 与类型；无 `id` 的非法信封返回 `-32600`/`id: null`。
- `initialize`：`params` 必须为对象，含 `protocolVersion`（字符串）、`capabilities`（对象）、`clientInfo`（对象，含 `name`、`version` 字符串，可选 `title`）；未知字段忽略；缺失或类型错误 → `-32602`。
- `ping`：忽略 `params`（可为空或对象）。
- `tools/list`：`params` 可省略、为空对象，或仅含被忽略的 `_meta` 对象；出现 `cursor` 或其他字段 → `-32602`。
- `tools/call`：`params` 必须为对象，含 `name`（字符串）与可选 `arguments`（对象，缺省 `{}`）；允许被忽略的 `_meta`；其他字段 → `-32602`。未知工具 → `-32602`（`Unknown tool: <name>`）。`arguments` 不是对象 → `-32602`；是对象但不符合工具 schema/语义 → 工具错误 `mcp.invalid_arguments`（`isError:true`），不是 JSON-RPC 错误。
- 通知：`params` 结构与内容忽略。

**JSON-RPC 错误码**

| 码 | 含义 | 使用场景 |
| --- | --- | --- |
| `-32700` | Parse error | 非法 JSON/UTF-8 |
| `-32600` | Invalid Request | 非法信封、批处理、非法 `id`、stdio 未初始化或重复 `initialize` |
| `-32601` | Method not found | 未知请求方法 |
| `-32602` | Invalid params | 方法参数结构不合法、未知工具、`tools/list` 含 `cursor`、协议版本头不支持 |
| `-32603` | Internal error | JSON-RPC 分发层未预期错误；不返回内部细节 |

工具执行失败不使用这些码，而使用 `isError:true` 的工具结果（第 5 节）。

### 4.6 日志与最小披露

- 日志只写 stderr；stdout 仅协议消息（或 `--help`/`--version`）。
- 允许记录的字段：时间、级别、事件名、transport、tool 名、`request_id`、错误码、HTTP 状态/耗时、字节数、`file_id`、`project_id`、`connector_id`。是否结构化（如 JSON 行）由实现决定。
- **不得**写入日志、错误文本或 stdout：PAT、`Authorization` 头、ticket、密码、连接器凭据、下载原文/片段、请求或响应体、`q`、`purpose`、`tags`、文件路径、`Content-Disposition`、`connector_url`、中心/连接器原始错误体、堆栈或数据库语句。
- 工具错误文本只包含 `code`、`message`（安全说明，≤512 字符）与 `request_id`；不回显参数值、请求体或原始响应。中心/连接器的 `detail` 仅在其为约定问题字段时可用于 `message`，并须截断、去除控制字符。
- ticket 只在内存与发往连接器的 `Authorization` 头中出现；不写入结果、文件、日志或 URL。PAT 只发往中心，绝不发往连接器。
- 下载原文只出现在临时文件与校验通过后的最终文件中；失败路径删除临时文件，不把原文写入日志或错误。

### 4.7 固定超时与上限

以下为契约固定值，不提供配置项：

| 项 | 值 |
| --- | --- |
| JSON-RPC 消息 / HTTP 请求体上限 | 1 MiB |
| 中心 API 单次请求总超时 | 15 秒 |
| 连接器下载连接/TLS 握手超时 | 10 秒 |
| 连接器下载响应头超时 | 30 秒 |
| 单次下载总超时 | 30 分钟 |
| HTTP 入站读请求头超时 | 10 秒 |
| HTTP 入站读请求体超时 | 30 秒 |
| HTTP 入站空闲连接超时 | 120 秒 |
| HTTP 入站写超时 | 不设（由工具内部超时约束） |
| 最大下载字节数 | 默认 1 GiB，可用 `--max-download-bytes` 配置 |

## 5. 请求 ID、结果封装与错误映射

### 5.1 `request_id`

- 每个工具调用生成一个 `request_id`：小写 UUID v4 字符串（36 字符，匹配 `^[A-Za-z0-9_.-]{1,128}$`）。HTTP 模式下，每个 HTTP POST 生成传输 `request_id` 并在 `X-Request-Id` 响应头返回；若该 POST 是合法的 `tools/call`，同一 ID 即工具调用的 `request_id`。stdio 模式为每个工具调用生成独立 ID。
- 工具调用对中心与连接器的每次 HTTP 请求都发送 `X-Request-Id: <request_id>`（传输层 `/auth/me` 使用传输 ID）。响应若返回合法 `request_id`（problem 的 `request_id` 或 `X-Request-Id`），以响应值为准；缺失或非法时回退为本次生成的 ID。
- 成功结果与工具错误都包含 `request_id`；传输 problem 也包含。它用于关联中心日志/审计与下载请求。

### 5.2 成功结果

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
- `code` 使用中心/连接器返回的稳定错误码，或 [errors.json](errors.json) 的 `mcp.*` 本地码；不新增中心错误码。
- `message` 为安全说明，≤512 字符，不含参数值、凭据、ticket、原文或原始响应体。中心/连接器 problem 优先使用其 `detail`，否则 `title`，否则固定安全说明；本地校验使用 `invalid arguments: <field>: <reason>[; ...]`。
- HTTP 模式下，工具错误仍是 HTTP `200` 的 JSON-RPC 响应（`result.isError=true`）；只有传输层失败（鉴权、Origin、媒体类型、版本头、请求体过大、方法/路径）使用非 200 或 problem。

### 5.4 中心 problem 映射

工具调用期间中心返回的 `application/problem+json`：

- 保留中心 `code` 与 `request_id`；`message` 取安全的 `detail`/`title`；不转发 `errors` 列表、原始 body、堆栈或内部字段。
- 覆盖中心全部现有错误码（[errors.md](../errors.md)），包括 `auth.*`、`access.denied`、`resource.not_found`、`validation.failed`、`connector.offline`、`grant.*`、`ticket.*`、`service.unavailable`、`internal.error` 等。不新增映射表；不把中心 4xx/5xx 转成 JSON-RPC 错误。
- 中心返回非 2xx 且不是合法 problem、`3xx`（不跟随）、2xx 但 JSON 非法/缺少必需字段/`schema_version` 不是 `"1"`（适用处）或 ticket 字段非法 → `mcp.center_invalid_response`。
- 连接中心失败（DNS/TCP/TLS 校验/超时/连接中断，未收到完整响应）→ `mcp.center_unreachable`；不泄露 TLS 细节或 URL。
- 中心 `errors` 的字段信息不进入 MCP 错误；调用方可按 `code` 重试或改用其他参数。

### 5.5 连接器 problem 映射

下载阶段连接器返回的 `application/problem+json`：

- 保留连接器 `code` 与 `request_id`（例如 `ticket.expired`、`ticket.used`、`service.unavailable`、`resource.not_found`）；`message` 规则同上。
- 非 2xx 且不是合法 problem、`3xx`、2xx 但 `Content-Type` 非 `application/octet-stream`、`Content-Encoding` 非 `identity`、畸形响应或 ticket 的 `connector_url` 非法 → 分别使用 `mcp.connector_invalid_response` 或 `mcp.center_invalid_response`（ticket 字段属于中心响应）。
- 连接失败、TLS 校验失败或响应头超时 → `mcp.connector_unreachable`（`connector.offline` 由中心在签发 ticket 时返回，两者不混用）。
- 本地安全/校验失败使用 [errors.json](errors.json) 的 `mcp.*` 码；不把本地失败伪装成中心或连接器错误码。

### 5.6 本地错误码

完整定义与触发条件以 [errors.json](errors.json) 为准：

| code | 触发 |
| --- | --- |
| `mcp.invalid_arguments` | 工具参数未通过 schema 或语义校验（含未知字段、`manage_grants`、范围/长度/UUID/RFC3339 错误） |
| `mcp.center_unreachable` | 调中心时未收到完整 HTTP 响应 |
| `mcp.center_invalid_response` | 中心响应非法、重定向、缺字段、ticket/connector_url 非法或 `schema_version` 不支持 |
| `mcp.connector_unreachable` | 直连连接器时连接/TLS/响应头失败 |
| `mcp.connector_invalid_response` | 连接器响应非法、重定向、媒体类型/编码不支持或畸形 problem |
| `mcp.download_path_invalid` | 连接器 `Content-Disposition` 文件名不安全，或防御性目标路径校验失败 |
| `mcp.download_too_large` | 响应超过最大下载字节数 |
| `mcp.download_incomplete` | 读取响应体失败/超时或字节数少于 `Content-Length` |
| `mcp.download_hash_mismatch` | 响应头 hash 或实际字节 SHA-256 与 `ticket.file_hash` 不一致 |
| `mcp.download_write_failed` | 临时文件/权限/重命名、目标非普通文件或目标目录 I/O 失败 |
| `mcp.internal_error` | 工具执行期间未预期的内部错误 |

- 唯一本地复用的中心码：`resource.not_found`。`feedstock_download_file` 在项目详情成功但 `file_id` 不在该项目可见文件列表中时本地返回它，避免泄露文件是否存在于其他项目；语义与中心不可见一致。
- 参数校验不通过时不发起任何中心/连接器请求；`request_id` 为本次工具调用生成的 ID。
- 未预期的内部错误不返回堆栈、内部路径或原始错误；只返回 `mcp.internal_error`、安全说明与 `request_id`。

## 6. 工具契约

通用约定：

- 工具名、标题、描述、输入/输出 schema 与顺序以 [tools.json](tools.json) 为准；所有顶层输入对象 `additionalProperties:false`，未知字段一律 `mcp.invalid_arguments`。`annotations` 只是给客户端的提示，不构成权限或安全保证；安全边界以本契约与中心裁决为准。
- 字符串长度按 Unicode 码点计；JSON 整数接受零小数部分的数字，拒绝布尔/字符串/非整数；UUID 接受 8-4-4-4-12 十六进制（大小写不敏感），全零 UUID 视为非法参数（`mcp.invalid_arguments`），有效 UUID 发送前归一为小写规范形式；RFC 3339 时间解析后归一为 UTC 的 RFC 3339 字符串（`Z`；含小数秒则保留，最多纳秒）发送。
- 中心返回结果中的字段名、枚举与数值语义沿用现有 schema；MCP 只增加 `schema_version` 与 `request_id`（检索结果本身已有 `schema_version`）。
- 成功与错误封装见第 5 节；示例见 `examples/<tool>.request.json` 与 `examples/<tool>.result.json`。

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

**错误**：参数校验 → `mcp.invalid_arguments`；中心错误码透传（如 `auth.*`、`validation.failed`、`service.unavailable`）；连接失败 → `mcp.center_unreachable`。

### 6.2 `feedstock_get_project`

**调用端点**：`POST {center_url}/api/v1/projects/detail?project_id=<uuid>`，无请求体；头同上；成功 `200` + `ProjectDetail`。

**输入**：`project_id`（必填 UUID）。

**输出**：`ProjectDetail` 全部字段 + `schema_version:"1"` + `request_id`。`files` 为当前用户可见文件，逐项保留 `file_id`、`path`、`summary`、`content_hash`、`classification`、`discoverability`、`access_status`、`updated_at`；项目级保留 `connector_id`、`connector_online`、`owner`、`project_max_classification`、`discoverability`、`updated_at`。

**错误**：项目或文件不可见/不存在 → 中心 `resource.not_found`（不泄露存在性）；参数非法 → `mcp.invalid_arguments`；其余中心错误码透传。

### 6.3 `feedstock_request_access`

**输入**：`resource_type`（`project`/`file`）、`resource_id`（UUID）、`action`（仅 `view`/`fetch_raw`）、`purpose`（1..1024 字符，去空白后非空）、可选 `expires_in_days`（1..3650；未提供时不发送，由中心按默认 90 天处理）。

**调用流程**：

1. 获取当前用户 `user_id`：调用 `POST {center_url}/api/v1/auth/me`（无请求体，带用户 PAT 与 `X-Request-Id`），响应 `User.user_id`。HTTP 模式可复用同一请求传输层鉴权已取得的 `user_id`；stdio 模式必须单独调用。结果必须与当前 PAT 用户一致，不接受调用方提供的身份。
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

**输出**：中心 `201` 返回的 `Grant` 的可见字段 + `schema_version:"1"` + `request_id`：`grant_id`、`resources`（恰 1 项）、`subject`（固定 `type:"user"` 的当前用户）、`action`（`view`/`fetch_raw`）、`state`、`purpose`、`created_at` 与可选 `expires_at`、`decided_at`、`decided_by`。普通申请通常返回 `state:"pending"` 与待审批过期时间；是否 pending/active 或拒绝由中心裁决，MCP 不修改状态。

**错误**：中心错误码透传（如 `resource.not_found`、`access.denied`、`validation.failed`、`grant.*`、`auth.password_change_required`）；例如所有者为自己申请时中心返回 `validation.failed`，MCP 原样返回。参数非法（含 `manage_grants`、他人 subject 类字段）→ `mcp.invalid_arguments`。

### 6.4 `feedstock_download_file`

**输入**：`file_id`（必填 UUID）与 `project_id`（必填 UUID）。必须同时提供 `project_id` 的原因：中心没有按 `file_id` 查询文件描述符的端点，只有按 `project_id` 的 `/projects/detail` 与按 `file_id` 的 `/files/fetch-ticket`；为在结果中保留连接器、路径、密级、可见性与访问状态，调用方须从检索或详情结果带入 `project_id`。MCP 不为此新增中心 API；不接受自定义目标文件名或路径。

**调用流程**（顺序固定）：

1. 本地校验参数并生成 `request_id`。
2. `POST {center_url}/api/v1/projects/detail?project_id=<project_id>`；中心错误透传；解析并校验 `ProjectDetail`，按 `file_id` 找到文件。未找到 → 工具错误 `resource.not_found`（本地返回，`request_id` 为本次调用 ID；不泄露该文件是否存在于其他项目）。
3. `POST {center_url}/api/v1/files/fetch-ticket?file_id=<file_id>`；中心错误透传；校验 `Ticket`：`schema_version` 为 `"1"`、`ticket` 为符合 Ticket schema 的非空字符串、`file_id` 与请求一致、`file_hash` 为 64 位小写十六进制、`connector_url` 为合法 `https://` 取数地址、`expires_at` 可解析。不满足 → `mcp.center_invalid_response`。
4. 规范化 `connector_url`：去除首尾空白；不得含 userinfo、fragment 或已有的 `file_id` 查询参数；长度 ≤2048；在其后附带 `file_id=<uuid>` 查询参数（已有 query 时用 `&` 连接），结果长度 ≤4096；不满足 → `mcp.center_invalid_response`。
5. `POST <connector_url>`；必须携带 `Authorization: Bearer <ticket>`、`Accept: application/octet-stream`、`Accept-Encoding: identity`、`X-Request-Id: <request_id>`；不得携带 PAT、Cookie 或中心凭据；不跟随重定向。
6. 按第 7 节处理响应与文件；成功返回下载结果。

**元数据快照**：`path`、`classification`、`discoverability`、`access_status`、`updated_at`、`connector_online`、`project_name`、`owner` 来自步骤 2 的详情快照；`content_hash` 与 `bytes` 是本次实际下载并校验的值（`content_hash` 必须等于 `ticket.file_hash` 与实际字节 SHA-256）。若文件在两次读取之间更新版本，以 ticket 与实际校验值为准；文件身份包含路径且密级不可变，路径与密级保持有效。项目详情读取按中心规则写 `project.view`/`file.view` 审计；取数审计由中心 `ticket.issue` 与连接器核销 `ticket.redeem` 记录。

**输出**（字段全部必填，见 `outputSchema`）：

- 定位：`file_id`、`project_id`、`project_name`、`connector_id`、`owner`、`path`。
- 内容与校验：`content_hash`、`bytes`、`filename`、`saved_path`。
- 策略与时效：`classification`、`discoverability`、`access_status`、`updated_at`、`connector_online`。
- 关联与版本：`schema_version`、`request_id`。

**错误阶段映射**

| 阶段 | 失败 | 工具错误 code |
| --- | --- | --- |
| 参数 | 未知字段、非法 UUID、缺 `project_id` 等 | `mcp.invalid_arguments` |
| 中心详情 | 中心 problem | 中心 code 透传（如 `resource.not_found`、`access.denied`） |
| 中心详情 | 文件不在项目可见文件列表 | `resource.not_found`（本地） |
| 中心详情/取票 | 网络/TLS/超时 | `mcp.center_unreachable` |
| 中心详情/取票 | 非 problem、重定向、缺字段、非法 ticket/`connector_url` | `mcp.center_invalid_response` |
| 取票 | 中心 problem | 中心 code 透传（如 `connector.offline`、`access.denied`、`resource.not_found`） |
| 连接器 | 连接/TLS/响应头失败 | `mcp.connector_unreachable` |
| 连接器 | 连接器 problem | 连接器 code 透传（如 `ticket.expired`、`ticket.used`、`service.unavailable`） |
| 连接器 | 重定向、非 problem、媒体类型/编码不支持、畸形响应 | `mcp.connector_invalid_response` |
| 文件名 | `Content-Disposition` 文件名不安全或目标路径逃逸 | `mcp.download_path_invalid` |
| 大小 | 超过 `--max-download-bytes` | `mcp.download_too_large` |
| 响应体 | 读取失败、超时、字节数少于 `Content-Length` | `mcp.download_incomplete` |
| 校验 | 响应头 hash 或实际 SHA-256 不匹配 | `mcp.download_hash_mismatch` |
| 写入 | 临时文件/权限/重命名失败或目标非普通文件 | `mcp.download_write_failed` |
| 其他 | 未预期内部错误 | `mcp.internal_error` |

## 7. 下载安全与文件系统约束

### 7.1 目标路径与文件名归一化

- 最终目标路径必须位于启动时配置并校验通过的下载目录内；任何情况下都不得在目录外创建、覆盖或修改文件。
- 文件名来源优先级：
  1. 连接器响应的 `Content-Disposition` 中 `filename*`（RFC 5987，仅接受 UTF-8、字符集名大小写不敏感，UTF-8 百分号解码；解码失败则尝试下一来源）；
  2. `Content-Disposition` 中 `filename`；
  3. 步骤 2 项目详情中该文件 `path` 的最后一段（同时按 `/` 与 `\` 分割，避免跨平台路径注入）；
  4. 回退名 `file-<file_id>`（小写 UUID）。
- `Content-Disposition` 文件名安全规则（违反任一即失败 `mcp.download_path_invalid`，不创建临时文件）：去除首尾 ASCII 空白后，必须非空、非 `.`/`..`、不含 `/`、不含 NUL/控制字符（U+0000–U+001F、U+007F）、是合法 UTF-8、不以 `.feedstock-tmp-` 开头；若含 `\`，按 `\` 分割后任一段为空、`.` 或 `..` 时失败，否则取最后一段作为候选文件名（例如 `a\b.txt` 归一为 `b.txt`）。在该文件名规则中，`..` 只有作为整体名称或 `\` 分割段时被拒绝，`report..pdf` 合法。该规则使 `filename="../../escape.txt"`、`filename*=UTF-8''..%2F..%2Fescape.txt`、`filename*=UTF-8''..%5C..%5Cescape.txt` 等目录穿越尝试直接失败。
- 通过安全规则的文件名再归一化：去除尾随空格与 `.`；按 UTF-8 边界截断到最多 200 字节；若为 Windows 保留设备名（`CON`、`PRN`、`AUX`、`NUL`、`COM1`–`COM9`、`LPT1`–`LPT9`，不区分大小写，含带扩展名形式）则回退到下一来源；若归一化后为空则尝试下一来源。
- 来自中心 `path` 的文件名只取最后一段（同时按 `/` 与 `\` 分割），去除 NUL/控制字符、尾随空格与 `.`；若为空、`.`、`..`、以 `.feedstock-tmp-` 开头，或为 Windows 保留设备名，直接回退到 `file-<file_id>`。路径中含 `..` 段时只取末段，不构成穿越（中心本身拒绝含 `.`/`..` 段的接入路径）。
- Windows 保留设备名在 POSIX 上也按上述规则回退，保证同一文件名跨平台可移植；该归一化只影响本地保存名，不影响结果中的中心侧 `path`。
- 防御性检查：`saved_path` 必须是下载目录的直接子项（`filepath.Clean` 后父目录等于解析后的下载目录，文件名不含分隔符）；检查失败 → `mcp.download_path_invalid`，不写入。
- 允许覆盖下载目录内同名的既有普通文件（原子替换）；不得删除或修改下载目录外的任何内容。目标已存在但不是普通文件（目录、符号链接或设备等）时，拒绝替换并返回 `mcp.download_write_failed`，不跟随符号链接。`saved_path` 使用解析后的下载目录绝对路径与运行平台原生分隔符。

### 7.2 临时文件、校验与原子替换

1. 解析响应头：校验 `Content-Type`/`Content-Encoding`（见 7.3）；解析 `Content-Length`（若存在且超过 `--max-download-bytes` → `mcp.download_too_large`）；校验 `Content-Disposition` 文件名（见 7.1）；若 `X-Feedstock-Content-Hash` 存在则校验其格式且等于 `ticket.file_hash`（否则 `mcp.download_hash_mismatch`）。预检通过后在下载目录内创建临时文件 `.feedstock-tmp-<32 位小写十六进制随机数>`，使用 `O_CREATE|O_EXCL|O_WRONLY`，权限 `0600`（创建后确保 `0600`）；临时名不会与最终文件名冲突。
2. 流式计算 SHA-256 并写入临时文件；字节数上限在读取过程中持续检查。
3. 写入完成后 `fsync`（或等价刷盘）、关闭临时文件；关闭失败按 `mcp.download_write_failed` 处理。
4. 校验：实际字节数必须等于 `Content-Length`（若存在），否则 `mcp.download_incomplete`；实际 SHA-256 必须等于 `ticket.file_hash`（小写十六进制），且与 `X-Feedstock-Content-Hash`（若存在）一致，否则 `mcp.download_hash_mismatch`。空响应仅在 `ticket.file_hash` 等于空字节 SHA-256 且（若有）`Content-Length` 为 0 时视为合法的 0 字节文件；否则空响应按 `mcp.download_hash_mismatch` 失败。
5. 校验通过后确保临时文件权限为 `0600`，在同一目录内原子重命名为最终 `saved_path`；重命名失败 → `mcp.download_write_failed`。
6. 任何失败路径都必须关闭并删除临时文件；最终目标不得出现半成品。若删除临时文件失败，只向 stderr 记录不含秘密的告警，并返回原错误；不修改既有目标文件。
7. 成功路径不残留临时文件。崩溃或进程被杀可能遗留 `.feedstock-tmp-*`；MCP 不在启动时自动清理（避免误删其他进程文件），运维可在确认无进程运行时手工清理。

### 7.3 大小、响应与失败处理

- `--max-download-bytes` 默认 1 GiB。`Content-Length` 存在且大于上限 → 在创建临时文件前返回 `mcp.download_too_large`；无 `Content-Length`（分块）或读取中超过上限 → 立即停止、删除临时文件并返回 `mcp.download_too_large`。
- 连接器响应必须为 `200`、`Content-Type: application/octet-stream`、`Content-Encoding` 缺省或 `identity`；否则按 5.5 节映射。
- 读取响应体出错/超时或实际字节数少于 `Content-Length` → `mcp.download_incomplete`；不得用不完整内容覆盖目标文件。
- `X-Feedstock-Content-Hash` 若存在，必须是 64 位十六进制且大小写不敏感地等于 `ticket.file_hash`；不匹配或格式非法 → `mcp.download_hash_mismatch`。
- 连接器返回 `3xx` 不跟随；`ticket` 只出现在发往连接器的 `Authorization` 头，不出现在 URL、结果、日志或文件名。
- 并发下载同一归一化文件名时，每次使用独立临时文件，原子重命名后最后完成者生效；调用方如需避免覆盖应避免并发同名下载。

### 7.4 权限

- 下载目录在 POSIX 上必须为 `0700`；最终文件为 `0600`；临时文件创建与最终写入均为 `0600`。
- 覆盖已有目标时，新文件以 `0600` 替换旧文件（权限随新文件生效）。
- Windows 上 POSIX 模式位不适用；按用户目录 ACL 管理，文档需提示限制目录访问。TLS 私钥、PAT 文件建议 `0600`，由部署方负责。
- HTTP 共享模式下所有调用共享同一 `--download-dir`，MCP 不按用户或 PAT 建立子目录、不做跨用户文件隔离；不同用户下载同名文件时按 7.1/7.3 节原子替换。部署方必须限制该目录及 MCP 主机的访问权限，或改用单用户 stdio 模式；多租户共享下载不在本契约范围。

## 8. 溯源字段

工具结果不是纯摘要文本；每条可定位结果必须保留以下字段：

| 语义 | 字段 | 出现位置 |
| --- | --- | --- |
| source id（来源连接器） | `connector_id` | 检索卡片、项目详情、下载结果 |
| locator（路径） | `path` | 检索 `matched_files`、项目详情 `files`、下载结果 |
| version / hash | `content_hash` | 检索 `matched_files`、项目详情 `files`、下载结果（实际校验值） |
| freshness（时效/在线状态） | `updated_at`、`connector_online` | 项目卡片、项目详情、下载结果；文件级 `updated_at` |
| policy（密级/可见性/访问状态） | `classification`、`discoverability`、`access_status`；项目级 `project_max_classification`、`access_summary` | 检索卡片与匹配文件、项目详情与文件、下载结果 |

- `request_id` 关联中心日志/审计与下载请求；不把 `q`、`purpose`、`tags` 或查询参数回显到结果中。
- 检索结果的项目卡片即使 `matched_files` 为空也保留连接器、项目级时效/在线状态、密级与访问汇总；文件级溯源来自文件自身通道命中项。未提供 `q` 时卡片不含文件级 locator/hash，文件级信息通过 `feedstock_get_project` 或带 `q` 的检索命中项获得（与中心检索语义一致）。
- 下载结果不含原文内容；`saved_path`、`filename`、`bytes`、`content_hash` 是调用方本地校验与定位所需信息。
- 工具调用不新增审计动作：检索按中心规则写 `search.execute`，项目详情写 `project.view`/`file.view`，申请写 `grant.request`（或中心规则判定的 `grant.create`），取数写 `ticket.issue` 与连接器核销的 `ticket.redeem`。

## 9. 版本策略汇总

- MCP 协议修订：`2025-11-25`（默认）与 `2025-06-18`；以 `initialize` 协商。`2026-07-28` 无握手修订不在本表面范围。
- 工具契约：`spec/mcp/` v1；结果 `schema_version:"1"`；工具集合与 schema 每个服务版本固定，无 `listChanged`，不分页。
- 中心/连接器 API：`/api/v1`、`/v1`；MCP 不改变其版本与字段。
- 变更规则：新增可选输出字段或新工具属于同版本增量（需更新 `spec/mcp/`、`serverInfo.version` 与测试）；删除/改义字段、改变必填性、改变错误语义或下载安全边界属于破坏性变更，需新契约主版本与 ADR。稳定版本发布前不提供旧客户端兼容窗口。
- 客户端应在 `serverInfo.version` 变化后重新读取 `tools/list` 并校验 `schema_version`。

## 10. 校验点（供后续实现与测试）

后续实现与测试可直接按以下机器可校验点验证：

1. 解析 `spec/mcp/**/*.json`；对每个工具 `inputSchema`/`outputSchema` 与 `schemas/tool-error.json` 执行 JSON Schema 2020-12 `check_schema`。
2. 将实时 `tools/list` 的 `result.tools` 与 `tools.json` 的 `tools` 做 JSON 深度相等比较（含名称、顺序、标题、描述、输入/输出 schema、annotations）。
3. `initialize` 结果按 [server.json](server.json) 的 `initialize_result` 校验 `protocolVersion`、`capabilities`、`serverInfo`、`instructions`；协商逻辑按 4.5 节覆盖 `2025-11-25`、`2025-06-18` 与不支持版本。
4. 对每个工具：用 `examples/<tool>.request.json` 的 `params.arguments` 校验 `inputSchema`；用 `examples/<tool>.result.json` 的 `structuredContent` 校验 `outputSchema` 并确认 `content[0].text` 解析后等于 `structuredContent`；错误示例的文本校验 `schemas/tool-error.json`，且错误结果无 `structuredContent`。
5. 下载安全：覆盖目录穿越 `Content-Disposition`（如 `../../escape.txt`）→ `mcp.download_path_invalid`；中心路径含 `..` 段 → 文件仍落在目录内；hash 不匹配/响应头 hash 不一致 → `mcp.download_hash_mismatch` 且无最终文件、无临时文件；空/截断/超限响应 → `mcp.download_incomplete`/`mcp.download_too_large`；目录 `/`、非 `0700` 目录、非回环无 TLS 启动 → 退出码 `2`。
6. HTTP：无 token/错 token → `401` problem + `WWW-Authenticate`；`GET`/`DELETE` → `405` 且 `Allow: POST`；`Accept`/`Content-Type`/大小/Origin 错误 → 对应 `4xx` problem；不支持 `MCP-Protocol-Version` → `400` + `-32602` + `data.supported`；通知 → `202`；工具错误为 HTTP `200` + `isError:true`；所有响应带 `X-Request-Id`。
7. 敏感信息扫描：stdout、stderr、日志、示例与错误文本中不出现 PAT、ticket、密码、连接器凭据、原文标记与请求体；`notifications/initialized`、`ping`、未知通知不产生 stdout 输出。
8. 注：`tests/contract/` 现有共享测试只扫描 `spec/schemas/*.json` 与 `spec/openapi/*.yaml`；`spec/mcp/` 的契约测试应在 MCP 测试（`tests/mcp/`）或后续契约测试增量中接入，不改变现有共享 schema 校验集合。

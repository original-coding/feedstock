# 本地 MCP 使用指南（连接器内嵌）

> 面向使用者：为同主机 agent 接入连接器内嵌的本地 MCP，使用 `feedstock-connector mcp config --client` 获取可直接粘贴的客户端配置，调用三个工具，并通过 `feedstock-connector-download` 完成原文下载。
> 规范正文：[spec/mcp/README.md](../spec/mcp/README.md)（机器可读镜像：[tools.json](../spec/mcp/tools.json)、[server.json](../spec/mcp/server.json)、[errors.json](../spec/mcp/errors.json)、[examples/](../spec/mcp/examples/)）
> 连接器与安装：[docs/connector.md](connector.md) · [docs/connector-setup.md](connector-setup.md) · [docs/connector-container.md](connector-container.md) · 业务规则：[docs/current.md](current.md) · 架构决策：[ADR-0013](adr/0013-connector-hosted-local-mcp.md)

MCP 由本机运行中的 **feedstock 连接器**在独立的明文 HTTP 回环端口 `127.0.0.1:<mcp_listen_port>` 上提供 `POST /mcp`：与连接器 HTTPS 端口分离，不监听 `0.0.0.0`、无 TLS/CA，只接受同主机 loopback 连接与允许的 `Host`，使用连接器保存的数据源账户 PAT 认证，提供**检索、项目详情、访问申请**三个工具。连接器 HTTPS 端口继续提供 `/v1/*` 与浏览器下载，不提供 `/mcp`。文件下载不在 MCP 中提供，由连接器主机上的 agent 工具 `feedstock-connector-download` 完成。MCP 只做协议适配与参数映射；检索、可见性、密级、审批、ticket 与审计仍由中心与连接器按 [docs/current.md](current.md) 裁决。

## 1. 能力与边界

提供的能力：

- **一个端点**：`POST http://127.0.0.1:<mcp_listen_port>/mcp`（明文 HTTP、仅 IPv4 回环、无需 CA）；Streamable HTTP、无状态、无会话、无 SSE、无 CORS。MCP 端口只提供 `POST /mcp`，不提供 `/v1/*`、`/health` 或 CORS；连接器 HTTPS 端口的 `/mcp` 返回 `404`。
- **仅本地**：只有直接 TCP 对端为 loopback（`127.0.0.1`、`::1`、IPv4-mapped `::ffff:127.0.0.1`）且 `Host` 为 `127.0.0.1:<mcp_port>`、`localhost:<mcp_port>` 或 `[::1]:<mcp_port>` 的请求被接受；带 `Origin` 的请求与所有非 `POST` 方法被拒绝。
- **连接器 PAT 认证**：每个请求（含 `initialize` 与 `tools/list`）都必须携带 `Authorization: Bearer <PAT>`；PAT 即连接器 `data/secrets/pat.txt` 中的同一数据源账户 PAT（`data` 为 `connector.json` 所在目录），不另设 MCP PAT。
- **三个工具**：`feedstock_search_projects`（检索）、`feedstock_get_project`（项目详情）、`feedstock_request_access`（以当前用户身份提交访问申请）；工具列表与顺序固定。
- **最小披露与溯源**：结果只返回摘要、路径、hash、更新时间/在线状态、密级、可见性与访问状态，不返回原文；日志不记录 PAT、查询词、用途、请求/响应体或原文。
- **下载走 CLI**：需要原文时在连接器主机执行 `feedstock-connector-download --project-id <uuid> --file-id <uuid> --out <路径>`；下载按中心签发的一次性 ticket 直连连接器，校验 SHA-256 后原子写入宿主机目标文件。

明确不做：

- **不提供独立 MCP 进程、独立容器或 stdio**：MCP 随连接器进程启动/停止，由同进程在 `127.0.0.1:<mcp_listen_port>` 监听独立的 HTTP 回环端口；不需要额外安装、配置、端口映射、systemd/Windows Service。
- **不提供共享 HTTP 部署或远端 MCP**：不面向多用户共享服务，不支持其他主机、其他容器或远端文件系统；容器形态依赖 host 网络，宿主 agent 访问 `127.0.0.1:<mcp_listen_port>`。
- **不提供下载工具**：MCP 不接收目标路径、不写本地文件、不申请 ticket；也不提供远端文件下载交付。
- **不做数据治理 MCP 与检索 CLI**：不接入数据、不提交快照、不修改描述符/discoverability、不管理用户/用户组/连接器；数据治理通过 [docs/data-governance.md](data-governance.md) 与连接器 `ingest` 完成。
- **不做审批与管理操作**：不提供审批、拒绝、撤销、`manage_grants`、代他人申请或自报角色/权限；`feedstock_request_access` 的受益人固定为当前 PAT 用户。
- **不支持 `2026-07-28` 无握手协议修订**；只支持初始化握手时代的 `2025-11-25`（默认）与 `2025-06-18`。

完整字段、错误码与安全边界以 [spec/mcp/README.md](../spec/mcp/README.md) 为准。

## 2. 前置条件

1. **连接器已安装、完成 setup 并运行中**；运行状态由运维管理。安装、配置与证书见 [docs/connector-setup.md](connector-setup.md) 与 [docs/connector-container.md](connector-container.md)。
2. **MCP HTTP 回环端口可绑定**：`connector.json` 的 `mcp_listen_port`（可选）未配置时默认为 `listen_port + 1`（Linux 默认 9044→9045，Windows 默认 9045→9046），不得与 `listen_port` 相同；`setup --mcp-port`、安装器 `--mcp-port`/`-McpPort` 或 `CONNECTOR_MCP_PORT`、`install.env` 的 `MCP_PORT` 可指定/记录该端口。MCP 监听器只绑定 `127.0.0.1`，不受 `listen_host` 影响；端口被占用、不可绑定或配置冲突时连接器启动失败并报明确错误，不自动换端口。
3. **连接器 PAT 已写入**：`data/secrets/pat.txt` 由部署/配置环节写入（与数据接入使用同一数据源账户 PAT）。PAT 路径以 `connector.json` 所在目录为准（`<data>/secrets/pat.txt`，不随自定义 `storage_dir` 改变）；读取时跟随符号链接，最终目标必须是可读普通文件，内容为单个不含空白/控制字符的令牌（≤4096 字节）；悬空链接、指向目录、不可读、为空或格式非法均按未配置处理：`/mcp` 返回 `503 service.unavailable`，`mcp config`/`download` 退出 2 并提示由运维处理。
4. **MCP 客户端无需 CA**：MCP 走明文 HTTP 回环，客户端不需要信任部署 CA，`mcp config --client` 也不输出 CA 字段。`mcp config --json` 输出 `ca_file`（配置了文件型 CA 且存在时）与 `ca_fingerprint`，供 CLI 的 HTTPS 调用（`ingest`/`download`）与手动 CA 信任核对；系统信任模式下 `ca_file` 为 `null`。如需浏览器或其他 HTTPS 客户端信任部署 CA，可运行 `feedstock-connector ca trust`；部署 CA 获取与指纹核对见 [docs/connector-setup.md](connector-setup.md) 第 5 节。
5. **MCP 客户端**：支持初始化握手的 MCP 修订（`2025-11-25` 或 `2025-06-18`）的 Streamable HTTP 客户端；仅支持 `2026-07-28` 的客户端不能接入。

`initialize` 与 `tools/list` 只认证本地 PAT，不访问中心；工具调用才访问中心。中心不可达时 `/mcp` 仍可完成握手与列出工具，但工具调用返回 `mcp.center_unreachable`（或中心 problem）。

## 3. 获取本地 MCP 配置：`feedstock-connector mcp config`

```bash
feedstock-connector mcp config --client   # stdout 仅可直接粘贴到本机 MCP 客户端的完整 JSON
feedstock-connector mcp config            # 人读中文摘要（含可粘贴示例与 --client 提示）
feedstock-connector mcp config --json     # stdout 仅完整诊断 JSON（自动化/诊断）
feedstock-connector mcp --help            # 子命令帮助
```

- **`--client`（客户端配置主流程）**：stdout 只输出一个完整、可直接粘贴的 JSON 对象，顶层为 `mcpServers`，服务 key 为 `feedstock_mcp`，服务条目只含 `url`（`http://127.0.0.1:<mcp_port>/mcp`）与 `headers`（`headers.Authorization`），**默认不输出 `type`、无 CA 字段**；不含人读文本、前后缀或诊断字段。`--client` 与 `--json` 互斥，同时使用退出 2 且 stdout 为空。
- **`--json`（诊断/自动化）**：输出完整诊断字段（见下表），便于脚本读取 URL、PAT、CA（供 CLI HTTPS 与手动信任）、数据目录与下载命令；不保证整段可直接粘贴为客户端配置。
- 离线可用：从安装目录读取 `install.env`、`connector.json`、`data/secrets/pat.txt` 与 CA 文件；不要求连接器、Docker 或中心在线（容器形态也不启动容器）。
- `--home <安装目录>` 或 `FEEDSTOCK_CONNECTOR_HOME` 选择其他实例，输出对应实例的 URL、PAT 与 CA；多实例各自使用自己的端口、配置、PAT 与 CA。
- 未配置退出 2；PAT 缺失、不可读、为空或格式非法退出 2 并提示由运维处理。PAT 过期或撤销无法离线判断，配置仍会输出，工具调用时由中心报错。
- **MCP 端口推导**：`url` 使用 `connector.json` 的 `mcp_listen_port`；未配置时按 `listen_port + 1` 推导（已有配置无需手工迁移，升级后默认生效）。配置值非法或与 `listen_port` 相同时 `mcp config` 退出 2 并给出提示。MCP 端口只绑定 `127.0.0.1`，与 `listen_host` 无关。
- **输出含 PAT 明文**（按设计）；把人读输出、`--client` 或 `--json` 写入日志、票据、仓库或共享位置会造成凭据泄露。自动化应只把配置传给本机客户端，不打印整段输出。

`--client` 输出示例（`<PAT>` 与端口按实例实际值替换；stdout 仅此 JSON）：

```json
{
  "mcpServers": {
    "feedstock_mcp": {
      "url": "http://127.0.0.1:9045/mcp",
      "headers": {
        "Authorization": "Bearer <PAT>"
      }
    }
  }
}
```

`--json` 字段（诊断/自动化）：

| 字段 | 说明 |
| --- | --- |
| `transport` | `streamable-http` |
| `url` | `http://127.0.0.1:<mcp_port>/mcp`；端口取 `connector.json` 的 `mcp_listen_port`，未配置时 `listen_port + 1`（Linux 默认 9045，Windows 默认 9046） |
| `headers` | `{"Authorization": "Bearer <PAT>"}` |
| `ca_file` | 配置了文件型 CA 且文件存在时为宿主机路径（容器形态把 `/data` 映射为宿主数据目录）；系统信任模式或 CA 文件不可用时为 `null`。用于 CLI HTTPS 调用与手动 CA 信任（`ca trust`），不用于 MCP |
| `ca_fingerprint` | CA 首张证书 DER 编码 SHA-256 小写十六进制；无法计算时为 `null`。用途同 `ca_file` |
| `data_dir` | 连接器数据目录的宿主路径（容器内挂载为 `/data`） |
| `download_command` | 下载命令示例 `feedstock-connector-download --project-id <uuid> --file-id <uuid> --out <path>` |
| `mcpServers` | 与 `--client` 同构的 `mcpServers` 结构：服务 key 为 `feedstock_mcp`，条目仅 `url` 与 `headers`（无 `type`） |
| `instructions` | 简短使用说明（MCP 为 HTTP 回环、无需 CA；检索/详情/申请走 MCP；下载走宿主机 CLI；如需浏览器/HTTPS 客户端信任部署 CA 可运行 `feedstock-connector ca trust`；仅同主机本地使用） |

`--json` 示例（`<PAT>`、端口与 CA 按实例实际值替换）：

```json
{
  "transport": "streamable-http",
  "url": "http://127.0.0.1:9045/mcp",
  "headers": {
    "Authorization": "Bearer <PAT>"
  },
  "ca_file": "/opt/feedstock-connector/data/secrets/ca.crt",
  "ca_fingerprint": "<64位小写hex>",
  "data_dir": "/opt/feedstock-connector/data",
  "download_command": "feedstock-connector-download --project-id <uuid> --file-id <uuid> --out <path>",
  "mcpServers": {
    "feedstock_mcp": {
      "url": "http://127.0.0.1:9045/mcp",
      "headers": {
        "Authorization": "Bearer <PAT>"
      }
    }
  },
  "instructions": "本地 MCP（HTTP 回环，无需 CA）：检索/详情/申请走 MCP；下载请在本机运行 feedstock-connector-download；如需浏览器/HTTPS 客户端信任部署 CA，可运行 feedstock-connector ca trust；仅同主机本地使用。"
}
```

## 4. 配置本机 MCP 客户端

主流程：运行 `feedstock-connector mcp config --client`，把 stdout 的完整 JSON 直接粘贴到本机 MCP 客户端的“添加 MCP 服务器/粘贴 JSON”处，或按客户端配置文件格式写入（顶层 `mcpServers`）：

```json
{
  "mcpServers": {
    "feedstock_mcp": {
      "url": "http://127.0.0.1:9045/mcp",
      "headers": {
        "Authorization": "Bearer <PAT>"
      }
    }
  }
}
```

- **字段映射**：默认输出与常见客户端的 `mcpServers.<name>.url` + `headers` 结构一致、不含 `type`。不同客户端可能要求显式声明传输类型（如 `"type": "http"`/`"streamable-http"`）或使用其他字段名/嵌套结构；按客户端文档映射即可：`url` 为端点、`headers` 原样发送、`type` 对应 Streamable HTTP（仅在客户端要求时补充）。`--json` 的 `mcpServers` 片段同构，但 `--json` 含诊断字段，整段不保证可直接粘贴；需要纯 JSON 时用 `--client`。
- **仅同主机**：`url` 使用 loopback；不要改写成 LAN IP、域名或反向代理地址。MCP 只监听 `127.0.0.1`，且请求 `Host` 必须为 `127.0.0.1:<mcp_port>`、`localhost:<mcp_port>` 或 `[::1]:<mcp_port>`（大小写不敏感、端口精确）；非 loopback 对端、`Host` 存在但为空/其他/非法与带 `Origin` 的请求返回 `403 access.denied`。**协议层例外**：HTTP/1.1 缺失或重复 `Host` 等畸形请求由 Go HTTP 服务器在进入 handler 前直接以 `400` 拒绝（可能无 problem body），仍被拒绝且只有白名单 `Host` 可达。
- **PAT**：`headers.Authorization` 中的 PAT 即连接器 `data/secrets/pat.txt` 中的 token；客户端应把它保存在本机用户受保护配置中，不提交仓库、不写日志。轮换或重新运行 `setup` 更新 PAT 后，MCP 端立即使用新 PAT，客户端配置需同步更新（重新运行 `mcp config --client`）；PAT 过期/撤销需重新创建并运行 `setup`。
- **CA 信任**：MCP 走明文 HTTP 回环，客户端接入 MCP **不需要**部署 CA。`ca_file` 与 `ca_fingerprint` 取自 `mcp config --json`（`--client` 不含 CA 字段），用于 CLI 的 HTTPS 调用与手动 CA 信任；如需浏览器或其他 HTTPS 客户端信任部署 CA，可运行 `feedstock-connector ca trust`（或按客户端方式导入 `ca_file`）；不得通过关闭 TLS 校验绕过。`ca_file` 为 `null` 时说明使用系统信任或 CA 文件不可用。
  - `feedstock-connector ca download [--out <文件>] [--force] [--json]` 可先把部署 CA 导出为 PEM 文件（优先实例 `<data>/secrets/ca.crt`，缺失时从中心 `GET /api/v1/ca` 获取并校验 TLS 与 `X-Feedstock-CA-SHA256`）；`ca trust` 先检查系统是否已信任（已信任输出 `already_trusted` 不提示），未信任交互确认默认是或 `--yes` 非交互安装；两者均在宿主侧执行、不要求连接器运行，容器形态不进入容器。JSON 字段、非 TTY/`--yes` 与退出码见 [connector-setup.md](connector-setup.md) 第 5.5 节。
- **多实例**：对每个实例分别运行 `feedstock-connector --home <安装目录> mcp config --client`，各自配置独立服务条目与 PAT；端口、CA 可不同。
- **容器形态**：连接器使用 host 网络，宿主 agent 直接访问 `127.0.0.1:<mcp_listen_port>`（MCP 端口在容器内同进程监听）；`mcp config` 输出宿主 `data_dir` 与 CA 路径，`instructions` 注明容器内 `/data`。不需要进入容器运行 agent。
- **Windows**：全局 CLI 与 `mcp config` 使用本机路径与 `http://127.0.0.1:<mcp_port>/mcp`（默认 9046）；Windows 实机客户端配置与验收尚未自动验证，见 [docs/windows-connector-acceptance.md](windows-connector-acceptance.md)。

## 5. 验证接入

先在连接器主机用 `curl` 做一次离线协议检查（`initialize` 与 `tools/list` 不访问中心；`<PAT>` 从安装数据目录 `data/secrets/pat.txt` 读取，不要写入日志）：

MCP 走 HTTP 回环，无需 CA；以下命令使用默认 MCP 端口 `9045`（`listen_port 9044 + 1`），实际端口以 `mcp config --json` 的 `url` 或 `install.env` 的 `MCP_PORT` 为准：

```bash
PAT="$(tr -d '\r\n' < /opt/feedstock-connector/data/secrets/pat.txt)"

curl -sS http://127.0.0.1:9045/mcp \
  -H "Authorization: Bearer $PAT" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"manual-check","version":"1.0.0"}}}'

curl -sS http://127.0.0.1:9045/mcp \
  -H "Authorization: Bearer $PAT" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -H 'MCP-Protocol-Version: 2025-11-25' \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
```

- 请求 `Host` 必须是 `127.0.0.1:<mcp_port>`、`localhost:<mcp_port>` 或 `[::1]:<mcp_port>`；用 `curl http://127.0.0.1:<mcp_port>/mcp` 时自动匹配。`Host` 存在但为空/不匹配/被代理改写时返回 `403 access.denied`；HTTP/1.1 缺失或重复 `Host` 等畸形请求由 Go HTTP 服务器直接 `400` 拒绝（协议层行为，可能无 problem body）。

预期：

- `initialize` 返回 `serverInfo.name` 为 `feedstock_mcp`、`serverInfo.version` 跟随连接器版本（当前 `0.2.0`）、`protocolVersion` 为协商结果，`instructions` 说明本地 HTTP 回环 MCP、CLI 下载与 `ca trust` 提示；`capabilities` 只含 `tools.listChanged=false`。
- `tools/list` 返回三个工具且顺序为 `feedstock_search_projects`、`feedstock_get_project`、`feedstock_request_access`，无下载工具。
- 所有响应带 `X-Request-Id` 与 `Cache-Control: no-store`；无 `Mcp-Session-Id`；通知（如 `notifications/initialized`）返回 `202` 空响应体。
- 请求 ID 沿用连接器 `X-Request-Id` 规则：客户端可发送匹配 `^[A-Za-z0-9_.-]{1,128}$` 的合法值并被原样回显，未提供或非法时由连接器生成 `req_<32 位十六进制>`；响应头、连接器日志、工具结果与中心请求关联使用该 ID（中心 problem/响应头返回合法 ID 时以中心值作为工具结果 `request_id`，见第 6.4 节）。不会使用 UUID v4 作为默认传输 ID。
- 后续请求（`tools/list`、`tools/call`、通知）必须带 `MCP-Protocol-Version: 2025-11-25` 或 `2025-06-18`；缺失/不支持返回 `400` + JSON-RPC `-32602`。

常见 HTTP 状态与排查：

| 状态 / 现象 | 原因与处理 |
| --- | --- |
| 连接失败/超时 | 连接器未运行、MCP 端口不可达或端口不是实例 `mcp_listen_port`（默认 `listen_port + 1`）；`feedstock-connector status`/`start`，核对 `mcp config --client` 的 `url` 与 `feedstock-connector info` 的 MCP 地址；MCP 端口被占用时连接器启动失败并明确报错 |
| `403 access.denied` | 请求来自非 loopback 地址、`Host` 存在但为空/不在白名单（`127.0.0.1:<mcp_port>`/`localhost:<mcp_port>`/`[::1]:<mcp_port>`），或带有 `Origin` 头；改用 `127.0.0.1` 与精确 Host，移除 `Origin`，不经过反向代理。HTTP/1.1 缺失或重复 `Host` 等畸形请求由 Go HTTP 服务器直接返回 `400`（协议层行为，可能无 problem body） |
| HTTPS 端口 `/mcp` 返回 `404` | MCP 只在 `http://127.0.0.1:<mcp_port>/mcp` 提供；连接器 HTTPS 端口不提供 `/mcp`，客户端 URL 使用 `mcp config --client` 输出 |
| `401 auth.login_required` / `401 auth.token_invalid` + `WWW-Authenticate` | 缺少/格式错误 `Authorization`，或 PAT 与 `data/secrets/pat.txt` 不匹配；重新执行 `mcp config --client` 核对 PAT |
| `503 service.unavailable` | PAT 文件缺失、不可读、为空或格式非法；由运维确认配置与 `data/secrets/pat.txt` 可读 |
| `405` + `Allow: POST` | 使用了 `GET`/`DELETE`/`OPTIONS` 等；MCP 只接受 `POST /mcp`，无 SSE、无会话 |
| `404 resource.not_found` | 路径不是精确 `/mcp`（如 `/mcp/`） |
| `406 mcp.not_acceptable` | `Accept` 未接受 `application/json`；使用 `Accept: application/json, text/event-stream` |
| `415 mcp.unsupported_media_type` | `Content-Type` 不是 `application/json`，或 `Content-Encoding` 不是 `identity`/缺省 |
| `413 mcp.request_too_large` | 请求体超过 1 MiB |
| `400` + JSON-RPC `-32602` | `MCP-Protocol-Version` 缺失或不受支持；`data.supported` 为支持版本 |
| `400` + JSON-RPC `-32700`/`-32600` | 非法 JSON/UTF-8 或 JSON-RPC 信封 |
| 工具结果 `isError: true` | 工具执行失败仍是 HTTP `200`；按 `code` 与 `request_id` 排查，见第 6.4 节 |

## 6. 三个工具

通用调用：

```json
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"<tool>","arguments":{}}}
```

- 成功结果：`{"content":[{"type":"text","text":"<compact JSON>"}],"structuredContent":{...},"isError":false}`；`content[0].text` 为 `structuredContent` 的紧凑 JSON，`structuredContent` 只含对应 `outputSchema` 字段，含 `schema_version: "1"` 与 `request_id`。
- 工具失败：`isError: true`，不含 `structuredContent`；`content[0].text` 为 `{code, message, request_id}`，`message` 为安全说明。
- 所有工具都以当前 PAT 用户身份执行；不接受 `role`/`permissions`/`owner`/`actor`/`subject`/`user_id` 等身份参数，未知字段返回 `mcp.invalid_arguments`。完整 schema 与示例见 [tools.json](../spec/mcp/tools.json) 与 [examples/](../spec/mcp/examples/)。

### 6.1 `feedstock_search_projects`：检索可见项目

- **用途**：按查询词与精确过滤检索当前用户可见的项目，返回项目卡片、命中文件与访问状态汇总。
- **关键参数**：`q`（可选，≤2048 字符）、`search_mode`（`hybrid` 默认 / `keyword` / `semantic`，仅在 `q` 生效时发送）、`connector_id`、`tags`、`classification`（`L1`/`L2`）、`project_name`、`path`、`updated_from`/`updated_to`（RFC 3339）、`access_status`、`top_k`（默认 10，1..200）、`page`（默认 1）。
- **不暴露**：`candidate_k`、`rrf_k`、`semantic_min_score`、`metadata_min_score`、`lexical_weight`、`metadata_weight`、`semantic_weight`、`page_size` 等诊断/内部参数；传入返回 `mcp.invalid_arguments`。
- **结果**：项目卡片保留 `project_id`、`project_name`、`connector_id`、`connector_online`、`project_max_classification`、`owner`、`updated_at`、`matched_files` 与 `access_summary`；命中文件保留 `file_id`、`path`、`content_hash`、`classification`、`discoverability`、`access_status`、`updated_at` 与 `matched_by`。无 `q` 时按更新时间倒序返回可见项目，`matched_files` 为空数组。
- **分页**：`page=1` 时发送 `top_k`；`page>=2` 时发送 `page` + `page_size=<top_k>`；响应含 `page`、`page_size`、`total`。

请求示例：

```json
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"feedstock_search_projects","arguments":{"q":"年度 经营 报告","search_mode":"hybrid","tags":["年度报告"],"access_status":"granted","top_k":5,"page":1}}}
```

`structuredContent` 示例（节选，真实值为服务端裁决结果）：

```json
{
  "schema_version": "1",
  "request_id": "3c1a9d2e-7b4f-4c8a-9e1d-2f3a4b5c6d7e",
  "items": [
    {
      "project_id": "0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01",
      "project_name": "2026 年度经营分析",
      "connector_id": "6a1d2c3b-4e5f-4a6b-8c7d-9e0f1a2b3c4d",
      "connector_online": true,
      "project_max_classification": "L2",
      "updated_at": "2026-12-18T08:30:00Z",
      "matched_files": [
        {
          "file_id": "9c8b7a65-4321-4fed-8cba-0123456789ab",
          "path": "reports/2026/annual-summary.pdf",
          "content_hash": "6db23940dd6bb612ae795b188cb2542a5c6eca991ba35e467f7f66d088f0aaa7",
          "classification": "L2",
          "access_status": "granted",
          "updated_at": "2026-12-18T08:25:00Z",
          "matched_by": "both"
        }
      ],
      "access_summary": "partial"
    }
  ],
  "page": 1,
  "page_size": 5,
  "total": 1
}
```

### 6.2 `feedstock_get_project`：查看项目与可见文件

- **用途**：查看项目详情、当前用户可见文件列表与每个文件的访问状态；也是选择要下载的 `file_id` 的权威入口。
- **输入**：`project_id`（必填 UUID）。
- **结果**：项目级 `project_id`、`connector_id`、`project_name`、`project_summary`、`tags`、`project_max_classification`、`owner`、`discoverability`、`updated_at`、`connector_online`；文件级 `files[]` 含 `file_id`、`path`、`summary`、`content_hash`、`classification`、`discoverability`、`access_status`、`updated_at`。
- **不可见/不存在**：返回中心 `resource.not_found`（不泄露存在性）。

请求示例：

```json
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"feedstock_get_project","arguments":{"project_id":"0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01"}}}
```

### 6.3 `feedstock_request_access`：申请访问

- **用途**：以当前 PAT 用户身份，为项目或文件提交 `view` 或 `fetch_raw` 访问申请。
- **输入**：`resource_type`（`project`/`file`）、`resource_id`（UUID）、`action`（仅 `view`/`fetch_raw`）、`purpose`（1..1024 字符，去空白后非空）、可选 `expires_in_days`（1..3650；不传时由中心按默认期限处理）。
- **固定语义**：请求先调用中心 `/api/v1/auth/me` 取得当前用户，再以 `subject` 固定为当前用户调用 `/api/v1/grants/create`；不发送 `manage_grants`、他人或用户组身份，不调用审批/拒绝/撤销端点。`manage_grants`、身份类字段或非法 `action` 返回 `mcp.invalid_arguments`。
- **结果**：中心返回的 `Grant` 可见字段（`grant_id`、`resources`、`subject`、`action`、`state`、`purpose`、`created_at` 与可选 `expires_at`/`decided_at`/`decided_by`）+ `schema_version`/`request_id`。普通申请通常返回 `state: "pending"`；是否 pending/active/rejected 由中心裁决。
- **审批在中心完成**：是否批准、拒绝、撤销、过期由资源所有者与中心按 [docs/current.md](current.md) 处理；MCP 不提供审批入口。`pending` 不产生访问权，审批通过后重新检索/查看详情即可看到新的 `access_status`。

请求示例：

```json
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"feedstock_request_access","arguments":{"resource_type":"file","resource_id":"9c8b7a65-4321-4fed-8cba-0123456789ab","action":"fetch_raw","purpose":"用于年度经营分析。","expires_in_days":30}}}
```

资源所有者为自己资源申请时中心返回 `validation.failed`（无需申请）；L2 与可见性/授权规则见 [docs/current.md](current.md)。

### 6.4 错误结构与排查

工具失败示例（HTTP 仍为 `200`）：

```json
{
  "jsonrpc": "2.0",
  "id": 5,
  "result": {
    "content": [{"type": "text", "text": "{\"code\":\"resource.not_found\",\"message\":\"The resource does not exist or is not visible to the caller.\",\"request_id\":\"7a6b5c4d-3e2f-4a1b-9c8d-7e6f5a4b3c2d\"}"}],
    "isError": true
  }
}
```

- 工具错误保留中心稳定错误码与 `request_id`；本地失败使用 `mcp.invalid_arguments`、`mcp.center_unreachable`、`mcp.center_invalid_response`、`mcp.internal_error`，完整定义见 [errors.json](../spec/mcp/errors.json)。
- `message` 是安全说明（≤512 字符），不回显参数值、原始响应体、凭据或原文；`request_id` 用于关联中心日志/审计与连接器日志。
- `request_id` 规则：传输响应头始终是本次 HTTP 请求的 ID（合法客户端 `X-Request-Id` 回显，否则 `req_<32 位十六进制>`）；工具调用给每次中心请求发送当前 ID，默认以传输 ID 作为工具结果 `request_id`；若中心 problem 的 `request_id` 或响应头 `X-Request-Id` 合法，则以其为准（`feedstock_request_access` 会把 `/auth/me` 返回的 ID 传给 `/grants/create`），此时工具结果 `request_id` 可能与传输响应头不同。示例中的 UUID 形式 `request_id` 表示客户端提供的合法 `X-Request-Id` 或中心返回值。
- 参数校验在发起中心请求前完成；方法/信封/协议层错误使用 JSON-RPC error（`-32700`、`-32600`、`-32601`、`-32602`、`-32603`）。
- 中心请求使用 15 秒总超时（从发出到读完响应；慢滴流响应同样按总时限中止并映射 `mcp.center_unreachable`）；客户端断开连接时取消进行中的中心请求，不写 JSON-RPC 响应。
- 常见处理：`resource.not_found` 检查项目/文件可见性与 `project_id`；`access.denied`/`grant.*` 按 `access_status` 申请并等待审批；`connector.offline` 检查连接器状态；`auth.*` 检查 PAT 是否过期/撤销；`mcp.center_unreachable` 检查连接器到中心的可达性、`center_url` 与 CA。

## 7. 下载闭环：`feedstock-connector-download`

MCP 不提供下载工具。拿到 `project_id`、`file_id` 与 `access_status` 后，在连接器主机执行：

```bash
feedstock-connector-download --project-id <uuid> --file-id <uuid> --out ./report.pdf
feedstock-connector-download --project-id <uuid> --file-id <uuid> --out ./report.pdf --force --json
```

- **参数**：`--project-id`、`--file-id`（UUID，必填；`file_id` 必须属于该项目且当前账户有权取数）、`--out`（目标文件路径，必填；相对路径按当前工作目录解析，父目录不存在时创建）、`--force`（覆盖已存在目标）、`--json`（stdout 仅 JSON）。
- **模式**：给 `--config` 即进入未安装直跑模式（可单独使用，不要求 `--home`），并显式提供 PAT（`--pat` > `--pat-file` > `FEEDSTOCK_PAT` > `FEEDSTOCK_PAT_FILE`；显式来源非法即退出 2、不回退），不读取 `FEEDSTOCK_CONNECTOR_HOME`/当前指针/`<config 目录>/secrets/pat.txt`；`--config` 与显式 `--home` 同用退出 2。未给 `--config` 时为实例模式：支持 `--home <安装目录>`/`FEEDSTOCK_CONNECTOR_HOME`/当前指针/默认安装目录，只读取实例配置与 `<data>/secrets/pat.txt`，不接受 `--pat`/`--pat-file`（退出 2）并忽略 `FEEDSTOCK_PAT*`。统一入口 `feedstock-connector download` 只使用实例模式。
  ```bash
  # 未安装/排障直跑
  feedstock-connector-download --config /path/connector.json --pat-file /path/pat.txt \
    --project-id <uuid> --file-id <uuid> --out ./report.pdf
  ```
- **前提**：连接器必须正在运行（ticket 由本机连接器核销并取数）；未运行退出 1 并提示由运维处理；未完成配置/PAT 缺失退出 2 并提示由运维处理。
- **流程**：用当前实例的 `connector.json`、CA 与 `<data>/secrets/pat.txt`（`<data>` 为 `connector.json` 所在目录；PAT 读取规则与 `/mcp` 一致：跟随符号链接、最终须为可读普通文件、单令牌无空白/控制字符且 ≤4096 字节）→ 中心项目详情校验并确认文件属于项目 → 向中心申请一次性 ticket → 凭 ticket 直连连接器取数（PAT 不发送给取数请求）→ 校验响应头、大小与 SHA-256 → 原子写入 `--out`。不新增中心 API；原文不经过中心。
- **目标路径规则**：`--out` 必须是非空文件路径；目标为目录失败；目标已存在（普通文件或符号链接）且未传 `--force` 失败；`--force` 只替换目标文件本身，不写穿符号链接；写入使用目标同目录唯一临时文件 + 流式 SHA-256 + `fsync` + 原子重命名；失败清理临时文件、不破坏既有目标，不留下半成品。
- **大小上限**：单个文件最多 1 GiB（`1,073,741,824` 字节）；`Content-Length` 或实际流式字节超过上限时以 `mcp.download_too_large` 失败，不写目标并清理临时文件。
- **容器形态**：agent 下载工具由宿主机直接执行取数与原子写入，只写 `--out`；不调用一次性容器、不写 `<data>/.download-tmp`、不依赖 Docker。实例控制入口的 `download` 也委托同一 agent 工具（宿主侧取数），不启动一次性容器。
- **输出与错误格式**：`--json` 为单行 JSON，字段精确为 `file_id`、`project_id`、`path`（最终宿主目标路径）、`bytes`、`sha256`、`content_hash`（`sha256` 与 `content_hash` 相等）；人读为中文摘要。失败时 stderr 输出 `错误：<说明>（错误码：<code>[；请求 ID：<id>]）` 与 `下一步：…`，stdout 不输出结果。不打印 PAT、连接器凭据、ticket 或 `connector_url`。
- **退出码与错误码契约**：`0` 成功；`1` 运行期/目标/中心/连接器/校验/写入/连接器未运行错误；`2` 用法/配置/PAT/CA 错误。CLI 本地错误码、复用 `mcp.*` 的下载/传输码、1 GiB 上限与退出码的正式定义见 [spec/errors.md](../spec/errors.md) 第 3.2 节；`spec/mcp/errors.json` 仅包含 `/mcp` 端点与工具错误码，不包含 CLI 下载码。

常见失败与处理：

| 错误码 / 现象 | 原因与处理 |
| --- | --- |
| `download.target_exists` | 目标已存在且未传 `--force`；确认后加 `--force` 或换 `--out` |
| `download.target_is_directory` / `download.target_not_regular` | `--out` 指向目录或非普通文件；改指目标文件路径 |
| `download.write_failed` | 无法检查目标路径或路径权限错误；检查目标路径与父目录权限后重试 |
| `mcp.download_too_large` | 文件超过 1 GiB 上限（`Content-Length` 或实际字节）；未写目标、已清理临时文件 |
| `mcp.download_write_failed` | 创建临时文件、写入、`fsync` 或原子重命名失败；检查目标目录权限与磁盘空间 |
| `mcp.download_hash_mismatch` / `mcp.download_incomplete` | 实际字节、响应头 hash 或长度与 ticket 不符，或响应中断；临时文件已清理、旧目标未破坏；重试仍失败时联系数据所有者/部署方 |
| `resource.not_found` | 项目/文件不可见，或 `file_id` 不属于该项目；不要用未知 ID 反复试探 |
| `access.denied` / `grant.*` | 没有有效访问权或申请状态不满足规则；按 `access_status` 申请并等待审批 |
| `connector.offline` | 连接器离线；恢复后重试（中心在签发 ticket 时返回） |
| `mcp.center_unreachable` / `mcp.center_invalid_response` | 无法连接中心/CA 校验失败，或中心返回非预期响应；检查 `center_url`、CA 信任、网络与中心日志 |
| `mcp.connector_unreachable` | 连接器主机无法连接中心返回的取数地址，或 TLS 校验失败；检查 `public_fetch_origin`、证书 SAN、防火墙与 CA 信任 |
| `mcp.connector_invalid_response` | 直连连接器取数返回非预期状态/响应头/响应体；检查连接器日志与网络，失败不会留下最终文件 |
| `ticket.expired` / `ticket.used` | ticket 过期或已核销；重新执行下载命令获取新 ticket |
| 其他中心/连接器 problem（`auth.*`、`validation.failed`、`service.unavailable` 等） | 按透传的稳定错误码与安全说明处理；`auth.*` 由运维确认连接器使用的 PAT/凭据 |
| 连接器未运行（退出 1） | 由运维启动连接器后重试 |
| PAT 缺失/无效或未配置（退出 2） | 由运维确认配置与 `<data>/secrets/pat.txt` 后重试 |

下载成功后，调用方可再次核对 `path` 文件的大小与 SHA-256，并保留 `connector_id`/`path`/`content_hash`/`updated_at`/`access_status` 等溯源字段（来自检索或详情工具结果）。下载审计由中心 `ticket.issue` 与连接器核销 `ticket.redeem` 记录，连接器不回传下载成功/失败。

## 8. 安全边界与最小披露

- **身份**：调用方身份就是连接器 PAT 所属用户；`/mcp` 端点认证只与本机 PAT 文件比对，不调用中心；工具调用中心时由中心按当前用户状态、资源可见性、密级与授权实时裁决。MCP 不接收身份/角色参数，不代他人操作。
- **本地限制**：MCP 监听器只绑定 `127.0.0.1`，仅直接 loopback 对端；`Host` 白名单为 `127.0.0.1:<mcp_port>`、`localhost:<mcp_port>`、`[::1]:<mcp_port>`（大小写不敏感、端口精确），`Host` 存在但为空/其他/非法返回 `403 access.denied`；HTTP/1.1 缺失或重复 `Host` 等畸形请求由 Go HTTP 服务器直接 `400` 拒绝（协议层行为，可能无 problem body，安全边界不变）；带 `Origin` 的请求直接拒绝，不返回 CORS 头，`OPTIONS` 返回 `405`；非 `POST` 返回 `405`；不信任 `X-Forwarded-For`/`Forwarded`。不要通过反向代理暴露 `/mcp`。MCP 端口不提供 `/v1/*`、`/health` 或 CORS。
- **单用户**：连接器与 PAT 服务单用户/专用主机；不提供多租户隔离。同一主机上应以系统账户与文件权限保护连接器数据目录、PAT 与 CA 私钥。
- **凭据**：PAT 仅用于 `/mcp` 认证与调用中心；下载时 PAT 只发往中心，直连连接器的取数请求只携带一次性 ticket。PAT 文件跟随符号链接，最终目标须为可读普通文件（`<data>/secrets/pat.txt`）；`mcp config` 按设计输出 PAT 明文，属敏感信息；日志、错误、工具结果与下载输出不含 PAT、ticket、连接器凭据、原文、查询词、用途或请求体。
- **TLS/CA**：MCP 回环端口为明文 HTTP，不使用 TLS/CA；连接器 HTTPS 端口与中心调用均校验证书链与主机名（最低 TLS 1.2），不跟随重定向、不读取代理环境变量、不提供跳过校验的开关。`mcp config --json` 的 CA 字段供 CLI HTTPS 与手动 CA 信任使用。
- **最小披露**：结果不含原文；`request_id` 关联中心日志/审计与连接器日志；MCP 错误只含稳定错误码、安全说明与 `request_id`，不转发中心/连接器原始错误体。
- **下载落盘**：只写入 `--out` 指定的宿主机路径；容器形态不挂载 agent 目标目录；写入临时文件在失败/中断时清理；接入工具在容器形态的 `.ingest-tmp` 任务目录同样在失败/中断时清理。

## 9. 已知限制

- **仅同主机本地使用**：不提供远程 MCP、远端文件系统描述或远端下载交付；其他网络命名空间、其他主机或其他容器不在支持范围。容器形态依赖 host 网络；MCP 只监听 `127.0.0.1:<mcp_listen_port>`，与 `listen_host` 无关，且请求 `Host` 必须命中白名单。
- **单用户连接器 PAT**：不提供多用户/多租户隔离或每用户独立 MCP PAT；共享同一连接器的调用方共享同一数据源账户身份与 `mcp config` 输出中的 PAT。
- **协议边界**：仅 `2025-11-25`（默认）与 `2025-06-18`；不支持 `2026-07-28` 无握手修订；无 SSE/会话/服务端请求/通知式工具变更；工具集合与 schema 随连接器版本固定，`serverInfo.version` 变化后客户端应重新读取 `tools/list`。
- **不支持治理 MCP 与管理操作**：不提供接入/快照/描述符修改、discoverability 修改、用户/用户组/连接器管理，也不提供审批、拒绝、撤销、`manage_grants`、代他人申请或自报角色/权限；不提供检索 CLI 或检索 SKILL。
- **下载与规模**：只下载单个完整文件，单文件上限 1 GiB（`1,073,741,824` 字节）；不支持项目 ZIP、HTTP Range、断点续传、进度或取消；agent 下载工具不写 `data/`、不调用 Docker、不创建 `.download-tmp`。容器接入工具的任务临时目录（`.ingest-tmp`）与陈旧残留由连接器生命周期清理。
- **Windows**：本地 HTTP MCP（默认 `127.0.0.1:9046/mcp`）、`mcp config` 与 `feedstock-connector-download` 的 Windows 原生运行需按 [docs/windows-connector-acceptance.md](windows-connector-acceptance.md) 实机验收，自动化只做静态检查；系统信任安装成功路径需 root/免密 sudo 环境补测。

## 10. 相关文档

- [本地 MCP 契约](../spec/mcp/README.md) · [工具 schema](../spec/mcp/tools.json) · [服务器元数据](../spec/mcp/server.json) · [错误码](../spec/mcp/errors.json) · [示例](../spec/mcp/examples/)
- [连接器实现与协议](connector.md) · [连接器终端配置](connector-setup.md) · [连接器 Linux 容器化安装](connector-container.md) · [Windows 连接器人工验收](windows-connector-acceptance.md)
- [当前版本业务规则](current.md)（权限、访问申请、审批、取数、审计的唯一来源） · [数据治理规范](data-governance.md) · [部署与验收手册](deployment.md) · [中心 Linux 安装](center-install.md)
- [架构决策 ADR-0013](adr/0013-connector-hosted-local-mcp.md) · [认证契约](../spec/auth.md) · [错误模型](../spec/errors.md) · [审计动作](../spec/audit-actions.md)

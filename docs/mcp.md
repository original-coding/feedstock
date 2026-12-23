# MCP 接入指南

> 面向使用者的接入说明：为本地 agent 配置 stdio、以 Streamable HTTP 部署共享服务、调用四个工具并正确理解权限、访问申请与下载校验。
> 规范正文：[spec/mcp/README.md](../spec/mcp/README.md)（机器可读镜像：[tools.json](../spec/mcp/tools.json)、[server.json](../spec/mcp/server.json)、[errors.json](../spec/mcp/errors.json)、[examples/](../spec/mcp/examples/)）
> 安装与运行细节：[src/mcp/README.md](../src/mcp/README.md) · 业务规则唯一来源：[docs/current.md](current.md) · 架构决策：[ADR-0010](adr/0010-mcp-surface.md)

`feedstock-mcp` 是独立运行在 agent 侧的 MCP 进程：把检索、项目详情、访问申请和原文下载封装为四个工具。它只是新的接入表面，不替代中心或连接器：检索、可见性、密级、审批、ticket 与审计仍由中心与连接器按 [docs/current.md](current.md) 裁决。

## 1. 能力与边界

提供的能力：

- **四种工具**：`feedstock_search_projects`（检索）、`feedstock_get_project`（项目详情）、`feedstock_request_access`（以当前用户身份提交访问申请）、`feedstock_download_file`（下载并校验单个文件）。
- **两种传输**：本地 MCP 客户端启动的 stdio；受信网络内的 Streamable HTTP（`POST /mcp`）。
- **最小披露**：工具结果返回摘要、路径、hash、时效/在线状态、密级、可见性与访问状态，不返回原文；日志只写 stderr，不记录 PAT、ticket、查询词、用途、文件路径或原文。
- **直连取数**：下载时 MCP 向中心申请一次性 ticket，再直连中心返回的连接器地址取数并校验 SHA-256；中心只签发 ticket，不代理、不缓存、不转发原文。

明确不做：

- 不做数据治理 MCP：不接入数据、不提交快照、不修改描述符/discoverability、不管理用户/用户组/连接器；数据接入通过连接器 `setup`/`ingest` 与 [docs/data-governance.md](data-governance.md)、[docs/connector-setup.md](connector-setup.md) 完成。
- 不做管理或审批操作：不提供审批、拒绝、撤销、`manage_grants`、代他人申请或自报角色/权限的入口；`feedstock_request_access` 的受益人固定为当前 PAT 所属用户。
- 不提供检索 CLI、项目 ZIP、HTTP Range、断点续传、取数回执或原文代理；一次下载只取单个完整文件。

协议与版本边界见第 7 节；完整字段、错误码和安全规则见 [spec/mcp/README.md](../spec/mcp/README.md)。

## 2. 前置条件

开始前确认：

1. **中心可用**：MCP 与中心之间为 HTTPS，`--center-url` 是中心源站地址（如 `https://localhost:8443` 或安装器输出的 `https://<访问主机>:<端口>`）。中心部署、健康检查与 CA 见 [docs/center-install.md](center-install.md) 与 [docs/deployment.md](deployment.md)。
2. **当前用户的 PAT**：在中心（Web 管理台或既有 PAT 接口）以使用 MCP 的用户身份创建 personal access token；PAT 与网页会话权限等同，创建时只显示一次。创建与撤销方式见 [docs/web.md](web.md)、[spec/auth.md](../spec/auth.md) 与 [docs/current.md](current.md)。
3. **CA 信任锚**：从部署方/管理员获取部署 CA 文件与指纹，或从中心公开接口 `GET /api/v1/ca` 下载部署 CA 并核对 `X-Feedstock-CA-SHA256` 指纹（DER 编码 SHA-256 小写十六进制）。若中心与连接器证书已由系统信任的 CA 签发，可省略 `--ca-file` 使用系统信任根。首次信任必须核对指纹，不能仅凭一次下载静默建立。
4. **数据源连接器在线**：需要下载时，连接器须在线且其 `public_fetch_url` 对 **MCP 进程所在主机**可达；连接器的配置、证书 SAN 与防火墙见 [docs/connector.md](connector.md) 与 [docs/deployment.md](deployment.md)。
5. **专用下载目录**：必须显式指定；Linux 上须为当前运行用户所有且权限 `0700`，不存在时进程会以 `0700` 创建；Windows 上依赖用户目录 ACL。详见 [src/mcp/README.md](../src/mcp/README.md) 第 6 节。
6. **MCP 客户端**：支持初始化握手时代的 MCP 修订（`2025-11-25` 或 `2025-06-18`）。仅支持 `2026-07-28` 无握手修订的客户端不能接入本表面。

## 3. 本地 agent 接入（stdio）

stdio 适合单用户、单机 agent：客户端启动 `feedstock-mcp`，下载的文件直接落在本机下载目录。完整安装、参数与排查见 [src/mcp/README.md](../src/mcp/README.md)，这里给出从零配置路径。

### 3.1 准备二进制与凭据

```bash
# 1) 解压发布包并核对版本（包结构与校验见 src/mcp/README.md 第 1 节）
sudo mkdir -p /opt/feedstock-mcp
sudo tar -xzf feedstock-mcp-0.1.0-linux-amd64.tar.gz -C /opt/feedstock-mcp --strip-components=1
/opt/feedstock-mcp/feedstock-mcp --version

# 2) PAT 文件：用编辑器或秘密管理工具写入，不要放进命令行参数或仓库
sudo install -d -m 700 /etc/feedstock-mcp
sudo install -m 600 /dev/null /etc/feedstock-mcp/pat
sudo chmod 600 /etc/feedstock-mcp/pat

# 3) CA 文件：保存经指纹核对的部署 CA（PEM）；按实际路径调整
sudo install -m 644 ca.crt /opt/feedstock-mcp/ca.crt

# 4) 专用下载目录：属主为运行用户，权限 0700
sudo install -d -m 700 /var/lib/feedstock-mcp/downloads
sudo chown "$USER" /var/lib/feedstock-mcp/downloads
```

- PAT 只支持 `--pat-file` / `FEEDSTOCK_MCP_PAT_FILE` 或 `FEEDSTOCK_MCP_PAT`；没有 `--pat` 参数。同时配置 PAT 文件与环境变量时只使用 PAT 文件。
- 不要把 PAT 写入客户端配置的 `args`、命令记录、仓库或日志。
- Windows 下使用 `feedstock-mcp.exe`、绝对路径与用户 ACL 保护的 PAT 文件；POSIX 模式位检查不适用。

### 3.2 客户端配置

MCP 服务端 `initialize` 返回的服务标识 `serverInfo.name` 为 `feedstock_mcp`（可执行文件与发布包仍为 `feedstock-mcp`）；工具名使用下划线连接。把示例服务 key `feedstock_mcp` 加入客户端的 MCP 服务列表。多数客户端使用 `mcpServers` 结构；若你的客户端使用其他字段（如 `servers` 或 `command`/`args` 顶层结构），按客户端文档映射同名配置：

```json
{
  "mcpServers": {
    "feedstock_mcp": {
      "command": "/opt/feedstock-mcp/feedstock-mcp",
      "args": [
        "--center-url", "https://localhost:8443",
        "--ca-file", "/opt/feedstock-mcp/ca.crt",
        "--download-dir", "/var/lib/feedstock-mcp/downloads",
        "--pat-file", "/etc/feedstock-mcp/pat"
      ]
    }
  }
}
```

也可以改用环境变量（`FEEDSTOCK_CENTER_URL`、`FEEDSTOCK_MCP_CA_FILE`、`FEEDSTOCK_MCP_DOWNLOAD_DIR`、`FEEDSTOCK_MCP_PAT_FILE`），启动参数优先于环境变量。Windows 示例（路径按实际调整）：

```json
{
  "mcpServers": {
    "feedstock_mcp": {
      "command": "C:\\ProgramData\\feedstock-mcp\\feedstock-mcp.exe",
      "args": [
        "--center-url", "https://localhost:8443",
        "--ca-file", "C:\\ProgramData\\feedstock-mcp\\ca.crt",
        "--download-dir", "C:\\ProgramData\\feedstock-mcp\\downloads",
        "--pat-file", "C:\\ProgramData\\feedstock-mcp\\pat"
      ]
    }
  }
}
```

配置要点：

- `command` 使用绝对路径；运行客户端的用户必须能读取 PAT 文件与 CA 文件，并拥有下载目录。
- 客户端应捕获 MCP 的 stderr 日志以便排查；不要在启动前向 stdout 打印横幅（stdout 只承载协议消息）。
- 同一个 agent 要切换用户时，为不同用户配置不同的 PAT 文件/下载目录，不要共用同一进程或同一 PAT。
- 如果 agent 运行在容器/远程环境，确保其可访问中心与连接器；远程交付不在支持范围，文件会落到 MCP 进程所在主机。

### 3.3 验证本地接入

`initialize` 与 `tools/list` 不访问中心，可先离线验证；真正的工具调用才访问中心：

```bash
printf '%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"manual-check","version":"1.0.0"}}}' \
  '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' \
  | /opt/feedstock-mcp/feedstock-mcp \
      --center-url https://localhost:8443 \
      --ca-file /opt/feedstock-mcp/ca.crt \
      --download-dir /var/lib/feedstock-mcp/downloads \
      --pat-file /etc/feedstock-mcp/pat
```

预期 stdout 只有两行 JSON-RPC 响应（`initialize` 与 `tools/list`），`tools/list` 返回四个工具且顺序固定；stderr 为日志。随后在 agent 中调用 `feedstock_search_projects`（见第 5.1 节）验证中心访问与鉴权。

## 4. 以 HTTP 模式部署共享服务

### 4.1 形态与拓扑

HTTP 模式把 MCP 作为受信网络内的共享服务：多个调用方连接同一个 MCP 主机，每个 HTTP 请求携带自己的 PAT；服务端用中心 `/api/v1/auth/me` 实时校验身份。适合团队内少量受信 agent/工具共享调用，不适合多租户或公网直接暴露。

推荐拓扑：

```text
agent / 调用方 ── HTTPS ──> 反向代理（TLS 终止、访问控制）── HTTP ──> feedstock-mcp（仅监听 127.0.0.1:8765）
                                                                    ├── HTTPS ──> 中心 API（/api/v1/auth/me、/api/v1/search、/api/v1/projects/detail、/api/v1/grants/create、/api/v1/files/fetch-ticket）
                                                                    └── HTTPS ──> 连接器（ticket 直连取数，落到 MCP 主机的下载目录）
```

也可以让 MCP 直接对外监听 HTTPS：非回环 `--listen` 必须同时提供 `--tls-cert` 与 `--tls-key`（PEM、匹配、最低 TLS 1.2）。MCP 不信任 `X-Forwarded-*`/`Forwarded` 等转发头；若由反向代理终止 TLS，请让 MCP 只监听回环。

### 4.2 启动与托管

```bash
FEEDSTOCK_MCP_TRANSPORT=http \
FEEDSTOCK_CENTER_URL=https://localhost:8443 \
FEEDSTOCK_MCP_CA_FILE=/opt/feedstock-mcp/ca.crt \
FEEDSTOCK_MCP_DOWNLOAD_DIR=/var/lib/feedstock-mcp/downloads \
/opt/feedstock-mcp/feedstock-mcp --listen 127.0.0.1:8765
```

不提供系统服务注册；需要常驻时由部署方用 systemd、容器编排或 Windows 服务包装器托管。以下为 Linux systemd 手工托管示例（路径与运行用户按实际调整，未经自动化验收）：

```ini
# /etc/systemd/system/feedstock-mcp.service
[Unit]
Description=feedstock MCP server
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=feedstock
Group=feedstock
Environment=FEEDSTOCK_MCP_TRANSPORT=http
Environment=FEEDSTOCK_CENTER_URL=https://localhost:8443
Environment=FEEDSTOCK_MCP_CA_FILE=/opt/feedstock-mcp/ca.crt
Environment=FEEDSTOCK_MCP_DOWNLOAD_DIR=/var/lib/feedstock-mcp/downloads
Environment=FEEDSTOCK_MCP_LISTEN=127.0.0.1:8765
ExecStart=/opt/feedstock-mcp/feedstock-mcp
Restart=on-failure
RestartSec=3
StandardOutput=journal
StandardError=journal
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ReadWritePaths=/var/lib/feedstock-mcp

[Install]
WantedBy=multi-user.target
```

托管要点：

- 运行用户须拥有下载目录（`0700`）与 PAT/CA 文件读取权；HTTP 模式不需要 PAT 文件或 `FEEDSTOCK_MCP_PAT`，每个请求自带 `Authorization: Bearer <PAT>`。
- 私钥、CA 与配置文件建议 `0600`；MCP 不打印秘密，但 systemd/容器日志仍应交由部署方按最小披露管理。
- `--allowed-origin` 默认空列表，拒绝任何带 `Origin` 的请求；仅当确有非浏览器客户端需要携带 `Origin` 时显式列出精确来源。不返回 CORS 头，`OPTIONS` 返回 `405`，浏览器直连不在支持范围。
- 对外暴露时限制网络来源（防火墙/内网/代理鉴权），并保证 MCP 主机可访问中心与各连接器；MCP 不读取代理环境变量、不跟随重定向。
- 共享下载目录约束见第 4.4 节与第 7 节。

### 4.3 请求格式与示例

端点固定为 `POST /mcp`，只返回单个 JSON 对象（`application/json`）；无会话、无 SSE；`GET`/`DELETE`/`OPTIONS` 返回 `405`（`Allow: POST`）；其他路径返回 `404`。

| 请求头 | 要求 |
| --- | --- |
| `Content-Type` | `application/json`（可带 `charset=utf-8`）；否则 `415` |
| `Accept` | 必须接受 `application/json`（例如 `application/json, text/event-stream`）；否则 `406` |
| `Authorization` | 每个 `POST` 必须为 `Bearer <PAT>`；缺失或格式非法返回 `401` + `WWW-Authenticate` |
| `MCP-Protocol-Version` | 非 `initialize` 请求必须；值为 `2025-11-25` 或 `2025-06-18`；缺失/不支持返回 `400` + `-32602` |
| `Origin` | 若出现必须匹配 `--allowed-origin`；否则 `403` |
| `Mcp-Session-Id` | 不使用；忽略；服务端不签发 |

`initialize` 示例（直接对外 HTTPS 时用 `--cacert` 信任对应 CA；回环明文调试可用 `http://127.0.0.1:8765`）：

```bash
curl -sS https://mcp.example.internal:8765/mcp \
  --cacert /opt/feedstock-mcp/ca.crt \
  -H 'Authorization: Bearer <PAT>' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"curl-example","version":"1.0.0"}}}'
```

后续请求（`tools/list`、`tools/call`、通知）必须带 `MCP-Protocol-Version`：

```bash
curl -sS https://mcp.example.internal:8765/mcp \
  --cacert /opt/feedstock-mcp/ca.crt \
  -H 'Authorization: Bearer <PAT>' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -H 'MCP-Protocol-Version: 2025-11-25' \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"feedstock_search_projects","arguments":{"q":"年度 经营 报告","top_k":5}}}'
```

- `initialize` 与 `tools/list` 也要求有效 PAT；服务端每个请求都调用中心 `/auth/me`，不缓存结果。中心不可用或 `/auth/me` 响应非法时返回 `503 service.unavailable`。
- 工具执行失败仍是 HTTP `200` + JSON-RPC 结果 `isError: true`；只有传输层失败（鉴权、Origin、媒体类型、版本头、请求体过大、方法/路径）才使用非 `200` 或 problem 响应。
- 通知（如 `notifications/initialized`）返回 `202` 空体；非法 JSON/信封返回 `400` + JSON-RPC 错误；请求体超过 1 MiB 返回 `413`。
- 所有 HTTP 响应带 `X-Request-Id` 与 `Cache-Control: no-store`；可用该 ID 关联中心日志/审计与 MCP 日志。

### 4.4 共享部署的下载与隔离

- HTTP 模式下所有调用共享 MCP 主机上的同一个 `--download-dir`；MCP 不按用户或 PAT 建立子目录，不做跨用户文件隔离。不同用户下载同名文件时按原子替换处理，最后完成者生效。
- 调用方下载后得到的是 **MCP 主机**上的 `saved_path`；调用方必须能访问该主机目录，或改用本地 stdio 模式。远程文件交付、按用户分发下载目录与多租户隔离不在本表面范围。
- 部署方应通过主机文件系统权限、网络访问控制与独立运行账户保护下载目录；不要把下载目录指向通用共享目录或文件系统根目录。
- 下载安全规则（专用目录、`0700`/`0600`、临时文件、hash 校验、目录穿越防护）对两种传输一致，详见第 6.3 节与 [spec/mcp/README.md](../spec/mcp/README.md) 第 7 节。

## 5. 四个工具与示例

通用调用形式（stdio 与 HTTP 相同）：

```json
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"<tool>","arguments":{}}}
```

- 成功结果为 `{"content":[{"type":"text","text":"<compact JSON>"}],"structuredContent":{...},"isError":false}`；`content[0].text` 是 `structuredContent` 的紧凑 JSON 序列化，`structuredContent` 只含对应 `outputSchema` 字段，并带 `schema_version: "1"` 与 `request_id`。
- 工具失败为 `isError: true`，不含 `structuredContent`；`content[0].text` 是 `{code, message, request_id}`，`message` 只含安全说明。完整 schema 与示例见 [tools.json](../spec/mcp/tools.json) 与 [examples/](../spec/mcp/examples/)。
- 所有工具都按当前 PAT 用户执行；任何参数都不能指定他人身份、角色、权限或 `manage_grants`。

### 5.1 `feedstock_search_projects`：发现数据

- **用途**：按查询与精确过滤检索可见项目，返回项目卡片、命中文件与访问状态汇总。
- **关键参数**：`q`（可选，≤2048 字符）、`search_mode`（`hybrid` 默认 / `keyword` / `semantic`，仅在 `q` 生效时发送）、`connector_id`、`tags`（重复 tag 去重）、`classification`（`L1`/`L2`）、`project_name`、`path`、`updated_from`/`updated_to`（RFC 3339）、`access_status`（`owner`/`direct`/`granted`/`pending`/`requestable`）、`top_k`（默认 10，1..200）、`page`（默认 1）。
- **不暴露**：`candidate_k`、`rrf_k`、`semantic_min_score`、`metadata_min_score`、`lexical_weight`、`metadata_weight`、`semantic_weight`、`page_size` 等诊断/内部参数；传入会返回 `mcp.invalid_arguments`。
- **结果**：项目卡片保留 `connector_id`、`connector_online`、`project_max_classification`、`owner`、`updated_at`、`access_summary`；`matched_files` 保留 `file_id`、`path`、`content_hash`、`classification`、`discoverability`、`access_status`、`updated_at` 与 `matched_by`。无 `q` 时按更新时间倒序返回可见项目，`matched_files` 为空数组。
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

拿到 `project_id` 与 `file_id` 后，可继续查看项目详情或申请/下载。

### 5.2 `feedstock_get_project`：查看项目与可见文件

- **用途**：查看项目详情、当前用户可见文件列表与每个文件的访问状态；也是下载前确认 `file_id` 属于该项目的权威入口。
- **输入**：`project_id`（必填 UUID）。
- **结果**：项目级 `project_id`、`connector_id`、`project_name`、`project_summary`、`tags`、`project_max_classification`、`owner`、`discoverability`、`updated_at`、`connector_online`；文件级 `files[]` 含 `file_id`、`path`、`summary`、`content_hash`、`classification`、`discoverability`、`access_status`、`updated_at`。
- **不可见/不存在**：返回中心 `resource.not_found`（不泄露存在性）。

请求示例：

```json
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"feedstock_get_project","arguments":{"project_id":"0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01"}}}
```

`structuredContent` 示例（节选）：

```json
{
  "schema_version": "1",
  "request_id": "4d2b0e3f-8c5a-4d9b-af2e-3a4b5c6d7e8f",
  "project_id": "0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01",
  "connector_online": true,
  "files": [
    {
      "file_id": "9c8b7a65-4321-4fed-8cba-0123456789ab",
      "path": "reports/2026/annual-summary.pdf",
      "content_hash": "6db23940dd6bb612ae795b188cb2542a5c6eca991ba35e467f7f66d088f0aaa7",
      "classification": "L2",
      "access_status": "granted",
      "updated_at": "2026-12-18T08:25:00Z"
    }
  ]
}
```

查看 `access_status` 后再决定：已有访问权（`owner`/`direct`/`granted`）通常可直接下载；`requestable` 可提交申请；`pending` 等待审批，不要重复申请。

### 5.3 `feedstock_request_access`：申请访问

- **用途**：以当前 PAT 用户身份，为项目或文件提交 `view` 或 `fetch_raw` 访问申请。
- **输入**：`resource_type`（`project`/`file`）、`resource_id`（UUID）、`action`（仅 `view`/`fetch_raw`）、`purpose`（1..1024 字符，去空白后非空）、可选 `expires_in_days`（1..3650；不传时由中心按默认期限处理）。
- **固定语义**：`subject` 固定为当前 PAT 用户；不发送 `manage_grants`、他人或用户组身份，不调用审批/拒绝/撤销端点。`manage_grants`、身份类字段或非法 `action` 会返回 `mcp.invalid_arguments`。
- **结果**：中心返回的 `Grant` 可见字段（`grant_id`、`resources`、`subject`、`action`、`state`、`purpose`、`created_at` 与可选 `expires_at`/`decided_at`/`decided_by`）+ `schema_version`/`request_id`。普通申请通常返回 `state: "pending"`；是否 pending/active/rejected 由中心裁决，MCP 不修改状态。
- **审批在中心完成**：是否批准、拒绝、撤销、过期由资源所有者与中心按 [docs/current.md](current.md) 处理；MCP 不提供审批入口。`pending` 不产生访问权，审批通过后重新检索/查看详情或直接下载即可。

请求示例：

```json
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"feedstock_request_access","arguments":{"resource_type":"file","resource_id":"9c8b7a65-4321-4fed-8cba-0123456789ab","action":"fetch_raw","purpose":"用于年度经营分析。","expires_in_days":30}}}
```

`structuredContent` 示例（节选）：

```json
{
  "schema_version": "1",
  "request_id": "5e3c1f40-9d6b-4eac-b03f-4b5c6d7e8f90",
  "grant_id": "4d5e6f70-8a9b-4c1d-9e2f-3a4b5c6d7e8f",
  "resources": [{"type": "file", "id": "9c8b7a65-4321-4fed-8cba-0123456789ab"}],
  "subject": {"type": "user", "id": "2a3b4c5d-6e7f-4809-9a1b-2c3d4e5f6a7b"},
  "action": "fetch_raw",
  "state": "pending",
  "purpose": "用于年度经营分析。",
  "created_at": "2026-12-18T09:10:00Z",
  "expires_at": "2026-12-25T09:10:00Z"
}
```

说明：资源所有者为自己资源申请时中心会返回 `validation.failed`（无需申请）；L2 与可见性/授权规则见 [docs/current.md](current.md)。

### 5.4 `feedstock_download_file`：下载并校验

- **用途**：向中心申请一次性 ticket，直连中心返回的连接器下载单个完整文件，校验 hash 后原子保存到 MCP 主机的下载目录。
- **输入**：`project_id` 与 `file_id`（均必填 UUID）。`project_id` 用于读取项目详情，取得结果中的路径、密级、可见性与访问状态，并确认文件属于该项目；`file_id` 来自检索或详情结果。
- **流程**（顺序固定）：参数校验 → `POST /api/v1/projects/detail` 查文件（不在可见文件列表时本地返回 `resource.not_found`）→ `POST /api/v1/files/fetch-ticket` 取 ticket → 校验 `ticket`/`file_hash`/`connector_url`/`expires_at` → 直连连接器（仅携带 `Authorization: Bearer <ticket>`，不发送 PAT/Cookie，不跟随重定向）→ 校验 `Content-Type`/`Content-Disposition`/`Content-Length`/响应头 hash → 流式写临时文件并计算 SHA-256 → 校验通过后原子重命名，失败则清理且不覆盖既有目标。
- **结果字段**：定位（`file_id`、`project_id`、`project_name`、`connector_id`、`owner`、`path`）、内容与校验（`content_hash`、`bytes`、`filename`、`saved_path`）、策略与时效（`classification`、`discoverability`、`access_status`、`updated_at`、`connector_online`）、关联与版本（`schema_version`、`request_id`）。**不返回原文**。
- **调用方校验**：`content_hash` 是本次实际下载并校验的值（等于 ticket 的 `file_hash` 与实际字节 SHA-256）；调用方可再次核对 `saved_path` 文件大小与 SHA-256 是否与结果一致，并记录 `connector_id`/`path`/`content_hash`/`updated_at`/`access_status` 用于溯源。

请求示例：

```json
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"feedstock_download_file","arguments":{"project_id":"0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01","file_id":"9c8b7a65-4321-4fed-8cba-0123456789ab"}}}
```

`structuredContent` 示例（节选，`saved_path` 为 MCP 主机上的实际路径）：

```json
{
  "schema_version": "1",
  "request_id": "6f4d2051-ae7c-4fbd-c140-5c6d7e8f90a1",
  "file_id": "9c8b7a65-4321-4fed-8cba-0123456789ab",
  "project_id": "0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01",
  "project_name": "2026 年度经营分析",
  "connector_id": "6a1d2c3b-4e5f-4a6b-8c7d-9e0f1a2b3c4d",
  "path": "reports/2026/annual-summary.pdf",
  "content_hash": "6db23940dd6bb612ae795b188cb2542a5c6eca991ba35e467f7f66d088f0aaa7",
  "bytes": 31,
  "filename": "annual-summary.pdf",
  "saved_path": "/var/lib/feedstock-mcp/downloads/annual-summary.pdf",
  "classification": "L2",
  "discoverability": "public",
  "access_status": "granted",
  "updated_at": "2026-12-18T08:25:00Z",
  "connector_online": true
}
```

常见失败与处理：

- `resource.not_found`：项目/文件不可见，或 `file_id` 不属于该 `project_id` 的可见文件；不要用未知 ID 反复试探。
- `access.denied`、`grant.*`：没有有效访问权或申请状态不满足规则；按 `access_status` 申请并等待审批，规则见 [docs/current.md](current.md)。
- `connector.offline`：连接器离线；等待恢复后重试（中心在签发 ticket 时返回）。
- `mcp.connector_unreachable`：MCP 主机无法连接 `connector_url` 或 TLS 校验失败；检查连接器 `public_fetch_url`、证书 SAN、防火墙与 CA 信任。
- `ticket.expired` / `ticket.used`：ticket 过期或已核销；重新调用工具获取新 ticket，不要复用已核销的 ticket。
- `mcp.download_hash_mismatch`：实际字节或响应头 hash 与 ticket 不符；失败不会留下最终文件，不要手工使用不完整内容；重试仍失败时联系数据所有者/部署方。
- `mcp.download_path_invalid`、`mcp.download_too_large`、`mcp.download_incomplete`、`mcp.download_write_failed`：分别对应文件名/路径不安全、超过 `--max-download-bytes`、读取中断/超时、落盘失败；按 [src/mcp/README.md](../src/mcp/README.md) 第 10 节排查。

### 5.5 错误结构与排查

工具失败示例（HTTP 仍为 `200`）：

```json
{
  "jsonrpc": "2.0",
  "id": 6,
  "result": {
    "content": [{"type": "text", "text": "{\"code\":\"resource.not_found\",\"message\":\"The resource does not exist or is not visible to the caller.\",\"request_id\":\"7a6b5c4d-3e2f-4a1b-9c8d-7e6f5a4b3c2d\"}"}],
    "isError": true
  }
}
```

- 工具错误保留中心/连接器稳定错误码与 `request_id`；本地失败使用 `mcp.*`（`mcp.invalid_arguments`、`mcp.center_unreachable`、`mcp.center_invalid_response`、`mcp.connector_unreachable`、`mcp.connector_invalid_response`、`mcp.download_*`、`mcp.internal_error`），完整定义见 [errors.json](../spec/mcp/errors.json) 与 [spec/errors.md](../spec/errors.md)。
- `message` 是安全说明（≤512 字符），不回显参数值、原始响应体、凭据或原文；`request_id` 可用于关联中心日志/审计与 MCP 日志。
- 参数错误在发起中心/连接器请求前返回；只有方法/信封/协议层错误才使用 JSON-RPC error（`-32600`、`-32601`、`-32602`、`-32603`、`-32700`）。
- 工具错误与 HTTP 传输错误的对应关系见 [spec/mcp/README.md](../spec/mcp/README.md) 第 4.4、5 节。

## 6. 权限、访问申请、下载校验与最小披露

### 6.1 服务端裁决与身份

- 每次检索、详情、申请、取票都由中心按当前用户、资源状态与授权状态实时裁决；MCP 不在本地做权限判断、不缓存身份、不信任客户端声明的角色/权限。调用方身份就是 PAT 所属用户；MCP 不接收 `role`、`permissions`、`owner`、`actor`、`subject`、`user_id` 等身份参数。
- 哪些用户能看见哪些资源、L1/L2 密级与 `view`/`fetch_raw` 规则、`pending`/`active`/`rejected`/`revoked`/`expired` 状态、审批与有效期、撤销与停用影响，全部以 [docs/current.md](current.md) 为准；本文不重复这些业务规则。`access_status`、`access_summary`、`state` 等字段只是服务端当次裁决结果的呈现。
- MCP 不新增中心 API、权限、角色或审计动作；检索/查看/申请/取票的审计由中心与连接器按 [spec/audit-actions.md](../spec/audit-actions.md) 与 [docs/current.md](current.md) 记录。MCP 不记录下载成功回执，也不代中心做审计。

### 6.2 访问申请语义

- `feedstock_request_access` 只是提交申请：受益人固定当前 PAT 用户，`action` 仅 `view`/`fetch_raw`；不提供 `manage_grants`、代他人/用户组申请、审批、拒绝、撤销或修改资源所有权。
- 所有者主动授权、审批通过/拒绝、撤回与撤销、授权期限与到期，均在中心（Web/API）完成；MCP 不提供这些入口，也不轮询或修改授权状态。申请后可用 `feedstock_get_project`/`feedstock_search_projects` 查看 `access_status`，或等待所有者在中心处理。
- `feedstock_request_access` 不保证获批；`pending` 期间不能取数；重复申请不会绕过审批。申请是否合法（例如所有者为自己资源申请、资源不可见、密级/动作不匹配）由中心判定，MCP 原样返回错误码与 `request_id`。

### 6.3 下载校验与文件安全

- 下载前须已有访问权：中心在签发 ticket 时校验用户状态、可见性与 `fetch_raw` 权限，连接器核销 ticket 时再次校验；任一条件变化即失败。MCP 不能绕过、缓存或预取 ticket。
- ticket 一次性、短期有效并绑定用户/连接器/文件/hash/动作；MCP 只把 ticket 放在发往连接器的 `Authorization` 头中，不写入 URL、结果、文件或日志；PAT 只发往中心，绝不发往连接器。
- 文件内容以 ticket 的 `file_hash`（SHA-256）为准：MCP 流式校验实际字节摘要与响应头 `X-Feedstock-Content-Hash`（若存在），不一致则失败并清理临时文件；不完整响应、超限响应、重定向或媒体类型不符也会失败。
- 文件只写入启动时配置并校验通过的专用下载目录：临时文件 `0600`、唯一命名、`fsync` 后原子重命名；最终文件 `0600`、位于下载目录内且为直接子项；文件名从 `Content-Disposition`/中心路径安全归一化，目录穿越与不安全文件名被拒绝或回退。MCP 不创建目录外文件、不跟随符号链接、不覆盖非普通文件。
- 下载成功只表示文件已保存并通过校验；`saved_path` 在 MCP 主机上。调用方应按业务需要再次校验文件 hash，并保存/展示来源连接器、路径、hash、更新时间/在线状态、密级与访问状态等溯源字段。

### 6.4 最小披露

- 结果不包含原文；日志只写 stderr，且不记录 PAT、`Authorization`、ticket、密码、连接器凭据、原文片段、请求/响应体、`q`、`purpose`、`tags`、文件路径、`Content-Disposition`、`connector_url`、原始错误体或堆栈。
- 工具错误与传输 problem 只包含稳定错误码、安全说明与 `request_id`；MCP 不向调用方转发中心/连接器的原始错误体。中心/连接器 `detail` 仅作为安全说明并截断、清理控制字符。
- 最小披露不代表调用方可以忽略本地安全：调用方应保护 PAT 文件、CA/TLS 私钥与下载目录，避免把 `saved_path` 内容或敏感结果写入不受控日志。

## 7. 已知限制

- **共享 HTTP 下载目录**：HTTP 模式下所有调用写 MCP 主机同一 `--download-dir`，不做按用户隔离、不做远程文件交付；不同用户同名文件按原子替换处理（最后完成者生效）。远程调用方须能访问该主机目录，或改用本地 stdio；部署方负责目录与主机访问控制。多租户共享下载不在支持范围。
- **非回环 TLS 要求**：非回环 `--listen` 必须同时提供 `--tls-cert` 与 `--tls-key`；不提供跳过证书/主机名校验的开关或默认回退。反向代理终止 TLS 时 MCP 只应监听回环；MCP 不信任转发头。没有自动证书签发、自动 CA 下载/安装或系统信任修改；首次信任必须核对 CA 指纹。
- **版本边界**：MCP 修订仅 `2025-11-25`（默认）与 `2025-06-18`，通过 `initialize` 协商；不支持 `2026-07-28` 无握手修订。工具集合与 schema 随二进制版本固定，工具列表无分页、无 `listChanged` 通知、无 SSE/会话/服务端请求；结果契约当前为 `schema_version: "1"`，客户端应在 `serverInfo.version` 变化后重新读取 `tools/list`。
- **不支持治理 MCP 与管理操作**：不提供接入/快照/描述符修改、discoverability 修改、用户/用户组/连接器管理，也不提供审批、拒绝、撤销、`manage_grants`、代他人申请或自报角色/权限。
- **中心不代理原文**：下载由 MCP 直连连接器；中心只签发 ticket 并由连接器核销，不接收、不缓存、不转发原文字节。MCP 也不上传或转发原文给中心。
- **HTTP 场景边界**：仅 `POST /mcp`，无 CORS/`OPTIONS` 预检，无 `GET` SSE 流，无会话；浏览器直连不在支持范围。每个 HTTP 请求（含 `initialize`/`tools/list`）都依赖中心 `/auth/me`，中心不可用时 HTTP 入口不可用。不读取代理环境变量、不跟随重定向。
- **下载与规模**：只下载单个完整文件；不支持项目 ZIP、HTTP Range、断点续传、并发去重、取消或进度；默认单文件上限 1 GiB（`--max-download-bytes`），固定超时（中心 API 单次 15 秒、连接器连接/TLS 10 秒、响应头 30 秒、单次下载 30 分钟等）。进程被强制终止可能遗留 `.feedstock-tmp-*`，需人工清理。
- **Windows 运行边界**：发布包含 `feedstock-mcp.exe`（`windows/amd64`），已完成包结构、PE 架构与哈希校验；实际 Windows 运行、证书信任与 ACL 行为需在 Windows 环境确认。Windows 跳过 POSIX 目录模式/属主检查，下载目录访问控制依赖用户目录 ACL；本包不提供 Windows 服务注册。
- **服务化与证书生命周期**：不提供 systemd/Windows Service 安装，托管与日志轮转由部署方负责；不提供 CRL/OCSP、自动续期或在线轮换；更换 CA/证书后需重新分发信任并重启进程。
- **其他**：不提供检索 CLI、取数回执、项目 ZIP、字段级脱敏、L3/L4；数据治理 SKILL（独立交付，连接器操作只调用全局 CLI `feedstock-connector`）与连接器 `setup`/`ingest` 属于接入侧能力，不通过 MCP 提供；检索、申请与下载由 MCP 或中心 Web 提供。

## 8. 验证与排障清单

快速自检：

```bash
# 二进制与参数（不需要配置）
/opt/feedstock-mcp/feedstock-mcp --version
/opt/feedstock-mcp/feedstock-mcp --help

# 离线协议检查：initialize + tools/list（不访问中心）
printf '%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"self-check","version":"1.0.0"}}}' \
  '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' \
  | /opt/feedstock-mcp/feedstock-mcp \
      --center-url https://localhost:8443 \
      --download-dir /var/lib/feedstock-mcp/downloads \
      --pat-file /etc/feedstock-mcp/pat
```

- 启动失败先看 stderr 的配置项提示与退出码（`2` 配置/用法，`1` 运行期）；`--help`/`--version` 不需要任何配置。
- HTTP 调用失败先看状态码与 `request_id`：`401` 检查 PAT；`403` 检查 Origin；`400 -32602` 检查 `MCP-Protocol-Version`；`405`/`406`/`415`/`413` 检查方法、`Accept`、`Content-Type` 与请求大小；`503` 检查中心可达性与 CA。
- 工具错误按 `code` 与 `request_id` 排查；CA/下载目录/连接器可达性/TLS 与下载错误见 [src/mcp/README.md](../src/mcp/README.md) 第 10 节。
- 打包与冒烟验证：`bash scripts/package-mcp.sh` 会交叉构建 Linux/Windows 包并验证结构、哈希、`--help`/`--version`、stdio `initialize`/`tools/list` 与 fake 中心四工具调用；产物在 `tmp/mcp-package/`，校验摘要见 `tmp/mcp-package/package-info.txt`。
- 日志与审计：MCP 日志在 stderr；中心/连接器日志与审计查询按 [docs/deployment.md](deployment.md) 与 [docs/current.md](current.md)。日志扫描不应出现 PAT、ticket、密码或原文。

## 9. 相关文档

- [MCP 表面契约](../spec/mcp/README.md) · [工具 schema](../spec/mcp/tools.json) · [服务器元数据](../spec/mcp/server.json) · [错误码](../spec/mcp/errors.json) · [示例](../spec/mcp/examples/)
- [feedstock-mcp 安装与运行](../src/mcp/README.md) · [打包脚本](../scripts/package-mcp.sh) · [MCP 自动化测试](../tests/mcp/README.md) · [MCP 实栈 E2E](../scripts/e2e-mcp.sh)
- [当前版本业务规则](current.md)（权限、访问申请、审批、取数、审计的唯一来源）
- [中心 Linux 安装](center-install.md) · [连接器终端配置](connector-setup.md) · [数据治理规范](data-governance.md) · [部署与验收手册](deployment.md) · [连接器说明](connector.md) · [Web 管理台](web.md)
- [架构决策 ADR-0010](adr/0010-mcp-surface.md) · [认证契约](../spec/auth.md) · [错误模型](../spec/errors.md) · [审计动作](../spec/audit-actions.md)

# feedstock-mcp 安装与运行

`feedstock-mcp` 是 feedstock 的独立 agent 侧 MCP 进程，MCP 服务标识（`serverInfo.name`）为 `feedstock_mcp`；可执行文件与发布包仍为 `feedstock-mcp`，工具名使用下划线连接。把检索、项目详情、访问申请和原文下载封装为四个 MCP 工具，支持本地客户端启动的 **stdio** 与受信网络内的 **Streamable HTTP** 两种传输。它不直连数据库、不复制权限/审批逻辑；所有操作调用中心 HTTP API，下载时向中心申请一次性 ticket 后直连连接器，校验 SHA-256 并落盘。

- 工具与协议契约：[spec/mcp/README.md](../../spec/mcp/README.md)（机器可读镜像：[tools.json](../../spec/mcp/tools.json)、[server.json](../../spec/mcp/server.json)、[errors.json](../../spec/mcp/errors.json)）
- 面向使用者的接入指南：[docs/mcp.md](../../docs/mcp.md)
- 业务规则（唯一来源）：[docs/current.md](../../docs/current.md)
- 架构决策：[ADR-0010](../../docs/adr/0010-mcp-surface.md)

本文说明包的安装、启动配置、两种传输、CA 信任、下载目录与权限、退出码和排查。`--help` 始终输出当前二进制的全部参数与环境变量；`spec/mcp/README.md` 第 3–7 节是逐字段的规范正文。

## 1. 包内容与安装

发布包按平台命名，解压后目录结构如下：

```text
feedstock-mcp-<version>-<os>-<arch>/
├── feedstock-mcp             # Linux 可执行文件（Windows 包为 feedstock-mcp.exe）
├── README.md                 # 本文件
├── BUILD-INFO.json           # 版本、commit、构建时间、平台/架构、Go 版本与文件哈希
└── examples/
    ├── stdio.env.example     # stdio 环境变量示例（占位值，不是真实配置）
    ├── http.env.example      # HTTP 模式环境变量示例
    └── mcp-client.example.json # 通用 MCP 客户端配置示例
```

`BUILD-INFO.json` 记录包标识、版本、commit、构建时间、平台/架构、Go 版本、二进制与其余文件的 SHA-256；可用它核对包内文件是否被改动。发布包不包含源码、测试、构建缓存、PAT、CA 私钥、原文或测试夹具。

安装步骤（Linux 示例）：

```bash
# 1. 核对下载到的压缩包 SHA-256（以发布方给出的摘要为准）
sha256sum feedstock-mcp-0.1.0-linux-amd64.tar.gz

# 2. 解压到固定目录
sudo mkdir -p /opt/feedstock-mcp
sudo tar -xzf feedstock-mcp-0.1.0-linux-amd64.tar.gz -C /opt/feedstock-mcp --strip-components=1

# 3. 核对二进制版本与 BUILD-INFO 中的哈希（二进制默认已带可执行权限）
/opt/feedstock-mcp/feedstock-mcp --version
sha256sum /opt/feedstock-mcp/feedstock-mcp
```

Windows 示例（PowerShell，解压后把顶层目录更名为 `feedstock-mcp`）：

```powershell
Expand-Archive .\feedstock-mcp-0.1.0-windows-amd64.zip -DestinationPath C:\ProgramData
Rename-Item C:\ProgramData\feedstock-mcp-0.1.0-windows-amd64 feedstock-mcp
C:\ProgramData\feedstock-mcp\feedstock-mcp.exe --version
Get-FileHash C:\ProgramData\feedstock-mcp\feedstock-mcp.exe -Algorithm SHA256
```

- 二进制为 Go 静态构建，不依赖目标机的 Go、Node、Python 或系统 CA 工具；运行时只需要网络访问中心与连接器，以及可写的下载目录。
- 发布与验证覆盖 Linux `amd64`/`arm64` 与 Windows `amd64`；其他平台未验证，可按 `go build` 自行构建。
- 本包不提供系统服务注册（systemd、Windows Service、计划任务）；请前台运行或由部署方自行托管。
- 升级时替换二进制并重启进程；`serverInfo.version` 或工具集合变化后，MCP 客户端应重新读取 `tools/list`（服务端不发送 `listChanged` 通知）。

### 从源码构建与打包

在仓库根目录执行：

```bash
bash scripts/run.sh go build -trimpath -buildvcs=false -ldflags="-s -w" -o tmp/feedstock-mcp ./src/cmd/feedstock-mcp
tmp/feedstock-mcp --version

# 交叉构建并生成发布包（Linux tar.gz、Windows zip），同时执行结构与冒烟校验
bash scripts/package-mcp.sh
bash scripts/package-mcp.sh --help
```

`scripts/package-mcp.sh` 默认构建 `linux/amd64`、`windows/amd64`、`linux/arm64`，产物写入 `tmp/mcp-package/`（不提交）；可用 `--targets` 选择目标、`--out-dir` 指定输出目录、`--skip-smoke` 跳过 fake 中心工具调用冒烟。打包脚本需要 Go、Python 3 与 OpenSSL（OpenSSL 仅用于生成临时自签证书）；运行二进制不需要这些额外工具。

## 2. 快速开始：stdio

stdio 模式由本地 MCP 客户端启动进程，适合单用户、单机 agent；下载文件直接落到本机配置的下载目录。

1. **准备 PAT**：使用当前用户在中心创建的 personal access token（创建入口与权限见 [docs/web.md](../../docs/web.md)、[spec/auth.md](../../spec/auth.md) 与 [docs/current.md](../../docs/current.md)）。写入独立文件，权限 `0600`；不要把 PAT 放进命令行参数或提交到仓库。

   ```bash
   sudo install -d -m 700 /etc/feedstock-mcp
   # 用编辑器或秘密管理工具写入 /etc/feedstock-mcp/pat，避免进入 shell 记录
   sudo chmod 600 /etc/feedstock-mcp/pat
   ```

   stdio 也支持 `FEEDSTOCK_MCP_PAT` 环境变量；没有 `--pat` 参数。同时配置 PAT 文件与环境变量时，只使用 PAT 文件。

2. **准备 CA 文件**：向部署方取得部署 CA（或按第 5 节从中心公开接口取得并核对指纹），保存为 PEM 文件，例如 `/opt/feedstock-mcp/ca.crt`。若中心与连接器证书已由系统信任的 CA 签发，可省略 `--ca-file` 并使用系统信任根。

3. **准备专用下载目录**：不存在时进程会以 `0700` 创建；已存在时须属于当前有效用户且权限恰为 `0700`（Linux）。建议预先创建：

   ```bash
   sudo install -d -m 700 /var/lib/feedstock-mcp/downloads
   sudo chown "$USER" /var/lib/feedstock-mcp/downloads   # 按实际运行用户调整
   ```

4. **配置 MCP 客户端**：把以下配置加入客户端的 MCP 服务列表（多数客户端使用 `mcpServers` 结构，字段名以客户端文档为准；路径按实际安装位置调整）：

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

   Windows 下 `command` 指向 `feedstock-mcp.exe`，路径使用绝对路径；若路径包含空格，按客户端要求加引号。替代做法是把 `FEEDSTOCK_CENTER_URL`、`FEEDSTOCK_MCP_CA_FILE`、`FEEDSTOCK_MCP_DOWNLOAD_DIR`、`FEEDSTOCK_MCP_PAT_FILE` 配到客户端的环境变量中，仅在 `args` 保留必要参数。

5. **验证启动**：`initialize` 与 `tools/list` 不访问中心，可直接离线验证（以下示例通过 `--pat-file` 读取，无需在命令中写 PAT）：

   ```bash
   printf '%s\n' \
     '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"manual-check","version":"1.0.0"}}}' \
     '{"jsonrpc":"2.0","method":"notifications/initialized"}' \
     '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' \
     | /opt/feedstock-mcp/feedstock-mcp \
         --center-url https://localhost:8443 \
         --download-dir /var/lib/feedstock-mcp/downloads \
         --pat-file /etc/feedstock-mcp/pat
   ```

   stdout 应只出现两行 JSON-RPC 响应（`initialize` 与 `tools/list`），`tools/list` 返回四个工具；stderr 为日志。实际调用工具时才访问中心，PAT 与权限由中心裁决。

`examples/` 下的示例文件与上述配置等价，可作为起点复制修改；示例中的路径与 URL 均为占位值。

## 3. 参数与环境变量

优先级：启动参数 > 环境变量；PAT 文件 > `FEEDSTOCK_MCP_PAT`。值型参数支持 `--flag value` 与 `--flag=value`；`--allowed-origin` 可重复。**不存在 `--pat` 参数**，PAT 不进入命令行。

| 配置 | 启动参数 | 环境变量 | 默认 | 说明 |
| --- | --- | --- | --- | --- |
| 传输 | `--transport` | `FEEDSTOCK_MCP_TRANSPORT` | `stdio` | `stdio` 或 `http` |
| 中心基地址 | `--center-url` | `FEEDSTOCK_CENTER_URL` | 必填 | 绝对 `https://` 源站；不得含 userinfo、query、fragment 或非 `/` 路径；末尾 `/` 忽略 |
| PAT 文件 | `--pat-file` | `FEEDSTOCK_MCP_PAT_FILE` | 无 | 仅 stdio；可读普通文件，去首尾空白后 1..4096 字节且不含控制字符 |
| PAT 值 | 不提供 | `FEEDSTOCK_MCP_PAT` | 无 | 仅 stdio；去除首尾空白后非空 |
| CA 信任锚 | `--ca-file` | `FEEDSTOCK_MCP_CA_FILE` | 无 | PEM；设置后**只**信任该文件中的证书（不叠加系统根）；可包含多张 CA 证书 |
| 下载目录 | `--download-dir` | `FEEDSTOCK_MCP_DOWNLOAD_DIR` | 必填 | 两种传输均必填；专用目录；校验/创建规则见第 6 节 |
| HTTP 监听 | `--listen` | `FEEDSTOCK_MCP_LISTEN` | `127.0.0.1:8765` | 仅 http；`host:port`（IPv6 用 `[addr]:port`），端口 1..65535 |
| 入站 TLS 证书 | `--tls-cert` | `FEEDSTOCK_MCP_TLS_CERT` | 无 | 仅 http；PEM；非回环监听必填 |
| 入站 TLS 私钥 | `--tls-key` | `FEEDSTOCK_MCP_TLS_KEY` | 无 | 仅 http；PEM；与 `--tls-cert` 成对 |
| 允许的 Origin | `--allowed-origin`（可重复） | `FEEDSTOCK_MCP_ALLOWED_ORIGINS`（逗号分隔） | 空 | 仅 http；空表示拒绝任何带 `Origin` 的请求；每项须为 `scheme://host[:port]` |
| 最大下载字节数 | `--max-download-bytes` | `FEEDSTOCK_MCP_MAX_DOWNLOAD_BYTES` | `1073741824`（1 GiB） | 整数 `1..9223372036854775807`；两种传输均生效 |

校验约定：

- `--help` 与 `--version` 可在任意位置出现，不需要中心地址、PAT、下载目录或 CA，也不发起网络请求；`--version` 输出 `feedstock-mcp <version>`，版本与 `serverInfo.version`、`BUILD-INFO.json` 一致。
- 与当前传输无关的**显式**启动参数会导致退出码 `2`（例如 stdio 传 `--listen`、`--tls-cert`、`--tls-key`、`--allowed-origin`，或 http 传 `--pat-file`）；无关的环境变量被忽略。
- HTTP 模式忽略 `FEEDSTOCK_MCP_PAT` 与 `FEEDSTOCK_MCP_PAT_FILE`，不使用启动期 PAT 作为回退身份。
- 不支持位置参数；未知参数、非法枚举、缺失值或冲突配置均以退出码 `2` 结束，说明写 stderr 且不回显参数值。
- 不提供配置文件、配置发现、自动生成证书或自动下载 CA；超时与消息大小上限为固定契约值，不提供调优参数（最大下载字节数除外）。

## 4. 传输模式

### 4.1 stdio（默认）

- 客户端启动 `feedstock-mcp`，通过 stdin/stdout 交换 JSON-RPC 2.0：每条消息一行 UTF-8 JSON，不得含内嵌换行；单行上限 1 MiB（含换行前）。
- **stdout 只写协议消息**（或 `--help`/`--version`）；日志、诊断与错误说明只写 stderr。MCP 客户端配置里的包装脚本也不能向 stdout 输出额外文本。
- 生命周期：第一个非 `ping` 请求必须是 `initialize`；随后可发送 `notifications/initialized`、`tools/list`、`tools/call`、`ping`。`initialize` 前只接受 `initialize` 与 `ping`；`notifications/initialized` 等通知不产生 stdout 输出。
- stdin EOF 时进程停止读取、等待/中止在途调用后以 `0` 退出；stdout 写失败（如管道关闭）以 `1` 退出。
- 初始化与 `tools/list` 可离线完成（仍校验配置与下载目录）；工具调用才访问中心。stdio 不在启动时验证 PAT，鉴权由中心在调用时裁决。

### 4.2 Streamable HTTP

HTTP 模式是受信网络内的共享 MCP 服务：每个请求自带 `Authorization: Bearer <PAT>`，服务端用中心 `/api/v1/auth/me` 校验身份；无会话、无 SSE、无 CORS。

前台启动示例：

```bash
FEEDSTOCK_MCP_TRANSPORT=http \
FEEDSTOCK_CENTER_URL=https://localhost:8443 \
FEEDSTOCK_MCP_CA_FILE=/opt/feedstock-mcp/ca.crt \
FEEDSTOCK_MCP_DOWNLOAD_DIR=/var/lib/feedstock-mcp/downloads \
/opt/feedstock-mcp/feedstock-mcp --listen 127.0.0.1:8765
```

- 默认监听 `127.0.0.1:8765`（仅回环，明文 HTTP 可接受）。**非回环监听必须同时提供 `--tls-cert` 与 `--tls-key`**，由 MCP 直接提供 HTTPS；缺少任一或以 `--transport stdio` 传入都会退出 `2`。
- 推荐部署方式：MCP 只监听回环，由反向代理终止 TLS；MCP 不信任 `X-Forwarded-*`、`Forwarded` 等转发头，也不推断外部协议或来源。若直接对外监听，使用部署方签发的证书与私钥（例如由部署 CA 或组织 CA 签发），并限制来源网络。
- 唯一端点：`POST /mcp`。其他路径返回 `404`；`GET`、`DELETE`、`OPTIONS` 返回 `405`（`Allow: POST`）；不支持 SSE 流、会话终止、JSON-RPC 批处理与 `Mcp-Session-Id`。
- 请求头要求：
  - `Authorization: Bearer <PAT>`：每个 `POST /mcp` 必须携带；缺失或格式非法返回 `401` + `WWW-Authenticate: Bearer realm="feedstock-mcp"`；`tools/list` 同样要求有效 PAT。
  - `Content-Type: application/json`（可带 `charset=utf-8`）；`Accept` 必须接受 `application/json`（如 `application/json, text/event-stream`）；`Content-Encoding` 必须缺省或 `identity`。
  - `MCP-Protocol-Version`：非 `initialize` 请求必须，值为 `2025-11-25` 或 `2025-06-18`；`initialize` 可选。缺失或不支持返回 `400` + JSON-RPC `-32602`。
  - `Origin`：若出现，必须匹配 `--allowed-origin` 列表之一，否则 `403`；`Origin: null` 不允许。默认空列表拒绝任何带 `Origin` 的请求；不返回 CORS 响应头，浏览器直连不在支持范围。
- 请求体是单个 JSON-RPC 请求或通知（≤ 1 MiB）：普通请求/工具调用返回 `200` + 单个 JSON 响应；通知返回 `202` 空体；解析或信封错误返回 `400` + JSON-RPC 错误；传输层鉴权/媒体类型/大小/Origin/方法/路径错误返回对应 `4xx` `application/problem+json`。工具执行失败仍是 HTTP `200` + `result.isError: true`。
- 每个 HTTP 请求都调用中心 `/auth/me` 验证 PAT（不缓存）；中心不可用或返回非 problem 响应时返回 `503 service.unavailable`。所有 HTTP 响应带 `X-Request-Id` 与 `Cache-Control: no-store`。
- 无状态：不签发会话；每个请求独立鉴权与处理，客户端仍应先 `initialize`，并在后续请求发送协商后的 `MCP-Protocol-Version`。
- 共享 HTTP 模式下所有调用写入同一 `--download-dir`，文件访问控制由部署方通过主机权限负责；详见第 6 节。

最小请求示例（回环明文；对外部署时改用 HTTPS 并信任对应 CA）：

```bash
# tools/list（无状态，可直接携带版本头；客户端通常先 initialize）
curl -sS http://127.0.0.1:8765/mcp \
  -H 'Authorization: Bearer <PAT>' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -H 'MCP-Protocol-Version: 2025-11-25' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}'
```

注意：`<PAT>` 是占位符，需替换为实际令牌；不要把它写进脚本记录或日志。

## 5. TLS 与 CA 信任

**出站连接（中心与连接器）**

- 所有出站请求必须使用 HTTPS，最低 TLS 1.2，校验证书链与主机名；不提供关闭校验的参数、环境变量或回退路径。
- 设置 `--ca-file` 时，只使用该 PEM 文件中的证书作为信任锚（不叠加系统根）；未设置时使用运行平台的系统信任根。中心与连接器共用同一组信任锚（部署 CA 通常同时签发中心与连接器证书）。需要同时信任多个 CA 时，把它们放进同一个 PEM 文件。
- 获取部署 CA：中心提供公开的 `GET /api/v1/ca` 下载接口（只返回 CA 证书，不返回私钥），并在响应中给出 `X-Feedstock-CA-SHA256` 指纹；部署安装器/管理员也会输出 CA 路径与指纹。**首次信任必须核对指纹**：把下载到的 CA 的 SHA-256 与安装器/管理员给出的值比对，确认一致后再保存为 `--ca-file`；不能仅凭一次未验证的下载就静默信任。
- 使用组织 CA 时：若证书链和主机名已由系统信任，可省略 `--ca-file`；否则传入组织 CA PEM。MCP 不自动从中心下载 CA、不修改系统信任库、不生成或分发证书。
- 出站不跟随 HTTP 重定向（`3xx` 按无效响应处理），也不读取 `HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY` 等代理环境变量；需要代理时由部署层透明转发。
- 连接器地址来自中心签发的 ticket 响应（`connector_url`），MCP 只校验它是合法 `https://` 取数地址，不把它当作信任锚来源。

**入站连接（HTTP 模式）**

- 非回环 `--listen` 必须提供 `--tls-cert` 与 `--tls-key`；证书与私钥须为可解析且匹配的 PEM，最低 TLS 1.2，不要求客户端证书。MCP 不自动生成证书；证书由部署方签发与轮换。
- 反向代理终止 TLS 时，让 MCP 只监听回环（可省略入站证书），由代理负责对外证书、访问控制与审计；代理必须保留 `Authorization`、`Content-Type`、`Accept`、`MCP-Protocol-Version`、`Origin` 等请求头，且不要把未鉴权流量直接转发到 MCP。
- `--ca-file` 只影响 MCP 的出站信任；入站证书与 `--ca-file` 是两套配置，互不替代。

**证书与私钥文件权限**

- TLS 私钥与 PAT 文件建议权限 `0600`，由部署方负责；MCP 不修改 PAT 文件权限，也不会把私钥或 PAT 写入日志、结果或包内。`--ca-file` 只含公开证书，可按 `0644` 分发。

## 6. 下载目录、权限与文件落盘

- `--download-dir` / `FEEDSTOCK_MCP_DOWNLOAD_DIR` **两种传输都必填**，没有默认目录；不得使用 cwd、临时目录或 `$HOME`。目录必须是专用于 MCP 下载的目录，不能是文件系统根目录 `/` 或与其他进程共享的通用目录。
- 相对路径按进程 cwd 解析为绝对路径；解析符号链接后必须指向目录。目录不存在时以 `0700` 创建（必要时递归创建父目录）并确保最终权限为 `0700`；后续 `saved_path` 使用解析后的绝对路径。
- 目录已存在时，POSIX 上必须是当前有效用户拥有的目录且权限**恰为 `0700`**（不得有 group/other 位）；否则启动失败、退出码 `2`，MCP 不擅自修改既有目录权限。权限不符时由运维执行 `chmod 700 <dir>` 并确认属主。
- Windows 上跳过 POSIX 属主/模式位检查，按用户配置目录与 ACL 管理；请把下载目录放在仅运行账户可访问的位置。
- 最终文件权限为 `0600`，临时文件同样为 `0600`。写入流程：校验响应头与文件名 → 在下载目录内创建唯一临时文件 `.feedstock-tmp-<32 位十六进制>`（`O_EXCL`）→ 流式计算 SHA-256 并检查字节数上限 → `fsync` 并关闭 → 校验 `Content-Length`、响应头 hash 与 `ticket.file_hash` → 同目录内原子重命名到最终路径。
- 任何失败路径都关闭并删除临时文件，不留下半成品，也不覆盖既有目标；覆盖已有目标仅限下载目录内的普通文件，且以原子替换完成。目标已存在但不是普通文件（目录、符号链接等）时返回 `mcp.download_write_failed`，不跟随符号链接。
- 文件名来自连接器 `Content-Disposition`（优先 `filename*`，其次 `filename`）、中心路径末段或 `file-<file_id>`；目录穿越、非法字符、`.feedstock-tmp-` 前缀等会被拒绝或回退。所有文件都落在下载目录内；`saved_path` 是目录的直接子项。
- 单文件大小上限默认 1 GiB，可用 `--max-download-bytes` 调整；`Content-Length` 超限会在创建临时文件前失败，分块传输在读取中持续检查。超时与大小上限固定为契约值（除最大下载字节数外不可调）。
- 进程被强制终止可能遗留 `.feedstock-tmp-*`；MCP 启动时不自动清理（避免误删其他进程文件），运维确认无进程运行后可手工清理。
- **共享 HTTP 模式限制**：所有调用共享同一 `--download-dir`，MCP 不按用户或 PAT 建立子目录，不做跨用户文件隔离；不同用户下载同名文件时按原子替换处理，最后完成者生效。部署方必须限制该目录与 MCP 主机的访问权限，或改用单用户 stdio；远程文件交付与多租户共享下载不在本表面范围。

## 7. 工具、协议版本与版本策略

四个工具（工具名、顺序、描述与输入/输出 schema 以仓库内 `spec/mcp/tools.json` 为准，完整说明与示例见仓库内 `docs/mcp.md` 与 `spec/mcp/examples/`）：

| 工具 | 用途 | 关键输入 |
| --- | --- | --- |
| `feedstock_search_projects` | 检索可见项目并返回项目卡片与命中文件 | `q`、`search_mode`、连接器/标签/密级/项目名/路径/时间/访问状态过滤、`top_k`、`page` |
| `feedstock_get_project` | 查看项目与当前用户可见文件、访问状态 | `project_id` |
| `feedstock_request_access` | 以当前 PAT 用户身份提交访问申请 | `resource_type`、`resource_id`、`action`（`view`/`fetch_raw`）、`purpose`、可选 `expires_in_days` |
| `feedstock_download_file` | 取 ticket 后直连连接器下载并校验落盘 | `project_id` 与 `file_id`（均必填） |

- 结果保留连接器、路径、hash、更新时间/在线状态、密级、可见性与访问状态；成功结果含 `schema_version: "1"` 与 `request_id`，不以摘要文本替代溯源字段。
- 工具失败返回 `isError: true` 的工具结果：`content[0].text` 为 `{code, message, request_id}`，`message` 只含安全说明；中心/连接器错误码原样透传，本地失败使用 `mcp.*`（见 [errors.json](../../spec/mcp/errors.json)）。协议层错误才使用 JSON-RPC error。
- MCP 协议修订支持 `2025-11-25`（默认）与 `2025-06-18`，通过 `initialize` 协商；不支持 `2026-07-28` 无握手修订。服务端只声明 `tools` 能力（`listChanged: false`），工具集合随二进制版本固定，工具列表无分页、无变更通知。
- 结果契约当前为 `schema_version: "1"`；新增可选输出字段或新工具属于同版本增量，删除/改义字段、改变必填性或错误语义属于破坏性变更。`serverInfo.version`、`--version` 与 `BUILD-INFO.json` 保持一致；客户端在版本变化后应重新读取 `tools/list`。

## 8. 退出码与信号

| 退出码 | 含义 |
| --- | --- |
| `0` | 正常结束：stdio stdin EOF、`SIGINT`/`SIGTERM` 优雅关闭、`--help`、`--version` |
| `1` | 运行期致命错误：如监听失败、端口占用、stdout 写失败、内部初始化失败 |
| `2` | 配置/用法错误：缺失必填项、非法枚举或值、未知参数、无关显式参数、PAT/CA/下载目录/TLS 配置不合法 |

配置错误说明写 stderr，只包含配置项名称，不回显 PAT、路径或参数值。Windows 下 `Ctrl+C` 触发中断；POSIX 下 `SIGINT`/`SIGTERM` 尽力优雅关闭后以 `0` 退出。

## 9. 日志与最小披露

- stdio 的 stdout 只写协议消息；日志只写 stderr。HTTP 模式日志同样写 stderr，每个请求在响应头返回 `X-Request-Id`。
- 允许记录的字段：时间、级别、事件名、transport、工具名、`request_id`、错误码、HTTP 状态/耗时、字节数、`file_id`、`project_id`、`connector_id`。
- **不会**写入日志或错误文本：PAT、`Authorization` 头、ticket、密码、连接器凭据、下载原文或片段、请求/响应体、查询词 `q`、`purpose`、`tags`、文件路径、`Content-Disposition`、`connector_url`、中心/连接器原始错误体或堆栈。
- 成功结果按契约只包含必要的溯源字段（如 `connector_id`、`path`、`content_hash`、`saved_path`、`bytes`、`access_status` 等），不返回原文、响应体或请求体。
- ticket 只在内存与发往连接器的 `Authorization` 头中出现；PAT 只发往中心，绝不发往连接器。下载原文只出现在临时文件与校验通过后的最终文件中。
- 工具失败文本只含 `code`、安全 `message`（≤512 字符）与 `request_id`；使用 `request_id` 关联中心日志/审计与下载请求。MCP 不新增审计动作，审计仍由中心与连接器按 [docs/current.md](../../docs/current.md) 与 [spec/audit-actions.md](../../spec/audit-actions.md) 记录。

## 10. 排查

| 现象 | 可能原因 | 处理 |
| --- | --- | --- |
| 启动即退出 `2`，stderr 提示缺少选项 | 缺 `--center-url`、`--download-dir` 或 stdio 缺 PAT；或传了与当前传输无关的参数 | 对照 `--help` 与第 3 节；`--help`/`--version` 不需要配置 |
| 启动退出 `2`，提示 download directory | 目录不存在且无法创建、是文件/符号链接指向非目录、为 `/`、非当前用户所有，或权限不是 `0700` | 使用专用目录；`chmod 700 <dir>`；确认属主为运行用户；不要指向通用目录或根目录 |
| 启动退出 `2`，提示 CA file | CA 路径不可读或不是有效 PEM | 重新取得部署 CA；确认文件是 PEM 证书，不是私钥 |
| 启动退出 `2`，提示 non-loopback listen | 非回环监听缺少 `--tls-cert`/`--tls-key`，或两者不匹配 | 同时提供匹配的 PEM 证书与私钥，或改为只监听回环并由反向代理终止 TLS |
| 客户端收不到响应或解析失败 | 有额外文本写到 stdout（包装脚本/日志重定向错误） | 确保 stdout 只输出 MCP 协议消息；日志保留在 stderr；用 `--help` 检查启动参数 |
| stdio 首个请求返回 `-32600` | 在 `initialize` 前发送了非 `ping` 请求，或重复 `initialize` | 先发送 `initialize`，再发 `notifications/initialized` 与 `tools/list`/`tools/call` |
| HTTP `401 auth.login_required` / `auth.token_invalid` | 缺少 `Authorization: Bearer <PAT>`、PAT 无效/已撤销/用户停用 | 检查请求头与 PAT；`401` 响应带 `WWW-Authenticate`；HTTP 模式忽略启动期 PAT 环境变量 |
| HTTP `403 mcp.origin_forbidden` | 请求带 `Origin` 但不在 `--allowed-origin` 列表，或为空列表 | 浏览器/带 Origin 的客户端不在支持范围；仅当确有需要时用 `--allowed-origin` 显式列出来源 |
| HTTP `400` + JSON-RPC `-32602`，`data.supported` | 非 `initialize` 请求缺少/使用了不支持的 `MCP-Protocol-Version` | 使用 `2025-11-25` 或 `2025-06-18`；`2026-07-28` 不受支持 |
| HTTP `405` / `406` / `415` / `413` | 错误方法（含 `GET`/`DELETE`/`OPTIONS`）、`Accept` 不接受 JSON、`Content-Type`/`Content-Encoding` 不支持、请求体超过 1 MiB | 只使用 `POST /mcp`；`Accept` 包含 `application/json`；`Content-Type: application/json`；控制消息大小 |
| HTTP `503 service.unavailable` | 中心不可达，或 `/auth/me` 响应不是合法 problem/缺少合法 `user_id` | 检查 MCP 到中心的网络、`--center-url`、`--ca-file` 与中心健康；HTTP 入口每个请求都依赖中心鉴权 |
| 工具错误 `mcp.center_unreachable` | DNS/TCP/TLS 校验失败或中心超时；设置了错误的 `--ca-file`；需要代理但未做透明转发 | 检查中心地址、CA 信任与网络；MCP 不读取代理环境变量、不关闭 TLS 校验、不跟随重定向 |
| 工具错误 `mcp.connector_unreachable` | MCP 主机无法到达 ticket 返回的 `connector_url`，或连接器证书不受信任 | 确认连接器 `public_fetch_url` 对 MCP 主机可达、证书 SAN 覆盖该地址、防火墙放行；中心与连接器共用 `--ca-file` 信任锚 |
| 工具错误 `connector.offline` | 连接器超过心跳窗口离线 | 启动/恢复连接器并等待中心显示在线；MCP 无法绕过 |
| 工具错误 `ticket.expired` / `ticket.used` | ticket 过期、已被核销或重复使用 | 重新调用 `feedstock_download_file` 获取新 ticket；ticket 一次性且只在内存中 |
| 工具错误 `mcp.download_hash_mismatch` | 实际字节或 `X-Feedstock-Content-Hash` 与 `ticket.file_hash` 不一致 | 不要使用失败文件（不会落盘）；检查文件是否在下载期间被替换、连接器是否完整；重试一次仍失败时联系数据所有者/部署方 |
| 工具错误 `mcp.download_path_invalid` | `Content-Disposition` 文件名不安全或目标路径校验失败 | 联系数据所有者修正文件名；不要尝试绕过下载安全规则 |
| 工具错误 `mcp.download_too_large` | 文件超过 `--max-download-bytes`（默认 1 GiB） | 确认文件大小；确有需要时提高该参数并重启进程 |
| 工具错误 `mcp.download_incomplete` | 响应体读取失败、超时或字节数少于 `Content-Length` | 检查 MCP 到连接器的网络稳定性后重试；不完整内容不会覆盖目标文件 |
| 工具错误 `mcp.download_write_failed` | 下载目录不可写、磁盘满、临时文件/重命名失败，或目标不是普通文件 | 检查下载目录权限/属主/剩余空间；删除或移走同名目录/符号链接后重试 |
| 工具错误 `resource.not_found` | 项目或文件对当前用户不可见，或 `file_id` 不在该项目可见文件列表中 | 确认 `project_id` 与 `file_id` 来自同一项目的检索/详情结果；不可见性由中心裁决，不泄露存在性 |
| 工具错误 `access.denied` / `validation.failed` / `grant.*` | 无有效 `fetch_raw` 授权、申请对象为自有资源、参数或状态不满足中心规则 | 按 [docs/current.md](../../docs/current.md) 检查授权与申请状态；MCP 原样透传中心错误码与 `request_id` |
| 工具错误 `auth.password_change_required` | 当前用户首次登录或密码被重置后尚未改密 | 先在中心完成改密；HTTP 模式下该类用户仍可列工具，但工具调用会被中心拒绝 |
| `feedstock_request_access` 返回 `pending` 后仍不能下载 | 申请需资源所有者审批，`pending` 不产生访问权 | 等待所有者在中心审批；不要重复提交；审批/拒绝/撤销不在 MCP 内 |
| 下载成功但调用方找不到文件 | HTTP 共享模式下文件在 MCP 主机的 `--download-dir`，不在远程调用方本机 | 查看结果中的 `saved_path` 并在 MCP 主机访问；或改用本地 stdio 模式；远程交付不在支持范围 |
| 下载目录里出现 `.feedstock-tmp-*` | 进程被强制终止 | 确认没有正在运行的 `feedstock-mcp` 后手工删除；MCP 不在启动时自动清理 |
| `--version` 与包信息不一致 | 二进制被替换或解压混入其他版本 | 用 `BUILD-INFO.json` 核对文件 SHA-256，重新解压完整发布包 |

## 11. 已知限制

- **不提供治理/管理能力**：不接入数据、不提交快照、不修改描述符/discoverability、不管理用户/用户组/连接器；不提供审批、拒绝、撤销、`manage_grants` 或代他人申请。数据治理通过连接器 `ingest` 与数据治理规范/SKILL 完成，见 [docs/current.md](../../docs/current.md) 与 [docs/connector.md](../../docs/connector.md)。
- **不代理原文**：MCP 不通过中心转发下载，结果不返回原文；文件必须由调用方（MCP 宿主）落盘并校验 hash。
- **共享 HTTP 下载目录**：无多租户隔离、无远程文件交付；同名文件按原子替换处理。远程/多用户场景请评估主机权限或改用 stdio（见第 6 节）。
- **非回环必须 TLS**：没有跳过证书/主机名校验的开关；没有自动证书签发、自动 CA 下载/安装或系统信任修改。
- **协议与版本边界**：仅 `2025-11-25` 与 `2025-06-18`；不支持 `2026-07-28` 无握手修订、SSE、会话、服务端通知/请求、取消、进度、`tasks`、`resources`/`prompts`。工具集合随二进制版本固定，无分页与 `listChanged`。
- **传输边界**：仅 `POST /mcp`，无 CORS、无 `GET` 流；HTTP 每个请求都依赖中心 `/auth/me`，中心不可用时入口不可用；不读取代理环境变量、不跟随重定向。
- **下载边界**：只下载单个完整文件；不支持项目 ZIP、HTTP Range、断点续传或并发去重；默认单文件上限 1 GiB；固定超时（中心 API 单次 15 秒、连接器响应头 30 秒、单次下载 30 分钟等）；无取消/进度语义。
- **Windows 运行边界**：发布包含 `windows/amd64` 二进制并完成结构、PE 架构与哈希校验；实际 Windows 运行、证书信任与 ACL 行为需在 Windows 环境验证。Windows 上跳过 POSIX 目录模式/属主检查，下载目录访问控制依赖用户目录 ACL；本包不提供 Windows 服务注册。
- **服务化**：不提供 systemd/Windows Service 安装；仅前台进程，托管、日志轮转与自动重启由部署方负责。
- **证书生命周期**：不提供 CRL/OCSP、自动续期或在线轮换；更换 CA/证书后需重新分发信任并重启进程。
- **非目标**：检索 CLI、检索/治理之外的 MCP 工具、项目 ZIP、字段级脱敏、L3/L4、断点续传与取数回执均不在本表面。

## 12. 相关文档

- [MCP 表面契约](../../spec/mcp/README.md) · [工具列表](../../spec/mcp/tools.json) · [错误码](../../spec/mcp/errors.json) · [示例](../../spec/mcp/examples/)
- [MCP 接入指南](../../docs/mcp.md)：本地 agent 配置、HTTP 部署、四工具示例、权限与下载语义、已知限制
- [业务规则](../../docs/current.md) · [部署手册](../../docs/deployment.md) · [连接器说明](../../docs/connector.md) · [Web 管理台](../../docs/web.md)
- [架构决策 ADR-0010](../../docs/adr/0010-mcp-surface.md) · [认证契约](../../spec/auth.md)
- 构建与打包脚本：`scripts/package-mcp.sh`（产物位于 `tmp/mcp-package/`，不入库）

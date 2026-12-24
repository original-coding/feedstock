# 实施规划：连接器 MCP 独立 HTTP 回环端口与 CA 系统信任/CLI 手动信任

> 本文为 `.scratch/mcp-http-ca-trust` 的实施规划，目标读者是实现该功能的 coding agent；记录已通过 grilling 与用户确认的设计结论、接口/行为约束、任务拆分与验收标准。
>
> 当前状态：已实施于 `main`。任务 01–03 按第 4 节完成；代码评审修复见 04；验收结果、门禁与人工项见 [docs/acceptance-record.md](../../docs/acceptance-record.md)。
>
> 基线：`main@bd5140a`（连接器内嵌本地 MCP 于 HTTPS 端口、`mcp config --client`、CLI `download`、容器 ingest `.ingest-tmp` 等已在此提交）。此前 CA Web 页面/安装器信任改动已全部撤销，不在本方案范围内。

## 1. 背景与目标

当前连接器把本地 MCP `POST /mcp` 挂在既有 HTTPS 端口（与 `/v1/projects/ingest`、`/v1/files/content` 同端口），agent 的 MCP 客户端需要信任部署 CA 并走 HTTPS。同时 CA 根证书系统信任仅靠 `setup --install-system-ca` 可选执行（默认否、Linux 仅 root、容器内不可用），缺少手动 CLI 下载/信任入口。

本方案目标：

1. MCP 独立到另一个 HTTP 明文端口，只监听回环；其他连接器接口继续 HTTPS，由 CLI 程序作为客户端访问。
2. 连接器/中心安装与 setup 默认处理部署 CA 根证书的系统信任：检查是否已信任，未信任时让用户确认并请求权限安装；提供 CLI 手动下载 CA 并安装本地信任的命令。

## 2. 已确认设计

### 2.1 MCP 独立 HTTP 端口

- 同一个连接器进程内启动第二个 HTTP 监听：`127.0.0.1:<mcp_listen_port>`，**仅明文 HTTP、仅回环 IPv4**；不绑定 `0.0.0.0`、不随 `listen_host` 改变、无 TLS/CA、不新增进程或容器端口映射（容器 host 网络）。
- 该 HTTP 端口**只提供 `POST /mcp`**；其余路径/方法按 MCP 端点契约处理（非 `/mcp` → 404；非 POST → 405 + `Allow: POST`）；不提供 `/v1/*`、`/health`、CORS。
- 现有 HTTPS 端口（`listen_host:listen_port`）继续提供 `/v1/projects/ingest`、`/v1/files/content`（及浏览器 Web 直连下载、CORS、`public_fetch_url` 等既有行为）；**HTTPS 端口上的 `/mcp` 移除**（`404 resource.not_found`）。
- 其余 MCP 契约不变：Streamable HTTP、无状态、无 SSE、协议版本 `2025-11-25`/`2025-06-18`、三工具、错误码、`request_id` 规则、`serverInfo.name=feedstock_mcp`、版本连接器版本。
- 认证与安全（HTTP 明文下）：
  - 所有 `/mcp` 请求（含 `initialize`/`tools/list`/`notifications/*`/`ping`）继续要求 `Authorization: Bearer <connector PAT>`；PAT 来自 `<data>/secrets/pat.txt`（规则不变：跟随符号链接、可读普通文件、单令牌 ≤4096 字节；缺失 503、不匹配 401 等）。
  - 直接对端必须为回环地址；拒绝任何带 `Origin` 的请求（403 `access.denied`）；无 CORS；不信任 `X-Forwarded-*`。
  - **Host 白名单**：只接受 `127.0.0.1:<mcp_port>`、`localhost:<mcp_port>`、`[::1]:<mcp_port>`（大小写不敏感、端口必须为当前 MCP 端口）；缺失/其他 Host/非法值返回 `403 access.denied`。仅监听 IPv4 回环，`[::1]` 列入白名单为客户端兼容预留（实际连接仍走 `127.0.0.1`）。
  - 其余请求处理顺序与错误映射沿用 `spec/mcp/` 现有契约（路径→对端回环→Host→方法→Origin→媒体类型/Accept/Encoding→大小→Authorization 格式→PAT 文件→PAT 比对→请求体/JSON-RPC→版本→分发；具体顺序在实现时与现有测试对齐并写入 spec/mcp）。
- 配置与端口：
  - `connector.json` 新增可选字段 `mcp_listen_port`（整数 1..65535）；未配置时默认 `listen_port + 1`（Linux 默认 9044→9045；Windows 默认 9045→9046）；不得与 `listen_port` 相同。
  - 覆盖方式：`setup --mcp-port <port>`、Linux 安装器 `--mcp-port <port>`、Windows 安装器 `-McpPort <port>`、环境变量 `CONNECTOR_MCP_PORT`、`install.env` 的 `MCP_PORT`；`setup --reconfigure` 可修改。
  - setup/安装器交互式询问 MCP 端口（默认 `连接器端口 + 1`），校验 1..65535、与连接器端口不同、本机端口可用；冲突时交互允许重新输入，非交互报错退出。非交互用 `--mcp-port`/`-McpPort`/env 或默认推导。
  - 运行时若 MCP 端口不可绑定/被占用：**启动失败并报明确错误**，不自动换端口、不降级、不静默只开 HTTPS；日志/错误不含秘密。
  - 多实例各自独立端口；默认 `+1` 冲突由预检/启动报错，不自动偏移。升级未传 `--mcp-port` 时沿用已保存的 MCP 端口（无则按 `listen_port + 1` 推导）；升级不强制重新 setup。
  - `status --json` 保持现有 8 字段不变；`info` 人读输出和 `mcp config` 显示 MCP 地址；`info --json` 在既有字段后新增 `mcp_url`（`http://127.0.0.1:<mcp_port>/mcp`；配置缺失/不可推导时为 `null`），`status --json` 不新增字段；`mcp config` 离线可用，旧配置无 `mcp_listen_port` 时按 `listen_port + 1` 推导。
- `mcp config` 输出：
  - `--client` 输出可直接粘贴的完整 JSON：`{"mcpServers":{"feedstock_mcp":{"url":"http://127.0.0.1:<mcp_port>/mcp","headers":{"Authorization":"Bearer <PAT>"}}}}`；无 `type`、无 CA 字段。
  - `--json` 保留现有 9 字段及顺序：`transport,url,headers,ca_file,ca_fingerprint,data_dir,download_command,mcpServers,instructions`；其中 `url` 与 `mcpServers.feedstock_mcp.url` 改为 HTTP MCP 地址；`ca_file`/`ca_fingerprint` 继续保留（供 CLI HTTPS 调用/手动信任；不用于 MCP）；`transport` 保持 `streamable-http`。
  - 删除原“`listen_host` 不覆盖 loopback 则本地 MCP 不可用”的警告与 instructions（MCP 已独立绑定 `127.0.0.1`）；保留 PAT 敏感提示、`--home`、离线、PAT 缺失退出 2、`--client` 与 `--json` 互斥等现有行为。
  - `initialize.instructions` 与 `mcp config` 说明更新：MCP 为本地 HTTP 回环（无需 CA）；下载用 `feedstock-connector download`；如需浏览器/HTTPS 客户端信任部署 CA，可用 `feedstock-connector ca trust`。
- 旧 HTTPS `/mcp`、旧客户端 URL 不做兼容；文档/测试/验收全部切换；不保留双端点。
- 非 MCP 接口与架构：`/v1/*`、浏览器 Web 直连下载、CORS、`public_fetch_url` 保持现状；CLI 继续作为非 MCP HTTPS 接口的客户端（`ingest`/`download`/控制命令），不新增通用 HTTP 代理/隧道；agent 的 MCP 直连仅走 HTTP 回环端口。

### 2.2 CA 根证书系统信任与 CLI 手动信任

- CA 来源：部署 CA（中心管理；`GET /api/v1/ca` 公开返回 PEM + `X-Feedstock-CA-SHA256`，现有协议不变，不加下载头/不做 Web 页面）。连接器本地 `<data>/secrets/ca.crt` 为实例 CA 文件（默认安装形态）；`--ca-source system` 等系统信任模式可能无本地文件。
- **默认系统信任**范围：中心 Linux 安装器、连接器 Linux 容器/独立包安装器、Windows 安装器、以及直接 `feedstock-connector setup`。
  - 安装器调用 setup 时传 `--no-install-system-ca`，由安装器统一做宿主检查/确认/安装，避免双提示；直接 setup 保留自身检查/确认/安装逻辑。setup 新增 `--no-install-system-ca`（保留 `--install-system-ca`）。
  - 信任检查：
    - Linux：用 `openssl` 校验 CA 首张证书对系统 CA bundle（Debian/Ubuntu `/etc/ssl/certs/ca-certificates.crt`、RHEL/Fedora `/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem` 或 `/etc/pki/tls/certs/ca-bundle.crt`、SUSE `/etc/ssl/ca-bundle.pem`、Alpine `/etc/ssl/cert.pem`、Arch `/etc/ca-certificates/extracted/tls-ca-bundle.pem` 等）；`openssl` 不可用时回退检查已安装锚文件（`feedstock-connector-ca.crt`）内容一致；无法确认视为未信任。
    - Windows：计算 CA 证书 SHA-1 指纹，检查 `Cert:\CurrentUser\Root` 与 `Cert:\LocalMachine\Root`；任一包含即已信任。
  - 交互行为：先检查；已信任→提示“已信任/无需安装”且不提示；未信任→中文提示并请求确认“是否安装证书到系统受信任根”，**默认是**；确认后请求权限并安装（Linux root 或 `sudo` 交互输入密码；Windows 当前用户 `certutil -user -addstore Root`，若安装器已提升管理员则本机 `certutil -addstore Root`；不主动弹 UAC、不要求管理员才能完成当前用户信任）；安装后复检；无论用户拒绝、无权限还是安装失败，都如实输出“未安装”与手动命令，并**继续完成连接器安装**。
  - 非交互默认：未信任时尝试安装（Linux 仅 root 或 `sudo -n`，不得交互等待密码；Windows 当前用户或管理员本机）；失败/无权限→警告+手动命令并继续；支持显式 `--trust-system-ca`/`--no-trust-system-ca`（Windows `-TrustSystemCa`/`-NoTrustSystemCa`；中心安装器沿用 `--trust-system-ca`/`--no-trust-system-ca`）；自动化测试/脚本可显式 `--no-trust-system-ca` 跳过。setup `--install-system-ca` 显式请求、`--no-install-system-ca` 显式跳过。
  - Linux 发行版支持：Debian/Ubuntu、RHEL/Fedora、SUSE、Arch、Alpine（与中心安装器一致），写入约定锚文件并执行对应更新命令；不修改浏览器独立 NSS 信任库（文档说明浏览器可能需重启或单独信任）。
  - Windows 默认普通用户安装只进 CurrentUser Root（不弹 UAC）；仅当安装器已以管理员运行时进 LocalMachine Root；文档说明管理员可提升运行安装器以全机信任。
  - 升级/同目录重装即使不运行 setup，只要 `secrets/ca.crt` 存在也执行检查/确认/安装；已信任则安静通过；`--reconfigure` 时同样由安装器处理。
  - CA 文件缺失（如 `--ca-source system`）：跳过自动检查并明确提示“系统信任模式/无本地 CA 文件，跳过自动安装”；不得误报已信任/已安装。
- **CLI 手动命令**（`feedstock-connector`，Linux/容器/独立包/Windows 均可用；要求已有配置好的实例，支持 `--home`；不要求连接器运行；不恢复 Web `/system/ca` 页面）：
  - `feedstock-connector ca download [--out <文件>] [--force] [--json]`
    - 来源：优先当前实例 `<data>/secrets/ca.crt`；若缺失，从实例配置的中心 `GET /api/v1/ca` 获取（用实例 CA 或系统信任校验 TLS）；两者都不可用退出（2/1）并提示。`ca trust` 从中心获取时把 CA 持久化到 `<data>/deployment-ca.crt`（稳定路径，不覆盖 `secrets/ca.crt`），失败/拒绝/非 TTY 的 `manual_command` 与 `--json` 的 `ca_file` 均指向该路径，进程退出后仍可用。
    - 默认写当前目录 `feedstock-deployment-ca.crt`（`--out` 不强制；`--out` 为精确路径、父目录自动创建）；已存在默认失败，`--force` 覆盖（不写穿符号链接）。
    - 只写本地文件，不修改系统信任、不修改实例 `secrets/ca.crt`。
    - 输出/`--json`：`ca_file`（绝对路径）、`sha256`（证书 SHA-256 指纹）、`source`（`instance`/`center`）、`bytes`；人读含指纹与后续 `ca trust` 提示；不打印秘密。
    - 本地 CA 存在时离线可用；不要求中心可达。
  - `feedstock-connector ca trust [--yes] [--json]`
    - 取 CA 同 `ca download`（本地优先，缺失从中心获取）；先检查系统是否已信任；已信任→成功输出 `already_trusted`，不提示不修改。
    - 未信任：交互提示确认（默认是）；`--yes` 跳过确认；若标准输入非 TTY 且未传 `--yes`，不等待输入，退出 2 并提示加 `--yes`；`--yes` 下 Linux 非 root 先尝试 `sudo -n` 免密，失败输出手动命令并以 1 退出；交互 TTY 下允许 `sudo` 提示密码；Windows 当前用户（管理员时本机 store）；安装后复检。
    - `--json` 字段：`ca_file`、`ca_fingerprint`、`platform`、`trusted`、`action`（`already_trusted`/`installed`/`failed`）、`store`、`manual_command`（失败/未安装时）、`message`。
    - 退出码：0 = 已信任或安装成功；1 = 安装/复检失败；2 = 用法/实例未配置/CA 不可用/非 TTY 未加 `--yes`。
  - 不提供 `ca status`；`ca download`/`ca trust` 纳入 `--help`、全局 `--json` 转发与帮助文档。
- MCP 与 CA 关系：MCP 走 HTTP 回环后不再需要 TLS/CA；`mcp config --client` 无 CA；`--json` 保留 CA 字段用于 CLI/HTTPS/手动信任；CLI `download`/`ingest` 继续使用实例 CA 校验 HTTPS（不依赖系统信任）；系统 CA 信任服务中心 Web/浏览器/其他 HTTPS 客户端及手动 `ca trust`。

### 2.3 升级与兼容

- 预发布阶段不做旧端点/旧配置兼容：HTTPS `/mcp` 直接移除；旧客户端 URL 不再可用；不保留双端点。
- 已有安装升级不强制重新 setup：默认 MCP 端口按 `listen_port + 1` 推导并生效；安装器/`install.env` 记录 `MCP_PORT`；自定义 MCP 端口通过升级 `--mcp-port`/`--reconfigure` 或修改配置后重启；升级保留已有 MCP 端口。
- 安装器选项：Linux 容器/独立包 `--mcp-port`、`--trust-system-ca`/`--no-trust-system-ca`；Windows `-McpPort`、`-TrustSystemCa`/`-NoTrustSystemCa`；环境变量 `CONNECTOR_MCP_PORT`（及信任相关如适用）；`install.env` 记录 `MCP_PORT`、信任状态（如需）。

## 3. 非目标 / 不包含

- 不新增通用 CLI HTTP 代理/隧道；不改变 `/v1/*`、浏览器 Web 直连下载/CORS/`public_fetch_url`。
- 不恢复 Web `/system/ca` 页面；不修改 `GET /api/v1/ca` 现有协议（不加 `Content-Disposition`）。
- 不做 MCP 旧 HTTPS 端点/旧客户端兼容；不支持远程 MCP/远端文件系统/远端下载交付（设计不包含，不列为待办）。
- 不自动弹 UAC/不强求管理员权限完成当前用户信任；不修改浏览器独立 NSS 信任库。
- 不做 CA 上传/轮换/私钥管理界面或 API（CA 由部署配置管理）；不改变证书签发/部署 CA 逻辑。
- 不改变三工具/检索/申请/下载/ingest 的业务规则与审计；不改变 `status --json` 8 字段。

## 4. 任务拆分

- **01 MCP 独立 HTTP 端口（产品/契约/测试/文档）**：运行时双监听、Host/PAT/Origin、移除 HTTPS `/mcp`、`mcp_listen_port` 配置与默认推导、setup/CLI/控制入口/安装器/Windows 的 `--mcp-port`、`mcp config` 输出与帮助、端口预检/启动失败、`info` 显示、`spec/mcp`/`docs/mcp`/相关文档、单测/shell/Windows 静态/打包校验。
- **02 CA 系统信任与 CLI 手动信任（产品/安装器/测试/文档）**：Linux CA helper、setup 信任检查/确认/sudo/非交互、`--no-install-system-ca`、中心安装器默认信任 + 已信任检查、连接器容器/独立包/Windows 安装器信任检查/确认/安装及参数、`ca download`/`ca trust`（Linux 控制入口/全局 CLI/Windows）、打包 helper、`docs/connector-setup`/`connector-container`/`connector`/`windows-connector-acceptance`/`deployment`、单测/shell/Windows 静态/打包校验。
- **03 实栈 E2E 与验收记录**：`tests/deploy/**`、`scripts/e2e-installers.sh`、`e2e-offline-packages.sh`、e2e 断言（MCP HTTP 端口/Host/Origin/旧 HTTPS 404、CA 信任默认/非交互/跳过/手动 CLI、`ca download`/`ca trust`、升级保留端口/信任、包内容/无秘密）、`docs/acceptance-record.md`、全量门禁（npm、shell、package、e2e-installers、e2e-offline、e2e.sh --with-gates、check-docs）与文档一致性。
- **04 代码评审修复**：按 Standards/Spec 两轴评审后单 implementer 修复。

## 5. 验收清单

1. MCP：`http://127.0.0.1:<mcp_port>/mcp` 可完成 initialize/tools/list/三工具（真实中心）；仅回环、Host 白名单、PAT、拒绝 Origin、非 POST 405、其他路径 404；HTTPS 端口 `/mcp` 404；MCP 端口不提供 `/v1/*`/`/health`；`mcp config --client`/`--json`/`info`（`--json` 含 `mcp_url`）/`status --json`（仍 8 字段）符合；默认端口与自定义/冲突/启动失败行为；旧配置升级默认推导；多实例端口隔离；客户端无需 CA 即可接入。
2. CA 信任：中心/连接器安装器与直接 setup 检查已信任→不提示；未信任交互确认默认是；Linux root/sudo、Windows CurrentUser/管理员本机；拒绝/失败警告+手动命令并继续；非交互默认尝试（root/`sudo -n`/当前用户），`--no-trust-system-ca` 跳过；`--trust-system-ca` 显式；容器由宿主安装器处理、setup 不重复提示；升级/无 setup 仍检查；系统信任模式/无 CA 文件跳过提示。
3. CLI `ca`：`ca download` 默认/`--out`/`--force`/`--json`、本地优先/缺失从中心、只落文件；`ca trust` 已信任/确认/`--yes`/非 TTY/失败/手动命令/退出码/`--json`；要求实例、`--home`、不要求连接器运行；Linux/容器/独立包/Windows 均覆盖（Windows 原生仍人工/静态）。
4. 非 MCP 接口不回归：`/v1/projects/ingest`、`/v1/files/content`、浏览器 Web 下载、CLI ingest/download、MCP 三工具、升级/卸载、SKILL 包不受影响。
5. 测试/文档/验收记录/包摘要同步；全量 `e2e.sh --with-gates` 与分项门禁全绿；无秘密/私钥/旧端点残留；不把远端 MCP 等列为待办。

# 实施规划：连接器内嵌本地 MCP + 宿主机 CLI 下载

> 本文为 `.scratch/connector-embedded-mcp` 的实施规划，目标读者是实现该功能的 coding agent；自包含设计约束、接口、任务拆分和验收标准。
>
> 当前状态：已实施于集成分支 `integration/connector-embedded-mcp`。任务 01–05 按第 4 节完成；代码评审修复另拆为 06（见 `issues/`）。自动化验收结果、门禁与未完成项见 [docs/acceptance-record.md](../../docs/acceptance-record.md)。
>
> 前置：连接器全局 CLI、实例控制入口、Linux 容器/独立包与 Windows 安装包、SKILL 独立交付已实现于 `main@e145784`。

## 1. 目标

把 MCP 从独立的 agent 侧进程收敛为**连接器 HTTPS 服务内建的本地 MCP 表面**，并统一检索与下载入口：

1. 连接器现有 HTTPS 服务直接提供 Streamable HTTP MCP 端点 `POST /mcp`；不另起进程、不新增端口、不提供 stdio。
2. MCP 只接受**同一主机上的本地连接**（loopback 对端），服务连接器当前单用户，使用连接器中保存的数据源账户 PAT 访问中心。
3. MCP 只提供检索、项目详情、访问申请三个工具；删除下载工具。下载统一由宿主机上的全局 CLI `feedstock-connector download` 执行，把指定文件下载到 agent 指定的**宿主目标文件路径**。
4. 全局 CLI 提供 `feedstock-connector mcp config [--client | --json]`：`--client` 输出可直接粘贴到本机 MCP 客户端的完整 JSON（顶层 `mcpServers`，`feedstock_mcp` 仅 `url`/`headers`，无 `type`）；`--json` 输出本地 MCP 的完整诊断描述（URL、Authorization、CA、数据目录视图、下载命令指引），供本地 agent 客户端配置与自动化。
5. 现有独立 `feedstock-mcp` 进程、发布包、stdio/共享 HTTP 部署、Go 实现与相关测试/文档退役删除；MCP 协议与契约迁移到连接器实现和 `spec/mcp/`。
6. Linux 容器形态的数据接入改为：宿主机 CLI 把源文件复制到连接器数据目录下的任务临时目录并改写请求 `local_disk_path`，再经既有“一次性容器 → 常驻 serve 本地 API”路径提交；不再把宿主文件只读挂载进容器，也不再使用 `--direct` 与跨进程项目锁。

## 2. 非目标与边界

- 不提供远程 MCP 接入、远端文件系统描述、远端文件下载交付；MCP 仅用于连接器主机本地的 agent/CLI。本设计不包含这些能力，也不将其列为待办。
- 不提供 stdio MCP；不提供数据治理/ingest MCP、审批/授权管理 MCP；不提供检索 CLI。
- 不改变中心 API、权限、审批、审计、ticket、检索/取数业务规则；审计仍在中心/连接器按现有规则记录。
- 不改变现有 `/v1/projects/ingest`、`/v1/files/content` 的对外语义与认证方式（ingest 仍为 loopback + PAT + connector credential；fetch 仍为一次性 ticket）。
- 不把连接器改造成多用户服务；连接器按单用户/专用主机使用。
- 不保留独立 MCP 的兼容层、`feedstock_download_file` 工具或 `--direct` 选项（发布前不做兼容策略）。

## 3. 已确认的设计

### 3.1 连接器内建 MCP 端点

- **位置**：连接器现有 HTTPS 服务（`src/connector/src/http.ts` 的请求处理）新增 `POST /mcp`；复用同一 TLS 证书、端口与 CA；不新增监听端口/进程。
- **形态**：Streamable HTTP MCP，协议语义沿用现有 `spec/mcp/` 的 HTTP 形态（无状态、无会话、无 SSE、仅 `POST /mcp`），支持协议版本 `2025-11-25`（默认）与 `2025-06-18`；不支持 `2026-07-28`。
- **仅本地**：仅当 TCP 对端为 loopback（`127.0.0.1`/`::1`，含 IPv4-mapped IPv6）时接受；非 loopback 对端返回 `403 access.denied` problem+json；任何带 `Origin` 头的请求返回 `403 access.denied`（不实现 CORS/预检）；`GET`/`DELETE`/`OPTIONS` 等非 POST 方法返回 `405` + `Allow: POST`。容器形态依赖 host 网络：宿主 agent 访问 `127.0.0.1:<CONNECTOR_PORT>`；其他网络命名空间/其他主机/其他容器不支持。
- **认证**：所有 `/mcp` 请求（含 `initialize`、`tools/list`）必须带 `Authorization: Bearer <PAT>`；PAT 必须是连接器 `<data>/secrets/pat.txt` 中保存的数据源账户 PAT（常量时间比较）。缺失头 → `401 auth.login_required`；不匹配 → `401 auth.token_invalid`；均带 `WWW-Authenticate: Bearer`。PAT 文件缺失/不可读/为空 → `503 service.unavailable`（明确提示先完成 setup/写入 PAT），不提供未认证的 `initialize`/`tools/list` 例外。端点本身不调用中心 `/auth/me`；工具调用中心时由中心校验 PAT/权限/状态。
- **配置前提**：连接器监听地址需覆盖 loopback（默认 `0.0.0.0`/Windows 默认配置即可）；若 `listen_host` 仅绑定非 loopback 地址，本地 MCP 不可用，CLI 帮助与 `mcp config` 需给出提示（`mcp config` 在 stderr 输出中文提示并在 `instructions` 标明，JSON 字段不变）。
- **协议与工具**：
  - `initialize`：`serverInfo.name` 为 `feedstock_mcp`，`serverInfo.version` 跟随连接器版本（`src/connector/package.json` 的 `version`，当前 `0.1.0`）；`instructions` 说明本地 MCP、PAT 认证、三个工具以及“下载请在本机执行 `feedstock-connector download ...`”。
  - `tools/list`：固定 3 个工具，顺序为 `feedstock_search_projects`、`feedstock_get_project`、`feedstock_request_access`；**不再包含 `feedstock_download_file`**。三个工具的输入/输出 schema、错误映射与溯源字段与旧契约保持一致；`request_id` 采用连接器 HTTP 规则（见第 7 节，不沿用旧独立 MCP 的 UUID v4 规则）。
  - `tools/call`：调用中心 API（`POST /api/v1/search`、`POST /api/v1/projects/detail`、`POST /api/v1/auth/me` + `POST /api/v1/grants/create`），使用连接器 PAT 作为 Bearer；不复制权限/审批/检索逻辑。
  - 错误：工具执行失败 `isError: true`，`content[0].text` 为 `{code, message, request_id}`；沿用中心 problem 码与 `mcp.*` 本地错误码；协议层错误用 JSON-RPC error。请求体上限 1 MiB；`Accept`/`Content-Type`/`MCP-Protocol-Version` 校验沿用旧契约。
  - 日志：MCP 请求进入连接器日志；不记录 PAT、Authorization、查询词 `q`、purpose、tags、请求/响应体、原文或 `connector_url`；可记录 request_id、工具名、错误码、状态/耗时等元数据。
- **`initialize.instructions` 与文档**：必须明确下载不通过 MCP，而是在连接器主机执行 `feedstock-connector download --project-id <uuid> --file-id <uuid> --out <路径>`；搜索/详情/申请通过 MCP。
- **旧 `/v1/*`**：`/v1/projects/ingest`、`/v1/files/content` 行为不变。

### 3.2 全局 CLI 下载 `feedstock-connector download`

命令：

```text
feedstock-connector download --project-id <uuid> --file-id <uuid> --out <目标文件路径> [--force] [--json]
```

- `--project-id`、`--file-id`、`--out` 必填；`--out` 必须是非空文件路径（相对路径按当前工作目录解析，父目录不存在时创建）；`--force` 允许覆盖已有目标；`--json` 输出机器可读结果；支持全局 `--home`/实例选择。
- 成功结果（`--json`）：`file_id`、`project_id`、`path`（最终保存的目标路径）、`bytes`、`sha256`、`content_hash`；不使用 `saved_path` 命名。人读输出中文摘要；不打印 PAT、连接器凭据、ticket、私钥。
- 目标路径规则：目标已存在且不是目录时，未传 `--force` 失败；目标为目录失败；`--force` 也只替换目标文件本身（不写穿符号链接）；写入使用目标目录内临时文件 + SHA-256 校验 + `fsync` + 原子重命名；失败清理临时文件、不留下半成品，不破坏原目标。
- 数据来源/流程：使用当前实例的 `connector.json`、CA 与 `<data>/secrets/pat.txt`（`<data>` 为 `connector.json` 所在目录，与 `/mcp` 读取同一路径与规则）；沿用现有 MCP 下载的中心流程（详情校验文件属于项目 → 向中心申请一次性 ticket → 直连连接器取数 → 校验 SHA-256/响应头），不新增中心 API。
- **必须有运行中的连接器实例**（ticket 在连接器端核销并取数）；未运行/未 setup 返回明确错误与 `feedstock-connector start`/`setup` 下一步。
- **Linux 容器形态**：宿主机 CLI 在 `<data>/.download-tmp/<任务ID>/` 创建任务临时目录；一次性容器把文件取到容器内 `/data/.download-tmp/<任务ID>/...`；宿主机 CLI 再把文件校验/原子复制到 `--out` 目标，清理任务临时目录。不把 agent 指定目录挂载进容器；独立包/Windows 可直接由运行时写入目标路径（宿主机视图）。
- **运行期命令**：连接器运行时新增内部下载命令（如 `dist/cli.js download --config ... --project-id ... --file-id ... --out ... [--force] [--json]`）供实例控制入口调用；全局 CLI 仍只经实例控制入口分发。
- 实例控制入口（Linux `connector.sh`、Windows `connector.cmd/.ps1`）需支持 `download` 与 `mcp` 命令；全局 CLI 帮助/参数校验/`--json` 白名单同步（`download` 与 `mcp config` 允许 `--json`）。
- 不做：远端下载交付/远端文件系统描述（不在设计内）。本期仅同主机文件路径。

### 3.3 全局 CLI 配置输出 `feedstock-connector mcp config`

命令：

```text
feedstock-connector mcp config [--client | --json]
feedstock-connector mcp --help / help mcp
```

- 支持 `--home`/实例选择；`--client` 与 `--json` 时 stdout 只有 JSON；人读输出中文；`--client` 与 `--json` 互斥（同时使用退出 2、stdout 为空）。
- `mcp config` **不要求连接器/中心在线**，从安装目录读取 `install.env`、`connector.json`、PAT 文件与 CA；未安装/未 setup → 退出 2 中文错误与下一步；PAT 文件缺失/不可读/为空 → 退出 2 并提示先完成 setup/写入 PAT（与“PAT 缺失时 MCP 不可用”一致）；PAT 存在但过期/撤销无法离线判断，仍输出配置，工具调用时由中心报错。
- `--client`（客户端配置主流程）：stdout 仅输出**可直接粘贴**到本机 MCP 客户端的完整 JSON：
  - 顶层键仅为 `mcpServers`；服务 key 为 `feedstock_mcp`；服务条目仅含 `url` 与 `headers`（`headers.Authorization`），**默认不输出 `type`**（与常见客户端接受格式一致；客户端要求显式传输类型时按其文档补 `"type": "http"`）。
  - 完整、可解析 JSON 对象，无前后缀/人读文本/诊断字段；PAT 明文按设计输出；`listen_host` 非 loopback 提示只写 stderr，不污染 stdout。
- `--json`（诊断/自动化）：完整字段与顺序 `transport`、`url`、`headers`、`ca_file`、`ca_fingerprint`、`data_dir`、`download_command`、`mcpServers`、`instructions`；不保证整段可直接粘贴为客户端配置。其中：
  - `transport`: `"streamable-http"`
  - `url`: `"https://127.0.0.1:<CONNECTOR_PORT>/mcp"`（端口取实例配置/`install.env`，默认 9044）
  - `headers`: `{"Authorization": "Bearer <PAT>"}`（PAT 明文；仅本地使用）
  - `ca_file`: 部署 CA 文件路径（配置了文件型 CA 且存在时；系统信任模式为 `null`）与 `ca_fingerprint`（可计算时）
  - `data_dir`: 连接器数据目录的宿主视图；容器形态说明容器内为 `/data`
  - `download_command`: 下载命令示例（含 `--project-id`、`--file-id`、`--out` 占位）
  - `mcpServers`: 与 `--client` 同构的 `mcpServers` 结构（`feedstock_mcp` 仅 `url`、`headers`，无 `type`）
  - `instructions`: 简短使用说明（检索/详情/申请走 MCP；下载走宿主机 CLI；仅同主机本地使用）
- 人读输出包含 URL、PAT（明文，明确标注敏感）、CA、数据目录、下载命令、无 `type` 的可粘贴 `mcpServers` 示例与 `mcp config --client` 提示；帮助/文档提示“输出含敏感 PAT，勿写日志或提交仓库”。
- 该输出中的 PAT 是连接器 `data/secrets/pat.txt` 中的同一 PAT（不是单独 MCP PAT）；`/mcp` 端点只接受它。
- Windows 模板/入口同样支持 `mcp config [--client | --json]`（输出使用本机路径/URL；静态检查 + 人工验收）。

### 3.4 容器 `ingest`：任务临时目录 + 路径改写

- 仅 Linux 容器形态改变；独立包/Windows 继续直接读取宿主 `local_disk_path`。
- 流程：
  1. 宿主机 CLI 读取请求 JSON，解析 `files[].local_disk_path`；相对路径按 CLI 当前工作目录解析为宿主绝对路径；`/data` 或 `/data/...` 路径保持原样（已有 data 视图）。
  2. 为本次接入创建任务临时目录 `<data>/.ingest-tmp/<任务ID>/`（容器内 `/data/.ingest-tmp/<任务ID>/`，`0700`；源文件复制为唯一名称，如序号/哈希命名，保留原始 `path` 信息在请求中）；确保容器运行 UID 可读（root 安装时容器 UID 为 `10001`，CLI 负责 chown/权限；非 root 与宿主用户一致）。
  3. 生成请求临时副本，把需要复制的宿主 `local_disk_path` 替换为 `/data/.ingest-tmp/<任务ID>/<临时文件名>`；用户原始请求文件不修改；`schema_version`/`project`/`files[].path`/`content_hash` 等保持不变。
  4. 通过原有一次性容器运行 `ingest --config /data/connector.json --request -`，请求经 stdin 传入；经常驻 serve 本地 API 完成接入（保留 serve 进程内项目锁/409 并发语义/恢复流程）。
  5. 成功、失败、中断均清理任务临时目录；控制入口 `start`/`setup` 时清理陈旧 `.ingest-tmp/` 残留；失败时给出中文错误与下一步；不得因清理影响 `data/` 其他内容。
- 移除容器 ingest 的宿主文件只读挂载、`--direct` 模式、相关路径挂载校验与帮助说明；移除为此新增的跨进程 `storage/locks` 锁改动，恢复 `IngestService` 进程内项目锁与原有存储布局（`storage/locks` 不再写入/使用）。
- 约束：大文件复制会带来额外磁盘/耗时；磁盘不足/复制失败时在启动容器前报错并清理；复制只针对普通可读文件，目录/缺失/不可读/非普通文件报错；符号链接可解析为真实普通文件或拒绝（安全处理，不挂载任意宿主路径）。
- `ingest` 帮助/文档同步说明该行为；`--request -`（stdin）同样支持（先暂存/解析再改写）。
- 独立包/Windows 容器外形态不复制，`local_disk_path` 仍为宿主路径。

### 3.5 旧独立 MCP 退役

- 删除：`src/mcp/**`、`scripts/package-mcp.sh`、`scripts/e2e-mcp.sh`、`tests/mcp/**`、`src/mcp/README.md`、独立 MCP 发布包相关文档/命令、旧 Go 实现与测试。
- 重写：`spec/mcp/`（连接器内嵌本地 MCP 契约；三工具；`/mcp`；PAT 认证；loopback；无 stdio/共享 HTTP；下载走 CLI）；`docs/mcp.md`（面向使用者的本地 MCP 配置 + CLI 下载闭环）；`spec/README.md`、`docs/README.md`、`docs/current.md`、`docs/deployment.md`、`docs/connector*.md`、`docs/windows-connector-acceptance.md`、`docs/data-governance.md`、`docs/design/*`、`README.md`、`AGENTS.md`、`docs/acceptance-record.md` 等中所有 MCP 独立进程/stdio/HTTP 共享/`feedstock_download_file`/`package-mcp`/`e2e-mcp`/`tests/mcp` 描述。
- 新增 ADR（建议 `docs/adr/0013-connector-hosted-local-mcp.md`）：记录连接器内嵌本地 MCP、单用户 PAT、三工具、CLI 下载、容器 ingest 临时目录/移除 direct 的决策；修订/取代 ADR-0010 的相关决策并更新索引/引用。
- `feedstock_mcp` 服务标识/版本跟随连接器（保留 `main@e145784` 的 `feedstock_mcp` 命名）；工具名保持下划线。
- 不保留独立 MCP 的旧文档/脚本/测试/兼容参数。

### 3.6 生命周期与状态

- MCP 随连接器进程启动/停止；无额外进程、端口、配置文件或 systemd/Windows Service。
- `status --json` 的 8 个固定字段保持不变；MCP 配置通过 `mcp config` 获取。
- 多实例：各自连接器端口/配置/PAT/CA；`mcp config --home` 输出对应实例 URL；无额外端口冲突。
- 日志：MCP/下载/接入日志进入连接器日志（容器日志/独立包 logs），遵守现有脱敏规则；临时目录清理规则见 3.2/3.4。
- 升级：随连接器包/镜像升级，无需迁移；卸载无额外 MCP 文件；临时目录位于 data 下，随现有 data 保留/`--purge-data` 语义处理（陈旧残留启动清理）。

## 4. 任务拆分

### T01 连接器内建 MCP 端点与契约

交付：`spec/mcp/**` 契约更新（三工具、`/mcp`、loopback、PAT、instructions、下载指引、示例/机器可读文件）；连接器 HTTP 服务 `/mcp` 路由与 MCP 协议实现（initialize/tools/list/tools/call、三工具调用中心、错误映射、鉴权、local-only、Origin/方法/大小/协议版本、日志脱敏）；连接器 TS 测试（协议/认证/本地限制/三工具/无下载工具/指令）。删除 `feedstock_download_file` 相关契约与示例。

验收：`/mcp` 在同端口工作；非 loopback/Origin/无/错 PAT/PAT 缺失均按规定拒绝；三工具正常调用中心（fake center）；`tools/list` 不含下载；instructions 指引 CLI download；`spec/mcp` 与实现一致；`npm test`/typecheck 通过。

### T02 容器 `ingest` 任务临时目录与移除 direct/跨进程锁

交付：`scripts/connector-control.sh` 容器 ingest 改为复制宿主源文件到 `<data>/.ingest-tmp/<任务ID>/`、改写临时请求、经 serve 本地 API；清理/陈旧清理；帮助/错误；移除宿主挂载与 `--direct`；`src/connector/src/cli.ts` 移除 `--direct`；`storage.ts`/`ingest.ts` 恢复进程内项目锁与存储布局（移除 `locks/` 相关实现/测试 `ingest-lock.test.ts` 等）；更新容器/控制入口/CLI/存储测试；保证独立包/Windows 行为不变。

验收：容器 ingest 实栈/测试覆盖宿主绝对路径、相对路径、stdin、`/data/...`、多文件/重名/大文件/磁盘错误/清理；无宿主文件挂载；并发 409 仍由 serve 进程内锁保证；`data/storage` 无新增 `locks/`；全量相关测试通过。

### T03 全局 CLI `download` 与 `mcp config`

交付：
- 运行时内部 `download`（TS：`src/connector/src/cli.ts` 或独立模块 + `dist/cli.js download`）：中心详情/ticket、直连连接器取数、SHA-256 校验、目标路径/`--force`/原子写/错误与输出；容器临时目录+宿主复制；独立包/Windows 直接落盘。
- 全局 CLI/实例控制入口 `download`：参数解析/帮助/`--home`/`--json`/退出码；Linux `scripts/connector-cli.sh`、`scripts/connector-control.sh`；Windows `connector.ps1`、`connector-cli.ps1` 模板与静态测试；`--json` 白名单支持 `download`/`mcp config`。
- 全局 CLI/实例控制入口 `mcp config`：`--client` 可直接粘贴的完整 JSON（顶层 `mcpServers`、`feedstock_mcp` 仅 `url`/`headers`、无 `type`）、`--json` 完整诊断字段（含 `mcpServers` 且无 `type`）、人读输出、PAT、CA、数据目录、下载命令、`--home`、PAT 缺失错误、`--client`/`--json` 互斥、离线可用；Linux/Windows；Windows 静态检查。
- 测试：CLI 参数/输出/目标文件覆盖/原子性/哈希失败/未运行/容器临时路径/Windows 静态；`test-global-cli.sh`、`test-control-entry.sh`、`test-container-install.sh`、`test-standalone-install.sh`、`test-windows-files.sh` 等更新。

验收：`feedstock-connector download ...` 在独立包/容器实栈取数成功、校验、覆盖规则与清理正确；`feedstock-connector mcp config` 输出符合契约且不泄漏日志；帮助/错误/退出码一致；Windows 静态契约通过。

### T04 旧独立 MCP 退役与文档/ADR/入口收口

交付：删除旧 MCP 代码/脚本/测试/包文档（`src/mcp/**`、`scripts/package-mcp.sh`、`scripts/e2e-mcp.sh`、`tests/mcp/**`、`src/mcp/README.md` 等）；更新 `spec/README.md`、`docs/mcp.md`、`docs/README.md`、`README.md`、`AGENTS.md`、`docs/current.md`、`docs/deployment.md`、`docs/connector*.md`、`docs/windows-connector-acceptance.md`、`docs/data-governance.md`、`docs/design/*`、`docs/adr/`（新 ADR + 修订 ADR-0010 引用）、`tests/connector/README.md` 等；`docs/acceptance-record.md` 由 T05 负责；清理旧 MCP 命令/包/测试/独立进程描述；README/AGENTS 行数预算与 `check-docs` 通过。

验收：仓库无旧 MCP 独立进程/包/测试/命令残留（除 `.scratch` 历史）；文档描述当前连接器内嵌 MCP、三工具、CLI download、mcp config、容器 ingest 临时目录等；`check-docs.sh` 通过；新 ADR 记录决策并正确索引。

### T05 测试/实栈门禁与验收记录

交付：更新 `tests/deploy/**`、`scripts/e2e-installers.sh`、`scripts/e2e-offline-packages.sh` 等；移除旧 `tests/mcp`/`e2e-mcp` 依赖；新增/更新实栈断言：MCP `/mcp` 本地/PAT/三工具/无下载工具/CLI download/容器 ingest 宿主路径复制/清理/`mcp config`/无 secret 日志；`tests/deploy/README.md`；`docs/acceptance-record.md` 按最终门禁结果刷新；运行并记录 `npm test`、`tests/connector/test-*.sh`、`package-connector.sh`、`package-skills.sh`、`e2e-installers.sh`、`e2e-offline-packages.sh`、`e2e.sh --with-gates`、`check-docs.sh` 等。

验收：全部门禁在当前 HEAD 通过；验收记录准确标注本轮的部署/连接器/MCP/CLI/容器 ingest 结果与未完成项（Windows 实机、系统信任 root、L5 等）；不把“远端 MCP/远端文件系统交付”列为未完成（不属于设计）。

## 5. 验收清单

- [ ] `/mcp` 由连接器 HTTPS 服务提供，同端口、仅 loopback、Origin 拒绝；无独立进程/端口/stdio。
- [ ] `/mcp` 所有请求校验连接器 PAT；缺失/错误/未配置 PAT 按契约拒绝；不调用中心做端点认证；工具调用由中心裁决。
- [ ] `initialize`/`tools/list`/`tools/call` 符合三工具契约；无 `feedstock_download_file`；instructions 与 `mcp config` 指引 CLI 下载。
- [ ] `feedstock-connector download --project-id --file-id --out [--force] [--json]` 正确取数/校验/落盘/覆盖/清理；容器走任务临时目录+宿主复制；失败不留下半成品。
- [ ] `feedstock-connector mcp config --client` 输出可直接粘贴的完整 JSON（顶层 `mcpServers`、`feedstock_mcp` 仅 `url`/`headers`、无 `type`），并可用于 `/mcp` initialize/tools/list/tools/call；`--json` 输出 `transport`、`url`、`headers`、`ca_file`、`ca_fingerprint`、`data_dir`、`download_command`、`mcpServers`、`instructions`（无 `mcp_servers`/`type`）；`--home`、离线、PAT 缺失/未 setup、`--client` 与 `--json` 互斥行为正确；人读示例无 `type` 并提示 `--client`；敏感提示齐全。
- [ ] Linux 容器 ingest 改为宿主源文件复制到 `<data>/.ingest-tmp/<任务ID>/` + 改写请求 + serve 本地 API；无宿主挂载/`--direct`/跨进程锁；清理/陈旧清理/错误/并发语义正确；独立包/Windows 行为不变。
- [ ] 旧独立 MCP 代码/包/脚本/测试/文档删除或重写；新 ADR 与 `spec/mcp`、`docs/mcp`、README/AGENTS/current/deployment 一致。
- [ ] 连接器包/Windows 包/容器包正常构建与验证；无 skills 回归；`check-docs`、`npm test`、shell 测试、`e2e-installers`、`e2e-offline-packages`、全量 `e2e.sh --with-gates` 通过。
- [ ] 未完成项（Windows 原生实机、系统信任 root、L5 等）如实标注；“远端 MCP/远端文件系统/远端下载交付”不作为待办（不属于本设计）。

## 6. 建议实施顺序

1. T01（MCP 端点/契约）+ T02（容器 ingest 临时目录/锁回退）并行。
2. T03（CLI download + mcp config）在 T02 合并后实现；T04（退役旧 MCP + 文档）与 T03 协调并行或随后。
3. T05（测试/实栈/验收记录）。
4. code-review（Standards/Spec 两轴）→ 修复 → 最终验收。

## 7. 实施补充与授权变更（评审修复后定稿）

评审修复确认以下行为，作为当前实现的契约补充，与 `spec/mcp/`、`spec/errors.md`、`docs/mcp.md` 一致：

- **`request_id` 授权变更**：`/mcp` 采用连接器 HTTP 规则，而非旧独立 MCP 的 UUID v4。客户端可发送匹配 `^[A-Za-z0-9_.-]{1,128}$` 的 `X-Request-Id`，合法值原样回显，否则生成 `req_<32 位十六进制>`；响应头 `X-Request-Id`、连接器日志、工具结果与中心请求关联使用该 ID；中心 problem 的 `request_id` 或响应头 `X-Request-Id` 合法时以其为准作为工具结果 `request_id`（`request_access` 会传给 `/grants/create`），此时工具结果可能与传输响应头不同。示例中的 UUID 形式为客户端合法值与中心返回值。
- **PAT 路径以配置目录为准**：`<data>/secrets/pat.txt`，`<data>` 为 `connector.json` 所在目录。`server.ts` 把配置路径传给 `startConnector` → `createRequestHandler` → MCP 端点；`download --config` 按配置路径的目录推导；`mcp config`/实例控制入口/Windows 读取同一路径。自定义 `--storage-dir` 时仍读取 `<data>/secrets/pat.txt`，默认布局不变。
- **PAT 符号链接与可读性**：所有入口统一跟随符号链接，最终目标必须是可读普通文件；内容为单个不含空白/控制字符的令牌（≤4096 字节；文件首尾可含空白/换行）。悬空链接、指向目录、不可读、为空、含内部空白/控制字符、非法 UTF-8 或令牌超长一律视为不可用：`/mcp` 返回 `503 service.unavailable`，`mcp config`/`download` 退出 2 并提示 setup；`setup` 写出的 PAT 文件满足该规则。
- **中心请求超时与取消**：连接器到中心的单次请求使用 15 秒总超时（deadline，覆盖慢滴流响应；超时销毁请求并映射 `mcp.center_unreachable`），不再是 socket 空闲超时。客户端断开连接时中止该请求及进行中的中心请求，不写 JSON-RPC 响应，只记录安全元数据日志；`notifications/cancelled` 通知仍接受并忽略（不取消在途调用）。
- **下载错误契约与上限**：CLI 下载保留现有错误码命名：`download.target_exists`/`download.target_is_directory`/`download.target_not_regular`/`download.write_failed`，以及 `mcp.download_too_large`/`mcp.download_incomplete`/`mcp.download_hash_mismatch`/`mcp.download_write_failed`、`mcp.center_*`、`mcp.connector_*` 与中心/连接器 problem 透传码；单文件上限 1 GiB（`1,073,741,824` 字节）；退出码 0/1/2。正式定义见 `spec/errors.md` 第 3.2 节与 `docs/mcp.md` 第 7 节；`spec/mcp/errors.json` 仍只包含 `/mcp` 端点与工具错误码。
- **`listen_host` 提示**：`mcp --help`（Linux/Windows）与 `mcp config` 说明 `listen_host` 必须覆盖 loopback（`0.0.0.0`/`::`/`127.0.0.1`/`::1`/`localhost`）；配置为非 loopback 时 `mcp config` 在 stderr 输出中文提示并在 `instructions` 标明本地 MCP 不可用，stdout JSON 字段与顺序不变。
- **Windows `mcp config` CA 可读性**：`ca_file` 仅在 CA 文件成功读取后输出；读取失败时 `ca_file` 与 `ca_fingerprint` 均为 `null`，与 Linux 一致。

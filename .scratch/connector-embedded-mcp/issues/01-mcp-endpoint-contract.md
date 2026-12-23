Status: done
Type: task
Area: agent-access
Blocked by: none
Write scope: `spec/mcp/**`、`src/connector/src/mcp*.ts`、`src/connector/src/http.ts`、`src/connector/src/instance.ts`（如需）、`src/connector/test/mcp*.test.ts`、`src/connector/test/helpers/**`（如需）、`.scratch/connector-embedded-mcp/issues/01-mcp-endpoint-contract.md`

# 01 连接器内建 MCP 端点与契约

## 背景

按 `.scratch/connector-embedded-mcp/spec.md`（先完整阅读），MCP 不再是独立 `feedstock-mcp` 进程，而是直接由连接器现有 HTTPS 服务在 `POST /mcp` 提供本地 Streamable HTTP MCP；只接受 loopback；用连接器 `data/secrets/pat.txt` 的数据源账户 PAT 做端点认证；只保留三个检索/详情/申请工具，删除下载工具；下载由宿主机 CLI 负责。

T01 负责 **契约先行**（`spec/mcp/**`）和连接器 TS 实现/单测；不要改 CLI 下载实现（T03）、容器 ingest（T02）、旧 MCP 删除/其他文档（T04）、部署 e2e/验收记录（T05）。

## 交付

1. `spec/mcp/**` 契约更新（连接器内嵌本地 MCP 版本）：
   - 端点 `POST /mcp`（同连接器 HTTPS 端口）；loopback 对端限制；拒绝 `Origin`；GET/DELETE/OPTIONS 405 + `Allow: POST`；无 stdio、无共享 HTTP 部署、无 session/SSE/CORS；协议版本 `2025-11-25`（默认）与 `2025-06-18`（不支持 `2026-07-28`）。
   - 认证：所有请求（含 initialize/tools/list）需 `Authorization: Bearer <connector PAT>`；PAT 来自 `<data>/secrets/pat.txt`；常量时间比较；缺失 → 401 `auth.login_required`，不匹配 → 401 `auth.token_invalid`，均带 `WWW-Authenticate: Bearer`；PAT 文件缺失/不可读/空 → 503 `service.unavailable`（提示 setup/写入 PAT）；端点不调中心 `/auth/me`；工具调用中心时由中心校验。
   - `initialize`：`serverInfo.name` = `feedstock_mcp`，`version` 跟随连接器版本（`0.1.0`）；`instructions` 说明本地 MCP、PAT 认证、三个工具、下载用宿主机 CLI `feedstock-connector download --project-id <uuid> --file-id <uuid> --out <path>`。
   - `tools/list`：固定顺序 3 工具：`feedstock_search_projects`、`feedstock_get_project`、`feedstock_request_access`；删除 `feedstock_download_file` 及其 schema/示例/错误/描述；其余 schema/输出/溯源/错误映射/`request_id` 沿用现有契约。
   - 错误/请求/大小/日志脱敏边界（沿用旧契约，适配本地模式）；`tools/call` 调中心 `/api/v1/search`、`/projects/detail`、`/auth/me` + `/grants/create`。
   - 更新 `server.json`、`tools.json`、`errors.json`、示例与 README；确保机器可读文件与 README 同步。
2. 连接器运行时实现（TypeScript，`src/connector/src/`）：
   - 在现有 HTTPS 请求处理（`http.ts`）增加 `/mcp` 路由，复用 TLS/端口/`requestId`/problem 响应习惯；不新增监听端口/进程；保持 `/v1/projects/ingest`、`/v1/files/content` 行为不变。
   - 实现 MCP JSON-RPC 请求处理：initialize、notifications/initialized、tools/list、tools/call、ping 等按当前契约；协议版本协商/`MCP-Protocol-Version`/`Accept`/`Content-Type`/1 MiB 上限；无状态、无 SSE/会话。
   - 本地限制：非 loopback 对端 403 `access.denied`；带 `Origin` 403 `access.denied`；仅 POST。
   - PAT 认证：读取 `<data>/secrets/pat.txt`（注意 config/PAT 路径解析与容器 `/data` 视图、Windows/独立包路径；可在启动/请求时读取，需与 setup 更新 PAT 后行为一致），常量时间比较；缺失/格式错误/PAT 文件缺失按契约返回 problem（401/503），不输出 PAT/凭据。
   - 三工具调用中心：复用现有中心 HTTPS 客户端/CA 信任（`setup-center` 或等价；不得跳过 TLS 校验）；使用连接器 PAT；输出结构/错误映射/`request_id` 与旧 MCP 契约一致（可参考即将删除的旧 Go 实现 `src/mcp/` 的协议/映射/测试向量，在其被 T04 删除前读取）。
   - 日志：只记录安全元数据，不记录 PAT、Authorization、查询词、purpose、请求/响应体、`connector_url`、原文等。
   - 不实现 `feedstock_download_file`；不实现数据治理/审批工具。
3. 测试（`src/connector/test/mcp*.test.ts`，使用现有 fake center/testkit 或新增最小 fake）：
   - loopback 允许、非 loopback 拒绝（如可模拟）、带 Origin 拒绝、非 POST 405；
   - PAT 缺失/错误/文件缺失/空文件、正确 PAT；`initialize`/`tools/list` 也必须认证；
   - initialize 返回 `feedstock_mcp`/连接器版本/instructions 含 CLI download 指引；tools/list 精确 3 工具、顺序固定、无 download；
   - 三工具成功与中心错误映射、request_id、输出字段/溯源；无敏感日志/输出扫描；协议版本/媒体类型/大小限制；GET/DELETE。
   - 更新任何因旧 MCP 契约/测试假设而失败的连接器测试（如 helper/类型）。
4. 记录：在 Comments 写清最终契约要点、端点/认证/错误码、测试结果、给 T03/T04/T05 的实现/文档/测试要点与未覆盖项。

## 验收

- `/mcp` 由连接器 HTTPS 服务提供；非 loopback、Origin、方法、PAT 均按契约拒绝；三工具行为/契约与 `spec/mcp` 一致；无下载工具；instructions 指引 CLI 下载。
- 连接器现有 `/v1` 行为不回归；`cd src/connector && npm test && npm run typecheck` 通过；`bash scripts/check-docs.sh` 通过（若文档尚未由 T04 更新，避免历史词/坏链接）。
- `spec/mcp` 机器可读文件与 README 同步；测试覆盖上述验收点。

## 验证

- `cd src/connector && npm test && npm run typecheck`
- 相关 `tests/connector/test-*.sh`（若受影响；本任务不应破坏既有测试）
- `bash scripts/check-docs.sh`
- 在 `Comments` 记录命令/结果、接口/错误码、旧 Go 参考点、给下游要点、遗留。

## Comments

## Comments

已完成。分支 `e01-mcp-endpoint`（基于 `integration/connector-embedded-mcp@813bc08`）；本提交包含契约、实现与测试。旧 Go 参考点：`src/mcp/http.go`、`processor.go`、`jsonrpc.go`、`schema.go`、`projection.go`、`errors.go`、`center.go`、`tools_*.go`（仅阅读，未修改旧目录）。

### 交付与文件

- **契约**：`spec/mcp/README.md` 重写为连接器内嵌本地 MCP 契约；`server.json` 增加 `endpoint` 块、三工具 `tool_order`、新 `instructions`、`serverInfo.version=0.1.0`；`tools.json` 删除 `feedstock_download_file`（顺序固定为 `feedstock_search_projects`、`feedstock_get_project`、`feedstock_request_access`，其余 schema 不变、描述微调为下载走 CLI）；`errors.json` 增加 `endpoint_errors`，`local_tool_codes` 收敛为 4 个（`mcp.invalid_arguments`、`mcp.center_unreachable`、`mcp.center_invalid_response`、`mcp.internal_error`），移除 download/connector 相关码与 `mcp.origin_forbidden`（Origin 现为 `access.denied`）；`schemas/tool-error.json` 描述对齐；`examples/` 删除 `download_file.*`，`initialize.result.json` 与新 `server.json` 同步。
- **实现**：新增 `src/connector/src/mcp.ts`（`POST /mcp` 传输、本地限制、PAT 读取/常量时间比较、JSON-RPC 分发、日志、结果封装）、`mcp-contract.ts`（常量/instructions/错误安全说明/版本协商）、`mcp-tools-data.ts`（内嵌 `tools.json` 镜像，由契约测试强制同步）、`mcp-schema.ts`（2020-12 子集校验、UUID/RFC3339 归一、输出投影）、`mcp-center.ts`（中心 HTTPS 客户端、严格 problem 解析、错误映射、TLS/CA/不重定向）、`mcp-tools.ts`（三工具参数映射/语义校验/中心调用/投影校验）；`http.ts` 仅新增 `/mcp` 路由（复用同端口/TLS/`requestId`/problem/日志），`/v1` 分支未改。
- **测试（+34）**：`test/mcp-contract.test.ts`（4）、`mcp-auth-local.test.ts`（10）、`mcp-protocol.test.ts`（8）、`mcp-tools.test.ts`（12）；helpers 新增 `mcp-client.ts`、`mcp-fixtures.ts`，扩展 `fake-center.ts`（`/auth/me`、`/search`、`/projects/detail`、`/grants/create` 默认路由、`setRoute` 失败注入、`sendProblem`/`sendRaw`）、`stack.ts`（数据目录对齐 `<data>/{connector.json,secrets/pat.txt,storage}`，PAT 写入/轮换/删除）、`https-client.ts`（chunked 请求）。

### 最终契约要点（实现与 `spec/mcp/` 一致）

- **端点**：连接器现有 HTTPS 同端口 `POST /mcp`；无独立进程/端口/stdio；无状态、无会话、无 SSE、无 CORS；查询串忽略；`/mcp/` 等其他路径 404。
- **处理顺序**：路径 `/mcp` → 直接 TCP 对端 loopback（`127.0.0.1`/`::1`/`::ffff:127.0.0.1`）→ 方法 POST → `Origin` → `Content-Type`/`Accept`/`Content-Encoding` → `Content-Length > 1 MiB` → `Authorization` 头存在与格式 → PAT 文件可用性（503）→ PAT 比较（401）→ 读体（分块超限 413）与 JSON/信封 → `MCP-Protocol-Version` → 分发。
- **错误码与响应**：非 loopback 与任意 `Origin` → `403 access.denied`；非 POST（GET/DELETE/OPTIONS/PUT/HEAD/PATCH）→ `405 mcp.method_not_allowed` + `Allow: POST`；`Content-Type`/`Content-Encoding` → `415 mcp.unsupported_media_type`；`Accept` → `406 mcp.not_acceptable`；超 1 MiB → `413 mcp.request_too_large`；缺失/非法 `Authorization` → `401 auth.login_required`（缺失/空白）或 `401 auth.token_invalid`（格式/不匹配），均带 `WWW-Authenticate: Bearer realm="feedstock-mcp"`；PAT 文件缺失/不可读/非普通文件/空/仅空白/含控制字符/非法 UTF-8/>4096 字节 → `503 service.unavailable`（detail 提示 setup/写入 PAT，不泄露路径）；都发生在读体/中心调用之前。
- **PAT**：`<data>/secrets/pat.txt`；运行时按 `dirname(storage_dir)/secrets/pat.txt` 解析（标准布局即 `<data>/secrets/pat.txt`，容器 `/data/secrets/pat.txt`）；每请求重新读取，轮换/setup 后立即生效；先校验 `Authorization` 再读文件（无 PAT 文件且无头 → 401 login_required）。端点不调用中心 `/auth/me`。
- **协议**：版本 `2025-11-25`（默认）/`2025-06-18`；`initialize` 头可选（若带必须受支持），非 initialize 必须带且受支持，否则 `400` + `-32602` + `data.supported/requested`；`initialize` 结果含 `capabilities.tools.listChanged=false`、`serverInfo.name=feedstock_mcp`/version 跟随连接器 `VERSION`、`instructions`；`tools/list` 精确等于 `spec/mcp/tools.json`（无分页、无 download）；通知 202 空体；解析/信封错误 400（`-32700`/`-32600`）；未知方法/未知工具/参数结构 `-32601`/`-32602`；工具错误为 HTTP 200 + `isError:true`。
- **request_id**：沿用连接器 `X-Request-Id` 规则（合法客户端值或生成 `req_<32hex>`），响应头 `X-Request-Id` 始终为传输 ID；工具调用与中心请求共用当前 ID；中心 problem 的 `request_id` 或响应头 `X-Request-Id` 合法时以其为准（`request_access` 会把 `/auth/me` 响应 ID 传给 `/grants/create`），此时工具结果 `request_id` 可与传输头不同。**注意：不是旧 Go MCP 的 UUID v4 传输 ID**。
- **三工具**：`search`（q 去空白、tags 去重保序、`updated_from/to` 归一 UTC 且比较、`page=1`→`top_k`/`page>=2`→`page+page_size`，不暴露诊断参数）；`get_project`（`project_id` 归一/非全零）；`request_access`（先 `/api/v1/auth/me` 取当前用户，再 `/api/v1/grants/create`，受益人固定当前用户、action 仅 view/fetch_raw、`expires_in_days` 仅显式提供时发送；校验中心返回的资源/受益人/动作与请求一致）。输出按 `outputSchema` 投影并校验；额外字段丢弃；成功结果 `content[0].text === JSON.stringify(structuredContent)`。
- **中心错误**：合法 problem 透传 `code`、安全 `message`（detail 优先、其次 title、控制字符替换、512 码点截断）与 `request_id`；3xx/非 problem/非法 JSON/缺字段/输出 schema 不符 → `mcp.center_invalid_response`；连接/TLS/超时/中断/响应过大 → `mcp.center_unreachable`；不跟随重定向、不泄露 URL/原始体。
- **日志**：`request completed`（`/mcp` 的 method/path/status/request_id/duration_ms/可选 code）与 `mcp tool call`（request_id/tool/code?/duration_ms）；不含 PAT、Authorization、`q`、`purpose`、`tags`、请求/响应体、`connector_url`、原文。

### 验证（worktree `tmp/worktrees/e01-mcp-endpoint`）

- `cd src/connector && npm test` → **235 tests / 235 pass**（含 34 个 MCP 测试），约 8.3s。
- `cd src/connector && npm run typecheck` → pass。
- `bash scripts/check-docs.sh` → OK（80 Markdown / 797 相对链接；README 86/120、AGENTS 100/180）。
- `git -c core.whitespace=cr-at-eol diff --check` → pass。
- 未运行：`scripts/contract-check.sh`（其不覆盖 `spec/mcp`，且依赖 SDK/Go 环境）、`tests/connector/test-*.sh`、`e2e-installers/offline`、`e2e.sh --with-gates`（由 T05 执行）。
- **合并后复跑**：已合并 `integration/connector-embedded-mcp`（含 E02 容器 ingest 变更 `6ed1f18`），合并无冲突（`d0cf8ba`）；`npm test` → **228 tests / 228 pass**（E02 删除了 7 个 `--direct`/跨进程锁用例，MCP 34 用例全部通过），`npm run typecheck` 通过，`check-docs.sh` OK，`git diff --check` 通过。

### 给 T03（CLI `download` / `mcp config`）

- `mcp config` 的 URL 应为 `https://127.0.0.1:<CONNECTOR_PORT>/mcp`，`headers.Authorization` 为 `Bearer <PAT>`（PAT 取自安装数据目录 `data/secrets/pat.txt`，即端点唯一接受的 PAT）；`download_command` 建议 `feedstock-connector download --project-id <uuid> --file-id <uuid> --out <path>`，与 `initialize.instructions` 及 `spec/mcp/README.md` §6.4 一致；人读/JSON 注明仅同主机 loopback 使用。
- 运行时 PAT 解析规则：`join(dirname(storage_dir), 'secrets', 'pat.txt')`；标准安装（独立包/容器/Windows）下 `storage_dir=<data>/storage`，即 `<data>/secrets/pat.txt`（容器 `/data/secrets/pat.txt`）。若 `mcp config` 直接读 `<data>/secrets/pat.txt` 与之一致；若将来支持自定义 `--storage-dir`，需注意运行时按 `storage_dir` 父目录解析。
- `download` 失败/校验/覆盖规则不在本任务；MCP 结果提供 `project_id`/`file_id`/`path`/`access_status` 供 CLI 调用。
- 帮助/文档中提示：`listen_host` 只绑定非 loopback 时本地 MCP 不可用。

### 给 T04（旧 MCP 退役与文档/ADR）

- 删除 `src/mcp/**`（含 `assets/`）、`scripts/package-mcp.sh`、`scripts/e2e-mcp.sh`、`tests/mcp/**`；这些资产仍按旧四工具/旧 `spec/mcp` 编写，**不要运行或同步它们**。
- `spec/mcp/README.md` 现为当前状态契约，链接到 `docs/mcp.md`、`docs/connector.md`、`docs/adr/0010-mcp-surface.md` 与 `docs/adr/`；请把 ADR 链接更新为新 ADR（如 `0013-connector-hosted-local-mcp.md`），并重写 `docs/mcp.md` 为本地 MCP + CLI 下载使用指南（含 `mcp config`、三工具、loopback/PAT、限制）。
- 当前 `spec/mcp/README.md` 不含 `feedstock_download_file` 字面量；仓库内仅 `src/connector/test/mcp-protocol.test.ts`、`mcp-tools.test.ts` 以负向断言方式出现该工具名（验证未知工具被 `-32602` 拒绝），可按 T04/T05 残留扫描口径保留或改写。
- `errors.json` 已移除 `mcp.origin_forbidden`、`mcp.connector_*`、`mcp.download_*` 与 `local_center_code_uses`；`server.json` 增加 `endpoint` 块；`tools.json` 仅三工具。清理文档时不要恢复上述旧码。
- `spec/mcp/README.md` §9 指向 `src/connector/test/mcp*.test.ts`；`tests/mcp` 删除后 `AGENTS.md`/`docs/deployment.md` 的 MCP 测试命令应改为连接器测试。

### 给 T05（测试/实栈门禁与验收记录）

- 建议实栈断言：`/mcp` 同端口；loopback 允许；从非 loopback 地址（如宿主 LAN IP）访问 → `403 access.denied`；带任意 `Origin` → `403 access.denied`；`GET/DELETE/OPTIONS` → `405` + `Allow: POST`；无/错 PAT（含 `initialize`/`tools/list`）→ `401` + `WWW-Authenticate: Bearer realm="feedstock-mcp"`；PAT 文件缺失/空 → `503 service.unavailable`；初始化后 PAT 轮换无需重启即生效。
- `initialize` 结果与 `spec/mcp/server.json` 深度相等；`tools/list` 与 `spec/mcp/tools.json` 深度相等（三工具、顺序、无 download）；`instructions` 含 `feedstock-connector download --project-id <uuid> --file-id <uuid> --out <path>`。
- 真实中心下：`search`/`get_project`/`request_access`（申请用他人资源；所有者自申会收到中心 `validation.failed` 透传）；工具错误 HTTP 200 + `isError:true`；成功/错误 `request_id` 规则见上（**不要断言 MCP transport `request_id` 为 UUID v4**；生成值为 `req_<32hex>`，也可由客户端合法 `X-Request-Id` 指定；中心 problem 可覆盖结果 `request_id`）。
- 日志扫描：MCP 相关日志仅 `request completed`（`path=/mcp`）与 `mcp tool call`（`tool`/`code`/`duration_ms`/`request_id`）等安全字段；不得出现 PAT、`Authorization`、`q`、`purpose`、`tags`、请求体或原文。`X-Request-Id` 可被客户端提供（需匹配 `^[A-Za-z0-9_.-]{1,128}$`），非法值会被替换。
- 注意 `scripts/package-connector.sh` 冒烟配置把 `storage_dir` 改为 `$OUT_DIR/storage`；若要在该冒烟中访问 `/mcp`，PAT 需位于 `$OUT_DIR/secrets/pat.txt`（或在脚本中按安装布局准备）；独立包/容器安装器实栈按标准 `<data>/secrets/pat.txt` 即可。
- `tests/mcp`、`e2e-mcp.sh`、`package-mcp.sh` 与当前 `spec/mcp` 不兼容，T04 删除后 T05 移除相关门禁引用；新增 MCP 覆盖应走连接器 HTTPS `/mcp`（无需独立进程/端口/stdio）。

### 未覆盖项与说明

- 非 loopback 网络断言使用本机 LAN IPv4 真实连接（测试证书 SAN 已含本机非回环 IPv4）；宿主无 LAN IPv4 时该网络用例会提前返回，`isLoopbackPeer` 分类仍由 `validation.test.ts` 覆盖。
- 中心 15 秒超时、64 MiB 响应上限、中心 TLS 校验失败/证书不匹配未单测（成功路径用测试 CA 真实 TLS 覆盖；连接失败/断开/非 problem/重定向/非法 JSON/字段不符均覆盖）；真实中心与安装栈端到端由 T05 覆盖。
- 未修改 `src/connector/src/cli.ts`、`download.ts`、`ingest.ts`、`storage.ts`、`src/connector/src/instance.ts`（无需）、`docs/**`、`src/mcp/**`、根 `tests/**`、`README.md`/`AGENTS.md`；`docs/mcp.md` 等仍待 T04 重写。
- 完整验收命令、包/实栈结果与 `docs/acceptance-record.md` 由 T05 负责。

Status: done
Type: task
Area: agent-access
Blocked by: 01
Write scope: `src/mcp/**`, `src/cmd/feedstock-mcp/**`, `go.mod`, `go.sum`

# 02 MCP 服务实现（stdio + Streamable HTTP）

## 背景

按任务 01 的契约实现独立 MCP 进程。目标不是再写一套检索/授权逻辑，而是把中心 HTTP API 和连接器取数流程封装为 agent 可用工具。

## 范围

- 新增 `src/cmd/feedstock-mcp` 入口和 `src/mcp` 包（或等价结构），实现：
  - JSON-RPC 2.0/MCP 初始化、capabilities、`tools/list`、`tools/call`、`ping`、通知处理；
  - stdio 模式：newline-delimited JSON-RPC，日志只能写 stderr；
  - Streamable HTTP 模式：POST MCP 消息；按契约支持会话/协议版本或返回规范允许的无状态响应；支持 GET/DELETE 时遵守 MCP 规范，不支持时明确返回允许的状态；
  - 四个工具及其输入校验、中心 API 调用、结果组装、错误映射。
- 中心客户端：
  - 读取 `FEEDSTOCK_CENTER_URL`、PAT（环境变量/文件）、CA 文件（环境变量/启动参数）等配置；
  - 只通过公开 HTTP API 调用检索、项目详情、授权申请、取票；不得直连 DB；
  - 取票后直连 `connector_url`，使用 ticket，流式写临时文件，校验 `file_hash`（以及响应头 hash，若存在），原子落盘；
  - 下载目录必须由显式配置指定，禁止目录穿越；失败和校验不匹配时清理临时文件。
- 支持 `--help`、`--version`、基本配置/参数校验；不把 PAT、ticket、响应原文写入日志或错误文本。
- 不新增中心端点、不修改现有业务逻辑；不在 MCP 内做权限判断或审批。

## 验收

- 二进制可在 Linux 构建并启动；stdio 下完成 initialize → tools/list → 工具调用；HTTP 模式可用 bearer 认证。
- 搜索、详情、申请、下载四个工具均可用；下载结果保存路径、大小、hash 正确，错误 hash 必须失败。
- 中心错误码、request_id 和 HTTP 状态映射到 MCP 工具错误；不泄露内部细节。
- `go build ./...` 通过；如新增模块依赖，在 issue 说明用途和替代方案（优先标准库）。
- 结束时不止实现“能返回文本”：按契约保留溯源字段和访问状态。

## 验证

- 先做面向 fake 中心/连接器的包内测试或临时运行验证，完整跨栈验证由任务 03 负责。
- 检查 stdout 不包含日志；检查错误路径不包含 secret 字面量。

## Comments

- 2026-12-18 · implementer · 分支 `t02-mcp-impl` · 实现提交 `e80cd93`（随后合并 `integration/post-acceptance-capabilities`；最终 HEAD 以分支最新提交为准）
- 交付结构：
  - `src/cmd/feedstock-mcp/main.go`：进程入口（信号上下文、退出码、stdout/stderr 分离）；`main_test.go` 构建真实二进制并验证 `--version`/`--help` 与 stdio `initialize → tools/list → ping`。
  - `src/mcp/config.go` + `fs_unix.go`/`fs_windows.go`：CLI/环境变量解析、优先级与互斥校验、中心 URL/TLS/CA/下载目录/监听/Origin/上限校验；POSIX 属主/`0700` 检查按平台隔离，Windows 可交叉构建。
  - `src/mcp/jsonrpc.go`、`schema.go`、`processor.go`、`stdio.go`、`http.go`、`run.go`、`help.go`、`logger.go`：JSON-RPC 2.0/MCP 信封与分发、基于嵌入 `tools.json` 的 schema 校验与输出投影、stdio 行协议、无状态 Streamable HTTP、固定超时与安全日志。
  - `src/mcp/center.go`、`errors.go`、`projection.go`、`tools.go`、`tools_search.go`、`tools_project.go`、`tools_access.go`、`tools_download.go`：中心 API 客户端、problem 映射、`request_id` 关联、四工具映射/结果封装。
  - `src/mcp/download.go`、`filename.go`：ticket 校验、连接器 URL 规范化、直连下载、流式 SHA-256、临时文件/权限/原子重命名/失败清理、文件名归一化与目录穿越防护。
  - `src/mcp/assets/tools.json`、`server.json`：契约的可执行嵌入副本；`contract_test.go` 校验与 `spec/mcp/` 逐值一致并校验 `--version`/错误码集合；二进制运行时不读取仓库文件。
  - 包内测试（`src/mcp/*_test.go`）：临时 PKI + `httptest` TLS fake 中心/连接器、CLI/配置、协议与错误映射、HTTP 鉴权/版本头/Origin/媒体类型/上限、四工具成功与失败、下载安全、示例与 schema、敏感信息扫描。
  - 未新增 Go 模块依赖（`go.mod`/`go.sum` 未修改）；未改 `spec/mcp/**`、中心 API/权限/审批/审计、共享索引、`tests/mcp`、`scripts/e2e-mcp.sh`、`src/mcp/README.md`、`docs/mcp.md`、`scripts/package-mcp.sh`。
- 实现要点：
  - 配置：CLI > 环境变量；stdio PAT 仅 `--pat-file`/`FEEDSTOCK_MCP_PAT_FILE`（文件优先）与 `FEEDSTOCK_MCP_PAT`（无 `--pat`）；HTTP 忽略 PAT 环境变量且禁止 `--pat-file`；无关显式参数退出 2；`--help`/`--version` 任意位置短路且不要求配置/网络；下载目录显式必填、解析符号链接、`0700` 与 POSIX 属主校验（不擅自 chmod 既有目录）；非回环监听必须 TLS；`--ca-file` 为唯一出站信任锚；不跟随重定向、忽略代理环境变量、无跳过 TLS 校验路径。
  - 协议：支持 `2025-11-25`（默认）与 `2025-06-18`；stdio 首请求必须 `initialize`（`ping` 例外）、重复 `initialize` → `-32600`、通知无输出、1 MiB/行超限 → `-32700` 并继续；HTTP 处理顺序严格为路径/方法 → Origin → Content-Type/Accept/Content-Encoding → Content-Length → Authorization → `/auth/me` → 请求体/信封 → `MCP-Protocol-Version` → 分发；仅 JSON（无 SSE/无会话），`GET`/`DELETE`/`OPTIONS` → 405 + `Allow: POST`；通知 202 空体；解析/信封错误 400，协议方法/工具参数错误 200；`/auth/me` 4xx/5xx problem 镜像状态/`code`/`request_id`，不可达/非 problem/非法 User → 503 `service.unavailable`；所有响应带 `X-Request-Id` 与 `Cache-Control: no-store`。
  - 工具：`search` 映射 `POST /search`（`q` 去空白；`search_mode` 仅在 `q` 生效时发送；`tags` 去重保序为重复 `tag`；RFC 3339 归一 UTC；`page=1` 发 `top_k`、`page>=2` 发 `page`+`page_size`；拒绝 `rrf_k`/`candidate_k`/下限/权重/`page_size` 等未知或诊断参数）；`get_project` → `POST /projects/detail`；`request_access` 先 `/auth/me`（HTTP 复用传输层身份、stdio 单独调用）再 `/grants/create`，subject 固定当前用户、action 仅 `view`/`fetch_raw`、`expires_in_days` 缺省不发送；`download_file` 必须同时给 `file_id`+`project_id`，顺序为详情 → 找可见文件（缺失本地 `resource.not_found`）→ 取票 → 规范化 `connector_url` 并附带 `file_id` → 直连连接器（仅 `Authorization: Bearer <ticket>`，不发送 PAT/Cookie，不跟随重定向）→ 落盘。
  - 结果与错误：成功结果 `schema_version:"1"` + `request_id`，只输出 `outputSchema` 字段并保留连接器/路径/hash/时效/在线/密级/可见性/访问状态；中心/连接器 problem 的稳定 `code`/`request_id` 透传；本地错误用 `mcp.*` 并固定安全说明；工具失败 `isError:true` 且不含 `structuredContent`，`message` 清洗控制在 512 字符内；解析/分发层错误才用 JSON-RPC error。
  - 下载安全：`Content-Disposition`（`filename*` 仅 UTF-8 → `filename` → 中心 path 末段 → `file-<file_id>`）按契约安全规则校验与归一（拒绝 `/`、`..` 段、控制字符/NUL、非法 UTF-8、`.feedstock-tmp-` 前缀、`\` 分割空/`.`/`..` 段；尾随空格/点去除、UTF-8 边界 200 字节截断、Windows 保留名回退）；临时文件 `.feedstock-tmp-<32hex>`、`O_EXCL`、`0600`、流式 SHA-256 与字节上限、`fsync`/关闭/权限确认、同目录原子重命名；失败清理且不覆盖既有目标；目标非普通文件（目录/符号链接）→ `mcp.download_write_failed`；响应头 hash 存在时须为 64 位十六进制且等于 `ticket.file_hash`；空文件仅在 hash 为空字节摘要且 `Content-Length` 缺省/0 时成功。
  - 日志与最小披露：日志只写 stderr 且仅含允许字段（transport/tool/request_id/code/status/duration/bytes/file_id/project_id/connector_id 等）；不记录 PAT、ticket、Authorization、原文、q、purpose、tags、文件路径、connector_url、请求体或上游原始错误体；net/http 入站内部错误也经安全事件记录（不回显对端地址/证书细节）。
- 验证命令与结果：
  - `gofmt -l src/mcp src/cmd/feedstock-mcp` → 空；`go vet ./src/mcp/... ./src/cmd/feedstock-mcp/...` → 通过；`go build ./...` → 通过。
  - `go test ./src/mcp/... ./src/cmd/feedstock-mcp/... -count=1` → 通过（`src/mcp` 68 个顶层测试，语句覆盖率 87.5%；`src/cmd/feedstock-mcp` 真实二进制 smoke 通过）。
  - `go test -race ./src/mcp/... ./src/cmd/feedstock-mcp/... -count=1` → 通过（无数据竞争）。
  - 交叉构建：`GOOS=windows GOARCH=amd64 go build ./src/cmd/feedstock-mcp`、`GOOS=linux GOARCH=arm64 go build ./src/cmd/feedstock-mcp` → 通过；`GOOS=windows go vet` 通过。
  - 真实二进制 smoke（`go build -o tmp/feedstock-mcp-smoke ./src/cmd/feedstock-mcp`）：`--version` → `feedstock-mcp 0.1.0`；`--help` 列出全部参数/环境变量/默认值；stdio `initialize`/`tools/list`（4 个工具、顺序与 `spec/mcp/tools.json` 一致）/`ping` 正常、EOF 退出 0；HTTP 回环启动后无 token → 401 problem + `WWW-Authenticate`，中心不可达 → 503 `service.unavailable`，`SIGINT` 后进程退出 0；日志扫描无 PAT/ticket；错误配置退出 2。
  - 示例校验：`spec/mcp/examples/*.request.json` 的 arguments 通过嵌入 inputSchema；成功结果 `structuredContent` 通过 outputSchema 且 `content[0].text` 为紧凑 JSON 并解析等于 `structuredContent`；错误示例通过 `schemas/tool-error.json` 且无 `structuredContent`；`initialize` 示例结果等于 `server.json.initialize_result`。
  - 测试中敏感扫描：成功/失败路径的 stdout、stderr 与日志均不含 PAT、ticket、原文标记、查询词、purpose、文件名/路径（成功结果字段除外）、中心/连接器 URL。
- 给 03 的接口/行为要点：
  - 构建：`go build -o tmp/feedstock-mcp ./src/cmd/feedstock-mcp`（或 `go run ./src/cmd/feedstock-mcp`）；现有自动测试在 `src/mcp`（包内）与 `src/cmd/feedstock-mcp`（构建真实二进制），`tests/mcp` 可按黑盒方式启动该二进制。
  - stdio：`--center-url`、`--download-dir`（`0700`）必填；PAT 用 `FEEDSTOCK_MCP_PAT` 或 `--pat-file`；`--ca-file` 指向部署/开发 CA；无 `--pat`。初始化/`tools/list` 可离线；工具调用才访问中心。stdout 仅 JSON-RPC 行；日志在 stderr。
  - HTTP：`--transport http --listen 127.0.0.1:<port>`（回环可明文；非回环必须 `--tls-cert`/`--tls-key`）；端点仅 `POST /mcp`；每个 POST 需 `Authorization: Bearer <PAT>`；非 `initialize` 必须带 `MCP-Protocol-Version: 2025-11-25` 或 `2025-06-18`；`Accept` 必须接受 `application/json`（`application/json, text/event-stream` 可用）；`Content-Type: application/json`；只返回 JSON（无会话/无 SSE）；`GET`/`DELETE`/`OPTIONS` → 405。
  - 工具：`feedstock_download_file` 必须同时传 `project_id` 与 `file_id`（从检索/详情结果取得）；下载文件落在 MCP 主机的 `--download-dir`；结果含 `saved_path`、`filename`、`bytes`、`content_hash` 与溯源字段；下载失败不会留下临时/最终文件。
  - 错误：工具失败是 HTTP 200 + `result.isError:true`（stdio 同样 JSON-RPC result），`content[0].text` 为 `{code,message,request_id}`；传输层失败才是 401/403/404/405/406/413/415/503 problem；`request_id` 关联中心 `X-Request-Id`；中心 `problem` 的 `code`/`request_id` 原样透传。
  - e2e 建议：`scripts/e2e-mcp.sh` 使用开发栈 CA 作为 `--ca-file`，为 MCP 进程准备独立 `0700` 下载目录与 `0600` PAT 文件；下载前确认 ticket 返回的 `connector_url` 对 MCP 主机可达；扫描 MCP stdout/stderr、中心/连接器日志，不应出现 PAT/ticket/密码/原文标记。
  - 测试注意：stdio 的 `ping` 在 `initialize` 前可用，但 HTTP 的 `ping` 等非 `initialize` 请求必须带版本头；`initialize` 的 HTTP 版本头可选；HTTP 通知也必须带版本头和 Bearer；`tools/list` 的 result 与 `spec/mcp/tools.json` 深度相等（无 `nextCursor`）。
- 给 04 的接口/行为要点：
  - 二进制/包：入口 `./src/cmd/feedstock-mcp`；Linux/amd64、Windows/amd64 与 Linux/arm64 均已验证可构建；无 cgo/外部运行时依赖；二进制不读取仓库内 `spec/`（工具/版本元数据已嵌入）；版本 `0.1.0` 来自 `src/mcp/assets.go` 与 `src/mcp/assets/server.json`，打包版本/BUILD-INFO 必须与 `serverInfo.version`、`--version` 一致。
  - 包内冒烟：`tmp/mcp-package/` 下解压后运行 `--version`/`--help`，并用临时 `--center-url`、`--download-dir`（`0700`）与 `FEEDSTOCK_MCP_PAT` 做 stdio `initialize`+`tools/list`（无需中心）；注意 `--help`/`--version` 不需要配置。
  - 文档要点：两种传输的全部参数/环境变量与默认值（`--help` 已列）、PAT 来源与无 `--pat`、非回环必须 TLS、`--ca-file` 作为唯一信任锚（从中心 `GET /api/v1/ca` 获取并核对 `X-Feedstock-CA-SHA256`，不自动信任/安装）、下载目录 `0700` 与共享 HTTP 模式限制、`--allowed-origin` 默认拒绝任何 Origin、退出码 0/1/2、协议版本仅 `2025-11-25`/`2025-06-18`（不支持 `2026-07-28`）、不提供 SSE/会话/CORS；Windows 跳过 POSIX 目录模式/属主检查，依赖用户目录 ACL；不提供系统服务注册。
- 遗留/风险：
  - 真实中心 + 真实连接器 + 真实 ticket 的跨栈验收与敏感日志扫描由任务 03 完成；本任务以 fake TLS 中心/连接器与真实二进制 smoke 验证。
  - `2026-07-28` 无握手修订不支持（契约边界）；仅实现该修订的客户端需改用支持初始化握手的客户端。
  - HTTP 模式每个请求（含初始化/列表/通知）依赖中心 `/auth/me`，中心不可用时入口不可用；共享下载目录不做多租户隔离（契约范围）。
  - 未在真实环境耗时验证 15s/30s/30min 固定超时与 1 GiB 上限（代码按契约常量实现，测试覆盖小上限与边界）；Windows 真实运行/证书信任由任务 16/18 覆盖。
  - `request_access` 的中心 `201` 按契约处理，同时兼容 `200` + 合法 Grant；下载对中心/连接器响应做严格校验，超范围/畸形字段按 `mcp.center_invalid_response`/`mcp.connector_invalid_response` 失败，不转发原始响应。
  - 合并 `integration/post-acceptance-capabilities` 后需复测本范围；合并时若其他任务改动 `go.mod`/`go.sum` 或共享文件，以合并后 `go build ./...` 与 `go test ./src/mcp/... ./src/cmd/feedstock-mcp/...` 为准。

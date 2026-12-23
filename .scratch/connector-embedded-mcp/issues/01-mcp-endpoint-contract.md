Status: ready-for-agent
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

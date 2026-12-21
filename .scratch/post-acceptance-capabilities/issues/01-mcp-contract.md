Status: done
Type: task
Area: agent-access
Blocked by: none
Write scope: `spec/mcp/**`, `docs/adr/0010-mcp-surface.md`

# 01 MCP 工具契约与安全边界

## 背景

需要新增检索、项目详情、授权申请和原文下载的 MCP 表面，但当前 `spec/`、`docs/design/` 与 `docs/backlog.md` 都明确没有 MCP 契约。先固定协议、工具、认证、错误和下载安全边界，后续实现按契约落地。

## 范围

- 在 `spec/mcp/` 写 MCP 表面契约（README + 机器可校验的工具定义/示例，具体文件形式自定），至少覆盖：
  - 传输：stdio 与 Streamable HTTP；HTTP 的 `Authorization: Bearer <PAT>`；stdio 的 PAT 来源；启动参数/环境变量约定；
  - 工具：`feedstock_search_projects`、`feedstock_get_project`、`feedstock_request_access`、`feedstock_download_file`；
  - 工具输入/输出结构、可选参数、默认值、错误映射（中心 problem+json → MCP 工具错误）、`request_id`；
  - 结果必须保留的溯源字段（连接器、路径、hash、时效/在线状态、密级/可见性/访问状态）；
  - 下载安全：目录约束、防目录穿越、临时文件+校验+原子重命名、hash 校验、权限、失败清理；
  - 认证与最小披露：不记录 PAT/ticket/原文，stdout 仅协议消息，HTTP 非回环必须使用 HTTPS 与 CA 信任；
  - MCP 协议版本/能力协商与工具列表的版本策略。
- 写 `docs/adr/0010-mcp-surface.md`：记录独立 agent 侧进程、直连连接器、中心不代理原文、stdio/HTTP 两种形态、工具边界与不做治理 MCP 的决策。
- 不新增中心 API；不增加业务权限、角色或审计动作。调用失败沿用中心错误码。
- 不要编辑 `spec/README.md` 等共享索引，任务 19 统一接入；但契约文件本身必须可独立发现。

## 验收

- 契约明确到可以直接实现：工具名称、参数、返回值、错误、鉴权、传输、下载路径和包内容均有唯一约定。
- 与 `docs/current.md`、`spec/` 现有错误/审计/认证约定一致；没有泄露敏感数据或绕过服务端裁决的设计。
- 明确不做：治理 MCP、检索 CLI、代他人操作、客户端自报权限、中心代理原文、默认跳过 TLS 校验。
- ADR 只记录当前最终决策，不写过程历史。

## 验证

- 人工对照现有 API 契约检查每个工具所需字段和调用端点；复杂入参可先写示例 JSON 并校验字段名。
- 若在 `spec/` 增加机器可读 schema，确保结构可被后续契约测试读取；不要求本任务实现 MCP。

## Comments

- 2026-12-18 · implementer · 分支 `t01-mcp-contract` · 契约提交 `993e557`（随后合并 `integration/post-acceptance-capabilities`；最终 HEAD 以分支最新提交为准）
- 交付内容：
  - `spec/mcp/README.md`：MCP 表面契约正文（范围/非目标、CLI 与全部参数/环境变量、stdio/HTTP、TLS 与 CA、协议版本与能力、四工具输入输出与映射、错误映射、`request_id`、溯源、下载安全、版本策略、校验点）。
  - `spec/mcp/server.json`：`initialize_result` 模板、协议版本策略与工具顺序。
  - `spec/mcp/tools.json`：`tools/list` 精确镜像（4 个工具；名称/顺序/标题/描述/inputSchema/outputSchema/annotations）。
  - `spec/mcp/errors.json`：`mcp.*` 本地工具与传输错误码、中心/连接器错误透传规则。
  - `spec/mcp/schemas/tool-error.json`：工具错误文本 JSON 的 2020-12 Schema。
  - `spec/mcp/examples/*.json`：`initialize` 与四工具的 JSON-RPC 请求/结果、中心错误与参数错误示例，共 14 个。
  - `docs/adr/0010-mcp-surface.md`：独立 agent 侧进程、直连连接器、中心不代理原文、stdio/HTTP、协议版本、工具边界与安全边界决策。
- 验证命令与结果：
  - `bash scripts/check-docs.sh` → `docs-check: OK（64 个 Markdown，338 条相对链接；README 61/120 行，AGENTS 76/180 行）`。
  - 临时校验脚本（基于 `tmp/contract-venv`，未入库）：18 个 JSON 可解析；4 组 input/output schema 与 `tool-error` schema 通过 JSON Schema 2020-12 `check_schema`；14 个示例的请求 `arguments` 通过 inputSchema（`invalid_arguments` 示例按预期不通过）、成功结果 `structuredContent` 通过 outputSchema 且 `content[0].text` 解析后等于 `structuredContent`、错误结果文本通过 tool-error schema；`initialize` 结果等于 `server.json.initialize_result`；搜索/详情/申请输出字段与 `spec/schemas/search-result.json`、中心 `ProjectDetail`/`FileDetail`/`Grant` 对齐（申请输出按工具边界收窄为单资源、user 受益人、`view`/`fetch_raw`）。
  - `tmp/contract-venv/bin/python -m pytest -q -p no:cacheprovider tests/contract` → 212 passed（未修改 `tests/contract` 与共享 schema；`spec/mcp/schemas/` 不在现有共享扫描集合内）。
  - 合并 `integration/post-acceptance-capabilities`（无冲突）：`git merge --no-edit` 后重跑 `bash scripts/check-docs.sh` → OK（67 个 Markdown，416 条相对链接）；临时校验脚本 → 18 JSON/4 工具/14 示例通过；`pytest tests/contract` → 239 passed；合并后的中心 `GET /api/v1/ca` 与 `X-Feedstock-CA-SHA256` 与契约 3.3 节一致。合并后 HEAD 为分支最新提交。
- 关键决策与给 02/03/04 的要点：
  - **协议版本**：支持初始化握手时代 `2025-11-25`（默认）与 `2025-06-18`，用 `initialize` 协商；不实现 `2026-07-28` 无握手/逐请求 `_meta` 修订（不实现 `server/discover`、`resultType`、`Mcp-Method`/`Mcp-Name`、`subscriptions/listen`）。只声明 `tools`（`listChanged:false`）；无 sampling/elicitation/roots/tasks/logging/progress/服务端请求；`tools/list` 固定顺序、无分页。
  - **传输**：stdio 为 newline-delimited JSON-RPC（1 MiB/行，stdout 只写协议，`initialize`→`tools/list`/`tools/call`/`ping`，EOF 退出 0）。HTTP 为无状态 `POST /mcp`，仅返回 JSON（无 SSE）、无 `Mcp-Session-Id`，`GET`/`DELETE`/`OPTIONS` → 405 + `Allow: POST`；`Accept` 需允许 `application/json`（否则 406），`Content-Type: application/json`（否则 415），1 MiB 上限（413）。
  - **认证**：stdio PAT 来自 `FEEDSTOCK_MCP_PAT` 或 `--pat-file`/`FEEDSTOCK_MCP_PAT_FILE`（无 `--pat` 参数，文件优先）；HTTP 每个 POST 需 `Authorization: Bearer <PAT>`，并调用中心 `POST /api/v1/auth/me` 验证；无/坏 token → 401 problem + `WWW-Authenticate`；中心鉴权错误镜像状态/`code`/`request_id`。非 `initialize` 的 `MCP-Protocol-Version` 必填，缺失/不支持 → 400 + JSON-RPC `-32602` + `data.supported`。
  - **配置**：`FEEDSTOCK_CENTER_URL`（必填，https 源站）、`--download-dir`/`FEEDSTOCK_MCP_DOWNLOAD_DIR`（必填）、`--ca-file`/`FEEDSTOCK_MCP_CA_FILE`、`--listen`（默认 `127.0.0.1:8765`）、`--tls-cert`/`--tls-key`（非回环必填）、`--allowed-origin`（默认拒绝任何 Origin）、`--max-download-bytes`（默认 1 GiB）；HTTP-only 显式参数用于 stdio，或 `--pat-file` 用于 HTTP → 退出码 2。退出码 0/1/2；版本 `feedstock-mcp 0.1.0`。
  - **TLS/CA**：出站（中心/连接器）一律 HTTPS、校验证书链与主机名、最低 TLS 1.2；`--ca-file` 为唯一信任锚（否则系统根）；不跳过校验、不跟随重定向、不读取代理环境变量。非回环 HTTP 监听必须直接提供 TLS；回环可明文。MCP 不自动下载/信任 CA；运维可从中心 `GET /api/v1/ca` 获取并核对 `X-Feedstock-CA-SHA256` 后通过 `--ca-file` 提供（集成已包含任务 11 的该端点）。
  - **四工具**：`search` 映射 `/search`（`top_k` 默认 10；`page=1` 发 `top_k`，`page>=2` 发 `page`+`page_size`；`q` 去空白；`tags` 去重映射重复 `tag`；不暴露 `rrf_k`/`candidate_k`/下限/权重）；`get_project` 调 `/projects/detail`；`request_access` 先 `/auth/me` 再 `/grants/create`（subject 固定当前用户，action 仅 `view`/`fetch_raw`；`expires_in_days` 缺省不发送，由中心按 90 天处理）；`download_file` 必须同时给 `file_id` 与 `project_id`（中心没有按 `file_id` 查描述符的端点；详情提供路径/密级/可见性/访问状态，ticket 与实际哈希为最终依据），流程为 `/projects/detail`→`/files/fetch-ticket`→直连 `connector_url`（POST、Bearer ticket、`Accept-Encoding: identity`、不发送 PAT）。
  - **错误/请求 ID**：工具执行失败一律 `isError:true`（HTTP 仍 200），`content[0].text` 为 `{code,message,request_id}` JSON；中心/连接器 problem 的稳定 `code`/`request_id` 原样保留；本地失败用 `mcp.*` 码；`resource.not_found` 在下载详情缺少 `file_id` 时本地复用。`request_id` 为小写 UUID v4，透传 `X-Request-Id`，HTTP 响应头同时返回。
  - **下载安全**：下载目录显式且 `0700`（已存在目录必须为当前用户所有且恰 `0700`，不擅自 chmod）；文件名按 `Content-Disposition` → 中心 `path` 末段 → `file-<file_id>` 归一化；`Content-Disposition` 含 `/`、`..` 段、控制字符/NUL、非法 UTF-8、`.feedstock-tmp-` 前缀或 `\` 分割出空/`.`/`..` 段 → `mcp.download_path_invalid`；中心 `path` 只取末段（兼容 `\` 分割）防穿越；临时文件 `.feedstock-tmp-<32hex>`、`0600`、流式 SHA-256、`fsync`/关闭、同目录原子重命名，失败清理且不覆盖既有目标；目标已存在但非普通文件 → `mcp.download_write_failed`；空响应仅在 hash 等于空字节摘要时成功；共享 HTTP 模式共用下载目录、不做多租户隔离（部署方负责权限）。
  - **给 02**：严格按 README 与 `tools.json` 实现；HTTP 鉴权顺序与状态表按 4.4；不新增中心 API/权限/审计动作；`--help`/`--version` 不要求配置；stdio 初始化/列表可离线，但启动仍校验 center URL 语法、PAT 存在性与下载目录。**给 03**：契约测试可直接读取 `tools.json`/`server.json`/`errors.json`/examples，按 README §10 校验；下载 e2e 从检索/详情取 `project_id`+`file_id`；重点覆盖无/错 token、`GET`/`DELETE`、`Accept`/`Origin`/版本头、hash/大小/穿越、敏感扫描。**给 04**：打包版本与 `serverInfo.version`/`--version` 一致；文档说明 stdio 离线 smoke 的必需配置、`GET /api/v1/ca` + 指纹 → `--ca-file`、非回环 TLS、共享下载目录限制与不支持 `2026-07-28`。
- 遗留/风险：
  - 共享索引/范围文档未改：`spec/README.md`、`docs/current.md`、`docs/design/README.md`、`docs/design/systems/contract.md`（仍写 MCP 不在 v1）、`README.md`、`AGENTS.md`、`docs/README.md` 需任务 19 统一接入；本契约在 `spec/mcp/` 自包含并可从 ADR 发现。
  - 不支持 `2026-07-28` 现代修订；仅支持现代修订的客户端需改用支持初始化握手的客户端或后续契约版本。
  - `feedstock_download_file` 额外要求 `project_id`（相对规划中“关键输入 file_id”的补充）；02/03/04 必须按契约携带，理由见 README 6.4 与 ADR 0010。
  - HTTP 模式每个请求依赖中心 `/auth/me`；中心不可用时 HTTP 入口不可用；共享下载目录无多租户隔离。
  - CA 信任为显式提供（`--ca-file` 或系统根），MCP 不自动下载/安装 CA；文档需说明从中心公开 CA 端点获取并核对指纹。
  - 版本号 `0.1.0` 固定在 `server.json`；若 04 调整版本需同批更新 README 示例与 `--version`。
  - 未修改 `tests/contract`；建议在 `tests/mcp/` 或后续契约测试增量读取 `spec/mcp/`（README §10）。

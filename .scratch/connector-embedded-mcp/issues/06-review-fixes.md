Status: done
Type: task
Area: integration
Blocked by: none
Write scope: `src/connector/src/{mcp*,download,http,app,server}.ts`、`src/connector/src/instance.ts`（如需）、`scripts/connector-control.sh`、`scripts/connector-cli.sh`、`src/connector/windows/connector.ps1`、`src/connector/test/**`、`tests/connector/**`、`spec/mcp/**`、`spec/errors.md`、`spec/versioning.md`、`docs/**`、`.scratch/connector-embedded-mcp/spec.md`、`.scratch/connector-embedded-mcp/issues/06-review-fixes.md`

# 06 代码评审修复

## 背景

`integration/connector-embedded-mcp` 完成 E01–E05 后，按 `code-review` skill 做 Standards/Spec 两轴评审（fixed point `main@e145784`，HEAD `b76280f`）。本任务在单一 fresh implementer 中修复评审发现的问题、补测试/文档并重跑门禁、刷新验收记录。

## 必须修复

### A. 功能/安全/契约

1. **PAT 路径与 `--storage-dir` 不一致**：
   - `/mcp`（`mcp.ts`）与 `download`（`download.ts`）当前从 `dirname(storage_dir)/secrets/pat.txt` 推导 PAT；而 `mcp config`/控制入口与 spec 用 `<data>/secrets/pat.txt`。`setup --storage-dir` 自定义时 `/mcp` 503、`download` 报缺 PAT，而 `mcp config` 输出 PAT。
   - 统一为 `dirname(connector.json)/secrets/pat.txt`（即 `<data>/secrets/pat.txt`）：运行时从配置路径（`--config`/`server.ts` 的 config path）推导并传入 MCP handler/download；`mcp config`/控制入口保持同一路径。补测试：自定义 `--storage-dir` 时 `/mcp` 与 `download` 仍正确读取 `<data>/secrets/pat.txt`；默认布局不回归。
2. **PAT 符号链接/可读性一致性**：
   - `download.ts` 用 `lstatSync` 拒绝符号链接；`mcp.ts`/control/PS `mcp config`/下载预检用 `stat`/`-f` 接受符号链接。
   - 统一策略（建议跟随符号链接要求最终为可读普通文件：`statSync` + isFile/readable；或统一拒绝符号链接，但所有入口/测试/文档一致；推荐前者以减少现有行为变化）。同步 `mcp.ts`、`download.ts`、`connector-control.sh` 的 `mcp config`/下载预检、Windows 静态检查与测试；文档写清 PAT 读取规则。
3. **`mcp-center.ts` 超时与取消**：
   - `req.setTimeout` 是 socket 空闲超时，不是 spec/mcp 声明的单次请求总超时 15 秒；慢滴流可无限等待。改为总超时（deadline timer，超时即 destroy/返回 `mcp.center_unreachable`），保持错误映射/日志。
   - spec/mcp 声明客户端断连可取消；当前无 close/abort 实现。实现 MCP 请求中止/断连时取消进行中的中心请求（AbortSignal/request close 传递到 `mcp-center`；工具调用停止/不泄露），或若实现困难，明确更新 spec 去掉取消承诺并在 Comments 说明；推荐实现基本断连取消并补测试。
4. **Windows `mcp config` CA 可读性**：`connector.ps1` 仅按文件存在就输出 `ca_file`；与 Linux（`-r`）及 docs（不可读/缺失为 `null`）不一致。改为检查可读（读取失败则 `ca_file=null`/fingerprint=null），补静态断言。
5. **`listen_host` 非 loopback 提示**：spec 要求 CLI/文档提示；docs 已有，但 `mcp --help`/`mcp config` 帮助无提示。在 Linux/Windows `mcp` 帮助与 `mcp config` 中补充说明（若配置的 `listen_host` 不覆盖 loopback，本地 MCP 不可用；`mcp config` 可 stderr 提示）；补测试。
6. **下载 CLI 错误码/1 GiB 上限契约与文档**：
   - `download.ts` 使用 `download.target_*`、`download.write_failed`、`mcp.connector_*`、`mcp.download_*`、`mcp.center_*`，`MAX_DOWNLOAD_BYTES=1 GiB`；`spec/errors.md` 未收录下载本地码、`docs/mcp.md` 错误表漏 `download.write_failed`/`mcp.download_too_large`/`mcp.download_write_failed`、1 GiB 上限未写。
   - 在 `spec/errors.md`（或明确的 CLI 下载错误小节）收录下载本地错误码/类别与 1 GiB 上限（说明哪些码来自 MCP/中心/连接器、哪些 CLI 本地）；同步 `docs/mcp.md` 下载错误表（补齐所有码）与上限/退出码；保持 `spec/mcp/errors.json` 只含 MCP 端点码（下载非 MCP 工具）；测试/文档一致。
7. **`request_id` 语义**：评审指出 `spec` 要求其余契约与旧 MCP 一致（旧 MCP 生成 UUID v4 并忽略客户端 `X-Request-Id`），但新实现沿用连接器规则（合法 `X-Request-Id` 回显，否则 `req_<32hex>`）。建议**采用连接器规则**并更新 `.scratch/connector-embedded-mcp/spec.md` 授权该变化、`spec/mcp/README.md`/`docs/mcp.md` 明确（工具结果/中心关联使用该 ID；HTTP 响应头同值）；补/保持测试（客户端合法 ID 回显/非法忽略/生成 `req_`）。如选择改回 UUID v4，需同步实现/测试/文档；二选一并记录。
8. **未使用代码/命名（低风险）**：清理 `connector-control.sh` 的 `DOWNLOAD_OUT_RAW`（只写不读）、`container_ingest_needs_chown` 改名为通用 `container_task_needs_chown`（download 复用）；移除未使用的 `MCP_LOCAL_TOOL_CODES`/`toolFailureUnreachable`/`IngestService.isLocked`（确认无测试/调用后）；评估 `download.ts` 内重复 `sanitizeMessage`/`parseProblemBody` 是否可复用 `problem.ts`/`mcp-contract.ts` 的最小共享；跨语言（shell/PS/TS）参数校验重复可接受并在 Comments 说明。

### B. 文档/契约一致性

9. `docs/data-governance.md:402`：删除“跨进程项目锁/一次性 ingest 进程共享 storage_dir”旧描述，改为 serve 进程内项目锁；无 `storage/locks`。
10. `spec/mcp/README.md:91` 与 §3.1/实现矛盾：明确仅支持现代修订的客户端症状（未初始化/未知方法按实现）；`spec/versioning.md:14,15,28` 的旧节号（4.1/4.5/4.2/9）更新为当前章节（4.1/4.4/4.2/8）。
11. `docs/connector.md:251`：Authorization 缺失 → `auth.login_required`；非 Bearer/格式错误 → `auth.token_invalid`，与实现/spec 对齐。
12. `docs/mcp.md`：补全下载错误表/上限/退出码、PAT 读取/符号链接规则、`request_id` 规则、`listen_host` 限制；确认 `docs/connector*.md` 与实现一致；如改 `docs/data-governance.md` 需重跑 `bash scripts/package-skills.sh` 并记录摘要。
13. `.scratch/connector-embedded-mcp/spec.md`：授权 `request_id` 采用连接器 HTTP 规则；补 PAT 路径以 config 目录为准、符号链接策略、下载错误契约/上限、超时/取消说明；保持与实现一致（实施补充小节可）。

## 验收 / 验证

- 每个修复点有代码/测试/文档证据；不弱化既有断言。
- `cd src/connector && npm test && npm run typecheck`；`tests/connector/test-*.sh` 全部通过（含新用例）。
- `bash scripts/check-docs.sh`、`bash scripts/package-skills.sh`（若改 data-governance）、`bash scripts/package-connector.sh`。
- 受产品/文档改动影响：重跑 `bash scripts/e2e-installers.sh`、`bash scripts/e2e-offline-packages.sh`、`bash scripts/e2e.sh --with-gates`（当前 HEAD；顺序执行，不并行）；用最终结果刷新 `docs/acceptance-record.md`（包摘要/测试数/链接数/门禁结果；若只改文档/代码使构建 commit 变化，记录实际）。
- `git -c core.whitespace=cr-at-eol diff --check`；无秘密/大产物；不触碰人工验收环境；不 push/PR。
- 在 Comments 逐项对应评审发现、记录修复/接受理由、测试/门禁结果、最终包摘要/验收记录更新、遗留。

## Comments

### 实现记录（E06 代码评审修复）

分支 `e06-review-fixes`（基于 `integration/connector-embedded-mcp@512d117`），独立 worktree `tmp/worktrees/e06-review-fixes`。提交：
- `253f00c`：评审修复实现、测试与文档（包输入相关）。
- `f0b90e4`：刷新 `docs/acceptance-record.md`（不改包输入）。
- 其后题单 Comments 提交仅文字，不改包/测试/业务规则；`integration/connector-embedded-mcp` 在收尾时仍为 `512d117`（无新提交可合并）。

未改权限、审批、审计、检索、ticket 或存储业务语义；未触碰人工验收环境；未删除旧 ADR-0010 历史文件；未 push/PR。

#### A1 PAT 路径以 config 目录为准

- 新增 `src/connector/src/pat-file.ts`：`connectorPatFilePath(config, configPath?)` 从 `connector.json` 所在目录推导 `<data>/secrets/pat.txt`（无 configPath 时回退 `dirname(storage_dir)` 兼容直接调用）；`readConnectorPatFile` 为 MCP/下载共享读取器。
- `server.ts` 将 `resolve(args.configPath)` 传给 `startConnector`；`StartConnectorOptions.configPath?` → `app.ts` → `createRequestHandler`（`RequestHandlerDeps.configPath?`）→ `createMcpEndpoint`（`McpEndpointOptions.configPath?`）；`server.ts` 启动路径与直接调用兼容。
- `download.ts` `loadDownloadConfig` 按 `resolve(cwd, --config)` 的 `dirname` 计算 PAT；`mcp config`/控制入口/Windows 仍读 `<data>/secrets/pat.txt`，全入口一致。
- 测试：`helpers/stack.ts` 新增 `storageDir?` 覆盖（config 仍在 `<data>/connector.json`、PAT 仍在 `<data>/secrets/pat.txt`）；`mcp-auth-local.test.ts` 新增“自定义 storage_dir 时在 storage 父目录放诱饵 PAT，`/mcp` 仍只接受 data 目录 PAT，移除后 503”；`download.test.ts` 新增同类用例（诱饵 PAT 被忽略，真实 PAT 移除后退出 2 且不触网）；默认布局用例全部回归。`tests/connector/test-control-entry.sh` 增加非 loopback 与 PAT 符号链接用例。

#### A2 PAT 符号链接/可读性统一

- 统一策略（按建议）：**跟随符号链接，最终目标必须为可读普通文件**；内容为单个不含空白/控制字符的令牌（≤4096 字节，文件首尾可含空白/换行；原始文件 ≤8192 字节）。实现：`pat-file.ts` `statSync` + 严格 UTF-8 + `\s`/C0/C1 校验；`mcp.ts` 与 `download.ts` 共用；`connector-control.sh` `read_pat_token` 用 `-f`/`-r` + `stat -L` 文件/令牌大小与空白/控制字符校验；Windows `Invoke-McpConfig` 用 `ReadAllBytes` + 严格 UTF-8 + 字节长度 + `IsWhiteSpace`/C1 校验。
- 行为：悬空链接、指向目录、不可读、为空、内部空白/控制字符、非法 UTF-8、令牌超长 → `/mcp` `503 service.unavailable`，`mcp config`/`download` 退出 2；指向可读普通文件的符号链接可用，轮换经链接目标即时生效。
- 测试：`mcp-auth-local.test.ts`（符号链接可用/轮换/悬空/目录/内部空白/不可读，root 下跳过不可读子例）；`download.test.ts`（同类 + 不可读，root 下跳过）；`test-control-entry.sh`（符号链接可用、悬空/目录拒绝）；`test-windows-files.sh` / `test-control-entry.sh` 静态断言严格读取。`setup` 写出的 `secrets/pat.txt` 符合规则（沿用现有测试与实栈验证）。
- 说明：此前 MCP 读取器接受含内部空白的 PAT 文件（但因 Bearer 不能含空白而必然 401），现统一为 503；属一致性修正，不影响合法 PAT。

#### A3 `mcp-center.ts` 总超时与取消

- 总超时：移除 `req.setTimeout`（socket 空闲）；改为请求创建即启动 15 秒 deadline 定时器，覆盖连接/等待/响应读取；超时 `destroy` 请求、清理定时器并拒绝 `CenterUnreachableError` → 工具 `mcp.center_unreachable`，慢滴流不会续命；`res.on('close')`/`req.on('close')` 对未完成响应快速失败。
- 取消：`McpCenterClient.post(..., signal?: AbortSignal)`；`mcp.ts` 为每个 `/mcp` 请求创建 `AbortController`，监听 `res.close`/`req.aborted`（仅未写完响应时中止）；`mcp-tools.ts` 的 `ToolCallContext.signal` 传入所有中心调用（search/detail/auth me/grants create）；中止后不写 JSON-RPC 响应（发送函数对已销毁/已结束响应防护），只记录 `mcp tool call` 安全元数据；`notifications/cancelled` 仍按契约接受并忽略。
- 测试：新增 `src/connector/test/mcp-center.test.ts`（3 用例）：慢滴流总 deadline（300ms 配置，75ms 分块，旧空闲超时不会触发）+ 工具错误映射；预中止与 `AbortSignal` 取消；真实 MCP 客户端断连 → 中心请求在途被取消、端点仍可 `ping`、日志无 PAT/查询值。既有 `mcp-tools` 不可达用例回归。

#### A4 Windows `mcp config` CA 可读性

- `connector.ps1` `Invoke-McpConfig`：`ca_file` 改为仅在 `ReadAllText` 成功后才赋值；读取失败时 `ca_file=null`、`ca_fingerprint=null`；可读但非 PEM 时保留 `ca_file`、指纹为 `null`（与 Linux/文档一致）。
- 静态断言：`test-windows-files.sh` 与 `test-control-entry.sh` 增加正则/包含检查（读取成功后才设置 `$caFile`，catch 回落 `$null`）。

#### A5 `listen_host` 非 loopback 提示

- Linux `scripts/connector-control.sh`：`print_help_mcp` 增加“`listen_host` 必须覆盖 loopback（`0.0.0.0`/`::`/`127.0.0.1`/`::1`/`localhost`）”说明；`cmd_mcp` 解析 `listen_host`，非覆盖时 stderr 输出中文提示并把说明追加到 `instructions`，stdout JSON 字段/顺序不变（仍为 9 字段）。
- Linux/Windows 全局 CLI `help mcp`、Windows `connector.ps1` `mcp` 帮助与 `Invoke-McpConfig` 同步（Windows 非 loopback 亦 stderr + instructions）；`info`/`PATH` 等未改。
- 测试：`test-control-entry.sh` 非 loopback 场景（JSON 仍合法/字段不变、stderr 提示、instructions 标明、人读 stderr）；`test-global-cli.sh` 帮助断言；`test-windows-files.sh` / `test-control-entry.sh` Windows 静态断言。

#### A6 下载 CLI 错误码与 1 GiB 上限契约

- 保留现有错误码命名（减少全链路变更）：`download.target_exists`/`download.target_is_directory`/`download.target_not_regular`/`download.write_failed`；`mcp.download_too_large`（1 GiB = 1,073,741,824 字节，`Content-Length` 或实际字节）、`mcp.download_incomplete`、`mcp.download_hash_mismatch`、`mcp.download_write_failed`；`mcp.center_unreachable`/`mcp.center_invalid_response`、`mcp.connector_unreachable`/`mcp.connector_invalid_response`；中心/连接器 problem 码透传（如 `resource.not_found`）。退出码 0/1/2 保持。
- `spec/errors.md` 新增 §3.2“CLI 下载本地错误码与限制”：分类、触发条件、1 GiB 上限、退出码，明确 `spec/mcp/errors.json` 仍只含 `/mcp` 端点/工具码；`docs/mcp.md` 第 7 节补齐全部实际码（含 `download.write_failed`、`mcp.download_too_large`、`mcp.download_write_failed`、`mcp.center_*` 等）、1 GiB 上限、输出/错误格式与退出码；`docs/connector.md` 交叉引用；`.scratch/connector-embedded-mcp/spec.md` 补下载错误契约/上限。
- 测试：`download.test.ts` 新增 `download.target_not_regular`（FIFO）、`download.write_failed`（不可读父目录）、`mcp.download_write_failed`（只读父目录）用例；既有 `mcp.download_too_large`（超限 `Content-Length`）、`mcp.download_incomplete`、`mcp.download_hash_mismatch`、`download.target_*` 回归。未构造真实 >1 GiB 流式响应（记录于未覆盖项）。

#### A7 `request_id` 语义（采用连接器规则）

- 结论：采用连接器 HTTP 规则，不改回 UUID v4：合法 `X-Request-Id`（`^[A-Za-z0-9_.-]{1,128}$`）回显，否则生成 `req_<32hex>`；响应头、连接器日志、工具结果与中心请求关联使用该 ID；中心 problem/响应头合法 `request_id` 可覆盖工具结果（`request_access` 传给 `/grants/create`），传输头保持传输 ID。
- 文档授权/明确：`.scratch/connector-embedded-mcp/spec.md` 第 7 节新增“实施补充与授权变更”，并修正 §3.1 中“与旧契约保持一致”的表述；`spec/mcp/README.md` §4.3/§5.1/§5.3/§9 明确规则与示例中 UUID 为客户端合法值；`docs/mcp.md` §5、§6.4 明确传输/工具结果/中心覆盖关系；`spec/mcp/examples` 中 UUID 形式均为合法 `X-Request-Id`，无需改值。
- 测试：既有 `mcp-protocol.test.ts`“request ids follow connector X-Request-Id rules…”覆盖合法回显/非法忽略生成 `req_`/中心透传与响应头一致；`mcp-auth-local.test.ts` 日志用例覆盖非法注入被替换；本次新增用例未弱化断言。

#### A8 未使用/重复代码

- `connector-control.sh`：删除只写不读的 `DOWNLOAD_OUT_RAW`；`container_ingest_needs_chown` 改名 `container_task_needs_chown` 并在 ingest/download 两处复用（测试无旧名引用）。
- 删除未使用符号：`MCP_LOCAL_TOOL_CODES`（`mcp-contract.ts`）、`toolFailureUnreachable`（`mcp-center.ts`）、`IngestService.isLocked`（`ingest.ts`）；删除前全仓 grep 确认仅定义处出现、无测试/调用。
- `download.ts` 复用：删除本地 `sanitizeMessage`（改用 `mcp-contract.sanitizeMessage`）；删除重复 problem 解析，改为 `toMcpResponse` + `mcp-center.parseCenterProblem`/`preferredRequestId`，保留原 `defaultTitle` 回退与消息语义；删除不再使用的 `isProblemCode` import 与 `MAX_PAT_FILE_BYTES`。
- 跨语言（TS/shell/PowerShell）参数与 PAT 校验重复**保留**：容器形态的 `mcp config`/预检必须离线运行且不依赖宿主机 Node，Windows 模板必须独立运行 PowerShell；引入共享运行时不可行。三者由同一契约与测试（`test-control-entry.sh`、`test-global-cli.sh`、`test-windows-files.sh`、`mcp-auth-local.test.ts`、`download.test.ts`）约束一致性。

#### B9-B13 文档与契约一致性

- `docs/data-governance.md`：`§8.1` 删除跨进程锁/共享 `storage_dir` 旧描述，改为常驻 serve 进程内项目锁、不写入 `storage/locks`、容器经 serve 本地 API；已重跑 `package-skills.sh`（hash 变化见下）。
- `spec/mcp/README.md`：§4.1 修正“仅支持现代修订的客户端”症状（缺少/不支持版本头 400 `-32602`、未知方法 `-32601`、服务端无状态不强制先 initialize）；§3.2 PAT 路径/符号链接/可读性；§4.3 断连取消；§4.6 总超时；§5.1/§5.3 request_id 与示例说明；§9 校验点同步。`spec/versioning.md`：节号改为 `4.1、4.4` 与 `4.2、8`。
- `docs/connector.md`：§4.5/§4.6 错误映射对齐（缺失/空白 `Authorization` → `auth.login_required`；非 Bearer/格式错误或 PAT 不匹配 → `auth.token_invalid`）；PAT 路径改为 config 目录并写清符号链接规则；§4.6 补 request_id 与总超时/取消说明；§2 补充 PAT 规则。
- `docs/mcp.md`：§1/§2 PAT 路径与符号链接/可读性；§3 listen_host 提示与 instructions；§5 request_id；§6.4 request_id 与 15 秒总超时/断连取消；§7 下载流程 PAT 规则、1 GiB 上限、输出/错误格式、退出码与完整错误表、`spec/errors.md` 引用；§8/§9 同步。
- 其他最小同步：`docs/connector-setup.md`（PAT 位置/符号链接）、`docs/connector-container.md`（非 loopback 提示）、`docs/windows-connector-acceptance.md`（CA 不可读、PAT 符号链接、listen_host 提示）、`docs/adr/0013-...md`（PAT 规则同步）、`tests/connector/README.md`（新测试与覆盖）、`.scratch/connector-embedded-mcp/spec.md`（§7 实施补充）。
- `spec/mcp/errors.json` 未增删下载码（保持仅 MCP 端点/工具码）；`docs/mcp.md` 下载错误表与实现逐项核对。

#### 测试与门禁结果（验收基线 `253f00c`）

| 命令 | 结果 |
| --- | --- |
| `cd src/connector && npm test` | 247 tests / 247 pass（新增 `mcp-center.test.ts` 3 用例；PAT/下载/控制入口/Windows 新断言） |
| `cd src/connector && npm run typecheck` | 通过 |
| `bash tests/connector/test-control-entry.sh` | 763 passed，0 failed |
| `bash tests/connector/test-global-cli.sh` | pass: 760，fail: 0 |
| `bash tests/connector/test-container-install.sh` | pass: 497，fail: 0 |
| `bash tests/connector/test-standalone-install.sh` | pass: 344，fail: 0 |
| `bash tests/connector/test-windows-files.sh` | 109 passed，0 failed |
| `bash tests/connector/test-skill-package.sh` | 通过 |
| `bash scripts/check-docs.sh` | OK（79 Markdown / 784 相对链接；README 87/120、AGENTS 100/180） |
| `bash scripts/package-skills.sh` | 9 文件、53,080 字节、sha256 `24a3ae2b3fb7c272a73292de601a2ff6fcad20fa9b1468ce105ca48d57289f21` |
| `bash scripts/package-connector.sh` | `verify: PASS`（Linux full-smoke + Windows 结构；Windows 原生 SKIPPED） |
| `bash scripts/e2e-installers.sh` | 0；27/27；验证 66.1s；133 目标 / 16 已知秘密 / 5 类兜底 → 0 命中；使用连接器包 `859ae656…`/`108b8776…`、中心发布包 `d0256fdd…` |
| `bash scripts/e2e-offline-packages.sh --rebuild` | 0；约 177s；非 loopback `172.27.152.155 → 403`；ingest/MCP/config/download/升级/重装/卸载通过；65 目标（`mcp config` 7 目标仅 PAT 例外）/15 已知秘密/5 类兜底 → 0 命中；9153/9654 空闲 |
| `bash scripts/e2e.sh --with-gates` | 0；约 276s；全绿：reset 2s、dev-up 15s、backend 60/60（49s）、connector-package+smoke 23s、web 80s、log-scan 0、docs 0、go-test 72s、contract-check 22s、embedding 3s、web-check 7s |
| `git -c core.whitespace=cr-at-eol diff --check` | 通过 |
| 文档提交 `f0b90e4` 上复跑 | `e2e-installers.sh --no-build` 27/27（验证 57.2s，复用最终连接器包 `7aa2fab3…`/`97fd3672…` 与中心包 `954e8a02…`；133 目标 0 命中；无残留且栈健康）；`npm test` 247/247；typecheck；`check-docs` OK；`diff --check` 通过 |

#### 最终与中间包摘要

- 连接器 Linux 独立包（最终，`e2e.sh` 重建）：41 文件、44,122,853 字节、sha256 `7aa2fab374b39949cd0d4caf9644adb2f129c19d3279ec3a5aa922b60e46a02c`、commit `253f00c`；先前构建 `859ae656…` 已用于 `e2e-installers` 27/27。
- 连接器 Windows 包（最终）：49 文件、33,413,773 字节、sha256 `97fd367221abde86f92083831b8cf4245c78d08b7ba7b58ddfd0c41ebe03cce4`；仅结构/哈希/条目/静态检查，原生 SKIPPED（先前构建 `108b8776…`）。
- 中心源码发布包：346 文件、6,008,102 字节、sha256 `954e8a02a132b9e2dbdfe954cc52a3122f4fc136f2fe7b11d91acc693bddd141`、commit `253f00c`（`e2e-installers` 现场构建 `d0256fdd…`）。
- 中心离线包：10 文件、390,970,578 字节、sha256 `ce94f0cd7902761ae3c672ecfdb084c37fcabf6919267bb091dd4fc49d22ec54`；`center_tar_sha256=65e2c1ad…`、`embedding_tar_sha256=333c0bd0…`。
- 连接器容器离线包：11 文件、70,628,753 字节、sha256 `2b556f884543ba8fc3cdf103c57b84dbcaab3ee01e4aba9dae67fb94ba00bd29`；`image_tar_sha256=8efc0cc9…`；commit `253f00c`。
- SKILL：9 文件、53,080 字节、sha256 `24a3ae2b3fb7c272a73292de601a2ff6fcad20fa9b1468ce105ca48d57289f21`。

#### 验收记录

- `docs/acceptance-record.md` 已按最终 HEAD 结果刷新：验收基线 `253f00c`，时间窗 17:18–17:29；测试数、shell 计数、check-docs 79/784、包文件数/大小/sha256、e2e 结果与最终 HEAD 复跑均已记录；未完成项保留 Windows 实机、系统信任 root、L5、真实多机/NAT 等，**不**把远端 MCP/远端文件系统/远端下载列为待办；旧独立 MCP 退役表述保留。

#### 遗留/未覆盖与说明

- Windows 原生实机（安装/升级/托盘/PATH/指针 ACL/卸载、本地 `/mcp`/`mcp config`/`download`、CA 不可读回落、`listen_host` 提示、PAT 符号链接）仅静态/单测覆盖；系统信任成功路径仍需 root/免密 sudo 环境。
- 1 GiB 下载上限：流式累计超限分支由实现保证并以超限 `Content-Length` 用例覆盖，未构造真实 >1 GiB 响应；`mcp.download_write_failed` 以只读目录用例覆盖，未覆盖磁盘写满。
- 慢滴流总超时、断连取消、PAT 符号链接/自定义 storage_dir 由连接器单测覆盖，未在真实安装栈逐项重复；实栈覆盖 PAT 缺失/轮换、MCP 三工具、download、mcp config、容器 ingest 等既有链路。
- `e2e-installers` 独立包 `listen_host=127.0.0.1` 无法构造真实非 loopback 连接；非 loopback `403` 由离线容器包与单测覆盖；`listen_host` 提示由控制入口/CLI/Windows 静态测试覆盖。
- 未重跑语义召回冻结门禁/公开集评测（本轮未改检索规则）；未触碰人工验收环境；未 push/PR；worktree 保留（`tmp/worktrees/e06-review-fixes`）。

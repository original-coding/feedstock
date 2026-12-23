Status: ready-for-agent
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

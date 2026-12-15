# T07 集成加固：跨系统联调、E2E 修复与代码评审修复

> Status: done
> Blocked by: 02, 03, 04, 05, 06, 08, 09
> Branch: `t07-integration-fixes`（worktree `.worktrees/07-integration-fixes`，从**集成分支当前 tip**（全部实现已合入）创建）
> 写入范围：按发现的问题定位；优先修复 E2E/Web/契约/日志扫描暴露的跨系统缺陷；可修改 `src/`、`web/`、`scripts/`、`docker/`、`tests/`、`docs/` 中必要处；不改 `docs/current.md`、ADR（除非 lead 确认）。
> 说明：本 ticket 在 T05/T06/T03/T02/T08/T09 都合入并完成首次集成后由 lead 启动；具体清单以集成运行的失败项与 `code-review` 发现为准（启动时 lead 会补充/更新本文件）。

## 背景

- 首次集成运行 `scripts/e2e.sh`、`scripts/contract-check.sh`、Go/连接器/embedding 测试、Web 测试；记录失败项。
- 运行 `code-review`（Standards + Spec）对 `integration/mvp-v1` 相对 `main` 的改动做评审；把评审发现与集成失败合并成修复清单。

## 交付物

1. 修复集成失败：后端 E2E、Web Playwright、契约校验、连接器/embedding 测试、日志敏感扫描全部通过。
2. 修复 `code-review` 发现的问题（Standards 与 Spec；若评审指出实现与 `docs/current.md`/ADR/spec 不符，按上游修正；若指出契约缺口，先通知 lead）。
3. 回归：相关测试通过；全量 `scripts/e2e.sh`、`scripts/contract-check.sh` 通过；必要的文档同步（行为变化写 `docs/`）。
4. Comments：修复清单（问题 → 改动 → 验证），最终测试输出摘要，剩余风险/未完成项。

## 验收

- `scripts/e2e.sh`、`scripts/contract-check.sh`、`go test ./...`、连接器测试、embedding 测试、Web 构建全绿；评审问题关闭或有明确记录。
- 不引入范围外功能；不泄露秘密；不破坏已通过的行为。

## 完成后

- 更新 ticket `Status: done`；通知 lead 做验收记录与最终集成检查。

## 启动时修复清单（lead 依据 code-review 与集成结果补充，2026-12-15）

> 已完成基线：T01–T06、T08、T09 全部合入（`integration/mvp-v1` = `6f71b7d`）；`scripts/e2e.sh --with-gates` 全绿（后端 59/59、Web 15/15、日志扫描 0 命中、Go 60 tests、contract-check、embedding 74、web 65）。以下是 code-review（Standards/Spec 两轴）与遗留风险中需要修复/同步的条目；修复后必须回归全量。

### A. 规格/安全合规（必须修复 + 测试 + 文档）

1. **hidden 资源原文访问（Spec 3）**：`docs/current.md:60` 规定 hidden 对任何密级都阻断非所有者访问和取数，管理员仅可查看描述符。现状 `policy.CanSeeFile` 对 admin 恒 true，`CanFetchRaw` 因此允许 admin 对 hidden L1 取数（甚至 hidden L2 持授权时）。修复：`CanFetchRaw` 对非 owner 一律拒绝项目或文件 hidden（含 admin、含持有效授权者）；owner 仍可。`FileAccessStatus`/`AccessSummary` 对“可见但不可取（hidden 非 owner）”不得给出 `direct/granted`（返回 `requestable`）；admin 仍可在详情/检索看到 hidden 描述符。更新 `src/core/policy` 测试、`tests/center` 相关断言、`docs/catalog-search.md`，并检查 E2E/Web 是否有依赖。
2. **文件级 manage_grants 不能修改文件摘要（Spec 2）**：`docs/current.md:101,163`：文件级 manage_grants 只能管理该文件授权，仅项目级管理权可更新内容。修复 `policy.CanUpdateFile`：仅 owner/admin 或有效**项目级** manage_grants；文件级 manage_grants 不可 patch 文件摘要（也不可出现于可编辑 UI）。更新 policy/catalog 测试、`web/src/lib/permissions.ts` 与 `web/test/permissions.test.ts`、`docs/catalog-search.md`、`docs/web.md`、notes 3.8（改正原实现约定）。
3. **混合密级项目不能用项目级 view/fetch_raw 一笔覆盖（Spec 4）**：`docs/current.md:159-160`：批量 view/fetch_raw 只能同密级文件，混合密级项目需按密级拆成多笔；仅项目级 manage_grants 不受限。修复 `grants.Create`：当 `action` 为 `view` 或 `fetch_raw` 且 `resources` 含 `project` 时，若该项目存在多种 classification（按项目下文件集合判断），返回 `422 validation.failed`（field `resources`，可复用/新增 reason `mixed_classification`）；项目文件全同密级时允许（fetch_raw 仍需 L2；view 任意统一密级）。`manage_grants` 保持按 `project_max_classification` 审批、不受限。更新 `grants_create_test.go`（原“L2 项目含 L1 文件可建项目级 fetch_raw”用例改为拒绝或改用全 L2 项目正例）、E2E 相关断言、Web 主动授权提示/预校验（若合适）、`docs/`。
4. **改密后当前会话结束（Spec 5）**：`spec/auth.md:43`：登录会话在改密时结束。修复 `auth.ChangePassword`：撤销**全部** session（含当前）与全部 refresh token，并清除 `feedstock_session`/`feedstock_refresh` cookie（Set-Cookie 过期）；不再保留当前 session。PAT 维持现状（不改密撤销 PAT）。Web：改密成功后用 `username + new_password` 重新 `POST /auth/login` 建立新 session，再继续 PKCE（强制改密场景）或回到应用（账号页改密）；若重新登录失败则跳 `/login`。更新 `tests/center` auth 测试（原“当前会话保留”改为撤销 + 新登录）、E2E 1.4（改为当前/其他会话均失效、旧密码失效、新密码可登录）、Web 单测与 `01-auth.spec.cjs`（若逻辑变化）、`docs/web.md`、notes 3.8。确保改密后旧 session 不能 `/oauth/authorize`、`/auth/me`、取数等。
5. **审批自由文本不得进入审计 reason（Standards 硬违规）**：`grants.Approve/Reject` 的请求 `reason` 只存入授权记录 `decision_reason`（或丢弃），审计 `reason` 使用机器可读码（approve → `ok`/`approved`，reject → `rejected`）；不得把用户自由文本写入 `audit_events.reason`。更新 `grants_state_test.go`（改断言）与 E2E（若有 reason 断言；`backend.py` 中 reject reason 传“验收拒绝”但应只验证状态/审计存在，不验证自由文本）。检查其它审计 reason 无自由文本。

### B. 工程/可移植性（必须）

6. **`tmp/sdk-gen` 干扰 `go test ./...`**：`src/sdk/scripts/gen.mjs` 临时目录改到 `tmp/.sdk-gen`（Go 工具忽略点目录）；同步 `scripts/contract-check.sh`、`src/sdk/README.md`、`scripts/e2e.sh` 中相关清理/引用；`scripts/contract-check.sh` 的 `ENV_SH` 优先使用 `$ROOT/tmp/toolchain/env.sh` 再回退默认路径。验证：先跑 `bash scripts/contract-check.sh` 再跑 `go test ./...` 不因 tmp 失败。
7. **Web 测试回退路径去绝对路径**：`tests/web/run.sh`、`tests/web/global-setup.cjs` 中去掉硬编码 `/home/lightning/work/feedstock/.worktrees`；改为从脚本/仓库根相对查找 `.worktrees/*/tmp/e2e/e2e-state.json`（或 `E2E_STATE` 优先），保证 worktree 与主工作区可移植。运行方式不变，文档同步（`docs/web.md`/`docs/deployment.md`）。
8. **低风险清理（可选，若时间允许）**：统一 `audit` actor fallback（`system/auth` vs `system/system`）与重复 logger/helper（避免行为变化）；`ingest/service.go` 死变量 `retErr`；未使用 helper 仅在确认无引用时清理。**不要**做高风险重构（`tests/e2e/backend.py`、`ManagePage.tsx` 拆分等不在本次范围）。

### C. 回归与证据

- 更新 ticket `Status: in-progress` 开始，完成后 `Status: done` + Comments（逐条修复说明、文件、测试与全量 E2E 结果、遗留）。
- 必跑：`PG_PORT=55433 bash tests/center/run.sh -count=1 ./...`（或 55439 等空闲端口）、`go vet ./...`、`gofmt -l src tests`、`bash scripts/contract-check.sh`、`cd src/connector && npm test`、`cd src/embedding && uv run pytest -q`、`cd web && npm run check`、`bash tests/web/run.sh`（需栈/state）、最终 `bash scripts/e2e.sh --with-gates`。
- 更新相关 docs（`docs/catalog-search.md`、`docs/web.md`、`docs/deployment.md` 如有）与 `.scratch/mvp-v1/notes/implementation.md` 中与上述规则冲突的实现约定。
- 不修改 `docs/current.md`、ADR、`spec/`（除非发现契约事实错误并先报告 lead；本次预计无需改 spec）。

## Comments

### 2026-12-15 T07 实现与全量回归（分支 `t07-integration-fixes`）

提交（基于 `integration/mvp-v1` = `2050bb2`）：

- `f6554b6` fix(t07): 修复 hidden 取数、文件级管理权、混合密级授权与改密会话（实现、测试、docs、notes）
- 本 ticket 状态与证据提交：分支最新 `docs(ticket)` 提交（父提交 `f6554b6`）

#### 逐条修复（问题 → 改动 → 测试/证据）

**A1 hidden 原文访问（Spec 3）**
- 问题：`CanFetchRaw` 允许 admin 对 hidden L1 取数、非 owner 持授权可对 hidden L2 取数；`FileAccessStatus` 对 hidden 非 owner 给出 `direct`/`granted`。
- 改动：`src/core/policy/policy.go`（新增 `hiddenForNonOwner`；`CanFetchRaw` 非 owner hidden 一律拒绝；`FileAccessStatus` hidden 非 owner 返回 `requestable`，`AccessSummary` 随之修正）；`src/core/tickets/tickets.go`、`redeem.go`（hidden 非 owner 的 deny 审计 reason 明确为 `hidden`）；`src/core/policy/README.md`、`docs/catalog-search.md`、`docs/web.md`、`notes/implementation.md` 同步。
- 测试：`src/core/policy/policy_test.go`（admin hidden L1/L2、admin 持授权、非 owner 持授权、hidden/absent 矩阵）、`tests/center/policy_integration_test.go`（新增 admin 对 hidden 文件持有效 fetch_raw 的 seed 断言、admin hidden L1 状态）、`tests/center/catalog_test.go`（admin hidden L1 `access_status=requestable`）、`tests/center/tickets_issue_test.go`（admin hidden L1 取 ticket 403 + reason `hidden`）；E2E `6.7`（admin hidden L1 403+审计、owner 200、admin 详情 `requestable`）、`7.7`（owner hidden L2 200、admin hidden L2 403）、`7.12b`（admin 持有效 fetch_raw 授权时 hidden 仍 403+新增 deny 审计；恢复 public 后授权重新生效）；Web `03-discover`（admin hidden L1 详情 `requestable`/fetch-ticket 403、owner 200）与 `web/test/format.test.ts`（服务端 `requestable` 优先于 L1 降级）。
- 证据：hidden 阻断后 owner 可正常取数；旧授权记录保留、恢复可见后重新生效。

**A2 文件级 manage_grants 不能修改文件摘要（Spec 2）**
- 问题：`CanUpdateFile` 接受文件级 `manage_grants`，可 patch 文件摘要；前端 `canEditFile` 也对文件级管理权显示编辑入口。
- 改动：`src/core/policy/policy.go`（`CanUpdateFile` 仅 owner/admin 或有效**项目级** `manage_grants`）；`web/src/lib/permissions.ts`（`canEditFile` 同规则，文件级管理权仍可管理该文件授权但不可编辑）；`src/core/policy/README.md`、`docs/catalog-search.md`、`docs/web.md`、`notes/implementation.md` 同步。
- 测试：`src/core/policy/policy_test.go`、`tests/center/policy_integration_test.go`（新增 grace 文件级经理行：manageFile=true、updateFile=false）、`tests/center/catalog_test.go`（文件级经理 patch 摘要 403 + deny 审计 + 不重嵌入 + 摘要不变；项目级经理仍可改摘要）、`web/test/permissions.test.ts`（`canEditFile` 文件级经理为 false，`canManageGrantsForResource` 仍 true）；E2E `7.11` 扩展（文件级经理可发起/撤销该文件普通授权，改摘要/改 discoverability 403，摘要与 discoverability 不变）；Web `04-manage` 扩展（bob 获文件级 manage_grants 后 P1 无项目/文件编辑入口，文件详情有授权按钮无编辑按钮，直接 API 改摘要 403）。

**A3 混合密级项目不能用项目级 view/fetch_raw 一笔覆盖（Spec 4）**
- 问题：项目资源按 `project_max_classification` 参与同密级校验，含 L1/L2 文件的混合项目可用一个项目资源建 `view`/`fetch_raw`。
- 改动：`src/core/grants/create.go`、`grants.go`（`projectMixedClassification`：取项目下文件记录集合（含已移出快照但保留的记录）并入 `project_max_classification`，集合 >1 即混合；`view`/`fetch_raw` 含项目资源时返回 `422 validation.failed`，field `resources`，审计 reason `mixed_classification`；`manage_grants` 不受限）；`notes/implementation.md`、`docs/web.md` 同步（Web 不新增预校验，弹窗展示服务端 422 字段消息）。
- 测试：`tests/center/grants_create_test.go`（新增全 L2 的 `uniform` 项目作正例；项目级 fetch_raw/view 正例改用 uniform；新增混合项目单独作为项目资源的 view/fetch_raw 均 422 + 审计；原“alpha 项目+文件”混合用例保留；混合项目 manage_grants 仍 pending）；`tests/center/grants_state_test.go`（项目级 fetch_raw 用例改用 uniform）；E2E `7.10` 新增混合密级项目 `运营周会` 项目级 view/fetch_raw 422 + `grant.create` deny(`mixed_classification`) 审计断言；`6.7` 的全 L1 `研发知识库` 项目级 view 正例继续通过。

**A4 改密后当前会话结束（Spec 5）**
- 问题：`ChangePassword` 保留当前 session，只撤销其他 session；Web 改密后复用旧 session 走 PKCE；E2E/Go 测试断言旧语义。
- 改动：`src/core/auth/service.go`（`revokeAllSessions` 撤销全部会话，含当前；`ChangePassword` 去掉保留参数；全部 refresh 仍撤销；PAT 不撤销）、`oauth.go`（停用联调同步）；`src/surfaces/http/auth_routes.go`（成功后清除 `feedstock_session`/`feedstock_refresh` cookie）；`web/src/auth/AuthProvider.tsx`（改密成功后用 `username + new_password` 重新 `POST /auth/login`，成功再继续 PKCE；失败清本地态、提示并回 `/login`）、`web/src/lib/api.ts`、`web/src/pages/ChangePasswordPage.tsx`；`docs/web.md`、`docs/deployment.md`、`notes/implementation.md` 同步。
- 测试：`tests/center/auth_test.go`（bootstrap 改密后 cookie 清除、旧会话 `/auth/me`/`/oauth/authorize`/`fetch-ticket` 均 401、新密码重新登录后可 OAuth；重置后改密流程；`TestChangePasswordRevokesAllSessionsAndRefresh` 覆盖当前+其他会话、refresh、旧会话三端点、重新登录）；`tests/center/harness_test.go` 仅调整 `AdminClient`：改密后用新密码重新登录再走 OAuth（配合新语义，未改 harness 其它能力）；E2E `1.4` 改为当前/其他会话均失效、两 cookie 清除、旧会话 `/auth/me`/`/oauth/authorize`/取数均 401、旧密码失效、新密码登录；`1.7` 对 alice/bob/charlie 同样校验旧会话失效与 cookie 清除；Web `01-auth` 强制改密流程在新“改密→自动重新登录→PKCE”下 15/15 通过。

**A5 审批自由文本不得进入审计 reason（Standards 硬违规）**
- 问题：`grants.Approve/Reject` 将请求 `reason` 原样写入 `audit_events.reason`。
- 改动：新增迁移 `src/core/migrations/0002_grant_decision_reason.sql`（`grants.decision_reason text`，内部字段，不改 API/字段/错误码）；`src/core/grants/state.go`（approve/reject 将校验且 trim 后的请求 reason 写入 `decision_reason`（空为 NULL）；审计 reason 固定 `ok`（approve）/`rejected`（reject））；移除不再使用的 `reasonOr`；`notes/implementation.md`、`docs/web.md`、`docs/deployment.md` 同步。
- 测试：`tests/center/grants_state_test.go`（拒绝的 `not needed` 与批准的 `approved by owner` 写入 `decision_reason`；审计 reason 为 `rejected`/`ok` 且不含自由文本；无 reason 时 `decision_reason` 为 NULL）；`tests/center/t06_helpers_test.go` 扩展 row 读取；E2E `7.12` 断言 reject 审计 reason=`rejected` 且不含“验收拒绝”。其余 `grant.*` 审计 reason 均为机器码（`ok`/`mixed_classification`/`hidden`/等，已检查）。

**B6 `tmp/sdk-gen` 干扰 `go test ./...`**
- 改动：`src/sdk/scripts/gen.mjs` 临时目录改为 `tmp/.sdk-gen`；`scripts/contract-check.sh` 的 `ENV_SH` 改为显式 `FEEDSTOCK_ENV_SH` → 当前 worktree `tmp/toolchain/env.sh` → 默认路径回退；`src/sdk/README.md`、`scripts/e2e.sh`（清理 `tmp/.sdk-gen` 并兼容清理遗留 `tmp/sdk-gen`）、`docs/deployment.md` 同步。
- 验证：`bash scripts/contract-check.sh` 通过后 `tmp/.sdk-gen` 为点目录，`go list ./...` 无 tmp 包、`go test ./src/...` 全绿；`e2e.sh --with-gates` 中 Go 测试在 contract-check 前后均通过。

**B7 Web 测试回退路径去绝对路径**
- 改动：`tests/web/helpers/env.cjs`（从 `git rev-parse --git-common-dir` 推导 `MAIN_REPO`/`WORKTREES_DIR`）、`tests/web/run.sh`（ENV_SH、state、连接器构建产物均按当前 worktree → 主工作区 → 主工作区 `.worktrees/*` 相对查找，去除硬编码 `/home/lightning/...`）、`tests/web/global-setup.cjs`（连接器回退改为主工作区相对路径）；`docs/web.md`、`docs/deployment.md` 同步。
- 验证：在 worktree 内不设 `E2E_STATE` 运行 `bash tests/web/run.sh` 自动找到本 worktree state 并通过；`grep` 确认 `tests/web/`、`scripts/`、`src/sdk/` 无硬编码工作区绝对路径（`contract-check.sh` 保留显式默认回退）。

**B8 低风险清理（部分）**
- 已完成：`src/core/ingest/service.go` 死参数 `retErr` 改为 `_ error`（删除死变量，无行为变化）。
- 未做（可选、避免行为变化）：`audit` actor fallback `system/auth` 与 `system/system` 的统一——既有 `auth_test.go` 明确断言未知用户登录失败为 `system/auth`，且属于跨模块约定；本次保留现状并记录为可选清理项。`tests/e2e/backend.py`、`ManagePage.tsx` 未做重构。

#### 最终全量回归（`bash scripts/e2e.sh --with-gates`，2026-12-15 13:02:33 CST，结论：全绿）

| 阶段 | 结果 | 耗时/证据 |
| --- | --- | --- |
| reset | OK（数据卷与 `tmp/e2e` 重置） | 2s |
| dev-up | OK（`https://localhost:8443`） | 15s |
| 后端 E2E | **60 passed / 0 failed** | 51s（`report.json`: passed=60, failed=0, duration=50.5s；新增 7.12b，共 60 例） |
| 连接器打包 + 冒烟 | OK | 14s（`feedstock-connector-linux-x86_64.tar.gz` + smoke ok） |
| Web E2E（Playwright/Chrome） | **15 passed / 0 failed / 0 skipped / 0 flaky** | 80s（`web-e2e-report.json` stats expected=15, unexpected=0） |
| 日志敏感扫描 | **0 命中**（7 个来源，8 类秘密；`logscan.json` passed=true, counts={}） | 0s |
| Go 测试门禁（`PG_PORT=55439 tests/center/run.sh -count=1 ./...`） | 全绿（`tests/center` 60 tests + `src/core/{apperr,auth,canonical,embedclient,policy}`） | 46s |
| 契约门禁（`scripts/contract-check.sh`） | 全绿：契约 210 passed、连接器 97 tests、生成物无漂移/TS/Go 编译、跨语言向量 | 18s |
| embedding（`uv run pytest -q`） | **74 passed** | 1s |
| Web check（typecheck + 单测 + build） | **66 passed**，typecheck/build 通过 | 3s |

其他单独验证：
- `go vet ./...` 通过；`gofmt -l src tests` 无输出。
- `bash scripts/contract-check.sh` 后 `go list ./...` 无 tmp 包、`go test ./src/...` 全绿（B6 验证）。
- `cd src/connector && npm test`：97 tests 全过；`cd src/embedding && uv run pytest -q`：74 passed；`cd web && npm run check`：typecheck + 66 tests + build 全过。
- 全量脚本前另有一次 12:57:41 全绿运行（同样 60/15/0 命中/各门禁）；之后仅调整 A3 混合判断为“项目全部文件记录（含已移出快照保留记录）”、E2E 用例标题，再跑 13:02:33 最终全量，二者均全绿。

#### 偏差/遗留/风险

1. **A3 判定口径**：混合密级按“项目下文件记录集合（含已移出快照但保留的文件记录）∪ `project_max_classification`”判断，而非仅当前 `present` 文件；已移出文件重新出现沿用原 `file_id` 与密级，项目级普通授权会覆盖它，故按更保守口径实现并写入 notes。
2. **A4 旧 access token**：按 `spec/auth.md` 仅撤销登录会话/refresh/清除 cookie（不维护 JWT 黑名单）；改密后旧 session 不能 `/auth/me`、`/oauth/authorize`、取数（已测），但改密前已签发的无状态 access JWT 在剩余 TTL（约 30 分钟）内仍可能有效；PAT 按约定不因改密撤销。
3. **A5 `decision_reason`**：通过新增内部迁移列保存，未暴露到 `Grant` API（不新增字段）；旧库升级时走 `0002` 迁移。
4. **A1 Web 展示**：admin 对 hidden 文件按契约得到 `access_status=requestable`，文件操作区按通用规则显示“申请访问”（服务端会以 self-grant/hidden 规则拒绝）；未做 admin 专用只读提示（不阻塞验收，属后续体验优化）。
5. **B8**：未统一 audit actor fallback（见上）；其余低风险项已完成/确认无需改动。
6. **文档**：未修改 `docs/current.md`、ADR、`spec/`；契约无变更（无新接口/字段/错误码）。`docs/web.md` 6.6 中 T08 历史实测记录保留原样（T07 起运行命令与回退路径说明已更新）。


# T07 集成加固：跨系统联调、E2E 修复与代码评审修复

> Status: ready-for-agent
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

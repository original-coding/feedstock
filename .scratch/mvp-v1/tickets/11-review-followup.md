# T11 代码评审复核遗留修复（验收证据 + 日志扫描 + 部署细节）

> Status: done
> Blocked by: 07, 10
> Branch: `t11-review-followup`（worktree `.worktrees/11-review-followup`，基于 `integration/mvp-v1` = `52b4b44`）
> 写入范围：`src/core`/`tests/center`（仅测试/必要小修）、`tests/e2e/backend.py`、`tests/e2e/logscan.py`、`tests/web`（仅如需登记秘密）、`scripts/lib.sh`、`docker/compose.yaml`、`docs/deployment.md`、`.scratch`；不改 `docs/current.md`、ADR、`spec/`。**不重写架构**：只做下列精确修补。

## 背景

首轮 code-review 与最终复核（见 T07 与最终复核报告）确认 A1–A5、B6–B7 已修复；剩余几项验收证据与运维细节需补齐，确保验收记录中的断言真实覆盖规则：

1. **失败接入保持授权不变（验收 `docs/design/acceptance.md:53,89` / `docs/current.md:92,97`）**：现有 E2E §4.8 只断言快照/文件不变，未在失败前建立有效授权并断言授权保持不变；Go `tests/center/ingest_test.go` 同类缺口。补齐：
   - E2E：在 §4.8 负向校验前为 bob 建立 `收入/周报.md`（L2）的有效 `fetch_raw` 授权（申请→alice 批准）；记录 grant_id/state/expires_at；在密级变更、空列表等失败后断言项目快照/文件/updated_at 不变、授权仍为 active 且 `expires_at` 不变、bob 仍可 `fetch-ticket` 成功（可再取数或仅 ticket 200）；测试结束撤销该授权（恢复后续用例前置状态），并更新用例标题/描述。
   - Go：为 ingest 负向（密级变更/空列表）增加“已有 active 授权保持不变”断言（seed grant → 失败接入 → 授权行/生效状态不变 → 可签发 ticket 或按 SQL 断言），可扩展既有 `tests/center/ingest_test.go` 或新增测试；避免依赖执行顺序。
2. **日志敏感扫描补强**：`tests/e2e/logscan.py`
   - 增加通用 JWT 模式（`eyJ...` 三段）作为兜底类别（如 `pattern:jwt`），不依赖已知字面量；
   - 增加 Web 阶段秘密来源：自动读取 `tmp/e2e/web-e2e-setup.json`（若存在）收集初始密码、Web 夹具文件内容（raw markers）、连接器配置中的凭据（`connector.config` JSON 的 `credential`），并把 Web 测试生成的合成密码前缀（`NewPass-`/`ResetPass-`/`BlkPass-`）作为兜底模式；可选支持 `--web-setup`/`--extra-secrets` 参数（默认路径即可）。保证现有日志扫描仍 0 命中且输出不泄露秘密；同步 `tests/e2e/logscan.py` 文档字符串与 `docs/deployment.md` 扫描说明（若有）。
3. **Compose 最小挂载**：`docker/compose.yaml` center 不再整体挂载 `../tmp/certs:/certs:ro`（会把 `ca.key`/`connector.key` 也挂进容器），改为只挂载 `ca.crt`、`center.crt`、`center.key` 到 `/certs/...`；确认 `docker compose config`、health、E2E 正常。
4. **`scripts/lib.sh` 连接器停止更安全**：`stop_e2e_connector` 的 `pgrep -f "$E2E_DIR/connector.json"` 可能误杀编辑器/tail 等；改为仅匹配连接器进程（校验 `/proc/$pid/cmdline` 含 `server.js` 且 `--config` 指向该 connector.json，或先 pidfile 再精确匹配），不误杀其他进程。
5. **部署文档/脚本修正**：
   - `docs/deployment.md:111` 示例 `CENTER_PORT=9443` 与连接器固定 9443 冲突 → 改为 `8444`（并确保 `scripts/dev-up.sh` 同类示例一致）；
   - `docs/deployment.md:352` `CLOCK_OFFSET=8d` 非法（Go duration）→ `192h`（与 :185、E2E 一致）；全文检查无其他 `8d`/冲突端口示例；
   - `tests/e2e/backend.py` 5.1 用例标题编辑残留（`省略新文件密级默认 L2? 不，显式 L1`）可顺手清理；
   - 可选：`scripts/package-connector.sh` 冒烟 PAT 结束后撤销（若简单）；`--help` 输出 `set -euo pipefail` 小瑕疵（若简单）；不强制。
6. **不做**：不重构 `backend.py`/`ManagePage.tsx`；不统一 audit actor fallback（保留现状并记录）；不新增接口/字段/错误码；不改业务规则。

## 验收

- 上述 1–5 完成；`tests/center` 全绿（含新增断言）；`bash -n scripts/*.sh`；`go vet ./...`；`gofmt -l src tests`。
- 最终必须实际运行 `bash scripts/e2e.sh --with-gates` 全绿（后端应 60 passed 或按新增用例数递增、Web 15/15、日志扫描 0 命中、Go/契约/embedding/Web 门禁）；记录结果与证据路径。
- 更新 ticket `Status: done` + `## Comments`（逐项修复、文件、测试/全量结果、遗留），提交（中文提交信息），工作树干净。

## Comments

### 2026-12-15 T11 实现与全量回归（分支 `t11-review-followup`）

提交（基于 `integration/mvp-v1` = `52b4b44`）：

- `c38f3a8` fix(t11): 补齐失败接入授权不变断言、日志扫描与部署细节
- 本 ticket 状态与证据提交：分支最新 `docs(t11)` 提交（父提交 `c38f3a8`）

#### 逐项修复（问题 → 改动 → 验证/证据）

**1) E2E §4.8 与 Go 测试：失败接入不改变既有授权（验收 `acceptance.md:53,89` / `current.md:92,97`）**
- E2E（`tests/e2e/backend.py` §4.8）：负向校验前由 bob 申请、alice 批准 `收入/周报.md`（L2）临时 `fetch_raw` 授权，记录 `grant_id`/`state=active`/`expires_at`；建立授权后先验证 bob 可签发 ticket（基线）；依次完成空列表、L3/L4、hash 不匹配、非法路径、密级变更等负向接入后断言：
  - 项目快照 hash 不变：重提当前有效清单返回 `200 status=unchanged` 且 `project_id`/`snapshot_hash` 与记录一致；
  - 项目 `updated_at`/摘要/tags、文件集合与 `content_hash`/`file_id`/密级/摘要/`updated_at` 全部不变；
  - `grants/list?state=active&resource_type=file&resource_id=<周报>` 中该授权仍为 `active`、`fetch_raw`、`expires_at` 与批准时完全一致；
  - bob 仍可 `fetch-ticket`（200，`file_id`/`file_hash` 正确，ticket 已登记进日志扫描秘密清单）；
  - `ingest.submit` deny 审计含 `empty_files` 与 `classification_change`；用例结束由 alice 撤销临时授权并断言 `state=revoked`、bob 再取 ticket 为 `403 access.denied`（恢复 7.1 等后续用例前置状态；`try/finally` 兜底清理）。
  - 更新用例标题/描述；顺带清理 5.1 标题残留（`显式 L1`）。
- Go（新增 `tests/center/ingest_grant_invariance_test.go`，真实 PG + harness）：
  - `TestIngestFailureKeepsExistingGrant` 自建用户/项目/active `fetch_raw`（`SeedGrant`），失败前基线 ticket 200；空列表（`ingest.empty_files`）与密级变更（`ingest.classification_change`）两次负向接入后断言：项目快照/摘要/`updated_at` 不变、既有 L2 文件不变、未新增文件/版本、`grants` 行（`t06GrantRow` 全字段，含 `state`/`expires_at`/`updated_at`）与 `grant_resources` 不变、`HasActiveGrant` 仍为真、bob 仍可签发绑定正确的 ticket；并断言两次 deny 审计与两次 `ticket.issue` allow。
  - 用例不依赖 T06 测试执行顺序（仅复用 `t06*` 断言辅助，自建独立数据）。
- 结果：E2E 4.8 通过（`report.json` 中 `ok=true`，199ms）；Go 新测试 PASS（`TestIngestFailureKeepsExistingGrant` 0.79s），`tests/center` 由 60 → **61** 个顶层测试。

**2) 日志敏感扫描补强（`tests/e2e/logscan.py` + `docs/deployment.md` §9）**
- 兜底模式：`pattern:fspat`/`fsc`/`fst` 之外新增 `pattern:jwt`（`eyJ...` 三段通用 JWT，不依赖已知字面量）与 `pattern:webpass`（`NewPass-`/`ResetPass-`/`BlkPass-` 合成密码前缀）；`format_report`/`CATEGORY_LABELS` 补充对应类别标签。
- Web 夹具来源：自动读取 `tmp/e2e/web-e2e-setup.json` 与 `.browser-tmp/out/web-e2e-setup.json`（实际 Web 写入路径；按顺序合并，存在才读），提取测试用户初始密码、Web 夹具文件整段内容与含 `runId` 的正文行（raw markers）、`connector.config` JSON 的 `credential`（相对路径按仓库根解析）；支持 `--web-setup` 与 `--extra-secrets` 显式指定并校验缺失/非法文件。
- 输出仍只含类别/命中数/字面量条数，不输出秘密值；`logscan.json` 新增 `patterns_scanned`、`secret_counts`、`secret_sources`、`web_setup_loaded`（均为计数/来源元数据）。
- 自测：构造命中样例验证 5 类兜底模式 + Web setup 的密码/raw/凭据均命中且 stdout/JSON 无秘密值；清洁样例 0 命中（`tests/e2e/logscan.py` 退出码 0/1 正确）。
- 全量扫描结果：7 个来源（`compose_logs`、`connector_log`、`backend.log`、`web.log`、`package.log`、`smoke-connector.log`、`test-connector.log`）、**88 条已知秘密字面量（8 类）+ 5 类兜底模式**，`secret_sources=["scan_secrets","web_setup"]`、`web_setup_loaded=true`，**0 命中**；后端 11.1 内部扫描（compose+连接器）亦 0 命中。
- 文档：`docs/deployment.md` §8.2、§9 同步扫描来源/类别/兜底模式与 `--web-setup`/`--extra-secrets`。

**3) Compose 最小证书挂载（`docker/compose.yaml`）**
- center 卷由 `../tmp/certs:/certs:ro` 改为仅 `ca.crt`、`center.crt`、`center.key` 三个只读文件挂载到 `/certs/`；注释与 `docs/deployment.md` §4 服务表同步。
- 验证：`docker compose config` 通过；全量 E2E 后 `docker compose exec center ls -1 /certs` 仅 `ca.crt`/`center.crt`/`center.key`（`ca.key`、`connector.key` 不存在），center 健康（`healthy`）。

**4) `scripts/lib.sh` 连接器停止更安全**
- 新增 `is_e2e_connector_pid`：读取 `/proc/<pid>/cmdline`，要求 argv 含 `server.js`/`*/server.js` 且 `--config`（或 `--config=...`）指向 `$E2E_DIR/connector.json`（相对路径按 `/proc/<pid>/cwd` 解析后 `readlink -f` 比对）；pidfile 路径与 `/proc` 兜底扫描均先校验；不匹配则跳过并告警，避免误杀编辑器/`tail -f`/`sh -c '...connector.json...'` 及 pid 复用。
- 验证：本 worktree 启动真实形态占位连接器 + `tail -f tmp/e2e/connector.json` + `sh -c 'sleep 30 # ...connector.json'` 三进程，调用 `stop_e2e_connector` 后仅连接器退出，`tail`/`sh` 均存活。

**5) 文档/脚本修正与可选小项**
- `docs/deployment.md:111`：`CENTER_PORT=9443` → `CENTER_PORT=8444`（并注明连接器固定 9443）；`scripts/dev-up.sh` 注释同步。
- `docs/deployment.md:352`：`CLOCK_OFFSET=8d`（非法 Go duration）→ `CLOCK_OFFSET=192h`；全文复查无其他 `8d`/冲突端口示例。
- `docs/deployment.md` 同步 `/certs` 最小挂载、日志扫描说明、4.8 覆盖描述、9443 占用排查（精确匹配说明）。
- `tests/e2e/backend.py` 5.1 标题残留清理。
- 可选小项（已做）：7 个脚本的 `usage()` 由固定行号 `sed` 改为只输出 shebang 后的连续注释块，`--help` 不再混入 `set -euo pipefail`（`dev-up/dev-down/e2e/e2e-backend/gen-certs/package-connector/test-db`）。
- 可选小项（未做）：`scripts/package-connector.sh` 冒烟临时 PAT 结束后撤销——`mint_pat.py` 只向 stdout 输出 PAT、不返回 `pat_id`，需改其输出契约；非本次必须，未纳入以免扩大范围。

#### 最终全量回归（`bash scripts/e2e.sh --with-gates`，2026-12-15 13:28:48 CST，结论：全绿）

| 阶段 | 结果 | 耗时/证据 |
| --- | --- | --- |
| reset | OK（数据卷与 `tmp/e2e` 重置） | 1s（`tmp/e2e-run/reset.log`） |
| dev-up | OK（`https://localhost:8443` healthy） | 10s（`tmp/e2e-run/dev-up.log`） |
| 后端 E2E | **60 passed / 0 failed**（`run_id=339ccf`，duration 47.2s；4.8 含新增授权不变断言） | 47s（`tmp/e2e-run/backend.log`、`tmp/e2e/report.json`） |
| 连接器打包 + 冒烟 | OK（`smoke: ok`） | 14s（`tmp/e2e-run/package.log`、`tmp/connector-package/`） |
| Web E2E（Playwright/Chrome） | **15 passed / 0 failed / 0 skipped / 0 flaky**（duration 76.9s） | 81s（`tmp/e2e-run/web.log`、`.browser-tmp/out/web-e2e-report.json`） |
| 日志敏感扫描 | **0 命中**（7 来源；88 条字面量/8 类 + 5 类兜底模式；`web_setup` 已合并） | 0s（`tmp/e2e-run/logscan.log`、`tmp/e2e/logscan.json`） |
| 门禁：Go 测试（`PG_PORT=55439`） | 全绿：`tests/center` **61** + `src/core` **33** = **94** 个顶层测试 | 47s（`tmp/e2e-run/go-test.log`） |
| 门禁：`contract-check.sh` | 全绿：契约 **210 passed**、连接器 **97 tests**、生成物/类型/编译/向量通过 | 17s（`tmp/e2e-run/contract-check.log`） |
| 门禁：embedding pytest | **74 passed** | 2s（`tmp/e2e-run/embedding-test.log`） |
| 门禁：Web `npm run check` | **66 tests / 66 pass**，typecheck/build 通过 | 2s（`tmp/e2e-run/web-check.log`） |

其他单独验证：
- `PG_PORT=55439 bash tests/center/run.sh -count=1 ./...` 全绿；新测试定向运行 PASS。
- `gofmt -l src tests` 无输出；`go vet ./...` 通过；`bash -n scripts/*.sh` 通过；`python3 -m py_compile tests/e2e/*.py` 通过；`python3 tests/e2e/backend.py --self-test` 通过。
- `docker compose --env-file tmp/compose.env -f docker/compose.yaml config` 通过；center 容器 `/certs` 仅 3 个文件且无 `ca.key`/`connector.key`。
- 与 T10 基线对比：后端 60、Web 15、日志扫描 0、契约 210 + 连接器 97、embedding 74、Web 66 均一致；Go 顶层测试 93 → **94**（新增 1 个断言用例）；未发现行为漂移或回归。未发现需要修改业务实现的缺陷（本次均为测试/证据/运维/文档修补）。

#### 遗留与说明

- `docs/acceptance-record.md` 未在 T11 修改（按任务分工由 lead 使用本次 T11 结果更新验收记录）。
- 可选未做项：连接器包冒烟临时 PAT 自动撤销（见上，需扩展 `mint_pat.py` 输出契约）；T07 B8 的 audit actor fallback 统一保持现状（不在本次范围）。
- 日志扫描的 Web 夹具默认读取 `tmp/e2e/web-e2e-setup.json` 与 `.browser-tmp/out/web-e2e-setup.json` 两个位置；当前 Web 测试实际写入后者，前者为 ticket 约定的兼容路径。
- 运行后工作树仅含本次提交的代码/文档/ticket 变更；`tmp/`、`.browser-tmp/`、`web/dist` 等均被 `.gitignore` 忽略。栈保留运行供人工检查（`CLOCK_OFFSET=0s`，连接器已停止）。

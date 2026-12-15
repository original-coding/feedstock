# T10 验收记录与文档收口

> Status: done
> Blocked by: 07
> Branch: `t10-acceptance-docs`（worktree `.worktrees/10-acceptance-docs`，从**集成分支当前 tip**创建）
> 写入范围：`docs/acceptance-record.md`、`README.md`（命令与入口）、`docs/design/worktrees.md`（记录实际分支/worktree 模式）、`docs/design/acceptance.md`（如需补充验收范围说明）、`docs/current.md` 不改；`AGENTS.md`（即 README）命令区更新。不改业务实现。

## 背景与指针

- 事实源：`docs/current.md`、`docs/design/acceptance.md`、`spec/`、`notes/implementation.md`、各 ticket Comments、`scripts/e2e.sh` 输出、`scripts/contract-check.sh` 输出、`code-review` 结果。
- 目标：让用户能按文档在本机复现验收，并清楚本次验收做了什么、没做什么。

## 交付物

1. `docs/acceptance-record.md`：
   - 日期/版本或提交、环境（Linux/WSL、Docker/Compose、Go/Node/Python/模型版本）、夹具标识（合成数据）、本次运行范围（全量验收）。
   - 命令与结果摘要（通过/失败数、耗时；不贴秘密/原文/凭据）。
   - 按 `docs/design/acceptance.md` 4.1 与 `docs/current.md` 章节逐项列出证据（检索、取数、越权审计、账户管理、组/矩阵、资源模型、接入、连接器、发现、授权审批、管理界面、审计、主链路、Web 关键流程、日志扫描、连接器打包）。
   - 未完成/延后项：真实业务语料验收（L5 领域验收未完成）、Windows/macOS 连接器验证、Edge 人工验收、备份恢复/登录锁定等范围外项；说明不宣称领域检索验收通过。
   - 复现步骤：`bash scripts/e2e.sh` 等。
2. `README.md`（AGENTS.md 指向它）更新“命令与验证”：
   - 本地验收：`scripts/dev-up.sh`、`scripts/e2e.sh`、`scripts/e2e-backend.sh`、`scripts/contract-check.sh`、`go test ./...`、连接器/embedding/Web 测试、`scripts/dev-down.sh`；前置环境与 `tmp/toolchain/env.sh`（若仅本机开发环境需要）说明；镜像/代理参数；文档索引（deployment/connector/embedding/web/acceptance-record）。
   - 更新“目标布局”为实际落地结构（如 `src/cmd/center`、`src/surfaces/http`、`src/embedding`、`web/`、`docker/`、`scripts/`、`tests/`）；保持与原布局一致或说明调整。
3. `docs/design/worktrees.md`：记录本次实际采用的集成分支 + 每 ticket worktree/PR-less 合并方式，清理后更新“当前已创建的 worktree”状态（不再声称 6 个系统 worktree 都在使用）；保留规则说明。
4. 如实现文档分散，补 `docs/README`/索引链接（deployment、connector、embedding、web、acceptance-record、embedding-eval）。
5. Comments：分支/提交、文档检查结果、验收记录摘要、任何例外。

## 验收

- 文档与实际命令、路径、配置一致（逐条命令可复制执行；至少由 T10 实际复跑 `scripts/e2e.sh` 或引用 T07 刚跑过的结果并确认无漂移）。
- 验收记录覆盖 `acceptance.md` 4.1 全部条目与未完成项声明。
- README 的命令区可让新环境按步骤跑起来；不包含秘密。

## 完成后

- 更新 ticket `Status: done`；lead 汇总最终交付。

## Comments

### 2026-12-15 T10 验收复跑与文档收口（分支 `t10-acceptance-docs`）

- **分支/提交**：分支 `t10-acceptance-docs`（worktree `.worktrees/10-acceptance-docs`，从集成分支 `integration/mvp-v1` = `b059c55` 创建）。文档交付提交 **`6aedad3`**（`docs(t10): 完成 MVP 验收记录、README 命令与文档收口`）；本 ticket 状态/Comments 提交紧随其后。未改实现代码、`spec/`、`docs/current.md`、ADR；工作树干净，未提交 `tmp/`、`.browser-tmp/`、`web/dist`、`node_modules`、证书/密钥、state/报告。
- **验收基线**：本次实际复跑在 `b059c55`（T01–T09 全部合入 + T07 修复）上执行；`main` 尚未合入集成分支（`main` 另有 `6195d74`、`9282c14` 文档提交），最终合入 `main` 由 lead 执行。

#### 实际复跑（不是引用旧结果）

命令：`bash scripts/e2e.sh --with-gates`（worktree 自己的 `tmp/` 与 `.browser-tmp/`；运行前 8443 由既有 `feedstock` 栈占用、9443 空闲，脚本 reset 后从干净状态启动）。

**结果：退出码 0，结论“全绿”**（2026-12-15 13:07:38–13:11:36 CST；`tmp/e2e-run/summary.log`；控制台 `tmp/t10-e2e-console.log`）。

| 阶段 | 结果 | 耗时 | 证据 |
| --- | --- | --- | --- |
| reset | OK（数据卷与 `tmp/e2e` 重置） | 2s | `tmp/e2e-run/reset.log` |
| dev-up | OK（`https://localhost:8443` healthy） | 14s | `tmp/e2e-run/dev-up.log` |
| 后端 E2E | **60 passed / 0 failed**（`run_id=547a62`，49.9s） | 52s | `tmp/e2e-run/backend.log`、`tmp/e2e/report.json` |
| 连接器打包 + 解压 + 冒烟 | OK（43,926,753 字节；sha256 `ebaf44d8…59480`；`smoke: ok`；`cli_ingest_status: unchanged`） | 14s | `tmp/e2e-run/package.log`、`tmp/connector-package/package-info.txt` |
| Web E2E（Playwright/Chrome） | **15 passed / 0 failed / 0 skipped / 0 flaky**（77.3s，6 suites，58 张截图） | 81s | `tmp/e2e-run/web.log`、`.browser-tmp/out/web-e2e-report.json`、`web-e2e-summary.txt`、`screenshots/` |
| 日志敏感扫描 | **0 命中**（7 来源、8 类秘密 + token 前缀模式） | 0s | `tmp/e2e-run/logscan.log`、`tmp/e2e/logscan.json` |
| 门禁：Go 测试（`PG_PORT=55439`） | 全绿：`tests/center` 60 + `src/core` 33 = **93 个顶层测试** | 48s | `tmp/e2e-run/go-test.log` |
| 门禁：contract-check | 全绿：契约 **210 passed**、连接器 **97 tests**、生成物无漂移/TS/Go 编译、跨语言向量 | 19s | `tmp/e2e-run/contract-check.log` |
| 门禁：embedding pytest | **74 passed**（含真实模型） | 3s | `tmp/e2e-run/embedding-test.log` |
| 门禁：Web check | typecheck + **66 tests** + build 全绿 | 4s | `tmp/e2e-run/web-check.log` |

- 与 T07/T09 历史全量（60/15/0 命中/93/210+97/74/66）数值与结论一致，**无行为漂移**（耗时、`run_id`、tar 的 sha256 因时间戳而变化属预期）。
- 额外验证 README 中“`contract-check.sh` 可先于 `go test ./...`”：单独执行 `bash scripts/contract-check.sh`（rc=0）后 `tmp/.sdk-gen` 存在，但 `go list ./...` 无 `tmp` 包、`go test ./src/core/canonical/` 通过，随后清理（`tmp/t10-contract-before-go.log`）。
- 环境：WSL2/Ubuntu 22.04.5；Docker 29.7.2 + Compose v5.5.0；Go 1.23.6；Node 22.22.2；embedding 容器 Python 3.12.16 + fastembed 0.10.0；模型 `BAAI/bge-small-zh-v1.5` / `bge-small-zh-v1.5-1`（512 维，运行期 `/healthz` 实测）；Chrome 155.0.8059.39 + Playwright 1.64.0。
- 夹具：全部合成数据（后端固定种子 admin/alice/bob/charlie/dave、`运营组`、`运营周会`/`研发知识库`/`管理员临时库`；Web 唯一前缀 `WebE2E-we2emxo8rmm92166-*` 6 个测试项目）；无真实业务语料、无真实凭据。

#### 文档交付（提交 `6aedad3`）

1. `docs/acceptance-record.md`（新增）：日期/基线与环境、夹具标识、全量范围、命令与结果表、`acceptance.md` §4.1 与 `current.md` 第 2–12 章逐项证据、T07 修复项复核（A1–A5、B6–B7、B8 部分）、复现步骤与证据位置、未完成/延后项、已知限制/契约缺口、验收结论；明确“L5 领域检索验收未完成，不宣称通过”。
2. `README.md`（`AGENTS.md` 指向它）：目标布局更新为实际落地结构（`src/cmd/center`、`src/core`、`src/surfaces/http`、`src/sdk`、`src/connector`、`src/embedding`、`web/`、`docker/`、`scripts/`、`tests/` 等）及与初始布局差异；前置环境、快速验收路径（`dev-up`/`e2e --with-gates`/`dev-down`）、分项命令（contract-check、`tests/center/run.sh`、`scripts/test-db.sh`、连接器/embedding/Web 测试、Web E2E、打包冒烟）；文档索引；范围边界；修正 `GLOSSARY.md` 不存在的表述。
3. `docs/README.md`（新增）：文档总索引（业务规则、设计与 ADR、实现与运维、验收记录、契约/测试入口）。
4. `docs/design/worktrees.md`：更新为实际模式——`integration/mvp-v1` 集成分支 + 每 ticket worktree/分支 `tNN-*`，由 lead/merger 合入；旧 6 个系统 worktree 已移除（旧分支保留 `a3d9917` 为历史）；T10 从 `b059c55` 创建；写入范围（设计期规划 + 实现期 ticket 归属）、依赖顺序、工作流、清理命令与当前状态；保留规则说明。
5. `docs/design/acceptance.md`：仅补充 §4.3 验收记录/证据入口与 L4/L5 实际范围、§6.2 门禁入口说明；未改业务规则。
6. `docs/design/README.md`（**超出 ticket 显式清单的文档同步**，非代码）：原 §5 仍称“已创建 6 个实现 worktree”，与 `worktrees.md` 冲突；改为实际 ticket worktree 模式并指向 `worktrees.md`，§6 索引补验收记录/部署手册/文档总索引。`docs/current.md`、ADR、`spec/` 未改。
7. 链接检查：本次涉及的 6 份文档相对链接 109 条全部可解析；文档中无秘密字面量（PAT/连接器凭据/ticket/密码/密钥扫描无命中）。

#### 未完成项/例外/发现

- **未完成/不宣称**：真实业务语料 L5 领域验收未完成（不宣称领域检索验收通过）；Windows/macOS 连接器、Edge 人工验收、真实 CA 浏览器信任、systemd 服务化、跨设备真实多机取数未验证；备份恢复/登录锁定/取数回执/ZIP/Range/字段级脱敏/L3-L4/MCP/检索 CLI·SKILL 等范围外；90 天 active 授权过期与 30m access/8h refresh TTL 未在真实栈用时间旅行覆盖（Go 测试覆盖）。详见 `docs/acceptance-record.md` 第 5 节。
- **契约缺口/T07 遗留**：`docs/web.md` 8.2 所列契约缺口按已知限制处理（未扩接口）；T07 A3 混合密级保守口径、A4 改密后旧 access JWT 在 TTL 内仍可能有效（PAT 不因改密撤销）、A5 `decision_reason` 内部列、A1 admin 对 hidden 显示 `requestable` 的体验项、B8 audit actor fallback 未统一，均记录于验收记录第 6 节。
- **发现的小问题（未改代码，不影响验收）**：`tests/e2e/backend.py` 用例 5.1 描述文字含编辑残留（`省略新文件密级默认 L2? 不，显式 L1`），断言正确；`scripts/package-connector.sh` 日志中 `wrapper` 标签与路径拼接显示为 `wrapper/home/...`。建议后续清理。
- **无代码缺陷**：本次复跑未发现需要修复的实现缺陷；未修改任何实现/脚本/测试。
- **清理提示**：`tmp/e2e/*`（`e2e-state.json`/`connector.json`/`scan-secrets.json`，0600）与 `.browser-tmp/out/` 含本机验收秘密/夹具，不提交、不外传；验收后可用 `bash scripts/dev-down.sh --volumes --purge` 清理；实现 worktree 由 lead 在交付清理时统一移除（分支与集成分支历史保留）。

### 2026-12-15 · T10 最终更新（T11 复核修复合入后，最终基线 `dd9aebd`）

- **分支/提交**：在 `.worktrees/10-acceptance-docs` 执行 `git merge --ff-only integration/mvp-v1` → `dd9aebd`（T09/T10/T11 全部内容）；文档更新提交 **`d8a6197`**（`docs(t10): 依据 T11 最终全量证据更新验收记录与 worktree 时序`）；本 Comments 提交紧随其后。Status 保持 `done`。未改实现/脚本/spec/`docs/current.md`/ADR；未重跑完整 E2E；工作树干净，主工作区未动。
- **证据依据（不伪称 T10 重跑）**：最终数值与证据均来自 **T11 在 `c38f3a8` 代码树（等价 `dd9aebd`；`dd9aebd` 仅追加 T11 ticket 记录）上的最终全量复跑**，位于 `.worktrees/11-review-followup/`（`tmp/e2e-run/`、`tmp/e2e/`、`.browser-tmp/out/`、`tmp/connector-package/`）。T10 早先在 `b059c55` 上的全量复跑（`run_id=547a62`）保留为历史交叉验证（保留于 `.worktrees/10-acceptance-docs/tmp/`），用于确认无行为漂移。记录更新时另对运行中的 T11 栈做了只读复核（`/certs` 仅 `ca.crt`/`center.crt`/`center.key`、center/db/embedding healthy）。

#### T11 最终全量结果（2026-12-15 13:28:48 CST 汇总；运行窗口 13:25:07–13:28:48 CST）

| 阶段 | 结果 | 耗时/证据（`.worktrees/11-review-followup/`） |
| --- | --- | --- |
| reset / dev-up | OK；`https://localhost:8443` healthy | 1s / 10s（`tmp/e2e-run/{reset,dev-up}.log`） |
| 后端 E2E | **60 passed / 0 failed**（`run_id=339ccf`，duration 47.2s；§4.8 含授权不变断言，199ms；5.1 标题残留已清理） | 47s（`tmp/e2e-run/backend.log`、`tmp/e2e/report.json`） |
| 连接器打包 + 冒烟 | OK：43,926,751 字节；sha256 `a238f88b…5bf3c7`；`smoke: ok`；CLI `unchanged` | 14s（`tmp/e2e-run/package.log`、`tmp/connector-package/package-info.txt`） |
| Web E2E | **15 passed / 0 failed / 0 skipped / 0 flaky**（76.9s，6 suites，58 截图，`runId=we2emxo9dvjz7f2a`） | 81s（`tmp/e2e-run/web.log`、`.browser-tmp/out/web-e2e-report.json`、`web-e2e-summary.txt`） |
| 日志敏感扫描 | **0 命中**：7 来源；88 条字面量/8 类 + 5 类兜底模式（`pattern:fsc`/`fspat`/`fst`/`jwt`/`webpass`）；`secret_sources=["scan_secrets","web_setup"]`、`web_setup_loaded=true` | 0s（`tmp/e2e-run/logscan.log`、`tmp/e2e/logscan.json`） |
| 门禁 Go 测试（`PG_PORT=55439`） | 全绿：`tests/center` **61**（含新增 `TestIngestFailureKeepsExistingGrant`）+ `src/core` 33 = **94** 顶层测试 | 47s（`tmp/e2e-run/go-test.log`） |
| 门禁 contract-check | 全绿：契约 210、连接器 97、生成物无漂移/TS/Go 编译、跨语言向量 | 17s（`tmp/e2e-run/contract-check.log`） |
| 门禁 embedding / Web check | embedding 74 passed；Web 66 tests + typecheck + build | 2s / 2s（`tmp/e2e-run/{embedding-test,web-check}.log`） |

- 与 T10 早先 `b059c55` 复跑对比：后端 60、Web 15、日志扫描 0、契约 210 + 连接器 97、embedding 74、Web 66 均一致；Go 93 → **94**；日志扫描由“8 类/已知字面量”强化为“88 条/8 类 + 5 类兜底 + Web 夹具合并”；未发现行为漂移或回归。
- T11 手工/专项验证（见 T11 ticket Comments；记录更新时复核证书挂载）：`go vet`、`gofmt`、`bash -n scripts/*.sh`、`py_compile`、`backend.py --self-test`、`docker compose config`、`/certs` 仅 3 文件、`stop_e2e_connector` 定向验证（真实连接器 + `tail -f` + `sh -c`，仅连接器退出）。

#### 本次文档更新内容（提交 `d8a6197`）

1. `docs/acceptance-record.md`：
   - 标题/头部/§1.1 更新为最终基线 `dd9aebd`（T01–T11）；新增“最终全量运行（T11，`run_id=339ccf`）”与记录更新方法说明（T10 依据 T11 证据更新、未重跑完整 E2E）；保留 T10 早先 `b059c55` 复跑为历史交叉验证（§2.2）。
   - §1.2 环境补充 T11 最小证书挂载复核；§1.3 夹具更新为 T11 `run_id=339ccf`/Web runId `we2emxo9dvjz7f2a` 与 §4.8 临时授权；§2.1 全部数值/耗时/证据改为 T11 最终运行。
   - §3.1 第 7 项改为真实断言：BE 4.8（失败接入后快照/文件/updated_at/既有 active 授权及 `expires_at` 不变、bob 仍可取 ticket、结束撤销临时授权）+ Go `TestIngestFailureKeepsExistingGrant`。
   - §3.2/§3.3 同步 4.8、Go 94、T11 日志扫描与打包/证书/停止说明；§3.4 T07 复核改为 T11 证据；**新增 §3.5 T11 复核修复项**（4.8 授权不变 + bob 取 ticket + Go 新测试、logscan JWT/Web setup/合成密码兜底、compose 仅挂载 3 证书文件、lib.sh 精确 stop、deployment 8444/192h、可选未做项）。
   - §4 复现步骤与证据路径改为本次运行 worktree（`.worktrees/11-review-followup`，本地未提交、复跑重新生成；T10 历史证据单独列出）；§5 未完成项加入 T11 可选未做项；§6 更新 T11 遗留/T07 遗留/契约缺口/分支状态；§7 结论更新为最终基线 `dd9aebd`。
2. `docs/design/worktrees.md`：集成分支 tip 更新为 `dd9aebd`；补充 T10（`6aedad3`/`52b4b44`）→ T11（`c38f3a8`/`dd9aebd`）→ T10 fast-forward 更新记录时序；§3.2 新增 T11 写入范围行并更新 T10 行；§4 依赖图/说明、§6 当前状态、§7 同步。
3. `README.md`、`docs/README.md`、`docs/design/acceptance.md`、`docs/design/README.md`：**本次检查后无需改动**——命令未变（`dev-up`/`e2e --with-gates`/`dev-down`/分项命令）、README 不含测试计数或基线 hash；验收记录链接已存在。仅在 ticket 中记录检查结论。
4. 链接检查：6 份文档 109 条相对链接全部可解析（0 断链）；本次改动文档无秘密字面量。

#### 例外/遗留（本次更新后）

- T11 未做可选项：连接器包冒烟临时 PAT 结束自动撤销（需扩展 `mint_pat.py` 输出契约）；T07 B8 audit actor fallback 未统一（保持现状）。
- 小项：`scripts/package-connector.sh` 日志中 `wrapper` 标签与路径拼接显示为 `wrapper/home/...`（仅日志展示；T11 未改，不影响行为）；`tests/e2e/backend.py` 5.1 标题残留已由 T11 清理。
- 未完成/不宣称项与之前一致（L5 真实业务语料领域验收未完成、不宣称领域检索验收通过；Windows/macOS、Edge 人工、真实 CA 信任、systemd、跨设备真实多机、范围外能力、90 天/TTL 真实栈时间旅行）。
- 分支状态：`integration/mvp-v1` = `dd9aebd`（T01–T11 已合入），`main` 尚未合入；`t10-acceptance-docs` = `dd9aebd` + `d8a6197` + 本 Comments 提交，待 lead fast-forward 合入集成分支后合入 `main`。
- 清理提示：T11 栈当前保留运行（center/db/embedding healthy、`CLOCK_OFFSET=0s`、连接器已停）；T11 证据在 `.worktrees/11-review-followup`（本地未提交），交付清理前如需长期保留请归档；不要提交 `tmp/`、`.browser-tmp/`、证书/密钥、state/报告。


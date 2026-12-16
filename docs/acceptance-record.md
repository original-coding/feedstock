# feedstock MVP 验收记录（最终基线 `dd9aebd`）

> 验收日期：2026-12-15（Asia/Shanghai）
> 最终验收基线：`integration/mvp-v1` = `dd9aebd`（T11 复核修复完成；T01–T11 全部合入）
> 最终全量运行：T11 在 `.worktrees/11-review-followup`（分支 `t11-review-followup`，代码树 `c38f3a8`；`dd9aebd` 仅在其后追加 ticket 记录、代码/脚本无差异）于 2026-12-15 13:25:07–13:28:48 CST 执行 `bash scripts/e2e.sh --with-gates`，`run_id=339ccf`
> 记录更新：T10 在 `.worktrees/10-acceptance-docs`（分支 `t10-acceptance-docs`，已 fast-forward 到 `dd9aebd`）依据 T11 的最终复跑证据更新本记录；**T10 未重跑完整 E2E**；T10 早先在 `b059c55` 上的全量复跑保留为历史/交叉验证（见 §2.2）
> 运行范围：**全量验收**（真实 Compose 栈行为 + Web Chrome 自动化 + 日志扫描 + 连接器打包 + 代码门禁）
> 验收结论：**通过（平台与功能验收；最终基线 `dd9aebd`）**——后端 E2E 60/60、Web E2E 15/15、日志扫描 0 命中（7 来源、88 条字面量/8 类 + 5 类兜底模式、Web 夹具已合并）、连接器打包/Linux 冒烟通过、Go 94 / 契约 210 + 连接器 97 / embedding 74 / Web 66 门禁全绿；T11 复核修复项验证通过。**L5 领域检索验收未完成**，不宣称领域检索验收通过；未完成/延后项见第 5 节。

相关文档：[当前业务规则](current.md)、[功能验收方式](design/acceptance.md)、[部署与验收手册](deployment.md)、[Web 界面](web.md)、[连接器](connector.md)、[Embedding 评测](embedding-eval.md)、[Worktree 与分支](design/worktrees.md)。

---

## 1. 概要

### 1.1 日期与提交

| 项 | 值 |
| --- | --- |
| 验收日期 | 2026-12-15（最终全量运行窗口 13:25:07–13:28:48 CST；T10 早先交叉验证 13:07:38–13:11:36 CST） |
| 最终集成分支基线 | `integration/mvp-v1` = `dd9aebd`（`docs(t11): 更新评审复核遗留修复 ticket 状态与全量回归证据`）；T01–T11 全部合入（含 T07 修复 `f6554b6`、T11 修复 `c38f3a8`） |
| 最终全量运行 | `.worktrees/11-review-followup`（`t11-review-followup`，基于 `integration/mvp-v1` = `52b4b44`）；运行代码树 = `c38f3a8`，`dd9aebd` 仅追加 T11 ticket Comments（`git diff c38f3a8 dd9aebd` 仅 `.scratch/mvp-v1/tickets/11-review-followup.md`），因此等价于 `dd9aebd` 基线；`run_id=339ccf` |
| 本记录更新 | `.worktrees/10-acceptance-docs`（`t10-acceptance-docs`）已 `git merge --ff-only integration/mvp-v1` 到 `dd9aebd`；本次更新为**文档变更**（`docs/acceptance-record.md`、`docs/design/worktrees.md`、本 ticket），**未重跑完整 E2E**，结论依据 T11 在同一代码树上的最终全量复跑证据 |
| 早先交叉验证（历史） | T10 于 13:07:38–13:11:36 CST 在 `.worktrees/10-acceptance-docs` 的 `b059c55` 上实际复跑 `bash scripts/e2e.sh --with-gates`，全绿（`run_id=547a62`，60/15/0/93/210+97/74/66），与 T11 最终结果一致，仅 Go 顶层测试由 93 增至 94；证据保留在 `.worktrees/10-acceptance-docs/tmp/` |
| 集成分支状态 | T01–T11 均已合入；`main` 尚未合入集成分支（`main` 在集成分支创建后另有文档提交 `6195d74`、`9282c14`），最终合入 `main` 由 lead 执行；本记录只代表 `integration/mvp-v1` 的 `dd9aebd` 基线（T10 文档更新提交在其后，不含代码变更） |
| 本次未改动 | `docs/current.md`、ADR、`spec/`、业务实现、脚本、测试；T10 本次仅更新 `docs/acceptance-record.md`、`docs/design/worktrees.md` 与本 ticket；README 的命令与数值无需同步（命令未变，见 §4） |

### 1.2 环境

T11 最终运行与 T10 早先运行使用同一主机、同一工具链与同一 Compose 项目镜像（T11 运行日志未另行打印版本号，以下版本取自本会话同一环境实测；T11 的 `dev-up` 日志显示构建层已缓存，耗时 10s）。

| 项 | 值 |
| --- | --- |
| 主机/系统 | Linux 6.6.87.2-microsoft-standard-WSL2（WSL2，x86_64）；Ubuntu 22.04.5 LTS；28 逻辑 CPU；15 GiB 内存 |
| Docker / Compose | Docker 29.7.2；Docker Compose v5.5.0（`docker compose` 插件） |
| Go | go1.23.6 linux/amd64 |
| Node / npm | Node v22.22.2；npm 10.9.7 |
| Python / uv | embedding 容器 Python 3.12.16；uv 0.11.15；契约测试使用 `tmp/contract-venv`（Python 3.12，由 `scripts/contract-check.sh` 创建）；宿主机 `python3` 3.10.12 仅作脚本/测试辅助 |
| Embedding 模型 | `model_id=BAAI/bge-small-zh-v1.5`、`model_version=bge-small-zh-v1.5-1`、`dimension=512`（运行期 `/healthz` 实测）；fastembed 0.10.0（ONNX Runtime CPU）；缓存快照 revision `46fbe35fd4374a00fee7de77dfddaeb6dd6a2c59`（见 [embedding-eval.md](embedding-eval.md)）；Compose 运行期 `HF_HUB_OFFLINE=1` |
| 浏览器 / 驱动 | Google Chrome 155.0.8059.39；Playwright `@playwright/test` 1.64.0（全局 `/opt/dsh-e2e/node_modules`） |
| 镜像 | `feedstock-center:local` 234 MB、`feedstock-embedding:local` 768 MB、`pgvector/pgvector:pg16` 445 MB、`node:20-slim` 200 MB、`python:3.12-slim` 119 MB；T11 运行沿用已构建镜像（dev-up 10s） |
| 网络/源 | 首次构建需经 `goproxy.cn`、PyPI、npm、`hf-mirror.com`；T11 运行未重新下载模型（模型已烘焙进镜像） |
| 端口/时钟 | center `https://localhost:8443`；连接器 `https://localhost:9443`（E2E 期间由测试启动/停止）；`db`/`embedding` 不发布端口；T11 运行结束 `CLOCK_OFFSET=0s`，栈保留供人工检查（连接器已停止） |
| 安全加固（T11） | center 容器仅只读挂载 `ca.crt`、`center.crt`、`center.key` 到 `/certs/`；`ca.key`/`connector.key` 不进入容器（记录更新时对运行中的 T11 栈复核：`/certs` 仅 3 个文件，center healthy） |

### 1.3 夹具标识（合成数据）

本次验收**全部使用合成夹具**：不使用生产原文、真实业务语料、真实凭据或未脱敏个人信息；证据中不记录密码、PAT、连接器凭据、ticket、token 或原文。

- **固定种子（后端 E2E）**：`admin`（预置管理员）、`alice`（资源所有者）、`bob`（普通用户/`运营组`成员）、`charlie`（`运营组` owner）、`dave`（停用用户）；项目 `运营周会`（L1/L2 混合，含移除/恢复文件）、`研发知识库`（L1）、`管理员临时库`（admin 所有）；alice/bob 各自连接器 + 打包冒烟独立连接器；授权状态覆盖 `pending`/`active`/`rejected`/`revoked`/`expired`（启动时时钟偏移与惰性过期构造）。
- **T11 新增临时夹具**：§4.8 负向校验前由 bob 申请、alice 批准 `收入/周报.md`（L2）临时 `fetch_raw` 授权（记录 `grant_id`/`state=active`/`expires_at`），用例结束由 alice 撤销并断言 `revoked`、bob 再取 ticket 为 403（恢复后续用例前置状态）。
- **Web E2E**：唯一运行前缀 `WebE2E-we2emxo9dvjz7f2a-*`（6 个测试项目 `p1`–`p6`，L1/L2 混合）；2 个测试用户；测试专用第二连接器（随机空闲端口，测试结束停止并撤销 setup PAT）；Web 夹具秘密（初始密码/夹具文件/测试连接器凭据）已并入 T11 日志扫描（`web_setup_loaded=true`）。
- **运行标识**：后端 E2E `run_id=339ccf`；Web E2E `runId=we2emxo9dvjz7f2a`。
- 内容均为合成标记（如“收入周报”“运营周会”“回款”等），仅用于行为断言；无真实业务数据。

### 1.4 运行范围与记录更新方法

- **最终全量验收**：T11 在 `c38f3a8` 代码树（等价 `dd9aebd`）执行 `bash scripts/e2e.sh --with-gates`，默认从干净状态重置 `feedstock` Compose 项目（数据卷 + `tmp/e2e`）后运行；含后端闭环、连接器打包/冒烟、Web Chrome 自动化、日志扫描、Go/契约/Embedding/Web 代码门禁，以及 T11 的强化断言与运维修复。
- **本记录更新方法**：T10 在 `dd9aebd` 上**未重跑完整 E2E**；本记录中的最终数值、用例结果与证据路径均来自 T11 在同一代码树上的最终全量复跑（`.worktrees/11-review-followup/tmp/e2e-run/`、`tmp/e2e/`、`.browser-tmp/out/`、`tmp/connector-package/`），并辅以对运行中栈的只读复核（如 `/certs` 仅 3 个文件）。T10 早先在 `b059c55` 上的实际复跑保留为历史交叉验证（§2.2），用于确认 T10→T11 之间无行为漂移。
- 覆盖范围：`docs/design/acceptance.md` §4.1 全部条目与 `docs/current.md` 第 2–12 章的自动化可验部分；T11 复核修复项见 §3.5；未覆盖/范围外见第 5、6 节。

---

## 2. 命令与结果

### 2.1 最终全量验收（T11，最终基线 `dd9aebd`）

```bash
source /home/lightning/work/feedstock/tmp/toolchain/env.sh
cd /home/lightning/work/feedstock/.worktrees/11-review-followup
bash scripts/e2e.sh --with-gates
```

- **退出码 0，结论“全绿”**（汇总时间 `2026-12-15 13:28:48 CST`；`summary.log` 与全量控制台 `tmp/t11-e2e-manual.log` 位于 `.worktrees/11-review-followup/tmp/`；运行窗口 13:25:07–13:28:48 CST）。
- 运行前由脚本 reset 停止既有 `feedstock` 栈并清理数据卷；运行期间 8443/9443 由本次验收独占。运行结束自动停止连接器、恢复 `CLOCK_OFFSET=0s`，栈保留供人工检查（记录更新时 center/db/embedding 仍 healthy）。

| 阶段 | 结果 | 耗时 | 证据（`.worktrees/11-review-followup/` 下，本地未提交） |
| --- | --- | --- | --- |
| reset（`dev-down --volumes --purge`） | OK：数据卷与 `tmp/e2e` 已重置 | 1s | `tmp/e2e-run/reset.log` |
| dev-up（构建/启动/健康） | OK：`https://localhost:8443` healthy | 10s（构建层已缓存） | `tmp/e2e-run/dev-up.log` |
| 后端 E2E（`tests/e2e/backend.py`） | **60 passed / 0 failed**（`run_id=339ccf`，duration 47.2s；§4.8 含 T11 新增授权不变断言，199ms） | 47s | `tmp/e2e-run/backend.log`、`tmp/e2e/report.json` |
| 连接器打包 + 解压 + 启动/接入冒烟 | OK：`feedstock-connector-linux-x86_64.tar.gz`（43,926,751 字节；sha256 `a238f88b…5bf3c7`）；`--help/--version`、`smoke: ok`、`connector_online: true`、`cli_ingest_status: unchanged` | 14s | `tmp/e2e-run/package.log`、`tmp/connector-package/package-info.txt` |
| Web E2E（Playwright + Chrome） | **15 passed / 0 failed / 0 skipped / 0 flaky**（6 suites，76.9s，58 张截图） | 81s | `tmp/e2e-run/web.log`、`.browser-tmp/out/web-e2e-report.json`、`web-e2e-summary.txt`、`screenshots/`、`web-e2e-html/` |
| 日志敏感扫描（compose + 连接器 + 步骤日志 + Web 夹具） | **0 命中**：7 个来源；已知秘密字面量 **88 条（8 类）** + **5 类兜底模式**（`pattern:fsc`/`fspat`/`fst`/`jwt`/`webpass`）；`secret_sources=["scan_secrets","web_setup"]`、`web_setup_loaded=true` | 0s | `tmp/e2e-run/logscan.log`、`tmp/e2e/logscan.json` |
| 门禁：Go 测试（`tests/center/run.sh -count=1 ./...`，`PG_PORT=55439` 临时库） | 全绿：`tests/center` **61** 个 + `src/core/{apperr,auth,canonical,embedclient,policy}` 33 个（3+8+9+7+6） = **94 个顶层测试**；新增 `TestIngestFailureKeepsExistingGrant`；`tests/center` 42.6s | 47s | `tmp/e2e-run/go-test.log` |
| 门禁：`scripts/contract-check.sh` | 全绿：契约测试 **210 passed**；连接器 **97 tests / 97 pass**；SDK 生成物无漂移（openapi-typescript 7.13.0 / oapi-codegen v2.4.1）、TS 类型检查与 Go 编译通过；`src/core/canonical` 跨语言向量通过；跑后清理 `tmp/.sdk-gen` | 17s | `tmp/e2e-run/contract-check.log` |
| 门禁：embedding `uv run pytest -q` | **74 passed**（含真实模型用例） | 2s | `tmp/e2e-run/embedding-test.log` |
| 门禁：Web `npm run check` | 全绿：typecheck 通过、**66 tests / 66 pass / 0 fail**、build 通过（443ms） | 2s | `tmp/e2e-run/web-check.log` |

T11 在 ticket Comments 中记录的其他单独验证（本次记录更新时复核了证书挂载）：

- `PG_PORT=55439 bash tests/center/run.sh -count=1 ./...` 全绿；`TestIngestFailureKeepsExistingGrant` 定向运行 PASS；
- `gofmt -l src tests` 无输出；`go vet ./...` 通过；`bash -n scripts/*.sh` 通过；`python3 -m py_compile tests/e2e/*.py` 通过；`python3 tests/e2e/backend.py --self-test` 通过；
- `docker compose --env-file tmp/compose.env -f docker/compose.yaml config` 通过；运行中 center 的 `/certs` 仅 `ca.crt`/`center.crt`/`center.key`（无 `ca.key`/`connector.key`）；`stop_e2e_connector` 定向验证仅停止目标连接器（`tail -f`/`sh -c` 存活）。

说明：后端 E2E 内部日志扫描（compose logs + 连接器日志）同样 0 命中（`report.json` 的 `log_scan.passed=true`、`secret_sources=["scan_secrets","web_setup"]`、`web_setup_loaded=true`、88 条字面量/8 类 + 5 类兜底模式）；连接器包 sha256 因构建时间戳每次变化属预期（T10 早先为 `ebaf44d8…59480`，T11 为 `a238f88b…5bf3c7`；大小 43,926,751 字节）。

### 2.2 T10 早先复跑（历史/交叉验证，非最终结论依据）

T10 于 2026-12-15 13:07:38–13:11:36 CST 在 `.worktrees/10-acceptance-docs` 的 `b059c55` 上实际执行 `bash scripts/e2e.sh --with-gates`（`run_id=547a62`）：退出码 0，后端 60/60（49.9s）、Web 15/15（77.3s）、日志扫描 0 命中（7 来源、8 类）、连接器包装 43,926,753 字节/冒烟 ok、Go 93（60+33）、契约 210 + 连接器 97、embedding 74、Web 66。该轮还独立验证了“`contract-check.sh` 可先于 `go test ./...`”（`tmp/.sdk-gen` 不产生 tmp 包；证据保留在 `.worktrees/10-acceptance-docs/tmp/t10-contract-before-go.log`）。

- 与 T11 最终结果对比：后端 60、Web 15、日志扫描 0、契约 210 + 连接器 97、embedding 74、Web 66 均一致；Go 顶层测试 93 → **94**（T11 新增 1 个断言用例）；T11 日志扫描由“8 类秘密/已知字面量”增强为“88 条字面量/8 类 + 5 类兜底模式 + Web 夹具合并”；未发现行为漂移或回归。
- T10 早先证据仍保留在 `.worktrees/10-acceptance-docs/tmp/e2e-run/`、`tmp/e2e/`、`.browser-tmp/out/`（本地未提交；重跑会重新生成，不覆盖 T11 证据目录）。**最终结论以 §2.1 的 T11 运行与 `dd9aebd` 基线为准。**

---

## 3. 逐项证据

证据类型：`BE` = 后端 E2E 用例编号（T11 `report.json`，60 例全过）；`Web` = `tests/web/e2e/` 规格（15 例全过）；`Go` = `tests/center` / `src/core` 测试；`CT` = `tests/contract` + 连接器测试；`Emb` = `tests/embedding`；`日志/打包` = §2.1 对应阶段。除特别注明外，以下证据均取自 T11 最终全量运行（`run_id=339ccf`）。

### 3.1 `docs/design/acceptance.md` §4.1 必须存在的行为验收

| # | 验收项 | 结论 | 证据 |
| --- | --- | --- | --- |
| 1 | 一条成功 HTTP 检索，结果满足定位与溯源字段要求 | 通过 | BE 6.1–6.6（无 q/关键词/语义/混合、过滤、分页、`matched_files`/`snippet`/`matched_by`、`access_status`/`access_summary`；卡片含 connector、project、summary、tags、最高密级、owner、updated_at、online）；Web `03-discover`（3 例） |
| 2 | 一条成功取数：ticket 签发、核销、流式返回与 ticket 审计；连接器不回传下载结果 | 通过 | BE 7.1（L1 直接取数：字节/hash/响应头）、7.3（L2：签发→直连连接器核销→完整字节与 hash；重复 409 `ticket.used`、并发仅一次成功、绑定不符 401 且不消费；`ticket.issue`/`ticket.redeem` 审计）、8.3（仅 ticket 签发/核销，无下载回执类动作/端点）；Web `05-grant-download`（下载事件、SHA-256 校验、文件名）；BE 4.8（失败接入后 bob 仍可取 ticket） |
| 3 | 至少一条越权请求被拒绝并留下审计 | 通过 | BE 7.1（bob 未授权 L2 → 403 + `ticket.issue` deny）、7.12（admin 读 L2 403 + 审计）、7.12b（admin 持有效授权对 hidden 仍 403 + deny）、8.1（普通用户管理端点 403；可见但无权改摘要 403 + `file.update` deny；不可见资源 404）、6.7/7.7（hidden 404/401） |
| 4 | 账户管理验收：用户创建/停用、组、连接器凭据、PAT、初始密码与改密、密码策略、管理员保护 | 通过 | BE 1.1–1.9、2.1–2.3、10.1–10.3、12.1；Web `01-auth`（2 例）、`02-pat-connectors`（2 例）、`06-users-groups-audit`（用户/组）；Go `tests/center/auth_test.go`、`users_groups_test.go` |
| 5 | 服务端拒绝 L2 原文、hidden 资源、停用用户、撤销/过期授权、重复 ticket | 通过 | BE 7.1（未授权 L2）、7.5（ticket 过期 401 `ticket.expired` + deny）、7.7（hidden 文件：旧 ticket 401、新 ticket 404）、7.8（撤权后旧 ticket 401 `ticket.invalid`、新签发 403）、7.12b（hidden 阻断非 owner，含 admin）、10.1（停用用户已发 ticket 核销 401）、7.3（重复 ticket 409）；6.7（hidden 不可见） |
| 6 | L1 public 资源可被检索发现、登录用户可直接取数，并留下审计记录 | 通过 | BE 5.1（`研发知识库` L1 public）、6.2/6.3（bob 可见、`access_status=direct`）、7.1（bob 直接取 L1 并校验字节/hash/响应头、`ticket.issue`/`ticket.redeem` 审计） |
| 7 | 密级变更尝试被拒绝：整次接入失败，上一版快照和授权保持不变 | 通过（T11 强化） | **BE 4.8（T11 更新）**：负向校验前为 bob 建立 `收入/周报.md`（L2）active `fetch_raw` 授权（申请→alice 批准，记录 `grant_id`/`state`/`expires_at`），先验证 bob 可签发 ticket；空列表/L3/L4/hash 不匹配/非法路径/密级变更等失败后断言：重提当前有效清单返回 `200 unchanged` 且 `project_id`/`snapshot_hash` 一致；项目 `updated_at`/摘要/tags、文件集合与 `content_hash`/`file_id`/密级/摘要/`updated_at` 不变；该授权仍为 `active`、`expires_at` 与批准时一致；bob 仍可 `fetch-ticket`（200，`file_id`/`file_hash` 正确）；`ingest.submit` deny 审计含 `empty_files`/`classification_change`；用例结束撤销临时授权并断言 `revoked`、bob 再取 ticket 403（恢复 7.1 前置状态）。**Go `TestIngestFailureKeepsExistingGrant`**：真实 PG 下空列表与密级变更失败后，项目/文件/版本不变、`grants` 行与 `grant_resources` 不变、`HasActiveGrant` 为真、bob 仍可签发绑定正确的 ticket、两次 deny 审计与两次 `ticket.issue` allow。另有 BE 4.5（L3/L4、hash 不匹配等整次失败）、BE 5.3（高于项目最高密级被拒、快照不变）、Go `tests/center/ingest_test.go` 失败回滚断言（项目/文件/版本/授权/向量不变）、BE 7.4/7.8（既有授权在快照移除/恢复与撤销场景按规则保留或失效） |
| 8 | 管理权不能继续转授；管理员不能给自己授权或审批自己作为受益人的申请 | 通过 | BE 7.10（普通用户申请 `manage_grants`/为他人或组申请 403；owner 自申 422/403）、7.11（项目/文件级管理权边界；管理者不可转授）、7.12（admin 不能自授权/审批自己为受益人；admin 不能读 L2） |
| 9 | 连接器离线时取数失败；恢复后状态正确 | 通过 | BE 7.6（`CLOCK_OFFSET=8m` + 停连接器：`online=false`、fetch-ticket 409 `connector.offline` + deny 审计；重启连接器/恢复时钟后 online、取数成功、数据保留）；Web `05-grant-download` 离线用例（标记离线、下载失败展示 problem、不触发保存） |
| 10 | 连接器 CLI 只提供本机接入命令；连接器写入具备原子性 | 通过 | CT 连接器 97 tests（CLI 命令面/退出码/stdin/`--pat`/`FEEDSTOCK_PAT`；`tmp/`+`rename` 原子写、并发读者、`pending` prepared/submitted 崩溃恢复、本地并发 409、非回环来源 403）；BE 4.1–4.4（CLI 接入 created/unchanged/updated、移除/恢复）、4.5–4.7（本地负向/凭据/非回环）、5.4–5.6（中心不可用重试、并发冲突）；打包冒烟（解压包 CLI `unchanged`） |
| 11 | Web 下载走中心 ticket + 连接器取数（Chrome 自动化、Edge 人工；不作为后端闭环依赖） | 通过（Chrome 自动化）；Edge 人工待做 | Web `05-grant-download`（L2 申请→审批→浏览器下载→SHA-256 校验→撤销后失败；L1 直接下载；拒绝/撤回；离线失败）；后端闭环 BE 独立于 Web 完成；Edge 人工未执行（见第 5 节） |

### 3.2 `docs/current.md` 章节追踪

| `current.md` 章节 | 结论 | 主要证据（T11 运行） |
| --- | --- | --- |
| 2 账户与登录 | 通过（自动化可验部分） | BE 1.1–1.9（初始密码/强制改密/改密撤销全部会话与 cookie、PKCE/JWT 声明、PAT 生命周期、登录失败 deny 审计、用户创建/停用）、2.3（连接器凭据重置/撤销）、10.1–10.3（停用即时失效、重置密码强制改密、admin 保护）、10.3（登出撤销 session/refresh）；Web `01-auth`、`02-pat-connectors`、`06-users-groups-audit`；Go `auth_test.go`（TTL/过期/PKCE/refresh 轮换/会话） |
| 3 用户组、角色与访问控制 | 通过 | BE 2.1（组创建/成员/组 owner 权限边界）、6.2（L1/L2 访问状态）、6.7（restricted/hidden 矩阵与授权生效/撤销）、7.8（撤权）、7.9（组授权动态：离组失效/重入恢复/撤销失效）、7.11（项目/文件级管理权）、7.12/7.12b（admin 约束与 hidden 阻断）、8.1（越权）；Go `policy` 6 tests + `tests/center/policy_integration_test.go`、`t06_audit_scope_test.go`；Web `03-discover`、`04-manage` |
| 4 资源与项目模型 | 通过 | BE 4.1–4.4（created/unchanged/updated、同路径 `file_id` 不变、移除/恢复同一 `file_id`、移除后对所有 API 不可见）、4.8/5.3（密级固定/最高密级）、7.4（L2 文件移除/恢复后授权继续生效）；Web `04-manage`（树/详情/编辑边界/无删除入口） |
| 5 数据接入 | 通过（T11 强化失败回滚断言） | BE 4.1–4.8（来源/凭据/串行/幂等/冲突、空列表、L3/L4、密级继承与变更拒绝、高于最高密级、原子切换、失败回滚、所有权/管理权）、5.1–5.6（第二项目、admin 项目、中心不可用重试、并发冲突）；**T11 BE 4.8 + Go `TestIngestFailureKeepsExistingGrant`** 证明失败接入保持上一版快照、文件与既有 active 授权不变且 bob 仍可取 ticket；CT 连接器 97 tests；Web `04-manage`；Go `ingest_test.go` |
| 6 连接器 | 通过 | BE 2.2–2.3（创建/查看/重置/撤销凭据）、3.1–3.2（心跳 online、字段、CORS 预检）、7.6（离线/恢复）；打包冒烟（解压包启动→online→CLI 接入 unchanged）；Web `02-pat-connectors`、`05-grant-download` 离线；CT 心跳/CLI/敏感信息测试；T11 Compose 仅挂载 3 个证书文件、`stop_e2e_connector` 精确停止（§3.5） |
| 7 数据发现 | 通过（合成回归集；L5 未完成） | BE 6.1–6.7（无 q 排序、keyword/semantic/hybrid、snippet、过滤 AND、分页、restricted/hidden、embedding 不可用 503 不降级）；Web `03-discover`（3 例，含真实 embedding 语义/混合与 hidden）；Embedding 评测 18 查询/16 文档合成集（见 [embedding-eval.md](embedding-eval.md)）；**领域检索验收未完成** |
| 8 授权与审批 | 通过（T11 强化失败接入授权不变） | BE 7.2（申请→待办→批准→状态更新）、7.8（撤销）、7.9（组授权动态）、7.10（批量/混合密级/跨 owner/自申/越权申请）、7.11（管理权授予/边界/强制撤销/文件级）、7.12（拒绝与 admin 约束）、7.13（7 天待审批过期 `grant.expire`）、**4.8（失败接入后既有 active 授权及 `expires_at` 不变）**；T07 A3/A5；Web `05-grant-download`（申请-审批-拒绝-撤回）、`04-manage`、`06-users-groups-audit`；Go `grants_*_test.go`、`ingest_grant_invariance_test.go` |
| 9 取数 | 通过 | BE 7.1、7.3（ticket 签发/核销/一次性/并发/绑定）、7.4、7.5（5 分钟过期）、7.6（离线）、7.7（hidden）、7.8（撤权）、7.9（组动态）、7.12b（hidden 授权阻断）、10.1（停用用户）、**4.8（失败接入后 bob 仍可取 ticket）**；8.3（无下载回执）；Web `05-grant-download`（浏览器直连、hash 校验、失败处理） |
| 10 数据管理与运营界面 | 通过（Chrome 自动化）；Edge 人工待做 | Web `04-manage`（文件夹树/详情/编辑/授权入口/无删除）、`05-grant-download`（申请/审批/撤销/下载）、`06-users-groups-audit`（用户/组/审计/无权限）、`02-pat-connectors`、`01-auth`；Edge 人工步骤见 [web.md](web.md) 第 7 节，未执行 |
| 11 审计 | 通过（T11 日志扫描强化） | BE 8.1（越权 deny 审计）、8.2（admin/owner/普通用户查询范围）、8.3（字段完整、无敏感信息、不可经 API 修改/删除、取数只记 ticket 签发/核销、关键动作覆盖）、11.1（审计事件敏感扫描 0 命中）、4.8（`ingest.submit` deny 审计含 `empty_files`/`classification_change`）；Web `06-users-groups-audit`（范围/过滤/分页/字段/q 不落审计/无敏感）；Go `audit_test.go`、`t06_audit_scope_test.go`；T11 日志扫描：7 来源、88 条字面量/8 类 + 5 类兜底模式（含通用 JWT 与 Web 合成密码）、`web_setup_loaded=true`、0 命中 |
| 12 主业务链路 | 通过 | BE 4.1（接入 `运营周会`）→ 6.1–6.4（检索）→ 7.2（申请/审批）→ 7.3（ticket 取数），以及 4.5/4.7/7.1/7.12/8.1 等越权分支；Web `05-grant-download` 走完整浏览器链路（登录→发现→申请→待办批准→下载校验→撤销） |

### 3.3 关键主题证据索引

- **检索/溯源**：BE 6.1–6.6；Web `03-discover`；结果字段与 `snippet`/`matched_by`/`access_status`/`access_summary` 断言；检索审计 `search.execute` 不记录 `q`（BE 8.x、Web 审计用例）。
- **取数 ticket**：BE 7.1、7.3–7.9、7.12b、4.8；ticket 5 分钟有效期（`CLOCK_OFFSET=6m`）、一次性、并发、绑定校验、二次检查（撤权/hidden/hash/停用）；`ticket.issue`/`ticket.redeem` 审计；无下载回执。
- **越权拒绝与审计**：BE 7.1、7.12、7.12b、8.1；Web `03-discover`/`04-manage`/`06-users-groups-audit` 的直接 API 403/404 断言；Go `policy`/`audit` 测试。
- **账户管理**：BE 1.1–1.9、2.1–2.3、10.1–10.3；Web `01-auth`、`02-pat-connectors`、`06-users-groups-audit`；Go `auth_test.go`、`users_groups_test.go`。
- **组/矩阵**：BE 2.1、6.2、6.7、7.8、7.9、7.11、7.12、7.12b；Go `policy` 与 `policy_integration_test.go`；Web `03-discover`、`04-manage`、`06-users-groups-audit`。
- **资源模型**：BE 4.1–4.4、4.8、5.3、7.4；Web `04-manage`（树/详情/编辑/无删除）；Go `ingest_test.go`、`catalog_test.go`。
- **接入负向**：BE 4.5（空列表/L3/L4/hash 不匹配/缺文件/字段/重复 path）、4.6（凭据组合）、4.7（非回环 + 伪造转发头）、4.8（中心独立校验：结构/版本/算法/空列表/L3/L4/hash/字段/密级变更；失败后快照/文件/updated_at/既有 active 授权不变、bob 仍可取 ticket）、5.3（高于最高密级）、5.4（中心不可用 503）、5.5/5.6（并发冲突）；CT 连接器本地负向测试；Go `TestIngestFailureKeepsExistingGrant`。
- **连接器**：BE 2.2–2.3、3.1–3.2、7.6；打包冒烟；Web `05-grant-download` 离线；CT 97 tests；T11 Compose 最小证书挂载与 `stop_e2e_connector` 精确停止（§3.5）；`docs/connector.md`。
- **发现**：BE 6.1–6.7；Web `03-discover`；[embedding-eval.md](embedding-eval.md)（合成回归集，非领域验收）。
- **授权审批**：BE 7.2、7.8–7.13、4.8（失败接入不改变既有授权）；Web `05-grant-download`、`04-manage`；Go `grants_*_test.go`、`ingest_grant_invariance_test.go`。
- **管理界面**：Web `04-manage`、`05-grant-download`、`06-users-groups-audit`、`02-pat-connectors`、`01-auth`（Chrome 自动化）。
- **审计**：BE 8.1–8.3、11.1、4.8；Web `06-users-groups-audit`；Go `audit_test.go`、`t06_audit_scope_test.go`；日志扫描 0 命中。
- **主链路**：BE 4.1 → 6.x → 7.2 → 7.3（后端闭环）；Web `05-grant-download`（浏览器完整链路）；越权分支 7.1/8.1。
- **Web 关键流程**：15 条 Playwright 规格全部通过——登录/首次改密/密码策略/PKCE S256/刷新/登出/无 token 泄漏；重置后强制改密/停用即时失效/重新启用/admin 保护；PAT 与连接器凭据一次性、撤销；发现（关键词/过滤/分页/空态/详情、真实 embedding 语义与混合、hidden）；管理（树/详情/编辑、无删除、委托管理权边界）；申请-审批-下载-校验-撤销、拒绝/撤回、离线失败；用户/组/审计/错误与离线恢复。
- **日志扫描（T11 强化）**：7 个来源（`compose_logs`、`connector_log`、`backend.log`、`web.log`、`package.log`、`smoke-connector.log`、`test-connector.log`）；88 条已知秘密字面量（8 类：`access_tokens` 8、`connector_credentials` 5、`jwt_secret` 1、`passwords` 14、`pats` 7、`raw_markers` 22、`refresh_tokens` 8、`tickets` 23）+ 5 类兜底模式（`pattern:fsc`/`fspat`/`fst`/`jwt`/`webpass`）；`secret_sources=["scan_secrets","web_setup"]`、`web_setup_loaded=true`；**0 命中**；只输出类别/数量；BE 11.1 审计事件扫描 0 命中。
- **连接器打包**：`package-info.txt` + `smoke-connector.log`：Linux 包 43,926,751 字节、sha256 `a238f88b…5bf3c7`、解压后 `--help/--version` 通过、启动上线、包内 CLI 对 `研发知识库` 提交 `unchanged`、停止；打包耗时 14s（含连接器构建、打包、自检、冒烟）。

### 3.4 T07 修复项复核（T11 最终运行再次核对）

| 项 | 复核结论 | 最终证据（T11 运行） |
| --- | --- | --- |
| A1 hidden 资源原文访问（hidden 阻断非 owner，含 admin 与持有效授权者；owner 可取；admin 可看描述符） | 通过 | BE 7.12b（admin 持有效 `fetch_raw` 对 hidden 403 + deny 审计；owner 200；恢复 public 后授权重新生效）、7.7、6.7、7.12；Web `03-discover` hidden（admin hidden L1 `requestable`、fetch-ticket 403、owner 200）；Go `policy`/`catalog`/`tickets` 相关测试 |
| A2 文件级 `manage_grants` 不能修改文件摘要 | 通过 | BE 7.11（文件级管理权只管理该文件授权；改摘要/改 discoverability 403 且摘要不变；项目级管理权仍可改摘要）；Web `04-manage`（文件级管理者无编辑入口、直接 API 403）；Go `policy`/`catalog` 测试 |
| A3 混合密级项目不能用项目级 `view`/`fetch_raw` 一笔覆盖 | 通过 | BE 7.10（混合密级项目级 view/fetch_raw 均 422 `validation.failed` + `grant.create` deny reason=`mixed_classification`；混合批量同样 422；项目级 `manage_grants` 仍按最高密级审批）；Go `grants_create_test.go` |
| A4 改密后当前会话结束 | 通过 | BE 1.4（当前与其他会话均失效、cookie 清除、旧会话不能 `/auth/me`/`/oauth/authorize`/取数、旧密码失效、新密码可登录）、1.7-*、10.2；Web `01-auth`（改密后自动重新登录并 PKCE）；Go `auth_test.go` |
| A5 审批自由文本不得进入审计 reason | 通过 | BE 7.12（拒绝原因“验收拒绝”只落 `decision_reason`；`grant.reject` 审计 reason=`rejected` 且不含自由文本）、8.2/8.3；Go `grants_state_test.go`；`0002_grant_decision_reason.sql` 已在新库迁移应用 |
| B6 `tmp/sdk-gen` 干扰 `go test` | 通过 | T11 `contract-check.sh` 仍使用 `tmp/.sdk-gen`，跑后清理；T10 早先单独验证“先 contract-check 再 go test”：`go list ./...` 无 `tmp` 包、`go test ./src/core/canonical/` 通过（`.worktrees/10-acceptance-docs/tmp/t10-contract-before-go.log`）；T11 未改 SDK/contract 相关脚本 |
| B7 Web 测试回退路径去绝对路径 | 通过 | T11 在 `.worktrees/11-review-followup` 不设 `E2E_STATE` 运行 `tests/web/run.sh` 自动命中本 worktree state 并通过；`tests/web/`、`tests/e2e/`、`src/sdk/` 无硬编码工作区路径（`scripts/contract-check.sh` 仅保留显式默认回退）；T11 仅在 `tests/e2e/` 增加日志扫描与断言，未引入绝对路径 |
| B8 低风险清理 | 部分（未统一） | `src/core/ingest/service.go` 死变量已清理；audit actor fallback（`system/auth` vs `system/system`）保持现状（T11 明确不在范围；见第 6 节） |

与 T07/T09 历史结果对比：T07 最终全量为后端 60/60、Web 15/15、日志扫描 0 命中、Go 93、契约 210 + 连接器 97、embedding 74、Web 66；T11 最终运行各项数值与结论一致，Go 顶层测试 93 → 94（T11 新增断言用例），**未发现行为漂移或回归**（耗时/`run_id`/打包 tar 的 sha256 因构建时间戳不同而变化属预期）。

### 3.5 T11 复核修复项（本次最终更新重点）

T11 基于 code-review 最终复核，补齐验收证据与运维细节；以下均在 T11 最终全量运行/验证中通过：

| T11 项 | 结果 | 证据 |
| --- | --- | --- |
| 1. 失败接入保持既有授权不变 + bob 仍可取 ticket | 通过 | **BE 4.8**（`report.json`：`ok=true`，199ms；标题含“失败后快照/文件/updated_at 不变、已有 active 授权及 expires_at 不变且 bob 仍可取 ticket；结束撤销临时授权”）；**Go `TestIngestFailureKeepsExistingGrant`**（`tests/center/ingest_grant_invariance_test.go`，真实 PG：空列表与密级变更失败后项目/文件/版本/`grants` 行/`grant_resources`/`HasActiveGrant` 不变、bob 仍可签发绑定正确的 ticket、deny 审计与 `ticket.issue` allow）；`tests/center` 60 → **61** 个顶层测试（总 94）；`docs/deployment.md` §8.2 覆盖描述同步 |
| 2. 日志敏感扫描补强（JWT/Web setup/合成密码兜底） | 通过 | `tests/e2e/logscan.py`：新增通用 JWT 三段兜底（`pattern:jwt`）与 Web 合成密码前缀（`NewPass-`/`ResetPass-`/`BlkPass-`，`pattern:webpass`）；自动合并 `tmp/e2e/web-e2e-setup.json` 与 `.browser-tmp/out/web-e2e-setup.json`（测试用户初始密码、夹具文件内容/正文标记、Web 测试连接器凭据），支持 `--web-setup`/`--extra-secrets`；`logscan.json` 记录 `patterns_scanned`、`secret_counts`、`secret_sources`、`web_setup_loaded`；本次 **7 来源、88 条字面量/8 类 + 5 类兜底模式、`web_setup_loaded=true`、0 命中**；自测覆盖 5 类兜底与 Web setup 命中且输出不含秘密；`docs/deployment.md` §8.2、§9 同步 |
| 3. Compose 最小证书挂载 | 通过 | `docker/compose.yaml` center 仅只读挂载 `../tmp/certs/{ca.crt,center.crt,center.key}` 到 `/certs/`（不再整体挂载 `tmp/certs`）；`docker compose config` 通过；运行中 center 的 `/certs` 仅 `ca.crt`/`center.crt`/`center.key`（无 `ca.key`/`connector.key`），center healthy（记录更新时复核）；`docs/deployment.md` §4 服务表同步 |
| 4. `scripts/lib.sh` 连接器停止更安全 | 通过 | 新增 `is_e2e_connector_pid`：读取 `/proc/<pid>/cmdline`，要求 argv 含 `server.js` 且 `--config` 指向 `$E2E_DIR/connector.json`（相对路径按 cwd 解析后比对）；pidfile 与 `/proc` 兜底扫描均先校验，不匹配则跳过并告警；T11 用真实连接器 + `tail -f tmp/e2e/connector.json` + `sh -c 'sleep 30 # ...connector.json'` 验证仅连接器退出、`tail`/`sh` 存活；`docs/deployment.md` §12 同步 |
| 5. 部署文档/脚本修正 | 通过 | `docs/deployment.md`：`CENTER_PORT=9443` 示例改为 `8444`（并注明连接器固定 9443；`scripts/dev-up.sh` 注释同步）、`CLOCK_OFFSET=8d` 改为 `192h`、全文复查无其他非法示例；`tests/e2e/backend.py` 5.1 标题编辑残留已清理（`report.json` 5.1 标题为“显式 L1”）；7 个脚本 `usage()` 改为输出连续注释块，`--help` 不再混入 `set -euo pipefail`；`/certs` 最小挂载与日志扫描说明同步 |
| 6. T11 未做/可选项 | 未做（不阻塞） | 连接器包冒烟临时 PAT 结束自动撤销（`mint_pat.py` 仅向 stdout 输出 PAT、不返回 `pat_id`，需扩展其输出契约，T11 未纳入）；T07 B8 audit actor fallback 统一保持现状 |

T11 明确未做：不重构 `backend.py`/`ManagePage.tsx`、不统一 audit actor fallback、不新增接口/字段/错误码、不改业务规则；未修改 `docs/current.md`、ADR、`spec/`；未修改 `docs/acceptance-record.md`（由 T10 依据 T11 证据更新）。

---

## 4. 复现步骤与证据位置

### 4.1 从干净环境复现

前置条件与环境变量见 [deployment.md](deployment.md) 第 1、6 节；本机工具链可先执行：

```bash
source /home/lightning/work/feedstock/tmp/toolchain/env.sh
cd /home/lightning/work/feedstock/.worktrees/10-acceptance-docs   # 或任意位于 dd9aebd 基线的 worktree/主工作区
```

确保无其他 `feedstock` Compose 项目在运行（项目名统一为 `feedstock`；`e2e.sh` 默认会重置其数据卷）。然后：

```bash
# 1) 一键全量验收（默认重置数据卷与 tmp/e2e；会丢本地数据）
bash scripts/e2e.sh --with-gates

# 2) 或分步执行：
bash scripts/dev-up.sh
bash scripts/e2e-backend.sh --skip-dev-up      # 后端闭环；产出 tmp/e2e/e2e-state.json
bash scripts/package-connector.sh --smoke      # 连接器打包 + 解压 + 冒烟
bash tests/web/run.sh                          # Web E2E（复用 state）
python3 tests/e2e/logscan.py --extra-log tmp/e2e-run/web.log   # 单步日志扫描（e2e.sh 会额外传入 package/smoke/Web 连接器日志并自动合并 Web 夹具）
PG_PORT=55439 bash tests/center/run.sh -count=1 ./...
bash scripts/contract-check.sh
(cd src/embedding && uv run pytest -q)
(cd web && npm run check)
```

- 复跑前如栈仍在运行：`scripts/e2e.sh` 会先重置；只重跑 Web 时可直接 `bash tests/web/run.sh`（需栈与 state 仍在）；只重跑后端用 `bash scripts/e2e-backend.sh --fresh`。
- 预期结果（与 T11 最终运行一致）：`tmp/e2e-run/summary.log` 结论“全绿”、退出码 0；后端 `report.json` `passed=60 failed=0`（`run_id` 每次不同）；Web `web-e2e-report.json` `stats.unexpected=0/skipped=0/flaky=0`；`logscan.json` `passed=true`、`counts={}`、`web_setup_loaded=true`；Go 顶层测试 94（61+33）；契约 210 + 连接器 97；embedding 74；Web 66。
- 日志扫描说明：T11 起 `logscan.py` 自动读取 `tmp/e2e/web-e2e-setup.json` 与 `.browser-tmp/out/web-e2e-setup.json`（存在才读），也可用 `--web-setup`/`--extra-secrets` 显式指定；`--help` 可查看参数。`e2e.sh` 会把 Web/打包/连接器日志与 `.browser-tmp/out/*.log` 一并传入扫描。
- 若需使用非默认 center 端口，按 `docs/deployment.md` 示例用 `CENTER_PORT=8444`（不要用 9443，连接器固定 9443）。
- 单独复跑失败时按 `tmp/e2e-run/summary.log` 的失败诊断与 `deployment.md` 第 12 节排查；不要手工改 `tmp/e2e` 状态后继续用旧数据卷。

### 4.2 本次证据位置（均为本地、未提交；复跑会重新生成）

**最终运行证据（T11，`.worktrees/11-review-followup/` 下）：**

| 证据 | 路径 | 说明 |
| --- | --- | --- |
| 阶段汇总 | `.worktrees/11-review-followup/tmp/e2e-run/summary.log` | 各阶段 OK/FAIL、耗时、后端与日志扫描摘要、连接器包摘要（2026-12-15 13:28:48 CST） |
| 全量控制台 | `.worktrees/11-review-followup/tmp/t11-e2e-manual.log` | T11 `e2e.sh --with-gates` 原始控制台输出 |
| 各阶段日志 | `.worktrees/11-review-followup/tmp/e2e-run/{reset,dev-up,backend,package,web,logscan,go-test,contract-check,embedding-test,web-check}.log` | 本次运行完整输出（脱敏） |
| 后端用例明细 | `.worktrees/11-review-followup/tmp/e2e/report.json`（`run_id=339ccf`） | 60 例 pass/fail、耗时（4.8 为 199ms）、内部日志扫描结果（`web_setup_loaded=true`） |
| 日志扫描 | `.worktrees/11-review-followup/tmp/e2e/logscan.json` | 7 来源、88 条字面量/8 类 + 5 类兜底、`web_setup_loaded=true`、0 命中 |
| Web 报告 | `.worktrees/11-review-followup/.browser-tmp/out/web-e2e-report.json`、`web-e2e-summary.txt`、`web-e2e-html/index.html`、`screenshots/`（58 张）、`downloads/`、`playwright-artifacts/`（全绿时无失败 trace/截图，仅 `.last-run.json`）、`web-e2e-setup.json`（一次性夹具，0600，勿外传） | Playwright 结果、截图与下载校验夹具 |
| 连接器包 | `.worktrees/11-review-followup/tmp/connector-package/feedstock-connector-linux-x86_64.tar.gz`、`package-info.txt`、`smoke-connector.log` | 包大小 43,926,751 字节、sha256 `a238f88b…5bf3c7`、解压验证/冒烟结果 |
| T11 手工/专项验证 | `.scratch/mvp-v1/tickets/11-review-followup.md` Comments + 上述日志 | `go vet`/`gofmt`/`bash -n`/`py_compile`/`--self-test`、`compose config`、`/certs` 3 文件、`stop_e2e_connector` 定向验证（记录更新时复核 `/certs` 与 center healthy） |

**T10 早先交叉验证证据（历史，`.worktrees/10-acceptance-docs/` 下）：**

- `.worktrees/10-acceptance-docs/tmp/e2e-run/summary.log`（`run_id=547a62`，13:11:36 CST）、`tmp/e2e-run/*.log`、`tmp/e2e/report.json`、`tmp/e2e/logscan.json`、`.browser-tmp/out/`、`tmp/connector-package/`、`tmp/t10-contract-before-go.log`、`tmp/t10-e2e-console.log`。
- 该目录保留为本记录的历史/交叉验证，不替代 T11 最终证据；`.worktrees/11-review-followup` 在交付清理后可能被移除，T11 证据若需长期保留请在清理前归档（勿提交 `tmp/`/`.browser-tmp/`/证书/密钥/state/报告）。

> 上述产物均被 `.gitignore` 忽略；`tmp/e2e/e2e-state.json`、`connector.json`、`scan-secrets.json`、`web-e2e-setup.json` 含当前有效密码/凭据或一次性夹具（权限 `0600`），仅限本机验收，不提交、不贴入聊天/工单；验收结束可 `bash scripts/dev-down.sh --volumes --purge` 清理。

---

## 5. 未完成/延后项与不宣称事项

以下事项**未在本轮完成**，本记录不宣称其通过：

1. **真实业务语料领域验收（L5）未完成**：未使用真实业务语料，未运行公开中文检索基准（如 C-MTEB）；检索质量仅在 16 文档/18 查询合成回归集（[embedding-eval.md](embedding-eval.md)）与 E2E 合成项目上验证。**不宣称领域检索验收通过**；需使用方按接入标准提供语料后按 `acceptance.md` §6.3 补做，并记录模型版本。
2. **Windows/macOS 连接器未验证**：仅完成 Linux 构建、打包、解压、启动、接入冒烟；POSIX wrapper、`rename`/`fsync` 语义、权限与路径规则未在 Windows/macOS 验证。
3. **Edge 人工验收未执行**：Web 仅完成 Chrome 自动化（Playwright，`ignoreHTTPSErrors` 仅测试用）；Edge 人工路径与真实 CA 信任环境下的 HTTPS 下载未人工确认（步骤见 [web.md](web.md) 第 7 节）。
4. **真实 CA 浏览器信任未验证**：自动化通过 `ignoreHTTPSErrors` 忽略证书错误；把 `tmp/certs/ca.crt` 导入系统/浏览器受信任根后的实际访问与下载未人工验收。
5. **systemd 服务化未自动化验证**：仅文档给出 Linux 单元示例（[deployment.md](deployment.md) §7.4）；未验证服务安装/升级/签名/发布、Windows Service/launchd。
6. **范围外能力**（本轮不做/不验收）：备份恢复、登录失败锁定、取数回执、项目 ZIP、HTTP Range/断点续传、字段级脱敏、L3/L4、MCP、检索 CLI/SKILL、SSO/MFA、连接器 IP 白名单、系统配置 API/界面、数据删除。
7. **真实栈时间旅行覆盖不全**：E2E 用 `CLOCK_OFFSET` 覆盖 5 分钟 ticket、60 秒离线、7 天待审批；**90 天 active 授权过期**、30 分钟 access / 8 小时 refresh TTL 未在真实栈用时间旅行验证（由 Go 单元/集成测试覆盖）。
8. **跨设备取数未做真实多机验收**：本轮以本机回环 + 主机非回环 IP 负向来源验证为主；跨设备证书 SAN/防火墙/可达性按 [deployment.md](deployment.md) 第 11 节人工验证。
9. **T11 未做可选项**：连接器包冒烟临时 PAT 结束自动撤销（需扩展 `mint_pat.py` 输出契约）；T07 B8 audit actor fallback 统一保持现状。
10. **合规/交付性人工项**：初始 admin 密码安全渠道交付与首次改密的人工确认由部署/验收人执行（本地验收用 `tmp/compose.env` 仅用于自动化复现）。
11. **最终签字**：本记录由 T10 依据 T11 在 `dd9aebd` 代码树上的最终全量复跑证据更新；最终验收确认/签字、T10 文档更新提交合入集成分支及 `integration/mvp-v1` 合入 `main` 由 lead/验收人完成。

### 验收层级口径（最终基线 `dd9aebd`）

| 层级 | 本次状态 |
| --- | --- |
| L0 契约 | 通过：契约测试 210、生成物无漂移/编译、跨语言快照向量（contract-check） |
| L1 单元/组件 | 通过：`src/core` 33 + 连接器 97 + embedding 74 + Web 66 + Go 集成内单元断言 |
| L2 集成 | 通过：`tests/center` 61 个（真实 PostgreSQL + TLS HTTP，含 T11 新增 `TestIngestFailureKeepsExistingGrant`）与连接器/E2E 集成 |
| L3 后端闭环 | 通过：真实 Compose 栈（center + PG + 真实 embedding + 真实连接器）后端 E2E 60/60（`run_id=339ccf`），含失败接入授权不变、跨设备取数语义/重启/离线/时钟偏移；不依赖 Web |
| L4 真实环境/运维 | 部分通过：Linux/WSL2 本机 Compose 部署、自建 CA TLS、打包/解压/冒烟自动化通过；最小证书挂载与精确连接器停止已验证；真实 CA 浏览器信任、Edge、Windows/macOS、systemd 未完成 |
| L5 质量评估 | 未完成：仅合成回归集评测；真实业务语料领域验收未完成 |

---

## 6. 已知限制、契约缺口与遗留风险

1. **Web 契约缺口（不扩接口，按已知限制处理）**：`Grant` 响应缺创建者/项目 ID/申请期限；`Connector` 无凭据状态字段；`/users/list` 仅管理员；`access_status`/`is_admin` 依赖 T01 补充字段并做安全降级；审计 `project.update`/`file.update` 依赖后端写入。前端降级与影响详见 [web.md](web.md) §8.2；最终 Web 15/15 通过，未发现阻塞性缺陷。
2. **T07 遗留（详见 T07 ticket Comments 与 `notes/implementation.md`）**：
   - A3 混合密级按“项目文件记录集合（含已移出快照但保留的记录）∪ `project_max_classification`”保守判定；
   - A4 改密撤销全部 session/refresh 并清除 cookie、旧会话立即失效；但不维护 JWT 黑名单，改密前已签发的无状态 access JWT 在剩余 TTL（约 30 分钟）内仍可能有效；PAT 按约定不因改密撤销；
   - A5 审批自由文本只写入内部列 `grants.decision_reason`，不暴露到 `Grant` API；审计 reason 固定机器码；
   - A1 admin 对 hidden 文件按契约为 `requestable`，Web 通用规则显示“申请访问”（服务端拒绝），未做 admin 只读提示（体验优化，不阻塞验收）；
   - B8 audit actor fallback 未统一（既有测试断言未知用户登录失败为 `system/auth`），保留现状；T11 明确不在范围。
3. **T11 遗留/说明**：
   - 日志扫描 `pattern:jwt` 为通用三段 JWT 兜底；本次 0 命中；若未来日志中出现合法 JWT 形态字符串将被判命中（安全默认，需人工确认）；
   - Web 夹具默认读取 `tmp/e2e/web-e2e-setup.json` 与 `.browser-tmp/out/web-e2e-setup.json`；当前 Web 测试实际写入后者（前者为兼容路径），T11 已按“存在才读、按顺序合并”实现；
   - T11 未做：连接器包冒烟临时 PAT 自动撤销（`mint_pat.py` 输出契约需扩展）、B8 fallback 统一；
   - 小项（不影响行为）：`scripts/package-connector.sh` 日志中 `wrapper` 标签与路径拼接显示为 `wrapper/home/...`（仅日志展示；T11 未改）；`tests/e2e/backend.py` 5.1 标题残留已由 T11 清理。
4. **连接器实现偏差**（详见 [connector.md](connector.md) §8、§10）：`project_id` 不落本地（按 `project_name + path + content_hash` 定位）；本地字段校验错误码与中心不同（本地 `validation.failed`、中心 `ingest.invalid_snapshot`）；ticket 先核销后校验本地 blob，本地失败需重新签发；单进程独占 `storage_dir` 假设；历史 blob/manifest 不自动清理；大文件取数读两遍 blob。
5. **检索/模型相关**：语义检索断言依赖真实模型 `BAAI/bge-small-zh-v1.5`、`model_version=bge-small-zh-v1.5-1` 与阈值 `SEMANTIC_MIN_SCORE=0.45`；更换模型/版本/阈值后需复核 E2E 断言与索引重建（[embedding.md](embedding.md) §4）。英文缩写/短语检索为 bge 已知弱项，依赖 hybrid 关键词兜底；`Q3 roadmap` 类查询在回归集中排第 3。 **后续变更（T20/T21，非本次验收时点）**：项目检索文本已纳入项目名称/标签；默认语义阈值先校准为 0.60（T20），后经语义召回率评测（56 正例 + 4 反例；Recall@5 98.2% @0.50）回调为 0.50（T21，召回优先）；E2E 与冒烟已按新口径复跑，见 `.scratch/mvp-v1/tickets/20-search-project-text-threshold.md`、`21-semantic-recall-eval.md` 与 [semantic-recall.md](semantic-recall.md)。 **T22（2026-12-16）**：检索改为摘要向量 + 元数据向量 + 名称/标签/路径词法的 8 通道加权 RRF，新增查询参数与 `center reindex`；E2E 60/60、Web、门禁与 32 项演示冒烟全绿；演示集 semantic/hybrid Recall@5 100%、Recall@1 98.2%、反例 1/4；公开集 EcomRetrieval 校准 RRF nDCG@10 58.19（dense 基线 55.71/56.86）。详见 [design/semantic-recall.md](design/semantic-recall.md)、[ADR-0009](adr/0009-descriptor-multivector-rrf-recall.md) 与 [semantic-recall.md](semantic-recall.md)。
6. **MVP 检索实现**：应用层加载可见项目/文件并计算余弦（未做 SQL 侧向量索引下推）；无检索缓存、无中文分词（keyword 为子串匹配）；数据量增大后需按 ADR-0002 评估。
7. **无备份恢复/自动清理**：`e2e.sh` 默认重置数据卷；MVP 无备份恢复、无删除入口、无自动清理；真实数据请勿用于共享验收环境（[deployment.md](deployment.md) §10）。
8. **分支状态**：`integration/mvp-v1` 最终基线为 `dd9aebd`（T01–T11 已合入），尚未合入 `main`；T10 本次文档更新提交位于 `t10-acceptance-docs` 分支（基于 `dd9aebd`，无代码变更），由 lead fast-forward 合入集成分支后再合入 `main`。`main` 当前不包含 T01–T11 的改动；本次验收只针对 `integration/mvp-v1` 的 `dd9aebd` 基线。
9. **记录更新方法**：本记录由 T10 依据 T11 最终全量复跑证据更新，**未由 T10 重跑完整 E2E**；T10 早先 `b059c55` 复跑保留为交叉验证（§2.2）；若 T11 证据目录被清理，复跑步骤见 §4.1 可重新生成。

---

## 7. 验收结论

- **通过（平台与功能验收；最终基线 `dd9aebd`）**：T11 在 `dd9aebd` 代码树（`c38f3a8`）上实际执行 `bash scripts/e2e.sh --with-gates` 全绿——后端 E2E 60/60（`run_id=339ccf`）、Web Chrome 自动化 15/15、日志敏感扫描 0 命中（7 来源、88 条字面量/8 类 + 5 类兜底模式、`web_setup_loaded=true`）、连接器包 Linux 冒烟通过、Go 94（61+33）/ 契约 210 + 连接器 97 / embedding 74 / Web 66 门禁全绿；`acceptance.md` §4.1 全部条目与 `current.md` 第 2–12 章自动化可验部分均有对应证据（第 3 节），T07 修复项复核通过（A1–A5、B6–B7；B8 部分），T11 复核修复项（§3.5）验证通过。
- **T10 记录更新说明**：本记录由 T10 在 `dd9aebd` 上依据 T11 同一代码树的最终复跑证据更新（未重跑完整 E2E）；T10 早先在 `b059c55` 上的全量复跑（`run_id=547a62`）结果与 T11 一致（仅 Go 93→94 与扫描/断言增强），作为历史交叉验证保留。
- **未通过/未完成**：L5 真实业务语料领域验收未完成；Windows/macOS 连接器、Edge 人工验收、真实 CA 浏览器信任、systemd 服务化、跨设备真实多机取数未完成；范围外能力不承诺（第 5 节）。**不宣称领域检索验收通过。**
- **建议**：lead 将 T10 文档更新提交 fast-forward 合入 `integration/mvp-v1`（最终 tip 将为 T10 文档提交，代码树保持 `dd9aebd`），并确认最终签字与合入 `main`；使用方后续按 `acceptance.md` §6.3 组织真实语料完成 L5 领域验收，并补做 Edge/真实 CA 人工验收。

---

*记录生成：2026-12-15 · T10 implementer（首次，基于 `b059c55` 的实际复跑）· 最终更新：2026-12-15 · T10 implementer（依据 T11 在 `dd9aebd` 代码树的最终全量复跑证据；T10 未重跑完整 E2E）· 验收执行：T11 最终全量运行（`.worktrees/11-review-followup`，`run_id=339ccf`）· 最终确认：lead/验收人。*

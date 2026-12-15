# feedstock MVP 验收记录（T10）

> 验收日期：2026-12-15（Asia/Shanghai）
> 验收基线：`integration/mvp-v1` = `b059c55`（T01–T09 全部合入，含 T07 修复 `f6554b6`）
> 本次运行：worktree `.worktrees/10-acceptance-docs`（分支 `t10-acceptance-docs`，运行时 HEAD `b059c55`；T10 仅文档变更）
> 运行范围：**全量验收**（真实 Compose 栈行为 + Web Chrome 自动化 + 日志扫描 + 连接器打包 + 代码门禁）
> 验收结论：**平台与功能验收通过**（L0–L3 自动化与 Linux/WSL2 本机 L4 自动化部分全绿；后端 E2E 60/60、Web E2E 15/15、日志扫描 0 命中、代码门禁全绿）；**L5 领域检索验收未完成**，不宣称领域检索验收通过；未完成/延后项见第 5 节。

相关文档：[当前业务规则](current.md)、[功能验收方式](design/acceptance.md)、[部署与验收手册](deployment.md)、[Web 界面](web.md)、[连接器](connector.md)、[Embedding 评测](embedding-eval.md)、[Worktree 与分支](design/worktrees.md)。

---

## 1. 概要

### 1.1 日期与提交

| 项 | 值 |
| --- | --- |
| 验收日期 | 2026-12-15（运行窗口 13:07:38–13:11:36 CST；后端 E2E 起始 `2026-12-15T05:08:46Z`） |
| 集成分支基线 | `integration/mvp-v1` = `b059c55`（`docs(ticket): T07 集成加固完成，记录逐条修复与全量回归证据`） |
| 本次运行提交 | worktree `.worktrees/10-acceptance-docs` 的 HEAD = `b059c55`（T10 仅文档变更，未改实现/契约；文档提交见 `t10-acceptance-docs` 分支 git log 与 T10 ticket Comments） |
| 集成分支状态 | T01–T09 均已合入；`main` 尚未合入集成分支（`main` 在集成分支创建后另有文档提交 `6195d74`、`9282c14`），最终合入 `main` 由 lead 执行；本记录只代表 `integration/mvp-v1` 的 `b059c55` 基线 |
| 未改动 | `docs/current.md`、ADR、`spec/`、业务实现代码；T10 只改 `README.md`、`docs/acceptance-record.md`、`docs/README.md`、`docs/design/worktrees.md`、`docs/design/acceptance.md` 与本 ticket 文件 |

### 1.2 环境

| 项 | 值 |
| --- | --- |
| 主机/系统 | Linux 6.6.87.2-microsoft-standard-WSL2（WSL2，x86_64）；Ubuntu 22.04.5 LTS；28 逻辑 CPU；15 GiB 内存 |
| Docker / Compose | Docker 29.7.2；Docker Compose v5.5.0（`docker compose` 插件） |
| Go | go1.23.6 linux/amd64 |
| Node / npm | Node v22.22.2；npm 10.9.7 |
| Python / uv | embedding 容器 Python 3.12.16；uv 0.11.15；契约测试使用 `tmp/contract-venv`（Python 3.12，由 `scripts/contract-check.sh` 创建）；宿主机 `python3` 3.10.12 仅作脚本/测试辅助 |
| Embedding 模型 | `model_id=BAAI/bge-small-zh-v1.5`、`model_version=bge-small-zh-v1.5-1`、`dimension=512`（运行期 `/healthz` 实测）；fastembed 0.10.0（ONNX Runtime CPU）；缓存快照 revision `46fbe35fd4374a00fee7de77dfddaeb6dd6a2c59`（见 [embedding-eval.md](embedding-eval.md)）；Compose 运行期 `HF_HUB_OFFLINE=1` |
| 浏览器 / 驱动 | Google Chrome 155.0.8059.39；Playwright `@playwright/test` 1.64.0（全局 `/opt/dsh-e2e/node_modules`） |
| 镜像 | `feedstock-center:local` 234 MB、`feedstock-embedding:local` 768 MB、`pgvector/pgvector:pg16` 445 MB、`node:20-slim` 200 MB、`python:3.12-slim` 119 MB；本次主要构建层已缓存（dev-up 14s） |
| 网络/源 | 首次构建需经 `goproxy.cn`、PyPI、npm、`hf-mirror.com`；本次沿用已构建镜像（embedding 模型已烘焙），dev-up 14s |
| 端口/时钟 | center `https://localhost:8443`；连接器 `https://localhost:9443`（E2E 期间由测试启动/停止）；`db`/`embedding` 不发布端口；运行结束时 `CLOCK_OFFSET=0s` |

### 1.3 夹具标识（合成数据）

本次验收**全部使用合成夹具**：不使用生产原文、真实业务语料、真实凭据或未脱敏个人信息；证据中不记录密码、PAT、连接器凭据、ticket、token 或原文。

- **固定种子（后端 E2E）**：`admin`（预置管理员）、`alice`（资源所有者）、`bob`（普通用户/`运营组`成员）、`charlie`（`运营组` owner）、`dave`（停用用户）；项目 `运营周会`（L1/L2 混合，含移除/恢复文件）、`研发知识库`（L1）、`管理员临时库`（admin 所有）；alice/bob 各自连接器 + 打包冒烟独立连接器；授权状态覆盖 `pending`/`active`/`rejected`/`revoked`/`expired`（启动时时钟偏移与惰性过期构造）。
- **Web E2E**：唯一运行前缀 `WebE2E-we2emxo8rmm92166-*`（6 个测试项目 `p1`–`p6`，L1/L2 混合）；2 个测试用户；测试专用第二连接器（随机空闲端口，测试结束停止并撤销 setup PAT）。
- **运行标识**：后端 E2E `run_id=547a62`；Web E2E `runId=we2emxo8rmm92166`。
- 内容均为合成标记（如“收入周报”“运营周会”“回款”等），仅用于行为断言；无真实业务数据。

### 1.4 运行范围

- **全量验收**：`bash scripts/e2e.sh --with-gates`，默认从干净状态重置 `feedstock` Compose 项目（数据卷 + `tmp/e2e`）后执行；包含后端闭环、连接器打包/冒烟、Web Chrome 自动化、日志扫描、Go/契约/Embedding/Web 代码门禁。
- 本次为 T10 在 `b059c55` 上的**实际复跑**（用于确认 T07 集成加固后基线无漂移），不是引用 T07/T09 的历史结果。
- 覆盖范围：`docs/design/acceptance.md` §4.1 全部条目与 `docs/current.md` 第 2–12 章的自动化可验部分；未覆盖/范围外见第 5、6 节。

---

## 2. 命令与结果

### 2.1 一键全量验收

```bash
source /home/lightning/work/feedstock/tmp/toolchain/env.sh
cd /home/lightning/work/feedstock/.worktrees/10-acceptance-docs
bash scripts/e2e.sh --with-gates
```

- **退出码 0，结论“全绿”**（`tmp/e2e-run/summary.log`，汇总时间 `2026-12-15 13:11:36 CST`；控制台全量输出在 `tmp/t10-e2e-console.log`，不提交）。
- 运行前：9443 空闲；8443 由既有 `feedstock` Compose 栈占用，由脚本 reset（`dev-down --volumes --purge`）先停止并清理数据卷与 `tmp/e2e`（保留 `tmp/compose.env`、`tmp/certs`）；运行结束自动停止连接器、恢复 `CLOCK_OFFSET=0s`，栈保留供人工检查。

| 阶段 | 结果 | 耗时 | 证据（本地、未提交） |
| --- | --- | --- | --- |
| reset（`dev-down --volumes --purge`） | OK：数据卷与 `tmp/e2e` 已重置 | 2s | `tmp/e2e-run/reset.log` |
| dev-up（构建/启动/健康） | OK：`https://localhost:8443` healthy | 14s（构建层已缓存） | `tmp/e2e-run/dev-up.log` |
| 后端 E2E（`tests/e2e/backend.py`） | **60 passed / 0 failed**（`run_id=547a62`，duration 49.9s） | 52s | `tmp/e2e-run/backend.log`、`tmp/e2e/report.json` |
| 连接器打包 + 解压 + 启动/接入冒烟 | OK：`feedstock-connector-linux-x86_64.tar.gz`（43,926,753 字节；sha256 `ebaf44d8…59480`）；`--help/--version`、`smoke: ok`、`connector_online: true`、`cli_ingest_status: unchanged` | 14s | `tmp/e2e-run/package.log`、`tmp/connector-package/package-info.txt` |
| Web E2E（Playwright + Chrome） | **15 passed / 0 failed / 0 skipped / 0 flaky**（6 suites，77.3s，58 张截图） | 81s | `tmp/e2e-run/web.log`、`.browser-tmp/out/web-e2e-report.json`、`web-e2e-summary.txt`、`screenshots/`、`web-e2e-html/` |
| 日志敏感扫描（compose + 连接器 + 步骤日志） | **0 命中**（7 个来源、8 类秘密 + `fspat_`/`fsc_`/`fst_` 前缀模式） | 0s | `tmp/e2e-run/logscan.log`、`tmp/e2e/logscan.json` |
| 门禁：Go 测试（`tests/center/run.sh -count=1 ./...`，`PG_PORT=55439` 临时库） | 全绿：`tests/center` 60 个 + `src/core/{apperr,auth,canonical,embedclient,policy}` 33 个（3+8+9+7+6） = **93 个顶层测试**；`tests/center` 42.5s | 48s | `tmp/e2e-run/go-test.log` |
| 门禁：`scripts/contract-check.sh` | 全绿：契约测试 **210 passed**；连接器 **97 tests / 97 pass**；SDK 生成物无漂移（openapi-typescript 7.13.0 / oapi-codegen v2.4.1）、TS 类型检查与 Go 编译通过；`src/core/canonical` 跨语言向量通过；跑后清理 `tmp/.sdk-gen` | 19s | `tmp/e2e-run/contract-check.log` |
| 门禁：embedding `uv run pytest -q` | **74 passed**（含真实模型用例） | 3s | `tmp/e2e-run/embedding-test.log` |
| 门禁：Web `npm run check` | 全绿：typecheck 通过、**66 tests / 66 pass / 0 fail**、build 通过 | 4s | `tmp/e2e-run/web-check.log` |

补充核对：

- 后端 E2E 内部日志敏感扫描（compose logs + 连接器日志）：0 命中（`report.json` 的 `log_scan.passed=true`）。
- 日志扫描来源：`compose_logs`、`connector_log`、`backend.log`、`web.log`、`package.log`、`smoke-connector.log`、`test-connector.log`；类别：`access_tokens`、`connector_credentials`、`jwt_secret`、`passwords`、`pats`、`raw_markers`、`refresh_tokens`、`tickets`。
- 额外验证“`contract-check.sh` 可先于 `go test`”：单独执行 `bash scripts/contract-check.sh`（rc=0）后，`tmp/.sdk-gen` 存在但 `go list ./...` 无 `tmp` 包、`go test ./src/core/canonical/ -count=1` 通过；随后清理 `tmp/.sdk-gen`（日志 `tmp/t10-contract-before-go.log`；`e2e.sh --with-gates` 也会在 contract-check 后清理）。
- 运行后工作树仅含 T10 文档变更与未跟踪的 `docs/README.md`；`tmp/`、`.browser-tmp/`、`web/dist`、`node_modules`、`dist-package` 均被 `.gitignore` 忽略。

---

## 3. 逐项证据

证据类型：`BE` = 后端 E2E 用例编号（`tmp/e2e/report.json`，60 例全过）；`Web` = `tests/web/e2e/` 规格（15 例全过）；`Go` = `tests/center` / `src/core` 测试；`CT` = `tests/contract` + 连接器测试；`Emb` = `tests/embedding`；`日志/打包` = 第 2.1 节对应阶段。

### 3.1 `docs/design/acceptance.md` §4.1 必须存在的行为验收

| # | 验收项 | 结论 | 证据 |
| --- | --- | --- | --- |
| 1 | 一条成功 HTTP 检索，结果满足定位与溯源字段要求 | 通过 | BE 6.1–6.6（无 q/关键词/语义/混合、过滤、分页、`matched_files`/`snippet`/`matched_by`、`access_status`/`access_summary`；卡片含 connector、project、summary、tags、最高密级、owner、updated_at、online）；Web `03-discover`（3 例） |
| 2 | 一条成功取数：ticket 签发、核销、流式返回与 ticket 审计；连接器不回传下载结果 | 通过 | BE 7.1（L1 直接取数：字节/hash/响应头）、7.3（L2：签发→直连连接器核销→完整字节与 hash；重复 409 `ticket.used`、并发仅一次成功、绑定不符 401 且不消费；`ticket.issue`/`ticket.redeem` 审计）、8.3（仅 ticket 签发/核销，无下载回执类动作/端点）；Web `05-grant-download`（下载事件、SHA-256 校验、文件名） |
| 3 | 至少一条越权请求被拒绝并留下审计 | 通过 | BE 7.1（bob 未授权 L2 → 403 + `ticket.issue` deny）、7.12（admin 读 L2 403 + 审计）、7.12b（admin 持有效授权对 hidden 仍 403 + deny）、8.1（普通用户管理端点 403；可见但无权改摘要 403 + `file.update` deny；不可见资源 404）、6.7/7.7（hidden 404/401） |
| 4 | 账户管理验收：用户创建/停用、组、连接器凭据、PAT、初始密码与改密、密码策略、管理员保护 | 通过 | BE 1.1–1.9、2.1–2.3、10.1–10.3、12.1；Web `01-auth`（2 例）、`02-pat-connectors`（2 例）、`06-users-groups-audit`（用户/组）；Go `tests/center/auth_test.go`、`users_groups_test.go` |
| 5 | 服务端拒绝 L2 原文、hidden 资源、停用用户、撤销/过期授权、重复 ticket | 通过 | BE 7.1（未授权 L2）、7.5（ticket 过期 401 `ticket.expired` + deny）、7.7（hidden 文件：旧 ticket 401、新 ticket 404）、7.8（撤权后旧 ticket 401 `ticket.invalid`、新签发 403）、7.12b（hidden 阻断非 owner，含 admin）、10.1（停用用户已发 ticket 核销 401）、7.3（重复 ticket 409）；6.7（hidden 不可见） |
| 6 | L1 public 资源可被检索发现、登录用户可直接取数，并留下审计记录 | 通过 | BE 5.1（`研发知识库` L1 public）、6.2/6.3（bob 可见、`access_status=direct`）、7.1（bob 直接取 L1 并校验字节/hash/响应头、`ticket.issue`/`ticket.redeem` 审计） |
| 7 | 密级变更尝试被拒绝：整次接入失败，上一版快照和授权保持不变 | 通过 | BE 4.8（中心独立校验：已有文件 L2→L1 → 422 `ingest.classification_change`；失败后 `updated_at`/文件 hash 不变；`ingest.submit` deny 审计 reason=`ingest.classification_change`）；BE 4.5（L3/L4、hash 不匹配等整次失败）；BE 5.3（高于项目最高密级被拒、快照不变）；Go `tests/center/ingest_test.go` 失败回滚断言（项目/文件/版本/授权/向量不变）；BE 7.4/7.8（既有授权在快照移除/恢复与撤销场景按规则保留或失效） |
| 8 | 管理权不能继续转授；管理员不能给自己授权或审批自己作为受益人的申请 | 通过 | BE 7.10（普通用户申请 `manage_grants`/为他人或组申请 403；owner 自申 422/403）、7.11（项目/文件级管理权边界；管理者不可转授）、7.12（admin 不能自授权/审批自己为受益人；admin 不能读 L2） |
| 9 | 连接器离线时取数失败；恢复后状态正确 | 通过 | BE 7.6（`CLOCK_OFFSET=8m` + 停连接器：`online=false`、fetch-ticket 409 `connector.offline` + deny 审计；重启连接器/恢复时钟后 online、取数成功、数据保留）；Web `05-grant-download` 离线用例（标记离线、下载失败展示 problem、不触发保存） |
| 10 | 连接器 CLI 只提供本机接入命令；连接器写入具备原子性 | 通过 | CT 连接器 97 tests（CLI 命令面/退出码/stdin/`--pat`/`FEEDSTOCK_PAT`；`tmp/`+`rename` 原子写、并发读者、`pending` prepared/submitted 崩溃恢复、本地并发 409、非回环来源 403）；BE 4.1–4.4（CLI 接入 created/unchanged/updated、移除/恢复）、4.5–4.7（本地负向/凭据/非回环）、5.4–5.6（中心不可用重试、并发冲突）；打包冒烟（解压包 CLI `unchanged`） |
| 11 | Web 下载走中心 ticket + 连接器取数（Chrome 自动化、Edge 人工；不作为后端闭环依赖） | 通过（Chrome 自动化）；Edge 人工待做 | Web `05-grant-download`（L2 申请→审批→浏览器下载→SHA-256 校验→撤销后失败；L1 直接下载；拒绝/撤回；离线失败）；后端闭环 BE 独立于 Web 完成；Edge 人工未执行（见第 5 节） |

### 3.2 `docs/current.md` 章节追踪

| `current.md` 章节 | 结论 | 主要证据 |
| --- | --- | --- |
| 2 账户与登录 | 通过（自动化可验部分） | BE 1.1–1.9（初始密码/强制改密/改密撤销全部会话与 cookie、PKCE/JWT 声明、PAT 生命周期、登录失败 deny 审计、用户创建/停用）、2.3（连接器凭据重置/撤销）、10.1–10.3（停用即时失效、重置密码强制改密、admin 保护）、10.3（登出撤销 session/refresh）；Web `01-auth`、`02-pat-connectors`、`06-users-groups-audit`；Go `auth_test.go`（TTL/过期/PKCE/refresh 轮换/会话） |
| 3 用户组、角色与访问控制 | 通过 | BE 2.1（组创建/成员/组 owner 权限边界）、6.2（L1/L2 访问状态）、6.7（restricted/hidden 矩阵与授权生效/撤销）、7.8（撤权）、7.9（组授权动态：离组失效/重入恢复/撤销失效）、7.11（项目/文件级管理权）、7.12/7.12b（admin 约束与 hidden 阻断）、8.1（越权）；Go `policy` 6 tests + `tests/center/policy_integration_test.go`、`t06_audit_scope_test.go`；Web `03-discover`、`04-manage` |
| 4 资源与项目模型 | 通过 | BE 4.1–4.4（created/unchanged/updated、同路径 `file_id` 不变、移除/恢复同一 `file_id`、移除后对所有 API 不可见）、4.8/5.3（密级固定/最高密级）、7.4（L2 文件移除/恢复后授权继续生效）；Web `04-manage`（树/详情/编辑边界/无删除入口） |
| 5 数据接入 | 通过 | BE 4.1–4.8（来源/凭据/串行/幂等/冲突、空列表、L3/L4、密级继承与变更拒绝、高于最高密级、原子切换、失败回滚、所有权/管理权）、5.1–5.6（第二项目、admin 项目、中心不可用重试、并发冲突）；CT 连接器 97 tests（本地校验/原子写/恢复/并发）；Web `04-manage`；Go `ingest_test.go` |
| 6 连接器 | 通过 | BE 2.2–2.3（创建/查看/重置/撤销凭据）、3.1–3.2（心跳 online、字段、CORS 预检）、7.6（离线/恢复）；打包冒烟（解压包启动→online→CLI 接入 unchanged）；Web `02-pat-connectors`、`05-grant-download` 离线；CT 心跳/CLI/敏感信息测试 |
| 7 数据发现 | 通过（合成回归集；L5 未完成） | BE 6.1–6.7（无 q 排序、keyword/semantic/hybrid、snippet、过滤 AND、分页、restricted/hidden、embedding 不可用 503 不降级）；Web `03-discover`（3 例，含真实 embedding 语义/混合与 hidden）；Embedding 评测 18 查询/16 文档合成集（见 [embedding-eval.md](embedding-eval.md)）；**领域检索验收未完成** |
| 8 授权与审批 | 通过 | BE 7.2（申请→待办→批准→状态更新）、7.8（撤销）、7.9（组授权动态）、7.10（批量/混合密级/跨 owner/自申/越权申请）、7.11（管理权授予/边界/强制撤销/文件级）、7.12（拒绝与 admin 约束）、7.13（7 天待审批过期 `grant.expire`）、T07 A3/A5；Web `05-grant-download`（申请-审批-拒绝-撤回）、`04-manage`、`06-users-groups-audit`；Go `grants_*_test.go` |
| 9 取数 | 通过 | BE 7.1、7.3（ticket 签发/核销/一次性/并发/绑定）、7.4、7.5（5 分钟过期）、7.6（离线）、7.7（hidden）、7.8（撤权）、7.9（组动态）、7.12b（hidden 授权阻断）、10.1（停用用户）；8.3（无下载回执）；Web `05-grant-download`（浏览器直连、hash 校验、失败处理） |
| 10 数据管理与运营界面 | 通过（Chrome 自动化）；Edge 人工待做 | Web `04-manage`（文件夹树/详情/编辑/授权入口/无删除）、`05-grant-download`（申请/审批/撤销/下载）、`06-users-groups-audit`（用户/组/审计/无权限）、`02-pat-connectors`、`01-auth`；Edge 人工步骤见 [web.md](web.md) 第 7 节，未执行 |
| 11 审计 | 通过 | BE 8.1（越权 deny 审计）、8.2（admin/owner/普通用户查询范围）、8.3（字段完整、无敏感信息、不可经 API 修改/删除、取数只记 ticket 签发/核销、关键动作覆盖）、11.1（审计事件敏感扫描 0 命中）；Web `06-users-groups-audit`（范围/过滤/分页/字段/q 不落审计/无敏感）；Go `audit_test.go`、`t06_audit_scope_test.go` |
| 12 主业务链路 | 通过 | BE 4.1（接入 `运营周会`）→ 6.1–6.4（检索）→ 7.2（申请/审批）→ 7.3（ticket 取数），以及 4.5/4.7/7.1/7.12/8.1 等越权分支；Web `05-grant-download` 走完整浏览器链路（登录→发现→申请→待办批准→下载校验→撤销） |

### 3.3 关键主题证据索引

- **检索/溯源**：BE 6.1–6.6；Web `03-discover`；结果字段与 `snippet`/`matched_by`/`access_status`/`access_summary` 断言；检索审计 `search.execute` 不记录 `q`（BE 8.x、Web 审计用例）。
- **取数 ticket**：BE 7.1、7.3–7.9、7.12b；ticket 5 分钟有效期（`CLOCK_OFFSET=6m`）、一次性、并发、绑定校验、二次检查（撤权/hidden/hash/停用）；`ticket.issue`/`ticket.redeem` 审计；无下载回执。
- **越权拒绝与审计**：BE 7.1、7.12、7.12b、8.1；Web `03-discover`/`04-manage`/`06-users-groups-audit` 的直接 API 403/404 断言；Go `policy`/`audit` 测试。
- **账户管理**：BE 1.1–1.9、2.1–2.3、10.1–10.3；Web `01-auth`、`02-pat-connectors`、`06-users-groups-audit`；Go `auth_test.go`、`users_groups_test.go`。
- **组/矩阵**：BE 2.1、6.2、6.7、7.8、7.9、7.11、7.12、7.12b；Go `policy` 与 `policy_integration_test.go`；Web `03-discover`、`04-manage`、`06-users-groups-audit`。
- **资源模型**：BE 4.1–4.4、4.8、5.3、7.4；Web `04-manage`（树/详情/编辑/无删除）；Go `ingest_test.go`、`catalog_test.go`。
- **接入负向**：BE 4.5（空列表/L3/L4/hash 不匹配/缺文件/字段/重复 path）、4.6（凭据组合）、4.7（非回环 + 伪造转发头）、4.8（中心独立校验：结构/版本/算法/空列表/L3/L4/hash/字段/密级变更）、5.3（高于最高密级）、5.4（中心不可用 503）、5.5/5.6（并发冲突）；CT 连接器本地负向测试。
- **连接器**：BE 2.2–2.3、3.1–3.2、7.6；打包冒烟；Web `05-grant-download` 离线；CT 97 tests；`docs/connector.md`。
- **发现**：BE 6.1–6.7；Web `03-discover`；[embedding-eval.md](embedding-eval.md)（合成回归集，非领域验收）。
- **授权审批**：BE 7.2、7.8–7.13；Web `05-grant-download`、`04-manage`；Go `grants_*_test.go`。
- **管理界面**：Web `04-manage`、`05-grant-download`、`06-users-groups-audit`、`02-pat-connectors`、`01-auth`（Chrome 自动化）。
- **审计**：BE 8.1–8.3、11.1；Web `06-users-groups-audit`；Go `audit_test.go`、`t06_audit_scope_test.go`；日志扫描 0 命中。
- **主链路**：BE 4.1 → 6.x → 7.2 → 7.3（后端闭环）；Web `05-grant-download`（浏览器完整链路）；越权分支 7.1/8.1。
- **Web 关键流程**：15 条 Playwright 规格全部通过——登录/首次改密/密码策略/PKCE S256/刷新/登出/无 token 泄漏；重置后强制改密/停用即时失效/重新启用/admin 保护；PAT 与连接器凭据一次性、撤销；发现（关键词/过滤/分页/空态/详情、真实 embedding 语义与混合、hidden）；管理（树/详情/编辑、无删除、委托管理权边界）；申请-审批-下载-校验-撤销、拒绝/撤回、离线失败；用户/组/审计/错误与离线恢复。
- **日志扫描**：`tmp/e2e/logscan.json`：7 来源、8 类秘密 + token 前缀模式、0 命中；BE 11.1 审计事件扫描 0 命中；`tests/e2e/logscan.py` 只输出类别/数量。
- **连接器打包**：`tmp/connector-package/package-info.txt` + `smoke-connector.log`：Linux 包 43,926,753 字节、sha256 `ebaf44d8…59480`、解压后 `--help/--version` 通过、启动上线、包内 CLI 对 `研发知识库` 提交 `unchanged`、停止；打包耗时 14s（含连接器构建、打包、自检、冒烟）。

### 3.4 T07 修复项复核

| 项 | 复核结论 | 本次证据 |
| --- | --- | --- |
| A1 hidden 资源原文访问（hidden 阻断非 owner，含 admin 与持有效授权者；owner 可取；admin 可看描述符） | 通过 | BE 7.12b（admin 持有效 `fetch_raw` 对 hidden 403 + deny 审计；owner 200；恢复 public 后授权重新生效）、7.7、6.7、7.12；Web `03-discover` hidden（admin hidden L1 `requestable`、fetch-ticket 403、owner 200）；Go `policy`/`catalog`/`tickets` 相关测试 |
| A2 文件级 `manage_grants` 不能修改文件摘要 | 通过 | BE 7.11（文件级管理权只管理该文件授权；改摘要/改 discoverability 403 且摘要不变；项目级管理权仍可改摘要）；Web `04-manage`（文件级管理者无编辑入口、直接 API 403）；Go `policy`/`catalog` 测试 |
| A3 混合密级项目不能用项目级 `view`/`fetch_raw` 一笔覆盖 | 通过 | BE 7.10（混合密级项目级 view/fetch_raw 均 422 `validation.failed` + `grant.create` deny reason=`mixed_classification`；混合批量同样 422；项目级 `manage_grants` 仍按最高密级审批）；Go `grants_create_test.go` |
| A4 改密后当前会话结束 | 通过 | BE 1.4（当前与其他会话均失效、cookie 清除、旧会话不能 `/auth/me`/`/oauth/authorize`/取数、旧密码失效、新密码可登录）、1.7-*、10.2；Web `01-auth`（改密后自动重新登录并 PKCE）；Go `auth_test.go` |
| A5 审批自由文本不得进入审计 reason | 通过 | BE 7.12（拒绝原因“验收拒绝”只落 `decision_reason`；`grant.reject` 审计 reason=`rejected` 且不含自由文本）、8.2/8.3；Go `grants_state_test.go`；`0002_grant_decision_reason.sql` 已在新库迁移应用 |
| B6 `tmp/sdk-gen` 干扰 `go test` | 通过 | `scripts/contract-check.sh` 使用 `tmp/.sdk-gen`；单独先跑 contract-check 后 `go list ./...` 无 `tmp` 包、`go test ./src/core/canonical/` 通过（`tmp/t10-contract-before-go.log`）；`e2e.sh --with-gates` 跑后清理 `tmp/.sdk-gen` |
| B7 Web 测试回退路径去绝对路径 | 通过 | 本次在 `.worktrees/10-acceptance-docs` 不设 `E2E_STATE` 运行 `tests/web/run.sh` 自动命中本 worktree state 并通过；`tests/web/`、`tests/e2e/`、`src/sdk/` 无硬编码工作区路径（`scripts/contract-check.sh` 仅保留显式默认回退） |
| B8 低风险清理 | 部分 | `src/core/ingest/service.go` 死变量已清理；audit actor fallback（`system/auth` vs `system/system`）未统一，保留现状（见第 6 节） |

与 T07/T09 历史结果对比：T07 最终全量为后端 60/60、Web 15/15、日志扫描 0 命中、Go 93、契约 210 + 连接器 97、embedding 74、Web 66；本次复跑各项数值与结论一致，**未发现行为漂移或回归**（耗时/`run_id`/打包 tar 的 sha256 因构建时间戳不同而变化属预期）。

---

## 4. 复现步骤与证据位置

### 4.1 从干净环境复现

前置条件与环境变量见 [deployment.md](deployment.md) 第 1、6 节；本机工具链可先执行：

```bash
source /home/lightning/work/feedstock/tmp/toolchain/env.sh
cd /home/lightning/work/feedstock/.worktrees/10-acceptance-docs   # 或任意集成基线的 worktree/主工作区
```

确保 8443/9443 空闲、无其他 `feedstock` Compose 项目在运行（同一项目名）。然后：

```bash
# 1) 一键全量验收（默认重置数据卷与 tmp/e2e；会丢本地数据）
bash scripts/e2e.sh --with-gates

# 2) 或分步执行：
bash scripts/dev-up.sh
bash scripts/e2e-backend.sh --skip-dev-up      # 后端闭环；产出 tmp/e2e/e2e-state.json
bash scripts/package-connector.sh --smoke      # 连接器打包 + 解压 + 冒烟
bash tests/web/run.sh                          # Web E2E（复用 state）
python3 tests/e2e/logscan.py --extra-log tmp/e2e-run/web.log   # 等价日志扫描（e2e.sh 已自动执行）
PG_PORT=55439 bash tests/center/run.sh -count=1 ./...
bash scripts/contract-check.sh
(cd src/embedding && uv run pytest -q)
(cd web && npm run check)
```

- 复跑前如栈仍在运行：`scripts/e2e.sh` 会先重置；只重跑 Web 时可直接 `bash tests/web/run.sh`（需栈与 state 仍在）；只重跑后端用 `bash scripts/e2e-backend.sh --fresh`。
- 预期结果：`tmp/e2e-run/summary.log` 结论“全绿”、退出码 0；后端 `report.json` `passed=60 failed=0`；Web `web-e2e-report.json` `stats.unexpected=0/skipped=0/flaky=0`；`logscan.json` `passed=true` 且 `counts={}`。
- 单独复跑失败时按 `tmp/e2e-run/summary.log` 的失败诊断与 `deployment.md` 第 12 节排查；不要手工改 `tmp/e2e` 状态后继续用旧数据卷。

### 4.2 本次证据位置（均为本地、未提交）

| 证据 | 路径 | 说明 |
| --- | --- | --- |
| 阶段汇总 | `tmp/e2e-run/summary.log` | 各阶段 OK/FAIL、耗时、后端与日志扫描摘要、连接器包摘要 |
| 各阶段日志 | `tmp/e2e-run/{reset,dev-up,backend,package,web,logscan,go-test,contract-check,embedding-test,web-check}.log` | 本次运行完整输出（脱敏） |
| 控制台全量输出 | `tmp/t10-e2e-console.log`（不提交） | `e2e.sh --with-gates` 原始控制台输出 |
| 后端用例明细 | `tmp/e2e/report.json`（`run_id=547a62`） | 60 例 pass/fail、耗时、内部日志扫描结果 |
| 后端日志扫描 | `tmp/e2e/logscan.json` | 来源/类别计数（本次全 0） |
| Web 报告 | `.browser-tmp/out/web-e2e-report.json`、`web-e2e-summary.txt`、`web-e2e-html/index.html`、`screenshots/`（58 张）、`downloads/`、`playwright-artifacts/`（全绿时无失败 trace/截图，仅 `.last-run.json`） | Playwright 结果、截图与下载校验夹具 |
| 连接器包 | `tmp/connector-package/feedstock-connector-linux-x86_64.tar.gz`、`package-info.txt`、`smoke-connector.log` | 包大小/sha256/解压验证/冒烟结果 |
| 额外核对 | `tmp/t10-contract-before-go.log` | contract-check 先于 go test 的独立验证 |

> 上述产物均被 `.gitignore` 忽略；`tmp/e2e/e2e-state.json`、`connector.json`、`scan-secrets.json` 含当前有效密码/凭据（权限 `0600`），仅限本机验收，不提交、不贴入聊天/工单；验收结束可 `bash scripts/dev-down.sh --volumes --purge` 清理。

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
9. **合规/交付性人工项**：初始 admin 密码安全渠道交付与首次改密的人工确认由部署/验收人执行（本地验收用 `tmp/compose.env` 仅用于自动化复现）。
10. **最终签字**：本记录由 T10 implementer 实际复跑并整理；最终验收确认/签字与 `integration/mvp-v1` 合入 `main` 由 lead/验收人完成。

### 验收层级口径

| 层级 | 本次状态 |
| --- | --- |
| L0 契约 | 通过：契约测试 210、生成物无漂移/编译、跨语言快照向量（contract-check） |
| L1 单元/组件 | 通过：`src/core` 33 个 + 连接器 97 + embedding 74 + Web 66 + Go 集成内单元断言 |
| L2 集成 | 通过：`tests/center` 60 个（真实 PostgreSQL + TLS HTTP）与连接器/E2E 集成 |
| L3 后端闭环 | 通过：真实 Compose 栈（center + PG + 真实 embedding + 真实连接器）后端 E2E 60/60，含跨设备取数语义/重启/离线/时钟偏移；不依赖 Web |
| L4 真实环境/运维 | 部分通过：Linux/WSL2 本机 Compose 部署、自建 CA TLS、打包/解压/冒烟自动化通过；真实 CA 浏览器信任、Edge、Windows/macOS、systemd 未完成 |
| L5 质量评估 | 未完成：仅合成回归集评测；真实业务语料领域验收未完成 |

---

## 6. 已知限制、契约缺口与遗留风险

1. **Web 契约缺口（不扩接口，按已知限制处理）**：`Grant` 响应缺创建者/项目 ID/申请期限；`Connector` 无凭据状态字段；`/users/list` 仅管理员；`access_status`/`is_admin` 依赖 T01 补充字段并做安全降级；审计 `project.update`/`file.update` 依赖后端写入。前端降级与影响详见 [web.md](web.md) §8.2；本次 Web 15/15 通过，未发现阻塞性缺陷。
2. **T07 遗留（详见 T07 ticket Comments 与 `notes/implementation.md`）**：
   - A3 混合密级按“项目文件记录集合（含已移出快照但保留的记录）∪ `project_max_classification`”保守判定；
   - A4 改密撤销全部 session/refresh 并清除 cookie、旧会话立即失效；但不维护 JWT 黑名单，改密前已签发的无状态 access JWT 在剩余 TTL（约 30 分钟）内仍可能有效；PAT 按约定不因改密撤销；
   - A5 审批自由文本只写入内部列 `grants.decision_reason`，不暴露到 `Grant` API；审计 reason 固定机器码；
   - A1 admin 对 hidden 文件按契约为 `requestable`，Web 通用规则显示“申请访问”（服务端拒绝），未做 admin 只读提示（体验优化，不阻塞验收）；
   - B8 audit actor fallback 未统一（既有测试断言未知用户登录失败为 `system/auth`），保留现状。
3. **连接器实现偏差**（详见 [connector.md](connector.md) §8、§10）：`project_id` 不落本地（按 `project_name + path + content_hash` 定位）；本地字段校验错误码与中心不同（本地 `validation.failed`、中心 `ingest.invalid_snapshot`）；ticket 先核销后校验本地 blob，本地失败需重新签发；单进程独占 `storage_dir` 假设；历史 blob/manifest 不自动清理；大文件取数读两遍 blob。
4. **检索/模型相关**：语义检索断言依赖真实模型 `BAAI/bge-small-zh-v1.5`、`model_version=bge-small-zh-v1.5-1` 与阈值 `SEMANTIC_MIN_SCORE=0.45`；更换模型/版本/阈值后需复核 E2E 断言与索引重建（[embedding.md](embedding.md) §4）。英文缩写/短语检索为 bge 已知弱项，依赖 hybrid 关键词兜底；`Q3 roadmap` 类查询在回归集中排第 3。
5. **MVP 检索实现**：应用层加载可见项目/文件并计算余弦（未做 SQL 侧向量索引下推）；无检索缓存、无中文分词（keyword 为子串匹配）；数据量增大后需按 ADR-0002 评估。
6. **无备份恢复/自动清理**：`e2e.sh` 默认重置数据卷；MVP 无备份恢复、无删除入口、无自动清理；真实数据请勿用于共享验收环境（[deployment.md](deployment.md) §10）。
7. **小问题（不影响行为，未在 T10 改代码）**：`tests/e2e/backend.py` 用例 5.1 的描述文字含编辑残留（“省略新文件密级默认 L2? 不，显式 L1”），断言本身正确；打包日志中 `wrapper` 标签与路径拼接显示为 `wrapper/home/...`（仅日志展示）。均不影响验收结论，记录供后续清理。
8. **分支状态**：`integration/mvp-v1` 尚未合入 `main`；`main` 当前不包含 T01–T10 的改动；最终合入由 lead 执行。本次验收只针对 `b059c55` 的集成分支基线。

---

## 7. 验收结论

- **通过（平台与功能验收）**：在 `integration/mvp-v1` = `b059c55` 上，T10 实际复跑 `bash scripts/e2e.sh --with-gates` 全绿——后端 E2E 60/60、Web Chrome 自动化 15/15、日志敏感扫描 0 命中、连接器包 Linux 冒烟通过、Go 93 / 契约 210 + 连接器 97 / embedding 74 / Web 66 门禁全绿；`acceptance.md` §4.1 全部条目与 `current.md` 第 2–12 章自动化可验部分均有对应证据（第 3 节），T07 修复项复核通过（A1–A5、B6–B7；B8 部分）。
- **未通过/未完成**：L5 真实业务语料领域验收未完成；Windows/macOS 连接器、Edge 人工验收、真实 CA 浏览器信任、systemd 服务化、跨设备真实多机取数未完成；范围外能力不承诺（第 5 节）。**不宣称领域检索验收通过。**
- **建议**：lead 在将 `integration/mvp-v1` 合入 `main` 前确认分支合并与最终签字；使用方后续按 `acceptance.md` §6.3 组织真实语料完成 L5 领域验收，并补做 Edge/真实 CA 人工验收。

---

*记录生成：2026-12-15 · T10 implementer（实际复跑与整理）· 验收执行：该 worktree 的 `bash scripts/e2e.sh --with-gates` 实际运行；最终确认：lead/验收人。*

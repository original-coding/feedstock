# Worktree 与分支推进规则

[返回技术设计](README.md)

> 状态：设计期规则 + 实现期执行记录（2026-12-15）· 业务规则以 [docs/current.md](../current.md) 为准

## 1. 目标

feedstock MVP 的系统工作流需要并行推进，同时避免：

- 多个系统在主工作区争用同一批文件。
- 接口字段先到先得，导致中心、连接器和 Web 各自发明协议。
- 合并时出现大面积冲突，尤其是共享 schema、生成物和迁移。
- 并行分支互相包含未评审的半成品。

因此按**实现 ticket** 建立独立 worktree，契约先行、写入范围明确，并通过**集成分支**集成；最终由 lead 将集成分支合入 `main`。第 3 节保留设计期的系统写入范围规划；第 2、4、5、6 节记录实现期实际采用的方式。

## 2. 实现期实际模式与当前状态（2026-12-15）

实际采用「**集成分支 + 每 ticket 一个 worktree/分支**」，不再按系统维护 6 个长期 worktree：

- **集成分支**：`integration/mvp-v1`，从 `main`（`aee9825`）创建。T01–T11 的实现与文档提交均由 lead/merger 合入该分支；当前 tip 为 `dd9aebd`（T11 复核修复完成，基于 T10 的 `52b4b44`）。`main` 在集成分支创建后另有文档提交（`6195d74`、`9282c14`），尚未进入集成分支，最终合入 `main` 时由 lead 合并处理。
- **ticket worktree/分支**：每个 ticket 一个 worktree `.worktrees/<NN>-<slug>`、分支 `t<NN>-<slug>`，从集成分支当前 tip 创建，提交后由 lead/merger 合入集成分支（使用 merge commit 保留各 ticket 历史，如 `1357e05`、`3ff67ee`、`8f55003`）。T01–T11 均已合入：T07 修复为 `f6554b6`、`b059c55`；T10 从 `b059c55` 创建 `.worktrees/10-acceptance-docs`（`t10-acceptance-docs`），提交 `6aedad3`、`52b4b44`（验收记录与文档收口）；T11 从 `52b4b44` 创建 `.worktrees/11-review-followup`（`t11-review-followup`），提交 `c38f3a8`、`dd9aebd`（评审复核遗留修复），合入后集成分支 tip=`dd9aebd`。T10 随后 fast-forward 到 `dd9aebd`，依据 T11 在同一代码树上的最终全量复跑证据更新验收记录（仅文档变更，提交位于 `dd9aebd` 之上，由 lead fast-forward 合入集成分支）。
- **旧 6 个系统 worktree 已移除**：设计期规划的 `.worktrees/{spec,center,connector,embedding,web,platform}` 不再存在，由 ticket worktree 取代；旧分支 `spec/mvp-v1`、`feat/mvp-center`、`feat/mvp-connector`、`feat/mvp-embedding`、`feat/mvp-web`、`chore/mvp-platform` 已在最终清理时删除（历史保留在 git 提交中），不再用于开发。
- **当前 worktree**（验收与记录更新期间，2026-12-15）：`01-contract-sdk`、`02-embedding`、`03-connector`、`04-center-foundation`、`05-center-catalog`、`06-center-grants`、`07-integration-fixes`、`08-web`、`09-platform`、`10-acceptance-docs`（`dd9aebd` + 验收记录更新提交）、`11-review-followup`（`dd9aebd`）、`lead`（`integration/mvp-v1`）、`review`（detached）。实现 worktree 在验收期间保留以便复核；**交付清理时移除 worktree，分支与集成分支历史保留**（见第 6 节）。
- **合并方式**：ticket 分支只合入 `integration/mvp-v1`，不直接合入 `main`；ticket 之间不互相合并。集成分支前进后，尚未完成的 ticket 可将集成分支 merge/rebase 进自己的分支（实际 T09 多次执行 `Merge branch 'integration/mvp-v1' into t09-platform`；T10 在 T11 合入后以 `--ff-only` 同步）。T10 记录更新提交由 lead fast-forward 合入后，集成分支 tip 为 T10 文档提交、代码树仍为 `dd9aebd`；最终由 lead 将集成分支合入 `main`。

## 3. 写入范围

### 3.1 设计期规划（按系统）

以下为设计阶段确定的系统级写入范围，用于并行规划与冲突预判：

| 工作流 | 主要写入范围 | 不应修改 |
| --- | --- | --- |
| 契约 | `spec/`、`src/sdk/`、`tests/contract/` | 中心的业务实现、连接器实现、数据库迁移 |
| 中心 | `src/core/`、`src/surfaces/http/`、`tests/center/`、中心迁移 | `spec/`、`src/connector/`、`src/embedding/`、`web/`、E2E 脚手架 |
| 连接器 | `src/connector/`、`tests/connector/` | 中心实现、`spec/`、`web/`、embedding |
| Embedding | `src/embedding/`、`tests/embedding/` | 中心检索/授权实现、`spec/`、连接器、Web |
| Web | `web/`、`tests/web/` | 中心实现、连接器实现、`spec/` |
| 平台 | `docker/`、`tests/e2e/`、`scripts/`、部署文档 | 各系统业务实现、`spec/` |

### 3.2 实现期实际归属（按 ticket）

实际执行以各 ticket 文件中的「写入范围」与任务板 `writeScopes` 为准；ticket 编号与系统的对应关系如下：

| ticket | 分支 | 实际写入范围 |
| --- | --- | --- |
| T01 契约与 SDK | `t01-contract-sdk` | `spec/`、`src/sdk/`、`tests/contract/`、`scripts/contract-check.sh` |
| T02 Embedding | `t02-embedding` | `src/embedding/`、`tests/embedding/`、`docs/embedding.md`、`docs/embedding-eval.md` |
| T03 连接器 | `t03-connector` | `src/connector/`、`tests/connector/`、`docs/connector.md` |
| T04 中心基础 | `t04-center-foundation` | `go.mod`/`go.sum`、`src/cmd/center/`、`src/core/`（基础包与 `0001` 迁移）、`src/surfaces/http/`、`tests/center/` |
| T05 目录/接入/检索 | `t05-center-catalog` | `src/core/{canonical,ingest,catalog,search}/`、`src/surfaces/http/` 对应路由与 handler、`tests/center/`、`docs/catalog-search.md` |
| T06 授权/审批/ticket | `t06-center-grants` | `src/core/{grants,tickets}/`、`src/surfaces/http/` 对应路由与 handler、`tests/center/` |
| T07 集成加固 | `t07-integration-fixes` | 跨系统缺陷修复（`src/`、`web/`、`scripts/`、`docker/`、`tests/`、`docs/` 必要处）与 `0002` 迁移；不改业务规则与 ADR |
| T08 Web | `t08-web` | `web/`、`tests/web/`、`docs/web.md` |
| T09 平台与 E2E | `t09-platform` | `docker/`、`scripts/`、`tests/e2e/`、`docs/deployment.md`、`.gitignore` 补充 |
| T10 验收记录与文档 | `t10-acceptance-docs` | `docs/acceptance-record.md`、`README.md`、`docs/README.md`、`docs/design/worktrees.md`、`docs/design/acceptance.md`、`docs/design/README.md`（同步 worktree 现状与索引）；不改实现代码。T11 合入后 T10 fast-forward 到 `dd9aebd`，依据 T11 最终全量证据更新验收记录与 worktree 时序 |
| T11 评审复核遗留修复 | `t11-review-followup` | 仅测试/证据/运维/文档修补：`tests/center/ingest_grant_invariance_test.go`、`tests/e2e/{backend.py,logscan.py}`、`scripts/lib.sh`、`docker/compose.yaml`、`docs/deployment.md`、`.scratch`；不改业务实现、`docs/current.md`、ADR、`spec/` |

共享高冲突点及实际处理：

- `spec/` 与生成物：由 T01 统一修改；其他 ticket 只消费；T07/T11 未改 `spec/`（无契约变更）。
- 依赖文件：`go.mod`/`go.sum` 由 T04 拥有，T05/T06 未新增运行时依赖；`src/connector`、`web`、`src/embedding` 各自维护依赖锁文件并提交 lockfile。
- 数据库迁移：T04 建 `0001`；T07 为审批 `decision_reason` 新增 `0002`（内部列，不改 API）；未出现并行占用同一迁移序号；T11 未新增迁移。
- E2E 场景：由 T09 维护；T07 在修复跨系统缺陷时同步更新断言，T11 补齐失败接入授权不变断言与日志扫描，T08 维护 `tests/web/`。
- 文档：各实现 ticket 写各自主题；T09 写部署手册；T11 修正部署文档端口/时钟示例与最小挂载/扫描说明；T10 汇总 README、文档索引与验收记录（最终记录由 T10 依据 T11 证据更新）。

## 4. 依赖与集成顺序（实际）

```text
main（aee9825；之后 main 上另有文档提交 6195d74、9282c14）
  └── integration/mvp-v1（集成分支）
        ├── t01-contract-sdk ──────────────────────────────┐
        ├── t04-center-foundation ──> t05-center-catalog ──┤
        │                          └─ t06-center-grants ──┤
        ├── t02-embedding ─────────────────────────────────┤
        ├── t03-connector ─────────────────────────────────┤
        ├── t08-web（依赖 T04 契约/API，验证依赖 T05/T06 行为）┤
        └── t09-platform（依赖 T02–T06 可运行）─────────────┤
                                                           ▼
                        integration/mvp-v1（T01–T09 已合入，tip=b059c55）
                                                           │
                                  t07-integration-fixes（跨系统修复；合入后 tip=b059c55）
                                                           │
                                  t10-acceptance-docs（首次验收记录与文档收口；6aedad3、52b4b44；合入后 tip=52b4b44）
                                                           │
                                  t11-review-followup（评审复核遗留修复；c38f3a8、dd9aebd；合入后 tip=dd9aebd）
                                                           │
                                  t10-acceptance-docs fast-forward 至 dd9aebd → 依据 T11 最终全量证据更新验收记录（文档提交；lead ff 合入）
```

- 契约（T01）是其他实现的前置；契约 v1 合入后，中心、连接器、Embedding、Web 并行实现。
- 中心 T05/T06 依赖 T04；T05 与 T06 之间不直接合并，各自基于含 T04 的集成分支。
- T08 依赖 T04 的契约/认证/API 与 T05/T06 的最终行为；T09 依赖 T02–T06 可运行后完成真实栈 E2E。
- T07 在 T01–T06、T08、T09 全部合入后启动，修复 `code-review` 与集成失败项；T10 在 T07 后汇总验收记录与文档。
- T11 在 T10 首次交付后启动，补齐 code-review 最终复核遗留（失败接入授权不变断言、日志扫描、最小证书挂载、精确连接器停止、部署文档细节）；T10 随后同步到 `dd9aebd`，依据 T11 的最终全量复跑证据更新验收记录（不重跑完整 E2E）。
- 本轮不建 MCP、检索 CLI/SKILL 的分支或表面；连接器包内的本机接入 CLI 属于 T03。

## 5. 日常工作流

开始工作前：

1. 确认目标 worktree 的分支和状态；不要在未提交改动上继续叠加别人的修改。
2. 同步集成分支：新 ticket 从 `integration/mvp-v1` 当前 tip 创建；已在进行的分支按需 merge/rebase `integration/mvp-v1`（不直接追 `main` 未合入的提交，除非 lead 明确要求）。
3. 明确改动落在契约、中心、连接器、Embedding、Web、平台还是文档；跨层的先改契约。

开发与提交：

- 一个 worktree 同一时间只由一个写入者或一组明确拆分范围的写入者使用。
- 提交信息与文档用中文；代码标识符和对外协议字段用英文。
- 新增运行时依赖需说明用途与替代方案；不把凭据、测试原文或生产数据提交进仓库。
- 契约变更必须在同一批变更中更新 schema、生成客户端、示例和契约测试。
- 新系统行为需要在 `docs/` 有对应说明；变更完成后更新验收记录。

合并前：

- 确认基于最新的 `integration/mvp-v1`；有冲突先解决。
- 跑与改动相关的本地命令：格式化、lint、类型检查、相关测试；契约变更跑契约测试和生成物检查；涉及跨系统行为时跑相关 E2E。全量测试和异常边界在集成节点或全量验收时执行，不要求每次常规迭代全量运行。
- 确认写入范围之外没有意外修改；未提交 `tmp/`、`node_modules`、`web/dist`、证书/密钥、state/报告。
- 由 merger/lead 合入 `integration/mvp-v1`（使用 merge commit 保留 ticket 历史）；契约和鉴权变更需要更严格评审。

合并后：

- 集成分支必须保持可构建；合并的改动需要有关联测试通过记录；全量契约/E2E 在集成节点或全量验收时运行。
- 其他仍在进行的分支将 `integration/mvp-v1` merge/rebase 到自己的分支。
- 删除已合并分支对应的 worktree 时，先确认没有未提交修改，再执行 `git worktree remove <path>`；分支保留到交付清理。

## 6. 创建/清理命令与当前状态

```bash
# 查看已有 worktree 与分支
git worktree list
git branch -vv

# 从集成分支当前 tip 创建 ticket worktree
git worktree add .worktrees/<NN>-<slug> -b t<NN>-<slug> integration/mvp-v1

# 集成分支前进后，在 ticket worktree 内同步（二选一）
git merge integration/mvp-v1        # 实际 T09 采用
git rebase integration/mvp-v1

# 一个 ticket 合入集成分支后清理 worktree（确认无未提交修改）
git worktree remove .worktrees/<NN>-<slug>
git branch -d t<NN>-<slug>          # 可选；集成分支历史已保留

# 交付后清理实现 worktree（保留集成分支、ticket 分支与历史）
git worktree remove .worktrees/<NN>-<slug>
```

当前状态（2026-12-15，最终清理后）：

- `design/mvp-tech`、旧 6 个系统 worktree 与分支、T01–T16 的 ticket worktree 与分支均已清理；`main` 与 `integration/mvp-v1` 两个分支保留，全部实现已合入 `main`（`integration/mvp-v1` 作为历史保留，后续不再开发）。
- 所有 `.worktrees/*`（含 `lead`、`review`、`demo`）已移除；当前只有主工作区 `/home/lightning/work/feedstock`（`main`）。开发内置演示从 `main` 运行 `bash scripts/demo-up.sh`；长期演示使用单脚本 `bash scripts/demo.sh deploy --dir <目录>`（部署目录内用 `./demo.sh --help` 查看地址/账号/命令；见 `docs/demo-deploy.md`，不再需要 worktree）。
- 验收记录、演示证据与截图保留在本地 `tmp/acceptance-evidence/`（未提交、已 gitignore）；窗口/分支历史可通过 git log 追溯。
- `.worktrees/` 不纳入版本控制（根 `.gitignore` 已忽略）；后续迭代可按同样模式重新创建 worktree。

## 7. 与主工作区的关系

主工作区（`/home/lightning/work/feedstock`，分支 `main`）可能同时进行整体方案/场景文档编写。ticket worktree 基于集成分支的已提交内容创建，不包含主工作区未提交的文件；主工作区提交后，如需要再合入集成分支。

- 工具链环境位于主工作区 `tmp/toolchain/env.sh`（各 worktree 脚本按相对路径自动回退加载；T10/T11 不写主工作区）。
- 各 worktree 的 `tmp/`、`.browser-tmp/` 独立，不共享验收状态；Compose 项目名统一为 `feedstock`，同一时间只应有一个验收栈运行（`scripts/e2e.sh` 默认会重置该项目的卷）。
- 不要从别人的主工作区复制未提交内容到 ticket 分支，除非该内容已被明确纳入本次工作。

## 8. 验收关联

每个 ticket 的完成定义沿用 [acceptance.md](acceptance.md)：

- 与改动相关的系统测试、必要的 E2E 通过；全量契约/异常边界在集成节点或全量验收时运行。
- 受影响的越权请求被拒绝并留下审计。
- 行为变化有文档和验收记录。
- 没有把未确认的业务规则或协议字段写死在实现中。

MVP 的部署与验证只走本地脚本和真实环境冒烟（[ADR-0007](../adr/0007-mvp-deployment-and-verification-scope.md)）；不要求 GitHub Actions 或 CI 门禁。本次验收的实际命令、环境、逐项证据与未完成项见 [docs/acceptance-record.md](../acceptance-record.md)。

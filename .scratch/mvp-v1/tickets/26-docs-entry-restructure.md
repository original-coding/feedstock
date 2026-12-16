# T26 文档入口分层与文档门禁（retro）

> Status: done（2026-12-16）
> Blocked by: 25
> 写入范围：`README.md`、`AGENTS.md`（由 README 符号链接改为独立 agent 入口）、`docs/README.md`、`docs/deployment.md`、`docs/design/acceptance.md`、`scripts/check-docs.sh`、`scripts/check-docs.py`、`scripts/e2e.sh`、本 ticket 与 `.scratch/mvp-v1/README.md`。

## 背景（本次 session retro 发现）

- `README.md` 达 209 行，且 `AGENTS.md` 是指向它的符号链接：每次 agent 加载的都是同一份混合了人类入门、部署命令、演示步骤、范围边界、agent skills 的长文档；信息层级被压平，上下文负载高。
- README 的“命令与验证”“演示环境”“范围边界”“文档索引”与 `docs/deployment.md`、`docs/demo*.md`、`docs/current.md`、`docs/README.md` 大量重复；本 session 的 T22/compat 清理需要跨 15 个文档重复扫词，存在漂移风险。
- 没有文档自动门禁：相对链接失效、README/AGENTS 反弹、入口互链缺失只能靠人工发现。
- README 中的“与初始布局差异”等历史信息已过时，属于可删除的沉积层。

## 改动

- **README.md 收敛为 60 行人类入口**：项目定位、核心概念、快速开始（3 条命令）、仓库结构、按主题的文档导航表、当前状态指针；删除命令全集、演示细节、边界长表、agent skills、历史布局差异与重复文档索引。
- **AGENTS.md 独立为 73 行 agent 入口**（不再是 README 符号链接）：不变量、按任务分支的导航指针表、改动流程、测试/文档命令（细节指向 deployment §8.4）、约定（含兼容策略与入口分层规则）、范围边界、issue tracker / triage / domain docs 指针。
- **单一事实源归位**：命令/排障 → `docs/deployment.md`；演示 → `docs/demo-deploy.md`、`docs/demo.md`；业务范围 → `docs/current.md`；接入标准问题 → `docs/design/systems/contract.md`；文档总索引 → `docs/README.md`（新增“仓库入口”并说明 README/AGENTS 分工）。
- **文档门禁**：新增 `scripts/check-docs.sh` / `scripts/check-docs.py`，检查 README ≤120 行、AGENTS ≤180 行、AGENTS 非符号链接、README↔AGENTS↔docs/README 互链、全部跟踪 Markdown 的相对链接存在（跳过代码块/外链/纯锚点/占位符与 `.scratch` 历史工单）。
- **接入 E2E 门禁**：`scripts/e2e.sh --with-gates` 新增 `gates:docs`（位于 Go/契约门禁之前）；同步 `docs/deployment.md` §8.1/§8.4 与 `docs/design/acceptance.md` §6.2。

## 验证

- `bash scripts/check-docs.sh`：OK（62 个 Markdown、331 条相对链接；README 60/120 行，AGENTS 73/180 行）。
- `bash scripts/e2e.sh --with-gates` 全绿：新增 `gates:docs` OK；后端 60/60、Web 15/15、连接器包、日志 0、Go/契约/embedding/Web 门禁全过。
- 未改运行时代码/契约；演示运行版本不受影响。

## session retro 候选（按严重度）

1. **高｜README/AGENTS 单体化**：209 行双用途文档；已拆分并设预算门禁（本 ticket）。
2. **高｜文档重复导致漂移**：命令/边界/演示多处复述；已收敛到单一事实源并用指针连接，README 索引表与 docs/README 分工。
3. **中｜缺少文档自动检查**：已新增 `check-docs` 并接入 E2E 门禁。
4. **低｜历史沉积**：README 中“与初始布局差异”等历史说明已移除；历史留在 `.scratch` 与 ADR/worktrees 文档。
5. **未改**：`scripts/e2e.sh` 全量运行耗时与跨栈并发时序抖动（连接器并行测试偶发）属既有工具经济/稳定性议题，本次未动；后续可考虑按改动范围运行或拆出门禁。

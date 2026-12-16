# T28 Agent 全流程参与的全栈项目落地方法论（通用、与具体项目无关）

> Status: done（2026-12-16）
> Blocked by: 27
> 写入范围：`docs/playbooks/agent-fullstack-delivery.md`（新增）、删除 `docs/playbooks/testing-and-iteration.md`、`README.md`、`AGENTS.md`、`docs/README.md`、`docs/design/acceptance.md`、T27、本 ticket 与 `.scratch/mvp-v1/README.md`。

## 背景

用户澄清：要的是**方法论**——全栈项目由 agent 全流程参与时怎么落地，供其它项目借鉴；不是本项目测试实践的实例映射。上一版 `testing-and-iteration.md` 虽覆盖测试/迭代，但混入 feedstock 命令、耗时与案例，且缺少立项、领域、架构、任务、运维、复盘等全流程方法，不能直接套用到其它项目。

## 交付

新增 [docs/playbooks/agent-fullstack-delivery.md](../../../docs/playbooks/agent-fullstack-delivery.md)（477 行，**全文不含本项目名称/命令/路径**，可整篇复制）：

- **§0 总览**：交付/Agent/质量三条主线 + 三个判断（可独立验证？契约先定？可低成本重置？）。
- **§1 项目落地骨架**：信息架构（入口短/单一事实源/指针）、环境跑道、质量跑道、协作跑道、交付跑道、Day 1 最小清单。
- **§2 阶段流程**：立项 → 领域规则 → 架构/ADR → 契约 → 任务分解 → 垂直切片实现 → 集成/验收/证据 → 部署/发布 → 运维/反馈 → 文档沉淀；每阶段给目标、产出、agent 分工、完成标准、常见坑。
- **§3 Agent 协作模型**：角色职责、上下文工程（常驻极简/任务上下文包/指针/子 agent 隔离/交接）、并行与写作用域、双轴评审、工程护栏、常见失效模式与对策。
- **§4 测试与验收方法论**：分层预算、验收设计、稳定性与抖动用例（通用）。
- **§5 前后端迭代**：七步 feature 路径、后端环、前端环、并行/串行判断。
- **§6 阶段与规模适配**：0→1、持续迭代、多 agent、遗留系统、强安全、稳定版前无兼容。
- **§7 度量与反模式**；**§8 模板**（一页纸/ADR/任务卡/验收场景/验收记录/交接）；**§9 最小落地清单**（首迭代/并行前/发布前）。
- 删除旧 `testing-and-iteration.md`，入口链接统一指向新文档；T27 标记 superseded。

## 验证

- `bash scripts/check-docs.sh`：链接与入口预算通过。
- `grep -in 'feedstock\|8543\|8443' docs/playbooks/agent-fullstack-delivery.md`：0 命中（确认与具体项目无关）。
- 纯文档变更，不改运行时代码。

# feedstock MVP 实施 spec

> Status: ready-for-agent
> 集成分支：`integration/mvp-v1`
> 任务图：`tickets/01`–`10`，阻塞关系见各 ticket 的 `Blocked by`。

## 目标

按 `docs/current.md` 的 MVP 业务规则，把 feedstock 从“只有契约与设计”推进到可验收的完整业务流程：

- 六条工作流落地：契约与 SDK、检索中心（Go + PostgreSQL/pgvector）、连接器（TypeScript/Node）、Embedding 服务（Python）、Web（React + Vite）、平台（Compose + 本地 E2E）。
- 用户可以创建连接器与 PAT，接入项目快照，检索/发现数据，申请并由所有者审批 L2 授权，凭一次性 ticket 直连连接器取回原文，并查询审计。
- 越权与负向分支被服务端拒绝并留审计；账户/组/连接器凭据/PAT/审批/管理权/离线/过期/一次性等规则有自动化验收。
- 本地脚本可重复执行后端闭环与 Web 关键流程，供用户验收。

## 事实源

- 业务规则：`docs/current.md`
- 接口契约：`spec/`（`spec/README.md` 为索引；T01 负责实现期契约补充）
- 技术决策：`docs/adr/0001`–`0008`、`docs/design/`（尤其 `acceptance.md`、`worktrees.md`、`systems/*.md`）
- 实现约定与边界解释：`notes/implementation.md`（所有 implementer 必读）
- 验收范围：`docs/design/acceptance.md` 第 4、6 节

## 完成定义

- 全部 ticket `Status: done` 并合入 `integration/mvp-v1`。
- `scripts/contract-check.sh`、Go 测试、连接器测试、embedding 测试、Web 构建、`scripts/e2e.sh` 全绿。
- `docs/acceptance-record.md` 记录本次全量验收结论与未完成项（真实业务语料、Windows/macOS 验证延后）。
- 代码评审（`code-review`）发现的问题已修复或明确记录。
- 供用户按 `docs/deployment.md` 与 `README.md` 在本机复现验收。

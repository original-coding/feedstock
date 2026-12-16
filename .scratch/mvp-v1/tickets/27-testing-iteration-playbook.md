# T27 测试验收与前后端迭代 Playbook（可复用方法沉淀）

> Status: superseded by T28（2026-12-16；本文偏本项目测试实践与实例映射，用户需要的是与项目无关的“全栈 + agent 全流程”落地方法论）
> Blocked by: 26
> 写入范围：`docs/playbooks/testing-and-iteration.md`（新增）、`docs/README.md`、`README.md`、`AGENTS.md`、`docs/design/acceptance.md`、本 ticket 与 `.scratch/mvp-v1/README.md`。

## 需求

把本 session 中“如何设计测试验收以保证快速迭代、如何并行迭代后端与前端”的经验整理为独立文档，便于其它项目借鉴，而不只是 feedstock 的命令手册。

## 交付

原交付 `docs/playbooks/testing-and-iteration.md` 已被 T28 的通用方法论 [docs/playbooks/agent-fullstack-delivery.md](../../../docs/playbooks/agent-fullstack-delivery.md) 取代（本文保留为历史记录；下述条目为该历史版本内容）：

- **分层与预算**：L0 静态/一致性 → L1 单元 → L2 集成 → L3 后端闭环 → L4 浏览器 E2E → L5 部署/安全 → L6 质量效果；每层的定位、耗时预算、运行时机、失败产物。
- **验收设计**：场景模板、六条原则（行为/服务端裁决/正常流程优先/契约 oracle/可复现/证据）、夹具与不确定性注入、契约与固定向量、证据与退出码、稳定版前不做历史兼容。
- **前后端迭代**：七步 feature 路径、API-first 并行契约与 T23 案例、后端内环顺序与常见坑、前端内环顺序与常见坑、何时并行/串行、多 agent 写作用域规则。
- **快慢环与门禁**：内外环对照、外环门禁顺序、时间与稳定性治理（含墙钟并发断言的抖动案例）、CI/钩子。
- **质量/效果验收**：公开基准校准、小回归集、真实 holdout、防过拟合、与功能门禁分离。
- **落地清单与模板**：Day 1 最小可用、成熟清单、Feature 验收清单、验收记录模板、抖动用例处理规则、反模式、feedstock 实例映射与实测耗时。

## 验证

- `bash scripts/check-docs.sh`：新增链接与入口预算通过（README/AGENTS 仍在预算内）。
- 纯文档/索引变更，无运行时代码改动；不改动既有验收门禁语义。

## 备注

- 文档以“可迁移方法 + 独立阅读”为主，feedstock 具体命令仅作示例并在 §9 集中映射；其它项目可复制单文件后按 §6 清单裁剪。

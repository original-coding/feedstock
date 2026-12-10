# Agent 深度融合的多系统协同工作体系

整个方案着眼于建设 Agent 深度融合的多系统协同工作体系：Agent 作为执行主体，连接人、业务系统、模型服务、能力资产和流程编排，完成需求理解、数据治理、检索、取数、流程执行与结果回写。feedstock 是其中的数据接入、检索与受控取数能力提供方，不是整个体系的设计中心；它不负责编排 Agent，也不直接连接外部数据源或其他平台。

整体架构按四层组织：Agent 层、Agent 能力管理层、Agent 能力层、系统能力层。Agent 层包含小飞 Agent、WorkBuddy、DSH、Codex、Claude、OpenClaw 等执行入口；能力管理层分为模型网关（路由、代理、审查、访问控制、用量评估）和 SKILL/MCP/专家资产管理（准入审计、检索分发、权限与授权、注册与目录、版本与发布、运行配置、使用审计）两大块；能力层包含 LLM 模型服务、SKILL、MCP 与场景专家；系统能力层向能力层提供业务系统、流程编排执行和 feedstock 的数据与操作能力。

系统能力层的一般系统通过 API / CLI / MCP / SKILL 中的一种或多种向 Agent 提供交互能力，用于扩展 Agent 的影响边界，或输出系统数据来支撑 Agent 完成工作。

Agent 多系统协同架构评审稿：[打开 HTML 架构图](architecture/solution-architecture.html)。

当前 MVP 聚焦于系统能力层中的两个系统及直接相关能力：

- feedstock 数据接入连接器
- feedstock 检索中心管理平台
- 与二者直接相关的 SKILL / MCP 子集

其他模块属于整体解决方案边界，不代表当前 MVP 的交付范围。

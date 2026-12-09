# 多系统数据生命周期管理解决方案

整个方案以 Agent 为中心展开。外部数据源由 Agent 直接访问并完成治理，再按数据接入规范提交给 feedstock。feedstock 不负责编排 Agent，也不直接连接外部数据源或其他平台，只提供 Agent 可调用的三类能力：数据接入、数据检索和数据获取。中心侧只管理描述符、访问策略和授权状态。

整体架构按四层组织：Agent 层、Agent 能力管理层、Agent 能力层、系统能力层。Agent 层包含小飞 Agent、WorkBuddy、DSH、Codex、Claude、OpenClaw 等执行入口；能力管理层覆盖注册与目录、权限与授权、版本与发布、运行配置、使用审计、模型路由、模型访问控制和模型用量评估；能力层包含内外部模型、SKILL、MCP 与场景专家；系统能力层向能力层提供业务系统、模型服务、流程编排执行和 feedstock 的数据与操作能力。

整体解决方案分层架构评审稿：[打开 HTML 架构图](architecture/solution-architecture.html)。

当前 MVP 只实现其中两个核心系统及相关能力：

- 数据接入连接器
- 数据检索中心管理平台
- 与二者直接相关的 SKILL / MCP 子集

其他模块属于整体解决方案边界，不代表当前 MVP 的交付范围。

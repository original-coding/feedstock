# feedstock

本仓库构建一个面向 LLM 与 agent 的数据供给层：原始数据留在本域、受控访问；中心侧只用摘要描述完成集中检索；通过统一接入标准与 SDK（API / CLI / MCP / SKILL）把治理后的数据精确、安全地交给 agent。

技术迭代方向见 [docs/roadmap.md](docs/roadmap.md)。

## 核心概念

- **数据源（Source）**：原始数据的拥有者与存储域。数据源保留原始字节，并决定谁能读。
- **描述符（Descriptor）**：原始数据的摘要与契约，包含语义摘要、结构、定位方式、访问策略、版本与新鲜度、质量信号。中心只索引描述符。
- **目录（Catalog）**：描述符的集中索引与检索面。
- **检索服务（Retrieval）**：按查询返回候选描述符，并在授权后组装上下文包。
- **上下文包（Context Package）**：交给 LLM 的最终输入，含摘要、片段或引用、出处、时效与权限标记。
- **连接器（Connector）**：实现接入标准、把数据源注册进目录的适配器。
- **表面（Surface）**：HTTP API、CLI、MCP、SKILL 四种调用形态，共享同一核心。

## 不变量

1. **原始数据不出域**：目录只收描述符、定位指针与策略允许的片段，整份原文留在 Source。
2. **单一核心，多表面**：检索、策略、组装逻辑只在 core 实现一次；表面只做协议适配与参数校验。
3. **服务端裁决**：每次检索与取数都由服务端按策略判定，客户端传来的角色或权限声明不可信。
4. **结果可追溯**：每条结果携带 source id、locator、version 或 hash、freshness、policy 标记；缺任一项即视为不合格结果。
5. **契约先行**：`spec/` 中的接入标准是唯一事实源。改契约时同批更新 schema、SDK、示例与契约测试。
6. **最小披露**：默认返回摘要与引用；原文按需、按范围、按权限获取，并记录审计。

## 目标布局

实现尚未开始，按下列结构落地；调整目录时同步更新本节。

```
GLOSSARY.md      领域术语表
.agents/skills/  本项目专用 SKILL
spec/            数据接入标准、描述符 schema、错误码与版本策略
src/             实现源码
  core/          目录索引、检索、策略裁决、上下文包组装
  surfaces/      协议适配层；MVP 为 http/，cli/ 与 mcp/ 后续再建
  connector/     连接器（TypeScript/Node）
  embedding/     feedstock 自有 embedding 服务（Python）
  sdk/           面向接入方与调用方的 SDK
web/             管理与发现界面（React/TypeScript）
tests/           契约测试与端到端测试
docker/          Docker 构建材料（Dockerfile、compose、入口脚本）
docs/            业务规则、接入指南、架构草案
```

## 接入标准必须回答的问题

每个描述符至少覆盖：

- 身份与出处：source id、owner、原始 locator。
- 语义摘要：面向 LLM 的高质量摘要，以及适用与不适用场景。
- 结构：字段、类型、粒度、脱敏样例。
- 访问：认证方式、策略、可返回字段、脱敏规则。
- 时效：版本、更新时间、过期语义。
- 质量：可信度、覆盖范围、已知缺口。

## 改动流程

1. 判断改动落在哪层：契约、核心、表面、SDK 或文档。
2. 契约变更先改 `spec/`，再改 core，最后改表面与 SDK。
3. 新增表面时复用 core，只写协议适配与参数映射。
4. 提交前跑与改动相关的测试：契约变更跑契约测试和生成物一致性检查，功能变更跑相关集成/E2E；全量测试、异常边界和完整 HTTP 检索在集成节点或全量验收时执行，不随每次常规迭代全量运行。MCP 表面进入范围后再增加 MCP 端到端检索。

完成标准：与改动相关的测试通过，且新增行为在 `docs/` 有对应说明；全量验收时再全部通过完整门禁。

## 命令与验证

工具链尚未引入。首次搭建时把 build、lint、typecheck、test、契约测试命令写进本节；验收测试由本地脚本驱动，如果后续接入 CI，CI 与本地命令保持一致。

在命令就位前，全量验收以行为为准：契约测试通过；HTTP 有一条成功检索；至少一条越权请求被拒绝并留下审计记录。日常迭代按改动范围选择测试，未修改的行为不重复验证；异常和边界用例在有关联改动或全量验收时运行。MCP 表面进入范围时再增加对应验收。

## 约定

- 文档与提交信息用中文；代码标识符与对外协议字段用英文。
- 安全默认拒绝：未声明可访问的资源一律不可访问。
- 日志与错误信息不出现原始数据、凭据或未脱敏的个人信息。
- 新增运行时依赖需在变更说明中写明用途与替代方案。

## 技术设计

技术设计已开始。已确认的架构决策记录在 `docs/adr/`，系统划分、技术选项和验收方式见 `docs/design/`。当前 MVP 的业务范围以 `docs/current.md` 为准。

## Agent skills

### Issue tracker

Issues live as markdown files under `.scratch/<feature-slug>/`. See `docs/agents/issue-tracker.md`.

### Triage labels

Five canonical roles using the default label strings. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: root `GLOSSARY.md`, current business rules in `docs/current.md`, and ADRs in `docs/adr/`. See `docs/agents/domain.md`.

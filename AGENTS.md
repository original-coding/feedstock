# feedstock Agent 工作指南

> 项目介绍、核心概念、快速开始与文档地图：[README.md](README.md)。本文件是 coding agent 在本仓库工作的入口：不变量、导航指针、改动流程、测试与约定。命令与运维细节以 [docs/deployment.md](docs/deployment.md) 为准；业务规则以 [docs/current.md](docs/current.md) 为准。

## 不变量

1. **原始数据不出域**：目录只收描述符、定位指针与策略允许的片段，整份原文留在 Source。
2. **单一核心，多表面**：检索、策略、组装逻辑只在 core 实现一次；表面只做协议适配与参数校验。
3. **服务端裁决**：每次检索与取数都由服务端按策略判定，客户端传来的角色或权限声明不可信。
4. **结果可追溯**：每条结果携带 source id、locator、version 或 hash、freshness、policy 标记；缺任一项即视为不合格结果。
5. **契约先行**：`spec/` 中的接入标准是唯一事实源。改契约时同批更新 schema、SDK、示例、契约测试与文档。
6. **最小披露**：默认返回摘要与引用；原文按需、按范围、按权限获取，并记录审计。

## 导航指针（按任务分支打开）

| 任务 / 分支 | 先读 |
| --- | --- |
| 业务规则、权限、审批、审计、当前范围 | [docs/current.md](docs/current.md)（唯一业务规则来源） |
| 接口、字段、错误码、审计动作、版本边界 | [spec/README.md](spec/README.md)；改契约先改 `spec/`，再改 core/表面/SDK |
| 系统划分、技术基线、ADR、已确认取舍 | [docs/design/README.md](docs/design/README.md) · [docs/adr/](docs/adr/) |
| 语义召回行为、权重、查询参数、数据生命周期 | [docs/design/semantic-recall.md](docs/design/semantic-recall.md) · [docs/catalog-search.md](docs/catalog-search.md) |
| 召回评测、公开集与演示基线 | [docs/semantic-recall.md](docs/semantic-recall.md) · [docs/embedding-eval.md](docs/embedding-eval.md) |
| 本地部署、验收脚本、排障、演示、Windows | [docs/deployment.md](docs/deployment.md) · [docs/demo-deploy.md](docs/demo-deploy.md) · [docs/demo.md](docs/demo.md) |
| 连接器 / Embedding / Web 实现 | [docs/connector.md](docs/connector.md) · [docs/embedding.md](docs/embedding.md) · [docs/web.md](docs/web.md) |
| 验收标准、证据与未完成项 | [docs/design/acceptance.md](docs/design/acceptance.md) · [docs/acceptance-record.md](docs/acceptance-record.md) |
| Agent 全流程参与的全栈项目落地方法论（通用；非本项目专属） | [docs/playbooks/agent-fullstack-delivery.md](docs/playbooks/agent-fullstack-delivery.md) |
| 全部文档索引 | [docs/README.md](docs/README.md) |

## 改动流程

1. 判断改动落在哪层：契约、核心、表面、SDK、Web、连接器、文档或平台。
2. 契约变更先改 `spec/`（OpenAPI / JSON Schema / 错误码 / 审计动作），再改 core，最后改表面与 SDK 生成物。
3. 新增表面时复用 core，只写协议适配与参数映射；不把业务裁决复制到表面或客户端。
4. 与改动相关的测试和文档同批完成；全量门禁、异常边界和完整 HTTP 检索在集成节点或全量验收时执行，不随每次常规迭代全量运行。

完成标准：相关测试通过，且新增或变更行为在 `docs/`（及必要的 `spec/`）有对应说明；全量验收时 `bash scripts/e2e.sh --with-gates` 全绿。

## 命令与验证

```bash
source tmp/toolchain/env.sh       # 加载本机 Go/Node/uv 工具链（系统已具备可跳过）
bash scripts/e2e.sh --with-gates  # 全量验收：重置数据卷 → 后端/连接器/Web E2E → 日志扫描 → 代码与文档门禁
bash scripts/check-docs.sh        # 文档相对链接与 README/AGENTS 入口预算检查
```

- **`scripts/e2e.sh` 默认重置 `feedstock` Compose 项目的数据卷与 `tmp/e2e`**，不要在有价值数据上运行；端口 8443/9443 需空闲，不要与其他栈并行。
- 各分项命令（Go 测试、contract-check、连接器/embedding/Web 测试、Web E2E、连接器打包、演示脚本）见 [docs/deployment.md](docs/deployment.md) 第 8.4 节；演示部署与 `./demo.sh eval` 见 [docs/demo-deploy.md](docs/demo-deploy.md) 与 [docs/semantic-recall.md](docs/semantic-recall.md)。
- 并行跑测试库时用 `PG_PORT` 指定不同端口，避免与默认 55432/55439 冲突。
- Web E2E 需要 `tmp/e2e/e2e-state.json`（由 `e2e-backend.sh` 产生）；Web 检查为 `cd web && npm run check`。

## 约定

- 文档与提交信息用中文；代码标识符与对外协议字段用英文。
- **安全默认拒绝**：未声明可访问的资源一律不可访问。
- 日志与错误信息不出现原始数据、凭据或未脱敏个人信息。
- **兼容性策略**：发布稳定版本之前不做历史版本/旧数据兼容——不保留兼容层、旧参数别名、旧数据迁移/回填工具；破坏性变更直接重置数据卷并重新接入。稳定版本发布后再定义版本兼容窗口、迁移与旧客户端支持策略。
- 新增运行时依赖需在变更说明中写明用途与替代方案。
- 文档按入口分层：`README.md` 只做项目入口、快速开始、仓库结构与导航；较长的命令/规则/实现细节放 `docs/` 并以链接指向；不要让 README 或 `docs/README.md` 变成第二份手册。
- **文档只描述当前状态与最终决策**：不保留历史分支、提交、票据、验收重跑过程、旧方案或旧兼容说明；过程历史由 git 保存。代码注释同样以当前行为为准。
- **验收环境隔离**：开发/自动化验收栈使用 Compose 项目 `feedstock`（8443/9443,9444）；人工验收环境使用独立部署，默认位于项目 `tmp/acceptance/feedstock-demo`（项目/网络 `feedstock-demo`，端口 8543/9543,9544），不随开发提交自动更新。未明确要求时不得创建、启动、更新或重置人工验收环境；`scripts/e2e.sh`、`scripts/dev-up.sh` 只更新开发/自动化验收栈。

## 范围边界（不承诺）

MVP 不含 MCP、检索 CLI/SKILL、项目 ZIP、HTTP Range/断点续传、取数回执、字段级脱敏、L3/L4、备份恢复、登录失败锁定、SSO/MFA、连接器 IP 白名单、真实 CA 浏览器信任、systemd 服务化；语义检索仅覆盖中文，不做 rerank/LLM 重排、正文 chunk、中文分词，不新增匹配原因字段。真实业务语料检索验收（L5）未完成。详见 [docs/current.md](docs/current.md)、[docs/acceptance-record.md](docs/acceptance-record.md) 与 [docs/deployment.md](docs/deployment.md) 第 13 节。

## Issue tracker

Issues 以 markdown 文件存放在 `.scratch/<feature-slug>/`；流程见 [docs/agents/issue-tracker.md](docs/agents/issue-tracker.md)。

## Triage labels

使用 canonical 角色标签，见 [docs/agents/triage-labels.md](docs/agents/triage-labels.md)。

## Domain docs

业务规则唯一来源为 [docs/current.md](docs/current.md)；系统设计在 [docs/design/](docs/design/README.md)；架构决策在 [docs/adr/](docs/adr/)。根 `GLOSSARY.md` 尚未建立（缺失时按 [docs/agents/domain.md](docs/agents/domain.md) 静默跳过；术语以 `docs/current.md` 与 `docs/design/` 为准）。

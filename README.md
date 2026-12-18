# feedstock

面向 LLM 与 agent 的数据供给层：原始数据留在本域、受控访问；中心侧只用摘要描述完成集中检索；通过统一接入标准与 SDK（API / CLI / MCP / SKILL）把治理后的数据精确、安全地交给 agent。

当前为 MVP（v1）实现：检索中心、连接器、Web 管理台、自有 embedding 服务与本地验收栈。业务范围与未完成项见 [docs/current.md](docs/current.md)、[docs/acceptance-record.md](docs/acceptance-record.md)；技术迭代方向见 [docs/roadmap.md](docs/roadmap.md)。

## 核心概念

- **数据源（Source）**：原始数据的拥有者与存储域；原始字节留在数据源，权限由数据源裁决。
- **描述符（Descriptor）**：原始数据的摘要与契约，包含语义摘要、结构、定位方式、访问策略、版本与新鲜度、质量信号。
- **目录（Catalog）**：描述符的集中索引与检索面。
- **连接器（Connector）**：实现接入标准、把数据源注册进目录的适配器。
- **上下文包（Context Package）**：在授权后交给 LLM 的最终输入，含摘要、片段或引用、出处、时效与权限标记。

接入标准需要回答的问题（身份与出处、语义摘要、结构、访问、时效、质量）与字段约定见 [docs/design/systems/contract.md](docs/design/systems/contract.md) 与 [spec/README.md](spec/README.md)。

## 快速开始

前置环境（Linux/WSL2、Docker Compose、Go/Node/Python 工具链）见 [docs/deployment.md](docs/deployment.md) 第 1–2 节。

```bash
source tmp/toolchain/env.sh      # 若本机尚未加载工具链
bash scripts/dev-up.sh           # 构建并启动开发栈 → https://localhost:8443
bash scripts/e2e.sh --with-gates # 全量验收（会重置开发数据卷）
```

- 人工验收环境（独立部署、与开发栈隔离，默认 `tmp/acceptance/feedstock-demo`，访问 <https://localhost:8543/>；仅在明确要求时创建或更新）：`bash scripts/demo.sh deploy`，账号与管理命令见 `./demo.sh --help` 或 [docs/demo-deploy.md](docs/demo-deploy.md)。
- 完整部署、脚本、故障排查与 Windows 访问：[docs/deployment.md](docs/deployment.md)、[docs/demo.md](docs/demo.md)。
- 开发约定、不变量、改动流程、测试分项与 issue tracker：[AGENTS.md](AGENTS.md)。

## 仓库结构

```text
spec/          接口事实源：OpenAPI、JSON Schema、错误码、审计动作、固定向量
src/           中心（cmd/center、core、surfaces/http）、SDK 生成物、连接器、embedding 服务
web/           React + TypeScript + Vite 管理与发现界面
docker/        Compose、Center/Embedding 镜像、固定测试 CA
scripts/       启动/停止、部署、验收、评测、连接器打包与文档检查
tests/         契约、中心、连接器、embedding、后端 E2E、Web Playwright
docs/          业务规则、设计与 ADR、部署与验收、实现说明
```

## 文档导航

| 想了解 | 入口 |
| --- | --- |
| 业务规则、权限、审计、当前边界 | [docs/current.md](docs/current.md)（唯一业务规则来源） · [docs/roadmap.md](docs/roadmap.md) · [docs/backlog.md](docs/backlog.md) |
| 接口、字段、错误码、版本与审计动作 | [spec/README.md](spec/README.md) · [docs/catalog-search.md](docs/catalog-search.md) |
| 系统设计、技术基线、ADR | [docs/design/README.md](docs/design/README.md) · [docs/adr/](docs/adr/) |
| 语义召回设计、评测与基线 | [docs/design/semantic-recall.md](docs/design/semantic-recall.md) · [docs/semantic-recall.md](docs/semantic-recall.md) · [docs/embedding-eval.md](docs/embedding-eval.md) |
| 部署、演示、运维与排障 | [docs/deployment.md](docs/deployment.md) · [docs/demo-deploy.md](docs/demo-deploy.md) · [docs/demo.md](docs/demo.md) |
| 连接器 / Embedding / Web 实现 | [docs/connector.md](docs/connector.md) · [docs/embedding.md](docs/embedding.md) · [docs/web.md](docs/web.md) |
| 验收方式与验收记录 | [docs/design/acceptance.md](docs/design/acceptance.md) · [docs/acceptance-record.md](docs/acceptance-record.md) |
| Agent 全流程参与的全栈项目落地方法论（通用、可复用） | [docs/playbooks/agent-fullstack-delivery.md](docs/playbooks/agent-fullstack-delivery.md) |
| 全部文档索引 | [docs/README.md](docs/README.md) |

## 当前状态与约定

- 当前只发布 v1；**稳定版本发布前不做历史版本/旧数据兼容**，破坏性变更直接重置数据并重新接入（完整约定见 [AGENTS.md](AGENTS.md)）。
- 语义检索仅覆盖中文；真实业务语料检索验收（L5）未完成；生产部署与网络事项见 [docs/backlog.md](docs/backlog.md)。
- 参与开发、运行测试或使用 coding agent 时，先读 [AGENTS.md](AGENTS.md)。

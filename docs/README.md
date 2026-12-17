# 文档索引

本目录是 feedstock 的业务规则、技术设计、实现说明与验收记录。项目入口（介绍、快速开始、仓库结构）见 [根 README](../README.md)；agent 工作约定（不变量、改动流程、测试与 issue tracker）见 [AGENTS.md](../AGENTS.md)；接口事实源见 [spec/README.md](../spec/README.md)。

## 仓库入口

- [README.md](../README.md)：项目介绍、核心概念、快速开始、仓库结构与文档导航（面向使用者/贡献者）。
- [AGENTS.md](../AGENTS.md)：coding agent 入口——不变量、按任务分支的导航指针、改动流程、测试命令、约定、issue tracker 与范围边界。
- [spec/README.md](../spec/README.md)：接口与接入契约事实源。

## 业务规则与范围

- [当前版本（MVP）业务规则](current.md)：唯一业务规则来源；验收以它和 `spec/` 为准。
- [技术迭代方向](roadmap.md) · [候选项](backlog.md)
- [场景文档](scenarios/README.md)：公司运营、项目管理场景与能力规划（场景价值验收另行进行）。
- [架构图与说明](architecture/README.md)

## 对外交付

- [OPAT 两个项目业务功能清单](deliverables/opat-两个项目-业务功能清单.xlsx)：feedstock 与 Any Connectors 的完整交付功能清单（业务功能、文档、SKILL/MCP、各模块生产部署和场景验证范围）。

## 技术设计与决策

- [技术设计（MVP）](design/README.md)：系统划分、技术基线、验收方式与并行开发规则。
- [语义召回设计](design/semantic-recall.md)：描述符多向量、8 通道加权 RRF、查询参数、重嵌入与数据生命周期、公开集评测与限制。
- [功能验收方式](design/acceptance.md)：验收层级、夹具、业务规则追踪与门禁。
- [架构决策记录（ADR）](adr/)（0001–0009）；语义召回见 [ADR-0009](adr/0009-descriptor-multivector-rrf-recall.md)。
- [系统技术选项与验收](design/systems/README.md)：契约、中心、连接器、Embedding、Web、平台。

## 方法沉淀（可复用）

- [Agent 全流程参与的全栈项目落地方法论](playbooks/agent-fullstack-delivery.md)：与具体项目/技术栈无关的通用方法论——项目落地骨架、从立项到运维的十阶段流程、agent 角色与上下文工程、并行写作用域与评审、测试验收快慢环、前后端迭代、规模适配、度量/反模式与模板；可整篇复制到其它项目。

## 实现与运维

- [人工验收环境部署](demo-deploy.md)：单脚本 `scripts/demo.sh`（`--help` 给出访问地址/账号/命令）将人工验收环境部署到项目 `tmp/feedstock-demo`（独立项目/端口/镜像/卷/连接器，与开发栈隔离；仅在明确要求时创建或更新）。
- [演示环境与演示脚本](demo.md)：`scripts/demo-up.sh` 开发工作区内置演示栈、固定演示账号、12 个示例项目、授权/待办数据、演示动线与证书处理。
- [语义检索召回率评测](semantic-recall.md)：8 通道加权 RRF 的纯 live API 评测（`./demo.sh eval`）：项目级 Recall@1/3/5/10、strict@5、MRR、nDCG@10、候选 Recall@100、反例、权重/k/floors 参数扫描、公开集与真实语料扩展。
- [测试 CA 材料](../docker/certs/README.md)：仓库跟踪的固定测试 CA（安装一次、长期有效；仅本机开发/演示用）。
- [部署与验收手册](deployment.md)：Compose 部署、证书、连接器打包/安装、验收脚本、故障排查与已知限制。
- [连接器实现说明](connector.md)：单端口 HTTPS、接入/取数/心跳、本地存储与恢复、CLI、打包与偏差。
- [中心目录、接入、嵌入索引与检索](catalog-search.md)：接入校验顺序、快照规范化、 四类向量/8 通道 RRF/查询参数、可见性与检索语义、数据生命周期、实现取舍。
- [Embedding 推理服务](embedding.md)：接口、模型与版本、配置、Docker、日志与遗留。
- [Embedding 模型对比评测](embedding-eval.md)：合成中文回归集上的模型对比、资源指标与限制。
- [Web 管理与发现界面](web.md)：页面、PKCE 会话、下载校验、Playwright 规格、已知限制与契约缺口（8.2）。
- [验收记录](acceptance-record.md)：本次 MVP 验收的环境、命令与结果、逐项证据、未完成项与复现步骤。

## 契约、实现与测试入口

- [spec/README.md](../spec/README.md)：OpenAPI、JSON Schema、错误码、审计动作、规范化与固定向量。
- `src/core/`（中心核心包，`src/core/policy/README.md`、`tests/center/README.md` 为策略与测试说明）；`src/surfaces/http/`（HTTP 表面）；`src/cmd/center/`（中心入口）；`src/sdk/`（生成物与无漂移检查）。
- `src/connector/README.md`、`tests/connector/README.md`；`src/embedding/README.md`、`tests/embedding/`；`web/README.md`、`tests/web/`；`tests/e2e/`（后端闭环 E2E 与日志扫描）。

## 文档约定

- 文档与提交信息用中文；代码标识符与对外协议字段用英文。
- 入口分层：`README.md` 只做项目入口、快速开始、仓库结构与导航（≤120 行）；`AGENTS.md` 只做 agent 工作入口（≤180 行）；长命令、规则与实现细节放在 `docs/`，由入口链接指向。`bash scripts/check-docs.sh`（已纳入 `e2e.sh --with-gates`）检查 README/AGENTS 预算与全部 Markdown 的相对链接。
- 验收记录只保留结论、版本、环境、夹具标识、运行范围与脱敏证据，不保留真实原文和凭据。
- 文档只描述当前状态与最终决策；历史分支、提交、票据、验收重跑过程、旧方案和旧兼容说明不进入当前文档，过程历史由 git 保存。
- 业务规则以 [current.md](current.md) 为准，接口以 [spec/](../spec/README.md) 为准；ADR 与本文档冲突时以 ADR 和 `docs/current.md` 为准。

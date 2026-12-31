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
- [语义召回设计](design/semantic-recall.md)：描述符多向量、8 通道加权 RRF、中文词法与 BM25、查询参数、重嵌入与数据生命周期、公开集评测与限制。
- [功能验收方式](design/acceptance.md)：验收层级、夹具、业务规则追踪与门禁（含 MCP/agent 表面、检索质量、部署安装）。
- [架构决策记录（ADR）](adr/)（0001–0016）：语义召回见 [ADR-0009](adr/0009-descriptor-multivector-rrf-recall.md)、混合检索质量见 [ADR-0012](adr/0012-hybrid-retrieval-quality.md)；本地 MCP、agent CLI 与数据接入指南见 [ADR-0016](adr/0016-agent-cli-and-mcp-ingest-guide.md)（当前决策，取代 [ADR-0013](adr/0013-connector-hosted-local-mcp.md)、[ADR-0014](adr/0014-agent-cli-boundary.md)、[ADR-0015](adr/0015-connector-binary-delivery.md) 中关于三工具/旧 agent 工具/独立 SKILL/三二进制→两二进制的相关决策；[ADR-0010](adr/0010-mcp-surface.md) 为更早被取代的历史决策）；部署 CA 与连接器证书签发见 [ADR-0011](adr/0011-deployment-ca-and-connector-enrollment.md)。
- [系统技术选项与验收](design/systems/README.md)：契约、中心、连接器、Embedding、Web、平台。

## 方法沉淀（可复用）

- [Agent 全流程参与的全栈项目落地方法论](playbooks/agent-fullstack-delivery.md)：与具体项目/技术栈无关的通用方法论——项目落地骨架、从立项到运维的十阶段流程、agent 角色与上下文工程、并行写作用域与评审、测试验收快慢环、前后端迭代、规模适配、度量/反模式与模板；可整篇复制到其它项目。

## 实现与运维

- [人工验收环境部署](demo-deploy.md)：单脚本 `scripts/demo.sh`（`--help` 给出访问地址/账号/命令）将人工验收环境部署到项目 `tmp/acceptance/feedstock-demo`（独立项目/端口/镜像/卷/连接器，与开发栈隔离；仅在明确要求时创建或更新）。
- [演示环境与演示脚本](demo.md)：`scripts/demo-up.sh` 开发工作区内置演示栈、固定演示账号、12 个示例项目、授权/待办数据、演示动线与证书处理。
- [本地 MCP 使用指南](mcp.md)：连接器内嵌 HTTP 回环 `/mcp`（仅 loopback、Host 白名单、连接器 PAT、无需 CA）、`mcp config` 配置输出、CA 字段与 `ca trust` 用途、五工具示例（检索/详情/申请 + 只读接入指南/工作根）、`feedstock-connector-agent download` 下载闭环、错误排障与安全边界；契约见 [spec/mcp/](../spec/mcp/README.md)。
- [数据治理规范](data-governance.md)：人类/所有者完整规范——项目/文件描述符、命名与摘要写作、密级与 discoverability、敏感信息边界、全量快照接入、检查清单与复核流程；精简 agent 接入指南由 `feedstock-connector-agent guide` 与 MCP `feedstock_get_ingest_guide` 提供（唯一来源 `src/internal/agentguide/guide.md`），离线预检用 `feedstock-connector-agent validate --request <file>`。
- [中心 Linux 交互式部署与离线镜像包](center-install.md)：离线镜像安装/更新包（Web 嵌入二进制、运行镜像无 Node）、安装器、非交互参数、部署 CA/组织 CA、连接器证书签发开关、初始密码与 `center.sh`。
- [连接器终端配置（setup）](connector-setup.md)：Go 实现的交互/非交互配置、引导模式、CA 指纹核对与系统信任、账户与所有权、PAT 文件、自动签发/已有证书、安装后的全局 CLI 用法、SAN 限制与 Windows 说明。
- [连接器 Linux 容器化安装与升级](connector-container.md)：Go 两二进制最小离线镜像包、安装/升级/`--reconfigure`/形态切换拒绝、全局 CLI 与指针/PATH、host 网络、持久化数据目录、`connector.sh` 命令面、`feedstock-connector-agent` 的 `ingest` 任务临时目录与路径改写、`download`/`mcp config`/`ca` 与卸载、旧 agent 工具残留与旧 `skills` 清理（升级清理 `<data>/skills`、卸载清理 `<install>/skills`）。
- [Windows 连接器托盘后台应用设计](design/windows-connector-tray.md)：per-user 托盘、安装/更新/卸载脚本、实例控制入口、全局 CLI helper/转发与指针/PATH、`data\` 布局、启动项与验收边界。
- [Windows 连接器人工验收清单](windows-connector-acceptance.md)：实机验收步骤（两 `.exe` 包/编码/`RELEASE-INFO`/`SHA256SUMS`、安装/升级、旧 Node 同目录升级、全局 CLI 与冲突、指针 ACL、托盘、多实例与卸载、旧 agent 工具残留与升级旧 `skills` 残留清理）与记录模板；2026-12-30 三设备验收覆盖的是当时交付的 Windows 安装包（Node 内置运行时实现）；当前 Go 两二进制 Windows 包的实机安装/CA 信任/接入/取数与其余清单项待逐项复验，复验前不宣称 Go 版 Windows 主链路或全清单已实机通过。
- [语义检索召回率评测](semantic-recall.md)：8 通道加权 RRF 的纯 live API 评测（`./demo.sh eval`）：项目级 Recall@1/3/5/10、strict@5、MRR、nDCG@10、候选 Recall@100、反例、权重/k/floors 参数扫描、公开集与真实语料扩展。
- [语义检索评测查询集](../tests/semantic-recall/README.md)：演示/挑战/留出查询集、冻结门禁与运行方式。
- [测试 CA 材料](../docker/certs/README.md)：仓库跟踪的固定测试 CA（安装一次、长期有效；仅本机开发/演示用）。
- [部署与验收手册](deployment.md)：Compose 部署、证书、连接器打包/安装、验收脚本、故障排查与已知限制。
- [连接器实现说明](connector.md)：HTTPS 服务端口与独立 HTTP 回环 MCP 端口、接入/取数/心跳、内嵌本地 MCP 与 `mcp config`、`health` 探测、宿主机 agent CLI（`--work-root`、`validate`/`ingest`/`download`）、本地存储与恢复、全局 CLI `feedstock-connector`、实例控制入口、安装/升级/卸载、容器 `ingest` 任务临时目录、唯一 agent 指南与旧残留清理、打包与偏差。
- [中心目录、接入、嵌入索引与检索](catalog-search.md)：接入校验顺序、快照规范化、四类向量/8 通道 RRF/查询参数、可见性与检索语义、数据生命周期、实现取舍。
- [Embedding 推理服务](embedding.md)：接口、模型与版本、配置、Docker、日志与遗留。
- [Embedding 模型对比评测](embedding-eval.md)：合成中文回归集上的模型对比、资源指标与限制。
- [Web 管理与发现界面](web.md)：页面、PKCE 会话、名称展示与 UUID 去除、授权资源选择器与高级 ID 筛选、下载校验、Playwright 规格、已知限制与已确认增补（8.2）。
- [验收记录](acceptance-record.md)：当前验收的环境、命令、结果、未完成项与复跑方式。

## 契约、实现与测试入口

- [spec/README.md](../spec/README.md)：OpenAPI、JSON Schema、错误码、审计动作、规范化与固定向量；[spec/mcp/](../spec/mcp/README.md)：连接器内嵌本地 MCP 契约、五工具与示例。
- `src/core/`（中心核心包，`src/core/policy/README.md`、`tests/center/README.md` 为策略与测试说明）；`src/surfaces/http/`（HTTP 表面）；`src/cmd/center/`（中心入口）；`src/sdk/`（生成物与无漂移检查）。
- `src/internal/agentguide/guide.md`（唯一 agent 接入指南，`feedstock-connector-agent guide` 与 MCP `feedstock_get_ingest_guide` 共用）；`src/internal/agentcli/`（`feedstock-connector-agent` 实现）。
- `src/connector/README.md`（最小包说明与打包资产）、`tests/connector/README.md`（连接器 Go 测试、内嵌本地 MCP、agent CLI 与下载、安装器/包内容/Windows 静态测试）；`src/embedding/README.md`、`tests/embedding/`；`web/README.md`、`tests/web/`；`tests/e2e/`（后端闭环 E2E 与日志扫描）；`tests/deploy/README.md`、`scripts/e2e-installers.sh`、`scripts/e2e-offline-packages.sh`（Linux 中心离线镜像包、连接器独立包与容器离线包部署验证）。
- 连接器全局 CLI `feedstock-connector` 与实例控制入口说明见 [connector.md](connector.md) 第 6 节；安装形态与目录布局见第 7 节；连接器 Go 测试与构建命令见第 9 节。

## 文档约定

- 文档与提交信息用中文；代码标识符与对外协议字段用英文。
- 入口分层：`README.md` 只做项目入口、快速开始、仓库结构与导航（≤120 行）；`AGENTS.md` 只做 agent 工作入口（≤180 行）；长命令、规则与实现细节放在 `docs/`，由入口链接指向。`bash scripts/check-docs.sh`（已纳入 `e2e.sh --with-gates`）检查 README/AGENTS 预算与全部 Markdown 的相对链接。
- 验收记录只保留结论、版本、环境、夹具标识、运行范围与脱敏证据，不保留真实原文和凭据。
- 文档只描述当前状态与最终决策；历史分支、提交、票据、验收重跑过程、旧方案和旧兼容说明不进入当前文档，过程历史由 git 保存。
- 业务规则以 [current.md](current.md) 为准，接口以 [spec/](../spec/README.md) 为准；ADR 与本文档冲突时以 ADR 和 `docs/current.md` 为准。

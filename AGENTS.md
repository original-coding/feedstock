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
| 本地 MCP 契约、配置、五工具（检索/详情/申请 + 接入指南/工作根）与安全边界 | [spec/mcp/README.md](spec/mcp/README.md) · [docs/mcp.md](docs/mcp.md) · [docs/connector.md](docs/connector.md) · [tests/connector/README.md](tests/connector/README.md) |
| 数据治理、描述符写作与接入检查 | [docs/data-governance.md](docs/data-governance.md)（人类/所有者完整规范）· `feedstock-connector-agent guide` / MCP `feedstock_get_ingest_guide`（唯一 agent 接入指南，源 `src/internal/agentguide/guide.md`）；离线预检 `feedstock-connector-agent validate --request <file>` |
| 系统划分、技术基线、ADR、已确认取舍 | [docs/design/README.md](docs/design/README.md) · [docs/adr/](docs/adr/) |
| 语义召回行为、权重、查询参数、数据生命周期 | [docs/design/semantic-recall.md](docs/design/semantic-recall.md) · [docs/catalog-search.md](docs/catalog-search.md) |
| 召回评测、查询集与冻结门禁 | [docs/semantic-recall.md](docs/semantic-recall.md) · [tests/semantic-recall/README.md](tests/semantic-recall/README.md) · [docs/embedding-eval.md](docs/embedding-eval.md) |
| 中心 Linux 离线镜像安装、部署 CA 与证书签发 | [docs/center-install.md](docs/center-install.md) · [docs/connector-container.md](docs/connector-container.md) · [docs/adr/0011-deployment-ca-and-connector-enrollment.md](docs/adr/0011-deployment-ca-and-connector-enrollment.md) |
| 连接器配置、全局 CLI、安装/卸载、Windows 验收与实现 | [docs/connector-setup.md](docs/connector-setup.md) · [docs/connector.md](docs/connector.md) · [docs/connector-container.md](docs/connector-container.md) · [docs/design/windows-connector-tray.md](docs/design/windows-connector-tray.md) · [docs/windows-connector-acceptance.md](docs/windows-connector-acceptance.md) · [tests/connector/README.md](tests/connector/README.md) |
| 本地部署、验收脚本、排障、演示 | [docs/deployment.md](docs/deployment.md) · [docs/demo-deploy.md](docs/demo-deploy.md) · [docs/demo.md](docs/demo.md) |
| Embedding / Web 实现 | [docs/embedding.md](docs/embedding.md) · [docs/web.md](docs/web.md) |
| 验收标准、证据与未完成项 | [docs/design/acceptance.md](docs/design/acceptance.md) · [docs/acceptance-record.md](docs/acceptance-record.md) · [tests/deploy/README.md](tests/deploy/README.md) |
| Agent 全流程参与的全栈项目落地方法论（通用；非本项目专属） | [docs/playbooks/agent-fullstack-delivery.md](docs/playbooks/agent-fullstack-delivery.md) |
| 全部文档索引 | [docs/README.md](docs/README.md) |

## 改动流程

1. 判断改动落在哪层：契约、核心、表面（HTTP/MCP）、SDK、Web、连接器、文档或平台。
2. 契约变更先改 `spec/`（OpenAPI / JSON Schema / 错误码 / 审计动作；本地 MCP 改 `spec/mcp/` 并同步连接器内嵌契约镜像/测试与 `docs/mcp.md`），再改 core，最后改表面与 SDK 生成物。
3. 新增表面时复用 core，只写协议适配与参数映射；不把业务裁决复制到表面或客户端。本地 MCP 内嵌于连接器，中心工具只调用中心 API、不直连数据库，只读接入指南/工作根工具不调用中心；下载由宿主机 `feedstock-connector-agent` 按 ticket 直连连接器完成，接入由同一 agent CLI 预检后提交。
4. 与改动相关的测试和文档同批完成；全量门禁、异常边界和完整 HTTP 检索在集成节点或全量验收时执行，不随每次常规迭代全量运行。

完成标准：相关测试通过，且新增或变更行为在 `docs/`（及必要的 `spec/`）有对应说明；全量验收时 `bash scripts/e2e.sh --with-gates` 全绿，连接器本地 MCP/下载与安装器分项门禁按下方命令执行。

## 命令与验证

```bash
bash scripts/setup-env.sh         # 准备项目内 Go/Node/uv/Python → tmp/.toolchain，Web E2E Playwright → tmp/playwright
bash scripts/setup-env.sh --full  # 可选：用 apt 安装缺失的 Docker/curl/git 等系统依赖到系统
bash scripts/e2e.sh --with-gates  # 全量验收：重置数据卷 → 后端/连接器/Web E2E → 日志扫描 → 代码与文档门禁
bash scripts/check-docs.sh        # 文档相对链接与 README/AGENTS 入口预算检查
bash scripts/contract-check.sh    # 契约测试、生成物无漂移与跨语言向量
PG_PORT=55439 bash tests/center/run.sh -count=1 ./...   # Go 中心/集成测试（自管临时库）
bash scripts/run.sh go test ./src/internal/connector/... ./src/internal/agentguide/... ./src/internal/agentcli/... ./src/cmd/feedstock-connector/... ./src/cmd/feedstock-connector-agent/... -count=1  # 连接器/agent Go 测试（含本地 MCP/agent 指南/下载、setup、全局 CLI/实例控制）
bash scripts/build-connector-binaries.sh        # 构建连接器两二进制 → tmp/connector-binaries/（CGO_ENABLED=0）
bash tests/connector/test-container-install.sh  # 容器离线包安装器 + 全局 CLI（真实 Docker + fake 中心；隔离项目/目录/端口，不触碰开发栈/人工验收环境）
bash tests/connector/test-standalone-install.sh # 独立包安装器/升级/卸载（真实包 + fake 中心；缺包自动重建）
bash tests/connector/test-windows-files.sh      # Windows 包资产/入口/安装器与卸载器静态检查
bash tests/connector/test-package-content.sh    # 已构建连接器包的两二进制/ELF/PE/RELEASE-INFO/SHA256SUMS/禁止项/体积门禁
bash tests/connector/test-center-ca-trust.sh    # 中心安装器信任分支（fake root/命令，不改宿主信任）
bash scripts/e2e-installers.sh    # 中心离线镜像包 + 连接器独立包端到端验证（9143/9644，自清理）
bash scripts/e2e-offline-packages.sh  # 中心/连接器容器离线包端到端验证（自动复用当前 HEAD 已有包/镜像；--rebuild 强制重建）
bash scripts/package-center-offline.sh          # 中心离线镜像安装/更新包 → tmp/center-package-offline/（唯一正式安装路径；需已提交快照）
bash scripts/package-connector.sh               # 连接器 Linux 独立包 / Windows zip → tmp/connector-package/
bash scripts/package-connector-container.sh    # 连接器 Linux 容器离线包 → tmp/connector-container-package/
```

- **`scripts/e2e.sh` 默认重置 `feedstock` Compose 项目的数据卷与 `tmp/e2e`**，不要在有价值数据上运行；端口 8443/9443 需空闲，不要与其他栈并行。
- 各分项命令（Go/契约/连接器/embedding/Web 测试、本地 MCP/agent CLI、安装器/中心/连接器打包、检索评测、演示脚本）见 [docs/deployment.md](docs/deployment.md) 第 8.4 节与各专项 README；演示部署与 `./demo.sh eval` 见 [docs/demo-deploy.md](docs/demo-deploy.md) 与 [docs/semantic-recall.md](docs/semantic-recall.md)。
- 并行跑测试库时用 `PG_PORT` 指定不同端口，避免与默认 55432/55439 冲突。
- Web E2E 需要 `tmp/e2e/e2e-state.json`（由 `e2e-backend.sh` 产生）；Web 检查为 `cd web && npm run check`。
- 部署安装器与连接器端到端验证（含本地 MCP/下载）使用独立项目/端口/目录，不重置开发栈或人工验收环境；细节见 [tests/deploy/README.md](tests/deploy/README.md) 与 [tests/connector/README.md](tests/connector/README.md)。

## 约定

- 文档与提交信息用中文；代码标识符与对外协议字段用英文。
- **安全默认拒绝**：未声明可访问的资源一律不可访问。
- 日志与错误信息不出现原始数据、凭据或未脱敏个人信息。
- **兼容性策略**：发布稳定版本之前不做历史版本/旧数据兼容——不保留兼容层、旧参数别名、旧数据迁移/回填工具；破坏性变更直接重置数据卷并重新接入。稳定版本发布后再定义版本兼容窗口、迁移与旧客户端支持策略。
- 新增运行时依赖需在变更说明中写明用途与替代方案。
- 文档按入口分层：`README.md` 只做项目入口、快速开始、仓库结构与导航；较长的命令/规则/实现细节放 `docs/` 并以链接指向；不要让 README 或 `docs/README.md` 变成第二份手册。
- **文档只描述当前状态与最终决策**：不保留历史分支、提交、票据、验收重跑过程、旧方案或旧兼容说明；过程历史由 git 保存。代码注释同样以当前行为为准。
- **验收环境隔离**：开发/自动化验收栈使用 Compose 项目 `feedstock`（8443/9443,9444，演示连接器 MCP 回环 9445,9446）；人工验收环境使用独立部署，默认位于项目 `tmp/acceptance/feedstock-demo`（项目/网络 `feedstock-demo`，端口 8543/9543,9544，MCP 回环 9545,9546），不随开发提交自动更新。未明确要求时不得创建、启动、更新或重置人工验收环境；`scripts/e2e.sh`、`scripts/dev-up.sh` 只更新开发/自动化验收栈。

## 范围边界（不承诺）

当前版本包含：连接器以 Go 两二进制交付：`feedstock-connector`（运行时/运维/全局 CLI/实例控制：`serve`、`health`、`setup`、`status`、`info`、`start`、`stop`、`restart`、`logs`、`use`、`uninstall`、`mcp config`、`ca download/trust`，不提供 `ingest`/`download`）与 `feedstock-connector-agent`（宿主机 agent CLI：`guide`、`validate`、`ingest`、`download`；仅宿主机安装/运行，实例只由 `--work-root <数据目录>` 选择，不读取 `install.env`/当前实例指针/环境变量，无默认实例，无直跑模式）；包内仅两二进制、必要引导脚本、最小说明、配置示例与 `RELEASE-INFO`/`SHA256SUMS`，不含 Node/可读源码/实现文档/旧 helper；升级清理旧 `feedstock-connector-download`/`feedstock-connector-ingest` 与旧 `skills` 残留（含 `<data>/skills`），卸载清理 `<install>/skills` 与旧 agent 工具残留（数据目录默认保留），不保留旧命令入口。连接器内嵌本地 MCP 提供 5 个工具（项目检索、项目详情、访问申请 3 个中心工具 + 只读接入指南/工作根 2 个本地工具；独立 HTTP 回环端口、仅同主机 loopback、Host 白名单、连接器 PAT、服务端裁决、不代理原文、不提供治理写操作）。唯一一份精简 agent 接入指南由 `feedstock-connector-agent guide` 与 MCP `feedstock_get_ingest_guide` 共用（源 `src/internal/agentguide/guide.md`）；`validate` 离线预检、`ingest` 自动预检后提交；`download` 按中心 ticket 直连连接器取数并原子落盘。不独立分发数据治理 SKILL 包。部署 CA 系统信任默认处理与手动 CLI（`feedstock-connector ca download`/`ca trust`，宿主侧执行；安装器/`setup` 检查已信任→未信任确认默认是（空回车=是；EOF 取消）/非交互尝试安装，失败给出手工命令并继续；显式跳过真正跳过检查/安装；`install.env` 统一记录 `CA_TRUST_STATE`/`CA_TRUST_STORE`；支持 Debian/Ubuntu、RHEL/Fedora、SUSE、Arch、Alpine 与 Windows CurrentUser/LocalMachine 根，不修改浏览器 NSS）、连接器全局 CLI `feedstock-connector` 与统一实例控制入口、中心 Linux 离线镜像安装/更新包（Web 产物嵌入中心二进制、运行镜像无 Node、安装器随包交付且仅离线镜像正式路径）与部署 CA/连接器证书签发、连接器 Linux 容器离线包/独立包与 Windows 安装包（含安装/升级/卸载与托盘后台应用，连接器包不含技能）、连接器终端 `setup`、Web 主流程以人读名称展示（授权/待办/审计/连接器/项目详情，不要求 UUID）；语义检索采用确定性中文词法归一化、CJK 二元 n-gram 覆盖与 BM25（不做词典/统计分词）。

当前版本不包含/未完成：检索 CLI、治理写操作（MCP 仅提供只读接入指引与工作根）、systemd/Windows Service、项目 ZIP、HTTP Range/断点续传、取数回执、字段级脱敏、L3/L4、备份恢复、登录失败锁定、SSO/MFA、连接器 IP 白名单、CRL/OCSP、默认 LLM 重排/查询改写/新 embedding 模型、真实业务语料检索验收（L5）；2026-12-30 三设备验收覆盖的是当时交付的 Windows 安装包（Node 内置运行时实现）的安装、CA 信任、接入与跨节点取数主链路；当前 Go 两二进制 Windows 包仅完成 Linux 侧包结构/静态检查，实机安装、CA 信任、接入与跨节点取数需按清单复验（复验前不宣称 Go 版 Windows 主链路已实机通过）；Windows 其余人工验收项（托盘、全局 CLI PATH、指针 ACL、旧 Node 同目录升级、卸载、本地 `/mcp`/`mcp config`/`feedstock-connector-agent download`/`ca` 命令等）仍待逐项确认；Linux 真实 root/免密 sudo 下的系统信任安装成功路径需在目标主机补测（自动化以 fake root/命令验证检查、确认、安装、复检与失败分支，不修改宿主信任）；不提供 CA 上传/轮换/私钥管理界面或 API、不修改浏览器 NSS 信任库。详见 [docs/current.md](docs/current.md)、[docs/acceptance-record.md](docs/acceptance-record.md) 与 [docs/deployment.md](docs/deployment.md) 第 13 节。

设计不包含（不承诺）：独立 MCP 进程/容器、stdio、共享 HTTP 多用户部署、远端 MCP/远端文件系统/远端下载交付；连接器按单用户/专用主机使用。

## Issue tracker

Issues 以 markdown 文件存放在 `.scratch/<feature-slug>/`；流程见 [docs/agents/issue-tracker.md](docs/agents/issue-tracker.md)。

## Triage labels

使用 canonical 角色标签，见 [docs/agents/triage-labels.md](docs/agents/triage-labels.md)。

## Domain docs

业务规则唯一来源为 [docs/current.md](docs/current.md)；系统设计在 [docs/design/](docs/design/README.md)；架构决策在 [docs/adr/](docs/adr/)。根 `GLOSSARY.md` 尚未建立（缺失时按 [docs/agents/domain.md](docs/agents/domain.md) 静默跳过；术语以 `docs/current.md` 与 `docs/design/` 为准）。

# 功能验收方式

[返回技术设计](README.md)

> 状态：已确认 · 2026-12-18

## 1. 目的与原则

本文定义 feedstock MVP 的功能验收方式：验收什么、在哪里验、用什么证据、谁签名。业务规则以 [docs/current.md](../current.md) 为准；架构范围以 [ADR](../adr/) 为准。可迁移到其它项目的通用方法（含测试验收、快慢环门禁与前后端迭代）见 [Agent 全流程参与的全栈项目落地方法论](../playbooks/agent-fullstack-delivery.md)。

- **按行为验收**：通过公开 API、连接器接口、文件系统结果和浏览器界面观察行为，不以“代码写了”或“覆盖率达标”代替规则满足。
- **服务端裁决**：前端隐藏按钮、客户端声明角色或连接器本地判断都不算通过；必须证明服务端拒绝了越权。
- **默认拒绝**：越权路径必须有负向用例，并留下审计。
- **契约先行**：协议字段由 `spec/` 定义；没有契约依据的字段不作为验收对象。
- **可重复**：同一套验收在本地可重复执行；MVP 不把 CI 或特定 runner 作为门槛。
- **最小披露**：验收夹具不使用生产原文、真实凭据或未脱敏个人信息；证据不回写敏感数据。
- **平台验收与场景价值验收分开**：本文通过不代表公司运营周会场景已经产生价值；场景效果仍由具体场景按真实使用验证。
- **单元测试保持聚焦**：优先用契约、集成、E2E 和人工验收覆盖行为，不为覆盖率追求复杂或庞大的单元测试。
- **后端闭环不依赖前端**：后端闭环使用中心 API、连接器、数据库和测试调用方验证业务链路；Web 界面验收单独执行，不作为后端闭环的前置条件。
- **正常流程优先，不过度设计**：验收从业务正常流程出发；负向、边界和异常组合只覆盖规则要求的关键路径、关联改动或全量验收需要，不为穷举组合而设计复杂测试矩阵。
- **按改动范围运行，不每次全量**：日常迭代只验证与改动相关的行为和受影响的负向/边界用例；未修改的行为不重复验证；异常边界、全量回归和完整门禁只在有关联改动、集成节点或全量验收时运行。

## 2. 验收层级与证据

| 层级 | 内容 | 主要执行者 | 证据 |
| --- | --- | --- | --- |
| L0 契约 | OpenAPI/JSON Schema 校验、生成客户端、固定 hash 向量、本地 MCP 工具/协议契约 | `spec`、连接器 | 本地测试输出、向量结果、生成物无漂移检查、`src/internal/connector/mcp` 契约用例 |
| L1 单元/组件 | 策略矩阵、状态机、规范化、原子写、token/ticket 状态、下载路径与 hash 校验 | 各系统 | 单元测试报告；失败用例名 |
| L2 集成 | 中心 + 真实 PostgreSQL；连接器 + 临时工作目录 + 中心边界；Web + 真实 API；连接器本地 MCP/下载 + fake 中心/连接器 | 各系统 | 集成测试报告；数据库/文件状态断言；`src/internal/connector/mcp`、`instance`、`agentcli` 的 Go 测试矩阵 |
| L3 后端闭环 | 真实中心、连接器、PostgreSQL、HTTP 与本地 MCP/CLI 调用方（不依赖 Web）；真实 ticket 直连取数；重启和离线 | `platform` | 后端闭环报告；部署实栈 MCP/下载报告；脱敏请求记录 |
| L4 真实环境/运维 | 干净主机部署、TLS、中心离线镜像包与安装器、部署 CA/连接器证书签发、连接器 `setup`/打包、离线恢复（Linux 自动化；Windows 实机人工） | `platform` + 验收人 | `tests/deploy` 验证报告；部署验收清单；命令输出；人工验收记录 |
| L5 质量评估 | 检索相关性、交互可用性、场景真实使用效果 | 产品/场景负责人 + 研发 | `tests/semantic-recall` 冻结门禁与评测报告；人工验收记录；场景反馈 |

L4/L5 之外，能用自动化验证的规则不靠人工点击验收；TLS、服务安装、证书签发/信任、跨平台分发至少做一次真实环境确认。Web 界面验收独立执行（Chrome 自动化、Edge 人工），不作为后端闭环的依赖。

### 2.1 增量能力的验收入口

- **本地 MCP、agent 指南与下载**：契约与工具定义以 `spec/mcp/` 为准；连接器内嵌 HTTP 回环 `POST /mcp` 的协议/认证/Host 白名单/本地限制/五工具（含两个本地只读工具的最小包络、工作根解析与 `mcp.work_root_unavailable`）由 `src/internal/connector/mcp` 的 Go 测试覆盖（`bash scripts/run.sh go test ./src/internal/connector/mcp/... -count=1`）；唯一指南（`src/internal/agentguide/guide.md`）一致性/边界由 `src/internal/agentguide` 测试覆盖；`feedstock-connector-agent` 的 `guide`/`validate`/`ingest`/`download`、`--work-root` 语义、Go 预检、容器 `/data` 映射与 `.ingest-tmp`、目标路径/覆盖/原子写/哈希校验/失败清理、自身凭据脱敏由 `src/internal/agentcli` 的 Go 测试覆盖；`mcp config`、`setup` 下一步与卸载清理由 `src/internal/connector/instance`、`setup` 测试覆盖；安装器/包内容测试见 `tests/connector/test-*.sh`；部署实栈（真实中心/连接器/容器/独立包）的本地 `/mcp`、`mcp config`、agent CLI 接入/下载与容器工作根/任务临时目录由 [tests/deploy/README.md](../../tests/deploy/README.md) 的部署门禁覆盖（`bash scripts/e2e-installers.sh`、`bash scripts/e2e-offline-packages.sh`）。MCP 仅同主机 loopback、Host 白名单、单用户连接器 PAT、无需 CA；HTTPS 端口不提供 `/mcp`；不提供 stdio、远端 MCP/远端文件系统/远端下载交付或共享 HTTP 多用户部署；不新增权限/审批规则，验收以服务端裁决与最小披露为准。
- **检索质量**：查询集与冻结门禁见 [tests/semantic-recall/README.md](../../tests/semantic-recall/README.md)；演示/挑战/留出三集分别以 R@5 与反例条数冻结（留出集加 bootstrap 1000），公开集 EcomRetrieval 以既有离线脚本的校准 RRF 基线为不回退门槛（不经过中心新词法，新代码未在 Ecom live 重测）；`keyword` 消融与参数扫描仅作诊断。所有结论附查询集、命令、参数、模型/环境版本；L5 未完成前不宣称领域验收。
- **部署与安装**：Linux 自动化矩阵见 [tests/deploy/README.md](../../tests/deploy/README.md)（`bash scripts/e2e-installers.sh`，独立 Compose 项目/端口/数据卷，覆盖中心离线镜像包安装（无 Node/外置 Web、嵌入 Web）、健康/证书/CA 指纹、`/api/v1/ca`、启用/禁用签发、组织 CA 切换、重跑保留数据、连接器独立包安装/升级/卸载、全局 CLI、`setup`/`health`/`serve`/agent CLI 接入、ticket 下载、本地 `/mcp`/`mcp config`/agent `download`/`ca`、敏感扫描与清理）；容器离线包安装/升级/卸载、`FEEDSTOCK_CONNECTOR_WORK_ROOT` 与 `ingest` 任务临时目录由 `bash scripts/e2e-offline-packages.sh` 覆盖；连接器 Go 测试、安装器、包内容、Windows 静态与系统信任测试见 [tests/connector/README.md](../../tests/connector/README.md)（`bash scripts/run.sh go test ./src/internal/connector/... ./src/internal/agentcli/... ./src/internal/agentguide/... ./src/cmd/feedstock-connector/... ./src/cmd/feedstock-connector-agent/... -count=1` 与 `bash tests/connector/test-*.sh`）。Windows 包只做结构/`RELEASE-INFO`/`SHA256SUMS`/PE/脚本与编码检查，实机按 [docs/windows-connector-acceptance.md](../windows-connector-acceptance.md) 人工验收。

## 3. 验收环境与夹具

### 3.1 固定种子

验收环境至少预置：

- 系统管理员、资源所有者、普通用户、待审批申请人、已停用用户、不同用户拥有的多个连接器。
- 普通用户组、组 owner、组成员、离组成员、有/无有效组授权的人。
- 在线连接器、离线连接器、管理员可查看/重置的他人连接器。
- L1 public 项目/文件（登录用户可直接取数）、L2 文件、public/restricted/hidden 项目和文件、项目最高密级。
- 授权状态：pending、active、rejected、revoked、expired（通过时间注入构造）。
- 被移除后重新出现的文件、hash 变化的新版本、改名文件。

### 3.2 协议与检索夹具

- 规范化快照固定输入/输出向量，覆盖字段排序、标签排序、文件顺序、请求时间和请求 ID 差异。
- 内容 hash 固定向量；错误 hash、缺失文件、L3/L4、空文件列表、密级变更（尝试修改已有文件）、高于项目最高密级等负向快照。
- 密级变更拒绝逻辑必须覆盖：尝试修改已有文件密级时整次接入失败，上一版快照和授权保持不变。
- 非质量类集成测试可用确定性 embedding 替身；中文检索质量评估要使用真实模型和记录版本的评测。
- 中文评测使用演示集（56+4）、挑战集（58+10）、留出集（39+10）与公开集 EcomRetrieval；留出集只做最终判定、不参与调参；真实业务语料由使用方在人工验收时按接入标准组织。
- 本地 MCP/下载夹具：fake 中心/连接器（HTTPS、problem/重定向/截断/分块响应）、临时 PKI、合成下载文件、目标路径/符号链接场景与秘密登记/扫描；真实链路使用独立临时部署与演示账号。MCP/下载不新增业务夹具，复用既有 L1/L2、visible/hidden、pending 等场景。
- 部署安装夹具：临时中心离线镜像安装/更新包与独立 Compose 项目/网络/数据卷/端口；自签部署 CA 与独立组织 CA（仅测试期生成）；禁用签发与启用签发两种模式；合成 `alice` 数据源账户、L1 夹具与唯一原文标记。

### 3.3 时间与故障注入

- 时钟可注入，用于验证 30 分钟 access token、8 小时 refresh token、7 天待审批、90 天授权、5 分钟 ticket、15 秒心跳、1 分钟离线。
- 网络故障/延迟可注入，用于验证连接器离线、中心不可用、接入提交重试、ticket 核销失败。
- 文件系统故障可注入，用于验证临时文件、重命名、崩溃恢复和原子切换。
- 并发测试覆盖重复快照、并发 ticket 核销、审批与撤销竞态、用户停用与进行中请求。
- 当前版本不做登录失败锁定、下载回执、备份恢复的验收。

## 4. 业务规则到验收的追踪

| `current.md` | 主要系统 | 必须的自动化验收 | 需要真实环境/人工确认 |
| --- | --- | --- | --- |
| 2 账户与登录 | 中心、Web | 管理员建号/停号、强制改密、管理员重置、密码策略、登录日志、PKCE、JWT/refresh/PAT 生命周期、停用即时失效、admin 保护 | 浏览器登录/登出；初始密码安全交付；Chrome/Edge 差异 |
| 3 用户组、角色与访问控制 | 中心 | 组动态、角色动作、L1/L2 与 public/restricted/hidden 矩阵、L1 public 直接取数、判定顺序、默认拒绝 | 各角色界面行为 |
| 4 资源与项目模型 | 中心、连接器 | 身份、版本、改名、移除/恢复、密级固定、discoverability、摘要/标签修改边界 | 本地存储与中心元数据一致性 |
| 5 数据接入 | 连接器、中心 | 来源校验、凭据组合、串行/幂等/冲突、空列表、密级继承/变更拒绝、L3/L4 整次失败、原子切换、失败回滚、所有权和管理权重接 | 非回环来源、崩溃恢复、提交重试 |
| 6 连接器 | 连接器、中心 | 凭据动作边界、管理员查看/重置/撤销、心跳/离线、单端口语义、离线取数失败、可选人读名称与未命名回退 | 跨设备 HTTPS、服务安装、网络可达性（2026-12-30 三设备验收覆盖 Node 内置运行时包主链路；Go 两二进制 Windows 包待实机复验） |
| 7 数据发现 | 中心、Web | AND 过滤、混合检索、排序、分页、卡片字段、访问状态、hidden 不泄露；连接器名称/所有者展示 | 公开中文基准、回归用例；真实业务语料验收后置 |
| 8 授权与审批 | 中心、Web | 申请/主动授权、状态机、7/90 天、撤销、组动态、批量同密级、管理权、不能转授；授权/待办人读名称、创建者、申请期限与不可见资源不泄露 | 审批队列、站内待办、真实授权流程 |
| 9 取数 | 中心、连接器 | ticket 签发、绑定、一次性、过期、并发、二次检查、流式、无 Range/ZIP、无下载回执 | 跨设备取数、TLS 信任（2026-12-30 三设备验收覆盖 Node 内置运行时包主链路；Go 两二进制 Windows 包待实机复验）、断网/恢复、浏览器下载 |
| 10 数据管理与运营界面 | Web、中心 | 文件夹视图、详情、授权/申请/撤销、项目删除（仅 owner/admin，清理中心目录与索引，不删除连接器原始数据）、待办、账号/组/连接器管理；主流程名称展示、详情/高级 ID 筛选、授权资源选择器 | 各角色完整操作路径、空/错/离线状态 |
| 11 审计 | 中心、Web | 事件覆盖（含 `connector.certificate_issue`）、取数仅 ticket 操作、查询范围、字段完整、无敏感信息、不可经 API 删除；显示名与 `actor_username` 过滤、不可见资源不泄露名称 | 真实操作核对 |
| 12 主业务链路 | 中心、连接器、HTTP 与本地 MCP/CLI 调用方 | 后端主链路闭环 + 至少一个越权分支；本地 MCP 检索/详情/申请与 agent CLI `download` 实栈 | 干净环境完整跑通一次（2026-12-30 三设备验收覆盖 Node 内置运行时包跨节点主链路；Go 两二进制 Windows 包待实机复验）；Web 另行验收 |
| 本地 MCP 与下载（`spec/mcp/`） | 连接器、中心 | 工具契约一致；HTTP 回环 `/mcp` 仅 loopback、Host 白名单、拒绝 Origin、PAT 认证（含 initialize/tools/list）、五工具（3 中心 + 只读指南/工作根，最小包络与工作根解析/错误）、无下载工具/治理写操作；HTTPS `/mcp` 为 404；`initialize`/指南无自身凭据；`download` 目标路径/覆盖/原子写/哈希校验/失败清理；`mcp config` 字段与离线行为；离线、越权与不可见拒绝；日志/输出无 PAT/ticket/原文 | 真实 MCP 客户端接入；Windows 实机 |
| 检索质量（演示/挑战/留出/Ecom） | 检索、评测 | 三集冻结门禁（R@5 与反例条数）；holdout bootstrap CI；Ecom 既有离线脚本基线不回退（新代码未在 Ecom live 重测）；`keyword` 消融与参数扫描可复现 | 真实业务语料（L5）与默认参数重标定 |
| 部署与安装（中心 Linux / 连接器 Linux 容器与独立包 / Windows） | 平台、连接器 | 中心离线镜像包安装、Web 嵌入与运行镜像无 Node、重跑保留数据；CA 指纹与 `/api/v1/ca`；启用/禁用签发与组织 CA 切换；连接器 Go 两二进制最小包构建与包内容/`RELEASE-INFO`/`SHA256SUMS`；Linux 容器/独立包安装、升级、`--reconfigure`、形态切换拒绝、全局 CLI 与指针、启停不删数据、卸载语义与旧 agent 工具/`skills` 残留清理（升级清理 `<data>/skills`；卸载清理 `<install>/skills`）、容器 `FEEDSTOCK_CONNECTOR_WORK_ROOT`/工作根/`ingest` 任务临时目录与本地 `/mcp`/`mcp config`/agent `download`/`ca`；敏感扫描与清理 | Windows 实机主链路（安装、CA 信任、接入/取数）已由 2026-12-30 三设备验收覆盖；其余 Windows 清单项（两 `.exe`/helper exe 转发、托盘、全局 CLI PATH/指针 ACL、卸载、本地 MCP/`mcp config`/agent `download`/`ca`、旧 Node 同目录升级）；系统信任自动写入成功路径；NAT/复杂网络；CRL/OCSP |

### 4.1 必须存在的行为验收（完整验收范围内）

- 一条成功 HTTP 检索：结果满足定位和溯源字段要求。
- 一条成功取数：ticket 签发、核销、流式返回和 ticket 审计；连接器不回传下载结果。
- 至少一条越权请求被拒绝并留下审计。
- 账户管理验收：用户创建/停用、组、连接器凭据、PAT、初始密码与改密、密码策略、管理员保护。
- 服务端拒绝 L2 原文、hidden 资源、停用用户、撤销/过期授权、重复 ticket。
- L1 public 资源可被检索发现，登录用户可直接取数，并留下审计记录。
- 密级变更尝试被拒绝：整次接入失败，上一版快照和授权保持不变。
- 管理权不能继续转授；管理员不能给自己授权或审批自己作为受益人的申请。
- 连接器离线时取数失败；恢复后状态正确。
- 连接器包只含两个 Go 二进制（`feedstock-connector`/`feedstock-connector-agent`）、必要引导脚本、最小说明、配置示例与 `RELEASE-INFO`/`SHA256SUMS`，不含 Node/可读源码/实现文档/旧 helper；`feedstock-connector` 提供 `serve`、`health`、`setup`（引导/普通模式）与实例控制；安装后的实例控制入口/全局 CLI 提供 `status`/`info`/`start`/`stop`/`restart`/`logs`/`setup`/`mcp config`/`ca`/`use`/`uninstall`（不提供 `ingest`/`download` 或远程管理）；`status --json` 固定 8 字段且无秘密、`info --json` 固定 9 字段（含 `mcp_url`）、`online` 为 true/false/unknown；`start`/`stop`/`restart` 不删除数据；卸载默认保留 `data/` 并清理 `<install>/skills` 与旧 agent 工具残留（`<data>/skills` 由升级清理）；连接器写入具备原子性；`feedstock-connector-agent` 仅由 `--work-root` 选择实例（无直跑模式），`guide`/`validate` 不强制工作根、`ingest`/`download` 必填，`ingest` 自动预检。
- Web 下载走中心 ticket + 连接器取数，属于独立 Web 界面验收；Chrome 自动化、Edge 人工；不作为后端闭环的依赖。
- 本地 MCP 与下载：连接器内嵌 HTTP 回环 `/mcp` 五工具（检索/详情/申请 + 只读接入指南/工作根）实栈可用，无需 CA；HTTPS `/mcp` 为 404；`initialize` 强调 feedstock 数据接入且无自身凭据；`mcp config --client` 输出 HTTP URL/PAT/`mcpServers`，`--json` 输出 URL/PAT/CA/数据目录/新 agent 下载命令；`feedstock-connector-agent --work-root <数据目录> download` 经真实 ticket 直连连接器、校验 SHA-256 并原子落盘（目标存在/覆盖/目录/符号链接/失败清理）；`ingest` 自动预检并阻断错误请求；无/错 PAT、非 loopback、Host 不在白名单、`Origin`、越权、不可见资源、hash 不符、截断/过大响应与连接器离线被拒绝；`mcp config`/agent 下载/MCP 输出与日志 0 敏感命中（`mcp config` 按设计输出 PAT 除外）。
- 检索冻结门禁：演示集 `--min-recall 1.0 --max-negative-hits 2`、挑战集 `1.0/8`、留出集 `1.0/7` + `--bootstrap 1000`（semantic 与 hybrid）；Ecom 既有离线脚本校准 RRF 基线 R@5 0.668 / R@10 0.767 / R@100 0.916 / nDCG@10 0.5819 不回退（不经过中心新词法；新代码对 Ecom 的直接影响未做 live 重测）。
- 部署安装：从中心离线镜像包在临时目录/独立 Compose 项目/端口完成安装与健康检查；部署 CA 指纹与 `/api/v1/ca` 一致；启用签发时连接器 `setup` 自动申请证书并可 `serve`/`ingest`/取数；禁用签发返回 503 且不挂载 CA 私钥；重跑保留数据；组织 CA 切换可用；日志与配置 0 敏感命中。

### 4.2 范围口径

- 当前版本验收包含：连接器 Go 两二进制最小交付包（`feedstock-connector`、`feedstock-connector-agent`）、连接器内嵌本地 MCP（检索/详情/申请 + 只读接入指南/工作根）、宿主机 agent CLI `feedstock-connector-agent`（`guide`/`validate`/`ingest`/`download`，仅 `--work-root` 选择实例）、唯一 agent 接入指南与 `feedstock-connector-agent validate` 离线预检、`health` 探测、中心 Linux 安装器与部署 CA/连接器证书签发、连接器终端 `setup`、连接器 Linux 容器/独立包与 Windows 安装包（含全局 CLI、实例控制入口、卸载与旧 agent 工具/`skills` 残留清理：升级清理 `<data>/skills`，卸载清理 `<install>/skills`）、Web 主流程名称展示与 UUID 去除、确定性中文词法/BM25 检索质量改进。
- 当前版本不验收/不包含：数据检索 CLI、治理写操作（MCP 仅提供只读接入指南与工作根）、独立数据治理 SKILL 包、独立 MCP 进程/stdio/远端 MCP/远端文件系统/远端下载交付、共享 HTTP 多用户部署、systemd/Windows Service、L3/L4、项目 ZIP/HTTP Range/断点续传、取数回执、字段级脱敏、备份恢复、登录失败锁定、SSO/MFA、连接器 IP 白名单、CRL/OCSP、默认 LLM 重排/查询改写/新 embedding 模型；系统配置 API 尚未定义，不验收系统配置管理。
- 2026-12-30 三设备验收覆盖的是当时交付的 Windows 安装包（Node 内置运行时实现）的实机安装、CA 信任、接入与跨节点取数主链路；当前 Go 两二进制 Windows 包的实机安装、CA 信任、接入与跨节点取数及旧 Node 同目录升级、托盘、全局 CLI PATH/指针 ACL、卸载、本地 MCP/`mcp config`/`download`/`ca` 等需按清单复验，复验前不宣称 Go 版 Windows 主链路或全清单已实机通过；系统信任自动写入成功路径需 root/免密 sudo 环境补测。
- 真实业务语料验收（L5）延后；公开基准、合成演示集与回归用例不能冒充领域验收。

### 4.3 本次验收记录与证据入口

当前全量验收的环境、命令、结果、未完成项与复跑方式见 [docs/acceptance-record.md](../acceptance-record.md)；全量入口脚本为 `bash scripts/e2e.sh --with-gates`（说明见 [docs/deployment.md](../deployment.md) 第 8 节）；MCP、部署安装器、检索评测与打包为独立分项门禁（命令见第 6.2 节与 [docs/deployment.md](../deployment.md) 第 8.4 节）。

- **L4 实际范围**：完成本机 Linux/WSL2 的 Compose 部署与 TLS（测试 CA）、中心 Linux 离线镜像包/安装器（Web 嵌入、运行镜像无 Node、部署 CA、启用/禁用签发、组织 CA 切换）、连接器 Go 两二进制最小包的构建/包内容/Linux 容器与独立包安装/升级/卸载、全局 CLI、`setup`/`health`/`serve`/agent CLI 接入、ticket 取数、`ingest` 任务临时目录与工作根、本地 `/mcp`、`mcp config`、agent `download`/`ca` 的自动化验证；2026-12-30 三设备验收覆盖当时 Windows 安装包（Node 内置运行时实现）的安装、CA 信任、接入与跨节点取数主链路；当前 Go 两二进制 Windows 包的实机安装/CA 信任/接入/取数与其余 Windows 清单项（两 `.exe`/helper exe 转发、全局 CLI PATH、指针 ACL、托盘、卸载、本地 MCP/`mcp config`/`download`/`ca`）、旧 Node 安装同目录升级实机、系统信任自动写入成功路径、NAT/复杂网络、浏览器/Edge 人工路径与 systemd/Windows Service 服务化未完成。
- **L5 实际范围**：完成演示/挑战/留出集冻结门禁与公开集 EcomRetrieval 回归（[docs/semantic-recall.md](../semantic-recall.md)）；真实业务语料领域验收未完成，不能宣称领域检索验收通过。

## 5. 待验证与待评审

| 问题 | 影响 | 处理 |
| --- | --- | --- |
| 连接器包的发布细节 | 影响 Linux/Windows 交付、安装升级、签名与服务化 | 已改用 Go 两二进制最小包（`RELEASE-INFO`/`SHA256SUMS`/两二进制/禁 Node 与源码）；Linux 包/安装器/包内容有自动化覆盖，Windows 实机按 [windows-connector-acceptance.md](../windows-connector-acceptance.md) 人工验收；签名与服务化后续评估 |
| 中文关键词路线 | 影响关键词检索质量与后续成本 | 已采用确定性归一化 + 多 token 覆盖 + 摘要关键词 CJK 二元 n-gram + BM25（[ADR-0012](../adr/0012-hybrid-retrieval-quality.md)）；真实语料到位后再评估分词、下推或查询改写 |
| Embedding 模型 | 影响语义检索质量和重建 | 当前选定 `BAAI/bge-small-zh-v1.5`；换模型需按 ADR-0009 重置数据卷并重新接入 |
| 真实业务语料（L5） | 影响领域验收时点与默认参数 | 人工验收时使用方按接入标准提供；到位后按 [semantic-recall.md](../semantic-recall.md) 重新划分 dev/holdout 并标定 |
| 部署信任与运维 | 影响生产落地与多机访问 | 自签部署 CA/自动签发与组织 CA 切换已验证；跨设备真实多机主链路与 TLS 数据链路已由 2026-12-30 三设备验收验证（当时为 Node 内置运行时包，Go 两二进制 Windows 包待实机复验）；系统信任自动写入成功路径、CRL/OCSP、反向代理/TLS 终止、NAT/复杂网络与 CA 轮换待补测或另行设计 |
| 契约默认值 | 影响字段和协议实现 | 在 `spec` 评审中确认；MCP 协议版本与证书签发/SAN 策略已固定 |


## 6. 验收门禁与完成定义

### 6.1 单个系统工作流

- 契约变更已合入 `spec`（如涉及），生成物无漂移。
- 本系统与改动相关的单元、组件和集成测试通过；受影响的负向/边界用例通过；未改动的行为不重复验证。
- 服务端拒绝结果有审计证据；错误和日志不含敏感信息。
- 行为变化有 `docs/` 说明；新增运行时依赖有用途与替代方案说明。
- 账户管理相关变更必须补充对应验收。

### 6.2 集成节点与全量验收

以下为集成节点或全量验收时的完整门禁，不要求每次常规迭代都全量执行：

- 契约测试全绿（`bash scripts/contract-check.sh`，含生成物无漂移与跨语言向量）。
- 文档检查全绿：README/AGENTS 入口预算与相对链接（`bash scripts/check-docs.sh`）。
- 至少一条成功 HTTP 检索、一条成功取数；至少一条越权请求被拒绝并留下审计。
- 中心、连接器和 HTTP/MCP 调用方在干净环境按主链路跑通后端闭环；账户管理测试通过。Web 界面验收独立执行，不阻塞后端闭环。
- 本地 MCP、agent 指南与下载门禁：连接器/agent Go 测试（`bash scripts/run.sh go test ./src/internal/connector/... ./src/internal/agentcli/... ./src/internal/agentguide/... ./src/cmd/feedstock-connector/... ./src/cmd/feedstock-connector-agent/... -count=1`，含 `mcp` 五工具/工作根、`instance`、`agentcli` 的 `--work-root`/预检/容器映射/下载用例）通过；`tests/connector/test-*.sh` 覆盖安装器/包内容/MCP 工作根与 agent CLI；部署实栈门禁（独立临时部署）覆盖 `/mcp` 五工具、`mcp config`、agent `download` 与敏感扫描 0 命中。
- 部署安装分项门禁：`bash scripts/e2e-installers.sh`（中心安装器 + 连接器 Linux 独立包端到端，独立项目/端口/数据卷，覆盖安装/升级/卸载/全局 CLI、本地 MCP 五工具/agent 下载/`ca` 与敏感扫描 0 命中）；`bash scripts/e2e-offline-packages.sh`（连接器 Linux 容器离线包安装/升级/卸载、工作根 env、`ingest` 任务临时目录与本地 MCP）；`bash tests/connector/test-*.sh`（安装器、包内容、Windows 静态、中心信任）；Windows 包结构/`RELEASE-INFO`/`SHA256SUMS`/PE/脚本与编码检查；Windows 实机按人工清单另验。
- 检索质量分项门禁：演示集 `1.0/2`、挑战集 `1.0/8`、留出集 `1.0/7` + `--bootstrap 1000`（semantic 与 hybrid）通过；Ecom 既有离线脚本校准 RRF 基线不回退；L5 完成前明确标注领域验收未完成。
- Web 分项门禁：`cd web && npm run check`（typecheck + 单测 + build）与 `bash tests/web/run.sh`（真实栈 Playwright；含名称展示、UUID 去除、详情、选择器与高级筛选覆盖）；结果见 [docs/acceptance-record.md](../acceptance-record.md)。
- 打包与资源分项：`bash scripts/package-connector.sh` 构建并验证 Linux/Windows 连接器最小包（两二进制、`RELEASE-INFO`/`SHA256SUMS`、无 Node/源码/实现文档/旧 helper/`skills/`，独立包 8 文件 / Windows 19 文件）；`bash scripts/package-connector-container.sh` 构建容器离线包（两二进制 + `connector.sh` + Compose + `images/`，11 文件，运行镜像无 Node、非 root、entrypoint 为 Go 二进制）；不再打包独立 SKILL 包。
- 各系统待验证事项已有结论或明确不阻塞。

全量验收可用 `bash scripts/e2e.sh --with-gates` 一次执行行为与代码/文档门禁；本地 MCP/下载、部署安装器、检索评测与打包为独立分项门禁（不并入默认重置流程，避免与开发栈/人工验收环境冲突）。本次实际结果、证据与未完成项记录在 [docs/acceptance-record.md](../acceptance-record.md)。

### 6.3 人工验收

- 使用方按接入标准组织自己的数据，验证能定位数据源/文件、按权限和配额取到正确数据。
- Chrome 自动化和 Edge 人工验收；Windows 连接器按 [windows-connector-acceptance.md](../windows-connector-acceptance.md) 实机验收，未完成前不写“Windows 已验证”；系统信任成功路径在可 root/免密 sudo 主机补测。
- 初始 admin 密码通过安全渠道交付且首次登录改密。
- 真实检索评测结果记录版本；未跑真实业务语料（L5）时明确标注领域验收未完成。

验收记录只保留结论、版本、环境、夹具标识、本次运行范围（关联改动或全量）和脱敏证据，不保留真实原文和凭据。

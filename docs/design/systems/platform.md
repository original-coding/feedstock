# 平台：部署、本地验证与验收环境

[返回技术设计](../README.md)

## 1. 职责

平台工作流负责让系统可以重复部署、重复验证：

- 本地与验收环境的 Docker Compose。
- 中心、embedding 和数据库镜像的构建与启动；连接器安装器（Linux 容器/独立包与 Windows 安装包）、全局 CLI 与实例控制入口。
- 数据库迁移、健康检查、日志和密钥注入。
- 本地验证脚本和 E2E 脚手架。
- 部署说明和真实环境验收清单。

平台不实现中心业务逻辑。MVP 不把 CI 作为合并门槛，也不提供备份/恢复；这些决定见 [ADR-0007](../../adr/0007-mvp-deployment-and-verification-scope.md)。

## 2. 已确认实现

- 只考虑 Docker Compose 部署：中心、embedding 服务和 PostgreSQL 由 Compose 编排；连接器在数据源机器上以 Go 两二进制（`feedstock-connector`、`feedstock-connector-agent`，[ADR-0016](../../adr/0016-agent-cli-and-mcp-ingest-guide.md)，取代 [ADR-0015](../../adr/0015-connector-binary-delivery.md) 的三二进制部分）的 Linux 容器/独立包或 Windows 安装包交付；包只含两二进制、必要引导脚本、最小说明、配置示例与 `RELEASE-INFO`/`SHA256SUMS`，不携带 Node 运行时、可读 JS 源码、实现文档或旧 helper。三种形态统一提供实例控制入口与全局 CLI `feedstock-connector`，安装/升级保留 `data/`，卸载默认保留数据；升级清理旧 agent 工具与旧 `skills` 残留（含 `<data>/skills`），卸载清理 `<install>/skills` 与旧 agent 工具残留，不保留旧命令入口。不引入 Kubernetes、高可用或裸机编排。
- 中心 Linux 部署只通过离线镜像安装/更新包（`scripts/package-center-offline.sh`）交付，安装器 `install-center.sh` 随包交付并只接受离线镜像包：加载包内 center/embedding/数据库镜像（不构建、不访问构建网络），生成独立目录/Compose 项目/网络/数据卷、部署 CA 或组织 CA、证书、`0600` 环境文件与初始密码文件，并支持重跑保留数据卷；Web 产物在镜像构建期嵌入中心二进制，运行镜像为 `debian:bookworm-slim`（无 Node、无外置 `web/dist`）；源码构建仅用于开发/CI；不默认使用仓库固定测试 CA、不灌演示数据、不调用 E2E 重置。
- 证书信任支持自签部署 CA（快速部署默认，启用签发时中心自动为连接器签发短期 TLS 证书）与组织 CA（可选人工/外部签发）；中心通过 `GET /api/v1/ca` 提供公开 CA 证书，连接器 `setup` 必须核对 CA 指纹后才信任；不提供 CRL/OCSP。
- 连接器提供终端 `setup`（交互/非交互，可在终端完成数据源账户登录、PAT/连接器创建或复用、CA 信任与证书申请；安装器以引导模式 `FEEDSTOCK_CONNECTOR_BOOTSTRAP=1` 调用）、健康探测 `health --config`、服务入口 `serve`，以及安装后的全局 CLI `feedstock-connector` 与实例控制入口（`status`/`info`/`start`/`stop`/`restart`/`logs`/`setup`/`mcp config`/`ca`/`use`/`uninstall`，不含 `ingest`/`download`）；同进程内嵌本地 MCP（独立 HTTP 回环端口 `POST /mcp`，仅 loopback、Host 白名单、连接器 PAT、无需 CA，5 工具：3 中心 + 只读接入指南/工作根）；数据接入与下载由宿主机 agent CLI `feedstock-connector-agent`（`guide`/`validate`/`ingest`/`download`，仅 `--work-root` 选择实例，无直跑模式）完成；安装器支持 `--cli-dir`/`--force-cli`（Windows `-CliDir`/`-ForceCli`）、`--reconfigure`、卸载保留数据；不实现 systemd/Windows Service 注册。
- 验收由本地脚本驱动，命令必须能在一台 Linux 机器上重复执行；Linux 为中心与连接器的自动化验证平台，Windows 连接器实机按人工清单验收，macOS 不在交付范围；不把 GitHub-hosted runner 或 CI 设为门槛。
- 中心通过 HTTPS 入口访问；连接器证书与中心证书由同一部署 CA 或组织 CA 签发，调用方本机信任该 CA。TLS 终止、反向代理等具体实现由平台工作流按本地环境确定，不改变协议语义。
- 数据库迁移作为部署步骤执行；验收环境中的 PostgreSQL 可单独重启和检查。
- 日志使用请求 ID，日志和错误信息中不出现原文、凭据、初始 admin 密码或未脱敏个人信息。初始 admin 密码只能通过安全渠道交付一次，首次登录必须改密。
- 不做备份与恢复，也不做自动数据清理；部署说明需要说明数据丢失风险。
- 验收环境中的测试数据必须可重复；真实业务语料由使用方在人工验收时按接入标准组织，不进入仓库。

## 3. 功能验收方式

### 3.1 部署与真实环境

| 验收项 | 方式/证据 |
| --- | --- |
| 干净部署 | 从干净 checkout 按文档启动 Compose；或从中心离线镜像包运行安装器（独立目录/项目/端口，加载包内镜像、不构建）；中心、embedding 和数据库健康；迁移完成；admin 首次登录改密；运行镜像无 Node/外置 `web/dist`，Web 由嵌入资源提供 |
| TLS 与部署 CA | 通过 HTTPS 访问中心；中心证书 SAN 与访问主机一致；CA 指纹与 `/api/v1/ca` 响应头/响应体一致；数据库、内部服务端口不对外暴露 |
| 连接器证书签发 | 启用签发时连接器 `setup` 自动申请证书并可 `serve`/`ingest`/取数；禁用签发返回 503 且不挂载 CA 私钥；组织 CA 切换可用；SAN 越界/中心身份/保留名被拒绝并写审计 |
| 连接器安装 | 在数据源机器运行对应安装器（Linux 容器/独立包或 Windows 安装包），首次执行 `setup` 后由全局 CLI `feedstock-connector status/start/mcp config/ca` 与宿主机 agent CLI `feedstock-connector-agent --work-root <数据目录> guide/validate/ingest/download` 驱动；中心 15 秒内显示 online；`ingest` 与 ticket 取数、本地 HTTP `/mcp` 五工具（含只读指南/工作根与容器工作根 env）、`mcp config` 与 `download` 可用；包只含两二进制与最小资产（无 Node/源码/实现文档/旧 helper），`RELEASE-INFO`/`SHA256SUMS` 可校验；升级保留 `data/`；卸载默认保留数据；停止后无残留进程；2026-12-30 三设备验收覆盖 Node 内置运行时包的 Windows 实机主链路，Go 两二进制 Windows 包待实机复验，其余项按人工清单逐项确认 |
| 跨设备取数 | 从另一台设备/测试调用方通过 HTTPS 和 ticket 取数；连接器离线时失败；2026-12-30 三设备验收已覆盖真实多机主链路与 TLS 数据链路（当时为 Node 内置运行时包；Go 两二进制 Windows 包待实机复验），NAT/复杂网络验收待完成。同主机本地 MCP 仅接受 loopback，非本机访问被拒绝 |
| 平台验证 | Linux 上本地脚本完整跑通（含 `tests/deploy` 中心离线镜像包/安装器验证、`tests/connector` 安装器/包内容/Windows 静态/系统信任测试、连接器 Go 测试 `src/internal/connector/...`/`src/internal/agentcli/...`/`src/internal/agentguide/...` 与部署 MCP/下载实栈门禁）；2026-12-30 三设备验收覆盖 Node 内置运行时包的 Windows 实机主链路，Go 两二进制 Windows 包待实机复验，其余清单项按人工验收清单逐项确认；macOS 不在交付范围 |
| 日志与密钥 | 搜索安装器/setup/serve/ingest/download/mcp config/本地 MCP 输出与日志，确认没有原文、PAT（`mcp config` 按设计输出 PAT 除外）、连接器凭据、ticket、初始 admin 密码、私钥或未脱敏个人信息 |
| 账户与权限 | 账户管理、组、连接器凭据、PAT、密码策略、停用即时失效在集成/E2E 中覆盖；`setup` 只能用数据源账户创建/复用连接器 |
| 不做的项 | 不验收备份恢复、Kubernetes/高可用和 CI 强制门禁；不验收 CRL/OCSP 与 systemd/Windows Service |

### 3.2 本地验证流程

日常迭代按改动范围运行相关项；以下完整流程作为集成节点或全量验收的覆盖范围，不要求每次全量执行。

本地脚本至少覆盖：

1. 格式化、lint 和类型检查。
2. 单元测试；保持聚焦，不以复杂或全覆盖为目标。
3. 契约测试和跨语言快照 hash 向量。
4. 中心 + PostgreSQL 集成测试；连接器本地存储与故障注入。
5. 端到端主链路：创建连接器/PAT、接入、检索、授权、ticket 取数、审计。
6. 账户管理、越权拒绝和敏感日志检查。

如果后续接入 CI，CI 必须复用这些本地命令；是否接入以及使用什么 runner 不在本轮范围。

### 3.3 端到端主链路

后端闭环通过中心 API、连接器、PostgreSQL 和测试调用方完成，不依赖 Web 界面。E2E 至少覆盖 `docs/current.md` 第 12 节：

1. 创建连接器和用户 PAT。
2. 连接器提交完整项目快照；中心校验并建立项目。
3. 用户按条件、关键词或语义检索；真实检索质量按分层评测记录。
4. L2 文件申请/批准授权；L1 直接可获取。
5. 申请取数，中心签发 ticket，连接器核销并流式返回。
6. 审计可以查询 ticket 签发和核销；越权请求被拒绝并留下审计。
7. 至少一个负向分支：停用用户/撤销授权/hidden/ticket 过期或重放后取数失败；一个连接器离线场景。

## 4. 待验证与待评审

- 连接器包的签名与服务化细节；连接器两二进制包、安装/升级/卸载与全局 CLI 已在 Linux 自动化验证，Windows 连接器实机验收（安装、全局 CLI PATH、指针 ACL、托盘、卸载、本地 `/mcp`、`mcp config`、`feedstock-connector-agent` 的 `download`、`ca` 等）与目标 Windows 版本待完成；macOS 不提供包。
- 系统信任自动写入成功路径（需 root/免密 sudo）、CRL/OCSP、部署 CA 轮换与 NAT/复杂网络下的证书 SAN/取数地址规划。
- 反向代理/TLS 终止的具体实现。
- 初始 admin 密码的安全交付方式。
- 后续是否接入 CI；当前只要求本地脚本可重复执行。

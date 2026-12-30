# 二进制交付与工程收敛

> 状态：实施中（分支 `engineering/binary-delivery`）
> 日期：2026-12-30
> 基线：`main` @ `7afe3cb`，独立 Node 对比环境见 `tmp/baseline/feedstock-baseline`（主工作区）
> 分支 worktree：`.worktrees/engineering-binary-delivery`

## 1. 目标

以功能为单位重新实现连接器的运行、配置、运维和 agent 工具，移除 Node 运行时和可读源码交付；同时收敛中心容器交付、交互和测试门禁。

- 连接器交付只包含三个 Go 二进制、必要引导脚本、最小使用说明和配置示例。
- 包内不包含 Node、JS 源码、测试、实现文档或构建脚本。
- 中心只通过 Linux 容器离线镜像交付；不包含源码包安装路径。
- 按用户可完成的功能场景验收，不做 Node 实现的 1:1 复刻。
- 保持外部 API、MCP、配置字段和 CLI 命令名兼容；只允许向后兼容的 API 增补。
- 本地存储布局、快照 hash 和恢复语义不变。
- 用户主要流程不要求理解或输入 UUID。
- 测试以外部行为和契约为准；高风险点保留 Go 单测。
- Windows 要求交叉编译、打包和自动冒烟；实机清单在发布前人工验收。

## 2. 已确认取舍

1. 连接器运行时：Go 重写，不使用 Node SEA/Bun/Deno 单文件作为终态。
2. 交付二进制：`feedstock-connector`、`feedstock-connector-download`、`feedstock-connector-ingest` 三个独立二进制，共用 Go module。
3. `feedstock-connector` 统一命令面：`serve`、`setup`、`status`、`start`、`stop`、`restart`、`logs`、`info`、`use`、`uninstall`、`mcp config`、`ca`，并保留 `download`/`ingest` 委托给两个 agent 工具。
4. 控制面、全局 CLI、实例选择收敛进 Go；Shell/PowerShell 只保留安装引导、Docker 调用和 Windows 托盘等必要部分。
5. 新分支不保留 Node 连接器源码；旧实现只从主工作区或 git 历史查阅。
6. 对比基线固定为 `main` @ `7afe3cb`，独立部署，不使用人工验收环境。
7. 中心 Web 产物嵌入 Go 二进制；运行镜像移除 Node；删除 `scripts/package-center.sh`。
8. 中心正式安装只保留离线镜像；`install-center.sh` 不再处理源码包。
9. 交互调整覆盖全部页面和 setup：主要流程去除 UUID；高级 ID 筛选收进高级选项；服务端补充主体/资源显示信息。
10. 发布物增加 `SHA256SUMS`；不做代码签名、不做自动更新。

## 3. 非目标

- 不做 Web 视觉改版、导航重排。
- 不新增检索、MCP 或连接器业务能力。
- 不改变 HTTP/MCP 协议、配置字段、本地存储布局和快照 hash。
- 不做自动更新、Windows Authenticode 代码签名。
- 不重新设计 center 数据库结构或检索算法。

## 4. 功能场景验收口径

验收按用户可完成的场景，而不是逐条比对旧 Node 行为：

- 安装与升级：Linux 容器包、Linux 独立包、Windows 包；setup、首次启动、升级、卸载。
- 连接器配置：新建连接器、已有 PAT/登录、CA 信任、TLS 证书、监听与本地 MCP 端口、高级字段默认推导。
- 数据接入：本机回环接入、快照校验、原子落盘、历史与 pending 恢复、重复/冲突/失败路径。
- 检索与本地 MCP：检索、项目详情、访问申请；仅 loopback、Host 白名单、PAT 认证。
- 取数：ticket 核销、连接器完整性校验、浏览器直连下载、agent 下载与校验。
- 运维：status/info/start/stop/restart/logs/use/uninstall/mcp config/ca。
- 中心：离线镜像安装/升级、部署 CA 与连接器证书签发、健康检查。
- 交互：授权、审批、撤销、授权筛选和资源/用户显示不依赖 UUID；审计高级筛选可折叠。
- 失败语义：网络中断、中心拒绝、hash 不一致、磁盘错误、并发接入、进程重启。

## 5. 实施里程碑

- **M0**：基线部署、功能/场景矩阵、worktree 与门禁骨架；删除分支内 Node 连接器实现。
- **M1**：Go 连接器核心功能（服务、本地 MCP、存储、接入、取数、心跳、恢复）。
- **M2**：Go setup/CA/实例控制/全局 CLI；三二进制打包；移除 Node 打包路径；Linux/Windows/容器安装。
- **M3**：中心嵌入 Web、最小运行镜像、离线镜像唯一安装路径。
- **M4**：授权名称解析与 UUID 去除、setup 精简、API 向后兼容增补、契约/SDK/文档同步。
- **M5**：CI、测试整理、发布校验、全量场景验收与文档收尾。

## 6. 事实与约束

- 当前 Node 运行时占连接器 Linux 包约 120 MB / 132 MB；压缩包约 49 MB。
- 当前中心 Go 二进制约 12 MB，Web 产物约 396 KB；运行镜像仍为 `node:20-slim`。
- 当前中心正式安装支持源码包和离线镜像包两条路径；离线镜像包已不含源码。
- 当前 Web 的授权列表/待办仍有 UUID 回退；授权资源筛选和审计筛选直接输入 UUID。
- 当前连接器控制入口、全局 CLI、安装器合计约 2.4 万行 Shell/PowerShell，需在功能重做中收敛。

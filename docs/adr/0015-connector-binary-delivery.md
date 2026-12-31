# 连接器改用 Go 二进制交付

> 状态：已接受 · 2026-12-30
> 部分取代：[ADR-0016](0016-agent-cli-and-mcp-ingest-guide.md) 取代本文“初始交付三个 Go 二进制”的决策（当前为两二进制：`feedstock-connector` 与 `feedstock-connector-agent`）；连接器全部 Go 实现、无 Node 运行时/可读源码、共用版本来源与发布规则等其余决策继续有效。
> 取代：[ADR-0001](0001-runtime-and-connector-delivery.md) 中连接器运行时与交付方式的部分；中心仍按 [ADR-0001](0001-runtime-and-connector-delivery.md) 使用 Go/Linux 与容器离线镜像交付。
> 相关：[docs/connector.md](../connector.md) · [docs/connector-setup.md](../connector-setup.md) · [docs/connector-container.md](../connector-container.md) · [docs/mcp.md](../mcp.md) · [spec/versioning.md](../../spec/versioning.md)

**背景**

连接器以自包含安装包交付时，内置 Node LTS 运行时和可读 JavaScript 产物。Linux 连接器包约 132 MB，其中 Node 运行时约 120 MB；Windows 包约 96 MB，其中 `node.exe` 约 84 MB。包内同时包含 `dist/*.js`、`setup.js` 和实现文档，源码以可读形式随交付物分发。

当前交付边界已收敛：连接器只需要三个本地命令入口（连接器服务/运维、下载、接入），不需要将 Node 作为独立运行时交付；中心与两个 agent 工具已经使用 Go；构建与打包具备跨平台 Go 工具链。连接器本地存储布局、快照 hash 和 HTTP/MCP 协议保持不变，内部实现不需要按旧 Node 模块逐项复刻。

**决策**

1. 连接器运行时、setup、CA/TLS 交互、实例控制、全局 CLI、本地 MCP 和 agent 工具全部使用 Go 实现。
2. 初始交付三个 Go 二进制：`feedstock-connector`、`feedstock-connector-download`、`feedstock-connector-ingest`；三个二进制共用同一个 Go module 和内部包。它们分别在所有支持的平台（Linux x64、Windows x64）上以 `CGO_ENABLED=0` 交叉编译。
3. 连接器交付包只包含三个二进制、必要的安装/启动引导脚本、最小使用说明和配置示例；不包含 Node 运行时、JavaScript/TypeScript 源码、测试、构建脚本、实现文档或 `node_modules`。
4. 连接器应用版本唯一来源为 `src/cmd/feedstock-connector/VERSION`；发布版本仍为 `<应用版本>-<短提交>`，两个 agent 工具与连接器运行时共用该发布版本。
5. Linux 和 Windows 安装形态、实例目录布局、`install.env` 既有字段语义、数据保留/清理、全局 CLI 命令名与已文档化参数保持。Windows 保留薄 `.cmd`/`.ps1` 转发入口；Linux 直接安装 Go 二进制。
6. 连接器原型/旧 Node 实现不保留双运行、双打包或发布回退路径。旧实现只存在于版本历史和验证基线中。
7. 交付物提供 `SHA256SUMS`；不引入代码签名、自动更新或第二套更新器。
8. 功能按用户场景验收；旧 Node 测试只作为参考，不作为逐条行为契约。

**后果**

- 连接器交付不再需要下载、校验或携带 Node 运行时；包体积和可读源码暴露显著下降。
- 连接器、中心与 agent 工具使用同一语言，本地快照规范化、配置和中心 HTTP 客户端可以复用 Go 实现；仍需保留跨语言固定向量与契约测试，直到旧 Node 实现完成移除。
- 连接器测试、安装器、打包脚本和文档需要从 Node/npm 构建路径迁移到 Go 构建路径；旧 Node 测试不逐文件移植。
- Windows 安装器、托盘与薄 CLI 包装继续使用 PowerShell；Linux 安装/控制脚本逐步收敛为最小引导，复杂控制逻辑进入 Go 二进制。
- 中心交付继续使用 Linux 容器与离线镜像；连接器的二进制化不改变中心 API 与权限/审批/审计规则。
- 编译产物仍可被逆向分析；本决策消除的是明文源码分发和运行时依赖，不把二进制当作密码学秘密保护。

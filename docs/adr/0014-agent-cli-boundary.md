# Agent CLI 边界：自包含下载/接入工具与统一入口委托

> 状态：已接受 · 2026-12-24
> 部分取代：[ADR-0016](0016-agent-cli-and-mcp-ingest-guide.md) 取代本文“两个 agent 工具、统一入口委托 `ingest`/`download`、直跑模式、独立 SKILL”的决策（当前为单一 `feedstock-connector-agent`、仅 `--work-root` 选择实例、无独立 SKILL）；业务命令与运维命令分层、不预检连接器状态、不新增 MCP 下载工具等其余决策继续有效。
> 相关：[ADR-0013](0013-connector-hosted-local-mcp.md) · [docs/connector.md](../connector.md) · [docs/mcp.md](../mcp.md) · [spec/mcp/README.md](../../spec/mcp/README.md) · [spec/errors.md](../../spec/errors.md)

**背景**

现有全局 CLI `feedstock-connector` 同时服务运维与 agent：`download`/`ingest` 会经实例控制入口调用连接器运行时，容器形态还会调用 Docker 并在 `<data>/.download-tmp`、`.ingest-tmp` 下写入，启动/状态检查会写 `.run/`、日志或 Docker 配置。agent 会话通常以工作区为写入边界，这些隐式写入触发沙箱审批或失败；SKILL 还会先执行 `status`/`start` 并轮询在线。业务操作与运维生命周期因此耦合。

**决策**

1. **业务命令与运维命令分层**：agent 只调用本地 MCP 三工具与两个自包含 agent 工具；`setup`/`start`/`stop`/`restart`/`status`/`info`/`logs`/`use`/`uninstall` 及实例控制入口命令保持运维面。agent 命令不预检状态、不自动启动、不轮询在线。
2. **两个自包含 agent 工具**：`feedstock-connector-download` 与 `feedstock-connector-ingest` 是独立 Go 单文件可执行程序，安装到全局 CLI 同目录并加入 PATH；不依赖宿主 Node、Docker 或 shell，只读取本地部署配置/PAT/CA。实例解析与统一入口一致：`--home` > `FEEDSTOCK_CONNECTOR_HOME` > 当前实例指针 > 默认安装目录。
3. **统一入口委托**：`feedstock-connector` 仍是统一入口与运维面，保留全部现有运维命令；其 `download`/`ingest` 用同目录绝对路径委托 agent 工具，并显式传 `--home` 实例；不再要求工具读请求文件以外的配置，也不提供 `--pat`/`--pat-file`/环境变量凭据覆盖（统一入口 `ingest` 的凭据覆盖参数随之移除）。
4. **写入边界**：`download` 只写显式 `--out`；不写安装目录、`data/`、配置或日志，不调用 Docker。`ingest` 在独立包/Windows 原样把 `local_disk_path` 交给本机连接器 API；容器形态允许把源文件复制到 `<data>/.ingest-tmp/<任务>/`、把请求路径改写为 `/data/.ingest-tmp/<任务>/<文件>` 后调用常驻连接器本地 API，成功/失败清理任务目录。该容器写入是唯一例外，属于接入流程正常写入，需要调用方授予 `<data>/.ingest-tmp` 写权限，不新增本地上传端点。显式工作区外 `--out` 由调用方按目标路径权限处理。
5. **连接器不改变功能边界**：MCP 工具集、本地 API、存储与取数流程不变；不新增 MCP 下载工具、不改变 ticket 审计；仅同步 MCP 的 `initialize.instructions`、工具描述与 `mcp config` 的下载命令文本。实例控制入口的现有 `download`/`ingest` 直接命令保留供运维使用。
6. **提示词与文档**：MCP 提示词、`mcp config --json` 的 `download_command`、`spec/mcp/` 与数据治理 SKILL 只引用两个 agent 工具，不出现运维命令；SKILL 保留业务治理规则、账户归属与接入前检查，工具/实例不可用时停止并交由运维处理。
7. **安装与打包**：Linux 容器/独立包与 Windows 包都构建并安装两个 agent 工具；安装器检查其归属（以 `--version` 输出确认），卸载时在安全条件下移除；全局 CLI 与实例控制入口继续由安装器维护。

**后果**

- agent 在获得 `<data>/.ingest-tmp` 写权限后可完成下载/接入，不因连接器运维状态产生隐式写入；运维生命周期仍由统一入口管理。
- 两个 agent 工具成为唯一 agent 业务客户端；连接器运行时内部 CLI 仅保留给实例控制入口/运维直接调用。统一入口不再把 `ingest` 的 PAT 覆盖参数传给 agent 工具。
- 容器接入仍有 `<data>/.ingest-tmp` 写入，但它是被授权的显式例外；下载不再产生 `data/` 写入或 Docker 调用。
- 连接器包包含两个 Go 二进制；安装器/打包/验收新增对应构建、安装、卸载与静态检查；Windows 原生执行仍按人工验收清单验证。

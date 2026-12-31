# 连接器：实现约束与验收

[返回技术设计](../README.md)

## 1. 职责

连接器是安装在数据源一侧的数据平面组件，负责：

- 在本机接收项目接入请求，读取本地文件，计算和校验内容 hash。
- 生成规范化快照和快照 hash，把元数据提交中心。
- 在本地保存原文和不可变快照清单；原文不离开数据源域。
- 每 15 秒向中心上报状态。
- 按一次性 ticket 核销结果流式返回单个完整文件。
- 在本地执行项目级串行化和原子快照切换。
- 提供终端 `setup`（身份/PAT/连接器/CA/TLS/端口配置）与健康探测。
- 同进程内嵌本地 MCP 表面（独立明文 HTTP 回环端口 `127.0.0.1:<mcp_listen_port>` 上的 `POST /mcp`，仅 loopback、Host 白名单、连接器 PAT、无需 CA；5 个工具：检索/项目详情/访问申请 3 个中心工具 + 只读接入指南/工作根 2 个本地工具），并由宿主机 agent CLI `feedstock-connector-agent` 提供 `guide`/`validate`/`ingest`/`download`（唯一由 `--work-root` 选择实例）；唯一 agent 接入指南由 CLI 与 MCP 共用。
- 提供安装后的实例控制入口与全局 CLI `feedstock-connector`：实例选择、`status`/`info`、`start`/`stop`/`restart`、`logs`、`setup`、`mcp config`、`ca download`/`ca trust`、`use`、`uninstall`（不提供 `ingest`/`download` 子命令）；安装/升级由各形态安装器负责并保留 `data/`。

连接器不决定全局授权；ticket 是否有效、用户是否仍有权、文件是否仍是所请求版本，由中心在核销时裁决。连接器凭据不能用来搜索、授权或绕过 ticket 读取原文。

## 2. 已确认实现

- 连接器用 Go 实现，交付两个二进制：`feedstock-connector`（服务、`setup`、`health`、全局 CLI、实例控制）与 `feedstock-connector-agent`（宿主机 agent CLI：`guide`/`validate`/`ingest`/`download`）；两者在 Linux x64 与 Windows x64 上以 `CGO_ENABLED=0` 交叉编译（[ADR-0016](../../adr/0016-agent-cli-and-mcp-ingest-guide.md)，取代 [ADR-0015](../../adr/0015-connector-binary-delivery.md) 的三二进制部分）。三种安装形态（Linux 容器离线包、Linux 独立包、Windows 安装包）只交付两个二进制、必要安装/启动引导脚本、最小 `README.md`、`config.example.json`、`RELEASE-INFO` 与 `SHA256SUMS`（容器包另含 Compose 与离线镜像，Windows 另含 `.cmd`/`.ps1` 转发入口与托盘脚本）；不携带 Node 运行时、可读 JS/TS 源码、`dist/`、测试、实现文档或构建脚本。三种形态统一提供实例控制入口与全局 CLI `feedstock-connector`，安装/升级保留 `data/`，卸载默认保留数据；连接器包不含 `skills/`，不独立分发数据治理 SKILL 包；升级清理旧 `feedstock-connector-download`/`feedstock-connector-ingest` 与旧 `skills` 残留（含 `<data>/skills`），卸载清理 `<install>/skills` 与旧 agent 工具残留（数据目录默认保留），但不保留旧命令入口；连接器读取本地磁盘文件，不直接下载远端系统数据；macOS 不提供包。
- 一个对外 HTTPS 监听端口承载接入、浏览器下载与跨设备取数；本地 MCP 使用独立明文 HTTP 回环端口，仅绑定 `127.0.0.1`、只提供 `POST /mcp`，无需 TLS/CA；HTTPS 端口不提供 `/mcp`。接入与 `/mcp` 只接受本机回环来源（MCP 另需 Host 白名单与连接器 PAT），跨设备取数必须持有效 ticket。证书由部署 CA 或组织 CA 签发（启用签发时由中心自动签发连接器短期证书），非 MCP 调用方（浏览器、CLI）本机信任该 CA。
- 终端 `setup` 与全局 CLI/实例控制、`ca download`/`ca trust`、`mcp config`、`status`/`info`、`start`/`stop`/`restart`/`logs`/`use`/`uninstall` 全部由 Go 实现；安装器只负责选项解析、目录/端口/冲突预检、文件 staging、调用 Go 二进制与宿主 OS 必需动作（Docker Compose、PATH/快捷方式/注册项/托盘等）。安装器在引导模式（`FEEDSTOCK_CONNECTOR_BOOTSTRAP=1`）下调用 `setup` 传入布局参数；容器形态通过一次性容器执行 `setup`；健康探测为 `feedstock-connector health --config <path>`（Compose healthcheck 与 `start` 等待复用）。
- `setup` 以连接器所属数据源账户登录创建/复用 PAT 与连接器，核对部署 CA 指纹后保存配置与证书，并可把 CA 安装到系统信任（尽力而为，失败明确提示）；`setup` 不启动服务、不转移所有权、不保存用户密码。
- 接入请求同时携带用户 PAT 和连接器凭据；连接器把两者提交中心分别验证，不能用连接器凭据代替用户身份。接入接口直接检查 TCP 对端地址，不信任代理头。
- 本地原文使用内容寻址 blob 加不可变快照清单：文件按内容 hash 存放，清单记录路径到 hash/摘要/密级的映射；切换快照只改变当前清单指针。写入先写临时文件、校验 hash 后原子重命名；不自动清理历史内容。
- 同一项目并发接入立即返回可重试冲突，不建立无界队列；同一项目串行执行（serve 进程内项目锁）；不同项目不互相阻塞。容器 `ingest` 由宿主机 agent CLI 把宿主源文件复制到 `<data>/.ingest-tmp/<任务ID>/` 并改写请求后经 serve 本地 API 提交，不挂载宿主源文件；容器 `download` 由宿主机 agent CLI 直接凭 ticket 取数并原子写入 `--out`，不创建 `.download-tmp`、不启动一次性容器。
- 接入失败、L3/L4、空文件列表、密级变更、内容 hash 不匹配或出现高于项目最高密级时整次失败，上一版快照和授权保持不变。相同快照的重复提交按中心幂等规则处理。
- 全局 CLI 与实例控制入口提供 `status`/`info`/`start`/`stop`/`restart`/`logs`/`setup`/`mcp config`/`ca`/`use`/`uninstall`，不提供远程管理，也不提供 `ingest`/`download`；`status --json` 固定 8 字段且不含秘密，`online` 为 true/false/unknown，启停不删除数据，卸载默认保留 `data/`。文件下载由宿主机 agent CLI `feedstock-connector-agent --work-root <数据目录> download` 按一次性 ticket 直连本连接器完成；跨设备取数由 Web/API 调用方与宿主机 agent CLI 共同完成。本地 MCP 提供 5 个工具（检索、项目详情、访问申请 + 只读接入指南/工作根），不提供下载工具、不提供治理写操作。`feedstock-connector-agent` 仅用 `--work-root <数据目录>` 选择实例（不读 `install.env`/当前指针/环境变量，无默认实例、无直跑模式），`guide`/`validate` 不强制 `--work-root`，`ingest`/`download` 必须提供；`ingest` 提交前自动运行 Go 离线预检，容器形态把 `/data` 路径映射到工作根并写 `.ingest-tmp`。
- 连接器凭据用于状态上报、接入提交和 ticket 核销；不用于搜索、授权、审批，也不能单独作为取数授权。下载结束后不回传结果，不保存取数回执。
- 状态每 15 秒上报，包含取数地址、软件版本、工作目录所在磁盘容量和当前占用；超过 1 分钟未上报即离线。中心按收到心跳的时间判断离线。
- 发布元数据：应用版本唯一来源为 `src/cmd/feedstock-connector/VERSION`，发布版本 `<应用版本>-<短提交>`；包内 `RELEASE-INFO` 与 `SHA256SUMS` 记录版本/commit/平台/全部文件哈希；构建、打包与包内容门禁不依赖 Node/npm。

取数流程：连接器建立下载连接时向中心核销一次 ticket；中心重新检查用户、授权、可见性和文件 hash；不通过则不给调用方数据。通过后流式返回单个完整文件；当前版本不支持项目 ZIP、断点续传和 HTTP Range。取数开始前中心不可用或连接器离线时直接失败。连接器在取数前验证本地 blob 的 hash，文件缺失或被替换则失败。

详见 [ADR-0004](../../adr/0004-connector-architecture.md)、[ADR-0005](../../adr/0005-fetch-audit-and-connector-credentials.md)、[ADR-0016](../../adr/0016-agent-cli-and-mcp-ingest-guide.md)，以及被取代的 [ADR-0015](../../adr/0015-connector-binary-delivery.md)、[ADR-0013](../../adr/0013-connector-hosted-local-mcp.md) 与 [ADR-0014](../../adr/0014-agent-cli-boundary.md)。

## 3. 功能验收方式

连接器验收分 Go 单元/组件测试、连接器-中心集成测试、包内容/安装器静态与沙箱测试、Linux 真实部署验证和跨设备真实环境测试。Windows 包由 Linux 自动化完成结构/`RELEASE-INFO`/`SHA256SUMS`/PE/入口/编码检查；2026-12-30 三设备验收覆盖的是当时交付的 Windows 安装包（Node 内置运行时实现）的实机安装、CA 信任、接入与跨节点取数主链路，当前 Go 两二进制 Windows 包的实机安装、CA 信任、接入与跨节点取数及其余项需按 [windows-connector-acceptance.md](../../windows-connector-acceptance.md) 逐项复验，复验前不宣称 Go 版 Windows 主链路已实机通过；macOS 不提供包（[ADR-0007](../../adr/0007-mvp-deployment-and-verification-scope.md)）。文件系统、时间、网络故障使用可控夹具和故障注入。

### 3.1 按业务规则章节验收

| `current.md` | 验收重点 |
| --- | --- |
| 5 数据接入 | 本机来源校验、凭据组合、项目串行/冲突、空列表、密级继承/变更拒绝、L3/L4 拒绝、快照 hash 幂等、中心提交失败重试、原子切换、移除/恢复 |
| 6 连接器 | 凭据动作边界、15 秒心跳、1 分钟离线、单端口、跨设备 HTTPS、离线取数失败、管理员连接器权限（中心侧联动）；连接器人读名称可选（不用于裁决） |
| 9 取数 | ticket 核销、一次性、5 分钟有效、绑定字段、二次检查、并发核销、流式完整文件、无 Range/ZIP、失败关闭、无下载回执；agent CLI `download` 校验 SHA-256 并原子写入宿主目标 |
| 本地 MCP（`spec/mcp/`） | 独立 HTTP 回环端口 `POST /mcp`、仅 loopback、Host 白名单、拒绝 Origin、PAT 认证、五工具（含只读指南/工作根与最小包络）、无下载工具/治理写操作；`mcp config` 离线输出 HTTP URL 与配置；`initialize`/指南无自身凭据；日志与输出无 PAT/ticket/原文 |
| 部署与安装 | 两二进制最小包、`RELEASE-INFO`/`SHA256SUMS`、包内容禁止项、Linux 独立包/容器包安装/升级/卸载、全局 CLI 与指针、旧 agent 工具与旧 `skills` 残留清理（升级清理 `<data>/skills`、卸载清理 `<install>/skills`）、Windows 静态与人工清单 |

### 3.2 必做用例

- 非回环地址调用接入接口被拒绝，即使伪造 `X-Forwarded-For`、`Forwarded` 等头；本机接入走 HTTPS。
- 仅有连接器凭据、没有用户 PAT 的接入被拒绝；仅有用户 PAT、没有连接器凭据的请求被拒绝。
- 相同快照重复提交返回成功且不产生新版本；处理中重复提交返回可重试冲突；中心不可用时当前快照不变，恢复后可重试。
- 文件 hash 校验失败、文件缺失、空文件列表、L3/L4、尝试变更已有文件密级、出现高于项目最高密级的文件：整次失败，上一版不变。
- 写入中被杀、重命名前后崩溃、中心提交成功但本地切换前崩溃：重启后不留下半写入正式文件，不产生额外版本，清单可恢复。
- 并发接入不同项目可并行，同一项目不交错；返回冲突语义一致。
- 心跳中断超过 1 分钟中心显示离线；恢复后重新在线；期间旧 ticket 取数失败。
- 取数：过期 ticket、重复核销、并发核销、用户/连接器/文件/hash 不匹配、授权撤销、资源 hidden、用户停用、连接器离线、中心不可用均失败或只允许一次成功。
- 本地 blob 被篡改或删除后取数失败；连接器不向中心发送下载成功/失败回执。
- 包只含两个 Go 二进制与最小引导/说明资产，不含 Node/可读源码/实现文档/旧 helper/`skills/`；`RELEASE-INFO` 与 `SHA256SUMS` 校验通过；`feedstock-connector health --config` 在端口就绪/不可达时返回正确退出码。
- 安装后的实例控制入口/全局 CLI 提供 `status`/`info`/`start`/`stop`/`restart`/`logs`/`setup`/`mcp config`/`ca`/`use`/`uninstall`（不提供 `ingest`/`download`），`status --json` 字段固定且无秘密，启停不删除数据，卸载默认保留 `data/` 并清理 `<install>/skills` 与旧 agent 工具残留（`<data>/skills` 由升级清理）；`setup` 普通模式拒绝布局参数，引导模式由安装器使用。
- 本地 MCP：连接器独立 HTTP 回环端口 `POST /mcp`（默认 `listen_port + 1`，HTTPS 端口 `/mcp` 为 `404`）；非 loopback、`Host` 存在但为空/非法/不在白名单、带 `Origin` 返回 `403`；HTTP/1.1 缺失/重复 `Host` 等畸形请求由 Go HTTP 服务器直接 `400`（协议层行为，安全边界不变）；非 POST 返回 `405`；无/错 PAT、PAT 文件缺失按契约返回 `401`/`503`；`initialize`/`tools/list` 也认证；五工具结果与 `spec/mcp` 一致（3 个中心工具原包络 + 2 个本地只读工具最小包络，无下载工具/治理写操作）；工作根解析（env 合法/非法不回退、env 或覆盖值清理为 `/data` 时不可用、非 `/data` 数据目录含 `/data/other`、容器缺 env 返回 `mcp.work_root_unavailable` 且不返回 `/data`）与 `initialize`/指南无自身凭据；日志不含 PAT、查询词、用途、请求/响应体或原文。
- agent CLI：`feedstock-connector-agent` 仅以 `--work-root <数据目录>` 选择实例，不读取 `install.env`/指针/环境变量，无 `--config`/`--pat`/`--pat-file`/`--home`、无直跑模式；`guide`/`validate` 不强制 `--work-root`，`ingest`/`download` 必须提供；`ingest` 自动预检并拒绝错误请求；`download` 需要运行中的连接器，按 ticket 取数并校验 SHA-256，`--force`/目录/已存在/原子写/失败清理符合契约，只写 `--out`；容器接入复制到 `.ingest-tmp` 并清理，下载不创建 `.download-tmp`、不调用 Docker；输出与错误不出现自身 PAT/CA/配置/secrets/旧参数。
- `setup`：数据源账户登录与强制改密、创建/复用 PAT 与连接器、非所有者/管理员复用被拒绝且无副作用、CA 指纹核对（缺失/不符/响应头不一致中止）、自动签发与 503/SAN 拒绝提示、已有证书校验、产物 `0600`、`connector.json` 不含 PAT/密码/私钥、输出与日志无秘密；PAT 文件与系统信任处理符合契约。
- 日志、错误和审计辅助信息中不出现明文 PAT、连接器凭据、私钥、原文或未脱敏个人信息。

### 3.3 跨平台与网络

- 至少一台非本机调用方通过连接器对外地址取数，验证 TLS、ticket 放在请求头、传输为 HTTPS。
- Web 下载如果也作为人工验收路径，验证浏览器信任部署 CA、CORS 允许 Web 来源、Authorization 头传递正确。
- 验证只有一个监听端口同时处理接入和跨设备取数；非回环来源依然不能接入。
- 2026-12-30 三设备验收覆盖的是当时交付的 Windows 安装包（Node 内置运行时实现）的实机安装、CA 信任、接入与跨节点取数主链路；当前 Go 两二进制 Windows 包的实机安装、CA 信任、接入与跨节点取数，以及 Windows 其余人工验收项（旧 Node 同目录升级、全局 CLI PATH 与 `-CliDir`/`-ForceCli` 冲突、指针 ACL、`connector.cmd` 公共命令、托盘、卸载确认/`-Yes`/`-PurgeData`、多实例归属与清理）仍需按清单逐项复验；系统信任自动写入成功路径需 root/免密 sudo 环境补测；macOS 不提供包。
- 验证连接器取数地址在 NAT/反向代理后的可达性（未完成，属于生产部署事项）。

## 4. 待验证与待评审

- Linux/Windows 安装包的签名与服务化细节（已定：Go 两二进制，不要求单文件概念；Linux 容器/独立包与 Windows 安装包的安装/升级/卸载与全局 CLI 已交付；Linux 有自动化覆盖）；当前 Go 两二进制 Windows 包的实机安装、CA 信任、接入与跨节点取数及 Windows 其余清单项待按清单复验（2026-12-30 验收针对 Node 内置运行时包）。
- 数据源机器的操作系统版本、服务安装方式、系统信任导入与 CA 分发方式。
- Windows 下原子重命名与崩溃恢复的实机表现；Windows 下本地 HTTP `/mcp`（默认 `127.0.0.1:9046`）、`mcp config`、`feedstock-connector-agent` 的 `download`、`ca` 需按人工验收清单实机确认。
- 契约默认值（ticket 形态、错误模型、hash 规范化）已在 `spec` 评审中确认。

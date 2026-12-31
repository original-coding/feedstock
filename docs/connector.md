# 连接器（feedstock-connector）实现说明

> 状态：当前实现 · Go 两二进制交付
> 代码：`src/cmd/feedstock-connector`、`src/cmd/feedstock-connector-agent`、`src/internal/connector/`、`src/internal/agentcli/`、`src/internal/agentguide/`；打包资产：`src/connector/`；测试：`src/internal/...`、`tests/connector/`。
> 上游事实源：`spec/`（接口契约）、`docs/current.md`（业务规则）、`docs/design/systems/connector.md`、[ADR-0016](adr/0016-agent-cli-and-mcp-ingest-guide.md)（取代 [ADR-0013](adr/0013-connector-hosted-local-mcp.md)/[ADR-0014](adr/0014-agent-cli-boundary.md)/[ADR-0015](adr/0015-connector-binary-delivery.md) 中关于三工具/旧 agent 工具/三二进制→两二进制的相关决策）、[ADR-0011](adr/0011-deployment-ca-and-connector-enrollment.md)。
> 相关文档：[本地 MCP 使用指南](mcp.md) · [连接器终端配置](connector-setup.md) · [连接器 Linux 容器化安装](connector-container.md) · [中心 Linux 安装](center-install.md) · [Windows 连接器人工验收](windows-connector-acceptance.md) · [部署与验收手册](deployment.md) · [数据治理规范](data-governance.md)。

连接器交付两个 Go 二进制，共用同一 Go module 与内部包，不携带 Node 运行时、可读 JavaScript/TypeScript 源码、`dist/`、测试、构建脚本或实现文档：

- `feedstock-connector`：连接器服务（`serve`）、终端配置（`setup`）、健康探测（`health`）、全局 CLI、实例控制入口与 `mcp config`/`ca` 运维命令；**不提供 `ingest`/`download` 子命令**。
- `feedstock-connector-agent`：宿主机 agent CLI（`guide`、`validate`、`ingest`、`download`），仅在宿主机安装/运行；实例只由 `--work-root <宿主数据目录>` 选择。

术语区分：**包内二进制**指交付包自带的两个可执行文件（Linux 无后缀、Windows `.exe`）；未安装时可直接运行 `feedstock-connector serve --config <path>`、`feedstock-connector health --config <path>`，或在安装器/容器引导模式下运行 `setup`。**全局 CLI** 指安装器安装到 PATH 的 `feedstock-connector`，负责实例选择与运维命令分发；**实例控制入口**指安装目录下的 Linux `connector.sh` 或 Windows `connector.cmd`/`.ps1`，是同一 Go 实现的薄包装；两者安装后命令面一致（详见第 6 节）。**agent CLI** 独立于全局 CLI：不读取 `install.env`、当前实例指针、`FEEDSTOCK_CONNECTOR_HOME` 或环境变量凭据，也没有直跑模式与默认实例；`guide`/`validate` 不强制 `--work-root`，`ingest`/`download` 必须提供 `--work-root`。

## 1. 职责与边界

连接器是安装在数据源一侧的数据平面组件，使用一个对外 HTTPS 监听端口，并在同进程内嵌本地 MCP 的独立明文 HTTP 回环端口：

- **本机项目接入**（`POST /v1/projects/ingest`，只接受本机回环直连）：校验输入与密级规则、校验/复制本地文件到内容寻址 blob、生成规范化快照与 `sha256-jcs-v1` 快照 hash、提交中心、在中心确认后原子切换当前快照。
- **本地 MCP**（`POST /mcp`，只接受本机回环直连）：连接器同进程在独立明文 HTTP 回环端口 `127.0.0.1:<mcp_listen_port>` 内嵌的本地 MCP 表面（无 TLS/CA）；使用连接器 PAT 认证，提供 5 个工具：检索、项目详情、访问申请 3 个中心工具 + 只读的 `feedstock_get_ingest_guide`（feedstock 数据接入指南）与 `feedstock_get_ingest_work_root`（当前实例宿主工作根）；只做协议适配与中心/本地读取；不提供下载工具、治理写操作、stdio 或远端接入。
- **凭 ticket 取数**（`POST /v1/files/content`，可跨设备）：先向中心核销一次性 ticket，再按中心返回的项目/路径/hash 定位本地当前清单与 blob，校验 blob 的 SHA-256 后流式返回完整单文件。宿主机 agent CLI `feedstock-connector-agent --work-root <数据目录> download` 与 Web/API 调用方共用该取数流程。
- **agent CLI 与本地 MCP 配置**：`feedstock-connector-agent` 是唯一宿主机 agent 入口：`guide` 输出唯一接入指南（源 `src/internal/agentguide/guide.md`，与 MCP `feedstock_get_ingest_guide` 同一文本）；`validate` 离线预检；`ingest` 自动预检后提交接入；`download` 按项目详情与 ticket 取数流程下载单个文件到宿主机目标路径（只写 `--out`，不调用 Docker、不写 `data/`）。容器形态下 `ingest` 按工作根映射 `/data` 路径并写 `<work-root>/.ingest-tmp`，`download` 由宿主机直接取数。`feedstock-connector mcp config` 离线输出本地 MCP 的 URL、PAT、CA、数据目录、新 agent 下载命令与 instructions（运维配置面）；`feedstock-connector ca download`/`ca trust` 在宿主侧导出部署 CA 并安装到系统信任（不要求连接器运行）。
- **部署 CA 系统信任**：中心安装器、连接器 Linux 容器/独立包安装器、Windows 安装器与直接 `setup` 默认检查部署 CA 是否已受系统信任；未信任时交互确认（默认是）或非交互尝试安装，失败/拒绝给出手工命令并继续；容器/独立包由宿主安装器与控制入口在宿主侧处理，容器内不安装。详见 [connector-setup.md](connector-setup.md) 第 5.4–5.5 节。
- **心跳**：启动即报、之后每 `heartbeat_interval_ms`（默认 15 秒）向中心上报取数地址、软件版本、`storage_dir` 所在磁盘容量与占用。
- **终端配置与健康探测**：`feedstock-connector setup` 在终端完成连接器身份、PAT、TLS 与启动配置生成（见 [connector-setup.md](connector-setup.md)）；`feedstock-connector health --config <path>` 检查 HTTPS 与本地 MCP 监听端口，供容器健康检查与安装器/控制入口等待就绪使用。不提供远程管理命令。
- **安装、全局 CLI 与实例控制**：Linux 容器包、Linux 独立包与 Windows 包三种安装形态都生成实例控制入口（`<安装目录>/connector.sh` 或 `<InstallDir>\connector.cmd`），并安装全局 CLI `feedstock-connector` 与宿主机 agent CLI `feedstock-connector-agent`；全局 CLI 负责实例选择与运维命令分发（不含 `ingest`/`download`）；实例控制入口调用同一 Go 二进制，负责实际启停、日志、状态/信息查询、`mcp config` 与卸载；不提供 `ingest`/`download` 子命令。两种 Linux 安装形态在后台运行服务（容器 Compose 或独立包 `serve`），Windows 复用托盘应用；均不注册 systemd/Windows Service。不独立分发数据治理 SKILL 包；唯一 agent 接入指南随 agent CLI 与连接器 MCP 提供，升级清理旧 `feedstock-connector-download`/`feedstock-connector-ingest`、`<install>/skills`、`<data>/skills` 与旧临时残留，卸载清理 `<install>/skills` 与旧 agent 工具残留（数据目录默认保留，`--purge-data` 才删除整个数据目录），不保留旧命令入口。
- **单进程本地存储**：内容寻址 blob + 不可变快照清单 + `current` 指针 + `pending` 恢复标记；项目接入使用 serve 进程内项目锁，不写入 `storage/locks`。

连接器**不做**以下事情（与 ADR-0004/0005 一致）：

- 不裁决全局授权；是否可见、是否可 `fetch_raw`、ticket 是否有效以及文件是否仍是所请求版本由中心在核销时裁决。连接器只做本地凭据校验、核销与本地完整性校验。
- 不向中心回传下载成功/失败、耗时、用户或 hash；不保存取数回执。取数审计只有中心的 ticket 签发/核销。
- 不签发 ticket、不缓存 ticket、不代理项目 ZIP、不提供 HTTP Range、不支持多文件下载。
- 不自动清理历史 blob/manifest；不提供删除入口；不做备份/恢复。
- 不把用户 PAT 或连接器凭据写入磁盘、日志或错误；不记录请求体、文件内容、ticket 明文。
- 不提供第二个数据管理端口、独立 MCP 进程或 stdio；本地 MCP 由连接器同进程在独立的明文 HTTP 回环端口 `127.0.0.1:<mcp_listen_port>` 提供 `POST /mcp`，连接器 HTTPS 端口不提供 `/mcp`，也不新增进程或容器端口映射。
- 不代理 MCP 工具的业务裁决；MCP 只调用中心 API，权限、可见性、审批与 ticket 仍由中心/连接器按既有规则裁决。
- 不提供远端 MCP、远端文件系统描述或远端下载交付；下载只写宿主机目标路径。

## 2. 配置

`--config <path>` 指向 JSON 文件（示例：`src/connector/config.example.json`）。未知字段、缺失必填项、错误类型或非法 URL 会让加载失败（不会回显配置值/凭据）。

| 字段 | 必填 | 默认 | 说明 |
| --- | --- | --- | --- |
| `connector_id` | 是 | — | 连接器 UUID（中心创建连接器时分配） |
| `credential` | 是 | — | 连接器凭据 `fsc_...`（仅 `[A-Za-z0-9_-]`，最长 512）。用于 `X-Feedstock-Connector-Token` |
| `center_url` | 是 | — | 中心基地址，必须 `https://`，最长 2048。连接器调用 `{center_url}/api/v1/connector/...` |
| `ca_cert_file` | 否 | 系统信任库 | 校验中心 TLS（以及 CLI 校验本机 API TLS）的 CA 证书文件。部署 CA/组织 CA 场景应配置（`setup` 默认写入） |
| `listen_host` | 是 | — | 监听地址，如 `0.0.0.0` 或 `127.0.0.1` |
| `listen_port` | 是 | — | HTTPS 监听端口，1..65535（接入、取数与浏览器下载共用） |
| `mcp_listen_port` | 否 | `listen_port + 1` | 本地 MCP 独立 HTTP 回环端口，1..65535；只绑定 `127.0.0.1`，不得等于 `listen_port`；`listen_port=65535` 时必须显式设置 |
| `tls_cert_file` | 是 | — | 服务端证书（部署 CA 或组织 CA 签发；SAN 需覆盖调用方使用的主机名/IP） |
| `tls_key_file` | 是 | — | 服务端私钥 |
| `public_fetch_origin` | 是 | — | 对外取数 origin，必须 `https://`，最长 2048；只能 `scheme://host[:port]`，固定路径 `/v1/files/content` 由程序补全；心跳中作为 `fetch_url = <origin>/v1/files/content` |
| `external_ip` | 否 | `127.0.0.1` | 连接器对外固定 IP（IPv4/IPv6 字面量）；`setup` 写入证书 SAN 并作为 `public_fetch_origin` 的默认主机 |
| `extra_sans` | 否 | `[]` | 可选额外证书 SAN，每项 `dns:<主机>` 或 `ip:<IP>`；由 `setup` 写入并参与中心签发校验 |
| `local_api_url` | 否 | `https://127.0.0.1:<listen_port>` | CLI 调用的本机 API 基地址，必须 `https://` |
| `storage_dir` | 是 | — | 本地存储根目录 |
| `allowed_origins` | 否 | `[]`（`setup` 默认从中心证书 SAN 推导） | 仅取数端点的 CORS 允许来源（如 `["https://localhost:8443"]`）。每项必须是 origin（无路径/查询/凭据），保存为 `URL.origin`（去掉尾部 `/`）；`setup` 默认加入中心证书 SAN 的全部中心 Web origins，并保留已有/手工项 |
| `software_version` | 是 | — | 心跳中的软件版本，1..128 字符，无控制字符 |
| `heartbeat_interval_ms` | 否 | `15000` | 心跳周期（整数，1..3600000）。测试可缩短 |

补充：

- 本地 MCP 监听器固定绑定 `127.0.0.1:<mcp_listen_port>`，不受 `listen_host` 影响；`mcp_listen_port` 未配置时按 `listen_port + 1` 推导（Linux 默认 9044→9045，Windows 默认 9045→9046）。MCP 端口被占用、不可绑定或与 `listen_port` 相同时连接器启动失败并报明确错误，不自动换端口或降级。
- 本地 MCP 与 agent CLI（`ingest`/`download`）使用 `<data>/secrets/pat.txt` 中的同一数据源账户 PAT：`<data>` 为 `connector.json` 所在目录，也是 `--work-root` 指向的工作根；运行时由配置文件路径推导（不依赖 `storage_dir` 的父目录，自定义 `--storage-dir` 时仍读取 `<data>/secrets/pat.txt`）；`mcp config` 离线读取同一文件。PAT 文件跟随符号链接，最终目标必须为可读普通文件；内容为单个不含空白/控制字符的令牌（≤4096 字节）。缺失、不可读、为空或非法时 `/mcp` 返回 `503 service.unavailable`，`mcp config` 退出 2 并提示先完成 setup；agent CLI 统一提示当前实例不可用（退出 2），不输出路径或凭据。
- 相对路径（`storage_dir`、`tls_cert_file`、`tls_key_file`、`ca_cert_file`）相对**配置文件所在目录**解析；绝对路径按原样规范化。
- 配置加载只做结构/格式校验，不检查证书文件是否存在或可读；缺失的证书/CA 文件在服务启动（或 CLI 初始化）时产生明确错误。
- `allowed_origins` 只影响取数端点的 CORS 响应头；不会拒绝未知 `Origin` 的非浏览器请求（CORS 由浏览器执行）。浏览器访问中心时使用的域名/IP 来自中心证书 SAN（含默认 `center.feedstock.internal` 与额外 IP）；`setup` 以这些 Origin 作为默认值。
- `public_fetch_origin` 的路径固定且不进入配置；`setup` 交互只需填写 `https://<主机>:<端口>`，即使传入带 `/v1/files/content` 的 URL 也会归一化为 origin。`public_fetch_origin` 主机、`external_ip` 与 `extra_sans` 必须与连接器证书 SAN 一致。
- TLS 最低版本 TLS 1.2。中心 HTTP 客户端默认校验证书与主机名。

## 3. 本地存储布局与语义

```
<storage_dir>/
  blobs/sha256/<sha256>                 内容寻址原文（不可变）
  manifests/<projectKey>/<snapshot>.json 不可变快照清单
  current/<projectKey>.json              {"snapshot_hash":"..."} 当前快照指针
  pending/<projectKey>.json              {"snapshot_hash":"...","phase":"prepared"|"submitted"}
  tmp/                                   写入中的临时文件；启动时清理
```

- 数据目录根（`<data>/`，与 `storage/` 同级）另有容器接入任务临时目录 `<data>/.ingest-tmp/<任务ID>/`（由 agent CLI 在容器形态复制宿主源文件与改写临时请求时创建），不属于 `storage_dir` 布局、不进入清单或取数；成功/失败/中断清理，陈旧残留由 `start`/`setup` 清理。下载由宿主机 agent CLI 直接写入 `--out`，不创建 `.download-tmp`；启动时同样清理遗留的 `.download-tmp` 残留。
- `projectKey = sha256(project_name 的 UTF-8 字节)` 的小写十六进制。项目身份为 `(connector_id, project_name)`；本地按 `project_name` 的 `projectKey` 隔离。
- `manifests/<projectKey>/<snapshot_hash>.json` 内容即 `spec/schemas/snapshot-manifest.json`：`schema_version`、`snapshot_hash_algorithm`、`snapshot_hash`、`project`（`tags` 已排序）、`files`（按 `path` 排序、密级已解析）。清单不可变：同一路径已存在时不重写。
- `current/<projectKey>.json` 只含 `snapshot_hash`，通过临时文件 + `fsync` + `rename` 原子替换。
- `pending` 标记与恢复语义见 §3.2。
- 每个修改操作都先在 `tmp/` 写临时文件、`fsync` 文件、`rename` 到目标、尽力 `fsync` 目标目录；失败时删除临时文件，旧目标保持不变。
- 不自动删除历史 blob/manifest；不提供删除入口。

### 3.1 blob 写入与校验

1. 接入时先**读取并哈希所有本地源文件**（流式 SHA-256），与请求 `content_hash` 比对；缺失/不可读或 hash 不匹配时在写任何 blob 之前整次失败。
2. 对每个不同的 `content_hash`：若目标 blob 已存在且哈希校验通过则复用；否则把源文件复制到 `tmp/<hash>.<ts>.<rand>.tmp`，`fsync`，再次计算 SHA-256 校验，`rename` 到 `blobs/sha256/<hash>`，并 `fsync` 目录。
3. 现有 blob 损坏（哈希不符）时按上述流程重写；若并发写入同一 blob，后写者发现目标已有效可安全复用。
4. 取数时在发送任何字节前重新流式校验 blob 的 SHA-256；缺失或不符 → `503 service.unavailable`，不返回数据。校验通过后用 `Content-Length` 流式返回。

### 3.2 pending 与崩溃恢复

一次接入按以下顺序落盘（项目锁内）：

1. 校验输入/密级/源文件/构建 blob 与规范化清单（此时不改变 `current`）。
2. 写 `pending/<projectKey>.json`：`phase="prepared"`（提交中心前）。
3. 提交中心 `POST /api/v1/connector/ingest`。
   - 失败（网络/中心 problem/响应非法/快照 hash 不一致）：删除 `pending` 标记，返回错误；`current` 与既有清单不变。
4. 中心确认成功（`created`/`updated`/`unchanged`）后：
   1. 写 `pending`：`phase="submitted"`；
   2. 写不可变清单 `manifests/<projectKey>/<snapshot_hash>.json`；
   3. 原子写 `current/<projectKey>.json`；
   4. 删除 `pending`；
   5. 返回中心结果（`schema_version`/`status`/`project_id`/`snapshot_hash`）。

恢复规则（服务启动时 `storage.init`，以及每次接入该项目的锁内开头）：

- 清理 `tmp/` 下所有残留项。
- `pending` 为 `prepared`：视为中心未确认，直接删除 `pending`；不切换 `current`。
- `pending` 为 `submitted` 且对应清单存在：把 `current` 切到该清单，删除 `pending`（实现“中心已确认、切换 `current` 前崩溃”的恢复，不重复提交中心，不产生额外版本）。
- `pending` 为 `submitted` 但清单缺失（例如清单写入前崩溃）：丢弃 `pending`，`current` 不变。
- `pending` 文件损坏：删除并继续启动。

崩溃窗口与结果：

| 崩溃时点 | 重新启动后 |
| --- | --- |
| 写 `pending(prepared)` 前 | 无残留；无副作用 |
| `prepared` 之后、中心确认前 | 删除 `pending`；`current` 不变 |
| 中心已提交成功但本地尚未写 `submitted`/清单 | `pending` 为 `prepared`，按“未确认”丢弃；中心已提交的版本仍为 `unchanged` 幂等，重试同请求即可切换本地 |
| 写 `submitted` 后、清单写入前 | 清单缺失，丢弃 `pending`；重试同请求可切换 |
| 清单写入后、切换 `current` 前 | `submitted` + 清单存在 → 启动恢复切换 `current` |
| 切换 `current` 后、删除 `pending` 前 | 恢复幂等地再次写 `current` 并删除 `pending` |
| blob 临时写入期间 | `tmp/` 残留被清理；未被任何清单引用的 blob 不会出现（临时文件从不重命名到最终位置直到校验通过） |

说明与边界：

- 中心 `unchanged` 也会走完整切换流程（清单已存在则保留，`current` 幂等指向同一 hash）。
- 服务运行中若在“清单已写、`current` 切换”阶段失败，`pending(submitted)` 与清单保留；HTTP 返回 500；下一次对该项目的接入或重启会先做恢复（切换到已确认清单）。
- 项目接入使用 serve 进程内项目锁：同一项目处理中再次提交立即返回 `409 connector.conflict`（带 `Retry-After: 1`），不同项目并行，完成/失败后释放。容器接入由宿主机 agent 接入工具经 serve 本地 API 提交，不直接写存储；项目锁只在 serve 进程内，`storage/locks/` 不创建、不写入。`storage.init`（清理 `tmp/` 与 `pending` 恢复）假定由常驻服务在启动时独占执行，不要在服务运行期间重复初始化，也不要并发启动多个常驻连接器共享同一 `storage_dir`。
- 不清理历史 blob/manifest；磁盘容量由运维处理。

### 3.3 密级与历史

本地在提交前按中心语义解析密级，且只信任**已确认的历史清单**（`manifests/` 下的清单只在中心确认后写入）：

- 已有路径（当前或历史快照中出现过，含曾被移出快照的文件）：省略密级则沿用已记录密级；显式密级与记录不同 → 整次失败 `422 ingest.classification_change`。
- 新路径：省略密级默认 `L2`；显式 `L1`/`L2` 按请求。
- `projectMax` = 历史所有已确认清单中出现过的最高密级（首次成功接入时固定；后续接入不能提高）。新路径密级高于 `projectMax` → 整次失败 `422 ingest.unsupported_classification`。
- 请求出现 `L1`/`L2` 之外的值（`L3`/`L4`/未知/`null` 等）→ 在任何字段/文件检查前整次失败 `422 ingest.unsupported_classification`，绝不降级。
- 请求结构非法 → `422 ingest.invalid_snapshot`；空文件列表 → `422 ingest.empty_files`；字段约束（含重复 path、本地标签上限 10）→ `422 validation.failed`。完整顺序见 §4.1。

## 4. 协议（HTTPS 服务端口与本地 MCP HTTP 回环端口）

连接器同进程监听两个端口：HTTPS 服务端口（`listen_host:listen_port`）提供 `/v1/*` 与浏览器下载；本地 MCP 使用独立的明文 HTTP 回环端口 `127.0.0.1:<mcp_listen_port>`，只提供 `POST /mcp`。HTTPS 端口上的 `/mcp` 返回 `404 resource.not_found`；MCP 端口不提供 `/v1/*`、`/health` 或 CORS。

本机 API 前缀 `/v1`。除 `OPTIONS` 预检外只接受 `POST`；未知路径/不支持的方法返回 `404 resource.not_found`（`application/problem+json`，不新增错误码）。本地 MCP 的协议与错误语义见 §4.6 与 [spec/mcp/README.md](../spec/mcp/README.md)。

所有响应携带 `X-Request-Id`。请求可带 `X-Request-Id`（`^[A-Za-z0-9_.-]{1,128}$`）；不合法的值会被忽略并生成 `req_<32位十六进制>`。该 ID 写入日志与 problem 的 `request_id`/`instance`，并转发给中心（中心返回的 `request_id` 不会被透传：连接器 problem 始终使用连接器自己的 ID）。

### 4.1 `POST /v1/projects/ingest`

安全：`Authorization: Bearer <用户 PAT>` + `X-Feedstock-Connector-Token: <连接器凭据>`。请求体为 `spec/schemas/ingest-request.json`。

本机来源与认证顺序：

1. **TCP 对端地址**必须是 `127.0.0.1`、`::1` 或 IPv4 映射的 `::ffff:127.0.0.1`；否则 `403 access.denied`（在认证之前）。不读取/不信任 `X-Forwarded-For`、`Forwarded`、`X-Real-IP`。
2. 连接器凭据必须与配置 `credential` 一致（常量时间比较）；缺失/错误 → `401 connector.credential_invalid`。
3. `Authorization` 必须为 `Bearer <PAT>`；缺失 → `401 auth.login_required`；格式错误/超长 → `401 auth.token_invalid`。PAT 的**有效性由中心裁决**（转发给中心）；本地不保存、不记录。
4. 解析并本地校验请求体（§4.1 下表）。
5. 同一项目正在处理时立即 `409 connector.conflict`（带 `Retry-After: 1`，可重试）；不同项目并行。项目锁为 serve 进程内锁（同一进程内按项目串行，完成/失败后释放）；容器接入经本地 API 提交，不直接写存储。项目名在本地校验通过后才尝试加锁。
6. 通过后提交中心；中心确认前不切换 `current`。

本地校验顺序（与中心校验规则一致）：

| 顺序 | 检查 | 错误 |
| --- | --- | --- |
| 1 | 请求体不是合法 JSON/对象；缺 `schema_version`；未知顶层字段；`project`/`files` 缺失或类型错误 | `422 ingest.invalid_snapshot`（带 `errors`） |
| 2 | `schema_version != "1"`（非字符串按结构错误处理） | `422 version.unsupported` |
| 3 | `files` 为空 | `422 ingest.empty_files` |
| 4 | 任一文件 `classification` 不是 `L1`/`L2`（含 L3/L4、未知、`null`） | `422 ingest.unsupported_classification` |
| 5 | 字段约束：项目名/摘要/标签、文件路径/本地路径/摘要/hash 格式、重复 path、未知字段、本地标签 >10 | `422 validation.failed`（`errors` 指明 `project.name`、`files[0].path` 等） |
| 6 | 已有路径密级变更 | `422 ingest.classification_change` |
| 7 | 新路径密级 > 项目最高密级 | `422 ingest.unsupported_classification` |
| 8 | 本地源文件缺失/不可读 | `422 validation.failed`（`files[i].local_disk_path`） |
| 9 | 本地源文件 SHA-256 与 `content_hash` 不一致（含读取后变化） | `422 ingest.hash_mismatch` |
| 10 | 中心提交：网络/TLS/超时 | `503 service.unavailable`（`current` 不变，可重试） |
| 11 | 中心非 2xx problem | 透传中心 `status`/`code`/`title`/`detail`/`errors`（见 §5） |
| 12 | 中心 2xx 但响应不符合 `ingest-result.json`、或返回的 `snapshot_hash` 不等于本地计算值 | `503 service.unavailable`（不切换） |

字段规则（与 `spec/schemas/ingest-request.json` + `spec/canonicalization.md` 一致）：长度按 Unicode 码点计数；文本原样使用（不 trim/不改大小写/不做 Unicode 归一化）；文件 `path` 为相对 POSIX 路径（不以 `/` 开头或结尾、无空段/`.`/`..`、无 NUL、≤4096）；`content_hash` 为 64 位小写十六进制；标签允许重复、按 UTF-8 字节序排序后进入 hash；本地接入最多 10 个标签（中心最多 128，中心仍独立校验）。

成功响应 `200`：`spec/schemas/ingest-result.json`（中心结果：`schema_version`、`status`、`project_id`、`snapshot_hash`）。

### 4.2 `POST /v1/files/content?file_id=<uuid>`

安全：`Authorization: Bearer <ticket>`（一次性 ticket，来自中心 `POST /api/v1/files/fetch-ticket`）。可跨设备；不要求回环。

处理顺序：

1. 取数端点 CORS 处理（§4.4）；`OPTIONS` 预检返回 `204`。
2. 解析 `Authorization`：缺失/非 `Bearer`/超长 → `401 ticket.invalid`。
3. `file_id` 必须恰好出现一次且为 UUID；缺失/非法/重复 → `422 validation.failed`（`errors[].field="file_id"`）。本地校验失败不会调用中心。
4. 调中心 `POST /api/v1/connector/tickets/redeem`，头 `X-Feedstock-Connector-Token`，体 `{schema_version:"1", ticket, file_id}`；**不转发送给中心的 ticket 的 `Authorization` 头，ticket 不出现在 URL**。
   - 中心网络/TLS/超时 → `503 service.unavailable`。
   - 中心非 2xx problem → 透传（§5）；不返回文件数据。
   - 中心 2xx 响应不符合 `ticket-redemption.json`、`file.file_id` 与请求不一致 → `503 service.unavailable`。
5. 按返回的 `project_name`/`path`/`content_hash` 定位本地当前清单（`current` → 清单）；要求清单存在、项目名一致、路径存在且 `content_hash` 等于核销返回的 hash；否则 `503 service.unavailable`。
   - 说明：`snapshot-manifest.json` 不包含 `project_id`，本地清单/指针也未存 `project_id`；连接器的项目身份是 `(connector_id, project_name)`，因此定位使用 `project_name+path+content_hash`，核销响应的 `project_id` 不参与本地匹配（见 §8）。
6. 校验本地 blob 的 SHA-256 等于 `content_hash`；缺失/不符 → `503 service.unavailable`（不发送任何字节）。**注意：ticket 在步骤 4 已被中心核销；本地校验失败后需要重新签发 ticket。** 这是“先核销、后校验本地数据”的必然结果，连接器不回传失败给中心。
7. 通过后流式返回完整文件（无 Range/ZIP/多文件）。

成功响应头：

| 头 | 值 |
| --- | --- |
| `Content-Type` | `application/octet-stream` |
| `Content-Length` | blob 字节数 |
| `Content-Disposition` | `attachment; filename*=UTF-8''<RFC 5987 编码的路径末段文件名>` |
| `X-Feedstock-Content-Hash` | `content_hash`（64 位小写十六进制） |
| `Accept-Ranges` | `none` |
| `Cache-Control` | `no-store` |
| `X-Content-Type-Options` | `nosniff` |
| CORS 头 | 见 §4.4（允许的 Origin） |
| `X-Request-Id` | 回显/生成的请求 ID |

- **Range**：不支持；带 `Range` 的请求被忽略，始终返回 `200` 完整文件（无 `206`/`Content-Range`）。
- **ZIP/多文件**：不存在归档端点；`file_id` 重复返回 `422`；`/v1/files/zip` 等未知路径返回 `404`。
- 连接器不缓存/不签发 ticket；并发核销由中心保证只成功一次（其余按中心 problem 透传 `409 ticket.used`）。

### 4.3 心跳（连接器 → 中心）

- 启动监听后立即发送一次，然后每 `heartbeat_interval_ms`（默认 15000）发送一次；同一时刻最多一个在途心跳。
- `POST {center_url}/api/v1/connector/heartbeat`，头 `X-Feedstock-Connector-Token`、`X-Request-Id`（每次生成）；体符合 `spec/schemas/heartbeat.json`：
  - `fetch_url = <public_fetch_origin>/v1/files/content`（路径固定，不写入配置）
  - `software_version = config.software_version`
  - `disk_capacity_bytes` / `disk_used_bytes`：对 `storage_dir` 执行 `statfs`（容量 = `bsize * blocks`，占用 = `bsize * (blocks - bfree)`，非负整数，限制在安全整数内；`statfs` 失败时回退 `0/0`）。
- 非 2xx 或传输失败只写 `warn` 日志（状态码/错误码，无响应体），不重试更快、不影响接入/取数，下个周期继续；成功心跳不逐条写日志。
- 心跳不写审计、不携带用户 PAT。中心按收到时间判断 `last_seen_at`/离线（>60 秒）。
- 日志示例（失败）：`{"time":"...","level":"warn","msg":"heartbeat rejected by center","request_id":"req_...","status":500,"code":"internal.error"}`。

### 4.4 CORS（仅取数端点）

- 仅当请求 `Origin` 与 `allowed_origins`（规范化后的 origin）精确匹配时，取数端点的成功与错误响应（含 `404` 方法错误）返回：
  - `Access-Control-Allow-Origin: <origin>`
  - `Access-Control-Expose-Headers: Content-Disposition, X-Feedstock-Content-Hash`
  - `Vary: Origin`
- `OPTIONS /v1/files/content`：`204`，`Access-Control-Allow-Methods: POST`、`Access-Control-Allow-Headers: Authorization, Content-Type`、`Access-Control-Max-Age: 600`、`X-Request-Id`，允许的 Origin 额外带 `Access-Control-Allow-Origin` 与 `Vary: Origin`。预检不需要认证。
- 未配置或未知的 `Origin`：不返回 CORS 头；非浏览器调用方仍可正常取数（不做 Origin 拒绝，浏览器按缺少 ACAO 阻止读取）。
- 接入端点不开放 CORS：`OPTIONS /v1/projects/ingest` 返回 `404` 且无 CORS 头。

### 4.5 错误响应

错误均为 `application/problem+json`（`spec/schemas/problem.json`）：`type = urn:feedstock:error:<code>`、`title`、`status`、可选 `detail`/`errors`、`instance = request_id`、`code`、`request_id`。校验错误 `errors` 只含 `field`/`message`（可选 `code`），不回显输入值或文件内容。

连接器本地产生的错误码：`access.denied`(403)、`auth.login_required`(401)、`auth.token_invalid`(401)、`connector.credential_invalid`(401)、`connector.conflict`(409)、`version.unsupported`(422)、`ingest.empty_files`(422)、`ingest.invalid_snapshot`(422)、`ingest.hash_mismatch`(422)、`ingest.classification_change`(422)、`ingest.unsupported_classification`(422)、`validation.failed`(422)、`ticket.invalid`(401)、`service.unavailable`(503)、`internal.error`(500)、`resource.not_found`(404，未知路径/方法)。

本地 MCP 端点另使用 `mcp.method_not_allowed`(405，带 `Allow: POST`)、`mcp.not_acceptable`(406)、`mcp.request_too_large`(413)、`mcp.unsupported_media_type`(415)；非 loopback、`Host` 存在但为空/非法/不在白名单与 `Origin` 复用 `access.denied`(403)；`Host` 缺失/重复等 HTTP/1.1 畸形请求由 Go HTTP 服务器在进入 handler 前直接以 `400` 拒绝（可能无 problem body，属于标准库协议层行为，请求仍被拒绝）；PAT 缺失/错误复用 `auth.login_required`/`auth.token_invalid`(401)，PAT 文件缺失/不可用复用 `service.unavailable`(503)。MCP 工具错误为 HTTP `200` + `isError:true`，使用 `mcp.invalid_arguments`、`mcp.center_unreachable`、`mcp.center_invalid_response`、`mcp.internal_error` 或透传的中心错误码；完整定义见 [spec/mcp/errors.json](../spec/mcp/errors.json)。

### 4.6 本地 MCP（`http://127.0.0.1:<mcp_listen_port>/mcp`）

- **端点与本地限制**：独立明文 HTTP 回环端口 `127.0.0.1:<mcp_listen_port>`（无 TLS/CA、不绑定 `0.0.0.0`、不随 `listen_host` 改变）；路径精确为 `/mcp`，方法仅 `POST`。处理顺序（`Host` 缺失/重复等 HTTP/1.1 畸形请求在进入 handler 前即由 Go HTTP 服务器以 `400` 拒绝）：路径 → 直接对端 loopback（`127.0.0.1`、`::1`、`::ffff:127.0.0.1`）→ `Host` 白名单（`127.0.0.1:<mcp_port>`、`localhost:<mcp_port>`、`[::1]:<mcp_port>`，大小写不敏感、端口精确；存在但为空/非法/不在白名单 → `403 access.denied`）→ 方法 → `Origin` → 媒体类型/Accept/Encoding → 大小 → `Authorization` 格式 → PAT 文件 → PAT 比较 → 请求体/JSON-RPC → 协议版本 → 分发。非 loopback、`Host` 存在但为空/非法/不在白名单与任意带 `Origin` 的请求返回 `403 access.denied`；`Host` 缺失/重复由协议层 `400` 拒绝（可能无 problem body，安全边界不变：只有白名单 `Host` 可达）；非 `POST` 返回 `405 mcp.method_not_allowed` + `Allow: POST`；`/mcp/` 等其他路径返回 `404`。不信任转发头，不返回 CORS 头；连接器 HTTPS 端口的 `/mcp` 返回 `404 resource.not_found`，MCP 端口不提供 `/v1/*`、`/health` 或 CORS。
- **认证**：每个 `/mcp` 请求（含 `initialize`、`tools/list`、通知）必须带 `Authorization: Bearer <PAT>`，PAT 即 `<data>/secrets/pat.txt` 中数据源账户 PAT（`<data>` 为 `connector.json` 所在目录；PAT 文件跟随符号链接，最终目标须为可读普通文件），每请求读取、常量时间比较；缺失/空白 `Authorization` 返回 `401 auth.login_required`，非 Bearer/格式错误或与 PAT 不匹配返回 `401 auth.token_invalid`（均带 `WWW-Authenticate: Bearer realm="feedstock-mcp"`）；PAT 文件缺失/不可读/为空/格式非法返回 `503 service.unavailable`。端点不调用中心 `/auth/me`；PAT 过期/撤销/禁用由工具调用中心时由中心裁决。
- **协议**：无状态 Streamable HTTP，仅返回单个 JSON 对象（无会话、无 SSE、无服务端请求/通知）；支持 `2025-11-25`（默认）与 `2025-06-18`，不支持 `2026-07-28`；非 `initialize` 请求必须带受支持的 `MCP-Protocol-Version`；`Content-Type: application/json`、`Accept` 需接受 `application/json`、请求体 ≤ 1 MiB；响应带 `X-Request-Id` 与 `Cache-Control: no-store`。`X-Request-Id` 沿用连接器规则：合法客户端值回显，否则生成 `req_<32 位十六进制>`；工具调用与中心请求共用该 ID，中心 problem/响应头返回合法 ID 时以中心值为准作为工具结果 `request_id`（传输响应头保持传输 ID）。连接器到中心的单次请求总超时为 15 秒（含响应读取）；客户端断开连接时取消进行中的中心请求。
- **工具**：`tools/list` 固定顺序返回 `feedstock_search_projects`、`feedstock_get_project`、`feedstock_request_access`、`feedstock_get_ingest_guide`、`feedstock_get_ingest_work_root`（5 工具；无下载工具、无治理写工具）。前三个中心工具以连接器 PAT 调用中心 `POST /api/v1/search`、`POST /api/v1/projects/detail`、`POST /api/v1/auth/me` + `POST /api/v1/grants/create`，不复制权限/审批/检索逻辑；后两个本地只读工具不调用中心：guide 返回唯一 agent 指南原始 Markdown（`src/internal/agentguide/guide.md`，与 `feedstock-connector-agent guide` 同一文本，无 `structuredContent`/`outputSchema`/`schema_version`/`request_id`），root 返回 `{"work_root":"<宿主数据目录>"}`（`content[0].text` 紧凑 JSON + 同对象 `structuredContent`，无 `schema_version`/`request_id`）。工作根解析：`FEEDSTOCK_CONNECTOR_WORK_ROOT` 非空时校验为绝对路径、无控制字符且清理后不得恰为 `/data`，非法时不回退数据目录而直接不可用；否则 MCP 数据目录清理后非 `/data` → 该数据目录；容器 `/data` 且无 env → 工具错误 `mcp.work_root_unavailable`（任何来源清理后恰为 `/data` 均不返回；`/data/other` 允许）。`initialize.serverInfo.name` 为 `feedstock_mcp`，`version` 跟随连接器应用版本（发布版本中的 `<应用版本>`）；`instructions` 强调 feedstock 数据接入（guide → work root → 宿主机 `feedstock-connector-agent` 的 `guide`/`validate`/`ingest`；下载用 agent CLI `download`；保留检索与访问申请说明），不含当前实例 PAT、CA、`ca trust`、配置/secrets 路径或旧下载命令。
- **错误与日志**：工具失败为 HTTP `200` + `isError:true`、`content[0].text` 为 `{code, message, request_id}`（不含 `structuredContent`）；本地只读工具错误同样格式，工作根不可用返回 `mcp.work_root_unavailable`（固定安全消息 `The ingest work root is unavailable for this instance.`）。协议层错误使用 JSON-RPC error（`-32700`/`-32600`/`-32601`/`-32602`/`-32603`）。MCP 日志进入连接器日志，仅记录安全元数据，不记录 PAT、查询词、用途、请求/响应体、原文、工作根路径或 `connector_url`。
- **配置与下载**：`feedstock-connector mcp config --client` 离线输出可直接粘贴到本机 MCP 客户端的完整 JSON（顶层 `mcpServers`，`feedstock_mcp` 仅 `url`（`http://127.0.0.1:<mcp_port>/mcp`）/`headers`，无 `type`、无 CA 字段）；`--json` 输出完整诊断字段（URL、Authorization（PAT）、`ca_file`/`ca_fingerprint`、数据目录、`download_command`（新 agent CLI 命令）、`mcpServers` 与 `instructions`），用于诊断/自动化，其中 CA 字段供 agent CLI HTTPS 与手动 CA 信任，不用于 MCP；`mcp config`/`ca` 属运维配置面，按设计可输出 PAT/CA，与 agent 工具结果/MCP 结果的自身凭据边界不同。人读输出含可粘贴示例、`--client` 与 `ca trust` 提示（见 §6.4）。下载由宿主机 agent CLI `feedstock-connector-agent --work-root <数据目录> download` 完成（见 §6.6）。完整契约与示例见 [spec/mcp/README.md](../spec/mcp/README.md) 与 [docs/mcp.md](mcp.md)。

## 5. 中心错误映射

中心返回非 2xx 时：

1. 若响应体是合法 problem（`code` 匹配 `^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`），连接器透传：`code`、HTTP 状态码（中心 HTTP 状态为 400..599 时用它；否则用中心体中的 `status`，再否则 503）、`title`（中心非空则保留，否则按 code 生成）、`detail`、`errors`（清洗：仅保留非空 `field`/`message`，限制数量/长度）。`type` 重新生成为 `urn:feedstock:error:<code>`；`request_id`/`instance` 始终用连接器自己的请求 ID。因此中心 `409 connector.conflict`、`422 ingest.hash_mismatch`/`ingest.classification_change`/`ingest.unsupported_classification`/`ingest.invalid_snapshot`、`401 auth.token_invalid`/`auth.token_expired`、`403 access.denied`、`503 service.unavailable`、`409 ticket.used`、`401 ticket.expired`/`ticket.invalid`、`401 connector.credential_invalid` 等均保持语义。
2. 若中心响应不是合法 problem（非 JSON、缺 code、未知形状）：按 HTTP 状态回退：
   - 400 → `validation.failed`(400)；422 → `validation.failed`(422)；403 → `access.denied`(403)；404 → `resource.not_found`(404)；409 → 接入 `connector.conflict`(409) / 核销 `ticket.used`(409)；401 → 接入 `auth.token_invalid`(401) / 核销 `ticket.invalid`(401)；其余（含 5xx、418 等）→ `service.unavailable`(503)。
3. 中心不可达（连接失败、TLS、超时、响应过大）：`503 service.unavailable`。
4. 中心 2xx 但响应体不符合 `ingest-result.json`/`ticket-redemption.json`，或接入返回的 `snapshot_hash` 与本地计算值不同、核销返回的 `file_id` 与请求不同：`503 service.unavailable`，不切换 `current`、不返回数据。
5. 失败的接入不会留下指向不完整快照的 `current`；错误 detail 不包含原文本地路径、请求体、凭据或 ticket。

## 6. 入口、全局 CLI、实例控制与 agent CLI

### 6.1 服务进程

```sh
feedstock-connector serve --config /path/to/connector.json
```

- 启动顺序：读取并校验配置 → 读取 TLS/CA → `storage.init`（清理 `tmp/`、恢复 `pending`）→ 打开 HTTPS 监听 → 打开本地 MCP HTTP 回环监听 → 立即心跳并启动周期心跳 → 输出 `connector listening` JSON 日志。
- `SIGINT`/`SIGTERM`：停止心跳、关闭两个监听（含存活连接），输出 `connector stopped`，退出码 0。
- 日志：stdout 上的 JSON lines（`time`、`level`、`msg`，请求完成日志另含 `request_id`、`method`、`path`（仅 pathname，不含查询串）、`status`、`duration_ms`，错误响应另含 `code`）。不记录 Authorization、cookie、请求体、响应体、文件内容、凭据、ticket 或本地绝对路径。启动/恢复/心跳失败只记元数据。
- 参数：`--config <path>`；`--help`/`-h`；`--version`/`-V`；错误参数退出码 2；启动失败退出码 1（JSON 错误日志，不含凭据）。
- 容器镜像入口直接为 `/app/bin/feedstock-connector`，Compose 以 `serve --config /data/connector.json` 启动；Linux 独立包由 `connector.sh start` 后台启动同一 `serve` 进程；Windows 由托盘/控制入口启动 `app\bin\feedstock-connector.exe serve --config <InstallDir>\data\connector.json`。`stop`/`restart` 均不删除 `data/`。

### 6.2 二进制入口、健康探测与命令面

- **交付二进制**：`feedstock-connector`（服务、setup、health、全局 CLI、实例控制、`mcp config`/`ca`）与 `feedstock-connector-agent`（宿主机 agent CLI：`guide`/`validate`/`ingest`/`download`）；Linux 包根直接放置两个无后缀可执行文件，Windows 包 `bin\` 放置两个 `.exe`。安装后位于 `<安装目录>/app/bin/`（Windows 为 `app\bin\`）；agent CLI 同时安装到全局 CLI 同目录并加入 PATH。
- **健康探测**：
  ```sh
  feedstock-connector health --config <path> [--json] [--timeout 3s]
  ```
  读取并校验配置，按 `listen_host`（通配地址归一为回环）与 `listen_port` 探测 HTTPS 端口，并探测 `127.0.0.1:<mcp_listen_port>`；两端口均可连接时退出 0 并输出 `ok`（`--json`：`{"status":"ok","listen_port":N,"mcp_listen_port":M}`）；任一不可达时退出 1（`--json`：`{"status":"unavailable","check":"https|mcp"}`，人读输出到 stderr）；用法或配置错误退出 2。`health` 不访问中心、不校验 PAT、不写审计。容器 Compose healthcheck 使用镜像内 `/app/bin/feedstock-connector health --config /data/connector.json`；控制入口的 `start`/`restart` 以容器健康状态（`healthy`/`running`）、独立包 HTTPS/MCP 端口探测和 Windows 进程状态判断就绪；安装器通过控制入口或同一探测逻辑等待服务就绪。
- **安装前直接运行**：未安装布局下可用 `feedstock-connector serve --config <path>`、`feedstock-connector health --config <path>`；`setup` 在引导模式下运行（`FEEDSTOCK_CONNECTOR_BOOTSTRAP=1 feedstock-connector setup --install-dir <data> --listen-port <端口> [--mcp-port <端口>] ...`），安装器与容器一次性 `setup` 使用该模式传入布局参数；普通模式 `setup` 由实例控制入口管理布局参数并拒绝 `--install-dir`/`--config`/`--secrets-dir`/`--storage-dir`/`--listen-port`。未安装/演示式数据目录（含 `connector.json` 与 `secrets/pat.txt`）可直接作为 `--work-root` 交给 agent CLI，无需安装实例或指针（见 §6.6）。
- **安装后入口**：全局 CLI `feedstock-connector` 与实例控制入口（Linux `<安装目录>/connector.sh`、Windows `<InstallDir>\connector.cmd`/`.ps1`）。Linux 控制入口是薄 shell 包装：设置 `FEEDSTOCK_CONNECTOR_CONTROL_ENTRY=1` 与安装目录后 `exec "$DIR/app/bin/feedstock-connector" "$@"`；Windows `connector.cmd`/`.ps1` 转发到 `app\bin\feedstock-connector.exe`。安装后日常管理使用全局 CLI，排障时可直接调用控制入口或 `app/bin` 二进制。
- **退出码**：`0` 成功（含帮助/版本；`status` 在有效安装但进程未运行或 `online` 为 `false`/`unknown` 时也退出 0）；`1` 运行/中心/证书/签发/下载/校验错误；`2` 用法、实例校验、配置或非交互输入错误；`130` 交互中断（`setup`）。`setup` 的系统信任安装失败不改变退出码，只在摘要中如实提示。

### 6.3 全局 CLI `feedstock-connector`

安装器把全局 CLI 安装到 PATH，供用户在任意目录管理当前实例：

| 命令 | 说明 |
| --- | --- |
| `status [--json]` | 当前实例的安装信息、本地进程/容器状态与中心在线状态 |
| `info [--json]` | 当前实例基本信息（版本、路径、控制入口、MCP 地址） |
| `setup [setup 参数...]` | 运行或重新配置当前实例（参数透传给实例控制入口） |
| `start` | 启动当前实例（不删除数据） |
| `stop` | 停止当前实例（保留 `data/`） |
| `restart` | 重启当前实例（保留 `data/`） |
| `mcp config [--client\|--json]` | 离线输出本地 MCP 配置（`--client` 可直接粘贴到本机客户端且无 `type`；`--json` 为完整诊断字段；含敏感 PAT） |
| `ca download [--out <文件>] [--force] [--json]` | 导出部署 CA 到本机文件（默认当前目录 `feedstock-deployment-ca.crt`；不修改系统信任/实例 CA；不要求连接器运行） |
| `ca trust [--yes] [--json]` | 检查并安装部署 CA 到系统受信任根证书存储（已信任不提示；未信任交互确认默认是或 `--yes`；不要求连接器运行） |
| `logs [--lines N] [-f]` | 查看当前实例日志 |
| `use <安装目录>` | 校验安装目录并设为当前实例（原子更新当前实例指针） |
| `uninstall [--purge-data] [--yes]` | 卸载当前实例（默认保留 `data/`） |
| `help [命令]` | 显示总帮助或指定命令帮助 |
| `--version` | 显示版本（可用 `--home` 选择实例；拒绝未知参数/多余命令参数） |

- 帮助与版本：无参数显示总帮助；`--help`/`-h`/`help`/`help <命令>`/`<命令> --help`/`-h` 与 `--version` 退出码 0。帮助为中文，包含常用示例与 `--home`/`--json` 说明；每个子命令都有独立帮助。`--version` 可配合 `--home <目录>`/`--home=<目录>`（任意顺序）输出所选实例版本，但拒绝未知参数与多余命令参数（如 `--version --bogus`、`--version extra` 退出 2）。未知命令、非法参数、实例校验失败退出码 2；命令退出码由实例控制入口/agent CLI 透传。
- 全局参数：`--home <安装目录>`（也支持 `--home=<安装目录>`）与 `--json` 可写在命令前或后；`--home` 只临时选择实例、不修改当前实例指针；`--` 之后参数原样透传（用于 `setup`；全局参数扫描遇 `--` 即停止，`setup` 消费首个 `--` 后转发给 setup 实现，`setup -- --help` 显示 setup 帮助）；`--json` 仅 `status`/`info`/`mcp config`/`ca` 支持（`mcp` 仅 `config` 子命令），其他命令传 `--json` 退出 2；`status`/`info`/`mcp config`/`ca --json` 时 stdout 只输出 JSON；`mcp config --client` 时 stdout 只输出可直接粘贴的完整 JSON（`--client` 与 `--json` 互斥，同时使用退出 2 且 stdout 为空）；`help <命令>` 不解析全局参数。
- 实例选择顺序：`--home` > 环境变量 `FEEDSTOCK_CONNECTOR_HOME` > 当前实例指针 > 默认安装目录。默认安装目录：Linux `$HOME/.local/share/feedstock-connector`，Windows `%LOCALAPPDATA%\feedstock-connector`。`--home` 与环境变量只临时选择，不写指针。
- 当前实例指针：Linux `${XDG_CONFIG_HOME:-$HOME/.config}/feedstock-connector/current`（目录 `0700`、文件 `0600`、属主为当前用户），Windows `%LOCALAPPDATA%\feedstock-connector\current`（UTF-8 无 BOM、当前用户 ACL）。内容为单行绝对安装目录；Linux 读取时校验权限/属主、拒绝符号链接、相对路径、多行、空内容、NUL/控制字符与非规范路径；Windows 校验重解析点、相对路径、多行、NUL 与非规范路径。`use <安装目录>` 校验目标后原子更新指针；安装/升级也自动更新指针；只有当前指针指向被卸载实例时卸载才清除指针。
- 实例合法性：`install.env` 存在、`INSTALL_FORMAT=1`、`INSTALL_KIND` 为 `container|standalone|windows`、`INSTALL_DIR` 与当前目录一致、对应平台实例控制入口存在（Linux `<安装目录>/connector.sh`、Windows `<InstallDir>\connector.cmd`）。不合法的目录或指针退出 2 并给出下一步；缺少 `INSTALL_KIND` 的安装目录按不合法处理，需重新安装/升级。
- 全局 CLI 只负责选择实例与转发：`status`/`info`/`setup`/`start`/`stop`/`restart`/`logs`/`mcp config`/`ca`/`use`/`uninstall` 调用同一 Go 实现的实例逻辑；不含 `ingest`/`download`（数据接入/下载使用宿主机 `feedstock-connector-agent --work-root <数据目录>`，不读取全局 CLI 指针或 `--home`）；`--home` 不传给控制入口；`--json` 仅追加到 `status`/`info`/`mcp config`/`ca` 命令后；`mcp config --client` 的 `--client` 作为命令参数原样转发（不是全局参数）。全局 CLI 不读取请求文件、配置或 PAT（`mcp config` 的配置/PAT 读取由实例逻辑完成）。`ca` 子命令在全局 CLI 先做参数校验（子命令/`--out`/`--force`/`--yes`），再按实例执行。`help mcp`/`mcp config --help` 与 `help ca`/`ca --help` 提供中文用法与示例。

**安装位置、PATH 与冲突（Linux）**

- root 默认 `/usr/local/bin/feedstock-connector`；普通用户默认 `$HOME/.local/bin/feedstock-connector`；`--cli-dir <目录>` 覆盖（必须为绝对路径；存在时必须是目录）。安装器直接安装 Go 二进制（`0755`），同目录放置 `feedstock-connector-agent`；升级/卸载清理旧 `feedstock-connector-download`/`feedstock-connector-ingest` 残留。
- 目标不存在，或目标为本项目已安装的 CLI（旧版本项目 marker 脚本，或可识别为本项目二进制的可执行文件）→ 安装/更新；目标为其他程序的文件 → 交互询问“清空并替换 / 取消并改用 `--cli-dir`”（默认取消），非交互拒绝并提示 `--cli-dir` 或 `--force-cli`；`--force-cli` 显式覆盖；目标为目录时拒绝；符号链接按未知文件处理，`--force-cli` 只替换链接本身、不写穿目标。不会静默覆盖未知文件。
- 安装后检测 CLI 目录是否在当前 `PATH`；不在时只打印 `export PATH=...` 与写入 `~/.bashrc`/`~/.profile` 的配置示例，不自动修改 profile。
- 升级时若未传 `--cli-dir`，安装器沿用 `install.env` 中记录的 `GLOBAL_CLI_PATH` 所在目录，保持 CLI 位置稳定；显式改变 `--cli-dir` 时新位置被更新，原位置由本项目安装的 CLI 不会自动删除。

**安装位置、PATH 与冲突（Windows）**

- 优先选择已存在、可写且位于 HKCU 用户 `Path` 的目录，首选 `%LOCALAPPDATA%\Microsoft\WindowsApps`；找不到时回退创建 `<InstallDir>\bin`，把该目录追加到 HKCU `Path`（保留 `REG_EXPAND_SZ`/`REG_SZ` 类型、原值、顺序与空项，不使用 `setx`），并提示重新打开终端。`-CliDir <目录>` 覆盖。
- 命令文件为 `<cli-dir>\feedstock-connector.cmd` 与配套 `<cli-dir>\feedstock-connector-cli.ps1`（`.cmd` 为 ASCII + CRLF，`.ps1` 为 UTF-8 BOM + CRLF），薄转发到同目录 `feedstock-connector-cli.exe`（Go 主二进制副本）；同目录放置两个 agent `.exe`。`rem feedstock-connector-managed: v1` / `# feedstock-connector-managed: v1` 标记用于旧版脚本所有权判断；可识别为本项目二进制的 helper 同样视为本项目文件。
- 冲突处理与 Linux 一致：本项目文件自动更新；其他同名文件交互询问（默认取消），非交互拒绝并提示 `-CliDir` 或 `-ForceCli`；`-ForceCli` 显式覆盖；目录一律拒绝；重解析点按未知文件处理。

### 6.4 实例控制入口

所有安装形态都提供实例控制入口：Linux 为 `<安装目录>/connector.sh`，Windows 为 `<InstallDir>\connector.cmd`（转发到同目录 `connector.ps1`）。全局 CLI 与用户直接调用都使用同一命令面；数据接入与下载不在该命令面中，使用宿主机 agent CLI（见 §6.6）：

| 命令 | 说明 |
| --- | --- |
| `status [--json]` | 安装信息、本地进程/容器状态与中心在线状态（JSON 见下） |
| `info [--json]` | 安装摘要（JSON 见下） |
| `start [--timeout <秒>]` | 启动并等待就绪；不删除数据 |
| `stop` | 停止服务/容器/托盘与连接器；保留 `data/` |
| `restart [--timeout <秒>]` | 停止后重新启动；保留 `data/` |
| `logs [--lines <N>] [-f]` | 查看日志（默认 100 行；`-f` 跟随） |
| `setup [setup 参数...]` | 配置/重新配置连接器，参数透传 |
| `mcp config [--client\|--json]` | 离线输出本地 MCP 配置（`--client` 可直接粘贴；不要求连接器/中心/Docker 在线） |
| `ca download [--out <文件>] [--force] [--json]` | 在宿主侧导出部署 CA 到本机文件（不进入容器、不要求连接器运行；优先本地 CA，缺失时从中心获取并校验 TLS/指纹） |
| `ca trust [--yes] [--json]` | 在宿主侧检查并安装部署 CA 到系统信任（不进入容器；已信任不提示；未信任交互确认默认是或 `--yes`） |
| `uninstall [--purge-data] [--yes]` | 卸载当前实例（默认保留 `data/`） |
| `help [命令]` | 显示帮助 |

各形态差异：

- **容器**：`start` = `docker compose up -d` 并等待容器健康（默认 60s，读取 Compose healthcheck/容器状态）；`stop` = `compose down --remove-orphans`（从不传 `--volumes`）；`restart` = 停后启；`logs` = `compose logs --no-color --tail N [-f] connector`；`setup` = 停服 → 一次性容器 `setup --install-dir /data --listen-port <端口> --no-install-system-ca`（引导模式）→ 启动并等待健康 → 宿主侧系统信任处理（`--install-system-ca`/`--no-install-system-ca` 映射为宿主信任请求并剥离，默认检查/确认/安装）；`ca download`/`ca trust` 在宿主侧执行（不调用 Docker）；`mcp config` 离线读取安装目录与 `data/`，不调用 Docker/不启动容器。`info` 直接读取宿主安装目录与 `data/connector.json`，不调用 Docker、不启动容器；`status` 直接读取宿主配置/PAT/CA、查询 Docker 容器状态并查询中心在线状态，不启动一次性容器。Docker 或镜像不可用时 `status --json` 仍输出固定字段（`process_state` 取可得状态或 `unknown`、`online:"unknown"`，退出 0；字段值按 JSON 规则转义引号、反斜杠与控制字符），人类输出说明原因并给出下一步。容器 Compose 为 `connector` 服务注入 `FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}`，使 MCP `feedstock_get_ingest_work_root` 返回宿主数据目录而非 `/data`。
- **Linux 独立包**：`start` 后台运行 `app/bin/feedstock-connector serve --config data/connector.json`，pid 写 `.run/connector.pid`，stdout/stderr 追加到 `logs/connector.out.log`/`logs/connector.err.log`，等待配置的 HTTPS 端口与 MCP HTTP 回环端口可连接（默认 30s）；`stop` 先 `SIGTERM` 后必要时 `SIGKILL` 并清理 pid，停止前按 pid + 命令行核对归属（包含本实例配置路径）；`restart` 停后启；`logs` tail 两个日志文件；`setup` 停服 → 运行 setup 实现（数据目录固定为 `<安装目录>/data`；直接 setup 负责系统信任检查/确认/安装，支持 `--install-system-ca`/`--no-install-system-ca`）→ 仅当原先在运行才自动重启；`ca download`/`ca trust` 在宿主侧由同一 Go 实现执行（`ca` 不依赖外部 helper 脚本）；`mcp config` 离线读取安装目录。不注册 systemd。
- **Windows**：`start`/`stop`/`restart` 复用托盘应用与 `logs\connector.pid`/`logs\tray.pid`；停止 pid 文件指向的进程前按 CIM 命令行核对归属（connector：`feedstock-connector.exe` + `serve` + 本安装 `data\connector.json`；兼容迁移期旧 Node 进程；tray：`powershell.exe` + 本安装 tray 脚本/`InstallDir`），不匹配时只清理陈旧 pid 文件、不杀进程，CIM 不可用时保守不杀；`logs` 读取 `logs\connector.out.log`/`.err.log`；`setup` 由安装器以引导模式调用 `app\bin\feedstock-connector.exe setup --install-dir <InstallDir>\data`（`-Reconfigure` 同）；控制入口 `connector.cmd setup` 以实例模式运行，沿用已有数据目录并拒绝布局参数；`ca download`/`ca trust` 在宿主执行（`CurrentUser\Root`/管理员 `LocalMachine\Root`，失败/拒绝/EOF 给出手工命令；中心获取的 CA 保存到 `<data>\deployment-ca.crt` 稳定路径；`ca trust` 更新 `install.env` 的 `CA_TRUST_STATE`/`CA_TRUST_STORE`）；`mcp config` 离线读取安装目录；`uninstall` 委托 `uninstall-connector-windows.ps1 -InstallDir <InstallDir> [-PurgeData] [-Yes]`。不注册 Windows Service。数据接入/下载使用同目录 `app\bin\feedstock-connector-agent.exe` 或 PATH 中的 `feedstock-connector-agent.exe`，以 `--work-root <InstallDir>\data` 选择本实例。

公共约束：

- `stop`/`restart` 不删除 `data/`；卸载交互模式会询问是否清除数据（默认保留），非交互需 `--purge-data --yes`，或手动删除。
- `setup` 参数约束：`--install-dir`、`--config`、`--secrets-dir`、`--storage-dir`、`--listen-port` 由入口管理并拒绝（退出 2）；容器形态下 `--install-system-ca`/`--no-install-system-ca` 映射为宿主侧系统信任请求（不传入容器 setup；容器 setup 始终收到 `--no-install-system-ca`）；独立包直接 setup 自行处理系统信任；未传 `--non-interactive` 且无 TTY 时退出 2 并给出 `--non-interactive` 示例。
- `ca` 命令约束：要求实例已完成 setup（`connector.json` 存在），不要求连接器/托盘/Docker/中心在线（本地 CA 存在时离线可用，缺失时需中心可达且 TLS 可校验）；不提供 `ca status`；不恢复 Web `/system/ca`；不修改实例 CA 或连接器配置。`ca download`/`ca trust` 的 JSON 字段、运行时行为与退出码见 §6.4 下文与 [connector-setup.md](connector-setup.md) 第 5.5 节。
- 全局 CLI 的 `start`/`stop`/`restart` 不接受额外参数；直接调用实例控制入口时 `start`/`restart` 支持 `--timeout <秒>` 扩展。

**`ca download` / `ca trust`**

- 来源：优先 `<data>/secrets/ca.crt`；缺失时从实例配置中心 `GET /api/v1/ca` 获取，并用实例 CA（`ca_cert_file`）或系统信任校验 TLS；响应头 `X-Feedstock-CA-SHA256` 必须存在且与响应体首张证书 SHA-256 一致，响应体含私钥标记/无效证书时拒绝。本地 CA 存在时离线可用。
- `ca download [--out <文件>] [--force] [--json]`：默认当前目录 `feedstock-deployment-ca.crt`；`--out` 为精确路径、父目录自动创建；目标已存在默认失败（退出 1），`--force` 原子替换（符号链接只替换链接本身，不写穿）；拒绝覆盖实例 CA；只写本机文件，不修改系统信任与实例 CA。`--json` 输出 `ca_file`（绝对路径）、`sha256`（证书 SHA-256 指纹）、`source`（`instance`/`center`）、`bytes`。
- `ca trust [--yes] [--json]`：先检查系统是否已信任（Linux 支持 Debian/Ubuntu、RHEL/Fedora、SUSE、Arch、Alpine，锚文件 `feedstock-connector-ca.crt`；Windows 检查 `CurrentUser\Root`/`LocalMachine\Root`）；已信任输出 `already_trusted` 退出 0（不提示、不修改）。未信任时交互确认（默认是，空回车=是）；EOF/读取失败按取消处理（退出 1，不安装）；`--yes` 跳过确认；标准输入非 TTY 且未传 `--yes` 时不等待输入，退出 2 并提示加 `--yes`；`--yes` 下 Linux 非 root 以 `sudo -n` 尝试，失败给出手工命令并退出 1；交互 TTY 允许 `sudo` 提示密码；Windows 普通用户 `certutil -user -addstore Root`（管理员 `certutil -addstore Root`）；安装后复检。从中心获取 CA 时保存稳定副本到 `<data>/deployment-ca.crt`（不覆盖 `secrets/ca.crt`），失败/拒绝/非 TTY 的 `manual_command` 与 `ca_file` 指向该持久路径，退出后仍可使用。`--json` 输出 `ca_file`（本次使用的 CA 文件绝对路径；本地优先；中心获取时为中心 CA 的稳定副本 `<data>/deployment-ca.crt`）、`ca_fingerprint`、`platform`（`linux`/`windows`）、`trusted`（布尔）、`action`（`already_trusted`/`installed`/`failed`）、`store`、`manual_command`（失败时为命令，否则 `null`）、`message`。
- 退出码：`0` 导出成功/已信任/安装并复检成功；`1` 导出目标已存在（未加 `--force`）、目标不可写，或安装/复检失败（含交互拒绝）；`2` 用法错误、实例未配置、CA 不可用（本地与中心均不可用）、非 TTY 未加 `--yes`。`ca trust` 在成功或失败后都会在 `install.env` 记录 `CA_TRUST_STATE`/`CA_TRUST_STORE`（与安装器一致；Windows 同样更新）。
- 不提供 `ca status`；不打印 PAT、凭据、私钥或证书内容；容器形态由宿主控制入口执行，不进入容器。

**`status --json` / `info --json`**

`status --json` 固定 8 个字段，按序输出且不含秘密：

```json
{
  "install_kind": "container|standalone|windows",
  "install_dir": "...",
  "config_path": "...",
  "pat_file": "...",
  "center_url": "...",
  "process_state": "running|stopped|unknown",
  "online": true,
  "control_entry": "..."
}
```

- `process_state` 为本机进程/容器状态：独立包检查 pid 文件并用 `/proc/<pid>/cmdline` 核对本实例配置路径与连接器命令归属，防 PID 复用；容器检查 `compose ps`/`docker inspect`；Windows 检查 pid 与进程命令行；无法判断时为 `unknown`。
- `online` 为 `true | false | "unknown"`：仅当使用安装目录中的 `connector_id`、`center_url`、`ca_cert_file`（存在则作为信任锚；缺失用系统信任库，不禁用 TLS 校验）与 PAT 调用中心 `POST /api/v1/connectors/detail?connector_id=...` 返回 200 且 `online` 为布尔时得到 `true`/`false`；PAT 缺失/无效、CA 读取失败、401/403/404/5xx、超时、TLS/连接失败或畸形响应一律为 `"unknown"`，不使 `status` 失败，也不输出错误详情。
- 安装信息读取失败（`install.env` 缺失/非法、控制入口缺失、`data/connector.json` 缺失/非法）→ 退出 2、不输出 JSON，stderr 为中文错误与下一步（如 `feedstock-connector setup` / 重新安装）；PAT 缺失仍输出合法 JSON（`online:"unknown"`）。
- `info --json` 固定 9 个字段：`install_format`（`1`）、`install_kind`、`install_dir`、`config_path`、`pat_file`、`center_url`、`control_entry`、`source_version`（缺省回退配置的 `software_version`，再回退 `unknown`）、`mcp_url`（`http://127.0.0.1:<mcp_port>/mcp`；配置不可用或端口无法推导时为 `null`）；`status --json` 保持固定 8 字段不变；不查询中心。
- 人类可读的 `status`/`info` 输出为中文，包含安装信息、进程/在线状态与按原因定制的下一步（`feedstock-connector start`、`logs --lines 100`、`setup`、`status` 等）；不打印 PAT、连接器凭据、私钥或证书内容。有效安装且进程未运行或在线为 `false`/`unknown` 时 `status` 仍退出 0；用法错误或安装不完整退出 2。

**`mcp config`**

- `mcp config --client` 离线读取 `install.env`、`connector.json`、`data/secrets/pat.txt` 与 CA（容器形态不启动 Docker、不访问中心），stdout 只输出可直接粘贴到本机 MCP 客户端的完整 JSON：顶层 `mcpServers`，服务 `feedstock_mcp` 只含 `url`（`http://127.0.0.1:<mcp_port>/mcp`）与 `headers`（`headers.Authorization`），默认不输出 `type`、无 CA 字段。`--client` 与 `--json` 互斥（同时使用退出 2、stdout 为空）。
- `mcp config --json` 输出完整诊断字段：`transport`、`url`（`http://127.0.0.1:<mcp_port>/mcp`）、`headers`（`Authorization: Bearer <PAT>`）、`ca_file`、`ca_fingerprint`、`data_dir`、`download_command`（`feedstock-connector-agent --work-root <data> download --project-id <uuid> --file-id <uuid> --out <path>`）、`mcpServers`（与 `--client` 同构，无 `type`）与 `instructions`；用于诊断/自动化，不保证整段可直接粘贴。MCP 端口取配置 `mcp_listen_port`，未配置时按 `listen_port + 1` 推导（`listen_port` 取配置值 > `install.env` 的 `CONNECTOR_PORT` > 默认 9044；Linux 默认 MCP 9045，Windows 默认 9046）；配置的 `mcp_listen_port` 非法或等于 `listen_port` 时退出 2。CA 字段保留供 agent CLI HTTPS 调用与手动 CA 信任（`feedstock-connector ca trust`），不用于 MCP；容器形态把 `/data` 映射为宿主数据目录，`ca_file` 为宿主路径（系统信任模式或不可用时 `null`），`ca_fingerprint` 为首张证书 DER 的 SHA-256。
- `mcp config` 是运维配置面，输出可含 PAT 明文/CA 诊断信息；MCP 工具结果、指南正文与 `initialize.instructions` 不含这些自身凭据信息。人读输出包含 MCP 地址与端口、Host 白名单提示、Authorization、CA、数据目录、下载命令、可直接粘贴的 `mcpServers` 示例与 `mcp config --client`/`ca trust` 提示。PAT 缺失/不可读/为空或未 setup 退出 2 并提示先完成 `feedstock-connector setup`；PAT 过期/撤销无法离线判断，仍输出配置。输出含 PAT 明文（按设计），人读与文档均提示敏感、勿写日志或仓库；完整字段与示例见 [docs/mcp.md](mcp.md) 第 3 节。

**`agent`、容器映射与 `local_disk_path`**

- `feedstock-connector-agent --work-root <数据目录>` 是唯一宿主机 agent 入口（`guide`/`validate`/`ingest`/`download`）；`guide`/`validate` 不强制 `--work-root`，`ingest`/`download` 必须提供。工作根 = 含 `connector.json` 与 `secrets/pat.txt` 的宿主数据目录：独立包/Windows 为 `<install>/data`，容器为宿主侧数据目录（容器内 `/data` 的宿主映射），演示 raw `serve` 为宿主配置目录；实例只由 `--work-root` 选择，不读取 `install.env`、当前实例指针、`FEEDSTOCK_CONNECTOR_HOME` 或环境变量凭据，无默认实例、无直跑模式。`fixture` 或未安装/演示式数据目录只要能提供 `connector.json` 与 `secrets/pat.txt`，即可作为工作根使用。
- `ingest --request <文件|->` 先解析工作根（复用连接器同一严格 `connector.json` 校验：字段白名单、UUID/凭据格式、HTTPS URL/origin、必需字段与端口规则；相对路径按工作根解析；识别容器形态），再自动运行与 `validate` 相同的 Go 离线预检；预检错误退出 1 且不创建 `.ingest-tmp`、不调用连接器；成功 stdout 输出既有 ingest result JSON。`--request -` 从 stdin 读取请求。请求文件与 `local_disk_path` 位于连接器主机；用户原始请求文件不被修改。
- **容器形态判定**：仅当配置中的 `ca_cert_file`/`tls_cert_file`/`tls_key_file`/`storage_dir` 任一为 `/data` 或 `/data/...` 时判定为容器形态（不依赖 `install.env`），把这些 `/data` 路径映射到 `<work-root>/...`（越界拒绝）；独立包/Windows/演示 raw `serve` 保持宿主路径，不映射、不复制。
- **容器 `ingest`**：宿主机解析请求中 `files[].local_disk_path`：`/data` 或 `/data/...` 保持原样（`data/` 已挂载到 `/data`）；相对路径按当前工作目录解析；其余宿主普通可读文件复制到 `<work-root>/.ingest-tmp/<任务ID>/` 下的唯一临时文件（序号前缀避免重名；符号链接解析为真实普通文件内容，悬空链接按缺失、指向目录按目录报错），并生成请求临时副本把对应 `local_disk_path` 改写为 `/data/.ingest-tmp/<任务ID>/<临时文件名>`，其余字段保持不变；随后向常驻 serve 本地 API 提交（`local_api_url`，缺省 `https://127.0.0.1:<listen_port>`）。不挂载任何宿主源文件，不使用 `--direct`，项目并发由 serve 进程内锁保证（409 `connector.conflict`）。缺失、不可读、目录、非普通文件、非规范路径（含 `.`/`..`/`//`/尾部 `/`）、控制字符或非法 JSON 在提交前报错（缺失/不可读退出 1；目录/非普通文件/非法路径/非法 JSON 退出 2）；磁盘空间不足或复制失败同样不提交。任务目录 `0700`、复制文件 `0600`；非 root 时依赖宿主用户与容器运行用户一致、不 chown，root 时按工作根目录 owner UID/GID 调整 `.ingest-tmp`、任务目录、`.owner-pid` 与复制文件归属（不读取 `install.env`）。成功/失败/中断清理任务目录；`start`/`setup` 清理超过 1 小时且无存活持有进程的陈旧 `.ingest-tmp` 残留（`.ingest-tmp` 空根目录保留）。错误均为中文并含下一步。
- **`validate` 与 `/data` 路径**：`validate` 不要求 `--work-root`；提供指向容器形态工作根的 `--work-root` 时读取该工作根 `connector.json` 识别容器形态，把 `/data`、`/data/...` 映射后核对 `content_hash`；未提供 `--work-root` 时不对 `/data` 路径做映射猜测，输出非阻断 `[INFO]` 并在 `[OK]` 中报告未离线核对（接入时会核对），仍退出 0；独立包/Windows 工作根不映射 `/data`（按宿主路径，缺失即报错）。`ingest` 始终先解析工作根再映射并核对 hash。详见 [data-governance.md](data-governance.md) 附录 A。
- **Linux 独立包 / Windows**：连接器直接在宿主上读取 `local_disk_path`（连接器主机绝对路径），不复制、不改写；`/data/...` 特例仅适用于容器形态。
- 接入请求与字段规则见 `spec/schemas/ingest-request.json`。

**`download` 与容器形态**

- `feedstock-connector-agent --work-root <数据目录> download --project-id <uuid> --file-id <uuid> --out <路径> [--force] [--json]` 要求连接器运行中；流程为项目详情校验 → 中心一次性 ticket → 直连连接器取数 → 校验 SHA-256/响应头/大小 → 原子写入目标。目标已存在且未传 `--force`、目标为目录或非普通文件时失败；`--force` 只替换目标本身、不写穿符号链接；写入使用目标目录内唯一临时文件 + `fsync` + 原子重命名，失败清理临时文件并保留旧目标（规则见 [docs/mcp.md](mcp.md) 第 7 节）。
- 容器形态由宿主机 agent CLI 直接取数并在宿主目标路径原子写入（不挂载目标目录、不创建任务临时目录、不写 `data/`、不调用 Docker）；`--json` 输出宿主目标 `path` 与 `file_id`、`project_id`、`bytes`、`sha256`、`content_hash`，人读输出中文摘要；不输出 PAT、连接器凭据或 ticket。独立包/Windows 走同一实现。

**卸载语义**

- 卸载默认保留 `data/`；交互模式先确认卸载，再询问是否同时清除数据目录（默认否；空回车保留，答否改为保留数据继续卸载）；`--purge-data` 在交互模式下仍会询问（默认否）；非交互删除数据需 `--purge-data --yes`；`--yes` 跳过交互确认；非交互未传 `--yes` 退出 2 且不做任何修改。
- 停止服务后移除：实例控制入口、`app/`、日志、`.run/`、`.docker-config`、`connector.env`、`install-info.txt`、`install.env` 与安装产生的残留目录；容器先 `compose down --remove-orphans`（不删卷）；安装目录为空时删除。
- 递归删除前校验目标均位于安装目录内；符号链接只 unlink 不跟随；`--purge-data` 在删除前校验数据目录真实路径位于安装目录内，外部数据目录会被拒绝（退出 2）且尚未开始删除。
- 全局 CLI 与 agent CLI：Linux 仅删除本项目已安装的 CLI（旧 marker 脚本或可识别为本项目二进制）与按 `--version` 确认归属的 `feedstock-connector-agent`，并清理旧 `feedstock-connector-download`/`feedstock-connector-ingest` 残留；候选路径优先 `install.env` 记录的 `GLOBAL_CLI_PATH`，缺失时探测默认位置（root `/usr/local/bin/feedstock-connector`、普通用户 `$HOME/.local/bin/feedstock-connector`）；卸载还清理 `<install>/skills`；数据目录位于安装目录内时一并清理 `<data>/.download-tmp` 与 `<data>/.ingest-tmp`，但不清理 `<data>/skills`（该目录由升级安装器清理，或在 `--purge-data` 时随数据目录一并删除）。Windows 另清理带 `rem feedstock-connector-managed: v1` marker 的 `.cmd`/`.ps1`、`feedstock-connector-cli.exe` 与按归属核对的快捷方式/注册项/agent CLI（含旧 agent 工具残留）。仅当当前指针为 `self`（指向本安装）时才删除本项目全局 CLI、agent CLI 与指针；指针为 `missing`（缺失）、`invalid`（无效）或 `other`（指向其他安装）时保守保留 CLI 与指针并提示用户确认后手动清理。
- Windows 额外移除记录在 `install.env` 的 `CLI_DIR`/`GLOBAL_CLI_HELPER`/`PATH_ENTRY_ADDED`（仅移除本安装追加的精确 PATH 项）；固定名快捷方式/注册项按目标核对，不误删其他安装。运行中脚本自删除失败时提示关闭终端后手动删除。

### 6.5 唯一 agent 接入指南

- 唯一一份精简 agent 指南源为 `src/internal/agentguide/guide.md`（Go `//go:embed` 到 `agentguide` 包）：`feedstock-connector-agent guide` 与 MCP 工具 `feedstock_get_ingest_guide` 返回同一份文本，逐字节一致；不复制到其他包或目录。
- 指南按 7 块组织（范围、前置/实例、流程、硬约束、命令、错误/停止、自身凭据边界），覆盖工作根、描述符写作、`content_hash`、`L1`/`L2`、`discoverability`、完整快照、业务凭据/敏感信息/原文样本禁入、`validate`/`ingest` 命令与错误处理；内容精简（目标 ≤ 约 100 行/8 KB），不复制完整 [data-governance.md](data-governance.md)。
- 指南不含当前实例的 PAT、CA、配置/secrets 路径、旧参数/旧二进制或运维命令；业务数据中的凭据/敏感信息仍是治理检查对象。完整人类/所有者规范见 [data-governance.md](data-governance.md)。
- 独立数据治理 SKILL 包已取消：不再有 `.agents/skills/`、`scripts/package-skills.sh` 或 `tests/connector/test-skill-package.sh`；连接器包与安装布局不含 `skills/`；升级清理曾随包安装的 `<install>/skills`、`<data>/skills` 与临时残留，卸载清理 `<install>/skills`（`<data>/skills` 不在卸载清理范围）。

### 6.6 Agent CLI（`feedstock-connector-agent`）

- `feedstock-connector-agent` 是宿主机安装的 Go 二进制（与主 CLI 同目录安装并加入 PATH；Windows 为 `feedstock-connector-agent.exe`），不依赖 Node、Docker 或 shell。命令面为 `guide`、`validate`、`ingest`、`download`、`help` 与 `--help`/`-h`、`--version`（输出 `feedstock-connector-agent <发布版本>`）；不包含任何运维命令，不提供 `--config`/`--pat`/`--pat-file`/`--home` 或环境变量凭据覆盖，也没有直跑模式或默认实例。
- `--work-root <目录>` 可写在命令前或后，支持 `--work-root=<目录>`；重复、空值或含 NUL/控制字符退出 2；`guide`/`validate` 不强制工作根（`validate` 提供时仅读取该工作根配置以识别容器形态，不读 PAT/CA、不联网），`ingest`/`download` 必须提供。工作根指向包含可读 `connector.json` 与 `secrets/pat.txt` 的宿主数据目录；存在/可读性、配置、PAT 与 CA 由 agent CLI 自行读取并校验，agent 不传、不读、不打印这些信息。
- `guide [--work-root <目录>]`：原样输出 `agentguide.Text()`（与 MCP `feedstock_get_ingest_guide` 同一份指南），退出 0；`--work-root` 只做语法校验，不读取实例。
- `validate --request <文件|-> [--work-root <目录>]`：只读离线预检（规则见 §6.4 的 `/data` 路径规则与 [data-governance.md](data-governance.md) 附录 A）；通过退出 0，校验失败退出 1，用法/读取/UTF-8/JSON 错误或提供的 `--work-root` 不可用退出 2；不调用连接器或中心。
- `ingest --work-root <目录> --request <文件|->`：必须提供工作根；先解析工作根，再运行与 `validate` 相同的预检；预检/请求错误退出 1 且不创建 `.ingest-tmp`、不调用连接器；成功 stdout 输出既有 ingest result JSON（`schema_version`/`status`/`project_id`/`snapshot_hash`）。容器形态按 §6.4 映射 `/data` 并复制宿主源文件到 `.ingest-tmp`；独立包/Windows 原样提交宿主路径。
- `download --work-root <目录> --project-id <uuid> --file-id <uuid> --out <路径> [--force] [--json]`：必须提供工作根；不做接入预检；流程为中心项目详情 → 一次性 ticket → 直连连接器取数 → SHA-256/响应头/大小校验 → 目标目录内临时文件 + `fsync` + 原子重命名；目标保护/覆盖/`--force` 不写穿符号链接/1 GiB 上限见 [docs/mcp.md](mcp.md) 第 7 节。
- 退出码：`0` 成功；`1` 运行期/网络/API/校验/完整性/目标/写入/连接器未运行失败；`2` 用法、输入、实例/配置错误（含工作根不可用、PAT/CA 不可读）。帮助与版本仅包含自身命令；不预检 `status`、不自动 `start`、不轮询 `online`；一次业务尝试失败即返回，由调用方转告用户或运维。
- **自身凭据边界**：`--help`、`guide`、`validate`/`ingest`/`download` 输出与全部错误文本不出现当前实例的 PAT、连接器凭据、CA/私钥、`connector.json`/`secrets` 路径、`install.env`、`--pat`/`--pat-file`/`--config`/`--home`、`FEEDSTOCK_PAT*`、`ca trust` 等自身凭据/配置信息；实例/配置/认证错误统一为“当前实例不可用，请交由运维处理”（可带 `request_id`）；业务校验错误保留并阻断，只提示敏感信息类别、不显示匹配内容；被拒的旧参数名不会回显。
- 示例：

  ```sh
  feedstock-connector-agent --work-root /opt/feedstock-connector/data guide
  feedstock-connector-agent --work-root /opt/feedstock-connector/data validate --request ./ingest-request.json
  feedstock-connector-agent --work-root /opt/feedstock-connector/data ingest --request ./ingest-request.json
  feedstock-connector-agent --work-root /opt/feedstock-connector/data download --project-id <uuid> --file-id <uuid> --out ./doc.bin --json
  ```

- MCP 的 `initialize.instructions`、工具描述、`mcp config --json` 的 `download_command` 与 `spec/mcp/` 均指向该 agent CLI 的 `guide`/`validate`/`ingest`/`download` 与 `--work-root`；连接器服务端不改变 API、存储、MCP 工具集或状态/启停逻辑。

## 7. 打包、安装与运行

### 7.1 构建与打包

```sh
# 仅构建两个 Go 二进制（默认 tmp/connector-binaries/）
bash scripts/build-connector-binaries.sh [--out-dir <目录>] [--goos linux|windows] [--goarch amd64|arm64] [--version <发布版本>] [--commit <40位commit>]

# 连接器交付包
bash scripts/package-connector.sh                 # 构建 Linux 独立包与 Windows zip → tmp/connector-package/
bash scripts/package-connector.sh --platform linux    # 仅 Linux 独立包
bash scripts/package-connector.sh --platform windows  # 仅 Windows zip
bash scripts/package-connector.sh --out-dir <目录>    # 指定输出目录（默认 tmp/connector-package）
bash scripts/package-connector.sh --rebuild       # 忽略已有可复用产物，强制重建
bash scripts/package-connector.sh --smoke         # 额外用解压后的 Linux 包做真实接入冒烟（需已跑完后端 E2E）
bash scripts/package-connector-container.sh [--ref <git-ref>] [--out-dir <目录>] [--rebuild]  # 连接器 Linux 容器离线包 → tmp/connector-container-package/
```

- 构建与打包不依赖 Node/npm：`scripts/build-connector-binaries.sh` 使用项目 Go 工具链（`scripts/setup-env.sh` 准备），以 `CGO_ENABLED=0`、`-trimpath`、`-s -w`、`-buildvcs=false` 交叉编译两个二进制；主二进制注入 `main.appCommit=<commit>`，agent CLI 注入 `agentcli.Version=<release-version>`。应用版本唯一来源为 `src/cmd/feedstock-connector/VERSION`；发布版本为 `<应用版本>-<短提交>`。
- 打包脚本从已提交 git 快照构建（不携带工作区未提交改动）；`package-connector.sh` 默认生成 Linux x86_64 独立包与 Windows x64 zip，`--platform` 只生成所选平台；默认按 `RELEASE-INFO.commit` 与连接器相关输入路径无差异复用已有包（`--rebuild` 强制重建；无 `--no-build` 选项）。`package-connector-container.sh` 从已提交快照构建 Go 多阶段镜像（编译 `feedstock-connector` 与 `feedstock-connector-agent`）并 `docker save` 到包内 `images/connector.tar`。
- 产物命名：`tmp/connector-package/feedstock-connector-<release-version>-linux-x86_64.tar.gz`、`tmp/connector-package/feedstock-connector-<release-version>-windows-x64.zip`、`tmp/connector-container-package/feedstock-connector-<release-version>-linux-<arch>.tar.gz`；摘要写入 `tmp/connector-package/package-info.txt`、`tmp/connector-container-package/package-info.txt`（已选平台、应用/发布/项目版本、commit、镜像、包大小/SHA-256、结构/内容/smoke 校验结果；不含秘密）。
- 发布元数据：包内 `RELEASE-INFO` 记录 `name=feedstock-connector`、`format=1`、`version`（应用版本）、`release_version`、`project_version`、`commit`（40 位）、`created_at`、`pattern=standalone|windows|container`、`platform`，容器包另含 `image=feedstock-connector:<release-version>`；`SHA256SUMS` 为 GNU `sha256sum` 格式，覆盖包内除自身外全部文件，解压后 `sha256sum -c SHA256SUMS` 必须通过。不再生成 `BUILD-INFO.json`（旧 Node 风格构建元数据已退役）。
- 包内容最小化：Linux 独立包顶层恰为 **8** 文件（`install-connector.sh`、`connector.sh`、`feedstock-connector`、`feedstock-connector-agent`、`config.example.json`、`README.md`、`RELEASE-INFO`、`SHA256SUMS`）；容器包恰为 **11** 文件（上述 8 项 + `docker/connector-compose.yaml`、`images/manifest.env`、`images/connector.tar`，其中宿主两二进制与包根 `install-connector.sh`/`connector.sh` 以同样方式提供）；Windows 包 **19** 文件（6 对 `.cmd`/`.ps1`、`feedstock-connector.ico`、`bin\` 两个 `.exe`、`config.example.json`、`README.md`、`RELEASE-INFO`、`SHA256SUMS`）。包内**不包含** Node 运行时、`dist/`、JS/TS 源码、`package.json`/`node_modules`、测试、实现文档（`docs/`）、构建脚本、旧 helper、`skills/`、旧 `feedstock-connector-download`/`feedstock-connector-ingest`、秘密或构建机路径；包内 `README.md` 仅含安装/升级/卸载、常用命令、MCP 配置入口、agent CLI 工作根用法、数据目录与安全提示。
- 包内容门禁：`python3 scripts/check-connector-package.py --archive <包> --require-binaries --require-sha256sums` 校验两二进制、`RELEASE-INFO`/`SHA256SUMS`、文件数（Linux 8 / 容器 11 / Windows 19）、禁止项（Node/源码/实现文档/旧 helper/`skills/`/旧二进制）与体积；`tests/connector/test-package-content.sh` 对已构建归档执行该门禁与 `sha256sum -c`。容器镜像另校验非 root、无 `node`/`npm`、两二进制可执行、含 CA 证书，且 `connector` 服务注入 `FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}`。
- 验证摘要：`--smoke` 使用解压后的 Linux 独立包启动连接器 → 中心显示 online → 用临时工作根（`connector.json` + `secrets/pat.txt`）调用 `feedstock-connector-agent --work-root <数据目录> validate`/`ingest` 完成一次 `unchanged` 接入 → 停止；不使用旧 `--config`/`--pat-file` 直跑参数，不打印凭据/请求体。Windows 包在 Linux 上完成结构/PE/编码/`SHA256SUMS`/`RELEASE-INFO` 静态检查，原生执行按人工验收清单。

### 7.2 安装形态、布局与升级

三种安装形态统一命令面与数据保留语义；数据接入与下载由宿主机 agent CLI 以 `--work-root` 完成：

| 形态 | 安装入口 | 运行载体 | 默认端口（HTTPS / MCP HTTP） | 数据目录（工作根） |
| --- | --- | --- | --- | --- |
| Linux 容器包 | 顶层 `install-connector.sh`（离线镜像包） | Docker Compose + 预构建镜像（entrypoint 为 Go 二进制） | 9044 / 9045 | `<安装目录>/data`（挂载到容器 `/data`；MCP `feedstock_get_ingest_work_root` 返回该宿主目录） |
| Linux 独立包 | 顶层 `install-connector.sh` | 后台 `serve` + `.run/connector.pid` + `logs/` | 9044 / 9045 | `<安装目录>/data` |
| Windows 包 | `install-connector-windows.cmd` | 托盘应用 + 后台 `feedstock-connector.exe serve` | 9045 / 9046 | `<InstallDir>\data` |

Linux 安装目录布局（容器形态的 `app/` 下为 `bin/` 与 `docker/`，并生成 `connector.env`/`install-info.txt` 与按需创建 `.docker-config/`；独立包不生成 `install-info.txt`，`logs/`、`.run/` 由控制入口按需创建）：

```text
<安装目录>/
  app/
    bin/               feedstock-connector、feedstock-connector-agent
    docker/            容器形态：connector-compose.yaml
  data/                connector.json、secrets/（PAT、CA、TLS 证书与私钥）、storage/、.ingest-tmp/；升级保留；即工作根
  connector.sh         实例控制入口（0755；薄包装，调用 app/bin/feedstock-connector）
  install.env          安装状态（INSTALL_FORMAT=1、INSTALL_KIND、INSTALL_DIR、数据目录、端口、版本、GLOBAL_CLI_PATH、CA_TRUST_STATE/CA_TRUST_STORE 等）
  install-info.txt     非秘密安装摘要（容器形态；独立包不含）
  connector.env        Compose 运行期变量（0600；容器形态）
  logs/、.run/         独立包后台日志与 pid（由控制入口创建）
```

Windows 安装目录布局：

```text
<InstallDir>/
  app/
    bin/               feedstock-connector.exe、feedstock-connector-agent.exe
    feedstock-connector.cmd/.ps1  应用入口转发到 bin\feedstock-connector.exe
    feedstock-connector-tray.cmd/.ps1、feedstock-connector.ico
  data\                connector.json、secrets\、storage\、.ingest-tmp\；升级保留；即工作根
  logs\                connector.out.log、connector.err.log、connector.pid、tray.pid
  connector.cmd / .ps1 实例控制入口（转发到 app\bin\feedstock-connector.exe）
  uninstall-connector-windows.cmd / .ps1  卸载脚本
  install.env、install-info.txt
  bin\                 仅在回退 CLI 目录时由安装器创建（追加到 HKCU Path）
```

- `install.env` 关键字段：`INSTALL_FORMAT=1`、`INSTALL_KIND=container|standalone|windows`、`INSTALL_DIR`、`CONNECTOR_DATA_DIR`（独立包另有 `DATA_DIR`）、`CONNECTOR_PORT`、`MCP_PORT`、`SOURCE_VERSION`（发布版本）、`SOURCE_APP_VERSION`（应用版本）、`SOURCE_COMMIT`、`GLOBAL_CLI_PATH`、`CA_TRUST_STATE`/`CA_TRUST_STORE`（安装器/`ca trust` 记录的系统信任结果）；容器另有 `PROJECT_NAME`、`CONNECTOR_IMAGE`、`CONNECTOR_UID`、`HOST_UID`/`HOST_GID` 并使用 `connector.env`（0600）承载 Compose 运行期变量；Windows 另有 `CONTROL_ENTRY`、`CLI_DIR`、`GLOBAL_CLI_HELPER`、`PATH_ENTRY_ADDED`。`install.env` 不含 PAT、连接器凭据或私钥；agent CLI 不读取 `install.env`。
- 安装器都在完成安装后安装/更新全局 CLI 与 `feedstock-connector-agent`（同 CLI 目录；Windows 为 `feedstock-connector-agent.exe`）并写入当前实例指针；首次安装/`--reconfigure` 以引导模式调用 Go 二进制 `setup`（`FEEDSTOCK_CONNECTOR_BOOTSTRAP=1`，传入 `--install-dir`/`--listen-port`/`--mcp-port`/`--no-install-system-ca` 等布局参数）；升级保留 `data/`（连接器身份、PAT、TLS/CA、原文存储与项目快照）。
- 系统信任：Linux 容器/独立包安装器支持 `--trust-system-ca`/`--no-trust-system-ca`（及 `CONNECTOR_INSTALL_TRUST_CA=1|0`），Windows 安装器支持 `-TrustSystemCa`/`-NoTrustSystemCa`；默认检查已信任→未信任交互确认（默认是，空回车=是；EOF/读取失败取消）或非交互尝试安装；安装器向 setup 传 `--no-install-system-ca`，由宿主统一处理；`--`/`-SetupArgs` 中的 `--install-system-ca`/`--no-install-system-ca` 映射为宿主信任请求并剥离；升级/无 setup 时只要 `secrets/ca.crt` 存在也处理；CA 缺失（系统信任模式）跳过并明确提示。显式跳过（`--no-install-system-ca`/`--no-trust-system-ca`/`CONNECTOR_INSTALL_TRUST_CA=0`/`CENTER_INSTALL_TRUST_CA=0`/`-NoTrustSystemCa`）真正跳过检查与安装（不读取系统 bundle/证书存储），输出“已跳过/未检查”并记录 `CA_TRUST_STATE=skipped`，不误报已信任/已安装；仍给出手工命令。`install.env` 跨平台统一记录 `CA_TRUST_STATE`（`trusted|installed|skipped|missing|declined|not_installed`）与 `CA_TRUST_STORE`（实际/目标信任库或锚文件路径）。
- 目录校验：容器/独立包拒绝在同一目录切换安装形态（已有 `INSTALL_KIND` 非本形态时拒绝并提示改用新目录）；Windows 接受 `windows` 或缺少 `INSTALL_KIND` 的既有布局。非空目录、符号链接、非法 `install.env`/`install.dir` 会被拒绝；各形态升级时清理安装目录与 `data/` 下残留的旧 `skills/` 目录、旧 `feedstock-connector-download`/`feedstock-connector-ingest` 残留、旧 helper 脚本（`connector-control.sh`/`connector-cli*.sh`/`connector-ca-trust.sh`）与临时残留（含旧 `data/.download-tmp`；`.ingest-tmp` 仍保留并按陈旧策略清理）；卸载时清理 `<install>/skills`、`connector-ca-trust.sh` 与旧 agent 工具残留，数据目录位于安装目录内时清理 `<data>/.download-tmp`/`<data>/.ingest-tmp`，不清理 `<data>/skills`（`--purge-data` 才随数据目录删除）；不保留旧命令入口。
- 升级：对原安装目录重跑对应安装器；默认保留 `data/` 与现有配置，只替换程序并重启；未显式指定 `--cli-dir`/`-CliDir` 且旧 `install.env` 记录的 CLI 位置仍存在、为本项目 CLI 时，Linux 容器/独立包与 Windows 安装器都沿用原 CLI 位置（显式 `--cli-dir`/`-CliDir` 以新值为准）；`--reconfigure`（Windows `-Reconfigure`）停服后重新运行 `setup`（默认沿用已有配置，可修改证书/CA/PAT/连接器/端口）；变更 HTTPS 或 MCP 端口需同时 `--reconfigure`（Windows `-Reconfigure`）；升级未传 `--mcp-port`/`-McpPort` 时沿用已保存的 MCP 端口，已有配置无 `mcp_listen_port` 时按 `listen_port + 1` 推导并写入 `install.env` 的 `MCP_PORT`；Linux 交互式升级沿用已保存/默认 MCP 端口时识别本实例占用，不误报冲突；Windows 安装器支持 `-ListenPort`/`-McpPort`，显式向 setup 传 `--listen-port`/`--mcp-port` 并在 setup 后回读 `connector.json` 校准，安装前预检两端口范围/不等/可用，交互冲突重输。安装器在 CLI/agent CLI 冲突非交互失败时保留已安装的连接器本体，按提示加 `--force-cli`/`--cli-dir`（Windows `-ForceCli`/`-CliDir`）重跑即可完成 CLI、agent CLI 与指针。
- 卸载：`feedstock-connector uninstall [--purge-data] [--yes]`（或 `<安装目录>/connector.sh uninstall ...`）；默认保留 `data/`；自动化必须显式 `--yes`。详见 §6.4。

### 7.3 解压、首次安装与日常使用

**Linux 独立包 / 容器包**

```sh
tar -xzf feedstock-connector-<release-version>-linux-x86_64.tar.gz
cd feedstock-connector-<release-version>-linux-x86_64
bash install-connector.sh --help        # 查看安装选项（交互式首次安装直接运行 install-connector.sh）
bash install-connector.sh --non-interactive \
  --install-dir "$HOME/.local/share/feedstock-connector" --port 9044 \
  -- --center-url https://center.example.internal:9043 --ca-fingerprint <64位小写hex> --pat-file /run/secrets/feedstock-pat
# 安装后（新终端或按提示 export PATH 后）
feedstock-connector status
feedstock-connector start
feedstock-connector-agent --work-root "$HOME/.local/share/feedstock-connector/data" guide
feedstock-connector-agent --work-root "$HOME/.local/share/feedstock-connector/data" validate --request ./ingest-request.json
feedstock-connector-agent --work-root "$HOME/.local/share/feedstock-connector/data" ingest --request ./ingest-request.json
feedstock-connector-agent --work-root "$HOME/.local/share/feedstock-connector/data" download --project-id <uuid> --file-id <uuid> --out ./report.md
feedstock-connector mcp config --client  # 可直接粘贴到本机 MCP 客户端的 JSON（含敏感 PAT）
feedstock-connector mcp config --json    # 完整诊断字段（含敏感 PAT；勿写入日志/仓库）
feedstock-connector ca download --out ./feedstock-deployment-ca.crt  # 导出部署 CA（不修改系统信任）
feedstock-connector ca trust             # 检查并安装部署 CA 到系统信任（已信任不提示）
feedstock-connector uninstall --yes     # 默认保留 data/；--purge-data --yes 一并删除数据
```

- 容器离线包：解压后运行顶层 `install-connector.sh`；包内 `docker/connector-compose.yaml`、`images/connector.tar` 与 `images/manifest.env` 由安装器加载，详见 [connector-container.md](connector-container.md)。独立包：解压后运行顶层 `install-connector.sh`，安装器把两个二进制复制到 `<安装目录>/app/bin/`，不依赖 Docker 或 systemd。
- 首次安装执行 `setup`（交互式询问中心地址/CA/账户/PAT/取数地址，或用 `--` 透传非交互参数）；安装器默认交互确认，自动化加 `--non-interactive`。`--cli-dir`/`--force-cli` 控制全局 CLI 安装位置与冲突处理。安装后即可用 `<安装目录>/data`（工作根）调用 agent CLI；`feedstock_get_ingest_work_root` 在 MCP 中返回同一宿主目录（独立包为 `<安装目录>/data`，容器为宿主数据目录）。
- 安装后使用全局 CLI 管理；直接运行包内二进制（`<安装目录>/app/bin/feedstock-connector setup|serve|health`）仅用于手工排障或脚本直连，不是安装后的主流程。
- 容器形态 `ingest` 路径规则、`download` 与 `mcp config` 字段见 §6.4；agent CLI 的行为与 `--work-root` 语义见 §6.6。独立包直接用宿主绝对路径。

**Windows**

```powershell
Expand-Archive .\feedstock-connector-<release-version>-windows-x64.zip -DestinationPath "C:\Users\<user>\feedstock-connector-pkg"
Set-Location "C:\Users\<user>\feedstock-connector-pkg\feedstock-connector-<release-version>-windows-x64"
.\feedstock-connector.cmd --help              # 包内应用入口：setup / serve
.\install-connector-windows.cmd               # 安装到 %LOCALAPPDATA%\feedstock-connector（-InstallDir 可指定）
# 重新打开终端后：
feedstock-connector status
feedstock-connector start                       # 启动托盘与连接器
feedstock-connector-agent --work-root "$env:LOCALAPPDATA\feedstock-connector\data" validate --request C:\data\ingest-request.json
feedstock-connector-agent --work-root "$env:LOCALAPPDATA\feedstock-connector\data" ingest --request C:\data\ingest-request.json
feedstock-connector-agent --work-root "$env:LOCALAPPDATA\feedstock-connector\data" download --project-id <uuid> --file-id <uuid> --out C:\data\report.md
feedstock-connector mcp config --client         # 可直接粘贴到本机 MCP 客户端的 JSON（含敏感 PAT）
feedstock-connector mcp config --json           # 完整诊断字段（含敏感 PAT；勿写入日志/仓库）
feedstock-connector uninstall                   # 交互确认；是否清除数据默认否
```

- 安装选项：`-InstallDir`、`-CliDir`、`-ListenPort`、`-McpPort`、`-ForceCli`、`-AutoStart`/`-NoAutoStart`、`-Start`、`-Reconfigure`、`-SetupArgs`；`-SetupArgs` 中 `--listen-port`/`--mcp-port` 由安装器管理并拒绝；卸载选项：`-PurgeData`、`-Yes`。安装后注册卸载项与开始菜单快捷方式，托盘由用户从开始菜单或 `app\feedstock-connector-tray.cmd` 启动（`-Start` 可安装后立即启动）。
- 包根 `feedstock-connector.cmd`/`.ps1` 是应用入口（转发到 `bin\feedstock-connector.exe`：`setup`/`serve`/`--help`/`--version`）；安装后的全局 CLI 是 PATH 中的 `feedstock-connector.cmd`（带配套 `feedstock-connector-cli.ps1` 与 `feedstock-connector-cli.exe`，同目录另有 `feedstock-connector-agent.exe`），参数中的带空格路径用双引号；入口原样转发参数并返回相同退出码（`0` 成功、`1` 运行/中心/签发错误、`2` 用法或配置错误）。PowerShell 执行策略阻止 `.ps1` 时改用 `.cmd` 或 `powershell -ExecutionPolicy Bypass -File ...`。
- 托盘/安装设计见 [design/windows-connector-tray.md](design/windows-connector-tray.md)，实机验收见 [windows-connector-acceptance.md](windows-connector-acceptance.md)。

**通用运行前提**

- `config.example.json` 使用 Linux 生产默认端口 `9044`；Windows `setup` 默认监听 `9045`（与 Linux 生产/开发/验收端口隔离），手工配置 Windows 时请按 `9045` 调整示例。
- 两个二进制为静态 Go 可执行文件（`CGO_ENABLED=0`），不依赖 Node/npm 或系统动态库；包内不含运行时下载/缓存目录。
- 运行前准备：中心可达、连接器证书与私钥、部署 CA/组织 CA（`ca_cert_file`）、`storage_dir` 可写、`listen_port` 与 `mcp_listen_port`（默认 `listen_port + 1`，仅 `127.0.0.1`）可绑定；浏览器/HTTPS CLI 调用方（非 MCP）本机信任部署 CA 或组织 CA；MCP 走 HTTP 回环，无需 CA。
- 数据源本地文件路径（`local_disk_path`）只在接入请求中使用，不提交中心。


### 7.4 平台与验证范围

- **Linux x64**：构建、打包、解压、包内容/`SHA256SUMS`/`RELEASE-INFO`、`setup`（引导/非交互/对 fake 中心）、`serve`、`health`、心跳由 `scripts/package-connector.sh`、`scripts/check-connector-package.py` 与 `tests/connector/test-*.sh` 覆盖；`scripts/package-connector.sh --smoke` 以临时工作根对开发栈执行 `feedstock-connector-agent validate`/`ingest` 的 `unchanged` 接入冒烟，**不覆盖** ticket 取数与取数后校验；agent CLI 接入提交、ticket 取数与取数后校验由 `scripts/e2e-installers.sh`（独立包实栈）与 `scripts/e2e-offline-packages.sh`（容器离线包实栈）及 `src/internal/connector/{fetch,ingest}`、`agentcli` 等 Go 测试覆盖。本地 `/mcp` 协议/认证/五工具（含只读指南/工作根与容器工作根 env）、`mcp config`、`download` 与下载校验由 `src/internal/connector/mcp`、`instance`、`agentcli`、`agentguide` 的 Go 测试与部署实栈验证覆盖；CA 系统信任检查/安装/复检（fake root 与 fake 命令，不修改宿主信任）与 `ca download`/`ca trust` 由 `src/internal/connector/setup`/`instance` 测试与 `tests/connector/test-*.sh` 覆盖；全局 CLI、实例选择、指针权限、安装器（容器/独立包）、升级、卸载、旧 agent 工具与旧 `skills`（升级含 `<data>/skills`，卸载仅 `<install>/skills`）残留清理、容器 `.ingest-tmp` 与 `mcp config` 由 `tests/connector/test-*.sh` 与部署实栈验证覆盖。真实 Docker 容器离线包安装→setup→agent CLI ingest→download→卸载实栈由 `scripts/e2e-offline-packages.sh` 覆盖。
- **Windows x64**：交付 zip（19 文件）含两个 Go `.exe`（`feedstock-connector.exe`、`feedstock-connector-agent.exe`）、`.cmd`/`.ps1` 转发入口、托盘应用、实例控制入口与全局 CLI/agent CLI 安装、安装/更新/卸载脚本；自动化检查归档结构、PE 头、`RELEASE-INFO`/`SHA256SUMS`、脚本内容与编码（ASCII/UTF-8 BOM + CRLF）、marker/转发链、旧 agent 工具清理与去 Node 禁止项。2026-12-30 三设备验收覆盖的是当时交付的 Windows 安装包（Node 内置运行时实现）的实机安装、CA 信任、接入与跨节点取数主链路；当前 Go 两二进制 Windows 包的实机安装、CA 信任、接入与跨节点取数，以及 `.cmd`/`.ps1` 执行、WinForms 托盘、全局 CLI PATH/指针 ACL/冲突、agent CLI 与 `--work-root`、本地 MCP 5 工具/工作根、安装/更新/卸载、旧 Node 同目录升级、启动项、证书存储与交互式 `setup` 需按人工验收清单在 Windows 机器上复验，Linux 自动化不宣称其已通过。
- **macOS**：不提供安装包，未验证。
- 连接器服务化（systemd/Windows Service）、代码签名/自动更新、反向代理/NAT 后的 `public_fetch_origin`、Windows 下本地 `/mcp`/`mcp config`/agent `download`/`ca download`/`ca trust` 与系统信任的实机行为不在本轮验证范围；真实 root/管理员系统信任成功路径需在目标主机补测；Linux 运维使用 [连接器 Linux 容器化安装](connector-container.md) 的离线镜像包或独立包，Windows 使用托盘安装/更新脚本（[design/windows-connector-tray.md](design/windows-connector-tray.md)），均在安装目录 `data/` 保留数据，且不改变本文的协议、配置与存储语义。

## 8. 与中心的边界与契约/实现偏差

1. **`project_id` 不落本地**：`snapshot-manifest.json` 无 `project_id`，`current`/`pending` 按设计只存 `snapshot_hash`。取数时按中心核销返回的 `project_name` + `path` + `content_hash` 定位本地清单；`project_id` 不参与匹配。项目身份仍由 `connector_id + project_name` 唯一确定。
2. **problem 的 `request_id`/`instance`**：连接器始终使用自己的请求 ID（透传中心问题时不保留中心 ID）；`type` 按 `code` 重新生成，`title`/`detail`/`errors` 尽量保留中心值。
3. **中心 500/未知形状响应**：非 problem 的 5xx/未识别状态映射为 `503 service.unavailable`（不把中心内部错误细节透出）。合法 problem 的 `500 internal.error` 仍按中心 problem 透传 500。
4. **`Content-Disposition` 文件名**：使用路径末段（basename）的 RFC 5987 编码；不携带目录部分。
5. **Range**：被忽略并返回完整 `200`（而非 `416`/`206`）；`Accept-Ranges: none`。
6. **历史密级与项目最高密级**：本地从已确认清单集合推导（中心以数据库历史为准）；若本地存储被手工清空/破坏，本地可能放行、由中心最终拒绝（中心始终独立校验）；反之本地可能比中心更严格（例如历史清单被删）。正常流程两者一致。
7. **本地错误码与中心错误码差异**：本地字段校验用 `validation.failed`，中心对字段错误用 `ingest.invalid_snapshot`；本地结构错误用 `ingest.invalid_snapshot`。路径/标签/重复 path 等本地拒绝时不会到达中心。
8. **ticket 已核销后本地核对失败**：返回 `503 service.unavailable`，但 ticket 已被中心消费；调用方需重新签发 ticket（连接器不回传失败，符合 ADR-0005）。
9. **`X-Request-Id`**：接入/取数/心跳转发到中心；中心与连接器的响应均回显连接器请求 ID，用于串联日志、审计与错误响应。
10. **项目锁与存储边界**：项目接入使用 serve 进程内项目锁（同项目 409、不同项目并行），`storage/locks/` 不创建、不使用；容器接入经 agent CLI 提交 serve 本地 API，不直接写存储。`storage.init` 的 `tmp/` 清理与 `pending` 恢复假定由常驻服务在启动时独占执行，不支持并发启动多个常驻连接器共享同一 `storage_dir`。
11. **接入成功但 `current` 切换失败**：返回 `500 internal.error`；`pending(submitted)` + 清单保留，由重启或该项目下次接入恢复；中心已确认的版本仍幂等。正常不会出现，属于故障注入覆盖路径。
12. **空文件（0 字节）**：允许（其 SHA-256 为 `e3b0c442...`）；`summary` 仍必须非空。
13. **额外响应头**：`Cache-Control: no-store`、`X-Content-Type-Options: nosniff`、`Accept-Ranges: none`、`Retry-After`（本地冲突）等不属于问题字段，不影响契约。
14. **MCP `request_id`**：`/mcp` 传输请求 ID 沿用连接器 `X-Request-Id` 规则（`req_<32hex>` 或客户端合法值）；中心工具结果默认使用传输 ID，中心响应返回合法 `request_id` 时以其为准，因此结果 `request_id` 可与响应头 `X-Request-Id` 不同；两个本地只读工具成功结果使用最小包络、不带 `request_id`（错误仍带）。这是 [spec/mcp/README.md](../spec/mcp/README.md) 的契约行为。

## 9. 运行与测试命令

```sh
# Go 构建与连接器/agent 测试（Go 是连接器主测试门禁）
bash scripts/build-connector-binaries.sh
bash scripts/run.sh go test ./src/internal/connector/... ./src/internal/agentcli/... ./src/internal/agentguide/... ./src/cmd/feedstock-connector/... ./src/cmd/feedstock-connector-agent/... -count=1

# 仓库根：安装器、包内容、Windows 静态与系统信任（不访问网络、不触碰人工验收环境）
bash tests/connector/test-standalone-install.sh
bash tests/connector/test-container-install.sh
bash tests/connector/test-windows-files.sh
bash tests/connector/test-package-content.sh
bash tests/connector/test-center-ca-trust.sh

# 打包与真实部署实栈
bash scripts/package-connector.sh --rebuild
bash scripts/package-connector-container.sh --rebuild
bash scripts/e2e-installers.sh
bash scripts/e2e-offline-packages.sh
```

- Go 测试不依赖真实中心：用临时目录与测试证书启动本地 fake HTTPS 中心/连接器，覆盖固定快照向量、配置、校验、问题映射、存储与恢复、接入正/负向与并发/恢复、取数、心跳、CORS、本地 MCP（协议/认证/Host/本地限制/五工具/工作根/超时/脱敏）、指南内容与一致性、setup（交互/非交互、CA/TLS、所有权、系统信任、PAT 文件）、全局 CLI/实例控制（帮助/实例选择/指针/冲突/转发/status/info JSON）、`mcp config`、agent CLI（`--work-root`、`guide`/`validate`/`ingest`/`download`、容器映射、预检、脱敏）。
- 包/安装器测试覆盖：Linux 独立包安装/升级/卸载与全局 CLI/agent CLI/指针、容器离线包安装/升级/卸载与工作根 env/`.ingest-tmp`、Windows 包结构与编码/转发链/旧 agent 工具清理、`RELEASE-INFO`/`SHA256SUMS`/两二进制/文件数 8·11·19/禁止项/体积、`ca` 与系统信任 fake 分支；测试不访问网络、不触碰真实宿主信任、不写真实 `~/.local/bin`/`/usr/local/bin`/系统证书存储。
- 测试文件与说明见 [tests/connector/README.md](../tests/connector/README.md)。
- 非回环来源测试需要本机存在一个非回环 IPv4 地址（自动读取网卡）；没有时该用例会跳过。IPv6 `::1` 的判定由单元测试覆盖。

## 10. 已知遗留与风险

- 2026-12-30 三设备验收覆盖的是当时交付的 Windows 安装包（Node 内置运行时实现）的实机安装、CA 信任、接入与跨节点取数主链路；当前 Go 两二进制 Windows 包的实机安装、CA 信任、接入与跨节点取数，以及托盘、全局 CLI PATH 与指针 ACL、agent CLI、本地 MCP 5 工具/工作根、旧 Node 同目录升级、卸载、`mcp config`/`ca` 等其余原生行为与 macOS 仍未逐项验证（见 §7.4）；Windows 包结构、哈希、入口与安装/卸载脚本由 Linux 自动化检查，其余人工清单按 [windows-connector-acceptance.md](windows-connector-acceptance.md) 逐项复验，全清单完成前不写“Windows 全清单已验证”或“Go 版 Windows 主链路已实机通过”。
- 容器形态下 Docker 或镜像不可用时，`status --json` 走固定字段回退（`online:"unknown"`）；`ingest` 的容器路径依赖 Docker 与连接器镜像可用，任务临时目录复制受 `data/` 所在磁盘空间约束；`download` 由宿主机 agent CLI 直连取数，仍要求连接器容器运行；`ingest` 需要宿主侧工作根写权限。
- 磁盘清理、历史版本保留策略未实现（按设计不自动清理）；大文件场景下取数会读两遍 blob（校验 + 流式发送），超大文件的内存/IO 预算未专门压测。
- 项目锁为 serve 进程内锁，同项目并发由单个常驻服务内串行化；不要并发启动多个常驻连接器共享同一 `storage_dir`，`storage.init` 的启动恢复仍假定由单个常驻服务独占执行。多个实例共享同一全局 CLI 位置时，卸载按当前指针状态保守处理：仅指针指向本安装时删除 CLI 与指针；指针缺失、指向其他安装或无效时保留 CLI 与指针并提示。
- 升级时显式改变 `--cli-dir`/`-CliDir` 不会自动删除原位置由本项目安装的 CLI 与 PATH 项；卸载只清理 `install.env` 记录的当前位置。
- `storage_dir` 所在磁盘写满、目录权限错误等 I/O 故障只做错误映射与恢复语义处理，未做容量预警。
- 心跳使用 `statfs` 估算文件系统容量/占用；在特殊文件系统上可能失败并回退 `0/0`（日志可见心跳被中心接受）。
- 系统信任自动安装的成功路径（真实 root 或管理员权限）需在目标主机按验收清单实测；自动化以 fake root/证书存储验证检查、安装、复检、拒绝与失败分支，不修改宿主系统信任；Windows 的 `ca` 命令与安装器信任流程仅静态检查/人工验收。系统信任检查不修改浏览器独立 NSS 信任库，浏览器可能需重启或单独信任。
- 连接器版本升级不改变 `data/` 布局、`connector.json` 字段语义、`install.env` 既有字段或本地存储/hash 语义；旧 Node 安装可在同目录重跑新安装器升级（停止旧 Node/托盘进程、替换 `app/` 与入口、保留 `data/`、身份/PAT/CA/TLS/指针/CLI 位置；Linux 独立/容器升级由自动化覆盖，Windows 旧 Node 同目录升级待实机复验）。
- 本地 MCP 仅同主机 loopback、单用户连接器 PAT；只监听 `127.0.0.1:<mcp_listen_port>`，请求 `Host` 必须命中白名单，容器形态依赖 host 网络；MCP 端口被占用/不可绑定或与 `listen_port` 冲突时启动失败，不自动换端口。`mcp config` 按设计输出 PAT 明文，调用方需保护输出与客户端配置；`download` 与本地 MCP 的输出/日志脱敏由测试与实栈扫描覆盖。
- 连接器与真实中心的联调由后端 E2E 与 `scripts/e2e-installers.sh`、`scripts/e2e-offline-packages.sh` 验证；本组件的单元/集成测试使用 fake center。
- 连接器不实现审计、用户/授权管理或连接器生命周期管理；这些都在中心。

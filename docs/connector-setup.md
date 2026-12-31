# 连接器终端配置（setup）

> 状态：当前实现（Go 二进制）
> 相关文档：[连接器实现与协议](connector.md) · [连接器 Linux 容器化安装](connector-container.md) · [中心 Linux 安装](center-install.md) · [部署与证书](deployment.md) · [Windows 连接器人工验收](windows-connector-acceptance.md) · [当前业务规则](current.md) · [部署 CA 与连接器证书签发](adr/0011-deployment-ca-and-connector-enrollment.md) · [认证约定](../spec/auth.md) · [错误码](../spec/errors.md) · [中心 API](../spec/openapi/center-v1.yaml)

`feedstock-connector setup` 由 Go 主二进制在连接器所在机器上以终端交互（或非交互参数）完成连接器身份、数据接入 PAT、TLS 证书、CA 信任与监听/存储配置，生成可直接启动的 `connector.json` 与配套秘密文件。**setup 不启动服务**；安装器以引导模式（`FEEDSTOCK_CONNECTOR_BOOTSTRAP=1`，传 `--install-dir <安装目录>/data`、`--listen-port`、`--mcp-port`、`--no-install-system-ca` 等布局参数）调用同一 Go 二进制，容器形态通过一次性容器调用镜像内二进制；安装完成后由全局 CLI 管理实例（`feedstock-connector status`/`start`/`mcp config`/`ca`），数据接入与下载由宿主机 agent CLI `feedstock-connector-agent` 以 `--work-root <数据目录>` 完成（`guide`/`validate`/`ingest`/`download`）。`setup` 写入的 PAT 同时供 agent CLI 数据接入、本地 MCP `/mcp` 认证与 agent CLI `download` 使用；本地 MCP 使用独立 HTTP 回环端口 `mcp_listen_port`（默认 `listen_port + 1`，仅绑定 `127.0.0.1`，无需 CA），由 `--mcp-port` 或 `CONNECTOR_MCP_PORT` 指定，并写入 `connector.json`；本地 MCP 配置通过 `feedstock-connector mcp config [--client|--json]` 获取。

本文覆盖交互流程、非交互参数、CA 指纹核对与系统信任、账户/所有权约束、PAT 文件与 `ingest`、自动签发与已有证书路径、SAN 与同机部署限制、续期、Windows 说明和已知限制。连接器服务端行为、全局 CLI 与实例控制入口见 [connector.md](connector.md)，中心部署与证书安装见 [center-install.md](center-install.md) 与 [deployment.md](deployment.md)。

## 1. 前置条件与命令入口

安装后（推荐）：

```sh
feedstock-connector setup                 # 全局 CLI / 实例控制入口；交互式（需要 TTY）
feedstock-connector setup --help          # 全局简版中文帮助（完整选项见本文与 setup --help）
feedstock-connector setup --non-interactive <选项...>   # 自动化/测试
```

未安装直接运行或排障（同一 Go 二进制）：

```sh
./feedstock-connector setup --install-dir <数据目录> [选项...]   # Linux 包根二进制；引导模式
FEEDSTOCK_CONNECTOR_BOOTSTRAP=1 <安装目录>/app/bin/feedstock-connector setup --install-dir <安装目录>/data ...
.\feedstock-connector.cmd setup [选项...]                        # Windows 包根应用入口（转发到 bin\feedstock-connector.exe）
<安装目录>/connector.sh setup [选项...]                          # 实例控制入口（Windows: connector.cmd）
```

- 安装后的日常管理使用全局 CLI（`feedstock-connector status/start/stop/restart/logs/mcp config/ca/use/uninstall`）；数据接入/下载使用宿主机 agent CLI `feedstock-connector-agent --work-root <数据目录> guide|validate|ingest|download`（实例只由 `--work-root` 选择，不读取 `install.env`、当前实例指针或环境变量，无直跑模式）。`setup` 成功摘要打印的下一步是：`feedstock-connector serve --config ...`（启动服务）与 `feedstock-connector-agent --work-root <数据目录> guide|validate|ingest|download`（数据接入/下载）、`feedstock-connector mcp config --client` 与 `feedstock-connector ca trust`；安装后以全局 CLI `start`/`status` 与 agent CLI 为主。全局 CLI 的 `setup --help` 输出中文简版帮助（说明 `--` 透传、常用示例与完整选项入口）；完整选项见本文与 `setup --help`。直接调用实例控制入口 `<安装目录>/connector.sh setup --help`（Windows `<InstallDir>\connector.cmd setup --help`）显示完整 setup 帮助（容器形态在 Docker/镜像可用时委托镜像内帮助）。
- 引导模式：安装器与容器一次性 `setup` 以 `FEEDSTOCK_CONNECTOR_BOOTSTRAP=1` 调用 `feedstock-connector setup --install-dir ... --listen-port ... --mcp-port ...`，允许传入布局参数；普通模式（全局 CLI/实例控制入口）拒绝 `--install-dir`/`--config`/`--secrets-dir`/`--storage-dir`/`--listen-port`。
- 交互模式：`--non-interactive` 未设置且 stdin 是 TTY。提示为中文，密码/PAT/连接器凭据提示不回显。
- 非交互模式：`--non-interactive` 或 stdin 不是 TTY。缺少必需输入直接失败（退出码 2），不会等待输入。
- 前置条件：中心已启动且可从连接器主机通过 HTTPS 访问；已有中心安装器输出的部署 CA 指纹或 CA 文件（或部署 CA 已安装到系统信任）；连接器所属数据源账户的 PAT 或用户名/密码。
- 平台：Linux 为当前验证平台；Windows 使用 Go `path/filepath` 路径逻辑并支持 `certutil` 系统信任，实机验收由人工清单覆盖（见第 9 节）。macOS 不在交付范围。Linux 运维场景也可使用容器离线包（`scripts/package-connector-container.sh`）：`setup` 在一次性容器内执行、数据目录挂载到 `/data`，见 [connector-container.md](connector-container.md)。

## 2. 产物、目录与权限

默认布局（`--install-dir` 缺省时取当前目录；只提供 `--config` 时取其所在目录；安装器布局下 `--install-dir` 为 `<安装目录>/data`）：

```
<install-dir>/
  connector.json          0600  启动配置；含 connector_id/credential/路径/端口/URL 等，不含 PAT
  secrets/                0700
    pat.txt               0600  数据源账户 PAT（单行）；用于 agent CLI 接入/下载与本地 MCP `/mcp` 认证
    ca.crt                0600  部署 CA/信任链 PEM（使用系统信任库时不写入）；供 agent CLI HTTPS 调用（`ingest`/`download`）与手动 CA 信任（`feedstock-connector ca trust`）使用，不用于 MCP（MCP 走 HTTP 回环）
    tls.crt               0600  连接器 TLS 叶子证书
    tls.key               0600  TLS 私钥（仅本机生成或用户提供，绝不发送给中心）
  storage/                0700  连接器本地存储根目录
```

- 容器形态的接入任务临时目录 `<data>/.ingest-tmp/` 由 agent CLI 在运行时按需创建，不放入 `storage/`；不属于 setup 产物。下载由宿主机 agent CLI 直接落盘，不创建 `.download-tmp`。

- `setup` 不安装、不读取任何技能目录；连接器包与安装布局不包含 `skills/`，也不再独立分发数据治理 SKILL 包。Agent 接入指南由 `feedstock-connector-agent guide` 与 MCP `feedstock_get_ingest_guide` 共用（源 `src/internal/agentguide/guide.md`）；完整人类/所有者规范见 [data-governance.md](data-governance.md)。
- `connector.json` 字段：`connector_id`、`credential`、`center_url`、`ca_cert_file`（系统信任模式省略）、`listen_host`、`listen_port`、`mcp_listen_port`、`tls_cert_file`、`tls_key_file`、`public_fetch_origin`（对外取数 origin：`https://<主机>:<端口>`；固定路径 `/v1/files/content` 不写入配置）、`external_ip`（默认 `127.0.0.1`）、`extra_sans`（可选额外证书 SAN，`dns:<主机>`/`ip:<IP>`）、`local_api_url`、`storage_dir`、`allowed_origins`、`software_version`、`heartbeat_interval_ms`。`mcp_listen_port` 为 1..65535 且不得等于 `listen_port`；未配置时默认 `listen_port + 1`。字段含义与配置加载校验规则见 [connector.md](connector.md) 第 2 节与 [`config.example.json`](../src/connector/config.example.json)。
- 写入后 setup 立即用连接器配置加载逻辑重新加载生成的配置做本地校验；任一校验失败则不认为配置可用。
- 所有秘密文件以 `0600` 写入（临时文件写入后原子重命名）；目录路径、文件位置与 CA/证书指纹会输出，密码、PAT、连接器凭据、私钥与 CA 私钥不会出现在输出、错误或日志中。
- setup 不启动连接器服务，也不写入 `storage/` 之外的数据。成功后输出启动命令与各文件路径。安装布局下使用全局 CLI 与宿主机 agent CLI：

```sh
feedstock-connector status
feedstock-connector start
feedstock-connector-agent --work-root /path/to/data guide
feedstock-connector-agent --work-root /path/to/data validate --request ./request.json
feedstock-connector mcp config --json   # 本地 MCP 配置（含敏感 PAT；勿写入日志/仓库）
```

setup 自身打印的下一步（`--work-root` 为数据目录，即 `connector.json` 所在目录；凭据由 agent CLI 从工作根自行读取）：

```sh
feedstock-connector serve --config "/abs/path/connector.json"
feedstock-connector-agent --work-root "/abs/path/data" guide
feedstock-connector-agent --work-root "/abs/path/data" validate --request request.json
feedstock-connector-agent --work-root "/abs/path/data" ingest --request request.json
feedstock-connector-agent --work-root "/abs/path/data" download --project-id <uuid> --file-id <uuid> --out <path>
feedstock-connector mcp config --client
feedstock-connector ca trust
```

摘要同时提示本地 MCP 客户端配置（`mcp config --client`）与 `ca trust`（MCP 走 HTTP 回环无需 CA；浏览器/HTTPS 客户端如需信任部署 CA 时使用）。agent CLI 没有 `--config`/`--pat`/`--pat-file`/`--home` 或直跑模式；接入见 [connector.md](connector.md) 第 6.6 节与 [data-governance.md](data-governance.md) 第 7 节。

退出码：`0` 成功；`1` 中心/认证/所有权/CA 信任/TLS 签发失败；`2` 用法、输入、本地路径/端口或已有证书校验错误。

## 3. 交互流程

交互式流程允许对四项来源分别选择“终端创建/自动申请”或“复用已有/手动提供”，可任意混合：

1. **安装目录**：未提供 `--install-dir` 或 `--config` 时提示安装目录（默认当前目录）；`--install-dir` 决定 `connector.json`、`secrets/` 与默认 `storage/` 的位置。
2. **中心 URL**：默认 `https://localhost:9043`；交互菜单提供 `1) https://localhost:9043`、`2) https://center.feedstock.internal:9043`、`3) 自定义 URL`；也可用 `--center-url` 或 `FEEDSTOCK_CENTER_URL`。选域名时客户端需能解析该域名，setup 会提示 hosts 文件位置（Windows `C:\Windows\System32\drivers\etc\hosts`；Linux/macOS `/etc/hosts`），程序不修改 hosts。
3. **监听、取数与本地配置**：`listen_host`（默认 `0.0.0.0`）、`listen_port`（Linux 默认 `9044`，Windows 默认 `9045`）、`mcp_listen_port`（本地 MCP HTTP 回环端口，默认连接器端口 + 1，Linux 默认 `9045`、Windows 默认 `9046`；仅绑定 `127.0.0.1`，不得与 `listen_port` 相同；交互冲突/被占用时允许重输）、`external_ip`（连接器对外固定 IP，默认 `127.0.0.1`；写入证书 SAN）、`public_fetch_origin`（对外取数 origin，交互只需填写 `https://<主机>:<端口>`，路径 `/v1/files/content` 自动补全；默认 `https://<external_ip>:<listen_port>`）、`extra_sans`（可选额外 SAN，如 `dns:connector.example.internal`；可重复/逗号分隔）、`local_api_url`（默认 `https://127.0.0.1:<port>`）、`storage_dir`（默认 `<install-dir>/storage`）、`allowed_origins`（在 CA 信任步骤之后提示；默认取中心 TLS 证书 SAN 中的全部中心 Web origins，可手工增删）、`software_version`（默认发布版本，即 `<应用版本>-<短提交>`）、`heartbeat_interval_ms`（默认 `15000`）。逐项回车采用默认值。
4. **本地预检**：配置目录、秘密目录、存储目录与目标文件可创建/可写，连接器 `listen_port` 与 MCP `mcp_listen_port` 两端口均未被占用。预检失败不会访问中心、不会创建中心资源。
5. **CA 信任来源**：默认从中心下载部署 CA 并核对指纹；也可选择已有 CA 文件或系统信任库（见第 5 节）。确认 CA 后检查部署 CA 是否已受系统信任：已信任不提示；未信任时交互确认是否安装到系统信任（默认是，空回车=是；EOF/读取失败取消），确认后请求权限安装并复检；拒绝/失败给出中文手工命令并继续完成配置（见第 5.4 节）。`--no-install-system-ca` 真正跳过检查与安装（不读系统 bundle，输出“已跳过/未检查”），`--install-system-ca` 显式安装（不再询问）。
6. **TLS 证书来源**：默认本机生成密钥并向部署 CA 自动申请；也可提供已有证书与私钥（组织 CA 预签或手动签发，见第 8 节）。
7. **连接器身份**：默认新建连接器；也可复用已有 `connector_id` + 凭据（会校验所有权，见第 6 节）。
8. **数据接入 PAT**：可登录后创建新 PAT（默认），或从文件读取/直接粘贴已有 PAT。密码、凭据与 PAT 输入均不回显。
9. **登录与所有权**：选择登录时提示使用**连接器所属数据源账户**（不是管理员或共享服务账号）；若账户被要求改密，先引导改密并重新登录，再创建 PAT/连接器。setup 不保存用户密码。
10. **签发/写入**：自动申请并校验证书，或校验已有证书；随后写入秘密文件与 `connector.json`，重新加载配置并输出下一步命令。

已有安装目录中存在有效 `connector.json` 时，交互流程按原配置提供默认值：中心 URL、监听地址/HTTPS 端口、MCP 端口（`mcp_listen_port`）、取数/API 地址、存储目录、allowed_origins、软件版本与心跳间隔均沿用原配置；连接器身份默认复用 `connector.json` 中的 `connector_id` + 凭据；PAT 默认复用 `secrets/pat.txt`；CA 信任来源默认复用安装目录中的 `secrets/ca.crt`；TLS 证书来源默认复用配置中已有的证书与私钥（文件存在时）。仍可逐项改为新建连接器、下载 CA、重新申请证书或输入其他值。非交互重跑在未提供对应参数时同样复用这些已有值。

交互提示中按 `Ctrl+C` 或 `Ctrl+Z` 会中止 setup（退出码 130），不写入新配置。

## 4. 非交互参数

完整列表以 `feedstock-connector setup --help` 为准。显式参数优先于环境变量。

| 类别 | 选项 | 说明 |
| --- | --- | --- |
| 输出位置 | `--install-dir <dir>`、`--config <path>`、`--secrets-dir <dir>`、`--pat-output-file <path>` | 默认布局见第 2 节；`--config` 可单独指定配置文件路径 |
| 中心与 CA | `--center-url <url>`、`--ca-source <download\|file\|system>`、`--ca-file <path>`、`--ca-fingerprint <hex>`、`--install-system-ca`、`--no-install-system-ca` | 环境变量 `FEEDSTOCK_CENTER_URL`、`FEEDSTOCK_CA_FILE`、`FEEDSTOCK_CA_FINGERPRINT`；系统信任默认检查/尝试安装，显式选项用于强制安装或跳过 |
| 监听与配置 | `--listen-host`、`--listen-port`、`--mcp-port`、`--external-ip`、`--public-fetch-origin`、`--extra-san <dns:主机\|ip:IP>`、`--local-api-url`、`--storage-dir`、`--allowed-origins <逗号分隔>`、`--software-version`、`--heartbeat-interval-ms` | 不传时使用默认值；`--external-ip` 默认 `127.0.0.1`，`--public-fetch-origin` 默认 `https://<external_ip>:<listen_port>`；`--extra-san` 可重复；`--allowed-origins` 默认从中心证书 SAN 推导；`--mcp-port` 也可用环境变量 `CONNECTOR_MCP_PORT`，默认 `listen_port + 1`，不得等于 `listen_port` |
| 连接器身份 | `--connector-id <uuid>`、`--connector-credential <secret>`、`--connector-credential-file <path>` | 两者都不传则新建；复用必须同时提供 id 与凭据；优先使用文件避免秘密进入命令行 |
| PAT | `--pat <token>`、`--pat-file <path>`、`--pat-name <name>` | 环境变量 `FEEDSTOCK_PAT`、`FEEDSTOCK_PAT_FILE`；不提供时通过登录创建（`--pat-name` 默认 `feedstock-connector-<hostname>`） |
| 登录 | `--username <name>`、`--password-file <path>`、`--password-stdin`、`--new-password-file <path>` | 环境变量 `FEEDSTOCK_USERNAME`；密码只从文件、stdin 或交互式提示读取，不接受环境变量或命令行明文；`--new-password-file` 仅用于账户被要求改密时 |
| TLS | `--tls-cert-file <path>`、`--tls-key-file <path>` | 两者同时提供则走已有证书校验路径；都不传则自动申请 |
| 模式 | `--non-interactive`、`--help`/`-h` | 非交互下下载 CA 必须显式提供 `--ca-fingerprint` 或 `--ca-file`；`--ca-source system` 为显式选择 |

常用组合示例（占位符 `<...>` 需替换）：

```sh
# 1) 已有 PAT + 新建连接器 + 从中心下载 CA 并核对指纹 + 自动申请证书
feedstock-connector setup --non-interactive \
  --install-dir /etc/feedstock/connector \
  --center-url https://center.example.internal:9043 \
  --ca-fingerprint <64位小写hex> \
  --pat-file /run/secrets/feedstock-pat \
  --listen-host 0.0.0.0 --listen-port 9044 --mcp-port 9045 \
  --external-ip 192.168.1.20 \
  --public-fetch-origin https://connector.example.internal:9044 \
  --extra-san dns:connector.example.internal \
  --storage-dir /var/lib/feedstock-connector

# 2) 使用数据源账户登录，创建 PAT 与连接器（密码从文件读取；被要求改密时额外传 --new-password-file）
feedstock-connector setup --non-interactive \
  --install-dir /etc/feedstock/connector \
  --center-url https://center.example.internal:9043 \
  --ca-file /etc/feedstock/installer/ca.crt \
  --username alice --password-file /run/secrets/center-password \
  --listen-host 0.0.0.0 --listen-port 9044

# 3) 复用已有连接器（owner 必须是当前账户）+ 已有 PAT + 已有 TLS 证书
feedstock-connector setup --non-interactive \
  --install-dir /etc/feedstock/connector \
  --center-url https://center.example.internal:9043 \
  --ca-file /etc/feedstock/installer/ca.crt \
  --pat-file /run/secrets/feedstock-pat \
  --connector-id <uuid> --connector-credential-file /run/secrets/connector-credential \
  --tls-cert-file /etc/feedstock/certs/connector.crt --tls-key-file /etc/feedstock/certs/connector.key \
  --listen-host 0.0.0.0 --listen-port 9044

# 4) 使用系统信任库（部署 CA 已安装到操作系统受信任根）
feedstock-connector setup --non-interactive \
  --install-dir /etc/feedstock/connector \
  --center-url https://center.example.internal:9043 \
  --ca-source system --pat-file /run/secrets/feedstock-pat \
  --listen-host 0.0.0.0 --listen-port 9044
```

密码输入示例：`--password-file` 读取单行密码（去掉行尾换行，保留其余字符）；`--password-stdin` 从 stdin 读取单行密码，适合 `... --password-stdin < /run/secrets/pw` 或管道。`--pat` 与 `--connector-credential` 会出现在进程参数/命令历史中，自动化应优先使用文件或环境变量。

## 5. CA 指纹核对与系统信任

部署 CA 指纹唯一规范为**证书 DER 编码的 SHA-256 小写十六进制**（64 字符、无冒号、无前缀）；定义与跨语言实现见 [ADR 0011](adr/0011-deployment-ca-and-connector-enrollment.md) 第 5.1 节。用户输入可带大写、冒号或 `sha256:` 前缀，setup 会规范化后再比较。

### 5.1 从中心下载（默认）

1. setup 以未验证 TLS 的单个 `GET /api/v1/ca` 引导下载部署 CA（此时还没有可信锚），随后解析 PEM、独立计算首张证书指纹。
2. 先要求响应头 `X-Feedstock-CA-SHA256` 与响应体首张证书独立计算的指纹一致，否则拒绝。
3. 再与调用方提供的期望指纹核对：`--ca-fingerprint` / `FEEDSTOCK_CA_FINGERPRINT`；交互模式下也可显示指纹后由用户输入该指纹或 `yes` 确认已与安装器输出核对一致。**仅下载成功不构成信任**；非交互模式未提供期望指纹是非交互输入错误（退出码 2）。
4. 确认后写入 `secrets/ca.crt`，并立即用该 CA 校验中心 TLS（`GET /api/v1/health`）；之后所有登录、PAT、连接器与签发调用都在校验 TLS 的连接上进行。
5. 若中心未配置部署 CA，`/api/v1/ca` 返回 `503 connector.certificate_unavailable`；setup 提示改用 `--ca-file` 或联系管理员配置 `CONNECTOR_CA_CERT_FILE`，不会写入信任或配置。

### 5.2 已有 CA 文件

`--ca-file <path>`（或 `FEEDSTOCK_CA_FILE`，或 `--ca-source file` + 文件）直接指定信任锚：

- 文件必须只包含 `CERTIFICATE` 块，签发 CA 在首、上级/根在后；可含 CRLF 换行。
- setup 计算并显示首张证书指纹；提供 `--ca-fingerprint` 时必须一致；交互模式无期望指纹时要求用户输入指纹或 `yes` 确认。
- 确认后复制为 `secrets/ca.crt`（`0600`），并用于中心 TLS 校验。非交互模式显式提供 CA 文件即视为完成信任引导，不要求额外 `--ca-source`。

### 5.3 系统信任库

`--ca-source system` 使用操作系统信任库验证中心 TLS，不写入 `ca_cert_file`：

- 前提：部署 CA 已由安装器或管理员安装到操作系统受信任根，且中心提供 `GET /api/v1/ca`（用于校验签发/已有证书的 CA 链与指纹）。
- setup 先用系统信任库校验中心 TLS 并做健康检查，再通过已验证 TLS 获取 `/api/v1/ca`；若 `/api/v1/ca` 返回 503 则失败并提示改用 `--ca-file` 或 `--ca-fingerprint`。
- 系统信任库未包含该 CA 时 TLS 校验直接失败，不会回退为跳过校验。

### 5.4 系统信任（默认处理）

部署 CA 系统信任由**直接 setup**、**Linux 容器/独立包安装器**与**Windows 安装器**默认处理；安装器调用 setup 时传 `--no-install-system-ca`，由安装器在宿主侧统一检查/确认/安装，避免重复提示。容器形态下信任安装始终在宿主机执行（不进入容器）。

**行为**：

1. 先检查部署 CA 是否已受系统信任；已信任则提示已信任/无需安装，不提示确认、不修改系统信任。
2. 未信任时：
   - 交互模式：中文提示“系统信任：未检测到部署 CA 已受信任。是否尝试把部署 CA 安装到系统信任库？（默认是；可能需要 root/管理员权限）[Y/n]”，**默认是**；确认后请求权限安装并复检；回答否时输出未安装与手工命令，继续完成配置/安装。
   - 非交互模式：尝试安装（Linux 仅 root 或 `sudo -n`，不等待密码；Windows 当前用户根，管理员时本机根），失败/无权限时警告+手工命令并继续，不误报已安装。
3. 显式选项：`--install-system-ca`（显式安装，不再询问确认；交互 TTY 下允许 `sudo` 提示密码）、`--no-install-system-ca`（真正跳过检查与安装，输出“已跳过/未检查”，不误报已信任）；两者互斥。Linux 安装器对应 `--trust-system-ca`/`--no-trust-system-ca`（及 `CONNECTOR_INSTALL_TRUST_CA=1|0`），Windows 安装器对应 `-TrustSystemCa`/`-NoTrustSystemCa`（及 `CONNECTOR_INSTALL_TRUST_CA`）。显式跳过（含 `CENTER_INSTALL_TRUST_CA=0`）均不读取系统 bundle/证书存储，仍给出手工命令，`install.env` 记录 `CA_TRUST_STATE=skipped`。
   交互确认空回车=默认是；EOF/读取失败（含密码/PAT 等其他交互输入）按取消处理并如实报告，不写入配置、不按默认是安装。
4. CA 文件缺失（`--ca-source system` 等系统信任模式）：跳过自动检查并明确提示“系统信任模式/无本地 CA 文件”，不误报已信任/已安装。
5. 升级/同目录重装即使不运行 setup，只要 `<data>/secrets/ca.crt` 存在也执行检查/确认/安装；已信任则安静通过。`--reconfigure` 时同样由安装器处理。
6. `setup` 摘要的 `系统信任:` 状态准确显示 `已信任` / `已安装` / `未安装`（含原因与 `手工命令:`），安装失败不改变 setup 退出码。

**Linux 支持发行版与锚文件**（锚文件统一为 `feedstock-connector-ca.crt`；不修改浏览器独立 NSS 信任库）：

| 发行版 | 系统 CA bundle | 锚文件与更新命令 |
| --- | --- | --- |
| Debian/Ubuntu | `/etc/ssl/certs/ca-certificates.crt` | `/usr/local/share/ca-certificates/feedstock-connector-ca.crt`；`update-ca-certificates` |
| RHEL/Fedora | `/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem`（回退 `/etc/pki/tls/certs/ca-bundle.crt`） | `/etc/pki/ca-trust/source/anchors/feedstock-connector-ca.crt`；`update-ca-trust extract` |
| SUSE | `/etc/ssl/ca-bundle.pem` | `/etc/pki/trust/anchors/feedstock-connector-ca.crt`；`update-ca-certificates` |
| Arch | `/etc/ca-certificates/extracted/tls-ca-bundle.pem` | `/etc/ca-certificates/trust-source/anchors/feedstock-connector-ca.crt`；`trust extract-compat` |
| Alpine | `/etc/ssl/cert.pem` | `/usr/local/share/ca-certificates/feedstock-connector-ca.crt`；`update-ca-certificates` |

- 检查优先用 `openssl verify` 校验 CA 首张证书对系统 CA bundle；`openssl` 或系统 bundle 不可用时回退比对已安装锚文件内容；无法确认视为未信任。
- 安装复制锚文件并运行对应更新命令，随后复检；复制/更新/复检失败均如实返回未安装、原因与手工命令（如 `sudo install -m 0644 "<ca.crt>" "<anchor>" && sudo update-ca-certificates`）。
- Windows：计算 CA 证书 SHA-1 指纹，检查 `CurrentUser\Root` 与 `LocalMachine\Root`；任一包含即已信任。普通用户用 `certutil -user -addstore Root <ca.crt>` 安装到当前用户根（不弹 UAC、不要求管理员）；安装器已提升为管理员时用 `certutil -addstore Root <ca.crt>` 安装到本机根；安装后通过证书存储复检。
- 其他平台：不支持自动安装，输出手工导入命令。
- 浏览器可能需重启或单独导入 NSS 信任；本工具不修改浏览器信任库。

### 5.5 CLI 手动下载与信任（`ca download` / `ca trust`）

已有配置好实例的主机（含容器/独立包/Windows）可在宿主侧手动下载并信任部署 CA；不要求连接器运行，不恢复 Web `/system/ca`，不修改实例 CA。`--home <安装目录>` 可选择实例。

```sh
feedstock-connector ca download [--out <文件>] [--force] [--json]
feedstock-connector ca trust [--yes] [--json]
```

- **CA 来源**：优先 `<data>/secrets/ca.crt`；缺失时从实例配置中心 `GET /api/v1/ca` 获取，并用实例 CA 或系统信任校验 TLS；校验响应头 `X-Feedstock-CA-SHA256` 与响应体证书 SHA-256 一致后才使用。本地 CA 存在时离线可用。
- **`ca download`**：默认写入当前目录 `feedstock-deployment-ca.crt`；`--out <文件>` 为精确路径（父目录自动创建）；目标已存在默认失败（退出 1），`--force` 原子覆盖且不写穿符号链接；不覆盖实例 CA。只写本机文件，不修改系统信任。`--json` 字段：`ca_file`（绝对路径）、`sha256`（证书 SHA-256 指纹）、`source`（`instance`/`center`）、`bytes`。
- **`ca trust`**：先检查系统是否已信任；已信任输出 `already_trusted` 并退出 0（不提示、不修改）。未信任时交互确认（默认是，空回车=是）；EOF/读取失败按取消处理并退出 1；`--yes` 跳过确认；标准输入非 TTY 且未传 `--yes` 时不等待输入，退出 2 并提示加 `--yes`。`--yes` 下 Linux 非 root 以 `sudo -n` 尝试，失败给出手工命令并退出 1；交互 TTY 允许 `sudo` 提示密码；Windows 当前用户根（管理员时本机根）；安装后复检。从中心获取 CA 时保存稳定副本到 `<data>/deployment-ca.crt`（不覆盖 `secrets/ca.crt`），失败/拒绝/非 TTY/EOF 的 `manual_command` 与 `ca_file` 指向该持久路径，进程退出后仍可使用。`--json` 字段：`ca_file`（本次使用的 CA 文件绝对路径；本地优先；中心获取时为中心 CA 的稳定副本 `<data>/deployment-ca.crt`）、`ca_fingerprint`、`platform`（Linux 为 `linux`，Windows 为 `windows`）、`trusted`（布尔）、`action`（`already_trusted`/`installed`/`failed`）、`store`、`manual_command`（失败时为命令，否则 `null`）、`message`。
- **退出码**：`0` 导出成功/已信任/安装并复检成功；`1` 导出目标已存在（未加 `--force`）、目标不可写，或安装/复检失败（含交互拒绝）；`2` 用法错误、实例未配置、CA 不可用（本地与中心均不可用）、非 TTY 未加 `--yes`。
- 不提供 `ca status`；容器形态在宿主侧执行（不进入容器），Windows 由实例控制入口/全局 CLI 在宿主执行。

CA 轮换需要重新分发新 CA 并更新指纹；连接器与客户端需要重新信任。

## 6. 账户、所有权与凭据

- **必须使用连接器所属数据源账户**：连接器与 PAT 都归属该账户；首次成功接入的项目所有者也是该账户。不要使用管理员账号或共享服务账号登录或创建 PAT。交互模式在登录前与用户名提示中明确说明这一点。
- **登录与会话**：登录调用 `POST /api/v1/auth/login`（`--username` + 密码；密码只从 `--password-file`、`--password-stdin` 或交互式不回显提示读取）。登录响应要求改密时（`password_change_required`），setup 引导修改密码（交互两次输入并校验策略，非交互使用 `--new-password-file`），随后用新密码重新登录。setup 不在磁盘、配置、日志或输出中保存密码。
- **PAT 创建**：未提供可用 PAT 时，setup 在验证连接器所有权（复用路径）之后调用 `POST /api/v1/pats/create` 创建命名 PAT（默认 `feedstock-connector-<hostname>`，`--pat-name` 可覆盖），把只返回一次的 token 写入独立 `0600` 文件，不打印 token，仅显示名称、有效期与文件路径。
- **PAT 延期**：setup 生成的 PAT 是普通个人令牌（默认 30 天）。持有人可在中心 Web 的个人令牌页对尚未过期的 PAT 原地延期（token 不变，有效期按当前到期时间累加）；已过期 PAT 不能延期，需要新建 PAT 并更新 `secrets/pat.txt`。
- **连接器创建**：未提供 `connector_id`/凭据时调用 `POST /api/v1/connectors/create`；返回的 `fsc_...` 凭据只写入 `connector.json`（`0600`），不打印；显示新建的 `connector_id`。
- **复用已有连接器**：必须同时提供 `--connector-id` 与 `--connector-credential`/`--connector-credential-file`。setup 以当前 PAT 或登录会话调用 `POST /api/v1/connectors/detail` 并比较 `owner.user_id` 与当前账户：
  - 非所有者：中心按不可见返回 `404`，setup 拒绝并提示改用所有者账户。
  - 管理员：中心可返回他人连接器详情，但 setup 仍要求 `owner.user_id` 等于当前账户；不一致时明确拒绝，**管理员不能借 setup 复用/接管他人连接器、转移所有权或获取他人凭据明文**；setup 也不调用凭据重置/撤销接口。
  - 复用且需要登录时，所有权先于 PAT 创建校验；不匹配时不会创建 PAT、连接器或证书，也不会写入文件。
- **已有 PAT**：`--pat`、`--pat-file`、`FEEDSTOCK_PAT`、`FEEDSTOCK_PAT_FILE` 均可；setup 先用 `POST /api/v1/auth/me` 校验 PAT 并确定当前账户，再执行所有权校验。提供已有 PAT 时跳过登录与改密流程；若该 PAT 所属账户处于“必须改密”状态，后续接口返回 `403 auth.password_change_required`，setup 提示先用该账户登录改密（或不带 `--pat` 运行 setup）。
- **命名与归属**：setup 创建的 PAT 与连接器均归属当前账户；不会使用管理员权限代创建、不会为他人创建 PAT 或连接器。若当前账户是系统管理员，setup 会额外提示确认它是连接器所属数据源账户；管理员账户只在其本身就是所有者时才能复用或新建。

## 7. PAT 文件与 `ingest`

- setup 把 PAT 写入 `<pat-output-file>`（默认 `secrets/pat.txt`，`0600`），内容为单个 token 加换行；`connector.json` 与服务启动配置**不包含 PAT**。PAT 文件位置固定为 `<data>/secrets/pat.txt`（`<data>` 为 `connector.json` 所在目录，不随自定义 `storage_dir` 改变）；读取时跟随符号链接并要求最终为可读普通文件，内容为单个不含空白/控制字符的令牌（≤4096 字节）。
- 安装后的接入使用宿主机 agent CLI：`feedstock-connector-agent --work-root <数据目录> validate|ingest --request <ingest-request.json>`。实例只由 `--work-root` 选择（工作根即包含 `connector.json` 与 `secrets/pat.txt` 的数据目录）；agent CLI 自行读取工作根中的配置、PAT 与 CA，不读取 `install.env`、当前实例指针或环境变量，**不接受** `--config`/`--pat`/`--pat-file`/`--home`，也没有直跑模式；工作根不可用、配置/PAT/CA 不可读等统一提示由运维处理（退出 2），不回显路径或凭据。
- `validate` 只读、离线运行接入预检，不要求 `--work-root`；`ingest` 必须提供 `--work-root`，提交前自动运行同一套预检，有错误直接拒绝、不提交，不提供跳过预检的开关。`download` 必须提供 `--work-root`。完整命令、退出码与容器映射规则见 [connector.md](connector.md) 第 6.6 节与 [data-governance.md](data-governance.md) 第 7 节。
- PAT 文件同时是本地 MCP `/mcp` 与 agent CLI 接入/下载使用的凭据：`mcp config --client` 把该 PAT 写入可直接粘贴的 `mcpServers` 客户端 JSON（`url` 为 `http://127.0.0.1:<mcp_port>/mcp`，`headers.Authorization`，无 `type`、无 CA 字段；按设计明文输出，需保护），`--json` 同时提供完整诊断字段（`ca_file`/`ca_fingerprint` 供 agent CLI HTTPS 与手动 CA 信任）；agent CLI 通过 `--work-root` 自动读取 `<工作根>/secrets/pat.txt`。轮换 PAT 后立即生效，客户端配置中的 PAT 需同步更新（重新运行 `feedstock-connector mcp config --client`）。
- 推荐用法（避免 PAT 进入命令行参数、shell 历史或日志）：

  ```sh
  # 安装布局（推荐）：agent CLI 从工作根内部读取配置与 PAT
  feedstock-connector-agent --work-root /etc/feedstock/connector/data validate --request request.json
  feedstock-connector-agent --work-root /etc/feedstock/connector/data ingest --request request.json
  ```

- 首次接入与后续管理性接入都应使用项目/数据所属账户的 PAT，确保项目所有者正确；共享服务账号不能替代数据所有者完成首次接入。`setup` 生成的 PAT 文件由 agent CLI 从工作根自动读取；MCP 工具与 agent CLI 输出不包含该 PAT 或 CA 信息，只有运维命令 `mcp config`/`ca` 按设计可输出。
- `ingest` 的请求文件是连接器主机上的文件；`local_disk_path` 使用连接器主机上的绝对路径（容器形态相对路径按当前工作目录解析；`/data` 或 `/data/...` 保持原样）。容器形态把宿主普通可读文件复制到 `<data>/.ingest-tmp/<任务ID>/` 并改写请求中的 `local_disk_path` 后经 serve 本地 API 提交，不挂载宿主源文件；独立包/Windows 直接读取宿主路径。详见 [connector.md](connector.md) 第 6.4 节与 [data-governance.md](data-governance.md) 第 7.3 节。
- **已知限制**：归属要求由流程与 `setup` 的 owner 校验保证；中心 `POST /api/v1/connector/ingest` 不额外做服务端“连接器 owner == PAT 所属用户”校验。首次接入后应核对项目 `owner`（见 [data-governance.md](data-governance.md) 第 7.1 节）。

## 8. TLS 证书：自动签发、已有证书与组织 CA

### 8.1 自动向部署 CA 申请（默认）

1. setup 在本机用 Go 密码库（`crypto/rsa`、`crypto/x509`）生成 RSA 2048 密钥对，只把 SPKI 公钥 PEM（`BEGIN PUBLIC KEY`）与 SAN 列表发给中心，私钥不出本机。
2. SAN 由连接器自动派生，用户无需填写；只允许通过 `--extra-san`/`extra_sans` 追加可选的额外 SAN：
   - 始终包含 loopback：`dns:localhost`、`ip:127.0.0.1`（以及实际使用的其他 loopback 地址，如 `::1`）。
   - 自动连接器域名：`<SHA-256(connector_id) 小写 hex 前 8 位>.feedstock-connector.internal`；连接器创建/复用确定 `connector_id` 后计算。中心默认允许 `feedstock-connector.internal` 后缀。
   - `external_ip`（默认 `127.0.0.1`）与 `extra_sans` 中的可选 SAN。
   - `public_fetch_origin` 的主机必须在上述 SAN 集合中（loopback、自动连接器域名、`external_ip` 或额外 SAN）；`https://127.0.0.1:<port>` 默认可用。
   - `listen_host` 为非通配地址时加入该主机/IP（`0.0.0.0`/`::` 不加入）。
   - `local_api_url` 的主机必须是 loopback，或已被上述 SAN 覆盖；否则作为输入错误拒绝，避免证书 SAN 与本地调用地址不一致。
   - SAN 规范化：DNS 小写 LDH（无通配符、尾点、端口、下划线），IPv4 点分十进制，IPv6 压缩小写；IPv4-mapped IPv6 归一为 IPv4；最多 8 项。
3. 调用 `POST /api/v1/connectors/certificate/issue?connector_id=<uuid>`（`Authorization: Bearer <PAT>`）。
4. 写入前校验证书响应（见 [响应 schema](../spec/schemas/connector-certificate-response.json) 与 [ADR 0011](adr/0011-deployment-ca-and-connector-enrollment.md) 第 5.2 节）：响应字段与版本、`ca_certificate_pem` 首张指纹等于已信任部署 CA、叶子证书链到该 CA、`CA:FALSE`、EKU 含 `serverAuth`、SAN 与请求集合完全一致、`fingerprint_sha256` 等于独立计算值、`expires_at` 等于叶子 `notAfter`、叶子公钥与本机私钥匹配、证书在有效期内。全部通过后才以 `0600` 写入 `tls.crt`/`tls.key`。
5. 失败不写入证书/私钥/配置，也不降级为跳过校验、明文或自签：
   - `503 connector.certificate_unavailable`：中心未启用签发或 CA 材料不可用；提示改用已有/组织 CA 预签证书（`--tls-cert-file`/`--tls-key-file`）或由管理员启用 `CONNECTOR_CA_CERT_FILE` 与 `CONNECTOR_CA_KEY_FILE`。
   - `422 connector.certificate_san_not_allowed`：逐项显示被拒 SAN 与原因（`center_identity`/`reserved_name`/`not_allowed`），提示改用 loopback、部署域名下独立连接器主机名、允许域/CIDR 内的主机 IP，或已有证书（见第 10 节）。
   - `404 resource.not_found`：连接器不存在或当前账户非所有者；提示使用所有者账户。
   - 其他验证失败（指纹、CA、SAN、密钥、有效期、响应格式）给出具体原因并中止。

### 8.2 已有证书与组织 CA（可选路径）

使用 `--tls-cert-file <path> --tls-key-file <path>` 时 setup 不调用签发接口，改为校验证书与私钥：

- 证书链到已信任 CA（`ca_certificate` 信任锚来自下载、`--ca-file` 或系统信任模式取得的 `/api/v1/ca`）；支持“签发 CA 在首、上级/根在后”的证书链。证书须覆盖 setup 自动派生的全部必需 SAN，包括自动连接器域名；用外部/组织 CA 预签时请先生成连接器以取得 `connector_id`，并把 `<hash>.feedstock-connector.internal`、`external_ip` 与 loopback 加入证书 SAN。
- 叶子为 `CA:FALSE`；若存在扩展密钥用法则必须包含 `serverAuth`；证书在有效期内；私钥未加密且为 RSA 2048/3072/4096 或 ECDSA P-256/P-384；证书公钥与私钥匹配；证书 SAN **覆盖**全部必需 SAN（允许组织证书携带额外 SAN）。
- 校验通过后把证书与私钥复制到 `secrets/tls.crt`、`secrets/tls.key`（`0600`），配置指向复制后的文件；不把私钥发给中心。

组织 CA 场景的三种用法：

| 中心配置 | 连接器证书获取方式 |
| --- | --- |
| 组织 CA 证书 + 私钥（启用签发） | 直接使用自动申请路径（SAN 策略仍由中心裁决） |
| 仅组织 CA 证书（无 CA 私钥，签发关闭） | 用组织预签/外部签发的证书与私钥，传 `--tls-cert-file`/`--tls-key-file`；`--ca-file` 提供组织 CA 信任链 |
| 未配置 `GET /api/v1/ca` | 仍可用 `--ca-file` + 已有证书路径；下载模式会因 `/ca` 不可用而明确失败 |

**不提供**“仅生成密钥并输出待签公钥/CSR”的单步模式：如需组织 CA 人工签发，请先用组织流程或外部工具生成密钥/CSR 并取得证书，再运行 `setup --tls-cert-file ... --tls-key-file ...`；或直接调用中心签发接口（自行保存返回证书与本地私钥）。已有证书路径同样执行完整校验，不跳过、不降级。

### 8.3 续期与轮换

- 连接器证书续期：停掉现有连接器（或改用另一端口）后重新运行 setup，重新向部署 CA 申请叶子证书（同一 CA 下客户端信任不变）。
- 重新运行 setup 时若复用同一个 `connector_id`/凭据与已有 PAT，可保持连接器身份与 PAT 不变，只轮换证书（或同时轮换监听/存储配置）；不传复用参数时会新建连接器与 PAT。
- 部署 CA 轮换不在线进行：需重新分发新 CA、更新客户端信任与指纹；setup 不会自动信任新 CA，仍要求指纹核对。

## 9. Windows 与跨平台说明

- 路径：setup 使用 Go `path/filepath` 解析安装目录、配置、秘密文件与存储路径，Windows 下遵循 `C:\...` 与 `\` 分隔符；带空格路径在生成的下一步命令中以双引号显示，配置使用绝对路径。`--install-dir`、`--config`、`--secrets-dir` 等支持 Windows 绝对/相对路径。
- 权限：秘密文件以 `0600` 写入（Go 文件权限）；在 Windows 上 POSIX 权限位不提供访问控制，需依赖目录 ACL 与用户账户隔离。秘密文件所在目录应仅允许连接器运行用户访问；安装器写入的当前实例指针由 `icacls` 收紧 ACL。
- 交互：密码/PAT/连接器凭据输入使用不回显的终端输入；Windows 终端不支持原始模式时按行读取，不主动回显内容。
- 系统信任：Windows setup 直接执行时同样默认检查 `CurrentUser\Root` 与 `LocalMachine\Root`（SHA-1 指纹）；未信任交互确认（默认是，空回车=是；EOF/读取失败取消）或非交互尝试。普通用户使用 `certutil -user -addstore Root <ca.crt>` 安装到当前用户受信任根（不弹 UAC）；管理员使用 `certutil -addstore Root <ca.crt>` 安装到本机存储；失败/拒绝输出未安装与手工命令并继续。安装器 `-TrustSystemCa`/`-NoTrustSystemCa`、`-SetupArgs` 中的 `--install-system-ca`/`--no-install-system-ca` 映射与 setup `--no-install-system-ca` 与 Linux 一致；显式跳过不检查证书存储并记录 `CA_TRUST_STATE=skipped`。`install.env` 统一记录 `CA_TRUST_STATE`/`CA_TRUST_STORE`，Windows `ca trust` 同样更新。
- 生产端口：Windows 连接器 setup 默认监听 HTTPS `9045`、MCP `9046`；Linux 容器默认 HTTPS `9044`、MCP `9045`；与开发演示 `9443,9444`（MCP `9445,9446`）、人工验收 `9543,9544`（MCP `9545,9546`）等环境端口隔离。可用 `--listen-port`/`--mcp-port`（Windows 安装器 `-ListenPort`/`-McpPort`）显式覆盖；MCP 只绑定 `127.0.0.1`。
- 入口：包根 `feedstock-connector.cmd`/`.ps1` 是应用入口，把 `setup`/`serve` 参数转发到 `bin\feedstock-connector.exe`；安装后 `<InstallDir>\connector.cmd` 是实例控制入口，转发到 `app\bin\feedstock-connector.exe`，PATH 中的全局 `feedstock-connector.cmd` 转发到同目录 `feedstock-connector-cli.exe`（Go 主二进制副本）。全局 CLI 与控制入口支持 `mcp config`（输出本机路径/URL 与 PAT）与 `ca download`/`ca trust`（宿主侧获取/导出/信任部署 CA；`--home`、`--json`、退出码与 Linux 一致），不再提供 `ingest`/`download` 子命令；数据接入与下载由同目录的宿主机 agent CLI `feedstock-connector-agent.exe --work-root <数据目录> guide|validate|ingest|download` 完成。Windows 原生执行需按 [windows-connector-acceptance.md](windows-connector-acceptance.md) 实机验收。`feedstock-connector setup --help` 显示全局简版帮助（完整选项见本文与包内 `feedstock-connector.cmd setup --help`）；直接调用 `<InstallDir>\connector.cmd setup --help` 委托 `app\bin\feedstock-connector.exe setup --help`。Windows 实机安装、证书信任、全局 CLI PATH 与入口转发按 [windows-connector-acceptance.md](windows-connector-acceptance.md) 人工验收；当前自动化仅在 Linux 验证路径逻辑与静态脚本。
- Windows 安装/卸载：运行 `install-connector-windows.cmd` 把包安装到用户目录（默认 `%LOCALAPPDATA%\feedstock-connector`，`-InstallDir` 可指定），首次以引导模式调用 `app\bin\feedstock-connector.exe setup --install-dir <InstallDir>\data --listen-port <端口> --mcp-port <端口>`（并传 `--no-install-system-ca`，由安装器在宿主处理系统信任），保留 `data\` 中的配置与秘密，并以托盘应用后台运行。安装器支持 `-ListenPort`、`-McpPort`、`-TrustSystemCa`/`-NoTrustSystemCa`，以及 `-CliDir`/`-ForceCli`；安装前预检两端口范围/不等/可用，交互冲突重输，setup 后回读 `connector.json` 校准 `CONNECTOR_PORT`/`MCP_PORT`/`install.env`；`-SetupArgs` 中的 `--listen-port`/`--mcp-port` 被拒绝。安装全局 CLI 到用户 PATH 目录（优先 `%LOCALAPPDATA%\Microsoft\WindowsApps`；回退 `<InstallDir>\bin` 并追加 HKCU `Path`）并写入当前实例指针 `%LOCALAPPDATA%\feedstock-connector\current`（当前用户 ACL）。升级未显式传 `-CliDir` 时，若旧 `install.env` 记录的 CLI 位置存在且为本项目 CLI 则沿用该位置；显式 `-CliDir` 以新值为准。卸载使用 `feedstock-connector uninstall`（或 `uninstall-connector-windows.cmd`）：默认保留 `data\`；交互模式会询问是否清除数据（默认否）；`--purge-data`/`-PurgeData` 配合 `--yes`/`-Yes` 非交互删除；`--yes`/`-Yes` 跳过确认；按归属清理本项目全局 CLI、PATH 项、快捷方式与卸载注册项，并仅在当前指针指向本安装时清理全局 CLI 与指针（指针缺失/无效/指向其他安装时保留并提示）。设计见 [design/windows-connector-tray.md](design/windows-connector-tray.md)。
- 不提供 systemd/Windows Service 注册；前台运行与手工服务化示例见 [deployment.md](deployment.md) 第 7.4 节。

## 10. SAN、自动域名、中心访问与 hosts

中心对连接器证书 SAN 做范围裁决（完整规则见 [ADR 0011](adr/0011-deployment-ca-and-connector-enrollment.md) 第 4 节与 [errors.md](../spec/errors.md) 第 3.1 节）：

- loopback（`localhost`、`*.localhost`、`127.0.0.0/8`、`::1`）始终允许，不受中心访问身份限制；同机默认可用。
- 中心自身访问主机名/IP（`WEB_ORIGIN` 主机与中心 TLS 证书中非 loopback SAN）一律拒绝；保留名/IP 拒绝；其余仅允许请求来源 IP、部署允许域名后缀（`CONNECTOR_CERT_ALLOWED_DOMAINS`）与允许 CIDR（`CONNECTOR_CERT_ALLOWED_CIDRS`）。
- 连接器自动派生的证书 SAN 为：loopback、`<SHA-256(connector_id)[:8]>.feedstock-connector.internal`、`external_ip`（默认 `127.0.0.1`）以及 `extra_sans`。`public_fetch_origin` 的主机必须在这个集合内（默认 `https://127.0.0.1:<port>` 的主机 `127.0.0.1` 已包含）；`listen_host` 为非通配地址时也会加入。`--extra-san` 用于追加其他可达地址，需同时满足中心的允许域名或 CIDR 策略。
- `--allowed-cidrs` 是连接器证书的 IP 签发白名单（例如 `10.10.0.51/32,10.10.0.52/32`），不是 mTLS，也不是中心自身证书的额外 SAN。中心自身证书额外 IP SAN 在中心安装器用 `--extra-san-ips` 配置；中心证书 SAN 会反过来成为允许的浏览器 Origin（见 [center-install.md](center-install.md)）。
- 中心连接器访问来源 IP 可能因 NAT/WSL portproxy 与连接器局域网 IP 不同；此时中心需把连接器所在网段加入 `--allowed-cidrs`，自动连接器域名则由默认 `feedstock-connector.internal` 允许。

**同机部署**：`external_ip` 默认 `127.0.0.1`，`public_fetch_origin` 默认 `https://127.0.0.1:<port>`；证书 SAN 自动包含 loopback 与连接器自动域名，中心默认允许该域名后缀。自动域名是可选上报地址；如需通过它访问，请把 `<external_ip> <自动域名>` 加入客户端 hosts。

**跨设备访问**：

- 内网/固定 IP：把 `external_ip` 设为连接器主机可达 IP，并让 `public_fetch_origin` 使用 `https://<该IP>:<port>`；中心把该 IP 或网段加入 `--allowed-cidrs`（或使用中心允许的域名）。
- 独立主机名：`public_fetch_origin` 使用 `https://connector.example.internal:<port>`，并传 `--extra-san dns:connector.example.internal`；中心 `--allowed-domains` 需允许对应域名后缀。也可直接使用连接器自动域名（`--public-fetch-origin https://<hash>.feedstock-connector.internal:<port>`），但该域名需在 DNS/hosts 中指向连接器主机。
- 不要只把 `public_fetch_origin` 改成另一个主机名而不加入 `extra_sans`；setup 会在接触中心前拒绝未包含的主机。若只能使用中心访问主机名/IP（例如中心与连接器同名或同 IP 访问），自动签发会被拒绝；请改用 loopback（同机）或组织 CA 预签证书（证书仍需覆盖全部必需 SAN）。

**浏览器访问中心与连接器**：

- 中心证书的每个 SAN（loopback、`center.feedstock.internal`、`--host`、额外 IP）都会成为中心 Web 允许的浏览器 Origin；通过中心 IP 或域名均可登录和操作 Web，各 origin 的 Cookie 由浏览器按 host-only 隔离，需要分别登录。
- 连接器 `allowed_origins` 默认从中心证书 SAN 推导全部中心 Web origins，可再通过 `--allowed-origins` 手工增加/覆盖；浏览器直连连接器取数时，连接器证书 SAN 必须覆盖实际访问的 IP/域名，且浏览器需信任部署 CA（或手动信任连接器证书）。
- 连接器自动域名或中心域名需要客户端解析时，程序不会修改 hosts；请按以下位置添加 `<IP> <域名>` 解析：
  - Windows：`C:\Windows\System32\drivers\etc\hosts`（一般需 Administrator 编辑）
  - Linux/macOS：`/etc/hosts`
- DNS 解析失败（`ENOTFOUND`/`EAI_AGAIN`）时 setup 也会在错误中提示 hosts 位置；主机名选择 `center.feedstock.internal` 时请在客户端 hosts 添加中心 IP。

## 11. 已知限制与故障排查

已知限制：

- setup 不启动服务、不注册 systemd/Windows Service、不自动续期；续期通过重新运行 setup。安装后的启停、日志与卸载由全局 CLI/实例控制入口负责。
- 不实现 CRL/OCSP/在线吊销与证书查询；不处理 CA 私钥；不提供 CSR/待签公钥单独输出模式。
- 系统信任自动安装覆盖 Linux Debian/Ubuntu、RHEL/Fedora、SUSE、Arch、Alpine（需 root 或 sudo）与 Windows CurrentUser/LocalMachine 根存储；其他平台/权限不足时明确提示未安装与手工命令；容器形态由宿主安装器/`ca trust` 处理，不在容器内执行。显式跳过不执行检查/安装并输出“已跳过/未检查”；交互确认空回车=默认是，EOF/读取失败按取消处理。真实 root/管理员环境下的成功安装路径仍需按验收清单在目标主机补测（自动化使用 fake root/证书存储模拟检查、安装、复检与失败分支，不修改宿主信任）。
- 系统信任检查依赖系统 CA bundle（或锚文件回退）；不修改浏览器独立 NSS 信任库，浏览器可能需重启或单独导入；CA 轮换后需重新运行安装器/`ca trust`。
- `--ca-source system` 依赖 `/api/v1/ca` 可用来获取校验证书链；若中心未暴露 `/ca` 请使用 `--ca-file`。
- 连接器端口与 MCP 端口预检要求端口当前空闲；续期时请先停止旧连接器或选择其他端口。MCP 端口被占用、不可绑定或与 `listen_port` 相同时 setup/启动失败并报明确错误，不自动换端口。
- 重新运行 setup 会原子替换同一路径下的 `connector.json`、`secrets/*` 文件；旧文件不保留备份。
- 中心侧资源不随本地失败自动回滚：若在创建 PAT 或连接器后证书签发/本地写入失败，已创建的 PAT 与连接器仍保留在中心；可复用已有 `connector_id`/凭据重试，或在中心撤销 PAT、重置连接器凭据后重试。
- setup 的当前行为以本文为准；连接器协议与配置字段见 [connector.md](connector.md)，全局 CLI、实例控制入口与安装布局见 [connector.md](connector.md) 第 6–7 节，中心安装与 CA 管理见 [center-install.md](center-install.md)。

常见错误与处理：

| 现象 | 原因与处理 |
| --- | --- |
| `非交互模式不会仅凭下载成功就信任 CA` | 下载模式缺少期望指纹；传 `--ca-fingerprint`（或 `FEEDSTOCK_CA_FINGERPRINT`），或使用 `--ca-file` / `--ca-source system` |
| `CA 指纹不匹配` / `响应头…不一致` | 指纹与中心实际 CA 不符或响应异常；核对安装器输出/CA 文件，确认中心未被替换或篡改 |
| `中心未提供部署 CA（503 connector.certificate_unavailable）` | 中心未配置 `CONNECTOR_CA_CERT_FILE`；用 `--ca-file` 提供 CA 或联系管理员 |
| `中心未启用连接器证书自动签发（503…）` | 中心未同时配置 CA 证书与私钥；改用已有/组织 CA 预签证书或由管理员启用签发 |
| `中心拒绝了请求的 SAN…` | SAN 属于中心身份/保留名/允许范围外；按提示改用 loopback、独立连接器主机名、允许域/CIDR 或已有证书 |
| `public_fetch_origin 的主机不在证书 SAN 中` | 对外主机既不是 loopback/自动连接器域名/`external_ip`，也没有加入 `--extra-san`；改用可达 IP 并设为 `--external-ip`，或显式追加 DNS/IP 额外 SAN |
| 无法解析中心域名（`ENOTFOUND`/`EAI_AGAIN`） | 客户端缺少 hosts/DNS；按错误提示在 Windows `C:\Windows\System32\drivers\etc\hosts` 或 Linux/macOS `/etc/hosts` 添加 `<中心IP> <域名>`，或改用中心 IP |
| 浏览器访问中心 IP/域名时未登录 | 各 Origin 的 host-only Cookie 隔离；在目标 Origin 单独登录；确认该地址在中心证书 SAN 中（额外 IP 用中心 `--extra-san-ips` 并重签） |
| `连接器…属于账户…管理员不能…` / `所有者不是当前登录账户` | 使用了非所有者（含管理员）账户；改用连接器所属数据源账户 |
| `监听端口…已被占用` | 停止占用进程或换 `--listen-port`；续期时先停止旧连接器 |
| `MCP 端口…已被占用` / `MCP 端口不能与连接器监听端口相同` | 停止占用进程或换 `--mcp-port`（或 `CONNECTOR_MCP_PORT`）；设置 `mcp_listen_port` 为不同端口；续期时先停止旧连接器 |
| `无法推导 MCP 端口：listen_port=65535…` | `listen_port + 1` 超出范围；显式传 `--mcp-port` 并用 `--mcp-port` 写入配置 |
| `已有 TLS 证书校验失败：…` | 证书未覆盖实际访问地址、未链到受信任 CA、私钥不匹配、缺少 `serverAuth` 或已过期；修正证书/参数 |
| `系统信任: 未安装…` | 无权限、安装失败或用户拒绝；按输出的手工命令导入 CA，或运行 `feedstock-connector ca trust` |
| `系统信任: 已跳过…` | 使用了 `--no-install-system-ca`/`--no-trust-system-ca`/`CENTER_INSTALL_TRUST_CA=0`/`CONNECTOR_INSTALL_TRUST_CA=0`/`-NoTrustSystemCa`；未检查是否已信任，可运行 `feedstock-connector ca trust` 或按手工命令导入 |
| `系统信任: 已信任…` / `已安装…` | 检查到系统已信任或本次安装并复检通过；无需重复安装 |
| `ca trust` 非 TTY 退出 2 | 标准输入不是终端且未加 `--yes`；改用 `feedstock-connector ca trust --yes`，或手动执行提示的手工命令 |
| `ca trust` 交互 EOF/读取失败退出 1 | 未读取到确认输入，按取消处理且未安装；重试并在提示处输入 `y`/回车或使用 `--yes`；手工命令指向 `<data>/deployment-ca.crt` 或 `secrets/ca.crt`，退出后仍可用 |
| `ca download` 退出 1：目标文件已存在 | 加 `--force` 覆盖，或使用 `--out` 指定其他路径；不会写穿符号链接 |
| `ca download` / `ca trust` 退出 2：CA 不可用 | 本地 `<data>/secrets/ca.crt` 缺失且中心不可达/TLS 校验失败；检查中心与实例 CA，或先把部署 CA 放到 `<data>/secrets/ca.crt` |
| 手工命令中的 CA 路径 | `ca trust` 从中心获取时保存到 `<data>/deployment-ca.crt` 稳定路径，与 `ca download` 输出文件一样在进程退出后可用 |
| `登录失败：用户名或密码错误` | 核对数据源账户与密码；setup 不回显密码，也不会保存密码 |

## 12. 验证

测试使用本地 fake HTTPS 中心与临时目录，不连接真实中心、不使用真实凭据：

```sh
# Go 连接器/agent 测试（含 setup 交互/非交互、CA/TLS、所有权、PAT 文件、agent CLI 接入/下载、本地 MCP 与 mcp config）
bash scripts/run.sh go test ./src/internal/connector/... ./src/internal/agentcli/... ./src/internal/agentguide/... ./src/cmd/feedstock-connector/... ./src/cmd/feedstock-connector-agent/... -count=1

# 仓库根：安装器、包内容、Windows 静态与系统信任测试（不访问网络、不触碰人工验收环境）
bash tests/connector/test-container-install.sh
bash tests/connector/test-standalone-install.sh
bash tests/connector/test-windows-files.sh
bash tests/connector/test-package-content.sh
bash tests/connector/test-center-ca-trust.sh   # 中心安装器信任分支（fake root + fake openssl/sudo/install/update-*）
```

测试覆盖：交互与非交互关键路径、登录与强制改密、创建/复用 PAT 与连接器、owner 不一致（含管理员）、CA 指纹缺失/不符/响应头不一致、`/ca` 503、已有 CA 文件与系统信任、证书签发成功/503/SAN 拒绝/响应不一致/私钥不匹配/过期、已有证书校验、0600 权限、目录不存在/不可写/两端口占用、`--mcp-port`/`CONNECTOR_MCP_PORT`/默认推导/冲突/重配置保留、URL/端口/SAN 校验、Windows 路径逻辑与系统信任命令、agent CLI 工作根加载与容器 `/data` 映射、`validate`/`ingest` 预检与 `download` 对 `<work-root>/secrets/pat.txt` 的读取、输出与错误脱敏；系统信任检查/确认默认是/拒绝/无权限/安装后复检/`--install-system-ca`/`--no-install-system-ca`/Windows certutil/管理员本机存储、安装器与 `ca download`/`ca trust`（已信任/确认/`--yes`/非 TTY/失败/JSON/退出码/容器宿主侧）由 setup/instance Go 测试与 `tests/connector/test-*.sh` 覆盖（使用 fake root 与 fake 命令，不修改宿主系统信任）；全局 CLI/实例控制入口/安装器测试覆盖见 [tests/connector/README.md](../tests/connector/README.md)。

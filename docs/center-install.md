# 中心 Linux 交互式部署与发布包

[返回文档索引](README.md) · [部署与验收手册](deployment.md) · [人工验收环境部署](demo-deploy.md) · [部署 CA 与连接器证书签发 ADR](adr/0011-deployment-ca-and-connector-enrollment.md)

本文说明如何在 Linux 主机上安装、升级和运维 feedstock 中心（Docker Compose）：终端交互式安装器、非交互参数/环境变量、部署 CA 与证书、连接器证书签发开关、初始密码交付、管理入口与发布包。

- 安装器：[scripts/install-center.sh](../scripts/install-center.sh)
- 发布包构建：[scripts/package-center.sh](../scripts/package-center.sh)
- 证书脚本：[scripts/gen-certs.sh](../scripts/gen-certs.sh)
- 基础 Compose：[docker/compose.yaml](../docker/compose.yaml) · 签发覆盖：[docker/compose.connector-ca.yaml](../docker/compose.connector-ca.yaml)

> 仅支持 Linux（含 WSL2）；仅支持 Docker Compose 单机部署。不实现 systemd/HA/备份恢复；不默认使用仓库固定测试 CA，不灌演示数据，不调用 E2E 重置。

---

## 1. 前置条件

| 依赖 | 要求 | 说明 |
| --- | --- | --- |
| 操作系统 | Linux | macOS/Windows 不支持本安装器；WSL2 可用 |
| Docker | Docker 29+，含 `docker compose` 插件 | 安装器会检查 `docker info`；当前用户需可访问 Docker daemon |
| 工具 | `openssl`、`curl`、`tar`、`sha256sum`、`stat`、`chgrp`、`realpath`、`awk`、`sed`、`grep`、`find`、`install`、Bash 4.0+ | 缺少时安装器明确退出并给出安装提示；`ss` 可选（用于端口检查，否则读 `/proc/net/tcp`） |
| 源码 | 仓库当前 HEAD 的已提交快照、源码发布包或离线镜像包 | 从仓库运行时只复制已提交内容；源码包由 `scripts/package-center.sh` 生成，离线镜像包由 `scripts/package-center-offline.sh` 生成 |
| 端口 | 默认中心 HTTPS 端口 `9043` | 默认不占用开发栈 `8443` 与人工验收 `8543`；安装前会检查端口占用 |
| 权限 | 安装目录可写；安装系统信任时需要 root 或 sudo | 安装目录默认 `$HOME/.local/share/feedstock-center`（用户目录，无需 root），可用 `--install-dir` 覆盖 |
| 网络 | 源码包首次安装需拉取或构建镜像；离线镜像包不需要构建网络 | 源码构建来源与现有 Compose 栈相同（Go/npm/Python/模型镜像源），可通过 env 文件中的构建变量覆盖；离线包已包含 center/embedding/数据库镜像 |

源码包解压后不需要目标机安装 Go/Node/npm；镜像构建在容器内完成。离线镜像包直接加载预构建镜像，不包含源码构建上下文。

---

## 2. 快速开始

### 2.1 交互式安装（推荐）

在仓库根目录运行：

```bash
bash scripts/install-center.sh
```

安装器会先用中文逐项提问（默认值放在方括号中，直接回车采用默认值；密码输入不回显），确认后开始安装。完成后输出访问地址、CA 路径/指纹、公开 CA 下载地址、初始密码读取方式与管理命令，**不打印任何密码明文**。

### 2.2 从发布包安装

```bash
bash scripts/package-center.sh
# 产出 tmp/center-package/feedstock-center-<release-version>.tar.gz
tar -xzf tmp/center-package/feedstock-center-<release-version>.tar.gz
cd feedstock-center-<release-version>
bash install-center.sh
```

发布包根目录的 `install-center.sh` 会自动识别发布包，并把安装所需文件复制到 `<安装目录>/app`；也可直接使用非交互参数。离线镜像包的解压与安装方式相同，默认加载包内镜像（见第 11.1 节）。

### 2.3 非交互安装（自动化）

```bash
bash scripts/install-center.sh --non-interactive \
  --install-dir "$HOME/.local/share/feedstock-center" \
  --host center.example.internal \
  --port 9043 \
  --project-name feedstock-center \
  --admin-user admin \
  --tls-mode self-signed \
  --issuance on \
  --allowed-domains center.example.internal \
  --allowed-cidrs 192.168.1.0/24 \
  --trust-system-ca
```

- 非交互模式下，缺失项使用环境变量、已有安装值或默认值；不等待输入。
- 未提供 `--admin-password`/`--admin-password-file`/`CENTER_INSTALL_ADMIN_PASSWORD` 时，初始密码由中心在首次启动时随机生成并写入容器 `/data/admin-initial-password`（`0600`）。
- 自动化读取初始密码：`<安装目录>/center.sh read-password`（显式调用；或按第 7 节从容器内读取）。
- 等价的参数环境变量见第 3 节；例如 `CENTER_INSTALL_NON_INTERACTIVE=1 CENTER_INSTALL_DIR=...`。

### 2.4 隔离示例（与开发/人工验收栈并存）

```bash
bash scripts/install-center.sh --non-interactive \
  --install-dir /tmp/feedstock-center-install \
  --host 127.0.0.1 --port 9043 \
  --project-name feedstock-center-install \
  --tls-mode self-signed --issuance on
```

默认 Compose 项目/网络为 `feedstock-center`（网络名默认同项目名），默认端口 `9043`；持久化数据目录为 `<安装目录>/data/postgres`、`<安装目录>/data/center`。不得使用开发栈/人工验收保留名 `feedstock`、`feedstock-demo`（安装器会拒绝）。

---

## 3. 参数与环境变量

优先级：**命令行参数 > 环境变量 > 已有安装值（同目录重复运行时）> 默认值**。布尔环境变量取 `1/0`（也接受 `true/false`、`yes/no`、`on/off`）；显式空串对 `CENTER_INSTALL_ALLOWED_DOMAINS`、`CENTER_INSTALL_ALLOWED_CIDRS` 表示“留空”，对 `CENTER_INSTALL_ADMIN_PASSWORD` 表示自动生成。

| 命令行参数 | 环境变量 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `--install-dir <目录>` | `CENTER_INSTALL_DIR` | `$HOME/.local/share/feedstock-center` | 安装目录；须为空目录、已有安装目录，或仅含失败安装残留的已知条目 |
| `--host <DNS/IP>` | `CENTER_INSTALL_HOST` | `localhost` | 访问主机（DNS 或 IPv4/IPv6）；写入中心证书 SAN 与主 `WEB_ORIGIN`；证书还始终包含 loopback 与 `center.feedstock.internal`；不接受协议/端口/路径/通配符；`0.0.0.0`、`::` 拒绝 |
| `--port <端口>` | `CENTER_INSTALL_PORT` | `9043` | 中心 HTTPS 宿主机端口（容器内固定 8443）；默认避开开发 8443 与人工验收 8543 |
| `--project-name <名称>` | `CENTER_INSTALL_PROJECT` | `feedstock-center` | Compose 项目名（小写字母/数字/`_`/`-`，1..48 位）；禁止 `feedstock`、`feedstock-demo` |
| `--network <名称>` | `CENTER_INSTALL_NETWORK` | 同项目名 | Compose 网络名；禁止保留名；已有安装不可更改 |
| `--admin-user <用户名>` | `CENTER_INSTALL_ADMIN_USER` | `admin` | 管理员用户名；`A-Za-z0-9_.-`，1..64 位 |
| `--admin-password <密码>` | `CENTER_INSTALL_ADMIN_PASSWORD` | 空（自动生成） | 管理员初始密码；仅首次初始化有效；须为可打印 ASCII、≥8 位、含字母与数字；与密码文件二选一 |
| `--admin-password-file <文件>` | `CENTER_INSTALL_ADMIN_PASSWORD_FILE` | 空 | 从文件首行读取初始密码（去掉末尾换行）；不打印内容 |
| `--tls-mode <self-signed\|org-ca>` | `CENTER_INSTALL_TLS_MODE` | `self-signed` | TLS 模式；`self-signed` 生成部署独占 CA；`org-ca` 使用组织 CA/预签证书 |
| `--ca-cert <PEM>` | `CENTER_INSTALL_CA_CERT` | 空 | 组织 CA 证书/信任链（签发 CA 在首张）；`org-ca` 首次安装必填 |
| `--ca-key <PEM>` | `CENTER_INSTALL_CA_KEY` | 空 | 组织 CA 私钥；用于签发中心证书和/或启用连接器证书签发；支持未加密 RSA/ECDSA/Ed25519，加密私钥不支持 |
| `--tls-cert <PEM>` | `CENTER_INSTALL_TLS_CERT` | 空 | 预签发的中心 TLS 证书；与 `--tls-key` 成对 |
| `--tls-key <PEM>` | `CENTER_INSTALL_TLS_KEY` | 空 | 预签发的中心 TLS 私钥；与 `--tls-cert` 成对 |
| `--issuance <auto\|on\|off>` | `CENTER_INSTALL_ISSUANCE` | `auto` | 连接器证书签发开关；`auto`：`self-signed` 开启，`org-ca` 关闭；已有安装且模式未变时沿用既有开关 |
| `--allowed-domains <列表>` | `CENTER_INSTALL_ALLOWED_DOMAINS` | 访问主机为 DNS 且非 loopback 时含该主机，并始终含 `feedstock-connector.internal` | 允许签发的部署域名后缀（逗号分隔、小写 LDH、不含通配符/前导点/端口）；子域按 `.` 边界允许；默认允许连接器自动域名后缀 |
| `--allowed-cidrs <列表>` | `CENTER_INSTALL_ALLOWED_CIDRS` | 空 | 允许签发的连接器网段 CIDR（逗号分隔）；禁止 `0.0.0.0/0`、`::/0`；这是连接器证书 IP SAN 白名单，不是 mTLS |
| `--extra-san-ips <列表>` | `CENTER_EXTRA_SAN_IPS` | 空 | 中心自身证书的额外固定 IP SAN（逗号分隔，IPv4/IPv6 字面量；例如 `10.10.0.5,10.10.0.6`）；仅安装器生成/重签中心证书时生效；这些 IP 也会成为允许的中心 Web origins |
| `--cert-ttl <时长>` | `CENTER_INSTALL_CERT_TTL` | `720h` | 连接器证书有效期；`1h..8760h`（也接受整数秒） |
| `--max-sans <1..8>` | `CENTER_INSTALL_MAX_SANS` | `8` | 单次签发最大 SAN 数 |
| `--trust-system-ca` / `--no-trust-system-ca` | `CENTER_INSTALL_TRUST_CA=1\|0` | 自动检查；未信任时交互确认默认是，非交互尝试安装 | 部署 CA 系统信任：`--trust-system-ca` 显式安装（不再询问确认），`--no-trust-system-ca` 真正跳过检查与安装（不读系统 bundle，输出“已跳过/未检查”，记录 `CA_TRUST_STATE=skipped`）；未设置时先检查已信任（已信任不提示），未信任时交互确认（默认是，空回车=是；EOF/读取失败取消）或非交互尝试安装（仅 root 或 `sudo -n`）；失败/拒绝警告+手工命令并继续，不阻塞安装 |
| `--no-build` | — | 构建 | 不构建/重建镜像；源码包复用对应版本标签的已有镜像，离线镜像包固定加载包内镜像；源码包/仓库默认构建，离线镜像包默认且只能加载包内镜像 |
| `--force-certs` | `CENTER_INSTALL_FORCE_CERTS=1\|0` | 关 | 强制重签中心证书（CA 不变；用于精确收缩 SAN）；预签证书模式不允许 |
| `--health-timeout <秒>` | `CENTER_INSTALL_HEALTH_TIMEOUT` | `300` | 等待中心健康检查的秒数（1..3600） |
| `--non-interactive` | `CENTER_INSTALL_NON_INTERACTIVE=1` | 交互 | 非交互模式；无 TTY 且未指定时会明确报错提示使用本参数 |

### 3.1 组织 CA 模式组合

| 场景 | 参数 | 签发 | 中心证书来源 |
| --- | --- | --- | --- |
| 组织 CA 提供私钥 | `--tls-mode org-ca --ca-cert <链> --ca-key <key> [--issuance on\|off]` | 可选（需 `--ca-key`） | 安装器调用 `gen-certs.sh` 用组织 CA 签发/重签 |
| 组织 CA 只提供证书（无 CA 私钥） | `--tls-mode org-ca --ca-cert <链> --tls-cert <中心证书> --tls-key <中心私钥> --issuance off` | 强制关闭 | 使用组织预签中心证书；安装器校验证书链、私钥、SAN 与有效期 |
| 组织 CA 私钥 + 预签中心证书 | `--tls-mode org-ca --ca-cert <链> --ca-key <key> --tls-cert <证书> --tls-key <私钥> --issuance on\|off` | 可选 | 使用预签中心证书；CA 私钥仅用于启用签发时挂载 |
| 自签部署 CA | `--tls-mode self-signed [--issuance on\|off]` | 默认开启 | 安装器生成部署独占 CA，并用它签发中心证书 |

- `org-ca` 下若 `--ca-key` 与 `--tls-cert/--tls-key` 都未提供，安装器明确报错；无 CA 私钥时不能启用签发。
- 组织 CA 私钥会复制到 `<安装目录>/app/tmp/certs/ca.key`：启用签发时权限 `0640` 且只读挂载进中心；不启用签发时权限 `0600`、不挂载。
- 组织 CA 证书/信任链应“签发 CA 在前、上级/根 CA 在后”，否则链校验会失败。
- 自签模式不接受 `--ca-cert`/`--ca-key`/`--tls-cert`/`--tls-key`。

---

## 4. 交互步骤

交互模式按以下顺序提问（回车采用方括号中的当前/默认值）：

1. 安装目录（默认 `$HOME/.local/share/feedstock-center`；已有安装会显示当前值）
2. Compose 项目名、网络名（默认 `feedstock-center` / 同项目名）
3. 访问主机（DNS 或 IP，默认 `localhost`）与 HTTPS 端口（默认 `9043`）
4. TLS 模式：`1) 自签部署 CA`（默认）或 `2) 组织 CA`；选组织 CA 时继续询问 CA 证书、CA 私钥；无 CA 私钥时询问中心 TLS 证书/私钥
5. 是否启用连接器证书签发（`self-signed` 默认是；`org-ca` 默认否；已有安装默认沿用）
6. 允许签发的部署域名后缀、连接器网段 CIDR、证书有效期、最大 SAN 数
7. 管理员用户名、初始密码（留空自动生成；输入不回显；已有安装默认保留现有初始密码）
8. 是否构建/重建镜像；部署 CA 系统信任在 CA 准备完成后处理（已信任不提示；未信任时交互确认默认是，或按 `--trust-system-ca`/`--no-trust-system-ca` 显式安装/跳过）
9. 确认开始安装/更新（输入 `n` 取消，不产生更改）

---

## 5. 安装目录布局与 Compose 隔离

安装完成后的目录：

```text
<安装目录>/
  app/                         # 安装/运行文件（源码包为完整源码快照；离线镜像包只含 docker/、scripts/、docs/ 等运行文件）
    docker/
      compose.yaml             # 基础 Compose
      compose.host-data.yaml   # 独立部署覆盖：数据目录绑定到安装目录 data/
      compose.connector-ca.yaml  # 启用签发时的覆盖文件（源码自带）
      compose.ca-only.generated.yaml  # 不启用签发时安装器生成的 CA-only 覆盖
    tmp/
      certs/                   # 部署 CA 与中心证书（目录 0750；证书 0644；私钥 0640/0600）
      logs/                    # 安装与 center.sh up 的日志（0600）
  data/                        # 持久化工作目录（升级保留；down --volumes 删除）
    postgres/                  # PostgreSQL 数据（绑定到容器 /var/lib/postgresql/data）
    center/                    # 中心 /data（初始密码文件等）
  center.env                   # 运行期环境变量（0600；含 JWT/DB 口令等秘密，不打印）
  install.env                  # 非秘密安装状态（项目/网络/端口/主机/CA 指纹/签发开关/信任状态/应用版本/发布版本/commit）
  center.sh                    # 管理入口（status|up|down|logs|info|ca|read-password|--help）
  install-info.txt             # 本次安装的访问地址、CA 指纹、管理命令与初始密码读取方式（非秘密）
  .docker-config/              # 仅当 ~/.docker 不可写时自动创建
```

- **自包含**：运行期容器只挂载 `<安装目录>/data/postgres`、`<安装目录>/data/center` 与证书；应用二进制、Web 静态资源、Go/Python 运行时均在镜像内，`app/` 不挂载进容器（只作为 Compose/脚本/证书/文档与源码构建回退）。不挂载/引用开发工作区；升级时替换 `app/` 但保留 `app/tmp`（证书、日志）与 `data/`。
- **隔离**：`COMPOSE_PROJECT_NAME`、`COMPOSE_NETWORK`、`CENTER_PORT`、镜像标签（`<project>-center:<release-version>`、`<project>-embedding:<release-version>`、`DB_IMAGE`）与数据目录（`CENTER_DATA_DIR`、`CENTER_POSTGRES_DATA_DIR`）均由安装器写入 `center.env`；执行 Compose 时会清除同名环境变量，避免被当前 shell 的开发栈变量覆盖。`db` 服务不发布宿主机端口，仅 Compose 内部网络可达。
- **路径约定**：`app/docker/compose.yaml` 的 `../tmp/certs` 相对路径与构建上下文 `..` 保持仓库布局，因此证书位于 `app/tmp/certs`、构建上下文为 `app/`。
- **不打包/复制**：`tmp/`、`.git`、`.scratch`、`tests/`、测试夹具目录（`src/connector/test/`、`web/test/`）、`node_modules`、构建产物（`web/dist`、`src/connector/dist`）、仓库固定测试 CA、秘密文件与日志不进入安装快照（发布包同样排除）。

Compose 服务与端口：

| 服务 | 端口 | 持久化目录 | 说明 |
| --- | --- | --- | --- |
| `db` | 不发布 | `<安装目录>/data/postgres` | PostgreSQL + pgvector；使用随机数据库口令，仅内部网络可达；容器以安装用户（root 安装时为镜像内 postgres 用户）运行 |
| `embedding` | 不发布 | 无 | 构建 `src/embedding/Dockerfile`；仅内部网络可达 |
| `center` | `<CENTER_PORT>:8443` | `<安装目录>/data/center` | 仅发布中心 HTTPS；只读挂载证书与（启用签发时的）CA 私钥；容器运行用户与数据目录属主一致（root 安装时为镜像内 uid 10001） |

---

## 6. 证书、CA 与信任

### 6.1 自签部署 CA（默认）

安装器为每个安装生成**部署独占**的 CA，不使用仓库固定测试 CA（`CN=feedstock Test CA` 会被安装器拒绝）：

- CA 证书：`CN=feedstock Deployment CA, O=feedstock, OU=Linux Deployment`；RSA 3072；`basicConstraints=critical,CA:TRUE,pathlen:0`；`keyUsage=critical,keyCertSign,cRLSign`；有效期 3650 天（10 年）。
- CA 材料：`app/tmp/certs/ca.crt`（0644）、`app/tmp/certs/ca.key`（启用签发时 0640，不启用时 0600；属组为 `HOST_GID`，与中心容器运行组一致）。
- 中心证书：由 `scripts/gen-certs.sh` 用该 CA 签发，SAN 始终包含 `localhost`、`127.0.0.1`、`center.feedstock.internal`，并加入实际访问主机（DNS 或 IP）与 `--extra-san-ips` 列表；有效期 365 天；位于 `app/tmp/certs/center.crt`（0644）、`center.key`（0640）。
- 主 `WEB_ORIGIN` 为 `https://<访问主机>:<端口>`（默认 `https://localhost:9043`，IPv6 访问主机使用方括号）；访问主机即默认 `localhost`。中心启动时读取 `TLS_CERT_FILE`，把证书中的全部 DNS/IP SAN（loopback、`center.feedstock.internal`、访问主机、`--extra-san-ips`）都作为允许的浏览器 Origin。
- 因此浏览器既可通过默认 `https://localhost:<端口>`，也可通过 `https://center.feedstock.internal:<端口>` 或证书中的固定 IP 登录和操作完整 Web；各 Origin 的 Cookie 由浏览器按 host-only 隔离，**每个 Origin 需要分别登录**。OAuth 回调与写接口 `Origin` 校验接受证书 SAN 推导出的任一 origin。
- 客户端如需通过域名访问中心，请在 hosts 中添加 `<中心IP> center.feedstock.internal`（或所选的 `--host` 域名）；程序不修改 hosts：Windows 为 `C:\Windows\System32\drivers\etc\hosts`，Linux/macOS 为 `/etc/hosts`。安装器输出与 `center.sh info` 会打印该提示和默认域名。

部署 CA 指纹规范（见 [ADR 0011](adr/0011-deployment-ca-and-connector-enrollment.md)）：

```bash
# 规范化指纹 = PEM 首张证书 DER 编码的 SHA-256 小写 hex（64 字符、无冒号、无前缀）
openssl x509 -in app/tmp/certs/ca.crt -outform DER | sha256sum | awk '{print $1}'
```

安装器输出、`center.sh ca`/`info`、`install.env` 的 `CA_FINGERPRINT`、`GET /api/v1/ca` 响应头 `X-Feedstock-CA-SHA256` 与响应体首张证书独立计算的指纹必须一致；安装结束时安装器会自动校验这四项。

### 6.2 连接器证书签发开关与 SAN 策略

- **启用签发（`--issuance on` 或 `self-signed` 默认）**：Compose 叠加 `docker/compose.connector-ca.yaml`，把 `ca.crt`/`ca.key` 以只读方式挂载到容器 `/certs/deploy-ca.crt`、`/certs/deploy-ca.key`，并注入 `CONNECTOR_CA_CERT_FILE`/`CONNECTOR_CA_KEY_FILE`、`CONNECTOR_CERT_TTL`、`CONNECTOR_CERT_ALLOWED_DOMAINS`、`CONNECTOR_CERT_ALLOWED_CIDRS`、`CONNECTOR_CERT_MAX_SANS`。中心据此提供 `POST /api/v1/connectors/certificate/issue`。
- **不启用签发（`--issuance off` 或无 CA 私钥的组织 CA）**：安装器生成 `app/docker/compose.ca-only.generated.yaml`，只设置 `CONNECTOR_CA_CERT_FILE=/certs/ca.crt`、`CONNECTOR_CA_KEY_FILE=""`；基础 Compose 已只读挂载 `ca.crt`，因此 `GET /api/v1/ca` 仍可用，且**不会挂载 CA 私钥**。安装结束会检查容器内不存在 `/certs/deploy-ca.key` 与 `/certs/ca.key`。
- **`GET /api/v1/ca` 始终可用**：自签与组织 CA 模式都会配置部署 CA 证书；安装器启动后校验其返回 200、`Content-Type: application/pem-certificate-chain`、`Cache-Control: no-store`、`X-Feedstock-CA-SHA256` 与响应体首张证书指纹一致、响应体不含私钥。

签发范围与同机取舍（权威规则见 [ADR 0011](adr/0011-deployment-ca-and-connector-enrollment.md)）：

- 默认只允许 loopback（`localhost`、`*.localhost`、`127.0.0.0/8`、`::1`）、请求来源 IP 与 `feedstock-connector.internal`（连接器自动域名 `<SHA-256(connector_id)[:8]>.feedstock-connector.internal`）；`--allowed-domains` 允许部署域名及子域；`--allowed-cidrs` 允许网段。
- 访问主机为非 loopback DNS 时，默认把该主机也写入 `CONNECTOR_CERT_ALLOWED_DOMAINS`，便于使用其子域（如 `connector.<访问主机>`）作为连接器主机名；IP 访问主机或 loopback 时默认只含 `feedstock-connector.internal`；可显式传 `--allowed-domains ""` 清空全部默认允许域名。
- 连接器自动域名由 setup 按 `connector_id` 确定性计算并写入证书 SAN，默认 public fetch origin 则是 `https://127.0.0.1:<端口>`（`external_ip` 默认 `127.0.0.1`）；中心 `--allowed-domains` 默认包含 `feedstock-connector.internal` 即可签发。连接器需要额外主机名/IP 时由 setup 的 `--extra-san` 显式追加，并需落入 `--allowed-domains` 或 `--allowed-cidrs`。
- `--extra-san-ips` 只扩展中心自身证书的 IP SAN，让浏览器/连接器可用固定 IP 访问中心；它不是连接器 SAN 白名单。连接器 IP SAN 的签发白名单仍是 `--allowed-cidrs`。
- **中心自身访问身份（主 `WEB_ORIGIN` 主机与中心证书非 loopback SAN）不能作为连接器 SAN**，即使它等于部署域名或落在允许 CIDR 内；裸访问主机名/IP 会被拒绝，跨设备连接器请使用自动连接器域名、独立子域（如 `connector.<部署域名>`）或允许 CIDR 内且不属于中心身份的主机 IP。
- 本安装器生成的部署 CA **不嵌入 X.509 name constraints**；中心侧 SAN 裁决是权威控制。需要 name constraints 时使用组织 CA 自行配置。
- **WSL2 跨设备访问**：中心在 WSL2 内监听 `0.0.0.0` 并不等于 Windows 宿主机的局域网地址可直接访问；需在 Windows 宿主机把目标端口转发到当前 WSL IP（例如 `netsh interface portproxy add v4tov4 listenaddress=0.0.0.0 listenport=9043 connectaddress=<WSL-IP> connectport=9043`）并放行防火墙。WSL IP 重启可能变化，需重建转发规则，或使用 Windows 11 mirrored 网络。跨设备连接器的 `center_url` 必须使用中心实际可达的 `--host` 地址（或证书中的 `center.feedstock.internal`/额外 IP，并配置相应 hosts），连接器的 `public_fetch_origin`/`external_ip` 则使用连接器自身可达地址；`--host` 或 `--extra-san-ips` 改变后中心证书 SAN/允许的 Web origins 也会变化，需重跑安装器（必要时 `--force-certs`），并把连接器网段/域名加入 `--allowed-cidrs`/`--allowed-domains`。

连接器 `setup` 的信任引导：

- 运行连接器 `setup` 时，必须把中心公开 CA 下载结果与安装器输出的指纹核对一致（或直接使用本机 `app/tmp/certs/ca.crt`），确认后再信任；**仅下载成功不构成信任**。
- 安装器输出的核对值：CA 指纹 `CA_FINGERPRINT`（见 `center.sh ca`/`info`、`install-info.txt`）与 CA 文件 `app/tmp/certs/ca.crt`。
- 未启用签发时，连接器应使用组织预签证书或 `setup` 的已有证书路径；中心签发接口返回 `503 connector.certificate_unavailable`。

### 6.3 系统信任与浏览器

部署 CA 系统信任由中心安装器默认处理（在 CA 生成/校验后、启动 Compose 前）：

1. 先检查部署 CA 首张证书是否已受系统信任（用 `openssl verify` 校验系统 CA bundle；`openssl`/bundle 不可用时回退比对已安装锚文件；无法确认视为未信任）。
2. 已信任：输出已信任/无需安装，不提示、不修改。
3. 未信任：
   - 交互模式：提示“系统信任：未检测到部署 CA 已受信任。是否尝试把部署 CA 安装到系统信任库？（默认是；可能需要 root/sudo）[Y/n]”；默认是；确认后安装并复检；回答否输出未安装与手工命令并继续。
   - 非交互模式：尝试安装（仅 root 或 `sudo -n`，不等待密码）；失败/无权限警告+手工命令并继续完成安装，不阻塞、不误报已安装。
4. 显式选项：`--trust-system-ca`（显式安装，不询问确认）、`--no-trust-system-ca`（真正跳过检查与安装，输出“已跳过/未检查”且不误报已信任）、`CENTER_INSTALL_TRUST_CA=1|0` 等效；交互确认空回车=默认是，EOF/读取失败按取消处理；安装后复检，摘要/`center.sh info`/`install-info.txt` 显示系统信任状态与手工命令。

安装器按发行版把 CA 复制到约定锚文件并运行更新命令（锚文件名保留 `<project>-deploy-ca.crt`）：

| 发行版 | 目标文件 | 更新命令 |
| --- | --- | --- |
| Debian/Ubuntu | `/usr/local/share/ca-certificates/<project>-deploy-ca.crt` | `update-ca-certificates` |
| RHEL/Fedora/CentOS | `/etc/pki/ca-trust/source/anchors/<project>-deploy-ca.crt` | `update-ca-trust extract` |
| Arch | `/etc/ca-certificates/trust-source/anchors/<project>-deploy-ca.crt` | `trust extract-compat` |
| SUSE | `/etc/pki/trust/anchors/<project>-deploy-ca.crt` | `update-ca-certificates` |
| Alpine | `/usr/local/share/ca-certificates/<project>-deploy-ca.crt` | `update-ca-certificates` |

- 复制失败、更新命令失败、复检失败或 sudo 无权限时，输出未安装、原因与手工命令（如 `sudo install -m 0644 "<ca.crt>" "<anchor>" && sudo update-ca-certificates`）；安装器继续完成中心安装，退出码不变。
- 未指定选项且系统未信任时同样走上述默认流程；`--no-trust-system-ca` 不检查也不修改系统信任，`install.env` 记录 `CA_TRUST_STATE=skipped` 与目标 `CA_TRUST_STORE`；`center.sh info` 显示当前状态与目标/实际信任库（`CA_TRUST_STATE`/`CA_TRUST_STORE`）。
- 浏览器（Chrome/Edge 等）可能使用独立信任库（NSS）或需完全重启；必要时按 [部署手册](deployment.md) 第 3.2 节手动导入 `app/tmp/certs/ca.crt`。安装器不自动修改浏览器信任。
- 卸载系统信任（以 Debian/Ubuntu 为例）：`sudo rm /usr/local/share/ca-certificates/<project>-deploy-ca.crt && sudo update-ca-certificates --fresh`；其他发行版删除对应锚点文件并重跑更新命令。
- 连接器主机也可用 `feedstock-connector ca download` 导出同一 CA，并用 `feedstock-connector ca trust` 检查/安装系统信任（见 [connector-setup.md](connector-setup.md) 第 5.5 节）。

### 6.4 重签、轮换与限制

- 中心证书过期或访问主机变化：重新运行安装器（可加 `--force-certs`）用同一 CA 重签，安装器会重建 center 容器加载新证书；CA 不变，客户端/连接器无需重新信任。手动替换证书文件后可用 `center.sh up` 重建 center 容器。
- 部署 CA 轮换：停止中心后删除/移走 `<安装目录>/app/tmp/certs`（**不要删除 `<安装目录>/data`**），重新运行安装器会生成新部署 CA；随后需向所有客户端与连接器重新分发信任并更新指纹；如已安装系统信任，重跑时加 `--trust-system-ca` 更新。
- 不提供 CRL/OCSP/在线吊销或证书查询；部署 CA 轮换和中心证书重签不自动进行。
- 不默认使用仓库固定测试 CA；检测到现有 `ca.crt` 为测试 CA 时安装器报错并要求清理证书目录后重装。

---

## 7. 初始管理员密码

- 未显式提供初始密码时，中心在**首次初始化**时随机生成，并原子写入容器内 `/data/admin-initial-password`（`0600`，位于 `<安装目录>/data/center`）；安装器只显示位置与读取方式，不打印明文。
- 显式提供（`--admin-password`、`--admin-password-file` 或 `CENTER_INSTALL_ADMIN_PASSWORD`）时，密码写入 `<安装目录>/center.env`（`0600`），中心首次初始化后同样写入 `/data/admin-initial-password`。命令行参数可能出现在进程列表中，自动化建议使用密码文件或环境变量。
- 读取方式（按需、交付后建议清理）：

```bash
# 方式 A：显式读取（推荐；仅首次初始化有效）
<安装目录>/center.sh read-password

# 方式 B：容器内读取
docker compose -p <project> --env-file <安装目录>/center.env \
  -f <安装目录>/app/docker/compose.yaml [-f <覆盖文件>] \
  exec center cat /data/admin-initial-password
```

- 首次登录必须改密（`password_change_required=true`）；改密后初始密码文件不再代表当前密码。
- 重复运行安装器不会重置已存在管理员：`ADMIN_INITIAL_PASSWORD`/`ADMIN_USERNAME` 的修改仅对全新数据的首次初始化生效；安装器会给出警告。需要恢复初始密码时使用中心管理员重置密码流程；需要完全重置时按第 10 节删除数据目录。
- 安装器会检查 `/data/admin-initial-password` 权限为 `600`（不读取/不打印内容）。

---

## 8. 管理入口 `center.sh`

安装目录内生成 `<安装目录>/center.sh`，自动读取同目录 `install.env`/`center.env`，可在任意目录运行（如 `$HOME/.local/share/feedstock-center/center.sh status`）。

| 命令 | 说明 |
| --- | --- |
| `status` | 安装信息、健康检查、直接访问检查、容器与数据目录状态；不健康时非零退出 |
| `info` | 访问地址、CA 路径/指纹、公开 CA 地址、签发/系统信任状态、初始密码读取方式、管理命令（不打印密码） |
| `ca` | 输出 `CA_CERT=`、`CA_FINGERPRINT=`、`PUBLIC_CA_URL=`（供脚本/连接器 setup 核对） |
| `up [--no-build] [--timeout <秒>]` | 启动/重启；按安装来源自动构建或加载镜像，重建 center 容器以加载最新证书/配置（数据目录保留）并等待健康检查；`--no-build` 不重建镜像 |
| `down [--volumes]` | 停止并移除容器/网络；默认保留数据目录；`--volumes` 删除 `<安装目录>/data`（永久丢失） |
| `logs [--service center\|db\|embedding] [--lines <n>] [-f\|--follow]` | 查看容器日志（默认 `center`，100 行） |
| `read-password` | 显式读取初始密码到 stdout（仅首次初始化有效；请勿记录/外传） |
| `help` / `--help` | 命令帮助与当前访问地址/CA 指纹/签发状态 |

```bash
$HOME/.local/share/feedstock-center/center.sh --help
$HOME/.local/share/feedstock-center/center.sh status
$HOME/.local/share/feedstock-center/center.sh ca
$HOME/.local/share/feedstock-center/center.sh logs --service center --lines 100
$HOME/.local/share/feedstock-center/center.sh down            # 停止，保留数据目录
$HOME/.local/share/feedstock-center/center.sh up              # 重新启动并等待健康
```

---

## 9. 升级、重建镜像与重启

- **升级/重建镜像**：从新仓库提交或新发布包重新运行安装器（源码仓库为 `scripts/install-center.sh`，发布包解压目录为 `install-center.sh`），保持同一 `--install-dir`；安装器会：
  1. 保留 `app/tmp`（证书、日志）与现有 CA/密钥；
  2. 用新安装文件替换 `app/` 其余内容；
  3. 保留 `center.env` 中的随机 JWT/数据库口令与已有初始密码，除非显式传入新初始密码；
  4. 离线镜像包默认 `docker load` 包内镜像并使用它；源码包默认重新构建镜像（标签随发布版本变化）并 `up -d`；随后重建 center 容器以加载最新证书/配置（单文件 bind mount 需要新容器）；
  5. 保留 `<安装目录>/data` 与连接器/中心数据，不重置数据。
- **仅重启/重建**：`center.sh up`（源码包默认构建，离线镜像包固定加载包内镜像）；仅重启容器不会丢数据。
- **不重建镜像**：`--no-build`；源码包要求对应版本标签的镜像已存在（同版本重复运行或预先构建），否则 Compose 会报镜像缺失，安装器输出诊断与日志位置；离线镜像包本身固定加载包内镜像。
- **已有安装的约束**：`--project-name`/`--network` 不可更改（会切换数据目录/网络，安装器拒绝并提示先清理旧安装）；`--host`/`--port`/`--extra-san-ips` 可改，证书会按新 SAN 重签（CA 不变；原有 SAN 可能保留，需要精确收缩时加 `--force-certs`），允许的 Web origins 随证书 SAN 更新；`--tls-mode` 可切换，会重新准备证书并提示客户端重新信任。
- **系统信任**：重跑时先检查；CA 未变且已信任则安静通过（不提示不重复安装）；若 CA 变化或系统信任缺失，按默认流程（交互确认默认是/非交互尝试）或显式 `--trust-system-ca` 更新；`--no-trust-system-ca` 跳过。
- **发布包升级**：把新发布包解压到新目录，对其 `install-center.sh` 传入原 `--install-dir` 即可；不要从 `<安装目录>/app` 内运行安装器（安装器会拒绝，避免覆盖自身）。

---

## 10. 停止、清理与重置

```bash
# 停止并保留数据（容器/网络移除；data/、CA、env、app/tmp 保留）
<安装目录>/center.sh down

# 停止并删除数据目录（数据库、管理员/授权/审计数据永久丢失，不可恢复）
<安装目录>/center.sh down --volumes
```

彻底清理一个安装：

```bash
<安装目录>/center.sh down --volumes
# 可选：删除项目镜像（标签中的发布版本见 install.env 的 SOURCE_VERSION）
docker image rm <project>-center:<version> <project>-embedding:<version>
# 删除安装目录（含 CA/私钥、env 与安装文件）
rm -rf <安装目录>
```

- 安装器不提供自动重置/清理开关；重置数据必须显式执行 `down --volumes`（或 `docker compose ... down -v`），没有任何隐式重置。
- 删除 `app/tmp` 或整个安装目录不会影响 Docker 数据；`down --volumes` 会同时删除 `<安装目录>/data/postgres` 与 `<安装目录>/data/center`。反过来，仅删除数据目录不会改变 CA/env/初始密码文件编排。
- 系统信任文件、浏览器信任与防火墙/端口转发需按 6.3 节手动清理；不自动回滚。
- 停止后若要保留现场，请勿运行 `down --volumes`；先备份 `app/tmp`（CA/私钥/日志）与 `<安装目录>/data`（本版本不提供备份恢复工具）。

---

## 11. 发布包 `scripts/package-center.sh`

```bash
bash scripts/package-center.sh [--ref <git-ref>] [--out-dir <目录>]
```

- 默认从 `HEAD` 的已提交快照打包（不包含未提交改动；`--ref` 可指定分支/标签/提交）。
- 中心应用版本唯一来源为 `src/cmd/center/VERSION`；发布版本为 `<应用版本>-<短提交>`，项目版本见仓库根 `VERSION`，见 [spec/versioning.md](../spec/versioning.md) 第 5 节。
- 产物：`tmp/center-package/feedstock-center-<release-version>.tar.gz` 与 `package-info.txt`（应用版本、发布版本、项目版本、commit、大小、sha256、文件数、校验结果）。
- 包内顶层目录 `feedstock-center-<release-version>/`，包含 `src/`、`web/`、`docker/`、`scripts/`、`docs/`、`spec/`、`go.mod`/`go.sum`、`.dockerignore`、`README.md`、`AGENTS.md`、顶层 `install-center.sh` 与 `RELEASE-INFO`。
- **不包含**：`tmp/`、`.git`、`.scratch`、`tests/`、测试夹具目录（`src/connector/test/`、`web/test/`，含测试用 PEM 占位文本）、`node_modules`、构建产物（`web/dist`、`src/connector/dist`、`dist-package`）、仓库固定测试 CA（`docker/certs/test-ca.{crt,key}`）、`.env`/`center.env`/`install.env`/`connector.json`、日志与私有密钥块。
- 脚本自动校验：必需文件、禁止项扫描、解压后安装器 `--help`、`bash -n` 脚本语法、无私有密钥块；校验失败非零退出。
- 发布包只用于安装与构建；不含测试与开发工具链，目标机不需要 Go/Node/npm。
- 从解压包安装时，安装器自动识别 `RELEASE-INFO` 并把包内容复制到 `<安装目录>/app`；安装目录不能位于解压包目录内。

### 11.1 离线镜像安装/更新包

源码包不包含镜像，目标机安装时需要构建。运维交付使用离线镜像包：

```bash
bash scripts/package-center-offline.sh [--ref <git-ref>] [--out-dir <目录>] [--rebuild]
```

- 脚本先在临时目录调用 `scripts/package-center.sh` 生成完整源码快照，仅用于构建 `feedstock-center:<release-version>` 与 `feedstock-embedding:<release-version>`；数据库镜像取自 `DB_IMAGE`（默认 `pgvector/pgvector:pg16`，本机缺失时拉取），以稳定标签 `feedstock-postgres:pg16` 保存（不随中心版本变化）；随后 `docker save` 到包内 `images/center.tar`、`images/embedding.tar`、`images/db.tar`，并写入 `images/manifest.env`。
- 最终产物只包含安装/运行所需文件：顶层 `install-center.sh`、`scripts/gen-certs.sh`、`docker/compose.yaml`、`docker/compose.host-data.yaml`、`docker/compose.connector-ca.yaml`、`docs/center-install.md`、`RELEASE-INFO`、`images/`。**不包含** `src/`、`web/`、`spec/`、`go.mod`/`go.sum`、`.dockerignore`、Dockerfile 或 `scripts/package-*.sh` 等源码构建文件。
- 产物：`tmp/center-package-offline/feedstock-center-<release-version>-linux-<arch>.tar.gz`。
- 发布的离线镜像包一定包含已构建好的 center/embedding/数据库镜像：安装器检测到 `images/manifest.env` 后执行 `docker load`，**不再访问构建网络**，也不提供源码构建选项；目标机已存在同架构的对应镜像时直接复用，不重复导入。镜像架构必须与目标主机一致（构建时按当前主机架构）；数据库镜像作为 Compose 内部服务运行，不发布宿主机端口，避免与宿主或其他栈的 5432 冲突。
- 安装/升级命令不变：解压新包，对原 `--install-dir` 重跑 `install-center.sh`；`data/`、证书、随机密钥与初始密码文件保留。离线包固定加载包内镜像。
- 自动复用：脚本按当前发布版本检查已有镜像与最终离线包；当前发布版本的镜像已存在时跳过 Docker 构建，最终离线包已存在时跳过镜像构建与打包；`--rebuild` 强制重建镜像并重新打包。
- 目标机只需 Docker/Compose 与基础工具（`openssl`、`curl`、`tar` 等），不需要 Go/Node/npm；目标机也不具备源码构建能力。
- 离线包不含固定测试 CA、PAT、密钥、数据库或原文；仍由安装器在目标机生成部署 CA 与管理员初始密码。

---

## 12. 错误路径与排障

| 现象 | 诊断与处理 |
| --- | --- |
| 依赖缺失 | 安装器列出缺失命令并退出，给出 Debian/Ubuntu 安装示例；先安装依赖再重跑 |
| Docker 不可用 | `docker info` 失败时提示确认 Docker 已启动且当前用户可访问；`$HOME/.docker` 不可写时自动改用 `<安装目录>/.docker-config` |
| 端口占用 | 安装前检查 `<port>`；被其他进程/Compose 项目占用时明确报错并提示换端口或停止占用者。已有安装自身占用当前端口时允许升级重建 |
| 网络冲突 | 目标 `--network` 已存在且不属于本安装时拒绝；使用独立网络名或先清理旧网络 |
| 构建失败 | 原始输出经脱敏后写入 `<install>/app/tmp/logs/install-*.log`；安装器打印脱敏末尾并提示常见原因（网络/镜像源/磁盘/源码不完整）；修复后重跑，数据目录/CA 保留 |
| 健康超时 | 打印容器状态与脱敏日志末尾（完整日志在 `install-*.log`），提示用 `center.sh logs --service center --lines 100` 排查；常见原因：数据库口令不一致、embedding 未就绪、证书/私钥权限（`HOST_GID`）、`WEB_ORIGIN`/SAN 不匹配 |
| 证书/私钥权限 | 证书目录 `0750`，证书 `0644`，`center.key`/启用签发时的 `ca.key` `0640` 且属组为 `HOST_GID`；`center.env` `0600`。容器内 CA 私钥不可读时，安装器提示检查 `HOST_GID` 与 `ca.key` 属组/权限，并打印容器内 `/certs` 列表 |
| 组织 CA/预签证书校验失败 | 安装器报告具体原因（首张非 CA、过期/30 天内到期、测试 CA、CA 私钥不匹配/加密、链或 SAN 不匹配）；修正文件后重跑 |
| 系统信任安装失败 | 无 root/sudo 或 sudo 需要密码（非交互）、未识别发行版、更新命令失败时提示未安装、原因与手工命令；安装继续完成；可手动导入 CA 或稍后运行 `feedstock-connector ca trust` |
| 初始密码文件缺失/权限异常 | 首次安装缺失或权限非 `600` 时安装失败并提示检查 center 日志与 `<安装目录>/data/center`；已有安装可能已改密/删除该文件，仅警告 |
| `/api/v1/ca` 校验失败 | 安装器校验 200、响应头/响应体指纹与本地 CA 一致、无 `PRIVATE KEY`；失败时提示检查覆盖文件与 center 日志 |
| 交互模式无 TTY | 非终端环境（CI/管道）未加 `--non-interactive` 时明确报错并给出参数；自动化请加 `--non-interactive` |
| 输出含秘密疑虑 | 安装器不打印密码/JWT/数据库口令/env 文件内容；构建/启动输出与失败日志末尾统一经已知秘密字面量脱敏；`center.env`、`app/tmp/certs` 与日志为 `0600`/`0750` |

日志位置：

- 安装/构建/启动：`<安装目录>/app/tmp/logs/install-<时间>.log`
- `center.sh up`：`<安装目录>/app/tmp/logs/center-up-<时间>.log`
- 容器日志：`<安装目录>/center.sh logs --service center|db|embedding --lines 100`

---

## 13. 已知限制

- 仅 Linux + Docker Compose 单机；不提供 systemd/Windows Service、Kubernetes、高可用、多副本、零中断升级、备份恢复、监控告警或自动日志轮转。
- 不提供 CRL/OCSP/在线吊销、证书查询或自动续期/轮换；中心/连接器证书续期通过重跑安装器或重新 `setup` 申请；部署 CA 轮换需重新分发信任并更新指纹。
- 自签部署 CA 不嵌入 X.509 name constraints；中心侧 SAN 策略是权威控制（见 ADR 0011）。
- 浏览器信任不自动安装；系统信任安装依赖发行版工具与 root/sudo，检查/安装/复检失败时明确报告但继续完成安装；真实 root/免密 sudo 成功路径需在目标主机补测（自动化使用 fake root/命令覆盖检查、确认、安装、复检与失败分支）；不修改浏览器独立 NSS 信任库。
- 同机跨设备连接器若只能使用中心访问主机名/IP，则自动签发不可用；需独立连接器子域/主机 IP 或组织 CA 预签证书（见 ADR 0011 第 4.2 节）。
- 已有数据时修改管理员用户名/初始密码不会修改已存在账户；初始密码仅在首次初始化时写入密码文件。
- 安装器不修改共享索引文档（`README.md`、`docs/README.md`、`docs/deployment.md` 等）；相关入口由文档索引统一维护。
- 生产部署的网络/NAT、多机、组织 CA 策略等事项不在本安装器范围；部署前请按组织安全要求评估 CA 私钥托管边界。

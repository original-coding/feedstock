# feedstock MVP 部署与验收手册

> 适用版本：当前版本 · Go 连接器两二进制交付
> 范围：Docker Compose 本地/验收环境（中心 + embedding + PostgreSQL）、中心 Linux 离线镜像安装/更新包（中心/连接器容器化与持久化数据目录）、部署 CA/连接器证书签发、连接器终端 `setup`、Go 两二进制最小交付包（Linux 容器/独立包与 Windows 安装包）、连接器全局 CLI `feedstock-connector` 与实例控制入口、`health` 健康探测、连接器内嵌本地 MCP（5 工具）、`mcp config`、宿主机 agent CLI `feedstock-connector-agent`（`guide`/`validate`/`ingest`/`download`，仅 `--work-root` 选择实例）与唯一 agent 接入指南、TLS 证书、验收脚本与运维注意事项。
> 相关文档：[当前业务规则](current.md)、[平台设计](design/systems/platform.md)、[功能验收方式](design/acceptance.md)、[中心 Linux 安装](center-install.md)、[连接器终端配置](connector-setup.md)、[连接器实现说明](connector.md)、[本地 MCP 使用指南](mcp.md)、[Windows 连接器人工验收](windows-connector-acceptance.md)、[语义召回设计](design/semantic-recall.md)、[ADR-0007 部署与验收范围](adr/0007-mvp-deployment-and-verification-scope.md)、[ADR-0009 描述符多向量与加权 RRF](adr/0009-descriptor-multivector-rrf-recall.md)、[ADR-0011 部署 CA 与连接器证书签发](adr/0011-deployment-ca-and-connector-enrollment.md)、[ADR-0016 本地 MCP 五工具与 agent CLI](adr/0016-agent-cli-and-mcp-ingest-guide.md)（取代 [ADR-0013](adr/0013-connector-hosted-local-mcp.md)/[ADR-0014](adr/0014-agent-cli-boundary.md)/[ADR-0015](adr/0015-connector-binary-delivery.md) 中关于三工具/旧 agent 工具/三二进制→两二进制的相关决策）。

本文面向在 **Linux 本机** 复现完整验收的部署/验收人。MVP 不提供 Kubernetes、高可用、备份恢复与自动数据清理；2026-12-30 三设备验收覆盖的是当时交付的 Windows 安装包（Node 内置运行时实现）的安装、CA 信任、接入与跨节点取数主链路及 TLS 数据链路；当前 Go 两二进制 Windows 包的实机安装/CA 信任/接入/取数，以及其余 Windows 人工清单项（含 `ca` 命令、托盘、PATH/ACL、旧 Node 同目录升级、卸载等）、Linux 真实 root/免密 sudo 的系统信任自动写入成功路径与 NAT/复杂网络验收未完成（见第 13 节）。

---

## 1. 前置条件

| 依赖 | 要求 | 说明 |
| --- | --- | --- |
| 操作系统 | Linux（WSL2 可用）；当前在 Linux/WSL2 上验证 | 连接器 macOS/Windows 未验证 |
| Docker | Docker 29+ 与 `docker compose` 插件 | 开发栈、离线包与 Go 集成测试需要；`--full` 会安装 Ubuntu 22.04 的 `docker.io`、`docker-compose-v2`；如本机已有 Docker 可跳过 |
| 磁盘 | 建议 ≥ 10 GB 可用 | 镜像、Go 工具链/模块缓存、embedding 模型缓存、连接器两二进制最小包（无 Node 运行时） |
| 工具 | 系统：`openssl`、`curl`、`tar`、`gzip`、`sha256sum`、`python3`、`git`；项目：Go 1.23.6、Node 22.22.2（仅 Web/中心构建与 Web 测试）、uv 0.11.15、Python 3.12、Web E2E Playwright `@playwright/test` 1.64 | 项目工具由 `bash scripts/setup-env.sh` 安装：Go/Node/uv/Python 到 `tmp/.toolchain`，Playwright 到 `tmp/playwright`（均 gitignore）；`--full` 只安装缺失的系统依赖，不覆盖已有安装。连接器构建/打包与目标机安装不需要 Node/npm |
| 网络 | 首次构建需访问：`golang.google.cn`（Go 工具链）、`goproxy.cn`（Go 模块）、`registry.npmjs.org` 或 `registry.npmmirror.com`（Web npm）、`pypi.org`（Python 依赖）、`hf-mirror.com`（embedding 模型） | 全部可通过构建参数/环境变量覆盖；Docker Hub 直连不可达时使用本机已有基础镜像 |
| 端口 | 宿主机仅需 `8443`（center）、演示连接器 `9443,9444`（HTTPS）与 `9445,9446`（本地 MCP HTTP 回环）；`db`/`embedding` 不发布端口 | 可用 `CENTER_PORT` 改 center 宿主机端口；演示连接器 HTTPS/MCP 端口由 `DEMO_CONNECTOR_PORTS`/`DEMO_CONNECTOR_MCP_PORTS` 覆盖 |
| 浏览器（Web 验收） | Chrome/Edge + 信任组织 CA（见第 3 节） | 自动化用 Playwright + `ignoreHTTPSErrors`（仅测试） |

### 1.1 项目工具链与干净 Ubuntu 22.04

> 工具链由 `bash scripts/setup-env.sh` 统一准备：默认下载 Go 1.23.6、Node 22.22.2、uv 0.11.15、Python 3.12 到仓库 `tmp/.toolchain`，并把 Web E2E 的 `@playwright/test` 1.64 安装到 `tmp/playwright`（不下载浏览器，使用系统 Chrome），不写入系统；`--full`（需要 root 或 sudo）额外用 apt **只安装缺失的** `ca-certificates`、`curl`、`git`、`python3`、`openssl`、`tar`、`gzip`、`docker.io`、`docker-compose-v2`；已有命令但不可用时只报告并保留现有安装，不覆盖 Docker CE/Desktop 等。只有确认现有 Docker 来自 Ubuntu `docker.io` 时，才补装 `docker-compose-v2`。Docker/curl/git 等系统依赖默认假定存在，缺省只提示，不会自动修改系统。项目脚本通过 `scripts/lib.sh` 自动加载工具链；交互式直接执行命令时用 `source scripts/env.sh`，或用 `bash scripts/run.sh <命令>`。
>
> 已在干净 `ubuntu:22.04` 容器验证：`bash scripts/setup-env.sh --full` 后，Go/Node/uv/Python 项目工具链安装到 `tmp/.toolchain`；`go build ./...`、连接器 Go 测试与两二进制构建、Web `npm ci && npm run check`、`scripts/package-connector.sh`、`scripts/package-connector-container.sh`、`scripts/package-center-offline.sh` 均通过。详见 [acceptance-record.md](acceptance-record.md)。

---

## 2. 快速开始（干净部署）

- **独立部署中心（Linux，推荐用于真实/人工环境）**：构建机执行 `scripts/package-center-offline.sh` 生成离线镜像安装/更新包；目标机解压后在包目录内运行 `install-center.sh`，生成独立目录/Compose 项目/网络、`<安装目录>/data` 持久化数据目录、部署 CA（或组织 CA）与证书、管理员初始密码；安装器加载包内预构建镜像（不构建、不访问构建网络）。详见 [center-install.md](center-install.md)（交互/非交互参数、证书签发开关、升级与清理；第 11 节离线镜像包）。仓库内 `scripts/install-center.sh` 仅支持 `--help`。
- **开发/自动化验收栈**（本节与第 4 节）：使用 `scripts/dev-up.sh`，默认使用仓库固定测试 CA、Compose 项目 `feedstock`、端口 8443。**固定测试 CA 只用于开发/自动化验收，不得用于生产或人工验收信任根。**

默认端口按环境隔离，互不重叠：

| 环境 / 形态 | Compose 项目 | 中心端口 | 连接器端口（HTTPS / MCP HTTP） |
| --- | --- | --- | --- |
| 开发/自动化验收 | `feedstock` | 8443 | 9443,9444 / **9445,9446**（MCP HTTP 回环，显式配置） |
| 人工验收 | `feedstock-demo` | 8543 | 9543,9544 / **9545,9546**（MCP HTTP 回环，显式配置） |
| 生产安装（中心/连接器容器包） | `feedstock-center` / `feedstock-connector` | 9043 | 9044 / 9045 |
| Windows 生产连接器（托盘/独立包） | — | — | 9045 / 9046 |

在仓库根目录执行（所有状态都在仓库内 `tmp/`，不依赖系统 `/tmp`）：

```bash
bash scripts/setup-env.sh             # 准备项目内工具链；新机器可加 --full 安装系统依赖
bash scripts/dev-up.sh                # 生成 env/证书 → 构建镜像 → 启动 → 等健康
```

`dev-up.sh` 会：

1. 生成/复用 `tmp/compose.env`（权限 `0600`）：随机 `JWT_SECRET`、随机 `ADMIN_INITIAL_PASSWORD`、数据库口令等；
2. 同步仓库固定测试 CA（`docker/certs/test-ca.crt`）到 `tmp/certs/ca.crt`，并用它签发/复用 center、connector 叶子证书（`scripts/gen-certs.sh`；测试 CA 本身不更新）；
3. 执行 `docker compose --env-file tmp/compose.env -f docker/compose.yaml up -d --build`；
4. 等待 `https://localhost:8443/api/v1/health` 返回 `200 {"status":"ok"}`（首次镜像构建可能数分钟，含 Go/Web/模型下载）。

成功后输出访问地址、健康检查命令与 admin 初始密码来源（**不打印密码明文**）。

验证：

```bash
curl --cacert tmp/certs/ca.crt https://localhost:8443/api/v1/health
# => {"status":"ok"}
```

首次干净部署之后，**必须**通过 `bash scripts/e2e.sh` 或手工流程完成 admin 首次改密（见第 5 节）。验收推荐直接跑第 8 节的一键脚本（它会重置数据卷并自动处理首次改密）。

### 2.1 本机已预置镜像与构建来源

`docker/compose.yaml` 默认使用本机已有镜像，不依赖 Docker Hub：

- `db`：`pgvector/pgvector:pg16`
- 中心构建阶段基础镜像：`node:20-slim`（仅 Web 构建与 Go 构建；Web 产物在构建期嵌入 Go 二进制）；运行阶段：`debian:bookworm-slim` + `ca-certificates`（非 root 10001；无 Node、无外置 `web/dist`、无源码；直接以 `feedstock-center` 为 entrypoint）
- 连接器镜像：`docker/connector.Dockerfile` 为 Go 多阶段构建（编译两二进制 `feedstock-connector`/`feedstock-connector-agent`、运行阶段 `debian:bookworm-slim` + `ca-certificates`，非 root、无 Node/npm、无源码/实现文档，entrypoint 直接为 `/app/bin/feedstock-connector`），由 `scripts/package-connector-container.sh` 构建并导出离线镜像
- embedding：`src/embedding/Dockerfile`（`python:3.12-slim` 基础，构建期经 `hf-mirror.com` 预下载模型）

覆盖方式（写入 `tmp/compose.env` 或显式环境变量，见第 6 节）：`DB_IMAGE`、`NODE_IMAGE`、`RUNTIME_IMAGE`、`GO_DOWNLOAD_URL`、`GOPROXY`、`NPM_REGISTRY`、`NPM_REGISTRY_FALLBACK`、`HF_ENDPOINT`、`PIP_INDEX_URL`、`UV_INDEX_URL`、`CENTER_IMAGE`、`EMBEDDING_IMAGE`、`EMBEDDING_DOCKERFILE`。`WEB_DIST_DIR` 仅用于开发/测试覆盖磁盘资源（目录存在时优先于嵌入资源），生产 Compose 不再注入。

---

## 3. 证书与信任

### 3.1 仓库固定测试 CA（安装一次，长期有效）

本地/验收/演示使用**仓库跟踪的固定测试 CA**，材料在 `docker/certs/`（详见 [docker/certs/README.md](../docker/certs/README.md)）：

| 文件 | 用途 | 有效期 / 说明 |
| --- | --- | --- |
| `docker/certs/test-ca.crt` | 测试根 CA（**安装信任用此文件**） | `CN=feedstock Test CA`；2026-12-15 → 2046-12-10（20 年）；SHA-256 `78:69:71:C4:4D:87:9D:15:A8:E4:73:93:17:48:52:A5:B2:16:1D:F6:25:23:8A:3D:9D:D8:F8:94:09:FE:06:25` |
| `docker/certs/test-ca.key` | 测试 CA 私钥（仅本机签发叶子；测试用途，禁止用于生产） | 不入镜像（`.dockerignore` 排除 `docker/certs`） |

`scripts/gen-certs.sh` 默认行为：

- 只读 `docker/certs/test-ca.{crt,key}`，同步到 `tmp/certs/ca.crt`（并复制 `ca.key` 供验收脚本兼容），再用该 CA 签发/复用 `tmp/certs/` 下的叶子证书；
- **不会修改或轮换仓库测试 CA**；`tmp/certs` 被删除或脚本重置后，都会重建出同一 CA；
- 叶子证书有效期 365 天，到期前自动用同一 CA 重签；**CA 不变，所以浏览器/系统无需重新安装信任**；
- `--force` 只重签 center/connector 叶子（CA 不变）；`--rotate-ca` 仅供维护者显式轮换 CA（会改变 `docker/certs/`，所有客户端需重新安装信任）；
- `FEEDSTOCK_CA_CERT` / `FEEDSTOCK_CA_KEY` 可改用自定义 CA（自签部署 CA 或组织 CA；安装器通过它们让中心证书与连接器证书由同一 CA 签发）；`CENTER_EXTRA_SAN_DNS` / `CENTER_EXTRA_SAN_IPS` 可为中心证书追加实际访问主机 SAN（安装器按访问主机写入）；`EXTRA_SAN_IPS` 仍用于连接器开发/验收证书的额外 IP SAN。

运行期 `tmp/certs/` 产物：

| 文件 | 用途 | SAN / 有效期 |
| --- | --- | --- |
| `ca.crt` / `ca.key` | 仓库测试 CA 的同步副本 | 固定 20 年（内容同 `docker/certs/test-ca.crt`） |
| `center.crt` / `center.key` | 中心 HTTPS（8443） | `DNS:localhost, IP:127.0.0.1`；365 天 |
| `connector.crt` / `connector.key` | 连接器 HTTPS（9443） | `DNS:localhost, IP:127.0.0.1` + 本机非回环 IPv4（自动检测）+ `EXTRA_SAN_IPS`；365 天 |

常用命令：

```bash
bash scripts/gen-certs.sh                          # 同步固定测试 CA + 幂等签发/复用叶子（推荐；不改 CA）
bash scripts/gen-certs.sh --force                  # 仅重签叶子证书（同一 CA；无需重新安装信任）
bash scripts/gen-certs.sh --rotate-ca              # 仅维护者：轮换仓库测试 CA（需提交 docker/certs 变更；客户端需重装信任）
EXTRA_SAN_IPS="192.168.1.20,10.0.0.8" bash scripts/gen-certs.sh   # 追加连接器 SAN（跨设备访问/负向测试）
openssl verify -CAfile docker/certs/test-ca.crt tmp/certs/center.crt tmp/certs/connector.crt
openssl x509 -in docker/certs/test-ca.crt -noout -subject -dates -fingerprint -sha256
openssl x509 -in tmp/certs/connector.crt -noout -ext subjectAltName
```

脚本只输出路径与 SHA-256 指纹，不输出私钥内容。运行期权限：证书目录 `0755`、证书 `0644`、私钥 `0640`（属主为运行脚本的宿主机用户、属组为其主组；不 world-readable）。`center` 容器以非 root uid `10001` + 宿主机主组 `HOST_GID` 运行，因此能读取该私钥；`HOST_GID` 由 `dev-up.sh` 自动写入 `tmp/compose.env`（默认 `1000`）。

> 证书轮换策略：**默认永不轮换测试 CA**。`--rotate-ca` 仅供维护者显式更换；更换后所有已安装旧 CA 的客户端/浏览器都必须重新导入。当前不支持在线轮换/CRL/OCSP。叶子证书每年自动重签不影响信任。

### 3.2 客户端信任测试 CA

- **命令行验收脚本**：`scripts/e2e-backend.sh`、连接器客户端与 E2E 都通过 `--cacert tmp/certs/ca.crt` 信任 CA，无需修改系统证书。
- **Windows（Chrome / Edge）**：推荐直接运行仓库脚本（安装 `docker/certs/test-ca.crt` 到当前用户受信任根、检查 8443/9443/9444 从 Windows 可达、验证 Windows 侧 HTTPS）：
  ```powershell
  powershell -NoProfile -ExecutionPolicy Bypass -File "\\wsl.localhost\Ubuntu-22.04\home\lightning\work\feedstock\scripts\windows-demo-setup.ps1"
  ```
  然后**完全重启浏览器**。手工步骤、PowerShell 命令、WSL2 端口转发与下载报错排查见 [demo.md](demo.md) 第 2 节。
- **Linux（Chrome / Edge）**：把 `docker/certs/test-ca.crt` 导入系统/浏览器受信任根，例如：
  - 系统级：`sudo cp docker/certs/test-ca.crt /usr/local/share/ca-certificates/feedstock-test-ca.crt && sudo update-ca-certificates`（Debian/Ubuntu）；或
  - Chrome/Edge 设置 → 隐私和安全 → 安全 → 管理证书 → 受信任的根证书颁发机构 → 导入，然后**重启浏览器**。
  - 如使用 NSS 共享库（`~/.pki/nssdb`）：`certutil -d sql:$HOME/.pki/nssdb -A -t "C,," -n feedstock-test-ca -i docker/certs/test-ca.crt`（`libnss3-tools`）。
- **Edge 人工导入（Windows）**：与 Chrome 共用 Windows 证书存储；导入后重启 Edge。
- **浏览器直接访问连接器**：Web 下载由浏览器直连 `https://127.0.0.1:9443`（或 `public_fetch_origin`/证书覆盖的其他地址）；`connector.crt` 与 `center.crt` 由同一测试 CA 签发，因此信任该 CA 后两者都受信任。
- **Playwright/自动化**：仅测试环境使用 `ignoreHTTPSErrors: true` 或 `--ignore-certificate-errors`；**不得**把忽略证书校验带入生产/人工验收结论。
- 跨设备访问：连接器证书 SAN 需包含调用方访问使用的 IP/DNS（`EXTRA_SAN_IPS` 或 `setup` 自动签发），且防火墙放行 9443/9444；见第 11 节。

### 3.3 部署 CA 与连接器证书签发（部署/人工环境）

真实/人工部署不使用仓库固定测试 CA，而由中心安装器或部署方管理信任根（完整步骤见 [center-install.md](center-install.md) 与 [connector-setup.md](connector-setup.md)）：

- **自签部署 CA（快速部署默认）**：安装器生成部署独占 CA（`CN=feedstock Deployment CA`），用同一 CA 签发中心 TLS 证书（SAN 含 loopback、`center.feedstock.internal`、实际访问主机与 `--extra-san-ips`）与连接器短期证书；主 `WEB_ORIGIN` 与访问地址一致，证书全部 SAN 同时作为允许的浏览器 Origin。
- **组织 CA（生产推荐）**：使用组织 CA 签发中心证书；提供 CA 证书与私钥时中心可自动签发连接器证书，只提供 CA 证书时关闭签发（连接器使用组织预签证书或外部签发流程，`--tls-cert-file`/`--tls-key-file`）。
- **公开 CA 下载**：`GET /api/v1/ca`（无认证、`application/pem-certificate-chain`、`Cache-Control: no-store`、响应头 `X-Feedstock-CA-SHA256`），只返回 CA 证书/信任链，不含私钥，不写审计；连接器 `setup`、agent CLI 与 `download` 运维必须核对指纹后再信任。
- **签发接口**：`POST /api/v1/connectors/certificate/issue?connector_id=<uuid>`，仅连接器所有者或管理员可调用（JWT/PAT；连接器凭据不能调用）；校验请求与受限 SAN 后签发 `serverAuth` 叶子证书，写 `connector.certificate_issue` 审计，不保存证书/私钥、不提供查询/吊销。SAN 只允许 loopback、请求来源 IP、部署允许域名后缀与允许 CIDR，并排除中心自身访问身份与保留名；完整规则与错误码见 [ADR-0011](adr/0011-deployment-ca-and-connector-enrollment.md)、[spec/errors.md](../spec/errors.md)。
- **启用方式**：在安装器中使用 `--issuance auto|on|off`；手工/Compose 部署启用签发时追加 `-f docker/compose.connector-ca.yaml`（只读挂载 CA 证书/私钥并注入 `CONNECTOR_*` 变量），仅需 `/ca` 而不启用签发时使用安装器生成的 CA-only 覆盖（不挂载私钥）。
- **限制**：不提供 CRL/OCSP、在线续期或 CA 自动轮换；连接器续期通过重新运行 `setup` 申请新叶子；部署 CA 轮换需重新分发信任并更新指纹；中心与连接器同机时默认用 loopback，跨设备需独立连接器主机名或允许 CIDR 内非中心身份 IP（见 [connector-setup.md](connector-setup.md) 第 10 节）。

## 4. Compose 管理

```bash
# 启动/重建（首次或代码更新后）
bash scripts/dev-up.sh
bash scripts/dev-up.sh --no-build          # 使用已有镜像，不重新构建
CENTER_PORT=8444 bash scripts/dev-up.sh    # 改 center 宿主机端口（首次写入 compose.env；之后改 tmp/compose.env 并重跑；连接器固定 9443，勿冲突）

# 查看状态与日志（日志写 stdout，JSON/文本行；不输出秘密）
docker compose --env-file tmp/compose.env -f docker/compose.yaml ps
docker compose --env-file tmp/compose.env -f docker/compose.yaml logs --no-color -f center
docker compose --env-file tmp/compose.env -f docker/compose.yaml logs --no-color --tail=100 embedding db

# 停止（保留数据卷 pgdata、center-data；保留 tmp/ 下证书与 compose.env）
bash scripts/dev-down.sh
# 停止并删除数据卷（数据库与 /data 丢失；不可恢复）
bash scripts/dev-down.sh --volumes
# 停止、删除数据卷并清理 tmp/e2e 与 tmp/connector-package
bash scripts/dev-down.sh --volumes --purge
```

服务与卷：

| 服务 | 镜像/构建 | 端口 | 卷 | 说明 |
| --- | --- | --- | --- | --- |
| `db` | `pgvector/pgvector:pg16` | 不发布 | `pgdata:/var/lib/postgresql/data` | healthcheck `pg_isready` |
| `embedding` | 构建 `src/embedding/Dockerfile` | 不发布 | 无（模型在镜像内） | healthcheck 由 python 调 `http://127.0.0.1:8080/healthz` |
| `center` | 构建 `docker/center.Dockerfile` | `${CENTER_PORT:-8443}:8443` | `center-data:/data`；仅 `ca.crt`/`center.crt`/`center.key` 只读挂载到 `/certs/`（不整体挂载 `tmp/certs`，`ca.key`/`connector.key` 不进入容器） | healthcheck 用中心二进制 `health --url https://127.0.0.1:8443/api/v1/health --ca /certs/ca.crt` |

- 命名卷实际名为 `feedstock_pgdata`、`feedstock_center-data`（Compose 项目名 `feedstock`）。
- 所有服务非 root 运行（center 运行用户 uid `10001`；主组为 `HOST_GID`，用于读取 `tmp/certs` 下宿主机属主的 `0640` 私钥；`/data` 与 `/app` 属主为 `10001`，无需 root）。
- `center` 直接以 `/usr/local/bin/feedstock-center` 为 entrypoint（`CMD ["serve"]`）；`serve` 内部顺序为校验配置 → 连接数据库 → 迁移 → admin bootstrap → 监听；迁移失败不会启动服务。`center` 仅提供 `migrate` / `serve` / `health` 子命令，不提供回填或重建子命令；新部署直接使用当前 schema，换模型或向量方案变化时的重置步骤见第 6.4 节。
- 网络：自定义桥接网络 `feedstock`；仅 center 发布端口；db/embedding 仅容器网络内可达。
- 镜像内构建上下文受根目录 `.dockerignore` 约束（排除 `tmp/`、`node_modules`、构建产物、证书/秘密等）。

> 若 `$HOME/.docker` 不可写（只读 HOME 等），脚本会自动把 `DOCKER_CONFIG` 指向 `tmp/docker-config`，避免 buildx 写活动时间失败。手动执行 `docker compose ...` 前可先 `export DOCKER_CONFIG=$PWD/tmp/docker-config`。

---

## 5. 初始 admin 密码交付与首次改密

- `dev-up.sh` 生成 32 字节随机 `JWT_SECRET` 与随机 `ADMIN_INITIAL_PASSWORD` 并写入 `tmp/compose.env`（权限 `0600`）。该文件是本地验收的初始密码交付渠道，**不要提交到版本库或贴到聊天/工单**。
- 中心首次启动时把初始密码写入容器内 `/data/admin-initial-password`（命名卷 `center-data`，权限 `0600`）；日志只记录路径，不打印密码。
- 读取方式（按需，交付后建议清理）：

```bash
# 方式 A：查看本地 env 文件中的 ADMIN_INITIAL_PASSWORD（0600）
grep '^ADMIN_INITIAL_PASSWORD=' tmp/compose.env

# 方式 B：从容器数据卷读取
docker compose --env-file tmp/compose.env -f docker/compose.yaml exec center cat /data/admin-initial-password
```

- 首次登录：`POST /api/v1/auth/login`（或 Web `/login`）返回 `password_change_required: true`；此时除 `/auth/me`、`/auth/password`、`/auth/logout` 外，`/oauth/authorize` 等均返回 `403 auth.password_change_required`。必须先 `POST /api/v1/auth/password` 改密。
- 改密结束全部登录会话：`POST /api/v1/auth/password` 成功后撤销该用户全部登录会话（含当前）与全部 refresh token，并清除 `feedstock_session`/`feedstock_refresh` cookie；旧会话不能再访问 `/auth/me`、`/oauth/authorize` 或取数，必须用新密码重新 `POST /api/v1/auth/login`。Web 端会自动用新密码重新登录再走 PKCE。PAT 不因改密撤销。
- 密码策略：ASCII 可打印（`0x20–0x7E`）、≥8 位、同时包含字母与数字；弱密码返回 `422 validation.failed`。
- 初始密码只在首次初始化 admin 时生效：已有数据卷时以改密后的密码为准；`admin` 不可被停用。
- 生产/真实环境：初始密码应通过独立安全渠道（密码管理器/一次一密）交付一次，并由接收人立即改密；本地验收用 `tmp/compose.env` 仅用于自动化复现，不构成生产交付方案。

---

## 6. 环境变量表

`tmp/compose.env` 由 `dev-up.sh` 生成/合并；优先级：**显式环境变量 > 已有 `tmp/compose.env` > 默认值**。可直接编辑该文件后重跑 `dev-up.sh` 或 `docker compose --env-file tmp/compose.env -f docker/compose.yaml up -d`。修改 `JWT_SECRET` 会使现有 access token 失效；修改 `CLOCK_OFFSET` 需重建 center 容器才生效（`dev-up.sh`/E2E 会重建）。

### 6.1 端口、地址与密钥

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `CENTER_PORT` | `8443` | center 宿主机发布端口（容器内固定 8443） |
| `HOST_GID` | 运行 `dev-up.sh` 的用户主组（`id -g`，通常 `1000`） | center 容器主组（uid 固定 10001），使容器可读取 `tmp/certs` 下 `0640` 私钥；换用户/重跑 `gen-certs.sh` 后保持一致 |
| `WEB_ORIGIN` | `https://localhost:${CENTER_PORT}` | 主浏览器 Origin；允许的 Origin 列表为主 `WEB_ORIGIN` 与中心证书 SAN 全部中心地址；Cookie 写接口的 `Origin` 与 OAuth `redirect_uri` 必须命中该列表，各 Origin 独立登录 |
| `JWT_SECRET` | 随机 64 hex（首次生成） | HS256 签名密钥，≥32 字符；必须保密；更换后旧 access token 失效 |
| `ADMIN_USERNAME` | `admin` | 预置管理员用户名 |
| `ADMIN_INITIAL_PASSWORD` | 随机（首次生成） | 仅首次初始化 admin 生效；须满足密码策略；为空时由中心随机生成 |
| `ADMIN_PASSWORD_FILE` | `/data/admin-initial-password` | 初始密码文件路径（容器内，0600） |
| `COOKIE_SECURE` | `true` | session/refresh cookie `Secure` 属性；本地 HTTPS 必须保持 true |
| `JWT_ACCESS_TTL` / `REFRESH_TTL` / `SESSION_TTL` / `OAUTH_CODE_TTL` | `30m` / `8h` / `8h` / `2m` | token/session 有效期（Go duration 或秒数） |
| `GRANT_PENDING_TTL` / `GRANT_DEFAULT_DAYS` | `168h`（7 天）/ `90` | 待审批有效期 / 授权默认天数（1–3650） |
| `TICKET_TTL` / `CONNECTOR_OFFLINE_AFTER` | `5m` / `60s` | ticket 有效期 / 连接器离线阈值 |
| `CLOCK_OFFSET` | `0s` | **仅验收用**：注入中心时钟偏移（如 `6m` 验证 ticket 过期、`8m` 验证连接器离线、`192h` 验证待审批过期）。正常部署保持 `0s` |
| `SEMANTIC_MIN_SCORE` | `0.50` | **摘要向量**通道准入下限（只作用于摘要向量候选的 cosine，不作用于 RRF 分；`0..1`；见 [semantic-recall.md](semantic-recall.md)、[design/semantic-recall.md](design/semantic-recall.md)） |
| `METADATA_MIN_SCORE` | `0.58` | **元数据向量**通道准入下限（项目名称+标签、文件路径向量；只作用于对应向量候选，不作用于 RRF 分；`0..1`） |
| `RRF_K` | `5` | 加权 RRF 平滑常数 `k`（`1..1000`；`score = Σ w/(k+rank)`；按公开集/演示集校准，非 60） |
| `CANDIDATE_K` | `100` | 每通道候选深度、融合池与 `total` 上限（`1..500`） |
| `LEXICAL_WEIGHT` | `1.0` | 词法组（名称/标签/路径/摘要关键词）默认缩放（`0..5`，组内比例不变） |
| `METADATA_WEIGHT` | `1.0` | 元数据向量组（项目/文件）默认缩放（`0..5`） |
| `SEMANTIC_WEIGHT` | `1.0` | 摘要向量组（项目/文件）默认缩放（`0..5`） |
| `EMBEDDING_TIMEOUT` | `30s` | 中心调用 embedding 超时 |
| `LOG_LEVEL` | `info` | 日志级别 |

### 6.1.1 部署 CA、证书签发与 SAN

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `CENTER_EXTRA_SAN_DNS` / `CENTER_EXTRA_SAN_IPS` | 空 | `scripts/gen-certs.sh` 为中心证书追加的 DNS/IP SAN（逗号分隔、去重、校验格式）；不替代默认 `localhost`/`127.0.0.1`；安装器把实际访问主机写入 |
| `FEEDSTOCK_CA_CERT` / `FEEDSTOCK_CA_KEY` | 仓库固定测试 CA | `scripts/gen-certs.sh` 的 CA 来源（自签部署 CA 或组织 CA）；须同时设置；安装器用同一 CA 签发中心与连接器证书 |
| `CENTER_EXTRA_SAN_DNS` / `CENTER_EXTRA_SAN_IPS` | 空 | `gen-certs.sh` 为中心证书追加的额外 SAN；中心安装器默认把 `center.feedstock.internal` 与访问主机写入 DNS、把 `--extra-san-ips` 写入 IP；这些 SAN 同时成为允许的浏览器 Origin |
| `EXTRA_SAN_IPS` | 空 | 连接器开发/验收证书的额外 IP SAN；自动签发路径的连接器 SAN 由 `setup` 按自动域名、`external_ip`、loopback 与 `--extra-san` 派生，不接受任意 SAN 输入 |
| `CONNECTOR_CA_CERT_FILE` | 空 | 中心读取的部署 CA/信任链 PEM（只读挂载；签发 CA 在首）；`GET /api/v1/ca` 与签发使用；未配置时 `/ca` 与签发均返回 `503 connector.certificate_unavailable` |
| `CONNECTOR_CA_KEY_FILE` | 空 | 中心读取的 CA 私钥 PEM（只读挂载，与证书首张匹配；支持未加密 RSA/ECDSA/Ed25519）；仅与证书同时配置且有效时启用签发；显式配置但不可读/解析失败/类型不支持/不匹配时启动失败，不静默生成 CA 或降级 |
| `CONNECTOR_CERT_TTL` | `720h` | 连接器叶证书有效期（`1h..8760h`；Go duration 或整数秒）；越界启动失败 |
| `CONNECTOR_CERT_ALLOWED_DOMAINS` | `feedstock-connector.internal` | 逗号分隔的小写 LDH DNS 后缀（允许自身及子域）；未设置时默认允许连接器自动域名后缀；显式空串清空默认值；非法项启动失败 |
| `CONNECTOR_CERT_ALLOWED_CIDRS` | 空 | 逗号分隔 IPv4/IPv6 CIDR；拒绝 `0.0.0.0/0`、`::/0` 与空项；空值不额外允许网段；非法项启动失败 |
| `CONNECTOR_CERT_MAX_SANS` | `8` | 单次请求允许的 SAN 数量上限（`1..8`）；超限返回 `422 validation.failed`（`code=too_many`） |
| `CONNECTOR_CA_CERT_HOST_FILE` / `CONNECTOR_CA_KEY_HOST_FILE` | `../tmp/certs/ca.crt` / `../tmp/certs/ca.key` | `docker/compose.connector-ca.yaml` 的宿主机 CA 材料路径；实际部署应显式传绝对路径，CA 私钥只读挂载 |

- 中心访问身份（`WEB_ORIGIN` 主机名 + `TLS_CERT_FILE` 非 loopback SAN）无需额外变量，由中心自动推导并作为禁止签发的 SAN 集合；允许的浏览器 Origin 同样由 `WEB_ORIGIN` 与 `TLS_CERT_FILE` 的 DNS/IP SAN 推导。连接器自动域名后缀默认允许，`setup` 的 `--extra-san` 需落入允许域名/CIDR。
- 证书签发与 SAN 策略的完整规则、错误码与信任引导见 [ADR-0011](adr/0011-deployment-ca-and-connector-enrollment.md)、[spec/errors.md](../spec/errors.md) 与 [docs/connector-setup.md](connector-setup.md)。

### 6.2 数据库与 embedding（仅内部网络）

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `POSTGRES_USER` / `POSTGRES_PASSWORD` / `POSTGRES_DB` | `feedstock` / `feedstock` / `feedstock` | 本地验收默认口令；真实部署必须修改 |
| `DATABASE_URL` | `postgres://feedstock:feedstock@db:5432/feedstock?sslmode=disable` | center → db 连接串（容器网络内） |
| `EMBEDDING_URL` | `http://embedding:8080` | center → embedding 内部地址 |
| `EMBEDDING_MODEL` / `EMBEDDING_MODEL_ID` / `EMBEDDING_MODEL_VERSION` | `BAAI/bge-small-zh-v1.5` / 同名 / `bge-small-zh-v1.5-1` | 模型与版本；`model_id+model_version` 随索引记录，不同模型向量不混用 |
| `EMBEDDING_BACKEND` | `fastembed` | `deterministic` 仅测试用（固定 64 维）；验收需保持 `fastembed` 真实模型 |
| `HF_ENDPOINT` | `https://hf-mirror.com` | 模型下载镜像（构建期预下载；运行期离线加载） |
| `PIP_INDEX_URL` / `UV_INDEX_URL` | `https://pypi.org/simple` | 构建 embedding 镜像时的 Python 源 |

### 6.3 构建与镜像

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `DB_IMAGE` | `pgvector/pgvector:pg16` | 数据库镜像；中心离线包以稳定标签 `feedstock-postgres:pg16` 打包并由安装器写入 `center.env`（安装器固定使用离线包内数据库镜像） |
| `NODE_IMAGE` / `RUNTIME_IMAGE` | `node:20-slim` / `debian:bookworm-slim` | 构建阶段（Node 仅用于 Web 与 Go 构建）与运行阶段基础镜像；`dev-up.sh` 会把旧 env 中的 `RUNTIME_IMAGE=node:20-slim` 迁移到新默认 |
| `WEB_DIST_DIR` | 未设置（开发默认 `web/dist`） | 仅开发/测试：目录存在时优先于嵌入的 Web 资源；生产镜像不注入，使用构建期嵌入资源 |
| `CENTER_IMAGE` / `EMBEDDING_IMAGE` | `feedstock-center:local` / `feedstock-embedding:local` | 本地构建镜像名 |
| `GO_DOWNLOAD_URL` | `https://golang.google.cn/dl/go1.23.6.linux-amd64.tar.gz` | Go 工具链下载地址（Dockerfile 内） |
| `GOPROXY` | `https://goproxy.cn,direct` | Go 模块代理（构建参数） |
| `NPM_REGISTRY` / `NPM_REGISTRY_FALLBACK` | `https://registry.npmjs.org` / `https://registry.npmmirror.com` | Web/连接器 npm 源与回退源 |
| `EMBEDDING_DOCKERFILE` | `src/embedding/Dockerfile` | embedding 镜像 Dockerfile 路径 |

> 验收脚本用 `CLOCK_OFFSET` 修改 `tmp/compose.env` 并重建 center；**不要在共享环境/生产设置非零偏移**。

### 6.4 语义召回参数与数据重置

- 6.1 的 7 个检索参数（`SEMANTIC_MIN_SCORE`、`METADATA_MIN_SCORE`、`RRF_K`、`CANDIDATE_K`、`LEXICAL_WEIGHT`、`METADATA_WEIGHT`、`SEMANTIC_WEIGHT`）是**系统默认值**，由 `docker/compose.yaml` 与 `scripts/dev-up.sh` 写入默认；`POST /api/v1/search` 可用同名查询参数按请求覆盖（`top_k` 仅查询时可用，无 env）。参数含义、校验与响应语义见 [design/semantic-recall.md](design/semantic-recall.md) 与 [catalog-search.md](catalog-search.md)。
- **重嵌入触发**：
  - 接入、项目摘要/标签 patch、文件摘要 patch 会自动按字段增量重嵌入（摘要变化只换摘要向量；标签变化只换项目元数据向量；文件摘要变化只换文件摘要向量；路径/名称不变则元数据向量不动）；仅修改 discoverability 不重嵌入。
  - 数据未更新且向量方案/模型未变 → **无需重嵌入**；新部署直接使用当前 schema（四张向量表均在 `0001_init.sql`），由接入自然生成四类向量。
- **当前版本无历史兼容/无回填工具**：按全新数据/全新 schema 设计，不保留旧版本/旧数据兼容，不提供旧数据迁移、回填、兼容读取或原地重建工具；`center` 也没有重建子命令。
- **换模型或向量方案变化 → 重置数据卷并重新接入**：
  1. 更新 embedding 服务的 `EMBEDDING_MODEL`/`EMBEDDING_MODEL_ID`/`EMBEDDING_MODEL_VERSION`，重建并重启 embedding 服务（center 从 embedding 响应读取模型身份，无需改 center 配置）。
  2. 停止并重置数据卷（如 `bash scripts/dev-down.sh --volumes`，或 `docker compose --env-file tmp/compose.env -f docker/compose.yaml down -v`），再重新启动并按接入流程重新接入项目；新部署直接使用当前 schema，`feedstock-center migrate` 会创建四张向量表。
  3. 检索只加载当前 `(model_id, model_version)` 的向量，不混用其他模型/版本的向量；重新接入按当前模型生成四类向量。
- **独立演示部署**：`scripts/demo.sh deploy`/`./demo.sh up` 会重置演示数据并重新灌入，接入时自然生成四类向量；开发内置演示 `scripts/demo-up.sh` 同样重置并重新接入。

---

## 7. 连接器：打包、安装、配置与运行

连接器以两个 Go 二进制交付：`feedstock-connector`（服务/`setup`/`health`/全局 CLI/实例控制）与 `feedstock-connector-agent`（宿主机 agent CLI：`guide`/`validate`/`ingest`/`download`，仅 `--work-root <数据目录>` 选择实例）。它在数据源机器上运行：HTTPS 服务端口（Linux 容器/独立包默认 9044，Windows 默认 9045）承载本机接入、浏览器下载与跨设备取数；本地 MCP 由同进程在独立 HTTP 回环端口 `127.0.0.1:<mcp_listen_port>` 提供 `POST /mcp`（默认 `listen_port + 1`，Linux 9045、Windows 9046；无 TLS/CA、仅 loopback、Host 白名单）。交付包只含两个二进制、必要引导脚本、最小说明、配置示例与 `RELEASE-INFO`/`SHA256SUMS`（容器包另含 Compose/镜像，Windows 另含 `.cmd/.ps1` 转发、托盘脚本与图标），不含 Node 运行时、可读 JS/TS 源码、实现文档、测试、构建脚本或旧 helper。三种安装形态（Linux 容器包、Linux 独立包、Windows 安装包）统一提供实例控制入口与全局 CLI `feedstock-connector`，安装/升级保留 `data/`，卸载默认保留数据。**Linux 自动化已覆盖构建、打包、包内容、安装/升级/卸载与运行；Windows 包已完成结构/PE/`RELEASE-INFO`/`SHA256SUMS`/脚本与编码检查，真实 Windows 运行由人工验收覆盖；macOS 不提供包**（见第 13 节与 [connector-setup.md](connector-setup.md)）。

### 7.1 构建与打包

```bash
bash scripts/build-connector-binaries.sh           # 仅构建两二进制 → tmp/connector-binaries/（可选 --goos/--goarch/--version/--commit/--out-dir）
bash scripts/package-connector.sh                  # 构建 + 打包 Linux 独立包与 Windows zip + 内容/结构校验
bash scripts/package-connector.sh --platform windows  # 只构建/校验 Windows zip
bash scripts/package-connector.sh --platform linux    # 只构建/校验 Linux 独立包
bash scripts/package-connector.sh --out-dir <目录>    # 指定输出目录
bash scripts/package-connector.sh --rebuild           # 忽略已有可复用产物，强制重新构建
bash scripts/package-connector.sh --smoke          # 额外用解压后的 Linux 包做真实接入冒烟（需已跑完后端 E2E）
bash scripts/package-connector-container.sh        # 连接器 Linux 容器离线包 → tmp/connector-container-package/
```

- 构建与打包不依赖 Node/npm：`scripts/build-connector-binaries.sh` 使用项目 Go 工具链，以 `CGO_ENABLED=0`、`-trimpath`、`-s -w`、`-buildvcs=false` 交叉编译两个二进制（主二进制注入 `main.appCommit`，agent CLI 注入 `agentcli.Version`），应用版本取自 `src/cmd/feedstock-connector/VERSION`，发布版本为 `<应用版本>-<短提交>`。`package-connector.sh` 从已提交 git 快照构建（不携带工作区未提交改动），默认生成 Linux x86_64 独立包与 Windows x64 zip；`package-connector-container.sh` 从已提交快照构建 Go 多阶段镜像并 `docker save` 到包内 `images/connector.tar`。
- 产物位于 `tmp/connector-package/feedstock-connector-<release-version>-linux-x86_64.tar.gz` 与 `tmp/connector-package/feedstock-connector-<release-version>-windows-x64.zip`（本次只生成/校验所选择的平台，未选择的平台不会构建）；摘要写入 `tmp/connector-package/package-info.txt`（`platform_selection`、`app_version`、`release_version`、`project_version`、`commit`、已选平台的大小/hash、结构/内容校验与可选冒烟结果；不含秘密）。容器包位于 `tmp/connector-container-package/feedstock-connector-<release-version>-linux-<arch>.tar.gz`。
- 发布元数据：包内 `RELEASE-INFO`（`name`/`format=1`/`version`/`release_version`/`project_version`/`commit`/`created_at`/`pattern`/`platform`，容器另含 `image`）与 `SHA256SUMS`（覆盖除自身外全部文件，解压后 `sha256sum -c SHA256SUMS` 通过）；旧 Node 风格 `BUILD-INFO.json` 已退役。
- 默认构建前按 `RELEASE-INFO.commit` 与连接器包相关路径无差异复用 `tmp/connector-package/` 已有产物，`--rebuild` 强制重建；已无 npm 构建阶段（无 `--no-build` 选项）。`--smoke` 需要解包运行，会重新构建。
- Linux 独立包内容（恰 8 文件）：顶层 `install-connector.sh`、`connector.sh`（控制入口薄模板）、`feedstock-connector`、`feedstock-connector-agent`、`config.example.json`、`README.md`、`RELEASE-INFO`、`SHA256SUMS`；不含 `docs/`、`runtime/`、`dist/`、JS/TS 源码、`package.json`/`node_modules`、`skills/`、测试、源码、秘密或构建机路径。Windows 包内容（19 文件）：`install-connector-windows.cmd`/`.ps1`、`uninstall-connector-windows.cmd`/`.ps1`、`feedstock-connector.cmd`/`.ps1`（包根应用入口）、`connector.cmd`/`.ps1`（控制入口模板）、`feedstock-connector-cli.cmd`/`.ps1`（全局 CLI 薄转发）、`feedstock-connector-tray.cmd`/`.ps1`、`feedstock-connector.ico`、`bin\` 两个 `.exe`（`feedstock-connector.exe`、`feedstock-connector-agent.exe`）、`config.example.json`、`README.md`、`RELEASE-INFO`、`SHA256SUMS`。容器离线包恰 11 文件（见第 7.5 节与 [connector-container.md](connector-container.md)）。
- 包内容门禁：`python3 scripts/check-connector-package.py --archive <包> --require-binaries --require-sha256sums` 校验两二进制、`RELEASE-INFO`/`SHA256SUMS`、文件数（Linux 8 / 容器 11 / Windows 19）、禁止项（Node/源码/实现文档/旧 helper/`skills/`）与体积；`tests/connector/test-package-content.sh` 对已构建归档执行该门禁与 `sha256sum -c`。Windows 验证项：归档结构、两个 `.exe` 的 PE 头/架构、`RELEASE-INFO`/`SHA256SUMS`、脚本内容与编码（ASCII/UTF-8 BOM + CRLF）、转发链、去 Node/去实现文档禁止项；Windows 原生执行在 Linux 上标记跳过，不计为通过。
- `--smoke` 使用的解压后入口与验证摘要以 `package-info.txt` 为准；解压校验包含启动连接器 → 中心显示 online → 以临时工作根（`connector.json` + `secrets/pat.txt`）调用 `feedstock-connector-agent --work-root <数据目录> validate`/`ingest` 完成一次 `unchanged` 接入 → 停止（不使用旧直跑参数）。

### 7.2 安装、升级与卸载

三种形态统一流程：运行顶层安装器/安装脚本 → 首次执行 `setup` → 启动服务（独立包/容器）或由用户启动托盘（Windows）→ 安装全局 CLI 与当前实例指针。安装器交互式运行；自动化加 `--non-interactive`（Windows 可用 `-SetupArgs` 传递非交互 setup 参数）。

| 形态 | 构建/安装入口 | 安装布局 | 运行方式 |
| --- | --- | --- | --- |
| Linux 容器包 | `bash scripts/package-connector-container.sh` → 解压 → `bash install-connector.sh` | `app/bin/` 两二进制、`app/docker/`、`data/`、`connector.sh`、`connector.env`、`install.env`、`install-info.txt` | Docker Compose（host 网络；镜像 entrypoint 为 Go 二进制），HTTPS + MCP HTTP 回环，数据挂载 `/data` |
| Linux 独立包 | `bash scripts/package-connector.sh` → 解压 → `bash install-connector.sh` | `app/bin/` 两二进制、`data/`、`connector.sh`、`install.env`（`logs/`、`.run/` 由控制入口按需创建；不生成 `install-info.txt`） | 后台 `serve` + pid/日志，无 systemd |
| Windows 安装包 | 解压 → `install-connector-windows.cmd` | `app/bin/` 两 `.exe`、`app/` 托盘/图标/应用入口、`data/`、`logs/`、`connector.cmd`/`.ps1`、卸载脚本、`install.env`、`install-info.txt` | 托盘应用 + 后台 `feedstock-connector.exe serve`，无 Windows Service |

- **Linux 容器包**：解压后运行顶层 `install-connector.sh`；选项 `--install-dir`、`--project-name`、`--port`、`--mcp-port`、`--trust-system-ca`、`--no-trust-system-ca`、`--cli-dir`、`--force-cli`、`--reconfigure`、`--non-interactive` 与 `--` 之后的 setup 参数（`--` 后 `--install-system-ca`/`--no-install-system-ca` 映射为宿主系统信任请求并剥离）。首次安装加载包内镜像并通过一次性容器以引导模式（`FEEDSTOCK_CONNECTOR_BOOTSTRAP=1`）运行 `setup --install-dir /data --listen-port ... --mcp-port ... --no-install-system-ca`，随后启动常驻容器并在宿主侧处理部署 CA 系统信任（检查已信任→未信任交互确认默认是/非交互尝试→安装→复检；失败/拒绝给出手工命令并继续；`CA_TRUST_STATE`/`CA_TRUST_STORE` 写入 `install.env`）；升级对原安装目录重跑安装脚本，保留 `data/` 与连接器身份，`--reconfigure` 停服后重跑 setup；首次安装/重新配置预检两端口，升级未传 `--mcp-port` 时沿用已保存的 MCP 端口（无则 `listen_port + 1`）。完整说明见 [connector-container.md](connector-container.md)。
- **Linux 独立包**：解压后运行顶层 `install-connector.sh`；选项 `--install-dir`、`--port`、`--mcp-port`、`--trust-system-ca`、`--no-trust-system-ca`、`--reconfigure`、`--non-interactive`、`--cli-dir`、`--force-cli` 与 `--` 之后的 setup 参数；`--help` 给出完整用法与示例。首次安装以引导模式运行 `setup`（`FEEDSTOCK_CONNECTOR_BOOTSTRAP=1`，传 `--no-install-system-ca`）后启动后台服务，并在宿主侧处理部署 CA 系统信任（同容器形态；升级/无 setup 时只要 `secrets/ca.crt` 存在也处理）；升级保留 `data/` 并只替换 `app/`；变更 HTTPS 端口或 MCP 端口需同时 `--reconfigure`；不注册 systemd，pid 位于 `<安装目录>/.run/connector.pid`、日志位于 `<安装目录>/logs/`。目录布局为 `app/bin/`、`data/`、`connector.sh`、`install.env`。
- **Windows 安装包**：解压后运行 `install-connector-windows.cmd`；选项 `-InstallDir`、`-ListenPort`、`-CliDir`、`-McpPort`、`-TrustSystemCa`、`-NoTrustSystemCa`、`-ForceCli`、`-AutoStart`/`-NoAutoStart`、`-Start`、`-Reconfigure`、`-SetupArgs`。安装器生成 `connector.cmd`/`.ps1`、安装全局 CLI（`feedstock-connector.cmd`/`.ps1` + `feedstock-connector-cli.exe` helper + `feedstock-connector-agent.exe`）到用户 PATH 目录（优先 `%LOCALAPPDATA%\Microsoft\WindowsApps`；回退 `<InstallDir>\bin` 并追加 HKCU `Path`）并写入当前实例指针 `%LOCALAPPDATA%\feedstock-connector\current`；升级保留 `data\`。卸载与人工验收见 [windows-connector-acceptance.md](windows-connector-acceptance.md)。
- **全局 CLI 与当前实例指针**：Linux 默认 root `/usr/local/bin/feedstock-connector`、普通用户 `$HOME/.local/bin/feedstock-connector`，`--cli-dir` 覆盖；安装器直接安装 Go 主二进制并同目录放置 `feedstock-connector-agent`；不在 PATH 时只打印配置命令、不修改 profile。指针位于 `${XDG_CONFIG_HOME:-$HOME/.config}/feedstock-connector/current`（目录 0700、文件 0600）。Windows 指针位于 `%LOCALAPPDATA%\feedstock-connector\current`（当前用户 ACL）。安装/升级自动更新指针；`use` 校验后更新；`--home`/`FEEDSTOCK_CONNECTOR_HOME` 只临时选择实例。目标位置存在非本项目同名文件时：交互询问（默认取消），非交互拒绝并提示 `--cli-dir`/`--force-cli`（Windows `-CliDir`/`-ForceCli`）；不静默覆盖。
- **未安装/手工配置场景**：可用包根 `feedstock-connector` 以引导模式（`FEEDSTOCK_CONNECTOR_BOOTSTRAP=1 feedstock-connector setup --install-dir <数据目录>`；Windows 包根 `feedstock-connector.cmd`）直接生成配置，并用 `serve --config` 运行；数据接入/下载用 `feedstock-connector-agent --work-root <数据目录> guide|validate|ingest|download`（无直跑模式、不接受 `--config`/`--pat`/`--pat-file`/`--home`）。安装后的日常管理请使用全局 CLI（`status`/`start`/`mcp config`/`ca`）与 agent CLI。完整选项、CA 指纹核对、所有权约束、自动签发/已有证书、系统信任（默认检查/确认默认是/非交互尝试/失败继续、`--install-system-ca`/`--no-install-system-ca`）与续期见 [connector-setup.md](connector-setup.md) 第 5.4 节；`feedstock-connector ca download`/`ca trust` 见第 5.5 节。
- **升级与卸载**：对原安装目录重跑对应安装器保留 `data/`；`--reconfigure`/`-Reconfigure` 重新运行 setup。升级清理旧 `feedstock-connector-download`/`feedstock-connector-ingest`、`<install>/skills`、`<data>/skills` 与旧 `.download-tmp` 残留；卸载清理 `<install>/skills` 与旧 agent 工具残留（数据目录默认保留；数据目录位于安装目录内时清理 `.download-tmp`/`.ingest-tmp`），不保留旧命令入口。卸载统一为 `feedstock-connector uninstall [--purge-data] [--yes]`（或 `<安装目录>/connector.sh uninstall ...`、Windows 的 `connector.cmd uninstall`/`uninstall-connector-windows.cmd`）：默认保留 `data/`；交互模式先确认卸载，再询问是否同时清除数据目录（默认否）；`--purge-data`/`-PurgeData` 在交互模式下仍会询问；非交互删除数据需 `--purge-data`/`-PurgeData` 配合 `--yes`/`-Yes`；`--yes`/`-Yes` 跳过确认，非交互未显式确认退出 2。卸载仅在当前指针指向自身时删除本项目 marker 全局 CLI、`feedstock-connector-agent` 与指针；指针缺失、指向其他安装或无效时保留 CLI 与指针并提示（Windows 另按归属清理 PATH 项、快捷方式与卸载注册项；升级未显式传 `-CliDir` 且旧 CLI 位置有效时沿用原位置）。

### 7.3 启动、管理与接入

安装后的主流程（Linux 与 Windows 一致；全局 CLI 管理实例，配置/PAT/CA 由 agent CLI 从 `--work-root` 工作根读取）：

```bash
feedstock-connector status                  # 安装信息、进程/容器状态与中心在线状态
feedstock-connector status --json           # 固定 8 字段 JSON（无秘密）
feedstock-connector info --json             # 安装摘要 JSON（含 source_version 与 mcp_url）
feedstock-connector start                   # 启动（独立包后台 serve / 容器 compose / Windows 托盘）
feedstock-connector logs --lines 100        # 查看日志
feedstock-connector-agent --work-root <数据目录> guide                 # 查看唯一 agent 接入指南
feedstock-connector-agent --work-root <数据目录> validate --request ./ingest-request.json  # 离线预检
feedstock-connector-agent --work-root <数据目录> ingest --request ./ingest-request.json    # 预检并提交本机接入
feedstock-connector-agent --work-root <数据目录> download --project-id <uuid> --file-id <uuid> --out ./report.md  # 下载已获授权文件
feedstock-connector mcp config --client     # 可直接粘贴到本机 MCP 客户端的完整 JSON（含敏感 PAT；勿写入日志/仓库）
feedstock-connector mcp config --json       # 完整诊断字段（含敏感 PAT；勿写入日志/仓库）
feedstock-connector uninstall --yes         # 卸载并保留 data/
feedstock-connector use /opt/feedstock-connector             # 切换当前实例
feedstock-connector --home /opt/feedstock-connector status   # 临时选择实例（不改指针）
```

- 全局 CLI 命令面：`status`、`info`、`setup`、`start`、`stop`、`restart`、`mcp config`、`ca download`/`ca trust`、`logs`、`use`、`uninstall`、`help`、`--version`（不含 `ingest`/`download`）；`--home`/`--json` 可写在命令前后（`--json` 仅 `status`/`info`/`mcp config`/`ca`）；`mcp config --client` 的 `--client` 是命令参数，与 `--json` 互斥（同时使用退出 2 且 stdout 为空），输出顶层 `mcpServers`、`feedstock_mcp` 仅 `url`/`headers`（无 `type`）的可粘贴完整 JSON；帮助/版本退出 0、未知命令/参数退出 2；实例控制入口直接调用支持 `start/restart --timeout <秒>`。`status` 在有效安装但进程未运行或 `online` 为 `false`/`unknown` 时仍退出 0；安装不完整或未完成 setup 退出 2 且不输出 JSON。字段、`online` 三态与退出码见 [connector.md](connector.md) 第 6.4 节。
- 接入请求体形状见 `spec/schemas/ingest-request.json`：`schema_version`、`project{name,summary,tags}`、`files[{path,local_disk_path,summary,content_hash,classification?}]`。`local_disk_path` 位于连接器主机：容器形态由 agent CLI 把宿主普通可读文件复制到 `<work-root>/.ingest-tmp/<任务ID>/` 并改写临时请求后经 serve 本地 API 提交（相对路径按当前工作目录解析；`/data` 或 `/data/...` 保持原样；不挂载宿主源文件）；独立包/Windows 直接读取宿主路径。`ingest` 提交前自动运行 Go 离线预检并拒绝错误请求；`validate` 不要求 `--work-root`（容器 `/data` 路径的预检规则见 [data-governance.md](data-governance.md) 附录 A）。详见 [connector.md](connector.md) 第 6.4/6.6 节与 [data-governance.md](data-governance.md) 第 7.3 节。
- 接入接口只接受本机回环直连（`127.0.0.1`/`::1`）；不信任 `X-Forwarded-For`/`Forwarded`。连接器每 `heartbeat_interval_ms`（默认 15 秒）向中心上报；超过 1 分钟未上报中心标记离线，取数返回 `409 connector.offline`。
- 本地存储采用 `blobs/sha256/<hash>` + 不可变 `manifests/<projectKey>/<snapshot_hash>.json` + `current/<projectKey>.json` + `pending/<projectKey>.json`；写入先 `tmp/` 校验再原子重命名；重启会按 `pending` 状态恢复或丢弃半成品，不产生额外版本。
- 未安装/排障直接入口：Linux `<安装目录>/app/bin/feedstock-connector serve --config <InstallDir>/data/connector.json`，Windows `<InstallDir>\app\bin\feedstock-connector.exe serve --config ...`；健康探测为 `feedstock-connector health --config <路径>`（容器 Compose healthcheck 使用同一命令）；详见 [connector.md](connector.md) 第 6.1–6.2 节。

### 7.4 作为系统服务运行（Linux 手工示例）

> 安装器不注册 systemd；以下仅作为需要手工托管时的示例，未纳入自动化验证。独立包默认由 `connector.sh` 后台运行并管理 pid/日志。

```ini
# /etc/systemd/system/feedstock-connector.service
[Unit]
Description=feedstock connector
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=feedstock
Group=feedstock
ExecStart=/opt/feedstock-connector/app/bin/feedstock-connector serve --config /opt/feedstock-connector/data/connector.json
Restart=on-failure
RestartSec=3
# 日志到 stdout/journald；不写秘密
StandardOutput=journal
StandardError=journal
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ReadWritePaths=/opt/feedstock-connector/data /opt/feedstock-connector/logs /opt/feedstock-connector/.run

[Install]
WantedBy=multi-user.target
```

- 配置、证书与私钥应限制为运行用户可读（`0600`）；`storage_dir` 指向可写目录；`/opt/feedstock-connector` 为示例安装目录，实际按 `--install-dir` 替换。
- 服务化与 systemd 单元未纳入当前自动化验证；当前验证以安装器/控制入口后台运行与包内 `serve`/`ingest` 为准。Windows/macOS 的服务化（Windows Service / launchd）未验证。

---

### 7.5 连接器 Linux 容器化安装/更新

Linux 运维交付可使用连接器容器离线包：

```bash
bash scripts/package-connector-container.sh   # → tmp/connector-container-package/
tar -xzf feedstock-connector-<release-version>-linux-<arch>.tar.gz
cd feedstock-connector-<release-version>
bash install-connector.sh
```

- 包内容（恰 11 文件）：`install-connector.sh`（安装/升级）、`connector.sh`（实例控制入口薄模板）、两个 Go 二进制（`feedstock-connector`/`feedstock-connector-agent`）、`config.example.json`、最小 `README.md`、`RELEASE-INFO`、`SHA256SUMS`、`docker/connector-compose.yaml`、`images/manifest.env` 与 `images/connector.tar`；不含源码、`docs/`、旧 helper、`skills/` 或 Node 运行时/`dist/`。完整清单由 `scripts/connector-container-package-files.txt` 维护；包内容门禁见 `scripts/check-connector-package.py`。
- 安装器默认交互式（询问安装目录、Compose 项目、HTTPS 端口与 MCP 端口；已有安装询问升级复用现有配置/升级重新运行 setup/取消；`--non-interactive` 用于自动化），支持 `--cli-dir`/`--force-cli` 与 `--reconfigure`。包内置 Go 连接器镜像（运行镜像无 Node，entrypoint 直接为 Go 二进制），目标机不需要 Node/npm/Go；首次安装通过一次性容器以引导模式执行 `setup`，随后启动常驻容器，数据目录为 `<安装目录>/data`（挂载到容器 `/data`）。
- 容器使用 host 网络，直接监听宿主 `9044`（或 `--port` 指定端口）与 `127.0.0.1:<MCP_PORT>`（默认 `CONNECTOR_PORT + 1`，或 `--mcp-port` 指定）；升级时对原安装目录重跑安装脚本，保留 `data/`、连接器身份、PAT、证书与原文存储；`--reconfigure` 会停服后重新运行 `setup`（默认沿用已有配置，可修改证书/CA/PAT/连接器/MCP 端口）；同一目录不能切换为独立包/Windows 形态。
- 管理入口为 `<安装目录>/connector.sh`（`status|info|start|stop|restart|logs|setup|mcp config|ca|uninstall|help`；不含 `ingest`/`download`）；全局 CLI 与实例控制入口由同一 Go 实现按实例执行，不调用 Docker 执行 agent 操作。数据接入与下载由宿主机 `feedstock-connector-agent --work-root <数据目录> guide|validate|ingest|download` 完成：`ingest` 把宿主普通可读文件复制到 `<work-root>/.ingest-tmp/<任务ID>/` 并改写请求后提交常驻 serve 本地 API（不挂载宿主源文件；`/data/...` 直接使用）；`download` 凭 ticket 直连连接器取数并原子写入宿主目标（不创建 `.download-tmp`、不启动一次性容器）；`mcp config --client` 离线输出可直接粘贴的客户端 JSON（HTTP 回环 URL、无 CA 字段），`mcp config --json` 输出完整诊断字段（CA 字段供 agent CLI HTTPS 与手动信任）；`status`/`info`/`ca` 均在宿主侧直接执行。Compose 的 `connector` 服务注入 `FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}`，使 MCP `feedstock_get_ingest_work_root` 返回宿主数据目录而非 `/data`。
- 与 Linux 独立包共用同一套 Go 二进制与 `setup`/`serve`/`health`/agent CLI/`mcp config` 行为、内嵌本地 MCP（5 工具）、实例控制命令面与全局 CLI；完整步骤、目录布局、工作根/`ingest` 任务临时目录规则与限制见 [connector-container.md](connector-container.md)。

---

### 7.6 独立包与 Windows 安装/卸载要点

- Linux 独立包：`scripts/package-connector.sh` 产出的包解压后运行顶层 `install-connector.sh`；支持 `--install-dir`、`--port`、`--mcp-port`、`--reconfigure`、`--non-interactive`、`--cli-dir`、`--force-cli`；后台 `serve` 使用 `.run/connector.pid` 与 `logs/`，不依赖 Docker 或 systemd；`--cli-dir`/`--force-cli` 与卸载语义同全局 CLI。
- Windows 包：`install-connector-windows.cmd` 安装到 `%LOCALAPPDATA%\feedstock-connector`（`-InstallDir` 可指定），支持 `-ListenPort`、`-CliDir`、`-McpPort`、`-ForceCli`、`-TrustSystemCa`/`-NoTrustSystemCa`、`-AutoStart`/`-NoAutoStart`、`-Start`、`-Reconfigure`、`-SetupArgs`；安装后可用 `feedstock-connector` 全局命令或 `<InstallDir>\connector.cmd`；卸载默认保留 `data\`，交互模式询问是否清除数据（默认否），`-PurgeData` 配合 `-Yes` 非交互删除，`-Yes` 跳过确认。详细人工验收清单见 [windows-connector-acceptance.md](windows-connector-acceptance.md)。
- 两种形态的安装器、控制入口与全局 CLI 在 Linux 上有自动化测试（`tests/connector/test-*.sh`）；Windows 仅静态检查与人工验收。

---

## 8. 验收脚本

所有脚本在仓库根运行，自动加载工具链与 `tmp/compose.env`；**不打印秘密**，失败诊断只输出状态码/code/request_id 或脱敏类别。产物在 `tmp/`（已 gitignore）。

### 8.1 一键全量验收（推荐）

```bash
bash scripts/e2e.sh
```

流程：预检（`9443` 空闲、Playwright/Chrome、无重启/不健康容器；失败退出 2 且不重置）→ `dev-down --volumes --purge`（重置数据卷与 `tmp/e2e`，保留 `tmp/compose.env` 与证书）→ `dev-up.sh`（构建/启动/健康）→ 后端 E2E → 连接器打包+冒烟（若连接器 Go 源码与 `scripts/build-connector-binaries.sh` 就绪）→ Web E2E（若 `tests/web/run.sh` 就绪）→ 日志敏感扫描 → 汇总。

- 任一步失败非零退出；失败后会尽量输出脱敏诊断（后端失败用例 ID、Web 日志路径、日志扫描命中类别/数量），并尝试恢复时钟偏移与停止连接器。
- 开关：`--skip-web`、`--skip-package`、`--skip-log-scan`、`--no-build`（不重建镜像；Web E2E 保留本地 `web/dist` 一致性检查）、`--keep-data`（不重置，要求当前干净）、`--fail-fast`、`--with-gates`。
- Web 产物在中心镜像构建期嵌入二进制；默认 `dev-up.sh` 重建镜像后 Web E2E 命中当前嵌入资源（跳过本地 `web/dist` 对比）；`--no-build` 时若本地存在 `web/dist` 会对比入口资源。
- 预检可通过 `E2E_ALLOW_UNSTABLE_CONTAINERS=1` 跳过容器稳定性检查（Chrome 会因 Docker/WSL 网络接口变化触发 `ERR_NETWORK_CHANGED` 并拖慢 Web E2E，不建议跳过）。
- `--with-gates` 追加代码与文档门禁（顺序固定）：文档检查 `scripts/check-docs.sh`（README/AGENTS 入口预算与全部 Markdown 相对链接）→ 部署静态门禁 `scripts/check-deploy-static.py`（连接器包清单/两二进制/`RELEASE-INFO`/`SHA256SUMS`/编码、无 Node/旧 helper/旧运行依赖、MCP 5 工具/新 instructions/agent 下载命令、生成的 `center.sh info`、中心嵌入与离线镜像唯一路径，不启动 Docker）→ Go 测试（`tests/center/run.sh`，临时 PG 端口默认 `55439`，`GATES_PG_PORT` 可覆盖）→ `scripts/contract-check.sh`（生成物临时目录为 `tmp/.sdk-gen`，点目录不被 Go 工具扫描，跑完仍清理）→ embedding `uv run pytest`（含真实模型，缓存缺失时按测试约定 skip）→ `web` `npm run check`（typecheck + 单测 + build）。默认不执行这些门禁；完整验收由 `bash scripts/e2e.sh --with-gates` 执行。
- 产物：`tmp/logs/e2e-run/{dev-up,backend,package,web,logscan,summary}.log`、`tmp/e2e/*`、`tmp/connector-package/*`。
- 数据丢失：默认重置会删除 `pgdata`、`center-data` 与 `tmp/e2e`；不要在有价值数据上直接跑 `e2e.sh`。
- `e2e.sh --with-gates` 不包含连接器本地 MCP/agent CLI 与安装器端到端、检索冻结门禁与中心/连接器离线打包；这些使用独立项目/端口/目录，不重置开发栈或人工验收环境，命令见第 8.4 节与 [tests/connector/README.md](../tests/connector/README.md)、[tests/deploy/README.md](../tests/deploy/README.md)、[tests/semantic-recall/README.md](../tests/semantic-recall/README.md)。

### 8.2 后端 E2E（覆盖 1–12 项）

```bash
bash scripts/e2e-backend.sh            # 干净栈 + 干净 E2E 状态；栈未起会自动 dev-up
bash scripts/e2e-backend.sh --fresh    # 先 dev-down --volumes --purge 再 dev-up（推荐单独跑时用）
```

- 入口：`tests/e2e/backend.py`（Python 3 标准库；`ssl` 信任 `tmp/certs/ca.crt`）；`tests/e2e/e2e_common.py` 为公共工具，`tests/e2e/logscan.py` 为日志扫描，`tests/e2e/mint_pat.py` 供打包冒烟签发临时 PAT。
- 使用真实 Compose 栈、真实 PostgreSQL、真实 embedding（`BAAI/bge-small-zh-v1.5`）与真实连接器（Go 两二进制；`scripts/e2e-backend.sh` 调用 `scripts/build-connector-binaries.sh` 构建到 `tmp/connector-binaries/`，以 `feedstock-connector serve --config` 启动，通过工作根 `tmp/e2e/connector-data/`（`connector.json` + `secrets/pat.txt`）调用 `feedstock-connector-agent --work-root <工作根> validate|ingest|download ...` 执行预检、接入与下载（`admin` 账户使用独立工作根夹具）；agent CLI 输出另做自身凭据/配置泄漏扫描；不使用旧 `--config`/`--pat`/`FEEDSTOCK_PAT` 直跑参数）。
- 覆盖范围：
  1. 初始 admin 登录/强制改密/密码策略/会话失效/重新登录/PKCE（access JWT claims、refresh 轮换、登出）、PAT 生命周期、登录失败审计；改密后当前与其他会话均失效、cookie 清除、旧会话不能 `/auth/me`、`/oauth/authorize`、取数；
  2. 用户/组/连接器/PAT（创建、权限边界、凭据重置/撤销、admin 保护）；
  3. 连接器启动、心跳、online、CORS 预检；
  4. 接入：created/unchanged/updated、移除/恢复（同一 `file_id` 与授权保留）、agent CLI `--work-root validate/ingest` 接入（含 `admin` 账户经独立工作根夹具提交）、agent CLI 预检阻断（业务凭据形态/坏 `content_hash`/未知字段/缺文件/缺 PAT：不提交、不触达连接器、无 `.ingest-tmp`、不回显匹配内容）、空列表/L3/L4/hash 不匹配/缺文件/重复 path/超 10 标签、凭据组合、非回环来源（主机 IP + 伪造转发头）、中心独立校验（结构/版本/算法/空列表/L3/L4/hash/密级变更/高于项目最高密级；失败后快照/文件/updated_at 与既有 active 授权及 `expires_at` 不变、bob 仍可取 ticket）、中心不可用 503 重试、连接器本地并发冲突、中心协议并发冲突；
  5. 第二项目 `研发知识库`（L1）、`管理员临时库`（admin 所有）、跨 owner/权限对比；
 6. 检索：无 q 排序、keyword/semantic/hybrid、snippet 截断、matched_by、过滤组合（connector_id/tag/classification/project_name/path/updated_from/to/access_status）、分页、非法参数 422、embedding 不可用 503 不静默降级、restricted/hidden 可见性矩阵（含 admin 对 hidden 描述符可见但取数 403、access_status=requestable）；8 通道加权 RRF、元数据词法/向量、`matched_files` 可空与查询参数（`top_k`/`candidate_k`/`rrf_k`/floors/组权重）由中心检索测试覆盖，E2E 保留上述检索回归与查询参数验证；
  7. 授权与取数：申请/待办/审批/拒绝/撤回/撤销（审批自由文本仅落 `decision_reason`，审计 reason 固定机器码）、组授权动态（离组即失效、重入恢复）、管理权（项目级管理权可管理普通授权/改摘要/标签、不可转授、不可改 discoverability、admin 强制撤销；文件级管理权只管理该文件授权、不可改文件摘要）、混合密级项目项目级 view/fetch_raw 422、批量同密级/跨 owner/`fetch_raw` 对 L1、admin 不能自授权/审批自己为受益人/不能读 L2 原文/持授权也不能读 hidden、owner 可取 hidden、ticket 签发/核销/一次性/重放/绑定/并发/过期（`CLOCK_OFFSET=6m`）/隐藏/撤权/停用、连接器离线（`CLOCK_OFFSET=8m` + 停连接器）、待审批 7 天过期（`CLOCK_OFFSET=192h`）；agent CLI `download` 成功/失败（六字段/字节与 SHA-256、已存在无 `--force`、`--force`、目录、错误文件、缺 PAT、无效工作根；不泄露自身凭据/配置）；
  8. 越权拒绝（未授权 L2、hidden、管理端点、越权改摘要）与审计范围（bob/alice/admin）、字段完整、无敏感、只读、无下载回执；
  9. 连接器离线/恢复、重启数据保留、时钟恢复；
  10. 停用/启用（PAT/session/access/refresh 失效、已发 ticket 失败、重新启用后授权恢复）、管理员重置密码与强制改密、admin 不可停用；
  11. 日志/输出敏感扫描（compose logs + 连接器日志 + 审计事件 + agent CLI 输出汇总；含自身凭据/配置/旧命令泄漏检查；仅输出类别/数量）；
  12. 写出 `tmp/e2e/e2e-state.json`、`tmp/e2e/connector-data/{connector.json,secrets/pat.txt}`、`tmp/e2e/scan-secrets.json`、`tmp/e2e/report.json`、`tmp/e2e/agent-cli-output.log`。
- 产物与权限：`e2e-state.json`、`connector-data/connector.json`、`connector-data/secrets/pat.txt`、`scan-secrets.json`、`agent-cli-output.log` 均 `0600`（`secrets/` 目录 `0700`）；`e2e-state.json` 含**当前有效**密码/凭据（供 Web E2E 复用）与 `connector_config` 路径，仅限本机验收，勿提交/外传。E2E 结束时连接器被停止，时钟恢复 `0s`，bob 无 active `fetch_raw`、项目均为 `public`（供 Web 自行申请/验证）。
- 离线自检：`python3 tests/e2e/backend.py --self-test`（校验快照 hash 固定向量、PKCE、脱敏、时间解析，不接触栈）。

### 8.3 Web E2E

```bash
bash tests/web/run.sh
```

读取 `tmp/e2e/e2e-state.json`（查找顺序：`E2E_STATE` → 当前仓库 `tmp/e2e`）；必要时用 Go 二进制 `tmp/connector-binaries/feedstock-connector serve --config "$connector_config"` 启动连接器（缺失或过期时由 `run.sh` 调用 `scripts/build-connector-binaries.sh` 构建；可用 `FEEDSTOCK_CONNECTOR_SERVER` 指定路径）。Playwright 使用系统 Chrome + `ignoreHTTPSErrors`（仅测试），输出在 `.browser-tmp/out`（已 gitignore；含状态/测试连接器日志）。global-setup 会创建唯一前缀的测试项目/用户并在**随机空闲端口**临时启动第二个真实连接器（仅测试期存在，结束即停；不是常驻服务）。`e2e.sh` 默认会先重建 center 镜像（含当前 `web/` 源码）再跑 Web；若用 `--no-build` 且本地存在 `web/dist`，`run.sh` 会校验中心静态资源与 `web/dist` 一致，不一致时以退出码 5 提示重建。`run.sh` 退出码：0 通过；2 缺 state/环境；3/4 连接器问题；5 dist 不一致。详见 `docs/web.md`。

### 8.4 分项命令

```bash
# Go 中心/集成测试（tests/center/run.sh 可自管临时库；或使用通用入口）
bash tests/center/run.sh                # 自管临时 pgvector（默认 55432，PG_PORT 可覆盖）→ go test ./...
bash tests/center/run.sh -count=1 ./... # 常用：全量一次
bash scripts/test-db.sh                 # 通用入口：起临时 pgvector（默认 55432）→ TEST_DATABASE_URL → go test ./...
bash scripts/test-db.sh --keep          # 仅起库并打印连接串（并行测试可 --port 55433 --name ...）
bash scripts/test-db.sh -- sh -c 'go test ./tests/center/...'

# 文档入口预算与相对链接（已纳入 e2e --with-gates 的 gates:docs）
bash scripts/check-docs.sh

# 部署静态门禁：连接器包清单精确 8/11/19 文件、两二进制/RELEASE-INFO/SHA256SUMS/编码、无 Node/旧 helper/旧运行依赖、MCP 5 工具/新 instructions/agent 下载命令、生成的 center.sh info、中心嵌入与离线镜像唯一路径（不启动 Docker；已纳入 gates:deploy-static）
python3 scripts/check-deploy-static.py

# 契约与生成物（会生成 tmp/.sdk-gen；点目录不干扰 go test，建议仍跑完清理）
bash scripts/contract-check.sh

# 连接器（Go 是主测试门禁；不依赖 Node/npm）
bash scripts/build-connector-binaries.sh   # 两二进制 → tmp/connector-binaries/（CGO_ENABLED=0、-trimpath）
bash scripts/run.sh go test ./src/internal/connector/... ./src/internal/agentcli/... ./src/internal/agentguide/... ./src/cmd/feedstock-connector/... ./src/cmd/feedstock-connector-agent/... -count=1
# 覆盖：配置/校验/存储与恢复/接入/取数/心跳/本地 MCP（5 工具/工作根）/超时与脱敏、setup/CA/信任、全局 CLI/实例控制、agent CLI（--work-root/预检/容器映射/下载/脱敏）与唯一指南

# 安装器、包内容、Windows 静态与系统信任（仓库根；独立包用真实包+fake 中心，容器测试用真实 Docker+fake 中心+隔离项目/目录/端口；系统信任 fake root/命令；不触碰开发栈/人工验收环境与宿主信任）
bash tests/connector/test-center-ca-trust.sh   # 中心安装器信任分支（fake root/命令）
bash tests/connector/test-standalone-install.sh # 独立包安装器 + fake 中心 + 全局 CLI/指针/升级/卸载
bash tests/connector/test-container-install.sh  # 容器离线包安装器 + 全局 CLI + 工作根 env + .ingest-tmp（真实 Docker + fake 中心；隔离项目/目录/端口）
bash tests/connector/test-windows-files.sh      # Windows 包结构/PE/编码/模板/安装器与卸载器静态检查
bash tests/connector/test-package-content.sh    # 已构建连接器包的两二进制/RELEASE-INFO/SHA256SUMS/禁止项/体积门禁

# embedding
cd src/embedding && uv run pytest

# Web
cd web && npm run check                 # typecheck + 单测 + build

# 本地 MCP/agent CLI：由连接器/agent Go 测试（src/internal/connector/mcp、instance、agentcli、agentguide）与部署实栈门禁覆盖

# 部署与安装：中心离线镜像包 + 连接器独立包/容器包端到端
bash scripts/e2e-installers.sh          # 先跑连接器分项测试（独立包安装器/容器安装器/Windows 静态/包内容/中心信任）；再构建/复用中心离线镜像包，用独立项目 feedstock-eval-17、端口 9143/9644（MCP 9645）验证中心安装器 + 连接器独立包安装/升级/卸载、MCP HTTP 5 工具（含本地指南/工作根）、agent CLI、CA 信任与 CLI ca
bash scripts/e2e-offline-packages.sh    # 中心/连接器容器离线包：自动复用当前 HEAD 已有包/镜像；--rebuild 强制重建；覆盖中心离线安装（无 Node/外置 Web、嵌入 Web）与容器包安装/升级/卸载、工作根 env/ingest 任务临时目录、MCP HTTP 回环、CA 信任与 CLI ca
bash scripts/install-center.sh --help   # 安装器全部参数与默认值
bash scripts/package-center-offline.sh  # 中心离线镜像安装/更新包 → tmp/center-package-offline/（唯一交付包）
bash scripts/package-connector.sh       # 连接器 Linux/Windows 独立包 → tmp/connector-package/
bash scripts/package-connector-container.sh  # 连接器 Linux 容器离线包 → tmp/connector-container-package/

# 检索评测（独立临时演示部署；示例见 tests/semantic-recall/README.md 第 5 节）
bash scripts/demo.sh deploy --dir tmp/eval --project-name feedstock-eval \
  --center-port 8943 --connector-ports 9943,9944
python3 scripts/semantic-recall-eval.py --dir tmp/eval/feedstock-eval --no-sweep \
  --search-mode hybrid --min-recall 1.0 --max-negative-hits 2
```

> 顺序提示：`scripts/contract-check.sh` 的生成物临时目录为 `tmp/.sdk-gen/`（已 gitignore，点目录不被 `go test ./...` 扫描）。`scripts/contract-check.sh` 优先 source `FEEDSTOCK_ENV_SH`，否则使用当前仓库 `tmp/.toolchain/env.sh`；`scripts/e2e.sh --with-gates` 固定先 docs check、Go 后 contract-check 的顺序，并在 contract-check 后清理 `tmp/.sdk-gen`。

> `scripts/test-db.sh` 默认端口 `55432` 与 `tests/center/run.sh` 一致；并行运行多个测试时请显式指定不同 `--port`/`--name`（如 `--port 55433`）。

---

## 9. 日志与最小披露

- 所有服务日志写 stdout/stderr（Compose `json-file` 驱动），连接器日志为 JSON lines；不写请求体、Authorization/cookie、密码、PAT、连接器凭据、ticket 明文、原文内容、access/refresh token。
- 中心日志包含 request_id，可与错误响应 `request_id`、审计事件关联；`search.execute` 审计只记模式/结果，不记查询词 `q` 与查询参数（也不记录响应内容）。
- 日志扫描（`tests/e2e/logscan.py`）：
  - 扫描 `docker compose logs`（center/embedding/db）、`tmp/e2e/connector.log`、`tmp/e2e/agent-cli-output.log`（后端 E2E 采集的 agent CLI 输出，经 `--extra-log` 合并）、打包冒烟连接器日志、`.browser-tmp/out/*.log`（Web 测试启动的状态/测试连接器日志）与各步骤日志；
  - 后端 E2E 另对 agent CLI 输出做自身凭据边界检查（不得出现 PAT/CA/`connector.json`/`secrets` 路径/旧参数/旧二进制或已知秘密；仅输出类别计数）；
 - 使用 `tmp/e2e/scan-secrets.json` 中的**实际秘密字面量**（初始/当前/重置密码、PAT、连接器凭据、ticket、access/refresh token、原文样本标记、JWT_SECRET）做精确匹配；存在 `.browser-tmp/out/web-e2e-setup.json` 时自动合并 Web 夹具秘密（测试用户初始密码、夹具文件内容/正文标记、Web 测试连接器配置中的 `credential`），也可用 `--web-setup`/`--extra-secrets` 显式指定；
  - 兜底模式：`fspat_`/`fsc_`/`fst_` 前缀、通用 JWT 三段模式（`eyJ...`，不依赖已知字面量）、Web 阶段合成密码前缀（`NewPass-`/`ResetPass-`/`BlkPass-`）；
  - **只输出类别与命中数量**，不输出秘密本身；命中任何一类即非零退出。`tmp/e2e/logscan.json` 记录计数、来源与扫描类别/模式。
- 审计事件另在 E2E 中做全量敏感扫描（不得含任何秘密/原文/查询词）；审计查询本身不写审计，审计无更新/删除接口。
- 错误响应遵循 `spec/errors.md`：`application/problem+json`，`detail` 不含原文、凭据或未脱敏个人信息；未知错误统一 `internal.error`，不泄露堆栈/内部路径。
- 初始密码交付与 `tmp/e2e/*` 文件属于本地验收秘密：权限 `0600`，不提交、不贴日志/工单；验收结束后可 `bash scripts/dev-down.sh --volumes --purge` 清理。

---

## 10. 数据与备份风险（务必阅读）

- **MVP 不提供备份与恢复**，也不提供自动清理与连接器原始数据删除入口；中心项目删除只清理项目/文件/版本/向量、关联授权与 ticket，不删除审计、连接器 blob/manifest。`pgdata`（全部元数据、授权、审计、ticket）、`center-data`（`/data`）/`ADMIN_PASSWORD_FILE`、连接器 `storage_dir`（全部历史原文 blob 与清单）均需部署方自行承担丢失风险。
- `bash scripts/dev-down.sh --volumes` 或 `bash scripts/e2e.sh` 的默认重置会**永久删除**上述数据卷与 `tmp/e2e`，不可恢复。
- 连接器本地存储不自动清理历史 blob/清单；文件内容一旦接入会持续占用磁盘，需按运维策略规划容量/清理（清理属范围外，且可能破坏可恢复快照与取数）。
- 密钥/凭据：`JWT_SECRET`、数据库口令、`ADMIN_INITIAL_PASSWORD`、PAT、连接器凭据仅存放于 `tmp/compose.env`、`/data`、配置 JSON、浏览器 cookie/内存或连接器配置中；泄漏后需按第 5/6/7 节轮换/撤销。MVP 无密钥管理服务、无在线证书轮换、无 token 撤销列表（access token 依赖 30 分钟 TTL + 每次请求查当前用户状态）。
- 真实业务数据请勿直接用于共享验收环境；仓库与脚本仅使用合成夹具。

---

## 11. 端口、网络与跨设备取数

- 宿主机对外：仅 `center` 的 `${CENTER_PORT:-8443}`（HTTPS）与连接器的 `9443`（HTTPS，单端口）。
- `db`（5432）与 `embedding`（8080）不发布端口；仅在 Compose 内部网络 `feedstock` 内可达。不要在 Compose 中为它们添加 `ports`；中心独立安装与离线包同样保持 `db` 不发布端口，避免与宿主或其他栈的 5432 冲突。
- 连接器单端口同时承载：
  - `POST /v1/projects/ingest`：本机接入，仅接受回环直连；需要用户 PAT + 连接器凭据；非回环来源一律 `403 access.denied`（不信任 `X-Forwarded-For`/`Forwarded`）。
  - `POST /v1/files/content?file_id=`：跨设备取数；`Authorization: Bearer <ticket>`；连接器先向中心核销，中心二次校验通过后才流式返回原文；支持 CORS（`allowed_origins`）、`Content-Disposition`、`X-Feedstock-Content-Hash`；不支持 Range/多文件/ZIP；不回传下载结果。
- 跨设备取数：
  1. 连接器 `public_fetch_origin` 使用调用方可达的地址（如 `https://<数据源主机IP或DNS>:9443`，固定路径 `/v1/files/content` 自动补全），并把该主机纳入证书 SAN（`external_ip` / 自动连接器域名 / `--extra-san`）；浏览器需能在 hosts/DNS 解析该主机；
  2. 连接器证书 SAN 包含该 IP/DNS：优先在 `setup` 中使用独立连接器主机名（部署域名子域）或允许 CIDR 内的主机 IP 由中心自动签发（`CONNECTOR_CERT_ALLOWED_DOMAINS`/`CONNECTOR_CERT_ALLOWED_CIDRS`），或使用组织 CA 预签证书；开发/验收证书用 `EXTRA_SAN_IPS` 或重签证书；调用方信任部署 CA/组织 CA；
  3. 防火墙放行 9443；`allowed_origins` 包含 Web 实际 Origin（`setup` 默认从中心证书 SAN 推导全部中心 origins）；
  4. 调用方按中心返回的 `connector_url` + `ticket` 直连取数，并用 `file_hash` 校验完整性；宿主机 agent CLI `feedstock-connector-agent --work-root <数据目录> download` 同样直连连接器并校验 SHA-256 后写入宿主目标。
- 反向代理/TLS 终止：当前不内置；如前置反向代理，需保持 `WEB_ORIGIN`、Origin 校验、cookie `Secure`、`/oauth/callback`、`/api/v1` 路径与 `X-Request-Id` 语义一致（未验证，见第 13 节）。
- 连接器 IP 白名单不在当前范围；互联网暴露时请自行加网络层访问控制。

---

## 12. 故障排查

| 现象 | 可能原因 | 处理 |
| --- | --- | --- |
| `dev-up.sh` 报 Docker 连接失败 | Docker 未启动/无权限；`$HOME/.docker` 只读导致 buildx 失败 | 启动 Docker；脚本已自动把 `DOCKER_CONFIG` 指向 `tmp/docker-config`，手动命令时也设置该变量 |
| 构建时下载 Go/npm/pypi/模型失败 | 网络/镜像源不可达 | 检查 `GO_DOWNLOAD_URL`、`GOPROXY`、`NPM_REGISTRY`/`NPM_REGISTRY_FALLBACK`（仅 Web 构建）、`HF_ENDPOINT`、`PIP_INDEX_URL`；源码构建/开发栈的本机应已有 `node:20-slim`、`debian:bookworm-slim`、`python:3.12-slim`（离线中心包已含数据库镜像；目标机安装不构建、不访问网络；连接器构建只需 Go 工具链与模块源） |
| 离线中心包安装报镜像/启动失败 | 镜像未正确加载/打标、端口占用、磁盘不足、数据库或 embedding 未就绪 | 看 `<安装目录>/app/tmp/logs/install-*.log` 与 `center.sh logs`；必要时用 `--rebuild` 重新构建离线包；不要手动 `docker compose up`（安装/运维均使用已加载离线镜像） |
| 修改 Web 后页面未更新 | 中心镜像内嵌 Web 产物未重建 | 执行 `scripts/dev-up.sh --build`（或 `docker compose build center`）并重启 center；`WEB_DIST_DIR` 仅开发覆盖 |
| center 一直 unhealthy，日志含 `open /certs/center.crt: permission denied` | `tmp/certs` 目录/私钥权限不对，或容器 gid 与证书属组不一致 | 重跑 `scripts/gen-certs.sh`（会修正目录 0755/私钥 0640），并确认 `tmp/compose.env` 的 `HOST_GID=$(id -g)` 与运行 `gen-certs.sh` 的用户一致；然后重跑 `scripts/dev-up.sh` |
| center 一直 unhealthy | 迁移失败/数据库口令或 `DATABASE_URL` 不一致/embedding 未就绪/JWT_SECRET 太短 | 看 `docker compose ... logs center embedding db` 与 `tmp/logs/dev-up.log`；确认 `JWT_SECRET` ≥32 字符；`tmp/compose.env` 中 `POSTGRES_*` 与 `DATABASE_URL` 一致 |
| health 正常但浏览器提示证书不受信任 | 未信任测试 CA/浏览器缓存了旧会话 | 运行 `scripts/windows-demo-setup.ps1`（Windows）或导入 `docker/certs/test-ca.crt` 后完全重启浏览器；`--force` 只重签叶子，无需重装 CA |
| Windows 页面可打开但下载报 `[network.error]` / `[connector.unreachable]` | 浏览器未信任测试 CA、旧标签页未重开、或 Windows→WSL 端口/证书链问题 | 运行 `scripts/windows-demo-setup.ps1` 看三项 `[ok]`（CA、端口、HTTPS），完全重启 Chrome/Edge 后重新打开页面；详见 `docs/demo.md` 2.1/FAQ |
| 登录后一直要求改密/改密失败 | 使用初始密码或重置后密码；弱密码 | 用初始密码登录后按策略改密（≥8 位、字母+数字、ASCII 可打印）；`e2e-state.json` 只保存改密后的当前密码 |
| 取数返回 `409 connector.offline` | 连接器未运行/心跳超过 60s/凭据被撤销/`fetch_url` 不可达 | 看中心 `/connectors/detail` 的 `online`/`last_seen_at`；检查连接器进程与日志、`center_url`、CA、时钟偏移（验收时 `CLOCK_OFFSET` 须恢复 `0s`） |
| 浏览器下载报 CORS/证书错误 | `allowed_origins` 不含 Web 实际 Origin；连接器证书 SAN 不含访问地址；CA 未信任 | 检查 `connector.json`、中心证书 SAN 与 `allowed_origins`；按需增加 `--extra-san`/`--extra-san-ips` 重签；信任 CA |
| 非回环接入负向测试未按预期（返回 200） | 连接器监听在 127.0.0.1 或测试连的是回环；或证书 SAN 缺主机 IP | 确认 `listen_host: 0.0.0.0`、证书 SAN 含主机非回环 IP、测试连 `https://<主机IP>:9443`；重跑 `scripts/gen-certs.sh` |
| 检索 semantic/hybrid 返回 503 | embedding 未就绪/模型下载失败/embedding 容器被停 | 看 `logs embedding`；首次启动模型加载需要时间；`compose ps` 等健康；不要静默降级（设计如此）；`keyword` 模式与无 q 不调用 embedding |
| 检索结果为空/语义或元数据不命中 | 准入下限过高（摘要 `SEMANTIC_MIN_SCORE=0.50`、元数据 `METADATA_MIN_SCORE=0.58`）、组权重被设为 0、q 为空被当无 q、hidden/restricted 不可见；换模型后未重置并重新接入导致模型/版本不一致 | 检查 q、`search_mode`、过滤条件 AND、项目 discoverability/授权；确认 `EMBEDDING_MODEL_ID`/`EMBEDDING_MODEL_VERSION` 与库内向量一致（换模型或向量方案变化时按 6.4 节重置数据卷并重新接入，不提供回填工具）；按 [semantic-recall.md](semantic-recall.md) 跑 `./demo.sh eval` 看召回与参数扫描 |
| 检索返回 422 `validation.failed`（`top_k` 字段） | `top_k` 与 `page_size` 同用，或与 `page > 1` 同用 | `top_k` 是单页返回条数，只能单独使用（`page=1` 可同用）；需要翻页时改用 `page`/`page_size` |
| E2E 报“已有 e2e-state.json/非干净状态” | 之前跑过 E2E，数据卷未重置 | `bash scripts/e2e.sh`（默认重置）或 `bash scripts/e2e-backend.sh --fresh`；不要手工删 `tmp/e2e` 而不清数据库卷（admin 密码已改） |
| 9443 被占用 | 残留连接器进程（手动启动/Web 测试） | `bash scripts/dev-down.sh`（仅停止 pid 文件或 cmdline 确为 `feedstock-connector serve --config <本仓库 connector.json>` 的连接器进程，不误杀编辑器/tail）或结束占用进程；再重试 |
| 连接器启动后 `start` 超时/健康检查失败 | 端口被占用、证书/CA 不可读或配置错误 | 运行 `feedstock-connector health --config <data>/connector.json --json` 查看 `https`/`mcp` 探测结果；查看 `feedstock-connector logs --lines 100`；确认 `listen_port`/`mcp_listen_port` 可绑定、TLS/CA 文件可读 |
| agent CLI 报当前实例不可用（退出 2） | `--work-root` 缺失/不存在/不可读，或工作根内 `connector.json`/`secrets/pat.txt`/CA 不可用 | 由运维确认工作根为包含 `connector.json` 与 `secrets/pat.txt` 的数据目录（可通过 MCP `feedstock_get_ingest_work_root` 获取）；agent CLI 不接受 `--config`/`--pat`/`--pat-file`/`--home`，不要传旧参数或回显路径/凭据 |
| 本地 MCP `feedstock_get_ingest_work_root` 返回 `mcp.work_root_unavailable` | 容器实例未注入 `FEEDSTOCK_CONNECTOR_WORK_ROOT`，或工作根不可用 | 确认 `docker/connector-compose.yaml` 的 `connector` 服务注入 `FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}` 且 `connector.env` 中 `CONNECTOR_DATA_DIR` 正确；独立包/Windows 检查数据目录是否可推导；工具不会返回 `/data` |
| `scripts/test-db.sh` 报端口 54432 占用 | 其他测试容器占用（如并行测试库） | `--port 55433 --name ...`；或 `docker ps` 查看后停止旧容器 |
| 时钟偏移测试后状态异常 | `CLOCK_OFFSET` 未恢复 `0s` | 设回 `0s` 并 `up -d --no-build --no-deps --force-recreate center`（`e2e.sh`/`backend.py` 收尾会自动恢复） |
| 重置后 admin 初始密码无效 | 数据卷仍存在（旧 admin 已改密）或 `tmp/compose.env` 中密码被改 | `--volumes` 重置数据卷，使 `ADMIN_INITIAL_PASSWORD` 在首次初始化时生效；或使用上次改密后的密码 |
| `feedstock-connector: command not found` | 全局 CLI 目录不在 PATH | 按安装输出配置 PATH（`export PATH=...` 或写入 `~/.bashrc`/`~/.profile`）；Windows 重新打开终端或检查 HKCU `Path` |
| 安装/升级报全局 CLI 同名文件冲突 | 目标位置已有非本项目同名文件 | 交互确认替换；非交互改用 `--cli-dir`/`-CliDir` 或确认后加 `--force-cli`/`-ForceCli` |
| `feedstock-connector status` 报实例非法/指针无效 | 安装目录缺少/损坏 `install.env`、`INSTALL_DIR` 不一致，或指针指向非安装目录/符号链接 | 用 `feedstock-connector --home <安装目录> status` 定位；必要时重装，或 `feedstock-connector use <安装目录>` 重新写入指针 |
| 容器 `ingest` 报 `local_disk_path` 错误 | 源文件缺失/不可读、目录/非普通文件、非规范路径（`.`/`..`/`//`/尾部 `/`）、控制字符、非法 JSON，或磁盘空间不足/复制失败 | 改用连接器主机上的普通可读文件路径（相对路径按当前工作目录解析，`/data`/`/data/...` 保持原样），确认 `data/` 所在磁盘空间与读权限后重试；失败不会启动 ingest 容器 |
| 本地 MCP 返回 `403 access.denied` | 请求不是直接 loopback 对端、`Host` 存在但为空或不在白名单（`127.0.0.1:<mcp_port>`/`localhost:<mcp_port>`/`[::1]:<mcp_port>`），或带 `Origin` 头 | 使用 `http://127.0.0.1:<mcp_port>/mcp` 直连并保持精确 Host；不要经反向代理或浏览器调用 |
| 本地 MCP 返回 `400`（可能无 problem body） | HTTP/1.1 缺失或重复 `Host` 等畸形请求由 Go HTTP 服务器协议层直接拒绝 | 客户端必须发送单一、精确的 `Host`；协议层 `400` 与 handler `403` 均表示请求被拒绝，安全边界不变 |
| 本地 MCP 返回 `401`/`503` | PAT 缺失/不匹配，或 `data/secrets/pat.txt` 缺失/为空/不可读 | 重新运行 `feedstock-connector mcp config --client` 核对 PAT；完成 `feedstock-connector setup` 并确认 PAT 文件可读；检查 `WWW-Authenticate` 与错误码 |
| 粘贴 `mcp config` 输出到客户端报 JSON 解析错误 | 粘贴了 `--json` 的完整诊断 JSON（含多个顶层字段）或人读输出，而非纯客户端 JSON | 改用 `feedstock-connector mcp config --client`，stdout 仅完整 `mcpServers` JSON，可直接粘贴；`--json` 用于诊断/自动化 |
| 本地 MCP 返回 `400` + `-32602` | 非 `initialize` 请求缺少或使用了不支持的 `MCP-Protocol-Version` | 发送 `MCP-Protocol-Version: 2025-11-25`（或 `2025-06-18`） |
| `feedstock-connector mcp config` 退出 2 | 未完成 setup、配置缺失、`mcp_listen_port` 非法或等于 `listen_port`、PAT 缺失/为空或含非法字符，或同时使用 `--client` 与 `--json` | 修正 `connector.json` 的 `mcp_listen_port`（1..65535 且不等于 `listen_port`，或删除该字段按 `listen_port + 1` 推导）后重试；`--client` 与 `--json` 只选其一；注意输出含敏感 PAT，勿写入日志/仓库 |
| 连接器启动失败并提示 local MCP HTTP / EADDRINUSE | MCP 端口被占用或不可绑定 | 停止占用 `mcp_listen_port` 的进程，或在 `connector.json`/`setup --mcp-port`/`CONNECTOR_MCP_PORT` 指定其他端口；启动不会自动换端口 |
| 本地 MCP 连接失败（Connection refused） | 连接器未运行，或使用了错误的 MCP 端口（默认 `listen_port + 1`） | `feedstock-connector status`/`start`；用 `feedstock-connector info` 或 `mcp config --client` 核对 MCP 地址与端口 |
| `feedstock-connector-agent ... download` 退出 1 且提示连接器不可用 | 连接器未运行（下载需要本机连接器核销 ticket 并取数） | 由运维运行 `feedstock-connector start` 后重试；若提示 `connector.offline` 检查中心在线状态 |
| `feedstock-connector-agent ... download` 报目标已存在/目录/符号链接 | `--out` 已存在且未传 `--force`、指向目录或非普通文件；`--force` 只替换目标本身不写穿符号链接 | 确认目标路径并加 `--force`，或换用新的 `--out` 文件名 |
| 卸载提示保留全局 CLI/指针 | 当前指针缺失、指向其他安装或指针无效 | 先用 `feedstock-connector use <安装目录>` 指向要卸载的实例，或核对归属后手动清理 |
| Windows 终端中 `feedstock-connector` 不可用 | HKCU `Path` 已追加但当前终端未刷新 | 重新打开终端；仍不可用时检查 `%LOCALAPPDATA%\Microsoft\WindowsApps` 或 `<InstallDir>\bin` 是否在用户 PATH |

---

## 13. 已知限制与未完成项

- **平台/环境**：Linux（含 WSL2）为自动化验证平台；Windows 连接器包已完成结构/哈希/入口脚本检查，真实 Windows 安装、`setup`、证书信任、`ca` 命令与运行按 [windows-connector-acceptance.md](windows-connector-acceptance.md) 人工验收，**未完成前不得宣称 Windows 通过**；macOS 不提供包。未接入 CI；验收由本地脚本驱动。
- **部署形态**：仅 Docker Compose；无 Kubernetes、高可用、多副本、滚动升级、备份/恢复、监控告警、自动日志轮转（可自行配置 Docker log driver）；systemd/Windows Service 未实现。
- **证书**：开发/自动化验收使用仓库固定测试 CA（`docker/certs/test-ca.crt`）；独立部署使用自签部署 CA 或组织 CA，启用签发时中心自动签发连接器短期证书，`GET /api/v1/ca` 提供公开 CA 证书。无 CRL/OCSP、在线吊销/查询、自动续期或 CA 自动轮换；系统信任检查/确认/安装/复检与失败/拒绝分支已用 fake root 与 fake `openssl`/`sudo`/`install`/`update-*` 覆盖（不修改宿主信任），Linux 真实 root/免密 sudo 与 Windows 管理员/当前用户证书存储的成功路径需在目标主机补测；不修改浏览器独立 NSS 信任库；反向代理/TLS 终止未内置验证；连接器包签名与发布流程未实现。长期演示部署（隔离目录/端口/项目）见 [demo-deploy.md](demo-deploy.md)。**NAT/内外网访问、SAN 规划（内外 IP/统一域名）、多 fetch 地址等生产部署事项已记录在 [docs/backlog.md](backlog.md)「生产部署与网络（MVP 后）」，当前版本不实现；生产部署已确认连接器与中心使用同一组织 CA 签发。**
- **连接器**：以 Go 两二进制（`feedstock-connector`、`feedstock-connector-agent`）交付；Linux 容器离线包（11 文件）、Linux 独立包（8 文件）与 Windows 安装包（19 文件）三种形态只含两二进制、必要引导脚本、最小说明、配置示例与 `RELEASE-INFO`/`SHA256SUMS`（容器另含 Compose/离线镜像，Windows 另含 `.cmd/.ps1` 转发、托盘脚本与图标），不含 Node 运行时、可读源码、实现文档、测试、构建脚本或旧 helper；统一提供实例控制入口与全局 CLI `feedstock-connector`（不提供 `ingest`/`download`），支持安装/升级/`--reconfigure`/卸载与全局 CLI 冲突处理（`--cli-dir`/`--force-cli`、Windows `-CliDir`/`-ForceCli`），并提供 `setup`、`health` 探测、内嵌本地 MCP（5 工具）、`mcp config`、`ca` 与宿主机 agent CLI `feedstock-connector-agent`（`guide`/`validate`/`ingest`/`download`，仅 `--work-root` 选择实例，无直跑模式）；连接器包不含 `skills/`，不独立分发数据治理 SKILL 包；升级清理旧 agent 工具与旧 `skills` 残留（含 `<data>/skills`），卸载清理 `<install>/skills` 与旧 agent 工具残留，不保留旧命令入口。2026-12-30 三设备验收（1 Linux 中心 + 2 Windows 接入/取数节点）覆盖的是当时交付的 Windows 安装包（Node 内置运行时实现）的实机安装、CA 信任、接入与跨节点取数主链路及 TLS 数据链路；当前 Go 两二进制 Windows 包的实机安装、CA 信任、接入与跨节点取数，以及 Windows 其余人工清单项（旧 Node 同目录升级、WinForms 托盘、全局 CLI PATH、指针 ACL、安装/更新/卸载、启动项、证书存储、交互式 `setup`、本地 `/mcp`/`mcp config`/agent `download`/`ca` 等）仍需按 [docs/windows-connector-acceptance.md](windows-connector-acceptance.md) 逐项复验；系统服务化（systemd/Windows Service）未实现，仅给出 Linux 手工示例。跨设备取数需证书 SAN + 网络可达；NAT/复杂网络未验证。NAT/生产网络部署事项见 [docs/backlog.md](backlog.md)「生产部署与网络（MVP 后）」。
- **账户**：无自注册、SSO、MFA、登录失败锁定；access token 为无状态 JWT（TTL 约 30 分钟），停用通过每次请求查库与撤销 session/refresh/PAT 实现即时失效，不维护 JWT 黑名单；改密撤销全部 session/refresh 并过期 cookie（旧会话立即失效，已签发 access token 在 TTL 内仍可能有效，PAT 不因改密撤销）。
- **数据**：提供项目在中心的目录与索引删除（不删除连接器原始数据），无备份恢复、无自动清理；真实业务语料检索验收（L5）未完成，`docs/embedding-eval.md` 仅公开/回归集评测，公开集（EcomRetrieval、NFCorpus）与演示/挑战/留出集评测见 [design/semantic-recall.md](design/semantic-recall.md)、[semantic-recall.md](semantic-recall.md) 与 [tests/semantic-recall/README.md](../tests/semantic-recall/README.md)。
- **语义召回**：仅中文语义（`bge-small-zh-v1.5`），不承诺英文语义召回；采用确定性词法归一化、多 token 覆盖与摘要关键词 CJK 二元 n-gram + BM25，不做词典/统计中文分词；不默认引入 rerank/LLM 重排、查询改写或新 embedding 模型；不做正文 chunk；无匹配原因字段（`matched_by` 沿用 keyword/semantic/both，`matched_files` 可为空）；请求参数不写审计。公开集以 EcomRetrieval 为主，NFCorpus 仅作背景与权重敏感性；元数据通道与真实业务语料（L5）仍需验收，默认权重/k/floors 需按真实语料重标定；当前版本不保留旧版本/旧数据兼容，不提供回填或重建工具，换模型或向量方案变化时重置数据卷并重新接入，不提供在线双版本并行。
- **Agent 接入**：连接器内嵌本地 MCP 提供 5 个工具：检索、项目详情、访问申请 3 个中心工具 + 只读接入指南/工作根 2 个本地工具；由连接器同进程在独立 HTTP 回环端口 `127.0.0.1:<mcp_listen_port>` 提供（无需 CA），仅接受同主机 loopback 与 Host 白名单、使用连接器 PAT、单用户使用，不提供 stdio、远端 MCP/远端文件系统/远端交付或共享 HTTP 多用户部署；不支持 `2026-07-28` 无握手协议修订。唯一 agent 接入指南由 `feedstock-connector-agent guide` 与 MCP `feedstock_get_ingest_guide` 共用（源 `src/internal/agentguide/guide.md`），不包含当前实例的凭据/CA/配置/secrets；数据接入/更新由 `feedstock-connector-agent --work-root <数据目录> validate|ingest` 完成，下载由同一 agent CLI 的 `download` 完成；`mcp config` 离线输出运维配置（含敏感 PAT；CA 字段供 agent CLI HTTPS 与手动 CA 信任）。不提供治理写操作、检索 CLI、审批/拒绝/撤销/管理权操作或代他人申请；不再独立分发数据治理 SKILL 包。检索与访问申请通过本地 MCP 或中心 Web 完成；Windows 下本地 MCP/`mcp config`/agent `download`/`ca download`/`ca trust` 与系统信任未实机验证。
- **范围外**：数据检索 CLI、数据治理 MCP、独立 MCP 进程/stdio、共享 HTTP 多用户部署、远端 MCP/远端文件系统/远端下载交付、systemd/Windows Service、项目 ZIP、断点续传、Range、取数回执、字段级脱敏、L3/L4 支持、连接器 IP 白名单、CRL/OCSP、备份恢复、登录失败锁定、SSO/MFA、系统配置管理 API/界面。
- **验收记录**：构建/运行耗时、用例统计与日志扫描结果见 [acceptance-record.md](acceptance-record.md)。

---

## 14. 常见运维命令速查

```bash
bash scripts/setup-env.sh
DC="docker compose --env-file tmp/compose.env -f docker/compose.yaml"

bash scripts/dev-up.sh                     # 开发/验收栈：构建+启动+健康
bash scripts/dev-down.sh                   # 停止（保留卷）
bash scripts/dev-down.sh --volumes --purge # 停止并清数据卷/tmp/e2e/连接器包
bash scripts/e2e.sh                        # 全量验收（会重置开发数据卷）
bash scripts/e2e.sh --with-gates           # 全量验收 + 代码/文档门禁
bash scripts/e2e-backend.sh --fresh        # 单独跑后端（先重置）
bash scripts/package-center-offline.sh     # 中心离线镜像安装/更新包 → tmp/center-package-offline/（唯一交付包；详见 docs/center-install.md）
# 目标机：tar -xzf tmp/center-package-offline/feedstock-center-<release>-linux-<arch>.tar.gz && cd 解压目录 && bash install-center.sh
bash scripts/build-connector-binaries.sh   # 连接器两二进制 → tmp/connector-binaries/（CGO_ENABLED=0）
bash scripts/package-connector.sh          # 连接器 Linux/Windows 独立包 → tmp/connector-package/
bash scripts/package-connector-container.sh  # 连接器 Linux 容器离线包 → tmp/connector-container-package/
bash scripts/e2e-installers.sh             # 中心离线镜像包 + 连接器独立包端到端验证（独立栈，自清理）
bash scripts/e2e-offline-packages.sh       # 中心/连接器容器离线包端到端验证（独立栈，自清理）
bash scripts/run.sh go test ./src/internal/connector/... ./src/internal/agentcli/... ./src/internal/agentguide/... ./src/cmd/feedstock-connector/... ./src/cmd/feedstock-connector-agent/... -count=1  # 连接器/agent Go 测试
bash tests/connector/test-center-ca-trust.sh # 中心安装器信任分支（fake root/PATH，不修改宿主信任）
bash tests/connector/test-standalone-install.sh # 独立包安装器 + fake 中心 + 升级/卸载 + 全局 CLI/指针
bash tests/connector/test-container-install.sh  # 容器离线包安装器 + 全局 CLI + ingest/.ingest-tmp（真实 Docker + fake 中心；隔离项目）
bash tests/connector/test-windows-files.sh      # Windows 包结构/PE/编码/模板/安装器与卸载器静态检查
bash tests/connector/test-package-content.sh    # 已构建连接器包的两二进制/RELEASE-INFO/SHA256SUMS/禁止项/体积门禁
bash scripts/gen-certs.sh                  # 开发/验收证书：同步固定测试 CA + 签发/复用叶子（--force 仅重签叶子；--rotate-ca 仅维护者）
bash scripts/test-db.sh                    # 临时 pgvector + go test

# 连接器安装后的全局 CLI 与宿主机 agent CLI 示例（全局 CLI 当前实例由指针/--home 选择；agent CLI 仅由 --work-root 选择）
feedstock-connector status --json
feedstock-connector start
feedstock-connector-agent --work-root <数据目录> validate --request ./ingest-request.json
feedstock-connector-agent --work-root <数据目录> ingest --request ./ingest-request.json
feedstock-connector-agent --work-root <数据目录> download --project-id <uuid> --file-id <uuid> --out ./report.md
feedstock-connector mcp config --client    # 可直接粘贴到本机 MCP 客户端的完整 JSON（含敏感 PAT；勿写入日志/仓库）
feedstock-connector mcp config --json      # 完整诊断字段（含敏感 PAT；勿写入日志/仓库）
feedstock-connector uninstall --yes        # 默认保留 data/；--purge-data --yes 同时删除数据

$DC ps
$DC logs --no-color -f center
$DC exec center cat /data/admin-initial-password   # 初始密码（首次有效；勿外传）
bash scripts/demo.sh eval                  # 语义召回评测（独立演示部署；或部署目录内 ./demo.sh eval；开发内置演示见 docs/semantic-recall.md）
curl --cacert tmp/certs/ca.crt https://localhost:8443/api/v1/health
```

独立部署中心的管理入口为 `<安装目录>/center.sh`（`status|info|ca|up|down|logs|read-password`），详见 [center-install.md](center-install.md) 第 8 节。

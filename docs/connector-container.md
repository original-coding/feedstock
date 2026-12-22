# 连接器 Linux 容器化安装与升级

[返回文档索引](README.md) · [连接器终端配置](connector-setup.md) · [连接器实现说明](connector.md) · [中心 Linux 安装](center-install.md) · [部署与验收手册](deployment.md)

本文说明 Linux 上以 Docker 容器运行连接器的离线安装/更新包：包内携带预构建镜像，解压后执行安装脚本完成首次安装或同目录升级，数据目录持久化在安装目录下。

> 适用范围：Linux + Docker Compose + 离线镜像包；Windows 连接器仍使用自带 Node 运行时的安装包，不通过本流程。Windows 托盘后台形态不在本文范围。

## 1. 构建安装/更新包

```bash
bash scripts/package-connector-container.sh
```

- 从已提交 git 快照取连接器源码，构建镜像 `feedstock-connector:<version>`，并 `docker save` 到包内 `images/connector.tar`；源码只用于构建，不进入最终包。
- 最终包只包含安装/运行所需文件：`scripts/install-connector.sh`、`docker/connector-compose.yaml`、`docs/connector.md`、`docs/connector-setup.md`、`docs/center-install.md`、`skills/`（`feedstock-data-governance` 与 `feedstock-retrieval`）、`RELEASE-INFO`、`images/manifest.env` 与 `images/connector.tar`；不含连接器源码、`config.example.json`、README/AGENTS 或镜像构建文件。目标机不需要 Node/npm。
- 产物：`tmp/connector-container-package/feedstock-connector-<version>-linux-<arch>.tar.gz`。镜像按构建主机架构生成，目标机架构必须一致。
- 自动复用：脚本按当前 HEAD 版本检查已有连接器镜像与最终离线包；当前版本的镜像已存在时跳过 `docker build`，最终离线包已存在时跳过镜像构建与打包；`--rebuild` 强制重建镜像并重新打包。
- 首次构建需要的来源与 `docs/deployment.md` 一致（Node 基础镜像、npm 源；可用 `NODE_IMAGE`、`NPM_REGISTRY`、`NPM_REGISTRY_FALLBACK` 覆盖）。

## 2. 安装与升级

```bash
tar -xzf feedstock-connector-<version>-linux-<arch>.tar.gz
cd feedstock-connector-<version>
bash scripts/install-connector.sh
```

安装器默认是交互式：不加 `--non-interactive` 时依次询问安装目录、Compose 项目名与端口（默认 9044）；首次安装会再次确认，已有安装会询问“1) 升级并复用现有配置（不重新运行 setup，默认）、2) 升级并重新运行 setup（默认沿用已有配置，可修改证书/CA/PAT/连接器）、3) 取消”。确认后加载镜像，并通过一次性容器运行连接器 `setup`（提示中心地址、CA 指纹/文件、数据源账户、PAT 与对外取数地址等）。首次安装后才启动常驻服务。

非交互安装（自动化）：

```bash
bash scripts/install-connector.sh --non-interactive \
  --install-dir "$HOME/.local/share/feedstock-connector" --port 9044 \
  -- --non-interactive \
  --center-url https://center.example.internal:9043 \
  --ca-fingerprint <64位小写hex> \
  --username alice --password-file /data/password \
  --public-fetch-url https://connector.example.internal:9044/v1/files/content
```

- 安装选项（`--install-dir`、`--project-name`、`--port`、`--reconfigure`、`--non-interactive`）由安装器处理；`--` 之后的参数原样传给连接器 `setup`。
- 数据目录固定挂载到容器 `/data`，安装器会拒绝 `--install-dir`、`--config`、`--secrets-dir`、`--storage-dir`、`--listen-port` 等会破坏布局的 setup 参数。
- 首次安装必须完成 `setup`；已有安装默认只替换镜像与 `app/` 并重启，保留 `data/` 中的连接器身份、PAT、TLS 证书、CA 与原文存储。证书续期、更换 CA 或修改配置时，可在交互菜单中选择“升级并重新运行 setup”，或非交互加 `--reconfigure`（安装器会先停服，再重跑 setup；setup 会从 `data/` 中的原有 `connector.json`、`secrets/pat.txt` 与 `secrets/ca.crt` 读取默认值，默认复用已有连接器身份和 PAT）。
- 升级：解压新版本安装包，对原 `--install-dir` 重跑 `scripts/install-connector.sh`；`CONNECTOR_DATA_DIR`、连接器 ID、凭据与项目不受影响。
- `--install-system-ca` 在容器内不可用；请使用 `--ca-fingerprint`/`--ca-file`，并在调用方/浏览器另行信任部署 CA。

### 2.1 CA 与证书

- 默认 CA 来源为从中心下载并核对指纹（`--ca-fingerprint`）；也可用 `--ca-file` 提供经核对的部署 CA。
- 默认向部署 CA 自动申请连接器证书；中心未启用签发时，使用已有证书路径：`--tls-cert-file`/`--tls-key-file`（证书与私钥须在数据目录内，容器路径如 `/data/connector.crt`）。完整规则见 [connector-setup.md](connector-setup.md)。
- 自动签发的 SAN 由 `setup` 按实际 `public_fetch_url`、非通配 `listen_host` 与 loopback 派生；跨设备调用时把 `public-fetch-url` 设为调用方可达的 IP/DNS，并确保中心允许该 SAN。

## 3. 目录布局与持久化

```text
<安装目录>/
  app/
    docker/connector-compose.yaml
    docs/
  skills/                       # 随连接器包安装/更新；外部 agent 可链接此目录
    feedstock-data-governance/
    feedstock-retrieval/
  data/                         # 挂载到容器 /data；升级保留
    connector.json
    secrets/pat.txt
    secrets/ca.crt
    secrets/tls.crt
    secrets/tls.key
    storage/                    # 内容寻址原文、快照清单与当前指针
  connector.env                 # Compose 运行期变量（0600）
  install.env                   # 安装状态（版本、项目、端口、镜像、数据目录）
  connector.sh                  # 管理入口
  install-info.txt              # 非秘密安装摘要
```

- 运行时容器只把 `<安装目录>/data` 挂载到 `/data`；Node 运行时与 `dist/` 在镜像内，`app/` 不挂载进容器。数据目录由安装器创建；非 root 安装时属主为安装用户（容器也以该用户运行），root 安装时为中心镜像内非 root 用户运行。`data/` 与 `secrets/` 不随包发布，也不进入镜像。
- `skills/` 随连接器包安装和更新：升级时整体替换技能目录，不修改 `data/`、连接器身份、PAT 与证书。外部 agent 通过符号链接使用技能，例如把 `<agent 技能目录>/feedstock-data-governance` 链接到 `<安装目录>/skills/feedstock-data-governance`（检索技能同理；是否链接整个 `skills/` 目录按客户端约定）。技能不保存独立配置：数据治理技能从技能文件真实路径解析安装目录，使用 `<安装目录>/connector.sh`、`data/connector.json` 与 `data/secrets/pat.txt`；检索技能使用 MCP 客户端配置（可引用安装目录中的 `center_url` 与 PAT 文件）。
- 连接器不自动清理历史原文 blob/清单；磁盘容量由部署方规划。
- 连接器容器使用 **host 网络**：直接监听宿主 `CONNECTOR_PORT`（默认 9044），不发布 Compose 端口映射；因此同机可通过 `127.0.0.1` 访问中心和本机 API。该端口需在宿主防火墙放行。
- 容器只运行服务；`setup`/`ingest` 由安装器或管理入口启动一次性容器执行，共用同一数据目录。

## 4. 管理入口 `connector.sh`

安装完成后生成 `<安装目录>/connector.sh`：

| 命令 | 说明 |
| --- | --- |
| `status` | 安装信息、容器状态与健康、数据目录 |
| `info` | 安装摘要 |
| `up` | 启动/重启容器并等待健康 |
| `down [--volumes]` | 停止并移除容器；`--volumes` 同时删除 `<安装目录>/data`（永久丢失） |
| `logs [--lines <n>] [-f]` | 查看连接器日志 |
| `setup [setup 参数...]` | 停服后运行 `setup`（证书续期/重新配置），成功后重启 |
| `ingest --request <文件> [--pat-file <路径>]` | 通过运行中的连接器提交本机接入；默认使用 `/data/secrets/pat.txt` |
| `help` | 帮助 |

- `ingest` 的请求文件是宿主文件，管理入口把它送入一次性容器的 stdin；`local_disk_path` 必须指向连接器容器内可读的路径（通常位于 `/data/...`）。
- 也可以用原始 `docker compose -p <project> --env-file <安装目录>/connector.env -f <安装目录>/app/docker/connector-compose.yaml ...` 管理，但推荐通过 `connector.sh`。

## 5. 与独立连接器包的关系

- 本文的容器包用于 Linux 运维安装/升级；`scripts/package-connector.sh` 产出的自带 Node 运行时包仍保留，用于不走容器的 Linux/Windows 场景。
- 两个包共用同一套连接器 `setup`/`serve`/`ingest` 行为与配置格式；差别只在运行载体、安装布局、持久化目录与网络方式。
- 连接器实现、权限与取数规则不变；见 [connector.md](connector.md) 与 [docs/current.md](current.md)。

## 6. 已知限制

- 仅 Linux + Docker Compose 单机；无 systemd 托管、自动续期、CRL/OCSP、在线证书吊销、备份恢复、回滚或镜像签名。
- 使用 host 网络，一个宿主端口同时只能运行一个连接器；多实例需分配不同 `--port` 或使用独立宿主。
- 安装包按主机架构构建；跨架构需在目标架构上重新打包。
- 容器内不安装系统信任；调用方信任由部署方/浏览器单独处理。
- Windows 连接器不通过本流程安装；其托盘后台形态为独立交付项。

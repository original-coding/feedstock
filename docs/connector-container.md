# 连接器 Linux 容器化安装与升级

[返回文档索引](README.md) · [连接器终端配置](connector-setup.md) · [连接器实现说明](connector.md) · [中心 Linux 安装](center-install.md) · [部署与验收手册](deployment.md)

本文说明 Linux 上以 Docker 容器运行连接器的离线安装/更新包：包内携带预构建连接器镜像、两个 Go 二进制（`feedstock-connector`、`feedstock-connector-agent`）与安装器，解压后执行顶层 `install-connector.sh` 完成首次安装或同目录升级；安装器同时生成实例控制入口、安装全局 CLI `feedstock-connector` 与宿主机 agent CLI `feedstock-connector-agent`，并写入当前实例指针。数据目录持久化在安装目录 `data/` 下，既是宿主侧工作根（`--work-root`），也通过 `FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}` 暴露给容器内 MCP。连接器包不携带 Node 运行时、可读 JS/TS 源码、实现文档、旧 helper 或旧 agent 工具。

> 适用范围：Linux + Docker Compose + 离线镜像包；Windows 连接器使用 Go 两二进制安装包与托盘应用（见 [windows-connector-acceptance.md](windows-connector-acceptance.md)），Linux 无 Docker 场景使用独立包（见 [connector.md](connector.md) 第 7 节）。

## 1. 构建安装/更新包

```bash
bash scripts/package-connector-container.sh [--ref <git-ref>] [--out-dir <目录>] [--rebuild]
```

- 从已提交 git 快照构建 Go 多阶段镜像 `feedstock-connector:<release-version>`（`CGO_ENABLED=0` 编译两个二进制 `feedstock-connector`、`feedstock-connector-agent`；运行阶段 `debian:bookworm-slim` + `ca-certificates`，非 root、无 Node/npm、无源码、无实现文档，entrypoint 直接为 `/app/bin/feedstock-connector`），并 `docker save` 到包内 `images/connector.tar`；宿主侧同时产出两个 Linux 二进制供安装器与 agent CLI 使用。
- 最终包恰为 11 个文件：`install-connector.sh`、`connector.sh`（实例控制入口薄模板）、`feedstock-connector`、`feedstock-connector-agent`、`config.example.json`、`README.md`（最小包说明）、`RELEASE-INFO`、`SHA256SUMS`、`docker/connector-compose.yaml`、`images/manifest.env` 与 `images/connector.tar`；不含连接器源码、`scripts/`、`docs/`、README/AGENTS、`skills/`、旧 agent 工具或镜像构建文件。目标机不需要 Node/npm 或 Go。完整文件清单由 `scripts/connector-container-package-files.txt` 维护，打包脚本与离线验证共用。
- `RELEASE-INFO` 记录应用/发布/项目版本、commit、`pattern=container`、`platform=linux-<arch>` 与 `image=feedstock-connector:<release-version>`；`SHA256SUMS` 覆盖包内除自身外全部文件（含 `images/*`），解压后 `sha256sum -c SHA256SUMS` 必须通过。
- `package-info.txt` 记录应用版本/发布版本、项目版本、commit、架构、镜像、包大小与 SHA-256、内容/结构校验结果。
- 产物：`tmp/connector-container-package/feedstock-connector-<release-version>-linux-<arch>.tar.gz`。镜像按构建主机架构生成，目标机架构必须一致。
- 自动复用：脚本按当前发布版本检查已有连接器镜像与最终离线包；当前版本的镜像已存在时跳过 `docker build`，最终离线包已存在时跳过镜像构建与打包；`--rebuild` 强制重建镜像并重新打包；已提交快照之外的工作区改动不会进入包。
- 首次构建需要的来源与 `docs/deployment.md` 一致（Go 工具链/模块、Debian 基础镜像、Go 下载源；可用 `GO_DOWNLOAD_URL`、`GOPROXY`、`RUNTIME_IMAGE` 等覆盖）。
- 包内容门禁：`python3 scripts/check-connector-package.py --archive <包> --require-binaries --require-sha256sums` 校验两二进制、`RELEASE-INFO`/`SHA256SUMS`、11 文件清单、禁止项与镜像内容（无 Node、非 root、两二进制可执行、含 CA 证书）；`tests/connector/test-package-content.sh` 与 `scripts/e2e-offline-packages.sh` 执行该门禁与真实安装验证。Compose 的 `connector` 服务注入 `FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}`，使 MCP `feedstock_get_ingest_work_root` 返回宿主数据目录而非 `/data`；该 env 已随 `docker/connector-compose.yaml` 打入包内。

## 2. 安装与升级

```bash
tar -xzf feedstock-connector-<release-version>-linux-<arch>.tar.gz
cd feedstock-connector-<release-version>
bash install-connector.sh
```

安装器默认交互式：依次询问安装目录、Compose 项目名、连接器 HTTPS 端口（默认 9044）与本地 MCP HTTP 回环端口（默认连接器端口 + 1，即 9045）；首次安装会确认，已有安装提供“1) 升级并复用现有配置（不重新运行 setup，默认）、2) 升级并重新运行 setup（默认沿用已有配置，可修改证书/CA/PAT/连接器/MCP 端口）、3) 取消”；已有安装交互式升级沿用已保存/默认 MCP 端口时识别本实例旧服务占用，不误报端口冲突，首次安装遇到真实占用仍提示重输。首次安装加载镜像后，通过一次性容器（`docker run --rm --pull=never --network host --user <uid>:<gid> -v <data>:/data <image> setup --install-dir /data --listen-port <端口> --mcp-port <端口> ...`，引导模式）运行连接器 `setup`（提示中心地址、CA 指纹/文件、数据源账户、PAT 与对外取数地址等；安装器传 `--no-install-system-ca`，容器内不检查/提示/安装系统信任），随后启动常驻服务并完成宿主侧系统信任处理（检查已信任→未信任交互确认默认是→root/sudo 安装→复检；失败/拒绝给出手工命令并继续）。容器一次性 setup 只挂载 `<data>:/data`；`--` 后的宿主侧输入文件参数（`--password-file`/`--new-password-file`/`--pat-file`/`--ca-file`/`--connector-credential-file`/`--tls-cert-file`/`--tls-key-file`）由安装器安全暂存到 `<data>/.setup-tmp/` 并改写为 `/data/.setup-tmp/...`，`--pat-output-file` 回写宿主目标、`--password-stdin` 经 `-i` 传入，setup 结束后清理暂存目录。安装完成后在 `<安装目录>/connector.sh` 生成实例控制入口，并安装全局 CLI、`feedstock-connector-agent` 与当前实例指针。

非交互安装（自动化）：

```bash
bash install-connector.sh --non-interactive \
  --install-dir "$HOME/.local/share/feedstock-connector" --port 9044 \
  -- --non-interactive \
  --center-url https://center.example.internal:9043 \
  --ca-fingerprint <64位小写hex> \
  --username alice --password-file /data/password \
  --external-ip 192.168.1.20 \
  --public-fetch-origin https://connector.example.internal:9044 \
  --extra-san dns:connector.example.internal
```

安装选项：

| 选项 | 说明 |
| --- | --- |
| `--install-dir <目录>` | 安装目录（默认 `$HOME/.local/share/feedstock-connector`；环境变量 `CONNECTOR_INSTALL_DIR`） |
| `--project-name <名称>` | Compose 项目名（默认 `feedstock-connector`；禁止 `feedstock`/`feedstock-demo`；升级时不可更改） |
| `--port <端口>` | 连接器 HTTPS 监听端口（默认 9044；容器使用 host 网络） |
| `--mcp-port <端口>` | 本地 MCP HTTP 回环端口（默认连接器端口 + 1，仅绑定 `127.0.0.1`；不得与连接器端口相同；也可用环境变量 `CONNECTOR_MCP_PORT`） |
| `--trust-system-ca` | 显式将部署 CA 安装到宿主系统信任（不询问确认；非交互需 root 或 `sudo -n`） |
| `--no-trust-system-ca` | 真正跳过宿主系统信任检查与安装（不读取系统 bundle；输出“已跳过/未检查”，记录 `CA_TRUST_STATE=skipped`；可稍后运行 `feedstock-connector ca trust`） |
| `--cli-dir <目录>` | 全局 CLI 安装目录（默认 root `/usr/local/bin`、普通用户 `$HOME/.local/bin`） |
| `--force-cli` | 目标位置存在非本项目同名文件时显式覆盖（默认拒绝/询问） |
| `--reconfigure` | 已有安装上停服并重新运行 setup（保留 `data/`，默认沿用已有配置） |
| `--non-interactive` | 非交互模式；setup 与全局 CLI 冲突处理均以非交互运行（环境变量 `CONNECTOR_INSTALL_NON_INTERACTIVE=1`） |
| `--` | 其后的参数原样传给连接器 setup |

- 数据目录固定挂载到容器 `/data`；安装器拒绝 `--install-dir`、`--config`、`--secrets-dir`、`--storage-dir`、`--listen-port`、`--mcp-port` 等会破坏布局的 setup 参数。`--` 后的 `--install-system-ca`/`--no-install-system-ca` 会映射为宿主系统信任请求并从容器 setup 参数中剥离（等价于 `--trust-system-ca`/`--no-trust-system-ca`），避免容器内重复提示；安装器始终向 setup 传 `--no-install-system-ca`。
- 宿主系统信任默认行为：先检查宿主是否已信任 `<data>/secrets/ca.crt`（已信任不提示不安装）；未信任时交互确认（默认是），非交互尝试安装（仅 root 或 `sudo -n`，不等待密码）；拒绝/失败/无权限时警告+中文手工命令并继续完成安装，不误报已安装。升级/同目录重装即使不运行 setup 也检查；`--reconfigure` 同样处理；CA 文件缺失（系统信任模式）跳过并明确提示。可用环境变量 `CONNECTOR_INSTALL_TRUST_CA=1|0` 显式安装/跳过。宿主侧信任检查/安装/手工命令由 Go 的 `ca` 实现执行（不再依赖外部 helper 脚本），支持 Debian/Ubuntu、RHEL/Fedora、SUSE、Arch、Alpine，锚文件为 `feedstock-connector-ca.crt`；不修改浏览器 NSS。详见 [connector-setup.md](connector-setup.md) 第 5.4 节。
- 安装器首次安装/重新配置预检连接器端口与 MCP 端口；升级未传 `--mcp-port` 时沿用已保存的 MCP 端口，已有配置无 `mcp_listen_port` 时按 `listen_port + 1` 推导；变更 MCP 端口需同时 `--reconfigure`。
- 首次安装必须完成 `setup`；已有安装默认只替换镜像与 `app/` 并重启，保留 `data/` 中的连接器身份、PAT、TLS 证书、CA 与原文存储。证书续期、更换 CA 或修改配置时，可在交互菜单选择“升级并重新运行 setup”，或非交互加 `--reconfigure`（安装器先停服，再重跑 setup；setup 从 `data/` 中的原有 `connector.json`、`secrets/pat.txt` 与 `secrets/ca.crt` 读取默认值，默认复用已有连接器身份和 PAT）。
- 升级：解压新版本安装包，对原 `--install-dir` 重跑 `install-connector.sh`；`CONNECTOR_DATA_DIR`、连接器 ID、凭据、项目与工作根不受影响。升级时若未传 `--cli-dir` 且 `install.env` 记录了 `GLOBAL_CLI_PATH`，安装器沿用原 CLI 目录；`--cli-dir` 显式指向新位置时原位置由本项目安装的 CLI 不会自动删除。镜像标签随发布版本变化时 `compose up -d` 重建容器；同版本升级若镜像未变化则可能保持同一容器，但数据、入口、全局 CLI、`feedstock-connector-agent` 与指针仍按当前安装更新。
- 同目录形态切换：已有安装的 `INSTALL_KIND` 不是 `container`（例如独立包或 Windows 安装）时拒绝并提示改用新目录或对应安装器；非空目录、缺少/非法 `INSTALL_FORMAT`、`INSTALL_DIR` 不一致、`app`/`data` 为符号链接等会被拒绝。
- 升级时清理安装目录与 `data/` 下残留的旧 `skills/` 目录、旧 `feedstock-connector-download`/`feedstock-connector-ingest`（安装目录、CLI 目录与 `app/bin/` 中的旧残留）、旧 helper 脚本（`connector-control.sh`/`connector-cli*.sh`/`connector-ca-trust.sh`）与临时残留（含旧 `data/.download-tmp`；`.ingest-tmp` 保留并按陈旧策略清理）；卸载时清理 `<install>/skills`、`connector-ca-trust.sh` 与旧 agent 工具残留，数据目录位于安装目录内时清理 `<data>/.download-tmp`/`<data>/.ingest-tmp`，不清理 `<data>/skills`（`--purge-data` 才随数据目录删除）；安装器不安装、不更新任何技能目录，也不保留旧命令入口。

### 2.1 CA 与证书

- 默认 CA 来源为从中心下载并核对指纹（`--ca-fingerprint`）；也可用 `--ca-file` 提供经核对的部署 CA。
- 宿主系统信任由安装器统一处理（容器内不执行）；`--trust-system-ca`/`--no-trust-system-ca`、交互确认默认是（空回车=是；EOF/读取失败取消）、非交互 `sudo -n`、失败继续与手工命令见第 2 节与 [connector-setup.md](connector-setup.md) 第 5.4 节。显式跳过真正跳过检查/安装，不误报已信任；安装器在 `install.env` 统一记录 `CA_TRUST_STATE`（`trusted`/`installed`/`skipped`/`missing`/`declined`/`not_installed`；无本地 `secrets/ca.crt` 时写 `missing`，信任安装成功 `installed`、失败 `not_installed` 且不阻塞安装）与 `CA_TRUST_STORE`（锚文件路径/实际目标）。
- 手动下载/信任可在宿主运行 `feedstock-connector ca download` / `ca trust`（不进入容器、不要求连接器运行）；系统信任未就绪时浏览器/HTTPS 客户端需重启或单独信任。
- 默认向部署 CA 自动申请连接器证书；中心未启用签发时，使用已有证书路径：`--tls-cert-file`/`--tls-key-file`（证书与私钥须在数据目录内，容器路径如 `/data/connector.crt`）。完整规则见 [connector-setup.md](connector-setup.md)。
- 自动签发的 SAN 由 `setup` 自动派生：loopback、`<SHA-256(connector_id)[:8]>.feedstock-connector.internal`、`external_ip`（默认 `127.0.0.1`）、非通配 `listen_host` 与 `--extra-san`；`public_fetch_origin` 主机必须在其中。跨设备调用时把 `external_ip` 设为连接器可达 IP，或把独立主机名加入 `--extra-san` 并把 `public-fetch-origin` 设为对应 origin，同时确保中心允许该 SAN（默认允许 `feedstock-connector.internal` 后缀）；详见 [connector-setup.md](connector-setup.md) 第 10 节。
- 非交互安装未显式传 `--public-fetch-origin` 时，`setup` 默认使用 `https://127.0.0.1:<连接器端口>`（`external_ip=127.0.0.1`）；需要其他对外地址时通过 `--` 传 `--external-ip` / `--public-fetch-origin` / `--extra-san`。

### 2.2 全局 CLI、PATH 与当前实例指针

- 安装器把 Go 主二进制安装为全局 CLI `feedstock-connector`，并把宿主机 agent CLI `feedstock-connector-agent` 安装到同目录：root 默认 `/usr/local/bin`，普通用户默认 `$HOME/.local/bin`，`--cli-dir` 覆盖；安装后在 `install.env` 写入 `GLOBAL_CLI_PATH`。CLI 目录冲突检查覆盖两个入口，升级/卸载清理旧 `feedstock-connector-download`/`feedstock-connector-ingest` 残留。
- 目标不存在或为本项目已安装 CLI（旧 marker 脚本或可识别为本项目二进制）时安装/更新；目标为其他程序时交互询问“清空并替换 / 取消并改用 `--cli-dir`”（默认取消），非交互拒绝并退出 3、提示 `--cli-dir`/`--force-cli`；目录一律拒绝；符号链接不写穿。安装器在 CLI 冲突时保留已安装好的连接器本体，按提示加 `--force-cli` 或改用 `--cli-dir` 重跑即可完成 CLI 与指针。
- 当前实例指针：`${XDG_CONFIG_HOME:-$HOME/.config}/feedstock-connector/current`（目录 0700、文件 0600、单行绝对安装目录）；安装/升级成功后自动更新。`--home`/`FEEDSTOCK_CONNECTOR_HOME` 只临时选择实例，不修改指针；`feedstock-connector use <目录>` 校验后更新指针。
- 全局 CLI 目录不在当前 `PATH` 时，安装器只打印 `export PATH=...` 与写入 `~/.bashrc`/`~/.profile` 的配置示例，不自动修改 profile。重新打开终端或按提示配置后即可在任意目录执行 `feedstock-connector status` 等命令。
- 卸载默认保留 `data/`；交互模式会询问是否清除数据（默认否），非交互用 `feedstock-connector uninstall --purge-data --yes` 删除数据。卸载清理全局 CLI 与 `feedstock-connector-agent`（仅当前指针指向本安装时）并清理旧 agent 工具残留；详见 [connector.md](connector.md) 第 6.4 节。

## 3. 目录布局与持久化

```text
<安装目录>/
  app/
    bin/                          feedstock-connector、feedstock-connector-agent
    docker/connector-compose.yaml
  data/                           # 挂载到容器 /data；升级保留；宿主工作根（--work-root）
    connector.json
    secrets/pat.txt
    secrets/ca.crt
    secrets/tls.crt
    secrets/tls.key
    storage/                      # 内容寻址原文、快照清单与当前指针
    .ingest-tmp/                  # 容器 ingest 任务临时目录（按需创建，任务结束清理）
  connector.sh                    # 实例控制入口（0755；薄包装，调用 app/bin/feedstock-connector）
  connector.env                   # Compose 运行期变量（0600）
  install.env                     # 安装状态（0644；INSTALL_FORMAT=1、INSTALL_KIND=container、项目/端口/镜像/数据目录/GLOBAL_CLI_PATH、CA_TRUST_STATE/CA_TRUST_STORE 等）
  install-info.txt                # 非秘密安装摘要
  .docker-config/                 # 可写 Docker 配置目录（按需创建）
```

- 安装目录不包含 `connector-control.sh`、`connector-cli*.sh`、`connector-ca-trust.sh`、旧 `feedstock-connector-download`/`feedstock-connector-ingest` 或旧 Node 运行时/`dist/`；这些旧资产已退役（升级/卸载会清理残留）。`connector.sh` 仅设置 `FEEDSTOCK_CONNECTOR_CONTROL_ENTRY=1` 与 `FEEDSTOCK_CONNECTOR_INSTALL_DIR` 后 `exec "$DIR/app/bin/feedstock-connector" "$@"`。
- `install.env` 关键字段：`INSTALL_FORMAT=1`、`INSTALL_KIND=container`、`INSTALL_DIR`、`PROJECT_NAME`、`CONNECTOR_PORT`、`MCP_PORT`、`CONNECTOR_DATA_DIR`、`HOST_UID`、`HOST_GID`、`CONNECTOR_UID`、`CONNECTOR_IMAGE`、`SOURCE_VERSION`（发布版本）、`SOURCE_APP_VERSION`（应用版本）、`SOURCE_COMMIT`、`INSTALLED_AT`、`UPDATED_AT`、`GLOBAL_CLI_PATH`（升级时保留首次 `INSTALLED_AT`）、`CA_TRUST_STATE`/`CA_TRUST_STORE`（系统信任处理结果）；不含 PAT、连接器凭据或私钥；agent CLI 不读取该文件。`connector.env` 承载 `COMPOSE_PROJECT_NAME`、`CONNECTOR_IMAGE`、`CONNECTOR_PORT`、`CONNECTOR_DATA_DIR`、`CONNECTOR_UID`、`HOST_GID`，Compose 用其把 `FEEDSTOCK_CONNECTOR_WORK_ROOT` 设为 `${CONNECTOR_DATA_DIR}`。
- 运行时容器只把 `<安装目录>/data` 挂载到 `/data`；两个 Go 二进制在镜像内 `/app/bin/`，`app/` 不挂载进容器。数据目录由安装器创建；非 root 安装时属主为安装用户（容器也以该用户运行），root 安装时以镜像内非 root 用户（`CONNECTOR_UID=10001`）运行。`data/` 即工作根：在宿主机执行 `feedstock-connector-agent --work-root <安装目录>/data validate|ingest|download`；容器内 MCP 的 `feedstock_get_ingest_work_root` 通过 `FEEDSTOCK_CONNECTOR_WORK_ROOT` 返回该宿主数据目录，未注入时返回 `mcp.work_root_unavailable` 且绝不返回 `/data`。`data/` 与 `secrets/` 不随包发布，也不进入镜像。
- 连接器不自动清理历史原文 blob/清单；磁盘容量由部署方规划。
- 连接器容器使用 **host 网络**：HTTPS 直接监听宿主 `CONNECTOR_PORT`（默认 9044），本地 MCP 由容器内同进程监听宿主 `127.0.0.1:<MCP_PORT>`（默认 `CONNECTOR_PORT + 1`，即 9045；明文 HTTP、无 TLS/CA、不随 `listen_host` 改变），不发布 Compose 端口映射；因此同机可通过 `127.0.0.1` 访问中心、本机 API 与本地 MCP（`http://127.0.0.1:<MCP_PORT>/mcp`，仅 loopback、Host 白名单、连接器 PAT）。HTTPS 端口需在宿主防火墙放行；MCP 端口只监听回环。容器形态的本地 MCP 依赖 host 网络，其他网络命名空间/其他主机/其他容器不支持。
- 镜像 healthcheck 使用 Go 健康探测：`/app/bin/feedstock-connector health --config /data/connector.json`；`start`/`restart` 等待容器健康状态（`healthy`/`running`，默认 60s）。
- 常驻容器只运行 `serve`；`setup` 由安装器/控制入口经一次性容器执行（引导模式）；数据接入/下载由宿主机 agent CLI `feedstock-connector-agent --work-root <安装目录>/data` 执行（`ingest` 按 `.ingest-tmp` 规则复制改写，`download` 直接写宿主目标）；`mcp config`、`ca download`/`ca trust`、`status`、`info`、`uninstall` 在宿主侧由 Go 实现完成，不启动一次性容器。`ca` 不进入容器、不调用 Docker。
- 连接器包不包含 `skills/`，安装器也不创建或更新技能目录；不独立分发数据治理 SKILL 包（唯一 agent 指南由 `feedstock-connector-agent guide` 与 MCP `feedstock_get_ingest_guide` 共用，源 `src/internal/agentguide/guide.md`）；升级清理旧 `skills/`（含 `<data>/skills`）与旧 agent 工具残留，卸载清理 `<install>/skills` 与旧 agent 工具残留（数据目录默认保留）。

## 4. 管理入口 `connector.sh`

安装完成后生成 `<安装目录>/connector.sh`（全局 CLI 与用户直接调用使用同一命令面）：

| 命令 | 说明 |
| --- | --- |
| `status [--json]` | 安装信息、容器状态与健康、中心在线状态；`--json` 输出固定 8 字段（含 `online` 三态） |
| `info [--json]` | 安装摘要；`--json` 输出固定 9 字段（含 `source_version` 与 `mcp_url`） |
| `start [--timeout <秒>]` | 启动/重启容器并等待健康（默认 60s）；不删除数据 |
| `stop` | 停止并移除容器（`compose down --remove-orphans`，不删数据卷） |
| `restart [--timeout <秒>]` | 停止后重新启动并等待健康；不删除数据 |
| `logs [--lines <n>] [-f]` | 查看连接器日志（Compose 日志；默认 100 行） |
| `setup [setup 参数...]` | 停服后运行一次性容器 `setup --install-dir /data --listen-port <端口>`（引导模式）；成功后重启；容器 setup 不检查/安装系统信任，宿主侧由控制入口处理（`--install-system-ca`/`--no-install-system-ca` 映射为宿主信任请求并从容器参数剥离） |
| `mcp config [--client\|--json]` | 离线输出本地 MCP 配置（HTTP 回环 URL；`--client` 可直接粘贴到本机客户端且无 `type`/无 CA 字段；不调用 Docker；含敏感 PAT） |
| `ca download [--out <文件>] [--force] [--json]` | 在宿主侧导出部署 CA 到本机文件（不进入容器、不要求连接器运行；优先 `<data>/secrets/ca.crt`，缺失时从中心获取） |
| `ca trust [--yes] [--json]` | 在宿主侧检查并安装部署 CA 到系统信任（已信任不提示；未信任交互确认默认是或 `--yes`；EOF/读取失败取消；失败给出手工命令与退出码；从中心获取时保存 `<data>/deployment-ca.crt` 稳定副本） |
| `uninstall [--purge-data] [--yes]` | 停止并移除容器，移除安装文件；仅当前指针指向自身时移除本项目全局 CLI、`feedstock-connector-agent` 与指针；默认保留 `data/` |
| `help [命令]` | 显示帮助 |

宿主 agent CLI `feedstock-connector-agent` 与全局 CLI 一并安装（同 CLI 目录）；数据接入/下载不在 `connector.sh` 命令面中，使用 `feedstock-connector-agent --work-root <安装目录>/data guide|validate|ingest|download`。agent CLI 在宿主机执行时**仅由配置中的 `/data` 路径视图**判定容器形态（不读取 `install.env`），把 `ca_cert_file`/`tls_cert_file`/`tls_key_file`/`storage_dir` 的 `/data/...` 路径映射为 `<work-root>/...`，不直接读取容器内 `/data`。`download` 只写 `--out`；容器 `ingest` 只写 `<work-root>/.ingest-tmp`（接入流程正常写入，需要该目录写权限）；两者均不调用 Docker。

- 全局 CLI 的 `start`/`stop`/`restart` 不接受参数；直接调用 `connector.sh` 时 `start`/`restart` 支持 `--timeout`。`setup` 的参数校验和退出码与其它形态一致；数据接入/下载由 agent CLI 按 §6.6 语义执行。
- **`status --json` / `info --json`**：固定字段与 `online` 三态语义见 [connector.md](connector.md) 第 6.4 节。容器形态下 `info` 直接读取宿主安装目录与 `data/connector.json`，不调用 Docker；`status` 直接读取宿主配置/PAT/CA、查询 Docker 容器状态并查询中心在线状态，不启动一次性容器。Docker 或镜像不可用时 `status --json` 仍输出固定字段（`process_state` 取可得状态或 `unknown`、`online:"unknown"`，退出 0；字段值按 JSON 规则转义引号、反斜杠与控制字符），人类输出说明原因并给出下一步。安装不完整或尚未完成 setup 时退出 2 且不输出 JSON。
- **容器 `ingest` 与 `local_disk_path`**：由宿主机 `feedstock-connector-agent --work-root <安装目录>/data ingest --request ...` 执行。先读取工作根 `connector.json` 判定容器形态并映射配置中的 `/data` 路径，再解析请求中 `files[].local_disk_path` 并在提交前运行 Go 离线预检；`/data` 或 `/data/...` 保持原样（`data/` 已挂载到 `/data`），相对路径按当前工作目录解析，其余宿主普通可读文件复制到 `<work-root>/.ingest-tmp/<任务ID>/` 下的唯一临时文件（序号前缀避免重名；符号链接解析为真实普通文件内容，悬空链接按缺失、指向目录按目录报错），并生成请求临时副本把对应路径改写为 `/data/.ingest-tmp/<任务ID>/<临时文件名>`；随后向常驻 serve 本地 API 提交（不直接写存储、不使用 `--direct`），项目并发由 serve 进程内锁保证（409 `connector.conflict`）；复制只要求当前用户可读，不依赖宿主挂载权限。缺失/不可读退出 1；目录/非普通文件/非规范路径（`.`/`..`/`//`/尾部 `/`）/控制字符/非法 JSON 退出 2；磁盘空间不足或复制失败在提交前报错并清理。任务目录 `0700`、复制文件 `0600`；非 root 时依赖宿主用户与容器运行用户一致、不 chown，root 安装时按工作根目录 owner UID/GID 调整 `.ingest-tmp`、任务目录、`.owner-pid` 与复制文件归属（不读取 `install.env`；默认容器运行 UID 通常为 10001，由工作根属主决定）。预检失败不创建 `.ingest-tmp`、不触达连接器。成功/失败/中断清理任务目录；`start`/`setup` 清理超过 1 小时且无存活持有进程的陈旧 `.ingest-tmp` 残留（空根目录保留）。错误均为中文并含下一步。`validate` 不要求 `--work-root`；未提供时 `/data` 路径不做映射猜测，输出非阻断 `[INFO]` 并在 `[OK]` 报告未离线核对，接入时再核对。
- **容器 `download`**：由宿主机 `feedstock-connector-agent --work-root <安装目录>/data download ...` 直接执行：中心项目详情校验 → 一次性 ticket → 直连连接器 HTTPS 取数 → 校验响应头/大小/SHA-256 → 在宿主目标目录用临时文件 + `fsync` + 原子重命名写入 `--out`（`--force` 只替换目标本身，不写穿符号链接；目标已存在/目录/非普通文件按规则失败并保留旧目标）。不挂载目标目录、不创建 `.download-tmp`、不启动一次性容器、不写 `data/`。下载需要连接器运行中；未运行退出 1 并提示 `start`；工作根/配置/PAT/CA 不可用退出 2 并提示由运维处理（不输出路径或凭据）。`--json` 输出宿主目标 `path` 与 `file_id`、`project_id`、`bytes`、`sha256`、`content_hash`，不含容器路径。
- **`ca download` / `ca trust`**：在宿主侧执行（不调用 Docker、不进入容器、不要求连接器运行）；来源优先 `<data>/secrets/ca.crt`，缺失时从实例中心 `GET /api/v1/ca` 获取并用实例 CA 或系统信任校验 TLS，校验 `X-Feedstock-CA-SHA256` 响应头。`ca download` 默认当前目录 `feedstock-deployment-ca.crt`、`--out` 精确路径、`--force` 不写穿符号链接、不覆盖实例 CA；`ca trust` 先检查（已信任 `already_trusted` 退出 0）、交互确认默认是（空回车=是；EOF/读取失败退出 1 并取消）、非 TTY 未加 `--yes` 退出 2、`--yes` 非 root 用 `sudo -n` 失败退出 1、交互 TTY 可 `sudo` 提示密码、安装后复检。`ca trust` 从中心获取时保存稳定副本 `<data>/deployment-ca.crt`，失败/拒绝/非 TTY/EOF 的 `manual_command` 与 `ca_file` 指向该路径，进程退出后仍可用；成功/失败均更新 `install.env` 的 `CA_TRUST_STATE`/`CA_TRUST_STORE`。JSON 字段与退出码见 [connector-setup.md](connector-setup.md) 第 5.5 节。
- **`mcp config`**：离线读取 `install.env`、`connector.json`、`data/secrets/pat.txt` 与 CA，不调用 Docker、不启动容器、不访问中心。`--client` 在 stdout 只输出可直接粘贴到本机 MCP 客户端的完整 JSON（顶层 `mcpServers`，`feedstock_mcp` 仅 `url`（`http://127.0.0.1:<mcp_port>/mcp`）/`headers`，无 `type`、无 CA 字段）；`--json` 输出 `transport`、`url`（`http://127.0.0.1:<mcp_port>/mcp`，端口取 `mcp_listen_port` 或 `listen_port + 1`）、`headers`、`ca_file`（容器 `/data` 映射为宿主路径，供 agent CLI HTTPS 与手动 CA 信任）、`ca_fingerprint`、`data_dir`（宿主路径，即工作根；`instructions` 注明容器内 `/data` 及通过 `feedstock_get_ingest_work_root` 获取宿主工作根）、`download_command`（`feedstock-connector-agent --work-root <data> download ...`）、`mcpServers` 与 `instructions`（诊断/自动化，不保证整段可直接粘贴）；`--client` 与 `--json` 互斥。PAT 缺失/为空/未 setup 退出 2 并提示先完成 setup；配置的 `mcp_listen_port` 非法或等于 `listen_port` 时退出 2；输出含敏感 PAT（运维配置面），勿写入日志或仓库；MCP 工具结果/指南/`initialize.instructions` 不含自身凭据。
- **卸载**：默认保留 `data/`；交互模式先确认卸载，再询问是否同时清除数据目录（默认否）；`--purge-data` 在交互模式下仍会询问（默认否）；非交互删除数据需 `--purge-data --yes`；`--yes` 跳过确认，非交互未传 `--yes` 退出 2 且不做修改。停止并移除容器（不删卷）后移除 `app/`、日志、`.docker-config`、`connector.sh`、`connector.env`、`install.env`、`install-info.txt` 与残留目录（含 `connector-ca-trust.sh`、`<install>/skills`、旧 `feedstock-connector-download`/`-ingest` 残留若存在；`<data>/skills` 不在卸载清理范围）；当前指针缺失、指向其他安装或无效时保留全局 CLI 与指针并提示；仅当指针指向自身时删除本项目全局 CLI、`feedstock-connector-agent` 与指针；递归删除前校验目标位于安装目录内，`--purge-data` 拒绝安装目录外的数据目录。卸载不移除已加载到本机 Docker 的镜像。
- 也可以用原始 `docker compose -p <project> --env-file <安装目录>/connector.env -f <安装目录>/app/docker/connector-compose.yaml ...` 管理，但推荐通过 `connector.sh` 或全局 CLI。

## 5. 与独立连接器包的关系

- 本文的容器包用于 Linux 运维安装/升级；`scripts/package-connector.sh` 产出的 Linux 独立包用于不走容器的 Linux 场景（Windows 另有独立 zip），同样提供顶层 `install-connector.sh`、`connector.sh`、两个 Go 二进制、全局 CLI、agent CLI 与卸载。
- 两个包共用同一套 Go 二进制与 `setup`/`serve`/`health`/`mcp config` 行为、agent CLI 的 `guide`/`validate`/`ingest`/`download`、内嵌本地 MCP（`http://127.0.0.1:<mcp_listen_port>/mcp`，5 工具）、实例控制命令面、全局 CLI 与配置格式；差别只在运行载体、安装布局、持久化目录与网络方式（容器形态多 `FEEDSTOCK_CONNECTOR_WORK_ROOT` 注入与 `/data` 映射）。
- 连接器实现、权限与取数规则不变；见 [connector.md](connector.md) 与 [current.md](current.md)。

## 6. 已知限制

- 仅 Linux + Docker Compose 单机；无 systemd 托管、自动续期、CRL/OCSP、在线证书吊销、备份恢复、回滚或镜像签名。
- 使用 host 网络，一个宿主 HTTPS 端口与一个 MCP 端口同时只能运行一个连接器；多实例需分配不同 `--port`/`--mcp-port` 或使用独立宿主。
- 安装包按主机架构构建；跨架构需在目标架构上重新打包。
- 容器内不安装系统信任；宿主系统信任由安装器/控制入口在宿主侧处理（`--trust-system-ca`/`--no-trust-system-ca`、`ca trust`），失败/拒绝不阻塞安装但会如实提示未安装与手工命令；真实 root/`sudo` 成功路径需在目标主机按验收清单补测。`mcp config` 仍输出 `ca_file`/`ca_fingerprint` 供客户端核对。
- 本地 MCP 仅监听 `127.0.0.1:<MCP_PORT>`、接受同主机 loopback 与 Host 白名单且使用连接器 PAT，依赖 host 网络；5 个工具中 `feedstock_get_ingest_guide`/`feedstock_get_ingest_work_root` 为本地只读，工作根由 `FEEDSTOCK_CONNECTOR_WORK_ROOT` 注入（缺失返回 `mcp.work_root_unavailable`，不返回 `/data`）。不提供远端 MCP/远端文件系统/远端下载交付，也不支持多用户共享连接器。
- 容器 `ingest` 的任务临时目录复制受 `data/` 磁盘空间与宿主文件读取权限影响；文件不会进入 `storage/` 布局；`start`/`setup` 清理陈旧残留。`download` 由宿主机 agent CLI 直连取数，需连接器容器运行；不经过一次性容器。
- Windows 连接器不通过本流程安装；其托盘后台形态为独立交付项。

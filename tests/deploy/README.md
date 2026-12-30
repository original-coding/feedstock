# 部署验证与回归（Linux 自动化）

本目录承载中心 Linux 离线镜像安装/更新包、连接器 Linux 独立包与连接器 Linux 容器离线包的真实部署验证：

- [`scripts/e2e-installers.sh`](../../scripts/e2e-installers.sh)：先运行仓库根连接器测试（含 `test-ca-trust.sh`），再从 HEAD 构建中心离线镜像安装/更新包（或 `--no-build` 复用已有离线包），在临时目录、独立 Compose 项目/网络/端口与安装目录中安装中心（加载离线镜像、不构建、无 Node/外置 Web），并用独立包顶层 `install-connector.sh` 安装/升级/卸载连接器，经全局 CLI `feedstock-connector` 验证实例控制、接入、检索、直连取数、本地 MCP HTTP 回环端点（Host 白名单/仅回环监听/三工具/L2 申请）、`mcp config`、`download`、`ca download`/`ca trust` 与实例选择。
- [`scripts/e2e-offline-packages.sh`](../../scripts/e2e-offline-packages.sh)：用当前 `HEAD` 的容器离线包（中心与连接器）验证容器化连接器的安装（自定义 `--mcp-port`）、升级、卸载、全局 CLI、`.ingest-tmp` 复制改写接入、本地 MCP HTTP 回环端点、`mcp config`、容器 `download`（`.download-tmp` + 宿主校验/原子复制）、宿主侧 `ca download`/`ca trust` 与检索闭环。

旧独立 `feedstock-mcp` 进程、`tests/mcp`、`scripts/e2e-mcp.sh`、`scripts/package-mcp.sh` 已删除，本目录不再引用；MCP 覆盖走已安装连接器的本地 HTTP 回环端点 `POST http://127.0.0.1:<MCP_PORT>/mcp`（仅绑定回环、无需 CA、独立于 HTTPS 连接器端口；不提供 `/v1/*`、`/health` 或其他路径）。HTTPS 连接器端口不再提供 `/mcp`（`404 resource.not_found`）。

验证不触碰开发栈（`feedstock`）与人工验收环境（`tmp/acceptance/feedstock-demo`），结束后默认清理全部临时资源；非交互安装显式跳过宿主系统信任写入，`ca`/信任分支使用 fake root、fake UID 与 fake `sudo` 验证，不改写真实 `/etc` 或系统证书存储。

相关文档：[中心离线镜像安装/更新包](../../docs/center-install.md) · [连接器终端配置](../../docs/connector-setup.md) · [部署与验收手册](../../docs/deployment.md) · [本地 MCP 使用指南](../../docs/mcp.md) · [本地 MCP 契约](../../spec/mcp/README.md) · [部署 CA 与连接器证书签发 ADR](../../docs/adr/0011-deployment-ca-and-connector-enrollment.md) · [连接器内嵌本地 MCP ADR](../../docs/adr/0013-connector-hosted-local-mcp.md) · [连接器包说明](../../src/connector/README.md) · [连接器测试](../../tests/connector/README.md) · [连接器二进制交付 ADR](../../docs/adr/0015-connector-binary-delivery.md)

## 运行

```bash
bash scripts/setup-env.sh             # 准备项目内工具链
python3 scripts/check-deploy-static.py # 快速静态门禁（MCP 下载命令/容器包清单/center.sh info/中心嵌入与离线镜像唯一路径；不启动 Docker）
bash scripts/e2e-installers.sh       # 7 个连接器分项测试 + 中心离线包/独立连接器包端到端验证（默认清理）
bash scripts/e2e-installers.sh --help
bash scripts/e2e-offline-packages.sh # 容器离线安装/更新包验证（默认清理）
bash scripts/e2e-offline-packages.sh --help
```

- 连接器容器离线包的文件清单由 `scripts/connector-container-package-files.txt` 与打包脚本、离线验证共用；新增/删除包内文件时同步更新该清单。

- 退出码：`0` 全部通过且清理完成；`1` 验证失败（含连接器测试失败）或清理/残留/保持校验失败；`2` 前置、参数或离线包构建失败。
- 失败时只输出脱敏诊断（类别/数量或已替换秘密的日志末尾）；加 `--keep-work` 可保留工作目录与临时中心栈用于排查（不自动清理）。
- 默认参数：Compose 项目/网络 `feedstock-eval-17`、中心 `https://127.0.0.2:9143`、连接器 `127.0.0.1:9644`、默认 MCP 端口 `9645`（连接器端口 + 1；第二实例显式使用不同端口）。端口 `8443/8543/9043/9044/9045/9243/9443/9445/9446/9543/9545/9546/9643` 为保留/其他栈常用端口，脚本会拒绝使用；启动前检查目标端口与项目资源是否空闲，有残留时需显式 `--reset-stale` 清理（仅清理本项目资源）或换参数。
- 离线包验证默认中心 `9153`、连接器 `9654`、自定义 MCP `9665`（`--mcp-port` 可改）；`--rebuild` 强制重建镜像与离线包。
- 选项：`--no-build`（复用已有 `tmp/center-package-offline/feedstock-center-*.tar.gz` 与 `tmp/connector-package/*`；要求中心离线包 commit 与当前 `HEAD` 一致、连接器包与当前 `HEAD` 的安装相关源码/文档一致）、`--rebuild-connector`、`--keep-work`、`--reset-stale`、`--project`、`--center-port`、`--connector-port`、`--work-dir`。
- 离线包验证自动检查 `tmp/center-package-offline/feedstock-center-<release-version>-linux-<arch>.tar.gz` 与 `tmp/connector-container-package/feedstock-connector-<release-version>-linux-<arch>.tar.gz`：当前发布版本的包/镜像已存在则复用并跳过对应构建，`--rebuild` 强制重建；容器包要求相关源码/文档已提交，否则验证会提示先提交并重建。
- 独立连接器包内容由 `src/connector`、`scripts/install-connector-standalone.sh`、`scripts/install-connector.sh`、`scripts/connector-control.sh`、`scripts/connector-cli*.sh`、`scripts/connector-ca-trust.sh`、`scripts/package-connector.sh`、`docs/connector*.md` 等决定，包复用/兼容检查同时覆盖 `docs/mcp.md` 等当前文档；任一与包内 `BUILD-INFO.json` 的 commit 不一致时会重新构建（`--no-build` 则直接失败并提示）。`e2e-installers.sh --no-build` 复用已有离线中心包与独立连接器包；默认从 `HEAD` 已提交快照构建中心离线镜像包（含 center/embedding 镜像）。
- 首次运行需要构建中心离线镜像包（含 center/embedding 镜像，依赖 Docker 构建缓存/网络）；连接器包缺失时的构建依赖 Node 运行时缓存或网络，失败会非零退出，不会省略 Windows 包。

## 前置条件

| 依赖 | 说明 |
| --- | --- |
| Linux + Docker 29+（`docker compose` 插件） | 当前用户可访问 Docker daemon；中心离线镜像包的构建来源与 `docs/deployment.md` 一致；目标机安装只加载离线镜像、不访问构建网络 |
| `openssl`、`curl`、`tar`、`sha256sum`、`python3`、`git`、`awk`、`grep`、`find`、`sort`、`ss` | `git` 用于从 `HEAD` 已提交快照生成中心离线镜像包与校验连接器包 commit；`ss` 用于断言 MCP 端口仅监听 `127.0.0.1`；Python 仅用标准库 |
| 连接器测试依赖 | `bash`/coreutils；`test-container-install.sh` 使用 stub Docker；`test-standalone-install.sh` 需要 `node`（可复用已构建产物）；伪 TTY 交互用 util-linux `script`（缺失自动跳过） |
| 空闲端口 | `e2e-installers.sh` 默认 `9143`（中心）、`9644`（连接器）与 `9645`（默认 MCP）；离线验证默认 `9153`/`9654`/`9665`；与开发栈/人工验收栈及其他临时栈隔离 |
| 非 loopback IPv4（可选） | 用于验证 MCP 端口在非 loopback 地址不可连接；无则记录跳过，仍由 `ss` 监听地址与连接器单测覆盖 |
| 磁盘/内存 | 与 `docs/deployment.md` 一致；一次只运行一套临时中心栈 |
| 开发栈/人工验收栈 | 可选；若运行中，脚本验证前后均保持运行且健康状态不降级（不修改其数据/配置） |

## 连接器分项测试（`e2e-installers.sh` 首先执行）

`scripts/e2e-installers.sh` 在构建/安装前依次运行下列仓库根脚本，失败即退出 `1`（不启动临时栈）：

| 脚本 | 覆盖内容 |
| --- | --- |
| `tests/connector/test-ca-trust.sh` | `scripts/connector-ca-trust.sh` 系统信任辅助库（fake root/PATH）：五发行版识别、已信任/未信任/锚文件回退/未知发行版/CA 缺失、root/`sudo -n`/交互 sudo/无权限/更新失败/复检失败、`ca_trust_apply_host` 已信任/非交互尝试/交互默认是/拒绝/EOF 取消/真正跳过（已受信任也不检查）/缺 CA、`install.env` 状态 |
| `tests/connector/test-center-ca-trust.sh` | 中心安装器信任函数（提取 `install-center.sh` 显式测试接缝 + fake root/PATH）：`--trust-system-ca` 非 root `sudo -n` 成功/失败/无权限、root 直装、交互默认回车/拒绝/EOF、`--no-trust-system-ca` 真正跳过且不调用 openssl/sudo、CA 缺失、`CA_TRUST_STATE`/`CA_TRUST_STORE` 映射；不触碰宿主信任 |
| `tests/connector/test-control-entry.sh` | `status/info --json` 固定字段（`info` 含 `mcp_url`）与无秘密、`online` 三态、`start/stop/restart/logs`、容器 `ingest` 复制到 `.ingest-tmp`/改写请求/清理与拒绝路径、`mcp config`（HTTP URL、`--client`/`--json`、`--home`、PAT 缺失/未 setup、非法 `mcp_listen_port`）、`download`、`ca download`/`ca trust`（fake root/伪 TTY，不触碰宿主信任；中心获取保存稳定 `deployment-ca.crt` 且失败/非 TTY 手工命令退出后可用；EOF 取消）、宿主信任命令守卫、卸载语义与其他实例保护、Windows 静态契约 |
| `tests/connector/test-global-cli.sh` | 帮助/版本/退出码、`--home` > 环境变量 > 当前指针、指针权限、CLI 冲突与 `use`、`download`/`mcp config`/`ca` 帮助与参数校验、`--json` 白名单与转发、Windows 静态契约 |
| `tests/connector/test-container-install.sh` | 容器安装器帮助/参数/退出码、`--mcp-port`/`MCP_PORT`、布局与 `install.env`、全局 CLI/指针/PATH、升级保数据与旧 `skills/` 清理、`mcp config` 离线/容器 `/data` 映射、容器 `download` `.download-tmp`、宿主系统信任（真正跳过/已信任/安装/失败/映射/互斥）、交互式升级沿用默认 MCP 端口不误报与首次安装冲突重输、宿主信任命令守卫、卸载语义（stub Docker，隔离 HOME/XDG） |
| `tests/connector/test-standalone-install.sh` | 独立包安装器帮助/受管 setup 参数/目录/形态校验、首次安装与后台启停、`--mcp-port`/`MCP_PORT`/升级保留/未 `--reconfigure` 拒绝、`mcp config`/`download`、宿主系统信任（真正跳过/已信任/安装/失败/映射/互斥）、交互式升级不误报默认 MCP 端口与首次安装冲突重输、宿主信任命令守卫、全局 CLI 冲突、卸载语义、启动/setup 失败恢复、打包产物顶层模板/无 skills |
| `tests/connector/test-windows-files.sh` | Windows 条目编码与 C0 控制字符禁令、控制入口与全局 CLI 模板（`download`/`mcp config`/`ca`、`-McpPort`/`-TrustSystemCa`/`-NoTrustSystemCa`、`ca trust` 更新 `install.env`、中心获取稳定 `deployment-ca.crt`、EOF 取消）、安装器 `-ListenPort`/两端口回读校准/占用预检/统一字段与真正跳过、卸载器参数、`install.env` 字段（含 `MCP_PORT`/`CA_TRUST_STATE`/`CA_TRUST_STORE`）、指针 ACL/PATH/冲突/归属清理、打包配置与无秘密（仅 Linux 静态检查） |
| `tests/connector/test-skill-package.sh` | 仅产出 `feedstock-data-governance-<release-version>.zip`、无检索技能/安装路径/凭据、10 文件清单与 CLI-only 内容、旧产物清理、`--format tar.gz` |

## 验证矩阵：`e2e-installers.sh`（中心 + Linux 独立连接器包）

| 用例 | 验证内容 |
| --- | --- |
| 0.1 预检 | 中心离线镜像包（`RELEASE-INFO pattern=offline-images`、`images/{center,embedding,db}.tar` 与 `manifest.env`、无源码/构建文件）与 Linux/Windows 连接器包存在；Linux 包顶层 5 文件（`install-connector.sh`/`connector-control.sh`/`connector-cli.sh`/`connector-cli-install.sh`/`connector-ca-trust.sh`）、`app` 运行所需文件（含内嵌 `dist/mcp*.js`/`dist/download.js`）、无 `skills/`/`scripts/`/`src/`/`tests/`/旧独立 MCP 资产；Windows zip 完整性、新模板/41+ 条目、编码与无 `skills/`、含内嵌 MCP 运行时、BUILD-INFO commit 与 Linux 一致；连接器包与当前 `HEAD` 安装相关源码/文档一致；中心/连接器/默认 MCP 端口空闲、无本项目残留 |
| 1.1 端口占用错误路径 | 安装端口被占用时安装器非零退出、诊断说明端口占用、不创建项目资源、无敏感模式命中 |
| 1.2 离线镜像包安装 | 从 `scripts/package-center-offline.sh` 产物非交互安装（`--no-trust-system-ca` 显式跳过宿主信任）：独立目录、加载包内镜像（不构建）、自签部署 CA、启用签发、健康检查；输出说明系统信任跳过/手工命令；`--no-trust-system-ca` 被记录 |
| 1.3 布局/隔离/权限 | `IMAGE_SOURCE=package`；`center.env` 0600、`install.env` 0644、`install-info.txt` 0644、`center.sh` 0755；证书目录 0750、证书 0644、私钥 0640 且属组 `HOST_GID`；独立项目/网络/数据目录/镜像；`CA_TRUST_STATE=skipped`、`CA_TRUST_STORE` 指向目标锚文件、无旧信任字段；`install-info.txt` 系统信任显示跳过 |
| 1.4 健康与证书 | 健康检查经访问主机（`127.0.0.2`）且校验 CA；中心证书 SAN 含 `localhost`、`127.0.0.1`、访问主机；CA 指纹本地独立重算并与 `install.env`/`install-info.txt` 一致 |
| 1.4b 嵌入 Web | 无外置 `web/dist` 的运行镜像仍返回首页（`/assets/index-*.js`）、嵌入 JS（200 + javascript）、`HEAD /`、SPA fallback 与首页 `Cache-Control: no-cache` |
| 1.5 `/api/v1/ca` 与安装信息 | 无认证 200、`application/pem-certificate-chain`、`Cache-Control: no-store`、`X-Feedstock-CA-SHA256` 与响应体首张证书指纹一致、无 `PRIVATE KEY`；`center.sh ca/info/status` 与安装日志/容器日志采集 |
| 1.6 初始密码 | `/data/admin-initial-password` 权限 600；`center.sh read-password` 与容器内文件一致；安装输出/日志/`install-info.txt`/`install.env`/`center.sh` 输出无明文 |
| 1.7 启用签发挂载与验收参数 | `docker inspect` 确认 CA 私钥/证书只读挂载、`CONNECTOR_CA_*` 注入正确；`CONNECTOR_OFFLINE_AFTER=8s` 生效；`serve --config-check` 通过；中心镜像/容器无 Node/npm、无 `/app/web/dist` 与 `/app/src`、含 CA 证书，镜像默认用户 `10001:10001` 且 entrypoint 直连二进制 |
| 1.8 管理员与数据源账户 | 初始密码登录要求改密；改密后旧密码失效；创建 `alice` 与 `bob`（bob 改密并签发临时 PAT，用于 L2 申请实栈） |
| 2.1 连接器包入口/模板/Windows 结构 | 旧 `src/mcp`、`scripts/package-mcp.sh`、`scripts/e2e-mcp.sh`、`tests/mcp` 不存在；Linux 包顶层 5 文件与辅助库；`install-connector.sh --help` 含 `--mcp-port`/`--trust-system-ca`/`--no-trust-system-ca`、无 skills/技能；包级 wrapper `--help`/`--version`/`setup --help`（含 `--mcp-port`/`--install-system-ca`/`--no-install-system-ca`）；Windows zip 结构/模板（`Invoke-Download`/`Invoke-McpConfig`/`Invoke-Ca`、`mcp_listen_port`、`CurrentUser\Root`、`LocalMachine\Root`、`certutil.exe`、`ca download`/`ca trust`、`download`/`mcp`/`ca` 命令映射）/无旧独立 MCP/人工项记录，不在 Linux 运行 |
| 2.2 CA 指纹错误路径 | 直接 `setup` 使用错误 CA 指纹：非零退出、诊断说明指纹不匹配、不写 `connector.json`/PAT、不在中心创建连接器、输出无秘密 |
| 2.3 独立包非交互安装 | 从包顶层 `install-connector.sh --non-interactive --cli-dir --no-trust-system-ca` 安装：默认 MCP 端口 = 连接器端口 + 1；`connector.json mcp_listen_port`、`install.env MCP_PORT`、`CA_TRUST_STATE=skipped`；安装输出含 MCP HTTP 地址、系统信任跳过与手工命令；安装目录含 `connector-ca-trust.sh`；布局/权限/全局 CLI/指针/PATH、帮助/版本、`connector.json` 字段（`mcp_listen_port` 等）、证书链/SAN/EKU、owner=alice、签发审计、PAT 鉴权 |
| 2.4 状态与启停 | `status --json` 固定 8 字段；`info --json` 固定 9 字段（含 `mcp_url=http://127.0.0.1:<mcp_port>/mcp`）；无秘密；`restart` 换 pid 保留 data/；`logs`；`stop` 后 `online=false`；`start` 恢复；`online=unknown` 与 PAT 恢复 |
| 2.4b MCP 端口占用启动失败 | 占用默认 MCP 端口后 `start` 失败：非零退出、诊断含 `local MCP HTTP`/`127.0.0.1:<mcp_port>`/`EADDRINUSE`/`no automatic fallback`、pid 清理、HTTPS 端口不残留监听、不降级；释放端口后 `start` 恢复且 MCP 可 `initialize` |
| 2.5 ingest 与检索 | 经全局 CLI 在任意 cwd 提交 L1 夹具（宿主绝对 `local_disk_path`，项目标签含唯一 MCP 探针）：`created`；中心 keyword 检索、详情 owner=alice/L1/hash/归属正确 |
| 2.6 ticket 与直连下载 | `fetch-ticket` 返回 `fst_` 票据；直连连接器 HTTPS 下载字节与夹具一致、SHA-256 与 `X-Feedstock-Content-Hash` 一致、响应头/CORS 正确 |
| 2.7 本地 MCP 端点（HTTP 回环） | `POST http://127.0.0.1:<mcp_port>/mcp`（无 CA）：`initialize` 与 `spec/mcp/server.json` 深度一致（HTTP 回环/无需部署 CA/`ca trust` 提示）；`tools/list` 与 `spec/mcp/tools.json` 深度一致（三工具、无下载工具）；`ping`/通知 202；协议版本/`400 -32602`；无/非 Bearer/错 PAT `401` + `WWW-Authenticate`；任意 `Origin`、`/mcp/`；`GET`/`DELETE`/`OPTIONS` `405` + `Allow: POST`；`406`/`415`；非法 JSON `-32700`；未知下载工具/未知参数；无 CORS/无会话头；**Host 白名单**（`127.0.0.1`/`localhost`/`LOCALHOST`/`[::1]:<port>` 允许；缺失、其他主机、其他端口、缺端口、重复 Host → `403`）；**MCP 端口仅 POST `/mcp`**（`/health`、`/v1/projects/ingest`、`/v1/files/content`、`/`、`/mcp/`、`/MCP` → `404`）；**旧 HTTPS `/mcp`** POST/GET → `404 resource.not_found`；**仅回环监听**（`ss` 只显示 `127.0.0.1:<mcp_port>`，非 loopback 地址 TCP 不可连接） |
| 2.8 MCP 三工具（真实中心） | 搜索/详情/申请成功与错误映射、溯源字段、`request_id` 关联、无下载工具；连接器日志仅安全元数据，不含 PAT/凭据/q/tags/purpose/请求体/原文 |
| 2.9 CLI `download`（独立包） | `--json` 精确六字段、宿主绝对目标、父目录自动创建、字节/SHA-256/0600/无临时文件；已存在无 `--force` 失败；`--force`；人读摘要；目标为目录；错误 `file_id`；连接器停止退出 1 + `start` 提示；下载后 MCP/检索可用 |
| 2.10 PAT 缺失与轮换 | 移走 PAT：`/mcp` `503`，`mcp config`/`download` 退出 2 并提示 setup；本地轮换 PAT 后旧 PAT `401`、新 PAT 可 `initialize`；恢复后正常且 `online` 恢复 |
| 2.11 同目录升级 | 未传 `--mcp-port` 重跑安装器：`data/`/身份/`INSTALLED_AT` 保留，旧 skills 清理，全局 CLI/指针保持，服务重启，**默认 MCP 端口与 `connector.json mcp_listen_port` 保留**，MCP 恢复；`--trust-system-ca` 在 fake root/fake sudo/EUID 下失败：输出“系统信任: 未安装”与手工命令、不误报已安装、fake root 无锚文件、`CA_TRUST_STATE=not_installed`，升级仍成功 |
| 2.12 第二实例（bob，显式 MCP 端口）/L2 申请/实例选择 | B 显式 `--mcp-port`（不同于 HTTP `listen_port` 与默认 +1）；默认自动检查系统信任，fake root 已信任 → 输出已信任/无需安装、`CA_TRUST_STATE=trusted`，不写宿主信任；B `MCP_PORT`/`mcp_listen_port`/MCP 地址正确；B 用 bob PAT 在自定义端口 HTTP `initialize`，B 旧 HTTPS `/mcp` `404`，A 同时可用；bob L2 项目经 A 的 MCP 搜索/详情/申请 `fetch_raw` pending + 审计/待办；`--home` > 环境变量 > 当前指针、`use` 校验/更新 |
| 2.13 `mcp config` | `--client`/`--json` 的 URL 均为 `http://127.0.0.1:<mcp_port>/mcp`（A 默认端口、B 自定义端口）；`--client` 仅 `mcpServers` + `url`/`headers`，无 CA/`type`，且用其 url/headers 直接驱动 `/mcp` 的 `initialize`/`tools/list`/`search`/`get_project`；`--json` 9 字段/顺序、`ca_file`/`ca_fingerprint` 保留、`data_dir`/下载命令/`mcpServers`/instructions（HTTP 回环/无需 CA/`ca trust`/容器 `/data`）；`--home`/环境变量/指针选择与不改指针；人读含 MCP 地址/端口/Host 白名单/明文 HTTP 回环无需 CA/CA 字段/`ca trust`/敏感提示、无 HTTPS MCP URL；停止时离线可用；未安装/未 setup 退出 2 且 stdout 空；**缺 `mcp_listen_port` 的旧配置按 `listen_port + 1` 推导**；非法/等于 `listen_port`/越界/`listen_port=65535` 退出 2 且 stdout 空 |
| 2.13b CLI `ca` | 连接器停止时 `ca download`：默认当前目录 `feedstock-deployment-ca.crt`、`--out` 嵌套自动建目录、已存在退出 1 + `--force`、`--force --json`、四字段/指纹/来源 `instance`/字节数、拒绝覆盖实例 `secrets/ca.crt`、只落文件（不改实例 CA/`install.env`/系统信任锚）；本地 CA 缺失时经中心 `/api/v1/ca` 获取（`source=center`，实例 CA 校验 TLS，不重建实例 CA）；`ca trust`：非 TTY 未 `--yes` 退出 2 + `--yes` 提示；fake root/fake sudo/EUID 下 `--yes` 失败退出 1 + `manual_command` + `CA_TRUST_STATE=not_installed`；fake root 已信任 `--json`/人读均 `already_trusted` 且不询问不修改；`--home` 未配置实例退出 2；帮助/`ca status` 未知子命令；恢复 A 后 MCP 可用 |
| 2.14 卸载 | 非交互未 `--yes` 退出 2；指针指向 B 时卸载 A：保留 data/、全局 CLI、指针，释放 A 的 HTTPS 与默认 MCP 端口；卸载 B `--purge-data --yes`：删除数据/安装目录/CLI/指针，释放 B 的 HTTPS 与自定义 MCP 端口，不删除 A 保留的数据 |
| 3.1 中心同目录重跑（禁用签发） | fake root（含部署 CA）已信任：重跑输出 `系统信任: 已信任`，`CA_TRUST_STATE=trusted`、`CA_TRUST_STORE=系统信任库`（不写宿主信任）；持久化数据/初始密码/管理员/alice/连接器/项目/CA 保留 |
| 3.2 禁用签发行为 | `/api/v1/ca` 仍 200；CA-only 覆盖生成；容器内无 CA 私钥；签发接口 `503 connector.certificate_unavailable`；`install-info.txt`/`center.sh info` 反映未启用 |
| 4.1 组织 CA 切换（`org-ca`） | 独立生成组织 CA；`--tls-mode org-ca --ca-cert --ca-key --issuance off` + `CENTER_INSTALL_TRUST_CA=0`：输出信任跳过（真正跳过检查）、`CA_TRUST_STATE=skipped`、`CA_TRUST_STORE` 为目标锚文件；CA 指纹/内容切换；中心证书由组织 CA 签发；`/ca` 返回组织 CA；数据保留；CA 私钥不挂载；签发 503 |
| 5.1 敏感扫描 | 先运行扫描器自检；再扫描安装器/setup/CLI/ingest/download/MCP/ca/升级/卸载输出、MCP 工具结果、安装日志、连接器日志、`install-info.txt`、`install.env`、`center.sh` 输出与 `connector.json`（例外：允许其自身 `fsc_` 连接器凭据）；已知秘密与兜底模式均须 0 命中；`mcp config` 输出按设计含 PAT，仅对其排除 PAT/`fspat_` 类别，且落盘捕获副本已脱敏（所有捕获/日志文件不得出现 PAT 明文或私钥标记） |

敏感扫描**不**扫描按设计必须包含秘密的文件：`center.env`、`app/tmp/certs/*.key`、连接器 `data/secrets/*`、`connector.json` 中的 `credential` 字段（已单独断言其不含 PAT/密码/私钥/原文标记）。`connector.json` 以外的输出/日志/信息文件不得出现任何连接器凭据。`mcp config` 的 JSON/人读输出按设计含连接器 PAT：内存输出用于契约断言，写入 `captures/` 的副本已替换为 `<redacted>`，且扫描时仅排除 PAT 类别，其余秘密仍须 0 命中。

## 验证矩阵：`e2e-offline-packages.sh`（容器离线包）

| 用例 | 验证内容 |
| --- | --- |
| 离线包 | 当前 `HEAD` 的中心/连接器离线包就绪；中心包含 `images/{center,embedding,db}.tar` 与 `manifest.env`、无 `src/`/`web/`/`go.mod`/`README.md`/Dockerfile（数据库镜像以稳定标签 `feedstock-postgres:pg16` 打包）；连接器包文件清单精确为顶层 5 脚本 + Compose + 3 份文档 + `RELEASE-INFO` + `images/{manifest.env,connector.tar}`，无 `skills/`/`scripts/`/`src/`/`README.md`/`config.example.json`/旧独立 MCP 资产；`connector-control.sh` 含 `.ingest-tmp`/`.download-tmp`/`cmd_mcp`/`cmd_download`/`cmd_ca`/`connector-ca-trust.sh`；`package-info.txt` 的 `contents=installer-control-cli-and-image`；相关源码/文档（含 `docs/mcp.md`、`docs/connector-container.md`、`scripts/connector-ca-trust.sh`）无未提交修改 |
| 中心安装 | 离线镜像安装（`--no-trust-system-ca`）：输出信任跳过、`CA_TRUST_STATE=skipped`、`IMAGE_SOURCE=package`、`CA_TRUST_STORE` 为目标锚文件；`center.env` 的 `DB_IMAGE` 与包清单一致；`db` 容器不发布宿主机端口；`/data` 挂载、验收参数 `CONNECTOR_OFFLINE_AFTER=8s`、初始管理员改密、创建 alice；中心镜像/容器无 Node/npm 与 `/app/web/dist`、`/app/src`，镜像默认用户 `10001:10001` 且 entrypoint 直连二进制；首页/嵌入 JS/SPA fallback 正常（Web 已嵌入） |
| 容器连接器安装 | 隔离 HOME/XDG/CLI、`--project-name` 独立 Compose 项目、`--mcp-port` 自定义 MCP 端口、`--no-trust-system-ca`；`install.env` 含 `INSTALL_KIND=container`、`CONNECTOR_DATA_DIR`、`CONNECTOR_PORT`、`MCP_PORT=自定义端口`、`CA_TRUST_STATE=skipped`、`INSTALLED_AT`、`GLOBAL_CLI_PATH`；`connector.sh` 模板副本 0755；`connector-ca-trust.sh` 包内副本；`connector.json mcp_listen_port`；无 `skills/`；全局 CLI/指针/PATH；容器仅挂载 `/data` |
| 全局 CLI 与在线三态 | 任意 cwd 通过 PATH 调用：帮助/版本（含 `ca download`/`ca trust`）/未知命令退出 2；`status --json` 8 字段、`info --json` 9 字段（`mcp_url` 为自定义端口）；`restart` 重建容器保留 data/；`logs`；`stop` 后 `online=false` 且 data/ 保留；停止时 `mcp config --json` 仍输出且不启动容器；`start` 恢复；`online=unknown` 与恢复 |
| 本地 MCP 端点与 PAT 生命周期 | HTTP 回环 `http://127.0.0.1:<mcp_port>/mcp`：`initialize`/`tools/list` 与 `spec/mcp` 深度一致；认证/Origin/方法/媒体类型/协议版本、`/mcp/`、未知工具/参数；Host 白名单（允许/缺失/其他/端口/重复）；MCP 端口 `/health`、`/v1/*`、`/`、`/mcp/`、`/MCP` → 404；旧 HTTPS `/mcp` → 404；`ss` 仅 `127.0.0.1:<mcp_port>` 且 LAN TCP 不可连接；容器 `NetworkMode=host`、无额外端口映射、仍仅挂载 `/data`；宿主可直达 MCP HTTP；PAT 缺失 503 与轮换即时生效 |
| 容器 ingest 临时目录 | `ingest --help` 不再描述宿主只读挂载/`--direct`；`/data`、宿主绝对、相对、重名文件五文件接入 `created`；原始请求不变；`.ingest-tmp` 清理、无 `storage/locks`；检索/详情命中；fetch-ticket 直连下载校验字节/SHA-256/响应头；常驻连接器仅挂载 `/data` |
| MCP 三工具（真实中心） | 搜索（q 探针 + `uniq_tag` + tags）/详情/申请错误映射、溯源字段；`request_access` 错误映射；容器日志仅安全元数据 |
| 容器 `mcp config` | URL 为 `http://127.0.0.1:<mcp_port>/mcp`；`--client` 仅 `mcpServers`/`url`/`headers` 并直接驱动 `/mcp`；`--client` 与 `--json` 互斥；`--json` 9 字段、`mcpServers`、CA 字段保留（`ca_file` 映射宿主 `data/secrets/ca.crt`、指纹独立重算）、`data_dir`、下载命令、instructions 含 `/data` 与 `ca trust`；`--home` 等价；人读含 MCP 地址/端口/Host 白名单/明文 HTTP 回环无需 CA/CA/`/data`/`ca trust`/PAT 敏感提示；停止时离线；未安装/未 setup 退出 2、stdout 空；PAT 缺失退出 2 |
| 容器 `download` | 六字段、宿主绝对目标、父目录自动创建、字节/SHA-256/0600、无临时文件；`.download-tmp` 清理、无 `storage/locks`、data 不变、仅挂载 `/data`、目标在宿主；已存在/`--force`/目录/错误文件/未运行各分支；下载后 MCP/检索可用 |
| 容器宿主侧 `ca` | 连接器停止时执行：`ca download` 默认/`--out` 嵌套/已存在/`--force --json`/四字段/只落文件；本地 CA 缺失时经中心获取（`source=center`，实例 CA 校验 TLS，不重建实例 CA）；`ca trust` 非 TTY 退出 2、fake root/fake sudo 下 `--yes` 失败退出 1 + 手工命令 + `CA_TRUST_STATE=not_installed`、fake root 已信任 `--json`/人读 `already_trusted`；`--home` 未配置实例退出 2；帮助/`ca status`；全程不启动容器/不调用 Docker |
| 容器升级 | 预置旧 `skills/` 与 `data/skills/`；未传 `--mcp-port`、`CONNECTOR_INSTALL_TRUST_CA=0` 重跑安装器：data/存储/`INSTALLED_AT` 保留、**自定义 MCP 端口保留**、`CA_TRUST_STATE=skipped`、输出 MCP 地址、旧 skills 清理、CLI/指针保持、容器运行且仅挂载 `/data`、检索/详情/MCP 恢复 |
| 容器卸载/重装 | 非交互未 `--yes` 退出 2；指针指向其他实例时默认卸载保留 data/、CLI、指针并移除容器；从保留 data/ 重装（fake root 已信任 → `CA_TRUST_STATE=trusted`，保留自定义 MCP 端口）后 running/online、数据与检索保留、MCP 立即恢复；`--purge-data --yes` 删除数据/安装目录/CLI/指针，释放 HTTPS 与 MCP 端口 |
| 敏感扫描 | 安装/升级/重装/CLI/ingest/download/MCP/ca/卸载输出、中心安装输出、安装信息、容器日志、`connector.json`（例外允许自身 `fsc_` 凭据）对已知秘密与兜底模式 0 命中；`mcp config` 仅排除 PAT/`fspat_` 类别；`connector.json` 自身包含凭据且不含 PAT/私钥/原文标记 |

## 隔离、清理与残留校验

- 全部临时状态位于工作目录（默认 `tmp/deploy-e2e/run-<UTC>-<pid>` 或 `tmp/offline-e2e/run-<随机>`，已 gitignore）；安装目录、离线包、连接器包解压、夹具、秘密文件与捕获日志均在其中。
- 连接器验证使用工作目录内的隔离 `HOME`/`XDG_CONFIG_HOME`/`XDG_DATA_HOME`/`--cli-dir` 与临时 cwd；安装/升级/卸载不会写入真实 `~/.local/bin`、`~/.config/feedstock-connector/current`、`/usr/local/bin` 或修改 shell profile。
- **宿主系统信任**：非交互安装显式传 `--no-trust-system-ca` 或用 `CENTER_INSTALL_TRUST_CA=0`/`CONNECTOR_INSTALL_TRUST_CA=0` 跳过（真正跳过检查/安装）；已信任/失败/跳过分支使用 `CONNECTOR_CA_TRUST_ROOT`（工作目录内 fake root）、`CONNECTOR_CA_TRUST_EUID=1000` 与 fake `sudo`（必定失败）验证，不读写真实 `/etc`、`/usr` 或系统证书存储；中心安装器的成功/失败/无权限/交互/跳过分支另由 `tests/connector/test-center-ca-trust.sh` 在隔离 fake root/PATH 单元测试覆盖；真实 root/免密 sudo 写入成功路径留人工。
- `mcp config` 输出含 PAT：`e2e-installers` 仅在内存中保留原始输出用于字段/断言，落盘 `captures/` 副本已脱敏，且所有捕获/日志文件都会再次校验不含 PAT 明文/`fspat_`/私钥标记；`e2e-offline-packages` 的捕获仅在内存中，最终扫描对 `mcp_config` 目标仅排除 PAT 类别，日志不写入磁盘。
- `e2e-installers.sh` 清理：Python 兜底停止连接器进程 → `center.sh down --volumes` → 删除本项目容器/网络/卷/镜像 → 校验无残留、中心/连接器/默认 MCP 端口空闲 → 删除工作目录。`e2e-offline-packages.sh` 清理：`connector.sh uninstall --purge-data --yes`（失败时兜底清理连接器 Compose 项目容器/网络）→ `center.sh down --volumes` → 删除项目镜像 → 删除工作目录。
- 开发栈/人工验收栈：脚本在开始前记录 `feedstock-*`、`feedstock-demo-*` 容器状态，结束时要求验证前运行的容器仍运行且健康状态不降级；若本来未运行则跳过。
- `--keep-work` 保留工作目录与临时栈（便于排查），此时不执行清理与残留校验；按输出提示手动清理（`e2e-offline-packages.sh --keep-work` 会保留连接器容器/数据，需先运行安装目录内 `connector.sh uninstall --purge-data --yes`）。
- 中途失败或中断也通过退出钩子/`finally` 执行清理（`--keep-work` 除外）。

## 已知边界与人工验收项

- 仅覆盖 Linux 自动化；以下项目**不宣称通过**，需按 [docs/windows-connector-acceptance.md](../../docs/windows-connector-acceptance.md) 等文档人工验收：
  - Windows 原生安装/升级/托盘启停/快捷方式与卸载注册项、PowerShell 5.1 中文显示、`-Start/-AutoStart/-NoAutoStart`、`-McpPort`/`MCP_PORT`；
  - Windows 全局 CLI 目标选择（`WindowsApps`/用户 PATH）、HKCU `Path` 更新、`-CliDir`/`-ForceCli` 冲突交互、指针 `icacls` ACL 与重解析点校验、卸载归属清理与自删除；
  - Windows 本地 HTTP `/mcp`、`mcp config`、`download`、`ca download`/`ca trust` 原生运行；
  - Windows 证书存储/系统信任（`-TrustSystemCa`/`-NoTrustSystemCa`、CurrentUser/LocalMachine 根、`certutil`）；Linux 真实 root/免密 sudo 写入系统信任的成功路径（自动化以 fake root 覆盖已信任/失败/跳过与 fake sudo 失败）；
  - 真实业务语料检索验收（L5）；人工验收环境 `tmp/acceptance/feedstock-demo` 不随本验证自动更新。
- **MCP 仅回环监听**：独立包与容器 host 网络均由 `ss` 监听地址断言仅 `127.0.0.1:<mcp_port>`、非 loopback 地址 TCP 不可连接，并由连接器单测覆盖非 loopback 对端拒绝分类；`[::1]:<mcp_port>` 仅在 Host 白名单校验中作为客户端兼容允许，实际监听仍为 IPv4 回环。
- **`feedstock_request_access` pending 成功流程**：在 `e2e-installers` 用两个数据源账户（alice/bob）+ 两个连接器覆盖（L2 `fetch_raw` 申请 pending、审计/待办）；`e2e-offline-packages` 覆盖错误映射与工具成功（搜索/详情），不重复构建第二用户/连接器。审批/拒绝/撤销仍由中心 Go/后端 E2E 覆盖。
- **MCP 协议边界**：`2026-07-28` 无握手修订、SSE/会话、CORS、1 MiB 体上限与流式超限、PAT 文件不可读/非普通文件/含控制字符等边界由 `src/connector/test/mcp-*.test.ts` 单测覆盖；实栈覆盖 Host 白名单、本地限制、鉴权、方法、媒体类型、协议版本、三工具与日志脱敏。
- **CA 信任**：自动化用 fake root 验证已信任/未信任/`sudo -n` 失败/手工命令/真正跳过/状态字段，以及 `ca trust` 非 TTY/失败/已信任/未配置分支；中心安装器信任分支由 `test-center-ca-trust.sh` 单元测试覆盖；交互式 TTY 信任确认与 EOF 取消由 `tests/connector/test-*.sh` 伪 TTY 覆盖；真实主机 root 或免密 sudo 写入成功路径需人工补测。
- 不覆盖交互式 TTY 安装/setup（`tests/connector/test-*.sh` 用伪 TTY 覆盖部分交互分支）、浏览器信任、systemd/HA/断点续传、CRL/OCSP、备份恢复；非交互 setup 使用 `--ca-fingerprint` 从中心下载 CA 的主路径。
- 不覆盖组织 CA 无 CA 私钥时的预签中心证书路径（由中心安装器验证覆盖）；本脚本的组织 CA 场景为“组织 CA 证书 + 私钥 + 关闭签发”。
- 验收栈将中心 `CONNECTOR_OFFLINE_AFTER` 覆盖为 `8s`、连接器心跳设为 `2000ms`，用于在合理时间内验证 `online=false` 与 `online=true`；产品默认离线阈值仍为 60s。`online` 三态在未连接中心/fake center 场景另由 `tests/connector/test-control-entry.sh` 与连接器单测覆盖。
- 容器 `ingest` 的 `.ingest-tmp` 复制/改写/清理与 `download` 的 `.download-tmp` 任务目录在实栈通过目录状态、请求不变性、挂载列表与目标字节/哈希验证；一次性容器不挂载宿主源文件/目标目录的精确 `docker run` 参数由 `tests/connector/test-control-entry.sh`/`test-container-install.sh` 的 stub Docker 断言。
- 不修改产品实现；验证发现缺陷时在 issue 记录复现与证据，由实现修复并补充回归测试，不用脚本绕过或放宽断言。
- 首次运行耗时取决于 Docker 镜像构建缓存与连接器包构建（Node 运行时缓存/网络）；重复运行复用本地镜像与连接器包。

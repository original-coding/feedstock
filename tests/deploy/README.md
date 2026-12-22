# 部署验证与回归（Linux 自动化）

本目录承载中心 Linux 安装器、连接器 Linux 独立包与连接器 Linux 容器离线包的真实部署验证：

- [`scripts/e2e-installers.sh`](../../scripts/e2e-installers.sh)：先运行仓库根连接器测试，再在临时目录、独立 Compose 项目/网络/端口与安装目录中安装中心，并用独立包顶层 `install-connector.sh` 安装/升级/卸载连接器，经全局 CLI `feedstock-connector` 验证实例控制、接入、检索、取数与实例选择。
- [`scripts/e2e-offline-packages.sh`](../../scripts/e2e-offline-packages.sh)：用当前 `HEAD` 的容器离线包（中心与连接器）验证容器化连接器的安装、升级、卸载、全局 CLI、`ingest` 宿主路径挂载与检索闭环。

验证不触碰开发栈（`feedstock`）与人工验收环境（`tmp/acceptance/feedstock-demo`），结束后默认清理全部临时资源。

相关文档：[中心安装器与发布包](../../docs/center-install.md) · [连接器终端配置](../../docs/connector-setup.md) · [部署与验收手册](../../docs/deployment.md) · [部署 CA 与连接器证书签发 ADR](../../docs/adr/0011-deployment-ca-and-connector-enrollment.md) · [连接器包说明](../../src/connector/README.md) · [连接器测试](../../tests/connector/README.md)

## 运行

```bash
bash scripts/setup-env.sh             # 准备项目内工具链
bash scripts/e2e-installers.sh       # 连接器分项测试 + 中心/独立连接器包端到端验证（默认清理）
bash scripts/e2e-installers.sh --help
bash scripts/e2e-offline-packages.sh # 容器离线安装/更新包验证（默认清理）
bash scripts/e2e-offline-packages.sh --help
```

- 退出码：`0` 全部通过且清理完成；`1` 验证失败（含连接器测试失败）或清理/残留/保持校验失败；`2` 前置、参数或发布包构建失败。
- 失败时只输出脱敏诊断（类别/数量或已替换秘密的日志末尾）；加 `--keep-work` 可保留工作目录与临时中心栈用于排查（不自动清理）。
- 默认参数：Compose 项目/网络 `feedstock-eval-17`、中心 `https://127.0.0.2:9143`、连接器 `127.0.0.1:9644`。端口 `8443/8543/9043/9044/9045/9243/9443/9543/9643` 为保留/其他栈常用端口，脚本会拒绝使用；启动前检查目标端口与项目资源是否空闲，有残留时需显式 `--reset-stale` 清理（仅清理本项目资源）或换参数。
- 选项：`--no-build`（复用已有 `tmp/center-package/*.tar.gz` 与 `tmp/connector-package/*`，要求连接器包与当前 `HEAD` 的安装相关源码/文档一致）、`--rebuild-connector`、`--keep-work`、`--reset-stale`、`--project`、`--center-port`、`--connector-port`、`--work-dir`。
- 离线包验证自动检查 `tmp/center-package-offline/feedstock-center-<HEAD>-linux-<arch>.tar.gz` 与 `tmp/connector-container-package/feedstock-connector-<HEAD>-linux-<arch>.tar.gz`：当前 `HEAD` 的包/镜像已存在则复用并跳过对应构建，`--rebuild` 强制重建；容器包要求相关源码/文档已提交，否则验证会提示先提交并重建。
- 独立连接器包内容由 `src/connector`、`scripts/install-connector-standalone.sh`、`scripts/install-connector.sh`、`scripts/connector-control.sh`、`scripts/connector-cli*.sh`、`scripts/package-connector.sh`、`docs/connector*.md` 等决定；任一与包内 `BUILD-INFO.json` 的 commit 不一致时会重新构建（`--no-build` 则直接失败并提示）。`e2e-installers.sh --no-build` 只复用源码/独立连接器包，中心首次安装仍从源码包构建镜像；需要跳过镜像构建时使用离线包流程。
- 首次运行需要构建中心/embedding 镜像（依赖 Docker 构建缓存/网络）；连接器包缺失时的构建依赖 Node 运行时缓存或网络，失败会非零退出，不会省略 Windows 包。

## 前置条件

| 依赖 | 说明 |
| --- | --- |
| Linux + Docker 29+（`docker compose` 插件） | 当前用户可访问 Docker daemon；中心/embedding 构建来源与 `docs/deployment.md` 一致 |
| `openssl`、`curl`、`tar`、`sha256sum`、`python3`、`git`、`awk`、`grep`、`find`、`sort` | `git` 用于从 `HEAD` 生成中心发布包与校验连接器包 commit；Python 仅用标准库 |
| 连接器测试依赖 | `bash`/coreutils；`test-container-install.sh` 使用 stub Docker；`test-standalone-install.sh` 需要 `node`（可复用已构建产物）；伪 TTY 交互用 util-linux `script`（缺失自动跳过） |
| 空闲端口 | `e2e-installers.sh` 默认 `9143`（中心）与 `9644`（连接器）；离线验证默认 `9153`/`9654`；与开发栈/人工验收栈及其他临时栈隔离 |
| 磁盘/内存 | 与 `docs/deployment.md` 一致；一次只运行一套临时中心栈 |
| 开发栈/人工验收栈 | 可选；若运行中，脚本验证前后均保持运行且健康状态不降级（不修改其数据/配置） |

## 连接器分项测试（`e2e-installers.sh` 首先执行）

`scripts/e2e-installers.sh` 在构建/安装前依次运行下列仓库根脚本，失败即退出 `1`（不启动临时栈）：

| 脚本 | 覆盖内容 |
| --- | --- |
| `tests/connector/test-control-entry.sh` | `status/info --json` 固定字段与无秘密、`online` 三态、`start/stop/restart/logs`、容器 `ingest` 宿主路径挂载与拒绝路径、卸载语义与其他实例保护、Windows 静态契约 |
| `tests/connector/test-global-cli.sh` | `--help/-h/help/help <cmd>/<cmd> --help`、`--version`、未知命令/参数退出码 2、`--home` > 环境变量 > 当前指针 > 默认目录、指针 0600/0700 与符号链接/相对路径/非法 marker 拒绝、非本项目 CLI 冲突交互/非交互/`--force-cli`、`use`、PATH 提示、Windows 静态契约 |
| `tests/connector/test-container-install.sh` | 容器安装器帮助/参数/退出码、布局与 `install.env`、全局 CLI/指针/PATH、升级保数据与旧 `skills/` 清理、同目录形态切换拒绝、CLI 冲突/`--force-cli`/`--cli-dir`、ingest 宿主路径、卸载保留数据/`--purge-data`/其他实例保护（stub Docker，隔离 HOME/XDG） |
| `tests/connector/test-standalone-install.sh` | 独立包安装器帮助/受管 setup 参数/目录/形态/符号链接校验、首次安装与后台启停、升级保数据与旧 `skills/` 清理、`--reconfigure`/端口变更、全局 CLI 冲突与默认位置、卸载语义、启动/setup 失败恢复、打包产物顶层模板/无 skills |
| `tests/connector/test-windows-files.sh` | Windows 条目编码（ASCII/UTF-8 BOM/CRLF）、控制入口与全局 CLI 模板、安装器/卸载器参数、`INSTALL_KIND`/指针 ACL/PATH/冲突/确认/归属清理、打包配置与无秘密（仅 Linux 静态检查） |
| `tests/connector/test-skill-package.sh` | 仅产出 `feedstock-data-governance.zip`、无检索技能/安装路径/凭据、9 文件清单与 CLI-only 内容、旧产物清理、`--format tar.gz` |

## 验证矩阵：`e2e-installers.sh`（中心 + Linux 独立连接器包）

| 用例 | 验证内容 |
| --- | --- |
| 0.1 预检 | 中心/Linux/Windows 连接器包存在；Linux 包顶层 4 模板、`app` 运行所需文件、无 `skills/`/`scripts/`/`src/`/`tests/`；Windows zip 完整性、新模板/41 条目、编码与无 `skills/`、BUILD-INFO commit 与 Linux 一致；连接器包与当前 `HEAD` 安装相关源码/文档一致；端口空闲、无本项目残留 |
| 1.1 端口占用错误路径 | 安装端口被占用时安装器非零退出、诊断说明端口占用、不创建项目资源、无敏感模式命中 |
| 1.2 发布包安装 | 从 `scripts/package-center.sh` 产物非交互安装：独立目录、默认构建镜像、自签部署 CA、启用签发、健康检查 |
| 1.3 布局/隔离/权限 | `center.env` 0600、`install.env` 0644、`install-info.txt` 0644、`center.sh` 0755；证书目录 0750、证书 0644、私钥 0640 且属组 `HOST_GID`；独立项目/网络/数据目录/镜像，不使用保留栈名/端口 |
| 1.4 健康与证书 | 健康检查经访问主机（`127.0.0.2`）且校验 CA；中心证书 SAN 含 `localhost`、`127.0.0.1`、访问主机；`openssl verify` 通过；CA 为部署独占 CA（非测试 CA）且指纹本地独立重算并与 `install.env`/`install-info.txt` 一致 |
| 1.5 `/api/v1/ca` 与安装信息 | 无认证 200、`application/pem-certificate-chain`、`Cache-Control: no-store`、`X-Feedstock-CA-SHA256` 与响应体首张证书指纹一致、无 `PRIVATE KEY`；`center.sh ca/info/status` 与安装日志/容器日志采集 |
| 1.6 初始密码 | `/data/admin-initial-password` 权限 600；`center.sh read-password` 与容器内文件一致；安装输出/日志/`install-info.txt`/`install.env`/`center.sh` 输出无明文 |
| 1.7 启用签发挂载与验收参数 | `docker inspect` 确认 `/certs/deploy-ca.key`、`/certs/deploy-ca.crt`、`/certs/center.key` 等只读挂载；容器内可读且不可写；`CONNECTOR_CA_*` 注入正确；`CONNECTOR_OFFLINE_AFTER=8s` 验收参数生效；`serve --config-check` 通过 |
| 1.8 管理员与数据源账户 | 初始密码登录要求改密；改密后旧密码失效、新密码登录成功；创建普通用户 `alice`（`is_admin=false`）作为连接器所属数据源账户 |
| 2.1 连接器包入口/模板/Windows 结构 | 解压 Linux 包运行 `install-connector.sh --help`（含 `--install-dir/--cli-dir/--force-cli/--non-interactive/feedstock-connector/uninstall`，无 skills/技能）、包级 wrapper `--help`/`--version`/`setup --help`；Windows zip 仅结构/模板/无 skills/人工项记录，不在 Linux 运行 |
| 2.2 CA 指纹错误路径 | 直接 `setup` 使用错误 CA 指纹：非零退出、诊断说明指纹不匹配、不写 `connector.json`/PAT、不在中心创建连接器、输出无秘密 |
| 2.3 独立包非交互安装 | 从包顶层 `install-connector.sh --non-interactive --cli-dir` 安装到隔离目录：setup 下载 CA 核对指纹、alice 登录/强制改密、创建 PAT 与连接器、自动签发证书；布局 `app/data/connector.sh/install.env`、权限 0755/0644/0600/0700；无 `skills/`；`install.env` 含 `INSTALL_KIND=standalone`、`DATA_DIR`/`CONNECTOR_DATA_DIR`、`CONNECTOR_PORT`、`SOURCE_VERSION/COMMIT`、`INSTALLED_AT`、`GLOBAL_CLI_PATH`；全局 CLI 带 marker/版本/可执行、当前指针 0700/0600 且内容正确；PATH 在任意 cwd 解析到隔离 CLI；帮助/版本/未知命令退出码 2；`connector.json` 字段/秘密边界/证书链/SAN/EKU、owner=alice、签发审计、alice 改密与 PAT 鉴权 |
| 2.4 状态与启停 | 全局 CLI `status --json`/`info --json` 固定 8 字段、stdout 仅 JSON、stderr 为空、无秘密；`status` 人类输出中文；`restart` 换 pid 且保留 data/；`logs` 输出连接器日志；`stop` 后进程停止、data/ 保留、等待中心 offline 后 `online=false`；`start` 恢复 running/`online=true`；临时移走 PAT 时 `online="unknown"` 且恢复文件；全程 `data/connector.json`/secrets 权限与内容不变 |
| 2.5 ingest 与检索 | 经全局 CLI 在任意 cwd 提交 L1 夹具（宿主绝对 `local_disk_path`）：`created`；中心 keyword 检索命中；详情 owner=alice、L1、文件 hash/密级/归属正确 |
| 2.6 ticket 与下载 | `fetch-ticket` 返回 `fst_` 票据；直连连接器下载字节与夹具一致、SHA-256 与 `X-Feedstock-Content-Hash` 一致、响应头/CORS 正确 |
| 2.7 同目录升级 | 预置旧 `skills/` 与 `data/skills/`；未显式 `--cli-dir` 重跑安装器：`data/connector.json`/PAT/CA/TLS/存储字节保留、`INSTALLED_AT` 保留、连接器身份与凭据保留、旧 skills 清理、全局 CLI 位置与指针保持、服务重启并恢复 online、检索仍命中 |
| 2.8 第二实例与实例选择 | 用同一中心/PAT 安装第二实例：当前指针指向 B、独立 connector_id、复用同一全局 CLI；`--home` > `FEEDSTOCK_CONNECTOR_HOME` > 当前指针的选择顺序；`--home`/环境变量不改指针；`use` 校验/更新指针（0600/0700），非法目录退出 2 且不改指针 |
| 2.9 卸载 | 非交互未 `--yes` 退出 2 且不修改文件/指针；指针指向 B 时卸载 A `--yes`：移除 app/控制入口/`install.env`/日志、默认保留 data/、保留全局 CLI 与指针；卸载 B `--purge-data --yes`：删除数据与安装目录、移除全局 CLI 与当前指针、不删除 A 保留的数据 |
| 3.1 中心同目录重跑（禁用签发 + `--no-build`） | 持久化数据目录标记（文件权限/内容）不变；初始密码文件内容不变；admin/alice 新密码、PAT、连接器、项目与文件保留；CA 不变；不要求 center 容器 ID 不变（单文件 bind mount 会重建 center 加载证书） |
| 3.2 禁用签发行为 | `/api/v1/ca` 仍 200；`compose.ca-only.generated.yaml` 生成；宿主机 `ca.key` 0600；容器内无 `/certs/deploy-ca.key` 与 `/certs/ca.key`；`CONNECTOR_CA_KEY_FILE` 为空；签发接口返回 `503 connector.certificate_unavailable`；`install-info.txt`/`center.sh info` 反映未启用 |
| 4.1 组织 CA 切换（`org-ca`） | 独立生成组织 CA；用 `--tls-mode org-ca --ca-cert --ca-key --issuance off --no-build` 切换；CA 指纹/内容切换为组织 CA；中心证书由组织 CA 签发且 SAN 正确；`/api/v1/ca` 返回组织 CA；数据目录/初始密码/管理员/alice/项目/连接器保留；CA 私钥不挂载；签发仍 503 |
| 5.1 敏感扫描 | 先运行扫描器自检（合成探针）；再扫描安装器/setup/CLI/ingest/升级/卸载输出、安装日志、连接器日志、`install-info.txt`、`install.env`、`center.sh` 输出与 `connector.json`（例外：允许其自身的 `fsc_` 连接器凭据）；已知秘密（JWT、DB 口令、管理员/用户初始与当前密码、PAT、连接器凭据、ticket、原文标记）与兜底模式（`fspat_`/`fsc_`/`fst_`、JWT 三段、私钥 PEM 标记）均须 0 命中；命中时非零退出且只输出类别/数量 |

敏感扫描**不**扫描按设计必须包含秘密的文件：`center.env`（JWT/DB 口令）、`app/tmp/certs/*.key`（部署 CA/中心私钥）、连接器 `data/secrets/*`（PAT、CA、TLS 私钥）、`connector.json` 中的 `credential` 字段（连接器凭据写入配置是设计行为；已单独断言其不含 PAT/密码/私钥/原文标记）。`connector.json` 以外的输出/日志/信息文件不得出现任何连接器凭据。

## 验证矩阵：`e2e-offline-packages.sh`（容器离线包）

| 用例 | 验证内容 |
| --- | --- |
| 离线包 | 当前 `HEAD` 的中心/连接器离线包就绪；连接器包文件清单精确为顶层 4 脚本 + Compose + 3 份文档 + `RELEASE-INFO` + `images/{manifest.env,connector.tar}`，无 `skills/`/`scripts/`/`src/`/`README.md`/`config.example.json`；`package-info.txt` 的 `contents=installer-control-cli-and-image`；相关源码/文档无未提交修改 |
| 中心安装 | 离线镜像安装、`/data` 挂载、验收参数 `CONNECTOR_OFFLINE_AFTER=8s`、初始管理员改密、创建 alice |
| 容器连接器安装 | 隔离 HOME/XDG/CLI（`--cli-dir`）、`--project-name` 独立 Compose 项目；`install.env` 含 `INSTALL_KIND=container`、`CONNECTOR_DATA_DIR`、`CONNECTOR_PORT`、`SOURCE_VERSION`、`INSTALLED_AT`、`GLOBAL_CLI_PATH`；`connector.sh` 为包内模板副本 0755；`connector.env` 0600、`install.env`/`install-info.txt` 0644；无 `skills/`；全局 CLI marker/版本/可执行、当前指针 0600/0700 且内容正确；容器仅挂载 `/data` |
| 全局 CLI 与在线三态 | 任意 cwd 通过 PATH 调用：帮助/版本/未知命令退出 2；`status --json`/`info --json` 固定 8 字段、stdout 仅 JSON、无秘密；直接 `connector.sh status --json/status` 一致；`restart` 重建容器且保留 data/；`logs` 非空；`stop` 后 `process_state=stopped` 且中心 offline 后 `online=false`、data/ 保留；`start` 恢复 running/`online=true`；临时移走 PAT 时 `online="unknown"` 并恢复 |
| 容器 ingest 宿主路径 | 经全局 CLI 提交同时含 `/data/fixture/hello.txt` 与宿主绝对 `local_disk_path`（位于 `<install>/data` 外）的请求：`created`；检索/详情两文件 hash 正确；两者均 fetch-ticket 并直连下载校验字节、SHA-256 与响应头。存在额外宿主挂载时一次性 ingest 容器直接执行接入管道（`--direct`），与 serve 共用存储级跨进程项目锁；`/data` 路径与无宿主路径仍走 serve 本地 API（`tests/connector/test-container-install.sh` 覆盖参数构造） |
| 容器升级 | 预置旧 `skills/` 与 `data/skills/`；未显式 `--cli-dir` 重跑安装器：`data/connector.json`/PAT/CA/TLS/两份存储 blob 保留、`INSTALLED_AT` 保留、`SOURCE_VERSION` 更新、旧 skills 清理、CLI/指针保持、容器运行且仅挂载 `/data`、检索与详情仍可用 |
| 容器卸载 | 非交互未 `--yes` 退出 2 且不修改文件/容器/指针；模拟指针指向其他实例时默认卸载：移除安装文件、默认保留 data/、保留全局 CLI 与指针、移除容器、不删除其他实例目录；从保留 data/ 重装（复用连接器/PAT/证书）后 running/`online=true`、数据与检索保留；`--purge-data --yes`（指针指向自身）删除数据与安装目录、移除全局 CLI 与指针、无残留容器 |
| 敏感扫描 | 安装/升级/重装/CLI/ingest/卸载输出、中心安装输出、安装信息、容器日志、`connector.json`（例外允许自身 `fsc_` 凭据）对已知秘密（管理员/alice 初始与当前密码、PAT、连接器凭据、ticket、两份原文标记）与兜底模式 0 命中；`connector.json` 自身包含凭据且不含 PAT/私钥/原文标记 |

## 隔离、清理与残留校验

- 全部临时状态位于工作目录（默认 `tmp/deploy-e2e/run-<UTC>-<pid>` 或 `tmp/offline-e2e/run-<随机>`，已 gitignore）；安装目录、发布包、连接器包解压、夹具、秘密文件与捕获日志均在其中。
- 连接器验证使用工作目录内的隔离 `HOME`/`XDG_CONFIG_HOME`/`XDG_DATA_HOME`/`--cli-dir` 与临时 cwd；安装/升级/卸载不会写入真实 `~/.local/bin`、`~/.config/feedstock-connector/current`、`/usr/local/bin` 或修改 shell profile。
- `e2e-installers.sh` 清理：Python 兜底停止连接器进程 → `center.sh down --volumes` → 删除本项目容器/网络/卷/镜像 → 校验无残留、临时端口空闲 → 删除工作目录。`e2e-offline-packages.sh` 清理：`connector.sh uninstall --purge-data --yes`（失败时兜底清理连接器 Compose 项目容器/网络）→ `center.sh down --volumes` → 删除项目镜像 → 删除工作目录。
- 开发栈/人工验收栈：脚本在开始前记录 `feedstock-*`、`feedstock-demo-*` 容器状态，结束时要求验证前运行的容器仍运行且健康状态不降级；若本来未运行则跳过。
- `--keep-work` 保留工作目录与临时栈（便于排查），此时不执行清理与残留校验；按输出提示手动清理（`e2e-offline-packages.sh --keep-work` 会保留连接器容器/数据，需先运行安装目录内 `connector.sh uninstall --purge-data --yes`）。
- 中途失败或中断也通过退出钩子/`finally` 执行清理（`--keep-work` 除外）。

## 已知边界与人工验收项

- 仅覆盖 Linux 自动化；以下项目**不宣称通过**，需按 [docs/windows-connector-acceptance.md](../../docs/windows-connector-acceptance.md) 等文档人工验收：
  - Windows 原生安装/升级/托盘启停/快捷方式与卸载注册项、PowerShell 5.1 中文显示、`-Start/-AutoStart/-NoAutoStart`；
  - Windows 全局 CLI 目标选择（`WindowsApps`/用户 PATH）、HKCU `Path` 更新、`-CliDir`/`-ForceCli` 冲突交互、指针 `icacls` ACL 与重解析点校验、卸载归属清理与自删除；
  - Windows 证书存储/系统信任；系统信任安装成功路径（需要 root 或免密 sudo，未在无 root 环境实测）；
  - 真实业务语料检索验收（L5）；人工验收环境 `tmp/acceptance/feedstock-demo` 不随本验证自动更新。
- 不覆盖交互式 TTY 安装/setup（`tests/connector/test-*.sh` 用伪 TTY 覆盖部分交互分支）、浏览器信任、systemd/HA/断点续传、CRL/OCSP、备份恢复；非交互 setup 使用 `--ca-fingerprint` 从中心下载 CA 的主路径。
- 不覆盖组织 CA 无 CA 私钥时的预签中心证书路径（由中心安装器验证覆盖）；本脚本的组织 CA 场景为“组织 CA 证书 + 私钥 + 关闭签发”。
- 验收栈将中心 `CONNECTOR_OFFLINE_AFTER` 覆盖为 `8s`、连接器心跳设为 `2000ms`，用于在合理时间内验证 `online=false` 与 `online=true`；产品默认离线阈值仍为 60s。`online` 三态在未连接中心/fake center 场景另由 `tests/connector/test-control-entry.sh` 与连接器单测覆盖。
- 不修改产品实现；验证发现缺陷时在 issue 记录复现与证据，由实现修复并补充回归测试，不用脚本绕过或放宽断言。
- 首次运行耗时取决于 Docker 镜像构建缓存与连接器包构建（Node 运行时缓存/网络）；重复运行复用本地镜像与连接器包。

# 部署验证与回归（Linux 自动化）

本目录承载中心 Linux 安装器、连接器 Linux 独立包与连接器 Linux 容器离线包的真实部署验证：

- [`scripts/e2e-installers.sh`](../../scripts/e2e-installers.sh)：先运行仓库根连接器测试，再在临时目录、独立 Compose 项目/网络/端口与安装目录中安装中心，并用独立包顶层 `install-connector.sh` 安装/升级/卸载连接器，经全局 CLI `feedstock-connector` 验证实例控制、接入、检索、直连取数、本地 MCP `/mcp`（loopback/PAT/三工具/L2 申请）、`mcp config`、`download` 与实例选择。
- [`scripts/e2e-offline-packages.sh`](../../scripts/e2e-offline-packages.sh)：用当前 `HEAD` 的容器离线包（中心与连接器）验证容器化连接器的安装、升级、卸载、全局 CLI、`.ingest-tmp` 复制改写接入、本地 MCP、`mcp config`、容器 `download`（`.download-tmp` + 宿主校验/原子复制）与检索闭环。

旧独立 `feedstock-mcp` 进程、`tests/mcp`、`scripts/e2e-mcp.sh`、`scripts/package-mcp.sh` 已删除，本目录不再引用；MCP 覆盖走已安装连接器的 `POST https://127.0.0.1:<CONNECTOR_PORT>/mcp`（无需独立进程/端口/stdio）。

验证不触碰开发栈（`feedstock`）与人工验收环境（`tmp/acceptance/feedstock-demo`），结束后默认清理全部临时资源。

相关文档：[中心安装器与发布包](../../docs/center-install.md) · [连接器终端配置](../../docs/connector-setup.md) · [部署与验收手册](../../docs/deployment.md) · [本地 MCP 使用指南](../../docs/mcp.md) · [本地 MCP 契约](../../spec/mcp/README.md) · [部署 CA 与连接器证书签发 ADR](../../docs/adr/0011-deployment-ca-and-connector-enrollment.md) · [连接器内嵌本地 MCP ADR](../../docs/adr/0013-connector-hosted-local-mcp.md) · [连接器包说明](../../src/connector/README.md) · [连接器测试](../../tests/connector/README.md)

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
- 独立连接器包内容由 `src/connector`、`scripts/install-connector-standalone.sh`、`scripts/install-connector.sh`、`scripts/connector-control.sh`、`scripts/connector-cli*.sh`、`scripts/package-connector.sh`、`docs/connector*.md` 等决定，包复用/兼容检查同时覆盖 `docs/mcp.md` 等当前文档；任一与包内 `BUILD-INFO.json` 的 commit 不一致时会重新构建（`--no-build` 则直接失败并提示）。`e2e-installers.sh --no-build` 只复用源码/独立连接器包，中心首次安装仍从源码包构建镜像；需要跳过镜像构建时使用离线包流程。
- 首次运行需要构建中心/embedding 镜像（依赖 Docker 构建缓存/网络）；连接器包缺失时的构建依赖 Node 运行时缓存或网络，失败会非零退出，不会省略 Windows 包。

## 前置条件

| 依赖 | 说明 |
| --- | --- |
| Linux + Docker 29+（`docker compose` 插件） | 当前用户可访问 Docker daemon；中心/embedding 构建来源与 `docs/deployment.md` 一致 |
| `openssl`、`curl`、`tar`、`sha256sum`、`python3`、`git`、`awk`、`grep`、`find`、`sort` | `git` 用于从 `HEAD` 生成中心发布包与校验连接器包 commit；Python 仅用标准库 |
| 连接器测试依赖 | `bash`/coreutils；`test-container-install.sh` 使用 stub Docker；`test-standalone-install.sh` 需要 `node`（可复用已构建产物）；伪 TTY 交互用 util-linux `script`（缺失自动跳过） |
| 空闲端口 | `e2e-installers.sh` 默认 `9143`（中心）与 `9644`（连接器）；离线验证默认 `9153`/`9654`；与开发栈/人工验收栈及其他临时栈隔离 |
| 非 loopback IPv4（可选） | 离线容器实栈用它验证 `POST /mcp` 非 loopback 拒绝（`403 access.denied`）；无则记录跳过，分类逻辑由连接器单测覆盖 |
| 磁盘/内存 | 与 `docs/deployment.md` 一致；一次只运行一套临时中心栈 |
| 开发栈/人工验收栈 | 可选；若运行中，脚本验证前后均保持运行且健康状态不降级（不修改其数据/配置） |

## 连接器分项测试（`e2e-installers.sh` 首先执行）

`scripts/e2e-installers.sh` 在构建/安装前依次运行下列仓库根脚本，失败即退出 `1`（不启动临时栈）：

| 脚本 | 覆盖内容 |
| --- | --- |
| `tests/connector/test-control-entry.sh` | `status/info --json` 固定字段与无秘密、`online` 三态、`start/stop/restart/logs`、容器 `ingest` 复制到 `.ingest-tmp`/改写请求/清理与拒绝路径、`mcp config`/`download` 参数与任务临时目录、卸载语义与其他实例保护、Windows 静态契约 |
| `tests/connector/test-global-cli.sh` | `--help/-h/help/help <cmd>/<cmd> --help`、`--version`、未知命令/参数退出码 2、`--home` > 环境变量 > 当前指针 > 默认目录、指针 0600/0700 与符号链接/相对路径/非法 marker 拒绝、非本项目 CLI 冲突交互/非交互/`--force-cli`、`use`、PATH 提示、`download`/`mcp config` 帮助与参数校验、Windows 静态契约 |
| `tests/connector/test-container-install.sh` | 容器安装器帮助/参数/退出码、布局与 `install.env`、全局 CLI/指针/PATH、升级保数据与旧 `skills/` 清理、同目录形态切换拒绝、CLI 冲突/`--force-cli`/`--cli-dir`、`ingest` 复制到 `.ingest-tmp`、`mcp config` 离线/容器 `/data` 映射、容器 `download` `.download-tmp`、卸载保留数据/`--purge-data`/其他实例保护（stub Docker，隔离 HOME/XDG） |
| `tests/connector/test-standalone-install.sh` | 独立包安装器帮助/受管 setup 参数/目录/形态/符号链接校验、首次安装与后台启停、升级保数据与旧 `skills/` 清理、`--reconfigure`/端口变更、`mcp config`/`download`、全局 CLI 冲突与默认位置、卸载语义、启动/setup 失败恢复、打包产物顶层模板/无 skills |
| `tests/connector/test-windows-files.sh` | Windows 条目编码（ASCII/UTF-8 BOM/CRLF）、控制入口与全局 CLI 模板（含 `download`/`mcp config` 映射）、安装器/卸载器参数、`INSTALL_KIND`/指针 ACL/PATH/冲突/确认/归属清理、打包配置与无秘密（仅 Linux 静态检查） |
| `tests/connector/test-skill-package.sh` | 仅产出 `feedstock-data-governance.zip`、无检索技能/安装路径/凭据、9 文件清单与 CLI-only 内容、旧产物清理、`--format tar.gz` |

## 验证矩阵：`e2e-installers.sh`（中心 + Linux 独立连接器包）

| 用例 | 验证内容 |
| --- | --- |
| 0.1 预检 | 中心/Linux/Windows 连接器包存在；Linux 包顶层 4 模板、`app` 运行所需文件（含内嵌 `dist/mcp*.js`/`dist/download.js`）、无 `skills/`/`scripts/`/`src/`/`tests/`/旧独立 MCP 资产；Windows zip 完整性、新模板/41+ 条目（当前 48）、编码与无 `skills/`、含内嵌 MCP 运行时、BUILD-INFO commit 与 Linux 一致；连接器包与当前 `HEAD` 安装相关源码/文档一致；端口空闲、无本项目残留 |
| 1.1 端口占用错误路径 | 安装端口被占用时安装器非零退出、诊断说明端口占用、不创建项目资源、无敏感模式命中 |
| 1.2 发布包安装 | 从 `scripts/package-center.sh` 产物非交互安装：独立目录、默认构建镜像、自签部署 CA、启用签发、健康检查 |
| 1.3 布局/隔离/权限 | `center.env` 0600、`install.env` 0644、`install-info.txt` 0644、`center.sh` 0755；证书目录 0750、证书 0644、私钥 0640 且属组 `HOST_GID`；独立项目/网络/数据目录/镜像，不使用保留栈名/端口 |
| 1.4 健康与证书 | 健康检查经访问主机（`127.0.0.2`）且校验 CA；中心证书 SAN 含 `localhost`、`127.0.0.1`、访问主机；`openssl verify` 通过；CA 为部署独占 CA（非测试 CA）且指纹本地独立重算并与 `install.env`/`install-info.txt` 一致 |
| 1.5 `/api/v1/ca` 与安装信息 | 无认证 200、`application/pem-certificate-chain`、`Cache-Control: no-store`、`X-Feedstock-CA-SHA256` 与响应体首张证书指纹一致、无 `PRIVATE KEY`；`center.sh ca/info/status` 与安装日志/容器日志采集 |
| 1.6 初始密码 | `/data/admin-initial-password` 权限 600；`center.sh read-password` 与容器内文件一致；安装输出/日志/`install-info.txt`/`install.env`/`center.sh` 输出无明文 |
| 1.7 启用签发挂载与验收参数 | `docker inspect` 确认 `/certs/deploy-ca.key`、`/certs/deploy-ca.crt`、`/certs/center.key` 等只读挂载；容器内可读且不可写；`CONNECTOR_CA_*` 注入正确；`CONNECTOR_OFFLINE_AFTER=8s` 验收参数生效；`serve --config-check` 通过 |
| 1.8 管理员与数据源账户 | 初始密码登录要求改密；改密后旧密码失效、新密码登录成功；创建普通用户 `alice`（连接器 A 所属数据源账户）与 `bob`（连接器 B 所属账户），bob 改密并通过 PKCE OAuth 签发临时 PAT（用于 L2 申请实栈） |
| 2.1 连接器包入口/模板/Windows 结构 | 旧 `src/mcp`、`scripts/package-mcp.sh`、`scripts/e2e-mcp.sh`、`tests/mcp` 不存在；解压 Linux 包运行 `install-connector.sh --help`（含 `--install-dir/--cli-dir/--force-cli/--non-interactive/feedstock-connector/uninstall`，无 skills/技能）、包级 wrapper `--help`/`--version`/`setup --help`；Windows zip 结构/模板/无 skills/含 `Invoke-Download`/`Invoke-McpConfig` 与 `download`/`mcp` 命令映射/无旧独立 MCP/人工项记录，不在 Linux 运行 |
| 2.2 CA 指纹错误路径 | 直接 `setup` 使用错误 CA 指纹：非零退出、诊断说明指纹不匹配、不写 `connector.json`/PAT、不在中心创建连接器、输出无秘密 |
| 2.3 独立包非交互安装 | 从包顶层 `install-connector.sh --non-interactive --cli-dir` 安装到隔离目录：setup 下载 CA 核对指纹、alice 登录/强制改密、创建 PAT 与连接器、自动签发证书；布局 `app/data/connector.sh/install.env`、权限 0755/0644/0600/0700；无 `skills/`；`install.env` 含 `INSTALL_KIND=standalone`、`DATA_DIR`/`CONNECTOR_DATA_DIR`、`CONNECTOR_PORT`、`SOURCE_VERSION/COMMIT`、`INSTALLED_AT`、`GLOBAL_CLI_PATH`；全局 CLI 带 marker/版本/可执行、当前指针 0700/0600 且内容正确；PATH 在任意 cwd 解析到隔离 CLI；帮助/版本/未知命令退出码 2；`connector.json` 字段/秘密边界/证书链/SAN/EKU、owner=alice、签发审计、alice 改密与 PAT 鉴权 |
| 2.4 状态与启停 | 全局 CLI `status --json`/`info --json` 固定 8 字段、stdout 仅 JSON、stderr 为空、无秘密；`status` 人类输出中文；`restart` 换 pid 且保留 data/；`logs` 输出连接器日志；`stop` 后进程停止、data/ 保留、等待中心 offline 后 `online=false`；`start` 恢复 running/`online=true`；临时移走 PAT 时 `online="unknown"` 且恢复文件；全程 `data/connector.json`/secrets 权限与内容不变 |
| 2.5 ingest 与检索 | 经全局 CLI 在任意 cwd 提交 L1 夹具（宿主绝对 `local_disk_path`，项目标签含唯一 MCP 探针）：`created`；中心 keyword 检索命中；详情 owner=alice、L1、文件 hash/密级/归属正确 |
| 2.6 ticket 与直连下载 | `fetch-ticket` 返回 `fst_` 票据；直连连接器下载字节与夹具一致、SHA-256 与 `X-Feedstock-Content-Hash` 一致、响应头/CORS 正确 |
| 2.7 本地 MCP 端点 | `POST https://127.0.0.1:<port>/mcp`：`initialize` 结果与 `spec/mcp/server.json` 深度一致（`feedstock_mcp`/版本/instructions 指引 CLI download）；`tools/list` 与 `spec/mcp/tools.json` 深度一致（固定三工具、无 `feedstock_download_file`）；`ping`/通知 202；协议版本 `2025-11-25`/`2025-06-18` 与不支持版本回退/`400 -32602`；无/非 Bearer/错 PAT `401` + `WWW-Authenticate`；任意 `Origin` 与 `/mcp/`；`GET`/`DELETE`/`OPTIONS` `405` + `Allow: POST`；`406`/`415`；非法 JSON `-32700`；未知下载工具 `-32602`；未知参数 `mcp.invalid_arguments`；响应无 CORS/无会话头 |
| 2.8 MCP 三工具（真实中心） | `feedstock_search_projects`（q 探针 + 真实检索 + tags 过滤）：卡片/命中文件保留 `connector_id`/`path`/`content_hash`/`updated_at`/`connector_online`/`classification`/`access_status`/`access_summary`；`feedstock_get_project` 文件级溯源；`get_project` 不存在 → 工具错误 `resource.not_found` 不回显 ID；所有者自申 → `validation.failed`/`access.denied`；`manage_grants` → `mcp.invalid_arguments` 且不回显 purpose；工具成功/错误均为 HTTP 200、`content[0].text == structuredContent`、`schema_version:"1"`、`request_id` 关联；连接器日志仅安全元数据，不含 PAT/凭据/API `q`/tags/purpose/请求体/原文 |
| 2.9 CLI `download`（独立包） | 真实中心/连接器下载到宿主目标：`--json` 精确六字段（`file_id`/`project_id`/`path`/`bytes`/`sha256`/`content_hash`）、父目录自动创建、字节/SHA-256/0600/无临时文件；已存在无 `--force` 失败且保留旧目标；`--force` 覆盖；人读中文摘要；目标为目录失败；错误 `file_id` → `resource.not_found` 不回显 ID；连接器停止 → 退出 1 + `start` 提示；下载后 MCP/中心检索仍可用 |
| 2.10 PAT 缺失与轮换 | 移走 PAT：`/mcp` `503 service.unavailable`，`mcp config` 与 `download` 退出 2 并提示 setup；恢复后正常。本地轮换 PAT 文件：旧 PAT `401`、新 PAT 可 `initialize`（端点不访问中心），恢复后旧 PAT 可用，`online` 恢复 |
| 2.11 同目录升级 | 预置旧 `skills/` 与 `data/skills/`；未显式 `--cli-dir` 重跑安装器：`data/connector.json`/PAT/CA/TLS/存储字节保留、`INSTALLED_AT` 保留、连接器身份与凭据保留、旧 skills 清理、全局 CLI 位置与指针保持、服务重启并恢复 online、检索仍命中；升级后 `initialize`/`tools/list`/`search` 经新连接器进程恢复 |
| 2.12 第二实例（bob）/L2 申请/实例选择 | 用 bob PAT 安装第二实例 B：当前指针指向 B、独立 `connector_id`、B 的 `secrets/pat.txt == bob PAT`、B owner=bob、复用同一全局 CLI；经 B 接入 bob 的 L2 项目（L1/L2 文件规则）→ alice 中心检索可见 `access_summary=requestable`；alice 经 A 的 MCP `search`/`get_project` 看到 bob L2 项目与 `requestable` 文件（溯源字段）；`feedstock_request_access` 申请该 L2 文件 `fetch_raw` 成功：`state=pending`、`subject=alice`、`resources=[file]`、`purpose` 回显、`grant_id`、`expires_at`；中心 `grant.request` 审计 `decision=pending`、alice 待办包含该申请；A/B 日志无 q/purpose/原文/PAT；`--home` > `FEEDSTOCK_CONNECTOR_HOME` > 当前指针、`use` 校验/更新且不改指针 |
| 2.13 `mcp config` | 全局 CLI `mcp config --client`：stdout 仅完整可粘贴 JSON，顶层仅 `mcpServers`、`feedstock_mcp` 仅 `url`/`headers`（无 `type`），A/B/环境变量/`--home` 选择正确，`--client` 与 `--json` 互斥（退出 2、stdout 空）；**用 `--client` 输出的 url/headers 构建客户端直接调用 `/mcp`** 的 `initialize`/`tools/list`/`search`/`get_project`（不重拼 PAT）；`--json`：字段/顺序精确（`transport/url/headers/ca_file/ca_fingerprint/data_dir/download_command/mcpServers/instructions`）、无 `mcp_servers`、`mcpServers.feedstock_mcp` 仅 `url`/`headers`；A/B 各自 URL、PAT、CA 宿主路径、CA 指纹（独立重算）、data_dir、下载命令；无 `--home` 跟随当前指针、`--home`/环境变量临时选择且不改指针；人读输出含 URL/PAT（按设计并明确标注敏感）/CA/数据目录/下载命令/无 `type` 示例/`--client` 提示/仅同主机提示，不含连接器凭据/私钥/ticket/原文；连接器停止时仍输出（离线）；空目录（未安装）与有 `install.env`/控制入口但缺 `connector.json`（未 setup）的 `--json`/`--client` 均退出 2、stdout 空、提示安装/setup、无 PAT 输出；PAT 缺失时 `--json`/`--client` 均退出 2、stdout 空（2.10） |
| 2.14 卸载 | 非交互未 `--yes` 退出 2 且不修改文件/指针；指针指向 B 时卸载 A `--yes`：移除 app/控制入口/`install.env`/日志、默认保留 data/、保留全局 CLI 与指针；卸载 B `--purge-data --yes`：删除数据与安装目录、移除全局 CLI 与当前指针、不删除 A 保留的数据 |
| 3.1 中心同目录重跑（禁用签发 + `--no-build`） | 持久化数据目录标记（文件权限/内容）不变；初始密码文件内容不变；admin/alice 新密码、PAT、连接器、项目与文件保留；CA 不变；不要求 center 容器 ID 不变（单文件 bind mount 会重建 center 加载证书） |
| 3.2 禁用签发行为 | `/api/v1/ca` 仍 200；`compose.ca-only.generated.yaml` 生成；宿主机 `ca.key` 0600；容器内无 `/certs/deploy-ca.key` 与 `/certs/ca.key`；`CONNECTOR_CA_KEY_FILE` 为空；签发接口返回 `503 connector.certificate_unavailable`；`install-info.txt`/`center.sh info` 反映未启用 |
| 4.1 组织 CA 切换（`org-ca`） | 独立生成组织 CA；用 `--tls-mode org-ca --ca-cert --ca-key --issuance off --no-build` 切换；CA 指纹/内容切换为组织 CA；中心证书由组织 CA 签发且 SAN 正确；`/api/v1/ca` 返回组织 CA；数据目录/初始密码/管理员/alice/项目/连接器保留；CA 私钥不挂载；签发仍 503 |
| 5.1 敏感扫描 | 先运行扫描器自检（合成探针）；再扫描安装器/setup/CLI/ingest/download/MCP/升级/卸载输出、MCP 工具结果、安装日志、连接器日志、`install-info.txt`、`install.env`、`center.sh` 输出与 `connector.json`（例外：允许其自身的 `fsc_` 连接器凭据）；已知秘密（JWT、DB 口令、管理员/用户初始与当前密码、PAT、连接器凭据、ticket、原文标记）与兜底模式（`fspat_`/`fsc_`/`fst_`、JWT 三段、私钥 PEM 标记）均须 0 命中；`mcp config` 输出按设计含 PAT，仅对其排除 PAT/`fspat_` 类别，且落盘捕获副本已脱敏（所有捕获/日志文件不得出现 PAT 明文或私钥标记）；命中时非零退出且只输出类别/数量 |

敏感扫描**不**扫描按设计必须包含秘密的文件：`center.env`（JWT/DB 口令）、`app/tmp/certs/*.key`（部署 CA/中心私钥）、连接器 `data/secrets/*`（PAT、CA、TLS 私钥）、`connector.json` 中的 `credential` 字段（连接器凭据写入配置是设计行为；已单独断言其不含 PAT/密码/私钥/原文标记）。`connector.json` 以外的输出/日志/信息文件不得出现任何连接器凭据。`mcp config` 的 JSON/人读输出按设计含连接器 PAT：内存输出用于契约断言，写入 `captures/` 的副本已替换为 `<redacted>`，且扫描时仅排除 PAT 类别，其余秘密仍须 0 命中。

## 验证矩阵：`e2e-offline-packages.sh`（容器离线包）

| 用例 | 验证内容 |
| --- | --- |
| 离线包 | 当前 `HEAD` 的中心/连接器离线包就绪；连接器包文件清单精确为顶层 4 脚本 + Compose + 3 份文档 + `RELEASE-INFO` + `images/{manifest.env,connector.tar}`，无 `skills/`/`scripts/`/`src/`/`README.md`/`config.example.json`/旧独立 MCP 资产；`connector-control.sh` 含 `.ingest-tmp`/`.download-tmp`/`cmd_mcp`/`cmd_download`；`package-info.txt` 的 `contents=installer-control-cli-and-image`；相关源码/文档（含 `docs/mcp.md`、`docs/connector-container.md`）无未提交修改 |
| 中心安装 | 离线镜像安装、`/data` 挂载、验收参数 `CONNECTOR_OFFLINE_AFTER=8s`、初始管理员改密、创建 alice |
| 容器连接器安装 | 隔离 HOME/XDG/CLI（`--cli-dir`）、`--project-name` 独立 Compose 项目；`install.env` 含 `INSTALL_KIND=container`、`CONNECTOR_DATA_DIR`、`CONNECTOR_PORT`、`SOURCE_VERSION`、`INSTALLED_AT`、`GLOBAL_CLI_PATH`；`connector.sh` 为包内模板副本 0755；`connector.env` 0600、`install.env`/`install-info.txt` 0644；无 `skills/`；全局 CLI marker/版本/可执行、当前指针 0600/0700 且内容正确；容器仅挂载 `/data` |
| 全局 CLI 与在线三态 | 任意 cwd 通过 PATH 调用：帮助/版本/未知命令退出 2；`status --json`/`info --json` 固定 8 字段、stdout 仅 JSON、无秘密；直接 `connector.sh status --json/status` 一致；`restart` 重建容器且保留 data/；`logs` 非空；`stop` 后 `process_state=stopped` 且中心 offline 后 `online=false`、data/ 保留；停止时 `mcp config --json` 仍输出且不启动容器；`start` 恢复 running/`online=true`；临时移走 PAT 时 `online="unknown"` 并恢复 |
| 本地 MCP 端点与 PAT 生命周期 | loopback `/mcp`：`initialize`/`tools/list` 与 `spec/mcp` 深度一致（三工具、无下载、instructions 含 CLI download）；无/非 Bearer/错 PAT 401 + `WWW-Authenticate`、Origin、`GET`/`DELETE`/`OPTIONS` 405、`/mcp/` 404、`406`/`415`、协议版本 `400 -32602`、非法 JSON、未知下载工具、未知参数；非 loopback（宿主 LAN IPv4，unverified TLS 仅用于观察拒绝）→ `403 access.denied`；PAT 缺失 `/mcp` 503 与 `mcp config` 退出 2；本地轮换 PAT 后旧 PAT 401、新 PAT 可 `initialize`，恢复后正常 |
| 容器 ingest 临时目录 | `connector.sh ingest --help` 不再描述宿主只读挂载/`--direct`；经全局 CLI 提交同时含 `/data/fixture/hello.txt`、宿主绝对路径（data 外）、相对路径（按 CLI cwd）、两个不同目录同名 `dup.txt` 的请求：`created`；原始请求文件字节不变；成功接入后 `.ingest-tmp` 任务目录清理（根可空）、`data/storage/locks` 不存在；`/data` 与宿主绝对/相对及重名文件 hash 均正确；检索/详情命中；`/data` 文件、宿主绝对文件、重名文件均 fetch-ticket 并直连下载校验字节、SHA-256 与响应头；常驻连接器仅挂载 `/data` |
| MCP 三工具（真实中心） | `feedstock_search_projects`（q 探针 + `uniq_tag` 命中项目名/宿主文件 + tags 过滤）溯源字段；`feedstock_get_project` 返回全部 5 文件及 file_id/hash/access_status；`get_project` 不存在 → `resource.not_found` 不回显 ID；所有者自申 → `validation.failed`/`access.denied`；`manage_grants` → `mcp.invalid_arguments`；容器日志仅安全元数据，不含 PAT/凭据/q/tags/purpose/原文/`uniq_tag` |
| 容器 `mcp config` | `--client`：stdout 仅顶层 `mcpServers`、`feedstock_mcp` 仅 `url`/`headers`（无 `type`），并以其 url/headers 直接调用 `/mcp` 的 `initialize`/`tools/list`/`search`/`get_project`；`--client` 与 `--json` 互斥；`--json` 字段/顺序精确、无 `mcp_servers`；URL 为 `https://127.0.0.1:<CONNECTOR_PORT>/mcp`；Authorization 为 alice PAT；`ca_file` 映射为宿主 `data/secrets/ca.crt` 且指纹独立重算一致；`data_dir` 为宿主 data；`download_command`；`mcpServers` 片段（无 `type`）；`instructions` 含容器内 `/data`；`--home` 等价；人读输出含 PAT（按设计）并标注敏感、含 CA/数据目录/容器 `/data`/下载命令/无 `type` 的 mcpServers 示例/`--client` 提示；停止时离线可用；未安装与未 setup 目录的 `--json`/`--client` 均退出 2、stdout 空且提示安装/setup；PAT 缺失时 `--json`/`--client` 均退出 2、stdout 空 |
| 容器 `download` | 经 MCP 详情拿到的 `host_rel` 文件：`--json` 六字段、`path` 为宿主绝对目标、父目录自动创建、字节/SHA-256/0600 与源一致、无临时文件；`.download-tmp` 任务目录清理（根可空）、无 `storage/locks`、data 配置/存储不变、常驻连接器仅挂载 `/data`、目标不在 data 内、输出无 PAT/凭据/ticket/`connector_url`；已存在无 `--force` 失败并保留旧目标、`--force` 覆盖、目标为目录失败、错误文件 → `resource.not_found` 不回显 ID、停止 → 退出 1 + `start` 提示（各失败后 `.download-tmp` 清理）；下载后 MCP/中心检索仍可用 |
| 容器升级 | 预置旧 `skills/` 与 `data/skills/`；未显式 `--cli-dir` 重跑安装器：`data/connector.json`/PAT/CA/TLS/两份存储 blob 保留、`INSTALLED_AT` 保留、`SOURCE_VERSION` 更新、旧 skills 清理、CLI/指针保持、容器运行且仅挂载 `/data`、检索与详情仍可用、`.ingest-tmp`/`.download-tmp` 无残留、MCP `initialize`/`tools/list`/`search` 恢复 |
| 容器卸载 | 非交互未 `--yes` 退出 2 且不修改文件/容器/指针；模拟指针指向其他实例时默认卸载：移除安装文件、默认保留 data/、保留全局 CLI 与指针、移除容器、不删除其他实例目录；从保留 data/ 重装（复用连接器/PAT/证书）后 running/`online=true`、数据与检索保留、MCP 立即恢复；`--purge-data --yes`（指针指向自身）删除数据与安装目录、移除全局 CLI 与指针、无残留容器 |
| 敏感扫描 | 安装/升级/重装/CLI/ingest/download/MCP/卸载输出、中心安装输出、安装信息、容器日志（含 MCP 日志）、`connector.json`（例外允许自身 `fsc_` 凭据）对已知秘密（管理员/alice 初始与当前密码、PAT、连接器凭据、ticket、原文标记）与兜底模式 0 命中；`mcp config` 输出仅排除 PAT/`fspat_` 类别；`connector.json` 自身包含凭据且不含 PAT/私钥/原文标记 |

## 隔离、清理与残留校验

- 全部临时状态位于工作目录（默认 `tmp/deploy-e2e/run-<UTC>-<pid>` 或 `tmp/offline-e2e/run-<随机>`，已 gitignore）；安装目录、发布包、连接器包解压、夹具、秘密文件与捕获日志均在其中。
- 连接器验证使用工作目录内的隔离 `HOME`/`XDG_CONFIG_HOME`/`XDG_DATA_HOME`/`--cli-dir` 与临时 cwd；安装/升级/卸载不会写入真实 `~/.local/bin`、`~/.config/feedstock-connector/current`、`/usr/local/bin` 或修改 shell profile。
- `mcp config` 输出含 PAT：`e2e-installers` 仅在内存中保留原始输出用于字段/敏感提示断言，落盘 `captures/` 副本已脱敏，且所有捕获/日志文件都会再次校验不含 PAT 明文/`fspat_`/私钥标记；`e2e-offline-packages` 的捕获仅在内存中，最终扫描对 `mcp_config` 目标仅排除 PAT 类别，日志不写入磁盘。
- `e2e-installers.sh` 清理：Python 兜底停止连接器进程 → `center.sh down --volumes` → 删除本项目容器/网络/卷/镜像 → 校验无残留、临时端口空闲 → 删除工作目录。`e2e-offline-packages.sh` 清理：`connector.sh uninstall --purge-data --yes`（失败时兜底清理连接器 Compose 项目容器/网络）→ `center.sh down --volumes` → 删除项目镜像 → 删除工作目录。
- 开发栈/人工验收栈：脚本在开始前记录 `feedstock-*`、`feedstock-demo-*` 容器状态，结束时要求验证前运行的容器仍运行且健康状态不降级；若本来未运行则跳过。
- `--keep-work` 保留工作目录与临时栈（便于排查），此时不执行清理与残留校验；按输出提示手动清理（`e2e-offline-packages.sh --keep-work` 会保留连接器容器/数据，需先运行安装目录内 `connector.sh uninstall --purge-data --yes`）。
- 中途失败或中断也通过退出钩子/`finally` 执行清理（`--keep-work` 除外）。

## 已知边界与人工验收项

- 仅覆盖 Linux 自动化；以下项目**不宣称通过**，需按 [docs/windows-connector-acceptance.md](../../docs/windows-connector-acceptance.md) 等文档人工验收：
  - Windows 原生安装/升级/托盘启停/快捷方式与卸载注册项、PowerShell 5.1 中文显示、`-Start/-AutoStart/-NoAutoStart`；
  - Windows 全局 CLI 目标选择（`WindowsApps`/用户 PATH）、HKCU `Path` 更新、`-CliDir`/`-ForceCli` 冲突交互、指针 `icacls` ACL 与重解析点校验、卸载归属清理与自删除；
  - Windows 本地 `/mcp`（loopback/非 loopback、PAT、Origin、三工具）、`mcp config`（字段/离线/敏感提示）与 `download`（宿主目标/覆盖/原子性）原生运行；
  - Windows 证书存储/系统信任；系统信任安装成功路径（需要 root 或免密 sudo，未在无 root 环境实测）；
  - 真实业务语料检索验收（L5）；人工验收环境 `tmp/acceptance/feedstock-demo` 不随本验证自动更新。
- **MCP 非 loopback 拒绝**：`e2e-installers` 的独立包连接器 `listen_host=127.0.0.1`，无法从非 loopback 地址构造真实连接；该分支由 `e2e-offline-packages`（容器 host 网络 + 宿主 LAN IPv4，unverified TLS 仅用于观察 `403`）与连接器单测覆盖。
- **`feedstock_request_access` pending 成功流程**：在 `e2e-installers` 用两个数据源账户（alice/bob）+ 两个连接器覆盖（L2 `fetch_raw` 申请 pending、审计/待办）；`e2e-offline-packages` 仅覆盖错误映射（所有者自申、不可见资源、`manage_grants`）与工具成功（搜索/详情），不重复构建第二用户/连接器。审批/拒绝/撤销仍由中心 Go/后端 E2E 覆盖。
- **MCP 协议边界**：`2026-07-28` 无握手修订、SSE/会话、CORS、1 MiB 体上限与流式超限、PAT 文件不可读/非普通文件/含控制字符等边界由 `src/connector/test/mcp-*.test.ts` 单测覆盖；实栈覆盖本地限制、鉴权、方法、媒体类型、协议版本、三工具与日志脱敏。
- 不覆盖交互式 TTY 安装/setup（`tests/connector/test-*.sh` 用伪 TTY 覆盖部分交互分支）、浏览器信任、systemd/HA/断点续传、CRL/OCSP、备份恢复；非交互 setup 使用 `--ca-fingerprint` 从中心下载 CA 的主路径。
- 不覆盖组织 CA 无 CA 私钥时的预签中心证书路径（由中心安装器验证覆盖）；本脚本的组织 CA 场景为“组织 CA 证书 + 私钥 + 关闭签发”。
- 验收栈将中心 `CONNECTOR_OFFLINE_AFTER` 覆盖为 `8s`、连接器心跳设为 `2000ms`，用于在合理时间内验证 `online=false` 与 `online=true`；产品默认离线阈值仍为 60s。`online` 三态在未连接中心/fake center 场景另由 `tests/connector/test-control-entry.sh` 与连接器单测覆盖。
- 容器 `ingest` 的 `.ingest-tmp` 复制/改写/清理与 `download` 的 `.download-tmp` 任务目录在实栈通过目录状态、请求不变性、挂载列表与目标字节/哈希验证；一次性容器不挂载宿主源文件/目标目录的精确 `docker run` 参数由 `tests/connector/test-control-entry.sh`/`test-container-install.sh` 的 stub Docker 断言。
- 不修改产品实现；验证发现缺陷时在 issue 记录复现与证据，由实现修复并补充回归测试，不用脚本绕过或放宽断言。
- 首次运行耗时取决于 Docker 镜像构建缓存与连接器包构建（Node 运行时缓存/网络）；重复运行复用本地镜像与连接器包。

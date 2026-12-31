# 部署验证与回归（Linux 自动化）

本目录承载中心 Linux 离线镜像安装/更新包、连接器 Linux 独立包与连接器 Linux 容器离线包的真实部署验证。连接器以 Go 两二进制最小包交付（`feedstock-connector`/`feedstock-connector-agent` + 必要引导脚本/最小说明/配置示例/`RELEASE-INFO`/`SHA256SUMS`；Linux 独立包 8 文件 / 容器包 11 文件 / Windows zip 19 文件），验证不依赖 Node 连接器构建产物。

- [`scripts/e2e-installers.sh`](../../scripts/e2e-installers.sh)：先运行仓库根连接器分项测试（5 个脚本：中心信任/独立包/容器包/Windows 静态/包内容，具体清单以脚本实际列出为准），再从 HEAD 构建中心离线镜像安装/更新包（或 `--no-build` 复用已有离线包），在临时目录、独立 Compose 项目/网络/端口与安装目录中安装中心（加载离线镜像、不构建、无 Node/外置 Web），并用 Linux 独立包顶层 `install-connector.sh` 安装/升级/卸载连接器，经全局 CLI `feedstock-connector` 验证实例控制、`setup`/`health`/`serve`，经宿主机 `feedstock-connector-agent --work-root <数据目录>` 验证 `guide`/`validate`/`ingest`/`download`，检索、直连取数、本地 MCP HTTP 回环端点（Host 白名单/仅回环监听/5 工具/只读指南与工作根/L2 申请）、`mcp config`、`ca download`/`ca trust` 与实例选择。
- [`scripts/e2e-offline-packages.sh`](../../scripts/e2e-offline-packages.sh)：用当前 `HEAD` 的容器离线包（中心与连接器）验证容器化连接器的安装（自定义 `--mcp-port`）、升级、卸载、全局 CLI、`FEEDSTOCK_CONNECTOR_WORK_ROOT` 注入与宿主工作根、MCP 5 工具/指南/工作根、agent CLI 的 `ingest` 的 `.ingest-tmp` 复制改写接入、本地 MCP HTTP 回环端点、`mcp config`、宿主侧 `download`（不创建 `.download-tmp`、不启动一次性容器）、宿主侧 `ca download`/`ca trust` 与检索闭环。

旧独立 `feedstock-mcp` 进程、`tests/mcp`、`scripts/e2e-mcp.sh`、`scripts/package-mcp.sh` 已删除，本目录不再引用；MCP 覆盖走已安装连接器的本地 HTTP 回环端点 `POST http://127.0.0.1:<MCP_PORT>/mcp`（仅绑定回环、无需 CA、独立于 HTTPS 连接器端口；不提供 `/v1/*`、`/health` 或其他路径）。HTTPS 连接器端口不提供 `/mcp`（`404 resource.not_found`）。

验证不触碰开发栈（`feedstock`）与人工验收环境（`tmp/acceptance/feedstock-demo`），结束后默认清理全部临时资源；非交互安装显式跳过宿主系统信任写入，`ca`/信任分支使用 fake root、fake UID 与 fake `sudo` 验证，不改写真实 `/etc` 或系统证书存储。

> 脚本选项、默认端口/项目名、连接器测试清单与产物键以 `bash scripts/e2e-installers.sh --help`、`bash scripts/e2e-offline-packages.sh --help` 与脚本实际输出为准；本说明描述当前目标矩阵。

相关文档：[中心离线镜像安装/更新包](../../docs/center-install.md) · [连接器终端配置](../../docs/connector-setup.md) · [部署与验收手册](../../docs/deployment.md) · [本地 MCP 使用指南](../../docs/mcp.md) · [本地 MCP 契约](../../spec/mcp/README.md) · [部署 CA 与连接器证书签发 ADR](../../docs/adr/0011-deployment-ca-and-connector-enrollment.md) · [本地 MCP 五工具与 agent CLI ADR](../../docs/adr/0016-agent-cli-and-mcp-ingest-guide.md)（取代 [ADR-0013](../../docs/adr/0013-connector-hosted-local-mcp.md)/[ADR-0014](../../docs/adr/0014-agent-cli-boundary.md)/[ADR-0015](../../docs/adr/0015-connector-binary-delivery.md) 的相关决策）· [连接器包说明](../../src/connector/README.md) · [连接器测试](../../tests/connector/README.md)

## 运行

```bash
bash scripts/setup-env.sh             # 准备项目内工具链
python3 scripts/check-deploy-static.py # 快速静态门禁（连接器包清单精确 8/11/19 文件、两二进制/RELEASE-INFO/SHA256SUMS/编码、无 Node/旧 helper/旧二进制/旧运行依赖、MCP 5 工具与新 instructions/agent 下载命令、Work-root env、center.sh info、中心嵌入与离线镜像唯一路径；不启动 Docker）
bash scripts/e2e-installers.sh       # 连接器分项测试 + 中心离线包/连接器独立包端到端验证（默认清理）
bash scripts/e2e-installers.sh --help
bash scripts/e2e-offline-packages.sh # 容器离线安装/更新包验证（默认清理）
bash scripts/e2e-offline-packages.sh --help
```

- 连接器容器离线包的文件清单由 `scripts/connector-container-package-files.txt` 与打包脚本、离线验证共用；新增/删除包内文件时同步更新该清单。
- `e2e-installers.sh` 常用选项：`--no-build`（复用已有中心离线包与连接器包；中心离线包需与当前 HEAD commit 一致，连接器包按包内 `RELEASE-INFO.commit` 与安装相关 Go 源/脚本/Windows 模板/README/配置是否与 HEAD 一致判断，不读取旧 `BUILD-INFO`、不需要 Node 缓存/网络）、`--rebuild-connector`、`--keep-work`、`--reset-stale`、`--project`、`--center-port`、`--connector-port`、`--work-dir`；`e2e-offline-packages.sh` 常用选项：`--rebuild`、`--keep-work` 等。选项与默认值以 `--help` 为准。
- 退出码：`0` 全部通过且清理完成；`1` 验证失败（含连接器测试失败）或清理/残留/保持校验失败；`2` 前置、参数或离线包构建失败。
- 失败时只输出脱敏诊断（类别/数量或已替换秘密的日志末尾）；加 `--keep-work` 可保留工作目录与临时中心栈用于排查（不自动清理）。
- 默认参数（以脚本输出为准）：独立连接器验证使用独立 Compose 项目/网络（`feedstock-eval-*`）、中心 `https://127.0.0.2:9143`、连接器 `127.0.0.1:9644`、默认 MCP 端口 `9645`（连接器端口 + 1；第二实例显式使用不同端口）。保留/其他栈常用端口（`8443/8543/9043/9044/9045/9243/9443/9445/9446/9543/9545/9546/9643` 等）会被拒绝；启动前检查目标端口与项目资源是否空闲，有残留时需显式 `--reset-stale` 清理（仅清理本项目资源）或换参数。
- 离线包验证默认中心 `9153`、连接器 `9654`、自定义 MCP `9665`；`--rebuild` 强制重建镜像与离线包。
- 连接器包缺失或与当前 HEAD 不一致时由 `scripts/package-connector.sh` 重建（基于已提交快照，不依赖 Node/npm；需 Go 工具链）；`e2e-installers.sh` 的 `--no-build` 复用已有 `tmp/center-package-offline/feedstock-center-*.tar.gz` 与 `tmp/connector-package/*`，不匹配时直接失败并提示重建。
- 离线包验证自动检查 `tmp/center-package-offline/feedstock-center-<release-version>-linux-<arch>.tar.gz` 与 `tmp/connector-container-package/feedstock-connector-<release-version>-linux-<arch>.tar.gz`：当前发布版本的包/镜像已存在则复用并跳过对应构建，`--rebuild` 强制重建；容器包要求相关源码/文档已提交，否则验证会提示先提交并重建。
- 首次运行需要构建中心离线镜像包（含 center/embedding 镜像，依赖 Docker 构建缓存/网络）；连接器包构建依赖 Go 工具链与模块源，不依赖 Node 运行时缓存。

## 前置条件

| 依赖 | 说明 |
| --- | --- |
| Linux + Docker 29+（`docker compose` 插件） | 当前用户可访问 Docker daemon；中心离线镜像包的构建来源与 `docs/deployment.md` 一致；目标机安装只加载离线镜像、不访问构建网络 |
| `openssl`、`curl`、`tar`、`sha256sum`、`python3`、`git`、`awk`、`grep`、`find`、`sort`、`ss` | `git` 用于从 `HEAD` 已提交快照生成中心离线镜像包与连接器包；`ss` 用于断言 MCP 端口仅监听 `127.0.0.1`；Python 仅用标准库 |
| Go 工具链 | 构建连接器两二进制/连接器包/包内镜像；由 `scripts/setup-env.sh` 准备 |
| 连接器测试依赖 | `bash`/coreutils/python3/`openssl`/`tar`、Go 工具链；`test-standalone-install.sh` 使用从已提交快照构建的真实独立包 + fake 中心；`test-container-install.sh` 需要可用的 Docker（真实容器离线包 + fake 中心，隔离项目/目录/端口；缺包时自动重建镜像/包）；伪 TTY 交互用 util-linux `script`（缺失自动跳过）；不要求 Node |
| 空闲端口 | `e2e-installers.sh` 默认 `9143`（中心）、`9644`（连接器）与 `9645`（默认 MCP）；离线验证默认 `9153`/`9654`/`9665`；与开发栈/人工验收栈及其他临时栈隔离 |
| 非 loopback IPv4（可选） | 用于验证 MCP 端口在非 loopback 地址不可连接；无则记录跳过，仍由 `ss` 监听地址与连接器 Go 测试覆盖 |
| 磁盘/内存 | 与 `docs/deployment.md` 一致；一次只运行一套临时中心栈 |
| 开发栈/人工验收栈 | 可选；若运行中，脚本验证前后均保持运行且健康状态不降级（不修改其数据/配置） |

## 连接器分项测试（`e2e-installers.sh` 首先执行）

`scripts/e2e-installers.sh` 在构建/安装前依次运行 5 个仓库根脚本：`test-center-ca-trust.sh`、`test-standalone-install.sh`、`test-container-install.sh`、`test-windows-files.sh`、`test-package-content.sh`（以脚本实际列表为准），失败即退出 `1`（不启动临时栈）。旧 `test-ca-trust.sh`/`test-global-cli.sh`/`test-control-entry.sh`/`test-skill-package.sh` 已退役。各脚本覆盖见 [tests/connector/README.md](../connector/README.md)。

## 验证矩阵：`e2e-installers.sh`（中心 + Linux 独立连接器包）

| 场景 | 验证内容 |
| --- | --- |
| 预检 | 中心离线镜像包（`RELEASE-INFO pattern=offline-images`、`images/{center,embedding,db}.tar` 与 `manifest.env`、无源码/构建文件）与 Linux/Windows 连接器包存在；Linux 独立包顶层恰为 8 文件（`install-connector.sh`、`connector.sh`、`feedstock-connector`、`feedstock-connector-agent`、`config.example.json`、`README.md`、`RELEASE-INFO`、`SHA256SUMS`），无 Node/JS/TS/`dist/`/`docs/`/旧 helper/`skills/`/旧二进制；Windows zip 19 文件（6 对 `.cmd`/`.ps1` + `.ico` + `bin/` 两 `.exe` + `config.example.json`/`README.md`/`RELEASE-INFO`/`SHA256SUMS`），结构/PE/编码/`RELEASE-INFO`/`SHA256SUMS` 且无 Node/实现文档/旧 helper/旧二进制；连接器包 commit 与当前 HEAD 安装相关输入一致；中心/连接器/默认 MCP 端口空闲、无本项目残留 |
| 端口占用错误路径 | 安装端口被占用时安装器非零退出、诊断说明端口占用、不创建项目资源、无敏感模式命中 |
| 中心离线镜像安装 | 从 `scripts/package-center-offline.sh` 产物非交互安装（`--no-trust-system-ca` 显式跳过宿主信任）：独立目录、加载包内镜像（不构建）、自签部署 CA、启用签发、健康检查；输出说明系统信任跳过/手工命令；`CA_TRUST_STATE=skipped`、无旧信任字段 |
| 布局/隔离/权限 | `IMAGE_SOURCE=package`；`center.env` 0600、`install.env` 0644、`install-info.txt` 0644、`center.sh` 0755；证书目录 0750、证书 0644、私钥 0640 且属组 `HOST_GID`；独立项目/网络/数据目录/镜像；`CA_TRUST_STORE` 指向目标锚文件 |
| 健康与证书 | 健康检查经访问主机（非 loopback 入口）且校验 CA；中心证书 SAN 含 `localhost`、`127.0.0.1`、访问主机；CA 指纹本地独立重算并与 `install.env`/`install-info.txt` 一致 |
| 嵌入 Web | 无外置 `web/dist` 的运行镜像仍返回首页（`/assets/index-*.js`）、嵌入 JS（200 + javascript）、`HEAD /`、SPA fallback 与首页 `Cache-Control: no-cache` |
| `/api/v1/ca` 与安装信息 | 无认证 200、`application/pem-certificate-chain`、`Cache-Control: no-store`、`X-Feedstock-CA-SHA256` 与响应体首张证书指纹一致、无 `PRIVATE KEY`；`center.sh ca/info/status` 与安装日志/容器日志采集 |
| 初始密码 | `/data/admin-initial-password` 权限 600；`center.sh read-password` 与容器内文件一致；安装输出/日志/`install-info.txt`/`install.env`/`center.sh` 输出无明文 |
| 启用签发挂载与验收参数 | `docker inspect` 确认 CA 私钥/证书只读挂载、`CONNECTOR_CA_*` 注入正确；`CONNECTOR_OFFLINE_AFTER=8s` 生效；`serve --config-check` 通过；中心镜像/容器无 Node/npm、无 `/app/web/dist` 与 `/app/src`、含 CA 证书，镜像默认用户 `10001:10001` 且 entrypoint 直连二进制 |
| 管理员与数据源账户 | 初始密码登录要求改密；改密后旧密码失效；创建 `alice` 与 `bob`（bob 改密并签发临时 PAT，用于 L2 申请实栈） |
| 连接器包入口/Windows 结构 | `install-connector.sh --help` 含 `--mcp-port`/`--trust-system-ca`/`--no-trust-system-ca`/`--reconfigure`/`--cli-dir`/`--force-cli`、无 Node/skills/旧二进制；包根两二进制 `--help`/`--version`（发布版本；agent 为 `feedstock-connector-agent <版本>`）与 `health --help`；Windows zip 两 `.exe`、转发链、安装/卸载脚本、托盘与编码；旧独立 MCP/旧 helper 资产不存在 |
| CA 指纹错误路径 | 直接/引导 `setup` 使用错误 CA 指纹：非零退出、诊断说明指纹不匹配、不写 `connector.json`/PAT、不在中心创建连接器、输出无秘密 |
| 独立包非交互安装 | 从包顶层 `install-connector.sh --non-interactive --cli-dir --no-trust-system-ca` 安装：默认 MCP 端口 = 连接器端口 + 1；`connector.json mcp_listen_port`、`install.env` 的 `MCP_PORT`/`SOURCE_*`/`CA_TRUST_STATE=skipped`；`connector.sh` 为薄包装、无旧 helper；安装输出含 MCP HTTP 地址、系统信任跳过与手工命令；布局/权限/全局 CLI 与 `feedstock-connector-agent`/指针/PATH、帮助/版本、证书链/SAN/EKU、owner=alice、签发审计、PAT 鉴权；`app/bin` 仅两二进制，CLI 目录无旧 agent 工具 |
| 状态与启停 | `status --json` 固定 8 字段；`info --json` 固定 9 字段（含 `mcp_url=http://127.0.0.1:<mcp_port>/mcp`）；无秘密；`restart` 换 pid 保留 data/；`logs`；`stop` 后 `online=false`；`start` 恢复；`online=unknown` 与 PAT 恢复 |
| `health` 与 MCP 端口占用 | `feedstock-connector health --config <data>/connector.json` 在运行/停止时返回 0/1；占用默认 MCP 端口后 `start` 失败：非零退出、诊断含本地 MCP 端口与绑定失败、pid 清理、HTTPS 端口不残留监听、不降级；释放端口后 `start` 恢复且 MCP 可 `initialize` |
| ingest 与检索 | 经宿主机 `feedstock-connector-agent --work-root <安装目录>/data validate|ingest --request ...` 在任意 cwd 提交 L1 夹具（宿主绝对 `local_disk_path`，项目标签含唯一 MCP 探针）：预检通过、`created`；中心 keyword 检索、详情 owner=alice/L1/hash/归属正确 |
| ticket 与直连下载 | `fetch-ticket` 返回票据；直连连接器 HTTPS 下载字节与夹具一致、SHA-256 与 `X-Feedstock-Content-Hash` 一致、响应头/CORS 正确 |
| 本地 MCP 端点（HTTP 回环） | `POST http://127.0.0.1:<mcp_port>/mcp`（无 CA）：`initialize` 与 `spec/mcp/server.json` 深度一致（强调 feedstock 数据接入、含 guide/root/agent CLI、无自身凭据/旧下载命令）；`tools/list` 与 `spec/mcp/tools.json` 深度一致（5 工具：3 中心 + 只读 `feedstock_get_ingest_guide`/`feedstock_get_ingest_work_root`，无下载工具/治理写工具）；`feedstock_get_ingest_guide` 返回原始 Markdown（无 `structuredContent`，与 `feedstock-connector-agent guide` 一致、无自身凭据）；`feedstock_get_ingest_work_root` 返回宿主 `data_dir`（`{"work_root":"..."}` + 同对象 `structuredContent`，无 `schema_version`/`request_id`，不返回 `/data`）；本地工具不调用中心、仍要求 PAT 与 loopback/Host/Origin；`ping`/通知 202；协议版本/`400 -32602`；无/非 Bearer/错 PAT `401` + `WWW-Authenticate`；任意 `Origin`、`/mcp/`；`GET`/`DELETE`/`OPTIONS` `405` + `Allow: POST`；`406`/`415`；非法 JSON `-32700`；未知下载工具/未知参数；无 CORS/无会话头；**Host 白名单**（`127.0.0.1`/`localhost`/`LOCALHOST`/`[::1]:<port>` 允许；存在但其他主机、其他端口、缺端口 → `403`；HTTP/1.1 缺失/重复 Host 等畸形请求由 Go HTTP 服务器协议层 `400` 拒绝，可能无 problem body）；**MCP 端口仅 POST `/mcp`**（`/health`、`/v1/projects/ingest`、`/v1/files/content`、`/`、`/mcp/`、`/MCP` → `404`）；**旧 HTTPS `/mcp`** POST/GET → `404 resource.not_found`；**仅回环监听**（`ss` 只显示 `127.0.0.1:<mcp_port>`，非 loopback 地址 TCP 不可连接） |
| MCP 五工具（真实中心） | 3 个中心工具搜索/详情/申请成功与错误映射、溯源字段、`request_id` 关联、无下载工具；2 个本地只读工具指南/工作根结果与工作根解析（不调用中心）；连接器日志仅安全元数据，不含 PAT/凭据/q/tags/purpose/请求体/原文/指南正文/工作根路径 |
| agent `download`（独立包） | `feedstock-connector-agent --work-root <安装目录>/data download ...`：`--json` 精确六字段、宿主绝对目标、父目录自动创建、字节/SHA-256/0600/无临时文件；已存在无 `--force` 失败；`--force`；人读摘要；目标为目录；错误 `file_id`；连接器停止退出 1 + 提示；下载后 MCP/检索可用；实例/PAT 错误退出 2 且不输出路径/凭据 |
| PAT 缺失与轮换 | 移走 PAT：`/mcp` `503`，`mcp config` 退出 2 并提示 setup、agent CLI `ingest`/`download` 退出 2 并提示当前实例不可用（不输出路径/凭据；`validate` 只读预检不读取 PAT，仍可离线使用）；本地轮换 PAT 后旧 PAT `401`、新 PAT 可 `initialize`；恢复后正常且 `online` 恢复 |
| 同目录升级 | 预置旧 `skills/`、`data/skills/`、`data/.download-tmp`、旧 helper 与可确认归属的旧 agent 工具残留；未传 `--mcp-port` 重跑安装器：`data/`/身份/`INSTALLED_AT` 保留，旧 skills/旧 helper/旧 agent 工具残留清理，全局 CLI/agent CLI/指针保持，服务重启，**默认 MCP 端口与 `connector.json mcp_listen_port` 保留**，MCP 恢复；`--trust-system-ca` 在 fake root/fake sudo/fake EUID 下失败：输出“系统信任: 未安装”与手工命令、不误报已安装、fake root 无锚文件、`CA_TRUST_STATE=not_installed`，升级仍成功 |
| 第二实例（显式 MCP 端口）/L2 申请/实例选择 | B 显式 `--mcp-port`（不同于 HTTP `listen_port` 与默认 +1）；默认自动检查系统信任，fake root 已信任 → 输出已信任/无需安装、`CA_TRUST_STATE=trusted`，不写宿主信任；B `MCP_PORT`/`mcp_listen_port`/MCP 地址正确；B 在自定义端口 HTTP `initialize`/5 工具/`feedstock_get_ingest_work_root` 返回 B 的宿主数据目录，B 旧 HTTPS `/mcp` `404`，A 同时可用；bob L2 项目经 A 的 MCP 搜索/详情/申请 `fetch_raw` pending + 审计/待办；A/B 各自 `--work-root` 的 agent CLI 互不串扰；`--home` > 环境变量 > 当前指针、`use` 校验/更新仍用于全局 CLI/`mcp config`/`ca` |
| `mcp config` | `--client`/`--json` 的 URL 均为 `http://127.0.0.1:<mcp_port>/mcp`（A 默认端口、B 自定义端口）；`--client` 仅 `mcpServers` + `url`/`headers`，无 CA/`type`，且用其 url/headers 直接驱动 `/mcp` 的 `initialize`/`tools/list`/`search`/`get_project`；`--json` 9 字段/顺序、`ca_file`/`ca_fingerprint` 保留、`data_dir`/`download_command`（`feedstock-connector-agent --work-root <data> download ...`）/`mcpServers`/instructions（HTTP 回环/无需 CA/`ca trust`/容器 `/data`）；`--home`/环境变量/指针选择与不改指针；人读含 MCP 地址/端口/Host 白名单/明文 HTTP 回环无需 CA/CA 字段/`ca trust`/敏感提示；停止时离线可用；未安装/未 setup 退出 2 且 stdout 空；**缺 `mcp_listen_port` 的旧配置按 `listen_port + 1` 推导**；非法/等于 `listen_port`/越界/`listen_port=65535` 退出 2 且 stdout 空；`mcp config` 属运维配置面可含 PAT/CA，与 MCP 工具结果区分 |
| CLI `ca` | 连接器停止时 `ca download`：默认当前目录 `feedstock-deployment-ca.crt`、`--out` 嵌套自动建目录、已存在退出 1 + `--force`、`--force --json`、四字段/指纹/来源 `instance`/字节数、拒绝覆盖实例 `secrets/ca.crt`、只落文件（不改实例 CA/`install.env`/系统信任锚）；本地 CA 缺失时经中心 `/api/v1/ca` 获取（`source=center`，实例 CA 校验 TLS，不重建实例 CA）；`ca trust`：非 TTY 未 `--yes` 退出 2 + `--yes` 提示；fake root/fake sudo/EUID 下 `--yes` 失败退出 1 + `manual_command` + `CA_TRUST_STATE=not_installed`；fake root 已信任 `--json`/人读均 `already_trusted` 且不询问不修改；`--home` 未配置实例退出 2；帮助/`ca status` 未知子命令；恢复 A 后 MCP 可用 |
| 卸载 | 非交互未 `--yes` 退出 2；指针指向 B 时卸载 A：保留 data/、全局 CLI、`feedstock-connector-agent`、指针，释放 A 的 HTTPS 与默认 MCP 端口；卸载 B `--purge-data --yes`：删除数据/安装目录/CLI/agent CLI/指针，释放 B 的 HTTPS 与自定义 MCP 端口，不删除 A 保留的数据；升级阶段预置的旧 agent 工具/`skills`/旧 helper 残留已清理，卸载不移除旧命令入口 |
| 中心同目录重跑（禁用签发） | fake root（含部署 CA）已信任：重跑输出 `系统信任: 已信任`，`CA_TRUST_STATE=trusted`、`CA_TRUST_STORE=系统信任库`（不写宿主信任）；持久化数据/初始密码/管理员/alice/连接器/项目/CA 保留 |
| 禁用签发行为 | `/api/v1/ca` 仍 200；CA-only 覆盖生成；容器内无 CA 私钥；签发接口 `503 connector.certificate_unavailable`；`install-info.txt`/`center.sh info` 反映未启用 |
| 组织 CA 切换（`org-ca`） | 独立生成组织 CA；`--tls-mode org-ca --ca-cert --ca-key --issuance off` + `CENTER_INSTALL_TRUST_CA=0`：输出信任跳过（真正跳过检查）、`CA_TRUST_STATE=skipped`、`CA_TRUST_STORE` 为目标锚文件；CA 指纹/内容切换；中心证书由组织 CA 签发；`/ca` 返回组织 CA；数据保留；CA 私钥不挂载；签发 503 |
| 敏感扫描 | 先运行扫描器自检；再扫描安装器/setup/CLI/ingest/download/MCP/ca/升级/卸载输出、MCP 工具结果、安装日志、连接器日志、`install-info.txt`、`install.env`、`center.sh` 输出与 `connector.json`（例外：允许其自身 `fsc_` 连接器凭据）；已知秘密与兜底模式均须 0 命中；`mcp config` 输出按设计含 PAT，仅对其排除 PAT/`fspat_` 类别，且落盘捕获副本已脱敏（所有捕获/日志文件不得出现 PAT 明文或私钥标记） |

敏感扫描**不**扫描按设计必须包含秘密的文件：`center.env`、`app/tmp/certs/*.key`、连接器 `data/secrets/*`、`connector.json` 中的 `credential` 字段（已单独断言其不含 PAT/密码/私钥/原文标记）。`connector.json` 以外的输出/日志/信息文件不得出现任何连接器凭据。`mcp config` 的 JSON/人读输出按设计含连接器 PAT：内存输出用于契约断言，写入 `captures/` 的副本已替换为 `<redacted>`，且扫描时仅排除 PAT 类别，其余秘密仍须 0 命中。

## 验证矩阵：`e2e-offline-packages.sh`（容器离线包）

| 场景 | 验证内容 |
| --- | --- |
| 离线包 | 当前 `HEAD` 的中心/连接器离线包就绪；中心包含 `images/{center,embedding,db}.tar` 与 `manifest.env`、无 `src/`/`web/`/`go.mod`/`README.md`/Dockerfile（数据库镜像以稳定标签 `feedstock-postgres:pg16` 打包）；连接器包 11 文件（`install-connector.sh`、`connector.sh`、两二进制 `feedstock-connector`/`feedstock-connector-agent`、`docker/connector-compose.yaml`、`config.example.json`、`README.md`、`RELEASE-INFO`、`SHA256SUMS`、`images/{manifest.env,connector.tar}`），无 `skills/`/`scripts/`/`src/`/`docs/`/Node/旧 helper/旧二进制；相关源码/文档无未提交修改 |
| 中心安装 | 离线镜像安装（`--no-trust-system-ca`）：输出信任跳过、`CA_TRUST_STATE=skipped`、`IMAGE_SOURCE=package`、`CA_TRUST_STORE` 为目标锚文件；`center.env` 的 `DB_IMAGE` 与包清单一致；`db` 容器不发布宿主机端口；`/data` 挂载、验收参数 `CONNECTOR_OFFLINE_AFTER=8s`、初始管理员改密、创建 alice；中心镜像/容器无 Node/npm 与 `/app/web/dist`、`/app/src`，镜像默认用户 `10001:10001` 且 entrypoint 直连二进制；首页/嵌入 JS/SPA fallback 正常（Web 已嵌入） |
| 容器连接器安装 | 隔离 HOME/XDG/CLI、`--project-name` 独立 Compose 项目、`--mcp-port` 自定义 MCP 端口、`--no-trust-system-ca`；一次性容器以引导模式执行 `setup`，宿主侧输入文件参数先暂存到 `<data>/.setup-tmp/` 并改写为 `/data/...`（`--pat-output-file` 回写宿主；结束后清理）；`install.env` 含 `INSTALL_KIND=container`、`CONNECTOR_DATA_DIR`、`CONNECTOR_PORT`、`MCP_PORT=自定义端口`、`CA_TRUST_STATE=skipped`、`INSTALLED_AT`、`GLOBAL_CLI_PATH`；`connector.sh` 薄模板 0755、无 `connector-ca-trust.sh` 等旧 helper；`connector.json mcp_listen_port`；无 `skills/`/旧 agent 工具；全局 CLI 与 `feedstock-connector-agent`/指针/PATH；容器仅挂载 `/data`、entrypoint 为 Go 二进制、环境含 `FEEDSTOCK_CONNECTOR_WORK_ROOT=<安装目录>/data` |
| 全局 CLI 与在线三态 | 任意 cwd 通过 PATH 调用：帮助/版本/未知命令退出 2；`status --json` 8 字段、`info --json` 9 字段（`mcp_url` 为自定义端口）、`online` 三态；`restart` 重建容器保留 data/；`logs`；`stop` 后 `online=false` 且 data/ 保留；停止时 `mcp config --json` 仍输出且不启动容器；`start` 恢复；`health` 探测 |
| 本地 MCP 端点与 PAT 生命周期 | HTTP 回环 `http://127.0.0.1:<mcp_port>/mcp`：`initialize`/`tools/list` 与 `spec/mcp` 深度一致（5 工具、新 instructions 无自身凭据/旧命令）；指南原始 Markdown 与工作根最小包络（`work_root` 为宿主数据目录而非 `/data`，本地工具不调用中心）；认证/Origin/方法/媒体类型/协议版本、`/mcp/`、未知工具/参数；Host 白名单（允许；存在但其他主机/端口 → 403；缺失/重复等协议层畸形请求 → 400）；MCP 端口 `/health`、`/v1/*`、`/`、`/mcp/`、`/MCP` → 404；旧 HTTPS `/mcp` → 404；`ss` 仅 `127.0.0.1:<mcp_port>` 且 LAN TCP 不可连接；容器 `NetworkMode=host`、无额外端口映射、仍仅挂载 `/data`、`FEEDSTOCK_CONNECTOR_WORK_ROOT` 注入；宿主可直达 MCP HTTP；PAT 缺失 503 与轮换即时生效 |
| 容器 `ingest` 临时目录 | 经宿主机 `feedstock-connector-agent --work-root <安装目录>/data validate|ingest --request ...`：`validate` 不传工作根时 `/data` 仅给非阻断提示、传容器工作根时映射到宿主数据目录并核对 hash；坏 `/data` hash 预检失败退出 1 且不创建 `.ingest-tmp`（`ingest` 预检阻断不触达连接器由后端 E2E 覆盖）；`ingest` 将 `/data`、宿主绝对、相对、重名文件接入 `created`；原始请求不变；`.ingest-tmp` 清理、无 `storage/locks`；检索/详情命中；fetch-ticket 直连下载校验字节/SHA-256/响应头；常驻连接器仅挂载 `/data` |
| MCP 五工具（真实中心） | 搜索（q 探针 + `uniq_tag` + tags）/详情/申请错误映射、溯源字段；`request_access` 错误映射；指南/工作根本地工具（`work_root` 为宿主数据目录，补 `feedstock_get_ingest_guide`/`work_root` 最小包络与中心零调用）；容器日志仅安全元数据（不含指南正文/工作根路径） |
| 容器 `mcp config` | URL 为 `http://127.0.0.1:<mcp_port>/mcp`；`--client` 仅 `mcpServers`/`url`/`headers` 并直接驱动 `/mcp`；`--client` 与 `--json` 互斥；`--json` 9 字段、`mcpServers`、CA 字段保留（`ca_file` 映射宿主 `data/secrets/ca.crt`、指纹独立重算）、`data_dir`、`download_command`（`feedstock-connector-agent --work-root <data> download ...`）、instructions（含 MCP 5 工具、agent CLI 接入/下载、容器 `/data` 与 `feedstock_get_ingest_work_root`、`ca trust`）；`--home` 等价；人读含 MCP 地址/端口/Host 白名单/明文 HTTP 回环无需 CA/CA/`/data`/`ca trust`/PAT 敏感提示；停止时离线；未安装/未 setup 退出 2、stdout 空；PAT 缺失退出 2 |
| 容器 `download` | `feedstock-connector-agent --work-root <安装目录>/data download ...`：六字段、宿主绝对目标、父目录自动创建、字节/SHA-256/0600、无临时文件；宿主侧直接取数，不创建 `.download-tmp`、不启动一次性容器、不写 `data/`、仅挂载 `/data`、目标在宿主；已存在/`--force`/目录/错误文件/未运行/工作根不可用各分支；下载后 MCP/检索可用 |
| 容器宿主侧 `ca` | 连接器停止时执行：`ca download` 默认/`--out` 嵌套/已存在/`--force --json`/四字段/只落文件；本地 CA 缺失时经中心获取（`source=center`，实例 CA 校验 TLS，不重建实例 CA）；`ca trust` 非 TTY 退出 2、fake root/fake sudo 下 `--yes` 失败退出 1 + 手工命令 + `CA_TRUST_STATE=not_installed`、fake root 已信任 `--json`/人读 `already_trusted`；`--home` 未配置实例退出 2；帮助/`ca status`；全程不启动容器/不调用 Docker |
| 容器升级 | 预置旧 `skills/` 与 `data/skills/`（及旧 agent 工具残留）；未传 `--mcp-port`、`CONNECTOR_INSTALL_TRUST_CA=0` 重跑安装器：data/存储/`INSTALLED_AT` 保留、**自定义 MCP 端口保留**、`CA_TRUST_STATE=skipped`、输出 MCP 地址、旧 skills/旧 helper/旧 agent 工具残留清理、CLI/agent CLI/指针保持、容器运行且仅挂载 `/data`、工作根 env 保持、检索/详情/MCP 恢复 |
| 容器卸载/重装 | 非交互未 `--yes` 退出 2；指针指向其他实例时默认卸载保留 data/、CLI、指针并移除容器；从保留 data/ 重装（fake root 已信任 → `CA_TRUST_STATE=trusted`，保留自定义 MCP 端口）后 running/online、数据与检索保留、MCP 立即恢复；`--purge-data --yes` 删除数据/安装目录/CLI/指针，释放 HTTPS 与 MCP 端口 |
| 敏感扫描 | 安装/升级/重装/CLI/agent CLI（`guide`/`validate`/`ingest`/`download`）/MCP/ca/卸载输出、中心安装输出、安装信息、容器日志、`connector.json`（例外允许自身 `fsc_` 凭据）对已知秘密与兜底模式 0 命中；MCP 结果/指南/instructions 不含自身 PAT/CA/配置/secrets；`mcp config` 仅排除 PAT/`fspat_` 类别；`connector.json` 自身包含凭据且不含 PAT/私钥/原文标记 |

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
  - 当前 Go 两二进制 Windows 包的实机安装、CA 信任、接入与跨节点取数（2026-12-30 三设备验收针对 Node 内置运行时包）；旧 Node 安装同目录升级；
  - Windows 原生安装/升级/托盘启停/快捷方式与卸载注册项、PowerShell 5.1 中文显示、`-Start/-AutoStart/-NoAutoStart`、`-McpPort`/`MCP_PORT`；
  - Windows 全局 CLI helper/目标选择（`WindowsApps`/用户 PATH）、HKCU `Path` 更新、`-CliDir`/`-ForceCli` 冲突交互、指针 `icacls` ACL 与重解析点校验、卸载归属清理与自删除；
  - Windows 本地 HTTP `/mcp`（5 工具/工作根）、`mcp config`、agent CLI `guide`/`validate`/`ingest`/`download`、`ca download`/`ca trust` 原生运行；
  - Windows 证书存储/系统信任（`-TrustSystemCa`/`-NoTrustSystemCa`、CurrentUser/LocalMachine 根、`certutil`）；Linux 真实 root/免密 sudo 写入系统信任的成功路径（自动化以 fake root 覆盖已信任/失败/跳过与 fake sudo 失败）；
  - 真实业务语料检索验收（L5）；人工验收环境 `tmp/acceptance/feedstock-demo` 不随本验证自动更新。
- **MCP 仅回环监听**：独立包与容器 host 网络均由 `ss` 监听地址断言仅 `127.0.0.1:<mcp_port>`、非 loopback 地址 TCP 不可连接，并由连接器 Go 测试覆盖非 loopback 对端拒绝分类；`[::1]:<mcp_port>` 仅在 Host 白名单校验中作为客户端兼容允许，实际监听仍为 IPv4 回环。
- **`feedstock_request_access` pending 成功流程**：在 `e2e-installers` 用两个数据源账户（alice/bob）+ 两个连接器覆盖（L2 `fetch_raw` 申请 pending、审计/待办）；`e2e-offline-packages` 覆盖错误映射与工具成功（搜索/详情），不重复构建第二用户/连接器。审批/拒绝/撤销仍由中心 Go/后端 E2E 覆盖。
- **MCP 协议边界**：`2026-07-28` 无握手修订、SSE/会话、CORS、1 MiB 体上限与流式超限、PAT 文件不可读/非普通文件/含控制字符、`mcp.work_root_unavailable` 等边界由 `src/internal/connector/mcp` 的 Go 测试覆盖；实栈覆盖 Host 白名单、本地限制、鉴权、方法、媒体类型、协议版本、5 工具（含只读指南/工作根与最小包络）与日志脱敏。
- **CA 信任**：自动化用 fake root 验证已信任/未信任/`sudo -n` 失败/手工命令/真正跳过/状态字段，以及 `ca trust` 非 TTY/失败/已信任/未配置分支；中心安装器信任分支由 `test-center-ca-trust.sh` 单元测试覆盖；交互式 TTY 信任确认与 EOF 取消由 `tests/connector/test-*.sh` 伪 TTY 覆盖；真实主机 root 或免密 sudo 写入成功路径需人工补测。
- 不覆盖交互式 TTY 安装/setup（`tests/connector/test-*.sh` 用伪 TTY 覆盖部分交互分支）、浏览器信任、systemd/HA/断点续传、CRL/OCSP、备份恢复；非交互 setup 使用 `--ca-fingerprint` 从中心下载 CA 的主路径。
- 不覆盖组织 CA 无 CA 私钥时的预签中心证书路径（由中心安装器验证覆盖）；本脚本的组织 CA 场景为“组织 CA 证书 + 私钥 + 关闭签发”。
- 验收栈将中心 `CONNECTOR_OFFLINE_AFTER` 覆盖为 `8s`、连接器心跳设为 `2000ms`，用于在合理时间内验证 `online=false` 与 `online=true`；产品默认离线阈值仍为 60s。`online` 三态在未连接中心/fake center 场景另由连接器 Go 测试与安装器 fake 中心测试覆盖。
- 容器 `ingest` 的 `.ingest-tmp` 复制/改写/清理由实栈通过目录状态、请求不变性与挂载列表验证；`download` 不创建任务目录，由宿主机 agent CLI 直接写目标并校验字节/哈希。
- 不修改产品实现；验证发现缺陷时在 issue 记录复现与证据，由实现修复并补充回归测试，不用脚本绕过或放宽断言。
- 首次运行耗时取决于 Docker 镜像构建缓存与 Go 工具链/模块缓存；重复运行复用本地镜像与连接器包。

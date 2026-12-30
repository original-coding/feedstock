# feedstock 当前验收记录

> 验收日期：2026-12-24（连接器 MCP 独立 HTTP 回环端口、部署 CA 系统信任与 CLI `ca download`/`ca trust`、实栈 E2E 与全量门禁、代码评审修复；Asia/Shanghai，11:20–13:10）
> 验收基线：实现、测试与文档提交 `1aa9f0e`（代码评审修复；基于 `integration/mcp-http-ca-trust@2f021d6`，已含 M01–M03）；后续仅验收记录与题单文字补充，不改变连接器/中心包输入路径、测试行为与业务权限、审批或检索规则
> 自动化验收环境：Linux 本机（Docker 29.7.2 / Docker Compose v5.5.0 / OpenSSL 3.0.2）；全量 E2E 按设计重置并重建开发栈 `feedstock`（8443）；人工验收环境 `feedstock-demo`（8543）未更新；部署/安装器/离线包验证使用独立临时项目、端口与工作目录并自清理
> 人工验收环境：项目 `tmp/acceptance/feedstock-demo`（https://localhost:8543），本轮未创建或更新
> 验收对象：连接器同进程的独立 HTTP 回环 MCP（`POST http://127.0.0.1:<mcp_port>/mcp`，仅回环 IPv4、Host 白名单、连接器 PAT、三工具、无下载工具、不代理原文；旧 HTTPS `/mcp` 移除）、`mcp_listen_port` 默认/自定义/冲突/升级保留、`mcp config`（HTTP URL；`--client` 无 CA/`type`；`--json` CA 字段保留）、`info --json` 的 `mcp_url`（`status --json` 仍 8 字段）、部署 CA 系统信任默认处理/真正跳过/EOF 取消（`--no-trust-system-ca`/`--no-install-system-ca`/`--trust-system-ca`/`CENTER_INSTALL_TRUST_CA`/`CONNECTOR_INSTALL_TRUST_CA`/`-NoTrustSystemCa`）、宿主侧 CLI `ca download`/`ca trust` 与中心获取稳定路径 `<data>/deployment-ca.crt`、`install.env` 统一字段 `CA_TRUST_STATE`/`CA_TRUST_STORE`、Linux 交互式升级默认 MCP 端口、Windows 安装器 `-ListenPort`/`-McpPort` 与端口预检/回读校准、演示双连接器显式 MCP 端口（9445/9446、9545/9546）、Linux 独立包/容器离线包/Windows 包清单与安装器、`download`、容器 `ingest` 任务临时目录、SKILL 独立包、中心安装器与部署 CA/签发流程回归
> 结论：**本轮分项与全量门禁全部通过（退出码均为 0）**，含 `bash scripts/e2e.sh --with-gates` 全绿（270s）。代码评审修复项已逐项补齐测试/文档并验证：自动化测试通过默认 fake root、宿主信任命令守卫与 fake 命令断言不改写宿主信任；显式跳过真正跳过检查/安装；EOF 不按默认是安装；`ca trust` 中心获取路径在退出后可用；Windows 安装器端口显式传递/回读/预检；`install.env` 信任字段跨平台统一；中心安装器信任分支新增隔离单测。MCP 仅为连接器主机本地的同主机能力；不提供独立 MCP 进程、stdio、共享 HTTP 多用户部署或远端 MCP/远端文件系统/远端下载交付，这些不属于当前设计，也不列为待办。Windows 原生实机的其余人工验收项、Linux 真实 root/免密 sudo 的系统信任写入成功路径、L5 真实业务语料检索验收、NAT 等仍未完成；2026-12-30 三设备全流程补充验收见第 0 节；语义召回冻结门禁/公开集评测本轮未重跑（见第 1.3 节与第 3 节）。

## 0. 2026-12-30 三设备全流程验收

- **环境**：3 台设备——1 台 Linux 部署中心，2 台 Windows 分别部署数据接入节点与数据获取节点。
- **结果**：三台设备完成部署与联通；实际数据链路经 TLS 加密；连接器证书由部署 CA 签发并完成信任校验。
- **覆盖**：中心安装与运行、两个 Windows 连接器节点的安装/首次 setup/CA 信任、连接器证书签发、跨设备数据接入、数据获取节点取数。
- **结论**：跨设备真实多机主链路、Windows 实机主流程（安装、CA 信任、接入、取数）与 TLS 加密数据链路验收通过。
- **未在此次记录中逐项确认**：NAT/防火墙/DNS 复杂网络穿越、Windows 托盘、全局 CLI PATH/指针 ACL、卸载/多实例、本地 `/mcp`/`mcp config`/`ca` 命令、真实 root/免密 sudo 自动写入系统信任、反向代理/TLS 终止、CRL/OCSP、CA 轮换、systemd/Windows Service。

## 1. 本轮结果

| 门禁 / 专项 | 命令 | 退出码 / 耗时 | 结果摘要 |
| --- | --- | --- | --- |
| 连接器单元/集成测试 | `cd src/connector && npm test` | 0 / 约 8s | 274 tests / 274 pass，0 fail、0 skipped（新增 `--no-install-system-ca` 真正跳过/已信任也不检查断言；含 HTTP MCP 端口/认证/协议/三工具、setup 系统信任与客户端 EOF 取消、`mcp config`、`download` 与包内容校验；端口分配加固后重复运行及 `e2e.sh` 内 contract-check 均通过） |
| 连接器类型检查 | `cd src/connector && npm run typecheck` | 0 / 1s | 通过 |
| 连接器 shell 测试（总入口） | `bash scripts/e2e-installers.sh` 首先运行 8 个脚本 | 0 / 约 80s | 8 个脚本全部通过（新增 `test-center-ca-trust.sh`）；分项断言数见下 |
| 系统信任辅助库 | `bash tests/connector/test-ca-trust.sh` | 0 / 1s | 通过 86 / 失败 0（五发行版识别、已信任/未信任/锚文件回退、root/`sudo -n`/交互 sudo/无权限/更新失败/复检失败、`ca_trust_apply_host` 已信任/非交互/交互默认回车/回答 n/EOF 取消/真正跳过、`install.env` 状态；fake root/PATH） |
| 中心安装器信任分支 | `bash tests/connector/test-center-ca-trust.sh` | 0 / 1s | 通过 72 / 失败 0（提取 `install-center.sh` 信任函数 + fake root/PATH：`--trust-system-ca` 非 root `sudo -n` 成功/失败/无权限、root 直装、交互默认回车/拒绝/EOF、`--no-trust-system-ca` 不调用 openssl/sudo、CA 缺失、`CA_TRUST_STATE`/`CA_TRUST_STORE` 映射） |
| 实例控制入口 | `bash tests/connector/test-control-entry.sh` | 0 / 27s | 1043 passed，0 failed（`mcp config` HTTP URL/`mcp_listen_port` 推导/非法退出 2、`ca download`/`ca trust` 宿主侧与 fake root 已信任/失败/非 TTY/伪 TTY、中心获取稳定 `deployment-ca.crt` 且失败/非 TTY 手工命令退出后可用、EOF 取消、容器不调用 Docker；`info` 的 `mcp_url`；宿主信任命令守卫零命中） |
| 全局 CLI | `bash tests/connector/test-global-cli.sh` | 0 / 8s | pass: 858，fail: 0（`ca` 帮助/校验/转发/`--json`/`--home`、`mcp config --client` 转发、`--client` 与 `--json` 互斥；Windows 静态） |
| 容器安装器/控制入口/任务临时目录 | `bash tests/connector/test-container-install.sh` | 0 / 11s | pass: 635，fail: 0（`--mcp-port`/`MCP_PORT`/升级保留、旧实例占用默认端口时交互式升级不误报且首次安装冲突重输、宿主信任默认/真正跳过/已信任/安装/失败/映射/互斥、`mcp config`、`download`、`ingest` 任务目录；宿主信任命令守卫零命中） |
| 独立包安装器 | `bash tests/connector/test-standalone-install.sh` | 0 / 27s | pass: 509，fail: 0（含从保留 `data/` 重装沿用 `connector.json` 的 MCP 端口、旧服务占用默认端口时交互式升级不误报、首次安装冲突重输、宿主信任、`--mcp-port`、升级/重配置、`mcp config`/`download`；宿主信任命令守卫零命中） |
| Windows 模板/安装器/卸载器静态检查 | `bash tests/connector/test-windows-files.sh` | 0 / 1s | 135 passed，0 failed（C0 控制字符禁令与帮助示例；`-ListenPort`/`-McpPort`、两端口回读校准/占用预检、`CA_TRUST_STATE`/`CA_TRUST_STORE` 统一字段、真正跳过、`ca trust` 更新 `install.env` 与稳定 `deployment-ca.crt`、EOF 取消；CurrentUser/LocalMachine 根、`certutil`、无旧独立 MCP、无秘密/PEM 字面量） |
| SKILL 独立包校验 | `bash tests/connector/test-skill-package.sh` | 0 / 2s | 全部通过（仅治理包、9 文件、CLI-only、停止条件、`--format tar.gz`） |
| SKILL 打包 | `bash scripts/package-skills.sh` | 0 / <1s | 仅 `feedstock-data-governance.zip`；9 文件、53,080 字节、sha256 `24a3ae2b3fb7c272a73292de601a2ff6fcad20fa9b1468ce105ca48d57289f21` |
| 连接器包构建与校验 | `bash scripts/package-connector.sh`（另在 `e2e.sh` 内以 `--smoke` 重建最终产物） | 0 / 约 25s（`e2e.sh` 内 25s） | `verify: PASS`（Linux full-smoke + Windows 结构/哈希/条目/C0 控制字符与字段断言；Windows 原生 SKIPPED）；最终产物见 1.1；`smoke: ok`、`connector_online: true`、`cli_ingest_status: unchanged` |
| 容器离线包构建 | `bash scripts/package-connector-container.sh --rebuild` | 0 / 约 30s（`e2e-offline-packages.sh --rebuild` 再构建最终包） | 镜像 `feedstock-connector:1aa9f0ed2` 与离线包；顶层 5 脚本 + Compose + 3 文档 + `RELEASE-INFO` + `images/{manifest.env,connector.tar}`（12 文件）；最终包见 1.1 |
| 部署安装器端到端（默认） | `bash scripts/e2e-installers.sh` | 0 / 164s（验证 81.8s） | 29/29 用例通过（含 8 个连接器测试）；MCP HTTP 回环（Host 白名单/旧 HTTPS 404/MCP 端口其它路径 404/仅回环监听）、MCP 端口占用启动失败与恢复、三工具/L2 申请、`mcp config`（HTTP URL/`--client` 驱动 `/mcp`/`--json` CA 保留/旧配置推导）、`download`、`ca download`/`ca trust`（实例/中心、非 TTY 退出 2、fake root 已信任/失败退出 1+手工命令）、`--trust-system-ca` fake 失败不误报、中心/连接器 `CA_TRUST_STATE`/`CA_TRUST_STORE` 统一字段与真正跳过；敏感扫描 167 目标 / 16 条已知秘密 / 5 类兜底模式 → 0 命中（其中 `mcp config` 19 目标仅 PAT 例外，落盘捕获已脱敏）；无残留容器/网络/卷/镜像，9143/9644/9645 空闲；开发栈与人工验收栈保持健康；验证用连接器包 Linux sha256 `e683a4be…` / Windows `b2d4a692…`（commit `1aa9f0e`）与中心发布包 `4657bdbf…` |
| 离线包端到端 | `bash scripts/e2e-offline-packages.sh --rebuild` | 0 / 189s | 重建当前 HEAD 中心离线包与容器包；离线包校验、中心安装（`--no-trust-system-ca` 跳过）、容器连接器安装（自定义 `--mcp-port 9665`，跳过宿主信任）、在线三态、HTTP MCP（`ss` 仅 `127.0.0.1:9665`、LAN TCP 拒绝、旧 HTTPS `/mcp` 404、MCP 端口不提供 `/v1/*`/`/health`、Host 白名单）、PAT 缺失/轮换、`/data`+宿主绝对/相对+重名 `ingest`（`.ingest-tmp` 清理、无 `storage/locks`）、MCP 三工具、`mcp config`（HTTP URL、`--client` 驱动 `/mcp`、`--json` CA 映射/指纹、人读含 MCP 端口/Host 白名单/明文 HTTP 回环无需 CA/`ca trust`）、`download`（`.download-tmp` 清理）、宿主侧 `ca download`/`ca trust`（连接器停止时执行、实例/中心获取、fake root 已信任/失败、容器不启动）、升级保留自定义 MCP 端口、从保留 `data/` 重装沿用 MCP 端口与 fake root 已信任、卸载/清理全部通过；敏感扫描 85 目标（`mcp config` 12 目标仅 PAT 例外）/ 15 条已知秘密 / 5 类兜底模式 → 0 命中；无残留离线容器/网络/项目镜像，9153/9654/9665 空闲 |
| 全量 E2E + 门禁 | `bash scripts/e2e.sh --with-gates` | 0 / 270s | 全绿：reset 1s、dev-up 16s、后端 E2E 60/60（49s）、连接器包+smoke 25s、Web E2E 80s、日志扫描 0 命中、docs 检查 <1s、Go 测试 70s（临时 PG 55439）、contract-check 21s、embedding pytest 3s、web check 4s；结论“全绿”；重建最终连接器包（Linux `d0be6211…`、Windows `cd4c96d5…`，commit `1aa9f0e`） |
| 契约检查 | `bash scripts/contract-check.sh` | 0 / 21s | 契约测试、生成物无漂移/编译、跨语言快照向量全部通过（`e2e.sh` 内同项通过） |
| 文档检查 | `bash scripts/check-docs.sh` | 0 / <1s | OK（79 个 Markdown、794 条相对链接；README 87/120 行，AGENTS 102/180 行） |
| 差异检查 | `git -c core.whitespace=cr-at-eol diff --check` | 0 / — | 通过 |

最终 HEAD 复跑（验收记录/题单文字提交 `fdb2daf`，不改变包输入、测试行为或业务规则）：`bash scripts/e2e-installers.sh` 通过（8 个连接器脚本全部通过；29/29 用例，验证 75.3s；最终连接器包 Linux `d0be6211…` / Windows `cd4c96d5…` 与现场构建的中心发布包 `c1092816…`；敏感扫描 167 目标 / 16 条已知秘密 / 5 类兜底模式 → 0 命中；9143/9644/9645 空闲）；`bash scripts/check-docs.sh` OK、`cd src/connector && npm test` 274/274、`npm run typecheck` 通过、`git -c core.whitespace=cr-at-eol diff --check` 通过。

合并集成分支（`integration/mcp-http-ca-trust` 合并提交 `b54a88f`，代码与 `1aa9f0e` 一致）后复跑：`cd src/connector && npm test` 274/274、`npm run typecheck` 通过、`bash scripts/check-docs.sh` OK、`git -c core.whitespace=cr-at-eol diff --check` 通过；`bash scripts/e2e-installers.sh` 通过（8 个连接器脚本；29/29 用例，验证 74.9s；基于该提交重建的连接器包 Linux `dcba4ef6…` / Windows `78f0aaf8…` 与中心发布包 `30c2f5ec…`；敏感扫描 167 目标 / 16 条已知秘密 / 5 类兜底模式 → 0 命中；9143/9644/9645 空闲）。

`e2e-installers.sh` 另验证中心安装包安装、健康/证书/CA 指纹、`/api/v1/ca`、初始密码交付、启用/禁用签发、组织 CA 切换与重跑保留数据；`e2e-offline-packages.sh` 验证容器离线包的安装布局/权限、`install.env` 字段、全局 CLI/指针/PATH、`status`/`info --json` 与 `online` 三态、启停重启、升级保留 `data/` 与自定义 MCP 端口、旧 `skills/` 清理、非交互卸载拒绝、当前指针指向其他实例时保留 CLI/指针、`--purge-data --yes` 清理与从保留 `data/` 重装（含 MCP 恢复与 MCP 端口沿用）。全量 E2E 另覆盖重置开发栈、Compose 构建与健康、后端 1–12 项、连接器包冒烟、Web Playwright、日志敏感扫描、Go 中心/集成测试、契约与生成物/跨语言向量、embedding pytest 与 Web 检查。

### 1.1 本轮产物摘要

| 产物 | 大小 / 摘要 |
| --- | --- |
| 连接器 Linux 独立包 `tmp/connector-package/feedstock-connector-linux-x86_64.tar.gz` | 43 文件；44,148,836 字节；sha256 `d0be62114a47c14b2429f143177fb40204aadbab8fafe7bd36ea9e0a0285d872`；内置 Node v22.22.2；BUILD-INFO commit `1aa9f0e`（`e2e.sh` 内最终重建；同 commit、同输入的先前构建 `e683a4be…` 已用于 `e2e-installers.sh` 29/29 验证）；顶层 5 脚本含 `connector-ca-trust.sh` |
| 连接器 Windows 包 `tmp/connector-package/feedstock-connector-windows-x64.zip` | 50 文件；33,444,889 字节；sha256 `cd4c96d5db10be9c21574888a0fe08bc0e1769f3f568210ea3c20e64bf3b5afd`；仅结构/哈希/脚本与编码检查，原生执行未验证（`e2e-installers.sh` 使用同 commit 的 `b2d4a692…`，最终包由 `--smoke` 重建） |
| 中心发布包（历史基线，已由离线镜像包取代；`e2e-installers.sh` 现场构建） | commit `1aa9f0e`；sha256 `4657bdbf19143dac35e73c2229d11a832cce1d92375807548f8d020a0b8e0f44`；验证后工作目录清理，未保留副本 |
| 中心离线包 `tmp/center-package-offline/feedstock-center-1aa9f0ed2-linux-amd64.tar.gz` | 390,990,981 字节；sha256 `dbc0c01cf1c69ca637d93421d831ad2ed1f3e08a8808571710474b2a8b1b94fa`；`center_tar_sha256=a2dae240f19bebd08c9f753832999493a338baef160b997cc2c9a71f9a2a92bd`、`embedding_tar_sha256=deb31340c002482d8a7885e4bd1fc6b8899ae11d5d9f57275ac811dbcf545363`；`contents=install-files-and-images` |
| 连接器 Linux 容器离线包 `tmp/connector-container-package/feedstock-connector-1aa9f0ed2-linux-amd64.tar.gz` | 12 文件；70,665,022 字节；sha256 `322cd4266a746b28b43b31faa0aa671e719dc9b09ae2bb0a6f8d01b3a5f8a872`；`image_tar_sha256=7a4881bde623c4fc4de7f22f036b13d099a11860212a67dbaa3fae136a163a02`；`contents=installer-control-cli-and-image`；commit `1aa9f0e` |
| SKILL 独立包 `tmp/skill-packages/feedstock-data-governance.zip` | 9 文件；53,080 字节；sha256 `24a3ae2b3fb7c272a73292de601a2ff6fcad20fa9b1468ce105ca48d57289f21` |

> 连接器、容器、中心与 SKILL 包哈希随构建 commit、归档时间戳与文档内容变化；同一 commit 的重复构建也可能因 `BUILD-INFO` 构建时间不同而哈希不同。复跑后以 `tmp/connector-package/package-info.txt`、`tmp/connector-container-package/package-info.txt`、`tmp/center-package-offline/package-info.txt`、各包 `BUILD-INFO.json` 与 `scripts/package-skills.sh` 输出为准；本表为最终构建结果。

### 1.2 本轮验证覆盖（MCP HTTP 回环 / CA 信任与 CLI ca / E2E / 演示端口 / 评审修复）

- **MCP 独立 HTTP 回环端点**：
  - 运行时：连接器同进程监听 `127.0.0.1:<mcp_listen_port>`（默认 `listen_port + 1`；Linux 默认 9045，Windows 9046），仅明文 HTTP、仅 IPv4 回环、无 TLS/CA、不随 `listen_host` 改变、不新增容器端口映射；HTTPS 端口继续提供 `/v1/*`、浏览器下载与 CORS，旧 `/mcp` 移除并返回 `404 resource.not_found`；MCP 端口只提供 `POST /mcp`，`/health`、`/v1/*`、`/`、`/mcp/`、`/MCP` 一律 `404`。
  - 安全：所有 `/mcp` 请求（含 `initialize`/`tools/list`/通知/`ping`）要求连接器 PAT；直接对端必须回环；`Host` 白名单为 `127.0.0.1:<mcp_port>`、`localhost:<mcp_port>`、`[::1]:<mcp_port>`（大小写不敏感、端口精确；缺失/其他/重复 → `403 access.denied`）；任意 `Origin` → `403`；无 CORS；`X-Forwarded-*` 不信任；错误映射/顺序与 `spec/mcp/` 一致。
  - 实栈断言：`e2e-installers` 与 `e2e-offline-packages` 覆盖 `initialize`/`tools/list` 与 `spec/mcp` 深度一致、三工具真实中心调用、错误映射、`ping`/通知、协议版本、媒体类型、方法限制、Host 白名单、旧 HTTPS `/mcp` 404、MCP 端口其他路径 404；`ss` 监听仅 `127.0.0.1:<mcp_port>` 且非 loopback 地址 TCP 不可连接；容器 `NetworkMode=host`、无额外端口映射、宿主直达 MCP HTTP；MCP 端口占用时启动失败并输出 `local MCP HTTP`/`127.0.0.1:<port>`/`EADDRINUSE`/`no automatic fallback`，HTTPS 端口不残留监听，释放后可恢复；两实例（A 默认 9645、B 自定义端口）独立可用；`mcp config --client`/`--json` 使用 HTTP URL，`--client` 仅 `mcpServers`+`url`/`headers`（无 `type`/CA）并直接驱动 `/mcp`，`--json` 保留 `ca_file`/`ca_fingerprint` 供 CLI HTTPS 与手动信任；`info --json` 新增 `mcp_url`、`status --json` 保持 8 字段；缺 `mcp_listen_port` 的配置按 `listen_port + 1` 推导，非法/冲突/无法推导退出 2 且 stdout 为空；`--home` 多实例、离线、PAT 缺失/未 setup 退出 2。
  - 单元/端口边界：`mcp-http-port.test.ts`、`mcp-auth-local.test.ts`、`mcp-contract.test.ts`、`mcp-protocol.test.ts`、`mcp-tools.test.ts`、`mcp-center.test.ts` 覆盖默认/自定义端口、占用启动失败、Host 顺序、非 loopback 分类、1 MiB/超时/断连、无下载工具与脱敏。
- **部署 CA 系统信任与跳过**：
  - 中心 Linux 安装器、连接器容器/独立包安装器、Windows 安装器与直接 `setup` 默认检查系统信任：已信任不提示；未信任交互确认默认是；非交互尝试（root/`sudo -n`/当前用户或管理员本机）；失败/拒绝输出“未安装”+手工命令并继续；安装后复检；不修改浏览器 NSS。支持 `--trust-system-ca`/`--no-trust-system-ca`、`CENTER_INSTALL_TRUST_CA`、`CONNECTOR_INSTALL_TRUST_CA`、`--install-system-ca`/`--no-install-system-ca` 与 `--` 映射。
  - 实栈断言：中心主安装 `--no-trust-system-ca` 输出跳过/手工命令，`CA_TRUST_STATE=skipped`、`CA_TRUST_STORE` 为目标锚文件、无旧信任字段；连接器 A 安装跳过（`CA_TRUST_STATE=skipped`）；中心重跑使用 fake root（含部署 CA）验证已信任：输出 `系统信任: 已信任`、`CA_TRUST_STATE=trusted`、`CA_TRUST_STORE=系统信任库`；组织 CA 切换用 `CENTER_INSTALL_TRUST_CA=0` 验证真正跳过（`CA_TRUST_STATE=skipped`、`CA_TRUST_STORE` 为目标锚文件）；连接器 B 用 fake root 已信任验证默认自动路径（已信任不提示不安装，`CA_TRUST_STATE=trusted`）；升级 A 用 `--trust-system-ca` + fake root/fake sudo/EUID 验证失败不误报：输出“系统信任: 未安装”+手工命令、`CA_TRUST_STATE=not_installed`、fake root 无锚文件、升级仍成功；容器离线包安装 `--no-trust-system-ca`、升级 `CONNECTOR_INSTALL_TRUST_CA=0`、重装 fake root 已信任。全程不读写真实 `/etc`/`/usr`/系统证书存储。
  - setup 单测（`setup-system-trust.test.ts`、`setup-helpers.test.ts`）覆盖发行版识别、bundle/锚文件回退、交互默认是/回答 n、非交互 `sudo -n`、拒绝/失败继续、`--install-system-ca`/`--no-install-system-ca`、Windows CurrentUser/LocalMachine 与 `certutil`、状态与摘要。
- **CLI `ca download` / `ca trust`**：
  - 实栈（独立包与容器宿主侧）：连接器停止时可用且不启动容器；`ca download` 默认当前目录 `feedstock-deployment-ca.crt`、`--out` 嵌套自动建目录、已存在退出 1 + `--force`、拒绝覆盖实例 `secrets/ca.crt`、`--json` 四字段（`ca_file`/`sha256`/`source`/`bytes`）、本地 CA 优先与缺失时经中心 `GET /api/v1/ca` 获取（实例 CA 校验 TLS、`source=center`、不重建实例 CA）、只落文件不改实例 CA/`install.env`/系统信任；`ca trust` 非 TTY 未 `--yes` 退出 2 且不等待输入、fake root/fake sudo 下 `--yes` 失败退出 1 + 非空 `manual_command`、fake root 已信任 `--json`/人读 `already_trusted` 不询问不修改、`--home` 未配置实例退出 2、`ca --help`/`help ca`/子命令帮助、无 `ca status`（未知子命令退出 2）、退出码与 JSON 字段符合 `docs/connector-setup.md` 第 5.5 节；不打印 PAT/凭据/私钥/证书内容。
  - 容器形态由宿主控制入口执行（不调用 Docker/不进入容器）；`ca trust` 成功后 `install.env` 记录 `CA_TRUST_STATE`/`CA_TRUST_STORE`。
- **演示双连接器 MCP 端口**：`scripts/seed-demo.py` 为两个连接器显式写 `mcp_listen_port`（开发 9445/9446，独立演示 9545/9546），并校验 MCP 端口互不相同且不同于中心/连接器 HTTPS 端口；`scripts/dev-up.sh` 写入 `DEMO_CONNECTOR_MCP_PORTS`，`scripts/demo.sh` 新增 `--connector-mcp-ports`、默认 9545/9546、端口占用与保留端口校验（开发 MCP 9445/9446 禁止）、`deploy.env`/manifest/`DEPLOY-INFO`/帮助/状态输出；`scripts/demo-up.sh` 输出与注释同步；`docs/demo.md`、`docs/demo-deploy.md`、`docs/deployment.md`、`docs/connector-setup.md`、`AGENTS.md` 口径同步；演示连接器不再因默认 `listen_port + 1` 与第二个连接器 HTTPS 端口冲突。
- **非 MCP 接口与既有回归**：`/v1/projects/ingest`、`/v1/files/content`、浏览器 Web 下载与 CORS、CLI `ingest`/`download`、MCP 三工具、升级/卸载、SKILL 包与中心安装器/禁用签发/组织 CA 切换均保持通过；后端 E2E 60/60、Web Playwright、日志扫描 0 命中、Go 测试、契约与生成物、embedding pytest、Web 检查全绿。
- **产品小修复（M03 记录）**：从保留 `data/` 重装（默认卸载移除 `install.env` 但保留 `data/connector.json`）时，容器/独立包安装器在未传 `--mcp-port` 时沿用 `connector.json` 已保存的 MCP 端口，避免静默回落到 `listen_port + 1`；已补充 `tests/connector/test-standalone-install.sh` 断言与离线包实栈重装断言，并在 `scripts/install-connector.sh`/`scripts/install-connector-standalone.sh` 最小修复。
- **测试端口分配加固（M03 记录）**：`src/connector/test/helpers/stack.ts` 的 `getFreePort` 改为按测试进程分配互不重叠的端口段并同时校验端口与 `+1`（默认 MCP 端口）可绑定；`tests/connector/test-standalone-install.sh`、`test-control-entry.sh` 的 `free_port` 同样校验 `+1..+4` 空闲并持久化序号，避免并行/相邻端口与默认 MCP 端口冲突造成的偶发失败；加固后 `npm test` 连续 3 次 273/273、`e2e.sh` 内 contract-check 与全部 7 个连接器 shell 测试通过。
- **包与文档**：Linux 独立包顶层 5 文件（新增 `connector-ca-trust.sh`）、容器包 12 文件清单（含 helper 与 `package-info`）、Windows 包 50 文件静态/模板检查；`e2e-installers.sh` 纳入 8 个连接器测试（含 `test-ca-trust.sh` 与 `test-center-ca-trust.sh`）、包复用输入加入 helper；`tests/deploy/README.md`、`tests/connector/README.md`、`docs/demo*.md`、`docs/deployment.md`、`docs/connector*.md`、`docs/center-install.md`、`docs/windows-connector-acceptance.md`、`docs/current.md`、`AGENTS.md` 同步；`scripts/check-docs.sh` 通过。
- **代码评审修复（M04）**：
  - 自动化测试安全：`setup-ingest-cli.test.ts` 与非交互 setup 测试显式传 `--no-install-system-ca` 并断言“已跳过/未检查”；`verify-package.ts` 的 setup 生命周期显式跳过并指向隔离 fake root、安装器生命周期传 `--no-trust-system-ca` 并断言 `CA_TRUST_STATE=skipped`；`test-control-entry.sh`/`test-container-install.sh`/`test-standalone-install.sh` 默认空 fake root 并把 `sudo`/`install`/`update-ca-*`/`trust`/`certutil` 守卫放入 PATH，末尾断言守卫日志为空；`tests/deploy` 直接 `setup` 补充 `--no-install-system-ca`。全程不读写真实 `/etc`/`/usr` 或系统证书存储。
  - Windows 帮助控制字符：`connector.ps1` 的 `ca download --out .\feedstock-deployment-ca.crt` 示例修复；`test-windows-files.sh` 对全部 Windows 脚本增加 TAB/CR/LF 之外 C0 控制字符禁令并断言帮助示例；`verify-package.ts` 打包校验同样检查 C0 控制字符。
  - `ca trust` 手工命令稳定路径：Linux 控制入口与 Windows `ca trust` 从中心获取 CA 时保存稳定副本到 `<data>/deployment-ca.crt`（不覆盖 `secrets/ca.crt`），失败/拒绝/非 TTY/EOF 的 `manual_command` 与 `--json` 的 `ca_file` 指向该路径，进程退出后仍可用；`test-control-entry.sh` 覆盖退出后文件存在、无临时目录引用与重试可安装；Windows 静态断言覆盖 `Get-InstanceCa -PersistCenter`。
  - EOF 语义：`connector-ca-trust.sh` `ca_trust_apply_host`、控制入口 `ca trust`、中心安装器、Windows 安装器与 `ca trust` 均区分空回车（默认是）与 EOF/读取失败（取消/跳过并报告）；setup 交互输入 EOF 也按取消退出 2。`test-ca-trust.sh`、`test-center-ca-trust.sh`、`test-control-entry.sh` 用 `/dev/null` 或伪 TTY Ctrl-D 覆盖，`test-windows-files.sh` 静态断言。
  - Linux 交互升级端口：容器/独立包安装器在已有安装升级时识别本实例占用的默认/已保存 MCP 端口，直接确认不误报；首次安装真实占用仍提示重输。`test-container-install.sh` 与 `test-standalone-install.sh` 以真实占用监听/运行中旧服务 + 伪 TTY 覆盖两类场景。
  - Windows 安装器端口：新增 `-ListenPort`，显式向 setup 传 `--listen-port`/`--mcp-port`，setup 后回读 `connector.json` 校准 `CONNECTOR_PORT`/`MCP_PORT`/`install.env`；安装前预检两端口范围/不等/可用，交互冲突重输；`-SetupArgs` 中 `--listen-port`/`--mcp-port` 由安装器管理并拒绝；`test-windows-files.sh`、`verify-package.ts` 静态断言（Windows 原生仍人工）。
  - 显式跳过语义：setup、Linux 容器/独立包、中心安装器、Windows 安装器/`ca trust` 在 `--no-install-system-ca`/`--no-trust-system-ca`/`CENTER_INSTALL_TRUST_CA=0`/`CONNECTOR_INSTALL_TRUST_CA=0`/`-NoTrustSystemCa` 下真正跳过检查与安装（不读系统 bundle/证书存储），输出“已跳过/未检查”，记录 `CA_TRUST_STATE=skipped`，不误报已信任/已安装，仍给出手工命令；已受信任根上跳过也不输出已信任（`setup-system-trust.test.ts`、`test-ca-trust.sh`、`test-center-ca-trust.sh`）。
  - `install.env` 信任字段统一：Linux/中心/Windows 安装器与 Linux/Windows `ca trust` 统一写 `CA_TRUST_STATE`（`trusted|installed|skipped|missing|declined|not_installed`）与 `CA_TRUST_STORE`（实际/目标信任库或锚文件路径）；不再写 `CA_TRUST_INSTALLED`/`CA_TRUST_FILE`；Windows `ca trust` 更新 `install.env`（`Update-InstallEnvTrust`）；`verify-package.ts`、`test-windows-files.sh`、`test-center-ca-trust.sh` 与部署实栈断言同步。
  - 中心安装器信任分支：`install-center.sh` 增加显式测试接缝标记，`tests/connector/test-center-ca-trust.sh` 以 fake root/PATH 覆盖 `--trust-system-ca` 成功/失败/无权限、root 直装、交互默认回车/拒绝/EOF 与真正跳过；实栈继续覆盖跳过/fake root 已信任/组织 CA `CENTER_INSTALL_TRUST_CA=0`。
  - `info --json` 的 `mcp_url`：保留并在 `spec.md` §2.1/§5、`docs/connector*.md`、`docs/deployment.md`、`docs/windows-connector-acceptance.md` 明确 `info --json` 9 字段（含 `mcp_url`）、`status --json` 仍 8 字段；`instance-status.test.ts`/`test-control-entry.sh`/`test-container-install.sh`/部署实栈覆盖。
  - 命名与重复：`ca_trust_root` 重命名为 `ca_trust_fs_root`；Linux helper/中心/TS 信任实现与 Windows 信任函数、端口推导保留各自实现，理由为中心安装器为单文件发布包且锚文件名/发行版目标独立、TS 运行时与 bash 安装器执行环境不同、Windows 安装器与控制入口为独立脚本且需离线自包含；重复语义由 helper 单测、中心信任单测、setup 单测与 Windows 静态契约分别覆盖，不引入新依赖。

### 1.3 本轮未重跑的分项

- 语义召回：冻结门禁、公开集评测（Ecom）与 embedding 评测脚本未在本轮重跑（embedding pytest 已在全量 E2E 中运行）；连接器与业务检索规则本轮未改，既有基线结论继续保留。
- 既有手工初步验收（2026-12-18）见第 5 节；本轮未重建或更新人工验收环境。
- 未在真实 Windows 主机执行安装/升级/托盘/全局 CLI PATH/指针 ACL/卸载、本地 HTTP `/mcp`/`mcp config`/`download`/`ca download`/`ca trust` 与证书存储等原生流程；相关项见第 3 节与人工验收清单。

## 2. 当前验收范围

- 账号、登录、强制改密、个人访问令牌、用户组与访问控制。
- 连接器申请、凭据、状态上报、离线判定与取数。
- 项目快照接入、幂等、失败回滚、原子切换、密级与可见性规则；serve 进程内项目锁（同项目 409、不同项目并行）；容器 `ingest` 的 `.ingest-tmp` 复制/路径改写/清理与路径安全校验（不挂载宿主源文件、无 `--direct`、不写 `storage/locks`）。
- 精确过滤、关键词检索、语义检索与混合检索；中文词法归一化、名称/标签/路径多 token 覆盖、摘要关键词 CJK 二元 n-gram + BM25；当前语义仅覆盖中文。
- 访问申请、审批、授权、撤销、过期、批量授权与授权管理权。
- 一次性取数凭证的签发、核销、直连连接器下载与完整性校验。
- Web 管理台、待办、授权、连接器、用户组、个人令牌与审计页面。
- 审计记录、来源网络、日志脱敏与敏感信息扫描。
- 连接器内嵌本地 MCP：同进程独立 HTTP 回环端口 `POST /mcp`、仅 IPv4 回环、Host 白名单、连接器 PAT、三工具（检索/项目详情/访问申请）、服务端裁决、最小披露、无下载工具、无治理 MCP、无独立进程/stdio/共享 HTTP/远端；HTTPS 端口不提供 `/mcp`；`initialize.instructions` 与 `mcp config` 指引宿主机 CLI 下载及 `ca trust`。
- `mcp_listen_port` 配置与默认推导、`setup`/安装器 `--mcp-port`/`CONNECTOR_MCP_PORT`、升级/重装保留、多实例独立端口、端口占用启动失败；`mcp config`（HTTP URL、`--client` 可直接粘贴并驱动 `/mcp`、`--json` 9 字段与 CA 保留、`--home`/离线/PAT 缺失/未 setup/旧配置推导/非法端口/互斥）；`info` 的 `mcp_url`、`status --json` 8 字段。
- 部署 CA 系统信任默认处理与手工 CLI：`feedstock-connector ca download`/`ca trust`（宿主侧；实例/中心获取、`--out`/`--force`/`--yes`/`--json`、退出码、手工命令、`--home`、不要求连接器运行）、安装器/`setup` 的检查/确认/安装/复检/跳过/失败继续与 `install.env` 状态；不提供 `ca status`、不恢复 Web CA 页面、不修改浏览器 NSS。
- 全局 CLI `feedstock-connector download`（中心详情/ticket、直连连接器取数、SHA-256、目标规则/`--force`/原子写、容器 `.download-tmp` 任务目录与宿主复制）；容器 `ingest` 任务临时目录；旧独立 MCP 退役。
- 数据治理 SKILL（独立包）：包结构、frontmatter、CLI-only 工作流、停止条件与辅助校验脚本。
- 连接器全局 CLI、统一实例控制入口、当前实例指针与 PATH/冲突处理；Linux 容器离线包与独立包、Windows 安装包与托盘应用的安装/升级/卸载；连接器包不含 `skills/`。
- 中心 Linux 离线镜像安装/更新包（Web 产物嵌入二进制、运行镜像无 Node/外置 `web/dist`、安装器只接受离线镜像包）、自签部署 CA/组织 CA、连接器证书自动签发、CA 指纹与系统信任处理、禁用签发拒绝、重跑保留数据。
- 连接器终端 `setup`（交互/非交互、所有权、CA 指纹核对、系统信任、自动签发/已有证书、PAT 文件）、Linux/Windows 包与 `serve`/`ingest`/ticket 取数。
- Docker Compose 本地栈、独立演示部署（双连接器显式 MCP 端口）、本地验收脚本与文档入口门禁。

## 3. 当前未完成项与人工验收项

- **Windows 连接器实机验收**：2026-12-30 三设备验收已覆盖 Windows 实机安装、CA 信任、接入与跨节点取数主链路（见第 0 节）；Windows 包结构/哈希/入口/编码自动化检查保持通过。托盘、全局 CLI PATH、指针 ACL、卸载/多实例、本地 `/mcp`/`mcp config`/`ca` 命令、管理员权限证书存储等其余人工清单项尚未在本记录中逐项确认，仍按 [docs/windows-connector-acceptance.md](windows-connector-acceptance.md) 逐项验收。
- **系统信任写入成功路径**：真实 Linux root 或免密 `sudo` 下把部署 CA 写入系统信任并复检成功的路径，以及交互式 `sudo` 密码输入，需在具备权限的目标主机补测；自动化使用 `CONNECTOR_CA_TRUST_ROOT` fake root、`CONNECTOR_CA_TRUST_EUID`、fake `sudo`、宿主信任命令守卫覆盖已信任、失败、无权限、真正跳过、EOF 与手工命令分支，不修改宿主信任；中心安装器信任分支由 `test-center-ca-trust.sh` 隔离单测覆盖。2026-12-30 三设备验收中 TLS 校验使用已受信任的部署 CA；安装器自动写入的真实 root/免密 sudo 成功路径仍未单独确认。
- **L5 真实业务语料检索验收**：尚未使用真实业务语料完成检索质量验收；合成演示/挑战/留出集与 Ecom 公开集不能冒充领域验收通过。
- **新代码在 Ecom 公开集的直接验证缺口**：EcomRetrieval 复跑使用既有离线脚本，不经过中心 Go 新词法/摘要关键词实现，且 Ecom 仅商品标题；新代码对 Ecom 的直接影响未做 live 重测，列为剩余风险。
- **首次接入归属的服务端校验缺口**：`setup` 复用已有连接器时强制校验 owner 与登录账户一致，但中心 `POST /api/v1/connector/ingest` 只校验连接器凭据与有效用户身份，不额外做服务端“连接器 owner == PAT 所属用户”校验；首次接入的项目 owner 归属由流程与 `setup` 约束保证，接入后应按 [docs/data-governance.md](data-governance.md) 第 7.1 节核对项目 `owner`。
- **连接器与安装器边界**：项目锁仅在 serve 进程内，同一 `storage_dir` 不支持多个常驻连接器或跨进程共享写入；容器 `ingest` 复制源文件到 `data/.ingest-tmp/` 会带来额外磁盘/耗时（磁盘不足/复制失败在启动容器前报错并清理；`.ingest-tmp`/`.download-tmp` 空根保留，超过 1 小时且无存活持有进程的残留由 `start`/`setup` 清理，PID 复用保守保留）；磁盘不足/复制失败与 root 安装 `chown` 由控制入口测试用 stub/fake 覆盖，未在真实 root 安装实跑；同版本容器升级可能保持同一容器；交互式 TTY 安装/setup 仅由 `tests/connector/test-*.sh` 的伪 TTY 覆盖部分分支；卸载在指针缺失/无效/指向其他安装时保守保留 CLI/指针，需按提示确认无其他实例后手动清理。
- **MCP 边界**：MCP 仅用于连接器主机本地的单用户 agent/CLI（共享同一连接器 PAT 身份）；不提供独立 MCP 进程、stdio、共享 HTTP 多用户部署、远端 MCP/远端文件系统/远端下载交付（不属于设计，不列为待办）；MCP 仅监听 `127.0.0.1:<mcp_port>`，非 loopback 请求在 TCP 层即不可达，由 `ss` 监听地址与非 loopback 连接拒绝、容器 host 网络实栈与单测分类覆盖；`[::1]:<mcp_port>` 仅作为 Host 白名单兼容项，实际监听仍为 IPv4 回环；`request_access` pending 成功流程由 `e2e-installers` 两用户/L2 场景覆盖；1 MiB 请求体上限与分块超限、PAT 文件不可读/悬空或目录符号链接/内部空白/含控制字符/>4096 字节、自定义 `storage_dir` 的 PAT 路径、中心 15 秒总超时（慢滴流响应）与客户端断连取消、`2026-07-28` 无握手修订回退、未知/畸形信封、重复/并发请求等边界由 `src/connector/test/mcp*.test.ts` 覆盖，未在真实安装栈逐项重复；1 GiB 下载上限以超限 `Content-Length` 用例覆盖，未构造真实 >1 GiB 流式响应；审批/拒绝/撤销/过期由中心/后端 E2E 覆盖，MCP 不提供审批入口；Windows 上的 `/mcp`/`mcp config`/`download`/`ca` 实机仅静态/单测覆盖，待实机验证。
- **CA 与 CLI 边界**：不提供 CA 上传/轮换/私钥管理界面或 API；不修改浏览器独立 NSS 信任库，浏览器可能需重启或单独导入；`ca download` 从中心获取依赖 `curl`（独立包无 curl 时回退包内 Node；容器宿主无 curl/Node 时给出明确错误）；中心不可达/TLS 校验失败时退出 2 并提示；`ca trust` 交互式确认默认是、回答 `n` 与 EOF 取消由 `test-control-entry.sh`/`test-ca-trust.sh` 伪 TTY 覆盖；中心获取的 CA 稳定副本 `<data>/deployment-ca.crt` 为普通文件写入（失败/拒绝/非 TTY/EOF 手工命令退出后可用）；真实管理员权限下的 Windows 证书存储写入待实机验证。
- **真实环境与生产事项**：跨设备真实多机主链路与 TLS 数据链路已由 2026-12-30 三设备验收验证；NAT/复杂网络穿越、浏览器/Edge 人工证书信任、反向代理/TLS 终止、CRL/OCSP、部署 CA 轮换、systemd/Windows Service 未完成；`e2e-installers.sh` 与 `e2e-offline-packages.sh` 使用独立临时栈，不验证生产网络。
- **人工验收环境**：`tmp/acceptance/feedstock-demo` 本轮未创建或更新；人工验收仍需在明确要求时另行执行。
- **当前版本不包含**：检索 CLI、检索 SKILL、数据治理 MCP、L3/L4 密级、SSO/MFA、字段级脱敏、项目 ZIP、断点续传、HTTP Range、取数回执、备份恢复、登录失败锁定、连接器 IP 白名单、默认 LLM 重排/查询改写/新 embedding 模型、系统配置 API/界面；独立 MCP 进程、stdio、共享 HTTP 多用户部署、远端 MCP/远端文件系统/远端下载交付、`--direct` 与宿主文件只读挂载、跨进程项目锁、`feedstock_download_file` 下载工具均不提供；旧机制已退役。

## 4. 复跑方式

```bash
bash scripts/setup-env.sh                # 准备项目内工具链（或 source tmp/.toolchain/env.sh）

# 连接器单测/类型/打包与 SKILL 包
cd src/connector && npm test && npm run typecheck
bash scripts/package-skills.sh
bash scripts/package-connector.sh        # 需要离线运行时缓存时设置 FEEDSTOCK_NODE_OFFLINE=1 与 FEEDSTOCK_NODE_CACHE_DIR
cd src/connector && npm run verify-package
bash scripts/package-center-offline.sh   # 中心离线镜像安装/更新包 → tmp/center-package-offline/（供 e2e-installers [--no-build] 复用）
bash scripts/package-connector-container.sh

# 全局 CLI / 实例控制入口 / CA 信任库 / 安装器 / SKILL 包测试（仓库根）
bash tests/connector/test-ca-trust.sh
bash tests/connector/test-center-ca-trust.sh
bash tests/connector/test-global-cli.sh
bash tests/connector/test-control-entry.sh
bash tests/connector/test-container-install.sh
bash tests/connector/test-standalone-install.sh
bash tests/connector/test-windows-files.sh
bash tests/connector/test-skill-package.sh

# 真实部署与离线包实栈（独立项目/端口/目录，默认自清理；不要与开发栈/人工验收环境重叠）
bash scripts/e2e-installers.sh           # 先跑 8 个连接器测试，再验证中心安装器 + 连接器独立包（HTTP /mcp、mcp config --client/--json、download、ca download/trust、L2 申请）
bash scripts/e2e-installers.sh --no-build  # 复用 tmp/center-package-offline 中当前 HEAD 的离线包与兼容的连接器包快速复跑
bash scripts/e2e-offline-packages.sh     # 验证连接器容器离线包与中心离线包；必要时 --rebuild

# 全量验收（会重置开发栈数据卷与 tmp/e2e，不要在有价值数据上运行；不要与上述实栈并行）
bash scripts/e2e.sh --with-gates         # 后端/连接器包冒烟/Web/日志扫描 + docs/Go/契约/embedding/Web 检查

# 文档入口与链接 / 差异
bash scripts/check-docs.sh
git -c core.whitespace=cr-at-eol diff --check
```

- 全量验收 `bash scripts/e2e.sh --with-gates` 会重置开发栈 `feedstock` 的数据卷并重建 Compose；分项命令见 [docs/deployment.md](deployment.md) 第 8.4 节。`scripts/e2e.sh` 与 `scripts/dev-up.sh` 不更新人工验收环境 `tmp/acceptance/feedstock-demo`。
- 本轮产物位于 `tmp/connector-package/`、`tmp/center-package-offline/`、`tmp/connector-container-package/`、`tmp/skill-packages/`、`tmp/logs/e2e-run/`；`tmp/` 已 gitignore，不提交、不外传。
- 部署/离线实栈使用工作目录内隔离 `HOME`/`XDG_CONFIG_HOME`/`XDG_DATA_HOME`/`--cli-dir`，不写真实 `~/.local/bin`、`~/.config/feedstock-connector/current`、`/usr/local/bin`；验证结束后清理临时容器/网络/卷/镜像与工作目录。`mcp config` 输出按设计含 PAT，不会被写入日志/捕获文件；复跑时不要把其输出重定向到仓库或共享日志。
- 复跑前确认 `9143/9644/9645`（独立包）、`9153/9654/9665`（离线包）及开发/人工验收端口无冲突；不要与开发栈或人工验收环境共用 Compose 项目；全量 E2E 会重置开发栈，需与开发栈使用协调。
- 连接器包复用/兼容检查覆盖 `src/connector`、`scripts/install-connector*.sh`、`scripts/connector-control.sh`、`scripts/connector-cli*.sh`、`scripts/connector-ca-trust.sh`、`scripts/package-connector*.sh`、`docker/connector*`、`docs/connector*.md`、`docs/mcp.md`、`docs/center-install.md` 等当前源码/文档；任一变化需重建相应包（`--no-build` 会直接失败并提示）。

## 5. 既有手工初步验收（未在本轮重跑）

- 日期：2026-12-18。
- 版本：`main@e4b5eea`（Git tag：`manual-acceptance-2026-12-18`）。
- 环境：人工验收环境 `tmp/acceptance/feedstock-demo`（https://localhost:8543），基于 API 进行；本轮未创建或更新该环境。
- 结果：**通过（初步）**。
- 覆盖链路：数据接入、项目/文件检索、所有者取数下载与 SHA-256 校验、取数凭证一次性校验、非所有者 L1/L2 权限边界、L2 申请与所有者批准、授权后取数、撤销授权后旧 ticket 与新 ticket 均被拒绝、连接器本地存储目录与 manifest 检查。
- 范围说明：这是 2026-12-18 API 版本核心链路的人工初步验收，不等同于 L5 真实业务语料验收，也不覆盖当时尚未验证的 Windows 实机、连接器内嵌本地 MCP 实栈、CA 系统信任/CLI `ca` 或中心安装器；2026-12-30 三设备验收见第 0 节，第 3 节未完成项仍按当前状态有效。

# feedstock 当前验收记录

> 验收日期：2026-12-22（连接器代码评审修复 + 连接器全局 CLI、实例控制入口、Linux 容器/独立包与 Windows 安装包、卸载、数据治理 SKILL 独立交付、全量 E2E 门禁；Asia/Shanghai，17:57–18:20）
> 验收基线：功能与构建提交 `8f0386437d58`（分支 `t10-review-fixes`，含 `d792d1d` 评审修复与 `8f03864` 既有 Go 测试断言修复；后续仅验收记录/题单文档提交，不改变连接器与中心包输入路径）；本轮未改动业务权限、审批或检索规则
> 自动化验收环境：Linux 本机（Docker 29.7.2 / Docker Compose v5.5.0 / OpenSSL 3.0.2）；全量 E2E 按设计重置并重建开发栈 `feedstock`（8443）；人工验收环境 `feedstock-demo`（8543）未更新；部署/安装器/离线包验证使用独立临时项目、端口与工作目录并自清理
> 人工验收环境：项目 `tmp/acceptance/feedstock-demo`（https://localhost:8543），本轮未创建或更新
> 验收对象：连接器全局 CLI `feedstock-connector` 与统一实例控制入口（含字面 `--` 透传、`--version`/`--home` 校验）、Linux 容器离线包与独立包、Windows 安装包与托盘应用（结构/脚本/编码静态检查）、安装/升级/卸载（仅指针 `self` 清理 CLI/指针；Windows 升级沿用旧 CLI 位置）、容器 `ingest` 宿主路径只读挂载与路径安全校验（拒绝符号链接/尾随 `/`）、跨进程项目锁、数据治理 SKILL 独立包、连接器包不含 `skills/`、中心 Linux 安装器与部署 CA/签发流程回归
> 结论：**本轮分项与全量门禁全部通过（退出码均为 0）**，含 `bash scripts/e2e.sh --with-gates` 全绿（267s）。Windows 原生实机行为、系统信任安装成功路径、L5 真实业务语料检索验收、真实多机/NAT 等仍未完成；MCP 与语义召回冻结门禁/公开集评测本轮未重跑（见第 1.3 节与第 3 节）。

## 1. 本轮结果

| 门禁 / 专项 | 命令 | 退出码 / 耗时 | 结果摘要 |
| --- | --- | --- | --- |
| 连接器单元/集成测试 | `cd src/connector && npm test` | 0 / 9s | 201 tests / 201 pass，0 fail、0 skipped |
| 连接器类型检查 | `cd src/connector && npm run typecheck` | 0 / 1s | 通过 |
| 连接器 shell 测试（总入口） | `bash scripts/e2e-installers.sh` 首先运行 6 个脚本 | 0 / 约 38s | 6 个脚本全部通过；单独复核断言数见下 |
| 实例控制入口 | `bash tests/connector/test-control-entry.sh` | 0 / 10s | 419 passed，0 failed（含字面 `--`/`--help`、指针缺失保守卸载、fallback JSON 转义、Windows PID/`--` 静态契约） |
| 全局 CLI | `bash tests/connector/test-global-cli.sh` | 0 / 7s | pass: 661，fail: 0（含 `--version` 未知/多余参数与 Windows 静态断言） |
| 容器安装器/控制入口/`ingest` | `bash tests/connector/test-container-install.sh` | 0 / 4s | pass: 342，fail: 0（含 ingest 符号链接/尾随 `/`/真实 data 路径） |
| 独立包安装器 | `bash tests/connector/test-standalone-install.sh` | 0 / 15s | pass: 297，fail: 0 |
| Windows 模板/安装器/卸载器静态检查 | `bash tests/connector/test-windows-files.sh` | 0 / <1s | 102 passed，0 failed（含 PID 归属、升级沿用旧 CLI、指针缺失保守卸载） |
| SKILL 独立包校验 | `bash tests/connector/test-skill-package.sh` | 0 / 2s | 全部断言通过（含停止/未 setup 停止提示、三处必需词收敛、`--format tar.gz` 仅产出治理归档） |
| SKILL 打包 | `bash scripts/package-skills.sh` | 0 / <1s | 仅 `feedstock-data-governance.zip`；9 文件、52,655 字节、sha256 `a920cb016fb388c70be2a457f6732ab0371b04c2f3a342e3bc8c272d2be72146`；辅助脚本固定用例 38/38；无检索技能/安装路径/凭据 |
| 连接器包构建与校验（最终构建） | 全量 E2E 内 `bash scripts/package-connector.sh --smoke` | 0 / 23s | `verify: PASS`（Linux full-smoke + Windows 结构/编码/模板；Windows 原生 SKIPPED）；Linux 33 文件 44,075,955 字节 sha256 `77961a59…`；Windows 41 文件 33,368,555 字节 sha256 `36f091fa…`；smoke ok |
| 部署安装器端到端 | `bash scripts/e2e-installers.sh` | 0 / 99s（验证 54.7s） | 22/22 用例通过（含 6 个连接器测试）；敏感扫描 93 目标 / 11 条已知秘密 / 5 类兜底模式 → 0 命中；无残留容器/网络/卷/镜像，9143/9644 空闲；开发栈与人工验收栈保持健康 |
| 离线包端到端 | `bash scripts/e2e-offline-packages.sh --rebuild` | 0 / 153s | 重建当前 HEAD 中心离线包与容器包；离线包校验、中心安装、容器连接器安装/升级/卸载/重装、在线三态、`/data`+宿主绝对路径 `ingest`、检索/ticket/下载全部通过；敏感扫描 40 目标 / 10 条已知秘密 / 5 类兜底模式 → 0 命中；无残留离线容器/网络/项目镜像，9153/9654 空闲 |
| 全量 E2E + 门禁 | `bash scripts/e2e.sh --with-gates` | 0 / 267s | 全绿：reset 2s、dev-up 14s、后端 E2E 60/60（49s）、连接器包+smoke 23s、Web E2E 80s、日志扫描 0 命中、docs 检查 0s、Go 测试 71s（临时 PG 55439）、contract-check 20s、embedding pytest 2s、web check 4s；结论“全绿” |
| 文档检查 | `bash scripts/check-docs.sh` | 0 / <1s | OK（80 个 Markdown、797 条相对链接；README 86/120 行，AGENTS 100/180 行） |
| 差异检查 | `git -c core.whitespace=cr-at-eol diff --check` | 0 / — | 通过 |

`e2e-installers.sh` 另验证中心发布包安装、健康/证书/CA 指纹、`/api/v1/ca`、初始密码交付、启用/禁用签发、组织 CA 切换与重跑保留数据；`e2e-offline-packages.sh` 验证容器离线包的安装布局/权限、`install.env` 字段、全局 CLI/指针/PATH、`status`/`info --json` 与 `online` 三态、启停重启、升级保留 `data/` 与清理残留 `skills/`、非交互卸载拒绝、当前指针指向其他实例时保留 CLI/指针、`--purge-data --yes` 清理与从保留 `data/` 重装。全量 E2E 另覆盖重置开发栈、Compose 构建与健康、后端 1–12 项、连接器包冒烟、Web Playwright、日志敏感扫描、Go 中心/集成测试、契约与生成物/跨语言向量、embedding pytest 与 Web 检查。

### 1.1 本轮产物摘要

| 产物 | 大小 / 摘要 |
| --- | --- |
| 连接器 Linux 独立包 `tmp/connector-package/feedstock-connector-linux-x86_64.tar.gz` | 33 文件；44,075,955 字节；sha256 `77961a59a2d455f136191048f03f90e26874160d467ed5675a7a466e954707ea`；内置 Node v22.22.2；BUILD-INFO commit `8f0386437d58` |
| 连接器 Windows 包 `tmp/connector-package/feedstock-connector-windows-x64.zip` | 41 文件；33,368,555 字节；sha256 `36f091fab85c2feb4afda1b966d5a046a1f7aad0b99575af18d88f59390f9600`；仅结构/哈希/脚本与编码检查，原生执行未验证 |
| 连接器 Linux 容器离线包 `tmp/connector-container-package/feedstock-connector-8f0386437-linux-amd64.tar.gz` | 11 文件；70,586,620 字节；sha256 `956b44ef65981a4f6181d8ccc80756ef080630f07d4c615da75b961ef6e4fb45`；`image_tar_sha256=6b774568…`；`contents=installer-control-cli-and-image`；commit `8f0386437d58` |
| 中心离线包 `tmp/center-package-offline/feedstock-center-8f0386437-linux-amd64.tar.gz` | 390,970,942 字节；sha256 `a335e56d80e83a0ab63a569dff8e9e73cb4595f497d5720b90cbfa704872e07d`；commit `8f0386437d58` |
| 中心源码发布包（安装器验证时构建，验证后随临时目录清理） | 6,084,201 字节；sha256 `63e3163c0648872961bee9ee4419b39d067b97794f9b41742db43f6b6ff59edf`；commit `8f0386437d58` |
| SKILL 独立包 `tmp/skill-packages/feedstock-data-governance.zip` | 9 文件；52,655 字节；sha256 `a920cb016fb388c70be2a457f6732ab0371b04c2f3a342e3bc8c272d2be72146`；固定用例 38/38 |

> 连接器、容器、中心与 SKILL 包哈希随构建 commit、归档时间戳与文档内容变化；同一 commit 的重复构建也可能因 `BUILD-INFO` 构建时间不同而哈希不同。复跑后以 `tmp/connector-package/package-info.txt`、`tmp/connector-container-package/package-info.txt`、`tmp/center-package-offline/package-info.txt`、各包 `BUILD-INFO.json` 与 `scripts/package-skills.sh` 输出为准；本表为最终构建结果。

### 1.2 本轮验证覆盖（连接器与安装器）

- 全局 CLI：帮助/版本/退出码（未知命令或参数为 2）；`--version --home <目录>` 输出所选实例版本，`--version --bogus`/`--version extra` 退出 2（Linux 实测，Windows 模板静态断言）；实例选择顺序（`--home` > `FEEDSTOCK_CONNECTOR_HOME` > 当前指针 > 默认目录）、`--home`/环境变量不改指针、`use` 校验与原子更新、`--json` 仅 `status`/`info`、参数透传与退出码透传；全局参数扫描遇字面 `--` 停止，`setup -- --json` 等按命令参数透传。
- 当前实例指针：Linux 目录 `0700`/文件 `0600`、属主与符号链接/相对路径/多行/NUL/非规范路径校验；Windows 模板对重解析点、相对路径、多行、NUL 与 ACL 的静态契约。
- `status --json`/`info --json`：固定 8 字段、stdout 仅 JSON、无 PAT/凭据/私钥/证书内容；容器 Docker/镜像不可用时 fallback JSON 对引号、反斜杠与控制字符做合法转义并回读一致；`online` 三态（`true`/`false`/`"unknown"`）；安装不完整或未 setup 退出 2。
- 实例控制入口：`start`/`stop`/`restart`/`logs`/`setup`/`ingest`/`uninstall`/`help`；启停不删除 `data/`；容器 Compose、独立包后台 pid/日志、Windows 托盘映射；`setup` 受管参数拒绝与非 TTY 提示；`setup -- --non-interactive`/`ingest -- --request` 消费首个字面 `--`，`setup -- --help`/`ingest -- --help` 显示对应帮助（Linux 实测，Windows 静态断言）。
- 安装/升级：三种形态布局与 `install.env` 字段；首次 `setup`；同目录升级保留 `data/`、连接器身份、PAT、证书与 `INSTALLED_AT`；清理残留 `skills/`；`--reconfigure`/`-Reconfigure`；同目录形态切换拒绝；独立包与容器升级未显式 `--cli-dir` 时保留原 CLI 位置；Windows 模板未显式 `-CliDir` 时读取旧 `install.env` 的 `GLOBAL_CLI_PATH`/`CLI_DIR`，仅在旧位置存在且为本项目 marker CLI 时沿用（显式 `-CliDir` 优先）。
- 全局 CLI 安装：默认位置与 `--cli-dir`、marker 文件自动更新、未知同名文件冲突（交互取消/确认、非交互拒绝、`--force-cli`、符号链接不写穿）、PATH 提示不修改 profile。
- `ingest` 与存储：容器请求引用宿主普通文件时逐个只读挂载并由一次性容器直接执行接入管道（`--direct`，共享存储与中心客户端）；`/data/...` 在规范化检查后直接使用；仅 `/data` 或无 `local_disk_path` 仍走常驻连接器本地 API；相对路径、非规范化路径（含尾随 `/`）、符号链接（含父目录链接分量）、目录、冒号、控制字符与容器系统路径拒绝；跨进程项目锁（`locks/<projectKey>/`）覆盖并发 409、租约过期回收与 owner 防误删。
- 卸载：默认保留 `data/`、`--purge-data` 删除、交互默认否、非交互需 `--yes`；仅当前指针为 `self` 时删除本项目 marker 全局 CLI（Windows 含配套 `feedstock-connector-cli.ps1`）、本实例 PATH 项与指针；指针缺失、指向其他实例或无效时保守保留并提示；外部数据目录拒绝；Windows 模板按归属核对快捷方式/注册项/PATH。
- Windows 进程与升级契约：三个 PowerShell 脚本按 pid 文件停止进程前核对 CIM 命令行归属（connector 为 `node.exe` + `server.js` + 本安装 `data\connector.json`；tray 为 `powershell.exe` + 本安装 tray 脚本/`InstallDir`），不匹配只清理陈旧 pid 文件、不杀进程，CIM 不可用保守不杀；升级沿用旧 marker CLI 位置。
- SKILL 独立交付：单包 `feedstock-data-governance.zip`、无检索技能与连接器内容/安装路径/凭据；CLI-only 与绝对 `local_disk_path` 说明；停止/未 setup 停止提示；`package-skills.sh`、`run-tests.py` 与 `test-skill-package.sh` 的必需词最小收敛校验。
- 部署/离线实栈：中心安装器与 CA/签发回归；独立包与容器包的安装、全局 CLI 驱动、接入/检索/ticket/下载、升级、第二实例与实例选择、卸载/重装、敏感扫描与清理；全量 E2E 的门禁与 Web/后端链路。
- 既有 Go 测试断言修正：`src/core/apperr/apperr_test.go` 的映射数量检查按 `apperr.go`/`spec/errors.md` 的 29 项更新（`pat.expired` 已存在），全量 E2E 的 Go 测试随之全绿；未改业务逻辑或规范。

### 1.3 本轮未重跑的分项（沿用既有基线，不作为本轮结论）

- MCP：离线黑盒（`tests/mcp/run.sh`）、实栈 E2E（`scripts/e2e-mcp.sh`）与 MCP 打包检查未在本轮重跑；MCP 协议、权限、审批与检索规则本轮未改，既有基线结论继续保留，需在全量 MCP 验收时重跑并刷新本记录。
- 语义召回：冻结门禁、公开集评测（Ecom）与 embedding 评测脚本未在本轮重跑（embedding pytest 已在全量 E2E 中运行）；连接器与业务检索规则本轮未改，既有基线结论继续保留。
- 既有手工初步验收（2026-12-18）见第 5 节；本轮未重建或更新人工验收环境。
- 未在真实 Windows 主机执行安装/升级/托盘/全局 CLI PATH/指针 ACL/卸载等原生流程；相关项见第 3 节与人工验收清单。

## 2. 当前验收范围

- 账号、登录、强制改密、个人访问令牌、用户组与访问控制。
- 连接器申请、凭据、状态上报、离线判定与取数。
- 项目快照接入、幂等、失败回滚、原子切换、密级与可见性规则；跨进程项目锁与容器宿主路径接入及路径安全校验。
- 精确过滤、关键词检索、语义检索与混合检索；中文词法归一化、名称/标签/路径多 token 覆盖、摘要关键词 CJK 二元 n-gram + BM25；当前语义仅覆盖中文。
- 访问申请、审批、授权、撤销、过期、批量授权与授权管理权。
- 一次性取数凭证的签发、核销、直连连接器下载与完整性校验。
- Web 管理台、待办、授权、连接器、用户组、个人令牌与审计页面。
- 审计记录、来源网络、日志脱敏与敏感信息扫描。
- MCP 表面：stdio/HTTP、四工具、服务端裁决、最小披露、直连下载与 hash 校验；不提供治理 MCP。
- 数据治理 SKILL（独立包）：包结构、frontmatter、CLI-only 工作流、停止条件与辅助校验脚本。
- 连接器全局 CLI、统一实例控制入口、当前实例指针与 PATH/冲突处理；Linux 容器离线包与独立包、Windows 安装包与托盘应用的安装/升级/卸载；容器 ingest 路径校验与 fallback JSON；Windows 升级沿用旧 CLI 位置与 pid 归属核对；连接器包不含 `skills/`。
- 中心 Linux 安装器与发布包、自签部署 CA/组织 CA、连接器证书自动签发、CA 指纹与系统信任提示、禁用签发拒绝、重跑保留数据。
- 连接器终端 `setup`（交互/非交互、所有权、CA 指纹核对、自动签发/已有证书、PAT 文件）、Linux/Windows 包与 `serve`/`ingest`/ticket 取数。
- Docker Compose 本地栈、独立演示部署、本地验收脚本与文档入口门禁。

## 3. 当前未完成项与人工验收项

- **Windows 连接器实机验收**：Windows 包已完成结构/哈希/脚本与编码检查及宿主 Node 交叉验证；pid 归属核对（CIM 不可用保守不杀）、升级沿用旧 CLI 位置、字面 `--` 消费、`--version` 参数校验等仅在 Linux 做静态断言与结构检查。尚未在真实 Windows 上执行 `.cmd`/`.ps1`、PowerShell 5.1 中文输出、WinForms 托盘、安装/升级/启动项、`setup`（含系统信任）、`serve`/`ingest`/取数、全局 CLI 目标选择与 PATH 写入、`-CliDir`/`-ForceCli` 冲突、指针 ACL、`-Yes`/`-PurgeData`、多实例归属、卸载自删除与残留检查；按 [docs/windows-connector-acceptance.md](windows-connector-acceptance.md) 人工验收完成前不写“Windows 已验证”。
- **系统信任安装成功路径**：`--install-system-ca` 与中心安装器的 `--trust-system-ca` 在非 root/无免密 sudo 环境只验证了失败/提示路径；成功写入系统信任需在具备权限的主机补测。
- **L5 真实业务语料检索验收**：尚未使用真实业务语料完成检索质量验收；合成演示/挑战/留出集与 Ecom 公开集不能冒充领域验收通过。
- **新代码在 Ecom 公开集的直接验证缺口**：EcomRetrieval 复跑使用既有离线脚本，不经过中心 Go 新词法/摘要关键词实现，且 Ecom 仅商品标题；新代码对 Ecom 的直接影响未做 live 重测，列为剩余风险。
- **首次接入归属的服务端校验缺口**：`setup` 复用已有连接器时强制校验 owner 与登录账户一致，但中心 `POST /api/v1/connector/ingest` 只校验连接器凭据与有效用户身份，不额外做服务端“连接器 owner == PAT 所属用户”校验；首次接入的项目 owner 归属由流程与 `setup` 约束保证，接入后应按 [docs/data-governance.md](data-governance.md) 第 7.1 节核对项目 `owner`。
- **连接器与安装器边界**：跨进程项目锁在 Linux 上覆盖常驻连接器与容器一次性 `--direct` 进程，未做真实进程被 `SIGKILL` 后的租约到期实机演练，Windows 文件锁/租约实机行为未验证；`--direct` 冲突只输出 problem JSON（无 `Retry-After` HTTP 头）；同版本容器升级可能保持同一容器；`storage.init` 的 `tmp/` 清理与 `pending` 恢复仍假定单个常驻服务独占启动；交互式 TTY 安装/setup 仅由 `tests/connector/test-*.sh` 的伪 TTY 覆盖部分分支；卸载在指针缺失/无效/指向其他安装时保守保留 CLI/指针，需按提示确认无其他实例后手动清理。
- **真实环境与生产事项**：跨设备真实多机/NAT 取数、浏览器/Edge 人工证书信任、反向代理/TLS 终止、CRL/OCSP、部署 CA 轮换、systemd/Windows Service 未完成；`e2e-installers.sh` 与 `e2e-offline-packages.sh` 使用独立临时栈，不验证生产网络。
- **MCP 边界**：Windows 上的 MCP 实机运行/证书/ACL 未验证；共享 HTTP 下载目录不做多租户隔离；仅支持初始化握手时代修订（`2025-11-25`/`2025-06-18`），不支持 `2026-07-28`。
- **人工验收环境**：`tmp/acceptance/feedstock-demo` 本轮未创建或更新；人工验收仍需在明确要求时另行执行。
- **当前版本不包含**：数据检索 CLI、检索 SKILL、数据治理 MCP、L3/L4 密级、SSO/MFA、字段级脱敏、项目 ZIP、断点续传、HTTP Range、取数回执、备份恢复、登录失败锁定、连接器 IP 白名单、默认 LLM 重排/查询改写/新 embedding 模型、系统配置 API/界面。

## 4. 复跑方式

```bash
bash scripts/setup-env.sh                # 准备项目内工具链（或 source tmp/.toolchain/env.sh）

# 连接器单测/类型/打包与 SKILL 包
cd src/connector && npm test && npm run typecheck
bash scripts/package-skills.sh
bash scripts/package-connector.sh        # 需要离线运行时缓存时设置 FEEDSTOCK_NODE_OFFLINE=1 与 FEEDSTOCK_NODE_CACHE_DIR
cd src/connector && npm run verify-package

# 全局 CLI / 实例控制入口 / 安装器 / SKILL 包测试（仓库根）
bash tests/connector/test-global-cli.sh
bash tests/connector/test-control-entry.sh
bash tests/connector/test-container-install.sh
bash tests/connector/test-standalone-install.sh
bash tests/connector/test-windows-files.sh
bash tests/connector/test-skill-package.sh

# 真实部署与离线包实栈（独立项目/端口/目录，默认自清理；不要与开发栈/人工验收环境重叠）
bash scripts/e2e-installers.sh           # 先跑 6 个连接器测试，再验证中心安装器 + 连接器独立包
bash scripts/e2e-offline-packages.sh     # 验证连接器容器离线包与中心离线包；必要时 --rebuild

# 全量验收（会重置开发栈数据卷与 tmp/e2e，不要在有价值数据上运行；不要与上述实栈并行）
bash scripts/e2e.sh --with-gates         # 后端/连接器包冒烟/Web/日志扫描 + docs/Go/契约/embedding/Web 检查

# 文档入口与链接
bash scripts/check-docs.sh
```

- 全量验收 `bash scripts/e2e.sh --with-gates` 会重置开发栈 `feedstock` 的数据卷并重建 Compose；分项命令见 [docs/deployment.md](deployment.md) 第 8.4 节。`scripts/e2e.sh` 与 `scripts/dev-up.sh` 不更新人工验收环境 `tmp/acceptance/feedstock-demo`。
- 本轮产物位于 `tmp/connector-package/`、`tmp/connector-container-package/`、`tmp/center-package-offline/`、`tmp/skill-packages/`、`tmp/t10-logs/`、`tmp/logs/e2e-run/`；`tmp/` 已 gitignore，不提交、不外传。
- 部署/离线实栈使用工作目录内隔离 `HOME`/`XDG_CONFIG_HOME`/`XDG_DATA_HOME`/`--cli-dir`，不写真实 `~/.local/bin`、`~/.config/feedstock-connector/current`、`/usr/local/bin`；验证结束后清理临时容器/网络/卷/镜像与工作目录。
- 复跑前确认 `9143/9644`（独立包）、`9153/9654`（离线包）及开发/人工验收端口无冲突；不要与开发栈或人工验收环境共用 Compose 项目；全量 E2E 会重置开发栈，需与开发栈使用协调。

## 5. 既有手工初步验收（未在本轮重跑）

- 日期：2026-12-18。
- 版本：`main@e4b5eea`（Git tag：`manual-acceptance-2026-12-18`）。
- 环境：人工验收环境 `tmp/acceptance/feedstock-demo`（https://localhost:8543），基于 API 进行；本轮未创建或更新该环境。
- 结果：**通过（初步）**。
- 覆盖链路：数据接入、项目/文件检索、所有者取数下载与 SHA-256 校验、取数凭证一次性校验、非所有者 L1/L2 权限边界、L2 申请与所有者批准、授权后取数、撤销授权后旧 ticket 与新 ticket 均被拒绝、连接器本地存储目录与 manifest 检查。
- 范围说明：这是 API 版本核心链路的人工初步验收，不等同于 L5 真实业务语料验收，也不覆盖 Windows 实机、MCP 实栈或中心安装器；第 3 节未完成项仍然有效。

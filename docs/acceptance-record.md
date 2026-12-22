# feedstock 当前验收记录

> 验收日期：2026-12-22（连接器全局 CLI、实例控制入口、Linux 容器/独立包与 Windows 安装包、卸载、数据治理 SKILL 独立交付分项门禁；Asia/Shanghai，17:24–17:31）
> 验收基线：最终验证提交 `2aa8327a0cb8`（分支 `t09-docs`，含集成分支 `00b77a3` 的测试/门禁与产品修复及本轮文档收口）；本轮未改动业务权限、审批或检索规则
> 自动化验收环境：Linux 本机（Docker 29.7.2 / Docker Compose v5.5.0 / OpenSSL 3.0.2）；开发栈 `feedstock`（8443）与人工验收环境 `feedstock-demo`（8543）全程保持运行且未改动；部署/安装器/离线包验证使用独立临时项目、端口与工作目录并自清理
> 人工验收环境：项目 `tmp/acceptance/feedstock-demo`（https://localhost:8543），本轮未创建或更新
> 验收对象：连接器全局 CLI `feedstock-connector` 与统一实例控制入口、Linux 容器离线包、Linux 独立包、Windows 安装包与托盘应用（结构/脚本/编码静态检查）、安装/升级/卸载、容器 `ingest` 宿主路径只读挂载与跨进程项目锁、数据治理 SKILL 独立包、连接器包不含 `skills/`、中心 Linux 安装器与部署 CA/签发流程回归
> 结论：**本轮分项门禁全部通过（退出码均为 0）**。Windows 原生实机行为、系统信任安装成功路径、L5 真实业务语料检索验收、真实多机/NAT 等仍未完成；Go/契约/MCP/语义召回/Web 等分项本轮未重跑（见第 1.3 节与第 3 节）。

## 1. 本轮结果

| 门禁 / 专项 | 命令 | 退出码 / 耗时 | 结果摘要 |
| --- | --- | --- | --- |
| 连接器单元/集成测试 | `cd src/connector && npm test` | 0 / 9s | 201 tests / 201 pass，0 fail、0 skipped；新增跨进程项目锁与 `--direct` 用例 |
| 连接器类型检查 | `cd src/connector && npm run typecheck` | 0 / 1s | 通过 |
| 连接器 shell 测试（总入口） | `bash scripts/e2e-installers.sh` 首先运行 6 个脚本 | 0 / 约 38s | 6 个脚本全部通过；单独复核断言数见下 |
| 实例控制入口 | `bash tests/connector/test-control-entry.sh` | 0 / 9s | 389 passed，0 failed |
| 全局 CLI | `bash tests/connector/test-global-cli.sh` | 0 / 7s | pass: 649，fail: 0 |
| 容器安装器/控制入口/`ingest` | `bash tests/connector/test-container-install.sh` | 0 / 4s | pass: 313，fail: 0 |
| 独立包安装器 | `bash tests/connector/test-standalone-install.sh` | 0 / 13s | pass: 297，fail: 0（使用本轮已构建包产物） |
| Windows 模板/安装器/卸载器静态检查 | `bash tests/connector/test-windows-files.sh` | 0 / 1s | 93 passed，0 failed |
| SKILL 独立包校验 | `bash tests/connector/test-skill-package.sh` | 0 / 1s | 全部断言通过（含 `--format tar.gz` 仅产出治理归档） |
| SKILL 打包 | `bash scripts/package-skills.sh` | 0 / <1s | 仅 `feedstock-data-governance.zip`；9 文件、52,655 字节、sha256 `a920cb016fb388c70be2a457f6732ab0371b04c2f3a342e3bc8c272d2be72146`；辅助脚本固定用例 38/38；无检索技能/安装路径/凭据 |
| 连接器包构建与校验 | `bash scripts/package-connector.sh` | 0 / 20s | `verify: PASS`（Linux full-smoke + Windows 结构/编码/模板；Windows 原生 SKIPPED）；Linux 33 文件 44,073,980 字节 sha256 `6baacdfb…`；Windows 41 文件 33,365,716 字节 sha256 `cf8a9cce…` |
| 部署安装器端到端 | `bash scripts/e2e-installers.sh` | 0 / 97s（验证 54.4s） | 22/22 用例通过（含 6 个连接器测试）；敏感扫描 93 目标 / 11 条已知秘密 / 5 类兜底模式 → 0 命中；无残留容器/网络/卷/镜像，9143/9644 空闲；开发栈与人工验收栈保持健康 |
| 离线包端到端 | `bash scripts/e2e-offline-packages.sh` | 0 / 153s | 离线包校验、中心安装、容器连接器安装/升级/卸载/重装、在线三态、`/data`+宿主绝对路径 `ingest`、检索/ticket/下载全部通过；敏感扫描 40 目标 / 10 条已知秘密 / 5 类兜底模式 → 0 命中；无残留离线容器/网络/项目镜像，9153/9654 空闲 |
| 文档检查 | `bash scripts/check-docs.sh` | 0 / <1s | OK（80 个 Markdown、801 条相对链接；README 86/120 行，AGENTS 100/180 行） |
| 差异检查 | `git -c core.whitespace=cr-at-eol diff --check` | 0 / — | 通过 |

`e2e-installers.sh` 另验证中心发布包安装、健康/证书/CA 指纹、`/api/v1/ca`、初始密码交付、启用/禁用签发、组织 CA 切换与重跑保留数据；`e2e-offline-packages.sh` 验证容器离线包的安装布局/权限、`install.env` 字段、全局 CLI/指针/PATH、`status`/`info --json` 与 `online` 三态、启停重启、升级保留 `data/` 与清理残留 `skills/`、非交互卸载拒绝、当前指针指向其他实例时保留 CLI/指针、`--purge-data --yes` 清理与从保留 `data/` 重装。

### 1.1 本轮产物摘要

| 产物 | 大小 / 摘要 |
| --- | --- |
| 连接器 Linux 独立包 `tmp/connector-package/feedstock-connector-linux-x86_64.tar.gz` | 33 文件；44,073,980 字节；sha256 `6baacdfbf5aa6ca3cdb9afb3141a180c46daa1d96dc6e5b67fe6fd0198ab8684`；内置 Node v22.22.2；BUILD-INFO commit `2aa8327a0cb8` |
| 连接器 Windows 包 `tmp/connector-package/feedstock-connector-windows-x64.zip` | 41 文件；33,365,716 字节；sha256 `cf8a9cce4fd90b40baac0e9bf21c7e2a7ebc0b0919d450b371d6f36b11ccc6e8`；仅结构/哈希/脚本与编码检查，原生执行未验证 |
| 连接器 Linux 容器离线包 `tmp/connector-container-package/feedstock-connector-2aa8327a0-linux-amd64.tar.gz` | 11 文件；70,577,401 字节；sha256 `16a8e3fa91abdbb140df72cb07c73898963fec6bd317572403e856aac15a5413`；`image_tar_sha256=1dcf0d1f…`；`contents=installer-control-cli-and-image`；commit `2aa8327a0cb8` |
| 中心离线包 `tmp/center-package-offline/feedstock-center-2aa8327a0-linux-amd64.tar.gz` | 390,970,714 字节；sha256 `367ac06475ebe37ba7cc83098460ec2feab12d817637578fd46774f8ed61de8e`；commit `2aa8327a0cb8` |
| 中心源码发布包（安装器验证时构建，验证后随临时目录清理） | 6,080,413 字节；sha256 `c73656341f84bad004ec1fdc80ad7b301bd8704eb193996269579c96b8246e62` |
| SKILL 独立包 `tmp/skill-packages/feedstock-data-governance.zip` | 9 文件；52,655 字节；sha256 `a920cb016fb388c70be2a457f6732ab0371b04c2f3a342e3bc8c272d2be72146`；固定用例 38/38 |

> 连接器、容器、中心与 SKILL 包哈希随构建 commit、归档时间戳与文档内容变化；复跑后以 `tmp/connector-package/package-info.txt`、`tmp/connector-container-package/package-info.txt`、`tmp/center-package-offline/package-info.txt`、各包 `BUILD-INFO.json` 与 `scripts/package-skills.sh` 输出为准。

### 1.2 本轮验证覆盖（连接器与安装器）

- 全局 CLI：帮助/版本/退出码（未知命令或参数为 2）、实例选择顺序（`--home` > `FEEDSTOCK_CONNECTOR_HOME` > 当前指针 > 默认目录）、`--home`/环境变量不改指针、`use` 校验与原子更新、`--json` 仅 `status`/`info`、参数透传与退出码透传。
- 当前实例指针：Linux 目录 `0700`/文件 `0600`、属主与符号链接/相对路径/多行/NUL/非规范路径校验；Windows 模板对重解析点、相对路径、多行、NUL 与 ACL 的静态契约。
- `status --json`/`info --json`：固定 8 字段、stdout 仅 JSON、无 PAT/凭据/私钥/证书内容；`online` 三态（`true`/`false`/`"unknown"`，覆盖运行、停止后中心离线、临时移走 PAT）；安装不完整或未 setup 退出 2。
- 实例控制入口：`start`/`stop`/`restart`/`logs`/`setup`/`ingest`/`uninstall`/`help`；启停不删除 `data/`；容器 Compose、独立包后台 pid/日志、Windows 托盘映射；`setup` 受管参数拒绝与非 TTY 提示。
- 安装/升级：三种形态布局与 `install.env` 字段；首次 `setup`；同目录升级保留 `data/`、连接器身份、PAT、证书与 `INSTALLED_AT`；清理残留 `skills/`；`--reconfigure`/`-Reconfigure`；同目录形态切换拒绝；独立包与容器升级未显式 `--cli-dir` 时保留原 CLI 位置。
- 全局 CLI 安装：默认位置与 `--cli-dir`、marker 文件自动更新、未知同名文件冲突（交互取消/确认、非交互拒绝、`--force-cli`、符号链接不写穿）、PATH 提示不修改 profile。
- `ingest` 与存储：容器请求引用宿主普通文件时逐个只读挂载并由一次性容器直接执行接入管道（`--direct`，共享存储与中心客户端）；`/data/...` 直接使用；仅 `/data` 或无 `local_disk_path` 仍走常驻连接器本地 API；相对路径、非规范化路径、目录、冒号、控制字符与容器系统路径拒绝；跨进程项目锁（`locks/<projectKey>/`）覆盖并发 409、租约过期回收与 owner 防误删。
- 卸载：默认保留 `data/`、`--purge-data` 删除、交互默认否、非交互需 `--yes`；只删除本项目 marker 全局 CLI 与指向自身的指针；指针指向其他实例时保留 CLI/指针；外部数据目录拒绝；Windows 模板按归属核对快捷方式/注册项/PATH。
- SKILL 独立交付：单包 `feedstock-data-governance.zip`、无检索技能与连接器内容/安装路径/凭据；CLI-only 与绝对 `local_disk_path` 说明；CLI 缺失或未 setup 停止提示。
- 部署/离线实栈：中心安装器与 CA/签发回归；独立包与容器包的安装、全局 CLI 驱动、接入/检索/ticket/下载、升级、第二实例与实例选择、卸载/重装、敏感扫描与清理。

### 1.3 本轮未重跑的分项（沿用既有基线，不作为本轮结论）

- 全量入口 `bash scripts/e2e.sh --with-gates` 未在本轮运行（会重置开发栈数据卷；本轮开发栈与人工验收栈保持运行且未改动）。
- Go 中心/集成测试（`tests/center`）、契约与生成物（`scripts/contract-check.sh`）、Embedding 测试、Web 检查/Web E2E、MCP 离线黑盒/实栈/打包、语义召回冻结门禁与公开集评测未在本轮重跑；连接器协议、权限、审批、检索与 embedding 规则本轮未改，这些分项的既有基线结论继续保留，但需在全量验收时重跑并刷新本记录。
- 既有手工初步验收（2026-12-18）见第 5 节；本轮未重建或更新人工验收环境。

## 2. 当前验收范围

- 账号、登录、强制改密、个人访问令牌、用户组与访问控制。
- 连接器申请、凭据、状态上报、离线判定与取数。
- 项目快照接入、幂等、失败回滚、原子切换、密级与可见性规则；跨进程项目锁与容器宿主路径接入。
- 精确过滤、关键词检索、语义检索与混合检索；中文词法归一化、名称/标签/路径多 token 覆盖、摘要关键词 CJK 二元 n-gram + BM25；当前语义仅覆盖中文。
- 访问申请、审批、授权、撤销、过期、批量授权与授权管理权。
- 一次性取数凭证的签发、核销、直连连接器下载与完整性校验。
- Web 管理台、待办、授权、连接器、用户组、个人令牌与审计页面。
- 审计记录、来源网络、日志脱敏与敏感信息扫描。
- MCP 表面：stdio/HTTP、四工具、服务端裁决、最小披露、直连下载与 hash 校验；不提供治理 MCP。
- 数据治理 SKILL（独立包）：包结构、frontmatter、CLI-only 工作流、停止条件与辅助校验脚本。
- 连接器全局 CLI、统一实例控制入口、当前实例指针与 PATH/冲突处理；Linux 容器离线包与独立包、Windows 安装包与托盘应用的安装/升级/卸载；连接器包不含 `skills/`。
- 中心 Linux 安装器与发布包、自签部署 CA/组织 CA、连接器证书自动签发、CA 指纹与系统信任提示、禁用签发拒绝、重跑保留数据。
- 连接器终端 `setup`（交互/非交互、所有权、CA 指纹核对、自动签发/已有证书、PAT 文件）、Linux/Windows 包与 `serve`/`ingest`/ticket 取数。
- Docker Compose 本地栈、独立演示部署、本地验收脚本与文档入口门禁。

## 3. 当前未完成项与人工验收项

- **Windows 连接器实机验收**：Windows 包已完成结构/哈希/脚本与编码检查及宿主 Node 交叉验证，但未在真实 Windows 上执行 `.cmd`/`.ps1`、PowerShell 5.1 中文输出、WinForms 托盘、安装/升级/启动项、`setup`（含系统信任）、`serve`/`ingest`/取数、全局 CLI 目标选择与 PATH 写入、`-CliDir`/`-ForceCli` 冲突、指针 ACL、`-Yes`/`-PurgeData`、多实例归属、卸载自删除与残留检查；按 [docs/windows-connector-acceptance.md](windows-connector-acceptance.md) 人工验收完成前不写“Windows 已验证”。
- **系统信任安装成功路径**：`--install-system-ca` 与中心安装器的 `--trust-system-ca` 在非 root/无免密 sudo 环境只验证了失败/提示路径；成功写入系统信任需在具备权限的主机补测。
- **L5 真实业务语料检索验收**：尚未使用真实业务语料完成检索质量验收；合成演示/挑战/留出集与 Ecom 公开集不能冒充领域验收通过。
- **新代码在 Ecom 公开集的直接验证缺口**：EcomRetrieval 复跑使用既有离线脚本，不经过中心 Go 新词法/摘要关键词实现，且 Ecom 仅商品标题；新代码对 Ecom 的直接影响未做 live 重测，列为剩余风险。
- **首次接入归属的服务端校验缺口**：`setup` 复用已有连接器时强制校验 owner 与登录账户一致，但中心 `POST /api/v1/connector/ingest` 只校验连接器凭据与有效用户身份，不额外做服务端“连接器 owner == PAT 所属用户”校验；首次接入的项目 owner 归属由流程与 `setup` 约束保证，接入后应按 [docs/data-governance.md](data-governance.md) 第 7.1 节核对项目 `owner`。
- **连接器与安装器边界**：跨进程项目锁在 Linux 上覆盖常驻连接器与容器一次性 `--direct` 进程，未做真实进程被 `SIGKILL` 后的租约到期实机演练，Windows 文件锁/租约实机行为未验证；`--direct` 冲突只输出 problem JSON（无 `Retry-After` HTTP 头）；同版本容器升级可能保持同一容器；`storage.init` 的 `tmp/` 清理与 `pending` 恢复仍假定单个常驻服务独占启动；交互式 TTY 安装/setup 仅由 `tests/connector/test-*.sh` 的伪 TTY 覆盖部分分支。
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

# 文档入口与链接
bash scripts/check-docs.sh
```

- 全量验收（会重置开发栈数据卷与 `tmp/e2e`，不要在有价值数据上运行）：`bash scripts/e2e.sh --with-gates`；Go/契约/MCP/语义召回/Web 等分项命令见 [docs/deployment.md](deployment.md) 第 8.4 节。
- 本轮产物位于 `tmp/connector-package/`、`tmp/connector-container-package/`、`tmp/center-package-offline/`、`tmp/skill-packages/`、`tmp/t09-logs/`；`tmp/` 已 gitignore，不提交、不外传。
- 部署/离线实栈使用工作目录内隔离 `HOME`/`XDG_CONFIG_HOME`/`XDG_DATA_HOME`/`--cli-dir`，不写真实 `~/.local/bin`、`~/.config/feedstock-connector/current`、`/usr/local/bin`；验证结束后清理临时容器/网络/卷/镜像与工作目录。
- 复跑前确认 `9143/9644`（独立包）、`9153/9654`（离线包）及开发/人工验收端口无冲突；不要与开发栈或人工验收环境共用 Compose 项目。

## 5. 既有手工初步验收（未在本轮重跑）

- 日期：2026-12-18。
- 版本：`main@e4b5eea`（Git tag：`manual-acceptance-2026-12-18`）。
- 环境：人工验收环境 `tmp/acceptance/feedstock-demo`（https://localhost:8543），基于 API 进行；本轮未创建或更新该环境。
- 结果：**通过（初步）**。
- 覆盖链路：数据接入、项目/文件检索、所有者取数下载与 SHA-256 校验、取数凭证一次性校验、非所有者 L1/L2 权限边界、L2 申请与所有者批准、授权后取数、撤销授权后旧 ticket 与新 ticket 均被拒绝、连接器本地存储目录与 manifest 检查。
- 范围说明：这是 API 版本核心链路的人工初步验收，不等同于 L5 真实业务语料验收，也不覆盖 Windows 实机、MCP 实栈或中心安装器；第 3 节未完成项仍然有效。

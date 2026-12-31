# feedstock 当前验收记录

> 范围：当前版本（连接器 Go 两二进制交付、MCP 5 工具与唯一 agent 接入指南、中心离线镜像唯一安装、Web 主流程名称展示）的验收结论、自动化门禁与未完成项。
> 自动化验收环境：Linux 本机（Docker 29.7.2 / Docker Compose v5.5.0 / OpenSSL 3.0.2）；全量 E2E 按设计重置并重建开发栈 `feedstock`（8443）；中心/连接器离线包与安装器验证使用独立临时项目、端口与工作目录并自清理。
> 人工验收环境：`tmp/acceptance/feedstock-demo`（https://localhost:8543），不随自动化或开发提交创建、更新或重置。
> 验收证据只保留结论、版本、环境、命令、夹具标识与脱敏结果，不记录真实原文与凭据；历史重跑过程由 git 保存。

## 0. 2026-12-30 三设备全流程验收

- **环境**：3 台设备——1 台 Linux 部署中心，2 台 Windows 分别部署数据接入节点与数据获取节点。
- **结果**：三台设备完成部署与联通；实际数据链路经 TLS 加密；连接器证书由部署 CA 签发并完成信任校验。
- **覆盖**：中心安装与运行、两个 Windows 连接器节点的安装/首次 setup/CA 信任、连接器证书签发、跨设备数据接入、数据获取节点取数。
- **结论**：跨设备真实多机主链路、Windows 实机主流程（安装、CA 信任、接入、取数）与 TLS 加密数据链路验收通过。
- **未在此次记录中逐项确认**：NAT/防火墙/DNS 复杂网络穿越、Windows 托盘、全局 CLI PATH/指针 ACL、卸载/多实例、本地 `/mcp`/`mcp config`/`ca` 命令、真实 root/免密 sudo 自动写入系统信任、反向代理/TLS 终止、CRL/OCSP、CA 轮换、systemd/Windows Service。
- **口径说明**：该次验收针对当时交付的 Windows 安装包（连接器为内置 Node 运行时实现）。该阶段交付的 Go 三二进制 Windows 包已完成 Linux 侧的包结构、`RELEASE-INFO`/`SHA256SUMS`、PE 头、脚本与编码静态检查；Go 包的 Windows 实机安装/CA 信任/接入/取数主链路需按 [windows-connector-acceptance.md](windows-connector-acceptance.md) 复验，复验完成前不宣称 Go 版 Windows 全清单或主链路实机通过。

## 0.1 2026-12-31 Agent CLI 合并与 MCP 数据接入指南验收

- **交付**：连接器收敛为两个 Go 二进制：`feedstock-connector`（运行时/运维/全局 CLI/实例控制，不再提供 `ingest`/`download`）与 `feedstock-connector-agent`（宿主机 agent CLI：`guide`/`validate`/`ingest`/`download`，实例只由 `--work-root <数据目录>` 选择）；移除 `feedstock-connector-ingest`/`feedstock-connector-download`、旧直跑/实例调试模式与独立数据治理 SKILL 包；MCP 扩展为 5 工具（3 中心 + 只读 `feedstock_get_ingest_guide`/`feedstock_get_ingest_work_root`）；唯一精简 agent 指南源为 `src/internal/agentguide/guide.md`（CLI 与 MCP 共用）；离线预检迁入 Go 并替代 Python 检查脚本；容器工作根由 Compose 注入 `FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}`；升级清理旧 agent 工具与旧 `skills`（含 `<data>/skills`），卸载清理 `<install>/skills` 与旧 agent 工具残留。
- **环境与隔离**：Linux 本机（Docker 29.7.2 / Docker Compose v5.5.0 / OpenSSL 3.0.2 / Go 1.23.6 / 项目 Python 3.12 / Chrome）；验证基线 `engineering/binary-delivery` @ `c28d0d8`；全量 E2E 按设计重置开发栈 `feedstock`（重置前为上一阶段自动化 E2E 遗留测试数据，已备份至 `tmp/backup-pree2e-20261231/`）；人工验收环境 `tmp/acceptance/feedstock-demo`（8543）与基线栈未触碰。
- **全量 E2E 与门禁**：`bash scripts/e2e.sh --with-gates` → **exit 0，全绿**。重置 → dev-up → 后端 E2E **63/0**（32.8s）→ 连接器包构建/解压/临时工作根 `validate`+`ingest` 冒烟通过 → Web E2E **16/0**（288s）→ 日志敏感扫描 **0 命中** → docs（80 Markdown/893 链接；README 91/120、AGENTS 100/180 行）、部署静态、Go 集成（`tests/center` 等全绿）、契约与生成物（254 契约测试 + 向量）、embedding pytest（**69 passed / 5 skipped**：真实模型未缓存的用例按设计跳过）、Web check（typecheck + 90 单测 + build）全部通过。
- **安装器/部署实栈**：`bash scripts/e2e-installers.sh --center-port 9143 --connector-port 9647` → **exit 0**：5 个连接器分项脚本（中心 CA 信任/独立包/容器安装器/Windows 静态/包内容）通过；部署验证 **30/0**；敏感扫描 188 目标/16 已知秘密/5 类模式 0 命中；清理无残留，开发/人工验收/基线栈保持健康（默认 9644–9646 当时被本机其他进程占用，故使用非保留端口 9647/9648）。`bash scripts/e2e-offline-packages.sh` → **exit 0**：容器离线包（11 文件）安装/升级/卸载、容器 `FEEDSTOCK_CONNECTOR_WORK_ROOT`/工作根、混合 `/data`+宿主路径 `ingest` 与 `.ingest-tmp`、MCP 5 工具/本地最小包络、agent CLI `download`、CA、敏感扫描 102 目标与 agent 输出 21 段 0 命中；清理完成。
- **连接器包**：Linux 独立包 **8 文件 / 5,844,499 B**、Windows zip **19 文件 / 6,009,615 B**、Linux 容器离线包 **11 文件 / 49,332,102 B**；均含 `RELEASE-INFO`（`0.2.0-c28d0d84a`）与 `SHA256SUMS`、两二进制（Windows 两 `.exe`），无 Node/可读源码/实现文档/旧 helper/`skills/`/旧二进制。
- **临时混合多实例验证（一次性，未提交长期测试）**：同一宿主机独立包实例（alice，9744/9745）与容器实例（bob，`feedstock-mixed-container`，9746/9747）连接同一临时中心（`feedstock-mixed-center`，9343）；两实例经各自 MCP 获得同一指南与不同宿主工作根（容器返回宿主数据目录而非 `/data`）→ 宿主机 `feedstock-connector-agent --work-root` 完成 `validate`/`ingest`（独立包直读、无 `.ingest-tmp`；容器混合 `/data`+宿主路径复制/改写/清理）→ 各自 MCP 检索/详情命中且归属正确；缺 env 容器返回 `mcp.work_root_unavailable` 且指南/中心工具可用；无效工作根与业务凭据脱敏符合预期；临时资源全部清理，未触碰开发/人工验收/基线栈。
- **代码审查**：按 Standards/Spec 双轴审查 `2b1b71d..46683ed`；硬发现（E2E 工作根 `connector-data` 路径、工作根环境变量规范与永不返回 `/data`、agent CLI 配置校验复用连接器 `config.Parse`、卸载 `<data>/skills` 文档口径）已修复并合入（`c28d0d8`）。
- **未完成人工项**：Windows 两二进制包实机安装/CA 信任/接入/取数及托盘/全局 CLI PATH/指针 ACL/卸载/旧 Node 同目录升级；Linux 真实 root/免密 sudo 系统信任成功路径；L5 真实业务语料检索验收；其余见第 3 节。

## 1. 自动化门禁与复跑命令

以下命令均在仓库根执行；连接器构建/测试/打包不需要 Node/npm，Node 仅用于 Web/中心构建与 Web 测试。**最终全量验收结果以收尾运行记录为准**（本节只定义门禁、命令与覆盖范围，不保留历史重跑记录）。

| 门禁 / 专项 | 命令 | 覆盖范围 |
| --- | --- | --- |
| 连接器/agent Go 测试 | `bash scripts/run.sh go test ./src/internal/connector/... ./src/internal/agentguide/... ./src/internal/agentcli/... ./src/cmd/feedstock-connector/... ./src/cmd/feedstock-connector-agent/... -count=1` | 配置/校验/问题映射、存储与崩溃恢复、接入正负向/并发、取数/CORS、心跳、本地 MCP 协议/认证/Host/超时/脱敏、五工具/本地只读包络/工作根解析与容器 env、唯一 agent 指南内容与 embed、agent CLI（`guide`/`validate`/`ingest`/`download`、`--work-root`、Go 预检、容器 `/data` 映射与 `.ingest-tmp`、自身凭据脱敏）、setup（交互/非交互、CA/TLS、所有权、系统信任）、全局 CLI/实例控制（实例选择、指针、status/info JSON、启停/卸载、旧 agent 工具/`skills` 清理）、`mcp config`、打包内容/版本辅助逻辑 |
| 连接器两二进制构建 | `bash scripts/build-connector-binaries.sh` | Linux/Windows x64 `CGO_ENABLED=0` 构建两二进制、版本/commit 注入（agent CLI 同版本源）、失败不留半成品 |
| 连接器包与内容门禁 | `bash scripts/package-connector.sh` + `bash tests/connector/test-package-content.sh` | Linux 独立包（8 文件）/Windows zip（19 文件）：两二进制（Windows 两 `.exe`）、`RELEASE-INFO`、`SHA256SUMS`、`sha256sum -c`、禁止项（Node/源码/实现文档/旧 helper/`skills/`/旧二进制）、体积；`--smoke` 以临时工作根调用 agent CLI `validate`+`ingest` 冒烟 |
| 容器离线包 | `bash scripts/package-connector-container.sh` + `bash tests/connector/test-package-content.sh` | Go 多阶段镜像（两二进制/入口/非 root/无 Node）、离线镜像与 11 文件包清单、`RELEASE-INFO`/`SHA256SUMS`、`FEEDSTOCK_CONNECTOR_WORK_ROOT` 注入 |
| 安装器与 Windows 静态 | `bash tests/connector/test-standalone-install.sh`、`bash tests/connector/test-container-install.sh`、`bash tests/connector/test-windows-files.sh` | 独立包/容器包安装/升级/卸载、全局 CLI 与指针、两二进制入口与版本、`.ingest-tmp`、MCP 五工具/工作根、`mcp config`/agent `download`、旧 agent 工具与升级 `skills` 清理、Windows 包资产与安装器/卸载器静态契约（独立包用真实包+fake 中心；容器包用真实 Docker+fake 中心+隔离项目/目录/端口；系统信任 fake root/命令；不触碰开发栈、人工验收环境与宿主信任） |
| 中心信任 | `bash tests/connector/test-center-ca-trust.sh` | 中心安装器信任分支（fake root/PATH；独立 SKILL 包已退役） |
| 中心 Go/集成测试 | `PG_PORT=55439 bash tests/center/run.sh -count=1 ./...`（或 `bash tests/center/run.sh`） | 中心 API、权限/审批/审计、人读名称增补（可见性/隐藏资源不泄露）、检索、迁移与集成 |
| 契约与生成物 | `bash scripts/contract-check.sh` | OpenAPI/JSON Schema 校验、SDK 生成物无漂移、跨语言快照向量 |
| 部署实栈（中心 + 独立连接器包） | `bash scripts/e2e-installers.sh` | 中心离线镜像包安装（无 Node/外置 Web、嵌入 Web、CA/签发/组织 CA、重跑保留数据）与连接器独立包安装/升级/卸载、全局 CLI、`setup`/`health`/`serve`、agent CLI `--work-root` `validate`/`ingest`/`download`、ticket 取数、本地 `/mcp` 五工具（本地 guide/root 最小包络）、`mcp config`、`ca`、旧残留清理、敏感扫描与清理 |
| 部署实栈（容器离线包） | `bash scripts/e2e-offline-packages.sh` | 中心与连接器容器离线包安装/升级/卸载、host 网络、`FEEDSTOCK_CONNECTOR_WORK_ROOT` 与工作根（非 `/data`）、混合 `/data`+宿主路径 `ingest`/`.ingest-tmp` 复制改写清理、本地 `/mcp` 五工具、`mcp config`、agent `download`、`ca`、敏感扫描与清理 |
| 后端 E2E | `bash scripts/e2e-backend.sh --fresh`（或由 `e2e.sh` 驱动） | 真实 Compose 栈 + 两 Go 二进制 + 工作根夹具：账号/权限/审计、接入（含预检阻断）、检索、授权与取数、MCP 五工具、agent CLI 下载、离线与恢复、日志/输出敏感扫描；产出 `tmp/e2e/e2e-state.json` 与 `connector-data/` 工作根 |
| Web 检查 | `cd web && npm run check` | typecheck + 单测（格式化、授权资源解析、用户选择器、校验、权限）+ build |
| Web E2E | `bash tests/web/run.sh` | 真实栈 Playwright：登录/PKCE、PAT/连接器（名称创建与详情）、发现、管理、申请-审批-下载、用户/组/审计（名称主展示、详情、授权选择器、审计高级筛选） |
| 全量 E2E + 门禁 | `bash scripts/e2e.sh --with-gates` | 重置开发栈 → 后端 E2E → 连接器包+冒烟 → Web E2E → 日志敏感扫描 → docs/部署静态/Go 测试/契约/embedding/Web 检查 |
| 文档与差异 | `bash scripts/check-docs.sh`、`git -c core.whitespace=cr-at-eol diff --check` | README/AGENTS 入口预算与全部 Markdown 相对链接；空白/行尾差异 |

> 以下 1.1–1.2 为上一阶段（Go 三二进制交付）的收尾证据（保留原文）；本阶段（两二进制/五工具/唯一 agent 指南）结果见第 0.1 节。

### 1.1 收尾验收结果

收尾提交：`d5a7725`（`engineering/binary-delivery`）；环境：Linux 本机（Docker 29.7.2 / Docker Compose v5.5.0 / OpenSSL 3.0.2 / Go 1.23.6 / 项目 Python 3.12 / Chrome）。

- **全量 E2E**：`bash scripts/e2e.sh --with-gates` → **exit 0，全绿**。重置 → dev-up → 后端 E2E **60/0**（30.6s）→ 连接器包构建/解压/启动接入冒烟通过 → Web E2E **16/0**（535s）→ 日志敏感扫描 0 命中 → docs、部署静态、Go 集成（`tests/center`）、契约与生成物、embedding、Web check 全通过。
- **安装器/部署实栈**：`bash scripts/e2e-installers.sh`（6 个连接器分项脚本 + 部署验证）**29/0**；`bash scripts/e2e-offline-packages.sh --rebuild` **通过**（容器包 12 文件、镜像无 Node/非 root/三二进制/Go health、安装/升级/卸载、MCP、ingest、宿主侧 download、ca、敏感扫描 0 命中）。
- **连接器包与安装器分项**：`test-standalone-install.sh` **173/0**；`test-container-install.sh` **100/0**（真实 Docker + fake 中心）；`test-package-content.sh` **20/0**（Linux 9 文件、Windows 20 文件、容器 12 文件）；`test-windows-files.sh` **474/0**（含 Windows zip 条目/PE/禁止项）；`test-center-ca-trust.sh` **72/0**；`test-skill-package.sh` 通过。
- **包体积**：Linux 独立包 **8.23 MB / 9 文件**、Windows zip **8.46 MB / 20 文件**、Linux 容器离线包 **约 56.5 MB / 12 文件**（含 Go 镜像）；三包均含 `RELEASE-INFO` 与 `SHA256SUMS`，无 Node/JS/TS 源码、测试、实现文档、旧 helper、`skills/`。
- **Web 与前端**：`npm run check` typecheck + **90** 单测 + build 通过；Web E2E **16/0**（真实栈、Go 状态/测试连接器）。
- **环境备注**：Web E2E 在并发 Docker 网络活动期间曾出现 Chrome `ERR_NETWORK_CHANGED` 暂态（与 [web.md](web.md) 记录一致）；串行最终 `e2e.sh --with-gates` 全绿。真实 Windows 机与真实 root/sudo 系统信任仍按第 3 节人工验收，不在本自动化结果内。
- **基线互操作**：Go 连接器 `serve` + ticket 取数对冻结基线中心的集成验证通过（临时证据，用于确认 Go 与冻结实现的协议互操作）；最终以本分支实栈门禁结果为准。

### 1.2 产物与隔离

- 产物位于 `tmp/connector-binaries/`、`tmp/connector-package/`（含 `package-info.txt`、`RELEASE-INFO`/`SHA256SUMS`）、`tmp/connector-container-package/`、`tmp/center-package-offline/`、`tmp/skill-packages/`、`tmp/logs/e2e-run/`、`.browser-tmp/out/`；`tmp/` 与 `.browser-tmp/` 已 gitignore，不提交、不外传。
- 部署/离线实栈使用工作目录内隔离 `HOME`/`XDG_CONFIG_HOME`/`XDG_DATA_HOME`/`--cli-dir`，不写真实 `~/.local/bin`、`~/.config/feedstock-connector/current`、`/usr/local/bin`；验证结束后清理临时容器/网络/卷/镜像与工作目录。`mcp config` 输出按设计含 PAT，不写入日志/捕获文件；复跑时不要重定向到仓库或共享日志。
- 系统信任自动化使用 fake root/PATH 与 fake 命令，不读写真实 `/etc`/`/usr` 或系统证书存储；真实 root/免密 sudo 与 Windows 管理员证书存储成功路径留人工验证。
- 复跑前确认 `9143/9644/9645`（独立包）、`9153/9654/9665`（离线包）及开发/人工验收端口无冲突；不要与开发栈或人工验收环境共用 Compose 项目；全量 E2E 会重置开发栈，需与开发栈使用协调。

## 2. 当前验收范围

- 账号、登录、强制改密、个人访问令牌、用户组与访问控制；审计范围、来源网络与脱敏。
- 连接器申请、凭据、状态上报、离线判定与取数；连接器可选人读名称与创建请求体；未命名回退。
- 项目快照接入、幂等、失败回滚、原子切换、密级与可见性规则；serve 进程内项目锁；容器 `ingest` 的 `.ingest-tmp` 复制/路径改写/清理与路径安全校验（不挂载宿主源文件、无 `--direct`、不写 `storage/locks`）。
- 精确过滤、关键词/语义/混合检索；中文词法归一化、名称/标签/路径多 token 覆盖、摘要关键词 CJK 二元 n-gram + BM25；当前语义仅覆盖中文。
- 访问申请、审批、授权、撤销、过期、批量授权与授权管理权；授权/待办响应的人读名称、创建者与申请期限（仅可见对象）。
- 一次性取数凭证的签发、核销、直连连接器下载与完整性校验；无下载回执。
- Web 管理台、待办、授权、连接器、用户组、个人令牌与审计页面；主流程名称展示、原始 ID 收进详情/高级筛选、授权资源选择器、审计 `actor_username` 主筛选；审计显示名与 `actor_username` 过滤。
- 连接器内嵌本地 MCP：同进程独立 HTTP 回环端口 `POST /mcp`、仅 IPv4 回环、Host 白名单、连接器 PAT、五工具（检索/项目详情/访问申请 3 个中心工具 + 只读 `feedstock_get_ingest_guide`/`feedstock_get_ingest_work_root` 2 个本地工具；本地工具最小包络与工作根解析）、服务端裁决、最小披露、无下载工具、无治理写操作、无独立进程/stdio/共享 HTTP/远端；HTTPS 端口不提供 `/mcp`；`initialize.instructions` 强调 feedstock 数据接入并引导指南/工作根/宿主机 agent CLI，不含自身凭据/CA；`mcp config` 指引宿主机 agent CLI 下载与 `ca trust`。
- 宿主机 agent CLI：`feedstock-connector-agent`（`guide`/`validate`/`ingest`/`download`），仅由 `--work-root <数据目录>` 选择实例；`guide` 输出唯一指南，`validate` 离线预检，`ingest` 自动预检后提交（容器 `/data` 映射与 `.ingest-tmp`），`download` 按中心 ticket 直连连接器并校验 SHA-256 后原子落盘；自身凭据/配置/CA 不出现在输出；无旧二进制、直跑/实例调试模式或旧参数入口。
- `mcp_listen_port` 配置与默认推导、`setup`/安装器 `--mcp-port`/`CONNECTOR_MCP_PORT`、升级/重装保留、多实例独立端口、端口占用启动失败；`mcp config`（HTTP URL、`--client` 可直接粘贴并驱动 `/mcp`、`--json` 9 字段与 CA 保留、`--home`/离线/PAT 缺失/未 setup/旧配置推导/非法端口/互斥）；`info` 的 `mcp_url`、`status --json` 8 字段。
- 部署 CA 系统信任默认处理与手动 CLI：`feedstock-connector ca download`/`ca trust`（宿主侧；实例/中心获取、`--out`/`--force`/`--yes`/`--json`、退出码、手工命令、`--home`、不要求连接器运行）、安装器/`setup` 的检查/确认/安装/复检/跳过/失败继续与 `install.env` 状态；不提供 `ca status`、不恢复 Web CA 页面、不修改浏览器 NSS。
- 连接器 Go 两二进制交付与最小包：`feedstock-connector`（`serve`/`setup`/`health`/全局 CLI/实例控制/`mcp config`/`ca`，不含 `ingest`/`download`）与 `feedstock-connector-agent`；Linux 8 / Windows 19 / 容器 11 文件，含 `RELEASE-INFO`/`SHA256SUMS`，无 Node/可读源码/实现文档/旧 helper/`skills/`/旧二进制；`health --config` 探测与 Compose healthcheck。
- 数据治理与 agent 指南：唯一精简指南源 `src/internal/agentguide/guide.md`（CLI 与 MCP 共用）；`docs/data-governance.md` 保留人类/所有者完整规范；离线预检由 `feedstock-connector-agent validate` 提供，不提供跳过开关；不再独立分发 SKILL 包。
- 连接器全局 CLI、统一实例控制入口、当前实例指针与 PATH/冲突处理；Linux 容器离线包与独立包、Windows 安装包与托盘应用的安装/升级/卸载；升级清理旧 `skills`（含 `<data>/skills`）与旧 agent 工具，卸载清理 `<install>/skills` 与旧 agent 工具残留；连接器包不含 `skills/`；旧 Node 安装同目录升级由安装器清理旧运行时/`dist/`/旧 helper 并保留 `data/`。
- 中心 Linux 离线镜像安装/更新包（Web 产物嵌入二进制、运行镜像无 Node/外置 `web/dist`、安装器只接受离线镜像包）、自签部署 CA/组织 CA、连接器证书自动签发、CA 指纹与系统信任处理、禁用签发拒绝、重跑保留数据。
- 连接器终端 `setup`（交互/非交互、引导模式、所有权、CA 指纹核对、系统信任、自动签发/已有证书、PAT 文件）、Linux/Windows 包与 `serve`/`health`/`ingest`/ticket 取数。
- Docker Compose 本地栈、独立演示部署（双连接器显式 MCP 端口）、本地验收脚本与文档入口门禁。

## 3. 当前未完成项与人工验收项

- **Windows 连接器实机验收**：2026-12-30 三设备验收已覆盖当时 Windows 安装包（Node 实现）的安装、CA 信任、接入与跨节点取数主链路（见第 0 节）；当前 Go 两二进制 Windows 包需按 [windows-connector-acceptance.md](windows-connector-acceptance.md) 复验同目录升级（旧 Node 安装→Go）、托盘、全局 CLI PATH、指针 ACL、卸载/多实例、本地 `/mcp`/`mcp config`/`feedstock-connector-agent` 的 `download`/`ca` 命令与管理员权限证书存储；自动化只做结构/静态检查。全清单完成前不宣称 Go 版 Windows 已通过。
- **系统信任写入成功路径**：真实 Linux root 或免密 `sudo` 下把部署 CA 写入系统信任并复检成功的路径，以及交互式 `sudo` 密码输入，需在具备权限的目标主机补测；自动化使用 fake root、fake `sudo`、宿主信任命令守卫覆盖已信任、失败、无权限、真正跳过、EOF 与手工命令分支，不修改宿主信任；中心安装器信任分支由 `test-center-ca-trust.sh` 隔离单测覆盖。
- **L5 真实业务语料检索验收**：尚未使用真实业务语料完成检索质量验收；合成演示/挑战/留出集与 Ecom 公开集不能冒充领域验收通过。
- **新代码在 Ecom 公开集的直接验证缺口**：EcomRetrieval 复跑使用既有离线脚本，不经过中心 Go 新词法/摘要关键词实现，且 Ecom 仅商品标题；新代码对 Ecom 的直接影响未做 live 重测，列为剩余风险。
- **首次接入归属的服务端校验缺口**：`setup` 复用已有连接器时强制校验 owner 与登录账户一致，但中心 `POST /api/v1/connector/ingest` 只校验连接器凭据与有效用户身份，不额外做服务端“连接器 owner == PAT 所属用户”校验；首次接入的项目 owner 归属由流程与 `setup` 约束保证，接入后应按 [docs/data-governance.md](data-governance.md) 第 7.1 节核对项目 `owner`。
- **连接器与安装器边界**：项目锁仅在 serve 进程内，同一 `storage_dir` 不支持多个常驻连接器或跨进程共享写入；容器 `ingest` 复制源文件到 `data/.ingest-tmp/` 会带来额外磁盘/耗时（磁盘不足/复制失败在提交前报错并清理；`.ingest-tmp` 空根保留，超过 1 小时且无存活持有进程的残留由 `start`/`setup` 清理，PID 复用保守保留）；`.download-tmp` 已退役，下载由宿主机 agent CLI（`feedstock-connector-agent download`）直接落盘；容器 `download` 不经过一次性容器。`validate` 不读 PAT/CA；容器 `/data` 路径在提供同一 `--work-root` 时映射核对 `content_hash`，未提供时给 `[INFO]` 非阻断提示并在 `[OK]` 标明未离线核对（`ingest` 始终映射并核对）。磁盘不足/复制失败与 root 安装 `chown` 由测试 stub/fake 覆盖，未在真实 root 安装实跑；同版本容器升级可能保持同一容器；交互式 TTY 安装/setup 仅由 `tests/connector/test-*.sh` 的伪 TTY 覆盖部分分支；卸载在指针缺失/无效/指向其他安装时保守保留 CLI/指针，需按提示确认无其他实例后手动清理；Go 两二进制 Windows 包实机升级/卸载行为待人工确认。
- **MCP 边界**：MCP 仅用于连接器主机本地的单用户 agent/CLI（共享同一连接器 PAT 身份）；不提供独立 MCP 进程、stdio、共享 HTTP 多用户部署、远端 MCP/远端文件系统/远端下载交付（不属于设计，不列为待办）；MCP 仅监听 `127.0.0.1:<mcp_port>`，非 loopback 请求在 TCP 层即不可达，由 `ss` 监听地址、非 loopback 连接拒绝、容器 host 网络实栈与单测分类覆盖；`[::1]:<mcp_port>` 仅作为 Host 白名单兼容项，实际监听仍为 IPv4 回环；`request_access` pending 成功流程由 `e2e-installers` 两用户/L2 场景覆盖；1 MiB 请求体上限与分块超限、PAT 文件不可读/悬空或目录符号链接/内部空白/含控制字符/>4096 字节、自定义 `storage_dir` 的 PAT 路径、中心 15 秒总超时（慢滴流响应）与客户端断连取消、`2026-07-28` 无握手修订回退、未知/畸形信封、重复/并发请求等边界由连接器 Go 测试覆盖，未在真实安装栈逐项重复；1 GiB 下载上限以超限 `Content-Length` 用例覆盖，未构造真实 >1 GiB 流式响应；审批/拒绝/撤销/过期由中心/后端 E2E 覆盖，MCP 不提供审批入口；本地 guide/root 工具不调用中心、不产生业务查询/审计，由 Go 测试与部署/混合实栈断言；容器缺 `FEEDSTOCK_CONNECTOR_WORK_ROOT` 时 root 返回 `mcp.work_root_unavailable`（不返回 `/data`）且指南/中心工具仍可用；Windows 上的 `/mcp`/`mcp config`/agent `download`/`ca` 实机仅静态/单测覆盖，待实机验证。
- **CA 与 CLI 边界**：不提供 CA 上传/轮换/私钥管理界面或 API；不修改浏览器独立 NSS 信任库，浏览器可能需重启或单独导入；`ca` 由 Go 实现直接从中心 `GET /api/v1/ca` 获取并校验 TLS/指纹（不依赖外部 curl 或 Node）；中心不可达/TLS 校验失败时退出 2 并提示；`ca trust` 交互式确认默认是、回答 `n` 与 EOF 取消由伪 TTY/交互用例覆盖；中心获取的 CA 稳定副本 `<data>/deployment-ca.crt` 为普通文件写入（失败/拒绝/非 TTY/EOF 手工命令退出后可用）；真实管理员权限下的 Windows 证书存储写入待实机验证。
- **真实环境与生产事项**：跨设备真实多机主链路与 TLS 数据链路已由 2026-12-30 三设备验收验证（见第 0 节口径）；NAT/复杂网络穿越、浏览器/Edge 人工证书信任、反向代理/TLS 终止、CRL/OCSP、部署 CA 轮换、systemd/Windows Service 未完成；`e2e-installers.sh` 与 `e2e-offline-packages.sh` 使用独立临时栈，不验证生产网络。
- **人工验收环境**：`tmp/acceptance/feedstock-demo` 不随自动化更新；人工验收仍需在明确要求时另行执行。
- **当前版本不包含**：检索 CLI、检索 SKILL、治理写操作（MCP 仅提供只读接入指引与工作根）、L3/L4 密级、SSO/MFA、字段级脱敏、项目 ZIP、断点续传、HTTP Range、取数回执、备份恢复、登录失败锁定、连接器 IP 白名单、默认 LLM 重排/查询改写/新 embedding 模型、系统配置 API/界面；独立 MCP 进程、stdio、共享 HTTP 多用户部署、远端 MCP/远端文件系统/远端下载交付、`--direct` 与宿主文件只读挂载、跨进程项目锁、`feedstock_download_file` 下载工具、独立数据治理 SKILL 包、旧 agent 二进制与直跑/实例调试模式均不提供；旧 Node 运行时/`dist/`/旧 helper/`BUILD-INFO` 等旧交付机制已退役。

## 4. 既有手工初步验收（历史记录，未在本轮重跑）

- 日期：2026-12-18；版本：`main@e4b5eea`（Git tag：`manual-acceptance-2026-12-18`）；环境：人工验收环境 `tmp/acceptance/feedstock-demo`（https://localhost:8543），基于 API 进行。
- 结果：**通过（初步）**。覆盖数据接入、项目/文件检索、所有者取数下载与 SHA-256 校验、取数凭证一次性校验、非所有者 L1/L2 权限边界、L2 申请与所有者批准、授权后取数、撤销授权后旧 ticket 与新 ticket 均被拒绝、连接器本地存储目录与 manifest 检查。
- 范围说明：这是早期 API 版本核心链路的人工初步验收，不等同于 L5 真实业务语料验收，也不覆盖 2026-12-30 三设备验收之后的 Go 连接器三二进制重写与 Web 名称展示改动；当前状态以第 0–3 节为准。

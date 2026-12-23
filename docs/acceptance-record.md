# feedstock 当前验收记录

> 验收日期：2026-12-23（连接器内嵌本地 MCP 与三工具、宿主机 CLI `download` / `mcp config`、容器 `ingest` 任务临时目录、旧独立 MCP 退役、代码评审修复、连接器包与安装器回归、全量 E2E 门禁；Asia/Shanghai，17:18–17:29）
> 验收基线：功能、测试与文档提交 `253f00cabe183460c973da98e8633100afa8b2b1`（`253f00c`，分支 `e06-review-fixes`，基于 `integration/connector-embedded-mcp@512d117`）；本提交包含评审修复（PAT 路径/符号链接统一、中心总超时与断连取消、Windows CA 可读性、`listen_host` 提示、下载错误码/1 GiB 上限契约、`request_id` 规则与文档一致化）；后续仅验收记录与题单文字补充，不改变连接器/中心包输入路径、测试行为与业务权限、审批或检索规则
> 自动化验收环境：Linux 本机（Docker 29.7.2 / Docker Compose v5.5.0 / OpenSSL 3.0.2）；全量 E2E 按设计重置并重建开发栈 `feedstock`（8443）；人工验收环境 `feedstock-demo`（8543）未更新；部署/安装器/离线包验证使用独立临时项目、端口与工作目录并自清理
> 人工验收环境：项目 `tmp/acceptance/feedstock-demo`（https://localhost:8543），本轮未创建或更新
> 验收对象：连接器 HTTPS 服务内嵌的本地 MCP（`POST /mcp`、仅同主机 loopback、连接器 PAT、三工具、无下载工具、不代理原文）、全局 CLI `download` 与 `mcp config`、容器 `ingest` 的 `.ingest-tmp` 复制/路径改写/清理与 `storage/locks` 移除、旧独立 `feedstock-mcp` 退役（`src/mcp`/`src/cmd/feedstock-mcp`/`scripts/package-mcp.sh`/`scripts/e2e-mcp.sh`/`tests/mcp` 删除）、PAT 路径与符号链接/可读性统一、中心请求总超时与客户端断连取消、Windows `mcp config` CA 可读性与 `listen_host` 提示、下载错误码/1 GiB 上限契约、Linux 容器离线包与独立包、Windows 安装包与托盘应用（结构/脚本/编码静态检查）、安装/升级/卸载、数据治理 SKILL 独立包、中心 Linux 安装器与部署 CA/签发流程回归
> 结论：**本轮分项与全量门禁全部通过（退出码均为 0）**，含 `bash scripts/e2e.sh --with-gates` 全绿（约 276s）。MCP 仅为连接器主机本地的同主机能力；不提供独立 MCP 进程、stdio、共享 HTTP 多用户部署或远端 MCP/远端文件系统/远端下载交付，这些不属于当前设计，也不列为待办。Windows 原生实机行为、系统信任安装成功路径、L5 真实业务语料检索验收、真实多机/NAT 等仍未完成；语义召回冻结门禁/公开集评测本轮未重跑（见第 1.3 节与第 3 节）。

## 1. 本轮结果

| 门禁 / 专项 | 命令 | 退出码 / 耗时 | 结果摘要 |
| --- | --- | --- | --- |
| 连接器单元/集成测试 | `cd src/connector && npm test` | 0 / 8s | 247 tests / 247 pass，0 fail、0 skipped（含 `mcp-*.test.ts`、`mcp-center.test.ts` 与 `download.test.ts`） |
| 连接器类型检查 | `cd src/connector && npm run typecheck` | 0 / 1s | 通过 |
| 连接器 shell 测试（总入口） | `bash scripts/e2e-installers.sh` 首先运行 6 个脚本 | 0 / 约 53s | 6 个脚本全部通过；单独复核断言数见下 |
| 实例控制入口 | `bash tests/connector/test-control-entry.sh` | 0 / 22s | 763 passed，0 failed（含容器 `.ingest-tmp`/`.download-tmp`、`mcp config` 离线、`listen_host` 非 loopback 提示、PAT 符号链接、`download` 未运行/覆盖/目录/清理、无 `--direct`/宿主只读挂载负向断言） |
| 全局 CLI | `bash tests/connector/test-global-cli.sh` | 0 / 8s | pass: 760，fail: 0（含 `download`/`mcp config` 帮助/参数校验/`--json` 白名单/`--home` 转发、`listen_host` 帮助提示） |
| 容器安装器/控制入口/任务临时目录 | `bash tests/connector/test-container-install.sh` | 0 / 6s | pass: 497，fail: 0（含 `.ingest-tmp` 复制改写、`.download-tmp` 校验复制、`mcp config`、无宿主源文件挂载/无 `--direct`/无 `storage/locks`） |
| 独立包安装器 | `bash tests/connector/test-standalone-install.sh` | 0 / 15s | pass: 344，fail: 0（含 `mcp config`、`download` 宿主目标/覆盖/停止提示、升级保数据） |
| Windows 模板/安装器/卸载器静态检查 | `bash tests/connector/test-windows-files.sh` | 0 / <1s | 109 passed，0 failed（含 `download`/`mcp config` 帮助、映射、`--json` 白名单、`listen_host` 提示、CA 不可读回落、PAT 严格读取、无旧独立 MCP、无秘密/PEM 字面量） |
| SKILL 独立包校验 | `bash tests/connector/test-skill-package.sh` | 0 / 1s | 全部断言通过（仅治理包、9 文件、CLI-only、停止条件、`--format tar.gz`） |
| SKILL 打包 | `bash scripts/package-skills.sh` | 0 / <1s | 仅 `feedstock-data-governance.zip`；9 文件、53,080 字节、sha256 `24a3ae2b3fb7c272a73292de601a2ff6fcad20fa9b1468ce105ca48d57289f21`（`docs/data-governance.md` 同步后重建） |
| 连接器包构建与校验 | `bash scripts/package-connector.sh`（另在 `e2e.sh` 内以 `--smoke` 重建最终产物） | 0 / 21s（`e2e.sh` 内 23s） | `verify: PASS`（Linux full-smoke + Windows 结构/哈希/条目；Windows 原生 SKIPPED）；最终产物见 1.1；`smoke: ok`、`connector_online: true`、`cli_ingest_status: unchanged` |
| 部署安装器端到端（默认） | `bash scripts/e2e-installers.sh` | 0 / 约 122s（验证 66.1s） | 27/27 用例通过（含 6 个连接器测试）；本地 MCP 端点/三工具/L2 申请、`mcp config`、`download`、PAT 生命周期；敏感扫描 133 目标 / 16 条已知秘密 / 5 类兜底模式 → 0 命中（其中 `mcp config` 8 目标仅 PAT 例外，落盘捕获已脱敏）；无残留容器/网络/卷/镜像，9143/9644 空闲；开发栈与人工验收栈保持健康；使用连接器包 Linux sha256 `859ae656…` / Windows `108b8776…`（commit `253f00c`）与中心发布包 `d0256fdd…` |
| 离线包端到端 | `bash scripts/e2e-offline-packages.sh --rebuild` | 0 / 约 177s | 重建当前 HEAD 中心离线包与容器包；离线包校验、中心安装、容器连接器安装/升级/卸载/重装、在线三态、本地 MCP（含非 loopback `172.27.152.155 → 403`）、PAT 缺失/轮换、`/data`+宿主绝对/相对+重名 `ingest`（`.ingest-tmp` 清理、无 `storage/locks`）、MCP 三工具、`mcp config`、容器 `download`（`.download-tmp` 清理）全部通过；敏感扫描 65 目标（`mcp config` 7 目标仅 PAT 例外）/ 15 条已知秘密 / 5 类兜底模式 → 0 命中；无残留离线容器/网络/项目镜像，9153/9654 空闲 |
| 全量 E2E + 门禁 | `bash scripts/e2e.sh --with-gates` | 0 / 约 276s | 全绿：reset 2s、dev-up 15s、后端 E2E 60/60（49s）、连接器包+smoke 23s、Web E2E 80s、日志扫描 0 命中、docs 检查 0s、Go 测试 72s（临时 PG 55439）、contract-check 22s、embedding pytest 3s、web check 7s；结论“全绿”；重建最终连接器包（Linux `7aa2fab3…`、Windows `97fd3672…`，commit `253f00c`） |
| 文档检查 | `bash scripts/check-docs.sh` | 0 / 1s | OK（79 个 Markdown、784 条相对链接；README 87/120 行，AGENTS 100/180 行） |
| 差异检查 | `git -c core.whitespace=cr-at-eol diff --check` | 0 / — | 通过 |

最终 HEAD 复跑（文档提交 `f0b90e4`，仅刷新验收记录；包输入与 `253f00c` 相同）：`bash scripts/e2e-installers.sh --no-build` 27/27 通过（验证 57.2s，复用最终连接器包 Linux `7aa2fab3…` / Windows `97fd3672…` 与中心发布包 `954e8a02…`；敏感扫描 133 目标 / 16 条已知秘密 / 5 类兜底模式 → 0 命中；无残留且开发/人工验收栈保持健康）、`cd src/connector && npm test` 247/247、`npm run typecheck` 通过、`bash scripts/check-docs.sh` OK（79/784）、`git -c core.whitespace=cr-at-eol diff --check` 通过；后续仅题单文字提交，不改变包输入、测试行为或业务规则。

`e2e-installers.sh` 另验证中心发布包安装、健康/证书/CA 指纹、`/api/v1/ca`、初始密码交付、启用/禁用签发、组织 CA 切换与重跑保留数据；`e2e-offline-packages.sh` 验证容器离线包的安装布局/权限、`install.env` 字段、全局 CLI/指针/PATH、`status`/`info --json` 与 `online` 三态、启停重启、升级保留 `data/` 与清理残留 `skills/`、非交互卸载拒绝、当前指针指向其他实例时保留 CLI/指针、`--purge-data --yes` 清理与从保留 `data/` 重装（含 MCP 恢复）。全量 E2E 另覆盖重置开发栈、Compose 构建与健康、后端 1–12 项、连接器包冒烟、Web Playwright、日志敏感扫描、Go 中心/集成测试、契约与生成物/跨语言向量、embedding pytest 与 Web 检查。

### 1.1 本轮产物摘要

| 产物 | 大小 / 摘要 |
| --- | --- |
| 连接器 Linux 独立包 `tmp/connector-package/feedstock-connector-linux-x86_64.tar.gz` | 41 文件；44,122,853 字节；sha256 `7aa2fab374b39949cd0d4caf9644adb2f129c19d3279ec3a5aa922b60e46a02c`；内置 Node v22.22.2；BUILD-INFO commit `253f00c`（`e2e.sh` 内最终重建；同 commit 的先前构建 `859ae656…` 已用于 `e2e-installers.sh` 27/27 复验） |
| 连接器 Windows 包 `tmp/connector-package/feedstock-connector-windows-x64.zip` | 49 文件；33,413,773 字节；sha256 `97fd367221abde86f92083831b8cf4245c78d08b7ba7b58ddfd0c41ebe03cce4`；仅结构/哈希/脚本与编码检查，原生执行未验证（`e2e-installers.sh` 使用同 commit 的 `108b8776…`） |
| 中心源码发布包 `tmp/center-package/feedstock-center-253f00cab.tar.gz` | 346 文件；6,008,102 字节；sha256 `954e8a02a132b9e2dbdfe954cc52a3122f4fc136f2fe7b11d91acc693bddd141`；commit `253f00c`（`e2e-installers.sh` 现场构建的包为 `d0256fdd…`，验证后工作目录清理） |
| 中心离线包 `tmp/center-package-offline/feedstock-center-253f00cab-linux-amd64.tar.gz` | 10 文件；390,970,578 字节；sha256 `ce94f0cd7902761ae3c672ecfdb084c37fcabf6919267bb091dd4fc49d22ec54`；`center_tar_sha256=65e2c1ad…`、`embedding_tar_sha256=333c0bd0…` |
| 连接器 Linux 容器离线包 `tmp/connector-container-package/feedstock-connector-253f00cab-linux-amd64.tar.gz` | 11 文件；70,628,753 字节；sha256 `2b556f884543ba8fc3cdf103c57b84dbcaab3ee01e4aba9dae67fb94ba00bd29`；`image_tar_sha256=8efc0cc9…`；`contents=installer-control-cli-and-image`；commit `253f00c` |
| SKILL 独立包 `tmp/skill-packages/feedstock-data-governance.zip` | 9 文件；53,080 字节；sha256 `24a3ae2b3fb7c272a73292de601a2ff6fcad20fa9b1468ce105ca48d57289f21` |

> 连接器、容器、中心与 SKILL 包哈希随构建 commit、归档时间戳与文档内容变化；同一 commit 的重复构建也可能因 `BUILD-INFO` 构建时间不同而哈希不同。复跑后以 `tmp/connector-package/package-info.txt`、`tmp/connector-container-package/package-info.txt`、`tmp/center-package-offline/package-info.txt`、各包 `BUILD-INFO.json` 与 `scripts/package-skills.sh` 输出为准；本表为最终构建结果。

### 1.2 本轮验证覆盖（MCP / CLI / 容器 ingest / 安装器 / 评审修复）

- **评审修复专项**：
  - **PAT 路径**：`/mcp`、`download`、`mcp config`、实例控制入口与 Windows 模板统一按 `connector.json` 所在目录读取 `<data>/secrets/pat.txt`；自定义 `--storage-dir`（storage 在 data 外）时 `/mcp` 与 `download` 仍读取 `<data>/secrets/pat.txt` 并忽略 storage 父目录的诱饵 PAT（`mcp-auth-local.test.ts`、`download.test.ts` 覆盖），默认布局不回归。
  - **PAT 符号链接/可读性**：统一跟随符号链接并要求最终为可读普通文件；指向可读普通文件的链接可用（含轮换即时生效），悬空链接、指向目录、不可读、为空、内部空白/控制字符、非法 UTF-8 或令牌 >4096 字节被拒绝：`/mcp` 503、`mcp config`/`download` 退出 2（`mcp-auth-local.test.ts`、`download.test.ts`、`test-control-entry.sh` 覆盖）；`setup` 正常写出的 PAT 文件可用。
  - **中心超时与取消**：中心请求改为 15 秒总超时（慢滴流响应按 deadline 中止并映射 `mcp.center_unreachable`，不再被分块续命）；客户端断连时中止进行中的中心请求、不写 JSON-RPC 响应、仅记录安全元数据，端点保持可用（`mcp-center.test.ts` 覆盖慢滴流、`AbortSignal`、真实客户端断连；`notifications/cancelled` 仍接受并忽略）。
  - **Windows `mcp config`**：CA 读取失败时 `ca_file`/`ca_fingerprint` 为 `null`；PAT 严格 UTF-8/大小/空白校验；`listen_host` 非 loopback 时 stderr 提示并写入 `instructions`（`test-windows-files.sh`、`test-control-entry.sh` 静态断言）。
  - **`listen_host` 提示**：Linux/Windows `mcp --help`、`help mcp` 说明必须覆盖 loopback；`mcp config` 在非 loopback 时 stderr 输出中文提示、`instructions` 标明本地 MCP 不可用，JSON 字段与顺序不变（`test-control-entry.sh`、`test-global-cli.sh`、`test-windows-files.sh` 覆盖）。
  - **下载错误码与 1 GiB 上限**：`spec/errors.md` 第 3.2 节新增 CLI 下载本地错误码/复用码/透传码分类、退出码与 1 GiB（1,073,741,824 字节）上限；`docs/mcp.md` 第 7 节补齐全部实际码（含 `download.write_failed`、`mcp.download_too_large`、`mcp.download_write_failed`、`mcp.center_*` 等）与上限/退出码；`download.test.ts` 新增目标非普通文件、不可读路径与只读目录失败码用例；`spec/mcp/errors.json` 仍只含 MCP 端点/工具码。
  - **`request_id`**：`/mcp` 采用连接器 `X-Request-Id` 规则（合法客户端值回显，否则 `req_<32hex>`，非 UUID v4）；工具结果/中心关联/响应头一致，中心 problem 或响应头可覆盖工具结果 `request_id`；`spec/mcp/README.md`、`docs/mcp.md`、`.scratch` 规划与测试一致。
  - **清理与文档**：移除 `DOWNLOAD_OUT_RAW`、`MCP_LOCAL_TOOL_CODES`、`toolFailureUnreachable`、`IngestService.isLocked`，`container_task_needs_chown` 复用；`download.ts` 复用共享 `sanitizeMessage` 与中心 problem 解析；`docs/data-governance.md` 改回 serve 进程内项目锁（无 `storage/locks`）；`spec/mcp/README.md` 现代修订客户端症状与 `spec/versioning.md` 节号修正；`docs/connector.md` 错误映射与 PAT 规则修正。
- **本地 MCP 端点（`POST /mcp`，连接器同端口/TLS/CA）**：`initialize` 结果与 `spec/mcp/server.json` 深度一致（`serverInfo.name=feedstock_mcp`、版本跟随连接器 `0.1.0`、instructions 指引 `feedstock-connector download --project-id <uuid> --file-id <uuid> --out <path>`）；`tools/list` 与 `spec/mcp/tools.json` 深度一致（固定顺序三工具、无 `feedstock_download_file`、无分页）；`ping`、`notifications/initialized`（202 空体）、无会话/无 SSE/无 CORS；协议版本 `2025-11-25`/`2025-06-18` 及不支持版本回退，缺失/不支持 `MCP-Protocol-Version` → `400 -32602`；无/非 Bearer/错 PAT → `401` + `WWW-Authenticate: Bearer realm="feedstock-mcp"`；任意 `Origin` → `403 access.denied`；`GET`/`DELETE`/`OPTIONS` → `405` + `Allow: POST`；`/mcp/` → `404`；`Accept`/`Content-Type`/`Content-Encoding` → `406`/`415`；非法 JSON → `400 -32700`；未知下载工具 → `200 -32602`；未知参数 → `mcp.invalid_arguments`（不访问中心）。
- **本地限制**：独立包（`listen_host=127.0.0.1`）覆盖 loopback 允许与全部鉴权/协议拒绝；容器离线包（host 网络）额外用宿主非 loopback IPv4（`172.27.152.155`，unverified TLS 仅用于观察拒绝）验证 `403 access.denied` 且不调用中心。
- **PAT 生命周期**：移走 `data/secrets/pat.txt` → `/mcp` `503 service.unavailable`，`mcp config` 与 `download` 退出 2 并提示 setup；恢复后正常；仅轮换本地 PAT 文件后旧 PAT `401`、新 PAT 可 `initialize`（端点不访问中心），恢复后旧 PAT 可用且 `online` 恢复；独立包与容器形态均覆盖。
- **MCP 三工具（真实中心/连接器）**：`feedstock_search_projects`（q 探针 + 真实检索 + tags 过滤）返回卡片与命中文件的 `connector_id`、`path`、`content_hash`、`updated_at`、`connector_online`、`classification`、`access_status`、`access_summary`；`feedstock_get_project` 返回项目与文件级溯源；`get_project` 不存在 → 工具错误 `resource.not_found`（不回显 ID）；所有者自申 → `validation.failed`/`access.denied`；`manage_grants` → `mcp.invalid_arguments`（不回显 purpose）；成功/错误均为 HTTP 200，`content[0].text == structuredContent`、`schema_version:"1"`、`request_id` 与传输/中心关联。
- **`feedstock_request_access` 申请闭环（L2）**：`e2e-installers` 用两个数据源账户与两个连接器（alice/A、bob/B）覆盖：bob 经 B 接入 L2 项目 → alice 经中心与 A 的 MCP 搜索/详情看到 `access_summary=requestable` 与 `access_status=requestable` → MCP 申请该文件 `fetch_raw` 返回 `state=pending`、`subject=alice`、`resources=[file]`、`purpose`、`expires_at`、`grant_id`；中心 `grant.request` 审计 `decision=pending`、alice 待办列表可见；A/B 连接器日志无 q/purpose/原文/PAT。容器离线包覆盖 `request_access` 错误映射（所有者自申、不可见资源、`manage_grants`）与搜索/详情成功，不重复构建第二用户/连接器。
- **MCP 日志脱敏**：连接器日志仅含 `request completed`（`path=/mcp`）与 `mcp tool call`（`tool`/`code`/`request_id`/`duration_ms`）等安全元数据；断言不含 PAT、连接器凭据、`Authorization`/`Bearer`、`jsonrpc`、请求体、`q`（含唯一探针与 `run_id`/`uniq_tag`）、`tags`、`purpose`、原文标记。
- **`feedstock-connector mcp config`**：全局 CLI `--json` 字段/顺序精确（`transport`/`url`/`headers`/`ca_file`/`ca_fingerprint`/`data_dir`/`download_command`/`mcp_servers`/`instructions`）；`url=https://127.0.0.1:<CONNECTOR_PORT>/mcp`；`headers.Authorization` 为连接器 `data/secrets/pat.txt` 同一 PAT；`ca_file`（容器把 `/data` 映射为宿主路径）与独立重算的 CA 指纹一致；`data_dir`、`download_command`、`mcpServers` 片段与说明正确；`--home`/`FEEDSTOCK_CONNECTOR_HOME`/当前指针选择（A/B 独立 URL/PAT/CA）、`--home` 不改指针；连接器停止/容器停止时仍可输出且不启动容器；人读输出含 URL、PAT（按设计明文，明确标注敏感与勿写日志/仓库）、CA、数据目录、下载命令、mcpServers 示例；未安装目录与有 `install.env`/控制入口但缺 `connector.json` 的未 setup 目录均退出 2、stdout 空、提示安装/setup、无 PAT 输出。
- **`feedstock-connector download`**：独立包与容器离线包真实取数：`--json` 单行六字段（`file_id`/`project_id`/`path`/`bytes`/`sha256`/`content_hash`，`sha256 == content_hash`）、`path` 为宿主绝对目标；目标字节、大小、SHA-256 与源一致、权限 0600、父目录自动创建、无临时文件；已存在无 `--force` 失败且保留旧目标；`--force` 覆盖；目标为目录失败；错误 `file_id` 透传 `resource.not_found` 且不回显 ID；连接器停止/未运行退出 1 并提示 `feedstock-connector start`；独立包人读中文摘要；下载后 MCP 与中心检索仍可用；输出不含 PAT、连接器凭据、ticket、`connector_url`。
- **容器 `download` 临时目录**：容器形态确认仅挂载 `data:/data`、不挂载 agent 目标目录；任务目录位于 `<data>/.download-tmp/<任务>/`，成功后（含 `--force`）、失败（已存在/目录/错误文件/未运行）后任务目录均清理（空根可保留）；目标为宿主路径且不在 `data` 内；`data` 配置/存储与 `storage/locks` 不受影响。
- **容器 `ingest` 任务临时目录**：`connector.sh ingest --help` 不再描述宿主只读挂载/`--direct`；真实请求同时含 `/data/fixture/hello.txt`、位于 data 外的宿主绝对路径、按 CLI cwd 解析的相对路径与两个不同目录同名 `dup.txt`：成功 `created`；原始请求文件字节不变；文件被复制到 `.ingest-tmp/<任务>/` 并把 `local_disk_path` 改写为 `/data/.ingest-tmp/...`（由控制入口/安装器测试与 `.ingest-tmp` 清理、请求不变性、挂载列表共同验证）；成功接入后 `.ingest-tmp` 任务目录清理（空根保留）、`data/storage/locks` 不存在；`/data`、宿主绝对、相对与重名文件 hash 均正确并检索/详情命中；`/data` 文件、宿主绝对文件与重名文件 fetch-ticket 直连下载字节/SHA-256/响应头一致；常驻连接器仅挂载 `/data`。
- **升级与重装**：独立包升级保留 `data/`、连接器身份、PAT、凭据、`INSTALLED_AT` 与全局 CLI/指针，清理旧 `skills/`，恢复 online；升级后 MCP `initialize`/`tools/list`/`search` 恢复。容器离线包升级保留 data/存储、清理旧 skills、`.ingest-tmp`/`.download-tmp` 无残留、MCP 恢复；从保留 data/ 重装后 MCP 立即恢复。
- **旧独立 MCP 退役**：`src/mcp`、`src/cmd/feedstock-mcp`、`scripts/package-mcp.sh`、`scripts/e2e-mcp.sh`、`tests/mcp` 已删除且实栈断言不存在；连接器 Linux/Windows/容器包不含旧独立 MCP/`feedstock-mcp` 文件，包含内嵌 `dist/mcp*.js`/`dist/download.js` 与 `download`/`mcp config` 脚本映射；`scripts/e2e-installers.sh`/`e2e-offline-packages.sh`/`e2e.sh` 不再引用旧 MCP 测试/脚本/包；文档、`spec/mcp/`、ADR-0013、README/AGENTS 已收口。
- **敏感扫描**：扫描器先自检（合成探针），再扫描安装器/setup/CLI/ingest/download/MCP/升级/卸载输出、MCP 工具结果、连接器日志、安装日志、`install-info.txt`、`install.env`、`center.sh` 输出与 `connector.json`（例外：允许其自身 `fsc_` 连接器凭据）；`mcp config` 输出按设计含 PAT，仅对其排除 PAT/`fspat_` 类别，且 `e2e-installers` 的落盘捕获副本已脱敏并复核所有捕获/日志文件不含 PAT 明文、`fspat_` 或私钥标记；`connector.json` 合法包含自身凭据但不含 PAT/密码/私钥/原文标记。
- **既有回归**：全局 CLI 帮助/版本/退出码、实例选择与指针权限、`use`、`status`/`info` 固定 8 字段与 `online` 三态、`start`/`stop`/`restart`/`logs`、`ingest`（独立包直接读宿主路径）、`fetch-ticket` 与直连下载、卸载保留 `data/`/`--purge-data`/其他实例保护；中心安装器健康/证书/CA 指纹/公开 `/api/v1/ca`/初始密码/启用与禁用签发/组织 CA/重跑保留数据；Windows 模板静态契约（`download`/`mcp config` 映射、无旧 MCP、无秘密/PEM 字面量）；SKILL 独立包；全量 E2E 的后端/Web/日志扫描/Go/契约/embedding/Web 检查。

### 1.3 本轮未重跑的分项

- 语义召回：冻结门禁、公开集评测（Ecom）与 embedding 评测脚本未在本轮重跑（embedding pytest 已在全量 E2E 中运行）；连接器与业务检索规则本轮未改，既有基线结论继续保留。
- 既有手工初步验收（2026-12-18）见第 5 节；本轮未重建或更新人工验收环境。
- 未在真实 Windows 主机执行安装/升级/托盘/全局 CLI PATH/指针 ACL/卸载、本地 `/mcp`/`mcp config`/`download` 等原生流程；相关项见第 3 节与人工验收清单。

## 2. 当前验收范围

- 账号、登录、强制改密、个人访问令牌、用户组与访问控制。
- 连接器申请、凭据、状态上报、离线判定与取数。
- 项目快照接入、幂等、失败回滚、原子切换、密级与可见性规则；serve 进程内项目锁（同项目 409、不同项目并行）；容器 `ingest` 的 `.ingest-tmp` 复制/路径改写/清理与路径安全校验（不挂载宿主源文件、无 `--direct`、不写 `storage/locks`）。
- 精确过滤、关键词检索、语义检索与混合检索；中文词法归一化、名称/标签/路径多 token 覆盖、摘要关键词 CJK 二元 n-gram + BM25；当前语义仅覆盖中文。
- 访问申请、审批、授权、撤销、过期、批量授权与授权管理权。
- 一次性取数凭证的签发、核销、直连连接器下载与完整性校验。
- Web 管理台、待办、授权、连接器、用户组、个人令牌与审计页面。
- 审计记录、来源网络、日志脱敏与敏感信息扫描。
- 连接器内嵌本地 MCP：同端口 `POST /mcp`、仅 loopback、连接器 PAT、三工具（检索/项目详情/访问申请）、服务端裁决、最小披露、无下载工具、无治理 MCP、无独立进程/stdio/共享 HTTP/远端；`initialize.instructions` 与 `mcp config` 指引宿主机 CLI 下载。
- 全局 CLI `feedstock-connector download`（中心详情/ticket、直连连接器取数、SHA-256、目标规则/`--force`/原子写、容器 `.download-tmp` 任务目录与宿主复制）与 `mcp config`（离线字段/CA 指纹/多实例/PAT 缺失/未 setup）；容器 `ingest` 任务临时目录；旧独立 MCP 退役。
- 数据治理 SKILL（独立包）：包结构、frontmatter、CLI-only 工作流、停止条件与辅助校验脚本。
- 连接器全局 CLI、统一实例控制入口、当前实例指针与 PATH/冲突处理；Linux 容器离线包与独立包、Windows 安装包与托盘应用的安装/升级/卸载；连接器包不含 `skills/`。
- 中心 Linux 安装器与发布包、自签部署 CA/组织 CA、连接器证书自动签发、CA 指纹与系统信任提示、禁用签发拒绝、重跑保留数据。
- 连接器终端 `setup`（交互/非交互、所有权、CA 指纹核对、自动签发/已有证书、PAT 文件）、Linux/Windows 包与 `serve`/`ingest`/ticket 取数。
- Docker Compose 本地栈、独立演示部署、本地验收脚本与文档入口门禁。

## 3. 当前未完成项与人工验收项

- **Windows 连接器实机验收**：Windows 包已完成结构/哈希/脚本与编码检查及宿主 Node 交叉验证；`download`/`mcp config` 的 PowerShell 实现、`--json` 白名单与无旧独立 MCP 仅做静态断言。尚未在真实 Windows 上执行 `.cmd`/`.ps1`、PowerShell 5.1 中文输出、WinForms 托盘、安装/升级/启动项、`setup`（含系统信任）、`serve`/`ingest`/取数、本地 `/mcp`（loopback/非 loopback、PAT、Origin、三工具）、`mcp config`（字段/离线/敏感提示）、`download`（宿主目标/覆盖/原子性）、全局 CLI 目标选择与 PATH 写入、`-CliDir`/`-ForceCli` 冲突、指针 ACL、`-Yes`/`-PurgeData`、多实例归属、卸载自删除与残留检查；按 [docs/windows-connector-acceptance.md](windows-connector-acceptance.md) 人工验收完成前不写“Windows 已验证”。
- **系统信任安装成功路径**：`--install-system-ca` 与中心安装器的 `--trust-system-ca` 在非 root/无免密 sudo 环境只验证了失败/提示路径；成功写入系统信任需在具备权限的主机补测。
- **L5 真实业务语料检索验收**：尚未使用真实业务语料完成检索质量验收；合成演示/挑战/留出集与 Ecom 公开集不能冒充领域验收通过。
- **新代码在 Ecom 公开集的直接验证缺口**：EcomRetrieval 复跑使用既有离线脚本，不经过中心 Go 新词法/摘要关键词实现，且 Ecom 仅商品标题；新代码对 Ecom 的直接影响未做 live 重测，列为剩余风险。
- **首次接入归属的服务端校验缺口**：`setup` 复用已有连接器时强制校验 owner 与登录账户一致，但中心 `POST /api/v1/connector/ingest` 只校验连接器凭据与有效用户身份，不额外做服务端“连接器 owner == PAT 所属用户”校验；首次接入的项目 owner 归属由流程与 `setup` 约束保证，接入后应按 [docs/data-governance.md](data-governance.md) 第 7.1 节核对项目 `owner`。
- **连接器与安装器边界**：项目锁仅在 serve 进程内，同一 `storage_dir` 不支持多个常驻连接器或跨进程共享写入；容器 `ingest` 复制源文件到 `data/.ingest-tmp/` 会带来额外磁盘/耗时（磁盘不足/复制失败在启动容器前报错并清理；`.ingest-tmp`/`.download-tmp` 空根保留，超过 1 小时且无存活持有进程的残留由 `start`/`setup` 清理，PID 复用保守保留）；磁盘不足/复制失败与 root 安装 `chown` 由控制入口测试用 stub/fake 覆盖，未在真实 root 安装实跑；同版本容器升级可能保持同一容器；交互式 TTY 安装/setup 仅由 `tests/connector/test-*.sh` 的伪 TTY 覆盖部分分支；卸载在指针缺失/无效/指向其他安装时保守保留 CLI/指针，需按提示确认无其他实例后手动清理。
- **MCP 边界**：MCP 仅用于连接器主机本地的单用户 agent/CLI（共享同一连接器 PAT 身份）；不提供独立 MCP 进程、stdio、共享 HTTP 多用户部署、远端 MCP/远端文件系统/远端下载交付（不属于设计，不列为待办）；`listen_host` 只绑定非 loopback 地址时 `/mcp` 不可用（预期限制，`mcp config` 给出提示）；非 loopback `403` 在容器离线包用真实 LAN 地址覆盖、独立包因 `listen_host=127.0.0.1` 未构造并由单测覆盖分类；`request_access` pending 成功流程由 `e2e-installers` 两用户/L2 场景覆盖；1 MiB 请求体上限与分块超限、PAT 文件不可读/悬空或目录符号链接/内部空白/含控制字符/>4096 字节、自定义 `storage_dir` 的 PAT 路径、中心 15 秒总超时（慢滴流响应）与客户端断连取消、`2026-07-28` 无握手修订回退、未知/畸形信封、重复/并发请求等边界由 `src/connector/test/mcp-*.test.ts` 与 `mcp-center.test.ts` 覆盖，未在真实安装栈逐项重复；1 GiB 下载上限以超限 `Content-Length` 用例覆盖，未构造真实 >1 GiB 流式响应；审批/拒绝/撤销/过期由中心/后端 E2E 覆盖，MCP 不提供审批入口；Windows 上的 `/mcp`/`mcp config`/`download` 实机、CA 不可读回落与 `listen_host` 提示仅静态/单测覆盖，待实机验证。
- **真实环境与生产事项**：跨设备真实多机/NAT 取数、浏览器/Edge 人工证书信任、反向代理/TLS 终止、CRL/OCSP、部署 CA 轮换、systemd/Windows Service 未完成；`e2e-installers.sh` 与 `e2e-offline-packages.sh` 使用独立临时栈，不验证生产网络。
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
bash scripts/package-center.sh           # 生成 tmp/center-package/，供 e2e-installers --no-build 复用

# 全局 CLI / 实例控制入口 / 安装器 / SKILL 包测试（仓库根）
bash tests/connector/test-global-cli.sh
bash tests/connector/test-control-entry.sh
bash tests/connector/test-container-install.sh
bash tests/connector/test-standalone-install.sh
bash tests/connector/test-windows-files.sh
bash tests/connector/test-skill-package.sh

# 真实部署与离线包实栈（独立项目/端口/目录，默认自清理；不要与开发栈/人工验收环境重叠）
bash scripts/e2e-installers.sh           # 先跑 6 个连接器测试，再验证中心安装器 + 连接器独立包（含 /mcp、mcp config、download、L2 申请）
bash scripts/e2e-installers.sh --no-build  # 复用 tmp/center-package 与兼容的连接器包快速复跑
bash scripts/e2e-offline-packages.sh     # 验证连接器容器离线包与中心离线包；必要时 --rebuild

# 全量验收（会重置开发栈数据卷与 tmp/e2e，不要在有价值数据上运行；不要与上述实栈并行）
bash scripts/e2e.sh --with-gates         # 后端/连接器包冒烟/Web/日志扫描 + docs/Go/契约/embedding/Web 检查

# 文档入口与链接
bash scripts/check-docs.sh
```

- 全量验收 `bash scripts/e2e.sh --with-gates` 会重置开发栈 `feedstock` 的数据卷并重建 Compose；分项命令见 [docs/deployment.md](deployment.md) 第 8.4 节。`scripts/e2e.sh` 与 `scripts/dev-up.sh` 不更新人工验收环境 `tmp/acceptance/feedstock-demo`。
- 本轮产物位于 `tmp/connector-package/`、`tmp/center-package/`、`tmp/center-package-offline/`、`tmp/connector-container-package/`、`tmp/skill-packages/`、`tmp/logs/e2e-run/`；`tmp/` 已 gitignore，不提交、不外传。
- 部署/离线实栈使用工作目录内隔离 `HOME`/`XDG_CONFIG_HOME`/`XDG_DATA_HOME`/`--cli-dir`，不写真实 `~/.local/bin`、`~/.config/feedstock-connector/current`、`/usr/local/bin`；验证结束后清理临时容器/网络/卷/镜像与工作目录。`mcp config` 输出按设计含 PAT，不会被写入日志/捕获文件；复跑时不要把其输出重定向到仓库或共享日志。
- 复跑前确认 `9143/9644`（独立包）、`9153/9654`（离线包）及开发/人工验收端口无冲突；不要与开发栈或人工验收环境共用 Compose 项目；全量 E2E 会重置开发栈，需与开发栈使用协调。
- 连接器包复用/兼容检查覆盖 `src/connector`、`scripts/install-connector*.sh`、`scripts/connector-control.sh`、`scripts/connector-cli*.sh`、`scripts/package-connector*.sh`、`docker/connector*`、`docs/connector*.md`、`docs/mcp.md`、`docs/center-install.md` 等当前源码/文档；任一变化需重建相应包（`--no-build` 会直接失败并提示）。

## 5. 既有手工初步验收（未在本轮重跑）

- 日期：2026-12-18。
- 版本：`main@e4b5eea`（Git tag：`manual-acceptance-2026-12-18`）。
- 环境：人工验收环境 `tmp/acceptance/feedstock-demo`（https://localhost:8543），基于 API 进行；本轮未创建或更新该环境。
- 结果：**通过（初步）**。
- 覆盖链路：数据接入、项目/文件检索、所有者取数下载与 SHA-256 校验、取数凭证一次性校验、非所有者 L1/L2 权限边界、L2 申请与所有者批准、授权后取数、撤销授权后旧 ticket 与新 ticket 均被拒绝、连接器本地存储目录与 manifest 检查。
- 范围说明：这是 API 版本核心链路的人工初步验收，不等同于 L5 真实业务语料验收，也不覆盖 Windows 实机、连接器内嵌本地 MCP 实栈或中心安装器；第 3 节未完成项仍然有效。

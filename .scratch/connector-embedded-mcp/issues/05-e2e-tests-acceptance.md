Status: done
Type: task
Area: integration
Blocked by: 01, 02, 03, 04
Write scope: `tests/deploy/**`、`scripts/e2e-installers.sh`、`scripts/e2e-offline-packages.sh`、`scripts/e2e.sh`（如需）、`tests/connector/README.md`（如需）、`docs/acceptance-record.md`、`.scratch/connector-embedded-mcp/issues/05-e2e-tests-acceptance.md`

# 05 测试/实栈门禁与验收记录

## 背景

按 `.scratch/connector-embedded-mcp/spec.md`（先完整阅读），T01–T04 已实现连接器内嵌本地 MCP、三工具、CLI `download`/`mcp config`、容器 ingest 临时目录与旧 MCP 退役/文档。本任务把这些能力纳入自动化测试与实栈门禁，更新 `tests/deploy/**`/e2e 脚本与 `docs/acceptance-record.md`，并跑通全部门禁。

前置：T01–T04 已合并；先读它们的 Comments 与当前测试脚本。T04 已改其他 docs；本任务只负责测试/门禁与 `docs/acceptance-record.md`（可最小修测试相关 `tests/connector/README.md`）。

## 交付

1. 更新部署验证与 e2e：
   - `scripts/e2e-installers.sh`、`tests/deploy/run_deploy_verification.py`、`tests/deploy/run_offline_package_verification.py`、`tests/deploy/README.md`：
     - 删除旧 `tests/mcp`/`e2e-mcp`/旧 MCP 独立进程依赖/命令；确保 e2e 入口不再引用被删资产。
     - 新增实栈断言（独立包与容器）：
       - 安装后从宿主机访问 `https://127.0.0.1:<connector-port>/mcp`：loopback 正常；非 loopback/Origin/无 PAT/错 PAT 按契约拒绝；`initialize`/`tools/list` 精确三工具（无 download）；`initialize.instructions` 指引用 CLI `download`；真实中心/连接器下 `feedstock_search_projects`/`get_project`/`request_access`（至少搜索/详情；申请可覆盖 pending/权限或复用既有授权流程）成功；无敏感日志。
       - `feedstock-connector mcp config --json`：字段/URL/PAT/CA/data_dir/download_command/mcp_servers；`--home`；PAT 缺失/未 setup 错误（可在隔离目录/失败路径覆盖）；输出含 PAT 按设计，新增敏感扫描目标需谨慎不误报（或只扫描其他日志/文件，不扫描该命令输出中的 PAT；文档说明）。
       - `feedstock-connector download`：用 MCP 搜索/详情拿到的 `project_id`/`file_id`，下载到临时目标目录，校验 SHA-256/字节与源文件一致；`--force` 覆盖/无 `--force` 拒绝；目标已存在/失败清理；容器形态验证 `.download-tmp` 临时路径与最终宿主目标、`.download-tmp` 清理、无 agent 目标目录挂载；独立包直接落盘；下载路径可用。
       - 容器 `ingest`：使用宿主绝对/相对 `local_disk_path` 成功接入（验证 `.ingest-tmp` 复制+路径改写+清理，无 `--direct`/宿主挂载；数据目录无 `storage/locks`）；`/data/...` 兼容（如适用）；旧 `--direct`/跨进程锁测试已移除。
       - 旧 MCP/旧 skills 无残留、连接器包内容/测试门禁更新；`e2e-installers.sh` 包复用检查覆盖新/删除的源码路径（如删除 `src/mcp` 不再导致误判；安装相关脚本/文档变更时重建）。
     - `scripts/e2e.sh` / 其它门禁若引用 `package-mcp`/`e2e-mcp`/`tests/mcp` 需清理；全量 `e2e.sh --with-gates` 在最终 HEAD 跑通。
   - 如现有 `tests/connector/test-*.sh` 已覆盖部分单测，e2e 重点覆盖真实安装/中心/连接器/CLI/MCP/下载/接入闭环；避免重复跑两套临时栈（e2e-installers 与 e2e-offline 顺序执行）。
2. 测试/门禁运行与记录：
   - `bash tests/connector/test-control-entry.sh`、`test-global-cli.sh`、`test-container-install.sh`、`test-standalone-install.sh`、`test-windows-files.sh`、`test-skill-package.sh`
   - `cd src/connector && npm test && npm run typecheck`
   - `bash scripts/check-docs.sh`
   - `bash scripts/package-skills.sh`
   - `bash scripts/package-connector.sh`
   - `bash scripts/e2e-installers.sh`
   - `bash scripts/e2e-offline-packages.sh`（必要时 `--rebuild` 构建当前 HEAD 容器包/镜像）
   - 全量 `bash scripts/e2e.sh --with-gates`（会重置开发栈 `feedstock`，允许；不要与上述 e2e 并行）
   - `git -c core.whitespace=cr-at-eol diff --check`
   - 记录退出码/耗时/脱敏摘要/包文件数/大小/sha256/敏感扫描结果。
3. `docs/acceptance-record.md`：
   - 按最终 HEAD 实测刷新：本轮连接器内嵌 MCP/三工具/CLI download/mcp config/容器 ingest 临时目录/旧 MCP 退役/连接器包/中心安装器/全量 E2E/文档/测试数量/包摘要；明确记录 MCP 测试与旧 `tests/mcp`/`e2e-mcp`/`package-mcp` 已退役；未完成项如实保留（Windows 原生实机、系统信任 root、L5 等）。
   - 不把“远端 MCP/远端文件系统/远端下载交付”写成未完成项或待办（不属于本设计）；必要时一句说明 MCP 仅同主机本地使用。
   - 不照抄旧数字；确保 `check-docs.sh` 最终通过（若最后编辑改变链接数，按最终输出修正并复跑）。
4. 发现产品/测试缺陷：优先最小修复并在 Comments 记录（改 T01–T04 代码需最小、说明）；重大缺陷回报 lead。不要用放宽断言/文档掩盖。
5. Comments 记录：改动文件、门禁命令/退出码/耗时/脱敏摘要、包摘要、失败与修复、未覆盖项、最终验收结论。提交信息中文。

## 验收

- `tests/deploy` 与 e2e 入口不再依赖旧 MCP；新增实栈覆盖 MCP `/mcp`（本地/PAT/三工具/无 download/instructions）、CLI `download`、`mcp config`、容器 ingest 临时目录/路径改写/清理、无旧 `--direct`/锁。
- 上述全部门禁在当前 HEAD 通过；`docs/acceptance-record.md` 与最终结果一致、未完成项如实；不把远端能力列为待办。
- 无秘密/大产物入库；不触碰人工验收环境。

## 验证

- 执行上述命令并记录在 Comments；`git diff --check`（含 CRLF 文件用 `-c core.whitespace=cr-at-eol`）；复核 `git diff --stat` 与秘密扫描。
- 在 Comments 给 lead 最终摘要与未完成/风险。

## Comments

### 实现记录（E05）

分支 `e05-e2e-acceptance`（基于 `integration/connector-embedded-mcp@649afa2`）。本轮把连接器内嵌本地 MCP、`mcp config`、CLI `download`、容器 `ingest` `.ingest-tmp` 与旧独立 MCP 退役纳入 `tests/deploy` 与 e2e 实栈门禁，并更新验收记录。**验收基线提交 `9985c2912fd3`**（本轮功能/测试/脚本提交）；随后仅验收记录、README 与题单文档提交（不改变连接器/中心包输入路径）。

#### 1. 改动文件

- `tests/deploy/mcp_checks.py`（新增）：本地 MCP 实栈断言辅助（`McpProbe`、`load_mcp_spec`、initialize/tools/list 与 `spec/mcp` 深度相等、三工具/无下载工具、协议版本协商、无/错 PAT、Origin、方法、`/mcp/`、媒体类型、非法 JSON、未知工具/参数、工具成功/错误封装、`mcp config` 字段断言、非 loopback 403、PAT 未配置 503、非 loopback IPv4 探测）。
- `tests/deploy/run_deploy_verification.py`：新增 case 1.8 bob 用户与 PAT；2.1 旧 MCP 资产不存在/包内嵌 MCP 与 Windows `download`/`mcp config` 映射；2.5 项目标签加入唯一 MCP 探针；2.7 MCP 端点契约；2.8 MCP 三工具真实中心（溯源/错误映射/日志无 q、tags、purpose、原文）；2.9 独立包 `download` 实栈；2.10 PAT 缺失/轮换；2.11 升级后 MCP 恢复；2.12 bob 的第二实例 + bob L2 项目 + alice 经 MCP 申请 `fetch_raw` pending + 审计/待办 + 实例选择；2.13 `mcp config`（A/B、`--home`/环境变量/指针、离线、人读敏感提示、未安装/未 setup）；2.14 卸载（原 2.9）；敏感扫描对 `mcp_config` 仅排除 PAT/`fspat_`，落盘捕获脱敏并复核所有捕获/日志文件不含 PAT 明文/`fspat_`/私钥标记；报告记录 MCP/download/config 证据。
- `tests/deploy/run_offline_package_verification.py`：容器包旧 MCP 资产与 `connector-control.sh` 当前实现检查；2.x MCP 端点（含宿主 LAN IPv4 非 loopback 403、PAT 缺失/轮换）；容器 ingest 改为 `/data` + 宿主绝对 + 相对路径 + 不同目录同名文件，验证 `.ingest-tmp` 清理、请求不变、无 `storage/locks`、无宿主只读挂载/`--direct` 帮助；MCP 三工具（搜索/详情/申请错误映射、溯源、容器日志脱敏）；`mcp config`（离线/停止、`--home`、人读敏感、未安装/未 setup、不启动容器）；容器 `download`（`.download-tmp` 校验复制与清理、六字段、`--force`/已存在/目录/错误文件/未运行、仅挂载 `/data`、宿主目标、data 不变、下载后 MCP/检索仍可用）；升级/重装后 MCP 恢复；最终扫描 `mcp_config` 仅 PAT 例外。
- `tests/deploy/deploy_helpers.py`、`scripts/e2e-installers.sh`：连接器包复用/兼容输入路径补充 `docs/mcp.md`、`docs/connector-container.md`；e2e 脚本流程说明更新。
- `tests/deploy/README.md`：重写验证矩阵（2.1–2.14、离线 MCP/ingest/config/download/升级矩阵）、隔离与敏感扫描说明、`--no-build`/`--rebuild`、已知边界（非 loopback 由离线容器覆盖、L2 申请由 e2e-installers 覆盖、Windows 原生待人工）。
- `tests/connector/README.md`（最小）：注明真实安装栈覆盖 `/mcp`、`mcp config`、`download` 与 `.ingest-tmp`/`.download-tmp`。
- `docs/acceptance-record.md`：按最终门禁刷新（仅此 docs 文件）；`scripts/e2e.sh` 无旧 MCP 引用，无需改动。
- 未修改产品实现与 `spec/mcp`、`docs/mcp.md` 等。

#### 2. 门禁结果（验收基线 `9985c2912fd3`）

| 命令 | 退出码 / 耗时 | 脱敏摘要 |
| --- | --- | --- |
| `cd src/connector && npm test` | 0 / 9s | 239 tests / 239 pass，0 fail / 0 skipped（含 `mcp-*.test.ts` 与 `download.test.ts`） |
| `cd src/connector && npm run typecheck` | 0 / 1s | 通过 |
| `bash tests/connector/test-control-entry.sh` | 0 / 22s | 745 passed，0 failed |
| `bash tests/connector/test-global-cli.sh` | 0 / 8s | pass: 757，fail: 0 |
| `bash tests/connector/test-container-install.sh` | 0 / 6s | pass: 497，fail: 0 |
| `bash tests/connector/test-standalone-install.sh` | 0 / 15s | pass: 344，fail: 0 |
| `bash tests/connector/test-windows-files.sh` | 0 / <1s | 107 passed，0 failed |
| `bash tests/connector/test-skill-package.sh` | 0 / 1s | 全部断言通过 |
| `bash scripts/check-docs.sh` | 0 / 1s | OK（79 Markdown / 783 相对链接；README 87/120、AGENTS 100/180） |
| `bash scripts/package-skills.sh` | 0 / <1s | 9 文件、53,042 字节、sha256 `82f1f296…8c83b90` |
| `bash scripts/package-connector.sh` | 0 / 21s | `verify: PASS`（Linux full-smoke + Windows 结构/哈希/条目；原生 SKIPPED）；commit `9985c2912fd3` |
| `bash scripts/e2e-installers.sh`（默认） | 0 / 116s（验证 57.2s） | 27/27 用例；敏感扫描 133 目标 / 16 条已知秘密 / 5 类兜底模式 → 0 命中（`mcp config` 8 目标仅 PAT 例外，落盘脱敏）；无残留、端口空闲、开发/人工验收栈保持健康 |
| `bash scripts/e2e-installers.sh --no-build` | 0 / 115s（验证 57.0s） | 复用中心发布包与兼容连接器包；27/27；扫描 133 目标 → 0 命中 |
| `bash scripts/e2e-installers.sh --no-build`（`e2e.sh` 重建最终包后） | 0 / 116s（验证 57.3s） | 复用最终连接器包（Linux `aabe1910…`、Windows `3748df21…`）；27/27；扫描 133 目标 → 0 命中 |
| `bash scripts/e2e-offline-packages.sh --rebuild` | 0 / 170s | 27 项检查全部 ok；非 loopback `172.27.152.155 → 403`；ingest/MCP/config/download/升级/重装/卸载通过；敏感扫描 65 目标（`mcp config` 7 目标仅 PAT 例外）/15 条已知秘密/5 类兜底模式 → 0 命中；无残留、9153/9654 空闲 |
| `bash scripts/e2e.sh --with-gates` | 0 / 279s | 全绿：reset 2s、dev-up 14s、backend 60/60（50s）、connector-package+smoke 22s、web 78s、log-scan 0 命中、docs 1s、go-test 70s、contract-check 30s、embedding 3s、web-check 7s |
| `git -c core.whitespace=cr-at-eol diff --check` | 0 / — | 通过 |

#### 3. 包摘要（最终构建，commit `9985c2912fd3`）

- 连接器 Linux 独立包：40 文件、44,119,245 字节、sha256 `aabe1910467e0a937a7c4ce00a1ba90c3958335bae99948e80ed1a3925dbd56b`（`e2e.sh` 内 `package-connector.sh --smoke` 最终重建；`verify: PASS`、`smoke: ok`、`connector_online: true`、`cli_ingest_status: unchanged`）。
- 连接器 Windows 包：48 文件、33,411,518 字节、sha256 `3748df212c9b476c3cb1d923ee1c5e7c33728b8792c41964852d0a0769a4a247`（结构/哈希/条目/模板静态检查；原生 SKIPPED）。
- 中心源码发布包：345 文件、5,999,943 字节、sha256 `4a34712c42096378c5cfffe8873f53cfd0d313dff34d861186b5069388664aca`。
- 中心离线包：10 文件、390,970,385 字节、sha256 `4d670e0c0d89ead02d424477a0c3c5bde303c2ae20e64b562ba737851ae49488`。
- 连接器容器离线包：11 文件、70,623,624 字节、sha256 `b095eec6d68fc4f21da65bd115f6c80a4e49cad7ab393475b9954503f64748f2`；`image_tar_sha256=7338dc15…`；`contents=installer-control-cli-and-image`。
- SKILL：9 文件、53,042 字节、sha256 `82f1f296…8c83b90`。
- 说明：连接器包哈希随构建时间变化；首次 `e2e-installers` 默认/`--no-build` 与离线验证使用同 commit 的先前构建（Linux `93269333…` / Windows `6f0f30f6…`），最终包由 `e2e.sh` 重建后经 `e2e-installers --no-build` 复验 27/27；离线容器包与中心离线包未受 `e2e.sh` 重建连接器包影响。

#### 4. 失败与修复（均为测试脚本/断言问题，无产品缺陷）

1. `McpProbe.tools_list()` 不接受 `authorization` 关键字 → 非 Bearer 认证用例改用 `probe.request(..., authorization="Basic …")`。
2. MCP 搜索响应命中“禁止回显”的 `mcp_tag_token`：项目标签是合法项目元数据，会随检索结果返回；修正为响应仅禁止 PAT/凭据/ticket/q/purpose/原文，`tags` 与 q 仅禁止进入连接器日志（日志断言保留）。
3. `mcp config` 的 `instructions` 不含工具名（实际为“检索/详情/申请走 MCP；下载请在本机运行 feedstock-connector download；仅同主机本地使用。”）→ 断言改为下载命令、仅同主机、检索/详情/申请与容器 `/data` 说明。
4. “未 setup”模拟目录最初只写 `install.env`，被全局 CLI 以“缺少实例控制入口”提前拒绝；补复制 `connector.sh` 后由控制入口按“尚未完成 setup（缺少 connector.json）”退出 2，符合真实未 setup 安装。
5. `docs/acceptance-record.md` 初稿出现“兼容层/旧参数别名”触发 `check-docs` 的旧方案措辞检查 → 改为“旧机制已退役”；最终 `check-docs` 通过（79/783 与记录一致）。

#### 5. 未覆盖项与边界

- Windows 原生实机（安装/升级/托盘/全局 CLI PATH/指针 ACL/卸载、本地 `/mcp`、`mcp config`、`download`）未执行，仅结构/编码/脚本静态检查。
- 非 loopback `403`：独立包 `listen_host=127.0.0.1` 无法构造真实非 loopback 连接；由离线容器包（host 网络 + 宿主 LAN IPv4，unverified TLS 仅用于观察拒绝）与连接器单测覆盖。
- `feedstock_request_access` pending 成功流程在 `e2e-installers` 用 alice/bob 两用户 + 两连接器覆盖；离线容器包仅覆盖错误映射（所有者自申、不可见资源、`manage_grants`）与搜索/详情成功，不重复第二用户/连接器；审批/拒绝/撤销/过期仍由中心/后端 E2E 覆盖。
- MCP 协议边界（1 MiB 体上限/分块超限、PAT 文件不可读/非普通文件/非法字符/>4096 字节、`2026-07-28` 无握手修订、畸形信封、中心不可达/非法响应/超时、重复/并发）由 `src/connector/test/mcp-*.test.ts` 覆盖，未全部在真实安装栈重复；本次仅发现并修正测试脚本问题，未发现产品缺陷，未改 E01–E04 实现。
- 容器 `ingest` 一次性容器精确 `docker run` 挂载/无 `--direct` 参数由 stub Docker 测试断言；实栈通过 `.ingest-tmp` 清理、请求不变、挂载列表 `["/data"]` 与帮助文案验证；root 安装 `chown` 未在真实 root 实跑（fake `chown` 覆盖）。
- Windows 原生、系统信任 root、L5、Ecom live 缺口、真实多机/NAT 等见 `docs/acceptance-record.md` 第 3 节；远端 MCP/远端文件系统/远端下载交付不属于设计，不列为待办。

#### 6. 结论

- 本轮分项与全量门禁在验收基线 `9985c2912fd3` 全部通过（退出码 0）；`docs/acceptance-record.md`、`tests/deploy/README.md` 与最终实测一致；旧 `tests/mcp`/`e2e-mcp.sh`/`package-mcp.sh`/独立 MCP 已删除且不再被 e2e/门禁引用。
- 后续仅验收记录/README/题单文档提交，不改变包输入路径与测试行为；最终 HEAD 见 `integration/connector-embedded-mcp` 合并后的提交历史。

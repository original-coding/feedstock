Status: done
Type: task
Area: integration
Blocked by: 03, 04, 05, 06, 07
Write scope: `tests/deploy/**`、`scripts/e2e-installers.sh`、`scripts/e2e-offline-packages.sh`（如需）、`tests/deploy/README.md`

# 08 测试与分项门禁

> 本任务聚焦测试更新与分项门禁；文档/入口/验收记录由并行的 09 任务负责（见 `09-docs-and-entrypoints.md`）。本任务完成后在 Comments 提供准确的门禁结果、包统计（文件数/sha256/测试数）与未覆盖项，供 09/lead 更新 `docs/acceptance-record.md`。

## 背景

T03/T04/T05 完成容器/Linux 独立包/Windows 安装器改造，T06 移除连接器包中的 SKILL，T07 完成 SKILL 独立包。本任务负责把这些能力纳入自动化验证：测试新的安装/CLI/实例选择/冲突/卸载/SKILL 包行为，更新部署验证脚本与门禁，并运行分项门禁。

先读 `.scratch/connector-global-cli/spec.md` 第 3–8 节、各已完成 ticket 的 `Comments`（01–07）与仓库现有测试结构；`tests/connector/README.md`、`docs/**`、`README.md`、`AGENTS.md` 由 09 更新，本任务不编辑。

已合并交付与已知缺口（实现前核对）：
- 测试脚本：`tests/connector/test-control-entry.sh`（T01，388 断言）、`test-global-cli.sh`（T02，649 断言）、`test-skill-package.sh`（T07）、`test-container-install.sh`（T03）、`test-standalone-install.sh`（T04）、`test-windows-files.sh`（T05）。T08 需把这些纳入统一验证入口/文档（可扩展 `scripts/e2e-installers.sh` 或新增总入口），并更新 `tests/connector/README.md`、`tests/deploy/README.md`。
- `tests/deploy/run_offline_package_verification.py` 仍调用旧 `connector.sh down --volumes`（T03 已移除该命令）与旧安装/清理假设；`tests/deploy/run_deploy_verification.py` 仍假设 Linux 独立包解压后直接运行 `bin/feedstock-connector`（T04 改为顶层安装器 + `app/data/connector.sh/install.env` 布局）；`scripts/e2e-installers.sh` 的复用/兼容检查只比较 `src/connector`，需扩展以覆盖 `scripts/install-connector-standalone.sh`、`scripts/install-connector.sh`、`scripts/connector-control.sh`、`scripts/connector-cli*.sh`、`src/connector/scripts/package.mjs` 等安装相关源码，避免复用旧包。
- 测试隔离：e2e/安装器测试必须隔离 `HOME`/`XDG_CONFIG_HOME`/`PATH` 或传 `--cli-dir` 到临时目录，避免污染真实 `~/.local/bin`、`~/.config/feedstock-connector/current`、`/usr/local/bin`（root 时默认 `/usr/local/bin`）；清理使用 `uninstall --purge-data --yes` 或显式清理，不碰人工验收环境 `tmp/acceptance/feedstock-demo`。
- T06 已更新 `run_offline_package_verification.py` 的 4 处 skills 断言为“不得含 skills”；T07 已删除检索 SKILL 并最小更新 `docs/data-governance.md`（需 T08 复核）；`docs/data-governance.md` 会被 `package-skills.sh` 复制进包，修改后必须重跑 `bash scripts/package-skills.sh` 并刷新包摘要。
- 文档门禁：`scripts/check-docs.sh` 限制 README≤120/AGENTS≤180 行、校验相对链接，并扫描历史词（如任务号 `T01`/`T06`/`T07`、`此前`、`旧分支`、`兼容层`、`历史方案`、`历史验收`、`worktree` 等）；`.scratch`/`tmp` 跳过。文档/脚本/测试注释避免任务号与历史叙述（T02 曾因新增注释含任务号被 check-docs 拦下并已修）。`docs/acceptance-record.md` 当前包大小/哈希/固定用例数为旧数据，需按本次实际门禁结果刷新，不照抄旧数字。
- Windows 编码：`connector.ps1`、`feedstock-connector-cli.ps1` 为 UTF-8 BOM+CRLF；`.cmd` 为 ASCII+CRLF；`git diff --check` 需 `git -c core.whitespace=cr-at-eol diff --check`；`package-entries.test.ts` 的 ASCII-only 断言由 T05 调整。`src/connector/README.md` 会进独立包，需同步更新（包内容/入口/安装/CLI/卸载，去 skills）。
- 旧命令/旧流程残留：`docs/connector*.md`、`docs/deployment.md`、`docs/windows-connector-acceptance.md`、`docs/design/windows-connector-tray.md`、`docs/design/acceptance.md`、`docs/acceptance-record.md`、`docs/README.md`、`README.md`、`AGENTS.md`、`docs/current.md`、`docs/backlog.md`、`docs/adr/0007-*` 等仍含检索 SKILL、连接器包 skills、`up/down`、`down --volumes`、`connector.sh status/up`、`serve --config` 下一步、旧布局等，需按当前实现统一清理。
- 需保留的未完成/人工项：Windows 原生安装/全局 CLI PATH/ACL/托盘/卸载自删除仅静态检查与人工验收；系统信任 root 路径未实测；L5 真实语料未验收；人工验收环境不自动更新。不要把这些包装为通过。

## 交付

### 1. 测试更新与新增

- 更新 `tests/deploy/run_deploy_verification.py`、`tests/deploy/run_offline_package_verification.py` 与 `scripts/e2e-installers.sh`：
  - 移除旧 `skills/`/检索 SKILL/旧 `connector.sh up/down` 断言，改为新布局与命令面；
  - 覆盖 Linux 容器包安装/升级/卸载与 Linux 独立包安装/升级/卸载的实栈或最小可控验证（沿用现有独立 Compose 项目/端口/临时目录，自清理，不触碰开发栈与人工验收环境）；
  - 覆盖 Windows 包结构/静态检查与人工验收项（Windows 原生执行保留人工）；离线包验证（`run_offline_package_verification.py` / `e2e-offline-packages.sh`）按新包内容更新。
- 新增自动化测试覆盖（可放在 `tests/deploy/` 或 `tests/connector/`，由 `e2e-installers.sh` 与 `tests/deploy/README.md` 入口统一列出）：
  - 全局 CLI：`--help`/`-h`/`help`/`help <command>`/`<command> --help` 退出码 0、无参数总帮助、未知命令/参数退出码 2、中文与示例、`--version`；
  - 在任意目录通过 PATH 调用 `feedstock-connector status`/`ingest`；Linux 容器安装后新终端可用；
  - 实例选择顺序：`--home` > `FEEDSTOCK_CONNECTOR_HOME` > 当前指针 > 默认目录；`--home`/环境不改指针；`use` 校验/更新；
  - 当前指针权限（0600/0700）、符号链接、相对路径、非法 `INSTALL_FORMAT`/`INSTALL_KIND`、缺失控制入口/marker 被拒绝并给出下一步；
  - 非本项目 CLI 冲突：交互询问（替换/取消）、非交互拒绝并提示 `--cli-dir`/`--force-cli`（Linux/Windows 静态）；项目 marker 自动更新；
  - 卸载：默认保留 `data/`、`--purge-data` 显式删除、交互确认默认否、自动化需 `--yes`；清理范围与“不误删其他实例 CLI/指针”；
  - 连接器 Linux/Windows 包不包含 `skills/`；旧 `<install-dir>/skills` 升级清理；
  - SKILL 包只生成 `feedstock-data-governance.zip`，无检索技能/安装路径/凭据；SKILL 文档为 CLI-only（CLI 缺失/未 setup 停止提示）；
  - `status --json` 字段稳定、无秘密、`online` 为 true/false/unknown（结合 fake center 或已部署中心）；
  - 容器/独立包 `start/stop/restart` 不删除数据、独立包 pid/日志位置、无 systemd；Linux 安装后无 Docker 依赖（独立包）等。
- 更新 `tests/deploy/README.md`、`tests/connector/README.md` 与相关测试说明（命令、环境、覆盖范围、人工验收项）；清理过程性任务号/旧布局描述。
- 不修改业务权限/审批/检索等核心行为；不把未执行的 Windows 实机/L5 包装为通过。

### 2. 文档（由 09 负责，本任务不编辑）

- `docs/**`、`README.md`、`AGENTS.md`、`src/connector/README.md`、`tests/connector/README.md`、`docs/acceptance-record.md` 由 `09-docs-and-entrypoints.md` 更新；本任务在 Comments 提供门禁结果、包统计、覆盖清单与未覆盖项，供 09/lead 写入验收记录。

### 3. 门禁与验证

- 运行并在 Comments 记录退出码、耗时、脱敏摘要：
  - `bash scripts/check-docs.sh`（仅确认 08 自己的测试/脚本注释不触发历史词；文档预期由 09 修改期间可暂时失败，记录即可）
  - `cd src/connector && npm test && npm run typecheck`
  - `bash scripts/package-skills.sh`（确认仅 `feedstock-data-governance.zip`）
  - `bash scripts/package-connector.sh`（Linux/Windows 包构建与 verify；可复用离线运行时缓存）
  - `bash scripts/e2e-installers.sh`（实栈验证独立包安装/升级/卸载；确保隔离 HOME/XDG/`--cli-dir`；不污染真实用户路径）
  - `bash scripts/e2e-offline-packages.sh`（容器离线包安装/升级/卸载实栈；复用当前 HEAD 包/镜像，必要时 `--rebuild`）
  - 仓库根测试脚本：`tests/connector/test-control-entry.sh`、`test-global-cli.sh`、`test-container-install.sh`、`test-standalone-install.sh`、`test-windows-files.sh`、`test-skill-package.sh`（作为总门禁或由 e2e 入口调用）
  - 全量 `bash scripts/e2e.sh --with-gates` 可在 lead 最终收口时跑；若本任务运行，需谨慎（会重置开发栈）并记录。
- 失败时修复本任务范围内测试/集成/脚本问题；发现产品缺陷（01–07 实现）尽量最小修复并在 Comments 说明；重大缺陷回报 lead。不要用放宽断言/文档掩盖产品问题。
- 不触碰人工验收环境 `tmp/acceptance/feedstock-demo`；临时栈/产物清理；不提交秘密或大产物（`tmp/` 已 gitignore）；`git diff --check` 注意 `.cmd`/`.ps1` 用 `git -c core.whitespace=cr-at-eol diff --check`。

## 验收

- 自动化测试覆盖 spec 验收清单中 Linux 可自动验证项；Windows 原生项由 09 文档列出人工验收项，不宣称通过。
- `e2e-installers.sh` 与 `e2e-offline-packages.sh` 在当前 HEAD 实际跑通（或明确记录无法运行的环境原因与已覆盖替代项），新包/安装器/全局 CLI/实例选择/冲突/卸载/SKILL 包/无 skills 均有断言。
- Comments 给出：命令/退出码/耗时/脱敏摘要、产物（包文件数/sha256）、失败与修复、未覆盖项、给 09 的文档/验收记录要点。

## 验证

- 执行上述命令并在 `Comments` 记录脱敏摘要、产物路径、失败与修复、未完成项。
- `git diff --check` / `git -c core.whitespace=cr-at-eol diff --check`；复核 `git diff --stat` 与秘密扫描无意外。

## Comments

### 交付记录（implementer，分支 `t08-tests-gates`）

- 分支：`t08-tests-gates`（基于 `integration/connector-global-cli@008c5a4`）；收尾执行 `git merge --no-edit integration/connector-global-cli` 时为 `Already up to date`（集成分支仍为 `008c5a4`；T09 文档提交尚未合入，见文末）。
- 提交：
  - `94ea804 test(deploy): 更新独立包与容器离线包实栈门禁`
  - `65275bd fix(connector): 容器宿主路径 ingest 直接执行并补跨进程项目锁`
  - `18daac7 test(deploy): 补充宿主路径 ingest 与独立包布局实栈校验`
  - `4474ce8 test(deploy): 适配容器升级摘要与宿主路径直接接入校验`
  - 本 ticket 更新为紧随其后的文档提交。
- 改动文件（相对 `008c5a4`）：
  - 测试/门禁：`tests/deploy/run_deploy_verification.py`、`tests/deploy/run_offline_package_verification.py`、`tests/deploy/deploy_helpers.py`、`tests/deploy/README.md`、`scripts/e2e-installers.sh`。
  - 产品最小修复：`src/connector/src/cli.ts`（`--direct` + 进程内接入）、`src/connector/src/storage.ts`（存储级跨进程项目锁）、`src/connector/src/ingest.ts`（接入改用跨进程锁）、`scripts/connector-control.sh`（容器 ingest 仅新增宿主挂载时 `--direct` + 帮助）、`scripts/install-connector-standalone.sh`（升级未显式 `--cli-dir` 时保留既有 CLI 位置）。
  - 单测：新增 `src/connector/test/ingest-lock.test.ts`（5 用例）；更新 `src/connector/test/cli.test.ts`（+2 用例与 `--direct` help）、`src/connector/test/storage.test.ts`（locks 目录/lockPath）、`tests/connector/test-container-install.sh`（+5 断言）、`tests/connector/test-control-entry.sh`（+1 断言）。
  - 未编辑 `docs/**`、`README.md`、`AGENTS.md`、`src/connector/README.md`、`tests/connector/README.md`、`.agents/**`（T09 负责）。

#### 1. 测试/门禁改造要点

- `scripts/e2e-installers.sh`：
  - 扩展连接器包复用/兼容检查：比较 `src/connector`、`scripts/install-connector*.sh`、`scripts/connector-control.sh`、`scripts/connector-cli*.sh`、`scripts/package-connector.sh`、`docs/connector.md`、`docs/connector-setup.md`（与 `deploy_helpers.CONNECTOR_PACKAGE_INPUT_PATHS` 一致）；`--no-build` 复用不兼容包时明确失败并提示重建。
  - 在构建/启动临时栈前运行 6 个仓库根连接器测试（`test-control-entry`/`test-global-cli`/`test-container-install`/`test-standalone-install`/`test-windows-files`/`test-skill-package`），失败即退出 1 且不启动临时栈。
  - 隔离：连接器安装/升级/卸载/CLI 使用工作目录内 `HOME`/`XDG_CONFIG_HOME`/`XDG_DATA_HOME`/`--cli-dir` 与临时 cwd，不写真实 `~/.local/bin`、`~/.config/feedstock-connector`、`/usr/local/bin`；清理按连接器 `.run/connector.pid` 与 `connector.sh stop` 兜底。
  - 验收栈中心 `CONNECTOR_OFFLINE_AFTER=8s`、连接器心跳 `2000ms`，用于在合理时间内验证 `online=true/false/unknown`。
- `tests/deploy/run_deploy_verification.py`：独立连接器从“解压直跑 wrapper”改为真实 `install-connector.sh --non-interactive --cli-dir` 安装到隔离目录；全链路经 PATH 中的全局 CLI 驱动（任意 cwd）：帮助/版本/未知命令退出码 2、`status/info --json` 固定 8 字段与无秘密、`online` 三态（运行 true / stop 后中心 offline false / 临时移走 PAT unknown）、`restart`/`stop`/`start`/`logs`、`ingest --request`（宿主绝对路径）、检索/详情/ticket/下载、升级保 data 与旧 `<install>/skills` 清理、第二实例（复用 A 的 PAT）验证 `--home` > 环境变量 > 指针与 `use`、卸载（无 `--yes` 退出 2、指针指向 B 时默认卸载保留 A 的 data/CLI/指针、B `--purge-data --yes` 清理、不误删其他实例）。Windows zip 检查扩展至 41 条目/新模板/无 `skills/`/BUILD-INFO 跨平台一致，人工项写入报告。
- `tests/deploy/run_offline_package_verification.py`：容器包内容精确断言（顶层 4 脚本 + Compose + 3 docs + `RELEASE-INFO` + `images/*`，无 skills/源码/测试；`package-info.txt` 的 `contents=installer-control-cli-and-image`）；隔离 HOME/XDG/`--cli-dir`；`status/info --json`、online 三态、`restart`/`stop`/`start`/`logs`/容器挂载；`ingest` 同时提交 `/data/fixture/hello.txt` 与宿主绝对 `local_disk_path`，两者检索/详情/ticket/下载校验；升级保 data/`INSTALLED_AT`/连接器身份并清旧 skills；卸载非交互拒绝、其他实例指针保护、从保留 data 重装、`--purge-data --yes`；输出/日志/安装信息/`connector.json` 敏感扫描。
- `tests/deploy/README.md`：更新运行方式、隔离与清理、两份覆盖矩阵（含 `--direct`/跨进程锁/验收参数）、连接器测试清单、已知边界与人工验收项。

#### 2. 实栈暴露的缺陷与修复（lead 已确认最小修复方案）

1. **T03 容器 `ingest` 宿主绝对 `local_disk_path` 实栈失败（重大）**：
   - 现象：容器离线包实栈 ingest 返回 422 `validation.failed` / `files[1].local_disk_path: local file is missing or unreadable`。根因：`connector.sh ingest` 把宿主文件只读挂载到一次性 ingest 容器，但 `dist/cli.js ingest` 仅向常驻 serve 容器的本地 API 转发请求；读文件发生在只挂载 `/data` 的 serve 容器，一次性容器的挂载不可见。T03 stub 测试只验证了挂载参数构造。
   - 修复：`cli.ts` 增加内部选项 `--direct`，在一次性容器内直接执行 `IngestService`（同一 `/data/storage` 与 `CenterClient`，跳过 `Storage.init()` 的全量恢复以避免清扫运行中 serve 的 tmp/pending）；`connector-control.sh` 仅在“确实新增宿主文件只读挂载”时追加 `--direct`，`/data`-only 或无 `local_disk_path` 仍走“一次性容器 → serve 本地 API”，保留原行为与路径。请求内容、只读挂载、路径校验均不变。
   - 并发契约：把原 `IngestService` 进程内 `Set` 锁替换为 `Storage` 的跨进程项目锁：`<storage>/locks/<projectKey>/` 原子 `mkdir` + `owner` token + 目录 mtime 租约（默认 30s，持有期间约每 10s 刷新）+ 过期后原子 rename 回收 + 仅 token 匹配时释放；serve API 与 direct 共用；占用时仍返回 `409 connector.conflict`（ProblemError 带 `Retry-After: 1`，serve HTTP 响应保留该头；direct CLI 以 problem JSON 写 stderr、退出 1）。新增 `ingest-lock.test.ts` 覆盖跨实例同项目 409、不同项目并行、过期租约回收、失败释放、租约刷新；`cli.test.ts` 覆盖 `--direct` 无本地 API 直接接入及与 serve 的跨进程互斥；既有 `ingest-concurrency`/恢复/原子性测试全部通过。
2. **独立包升级未显式 `--cli-dir` 会改用默认 CLI 位置**：与容器安装器升级保留 `GLOBAL_CLI_PATH` 不一致；`install-connector-standalone.sh` 增加最小逻辑：升级且未传 `--cli-dir`/未设 `CONNECTOR_INSTALL_CLI_DIR` 时沿用 `install.env` 的旧 CLI 目录，并在帮助中说明；e2e 2.7 在未传 `--cli-dir` 下验证 CLI 位置/指针保持。
3. **实栈测试适配问题**：独立包布局无 `install-info.txt`（仅 `app/data/connector.sh/install.env`）→ 调整 2.3/2.9 断言与 README；`package-info.txt` 为 `key: value` 而非 env 格式 → 离线脚本改用专用解析；容器同版本升级安装器输出仍为“安装完成”且 `compose up -d` 可能不重建容器（新版本镜像才重建）→ 升级断言改为数据/skills/CLI/指针/运行状态/检索，不要求同版本容器 ID 变化；调试期间 `--keep-work` 遗留的离线栈已手动清理，最终验证无残留。

#### 3. 门禁结果（当前分支 HEAD `4474ce8`，脱敏摘要）

| 命令 | 退出码 | 耗时 | 结果摘要 |
| --- | --- | --- | --- |
| `bash tests/connector/test-control-entry.sh` | 0 | 9s | 389 passed, 0 failed |
| `bash tests/connector/test-global-cli.sh` | 0 | 8s | pass: 649, fail: 0 |
| `bash tests/connector/test-container-install.sh` | 0 | 4s | pass: 313, fail: 0 |
| `bash tests/connector/test-standalone-install.sh` | 0 | 14s | pass: 297, fail: 0 |
| `bash tests/connector/test-windows-files.sh` | 0 | 0s | 93 passed, 0 failed |
| `bash tests/connector/test-skill-package.sh` | 0 | 2s | 全部断言通过（含 `--format tar.gz`） |
| `cd src/connector && npm test` | 0 | 9s | 201 tests / 201 pass（新增 7 个用例） |
| `cd src/connector && npm run typecheck` | 0 | 1s | 通过 |
| `bash scripts/package-connector.sh` | 0 | 20s | verify: PASS（Linux full-smoke + Windows 结构/编码/模板；Windows 原生 SKIPPED 人工验收）；Linux 33 文件 44,056,379 字节 sha256 `f325205056cdfb5455045e04f05b45ab93b35dfa28baf4932339cb16384c3aa5`；Windows 41 文件 33,353,717 字节 sha256 `afdc1d177bfdd93662e740c06cc6cba8ac90f9c54df3d8436bfdb1d3751f61c8`；BUILD-INFO commit `4474ce87df583e4ef03f5ed4bca48c5cac37c0ed` |
| `bash scripts/package-skills.sh` | 0 | 1s | 仅 `feedstock-data-governance.zip`；9 文件 52,607 字节 sha256 `bf4ab3284283eb239575abb3a5ed9aa56a6f67a1664cf2793e1774779fb1c757`（未改文档，hash 未变） |
| `bash scripts/e2e-installers.sh` | 0 | 91s（Python 验证 48.6s） | 22/22 用例通过；含 6 个连接器测试；敏感扫描 93 目标 / 11 条已知秘密 / 5 类兜底模式 → 0 命中；清理无残留容器/网络/卷/镜像、9143/9644 空闲；开发栈 `feedstock` 与人工验收栈 `feedstock-demo` 保持健康 |
| `bash scripts/e2e-offline-packages.sh` | 0 | 154s（含为 `4474ce8` 重建包/镜像） | 离线包校验、中心安装、容器连接器安装/启停/在线三态、`/data`+宿主绝对路径 ingest、检索/ticket/下载、升级、卸载/其他实例指针保护/重装/`--purge-data --yes` 全部通过；敏感扫描 40 目标 / 10 条已知秘密 / 5 类兜底模式 → 0 命中；无残留离线容器/网络/项目镜像，9153/9654 空闲 |
| `bash scripts/check-docs.sh` | 0 | <1s | OK（80 Markdown、772 相对链接；README 77/120、AGENTS 93/180；本任务脚本/测试无历史词） |
| `git -c core.whitespace=cr-at-eol diff --check` | 0 | — | 通过 |

- 当前分支产物（`tmp/` 已 gitignore）：
  - Linux 独立包：`tmp/connector-package/feedstock-connector-linux-x86_64.tar.gz`（33 文件，44,056,379 字节，sha256 `f3252050…`）。
  - Windows 包：`tmp/connector-package/feedstock-connector-windows-x64.zip`（41 文件，33,353,717 字节，sha256 `afdc1d17…`）。
  - 连接器容器离线包：`tmp/connector-container-package/feedstock-connector-4474ce87d-linux-amd64.tar.gz`（11 文件，70,567,020 字节，sha256 `dcf39e2c3bcd1791e2b62c4e7675d1e72e6333e31fc273fa9b3bebe44b7c7257`；`image_tar_sha256=a70da23c…`；`contents=installer-control-cli-and-image`）。
  - 中心离线包（本次实栈用）：`tmp/center-package-offline/feedstock-center-4474ce87d-linux-amd64.tar.gz`（390,969,907 字节，sha256 `7f6c5145…`）。
  - SKILL 包：`tmp/skill-packages/feedstock-data-governance.zip`（9 文件，52,607 字节，sha256 `bf4ab328…`）。

#### 4. 未覆盖 / 人工验收项（不得宣称通过）

- Windows 原生：安装/升级/托盘启停/快捷方式与卸载注册项、PowerShell 5.1 中文输出、全局 CLI 目标选择与 PATH 写入、`-CliDir`/`-ForceCli` 冲突交互、指针 ACL、卸载归属清理与自删除——仅 Linux 静态/结构检查，保留人工验收（`docs/windows-connector-acceptance.md`）。
- 系统信任安装成功路径（需 root/免密 sudo）；真实业务语料检索验收（L5）；人工验收环境 `tmp/acceptance/feedstock-demo` 不随本验证自动更新。
- 交互式 TTY 安装/setup 仅由 `tests/connector/test-*.sh` 伪 TTY 覆盖部分分支；本实栈使用非交互路径。
- 跨进程项目锁：已覆盖两 `IngestService`/两 `Storage` 实例、direct CLI 与 serve 互斥、过期租约回收、失败释放、租约刷新；未做真实进程被 `SIGKILL` 后的租约到期实机演练（逻辑等价于过期租约回收用例）。`--direct` 冲突时 CLI 无 HTTP 响应头，只输出 problem JSON（含 code/status），`Retry-After: 1` 由 serve HTTP 响应携带。
- 同版本容器升级 `compose up -d` 可能不重建容器；跨版本镜像变化才重建。实栈已验证同版本升级的 data/旧 skills/CLI/指针/服务/检索；文档勿写“升级必定重建容器”。

#### 5. 给 T09 / lead 的文档与验收记录要点

- **锁描述更新**：`docs/connector.md` 中“同项目处理中 409、锁在进程内按 projectKey 持有”需改为跨进程存储级锁：`<storage>/locks/<projectKey>/` 原子目录 + 持有者 token + 租约 mtime（默认 30s、约每 10s 刷新）+ 过期原子回收；serve 本地 API 与容器一次性 `--direct` 进程共用同一锁；占用仍返回 409 `connector.conflict` + `Retry-After: 1`。T09 工作树已有 `54b6df5 docs(connector): 同步跨进程项目锁与容器 ingest 直接执行语义`，合并时请核对与本节一致。
- **容器 ingest 说明**：请求含需要额外只读挂载的宿主绝对 `local_disk_path` 时，由一次性 ingest 容器直接执行接入管道（同一共享 `data/` 存储与中心客户端）；仅 `/data/...` 或无 `local_disk_path` 仍经 serve 本地 API；请求不改写、挂载规则/拒绝路径/退出码不变；`--direct` 为内部 CLI 选项（`--help` 已列出，`connector.sh ingest --help` 已说明）。`docs/connector-container.md`/`connector-setup.md`/`deployment.md` 如涉及容器 ingest 或并发锁请同步。
- **验收记录数字**：连接器单测 201；shell 断言 389/649/313/297/93；`e2e-installers` 22 用例/验证 48.6s（含 6 个连接器测试）/扫描 93 目标 0 命中；`e2e-offline` 扫描 40 目标 0 命中；包文件数 33（Linux）/41（Windows）/11（容器）/9（SKILL）及上文 sha256。**注意**：T09 文档提交会改动 `docs/connector.md`、`docs/connector-setup.md`（进入连接器独立包/Windows 包/容器包），合并 T09 后最终 HEAD 的包 hash/size 会变化；请合并后重跑 `bash scripts/package-connector.sh`、`bash scripts/package-connector-container.sh --rebuild`、`bash scripts/package-skills.sh` 并刷新 `docs/acceptance-record.md`（当前记录基于分支 HEAD `4474ce8`）。
- `tests/connector/README.md` 补充：`src/connector/test/ingest-lock.test.ts`（跨实例项目锁）、`cli.test.ts` 的 `--direct` 用例；`test-container-install.sh` 313 断言含 `--direct` 仅在新增宿主挂载时追加；`test-control-entry.sh` 389 断言。
- 包内容/布局：独立包布局为 `app/data/connector.sh/install.env`（无 `install-info.txt`）；容器包有 `install-info.txt` 且 `package-info.txt` 的 `contents=installer-control-cli-and-image`、文件清单 11 项；升级未显式 `--cli-dir` 保留旧 CLI 位置。
- 人工验收项与未完成项按第 4 节如实列出，不要包装为通过。

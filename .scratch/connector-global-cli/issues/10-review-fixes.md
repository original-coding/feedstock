Status: done
Type: task
Area: integration
Blocked by: none
Write scope: `scripts/connector-control.sh`、`scripts/connector-cli.sh`、`scripts/install-connector-standalone.sh`（如需）、`src/connector/windows/**`、`src/connector/test/**`、`tests/connector/**`、`docs/**`、`src/connector/README.md`、`tests/connector/README.md`、`.scratch/connector-global-cli/spec.md`、`.scratch/connector-global-cli/issues/10-review-fixes.md`

# 10 代码评审修复

## 背景

`integration/connector-global-cli` 完成 01–09 后，按 `code-review` skill 做 Standards/Spec 两轴评审（fixed point `main@87335bc`，HEAD `916c473`）。评审报告摘要见 `tmp/notes/connector-global-cli/04-code-review.md`（主工作区，已 gitignore）。本任务在单一 fresh implementer 中修复评审发现的硬违规/实现错误/文档不一致，补测试并重跑门禁、刷新验收记录。

先读 `.scratch/connector-global-cli/spec.md`、评审摘要、相关 ticket Comments（01/02/03/05/08/09）与当前实现。

## 必须修复

### A. 安全与行为修复

1. **容器 ingest 路径校验**（`scripts/connector-control.sh` 的 `container_ingest_validate_local_path` 及挂载构造）：
   - 拒绝符号链接/非规范路径绕过：例如 `/home/u/link -> /etc/passwd` 不得被挂载；建议拒绝任何符号链接分量（用 `realpath -e` 或 `readlink -f` 校验 canonical 与原路径一致；或在 canonical 后复核黑名单并拒绝 canonical 不一致）。保持 `/data/...` 已挂载直接使用逻辑（`/data` 或其下真实普通文件；`/data` 本身仍按原语义）。
   - 补齐尾随 `/`：`/data/` 不应提前放行；`/home/u/f.md/` 等非规范化路径应返回用法错误（退出 2），不是“不存在”（退出 1）。
   - 挂载白名单/黑名单、冒号、控制字符、目录、不可读、系统路径等既有规则保留；补测试：符号链接到系统路径/普通文件被拒、尾随 `/` 被拒、`data` 真实路径正常。
2. **Windows PID 归属校验**（`src/connector/windows/connector.ps1`、`install-connector-windows.ps1`、`uninstall-connector-windows.ps1`）：
   - `Stop-ProcessFromPidFile` 在 `Stop-Process` 前核对进程命令行属于本安装（connector：`node.exe` + `server.js` + 本安装 `data\connector.json`；tray：`powershell.exe` + 本安装 tray 脚本/InstallDir），不匹配则只清理陈旧 pid 文件、不杀进程；CIM 不可用时保守不杀。三处一致；补静态断言与文档一致性。
3. **字面 `--` 透传**：
   - `scripts/connector-control.sh` 全局参数扫描必须在遇到 `--` 时停止（`setup -- --json` 等应把 `--json` 作为 setup 参数，而非全局 `--json`）；保留消费首个 `--` 的既有行为；补测试。
   - `src/connector/windows/connector.ps1` 的 `setup`/`ingest` 也消费首个字面 `--`（不传给 `dist/cli.js`，避免 `setup -- --non-interactive` 失败），并正确处理 `--help` 等；补静态断言/说明。
4. **全局 CLI 版本/未知参数**：
   - Linux `scripts/connector-cli.sh` 与 Windows `feedstock-connector-cli.ps1`：`--version --bogus`/`--version extra` 应退出 2；`--version --home <dir>` 两侧一致（Windows 也要尊重 `--home` 并输出该实例版本）；补测试。
5. **卸载不误删其他实例 CLI**：
   - `scripts/connector-control.sh` uninstall 与 `src/connector/windows/uninstall-connector-windows.ps1`：仅当前指针状态为 `self` 时才删除本项目全局 CLI（Windows 含配套 `feedstock-connector-cli.ps1`）及当前指针；`missing`/`invalid`/`other` 保守保留 CLI 与指针并提示用户确认。当前 Linux `missing` 仍删 CLI 需改；Windows 同样。
   - 更新测试（`tests/connector/test-control-entry.sh`、`test-standalone-install.sh`、`test-container-install.sh`、`test-windows-files.sh` 等）与文档（`docs/connector*.md`、`docs/windows-connector-acceptance.md`、`src/connector/README.md`、`tests/connector/README.md`）中相关语义。
6. **Windows 升级沿用旧 CLI 位置**：
   - `install-connector-windows.ps1` 未显式 `-CliDir` 时读取旧 `install.env` 的 `GLOBAL_CLI_PATH`/`CLI_DIR`（仅当旧位置存在且为本项目 marker CLI）并复用，避免旧 CLI/PATH 残留；显式 `-CliDir` 仍以新值为准。补静态断言/文档。

### B. 文档与测试一致性

7. `docs/connector-setup.md`：修正全局 `setup --help` 描述（全局 CLI 提供中文简版帮助；完整选项见 `docs/connector-setup.md` 与包内 `feedstock-connector setup --help`/`--help`），不要声称全局 CLI 委托完整 help。
8. `tests/connector/test-skill-package.sh`：补 SKILL 包“停止/CLI 缺失或未 setup 停止提示”等必需词断言（与 `package-skills.sh`/run-tests 对齐）；如可行说明三处校验分工或最小收敛，避免规则漂移。
9. `connector-control.sh` 容器 `status` fallback `json_escape`：确保控制字符/引号/反斜杠等转义为合法 JSON（或拒绝并在文档说明）；仅影响 Docker 不可用 fallback 路径，保持字段固定/无秘密/退出码不变。
10. `.scratch/connector-global-cli/spec.md`：补一小节“实施补充”，记录容器 ingest 宿主绝对路径只读挂载 + 仅新增挂载时 `--direct` 直接执行 + 跨进程项目锁（`<storage>/locks/<projectKey>` 租约）以及卸载 `missing` 保守保留 CLI 的决策，使 spec 与最终实现一致。
11. `docs/acceptance-record.md`：代码/文档修复后，在最终 HEAD 重跑全部门禁并刷新：check-docs 的 Markdown/链接数（当前记录 801 与实测 797 不符）、连接器测试断言数、包文件数/大小/sha256（独立包 Linux/Windows、容器离线包、中心离线包、SKILL 包）、e2e-installers/e2e-offline 通过数与耗时/扫描结果；`2aa8327` 之后任何包输入变化（含文档/脚本/模板）都要以最终构建为准。未完成项如实保留。

## 验收 / 验证

- 上述每个修复点有对应测试断言或明确代码/文档证据；不弱化既有断言。
- `bash tests/connector/test-control-entry.sh`、`test-global-cli.sh`、`test-container-install.sh`、`test-standalone-install.sh`、`test-windows-files.sh`、`test-skill-package.sh` 全部通过。
- `cd src/connector && npm test && npm run typecheck` 通过。
- `bash scripts/check-docs.sh` 通过；`bash scripts/package-skills.sh` 通过。
- `bash scripts/package-connector.sh`、`bash scripts/e2e-installers.sh`、`bash scripts/e2e-offline-packages.sh` 在当前 HEAD 通过（记录实际输出/耗时；容器镜像/离线包需按当前 HEAD 重建）。
- `git -c core.whitespace=cr-at-eol diff --check` 通过。
- 不引入新秘密/大产物；不触碰人工验收环境；不 push/PR。

## Comments

### 交付记录（implementer，分支 `t10-review-fixes`）

- 分支：`t10-review-fixes`（基于 `integration/connector-global-cli@68295ca`）；提交：
  - `d792d1d fix(connector): 修复评审发现的安全与行为问题`
  - `8f03864 test(apperr): 修正 pat.expired 新增后的映射数量断言`（经 lead 同意的 1 行既有基线修复：`src/core/apperr/apperr_test.go` 的 `len(want)` 28→29；`apperr.go`/`spec/errors.md` 实际 29 项，main 与 integration 同文件一致，非本任务引入）
  - 本 ticket 与 `docs/acceptance-record.md` 为随后的文档提交；不改变连接器/中心包输入路径。
- 收尾合并：`git -C "$wt" merge --no-edit integration/connector-global-cli`（收尾时集成分支无新提交；如期间有新提交按文末补充）。

#### 1. 逐项修复与测试证据（对应 ticket A1–A6 / B7–B11 与评审摘要）

1. **容器 ingest 路径校验**（`scripts/connector-control.sh`）：
   - 规范化检查补齐尾部 `/`（`*/`），`/data/` 不再提前放行；`/data` 与 `/data/...` 仅通过规范化检查后直接使用；原有控制字符/冒号/相对路径/系统路径/目录/不可读规则保留。
   - 新增 `readlink -f` canonical 校验：`local_disk_path` 必须与真实路径一致，拒绝符号链接（含父目录符号链接分量，如 `/home/u/link -> /etc/passwd`）；错误为中文并含“下一步”，用法错误退出 2、缺失/不可读退出 1。
   - 测试：`tests/connector/test-container-install.sh` 新增 29 断言（符号链接到系统路径/普通文件/父目录/数据目录内链接、`/data/`、普通文件尾随 `/`、真实 data 路径仍正常），共 342 断言全过。
2. **Windows PID 归属校验**（`connector.ps1`、`install-connector-windows.ps1`、`uninstall-connector-windows.ps1`）：
   - 三处 `Stop-ProcessFromPidFile` 统一改为 `-Path/-ProcessName/-CommandPatterns`；kill 前查询 `Get-CimInstance Win32_Process -Filter "ProcessId = $processId" -ErrorAction Stop` 并核对 `Name` 与全部 `CommandLine` 模式：connector 为 `node.exe` + `*server.js*` + 本安装 `data\connector.json`；tray 为 `powershell.exe` + 本安装 tray 脚本 + `InstallDir`。不匹配只清理陈旧 pid 文件、不杀；CIM 不可用时保守不杀。
   - 测试：`tests/connector/test-windows-files.sh`（93→102 断言）覆盖 helper、模式、CIM 不可用与条件 kill；`tests/connector/test-control-entry.sh` 的 `connector.ps1` 静态断言增加 helper 结构/匹配/禁止无条件 kill。文档同步 `docs/connector.md`、`docs/windows-connector-acceptance.md`、`docs/design/windows-connector-tray.md`。
3. **字面 `--` 透传**：
   - Linux `connector-control.sh`：全局参数扫描遇 `--` 立即停止并把 `--` 及其后参数交给命令；`setup`/`ingest` 消费首个 `--`；`setup -- --json` 按 setup 参数转发（不再被当成全局 `--json`）；`setup -- --help`/`ingest -- --help` 显示对应帮助。
   - Windows `connector.ps1`：全局扫描同样遇 `--` 停止；`Invoke-Setup`/`Invoke-Ingest` 消费首个 `--`（不传给 `dist/cli.js`），并处理 `-- --help`（显示 setup/ingest 帮助）。
   - 测试：`test-control-entry.sh` 新增 `setup -- --non-interactive --json`、`setup -- --help`、`ingest -- --help`、全局 CLI 集成冒烟；Windows 静态断言覆盖停止扫描/消费首个 `--`/help 分支。
4. **全局 CLI `--version`/未知参数**：
   - Linux `scripts/connector-cli.sh`：`--version` 后继续扫描 `--home`/`--home=`（任意顺序输出该实例版本），未知参数/多余命令参数（`--version --bogus`、`--version extra`、`--version --home X extra`）退出 2 且不写 stdout。
   - Windows `feedstock-connector-cli.ps1`：以 `$wantVersion` 延迟到扫描完成后调用 `Show-Version -HomeOpt $optHome -HomeSet $optHomeSet`，同样拒绝未知/多余参数。
   - 测试：`test-global-cli.sh` 新增 12 断言（661 通过）与 Windows 静态断言；`docs/connector.md` 同步。
5. **卸载不误删其他实例 CLI**：
   - Linux `connector-control.sh`：仅指针 `self` 时删除本项目 marker CLI、本实例 PATH 与指针；`missing`/`invalid`/`other` 均保留 CLI 与指针并输出原因和“下一步”。
   - Windows `uninstall-connector-windows.ps1`：新增 `missing` 分支，保守保留全局 CLI、配套 `feedstock-connector-cli.ps1`、PATH 与指针并输出下一步；仅 `self` 进入原清理逻辑。
   - 测试：`test-control-entry.sh` 新增指针缺失卸载用例（保留 marker CLI、不创建指针、移除安装文件/保留 data、提示“指针缺失/保留全局 CLI/下一步”）；`test-windows-files.sh` 新增 missing 分支与“仅 self 清理”结构断言；`test-container-install.sh` 其他实例保护用例保持通过。文档更新 `docs/connector.md`、`docs/connector-container.md`、`docs/connector-setup.md`、`docs/windows-connector-acceptance.md`、`docs/deployment.md`、`docs/design/windows-connector-tray.md`、`src/connector/README.md`、`tests/connector/README.md`。
6. **Windows 升级沿用旧 CLI 位置**：
   - `install-connector-windows.ps1` 新增 `Get-LegacyCliDir`：读取旧 `install.env` 的 `GLOBAL_CLI_PATH` 父目录/`CLI_DIR`，仅当目录存在、非重解析点、可写且 `<dir>\feedstock-connector.cmd` 为 marker `managed` 时返回；显式 `-CliDir` 优先；`Select-CliDir` 接受 `-LegacyDir` 并返回 `Source='legacy'`。
   - 测试：`test-windows-files.sh` 静态断言覆盖来源字段、marker 校验、`-CliDir` 优先与调用链；文档同步 `docs/connector.md`、`docs/connector-setup.md`、`docs/windows-connector-acceptance.md`、`src/connector/README.md`。
7. **`docs/connector-setup.md`**：更正全局 `setup --help` 描述为中文简版帮助（完整选项见本文与包内 `setup --help`）；直接调用实例控制入口才委托 `dist/cli.js setup --help`；同步 Windows 入口说明。
8. **`tests/connector/test-skill-package.sh`**：SKILL.md/commit-checklist 增加 `停止`、``未完成 `setup` `` 必需词，data-governance 增加 `停止`、`未完成 setup`；新增三处必需词最小收敛校验（`package-skills.sh` 的 `content_checks` 必需词必须被本测试覆盖；`run-tests.py` 的 `CLI_ONLY_REQUIRED` 必须被本测试覆盖；注释说明打包期/源侧固定用例/独立包复核分工）。
9. **fallback JSON 转义**（`connector-control.sh` 的 `json_escape`）：按字符转义引号、反斜杠、`\n`/`\r`/`\t` 及其余 C0 控制字符为 `\u00XX`；仅影响 Docker/镜像不可用的容器 fallback；保持固定字段/退出码/无秘密。测试：`test-control-entry.sh` 用含引号/反斜杠/SOH/Tab 的安装目录验证 `status --json`/`info --json` 输出合法 JSON 并可回读一致。文档同步 `docs/connector.md`、`docs/connector-container.md`。
10. **`.scratch/connector-global-cli/spec.md`**：追加“实施补充（最终实现与评审修正）”，记录容器 ingest 宿主路径只读挂载 + 仅新增挂载时 `--direct` + 跨进程项目锁租约 + 卸载 `missing` 保守保留 CLI 决策，以及评审修正要点。
11. **`docs/acceptance-record.md`**：按最终 HEAD `8f03864` 实测重写（含全量 E2E 实测、包统计、链接数 797、未重跑项与未完成项如实保留）。

#### 2. 验证记录（最终 HEAD `8f03864`，Asia/Shanghai 18:07–18:20；脱敏摘要）

| 命令 | 退出码 | 耗时 | 结果摘要 |
| --- | --- | --- | --- |
| `bash tests/connector/test-control-entry.sh` | 0 | 10s | 419 passed，0 failed |
| `bash tests/connector/test-global-cli.sh` | 0 | 7s | pass: 661，fail: 0 |
| `bash tests/connector/test-container-install.sh` | 0 | 4s | pass: 342，fail: 0 |
| `bash tests/connector/test-standalone-install.sh` | 0 | 15s | pass: 297，fail: 0 |
| `bash tests/connector/test-windows-files.sh` | 0 | <1s | 102 passed，0 failed |
| `bash tests/connector/test-skill-package.sh` | 0 | 2s | 全部断言通过（含收敛校验与 `--format tar.gz`） |
| `cd src/connector && npm test` | 0 | 9s | 201 tests / 201 pass，0 fail/skip |
| `cd src/connector && npm run typecheck` | 0 | 1s | 通过 |
| `bash scripts/package-skills.sh` | 0 | <1s | 9 文件 52,655B sha256 `a920cb016fb388c70be2a457f6732ab0371b04c2f3a342e3bc8c272d2be72146`；固定用例 38/38 |
| `bash scripts/package-connector.sh`（全量 E2E 内 `--smoke` 步骤） | 0 | 23s | `verify: PASS`；Linux 33 文件 44,075,955B sha256 `77961a59…`；Windows 41 文件 33,368,555B sha256 `36f091fa…`；smoke ok；Windows 原生 SKIPPED |
| `bash scripts/e2e-installers.sh` | 0 | 99s（验证 54.7s） | 22/22 通过（含 6 个连接器脚本）；中心发布包 6,084,201B sha256 `63e3163c…`；敏感扫描 93 目标/11 秘密/5 类兜底 → 0 命中；无残留；9143/9644 空闲；开发栈/人工验收栈健康 |
| `bash scripts/e2e-offline-packages.sh --rebuild` | 0 | 153s | 重建当前 HEAD 中心/容器离线包；安装/在线三态/宿主路径 ingest/检索/ticket/下载/升级/卸载/重装全部通过；敏感扫描 40 目标/10 秘密/5 类兜底 → 0 命中；无残留；9153/9654 空闲 |
| `bash scripts/e2e.sh --with-gates` | 0 | 267s | 全绿：reset 2s、dev-up 14s、后端 60/60 49s、连接器包+smoke 23s、Web 80s、日志扫描 0 命中、docs 0s、Go 71s、contract 20s、embedding 2s、web-check 4s |
| `bash scripts/check-docs.sh` | 0 | <1s | OK（80 Markdown、797 相对链接；README 86/120、AGENTS 100/180） |
| `git -c core.whitespace=cr-at-eol diff --check` | 0 | — | 通过 |

- 首次全量 E2E（`d792d1d`）仅 `gates:go-test` 失败：`TestHTTPStatusMapping` 的 `len(want)!=28` 为 main 既有过期断言（`e49de1e` 新增 `pat.expired` 后 map/spec 29 项但漏改数量）；经 lead 同意以 `8f03864` 修正 1 行后重跑全量 E2E 全绿（其余步骤首次即全绿）。
- 最终产物（`tmp/` 已 gitignore，不提交）：
  - Linux 独立包：33 文件，44,075,955B，sha256 `77961a59a2d455f136191048f03f90e26874160d467ed5675a7a466e954707ea`（BUILD-INFO commit `8f0386437d58`）。
  - Windows 包：41 文件，33,368,555B，sha256 `36f091fab85c2feb4afda1b966d5a046a1f7aad0b99575af18d88f59390f9600`（仅结构/哈希/编码，原生未验证）。
  - 容器离线包：`feedstock-connector-8f0386437-linux-amd64.tar.gz`，11 文件，70,586,620B，sha256 `956b44ef65981a4f6181d8ccc80756ef080630f07d4c615da75b961ef6e4fb45`；`image_tar_sha256=6b774568…`；`contents=installer-control-cli-and-image`。
  - 中心离线包：`feedstock-center-8f0386437-linux-amd64.tar.gz`，390,970,942B，sha256 `a335e56d80e83a0ab63a569dff8e9e73cb4595f497d5720b90cbfa704872e07d`。
  - 中心源码发布包（验证时构建后清理）：6,084,201B，sha256 `63e3163c0648872961bee9ee4419b39d067b97794f9b41742db43f6b6ff59edf`。
  - SKILL 包：9 文件，52,655B，sha256 `a920cb016fb388c70be2a457f6732ab0371b04c2f3a342e3bc8c272d2be72146`。
- 说明：包哈希随构建 commit/归档时间戳变化；本记录采用最终构建（`8f03864`）结果，`e2e-installers`/`e2e-offline` 亦在该 commit 重跑通过；`docs/acceptance-record.md` 与 ticket 的后续文档提交不改变连接器/中心包输入路径。

#### 3. 未完成 / 接受项与风险

- Windows 原生实机行为（`.cmd`/`.ps1`、PowerShell 5.1 中文、托盘、全局 CLI PATH、指针 ACL、PID 归属与 CIM 不可用回退、升级沿用旧 CLI 位置、`-CliDir`/`-ForceCli`、卸载自删除等）仍仅静态/结构检查，交人工验收清单；不得据此宣称 Windows 已验证。
- 系统信任 `--install-system-ca`/`--trust-system-ca` 成功路径未在无 root 环境实测；L5 真实业务语料未验收；人工验收环境 `tmp/acceptance/feedstock-demo` 本轮未更新。
- MCP（离线黑盒/实栈/打包）与语义召回冻结门禁/公开集评测本轮未重跑，沿用既有基线；全量 E2E 已覆盖后端、连接器包冒烟、Web E2E、日志扫描、docs、Go、契约、embedding pytest 与 web check。
- 卸载在指针缺失/无效/指向其他实例时按评审要求保守保留 CLI/指针并提示手动确认；不自动猜测归属。
- 跨进程项目锁未做真实进程 SIGKILL 后租约到期实机演练（逻辑覆盖过期回收）；Windows 文件锁/租约实机未验证。

#### 4. 与评审逐项对应

- Standards 1（ingest 路径/尾随 `/`/测试）→ 修复 1；Standards 2（Windows PID 归属）→ 修复 2；Standards 3（`--` 扫描）→ 修复 3；Standards 4（Windows `--version --home`）→ 修复 4；Standards 5（SKILL 三处校验/`停止` 缺漏）→ 修复 8；Standards 6（`json_escape` 加固、`install.env` 重复/Replace 评估）→ 修复 9（其余重复解析评估后未做大范围重构，保持既有约定）。
- Spec (a)1（Windows 消费字面 `--` 与 `--help`）→ 修复 3；Spec (a)2（`connector-setup.md` 全局 `setup --help` 描述）→ 修复 7；Spec (b)（容器 ingest 挂载/`--direct`/跨进程锁纳入 spec）→ 修复 10；Spec (c)1（卸载误删其他实例 CLI）→ 修复 5；Spec (c)2（`--version --bogus`/`extra`）→ 修复 4；Spec (c)3（Windows 升级沿用旧 CLI 位置）→ 修复 6；Spec (c)4（验收记录链接数/哈希/测试数刷新）→ 修复 11 与本记录。

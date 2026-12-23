Status: done
Type: task
Area: deployment
Blocked by: 01, 02, 06
Write scope: `src/connector/windows/**`、`src/connector/scripts/package.mjs`（Windows 相关条目）、`src/connector/scripts/verify-package.ts`（Windows 相关断言）、`tests/connector/test-windows-files.sh`

# 05 Windows 安装器与卸载器

## 背景

Windows 独立包（`feedstock-connector-<version>-windows-x64.zip`）当前通过 `install-connector-windows.ps1` 安装到 `%LOCALAPPDATA%\feedstock-connector`，使用托盘应用启停，并附带/安装 SKILL。规划要求：移除 SKILL；生成统一实例控制入口 `<InstallDir>\connector.cmd`；安装当前实例指针与用户 PATH 中的全局 CLI `feedstock-connector.cmd`；支持 `-CliDir`/`-ForceCli` 与冲突处理；卸载时清理全局 CLI、指针、PATH 项（仅本项目添加的部分）与安装文件，默认保留数据。

先读 `.scratch/connector-global-cli/spec.md` 第 3.1–3.8、4.3、6（T05）节、01/02/06 已合并的模板与 `Comments`，以及 `tmp/notes/connector-global-cli/03-windows-skills-tests.md`（若存在）。本环境没有 PowerShell/Windows，不能实机运行；必须做静态断言，并以文档/人工验收项覆盖原生行为。

已合并的公共件（直接复用，不要重写）：
- 实例控制入口模板：`src/connector/windows/connector.cmd`（ASCII+CRLF）+ `connector.ps1`（UTF-8 BOM+CRLF），由 T01 提供；安装为 `<InstallDir>\connector.cmd` + `<InstallDir>\connector.ps1`。`connector.ps1 uninstall` 会调用 `uninstall-connector-windows.ps1 -InstallDir ... [-PurgeData] [-Yes]`，**必须给卸载脚本增加 `[switch]$Yes`** 并实现交互/非交互/二次确认语义。
- Windows 全局 CLI 模板：`src/connector/windows/feedstock-connector-cli.cmd`（ASCII+CRLF）+ `.ps1`（UTF-8 BOM+CRLF），由 T02 提供；安装映射必须为 `<cli-dir>\feedstock-connector.cmd` + `<cli-dir>\feedstock-connector-cli.ps1`（固定辅助名，`.cmd` 用 `%~dp0feedstock-connector-cli.ps1` 定位）；仅 `.ps1` 有 `@FEEDSTOCK_CONNECTOR_VERSION@` 一处占位符需替换为 `SOURCE_VERSION`；`.ps1` 首行 marker + 注释含 `rem feedstock-connector-managed: v1` 子串，`.cmd` 含 `rem feedstock-connector-managed: v1`（第 2 行）。
- 卸载清理：全局 CLI 主文件 `feedstock-connector.cmd` 与同目录配套 `feedstock-connector-cli.ps1` 均需按 marker/`GLOBAL_CLI_PATH` 关系清理；指针 `%LOCALAPPDATA%\feedstock-connector\current` 仅当指向本安装时删除；`install.env` 记录 `GLOBAL_CLI_PATH`、`INSTALL_KIND=windows`、`DATA_DIR`、`CONNECTOR_DATA_DIR`（可选）、`CONNECTOR_PORT`、`SOURCE_VERSION`/`COMMIT`、PATH 追加记录（如 `CLI_DIR`/`PATH_ENTRY_ADDED`）；卸载脚本需兼容旧 `SKILLS_DIR` 缺失/旧布局。
- T05 并行于 T04（Linux 独立包安装器）：T04 修改 `src/connector/scripts/package.mjs`、`verify-package.ts`、`scripts/package-connector.sh` 的 Linux/共享区域；本任务改 Windows 条目/断言区域，合并集成分支时如遇冲突保留双方意图；`package-entries.test.ts` 由本任务更新（T06 已把 `WINDOWS_EXTRA_ENTRIES` 期望改为 6 项；新增条目后更新；ASCII-only 断言按 `.cmd`/`.ps1` 区分，`.ps1` 允许 UTF-8 BOM+中文）。
- 注意 `install.env` 由 PowerShell 5 写入可能带 UTF-8 BOM（解析需容错）；默认安装目录与指针文件同目录 `%LOCALAPPDATA%\feedstock-connector`，非空目录检测需允许 `current`。托盘无 CLI 开关，`connector.ps1` 的 start/stop/restart 可复用现有托盘/pid/CIM 停进程逻辑，必要时给托盘加最小参数支持并在 Comments 说明。

## 交付

### 1. 实例控制入口接入

- 安装器把 01 交付的 `connector.cmd`/`connector.ps1` 安装为 `<InstallDir>\connector.cmd`（及辅助文件），支持公共命令（`status [--json]`、`info [--json]`、`start`、`stop`、`restart`、`setup ...`、`ingest ...`、`logs [--lines N] [-f]`、`uninstall [--purge-data] [--yes]`、`help`）。
- 确保 `start/stop/restart` 复用现有托盘/pid 进程管理，不新增 Windows Service，不删除 `data/`；`setup`/`ingest` 调用 `app\runtime\node.exe` + `app\dist\cli.js`；`status` 使用运行时状态支持并含 `online` 中心查询（01 提供）；`uninstall` 调卸载脚本并透传 `--purge-data`/`--yes`。
- 如 01 模板需要安装期信息（`install.env` 字段、数据目录、版本），由安装器写入；若模板有缺口，可在本任务修补 `connector.cmd`/`connector.ps1` 并同步 `Comments`（注意 01 已合并，避免破坏 Linux 约定）。

### 2. 安装器 `install-connector-windows.ps1`

- 移除所有 SKILL 校验、`Update-Skills`、`SkillsDir`、`install.env` 的 `SKILLS_DIR`、`install-info.txt`/输出中的 skill 信息；升级时清理旧 `<InstallDir>\skills`（06 已做基础清理；确认最终保留）。
- 写入 `install.env`：
  - 保留/增加 `INSTALL_FORMAT=1`、`INSTALL_DIR`、`APP_DIR`、`DATA_DIR`、`SOURCE_VERSION`、`SOURCE_COMMIT`、`UPDATED_AT` 等；新增 `INSTALL_KIND=windows`；记录 `GLOBAL_CLI_PATH`（本轮安装的全局 CLI 绝对路径）以及 PATH 项是否由安装器新增/需要卸载时清理的信息（可按 `PATH_ADDED=1` 或记录目录约定，需与卸载器一致）。
  - `install-info.txt` 更新为中文/新命令面：安装目录、数据目录、全局 CLI、实例控制入口、卸载命令、托盘启动方式；不含秘密。
- 全局 CLI 安装（spec 3.7）：
  - 目标目录优先寻找已存在、可写且位于当前用户 PATH 的目录，优先 `%LOCALAPPDATA%\Microsoft\WindowsApps`；找不到时创建 `<InstallDir>\bin`，写入当前用户 HKCU `Path`（仅追加本项目添加的条目，保留原值；若 PATH 已有则不重复），并提示用户重新打开终端。
  - 新增 `-CliDir <目录>` 覆盖；`-ForceCli` 覆盖未知同名文件。
  - 同名文件冲突处理与 Linux 一致：不存在则安装；含本项目 marker（`rem feedstock-connector-managed: v1`）自动更新；未知文件交互询问“清空并替换 / 取消并改用 -CliDir”（默认取消）；非交互（无交互输入或 `-NonInteractive`? 沿用现有安装器非交互判断）失败并提示 `-CliDir`/`-ForceCli`；不静默覆盖未知文件。
  - 安装的全局 CLI 为 `feedstock-connector.cmd`（及 T02 的辅助脚本），内部参数转发到 `<InstallDir>\connector.cmd`；替换版本占位符；安装/升级后更新当前指针 `%LOCALAPPDATA%\feedstock-connector\current`（内容为绝对安装目录；当前用户 ACL 保护；拒绝相对路径/符号链接/reparse point，指向合法安装）。
  - 注意默认安装目录 `%LOCALAPPDATA%\feedstock-connector` 与指针文件 `%LOCALAPPDATA%\feedstock-connector\current` 同目录：非空目录检测、更新/卸载清理要正确处理 `current` 文件；指针指向其他安装时不得覆盖/删除。
- 保留/兼容现有选项：`-InstallDir`、`-AutoStart`、`-NoAutoStart`、`-Start`、`-Reconfigure`、`-SetupArgs`；首次安装仍按需运行 setup（非交互透传参数；不再设置 `FEEDSTOCK_CONNECTOR_SKIP_SKILLS`）；升级保留 `data/`。
- 用户可见提示中文（规划目标默认中文）；错误信息给出下一步。
- 托盘/快捷方式/卸载注册项保持；卸载注册项的 `UninstallString` 指向新卸载器参数。

### 3. 卸载器 `uninstall-connector-windows.ps1` / `uninstall-connector-windows.cmd`

- 支持 `-PurgeData`、`-Yes`（及 `--yes`/`--purge-data` 由 `connector.cmd` 映射）；默认保留 `data/`；交互模式默认“否”确认；自动化（非交互）未显式 `-Yes` 时拒绝并提示；`-PurgeData` 交互时再次确认。
- 移除：实例控制入口 `connector.cmd`/辅助脚本、`app/`、日志、旧 `skills/`、`install.env`、`install-info.txt`、卸载脚本自身、快捷方式、卸载注册项；全局 CLI 仅当位于记录的 `GLOBAL_CLI_PATH` 或默认位置且含本项目 marker 时删除；当前指针仅当指向本安装目录时删除；HKCU PATH 仅移除本项目添加的部分（不得误删用户其他 PATH 项；若 `PATH_ADDED` 未记录则保守不删除或按记录路径匹配移除）；不误删其他实例的 CLI/指针。
- `data/` 默认保留；`-PurgeData` 才删除，且只删除安装目录下 `data/`。
- 输出中文提示（保留数据/已删除数据/下一步）。

### 4. 打包与静态校验

- `src/connector/scripts/package.mjs`：将 01 的实例控制入口（`connector.cmd`/`connector.ps1`）与 02 的 Windows 全局 CLI 模板（`feedstock-connector-cli.cmd`/`.ps1`，如命名见 02）纳入 Windows 包 staging；如需新增 `WINDOWS_EXTRA_ENTRIES` 或处理 `.cmd` 名称冲突（包根已有 `feedstock-connector.cmd` 是应用启动器，不要覆盖），与 04 协调避免冲突；保持 CRLF 规范化与包内禁止项。
- `verify-package.ts` Windows 检查更新：
  - 必需条目调整（无 skills；新增实例控制/全局 CLI 模板）；禁止 `skills/`；静态检查新安装器/卸载器/控制入口/全局 CLI 的关键内容（参数、marker、CRLF、命令映射、卸载清理项、不含 PII/秘密）；保留现有 Windows launcher 转发测试与 BUILD-INFO 交叉检查；Windows 原生行为明确跳过并记录人工验收。
- `scripts/package-connector.sh` 的 Windows 包结构断言同步（04 主导 `scripts/package-connector.sh`；若其合并后仍有旧 skills/旧文件列表，可在本任务做最小同步，避免冲突）。
- 新增 `tests/connector/test-windows-files.sh`（静态）：检查 CRLF、marker、参数/命令、无 skills、`.cmd` 转发/`%~dp0` 路径、卸载清理/PATH 处理、无秘密。可在 Linux 上直接运行。
- 不编辑 `docs/*` 与 `tests/deploy/*`（T08 统一更新）；Windows 原生验收由 T08 更新人工清单，本任务在 Comments 列出待人工验证项。

## 验收

- Windows 包不含 `skills/`；安装器不再处理 SKILL；升级清理旧 skills。
- 安装后生成 `<InstallDir>\connector.cmd` 实例控制入口与 `INSTALL_KIND=windows`，可执行公共命令。
- 全局 `feedstock-connector.cmd` 安装到用户 PATH 目录（优先 WindowsApps，回退 `<InstallDir>\bin` + HKCU PATH）；`-CliDir`/`-ForceCli`/冲突处理符合 spec；当前指针按 spec 更新。
- 卸载默认保留数据，`-PurgeData`/`-Yes`/交互确认语义正确；清理全局 CLI、指针、PATH 项（仅本项目添加）与安装文件，不误删其他实例。
- 静态检查/verify-package Windows 部分通过；Windows 原生执行明确列为人工验收（未包装为已通过）。

## 验证

- `bash -n` 不适用于 PowerShell；使用静态检查脚本 `bash tests/connector/test-windows-files.sh`，并运行 `cd src/connector && node --import tsx scripts/verify-package.ts --help`/`--windows-only`（如已有产物/可生成）验证 Windows 包结构。
- 可行时运行 `cd src/connector && npm run build && node scripts/package.mjs --skip-verify` 与 `scripts/package-connector.sh --no-build`；若构建耗时/网络受限，至少运行静态断言并在 Comments 说明。
- 在 `Comments` 记录改动文件、静态验证结果、未实机验证项与 T08 文档/人工验收要点、给 T03/T04 的冲突协调说明。

## Comments

### 2026-12-22 交付说明（impl-t05-windows-installer）

- 分支：`t05-windows-installer`；实现提交：`ba0af49 feat(connector): Windows 安装器接入全局 CLI、控制入口与安全卸载`；合并集成分支提交：`943a5f8`（`integration/connector-global-cli` HEAD `2807bc4`，含 T03/T04）；本 ticket 的 `Status`/`Comments` 更新为紧随其后的文档提交。
- 改动文件：
  - `src/connector/windows/install-connector-windows.ps1`（重写，UTF-8 BOM + CRLF + 中文）
  - `src/connector/windows/uninstall-connector-windows.ps1`（重写，UTF-8 BOM + CRLF + 中文）
  - `src/connector/windows/install-connector-windows.cmd`、`uninstall-connector-windows.cmd`（ASCII + CRLF，透传 `%*`/退出码）
  - `src/connector/windows/feedstock-connector-tray.cmd`、`feedstock-connector-tray.ps1`（仅统一为 CRLF，内容未改）
  - `src/connector/scripts/package.mjs`：`WINDOWS_EXTRA_ENTRIES` 增至 10 项，新增 `WINDOWS_BOM_ENTRIES` 与 staging BOM/ASCII 守卫
  - `src/connector/scripts/verify-package.ts`：Windows 必需项/编码/模板/安装器/卸载器静态断言与跳过项更新
  - `scripts/package-connector.sh`：Windows 必需清单加入 4 个新条目
  - `src/connector/test/package-entries.test.ts`：Windows 编码/内容断言更新（新增 3 个用例）
  - `tests/connector/test-windows-files.sh`（新增，93 条静态断言）
  - 未改：`connector.cmd`/`connector.ps1`（T01 模板已满足，静态契约无需修补）、`feedstock-connector-cli.cmd`/`.ps1`（T02 模板）、`docs/**`、`tests/deploy/**`、`.agents/**`、T03/T04 文件。

#### 1. 安装器行为（`install-connector-windows.ps1`）

- 参数：保留 `-InstallDir`/`-AutoStart`/`-NoAutoStart`/`-Start`/`-Reconfigure`/`-SetupArgs`；新增 `-CliDir <目录>`、`-ForceCli`。
- 包校验：要求 `BUILD-INFO.json`、`connector.cmd`/`connector.ps1`、`feedstock-connector-cli.cmd`/`.ps1`、卸载脚本存在；校验 CLI 模板 marker、ASCII 与恰好 1 处 `@FEEDSTOCK_CONNECTOR_VERSION@`。
- 安装目录：拒绝安装目录/`install.env`/指针的重解析点；已有安装须 `INSTALL_FORMAT=1` 且 `INSTALL_KIND` 为空（旧布局）或 `windows`；非空且非已有安装时仅允许 `current`（默认安装目录与指针同目录）、卸载后保留的 `data` 与旧布局/临时残留（`app`、`logs`、`bin`、`skills`、`.app.*`、`.skills.*`），其余拒绝。
- 停旧进程 → `Update-App`（原子替换 `app\`）→ `Remove-LegacySkills`（`<InstallDir>\skills`、`<InstallDir>\data\skills`、`.skills.{new,old}.*`，重解析点只删链接）→ 复制 `connector.cmd`/`connector.ps1` 到 `<InstallDir>\` 与卸载脚本 → 按需 setup（`app
untime
ode.exe app\dist\cli.js setup --install-dir <InstallDir>\data [$SetupArgs]`，不再设置 `FEEDSTOCK_CONNECTOR_SKIP_SKILLS`）→ 快捷方式/卸载注册项 → 全局 CLI/指针 → `install.env`/`install-info.txt` →（`-Start` 时）启动托盘。
- 全局 CLI 目标：
  - 优先候选：`%LOCALAPPDATA%\Microsoft\WindowsApps`（仅当存在且位于 HKCU 用户 `Path`），随后 HKCU 用户 `Path` 中按顺序存在、非重解析点、可写的目录（写探针验证）；找不到时回退并创建 `<InstallDir>in`；`-CliDir` 跳过搜索直接指定（不存在则创建，拒绝文件/重解析点/不可写）。
  - 冲突：`missing`/`managed`（含 `rem feedstock-connector-managed: v1`）直接安装/更新；`directory` 一律拒绝（即使 `-ForceCli`）；`unknown`/`reparse`/`unreadable` 交互询问“清空并替换”（默认否/取消并终止安装，提示 `-CliDir`/`-ForceCli`）；非交互拒绝并提示 `-CliDir`/`-ForceCli`；`-ForceCli` 仅显式覆盖（重解析点先删链接，不写穿）。
  - 写入：`feedstock-connector-cli.cmd` → `<cli-dir>eedstock-connector.cmd`（ASCII + CRLF），`feedstock-connector-cli.ps1` → `<cli-dir>eedstock-connector-cli.ps1`（替换唯一版本占位符，UTF-8 BOM + CRLF），均先写同目录临时文件再 `Move-Item -Force`；写后复核 marker。
  - PATH：仅当目标目录既不在 HKCU 用户 `Path` 也不在当前会话 `PATH` 时，向 `HKCU\Environment\Path` 追加精确目录；直接读写注册表保留 `REG_EXPAND_SZ`/`REG_SZ` 值类型、原值、顺序与尾部空项，不使用 `setx`，不重复追加；升级同一目录时保留旧 `PATH_ENTRY_ADDED=1`；写入失败仅警告并提示手动加 PATH；需要时输出“请重新打开终端”。
- 当前实例指针：`%LOCALAPPDATA%eedstock-connector\current`，UTF-8 无 BOM、`<规范绝对安装目录>\n`（LF，与 T02 写入一致）、临时文件 + 原子替换；拒绝指针目录/文件重解析点、目录/非普通文件、NUL/CR/LF 路径；写前校验 `install.env` 与 `connector.cmd` 存在；写后 best-effort `icacls` 收紧当前用户 ACL（目录 `(OI)(CI)F`、文件 `F`）。
- `install.env` 字段（UTF-8 BOM + CRLF，T01/T02 解析器均容忍 BOM）：
  `INSTALL_FORMAT=1`、`INSTALL_KIND=windows`、`INSTALL_DIR`、`APP_DIR`、`DATA_DIR`、`CONNECTOR_DATA_DIR`、`CONNECTOR_PORT`、`CONTROL_ENTRY`、`SOURCE_VERSION`、`SOURCE_COMMIT`、`UPDATED_AT`、`GLOBAL_CLI_PATH`、`GLOBAL_CLI_HELPER`（T05 新增，记录同目录配套脚本）、`CLI_DIR`、`PATH_ENTRY_ADDED`（`1|0`）；不写 `SKILLS_DIR`。
  `CONNECTOR_PORT` 默认 `9045`，升级时依次沿用旧 `install.env` 的 `CONNECTOR_PORT` 与已有 `connector.json` 的 `listen_port`（1..65535）。
- 快捷方式/卸载注册项：`feedstock-connector-tray.lnk`、`Uninstall feedstock connector.lnk`、启动文件夹快捷方式；托盘/卸载快捷方式参数与 `UninstallString` 均带上 `-InstallDir "<InstallDir>"`（自定义安装目录也能正确卸载）；`UninstallString` 交互确认、`QuietUninstallString` 追加 `-Yes`；`InstallLocation` 写本安装目录。`-NoAutoStart` 仅删除属于本安装的启动快捷方式（核对目标/参数含本安装 tray 脚本、卸载脚本或 `-"<InstallDir>"`），否则保留并提示。
- `install-info.txt` 与完成输出：中文，含安装目录、数据目录、实例控制入口、全局 CLI、当前指针、托盘、卸载命令/参数（默认保留数据）、常用命令；不含秘密。

#### 2. 卸载器行为（`uninstall-connector-windows.ps1` / `.cmd`）

- 参数：`-InstallDir`、`-PurgeData`、`-Yes`；`uninstall-connector-windows.cmd` 透传 `%*`；`connector.cmd uninstall --purge-data --yes` 经 T01 `connector.ps1` 映射为 `-PurgeData -Yes`。
- 确认：交互（`[Console]::IsInputRedirected` 为假）先确认卸载（默认否，否则“已取消，未做任何更改”退出 0）；`-PurgeData` 交互再次确认（默认否，选否改为保留数据继续卸载）；非交互未 `-Yes` → 退出 2 并提示追加 `-Yes`；`-Yes` 跳过全部确认。数据目录不在安装目录内且传 `-PurgeData` 时在确认前退出 2。
- 清理项：先停托盘/连接器（pid + CIM 命令行匹配）→ 按归属删除快捷方式（读取 `.lnk` 目标/参数，匹配本安装 tray/卸载脚本或 `-"<InstallDir>"`，不匹配则保留并提示）→ 卸载注册项（`InstallLocation` 等于本安装，或缺失时 `UninstallString` 含本安装卸载脚本才删，否则保留并提示）→ 旧 skills/临时残留（`skills`、`data\skills`、`.skills.{new,old}.*`、`.app.{new,old}.*`）→ `app\`、`logs\`、`connector.cmd`/`connector.ps1`、`install.env`、`install-info.txt`、卸载脚本自身（重解析点只删链接；残留时提示手动删除）→ 全局 CLI/PATH/指针 → 数据目录 → 空安装目录/空 `<InstallDir>in`/空指针目录。
- 指针状态（`self`/`missing`/`other`/`invalid`，与 T01/T02 相同的校验：重解析点、NUL、多行、相对路径、非规范路径、空内容）：
  - `other`（指向其他安装）或 `invalid`：保留全局 CLI、PATH、指针，并输出原因。
  - `missing`/`self`：删除记录的 `GLOBAL_CLI_PATH`（或缺失记录时保守探测 `%LOCALAPPDATA%\Microsoft\WindowsAppseedstock-connector.cmd` 与 `<InstallDir>ineedstock-connector.cmd`）——仅当主文件为普通文件、非重解析点、含 `rem feedstock-connector-managed: v1` 整行，且记录的 `CLI_DIR`（若有）与其父目录一致；否则保留并提示。配套同目录 `feedstock-connector-cli.ps1` 仅在首行 `# feedstock-connector-managed: v1`、含 `rem` 子串且与记录的 `GLOBAL_CLI_HELPER`（若有）一致时删除。
  - PATH：仅当 `PATH_ENTRY_ADDED=1` 且 `CLI_DIR` 与 `GLOBAL_CLI_PATH` 父目录记录一致时，按精确目录（展开环境变量、忽略大小写/尾 `\`）从 HKCU `Path` 移除匹配项，保留其他项、顺序、空项与值类型（`REG_EXPAND_SZ`/`REG_SZ`）；失败仅警告并给出手动移除提示。
  - 指针仅在 `self` 时删除；指针目录仅在非安装目录且清空后删除。
- 数据：默认保留 `data\` 并输出下一步；仅 `-PurgeData` 删除解析出的数据目录（默认 `<InstallDir>\data`；`CONNECTOR_DATA_DIR`/`DATA_DIR` 若指向安装目录内也按解析值处理），删除前校验位于安装目录内；`Remove-PathSafe` 不跟随重解析点。
- 中文输出：保留/删除数据、移除项、保留原因、下一步；不含秘密。

#### 3. 打包与静态校验

- `package.mjs`：`WINDOWS_EXTRA_ENTRIES` 10 项（`connector.cmd/.ps1`、`feedstock-connector-cli.cmd/.ps1`、tray、install、uninstall）；`WINDOWS_BOM_ENTRIES` 4 项（`connector.ps1`、`feedstock-connector-cli.ps1`、`install-connector-windows.ps1`、`uninstall-connector-windows.ps1`）；staging 读取字符串保留首部 `U+FEFF` 并重写为 BOM 字节，强制 `.cmd` ASCII、`.ps1` 保留 BOM，CRLF 归一化；包根 `feedstock-connector.cmd`（应用启动器）与全局 CLI 模板不冲突；包内 `skills` 仍由 `FORBIDDEN_SEGMENTS` 禁止。
- `verify-package.ts`：`WINDOWS_REQUIRED` 加入 4 个新条目；新增 Windows 包无 `skills/` 显式断言；对全部 Windows 条目做 CRLF/ASCII/BOM 校验；新增 `connector.cmd`/`connector.ps1`、全局 CLI 模板（第 1/2 行 marker、唯一占位符、实例选择/转发）、安装器（`-CliDir`/`-ForceCli`、`INSTALL_KIND=windows`、`GLOBAL_CLI_PATH`/`CLI_DIR`/`PATH_ENTRY_ADDED`、`WindowsApps`/HKCU `Environment`/`ValueKind`/`ExpandString`、`icacls`、`-PurgeData`/`-Yes`、`QuietUninstallString`）与卸载器（`-Yes`、确认、指针状态、配套清理、PATH 记录、归属核对）静态断言；`WINDOWS_SKIPPED_ON_LINUX` 增加 CLI/PATH/指针 ACL/卸载确认与归属清理等原生项；保留 launcher 转发交叉检查与 BUILD-INFO 交叉检查。
- `scripts/package-connector.sh`：Windows `required` 加入 4 个新条目；`skills` 禁止段保持不变。
- `package-entries.test.ts`：期望 10 项并区分 `.cmd`（ASCII + CRLF + 无 BOM）与 `.ps1`（CRLF；中文模板 BOM；tray ASCII）；新增安装器/卸载器/控制入口/CLI 模板内容断言；保留并扩展无 SKILL 清理断言。
- `tests/connector/test-windows-files.sh`（新增）：93 条静态断言，覆盖编码、marker/占位符、模板转发、安装器参数/字段/PATH/指针/冲突/卸载注册项、卸载器确认/数据/CLI/指针/PATH/归属/旧 skills、打包配置与无秘密。

#### 4. 验证结果（本环境无 Windows/PowerShell，均为 Linux 静态与构建验证）

- `bash tests/connector/test-windows-files.sh`：`93 passed, 0 failed`。
- `bash tests/connector/test-control-entry.sh`：`388 passed, 0 failed`（T01 模板未改，静态契约保持）。
- `bash tests/connector/test-global-cli.sh`：`pass: 649, fail: 0`（T02 模板未改）。
- `cd src/connector && npm test`：`194 tests, 194 pass, 0 fail`（`package-entries.test.ts` 9/9）；`npm run typecheck`：rc=0。
- 离线打包（`FEEDSTOCK_NODE_OFFLINE=1 FEEDSTOCK_NODE_CACHE_DIR=<main cache> npm run package`）：rc=0；Linux `29 files`、Windows `41 files`（新增 4 个条目）；`verify-package` 全 PASS，`[windows] control entry, global CLI, tray and install/uninstall scripts ok`、`layout ok (41 files; no tests, dependencies, secrets or host paths)`；Windows zip sha256 `472429bfc9f3ea48d37d228e029b7d5100ae4d63ae5946abbdbddc378b31c55c`（commit `ba0af49`）。
- `bash scripts/package-connector.sh --no-build`：rc=0；Windows 包结构 `ok entries=41 root=feedstock-connector-0.1.0-windows-x64`；`verify: PASS`。
- 产物字节检查（python zipfile）：Windows zip 无 `skills/`；`connector.cmd`/`feedstock-connector-cli.cmd`/tray `.cmd` 为 ASCII+CRLF 无 BOM；`connector.ps1`/`feedstock-connector-cli.ps1`/install/uninstall `.ps1` 为 UTF-8 BOM+CRLF 且含中文；tray `.ps1` ASCII+CRLF 无 BOM；全部无裸 LF。
- `git -c core.whitespace=cr-at-eol diff --check`：通过。
- 另：在临时 worktree 预演合并 `t04-standalone-installer`（`package.mjs` 同位置新增导出冲突，保留 `WINDOWS_BOM_ENTRIES` 与 `LINUX_INSTALLER_FILES` 两块；`verify-package.ts`/`package-connector.sh` 自动合并），合并后 `test-windows-files.sh` 93/93、`test-control-entry.sh` 388/388、`npm test` 194/194、`typecheck`、离线 `npm run package` + `verify-package`（Linux+Windows）全部通过；正式合并集成分支见文末。

#### 5. 未实机验证项（Windows 原生，交 T08 人工验收）

1. `install-connector-windows.cmd` 安装：中文输出在 PowerShell 5.1 下的显示；首次 setup（交互/`-SetupArgs` 非交互）与升级保留 `data\`、清理旧 `skills\`。
2. 全局 CLI：默认优先 `%LOCALAPPDATA%\Microsoft\WindowsApps`；不可写/不在用户 PATH 时回退 `<InstallDir>in` 并追加 HKCU `Path`（保留 `REG_EXPAND_SZ`/顺序、不重复），重开终端后 `feedstock-connector --help/--version/status --json/start/stop/restart/ingest/use/uninstall` 可用；`-CliDir`/`-ForceCli` 与未知同名文件交互/非交互/目录/重解析点行为。
3. 指针：`%LOCALAPPDATA%eedstock-connector\current` 内容/UTF-8 无 BOM/换行/ACL（`icacls`），默认安装目录与 `current` 同目录时安装/升级/卸载；指针指向其他安装时卸载不误删 CLI/指针/PATH。
4. 卸载：交互默认否、`-PurgeData` 二次确认、非交互未 `-Yes` 拒绝；默认保留 `data\`、`-PurgeData` 删除；`connector.cmd uninstall --purge-data --yes` 与快捷方式/Windows 设置卸载（`UninstallString`/`QuietUninstallString`）；运行中脚本自删除失败时提示与残留检查。
5. 多实例：自定义 `-InstallDir`；固定名快捷方式/卸载注册项归属核对（另一安装的快捷方式/注册项不被误删）；`GLOBAL_CLI_PATH`/`CLI_DIR` 记录不一致时保守保留。
6. 托盘启停（`connector.ps1 start/stop/restart`、`logs`）与 `install-connector-windows.cmd -Start/-AutoStart/-NoAutoStart`；开始菜单/启动快捷方式目标正确指向自定义安装目录。
7. `-CliDir` 升级更换目录时的旧 CLI/PATH 残留（见风险 1）。

#### 6. 给 T08 的文档/人工验收要点

- 命令面：全局 `feedstock-connector`（T02）→ 实例控制入口 `<InstallDir>\connector.cmd`（T01）→ 卸载器；Windows 安装选项 `-InstallDir`/`-CliDir`/`-ForceCli`/`-AutoStart`/`-NoAutoStart`/`-Start`/`-Reconfigure`/`-SetupArgs`；卸载选项 `-PurgeData`/`-Yes` 与 `feedstock-connector uninstall [--purge-data] [--yes]`。
- 安装布局：`app/`、`data/`、`logs/`、`connector.cmd`、`connector.ps1`、`uninstall-connector-windows.ps1`、`uninstall-connector-windows.cmd`、`install.env`、`install-info.txt`；全局 CLI 为 `<cli-dir>eedstock-connector.cmd` + `feedstock-connector-cli.ps1`；指针 `%LOCALAPPDATA%eedstock-connector\current`；包根 `feedstock-connector.cmd`/`.ps1` 仍是应用级启动器（`setup/serve/ingest`），与全局 CLI 不同名。
- `install.env` 新字段：`INSTALL_KIND=windows`、`CONNECTOR_DATA_DIR`、`CONNECTOR_PORT`（默认 9045，随已有配置）、`CONTROL_ENTRY`、`GLOBAL_CLI_PATH`、`GLOBAL_CLI_HELPER`、`CLI_DIR`、`PATH_ENTRY_ADDED`；不再有 `SKILLS_DIR`。
- 文档更新：`docs/connector.md`、`docs/connector-setup.md`、`docs/connector-container.md`、`docs/deployment.md`、`docs/windows-connector-acceptance.md`、`docs/design/windows-connector-tray.md`、`docs/acceptance-record.md`、`src/connector/README.md`、`tests/connector/README.md`（补 `test-windows-files.sh` 与 Windows 静态/人工验收说明）；`tests/deploy/run_offline_package_verification.py`、`run_deploy_verification.py` 的 Windows zip 断言加入 4 个新条目/无 skills/新命令面；`docs` 中旧 `app\feedstock-connector.cmd` 仅作为应用级 CLI 说明或移除。
- 人工验收清单：本 Comments §5 的 7 项；验收记录中明确“Windows 原生执行未在 CI/Linux 实跑”。

#### 7. 给 T03/T04 与合并协调

- T03（容器安装器）未改 Windows 区域，无冲突。
- T04（Linux 独立包）同时改 `package.mjs`/`verify-package.ts`/`scripts/package-connector.sh`：预演合并仅 `package.mjs` 在 `WINDOWS_EXTRA_ENTRIES` 之后新增导出处冲突（T05 的 `WINDOWS_BOM_ENTRIES` 与 T04 的 `LINUX_INSTALLER_FILES`/`LINUX_INSTALLER_SOURCES`）；解决方式为两块都保留；`verify-package.ts`（T04 导入 `LINUX_INSTALLER_FILES` + 我们导入 `WINDOWS_BOM_ENTRIES`/`WINDOWS_EXTRA_ENTRIES`，Linux/Windows 断言区域互不覆盖）与 `package-connector.sh`（T04 在 Linux 解压段新增断言、T05 在 Windows required 列表新增 4 项）自动合并通过。合并后已重跑上述测试与打包验证。
- 与 T01/T02 接口：`connector.ps1` 未改（其 `-Yes`/`-PurgeData` 透传与 install.env 读取已满足）；`feedstock-connector-cli.ps1` 未改（占位符恰 1 处、marker/指针/实例校验按 T02 约定）；新增 `GLOBAL_CLI_HELPER` 字段仅 T05 安装器/卸载器读写，T01/T02 忽略未知字段。
- 与 T06：`Remove-LegacySkills` 保留并扩展（含 `data\skills`、`.skills.*`）；包内禁止 `skills/` 断言保留。

#### 8. 遗留 / 风险

1. 升级时若 `-CliDir` 改变（或旧安装未记录 `CLI_DIR`/`GLOBAL_CLI_PATH`），旧位置的 marker CLI 与旧 PATH 项不会被自动清理（与 T02 风险 3 一致）；卸载只清当前 `install.env` 记录的位置。
2. 卸载脚本在执行中删除自身（`uninstall-connector-windows.cmd`/`.ps1`、经 `connector.cmd` 调用时还有 `connector.cmd`/`.ps1`）在 Windows 上可能因文件占用失败；脚本会警告“无法移除文件（可能正在运行）；请关闭终端后手动删除”，安装目录此时保留。
3. `%LOCALAPPDATA%\Microsoft\WindowsApps` 的可写性与写入 `.ps1` 辅助脚本后是否能被 PATH 直接解析、HKCU `Path` 变更后的终端刷新、`icacls` 在自定义目录/非 ASCII 用户名下的效果需 Windows 实机确认。
4. 多实例仍共享固定名快捷方式与卸载注册项：安装会覆盖为本安装；卸载按归属核对避免误删；但多个实例同时存在时 Windows 设置只显示最后安装的实例。
5. `install.env` 为 UTF-8 BOM；T01/T02 解析器已验证容忍；外部脚本（`deploy_helpers.load_env_file` 等 T08 更新范围）需确认 BOM 处理。
6. `install-info.txt` 的字段/措辞为中文新命令面；T08 文档与旧断言若按英文旧字段匹配需同步。

#### 9. 合并集成分支与最终验证（2026-12-22）

- 合并：`git -C <t05 worktree> merge --no-edit integration/connector-global-cli`（集成 HEAD `2807bc4`，含 T03 容器安装器、T04 独立包安装器）；合并提交：`943a5f8`。
- 冲突处理：
  - `src/connector/scripts/package.mjs`：唯一冲突（`WINDOWS_EXTRA_ENTRIES` 之后新增导出的同一位置）。保留双方：T05 的 `WINDOWS_BOM_ENTRIES`（4 个中文 `.ps1`）与 T04 的 `LINUX_INSTALLER_FILES`/`LINUX_INSTALLER_SOURCES`；其余 Windows staging / Linux staging 逻辑不变。
  - `src/connector/scripts/verify-package.ts`：自动合并。T04 的 `LINUX_INSTALLER_FILES` 导入与 Linux 断言、T05 的 `WINDOWS_BOM_ENTRIES`/`WINDOWS_EXTRA_ENTRIES` 导入与 Windows 断言并存；保留 `WINDOWS_REQUIRED` 10 项与 Windows 无 skills/编码/模板断言。
  - `scripts/package-connector.sh`：自动合并。T04 的 Linux 顶层安装器/模板断言（解压段）与 T05 的 Windows `required` 新增 4 项并存；Linux/Windows 禁止 `skills` 检查保留。
  - `package-entries.test.ts` 未与 T04 冲突；T04 的 `test-standalone-install.sh` 未因 Windows 包文件数（41 项）失败，无需改动其断言。
- 合并后最终验证（全部在合并后的 worktree 执行，均通过）：
  - `bash tests/connector/test-windows-files.sh`：`93 passed, 0 failed`。
  - `bash tests/connector/test-control-entry.sh`：`388 passed, 0 failed`。
  - `bash tests/connector/test-global-cli.sh`：`pass: 649, fail: 0`。
  - `bash tests/connector/test-standalone-install.sh`（T04）：`pass: 297, fail: 0`。
  - `bash tests/connector/test-container-install.sh`（T03）：`pass: 308, fail: 0`。
  - `cd src/connector && npm test`：`194 tests, 194 pass, 0 fail`；`npm run typecheck`：rc=0。
  - `bash scripts/check-docs.sh`：`docs-check: OK（80 个 Markdown，771 条相对链接；README 77/120 行，AGENTS 93/180 行）`。
  - 离线打包（`FEEDSTOCK_NODE_OFFLINE=1 FEEDSTOCK_NODE_CACHE_DIR=<main cache> npm run package`）：rc=0；Linux 包 33 文件（含 T04 顶层安装器/控制/CLI 模板）、Windows 包 41 文件；`verify-package` 全 PASS（Linux 安装器生命周期 + Windows 结构/编码/模板/launcher 交叉检查）；Windows zip sha256 `1cb9010ef7b5c56a98e79e8b587b8850157ce8c84e1e121244583fc8dd25a5d0`（commit `b898f37`，含合并前 T05 实现与 T03/T04 改动）。
  - `bash scripts/package-connector.sh --no-build`：rc=0；独立包顶层安装器/模板断言通过；Windows 包结构 `ok entries=41 root=feedstock-connector-0.1.0-windows-x64`；`verify: PASS`。
  - `git -c core.whitespace=cr-at-eol diff --check`：合并前后均通过；无冲突标记残留。
- 合并后仍未验证：Windows 原生执行（与 §5 相同，交 T08 人工验收）；T08 文档与 `tests/deploy` 更新不在本任务范围。

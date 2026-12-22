Status: ready-for-agent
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

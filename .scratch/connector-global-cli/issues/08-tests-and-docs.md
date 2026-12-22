Status: ready-for-agent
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

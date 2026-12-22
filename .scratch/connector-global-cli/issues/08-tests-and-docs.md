Status: ready-for-agent
Type: task
Area: integration
Blocked by: 03, 04, 05, 06, 07
Write scope: `tests/deploy/**`、`scripts/e2e-installers.sh`、`scripts/e2e-offline-packages.sh`（如需）、`tests/connector/README.md`、`docs/**`、`README.md`、`AGENTS.md`

# 08 测试与文档

## 背景

T03/T04/T05 完成容器/Linux 独立包/Windows 安装器改造，T06 移除连接器包中的 SKILL，T07 完成 SKILL 独立包。本任务负责把这些能力纳入自动化验证与文档：测试新的安装/CLI/实例选择/冲突/卸载/SKILL 包行为，更新所有相关文档与入口，移除旧 SKILL/旧命令/旧布局描述，并运行分项门禁。

先读 `.scratch/connector-global-cli/spec.md` 第 3–8 节、各已完成 ticket 的 `Comments`（01–07）与仓库现有测试/文档结构。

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

### 2. 文档更新（只写当前状态与最终决策）

- `docs/connector.md`：连接器安装形态与目录布局（Linux 容器/独立包、Windows）、实例控制入口命令（`status/info/start/stop/restart/setup/ingest/logs/uninstall/help`）、全局 CLI、实例选择优先级、指针/权限、`status --json` 字段、卸载语义、链接到安装文档与 SKILL 独立交付说明；移除旧 `up/down`、`skills/`、绑定技能描述。
- `docs/connector-container.md`：容器包内容（无 skills；含安装器/控制入口/全局 CLI 模板）、安装/升级/卸载/全局 CLI/指针/PATH、冲突选项 `--cli-dir`/`--force-cli`、卸载默认保留数据；与脚本行为一致。
- `docs/connector-setup.md`：移除 setup 安装/更新 SKILL 与 `<install-dir>/skills` 说明；更新布局/命令面（全局 CLI 调用 setup/ingest；安装目录 `data/` 结构）；保留 CA/TLS/PAT/所有权等现有说明；说明 SKILL 独立交付、需要全局 `feedstock-connector`。
- `docs/deployment.md`：更新连接器安装/命令/卸载/打包/验收命令与门禁；移除旧 SKILL/旧命令说明；确保 8.4 节命令与实际脚本一致（含 `e2e-installers.sh`、`e2e-offline-packages.sh`、打包脚本、`package-skills.sh` 输出）。
- `docs/windows-connector-acceptance.md`：补充 Windows 新能力人工验收项（全局 CLI 在 PATH、`-CliDir`/`-ForceCli`、指针、`connector.cmd` 公共命令、托盘启停、无 skills、卸载清理 CLI/指针/PATH/数据保留/`-PurgeData`），明确仍未实机验证及记录方式。
- `docs/data-governance.md`：数据治理接入流程改为连接器全局 CLI/SKILL 独立交付（如涉及）；移除检索 SKILL/绑定技能目录/旧 `connector.sh` 路径说明；保持业务规则以 `docs/current.md` 为准。
- 共享入口与范围：`README.md`、`AGENTS.md`、`docs/README.md`、`docs/current.md`（按实际交付更新范围与未完成项：SKILL 独立交付、连接器全局 CLI/实例控制、卸载等；移除已不成立的旧描述，不扩大范围）、`docs/design/windows-connector-tray.md`、`docs/design/README.md`、`docs/design/acceptance.md`、`docs/acceptance-record.md`（若需记录本次验收，按现有结构只保留当前结论，未完成项如实标注）、`docs/backlog.md`（如有已完成/过时条目）等。控制 README/AGENTS 行数预算，运行 `bash scripts/check-docs.sh` 确保链接与预算通过。
- 清理检索 SKILL 的交付描述（README/docs/验收记录/测试）；MCP 相关文档保留。
- 文档不保留历史分支、旧方案、过程性任务号；跨文档一致（命令、路径、选项、卸载行为、Windows 人工项）。
- 检查 `spec/` 是否需要更新：本规划未改变中心 API/契约；若发现文档与契约引用不一致，仅修正引用与当前实现说明，不擅改业务契约。

### 3. 门禁与验证

- 运行并在 Comments 记录退出码、耗时、脱敏摘要：
  - `bash scripts/check-docs.sh`
  - `cd src/connector && npm test && npm run typecheck`
  - `bash scripts/package-skills.sh`
  - `bash scripts/package-connector.sh`（Linux/Windows 包构建与 verify；若网络/缓存受限，记录实际覆盖）
  - `bash scripts/e2e-installers.sh`（Linux 容器/独立包/离线包/Windows 静态；独立栈自清理）
  - `bash scripts/e2e-offline-packages.sh`（如适用且可运行；复用当前 HEAD 包/镜像）
  - 新增的 CLI/控制入口/SKILL 包测试脚本
  - 若新增测试纳入 `scripts/e2e.sh --with-gates`，按其配置运行相关部分；全量 E2E 可在 lead 最终收口时跑。
- 失败时修复本任务范围内测试/文档/集成问题；产品缺陷尽量反馈/修复（若需改动 01–07 的代码，尽量最小范围并在 Comments 说明；重大产品缺陷请回报 lead）。
- 不触碰人工验收环境 `tmp/acceptance/feedstock-demo`；临时栈/产物清理；不提交秘密或大产物（`tmp/` 已 gitignore）。

## 验收

- 自动化测试覆盖 spec 验收清单中 Linux 可自动验证项；Windows 原生项在人工验收文档中明确列出，不宣称通过。
- 所有相关文档与实现一致：命令面、布局、选项、全局 CLI/SKILL 独立交付、卸载语义、README/AGENTS 入口与行数预算、无旧 SKILL/旧命令/旧布局残留。
- 上述分项门禁通过，结果与未覆盖项记录在 Comments。

## 验证

- 执行上述命令并在 `Comments` 记录脱敏摘要、产物路径、失败与修复、未完成项。
- `git diff --check`；复核 `git diff --stat` 与秘密扫描无意外。

## Comments

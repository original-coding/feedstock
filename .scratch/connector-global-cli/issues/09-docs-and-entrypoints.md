Status: done
Type: task
Area: integration
Blocked by: none（依赖 01–07 已合并；与 08 并行）
Write scope: `docs/**`、`README.md`、`AGENTS.md`、`src/connector/README.md`、`tests/connector/README.md`

# 09 文档收口与入口更新

## 背景

T08 聚焦测试与分项门禁；本任务与 08 并行，负责把 01–07 的实际交付（连接器全局 CLI、统一实例控制入口、Linux 容器/独立包/Windows 安装器与卸载、SKILL 独立交付、连接器包移除 skills）同步到全部文档与共享入口。文档只描述当前状态与最终决策，不写历史/旧方案/过程性任务号；`docs/data-governance.md` 已由 07 做最小 CLI-only 修改，本任务复核并完成统一。

先读 `.scratch/connector-global-cli/spec.md` 第 3–8 节与 01–07 ticket 的 `Comments`（尤其 01/02/03/04/05/06/07 的「给 T08」要点），以及探索笔记 `tmp/notes/connector-global-cli/03-windows-skills-tests.md` 的文档清单。

## 交付

### 1. 文档逐项更新（当前实现为准）

- `docs/connector.md`：
  - 连接器包内容（Linux 独立包顶层安装器/控制入口/全局 CLI 模板、Windows 包模板、无 `skills/`）、安装形态（容器/独立包/Windows）、目录布局（`app/ data/ connector.sh|connector.cmd install.env logs/.run`）。
  - 全局 CLI `feedstock-connector` 命令面与帮助/版本/退出码、全局参数 `--home`/`--json`、实例选择顺序、指针路径/权限/安全校验、`use`、PATH 与冲突安装语义（`--cli-dir`/`--force-cli`/`-CliDir`/`-ForceCli`）。
  - 实例控制入口命令面（`status/info/start/stop/restart/setup/ingest/logs/uninstall/help`）与各形态差异；`status --json`/`info --json` 字段、`online` 三态（`true|false|"unknown"`）、进程状态、退出码；卸载语义（默认保留 `data/`、`--purge-data`、`--yes`、不误删其他实例 CLI/指针）。
  - 容器 `ingest` 宿主绝对 `local_disk_path` 只读挂载、`/data/...` 兼容、相对/系统路径拒绝；独立包/Windows 宿主绝对路径；SKILL 独立交付并只调用全局 CLI。
  - 删除旧 `up/down`（含 `down --volumes`）、`skills/`、绑定技能、旧布局描述；保留安装包内 `bin/feedstock-connector` 作为进程/wrapper 入口的说明（如仍保留）。
- `docs/connector-container.md`：包顶层 4 脚本（`install-connector.sh`、`connector-control.sh`、`connector-cli.sh`、`connector-cli-install.sh`）、`contents: installer-control-cli-and-image`、安装/升级/`--reconfigure`/形态切换拒绝、全局 CLI 与指针/PATH、`--cli-dir`/`--force-cli`、容器 `ingest` 挂载语义、`connector.sh` 新命令面与卸载、无 skills；与脚本/测试一致。
- `docs/connector-setup.md`：setup 不再安装/更新 SKILL，布局中去 `<install-dir>/skills`；安装后由全局 CLI `status/start/ingest` 使用；保留 CA/TLS/PAT/所有权/续期等现有说明；补充独立包安装器/全局 CLI 入口及 Windows 新安装选项/指针/PATH/卸载；更新 Windows 说明与人工验收指针。
- `docs/deployment.md`：连接器部署/安装/升级/卸载/打包/验收命令与门禁同步（容器包、独立包、`e2e-installers.sh`、`e2e-offline-packages.sh`、`package-connector.sh`、`package-skills.sh` 单包、`tests/connector/test-*.sh`）；移除旧 `up/down`、旧 SKILL、旧布局、旧安装步骤；检查 §8.4 命令与脚本实际一致。
- `docs/windows-connector-acceptance.md`：按 05 ticket §5/§6 更新人工验收清单：安装/升级、全局 CLI PATH（WindowsApps 优先/回退 `<InstallDir>\bin`+HKCU PATH/重开终端）、`-CliDir`/`-ForceCli` 冲突、指针 ACL/安全校验、`connector.cmd` 公共命令、托盘启停、无 skills、`uninstall` 交互/`-Yes`/`-PurgeData`、CLI/配套 ps1/PATH/指针/快捷方式/注册项清理与数据保留、多实例归属、BOM 中文显示；明确 Windows 原生仍未实机验证、记录方式。
- `docs/data-governance.md`：复核 07 的 CLI-only 修改与绝对 `local_disk_path` 说明；确保不出现安装目录/`connector.sh`/`connector.json`/PAT 路径/检索 SKILL/旧 `serve --config`/`--config` 示例；业务规则仍与 `docs/current.md` 一致；修改后重跑 `bash scripts/package-skills.sh` 并记录新包摘要（若有变化）。
- `docs/design/windows-connector-tray.md`、`docs/design/README.md`、`docs/design/acceptance.md`、`docs/acceptance-record.md`、`docs/backlog.md`、`docs/adr/0007-mvp-deployment-and-verification-scope.md`（与当前范围一致）、`docs/README.md`、根 `README.md`、`AGENTS.md`、`docs/current.md`：
  - 范围：数据治理 SKILL 独立交付（单一 `feedstock-data-governance.zip`，检索由 MCP/中心提供）；连接器全局 CLI/实例控制/自带安装器/卸载；连接器包不含 skills；Windows 人工项；不夸大未完成项（Windows 实机、系统信任 root、L5、人工验收环境等）。
  - 入口/导航/命令：README/AGENTS/docs README 更新 MCP/SKILL/安装/CLI/测试入口与命令，移除旧“检索/数据治理 SKILL”或“连接器包带技能”等描述；控制 README≤120、AGENTS≤180 行与 `scripts/check-docs.sh` 全部链接/历史词检查。
  - `docs/acceptance-record.md`：按 08 的最终门禁结果更新（真实命令/退出码/耗时/脱敏摘要、包文件数/sha256/测试数、未完成项）；不照抄旧数字，不把未执行项写成通过。若 08 尚未回报，先更新其余章节并在 Comments 标注待补，待 lead/08 提供结果后补齐。
- `src/connector/README.md`（会进独立包）与 `tests/connector/README.md`：包内容/入口/安装/CLI/卸载/测试清单更新（去 skills/旧直跑流程），与实际一致。
- `tests/deploy/README.md` 由 08 负责（避免重叠）。

### 2. 门禁与交付

- 运行并记录：`bash scripts/check-docs.sh`；如改 `docs/data-governance.md` 则运行 `bash scripts/package-skills.sh` 并记录摘要变化；`grep` 检查 `feedstock-retrieval`/连接器包 skills/旧 `up/down`/`down --volumes`/`--config`/`connector.sh status/up` 等残留（允许历史 `.scratch`/测试断言中的否定模式）。
- 不重写业务规则；不改产品代码/测试脚本（除文档中的命令/示例）；若发现实现与 spec 冲突，在 Comments 记录并报告 lead，不要用文档掩盖。
- 不触碰人工验收环境；不提交秘密/大产物。
- 在 worktree 更新本 ticket：完成后 `Status: done` + `## Comments`（改动清单、验证结果、遗留/待 08 或 lead 补齐项、对 08 测试结果的引用）。提交信息中文。
- 收尾前合并集成分支最新提交：`git -C "$wt" merge --no-edit integration/connector-global-cli`（可能含 08 的测试/说明改动；解决冲突时以最新实现与 08 结果为准），重跑 `bash scripts/check-docs.sh`。不要 push/PR，不要删除 worktree。

## 验收

- 所有相关文档与当前实现/spec 一致：命令面、布局、选项、全局 CLI/指针/PATH、卸载、SKILL 独立交付、无 skills、容器 ingest 挂载、Windows 人工项与未完成项。
- `bash scripts/check-docs.sh` 通过；README/AGENTS 预算满足；无历史词/旧方案/旧命令/检索 SKILL 交付残留。
- `docs/acceptance-record.md` 反映本次真实门禁结果（以 08 回报为准），未完成项如实标注。
- 若修改 `docs/data-governance.md`，`bash scripts/package-skills.sh` 通过并记录最新包摘要。

## Comments

### 交付记录（implementer，分支 `t09-docs`）

- 分支：`t09-docs`（基于 `integration/connector-global-cli@008c5a4`）。提交：
  - `fe20998 docs(connector): 同步全局 CLI、实例控制、安装/卸载与 SKILL 独立交付文档`
  - `54b6df5 docs(connector): 同步跨进程项目锁与容器 ingest 直接执行语义`
  - `6f38b75 Merge branch 'integration/connector-global-cli' into t09-docs`（合入 T08 `00b77a3`：测试/门禁与产品最小修复）
  - `2aa8327 docs(connector): 对齐实栈行为（独立包布局、--direct 冲突与同版本升级说明）`
  - 最终验收记录与本 ticket 更新为紧随其后的文档提交（分支 HEAD；不改变连接器包输入路径）。
- 未改产品代码/测试脚本（T08 范围）与 `docs/data-governance.md` 的业务规则；仅更新文档、`tests/connector/README.md` 与本 ticket。
- 改动文件（文档与 README 共 21 个）：`README.md`、`AGENTS.md`、`docs/README.md`、`docs/current.md`、`docs/connector.md`、`docs/connector-container.md`、`docs/connector-setup.md`、`docs/deployment.md`、`docs/windows-connector-acceptance.md`、`docs/design/windows-connector-tray.md`、`docs/design/README.md`、`docs/design/acceptance.md`、`docs/design/systems/connector.md`、`docs/design/systems/platform.md`、`docs/mcp.md`、`docs/backlog.md`、`docs/adr/0007-mvp-deployment-and-verification-scope.md`、`docs/data-governance.md`、`docs/acceptance-record.md`、`src/connector/README.md`、`tests/connector/README.md`。

#### 1. 关键决策与文档口径

- **两类 `feedstock-connector` 明确区分**：包内 CLI（`bin/feedstock-connector` / Windows 包根 `.cmd`，`setup`/`serve`/`ingest`）与安装后的全局 CLI（`status`/`info`/`setup`/`start`/`stop`/`restart`/`ingest`/`logs`/`use`/`uninstall`/`help`/`--version`）；`setup` 自身打印的 `serve --config`/`ingest --config` 作为包内直接运行方式保留，安装后主流程统一写为全局 CLI。
- **SKILL 独立交付**：单包 `feedstock-data-governance.zip`，连接器操作只调用全局 CLI；连接器包/安装布局不含 `skills/`；CLI 缺失或未 setup 停止提示；不提供检索 SKILL。
- **T08 产品修复同步**：跨进程项目锁（`locks/<projectKey>/`，默认 30s 租约；`storage.init` 仍由单个常驻服务启动时执行）、容器 `ingest` 在存在额外宿主只读挂载时 `--direct` 直接执行接入管道（仅 `/data` 或无 `local_disk_path` 仍走常驻本地 API；`--direct` 冲突输出 problem JSON、无 `Retry-After` 头）、独立包升级未显式 `--cli-dir` 保留原 CLI 位置、独立包布局不含 `install-info.txt`、同版本容器升级可能保持同一容器。
- **`docs/data-governance.md` 唯一改动**：全量快照并发说明改为“项目接入使用跨进程项目锁；常驻连接器与容器一次性 `ingest` 进程可共享 `storage_dir`，不要并发启动多个常驻连接器共享同一目录”，其余业务规则/CLI-only 内容未改。因该文档原样进入 SKILL 包，包大小/hash 由 `bf4ab328…`（52,607B）变为 `a920cb01…`（52,655B）。
- **未重跑分项如实标注**：`docs/acceptance-record.md` 按“本轮实际执行的连接器/安装器/离线包/SKILL/打包/文档门禁 + 未在本轮重跑的 Go/契约/MCP/语义召回/Web/全量 `e2e.sh --with-gates` 沿用既有基线”的口径重写；不保留旧包大小/哈希/断言数；Windows 原生、系统信任 root、L5、人工验收环境未更新等列入未完成项。
- 未触碰人工验收环境；`README` 86/120 行、`AGENTS` 100/180 行；`docs/` 与入口清理了检索 SKILL、连接器包 skills、`connector.sh up/down`、`down --volumes`、旧布局/旧直跑流程等描述（`.scratch/` 与本 ticket 除外）。

#### 2. 最终 HEAD 验证结果（提交 `2aa8327`，2026-12-22 17:24–17:31 Asia/Shanghai）

| 命令 | 退出码 / 耗时 | 结果摘要 |
| --- | --- | --- |
| `cd src/connector && npm test` | 0 / 9s | 201 tests / 201 pass，0 fail/skip |
| `cd src/connector && npm run typecheck` | 0 / 1s | 通过 |
| `bash tests/connector/test-control-entry.sh` | 0 / 9s | 389 passed，0 failed |
| `bash tests/connector/test-global-cli.sh` | 0 / 7s | pass: 649，fail: 0 |
| `bash tests/connector/test-container-install.sh` | 0 / 4s | pass: 313，fail: 0 |
| `bash tests/connector/test-standalone-install.sh` | 0 / 13s | pass: 297，fail: 0 |
| `bash tests/connector/test-windows-files.sh` | 0 / 1s | 93 passed，0 failed |
| `bash tests/connector/test-skill-package.sh` | 0 / 1s | 通过（含 `--format tar.gz`） |
| `bash scripts/package-skills.sh` | 0 / <1s | 仅 `feedstock-data-governance.zip`：9 文件、52,655B、sha256 `a920cb016fb388c70be2a457f6732ab0371b04c2f3a342e3bc8c272d2be72146`；固定用例 38/38 |
| `bash scripts/package-connector.sh` | 0 / 20s | `verify: PASS`；Linux 33 文件 44,073,980B sha256 `6baacdfbf5aa6ca3cdb9afb3141a180c46daa1d96dc6e5b67fe6fd0198ab8684`；Windows 41 文件 33,365,716B sha256 `cf8a9cce4fd90b40baac0e9bf21c7e2a7ebc0b0919d450b371d6f36b11ccc6e8`；Windows 原生 SKIPPED |
| `bash scripts/e2e-installers.sh` | 0 / 97s（验证 54.4s） | 先跑 6 个连接器测试；22/22 通过；中心发布包 6,080,413B sha256 `c73656341f84bad004ec1fdc80ad7b301bd8704eb193996269579c96b8246e62`；敏感扫描 93 目标/11 秘密/5 类兜底 → 0 命中；清理无残留；9143/9644 空闲；开发栈与人工验收栈健康 |
| `bash scripts/e2e-offline-packages.sh` | 0 / 153s | 连接器容器包 11 文件 70,577,401B sha256 `16a8e3fa91abdbb140df72cb07c73898963fec6bd317572403e856aac15a5413`；中心离线包 390,970,714B sha256 `367ac06475ebe37ba7cc83098460ec2feab12d817637578fd46774f8ed61de8e`；敏感扫描 40 目标/10 秘密/5 类兜底 → 0 命中；容器安装/升级/卸载/重装、在线三态与宿主路径 ingest 全部通过；无残留；9153/9654 空闲 |
| `bash scripts/check-docs.sh` | 0 / <1s | OK（80 个 Markdown、797 条相对链接；README 86/120、AGENTS 100/180） |
| `git -c core.whitespace=cr-at-eol diff --check` | 0 | 通过 |

- 说明：T08 在其分支 `4474ce8` 上已取得同套门禁结果；本记录数字均为合并后最终 HEAD `2aa8327` 重新实测。包哈希随文档内容与 commit 变化，已按最终 HEAD 刷新；`docs/acceptance-record.md` 记录本轮实际数字与未重跑项。
- 未运行：`bash scripts/e2e.sh --with-gates`、Go/契约/MCP/语义召回/Web/Embedding 分项与 Windows 实机；理由与未完成项见 `docs/acceptance-record.md` 第 1.3/3 节。

#### 3. 遗留 / 待 lead 项

1. 本 ticket 与 `docs/acceptance-record.md` 的最终提交只改文档与 ticket，不改连接器包输入路径（`docs/connector.md`、`docs/connector-setup.md` 已固定在 `2aa8327`）；lead 合并后 `e2e-installers.sh` 会按输入路径 diff 复用包，无需重打连接器包。
2. 若 lead 后续运行全量 `e2e.sh --with-gates` 或重打包/镜像，请按新结果刷新 `docs/acceptance-record.md` 对应行与产物摘要。
3. Windows 原生实机验收、系统信任 root 路径、L5、真实多机/NAT、人工验收环境更新仍未完成；不得据此记录宣称通过。

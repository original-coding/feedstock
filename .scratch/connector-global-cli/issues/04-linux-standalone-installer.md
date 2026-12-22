Status: ready-for-agent
Type: task
Area: deployment
Blocked by: 01, 02, 06
Write scope: `scripts/install-connector-standalone.sh`、`scripts/package-connector.sh`、`src/connector/scripts/package.mjs`、`src/connector/scripts/verify-package.ts`、`tests/connector/test-standalone-install.sh`

# 04 Linux 独立包安装器

## 背景

Linux 自包含连接器包（`scripts/package-connector.sh` 经 `src/connector/scripts/package.mjs` 产出 tar.gz）目前没有顶层安装器：解压后手工运行 `bin/feedstock-connector setup/serve`。规划要求新增顶层 `install-connector.sh`，统一布局为 `app/`、`data/`、`connector.sh`、`install.env`，首次安装执行 setup、升级保留 `data/`，由全局 CLI 与实例控制入口统一管理；后台服务使用 pid + 日志，不注册 systemd。

先读 `.scratch/connector-global-cli/spec.md` 第 3.1–3.8、4.2、6（T04）节、01/02/06 已合并代码与 `Comments`，以及 `tmp/notes/connector-global-cli/` 下的探索笔记（若存在）。

已合并的公共件（直接复用，不要重写）：
- 实例控制入口模板：`scripts/connector-control.sh`（T01；安装为 `<install-dir>/connector.sh`；standalone 分支已实现后台 `serve` + `.run/connector.pid` + `logs/`、`status/info --json`、`uninstall` 等）。
- 全局 CLI 模板与安装辅助：`scripts/connector-cli.sh`、`scripts/connector-cli-install.sh`（T02；先写 `install.env` + `connector.sh` 后调用安装辅助；安装辅助更新 `GLOBAL_CLI_PATH` 与指针；详细接口见 T02 `Comments`）。
- 安装包需自包含：`install-connector.sh` 顶层、`connector-control.sh`、`connector-cli.sh`、`connector-cli-install.sh` 均在包内；版本可从 `BUILD-INFO.json` 读取（包内 `runtime/bin/node` 可用；不要假设系统有 Node/Python）或打包时生成 `RELEASE-INFO`，由你选择并在 Comments 说明。
- 现有 `scripts/e2e-installers.sh` 的 `connector_pkg_compatible` 与 `tests/deploy/run_deploy_verification.py` 仅比较 `src/connector` 的 commit；新增 `scripts/install-connector-standalone.sh` 后这些检查需扩展（T08 负责，本任务在 Comments 记录），否则旧包会被复用。
- 当前 `src/connector/scripts/package.mjs` 已由 T06 禁止 `skills` 段并移除 `stageSkills`；`verify-package.ts` 已无 skills 断言。T05 并行改 Windows 安装器/Windows 条目；`package.mjs`/`verify-package.ts`/`scripts/package-connector.sh` 的 Windows 区域尽量少改，合并集成分支时如遇冲突保留双方意图。

## 交付

### 1. 新增 Linux 独立包安装器：`scripts/install-connector-standalone.sh`

- 作为独立包的顶层 `install-connector.sh` 打包（保持与容器包一致的“解压后一级目录脚本”体验）。安装选项与容器安装器保持一致：`--install-dir`、`--port`、`--reconfigure`、`--non-interactive`、`--cli-dir`、`--force-cli`、`-- <setup 参数...>`、`-h/--help`；环境变量可沿用 `CONNECTOR_INSTALL_*` 约定并说明。
- 安装布局：
  ```text
  <install-dir>/
    app/                 # 运行时、dist、docs、包启动入口等
    data/                # connector.json、secrets/、storage/（首次 setup 写入；升级保留）
    connector.sh         # 01 的实例控制入口（0755）
    install.env          # INSTALL_FORMAT=1、INSTALL_KIND=standalone、INSTALL_DIR、DATA_DIR/CONNECTOR_DATA_DIR、CONNECTOR_PORT、SOURCE_VERSION/COMMIT、GLOBAL_CLI_PATH 等
  ```
- 首次安装运行 setup（`--install-dir <data>`，监听端口来自 `--port`，非交互默认 `--public-fetch-url` 与容器安装器一致，交互模式要求 TTY），升级保留 `data/` 并复用已有配置；`--reconfigure` 或在缺少 `data/connector.json` 时重新运行 setup；升级时移除旧 `<install-dir>/skills` 与 `<install-dir>/data/skills`（如存在），不保留；不触碰/迁移旧独立包手工布局之外的文件（仅按上述旧 skills 路径清理）。
- 启停：由 01 的 `connector.sh` 模板以 `INSTALL_KIND=standalone` 实现后台 `serve`、`<install-dir>/.run/connector.pid`、`<install-dir>/logs/`；安装器启动流程在首次 setup 后启动后台服务并等待本地健康/就绪（或按现有约定验证），失败时输出日志位置与下一步；不注册 systemd。`stop`/`restart` 不删除 `data/`。
- 全局 CLI 安装（root `/usr/local/bin/feedstock-connector`、普通用户 `$HOME/.local/bin/feedstock-connector`、`--cli-dir`、`--force-cli`、冲突交互/非交互、PATH 提示、项目 marker、更新当前指针）复用 02 的模板/安装辅助；版本占位符替换；写入 `GLOBAL_CLI_PATH`。
- 卸载：由 `<install-dir>/connector.sh uninstall`（01 实现）处理；`install.env` 字段需满足 01 卸载安全规则。
- 交互/输出中文，帮助包含常用示例、全局 CLI 与卸载说明；不打印秘密；不再出现技能目录。

### 2. 独立包打包接入

- `src/connector/scripts/package.mjs`：
  - Linux 独立包顶层纳入 `install-connector.sh`、01 的 `connector-control.sh`、02 的全局 CLI 模板/安装辅助（由仓库脚本复制/内嵌；确认 `BUILD-INFO.json` 文件哈希/结构包含这些文件，且不把开发源码/测试/秘密带入包）。
  - Windows 包侧本任务只做必要协调（06 已移除 skills；05 负责 Windows 安装器/全局 CLI 模板接入）；如修改 `WINDOWS_EXTRA_ENTRIES` 或 stageCommon，请注意与 05 的合并冲突。
  - 保持独立包“自包含 Node 运行时 + dist + 入口”的现有性质与 `BUILD-INFO.json` 结构；安装器与原 `bin/feedstock-connector` 入口（或新布局中的等价入口）均可继续用于 setup/serve/ingest 及现有 verify-package 流程。
- `scripts/package-connector.sh`：
  - 解压断言新增顶层 `install-connector.sh`、`connector-control.sh`、全局 CLI 模板存在；Windows zip 结构断言移除 skills（06 已做）并适配 05 新增文件（若已合并；冲突时与 05/lead 协调）。
  - 保持现有 `--smoke` 与 `--no-build` 行为；必要时调整解压后入口查找逻辑以兼容新增安装器文件。
- `src/connector/scripts/verify-package.ts`：
  - 更新 Linux 验证：顶层安装器/控制/CLI 模板存在；包内无 `skills/`（06 已做）；必要时用安装器布局验证 `app/` 复制逻辑或保持现有包内 setup/serve/ingest 验证不回归；Windows 相关检查由 05 主导（避免相互覆盖）。
  - 注意 `verify-package` 当前会解包后直接运行 `bin/feedstock-connector` 和检查 installDir/skills；06 已移除 skills 断言，本任务确保其在新包结构下仍通过。

### 3. 测试

- 交付 `tests/connector/test-standalone-install.sh`（不依赖 Docker/真实中心；可使用 fake/最小配置或仅验证安装器布局/启停/卸载/全局 CLI；如需要 setup 成功，可复用仓库测试 helper 或 stub 运行时）：
  - 打包后的 Linux tar.gz（`npm run package` 或 `--no-build` 产物）解压后有顶层 `install-connector.sh`；
  - 安装到临时目录（隔离 HOME/XDG）：非交互/交互参数、布局 `app/data/connector.sh/install.env`、`INSTALL_KIND=standalone`、全局 CLI 与指针、旧 `skills/` 清理；
  - `feedstock-connector status --json` 经 PATH 调用；`start/stop/restart` pid/日志行为且不删除 `data/`；`uninstall` 默认保留数据、`--purge-data` 删除、`--yes`/交互语义（01 实现，安装器需保证接入无误）；
  - `--cli-dir`/`--force-cli` 冲突；升级保留 `data/`。
- 若实际 setup 需要中心且耗时，可用 stub/最小配置验证控制面，在 Comments 标注未覆盖项；最终实栈由 T08/e2e 覆盖。
- 不编辑 `tests/deploy/*` 与 `docs/*`（T08 统一更新）；不改 `.agents/**`；`src/connector/windows/*` 由 05 负责。

## 验收

- 独立包内含顶层 `install-connector.sh`；安装后布局统一为 `app/ data/ connector.sh install.env`，`INSTALL_KIND=standalone`。
- 首次安装执行 setup；升级保留 `data/`；安装器不注册 systemd；后台 pid/日志位于 `<install-dir>/.run/` 与 `<install-dir>/logs/`。
- 全局 CLI 安装/冲突/`--cli-dir`/`--force-cli`/PATH 提示/指针与卸载安全符合 spec。
- `packaging + verify-package` 在无 skills 情况下通过；连接器包不含 `skills/`。
- 其他平台（容器安装器、Windows 安装器）未被破坏；合并集成分支后无回归。

## 验证

- `bash -n scripts/install-connector-standalone.sh scripts/package-connector.sh`
- `cd src/connector && npm run build && node scripts/package.mjs --skip-verify`（或按缓存/离线方式）验证 Linux 包；`node --import tsx scripts/verify-package.ts`（若环境允许）
- `bash tests/connector/test-standalone-install.sh`
- 在 `Comments` 记录布局、`install.env` 字段、安装器命令、验证结果与未覆盖项、给 T08 的测试/文档要点。

## Comments

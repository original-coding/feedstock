Status: done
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

### 2026-12-22 交付说明（impl-t04-standalone-installer）

- 分支：`t04-standalone-installer`（基于 `integration/connector-global-cli@d99073c`）
- 实现提交：`93a44bc feat(connector): 独立包安装器与打包接入`（本 ticket 的 `Status`/`Comments` 为后续文档提交）
- 改动文件：
  - 新增 `scripts/install-connector-standalone.sh`（0755，打包为包内顶层 `install-connector.sh`）
  - `src/connector/scripts/package.mjs`：导出 `LINUX_INSTALLER_FILES`，在 Linux 包 staging 顶层加入安装器/控制入口/全局 CLI 模板（Windows 包不带）
  - `scripts/package-connector.sh`：解压后断言顶层安装器/模板存在且可执行，校验 `install-connector.sh --help`，`package-info.txt` 增加 `installer_help_ok: true`
  - `src/connector/scripts/verify-package.ts`：新增顶层模板静态检查、安装器 `--help`/退出码/受管 setup 参数拒绝与安装器全生命周期验证
  - 新增 `tests/connector/test-standalone-install.sh`（0755，297 项断言）
- 未改：`docs/**`、`tests/deploy/**`、`.agents/**`、`src/connector/windows/**`、`src/connector/test/**`、T01/T02 模板（`scripts/connector-control.sh`/`connector-cli*.sh` 只读复用）；Windows 相关区域留由 T05 维护。收尾时 `integration/connector-global-cli` 仍为 `d99073c`（T03 分支 `b5184c5` 与 T05 分支尚未合入集成），`git merge --no-edit integration/connector-global-cli` 为 already up-to-date；T03/T05 合入集成后若与上述共享文件冲突，保留双方意图并重跑下述验证。

#### 1. 安装器命令面与退出码

```text
bash install-connector.sh [安装选项] [-- <setup 参数...>]
  --install-dir <目录>   默认 $HOME/.local/share/feedstock-connector（CONNECTOR_INSTALL_DIR）
  --port <端口>          默认 9044；升级默认沿用已有端口（CONNECTOR_INSTALL_PORT）
  --reconfigure          停服后重新运行 setup（保留 data/，默认沿用已有配置）
  --non-interactive      非交互（CONNECTOR_INSTALL_NON_INTERACTIVE=1）；setup 也非交互，自动补
                         --public-fetch-url https://localhost:<port>/v1/files/content 与 --non-interactive
  --cli-dir <目录>       CONNECTOR_INSTALL_CLI_DIR；默认 root /usr/local/bin、普通用户 ~/.local/bin
  --force-cli            CONNECTOR_INSTALL_FORCE_CLI=1
  --                      其后参数原样传给 setup
  -h/--help              中文帮助（不依赖包内 Node/运行时；--help 始终退出 0）
```

- 退出码：帮助 0；未知选项/位置参数、非法端口、受管 setup 参数、非空/形态冲突目录、非 TTY 交互、未 `--reconfigure` 变更端口 = 2；全局 CLI 冲突/取消透传安装辅助退出码（未知同名文件非交互或交互取消 = 3，目录/模板/目标校验 = 2）；setup 失败透传 setup 退出码（1/2）；后台启动失败 = 1；其他写入/运行时失败 = 1。
- 受管 setup 参数（放在 `--` 之后即拒绝，退出 2 且不创建安装目录）：`--install-dir`、`--config`、`--secrets-dir`、`--storage-dir`、`--listen-port`（含 `=` 形式）；`--install-system-ca` 透传给 setup。
- 版本/提交来源：直接读取包内 `BUILD-INFO.json`（优先用包内 `runtime/bin/node` 解析 JSON，失败回退 `sed`，不依赖系统 Node/Python），`SOURCE_VERSION` 校验为 `[A-Za-z0-9][A-Za-z0-9_.+-]*`，`SOURCE_COMMIT` 非法时记为 `unknown`。未新增 `RELEASE-INFO`。
- 安装器自身只依赖 bash + coreutils/sed/grep；不调用 `systemctl`/`systemd-run`，不探测系统 node/python。
- 目录校验：拒绝 `/`、非空且非已有 standalone 安装的目录、已有 `container`/`windows` 形态或 container 标记文件（`connector.env`、`app/docker/connector-compose.yaml`）、缺少/非法 `INSTALL_KIND`、`INSTALL_DIR`/数据目录与当前路径不一致、`app`/`data` 为符号链接；`data` 必须位于 `<install-dir>/data`。可恢复的已有残留（`app`、`data`、`logs`、`.run`、旧版 `skills`、`.app.{new,old}.*`、`.skills.{new,old}.*`）被允许并清理。
- 端口变更：已有安装上 `--port` 与已有 `CONNECTOR_PORT` 不同且未 `--reconfigure` 时退出 2，提示追加 `--reconfigure`（不修改任何文件/服务）。

#### 2. 安装布局与 `install.env`

```text
<install-dir>/
  app/              dist/（含 instance.js）、runtime/bin/node、bin/feedstock-connector、docs/、
                    config.example.json、README.md
  data/             首次 setup 写入 connector.json、secrets/（pat.txt、ca.crt、tls.crt、tls.key）、storage/
  connector.sh      从包内 connector-control.sh 复制的实例控制入口（0755）
  install.env       0644
  logs/、.run/      由 connector.sh start 创建（connector.out.log/err.log、connector.pid）
```

`install.env` 字段（0600 级秘密不写入；`GLOBAL_CLI_PATH` 由 `connector-cli-install.sh` 写入/更新）：

```text
INSTALL_FORMAT=1
INSTALL_KIND=standalone
INSTALL_DIR=<规范绝对路径>
APP_DIR=<install-dir>/app
DATA_DIR=<install-dir>/data
CONNECTOR_DATA_DIR=<install-dir>/data
CONNECTOR_PORT=<端口>
SOURCE_VERSION=<BUILD-INFO.version>
SOURCE_COMMIT=<BUILD-INFO.commit|unknown>
INSTALLED_AT=<UTC>            # 升级保留首次值
UPDATED_AT=<UTC>
GLOBAL_CLI_PATH=<全局 CLI 绝对路径>
```

- 流程顺序：校验（参数/发布包/版本/目标/已有状态/CLI 预检）→ 交互确认（可选）→ 写 `app` 暂存（`.app.new.<pid>`）、`connector.sh`、`install.env` → 安装全局 CLI（先 `check` 预检冲突，非交互冲突在修改安装目录前退出 3）→ 停旧服务 → 原子切换 `app/` → 按需 setup → `connector.sh start` 等待端口就绪 → 输出摘要。
- 首次安装：交互确认（`确认开始？[Y/n]`，默认是；非 TTY 未加 `--non-interactive` 退出 2）；setup 参数为 `setup --install-dir <data> --listen-port <port>` + 非交互默认值 + `--` 透传参数；setup 成功后由 `connector.sh start` 启动并等待本地端口（默认 30s），失败输出日志路径与 `logs --lines 100` 下一步。
- 升级：保留 `data/`（`connector.json` 内容不变、连接器身份/PAT/证书复用、不新增连接器）；`data/connector.json` 缺失时自动重跑 setup；`--reconfigure` 重跑 setup（setup 自身复用已有身份/PAT/证书，保留 `data/storage`）；重跑前停止旧后台进程并在切换后重启；清理 `<install-dir>/skills`、`<install-dir>/data/skills` 与 `.skills.{new,old}.*`、`.app.{new,old}.*` 残留（不打印“skills/技能”）。
- 全局 CLI：复用 `connector-cli-install.sh`（marker、版本占位符替换、冲突交互/非交互、`--cli-dir`/`--force-cli`、PATH 提示不改 profile、更新当前指针）；安装辅助退出码原样透传；`GLOBAL_CLI_PATH` 由辅助写入；升级保留旧值直至辅助更新。
- 卸载：完全由 `<install-dir>/connector.sh uninstall` 处理；默认保留 `data/`（`--yes` 跳过确认），`--purge-data` 删除数据；已实测移除 `app/`、`connector.sh`、`install.env`、`logs/`、`.run/`、本项目全局 CLI 与指向自身的指针，保留 `data/`；`--purge-data` 后安装目录一并移除。

#### 3. 打包与 verify-package

- `package.mjs`：`LINUX_INSTALLER_FILES = [install-connector.sh, connector-control.sh, connector-cli.sh, connector-cli-install.sh]`，仅在 `buildLinuxPackage` 中复制并 chmod 0755（源：`scripts/install-connector-standalone.sh`、`scripts/connector-control.sh`、`scripts/connector-cli.sh`、`scripts/connector-cli-install.sh`）；`stageCommon` 未改，Windows 包不含这些文件；`BUILD-INFO.json` 的 `files` 自动包含 4 个新文件；`forbiddenPackageViolations` 未误报；包根仍保留 `bin/feedstock-connector`、`dist/`、`runtime/`、`docs/`、`config.example.json`、`README.md` 以兼容现有 `--smoke`/直接入口。
- `package-connector.sh`：解压后断言顶层 4 个文件、`install-connector.sh` 可执行、`--help` 含 `--install-dir/--cli-dir/--force-cli/feedstock-connector/uninstall` 且不含 skills/技能；`--smoke` 与 `--no-build` 逻辑未变（`--smoke` 仍用现有 wrapper 直跑）。
- `verify-package.ts`：`LINUX_REQUIRED` 增加 4 个顶层模板与 `dist/instance.js`；新增静态检查（可执行、`bash -n`、`--help` 断言、未知选项=2、受管 setup 参数=2 且不创建目标）；新增基于 `FakeSetupCenter` 的安装器全生命周期：非交互安装（安装目录/PAT 路径含空格）→ 布局/`install.env`/全局 CLI/指针/后台 pid → `status --json`（`running`、`online:true`、无秘密）与 `info --json` → `stop` 保数据/`status stopped` → `start`/`restart` 换 pid → 升级（保留 `connector.json` 字节、复用连接器、清理旧版 `skills/`、重启服务）→ `uninstall --yes`（保留 `data/`、移除 app/控制入口/CLI/指针）。Windows 侧未改。

#### 4. 验证结果

- `bash -n scripts/install-connector-standalone.sh scripts/package-connector.sh tests/connector/test-standalone-install.sh`：通过。
- `bash tests/connector/test-standalone-install.sh`：`pass: 297, fail: 0`（stub 独立包 + 真实打包产物；覆盖帮助/参数/受管参数/非空目录/形态切换/符号链接拒绝、首次安装布局/`install.env`/setup 参数/全局 CLI/指针/PATH 提示、状态/启停、升级保数据与旧版目录清理、未 `--reconfigure` 变更端口拒绝、`--reconfigure` 换端口、卸载保留数据与 `--purge-data`、未知 CLI 冲突非交互拒绝/`--force-cli`/`--cli-dir` 含空格/默认 `~/.local/bin`、交互确认与交互冲突取消（伪 TTY）、setup/启动失败与恢复、打包产物顶层文件/BUILD-INFO 哈希/Windows 包不含 Linux 条目）。
- `cd src/connector && npm test`：192 tests / 192 pass；`npm run typecheck`：rc 0。
- `FEEDSTOCK_NODE_OFFLINE=1 FEEDSTOCK_NODE_CACHE_DIR=<main cache> npm run package`：rc 0；Linux 包 33 文件（顶层新增 4 个脚本，`BUILD-INFO` 32 个文件哈希），sha256 `99210ced55b10521b5520a84eeb9ab196a1e79dd6f91cde034b71f638f06783f`；Windows zip 37 文件（无 Linux 脚本）；`verify-package` 全 PASS（含上述安装器生命周期；Windows 原生项仍按既有标记 SKIPPED）。
- `bash scripts/package-connector.sh --no-build`：rc 0；顶层安装器/模板断言、`--help`、既有 wrapper 入口与 Windows 结构检查均通过；`package-info.txt` 含 `installer_help_ok: true`。
- `bash tests/connector/test-control-entry.sh`：388 passed；`bash tests/connector/test-global-cli.sh`：649 passed；`bash scripts/check-docs.sh`：OK；`git -c core.whitespace=cr-at-eol diff --check`：通过。
- 未运行/未覆盖：`scripts/package-connector.sh --smoke`（需要运行中的开发栈与 `tmp/e2e/e2e-state.json`，留给 T08/e2e）；root 用户默认 `/usr/local/bin/feedstock-connector` 实际安装（避免写入宿主 `/usr/local/bin`，由 T02 辅助测试覆盖默认路径函数）；真实中心/真实网络下的独立包全链路（由 `verify-package` 的 fake HTTPS 中心与 T08 实栈覆盖）；T03/T05 合入后的组合验证。

#### 5. 遗留 / 风险

1. 收尾时 T03（`b5184c5`）与 T05 尚未合入集成分支；其改动与 `package.mjs`/`verify-package.ts`/`package-connector.sh` 的 Windows/共享区域可能相邻或冲突。合入后需重跑 `cd src/connector && npm test && npm run typecheck`、`npm run package`、`bash scripts/package-connector.sh --no-build`、本 ticket 的 shell 测试与 `test-control-entry.sh`/`test-global-cli.sh`；如包内 Windows 条目变化，更新 `test-standalone-install.sh` 的 Windows/包统计断言（当前仅断言 Windows 包不含 Linux 脚本）。
2. 升级时 `--cli-dir` 改到新位置：安装辅助会把 `GLOBAL_CLI_PATH`/指针更新到新位置，但不会删除旧位置的 marker CLI（T02 已有约定）；本安装器未额外清理旧 CLI。
3. 交互模式若用户在 CLI 冲突提示处取消：`install.env`/`connector.sh` 已按新版本写入、`app` 未切换、旧服务仍在运行（已实测未知 CLI 与数据未被破坏）；重跑安装器即可恢复。
4. 后台进程 PID 复用防护依赖 `connector-control.sh`（`/proc/<pid>/cmdline` 含 `server.js`）；安装器停旧服务也做同样校验，未匹配到进程时只清陈旧 pid 文件。
5. `setup` 失败时保留已写入的 `app/`、`connector.sh`、`install.env` 与全局 CLI（可重跑恢复），不自动回滚；`data/connector.json` 缺失时重跑会自动重新 setup。
6. 未做旧版手工布局（解压后直接 `bin/feedstock-connector setup --install-dir <install>` 产生的 `<install>/connector.json`）的迁移；非空目录会拒绝，需改用新目录。

#### 6. 给 T08 的测试 / 文档要点

- **包复用/兼容检查必须扩展**：`scripts/e2e-installers.sh` 的 `connector_pkg_compatible`（当前只 `git diff --quiet <commit> HEAD -- src/connector` 并检查 `src/connector` 工作区）与 `tests/deploy/run_deploy_verification.py` 中同类检查只覆盖 `src/connector`；独立包内容现由 `scripts/install-connector-standalone.sh`、`scripts/connector-control.sh`、`scripts/connector-cli.sh`、`scripts/connector-cli-install.sh` 以及 `src/connector/scripts/package.mjs`/`package-connector.sh` 决定，需纳入 diff/工作区检查（或统一按 `scripts/`+`src/connector` 路径检查），否则旧包会被复用。
- **`run_deploy_verification.py` 直跑假设需更新**：当前解压后直接执行包内 `bin/feedstock-connector` 并把 `connector_dir` 当数据目录；应改为调用顶层 `install-connector.sh --non-interactive`（隔离 `HOME`/`XDG_CONFIG_HOME`/`PATH` 或传 `--cli-dir` 到临时目录，避免污染真实 `~/.local/bin`、`~/.config/feedstock-connector/current`、`/usr/local/bin`），随后用 `<install-dir>/connector.sh` 或全局 CLI 驱动；路径调整为 `<install-dir>/data/connector.json`、`<install-dir>/data/secrets/pat.txt`、`<install-dir>/logs/`、`<install-dir>/.run/connector.pid`；启停改为 `feedstock-connector start/stop/restart`；清理用 `feedstock-connector uninstall --purge-data --yes`（或显式清理）并回收后台 pid；敏感扫描目标与 `DeployCtx` 路径同步。`tests/deploy/run_deploy_verification.py` 的包必需项/校验清单可加入 4 个顶层模板。
- **`scripts/package-connector.sh` 新行为**：解压后强制断言顶层 4 个模板与 `install-connector.sh --help`；`--smoke` 仍按原 wrapper 逻辑运行（未改）；`package-info.txt` 新增 `installer_help_ok: true`。`--no-build` 复用 `src/connector/dist-package/` 时，`verify-package` 现在会额外跑安装器生命周期（约数秒）并依赖 Linux 包内 `dist/instance.js`。
- **新增测试入口**：`bash tests/connector/test-standalone-install.sh`（约 15-20s；依赖 bash/coreutils/node；伪 TTY 交互与冲突用例在缺少 util-linux `script` 时跳过；打包产物段会优先复用已含 `install-connector.sh` 的 `tmp/connector-package/*linux*.tar.gz` 或 `src/connector/dist-package/*linux-x64.tar.gz`，缺失时在存在离线运行时缓存与 `npm` 时自动离线构建，否则跳过）；建议纳入 `tests/connector/README.md` 与 T08 的验证入口。`tests/connector/README.md` 仍描述直接运行 wrapper 的旧打包验证流程，需补充安装器布局。
- **文档要点**：`docs/connector.md`/`docs/connector-setup.md`/`docs/deployment.md` 说明独立包顶层 `install-connector.sh` 的选项/环境变量/退出码、`app/ data/ connector.sh install.env` 布局、`install.env` 字段、首次 setup 与升级/`--reconfigure`/端口变更约束、后台 `.run/` 与 `logs/`（无 systemd）、全局 CLI/指针/PATH 提示、卸载保留数据与 `--purge-data --yes`、非交互默认 `--public-fetch-url`、`--cli-dir`/`--force-cli` 冲突规则；删除“解压后直接运行 `bin/feedstock-connector`”作为安装方式的描述（可直接启动/排障仍可用）。文档不得出现 `skills/` 安装说明或任务号/历史叙述（`scripts/check-docs.sh` 会扫描脚本与测试）。
- **验收数据刷新**：当前构建 Linux 包 33 文件、Windows zip 37 文件（T05 合入后 Windows 条目可能变化）；Linux 包 sha256 `99210ced...`（提交 `93a44bc`，T03/T05 合入后需重新构建并刷新 `docs/acceptance-record.md` 数字/哈希）；`tests/deploy/run_offline_package_verification.py` 仍涉及容器安装器（T03 范围），与本 ticket 无直接冲突。

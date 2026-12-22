Status: ready-for-agent
Type: task
Area: deployment
Blocked by: 01, 02, 06
Write scope: `scripts/install-connector.sh`、`scripts/package-connector-container.sh`、`docker/connector-compose.yaml`（如确需）、`tests/connector/test-container-install.sh`

# 03 Linux 容器安装器

## 背景

Linux 容器离线包（`scripts/package-connector-container.sh` 产出）安装后的连接器需要接入全局 CLI `feedstock-connector`、当前实例指针与统一实例控制入口；同时不再包含/校验/安装 SKILL。01 已交付 `<install-dir>/connector.sh` 模板与状态协议，02 已交付全局 CLI 模板与安装辅助，06 已从连接器包移除 SKILL。本任务把容器安装器接到这些公共能力上。

先读 `.scratch/connector-global-cli/spec.md` 第 3.1–3.8、4.1、6（T03）节、01/02/06 已合并的代码与 `Comments`，以及 `tmp/notes/connector-global-cli/` 下的探索笔记（若存在）。

已合并的公共件（直接复用，不要重写）：
- 实例控制入口模板：`scripts/connector-control.sh`（T01；安装为 `<install-dir>/connector.sh`，容器分支已实现 `start/stop/restart/logs/setup/ingest/uninstall/status/info` 与容器内 `dist/instance.js` 查询；`ingest` 的宿主路径挂载为本任务新增）。
- 全局 CLI 模板与安装辅助：`scripts/connector-cli.sh`、`scripts/connector-cli-install.sh`（T02；先写 `install.env` + `connector.sh` 后调用安装辅助；安装辅助会更新 `GLOBAL_CLI_PATH` 与指针；详细接口见 T02 `Comments`）。
- 容器镜像必须重建以包含新的 `dist/instance.js`（`scripts/package-connector-container.sh` 默认从提交 `HEAD` 构建；不要把旧镜像包当作新功能验证）。
- 旧 `tests/deploy/run_offline_package_verification.py` 中 `connector.sh down --volumes` 等旧命令断言属 T08；本任务可新增/运行自己的 `tests/connector/test-container-install.sh`，若进行实栈验证需自行用 `uninstall --purge-data --yes` 或 Compose 清理。

## 交付

### 1. `scripts/install-connector.sh`（容器安装器）

- 保留现有安装/升级/重新配置流程、离线镜像加载、Compose 项目与数据目录语义；首次安装仍运行 setup，升级保留 `data/`。
- 移除 SKILL 相关逻辑（06 已做基础清理；本任务确认最终安装器中没有 `skills/` 校验、复制、信息输出或帮助描述）；升级时若存在旧 `<install-dir>/skills` 目录应移除，不保留。
- 写入 `install.env` 增加 `INSTALL_KIND=container`；保留 `INSTALL_FORMAT=1`、`INSTALL_DIR` 等现有字段；补充 `GLOBAL_CLI_PATH=<已安装全局 CLI 绝对路径>`（供 01 的卸载逻辑使用）。同步更新 `connector.env`/安装状态生成逻辑，避免破坏 Compose 环境。
- 复制 01 的 `scripts/connector-control.sh` 为 `<install-dir>/connector.sh`（0755，原子更新；内容与本安装 `INSTALL_KIND=container` 兼容）。不再使用旧的内嵌 `connector.sh` heredoc；删除旧的 `up`/`down` 命令面，统一为 `status/info/start/stop/restart/setup/ingest/logs/uninstall/help`。
- 安装/更新全局 CLI（使用 02 的模板/安装辅助或等价逻辑）：
  - 目标位置：root `/usr/local/bin/feedstock-connector`；普通用户 `$HOME/.local/bin/feedstock-connector`；新增安装选项 `--cli-dir <目录>` 覆盖。
  - 新增 `--force-cli`：未知同名文件时显式覆盖；交互模式询问“清空并替换 / 取消并改用 --cli-dir”（默认取消）；非交互模式失败并提示 `--cli-dir` 或 `--force-cli`。
  - 项目 marker 文件自动更新；不静默覆盖未知文件。
  - 安装后检测 PATH，若 CLI 目录不在 PATH，打印需执行的 shell 配置命令（不自动修改 profile）。
  - 替换 `@FEEDSTOCK_CONNECTOR_VERSION@` 占位符（与 02 约定）；安装/升级后更新当前实例指针（`~/.config/feedstock-connector/current`，目录 0700、文件 0600，拒绝符号链接/相对路径）。
- 保留旧的 `--install-dir`、`--project-name`、`--port`、`--reconfigure`、`--non-interactive`、`--` 透传 setup 参数等选项与环境变量；更新 `--help`（中文）说明新选项、全局 CLI、实例控制入口、卸载与升级行为。
- 安装结束输出与 `install-info.txt` 使用新命令面（`feedstock-connector status` / `<install-dir>/connector.sh start` 等），显示全局 CLI 路径/指针/卸载命令；不打印秘密；不再显示技能目录。
- 容器 `ingest` 的统一体验（重要）：SKILL/用户只调用 `feedstock-connector ingest --request <ingest-request.json>`，而请求里的 `local_disk_path` 是宿主文件路径，容器内默认只能看到挂载的 `/data`。为避免容器形态接入失效，`connector.sh ingest`（或运行期 helper）需要把请求中引用的**宿主绝对路径源文件**以只读方式逐个挂载到容器内同一绝对路径（不挂载整个宿主、不修改请求内容、去重、路径不存在/不可读/非绝对路径时给出中文错误与下一步）；挂载后以原有 stdin 方式传入请求，同时兼容请求中本来就是 `/data/...` 的旧用法。若无法安全实现相对路径映射，明确拒绝相对路径并提示使用绝对路径（与 T07/T08 文档一致）。不要扩大容器权限或泄露宿主其他目录。
- 卸载：由 `<install-dir>/connector.sh uninstall`（01 实现）处理；安装器生成的 `install.env` 必须提供 01 卸载所需字段（`INSTALL_KIND`、`GLOBAL_CLI_PATH`、数据目录等），并确保容器 Compose 项目/镜像/数据目录清理安全。确认卸载不会误删其他实例的全局 CLI 与指针（由 01 实现、本任务字段配合）。

### 2. `scripts/package-connector-container.sh`

- 不再运行/打包/校验 SKILL；从包和校验列表中移除 `skills/`。
- 将 01 的 `connector-control.sh` 与 02 的全局 CLI 模板（以及安装辅助如有）复制到发布包，使安装器可在目标机安装；保持包顶层 `install-connector.sh` 为一级目录（现有行为不变）。
- 包内容校验：必须含 `install-connector.sh`、`connector-control.sh`、全局 CLI 模板、Compose、镜像、`RELEASE-INFO`；不得含 `skills/`、源码/测试/构建文件/开发文档。更新 `package-info.txt` 的 `contents` 描述（不再写 skills）。
- 保持镜像构建与离线复用逻辑（`--rebuild` / 当前版本复用）与现有验证；确保安装包解压后可直接执行 `install-connector.sh`。

### 3. 测试与验证

- 交付 `tests/connector/test-container-install.sh`（可 stub Docker；若 Docker 可用则跑真实 Compose 冒烟，否则至少覆盖安装器参数/布局/冲突/指针/全局 CLI 接入/卸载转发；可用临时 HOME/XDG 隔离，不触碰人工验收环境与开发栈）。
- 至少验证：`--help`；非交互安装到临时目录（可用 Docker 或 stub）后 `INSTALL_KIND=container`、`connector.sh` 与 `GLOBAL_CLI_PATH` 存在、全局 CLI 可执行 `status --json`/`--help`/`start`/`stop`/`restart`、旧 `skills/` 被清理、卸载默认保留 `data/` 并清理 `connector.sh`/`app/`/CLI/指针（`--purge-data` 显式删除）、其他实例指针不被误删；`--cli-dir`/`--force-cli`/非交互冲突行为；未知命令退出 2；`ingest` 对宿主绝对路径的只读挂载参数构造（stub docker 断言挂载点/去重/错误路径/相对路径拒绝），实栈由 T08 覆盖。
- 若 Docker 不可用或耗时，可做静态/干跑验证并在 Comments 明确标注未覆盖项；最终完整实栈由 T08/e2e-installers 覆盖。
- 不编辑 `tests/deploy/*` 与 `docs/*`（T08 统一更新）；不修改 `src/connector/**` 与 `.agents/**`。

## 验收

- 容器包不包含 `skills/`，安装器不再处理 SKILL。
- 新终端在任意目录可通过 PATH 调用 `feedstock-connector status`、`ingest`（由 T08/e2e 实栈验证）。
- 安装后 `install.env` 含 `INSTALL_KIND=container`，实例控制入口为 `<install-dir>/connector.sh`，支持公共命令。
- 全局 CLI 冲突处理、`--cli-dir`、`--force-cli`、PATH 提示、当前指针更新与卸载安全符合 spec。
- `--help` 与安装输出中文且给出下一步；泄露秘密扫描无命中。

## 验证

- `bash -n scripts/install-connector.sh scripts/package-connector-container.sh`
- `bash tests/connector/test-container-install.sh`
- 可行时运行 `bash scripts/package-connector-container.sh --rebuild` 并解包检查内容/帮助；或复用已有包/镜像做安装验证。
- 在 `Comments` 记录实际命令、退出码、关键产物与未覆盖项（尤其若 Docker 未实跑）、给 T08 的测试/文档要点。

## Comments

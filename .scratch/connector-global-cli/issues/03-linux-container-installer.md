Status: done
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

### 交付记录（implementer，分支 `t03-container-installer`）

- 分支：`t03-container-installer`（基于 `integration/connector-global-cli@d99073c`）。实现提交：`b5184c5`（`feat(connector): 容器安装器接入全局 CLI 与统一实例控制入口`）；补充提交：`2f52010`（`fix(connector): 卸载帮助不再描述旧技能目录`，仅帮助措辞，无行为变化）；本 ticket 更新为其后的文档提交。收尾合并 `integration/connector-global-cli` 时为 `Already up to date`。
- 改动文件：
  - `scripts/install-connector.sh`：移除旧内嵌 `connector.sh` heredoc；复制 `connector-control.sh` 为 `<install-dir>/connector.sh`（0755、临时文件 + `mv` 原子更新）；`install.env` 增加 `INSTALL_KIND=container` 并保留 `GLOBAL_CLI_PATH`；新增 `--cli-dir`/`--force-cli`；setup/启动后调用 `connector-cli-install.sh install`（先写 `install.env` + `connector.sh`，再装 CLI/更新指针）；升级保留 `data/`、`INSTALLED_AT` 与既有 CLI 位置，清理旧 `<install-dir>/skills` 与 `data/skills`，拒绝同目录切换安装形态；`install-info.txt`/结束输出改为新命令面；`--help` 中文。
  - `scripts/package-connector-container.sh`：发布包顶层新增 `connector-control.sh`、`connector-cli.sh`、`connector-cli-install.sh`（与 `install-connector.sh` 同级，保持 `install-connector.sh` 一级目录）；必需文件与 `bash -n` 校验覆盖 4 个脚本；禁止项增加 `scripts/`；`package-info.txt` 的 `contents` 改为 `installer-control-cli-and-image`；`--rebuild`/复用逻辑保持不变。
  - `scripts/connector-control.sh`：`ingest` 容器分支支持宿主绝对 `local_disk_path` 只读挂载；更新 `ingest` 帮助与文件头注释。其余公共命令/standalone 分支未改。
  - `tests/connector/test-container-install.sh`（新增，308 断言）：stub Docker + 隔离 HOME/XDG/PATH/临时目录，不触碰真实 `~/.local/bin`、`~/.config/feedstock-connector`、`/usr/local/bin`。
  - 未改：`docs/**`、`tests/deploy/**`、`src/connector/**`、`scripts/connector-cli*.sh`、`docker/connector-compose.yaml`、`.agents/**`。

#### 1. 安装器接口与行为

- 顺序：预检/参数校验 → 加载镜像 → 写 `app/`、`data/`、`connector.env`、`install.env`、`connector.sh` → 首次/`--reconfigure` 运行 setup → `compose up -d` + 健康检查 → 调用全局 CLI 安装辅助 → 写 `install-info.txt` 并输出摘要。
  - 先写 `install.env`（含 `INSTALL_FORMAT=1`、`INSTALL_KIND=container`、`INSTALL_DIR`、`PROJECT_NAME`、`CONNECTOR_PORT`、`CONNECTOR_DATA_DIR`、`HOST_UID/HOST_GID/CONNECTOR_UID`、`CONNECTOR_IMAGE`、`SOURCE_VERSION/SOURCE_COMMIT`、`INSTALLED_AT/UPDATED_AT`、升级时保留的旧 `GLOBAL_CLI_PATH`）与 `connector.sh`，再调用 `bash "$SCRIPT_DIR/connector-cli-install.sh" install --template "$SCRIPT_DIR/connector-cli.sh" --install-dir "$TARGET" --version "$SOURCE_VERSION" [--cli-dir ...] [--force-cli] [--non-interactive]`；stdout 只取已安装 CLI 绝对路径，辅助的提示（冲突/取消/PATH）原样走 stderr。
  - 辅助退出码 2/3 原样作为安装器退出码返回并保留其提示；此时连接器本体已安装/运行，`GLOBAL_CLI_PATH` 与当前指针未写入，重跑（`--force-cli` 或 `--cli-dir`）即可完成 CLI 安装。
  - 升级且未传 `--cli-dir` 时：若 `install.env` 有旧 `GLOBAL_CLI_PATH`，自动把其目录作为 `--cli-dir` 传给辅助以保持 CLI 位置稳定（`--cli-dir` 显式传入时以新值为准，旧位置本项目 CLI 不会自动删除，避免影响其他实例）。
  - `--cli-dir` 在参数解析后即校验：必须绝对路径、非空、若存在必须是目录；相对路径在调用 Docker 前即拒绝。
  - 同目录切换：`install.env` 中已有 `INSTALL_KIND` 且不是 `container`（如 `standalone`/`windows`）时拒绝并提示改用新目录/对应安装器；旧安装缺少 `INSTALL_KIND` 时按 container 升级并补写（无兼容层）。
  - 安装摘要/`install-info.txt` 显示：安装目录、数据目录、版本、Compose、镜像、全局 CLI 路径、当前指针路径、控制入口、常用命令（`feedstock-connector status/start/stop/restart/logs/ingest`）、卸载命令；不打印 PAT/凭据/私钥/证书内容，不提及技能目录。
- 实例控制入口：`<install-dir>/connector.sh` 为 `scripts/connector-control.sh` 的原子副本（0755），公共命令为 `status/info/start/stop/restart/logs/setup/ingest/uninstall/help`；旧 `up`/`down` 命令退出 2（未知命令）。
- 卸载：由 `connector.sh uninstall` 处理；`install.env` 提供 `INSTALL_KIND`、`GLOBAL_CLI_PATH`、`CONNECTOR_DATA_DIR`、`CONNECTOR_IMAGE`、`PROJECT_NAME` 等字段；默认保留 `data/`，`--purge-data` 显式删除，非交互无 `--yes` 退出 2；当前指针指向其他实例时保守保留全局 CLI 与指针（已测）。

#### 2. 容器 ingest 宿主绝对路径只读挂载

- 触发：容器 `ingest` 的请求文件包含 `local_disk_path` 时，先用连接器镜像内 node 做一次只读扫描（`docker run --rm -i --pull=never --entrypoint node --network none --user <uid:gid> <image> -e <脚本>`，请求经 stdin 传入；不挂载任何宿主目录），输出 NUL 分隔的 `files[].local_disk_path` 列表；请求不含 `local_disk_path` 时不启动扫描容器（旧行为不变）。
  - 请求文件为 `-` 时先把 stdin 暂存到 `mktemp -d` 临时目录（0700/0600，EXIT trap 清理），扫描与最终 ingest 都从暂存文件经 stdin 传入，请求字节不变。
- 挂载规则（宿主侧校验后追加 `-v "<路径>:<路径>:ro"`）：
  - 仅挂载请求显式引用的普通文件；重复路径去重（扫描端 + 宿主端）；不挂载父目录/整个宿主；不修改请求内容。
  - 容器内 `/data` 已由 `data/` 挂载提供：`local_disk_path` 为 `/data` 或 `/data/...` 时直接使用，不额外挂载（兼容既有离线验证/文档用法）。
  - 位于宿主 data 目录下的文件按宿主绝对路径只读挂载（不自动改写为 `/data/...`）。
  - 相对路径、非规范化（`.`/`..`/`//`/`/`）、含控制字符、含冒号（Docker `-v` 分隔符）、目录/非普通文件、容器系统路径一律拒绝；容器系统路径包括 `/app`、`/bin`、`/sbin`、`/lib`、`/lib32`、`/lib64`、`/libx32`、`/usr`、`/etc`、`/proc`、`/sys`、`/dev`、`/run`、`/boot`、`/root`、`/var/run`、`/var/lib/docker`、`/var/lib/containerd`（避免借挂载覆盖容器运行时代码或触碰容器系统目录）。
  - 源文件缺失/当前用户不可读在启动 ingest 容器前报错；缺失/不可读退出 1，相对/规范化/目录/冒号/系统路径/非法 JSON 退出 2；错误均为中文并含“下一步”。非法 JSON 仅在请求含 `local_disk_path` 时由扫描提前识别。
  - 未扩大容器权限：扫描容器无网络、无挂载；ingest 容器仍为 `--rm -i --pull=never --network host --user <uid:gid>` + `data:/data` + PAT 挂载 + 这批只读文件挂载；不挂载 `/var/run/docker.sock` 或其他宿主目录。
- 帮助：`connector.sh ingest --help` 与脚本头部注释同步说明宿主绝对路径只读挂载、`/data` 直接使用、相对路径/系统路径/不可读拒绝与下一步。

#### 3. 验证命令与结果

- `bash -n scripts/install-connector.sh scripts/package-connector-container.sh scripts/connector-control.sh tests/connector/test-container-install.sh`：通过。
- `bash tests/connector/test-container-install.sh`：`pass: 308, fail: 0`（约 20s；stub Docker；覆盖 `--help`/相对 `--cli-dir`、首次安装与布局/`install.env`/指针/全局 CLI、PATH 调用与 `status --json`/`info --json`/`--help`/`start`/`stop`/`restart`/`logs`/未知命令、升级保留 data/与 `INSTALLED_AT`、旧 `skills/` 清理、`--reconfigure`、同目录形态切换拒绝、非交互冲突退出 3/`--force-cli`/`--cli-dir` 含空格、伪 TTY 交互冲突取消/确认、ingest 混合宿主路径/去重/含空格/`/data` 兼容/stdin 请求/全局 CLI `--home` 转发、相对/缺失/不可读/目录/系统路径/冒号/非法 JSON 拒绝、卸载默认保留数据/`--purge-data`/非交互确认/其他实例指针与 CLI 保护、敏感模式扫描）。
- `bash tests/connector/test-control-entry.sh`：`388 passed, 0 failed`（未改该测试；容器 ingest 无 `local_disk_path` 时行为与旧断言一致）。
- `bash tests/connector/test-global-cli.sh`：`pass: 649, fail: 0`（未改 T02 实现）。
- `bash scripts/check-docs.sh`：`OK`（80 Markdown、771 链接；历史词扫描无命中）。
- `bash scripts/package-connector-container.sh --rebuild`：rc=0（补充提交 `2f52010` 仅调整卸载帮助措辞，未重新打包；最终包以合并后 HEAD 重跑为准）；镜像 `feedstock-connector:b5184c5f3`（`docker run ... node` 验证镜像内 `dist/instance.js`/`cli.js`/`server.js` 均存在）；离线包 `tmp/connector-container-package/feedstock-connector-b5184c5f3-linux-amd64.tar.gz`（70,564,434 bytes，sha256 `68455a58e027dc5e2107b931eae9c1fe0d6e1b9ee31a73d7cbff541f624598ae`）；解包仅 15 个条目（顶层 4 脚本 + `RELEASE-INFO` + `docker/connector-compose.yaml` + 3 份 docs + `images/{manifest.env,connector.tar}`），无 `skills/`、`scripts/`、源码/测试；`package-info.txt` 的 `contents: installer-control-cli-and-image`；解包后 `bash install-connector.sh --help` rc=0，中文且含 `--cli-dir`/`--force-cli`/全局 CLI/控制入口/卸载，无 skills/up/down 文案。
- 真实 Docker 冒烟（手工，临时目录已清理）：
  - 用重建镜像执行 `FEEDSTOCK_INGEST_PATH_SCAN_V1` 脚本（`--network none`），含重复与含空格路径的请求输出 NUL 列表并去重，正确保留 `/data/...`。
  - 用解包后的控制入口 + 重建镜像 + 真实 Docker 对临时安装目录执行 `connector.sh status --json` / `info --json`：rc=0，固定 8 字段/8 字段，`process_state=stopped`、`online=unknown`，stdout 仅 JSON，stderr 为空，无 PAT/凭据泄漏。
- 未运行：完整真实容器 `install-connector.sh`（setup 对接真实中心/CA/账户）→ `start/stop/restart` → 真实 `ingest`（含宿主绝对路径）→ 卸载的实栈；由 `tests/deploy` 离线包实栈与 T08 覆盖。

#### 4. 未覆盖项 / 遗留风险

1. 真实中心下的首次 setup、容器健康等待、真实 ingest 成功路径（宿主路径挂载后由容器内 CLI 读取并上传）未在本任务实跑；T08/e2e-offline-packages 需覆盖。stub 测试与真实扫描/status 冒烟已分别覆盖参数构造与镜像/控制入口可用性。
2. 默认 CLI 位置 `/usr/local/bin`（root）未实测（测试以非 root 的 `~/.local/bin` 覆盖默认位置；始终避免触碰系统目录）。
3. 升级时显式改变 `--cli-dir` 或从旧 `GLOBAL_CLI_PATH` 迁移：辅助会安装到新位置并更新 `GLOBAL_CLI_PATH`/指针，但旧位置的项目 marker CLI 不会自动删除（避免误删仍被其他实例使用的共享 CLI）；如需清理，用户可手动删除旧 marker 文件或由后续任务决定。
4. 首次安装的 CLI 冲突（非交互退出 3）发生在 setup/启动之后：连接器本体已可用，CLI/指针未写入；重新运行并加 `--force-cli`/`--cli-dir` 即可完成。若 `--reconfigure` + CLI 冲突，旧 `install-info.txt` 可能仍是上次内容（安装器以非零退出，需重跑）。
5. 宿主路径挂载必须按连接器主机绝对路径；`/data` 始终指容器数据目录（即 `<install-dir>/data`），宿主其他 `/data/...` 文件不会被挂载（与原 `/data` 用法一致）；相对路径被拒绝。`/root` 等容器系统路径按安全策略拒绝；root 用户的数据应放在 `/srv`、`/opt`、`/mnt` 等普通路径。root 安装时容器以 `CONNECTOR_UID=10001` 运行，宿主源文件需对该 UID 可读（如 0644 或 other 可读），否则容器内读取会失败并提示源文件不可读。
6. 镜像内 node 扫描依赖连接器镜像可用（ingest 本身也依赖）；镜像缺失时扫描失败并给出“确认 Docker 服务与连接器镜像可用”的下一步。

#### 5. 给 T08 的测试与文档要点

- `tests/deploy/run_offline_package_verification.py`：
  - 清理改用 `connector.sh uninstall --purge-data --yes`（或 `stop` + 显式清理）；旧 `down --volumes` 已是未知命令（退出 2）。
  - 安装调用需隔离 CLI/指针环境：传 `--cli-dir <临时目录>` 或注入隔离的 `HOME`/`XDG_CONFIG_HOME`，避免非交互冲突（退出 3）或写入真实 `~/.local/bin`、`~/.config/feedstock-connector`；`--project-name` 保持独立栈。
  - 安装后新增断言：`install.env` 的 `INSTALL_KIND=container`、`GLOBAL_CLI_PATH`、`INSTALL_DIR`；`connector.sh` 为公共模板且无 `up/down`；全局 CLI（传入的 `--cli-dir/feedstock-connector`）执行 `status --json`（固定 8 字段、`online=unknown` 或经中心确认）、`info --json`、`start/stop/restart`、`logs`、`uninstall`；升级后 `skills/` 不存在、`data/` 与 `INSTALLED_AT` 保留、CLI/指针仍正确；卸载默认保留 `data/`、`--purge-data --yes` 删除、非交互无 `--yes` 退出 2；其他实例指针不被误删。
  - 包内容断言：顶层含 `install-connector.sh`、`connector-control.sh`、`connector-cli.sh`、`connector-cli-install.sh`、`docker/connector-compose.yaml`、`RELEASE-INFO`、`images/*`、`docs/*`；不含 `skills/`、`scripts/`、源码/测试；`package-info.txt` 的 `contents` 期望改为 `installer-control-cli-and-image`。
  - `ingest`：现有 `/data/fixture/hello.txt` 请求仍可用；可新增宿主绝对路径请求（如 `work/ingest-src/...`，不在 data/ 下）验证真实挂载成功；注意 `ingest` 会在最终容器前额外启动一次 `--entrypoint node --network none` 扫描容器（无挂载、`--rm`），不要断言“只启动一个容器”或把该容器计入运行期挂载检查。
- `scripts/e2e-installers.sh` 及部署测试的复用/兼容检查：当前只比较 `src/connector`；需把 `scripts/install-connector.sh`、`scripts/connector-control.sh`、`scripts/connector-cli.sh`、`scripts/connector-cli-install.sh`、`scripts/package-connector-container.sh` 纳入比较，避免复用旧包/旧镜像；`package-connector-container.sh` 本身按 HEAD 构建，验证前需先提交并 `--rebuild`。
- 文档（`docs/connector-container.md`、`docs/connector.md`、`docs/connector-setup.md`、`docs/deployment.md`，及 `tests/connector/README.md`）：更新容器包内容（顶层 4 脚本）、`package-info.txt` `contents` 值、`install.env` 字段、`--cli-dir`/`--force-cli`/PATH 提示/指针/升级保留 CLI 位置与同目录形态切换拒绝、`connector.sh` 命令面（无 `up/down`）、卸载语义（默认保留 data、`--purge-data --yes`）、全局 CLI 接入；补充容器 `ingest` 宿主绝对路径只读挂载、`/data` 直接使用、相对路径/容器系统路径（`/app`、`/etc`、`/usr`、`/var/run`、`/root` 等）/目录/冒号/不可读拒绝与退出码，以及“根用户数据放 `/srv`、`/opt` 等普通路径”的说明。
- `tests/connector/README.md`：补充 `test-container-install.sh` 的运行方式、依赖（bash/coreutils/python3/node/openssl/可选 util-linux `script`）、隔离策略与覆盖范围；说明 `test-control-entry.sh`、`test-global-cli.sh` 仍独立通过。
- `docs/acceptance-record.md`/验收摘要：包大小/哈希/条目数请按最终合并后的重新打包结果刷新，勿照抄本 ticket 的临时提交哈希。

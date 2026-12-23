Status: done
Type: task
Area: deployment
Blocked by: none
Write scope: `src/connector/src/**`（不含 `setup.ts`）、`src/connector/test/**`、`scripts/connector-control.sh`、`src/connector/windows/connector.cmd`、`src/connector/windows/connector.ps1`、`tests/connector/test-control-entry.sh`

# 01 实例状态与实例控制协议

## 背景

规划 `.scratch/connector-global-cli/spec.md` 要把“连接器安装”与“Agent SKILL 交付”拆开。全局 `feedstock-connector` 只负责选择实例并把命令分发给实例控制入口；真正与安装目录、进程/容器、配置与 PAT 交互的是安装目录内的控制入口。因此必须先固定并实现公共控制协议：`status` / `info` / `start` / `stop` / `restart` / `setup` / `ingest` / `logs` / `uninstall` / `help`，以及 `status --json` 的本地状态 + 中心 `online` 合并。

先读 `.scratch/connector-global-cli/spec.md` 第 3.1–3.5、3.8、4、6（T01）节；本文只补充实现边界与协作约定。

## 交付

### 1. 运行时状态/信息支持（Node）

- 在连接器运行时增加可复用的状态/信息查询能力（建议扩展 `dist/cli.js` 或新增 `dist/control.js`），供 Linux 控制入口与 Windows 控制入口调用；不改变 `serve` / `setup` / `ingest` 的既有行为与契约。
- 输入：安装目录（或 `install.env` / `connector.json` / PAT 文件路径）。默认安装布局中配置位于 `<install-dir>/data/connector.json`，PAT 位于 `<install-dir>/data/secrets/pat.txt`；兼容 `connector.json` 中 `ca_cert_file` 指定或使用系统信任库的 CA 配置。
- `online`：用安装目录里的连接器配置（`connector_id`、`center_url`、CA 信任）与 PAT，调用中心 `POST /api/v1/connectors/detail?connector_id=...` 查询连接器 `online`；中心可达且响应合法时得到 `true`/`false`，无法查询（无配置、无 PAT、PAT 无效/过期、中心不可达、响应异常）时为 `"unknown"`。不得因为 `online` 查询失败而泄露 PAT/凭据/私钥/证书内容或让 `status` 非零退出。
- `status --json` 必须输出固定字段（可按 spec 3.4 的顺序/名称）：
  - 必填：`install_kind`、`install_dir`、`config_path`、`pat_file`、`center_url`、`process_state`（`running|stopped|unknown`）、`online`（`true|false|"unknown"`）、`control_entry`。
  - 字段值不含任何秘密；`config_path`/`pat_file`/`install_dir` 可用绝对路径。
  - 进程状态由各平台控制入口计算后传给运行时，或由运行时按安装类型读取（容器/进程/pid）；无论哪种，最终 JSON 字段与语义必须一致。
- `info --json`：返回安装基本信息（至少 `install_kind`、`install_dir`、`config_path`、`pat_file`、`center_url`、`control_entry`、`source_version`），无秘密。
- 面向人的 `status`/`info` 输出中文；失败/未 setup/进程未运行/中心不可达时给出可复制的下一步命令。不可在非 JSON 输出中打印 PAT、连接器凭据、私钥或证书内容。
- 注意：`src/connector/src/setup.ts` 由 06 负责（移除绑定 SKILL）；本任务不要改 `setup.ts`，如确实需要改动先与 lead 协调。

### 2. Linux 实例控制入口模板：`scripts/connector-control.sh`

交付一个独立、可复制的 bash 模板，由安装器安装为 `<install-dir>/connector.sh`（0755）。它从自身目录读取 `install.env` / `connector.env` / `data/`，不依赖仓库路径。

支持命令与语义：

```text
status [--json]
info [--json]
start
stop
restart
setup [setup 参数...]
ingest --request <file> [其他 ingest 参数...]
logs [--lines N] [-f]
uninstall [--purge-data] [--yes]
help
```

- 按 `install.env` 的 `INSTALL_KIND` 分支：
  - `container`：`start/stop/restart` 映射 Docker Compose（`compose up -d` / `compose down --remove-orphans` / 重启）；`logs` 读取 Compose 日志；`setup` 沿用一次性容器运行 setup 后重启；`ingest` 在容器内运行。`stop`/`restart` 不得删除 `data/`。
  - `standalone`：`start` 在后台运行 `<install-dir>/app/runtime/bin/node <install-dir>/app/dist/server.js --config <data>/connector.json`，pid 写 `<install-dir>/.run/connector.pid`，stdout/stderr 写 `<install-dir>/logs/`；`stop` 终止该 pid 并清理 pid 文件；`restart` 先停后启；`logs` 读日志文件（支持 `--lines`、`-f`）；`setup` 直接运行 app 内 `dist/cli.js setup --install-dir <data>` 并按需重启；`ingest` 直接运行 app 内 `dist/cli.js ingest --config <data>/connector.json --request ...`。不注册 systemd；`stop`/`restart` 不得删除 `data/`。
  - `windows`（由 `connector.ps1` 实现同等协议，见下）。
- `status`：先输出基本信息，再显示本地状态与在线状态；健康/运行判断的下一步提示要准确（例如 `feedstock-connector start`、`feedstock-connector logs --lines 100`）。退出码约定：状态查询成功（即使进程 stopped 或 online unknown/false？）需在实现中固定并记录；建议 `status` 查询本身成功返回 0，仅参数/安装损坏返回 2，便于脚本读取 JSON。`--json` 模式 stdout 必须只有 JSON，提示/诊断写 stderr。
- `uninstall`：
  - 默认保留 `data/`；`--purge-data` 才删除数据；交互模式再次确认；非交互（无法确认）未显式 `--yes` 时拒绝并给出 `--yes` 提示；`--yes` 跳过确认。
  - 移除：实例控制入口、`app/`、运行时、日志、`.run/`、`install.env`、`install-info.txt`（如存在）；容器形态先停止并移除容器（不删数据卷/目录）；全局 CLI 仅当它是本项目生成（带 marker）且安全时才删除；当前指针仅当指向本安装目录时才删除；Windows 相关项由 T05 处理。
  - 安全：不删除其他实例的全局 CLI 与当前指针；递归删除前校验目标均位于安装目录内（`data/` 清理同样校验）。
  - 协调约定（与 T02 对齐）：
    - 全局 CLI marker：Linux 文件含一行 `# feedstock-connector-managed: v1`；Windows 含 `rem feedstock-connector-managed: v1`。
    - `install.env` 记录 `GLOBAL_CLI_PATH=<全局 CLI 绝对路径>`（安装器负责写入）；控制入口卸载时读取；若缺失则按默认安装位置探测并仅删除 marker 匹配者；当前指针指向其他安装时不得删除全局 CLI/指针。
- 帮助：`connector.sh help` / `--help` / `-h` 输出中文用法、命令说明与当前安装信息；`<command> --help` 可打印对应命令帮助并退出 0；未知命令/参数退出 2。`connector.sh` 无参数时显示帮助并退出 0（与全局 CLI 一致）。
- 退出码：帮助 0；未知命令/参数 2；命令失败按现有语义非零并在 stderr 给出下一步。

### 3. Windows 实例控制入口模板

- 交付 `src/connector/windows/connector.cmd`（CRLF）与配套 `connector.ps1`（CRLF），由 T05 安装为 `<InstallDir>\connector.cmd` 与所需辅助文件。
- 支持与 Linux 相同的公共命令（`status [--json]`、`info [--json]`、`start`、`stop`、`restart`、`setup ...`、`ingest ...`、`logs [--lines N] [-f]`、`uninstall [--purge-data] [--yes]`、`help`）。
- Windows 启动/停止复用现有托盘/pid 进程管理（不新增 Windows Service）：`start` 启动托盘/连接器，`stop` 停止连接器/托盘且不删除 `data/`，`restart` 重启；`setup`/`ingest` 调用 `app\runtime\node.exe` + `app\dist\cli.js`；`status`/`info` 使用运行时状态支持，进程状态由脚本读取 pid/进程；`logs` 读取 `<InstallDir>\logs\`；`uninstall` 调用卸载脚本并透传参数（T05 实现具体卸载逻辑）。
- 帮助中文（或至少面向用户的主要提示中文，与 T05 协调）；未知命令/参数退出 2；`help` 退出 0。
- 本环境无 PowerShell，可对模板做静态断言（marker、CRLF、命令映射、参数转发、不含秘密），Windows 原生执行保留人工验收。

### 4. 测试

- Node 测试（`src/connector/test/`）：状态/信息查询的 JSON 字段、`online` 为 `true`/`false`/`unknown`（fake center / 无 PAT / 中心不可达 / 非法响应）、无秘密输出（扫描 PAT/凭据/私钥/证书）、`info --json`、人类可读输出与下一步提示、退出码。
- Shell 测试（`tests/connector/test-control-entry.sh`，仅依赖 bash/node/python3；可 stub `docker`/`systemctl` 等外部命令）：
  - 生成临时安装目录，覆盖 `container` 与 `standalone` 两种 `INSTALL_KIND`；
  - `status --json` 字段与无秘密；`info --json`；`start/stop/restart` 不删除 `data/`；`logs` 参数；`uninstall` 默认保留数据、`--purge-data` 删除、交互确认默认否、非交互无 `--yes` 拒绝、只删除 marker 匹配的全局 CLI、指针指向其他安装时不误删；
  - `help`/`--help`/未知命令退出码。
- 测试脚本应可在仓库根直接运行（例如 `bash tests/connector/test-control-entry.sh`）。`tests/connector/README.md` 由 T02/T08 统一更新，本任务不编辑该文件，在 Comments 记录建议说明即可。

## 验收

- Linux `<install-dir>/connector.sh` 模板与 Windows `<InstallDir>\connector.cmd` 模板均覆盖公共命令，帮助与未知命令退出码符合 spec。
- `status --json` 字段稳定、完整、无秘密，`online` 中心确认或 `"unknown"`。
- `start/stop/restart` 不删除数据；`uninstall` 默认保留数据、`--purge-data` 显式删除、交互默认否、自动化需 `--yes`。
- 卸载不误删其他实例的全局 CLI 与当前指针。
- 中文帮助和失败时的下一步提示可用。

## 验证

- `cd src/connector && npm test && npm run typecheck`
- `bash tests/connector/test-control-entry.sh`
- 对 `scripts/connector-control.sh`、`src/connector/windows/connector.ps1`、`connector.cmd` 做语法/静态检查（PowerShell 不可用则做静态断言并在 Comments 说明）。
- 在 `Comments` 记录：控制入口命令签名、`status/info --json` 字段与退出码、全局 CLI marker 与 `install.env` 字段约定、T03/T04/T05 接入要点、遗留风险。

## Comments


### 2026-12-22 交付记录（T01）

- 分支：`t01-instance-control`（基于 `integration/connector-global-cli`）
- 代码提交：`37e110b feat(connector): T01 实例状态与实例控制协议`（本 Comments 为随后的文档提交）
- 关键文件：
  - `src/connector/src/instance.ts`（编译为 `dist/instance.js`，可执行：`node dist/instance.js status|info`）
  - `src/connector/src/setup-center.ts`（`connectorDetail(auth, connectorId, { timeoutMs? })`，默认行为不变）
  - `scripts/connector-control.sh`（0755，Linux 实例控制入口模板）
  - `src/connector/windows/connector.cmd`（ASCII + CRLF）、`src/connector/windows/connector.ps1`（UTF-8 BOM + CRLF）
  - `src/connector/test/instance-status.test.ts`（14 个用例）
  - `tests/connector/test-control-entry.sh`（373 条断言）
- 未改：`src/connector/src/setup.ts`、`dist/cli.js` 命令面与帮助、`package-entries.test.ts`、`docs/**`、`tests/deploy/**`、`.agents/**`、`package.mjs`。

#### 1. 控制入口命令面与退出码

```text
status [--json]
info [--json]
start [--timeout <秒>]
stop
restart [--timeout <秒>]
logs [--lines <N>] [-f]
setup [setup 参数...]
ingest --request <文件|-> [--pat-file <路径>] [--pat <PAT>]
uninstall [--purge-data] [--yes]
help [命令]
--help / -h / --version
```

- 退出码：帮助/`--help`/`-h`/`help [cmd]`/`<cmd> --help`/`--version` 为 0；未知命令或参数为 2；查询成功（含进程 stopped、online 为 false/unknown）为 0；安装不完整/未 setup 为 2 且 `--json` 不输出 JSON；命令失败非零并在 stderr 给出“错误：…/下一步：…”。
- `--json` 可写在命令前或命令后；只适用于 `status`/`info`（其他命令传 `--json` 退出 2）。`--home`/`FEEDSTOCK_CONNECTOR_HOME`/当前指针/默认目录的实例选择由 T02 全局 CLI 完成，实例入口不接受 `--home`。
- `status`/`info` 的 `--help` 与总帮助均为中文，包含常用示例、`--home`/`--json` 说明与下一步命令；`setup --help` 在独立包/Windows 委托 `dist/cli.js setup --help`，容器在 Docker+镜像可用时委托镜像内 `setup --help`，否则回退内置中文摘要；`ingest --help` 为内置中文帮助。
- standalone：`start` 后台运行 `app/runtime/bin/node app/dist/server.js --config data/connector.json`，pid 写 `.run/connector.pid`，stdout/stderr 追加到 `logs/connector.out.log`/`logs/connector.err.log`，等待配置的 `listen_host:listen_port` 可连接（默认 30s）；`stop` 先 SIGTERM 后必要时 SIGKILL、清理 pid 文件；`restart` 先停后启；`logs` tail 两个日志文件；`setup` 先停服→`node dist/cli.js setup --install-dir <data>`→仅当此前在运行才自动重启；`ingest` 运行 `node dist/cli.js ingest --config <data>/connector.json --request ...`，默认 `--pat-file <data>/secrets/pat.txt`。
- container：`start` = `compose up -d` + 等待健康（默认 60s）；`stop` = `compose down --remove-orphans`；`restart` = down 后 up；`logs` = `compose logs --no-color --tail N [-f] connector`；`setup` = 停服→一次性容器 `setup --install-dir /data --listen-port <port>`→up；`ingest` = 一次性容器 `ingest --config /data/connector.json --request -`，请求文件经 stdin 传入；外部 PAT 文件只读挂载 `/run/feedstock-pat`，data 目录内 PAT 映射为 `/data/...`。
- `stop`/`restart` 均不删除 `data/`；容器下从不传 `--volumes`；`--purge-data` 仅 `uninstall` 使用。
- `setup` 参数约束：`--install-dir/--config/--secrets-dir/--storage-dir/--listen-port` 由入口管理并拒绝（退出 2）；容器下 `--install-system-ca` 提示并忽略；未传 `--non-interactive` 且无 TTY 时退出 2 并给出 `--non-interactive` 示例（三种形态一致）。

#### 2. status / info JSON 与 online

`status --json` 固定 8 字段（按序）：

```json
{
  "install_kind": "container|standalone|windows",
  "install_dir": "...",
  "config_path": "...",
  "pat_file": "...",
  "center_url": "...",
  "process_state": "running|stopped|unknown",
  "online": true,
  "control_entry": "..."
}
```

- `online` 类型为 `true | false | "unknown"`：仅当中心 `POST /api/v1/connectors/detail?connector_id=...` 返回 200 且响应 `online` 为布尔时得到 true/false；无 PAT、PAT 文件为空/无效、CA 读取失败、401/403/404/5xx、超时、TLS/连接失败、畸形响应一律 `"unknown"`，不使 `status` 非零、不输出错误详情。
- 在线查询使用安装目录的 `connector_id`、`center_url`、`ca_cert_file`（存在则读取并作为信任锚；缺失用系统信任库；绝不禁用 TLS 校验）与 PAT；客户端为 `SetupCenterClient.connectorDetail`，默认 5000ms 超时。
- `process_state`：控制入口探测后通过 `--process-state` 传入；未传时 standalone/windows 读取 pid 文件（standalone `.run/connector.pid`，windows `logs/connector.pid`）并用 `/proc/<pid>/cmdline` 含 `server.js` 防 pid 复用，container 默认 `unknown`。控制入口探测：standalone 检查 pid + `/proc`；container 用 `compose ps -q` + `docker inspect .State.Status`，Docker/daemon 不可用时 `unknown`。
- 安装校验：`install.env` 缺失、`INSTALL_FORMAT!=1`、`INSTALL_KIND` 缺失/非法、`INSTALL_DIR` 与当前安装目录不一致、控制入口缺失，或 `data/connector.json` 缺失/非法 → 退出 2、不输出 JSON、stderr 中文 + `feedstock-connector setup`/重装提示。旧安装缺 `INSTALL_KIND` 明确拒绝（无兼容层）。
- `info --json` 固定 8 字段：`install_format`(1)、`install_kind`、`install_dir`、`config_path`、`pat_file`、`center_url`、`control_entry`、`source_version`（缺省回退配置的 `software_version`，再回退 `unknown`）；不查询中心。
- 容器内读 `/data` 而输出宿主路径：控制入口传 `--data-dir /data --display-data-dir "$CONNECTOR_DATA_DIR"`，因此容器 status/info 与 Docker 不可用 fallback 的 `config_path`/`pat_file` 一致为主机路径。
- Docker/镜像不可用 fallback（仅 container）：`status --json` 输出固定 8 字段 JSON（`online:"unknown"`、`process_state` 取 compose 可得状态或 `unknown`；`center_url` 从宿主 config 提取且拒绝含 `@`/引号/反斜杠/空白的值），stdout 仅 JSON、stderr 保持安静、退出 0；人类输出说明 Docker/镜像不可用并给出下一步。注意：fallback 不做 config JSON 校验（宿主机不要求 Node）；损坏 config + Docker 不可用时仍会输出 fallback JSON。
- 人类可读的 `status` 中文输出包含安装信息、进程/在线状态与按原因定制的下一步（`feedstock-connector start`、`logs --lines 100`、`setup`、`status` 等）；不打印 PAT、连接器凭据、私钥或证书内容。

#### 3. 卸载语义

- 默认保留 `data/`；仅 `--purge-data` 删除；`--yes` 跳过确认；非交互且未传 `--yes` → 退出 2 且不做任何修改；交互默认否；`--purge-data` 交互时二次确认（默认否，答否→保留数据继续卸载）。
- 停止服务后移除：`app/`、`logs/`、`.run/`、`.docker-config`、旧 `skills/`、`connector.env`、`install-info.txt`、`install.env`、`connector.sh`；容器先 `compose down --remove-orphans`（不删卷）；安装目录为空时 rmdir。
- 递归删除前校验目标位于安装目录内；目录符号链接只 unlink 不跟随；`--purge-data` 先校验数据目录真实路径位于安装目录内（外部 data 退出 2 且尚未开始删除）。
- 全局 CLI：仅删除本项目 marker 整行 `# feedstock-connector-managed: v1`、常规文件、非符号链接；候选路径优先 `install.env` 的 `GLOBAL_CLI_PATH`，缺失时探测 root=`/usr/local/bin/feedstock-connector`（仅 root）、`$HOME/.local/bin/feedstock-connector`。指针状态为 `missing`/`self` 才允许删 CLI；`other`（指向其他安装/非本实例绝对路径）或 `invalid`（符号链接/相对/多行/空）时保留 CLI 与指针并提示；指针仅在 `self` 时删除。
- Windows：`connector.ps1 uninstall [--purge-data] [--yes]` 调用 `uninstall-connector-windows.ps1 -InstallDir <InstallDir> [-PurgeData] [-Yes]`；**T05 必须为卸载脚本增加 `[switch]$Yes`** 并实现同样的确认/非交互语义（当前卸载脚本只有 `-PurgeData`）。

#### 4. install.env / marker / 指针约定（供 T02/T03/T04/T05）

- 必需：`INSTALL_FORMAT=1`、`INSTALL_KIND=container|standalone|windows`、`INSTALL_DIR`（与实际安装目录一致）、`CONNECTOR_DATA_DIR`（独立包可用 `DATA_DIR`；缺省 `<install-dir>/data`）、`SOURCE_VERSION`、`CONNECTOR_PORT`（默认 9044）、`GLOBAL_CLI_PATH`（全局 CLI 绝对路径，卸载用）。
- 容器另需：`PROJECT_NAME`、`CONNECTOR_IMAGE`、`CONNECTOR_UID`、`HOST_GID`、`HOST_UID`；保留 `connector.env`（模板在 install.env 缺字段时回退读取）。
- 独立包另需：`app/runtime/bin/node` 与 `app/dist/{server,cli,instance}.js`（整份 dist 复制即可）；`.run/`、`logs/` 由入口按需创建。
- 容器镜像必须由包含 `dist/instance.js` 的新 dist 重建；status/info 通过 `docker run --rm --pull=never --entrypoint node --network host --user <uid:gid> -v <data>:/data:ro <image> /app/dist/instance.js ...` 执行（镜像 `node:20-slim` 的 `node` 在 PATH；未改 `docker/connector-entrypoint.sh`，因为它只路由 serve/cli.js）。
- 全局 CLI marker：Linux `# feedstock-connector-managed: v1`；Windows `rem feedstock-connector-managed: v1`（T02/T05 安装器负责写入/更新）。
- 指针：Linux `${XDG_CONFIG_HOME:-$HOME/.config}/feedstock-connector/current`，单行绝对安装目录；Windows `%LOCALAPPDATA%\feedstock-connector\current`。T02/T03/T04/T05 写入；实例入口卸载只读并做上述安全判断。

#### 5. T03 / T04 / T05 / T08 接入要点与影响

- **T03 容器安装器**：把 `scripts/connector-control.sh` 安装为 `<install-dir>/connector.sh`（0755）；写 `INSTALL_KIND=container`、`GLOBAL_CLI_PATH` 与上述字段；重建镜像使 `/app/dist/instance.js` 存在；旧 `up/down` 命令面移除；`tests/deploy` 旧 `down --volumes` 清理需改 `uninstall --purge-data --yes`。`setup --help` 依赖镜像内 `dist/cli.js`（已有）。
- **T04 独立包安装器**：布局 `app/ data/ connector.sh install.env`；写 `INSTALL_KIND=standalone`、`DATA_DIR`/`CONNECTOR_DATA_DIR`、`CONNECTOR_PORT`、`SOURCE_VERSION`、`GLOBAL_CLI_PATH`；`app/` 含 `runtime/bin/node` 与完整 `dist/`（含 `instance.js`）；首次 setup 后启动后台服务；包内需带上 `scripts/connector-control.sh`（T04 负责 stage）。`logs/`、`.run/` 由入口创建。
- **T05 Windows**：安装 `connector.cmd`+`connector.ps1` 到 `<InstallDir>\` 并纳入打包；二者不要与包根 launcher `feedstock-connector.cmd` 混淆（名称不同，不冲突）。编码：`connector.cmd` 为 ASCII+CRLF；`connector.ps1` 含中文，为 UTF-8 BOM+CRLF（PowerShell 5.1 要求）。若把 `connector.ps1` 加入 `WINDOWS_EXTRA_ENTRIES`，`package-entries.test.ts` 的 ASCII-only 断言需按文件区分；`package.mjs` 现有读写会保留 BOM 字符与 CRLF，但建议 T05 显式断言。卸载脚本需新增 `[switch]$Yes`（`-Yes`）并实现交互/非交互/二次确认语义；`-InstallDir` 已有。`start/stop` 复用托盘（`feedstock-connector-tray.ps1 -InstallDir`）与 `logs\connector.pid`/`logs\tray.pid`/CIM 命令行匹配；不改托盘内部实现即可工作。
- **T08 测试与文档**：更新 `tests/deploy/run_offline_package_verification.py` 第 345 行 `connector.sh down --volumes`（合并 T02/T06/T07 后的行号；现为未知命令退出 2、容器不会移除）→ 改 `uninstall --purge-data --yes` 或 `stop` + 清理；第 260 行 `connector.sh status` 仍可用（新语义：容器未运行/online unknown 时也退出 0），第 288 行 `ingest` 兼容；`run_deploy_verification.py` 未直接调用 connector.sh。更新 `docs/connector*.md`、`docs/windows-connector-acceptance.md`、`docs/deployment.md`（旧 `up/down --volumes`、`status --json` 字段/退出码、online 三态、卸载参数、Windows connector 入口与人工验收项）。`tests/connector/README.md` 补充控制入口/instance helper 测试说明（本任务未编辑）。
- **旧 CLI 面未改**：`dist/cli.js` 仍只有 setup/ingest/help/version（无参数退出 2、英文帮助），`bin/feedstock-connector` 包 wrapper 与 `packageHelpText` 未改；`feedstock-connector status|info|start|...` 由 T02 全局 CLI + 本实例控制入口提供。若 T04/T08 希望包 wrapper 帮助体现新命令面，需自行更新 `package.mjs` 的 `packageHelpText`/`verify-package` 断言（未改以避免与 T04/T06 冲突）。`cli.test.ts` 保持不变且通过。
- **基线失败（合并前；已由 T06 修复）**：`src/connector/test/package-entries.test.ts` 的 “Windows tray and install/update entries are present and ASCII-safe” 在 T01 分支基线失败（`WINDOWS_EXTRA_ENTRIES` 已含 uninstall 两个文件，断言只期望 4 个）；按 lead 要求未编辑，合并 T06 后该断言已更新为 6 个条目，`npm test` 当前 192/192 通过。T05 若新增 `connector.ps1` 到 `WINDOWS_EXTRA_ENTRIES`，仍需处理 ASCII-only 断言。

#### 6. 验证命令与结果

- `bash -n scripts/connector-control.sh`：通过。
- `bash tests/connector/test-control-entry.sh`：`373 passed, 0 failed`（stub Docker/app/CLI；覆盖 help/退出码、standalone/container status/info JSON、无秘密、start/stop/restart 保留 data、logs、setup/ingest 参数与 TTY、卸载默认保留/`--purge-data`/交互默认否/非交互拒绝/指针指向其他/非 marker CLI/默认探测/外部 data 拒绝/符号链接 app/旧 skills、容器 Docker fallback 与 center_url 脱敏、Windows 静态 BOM/CRLF/命令映射/无 Service/无秘密）。
- `cd src/connector && npm run typecheck`：通过。
- `cd src/connector && npm test`：合并前为 `188 tests, 187 pass, 1 fail`（基线失败，未改）；合并 T02/T06/T07 后为 `192 tests, 192 pass, 0 fail`；新增 `instance-status.test.ts` 14/14 通过。
- 真实运行时冒烟（手工，未提交脚本）：临时 standalone 安装 + 真实 `dist/instance.js`/`dist/server.js`/`dist/cli.js`；`status --json`、`info --json`、`start`（真实 HTTPS 监听就绪）、running 状态、`logs`、`stop`（data 保留）、`uninstall --yes`（移除 app/入口/install.env/CLI/指针，保留 data）均符合预期。
- 未验证：Windows 原生执行（本环境无 PowerShell/Windows）；真实 Docker 容器 online 查询与 compose 启停（留给 T03/T08/e2e）；`npm run package`/verify-package（未改打包脚本，`dist/instance.js` 随 dist 入包，由 T04/T05 验证）。

#### 7. 遗留/风险

1. Windows 原生行为仅静态校验，需 T05 配套与人工验收（托盘启停、CIM 匹配、`-Yes` 卸载透传、BOM/CRLF 在打包与 PowerShell 5.1 下的解析）。
2. 容器 online 查询依赖重建镜像包含 `dist/instance.js`；旧镜像会走 fallback（online unknown）。
3. 容器 fallback 无法校验损坏的 `connector.json`；仅 Docker/镜像不可用时出现。
4. 卸载 `--purge-data` 拒绝安装目录外的 data/（安全优先），此类自定义数据目录需手动删除。
5. 指针状态 `invalid` 时保守保留 CLI 与指针；需用户修复/手动删除。
6. `instance.js` 的 `--data-dir`/`--display-data-dir`/`--install-kind`/`--control-entry`/`--process-state`/`--source-version` 为控制入口内部参数（帮助中标注），全局 CLI 不暴露。

#### 8. 合并集成分支后补充（T02/T06/T07 已合入）

- 合并 `integration/connector-global-cli`（含 T02 全局 CLI、T06 移除 SKILL、T07 SKILL 包）无冲突；`bash tests/connector/test-control-entry.sh` 388 条断言全过（新增 T02 全局 CLI + 本控制入口的集成冒烟）；`bash tests/connector/test-global-cli.sh` 649 条全过；`cd src/connector && npm test` 192/192 通过；`npm run typecheck` 通过。
- 与 T02 的接口对接：`scripts/connector-cli.sh` 对 `status`/`info` 追加 `--json` 后调用 `connector.sh status --json`；对其他命令原样转发；`setup`/`ingest` 的 `--` 之后参数按字面转发。本入口已在 `setup`/`ingest` 中消费首个 `--` 分隔符（不传给 `dist/cli.js`），并已用全局 CLI 实测 `feedstock-connector --home <dir> status --json`、`... setup -- --non-interactive ...`、`... ingest -- --request ...`。
- T02 全局 CLI 对 `start`/`stop`/`restart` 做“无参数”校验，因此实例入口支持的 `start --timeout <秒>` / `restart --timeout <秒>` 是**直接调用 `<install-dir>/connector.sh` 时的可选扩展**，不经全局 CLI 转发；全局命令面与 spec 3.1 一致（`start`/`stop`/`restart` 无参数）。若 T08 认为需要全局暴露 `--timeout`，由 T02/T08 决定是否放宽校验并同步帮助/测试。
- T02 的 `logs`/`uninstall` 参数校验与实例入口一致（`--lines`/`-f`、`--purge-data`/`--yes`）；`--json` 仅 `status`/`info`，两侧一致。
- T06 合并后 `src/connector/src/setup.ts` 不再安装 SKILL；`package-entries.test.ts` 已包含 uninstall 两个 Windows 条目；`tests/connector/README.md` 已补充全局 CLI 测试说明（T08 可再补本任务新增的 `instance-status.test.ts` 与 `test-control-entry.sh`）。
- T03/T04/T05 仍未合入：`scripts/install-connector.sh` 目前仍是旧内嵌 `connector.sh`（`up`/`down`）；`uninstall-connector-windows.ps1` 目前仍只有 `-PurgeData`（无 `-Yes`）；`tests/deploy/run_offline_package_verification.py` 仍使用 `connector.sh down --volumes`。以上均按上文接入要点由对应 ticket 处理。

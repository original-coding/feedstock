Status: ready-for-agent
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

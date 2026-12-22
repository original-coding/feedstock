# 实施规划：SKILL 独立交付 + 连接器全局 CLI

> 本文为 `.scratch/connector-global-cli` 的实施规划。目标读者是实现该功能的 coding agent；本文自包含设计约束、接口、任务拆分和验收标准。
>
> 当前状态：已实施于集成分支 `integration/connector-global-cli`。任务 01–08 按第 6 节完成；文档收口与代码评审修复另拆为 09、10（见 `issues/`）。自动化验收结果、门禁与未完成项见 [docs/acceptance-record.md](../../docs/acceptance-record.md)。

## 1. 目标

把连接器安装与 Agent SKILL 交付拆成两个独立资源：

1. **连接器安装包**负责安装连接器运行时、实例控制入口，以及系统 PATH 中的全局 CLI `feedstock-connector`。
2. **SKILL 包**独立发布，只提供数据治理规范与接入流程，不包含连接器程序、配置或凭据。
3. SKILL 只调用 PATH 中的 `feedstock-connector`。连接器配置、PAT、CA、实例目录由 CLI 从安装目录内部读取，SKILL 不接触这些路径或秘密。
4. 支持 Linux 容器包、Linux 独立包、Windows 独立包；三种方式统一命令面、实例选择和卸载体验。
5. 面向无经验用户：默认输出中文，错误必须给出下一步可复制命令；默认实例自动工作，不要求用户记住安装路径。

## 2. 非目标

- 不再提供 `feedstock-retrieval` SKILL；检索上下文由 MCP 提供。
- 不实现多用户共享同一连接器实例；root 安装按 root 自己的实例处理。
- 不引入 systemd、Windows Service、守护进程管理器。
- 不自动修改具体 Agent 客户端的技能目录；SKILL 包提供安装说明和检查命令。
- 不为旧的内嵌 `skills/` 安装布局保留兼容；升级时不再创建 `<install-dir>/skills`，应移除旧的该目录。

## 3. 已确认的接口与行为

### 3.1 全局 CLI

命令名：

```text
feedstock-connector
```

帮助与版本：

```text
feedstock-connector
feedstock-connector --help
feedstock-connector -h
feedstock-connector help
feedstock-connector help <command>
feedstock-connector <command> --help
feedstock-connector <command> -h
feedstock-connector --version
```

要求：

- 无参数显示总帮助。
- 每个子命令都有独立 `--help`。
- 帮助文本中文，包含常用示例和全局参数 `--home`、`--json` 说明。
- 帮助退出码 `0`；未知命令/参数退出码 `2`。

公共命令：

```text
status [--json]
info [--json]
setup [setup 参数...]
start
stop
restart
ingest --request <file> [其他 ingest 参数...]
logs [--lines N] [-f]
use <安装目录>
uninstall [--purge-data] [--yes]
help [command]
--version
```

全局参数：

```text
--home <安装目录>
--json
--help / -h
--version
```

`--home` 与 `FEEDSTOCK_CONNECTOR_HOME` 只临时选择实例，不修改当前实例指针。

### 3.2 实例选择

解析顺序：

```text
--home
  > FEEDSTOCK_CONNECTOR_HOME
  > 当前实例指针文件
  > 默认安装目录
```

默认安装目录：

- Linux：`$HOME/.local/share/feedstock-connector`
- Windows：`%LOCALAPPDATA%\feedstock-connector`

指针文件：

- Linux：`$XDG_CONFIG_HOME/feedstock-connector/current`，默认 `~/.config/feedstock-connector/current`
- Windows：`%LOCALAPPDATA%\feedstock-connector\current`

指针内容：单行绝对安装目录路径。

指针权限：

- Linux：文件 `0600`，目录 `0700`，拒绝符号链接和相对路径。
- Windows：当前用户 ACL 保护。

`feedstock-connector use <目录>` 校验目标为合法安装后更新当前指针。安装/升级也自动更新当前指针；仅当指针指向被卸载实例时卸载才清除指针。

### 3.3 实例控制入口

所有安装形态都必须提供一个实例控制入口，供全局 dispatcher 调用：

- Linux：`<install-dir>/connector.sh`
- Windows：`<InstallDir>\connector.cmd`

实例控制入口必须支持：

```text
status [--json]
info [--json]
start
stop
restart
setup ...
ingest ...
logs ...
uninstall [--purge-data] [--yes]
help
```

容器版 `start/stop/restart` 使用 Docker Compose；Linux 独立包使用后台 `serve` + pid 文件 + 日志；Windows 复用现有托盘进程管理。所有形态的 `stop`/`restart` 都不得删除 `data/`。

### 3.4 `status --json`

返回固定、无秘密字段：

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

- `process_state`：本机进程/容器状态。
- `online`：使用安装目录中的连接器信息和 PAT 向中心查询确认；无法查询时为 `unknown`。
- 不含 PAT、连接器凭据、私钥、证书内容或原文。
- 面向人的输出使用中文，并在失败时给出下一步命令。

### 3.5 安装目录布局

Linux：

```text
<install-dir>/
  app/
  data/
  connector.sh
  install.env
```

Windows：

```text
<InstallDir>/
  app/
  data/
  connector.cmd
  install.env
  install-info.txt
  logs/
```

`install.env` 增加：

```text
INSTALL_KIND=container|standalone|windows
```

保留 `INSTALL_FORMAT=1`、`INSTALL_DIR` 等现有字段。全局 CLI 解析目标目录后必须校验：
- `install.env` 存在
- `INSTALL_FORMAT=1`
- `INSTALL_KIND` 合法
- 对应平台实例控制入口存在

### 3.6 Linux CLI 安装位置

- root：`/usr/local/bin/feedstock-connector`
- 普通用户：`$HOME/.local/bin/feedstock-connector`
- `--cli-dir <目录>` 覆盖
- 安装后检测 PATH；不在 PATH 时打印需要执行的 shell 配置命令，不自动修改 profile。

冲突处理：

- 目标文件不存在：安装。
- 目标文件是之前由本项目生成的：自动更新。
- 目标文件是其他程序：交互询问“清空并替换”或“取消并改用 `--cli-dir`”；非交互失败并提示 `--cli-dir` 或 `--force-cli`。
- 不静默覆盖未知文件。
- 全局 CLI 文件带本项目标记，用于判断所有权。

### 3.7 Windows CLI 安装位置

- 优先寻找已存在、可写且位于当前用户 PATH 的目录，优先 `%LOCALAPPDATA%\Microsoft\WindowsApps`。
- 找不到时创建 `<InstallDir>\bin`，写入当前用户 HKCU PATH，并提示用户重新打开终端。
- `-CliDir <目录>` 覆盖。
- 同名非本项目 CLI 的冲突处理与 Linux 一致；非交互使用 `-ForceCli` 或 `-CliDir`。
- 全局 CLI 为 `feedstock-connector.cmd`，内部参数转发到实例控制入口。

### 3.8 卸载

- 默认保留 `data/`。
- `--purge-data` 才删除数据；交互模式再次确认。
- `uninstall` 默认交互确认（默认否）；自动化必须显式 `--yes`。
- 移除：实例控制入口、`app/`、运行时、日志、全局 CLI（仅本项目文件）、当前指针（仅指向自身时）、Windows 快捷方式和卸载注册项。
- 卸载不能误删其他实例的 CLI 或指针。

## 4. 平台实现要求

### 4.1 Linux 容器包

- 包内顶层 `install-connector.sh` 保持一级目录。
- 安装器不再包含、校验、复制、更新技能目录。
- 生成/更新 `<install-dir>/connector.sh`，支持公共命令。
- 生成/更新全局 CLI 和当前指针。
- 写入 `INSTALL_KIND=container`。
- `start`/`stop`/`restart` 映射 Docker Compose，`logs` 读取 Compose 日志。
- 提供卸载入口，可由全局 CLI `uninstall` 调用。

### 4.2 Linux 独立包

- 包内顶层新增 `install-connector.sh`。
- 安装布局统一为 `app/`、`data/`、`connector.sh`、`install.env`。
- 首次安装流程与 Windows/容器安装器一致，执行 `setup`；升级保留 `data/`。
- 写入 `INSTALL_KIND=standalone`。
- 后台 `serve` 使用 `<install-dir>/.run/connector.pid` 与 `<install-dir>/logs/`；不注册 systemd。
- 提供卸载入口。

### 4.3 Windows 独立包

- 安装器不包含 `skills/`，不安装或更新技能。
- 写入 `INSTALL_KIND=windows`。
- 生成 `<InstallDir>\connector.cmd` 实例控制入口。
- 安装/更新 `feedstock-connector.cmd` 到用户 PATH 目录。
- 支持 `-CliDir`、`-ForceCli`。
- 复用托盘应用启停；不新增 Windows Service。
- 卸载器移除全局 CLI、指针、PATH 项（仅本项目添加的部分）和安装文件；默认保留数据。

## 5. SKILL 包改造

### 5.1 删除检索 SKILL

- 删除 `.agents/skills/feedstock-retrieval/`。
- 从 `scripts/package-skills.sh` 移除检索 skill 的配置、校验和产物。
- 从 README、docs、验收记录和测试中移除检索 SKILL 的交付描述；MCP 相关文档保留。

### 5.2 数据治理 SKILL

- 删除“技能真实路径定位安装目录”的全部说明。
- 技能文档不出现安装目录、`connector.sh`、`connector.json`、PAT 路径。
- 技能使用：

```bash
feedstock-connector status --json
feedstock-connector start
feedstock-connector ingest --request <ingest-request.json>
```

- 流程：
  1. 先确认 `feedstock-connector` 存在于 PATH。
  2. `status` 判断实例状态。
  3. 未运行则 `start`，然后等待 `status` 可用。
  4. 执行 `ingest`。
  5. 失败时按 CLI 给出的错误和下一步命令处理。
- CLI 不存在或实例未完成 setup 时停止并要求用户先安装连接器、完成 setup；不自行安装连接器或生成配置。
- 保留 `scripts/check_ingest_request.py` 和现有数据治理 references/assets。

### 5.3 独立打包

- 只生成 `tmp/skill-packages/feedstock-data-governance.zip`。
- 不随连接器包、中心包发布。
- 包内不包含凭据、PAT 或安装路径。

## 6. 任务拆分

### T01 实例状态与实例控制协议

交付：

- 定义并实现 `status` / `info` / `start` / `stop` / `restart` / `logs` / `uninstall` 的公共行为。
- Linux 实例控制入口统一为 `<install-dir>/connector.sh`。
- Windows 实例控制入口统一为 `<InstallDir>\connector.cmd`。
- `status --json` 增加 `online` 中心查询与 `process_state` 本地状态合并。
- 中文帮助和下一步提示。

验收：

- 各平台实例控制入口均可执行公共命令。
- `status --json` 字段稳定且不泄露秘密。
- `start/stop/restart` 不删除数据。

### T02 全局 CLI dispatcher

交付：

- Linux shell dispatcher：`--home`、环境变量、当前指针、默认目录、`use`。
- Windows `.cmd`/PowerShell dispatcher：同等实例选择。
- 实例标记校验和指针权限校验。
- 全局帮助/版本/各子命令帮助。
- 已存在非本项目 CLI 的冲突检测与交互/非交互行为。

验收：

- 在任意目录可通过 PATH 调用。
- 非法指针、非法 `--home`、缺失 marker 被拒绝。
- 帮助输出中文且包含示例。

### T03 Linux 容器安装器

交付：

- 移除 SKILL 的打包、安装、信息输出和卸载逻辑。
- 写入 `INSTALL_KIND=container`。
- 安装/更新全局 CLI 和当前指针。
- `--cli-dir`、`--force-cli` 和冲突提示。
- 新增/更新卸载入口和 `uninstall` 分发。

### T04 Linux 独立包安装器

交付：

- 顶层 `install-connector.sh`。
- `app/data/connector.sh/install.env` 布局。
- 后台 pid/log 启停。
- 全局 CLI 与卸载入口。
- 首次 setup、升级保留 `data/`。

### T05 Windows 安装器与卸载器

交付：

- 移除 SKILL 逻辑。
- 全局 CLI 安装/路径选择/冲突处理。
- 当前实例指针。
- 实例控制入口 `connector.cmd`。
- 卸载时清理全局 CLI、指针和 PATH 项。

### T06 清理连接器包中的 SKILL

交付：

- `scripts/package-connector-container.sh` 不再运行/打包 SKILL。
- `src/connector/scripts/package.mjs` 不再 stage skills。
- `src/connector/scripts/verify-package.ts` 不再要求 skills。
- `scripts/install-connector.sh`、Windows 安装/卸载器、`src/connector/src/setup.ts` 不再处理绑定技能。
- 升级时如有旧 `<install-dir>/skills` 目录，不保留。
- 包内容检查新增：连接器包不得包含 `skills/`。
- 更新相关文档与测试断言。

### T07 SKILL 包独立改造

交付：

- 删除检索 skill。
- 更新数据治理 SKILL 文档为 CLI-only。
- `scripts/package-skills.sh` 只打一个数据治理包。
- 校验包内无路径/凭据/连接器内容。

### T08 测试与文档

交付：

- 更新 `tests/deploy/run_offline_package_verification.py`、`tests/deploy/run_deploy_verification.py`。
- 新增 CLI 命令、实例选择、冲突、卸载、SKILL 包内容测试。
- 更新 `docs/connector.md`、`docs/connector-container.md`、`docs/connector-setup.md`、`docs/deployment.md`、`docs/windows-connector-acceptance.md`、README/AGENTS 相关入口。
- Windows 原生行为保留人工验收项。

## 7. 建议实施顺序

1. T01 + T02：先定公共 CLI/状态/实例选择/安全校验。
2. T03、T04、T05：三种安装形态接入全局 CLI 和卸载。
3. T06：从所有连接器包和安装流程中移除 SKILL。
4. T07：独立 SKILL 包改造。
5. T08：测试、文档、全量验收。

## 8. 验收清单

- [ ] `feedstock-connector --help` / `-h` / `help` / `help <command>` / `<command> --help` 全部可用，帮助退出码为 0。
- [ ] 无参数显示总帮助；未知命令/参数退出码为 2。
- [ ] Linux 容器安装后新终端可在任意目录执行 `feedstock-connector status`、`ingest`。
- [ ] Linux 独立包安装器生成的实例可后台 `start/stop/restart`，无 systemd。
- [ ] Windows 安装后全局 `feedstock-connector.cmd` 可由 PATH 找到。
- [ ] `--home`、环境变量、当前指针、默认目录的选择顺序正确。
- [ ] 当前指针权限、符号链接、非法 marker 校验通过。
- [ ] 非本项目 CLI 冲突：交互询问、非交互拒绝并给出 `--cli-dir`/`--force-cli` 指引。
- [ ] `uninstall` 默认保留 `data/`；`--purge-data` 显式删除；默认交互确认。
- [ ] 连接器 Linux/Windows 包不包含 `skills/`。
- [ ] SKILL 只生成 `feedstock-data-governance.zip`，包内无检索技能、无安装路径、无凭据。
- [ ] SKILL 可通过 `feedstock-connector status/start/ingest` 完成接入。
- [ ] CLI 缺失或实例未 setup 时 SKILL 明确停止并提示安装/配置。
- [ ] `status --json` 无秘密字段，`online` 为中心确认或 `unknown`。
- [ ] 文档检查、连接器测试、打包验证和 Linux/Windows 安装器分项门禁通过。

## 9. 实施补充（最终实现与评审修正）

- **容器 `ingest` 宿主路径只读挂载**：请求引用的 `local_disk_path` 为连接器主机绝对路径时，只把已通过校验的宿主普通文件逐个以 `-v "<宿主路径>:<同路径>:ro"` 只读挂载到一次性 ingest 容器；不挂载父目录/整个宿主、不修改请求。`local_disk_path` 必须为规范真实路径并拒绝符号链接（含路径中任一符号链接分量）、尾随 `/`、`.`/`..`/`//`、控制字符、冒号、目录/非普通文件及容器系统路径；`/data` 与 `/data/...` 在规范化检查后按已挂载数据目录直接使用。
- **仅新增宿主挂载时 `--direct`**：确实新增了宿主文件只读挂载时，一次性 ingest 容器以内部 `--direct` 直接在进程内执行接入管道（共享 `data/` 存储与中心客户端），因为常驻 `serve` 容器只挂载 `/data`、看不到这批宿主文件；无 `local_disk_path` 或全部位于 `/data/...` 时仍走“一次性容器 → 常驻连接器本地 API”，保持原行为。
- **跨进程项目锁**：项目接入锁从进程内集合改为存储级跨进程锁 `<storage>/locks/<projectKey>/`：原子 `mkdir` + 持有者 `owner` token + 目录 mtime 租约（默认 30s，持有期间约每 10s 刷新）；过期后通过原子 rename 回收，仅 token 匹配时释放。常驻 `serve` 本地 API 与 `--direct` 一次性进程共用同一锁；占用时仍返回 `409 connector.conflict`（`serve` HTTP 响应带 `Retry-After: 1`，`--direct` 以 problem JSON 输出并退出 1）。
- **卸载保守策略**：仅当前实例指针状态为 `self`（指向被卸载实例）时才删除本项目全局 CLI（Windows 含配套 `feedstock-connector-cli.ps1`）、本实例 PATH 项与当前指针；指针为 `missing`/`invalid`/`other` 时保守保留全局 CLI、配套文件与指针，并输出原因与“确认无其他实例后手动清理”的下一步。
- **评审修正补充**：Windows 三个脚本在按 pid 文件杀进程前核对 CIM 命令行归属（connector：`node.exe` + `server.js` + 本安装 `data\connector.json`；tray：`powershell.exe` + 本安装 tray 脚本/`InstallDir`），不匹配只清理 pid 文件、CIM 不可用保守不杀；全局 CLI 与实例控制入口在遇到字面 `--` 时停止全局参数扫描并由 `setup`/`ingest` 消费首个 `--`；Windows 升级未显式传 `-CliDir` 时沿用旧 `install.env` 记录的 marker CLI 位置；全局 `--version` 尊重 `--home` 并拒绝未知/多余参数。

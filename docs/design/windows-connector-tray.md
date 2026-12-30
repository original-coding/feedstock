# Windows 连接器托盘后台应用设计

> 状态：已确认方向并实现；2026-12-30 三设备验收已覆盖 Windows 实机安装、CA 信任、接入与跨节点取数主链路，其余 Windows 人工清单项待逐项确认 · 2026-12-22
> 相关文档：[连接器实现说明](../connector.md) · [连接器终端配置](../connector-setup.md) · [Windows 连接器人工验收](../windows-connector-acceptance.md) · [连接器 Linux 容器化安装](../connector-container.md)
> 范围：Windows x64 连接器的交付形态、安装/更新/卸载、托盘后台运行、实例控制入口与全局 CLI；不改变连接器协议、权限、取数或审计规则。

## 1. 目标

Windows 连接器以普通用户桌面上的后台应用交付，并与其他安装形态统一命令面：

- 用户解压交付包后执行安装脚本，完成安装或同目录更新；
- 安装后以托盘应用后台运行，不需要保留终端窗口，也不需要管理员权限；
- 安装器生成实例控制入口 `<InstallDir>\connector.cmd`/`connector.ps1`，并把全局 CLI `feedstock-connector` 安装到用户 PATH 目录；全局 CLI 与容器/独立包共用命令面（`status`/`info`/`start`/`stop`/`restart`/`logs`/`setup`/`ingest`/`download`/`mcp config`/`use`/`uninstall`）；
- 配置、PAT、TLS 证书、CA 与原文存储在安装目录的 `data\` 下，升级时保留；
- `setup`、`ingest`、`serve`、`download` 与 `mcp config` 仍复用现有 CLI 与配置格式；连接器同进程提供独立本地 MCP（HTTP 回环端口 `127.0.0.1:<mcp_listen_port>`，默认 `9046`，仅 loopback、Host 白名单、连接器 PAT、三工具、无需 CA），中心、连接器协议和业务规则不变；
- 不要求安装 Node/npm，包内自带官方 Node 运行时；不注册 Windows Service，开机自启动为可选项；
- 连接器包不含 `skills\`；Agent 数据治理 SKILL 独立打包交付，连接器操作只通过 agent 接入/下载工具进行。下载由 `feedstock-connector-download` 完成（统一入口 `feedstock-connector download` 委托），本地 MCP 配置由 `feedstock-connector mcp config` 离线输出。

## 2. 目录与文件布局

```text
<InstallDir>/                         # 默认 %LOCALAPPDATA%\feedstock-connector
  app\                                # 当前版本程序，升级时整体替换
    runtime\node.exe                  # 官方 Node 运行时
    dist\                             # 连接器编译产物（server.js / cli.js / instance.js 等）
    bin\feedstock-connector.cjs
    feedstock-connector.cmd / .ps1    # 包内应用入口（setup / serve / ingest）
    feedstock-connector-tray.ps1      # 托盘应用
    feedstock-connector-tray.cmd      # 启动托盘的便捷入口
    feedstock-connector.ico           # 托盘与快捷方式图标（与 Web 品牌标记同源）
  data\                               # 持久化数据（不随 app 替换）；升级保留
    connector.json
    secrets\pat.txt
    secrets\ca.crt
    secrets\tls.crt
    secrets\tls.key
    storage\
  logs\
    connector.out.log
    connector.err.log
    connector.pid
    tray.pid
  connector.cmd / connector.ps1       # 实例控制入口（0755 等价；.cmd 为 ASCII+CRLF，.ps1 为 UTF-8 BOM+CRLF）
  uninstall-connector-windows.cmd / .ps1   # 卸载脚本
  install.env                         # 安装状态（非秘密；UTF-8 BOM+CRLF）
  install-info.txt                    # 中文安装摘要（非秘密）
  bin\                                # 仅在回退 CLI 目录时由安装器创建（追加到 HKCU Path）
```

- `data\` 与 Linux 容器/独立包的 `data/` 布局一致，区别仅是 Windows 路径分隔符；`setup --install-dir <InstallDir>\data` 写入配置和秘密。
- 默认安装目录与当前实例指针目录同为 `%LOCALAPPDATA%\feedstock-connector`（指针文件为同目录的 `current`）；自定义 `-InstallDir` 时指针仍在 `%LOCALAPPDATA%\feedstock-connector\current`。
- 安装脚本从解压后的包根目录运行；`app\` 只复制运行时所需文件（`runtime\`、`dist\`、`bin\`、包内 `feedstock-connector.cmd/.ps1` 与托盘入口），不复制 `skills\`、`docs\`、`README.md`、`config.example.json` 或安装脚本。连接器包不含 `skills\`，安装器不创建或不更新技能目录；升级时清理曾随包安装的 `<InstallDir>\skills`、`<InstallDir>\data\skills` 及临时残留。
- 安装/更新脚本自身不写入秘密；PAT、连接器凭据、TLS 私钥只存在于 `data\` 或 `connector.json`。
- 全局 CLI 安装为 `<cli-dir>\feedstock-connector.cmd` 与配套 `<cli-dir>\feedstock-connector-cli.ps1`；与包根/`app\` 中的 `feedstock-connector.cmd` 应用入口同名但职责不同（全局 CLI 转发到实例控制入口，应用入口支持 `setup`/`serve`/`ingest`）。

## 3. 安装与更新

入口：

```powershell
.\install-connector-windows.cmd
# 或
powershell -NoProfile -ExecutionPolicy Bypass -File .\install-connector-windows.ps1
```

参数：

| 参数 | 作用 |
| --- | --- |
| `-InstallDir <目录>` | 安装目录，默认 `%LOCALAPPDATA%\feedstock-connector` |
| `-CliDir <目录>` | 指定全局 CLI 安装目录（不存在则创建；拒绝文件、重解析点、不可写目录） |
| `-ForceCli` | 全局 CLI 目标为未知同名文件时显式覆盖（目录与重解析点仍按冲突规则处理） |
| `-AutoStart` | 创建当前用户启动文件夹快捷方式，登录后自动启动托盘 |
| `-NoAutoStart` | 移除属于本安装的启动项（不匹配则保留并提示） |
| `-Start` | 安装后立即启动托盘（默认不启动；升级时若托盘原在运行则恢复运行） |
| `-NoPrompt` | 交互模式下不显示安装/更新完成或失败的消息框（供自动化使用） |
| `-Status` | 只显示当前安装/配置状态并退出，不修改任何文件 |
| `-Reconfigure` | 停服后重新运行 `setup` |
| `-SetupArgs <字符串数组>` | 透传给 `setup` 的非交互参数，如 `--non-interactive`、`--center-url` 等 |

全局 CLI 位置与 PATH：

- 优先选择已存在、可写且位于当前用户 HKCU `Path` 的目录，首选 `%LOCALAPPDATA%\Microsoft\WindowsApps`；随后按 HKCU `Path` 顺序选择存在、非重解析点且可写（写探针验证）的目录。
- 找不到时创建 `<InstallDir>\bin`，把该目录追加到 HKCU `Path`（直接读写注册表，保留 `REG_EXPAND_SZ`/`REG_SZ` 类型、原值、顺序与尾部空项，不使用 `setx`，不重复追加），并提示重新打开终端。HKCU `Path` 写入失败时仅警告并提示手动添加。
- 冲突：`missing`/本项目 marker（含 `rem feedstock-connector-managed: v1`）直接安装/更新；目录一律拒绝（即使 `-ForceCli`）；未知同名文件、重解析点或不可读文件在交互模式询问“清空并替换？”（默认否/取消并终止安装，提示 `-CliDir`/`-ForceCli`），非交互拒绝并提示 `-CliDir`/`-ForceCli`；`-ForceCli` 仅显式覆盖，重解析点先删链接、不写穿。
- 版本占位符在 `.ps1` 中替换为 `SOURCE_VERSION`；`.cmd` 无占位符。写入先落同目录临时文件再原子替换；写后复核 marker。
- `install.env` 记录 `GLOBAL_CLI_PATH`、`GLOBAL_CLI_HELPER`、`CLI_DIR` 与 `PATH_ENTRY_ADDED`（`1|0`）；升级同一 CLI 目录时保留 `PATH_ENTRY_ADDED=1`。

当前实例指针：

- `%LOCALAPPDATA%\feedstock-connector\current`，UTF-8 无 BOM、单行 `<规范绝对安装目录>` + LF；临时文件 + 原子替换。
- 写前校验 `install.env` 与 `connector.cmd` 存在；拒绝指针目录/文件重解析点、目录/非普通文件、NUL/CR/LF、多行、相对路径与非规范路径；写后 best-effort 用 `icacls` 收紧当前用户 ACL（目录 `(OI)(CI)F`、文件 `F`）。安装/升级自动更新指针；`use` 在全局 CLI 中校验后更新。

行为：

1. 检查包根 `BUILD-INFO.json` 与所需模板（含全局 CLI 模板 marker/占位符校验），解析安装目录；校验安装目录/`install.env`/指针不是重解析点，已有安装须 `INSTALL_FORMAT=1` 且 `INSTALL_KIND` 为空或 `windows`，非空且非已有安装时仅允许 `current`、卸载后保留的 `data` 与临时残留。交互式重装/更新会在端口与冲突提示前显示当前安装/配置摘要（已安装版本、中心地址、端口、托盘、全局 CLI、系统信任记录、保留或重新 `setup` 策略）；`-Status` 可单独查看后退出。
2. 先完成全局 CLI 目标目录与冲突判定（含交互确认），避免装到一半才发现冲突；此时尚未改动安装目录。
3. 从 `logs\tray.pid`、`logs\connector.pid` 与进程命令行停止已有托盘/连接器；只将运行时所需文件复制到临时 `app` 目录并原子替换 `<InstallDir>\app`；清理 `<InstallDir>\skills`、`data\skills` 与 `.skills.*` 残留，**不触碰 `data\`**。复制失败时恢复原 `app`。
4. 复制 `connector.cmd`/`connector.ps1` 到 `<InstallDir>\` 与卸载脚本；若 `data\connector.json` 不存在或指定 `-Reconfigure`，调用 `app\runtime\node.exe app\dist\cli.js setup --install-dir <InstallDir>\data`（支持 `-SetupArgs` 透传）；否则保留已有配置与连接器身份。HTTPS 端口默认 `9045`、MCP 回环端口默认 `9046`；升级沿用旧 `CONNECTOR_PORT`/已有 `connector.json` 的 `listen_port` 与 `MCP_PORT`/`mcp_listen_port`，也可用 `-McpPort` 指定 MCP 端口。
5. 创建当前用户开始菜单快捷方式（托盘与卸载入口，托盘快捷方式使用自定义图标；参数带 `-InstallDir "<InstallDir>"`）；按 `-AutoStart`/`-NoAutoStart` 管理启动文件夹快捷方式；写入 `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\feedstock-connector`（`DisplayName`、`DisplayVersion`、`Publisher`、`InstallLocation`、`UninstallString`、`QuietUninstallString` 追加 `-Yes`、`NoModify`、`NoRepair`）。
6. 安装全局 CLI、按需追加 HKCU `Path`、写入当前实例指针；写 `install.env`（UTF-8 BOM + CRLF）与 `install-info.txt`。
7. 首次安装默认不启动托盘；升级前若当前实例托盘在运行，更新后恢复运行；`-Start` 安装后立即启动。交互模式安装/更新完成后显示中文完成消息框，未启动托盘时提供“立即启动”按钮；失败时显示错误消息框；`-NoPrompt` 抑制消息框。
8. 更新保留 `data\` 中的连接器身份、PAT、证书、CA、项目快照与原文，不需要重新 `setup`；证书续期/重新配置通过 `-Reconfigure` 或 `connector.cmd setup` 完成。

## 4. 托盘应用

实现：PowerShell + WinForms `NotifyIcon`（Windows 10/11 自带 PowerShell 5.1），无额外原生依赖。

- 单实例：按安装目录哈希创建本地互斥量；同一用户同一安装目录只运行一个托盘。
- 后台进程：托盘以隐藏窗口启动包内 `runtime\node.exe app\dist\server.js --config data\connector.json`，不打开终端窗口；子进程 stdout/stderr 写入 `logs\connector.out.log`/`connector.err.log`。
- 托盘图标：使用 `app\feedstock-connector.ico`（与 Web 品牌标记同源的绿色圆角方块、白色条形与黄色圆点），缺失时回退系统图标；开始菜单快捷方式使用同一图标。
- 托盘菜单：`Status`/`Open log`/`Open data directory`/`Restart connector`/`Start with Windows`/`Copy MCP server info`/`Exit`；菜单操作项按 Windows 显示语言（`zh-*` 中文，其他英文）切换；其他状态/错误提示消息保持英文。`Status` 使用可见消息框显示进程状态与配置路径；`Copy MCP server info` 通过实例控制入口 `mcp config --client` 生成 MCP JSON 并写入剪贴板（剪贴板繁忙时重试；含 PAT，不写日志），双击托盘图标同样显示状态。
- 启动提示：通过安装器 `-Start`、开始菜单快捷方式或 `feedstock-connector-tray.cmd` 启动时显示一次启动消息（含可读取到的 MCP 地址）；开机自启不弹窗；同一安装目录已有托盘时提示已运行。
- 生命周期：托盘启动连接器；退出菜单时停止连接器；定时检查子进程是否退出，退出时提示查看日志（不自动无限重启，避免配置错误导致重启风暴）。
- PID 文件：`logs\tray.pid`、`logs\connector.pid` 供实例控制入口/安装/卸载脚本核对归属并清理旧进程：kill 前按 CIM 命令行核对（connector：`node.exe` + `server.js` + 本安装 `data\connector.json`；tray：`powershell.exe` + 本安装 tray 脚本/`InstallDir`），不匹配只清理陈旧 pid 文件、不杀进程，CIM 不可用时保守不杀；托盘正常退出时删除自己的 PID 文件。
- 运行用户：当前 Windows 用户；不需要管理员。`data\` 的访问控制依赖用户目录 ACL，不依赖 POSIX 权限位。
- 日志：连接器日志仍为 JSON lines；托盘不写秘密。日志轮转不在本版本范围，容量由部署方处理。

## 5. 实例控制入口与全局 CLI 的关系

- `<InstallDir>\connector.cmd`（转发到 `connector.ps1`）是实例控制入口：`status [--json]`、`info [--json]`、`start [--timeout <秒>]`、`stop`、`restart [--timeout <秒>]`、`logs [--lines N] [-f]`、`setup`、`ingest --request`、`download`、`mcp config`、`uninstall [--purge-data] [--yes]`、`help`。`start` 复用托盘应用与 pid/CIM 进程归属管理；`stop` 同时停止托盘与连接器；`setup`/`ingest`/`download` 委托 `app\dist\cli.js` 或 `app\feedstock-connector.cmd`；`mcp config` 离线读取安装目录；`uninstall` 委托 `uninstall-connector-windows.ps1`。
- 全局 CLI `<cli-dir>\feedstock-connector.cmd` 负责实例选择（`--home` > `FEEDSTOCK_CONNECTOR_HOME` > 当前指针 > 默认目录）与公共命令分发，最终调用所选实例的 `connector.cmd`；`--home` 不修改指针，`--json` 仅用于 `status`/`info`/`download`/`mcp config`。
- 托盘只负责启动、停止、重启与状态/日志展示，不实现协议、权限、证书校验或取数逻辑；`setup`/`ingest`/`serve`/`download` 与本地 MCP 继续使用同一 `connector.json`、`dist/cli.js` 与连接器 HTTPS 服务。
- 配置、证书申请、CA 信任、所有权约束、CLI 退出码和日志脱敏规则不变，见 [connector-setup.md](../connector-setup.md) 与 [connector.md](../connector.md)。
- Linux 运维场景使用 [连接器 Linux 容器化安装](../connector-container.md) 或独立包；Windows 使用本文的托盘安装形态；三者共用连接器实现、实例控制命令面、全局 CLI 与数据布局。

## 6. 卸载

- 入口：`feedstock-connector uninstall [--purge-data] [--yes]`、`<InstallDir>\connector.cmd uninstall ...`、开始菜单卸载快捷方式、Windows“应用和功能”，或 `uninstall-connector-windows.cmd [-PurgeData] [-Yes]`。`uninstall-connector-windows.cmd` 透传 `%*`。
- 确认：交互模式先确认卸载（默认否），答否输出“已取消，未做任何更改”退出 0；确认后询问是否同时清除数据目录（默认否；空回车或答否保留数据继续卸载；答是才删除 `data\`）；`-PurgeData` 在交互模式下仍会询问（默认否）；非交互未 `-Yes` 退出 2 并提示追加 `-Yes`；`-Yes` 跳过全部确认；非交互仅 `-PurgeData -Yes` 删除数据。数据目录不在安装目录内且要求删除时在确认前或删除前退出 2。
- 清理顺序：先停托盘/连接器（pid + CIM 命令行匹配）→ 按归属删除快捷方式（读取 `.lnk` 目标/参数，匹配本安装 tray/卸载脚本或 `-"<InstallDir>"`，不匹配则保留并提示）→ 按归属卸载注册项（`InstallLocation` 等于本安装，或缺失时 `UninstallString` 含本安装卸载脚本才删，否则保留并提示）→ 曾随包安装的 `skills\`、`data\skills\` 与 `.skills.*`/`.app.*` 残留 → `app\`、`logs\`、`connector.cmd`/`.ps1`、`install.env`、`install-info.txt`、卸载脚本自身（重解析点只删链接；被占用时提示关闭终端后手动删除）→ 全局 CLI/PATH/指针 → 数据目录 → 空安装目录/空 `<InstallDir>\bin`/空指针目录。
- 指针状态（`self`/`missing`/`other`/`invalid`，校验规则同全局 CLI）：`other`、`invalid` 或 `missing` 时保守保留全局 CLI、配套 ps1、PATH 与指针并输出原因与下一步（缺失指针无法证明共享 CLI 的归属）；仅 `self` 时删除记录的 `GLOBAL_CLI_PATH`（或缺失记录时保守探测 `%LOCALAPPDATA%\Microsoft\WindowsApps\feedstock-connector.cmd` 与 `<InstallDir>\bin\feedstock-connector.cmd`），且仅当主文件为普通文件、非重解析点、含 `rem feedstock-connector-managed: v1` 整行，记录的 `CLI_DIR`（若有）与其父目录一致；配套 `feedstock-connector-cli.ps1` 仅在首行 marker、含 `rem` 子串且与记录的 `GLOBAL_CLI_HELPER` 一致时删除；PATH 项仅在 `self` 且记录一致时移除。
- PATH：仅当 `PATH_ENTRY_ADDED=1` 且 `CLI_DIR` 与 `GLOBAL_CLI_PATH` 父目录记录一致时，按精确目录（展开环境变量、忽略大小写/尾 `\`）从 HKCU `Path` 移除匹配项，保留其他项、顺序、空项与值类型；失败仅警告并给出手动移除提示。
- 数据：默认保留 `data\` 并输出下一步；交互模式回答清除或非交互显式 `-PurgeData`/`--purge-data`（配合 `-Yes`/`--yes`）才删除解析出的数据目录（默认 `<InstallDir>\data`；`CONNECTOR_DATA_DIR`/`DATA_DIR` 若指向安装目录内也按解析值处理），删除前校验位于安装目录内；`Remove-PathSafe` 不跟随重解析点。指针仅在 `self` 时删除；指针目录仅在非安装目录且清空后删除。
- 多实例：固定名快捷方式与卸载注册项按归属核对，避免误删其他安装；多个实例同时存在时 Windows“应用和功能”只显示最后安装的实例。

## 7. 验证与边界

- Linux 自动化能验证：包结构、文件/运行时哈希、脚本与模板存在性及编码（ASCII/UTF-8 BOM + CRLF）、marker/占位符/命令转发、安装器参数/PATH/指针/冲突/卸载归属的静态契约；`verify-package` 的 Windows 检查与宿主 Node launcher 转发；**不能执行 Windows PowerShell、WinForms 托盘、`icacls`、`certutil` 或注册表/PATH 变更**。
- Windows 实机主链路（安装、CA 信任、接入与跨节点取数）已由 2026-12-30 三设备验收覆盖；其余项必须按 [windows-connector-acceptance.md](../windows-connector-acceptance.md) 逐项确认：包结构/编码、升级/`-SetupArgs`/`-Reconfigure`、全局 CLI 位置与 PATH/重开终端、`-CliDir`/`-ForceCli` 冲突、指针 ACL、`connector.cmd` 公共命令、托盘启动/退出/重启、多实例归属、卸载确认/`-Yes`/`-PurgeData`、数据保留、全局 CLI/配套 ps1/PATH/指针/快捷方式/注册项清理与自删除失败提示、本地 `/mcp`、`mcp config`、`ca` 与 `download`；全清单确认前不得宣称 Windows 全清单已验证。
- 不包含：Windows Service、系统级安装、MSI/EXE 签名安装器、代码签名、自动更新服务、自动崩溃重启、日志轮转、自动续期、macOS。
- 托盘应用需要用户会话运行；无人登录的服务器场景应使用 Windows Service 或其他托管方式，该形态不在当前交付范围。

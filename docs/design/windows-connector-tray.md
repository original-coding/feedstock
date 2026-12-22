# Windows 连接器托盘后台应用设计

> 状态：已确认方向并实现（待 Windows 实机人工验收） · 2026-12-21
> 相关文档：[连接器实现说明](../connector.md) · [连接器终端配置](../connector-setup.md) · [Windows 连接器人工验收](../windows-connector-acceptance.md) · [连接器 Linux 容器化安装](../connector-container.md)
> 范围：Windows x64 连接的交付形态、安装/更新、托盘后台运行与数据保留；不改变连接器协议、权限、取数或审计规则。

## 1. 目标

Windows 连接器不再只以“解压后在终端前台运行 `serve`”的方式交付，而是表现为普通用户桌面上的后台应用：

- 用户解压交付包后执行安装脚本，完成安装或同目录更新；
- 安装后默认以托盘应用后台运行，不需要保留终端窗口，也不需要管理员权限；
- 配置、PAT、TLS 证书、CA 与原文存储在安装目录的 `data\` 下，升级时保留；
- `setup`、`ingest`、`serve` 仍复用现有 CLI 与配置格式，中心、连接器协议和业务规则不变；
- 不要求安装 Node/npm，包内自带官方 Node 运行时；
- 用户自行启动（per-user，托盘应用），不注册 Windows Service；开机自启动是可选项（安装参数或托盘菜单）。不依赖管理员权限，也不涉及 session-0 服务隔离问题。

## 2. 目录与文件布局

```text
<InstallDir>/                         # 默认 %LOCALAPPDATA%\feedstock-connector
  app\                                # 当前版本程序，升级时整体替换
    runtime\node.exe                  # 官方 Node 运行时
    dist\                             # 连接器编译产物
    bin\feedstock-connector.cjs
    feedstock-connector.cmd / .ps1    # CLI 入口（setup / serve / ingest）
    feedstock-connector-tray.ps1      # 托盘应用
    feedstock-connector-tray.cmd      # 启动托盘的便捷入口
  skills\                             # Agent SKILL（随包安装/更新，不在 app/data 内）
    feedstock-data-governance\
    feedstock-retrieval\
  data\                               # 持久化数据（不随 app 替换）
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
  install.env                         # 安装状态（非秘密）
  install-info.txt                    # 安装摘要（非秘密）
```

- `data\` 与 Linux 容器包的 `data/` 布局一致，区别仅是 Windows 路径分隔符；`setup --install-dir <InstallDir>\data` 写入配置和秘密。
- 安装脚本从解压后的包根目录运行；`app\` 只复制运行时所需文件（`runtime\`、`dist\`、`bin\`、CLI/托盘入口脚本），不复制 `skills\`、`docs\`、`README.md`、`config.example.json` 或安装脚本。`skills\` 单独安装到 `<InstallDir>\skills\`。
- 安装/更新脚本自身不写入秘密；PAT、连接器凭据、TLS 私钥仍只存在于 `data\` 或 `connector.json`。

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
| `-AutoStart` | 创建当前用户启动文件夹快捷方式，登录后自动启动托盘 |
| `-NoAutoStart` | 移除已有启动项 |
| `-Start` | 安装后立即启动托盘（默认不启动） |
| `-Reconfigure` | 停服后重新运行 `setup` |
| `-SetupArgs <字符串数组>` | 透传给 `setup` 的非交互参数，如 `--non-interactive`、`--center-url` 等 |

行为：

1. 检查包根 `BUILD-INFO.json`，解析安装目录；从 `logs\tray.pid`、`logs\connector.pid` 停止已有托盘/连接器进程，并用进程命令行做兜底清理。
2. 只将运行时所需文件（`runtime\`、`dist\`、`bin\`、CLI/托盘入口脚本）复制到临时 `app` 目录并原子替换 `<InstallDir>\app`；技能目录单独更新到 `<InstallDir>\skills`，**不触碰 `data\`**。复制失败时恢复旧 `app`。
3. 若 `data\connector.json` 不存在或指定 `-Reconfigure`，调用 `app\dist\cli.js setup --install-dir <InstallDir>\data`；支持透传参数完成非交互配置。否则保留已有配置与连接器身份。
4. 创建当前用户开始菜单快捷方式（托盘与卸载入口）；按 `-AutoStart`/`-NoAutoStart` 管理启动文件夹快捷方式，也可在托盘菜单 `Start with Windows` 中随时开关。写入 `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\feedstock-connector` 注册项，使 Windows“应用和功能”可卸载。
5. 默认不启动托盘；用户从开始菜单快捷方式或 `app\feedstock-connector-tray.cmd` 自行启动；`-Start` 可在安装后立即启动。
6. 写入非秘密的 `install.env`、`install-info.txt`，输出安装/更新结果。
7. 更新只替换 `app\` 与 `skills\`；`data\` 中的连接器身份、PAT、证书、CA、项目快照与原文保留，不需要重新 `setup`。证书续期/重新配置通过 `-Reconfigure` 或托盘/CLI 的 `setup` 完成。
8. 卸载：运行开始菜单卸载入口或安装目录中的 `uninstall-connector-windows.cmd`（也可从 Windows“应用和功能”触发）；脚本停止托盘/连接器、删除 `app\`、`skills\`、`logs\`、快捷方式、注册项与安装文件，默认保留 `data\`；`-PurgeData` 同时删除数据目录。

## 4. 托盘应用

实现：PowerShell + WinForms `NotifyIcon`（Windows 10/11 自带 PowerShell 5.1），无额外原生依赖。

- 单实例：按安装目录哈希创建本地互斥量；同一用户同一安装目录只运行一个托盘。
- 后台进程：托盘以隐藏窗口启动包内 `runtime\node.exe app\dist\server.js --config data\connector.json`，不打开终端窗口；子进程 stdout/stderr 写入 `logs\connector.out.log`/`connector.err.log`。
- 托盘菜单：`Status`（进程/配置状态）、`Open log`、`Open data directory`、`Restart connector`、`Start with Windows`（可选开机自启动复选开关）、`Exit`；双击托盘图标显示状态。
- 生命周期：托盘启动连接器；退出菜单时停止连接器；定时检查子进程是否退出，退出时提示查看日志（不自动无限重启，避免配置错误导致重启风暴）。
- PID 文件：`logs\tray.pid`、`logs\connector.pid` 供安装/更新脚本清理旧进程；托盘正常退出时删除自己的 PID 文件。
- 运行用户：当前 Windows 用户；不需要管理员。`data\` 的访问控制依赖用户目录 ACL，不依赖 POSIX 权限位。
- 日志：连接器日志仍为 JSON lines；托盘不写秘密。日志轮转不在本版本范围，容量由部署方处理。

## 5. 与现有连接器行为的关系

- 托盘只负责“启动、停止、重启、查看状态/日志”，不实现协议、权限、证书校验或取数逻辑。
- `setup`/`ingest`/`serve` 继续使用现有 `feedstock-connector.cmd`/`.ps1` 入口与同一 `connector.json`；托盘通过 `serve --config` 启动的是同一个服务进程。
- 配置、证书申请、CA 信任、所有权约束、CLI 退出码和日志脱敏规则不变，见 [connector-setup.md](../connector-setup.md) 与 [connector.md](../connector.md)。
- Linux 运维场景使用 [连接器 Linux 容器化安装](../connector-container.md)；Windows 使用本文的托盘安装/更新形态，两者共用连接器实现与数据布局。

## 6. 验证与边界

- Linux 自动化能验证：包结构、文件/运行时哈希、入口脚本内容、托盘/安装脚本存在性与 CRLF、`.cmd`/`.ps1` 文本结构、launcher 参数转发；**不能执行 Windows PowerShell、WinForms 托盘、`certutil` 或注册启动项**。
- Windows 实机必须按 [windows-connector-acceptance.md](../windows-connector-acceptance.md) 完成：安装、首次 `setup`、托盘启动/退出/重启、登录自启（如启用）、升级保留 `data\`、`ingest`/取数、日志与 ACL 检查；未完成前不得宣称 Windows 已验证。
- 不包含：Windows Service、系统级安装、MSI/EXE 签名安装器、代码签名、自动更新服务、托盘图标自定义/本地化、自动崩溃重启、日志轮转、自动续期、macOS。
- 托盘应用需要用户会话运行；无人登录的服务器场景应使用 Windows Service 或其他托管方式，该形态不在当前交付范围。

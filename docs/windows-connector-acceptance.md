# Windows 连接器人工验收清单

> 状态：**待人工执行**。本文是 Windows 连接器（含托盘应用与安装/更新脚本）的实机验收步骤，不代表已经通过；自动化只在 Linux 上验证 Windows 包的结构、哈希、入口/托盘/安装脚本内容、CRLF 与 launcher 转发。完成实机验收并记录结果前，不得在文档或交付说明中写“Windows 已验证”。设计见 [Windows 连接器托盘后台应用设计](design/windows-connector-tray.md)。
> 相关文档：[连接器终端配置](connector-setup.md) · [连接器实现说明](connector.md) · [Windows 连接器托盘后台应用设计](design/windows-connector-tray.md) · [部署与验收手册](deployment.md) · [部署 CA 与连接器证书签发 ADR](adr/0011-deployment-ca-and-connector-enrollment.md)

## 1. 验收环境与包

- 一台 Windows x64 机器，**不预装 Node/npm**；建议使用与目标用户一致的普通账户（非管理员）执行连接器流程，另备管理员用于证书存储导入的对比验证。
- 可访问已安装的 Linux 中心（自签部署 CA 或组织 CA 模式均可；自动签发路径需中心已配置部署 CA 证书与私钥）。
- 连接器包：`bash scripts/package-connector.sh` 生成 `tmp/connector-package/feedstock-connector-windows-x64.zip`；其大小与 SHA-256 以 `tmp/connector-package/package-info.txt`（`windows_zip` / `windows_sha256`）和包内 `BUILD-INFO.json` 为准。`BUILD-INFO.json` 同时记录内置 `runtime/node.exe` 的版本与哈希。
- 记录：Windows 版本、包 SHA-256、中心部署方式与 CA 指纹（不记录私钥/密码/PAT/凭据）。

## 2. 包结构与入口

在带空格路径（如 `C:\Users\<user>\feedstock connector\`）解压后逐项确认：

- [ ] 包内包含 `feedstock-connector.cmd`、`feedstock-connector.ps1`、`feedstock-connector-tray.cmd`、`feedstock-connector-tray.ps1`、`install-connector-windows.cmd`、`install-connector-windows.ps1`、`bin/feedstock-connector.cjs`、`runtime/node.exe`、`dist/`、`skills/feedstock-data-governance/SKILL.md`、`skills/feedstock-retrieval/SKILL.md`、`config.example.json`、`README.md`、`docs/connector.md`、`docs/connector-setup.md`、`BUILD-INFO.json`。
- [ ] 包内无 `node_modules`、测试、源码、秘密、构建机绝对路径；`BUILD-INFO.json` 的文件/运行时哈希与解压文件一致。
- [ ] `.\feedstock-connector.cmd --help` 列出 `setup`/`serve`/`ingest`；`--version` 与 `BUILD-INFO.json` 版本一致。
- [ ] `.\feedstock-connector.cmd setup --help`、`serve --help`、`ingest --help` 正常；未知命令/非法选项退出码为 `2`。
- [ ] `.\feedstock-connector.ps1 --version` 可运行；PowerShell 执行策略受限时，确认文档提示改用 `.cmd` 或 `-ExecutionPolicy Bypass` 的方案有效。

## 3. 交互式 `setup`

Windows 生产默认监听端口为 `9045`（Linux 容器默认 `9044`，开发/验收端口另见部署文档）；可用 `--listen-port` 显式覆盖。本验收使用连接器所属**数据源账户**（不是管理员或共享服务账号）执行：

```powershell
.\feedstock-connector.cmd setup --install-dir "C:\ProgramData\feedstock connector"
```

- [ ] 中文提示完整；密码/PAT/连接器凭据输入不回显；终端输出与日志无密码、PAT、连接器凭据或私钥。
- [ ] CA 信任：从中心 `GET /api/v1/ca` 下载并显示 64 位小写 SHA-256 指纹；与中心安装器输出（`center.sh ca` 的 `CA_FINGERPRINT`）核对后才继续；指纹不一致时中止且不写配置。
- [ ] 可选择把部署 CA 安装到当前用户受信任根（`certutil -user -addstore Root`）；无权限或失败时明确提示“未安装”和手工命令，不静默声称成功；也可改用已有 CA 文件路径。
- [ ] 账户登录使用数据源账户；若首次登录被要求改密，在终端完成改密并重新登录；密码不落盘。
- [ ] 创建或复用命名 PAT 与连接器；复用已有连接器时，若登录账户不是 owner（含管理员尝试复用他人连接器），明确拒绝且不产生副作用；不转移所有权、不输出他人凭据明文。
- [ ] 自动向部署 CA 申请连接器证书；若中心未启用签发（503）或拒绝 SAN，给出可操作提示，不静默降级；也可验证已有证书/组织 CA 预签路径（`--tls-cert-file`/`--tls-key-file`）。
- [ ] 产物：`connector.json`（不含 PAT、密码、私钥）、`secrets/pat.txt`、`secrets/ca.crt`（或系统信任模式不写）、`secrets/tls.crt`、`secrets/tls.key`、`storage/`；确认秘密文件位置合理，非运行用户不可读（Windows 依赖目录 ACL；记录实际 ACL 设置）。
- [ ] 输出下一步 `serve` 与 `ingest` 命令（带空格路径以引号显示）；`setup` 不自动启动服务。

## 4. 启动、接入、检索与取数

```powershell
.\feedstock-connector.cmd serve --config "C:\ProgramData\feedstock connector\connector.json"
```

- [ ] 中心连接器详情显示 `online=true`，`fetch_url` 与 `public_fetch_url` 一致；`software_version`、`last_seen_at` 正常。
- [ ] 按 [docs/connector-setup.md](connector-setup.md) 与 [docs/data-governance.md](data-governance.md) 准备一个 L1 合成夹具项目，用包内 CLI 提交：

  ```powershell
  .\feedstock-connector.cmd ingest --config "C:\ProgramData\feedstock connector\connector.json" `
    --request "C:\data\ingest-request.json" --pat-file "C:\ProgramData\feedstock connector\secrets\pat.txt"
  ```

- [ ] 接入返回 `created`（重试返回 `unchanged`）；中心检索（keyword 或 hybrid）命中项目；项目 owner 为数据源账户，`project_max_classification`、文件 hash、密级与访问状态正确。
- [ ] 申请 ticket 并从连接器下载（可使用 Web 下载或 MCP/调用方直连），校验下载字节与 SHA-256 一致；`Content-Disposition`、CORS 头符合预期。
- [ ] 中心/连接器日志与审计无 PAT、ticket、密码、连接器凭据或原文标记；日志中路径不含本地绝对路径（服务日志按既有约定）。

## 5. 停止、续期与清理

- [ ] 前台 `Ctrl+C` 停止 `serve`：服务优雅退出；记录 `.cmd` 是否提示“终止批处理操作吗”，以连接器进程实际退出、端口释放为准；确认无残留后台 `node.exe`。
- [ ] 重新运行 `setup`（复用同一连接器与 PAT 并申请新证书）可完成续期/轮换；旧服务停止后新配置可直接启动。
- [ ] 停止后清理测试项目（系统不提供删除入口；可保留或按测试环境重置）、临时请求与测试文件；不留下明文 secret 或后台进程。
- [ ] 若需要移除已导入的当前用户根证书，记录实际命令与结果（`certutil -user -delstore Root <CA 名称或指纹>`）。

## 5.1 托盘应用与安装/更新验收

在带空格路径（如 `C:\Users\<user>\Downloads\feedstock connector\`）解压新包后执行：

```powershell
.\install-connector-windows.cmd -InstallDir "%LOCALAPPDATA%\feedstock connector"
```

- [ ] 安装脚本无需管理员权限；默认安装目录为 `%LOCALAPPDATA%\feedstock-connector`，可通过 `-InstallDir` 指定；带空格路径正常。
- [ ] 首次安装且 `data\connector.json` 不存在时，脚本在控制台运行 `setup`（交互提示中文、密码/PAT 不回显）；成功后生成 `app\`、`data\connector.json`、`data\secrets\`、`data\storage\`、`logs\`、`install.env`、`install-info.txt`。
- [ ] 安装后 `app\` 仅包含运行时文件（`runtime\`、`dist\`、`bin\`、CLI/托盘入口脚本），不包含 `skills\`、`docs\`、`README.md`、`config.example.json`、安装脚本或源码/依赖缓存。
- [ ] 开始菜单出现托盘快捷方式；安装脚本默认不自动启动托盘，用户从开始菜单快捷方式或 `app\feedstock-connector-tray.cmd` 启动后无控制台窗口，托盘图标可见；`logs\tray.pid` 与 `logs\connector.pid` 存在且指向正确进程。
- [ ] 托盘菜单 `Status` 显示运行状态；`Open log` 能打开 `logs\connector.out.log`；`Open data directory` 打开 `data\`；`Restart connector` 重启子进程且中心连接器仍 online；`Exit` 停止子进程、托盘退出并清理 PID 文件；任务管理器无残留 `node.exe`。
- [ ] 刷新中心连接器详情，状态为 online；`ingest` 使用 `app\feedstock-connector.cmd ingest --config <InstallDir>\data\connector.json ...` 成功；ticket 下载与 SHA-256 校验通过。
- [ ] 升级：解压新版本包，对原 `-InstallDir` 重跑安装脚本；`app\` 版本/哈希更新，`skills\` 随新包整体替换，`data\` 中 `connector.json`、PAT、证书、CA、项目快照与原文保留；不重新运行 `setup`；中心连接器 ID/凭据不变并恢复 online。
- [ ] 技能目录位于 `<安装目录>\skills`（不在 `app\` 或 `data\` 内）；通过目录链接外部使用后升级，原链接仍指向新技能版本；技能配置读取 `<安装目录>\data\connector.json` 与 `data\secrets\pat.txt`。
- [ ] `-Reconfigure`：停服后重新运行 `setup`（证书续期/换 CA/改配置），旧服务停止后新配置可启动。
- [ ] `-AutoStart` 创建当前用户启动文件夹快捷方式；注销/重新登录后托盘自动启动、连接器 online；`-NoAutoStart` 移除启动项。
- [ ] 托盘菜单 `Start with Windows` 可切换启动文件夹快捷方式：勾选后注销/登录自动启动，取消勾选后重启不再自启；重新打开托盘时菜单勾选状态与实际快捷方式一致。
- [ ] 不传 `-Start` 时安装后不启动托盘，手动运行开始菜单快捷方式或 `app\feedstock-connector-tray.cmd` 可启动；传 `-Start` 时安装后立即启动托盘。
- [ ] 秘密保护：`data\secrets\`、`connector.json` 不被其他普通用户读取（记录实际 ACL/继承设置）；日志、安装输出、`install-info.txt` 无 PAT/凭据/私钥/密码/原文。
- [ ] 安装后 Windows“应用和功能”出现 feedstock connector 卸载项，开始菜单出现卸载快捷方式；运行卸载会停止托盘/连接器并移除 `app\`、`skills\`、`logs\`、快捷方式与注册项，`data\` 默认保留；`uninstall-connector-windows.cmd -PurgeData` 同时删除数据目录。
- [ ] 停止托盘后，残留进程、`logs\*.pid` 与端口 9045 的清理结果符合预期。

## 6. 结果记录模板

将以下内容写入交付记录（不含秘密）：

| 项 | 值 |
| --- | --- |
| 执行日期 / 执行人 | |
| Windows 版本与架构 | |
| 包 SHA-256（`package-info.txt`） | |
| 中心版本与部署模式（自签部署 CA / 组织 CA） | |
| 自动签发路径结果 | 通过 / 失败（失败点与复现） |
| 已有证书/组织 CA 路径结果（如执行） | |
| 系统信任导入结果（当前用户根 / 失败提示） | |
| `.cmd` 入口结果（含带空格路径） | |
| `.ps1` 入口结果 | |
| `Ctrl+C` 停止表现与残留进程 | |
| 托盘安装/首次 setup/菜单/退出 | |
| 安装/更新保留 `data\`（连接器 ID/PAT/证书） | |
| 启动方式（用户启动/`-Start`）与开机自启（`-AutoStart`/托盘菜单） | |
| 托盘/安装脚本 ACL 与日志脱敏 | |
| 日志/输出脱敏结论 | |
| 未通过项与处理 | |

## 7. 已知边界

- 自动化在 Linux 上只验证包结构、运行时/文件哈希、入口脚本内容、PE 头与 launcher 转发，**不等同于 Windows 实机通过**。
- Windows 不提供 POSIX 权限位；秘密文件保护依赖目录 ACL 与运行账户隔离；`certutil -user` 只影响当前用户根存储，管理员可用 `certutil -addstore Root` 写入本机存储。
- 当前 Windows 交付包含自带 Node 运行时的 CLI 包、托盘后台应用与安装/更新脚本；托盘/安装脚本已在 Linux 自动化中检查结构与 CRLF，但 WinForms 托盘、PowerShell 入口、安装/更新、启动项与 ACL 必须在真实 Windows 上按本清单验收。
- 不提供 Windows Service 注册、自动续期、CRL/OCSP；托盘应用需要用户登录会话运行，无人登录的服务器场景的服务化仍由部署方自行托管。
- Windows 连接器的 `public_fetch_url` 与证书 SAN 需与实际访问地址一致；同机/跨设备限制见 [docs/connector-setup.md](connector-setup.md) 第 10 节与 [ADR 0011](adr/0011-deployment-ca-and-connector-enrollment.md) 第 4 节。

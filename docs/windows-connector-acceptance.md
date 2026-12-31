# Windows 连接器人工验收清单

> 状态：**Go 两二进制 Windows 包待实机复验**。2026-12-30 三设备验收覆盖的是当时交付的 Windows 安装包（Node 内置运行时实现）的安装、CA 信任、接入与跨节点取数主链路（记录见 [acceptance-record.md](acceptance-record.md) 第 0 节，历史结果不因本次文档更新而改写）；当前 Go 两二进制 Windows 包（`feedstock-connector.exe`、`feedstock-connector-agent.exe`）的安装、CA 信任、接入与跨节点取数，以及本清单其余项（托盘、全局 CLI PATH、指针 ACL、旧 Node 同目录升级、卸载/多实例、本地 MCP 5 工具/`mcp config`/agent `download`/`ca`、旧 agent 工具残留清理等）仍待按本清单逐项实机复验。自动化只在 Linux 上验证 Windows 包的结构、`RELEASE-INFO`/`SHA256SUMS`、PE 头、脚本内容与编码、CRLF、转发链与静态契约；全清单完成前，不得写“Windows 全清单已验证”或“Go 版 Windows 主链路已实机通过”。设计见 [Windows 连接器托盘后台应用设计](design/windows-connector-tray.md)。
> 相关文档：[连接器终端配置](connector-setup.md) · [连接器实现说明](connector.md) · [Windows 连接器托盘后台应用设计](design/windows-connector-tray.md) · [部署与验收手册](deployment.md) · [部署 CA 与连接器证书签发 ADR](adr/0011-deployment-ca-and-connector-enrollment.md)

## 1. 验收环境与包

- 一台 Windows x64 机器，**不预装 Node/npm/Go**；建议使用与目标用户一致的普通账户（非管理员）执行连接器流程，另备管理员用于证书存储导入的对比验证。
- 可访问已安装的 Linux 中心（自签部署 CA 或组织 CA 模式均可；自动签发路径需中心已配置部署 CA 证书与私钥）。
- 连接器包：`bash scripts/package-connector.sh --platform windows` 生成 `tmp/connector-package/feedstock-connector-<release-version>-windows-x64.zip`；其大小与 SHA-256 以 `tmp/connector-package/package-info.txt`（`windows_zip` / `windows_sha256`）和包内 `RELEASE-INFO`/`SHA256SUMS` 为准。`RELEASE-INFO` 记录 `pattern=windows`、应用/发布/项目版本与 commit。
- 记录：Windows 版本、包 SHA-256、中心部署方式与 CA 指纹（不记录私钥/密码/PAT/凭据）。

## 2. 包结构与入口

在带空格路径（如 `C:\Users\<user>\feedstock connector\`）解压后逐项确认：

- [ ] 包内恰为 19 个文件：`install-connector-windows.cmd`/`.ps1`（安装/更新）、`uninstall-connector-windows.cmd`/`.ps1`（卸载）、`feedstock-connector.cmd`/`.ps1`（包根应用入口，转发到 `bin\feedstock-connector.exe`，支持 `setup`/`serve`/`health`）、`connector.cmd`/`.ps1`（实例控制入口模板，转发到 `app\bin\feedstock-connector.exe`）、`feedstock-connector-cli.cmd`/`.ps1`（全局 CLI 模板，薄转发到同目录 `feedstock-connector-cli.exe`）、`feedstock-connector-tray.cmd`/`.ps1`（托盘应用）、`feedstock-connector.ico`、`bin\feedstock-connector.exe`、`bin\feedstock-connector-agent.exe`、`config.example.json`、`README.md`、`RELEASE-INFO`、`SHA256SUMS`；不再包含旧 `feedstock-connector-download.exe`/`feedstock-connector-ingest.exe`。
- [ ] 包内**不含** Node 运行时（`node.exe`/`runtime\`）、`dist\`、`*.js`/`*.mjs`/`*.cjs`/`*.ts`、`package.json`/`node_modules`、`docs\`（实现文档）、`skills\`、测试、源码、旧 helper 脚本（`connector-control.sh`/`connector-cli*.sh`/`connector-ca-trust.sh`）、秘密或构建机绝对路径。
- [ ] `RELEASE-INFO` 字段完整（`name`/`format=1`/`version`/`release_version`/`project_version`/`commit`（40 位）/`created_at`/`pattern=windows`/`platform=windows-x64`）；`SHA256SUMS` 覆盖除自身外全部文件，在解压目录用 `certutil -hashfile` 或 Python 校验全部文件一致。
- [ ] `.cmd` 为 ASCII + CRLF；含中文的 `.ps1`（`connector.ps1`、`feedstock-connector.ps1`、`feedstock-connector-cli.ps1`、`feedstock-connector-tray.ps1`、`install-connector-windows.ps1`、`uninstall-connector-windows.ps1`）为 UTF-8 BOM + CRLF；在 Windows PowerShell 5.1 下中文帮助与提示显示正常、无乱码（BOM 生效）。
- [ ] 版本信息：包名、`RELEASE-INFO` 与安装器输出包含应用版本和发布版本（`<应用版本>-<短提交>`）；`install.env` 记录 `SOURCE_VERSION`（发布版本）、`SOURCE_APP_VERSION`（应用版本）与 `SOURCE_COMMIT`；安装后 `feedstock-connector --version` 输出发布版本。
- [ ] 包根 `.\feedstock-connector.cmd --help` 列出 `setup`/`serve`/`health`（以及 `--version`）；`--version` 与 `RELEASE-INFO` 一致。
- [ ] `.\feedstock-connector.cmd setup --help`、`serve --help`、`health --help` 正常；未知命令/非法选项退出码为 `2`。
- [ ] `.\feedstock-connector.ps1 --version` 可运行；PowerShell 执行策略受限时，确认改用 `.cmd` 或 `-ExecutionPolicy Bypass` 的方案有效。
- [ ] 压缩包中两个 `bin\*.exe`（`feedstock-connector.exe`、`feedstock-connector-agent.exe`）的 PE 头/架构为 Windows x64（自动化已检查）；`feedstock-connector-cli.exe` 与主二进制同版本/功能（`--version` 输出 `feedstock-connector <发布版本>`）；`feedstock-connector-agent.exe --version` 输出 `feedstock-connector-agent <发布版本>`（同一版本源）。

## 3. 交互式 `setup`

Windows 生产默认监听 HTTPS 端口 `9045` 与本地 MCP HTTP 回环端口 `9046`（`listen_port + 1`）；Linux 容器/独立包默认 HTTPS `9044`、MCP `9045`；开发/验收端口另见部署文档。可用 `--listen-port`/`--mcp-port`（安装器 `-ListenPort`/`-McpPort`）显式覆盖，MCP 端口只绑定 `127.0.0.1`。setup 默认 `external_ip=127.0.0.1`、`public_fetch_origin=https://127.0.0.1:<端口>`；中心 URL 菜单提供 localhost、`center.feedstock.internal` 与自定义 URL，跨设备或域名访问时按提示配置 hosts（Windows `C:\Windows\System32\drivers\etc\hosts`）与 `--extra-san`。本验收使用连接器所属**数据源账户**（不是管理员或共享服务账号）执行。安装后请用全局 CLI 或 `<InstallDir>\connector.cmd`；未安装排障时可用包根入口（引导模式）：

```powershell
# 未安装排障（引导模式）：包根入口不会自动设置 bootstrap，需显式设置环境变量
$env:FEEDSTOCK_CONNECTOR_BOOTSTRAP = "1"
.\feedstock-connector.cmd setup --install-dir "C:\ProgramData\feedstock connector" --no-install-system-ca
Remove-Item Env:FEEDSTOCK_CONNECTOR_BOOTSTRAP

# 安装后（推荐）
feedstock-connector setup
```

- [ ] 中文提示完整；密码/PAT/连接器凭据输入不回显；终端输出与日志无密码、PAT、连接器凭据或私钥。
- [ ] 引导模式仅用于安装器/未安装排障：`--install-dir`/`--listen-port`/`--mcp-port` 等布局参数可传；普通模式（全局 CLI/`connector.cmd`）传入这些参数被拒绝（退出 2）。
- [ ] CA 信任：从中心 `GET /api/v1/ca` 下载并显示 64 位小写 SHA-256 指纹；与中心安装器输出（`center.sh ca` 的 `CA_FINGERPRINT`）核对后才继续；指纹不一致时中止且不写配置。
- [ ] 系统信任检查与安装（默认）：先检查 `CurrentUser\Root` 与 `LocalMachine\Root`（CA 证书 SHA-1 指纹）；已信任输出“已信任/无需安装”且不提示不安装；未信任时交互确认默认是（空回车=是；EOF/读取失败取消，不安装），确认后普通用户用 `certutil -user -addstore Root` 安装到当前用户根（不弹 UAC），管理员用 `certutil -addstore Root` 安装到本机根；安装后复检；失败/拒绝明确提示“未安装”、原因与手工命令，继续完成配置，不静默声称成功；`--no-install-system-ca`/`-NoTrustSystemCa` 真正跳过检查与安装（不查询证书存储，输出“已跳过/未检查”）。也可改用已有 CA 文件路径或 `--ca-source system`（CA 文件缺失时跳过并明确提示）。
- [ ] 账户登录使用数据源账户；若首次登录被要求改密，在终端完成改密并重新登录；密码不落盘。
- [ ] 创建或复用命名 PAT 与连接器；复用已有连接器时，若登录账户不是 owner（含管理员尝试复用他人连接器），明确拒绝且不产生副作用；不转移所有权、不输出他人凭据明文。
- [ ] 自动向部署 CA 申请连接器证书；若中心未启用签发（503）或拒绝 SAN，给出可操作提示，不静默降级；也可验证已有证书/组织 CA 预签路径（`--tls-cert-file`/`--tls-key-file`）。
- [ ] 产物：`connector.json`（不含 PAT、密码、私钥）、`secrets/pat.txt`、`secrets/ca.crt`（或系统信任模式不写）、`secrets/tls.crt`、`secrets/tls.key`、`storage/`；确认秘密文件位置合理，非运行用户不可读（Windows 依赖目录 ACL；记录实际 ACL 设置）。`secrets/pat.txt` 即后续本地 MCP `/mcp` 与 `feedstock-connector-agent` 接入/下载使用的 PAT；`data\` 即该实例工作根（`--work-root`）。
- [ ] `setup` 不自动启动服务；输出 `connector.json`、MCP 地址（`http://127.0.0.1:<mcp_port>/mcp`，仅 loopback、无需 CA）、PAT 说明（由 agent CLI 从工作根读取，无需传入命令行）与下一步命令（`serve --config`；`feedstock-connector-agent --work-root <数据目录> guide|validate|ingest|download`；`feedstock-connector mcp config --client`；`feedstock-connector ca trust`）。安装后以全局 CLI `feedstock-connector status`/`start`/`mcp config`/`ca` 与宿主机 agent CLI `feedstock-connector-agent --work-root <数据目录>` 为主；不再打印旧直跑命令。

## 4. 安装、升级与全局 CLI

以带空格路径（如 `C:\Users\<user>\Downloads\feedstock connector\`）解压新包后执行：

```powershell
.\install-connector-windows.cmd -InstallDir "%LOCALAPPDATA%\feedstock connector"
```

- [ ] 安装脚本无需管理员权限；默认安装目录 `%LOCALAPPDATA%\feedstock-connector`，`-InstallDir` 可指定；带空格路径正常。
- [ ] 首次安装且 `data\connector.json` 不存在时以引导模式运行 `app\bin\feedstock-connector.exe setup --install-dir <InstallDir>\data --listen-port <端口> --mcp-port <端口> --no-install-system-ca`（交互中文、密码/PAT 不回显；也可用 `-SetupArgs` 传非交互参数）；安装器在宿主侧统一检查/确认/安装系统信任，避免双提示；`-SetupArgs` 中的 `--install-system-ca`/`--no-install-system-ca` 映射为宿主信任请求并从 setup 参数中剥离；`-SetupArgs` 中 `--listen-port`/`--mcp-port` 由安装器管理并拒绝（分别用 `-ListenPort`/`-McpPort`）；成功后生成 `app\bin\feedstock-connector.exe`、`app\bin\feedstock-connector-agent.exe`、`app\` 托盘/图标/应用入口、`data\connector.json`、`data\secrets\`、`data\storage\`、`logs\`、`connector.cmd`/`connector.ps1`、`uninstall-connector-windows.cmd`/`.ps1`、`install.env`、`install-info.txt`。
- [ ] 安装后 `app\` 仅包含运行时文件（`bin\` 两个 `.exe`、`feedstock-connector-tray.cmd`/`.ps1`、`feedstock-connector.ico`、应用入口 `feedstock-connector.cmd`/`.ps1`），不包含 `skills\`、旧 `feedstock-connector-download.exe`/`feedstock-connector-ingest.exe`、`docs\`、`README.md`、`config.example.json`、旧 Node/`dist\`/旧 helper、安装脚本或源码/依赖缓存。
- [ ] `install.env`（UTF-8 BOM + CRLF）含 `INSTALL_FORMAT=1`、`INSTALL_KIND=windows`、`INSTALL_DIR`、`APP_DIR`、`DATA_DIR`、`CONNECTOR_DATA_DIR`、`CONNECTOR_PORT`、`MCP_PORT`、`CONTROL_ENTRY`、`SOURCE_VERSION`、`SOURCE_APP_VERSION`、`SOURCE_COMMIT`、`UPDATED_AT`、`GLOBAL_CLI_PATH`、`GLOBAL_CLI_HELPER=feedstock-connector-cli.exe`、`CLI_DIR`、`PATH_ENTRY_ADDED`、`CA_TRUST_STATE`、`CA_TRUST_STORE`；不含 `SKILLS_DIR`、PAT、连接器凭据或私钥。`CONNECTOR_PORT`/`MCP_PORT` 与 setup 实际写入的 `connector.json` 一致（安装器 setup 后回读校准）。
- [ ] **端口预检与交互重输**：安装前停旧服务后校验 HTTPS/MCP 两端口范围、不相等且可用；交互式安装分别询问 HTTPS 端口与 MCP 端口，冲突或非法时提示重输；非交互/显式参数冲突直接报错；升级未传 `-ListenPort`/`-McpPort` 时沿用已有端口。
- [ ] **当前安装/配置状态**：交互式重装/更新在端口与冲突提示前显示当前安装/配置摘要（已安装版本、中心地址、HTTPS/MCP 端口、托盘状态、全局 CLI、系统信任记录、保留或重新 setup 策略）；`install-connector-windows.ps1 -Status` 可单独查看后退出且不修改安装；摘要不包含 PAT、连接器凭据或私钥。
- [ ] `install-info.txt` 为中文非秘密摘要，含安装/数据目录、控制入口、全局 CLI、当前指针、托盘、卸载命令（默认保留数据）、系统信任状态/手工命令与常用命令。
- [ ] **全局 CLI 位置与 PATH**：默认优先 `%LOCALAPPDATA%\Microsoft\WindowsApps`（若存在且位于 HKCU 用户 `Path`）；否则使用 HKCU 用户 `Path` 中首个存在、非重解析点、可写的目录；都不可用时回退创建 `<InstallDir>\bin`，将其追加到 HKCU `Path` 并提示重新打开终端。确认 HKCU `Path` 原有值、顺序、空项与 `REG_EXPAND_SZ`/`REG_SZ` 类型保持不变，未重复追加，未使用 `setx`。
- [ ] 重新打开终端后 `Get-Command feedstock-connector` 指向 `<cli-dir>\feedstock-connector.cmd`；`<cli-dir>` 同时存在配套 `feedstock-connector-cli.ps1`（UTF-8 BOM + CRLF，首行 `# feedstock-connector-managed: v1`）、`feedstock-connector-cli.exe`（主二进制副本）与 `feedstock-connector-agent.exe`；不安装旧 `feedstock-connector-download.exe`/`feedstock-connector-ingest.exe`。
- [ ] `feedstock-connector --help`/`-h`/`help`/`help status`/`status --help`/`--version` 可用，中文帮助含示例与 `--home`/`--json` 说明，退出码 0；无参数显示总帮助；未知命令/参数退出码 2；`feedstock-connector ingest`/`download` 为未知命令（退出 2）；`--version --bogus`/`--version extra` 退出 2，`--version --home <InstallDir>` 输出该实例版本；`setup -- --non-interactive ...` 的字面 `--` 被消费且不传给下层，`setup -- --help` 显示 setup 帮助。
- [ ] `feedstock-connector-agent --help`、`feedstock-connector-agent help guide|validate|ingest|download`、`feedstock-connector mcp config --help` 与 `feedstock-connector ca --help` 可用；agent CLI 帮助/错误含 `--work-root` 规则（`guide`/`validate` 可选、`ingest`/`download` 必填）、命令与退出码，不含 `--config`/`--pat`/`--pat-file`/`--home`、自身 PAT/CA/配置/secrets 路径或运维命令；`guide` 输出与 MCP `feedstock_get_ingest_guide` 同一份指南；`feedstock-connector mcp config --help` 与 `ca --help` 中文帮助含示例与退出码；主 CLI `--json` 白名单为 `status`/`info`/`mcp config`/`ca`（`mcp` 仅 `config`），其他命令传 `--json` 退出 2。
- [ ] `feedstock-connector status --json` 输出 8 个固定字段（`install_kind`、`install_dir`、`config_path`、`pat_file`、`center_url`、`process_state`、`online`、`control_entry`），stdout 仅 JSON，无 PAT/连接器凭据/私钥/证书内容；`online` 可为 `true`、`false` 或 `"unknown"`，中心不可达时为 `"unknown"` 且命令仍退出 0。`info --json` 输出 9 个固定字段（含 `install_format`、`source_version` 与 `mcp_url`；`mcp_url` 为 `http://127.0.0.1:<mcp_port>/mcp`，配置不可用/端口无法推导时为 `null`）。
- [ ] `-CliDir <目录>` 覆盖 CLI 位置（不存在时创建；拒绝文件、重解析点、不可写目录）；`-ForceCli` 只对未知同名文件显式覆盖，目录即使 `-ForceCli` 也拒绝。
- [ ] **冲突行为**：在目标 `<cli-dir>` 预置一个非本项目同名 `feedstock-connector.cmd`。非交互安装（stdin 被重定向或没有交互终端）应拒绝并提示 `-CliDir`/`-ForceCli`，不静默覆盖；交互安装应询问“清空并替换？”，默认否/取消并终止，选择否不覆盖。改用 `-ForceCli` 或 `-CliDir` 后成功；目标为符号链接/重解析点时 `-ForceCli` 只替换链接本身、不写穿。
- [ ] 本项目 marker 文件（含 `rem feedstock-connector-managed: v1`）或可识别为 Go 主二进制的 CLI 在升级时自动更新，无需 `-ForceCli`。
- [ ] **当前实例指针**：`%LOCALAPPDATA%\feedstock-connector\current` 为 UTF-8 无 BOM、单行 `<规范绝对安装目录>` + 换行；写前校验 `install.env` 与 `connector.cmd` 存在；写后 `icacls` 收紧当前用户 ACL（目录 `(OI)(CI)F`、文件 `F`）。拒绝指针目录/文件重解析点、NUL/CR/LF、多行、相对路径与非规范路径。
- [ ] `feedstock-connector use <InstallDir>` 校验后在目标为合法安装时更新指针；`use` 指向非安装目录/相对路径/符号链接时退出 2 且原指针不变；`--home <目录>` 与 `FEEDSTOCK_CONNECTOR_HOME` 只临时选择实例、不修改指针。
- [ ] 实例选择顺序：`--home` > `FEEDSTOCK_CONNECTOR_HOME` > 当前指针 > 默认目录；非法实例给出中文错误与下一步。
- [ ] **升级**：解压新版本包，对原 `-InstallDir` 重跑安装脚本；`app\bin` 版本/哈希更新；`data\` 中 `connector.json`、PAT、证书、CA、项目快照与原文保留；不重新运行 `setup`；连接器 ID/凭据不变并恢复 online；升级时清理曾随包安装的 `skills\`（`<InstallDir>\skills`、`data\skills` 或临时残留）、旧 agent 工具（`feedstock-connector-download.exe`/`feedstock-connector-ingest.exe`）、旧 Node/`dist\`/旧 helper 与临时残留。
- [ ] **从旧 Node 安装同目录升级**：在已安装旧版（含 `runtime\node.exe`、`dist\`、`connector-control.ps1` 等）的目录上重跑新 Go 安装器：停止旧托盘/`node.exe server.js` 进程、替换 `app\` 与入口、保留 `data\`、身份/PAT/CA/TLS/指针/CLI 位置；旧 helper 与旧 agent 工具清理不阻断升级/卸载；旧 CLI marker 被识别并替换为 Go 安装。
- [ ] `-Reconfigure`：停服后重新运行 `setup`（证书续期/换 CA/改配置）；`-SetupArgs` 可透传非交互参数；旧服务停止后新配置可启动。
- [ ] 升级未传 `-CliDir` 时：若旧 `install.env` 记录的 `GLOBAL_CLI_PATH`/`CLI_DIR` 位置仍存在且为本项目 CLI，则沿用该位置安装/更新 CLI，不新建 `<InstallDir>\bin` 或改写 PATH 到新位置；显式传 `-CliDir` 时以新值为准。
- [ ] 升级时若更换 `-CliDir`：新位置安装 CLI 并更新 `GLOBAL_CLI_PATH`/`CLI_DIR`/指针；原位置本项目 CLI 与 PATH 项不会自动清理（记录实际行为，供部署方决定是否手工清理）。

## 5. 启动、实例控制、托盘与接入

```powershell
feedstock-connector start                        # 启动托盘与连接器并等待就绪
feedstock-connector status                       # 中文状态与下一步
feedstock-connector-agent --work-root "$env:LOCALAPPDATA\feedstock-connector\data" validate --request "C:\data\ingest-request.json"
feedstock-connector-agent --work-root "$env:LOCALAPPDATA\feedstock-connector\data" ingest --request "C:\data\ingest-request.json"
```

- [ ] `feedstock-connector start` 启动托盘应用与连接器（不新增 Windows Service）；`status --json` 显示 `process_state=running`；中心连接器详情 `online=true`、`fetch_url` 与 `public_fetch_origin + /v1/files/content` 一致；`external_ip` 默认 `127.0.0.1`，证书 SAN 包含自动连接器域名 `<SHA-256(connector_id)[:8]>.feedstock-connector.internal`。
- [ ] `<InstallDir>\connector.cmd` 公共命令可直接调用：`status [--json]`、`info [--json]`、`start [--timeout <秒>]`、`stop`、`restart [--timeout <秒>]`、`logs [--lines N] [-f]`、`setup`、`mcp config`、`ca download`/`ca trust`、`uninstall`、`help`；`ingest`/`download` 不是控制入口命令（数据接入与下载使用 `app\bin\feedstock-connector-agent.exe --work-root <数据目录>`）；帮助退 0、未知命令/参数退 2；`start`/`stop`/`restart` 不删除 `data\`。
- [ ] `start` 复用托盘应用与 `logs\tray.pid`/`logs\connector.pid`；停止 pid 文件指向的进程前按 CIM 命令行核对归属（connector：`feedstock-connector.exe` + `serve` + 本安装 `data\connector.json`；迁移期兼容旧 `node.exe` + `server.js`；tray：`powershell.exe` + 本安装 tray 脚本/`InstallDir`），不匹配时只清理陈旧 pid 文件、不杀进程，CIM 不可用时保守不杀；`stop` 同时停止托盘与连接器且保留 `data\`；`restart` 更换 pid 并恢复 online；手工构造陈旧/错配 pid 文件与 PID 复用场景验证不误杀。
- [ ] `logs --lines 100` 读取 `logs\connector.out.log`/`connector.err.log`；`-f` 可持续跟随；目录不存在时给出下一步。
- [ ] 托盘应用：开始菜单快捷方式启动后无控制台窗口、托盘图标为自定义品牌图标且可见，并出现启动提示；托盘操作选项按 Windows 显示语言显示中文/英文，`Status` 弹出可见状态信息（非仅托盘气泡）、`Open log`、`Open data directory`、`Restart connector`、`Start with Windows`、`Copy MCP server info`（剪贴板得到 `mcp config --client` 的 JSON）、`Exit` 行为符合预期；退出菜单停止连接器并清理 pid，任务管理器无残留 `feedstock-connector.exe` 或 `node.exe`。
- [ ] 安装脚本首次安装默认不启动托盘；`-Start` 安装后立即启动；升级前若托盘在运行，更新后恢复运行；交互模式安装/更新完成或失败时显示消息框，未启动托盘时完成消息框提供“立即启动”按钮；`-NoPrompt` 抑制；`-AutoStart` 创建当前用户启动文件夹快捷方式，`-NoAutoStart` 仅移除属于本安装的启动项（核对目标/参数）；注销/重新登录后自启与托盘菜单勾选状态一致。
- [ ] 开始菜单出现托盘快捷方式与卸载快捷方式；`UninstallString` 带 `-InstallDir "<InstallDir>"`，`QuietUninstallString` 追加 `-Yes`；`InstallLocation` 指向本安装目录；Windows“应用和功能”出现卸载项。
- [ ] **本地 MCP（`/mcp`）**：`feedstock-connector start` 后，在连接器主机用 `curl` 访问 `http://127.0.0.1:9046/mcp`（PAT 取自 `data\secrets\pat.txt`；无需 CA；默认端口 `9045 + 1`，以 `mcp config --client` 的 `url` 为准）：无/错 PAT（含 `initialize`/`tools/list`）返回 `401` + `WWW-Authenticate: Bearer realm="feedstock-mcp"`；PAT 文件缺失/为空返回 `503`；`GET`/`DELETE`/`OPTIONS` 返回 `405` + `Allow: POST`；带 `Origin` 返回 `403`；`Host` 为 `127.0.0.1:9046`/`localhost:9046`/`[::1]:9046` 之外（存在但为空/非法/其他主机/端口）时返回 `403`，HTTP/1.1 缺失或重复 `Host` 等畸形请求由 Go HTTP 服务器直接返回 `400`（协议层行为，可能无 problem body）；`initialize` 返回 `feedstock_mcp`/连接器版本/强调 feedstock 数据接入的 `instructions`（含 `feedstock_get_ingest_guide`、`feedstock_get_ingest_work_root`、`feedstock-connector-agent` 的 `guide`/`validate`/`ingest`/`download`；不含 PAT/CA/`ca trust`/旧下载命令）；`tools/list` 恰为 5 工具（`feedstock_search_projects`、`feedstock_get_project`、`feedstock_request_access`、`feedstock_get_ingest_guide`、`feedstock_get_ingest_work_root`）且无下载工具/治理写工具；3 个中心工具可调用中心并返回 `request_id`/溯源字段；`feedstock_get_ingest_guide` 返回原始指南 Markdown（无 `structuredContent`，与 `feedstock-connector-agent guide` 一致、无自身凭据）；`feedstock_get_ingest_work_root` 返回 `{"work_root":"<InstallDir>\data"}`（宿主数据目录，不返回 `/data`）；两个本地工具不调用中心；从本机非 loopback 地址或 `https://127.0.0.1:9045/mcp` 访问不提供 MCP（HTTPS `/mcp` 为 `404`）；MCP 端口不提供 `/v1/*`/`/health`。
- [ ] **`mcp config`**：连接器停止/离线时仍可运行；`--client` stdout 仅**可直接粘贴**的完整 JSON（顶层仅 `mcpServers`，`feedstock_mcp` 仅 `url`（`http://127.0.0.1:<mcp_port>/mcp`）与 `headers`，无 `type`、无 CA 字段），可粘贴到本机 MCP 客户端并成功 `initialize`/`tools/list`/调用五工具；`--client` 与 `--json` 同时使用退出 2 且 stdout 为空。`--json` stdout 仅 JSON，字段与 `docs/mcp.md` 第 3 节一致（`transport`、`url`、`headers`、`ca_file`、`ca_fingerprint`、`data_dir`、`download_command`、`mcpServers`、`instructions`），`url` 与 `mcpServers.feedstock_mcp.url` 为 HTTP MCP 地址（端口取 `connector.json` 的 `mcp_listen_port`，未配置时 `listen_port + 1`），`ca_file` 为本机宿主路径/指纹与独立计算一致（CA 文件不可读时 `ca_file`/`ca_fingerprint` 均为 `null`；CA 字段供 agent CLI HTTPS 与手动 CA 信任），`download_command` 指向 `feedstock-connector-agent --work-root <data> download ...`，`instructions` 说明 MCP 5 工具与宿主机 `feedstock-connector-agent` 接入/下载；`mcpServers.feedstock_mcp` 仅 `url` + `headers.Authorization`（无 `type`）；人读输出含 MCP 地址与端口、PAT（标注敏感）、CA、数据目录、新下载命令、无 `type` 的客户端示例、`--client` 与 `ca trust` 提示；PAT 缺失/为空/未 setup 退出 2 并提示先 `setup`（`--client`/`--json` 均 stdout 为空）；PAT 文件为指向可读普通文件的符号链接时可用，悬空/目录/不可读时退出 2；`connector.json` 的 `mcp_listen_port` 非法或等于 `listen_port` 时退出 2；`--home` 输出对应实例配置；不要把整段输出写入共享日志或仓库。
- [ ] **安装器系统信任参数**：`-TrustSystemCa` 显式安装（不询问确认）、`-NoTrustSystemCa` 真正跳过检查/安装（不查询证书存储，输出“已跳过/未检查”并记录 `CA_TRUST_STATE=skipped`/目标 `CA_TRUST_STORE`）、`CONNECTOR_INSTALL_TRUST_CA=1|0` 等效、两者同时使用报错；升级/无 setup 时只要 `data\secrets\ca.crt` 存在也执行检查（已信任安静通过）；`data\secrets\ca.crt` 缺失（系统信任模式）跳过并明确提示；安装器输出/`install-info.txt` 显示系统信任状态；失败/拒绝不阻塞安装；交互确认空回车=是，EOF/读取失败取消。
- [ ] **`ca download`**：不要求连接器运行；默认导出当前目录 `feedstock-deployment-ca.crt`，`--out` 精确路径且父目录自动创建，`--force` 覆盖且不写穿符号链接，目标已存在未加 `--force` 失败（退出 1）；只写本机文件，不修改系统信任/实例 CA；`--json` 字段为 `ca_file`、`sha256`、`source`（`instance`/`center`）、`bytes`；本地 CA 存在时离线可用，缺失时从中心 `GET /api/v1/ca` 获取并校验 TLS 与 `X-Feedstock-CA-SHA256` 指纹响应头；`--home` 选择实例。
- [ ] **`ca trust`**：已信任输出 `already_trusted` 退出 0（不提示、不修改）；未信任交互确认默认是（空回车=是）、回答 `n` 或 EOF/读取失败取消并退出 1；`--yes` 跳过确认；标准输入非 TTY 且未加 `--yes` 时不等待输入，退出 2 并提示 `--yes`；普通用户用 `certutil -user -addstore Root` 安装到当前用户根（不弹 UAC），管理员用 `certutil -addstore Root` 安装到本机根；安装后复检；失败/无权限给出手工命令并退出 1；本地 CA 缺失时从中心获取并保存稳定副本 `data\deployment-ca.crt`，失败/取消的手工命令与 `--json` 的 `ca_file` 指向该路径且退出后仍可执行；成功/失败均更新 `install.env` 的 `CA_TRUST_STATE`/`CA_TRUST_STORE`；`--json` 字段为 `ca_file`、`ca_fingerprint`、`platform`（`windows`）、`trusted`、`action`、`store`、`manual_command`、`message`；不提供 `ca status`；不打印 PAT/凭据/私钥/证书内容。
- [ ] **CA 信任验收**：执行 `ca trust` 后浏览器/HTTPS 客户端信任部署 CA（必要时重启浏览器或单独导入 NSS）；`certutil -store Root` 可见对应 CA；MCP 走 HTTP 回环不需要 CA；详见 [docs/mcp.md](mcp.md) 与 [docs/connector-setup.md](connector-setup.md) 第 5.4–5.5 节。
- [ ] **`download`**：用 MCP 检索/详情得到 `project_id`/`file_id` 与工作根；`feedstock-connector-agent --work-root <数据目录> download --project-id <uuid> --file-id <uuid> --out <宿主目标路径> --json` 退出 0，stdout 仅六字段 JSON（`file_id`、`project_id`、`path`、`bytes`、`sha256`、`content_hash`），目标文件字节/SHA-256 与源文件一致、内容正确；目标为已存在文件且未传 `--force` 退出 1 且保留旧目标；`--force` 覆盖目标；目标为目录失败；相对 `--out` 按当前目录解析、父目录自动创建；失败/中断不留下半成品或临时文件；目标为符号链接时 `--force` 只替换链接不写穿；连接器停止时退出 1 并提示由运维处理；工作根/配置/PAT/CA 不可用退出 2 并提示由运维处理（不输出路径或凭据）；输出与日志不含 PAT、连接器凭据或 ticket。
- [ ] **agent CLI 工作根与参数边界**：`feedstock-connector-agent --work-root <数据目录> guide|validate|ingest|download` 可在无实例指针/未安装布局的演示式数据目录工作（`--work-root` 即含 `connector.json` 与 `secrets\pat.txt` 的数据目录）；`guide`/`validate` 不强制 `--work-root`，`ingest`/`download` 缺少或传入无效 `--work-root` 退出 2；`--work-root` 可写在命令前或后、支持 `=` 形式；`validate` 只读离线且不要求 `--work-root`（容器 `/data` 路径规则见 [data-governance.md](data-governance.md) 附录 A；Windows/独立包直接按宿主路径）；`ingest` 自动预检、发现错误直接拒绝且不调用连接器、不创建 `.ingest-tmp`；旧参数 `--config`/`--pat`/`--pat-file`/`--home` 与旧二进制名/运维命令均被拒绝（退出 2），错误输出不回显被拒参数、自身 PAT/CA/配置/secrets 路径；环境中设置 `FEEDSTOCK_CONNECTOR_HOME`/`FEEDSTOCK_PAT` 不影响 agent CLI（不读取）。
- [ ] 按 [docs/connector-setup.md](connector-setup.md) 与 [docs/data-governance.md](data-governance.md) 准备一个 L1 合成夹具项目，先用 agent CLI 离线预检并提交：

  ```powershell
  feedstock-connector-agent --work-root "$env:LOCALAPPDATA\feedstock-connector\data" validate --request "C:\data\ingest-request.json"
  feedstock-connector-agent --work-root "$env:LOCALAPPDATA\feedstock-connector\data" ingest --request "C:\data\ingest-request.json"
  ```

  接入返回 `created`（重试返回 `unchanged`）；中心检索（keyword 或 hybrid）命中项目；项目 owner 为数据源账户，`project_max_classification`、文件 hash、密级与访问状态正确；`local_disk_path` 使用连接器主机绝对路径（Windows 路径由连接器直接读取）；预检错误（业务凭据/坏 hash/字段错误）被拒绝且不提交。
- [ ] 申请 ticket 并从连接器下载（Web 下载或 `feedstock-connector-agent --work-root <数据目录> download`），校验下载字节与 SHA-256 一致；`Content-Disposition`、CORS 头符合预期。
- [ ] 中心/连接器日志与审计无 PAT、ticket、密码、连接器凭据或原文标记；服务日志不含本地绝对路径。
- [ ] 托盘安装与安装脚本不创建任何 `skills\` 目录；数据治理 SKILL 不再独立分发（唯一 agent 指南由 `feedstock-connector-agent guide` 与 MCP `feedstock_get_ingest_guide` 提供）；`app\`、`data\`、`<cli-dir>` 与开始菜单/卸载项中无旧 `feedstock-connector-download.exe`/`feedstock-connector-ingest.exe`、旧 Node 运行时、`dist\`、旧 helper 或旧独立 MCP 文件/入口/示例残留。

## 6. 多实例与卸载

- [ ] **多实例**：用不同 `-InstallDir`（如 `%LOCALAPPDATA%\feedstock connector B`）再安装一个实例；`feedstock-connector use <B>` 切换当前指针；`--home <A>` 临时操作 A 且不修改指针；两个实例的 `connector.cmd`/`install.env`/`data\` 互不影响。
- [ ] 固定名快捷方式/卸载注册项属于最后安装的实例；卸载 A 时按归属核对快捷方式目标/参数与注册项 `InstallLocation`/`UninstallString`，不误删 B 的快捷方式/注册项；不匹配时保留并提示。
- [ ] 当当前指针指向 B、无效或缺失时卸载 A：保留全局 CLI、配套 `.cmd`/`.ps1`/helper exe、PATH 项与指针（提示原因与下一步），不误删其他实例的 CLI；仅当指针指向 A 时卸载 A 才删除带本项目 marker 的 `GLOBAL_CLI_PATH`、配套 `feedstock-connector-cli.ps1` 与 `feedstock-connector-cli.exe`（按 marker/归属与 `GLOBAL_CLI_HELPER` 记录核对），并仅移除 `PATH_ENTRY_ADDED=1` 且 `CLI_DIR` 与 `GLOBAL_CLI_PATH` 父目录匹配的精确 PATH 项；其他 PATH 项、顺序、空项与值类型保持不变。
- [ ] **卸载确认**：交互运行 `feedstock-connector uninstall`（或开始菜单/“应用和功能”卸载项）先询问确认（默认否）；答否输出“已取消，未做任何更改”退出 0；确认后继续询问是否清除数据（默认否）。非交互（stdin 被重定向）未传 `--yes`/`-Yes` 退出 2 且不做修改；`-Yes` 跳过确认。
- [ ] **数据保留**：默认卸载停止托盘/连接器，移除 `app\`、`logs\`、`connector.cmd`/`.ps1`、`install.env`、`install-info.txt`、卸载脚本自身、按归属的快捷方式/注册项、本项目全局 CLI/配套 `.cmd`/`.ps1`/helper exe/`feedstock-connector-agent.exe`/本实例 PATH 项/指针，并清理旧 `feedstock-connector-download.exe`/`feedstock-connector-ingest.exe` 残留；保留 `data\` 并输出下一步。
- [ ] **数据清除询问**：交互模式下先确认卸载，再询问是否同时清除数据目录（默认否；空回车或答否改为保留数据继续卸载）；答是才删除 `data\`；`--purge-data`/`-PurgeData` 在交互模式下仍会询问（默认否）；非交互配合 `-Yes`/`--yes` 直接删除；数据目录不在安装目录内时拒绝删除并退出 2；`connector.cmd uninstall --purge-data --yes` 与 `feedstock-connector uninstall --purge-data --yes` 行为一致。
- [ ] **自删除失败提示**：在运行中的终端或从安装目录内执行卸载时，若 `uninstall-connector-windows.ps1`/`.cmd` 或 `connector.cmd`/`.ps1` 因占用无法删除，脚本提示“无法移除文件（可能正在运行）；请关闭终端后手动删除”，不静默声称已完成，并输出残留检查方式。
- [ ] 卸载后重新安装可正常完成；默认安装目录卸载保留 `data\` 时，重新安装复用数据与配置（不重新 `setup`）。

## 7. 结果记录模板

将以下内容写入交付记录（不含秘密）：

| 项 | 值 |
| --- | --- |
| 执行日期 / 执行人 | |
| Windows 版本与架构 | |
| 包 SHA-256（`package-info.txt` / `SHA256SUMS`）与 `RELEASE-INFO` commit | |
| 中心版本与部署模式（自签部署 CA / 组织 CA） | |
| 自动签发路径结果 | 通过 / 失败（失败点与复现） |
| 已有证书/组织 CA 路径结果（如执行） | |
| 系统信任导入结果（已信任/当前用户根/管理员本机根/失败提示） | |
| 安装器 `-TrustSystemCa`/`-NoTrustSystemCa`、`-SetupArgs` 映射与升级信任检查 | |
| 包结构/编码与 BOM 中文显示（含带空格路径）、两 `.exe` 与 `RELEASE-INFO`/`SHA256SUMS` | |
| `.cmd` 应用入口与 `.ps1` 入口结果 | |
| 安装/首次 setup/`-SetupArgs`/`-Reconfigure`/旧 Node 安装同目录升级 | |
| 全局 CLI 位置（WindowsApps / 回退 `<InstallDir>\bin`）、PATH 与重开终端 | |
| `-CliDir`/`-ForceCli` 与同名冲突（交互/非交互/重解析点） | |
| `status --json`/`info --json` 字段、`online` 三态与退出码 | |
| 指针内容/权限/ACL、`use`、实例选择与多实例归属 | |
| `connector.cmd` 公共命令、托盘菜单与 `-Start`/`-AutoStart`/`-NoAutoStart` | |
| 升级保留 `data\`（连接器 ID/PAT/证书）与残留 `skills\`/旧 Node/旧 helper 清理 | |
| 卸载确认/`-Yes`/`-PurgeData`、清理项与数据保留、自删除失败提示 | |
| 多实例卸载不误删其他实例 CLI/PATH/指针/快捷方式/注册项 | |
| 本地 MCP `/mcp`（loopback/PAT/5 工具/指南与工作根/无下载工具/`initialize` 无自身凭据）与 `mcp config` 字段/敏感提示 | |
| `ca download`（默认/`--out`/`--force`/`--json`/中心获取/不写穿链接） | |
| `ca trust`（已信任/默认是/n/`--yes`/非 TTY/失败/`--json`/退出码） | |
| `download`（agent CLI `--work-root`/宿主目标/覆盖/目录/原子性/六字段 JSON/敏感输出）与 agent CLI 参数边界/预检/旧参数拒绝 | |
| 无旧独立 MCP/skills/Node 残留 | |
| 日志/输出脱敏结论与 ACL 检查 | |
| 未通过项与处理 | |

## 8. 已知边界

- 自动化在 Linux 上只验证包结构、`RELEASE-INFO`/`SHA256SUMS`、两 `.exe` PE 头、脚本内容与编码（ASCII/UTF-8 BOM + CRLF）、模板/安装器/卸载器静态契约与 `ca` 命令/安装器信任参数的静态契约，**不等同于 Windows 实机通过**；当前 Go 两二进制 Windows 包的实机安装、CA 信任、接入与跨节点取数、Windows 证书存储、`certutil`、交互提示与 `ca` 命令原生行为需按本清单逐项复验（2026-12-30 三设备验收针对的是 Node 内置运行时包）。
- Windows 不提供 POSIX 权限位；秘密文件保护依赖目录 ACL 与运行账户隔离；`certutil -user` 只影响当前用户根存储，管理员可用 `certutil -addstore Root` 写入本机存储。
- Windows 交付包含两个 Go `.exe`（`feedstock-connector.exe`、`feedstock-connector-agent.exe`）、托盘后台应用、实例控制入口、全局 CLI helper/转发脚本与安装/卸载脚本；WinForms 托盘、PowerShell 入口、全局 CLI PATH 生效、指针 `icacls`、安装/更新/卸载与自删除行为、旧 agent 工具残留清理、本地 `/mcp`（5 工具/工作根）、`mcp config`、agent CLI `guide`/`validate`/`ingest`/`download`、`ca download`/`ca trust` 与系统信任（CurrentUser/LocalMachine 根）必须在真实 Windows 上按本清单验收。Linux 自动化只做静态检查，不宣称 Windows 已通过。
- 旧 Node 安装同目录升级后，`data/` 保留、旧 Node 进程停止、旧运行时/`dist/`/helper 清理；若旧环境仍有运行中的旧托盘或服务，先在旧控制入口 `stop` 或由安装器按归属停止。
- 不提供 Windows Service 注册、自动续期、CRL/OCSP；托盘应用需要用户登录会话运行，无人登录的服务器场景的服务化仍由部署方自行托管。
- 多个实例共享固定名快捷方式与卸载注册项：安装会覆盖为本安装，卸载按归属核对避免误删；多个实例同时存在时 Windows 设置只显示最后安装的实例。
- Windows 连接器的 `public_fetch_origin`、`external_ip`、`extra_sans` 与证书 SAN 需与实际访问地址一致；自动连接器域名需在客户端 hosts/DNS 可解析，域名访问中心时同样需要 hosts；同机/跨设备限制见 [docs/connector-setup.md](connector-setup.md) 第 10 节与 [ADR 0011](adr/0011-deployment-ca-and-connector-enrollment.md) 第 4 节。

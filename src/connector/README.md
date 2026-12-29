# feedstock-connector

feedstock 连接器：数据源一侧的数据平面组件（TypeScript/Node，**零运行时 npm 依赖**）。
它在 HTTPS 端口上提供本机项目接入、浏览器下载与一次性 ticket 取数，并在独立的明文 HTTP 回环端口 `127.0.0.1:<mcp_listen_port>` 上提供本地 MCP（`POST /mcp`，仅 loopback、Host 白名单、连接器 PAT、无需 CA、检索/项目详情/访问申请三工具）；提供宿主机 agent 工具 `feedstock-connector-download`、`feedstock-connector-ingest` 与 `mcp config`（统一入口 `feedstock-connector` 的 `download`/`ingest` 委托同一实现），本地保存内容寻址原文与不可变快照清单，
并每 15 秒向中心上报心跳。`setup` 子命令在终端完成连接器身份、PAT、TLS 证书、CA 信任与监听/存储配置。

完整实现与协议说明见仓库 `docs/connector.md`，终端配置（setup）说明见 `docs/connector-setup.md`；安装与全局 CLI 说明见 `docs/connector.md` 第 6–7 节（打包产物内位于 `docs/`）。

## 交付包

| 平台 | 产物 | 内置运行时 | 入口 |
| --- | --- | --- | --- |
| Linux x64 独立包 | `feedstock-connector-<release-version>-linux-x64.tar.gz` | 官方 Node LTS `v22.22.2`（`runtime/bin/node`） | 顶层 `install-connector.sh`；包内 `bin/feedstock-connector`；安装后 `feedstock-connector` 全局 CLI / `<安装目录>/connector.sh` |
| Linux 容器离线包 | `feedstock-connector-<release-version>-linux-<arch>.tar.gz` | 预构建连接器镜像（`images/connector.tar`） | 顶层 `install-connector.sh`；安装后 `feedstock-connector` 全局 CLI / `<安装目录>/connector.sh` |
| Windows x64 | `feedstock-connector-<release-version>-windows-x64.zip` | 官方 Node LTS `v22.22.2`（`runtime/node.exe`） | 包根 `feedstock-connector.cmd`/`.ps1`；`install-connector-windows.cmd`；安装后 `feedstock-connector` 全局 CLI / `<InstallDir>\connector.cmd` |

各包都自带 Node 运行时或容器镜像，**目标机不需要安装 Node 或 npm**；不包含 `node_modules`、测试、TypeScript 源码、秘密文件或构建机路径。
运行时压缩包从官方源（或配置的镜像）下载，按官方 `SHASUMS256.txt` 校验 SHA-256 后缓存；`BUILD-INFO.json` 记录应用版本/发布版本/项目版本、运行时版本/哈希、构建 commit、平台与包内全部文件哈希。

### 包内容

```text
# Linux 独立包：feedstock-connector-<release-version>-linux-x64/
install-connector.sh             顶层安装/升级入口（首次 setup、升级保留 data/、卸载引导）
connector-control.sh             实例控制入口模板（安装为 <安装目录>/connector.sh）
connector-cli.sh                 全局 CLI 模板（安装为 feedstock-connector）
connector-cli-install.sh         全局 CLI 安装辅助（冲突/PATH/指针）
connector-ca-trust.sh            部署 CA 系统信任辅助库（宿主侧 ca 命令/安装器信任流程使用）
bin/feedstock-connector          包内 wrapper（setup / serve / ingest / --help / --version）
runtime/bin/node                 内置官方 Linux x64 Node 运行时
runtime/LICENSE                  Node 运行时许可证
dist/                            编译后的连接器代码（server.js / cli.js / instance.js 等）
docs/connector.md                实现与协议说明（参考副本）
docs/connector-setup.md          终端 setup 说明（参考副本）
config.example.json              示例配置（手工配置用；setup 会生成实际配置）
README.md                        本文件
BUILD-INFO.json                  构建信息与文件哈希

# Windows：feedstock-connector-<release-version>-windows-x64/
feedstock-connector.cmd/.ps1     包内应用入口（setup / serve / ingest；转发全部参数与退出码）
connector.cmd/.ps1               实例控制入口模板（安装为 <InstallDir>\connector.cmd/.ps1）
feedstock-connector-cli.cmd/.ps1 全局 CLI 模板（安装为 <cli-dir>\feedstock-connector.cmd 与配套 feedstock-connector-cli.ps1）
feedstock-connector-tray.cmd/.ps1 托盘应用与启动入口
install-connector-windows.cmd/.ps1 安装/更新入口与脚本（全局 CLI、指针、PATH、升级、可选 setup/自启）
uninstall-connector-windows.cmd/.ps1 卸载入口与脚本（确认/-Yes/-PurgeData、归属核对、CLI/PATH/指针清理）
bin/feedstock-connector.cjs      .cmd/.ps1 共用的分发脚本（serve → server.js；其余 → cli.js）
runtime/node.exe                 内置官方 Windows x64 Node 运行时
runtime/LICENSE                  Node 运行时许可证
dist/                            编译后的连接器代码（与 Linux 包一致）
docs/connector.md
docs/connector-setup.md
config.example.json
README.md
BUILD-INFO.json
```

- 两个平台的包均**不含 `skills/`**；Agent 数据治理 SKILL 以独立包交付（`tmp/skill-packages/feedstock-data-governance-<release-version>.zip`），连接器操作只通过 agent 接入/下载工具进行。
- `docs/` 是仓库文档的参考副本；其中的跨文档相对链接指向仓库内其他文档，包内未全部附带。`setup --help`/`ingest --help`/`serve --help` 与 `config.example.json` 是最直接的包内参考。
- `.cmd` 为 ASCII + CRLF；含中文的 `.ps1` 为 UTF-8 BOM + CRLF。

## 快速开始（Linux 独立包）

```sh
tar -xzf feedstock-connector-<release-version>-linux-x64.tar.gz
cd feedstock-connector-<release-version>-linux-x64
bash install-connector.sh --help        # 查看安装选项与示例
bash install-connector.sh               # 交互式：确认安装目录/端口 → setup → 启动后台服务
```

安装器会生成 `<安装目录>/{app,data,connector.sh,install.env}`，安装全局 CLI `feedstock-connector`（root `/usr/local/bin`，普通用户 `~/.local/bin`，可用 `--cli-dir` 覆盖）并写入当前实例指针。之后在任意目录：

```sh
feedstock-connector status
feedstock-connector status --json
feedstock-connector start
feedstock-connector-ingest --request ./ingest-request.json
feedstock-connector-download --project-id <uuid> --file-id <uuid> --out ./report.md
feedstock-connector mcp config --json      # 本地 MCP 配置（含敏感 PAT；勿写入日志/仓库）
feedstock-connector logs --lines 100
feedstock-connector uninstall --yes       # 默认保留 data/；--purge-data --yes 一并删除数据
```

- 自动化安装：`bash install-connector.sh --non-interactive --install-dir "$HOME/.local/share/feedstock-connector" --port 9044 --mcp-port 9045 -- --non-interactive --center-url ... --ca-fingerprint ... --pat-file ...`；`--` 之后参数透传给 `setup`。
- 升级：解压新包后对原安装目录重跑 `install-connector.sh`；保留 `data/`、连接器身份、PAT、证书与原文存储。`--reconfigure` 停服后重跑 `setup`；变更端口需同时 `--reconfigure`。不注册 systemd（后台 pid 位于 `.run/connector.pid`，日志位于 `logs/`）。
- 全局 CLI 冲突：目标位置存在非本项目同名文件时，交互询问（默认取消），非交互拒绝并提示 `--cli-dir` 或 `--force-cli`；不静默覆盖。不在 PATH 时只打印配置命令，不修改 profile。
- Linux 容器离线包：顶层 `install-connector.sh` 加载包内镜像并运行容器，其余安装/全局 CLI/卸载语义相同；部署 CA 系统信任由安装器/控制入口在宿主侧处理（容器内不安装）；详见仓库 `docs/connector-container.md` 与 `docs/connector-setup.md` 第 5.4–5.5 节。

### 包内直接运行（手工/排障）

未使用安装器时，也可用包内 `bin/feedstock-connector` 直接配置和运行（`setup` 写出 `connector.json`（0600，不含 PAT）、`secrets/pat.txt`、`secrets/ca.crt`、`secrets/tls.crt`、`secrets/tls.key` 与 `storage/`）：

```sh
./bin/feedstock-connector --help                 # 列出 setup / serve / ingest
./bin/feedstock-connector setup --install-dir /etc/feedstock/connector
./bin/feedstock-connector setup --non-interactive \
  --install-dir "/etc/feedstock/connector" \
  --center-url https://center.example.internal:9043 \
  --ca-fingerprint <64位小写hex> \
  --username alice --password-file /run/secrets/center-password \
  --listen-host 0.0.0.0 --listen-port 9044 --mcp-port 9045 \
  --external-ip 192.168.1.20 \
  --public-fetch-origin https://connector.example.internal:9044 \
  --extra-san dns:connector.example.internal
./bin/feedstock-connector serve --config "/etc/feedstock/connector/connector.json"
./bin/feedstock-connector ingest \
  --config "/etc/feedstock/connector/connector.json" \
  --request request.json \
  --pat-file "/etc/feedstock/connector/secrets/pat.txt"
```

- 包内 CLI 的 `serve` 与 `ingest` 使用 `--config`/`--pat-file`，属于未安装/手工排障入口；agent 接入使用 `feedstock-connector-ingest --request`（配置与 PAT 由工具自己读取），运维管理使用全局 CLI `feedstock-connector`。
- `--request -` 从 stdin 读取；PAT 优先级 `--pat` > `--pat-file` > `FEEDSTOCK_PAT` > `FEEDSTOCK_PAT_FILE`。成功时 stdout 输出 ingest-result JSON（退出码 0）；请求/API/网络错误退出码 1；用法或配置错误退出码 2。
- `setup` 不启动服务；CA 指纹核对、系统信任、已有证书/组织 CA、所有权约束与续期见 `docs/connector-setup.md`。
- 取数由中心签发一次性 ticket 后，调用方直连 `POST <public_fetch_origin>/v1/files/content?file_id=<uuid>`，请求头 `Authorization: Bearer <ticket>`；固定路径由连接器发布版本定义、不进入配置；连接器先向中心核销再流式返回完整文件。宿主机下载由 agent 工具 `feedstock-connector-download` 完成（校验 SHA-256 并原子写入 `--out` 目标；统一入口 `feedstock-connector download` 委托同一实现）；本地 MCP 不提供下载工具。
- 本地 MCP 与 `feedstock-connector-download`/`feedstock-connector-ingest` 使用 `data/secrets/pat.txt` 中的连接器 PAT；`feedstock-connector mcp config [--client|--json]` 离线输出本地 MCP 配置（HTTP 回环 URL、PAT、数据目录、下载命令与 `mcpServers` 片段，含敏感 PAT；`--json` 的 CA 字段供 CLI HTTPS 与手动 CA 信任，不用于 MCP）；MCP 端口取 `connector.json` 的 `mcp_listen_port`，默认 `listen_port + 1`（Linux 9045，Windows 9046）。
- `local_disk_path` 位于连接器主机；容器形态由 `feedstock-connector-ingest` 把宿主普通可读文件复制到 `<data>/.ingest-tmp/<任务ID>/` 并改写临时请求后经 serve 本地 API 提交（不挂载宿主源文件；相对路径按当前工作目录解析，`/data` 或 `/data/...` 保持原样；该写入由调用方沙箱授权）；独立包/Windows 直接读取宿主路径。控制入口的 `ingest` 保留供运维直接使用。

## 快速开始（Windows）

在 PowerShell 中解压（目标路径可含空格）：

```powershell
Expand-Archive .\feedstock-connector-<release-version>-windows-x64.zip -DestinationPath "C:\Users\<user>\feedstock-connector-pkg"
Set-Location "C:\Users\<user>\feedstock-connector-pkg\feedstock-connector-<release-version>-windows-x64"
.\feedstock-connector.cmd --help            # 包内应用入口：setup / serve / ingest
.\install-connector-windows.cmd             # 安装到 %LOCALAPPDATA%\feedstock-connector（-InstallDir 可指定）
# 重新打开终端后：
feedstock-connector status
feedstock-connector start                    # 启动托盘与连接器
feedstock-connector-ingest --request "C:\data\ingest-request.json"
feedstock-connector uninstall                # 交互确认；是否清除数据默认否
```

- 安装选项：`-InstallDir`、`-CliDir`、`-ForceCli`、`-AutoStart`/`-NoAutoStart`、`-Start`、`-Reconfigure`、`-SetupArgs`。安装器生成 `<InstallDir>\connector.cmd`/`.ps1`，安装全局 CLI 到用户 PATH 目录（优先 `%LOCALAPPDATA%\Microsoft\WindowsApps`；回退 `<InstallDir>\bin` 并追加 HKCU `Path` 并提示重开终端）并写入当前实例指针 `%LOCALAPPDATA%\feedstock-connector\current`（当前用户 ACL）。升级未传 `-CliDir` 且旧 CLI 位置存在、为本项目 marker CLI 时沿用原位置；显式 `-CliDir` 以新值为准。
- 卸载：`feedstock-connector uninstall [--purge-data] [--yes]` 或 `uninstall-connector-windows.cmd [-PurgeData] [-Yes]`；默认保留 `data\`；交互模式会询问是否清除数据（默认否）；`-PurgeData` 配合 `-Yes` 非交互删除，`-Yes` 跳过确认；按归属清理本项目全局 CLI、配套 ps1、agent 工具、PATH 项、快捷方式与卸载注册项；仅当前指针指向本安装时清理全局 CLI 与指针，指针缺失/无效/指向其他安装时保留并提示，不误删其他实例。
- 包内直接运行：包根 `.\feedstock-connector.cmd setup` / `serve --config ...` / `ingest --config ...`；Windows 默认 HTTPS 端口 `9045`、MCP HTTP 回环端口 `9046`（安装器 `-McpPort` 可覆盖），`--ca-source system` 或 `--install-system-ca` 可把部署 CA 安装到当前用户受信任根（`certutil -user -addstore Root`）。PowerShell 执行策略阻止 `.ps1` 时改用 `.cmd` 或 `powershell -ExecutionPolicy Bypass -File ...`。
- 托盘应用：使用品牌图标 `feedstock-connector.ico`；开始菜单快捷方式或 `app\feedstock-connector-tray.cmd` 启动，`-Start` 安装后立即启动，交互安装/更新结束显示完成消息框，未启动托盘时可点“立即启动”（`-NoPrompt` 抑制，升级时恢复原运行托盘），`-AutoStart`/`-NoAutoStart` 或托盘菜单 `Start with Windows`/“随 Windows 启动”管理开机自启；`Status` 弹出可见状态信息，`Copy MCP server info` 将本地 MCP 配置复制到剪贴板；托盘菜单操作项随 Windows 显示语言切换中文/英文。`connector.cmd start/stop/restart` 复用托盘与进程管理。安装器 `-Status` 可只读查看当前安装/配置摘要，交互式重装也会在端口提示前显示该摘要。设计见仓库 `docs/design/windows-connector-tray.md`，实机验收见 `docs/windows-connector-acceptance.md`。

## 全局 CLI 与实例控制入口

- 安装后的全局 CLI `feedstock-connector` 提供：`status [--json]`、`info [--json]`、`setup [setup 参数...]`、`start`、`stop`、`restart`、`ingest --request <文件> [参数...]`（委托 `feedstock-connector-ingest`）、`download --project-id <uuid> --file-id <uuid> --out <路径> [--force] [--json]`（委托 `feedstock-connector-download`）、`mcp config [--json]`、`logs [--lines N] [-f]`、`use <安装目录>`、`uninstall [--purge-data] [--yes]`、`help [命令]`、`--version`。
- 实例选择顺序：`--home` > `FEEDSTOCK_CONNECTOR_HOME` > 当前实例指针 > 默认安装目录；`--home`/环境变量只临时选择实例，不改指针。Linux 指针位于 `${XDG_CONFIG_HOME:-$HOME/.config}/feedstock-connector/current`（目录 0700、文件 0600），Windows 位于 `%LOCALAPPDATA%\feedstock-connector\current`。
- 实例控制入口 `<安装目录>/connector.sh`（Windows `<InstallDir>\connector.cmd`）支持 `status`/`info`/`start`/`stop`/`restart`/`logs`/`setup`/`ingest`/`download`/`mcp config`/`uninstall`/`help`；`start`/`stop`/`restart` 不删除 `data/`。`--json` 支持 `status`/`info`/`download`/`mcp config`（`mcp` 仅 `config`）。
- `status --json` 固定 8 字段：`install_kind`、`install_dir`、`config_path`、`pat_file`、`center_url`、`process_state`、`online`、`control_entry`；`online` 为 `true | false | "unknown"`；`info --json` 额外含 `install_format` 与 `source_version`（发布版本）。输出不含 PAT、连接器凭据、私钥或证书内容。完整语义见仓库 `docs/connector.md` 第 6 节。

## BUILD-INFO.json

每个包根目录的 `BUILD-INFO.json` 记录（不含任何秘密或构建机绝对路径）：

- `package` / `version`（应用版本）/ `release_version` / `project_version` / `platform` / `arch` / `entrypoint`；
- `node_version`、`node_binary`（包内相对路径）；
- `runtime`：`name`、`version`、`source`（官方下载 URL）、`archive`、`archive_sha256`、`binary`、`binary_sha256`；
- `commit`（完整 commit）与 `commit_short`、`built_at`；
- `files`：除 `BUILD-INFO.json` 本身外，包内每个文件到其 SHA-256 的映射。

可据此核对包内文件与内置运行时是否被改动。

## 从源码构建与验证

```sh
cd src/connector
npm install          # 仅开发依赖：typescript、@types/node、tsx
npm test             # 构建 + 全部连接器测试（本地 fake HTTPS 中心 + 临时存储，不依赖真实中心）
npm run build        # tsc -> dist/
npm run package      # 构建 + 下载/校验运行时 + 打包 Linux tar.gz 与 Windows zip + 完整校验
npm run package -- --platform windows   # 只构建/校验 Windows zip（linux 同理）
npm run verify-package   # 重新校验 dist-package/ 下最新的 Linux/Windows 产物
```

- `npm run package` 默认构建 `all`（Linux + Windows）；`--platform linux` / `--platform windows` 只构建并校验一个平台。运行时默认内置官方 Node LTS `22.22.2`；可用 `FEEDSTOCK_NODE_VERSION` 覆盖。运行时压缩包缓存在 `src/connector/tmp/node-runtime-cache/`，每次构建都会重新核对 SHA-256；不匹配会丢弃并重下。网络不可用且缓存不完整时打包明确失败并非零退出，不会静默省略所请求的平台包。镜像源按 `FEEDSTOCK_NODE_MIRROR` / `NODE_DIST_MIRROR`（逗号分隔）→ nodejs.org → npmmirror → TUNA 顺序尝试。
- `scripts/package.mjs` 依赖 `git`（记录 commit，缺失时记为 `unknown`）；Linux 目标需要 `tar`，Windows 目标需要 `python3`（创建/检查 zip）。
- 校验脚本 `scripts/verify-package.ts`：Linux 包执行完整校验（`--help`/`--version`/`setup --help`、顶层安装器/控制入口/全局 CLI 模板、独立包安装器全生命周期：布局/`install.env`/全局 CLI/指针/`status`/`info`/启停/升级保留数据/卸载、非交互 `setup`、`serve`/心跳/`ingest`/ticket 核销与取数、停止与日志脱敏、包内无 `skills/`）；Windows 包检查归档结构、运行时/文件哈希、官方校验和链、脚本内容与编码、launcher 转发；Windows 原生执行在 Linux 上明确标记为跳过，不计为通过。`download`/`mcp config` 与本地 HTTP `/mcp` 由 `src/connector/test/mcp*.test.ts`、`download.test.ts` 与 `tests/connector/test-*.sh` 及部署实栈覆盖，`verify-package` 不单独调用它们。
- 仓库根 `bash scripts/package-connector.sh` 会把产物复制到 `tmp/connector-package/` 并写入验证摘要；`--platform <all|linux|windows>` 选择平台（默认 `all`），`--smoke` 额外对既有开发栈执行一次真实接入（需要 Linux 包），`--no-build` 复用 `dist-package/` 已有目标平台产物并重新校验。默认在 `tmp/connector-package/` 已有与当前 HEAD/相关路径一致的包时跳过构建；`--rebuild` 强制重建。
- 测试位于 `src/connector/test/`，仓库根 `tests/connector/` 覆盖全局 CLI、实例控制入口、安装器与 SKILL 包；说明见仓库 `tests/connector/README.md`。测试不进入交付包。

## 平台与验证状态

- **Linux x64**：构建、打包、解压、`setup`（非交互，对 fake 中心）、`serve`、心跳、`ingest`、ticket 取数、停止与日志脱敏、独立包安装/升级/卸载、全局 CLI/指针、容器 `ingest`/`download` 任务临时目录与 `mcp config`、本地 HTTP MCP `/mcp`（默认 `127.0.0.1:9045`）已由打包验证、`src/connector/test/mcp*.test.ts`/`download.test.ts`、`tests/connector/test-*.sh` 与部署实栈覆盖。
- **Windows x64**：交付 zip 包含官方 `node.exe`、包内应用入口、实例控制入口、全局 CLI 模板、托盘应用与安装/卸载脚本；自动化检查归档结构、运行时/文件哈希、官方校验和链、脚本结构与编码，并用宿主 Node 验证 launcher 的参数转发与退出码。真实 Windows 上的 `.cmd`/`.ps1` 执行、WinForms 托盘、安装/更新/卸载、全局 CLI PATH 生效、指针 ACL、启动项、证书存储、交互式 `setup` 以及本地 HTTP `/mcp`（默认 `127.0.0.1:9046`）、`mcp config`、`download` 需按人工验收清单在 Windows 机器上完成，Linux 自动化不宣称其已通过。
- 服务化：不提供 systemd/Windows Service 注册；Linux 独立包/容器由实例控制入口后台运行；Windows 通过 per-user 托盘应用后台运行，需用户登录会话；无人登录的服务化由部署方自行托管。
- 代码签名、自动更新、自动续期、macOS 包不在当前交付范围；证书续期通过重新运行 `setup` 完成。

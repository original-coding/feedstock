# feedstock-connector

feedstock 连接器：数据源一侧的数据平面组件（TypeScript/Node，**零运行时 npm 依赖**）。
它在单个 HTTPS 端口上提供本机项目接入与一次性 ticket 取数，本地保存内容寻址原文与不可变快照清单，
并每 15 秒向中心上报心跳。`setup` 子命令在终端完成连接器身份、PAT、TLS 证书、CA 信任与监听/存储配置。

完整实现与协议说明见仓库 `docs/connector.md`，终端配置（setup）说明见 `docs/connector-setup.md`（打包产物内位于 `docs/`）。

## 交付包

| 平台 | 产物 | 内置运行时 | 入口 |
| --- | --- | --- | --- |
| Linux x64 | `feedstock-connector-<version>-linux-x64.tar.gz` | 官方 Node LTS `v22.22.2`（`runtime/bin/node`） | `bin/feedstock-connector` |
| Windows x64 | `feedstock-connector-<version>-windows-x64.zip` | 官方 Node LTS `v22.22.2`（`runtime/node.exe`） | `feedstock-connector.cmd` / `feedstock-connector.ps1` |

两个包都自带 Node 运行时，**目标机不需要安装 Node 或 npm**；不包含 `node_modules`、测试、TypeScript 源码、秘密文件或构建机路径。
运行时压缩包从官方源（或配置的镜像）下载，按官方 `SHASUMS256.txt` 校验 SHA-256 后缓存；`BUILD-INFO.json` 记录运行时版本/哈希、构建 commit、平台与包内全部文件哈希。

### 包内容

```text
# Linux：feedstock-connector-<version>-linux-x64/
bin/feedstock-connector          入口 wrapper（setup / serve / ingest / --help / --version）
runtime/bin/node                 内置官方 Linux x64 Node 运行时
runtime/LICENSE                  Node 运行时许可证
dist/                            编译后的连接器代码（server.js / cli.js 等）
skills/                          Agent SKILL（feedstock-data-governance、feedstock-retrieval）
docs/connector.md                实现与协议说明（参考副本）
docs/connector-setup.md          终端 setup 说明（参考副本）
config.example.json              示例配置（手工配置用；setup 会生成实际配置）
README.md                        本文件
BUILD-INFO.json                  构建信息与文件哈希

# Windows：feedstock-connector-<version>-windows-x64/
feedstock-connector.cmd          入口（cmd.exe；转发全部参数与退出码）
feedstock-connector.ps1          入口（PowerShell；转发全部参数与退出码）
feedstock-connector-tray.cmd     托盘应用启动入口
feedstock-connector-tray.ps1     托盘后台应用（启动/停止/重启/状态）
install-connector-windows.cmd    安装/更新入口
install-connector-windows.ps1    安装/更新脚本（复制 app、保留 data、可选 setup/自启）
uninstall-connector-windows.cmd  卸载入口
uninstall-connector-windows.ps1  卸载脚本（停止进程、移除快捷方式/注册项；默认保留 data）
bin/feedstock-connector.cjs      .cmd/.ps1 共用的分发脚本（serve → server.js；其余 → cli.js）
runtime/node.exe                 内置官方 Windows x64 Node 运行时
runtime/LICENSE                  Node 运行时许可证
dist/                            编译后的连接器代码（与 Linux 包一致）
skills/                          Agent SKILL（与 Linux 包一致）
docs/connector.md
docs/connector-setup.md
config.example.json
README.md
BUILD-INFO.json
```

`docs/` 是仓库文档的参考副本；其中的跨文档相对链接指向仓库内其他文档，包内未全部附带。
`setup --help`/`ingest --help`/`serve --help` 与 `config.example.json` 是最直接的包内参考。

## 快速开始（Linux）

1. 解压：

   ```sh
   tar -xzf feedstock-connector-0.1.0-linux-x64.tar.gz
   cd feedstock-connector-0.1.0-linux-x64
   ./bin/feedstock-connector --help        # 列出 setup / serve / ingest
   ./bin/feedstock-connector --version
   ```

2. 用 `setup` 生成 `connector.json`、PAT 与 TLS 文件（交互式；不启动服务）：

   ```sh
   ./bin/feedstock-connector setup --install-dir /etc/feedstock/connector
   ```

   非交互/自动化示例（`setup --help` 列出全部选项；密码只从文件/stdin 读取）：

   ```sh
   ./bin/feedstock-connector setup --non-interactive \
     --install-dir "/etc/feedstock/connector" \
     --center-url https://center.example.internal:9043 \
     --ca-fingerprint <64位小写hex> \
     --username alice --password-file /run/secrets/center-password \
     --listen-host 0.0.0.0 --listen-port 9044 \
     --public-fetch-url https://connector.example.internal:9044/v1/files/content
   ```

   Windows 生产默认监听端口为 `9045`，Linux 容器默认 `9044`（以上示例为 Linux 路径与端口）；其余 `setup` 行为相同。
   setup 写入 `connector.json`（0600，不含 PAT）、`secrets/pat.txt`、`secrets/ca.crt`、`secrets/tls.crt`、`secrets/tls.key` 与 `storage/`，并把包内 `skills/` 安装到 `<install-dir>/skills/`（配置跟随安装目录）；
   CA 指纹核对、系统信任、已有证书/组织 CA、所有权约束与续期见 `docs/connector-setup.md`。

3. 启动服务（前台；单端口 HTTPS，接入 + 取数）：

   ```sh
   ./bin/feedstock-connector serve --config "/etc/feedstock/connector/connector.json"
   ```

   也可直接 `./runtime/bin/node ./dist/server.js --config ...`。日志为 stdout 上的 JSON lines，不记录凭据、PAT、ticket、请求体或文件内容。

4. 在本机接入项目（默认使用 setup 生成的 PAT 文件，避免 PAT 进入命令行/环境）：

   ```sh
   ./bin/feedstock-connector ingest \
     --config "/etc/feedstock/connector/connector.json" \
     --request request.json \
     --pat-file "/etc/feedstock/connector/secrets/pat.txt"
   ```

   `--request -` 从 stdin 读取；PAT 优先级 `--pat` > `--pat-file` > `FEEDSTOCK_PAT` > `FEEDSTOCK_PAT_FILE`。
   成功时 stdout 输出 ingest-result JSON（退出码 0）；请求/API/网络错误退出码 1；用法或配置错误退出码 2。

5. 取数由中心签发一次性 ticket 后，调用方直连 `POST <public_fetch_url>?file_id=<uuid>`，
   请求头 `Authorization: Bearer <ticket>`；连接器先向中心核销再流式返回完整文件。CLI 不提供取数功能。

## 快速开始（Windows）

在 PowerShell 中解压（目标路径可含空格）：

```powershell
Expand-Archive .\feedstock-connector-0.1.0-windows-x64.zip -DestinationPath "C:\Program Files\feedstock"
Set-Location "C:\Program Files\feedstock\feedstock-connector-0.1.0-windows-x64"
.\feedstock-connector.cmd --help          # 列出 setup / serve / ingest
.\feedstock-connector.cmd --version
.\feedstock-connector.cmd setup --help
```

- 交互式配置：`.\feedstock-connector.cmd setup`（或 `.\feedstock-connector.ps1 setup`）。产物布局与 Linux 相同，
  默认写在当前目录或 `--install-dir` 指定的目录；Windows 下可用 `--ca-source system` 或 `--install-system-ca`
  把部署 CA 安装到当前用户受信任根（`certutil -user -addstore Root`），也可用 `--ca-file`。
- 启动与接入（参数中含空格的路径用双引号；入口按原样转发参数与退出码）：

  ```powershell
  .\feedstock-connector.cmd serve --config "C:\ProgramData\feedstock connector\connector.json"

  .\feedstock-connector.cmd ingest `
    --config "C:\ProgramData\feedstock connector\connector.json" `
    --request "C:\data\request.json" `
    --pat-file "C:\ProgramData\feedstock connector\secrets\pat.txt"
  ```

- PowerShell 入口等价：`.\feedstock-connector.ps1 serve --config "..."`。若执行策略阻止 `.ps1`，
  使用 `.cmd`，或 `powershell -ExecutionPolicy Bypass -File .\feedstock-connector.ps1 ...`。
- `--help` 由包入口打印（列出 setup/serve/ingest）；`<command> --help` 转发给对应命令（`serve --help` 显示服务入口用法）。
- 退出码与 Linux 一致：`0` 成功、`1` 运行/中心/签发错误、`2` 用法或配置错误。按 `Ctrl+C` 停止 `serve` 时由服务完成优雅退出。
- 托盘后台运行：解压后执行 `install-connector-windows.cmd`（默认安装到 `%LOCALAPPDATA%\feedstock-connector`），安装脚本首次会运行 `setup`，默认不自动启动托盘，用户从开始菜单快捷方式或 `app\feedstock-connector-tray.cmd` 启动（`-Start` 可安装后立即启动）；升级时对原安装目录重跑安装脚本，`<安装目录>\data` 中的配置、PAT、证书与原文存储保留。安装后可在 Windows“应用和功能”或开始菜单卸载项卸载；默认保留 `data`，加 `-PurgeData` 同时删除数据目录。托盘菜单提供状态、日志、数据目录、重启、开机自启动开关与退出。设计见仓库 `docs/design/windows-connector-tray.md`，实机验收见 `docs/windows-connector-acceptance.md`。

## BUILD-INFO.json

每个包根目录的 `BUILD-INFO.json` 记录（不含任何秘密或构建机绝对路径）：

- `package` / `version` / `platform` / `arch` / `entrypoint`；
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
npm run verify-package   # 重新校验 dist-package/ 下最新的 Linux/Windows 产物
```

- `npm run package` 默认内置官方 Node LTS `22.22.2`；可用 `FEEDSTOCK_NODE_VERSION` 覆盖。
  运行时压缩包缓存在 `src/connector/tmp/node-runtime-cache/`，每次构建都会重新核对 SHA-256；不匹配会丢弃并重下。
  网络不可用且缓存不完整时打包明确失败并非零退出，不会省略 Windows 包。
  镜像源按 `FEEDSTOCK_NODE_MIRROR` / `NODE_DIST_MIRROR`（逗号分隔）→ nodejs.org → npmmirror → TUNA 顺序尝试。
- `scripts/package.mjs` 依赖 `tar`、`python3`（创建/检查 Windows zip）与 `git`（记录 commit，缺失时记为 `unknown`）。
- 校验脚本 `scripts/verify-package.ts`：Linux 包执行完整解压冒烟（`--help`/`--version`/`setup --help`、非交互 `setup`、
  用生成的配置 `serve`、心跳、包内 CLI `ingest`、ticket 核销与取数、停止、日志脱敏）；Windows 包检查归档结构、
  运行时/文件哈希、官方校验和链、入口脚本与 launcher 转发；Windows 原生执行（`.cmd`/`.ps1`/`node.exe`/证书存储）
  在 Linux 上明确标记为跳过，不计为通过。
- 仓库根 `bash scripts/package-connector.sh` 会把两个产物复制到 `tmp/connector-package/` 并写入验证摘要；
  `--smoke` 额外对既有开发栈执行一次真实接入；`--no-build` 复用 `dist-package/` 已有产物并重新校验。
- 测试位于 `src/connector/test/`，说明见仓库 `tests/connector/README.md`；测试不进入交付包。

## 平台与验证状态

- **Linux x64**：构建、解压、`setup`（非交互，对 fake 中心）、`serve`、心跳、`ingest`、ticket 取数、停止与日志脱敏已由打包验证完整执行。
- **Windows x64**：交付 zip 包含官方 `node.exe`、`.cmd`/PowerShell 入口、托盘应用与安装/更新脚本；自动化检查归档结构、运行时/文件哈希、
  官方校验和链、CLI/托盘/安装脚本结构与 CRLF，并用宿主 Node 验证 launcher 的参数转发与退出码。真实 Windows 上的 `.cmd`/`.ps1` 执行、
  WinForms 托盘、安装/更新、启动项、证书存储与交互式 `setup` 需按人工验收清单在 Windows 机器上完成，Linux 自动化不宣称其已通过。
- 服务化：不提供 systemd/Windows Service 注册；Windows 通过 per-user 托盘应用后台运行，需用户登录会话；无人登录的服务化由部署方自行托管。
- 代码签名、自动更新、自动续期、macOS 包不在当前交付范围；证书续期通过重新运行 `setup` 完成。

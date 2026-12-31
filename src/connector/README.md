# feedstock 连接器安装包

本目录是连接器发布包的打包资产来源。发布包只包含两个 Go 二进制、安装/启动引导脚本、最小说明、配置示例与完整性校验文件，不包含源码、测试、构建脚本、实现文档或 Node 运行时。完整文档在仓库的 `docs/connector.md`、`docs/connector-setup.md`、`docs/connector-container.md`、`docs/mcp.md`。

## 交付形态

| 形态 | 归档 | 安装入口 |
| --- | --- | --- |
| Linux 独立包 | `feedstock-connector-<发布版本>-linux-x86_64.tar.gz` | 解压后运行 `bash install-connector.sh` |
| Linux 容器离线包 | `feedstock-connector-<发布版本>-linux-<架构>.tar.gz` | 解压后运行 `bash install-connector.sh`（需要 Docker 与 Compose 插件） |
| Windows 安装包 | `feedstock-connector-<发布版本>-windows-x64.zip` | 解压后运行 `install-connector-windows.cmd` |

每个包都包含 `RELEASE-INFO`（版本、发布版本、项目版本、commit、形态与平台）和 `SHA256SUMS`（包内除自身外全部文件的 SHA-256）。解压后可在包目录内校验：

```bash
sha256sum -c SHA256SUMS
```

两个二进制分工：

- `feedstock-connector`：连接器服务（`serve`）、终端配置（`setup`）、全局 CLI、实例控制入口与 CA 命令；
- `feedstock-connector-agent`：宿主机 agent CLI，提供 `guide`、`validate`、`ingest`、`download`，只通过 `--work-root <数据目录>` 选择当前实例。

`feedstock-connector` 不提供 `ingest`/`download` 子命令；`feedstock-connector-agent` 不接收凭据或配置参数，也不读取当前实例指针或 `install.env`。工作根是实例的数据目录（含 `connector.json` 与 `secrets/pat.txt`）；容器实例使用宿主侧数据目录，agent CLI 会按配置中的 `/data` 视图自动映射并在接入时准备 `.ingest-tmp`。

## 安装与升级

Linux（独立包或容器包，包目录内运行；默认交互确认，自动化请加 `--non-interactive`）：

```bash
bash install-connector.sh --help
bash install-connector.sh --install-dir "$HOME/.local/share/feedstock-connector" --port 9044
bash install-connector.sh --non-interactive --install-dir "$HOME/.local/share/feedstock-connector" -- \
  --center-url https://center.example:9043 --ca-fingerprint <SHA-256> --pat-file "$HOME/pat.txt"
```

Windows（解压后运行）：

```powershell
.\install-connector-windows.cmd
.\install-connector-windows.cmd -InstallDir "$env:LOCALAPPDATA\feedstock-connector" -ListenPort 9045 -McpPort 9046
.\install-connector-windows.cmd -Reconfigure -TrustSystemCa
```

- 首次安装执行 `setup` 写入 `data/connector.json`、`data/secrets/` 与 `data/storage/`，随后启动服务；容器包以非 root 容器运行并只挂载 `<安装目录>/data` 到 `/data`。
- 升级：解压新包后对原安装目录重跑 `install-connector.sh`（Windows 重跑 `install-connector-windows.cmd`）。默认保留 `data/` 与连接器身份、PAT、证书与存储，只替换程序与入口；未加 `--reconfigure`/`-Reconfigure` 时不重新运行 setup。
- 变更监听端口或 MCP 端口需要同时使用 `--reconfigure`/`-Reconfigure`。
- 部署 CA 系统信任由安装器在宿主侧处理；显式跳过请传 `--no-trust-system-ca`/`-NoTrustSystemCa`，需要时随时可运行 `feedstock-connector ca trust`。
- 升级/卸载会清理旧版 agent 工具、旧 `skills` 与 `.download-tmp` 残留，不提供旧命令别名。
- 安装器不打印密码、PAT、连接器凭据、ticket 或私钥。

## 安装后布局

Linux（独立包与容器包共用 `<安装目录>/connector.sh` 控制入口）：

```text
<安装目录>/
  app/bin/                      feedstock-connector、feedstock-connector-agent
  app/docker/connector-compose.yaml   仅容器包
  data/                         connector.json、secrets/、storage/（容器包挂载到 /data）
  connector.sh                  实例控制入口
  install.env                   安装状态（非秘密）
  logs/                         日志（按需创建）
  .run/                         pid（独立包按需创建）
```

容器包另有 `connector.env`（运行期 Compose 变量，0600）与 `install-info.txt`。Windows 安装目录为 `app\bin\*.exe`、`app\feedstock-connector-tray.*`、`connector.cmd/.ps1`、`data\`、`logs\`、`install.env`、`install-info.txt`；全局 CLI 为 `feedstock-connector.cmd` 及其辅助脚本与 `feedstock-connector-cli.exe`，agent CLI 为同目录的 `feedstock-connector-agent.exe`。

全局 CLI 在 Linux 默认安装到 root 的 `/usr/local/bin` 或普通用户的 `$HOME/.local/bin`（`--cli-dir` 覆盖）；Windows 优先用户 PATH 中的可写目录，否则安装到 `<安装目录>\bin` 并追加用户 PATH。当前实例指针位于 Linux `${XDG_CONFIG_HOME:-$HOME/.config}/feedstock-connector/current`、Windows `%LOCALAPPDATA%\feedstock-connector\current`。

## 常用命令

```bash
feedstock-connector status [--json]
feedstock-connector info [--json]
feedstock-connector start | stop | restart
feedstock-connector logs [--lines 100] [-f]
feedstock-connector setup [setup 参数...]
feedstock-connector mcp config [--client | --json]
feedstock-connector ca download [--out <文件>] [--force] [--json]
feedstock-connector ca trust [--yes] [--json]
feedstock-connector use <安装目录>
feedstock-connector uninstall [--purge-data] [--yes]
```

`<安装目录>/connector.sh ...` 提供相同的实例控制命令；直接调用时 `start`/`restart` 支持 `--timeout <秒>`。`--home <安装目录>` 可临时选择其他实例，不修改当前实例指针。

agent CLI（宿主机执行；仅 `--work-root` 选择实例，不接收凭据/配置参数）：

```bash
feedstock-connector-agent --work-root <数据目录> guide
feedstock-connector-agent --work-root <数据目录> validate --request <请求 JSON | ->
feedstock-connector-agent --work-root <数据目录> ingest --request <请求 JSON | ->
feedstock-connector-agent --work-root <数据目录> download --project-id <uuid> --file-id <uuid> --out <文件> [--force] [--json]
```

`guide` 输出唯一一份精简接入指南；`validate` 离线预检，`ingest` 自动预检后提交；`download` 按中心 ticket 直连连接器取数并原子落盘。工作根缺失/不可用时 agent CLI 仅给出通用实例不可用提示，不输出自身凭据或配置路径。

## MCP 配置

本地 MCP 只监听 `127.0.0.1:<mcp_listen_port>`（默认监听端口 + 1），使用 HTTP 回环，不需要 CA。取得可直接粘贴到客户端配置的 JSON：

```bash
feedstock-connector mcp config --client
```

该输出包含连接器 PAT（按设计仅在此命令输出中展示），请勿写入公开日志或分享给他人。MCP 提供 5 个工具：`feedstock_search_projects`（检索）、`feedstock_get_project`（项目详情）、`feedstock_request_access`（访问申请）、`feedstock_get_ingest_guide`（feedstock 数据接入指南）与 `feedstock_get_ingest_work_root`（当前实例工作根）。MCP 不提供下载工具、不返回原文；原文下载使用宿主机 `feedstock-connector-agent` 的 `download` 子命令，并传入 `feedstock_get_ingest_work_root` 返回的工作根。

## 卸载

```bash
feedstock-connector uninstall                     # 交互确认；默认保留 data/
feedstock-connector uninstall --yes               # 非交互确认，仍保留 data/
feedstock-connector uninstall --purge-data --yes  # 同时删除安装目录内的 data/
```

容器形态卸载只停止并移除容器，不删除卷与已加载镜像；Windows 也可运行安装目录内的 `uninstall-connector-windows.cmd`（支持 `-PurgeData`、`-Yes`）。仅当当前实例指针指向本安装时才清理本项目全局 CLI、agent CLI 与指针；指针指向其他安装或缺失/无效时保守保留并提示。数据目录位于安装目录之外时拒绝自动清除。

## 安全提示

- 不修改浏览器独立 NSS 信任库；系统信任仅安装部署 CA 根证书，不读取或上传 CA 私钥。
- 不提供 CA 上传/轮换/私钥管理界面或 API、代码签名或自动更新。
- `data/` 含连接器凭据、PAT、TLS 私钥与本地原文存储，请限制访问权限并纳入备份策略；`data/secrets/` 下文件在 Linux 上为 `0600`。
- 日志与错误只含安全元数据，不记录 PAT、凭据、ticket、原文或本地绝对路径；`mcp config` 的 PAT 输出是唯一设计例外。
- 不提供检索 CLI、数据治理 MCP、项目 ZIP、HTTP Range/断点续传或远程管理命令。

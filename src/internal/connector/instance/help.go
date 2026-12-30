package instance

import "fmt"

func totalHelp(controlMode bool) string {
	title := "feedstock-connector — feedstock 连接器全局 CLI"
	cmdLines := `  status [--json]                     查看当前实例状态（安装信息、进程状态、中心在线状态）
  info [--json]                       查看当前实例基本信息
  setup [setup 参数...]               运行或重新配置当前实例（参数透传给实例控制入口）
  start                               启动当前实例
  stop                                停止当前实例（保留 data/）
  restart                             重启当前实例（保留 data/）
  ingest --request <文件> [参数...]   提交本机接入请求（委托 agent 接入工具）
  download --project-id <uuid> --file-id <uuid> --out <路径> [--force] [--json]
                                      下载已授权文件（委托 agent 下载工具；需要连接器运行中）
  mcp config [--client|--json]        输出本地 MCP 配置（HTTP 回环 URL；--client 可直接粘贴到本机客户端；离线可用）
  ca download [--out <文件>] [--force] [--json]
                                      导出部署 CA 到本机文件（默认当前目录 feedstock-deployment-ca.crt）
  ca trust [--yes] [--json]           检查并安装部署 CA 到系统受信任根证书存储（宿主侧执行；不要求连接器运行）
  logs [--lines N] [-f]               查看当前实例日志
  uninstall [--purge-data] [--yes]    卸载当前实例（交互模式询问是否清除数据，默认保留 data/）
  help [命令]                         显示总帮助或指定命令帮助
  --version                           显示版本
`
	if controlMode {
		title = "feedstock-connector — feedstock 连接器实例控制入口"
		cmdLines = `  status [--json]                     查看实例状态（安装信息、进程状态、中心在线状态）
  info [--json]                       查看实例基本信息
  setup [setup 参数...]               运行或重新配置连接器
  start [--timeout <秒>]              启动连接器（不删除数据）
  stop                                停止连接器（保留 data/）
  restart [--timeout <秒>]            重启连接器（保留 data/）
  ingest --request <文件> [参数...]   提交本机接入请求（委托 agent 接入工具）
  download --project-id <uuid> --file-id <uuid> --out <路径> [--force] [--json]
                                      下载已授权文件（委托 agent 下载工具；需要连接器运行中）
  mcp config [--client|--json]        输出本地 MCP 配置（HTTP 回环 URL；离线可用）
  ca download [--out <文件>] [--force] [--json]
                                      导出部署 CA 到本机文件（宿主侧执行）
  ca trust [--yes] [--json]           检查并安装部署 CA 到系统受信任根存储（宿主侧执行）
  logs [--lines N] [-f]               查看连接器日志
  uninstall [--purge-data] [--yes]    卸载当前实例（默认保留 data/）
  help [命令]                         显示总帮助或指定命令帮助
  --version                           显示版本
`
	}
	return title + `

用法:
  feedstock-connector <命令> [参数...] [全局参数]
  feedstock-connector <命令> --help
  feedstock-connector help [命令]
  feedstock-connector --version

常用示例:
  feedstock-connector status
  feedstock-connector status --json
  feedstock-connector start
  feedstock-connector ingest --request ./ingest-request.json
  feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md
  feedstock-connector mcp config --client
  feedstock-connector mcp config --json
  feedstock-connector ca download --out ./feedstock-deployment-ca.crt
  feedstock-connector ca trust --yes
  feedstock-connector logs --lines 100
  feedstock-connector use /opt/feedstock-connector
  feedstock-connector --home /opt/feedstock-connector status --json
  feedstock-connector uninstall
  feedstock-connector --version

命令:
` + cmdLines + `
实例选择:
  解析顺序: --home > 环境变量 FEEDSTOCK_CONNECTOR_HOME > 当前实例指针 > 默认安装目录
  当前实例指针: ${XDG_CONFIG_HOME:-~/.config}/feedstock-connector/current（Linux；目录 0700、文件 0600、单行绝对路径）
               %LOCALAPPDATA%\feedstock-connector\current（Windows）
  默认安装目录: ~/.local/share/feedstock-connector（Linux）；%LOCALAPPDATA%\feedstock-connector（Windows）
  --home 与 FEEDSTOCK_CONNECTOR_HOME 只临时选择实例，不修改当前实例指针；变更当前实例请用 use。

全局参数:
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针（也可用环境变量 FEEDSTOCK_CONNECTOR_HOME）
  --json              JSON 输出（仅 status、info、download、mcp config、ca 支持；stdout 只输出 JSON）
  -h, --help          显示帮助
  --version           显示版本

说明:
  - 全局 CLI 只负责选择实例与转发命令；download/ingest 委托同目录 agent 工具，其他命令由同一 Go 实现按实例执行，不在此读取配置/PAT 或打印秘密（mcp config 按设计输出 PAT）。
  - download 需要连接器运行中；mcp config 离线输出本地 MCP 配置（HTTP 回环端口，默认 listen_port + 1；含敏感 PAT，勿写入日志或仓库）。
  - ca download/trust 在宿主侧执行（容器/独立包均可用，不要求连接器运行）：优先实例 <data>/secrets/ca.crt，缺失时从中心获取；ca trust 已信任不提示，未信任交互确认（默认是）或 --yes。
  - 安装目录须含 install.env（INSTALL_FORMAT=1、合法 INSTALL_KIND）与实例控制入口（Linux connector.sh、Windows connector.cmd）。
  - 退出码: 帮助/版本为 0；未知命令、非法参数或实例校验失败为 2；命令退出码由具体实现透传。
  - 直接运行 ` + "`feedstock-connector serve --config <path>`" + ` 可前台启动服务（容器入口/手工排障）。
`
}

func commandHelp(cmd string) string {
	switch cmd {
	case "status":
		return `用法: feedstock-connector status [--json] [--home <安装目录>]

查看当前实例的安装信息、本地进程状态与中心在线状态。

选项:
  --json    以 JSON 输出（stdout 只输出 JSON；字段固定且不含秘密）:
            install_kind, install_dir, config_path, pat_file, center_url,
            process_state, online, control_entry
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector status
  feedstock-connector status --json
  feedstock-connector --home /opt/feedstock-connector status --json

说明:
  - process_state 为 running|stopped|unknown；online 为 true|false|"unknown"。
  - 输出不包含 PAT、连接器凭据、私钥或证书内容。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
`
	case "info":
		return `用法: feedstock-connector info [--json] [--home <安装目录>]

查看当前实例的基本信息（安装类型、安装目录、配置/PAT 路径、中心地址、本地 MCP 地址与版本等）。

选项:
  --json    以 JSON 输出（stdout 只输出 JSON；不含秘密）:
            install_format, install_kind, install_dir, config_path, pat_file,
            center_url, control_entry, source_version, mcp_url
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector info
  feedstock-connector info --json
  feedstock-connector --home /opt/feedstock-connector info --json

说明:
  - info 直接读取安装目录与 data/connector.json，不查询中心、不调用 Docker。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
`
	case "setup":
		return setupConciseHelp()
	case "start":
		return `用法: feedstock-connector start [--home <安装目录>]

启动当前实例（容器版启动 Docker Compose；Linux 独立包以后台进程启动；Windows 复用托盘进程/后台服务）。
直接调用实例控制入口时支持 --timeout <秒>；全局 CLI 的 start 不接受额外参数。

选项:
  --timeout <秒>     启动等待超时（1..3600；容器默认 60，独立包/Windows 默认 30；仅直接控制入口）
  --home <安装目录>  仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector start
  feedstock-connector --home /opt/feedstock-connector start
  feedstock-connector status --json

说明:
  - 启动不会删除 data/；启动后可用 feedstock-connector status 查看状态。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
`
	case "stop":
		return `用法: feedstock-connector stop [--home <安装目录>]

停止当前实例。stop 只停止进程/容器，不会删除 data/。

选项:
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector stop
  feedstock-connector --home /opt/feedstock-connector stop

说明:
  - 停止后数据保留；卸载时交互模式会询问是否清除数据（默认保留），自动化可用 uninstall --purge-data --yes。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
`
	case "restart":
		return `用法: feedstock-connector restart [--home <安装目录>]

重启当前实例（先停止再启动）。restart 不会删除 data/。
直接调用实例控制入口时支持 --timeout <秒>；全局 CLI 的 restart 不接受额外参数。

选项:
  --timeout <秒>     启动等待超时（1..3600；仅直接控制入口）
  --home <安装目录>  仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector restart
  feedstock-connector --home /opt/feedstock-connector restart

说明:
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
`
	case "ingest":
		return `用法: feedstock-connector ingest --request <文件> [ingest 参数...] [--home <安装目录>]

通过当前实例提交本机接入请求（ingest）。该命令委托给同目录的 feedstock-connector-ingest；
参数与错误由 agent 接入工具给出。全局 CLI 不提供 --pat/--pat-file 覆盖，PAT 由实例配置读取。

选项:
  --request <文件>    接入请求 JSON 文件（必填；- 表示从 stdin 读取）
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector ingest --request ./ingest-request.json
  feedstock-connector --home /opt/feedstock-connector ingest --request ./ingest-request.json
  feedstock-connector ingest -- --request -

说明:
  - 全局 CLI 只负责选择实例；请求文件、配置与 PAT 由 agent 接入工具读取。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
`
	case "download":
		return `用法: feedstock-connector download --project-id <uuid> --file-id <uuid> --out <目标文件路径> [--force] [--json] [--home <安装目录>]

下载已获授权的文件到本机指定路径。该命令委托给同目录的 feedstock-connector-download；
参数与错误由 agent 下载工具给出；需要连接器正在运行。

选项:
  --project-id <uuid>  项目 ID（必填）
  --file-id <uuid>     文件 ID（必填；必须属于该项目且当前账户有权取数）
  --out <路径>         目标文件路径（必填；相对路径按当前工作目录解析，父目录自动创建）
  --force              覆盖已存在的目标文件（仅替换目标本身，不写穿符号链接）
  --json               以 JSON 输出（stdout 仅 JSON）：file_id、project_id、path、bytes、sha256、content_hash
  --home <安装目录>    仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md
  feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md --force --json
  feedstock-connector --home /opt/feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md

说明:
  - 目标已存在且未加 --force、目标是目录或不是普通文件时失败；失败不破坏旧目标；符号链接目标只替换链接本身，不写穿。
  - 只写 --out；不写连接器 data/，不调用 Docker；原文不经过中心。
  - 输出不包含 PAT、连接器凭据或 ticket；未就绪会给出 agent 工具的错误。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
`
	case "mcp":
		return `用法: feedstock-connector mcp config [--client | --json] [--home <安装目录>]

输出本地 MCP 配置：连接器内建本地 MCP 端点的 HTTP 回环 URL、Authorization（数据源账户 PAT）、
CA 文件/指纹（供 CLI/HTTPS 调用与手动 CA 信任，不用于 MCP）、数据目录、下载命令、mcpServers 片段与使用说明。
MCP 仅同主机本地使用：明文 HTTP、只监听 127.0.0.1，不需要部署 CA；旧 HTTPS /mcp 已移除。

选项:
  --client          输出可直接粘贴到本机 MCP 客户端的完整 JSON（stdout 仅 JSON）：顶层 mcpServers，
                    服务 feedstock_mcp 仅含 url（http://127.0.0.1:<mcp_port>/mcp）与 headers（默认不输出
                    type、无 CA 字段）；与 --json 互斥
  --json            以 JSON 输出完整诊断字段（stdout 仅 JSON）：transport、url、headers、ca_file、
                    ca_fingerprint、data_dir、download_command、mcpServers、instructions；
                    用于诊断/自动化，不保证整段可直接粘贴
  --home <安装目录>  仅本次调用临时选择实例，不修改当前实例指针
  --help, -h        显示本帮助

示例:
  feedstock-connector mcp config --client
  feedstock-connector mcp config
  feedstock-connector mcp config --json
  feedstock-connector --home /opt/feedstock-connector mcp config --client

说明:
  - 不要求连接器、Docker 或中心在线；从安装目录读取 install.env、connector.json、PAT 与 CA。
  - MCP 端口取自 connector.json 的 mcp_listen_port；未配置时按 listen_port + 1 推导（Linux 默认 9045，
    Windows 默认 9046）。MCP 端口只绑定 127.0.0.1，不受 listen_host 影响；mcp_listen_port 不得与
    listen_port 相同。
  - 客户端请求 Host 必须为 127.0.0.1:<mcp_port>、localhost:<mcp_port> 或 [::1]:<mcp_port>
    （大小写不敏感、端口精确）；缺失或其他 Host 返回 403 access.denied；不要通过反向代理或 LAN 地址暴露 MCP。
  - PAT 缺失/不可读/为空时退出 2 并提示先完成 setup；PAT 过期/撤销由中心在工具调用时校验。
  - 如客户端要求显式声明传输类型，可按其文档补 "type": "http"；字段名/结构不同时按客户端文档映射。
  - CA 字段（--json 的 ca_file、ca_fingerprint）保留供 CLI HTTPS 与手动 CA 信任（feedstock-connector
    ca trust）；MCP 走 HTTP 回环，无需 CA。
  - 输出含 PAT 明文，属于敏感信息：请勿写入日志或提交仓库。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
`
	case "ca":
		return `用法: feedstock-connector ca download [--out <文件>] [--force] [--json] [--home <安装目录>]
      feedstock-connector ca trust [--yes] [--json] [--home <安装目录>]

获取/导出/信任部署 CA（宿主侧执行；不要求连接器运行；要求实例已完成 setup）。
CA 来源：优先实例 <data>/secrets/ca.crt；本地缺失时从实例配置中心 GET /api/v1/ca 获取，并用实例 CA 或系统信任校验 TLS。

  ca download     导出部署 CA 到本机文件；默认当前目录 feedstock-deployment-ca.crt
    --out <文件>  精确目标路径（父目录自动创建）；已存在默认失败
    --force       覆盖已存在目标（原子替换；符号链接目标替换链接本身，不写穿）
    --json        输出 JSON：ca_file、sha256、source（instance|center）、bytes

  ca trust        检查系统是否已信任；已信任输出 already_trusted 并退出 0（不提示、不修改）
    --yes         非交互安装（跳过确认）；Linux 非 root 以 sudo -n 尝试，失败给出手工命令并退出 1
    --json        输出 JSON：ca_file、ca_fingerprint、platform（linux|windows）、trusted（布尔）、action
                  （already_trusted|installed|failed）、store、manual_command、message

  --home <安装目录>  仅本次调用临时选择实例，不修改当前实例指针
  --help, -h        显示本帮助
  不提供 ca status；不恢复 Web /system/ca 页面；不修改实例 CA 或连接器配置。

示例:
  feedstock-connector ca download
  feedstock-connector ca download --out ./certs/deployment-ca.crt --force --json
  feedstock-connector ca trust
  feedstock-connector ca trust --yes --json
  feedstock-connector --home /opt/feedstock-connector ca trust --yes

退出码:
  0 导出成功 / 已受信任 / 安装并复检成功
  1 导出目标已存在（未加 --force）、目标不可写，或安装/复检失败（含交互拒绝）
  2 用法错误、实例未配置、CA 不可用（本地与中心均不可用）、非 TTY 未加 --yes

  - 全局参数: --home <安装目录> 临时选择实例；--json 适用于 status、info、download、mcp config 与 ca。
`
	case "logs":
		return `用法: feedstock-connector logs [--lines N] [-f] [--home <安装目录>]

查看当前实例日志（容器日志或后台进程日志）。

选项:
  --lines N    显示最近 N 行（N 为非负整数；默认 100）
  -f, --follow 持续跟踪日志输出（Ctrl-C 退出）
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector logs
  feedstock-connector logs --lines 100
  feedstock-connector logs --lines 50 -f
  feedstock-connector --home /opt/feedstock-connector logs --lines 100

说明:
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
`
	case "use":
		return `用法: feedstock-connector use <安装目录>

校验目标为合法安装后，将其设为当前实例（原子更新当前实例指针）。
只更新当前实例指针，不修改安装内容；后续命令未指定 --home / FEEDSTOCK_CONNECTOR_HOME 时使用该实例。

选项:
  --home <安装目录>   不参与 use 的目标选择；临时指定实例请直接在各命令使用 --home
  --json              use 不支持 --json（仅 status、info、download、mcp config、ca 支持）

示例:
  feedstock-connector use "$HOME/.local/share/feedstock-connector"
  feedstock-connector use /opt/feedstock-connector
  feedstock-connector status

说明:
  - 安装目录必须是绝对路径，且不含符号链接；须含 install.env（INSTALL_FORMAT=1、合法 INSTALL_KIND）
    与 connector.sh（Windows 为 connector.cmd）。
  - 当前实例指针: ${XDG_CONFIG_HOME:-~/.config}/feedstock-connector/current（目录 0700、文件 0600）。
  - 校验或写入失败时退出 2，原指针保持不变。
`
	case "uninstall":
		return `用法: feedstock-connector uninstall [--purge-data] [--yes] [--home <安装目录>]

卸载当前实例：移除实例控制入口、app/、日志、本项目安装的全局 CLI 与当前指针（仅指向自身时）。
默认保留 data/。交互模式先确认卸载，再询问是否同时清除数据目录（默认否）；自动化请显式加 --yes。

选项:
  --purge-data   同时删除 data/（数据不可恢复；交互模式下仍会询问，默认否）
  --yes          跳过交互确认（自动化/脚本使用）
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector uninstall
  feedstock-connector uninstall --yes
  feedstock-connector uninstall --purge-data --yes
  feedstock-connector --home /opt/feedstock-connector uninstall --yes

说明:
  - 只删除本项目所有的全局 CLI/agent 工具；当前指针仅当指向本安装目录时才清除。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
`
	case "serve":
		return serveHelpText()
	case "help":
		return `用法: feedstock-connector help [命令]

显示总帮助或指定命令的帮助。

示例:
  feedstock-connector help
  feedstock-connector help status
  feedstock-connector help ingest
  feedstock-connector --help

说明:
  - 也可使用 ` + "`feedstock-connector <命令> --help`" + ` 或 ` + "`-h`" + ` 查看指定命令帮助。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
`
	}
	return ""
}

func unknownCommandError(cmd string) *CLIError {
	return usageErr("未知命令: "+cmd, "运行 feedstock-connector --help 查看可用命令")
}

var _ = fmt.Sprintf

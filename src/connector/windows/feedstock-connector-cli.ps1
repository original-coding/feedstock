# feedstock-connector-managed: v1
# rem feedstock-connector-managed: v1 （与 .cmd 的 rem marker 等价，便于统一的 marker 子串检测）
# feedstock 连接器全局 CLI（Windows）。
# 由安装器安装为 PATH 目录中的 feedstock-connector.cmd + feedstock-connector-cli.ps1；
# .cmd 只负责转发到本脚本，所有实例选择/校验/帮助/版本/use 逻辑在本脚本实现。
#
# 职责：只做实例选择与命令分发——
#   1. 解析 --home / FEEDSTOCK_CONNECTOR_HOME / 当前实例指针 / 默认安装目录；
#   2. 校验目标为合法安装（install.env + INSTALL_FORMAT=1 + INSTALL_KIND + connector.cmd）；
#   3. 调用 <InstallDir>\connector.cmd 执行具体命令；
#   4. 自身实现 help / --version / use（更新当前实例指针）。
# 不读取配置、PAT 或私钥，不打印任何秘密。
#
# 实例选择顺序：--home > FEEDSTOCK_CONNECTOR_HOME > 当前实例指针 > 默认安装目录。
# 当前实例指针：%LOCALAPPDATA%\feedstock-connector\current（单行绝对路径；当前用户 ACL 保护）。
# 默认安装目录：%LOCALAPPDATA%\feedstock-connector。
#
# 本文件以 UTF-8 BOM + CRLF 保存，供 Windows PowerShell 5.1 正确解析中文；
# 安装器需把版本占位符替换为发布版本（仅 $script:Version 一处）。
# 辅助文件安装名固定为 feedstock-connector-cli.ps1，与 feedstock-connector.cmd 同目录。

$ErrorActionPreference = 'Stop'

# 版本占位符：安装器替换下一行的占位符；未替换时 --version 回退到所选实例的 SOURCE_VERSION。
$script:Version = '@FEEDSTOCK_CONNECTOR_VERSION@'
# 拆开书写，避免安装器全局替换占位符时改坏“未替换检测”的比较值。
$script:VersionPlaceholder = '@FEEDSTOCK_CONNECTOR' + '_VERSION@'

$script:Marker = '# feedstock-connector-managed: v1'
$script:ValidKinds = @('container', 'standalone', 'windows')
$script:KnownCommands = @('status', 'info', 'setup', 'start', 'stop', 'restart', 'ingest', 'download', 'mcp', 'ca', 'logs', 'use', 'uninstall', 'help')
$script:AgentDownloadName = 'feedstock-connector-download.exe'
$script:AgentIngestName = 'feedstock-connector-ingest.exe'

# ---------------------------------------------------------------------------
# 基础输出
# ---------------------------------------------------------------------------
function Write-Out {
  param([string]$Text)
  [Console]::Out.WriteLine($Text)
}

function Write-Err {
  param([string]$Text)
  [Console]::Error.WriteLine($Text)
}

function Fail-Usage {
  param([string]$Message, [string]$Hint = '')
  Write-Err "feedstock-connector: $Message"
  if (-not [string]::IsNullOrEmpty($Hint)) {
    Write-Err "下一步: $Hint"
  }
  exit 2
}

# ---------------------------------------------------------------------------
# 帮助文本（中文；包含示例与 --home / --json 说明）
# ---------------------------------------------------------------------------
function Show-TotalHelp {
  Write-Out @'
feedstock-connector — feedstock 连接器全局 CLI（Windows）

用法:
  feedstock-connector <命令> [参数...] [全局参数]
  feedstock-connector <命令> --help
  feedstock-connector help [命令]
  feedstock-connector --version

常用示例:
  feedstock-connector status
  feedstock-connector status --json
  feedstock-connector start
  feedstock-connector ingest --request .\ingest-request.json
  feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md
  feedstock-connector mcp config --client
  feedstock-connector mcp config --json
  feedstock-connector ca download --out .\feedstock-deployment-ca.crt
  feedstock-connector ca trust --yes
  feedstock-connector logs --lines 100
  feedstock-connector use "C:\Users\<you>\AppData\Local\feedstock-connector"
  feedstock-connector --home "D:\feedstock-connector" status --json
  feedstock-connector uninstall
  feedstock-connector --version

命令:
  status [--json]                     查看当前实例状态（安装信息、进程状态、中心在线状态）
  info [--json]                       查看当前实例基本信息
  setup [setup 参数...]               运行或重新配置当前实例（参数透传给实例控制入口）
  start                               启动当前实例（复用托盘/连接器进程）
  stop                                停止当前实例（保留 data\）
  restart                             重启当前实例（保留 data\）
  ingest --request <文件> [参数...]   提交本机接入请求（委托 agent 接入工具）
  download --project-id <uuid> --file-id <uuid> --out <路径> [--force] [--json]
                                      下载已授权文件（委托 agent 下载工具）
                                      下载已获授权的文件到本机路径（需要连接器运行中）
  mcp config [--client|--json]        输出本地 MCP 配置（HTTP 回环 URL；--client 可直接粘贴到本机客户端；离线可用）
  ca download [--out <文件>] [--force] [--json]
                                      导出部署 CA 到本机文件（默认当前目录 feedstock-deployment-ca.crt）
  ca trust [--yes] [--json]           检查并安装部署 CA 到系统受信任根证书存储（宿主侧执行；不要求连接器运行）
  logs [--lines N] [-f]               查看当前实例日志
  use <安装目录>                      校验安装目录并设为当前实例（更新当前实例指针）
  uninstall [--purge-data] [--yes]    卸载当前实例（交互模式询问是否清除数据，默认保留 data\）
  help [命令]                         显示总帮助或指定命令帮助
  --version                           显示版本

实例选择:
  解析顺序: --home > 环境变量 FEEDSTOCK_CONNECTOR_HOME > 当前实例指针 > 默认安装目录
  当前实例指针: %LOCALAPPDATA%\feedstock-connector\current（单行绝对路径；当前用户 ACL 保护）
  默认安装目录: %LOCALAPPDATA%\feedstock-connector
  --home 与 FEEDSTOCK_CONNECTOR_HOME 只临时选择实例，不修改当前实例指针；变更当前实例请用 use。

全局参数:
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针
  --json              JSON 输出（仅 status、info、download、mcp config、ca 支持；stdout 只输出 JSON）
  -h, --help          显示帮助
  --version           显示版本

说明:
  - 全局 CLI 只负责选择实例；download/ingest 委托同目录 agent 工具，其他命令由实例目录内的 connector.cmd 处理。
  - download 需要连接器运行中；mcp config 离线输出本地 MCP 配置（HTTP 回环端口，默认 listen_port + 1；含敏感 PAT，按设计输出，勿写入日志或仓库）。
  - ca download/trust 在宿主侧执行（不要求连接器运行）：优先实例 data\secrets\ca.crt，缺失时从中心获取；ca trust 已信任不提示，未信任交互确认（默认是）或 --yes。
  - 安装目录须含 install.env（INSTALL_FORMAT=1、合法 INSTALL_KIND）与 connector.cmd 实例控制入口。
  - 退出码: 帮助/版本为 0；未知命令、非法参数或实例校验失败为 2；命令退出码由实例控制入口透传。
  - 示例路径可按实际安装位置替换；完整文档见安装目录 app\docs\connector.md。
'@
}

function Show-CommandHelp {
  param([string]$Command)
  switch -Exact ($Command) {
    'status' {
      Write-Out @'
用法: feedstock-connector status [--json] [--home <安装目录>]

查看当前实例的安装信息、本地进程状态与中心在线状态。

选项:
  --json    以 JSON 输出（stdout 只输出 JSON；字段固定且不含秘密）:
            install_kind, install_dir, config_path, pat_file, center_url,
            process_state, online, control_entry
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector status
  feedstock-connector status --json
  feedstock-connector --home "D:\feedstock-connector" status --json

说明:
  - process_state 为 running|stopped|unknown；online 为 true|false|"unknown"。
  - 输出不包含 PAT、连接器凭据、私钥或证书内容。
'@
    }
    'info' {
      Write-Out @'
用法: feedstock-connector info [--json] [--home <安装目录>]

查看当前实例的基本信息（安装类型、安装目录、配置/PAT 路径、中心地址、本地 MCP 地址与版本等）。

选项:
  --json    以 JSON 输出（stdout 只输出 JSON；不含秘密）
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector info
  feedstock-connector info --json
  feedstock-connector --home "D:\feedstock-connector" info --json
'@
    }
    'setup' {
      Write-Out @'
用法: feedstock-connector setup [setup 参数...] [--home <安装目录>]

运行或重新配置当前实例（中心地址、PAT、CA/TLS 等）。
setup 参数原样透传给实例控制入口（<安装目录>\connector.cmd setup ...）；
若参数需以 -- 开头并避免被全局 CLI 识别，可放在 -- 之后（-- 及其后的参数原样透传）。

选项:
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针
  --                 其后参数原样透传给 setup

示例:
  feedstock-connector setup
  feedstock-connector setup --non-interactive --center-url https://center.example:8443
  feedstock-connector setup -- --non-interactive --center-url https://center.example:8443
  feedstock-connector --home "D:\feedstock-connector" setup

说明:
  - setup 的详细参数（如 --center-url、--pat、--non-interactive、--mcp-port）由实例控制入口透传给连接器运行时。
  - 全局 CLI 不读取或打印 PAT；交互式输入由 setup 自身完成。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
'@
    }
    'start' {
      Write-Out @'
用法: feedstock-connector start [--home <安装目录>]

启动当前实例（复用托盘/连接器进程，不新增 Windows Service）。

选项:
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector start
  feedstock-connector --home "D:\feedstock-connector" start
  feedstock-connector status --json

说明:
  - 启动不会删除 data\；启动后可用 feedstock-connector status 查看状态。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
'@
    }
    'stop' {
      Write-Out @'
用法: feedstock-connector stop [--home <安装目录>]

停止当前实例。stop 只停止进程，不会删除 data\。

选项:
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector stop
  feedstock-connector --home "D:\feedstock-connector" stop

说明:
  - 停止后数据保留；卸载时交互模式会询问是否清除数据（默认保留），自动化可用 uninstall --purge-data --yes。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
'@
    }
    'restart' {
      Write-Out @'
用法: feedstock-connector restart [--home <安装目录>]

重启当前实例（先停止再启动）。restart 不会删除 data\。

选项:
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector restart
  feedstock-connector --home "D:\feedstock-connector" restart

说明:
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
'@
    }
    'ingest' {
      Write-Out @'
用法: feedstock-connector ingest --request <文件> [ingest 参数...] [--home <安装目录>]

通过当前实例提交本机接入请求（ingest）。该命令委托给同目录的 feedstock-connector-ingest.exe；
参数与错误由 agent 接入工具给出。全局 CLI 不再提供 --pat/--pat-file 覆盖，PAT 由实例配置读取。

选项:
  --request <文件>    接入请求 JSON 文件（必填）
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector ingest --request .\ingest-request.json
  feedstock-connector --home "D:\feedstock-connector" ingest --request .\ingest-request.json

说明:
  - 全局 CLI 只负责选择实例；请求文件、配置与 PAT 由 agent 接入工具读取。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
'@
    }
    'download' {
      Write-Out @'
用法: feedstock-connector download --project-id <uuid> --file-id <uuid> --out <目标文件路径> [--force] [--json] [--home <安装目录>]

下载已获授权的文件到本机指定路径。该命令委托给同目录的 feedstock-connector-download.exe；
参数与错误由 agent 下载工具给出；需要连接器正在运行。

选项:
  --project-id <uuid>  项目 ID（必填）
  --file-id <uuid>     文件 ID（必填；必须属于该项目且当前账户有权取数）
  --out <路径>         目标文件路径（必填；相对路径按当前工作目录解析，父目录自动创建）
  --force              覆盖已存在的目标文件（仅替换目标本身，不写穿符号链接）
  --json               以 JSON 输出（stdout 仅 JSON）：file_id、project_id、path、bytes、sha256、content_hash
  --home <安装目录>    仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md
  feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md --force --json
  feedstock-connector --home "D:\feedstock-connector" download --project-id <uuid> --file-id <uuid> --out .\report.md

说明:
  - 目标已存在且未加 --force、目标是目录或不是普通文件时失败；失败不破坏旧目标。
  - 只写 --out；不写连接器 data/，不调用一次性容器或 Docker。
  - 输出不包含 PAT、连接器凭据或 ticket；未就绪会给出 agent 工具的错误。
  - 全局参数: --home <安装目录> 临时选择实例；--json 适用于 status、info、download、mcp config 与 ca。
'@
    }
    'mcp' {
      Write-Out @'
用法: feedstock-connector mcp config [--client | --json] [--home <安装目录>]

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
  feedstock-connector --home "D:\feedstock-connector" mcp config --client

说明:
  - 不要求连接器、Docker 或中心在线；从安装目录读取 install.env、connector.json、PAT 与 CA。
  - MCP 端口取自 connector.json 的 mcp_listen_port；未配置时按 listen_port + 1 推导（Windows 默认 9046）。
    MCP 端口只绑定 127.0.0.1，不受 listen_host 影响；mcp_listen_port 不得与 listen_port 相同。
  - 客户端请求 Host 必须为 127.0.0.1:<mcp_port>、localhost:<mcp_port> 或 [::1]:<mcp_port>
    （大小写不敏感、端口精确）；缺失或其他 Host 返回 403 access.denied。
  - PAT 缺失/不可读/为空时退出 2 并提示先完成 setup；PAT 过期/撤销由中心在工具调用时校验。
  - 如客户端要求显式声明传输类型，可按其文档补 "type": "http"；字段名/结构不同时按客户端文档映射。
  - CA 字段（--json 的 ca_file、ca_fingerprint）保留供 CLI HTTPS 与手动 CA 信任（feedstock-connector
    ca trust）；MCP 走 HTTP 回环，无需 CA。
  - 输出含 PAT 明文，属于敏感信息：请勿写入日志或提交仓库。
  - 全局参数: --home <安装目录> 临时选择实例；--json 适用于 status、info、download、mcp config 与 ca。
'@
    }
    'ca' {
      Write-Out @'
用法: feedstock-connector ca download [--out <文件>] [--force] [--json] [--home <安装目录>]
      feedstock-connector ca trust [--yes] [--json] [--home <安装目录>]

获取/导出/信任部署 CA（宿主侧执行；不要求连接器运行；要求实例已完成 setup）。
CA 来源：优先实例 data\secrets\ca.crt；本地缺失时从实例配置中心 GET /api/v1/ca 获取，并用实例 CA 或系统信任校验 TLS。

  ca download     导出部署 CA 到本机文件；默认当前目录 feedstock-deployment-ca.crt
    --out <文件>  精确目标路径（父目录自动创建）；已存在默认失败
    --force       覆盖已存在目标（不写穿符号链接）
    --json        输出 JSON：ca_file、sha256、source（instance|center）、bytes

  ca trust        检查系统是否已信任；已信任输出 already_trusted 并退出 0（不提示、不修改）
    --yes         非交互安装（跳过确认）
    --json        输出 JSON：ca_file、ca_fingerprint、platform（windows）、trusted、action
                  （already_trusted|installed|failed）、store、manual_command、message

  --home <安装目录>  仅本次调用临时选择实例，不修改当前实例指针
  --help, -h        显示本帮助
  不提供 ca status；不修改实例 CA 或连接器配置。

示例:
  feedstock-connector ca download
  feedstock-connector ca download --out .\certs\deployment-ca.crt --force --json
  feedstock-connector ca trust
  feedstock-connector ca trust --yes --json
  feedstock-connector --home "D:\feedstock-connector" ca trust --yes

退出码:
  0 导出成功 / 已受信任 / 安装并复检成功
  1 导出目标已存在（未加 --force）、目标不可写，或安装/复检失败（含交互拒绝）
  2 用法错误、实例未配置、CA 不可用（本地与中心均不可用）、非 TTY 未加 --yes

  - 全局参数: --home <安装目录> 临时选择实例；--json 适用于 status、info、download、mcp config 与 ca。
'@
    }
    'logs' {
      Write-Out @'
用法: feedstock-connector logs [--lines N] [-f] [--home <安装目录>]

查看当前实例日志（读取安装目录 logs\ 下的日志，由实例控制入口处理）。

选项:
  --lines N    显示最近 N 行（N 为非负整数）
  -f, --follow 持续跟踪日志输出（Ctrl-C 退出）
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector logs
  feedstock-connector logs --lines 100
  feedstock-connector logs --lines 50 -f
  feedstock-connector --home "D:\feedstock-connector" logs --lines 100

说明:
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
'@
    }
    'use' {
      Write-Out @'
用法: feedstock-connector use <安装目录> [--home <安装目录>]

校验目标为合法安装后，将其设为当前实例（原子更新当前实例指针）。
只更新当前实例指针，不修改安装内容；后续命令未指定 --home / FEEDSTOCK_CONNECTOR_HOME 时使用该实例。

选项:
  --home <安装目录>   不参与 use 的目标选择；临时指定实例请直接在各命令使用 --home

示例:
  feedstock-connector use "C:\Users\<you>\AppData\Local\feedstock-connector"
  feedstock-connector use "D:\feedstock-connector"
  feedstock-connector status

说明:
  - 安装目录必须是规范绝对路径（含盘符），且不是符号链接/重解析点；
    须含 install.env（INSTALL_FORMAT=1、合法 INSTALL_KIND）与 connector.cmd。
  - 当前实例指针: %LOCALAPPDATA%\feedstock-connector\current（单行绝对路径，当前用户 ACL 保护）。
  - 校验或写入失败时退出 2，原指针保持不变。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
'@
    }
    'uninstall' {
      Write-Out @'
用法: feedstock-connector uninstall [--purge-data] [--yes] [--home <安装目录>]

卸载当前实例：移除实例控制入口、app\、日志、本项目安装的全局 CLI 与当前指针（仅指向自身时）。
默认保留 data\。交互模式先确认卸载，再询问是否同时清除数据目录（默认否）；自动化请显式加 --yes。

选项:
  --purge-data   同时删除 data\（数据不可恢复；交互模式下仍会询问，默认否）
  --yes          跳过交互确认（自动化/脚本使用）
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector uninstall
  feedstock-connector uninstall --yes
  feedstock-connector uninstall --purge-data --yes
  feedstock-connector --home "D:\feedstock-connector" uninstall --yes

说明:
  - 只删除带本项目 marker 的全局 CLI 文件；当前指针仅当指向本安装目录时才清除。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
'@
    }
    'help' {
      Write-Out @'
用法: feedstock-connector help [命令]

显示总帮助或指定命令的帮助。

示例:
  feedstock-connector help
  feedstock-connector help status
  feedstock-connector help ingest
  feedstock-connector --help

说明:
  - 也可使用 feedstock-connector <命令> --help 或 -h 查看指定命令帮助。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config、ca 支持。
'@
    }
    default {
      Write-Err "feedstock-connector: 未知命令: $Command"
      exit 2
    }
  }
}

# ---------------------------------------------------------------------------
# install.env 解析（容忍首行 BOM、CRLF、引号；不执行文件内容）
# ---------------------------------------------------------------------------
function Read-InstallEnv {
  param([string]$Path)
  $map = @{}
  try {
    $text = [System.IO.File]::ReadAllText($Path, [System.Text.Encoding]::UTF8)
  } catch {
    return $map
  }
  if ($text.Length -gt 0 -and [int]$text[0] -eq 0xFEFF) {
    $text = $text.Substring(1)
  }
  foreach ($line in ($text -split "`r?`n")) {
    if ($null -eq $line) { continue }
    $l = $line.Trim()
    if ($l.Length -eq 0) { continue }
    if ($l.StartsWith('#')) { continue }
    $idx = $l.IndexOf('=')
    if ($idx -lt 1) { continue }
    $key = $l.Substring(0, $idx).Trim()
    $val = $l.Substring($idx + 1)
    if ($val.Length -ge 2 -and $val.StartsWith('"') -and $val.EndsWith('"')) {
      $val = $val.Substring(1, $val.Length - 2)
      $val = $val.Replace('\\', '\').Replace('\"', '"').Replace('$$', '$')
    } elseif ($val.Length -ge 2 -and $val.StartsWith("'") -and $val.EndsWith("'")) {
      $val = $val.Substring(1, $val.Length - 2)
    }
    $map[$key] = $val
  }
  return $map
}

# ---------------------------------------------------------------------------
# 路径/重解析点/安装目录校验
# ---------------------------------------------------------------------------
function Test-IsReparsePoint {
  param([string]$Path)
  if ([string]::IsNullOrEmpty($Path)) { return $false }
  try {
    $item = Get-Item -LiteralPath $Path -Force -ErrorAction Stop
    return (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0)
  } catch {
    return $false
  }
}

function Normalize-WinPath {
  param([string]$Path)
  if ([string]::IsNullOrEmpty($Path)) { return '' }
  $full = [System.IO.Path]::GetFullPath($Path)
  if ($full.Length -gt 3) {
    $full = $full.TrimEnd('\')
  }
  return $full
}

function New-InstallFailure {
  param([string]$Message, [string]$Hint)
  return @{ Ok = $false; Dir = ''; Kind = ''; Control = ''; Env = @{}; Error = $Message; Hint = $Hint }
}

# 校验安装目录；成功返回 Ok=$true 与 Dir/Kind/Control/Env。
# Strict=$true 用于 use 与指针内容：拒绝重解析点、非规范路径与 install.env 重解析点。
# AllowRelative=$true 用于 --home / FEEDSTOCK_CONNECTOR_HOME：相对路径按当前目录解析。
function Get-InstallInfo {
  param([string]$RawDir, [bool]$Strict = $false, [bool]$AllowRelative = $false)
  if ([string]::IsNullOrWhiteSpace($RawDir)) {
    return (New-InstallFailure '安装目录不能为空' '请传入连接器安装目录，例如 --home "C:\Users\<you>\AppData\Local\feedstock-connector"')
  }
  $dir = $RawDir.Trim()
  if ($AllowRelative -and (-not [System.IO.Path]::IsPathRooted($dir))) {
    try {
      $dir = [System.IO.Path]::GetFullPath($dir)
    } catch {
      return (New-InstallFailure "安装目录非法: $RawDir" '请传入连接器安装目录')
    }
  }
  if (-not [System.IO.Path]::IsPathRooted($dir)) {
    return (New-InstallFailure "安装目录必须是绝对路径: $RawDir" '请传入绝对路径，例如 --home "C:\Users\<you>\AppData\Local\feedstock-connector"')
  }
  $norm = Normalize-WinPath $dir
  if ([string]::IsNullOrEmpty($norm)) {
    return (New-InstallFailure "安装目录非法: $RawDir" '请传入连接器安装目录')
  }
  if ($Strict) {
    if (Test-IsReparsePoint $dir) {
      return (New-InstallFailure "安装目录是符号链接（重解析点），已拒绝: $dir" '请传入真实安装目录（不要使用符号链接）')
    }
    if (-not (Test-Path -LiteralPath $dir -PathType Container)) {
      return (New-InstallFailure "安装目录不存在或不是目录: $dir" '请确认安装目录，或重新安装连接器')
    }
    $trimmed = $dir.TrimEnd('\')
    if (-not [string]::Equals($norm, $trimmed, [System.StringComparison]::OrdinalIgnoreCase)) {
      return (New-InstallFailure "安装目录路径包含符号链接或非规范路径，已拒绝: $dir" '请传入规范的真实绝对路径')
    }
  } else {
    if (-not (Test-Path -LiteralPath $norm -PathType Container)) {
      return (New-InstallFailure "安装目录不存在或不是目录: $norm" '请确认安装目录；尚未安装时请先安装连接器，或用 --home <安装目录> 指定已有实例')
    }
  }
  $envf = Join-Path $norm 'install.env'
  if ($Strict -and (Test-IsReparsePoint $envf)) {
    return (New-InstallFailure "install.env 是符号链接（重解析点），已拒绝: $envf" '请重新安装连接器或使用真实安装目录')
  }
  if (-not (Test-Path -LiteralPath $envf -PathType Leaf)) {
    return (New-InstallFailure "不是有效的 feedstock 连接器安装目录（缺少 install.env）: $norm" '请确认安装目录；或重新运行 feedstock-connector use <安装目录> 指定已有实例')
  }
  $envMap = Read-InstallEnv $envf
  $fmt = ''
  if ($envMap.ContainsKey('INSTALL_FORMAT')) { $fmt = [string]$envMap['INSTALL_FORMAT'] }
  if ($fmt -ne '1') {
    return (New-InstallFailure "安装状态格式不受支持（INSTALL_FORMAT=$fmt，需要 1）: $norm" '请重新安装连接器，或改用其他安装目录（feedstock-connector use <安装目录>）')
  }
  $kind = ''
  if ($envMap.ContainsKey('INSTALL_KIND')) { $kind = [string]$envMap['INSTALL_KIND'] }
  if ($script:ValidKinds -notcontains $kind) {
    return (New-InstallFailure "安装状态缺少有效的 INSTALL_KIND（$kind，应为 container、standalone 或 windows）: $norm" '请重新安装连接器，或改用其他安装目录（feedstock-connector use <安装目录>）')
  }
  $control = Join-Path $norm 'connector.cmd'
  if (-not (Test-Path -LiteralPath $control -PathType Leaf)) {
    return (New-InstallFailure "缺少实例控制入口: $control" '请重新安装连接器，或改用其他安装目录（feedstock-connector use <安装目录>）')
  }
  return @{ Ok = $true; Dir = $norm; Kind = $kind; Control = $control; Env = $envMap; Error = ''; Hint = '' }
}

# ---------------------------------------------------------------------------
# 当前实例指针
# ---------------------------------------------------------------------------
function Get-PointerPaths {
  $local = $env:LOCALAPPDATA
  if ([string]::IsNullOrEmpty($local)) {
    return @{ Ok = $false; Dir = ''; File = '' }
  }
  $dir = Join-Path $local 'feedstock-connector'
  return @{ Ok = $true; Dir = $dir; File = (Join-Path $dir 'current') }
}

# 返回 Status: none（无指针，回退默认目录）| ok（Value 为规范化安装目录）| error（Error/Hint）。
function Read-Pointer {
  $paths = Get-PointerPaths
  if (-not $paths.Ok) {
    return @{ Status = 'error'; Value = ''; Error = 'LOCALAPPDATA 未设置，无法确定当前实例指针位置'; Hint = '请设置 LOCALAPPDATA，或使用 --home <安装目录> 临时指定实例' }
  }
  $dir = $paths.Dir
  $ptr = $paths.File
  if (Test-IsReparsePoint $dir) {
    return @{ Status = 'error'; Value = ''; Error = "当前实例指针目录是符号链接（重解析点），已拒绝: $dir"; Hint = '移除该符号链接后重新运行 feedstock-connector use <安装目录>，或使用 --home <安装目录> 临时指定实例' }
  }
  if (-not (Test-Path -LiteralPath $dir)) {
    return @{ Status = 'none'; Value = ''; Error = ''; Hint = '' }
  }
  if (-not (Test-Path -LiteralPath $dir -PathType Container)) {
    return @{ Status = 'error'; Value = ''; Error = "当前实例指针路径不是目录: $dir"; Hint = '检查并移除该路径后重新运行 feedstock-connector use <安装目录>，或使用 --home <安装目录>' }
  }
  if (Test-IsReparsePoint $ptr) {
    return @{ Status = 'error'; Value = ''; Error = "当前实例指针是符号链接（重解析点），已拒绝: $ptr"; Hint = '移除该符号链接后重新运行 feedstock-connector use <安装目录>，或使用 --home <安装目录>' }
  }
  if (-not (Test-Path -LiteralPath $ptr)) {
    return @{ Status = 'none'; Value = ''; Error = ''; Hint = '' }
  }
  if (-not (Test-Path -LiteralPath $ptr -PathType Leaf)) {
    return @{ Status = 'error'; Value = ''; Error = "当前实例指针不是普通文件: $ptr"; Hint = '移除该路径后重新运行 feedstock-connector use <安装目录>，或使用 --home <安装目录>' }
  }
  try {
    $raw = [System.IO.File]::ReadAllText($ptr, [System.Text.Encoding]::UTF8)
  } catch {
    return @{ Status = 'error'; Value = ''; Error = "无法读取当前实例指针: $ptr"; Hint = '重新运行 feedstock-connector use <安装目录>' }
  }
  if ($raw.IndexOf([char]0) -ge 0) {
    return @{ Status = 'error'; Value = ''; Error = "当前实例指针包含非法 NUL 字节: $ptr"; Hint = '重新运行 feedstock-connector use <安装目录>' }
  }
  if ($raw.EndsWith("`r`n")) {
    $raw = $raw.Substring(0, $raw.Length - 2)
  } elseif ($raw.EndsWith("`n")) {
    $raw = $raw.Substring(0, $raw.Length - 1)
  }
  if ($raw.Length -eq 0) {
    return @{ Status = 'error'; Value = ''; Error = "当前实例指针内容为空: $ptr"; Hint = '重新运行 feedstock-connector use <安装目录>' }
  }
  foreach ($ch in $raw.ToCharArray()) {
    $code = [int]$ch
    if ($code -lt 32 -or $code -eq 127) {
      return @{ Status = 'error'; Value = ''; Error = "当前实例指针内容非法（必须是单行绝对路径）: $ptr"; Hint = '重新运行 feedstock-connector use <安装目录>' }
    }
  }
  if (-not [System.IO.Path]::IsPathRooted($raw)) {
    return @{ Status = 'error'; Value = ''; Error = "当前实例指针不是绝对路径: $ptr"; Hint = '重新运行 feedstock-connector use <安装目录>' }
  }
  $norm = Normalize-WinPath $raw
  if (-not [string]::Equals($norm, $raw.TrimEnd('\'), [System.StringComparison]::OrdinalIgnoreCase)) {
    return @{ Status = 'error'; Value = ''; Error = "当前实例指针包含相对路径段或非规范路径，已拒绝: $ptr"; Hint = '重新运行 feedstock-connector use <安装目录>' }
  }
  return @{ Status = 'ok'; Value = $norm; Error = ''; Hint = '' }
}

# 尽最大努力用当前用户 ACL 保护指针目录与文件（失败不阻断；安装器也可再次收紧）。
function Protect-PointerAcl {
  param([string]$Dir, [string]$File)
  try {
    $owner = [System.Security.Principal.WindowsIdentity]::GetCurrent().Name
    if ([string]::IsNullOrEmpty($owner)) { return }
    & icacls.exe $Dir /inheritance:r /grant:r "${owner}:(OI)(CI)F" 2>$null | Out-Null
    & icacls.exe $File /inheritance:r /grant:r "${owner}:F" 2>$null | Out-Null
  } catch {
  }
}

# 原子写入当前实例指针；返回 Ok/Path/Error。
function Write-PointerFile {
  param([string]$Target)
  $paths = Get-PointerPaths
  if (-not $paths.Ok) {
    return @{ Ok = $false; Path = ''; Error = 'LOCALAPPDATA 未设置，无法确定当前实例指针位置' }
  }
  $dir = $paths.Dir
  $ptr = $paths.File
  if (Test-IsReparsePoint $dir) {
    return @{ Ok = $false; Path = ''; Error = "当前实例指针目录是符号链接（重解析点），已拒绝覆盖: $dir" }
  }
  if (Test-Path -LiteralPath $dir) {
    if (-not (Test-Path -LiteralPath $dir -PathType Container)) {
      return @{ Ok = $false; Path = ''; Error = "当前实例指针路径不是目录: $dir" }
    }
  } else {
    try {
      $null = New-Item -ItemType Directory -Path $dir -Force -ErrorAction Stop
    } catch {
      return @{ Ok = $false; Path = ''; Error = "无法创建当前实例指针目录: $dir" }
    }
  }
  if (Test-IsReparsePoint $ptr) {
    return @{ Ok = $false; Path = ''; Error = "当前实例指针文件是符号链接（重解析点），已拒绝覆盖: $ptr" }
  }
  if ((Test-Path -LiteralPath $ptr) -and (-not (Test-Path -LiteralPath $ptr -PathType Leaf))) {
    return @{ Ok = $false; Path = ''; Error = "当前实例指针不是普通文件: $ptr" }
  }
  $tmp = Join-Path $dir ('.current.' + [System.Guid]::NewGuid().ToString('N'))
  try {
    $utf8 = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllText($tmp, ($Target + "`n"), $utf8)
    try {
      Move-Item -LiteralPath $tmp -Destination $ptr -Force -ErrorAction Stop
    } catch {
      if (Test-Path -LiteralPath $ptr) {
        Remove-Item -LiteralPath $ptr -Force -ErrorAction Stop
      }
      Move-Item -LiteralPath $tmp -Destination $ptr -Force -ErrorAction Stop
    }
  } catch {
    if (Test-Path -LiteralPath $tmp) {
      try { Remove-Item -LiteralPath $tmp -Force -ErrorAction SilentlyContinue } catch { }
    }
    return @{ Ok = $false; Path = ''; Error = "更新当前实例指针失败: $ptr" }
  }
  Protect-PointerAcl -Dir $dir -File $ptr
  return @{ Ok = $true; Path = $ptr; Error = '' }
}

# ---------------------------------------------------------------------------
# 实例解析 / 版本
# ---------------------------------------------------------------------------
function Resolve-Instance {
  param([bool]$Quiet = $false, [string]$HomeOpt = '', [bool]$HomeSet = $false)
  $target = ''
  $strict = $false
  $allowRelative = $false
  if ($HomeSet) {
    $target = $HomeOpt
    $allowRelative = $true
  } elseif (-not [string]::IsNullOrEmpty($env:FEEDSTOCK_CONNECTOR_HOME)) {
    $target = $env:FEEDSTOCK_CONNECTOR_HOME
    $allowRelative = $true
  } else {
    $ptr = Read-Pointer
    if ($ptr.Status -eq 'ok') {
      $target = $ptr.Value
      $strict = $true
    } elseif ($ptr.Status -eq 'error') {
      if (-not $Quiet) {
        Write-Err "feedstock-connector: $($ptr.Error)"
        Write-Err "下一步: $($ptr.Hint)"
      }
      return @{ Ok = $false; Dir = ''; Error = $ptr.Error; Hint = $ptr.Hint }
    } else {
      $local = $env:LOCALAPPDATA
      if ([string]::IsNullOrEmpty($local)) {
        if (-not $Quiet) {
          Write-Err 'feedstock-connector: 无法确定默认安装目录（LOCALAPPDATA 未设置）'
          Write-Err '下一步: 使用 --home <安装目录> 临时指定实例，或设置 LOCALAPPDATA 后重试'
        }
        return @{ Ok = $false; Dir = ''; Error = 'LOCALAPPDATA 未设置'; Hint = '使用 --home <安装目录>' }
      }
      $target = Join-Path $local 'feedstock-connector'
    }
  }
  $info = Get-InstallInfo -RawDir $target -Strict $strict -AllowRelative $allowRelative
  if (-not $info.Ok) {
    if (-not $Quiet) {
      Write-Err "feedstock-connector: $($info.Error)"
      Write-Err "下一步: $($info.Hint)"
    }
    return @{ Ok = $false; Dir = ''; Error = $info.Error; Hint = $info.Hint }
  }
  return @{ Ok = $true; Dir = $info.Dir; Error = ''; Hint = '' }
}

function Show-Version {
  param([string]$HomeOpt = '', [bool]$HomeSet = $false)
  $v = $script:Version
  if ([string]::IsNullOrEmpty($v) -or $v -eq $script:VersionPlaceholder) {
    $v = ''
    $r = Resolve-Instance -Quiet $true -HomeOpt $HomeOpt -HomeSet $HomeSet
    if ($r.Ok) {
      $envMap = Read-InstallEnv (Join-Path $r.Dir 'install.env')
      if ($envMap.ContainsKey('SOURCE_VERSION')) { $v = [string]$envMap['SOURCE_VERSION'] }
    }
    if ([string]::IsNullOrEmpty($v)) { $v = 'unknown' }
  }
  Write-Out "feedstock-connector $v"
}

# ---------------------------------------------------------------------------
# use 命令
# ---------------------------------------------------------------------------
function Invoke-Use {
  param([string[]]$UseArgs)
  $positional = New-Object System.Collections.ArrayList
  $i = 0
  while ($i -lt $UseArgs.Count) {
    $a = [string]$UseArgs[$i]
    if ($a -eq '--') {
      $i++
      while ($i -lt $UseArgs.Count) {
        $null = $positional.Add([string]$UseArgs[$i])
        $i++
      }
      break
    }
    if ($a.StartsWith('-')) {
      Fail-Usage "use 未知参数: $a" '运行 feedstock-connector use --help 查看用法'
    }
    $null = $positional.Add($a)
    $i++
  }
  if ($positional.Count -ne 1) {
    Fail-Usage 'use 需要一个安装目录参数' '例如: feedstock-connector use "C:\Users\<you>\AppData\Local\feedstock-connector"'
  }
  $raw = [string]$positional[0]
  if ([string]::IsNullOrEmpty($raw)) {
    Fail-Usage 'use 的安装目录不能为空' '例如: feedstock-connector use "C:\Users\<you>\AppData\Local\feedstock-connector"'
  }
  if (-not [System.IO.Path]::IsPathRooted($raw)) {
    Fail-Usage "use 需要绝对路径安装目录: $raw" '请传入绝对路径，例如 feedstock-connector use "C:\Users\<you>\AppData\Local\feedstock-connector"'
  }
  $info = Get-InstallInfo -RawDir $raw -Strict $true -AllowRelative $false
  if (-not $info.Ok) {
    Write-Err "feedstock-connector: $($info.Error)"
    Write-Err "下一步: $($info.Hint)"
    exit 2
  }
  $w = Write-PointerFile -Target $info.Dir
  if (-not $w.Ok) {
    Write-Err "feedstock-connector: $($w.Error)"
    Write-Err '下一步: 请检查 %LOCALAPPDATA%\feedstock-connector 目录权限后重试；原指针未修改'
    exit 2
  }
  Write-Out "当前实例已设置为: $($info.Dir)"
  Write-Out "当前实例指针: $($w.Path)"
  Write-Out '下一步: feedstock-connector status'
  exit 0
}

# ---------------------------------------------------------------------------
# 参数校验
# ---------------------------------------------------------------------------
function Test-LogsArgs {
  param([string[]]$LogArgs)
  $i = 0
  while ($i -lt $LogArgs.Count) {
    $a = [string]$LogArgs[$i]
    if ($a -eq '--lines') {
      if ($i + 1 -ge $LogArgs.Count) {
        Fail-Usage 'logs --lines 需要一个非负整数' '例如: feedstock-connector logs --lines 100'
      }
      $v = [string]$LogArgs[$i + 1]
      if ($v -notmatch '^[0-9]+$') {
        Fail-Usage "logs --lines 需要非负整数: $v" '例如: feedstock-connector logs --lines 100'
      }
      $i += 2
    } elseif ($a -like '--lines=*') {
      $v = $a.Substring(8)
      if ($v -notmatch '^[0-9]+$') {
        Fail-Usage "logs --lines 需要非负整数: $v" '例如: feedstock-connector logs --lines 100'
      }
      $i += 1
    } elseif ($a -eq '-f' -or $a -eq '--follow') {
      $i += 1
    } else {
      Fail-Usage "logs 未知参数: $a" '用法: feedstock-connector logs [--lines N] [-f]'
    }
  }
}

function Test-UninstallArgs {
  param([string[]]$UninstallArgs)
  foreach ($a in $UninstallArgs) {
    if ($a -ne '--purge-data' -and $a -ne '--yes') {
      Fail-Usage "uninstall 未知参数: $a" '用法: feedstock-connector uninstall [--purge-data] [--yes]'
    }
  }
}

function Test-DownloadArgs {
  param([string[]]$DownloadArgs)
  $projectId = ''
  $fileId = ''
  $out = ''
  $sawProject = $false
  $sawFile = $false
  $sawOut = $false
  $i = 0
  while ($i -lt $DownloadArgs.Count) {
    $a = [string]$DownloadArgs[$i]
    if ($a -eq '--project-id') {
      if ($i + 1 -ge $DownloadArgs.Count) { Fail-Usage 'download --project-id 需要一个 UUID' '示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md' }
      $v = [string]$DownloadArgs[$i + 1]
      if ([string]::IsNullOrEmpty($v) -or $v.StartsWith('--')) { Fail-Usage 'download --project-id 需要一个 UUID' '示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md' }
      $projectId = $v; $sawProject = $true; $i += 2
    } elseif ($a -like '--project-id=*') {
      $projectId = $a.Substring('--project-id='.Length)
      if ([string]::IsNullOrEmpty($projectId)) { Fail-Usage 'download --project-id 不能为空' '示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md' }
      $sawProject = $true; $i += 1
    } elseif ($a -eq '--file-id') {
      if ($i + 1 -ge $DownloadArgs.Count) { Fail-Usage 'download --file-id 需要一个 UUID' '示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md' }
      $v = [string]$DownloadArgs[$i + 1]
      if ([string]::IsNullOrEmpty($v) -or $v.StartsWith('--')) { Fail-Usage 'download --file-id 需要一个 UUID' '示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md' }
      $fileId = $v; $sawFile = $true; $i += 2
    } elseif ($a -like '--file-id=*') {
      $fileId = $a.Substring('--file-id='.Length)
      if ([string]::IsNullOrEmpty($fileId)) { Fail-Usage 'download --file-id 不能为空' '示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md' }
      $sawFile = $true; $i += 1
    } elseif ($a -eq '--out') {
      if ($i + 1 -ge $DownloadArgs.Count) { Fail-Usage 'download --out 需要一个文件路径' '示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md' }
      $v = [string]$DownloadArgs[$i + 1]
      if ([string]::IsNullOrEmpty($v) -or $v.StartsWith('--')) { Fail-Usage 'download --out 需要一个文件路径' '示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md' }
      $out = $v; $sawOut = $true; $i += 2
    } elseif ($a -like '--out=*') {
      $out = $a.Substring('--out='.Length)
      if ([string]::IsNullOrEmpty($out)) { Fail-Usage 'download --out 必须是非空文件路径' '示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md' }
      $sawOut = $true; $i += 1
    } elseif ($a -eq '--force') {
      $i += 1
    } elseif ($a.StartsWith('-')) {
      Fail-Usage "download 未知参数: $a" '运行 feedstock-connector download --help 查看用法'
    } else {
      Fail-Usage "download 不接受位置参数: $a" '运行 feedstock-connector download --help 查看用法'
    }
  }
  if (-not $sawProject) { Fail-Usage 'download 需要 --project-id <uuid>' '示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md' }
  if (-not $sawFile) { Fail-Usage 'download 需要 --file-id <uuid>' '示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md' }
  if (-not $sawOut) { Fail-Usage 'download 需要 --out <目标文件路径>' '示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out .\report.md' }
  $uuidPattern = '^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
  if ($projectId -notmatch $uuidPattern -or $fileId -notmatch $uuidPattern) {
    Fail-Usage 'download 的项目/文件 ID 必须是 UUID' '请传入合法的 UUID 后重试: feedstock-connector download --help'
  }
  if ($out -match '[\x00-\x1f]') {
    Fail-Usage 'download --out 包含不允许的控制字符' '请改用不含控制字符的文件路径后重试'
  }
  if ($out -eq '.' -or $out -eq '..' -or $out.EndsWith('/') -or $out.EndsWith('\')) {
    Fail-Usage "download --out 必须是文件路径（不能是目录或以分隔符结尾）: $out" '请将 --out 改为具体文件路径后重试'
  }
  $leaf = [System.IO.Path]::GetFileName($out)
  if ([string]::IsNullOrEmpty($leaf) -or $leaf -eq '.' -or $leaf -eq '..') {
    Fail-Usage "download --out 必须是文件路径（不能是目录）: $out" '请将 --out 改为具体文件路径后重试'
  }
}

function Test-McpArgs {
  param([string[]]$McpArgs)
  if ($McpArgs.Count -eq 0) { Fail-Usage 'mcp 需要子命令 config' '示例: feedstock-connector mcp config [--client | --json]' }
  if ($McpArgs[0] -ne 'config') { Fail-Usage "mcp 未知子命令: $($McpArgs[0])" '示例: feedstock-connector mcp config [--client | --json]' }
  if ($McpArgs.Count -gt 1 -and $McpArgs[1] -ne '--client') { Fail-Usage "mcp config 未知参数: $($McpArgs[1])" '运行 feedstock-connector mcp --help 查看用法' }
  if ($McpArgs.Count -gt 2) { Fail-Usage "mcp config 未知参数: $($McpArgs[2])" '运行 feedstock-connector mcp --help 查看用法' }
}

# ---------------------------------------------------------------------------
# 入口
# ---------------------------------------------------------------------------
try {
  $CliArgs = @($args)
  $optHome = ''
  $optHomeSet = $false
  $optJson = $false
  $wantVersion = $false
  $i = 0
  while ($i -lt $CliArgs.Count) {
    $a = [string]$CliArgs[$i]
    if ($a -eq '--home') {
      if ($i + 1 -ge $CliArgs.Count) {
        Fail-Usage '--home 需要安装目录参数' '例如: feedstock-connector --home "C:\path\to\feedstock-connector" status'
      }
      $v = [string]$CliArgs[$i + 1]
      if ([string]::IsNullOrEmpty($v)) {
        Fail-Usage '--home 不能为空' '例如: feedstock-connector --home "C:\path\to\feedstock-connector" status'
      }
      $optHome = $v
      $optHomeSet = $true
      $i += 2
      continue
    }
    if ($a -like '--home=*') {
      $v = $a.Substring(7)
      if ([string]::IsNullOrEmpty($v)) {
        Fail-Usage '--home 不能为空' '例如: feedstock-connector --home="C:\path\to\feedstock-connector" status'
      }
      $optHome = $v
      $optHomeSet = $true
      $i += 1
      continue
    }
    if ($a -eq '--json') {
      $optJson = $true
      $i += 1
      continue
    }
    if ($a -eq '--help' -or $a -eq '-h') {
      Show-TotalHelp
      exit 0
    }
    if ($a -eq '--version') {
      # 继续扫描后续 --home，使 `--version --home <目录>` 输出该实例版本；其他多余参数一律拒绝。
      $wantVersion = $true
      $i += 1
      continue
    }
    if ($a -eq '--') {
      if ($wantVersion) { Fail-Usage '--version 不接受多余参数: --' '运行 feedstock-connector --help 查看用法' }
      Fail-Usage '未知参数: --' '运行 feedstock-connector --help 查看用法'
    }
    if ($a.StartsWith('-')) {
      if ($wantVersion) { Fail-Usage "--version 不接受多余参数: $a" '运行 feedstock-connector --help 查看用法' }
      Fail-Usage "未知参数: $a" '运行 feedstock-connector --help 查看用法'
    }
    if ($wantVersion) { Fail-Usage "--version 不接受多余参数: $a" '运行 feedstock-connector --help 查看用法' }
    break
  }

  if ($wantVersion) {
    Show-Version -HomeOpt $optHome -HomeSet $optHomeSet
    exit 0
  }

  if ($i -ge $CliArgs.Count) {
    Show-TotalHelp
    exit 0
  }

  $cmd = [string]$CliArgs[$i]
  $i++
  $rest = @()
  while ($i -lt $CliArgs.Count) {
    $rest += [string]$CliArgs[$i]
    $i++
  }

  if ($cmd -eq 'help') {
    if ($rest.Count -eq 0) {
      Show-TotalHelp
      exit 0
    }
    if ($rest.Count -eq 1) {
      $h = [string]$rest[0]
      if ($h -eq '--help' -or $h -eq '-h') {
        Show-CommandHelp -Command 'help'
        exit 0
      }
      if ($script:KnownCommands -contains $h) {
        Show-CommandHelp -Command $h
        exit 0
      }
      Write-Err "feedstock-connector: 未知命令: $h"
      Write-Err '下一步: 运行 feedstock-connector --help 查看可用命令'
      exit 2
    }
    Write-Err 'feedstock-connector: help 参数过多'
    Write-Err '下一步: 运行 feedstock-connector help <命令> 查看指定命令帮助'
    exit 2
  }

  if ($script:KnownCommands -notcontains $cmd) {
    Fail-Usage "未知命令: $cmd" '运行 feedstock-connector --help 查看可用命令'
  }

  # 扫描命令参数：提取 --home / --json / --help；-- 之后原样保留（供 setup/ingest 透传）。
  $cmdArgsList = New-Object System.Collections.ArrayList
  $literal = $false
  $j = 0
  while ($j -lt $rest.Count) {
    $a = [string]$rest[$j]
    if ($literal) {
      $null = $cmdArgsList.Add($a)
      $j++
      continue
    }
    if ($a -eq '--') {
      $literal = $true
      $null = $cmdArgsList.Add($a)
      $j++
      continue
    }
    if ($a -eq '--help' -or $a -eq '-h') {
      Show-CommandHelp -Command $cmd
      exit 0
    }
    if ($a -eq '--home') {
      if ($j + 1 -ge $rest.Count) {
        Fail-Usage '--home 需要安装目录参数' "例如: feedstock-connector --home \"C:\path\to\feedstock-connector\" $cmd"
      }
      $v = [string]$rest[$j + 1]
      if ([string]::IsNullOrEmpty($v)) {
        Fail-Usage '--home 不能为空' "例如: feedstock-connector --home \"C:\path\to\feedstock-connector\" $cmd"
      }
      $optHome = $v
      $optHomeSet = $true
      $j += 2
      continue
    }
    if ($a -like '--home=*') {
      $v = $a.Substring(7)
      if ([string]::IsNullOrEmpty($v)) {
        Fail-Usage '--home 不能为空' "例如: feedstock-connector --home=\"C:\path\to\feedstock-connector\" $cmd"
      }
      $optHome = $v
      $optHomeSet = $true
      $j++
      continue
    }
    if ($a -eq '--json') {
      $optJson = $true
      $j++
      continue
    }
    $null = $cmdArgsList.Add($a)
    $j++
  }
  $cmdArgs = @($cmdArgsList)

  if ($optJson -and ($cmd -notin @('status', 'info', 'download', 'mcp', 'ca'))) {
    Fail-Usage '--json 仅适用于 status、info、download、mcp config 与 ca 命令' "请去掉 --json，或运行 feedstock-connector $cmd --help 查看用法"
  }

  if ($cmd -eq 'status' -or $cmd -eq 'info' -or $cmd -eq 'start' -or $cmd -eq 'stop' -or $cmd -eq 'restart') {
    if ($cmdArgs.Count -gt 0) {
      Fail-Usage "$cmd 不接受参数: $($cmdArgs[0])" "运行 feedstock-connector $cmd --help 查看用法"
    }
  } elseif ($cmd -eq 'logs') {
    Test-LogsArgs -LogArgs $cmdArgs
  } elseif ($cmd -eq 'uninstall') {
    Test-UninstallArgs -UninstallArgs $cmdArgs
  } elseif ($cmd -eq 'use') {
    Invoke-Use -UseArgs $cmdArgs
  } elseif ($cmd -eq 'ingest') {
    if ($cmdArgs.Count -eq 0) {
      Fail-Usage 'ingest 需要参数（--request <文件>）' '例如: feedstock-connector ingest --request .\ingest-request.json'
    }
  } elseif ($cmd -eq 'download') {
    Test-DownloadArgs -DownloadArgs $cmdArgs
  } elseif ($cmd -eq 'mcp') {
    Test-McpArgs -McpArgs $cmdArgs
    if ($optJson -and ($cmdArgs -contains '--client')) {
      Fail-Usage 'mcp config 不能同时使用 --client 与 --json' '请只选择一种输出方式：--client 可直接粘贴到本机客户端，--json 用于诊断/自动化'
    }
  }

  $res = Resolve-Instance -Quiet $false -HomeOpt $optHome -HomeSet $optHomeSet
  if (-not $res.Ok) {
    exit 2
  }

  if ($cmd -eq 'download') {
    $tool = Join-Path $PSScriptRoot $script:AgentDownloadName
    if (-not (Test-Path -LiteralPath $tool -PathType Leaf)) {
      Write-Err ("缺少 agent 下载工具：" + $tool)
      exit 1
    }
    $toolArgs = @('--home', $res.Dir) + $cmdArgs
    if ($optJson) { $toolArgs += '--json' }
    & $tool @toolArgs
    $toolExit = $LASTEXITCODE
    if ($null -eq $toolExit) { $toolExit = 0 }
    exit $toolExit
  }
  if ($cmd -eq 'ingest') {
    $tool = Join-Path $PSScriptRoot $script:AgentIngestName
    if (-not (Test-Path -LiteralPath $tool -PathType Leaf)) {
      Write-Err ("缺少 agent 接入工具：" + $tool)
      exit 1
    }
    $toolArgs = @('--home', $res.Dir) + $cmdArgs
    & $tool @toolArgs
    $toolExit = $LASTEXITCODE
    if ($null -eq $toolExit) { $toolExit = 0 }
    exit $toolExit
  }

  $forward = @()
  if ($cmd -eq 'status' -or $cmd -eq 'info') {
    $forward += $cmd
    if ($optJson) { $forward += '--json' }
  } else {
    $forward += $cmd
    foreach ($x in $cmdArgs) { $forward += $x }
    if ($optJson -and ($cmd -eq 'download' -or $cmd -eq 'mcp' -or $cmd -eq 'ca')) { $forward += '--json' }
  }

  $control = Join-Path $res.Dir 'connector.cmd'
  $LASTEXITCODE = 0
  & $control @forward
  $code = $LASTEXITCODE
  if ($null -eq $code) { $code = 0 }
  exit $code
} catch {
  Write-Err ("feedstock-connector: 内部错误: " + $_.Exception.Message)
  exit 1
}

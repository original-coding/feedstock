#!/usr/bin/env bash
# feedstock-connector-managed: v1
# feedstock 连接器全局 CLI（由连接器安装器安装/更新到 PATH 目录，如 /usr/local/bin 或 ~/.local/bin）。
#
# 职责：只做实例选择与命令分发——
#   1. 解析 --home / FEEDSTOCK_CONNECTOR_HOME / 当前实例指针 / 默认安装目录；
#   2. 校验目标为合法安装（install.env + INSTALL_FORMAT=1 + INSTALL_KIND + 实例控制入口）；
#   3. download/ingest 调用同目录的 agent 工具；其他命令调用 <安装目录>/connector.sh；
#   4. 自身实现 help / --version / use（更新当前实例指针）。
# 不读取配置、PAT 或私钥，不打印任何秘密。
#
# 实例选择顺序：--home > FEEDSTOCK_CONNECTOR_HOME > 当前实例指针 > 默认安装目录。
# 当前实例指针：${XDG_CONFIG_HOME:-$HOME/.config}/feedstock-connector/current（目录 0700、文件 0600、单行绝对路径）。
# 默认安装目录：$HOME/.local/share/feedstock-connector。
set -uo pipefail

# 安装器把下一行的占位符替换为发布版本；未替换时 --version 回退到所选实例的 SOURCE_VERSION。
FEEDSTOCK_CONNECTOR_VERSION='@FEEDSTOCK_CONNECTOR_VERSION@'
# 拆开书写，避免安装器全局替换占位符时把“未替换检测”的比较值也改掉。
VERSION_PLACEHOLDER='@FEEDSTOCK_CONNECTOR''_VERSION@'

CLI_MARKER='# feedstock-connector-managed: v1'
VALID_KINDS='container standalone windows'
DEFAULT_SUBDIR='.local/share/feedstock-connector'
CONFIG_SUBDIR='feedstock-connector'
POINTER_NAME='current'
SELF_PATH="${BASH_SOURCE[0]}"
SELF_DIR="$(cd "$(dirname "$SELF_PATH")" 2>/dev/null && pwd -P || printf '%s' "$(dirname "$SELF_PATH")")"
AGENT_DOWNLOAD_TOOL="$SELF_DIR/feedstock-connector-download"
AGENT_INGEST_TOOL="$SELF_DIR/feedstock-connector-ingest"

OPT_HOME=''
OPT_HOME_SET=0
OPT_JSON=0
INSTANCE_DIR=''
POINTER_VALUE=''
POINTER_PATH=''
VALIDATED_INSTALL_DIR=''
RESOLVE_ERROR=''
RESOLVE_HINT=''
CMD_ARGS=()

# ---------------------------------------------------------------------------
# 基础输出
# ---------------------------------------------------------------------------
usage_error() {
  local msg="$1" hint="${2:-}"
  printf 'feedstock-connector: %s\n' "$msg" >&2
  if [ -n "$hint" ]; then printf '下一步: %s\n' "$hint" >&2; fi
  exit 2
}

# ---------------------------------------------------------------------------
# 帮助文本（中文；包含示例与 --home / --json 说明）
# ---------------------------------------------------------------------------
global_options_help() {
  cat <<'EOF'
全局参数:
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针（也可用环境变量 FEEDSTOCK_CONNECTOR_HOME）
  --json              JSON 输出（仅 status、info、download、mcp config、ca 支持；stdout 只输出 JSON）
  -h, --help          显示帮助
  --version           显示版本
EOF
}

print_total_help() {
  cat <<'EOF'
feedstock-connector — feedstock 连接器全局 CLI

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
  status [--json]                     查看当前实例状态（安装信息、进程状态、中心在线状态）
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
  use <安装目录>                      校验安装目录并设为当前实例（更新当前实例指针）
  uninstall [--purge-data] [--yes]    卸载当前实例（交互模式询问是否清除数据，默认保留 data/）
  help [命令]                         显示总帮助或指定命令帮助
  --version                           显示版本

实例选择:
  解析顺序: --home > 环境变量 FEEDSTOCK_CONNECTOR_HOME > 当前实例指针 > 默认安装目录
  当前实例指针: ${XDG_CONFIG_HOME:-~/.config}/feedstock-connector/current（目录 0700、文件 0600、单行绝对路径）
  默认安装目录: ~/.local/share/feedstock-connector
  --home 与 FEEDSTOCK_CONNECTOR_HOME 只临时选择实例，不修改当前实例指针；变更当前实例请用 use。

全局参数:
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针
  --json              JSON 输出（仅 status、info、download、mcp config、ca 支持；stdout 只输出 JSON）
  -h, --help          显示帮助
  --version           显示版本

说明:
  - 全局 CLI 只负责选择实例与转发命令；download/ingest 委托同目录 agent 工具，其他命令由实例目录内的 connector.sh 处理，不在此读取配置/PAT 或打印秘密。
  - download 需要连接器运行中；mcp config 离线输出本地 MCP 配置（HTTP 回环端口，默认 listen_port + 1；含敏感 PAT，按设计输出，勿写入日志或仓库）。
  - ca download/trust 在宿主侧执行（容器/独立包均可用，不要求连接器运行）：优先实例 <data>/secrets/ca.crt，缺失时从中心获取；ca trust 已信任不提示，未信任交互确认（默认是）或 --yes。
  - 安装目录须含 install.env（INSTALL_FORMAT=1、合法 INSTALL_KIND）与 connector.sh 实例控制入口。
  - 退出码: 帮助/版本为 0；未知命令、非法参数或实例校验失败为 2；命令退出码由实例控制入口透传。
  - 示例中的路径可按实际安装位置替换；完整文档见安装目录 app/docs/connector.md。
EOF
}

print_cmd_help() {
  local cmd="$1"
  case "$cmd" in
    status)
      cat <<'EOF'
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
  feedstock-connector --home /opt/feedstock-connector status --json

说明:
  - process_state 为 running|stopped|unknown；online 为 true|false|"unknown"。
  - 输出不包含 PAT、连接器凭据、私钥或证书内容。
EOF
      ;;
    info)
      cat <<'EOF'
用法: feedstock-connector info [--json] [--home <安装目录>]

查看当前实例的基本信息（安装类型、安装目录、配置/PAT 路径、中心地址、本地 MCP 地址与版本等）。

选项:
  --json    以 JSON 输出（stdout 只输出 JSON；不含秘密）
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector info
  feedstock-connector info --json
  feedstock-connector --home /opt/feedstock-connector info --json
EOF
      ;;
    setup)
      cat <<'EOF'
用法: feedstock-connector setup [setup 参数...] [--home <安装目录>]

运行或重新配置当前实例（中心地址、PAT、CA/TLS 等）。
setup 参数原样透传给实例控制入口（<安装目录>/connector.sh setup ...）；
若参数需以 -- 开头并避免被全局 CLI 识别，可放在 `--` 之后（`--` 及其后的参数原样透传）。

选项:
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针
  --                 其后参数原样透传给 setup

示例:
  feedstock-connector setup
  feedstock-connector setup --non-interactive --center-url https://center.example:8443
  feedstock-connector setup -- --non-interactive --center-url https://center.example:8443
  feedstock-connector --home /opt/feedstock-connector setup

说明:
  - setup 的详细参数（如 --center-url、--pat、--non-interactive、--mcp-port）由实例控制入口透传给连接器运行时。
  - 全局 CLI 不读取或打印 PAT；交互式输入由 setup 自身完成。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config 支持。
EOF
      ;;
    start)
      cat <<'EOF'
用法: feedstock-connector start [--home <安装目录>]

启动当前实例（容器版启动 Docker Compose；Linux 独立包以后台进程启动；Windows 复用托盘进程）。

选项:
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector start
  feedstock-connector --home /opt/feedstock-connector start
  feedstock-connector status --json

说明:
  - 启动不会删除 data/；启动后可用 feedstock-connector status 查看状态。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config 支持。
EOF
      ;;
    stop)
      cat <<'EOF'
用法: feedstock-connector stop [--home <安装目录>]

停止当前实例。stop 只停止进程/容器，不会删除 data/。

选项:
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector stop
  feedstock-connector --home /opt/feedstock-connector stop

说明:
  - 停止后数据保留；卸载时交互模式会询问是否清除数据（默认保留），自动化可用 uninstall --purge-data --yes。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config 支持。
EOF
      ;;
    restart)
      cat <<'EOF'
用法: feedstock-connector restart [--home <安装目录>]

重启当前实例（先停止再启动）。restart 不会删除 data/。

选项:
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector restart
  feedstock-connector --home /opt/feedstock-connector restart

说明:
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config 支持。
EOF
      ;;
    ingest)
      cat <<'EOF'
用法: feedstock-connector ingest --request <文件> [ingest 参数...] [--home <安装目录>]

通过当前实例提交本机接入请求（ingest）。该命令委托给同目录的 feedstock-connector-ingest；
参数与错误由 agent 接入工具给出。全局 CLI 不再提供 --pat/--pat-file 覆盖，PAT 由实例配置读取。

选项:
  --request <文件>    接入请求 JSON 文件（必填）
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector ingest --request ./ingest-request.json
  feedstock-connector --home /opt/feedstock-connector ingest --request ./ingest-request.json

说明:
  - 全局 CLI 只负责选择实例；请求文件、配置与 PAT 由 agent 接入工具读取。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config 支持。
EOF
      ;;
    download)
      cat <<'EOF'
用法: feedstock-connector download --project-id <uuid> --file-id <uuid> --out <目标文件路径> [--force] [--json] [--home <安装目录>]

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
  - 目标已存在且未加 --force、目标是目录或不是普通文件时失败；失败不破坏旧目标。
  - 只写 --out；不写连接器 data/，不调用一次性容器或 Docker。
  - 输出不包含 PAT、连接器凭据或 ticket；未就绪会给出 agent 工具的错误。
  - 全局参数: --home <安装目录> 临时选择实例；--json 适用于 status、info、download、mcp config。
EOF
      ;;
    mcp)
      cat <<'EOF'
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
  feedstock-connector --home /opt/feedstock-connector mcp config --client

说明:
  - 不要求连接器、Docker 或中心在线；从安装目录读取 install.env、connector.json、PAT 与 CA。
  - MCP 端口取自 connector.json 的 mcp_listen_port；未配置时按 listen_port + 1 推导（Linux 默认 9045，
    Windows 默认 9046）。MCP 端口只绑定 127.0.0.1，不受 listen_host 影响；mcp_listen_port 不得与
    listen_port 相同。
  - 客户端请求 Host 必须为 127.0.0.1:<mcp_port>、localhost:<mcp_port> 或 [::1]:<mcp_port>
    （大小写不敏感、端口精确）；缺失或其他 Host 返回 403 access.denied。
  - PAT 缺失/不可读/为空时退出 2 并提示先完成 setup；PAT 过期/撤销由中心在工具调用时校验。
  - 如客户端要求显式声明传输类型，可按其文档补 "type": "http"；字段名/结构不同时按客户端文档映射。
  - CA 字段（--json 的 ca_file、ca_fingerprint）保留供 CLI HTTPS 与手动 CA 信任（feedstock-connector
    ca trust）；MCP 走 HTTP 回环，无需 CA。
  - 输出含 PAT 明文，属于敏感信息：请勿写入日志或提交仓库。
  - 全局参数: --home <安装目录> 临时选择实例；--json 适用于 status、info、download、mcp config。
EOF
      ;;
    ca)
      cat <<'EOF'
用法: feedstock-connector ca download [--out <文件>] [--force] [--json] [--home <安装目录>]
      feedstock-connector ca trust [--yes] [--json] [--home <安装目录>]

获取/导出/信任部署 CA（宿主侧执行；不要求连接器运行；要求实例已完成 setup）。
CA 来源：优先实例 <data>/secrets/ca.crt；本地缺失时从实例配置中心 GET /api/v1/ca 获取，并用实例 CA 或系统信任校验 TLS。

  ca download     导出部署 CA 到本机文件；默认当前目录 feedstock-deployment-ca.crt
    --out <文件>  精确目标路径（父目录自动创建）；已存在默认失败
    --force       覆盖已存在目标（原子替换；符号链接目标替换链接本身，不写穿）
    --json        输出 JSON：ca_file、sha256、source（instance|center）、bytes

  ca trust        检查系统是否已信任；已信任输出 already_trusted 并退出 0（不提示、不修改）
    --yes         非交互安装（跳过确认）；Linux 非 root 以 sudo -n 尝试，失败给出手工命令并退出 1
    --json        输出 JSON：ca_file、ca_fingerprint、platform（linux）、trusted（布尔）、action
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
EOF
      ;;
    logs)
      cat <<'EOF'
用法: feedstock-connector logs [--lines N] [-f] [--home <安装目录>]

查看当前实例日志（容器日志或后台进程日志，由实例控制入口读取）。

选项:
  --lines N    显示最近 N 行（N 为非负整数）
  -f, --follow 持续跟踪日志输出（Ctrl-C 退出）
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针

示例:
  feedstock-connector logs
  feedstock-connector logs --lines 100
  feedstock-connector logs --lines 50 -f
  feedstock-connector --home /opt/feedstock-connector logs --lines 100

说明:
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config 支持。
EOF
      ;;
    use)
      cat <<'EOF'
用法: feedstock-connector use <安装目录> [--home <安装目录>]

校验目标为合法安装后，将其设为当前实例（原子更新当前实例指针）。
只更新当前实例指针，不修改安装内容；后续命令未指定 --home / FEEDSTOCK_CONNECTOR_HOME 时使用该实例。

选项:
  --home <安装目录>   不参与 use 的目标选择；临时指定实例请直接在各命令使用 --home

示例:
  feedstock-connector use "$HOME/.local/share/feedstock-connector"
  feedstock-connector use /opt/feedstock-connector
  feedstock-connector status

说明:
  - 安装目录必须是绝对路径，且不含符号链接；须含 install.env（INSTALL_FORMAT=1、合法 INSTALL_KIND）
    与 connector.sh。
  - 当前实例指针: ${XDG_CONFIG_HOME:-~/.config}/feedstock-connector/current（目录 0700、文件 0600）。
  - 校验或写入失败时退出 2，原指针保持不变。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config 支持。
EOF
      ;;
    uninstall)
      cat <<'EOF'
用法: feedstock-connector uninstall [--purge-data] [--yes] [--home <安装目录>]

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
  - 只删除带本项目 marker 的全局 CLI 文件；当前指针仅当指向本安装目录时才清除。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config 支持。
EOF
      ;;
    help)
      cat <<'EOF'
用法: feedstock-connector help [命令]

显示总帮助或指定命令的帮助。

示例:
  feedstock-connector help
  feedstock-connector help status
  feedstock-connector help ingest
  feedstock-connector --help

说明:
  - 也可使用 `feedstock-connector <命令> --help` 或 `-h` 查看指定命令帮助。
  - 全局参数: --home <安装目录> 临时选择实例；--json 仅 status、info、download、mcp config 支持。
EOF
      ;;
    *)
      printf 'feedstock-connector: 未知命令: %s\n' "$cmd" >&2
      return 2
      ;;
  esac
}

is_known_cmd() {
  case "${1:-}" in
    status|info|setup|start|stop|restart|ingest|download|mcp|ca|logs|use|uninstall|help) return 0 ;;
    *) return 1 ;;
  esac
}

print_version() {
  local v="$FEEDSTOCK_CONNECTOR_VERSION"
  if [ -z "$v" ] || [ "$v" = "$VERSION_PLACEHOLDER" ]; then
    v=""
    if resolve_instance 1; then
      v="$(env_file_get "$INSTANCE_DIR/install.env" SOURCE_VERSION || true)"
    fi
    [ -n "$v" ] || v='unknown'
  fi
  printf 'feedstock-connector %s\n' "$v"
}

# ---------------------------------------------------------------------------
# install.env 解析（容忍引号、转义、CRLF 与首行 UTF-8 BOM；不执行文件内容）
# ---------------------------------------------------------------------------
env_unquote() {
  local v="${1-}" out="" i=0 c n len
  if [ "${#v}" -ge 2 ] && [[ "$v" == \"*\" ]]; then
    v="${v:1:${#v}-2}"
    len=${#v}
    while [ "$i" -lt "$len" ]; do
      c="${v:i:1}"
      if [ "$c" = '\' ] && [ $((i + 1)) -lt "$len" ]; then
        n="${v:i+1:1}"
        case "$n" in
          '\') out+='\'; i=$((i + 2)); continue ;;
          '"') out+='"'; i=$((i + 2)); continue ;;
        esac
      fi
      if [ "$c" = '$' ] && [ "${v:i+1:1}" = '$' ]; then
        out+='$'
        i=$((i + 2))
        continue
      fi
      out+="$c"
      i=$((i + 1))
    done
    printf '%s' "$out"
  elif [ "${#v}" -ge 2 ] && [[ "$v" == \'*\' ]]; then
    printf '%s' "${v:1:${#v}-2}"
  else
    printf '%s' "$v"
  fi
}

env_file_get() {
  local file="$1" key="$2" line=""
  [ -f "$file" ] || return 0
  line="$(grep -m1 "^${key}=" "$file" 2>/dev/null || true)"
  if [ -z "$line" ]; then
    # 兼容首行 UTF-8 BOM（Windows 生成的 install.env）。
    line="$(head -n 1 "$file" 2>/dev/null | sed $'1s/^\xEF\xBB\xBF//' | grep -m1 "^${key}=" 2>/dev/null || true)"
  fi
  [ -n "$line" ] || return 0
  line="${line%$'\r'}"
  env_unquote "${line#*=}"
}

# ---------------------------------------------------------------------------
# 当前实例指针（读取 / 写入）
# ---------------------------------------------------------------------------
pointer_config_base() {
  if [ -n "${XDG_CONFIG_HOME:-}" ]; then
    case "$XDG_CONFIG_HOME" in
      /*) printf '%s' "$XDG_CONFIG_HOME" ;;
      *) return 1 ;;
    esac
  else
    [ -n "${HOME:-}" ] || return 1
    printf '%s/.config' "$HOME"
  fi
}

pointer_file_path() {
  local base
  base="$(pointer_config_base)" || return 1
  printf '%s/%s/%s' "$base" "$CONFIG_SUBDIR" "$POINTER_NAME"
}

set_resolve_error() {
  RESOLVE_ERROR="$1"
  RESOLVE_HINT="${2:-}"
  return 1
}

# 读取当前指针，成功设置 POINTER_VALUE。
# 返回 0=存在且合法；1=指针不存在（可回退默认目录）；2=指针存在但非法（已设置 RESOLVE_ERROR/HINT）。
read_pointer() {
  local ptr pdir dmode fmode raw bytes stripped
  ptr="$(pointer_file_path)" || {
    set_resolve_error "无法确定当前实例指针位置（请检查 HOME 与 XDG_CONFIG_HOME）" \
      "设置 HOME，或使用 --home <安装目录> 临时指定实例"
    return 2
  }
  pdir="$(dirname "$ptr")"
  if [ ! -e "$pdir" ] && [ ! -L "$pdir" ]; then
    return 1
  fi
  if [ -L "$pdir" ]; then
    set_resolve_error "当前实例指针目录是符号链接，已拒绝: $pdir" \
      "移除该符号链接后重新运行 feedstock-connector use <安装目录>，或使用 --home <安装目录> 临时指定实例"
    return 2
  fi
  if [ ! -d "$pdir" ]; then
    set_resolve_error "当前实例指针路径不是目录: $pdir" \
      "检查并移除该路径后重新运行 feedstock-connector use <安装目录>，或使用 --home <安装目录>"
    return 2
  fi
  if [ ! -e "$ptr" ] && [ ! -L "$ptr" ]; then
    return 1
  fi
  if [ -L "$ptr" ]; then
    set_resolve_error "当前实例指针是符号链接，已拒绝: $ptr" \
      "移除该符号链接后重新运行 feedstock-connector use <安装目录>，或使用 --home <安装目录>"
    return 2
  fi
  if [ ! -f "$ptr" ]; then
    set_resolve_error "当前实例指针不是普通文件: $ptr" \
      "移除该路径后重新运行 feedstock-connector use <安装目录>，或使用 --home <安装目录>"
    return 2
  fi
  dmode="$(stat -c '%a' "$pdir" 2>/dev/null || true)"
  fmode="$(stat -c '%a' "$ptr" 2>/dev/null || true)"
  if [ "$dmode" != "700" ]; then
    set_resolve_error "当前实例指针目录权限不安全（当前 ${dmode:-未知}，应为 700）: $pdir" \
      "运行 chmod 700 '$pdir'，或重新运行 feedstock-connector use <安装目录>"
    return 2
  fi
  if [ "$fmode" != "600" ]; then
    set_resolve_error "当前实例指针文件权限不安全（当前 ${fmode:-未知}，应为 600）: $ptr" \
      "运行 chmod 600 '$ptr'，或重新运行 feedstock-connector use <安装目录>"
    return 2
  fi
  if [ ! -O "$pdir" ] || [ ! -O "$ptr" ]; then
    set_resolve_error "当前实例指针目录或文件的属主不是当前用户，已拒绝: $ptr" \
      "请使用当前用户重新运行 feedstock-connector use <安装目录>，或使用 --home <安装目录> 临时指定实例"
    return 2
  fi
  bytes="$(wc -c <"$ptr" 2>/dev/null | tr -d ' ')"
  stripped="$(tr -d '\0' <"$ptr" 2>/dev/null | wc -c | tr -d ' ')"
  if [ "${bytes:-0}" != "${stripped:-0}" ]; then
    set_resolve_error "当前实例指针包含非法 NUL 字节: $ptr" \
      "重新运行 feedstock-connector use <安装目录>"
    return 2
  fi
  raw="$(cat "$ptr" 2>/dev/null; printf x)"
  raw="${raw%x}"
  raw="${raw%$'\n'}"
  if [ -z "$raw" ]; then
    set_resolve_error "当前实例指针内容为空: $ptr" \
      "重新运行 feedstock-connector use <安装目录>"
    return 2
  fi
  case "$raw" in
    *$'\n'*|*$'\r'*|*[[:cntrl:]]*)
      set_resolve_error "当前实例指针内容非法（必须是单行绝对路径）: $ptr" \
        "重新运行 feedstock-connector use <安装目录>"
      return 2
      ;;
  esac
  case "$raw" in
    /*) ;;
    *)
      set_resolve_error "当前实例指针不是绝对路径: $ptr" \
        "重新运行 feedstock-connector use <安装目录>"
      return 2
      ;;
  esac
  POINTER_VALUE="$raw"
  return 0
}

# 原子写入当前实例指针（目录 0700、文件 0600）。成功设置 POINTER_PATH。
write_pointer() {
  local target="$1" base dir ptr tmp
  POINTER_ERROR=''
  POINTER_PATH=''
  if [ -n "${XDG_CONFIG_HOME:-}" ]; then
    case "$XDG_CONFIG_HOME" in
      /*) base="$XDG_CONFIG_HOME" ;;
      *) POINTER_ERROR="XDG_CONFIG_HOME 必须是绝对路径: $XDG_CONFIG_HOME"; return 1 ;;
    esac
  else
    if [ -z "${HOME:-}" ]; then
      POINTER_ERROR="HOME 未设置，无法确定当前实例指针位置"
      return 1
    fi
    base="$HOME/.config"
  fi
  dir="$base/$CONFIG_SUBDIR"
  ptr="$dir/$POINTER_NAME"
  if [ -L "$dir" ]; then
    POINTER_ERROR="当前实例指针目录是符号链接，已拒绝覆盖: $dir"
    return 1
  fi
  if [ -e "$dir" ] && [ ! -d "$dir" ]; then
    POINTER_ERROR="当前实例指针路径不是目录: $dir"
    return 1
  fi
  if [ -d "$dir" ]; then
    if [ ! -O "$dir" ]; then
      POINTER_ERROR="当前实例指针目录的属主不是当前用户，已拒绝覆盖: $dir"
      return 1
    fi
  else
    mkdir -p "$dir" 2>/dev/null || { POINTER_ERROR="无法创建当前实例指针目录: $dir"; return 1; }
  fi
  chmod 700 "$dir" 2>/dev/null || { POINTER_ERROR="无法设置当前实例指针目录权限为 700: $dir"; return 1; }
  if [ -L "$ptr" ]; then
    POINTER_ERROR="当前实例指针文件是符号链接，已拒绝覆盖: $ptr"
    return 1
  fi
  if [ -e "$ptr" ] && [ ! -f "$ptr" ]; then
    POINTER_ERROR="当前实例指针不是普通文件: $ptr"
    return 1
  fi
  if [ -e "$ptr" ] && [ ! -O "$ptr" ]; then
    POINTER_ERROR="当前实例指针文件的属主不是当前用户，已拒绝覆盖: $ptr"
    return 1
  fi
  tmp="$(umask 077; mktemp "$dir/.current.XXXXXX" 2>/dev/null)" || {
    POINTER_ERROR="无法在指针目录创建临时文件: $dir"
    return 1
  }
  if ! printf '%s\n' "$target" >"$tmp" 2>/dev/null; then
    rm -f "$tmp"
    POINTER_ERROR="写入当前实例指针临时文件失败: $tmp"
    return 1
  fi
  if ! chmod 600 "$tmp" 2>/dev/null; then
    rm -f "$tmp"
    POINTER_ERROR="无法设置当前实例指针权限为 600: $tmp"
    return 1
  fi
  if ! mv -f "$tmp" "$ptr" 2>/dev/null; then
    rm -f "$tmp"
    POINTER_ERROR="更新当前实例指针失败: $ptr"
    return 1
  fi
  POINTER_PATH="$ptr"
  return 0
}

# ---------------------------------------------------------------------------
# 安装目录校验
# ---------------------------------------------------------------------------
# 规范化末尾斜杠（保留根 /）。
strip_trailing_slashes() {
  local p="$1"
  while [ "${p%/}" != "$p" ] && [ "$p" != "/" ]; do p="${p%/}"; done
  printf '%s' "$p"
}

# 校验安装目录。严格模式（strict=1，用于 use 与指针内容）：
#   要求绝对路径、非符号链接、路径本身规范（无 symlink 父级/..）且 install.env 非符号链接。
# 成功设置 VALIDATED_INSTALL_DIR / VALIDATED_KIND / VALIDATED_CONTROL。
check_install_dir() {
  local dir="$1" strict="${2:-0}" norm resolved envf fmt kind control
  RESOLVE_ERROR=''
  RESOLVE_HINT=''
  VALIDATED_INSTALL_DIR=''
  VALIDATED_KIND=''
  VALIDATED_CONTROL=''
  dir="$(strip_trailing_slashes "$dir")"
  if [ -z "$dir" ] || [ "$dir" = "/" ]; then
    set_resolve_error "安装目录非法: ${dir:-空}" "请传入连接器安装目录，例如 feedstock-connector use $HOME/.local/share/feedstock-connector"
    return 1
  fi
  case "$dir" in
    /*) ;;
    *)
      set_resolve_error "安装目录必须是绝对路径: $dir" "请传入绝对路径，例如 feedstock-connector use $HOME/.local/share/feedstock-connector"
      return 1
      ;;
  esac
  if [ "$strict" -eq 1 ]; then
    if [ -L "$dir" ]; then
      set_resolve_error "安装目录是符号链接，已拒绝: $dir" "请传入真实安装目录（不要使用符号链接）"
      return 1
    fi
    if [ ! -d "$dir" ]; then
      set_resolve_error "安装目录不存在或不是目录: $dir" "请确认安装目录，或重新安装连接器"
      return 1
    fi
    resolved="$(cd "$dir" 2>/dev/null && pwd -P)" || {
      set_resolve_error "无法访问安装目录: $dir" "请检查目录权限后重试"
      return 1
    }
    if [ "$resolved" != "$dir" ]; then
      set_resolve_error "安装目录路径包含符号链接或非规范路径，已拒绝: $dir（实际路径 $resolved）" \
        "请传入规范的真实绝对路径"
      return 1
    fi
  else
    if [ ! -d "$dir" ]; then
      set_resolve_error "安装目录不存在或不是目录: $dir" \
        "请确认安装目录；尚未安装时请先安装连接器，或用 --home <安装目录> 指定已有实例"
      return 1
    fi
    resolved="$(cd "$dir" 2>/dev/null && pwd -P)" || {
      set_resolve_error "无法访问安装目录: $dir" "请检查目录权限后重试"
      return 1
    }
  fi
  envf="$resolved/install.env"
  if [ "$strict" -eq 1 ] && [ -L "$envf" ]; then
    set_resolve_error "install.env 是符号链接，已拒绝: $envf" "请重新安装连接器或使用真实安装目录"
    return 1
  fi
  if [ ! -f "$envf" ]; then
    set_resolve_error "不是有效的 feedstock 连接器安装目录（缺少 install.env）: $resolved" \
      "请确认安装目录；或重新运行 feedstock-connector use <安装目录> 指定已有实例"
    return 1
  fi
  fmt="$(env_file_get "$envf" INSTALL_FORMAT)"
  if [ "$fmt" != "1" ]; then
    set_resolve_error "安装状态格式不受支持（INSTALL_FORMAT=${fmt:-空}，需要 1）: $resolved" \
      "请重新安装连接器，或改用其他安装目录（feedstock-connector use <安装目录>）"
    return 1
  fi
  kind="$(env_file_get "$envf" INSTALL_KIND)"
  case " $VALID_KINDS " in
    *" $kind "*) ;;
    *)
      set_resolve_error "安装状态缺少有效的 INSTALL_KIND（${kind:-空}，应为 container、standalone 或 windows）: $resolved" \
        "请重新安装连接器，或改用其他安装目录（feedstock-connector use <安装目录>）"
      return 1
      ;;
  esac
  control="$resolved/connector.sh"
  if [ ! -f "$control" ]; then
    set_resolve_error "缺少实例控制入口: $control" \
      "请重新安装连接器，或改用其他安装目录（feedstock-connector use <安装目录>）"
    return 1
  fi
  VALIDATED_INSTALL_DIR="$resolved"
  VALIDATED_KIND="$kind"
  VALIDATED_CONTROL="$control"
  return 0
}

# 解析实例：--home > FEEDSTOCK_CONNECTOR_HOME > 当前指针 > 默认安装目录。
# 成功设置 INSTANCE_DIR；quiet=1 时不打印错误（用于 --version 回退）。
resolve_instance() {
  local quiet="${1:-0}" target="" strict=0 rc=0 raw
  RESOLVE_ERROR=''
  RESOLVE_HINT=''
  INSTANCE_DIR=''
  POINTER_VALUE=''

  if [ "$OPT_HOME_SET" -eq 1 ]; then
    raw="$OPT_HOME"
    case "$raw" in
      /*) target="$raw" ;;
      *)
        if [ -d "$raw" ]; then
          target="$(cd "$raw" 2>/dev/null && pwd -P)" || target="$raw"
        else
          target="$(pwd -P)/$raw"
        fi
        ;;
    esac
    strict=0
  elif [ -n "${FEEDSTOCK_CONNECTOR_HOME:-}" ]; then
    raw="$FEEDSTOCK_CONNECTOR_HOME"
    case "$raw" in
      /*) target="$raw" ;;
      *)
        if [ -d "$raw" ]; then
          target="$(cd "$raw" 2>/dev/null && pwd -P)" || target="$raw"
        else
          target="$(pwd -P)/$raw"
        fi
        ;;
    esac
    strict=0
  else
    read_pointer || rc=$?
    if [ "$rc" -eq 0 ]; then
      target="$POINTER_VALUE"
      strict=1
    elif [ "$rc" -eq 2 ]; then
      if [ "$quiet" != "1" ]; then
        printf 'feedstock-connector: %s\n' "$RESOLVE_ERROR" >&2
        printf '下一步: %s\n' "${RESOLVE_HINT:-运行 feedstock-connector use <安装目录> 重新设置当前实例}" >&2
      fi
      return 1
    else
      if [ -z "${HOME:-}" ]; then
        if [ "$quiet" != "1" ]; then
          printf 'feedstock-connector: 无法确定默认安装目录（HOME 未设置）\n' >&2
          printf '下一步: 使用 --home <安装目录> 临时指定实例，或设置 HOME 后重试\n' >&2
        fi
        return 1
      fi
      target="$HOME/$DEFAULT_SUBDIR"
      strict=0
    fi
  fi

  if ! check_install_dir "$target" "$strict"; then
    if [ "$quiet" != "1" ]; then
      printf 'feedstock-connector: %s\n' "$RESOLVE_ERROR" >&2
      printf '下一步: %s\n' "${RESOLVE_HINT:-请确认安装目录}" >&2
    fi
    return 1
  fi
  INSTANCE_DIR="$VALIDATED_INSTALL_DIR"
  return 0
}

# ---------------------------------------------------------------------------
# 命令实现
# ---------------------------------------------------------------------------
handle_help() {
  if [ "$#" -eq 0 ]; then
    print_total_help
    return 0
  fi
  if [ "$#" -eq 1 ]; then
    case "$1" in
      --help|-h) print_cmd_help help; return 0 ;;
    esac
    if is_known_cmd "$1"; then
      print_cmd_help "$1"
      return 0
    fi
    printf 'feedstock-connector: 未知命令: %s\n' "$1" >&2
    printf '下一步: 运行 feedstock-connector --help 查看可用命令\n' >&2
    return 2
  fi
  printf 'feedstock-connector: help 参数过多\n' >&2
  printf '下一步: 运行 feedstock-connector help <命令> 查看指定命令帮助\n' >&2
  return 2
}

cmd_use() {
  local -a positional=()
  local raw target
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --)
        shift
        while [ "$#" -gt 0 ]; do positional+=("$1"); shift; done
        ;;
      -*) usage_error "use 未知参数: $1" "运行 feedstock-connector use --help 查看用法" ;;
      *) positional+=("$1"); shift ;;
    esac
  done
  if [ "${#positional[@]}" -ne 1 ]; then
    usage_error "use 需要一个安装目录参数" "例如: feedstock-connector use $HOME/.local/share/feedstock-connector"
  fi
  raw="${positional[0]}"
  if [ -z "$raw" ]; then
    usage_error "use 的安装目录不能为空" "例如: feedstock-connector use $HOME/.local/share/feedstock-connector"
  fi
  case "$raw" in
    /*) ;;
    *) usage_error "use 需要绝对路径安装目录: $raw" "请传入绝对路径，例如 feedstock-connector use $HOME/.local/share/feedstock-connector" ;;
  esac
  if ! check_install_dir "$raw" 1; then
    printf 'feedstock-connector: %s\n' "$RESOLVE_ERROR" >&2
    printf '下一步: %s\n' "${RESOLVE_HINT:-请确认安装目录}" >&2
    exit 2
  fi
  target="$VALIDATED_INSTALL_DIR"
  if ! write_pointer "$target"; then
    printf 'feedstock-connector: %s\n' "${POINTER_ERROR:-更新当前实例指针失败}" >&2
    printf '下一步: 请检查 %s 所在目录权限后重试；原指针未修改\n' "${XDG_CONFIG_HOME:-${HOME:-}/.config}" >&2
    exit 2
  fi
  printf '当前实例已设置为: %s\n' "$target"
  printf '当前实例指针: %s\n' "$POINTER_PATH"
  printf '下一步: feedstock-connector status\n'
  return 0
}

# 命令参数扫描：提取 --home / --json / --help；`--` 之后原样保留（供 setup/ingest 透传）。
scan_command_args() {
  local cmd="$1" literal=0
  shift
  CMD_ARGS=()
  while [ "$#" -gt 0 ]; do
    if [ "$literal" -eq 1 ]; then
      CMD_ARGS+=("$1")
      shift
      continue
    fi
    case "$1" in
      --)
        literal=1
        CMD_ARGS+=("$1")
        shift
        ;;
      --help|-h)
        print_cmd_help "$cmd"
        exit 0
        ;;
      --home)
        if [ "$#" -lt 2 ]; then
          usage_error "--home 需要安装目录参数" "例如: feedstock-connector --home /opt/feedstock-connector $cmd"
        fi
        if [ -z "$2" ]; then
          usage_error "--home 不能为空" "例如: feedstock-connector --home /opt/feedstock-connector $cmd"
        fi
        OPT_HOME="$2"
        OPT_HOME_SET=1
        shift 2
        ;;
      --home=*)
        OPT_HOME="${1#--home=}"
        if [ -z "$OPT_HOME" ]; then
          usage_error "--home 不能为空" "例如: feedstock-connector --home=/opt/feedstock-connector $cmd"
        fi
        OPT_HOME_SET=1
        shift
        ;;
      --json)
        OPT_JSON=1
        shift
        ;;
      *)
        CMD_ARGS+=("$1")
        shift
        ;;
    esac
  done
}

validate_no_args() {
  local cmd="$1"
  shift
  if [ "$#" -gt 0 ]; then
    usage_error "$cmd 不接受参数: $1" "运行 feedstock-connector $cmd --help 查看用法"
  fi
}

validate_logs_args() {
  local -a args=("$@")
  local i=0 n=${#args[@]} v
  while [ "$i" -lt "$n" ]; do
    case "${args[$i]}" in
      --lines)
        if [ $((i + 1)) -ge "$n" ]; then
          usage_error "logs --lines 需要一个非负整数" "例如: feedstock-connector logs --lines 100"
        fi
        v="${args[$((i + 1))]}"
        case "$v" in
          ''|*[!0-9]*) usage_error "logs --lines 需要非负整数: $v" "例如: feedstock-connector logs --lines 100" ;;
        esac
        i=$((i + 2))
        ;;
      --lines=*)
        v="${args[$i]#--lines=}"
        case "$v" in
          ''|*[!0-9]*) usage_error "logs --lines 需要非负整数: $v" "例如: feedstock-connector logs --lines 100" ;;
        esac
        i=$((i + 1))
        ;;
      -f|--follow)
        i=$((i + 1))
        ;;
      *)
        usage_error "logs 未知参数: ${args[$i]}" "用法: feedstock-connector logs [--lines N] [-f]"
        ;;
    esac
  done
}

validate_uninstall_args() {
  local a
  for a in "$@"; do
    case "$a" in
      --purge-data|--yes) ;;
      *)
        usage_error "uninstall 未知参数: $a" "用法: feedstock-connector uninstall [--purge-data] [--yes]"
        ;;
    esac
  done
}

validate_download_args() {
  local -a args=("$@")
  local i=0 n=${#args[@]} pid="" fid="" out="" saw_pid=0 saw_fid=0 saw_out=0 v
  while [ "$i" -lt "$n" ]; do
    case "${args[$i]}" in
      --project-id)
        if [ $((i + 1)) -ge "$n" ] || [ -z "${args[$((i + 1))]}" ] || [ "${args[$((i + 1))]#--}" != "${args[$((i + 1))]}" ]; then
          usage_error "download --project-id 需要一个 UUID" "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md"
        fi
        pid="${args[$((i + 1))]}"; saw_pid=1; i=$((i + 2))
        ;;
      --project-id=*)
        pid="${args[$i]#--project-id=}"
        [ -n "$pid" ] || usage_error "download --project-id 不能为空" "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md"
        saw_pid=1; i=$((i + 1))
        ;;
      --file-id)
        if [ $((i + 1)) -ge "$n" ] || [ -z "${args[$((i + 1))]}" ] || [ "${args[$((i + 1))]#--}" != "${args[$((i + 1))]}" ]; then
          usage_error "download --file-id 需要一个 UUID" "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md"
        fi
        fid="${args[$((i + 1))]}"; saw_fid=1; i=$((i + 2))
        ;;
      --file-id=*)
        fid="${args[$i]#--file-id=}"
        [ -n "$fid" ] || usage_error "download --file-id 不能为空" "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md"
        saw_fid=1; i=$((i + 1))
        ;;
      --out)
        if [ $((i + 1)) -ge "$n" ] || [ -z "${args[$((i + 1))]}" ] || [ "${args[$((i + 1))]#--}" != "${args[$((i + 1))]}" ]; then
          usage_error "download --out 需要一个文件路径" "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md"
        fi
        out="${args[$((i + 1))]}"; saw_out=1; i=$((i + 2))
        ;;
      --out=*)
        out="${args[$i]#--out=}"
        [ -n "$out" ] || usage_error "download --out 必须是非空文件路径" "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md"
        saw_out=1; i=$((i + 1))
        ;;
      --force)
        i=$((i + 1))
        ;;
      --)
        usage_error "download 未知参数: --" "运行 feedstock-connector download --help 查看用法"
        ;;
      -*)
        usage_error "download 未知参数: ${args[$i]}" "运行 feedstock-connector download --help 查看用法"
        ;;
      *)
        usage_error "download 不接受位置参数: ${args[$i]}" "运行 feedstock-connector download --help 查看用法"
        ;;
    esac
  done
  if [ "$saw_pid" -ne 1 ]; then
    usage_error "download 需要 --project-id <uuid>" "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md"
  fi
  if [ "$saw_fid" -ne 1 ]; then
    usage_error "download 需要 --file-id <uuid>" "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md"
  fi
  if [ "$saw_out" -ne 1 ]; then
    usage_error "download 需要 --out <目标文件路径>" "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md"
  fi
  for v in "$pid" "$fid"; do
    if ! [[ "$v" =~ ^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$ ]]; then
      usage_error "download 的项目/文件 ID 必须是 UUID: $v" "请传入合法的 UUID 后重试: feedstock-connector download --help"
    fi
  done
  case "$out" in
    *[[:cntrl:]]*) usage_error "download --out 包含不允许的控制字符" "请改用不含控制字符的文件路径后重试" ;;
    */|*'\\') usage_error "download --out 必须是文件路径（不能是目录或以分隔符结尾）: $out" "请将 --out 改为具体文件路径后重试" ;;
  esac
  v="${out##*/}"
  case "$v" in
    ''|.|..) usage_error "download --out 必须是文件路径（不能是目录）: $out" "请将 --out 改为具体文件路径后重试" ;;
  esac
}

validate_mcp_args() {
  local -a args=("$@")
  if [ "${#args[@]}" -eq 0 ]; then
    usage_error "mcp 需要子命令 config" "示例: feedstock-connector mcp config [--client | --json]"
  fi
  if [ "${args[0]}" != "config" ]; then
    usage_error "mcp 未知子命令: ${args[0]}" "示例: feedstock-connector mcp config [--client | --json]"
  fi
  local i=1 client=0
  while [ "$i" -lt "${#args[@]}" ]; do
    case "${args[$i]}" in
      --client)
        if [ "$client" -eq 1 ]; then
          usage_error "mcp config 重复参数: --client" "运行 feedstock-connector mcp --help 查看用法"
        fi
        client=1
        ;;
      *)
        usage_error "mcp config 未知参数: ${args[$i]}" "运行 feedstock-connector mcp --help 查看用法"
        ;;
    esac
    i=$((i + 1))
  done
  if [ "$client" -eq 1 ] && [ "$OPT_JSON" -eq 1 ]; then
    usage_error "mcp config 不能同时使用 --client 与 --json" "请只选择一种输出方式：--client 可直接粘贴到本机客户端，--json 用于诊断/自动化"
  fi
}

validate_ca_args() {
  local -a args=("$@")
  if [ "${#args[@]}" -eq 0 ]; then
    usage_error "ca 需要子命令 download 或 trust" "示例: feedstock-connector ca download --out ./feedstock-deployment-ca.crt | feedstock-connector ca trust --yes"
  fi
  case "${args[0]}" in
    download)
      local i=1 n=${#args[@]} out="" saw_out=0
      while [ "$i" -lt "$n" ]; do
        case "${args[$i]}" in
          --out)
            if [ $((i + 1)) -ge "$n" ] || [ -z "${args[$((i + 1))]}" ] || [ "${args[$((i + 1))]#--}" != "${args[$((i + 1))]}" ]; then
              usage_error "ca download --out 需要一个文件路径" "示例: feedstock-connector ca download --out ./feedstock-deployment-ca.crt"
            fi
            out="${args[$((i + 1))]}"; saw_out=1; i=$((i + 2))
            ;;
          --out=*)
            out="${args[$i]#--out=}"
            [ -n "$out" ] || usage_error "ca download --out 必须是非空文件路径" "示例: feedstock-connector ca download --out ./feedstock-deployment-ca.crt"
            saw_out=1; i=$((i + 1))
            ;;
          --force)
            i=$((i + 1))
            ;;
          --)
            usage_error "ca download 未知参数: --" "运行 feedstock-connector ca --help 查看用法"
            ;;
          -*)
            usage_error "ca download 未知参数: ${args[$i]}" "运行 feedstock-connector ca --help 查看用法"
            ;;
          *)
            usage_error "ca download 不接受位置参数: ${args[$i]}" "运行 feedstock-connector ca --help 查看用法"
            ;;
        esac
      done
      if [ "$saw_out" -eq 1 ]; then
        case "$out" in
          *[[:cntrl:]]*) usage_error "ca download --out 包含不允许的控制字符" "请改用不含控制字符的文件路径后重试" ;;
          */|*'\\') usage_error "ca download --out 必须是文件路径（不能是目录或以分隔符结尾）: $out" "请将 --out 改为具体文件路径后重试" ;;
        esac
        local base="${out##*/}"
        case "$base" in
          ''|.|..) usage_error "ca download --out 必须是文件路径（不能是目录）: $out" "请将 --out 改为具体文件路径后重试" ;;
        esac
      fi
      ;;
    trust)
      local i=1 n=${#args[@]}
      while [ "$i" -lt "$n" ]; do
        case "${args[$i]}" in
          --yes)
            i=$((i + 1))
            ;;
          --)
            usage_error "ca trust 未知参数: --" "运行 feedstock-connector ca --help 查看用法"
            ;;
          -*)
            usage_error "ca trust 未知参数: ${args[$i]}" "运行 feedstock-connector ca --help 查看用法"
            ;;
          *)
            usage_error "ca trust 不接受位置参数: ${args[$i]}" "运行 feedstock-connector ca --help 查看用法"
            ;;
        esac
      done
      ;;
    *)
      usage_error "ca 未知子命令: ${args[0]}" "示例: feedstock-connector ca download [--out <文件>] [--force] [--json] | feedstock-connector ca trust [--yes] [--json]"
      ;;
  esac
}

forward_to_control() {
  local cmd="$1"
  shift
  local control="$INSTANCE_DIR/connector.sh"
  local -a argv=()
  case "$cmd" in
    download)
      if [ ! -x "$AGENT_DOWNLOAD_TOOL" ]; then
        printf '错误：缺少 agent 下载工具：%s\n下一步：请重新安装连接器以安装该工具。\n' "$AGENT_DOWNLOAD_TOOL" >&2
        exit 1
      fi
      local -a tool_args=("$@")
      if [ "$OPT_JSON" -eq 1 ]; then tool_args+=(--json); fi
      exec "$AGENT_DOWNLOAD_TOOL" --home "$INSTANCE_DIR" "${tool_args[@]}"
      ;;
    ingest)
      if [ ! -x "$AGENT_INGEST_TOOL" ]; then
        printf '错误：缺少 agent 接入工具：%s\n下一步：请重新安装连接器以安装该工具。\n' "$AGENT_INGEST_TOOL" >&2
        exit 1
      fi
      exec "$AGENT_INGEST_TOOL" --home "$INSTANCE_DIR" "$@"
      ;;
  esac
  case "$cmd" in
    status|info)
      argv=("$cmd")
      if [ "$OPT_JSON" -eq 1 ]; then argv+=("--json"); fi
      ;;
    mcp|ca)
      argv=("$cmd" "$@")
      if [ "$OPT_JSON" -eq 1 ]; then argv+=("--json"); fi
      ;;
    *)
      argv=("$cmd" "$@")
      ;;
  esac
  if [ -x "$control" ]; then
    exec "$control" "${argv[@]}"
  fi
  # 控制入口存在但暂无执行位时仍可运行（校验只要求文件存在）；正常安装应为 0755。
  exec bash "$control" "${argv[@]}"
}

# ---------------------------------------------------------------------------
# 入口
# ---------------------------------------------------------------------------
main() {
  local cmd want_version=0
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --home)
        if [ "$#" -lt 2 ]; then
          usage_error "--home 需要安装目录参数" "例如: feedstock-connector --home /opt/feedstock-connector status"
        fi
        if [ -z "$2" ]; then
          usage_error "--home 不能为空" "例如: feedstock-connector --home /opt/feedstock-connector status"
        fi
        OPT_HOME="$2"
        OPT_HOME_SET=1
        shift 2
        ;;
      --home=*)
        OPT_HOME="${1#--home=}"
        if [ -z "$OPT_HOME" ]; then
          usage_error "--home 不能为空" "例如: feedstock-connector --home=/opt/feedstock-connector status"
        fi
        OPT_HOME_SET=1
        shift
        ;;
      --json)
        OPT_JSON=1
        shift
        ;;
      --help|-h)
        print_total_help
        exit 0
        ;;
      --version)
        # 继续向后扫描，使 --version 之后的 --home 也能生效（--home 任意位置）；其他参数一律拒绝。
        want_version=1
        shift
        ;;
      --)
        if [ "$want_version" -eq 1 ]; then
          usage_error "--version 不接受多余参数: --" "运行 feedstock-connector --help 查看用法"
        fi
        usage_error "未知参数: --" "运行 feedstock-connector --help 查看用法"
        ;;
      -*)
        if [ "$want_version" -eq 1 ]; then
          usage_error "--version 不接受多余参数: $1" "运行 feedstock-connector --help 查看用法"
        fi
        usage_error "未知参数: $1" "运行 feedstock-connector --help 查看用法"
        ;;
      *)
        if [ "$want_version" -eq 1 ]; then
          usage_error "--version 不接受多余参数: $1" "运行 feedstock-connector --help 查看用法"
        fi
        break
        ;;
    esac
  done

  if [ "$want_version" -eq 1 ]; then
    print_version
    exit 0
  fi

  if [ "$#" -eq 0 ]; then
    print_total_help
    exit 0
  fi
  cmd="$1"
  shift

  if [ "$cmd" = "help" ]; then
    handle_help "$@"
    exit $?
  fi
  if ! is_known_cmd "$cmd"; then
    usage_error "未知命令: $cmd" "运行 feedstock-connector --help 查看可用命令"
  fi

  scan_command_args "$cmd" "$@"

  if [ "$OPT_JSON" -eq 1 ]; then
    case "$cmd" in
      status|info|download|mcp|ca) ;;
      *) usage_error "--json 仅适用于 status、info、download、mcp config 与 ca 命令" "请去掉 --json，或运行 feedstock-connector $cmd --help 查看用法" ;;
    esac
  fi

  case "$cmd" in
    status|info|start|stop|restart)
      validate_no_args "$cmd" "${CMD_ARGS[@]}"
      ;;
    logs)
      validate_logs_args "${CMD_ARGS[@]}"
      ;;
    uninstall)
      validate_uninstall_args "${CMD_ARGS[@]}"
      ;;
    use)
      cmd_use "${CMD_ARGS[@]}"
      exit $?
      ;;
    ingest)
      if [ "${#CMD_ARGS[@]}" -eq 0 ]; then
        usage_error "ingest 需要参数（--request <文件>）" "例如: feedstock-connector ingest --request ./ingest-request.json"
      fi
      ;;
    download)
      validate_download_args ${CMD_ARGS[@]+"${CMD_ARGS[@]}"}
      ;;
    mcp)
      validate_mcp_args ${CMD_ARGS[@]+"${CMD_ARGS[@]}"}
      ;;
    ca)
      validate_ca_args ${CMD_ARGS[@]+"${CMD_ARGS[@]}"}
      ;;
    setup)
      ;;
    *)
      usage_error "未知命令: $cmd" "运行 feedstock-connector --help 查看可用命令"
      ;;
  esac

  if ! resolve_instance 0; then
    exit 2
  fi
  forward_to_control "$cmd" "${CMD_ARGS[@]}"
}

main "$@"

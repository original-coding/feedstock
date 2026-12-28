#!/usr/bin/env bash
# 安装/升级 feedstock 连接器（Linux 独立包：内置 Node 运行时，不依赖 Docker，不注册 systemd）。
#
# 解压发布包后运行本脚本（包内顶层 install-connector.sh）：
#   - 首次安装创建 <安装目录>/{app,data,connector.sh,install.env}，运行连接器 setup 配置中心地址/
#     CA/账户或 PAT/证书，并启动后台连接器服务（HTTPS 端口 + 独立的本地 MCP HTTP 回环端口；pid 与日志位于安装目录内）。
#   - 同目录重跑用于升级：保留 data/ 与已有连接器身份/PAT/证书，只替换 app/ 并重启服务；
#     缺少 data/connector.json 或使用 --reconfigure 时重新运行 setup。
#   - 同时安装全局 CLI `feedstock-connector` 并更新当前实例指针；后续启停、查看日志、卸载均通过
#     全局 CLI 或 <安装目录>/connector.sh 完成。
#   - 部署 CA 系统信任由安装器在宿主侧处理：先检查是否已信任（已信任不提示不安装）；未信任时交互确认
#     （默认是），非交互尝试安装（仅 root 或 sudo -n）；拒绝/失败/无权限时给出中文手工命令并继续完成安装。
#     安装器调用 setup 时传 --no-install-system-ca，由宿主统一处理，避免重复提示。
#   - 不打印密码、PAT、连接器凭据或私钥；setup 的交互/非交互参数通过 `--` 透传。
#
# 用法：
#   bash install-connector.sh [安装选项] [-- <setup 参数...>]
#   bash install-connector.sh --help
#
# 默认交互式：依次确认安装目录、连接器 HTTPS 端口、MCP HTTP 回环端口与首次安装/升级方式；setup 继续交互询问中心地址、CA、账户/PAT 等。
# 自动化请加 --non-interactive，并通过 `--` 传入 setup 所需参数：
#   bash install-connector.sh --non-interactive \
#     --install-dir "$HOME/.local/share/feedstock-connector" --port 9044 \
#     -- --center-url https://center.example:9043 --ca-fingerprint <sha256> --pat-file <pat.txt>
#
# 安装选项：
#   --install-dir <目录>    安装目录（默认 $HOME/.local/share/feedstock-connector）
#   --port <端口>           连接器 HTTPS 监听端口（默认 9044；升级时默认沿用已有端口）
#   --mcp-port <端口>       本地 MCP HTTP 回环端口（默认连接器端口 + 1，仅绑定 127.0.0.1；升级时默认沿用已有端口）
#   --trust-system-ca       显式将部署 CA 安装到宿主系统信任（不询问确认；非交互需 root 或 sudo -n）
#   --no-trust-system-ca    跳过宿主系统信任检查与安装（显式关闭；可稍后运行 feedstock-connector ca trust）
#   --reconfigure           已有安装上停止服务并重新运行 setup（保留 data/，默认沿用已有配置）
#   --non-interactive       非交互模式；setup 也以非交互运行（补默认 --public-fetch-url 与 --non-interactive）
#   --cli-dir <目录>        全局 CLI 安装目录（默认 root: /usr/local/bin；普通用户: $HOME/.local/bin）
#   --force-cli             全局 CLI 目标为其他程序文件时显式覆盖（不询问）
#   --                      其后的参数原样传给连接器 setup
#   -h, --help              显示本帮助
#
# 环境变量：
#   CONNECTOR_INSTALL_DIR / CONNECTOR_INSTALL_PORT / CONNECTOR_MCP_PORT /
#   CONNECTOR_INSTALL_NON_INTERACTIVE=1 / CONNECTOR_INSTALL_CLI_DIR / CONNECTOR_INSTALL_FORCE_CLI=1 /
#   CONNECTOR_INSTALL_TRUST_CA=1|0（显式安装/跳过宿主系统信任；未设置=默认自动检查/尝试）
# 说明：`--` 后的 --install-system-ca / --no-install-system-ca 会映射为宿主系统信任请求并剥离，
#       不会传入 setup（避免重复提示）。
#
# 完整文档见发布包内 docs/connector.md、docs/connector-setup.md。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}" 2>/dev/null || printf '%s' "${BASH_SOURCE[0]}")")" && pwd -P)"
SOURCE_ROOT="$SCRIPT_DIR"
DEFAULT_PORT=9044

[ -f "$SCRIPT_DIR/connector-ca-trust.sh" ] || { printf '错误：发布包缺少 CA 系统信任辅助库 connector-ca-trust.sh\n' >&2; exit 1; }
# shellcheck source=scripts/connector-ca-trust.sh
. "$SCRIPT_DIR/connector-ca-trust.sh"

# 运行期变量（由参数/环境解析后赋值）。
TARGET=""
APP_DIR=""
DATA_DIR=""
STATE_FILE=""
EFFECTIVE_PORT=""
SOURCE_VERSION=""
SOURCE_APP_VERSION=""
SOURCE_COMMIT=""
CLI_PATH=""
HAD_EXISTING=0
NEED_SETUP=0
RECONFIGURE=0
NON_INTERACTIVE=0
FORCE_CLI=0
SET_PORT=0
SET_MCP_PORT=0
SET_INSTALL_DIR=0
SET_CLI_DIR=0
CLI_TRUST_CA=""; SET_TRUST_CA=0; SEEN_TRUST_YES=0; SEEN_TRUST_NO=0
MAPPED_TRUST_CA=""; EFFECTIVE_TRUST_MODE="auto"
STAGE_APP=""
OLD_APP=""
SETUP_ARGS=()

log()  { printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*" >&2; }
ok()   { printf '  ok  %s\n' "$*" >&2; }
warn() { printf '  提示 %s\n' "$*" >&2; }
die() {
  printf '错误：%s\n' "$1" >&2
  if [ "$#" -ge 2 ] && [ -n "$2" ]; then printf '下一步：%s\n' "$2" >&2; fi
  exit 1
}
usage_error() {
  printf '错误：%s\n' "$1" >&2
  if [ "$#" -ge 2 ] && [ -n "$2" ]; then printf '下一步：%s\n' "$2" >&2; fi
  exit 2
}

print_help() {
  cat <<'HELP_EOF'
feedstock 连接器独立包安装器（Linux；内置 Node 运行时；无需 Docker，不注册 systemd）

用法:
  bash install-connector.sh [安装选项] [-- <setup 参数...>]
  bash install-connector.sh --help

安装选项:
  --install-dir <目录>    安装目录（默认 $HOME/.local/share/feedstock-connector；环境变量 CONNECTOR_INSTALL_DIR）
  --port <端口>           连接器 HTTPS 监听端口（默认 9044；环境变量 CONNECTOR_INSTALL_PORT；升级默认沿用已有端口）
  --mcp-port <端口>       本地 MCP HTTP 回环端口（默认连接器端口 + 1，仅绑定 127.0.0.1；环境变量
                          CONNECTOR_MCP_PORT；不得与连接器端口相同；升级默认沿用已有端口）
  --trust-system-ca       显式将部署 CA 安装到宿主系统信任（不询问确认；非交互需 root 或 sudo -n）
  --no-trust-system-ca    跳过宿主系统信任检查与安装（显式关闭；环境变量 CONNECTOR_INSTALL_TRUST_CA=0）
  --reconfigure           已有安装上停止服务并重新运行 setup（保留 data/，默认沿用已有配置）
  --non-interactive       非交互模式（环境变量 CONNECTOR_INSTALL_NON_INTERACTIVE=1）；setup 也以非交互运行，
                          未指定时自动补 --public-fetch-url https://localhost:<端口>/v1/files/content
  --cli-dir <目录>        全局 CLI 安装目录（默认 root: /usr/local/bin；普通用户: $HOME/.local/bin；
                          环境变量 CONNECTOR_INSTALL_CLI_DIR）
  --force-cli             全局 CLI 目标为其他程序文件时显式覆盖（不询问；环境变量 CONNECTOR_INSTALL_FORCE_CLI=1）
  --                      其后的参数原样传给连接器 setup
  -h, --help              显示本帮助

setup 参数（放在 `--` 之后，原样透传）:
  --center-url <url>            中心基地址
  --ca-fingerprint <sha256>     部署 CA 指纹（或 --ca-file <PEM>）
  --pat-file <文件>             已有 PAT 文件（或 --username 与 --password-file 登录创建/复用）
  --public-fetch-url <url>      对外取数地址（非交互默认 https://localhost:<端口>/v1/files/content）
  --install-system-ca           映射为宿主系统信任请求并从透传参数中剥离（等价于 --trust-system-ca）
  --no-install-system-ca        映射为跳过宿主系统信任并从透传参数中剥离（等价于 --no-trust-system-ca）
  以下参数由安装器管理，放在 `--` 之后会被拒绝：--install-dir、--config、--secrets-dir、--storage-dir、--listen-port、--mcp-port。

系统信任（默认行为）:
  - 先检查部署 CA 是否已受系统信任；已信任不提示不安装。未信任时交互确认（默认是），非交互尝试安装
    （仅 root 或 sudo -n，不等待密码）；拒绝/失败/无权限时给出中文手工命令并继续完成安装，不误报已安装。
  - 支持 Debian/Ubuntu、RHEL/Fedora、SUSE、Arch、Alpine；锚文件 feedstock-connector-ca.crt；不修改浏览器 NSS。
  - 安装器调用 setup 时统一传 --no-install-system-ca，由安装器在宿主侧处理；升级/无 setup 仍检查（CA 文件存在时）。
  - 系统信任模式（无本地 CA 文件）跳过并明确提示；可稍后运行 feedstock-connector ca trust。

安装布局:
  <安装目录>/
    app/              连接器运行时（dist/、runtime/、bin/、docs/、config.example.json）
    data/             connector.json、secrets/（PAT、CA、TLS 证书与私钥）、storage/
    connector.sh      实例控制入口（status/info/start/stop/restart/logs/setup/ingest/uninstall）
    install.env       安装状态（INSTALL_FORMAT=1、INSTALL_KIND=standalone、INSTALL_DIR、DATA_DIR、
                      CONNECTOR_PORT、MCP_PORT、SOURCE_VERSION、SOURCE_COMMIT、GLOBAL_CLI_PATH 等）
  ~/.config/feedstock-connector/current  当前实例指针（或 $XDG_CONFIG_HOME 下的同名路径）
  <cli-dir>/feedstock-connector          全局 CLI（任意目录可用；安装/升级自动更新当前实例指针）

首次安装与升级:
  - 首次安装：确认后运行 setup 配置连接器，随后启动后台服务并等待本地端口就绪。
  - 升级：对原安装目录重跑本脚本；data/ 保留并复用已有配置，只替换 app/ 并重启服务；
    未显式传 --cli-dir 时沿用 install.env 中记录的全局 CLI 位置；
    缺少 data/connector.json 或指定 --reconfigure 时重新运行 setup（保留 data/，默认沿用已有配置）。
  - 变更连接器 HTTPS 端口或 MCP 端口需要同时使用 --reconfigure 重新运行 setup。
  - 不注册 systemd；后台进程 pid 位于 <安装目录>/.run/connector.pid，日志位于 <安装目录>/logs/。

全局 CLI 与卸载:
  - 安装完成后可在任意目录运行：feedstock-connector status / start / stop / restart / logs /
    setup / ingest / uninstall。
  - 全局 CLI 目标已存在非本项目文件时：交互模式询问是否清空并替换（默认取消）；非交互模式拒绝并
    提示改用 --cli-dir 或 --force-cli。目标为目录或符号链接时不会静默覆盖。
  - 不在 PATH 时只打印 shell 配置命令，不自动修改 profile。
  - 卸载默认保留 data/；加 --purge-data 才删除数据；自动化需显式 --yes：
      feedstock-connector uninstall --yes
      feedstock-connector uninstall --purge-data --yes
    卸载仅删除本项目生成的全局 CLI（带 feedstock-connector-managed: v1 标记）与指向本实例的指针；
    当前指针指向其他安装时不会删除全局 CLI 或指针。

常用示例:
  # 首次安装（交互式确认，setup 交互询问）
  bash install-connector.sh --install-dir "$HOME/.local/share/feedstock-connector" --port 9044 --mcp-port 9045

  # 首次安装（自动化；非交互 setup 需通过 `--` 提供中心/CA/账户或 PAT 参数）
  bash install-connector.sh --non-interactive \
    --install-dir "$HOME/.local/share/feedstock-connector" --port 9044 \
    -- --center-url https://center.example:9043 --ca-fingerprint <sha256> --pat-file "$HOME/pat.txt"

  # 升级（保留 data/ 与现有配置）
  bash install-connector.sh --non-interactive --install-dir "$HOME/.local/share/feedstock-connector"

  # 升级并重新运行 setup（可修改证书/CA/PAT/连接器/端口；保留 data/）
  bash install-connector.sh --non-interactive --reconfigure --port 9045 --mcp-port 9046 \
    --install-dir "$HOME/.local/share/feedstock-connector"

  # 安装后检查状态、查看日志与卸载
  feedstock-connector status --json
  feedstock-connector logs --lines 100
  feedstock-connector start
  feedstock-connector uninstall

说明:
  - 交互式安装需要 TTY；自动化请加 --non-interactive。
  - 非交互模式未提供 --public-fetch-url 时默认使用 https://localhost:<端口>/v1/files/content；
    跨设备访问请显式传 --public-fetch-url。
  - 安装器不打印密码、PAT、连接器凭据或私钥；所有输出中的路径均不包含秘密。
HELP_EOF
}

# ---------------------------------------------------------------------------
# env 文件读写（与实例控制入口/安装辅助使用相同引号规则）
# ---------------------------------------------------------------------------

env_quote() {
  local v="${1-}"
  case "$v" in
    *$'\n'*|*$'\r'*) die "配置值包含换行，无法写入 env 文件" "请检查安装目录/CLI 路径是否包含换行字符。" ;;
  esac
  if [[ "$v" =~ ^[A-Za-z0-9_@%+=:,./?~-]*$ ]]; then
    printf '%s' "$v"
    return 0
  fi
  v="${v//\\/\\\\}"
  v="${v//\"/\\\"}"
  v="${v//\$/\$\$}"
  printf '"%s"' "$v"
}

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
  local file="$1" key="$2" line first=1
  [ -f "$file" ] || return 0
  while IFS= read -r line || [ -n "$line" ]; do
    if [ "$first" -eq 1 ]; then
      first=0
      line="${line#$'\xEF\xBB\xBF'}"
    fi
    line="${line%$'\r'}"
    case "$line" in
      "${key}="*)
        env_unquote "${line#*=}"
        return 0
        ;;
    esac
  done <"$file"
}

# ---------------------------------------------------------------------------
# 参数解析
# ---------------------------------------------------------------------------

parse_args() {
  local env_install="${CONNECTOR_INSTALL_DIR:-}"
  local env_port="${CONNECTOR_INSTALL_PORT:-}"
  local env_mcp_port="${CONNECTOR_MCP_PORT:-}"
  local env_cli="${CONNECTOR_INSTALL_CLI_DIR:-}"
  local cli_install="" cli_port="" cli_mcp_port="" cli_cli=""
  [ "${CONNECTOR_INSTALL_NON_INTERACTIVE:-0}" = "1" ] && NON_INTERACTIVE=1
  [ "${CONNECTOR_INSTALL_FORCE_CLI:-0}" = "1" ] && FORCE_CLI=1

  while [ "$#" -gt 0 ]; do
    case "$1" in
      --install-dir)
        [ "$#" -ge 2 ] || usage_error "--install-dir 需要目录" "示例：bash install-connector.sh --install-dir \"\$HOME/.local/share/feedstock-connector\""
        cli_install="$2"; SET_INSTALL_DIR=1; shift 2 ;;
      --install-dir=*)
        cli_install="${1#--install-dir=}"; SET_INSTALL_DIR=1; shift ;;
      --port)
        [ "$#" -ge 2 ] || usage_error "--port 需要端口" "示例：bash install-connector.sh --port 9044"
        cli_port="$2"; SET_PORT=1; shift 2 ;;
      --port=*)
        cli_port="${1#--port=}"; SET_PORT=1; shift ;;
      --mcp-port)
        [ "$#" -ge 2 ] || usage_error "--mcp-port 需要端口" "示例：bash install-connector.sh --mcp-port 9045"
        cli_mcp_port="$2"; SET_MCP_PORT=1; shift 2 ;;
      --mcp-port=*)
        cli_mcp_port="${1#--mcp-port=}"; SET_MCP_PORT=1; shift ;;
      --trust-system-ca) CLI_TRUST_CA="yes"; SET_TRUST_CA=1; SEEN_TRUST_YES=1; shift ;;
      --no-trust-system-ca) CLI_TRUST_CA="no"; SET_TRUST_CA=1; SEEN_TRUST_NO=1; shift ;;
      --reconfigure) RECONFIGURE=1; shift ;;
      --non-interactive) NON_INTERACTIVE=1; shift ;;
      --cli-dir)
        [ "$#" -ge 2 ] || usage_error "--cli-dir 需要目录" "示例：bash install-connector.sh --cli-dir \"\$HOME/.local/bin\""
        cli_cli="$2"; SET_CLI_DIR=1; shift 2 ;;
      --cli-dir=*)
        cli_cli="${1#--cli-dir=}"; SET_CLI_DIR=1; shift ;;
      --force-cli) FORCE_CLI=1; shift ;;
      --) shift; SETUP_ARGS=("$@"); break ;;
      -h|--help) print_help; exit 0 ;;
      -*) usage_error "未知参数: $1（运行 --help 查看用法；setup 参数请放在 -- 之后）" "示例：bash install-connector.sh --non-interactive --install-dir <目录> -- <setup 参数...>" ;;
      *) usage_error "未知位置参数: $1（运行 --help 查看用法；setup 参数请放在 -- 之后）" "示例：bash install-connector.sh --non-interactive --install-dir <目录> -- <setup 参数...>" ;;
    esac
  done

  if [ "$SET_INSTALL_DIR" -eq 1 ]; then
    [ -n "$cli_install" ] || usage_error "--install-dir 不能为空" "示例：bash install-connector.sh --install-dir \"\$HOME/.local/share/feedstock-connector\""
    env_install="$cli_install"
  fi
  if [ "$SET_PORT" -eq 1 ]; then
    [ -n "$cli_port" ] || usage_error "--port 不能为空" "示例：bash install-connector.sh --port $DEFAULT_PORT"
    env_port="$cli_port"
  fi
  if [ "$SET_MCP_PORT" -eq 1 ]; then
    [ -n "$cli_mcp_port" ] || usage_error "--mcp-port 不能为空" "示例：bash install-connector.sh --mcp-port 9045"
    env_mcp_port="$cli_mcp_port"
  fi
  if [ "$SET_CLI_DIR" -eq 1 ]; then
    [ -n "$cli_cli" ] || usage_error "--cli-dir 不能为空" "示例：bash install-connector.sh --cli-dir \"\$HOME/.local/bin\""
    env_cli="$cli_cli"
  fi

  if [ -z "$env_install" ]; then
    [ -n "${HOME:-}" ] || usage_error "未设置 HOME，无法确定默认安装目录" "请使用 --install-dir 指定安装目录。"
    env_install="$HOME/.local/share/feedstock-connector"
  fi
  RAW_INSTALL_DIR="$env_install"
  RAW_PORT="${env_port:-$DEFAULT_PORT}"
  RAW_MCP_PORT="$env_mcp_port"
  RAW_CLI_DIR="$env_cli"
  if [ "$SET_PORT" -eq 1 ] || [ -n "${CONNECTOR_INSTALL_PORT:-}" ]; then
    validate_port "$RAW_PORT" || usage_error "端口非法: $RAW_PORT" "请使用 --port 指定 1..65535 的整数端口（默认 $DEFAULT_PORT）。"
  fi
  if [ "$SET_MCP_PORT" -eq 1 ] || [ -n "${CONNECTOR_MCP_PORT:-}" ]; then
    validate_port "$RAW_MCP_PORT" || usage_error "MCP 端口非法: $RAW_MCP_PORT" "请使用 --mcp-port 指定 1..65535 的整数端口（默认连接器端口 + 1）。"
  fi
}

validate_port() {
  case "${1:-}" in
    ''|*[!0-9]*) return 1 ;;
  esac
  [ "$1" -ge 1 ] && [ "$1" -le 65535 ]
}

# 由实例控制入口管理的 setup 参数必须被拒绝，避免配置/数据目录与安装布局脱节。
# --install-system-ca/--no-install-system-ca 映射为宿主侧系统信任请求并从透传参数中剥离。
validate_setup_args() {
  local arg
  local -a filtered=()
  for arg in ${SETUP_ARGS[@]+"${SETUP_ARGS[@]}"}; do
    case "$arg" in
      --install-dir|--install-dir=*|--config|--config=*|--secrets-dir|--secrets-dir=*|--storage-dir|--storage-dir=*|--listen-port|--listen-port=*|--mcp-port|--mcp-port=*)
        usage_error "setup 参数 ${arg%%=*} 由安装器管理（数据目录固定为 <安装目录>/data，连接器端口由 --port 指定，MCP 端口由 --mcp-port 指定）" \
          "请去掉该参数后重试：bash install-connector.sh --install-dir <目录> --port <端口> --mcp-port <端口> -- <其他 setup 参数...>"
        ;;
      --install-system-ca)
        if [ "$MAPPED_TRUST_CA" = "no" ]; then
          usage_error "--install-system-ca 与 --no-install-system-ca 不能同时使用" "请只保留其中一个，或改用安装器选项 --trust-system-ca/--no-trust-system-ca。"
        fi
        MAPPED_TRUST_CA="yes"
        continue
        ;;
      --no-install-system-ca)
        if [ "$MAPPED_TRUST_CA" = "yes" ]; then
          usage_error "--install-system-ca 与 --no-install-system-ca 不能同时使用" "请只保留其中一个，或改用安装器选项 --trust-system-ca/--no-trust-system-ca。"
        fi
        MAPPED_TRUST_CA="no"
        continue
        ;;
      --install-system-ca=*|--no-install-system-ca=*)
        usage_error "setup 参数 ${arg%%=*} 不接受赋值形式: $arg" "请直接使用 --install-system-ca 或 --no-install-system-ca，且放在 -- 之后。"
        ;;
      *)
        filtered+=("$arg")
        ;;
    esac
  done
  SETUP_ARGS=(${filtered[@]+"${filtered[@]}"})
}

normalize_trust_mode() {
  case "${1:-}" in
    ''|auto) printf 'auto' ;;
    1|true|TRUE|yes|YES|on) printf 'yes' ;;
    0|false|FALSE|no|NO|off) printf 'no' ;;
    *) return 1 ;;
  esac
}

resolve_effective_trust_mode() {
  if [ "$SEEN_TRUST_YES" -eq 1 ] && [ "$SEEN_TRUST_NO" -eq 1 ]; then
    usage_error "--trust-system-ca 与 --no-trust-system-ca 不能同时使用" "请只保留其中一个。"
  fi
  local env_mode="auto"
  if [ -n "${CONNECTOR_INSTALL_TRUST_CA:-}" ]; then
    env_mode="$(normalize_trust_mode "$CONNECTOR_INSTALL_TRUST_CA")" || usage_error "CONNECTOR_INSTALL_TRUST_CA 非法: $CONNECTOR_INSTALL_TRUST_CA" "请使用 1 或 0，或不设置该环境变量（默认自动检查/尝试）。"
  fi
  if [ "$SET_TRUST_CA" -eq 1 ]; then
    EFFECTIVE_TRUST_MODE="$CLI_TRUST_CA"
  elif [ -n "${CONNECTOR_INSTALL_TRUST_CA:-}" ]; then
    EFFECTIVE_TRUST_MODE="$env_mode"
  elif [ -n "$MAPPED_TRUST_CA" ]; then
    EFFECTIVE_TRUST_MODE="$MAPPED_TRUST_CA"
  else
    EFFECTIVE_TRUST_MODE="auto"
  fi
}

setup_arg_present() {
  local name="$1" arg
  for arg in ${SETUP_ARGS[@]+"${SETUP_ARGS[@]}"}; do
    case "$arg" in
      "$name"|"$name"=*) return 0 ;;
    esac
  done
  return 1
}

# ---------------------------------------------------------------------------
# 发布包与版本
# ---------------------------------------------------------------------------

require_source_package() {
  local missing=() path
  for path in BUILD-INFO.json connector-control.sh connector-cli.sh connector-cli-install.sh connector-ca-trust.sh \
    feedstock-connector-download feedstock-connector-ingest \
    dist/cli.js dist/server.js dist/instance.js runtime/bin/node bin/feedstock-connector; do
    if [ ! -f "$SOURCE_ROOT/$path" ] && [ ! -x "$SOURCE_ROOT/$path" ]; then
      missing+=("$path")
    fi
  done
  if [ "${#missing[@]}" -gt 0 ]; then
    die "不是完整的连接器独立发布包（缺少：${missing[*]}）：$SOURCE_ROOT" \
      "请解压完整发布包后，在包目录内运行 install-connector.sh；或运行 bash install-connector.sh --help 查看用法。"
  fi
  [ -x "$SOURCE_ROOT/runtime/bin/node" ] || die "发布包内的 Node 运行时不可执行：$SOURCE_ROOT/runtime/bin/node" "请检查发布包解压权限，或重新解压完整发布包。"
}

detect_source_version() {
  local build_info="$SOURCE_ROOT/BUILD-INFO.json"
  local node="$SOURCE_ROOT/runtime/bin/node"
  local version="" release="" commit=""
  if [ -x "$node" ]; then
    read -r version release commit < <("$node" -e '
      try {
        const info = JSON.parse(require("node:fs").readFileSync(process.argv[1], "utf8"));
        process.stdout.write(`${info.version || ""} ${info.release_version || ""} ${info.commit || ""}`);
      } catch (err) {}
    ' "$build_info" 2>/dev/null || true) || true
  fi
  if [ -z "$version" ] && [ -f "$build_info" ]; then
    version="$(sed -n 's/^[[:space:]]*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$build_info" | head -n1)"
  fi
  if [ -z "$release" ] && [ -f "$build_info" ]; then
    release="$(sed -n 's/^[[:space:]]*"release_version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$build_info" | head -n1)"
  fi
  if [ -z "$commit" ] && [ -f "$build_info" ]; then
    commit="$(sed -n 's/^[[:space:]]*"commit"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$build_info" | head -n1)"
  fi
  if [[ ! "$version" =~ ^[A-Za-z0-9][A-Za-z0-9_.+-]*$ ]]; then
    die "发布包 BUILD-INFO.json 的版本号缺失或非法：${version:-空}" "请重新构建或获取完整发布包后重试。"
  fi
  if [[ ! "$commit" =~ ^[0-9a-f]{7,40}$ ]]; then
    commit="unknown"
  fi
  if [ -z "$release" ]; then
    if [ "$commit" = "unknown" ]; then release="$version"; else release="${version}-${commit:0:9}"; fi
  fi
  if [[ ! "$release" =~ ^[A-Za-z0-9][A-Za-z0-9_.+-]*$ ]]; then
    die "发布包 BUILD-INFO.json 的发布版本号缺失或非法：${release:-空}" "请重新构建或获取完整发布包后重试。"
  fi
  SOURCE_APP_VERSION="$version"
  SOURCE_VERSION="$release"
  SOURCE_COMMIT="$commit"
}

# ---------------------------------------------------------------------------
# 安装目录与已有安装状态
# ---------------------------------------------------------------------------

resolve_install_dir() {
  local raw="$1" parent base
  raw="${raw#"${raw%%[![:space:]]*}"}"
  raw="${raw%"${raw##*[![:space:]]}"}"
  [ -n "$raw" ] || usage_error "安装目录不能为空" "示例：--install-dir \"\$HOME/.local/share/feedstock-connector\""
  case "$raw" in
    *$'\n'*|*$'\r'*) usage_error "安装目录不能包含换行/回车字符" "请使用单行绝对路径。" ;;
  esac
  if [ -e "$raw" ] || [ -L "$raw" ]; then
    [ -d "$raw" ] || die "安装目录已存在但不是目录: $raw" "请改用新的安装目录，或清理该路径后重试。"
    TARGET="$(cd "$raw" && pwd -P)" || die "无法访问安装目录: $raw" "请检查目录权限后重试。"
  else
    parent="$(dirname "$raw")"
    base="$(basename "$raw")"
    mkdir -p "$parent" 2>/dev/null || die "无法创建安装目录的父目录: $parent" "请检查权限，或改用可写的 --install-dir。"
    parent="$(cd "$parent" && pwd -P)" || die "无法访问安装目录父目录: $parent" "请检查目录权限后重试。"
    TARGET="$parent/$base"
  fi
  [ "$TARGET" != "/" ] || die "安装目录不能是 /" "请改用普通可写目录。"
  APP_DIR="$TARGET/app"
  DATA_DIR="$TARGET/data"
  STATE_FILE="$TARGET/install.env"
}

has_container_markers() {
  [ -f "$TARGET/connector.env" ] || [ -f "$TARGET/app/docker/connector-compose.yaml" ]
}

load_existing_state() {
  HAD_EXISTING=0
  EX_PORT=""
  EX_CLI_PATH=""
  EX_INSTALLED_AT=""
  if [ -e "$STATE_FILE" ] || [ -L "$STATE_FILE" ]; then
    [ ! -L "$STATE_FILE" ] || die "安装状态文件是符号链接，拒绝使用: $STATE_FILE" "请改用新的安装目录重新安装。"
    [ -f "$STATE_FILE" ] || die "安装状态文件不是普通文件: $STATE_FILE" "请改用新的安装目录重新安装。"
    local fmt kind state_dir data_dir
    fmt="$(env_file_get "$STATE_FILE" INSTALL_FORMAT)"
    [ "$fmt" = "1" ] || usage_error "已有安装状态文件无效（INSTALL_FORMAT=${fmt:-空}）: $STATE_FILE" "请改用新的安装目录重新安装。"
    kind="$(env_file_get "$STATE_FILE" INSTALL_KIND)"
    case "$kind" in
      standalone)
        if has_container_markers; then
          usage_error "安装目录同时包含 container 形态文件，无法作为 standalone 安装升级: $TARGET" "请改用新的安装目录重新安装。"
        fi
        ;;
      container|windows)
        usage_error "目录已是 ${kind} 形态安装，不能在原目录切换为 standalone: $TARGET" "请改用新的安装目录；如确认不再需要原安装，请先用原控制入口卸载。"
        ;;
      '')
        if has_container_markers; then
          usage_error "目录包含 container 形态安装文件，不能在原目录安装 standalone: $TARGET" "请改用新的安装目录重新安装。"
        fi
        usage_error "已有安装缺少 INSTALL_KIND，无法识别为 standalone 安装: $TARGET" "请改用新的安装目录重新安装。"
        ;;
      *)
        usage_error "已有安装的 INSTALL_KIND 非法（${kind}）: $TARGET" "请改用新的安装目录重新安装。"
        ;;
    esac
    state_dir="$(env_file_get "$STATE_FILE" INSTALL_DIR)"
    if [ -n "$state_dir" ]; then
      local state_real
      state_real="$(cd "$state_dir" 2>/dev/null && pwd -P || true)"
      if [ -z "$state_real" ] || [ "$state_real" != "$TARGET" ]; then
        usage_error "已有安装的 INSTALL_DIR（$state_dir）与当前安装目录（$TARGET）不一致" "请使用原安装目录，或改用新的安装目录重新安装。"
      fi
    fi
    data_dir="$(env_file_get "$STATE_FILE" DATA_DIR)"
    [ -n "$data_dir" ] || data_dir="$(env_file_get "$STATE_FILE" CONNECTOR_DATA_DIR)"
    if [ -n "$data_dir" ]; then
      local data_real=""
      case "$data_dir" in
        /*) data_real="$(cd "$data_dir" 2>/dev/null && pwd -P || true)" ;;
      esac
      if [ "$data_dir" != "$DATA_DIR" ] && [ "$data_real" != "$DATA_DIR" ]; then
        usage_error "已有安装的数据目录位于安装目录之外（$data_dir），拒绝接管: $TARGET" "请使用原安装器管理该安装，或改用新的安装目录。"
      fi
    fi
    HAD_EXISTING=1
    EX_PORT="$(env_file_get "$STATE_FILE" CONNECTOR_PORT)"
    EX_MCP_PORT="$(env_file_get "$STATE_FILE" MCP_PORT)"
    EX_CLI_PATH="$(env_file_get "$STATE_FILE" GLOBAL_CLI_PATH)"
    EX_INSTALLED_AT="$(env_file_get "$STATE_FILE" INSTALLED_AT)"
  fi

  if [ "$HAD_EXISTING" -eq 0 ] && [ -d "$TARGET" ]; then
    if has_container_markers; then
      usage_error "目标目录包含 container 形态安装文件，不能安装 standalone: $TARGET" "请改用新的安装目录。"
    fi
    local entry base
    for entry in "$TARGET"/* "$TARGET"/.[!.]* "$TARGET"/..?*; do
      [ -e "$entry" ] || [ -L "$entry" ] || continue
      base="$(basename "$entry")"
      case "$base" in
        app|data|logs|.run|skills|.app.new.*|.app.old.*|.tmp-install.*|.skills.new.*|.skills.old.*|connector-ca-trust.sh) ;;
        *) usage_error "目标目录非空且不是已有 standalone 安装: $TARGET（发现 $base）" "请改用空目录，或清理现有文件后重试。" ;;
      esac
    done
  fi
}

compute_effective_port() {
  if [ "$HAD_EXISTING" -eq 1 ]; then
    EFFECTIVE_PORT="${EX_PORT:-$DEFAULT_PORT}"
  else
    EFFECTIVE_PORT="$RAW_PORT"
  fi
  [ "$SET_PORT" -eq 1 ] && EFFECTIVE_PORT="$RAW_PORT"
  [ -n "$EFFECTIVE_PORT" ] || EFFECTIVE_PORT="$DEFAULT_PORT"
  validate_port "$EFFECTIVE_PORT" || usage_error "端口非法: $EFFECTIVE_PORT" "请使用 --port 指定 1..65535 的整数端口（默认 $DEFAULT_PORT）。"
}

# 端口占用预检（/dev/tcp 连接探测；不支持的 Bash 环境下静默跳过，由 setup/启动再校验）。
port_in_use() { # host port
  local host="$1" port="$2"
  case "$host" in
    0.0.0.0|::|''|localhost|::1) host="127.0.0.1" ;;
  esac
  (exec 3<>"/dev/tcp/$host/$port") 2>/dev/null || return 1
  exec 3>&- 3<&-
  return 0
}

derive_existing_mcp_port() { # sets EXISTING_MCP_PORT (empty when not derivable)
  EXISTING_MCP_PORT=""
  [ "$HAD_EXISTING" -eq 1 ] || return 0
  local candidate=""
  if [ -f "$DATA_DIR/connector.json" ]; then
    candidate="$(sed -n 's/.*"mcp_listen_port"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\).*/\1/p' "$DATA_DIR/connector.json" 2>/dev/null | head -n1)"
    if [ -n "$candidate" ] && { ! validate_port "$candidate" || [ "$candidate" = "$EX_PORT" ]; }; then
      candidate=""
    fi
  fi
  if [ -z "$candidate" ] && [ -n "$EX_MCP_PORT" ] && validate_port "$EX_MCP_PORT" && [ "$EX_MCP_PORT" != "$EX_PORT" ]; then
    candidate="$EX_MCP_PORT"
  fi
  if [ -z "$candidate" ]; then
    local base="${EX_PORT:-$DEFAULT_PORT}"
    if validate_port "$base" && [ "$base" -lt 65535 ]; then
      candidate=$((base + 1))
    fi
  fi
  EXISTING_MCP_PORT="$candidate"
}

compute_effective_mcp_port() {
  local candidate="" cfg_mcp=""
  derive_existing_mcp_port
  if [ "$SET_MCP_PORT" -eq 1 ]; then
    candidate="$RAW_MCP_PORT"
  elif [ -n "${CONNECTOR_MCP_PORT:-}" ]; then
    candidate="${CONNECTOR_MCP_PORT}"
  elif [ "$HAD_EXISTING" -eq 1 ]; then
    candidate="$EXISTING_MCP_PORT"
  elif [ -f "$DATA_DIR/connector.json" ]; then
    # 从保留的 data/ 重装（install.env 已随卸载移除但 connector.json 仍在）：沿用已保存的 MCP 端口，
    # 避免静默回落到 listen_port + 1。显式 --mcp-port / CONNECTOR_MCP_PORT 优先。
    cfg_mcp="$(sed -n 's/.*"mcp_listen_port"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\).*/\1/p' "$DATA_DIR/connector.json" 2>/dev/null | head -n1)"
    if [ -n "$cfg_mcp" ] && validate_port "$cfg_mcp" && [ "$cfg_mcp" != "$EFFECTIVE_PORT" ]; then
      candidate="$cfg_mcp"
    fi
  fi
  if [ -z "$candidate" ]; then
    if [ "$EFFECTIVE_PORT" -lt 65535 ]; then
      candidate=$((EFFECTIVE_PORT + 1))
    else
      usage_error "无法推导 MCP 端口：listen_port=${EFFECTIVE_PORT} 时 listen_port + 1 超出 1..65535" "请使用 --mcp-port 指定 1..65535 且不同于连接器端口的 MCP 端口。"
    fi
  fi
  if [ "$candidate" = "$EFFECTIVE_PORT" ] && [ "$SET_MCP_PORT" -eq 0 ] && [ -z "${CONNECTOR_MCP_PORT:-}" ] && [ "$EFFECTIVE_PORT" -lt 65535 ]; then
    # 已保存的 MCP 端口与新连接器端口冲突且未显式指定时，按 listen_port + 1 推导。
    candidate=$((EFFECTIVE_PORT + 1))
  fi
  validate_port "$candidate" || usage_error "MCP 端口非法: $candidate" "请使用 --mcp-port 指定 1..65535 的整数端口（默认连接器端口 + 1）。"
  if [ "$candidate" = "$EFFECTIVE_PORT" ]; then
    usage_error "MCP 端口不能与连接器端口相同: $candidate" "请使用 --mcp-port 指定不同端口（默认连接器端口 + 1）。"
  fi
  EFFECTIVE_MCP_PORT="$candidate"
}

preflight_listen_ports() {
  # 仅首次安装预检：升级/重新配置由 setup 在停服后预检两端口，或启动失败时明确报错。
  [ "$HAD_EXISTING" -eq 1 ] && return 0
  if port_in_use 127.0.0.1 "$EFFECTIVE_PORT"; then
    usage_error "连接器端口 $EFFECTIVE_PORT 已被占用" "请停止占用该端口的进程，或使用 --port 选择其他端口。"
  fi
  if port_in_use 127.0.0.1 "$EFFECTIVE_MCP_PORT"; then
    usage_error "MCP 端口 $EFFECTIVE_MCP_PORT 已被占用" "请停止占用该端口的进程，或使用 --mcp-port 选择其他端口。"
  fi
}

# ---------------------------------------------------------------------------
# 交互确认
# ---------------------------------------------------------------------------

prompt_interactive() {
  local ans=""
  printf 'feedstock 连接器独立包安装器（Linux）\n' >&2
  printf '安装目录 [%s]: ' "$TARGET" >&2
  IFS= read -r ans || die "读取输入失败" "请在交互式终端中运行，或追加 --non-interactive 与所需参数。"
  if [ -n "$ans" ] && [ "$ans" != "$TARGET" ]; then
    resolve_install_dir "$ans"
    load_existing_state
  fi

  compute_effective_port
  printf '连接器 HTTPS 端口 [%s]: ' "$EFFECTIVE_PORT" >&2
  IFS= read -r ans || die "读取输入失败" "请在交互式终端中运行，或追加 --non-interactive 与所需参数。"
  if [ -n "$ans" ] && [ "$ans" != "$EFFECTIVE_PORT" ]; then
    validate_port "$ans" || usage_error "端口非法: $ans" "请输入 1..65535 的整数端口，或直接回车使用默认值。"
    EFFECTIVE_PORT="$ans"
  fi

  compute_effective_mcp_port
  local mcp_default="$EFFECTIVE_MCP_PORT" candidate=""
  while :; do
    printf '本地 MCP HTTP 回环端口 [%s]: ' "$mcp_default" >&2
    IFS= read -r ans || die "读取输入失败" "请在交互式终端中运行，或追加 --non-interactive 与所需参数。"
    candidate="${ans:-$mcp_default}"
    if ! validate_port "$candidate"; then
      printf 'MCP 端口非法：%s（需要 1..65535 的整数），请重试。\n' "$candidate" >&2
      continue
    fi
    if [ "$candidate" = "$EFFECTIVE_PORT" ]; then
      printf 'MCP 端口不能与连接器端口相同（%s），请重试。\n' "$EFFECTIVE_PORT" >&2
      continue
    fi
    if [ "$HAD_EXISTING" -eq 1 ] && [ "$candidate" = "$mcp_default" ]; then
      # 升级/重配置时该端口由本实例的旧服务占用，停服后即释放；沿用已保存/默认端口直接确认，
      # 不把自身占用误判为冲突。其他进程占用仍由停服后的 setup 预检或启动报错兜底。
      EFFECTIVE_MCP_PORT="$candidate"
      break
    fi
    if port_in_use 127.0.0.1 "$candidate"; then
      printf 'MCP 端口 %s 已被占用，请重试或先停止占用进程。\n' "$candidate" >&2
      continue
    fi
    EFFECTIVE_MCP_PORT="$candidate"
    break
  done

  if [ "$HAD_EXISTING" -eq 1 ]; then
    if [ "$RECONFIGURE" -eq 1 ]; then
      printf '已有安装将停服后重新运行 setup（--reconfigure）；数据目录保留。\n' >&2
    else
      printf '\n检测到已有安装: %s\n' "$TARGET" >&2
      printf '  1) 升级并复用现有配置（保留 data/，不重新运行 setup；默认）\n' >&2
      printf '  2) 升级并重新运行 setup（默认沿用 data/ 中已有配置，可修改证书/CA/PAT/连接器）\n' >&2
      printf '  3) 取消\n' >&2
      printf '请选择 [1]: ' >&2
      IFS= read -r ans || die "读取输入失败" "请在交互式终端中运行，或追加 --non-interactive 与所需参数。"
      case "${ans:-1}" in
        1) ;;
        2) RECONFIGURE=1 ;;
        3) printf '已取消，未做任何更改。\n' >&2; exit 1 ;;
        *) die "无效选择: $ans" "请重新运行安装器并选择 1、2 或 3。" ;;
      esac
    fi
  else
    printf '\n将首次安装 feedstock 连接器：\n' >&2
    printf '  安装目录  %s\n' "$TARGET" >&2
    printf '  监听端口  %s\n' "$EFFECTIVE_PORT" >&2
    printf '  MCP 端口  %s（HTTP 回环，仅 127.0.0.1）\n' "$EFFECTIVE_MCP_PORT" >&2
    printf '  首次安装会运行 setup；setup 将询问中心地址、CA 指纹/文件、数据源账户/PAT 与对外取数地址。\n' >&2
    printf '确认开始？[Y/n]: ' >&2
    IFS= read -r ans || die "读取输入失败" "请在交互式终端中运行，或追加 --non-interactive 与所需参数。"
    case "${ans:-y}" in
      y|Y|yes|YES|Yes|是) ;;
      n|N|no|NO|否) printf '已取消，未做任何更改。\n' >&2; exit 1 ;;
      *) die "无效选择: $ans" "请重新运行安装器并输入 y 或 n。" ;;
    esac
  fi
}

# ---------------------------------------------------------------------------
# 全局 CLI 预检/安装
# ---------------------------------------------------------------------------

preflight_global_cli() {
  local -a args=(check --template "$SOURCE_ROOT/connector-cli.sh" --download-tool "$SOURCE_ROOT/feedstock-connector-download" --ingest-tool "$SOURCE_ROOT/feedstock-connector-ingest")
  [ -n "$RAW_CLI_DIR" ] && args+=(--cli-dir "$RAW_CLI_DIR")
  [ "$FORCE_CLI" -eq 1 ] && args+=(--force-cli)
  local out="" rc=0
  set +e
  out="$(bash "$SOURCE_ROOT/connector-cli-install.sh" "${args[@]}" 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 2 ] || { [ "$rc" -eq 3 ] && [ "$NON_INTERACTIVE" -eq 1 ]; }; then
    [ -n "$out" ] && printf '%s\n' "$out" >&2
    printf '错误：全局 CLI 安装位置检查失败（退出码 %s）；尚未修改安装目录。\n' "$rc" >&2
    exit "$rc"
  fi
}

install_global_cli() {
  local -a args=(install --template "$SOURCE_ROOT/connector-cli.sh" --install-dir "$TARGET" --version "$SOURCE_VERSION" --download-tool "$SOURCE_ROOT/feedstock-connector-download" --ingest-tool "$SOURCE_ROOT/feedstock-connector-ingest")
  [ -n "$RAW_CLI_DIR" ] && args+=(--cli-dir "$RAW_CLI_DIR")
  [ "$FORCE_CLI" -eq 1 ] && args+=(--force-cli)
  [ "$NON_INTERACTIVE" -eq 1 ] && args+=(--non-interactive)
  local out="" rc=0
  set +e
  out="$(bash "$SOURCE_ROOT/connector-cli-install.sh" "${args[@]}")"
  rc=$?
  set -e
  if [ "$rc" -ne 0 ]; then
    printf '错误：全局 CLI 安装失败（退出码 %s）；连接器尚未完成配置与服务启动。\n' "$rc" >&2
    printf '下一步：按上面的提示处理后，重新运行本安装器（例如改用 --cli-dir <目录> 或追加 --force-cli）。\n' >&2
    exit "$rc"
  fi
  CLI_PATH="$(printf '%s' "$out" | tr -d '\r\n')"
  if [ -z "$CLI_PATH" ]; then
    CLI_PATH="$(env_file_get "$STATE_FILE" GLOBAL_CLI_PATH)"
  fi
  [ -n "$CLI_PATH" ] || die "全局 CLI 安装辅助未返回安装路径" "请检查安装目录的 install.env（GLOBAL_CLI_PATH）与当前实例指针后重试。"
}

# ---------------------------------------------------------------------------
# 安装文件写入
# ---------------------------------------------------------------------------

write_connector_script() {
  local tmp="$TARGET/connector.sh.tmp.$$"
  local helper_tmp="$TARGET/connector-ca-trust.sh.tmp.$$"
  cp "$SOURCE_ROOT/connector-control.sh" "$tmp" || die "复制实例控制入口失败: $tmp" "请检查安装目录权限后重试。"
  chmod 0755 "$tmp" || { rm -f "$tmp"; die "设置实例控制入口权限失败: $tmp" "请检查安装目录权限后重试。"; }
  mv -f "$tmp" "$TARGET/connector.sh" || { rm -f "$tmp"; die "写入实例控制入口失败: $TARGET/connector.sh" "请检查安装目录权限后重试。"; }
  cp "$SOURCE_ROOT/connector-ca-trust.sh" "$helper_tmp" || { rm -f "$helper_tmp"; die "复制 CA 系统信任辅助库失败: $helper_tmp" "请检查安装目录权限后重试。"; }
  chmod 0755 "$helper_tmp" || { rm -f "$helper_tmp"; die "设置 CA 系统信任辅助库权限失败: $helper_tmp" "请检查安装目录权限后重试。"; }
  mv -f "$helper_tmp" "$TARGET/connector-ca-trust.sh" || { rm -f "$helper_tmp"; die "写入 CA 系统信任辅助库失败: $TARGET/connector-ca-trust.sh" "请检查安装目录权限后重试。"; }
}

write_install_state() {
  local now installed_at tmp="$STATE_FILE.tmp.$$"
  now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  installed_at="${EX_INSTALLED_AT:-$now}"
  {
    printf '# feedstock 连接器安装状态（非秘密；由 install-connector.sh 生成/更新）。\n'
    printf 'INSTALL_FORMAT=1\n'
    printf 'INSTALL_KIND=standalone\n'
    printf 'INSTALL_DIR=%s\n' "$(env_quote "$TARGET")"
    printf 'APP_DIR=%s\n' "$(env_quote "$APP_DIR")"
    printf 'DATA_DIR=%s\n' "$(env_quote "$DATA_DIR")"
    printf 'CONNECTOR_DATA_DIR=%s\n' "$(env_quote "$DATA_DIR")"
    printf 'CONNECTOR_PORT=%s\n' "$(env_quote "$EFFECTIVE_PORT")"
    printf 'MCP_PORT=%s\n' "$(env_quote "$EFFECTIVE_MCP_PORT")"
    printf 'SOURCE_VERSION=%s\n' "$(env_quote "$SOURCE_VERSION")"
    printf 'SOURCE_APP_VERSION=%s\n' "$(env_quote "$SOURCE_APP_VERSION")"
    printf 'SOURCE_COMMIT=%s\n' "$(env_quote "$SOURCE_COMMIT")"
    printf 'INSTALLED_AT=%s\n' "$(env_quote "$installed_at")"
    printf 'UPDATED_AT=%s\n' "$(env_quote "$now")"
    if [ -n "$EX_CLI_PATH" ]; then
      printf 'GLOBAL_CLI_PATH=%s\n' "$(env_quote "$EX_CLI_PATH")"
    fi
  } >"$tmp" || { rm -f "$tmp"; die "写入安装状态失败: $tmp" "请检查安装目录权限与磁盘空间后重试。"; }
  chmod 0644 "$tmp" || { rm -f "$tmp"; die "设置安装状态权限失败: $tmp" "请检查安装目录权限后重试。"; }
  mv -f "$tmp" "$STATE_FILE" || { rm -f "$tmp"; die "保存安装状态失败: $STATE_FILE" "请检查安装目录权限后重试。"; }
}

cleanup_legacy_dirs() {
  local legacy
  for legacy in "$TARGET/skills" "$TARGET/data/skills"; do
    if [ -e "$legacy" ] || [ -L "$legacy" ]; then
      rm -rf -- "$legacy" || die "无法移除旧版本遗留目录: $legacy" "请检查目录权限后重试。"
    fi
  done
  for legacy in "$TARGET"/.skills.new.* "$TARGET"/.skills.old.* "$TARGET"/data/.skills.new.* "$TARGET"/data/.skills.old.* \
    "$TARGET"/.app.new.* "$TARGET"/.app.old.*; do
    [ -e "$legacy" ] || [ -L "$legacy" ] || continue
    rm -rf -- "$legacy" 2>/dev/null || true
  done
}

stage_app() {
  local src="$SOURCE_ROOT" stage="$STAGE_APP" d f
  rm -rf -- "$stage"
  mkdir -p "$stage" || die "无法创建临时 app 目录: $stage" "请检查安装目录权限与磁盘空间后重试。"
  for d in dist runtime bin; do
    [ -d "$src/$d" ] || die "发布包缺少 $d/ 目录: $src/$d" "请重新解压完整发布包后重试。"
    cp -a "$src/$d" "$stage/$d" || die "复制 $d/ 到安装目录失败" "请检查磁盘空间与目录权限后重试。"
  done
  for f in dist/cli.js dist/server.js dist/instance.js bin/feedstock-connector; do
    [ -f "$stage/$f" ] || die "发布包缺少必需文件: $f" "请重新解压完整发布包后重试。"
  done
  [ -x "$stage/runtime/bin/node" ] || die "发布包缺少可执行的 Node 运行时: $src/runtime/bin/node" "请重新解压完整发布包后重试。"
  for f in config.example.json README.md; do
    if [ -f "$src/$f" ]; then
      cp -a "$src/$f" "$stage/$f" || die "复制 $f 到安装目录失败" "请检查磁盘空间与目录权限后重试。"
    fi
  done
  if [ -d "$src/docs" ]; then
    cp -a "$src/docs" "$stage/docs" || die "复制 docs/ 到安装目录失败" "请检查磁盘空间与目录权限后重试。"
  fi
  chmod 0755 "$stage/runtime/bin/node" "$stage/bin/feedstock-connector" 2>/dev/null || true
}

stop_existing_service() {
  local pid_file="$TARGET/.run/connector.pid" pid="" i=""
  if [ -x "$TARGET/connector.sh" ] && [ -f "$STATE_FILE" ]; then
    "$TARGET/connector.sh" stop >/dev/null 2>&1 || true
  fi
  if [ -f "$pid_file" ] && [ ! -L "$pid_file" ]; then
    pid="$(head -n1 "$pid_file" 2>/dev/null | tr -d '[:space:]' || true)"
    if [ -n "$pid" ] && [ "$pid" -gt 1 ] 2>/dev/null && kill -0 "$pid" 2>/dev/null; then
      if [ -r "/proc/$pid/cmdline" ] && tr '\0' ' ' <"/proc/$pid/cmdline" 2>/dev/null | grep -q 'server.js'; then
        kill -TERM "$pid" 2>/dev/null || true
        for i in $(seq 1 40); do
          kill -0 "$pid" 2>/dev/null || break
          sleep 0.25
        done
        if kill -0 "$pid" 2>/dev/null; then
          kill -KILL "$pid" 2>/dev/null || true
          sleep 0.2
        fi
        if kill -0 "$pid" 2>/dev/null; then
          die "无法停止正在运行的旧连接器进程（pid $pid）" "请手动停止后重试：kill $pid"
        fi
      fi
    fi
    rm -f "$pid_file" 2>/dev/null || true
  fi
}

swap_app() {
  local had_old=0
  if [ -e "$OLD_APP" ] || [ -L "$OLD_APP" ]; then
    rm -rf -- "$OLD_APP" || die "无法清理旧的 app 备份目录: $OLD_APP" "请检查安装目录权限后重试。"
  fi
  if [ -e "$TARGET/app" ] || [ -L "$TARGET/app" ]; then
    mv "$TARGET/app" "$OLD_APP" || die "无法备份现有 app/ 目录" "请检查安装目录权限后重试。"
    had_old=1
  fi
  if ! mv "$STAGE_APP" "$TARGET/app"; then
    if [ "$had_old" -eq 1 ]; then mv "$OLD_APP" "$TARGET/app" 2>/dev/null || true; fi
    die "无法启用新的 app/ 目录" "请检查安装目录权限与磁盘空间后重试。"
  fi
  STAGE_APP=""
  if [ "$had_old" -eq 1 ]; then
    rm -rf -- "$OLD_APP" || warn "未能清理旧 app 备份目录: $OLD_APP"
  fi
}

cleanup_stage() {
  if [ -n "${STAGE_APP:-}" ] && { [ -e "$STAGE_APP" ] || [ -L "$STAGE_APP" ]; }; then
    rm -rf -- "$STAGE_APP" 2>/dev/null || true
  fi
}

# ---------------------------------------------------------------------------
# setup 与启动
# ---------------------------------------------------------------------------

run_setup() {
  local -a args=(setup --install-dir "$DATA_DIR" --listen-port "$EFFECTIVE_PORT" --mcp-port "$EFFECTIVE_MCP_PORT")
  if [ "$NON_INTERACTIVE" -eq 1 ] && ! setup_arg_present '--public-fetch-url'; then
    args+=(--public-fetch-url "https://localhost:${EFFECTIVE_PORT}/v1/files/content")
  fi
  if [ "$NON_INTERACTIVE" -eq 1 ] && ! setup_arg_present '--non-interactive'; then
    args+=(--non-interactive)
  fi
  # 宿主系统信任由安装器统一处理，setup 不再检查/提示/安装。
  args+=(--no-install-system-ca)
  args+=(${SETUP_ARGS[@]+"${SETUP_ARGS[@]}"})
  local node="$TARGET/app/runtime/bin/node" cli="$TARGET/app/dist/cli.js"
  [ -x "$node" ] || die "缺少连接器 Node 运行时: $node" "请重新解压完整发布包后重试。"
  [ -f "$cli" ] || die "缺少连接器 CLI: $cli" "请重新解压完整发布包后重试。"
  "$node" "$cli" "${args[@]}"
}

start_service() {
  if ! "$TARGET/connector.sh" start; then
    printf '错误：连接器已安装但未能启动。\n' >&2
    printf '下一步：查看日志：%s logs --lines 100（日志目录 %s/logs/）；修复后运行 feedstock-connector start。\n' "$TARGET/connector.sh" "$TARGET" >&2
    exit 1
  fi
}

handle_host_system_trust() {
  local ca_file="$DATA_DIR/secrets/ca.crt" interactive=0 status_state=""
  [ "$NON_INTERACTIVE" -eq 0 ] && interactive=1
  ca_trust_apply_host "$ca_file" "$EFFECTIVE_TRUST_MODE" "$interactive"
  case "$CA_TRUST_ACTION" in
    already_trusted|installed)
      ok "系统信任: $CA_TRUST_SUMMARY"
      ;;
    *)
      warn "系统信任: $CA_TRUST_SUMMARY"
      if [ -n "${CA_TRUST_MANUAL_COMMAND:-}" ]; then warn "手工命令: $CA_TRUST_MANUAL_COMMAND"; fi
      ;;
  esac
  status_state="$(ca_trust_action_state "$CA_TRUST_ACTION")"
  ca_trust_update_install_env "$STATE_FILE" "$status_state" "${CA_TRUST_STORE:-}" \
    || warn "未能把系统信任状态写入 install.env"
  return 0
}

print_summary() {
  local label="$1" kept_note="$2"
  printf '\nfeedstock 连接器%s：\n' "$label" >&2
  printf '  安装目录   %s\n' "$TARGET" >&2
  printf '  数据目录   %s%s\n' "$DATA_DIR" "$kept_note" >&2
  printf '  版本       %s\n' "$SOURCE_VERSION" >&2
  printf '  应用版本   %s\n' "$SOURCE_APP_VERSION" >&2
  printf '  Commit     %s\n' "$SOURCE_COMMIT" >&2
  printf '  监听端口   %s\n' "$EFFECTIVE_PORT" >&2
  printf '  MCP 地址   http://127.0.0.1:%s/mcp（HTTP 回环，仅 127.0.0.1；无需 CA）\n' "$EFFECTIVE_MCP_PORT" >&2
  printf '  全局 CLI   %s\n' "$CLI_PATH" >&2
  printf '  控制入口   %s/connector.sh\n' "$TARGET" >&2
  printf '下一步：\n' >&2
  printf '  feedstock-connector status\n' >&2
  printf '  feedstock-connector logs --lines 100\n' >&2
  printf '  卸载（默认保留 data/）：feedstock-connector uninstall\n' >&2
}

# ---------------------------------------------------------------------------
# 主流程
# ---------------------------------------------------------------------------

main() {
  parse_args "$@"
  validate_setup_args
  resolve_effective_trust_mode
  require_source_package
  detect_source_version
  resolve_install_dir "$RAW_INSTALL_DIR"
  load_existing_state

  # 升级未显式指定 --cli-dir 时沿用既有全局 CLI 位置，避免静默改变命令位置。
  if [ "$SET_CLI_DIR" -eq 0 ] && [ -z "${CONNECTOR_INSTALL_CLI_DIR:-}" ] && [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EX_CLI_PATH" ]; then
    case "$EX_CLI_PATH" in
      /*/*) RAW_CLI_DIR="$(dirname "$EX_CLI_PATH")" ;;
    esac
  fi

  if [ "$NON_INTERACTIVE" -eq 0 ] && [ ! -t 0 ]; then
    usage_error "交互模式需要终端（stdin 不是 TTY）；自动化请加 --non-interactive" \
      "示例：bash install-connector.sh --non-interactive --install-dir <目录> --port $DEFAULT_PORT -- --center-url <URL> --ca-fingerprint <SHA256> --pat-file <PAT 文件>"
  fi

  compute_effective_port
  compute_effective_mcp_port
  if [ "$NON_INTERACTIVE" -eq 0 ]; then
    prompt_interactive
  fi

  local port_changed=0
  if [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EX_PORT" ] && [ "$EFFECTIVE_PORT" != "$EX_PORT" ]; then
    port_changed=1
  fi
  if [ "$HAD_EXISTING" -eq 1 ] && [ "$port_changed" -eq 1 ] && [ "$RECONFIGURE" -eq 0 ]; then
    usage_error "变更监听端口需要同时重新运行 setup：请追加 --reconfigure" \
      "示例：bash install-connector.sh --reconfigure --port $EFFECTIVE_PORT --install-dir \"$TARGET\"（data/ 会保留）"
  fi

  local mcp_changed=0
  if [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EXISTING_MCP_PORT" ] && [ "$EFFECTIVE_MCP_PORT" != "$EXISTING_MCP_PORT" ]; then
    mcp_changed=1
  fi
  if [ "$HAD_EXISTING" -eq 1 ] && [ "$mcp_changed" -eq 1 ] && [ "$RECONFIGURE" -eq 0 ]; then
    usage_error "变更 MCP 端口需要同时重新运行 setup：请追加 --reconfigure" \
      "示例：bash install-connector.sh --reconfigure --mcp-port $EFFECTIVE_MCP_PORT --install-dir \"$TARGET\"（data/ 会保留）"
  fi
  preflight_listen_ports

  NEED_SETUP=0
  if [ "$HAD_EXISTING" -eq 0 ] || [ "$RECONFIGURE" -eq 1 ]; then
    NEED_SETUP=1
  elif [ ! -f "$DATA_DIR/connector.json" ]; then
    warn "已有安装缺少 $DATA_DIR/connector.json；将重新运行 setup"
    NEED_SETUP=1
  elif [ -z "$EX_PORT" ]; then
    warn "已有安装缺少 CONNECTOR_PORT；将重新运行 setup"
    NEED_SETUP=1
  fi

  preflight_global_cli

  # 目标目录/数据目录校验与创建；不在已有安装目录中触碰无关文件。
  [ -L "$TARGET/app" ] && usage_error "安装目录中的 app 是符号链接，拒绝覆盖: $TARGET/app" "请改用新的安装目录重新安装。"
  [ -L "$DATA_DIR" ] && usage_error "安装目录中的 data 是符号链接，拒绝使用: $DATA_DIR" "请改用新的安装目录重新安装。"
  if [ -e "$DATA_DIR" ] && [ ! -d "$DATA_DIR" ]; then
    die "数据路径已存在但不是目录: $DATA_DIR" "请清理该路径或改用新的安装目录。"
  fi
  mkdir -p "$TARGET" 2>/dev/null || die "无法创建安装目录: $TARGET" "请检查权限，或使用可写的 --install-dir。"
  mkdir -p "$DATA_DIR" 2>/dev/null || die "无法创建数据目录: $DATA_DIR" "请检查安装目录权限后重试。"
  chmod 0700 "$DATA_DIR" 2>/dev/null || die "无法设置数据目录权限: $DATA_DIR" "请检查安装目录权限后重试。"
  [ -w "$DATA_DIR" ] || die "数据目录不可写: $DATA_DIR" "请检查目录权限后重试。"

  STAGE_APP="$TARGET/.app.new.$$"
  OLD_APP="$TARGET/.app.old.$$"
  trap cleanup_stage EXIT

  cleanup_legacy_dirs
  log "准备连接器运行时（复制到 $APP_DIR）..."
  stage_app
  write_connector_script
  write_install_state
  ok "安装文件已写入：$TARGET"

  log "安装全局 CLI..."
  install_global_cli
  ok "全局 CLI 已就绪：$CLI_PATH"

  if [ "$HAD_EXISTING" -eq 1 ]; then
    log "停止现有连接器服务（数据目录保留）..."
    stop_existing_service
  fi
  swap_app
  ok "运行时已启用：$APP_DIR"

  if [ "$NEED_SETUP" -eq 1 ]; then
    if [ "$NON_INTERACTIVE" -eq 0 ] && { [ ! -t 0 ] || [ ! -t 1 ]; }; then
      die "交互式 setup 需要 TTY；自动化请加 --non-interactive，并通过 -- 传 setup 参数" \
        "示例：bash install-connector.sh --non-interactive --install-dir \"$TARGET\" -- --ca-fingerprint <SHA256> --username <用户> --password-file <文件>"
    fi
    log "运行连接器 setup（数据目录 $DATA_DIR）..."
    local setup_rc=0
    set +e
    run_setup
    setup_rc=$?
    set -e
    if [ "$setup_rc" -ne 0 ]; then
      printf '错误：连接器 setup 失败（退出码 %s）；安装文件已写入，但配置未完成，服务尚未启动。\n' "$setup_rc" >&2
      printf '下一步：按上面的提示修正后重新运行本安装器（缺少 data/connector.json 时会重新运行 setup）；或运行 %s setup。\n' "$TARGET/connector.sh" >&2
      exit "$setup_rc"
    fi
    ok "连接器配置完成"
  else
    log "复用已有配置（$DATA_DIR/connector.json），跳过 setup"
  fi

  log "启动连接器后台服务..."
  start_service
  ok "连接器服务已启动"

  handle_host_system_trust

  if [ "$HAD_EXISTING" -eq 0 ]; then
    print_summary "安装完成" ""
  elif [ "$RECONFIGURE" -eq 1 ]; then
    print_summary "升级并重新配置完成" "（已保留）"
  else
    print_summary "升级完成" "（已保留）"
  fi
}

main "$@"

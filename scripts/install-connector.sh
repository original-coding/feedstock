#!/usr/bin/env bash
# 安装/升级 feedstock 连接器（Linux，Docker 容器 + 离线镜像包）。
#
# 行为概要：
#   - 解压发布包后运行本脚本；首次安装创建 <安装目录>/app、data/、connector.env、install.env、
#     connector.sh，加载包内连接器镜像，并通过一次性容器运行连接器 setup 完成配置。
#   - 同时安装全局 CLI `feedstock-connector`（root 默认 /usr/local/bin，普通用户默认 ~/.local/bin；
#     可用 --cli-dir 覆盖）并更新当前实例指针
#     （${XDG_CONFIG_HOME:-~/.config}/feedstock-connector/current）。
#   - 同目录重跑用于升级：保留 data/（connector.json、secrets、storage）与连接器身份/PAT/证书，
#     替换 app/、connector.sh、全局 CLI 与镜像并重启服务（复用现有配置）；--reconfigure 会在停服后
#     重新运行 setup（默认沿用已有配置，可修改证书/CA/PAT）。
#   - 实例控制入口为 <安装目录>/connector.sh：
#     status/info/start/stop/restart/logs/setup/ingest/uninstall/help；全局 CLI 调用该入口。
#   - 连接器容器使用 host 网络：HTTPS 直接监听 CONNECTOR_PORT（默认 9044），本地 MCP 另监听
#     127.0.0.1:<MCP_PORT>（默认 CONNECTOR_PORT + 1，容器内同进程）；数据目录 <安装目录>/data 挂载到容器 /data。
#   - 部署 CA 系统信任由安装器在宿主侧处理：先检查是否已信任（已信任不提示不安装）；未信任时交互确认
#     （默认是），非交互尝试安装（仅 root 或 sudo -n）；拒绝/失败/无权限时给出中文手工命令并继续完成安装。
#     安装器调用 setup 时传 --no-install-system-ca，由宿主统一处理，避免容器内重复提示。
#   - 不打印密码、PAT、连接器凭据或私钥；setup 的交互/非交互参数通过 `--` 透传。
#
# 用法：
#   bash install-connector.sh [安装选项] [-- <setup 参数...>]
#   默认交互式：依次询问安装目录、项目名、HTTPS 端口与 MCP 端口；已有安装会询问升级/重新配置/取消，首次安装会确认；
#   setup 继续交互询问中心地址、CA、账户/PAT、对外取数地址等。自动化请加 --non-interactive。
#   bash install-connector.sh --non-interactive \
#     --install-dir $HOME/.local/share/feedstock-connector --center-url https://center.example:9043 ...
#
# 安装选项：
#   --install-dir <目录>    安装目录（默认 $HOME/.local/share/feedstock-connector）
#   --project-name <名称>   Compose 项目名（默认 feedstock-connector；禁止 feedstock/feedstock-demo）
#   --port <端口>           连接器 HTTPS 监听端口（默认 9044；容器使用 host 网络）
#   --mcp-port <端口>       本地 MCP HTTP 回环端口（默认连接器端口 + 1；仅绑定 127.0.0.1）
#   --trust-system-ca       显式将部署 CA 安装到宿主系统信任（不询问确认；非交互需 root 或 sudo -n）
#   --no-trust-system-ca    跳过宿主系统信任检查与安装（显式关闭；可稍后运行 feedstock-connector ca trust）
#   --cli-dir <目录>        全局 CLI 安装目录（默认 root: /usr/local/bin；普通用户: $HOME/.local/bin）
#   --force-cli             目标位置存在非本项目同名文件时显式覆盖（默认拒绝/询问，不静默覆盖）
#   --reconfigure           已有安装上停服并重新运行 setup（保留 data/，默认沿用已有配置）
#   --non-interactive       非交互模式；setup 与全局 CLI 冲突处理均以非交互运行
#   --                      其后的参数原样传给连接器 setup
#   -h, --help              显示本帮助
#
# 环境变量：CONNECTOR_INSTALL_DIR / CONNECTOR_INSTALL_PROJECT / CONNECTOR_INSTALL_PORT /
#           CONNECTOR_MCP_PORT / CONNECTOR_INSTALL_NON_INTERACTIVE=1 /
#           CONNECTOR_INSTALL_TRUST_CA=1|0（显式安装/跳过宿主系统信任；未设置=默认自动检查/尝试）
# 说明：`--` 后的 --install-system-ca / --no-install-system-ca 会映射为宿主系统信任请求并剥离，
#       不会传入容器 setup（避免容器内重复提示）。
#
# 安装后常用命令：
#   feedstock-connector status              查看当前实例状态（--json 输出固定字段）
#   feedstock-connector start|stop|restart  启动/停止/重启连接器（不删除 data/）
#   feedstock-connector ingest --request <文件>  提交数据接入请求
#   feedstock-connector uninstall [--purge-data] [--yes]  卸载（默认保留 data/）
#
# 完整文档见发布包内 docs/connector.md、docs/connector-setup.md 与 docs/center-install.md。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}" 2>/dev/null || printf '%s' "${BASH_SOURCE[0]}")")" && pwd -P)"
if [ -f "$SCRIPT_DIR/RELEASE-INFO" ]; then
  SOURCE_ROOT="$SCRIPT_DIR"
else
  SOURCE_ROOT="$(cd "$SCRIPT_DIR/.." && pwd -P)"
fi

log()  { printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*" >&2; }
ok()   { printf '  ok  %s\n' "$*" >&2; }
warn() { printf '  WARN %s\n' "$*" >&2; }
die()  { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

usage() {
  awk 'NR == 1 { next } /^# ?/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

env_quote() {
  local v="${1-}"
  case "$v" in
    *$'\n'*|*$'\r'*) die "配置值包含换行，无法写入 env 文件" ;;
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
  local file="$1" key="$2" line
  [ -f "$file" ] || return 0
  line="$(grep -m1 "^${key}=" "$file" 2>/dev/null || true)"
  [ -n "$line" ] || return 0
  env_unquote "${line#*=}"
}

ensure_docker_config() {
  if [ -n "${DOCKER_CONFIG:-}" ]; then
    mkdir -p "$DOCKER_CONFIG" 2>/dev/null || true
    return 0
  fi
  local def="${HOME:-/root}/.docker" need=0
  if [ ! -d "$def" ]; then mkdir -p "$def" 2>/dev/null || need=1; fi
  if [ -d "$def" ] && { [ ! -w "$def" ] || { [ -d "$def/buildx" ] && [ ! -w "$def/buildx" ]; }; }; then
    need=1
  fi
  if [ "$need" -eq 1 ]; then
    export DOCKER_CONFIG="$TARGET/.docker-config"
    mkdir -p "$DOCKER_CONFIG" 2>/dev/null || die "无法创建可写的 Docker 配置目录: $DOCKER_CONFIG"
  fi
}

has_setup_arg() {
  local needle="$1" arg
  for arg in "${SETUP_ARGS[@]}"; do
    [ "$arg" = "$needle" ] && return 0
    case "$arg" in "$needle"=*) return 0 ;; esac
  done
  return 1
}

# ---------------------------------------------------------------------------
# 参数解析
# ---------------------------------------------------------------------------
DEFAULT_INSTALL_DIR="${HOME:-/root}/.local/share/feedstock-connector"
DEFAULT_PROJECT="feedstock-connector"
DEFAULT_PORT="9044"

CLI_INSTALL_DIR=""; SET_INSTALL_DIR=0
CLI_PROJECT=""; SET_PROJECT=0
CLI_PORT=""; SET_PORT=0
CLI_MCP_PORT=""; SET_MCP_PORT=0
EXISTING_MCP_PORT=""
EFFECTIVE_MCP_PORT=""
CLI_TRUST_CA=""; SET_TRUST_CA=0; SEEN_TRUST_YES=0; SEEN_TRUST_NO=0
MAPPED_TRUST_CA=""; EFFECTIVE_TRUST_MODE="auto"
CLI_CLI_DIR=""; SET_CLI_DIR=0
FORCE_CLI=0
NON_INTERACTIVE=0
RECONFIGURE=0
SETUP_ARGS=()

while [ $# -gt 0 ]; do
  case "$1" in
    -h|--help) usage; exit 0 ;;
    --install-dir) CLI_INSTALL_DIR="${2:?--install-dir 需要目录}"; SET_INSTALL_DIR=1; shift 2 ;;
    --install-dir=*) CLI_INSTALL_DIR="${1#--install-dir=}"; SET_INSTALL_DIR=1; shift ;;
    --project-name) CLI_PROJECT="${2:?--project-name 需要名称}"; SET_PROJECT=1; shift 2 ;;
    --project-name=*) CLI_PROJECT="${1#--project-name=}"; SET_PROJECT=1; shift ;;
    --port) CLI_PORT="${2:?--port 需要端口}"; SET_PORT=1; shift 2 ;;
    --port=*) CLI_PORT="${1#--port=}"; SET_PORT=1; shift ;;
    --mcp-port) CLI_MCP_PORT="${2:?--mcp-port 需要端口}"; SET_MCP_PORT=1; shift 2 ;;
    --mcp-port=*) CLI_MCP_PORT="${1#--mcp-port=}"; SET_MCP_PORT=1; shift ;;
    --trust-system-ca) CLI_TRUST_CA="yes"; SET_TRUST_CA=1; SEEN_TRUST_YES=1; shift ;;
    --no-trust-system-ca) CLI_TRUST_CA="no"; SET_TRUST_CA=1; SEEN_TRUST_NO=1; shift ;;
    --cli-dir) CLI_CLI_DIR="${2:?--cli-dir 需要目录}"; SET_CLI_DIR=1; shift 2 ;;
    --cli-dir=*) CLI_CLI_DIR="${1#--cli-dir=}"; SET_CLI_DIR=1; shift ;;
    --force-cli) FORCE_CLI=1; shift ;;
    --reconfigure) RECONFIGURE=1; shift ;;
    --non-interactive) NON_INTERACTIVE=1; shift ;;
    --) shift; SETUP_ARGS=("$@"); break ;;
    -*) die "未知参数: $1（运行 --help 查看用法；setup 参数请放在 -- 之后）" ;;
    *) die "未知位置参数: $1（运行 --help 查看用法）" ;;
  esac
done

if [ "$SET_CLI_DIR" -eq 1 ]; then
  [ -n "$CLI_CLI_DIR" ] || die "--cli-dir 不能为空（例如 --cli-dir \"\$HOME/.local/bin\"）"
  case "$CLI_CLI_DIR" in
    /*) ;;
    *) die "--cli-dir 必须是绝对路径: $CLI_CLI_DIR（例如 --cli-dir \"\$HOME/.local/bin\"）" ;;
  esac
  if [ -e "$CLI_CLI_DIR" ] && [ ! -d "$CLI_CLI_DIR" ]; then
    die "--cli-dir 不是目录: $CLI_CLI_DIR（请传入目录路径，或去掉该选项使用默认位置）"
  fi
fi

for c in docker openssl tar sha256sum stat id awk sed grep; do
  command -v "$c" >/dev/null 2>&1 || die "缺少依赖命令: $c"
done
docker compose version >/dev/null 2>&1 || die "缺少 Docker Compose 插件（docker compose）"
docker info >/dev/null 2>&1 || die "无法连接 Docker daemon；请确认 Docker 已启动且当前用户可访问"
[ -f "$SOURCE_ROOT/RELEASE-INFO" ] || die "不是连接器发布包（缺少 RELEASE-INFO）；请在解压后的发布包内运行"
[ -f "$SOURCE_ROOT/images/manifest.env" ] || die "发布包缺少 images/manifest.env（需要离线镜像包）"
[ -f "$SOURCE_ROOT/docker/connector-compose.yaml" ] || die "发布包缺少 docker/connector-compose.yaml"
[ -f "$SCRIPT_DIR/connector-control.sh" ] || die "发布包缺少实例控制入口模板 connector-control.sh"
[ -f "$SCRIPT_DIR/connector-cli.sh" ] || die "发布包缺少全局 CLI 模板 connector-cli.sh"
[ -f "$SCRIPT_DIR/connector-cli-install.sh" ] || die "发布包缺少全局 CLI 安装辅助 connector-cli-install.sh"
[ -f "$SCRIPT_DIR/feedstock-connector-download" ] || die "发布包缺少 agent 下载工具 feedstock-connector-download"
[ -f "$SCRIPT_DIR/feedstock-connector-ingest" ] || die "发布包缺少 agent 接入工具 feedstock-connector-ingest"
[ -f "$SCRIPT_DIR/connector-ca-trust.sh" ] || die "发布包缺少 CA 系统信任辅助库 connector-ca-trust.sh"
# shellcheck source=scripts/connector-ca-trust.sh
. "$SCRIPT_DIR/connector-ca-trust.sh"

SOURCE_APP_VERSION="$(env_file_get "$SOURCE_ROOT/RELEASE-INFO" version)"
SOURCE_RELEASE_VERSION="$(env_file_get "$SOURCE_ROOT/RELEASE-INFO" release_version)"
SOURCE_COMMIT="$(env_file_get "$SOURCE_ROOT/RELEASE-INFO" commit)"
SOURCE_APP_VERSION="${SOURCE_APP_VERSION:-local}"
SOURCE_COMMIT="${SOURCE_COMMIT:-unknown}"
if [ -z "$SOURCE_RELEASE_VERSION" ]; then
  if [[ "$SOURCE_COMMIT" =~ ^[0-9a-f]{7,40}$ ]]; then
    SOURCE_RELEASE_VERSION="${SOURCE_APP_VERSION}-${SOURCE_COMMIT:0:9}"
  else
    SOURCE_RELEASE_VERSION="$SOURCE_APP_VERSION"
  fi
fi
SOURCE_VERSION="$SOURCE_RELEASE_VERSION"
case "$SOURCE_VERSION" in
  *[!A-Za-z0-9_.-]*) die "版本号包含不适合 Docker 镜像标签的字符: $SOURCE_VERSION" ;;
esac

HOST_UID="$(id -u)"
HOST_GID="$(id -g)"
case "$(uname -m)" in
  x86_64) HOST_ARCH=amd64 ;;
  aarch64|arm64) HOST_ARCH=arm64 ;;
  *) HOST_ARCH="$(uname -m)" ;;
esac
if [ "$HOST_UID" -eq 0 ]; then
  CONNECTOR_UID=10001
else
  CONNECTOR_UID="$HOST_UID"
fi

OFFLINE_ARCH="$(env_file_get "$SOURCE_ROOT/images/manifest.env" IMAGE_ARCH)"
OFFLINE_IMAGE_NAME="$(env_file_get "$SOURCE_ROOT/images/manifest.env" IMAGE_CONNECTOR_NAME)"
OFFLINE_IMAGE_FILE="$(env_file_get "$SOURCE_ROOT/images/manifest.env" IMAGE_CONNECTOR_FILE)"
[ -n "$OFFLINE_ARCH" ] && [ -n "$OFFLINE_IMAGE_NAME" ] && [ -n "$OFFLINE_IMAGE_FILE" ] || die "离线镜像清单损坏: $SOURCE_ROOT/images/manifest.env"
case "$OFFLINE_IMAGE_FILE" in /*|*..*) die "离线镜像清单包含不安全路径: $OFFLINE_IMAGE_FILE" ;; esac
[ -f "$SOURCE_ROOT/$OFFLINE_IMAGE_FILE" ] || die "离线镜像文件缺失: $SOURCE_ROOT/$OFFLINE_IMAGE_FILE"
[ "$OFFLINE_ARCH" = "linux/$HOST_ARCH" ] || die "离线镜像架构 $OFFLINE_ARCH 与主机 linux/$HOST_ARCH 不一致"

INSTALL_DIR_RAW="${CONNECTOR_INSTALL_DIR:-$DEFAULT_INSTALL_DIR}"
PROJECT_RAW="${CONNECTOR_INSTALL_PROJECT:-$DEFAULT_PROJECT}"
PORT_RAW="${CONNECTOR_INSTALL_PORT:-$DEFAULT_PORT}"
MCP_PORT_RAW="${CONNECTOR_MCP_PORT:-}"
[ "${CONNECTOR_INSTALL_NON_INTERACTIVE:-0}" = "1" ] && NON_INTERACTIVE=1
[ "$SET_INSTALL_DIR" -eq 1 ] && INSTALL_DIR_RAW="$CLI_INSTALL_DIR"
[ "$SET_PROJECT" -eq 1 ] && PROJECT_RAW="$CLI_PROJECT"
[ "$SET_PORT" -eq 1 ] && PORT_RAW="$CLI_PORT"
[ "$SET_MCP_PORT" -eq 1 ] && MCP_PORT_RAW="$CLI_MCP_PORT"

validate_port() {
  case "${1:-}" in ''|*[!0-9]*) return 1 ;; esac
  [ "$1" -ge 1 ] && [ "$1" -le 65535 ]
}
if [ "$SET_MCP_PORT" -eq 1 ] || [ -n "${CONNECTOR_MCP_PORT:-}" ]; then
  validate_port "$MCP_PORT_RAW" || die "MCP 端口非法: $MCP_PORT_RAW（需要 1..65535 的整数；默认连接器端口 + 1）"
fi
if [ "$SEEN_TRUST_YES" -eq 1 ] && [ "$SEEN_TRUST_NO" -eq 1 ]; then
  die "--trust-system-ca 与 --no-trust-system-ca 不能同时使用"
fi
normalize_trust_mode() {
  case "${1:-}" in
    ''|auto) printf 'auto' ;;
    1|true|TRUE|yes|YES|on) printf 'yes' ;;
    0|false|FALSE|no|NO|off) printf 'no' ;;
    *) return 1 ;;
  esac
}
TRUST_ENV_MODE="auto"
if [ -n "${CONNECTOR_INSTALL_TRUST_CA:-}" ]; then
  TRUST_ENV_MODE="$(normalize_trust_mode "$CONNECTOR_INSTALL_TRUST_CA")" || die "CONNECTOR_INSTALL_TRUST_CA 非法: $CONNECTOR_INSTALL_TRUST_CA（需为 1 或 0；未设置=自动）"
fi

resolve_install_dir() {
  local raw="$1" parent base
  raw="${raw#"${raw%%[![:space:]]*}"}"
  raw="${raw%"${raw##*[![:space:]]}"}"
  [ -n "$raw" ] || die "安装目录不能为空"
  if [ -e "$raw" ]; then
    [ -d "$raw" ] || die "安装目录已存在但不是目录: $raw"
    TARGET="$(cd "$raw" && pwd -P)" || die "无法访问安装目录: $raw"
  else
    parent="$(dirname "$raw")"
    base="$(basename "$raw")"
    mkdir -p "$parent" 2>/dev/null || die "无法创建安装目录的父目录: $parent（请检查权限或改用可写路径）"
    parent="$(cd "$parent" && pwd -P)" || die "无法访问安装目录父目录: $parent"
    TARGET="$parent/$base"
  fi
  [ "$TARGET" != "/" ] || die "安装目录不能是 /"
  APP_DIR="$TARGET/app"
  DATA_DIR="$TARGET/data"
  CONNECTOR_ENV="$TARGET/connector.env"
  STATE_FILE="$TARGET/install.env"
}

load_existing_state() {
  HAD_EXISTING=0
  EX_PROJECT=""; EX_PORT=""; EX_MCP_PORT=""; EX_DATA_DIR=""; EX_VERSION=""
  EX_INSTALLED_AT=""; EX_INSTALL_KIND=""; EX_GLOBAL_CLI_PATH=""
  if [ -f "$STATE_FILE" ] || [ -f "$CONNECTOR_ENV" ]; then
    if [ ! -f "$STATE_FILE" ] || [ ! -f "$CONNECTOR_ENV" ]; then
      die "检测到不完整安装（缺少 install.env 或 connector.env）: $TARGET；请修复文件或改用新目录"
    fi
    HAD_EXISTING=1
    local fmt
    fmt="$(env_file_get "$STATE_FILE" INSTALL_FORMAT)"
    [ "$fmt" = "1" ] || die "安装状态格式不支持或损坏（INSTALL_FORMAT=${fmt:-空}）: $STATE_FILE"
    EX_INSTALL_KIND="$(env_file_get "$STATE_FILE" INSTALL_KIND)"
    if [ -n "$EX_INSTALL_KIND" ] && [ "$EX_INSTALL_KIND" != "container" ]; then
      die "已有安装的 INSTALL_KIND=${EX_INSTALL_KIND}，不能在同一目录切换为 container 形态: $TARGET；请改用新的安装目录，或运行对应形态的安装器/卸载器"
    fi
    EX_PROJECT="$(env_file_get "$STATE_FILE" PROJECT_NAME)"
    EX_PORT="$(env_file_get "$STATE_FILE" CONNECTOR_PORT)"
    EX_MCP_PORT="$(env_file_get "$STATE_FILE" MCP_PORT)"
    EX_DATA_DIR="$(env_file_get "$STATE_FILE" CONNECTOR_DATA_DIR)"
    EX_VERSION="$(env_file_get "$STATE_FILE" SOURCE_VERSION)"
    EX_INSTALLED_AT="$(env_file_get "$STATE_FILE" INSTALLED_AT)"
    EX_GLOBAL_CLI_PATH="$(env_file_get "$STATE_FILE" GLOBAL_CLI_PATH)"
  fi
  if [ -d "$TARGET" ] && [ "$HAD_EXISTING" -eq 0 ]; then
    local entry
    for entry in "$TARGET"/* "$TARGET"/.[!.]* "$TARGET"/..?*; do
      [ -e "$entry" ] || continue
      case "$(basename "$entry")" in
        app|data|.docker-config|.tmp-install.*|.app.new.*|.app.old.*|skills|.skills.new.*|.skills.old.*|connector-ca-trust.sh) ;;
        *) die "目标目录非空且不是已有安装: $TARGET（发现 $(basename "$entry")）；请改用空目录或清理现有文件" ;;
      esac
    done
  fi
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
    candidate="$MCP_PORT_RAW"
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
      die "无法推导 MCP 端口：连接器端口为 ${EFFECTIVE_PORT} 时 +1 超出 1..65535；请使用 --mcp-port 指定"
    fi
  fi
  if [ "$candidate" = "$EFFECTIVE_PORT" ] && [ "$SET_MCP_PORT" -eq 0 ] && [ -z "${CONNECTOR_MCP_PORT:-}" ] && [ "$EFFECTIVE_PORT" -lt 65535 ]; then
    candidate=$((EFFECTIVE_PORT + 1))
  fi
  validate_port "$candidate" || die "MCP 端口非法: $candidate（需要 1..65535 的整数；默认连接器端口 + 1）"
  if [ "$candidate" = "$EFFECTIVE_PORT" ]; then
    die "MCP 端口不能与连接器端口相同: $candidate（请使用 --mcp-port 指定不同端口）"
  fi
  EFFECTIVE_MCP_PORT="$candidate"
}

preflight_listen_ports() {
  # 仅首次安装预检；升级/重新配置由 setup 在停服后预检两端口，或启动失败时明确报错。
  [ "$HAD_EXISTING" -eq 1 ] && return 0
  if port_in_use 127.0.0.1 "$EFFECTIVE_PORT"; then
    die "连接器端口 $EFFECTIVE_PORT 已被占用（请停止占用该端口的进程，或使用 --port 选择其他端口）"
  fi
  if port_in_use 127.0.0.1 "$EFFECTIVE_MCP_PORT"; then
    die "MCP 端口 $EFFECTIVE_MCP_PORT 已被占用（请停止占用该端口的进程，或使用 --mcp-port 选择其他端口）"
  fi
}

resolve_install_dir "$INSTALL_DIR_RAW"
load_existing_state

if [ "$NON_INTERACTIVE" -eq 0 ] && [ ! -t 0 ]; then
  die "交互模式需要终端（stdin 不是 TTY）；自动化请加 --non-interactive，详见 --help"
fi

# 交互式安装目录/项目名/端口确认。
if [ "$NON_INTERACTIVE" -eq 0 ]; then
  printf 'feedstock 连接器容器安装器（Linux / Docker）\n' >&2
  printf '安装目录 [%s]: ' "$TARGET" >&2
  IFS= read -r ans || die "读取输入失败"
  if [ -n "$ans" ] && [ "$ans" != "$TARGET" ]; then
    resolve_install_dir "$ans"
    load_existing_state
  fi
fi

if [ "$HAD_EXISTING" -eq 1 ]; then
  EFFECTIVE_PROJECT="${EX_PROJECT:-$DEFAULT_PROJECT}"
  EFFECTIVE_PORT="${EX_PORT:-$DEFAULT_PORT}"
else
  EFFECTIVE_PROJECT="$PROJECT_RAW"
  EFFECTIVE_PORT="$PORT_RAW"
fi
[ "$SET_PROJECT" -eq 1 ] && EFFECTIVE_PROJECT="$PROJECT_RAW"
[ "$SET_PORT" -eq 1 ] && EFFECTIVE_PORT="$PORT_RAW"

if [ "$NON_INTERACTIVE" -eq 0 ]; then
  printf 'Compose 项目名 [%s]: ' "$EFFECTIVE_PROJECT" >&2
  IFS= read -r ans || die "读取输入失败"
  [ -n "$ans" ] && EFFECTIVE_PROJECT="$ans"
  printf '连接器 HTTPS 端口 [%s]: ' "$EFFECTIVE_PORT" >&2
  IFS= read -r ans || die "读取输入失败"
  [ -n "$ans" ] && EFFECTIVE_PORT="$ans"
fi

case "$EFFECTIVE_PROJECT" in
  feedstock|feedstock-demo) die "项目名 $EFFECTIVE_PROJECT 为开发/人工验收保留栈，禁止使用" ;;
esac
[[ "$EFFECTIVE_PROJECT" =~ ^[a-z0-9][a-z0-9_-]{0,47}$ ]] || die "项目名非法: $EFFECTIVE_PROJECT（小写字母/数字/_/-，1..48 位）"
[[ "$EFFECTIVE_PORT" =~ ^[0-9]+$ ]] && [ "$EFFECTIVE_PORT" -ge 1 ] && [ "$EFFECTIVE_PORT" -le 65535 ] || die "端口非法: $EFFECTIVE_PORT"
if [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EX_PROJECT" ] && [ "$EX_PROJECT" != "$EFFECTIVE_PROJECT" ]; then
  die "已有安装使用 Compose 项目 $EX_PROJECT；更改项目名会切换数据目录/容器，请继续使用原项目名或改用新目录"
fi

compute_effective_mcp_port
if [ "$NON_INTERACTIVE" -eq 0 ]; then
  local_mcp_default="$EFFECTIVE_MCP_PORT"
  while :; do
    printf '本地 MCP HTTP 回环端口 [%s]: ' "$local_mcp_default" >&2
    IFS= read -r ans || die "读取输入失败"
    candidate="${ans:-$local_mcp_default}"
    if ! validate_port "$candidate"; then
      printf 'MCP 端口非法：%s（需要 1..65535 的整数），请重试。\n' "$candidate" >&2
      continue
    fi
    if [ "$candidate" = "$EFFECTIVE_PORT" ]; then
      printf 'MCP 端口不能与连接器端口相同（%s），请重试。\n' "$EFFECTIVE_PORT" >&2
      continue
    fi
    if [ "$HAD_EXISTING" -eq 1 ] && [ "$candidate" = "$local_mcp_default" ]; then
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
fi

CONNECTOR_IMAGE="${EFFECTIVE_PROJECT}-connector:${SOURCE_VERSION}"

# 若 -- 后提供了由安装器管理的 setup 路径参数，直接拒绝，避免配置与数据目录布局脱节。
# --install-system-ca/--no-install-system-ca 映射为宿主侧系统信任请求并从透传参数中剥离。
if [ "${#SETUP_ARGS[@]}" -gt 0 ]; then
  FILTERED_SETUP_ARGS=()
  for arg in "${SETUP_ARGS[@]}"; do
    case "$arg" in
      --install-dir|--install-dir=*|--config|--config=*|--secrets-dir|--secrets-dir=*|--storage-dir|--storage-dir=*|--listen-port|--listen-port=*|--mcp-port|--mcp-port=*)
        die "setup 参数 $arg 由安装器管理（数据目录固定为 /data，连接器端口由 --port 指定，MCP 端口由 --mcp-port 指定）" ;;
      --install-system-ca)
        [ "$MAPPED_TRUST_CA" = "no" ] && die "--install-system-ca 与 --no-install-system-ca 不能同时使用"
        MAPPED_TRUST_CA="yes"
        warn "系统信任由安装器在宿主侧处理：已忽略透传给容器 setup 的 --install-system-ca"
        continue ;;
      --no-install-system-ca)
        [ "$MAPPED_TRUST_CA" = "yes" ] && die "--install-system-ca 与 --no-install-system-ca 不能同时使用"
        MAPPED_TRUST_CA="no"
        continue ;;
      --install-system-ca=*|--no-install-system-ca=*)
        die "setup 参数 ${arg%%=*} 不接受赋值形式：$arg" ;;
      *)
        FILTERED_SETUP_ARGS+=("$arg") ;;
    esac
  done
  SETUP_ARGS=("${FILTERED_SETUP_ARGS[@]}")
fi

# 宿主系统信任模式：安装器选项 > 环境变量 > `--` 后映射 > 默认自动。
if [ "$SET_TRUST_CA" -eq 1 ]; then
  EFFECTIVE_TRUST_MODE="$CLI_TRUST_CA"
elif [ -n "${CONNECTOR_INSTALL_TRUST_CA:-}" ]; then
  EFFECTIVE_TRUST_MODE="$TRUST_ENV_MODE"
elif [ -n "$MAPPED_TRUST_CA" ]; then
  EFFECTIVE_TRUST_MODE="$MAPPED_TRUST_CA"
else
  EFFECTIVE_TRUST_MODE="auto"
fi

# 交互式选择升级/重新配置或确认首次安装。
if [ "$NON_INTERACTIVE" -eq 0 ]; then
  if [ "$HAD_EXISTING" -eq 1 ]; then
    if [ "$RECONFIGURE" -eq 1 ]; then
      printf '已有安装将停服后重新运行 setup（--reconfigure）；数据目录保留。\n' >&2
    else
      printf '\n检测到已有安装: %s\n' "$TARGET" >&2
      printf '  1) 升级并复用现有配置（保留 data/，不重新运行 setup；默认）\n' >&2
      printf '  2) 升级并重新运行 setup（默认沿用 data/ 中已有配置，可修改证书/CA/PAT/连接器）\n' >&2
      printf '  3) 取消\n' >&2
      printf '请选择 [1]: ' >&2
      IFS= read -r ans || die "读取输入失败"
      case "${ans:-1}" in
        1) ;;
        2) RECONFIGURE=1 ;;
        3) die "已取消，未做任何更改" ;;
        *) die "无效选择: $ans" ;;
      esac
    fi
  else
    printf '\n将首次安装 feedstock 连接器：\n' >&2
    printf '  安装目录  %s\n' "$TARGET" >&2
    printf '  Compose   project=%s port=%s\n' "$EFFECTIVE_PROJECT" "$EFFECTIVE_PORT" >&2
    printf '  MCP 端口  %s（HTTP 回环，仅 127.0.0.1）\n' "$EFFECTIVE_MCP_PORT" >&2
    printf '  首次安装会运行 setup；setup 将询问中心地址、CA 指纹/文件、数据源账户/PAT 与对外取数地址。\n' >&2
    printf '确认开始？[Y/n]: ' >&2
    IFS= read -r ans || die "读取输入失败"
    case "${ans:-y}" in
      y|Y|yes|YES) ;;
      n|N|no|NO) die "已取消，未做任何更改" ;;
      *) die "无效选择: $ans" ;;
    esac
  fi
fi

# 已有安装变更 MCP 端口与变更 HTTPS 端口一致，必须 --reconfigure 重新运行 setup。
if [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EXISTING_MCP_PORT" ] && [ "$EFFECTIVE_MCP_PORT" != "$EXISTING_MCP_PORT" ] && [ "$RECONFIGURE" -eq 0 ]; then
  die "变更 MCP 端口需要同时重新运行 setup：请追加 --reconfigure（示例：bash install-connector.sh --reconfigure --mcp-port $EFFECTIVE_MCP_PORT --install-dir \"$TARGET\"）"
fi
preflight_listen_ports

# ---------------------------------------------------------------------------
# 数据目录、镜像与 app
# ---------------------------------------------------------------------------
mkdir -p "$TARGET" 2>/dev/null || die "无法创建安装目录: $TARGET（请检查权限，或使用可写路径/--install-dir）"
ensure_docker_config
log "加载连接器离线镜像: $OFFLINE_IMAGE_FILE"
if ! docker load -i "$SOURCE_ROOT/$OFFLINE_IMAGE_FILE" >"$TARGET/.image-load.log.$$" 2>&1; then
  tail -n 20 "$TARGET/.image-load.log.$$" >&2 || true
  rm -f "$TARGET/.image-load.log.$$"
  die "加载离线镜像失败: $SOURCE_ROOT/$OFFLINE_IMAGE_FILE"
fi
rm -f "$TARGET/.image-load.log.$$"
docker image inspect "$OFFLINE_IMAGE_NAME" >/dev/null 2>&1 || die "离线镜像加载后未找到清单中的镜像: $OFFLINE_IMAGE_NAME"
docker tag "$OFFLINE_IMAGE_NAME" "$CONNECTOR_IMAGE" || die "无法标记连接器镜像: $OFFLINE_IMAGE_NAME -> $CONNECTOR_IMAGE"
ok "连接器镜像: $CONNECTOR_IMAGE"

mkdir -p "$DATA_DIR" "$APP_DIR/docker" || die "无法创建安装目录: $TARGET"
if [ "$HOST_UID" -eq 0 ]; then
  chown 0:0 "$DATA_DIR" 2>/dev/null || true
  chmod 0770 "$DATA_DIR" || die "无法设置数据目录权限: $DATA_DIR"
else
  chmod 0700 "$DATA_DIR" || die "无法设置数据目录权限: $DATA_DIR"
fi
[ -w "$DATA_DIR" ] || die "数据目录不可写: $DATA_DIR（请检查权限或用可写目录）"

cp -f "$SOURCE_ROOT/docker/connector-compose.yaml" "$APP_DIR/docker/connector-compose.yaml" || die "复制 Compose 文件失败"
if [ -d "$SOURCE_ROOT/docs" ]; then
  mkdir -p "$APP_DIR/docs"
  for doc in connector.md connector-setup.md center-install.md; do
    [ -f "$SOURCE_ROOT/docs/$doc" ] && cp -f "$SOURCE_ROOT/docs/$doc" "$APP_DIR/docs/$doc" || true
  done
fi

# Agent SKILL 已独立打包，不再随连接器包安装；升级时移除旧布局的 <install-dir>/skills、
# setup 安装目录（data/）下的旧 skills 与残留临时目录。
removed_legacy_skills=0
for legacy in "$TARGET/skills" "$TARGET/data/skills"; do
  if [ -e "$legacy" ] || [ -L "$legacy" ]; then
    rm -rf -- "$legacy" || die "无法移除旧版残留目录: $legacy"
    removed_legacy_skills=1
  fi
done
for stale in "$TARGET"/.skills.new.* "$TARGET"/.skills.old.* "$TARGET"/data/.skills.new.* "$TARGET"/data/.skills.old.*; do
  [ -e "$stale" ] || [ -L "$stale" ] || continue
  rm -rf -- "$stale" || true
done
if [ "$removed_legacy_skills" -eq 1 ]; then
  ok "已清理旧版安装残留目录"
fi

write_connector_env() {
  {
    printf '# feedstock 连接器运行期环境变量（非秘密；由 install-connector.sh 生成/更新）。\n'
    printf 'COMPOSE_PROJECT_NAME=%s\n' "$(env_quote "$EFFECTIVE_PROJECT")"
    printf 'CONNECTOR_IMAGE=%s\n' "$(env_quote "$CONNECTOR_IMAGE")"
    printf 'CONNECTOR_PORT=%s\n' "$(env_quote "$EFFECTIVE_PORT")"
    printf 'CONNECTOR_DATA_DIR=%s\n' "$(env_quote "$DATA_DIR")"
    printf 'CONNECTOR_UID=%s\n' "$(env_quote "$CONNECTOR_UID")"
    printf 'HOST_GID=%s\n' "$(env_quote "$HOST_GID")"
  } >"$CONNECTOR_ENV.tmp.$$"
  chmod 0600 "$CONNECTOR_ENV.tmp.$$"
  mv -f "$CONNECTOR_ENV.tmp.$$" "$CONNECTOR_ENV"
}

write_install_state() {
  local now installed_at
  now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  installed_at="${EX_INSTALLED_AT:-$now}"
  {
    printf '# feedstock 连接器安装状态（非秘密；由 install-connector.sh 生成/更新）。\n'
    printf 'INSTALL_FORMAT=1\n'
    printf 'INSTALL_KIND=container\n'
    printf 'INSTALL_DIR=%s\n' "$(env_quote "$TARGET")"
    printf 'PROJECT_NAME=%s\n' "$(env_quote "$EFFECTIVE_PROJECT")"
    printf 'CONNECTOR_PORT=%s\n' "$(env_quote "$EFFECTIVE_PORT")"
    printf 'MCP_PORT=%s\n' "$(env_quote "$EFFECTIVE_MCP_PORT")"
    printf 'CONNECTOR_DATA_DIR=%s\n' "$(env_quote "$DATA_DIR")"
    printf 'HOST_UID=%s\n' "$(env_quote "$HOST_UID")"
    printf 'HOST_GID=%s\n' "$(env_quote "$HOST_GID")"
    printf 'CONNECTOR_UID=%s\n' "$(env_quote "$CONNECTOR_UID")"
    printf 'CONNECTOR_IMAGE=%s\n' "$(env_quote "$CONNECTOR_IMAGE")"
    printf 'SOURCE_VERSION=%s\n' "$(env_quote "$SOURCE_VERSION")"
    printf 'SOURCE_APP_VERSION=%s\n' "$(env_quote "$SOURCE_APP_VERSION")"
    printf 'SOURCE_COMMIT=%s\n' "$(env_quote "$SOURCE_COMMIT")"
    printf 'INSTALLED_AT=%s\n' "$(env_quote "$installed_at")"
    printf 'UPDATED_AT=%s\n' "$(env_quote "$now")"
    # 升级时先保留旧值；全局 CLI 安装辅助随后写入/更新为本次实际安装路径。
    if [ -n "$EX_GLOBAL_CLI_PATH" ]; then
      printf 'GLOBAL_CLI_PATH=%s\n' "$(env_quote "$EX_GLOBAL_CLI_PATH")"
    fi
  } >"$STATE_FILE.tmp.$$"
  chmod 0644 "$STATE_FILE.tmp.$$"
  mv -f "$STATE_FILE.tmp.$$" "$STATE_FILE"
}

write_connector_env
write_install_state

install_control_entry() {
  local src="$SCRIPT_DIR/connector-control.sh" tmp="$TARGET/.connector.sh.tmp.$$"
  local helper_src="$SCRIPT_DIR/connector-ca-trust.sh" helper_tmp="$TARGET/.connector-ca-trust.sh.tmp.$$"
  [ -f "$src" ] || die "发布包缺少实例控制入口模板: $src"
  [ -f "$helper_src" ] || die "发布包缺少 CA 系统信任辅助库: $helper_src"
  cp -f "$src" "$tmp" || { rm -f -- "$tmp"; die "无法复制实例控制入口模板: $src -> $TARGET/connector.sh"; }
  chmod 0755 "$tmp" || { rm -f -- "$tmp"; die "无法设置实例控制入口权限: $TARGET/connector.sh"; }
  mv -f "$tmp" "$TARGET/connector.sh" || { rm -f -- "$tmp"; die "无法安装实例控制入口: $TARGET/connector.sh"; }
  cp -f "$helper_src" "$helper_tmp" || { rm -f -- "$helper_tmp"; die "无法复制 CA 系统信任辅助库: $helper_src -> $TARGET/connector-ca-trust.sh"; }
  chmod 0755 "$helper_tmp" || { rm -f -- "$helper_tmp"; die "无法设置 CA 系统信任辅助库权限: $TARGET/connector-ca-trust.sh"; }
  mv -f "$helper_tmp" "$TARGET/connector-ca-trust.sh" || { rm -f -- "$helper_tmp"; die "无法安装 CA 系统信任辅助库: $TARGET/connector-ca-trust.sh"; }
}
install_control_entry

# ---------------------------------------------------------------------------
# setup（首次/重新配置）与启动
# ---------------------------------------------------------------------------
compose() {
  ensure_docker_config
  env -u COMPOSE_PROJECT_NAME -u COMPOSE_FILE -u COMPOSE_PROFILES -u COMPOSE_ENV_FILES \
    -u CONNECTOR_IMAGE -u CONNECTOR_PORT -u CONNECTOR_DATA_DIR -u CONNECTOR_UID -u HOST_GID \
    docker compose -p "$EFFECTIVE_PROJECT" --env-file "$CONNECTOR_ENV" -f "$APP_DIR/docker/connector-compose.yaml" "$@"
}

wait_healthy() {
  local timeout="$1" start cid status
  start=$SECONDS
  while [ $((SECONDS - start)) -lt "$timeout" ]; do
    cid="$(compose ps -q connector 2>/dev/null | head -n1 || true)"
    if [ -n "$cid" ]; then
      status="$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$cid" 2>/dev/null || true)"
      [ "$status" = "healthy" ] && return 0
    fi
    sleep 1
  done
  return 1
}

NEED_SETUP=0
if [ "$HAD_EXISTING" -eq 0 ] || [ "$RECONFIGURE" -eq 1 ]; then
  NEED_SETUP=1
elif [ ! -f "$DATA_DIR/connector.json" ]; then
  warn "已存在安装但缺少 $DATA_DIR/connector.json；将重新运行 setup"
  NEED_SETUP=1
fi

run_setup() {
  local -a args=(setup --install-dir /data --listen-port "$EFFECTIVE_PORT" --mcp-port "$EFFECTIVE_MCP_PORT")
  # 交互模式让 setup 询问对外取数地址；非交互模式提供 loopback 默认值，跨设备时显式传 --public-fetch-url。
  if [ "$NON_INTERACTIVE" -eq 1 ] && ! has_setup_arg '--public-fetch-url'; then
    args+=(--public-fetch-url "https://localhost:${EFFECTIVE_PORT}/v1/files/content")
  fi
  if [ "$NON_INTERACTIVE" -eq 1 ] && ! has_setup_arg '--non-interactive'; then
    args+=(--non-interactive)
  fi
  # 宿主系统信任由安装器统一处理，容器内 setup 不再检查/提示/安装。
  args+=(--no-install-system-ca)
  local -a docker_args=(run --rm --network host --user "$CONNECTOR_UID:$HOST_GID" -v "$DATA_DIR:/data")
  if [ "$NON_INTERACTIVE" -eq 0 ]; then
    if [ ! -t 0 ] || [ ! -t 1 ]; then
      die "交互式 setup 需要 TTY；自动化请加 --non-interactive，并通过 -- 传 setup 参数（如 --ca-fingerprint、--username、--password-file）"
    fi
    docker_args+=(-it)
  fi
  args+=("${SETUP_ARGS[@]}")
  docker "${docker_args[@]}" "$CONNECTOR_IMAGE" "${args[@]}"
}

if [ "$NEED_SETUP" -eq 1 ]; then
  if [ "$HAD_EXISTING" -eq 1 ]; then
    log "停止现有连接器容器以运行 setup（数据目录保留）..."
    compose down --remove-orphans || true
  fi
  log "运行连接器 setup（数据目录 ${DATA_DIR}）..."
  run_setup || die "连接器 setup 失败；未写入的连接器配置不会产生服务变更"
fi

log "启动连接器容器（project=${EFFECTIVE_PROJECT} port=${EFFECTIVE_PORT}）..."
compose up -d || die "连接器启动失败；请查看日志：$TARGET/connector.sh logs --lines 100"
if ! wait_healthy 60; then
  compose logs --no-color --tail=60 connector 2>&1 | tail -n 60 >&2 || true
  die "连接器容器未在 60s 内健康；请查看日志：$TARGET/connector.sh logs --lines 100"
fi
ok "连接器容器健康"

# ---------------------------------------------------------------------------
# 全局 CLI 与当前实例指针
# ---------------------------------------------------------------------------
current_pointer_path() {
  local base
  if [ -n "${XDG_CONFIG_HOME:-}" ]; then
    base="$XDG_CONFIG_HOME"
  else
    base="${HOME:-}/.config"
  fi
  printf '%s/feedstock-connector/current' "$base"
}

log "安装全局 CLI feedstock-connector ..."
CLI_PATH=""
CLI_RC=0
CLI_ARGS=(install --template "$SCRIPT_DIR/connector-cli.sh" --install-dir "$TARGET" --version "$SOURCE_VERSION" --download-tool "$SCRIPT_DIR/feedstock-connector-download" --ingest-tool "$SCRIPT_DIR/feedstock-connector-ingest")
if [ "$SET_CLI_DIR" -eq 1 ]; then
  CLI_ARGS+=(--cli-dir "$CLI_CLI_DIR")
elif [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EX_GLOBAL_CLI_PATH" ]; then
  # 升级时保持既有全局 CLI 位置，避免同一实例重复安装或悄悄改变命令位置。
  case "$EX_GLOBAL_CLI_PATH" in
    /*/*) CLI_ARGS+=(--cli-dir "$(dirname "$EX_GLOBAL_CLI_PATH")") ;;
  esac
fi
[ "$FORCE_CLI" -eq 1 ] && CLI_ARGS+=(--force-cli)
[ "$NON_INTERACTIVE" -eq 1 ] && CLI_ARGS+=(--non-interactive)
CLI_PATH="$(bash "$SCRIPT_DIR/connector-cli-install.sh" "${CLI_ARGS[@]}")" || CLI_RC=$?
if [ "$CLI_RC" -ne 0 ]; then
  printf '\nERROR: 全局 CLI 安装失败（退出码 %s）；连接器本体已安装，但全局 CLI/当前实例指针尚未完成。\n' "$CLI_RC" >&2
  if [ "$CLI_RC" -eq 3 ]; then
    printf '下一步: 按上面的提示改用 --cli-dir <其他目录>，或确认覆盖后加 --force-cli 重新运行安装器。\n' >&2
  else
    printf '下一步: 按上面的提示修正参数/权限后重新运行安装器（保留原 --install-dir 与 --project-name）。\n' >&2
  fi
  exit "$CLI_RC"
fi
[ -n "$CLI_PATH" ] || die "全局 CLI 安装辅助未返回安装路径" "请重新运行安装器：bash install-connector.sh --non-interactive --install-dir $TARGET"
POINTER_PATH="$(current_pointer_path)"
ok "全局 CLI: $CLI_PATH"
ok "当前实例指针: $POINTER_PATH"

# ---------------------------------------------------------------------------
# 宿主侧系统信任（检查/确认/安装/复检；失败不阻塞安装）
# ---------------------------------------------------------------------------
handle_host_system_trust() {
  local ca_file="$DATA_DIR/secrets/ca.crt" interactive=0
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
  ca_trust_update_install_env "$STATE_FILE" "$(ca_trust_action_state "$CA_TRUST_ACTION")" "${CA_TRUST_STORE:-}" \
    || warn "未能把系统信任状态写入 install.env"
  return 0
}

handle_host_system_trust

# ---------------------------------------------------------------------------
# 安装信息
# ---------------------------------------------------------------------------
cat >"$TARGET/install-info.txt" <<EOF
feedstock 连接器部署信息（非秘密；由 install-connector.sh 生成）
===============================================================
安装目录:       $TARGET
安装类型:       container
版本:           $SOURCE_VERSION
Compose:        project=$EFFECTIVE_PROJECT port=$EFFECTIVE_PORT（host 网络）
MCP 地址:       http://127.0.0.1:$EFFECTIVE_MCP_PORT/mcp（HTTP 回环，容器内同进程；默认 CONNECTOR_PORT + 1；无需 CA）
系统信任:       ${CA_TRUST_SUMMARY}${CA_TRUST_MANUAL_COMMAND:+
手工命令:       $CA_TRUST_MANUAL_COMMAND}
镜像:           $CONNECTOR_IMAGE
数据目录:       $DATA_DIR（挂载到容器 /data；升级保留）
配置:           $DATA_DIR/connector.json（容器内 /data/connector.json）
秘密目录:       $DATA_DIR/secrets/（容器内 /data/secrets/）
原文存储:       $DATA_DIR/storage/（容器内 /data/storage/）
实例控制入口:   $TARGET/connector.sh（status|info|start|stop|restart|logs|setup|ingest|uninstall|help）
全局 CLI:       $CLI_PATH
当前实例指针:   $POINTER_PATH
常用命令:       feedstock-connector status | start | stop | restart | logs | ingest --request <文件>
文档:           $APP_DIR/docs/connector-setup.md
升级:           解压新发布包后对原安装目录重跑 install-connector.sh；data/ 与连接器身份保留。
卸载:           $TARGET/connector.sh uninstall [--purge-data] [--yes]（默认保留 data/）
注意:           首次安装/重新配置使用 setup；不打印 PAT、连接器凭据或私钥。
EOF
chmod 0644 "$TARGET/install-info.txt"

printf '\nfeedstock 连接器安装完成：\n' >&2
printf '  安装目录   %s\n' "$TARGET"
printf '  数据目录   %s\n' "$DATA_DIR"
printf '  版本       %s\n' "$SOURCE_VERSION"
printf '  应用版本   %s\n' "$SOURCE_APP_VERSION"
printf '  Commit     %s\n' "$SOURCE_COMMIT"
printf '  Compose    project=%s port=%s（host 网络）\n' "$EFFECTIVE_PROJECT" "$EFFECTIVE_PORT"
printf '  MCP 地址   http://127.0.0.1:%s/mcp（HTTP 回环，仅 127.0.0.1；无需 CA）\n' "$EFFECTIVE_MCP_PORT"
printf '  系统信任   %s\n' "$CA_TRUST_SUMMARY"
if [ -n "${CA_TRUST_MANUAL_COMMAND:-}" ]; then printf '  手工命令   %s\n' "$CA_TRUST_MANUAL_COMMAND"; fi
printf '  镜像       %s\n' "$CONNECTOR_IMAGE"
printf '  全局 CLI   %s\n' "$CLI_PATH"
printf '  实例指针   %s\n' "$POINTER_PATH"
printf '  控制入口   %s/connector.sh\n' "$TARGET"
printf '  下一步     feedstock-connector status\n' >&2
printf '             启动/重启：feedstock-connector start | restart（或 %s/connector.sh start）\n' "$TARGET" >&2
printf '             提交接入：feedstock-connector ingest --request <请求 JSON>\n' >&2
printf '             卸载：    feedstock-connector uninstall（默认保留 data/；--purge-data 同时删除数据）\n' >&2

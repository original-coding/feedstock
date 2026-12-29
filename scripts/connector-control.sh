#!/usr/bin/env bash
# feedstock 连接器实例控制入口模板。
#
# 连接器安装器把本文件复制为 <install-dir>/connector.sh（0755）。它只读取自身所在安装目录的
# install.env、connector.env 与 data/，不依赖仓库路径；全局 CLI `feedstock-connector` 选择实例后
# 调用本入口。Windows 对应入口为 <InstallDir>\connector.cmd（connector.ps1）。
#
# 公共命令：status / info / start / stop / restart / logs / setup / ingest / download / mcp / ca / uninstall / help。
# 容器 ingest：宿主机解析请求中 files[].local_disk_path，把需转换的宿主普通可读文件复制到
# <data>/.ingest-tmp/<任务ID>/，生成请求临时副本把对应路径改写为 /data/.ingest-tmp/<任务ID>/...；
# 相对路径按当前工作目录解析，/data 或 /data/... 保持原样；不挂载宿主源文件。随后经一次性容器
# `ingest --config /data/connector.json --request -` 走常驻 serve 本地 API；成功/失败/中断清理任务
# 临时目录，start/setup 清理陈旧 .ingest-tmp 残留。用户原始请求文件不被修改。
# 容器 download：宿主机创建 <data>/.download-tmp/<任务ID>/，一次性容器运行 `download` 到容器内
# /data/.download-tmp/<任务ID>/payload，宿主机校验 SHA-256/大小后原子复制到 --out 宿主目标；不挂载
# 目标目录；成功/失败/中断清理任务临时目录，start/setup 清理陈旧 .download-tmp 残留。
# mcp config：离线读取 install.env、connector.json、PAT 与 CA（容器形态不启动 Docker/容器），输出本地
# MCP 通用配置；输出含敏感 PAT（按设计），其他命令不打印 PAT、连接器凭据、私钥或证书内容。
# ca download/trust：在宿主侧使用 <安装目录>/connector-ca-trust.sh 获取/导出/信任部署 CA（容器与独立包均
# 在宿主侧执行，不进入容器、不要求连接器运行）；只写本机文件或宿主系统信任，不恢复 Web CA 页面。
# 本脚本不打印 PAT、连接器凭据、私钥或证书内容；--json 模式下 stdout 只有 JSON。

set -uo pipefail

MANAGED_MARKER='# feedstock-connector-managed: v1'
DEFAULT_STANDALONE_TIMEOUT=30
DEFAULT_CONTAINER_TIMEOUT=60
DEFAULT_STOP_TIMEOUT=15
DEFAULT_LOGS_LINES=100

SELF_PATH="${BASH_SOURCE[0]}"
SELF_RESOLVED="$(readlink -f "$SELF_PATH" 2>/dev/null || printf '%s' "$SELF_PATH")"
INSTALL_DIR="$(cd "$(dirname "$SELF_RESOLVED")" && pwd -P)"
STATE_FILE="$INSTALL_DIR/install.env"
CONNECTOR_ENV_FILE="$INSTALL_DIR/connector.env"
APP_DIR="$INSTALL_DIR/app"
NODE="$APP_DIR/runtime/bin/node"
INSTANCE_JS="$APP_DIR/dist/instance.js"
CLI_JS="$APP_DIR/dist/cli.js"
SERVER_JS="$APP_DIR/dist/server.js"
COMPOSE_FILE="$APP_DIR/docker/connector-compose.yaml"
DOCKER_CONFIG_DIR="$INSTALL_DIR/.docker-config"
CA_TRUST_HELPER="$INSTALL_DIR/connector-ca-trust.sh"
if [ -f "$CA_TRUST_HELPER" ]; then
  # shellcheck source=scripts/connector-ca-trust.sh
  . "$CA_TRUST_HELPER"
fi

STATE_LOADED=0
INSTALL_FORMAT_VALUE=""
INSTALL_KIND=""
STATE_INSTALL_DIR=""
PROJECT_NAME=""
CONNECTOR_PORT=""
MCP_PORT=""
CONNECTOR_DATA_DIR=""
HOST_UID=""
HOST_GID=""
CONNECTOR_UID=""
CONNECTOR_IMAGE=""
SOURCE_VERSION=""
GLOBAL_CLI_PATH=""

CURRENT_COMMAND=""
START_TIMEOUT=""
LOGS_LINES="$DEFAULT_LOGS_LINES"
LOGS_FOLLOW=0
INGEST_REQUEST=""
INGEST_REQUEST_SET=0
INGEST_PAT=""
INGEST_PAT_SET=0
INGEST_PAT_FILE=""
INGEST_PAT_FILE_SET=0
INGEST_HOST_TMP=""
INGEST_TASK_DIR=""
# 主目录内超过该秒数且无存活持有进程的 .ingest-tmp 任务目录会在 start/setup 时清理。
INGEST_STALE_SECONDS=3600
DOWNLOAD_PROJECT_ID=""
DOWNLOAD_FILE_ID=""
DOWNLOAD_TARGET=""
DOWNLOAD_FORCE=0
DOWNLOAD_TASK_DIR=""
DOWNLOAD_HOST_TMP=""
# .download-tmp 任务目录的陈旧清理策略与 .ingest-tmp 一致（1 小时、存活持有进程保护）。
DOWNLOAD_STALE_SECONDS=3600
# ca download/trust 临时目录（中心获取的 CA/响应头；退出时清理）。
CA_TMP_DIR=""
CA_TMP_FILE=""
CA_SOURCE=""
CA_FILE_PATH=""
CA_FINGERPRINT=""
CA_BYTES=""

cleanup_ingest_tmp() {
  if [ -n "${INGEST_TASK_DIR:-}" ] && [ -d "$INGEST_TASK_DIR" ]; then
    rm -rf -- "$INGEST_TASK_DIR" 2>/dev/null || true
  fi
  if [ -n "${INGEST_HOST_TMP:-}" ] && [ -d "$INGEST_HOST_TMP" ]; then
    rm -rf -- "$INGEST_HOST_TMP" 2>/dev/null || true
  fi
  return 0
}

cleanup_download_tmp() {
  if [ -n "${DOWNLOAD_TASK_DIR:-}" ] && [ -d "$DOWNLOAD_TASK_DIR" ]; then
    rm -rf -- "$DOWNLOAD_TASK_DIR" 2>/dev/null || true
  fi
  if [ -n "${DOWNLOAD_HOST_TMP:-}" ]; then
    rm -f -- "$DOWNLOAD_HOST_TMP" 2>/dev/null || true
  fi
  return 0
}

cleanup_ca_tmp() {
  if [ -n "${CA_TMP_FILE:-}" ]; then
    rm -f -- "$CA_TMP_FILE" 2>/dev/null || true
  fi
  if [ -n "${CA_TMP_DIR:-}" ] && [ -d "$CA_TMP_DIR" ]; then
    rm -rf -- "$CA_TMP_DIR" 2>/dev/null || true
  fi
  return 0
}

cleanup_task_temps() {
  cleanup_ingest_tmp
  cleanup_download_tmp
  cleanup_ca_tmp
  return 0
}
trap cleanup_task_temps EXIT
trap 'cleanup_task_temps; exit 130' INT
trap 'cleanup_task_temps; exit 143' TERM
trap 'cleanup_task_temps; exit 129' HUP

# ---------------------------------------------------------------------------
# Output / error helpers
# ---------------------------------------------------------------------------

die() { # message [next-step]
  printf '错误：%s\n' "$1" >&2
  printf '下一步：%s\n' "${2:-请查看日志或重新运行连接器安装器。}" >&2
  exit 1
}

usage_error() { # message [next-step]
  printf '错误：%s\n' "$1" >&2
  printf '下一步：%s\n' "${2:-运行 feedstock-connector help 查看用法。}" >&2
  exit 2
}

warn() {
  printf '提示：%s\n' "$*" >&2
}

# ---------------------------------------------------------------------------
# env file parsing (same quoting rules as the installers)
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

load_state() {
  [ "$STATE_LOADED" -eq 1 ] && return 0
  STATE_LOADED=1
  INSTALL_FORMAT_VALUE=""
  INSTALL_KIND=""
  STATE_INSTALL_DIR=""
  PROJECT_NAME=""
  CONNECTOR_PORT=""
  MCP_PORT=""
  CONNECTOR_DATA_DIR=""
  HOST_UID=""
  HOST_GID=""
  CONNECTOR_UID=""
  CONNECTOR_IMAGE=""
  SOURCE_VERSION=""
  GLOBAL_CLI_PATH=""

  if [ -f "$STATE_FILE" ]; then
    INSTALL_FORMAT_VALUE="$(env_file_get "$STATE_FILE" INSTALL_FORMAT)"
    INSTALL_KIND="$(env_file_get "$STATE_FILE" INSTALL_KIND)"
    STATE_INSTALL_DIR="$(env_file_get "$STATE_FILE" INSTALL_DIR)"
    PROJECT_NAME="$(env_file_get "$STATE_FILE" PROJECT_NAME)"
    CONNECTOR_PORT="$(env_file_get "$STATE_FILE" CONNECTOR_PORT)"
    MCP_PORT="$(env_file_get "$STATE_FILE" MCP_PORT)"
    CONNECTOR_DATA_DIR="$(env_file_get "$STATE_FILE" CONNECTOR_DATA_DIR)"
    HOST_UID="$(env_file_get "$STATE_FILE" HOST_UID)"
    HOST_GID="$(env_file_get "$STATE_FILE" HOST_GID)"
    CONNECTOR_UID="$(env_file_get "$STATE_FILE" CONNECTOR_UID)"
    CONNECTOR_IMAGE="$(env_file_get "$STATE_FILE" CONNECTOR_IMAGE)"
    SOURCE_VERSION="$(env_file_get "$STATE_FILE" SOURCE_VERSION)"
    GLOBAL_CLI_PATH="$(env_file_get "$STATE_FILE" GLOBAL_CLI_PATH)"
  fi

  # connector.env holds compose/runtime variables for container installs.
  if [ -f "$CONNECTOR_ENV_FILE" ]; then
    [ -n "$PROJECT_NAME" ] || PROJECT_NAME="$(env_file_get "$CONNECTOR_ENV_FILE" COMPOSE_PROJECT_NAME)"
    [ -n "$CONNECTOR_PORT" ] || CONNECTOR_PORT="$(env_file_get "$CONNECTOR_ENV_FILE" CONNECTOR_PORT)"
    [ -n "$MCP_PORT" ] || MCP_PORT="$(env_file_get "$CONNECTOR_ENV_FILE" MCP_PORT)"
    [ -n "$CONNECTOR_IMAGE" ] || CONNECTOR_IMAGE="$(env_file_get "$CONNECTOR_ENV_FILE" CONNECTOR_IMAGE)"
    [ -n "$CONNECTOR_DATA_DIR" ] || CONNECTOR_DATA_DIR="$(env_file_get "$CONNECTOR_ENV_FILE" CONNECTOR_DATA_DIR)"
    [ -n "$CONNECTOR_UID" ] || CONNECTOR_UID="$(env_file_get "$CONNECTOR_ENV_FILE" CONNECTOR_UID)"
    [ -n "$HOST_GID" ] || HOST_GID="$(env_file_get "$CONNECTOR_ENV_FILE" HOST_GID)"
  fi
  # Standalone installs may record DATA_DIR instead of CONNECTOR_DATA_DIR.
  if [ -z "$CONNECTOR_DATA_DIR" ] && [ -f "$STATE_FILE" ]; then
    CONNECTOR_DATA_DIR="$(env_file_get "$STATE_FILE" DATA_DIR)"
  fi
  [ -n "$CONNECTOR_DATA_DIR" ] || CONNECTOR_DATA_DIR="$INSTALL_DIR/data"
  case "$CONNECTOR_DATA_DIR" in
    /*) ;;
    *) CONNECTOR_DATA_DIR="$INSTALL_DIR/$CONNECTOR_DATA_DIR" ;;
  esac
  [ -n "$CONNECTOR_PORT" ] || CONNECTOR_PORT=9044
  [ -n "$CONNECTOR_UID" ] || CONNECTOR_UID="$(id -u 2>/dev/null || printf '0')"
  [ -n "$HOST_GID" ] || HOST_GID="$(id -g 2>/dev/null || printf '0')"
  [ -n "$HOST_UID" ] || HOST_UID="$(id -u 2>/dev/null || printf '0')"
  [ -n "$PROJECT_NAME" ] || PROJECT_NAME="feedstock-connector"
}

require_valid_install() {
  load_state
  if [ ! -f "$STATE_FILE" ]; then
    usage_error "不是有效的 feedstock 连接器安装目录（缺少 install.env）：$INSTALL_DIR" \
      "请使用连接器安装器安装；若已安装，请检查安装目录是否正确。"
  fi
  if [ "$INSTALL_FORMAT_VALUE" != "1" ]; then
    usage_error "安装状态文件无效（INSTALL_FORMAT 必须为 1）：$STATE_FILE" \
      "请重新运行连接器安装器升级/修复安装。"
  fi
  case "$INSTALL_KIND" in
    container|standalone) ;;
    windows)
      usage_error "当前安装的 INSTALL_KIND=windows，应使用 <InstallDir>\\connector.cmd 实例控制入口" \
        "请通过全局 CLI feedstock-connector 调用，或运行安装目录下的 connector.cmd。"
      ;;
    *)
      usage_error "安装状态缺少或包含非法的 INSTALL_KIND（需要 container|standalone|windows）：$STATE_FILE" \
        "请使用新版连接器安装器重新安装/升级（旧安装布局不再支持）。"
      ;;
  esac
  case "$CONNECTOR_DATA_DIR" in
    /*) ;;
    *) usage_error "数据目录必须是绝对路径：$CONNECTOR_DATA_DIR" "请检查 install.env 后重试，或重新运行安装器。" ;;
  esac
  if [ -n "$STATE_INSTALL_DIR" ]; then
    local self_real state_real
    self_real="$(cd "$INSTALL_DIR" 2>/dev/null && pwd -P || printf '%s' "$INSTALL_DIR")"
    state_real="$(cd "$STATE_INSTALL_DIR" 2>/dev/null && pwd -P || true)"
    if [ -z "$state_real" ] || [ "$state_real" != "$self_real" ]; then
      usage_error "安装状态与当前目录不一致（install.env 的 INSTALL_DIR=$STATE_INSTALL_DIR，当前安装目录=$INSTALL_DIR）" \
        "请使用安装目录对应的路径执行，或重新运行连接器安装器。"
    fi
  fi
}

# ---------------------------------------------------------------------------
# JSON / small helpers
# ---------------------------------------------------------------------------

json_escape() {
  # Escape a string for a JSON string literal: quotes, backslash, and every C0 control byte
  # (newline/CR/tab use short forms; other control bytes use \u00XX so the output stays valid JSON).
  local s="${1-}" out="" i=0 len c code
  local LC_ALL=C
  len=${#s}
  while [ "$i" -lt "$len" ]; do
    c="${s:i:1}"
    case "$c" in
      '\') out+='\\' ;;
      '"') out+='\"' ;;
      $'\n') out+='\n' ;;
      $'\r') out+='\r' ;;
      $'\t') out+='\t' ;;
      *)
        printf -v code '%d' "'$c" 2>/dev/null || code=63
        if [ "$code" -lt 32 ]; then
          printf -v c '\\u%04x' "$code"
          out+="$c"
        else
          out+="$c"
        fi
        ;;
    esac
    i=$((i + 1))
  done
  printf '%s' "$out"
}

process_state_label() {
  case "$1" in
    running) printf '运行中' ;;
    stopped) printf '未运行' ;;
    *) printf '未知' ;;
  esac
}

config_center_url() {
  local cfg="$1" value
  [ -f "$cfg" ] || return 0
  value="$(sed -n 's/.*"center_url"[[:space:]]*:[[:space:]]*"\([^"\\]*\)".*/\1/p' "$cfg" | head -n1)"
  # Never echo malformed URLs or anything that could carry embedded credentials.
  case "$value" in
    https://*) ;;
    *) return 0 ;;
  esac
  case "$value" in
    *@*|*\"*|*\\*|*' '*|*$'\n'*|*$'\r'*) return 0 ;;
  esac
  printf '%s' "$value"
}

# ---------------------------------------------------------------------------
# Docker / container helpers
# ---------------------------------------------------------------------------

ensure_docker_config() {
  if [ -n "${DOCKER_CONFIG:-}" ]; then
    mkdir -p "$DOCKER_CONFIG" 2>/dev/null || true
    return 0
  fi
  local def="${HOME:-/root}/.docker" need=0
  if [ ! -d "$def" ]; then
    mkdir -p "$def" 2>/dev/null || need=1
  fi
  if [ -d "$def" ] && { [ ! -w "$def" ] || { [ -d "$def/buildx" ] && [ ! -w "$def/buildx" ]; }; }; then
    need=1
  fi
  if [ "$need" -eq 1 ]; then
    export DOCKER_CONFIG="$DOCKER_CONFIG_DIR"
    mkdir -p "$DOCKER_CONFIG" 2>/dev/null || die "无法创建可写的 Docker 配置目录：$DOCKER_CONFIG" "请检查安装目录权限后重试。"
  fi
}

docker_raw() {
  env -u COMPOSE_PROJECT_NAME -u COMPOSE_FILE -u COMPOSE_PROFILES -u COMPOSE_ENV_FILES \
    -u CONNECTOR_IMAGE -u CONNECTOR_PORT -u CONNECTOR_DATA_DIR -u CONNECTOR_UID -u HOST_GID \
    docker "$@"
}

compose() {
  ensure_docker_config
  docker_raw compose -p "$PROJECT_NAME" --env-file "$CONNECTOR_ENV_FILE" -f "$COMPOSE_FILE" "$@"
}

require_container_runtime() {
  local retry="${CURRENT_COMMAND:-start}"
  command -v docker >/dev/null 2>&1 || die "未找到 Docker；无法管理容器化连接器。" \
    "请先安装并启动 Docker，然后重试：feedstock-connector ${retry}"
  [ -n "$CONNECTOR_IMAGE" ] || die "install.env 缺少 CONNECTOR_IMAGE；无法管理连接器容器。" \
    "请重新运行连接器安装器恢复安装。"
  [ -f "$CONNECTOR_ENV_FILE" ] || die "缺少运行期 env 文件：$CONNECTOR_ENV_FILE" \
    "请重新运行连接器安装器恢复安装。"
  [ -f "$COMPOSE_FILE" ] || die "缺少 Compose 文件：$COMPOSE_FILE" \
    "请重新运行连接器安装器恢复安装。"
  docker info >/dev/null 2>&1 || die "Docker 服务不可用；无法管理容器化连接器。" \
    "请启动 Docker 服务后重试：feedstock-connector ${retry}（或先运行 feedstock-connector status 检查）"
}

container_image_available() {
  [ -n "$CONNECTOR_IMAGE" ] && docker image inspect "$CONNECTOR_IMAGE" >/dev/null 2>&1
}

container_status_query_available() {
  command -v docker >/dev/null 2>&1 || return 1
  [ -n "$CONNECTOR_IMAGE" ] || return 1
  docker info >/dev/null 2>&1 || return 1
  container_image_available || return 1
  return 0
}

container_state() {
  if ! command -v docker >/dev/null 2>&1; then
    printf 'unknown'
    return 0
  fi
  local cid st
  if ! cid="$(compose ps -q connector 2>/dev/null)"; then
    printf 'unknown'
    return 0
  fi
  cid="$(printf '%s\n' "$cid" | head -n1)"
  if [ -z "$cid" ]; then
    printf 'stopped'
    return 0
  fi
  st="$(docker_raw inspect -f '{{.State.Status}}' "$cid" 2>/dev/null || true)"
  case "$st" in
    running|restarting) printf 'running' ;;
    exited|dead|created|paused|removing) printf 'stopped' ;;
    *) printf 'unknown' ;;
  esac
}

wait_container_ready() {
  local timeout="$1" start="$SECONDS" cid status
  while [ $((SECONDS - start)) -lt "$timeout" ]; do
    cid="$(compose ps -q connector 2>/dev/null | head -n1 || true)"
    if [ -n "$cid" ]; then
      status="$(docker_raw inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$cid" 2>/dev/null || true)"
      case "$status" in
        healthy|running) return 0 ;;
      esac
    fi
    sleep 0.5
  done
  return 1
}

run_container_instance() { # subcmd json_flag process_state
  local subcmd="$1" json_flag="$2" state="$3"
  ensure_docker_config
  local -a dargs=(run --rm --pull=never --entrypoint node --network host --user "$CONNECTOR_UID:$HOST_GID" -v "$CONNECTOR_DATA_DIR:/data:ro")
  local -a iargs=(/app/dist/instance.js "$subcmd" --install-dir "$INSTALL_DIR" --data-dir /data --display-data-dir "$CONNECTOR_DATA_DIR" --install-kind container --control-entry "$INSTALL_DIR/connector.sh" --process-state "$state" --source-version "$SOURCE_VERSION")
  [ "$json_flag" -eq 1 ] && iargs+=(--json)
  docker_raw "${dargs[@]}" "$CONNECTOR_IMAGE" "${iargs[@]}"
}

# ---------------------------------------------------------------------------
# Standalone process helpers
# ---------------------------------------------------------------------------

require_standalone_node() {
  [ -x "$NODE" ] || die "缺少连接器 Node 运行时：$NODE" "请重新运行连接器安装器恢复安装。"
}

require_standalone_status_runtime() {
  require_standalone_node
  [ -f "$INSTANCE_JS" ] || die "缺少状态查询组件：$INSTANCE_JS" "请重新运行连接器安装器恢复安装。"
}

require_standalone_cli() {
  require_standalone_node
  [ -f "$CLI_JS" ] || die "缺少连接器 CLI：$CLI_JS" "请重新运行连接器安装器恢复安装。"
}

standalone_pid() {
  local pid_file="$INSTALL_DIR/.run/connector.pid" pid
  [ -f "$pid_file" ] || return 1
  [ -L "$pid_file" ] && return 1
  pid="$(head -n1 "$pid_file" 2>/dev/null | tr -d '[:space:]')"
  case "$pid" in
    ''|*[!0-9]*) return 1 ;;
  esac
  [ "$pid" -gt 1 ] || return 1
  printf '%s' "$pid"
}

pid_alive() {
  kill -0 "$1" 2>/dev/null
}

pid_is_connector() {
  local pid="$1" cmdline=""
  if [ -r "/proc/$pid/cmdline" ]; then
    cmdline="$(tr '\0' ' ' <"/proc/$pid/cmdline" 2>/dev/null || true)"
    case "$cmdline" in
      *server.js*) return 0 ;;
      *) return 1 ;;
    esac
  fi
  return 0
}

standalone_process_state() {
  local pid
  if ! pid="$(standalone_pid)"; then
    printf 'stopped'
    return 0
  fi
  if ! pid_alive "$pid"; then
    printf 'stopped'
    return 0
  fi
  if ! pid_is_connector "$pid"; then
    printf 'stopped'
    return 0
  fi
  printf 'running'
}

probe_connector_port() {
  # Ready only when both the HTTPS connector port and the local MCP HTTP loopback port accept TCP.
  "$NODE" -e '
    const fs = require("fs");
    const net = require("net");
    let cfg;
    try { cfg = JSON.parse(fs.readFileSync(process.argv[1], "utf8")); } catch { process.exit(1); }
    const host = (cfg.listen_host === "0.0.0.0" || cfg.listen_host === "::" || !cfg.listen_host) ? "127.0.0.1" : cfg.listen_host;
    const listenPort = Number(cfg.listen_port);
    const rawMcp = Number(cfg.mcp_listen_port);
    const mcpPort = Number.isInteger(rawMcp) && rawMcp >= 1 && rawMcp <= 65535 ? rawMcp : listenPort + 1;
    if (!(listenPort >= 1 && listenPort <= 65535) || !(mcpPort >= 1 && mcpPort <= 65535) || mcpPort === listenPort) process.exit(1);
    let pending = 2;
    let failed = false;
    const finish = (ok) => {
      if (!ok) failed = true;
      pending -= 1;
      if (pending === 0) process.exit(failed ? 1 : 0);
    };
    const check = (h, p) => {
      const socket = net.connect({ host: h, port: p });
      const done = (ok) => { try { socket.destroy(); } catch {} finish(ok); };
      socket.on("connect", () => done(true));
      socket.on("error", () => done(false));
    };
    check(host, listenPort);
    check("127.0.0.1", mcpPort);
    setTimeout(() => process.exit(1), 800);
  ' "$CONNECTOR_DATA_DIR/connector.json" >/dev/null 2>&1
}

wait_standalone_ready() {
  local timeout="$1" pid="$2" start="$SECONDS"
  while [ $((SECONDS - start)) -lt "$timeout" ]; do
    if ! pid_alive "$pid"; then
      return 1
    fi
    if probe_connector_port; then
      return 0
    fi
    sleep 0.25
  done
  return 1
}

print_log_tail() { # file [lines]
  local file="$1" lines="${2:-20}"
  [ -f "$file" ] || return 0
  tail -n "$lines" -- "$file" 2>/dev/null || true
}

# ---------------------------------------------------------------------------
# status / info
# ---------------------------------------------------------------------------

cmd_status() {
  local json_flag="${1:-0}"
  case "$INSTALL_KIND" in
    standalone) cmd_status_standalone "$json_flag" ;;
    container) cmd_status_container "$json_flag" ;;
  esac
}

cmd_info() {
  local json_flag="${1:-0}"
  case "$INSTALL_KIND" in
    standalone) cmd_info_standalone "$json_flag" ;;
    container) cmd_info_container "$json_flag" ;;
  esac
}

cmd_status_standalone() {
  local json_flag="$1" state
  require_standalone_status_runtime
  state="$(standalone_process_state)"
  local -a args=(status --install-dir "$INSTALL_DIR" --process-state "$state")
  [ "$json_flag" -eq 1 ] && args+=(--json)
  "$NODE" "$INSTANCE_JS" "${args[@]}"
}

cmd_info_standalone() {
  local json_flag="$1"
  require_standalone_status_runtime
  local -a args=(info --install-dir "$INSTALL_DIR")
  [ "$json_flag" -eq 1 ] && args+=(--json)
  "$NODE" "$INSTANCE_JS" "${args[@]}"
}

fallback_container_status() { # json_flag process_state
  local json_flag="$1" state="$2"
  local cfg="$CONNECTOR_DATA_DIR/connector.json" pat="$CONNECTOR_DATA_DIR/secrets/pat.txt" center=""
  center="$(config_center_url "$cfg")"
  if [ "$json_flag" -eq 1 ]; then
    printf '{\n'
    printf '  "install_kind": "container",\n'
    printf '  "install_dir": "%s",\n' "$(json_escape "$INSTALL_DIR")"
    printf '  "config_path": "%s",\n' "$(json_escape "$cfg")"
    printf '  "pat_file": "%s",\n' "$(json_escape "$pat")"
    printf '  "center_url": "%s",\n' "$(json_escape "$center")"
    printf '  "process_state": "%s",\n' "$state"
    printf '  "online": "unknown",\n'
    printf '  "control_entry": "%s"\n' "$(json_escape "$INSTALL_DIR/connector.sh")"
    printf '}\n'
    return 0
  fi
  printf 'feedstock 连接器状态\n'
  printf '  安装类型:   container\n'
  printf '  安装目录:   %s\n' "$INSTALL_DIR"
  printf '  配置文件:   %s\n' "$cfg"
  printf '  PAT 文件:   %s\n' "$pat"
  printf '  中心地址:   %s\n' "${center:-（未知）}"
  printf '  控制入口:   %s\n' "$INSTALL_DIR/connector.sh"
  printf '  进程状态:   %s (%s)\n' "$(process_state_label "$state")" "$state"
  printf '  中心在线:   未知（无法向中心确认） (unknown)\n'
  printf '\n提示：Docker 或连接器镜像不可用，无法在容器内查询在线状态；以上信息来自安装目录。\n'
  printf '下一步:\n'
  printf '  - 检查 Docker 服务与连接器镜像后重试：feedstock-connector status\n'
  printf '  - 启动连接器：feedstock-connector start\n'
  printf '  - 查看日志：feedstock-connector logs --lines 100\n'
}

container_info_from_host() { # json_flag [show_warning]
  local json_flag="$1" show_warning="${2:-1}"
  local cfg="$CONNECTOR_DATA_DIR/connector.json" pat="$CONNECTOR_DATA_DIR/secrets/pat.txt" center="" version
  local mcp_url="" mcp_listen_port="" mcp_port=""
  center="$(config_center_url "$cfg")"
  version="${SOURCE_VERSION:-unknown}"
  if [ -f "$cfg" ]; then
    mcp_listen_port="$(mcp_config_port "$cfg")"
    if mcp_port="$(mcp_config_mcp_port "$cfg" "$mcp_listen_port" 2>/dev/null)"; then
      mcp_url="http://127.0.0.1:$mcp_port/mcp"
    fi
  fi
  if [ "$json_flag" -eq 1 ]; then
    printf '{\n'
    printf '  "install_format": 1,\n'
    printf '  "install_kind": "container",\n'
    printf '  "install_dir": "%s",\n' "$(json_escape "$INSTALL_DIR")"
    printf '  "config_path": "%s",\n' "$(json_escape "$cfg")"
    printf '  "pat_file": "%s",\n' "$(json_escape "$pat")"
    printf '  "center_url": "%s",\n' "$(json_escape "$center")"
    printf '  "control_entry": "%s",\n' "$(json_escape "$INSTALL_DIR/connector.sh")"
    printf '  "source_version": "%s",\n' "$(json_escape "$version")"
    if [ -n "$mcp_url" ]; then
      printf '  "mcp_url": "%s"\n' "$(json_escape "$mcp_url")"
    else
      printf '  "mcp_url": null\n'
    fi
    printf '}\n'
    return 0
  fi
  printf 'feedstock 连接器安装信息\n'
  printf '  安装格式:   1\n'
  printf '  安装类型:   container\n'
  printf '  安装目录:   %s\n' "$INSTALL_DIR"
  printf '  配置文件:   %s\n' "$cfg"
  printf '  PAT 文件:   %s\n' "$pat"
  printf '  中心地址:   %s\n' "${center:-（未知）}"
  printf '  控制入口:   %s\n' "$INSTALL_DIR/connector.sh"
  if [ -n "$mcp_url" ]; then
    printf '  MCP 地址:   %s（仅本机 HTTP 回环；无需 CA）\n' "$mcp_url"
  else
    printf '  MCP 地址:   （未知）\n'
  fi
  printf '  版本:       %s\n' "$version"
  if [ "$show_warning" -eq 1 ]; then
    printf '\n提示：Docker 或连接器镜像不可用，以上信息来自安装目录。\n'
  fi
  printf '\n下一步:\n'
  printf '  - 查看运行状态：feedstock-connector status\n'
  printf '  - 查看日志：feedstock-connector logs --lines 100\n'
}

cmd_status_container() {
  local json_flag="$1"
  local cfg="$CONNECTOR_DATA_DIR/connector.json"
  if [ ! -f "$cfg" ]; then
    usage_error "连接器尚未完成 setup（缺少配置文件：$cfg）" "请先完成配置：feedstock-connector setup"
  fi
  local state
  state="$(container_state)"
  if container_status_query_available; then
    run_container_instance status "$json_flag" "$state"
    return $?
  fi
  fallback_container_status "$json_flag" "$state"
}

cmd_info_container() {
  local json_flag="$1"
  local cfg="$CONNECTOR_DATA_DIR/connector.json"
  if [ ! -f "$cfg" ]; then
    usage_error "连接器尚未完成 setup（缺少配置文件：$cfg）" "请先完成配置：feedstock-connector setup"
  fi
  # info 只展示安装元数据；直接读取宿主配置/install.env，避免每次启动一次性容器。
  container_info_from_host "$json_flag" 0
}

# ---------------------------------------------------------------------------
# start / stop / restart
# ---------------------------------------------------------------------------

parse_start_timeout() {
  START_TIMEOUT=""
  local arg
  while [ $# -gt 0 ]; do
    case "$1" in
      --timeout)
        [ -n "${2:-}" ] || usage_error "--timeout 需要秒数" "示例：feedstock-connector ${CURRENT_COMMAND:-start} --timeout 30"
        START_TIMEOUT="$2"
        shift 2
        ;;
      --timeout=*)
        START_TIMEOUT="${1#--timeout=}"
        shift
        ;;
      *)
        usage_error "未知参数：$1" "运行 feedstock-connector ${CURRENT_COMMAND:-start} --help 查看用法。"
        ;;
    esac
  done
  if [ -n "$START_TIMEOUT" ]; then
    case "$START_TIMEOUT" in
      ''|*[!0-9]*) usage_error "--timeout 需要正整数秒数：$START_TIMEOUT" "示例：feedstock-connector start --timeout 30" ;;
    esac
    if [ "$START_TIMEOUT" -lt 1 ] || [ "$START_TIMEOUT" -gt 3600 ]; then
      usage_error "--timeout 必须在 1..3600 秒之间：$START_TIMEOUT" "示例：feedstock-connector start --timeout 30"
    fi
  fi
}

cmd_start() {
  parse_start_timeout "$@"
  case "$INSTALL_KIND" in
    standalone) cmd_start_standalone "$START_TIMEOUT" ;;
    container) cmd_start_container "$START_TIMEOUT" ;;
  esac
}

cmd_start_standalone() {
  local timeout="${1:-$DEFAULT_STANDALONE_TIMEOUT}"
  require_standalone_node
  [ -f "$SERVER_JS" ] || die "缺少连接器服务入口：$SERVER_JS" "请重新运行连接器安装器恢复安装。"
  [ -f "$CONNECTOR_DATA_DIR/connector.json" ] || usage_error "连接器尚未完成 setup（缺少配置文件：$CONNECTOR_DATA_DIR/connector.json）" "请先完成配置：feedstock-connector setup"

  local state pid
  state="$(standalone_process_state)"
  if [ "$state" = "running" ]; then
    pid="$(standalone_pid || true)"
    printf '连接器已在运行（pid %s）；数据目录已保留。\n' "${pid:-unknown}"
    return 0
  fi

  local run_dir="$INSTALL_DIR/.run" log_dir="$INSTALL_DIR/logs"
  local pid_file="$run_dir/connector.pid" out_log="$log_dir/connector.out.log" err_log="$log_dir/connector.err.log"
  mkdir -p "$run_dir" "$log_dir" || die "无法创建运行/日志目录：$run_dir 或 $log_dir" "请检查安装目录权限后重试。"

  nohup "$NODE" "$SERVER_JS" --config "$CONNECTOR_DATA_DIR/connector.json" >>"$out_log" 2>>"$err_log" </dev/null &
  pid=$!
  if ! { printf '%s\n' "$pid" >"$pid_file.tmp.$$" && chmod 0600 "$pid_file.tmp.$$" && mv -f "$pid_file.tmp.$$" "$pid_file"; }; then
    rm -f "$pid_file.tmp.$$"
    kill -TERM "$pid" 2>/dev/null || true
    die "无法写入 pid 文件：$pid_file" "请检查安装目录权限后重试：feedstock-connector start"
  fi

  if wait_standalone_ready "$timeout" "$pid"; then
    printf '连接器已启动（pid %s）。\n下一步：feedstock-connector status\n' "$pid"
    return 0
  fi
  if ! pid_alive "$pid"; then
    rm -f "$pid_file"
    printf '错误：连接器启动失败（进程已退出）。\n' >&2
    if [ -s "$err_log" ]; then
      printf '%s\n' '--- logs/connector.err.log（末尾） ---' >&2
      print_log_tail "$err_log" 20 >&2
    fi
    if [ -s "$out_log" ]; then
      printf '%s\n' '--- logs/connector.out.log（末尾） ---' >&2
      print_log_tail "$out_log" 20 >&2
    fi
    printf '下一步：查看日志：feedstock-connector logs --lines 100\n' >&2
    return 1
  fi
  printf '错误：连接器在 %s 秒内未就绪（本地端口未监听）。\n' "$timeout" >&2
  printf '下一步：查看日志：feedstock-connector logs --lines 100\n' >&2
  return 1
}

cmd_stop() {
  [ $# -eq 0 ] || usage_error "stop 不接受参数：$1" "运行 feedstock-connector stop --help 查看用法。"
  case "$INSTALL_KIND" in
    standalone) cmd_stop_standalone ;;
    container) cmd_stop_container ;;
  esac
}

cmd_stop_standalone() {
  local pid_file="$INSTALL_DIR/.run/connector.pid" pid
  if ! pid="$(standalone_pid)"; then
    [ -e "$pid_file" ] && rm -f "$pid_file"
    printf '连接器未运行（没有有效的 pid 文件）；数据目录已保留：%s\n' "$CONNECTOR_DATA_DIR"
    return 0
  fi
  if ! pid_alive "$pid"; then
    rm -f "$pid_file"
    printf '连接器未运行（已清理陈旧 pid 文件）；数据目录已保留：%s\n' "$CONNECTOR_DATA_DIR"
    return 0
  fi
  if ! pid_is_connector "$pid"; then
    rm -f "$pid_file"
    printf 'pid 文件指向的不是连接器进程（pid %s）；已清理陈旧 pid 文件，未终止该进程；数据目录已保留。\n' "$pid"
    return 0
  fi

  kill -TERM "$pid" 2>/dev/null || true
  local start="$SECONDS"
  while pid_alive "$pid" && [ $((SECONDS - start)) -lt "$DEFAULT_STOP_TIMEOUT" ]; do
    sleep 0.25
  done
  if pid_alive "$pid"; then
    kill -KILL "$pid" 2>/dev/null || true
    local start2="$SECONDS"
    while pid_alive "$pid" && [ $((SECONDS - start2)) -lt 5 ]; do
      sleep 0.25
    done
  fi
  if pid_alive "$pid"; then
    die "无法停止连接器进程（pid $pid）。" "请手动检查并终止该进程后重试：kill $pid"
  fi
  rm -f "$pid_file"
  printf '连接器已停止（pid %s）；数据目录已保留：%s\n' "$pid" "$CONNECTOR_DATA_DIR"
}

cmd_stop_container() {
  require_container_runtime
  compose down --remove-orphans || die "停止连接器容器失败。" "请检查 Docker 服务后重试：feedstock-connector stop"
  printf '连接器已停止；数据目录已保留：%s\n' "$CONNECTOR_DATA_DIR"
}

cmd_restart() {
  parse_start_timeout "$@"
  local timeout="$START_TIMEOUT"
  case "$INSTALL_KIND" in
    standalone)
      cmd_stop_standalone || return $?
      cmd_start_standalone "${timeout:-$DEFAULT_STANDALONE_TIMEOUT}"
      ;;
    container)
      cmd_stop_container || return $?
      cmd_start_container "${timeout:-$DEFAULT_CONTAINER_TIMEOUT}"
      ;;
  esac
}

cmd_start_container() {
  local timeout="${1:-$DEFAULT_CONTAINER_TIMEOUT}"
  # 启动前清理陈旧任务临时目录；正在运行的任务按 .owner-pid 保护，不影响 data/ 其他内容。
  cleanup_stale_ingest_tmp
  cleanup_stale_download_tmp
  require_container_runtime
  compose up -d || die "连接器启动失败；请查看日志：feedstock-connector logs --lines 100" \
    "请确认 Docker 服务与连接器镜像可用后重试：feedstock-connector start"
  if wait_container_ready "$timeout"; then
    printf '连接器已启动（Compose 项目 %s）。\n下一步：feedstock-connector status\n' "$PROJECT_NAME"
    return 0
  fi
  printf '错误：连接器容器未在 %s 秒内就绪。\n' "$timeout" >&2
  compose logs --no-color --tail 60 connector 2>&1 | tail -n 60 >&2 || true
  printf '下一步：查看日志：feedstock-connector logs --lines 100\n' >&2
  return 1
}

# ---------------------------------------------------------------------------
# logs
# ---------------------------------------------------------------------------

parse_logs_args() {
  LOGS_LINES="$DEFAULT_LOGS_LINES"
  LOGS_FOLLOW=0
  while [ $# -gt 0 ]; do
    case "$1" in
      --lines)
        [ -n "${2:-}" ] || usage_error "--lines 需要行数" "示例：feedstock-connector logs --lines 100"
        LOGS_LINES="$2"
        shift 2
        ;;
      --lines=*)
        LOGS_LINES="${1#--lines=}"
        shift
        ;;
      -f|--follow)
        LOGS_FOLLOW=1
        shift
        ;;
      *)
        usage_error "logs 未知参数：$1" "运行 feedstock-connector logs --help 查看用法。"
        ;;
    esac
  done
  case "$LOGS_LINES" in
    ''|*[!0-9]*) usage_error "--lines 需要非负整数：$LOGS_LINES" "示例：feedstock-connector logs --lines 100" ;;
  esac
}

cmd_logs() {
  parse_logs_args "$@"
  case "$INSTALL_KIND" in
    standalone)
      local out_log="$INSTALL_DIR/logs/connector.out.log" err_log="$INSTALL_DIR/logs/connector.err.log"
      local -a files=()
      [ -f "$out_log" ] && files+=("$out_log")
      [ -f "$err_log" ] && files+=("$err_log")
      if [ "${#files[@]}" -eq 0 ]; then
        printf '暂无日志文件（连接器尚未启动或尚未产生日志）：%s\n' "$INSTALL_DIR/logs"
        return 0
      fi
      if [ "$LOGS_FOLLOW" -eq 1 ]; then
        tail -n "$LOGS_LINES" -f -- "${files[@]}"
      else
        tail -n "$LOGS_LINES" -- "${files[@]}"
      fi
      ;;
    container)
      require_container_runtime
      local -a args=(logs --no-color --tail "$LOGS_LINES")
      [ "$LOGS_FOLLOW" -eq 1 ] && args+=(-f)
      args+=(connector)
      compose "${args[@]}"
      ;;
  esac
}

# ---------------------------------------------------------------------------
# setup
# ---------------------------------------------------------------------------

setup_help() {
  load_state
  case "$INSTALL_KIND" in
    standalone)
      if [ -x "$NODE" ] && [ -f "$CLI_JS" ]; then
        "$NODE" "$CLI_JS" setup --help
        return $?
      fi
      ;;
    container)
      if command -v docker >/dev/null 2>&1 && [ -n "$CONNECTOR_IMAGE" ] && docker info >/dev/null 2>&1 && container_image_available; then
        ensure_docker_config
        if docker_raw run --rm --pull=never "$CONNECTOR_IMAGE" setup --help 2>/dev/null; then
          return 0
        fi
      fi
      ;;
  esac
  print_help_setup
  return 0
}

cmd_setup() {
  local -a forwarded=()
  local arg
  SETUP_HOST_TRUST=""
  for arg in "$@"; do
    case "$arg" in
      --install-dir|--install-dir=*|--config|--config=*|--secrets-dir|--secrets-dir=*|--storage-dir|--storage-dir=*|--listen-port|--listen-port=*)
        usage_error "setup 参数 $arg 由实例控制入口管理（数据目录固定为 $CONNECTOR_DATA_DIR，监听端口由安装器配置）" \
          "请去掉该参数后重试：feedstock-connector setup"
        ;;
    esac
    if [ "$INSTALL_KIND" = "container" ] && { [ "$arg" = "--install-system-ca" ] || [ "$arg" = "--no-install-system-ca" ]; }; then
      # 容器内无法安装宿主系统信任：映射为宿主侧处理并从容器 setup 参数中剥离。
      if [ "$arg" = "--install-system-ca" ]; then
        if [ "$SETUP_HOST_TRUST" = "no" ]; then
          usage_error "--install-system-ca 与 --no-install-system-ca 不能同时使用" "请只保留其中一个。"
        fi
        SETUP_HOST_TRUST="yes"
      else
        if [ "$SETUP_HOST_TRUST" = "yes" ]; then
          usage_error "--install-system-ca 与 --no-install-system-ca 不能同时使用" "请只保留其中一个。"
        fi
        SETUP_HOST_TRUST="no"
      fi
      continue
    fi
    forwarded+=("$arg")
  done

  # `setup -- --help` is a literal argument forwarded after the separator: show the same help as
  # `setup --help` instead of failing the TTY requirement.
  for arg in ${forwarded[@]+"${forwarded[@]}"}; do
    if [ "$arg" = "--help" ] || [ "$arg" = "-h" ]; then
      setup_help
      return $?
    fi
  done

  local non_interactive=0
  for arg in ${forwarded[@]+"${forwarded[@]}"}; do
    [ "$arg" = "--non-interactive" ] && non_interactive=1
  done
  if [ "$non_interactive" -ne 1 ]; then
    if [ ! -t 0 ] || [ ! -t 1 ]; then
      usage_error "交互式 setup 需要 TTY；自动化请传入 --non-interactive 与所需参数（例如 --ca-fingerprint/--username/--password-file）" \
        "示例：feedstock-connector setup --non-interactive --username <用户> --password-file <文件> --ca-fingerprint <指纹>"
    fi
  fi

  if [ "$INSTALL_KIND" = "container" ]; then
    cmd_setup_container ${forwarded[@]+"${forwarded[@]}"}
  else
    cmd_setup_standalone ${forwarded[@]+"${forwarded[@]}"}
  fi
}

# 宿主侧系统信任（容器 setup 与安装器共用逻辑）：检查 -> 确认/尝试 -> 安装 -> 复检；失败不阻塞。
# $1 auto|yes|no；$2 是否交互（0/1）。
handle_host_system_trust() {
  local mode="${1:-auto}" interactive="${2:-0}" ca_file="$CONNECTOR_DATA_DIR/secrets/ca.crt" state=""
  if ! declare -F ca_trust_apply_host >/dev/null 2>&1; then
    warn "缺少 CA 系统信任辅助库（$CA_TRUST_HELPER）；跳过系统信任检查/安装"
    return 0
  fi
  ca_trust_apply_host "$ca_file" "$mode" "$interactive"
  case "$CA_TRUST_ACTION" in
    already_trusted|installed)
      printf '系统信任: %s\n' "$CA_TRUST_SUMMARY"
      ;;
    *)
      printf '提示：系统信任: %s\n' "$CA_TRUST_SUMMARY" >&2
      if [ -n "${CA_TRUST_MANUAL_COMMAND:-}" ]; then printf '手工命令: %s\n' "$CA_TRUST_MANUAL_COMMAND" >&2; fi
      ;;
  esac
  state="$(ca_trust_action_state "$CA_TRUST_ACTION")"
  ca_trust_update_install_env "$STATE_FILE" "$state" "${CA_TRUST_STORE:-}" 2>/dev/null || true
  return 0
}

cmd_setup_standalone() {
  require_standalone_node
  [ -f "$CLI_JS" ] || die "缺少连接器 CLI：$CLI_JS" "请重新运行连接器安装器恢复安装。"
  local was_running=0
  [ "$(standalone_process_state)" = "running" ] && was_running=1
  if [ "$was_running" -eq 1 ]; then
    cmd_stop_standalone || return $?
  fi
  "$NODE" "$CLI_JS" setup --install-dir "$CONNECTOR_DATA_DIR" "$@"
  local rc=$?
  if [ "$rc" -ne 0 ]; then
    printf '错误：setup 失败（退出码 %s）。\n下一步：检查上面的错误信息并重新运行：feedstock-connector setup\n' "$rc" >&2
    return "$rc"
  fi
  sync_state_mcp_port
  if [ "$was_running" -eq 1 ]; then
    cmd_start_standalone "$DEFAULT_STANDALONE_TIMEOUT" || return $?
    printf '连接器已重新配置并重启。\n'
  else
    printf '连接器已完成配置。\n下一步：feedstock-connector start\n'
  fi
  return 0
}

cmd_setup_container() {
  # 重新配置/重启前先清理陈旧任务临时目录（正在运行的任务按 .owner-pid 保护）。
  cleanup_stale_ingest_tmp
  cleanup_stale_download_tmp
  require_container_runtime
  local non_interactive=0 arg
  for arg in "$@"; do
    [ "$arg" = "--non-interactive" ] && non_interactive=1
  done
  compose down --remove-orphans >/dev/null 2>&1 || true
  ensure_docker_config
  local -a dargs=(run --rm --pull=never --network host --user "$CONNECTOR_UID:$HOST_GID" -v "$CONNECTOR_DATA_DIR:/data")
  if [ "$non_interactive" -eq 0 ]; then
    dargs+=(-it)
  fi
  local -a setup_args=(setup --install-dir /data --listen-port "$CONNECTOR_PORT")
  if [ $# -gt 0 ]; then
    setup_args+=("$@")
  fi
  # 宿主系统信任由本入口处理，容器内 setup 不再检查/提示/安装。
  setup_args+=(--no-install-system-ca)
  docker_raw "${dargs[@]}" "$CONNECTOR_IMAGE" "${setup_args[@]}"
  local rc=$?
  if [ "$rc" -ne 0 ]; then
    printf '错误：setup 失败（退出码 %s）。\n下一步：检查上面的错误信息并重新运行：feedstock-connector setup\n' "$rc" >&2
    return "$rc"
  fi
  sync_state_mcp_port
  cmd_start_container "$DEFAULT_CONTAINER_TIMEOUT" || return $?
  local interactive=0
  [ "$non_interactive" -eq 0 ] && interactive=1
  handle_host_system_trust "${SETUP_HOST_TRUST:-auto}" "$interactive"
  printf '连接器已重新配置并重启。\n'
  return 0
}

# ---------------------------------------------------------------------------
# ingest
# ---------------------------------------------------------------------------

parse_ingest_args() {
  INGEST_REQUEST=""
  INGEST_REQUEST_SET=0
  INGEST_PAT=""
  INGEST_PAT_SET=0
  INGEST_PAT_FILE=""
  INGEST_PAT_FILE_SET=0
  while [ $# -gt 0 ]; do
    case "$1" in
      --request)
        [ -n "${2:-}" ] || usage_error "--request 需要文件路径" "示例：feedstock-connector ingest --request request.json"
        INGEST_REQUEST="$2"
        INGEST_REQUEST_SET=1
        shift 2
        ;;
      --request=*)
        INGEST_REQUEST="${1#--request=}"
        INGEST_REQUEST_SET=1
        shift
        ;;
      --pat-file)
        [ -n "${2:-}" ] || usage_error "--pat-file 需要文件路径" "示例：feedstock-connector ingest --request request.json --pat-file pat.txt"
        INGEST_PAT_FILE="$2"
        INGEST_PAT_FILE_SET=1
        shift 2
        ;;
      --pat-file=*)
        INGEST_PAT_FILE="${1#--pat-file=}"
        INGEST_PAT_FILE_SET=1
        shift
        ;;
      --pat)
        [ -n "${2:-}" ] || usage_error "--pat 需要一个 PAT 值" "更推荐使用 --pat-file 或默认的 data/secrets/pat.txt。"
        INGEST_PAT="$2"
        INGEST_PAT_SET=1
        shift 2
        ;;
      --pat=*)
        INGEST_PAT="${1#--pat=}"
        INGEST_PAT_SET=1
        shift
        ;;
      --config|--config=*)
        usage_error "ingest 的 --config 由实例控制入口管理" "请去掉 --config 后重试：feedstock-connector ingest --request <文件>"
        ;;
      *)
        usage_error "ingest 未知参数：$1" "运行 feedstock-connector ingest --help 查看用法。"
        ;;
    esac
  done
  if [ "$INGEST_REQUEST_SET" -ne 1 ] || [ -z "$INGEST_REQUEST" ]; then
    usage_error "ingest 需要 --request <请求 JSON 文件>（或 - 从 stdin 读取）" "示例：feedstock-connector ingest --request request.json"
  fi
}

cmd_ingest() {
  local arg
  for arg in "$@"; do
    if [ "$arg" = "--help" ] || [ "$arg" = "-h" ]; then
      print_help_ingest
      return 0
    fi
  done
  case "$INSTALL_KIND" in
    standalone) cmd_ingest_standalone "$@" ;;
    container) cmd_ingest_container "$@" ;;
  esac
}

cmd_ingest_standalone() {
  parse_ingest_args "$@"
  require_standalone_cli
  local request="$INGEST_REQUEST"
  if [ "$request" != "-" ] && [ ! -f "$request" ]; then
    die "接入请求文件不存在：$request" "请检查路径后重试：feedstock-connector ingest --request <文件>"
  fi
  local cfg="$CONNECTOR_DATA_DIR/connector.json"
  if [ ! -f "$cfg" ]; then
    usage_error "连接器尚未完成 setup（缺少配置文件：$cfg）" "请先完成配置：feedstock-connector setup"
  fi
  local -a cargs=(ingest --config "$cfg" --request "$request")
  if [ "$INGEST_PAT_SET" -eq 1 ]; then
    cargs+=(--pat "$INGEST_PAT")
  fi
  if [ "$INGEST_PAT_FILE_SET" -eq 1 ]; then
    if [ ! -f "$INGEST_PAT_FILE" ]; then
      usage_error "PAT 文件不存在：$INGEST_PAT_FILE" "请先完成 setup，或使用 --pat-file 指定存在的 PAT 文件。"
    fi
    cargs+=(--pat-file "$INGEST_PAT_FILE")
  elif [ "$INGEST_PAT_SET" -ne 1 ]; then
    local pat_file="$CONNECTOR_DATA_DIR/secrets/pat.txt"
    if [ ! -f "$pat_file" ]; then
      usage_error "未找到 PAT 文件：$pat_file" "请先完成 setup，或使用 --pat-file 指定 PAT 文件。"
    fi
    cargs+=(--pat-file "$pat_file")
  fi
  "$NODE" "$CLI_JS" "${cargs[@]}"
}

# 解析/改写 helper 运行在连接器镜像内（镜像自带 node），只经 stdin/stdout 工作，不挂载宿主源目录。
container_ingest_parse_script() {
  cat <<'NODE_EOF'
'use strict';
// FEEDSTOCK_INGEST_PARSE_V1: 解析接入请求 JSON，输出去重后的 files[].local_disk_path（NUL 分隔）；不修改请求。
const fs = require('fs');
let raw = '';
try { raw = fs.readFileSync(0, 'utf8'); } catch { process.stderr.write('read-failed\n'); process.exit(4); }
let req;
try { req = JSON.parse(raw); } catch { process.stderr.write('invalid-json\n'); process.exit(3); }
const paths = [];
const seen = new Set();
const add = (p) => {
  if (typeof p === 'string' && p.length > 0 && !seen.has(p)) {
    seen.add(p);
    paths.push(p);
  }
};
if (req && Array.isArray(req.files)) {
  for (const f of req.files) {
    if (f && typeof f === 'object') add(f.local_disk_path);
  }
}
for (const p of paths) process.stdout.write(p + '\0');
NODE_EOF
}

container_ingest_rewrite_script() {
  cat <<'NODE_EOF'
'use strict';
// FEEDSTOCK_INGEST_REWRITE_V1: 按宿主映射改写 local_disk_path，输出临时请求 JSON；不修改原始请求或宿主源文件。
const fs = require('fs');
let buf;
try { buf = fs.readFileSync(0); } catch { process.stderr.write('read-failed\n'); process.exit(4); }
const sep = buf.indexOf(0);
if (sep < 0) { process.stderr.write('protocol-error\n'); process.exit(5); }
let req;
try { req = JSON.parse(buf.subarray(0, sep).toString('utf8')); } catch { process.stderr.write('invalid-json\n'); process.exit(3); }
const map = new Map();
const rest = buf.subarray(sep + 1);
let i = 0;
while (i < rest.length) {
  const a = rest.indexOf(0, i);
  if (a < 0) break;
  const b = rest.indexOf(0, a + 1);
  if (b < 0) break;
  const from = rest.subarray(i, a).toString('utf8');
  const to = rest.subarray(a + 1, b).toString('utf8');
  if (from.length > 0) map.set(from, to);
  i = b + 1;
}
if (req && Array.isArray(req.files)) {
  for (const f of req.files) {
    if (f && typeof f === 'object' && typeof f.local_disk_path === 'string' && map.has(f.local_disk_path)) {
      f.local_disk_path = map.get(f.local_disk_path);
    }
  }
}
process.stdout.write(JSON.stringify(req) + '\n');
NODE_EOF
}

container_ingest_parse_local_paths() { # request_file paths_out
  local request_file="$1" paths_out="$2" err="$INGEST_HOST_TMP/parse.err" rc=0 script
  script="$(container_ingest_parse_script)"
  ensure_docker_config
  docker_raw run --rm -i --pull=never --entrypoint node --network none \
    --user "$CONNECTOR_UID:$HOST_GID" "$CONNECTOR_IMAGE" -e "$script" \
    <"$request_file" >"$paths_out" 2>"$err" || rc=$?
  if [ "$rc" -eq 0 ]; then
    return 0
  fi
  if [ "$rc" -eq 3 ]; then
    usage_error "接入请求 JSON 无效，无法解析 local_disk_path" \
      "请检查请求文件是否为合法 JSON 后重试：feedstock-connector ingest --request <文件>"
  fi
  printf '错误：无法解析接入请求中的 local_disk_path（容器内解析失败，退出码 %s）。\n' "$rc" >&2
  if [ -s "$err" ]; then
    tail -n 5 -- "$err" >&2 || true
  fi
  printf '下一步：请确认 Docker 服务与连接器镜像可用后重试：feedstock-connector ingest --request <文件>\n' >&2
  exit 1
}

container_ingest_rewrite_request() { # input_file output_file
  local in="$1" out="$2" err="$INGEST_HOST_TMP/rewrite.err" rc=0 script
  script="$(container_ingest_rewrite_script)"
  ensure_docker_config
  docker_raw run --rm -i --pull=never --entrypoint node --network none \
    --user "$CONNECTOR_UID:$HOST_GID" "$CONNECTOR_IMAGE" -e "$script" \
    <"$in" >"$out" 2>"$err" || rc=$?
  if [ "$rc" -eq 0 ] && [ -s "$out" ]; then
    return 0
  fi
  if [ "$rc" -eq 3 ]; then
    usage_error "接入请求 JSON 无效，无法改写 local_disk_path" \
      "请检查请求文件是否为合法 JSON 后重试：feedstock-connector ingest --request <文件>"
  fi
  printf '错误：无法改写接入请求中的 local_disk_path（容器内改写失败，退出码 %s）。\n' "$rc" >&2
  if [ -s "$err" ]; then
    tail -n 5 -- "$err" >&2 || true
  fi
  printf '下一步：请确认 Docker 服务与连接器镜像可用后重试：feedstock-connector ingest --request <文件>\n' >&2
  exit 1
}

# 规范化要求：/data、/data/... 与绝对宿主路径不得包含 .、..、// 或末尾 /。
container_ingest_require_canonical_path() { # path
  local p="$1"
  case "$p" in
    /|*/..|*/../*|*/./*|*/.|*//*|*/)
      usage_error "local_disk_path 必须是规范化路径（不能包含 .、..、// 或末尾 /）：$p" \
        "请改为不含 .、..、// 且不以 / 结尾的路径后重试：feedstock-connector ingest --request <文件>"
      ;;
  esac
}

# 校验一个 local_disk_path，并设置：
#   INGEST_PATH_KIND=data|host  INGEST_PATH_REAL=真实宿主路径  INGEST_PATH_DISPLAY=错误展示路径
container_ingest_classify_path() { # path
  local p="$1" resolved="" real=""
  INGEST_PATH_KIND=""
  INGEST_PATH_REAL=""
  INGEST_PATH_DISPLAY="$p"
  case "$p" in
    *[[:cntrl:]]*)
      usage_error "local_disk_path 包含不允许的控制字符：$p" \
        "请改用不含控制字符的普通文件路径后重试：feedstock-connector ingest --request <文件>"
      ;;
  esac
  case "$p" in
    /data)
      INGEST_PATH_KIND="data"
      INGEST_PATH_REAL="$p"
      return 0
      ;;
    /data/*)
      container_ingest_require_canonical_path "$p"
      INGEST_PATH_KIND="data"
      INGEST_PATH_REAL="$p"
      return 0
      ;;
    /*)
      container_ingest_require_canonical_path "$p"
      INGEST_PATH_REAL="$p"
      ;;
    *)
      # 相对路径按 CLI 当前工作目录解析为宿主绝对路径。
      resolved="$(readlink -m -- "$p" 2>/dev/null || true)"
      if [ -z "$resolved" ] || [ "${resolved#/}" = "$resolved" ]; then
        usage_error "无法解析相对 local_disk_path：$p" \
          "请检查路径后重试：feedstock-connector ingest --request <文件>"
      fi
      INGEST_PATH_DISPLAY="$resolved"
      INGEST_PATH_REAL="$resolved"
      ;;
  esac
  # 符号链接解析为真实普通文件；悬空链接按缺失处理，链接到目录按目录处理。
  real="$(readlink -f -- "$INGEST_PATH_REAL" 2>/dev/null || true)"
  if [ -n "$real" ]; then
    INGEST_PATH_REAL="$real"
  fi
  if [ ! -e "$INGEST_PATH_REAL" ]; then
    die "接入请求引用的源文件不存在：$INGEST_PATH_DISPLAY" \
      "请确认 local_disk_path 是连接器主机上可读的普通文件（相对路径按当前工作目录解析）后重试：feedstock-connector ingest --request <文件>"
  fi
  if [ -d "$INGEST_PATH_REAL" ]; then
    usage_error "local_disk_path 指向目录，仅支持普通文件：$INGEST_PATH_DISPLAY" \
      "请把 local_disk_path 改为具体普通文件路径后重试：feedstock-connector ingest --request <文件>"
  fi
  if [ ! -f "$INGEST_PATH_REAL" ]; then
    usage_error "local_disk_path 不是普通文件（仅支持普通文件）：$INGEST_PATH_DISPLAY" \
      "请把 local_disk_path 改为具体普通文件路径后重试：feedstock-connector ingest --request <文件>"
  fi
  if [ ! -r "$INGEST_PATH_REAL" ]; then
    die "接入请求引用的源文件不可读：$INGEST_PATH_DISPLAY" \
      "请检查文件权限（当前用户需可读）后重试：feedstock-connector ingest --request <文件>"
  fi
  INGEST_PATH_KIND="host"
  return 0
}

# root 安装时宿主 data/ 归 root，容器以 CONNECTOR_UID 运行，需要把任务目录与复制文件 chown 给容器 UID。
container_task_needs_chown() {
  local host_uid="${HOST_UID:-$(id -u 2>/dev/null || printf '0')}"
  [ "$host_uid" = "0" ] && [ -n "${CONNECTOR_UID:-}" ] && [ "$CONNECTOR_UID" != "0" ]
}

cmd_ingest_container() {
  parse_ingest_args "$@"
  local cfg="$CONNECTOR_DATA_DIR/connector.json"
  if [ ! -f "$cfg" ]; then
    usage_error "连接器尚未完成 setup（缺少配置文件：$cfg）" "请先完成配置：feedstock-connector setup"
  fi
  local request="$INGEST_REQUEST"
  if [ "$request" != "-" ] && [ ! -f "$request" ]; then
    die "接入请求文件不存在：$request" "请检查路径后重试：feedstock-connector ingest --request <文件>"
  fi
  if [ "$request" != "-" ] && [ ! -r "$request" ]; then
    die "接入请求文件不可读：$request" "请检查文件权限后重试：feedstock-connector ingest --request <文件>"
  fi

  local -a dargs=(run --rm -i --pull=never --network host --user "$CONNECTOR_UID:$HOST_GID")
  local -a cargs=(ingest --config /data/connector.json --request -)
  if [ "$INGEST_PAT_SET" -eq 1 ]; then
    cargs+=(--pat "$INGEST_PAT")
  fi
  if [ "$INGEST_PAT_FILE_SET" -eq 1 ]; then
    local pf="$INGEST_PAT_FILE"
    case "$pf" in
      /data/*)
        cargs+=(--pat-file "$pf")
        ;;
      *)
        local data_real pf_dir pf_base pf_real
        data_real="$(cd "$CONNECTOR_DATA_DIR" 2>/dev/null && pwd -P || true)"
        pf_dir="$(cd "$(dirname "$pf")" 2>/dev/null && pwd -P || true)"
        pf_base="$(basename "$pf")"
        pf_real="${pf_dir:+$pf_dir/$pf_base}"
        if [ -n "$data_real" ] && [ -n "$pf_real" ] && [ "${pf_real#"$data_real"/}" != "$pf_real" ]; then
          if [ ! -f "$pf" ]; then
            usage_error "PAT 文件不存在：$pf" "请先完成 setup，或使用 --pat-file 指定存在的 PAT 文件。"
          fi
          cargs+=(--pat-file "/data/${pf_real#"$data_real"/}")
        else
          if [ ! -f "$pf" ]; then
            usage_error "PAT 文件不存在：$pf" "请先完成 setup，或使用 --pat-file 指定存在的 PAT 文件。"
          fi
          pf_real="$(cd "$(dirname "$pf")" && pwd -P)/$(basename "$pf")"
          dargs+=(-v "$pf_real:/run/feedstock-pat:ro")
          cargs+=(--pat-file /run/feedstock-pat)
        fi
        ;;
    esac
  elif [ "$INGEST_PAT_SET" -ne 1 ]; then
    local pat_file="$CONNECTOR_DATA_DIR/secrets/pat.txt"
    if [ ! -f "$pat_file" ]; then
      usage_error "未找到 PAT 文件：$pat_file" "请先完成 setup，或使用 --pat-file 指定 PAT 文件。"
    fi
    cargs+=(--pat-file /data/secrets/pat.txt)
  fi

  require_container_runtime
  dargs+=(-v "$CONNECTOR_DATA_DIR:/data")

  INGEST_HOST_TMP="$(mktemp -d "${TMPDIR:-/tmp}/feedstock-ingest.XXXXXX")" || \
    die "无法创建临时目录以解析接入请求" "请检查 TMPDIR 或系统临时目录权限后重试：feedstock-connector ingest --request <文件>"
  chmod 0700 "$INGEST_HOST_TMP" 2>/dev/null || true

  local request_file="$request"
  if [ "$request" = "-" ]; then
    request_file="$INGEST_HOST_TMP/request.json"
    ( umask 077; cat >"$request_file" ) || \
      die "无法读取标准输入中的接入请求" "请检查输入后重试：feedstock-connector ingest --request - < request.json"
    chmod 0600 "$request_file" 2>/dev/null || true
  fi

  # 先用镜像内 node 解析 JSON 并取出 local_disk_path；非法 JSON 在启动 ingest 容器前报错。
  local paths_file="$INGEST_HOST_TMP/paths.bin"
  : >"$paths_file"
  container_ingest_parse_local_paths "$request_file" "$paths_file"

  # 校验所有路径：/data/... 保持原样；宿主路径解析符号链接、校验普通可读文件并规划任务临时文件名。
  local -a map_orig=() map_real=() map_name=()
  local p total_bytes=0 seq=0 size base name i dup j
  while IFS= read -r -d '' p; do
    [ -n "$p" ] || continue
    dup=0
    for j in ${map_orig[@]+"${!map_orig[@]}"}; do
      if [ "${map_orig[$j]}" = "$p" ]; then
        dup=1
        break
      fi
    done
    [ "$dup" -eq 1 ] && continue
    container_ingest_classify_path "$p"
    if [ "$INGEST_PATH_KIND" = "data" ]; then
      continue
    fi
    size="$(stat -c '%s' -- "$INGEST_PATH_REAL" 2>/dev/null || true)"
    case "$size" in
      ''|*[!0-9]*) die "无法读取源文件大小：$INGEST_PATH_DISPLAY" "请检查文件权限后重试：feedstock-connector ingest --request <文件>" ;;
    esac
    total_bytes=$((total_bytes + size))
    seq=$((seq + 1))
    base="$(basename -- "$INGEST_PATH_REAL" 2>/dev/null || printf 'file')"
    base="$(printf '%s' "$base" | LC_ALL=C tr -c 'A-Za-z0-9._-' '_' | cut -c1-80)"
    [ -n "$base" ] || base="file"
    printf -v name '%04d-%s' "$seq" "$base"
    map_orig+=("$p")
    map_real+=("$INGEST_PATH_REAL")
    map_name+=("$name")
  done <"$paths_file"

  local request_to_send="$request_file"
  if [ "${#map_orig[@]}" -gt 0 ]; then
    # 复制前检查数据目录所在磁盘可用空间；空间不足时在启动 ingest 容器前报错并清理。
    local avail_kb="" avail_bytes=""
    avail_kb="$(df -Pk "$CONNECTOR_DATA_DIR" 2>/dev/null | awk 'NR==2 {print $4}' || true)"
    case "$avail_kb" in
      ''|*[!0-9]*) ;;
      *)
        avail_bytes=$((avail_kb * 1024))
        if [ "$total_bytes" -gt "$avail_bytes" ]; then
          die "数据目录可用空间不足：本次需复制约 $total_bytes 字节，可用约 $avail_bytes 字节" \
            "请清理数据目录所在磁盘空间或减少本次接入文件后重试：feedstock-connector ingest --request <文件>"
        fi
        ;;
    esac

    local ingest_root="$CONNECTOR_DATA_DIR/.ingest-tmp"
    mkdir -p -- "$ingest_root" || die "无法创建任务临时目录根：$ingest_root" "请检查数据目录权限后重试：feedstock-connector ingest --request <文件>"
    chmod 0700 -- "$ingest_root" 2>/dev/null || die "无法设置任务临时目录根权限：$ingest_root" "请检查数据目录权限后重试：feedstock-connector ingest --request <文件>"
    local owner="${CONNECTOR_UID:-0}:${HOST_GID:-${CONNECTOR_UID:-0}}"
    local need_chown=0
    if container_task_needs_chown; then
      need_chown=1
      chown "$owner" -- "$ingest_root" || die "无法设置任务临时目录归属（$owner）：$ingest_root" "请确认容器运行 UID 可访问数据目录后重试：feedstock-connector ingest --request <文件>"
    fi
    INGEST_TASK_DIR="$(mktemp -d "$ingest_root/task.XXXXXXXX")" || \
      die "无法创建任务临时目录" "请检查数据目录权限与磁盘空间后重试：feedstock-connector ingest --request <文件>"
    chmod 0700 -- "$INGEST_TASK_DIR" || die "无法设置任务临时目录权限：$INGEST_TASK_DIR" "请检查数据目录权限后重试：feedstock-connector ingest --request <文件>"
    printf '%s\n' "$$" >"$INGEST_TASK_DIR/.owner-pid" || die "无法写入任务临时目录持有进程标记" "请检查数据目录权限后重试：feedstock-connector ingest --request <文件>"
    chmod 0600 -- "$INGEST_TASK_DIR/.owner-pid" 2>/dev/null || true
    if [ "$need_chown" -eq 1 ]; then
      chown "$owner" -- "$INGEST_TASK_DIR" "$INGEST_TASK_DIR/.owner-pid" || die "无法设置任务临时目录归属（$owner）：$INGEST_TASK_DIR" "请确认容器运行 UID 可访问数据目录后重试：feedstock-connector ingest --request <文件>"
    fi

    local task_id dst
    task_id="$(basename -- "$INGEST_TASK_DIR")"
    local -a map_container=()
    for i in "${!map_orig[@]}"; do
      dst="$INGEST_TASK_DIR/${map_name[$i]}"
      cp -- "${map_real[$i]}" "$dst" || die "复制源文件失败：${map_orig[$i]}" "请检查源文件权限、数据目录磁盘空间后重试：feedstock-connector ingest --request <文件>"
      chmod 0600 -- "$dst" 2>/dev/null || die "无法设置复制文件权限：${map_name[$i]}" "请检查数据目录权限后重试：feedstock-connector ingest --request <文件>"
      if [ "$need_chown" -eq 1 ]; then
        chown "$owner" -- "$dst" || die "无法设置复制文件归属（$owner）：${map_name[$i]}" "请确认容器运行 UID 可访问数据目录后重试：feedstock-connector ingest --request <文件>"
      fi
      map_container+=("/data/.ingest-tmp/$task_id/${map_name[$i]}")
    done

    # 生成请求临时副本：原请求字节 + NUL + (原路径 NUL 容器路径 NUL)*；用户原文件不变。
    local rewrite_in="$INGEST_HOST_TMP/rewrite.in"
    {
      cat -- "$request_file"
      printf '\0'
      for i in "${!map_orig[@]}"; do
        printf '%s\0%s\0' "${map_orig[$i]}" "${map_container[$i]}"
      done
    } >"$rewrite_in" || die "无法准备请求改写输入" "请检查临时目录权限后重试：feedstock-connector ingest --request <文件>"
    chmod 0600 "$rewrite_in" 2>/dev/null || true
    local rewritten="$INGEST_HOST_TMP/request.rewritten.json"
    container_ingest_rewrite_request "$rewrite_in" "$rewritten"
    rm -f -- "$rewrite_in" 2>/dev/null || true
    request_to_send="$rewritten"
  fi

  local rc=0
  docker_raw "${dargs[@]}" "$CONNECTOR_IMAGE" "${cargs[@]}" <"$request_to_send" || rc=$?
  return "$rc"
}

# 清理陈旧 .ingest-tmp 残留：正在运行的任务（.owner-pid 仍存活）保留；其余超过
# INGEST_STALE_SECONDS 的目录/文件删除。由 start/setup 在容器启动前调用，只触碰 .ingest-tmp。
cleanup_stale_ingest_tmp() {
  local root="$CONNECTOR_DATA_DIR/.ingest-tmp" entry pid mtime now age
  [ -n "${CONNECTOR_DATA_DIR:-}" ] || return 0
  [ -d "$root" ] || return 0
  [ -L "$root" ] && return 0
  now="$(date +%s 2>/dev/null || true)"
  case "$now" in ''|*[!0-9]*) return 0 ;; esac
  for entry in "$root"/* "$root"/.[!.]* "$root"/..?*; do
    [ -e "$entry" ] || [ -L "$entry" ] || continue
    if [ -d "$entry" ] && [ ! -L "$entry" ] && [ -f "$entry/.owner-pid" ]; then
      pid="$(tr -dc '0-9' <"$entry/.owner-pid" 2>/dev/null || true)"
      if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
        continue
      fi
    fi
    mtime="$(stat -c %Y -- "$entry" 2>/dev/null || true)"
    case "$mtime" in ''|*[!0-9]*) continue ;; esac
    age=$((now - mtime))
    if [ "$age" -ge "$INGEST_STALE_SECONDS" ]; then
      rm -rf -- "$entry" 2>/dev/null || true
    fi
  done
  return 0
}

# 清理陈旧 .download-tmp 残留：策略与 .ingest-tmp 一致（.owner-pid 存活的保留；超过
# DOWNLOAD_STALE_SECONDS 的目录/文件删除）。由 start/setup 调用，只触碰 .download-tmp。
cleanup_stale_download_tmp() {
  local root="$CONNECTOR_DATA_DIR/.download-tmp" entry pid mtime now age
  [ -n "${CONNECTOR_DATA_DIR:-}" ] || return 0
  [ -d "$root" ] || return 0
  [ -L "$root" ] && return 0
  now="$(date +%s 2>/dev/null || true)"
  case "$now" in ''|*[!0-9]*) return 0 ;; esac
  for entry in "$root"/* "$root"/.[!.]* "$root"/..?*; do
    [ -e "$entry" ] || [ -L "$entry" ] || continue
    if [ -d "$entry" ] && [ ! -L "$entry" ] && [ -f "$entry/.owner-pid" ]; then
      pid="$(tr -dc '0-9' <"$entry/.owner-pid" 2>/dev/null || true)"
      if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
        continue
      fi
    fi
    mtime="$(stat -c %Y -- "$entry" 2>/dev/null || true)"
    case "$mtime" in ''|*[!0-9]*) continue ;; esac
    age=$((now - mtime))
    if [ "$age" -ge "$DOWNLOAD_STALE_SECONDS" ]; then
      rm -rf -- "$entry" 2>/dev/null || true
    fi
  done
  return 0
}

# ---------------------------------------------------------------------------
# mcp config（离线；容器形态不启动 Docker/容器）
# ---------------------------------------------------------------------------

# 读取并校验 PAT 文件，成功设置 PAT_TOKEN；失败直接 usage_error（退出 2，不输出 PAT 内容）。
# 与运行时/下载规则一致：跟随符号链接，最终目标必须是可读普通文件；令牌去首尾空白后为
# 单个不含空白/控制字符的令牌，最多 4096 字节。
read_pat_token() { # pat_file
  local pat_file="$1" text pat size bytes
  if [ ! -f "$pat_file" ] || [ ! -r "$pat_file" ]; then
    usage_error "未找到可用的 PAT 文件：$pat_file" \
      "请先完成配置（feedstock-connector setup），或检查数据目录下的 secrets/pat.txt。"
  fi
  size="$(stat -Lc '%s' -- "$pat_file" 2>/dev/null || true)"
  case "$size" in
    ''|*[!0-9]*) ;;
    *)
      if [ "$size" -gt 8192 ]; then
        usage_error "PAT 文件内容无效（文件过大）：$pat_file" \
          "请重新完成配置：feedstock-connector setup"
      fi
      ;;
  esac
  text="$(cat -- "$pat_file" 2>/dev/null || true)"
  pat="$(printf '%s' "$text" | tr -d '\r' | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//')"
  if [ -z "$pat" ]; then
    usage_error "PAT 文件内容为空：$pat_file" \
      "请先完成配置（feedstock-connector setup），或检查数据目录下的 secrets/pat.txt。"
  fi
  case "$pat" in
    *[[:space:]]*|*[[:cntrl:]]*)
      usage_error "PAT 文件内容无效（应为单个不含空白或控制字符的令牌）：$pat_file" \
        "请重新完成配置：feedstock-connector setup"
      ;;
  esac
  bytes="$(printf '%s' "$pat" | wc -c | tr -d ' ')"
  if [ "${bytes:-0}" -gt 4096 ]; then
    usage_error "PAT 文件内容无效（令牌超过 4096 字节）：$pat_file" \
      "请重新完成配置：feedstock-connector setup"
  fi
  PAT_TOKEN="$pat"
}

mcp_config_json_string() { # config key
  local cfg="$1" key="$2"
  sed -n 's/.*"'"$key"'"[[:space:]]*:[[:space:]]*"\([^"\\]*\)".*/\1/p' "$cfg" 2>/dev/null | head -n1
}

mcp_config_port() { # config
  local cfg="$1" port=""
  port="$(sed -n 's/.*"listen_port"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\).*/\1/p' "$cfg" 2>/dev/null | head -n1)"
  case "$port" in
    ''|*[!0-9]*) ;;
    *)
      if [ "$port" -ge 1 ] && [ "$port" -le 65535 ]; then printf '%s' "$port"; return 0; fi
      ;;
  esac
  port="${CONNECTOR_PORT:-}"
  case "$port" in
    ''|*[!0-9]*) ;;
    *)
      if [ "$port" -ge 1 ] && [ "$port" -le 65535 ]; then printf '%s' "$port"; return 0; fi
      ;;
  esac
  printf '9044'
}

mcp_config_host_path() { # raw path -> host path (maps container /data to the host data directory)
  local raw="$1"
  case "$raw" in
    /data) printf '%s' "$CONNECTOR_DATA_DIR" ;;
    /data/*) printf '%s/%s' "$CONNECTOR_DATA_DIR" "${raw#/data/}" ;;
    /*) printf '%s' "$raw" ;;
    *) printf '%s/%s' "$CONNECTOR_DATA_DIR" "$raw" ;;
  esac
}

# 解析本地 MCP 端口：connector.json 的 mcp_listen_port > listen_port + 1；非法/冲突配置报错（退出码 2）。
mcp_config_mcp_port() { # config listen_port
  local cfg="$1" listen_port="$2" raw=""
  raw="$(sed -n 's/.*"mcp_listen_port"[[:space:]]*:[[:space:]]*\([^,}[:space:]]*\).*/\1/p' "$cfg" 2>/dev/null | head -n1)"
  if [ -n "$raw" ]; then
    case "$raw" in
      ''|*[!0-9]*)
        printf '错误：connector.json 的 mcp_listen_port 无效：%s\n' "$raw" >&2
        printf '下一步：请修改为 1..65535 且不等于 listen_port 的整数，或重新运行 feedstock-connector setup。\n' >&2
        return 2
        ;;
    esac
    if [ "$raw" -lt 1 ] || [ "$raw" -gt 65535 ]; then
      printf '错误：connector.json 的 mcp_listen_port 必须在 1..65535 之间：%s\n' "$raw" >&2
      printf '下一步：请修改为 1..65535 且不等于 listen_port 的整数，或重新运行 feedstock-connector setup。\n' >&2
      return 2
    fi
    if [ "$raw" = "$listen_port" ]; then
      printf '错误：connector.json 的 mcp_listen_port 不能与 listen_port 相同（%s）\n' "$listen_port" >&2
      printf '下一步：请修改为不同的端口（默认 listen_port + 1），或重新运行 feedstock-connector setup。\n' >&2
      return 2
    fi
    printf '%s' "$raw"
    return 0
  fi
  if [ "$listen_port" -ge 1 ] && [ "$listen_port" -lt 65535 ]; then
    printf '%s' $((listen_port + 1))
    return 0
  fi
  printf '错误：无法从 connector.json 推导 MCP 端口（listen_port=%s 时 listen_port + 1 超出 1..65535）\n' "$listen_port" >&2
  printf '下一步：请在 connector.json 设置 mcp_listen_port（1..65535），或重新运行 feedstock-connector setup。\n' >&2
  return 2
}

# 将 connector.json 解析出的 MCP 端口同步写入 install.env 的 MCP_PORT（setup 成功更新配置后调用）。
sync_state_mcp_port() {
  local cfg="$CONNECTOR_DATA_DIR/connector.json" port mcp tmp line found=0
  [ -f "$STATE_FILE" ] || return 0
  [ -f "$cfg" ] || return 0
  port="$(mcp_config_port "$cfg")" || return 0
  mcp="$(mcp_config_mcp_port "$cfg" "$port" 2>/dev/null)" || return 0
  tmp="$STATE_FILE.tmp.$$"
  : >"$tmp" 2>/dev/null || return 0
  while IFS= read -r line || [ -n "$line" ]; do
    case "$line" in
      MCP_PORT=*)
        printf 'MCP_PORT=%s\n' "$mcp" >>"$tmp"
        found=1
        ;;
      *)
        printf '%s\n' "$line" >>"$tmp"
        ;;
    esac
  done <"$STATE_FILE"
  if [ "$found" -eq 0 ]; then
    printf 'MCP_PORT=%s\n' "$mcp" >>"$tmp"
  fi
  chmod 0644 "$tmp" 2>/dev/null || true
  if mv -f "$tmp" "$STATE_FILE" 2>/dev/null; then
    MCP_PORT="$mcp"
  else
    rm -f "$tmp" 2>/dev/null || true
  fi
  return 0
}

# 计算部署 CA 首张证书的 SHA-256 指纹（与 setup 的指纹语义一致：DER 字节的 SHA-256，小写 hex）。
mcp_config_ca_fingerprint() { # ca_file
  local ca="$1" pem b64 fp der_len
  pem="$(awk '/-----BEGIN CERTIFICATE-----/ { f = 1; next } /-----END CERTIFICATE-----/ { if (f) exit } f' "$ca" 2>/dev/null || true)"
  [ -n "$pem" ] || return 1
  b64="$(printf '%s' "$pem" | tr -d ' \t\r\n')"
  case "$b64" in
    ''|*[!A-Za-z0-9+/=]*) return 1 ;;
  esac
  der_len="$(printf '%s' "$b64" | base64 -d 2>/dev/null | wc -c | tr -d ' ')"
  [ "${der_len:-0}" -ge 64 ] || return 1
  fp="$(printf '%s' "$b64" | base64 -d 2>/dev/null | sha256sum 2>/dev/null | awk '{print $1}')"
  case "$fp" in
    ''|*[!0-9a-f]*) return 1 ;;
  esac
  [ "${#fp}" -eq 64 ] || return 1
  printf '%s' "$fp"
}

cmd_mcp() { # json_flag args...
  local json_flag="${1:-0}"
  shift || true
  if [ "${1:-}" = "--help" ] || [ "${1:-}" = "-h" ]; then
    print_help_mcp
    return 0
  fi
  if [ -z "${1:-}" ]; then
    usage_error "mcp 需要子命令 config" "运行 feedstock-connector mcp --help 查看用法。"
  fi
  if [ "$1" != "config" ]; then
    usage_error "mcp 未知子命令：$1" "运行 feedstock-connector mcp --help 查看用法。"
  fi
  shift
  local client_flag=0
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --client)
        if [ "$client_flag" -eq 1 ]; then
          usage_error "mcp config 重复参数：--client" "运行 feedstock-connector mcp --help 查看用法。"
        fi
        client_flag=1
        ;;
      *)
        usage_error "mcp config 未知参数：$1" "运行 feedstock-connector mcp --help 查看用法。"
        ;;
    esac
    shift
  done
  if [ "$client_flag" -eq 1 ] && [ "$json_flag" -eq 1 ]; then
    usage_error "mcp config 不能同时使用 --client 与 --json" "请只选择一种输出方式：--client 可直接粘贴到本机客户端，--json 用于诊断/自动化。"
  fi

  local cfg="$CONNECTOR_DATA_DIR/connector.json"
  if [ ! -f "$cfg" ]; then
    usage_error "连接器尚未完成 setup（缺少配置文件：$cfg）" "请先完成配置：feedstock-connector setup"
  fi
  PAT_TOKEN=""
  read_pat_token "$CONNECTOR_DATA_DIR/secrets/pat.txt"
  local pat="$PAT_TOKEN"

  local port mcp_port url ca_raw ca_host ca_file="" ca_fp="" data_dir="$CONNECTOR_DATA_DIR"
  port="$(mcp_config_port "$cfg")"
  mcp_port="$(mcp_config_mcp_port "$cfg" "$port")" || exit $?
  url="http://127.0.0.1:$mcp_port/mcp"
  ca_raw="$(mcp_config_json_string "$cfg" ca_cert_file)"
  if [ -n "$ca_raw" ]; then
    ca_host="$(mcp_config_host_path "$ca_raw")"
    if [ -f "$ca_host" ] && [ -r "$ca_host" ]; then
      ca_file="$ca_host"
      ca_fp="$(mcp_config_ca_fingerprint "$ca_host" 2>/dev/null || true)"
    fi
  fi
  local download_cmd='feedstock-connector-download --project-id <uuid> --file-id <uuid> --out <path>'
  local instructions='本地 MCP（HTTP 回环，无需 CA）：检索/详情/申请走 MCP；下载请在本机运行 feedstock-connector-download；如需浏览器/HTTPS 客户端信任部署 CA，可运行 feedstock-connector ca trust；仅同主机本地使用。'
  if [ "$INSTALL_KIND" = "container" ]; then
    instructions='本地 MCP（HTTP 回环，无需 CA）：检索/详情/申请走 MCP；下载请在本机运行 feedstock-connector-download；如需浏览器/HTTPS 客户端信任部署 CA，可运行 feedstock-connector ca trust；仅同主机本地使用；容器内数据目录为 /data。'
  fi

  if [ "$client_flag" -eq 1 ]; then
    # 可直接粘贴到本机 MCP 客户端的完整 JSON：顶层 mcpServers，服务条目仅 url/headers（无 type）。
    printf '{\n'
    printf '  "mcpServers": {\n'
    printf '    "feedstock_mcp": {\n'
    printf '      "url": "%s",\n' "$(json_escape "$url")"
    printf '      "headers": {\n'
    printf '        "Authorization": "Bearer %s"\n' "$(json_escape "$pat")"
    printf '      }\n'
    printf '    }\n'
    printf '  }\n'
    printf '}\n'
    return 0
  fi

  if [ "$json_flag" -eq 1 ]; then
    printf '{\n'
    printf '  "transport": "streamable-http",\n'
    printf '  "url": "%s",\n' "$(json_escape "$url")"
    printf '  "headers": {\n'
    printf '    "Authorization": "Bearer %s"\n' "$(json_escape "$pat")"
    printf '  },\n'
    if [ -n "$ca_file" ]; then
      printf '  "ca_file": "%s",\n' "$(json_escape "$ca_file")"
    else
      printf '  "ca_file": null,\n'
    fi
    if [ -n "$ca_fp" ]; then
      printf '  "ca_fingerprint": "%s",\n' "$(json_escape "$ca_fp")"
    else
      printf '  "ca_fingerprint": null,\n'
    fi
    printf '  "data_dir": "%s",\n' "$(json_escape "$data_dir")"
    printf '  "download_command": "%s",\n' "$(json_escape "$download_cmd")"
    printf '  "mcpServers": {\n'
    printf '    "feedstock_mcp": {\n'
    printf '      "url": "%s",\n' "$(json_escape "$url")"
    printf '      "headers": {\n'
    printf '        "Authorization": "Bearer %s"\n' "$(json_escape "$pat")"
    printf '      }\n'
    printf '    }\n'
    printf '  },\n'
    printf '  "instructions": "%s"\n' "$(json_escape "$instructions")"
    printf '}\n'
    return 0
  fi

  printf 'feedstock 本地 MCP 配置（仅同主机本地使用）\n'
  printf '  MCP 地址:      %s\n' "$url"
  printf '  MCP 端口:      %s（仅 127.0.0.1；Host 白名单 127.0.0.1/localhost/[::1]:%s）\n' "$mcp_port" "$mcp_port"
  printf '  传输方式:      streamable-http（明文 HTTP 回环，无需 CA）\n'
  printf '  Authorization: Bearer %s\n' "$pat"
  printf '  PAT（敏感）:   上述 Authorization 含数据源账户 PAT 明文；请勿写入日志或提交仓库。\n'
  if [ -n "$ca_file" ]; then
    printf '  CA 文件:       %s\n' "$ca_file"
  else
    printf '  CA 文件:       系统信任（未配置文件型 CA，或 CA 文件不存在）\n'
  fi
  if [ -n "$ca_fp" ]; then
    printf '  CA 指纹:       %s\n' "$ca_fp"
  else
    printf '  CA 指纹:       （无法计算）\n'
  fi
  printf '  数据目录:      %s\n' "$data_dir"
  if [ "$INSTALL_KIND" = "container" ]; then
    printf '                 （容器内挂载为 /data）\n'
  fi
  printf '  下载命令:      %s\n' "$download_cmd"
  printf '  mcpServers 示例（可直接粘贴到本机 MCP 客户端）:\n'
  printf '    {\n'
  printf '      "mcpServers": {\n'
  printf '        "feedstock_mcp": {\n'
  printf '          "url": "%s",\n' "$url"
  printf '          "headers": { "Authorization": "Bearer %s" }\n' "$pat"
  printf '        }\n'
  printf '      }\n'
  printf '    }\n'
  printf '  说明:          %s\n' "$instructions"
  printf '  提示: 运行 feedstock-connector mcp config --client 可直接输出上述纯 JSON（stdout 无其他内容）。\n'
  printf '  提示: MCP 走明文 HTTP 回环，无需 CA；如需浏览器/HTTPS 客户端信任部署 CA，可运行 feedstock-connector ca trust。\n'
  printf '  提示: 输出含敏感 PAT，请勿写入日志或提交仓库；PAT 过期/撤销需重新运行 feedstock-connector setup。\n'
  return 0
}

# ---------------------------------------------------------------------------
# ca：宿主侧获取/导出/信任部署 CA（不要求连接器运行；容器与独立包均在宿主执行）
# ---------------------------------------------------------------------------

ca_require_config() {
  local cfg="$CONNECTOR_DATA_DIR/connector.json"
  if [ ! -f "$cfg" ]; then
    usage_error "连接器尚未完成 setup（缺少配置文件：$cfg）" "请先完成配置：feedstock-connector setup"
  fi
}

# 从中心 GET /api/v1/ca 获取 CA：优先 curl；独立包宿主无 curl 时回退运行时 Node。
#   $1 中心基地址（无末尾 /）；$2 TLS 校验用 CA 文件（空=系统信任）；$3 输出 body；$4 输出 headers。
# 返回 0 成功；1 网络/TLS/HTTP 失败；2 缺少可用 HTTPS 客户端。
ca_fetch_center_ca() {
  local center="$1" ca_tls="$2" body="$3" headers="$4"
  if command -v curl >/dev/null 2>&1; then
    local -a cargs=(-fsS --max-time 20 --connect-timeout 5 -D "$headers" -o "$body")
    [ -n "$ca_tls" ] && cargs+=(--cacert "$ca_tls")
    cargs+=("$center/api/v1/ca")
    if curl "${cargs[@]}" >/dev/null 2>&1; then return 0; fi
    return 1
  fi
  if [ -n "${NODE:-}" ] && [ -x "$NODE" ]; then
    local script="$CA_TMP_DIR/fetch-ca.cjs"
    cat >"$script" <<'JS'
'use strict';
const https = require('node:https');
const fs = require('node:fs');
const [url, bodyPath, headersPath, caPath] = process.argv.slice(2);
const options = { timeout: 20000 };
if (caPath) {
  try { options.ca = fs.readFileSync(caPath); } catch { process.exit(1); }
}
const req = https.get(url, options, (res) => {
  const chunks = [];
  res.on('data', (chunk) => chunks.push(chunk));
  res.on('end', () => {
    if (res.statusCode !== 200) process.exit(2);
    try {
      fs.writeFileSync(bodyPath, Buffer.concat(chunks));
      const raw = res.headers['x-feedstock-ca-sha256'];
      const fp = Array.isArray(raw) ? (raw[0] || '') : (raw || '');
      fs.writeFileSync(headersPath, `X-Feedstock-CA-SHA256: ${fp}\n`);
    } catch { process.exit(1); }
    process.exit(0);
  });
});
req.on('timeout', () => { req.destroy(); process.exit(1); });
req.on('error', () => process.exit(1));
JS
    if "$NODE" "$script" "$center/api/v1/ca" "$body" "$headers" "$ca_tls" >/dev/null 2>&1; then return 0; fi
    return 1
  fi
  return 2
}

# 获取部署 CA 并校验：本地 <data>/secrets/ca.crt 优先；缺失时从实例中心获取并校验 TLS + 指纹响应头。
# 成功后设置 CA_SOURCE（instance|center）、CA_FILE_PATH、CA_FINGERPRINT、CA_BYTES。
ca_acquire() {
  local cfg="$CONNECTOR_DATA_DIR/connector.json" local_ca="$CONNECTOR_DATA_DIR/secrets/ca.crt"
  local fp="" center="" ca_cfg="" ca_tls="" host_ca="" hdr="" body="" headers="" frc=0

  CA_SOURCE=""; CA_FILE_PATH=""; CA_FINGERPRINT=""; CA_BYTES=""
  ca_require_config

  if [ -e "$local_ca" ] || [ -L "$local_ca" ]; then
    if [ ! -f "$local_ca" ] || [ ! -r "$local_ca" ] || [ ! -s "$local_ca" ]; then
      usage_error "本地 CA 文件不可读或为空：$local_ca" "请检查 data/secrets/ca.crt，或重新运行 feedstock-connector setup。"
    fi
    if grep -q 'PRIVATE KEY' "$local_ca" 2>/dev/null; then
      usage_error "本地 CA 文件包含私钥标记；拒绝处理：$local_ca" "请只放入部署 CA 证书（PEM）；私钥不应位于 ca.crt。"
    fi
    fp="$(mcp_config_ca_fingerprint "$local_ca" 2>/dev/null || true)"
    case "$fp" in
      ''|*[!0-9a-f]*) usage_error "本地 CA 文件无效（无法解析部署 CA 证书）：$local_ca" "请重新运行 feedstock-connector setup 或放入有效的部署 CA。" ;;
    esac
    if [ "${#fp}" -ne 64 ]; then
      usage_error "本地 CA 文件无效（证书指纹异常）：$local_ca" "请重新运行 feedstock-connector setup 或放入有效的部署 CA。"
    fi
    CA_SOURCE="instance"; CA_FILE_PATH="$local_ca"; CA_FINGERPRINT="$fp"
    CA_BYTES="$(stat -Lc '%s' -- "$local_ca" 2>/dev/null || true)"
    case "$CA_BYTES" in ''|*[!0-9]*) CA_BYTES=0 ;; esac
    return 0
  fi

  center="$(config_center_url "$cfg")"
  if [ -z "$center" ]; then
    usage_error "本地 CA 文件缺失（$local_ca），且实例未配置有效的 HTTPS 中心地址（connector.json center_url）" "请重新运行 feedstock-connector setup，或把部署 CA 放到 $local_ca 后重试。"
  fi
  center="${center%/}"
  ca_cfg="$(mcp_config_json_string "$cfg" ca_cert_file)"
  if [ -n "$ca_cfg" ]; then
    host_ca="$(mcp_config_host_path "$ca_cfg")"
    if [ -f "$host_ca" ] && [ -r "$host_ca" ]; then ca_tls="$host_ca"; fi
  fi
  CA_TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/feedstock-ca.XXXXXX" 2>/dev/null || true)"
  if [ -z "$CA_TMP_DIR" ] || [ ! -d "$CA_TMP_DIR" ]; then
    usage_error "无法创建临时目录（TMPDIR=${TMPDIR:-/tmp}）" "请检查临时目录权限与磁盘空间后重试。"
  fi
  body="$CA_TMP_DIR/ca.crt"
  headers="$CA_TMP_DIR/headers.txt"
  ca_fetch_center_ca "$center" "$ca_tls" "$body" "$headers"
  frc=$?
  if [ "$frc" -eq 2 ]; then
    usage_error "缺少可用的 HTTPS 客户端（需要 curl，或独立包运行时 Node）" "请安装 curl 后重试。"
  elif [ "$frc" -ne 0 ]; then
    usage_error "从中心获取部署 CA 失败：$center/api/v1/ca（TLS 校验或网络不可达）" "请确认中心可达且本机信任其 TLS（实例 CA 或系统信任）；也可先把部署 CA 放到 $local_ca 后重试。"
  fi
  hdr="$(sed -n 's/^[Xx]-[Ff]eedstock-[Cc][Aa]-[Ss][Hh][Aa]256:[[:space:]]*//p' "$headers" 2>/dev/null | tr -d '\r' | tr -d '[:space:]' | head -n1)"
  hdr="$(printf '%s' "$hdr" | tr 'A-F' 'a-f')"
  case "$hdr" in
    ''|*[!0-9a-f]*) usage_error "中心 CA 响应缺少或包含无效的 X-Feedstock-CA-SHA256 指纹响应头；拒绝信任" "请确认中心版本包含部署 CA 接口（GET /api/v1/ca）后重试。" ;;
  esac
  if [ "${#hdr}" -ne 64 ]; then
    usage_error "中心 CA 响应中的 X-Feedstock-CA-SHA256 指纹格式无效；拒绝信任" "请确认中心版本与部署 CA 配置后重试。"
  fi
  if [ ! -s "$body" ]; then
    usage_error "中心返回的部署 CA 为空；拒绝信任" "请确认中心部署 CA 配置后重试。"
  fi
  if grep -q 'PRIVATE KEY' "$body" 2>/dev/null; then
    usage_error "中心返回内容包含私钥标记；拒绝信任" "请检查中心部署 CA 配置；不要返回私钥。"
  fi
  fp="$(mcp_config_ca_fingerprint "$body" 2>/dev/null || true)"
  case "$fp" in
    ''|*[!0-9a-f]*) usage_error "中心返回的部署 CA 无效（无法解析证书）；拒绝信任" "请确认中心部署 CA 配置后重试。" ;;
  esac
  if [ "${#fp}" -ne 64 ]; then
    usage_error "中心返回的部署 CA 无效（证书指纹异常）；拒绝信任" "请确认中心部署 CA 配置后重试。"
  fi
  if [ "$fp" != "$hdr" ]; then
    usage_error "中心 CA 响应头中的指纹与响应体证书独立计算结果不一致；拒绝信任（期望 $hdr，实际 $fp）" "请确认中心与响应未被篡改，或改从本地 CA 文件获取。"
  fi
  CA_SOURCE="center"; CA_FILE_PATH="$body"; CA_FINGERPRINT="$fp"
  CA_BYTES="$(stat -c '%s' -- "$body" 2>/dev/null || true)"
  case "$CA_BYTES" in ''|*[!0-9]*) CA_BYTES=0 ;; esac
  return 0
}

# 把从中心获取的 CA 保存到 <data>/deployment-ca.crt（稳定路径），供 ca trust 安装与手工命令使用：
# 临时目录会在退出时清理，手工命令必须指向进程退出后仍存在且内容可复现的文件。
# 不修改 <data>/secrets/ca.crt，也不修改系统信任。
ca_persist_center_ca() {
  local src="$CA_FILE_PATH" data_dir="$CONNECTOR_DATA_DIR" target="" tmp=""
  target="$data_dir/deployment-ca.crt"
  if [ -z "$src" ] || [ ! -f "$src" ] || [ ! -s "$src" ]; then
    usage_error "中心返回的部署 CA 不可用，无法保存稳定副本" "请重试，或把部署 CA 放到 $data_dir/secrets/ca.crt 后重试。"
  fi
  if [ -d "$target" ] && [ ! -L "$target" ]; then
    die "稳定 CA 路径是目录，无法保存：$target" "请移除该目录后重试。"
  fi
  mkdir -p -- "$data_dir" || die "无法创建数据目录：$data_dir" "请检查数据目录权限后重试。"
  tmp="$(mktemp "$data_dir/.deployment-ca.XXXXXX" 2>/dev/null || true)"
  if [ -z "$tmp" ]; then
    die "无法在数据目录创建临时文件：$data_dir" "请检查数据目录权限与磁盘空间后重试。"
  fi
  CA_TMP_FILE="$tmp"
  if ! cp -- "$src" "$tmp"; then
    die "无法写入稳定 CA 副本：$target" "请检查数据目录权限与磁盘空间后重试。"
  fi
  chmod 0644 -- "$tmp" 2>/dev/null || true
  if ! mv -fT -- "$tmp" "$target"; then
    die "无法原子替换稳定 CA 副本：$target" "请检查数据目录权限与磁盘空间后重试。"
  fi
  CA_TMP_FILE=""
  CA_FILE_PATH="$target"
  CA_BYTES="$(stat -c '%s' -- "$target" 2>/dev/null || true)"
  case "$CA_BYTES" in ''|*[!0-9]*) CA_BYTES=0 ;; esac
  return 0
}

ca_download_target_check() { # target force
  local target="$1" force="$2"
  if [ -d "$target" ] && [ ! -L "$target" ]; then
    die "目标路径是目录，无法保存 CA：$target" "请将 --out 改为具体文件路径后重试。"
  fi
  if [ -e "$target" ] || [ -L "$target" ]; then
    if [ "$force" -ne 1 ]; then
      die "目标文件已存在：$target" "如需覆盖请加 --force 后重试：feedstock-connector ca download --out <路径> --force"
    fi
  fi
}

ca_emit_trust_result() { # json_flag ca_file fp platform trusted action store manual message
  local json_flag="$1" ca_file="$2" fp="$3" platform="$4" trusted="$5" action="$6" store="$7" manual="$8" message="$9"
  local manual_json="null" state=""
  if [ -n "${STATE_FILE:-}" ] && [ -f "$STATE_FILE" ] && declare -F ca_trust_update_install_env >/dev/null 2>&1; then
    case "$action" in
      already_trusted) state="trusted" ;;
      installed) state="installed" ;;
      *) state="not_installed" ;;
    esac
    ca_trust_update_install_env "$STATE_FILE" "$state" "$store" 2>/dev/null || true
  fi
  if [ -n "$manual" ]; then manual_json="\"$(json_escape "$manual")\""; fi
  if [ "$json_flag" -eq 1 ]; then
    printf '{"ca_file":"%s","ca_fingerprint":"%s","platform":"%s","trusted":%s,"action":"%s","store":"%s","manual_command":%s,"message":"%s"}\n' \
      "$(json_escape "$ca_file")" "$(json_escape "$fp")" "$(json_escape "$platform")" "$trusted" "$action" \
      "$(json_escape "$store")" "$manual_json" "$(json_escape "$message")"
    return 0
  fi
  case "$action" in
    already_trusted)
      printf '部署 CA 已受系统信任（%s），无需安装。\n' "${store:-系统信任库}"
      ;;
    installed)
      printf '部署 CA 已安装到系统受信任根证书存储（%s）。\n' "${store:-系统信任库}"
      ;;
    *)
      printf '错误：%s\n' "$message" >&2
      if [ -n "$manual" ]; then printf '手工命令: %s\n' "$manual" >&2; fi
      ;;
  esac
  return 0
}

cmd_ca_download() { # json_flag args...
  local json_flag="$1"; shift
  local out="" saw_out=0 force=0 cwd="" target="" dir="" tmp="" src="" center=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --out)
        if [ -z "${2:-}" ] || [ "${2#--}" != "$2" ]; then
          usage_error "ca download --out 需要一个文件路径" "示例：feedstock-connector ca download --out ./feedstock-deployment-ca.crt"
        fi
        out="$2"; saw_out=1; shift 2 ;;
      --out=*)
        out="${1#--out=}"
        [ -n "$out" ] || usage_error "ca download --out 必须是非空文件路径" "示例：feedstock-connector ca download --out ./feedstock-deployment-ca.crt"
        saw_out=1; shift ;;
      --force) force=1; shift ;;
      --help|-h) print_help_ca; return 0 ;;
      *) usage_error "ca download 未知参数：$1" "运行 feedstock-connector ca --help 查看用法。" ;;
    esac
  done
  if [ "$saw_out" -eq 1 ]; then
    case "$out" in
      *[[:cntrl:]]*) usage_error "ca download --out 包含不允许的控制字符" "请改用不含控制字符的文件路径后重试。" ;;
      */|*'\\') usage_error "ca download --out 必须是文件路径（不能是目录或以分隔符结尾）：$out" "请将 --out 改为具体文件路径后重试。" ;;
    esac
    local base="${out##*/}"
    case "$base" in
      ''|.|..) usage_error "ca download --out 必须是文件路径（不能是目录）：$out" "请将 --out 改为具体文件路径后重试。" ;;
    esac
    target="$(download_resolve_target "$out" 2>/dev/null || true)" || target=""
    if [ -z "$target" ]; then
      usage_error "无法解析 --out 路径：$out" "请检查目标路径后重试。"
    fi
  else
    cwd="$(pwd -P 2>/dev/null || pwd)"
    target="${cwd%/}/feedstock-deployment-ca.crt"
  fi

  ca_acquire
  src="$CA_FILE_PATH"
  if [ "$CA_SOURCE" = "instance" ] && [ "$target" = "$src" ]; then
    die "目标文件与实例 CA 文件相同：$target" "请改用其他 --out 路径；ca download 不会覆盖实例 CA。"
  fi
  ca_download_target_check "$target" "$force"
  dir="$(dirname -- "$target")"
  mkdir -p -- "$dir" || die "无法创建目标目录：$dir" "请检查目标路径与权限后重试。"
  ca_download_target_check "$target" "$force"
  tmp="$(mktemp "$dir/.feedstock-ca.XXXXXX" 2>/dev/null || true)"
  if [ -z "$tmp" ]; then
    die "无法在目标目录创建临时文件：$dir" "请检查目标目录权限与磁盘空间后重试。"
  fi
  CA_TMP_FILE="$tmp"
  if ! cp -- "$src" "$tmp"; then
    die "复制 CA 到目标目录失败" "请检查目标目录权限与磁盘空间后重试。"
  fi
  chmod 0644 -- "$tmp" 2>/dev/null || true
  ca_download_target_check "$target" "$force"
  if ! mv -fT -- "$tmp" "$target"; then
    die "无法写入目标文件：$target" "请检查目标目录权限与磁盘空间后重试。"
  fi
  CA_TMP_FILE=""

  if [ "$json_flag" -eq 1 ]; then
    printf '{"ca_file":"%s","sha256":"%s","source":"%s","bytes":%s}\n' \
      "$(json_escape "$target")" "$CA_FINGERPRINT" "$CA_SOURCE" "$CA_BYTES"
    return 0
  fi
  printf '已导出部署 CA 到：%s\n' "$target"
  printf '  SHA-256: %s\n' "$CA_FINGERPRINT"
  if [ "$CA_SOURCE" = "instance" ]; then
    printf '  来源:    实例 CA 文件（%s）\n' "$src"
  else
    center="$(config_center_url "$CONNECTOR_DATA_DIR/connector.json")"
    printf '  来源:    中心 %s/api/v1/ca\n' "${center%/}"
  fi
  printf '  大小:    %s 字节\n' "$CA_BYTES"
  printf '  说明:    仅写入本机文件；未修改系统信任与实例 CA。\n'
  printf '下一步: 安装到系统受信任根证书存储：feedstock-connector ca trust\n'
  return 0
}

cmd_ca_trust() { # json_flag args...
  local json_flag="$1"; shift
  local yes=0 ca_file="" fp="" platform="linux" trusted="false" action="" store="" manual="" message="" rc=0
  local interactive=0 allow_password=0 ans=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --yes) yes=1; shift ;;
      --help|-h) print_help_ca; return 0 ;;
      *) usage_error "ca trust 未知参数：$1" "运行 feedstock-connector ca --help 查看用法。" ;;
    esac
  done
  if ! declare -F ca_trust_inspect >/dev/null 2>&1; then
    usage_error "缺少 CA 系统信任辅助库（$CA_TRUST_HELPER）" "请重新运行连接器安装器恢复安装。"
  fi
  ca_acquire
  if [ "$CA_SOURCE" = "center" ]; then
    # 中心获取的 CA 先落到 <data>/deployment-ca.crt，保证手工命令路径在进程退出后仍可用。
    ca_persist_center_ca
  fi
  ca_file="$CA_FILE_PATH"; fp="$CA_FINGERPRINT"

  ca_trust_inspect "$ca_file"
  if [ "$CA_TRUST_STATUS" = "trusted" ]; then
    ca_emit_trust_result "$json_flag" "$ca_file" "$fp" "$platform" "true" "already_trusted" "${CA_TRUST_STORE:-}" "" "部署 CA 已受系统信任，无需安装"
    return 0
  fi
  if [ "$CA_TRUST_STATUS" = "ca_missing" ]; then
    usage_error "CA 文件不可用：${CA_TRUST_DETAIL:-未知原因}" "请重新获取或检查部署 CA 文件后重试。"
  fi
  store="${CA_TRUST_STORE:-}"
  manual="${CA_TRUST_MANUAL_COMMAND:-}"

  [ -t 0 ] && interactive=1
  if [ "$yes" -ne 1 ]; then
    if [ "$interactive" -ne 1 ]; then
      message="部署 CA 尚未受系统信任；标准输入不是终端，无法交互确认。请加 --yes 非交互安装，或手动执行手工命令"
      ca_emit_trust_result "$json_flag" "$ca_file" "$fp" "$platform" "false" "failed" "$store" "$manual" "$message"
      return 2
    fi
    printf '系统信任：未检测到部署 CA 已受信任。是否将部署 CA 安装到系统受信任根证书存储？[Y/n]: ' >&2
    if ! IFS= read -r ans; then
      # EOF/读取失败不能按默认“是”处理；取消安装并报告。
      message="已取消（未读取到确认输入，EOF 或读取失败）；未安装；部署 CA 仍未受系统信任"
      ca_emit_trust_result "$json_flag" "$ca_file" "$fp" "$platform" "false" "failed" "$store" "$manual" "$message"
      return 1
    fi
    case "$ans" in
      ''|y|Y|yes|YES|Yes|是) allow_password=1 ;;
      n|N|no|NO|No|否)
        message="已取消，未安装；部署 CA 仍未受系统信任"
        ca_emit_trust_result "$json_flag" "$ca_file" "$fp" "$platform" "false" "failed" "$store" "$manual" "$message"
        return 1
        ;;
      *)
        usage_error "无法识别的确认输入：$ans" "请输入 y 或 n 后重试（或加 --yes 非交互安装）。"
        ;;
    esac
  fi

  if ca_trust_install "$ca_file" "$allow_password"; then
    ca_emit_trust_result "$json_flag" "$ca_file" "$fp" "$platform" "true" "installed" "${CA_TRUST_STORE:-$store}" "" "${CA_TRUST_INSTALL_MESSAGE:-部署 CA 已安装到系统受信任根证书存储}"
    return 0
  fi
  manual="${CA_TRUST_MANUAL_COMMAND:-$manual}"
  store="${CA_TRUST_STORE:-$store}"
  message="${CA_TRUST_INSTALL_MESSAGE:-安装系统信任失败；未安装}"
  ca_emit_trust_result "$json_flag" "$ca_file" "$fp" "$platform" "false" "failed" "$store" "$manual" "$message"
  return 1
}

cmd_ca() { # json_flag args...
  local json_flag="${1:-0}"
  shift || true
  if [ "${1:-}" = "--help" ] || [ "${1:-}" = "-h" ]; then
    print_help_ca
    return 0
  fi
  if [ -z "${1:-}" ]; then
    usage_error "ca 需要子命令 download 或 trust" "运行 feedstock-connector ca --help 查看用法。"
  fi
  case "$1" in
    download) shift; cmd_ca_download "$json_flag" "$@" ;;
    trust) shift; cmd_ca_trust "$json_flag" "$@" ;;
    *) usage_error "ca 未知子命令：$1" "运行 feedstock-connector ca --help 查看用法。" ;;
  esac
}

print_help_ca() {
  cat <<'EOF'
feedstock-connector ca — 获取/导出/信任部署 CA（宿主侧执行；不要求连接器运行）

用法: feedstock-connector ca download [--out <文件>] [--force] [--json]
      feedstock-connector ca trust [--yes] [--json]
      feedstock-connector ca --help

说明:
  - 要求当前实例已完成 setup（全局 CLI 可用 --home <安装目录> 临时选择实例）。
  - CA 来源：优先实例 <data>/secrets/ca.crt；本地缺失时从实例配置中心 GET /api/v1/ca 获取，并用实例 CA
    或系统信任校验 TLS；校验响应头 X-Feedstock-CA-SHA256 与证书 SHA-256 指纹一致后才使用。
    ca trust 从中心获取时会保存稳定副本到 <data>/deployment-ca.crt（不覆盖 secrets/ca.crt），
    失败/拒绝/非 TTY 时的手工命令与 JSON ca_file 指向该持久路径，进程退出后仍可使用。
  - 容器/独立包均在宿主侧执行（不进入容器运行）；不恢复 Web /system/ca，不修改实例 CA 或连接器配置。
  - 不打印 PAT、连接器凭据、私钥或证书内容。

ca download:
  导出部署 CA 到本机文件；不修改系统信任、不修改实例 <data>/secrets/ca.crt。
  --out <文件>   精确目标路径；默认当前目录 feedstock-deployment-ca.crt；父目录自动创建。
  --force        目标已存在时覆盖（原子替换；目标为符号链接时替换链接本身，不写穿）。
  --json         输出 JSON（stdout 仅 JSON）：ca_file、sha256、source（instance|center）、bytes。

ca trust:
  先检查系统是否已信任；已信任输出 already_trusted 并退出 0（不提示、不修改）。
  未信任时交互确认（默认是，空回车=是）；--yes 跳过确认；EOF/读取失败按取消处理（退出 1，不安装）；
  标准输入非 TTY 且未传 --yes 时不等待输入，退出 2 并提示加 --yes。
  --yes 下 Linux 非 root 以 sudo -n 免密尝试，失败给出手工命令并退出 1；交互 TTY 允许 sudo 提示密码。
  安装后复检；支持 Debian/Ubuntu、RHEL/Fedora、SUSE、Arch、Alpine（锚文件 feedstock-connector-ca.crt）；
  不修改浏览器独立 NSS 信任库（浏览器可能需重启或单独信任）。
  --yes          非交互安装（跳过确认）
  --json         输出 JSON（stdout 仅 JSON）：ca_file、ca_fingerprint、platform（linux）、trusted（布尔）、
                 action（already_trusted|installed|failed）、store、manual_command（失败时为命令，否则 null）、message。

退出码:
  0  download 成功 / 已受信任 / 安装并复检成功
  1  ca download 目标已存在（未加 --force）、目标不可写，或 ca trust 安装/复检失败（含交互拒绝）
  2  用法错误、实例未配置、CA 不可用（本地与中心均不可用）、非 TTY 未加 --yes

示例:
  feedstock-connector ca download
  feedstock-connector ca download --out ./certs/deployment-ca.crt --force
  feedstock-connector ca download --json
  feedstock-connector ca trust
  feedstock-connector ca trust --yes
  feedstock-connector ca trust --yes --json
  feedstock-connector --home /opt/feedstock-connector ca trust --yes

下一步:
  安装后浏览器/HTTPS 客户端信任部署 CA；MCP 走本地 HTTP 回环，无需 CA。
  导出文件后可按组织流程分发到其他主机，在目标主机运行 feedstock-connector ca trust 或手动导入。
EOF
}

# ---------------------------------------------------------------------------
# download
# ---------------------------------------------------------------------------

download_validate_uuid() { # label value -> sets UUID_NORM, or usage_error
  local label="$1" v="$2"
  if ! [[ "$v" =~ ^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$ ]]; then
    usage_error "--$label 必须是 UUID：$v" "请传入合法的 UUID 后重试：feedstock-connector download --help"
  fi
  UUID_NORM="$(printf '%s' "$v" | tr 'A-F' 'a-f')"
}

# 解析宿主 --out：相对路径按当前工作目录解析；父目录解析符号链接，但保留最终目标组件（不写穿符号链接）。
download_resolve_target() { # raw out
  local raw="$1" dir base parent target
  case "$raw" in
    */*) dir="${raw%/*}"; base="${raw##*/}" ;;
    *) dir="."; base="$raw" ;;
  esac
  [ -n "$dir" ] || dir="/"
  parent="$(readlink -m -- "$dir" 2>/dev/null || true)"
  if [ -z "$parent" ]; then
    parent="$(cd "$dir" 2>/dev/null && pwd -P || true)"
  fi
  [ -n "$parent" ] || return 1
  if [ "$parent" = "/" ]; then target="/$base"; else target="$parent/$base"; fi
  printf '%s' "$target"
}

parse_download_args() {
  DOWNLOAD_PROJECT_ID=""
  DOWNLOAD_FILE_ID=""
  DOWNLOAD_TARGET=""
  DOWNLOAD_FORCE=0
  local pid="" fid="" out="" force=0 saw_pid=0 saw_fid=0 saw_out=0 raw
  while [ $# -gt 0 ]; do
    case "$1" in
      --project-id|--project-id=*)
        if [ "$1" = "--project-id" ]; then
          if [ -z "${2:-}" ] || [ "${2#--}" != "$2" ]; then
            usage_error "--project-id 需要一个 UUID" "示例：feedstock-connector download --project-id <uuid> --file-id <uuid> --out <路径>"
          fi
          pid="$2"; shift 2
        else
          pid="${1#--project-id=}"
          [ -n "$pid" ] || usage_error "--project-id 不能为空" "示例：feedstock-connector download --project-id <uuid> --file-id <uuid> --out <路径>"
          shift
        fi
        saw_pid=1
        ;;
      --file-id|--file-id=*)
        if [ "$1" = "--file-id" ]; then
          if [ -z "${2:-}" ] || [ "${2#--}" != "$2" ]; then
            usage_error "--file-id 需要一个 UUID" "示例：feedstock-connector download --project-id <uuid> --file-id <uuid> --out <路径>"
          fi
          fid="$2"; shift 2
        else
          fid="${1#--file-id=}"
          [ -n "$fid" ] || usage_error "--file-id 不能为空" "示例：feedstock-connector download --project-id <uuid> --file-id <uuid> --out <路径>"
          shift
        fi
        saw_fid=1
        ;;
      --out|--out=*)
        if [ "$1" = "--out" ]; then
          if [ -z "${2:-}" ] || [ "${2#--}" != "$2" ]; then
            usage_error "--out 需要一个文件路径" "示例：feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md"
          fi
          out="$2"; shift 2
        else
          out="${1#--out=}"
          [ -n "$out" ] || usage_error "--out 必须是非空文件路径" "示例：feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md"
          shift
        fi
        saw_out=1
        ;;
      --force) force=1; shift ;;
      --help|-h) print_help_download; exit 0 ;;
      --) usage_error "download 未知参数：--" "运行 feedstock-connector download --help 查看用法。" ;;
      -*) usage_error "download 未知参数：$1" "运行 feedstock-connector download --help 查看用法。" ;;
      *) usage_error "download 不接受位置参数：$1" "运行 feedstock-connector download --help 查看用法。" ;;
    esac
  done
  [ "$saw_pid" -eq 1 ] || usage_error "download 需要 --project-id <uuid>" "运行 feedstock-connector download --help 查看用法。"
  [ "$saw_fid" -eq 1 ] || usage_error "download 需要 --file-id <uuid>" "运行 feedstock-connector download --help 查看用法。"
  [ "$saw_out" -eq 1 ] || usage_error "download 需要 --out <目标文件路径>" "运行 feedstock-connector download --help 查看用法。"
  case "$out" in
    *[[:cntrl:]]*) usage_error "--out 包含不允许的控制字符" "请改用不含控制字符的文件路径后重试。" ;;
    */|*'\\') usage_error "--out 必须是文件路径（不能是目录或以分隔符结尾）：$out" "请将 --out 改为具体文件路径后重试。" ;;
  esac
  raw="${out##*/}"
  case "$raw" in
    ''|.|..) usage_error "--out 必须是文件路径（不能是目录）：$out" "请将 --out 改为具体文件路径后重试。" ;;
  esac
  download_validate_uuid "project-id" "$pid"
  DOWNLOAD_PROJECT_ID="$UUID_NORM"
  download_validate_uuid "file-id" "$fid"
  DOWNLOAD_FILE_ID="$UUID_NORM"
  DOWNLOAD_FORCE="$force"
  if ! DOWNLOAD_TARGET="$(download_resolve_target "$out")" || [ -z "$DOWNLOAD_TARGET" ]; then
    usage_error "无法解析 --out 路径：$out" "请检查目标路径后重试。"
  fi
}

# 目标路径前置条件（与运行时 download 规则一致）。失败退出 1，不破坏既有目标。
download_check_target() { # target force
  local target="$1" force="$2"
  if [ -d "$target" ] && [ ! -L "$target" ]; then
    die "目标路径是目录，无法保存文件：$target" "请将 --out 改为具体文件路径后重试。"
  fi
  if [ -e "$target" ] || [ -L "$target" ]; then
    if [ ! -f "$target" ] && [ ! -L "$target" ]; then
      die "目标路径不是普通文件：$target" "请更换目标路径后重试（仅支持普通文件或符号链接目标）。"
    fi
    if [ "$force" -ne 1 ]; then
      die "目标文件已存在：$target" "如需覆盖请加 --force 后重试：feedstock-connector download ... --out <路径> --force"
    fi
  fi
}

require_download_prereqs() {
  local cfg="$CONNECTOR_DATA_DIR/connector.json"
  if [ ! -f "$cfg" ]; then
    usage_error "连接器尚未完成 setup（缺少配置文件：$cfg）" "请先完成配置：feedstock-connector setup"
  fi
  PAT_TOKEN=""
  read_pat_token "$CONNECTOR_DATA_DIR/secrets/pat.txt"
}

download_json_sha() {
  printf '%s' "$1" | sed -n 's/.*"sha256"[[:space:]]*:[[:space:]]*"\([0-9a-f]\{64\}\)".*/\1/p' | head -n1
}

download_json_bytes() {
  printf '%s' "$1" | sed -n 's/.*"bytes"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\).*/\1/p' | head -n1
}

# 把已校验的下载结果复制到宿主目标目录的临时文件，复核 SHA-256/大小后以 mv -T 原子替换目标。
# mv -T 确保目标为符号链接时替换链接本身（不写入链接指向的文件）。
download_copy_to_target() { # src want_sha want_bytes
  local src="$1" want_sha="$2" want_bytes="$3"
  local target="$DOWNLOAD_TARGET" dir tmp actual_sha actual_bytes
  dir="$(dirname -- "$target")"
  mkdir -p -- "$dir" || die "无法创建目标目录：$dir" "请检查目标路径与权限后重试。"
  # 下载可能耗时；重命名前重新校验目标前置条件。
  download_check_target "$target" "$DOWNLOAD_FORCE"
  tmp="$(mktemp "$dir/.feedstock-download.XXXXXX")" || \
    die "无法在目标目录创建临时文件：$dir" "请检查目标目录权限与磁盘空间后重试。"
  DOWNLOAD_HOST_TMP="$tmp"
  cp -- "$src" "$tmp" || die "复制下载结果到目标目录失败" "请检查目标目录权限与磁盘空间后重试。"
  chmod 0600 -- "$tmp" 2>/dev/null || die "无法设置目标文件权限" "请检查目标目录权限后重试。"
  sync -f -- "$tmp" 2>/dev/null || true
  actual_sha="$(sha256sum -- "$tmp" 2>/dev/null | awk '{print $1}')"
  actual_bytes="$(stat -c '%s' -- "$tmp" 2>/dev/null || true)"
  if [ -z "$actual_sha" ] || [ "$actual_sha" != "$want_sha" ] || [ "$actual_bytes" != "$want_bytes" ]; then
    die "复制后的目标文件校验失败（SHA-256 或大小不一致），未覆盖目标" "请重试；若持续失败，请检查磁盘与权限。"
  fi
  download_check_target "$target" "$DOWNLOAD_FORCE"
  mv -fT -- "$tmp" "$target" || die "无法替换目标文件：$target" "请检查目标目录权限与磁盘空间后重试。"
  DOWNLOAD_HOST_TMP=""
  chmod 0600 -- "$target" 2>/dev/null || true
}

cmd_download() { # json_flag args...
  local json_flag="${1:-0}"
  shift || true
  parse_download_args "$@"
  case "$INSTALL_KIND" in
    standalone) cmd_download_standalone "$json_flag" ;;
    container) cmd_download_container "$json_flag" ;;
  esac
}

cmd_download_standalone() { # json_flag
  local json_flag="$1"
  require_standalone_cli
  require_download_prereqs
  download_check_target "$DOWNLOAD_TARGET" "$DOWNLOAD_FORCE"
  if [ "$(standalone_process_state)" != "running" ]; then
    die "连接器未运行；无法下载文件" "请先启动连接器：feedstock-connector start"
  fi
  local -a cargs=(download --config "$CONNECTOR_DATA_DIR/connector.json" --project-id "$DOWNLOAD_PROJECT_ID" --file-id "$DOWNLOAD_FILE_ID" --out "$DOWNLOAD_TARGET")
  [ "$DOWNLOAD_FORCE" -eq 1 ] && cargs+=(--force)
  [ "$json_flag" -eq 1 ] && cargs+=(--json)
  "$NODE" "$CLI_JS" "${cargs[@]}"
}

cmd_download_container() { # json_flag
  local json_flag="$1"
  require_download_prereqs
  download_check_target "$DOWNLOAD_TARGET" "$DOWNLOAD_FORCE"
  require_container_runtime
  if [ "$(container_state)" != "running" ]; then
    die "连接器未运行；无法下载文件" "请先启动连接器：feedstock-connector start"
  fi
  ensure_docker_config

  local root="$CONNECTOR_DATA_DIR/.download-tmp"
  mkdir -p -- "$root" || die "无法创建下载任务临时目录根：$root" "请检查数据目录权限后重试：feedstock-connector download ..."
  chmod 0700 -- "$root" 2>/dev/null || die "无法设置下载任务临时目录根权限：$root" "请检查数据目录权限后重试：feedstock-connector download ..."
  local owner="${CONNECTOR_UID:-0}:${HOST_GID:-${CONNECTOR_UID:-0}}"
  local need_chown=0
  if container_task_needs_chown; then
    need_chown=1
    chown "$owner" -- "$root" || die "无法设置下载任务临时目录归属（$owner）：$root" "请确认容器运行 UID 可访问数据目录后重试：feedstock-connector download ..."
  fi
  DOWNLOAD_TASK_DIR="$(mktemp -d "$root/task.XXXXXXXX")" || \
    die "无法创建下载任务临时目录" "请检查数据目录权限与磁盘空间后重试：feedstock-connector download ..."
  chmod 0700 -- "$DOWNLOAD_TASK_DIR" || die "无法设置下载任务临时目录权限：$DOWNLOAD_TASK_DIR" "请检查数据目录权限后重试：feedstock-connector download ..."
  printf '%s\n' "$$" >"$DOWNLOAD_TASK_DIR/.owner-pid" || die "无法写入下载任务临时目录持有进程标记" "请检查数据目录权限后重试：feedstock-connector download ..."
  chmod 0600 -- "$DOWNLOAD_TASK_DIR/.owner-pid" 2>/dev/null || true
  if [ "$need_chown" -eq 1 ]; then
    chown "$owner" -- "$DOWNLOAD_TASK_DIR" "$DOWNLOAD_TASK_DIR/.owner-pid" || die "无法设置下载任务临时目录归属（$owner）：$DOWNLOAD_TASK_DIR" "请确认容器运行 UID 可访问数据目录后重试：feedstock-connector download ..."
  fi

  local task_id payload container_out out_json rc=0
  task_id="$(basename -- "$DOWNLOAD_TASK_DIR")"
  payload="$DOWNLOAD_TASK_DIR/payload"
  container_out="/data/.download-tmp/$task_id/payload"
  # 不挂载 agent/用户的 --out 目标目录；容器只看到 data/ 挂载与任务临时目录。
  local -a dargs=(run --rm --pull=never --network host --user "$CONNECTOR_UID:$HOST_GID" -v "$CONNECTOR_DATA_DIR:/data")
  local -a cargs=(download --config /data/connector.json --project-id "$DOWNLOAD_PROJECT_ID" --file-id "$DOWNLOAD_FILE_ID" --out "$container_out" --json)
  out_json="$(docker_raw "${dargs[@]}" "$CONNECTOR_IMAGE" "${cargs[@]}")" || rc=$?
  if [ "$rc" -ne 0 ]; then
    return "$rc"
  fi
  if [ ! -f "$payload" ] || [ -L "$payload" ]; then
    die "容器下载未生成有效的结果文件" "请重试；若持续失败，请查看连接器日志：feedstock-connector logs --lines 100"
  fi
  local want_sha want_bytes actual_sha actual_bytes
  want_sha="$(download_json_sha "$out_json")"
  want_bytes="$(download_json_bytes "$out_json")"
  case "$want_sha" in *[!0-9a-f]*|'') want_sha="" ;; esac
  case "$want_bytes" in ''|*[!0-9]*) want_bytes="" ;; esac
  if [ "${#want_sha}" -ne 64 ] || [ -z "$want_bytes" ]; then
    die "容器下载输出缺少有效的校验信息" "请重试；若持续失败，请查看连接器日志：feedstock-connector logs --lines 100"
  fi
  actual_sha="$(sha256sum -- "$payload" 2>/dev/null | awk '{print $1}')"
  actual_bytes="$(stat -c '%s' -- "$payload" 2>/dev/null || true)"
  if [ -z "$actual_sha" ] || [ "$actual_sha" != "$want_sha" ] || [ "$actual_bytes" != "$want_bytes" ]; then
    die "容器下载结果校验失败（SHA-256 或大小不一致），未写入目标" "请重试；若持续失败，请查看连接器日志：feedstock-connector logs --lines 100"
  fi
  download_copy_to_target "$payload" "$want_sha" "$want_bytes"

  if [ "$json_flag" -eq 1 ]; then
    printf '{"file_id":"%s","project_id":"%s","path":"%s","bytes":%s,"sha256":"%s","content_hash":"%s"}\n' \
      "$DOWNLOAD_FILE_ID" "$DOWNLOAD_PROJECT_ID" "$(json_escape "$DOWNLOAD_TARGET")" "$want_bytes" "$want_sha" "$want_sha"
  else
    printf '已下载文件到：%s\n' "$DOWNLOAD_TARGET"
    printf '  项目 ID: %s\n' "$DOWNLOAD_PROJECT_ID"
    printf '  文件 ID: %s\n' "$DOWNLOAD_FILE_ID"
    printf '  大小:    %s 字节\n' "$want_bytes"
    printf '  SHA-256: %s\n' "$want_sha"
  fi
  return 0
}

# ---------------------------------------------------------------------------
# uninstall
# ---------------------------------------------------------------------------

pointer_file() {
  local cfg_dir=""
  if [ -n "${XDG_CONFIG_HOME:-}" ]; then
    cfg_dir="$XDG_CONFIG_HOME"
  elif [ -n "${HOME:-}" ]; then
    cfg_dir="$HOME/.config"
  else
    return 0
  fi
  printf '%s/feedstock-connector/current' "$cfg_dir"
}

pointer_state() { # pointer path -> missing|self|other|invalid
  local ptr="$1"
  [ -n "$ptr" ] || { printf 'missing'; return 0; }
  if [ ! -e "$ptr" ] && [ ! -L "$ptr" ]; then
    printf 'missing'
    return 0
  fi
  if [ -L "$ptr" ] || [ ! -f "$ptr" ]; then
    printf 'invalid'
    return 0
  fi
  local content
  content="$(cat "$ptr" 2>/dev/null)" || { printf 'invalid'; return 0; }
  [ -n "$content" ] || { printf 'invalid'; return 0; }
  case "$content" in
    *$'\n'*|*$'\r'*) printf 'invalid'; return 0 ;;
    /*) ;;
    *) printf 'invalid'; return 0 ;;
  esac
  local self_real ptr_real
  self_real="$(cd "$INSTALL_DIR" 2>/dev/null && pwd -P || printf '%s' "$INSTALL_DIR")"
  ptr_real="$(cd "$content" 2>/dev/null && pwd -P || true)"
  if [ -n "$ptr_real" ] && [ "$ptr_real" = "$self_real" ]; then
    printf 'self'
    return 0
  fi
  printf 'other'
}

global_cli_candidates() {
  if [ -n "$GLOBAL_CLI_PATH" ]; then
    case "$GLOBAL_CLI_PATH" in
      /*)
        printf '%s\n' "$GLOBAL_CLI_PATH"
        return 0
        ;;
    esac
    # A non-absolute GLOBAL_CLI_PATH is treated as missing; fall back to the default locations.
  fi
  if [ "$(id -u 2>/dev/null || printf '1')" -eq 0 ]; then
    printf '%s\n' '/usr/local/bin/feedstock-connector'
  fi
  if [ -n "${HOME:-}" ]; then
    printf '%s\n' "$HOME/.local/bin/feedstock-connector"
  fi
}

is_managed_cli() {
  local path="$1"
  [ -f "$path" ] || return 1
  [ -L "$path" ] && return 1
  grep -qxF -- "$MANAGED_MARKER" "$path" 2>/dev/null
}

is_managed_agent_tool() { # path tool-name
  local path="$1" tool="$2" out
  [ -f "$path" ] || return 1
  [ -L "$path" ] && return 1
  [ -x "$path" ] || return 1
  out="$("$path" --version 2>/dev/null | head -n1 | tr -d '\r' || true)"
  case "$out" in
    "$tool "*) return 0 ;;
  esac
  return 1
}

data_path_safe() {
  local install_real data_real
  install_real="$(cd "$INSTALL_DIR" 2>/dev/null && pwd -P || printf '%s' "$INSTALL_DIR")"
  data_real="$(readlink -f -- "$CONNECTOR_DATA_DIR" 2>/dev/null || true)"
  [ -n "$data_real" ] || data_real="$CONNECTOR_DATA_DIR"
  case "$data_real" in
    "$install_real"/*) return 0 ;;
    *) return 1 ;;
  esac
}

safe_rm_rf() {
  local target="$1"
  [ -e "$target" ] || [ -L "$target" ] || return 0
  case "$target" in
    "$INSTALL_DIR"/*) ;;
    *)
      die "拒绝删除位于安装目录之外的路径：$target" "请手动检查该路径后再处理。"
      ;;
  esac
  if [ -L "$target" ]; then
    # Never follow a symlink: unlink the link itself so nothing outside the install dir can be deleted.
    rm -f -- "$target"
    return $?
  fi
  local install_real target_real
  install_real="$(cd "$INSTALL_DIR" 2>/dev/null && pwd -P || printf '%s' "$INSTALL_DIR")"
  target_real="$(readlink -f -- "$target" 2>/dev/null || true)"
  [ -n "$target_real" ] || target_real="$target"
  case "$target_real" in
    "$install_real"/*) ;;
    *) die "拒绝删除位于安装目录之外的路径：$target" "请手动检查该路径后再处理。" ;;
  esac
  if [ "$target_real" = "$install_real" ]; then
    die "拒绝删除安装目录本身：$target" "请手动检查该路径后再处理。"
  fi
  rm -rf -- "$target"
}

remove_install_path() {
  safe_rm_rf "$1"
}

must_remove_path() {
  local target="$1"
  if [ -e "$target" ] || [ -L "$target" ]; then
    remove_install_path "$target" || die "无法移除安装文件：$target" "请检查文件权限后重试：feedstock-connector uninstall --yes"
  fi
}

cmd_uninstall() {
  local purge=0 yes=0 arg
  for arg in "$@"; do
    case "$arg" in
      --purge-data) purge=1 ;;
      --yes) yes=1 ;;
      *)
        usage_error "uninstall 未知参数：$arg" "运行 feedstock-connector uninstall --help 查看用法。"
        ;;
    esac
  done

  # Validate the data directory before asking questions or deleting anything.
  if [ "$purge" -eq 1 ] && ! data_path_safe; then
    usage_error "拒绝删除不在安装目录内的数据目录：$CONNECTOR_DATA_DIR" \
      "请确认 data/ 位于安装目录内；如数据在外部，请手动备份/删除，或先不带 --purge-data 卸载。"
  fi

  if [ "$yes" -ne 1 ]; then
    if [ ! -t 0 ]; then
      usage_error "非交互模式卸载需要显式确认：请追加 --yes（如需删除 data/ 再加 --purge-data）" \
        "示例：feedstock-connector uninstall --yes"
    fi
    printf '确认卸载 feedstock 连接器实例？\n  安装目录: %s\n  数据目录: %s（后续可选择是否清除，默认保留）\n' "$INSTALL_DIR" "$CONNECTOR_DATA_DIR"
    printf '继续卸载？[y/N]: '
    local answer=""
    IFS= read -r answer || answer=""
    case "$answer" in
      [yY]|[yY][eE][sS]) ;;
      *)
        printf '已取消，未做任何更改。\n'
        return 0
        ;;
    esac
    printf '是否同时清除数据目录？默认保留（不删除）。\n  数据目录: %s\n  清除后 connector.json、PAT、TLS 私钥、原文存储将永久删除且不可恢复。\n  输入 y 才会删除数据目录；直接回车或输入 n 保留。\n' "$CONNECTOR_DATA_DIR"
    printf '清除数据目录？[y/N]（默认保留）: '
    answer=""
    IFS= read -r answer || answer=""
    case "$answer" in
      [yY]|[yY][eE][sS])
        purge=1
        ;;
      *)
        purge=0
        printf '已选择保留数据目录。\n'
        ;;
    esac
    if [ "$purge" -eq 1 ] && ! data_path_safe; then
      usage_error "拒绝删除不在安装目录内的数据目录：$CONNECTOR_DATA_DIR" \
        "请确认 data/ 位于安装目录内；如数据在外部，请手动备份/删除，或重新卸载并选择保留数据。"
    fi
  fi

  # Decide whether the global CLI and current pointer may be removed. Never touch them when the
  # pointer targets another install (or is unsafe/invalid).
  local ptr pstate
  ptr="$(pointer_file)"
  pstate="$(pointer_state "$ptr")"

  # Stop the running service first (best effort for uninstall).
  case "$INSTALL_KIND" in
    container)
      if command -v docker >/dev/null 2>&1; then
        if compose down --remove-orphans >/dev/null 2>&1; then
          printf '已停止并移除连接器容器。\n'
        else
          warn "未能停止/移除连接器容器（Docker 不可用或容器不存在）；继续卸载安装文件。"
        fi
      else
        warn "未找到 Docker，跳过容器清理；继续卸载安装文件。"
      fi
      ;;
    standalone)
      cmd_stop_standalone || warn "停止连接器进程失败；继续卸载安装文件。"
      ;;
  esac

  # Remove installation files (all targets are validated to stay inside the install directory).
  must_remove_path "$APP_DIR"
  must_remove_path "$INSTALL_DIR/logs"
  must_remove_path "$INSTALL_DIR/.run"
  must_remove_path "$DOCKER_CONFIG_DIR"
  must_remove_path "$INSTALL_DIR/skills"
  must_remove_path "$INSTALL_DIR/connector.env"
  must_remove_path "$INSTALL_DIR/install-info.txt"
  must_remove_path "$INSTALL_DIR/install.env"
  must_remove_path "$INSTALL_DIR/connector.sh"
  must_remove_path "$INSTALL_DIR/connector-ca-trust.sh"

  # Global CLI and pointer: only remove them when the current pointer points at this install.
  # A missing pointer cannot prove ownership of the shared CLI, so keep the CLI and prompt the user.
  local candidate
  case "$pstate" in
    other)
      warn "当前实例指针指向其他安装（$ptr），为避免影响其他实例，保留全局 CLI 与当前指针。"
      warn "下一步：确认没有其他实例使用同一 CLI 后，可手动删除本项目全局 CLI（${GLOBAL_CLI_PATH:-默认位置的 feedstock-connector}）与指针（$ptr）。"
      ;;
    invalid)
      warn "当前实例指针文件无效（$ptr），为避免误删其他实例的全局 CLI，保留全局 CLI 与当前指针。"
      warn "下一步：修复或移除该指针文件后，再决定是否手动删除本项目全局 CLI（${GLOBAL_CLI_PATH:-默认位置的 feedstock-connector}）。"
      ;;
    missing)
      warn "当前实例指针缺失（$ptr），无法确认是否还有其他实例依赖同一全局 CLI；已保留全局 CLI 与指针。"
      warn "下一步：确认没有其他连接器实例后，再手动删除本项目全局 CLI（${GLOBAL_CLI_PATH:-默认位置的 feedstock-connector}）。"
      ;;
    self)
      while IFS= read -r candidate; do
        [ -n "$candidate" ] || continue
        if is_managed_cli "$candidate"; then
          rm -f -- "$candidate"
          printf '已移除全局 CLI：%s\n' "$candidate"
          local cli_dir tool_name tool_path
          cli_dir="$(dirname "$candidate")"
          for tool_name in feedstock-connector-download feedstock-connector-ingest; do
            tool_path="$cli_dir/$tool_name"
            if [ -e "$tool_path" ] || [ -L "$tool_path" ]; then
              if is_managed_agent_tool "$tool_path" "$tool_name"; then
                rm -f -- "$tool_path"
                printf '已移除 agent 工具：%s\n' "$tool_path"
              else
                printf '保留非本项目生成的 agent 工具：%s\n' "$tool_path"
              fi
            fi
          done
          case "$cli_dir" in
            "$INSTALL_DIR"/*) rmdir "$cli_dir" 2>/dev/null || true ;;
          esac
        elif [ -e "$candidate" ] || [ -L "$candidate" ]; then
          printf '保留非本项目生成的全局 CLI：%s\n' "$candidate"
        fi
      done < <(global_cli_candidates)
      if [ -n "$ptr" ] && [ -f "$ptr" ] && [ ! -L "$ptr" ]; then
        rm -f -- "$ptr"
        printf '已移除当前实例指针：%s\n' "$ptr"
      fi
      ;;
  esac

  if [ "$purge" -eq 1 ]; then
    if [ -e "$CONNECTOR_DATA_DIR" ] || [ -L "$CONNECTOR_DATA_DIR" ]; then
      safe_rm_rf "$CONNECTOR_DATA_DIR"
    fi
    printf '数据目录已删除：%s\n' "$CONNECTOR_DATA_DIR"
  else
    if [ -e "$CONNECTOR_DATA_DIR" ]; then
      printf '数据目录已保留：%s\n' "$CONNECTOR_DATA_DIR"
    fi
  fi

  rmdir "$INSTALL_DIR" 2>/dev/null || true
  printf '卸载完成。\n'
  if [ "$purge" -eq 0 ] && [ -e "$CONNECTOR_DATA_DIR" ]; then
    printf '下一步：数据目录已保留；如需重新安装，请运行连接器安装器；如需删除，请手动删除：%s\n' "$CONNECTOR_DATA_DIR"
  else
    printf '下一步：如需重新安装，请运行连接器安装器。\n'
  fi
  return 0
}

# ---------------------------------------------------------------------------
# Help text
# ---------------------------------------------------------------------------

print_current_summary() {
  if [ ! -f "$STATE_FILE" ]; then
    printf '\n当前安装: 无法读取（缺少 %s）\n' "$STATE_FILE"
    return 0
  fi
  printf '\n当前安装:\n'
  printf '  安装类型:   %s\n' "${INSTALL_KIND:-（未知）}"
  printf '  安装目录:   %s\n' "$INSTALL_DIR"
  printf '  数据目录:   %s\n' "$CONNECTOR_DATA_DIR"
  printf '  版本:       %s\n' "${SOURCE_VERSION:-unknown}"
  if [ -n "$GLOBAL_CLI_PATH" ]; then
    printf '  全局 CLI:   %s\n' "$GLOBAL_CLI_PATH"
  fi
}

print_help() {
  printf 'feedstock 连接器实例控制入口\n'
  printf '（由连接器安装器生成：%s/connector.sh；Windows 为 <InstallDir>\\connector.cmd）\n' "$INSTALL_DIR"
  print_current_summary
  cat <<'HELP_EOF'

用法:
  feedstock-connector <命令> [选项]            # 全局 CLI（推荐；任意目录可用）
  <install-dir>/connector.sh <命令> [选项]      # 直接调用当前实例入口

全局参数（由 feedstock-connector 全局 CLI 提供）:
  --home <安装目录>   临时选择其他实例（不修改当前实例指针）
  --json              status/info/download/mcp config/ca 以 JSON 输出（stdout 仅 JSON；也可写在命令后）
  --help, -h          显示帮助；每个子命令都支持 <命令> --help
  --version           显示当前安装版本

命令:
  status [--json]                   显示安装信息、进程/容器状态与中心在线状态
  info [--json]                     显示安装基本信息（版本、路径、控制入口）
  start [--timeout <秒>]            启动连接器（不删除数据）
  stop                              停止连接器（保留数据）
  restart [--timeout <秒>]          重启连接器（保留数据）
  logs [--lines <N>] [-f]           查看日志（默认 100 行；-f 持续跟随）
  setup [setup 参数...]             配置/重新配置连接器（参数透传给 setup）
  ingest --request <文件|-> [选项]  提交本机接入请求
  download --project-id <uuid> --file-id <uuid> --out <路径> [--force] [--json]
                                    下载已获授权的文件到本机路径（需要连接器运行中）
  mcp config [--client|--json]      输出本地 MCP 配置（HTTP 回环 URL；--client 可直接粘贴；离线可用）
  ca download [--out <文件>] [--force] [--json]
                                    导出部署 CA 到本机文件（默认当前目录 feedstock-deployment-ca.crt）
  ca trust [--yes] [--json]         检查并安装部署 CA 到系统受信任根证书存储（宿主侧执行；不要求连接器运行）
  uninstall [--purge-data] [--yes]  卸载（交互模式询问是否清除数据，默认保留；--purge-data + --yes 直接删除）
  help [命令]                       显示本帮助或某个命令的帮助

常用示例:
  feedstock-connector status
  feedstock-connector status --json
  feedstock-connector info
  feedstock-connector start
  feedstock-connector setup --non-interactive --username <用户> --password-file <文件> --ca-fingerprint <指纹>
  feedstock-connector ingest --request request.json
  feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md
  feedstock-connector mcp config --client
  feedstock-connector mcp config --json
  feedstock-connector ca download --out ./feedstock-deployment-ca.crt
  feedstock-connector ca trust
  feedstock-connector ca trust --yes --json
  feedstock-connector logs --lines 100
  feedstock-connector uninstall            # 交互确认，并询问是否清除 data/（默认保留）
  feedstock-connector uninstall --purge-data --yes

说明:
  - start/stop/restart 不会删除 data/；删除数据可通过 uninstall 交互询问或 --purge-data（自动化需配合 --yes），或手动操作。
  - 下载需要连接器运行中；容器形态使用 <data>/.download-tmp/<任务ID>/ 由容器取数后再校验/原子复制到宿主目标。
  - mcp config 离线读取安装目录并输出本地 MCP 配置（HTTP 回环端口，默认 listen_port + 1）；输出含敏感 PAT（按设计），请勿写入日志或提交仓库。
  - ca download/trust 在宿主侧执行：优先本地 <data>/secrets/ca.crt，缺失时从实例中心 GET /api/v1/ca 获取；不改实例 CA。
    ca trust 先检查已信任（不提示）；未信任交互确认（默认是）或 --yes 非交互（非 TTY 未加 --yes 退出 2）。
  - 实例选择（--home / FEEDSTOCK_CONNECTOR_HOME / 当前指针 / 默认目录）由全局 CLI 处理；
    --home 只对本次调用生效，不修改当前实例指针。
  - 卸载只删除本项目生成的全局 CLI（带 feedstock-connector-managed: v1 标记）与指向本实例的指针；
    当前指针指向其他安装时不会删除全局 CLI 或指针。
  - 退出码：帮助/版本 0；未知命令或参数 2；命令失败非零并在 stderr 给出下一步。
HELP_EOF
}

print_help_status() {
  cat <<'EOF'
用法:
  feedstock-connector status [--json]
  <install-dir>/connector.sh status [--json]        # Windows: connector.cmd status [--json]

显示安装信息、本机进程/容器状态与中心在线状态。
  --json      输出固定字段 JSON（stdout 仅 JSON）：install_kind、install_dir、config_path、
              pat_file、center_url、process_state、online、control_entry。
  --help, -h  显示本帮助

退出码:
  0  状态查询成功（进程未运行或 online 为 false/unknown 仍是成功）
  2  参数错误、安装不完整或尚未完成 setup（此时不输出 JSON）

下一步示例:
  未运行:   feedstock-connector start
  查看日志: feedstock-connector logs --lines 100
  重新配置: feedstock-connector setup
EOF
}

print_help_info() {
  cat <<'EOF'
用法:
  feedstock-connector info [--json]
  <install-dir>/connector.sh info [--json]          # Windows: connector.cmd info [--json]

显示安装基本信息：安装格式/类型、安装目录、配置文件、PAT 文件、中心地址、控制入口、本地 MCP 地址与版本。
  --json      输出 JSON（stdout 仅 JSON），字段：install_format、install_kind、install_dir、
              config_path、pat_file、center_url、control_entry、source_version、mcp_url。
  --help, -h  显示本帮助

退出码:
  0  成功
  2  参数错误、安装不完整或尚未完成 setup
EOF
}

print_help_start() {
  cat <<'EOF'
用法:
  feedstock-connector start [--timeout <秒>]

启动当前连接器实例并等待就绪：
  - 独立包：后台运行 app/dist/server.js，pid 写入 .run/connector.pid，日志写入 logs/；
  - 容器包：docker compose up -d 并等待容器健康检查。
不会删除 data/；已在运行时直接返回成功。

  --timeout <秒>  等待就绪的超时时间（默认：独立包 30，容器 60）
  --help, -h      显示本帮助

下一步:
  查看状态：feedstock-connector status
  查看日志：feedstock-connector logs --lines 100
EOF
}

print_help_stop() {
  cat <<'EOF'
用法:
  feedstock-connector stop

停止当前连接器实例：
  - 独立包：向 .run/connector.pid 对应进程发送 SIGTERM（必要时 SIGKILL），清理 pid 文件；
  - 容器包：docker compose down --remove-orphans。
不会删除 data/；未运行时返回成功。

  --help, -h  显示本帮助

下一步:
  查看状态：feedstock-connector status
  重启：    feedstock-connector restart
EOF
}

print_help_restart() {
  cat <<'EOF'
用法:
  feedstock-connector restart [--timeout <秒>]

先停止再启动当前连接器实例；不会删除 data/。

  --timeout <秒>  启动就绪等待时间（默认：独立包 30，容器 60）
  --help, -h      显示本帮助

下一步:
  查看状态：feedstock-connector status
EOF
}

print_help_logs() {
  cat <<'EOF'
用法:
  feedstock-connector logs [--lines <N>] [-f]
  <install-dir>/connector.sh logs [--lines <N>] [-f]

查看当前连接器日志（独立包读取 logs/connector.out.log 与 logs/connector.err.log；
容器包读取 docker compose logs）。
  --lines <N>   显示最后 N 行（默认 100）
  -f, --follow  持续跟随新日志（容器包等价于 compose logs -f）
  --help, -h    显示本帮助

示例:
  feedstock-connector logs --lines 100
  feedstock-connector logs --lines 50 -f
EOF
}

print_help_setup() {
  cat <<'EOF'
feedstock-connector setup — 配置/重新配置当前连接器

用法:
  feedstock-connector setup [setup 参数...]

说明:
  - 如服务正在运行会先停止；在数据目录上运行 setup；若配置前服务正在运行，成功后自动重启。
  - 参数原样透传给连接器 setup；以下路径/端口参数由实例控制入口管理，不能覆盖：
    --install-dir、--config、--secrets-dir、--storage-dir、--listen-port
  - 本地 MCP HTTP 回环端口可通过 --mcp-port <端口>（或环境变量 CONNECTOR_MCP_PORT）重新配置；
    默认 listen_port + 1，仅绑定 127.0.0.1，不得与 listen_port 相同。
  - 容器形态下 --install-system-ca / --no-install-system-ca 映射为宿主侧系统信任请求（容器内不执行信任安装），
    由本入口在宿主检查/确认/安装；未指定时默认检查已信任（已信任不提示），未信任交互确认（默认是）。
  - 交互模式需要 TTY；自动化请显式传入 --non-interactive。

常用参数:
  --non-interactive                 非交互配置
  --username <用户>                 中心用户名（或 FEEDSTOCK_USERNAME）
  --password-file <文件>            从文件读取登录密码
  --ca-fingerprint <hex>            期望的部署 CA SHA-256 指纹
  --mcp-port <port>                 本地 MCP HTTP 回环端口（默认 listen_port + 1）
  --connector-id <uuid>             复用已有连接器
  --pat-file <文件>                 复用已有 PAT
  --pat-output-file <文件>          自定义 PAT 输出位置
  --help, -h                        显示本帮助

完整选项:
  独立包：<install-dir>/app/bin/feedstock-connector setup --help
  容器包：安装目录的 ./connector.sh setup --help（需要 Docker 与已加载镜像）

退出码:
  0 成功；非零表示 setup 失败（保留 data/，错误信息见 stderr）

下一步:
  启动服务：feedstock-connector start
  查看状态：feedstock-connector status
EOF
}

print_help_ingest() {
  cat <<'EOF'
feedstock-connector ingest — 通过当前连接器提交数据接入请求

用法:
  feedstock-connector ingest --request <请求 JSON 文件|-> [--pat-file <路径>] [--pat <PAT>]

说明:
  - 使用本实例的 data/connector.json 与 data/secrets/pat.txt；无需也不能覆盖 --config。
  - --request - 从 stdin 读取请求 JSON。
  - 容器形态：宿主机解析请求中 files[].local_disk_path：
    - /data 或 /data/... 保持原样（容器内已有 data 视图，data/ 挂载到 /data）。
    - 相对路径按当前工作目录解析；其余宿主普通可读文件复制到 <data>/.ingest-tmp/<任务ID>/ 下的
      唯一临时文件，并生成请求临时副本把对应 local_disk_path 改写为
      /data/.ingest-tmp/<任务ID>/<临时文件名>；原始请求文件不会被修改，其余字段保持不变。
    - 复制文件权限由 CLI 调整以确保容器运行 UID 可读（root 安装时归属 CONNECTOR_UID）；不挂载
      任何宿主源文件路径；符号链接会解析为真实普通文件（悬空链接或指向目录按缺失/目录报错）。
    - 随后经一次性容器执行 ingest --config /data/connector.json --request -，请求经 stdin 传入，
      由常驻 serve 的本地 API 完成接入（进程内项目锁与 409 并发语义不变）。
    - 成功、失败或中断都会清理任务临时目录；start/setup 会清理超过 1 小时的陈旧 .ingest-tmp 残留
      （正在运行的任务按持有进程 PID 保护）。
    - 缺失、不可读、目录、非普通文件、非规范路径（含 .、..、//、末尾 /）、含控制字符的
      local_disk_path 或非法 JSON 会在启动 ingest 容器前报错；磁盘空间不足或复制失败同样不会
      启动 ingest 容器。
  - 独立包/Windows 形态直接读取宿主 local_disk_path，不复制、不改写。

参数:
  --request <文件|->   接入请求 JSON（必填）
  --pat-file <路径>    PAT 文件（默认 <install-dir>/data/secrets/pat.txt）
  --pat <PAT>          直接在命令行传 PAT（不推荐；会出现在进程参数中）
  --help, -h           显示本帮助

退出码:
  0 成功（stdout 输出接入结果 JSON）
  1 请求/网络/中心错误，或源文件缺失/不可读、复制/磁盘/容器失败
  2 用法、PAT、配置或路径/JSON 错误

示例:
  feedstock-connector ingest --request request.json
  feedstock-connector ingest --request - < request.json

下一步:
  未完成配置：feedstock-connector setup
  查看日志：  feedstock-connector logs --lines 100
EOF
}

print_help_download() {
  cat <<'EOF'
用法: feedstock-connector download --project-id <uuid> --file-id <uuid> --out <目标文件路径> [--force] [--json]

下载已获授权的文件到本机指定路径：先经中心校验文件属于项目并申请一次性 ticket，再直连连接器取数，
校验 SHA-256/响应头/大小后原子写入目标。需要连接器正在运行；未 setup/未运行会给出下一步提示。

参数:
  --project-id <uuid>  项目 ID（必填）
  --file-id <uuid>     文件 ID（必填；必须属于该项目且当前账户有权取数）
  --out <路径>         目标文件路径（必填；相对路径按当前工作目录解析，父目录自动创建）
  --force              覆盖已存在的目标文件（仅替换目标本身，不写穿符号链接）
  --json               以 JSON 输出（stdout 仅 JSON）：file_id、project_id、path、bytes、sha256、content_hash
  --home <安装目录>    仅本次调用临时选择实例，不修改当前实例指针
  --help, -h           显示本帮助

说明:
  - 目标已存在且未加 --force、目标是目录或目标不是普通文件时失败；失败不会破坏旧目标。
  - 容器形态：宿主机在 <data>/.download-tmp/<任务ID>/ 创建任务临时目录，一次性容器取数到该目录，
    宿主机校验 SHA-256/大小后原子复制到 --out 目标并清理任务临时目录；不把 --out 目标目录挂载进容器。
  - 独立包/Windows 形态直接由运行时写入 --out 目标（同目录临时文件 + fsync + 原子重命名）。
  - 输出不包含 PAT、连接器凭据或 ticket；诊断信息写 stderr。
  - 全局参数: --home <安装目录> 临时选择实例；--json 适用于 status、info、download、mcp config。

示例:
  feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md
  feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md --force --json
  feedstock-connector --home /opt/feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md

下一步:
  未完成配置：feedstock-connector setup
  未运行：    feedstock-connector start
  查看日志：  feedstock-connector logs --lines 100
EOF
}

print_help_mcp() {
  cat <<'EOF'
用法: feedstock-connector mcp config [--client | --json]

输出本地 MCP 配置：连接器内建本地 MCP 端点的 HTTP 回环 URL、Authorization（数据源账户 PAT）、
CA 文件/指纹（供 CLI/HTTPS 调用与手动 CA 信任，不用于 MCP）、数据目录、下载命令、mcpServers 片段与使用说明。
MCP 仅同主机本地使用：明文 HTTP、只监听 127.0.0.1，不需要部署 CA；旧 HTTPS /mcp 已移除。

选项:
  --client          输出可直接粘贴到本机 MCP 客户端的完整 JSON（stdout 仅 JSON）：顶层 mcpServers，
                    服务 feedstock_mcp 仅含 url（http://127.0.0.1:<mcp_port>/mcp）与 headers（默认不输出
                    type、无 CA 字段）；--client 与 --json 互斥
  --json            以 JSON 输出完整诊断字段（stdout 仅 JSON；用于诊断/自动化，不保证整段可直接粘贴）：
                    transport、url、headers、ca_file、ca_fingerprint、data_dir、download_command、
                    mcpServers、instructions
  --home <安装目录>  仅本次调用临时选择实例，不修改当前实例指针
  --help, -h        显示本帮助

说明:
  - 不要求连接器、Docker 或中心在线；从安装目录读取 install.env、connector.json、
    data/secrets/pat.txt 与 CA 文件（容器形态也不启动容器）。
  - MCP 端口取自 connector.json 的 mcp_listen_port；未配置时按 listen_port + 1 推导（Linux 默认 9045，
    Windows 默认 9046）。MCP 端口只绑定 127.0.0.1，不受 listen_host 影响；mcp_listen_port 不得与
    listen_port 相同。
  - 客户端请求的 Host 必须命中 Host 白名单：127.0.0.1:<mcp_port>、localhost:<mcp_port> 或
    [::1]:<mcp_port>（大小写不敏感、端口精确）；缺失或其他 Host 返回 403 access.denied。
    不要通过反向代理或 LAN 地址暴露 MCP。
  - PAT 缺失、不可读或为空时退出 2 并提示先完成 setup；PAT 过期/撤销无法离线判断，工具调用时由中心校验。
  - 输出（--client、--json 与人类可读）含 PAT 明文，属于敏感信息：请勿写入日志或提交仓库。
  - --client 字段：mcpServers.feedstock_mcp.url、mcpServers.feedstock_mcp.headers.Authorization；
    如客户端要求显式声明传输类型，可按其文档补 "type": "http"（默认不输出，以匹配常见客户端示例）。
  - CA 字段（--json 的 ca_file、ca_fingerprint）保留供 CLI HTTPS 调用与手动 CA 信任（feedstock-connector
    ca trust）；MCP 本身走 HTTP 回环，无需 CA。
  - 下载不在 MCP 中提供；请在本机运行 feedstock-connector download（见 download_command）。
  - 全局参数: --home <安装目录> 临时选择实例；--json 适用于 status、info、download、mcp config。

示例:
  feedstock-connector mcp config
  feedstock-connector mcp config --client
  feedstock-connector mcp config --json
  feedstock-connector --home /opt/feedstock-connector mcp config --client

下一步:
  客户端配置：将 mcp config --client 输出粘贴到本机 MCP 客户端（仅同主机使用）
  浏览器/HTTPS 客户端信任部署 CA：feedstock-connector ca trust
  未完成配置：feedstock-connector setup
EOF
}

print_help_uninstall() {
  cat <<'EOF'
用法:
  feedstock-connector uninstall [--purge-data] [--yes]
  <install-dir>/connector.sh uninstall [--purge-data] [--yes]

卸载当前连接器实例：
  - 交互模式下先确认是否卸载，再询问是否同时清除数据目录（默认保留）。
  - 非交互模式必须显式 --yes；保留数据是默认行为，删除数据需再显式提供 --purge-data。
  - --purge-data 在交互模式下仍会询问是否清除数据（默认否），避免误删。
  - 移除：实例控制入口、CA 系统信任辅助库（connector-ca-trust.sh）、app/、运行时、日志、.run/、
    install.env、install-info.txt、connector.env 与旧版残留目录；停止并移除容器（不删数据卷）。
  - 全局 CLI 仅当它是本项目生成（含 feedstock-connector-managed: v1 标记）且安全时删除；
    当前指针仅当指向本安装目录时删除；当前指针指向其他安装时不会删除全局 CLI 或指针。
  - 递归删除前校验目标均位于安装目录内；data/ 清理同样校验。

选项:
  --purge-data   同时删除 data/（connector.json、PAT、TLS 私钥、原文存储；不可恢复）
  --yes          跳过交互确认（自动化必须显式提供）
  --help, -h     显示本帮助

示例:
  feedstock-connector uninstall                       # 交互确认；是否清除数据默认否
  feedstock-connector uninstall --yes                 # 自动化，保留数据
  feedstock-connector uninstall --purge-data --yes    # 自动化，删除数据
EOF
}

print_command_help() {
  load_state
  case "$1" in
    status) print_help_status ;;
    info) print_help_info ;;
    start) print_help_start ;;
    stop) print_help_stop ;;
    restart) print_help_restart ;;
    logs) print_help_logs ;;
    setup) setup_help ;;
    ingest) print_help_ingest ;;
    download) print_help_download ;;
    mcp) print_help_mcp ;;
    ca) print_help_ca ;;
    uninstall) print_help_uninstall ;;
    help) print_help ;;
    *) print_help ;;
  esac
}

# ---------------------------------------------------------------------------
# Dispatch
# ---------------------------------------------------------------------------

main() {
  local -a raw=("$@")
  local -a args=()
  local global_json=0 help_requested=0 version_requested=0 token i=0 n=${#raw[@]}
  while [ "$i" -lt "$n" ]; do
    token="${raw[$i]}"
    case "$token" in
      --json) global_json=1 ;;
      --help|-h) help_requested=1 ;;
      --version|-V) version_requested=1 ;;
      --)
        # A literal `--` ends the global option scan; every remaining token (including `--`) is
        # forwarded as command arguments so setup/ingest can consume the first separator.
        args+=("${raw[@]:$i}")
        break
        ;;
      *) args+=("$token") ;;
    esac
    i=$((i + 1))
  done

  if [ "$version_requested" -eq 1 ] && [ "$help_requested" -eq 0 ] && [ "$global_json" -eq 0 ]; then
    if [ "${#args[@]}" -gt 0 ] && [ "${args[0]}" != "help" ]; then
      usage_error "无法同时使用 --version 与命令参数：${args[*]}" "运行 feedstock-connector --help 查看用法。"
    fi
    load_state
    printf 'feedstock-connector %s\n' "${SOURCE_VERSION:-unknown}"
    return 0
  fi

  if [ "$help_requested" -eq 1 ]; then
    load_state
    if [ "${#args[@]}" -eq 0 ]; then
      print_help
      return 0
    fi
    case "${args[0]}" in
      help|--help|-h) print_help; return 0 ;;
      status|info|start|stop|restart|setup|ingest|download|mcp|ca|logs|uninstall)
        print_command_help "${args[0]}"
        return 0
        ;;
      *)
        usage_error "未知命令：${args[0]}" "运行 feedstock-connector help 查看用法。"
        ;;
    esac
  fi

  if [ "${#args[@]}" -eq 0 ]; then
    load_state
    print_help
    return 0
  fi

  local cmd="${args[0]}"
  args=("${args[@]:1}")

  if [ "$cmd" = "help" ]; then
    load_state
    if [ "${#args[@]}" -eq 0 ]; then
      print_help
      return 0
    fi
    case "${args[0]}" in
      --help|-h) print_help; return 0 ;;
      status|info|start|stop|restart|setup|ingest|download|mcp|ca|logs|uninstall|help)
        print_command_help "${args[0]}"
        return 0
        ;;
      *)
        usage_error "未知帮助主题：${args[0]}" "运行 feedstock-connector help 查看用法。"
        ;;
    esac
  fi

  case "$cmd" in
    status|info|start|stop|restart|setup|ingest|download|mcp|ca|logs|uninstall) ;;
    *)
      usage_error "未知命令：$cmd" "运行 feedstock-connector help 查看用法。"
      ;;
  esac

  if [ "$global_json" -eq 1 ]; then
    case "$cmd" in
      status|info|download|mcp|ca) ;;
      *)
        usage_error "--json 仅支持 status、info、download、mcp config 与 ca" "请去掉 --json，或改用 feedstock-connector status --json / ca trust --json。"
        ;;
    esac
  fi

  if [ "$cmd" = "status" ] || [ "$cmd" = "info" ]; then
    if [ "${#args[@]}" -gt 0 ]; then
      usage_error "$cmd 未知参数：${args[0]}" "运行 feedstock-connector $cmd --help 查看用法。"
    fi
  fi

  # The global CLI forwards a `--` separator literally for setup/ingest (its "literal args"
  # convention); setup/ingest themselves do not take `--`, so drop the first separator here.
  if [ "$cmd" = "setup" ] || [ "$cmd" = "ingest" ]; then
    local -a stripped=()
    local literal_sep=0
    for token in ${args[@]+"${args[@]}"}; do
      if [ "$literal_sep" -eq 0 ] && [ "$token" = "--" ]; then
        literal_sep=1
        continue
      fi
      stripped+=("$token")
    done
    if [ "${#stripped[@]}" -gt 0 ]; then
      args=("${stripped[@]}")
    else
      args=()
    fi
  fi

  CURRENT_COMMAND="$cmd"
  load_state
  require_valid_install

  case "$cmd" in
    status) cmd_status "$global_json" ;;
    info) cmd_info "$global_json" ;;
    start) cmd_start ${args[@]+"${args[@]}"} ;;
    stop) cmd_stop ${args[@]+"${args[@]}"} ;;
    restart) cmd_restart ${args[@]+"${args[@]}"} ;;
    setup) cmd_setup ${args[@]+"${args[@]}"} ;;
    ingest) cmd_ingest ${args[@]+"${args[@]}"} ;;
    download) cmd_download "$global_json" ${args[@]+"${args[@]}"} ;;
    mcp) cmd_mcp "$global_json" ${args[@]+"${args[@]}"} ;;
    ca) cmd_ca "$global_json" ${args[@]+"${args[@]}"} ;;
    logs) cmd_logs ${args[@]+"${args[@]}"} ;;
    uninstall) cmd_uninstall ${args[@]+"${args[@]}"} ;;
  esac
}

main "$@"

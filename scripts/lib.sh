#!/usr/bin/env bash
# feedstock 平台脚本共享函数（被 dev-up.sh / dev-down.sh / e2e*.sh / test-db.sh 等 source）。
# 不直接执行。约定：
#   - 所有持久化状态在仓库 tmp/ 下（WSL 下 /tmp 每次调用会失效）。
#   - 不打印秘密；compose.env 权限 0600。
#   - 若默认 Docker 配置目录不可写（例如只读 HOME），自动改用 tmp/docker-config。

set -euo pipefail

# shellcheck disable=SC2034
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# 自动加载工具链环境（Go/Node/uv/镜像源）；可用 FEEDSTOCK_SKIP_TOOLCHAIN=1 跳过。
if [ -z "${FEEDSTOCK_SKIP_TOOLCHAIN:-}" ] && [ -f "$ROOT/tmp/.toolchain/env.sh" ]; then
      # shellcheck disable=SC1090
  source "$ROOT/tmp/.toolchain/env.sh"
fi

COMPOSE_FILE="$ROOT/docker/compose.yaml"
ENV_FILE="${FEEDSTOCK_ENV_FILE:-$ROOT/tmp/compose.env}"
CERT_DIR="${FEEDSTOCK_CERT_DIR:-$ROOT/tmp/certs}"
E2E_DIR="$ROOT/tmp/e2e"
# 连接器 Go 三二进制目录（scripts/build-connector-binaries.sh 默认输出；可由环境变量覆盖）。
CONNECTOR_BIN_DIR="${FEEDSTOCK_CONNECTOR_BIN_DIR:-$ROOT/tmp/connector-binaries}"
case "$CONNECTOR_BIN_DIR" in
  /*) ;;
  *) CONNECTOR_BIN_DIR="$ROOT/$CONNECTOR_BIN_DIR" ;;
esac
mkdir -p "$ROOT/tmp"

log()  { printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*" >&2; }
ok()   { printf '  ok  %s\n' "$*" >&2; }
warn() { printf '  WARN %s\n' "$*" >&2; }
die()  { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

require_cmd() {
  local c
  for c in "$@"; do
    if ! command -v "$c" >/dev/null 2>&1; then
      if [ ! -f "$ROOT/tmp/.toolchain/env.sh" ]; then
        die "缺少命令: $c；请先运行 bash scripts/setup-env.sh 准备项目工具链；系统依赖可用 bash scripts/setup-env.sh --full 安装，或见 docs/deployment.md 第 1 节"
      fi
      die "缺少命令: $c；运行 bash scripts/setup-env.sh --full 可安装系统依赖，或见 docs/deployment.md 第 1 节"
    fi
  done
}

# 若 ~/.docker 不可写（只读 HOME 等），把 DOCKER_CONFIG 指到仓库 tmp/，否则 buildx 会因写活动时间失败。
ensure_docker_config() {
  if [ -z "${DOCKER_CONFIG:-}" ]; then
    local def="${HOME:-/root}/.docker"
    local need=0
    if [ ! -d "$def" ]; then
      mkdir -p "$def" 2>/dev/null || need=1
    fi
    if [ -d "$def" ] && { [ ! -w "$def" ] || { [ -d "$def/buildx" ] && [ ! -w "$def/buildx" ]; }; }; then
      need=1
    fi
    if [ "$need" -eq 1 ]; then
      export DOCKER_CONFIG="$ROOT/tmp/docker-config"
    fi
  fi
  mkdir -p "${DOCKER_CONFIG:-$HOME/.docker}" 2>/dev/null || true
}

# 当前 Compose 项目名（环境变量 > compose.env > 默认 feedstock）。
# 独立演示部署通过 COMPOSE_PROJECT_NAME 与开发栈（默认 feedstock）隔离。
compose_project_name() {
  local p="${COMPOSE_PROJECT_NAME:-}"
  if [ -z "$p" ]; then
    p="$(env_get COMPOSE_PROJECT_NAME)"
  fi
  printf '%s' "${p:-feedstock}"
}

compose() {
  ensure_docker_config
  docker compose -p "$(compose_project_name)" --env-file "$ENV_FILE" -f "$COMPOSE_FILE" "$@"
}

# 开发/自动化验收栈固定使用 feedstock；人工验收部署通过 FEEDSTOCK_DEPLOYED=1 显式放行。
require_dev_project() {
  if [ "${FEEDSTOCK_DEPLOYED:-0}" = "1" ]; then
    return 0
  fi
  local p
  p="$(compose_project_name)"
  [ "$p" = "feedstock" ] || die "开发/自动化验收栈必须使用 Compose 项目 feedstock；当前为 ${p}。人工验收环境请使用 scripts/demo.sh。"
}

# 读取 env 文件中的值（无则空）。只做字面匹配，不执行内容。
env_get() {
  local key="$1" file="${2:-$ENV_FILE}"
  [ -f "$file" ] || return 0
  grep -m1 "^${key}=" "$file" 2>/dev/null | cut -d= -f2- || true
}

# 原子写入/更新单个 key，保留文件其余内容，权限 0600。
env_set() {
  local key="$1" value="$2" file="${3:-$ENV_FILE}"
  local tmp
  tmp="$(mktemp "$ROOT/tmp/.env.XXXXXX")"
  if [ -f "$file" ]; then
    grep -v "^${key}=" "$file" >"$tmp" || true
  fi
  printf '%s=%s\n' "$key" "$value" >>"$tmp"
  chmod 600 "$tmp"
  mv -f "$tmp" "$file"
}

# 从文件里移除 key。
env_del() {
  local key="$1" file="${2:-$ENV_FILE}"
  [ -f "$file" ] || return 0
  local tmp
  tmp="$(mktemp "$ROOT/tmp/.env.XXXXXX")"
  grep -v "^${key}=" "$file" >"$tmp" || true
  chmod 600 "$tmp"
  mv -f "$tmp" "$file"
}

# 当前生效的 center 宿主机端口（env 文件优先）。
center_port() {
  local p
  p="$(env_get CENTER_PORT)"
  printf '%s' "${p:-8443}"
}

# 当前生效的 CLOCK_OFFSET（env 文件优先）。
clock_offset() {
  local c
  c="$(env_get CLOCK_OFFSET)"
  printf '%s' "${c:-0s}"
}

# 等待中心健康（通过 HTTPS + 组织 CA 校验）。默认 240s。
wait_center_health() {
  local timeout="${1:-240}"
  local port ca url start
  port="$(center_port)"
  ca="$CERT_DIR/ca.crt"
  url="https://localhost:${port}/api/v1/health"
  start=$SECONDS
  while [ $((SECONDS - start)) -lt "$timeout" ]; do
    if [ -s "$ca" ] && curl -fsS --max-time 3 --cacert "$ca" "$url" >/dev/null 2>&1; then
      return 0
    fi
    sleep 2
  done
  return 1
}

# 读取 admin 初始密码：优先 compose.env，其次容器内 ADMIN_PASSWORD_FILE。不打印。
read_admin_initial_password() {
  local pw
  pw="$(env_get ADMIN_INITIAL_PASSWORD)"
  if [ -n "$pw" ]; then printf '%s' "$pw"; return 0; fi
  pw="$(compose exec -T center sh -c 'cat /data/admin-initial-password 2>/dev/null' 2>/dev/null | tr -d '\r\n' || true)"
  if [ -n "$pw" ]; then printf '%s' "$pw"; return 0; fi
  return 1
}

# 本地是否已有可用的连接器 Go 三二进制（feedstock-connector / -download / -ingest）。
connector_built() {
  local name
  for name in feedstock-connector feedstock-connector-download feedstock-connector-ingest; do
    [ -x "$CONNECTOR_BIN_DIR/$name" ] || return 1
  done
  return 0
}

# 连接器 Go 源码与构建脚本是否就绪（打包/门禁前的结构性判断）。
connector_sources_ready() {
  [ -f "$ROOT/scripts/build-connector-binaries.sh" ] &&
    [ -d "$ROOT/src/cmd/feedstock-connector" ] &&
    [ -d "$ROOT/src/cmd/feedstock-connector-download" ] &&
    [ -d "$ROOT/src/cmd/feedstock-connector-ingest" ] &&
    [ -d "$ROOT/src/internal/connector" ] &&
    [ -d "$ROOT/src/internal/agentcli" ]
}

# 构建连接器 Go 三二进制到 CONNECTOR_BIN_DIR；其余参数原样传给构建脚本。
build_connector_binaries() {
  bash "$ROOT/scripts/build-connector-binaries.sh" --out-dir "$CONNECTOR_BIN_DIR" "$@"
}

# 三二进制是否比连接器相关源码/构建输入更新（供 E2E 决定复用还是重建）。
connector_binaries_up_to_date() {
  connector_built || return 1
  # 与 Web E2E 的构建输入保持一致：cmd、internal 与连接器依赖的 core 包变化都会触发重建。
  local -a inputs=(
    "$ROOT/src/cmd/feedstock-connector"
    "$ROOT/src/cmd/feedstock-connector-download"
    "$ROOT/src/cmd/feedstock-connector-ingest"
    "$ROOT/src/internal"
    "$ROOT/src/core"
    "$ROOT/go.mod"
    "$ROOT/go.sum"
    "$ROOT/scripts/build-connector-binaries.sh"
    "$ROOT/src/cmd/feedstock-connector/VERSION"
  )
  local name
  for name in feedstock-connector feedstock-connector-download feedstock-connector-ingest; do
    if [ -n "$(find "${inputs[@]}" -type f -newer "$CONNECTOR_BIN_DIR/$name" -print -quit 2>/dev/null || true)" ]; then
      return 1
    fi
  done
  return 0
}

# 判断 pid 是否确为本仓库 E2E 连接器进程：argv 为 `feedstock-connector serve ... --config
# $E2E_DIR/connector.json`（相对路径按该进程 cwd 解析）。避免误杀编辑器、tail 等仅命令行
# 文本包含 connector.json 的进程，也避免 pid 复用误杀。
is_e2e_connector_pid() {
  local pid="$1" arg prev="" exe="" cfg="" cwd="" want
  local -a argv=()
  [ -r "/proc/$pid/cmdline" ] || return 1
  mapfile -d '' -t argv < "/proc/$pid/cmdline" 2>/dev/null || return 1
  [ "${#argv[@]}" -ge 2 ] || return 1
  exe="${argv[0]##*/}"
  case "$exe" in
    feedstock-connector|feedstock-connector.exe) ;;
    *) return 1 ;;
  esac
  # E2E 以 `serve --config <path>` 启动；要求 argv[1] 就是 serve，避免把其他参数值误认成命令。
  [ "${argv[1]}" = "serve" ] || return 1
  for arg in "${argv[@]:2}"; do
    if [ "$prev" = "--config" ]; then
      cfg="$arg"
    fi
    case "$arg" in
      --config=*) cfg="${arg#--config=}" ;;
    esac
    prev="$arg"
  done
  [ -n "$cfg" ] || return 1
  want="$E2E_DIR/connector.json"
  if [ "${cfg#/}" = "$cfg" ]; then
    cwd="$(readlink "/proc/$pid/cwd" 2>/dev/null || true)"
    [ -n "$cwd" ] || return 1
    cfg="$cwd/$cfg"
  fi
  cfg="$(readlink -f "$cfg" 2>/dev/null || printf '%s' "$cfg")"
  want="$(readlink -f "$want" 2>/dev/null || printf '%s' "$want")"
  [ "$cfg" = "$want" ]
}

# 停止由 E2E / Web 测试启动的本机连接器（pid 文件 + 精确 cmdline 匹配兜底）。
stop_e2e_connector() {
  local pid
  if [ -f "$E2E_DIR/connector.pid" ]; then
    pid="$(cat "$E2E_DIR/connector.pid" 2>/dev/null || true)"
    if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
      if is_e2e_connector_pid "$pid"; then
        kill "$pid" 2>/dev/null || true
        # Go 连接器收到 TERM 后优雅关闭（含心跳与监听器）；给足时间再强制结束。
        for _ in $(seq 1 30); do
          if ! kill -0 "$pid" 2>/dev/null || ! is_e2e_connector_pid "$pid"; then break; fi
          sleep 0.3
        done
        # 结束前重新核对命令行，避免 pid 在等待期间被复用后误杀其他进程。
        if kill -0 "$pid" 2>/dev/null && is_e2e_connector_pid "$pid"; then
          kill -9 "$pid" 2>/dev/null || true
        fi
      else
        warn "connector.pid ($pid) 不是本仓库连接器进程，跳过（避免误杀）"
      fi
    fi
    rm -f "$E2E_DIR/connector.pid"
  fi
  # 兜底：只匹配 argv 为 feedstock-connector serve 且 --config 指向本仓库 connector.json 的进程。
  local p
  local -a leftovers=()
  for p in /proc/[0-9]*; do
    p="${p#/proc/}"
    [ "$p" = "$$" ] && continue
    if is_e2e_connector_pid "$p"; then
      kill "$p" 2>/dev/null || true
      leftovers+=("$p")
    fi
  done
  # 等待兜底命中的 Go 连接器优雅退出；超时再强制结束，避免残留占用 9443。
  for p in "${leftovers[@]}"; do
    for _ in $(seq 1 30); do
      if ! kill -0 "$p" 2>/dev/null || ! is_e2e_connector_pid "$p"; then break; fi
      sleep 0.3
    done
    if kill -0 "$p" 2>/dev/null && is_e2e_connector_pid "$p"; then
      kill -9 "$p" 2>/dev/null || true
    fi
  done
  sleep 0.3
}

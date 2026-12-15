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
# 支持仓库根 tmp/toolchain/env.sh（主工作区）与 ../../tmp/toolchain/env.sh（worktree）。
if [ -z "${FEEDSTOCK_SKIP_TOOLCHAIN:-}" ]; then
  for _tc_env in "$ROOT/tmp/toolchain/env.sh" "$ROOT/../../tmp/toolchain/env.sh"; do
    if [ -f "$_tc_env" ]; then
      # shellcheck disable=SC1090
      source "$_tc_env"
      break
    fi
  done
  unset _tc_env
fi

COMPOSE_FILE="$ROOT/docker/compose.yaml"
ENV_FILE="${FEEDSTOCK_ENV_FILE:-$ROOT/tmp/compose.env}"
CERT_DIR="${FEEDSTOCK_CERT_DIR:-$ROOT/tmp/certs}"
E2E_DIR="$ROOT/tmp/e2e"
mkdir -p "$ROOT/tmp"

log()  { printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*" >&2; }
ok()   { printf '  ok  %s\n' "$*" >&2; }
warn() { printf '  WARN %s\n' "$*" >&2; }
die()  { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

require_cmd() {
  local c
  for c in "$@"; do
    command -v "$c" >/dev/null 2>&1 || die "缺少命令: $c"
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

compose() {
  ensure_docker_config
  docker compose --env-file "$ENV_FILE" -f "$COMPOSE_FILE" "$@"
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

# 本地文件是否有可用的连接器构建产物。
connector_built() {
  [ -f "$ROOT/src/connector/dist/server.js" ] && [ -f "$ROOT/src/connector/dist/cli.js" ]
}

# 停止由 E2E / Web 测试启动的本机连接器（pid 文件 + 命令行含本 worktree connector.json 的进程兜底）。
stop_e2e_connector() {
  local pid
  if [ -f "$E2E_DIR/connector.pid" ]; then
    pid="$(cat "$E2E_DIR/connector.pid" 2>/dev/null || true)"
    if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null || true
      for _ in 1 2 3 4 5 6 7 8 9 10; do
        kill -0 "$pid" 2>/dev/null || break
        sleep 0.3
      done
      kill -0 "$pid" 2>/dev/null && kill -9 "$pid" 2>/dev/null || true
    fi
    rm -f "$E2E_DIR/connector.pid"
  fi
  # 兜底：命令行包含本 worktree 的 connector.json 配置绝对路径。
  local p
  for p in $(pgrep -f "$E2E_DIR/connector.json" 2>/dev/null || true); do
    [ "$p" = "$$" ] && continue
    kill "$p" 2>/dev/null || true
  done
  sleep 0.3
}

#!/usr/bin/env bash
# 停止 feedstock 演示环境（先停演示连接器容器，再停 Compose 栈）。
#
# 用法：
#   bash scripts/demo-down.sh [--volumes] [--purge]
#
#   （默认）      停止演示连接器容器与 Compose 容器/网络；保留数据卷与 tmp/demo。
#   --volumes     同时删除 pgdata/center-data 命名卷（演示数据丢失）。
#   --purge       额外清理 tmp/demo（演示连接器配置/存储/摘要）与 tmp/e2e。
#
# 隔离：只停止本部署 tmp/demo 记录的连接器容器与当前 COMPOSE_PROJECT_NAME 的 Compose 栈，
# 不会影响其他项目/独立演示部署（连接器前缀默认 feedstock-dev-demo-connector；独立部署见 docs/demo-deploy.md）。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib.sh
source "$SCRIPT_DIR/lib.sh"

VOLUMES=0
PURGE=0

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --volumes) VOLUMES=1; shift ;;
    --purge) PURGE=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "demo-down: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

DEMO_DIR="$ROOT/tmp/demo"
DEMO_DIR_REAL="$(readlink -f "$DEMO_DIR" 2>/dev/null || printf '%s' "$DEMO_DIR")"

# 停止并移除本演示的连接器容器：优先按 tmp/demo/connector-*.container 记录，
# 兜底按当前部署的连接器前缀（避免误停其他部署的容器）。
stop_container_if_exists() {
  local container="$1"
  if [ -n "$container" ] && docker inspect "$container" >/dev/null 2>&1; then
    docker rm -f "$container" >/dev/null 2>&1 || true
    log "已停止演示连接器容器（$container）"
  fi
}

for cfile in "$DEMO_DIR"/connector-*.container; do
  [ -e "$cfile" ] || continue
  stop_container_if_exists "$(tr -d '\r\n' < "$cfile" 2>/dev/null || true)"
done
# 连接器前缀优先级：环境变量 > compose.env > ../deploy.env > 默认。
_conn_prefix="${CONNECTOR_CONTAINER_PREFIX:-}"
[ -n "$_conn_prefix" ] || _conn_prefix="$(env_get CONNECTOR_CONTAINER_PREFIX 2>/dev/null || true)"
if [ -z "$_conn_prefix" ] && [ -f "$ROOT/../deploy.env" ]; then
  _conn_prefix="$(env_get CONNECTOR_CONTAINER_PREFIX "$ROOT/../deploy.env" 2>/dev/null || true)"
fi
_conn_prefix="${_conn_prefix:-feedstock-dev-demo-connector}"
stop_container_if_exists "${_conn_prefix}-zhangwei"
stop_container_if_exists "${_conn_prefix}-wangqiang"
unset _conn_prefix

down_args=()
[ "$VOLUMES" -eq 1 ] && down_args+=(--volumes)
[ "$PURGE" -eq 1 ] && down_args+=(--purge)
bash "$SCRIPT_DIR/dev-down.sh" "${down_args[@]}"

if [ "$PURGE" -eq 1 ]; then
  # 仅清理已确认位于仓库 tmp/ 下的演示目录。
  if [ -n "$DEMO_DIR_REAL" ] && [ "$DEMO_DIR_REAL" != "/" ] && [ "${DEMO_DIR_REAL#"$ROOT/tmp/"}" != "$DEMO_DIR_REAL" ]; then
    rm -rf "$DEMO_DIR_REAL"
    log "已清理 tmp/demo"
  fi
fi

ok "演示环境已停止"

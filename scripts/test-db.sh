#!/usr/bin/env bash
# 为 Go 中心集成测试启动一个临时 pgvector 容器（默认端口 55432，不占用 5432）。
#
# 用法：
#   bash scripts/test-db.sh [--keep] [--port 55432] [--name NAME] [-- <命令...>]
#
#   （无命令）    启动临时库 → 设置 TEST_DATABASE_URL → 在仓库根执行 `go test ./...` → 清理容器。
#   -- <命令>     启动临时库 → 执行给定命令（环境含 TEST_DATABASE_URL、PG_PORT）→ 清理容器。
#   --keep        不清理容器（便于手工调试/并行测试）；无命令时仅启动并打印连接串。
#
# 说明：T04 的 `tests/center/run.sh` 可自行管理临时库（见 tests/center/README.md）；
#       本脚本是等价的通用入口，便于在没有 run.sh 或需要单独跑某一命令时使用。
#       默认端口 55432 可覆盖；并行运行请显式指定不同 --port/--name。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib.sh
source "$SCRIPT_DIR/lib.sh"

KEEP=0
PORT="${PG_PORT:-55432}"
NAME=""

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --keep) KEEP=1; shift ;;
    --port) PORT="${2:?--port 需要端口}"; shift 2 ;;
    --name) NAME="${2:?--name 需要容器名}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    --) shift; break ;;
    *) break ;;
  esac
done
CMD=("$@")

require_cmd docker
ensure_docker_config
docker info >/dev/null 2>&1 || die "无法连接 Docker daemon"

IMAGE="${DB_IMAGE:-pgvector/pgvector:pg16}"
NAME="${NAME:-feedstock-test-db-$$}"
DB_USER="${POSTGRES_USER:-feedstock}"
DB_PASS="${POSTGRES_PASSWORD:-feedstock}"
DB_NAME="${POSTGRES_DB:-feedstock_test}"
TEST_DATABASE_URL="postgres://${DB_USER}:${DB_PASS}@127.0.0.1:${PORT}/${DB_NAME}?sslmode=disable"

cleanup() {
  if [ "$KEEP" -eq 1 ]; then
    warn "保留测试库容器: $NAME（连接串 TEST_DATABASE_URL 已打印；停止: docker rm -f $NAME）"
    return 0
  fi
  docker rm -f "$NAME" >/dev/null 2>&1 || true
}
trap cleanup EXIT

if docker ps -a --format '{{.Names}}' | grep -qx "$NAME"; then
  die "容器名已存在: $NAME（请先 docker rm -f $NAME 或换 --name）"
fi

log "启动临时 pgvector 容器 $NAME（127.0.0.1:${PORT}，镜像 ${IMAGE}）..."
docker run -d --name "$NAME" \
  -e POSTGRES_USER="$DB_USER" \
  -e POSTGRES_PASSWORD="$DB_PASS" \
  -e POSTGRES_DB="$DB_NAME" \
  -p "127.0.0.1:${PORT}:5432" \
  "$IMAGE" >/dev/null

ready=0
for _ in $(seq 1 60); do
  if docker exec "$NAME" pg_isready -U "$DB_USER" -d "$DB_NAME" >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 1
done
[ "$ready" -eq 1 ] || { docker logs --tail=30 "$NAME" 2>&1 || true; die "PostgreSQL 未在 60s 内就绪"; }
ok "测试库就绪: 127.0.0.1:${PORT}/${DB_NAME}"

export TEST_DATABASE_URL PG_PORT="$PORT" PG_NAME="$DB_NAME"

if [ "${#CMD[@]}" -eq 0 ]; then
  if [ "$KEEP" -eq 1 ]; then
    echo "TEST_DATABASE_URL=$TEST_DATABASE_URL"
    exit 0
  fi
  log "执行 go test ./...（TEST_DATABASE_URL 已设置）..."
  cd "$ROOT"
  go test ./...
elif [ "$KEEP" -eq 1 ]; then
  log "执行命令: ${CMD[*]}"
  "${CMD[@]}"
  echo "TEST_DATABASE_URL=$TEST_DATABASE_URL"
else
  log "执行命令: ${CMD[*]}"
  "${CMD[@]}"
fi

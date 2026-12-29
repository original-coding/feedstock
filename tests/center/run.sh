#!/usr/bin/env bash
# 运行 feedstock 中心 Go 测试（含真实 PostgreSQL + pgvector 集成测试）。
#
# 用法：
#   tests/center/run.sh [--keep-db] [--no-db] [go test 参数...]
#
# 行为：
#   - 未设置 TEST_DATABASE_URL 时，自动启动一个临时 pgvector/pgvector:pg16 容器
#     （容器名唯一：feedstock-pg-<端口>-<pid>，端口默认 55432，可用 PG_PORT 覆盖），
#     跑完（无论成功失败）自动删除；--keep-db 可保留容器供排查。
#   - 已设置 TEST_DATABASE_URL 时直接使用该数据库，不启动容器。
#   - --no-db 强制不启动容器（未设置 TEST_DATABASE_URL 时报错）。
#   - 其余参数原样传给 `go test`；未提供时默认 `./...`。
#
# 示例：
#   tests/center/run.sh
#   tests/center/run.sh ./tests/center/ -run TestOAuth -v
#   PG_PORT=55433 tests/center/run.sh ./tests/center/
#   TEST_DATABASE_URL='postgres://feedstock:feedstock@127.0.0.1:55432/feedstock_test?sslmode=disable' tests/center/run.sh
#
# 并行测试请使用不同 PG_PORT（55433/55434）或不同的 TEST_DATABASE_URL
# （不同数据库名/端口），避免互相清空数据。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
cd "$ROOT"

# 复用当前仓库的工具链环境（Go 1.23.6 / GOPROXY / GOMODCACHE 等）。
if [ -f "$ROOT/tmp/.toolchain/env.sh" ]; then
        # shellcheck disable=SC1091
  source "$ROOT/tmp/.toolchain/env.sh"
fi
export GOTOOLCHAIN="${GOTOOLCHAIN:-local}"

KEEP_DB=0
NO_DB=0
TEST_ARGS=()
while [ $# -gt 0 ]; do
    case "$1" in
        --keep-db)
            KEEP_DB=1
            shift
            ;;
        --no-db)
            NO_DB=1
            shift
            ;;
        -h|--help)
            sed -n '2,28p' "$0" | sed 's/^# \{0,1\}//'
            exit 0
            ;;
        --)
            shift
            TEST_ARGS+=("$@")
            break
            ;;
        *)
            TEST_ARGS+=("$1")
            shift
            ;;
    esac
done
if [ "${#TEST_ARGS[@]}" -eq 0 ]; then
    TEST_ARGS=("./...")
fi

PG_PORT="${PG_PORT:-55432}"
PG_IMAGE="${PG_IMAGE:-pgvector/pgvector:pg16}"
PG_USER="${PG_USER:-feedstock}"
PG_PASSWORD="${PG_PASSWORD:-feedstock}"
PG_DB="${PG_DB:-feedstock_test}"
PG_CONTAINER="feedstock-pg-${PG_PORT}-$$"
PG_CONTAINER_STARTED=0

cleanup() {
    local status=$?
    trap - EXIT
    if [ "$PG_CONTAINER_STARTED" = "1" ]; then
        if [ "$KEEP_DB" = "1" ]; then
            echo "[run.sh] kept test database container: $PG_CONTAINER (port $PG_PORT)"
            echo "[run.sh] TEST_DATABASE_URL=${TEST_DATABASE_URL:-}"
        else
            docker rm -f "$PG_CONTAINER" >/dev/null 2>&1 || true
        fi
    fi
    exit "$status"
}
trap cleanup EXIT

if [ -z "${TEST_DATABASE_URL:-}" ]; then
    if [ "$NO_DB" = "1" ]; then
        echo "[run.sh] --no-db requires TEST_DATABASE_URL to be set" >&2
        exit 2
    fi
    if ! command -v docker >/dev/null 2>&1; then
        echo "[run.sh] docker not found; set TEST_DATABASE_URL to a disposable PostgreSQL+pgvector database or install docker" >&2
        exit 2
    fi
    if docker ps -a --format '{{.Names}}' | grep -qx "$PG_CONTAINER"; then
        docker rm -f "$PG_CONTAINER" >/dev/null 2>&1 || true
    fi
    echo "[run.sh] starting temporary PostgreSQL (pgvector) container '$PG_CONTAINER' on 127.0.0.1:${PG_PORT} ..."
    # 临时库数据一次性使用：关闭 fsync/同步提交等落盘等待，避免慢盘上每次 TRUNCATE/提交阻塞。
    if ! docker run -d --name "$PG_CONTAINER" \
        -e "POSTGRES_USER=${PG_USER}" \
        -e "POSTGRES_PASSWORD=${PG_PASSWORD}" \
        -e "POSTGRES_DB=${PG_DB}" \
        -p "127.0.0.1:${PG_PORT}:5432" \
        "$PG_IMAGE" \
        -c fsync=off \
        -c synchronous_commit=off \
        -c full_page_writes=off >/dev/null; then
        echo "[run.sh] failed to start container (port ${PG_PORT} may be in use; set PG_PORT to another port)" >&2
        exit 1
    fi
    PG_CONTAINER_STARTED=1
    ready=0
    for _ in $(seq 1 120); do
        if docker exec "$PG_CONTAINER" pg_isready -U "$PG_USER" -d "$PG_DB" >/dev/null 2>&1; then
            # 官方镜像初始化时会先启动临时服务，创建数据库后再重启；必须确认重启窗口之后仍可用。
            sleep 3
            if docker exec "$PG_CONTAINER" pg_isready -U "$PG_USER" -d "$PG_DB" >/dev/null 2>&1; then
                ready=1
                break
            fi
        fi
        sleep 0.5
    done
    if [ "$ready" != "1" ]; then
        echo "[run.sh] PostgreSQL did not become ready in time; container logs:" >&2
        docker logs "$PG_CONTAINER" >&2 || true
        exit 1
    fi
    TEST_DATABASE_URL="postgres://${PG_USER}:${PG_PASSWORD}@127.0.0.1:${PG_PORT}/${PG_DB}?sslmode=disable"
    export TEST_DATABASE_URL
    echo "[run.sh] TEST_DATABASE_URL set for temporary database"
else
    echo "[run.sh] using existing TEST_DATABASE_URL (no temporary container)"
fi

echo "[run.sh] go test ${TEST_ARGS[*]}"
set +e
go test "${TEST_ARGS[@]}"
status=$?
set -e
exit "$status"

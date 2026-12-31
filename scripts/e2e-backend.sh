#!/usr/bin/env bash
# 后端闭环 E2E：启动/复用 Compose 栈 → tests/e2e/backend.py（覆盖后端验收 1–12 项）。
#
# 用法：
#   bash scripts/e2e-backend.sh [--fresh] [--no-build] [--skip-dev-up] [--fail-fast]
#                               [--keep-connector] [--run-id HEX]
#
#   （默认）    要求栈已启动或可启动、且为干净验收状态（无 tmp/e2e/e2e-state.json）；
#               若栈未健康会自动调用 scripts/dev-up.sh。
#   --fresh     先 `dev-down.sh --volumes --purge` 重置数据卷与 tmp/e2e，再 dev-up 后运行（会丢数据）。
#   --no-build  不重新构建镜像（使用已有镜像；首次仍需先构建）；连接器 Go 二进制仍按需构建。
#   --skip-dev-up  不调用 dev-up（由 e2e.sh 等外层保证栈已启动）。
#   --fail-fast 遇首个失败用例即停止。
#   --keep-connector 结束后保留连接器进程（默认停止）。
#
# 连接器使用 Go 两二进制：构建 scripts/build-connector-binaries.sh → tmp/connector-binaries/；
# backend.py 以 `feedstock-connector serve --config <connector-data>/connector.json` 启动连接器
# （工作根 = tmp/e2e/connector-data，含 connector.json 与 secrets/pat.txt），
# 以 `feedstock-connector-agent --work-root <工作根> ...` 执行预检/接入/下载。
#
# 退出码：0 全绿；1 存在失败用例；2 结构性失败/前置不满足。
# 产物：tmp/e2e/{e2e-state.json,connector-data/{connector.json,secrets/pat.txt},connector.log,
#        agent-cli-output.log,scan-secrets.json,report.json,logscan.json}。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib.sh
source "$SCRIPT_DIR/lib.sh"

require_dev_project

FRESH=0
NO_BUILD=0
SKIP_DEV_UP=0
FAIL_FAST=0
KEEP_CONNECTOR=0
RUN_ID=""

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --fresh) FRESH=1; shift ;;
    --no-build) NO_BUILD=1; shift ;;
    --skip-dev-up) SKIP_DEV_UP=1; shift ;;
    --fail-fast) FAIL_FAST=1; shift ;;
    --keep-connector) KEEP_CONNECTOR=1; shift ;;
    --run-id) RUN_ID="${2:?--run-id 需要参数}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "e2e-backend: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

require_cmd docker git python3 curl openssl
ensure_docker_config
docker info >/dev/null 2>&1 || die "无法连接 Docker daemon"

# 让 backend.py 使用与 scripts/lib.sh 相同的连接器二进制定位。
export FEEDSTOCK_CONNECTOR_BIN_DIR="$CONNECTOR_BIN_DIR"

# 连接器 Go 两二进制缺失或落后于源码时自动构建（scripts/build-connector-binaries.sh）。
ensure_connector_built() {
  if connector_binaries_up_to_date; then
    ok "复用连接器 Go 二进制: $CONNECTOR_BIN_DIR"
    return 0
  fi
  log "构建连接器 Go 二进制（scripts/build-connector-binaries.sh → $CONNECTOR_BIN_DIR）..."
  build_connector_binaries || die "连接器 Go 二进制构建失败"
  connector_built || die "连接器构建后仍缺少 feedstock-connector / feedstock-connector-agent"
  ok "连接器 Go 二进制已构建: $CONNECTOR_BIN_DIR"
}

if [ "$FRESH" -eq 1 ]; then
  log "重置验收环境（dev-down --volumes --purge；会删除数据库/数据卷与 tmp/e2e）..."
  bash "$SCRIPT_DIR/dev-down.sh" --volumes --purge >/dev/null 2>&1 || true
fi

# 无 --fresh 时检查是否已有 E2E 产物（避免在已有数据上产生误导结果）。
if [ "$FRESH" -eq 0 ] && [ -f "$E2E_DIR/e2e-state.json" ]; then
  die "检测到已有 E2E 产物 tmp/e2e/e2e-state.json；请使用 --fresh（会重置数据卷），或先 bash scripts/dev-down.sh --volumes --purge"
fi

# 正常时钟是 E2E 前置；若环境文件残留非零 CLOCK_OFFSET，先归零（--skip-dev-up 由外层负责）。
if [ -f "$ENV_FILE" ] && [ "$(clock_offset)" != "0s" ]; then
  if [ "$FRESH" -eq 1 ] || [ "$SKIP_DEV_UP" -eq 0 ]; then
    log "重置残留 CLOCK_OFFSET=$(clock_offset) 为 0s"
    env_set CLOCK_OFFSET "0s" "$ENV_FILE"
  fi
fi

if [ "$SKIP_DEV_UP" -eq 0 ]; then
  if wait_center_health 3; then
    ok "复用已运行且健康的 Compose 栈"
  else
    log "Compose 栈未就绪，调用 dev-up.sh..."
    if [ "$NO_BUILD" -eq 1 ]; then
      bash "$SCRIPT_DIR/dev-up.sh" --no-build
    else
      bash "$SCRIPT_DIR/dev-up.sh"
    fi
  fi
else
  wait_center_health 5 || die "栈未健康（--skip-dev-up 要求调用方已启动栈）"
fi

ensure_connector_built

args=(tests/e2e/backend.py)
[ -n "$RUN_ID" ] && args+=(--run-id "$RUN_ID")
[ "$FAIL_FAST" -eq 1 ] && args+=(--fail-fast)

log "运行后端 E2E（python3 ${args[*]}）..."
set +e
python3 "${args[@]}"
rc=$?
set -e

if [ "$rc" -eq 0 ] && [ "$KEEP_CONNECTOR" -eq 0 ]; then
  # backend.py 在 11.1 已停止连接器；这里兜底清理。
  stop_e2e_connector
fi

if [ "$rc" -eq 0 ]; then
  ok "后端 E2E 全绿"
else
  warn "后端 E2E 失败（exit=${rc}）；失败用例与脱敏诊断见上及 tmp/e2e/report.json"
fi
exit "$rc"

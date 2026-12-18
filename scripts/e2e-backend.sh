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
#   --no-build  不重新构建镜像（使用已有镜像；首次仍需先构建）。
#   --skip-dev-up  不调用 dev-up（由 e2e.sh 等外层保证栈已启动）。
#   --fail-fast 遇首个失败用例即停止。
#   --keep-connector 结束后保留连接器进程（默认停止）。
#
# 退出码：0 全绿；1 存在失败用例；2 结构性失败/前置不满足。
# 产物：tmp/e2e/{e2e-state.json,connector.json,connector.log,scan-secrets.json,report.json,logscan.json}。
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

require_cmd docker node npm python3 curl openssl
ensure_docker_config
docker info >/dev/null 2>&1 || die "无法连接 Docker daemon"

# 连接器构建产物缺失时自动构建（npm 优先 npmjs，失败回退 npmmirror）。
ensure_connector_built() {
  if connector_built; then return 0; fi
  local reg fb
  reg="$(env_get NPM_REGISTRY)"
  fb="$(env_get NPM_REGISTRY_FALLBACK)"
  reg="${reg:-https://registry.npmjs.org}"
  fb="${fb:-https://registry.npmmirror.com}"
  log "未找到连接器构建产物；构建 src/connector（npm 源 ${reg}，回退 ${fb}）..."
  (
    cd "$ROOT/src/connector"
    if [ -f package-lock.json ]; then
      npm ci --no-audit --no-fund --registry="$reg" || npm ci --no-audit --no-fund --registry="$fb"
    else
      npm install --no-audit --no-fund --registry="$reg" || npm install --no-audit --no-fund --registry="$fb"
    fi
    npm run build
  ) || die "连接器构建失败"
  connector_built || die "连接器构建后仍缺少 dist/server.js 或 dist/cli.js"
  ok "连接器已构建: src/connector/dist"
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

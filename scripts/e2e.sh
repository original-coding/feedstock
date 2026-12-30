#!/usr/bin/env bash
# feedstock MVP 一键验收：重置 → dev-up → 后端 E2E → 连接器包冒烟 → Web E2E → 日志检查 → 汇总。
#
# 用法：
#   bash scripts/e2e.sh [--skip-web] [--skip-package] [--skip-log-scan] [--no-build]
#                       [--keep-data] [--fail-fast] [--with-gates]
#
#   （默认）     自动重置数据卷与 tmp/e2e（dev-down --volumes --purge）后从干净状态跑全量；
#                会丢失本地数据库/验收产物。保留 tmp/compose.env 与 tmp/certs。
#   --skip-web   跳过后端之后的 Web Playwright（tests/web/run.sh）。
#   --skip-package 跳过连接器打包与冒烟验证。
#   --skip-log-scan 跳过最终日志敏感扫描（默认执行）。
#   --no-build   Compose 不重新构建镜像（使用已有镜像）；连接器 Go 二进制仍按需构建。
#   --keep-data 不重置数据卷（要求当前为干净验收状态；已有 E2E 产物时后端会报错）。
#   --fail-fast 后端首个失败即停止；Web 失败后仍执行日志检查。
#   --with-gates 追加代码与文档门禁：docs check（README/AGENTS 预算与相对链接）→
#                Go 测试（临时 PG，PG_PORT=${GATES_PG_PORT:-55439}）→ contract-check
#                （并清理 tmp/.sdk-gen）→ embedding pytest → web check。
#
# 预检（在任何重置前执行；失败退出 2 且不删除数据）：9443 空闲、Playwright/Chrome 依赖、
# 无重启/不健康 Docker 容器。E2E_ALLOW_UNSTABLE_CONTAINERS=1 可跳过容器稳定性检查。
# 退出码：0 全绿；1 任一步失败；2 前置/结构性失败。
# 产物：tmp/logs/e2e-run/{dev-up,backend,package,web,logscan,summary}.log、tmp/e2e/*、tmp/connector-package/*。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib.sh
source "$SCRIPT_DIR/lib.sh"

require_dev_project

SKIP_WEB=0
SKIP_PACKAGE=0
SKIP_LOG_SCAN=0
NO_BUILD=0
KEEP_DATA=0
FAIL_FAST=0
WITH_GATES=0
GATES_PG_PORT="${GATES_PG_PORT:-55439}"

RUN_DIR="$ROOT/tmp/logs/e2e-run"
STAMP="$(date +%Y%m%d-%H%M%S)"

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --skip-web) SKIP_WEB=1; shift ;;
    --skip-package) SKIP_PACKAGE=1; shift ;;
    --skip-log-scan) SKIP_LOG_SCAN=1; shift ;;
    --no-build) NO_BUILD=1; shift ;;
    --keep-data) KEEP_DATA=1; shift ;;
    --fail-fast) FAIL_FAST=1; shift ;;
    --with-gates) WITH_GATES=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "e2e: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

require_cmd docker node npm python3 curl openssl tar
ensure_docker_config
docker info >/dev/null 2>&1 || die "无法连接 Docker daemon"

preflight_fail() {
  printf 'E2E 预检失败：%s\n' "$*" >&2
  exit 2
}

port_busy() {
  python3 - "$1" <<'PY'
import socket, sys
port = int(sys.argv[1])
for family, addr in ((socket.AF_INET, ("127.0.0.1", port)), (socket.AF_INET6, ("::1", port))):
    try:
        sock = socket.socket(family, socket.SOCK_STREAM)
        sock.settimeout(0.3)
    except OSError:
        continue
    try:
        sock.connect(addr)
    except OSError:
        continue
    else:
        sys.exit(0)
    finally:
        sock.close()
sys.exit(1)
PY
}

# 预检放在破坏性重置前：依赖/端口/环境问题不应等到跑完前几步才发现。
stop_e2e_connector >/dev/null 2>&1 || true
if port_busy 9443; then
  preflight_fail "9443 已被占用（常见原因是已安装的 feedstock 连接器仍在运行）；请先停止占用进程后重试（ss -ltnp | grep :9443）。"
fi
if [ "$SKIP_WEB" -eq 0 ] && [ -f "$ROOT/tests/web/run.sh" ]; then
  bash "$ROOT/tests/web/run.sh" --preflight || exit 2
  unstable="$(docker ps --format '{{.Names}}|{{.Status}}' | grep -Ei 'restarting|unhealthy' || true)"
  project_containers="$(docker ps --filter "label=com.docker.compose.project=$(compose_project_name)" --format '{{.Names}}' || true)"
  filtered_unstable=""
  while IFS='|' read -r name status; do
    [ -n "$name" ] || continue
    if printf '%s\n' "$project_containers" | grep -Fxq "$name"; then continue; fi
    filtered_unstable+="${name} ${status}"$'\n'
  done <<< "$unstable"
  unstable="${filtered_unstable%$'\n'}"
  if [ -n "$unstable" ]; then
    if [ "${E2E_ALLOW_UNSTABLE_CONTAINERS:-0}" = "1" ]; then
      warn "检测到重启/不健康容器；仍继续（E2E_ALLOW_UNSTABLE_CONTAINERS=1）："
      printf '%s\n' "$unstable" >&2
    else
      printf '%s\n' "$unstable" >&2
      preflight_fail "检测到重启/不健康容器；Chrome 会因宿主网络接口变化触发 ERR_NETWORK_CHANGED 并拖慢 Web E2E。请先停止/修复这些容器；或设置 E2E_ALLOW_UNSTABLE_CONTAINERS=1 跳过该检查（也可 --skip-web）。"
    fi
  fi
fi
log "预检通过：Web 依赖、9443 端口与容器稳定性"

rm -rf "$RUN_DIR"
mkdir -p "$RUN_DIR"

# 步骤结果记录（用于最终汇总）。
STEP_NAMES=()
STEP_STATUS=()
STEP_SECS=()
STEP_NOTE=()
OVERALL=0

record_step() {
  # record_step NAME STATUS SECONDS NOTE
  STEP_NAMES+=("$1")
  STEP_STATUS+=("$2")
  STEP_SECS+=("$3")
  STEP_NOTE+=("${4:-}")
}

# 运行一个步骤：run_step NAME LOGFILE -- cmd...
# 返回命令退出码；输出同时写日志与 stderr（不打印秘密；调用方保证命令不打印秘密）。
run_step() {
  local name="$1" logfile="$2"
  shift 2
  [ "$1" = "--" ] && shift
  local t0=$SECONDS rc=0
  log "▶ ${name}"
  set +e
  "$@" 2>&1 | tee "$logfile"
  rc=${PIPESTATUS[0]}
  set -e
  local secs=$((SECONDS - t0))
  printf '%s\n' "$rc" >"$RUN_DIR/.last_rc"
  printf '%s\n' "$secs" >"$RUN_DIR/.last_secs"
  return "$rc"
}

# 读取后端报告摘要（脱敏；不打印秘密）。
backend_summary() {
  local report="$E2E_DIR/report.json"
  [ -f "$report" ] || return 1
  python3 - "$report" <<'PY'
import json, sys
try:
    d = json.load(open(sys.argv[1], encoding="utf-8"))
except Exception:
    sys.exit(1)
s = f"passed={d.get('passed', '?')} failed={d.get('failed', '?')} duration={d.get('duration_s', '?')}s"
if d.get("failed_ids"):
    s += " failed_ids=" + ",".join(d["failed_ids"][:12])
print(s)
PY
}

# ---------------------------------------------------------------------------
# 1. 重置（默认）
# ---------------------------------------------------------------------------
if [ "$KEEP_DATA" -eq 0 ]; then
  log "▶ 重置验收环境（dev-down --volumes --purge；会删除数据卷与 tmp/e2e）"
  t0=$SECONDS
  if bash "$SCRIPT_DIR/dev-down.sh" --volumes --purge >"$RUN_DIR/reset.log" 2>&1; then
    record_step "reset" "OK" "$((SECONDS - t0))" "数据卷与 tmp/e2e 已重置"
  else
    record_step "reset" "WARN" "$((SECONDS - t0))" "dev-down 返回非零（可能本来未启动）；见 reset.log"
  fi
else
  record_step "reset" "SKIP" "0" "--keep-data：不重置"
fi

# ---------------------------------------------------------------------------
# 2. dev-up
# ---------------------------------------------------------------------------
# 全量验收要求正常时钟；若上次运行异常残留了 CLOCK_OFFSET，先归零（保留其他 env 值）。
if [ -f "$ENV_FILE" ] && [ "$(clock_offset)" != "0s" ]; then
  warn "检测到残留 CLOCK_OFFSET=$(clock_offset)，重置为 0s"
  env_set CLOCK_OFFSET "0s" "$ENV_FILE"
fi
if [ "$NO_BUILD" -eq 1 ]; then
  dev_args=(--no-build)
else
  dev_args=()
fi
if run_step "dev-up（构建并启动 Compose + 等健康）" "$RUN_DIR/dev-up.log" -- bash "$SCRIPT_DIR/dev-up.sh" "${dev_args[@]}"; then
  record_step "dev-up" "OK" "$(cat "$RUN_DIR/.last_secs")" "https://localhost:$(center_port)"
else
  record_step "dev-up" "FAIL" "$(cat "$RUN_DIR/.last_secs")" "见 tmp/logs/e2e-run/dev-up.log"
  OVERALL=1
fi

# 汇总并退出（供失败分支调用）。
finish() {
  local exit_code="${1:-$OVERALL}"
  {
    echo "================ feedstock E2E 汇总 ================"
    echo "时间: $(date '+%Y-%m-%d %H:%M:%S %Z')  运行目录: ${RUN_DIR#$ROOT/}"
    echo "步骤:"
    for i in "${!STEP_NAMES[@]}"; do
      printf '  [%-4s] %-38s %4ss  %s\n' "${STEP_STATUS[$i]}" "${STEP_NAMES[$i]}" "${STEP_SECS[$i]}" "${STEP_NOTE[$i]}"
    done
    if [ -f "$E2E_DIR/report.json" ]; then
      echo "后端 E2E: $(backend_summary 2>/dev/null || echo '报告不可读')"
      echo "  失败详情（脱敏）:"
      python3 - "$E2E_DIR/report.json" <<'PY' 2>/dev/null || true
import json, sys
try:
    d = json.load(open(sys.argv[1], encoding="utf-8"))
except Exception:
    raise SystemExit(0)
for c in d.get("cases", []):
    if not c.get("ok"):
        print(f"    - {c.get('id')} {c.get('desc')}: {c.get('error', '')[:300]}")
PY
    fi
    if [ -f "$E2E_DIR/logscan.json" ]; then
      echo "日志扫描: $(python3 - "$E2E_DIR/logscan.json" <<'PY' 2>/dev/null || echo '不可读'
import json, sys
d = json.load(open(sys.argv[1], encoding="utf-8"))
c = d.get("counts") or {}
print(("通过（0 命中）" if d.get("passed") else f"失败（命中: {', '.join(f'{k}={v}' for k, v in sorted(c.items()))}）"))
PY
)"
    elif [ "$SKIP_LOG_SCAN" -eq 1 ]; then
      echo "日志扫描: 已跳过（--skip-log-scan）"
    fi
    if [ -f "$ROOT/tmp/connector-package/package-info.txt" ]; then
      echo "连接器包: $(grep -E '^(tar|smoke):' "$ROOT/tmp/connector-package/package-info.txt" | tr '\n' ' ')"
    fi
    echo "产物:"
    echo "  tmp/e2e/e2e-state.json        （Web 复用；含当前有效密码/凭据，0600）"
    echo "  tmp/e2e/report.json           （后端用例明细）"
    echo "  tmp/e2e/logscan.json          （日志扫描计数）"
    echo "  tmp/logs/e2e-run/*.log             （各步骤日志）"
    echo "  tmp/connector-package/         （连接器包与验证摘要）"
    echo "结论: $([ "$exit_code" -eq 0 ] && echo '全绿' || echo "失败（exit=${exit_code}）")"
    echo "==================================================="
  } | tee "$RUN_DIR/summary.log"
  # 收尾：停止连接器，避免残留占用 9443；栈保留供人工检查。
  stop_e2e_connector >/dev/null 2>&1 || true
  # 若时钟偏移异常残留，尽量恢复。
  if [ -f "$ENV_FILE" ]; then
    cur="$(clock_offset)"
    if [ "$cur" != "0s" ]; then
      warn "检测到 CLOCK_OFFSET=${cur}，尝试恢复 0s 并重建 center..."
      env_set CLOCK_OFFSET "0s" "$ENV_FILE"
      compose up -d --no-build --no-deps --force-recreate center >/dev/null 2>&1 || true
    fi
  fi
  exit "$exit_code"
}

if [ "$OVERALL" -ne 0 ]; then
  finish 2
fi

# ---------------------------------------------------------------------------
# 3. 后端 E2E
# ---------------------------------------------------------------------------
backend_args=(--skip-dev-up)
[ "$NO_BUILD" -eq 1 ] && backend_args+=(--no-build)
[ "$FAIL_FAST" -eq 1 ] && backend_args+=(--fail-fast)
if run_step "后端 E2E（backend.py，1–12 项）" "$RUN_DIR/backend.log" -- bash "$SCRIPT_DIR/e2e-backend.sh" "${backend_args[@]}"; then
  record_step "backend" "OK" "$(cat "$RUN_DIR/.last_secs")" "$(backend_summary 2>/dev/null || true)"
else
  record_step "backend" "FAIL" "$(cat "$RUN_DIR/.last_secs")" "见 tmp/logs/e2e-run/backend.log 与 tmp/e2e/report.json"
  OVERALL=1
fi

if [ "$OVERALL" -ne 0 ]; then
  # 失败时也执行一次日志扫描（若秘密清单已生成），便于判断是否伴随泄露。
  if [ "$SKIP_LOG_SCAN" -eq 0 ] && [ -f "$E2E_DIR/scan-secrets.json" ]; then
    log "▶ 日志敏感扫描（失败后诊断）"
    set +e
    python3 "$ROOT/tests/e2e/logscan.py" --extra-log "$RUN_DIR/backend.log" >"$RUN_DIR/logscan.log" 2>&1
    set -e
    cat "$RUN_DIR/logscan.log" >&2 || true
  fi
  finish 1
fi

# ---------------------------------------------------------------------------
# 4. 连接器打包 + 冒烟（默认执行；若 package 脚本缺失则回退打包）
# ---------------------------------------------------------------------------
if [ "$SKIP_PACKAGE" -eq 1 ]; then
  record_step "connector-package" "SKIP" "0" "--skip-package"
elif ! connector_sources_ready; then
  record_step "connector-package" "SKIP" "0" "连接器 Go 源码/构建脚本未就绪"
  warn "未找到连接器 Go 源码或构建脚本（src/cmd/feedstock-connector、src/internal/connector、scripts/build-connector-binaries.sh）；跳过连接器打包验证"
else
  if run_step "连接器打包 + 解压验证 + 启动/接入冒烟" "$RUN_DIR/package.log" -- bash "$SCRIPT_DIR/package-connector.sh" --smoke; then
    record_step "connector-package" "OK" "$(cat "$RUN_DIR/.last_secs")" "$(grep -E '^(tar|smoke):' "$ROOT/tmp/connector-package/package-info.txt" 2>/dev/null | tr '\n' ' ')"
  else
    record_step "connector-package" "FAIL" "$(cat "$RUN_DIR/.last_secs")" "见 tmp/logs/e2e-run/package.log"
    OVERALL=1
  fi
fi

# ---------------------------------------------------------------------------
# 5. Web E2E
# ---------------------------------------------------------------------------
if [ "$SKIP_WEB" -eq 1 ]; then
  record_step "web" "SKIP" "0" "--skip-web"
elif [ ! -f "$ROOT/tests/web/run.sh" ]; then
  record_step "web" "SKIP" "0" "tests/web/run.sh 未就绪"
  warn "未找到 tests/web/run.sh；跳过 Web E2E"
else
  # Web 测试可能自行启动连接器；先确保 9443 空闲（后端/打包已停止连接器）。
  stop_e2e_connector >/dev/null 2>&1 || true
  # 本次若已重新构建镜像（默认），Web 产物在镜像构建期嵌入中心二进制，即来自当前 web 源码；
  # 跳过 run.sh 对本地 web/dist 的对比，避免本地遗留的旧 web/dist 造成误报。
  # --no-build 时保留 run.sh 的一致性检查（本地有 web/dist 才对比，缺失时仅验证服务可用）。
  if [ "$NO_BUILD" -eq 0 ]; then
    export WEB_E2E_SKIP_DIST_CHECK=1
  fi
  if run_step "Web E2E（tests/web/run.sh）" "$RUN_DIR/web.log" -- bash "$ROOT/tests/web/run.sh"; then
    record_step "web" "OK" "$(cat "$RUN_DIR/.last_secs")" "Playwright 通过"
  else
    record_step "web" "FAIL" "$(cat "$RUN_DIR/.last_secs")" "见 tmp/logs/e2e-run/web.log"
    OVERALL=1
  fi
fi

# ---------------------------------------------------------------------------
# 6. 日志敏感扫描（覆盖后端 + Web 之后的全部日志）
# ---------------------------------------------------------------------------
if [ "$SKIP_LOG_SCAN" -eq 1 ]; then
  record_step "log-scan" "SKIP" "0" "--skip-log-scan"
elif [ ! -f "$E2E_DIR/scan-secrets.json" ]; then
  record_step "log-scan" "SKIP" "0" "缺少 tmp/e2e/scan-secrets.json（后端未完成）"
  warn "缺少秘密清单，跳过日志扫描"
else
  # 先停连接器以刷盘（若 Web 启动并残留）。
  stop_e2e_connector >/dev/null 2>&1 || true
  sleep 0.5
  extra_args=(--extra-log "$RUN_DIR/backend.log")
  [ -f "$RUN_DIR/web.log" ] && extra_args+=(--extra-log "$RUN_DIR/web.log")
  [ -f "$RUN_DIR/package.log" ] && extra_args+=(--extra-log "$RUN_DIR/package.log")
  [ -f "$ROOT/tmp/connector-package/smoke-connector.log" ] && extra_args+=(--extra-log "$ROOT/tmp/connector-package/smoke-connector.log")
  # Web E2E 启动的状态连接器/测试连接器日志（.browser-tmp/out/*.log）。
  for _wl in "$ROOT"/.browser-tmp/out/*.log; do
    [ -f "$_wl" ] && extra_args+=(--extra-log "$_wl")
  done
  t0=$SECONDS
  if run_step "日志敏感扫描（compose logs + 连接器日志 + 步骤日志）" "$RUN_DIR/logscan.log" -- python3 "$ROOT/tests/e2e/logscan.py" "${extra_args[@]}"; then
    record_step "log-scan" "OK" "$((SECONDS - t0))" "0 命中"
  else
    record_step "log-scan" "FAIL" "$((SECONDS - t0))" "见 tmp/logs/e2e-run/logscan.log 与 tmp/e2e/logscan.json"
    OVERALL=1
  fi
fi

# ---------------------------------------------------------------------------
# 7. 可选代码与文档门禁（--with-gates）：先 docs check，再部署静态门禁，再 Go 测试，
#    再 contract-check（清理 tmp/.sdk-gen），再 embedding pytest 与 web check。顺序固定，避免临时目录干扰 go test。
# ---------------------------------------------------------------------------
if [ "$WITH_GATES" -eq 1 ]; then
  if run_step "文档检查（README/AGENTS 入口预算 + 相对链接）" "$RUN_DIR/docs-check.log" -- bash "$ROOT/scripts/check-docs.sh"; then
    record_step "gates:docs" "OK" "$(cat "$RUN_DIR/.last_secs")" "文档链接与入口预算全绿"
  else
    record_step "gates:docs" "FAIL" "$(cat "$RUN_DIR/.last_secs")" "见 tmp/logs/e2e-run/docs-check.log"
    OVERALL=1
  fi

  if run_step "部署静态门禁（MCP 下载命令/包清单/center.sh info）" "$RUN_DIR/deploy-static.log" -- python3 "$ROOT/scripts/check-deploy-static.py"; then
    record_step "gates:deploy-static" "OK" "$(cat "$RUN_DIR/.last_secs")" "静态契约与生成脚本全绿"
  else
    record_step "gates:deploy-static" "FAIL" "$(cat "$RUN_DIR/.last_secs")" "见 tmp/logs/e2e-run/deploy-static.log"
    OVERALL=1
  fi

  if run_step "Go 测试（tests/center/run.sh；临时 PG 端口 ${GATES_PG_PORT}）" "$RUN_DIR/go-test.log" -- env PG_PORT="$GATES_PG_PORT" bash "$ROOT/tests/center/run.sh" -count=1 ./...; then
    record_step "gates:go-test" "OK" "$(cat "$RUN_DIR/.last_secs")" "go test ./... 全绿"
  else
    record_step "gates:go-test" "FAIL" "$(cat "$RUN_DIR/.last_secs")" "见 tmp/logs/e2e-run/go-test.log"
    OVERALL=1
  fi

  # contract-check 生成 tmp/.sdk-gen（点目录，Go 工具忽略）与 src/sdk/node_modules（gitignore）；跑完清理临时目录。
  if run_step "contract-check（契约/生成物/跨语言向量）" "$RUN_DIR/contract-check.log" -- bash "$ROOT/scripts/contract-check.sh"; then
    record_step "gates:contract-check" "OK" "$(cat "$RUN_DIR/.last_secs")" "契约+生成物+向量全绿"
  else
    record_step "gates:contract-check" "FAIL" "$(cat "$RUN_DIR/.last_secs")" "见 tmp/logs/e2e-run/contract-check.log"
    OVERALL=1
  fi
  rm -rf "$ROOT/tmp/.sdk-gen" "$ROOT/tmp/sdk-gen"

  if run_step "embedding pytest（含真实模型）" "$RUN_DIR/embedding-test.log" -- bash -c 'cd "$1" && uv run pytest -q' _ "$ROOT/src/embedding"; then
    record_step "gates:embedding" "OK" "$(cat "$RUN_DIR/.last_secs")" "pytest 全绿"
  else
    record_step "gates:embedding" "FAIL" "$(cat "$RUN_DIR/.last_secs")" "见 tmp/logs/e2e-run/embedding-test.log"
    OVERALL=1
  fi

  if run_step "web check（typecheck + 单测 + build）" "$RUN_DIR/web-check.log" -- bash -c 'cd "$1" && if [ ! -d node_modules ]; then npm ci --no-audit --no-fund; fi && npm run check' _ "$ROOT/web"; then
    record_step "gates:web-check" "OK" "$(cat "$RUN_DIR/.last_secs")" "typecheck+test+build 全绿"
  else
    record_step "gates:web-check" "FAIL" "$(cat "$RUN_DIR/.last_secs")" "见 tmp/logs/e2e-run/web-check.log"
    OVERALL=1
  fi
fi

finish "$OVERALL"

#!/usr/bin/env bash
# feedstock Web E2E（Playwright + 系统 Chrome + 真实中心 / 真实连接器）
#
# 用法：
#   bash tests/web/run.sh                 # 全量 Web 规格
#   bash tests/web/run.sh -g "发现"        # 过滤规格（参数透传给 Playwright）
#   bash tests/web/run.sh --preflight      # 仅检查 Playwright/Chrome 依赖（不读取 state、不跑测试）
#   E2E_STATE=/abs/e2e-state.json bash tests/web/run.sh
#   WEB_E2E_SKIP_DIST_CHECK=1 bash tests/web/run.sh
#   FEEDSTOCK_CONNECTOR_SERVER=/abs/feedstock-connector bash tests/web/run.sh
#   WEB_E2E_SKIP_CONNECTOR_BUILD=1 bash tests/web/run.sh
#
# 前置：
#   - tmp/e2e/e2e-state.json（后端 E2E 产物；缺失时报错退出码 2，不会伪造通过）
#     查找顺序：E2E_STATE → 当前仓库 tmp/e2e
#   - 中心服务（生产/镜像构建时 Web 产物已嵌入二进制；本地开发可用 WEB_DIST_DIR 指向 web/dist 覆盖）
#   - 连接器 Go 二进制（feedstock-connector，以 `serve --config` 启动）：默认由
#     scripts/build-connector-binaries.sh 构建到 tmp/connector-binaries；可用 FEEDSTOCK_CONNECTOR_SERVER
#     指定可执行文件（跳过自动构建），或用 FEEDSTOCK_CONNECTOR_BIN_DIR 改构建输出目录
#   - Playwright：仓库内 tmp/playwright/node_modules（@playwright/test 1.64）；缺失时回退
#     /opt/dsh-e2e/node_modules；系统 Chrome：/opt/google/chrome/chrome
# 行为：
#   - 读取 state 的 base_url / ca_cert / connector_config；
#   - 解析 Go 连接器二进制；缺失或 Go 源码/构建脚本比二进制新时调用 scripts/build-connector-binaries.sh 构建
#     （WEB_E2E_SKIP_CONNECTOR_BUILD=1 跳过自动构建）；
#   - 若状态连接器未在线，按 state 的 connector_config 启动 `feedstock-connector serve --config ...` 并等在线；
#   - 设置 NODE_EXTRA_CA_CERTS、NODE_PATH、可写 HOME，调用 Playwright（global-setup 用同一 Go 二进制
#     启动测试连接器并准备唯一前缀测试数据；不再依赖 Node 连接器构建产物）；
#   - 产物写到 .browser-tmp/out（截图、JSON/HTML 报告、失败 trace），退出码反映测试结果。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"

# 环境脚本（工具链 PATH/npm cache 等）：显式 FEEDSTOCK_ENV_SH 优先；否则使用当前仓库工具链。
if [ -n "${FEEDSTOCK_ENV_SH:-}" ]; then
  ENV_SH="$FEEDSTOCK_ENV_SH"
elif [ -f "$REPO_ROOT/tmp/.toolchain/env.sh" ]; then
  ENV_SH="$REPO_ROOT/tmp/.toolchain/env.sh"
else
  ENV_SH=""
fi
if [ -n "$ENV_SH" ] && [ -f "$ENV_SH" ]; then
  # shellcheck disable=SC1090
  source "$ENV_SH"
fi

PLAYWRIGHT_CLI="${PLAYWRIGHT_CLI:-}"
PLAYWRIGHT_NODE_PATH="${PLAYWRIGHT_NODE_PATH:-}"
if [ -z "$PLAYWRIGHT_NODE_PATH" ]; then
  if [ -f "$REPO_ROOT/tmp/playwright/node_modules/@playwright/test/cli.js" ]; then
    PLAYWRIGHT_NODE_PATH="$REPO_ROOT/tmp/playwright/node_modules"
  else
    PLAYWRIGHT_NODE_PATH="/opt/dsh-e2e/node_modules"
  fi
fi
if [ -z "$PLAYWRIGHT_CLI" ]; then
  PLAYWRIGHT_CLI="$PLAYWRIGHT_NODE_PATH/@playwright/test/cli.js"
fi

PREFLIGHT=0
if [ "${1:-}" = "--preflight" ]; then
  PREFLIGHT=1
  shift
fi

check_web_deps() {
  if [ ! -f "$PLAYWRIGHT_CLI" ]; then
    echo "[web-e2e] Playwright 不存在：$PLAYWRIGHT_CLI（预期 tmp/playwright/node_modules 或 /opt/dsh-e2e/node_modules 下的 @playwright/test 1.64；先运行 bash scripts/setup-env.sh）" >&2
    exit 2
  fi
  export CHROME_BIN="${CHROME_BIN:-/opt/google/chrome/chrome}"
  if [ ! -x "$CHROME_BIN" ]; then
    echo "[web-e2e] 系统 Chrome 不存在或不可执行：$CHROME_BIN" >&2
    exit 2
  fi
}
check_web_deps
if [ "$PREFLIGHT" -eq 1 ]; then
  echo "[web-e2e] 预检通过：Playwright=${PLAYWRIGHT_CLI}，Chrome=${CHROME_BIN}"
  exit 0
fi

# Chrome 的 Unix socket 路径上限约 108 字节：工具链把 TMPDIR 放在 tmp/.toolchain/tmp，
# 在较长的工作树路径下会触发 "SingletonSocket: Socket path too long" 导致浏览器无法启动。
# 仅在 TMPDIR 过长时改用短临时目录（可用 E2E_TMPDIR 显式指定）；短路径环境保持原值。
if [ -n "${TMPDIR:-}" ] && [ "${#TMPDIR}" -gt 60 ]; then
  OLD_TMPDIR_LEN="${#TMPDIR}"
  SHORT_TMPDIR="${E2E_TMPDIR:-/tmp/feedstock-web-e2e-$(id -u)}"
  mkdir -p "$SHORT_TMPDIR"
  export TMPDIR="$SHORT_TMPDIR"
  echo "[web-e2e] TMPDIR 过长（${OLD_TMPDIR_LEN} 字符），改用短临时目录：$TMPDIR"
fi

OUT_DIR="${E2E_OUT_DIR:-$REPO_ROOT/.browser-tmp/out}"
HOME_DIR="${E2E_HOME:-$REPO_ROOT/.browser-tmp/home}"
mkdir -p "$OUT_DIR" "$HOME_DIR"

# ---------- 1. 读取 state ----------
STATE_FILE="${E2E_STATE:-}"
if [ -z "$STATE_FILE" ] && [ -f "$REPO_ROOT/tmp/e2e/e2e-state.json" ]; then
  STATE_FILE="$REPO_ROOT/tmp/e2e/e2e-state.json"
fi
if [ -z "$STATE_FILE" ] || [ ! -f "$STATE_FILE" ]; then
  cat >&2 <<'MSG'
[web-e2e] 等待平台栈就绪：未找到 tmp/e2e/e2e-state.json。
  该文件由后端 E2E（scripts/e2e-backend.sh / scripts/e2e.sh）生成；请先完成 Compose 栈启动与后端 E2E。
  也可用 E2E_STATE=/abs/path/e2e-state.json 指定。未运行任何浏览器测试，退出码 2（非通过）。
MSG
  exit 2
fi
export E2E_STATE="$STATE_FILE"

read_state() {
  node -e '
    const fs = require("node:fs");
    try {
      const s = JSON.parse(fs.readFileSync(process.argv[1], "utf8"));
      process.stdout.write(String(s[process.argv[2]] ?? ""));
    } catch { process.exit(0); }
  ' "$STATE_FILE" "$1"
}

BASE_URL="$(read_state base_url)"
CA_CERT="$(read_state ca_cert)"
CONNECTOR_CONFIG="$(read_state connector_config)"
if [ -z "$BASE_URL" ] || [ -z "$CA_CERT" ]; then
  echo "[web-e2e] e2e-state.json 缺少 base_url 或 ca_cert：$STATE_FILE" >&2
  exit 2
fi
if [ ! -f "$CA_CERT" ]; then
  echo "[web-e2e] CA 证书不存在：$CA_CERT" >&2
  exit 2
fi
echo "[web-e2e] state: $STATE_FILE"
echo "[web-e2e] center: $BASE_URL"

# ---------- 2. 环境与工具检查（Playwright/Chrome 已在 --preflight 与入口处检查） ----------
export CHROME_BIN="${CHROME_BIN:-/opt/google/chrome/chrome}"
export E2E_BASE_URL="$BASE_URL"
export E2E_CA_CERT="$CA_CERT"
export E2E_REPO_ROOT="$REPO_ROOT"
export E2E_OUT_DIR="$OUT_DIR"
export NODE_EXTRA_CA_CERTS="$CA_CERT"
export NODE_PATH="$PLAYWRIGHT_NODE_PATH"
export HOME="$HOME_DIR"
export PLAYWRIGHT_BROWSERS_PATH="${PLAYWRIGHT_BROWSERS_PATH:-}"

# 中心必须正在运行
if ! curl -sk --max-time 10 -o /dev/null "$BASE_URL/"; then
  echo "[web-e2e] 无法访问中心 $BASE_URL；请先启动 Compose 栈（scripts/dev-up.sh）。" >&2
  exit 2
fi

# 若本地存在 web/dist，核对其入口 JS 与中心实际提供的资源一致，避免“测到旧界面”的假通过。
# 镜像构建时 Web 产物已嵌入中心二进制；本地无 web/dist 时跳过该对比（由 Playwright 验证服务可用性）。
if [ "${WEB_E2E_SKIP_DIST_CHECK:-0}" != "1" ] && [ -f "$REPO_ROOT/web/dist/index.html" ]; then
  LOCAL_JS="$(grep -o '/assets/index-[A-Za-z0-9_-]*\.js' "$REPO_ROOT/web/dist/index.html" | head -n 1 || true)"
  SERVED_HTML="$(curl -sk --max-time 10 "$BASE_URL/" || true)"
  SERVED_JS="$(printf '%s' "$SERVED_HTML" | grep -o '/assets/index-[A-Za-z0-9_-]*\.js' | head -n 1 || true)"
  if [ -n "$LOCAL_JS" ] && [ "$LOCAL_JS" != "$SERVED_JS" ]; then
    echo "[web-e2e] 中心提供的 Web 静态资源与当前仓库的 web/dist 不一致：" >&2
    echo "  本地: $LOCAL_JS" >&2
    echo "  中心: ${SERVED_JS:-<未找到>}" >&2
    echo "  Web 产物在中心镜像构建时嵌入二进制；修改 Web 后请重建并重启中心（如 bash scripts/dev-up.sh --build，或重新 docker compose build center），" >&2
    echo "  或设置 WEB_E2E_SKIP_DIST_CHECK=1 跳过此检查。" >&2
    exit 5
  fi
fi

# ---------- 3. 解析/构建 Go 连接器二进制，确保状态连接器在线 ----------
STATE_CONN_PID=""
cleanup() {
  if [ -n "$STATE_CONN_PID" ] && kill -0 "$STATE_CONN_PID" 2>/dev/null; then
    # Go `serve` 收到 SIGTERM 后优雅关闭监听与进行中的请求；wait 等其退出。
    kill "$STATE_CONN_PID" 2>/dev/null || true
    wait "$STATE_CONN_PID" 2>/dev/null || true
  fi
}
trap cleanup EXIT

STATE_CONNECTOR_ONLINE=0
if node "$SCRIPT_DIR/helpers/connector-online.cjs" >/dev/null 2>&1; then
  STATE_CONNECTOR_ONLINE=1
fi

# 状态连接器离线时先校验 state 的 connector_config（与旧行为一致：在线时不要求该文件）。
if [ "$STATE_CONNECTOR_ONLINE" -eq 0 ] && { [ -z "$CONNECTOR_CONFIG" ] || [ ! -f "$CONNECTOR_CONFIG" ]; }; then
  echo "[web-e2e] 状态连接器离线，且 e2e-state.json 的 connector_config 不存在：${CONNECTOR_CONFIG:-<empty>}" >&2
  exit 3
fi

# 解析 Go 连接器二进制（缺失/过期时用 scripts/build-connector-binaries.sh 构建到 tmp/connector-binaries）。
# 解析结果导出给 Playwright/global-setup，确保测试连接器使用同一二进制。
CONNECTOR_BIN=""
if ! CONNECTOR_BIN="$(node "$SCRIPT_DIR/helpers/connector-binary.cjs")"; then
  echo "[web-e2e] 连接器 Go 二进制不可用；请先运行 bash scripts/build-connector-binaries.sh，或设置 FEEDSTOCK_CONNECTOR_SERVER 指向 feedstock-connector 可执行文件。" >&2
  exit 3
fi
export FEEDSTOCK_CONNECTOR_SERVER="$CONNECTOR_BIN"
echo "[web-e2e] 连接器 Go 二进制：$CONNECTOR_BIN"

if [ "$STATE_CONNECTOR_ONLINE" -eq 1 ]; then
  echo "[web-e2e] 状态连接器已在线"
else
  echo "[web-e2e] 启动状态连接器：$CONNECTOR_BIN serve --config $CONNECTOR_CONFIG"
  "$CONNECTOR_BIN" serve --config "$CONNECTOR_CONFIG" > "$OUT_DIR/state-connector.log" 2>&1 &
  STATE_CONN_PID=$!
  echo "$STATE_CONN_PID" > "$OUT_DIR/state-connector.pid"
  READY=0
  for _ in $(seq 1 40); do
    sleep 1
    if node "$SCRIPT_DIR/helpers/connector-online.cjs" >/dev/null 2>&1; then
      READY=1
      break
    fi
    if ! kill -0 "$STATE_CONN_PID" 2>/dev/null; then
      break
    fi
  done
  if [ "$READY" != "1" ]; then
    echo "[web-e2e] 状态连接器未在 40 秒内上线；日志尾部：" >&2
    tail -n 20 "$OUT_DIR/state-connector.log" >&2 || true
    exit 4
  fi
  echo "[web-e2e] 状态连接器已上线"
fi

# ---------- 4. 运行 Playwright（global-setup 准备唯一前缀测试数据） ----------
cd "$REPO_ROOT"
set +e
node "$PLAYWRIGHT_CLI" test --config "$SCRIPT_DIR/playwright.config.cjs" "$@"
RC=$?
set -e

# ---------- 5. 汇总结果与产物路径 ----------
REPORT="$OUT_DIR/web-e2e-report.json"
SUMMARY="$OUT_DIR/web-e2e-summary.txt"
{
  echo "feedstock Web E2E 结果摘要"
  echo "时间: $(date -Iseconds)"
  echo "state: $STATE_FILE"
  echo "base_url: $BASE_URL"
  if [ -f "$REPORT" ]; then
    node -e '
      const r = require(process.argv[1]);
      const s = r.stats || {};
      console.log(`结果: passed=${s.expected ?? 0} failed=${s.unexpected ?? 0} skipped=${s.skipped ?? 0} flaky=${s.flaky ?? 0} duration_ms=${Math.round(s.duration ?? 0)}`);
    ' "$REPORT"
  else
    echo "结果: 未生成 JSON 报告（Playwright 可能提前退出或 global-setup 失败）"
  fi
  echo "HTML 报告: $OUT_DIR/web-e2e-html/index.html"
  echo "JSON 报告: $REPORT"
  echo "截图: $OUT_DIR/screenshots/"
  echo "失败产物（trace/失败截图）: $OUT_DIR/playwright-artifacts/"
  echo "退出码: $RC（0=全部通过）"
} | tee "$SUMMARY"

exit "$RC"

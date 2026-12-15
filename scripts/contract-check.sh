#!/usr/bin/env bash
# feedstock 契约门禁统一入口：
#   1. Python 契约测试（OpenAPI 3.1 + JSON Schema 2020-12 正/负例 + 向量 + embedding 契约）
#   2. 生成物无漂移检查与编译检查（TypeScript 类型、Go 类型）
#   3. 跨语言快照向量（Go 中心 go test ./src/core/canonical/ 与连接器 npm test）
#
# 用法：
#   bash scripts/contract-check.sh
#   CONTRACT_SKIP_IMPL=1 bash scripts/contract-check.sh   # 仅 1+2；依赖实现尚未合入时使用
#
# 依赖 ticket 未合入时，第 3 步会给出清晰失败信息；合入后必须全绿（不得设置 CONTRACT_SKIP_IMPL）。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

# 工具链环境脚本：显式 FEEDSTOCK_ENV_SH 优先；否则优先当前 worktree 的
# tmp/toolchain/env.sh，再回退主工作区/默认路径（T07 B6）。
if [[ -n "${FEEDSTOCK_ENV_SH:-}" ]]; then
  ENV_SH="$FEEDSTOCK_ENV_SH"
elif [[ -f "$ROOT/tmp/toolchain/env.sh" ]]; then
  ENV_SH="$ROOT/tmp/toolchain/env.sh"
else
  ENV_SH="/home/lightning/work/feedstock/tmp/toolchain/env.sh"
fi
if [[ -f "$ENV_SH" ]]; then
  # shellcheck disable=SC1090
  source "$ENV_SH"
else
  echo "[contract-check] 未找到工具链环境脚本（$ENV_SH）；继续使用当前环境。" >&2
fi

CONTRACT_SKIP_IMPL="${CONTRACT_SKIP_IMPL:-0}"
if [[ "${1:-}" == "--skip-impl" ]]; then
  CONTRACT_SKIP_IMPL=1
fi

log() { printf '[contract-check] %s\n' "$*"; }
fail() {
  printf '[contract-check] ERROR: %s\n' "$*" >&2
  exit 1
}
require_cmd() {
  command -v "$1" >/dev/null 2>&1 || fail "缺少命令 $1；请先 source $ENV_SH 或安装对应工具链。"
}

# 兼容 uv 与系统 python3；venv、依赖和生成缓存都放在 tmp/（已 gitignore，不入库）。
VENV_DIR="$ROOT/tmp/contract-venv"
PY="$VENV_DIR/bin/python"
REQUIREMENTS="$ROOT/tests/contract/requirements.txt"
REQ_STAMP="$VENV_DIR/.requirements.sha256"
REQ_HASH="$(sha256sum "$REQUIREMENTS" | awk '{print $1}')"

if [[ ! -x "$PY" ]]; then
  log "创建 Python 虚拟环境：tmp/contract-venv"
  if command -v uv >/dev/null 2>&1; then
    uv venv --python 3.12 "$VENV_DIR"
  else
    require_cmd python3
    python3 -m venv "$VENV_DIR"
  fi
fi

if [[ ! -f "$REQ_STAMP" || "$(cat "$REQ_STAMP")" != "$REQ_HASH" ]]; then
  log "安装契约测试依赖（pinned requirements）"
  if command -v uv >/dev/null 2>&1; then
    uv pip install --python "$PY" -r "$REQUIREMENTS"
  else
    "$PY" -m pip install --disable-pip-version-check -r "$REQUIREMENTS"
  fi
  printf '%s\n' "$REQ_HASH" > "$REQ_STAMP"
fi

log "1/3 运行 Python 契约测试（tests/contract）"
PYTHONDONTWRITEBYTECODE=1 "$PY" -m pytest -q -p no:cacheprovider tests/contract

log "2/3 检查生成物无漂移与可编译（src/sdk）"
require_cmd npm
SDK_DIR="$ROOT/src/sdk"
[[ -f "$SDK_DIR/package-lock.json" ]] || fail "缺少 src/sdk/package-lock.json；请先在 src/sdk 下执行 npm install 并提交 lockfile。"
SDK_STAMP="$ROOT/tmp/contract-sdk-deps.sha256"
NODE_HASH="$(sha256sum "$SDK_DIR/package-lock.json" | awk '{print $1}')"
if [[ ! -d "$SDK_DIR/node_modules" || ! -f "$SDK_STAMP" || "$(cat "$SDK_STAMP")" != "$NODE_HASH" ]]; then
  log "安装生成工具依赖（npm ci --prefix src/sdk）"
  npm ci --no-audit --no-fund --prefix "$SDK_DIR"
  printf '%s\n' "$NODE_HASH" > "$SDK_STAMP"
fi
(cd "$SDK_DIR" && npm run --silent check)
(cd "$SDK_DIR" && npm run --silent typecheck)
require_cmd go
(cd "$SDK_DIR/go" && go build ./...)
log "生成物无漂移，TypeScript 类型检查与 Go 编译通过"

if [[ "$CONTRACT_SKIP_IMPL" == "1" || "$CONTRACT_SKIP_IMPL" == "true" || "$CONTRACT_SKIP_IMPL" == "yes" ]]; then
  log "3/3 跳过跨语言实现向量（CONTRACT_SKIP_IMPL=$CONTRACT_SKIP_IMPL）；依赖合入后请去掉该变量重新运行。"
  log "契约测试与生成物检查通过（未运行 Go 中心 / TS 连接器向量）。"
  exit 0
fi

log "3/3 运行跨语言快照向量"
[[ -d "$ROOT/src/core/canonical" ]] || fail "未找到 T05 的 src/core/canonical/；若依赖尚未合入，请设置 CONTRACT_SKIP_IMPL=1 仅运行契约测试与生成物检查。"
[[ -f "$ROOT/go.mod" ]] || fail "未找到根 go.mod（T04）；若依赖尚未合入，请设置 CONTRACT_SKIP_IMPL=1 仅运行契约测试与生成物检查。"
(cd "$ROOT" && go test ./src/core/canonical/ -count=1)

CONNECTOR_DIR="$ROOT/src/connector"
[[ -f "$CONNECTOR_DIR/package.json" ]] || fail "未找到 T03 的 src/connector/package.json；若依赖尚未合入，请设置 CONTRACT_SKIP_IMPL=1 仅运行契约测试与生成物检查。"
if [[ -f "$CONNECTOR_DIR/package-lock.json" && ! -d "$CONNECTOR_DIR/node_modules" ]]; then
  log "安装连接器依赖（npm ci --prefix src/connector）"
  npm ci --no-audit --no-fund --prefix "$CONNECTOR_DIR"
fi
(cd "$CONNECTOR_DIR" && npm test)

log "全部通过：契约测试、生成物无漂移/编译、跨语言快照向量。"

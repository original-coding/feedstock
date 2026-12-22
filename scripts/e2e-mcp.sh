#!/usr/bin/env bash
# MCP 实栈端到端验证：独立临时演示部署 → 真实中心/连接器/PAT/ticket → 检索/详情/申请/下载 → 日志敏感扫描 → 清理。
#
# 用法：
#   bash scripts/e2e-mcp.sh [选项]
#
# 默认（自包含、可重复）：
#   - 在独立临时部署（默认 tmp/eval/feedstock-eval-mcp，Compose 项目 feedstock-eval-mcp，端口 9243/9343,9344）
#     上部署当前提交快照（git archive，仅已提交内容），从快照构建 feedstock-mcp；
#   - 通过演示账号 lina 的临时 PAT 完成：检索 → 项目/文件 → 申请 L2 文件 fetch_raw（pending）→
#     请求 L1 public 文件 ticket 并从真实连接器下载、校验 SHA-256/权限/溯源；
#   - 扫描 MCP stdout/stderr、中心 compose 日志与连接器容器日志（PAT/ticket/密码/连接器凭据/原文标记）；
#   - 结束（含失败）自动停止并清理临时栈、数据卷、镜像与部署目录；失败时保留运行产物便于诊断。
#   - 绝不使用或修改人工验收环境 tmp/acceptance/feedstock-demo 与开发栈 feedstock（8443/9443,9444）。
#
# 选项：
#   --dir <父目录>              部署父目录（默认 tmp/eval）；实际部署目录为 <父目录>/<project-name>
#   --project-name <name>       Compose 项目名（默认 feedstock-eval-mcp；禁止 feedstock/feedstock-demo）
#   --center-port <port>        中心端口（默认 9243；禁止 8443/8543 等保留端口）
#   --connector-ports <a,b>     两个连接器端口（默认 9343,9344）
#   --ref <git-ref>             部署来源提交（默认 HEAD；只含已提交内容）
#   --target <目录>             复用已有独立演示部署（跳过部署；不停止/不清理目标；仍会构建 MCP 二进制与跑验证）
#   --keep                      保留临时演示栈与运行产物（调试用；默认清理）
#   -h, --help                  显示本帮助
#
# 前置条件：Docker daemon 可用、openssl/curl/python3/Go 工具链可用；默认端口空闲；
#           仓库已提交当前产品改动（部署快照来自 commit；工作区未提交改动不会进入演示栈）。
# 退出码：0 全部通过；1 验证失败；2 参数/前置条件不满足。
# 产物：tmp/e2e-mcp/（成功且未 --keep 时删除；失败或 --keep 时保留 report.json、日志与下载）。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib.sh
source "$SCRIPT_DIR/lib.sh"

DIR="$ROOT/tmp/eval"
PROJECT_NAME="feedstock-eval-mcp"
CENTER_PORT="9243"
CONNECTOR_PORTS="9343,9344"
REF="HEAD"
TARGET_ARG=""
KEEP=0
RUN_DIR="$ROOT/tmp/e2e-mcp"
DEPLOYED=0
REUSE=0
TARGET=""
SUCCESS=0
RUN_DIR_CREATED=0

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --dir) DIR="${2:?--dir 需要目录}"; shift 2 ;;
    --dir=*) DIR="${1#--dir=}"; shift ;;
    --project-name) PROJECT_NAME="${2:?--project-name 需要名称}"; shift 2 ;;
    --project-name=*) PROJECT_NAME="${1#--project-name=}"; shift ;;
    --center-port) CENTER_PORT="${2:?--center-port 需要端口}"; shift 2 ;;
    --center-port=*) CENTER_PORT="${1#--center-port=}"; shift ;;
    --connector-ports) CONNECTOR_PORTS="${2:?--connector-ports 需要端口}"; shift 2 ;;
    --connector-ports=*) CONNECTOR_PORTS="${1#--connector-ports=}"; shift ;;
    --ref) REF="${2:?--ref 需要参数}"; shift 2 ;;
    --ref=*) REF="${1#--ref=}"; shift ;;
    --target) TARGET_ARG="${2:?--target 需要目录}"; shift 2 ;;
    --target=*) TARGET_ARG="${1#--target=}"; shift ;;
    --keep) KEEP=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) printf 'e2e-mcp: 未知参数: %s（见 --help）\n' "$1" >&2; exit 2 ;;
  esac
done

# ---------------------------------------------------------------------------
# 脱敏与安全删除辅助
# ---------------------------------------------------------------------------
redact_stream() {
  sed -E \
    -e 's/fspat_[A-Za-z0-9_-]+/<redacted>/g' \
    -e 's/fsc_[A-Za-z0-9_-]+/<redacted>/g' \
    -e 's/fst_[A-Za-z0-9_-]+/<redacted>/g' \
    -e 's/(Bearer[[:space:]]+)[^[:space:]]+/\1<redacted>/g' \
    -e 's/(JWT_SECRET=).*/\1<redacted>/g' \
    -e 's/(ADMIN_INITIAL_PASSWORD=).*/\1<redacted>/g' \
    -e 's/(POSTGRES_PASSWORD=).*/\1<redacted>/g' \
    -e 's/Demo(User|Admin)123/<redacted>/g'
}

is_reserved_port() {
  case "$1" in
    8443|9443|9444) return 0 ;;  # 开发/自动化验收栈
    8543|9543|9544) return 0 ;;  # 人工验收默认端口
    9043|9044|9045) return 0 ;;   # 生产安装默认端口（Windows 连接器 9045）
    *) return 1 ;;
  esac
}

validate_ports() {
  local p
  [[ "$CENTER_PORT" =~ ^[0-9]+$ ]] && [ "$CENTER_PORT" -ge 1 ] && [ "$CENTER_PORT" -le 65535 ] || { echo "e2e-mcp: --center-port 非法: $CENTER_PORT" >&2; exit 2; }
  is_reserved_port "$CENTER_PORT" && { echo "e2e-mcp: 不能使用保留端口 $CENTER_PORT（开发栈/人工验收）" >&2; exit 2; }
  IFS=',' read -r -a _ports <<< "$CONNECTOR_PORTS"
  [ "${#_ports[@]}" -eq 2 ] || { echo "e2e-mcp: --connector-ports 需要两个逗号分隔端口: $CONNECTOR_PORTS" >&2; exit 2; }
  for p in "${_ports[@]}"; do
    [[ "$p" =~ ^[0-9]+$ ]] && [ "$p" -ge 1 ] && [ "$p" -le 65535 ] || { echo "e2e-mcp: 连接器端口非法: $p" >&2; exit 2; }
    is_reserved_port "$p" && { echo "e2e-mcp: 不能使用保留端口 $p（开发栈/人工验收）" >&2; exit 2; }
    [ "$p" != "$CENTER_PORT" ] || { echo "e2e-mcp: 连接器端口不能与中心端口相同: $p" >&2; exit 2; }
  done
  [ "${_ports[0]}" != "${_ports[1]}" ] || { echo "e2e-mcp: 两个连接器端口不能相同" >&2; exit 2; }
  CONNECTOR_PORTS="${_ports[0]},${_ports[1]}"
  unset _ports p
}

remove_target_dir() {
  local t="$1"
  [ -n "$t" ] || return 0
  [ "$t" != "/" ] || return 0
  [ "$t" != "$ROOT" ] || return 0
  case "$t/" in
    "$ROOT/tmp/acceptance/"*) warn "拒绝删除人工验收目录: $t"; return 0 ;;
  esac
  case "$t" in
    "$ROOT"/tmp/*|/tmp/*|"$HOME"/tmp/*) rm -rf -- "$t" ;;
    *) warn "目标目录不在预期临时位置，跳过删除: $t" ;;
  esac
}

cleanup() {
  local rc=$?
  trap - EXIT INT TERM
  set +e
  local keep_run=0
  if [ "$RUN_DIR_CREATED" -eq 1 ] && { [ "$KEEP" -eq 1 ] || { [ "$rc" -ne 0 ] && [ "$rc" -ne 2 ]; }; }; then keep_run=1; fi

  if [ "$DEPLOYED" -eq 1 ] && [ "$KEEP" -ne 1 ]; then
    log "清理临时演示栈（Compose 项目 ${PROJECT_NAME}，端口 ${CENTER_PORT}/${CONNECTOR_PORTS}）..."
    if [ -f "$TARGET/deploy.env" ] && [ -f "$TARGET/app/scripts/demo-down.sh" ]; then
      (
        set -a
        # shellcheck disable=SC1091
        source "$TARGET/deploy.env"
        set +a
        export FEEDSTOCK_DEPLOYED=1 FEEDSTOCK_SKIP_TOOLCHAIN=1
        bash "$TARGET/app/scripts/demo-down.sh" --volumes --purge
      ) >"$RUN_DIR/cleanup.log" 2>&1 || warn "停止临时演示栈返回非零（继续清理）"
    fi
    if [ -f "$TARGET/.deploy/manifest" ]; then
      local img
      while IFS= read -r img; do
        [ -n "$img" ] || continue
        docker rmi "$img" >/dev/null 2>&1 || true
      done < <(grep -E '^(center_image|embedding_image)=' "$TARGET/.deploy/manifest" | cut -d= -f2-)
    fi
    remove_target_dir "$TARGET"
    ok "临时演示栈/数据卷/镜像/部署目录已清理"
  elif [ "$DEPLOYED" -eq 1 ] && [ "$KEEP" -eq 1 ]; then
    log "按 --keep 保留临时演示栈与部署目录: $TARGET"
  elif [ "$REUSE" -eq 1 ]; then
    log "复用目标模式：未停止或修改已有演示部署: $TARGET"
  fi

  if [ "$RUN_DIR_CREATED" -eq 1 ]; then
    if [ "$keep_run" -eq 0 ]; then
      rm -rf -- "$RUN_DIR"
      log "运行产物已清理: ${RUN_DIR#$ROOT/}"
    else
      log "运行产物保留: ${RUN_DIR#$ROOT/}（report.json / 日志）"
      if [ "$rc" -eq 1 ]; then
        log "失败诊断：${RUN_DIR}/report.json（已脱敏）；未保留任何秘密或原文"
      fi
    fi
  fi

  if [ "$rc" -eq 0 ]; then
    printf '\n==> MCP 实栈验证通过\n'
  elif [ "$rc" -eq 2 ]; then
    printf '\n==> 参数或前置条件不满足（退出码 2）\n' >&2
  else
    printf '\n==> MCP 实栈验证失败（退出码 %s）\n' "$rc" >&2
  fi
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# ---------------------------------------------------------------------------
# 前置条件与参数校验
# ---------------------------------------------------------------------------
require_cmd docker openssl curl python3
ensure_docker_config
docker info >/dev/null 2>&1 || { echo "e2e-mcp: 无法连接 Docker daemon；请确认 Docker 已启动" >&2; exit 2; }

if [ -n "$TARGET_ARG" ]; then
  REUSE=1
  [ -d "$TARGET_ARG" ] || { echo "e2e-mcp: --target 目录不存在: $TARGET_ARG" >&2; exit 2; }
  TARGET="$(cd "$TARGET_ARG" && pwd -P)"
  [ -f "$TARGET/deploy.env" ] || { echo "e2e-mcp: --target 不是独立演示部署（缺少 deploy.env）: $TARGET" >&2; exit 2; }
  [ -f "$TARGET/app/tmp/demo/demo-info.json" ] || { echo "e2e-mcp: --target 缺少 app/tmp/demo/demo-info.json（演示数据未就绪）: $TARGET" >&2; exit 2; }
  # 从部署配置读取实际项目名/端口（deploy.env 用 printf %q 写入，需反转义），忽略冲突的端口参数
  deploy_env_get() {
    local key="$1"
    grep -m1 "^${key}=" "$TARGET/deploy.env" | cut -d= -f2- | sed -E 's/\\(.)/\1/g' | sed -E "s/^'(.*)'$/\1/"
  }
  _proj="$(deploy_env_get COMPOSE_PROJECT_NAME)"
  _cport="$(deploy_env_get CENTER_PORT)"
  _cports="$(deploy_env_get DEMO_CONNECTOR_PORTS)"
  unset -f deploy_env_get
  PROJECT_NAME="${_proj:-$PROJECT_NAME}"
  CENTER_PORT="${_cport:-$CENTER_PORT}"
  CONNECTOR_PORTS="${_cports:-$CONNECTOR_PORTS}"
  unset _proj _cport _cports
  case "$PROJECT_NAME" in
    feedstock|feedstock-demo) echo "e2e-mcp: 拒绝复用开发栈/人工验收项目: $PROJECT_NAME" >&2; exit 2 ;;
  esac
  case "$TARGET/" in
    "$ROOT/tmp/acceptance/"*) echo "e2e-mcp: 拒绝复用人工验收环境: $TARGET" >&2; exit 2 ;;
  esac
else
  if ! [[ "$PROJECT_NAME" =~ ^[a-z0-9][a-z0-9_.-]*$ ]]; then
    echo "e2e-mcp: --project-name 只能使用小写字母、数字、.、_、-: $PROJECT_NAME" >&2; exit 2
  fi
  case "$PROJECT_NAME" in
    feedstock|feedstock-demo) echo "e2e-mcp: --project-name 不能使用开发栈/人工验收保留名: $PROJECT_NAME" >&2; exit 2 ;;
  esac
  validate_ports
  mkdir -p "$DIR"
  PARENT="$(cd "$DIR" && pwd -P)"
  TARGET="$PARENT/$PROJECT_NAME"
  case "$PARENT/" in
    "$ROOT/tmp/acceptance/"*|"$ROOT/tmp/acceptance/") echo "e2e-mcp: 禁止在人工验收目录下部署: $PARENT" >&2; exit 2 ;;
  esac
  [ "$PARENT" != "/" ] || { echo "e2e-mcp: --dir 不能是 /" >&2; exit 2; }
  [ "$TARGET" != "$ROOT/tmp/acceptance/feedstock-demo" ] || { echo "e2e-mcp: 禁止覆盖人工验收环境" >&2; exit 2; }
  if [ -e "$TARGET" ] && [ ! -f "$TARGET/deploy.env" ]; then
    echo "e2e-mcp: 目标目录已存在且不是既有演示部署: $TARGET（请手工清理或换 --project-name/--dir）" >&2; exit 2
  fi
  git -C "$ROOT" rev-parse --verify "${REF}^{commit}" >/dev/null 2>&1 || { echo "e2e-mcp: 无法解析 --ref: $REF" >&2; exit 2; }
fi

mkdir -p "$ROOT/tmp"
rm -rf -- "$RUN_DIR"
mkdir -p "$RUN_DIR"
chmod 700 "$RUN_DIR"
RUN_DIR_CREATED=1

# ---------------------------------------------------------------------------
# 部署独立临时演示栈（默认模式）
# ---------------------------------------------------------------------------
if [ "$REUSE" -eq 0 ]; then
  log "部署独立临时演示栈：项目 ${PROJECT_NAME}，端口 ${CENTER_PORT}/${CONNECTOR_PORTS}，ref ${REF}（仅已提交内容）"
  log "部署日志：${RUN_DIR}/deploy.log"
  DEPLOYED=1
  if ! ( umask 077; bash "$ROOT/scripts/demo.sh" deploy \
      --dir "$PARENT" --project-name "$PROJECT_NAME" \
      --center-port "$CENTER_PORT" --connector-ports "$CONNECTOR_PORTS" --ref "$REF" ) >"$RUN_DIR/deploy.log" 2>&1; then
    warn "部署失败，最近日志（已脱敏）："
    tail -n 25 "$RUN_DIR/deploy.log" 2>/dev/null | redact_stream >&2 || true
    printf 'e2e-mcp: 演示栈部署失败；完整日志见 %s/deploy.log\n' "$RUN_DIR" >&2
    exit 1
  fi
  chmod 600 "$RUN_DIR/deploy.log" 2>/dev/null || true
  ok "独立临时演示栈已就绪: ${TARGET}"
else
  log "复用已有独立演示部署: ${TARGET}（项目 ${PROJECT_NAME}，端口 ${CENTER_PORT}/${CONNECTOR_PORTS}）"
fi

INFO_FILE="$TARGET/app/tmp/demo/demo-info.json"
[ -f "$INFO_FILE" ] || { echo "e2e-mcp: 部署完成但缺少 $INFO_FILE" >&2; exit 1; }

# ---------------------------------------------------------------------------
# 从部署快照构建 MCP 二进制并运行实栈验证
# ---------------------------------------------------------------------------
log "从部署快照构建 feedstock-mcp（${TARGET}/app）..."
if ! ( cd "$TARGET/app" && go build -o "$RUN_DIR/feedstock-mcp" ./src/cmd/feedstock-mcp ); then
  echo "e2e-mcp: 从部署快照构建 MCP 二进制失败" >&2
  exit 1
fi
chmod 700 "$RUN_DIR/feedstock-mcp"
_bin_version="$("$RUN_DIR/feedstock-mcp" --version 2>/dev/null || true)"
log "MCP 二进制就绪：${_bin_version:-（未知版本）}"

log "运行实栈验证（真实中心/连接器/PAT/ticket）..."
set +e
python3 "$ROOT/tests/mcp/e2e_real.py" \
  --demo-info "$INFO_FILE" \
  --mcp-bin "$RUN_DIR/feedstock-mcp" \
  --run-dir "$RUN_DIR" \
  --target "$TARGET" \
  --project "$PROJECT_NAME" \
  --center-port "$CENTER_PORT" \
  --connector-ports "$CONNECTOR_PORTS"
rc=$?
set -e
if [ "$rc" -eq 0 ]; then
  SUCCESS=1
fi
exit "$rc"

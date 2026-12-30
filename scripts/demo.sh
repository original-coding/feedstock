#!/usr/bin/env bash
# feedstock 人工验收环境：单脚本 CLI（一键部署 + 日常管理 + 帮助）。
#
# 与开发环节解耦：人工验收环境默认部署在项目 tmp/acceptance/feedstock-demo，运行的是提交快照（默认 main）；
# 独立 Compose 项目/网络/端口/镜像/卷/连接器容器，开发栈（feedstock、8443/9443,9444、e2e）可同时运行。
# 独立部署用快照内 docker/connector.Dockerfile 构建 Go 连接器镜像（不要求宿主机 Go/Node）；
# 部署后目标目录只有一个管理脚本 <target>/demo.sh；访问地址、账号与命令均通过 ./demo.sh --help 给出。
#
# 快速开始：
#   bash scripts/demo.sh --help
#   bash scripts/demo.sh deploy                 # 默认部署到 tmp/acceptance/feedstock-demo
#   cd tmp/acceptance/feedstock-demo && ./demo.sh --help
#
# 完整文档：docs/demo-deploy.md
set -euo pipefail

# 部署脚本自身不依赖开发工具链；目标目录内脚本也不会加载开发工作区 tmp/.toolchain。
export FEEDSTOCK_SKIP_TOOLCHAIN=1

SCRIPT_PATH="$(readlink -f "${BASH_SOURCE[0]}" 2>/dev/null || printf '%s' "${BASH_SOURCE[0]}")"
SCRIPT_DIR="$(cd "$(dirname "$SCRIPT_PATH")" && pwd -P)"
SELF_TARGET=""
IN_TARGET=0
ROOT=""
DEFAULT_PARENT=""
if [ -f "$SCRIPT_DIR/deploy.env" ] && [ -d "$SCRIPT_DIR/app" ]; then
  SELF_TARGET="$SCRIPT_DIR"
  IN_TARGET=1
else
  ROOT="$(cd "$SCRIPT_DIR/.." && pwd -P)"
  DEFAULT_PARENT="$ROOT/tmp/acceptance"
fi

TARGET_ARG="${DEMO_DIR:-}"
TARGET_POS=""
REF="main"
CENTER_PORT="8543"
CONNECTOR_PORTS="9543,9544"
CONNECTOR_MCP_PORTS="9545,9546"
PROJECT_NAME="feedstock-demo"
NO_BUILD=0
FORCE=0
VOLUMES=0
PURGE=0
LOG_SERVICE="center"
LOG_LINES="100"
REMOVE=0
NO_PROXY=0
PRINT_ONLY=0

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

# Docker CLI 配置目录：~/.docker 不可写时（只读 HOME 等）自动改用可写目录。
ensure_docker_config() {
  if [ -n "${DOCKER_CONFIG:-}" ]; then
    mkdir -p "$DOCKER_CONFIG" 2>/dev/null || true
    return 0
  fi
  local def="${HOME:-/root}/.docker" need=0
  if [ ! -d "$def" ]; then
    mkdir -p "$def" 2>/dev/null || need=1
  fi
  if [ -d "$def" ] && { [ ! -w "$def" ] || { [ -d "$def/buildx" ] && [ ! -w "$def/buildx" ]; }; }; then
    need=1
  fi
  if [ "$need" -eq 1 ]; then
    if [ -n "$SELF_TARGET" ]; then
      export DOCKER_CONFIG="$SELF_TARGET/.deploy/docker-config"
    else
      export DOCKER_CONFIG="$ROOT/tmp/docker-config"
    fi
    mkdir -p "$DOCKER_CONFIG" 2>/dev/null || true
  fi
}

# 读取部署目录 deploy.env 中的值（不 source 整个文件，供帮助/只读展示）。
target_var() {
  local t="$1" k="$2"
  (
    set -a
    # shellcheck disable=SC1091
    source "$t/deploy.env" 2>/dev/null || true
    set +a
    printf '%s' "${!k:-}"
  )
}

load_target_env() {
  TARGET="$1"
  set -a
  # shellcheck disable=SC1091
  source "$TARGET/deploy.env"
  set +a
  APP_DIR="$TARGET/app"
  PS_SETUP="$APP_DIR/scripts/windows-demo-setup.ps1"
  IFS=',' read -r CONNECTOR_PORT_1 CONNECTOR_PORT_2 _conn_rest <<< "${DEMO_CONNECTOR_PORTS:-9543,9544}"
  unset _conn_rest
  IFS=',' read -r CONNECTOR_MCP_PORT_1 CONNECTOR_MCP_PORT_2 _mcp_rest <<< "${DEMO_CONNECTOR_MCP_PORTS:-9545,9546}"
  unset _mcp_rest
}

resolve_target() {
  local t="${TARGET_ARG:-${SELF_TARGET:-}}"
  [ -n "$t" ] || die "未指定部署目录：请加 --dir <目录>（或在部署目录中运行 ./demo.sh）"
  [ -d "$t" ] || die "部署目录不存在: $t"
  t="$(cd "$t" && pwd -P)"
  [ -f "$t/deploy.env" ] || die "目录不是独立演示部署（缺少 deploy.env）: $t"
  printf '%s' "$t"
}

print_accounts() {
  cat <<'EOF'
    admin / DemoAdmin123                  系统管理员
    zhangwei / DemoUser123                张伟（运营负责人 / 资源所有者）
    lina / DemoUser123                    李娜（运营分析 / 普通用户）
    wangqiang / DemoUser123               王强（研发负责人 / 资源所有者）
    chenjing / DemoUser123                陈静（市场专员 / 普通用户）
EOF
}

print_help() {
  local target="" center="8543" conns="9543,9544" mcp_ports="9545,9546" url="https://localhost:8543" version="（尚未部署）" ca="<部署目录>/app/docker/certs/test-ca.crt" deployed=0
  if [ -n "$SELF_TARGET" ]; then
    target="$SELF_TARGET"
  elif [ -n "$TARGET_ARG" ] && [ -f "${TARGET_ARG}/deploy.env" ]; then
    target="$(cd "$TARGET_ARG" && pwd -P)"
  fi
  if [ -n "$target" ] && [ -f "$target/deploy.env" ]; then
    deployed=1
    center="$(target_var "$target" CENTER_PORT)"; center="${center:-8543}"
    conns="$(target_var "$target" DEMO_CONNECTOR_PORTS)"; conns="${conns:-9543,9544}"
    mcp_ports="$(target_var "$target" DEMO_CONNECTOR_MCP_PORTS)"; mcp_ports="${mcp_ports:-9545,9546}"
    url="$(target_var "$target" WEB_ORIGIN)"; url="${url:-https://localhost:${center}}"
    version="$(target_var "$target" DEPLOY_REF)@$(target_var "$target" DEPLOY_COMMIT)"
    ca="$target/app/docker/certs/test-ca.crt"
  fi
  local ps_hint="powershell -NoProfile -ExecutionPolicy Bypass -File \"<部署目录>\\app\\scripts\\windows-demo-setup.ps1\" -CenterPort ${center} -ConnectorPorts ${conns}"
  if [ "$deployed" -eq 1 ]; then
    if command -v wslpath >/dev/null 2>&1; then
      local winapp; winapp="$(wslpath -w "$target/app/scripts/windows-demo-setup.ps1" 2>/dev/null || true)"
      [ -n "$winapp" ] && ps_hint="powershell -NoProfile -ExecutionPolicy Bypass -Command \"& '${winapp}' -CenterPort ${center} -ConnectorPorts ${conns}\""
    fi
  fi
  cat <<EOF
feedstock 人工验收环境 — 单脚本部署与管理

用法:
  ./demo.sh <命令> [选项]             # 在部署目录内（自动读取本目录 deploy.env）
  bash scripts/demo.sh <命令> [选项]  # 在开发仓库 scripts/ 下（用于 deploy / 指定 --dir 管理）
  ./demo.sh --help                    # 显示本帮助（含当前访问地址与账号）

当前部署 / 默认演示:
  部署目录:   ${target:-（未指定；默认部署到 tmp/acceptance/feedstock-demo）}
  部署版本:   ${version}
  访问地址:   ${url}/
  端口:       中心 ${center}；连接器 HTTPS ${conns}；本地 MCP HTTP 回环 ${mcp_ports:-9545,9546}（开发栈保留 8443/9443,9444 与 MCP 9445,9446；演示禁止使用这些端口）
  演示账号:
$(print_accounts)
  CA 证书:    ${ca}（固定测试 CA；Windows 安装一次即可，无需重复安装）
  账号/地址:  ./demo.sh info（单独输出访问地址与演示账号；脚本/演示时可随时查看）
  召回评测:  ./demo.sh eval（语义召回：Recall@1/3/5/10、MRR、nDCG@10、反例与参数扫描；见 app/docs/semantic-recall.md）
  Windows:    ./demo.sh windows  （WSL 内调用 PowerShell 检查 CA 与端口；也可手动运行）
              ${ps_hint}

命令:
  deploy      部署/更新人工验收环境到指定目录（须在开发仓库执行）
                （在目标目录内用提交快照构建中心/embedding 镜像，并用快照 docker/connector.Dockerfile 构建
                 Go 连接器镜像；不要求目标机/宿主机 Go 或 Node）
                选项: --dir <目录>（或位置参数）  部署父目录（默认 tmp/acceptance；实际环境目录为 <父目录>/<project-name>）
                      --ref <git-ref>             部署提交，默认 main（只含已提交内容）
                      --center-port <port>         中心端口，默认 8543
                      --connector-ports <a,b>      两个连接器 HTTPS 端口，默认 9543,9544
                      --connector-mcp-ports <a,b>  两个连接器本地 MCP HTTP 回环端口，默认 9545,9546（须与 HTTPS/中心端口不同）
                      --project-name <name>        Compose 项目/网络/镜像/连接器前缀，默认 feedstock-demo
                      --no-build                  复用已有镜像（连接器镜像缺失时仍会按需构建）
                      --force                     允许写入非空且非既有演示部署的目录
  info        单独输出访问地址与演示账号（便于演示时直接查看/复制；不含健康检查与日志）
                选项: --dir <目录>
  eval        语义检索召回率评测（纯 live API）：Recall@1/3/5/10、strict@5、MRR、nDCG@10、候选 Recall@100、反例、分类别 + 参数扫描
                选项: --dir <目录>  --queries <查询集.json>  --search-mode <semantic|hybrid|keyword>（默认 semantic）
                      --min-recall <0-1>（默认 0.95）  --max-negative-hits <n>（默认 2）
                      --sweep <rrf_k=2,5,20,60;lexical_weight=0.5,1,2;...>  --no-sweep
                      --param <key=value>  --bootstrap <n>  --json-out <文件>  --concurrency <n>
                （默认查询集 tests/semantic-recall/queries-demo.json；全部参数通过 /search 查询参数传递；真实语料可替换/扩充）
  status      查看部署状态、访问地址、账号、健康检查与容器
                选项: --dir <目录>
  up          重置演示数据并重启（约 1-2 分钟；固定测试 CA 不变，无需重装信任）
                选项: --dir <目录>  --no-build
  down        停止演示环境
                选项: --dir <目录>  --volumes（删除数据卷）  --purge（清理运行期文件）
  logs        查看容器日志
                选项: --dir <目录>  --service <center|db|embedding|connector-zhangwei|connector-wangqiang>  --lines <n>
                （也可位置参数：logs center 100）
  windows     检查/安装 Windows 固定测试 CA，并验证 Windows -> WSL 的演示端口与 HTTPS
                选项: --dir <目录>  --remove（卸载 CA 与 portproxy）  --no-portproxy  --print（只打印命令）
  help        显示本帮助

示例:
  # 1) 在开发仓库一键部署人工验收环境（默认父目录 tmp/acceptance；默认独立端口 8543 / HTTPS 9543,9544 / MCP 9545,9546）
  bash scripts/demo.sh deploy --dir tmp/acceptance

  # 2) 部署后的日常管理（目录内）
  cd tmp/acceptance/feedstock-demo
  ./demo.sh --help
  ./demo.sh info
  ./demo.sh eval
  ./demo.sh status
  ./demo.sh up
  ./demo.sh down --volumes --purge
  ./demo.sh logs --service center --lines 100
  ./demo.sh windows

  # 3) 开发迭代并提交后，更新演示（会重置演示数据；短暂中断）
  bash scripts/demo.sh deploy --dir tmp/acceptance

  # 4) 也可以从任意目录用 --dir 管理
  bash tmp/acceptance/feedstock-demo/demo.sh status
  bash tmp/acceptance/feedstock-demo/demo.sh --help

隔离说明:
  - 目标目录自包含：app/ 为提交快照，运行期在 app/tmp/；不挂载开发工作区；不自动跟随开发改动（更新需重新 deploy）。
  - 默认独立标识: Compose 项目/网络 feedstock-demo；端口 ${center}/${conns}（MCP 回环 ${mcp_ports:-9545,9546}）；镜像 feedstock-demo-*:<sha>（中心、embedding 与连接器）；
    数据卷 feedstock-demo_*；连接器容器 feedstock-demo-connector-*（Go 连接器镜像，host 网络）。
  - 开发栈/E2E 默认: Compose 项目 feedstock；端口 8443/9443,9444（MCP 回环 9445,9446）；镜像 feedstock-*:local；可同时运行。
  - 人工验收环境默认位于项目 tmp/acceptance/feedstock-demo，也可放在仓库外目录；禁止使用开发默认端口 8443/9443,9444 与项目名 feedstock（脚本会拒绝）。
  - 重部署会先停旧演示并重置数据；零中断可用新目录 + 其他空闲端口/项目名切换。
  - 完整文档: docs/demo-deploy.md；部署目录内: DEPLOY-INFO.md、app/docs/demo-deploy.md。
EOF
}

stop_existing_target() {
  local t="$1"
  if [ -f "$t/bin/demo-down.sh" ]; then
    bash "$t/bin/demo-down.sh" --volumes --purge >/dev/null 2>&1 || warn "旧演示部署停止返回非零（继续部署）"
  elif [ -f "$t/demo.sh" ] && [ -f "$t/app/scripts/demo-down.sh" ]; then
    bash "$t/demo.sh" down --dir "$t" --volumes --purge >/dev/null 2>&1 || warn "旧演示部署停止返回非零（继续部署）"
  elif [ -f "$t/app/scripts/demo-down.sh" ]; then
    (
      set -a
      # shellcheck disable=SC1091
      source "$t/deploy.env"
      set +a
      export FEEDSTOCK_DEPLOYED=1 FEEDSTOCK_SKIP_TOOLCHAIN=1
      bash "$t/app/scripts/demo-down.sh" --volumes --purge
    ) >/dev/null 2>&1 || warn "旧演示部署（中断残留）停止返回非零（继续部署）"
  fi
}

cmd_deploy() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --dir) TARGET_ARG="${2:?--dir 需要目录}"; shift 2 ;;
      --dir=*) TARGET_ARG="${1#--dir=}"; shift ;;
      --ref) REF="${2:?--ref 需要参数}"; shift 2 ;;
      --ref=*) REF="${1#--ref=}"; shift ;;
      --center-port) CENTER_PORT="${2:?--center-port 需要端口}"; shift 2 ;;
      --center-port=*) CENTER_PORT="${1#--center-port=}"; shift ;;
      --connector-ports) CONNECTOR_PORTS="${2:?--connector-ports 需要端口}"; shift 2 ;;
      --connector-ports=*) CONNECTOR_PORTS="${1#--connector-ports=}"; shift ;;
      --connector-mcp-ports) CONNECTOR_MCP_PORTS="${2:?--connector-mcp-ports 需要端口}"; shift 2 ;;
      --connector-mcp-ports=*) CONNECTOR_MCP_PORTS="${1#--connector-mcp-ports=}"; shift ;;
      --project-name) PROJECT_NAME="${2:?--project-name 需要名称}"; shift 2 ;;
      --project-name=*) PROJECT_NAME="${1#--project-name=}"; shift ;;
      --no-build) NO_BUILD=1; shift ;;
      --force) FORCE=1; shift ;;
      -h|--help) print_help; exit 0 ;;
      -*) die "deploy 未知参数: $1（见 ./demo.sh --help）" ;;
      *)
        if [ -n "$TARGET_POS" ]; then die "deploy 只能指定一个部署父目录"; fi
        TARGET_POS="$1"; shift ;;
    esac
  done
  [ -n "$TARGET_ARG" ] || TARGET_ARG="$TARGET_POS"
  [ -n "$TARGET_ARG" ] || TARGET_ARG="$DEFAULT_PARENT"
  [ "$IN_TARGET" -eq 0 ] || die "deploy 请在开发仓库执行：bash scripts/demo.sh deploy --dir <目录>"

  require_cmd git docker openssl curl python3
  ensure_docker_config
  docker info >/dev/null 2>&1 || die "无法连接 Docker daemon；请确认 Docker 已启动"

  # ---- 参数校验（强制与开发默认隔离）----
  if ! [[ "$PROJECT_NAME" =~ ^[a-z0-9][a-z0-9_.-]*$ ]]; then
    die "--project-name 只能使用小写字母、数字、.、_、-，且以字母/数字开头: $PROJECT_NAME"
  fi
  if [ "$PROJECT_NAME" = "feedstock" ]; then
    die "--project-name 不能使用开发栈保留的 feedstock；请使用独立项目名（默认 feedstock-demo）"
  fi
  if ! [[ "$CENTER_PORT" =~ ^[0-9]+$ ]] || [ "$CENTER_PORT" -lt 1 ] || [ "$CENTER_PORT" -gt 65535 ]; then
    die "--center-port 非法: $CENTER_PORT"
  fi
  IFS=',' read -r -a _cports <<< "$CONNECTOR_PORTS"
  if [ "${#_cports[@]}" -ne 2 ]; then
    die "--connector-ports 需要两个逗号分隔端口（张伟、王强），例如 9543,9544"
  fi
  for _p in "${_cports[@]}"; do
    if ! [[ "$_p" =~ ^[0-9]+$ ]] || [ "$_p" -lt 1 ] || [ "$_p" -gt 65535 ]; then
      die "连接器端口非法: $_p"
    fi
    if [ "$_p" = "$CENTER_PORT" ]; then die "连接器端口不能与中心端口相同: $_p"; fi
  done
  if [ "${_cports[0]}" = "${_cports[1]}" ]; then die "两个连接器端口不能相同: $CONNECTOR_PORTS"; fi
  CONNECTOR_PORT_1="${_cports[0]}"
  CONNECTOR_PORT_2="${_cports[1]}"
  unset _p _cports
  CONNECTOR_PORTS="${CONNECTOR_PORT_1},${CONNECTOR_PORT_2}"
  IFS=',' read -r -a _mcports <<< "$CONNECTOR_MCP_PORTS"
  if [ "${#_mcports[@]}" -ne 2 ]; then
    die "--connector-mcp-ports 需要两个逗号分隔端口（张伟、王强），例如 9545,9546"
  fi
  for _p in "${_mcports[@]}"; do
    if ! [[ "$_p" =~ ^[0-9]+$ ]] || [ "$_p" -lt 1 ] || [ "$_p" -gt 65535 ]; then
      die "连接器 MCP 端口非法: $_p"
    fi
    case "$_p" in
      "$CENTER_PORT"|"$CONNECTOR_PORT_1"|"$CONNECTOR_PORT_2")
        die "连接器 MCP 端口不能与中心/连接器 HTTPS 端口相同: $_p（MCP=${CONNECTOR_MCP_PORTS}，中心=${CENTER_PORT}，HTTPS=${CONNECTOR_PORTS}）" ;;
    esac
  done
  if [ "${_mcports[0]}" = "${_mcports[1]}" ]; then die "两个连接器 MCP 端口不能相同: $CONNECTOR_MCP_PORTS"; fi
  CONNECTOR_MCP_PORT_1="${_mcports[0]}"
  CONNECTOR_MCP_PORT_2="${_mcports[1]}"
  unset _p _mcports
  CONNECTOR_MCP_PORTS="${CONNECTOR_MCP_PORT_1},${CONNECTOR_MCP_PORT_2}"
  for _p in "$CENTER_PORT" "$CONNECTOR_PORT_1" "$CONNECTOR_PORT_2" "$CONNECTOR_MCP_PORT_1" "$CONNECTOR_MCP_PORT_2"; do
    case "$_p" in
      8443|9443|9444|9445|9446)
        die "演示部署必须使用独立端口，不能使用开发栈默认端口 $_p（开发栈/E2E 使用 8443/9443,9444 与 MCP 9445,9446）；请使用默认 8543/9543,9544 与 MCP 9545,9546 或其他空闲端口" ;;
    esac
  done
  unset _p

  # ---- 目标目录校验 ----
  # --dir 是父目录；实际环境目录为 <父目录>/<project-name>，避免把环境资源直接展开到父目录。
  ROOT_REAL="$(cd "$ROOT" && pwd -P)"
  mkdir -p "$TARGET_ARG"
  PARENT="$(cd "$TARGET_ARG" && pwd -P)"
  case "$PARENT/" in
    "$ROOT_REAL"/tmp/*|"$ROOT_REAL"/tmp) ;;
    "$ROOT_REAL"/*) die "部署父目录只能位于仓库 tmp/ 下（例如 tmp/acceptance）或仓库外；不能使用开发仓库其他路径" ;;
  esac
  TARGET="$PARENT/$PROJECT_NAME"
  [ "$TARGET" != "/" ] || die "目标目录不能是 /"
  EXISTING_DEPLOY=0
  if [ -f "$TARGET/deploy.env" ]; then
    EXISTING_DEPLOY=1
  elif [ -n "$(ls -A "$TARGET" 2>/dev/null || true)" ] && [ "$FORCE" -ne 1 ]; then
    die "目标目录非空且不是既有演示部署: $TARGET（如确认覆盖请加 --force，或换一个空目录）"
  fi

  # ---- 提交快照 ----
  COMMIT_FULL="$(git -C "$ROOT" rev-parse --verify "${REF}^{commit}" 2>/dev/null || true)"
  [ -n "$COMMIT_FULL" ] || die "无法解析 git 引用: $REF（请在 feedstock 仓库内运行）"
  COMMIT_SHORT="$(git -C "$ROOT" rev-parse --short=9 "$COMMIT_FULL")"
  log "部署来源: ${REF}@${COMMIT_SHORT}（只含已提交内容；开发工作区未提交改动不会进入演示）"
  log "目标目录: ${TARGET}"
  CENTER_IMAGE="${PROJECT_NAME}-center:${COMMIT_SHORT}"
  EMBEDDING_IMAGE="${PROJECT_NAME}-embedding:${COMMIT_SHORT}"
  CONNECTOR_IMAGE="${PROJECT_NAME}-connector:${COMMIT_SHORT}"
  CONNECTOR_PREFIX="${PROJECT_NAME}-connector"
  WEB_ORIGIN="https://localhost:${CENTER_PORT}"

  if [ "$EXISTING_DEPLOY" -eq 1 ]; then
    log "停止目标目录中的旧演示部署..."
    stop_existing_target "$TARGET"
  fi

  # 端口占用检查（避免与开发栈/其他演示冲突）。
  if command -v ss >/dev/null 2>&1; then
    _occupied=""
    for _p in "$CENTER_PORT" "$CONNECTOR_PORT_1" "$CONNECTOR_PORT_2" "$CONNECTOR_MCP_PORT_1" "$CONNECTOR_MCP_PORT_2"; do
      if ss -ltn 2>/dev/null | awk '{print $4}' | grep -qE "[:.]${_p}$"; then _occupied="${_occupied} ${_p}"; fi
    done
    if [ -n "$_occupied" ]; then
      die "以下宿主端口已被占用:${_occupied}（开发栈默认使用 8443/9443,9444 与 MCP 9445,9446；可直接改用空闲端口，或先停止占用进程/旧演示）"
    fi
    unset _p _occupied
  fi

  rm -rf "$TARGET/app" "$TARGET/bin" "$TARGET/demo.sh" "$TARGET/DEPLOY-INFO.md"
  mkdir -p "$TARGET/app" "$TARGET/.deploy"
  git -C "$ROOT" archive --format=tar "$COMMIT_FULL" | tar -xf - -C "$TARGET/app"
  [ -f "$TARGET/app/scripts/demo-up.sh" ] || die "快照缺少 scripts/demo-up.sh；请确认 --ref 指向包含演示部署能力的提交"
  [ -f "$TARGET/app/docker/connector.Dockerfile" ] || die "快照缺少 docker/connector.Dockerfile；独立演示连接器镜像需要快照内 Go 多阶段 Dockerfile"
  ok "已导出代码快照: ${TARGET}/app（${COMMIT_SHORT}）"

  {
    printf '# feedstock 独立演示部署配置（由 scripts/demo.sh deploy 生成；非秘密；请勿提交）\n'
    printf 'FEEDSTOCK_DEPLOYED=1\n'
    printf 'TARGET_DIR=%q\n' "$TARGET"
    printf 'DEPLOY_REF=%q\n' "$REF"
    printf 'DEPLOY_COMMIT=%q\n' "$COMMIT_FULL"
    printf 'COMPOSE_PROJECT_NAME=%q\n' "$PROJECT_NAME"
    printf 'COMPOSE_NETWORK=%q\n' "$PROJECT_NAME"
    printf 'CENTER_PORT=%q\n' "$CENTER_PORT"
    printf 'WEB_ORIGIN=%q\n' "$WEB_ORIGIN"
    printf 'CONNECTOR_CONTAINER_PREFIX=%q\n' "$CONNECTOR_PREFIX"
    printf 'DEMO_CONNECTOR_PORTS=%q\n' "$CONNECTOR_PORTS"
    printf 'DEMO_CONNECTOR_MCP_PORTS=%q\n' "$CONNECTOR_MCP_PORTS"
    printf 'CENTER_IMAGE=%q\n' "$CENTER_IMAGE"
    printf 'EMBEDDING_IMAGE=%q\n' "$EMBEDDING_IMAGE"
    printf 'CONNECTOR_IMAGE=%q\n' "$CONNECTOR_IMAGE"
  } >"$TARGET/deploy.env"
  chmod 0644 "$TARGET/deploy.env"

  # ---- 在目标目录内构建并启动（不引用开发工作区）----
  log "在目标目录构建并启动独立演示栈（Compose 项目 ${PROJECT_NAME}，端口 ${CENTER_PORT} / HTTPS ${CONNECTOR_PORTS} / MCP ${CONNECTOR_MCP_PORTS}）..."
  local deployed_env=(
    FEEDSTOCK_DEPLOYED=1
    FEEDSTOCK_SKIP_TOOLCHAIN=1
    DEPLOY_REF="$REF"
    DEPLOY_COMMIT="$COMMIT_FULL"
    COMPOSE_PROJECT_NAME="$PROJECT_NAME"
    COMPOSE_NETWORK="$PROJECT_NAME"
    CONNECTOR_CONTAINER_PREFIX="$CONNECTOR_PREFIX"
    DEMO_CONNECTOR_PORTS="$CONNECTOR_PORTS"
    DEMO_CONNECTOR_MCP_PORTS="$CONNECTOR_MCP_PORTS"
    CENTER_PORT="$CENTER_PORT"
    WEB_ORIGIN="$WEB_ORIGIN"
    CENTER_IMAGE="$CENTER_IMAGE"
    EMBEDDING_IMAGE="$EMBEDDING_IMAGE"
    CONNECTOR_IMAGE="$CONNECTOR_IMAGE"
  )
  if [ "$NO_BUILD" -eq 1 ]; then
    env "${deployed_env[@]}" bash "$TARGET/app/scripts/demo-up.sh" --no-build
  else
    env "${deployed_env[@]}" bash "$TARGET/app/scripts/demo-up.sh"
  fi

  # ---- 目标目录只放一个管理脚本（本脚本副本）----
  cp "$SCRIPT_PATH" "$TARGET/demo.sh"
  chmod 0755 "$TARGET/demo.sh"

  DEPLOYED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  cat >"$TARGET/.deploy/manifest" <<EOF
target=${TARGET}
ref=${REF}
commit=${COMMIT_FULL}
short_commit=${COMMIT_SHORT}
deployed_at=${DEPLOYED_AT}
compose_project=${PROJECT_NAME}
compose_network=${PROJECT_NAME}
center_port=${CENTER_PORT}
connector_ports=${CONNECTOR_PORTS}
connector_mcp_ports=${CONNECTOR_MCP_PORTS}
connector_prefix=${CONNECTOR_PREFIX}
center_image=${CENTER_IMAGE}
embedding_image=${EMBEDDING_IMAGE}
connector_image=${CONNECTOR_IMAGE}
ca_sha256=$(sha256sum "$TARGET/app/docker/certs/test-ca.crt" | awk '{print $1}')
EOF
  chmod 0644 "$TARGET/.deploy/manifest"

  cat >"$TARGET/DEPLOY-INFO.md" <<EOF
# feedstock 独立演示部署

> 由 \`scripts/demo.sh deploy\` 生成；**目标目录自包含，不依赖开发工作区**，可长期运行，开发可继续迭代。
> 访问地址、演示账号与完整命令请看：\`cd ${TARGET} && ./demo.sh --help\`。

- **访问地址**：${WEB_ORIGIN}/
- **演示账号**：\`admin / DemoAdmin123\`；\`zhangwei / lina / wangqiang / chenjing\` 均为 \`DemoUser123\`
- **部署版本**：\`${REF}@${COMMIT_SHORT}\`（${DEPLOYED_AT}）
- **演示目录**：\`${TARGET}\`（\`app/\` 为代码快照；\`deploy.env\` 为配置；运行期在 \`app/tmp/\`）
- **隔离标识**：Compose 项目/网络 \`${PROJECT_NAME}\`；镜像 \`${CENTER_IMAGE}\` / \`${EMBEDDING_IMAGE}\` / \`${CONNECTOR_IMAGE}\`；连接器 \`${CONNECTOR_PREFIX}-zhangwei/wangqiang\`（HTTPS 端口 ${CONNECTOR_PORTS}，本地 MCP HTTP 回环 ${CONNECTOR_MCP_PORTS}）；卷 \`${PROJECT_NAME}_pgdata\`、\`${PROJECT_NAME}_center-data\`
- **测试 CA**：\`${TARGET}/app/docker/certs/test-ca.crt\`（固定测试 CA，与开发/演示环境相同，Windows 无需重装）

## 单脚本管理

\`\`\`bash
cd ${TARGET}
./demo.sh --help                          # 访问地址、账号、命令与选项
./demo.sh info                            # 单独输出访问地址与演示账号
./demo.sh eval                            # 语义召回率评测（Recall@1/3/5/10、MRR、nDCG@10、反例 + 参数扫描）
./demo.sh status                          # 健康检查 + 容器状态
./demo.sh up                              # 重置演示数据并重启（CA 不变）
./demo.sh down                            # 停止（保留数据卷）
./demo.sh down --volumes --purge          # 停止并清理数据
./demo.sh logs --service center --lines 100
./demo.sh windows                         # Windows CA/端口检查（WSL 调 PowerShell）
\`\`\`

## 更新与重部署

在开发仓库提交后重新执行（默认部署 \`main\` 已提交快照，不含未提交改动）：

\`\`\`bash
bash scripts/demo.sh deploy --dir ${TARGET}
\`\`\`

重部署会先停旧演示并重置演示数据（短暂中断）；需要零中断时部署到新目录并改用其他空闲端口/项目名，再切流。

## 与开发并存

开发栈/E2E 默认 Compose 项目 \`feedstock\`、端口 8443/9443,9444（MCP 回环 9445,9446）、镜像 \`feedstock-*:local\`、连接器 \`feedstock-dev-demo-connector-*\`；独立演示默认 \`feedstock-demo\`、8543/9543,9544（MCP 回环 9545,9546）、\`feedstock-demo-*\`、\`feedstock-demo-connector-*\`，可同时运行、互不影响。

更多：\`app/docs/demo-deploy.md\`、\`app/docs/demo.md\`；数据摘要 \`app/tmp/demo/DEMO-SUMMARY.md\`。
EOF
  chmod 0644 "$TARGET/DEPLOY-INFO.md"

  cat >&2 <<EOF

feedstock 独立演示部署完成：
  目录       ${TARGET}
  版本       ${REF}@${COMMIT_SHORT}
  访问地址   ${WEB_ORIGIN}/
  演示账号   admin / DemoAdmin123；zhangwei、lina、wangqiang、chenjing / DemoUser123
  隔离       project=${PROJECT_NAME} network=${PROJECT_NAME} center=${CENTER_PORT} connectors=${CONNECTOR_PORTS} mcp=${CONNECTOR_MCP_PORTS}
             镜像 ${CENTER_IMAGE} / ${EMBEDDING_IMAGE} / ${CONNECTOR_IMAGE}；连接器容器 ${CONNECTOR_PREFIX}-*
             （开发栈默认 project=feedstock、端口 8443/9443,9444、MCP 9445,9446，可同时运行）
  CA 证书    ${TARGET}/app/docker/certs/test-ca.crt（固定测试 CA；Windows 无需重装）
  帮助       在部署目录运行：./demo.sh --help
  管理       ./demo.sh status | up | down --volumes --purge | logs | windows | eval
  部署文档   ${TARGET}/DEPLOY-INFO.md、${TARGET}/app/docs/demo-deploy.md
EOF
  ok "独立演示部署完成"
}

cmd_info() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --dir) TARGET_ARG="${2:?--dir 需要目录}"; shift 2 ;;
      --dir=*) TARGET_ARG="${1#--dir=}"; shift ;;
      -h|--help) print_help; exit 0 ;;
      *) die "info 未知参数: $1（见 ./demo.sh --help）" ;;
    esac
  done
  local target="" deployed=0 url="https://localhost:8543"
  if [ -n "$TARGET_ARG" ]; then
    [ -d "$TARGET_ARG" ] || die "部署目录不存在: $TARGET_ARG"
    target="$(cd "$TARGET_ARG" && pwd -P)"
    [ -f "$target/deploy.env" ] || die "目录不是独立演示部署（缺少 deploy.env）: $target"
    deployed=1
  elif [ -n "$SELF_TARGET" ]; then
    target="$SELF_TARGET"
    deployed=1
  fi
  if [ "$deployed" -eq 1 ]; then
    load_target_env "$target"
    url="$WEB_ORIGIN"
  fi
  printf '访问地址: %s/\n' "$url"
  printf '演示账号:\n'
  print_accounts | sed 's/^    /  /'
  if [ "$deployed" -eq 0 ]; then
    printf '(以上为默认值；在部署目录内运行 ./demo.sh info 或加 --dir <目录> 查看实际访问地址)\n' >&2
  fi
}

cmd_eval() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --dir) TARGET_ARG="${2:?--dir 需要目录}"; shift 2 ;;
      --dir=*) TARGET_ARG="${1#--dir=}"; shift ;;
      -h|--help) print_help; exit 0 ;;
      *) break ;;
    esac
  done
  require_cmd python3
  local target; target="$(resolve_target)"
  load_target_env "$target"
  local eval_script="$APP_DIR/scripts/semantic-recall-eval.py"
  [ -f "$eval_script" ] || die "缺少评测脚本 $eval_script；请先重新部署以更新目标目录快照"
  exec python3 "$eval_script" --dir "$target" "$@"
}

cmd_status() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --dir) TARGET_ARG="${2:?--dir 需要目录}"; shift 2 ;;
      --dir=*) TARGET_ARG="${1#--dir=}"; shift ;;
      -h|--help) print_help; exit 0 ;;
      *) die "status 未知参数: $1（见 ./demo.sh --help）" ;;
    esac
  done
  require_cmd docker curl
  ensure_docker_config
  local target; target="$(resolve_target)"
  load_target_env "$target"
  echo "feedstock 独立演示部署"
  echo "  目录:       ${TARGET}"
  echo "  版本:       ${DEPLOY_REF}@${DEPLOY_COMMIT}"
  echo "  访问地址:   ${WEB_ORIGIN}/"
  echo "  演示账号:"
  print_accounts
  echo "  端口:       中心 ${CENTER_PORT}；连接器 HTTPS ${CONNECTOR_PORT_1},${CONNECTOR_PORT_2}；本地 MCP HTTP 回环 ${CONNECTOR_MCP_PORT_1:-9545},${CONNECTOR_MCP_PORT_2:-9546}"
  echo "  项目/网络:  ${COMPOSE_PROJECT_NAME} / ${COMPOSE_NETWORK}"
  echo "  连接器容器: ${CONNECTOR_CONTAINER_PREFIX}-zhangwei / ${CONNECTOR_CONTAINER_PREFIX}-wangqiang"
  echo "  连接器镜像: ${CONNECTOR_IMAGE:-（未记录）}"
  echo "  CA 证书:    ${TARGET}/app/docker/certs/test-ca.crt"
  echo "--- 健康检查 ---"
  if [ -s "$APP_DIR/tmp/certs/ca.crt" ] && curl -fsS --max-time 5 --cacert "$APP_DIR/tmp/certs/ca.crt" "${WEB_ORIGIN}/api/v1/health"; then
    echo
  else
    echo "中心不健康或未运行（${WEB_ORIGIN}）" >&2
    exit 1
  fi
  echo "--- 容器（project=${COMPOSE_PROJECT_NAME}）---"
  docker ps --filter "label=com.docker.compose.project=${COMPOSE_PROJECT_NAME}" --format "table {{.Names}}\t{{.Status}}\t{{.Ports}}" 2>/dev/null || true
  for c in "${CONNECTOR_CONTAINER_PREFIX}-zhangwei" "${CONNECTOR_CONTAINER_PREFIX}-wangqiang"; do
    if docker inspect "$c" >/dev/null 2>&1; then
      docker ps --filter "name=^/${c}$" --format "table {{.Names}}\t{{.Status}}" 2>/dev/null | tail -n +2 || true
    fi
  done
}

cmd_up() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --dir) TARGET_ARG="${2:?--dir 需要目录}"; shift 2 ;;
      --dir=*) TARGET_ARG="${1#--dir=}"; shift ;;
      --no-build) NO_BUILD=1; shift ;;
      -h|--help) print_help; exit 0 ;;
      *) die "up 未知参数: $1（见 ./demo.sh --help）" ;;
    esac
  done
  local target; target="$(resolve_target)"
  load_target_env "$target"
  if [ "$NO_BUILD" -eq 1 ]; then
    exec env FEEDSTOCK_DEPLOYED=1 FEEDSTOCK_SKIP_TOOLCHAIN=1 bash "$APP_DIR/scripts/demo-up.sh" --no-build
  else
    exec env FEEDSTOCK_DEPLOYED=1 FEEDSTOCK_SKIP_TOOLCHAIN=1 bash "$APP_DIR/scripts/demo-up.sh"
  fi
}

cmd_down() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --dir) TARGET_ARG="${2:?--dir 需要目录}"; shift 2 ;;
      --dir=*) TARGET_ARG="${1#--dir=}"; shift ;;
      --volumes) VOLUMES=1; shift ;;
      --purge) PURGE=1; shift ;;
      -h|--help) print_help; exit 0 ;;
      *) die "down 未知参数: $1（见 ./demo.sh --help）" ;;
    esac
  done
  local target; target="$(resolve_target)"
  load_target_env "$target"
  local args=()
  [ "$VOLUMES" -eq 1 ] && args+=(--volumes)
  [ "$PURGE" -eq 1 ] && args+=(--purge)
  exec env FEEDSTOCK_DEPLOYED=1 FEEDSTOCK_SKIP_TOOLCHAIN=1 bash "$APP_DIR/scripts/demo-down.sh" "${args[@]}"
}

cmd_logs() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --dir) TARGET_ARG="${2:?--dir 需要目录}"; shift 2 ;;
      --dir=*) TARGET_ARG="${1#--dir=}"; shift ;;
      --service) LOG_SERVICE="${2:?--service 需要参数}"; shift 2 ;;
      --service=*) LOG_SERVICE="${1#--service=}"; shift ;;
      --lines) LOG_LINES="${2:?--lines 需要行数}"; shift 2 ;;
      --lines=*) LOG_LINES="${1#--lines=}"; shift ;;
      -h|--help) print_help; exit 0 ;;
      -*) die "logs 未知参数: $1（见 ./demo.sh --help）" ;;
      *)
        if [ "$LOG_SERVICE" = "center" ]; then LOG_SERVICE="$1"; else LOG_LINES="$1"; fi
        shift ;;
    esac
  done
  require_cmd docker
  ensure_docker_config
  local target; target="$(resolve_target)"
  load_target_env "$target"
  local container
  case "$LOG_SERVICE" in
    connector-zhangwei|connector-wangqiang) container="${CONNECTOR_CONTAINER_PREFIX}-${LOG_SERVICE#connector-}" ;;
    center|db|embedding) container="${COMPOSE_PROJECT_NAME}-${LOG_SERVICE}-1" ;;
    *) die "未知日志服务: $LOG_SERVICE（可选 center|db|embedding|connector-zhangwei|connector-wangqiang）" ;;
  esac
  exec docker logs --tail "$LOG_LINES" "$container"
}

cmd_windows() {
  while [ $# -gt 0 ]; do
    case "$1" in
      --dir) TARGET_ARG="${2:?--dir 需要目录}"; shift 2 ;;
      --dir=*) TARGET_ARG="${1#--dir=}"; shift ;;
      --remove) REMOVE=1; shift ;;
      --no-portproxy) NO_PROXY=1; shift ;;
      --print) PRINT_ONLY=1; shift ;;
      -h|--help) print_help; exit 0 ;;
      *) die "windows 未知参数: $1（见 ./demo.sh --help）" ;;
    esac
  done
  local target; target="$(resolve_target)"
  load_target_env "$target"
  [ -f "$PS_SETUP" ] || die "缺少 Windows 引导脚本: $PS_SETUP"
  local winps=""
  if command -v wslpath >/dev/null 2>&1; then
    winps="$(wslpath -w "$PS_SETUP" 2>/dev/null || true)"
  fi
  if [ -z "$winps" ]; then
    winps="\\\\wsl.localhost\\Ubuntu-22.04$(printf '%s' "$PS_SETUP" | sed 's#/#\\#g')"
  fi
  local ps_cmd
  ps_cmd="& '${winps}' -CenterPort ${CENTER_PORT} -ConnectorPorts ${CONNECTOR_PORT_1},${CONNECTOR_PORT_2}"
  [ "$REMOVE" -eq 1 ] && ps_cmd="${ps_cmd} -Remove"
  [ "$NO_PROXY" -eq 1 ] && ps_cmd="${ps_cmd} -NoPortProxy"
  if [ "$PRINT_ONLY" -eq 1 ] || ! command -v powershell.exe >/dev/null 2>&1; then
    echo "在 Windows PowerShell 中运行："
    echo "powershell -NoProfile -ExecutionPolicy Bypass -Command \"${ps_cmd}\""
    return 0
  fi
  log "调用 Windows PowerShell：检查/安装固定测试 CA 并验证端口 ${CENTER_PORT}/${CONNECTOR_PORT_1},${CONNECTOR_PORT_2}..."
  powershell.exe -NoProfile -ExecutionPolicy Bypass -Command "$ps_cmd"
}

# 全局参数预扫描（支持 `demo.sh --dir <目录> status` 与 `demo.sh --help`）
while [ $# -gt 0 ]; do
  case "$1" in
    --dir) TARGET_ARG="${2:?--dir 需要目录}"; shift 2 ;;
    --dir=*) TARGET_ARG="${1#--dir=}"; shift ;;
    -h|--help) print_help; exit 0 ;;
    *) break ;;
  esac
done

if [ $# -eq 0 ]; then
  print_help
  exit 0
fi

cmd="$1"
shift
case "$cmd" in
  help)
    while [ $# -gt 0 ]; do
      case "$1" in
        --dir) TARGET_ARG="${2:?--dir 需要目录}"; shift 2 ;;
        --dir=*) TARGET_ARG="${1#--dir=}"; shift ;;
        *) break ;;
      esac
    done
    print_help
    ;;
  deploy) cmd_deploy "$@" ;;
  info) cmd_info "$@" ;;
  eval) cmd_eval "$@" ;;
  status) cmd_status "$@" ;;
  up) cmd_up "$@" ;;
  down) cmd_down "$@" ;;
  logs) cmd_logs "$@" ;;
  windows) cmd_windows "$@" ;;
  *) echo "未知命令: $cmd" >&2; print_help >&2; exit 2 ;;
esac

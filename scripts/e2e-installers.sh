#!/usr/bin/env bash
# 部署验证与回归（Linux 自动化）：中心 Linux 安装器 + 连接器 Linux 安装包端到端验证。
#
# 用法：
#   bash scripts/e2e-installers.sh [选项]
#
#   （默认）          先运行仓库根连接器测试（tests/connector/test-*.sh：中心 CA 信任分支/独立包
#                     安装器/容器安装器/Windows 静态/包内容门禁，共 5 个）；从 HEAD 构建中心离线镜像安装/更新包；
#                     复用/构建连接器 Linux+Windows 包（Go 两二进制，RELEASE-INFO+SHA256SUMS）；在临时目录、
#                     独立 Compose 项目/网络/端口/持久化数据目录中真实安装中心（显式 --no-trust-system-ca
#                     跳过宿主信任）；从 Linux 独立包顶层安装器安装连接器（隔离 HOME/XDG/CLI 目录；默认 MCP
#                     端口 = 连接器端口 + 1，显式跳过宿主信任）→ Go 全局 CLI 驱动 status/start/stop/restart/
#                     logs，agent CLI 接入/下载 → 检索/ticket/直连下载 → 本地 MCP HTTP 回环
#                     `http://127.0.0.1:<mcp_port>/mcp`（Host 白名单/仅回环监听/旧 HTTPS /mcp 404/MCP 端口不
#                     提供 /v1/* 与 /health、PAT/Origin/方法/媒体类型/协议版本、五工具（3 中心真实调用 + 2 本地只读指南/
#                     工作根）、无下载
#                     工具、instructions 指引 feedstock 数据接入/agent CLI、日志无 q/purpose/tags/原文）→ `mcp config`
#                     （HTTP URL、--client/--json/--home/离线/旧配置推导/非法端口/PAT 缺失/未 setup）、
#                     `feedstock-connector-agent download` 与 `ca download`/`ca trust`（实例/中心获取、--out/--force/--json、非 TTY
#                     退出 2、fake root 已信任/失败退出 1+手工命令、不写宿主信任）→ MCP 端口占用启动失败与
#                     恢复 → 升级与旧 skills/.download-tmp/旧 agent 工具/旧 helper 残留清理（保留默认 MCP 端口；--trust-system-ca
#                     fake 失败不误报）→ 第二实例（bob，显式不同 MCP 端口）与 L2 申请（alice 经 MCP 申请
#                     bob 的 L2 原文 pending + 审计/待办）→ 实例选择/use → 卸载（保留数据、--purge-data、
#                     其他实例保护）→ 中心同目录重跑（禁用签发，fake root 已信任）→ 组织 CA 切换（环境变量
#                     跳过信任）→ 错误路径 → 敏感扫描（`mcp config` 仅 PAT 按设计例外、不落日志）；
#                     结束后默认清理全部临时资源。
#   --no-build        不构建包：复用已有 tmp/center-package-offline/feedstock-center-*.tar.gz 与
#                     tmp/connector-package/*；要求中心离线包 commit 与当前 HEAD 一致、连接器包
#                     RELEASE-INFO.commit 与当前 HEAD 一致且安装相关 Go 源码/脚本/模板无变化。
#   --rebuild-connector  强制重新构建连接器 Linux/Windows 包（默认在包缺失或与当前 HEAD 的安装相关
#                     Go 源码/脚本/模板不一致时构建）。
#   --keep-work       保留工作目录与临时中心栈（容器/卷/网络/镜像）用于排查；默认不保留。
#   --reset-stale     启动前清理本项目（--project）遗留的容器/网络/卷/镜像（仅本项目资源）。
#   --project <名>    Compose 项目/网络名，默认 feedstock-eval-17（禁止 feedstock/feedstock-demo）。
#   --center-port <端口>    中心 HTTPS 端口，默认 9143。
#   --connector-port <端口> 连接器监听端口，默认 9644（避开当前环境可能占用的 9643）；默认 MCP HTTP
#                           端口为连接器端口 + 1（9645），第二实例会显式使用不同端口。
#   --work-dir <目录> 临时工作目录（默认 tmp/deploy-e2e/run-<UTC 时间>-<pid>；须为空或不存在）。
#   -h, --help        显示本帮助。
#
# 隔离与安全：
#   - 不触碰开发栈（feedstock，8443/9443）与人工验收环境（tmp/acceptance/feedstock-demo，8543/9543）；
#     不调用 scripts/e2e.sh / dev-up.sh / demo*.sh，不重置任何已有数据卷或数据目录。
#   - 不使用仓库固定测试 CA；部署 CA/证书由中心安装器在临时安装目录内生成。
#   - 连接器安装/升级/卸载与全局 CLI 使用工作目录内的隔离 HOME/XDG/CLI 目录（--cli-dir），不写入真实
#     ~/.local/bin、~/.config/feedstock-connector/current、/usr/local/bin；指针与 CLI 随工作目录清理。
#   - 默认清理临时容器/卷/网络/项目镜像/安装目录与连接器进程；结束时校验无残留与本项目端口空闲。
#   - 不打印密码、PAT、连接器凭据、ticket、JWT、私钥或原文；敏感扫描只输出类别与数量。
#
# 退出码：0 全部通过且清理完成；1 验证失败（含连接器测试失败）或清理/残留/栈保持校验失败；
#         2 前置/参数/构建失败。
# 说明：默认从 HEAD 构建中心离线镜像包（含中心/embedding 镜像，依赖 Docker 构建缓存/网络）；
#       --no-build 复用已有离线中心包与连接器包。连接器包构建仅需 Go 工具链（见
#       scripts/build-connector-binaries.sh），不依赖 Node/npm 或 Node 运行时缓存；完整说明见
#       tests/deploy/README.md。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

# 与仓库脚本一致：自动加载工具链（Go/Node/uv/镜像源）。
if [ -z "${FEEDSTOCK_SKIP_TOOLCHAIN:-}" ] && [ -f "$ROOT/tmp/.toolchain/env.sh" ]; then
  # shellcheck disable=SC1091
  source "$ROOT/tmp/.toolchain/env.sh"
fi

# 验收使用 127.0.0.2 作为中心访问身份；避免宿主机 HTTP(S)_PROXY 把回环地址交给代理。
case ",${NO_PROXY:-}," in
  *,127.0.0.2,*) ;;
  *)
    export NO_PROXY="${NO_PROXY:+${NO_PROXY},}127.0.0.2"
    export no_proxy="$NO_PROXY"
    ;;
esac

PROJECT="feedstock-eval-17"
CENTER_PORT=9143
CONNECTOR_PORT=9644
CONNECTOR_MCP_PORT=$((CONNECTOR_PORT + 1))
ACCESS_HOST="127.0.0.2"
NO_BUILD=0
REBUILD_CONNECTOR=0
KEEP_WORK=0
RESET_STALE=0
WORK_DIR=""
WORK_CREATED=0
CLEANUP_DONE=0
PY_RC=0
RESERVED_PORTS="8443 8543 9043 9044 9045 9243 9443 9445 9446 9543 9545 9546 9643"
# 决定连接器 Linux/Windows 包内容的路径：任一变化都视为旧包，需重新构建。
# 与 tests/deploy/deploy_helpers.py 的 CONNECTOR_PACKAGE_INPUT_PATHS 保持一致。
CONNECTOR_PKG_PATHS=(
  VERSION
  go.mod
  go.sum
  src/connector
  src/cmd/feedstock-connector
  src/cmd/feedstock-connector-agent
  src/internal/connector
  src/internal/agentcli
  src/internal/agentguide
  scripts/build-connector-binaries.sh
  scripts/install-connector.sh
  scripts/install-connector-standalone.sh
  scripts/package-connector.sh
  scripts/package-connector-container.sh
  scripts/check-connector-package.py
  scripts/connector-container-package-files.txt
)
# 连接器分项测试（与 tests/connector 目标布局一致；旧 Node/shell 实现测试已退役）。
CONNECTOR_TEST_SCRIPTS=(
  tests/connector/test-center-ca-trust.sh
  tests/connector/test-standalone-install.sh
  tests/connector/test-container-install.sh
  tests/connector/test-windows-files.sh
  tests/connector/test-package-content.sh
)
STACK_PRE=""
CENTER_PACKAGE=""
CONNECTOR_LINUX=""
CONNECTOR_WINDOWS=""
FINAL_RC=0

log() { printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*" >&2; }
ok()  { printf '  ok  %s\n' "$*" >&2; }
warn() { printf '  WARN %s\n' "$*" >&2; }

usage() {
  awk 'NR == 1 { next } /^# ?/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

die() {
  printf 'ERROR: %s\n' "$*" >&2
  exit 2
}

while [ $# -gt 0 ]; do
  case "$1" in
    --no-build) NO_BUILD=1; shift ;;
    --rebuild-connector) REBUILD_CONNECTOR=1; shift ;;
    --keep-work) KEEP_WORK=1; shift ;;
    --reset-stale) RESET_STALE=1; shift ;;
    --project) PROJECT="${2:?--project 需要名称}"; shift 2 ;;
    --project=*) PROJECT="${1#--project=}"; shift ;;
    --center-port) CENTER_PORT="${2:?--center-port 需要端口}"; shift 2 ;;
    --center-port=*) CENTER_PORT="${1#--center-port=}"; shift ;;
    --connector-port) CONNECTOR_PORT="${2:?--connector-port 需要端口}"; shift 2 ;;
    --connector-port=*) CONNECTOR_PORT="${1#--connector-port=}"; shift ;;
    --work-dir) WORK_DIR="${2:?--work-dir 需要目录}"; shift 2 ;;
    --work-dir=*) WORK_DIR="${1#--work-dir=}"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "e2e-installers: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

# ---------------------------------------------------------------------------
# 前置校验
# ---------------------------------------------------------------------------
# 默认 MCP 端口跟随最终解析后的连接器端口（--connector-port 可在参数阶段覆盖）。
CONNECTOR_MCP_PORT=$((CONNECTOR_PORT + 1))
for c in docker python3 openssl curl tar sha256sum git awk grep find sort; do
  command -v "$c" >/dev/null 2>&1 || die "缺少命令: $c"
done

case " $RESERVED_PORTS " in
  *" $CENTER_PORT "*) die "中心端口 $CENTER_PORT 为保留/开发/验收端口（$RESERVED_PORTS），请改用其他端口" ;;
esac
case " $RESERVED_PORTS " in
  *" $CONNECTOR_PORT "*) die "连接器端口 $CONNECTOR_PORT 为保留/开发/验收端口（$RESERVED_PORTS），请改用其他端口" ;;
esac
[[ "$CENTER_PORT" =~ ^[0-9]+$ ]] && [ "$CENTER_PORT" -ge 1024 ] && [ "$CENTER_PORT" -le 65535 ] || die "中心端口非法: $CENTER_PORT"
[[ "$CONNECTOR_PORT" =~ ^[0-9]+$ ]] && [ "$CONNECTOR_PORT" -ge 1024 ] && [ "$CONNECTOR_PORT" -le 65535 ] || die "连接器端口非法: $CONNECTOR_PORT"
[ "$CENTER_PORT" != "$CONNECTOR_PORT" ] || die "中心端口与连接器端口不能相同"
[[ "$PROJECT" =~ ^[a-z0-9][a-z0-9_-]{0,47}$ ]] || die "项目名非法: $PROJECT（小写字母/数字/_/-，1..48 位）"
case "$PROJECT" in
  feedstock|feedstock-demo) die "项目名 $PROJECT 为开发/人工验收保留栈，禁止使用" ;;
esac

docker info >/dev/null 2>&1 || die "无法连接 Docker daemon；请确认 Docker 已启动且当前用户可访问"
docker compose version >/dev/null 2>&1 || die "缺少 Docker Compose 插件（docker compose）"

# 端口空闲检查（与 Python 验证一致：回环连接 + 0.0.0.0 bind）。
port_free() {
  python3 - "$1" <<'PY'
import socket, sys
port = int(sys.argv[1])
for host in ("127.0.0.1", "::1"):
    try:
        with socket.create_connection((host, port), timeout=0.4):
            sys.exit(1)
    except OSError:
        pass
s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
try:
    s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    s.bind(("0.0.0.0", port))
except OSError:
    sys.exit(1)
finally:
    s.close()
sys.exit(0)
PY
}

project_containers() { docker ps -aq --filter "label=com.docker.compose.project=$PROJECT" 2>/dev/null || true; }
project_networks() {
  {
    docker network ls -q --filter "label=com.docker.compose.project=$PROJECT" 2>/dev/null || true
    docker network ls --format '{{.Name}}' 2>/dev/null | awk -v p="$PROJECT" '$0 == p' || true
  } | sort -u
}
project_volumes() {
  {
    docker volume ls -q --filter "label=com.docker.compose.project=$PROJECT" 2>/dev/null || true
    for v in "${PROJECT}_pgdata" "${PROJECT}_center-data"; do
      docker volume inspect "$v" >/dev/null 2>&1 && printf '%s\n' "$v" || true
    done
  } | sort -u
}
project_images() {
  docker images --format '{{.Repository}}:{{.Tag}}' 2>/dev/null | grep -E "^${PROJECT}-(center|embedding):" || true
}

cleanup_project() {
  local ids
  ids="$(project_containers || true)"
  for x in $ids; do docker rm -f "$x" >/dev/null 2>&1 || true; done
  ids="$(docker ps -aq --filter "name=^/${PROJECT}-" 2>/dev/null || true)"
  for x in $ids; do docker rm -f "$x" >/dev/null 2>&1 || true; done
  ids="$(project_networks || true)"
  for x in $ids; do docker network rm "$x" >/dev/null 2>&1 || true; done
  ids="$(project_volumes || true)"
  for x in $ids; do docker volume rm "$x" >/dev/null 2>&1 || true; done
  ids="$(project_images || true)"
  for x in $ids; do docker image rm -f "$x" >/dev/null 2>&1 || true; done
}

stale_summary() {
  local out=""
  [ -n "$(project_containers || true)" ] && out="$out containers"
  [ -n "$(project_networks || true)" ] && out="$out networks"
  [ -n "$(project_volumes || true)" ] && out="$out volumes"
  [ -n "$(project_images || true)" ] && out="$out images"
  printf '%s' "${out# }"
}

# 开发栈/人工验收栈快照（仅已知前缀；不含本项目 feedstock-eval-17-*）。
stack_snapshot() {
  docker ps --format '{{.Names}}\t{{.Status}}' 2>/dev/null \
    | awk -F'\t' '$1 ~ /^(feedstock-(center|db|embedding)-1|feedstock-demo-(center|db|embedding)-1|feedstock-demo-connector-)/' \
    | sort
}

cleanup_stack() {
  # 停止连接器进程（若 Python 因异常未停）；仅处理本工作目录下的独立安装目录与 pid 文件。
  if [ -n "$WORK_DIR" ] && [ -d "$WORK_DIR" ]; then
    local cs pidf pid
    for cs in "$WORK_DIR"/*/connector.sh; do
      [ -f "$cs" ] || continue
      HOME="$WORK_DIR/home" XDG_CONFIG_HOME="$WORK_DIR/xdg-config" XDG_DATA_HOME="$WORK_DIR/xdg-data" \
        bash "$cs" stop >>"$WORK_DIR/logs/cleanup.log" 2>&1 || true
    done
    for pidf in "$WORK_DIR"/*/.run/connector.pid; do
      [ -f "$pidf" ] || continue
      pid="$(head -n1 "$pidf" 2>/dev/null | tr -d '[:space:]' || true)"
      case "$pid" in ''|*[!0-9]*) continue ;; esac
      [ "$pid" -gt 1 ] || continue
      if kill -0 "$pid" 2>/dev/null; then
        kill -TERM "-$pid" 2>/dev/null || kill -TERM "$pid" 2>/dev/null || true
        for _ in 1 2 3 4 5 6 7 8 9 10; do kill -0 "$pid" 2>/dev/null || break; sleep 0.2; done
        kill -0 "$pid" 2>/dev/null && { kill -KILL "-$pid" 2>/dev/null || kill -KILL "$pid" 2>/dev/null || true; } || true
      fi
    done
  fi
  # 停止并移除临时中心栈（数据目录由 center.sh down --volumes 删除；只处理本工作目录下的安装目录）。
  if [ -n "$WORK_DIR" ] && [ -d "$WORK_DIR" ]; then
    local cs
    for cs in "$WORK_DIR"/install*/center.sh; do
      [ -f "$cs" ] || continue
      bash "$cs" down --volumes >>"$WORK_DIR/logs/cleanup.log" 2>&1 || true
    done
  fi
  cleanup_project
}

on_exit() {
  local rc=$?
  if [ "$CLEANUP_DONE" -eq 1 ] || [ "$KEEP_WORK" -eq 1 ]; then
    exit "$rc"
  fi
  set +e
  cleanup_stack
  if [ -n "$WORK_DIR" ] && [ "$WORK_CREATED" -eq 1 ] && [ -d "$WORK_DIR" ]; then
    rm -rf "$WORK_DIR"
  fi
  exit "$rc"
}
trap on_exit EXIT
trap 'exit 130' INT TERM

log "部署验证环境: $(docker --version | sed 's/^Docker version //'); $(docker compose version | head -n1); $(openssl version)"
log "隔离参数: project=$PROJECT center=https://${ACCESS_HOST}:${CENTER_PORT} connector=127.0.0.1:${CONNECTOR_PORT}（不触碰 feedstock / feedstock-demo）"

# 遗留资源与端口检查（先于任何构建/创建）。先处理本项目遗留资源（它会占用端口），再检查端口。
STALE="$(stale_summary)"
if [ -n "$STALE" ]; then
  if [ "$RESET_STALE" -eq 1 ]; then
    log "清理本项目 ${PROJECT} 遗留资源（--reset-stale）：${STALE} ..."
    cleanup_project
    STALE="$(stale_summary)"
    [ -z "$STALE" ] || die "清理本项目遗留资源后仍有残留: ${STALE}"
  else
    die "检测到本项目 ${PROJECT} 的遗留资源（${STALE}）；请加 --reset-stale 清理，或使用其他 --project/--center-port/--connector-port"
  fi
fi
if ! port_free "$CENTER_PORT"; then die "中心端口 ${CENTER_PORT} 已被占用；请改用 --center-port 或停止占用进程"; fi
if ! port_free "$CONNECTOR_PORT"; then die "连接器端口 ${CONNECTOR_PORT} 已被占用；请改用 --connector-port 或停止占用进程"; fi
case " $RESERVED_PORTS " in
  *" $CONNECTOR_MCP_PORT "*) die "默认 MCP 端口 ${CONNECTOR_MCP_PORT} 为保留端口；请改用其他 --connector-port" ;;
esac
if ! port_free "$CONNECTOR_MCP_PORT"; then die "默认 MCP 端口 ${CONNECTOR_MCP_PORT}（连接器端口 + 1）已被占用；请释放该端口或改用其他 --connector-port"; fi

# 工作目录：默认 tmp/deploy-e2e/run-<UTC>-<pid>；允许 --work-dir，但必须不存在或为空，且不得指向仓库/验收环境。
if [ -z "$WORK_DIR" ]; then
  WORK_DIR="$ROOT/tmp/deploy-e2e/run-$(date -u +%Y%m%d-%H%M%S)-$$"
else
  WORK_DIR="$(python3 -c 'import os,sys; print(os.path.abspath(sys.argv[1]))' "$WORK_DIR")"
fi
case "$WORK_DIR" in
  /|"$ROOT"|"$ROOT/") die "工作目录不能是根目录或仓库根目录: $WORK_DIR" ;;
  "$ROOT/tmp/acceptance"|"$ROOT/tmp/acceptance/"*) die "工作目录不得位于人工验收环境 tmp/acceptance 内: $WORK_DIR" ;;
  "$ROOT"/*)
    case "$WORK_DIR" in
      "$ROOT/tmp/deploy-e2e/"*) ;;
      *) die "工作目录位于仓库内时必须是 tmp/deploy-e2e/ 子目录: $WORK_DIR" ;;
    esac
    ;;
esac
if [ -d "$WORK_DIR" ]; then
  [ -z "$(ls -A "$WORK_DIR" 2>/dev/null || true)" ] || die "工作目录已存在且非空: $WORK_DIR；请使用新目录"
else
  mkdir -p "$WORK_DIR" || die "无法创建工作目录: $WORK_DIR"
fi
WORK_CREATED=1
mkdir -p "$WORK_DIR/logs" "$WORK_DIR/packages/center"
STACK_PRE="$(stack_snapshot)"
printf '%s\n' "$STACK_PRE" >"$WORK_DIR/pre-stacks.txt"

# ---------------------------------------------------------------------------
# 发布包解析/构建
# ---------------------------------------------------------------------------
connector_pkg_commit() {
  python3 - "$1" <<'PY'
import sys, tarfile, zipfile
path = sys.argv[1]
text = ""
try:
    if path.endswith(".zip"):
        with zipfile.ZipFile(path) as zf:
            for name in zf.namelist():
                if name.endswith("/RELEASE-INFO"):
                    text = zf.read(name).decode("utf-8", "replace")
                    break
    else:
        with tarfile.open(path, "r:*") as tf:
            for m in tf.getmembers():
                if m.isfile() and m.name.endswith("/RELEASE-INFO"):
                    f = tf.extractfile(m)
                    text = f.read().decode("utf-8", "replace") if f else ""
                    break
except Exception:
    sys.exit(0)
for line in text.splitlines():
    if line.startswith("commit="):
        print(line.split("=", 1)[1].strip())
        break
PY
}

connector_pkg_compatible() {
  local commit
  commit="$(connector_pkg_commit "$1")"
  [ -n "$commit" ] || return 1
  git -C "$ROOT" cat-file -e "${commit}^{commit}" 2>/dev/null || return 1
  git -C "$ROOT" diff --quiet "$commit" HEAD -- "${CONNECTOR_PKG_PATHS[@]}" 2>/dev/null || return 1
  [ -z "$(git -C "$ROOT" status --porcelain -- "${CONNECTOR_PKG_PATHS[@]}" 2>/dev/null || true)" ] || return 1
  return 0
}

# 包必须由当前 HEAD 构建（RELEASE-INFO.commit = HEAD），避免 Linux/Windows 来自不同提交
# （例如连接器测试仅重建了 Linux 包，留下旧提交的 Windows zip）。
connector_pkg_at_head() {
  local commit head
  commit="$(connector_pkg_commit "$1")"
  head="$(git -C "$ROOT" rev-parse HEAD 2>/dev/null || true)"
  [ -n "$commit" ] && [ -n "$head" ] && [ "$commit" = "$head" ]
}

redact_test_tail() {
  sed -E \
    -e 's/fspat_[A-Za-z0-9_-]+/<redacted>/g' \
    -e 's/fsc_[A-Za-z0-9_-]+/<redacted>/g' \
    -e 's/fst_[A-Za-z0-9_-]+/<redacted>/g' \
    -e 's/-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----/-----BEGIN <redacted> PRIVATE KEY-----/g'
}

run_connector_tests() {
  local t name out rc=0 logdir="$WORK_DIR/logs/connector-tests"
  local test_tmp="$WORK_DIR/tmp/connector-tests"
  mkdir -p "$logdir" "$test_tmp"
  log "运行仓库根连接器测试（${#CONNECTOR_TEST_SCRIPTS[@]} 个脚本；临时目录 ${test_tmp#$ROOT/}）..."
  for t in "${CONNECTOR_TEST_SCRIPTS[@]}"; do
    name="$(basename "$t" .sh)"
    # 临时目录放在工作目录内（仓库 tmp/ 下），使 Docker daemon 能看到容器测试的绑定挂载源；
    # 同时避免测试产物落入宿主 /tmp 或在异常退出后残留。
    if ( cd "$ROOT" && TMPDIR="$test_tmp" bash "$ROOT/$t" ) >"$logdir/$name.log" 2>&1; then
      ok "$name 通过"
    else
      rc=1
      warn "$name 失败"
      tail -n 25 "$logdir/$name.log" 2>/dev/null | redact_test_tail >&2 || true
    fi
  done
  if [ "$rc" -ne 0 ]; then
    printf 'ERROR: 连接器测试失败；请单独运行对应 tests/connector/test-*.sh 排查\n' >&2
    exit 1
  fi
}

build_center_package() {
  local head_short
  head_short="$(git -C "$ROOT" rev-parse --short=9 HEAD 2>/dev/null || true)"
  if [ "$NO_BUILD" -eq 1 ]; then
    CENTER_PACKAGE="$(find "$ROOT/tmp/center-package-offline" -maxdepth 1 -type f -name "feedstock-center-*-${head_short}-linux-*.tar.gz" 2>/dev/null | sort | tail -n1 || true)"
    if [ -z "$CENTER_PACKAGE" ] || [ ! -s "$CENTER_PACKAGE" ]; then
      CENTER_PACKAGE="$(find "$ROOT/tmp/center-package-offline" -maxdepth 1 -type f -name 'feedstock-center-*.tar.gz' 2>/dev/null | sort | tail -n1 || true)"
      [ -n "$CENTER_PACKAGE" ] && [ -s "$CENTER_PACKAGE" ] || die "--no-build 需要已有 tmp/center-package-offline/feedstock-center-*.tar.gz；请先运行 scripts/package-center-offline.sh"
      die "--no-build 复用的中心离线包与当前 HEAD（${head_short}）不一致（${CENTER_PACKAGE##*/}）；请先运行 scripts/package-center-offline.sh 或去掉 --no-build"
    fi
    log "复用中心离线镜像包: ${CENTER_PACKAGE#$ROOT/}（commit ${head_short}）"
    return 0
  fi
  log "构建/复用中心离线镜像安装/更新包（HEAD 已提交快照 → tmp/center-package-offline/）..."
  if ! bash "$ROOT/scripts/package-center-offline.sh" >"$WORK_DIR/logs/package-center-offline.log" 2>&1; then
    local tail_txt
    tail_txt="$(tail -n 20 "$WORK_DIR/logs/package-center-offline.log" 2>/dev/null | tr '\n' ' ' | cut -c1-400)"
    die "中心离线镜像包构建失败: ${tail_txt}"
  fi
  CENTER_PACKAGE="$(find "$ROOT/tmp/center-package-offline" -maxdepth 1 -type f -name "feedstock-center-*-${head_short}-linux-*.tar.gz" 2>/dev/null | sort | tail -n1 || true)"
  [ -n "$CENTER_PACKAGE" ] && [ -s "$CENTER_PACKAGE" ] || die "中心离线镜像包未生成（当前 HEAD ${head_short}）"
  ok "中心离线镜像包: ${CENTER_PACKAGE#$ROOT/}"
}

# 当前 HEAD 对应的连接器发布版本（<应用版本>-<commit 前 9 位>）；用于精确定位连接器包，
# 避免 tmp/connector-package 中遗留的旧提交包按字典序被误选。
connector_release_version() {
  local ver short
  ver="$(git -C "$ROOT" show HEAD:src/cmd/feedstock-connector/VERSION 2>/dev/null | tr -d '\r\n' || true)"
  short="$(git -C "$ROOT" rev-parse --short=9 HEAD 2>/dev/null || true)"
  [ -n "$ver" ] && [ -n "$short" ] && printf '%s-%s\n' "$ver" "$short"
}

build_connector_package() {
  local linux win rel
  rel="$(connector_release_version || true)"
  if [ -n "$rel" ]; then
    linux="$ROOT/tmp/connector-package/feedstock-connector-${rel}-linux-x86_64.tar.gz"
    win="$ROOT/tmp/connector-package/feedstock-connector-${rel}-windows-x64.zip"
  else
    linux="$(find "$ROOT/tmp/connector-package" -maxdepth 1 -type f -name 'feedstock-connector-*-linux-x86_64.tar.gz' 2>/dev/null | sort | tail -n1 || true)"
    win="$(find "$ROOT/tmp/connector-package" -maxdepth 1 -type f -name 'feedstock-connector-*-windows-x64.zip' 2>/dev/null | sort | tail -n1 || true)"
  fi
  CONNECTOR_LINUX="$linux"
  CONNECTOR_WINDOWS="$win"
  if [ "$NO_BUILD" -eq 1 ]; then
    [ -s "$linux" ] && [ -s "$win" ] || die "--no-build 需要已有 tmp/connector-package/feedstock-connector-<发布版本>-linux-x86_64.tar.gz 与 feedstock-connector-<发布版本>-windows-x64.zip；请先运行 scripts/package-connector.sh"
    connector_pkg_compatible "$linux" || die "--no-build 复用的连接器包与当前 HEAD 的安装相关源码/文档不一致；请先运行 scripts/package-connector.sh 重新构建（或去掉 --no-build）"
    connector_pkg_at_head "$linux" && connector_pkg_at_head "$win" || die "--no-build 复用的 Linux/Windows 连接器包必须都由当前 HEAD 构建（RELEASE-INFO.commit 与 HEAD 一致）；请先运行 scripts/package-connector.sh --rebuild"
    log "复用连接器包: Linux=${linux#$ROOT/} Windows=${win#$ROOT/}（当前 HEAD，安装相关源码一致）"
    return 0
  fi
  local need_build=0
  if [ "$REBUILD_CONNECTOR" -eq 1 ] || [ ! -s "$linux" ] || [ ! -s "$win" ]; then
    need_build=1
  elif ! connector_pkg_compatible "$linux" || ! connector_pkg_at_head "$linux" || ! connector_pkg_at_head "$win"; then
    need_build=1
  fi
  if [ "$need_build" -eq 1 ]; then
    log "构建连接器 Linux/Windows 包（Go 两二进制 + RELEASE-INFO + SHA256SUMS）..."
    local -a pkg_args=()
    [ "$REBUILD_CONNECTOR" -eq 1 ] && pkg_args+=(--rebuild)
    if ! bash "$ROOT/scripts/package-connector.sh" "${pkg_args[@]}" >"$WORK_DIR/logs/package-connector.log" 2>&1; then
      local tail_txt
      tail_txt="$(tail -n 25 "$WORK_DIR/logs/package-connector.log" 2>/dev/null | tr '\n' ' ' | cut -c1-500)"
      die "连接器包构建/校验失败: ${tail_txt}"
    fi
    ok "连接器包已构建"
    # 首次构建前路径为空；构建完成后按当前 HEAD 的发布版本精确刷新产物路径。
    rel="$(connector_release_version || true)"
    if [ -n "$rel" ]; then
      linux="$ROOT/tmp/connector-package/feedstock-connector-${rel}-linux-x86_64.tar.gz"
      win="$ROOT/tmp/connector-package/feedstock-connector-${rel}-windows-x64.zip"
    else
      linux="$(find "$ROOT/tmp/connector-package" -maxdepth 1 -type f -name 'feedstock-connector-*-linux-x86_64.tar.gz' 2>/dev/null | sort | tail -n1 || true)"
      win="$(find "$ROOT/tmp/connector-package" -maxdepth 1 -type f -name 'feedstock-connector-*-windows-x64.zip' 2>/dev/null | sort | tail -n1 || true)"
    fi
    CONNECTOR_LINUX="$linux"
    CONNECTOR_WINDOWS="$win"
  else
    log "复用与当前 HEAD 安装相关源码/脚本一致的连接器包（RELEASE-INFO commit=$(connector_pkg_commit "$linux")）"
  fi
  [ -s "$linux" ] || die "缺少 Linux 连接器包: ${linux#$ROOT/}"
  [ -s "$win" ] || die "缺少 Windows 连接器包: ${win#$ROOT/}（不会静默省略）"
}

# 仓库根连接器测试作为分项门禁的一部分先运行；失败时不启动临时栈。
run_connector_tests

build_center_package
build_connector_package
log "中心包: $(sha256sum "$CENTER_PACKAGE" | awk '{print $1}')（$(stat -c %s "$CENTER_PACKAGE") 字节）"
log "连接器包: linux=$(sha256sum "$CONNECTOR_LINUX" | awk '{print $1}')（$(stat -c %s "$CONNECTOR_LINUX") 字节）；windows=$(sha256sum "$CONNECTOR_WINDOWS" | awk '{print $1}')（$(stat -c %s "$CONNECTOR_WINDOWS") 字节）"

# ---------------------------------------------------------------------------
# 运行 Python 验证
# ---------------------------------------------------------------------------
INSTALL_DIR="$WORK_DIR/install"
log "开始端到端验证（工作目录 ${WORK_DIR#$ROOT/}；日志不打印秘密）..."
set +e
PYTHONUNBUFFERED=1 python3 "$ROOT/tests/deploy/run_deploy_verification.py" \
  --work-dir "$WORK_DIR" \
  --install-dir "$INSTALL_DIR" \
  --center-package "$CENTER_PACKAGE" \
  --connector-linux "$CONNECTOR_LINUX" \
  --connector-windows "$CONNECTOR_WINDOWS" \
  --center-port "$CENTER_PORT" \
  --connector-port "$CONNECTOR_PORT" \
  --project "$PROJECT" \
  --access-host "$ACCESS_HOST"
PY_RC=$?
set -e

# ---------------------------------------------------------------------------
# 清理、残留校验与开发栈/人工验收栈保持健康校验
# ---------------------------------------------------------------------------
if [ "$KEEP_WORK" -eq 1 ]; then
  CLEANUP_DONE=1
  log "保留工作目录与临时资源（--keep-work）：${WORK_DIR}"
  printf '  手动清理示例:\n' >&2
  printf '    bash %s/install/center.sh down --volumes\n' "$WORK_DIR" >&2
  printf '    docker image rm -f %s-center:* %s-embedding:*\n' "$PROJECT" "$PROJECT" >&2
  printf '    rm -rf %s\n' "$WORK_DIR" >&2
  exit "$PY_RC"
fi

log "清理临时资源（项目 ${PROJECT}）..."
cleanup_stack
# 等待网络/卷/端口释放（Docker 清理为同步操作，留少量余量）。
sleep 1

RESIDUE=""
[ -z "$(project_containers || true)" ] || RESIDUE="$RESIDUE containers"
[ -z "$(project_networks || true)" ] || RESIDUE="$RESIDUE networks"
[ -z "$(project_volumes || true)" ] || RESIDUE="$RESIDUE volumes"
[ -z "$(project_images || true)" ] || RESIDUE="$RESIDUE images"
RESIDUE="${RESIDUE# }"
PORT_RESIDUE=""
port_free "$CENTER_PORT" || PORT_RESIDUE="$PORT_RESIDUE center:$CENTER_PORT"
port_free "$CONNECTOR_PORT" || PORT_RESIDUE="$PORT_RESIDUE connector:$CONNECTOR_PORT"
port_free "$CONNECTOR_MCP_PORT" || PORT_RESIDUE="$PORT_RESIDUE mcp:$CONNECTOR_MCP_PORT"
PORT_RESIDUE="${PORT_RESIDUE# }"

STACK_OK=1
STACK_POST="$(stack_snapshot)"
if [ -z "$STACK_PRE" ]; then
  log "开发栈/人工验收栈未运行（跳过保持健康校验）"
else
  while IFS=$'\t' read -r name status; do
    [ -n "$name" ] || continue
    line="$(printf '%s\n' "$STACK_POST" | awk -F'\t' -v n="$name" '$1 == n { print; exit }')"
    if [ -z "$line" ]; then
      printf 'ERROR: 验证前运行的 %s 现已不存在\n' "$name" >&2
      STACK_OK=0
      continue
    fi
    new_status="${line#*$'\t'}"
    case "$status" in
      *"(healthy)"*)
        case "$new_status" in *"(healthy)"*) ;; *) printf 'ERROR: %s 健康状态变化: %s -> %s\n' "$name" "$status" "$new_status" >&2; STACK_OK=0 ;; esac
        ;;
      Up*)
        case "$new_status" in Up*) ;; *) printf 'ERROR: %s 运行状态变化: %s -> %s\n' "$name" "$status" "$new_status" >&2; STACK_OK=0 ;; esac
        ;;
    esac
  done <<< "$STACK_PRE"
fi

if [ -n "$RESIDUE" ]; then
  printf 'ERROR: 清理后仍有项目残留资源: %s\n' "$RESIDUE" >&2
  FINAL_RC=1
elif [ -n "$PORT_RESIDUE" ]; then
  printf 'ERROR: 清理后端口仍被占用: %s\n' "$PORT_RESIDUE" >&2
  FINAL_RC=1
elif [ "$STACK_OK" -ne 1 ]; then
  printf 'ERROR: 开发栈/人工验收栈健康状态发生变化\n' >&2
  FINAL_RC=1
else
  FINAL_RC="$PY_RC"
fi

# 保存清理/栈状态摘要（仅非秘密），然后删除工作目录。
{
  echo "cleanup_residue: ${RESIDUE:-none}"
  echo "cleanup_port_residue: ${PORT_RESIDUE:-none}"
  echo "stacks_ok: ${STACK_OK}"
  echo "python_rc: ${PY_RC}"
  echo "final_rc: ${FINAL_RC}"
  echo "stacks_after:"
  printf '%s\n' "$STACK_POST" | sed 's/^/  /'
} >"$WORK_DIR/cleanup-summary.txt" 2>/dev/null || true

printf '\n================ 清理与保持校验 ================\n' >&2
printf '  清理结果: %s\n' "$([ -z "$RESIDUE" ] && [ -z "$PORT_RESIDUE" ] && echo '无残留容器/网络/卷/镜像；临时端口空闲' || echo "有残留: ${RESIDUE} ${PORT_RESIDUE}")" >&2
printf '  端口 %s/%s/%s（中心/连接器/默认 MCP）: %s\n' "$CENTER_PORT" "$CONNECTOR_PORT" "$CONNECTOR_MCP_PORT" "$([ -z "$PORT_RESIDUE" ] && echo '空闲' || echo '仍被占用')" >&2
if [ -z "$STACK_PRE" ]; then
  printf '  开发栈/人工验收栈: 未运行（跳过）\n' >&2
else
  while IFS=$'\t' read -r name status; do
    [ -n "$name" ] && printf '  %s: %s\n' "$name" "$status" >&2
  done <<< "$STACK_POST"
  printf '  保持健康: %s\n' "$([ "$STACK_OK" -eq 1 ] && echo 'ok（验证前运行的开发栈/人工验收栈仍运行且健康状态未降级）' || echo 'FAIL')" >&2
fi
printf '  工作目录: %s\n' "已清理（${WORK_DIR}）" >&2
printf '================================================\n' >&2

rm -rf "$WORK_DIR" 2>/dev/null || true
CLEANUP_DONE=1
exit "$FINAL_RC"

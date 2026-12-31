#!/usr/bin/env bash
# 一键准备 feedstock 演示环境：重置数据 → 启动 Compose 栈 → 准备/启动 Go 演示连接器 → 灌入示例数据。
#
# 用法：
#   bash scripts/demo-up.sh [--no-build] [--skip-connector-build]
#
# 行为：
#   - 先停止演示连接器容器、重置 feedstock Compose 数据卷（pgdata/center-data）与 tmp/demo；
#     仓库固定测试 CA（docker/certs/test-ca.crt）不会改变，已安装信任的浏览器无需重装；
#     即每次执行都是一套干净的演示数据（不可保留旧演示数据）。
#   - 默认构建 center/embedding 镜像；--no-build 使用已有镜像（更快）。
#   - 演示连接器以 Go 二进制运行在 Docker 容器中（host 网络、挂载当前代码/部署根目录同路径，
#     使配置中的证书/存储绝对路径可直接使用；日志用 docker logs <容器名> 查看）：
#       * 开发工作区（默认）：调用 scripts/build-connector-binaries.sh 构建 Go 三二进制到
#         tmp/connector-binaries/，用最小运行镜像（RUNTIME_IMAGE，默认 debian:bookworm-slim）启动；
#       * 独立部署（FEEDSTOCK_DEPLOYED=1 或存在 ../deploy.env）：用快照内 docker/connector.Dockerfile
#         构建连接器镜像（默认 <project>-connector:<短提交>，可用 CONNECTOR_IMAGE 覆盖），
#         不要求宿主机 Go/Node；已有镜像直接复用；
#       * 可用 DEMO_CONNECTOR_MODE=binaries|image 显式覆盖；--skip-connector-build 跳过构建
#         （复用已有二进制/镜像；缺失时直接失败并提示）。
#   - 调用 scripts/seed-demo.py 通过公开 API 写入固定演示账号、12 个演示项目、授权与审计；
#     以 Docker 容器启动两个连接器（前缀/端口由 compose.env 的 CONNECTOR_CONTAINER_PREFIX / DEMO_CONNECTOR_PORTS /
#     DEMO_CONNECTOR_MCP_PORTS 决定，开发演示默认 feedstock-dev-demo-connector-* / 9443,9444，MCP HTTP 回环 9445,9446；
#     独立部署见 docs/demo-deploy.md）并保持运行，供浏览器取数。
#   - 结束后演示栈与连接器保持运行；演示账号、URL 与数据摘要写入 tmp/demo/DEMO-SUMMARY.md。
#   - 隔离：独立演示部署通过 COMPOSE_PROJECT_NAME/COMPOSE_NETWORK/CENTER_PORT/CENTER_IMAGE/EMBEDDING_IMAGE
#     等环境变量与开发栈并存；本脚本自身不写死项目名/端口/容器名。
#
# 停止：bash scripts/demo-down.sh [--volumes] [--purge]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib.sh
source "$SCRIPT_DIR/lib.sh"

BUILD=1
BUILD_CONNECTOR=1

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --no-build) BUILD=0; shift ;;
    --skip-connector-build) BUILD_CONNECTOR=0; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "demo-up: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

require_cmd docker openssl curl python3
ensure_docker_config
docker info >/dev/null 2>&1 || die "无法连接 Docker daemon；请确认 Docker 已启动"
cd "$ROOT"

# 读取 deploy.env（独立部署）中的值；不 source，避免执行任意内容。
deploy_env_get() {
  local key="$1" file="$ROOT/../deploy.env"
  [ -f "$file" ] || return 0
  env_get "$key" "$file" 2>/dev/null || true
}

# 独立部署：中心镜像的 APP_COMMIT 必须取部署快照提交，而不是 git HEAD。
# app/ 位于开发仓库 tmp/ 下时，git HEAD 可能指向外层开发仓库（例如 main），
# 导致 deploy.env/DEPLOY-INFO 与 center --version 不一致。
if [ "${FEEDSTOCK_DEPLOYED:-0}" = "1" ] || [ -f "$ROOT/../deploy.env" ]; then
  _deployed_commit="${DEPLOY_COMMIT:-}"
  [ -n "$_deployed_commit" ] || _deployed_commit="$(deploy_env_get DEPLOY_COMMIT)"
  if [ -n "$_deployed_commit" ]; then
    export APP_COMMIT="$_deployed_commit"
  fi
fi

# 取值优先级：当前环境变量 > tmp/compose.env > 默认值。
env_or_compose() {
  local key="$1" def="${2:-}" val
  val="${!key:-}"
  if [ -n "$val" ]; then printf '%s' "$val"; return 0; fi
  val="$(env_get "$key" 2>/dev/null || true)"
  if [ -n "$val" ]; then printf '%s' "$val"; return 0; fi
  printf '%s' "$def"
}

# 演示连接器容器名前缀（用于停止/兜底清理残留容器）：环境变量 > compose.env > deploy.env > 默认。
resolve_container_prefix() {
  local prefix="${CONNECTOR_CONTAINER_PREFIX:-}"
  [ -n "$prefix" ] || prefix="$(env_get CONNECTOR_CONTAINER_PREFIX 2>/dev/null || true)"
  [ -n "$prefix" ] || prefix="$(deploy_env_get CONNECTOR_CONTAINER_PREFIX)"
  printf '%s' "${prefix:-feedstock-dev-demo-connector}"
}

# 运行连接器容器的最小镜像（Go 静态二进制可直接运行）：CONNECTOR_RUNTIME_IMAGE > RUNTIME_IMAGE > debian:bookworm-slim。
resolved_runtime_image() {
  env_or_compose CONNECTOR_RUNTIME_IMAGE "$(env_or_compose RUNTIME_IMAGE 'debian:bookworm-slim')"
}

# 演示连接器运行方式：显式 DEMO_CONNECTOR_MODE 优先；独立部署默认 image，其余默认 binaries。
resolve_connector_mode() {
  local mode="${DEMO_CONNECTOR_MODE:-}"
  if [ -z "$mode" ]; then
    if [ "${FEEDSTOCK_DEPLOYED:-0}" = "1" ] || [ -f "$ROOT/../deploy.env" ]; then
      mode="image"
    else
      mode="binaries"
    fi
  fi
  case "$mode" in
    binaries|image) printf '%s' "$mode" ;;
    *) die "DEMO_CONNECTOR_MODE 只能是 binaries 或 image（收到: $mode）" ;;
  esac
}

# 开发工作区：用 Go 工具链构建三二进制（scripts/build-connector-binaries.sh → CONNECTOR_BIN_DIR）。
prepare_connector_binaries() {
  if [ "$BUILD_CONNECTOR" -eq 0 ]; then
    if connector_built; then
      ok "复用已有连接器 Go 三二进制: ${CONNECTOR_BIN_DIR#$ROOT/}"
      return 0
    fi
    die "指定了 --skip-connector-build，但未找到连接器三二进制（${CONNECTOR_BIN_DIR#$ROOT/}/）；请去掉该选项以自动构建，或先运行 bash scripts/build-connector-binaries.sh"
  fi
  if connector_binaries_up_to_date; then
    ok "复用已有连接器 Go 三二进制: ${CONNECTOR_BIN_DIR#$ROOT/}"
    return 0
  fi
  log "构建连接器 Go 三二进制（scripts/build-connector-binaries.sh → ${CONNECTOR_BIN_DIR#$ROOT/}）..."
  build_connector_binaries || die "连接器 Go 二进制构建失败；请先运行 bash scripts/setup-env.sh 准备 Go 工具链"
  connector_built || die "连接器构建后仍缺少 feedstock-connector / feedstock-connector-download / feedstock-connector-ingest（${CONNECTOR_BIN_DIR#$ROOT/}）"
  ok "连接器 Go 三二进制已构建"
}

# 独立部署：从快照内 docker/connector.Dockerfile 构建 Go 连接器镜像（多阶段构建，不要求宿主机 Go/Node）。
prepare_connector_image() {
  local arch app_version commit short release project image
  local build_image runtime_image go_url goproxy gosumdb log_file
  case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) die "不支持的构建主机架构: $(uname -m)（当前支持 x86_64/arm64）" ;;
  esac
  app_version="$(tr -d '\r\n' < "$ROOT/src/cmd/feedstock-connector/VERSION" 2>/dev/null || true)"
  [ -n "$app_version" ] || die "缺少应用版本文件: src/cmd/feedstock-connector/VERSION"
  commit="${DEPLOY_COMMIT:-}"
  [ -n "$commit" ] || commit="$(deploy_env_get DEPLOY_COMMIT)"
  [ -n "$commit" ] || commit="$(env_get APP_COMMIT 2>/dev/null || true)"
  [ -n "$commit" ] || commit="$(git -C "$ROOT" rev-parse HEAD 2>/dev/null || true)"
  commit="${commit:-unknown}"
  short="${commit:0:9}"
  release="${app_version}-${short}"
  project="${COMPOSE_PROJECT_NAME:-}"
  [ -n "$project" ] || project="$(env_get COMPOSE_PROJECT_NAME 2>/dev/null || true)"
  [ -n "$project" ] || project="$(deploy_env_get COMPOSE_PROJECT_NAME)"
  [ -n "$project" ] || project="feedstock"
  image="${CONNECTOR_IMAGE:-}"
  [ -n "$image" ] || image="$(deploy_env_get CONNECTOR_IMAGE)"
  [ -n "$image" ] || image="${project}-connector:${short}"
  CONNECTOR_IMAGE="$image"

  if docker image inspect "$image" >/dev/null 2>&1; then
    ok "复用已有连接器镜像: ${image}（${release}）"
    return 0
  fi
  if [ "$BUILD_CONNECTOR" -eq 0 ]; then
    die "指定了 --skip-connector-build，但连接器镜像 ${image} 不存在；请去掉该选项以从快照 Dockerfile 构建"
  fi
  [ -f "$ROOT/docker/connector.Dockerfile" ] || die "缺少连接器镜像 Dockerfile: docker/connector.Dockerfile"

  build_image="$(env_or_compose CONNECTOR_BUILD_IMAGE 'debian:bookworm-slim')"
  runtime_image="$(resolved_runtime_image)"
  go_url="$(env_or_compose CONNECTOR_GO_DOWNLOAD_URL "$(env_or_compose GO_DOWNLOAD_URL "https://golang.google.cn/dl/go1.23.6.linux-${arch}.tar.gz")")"
  if [ "$arch" != "amd64" ] && [ "$go_url" = "https://golang.google.cn/dl/go1.23.6.linux-amd64.tar.gz" ]; then
    go_url="https://golang.google.cn/dl/go1.23.6.linux-${arch}.tar.gz"
  fi
  goproxy="$(env_or_compose GOPROXY 'https://goproxy.cn,direct')"
  gosumdb="$(env_or_compose GOSUMDB 'off')"
  mkdir -p "$ROOT/tmp/logs"
  log_file="$ROOT/tmp/logs/connector-image-build.log"
  log "构建连接器镜像 ${image}（${release}，Go 多阶段构建，不依赖宿主机 Go/Node）..."
  if ! docker build \
      -f "$ROOT/docker/connector.Dockerfile" \
      -t "$image" \
      --build-arg "BUILD_IMAGE=${build_image}" \
      --build-arg "RUNTIME_IMAGE=${runtime_image}" \
      --build-arg "GO_DOWNLOAD_URL=${go_url}" \
      --build-arg "GOPROXY=${goproxy}" \
      --build-arg "GOSUMDB=${gosumdb}" \
      --build-arg "APP_COMMIT=${commit}" \
      --build-arg "APP_VERSION=${release}" \
      "$ROOT" >"$log_file" 2>&1; then
    tail -n 30 "$log_file" >&2 || true
    die "连接器镜像构建失败（日志: ${log_file#$ROOT/}）"
  fi
  ok "连接器镜像已构建: ${image}"
}

log "准备演示环境（每次执行都会重置演示数据）"
log "停止上一次演示连接器与 Compose 栈..."
CONNECTOR_PREFIX="$(resolve_container_prefix)"
bash "$SCRIPT_DIR/demo-down.sh" --volumes --purge >/dev/null 2>&1 || true
# 兜底：清理本演示前缀下可能残留的连接器容器（不触碰其他 Compose 项目/独立部署）。
docker rm -f "${CONNECTOR_PREFIX}-zhangwei" "${CONNECTOR_PREFIX}-wangqiang" >/dev/null 2>&1 || true
rm -rf "$ROOT/tmp/demo"
mkdir -p "$ROOT/tmp/demo"

# 1) 启动 Compose 栈（center/embedding/db + 证书与 compose.env）。
if [ "$BUILD" -eq 1 ]; then
  log "构建并启动 Compose 栈..."
  bash "$SCRIPT_DIR/dev-up.sh"
else
  log "启动 Compose 栈（--no-build）..."
  bash "$SCRIPT_DIR/dev-up.sh" --no-build
fi

# 2) 准备演示连接器运行时（开发工作区：Go 三二进制；独立部署：快照 Dockerfile 构建的镜像）。
CONNECTOR_MODE="$(resolve_connector_mode)"
export DEMO_CONNECTOR_MODE="$CONNECTOR_MODE"
if [ "$CONNECTOR_MODE" = "binaries" ]; then
  prepare_connector_binaries
  export DEMO_CONNECTOR_BIN_DIR="$CONNECTOR_BIN_DIR"
  export DEMO_CONNECTOR_RUNTIME_IMAGE="$(resolved_runtime_image)"
else
  prepare_connector_image
  export DEMO_CONNECTOR_IMAGE="$CONNECTOR_IMAGE"
fi

# 3) 写入演示数据（启动连接器、接入项目、构造授权、自检）。
log "写入演示账号、项目、授权与审计（全部为合成示例数据）..."
python3 "$SCRIPT_DIR/seed-demo.py" --repo-root "$ROOT" --demo-dir "$ROOT/tmp/demo"

# 4) 输出提示（不打印连接器凭据/密钥）。
port="$(center_port)"
sum="$ROOT/tmp/demo/DEMO-SUMMARY.md"
conn_ports="$(env_get DEMO_CONNECTOR_PORTS || true)"; conn_ports="${conn_ports:-9443,9444}"
conn_mcp_ports="$(env_get DEMO_CONNECTOR_MCP_PORTS || true)"; conn_mcp_ports="${conn_mcp_ports:-9445,9446}"
conn_prefix="$(env_get CONNECTOR_CONTAINER_PREFIX || true)"; conn_prefix="${conn_prefix:-feedstock-dev-demo-connector}"
IFS=',' read -r conn_port_1 conn_port_2 _rest <<< "$conn_ports"
IFS=',' read -r conn_mcp_port_1 conn_mcp_port_2 _mcp_rest <<< "$conn_mcp_ports"
project="$(compose_project_name)"
if [ "$CONNECTOR_MODE" = "image" ]; then
  connector_runtime_hint="Go 连接器镜像 ${CONNECTOR_IMAGE:-（未记录）}"
else
  connector_runtime_hint="Go 三二进制 ${CONNECTOR_BIN_DIR#$ROOT/}（运行镜像 ${DEMO_CONNECTOR_RUNTIME_IMAGE:-debian:bookworm-slim}）"
fi
if [ -f "$ROOT/../deploy.env" ] || [ "${FEEDSTOCK_DEPLOYED:-0}" = "1" ]; then
  reset_hint="$(cd "$ROOT/.." && pwd)/demo.sh up"
  stop_hint="$(cd "$ROOT/.." && pwd)/demo.sh down --volumes --purge"
else
  reset_hint="bash scripts/demo-up.sh"
  stop_hint="bash scripts/demo-down.sh --volumes --purge"
fi
cat >&2 <<EOF

feedstock 演示环境已就绪：
  访问地址   https://localhost:${port}/
  Compose    project=${project}（独立部署与开发栈按项目/端口/镜像/卷/容器名隔离）
  CA 证书    docker/certs/test-ca.crt（仓库固定测试 CA，安装一次即可；即 ${CERT_DIR}/ca.crt；Windows 步骤见 docs/demo.md）
  演示账号   admin / DemoAdmin123（系统管理员）
             zhangwei / DemoUser123（张伟，运营负责人 / 资源所有者）
             lina / DemoUser123（李娜，运营分析 / 普通用户）
             wangqiang / DemoUser123（王强，研发负责人 / 资源所有者）
             chenjing / DemoUser123（陈静，市场专员 / 普通用户）
  演示数据   12 个项目、2 个在线连接器、2 个用户组、pending/active/rejected/revoked 授权与审计记录
  连接器     由 Docker 容器 ${conn_prefix}-zhangwei / ${conn_prefix}-wangqiang 运行（${connector_runtime_hint}；host 网络，HTTPS ${conn_port_1}/${conn_port_2}；本地 MCP HTTP 回环 ${conn_mcp_port_1}/${conn_mcp_port_2}）
  说明文档   ${sum#$ROOT/}
  演示动线   docs/demo.md
  重置数据   ${reset_hint}
  停止环境   ${stop_hint}
EOF

if [ ! -f "$sum" ]; then
  die "未生成演示摘要 ${sum}；请检查 seed-demo 输出"
fi
ok "演示环境准备完成"

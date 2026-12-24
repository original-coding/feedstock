#!/usr/bin/env bash
# 一键准备 feedstock 演示环境：重置数据 → 启动 Compose 栈 → 构建/启动演示连接器 → 灌入示例数据。
#
# 用法：
#   bash scripts/demo-up.sh [--no-build] [--skip-connector-build]
#
# 行为：
#   - 先停止演示连接器容器、重置 feedstock Compose 数据卷（pgdata/center-data）与 tmp/demo；
#     仓库固定测试 CA（docker/certs/test-ca.crt）不会改变，已安装信任的浏览器无需重装；
#     即每次执行都是一套干净的演示数据（不可保留旧演示数据）。
#   - 默认构建 center/embedding 镜像；--no-build 使用已有镜像（更快）。
#   - 构建连接器 dist（缺失时用 Docker node 镜像构建，不要求宿主机 Node/npm；--skip-connector-build 时跳过）。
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

log "准备演示环境（每次执行都会重置演示数据）"
log "停止上一次演示连接器与 Compose 栈..."
bash "$SCRIPT_DIR/demo-down.sh" --volumes --purge >/dev/null 2>&1 || true
# 兜底：清理本演示前缀下可能残留的连接器容器（不触碰其他 Compose 项目/独立部署）。
_residual_prefix="${CONNECTOR_CONTAINER_PREFIX:-$(env_get CONNECTOR_CONTAINER_PREFIX || true)}"
_residual_prefix="${_residual_prefix:-feedstock-dev-demo-connector}"
docker rm -f "${_residual_prefix}-zhangwei" "${_residual_prefix}-wangqiang" >/dev/null 2>&1 || true
unset _residual_prefix
rm -rf "$ROOT/tmp/demo"
mkdir -p "$ROOT/tmp/demo"

# 1) 连接器构建产物（seed-demo 会启动 node dist/server.js）。
#    在 Docker node 镜像里构建，使独立演示部署不依赖宿主机的 Node/npm/开发工具链。
build_connector_dist() {
  local node_image
  node_image="$(env_get NODE_IMAGE || true)"
  node_image="${node_image:-${NODE_IMAGE:-node:20-slim}}"
  log "构建连接器（Docker ${node_image}：npm ci + npm run build）..."
  docker run --rm     --user "$(id -u):$(id -g)"     -e HOME=/tmp -e npm_config_cache=/tmp/npm-cache     -v "$ROOT:$ROOT" -w "$ROOT/src/connector"     "$node_image" sh -c 'npm ci --no-audit --no-fund >/dev/null && npm run build >/dev/null'
}
if [ "$BUILD_CONNECTOR" -eq 1 ] && ! connector_built; then
  build_connector_dist
  ok "连接器构建完成"
elif connector_built; then
  ok "复用已有连接器构建产物"
else
  warn "连接器未构建且指定了 --skip-connector-build；seed-demo 启动连接器可能失败"
fi

# 2) 启动 Compose 栈。
if [ "$BUILD" -eq 1 ]; then
  log "构建并启动 Compose 栈..."
  bash "$SCRIPT_DIR/dev-up.sh"
else
  log "启动 Compose 栈（--no-build）..."
  bash "$SCRIPT_DIR/dev-up.sh" --no-build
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
  连接器     由 Docker 容器 ${conn_prefix}-zhangwei / ${conn_prefix}-wangqiang 运行（host 网络，HTTPS ${conn_port_1}/${conn_port_2}；本地 MCP HTTP 回环 ${conn_mcp_port_1}/${conn_mcp_port_2}）
  说明文档   ${sum#$ROOT/}
  演示动线   docs/demo.md
  重置数据   ${reset_hint}
  停止环境   ${stop_hint}
EOF

if [ ! -f "$sum" ]; then
  die "未生成演示摘要 ${sum}；请检查 seed-demo 输出"
fi
ok "演示环境准备完成"

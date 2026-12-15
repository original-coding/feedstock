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
#   - 构建连接器 dist（缺失或 --skip-connector-build 时跳过）。
#   - 调用 scripts/seed-demo.py 通过公开 API 写入固定演示账号、12 个演示项目、授权与审计；
#     以 Docker 容器启动两个连接器（feedstock-demo-connector-*，host 网络，9443/9444）并保持运行，供浏览器取数。
#   - 结束后演示栈与连接器保持运行；演示账号、URL 与数据摘要写入 tmp/demo/DEMO-SUMMARY.md。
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

require_cmd docker openssl curl node npm python3
ensure_docker_config
docker info >/dev/null 2>&1 || die "无法连接 Docker daemon；请确认 Docker 已启动"
cd "$ROOT"

log "准备演示环境（每次执行都会重置演示数据）"
log "停止上一次演示连接器与 Compose 栈..."
bash "$SCRIPT_DIR/demo-down.sh" --volumes --purge >/dev/null 2>&1 || true
# 兜底：清理可能残留的演示连接器容器（固定名称，仅本演示使用）。
docker rm -f feedstock-demo-connector-zhangwei feedstock-demo-connector-wangqiang >/dev/null 2>&1 || true
rm -rf "$ROOT/tmp/demo"
mkdir -p "$ROOT/tmp/demo"

# 1) 连接器构建产物（seed-demo 会启动 node dist/server.js）。
if [ "$BUILD_CONNECTOR" -eq 1 ] && ! connector_built; then
  log "构建连接器（npm ci + npm run build）..."
  (cd "$ROOT/src/connector" && npm ci --no-audit --no-fund >/dev/null && npm run build >/dev/null)
  ok "连接器构建完成"
elif connector_built; then
  ok "复用已有连接器构建产物"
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
cat >&2 <<EOF

feedstock 演示环境已就绪：
  访问地址   https://localhost:${port}/
  CA 证书    docker/certs/test-ca.crt（仓库固定测试 CA，安装一次即可；即 ${CERT_DIR}/ca.crt；Windows 步骤见 docs/demo.md）
  演示账号   admin / DemoAdmin123（系统管理员）
             zhangwei / DemoUser123（张伟，运营负责人 / 资源所有者）
             lina / DemoUser123（李娜，运营分析 / 普通用户）
             wangqiang / DemoUser123（王强，研发负责人 / 资源所有者）
             chenjing / DemoUser123（陈静，市场专员 / 普通用户）
  演示数据   12 个项目、2 个在线连接器、2 个用户组、pending/active/rejected/revoked 授权与审计记录
  连接器     由 Docker 容器 feedstock-demo-connector-* 运行（host 网络，9443/9444）
  说明文档   ${sum#$ROOT/}
  演示动线   docs/demo.md
  重置数据   bash scripts/demo-up.sh
  停止环境   bash scripts/demo-down.sh --volumes --purge
EOF

if [ ! -f "$sum" ]; then
  die "未生成演示摘要 ${sum}；请检查 seed-demo 输出"
fi
ok "演示环境准备完成"

#!/usr/bin/env bash
# 停止 feedstock 本地/验收栈。
#
# 用法：
#   bash scripts/dev-down.sh [--volumes] [--purge]
#
#   （默认）    停止并移除容器/网络；保留命名卷（pgdata、center-data）与 tmp/ 下的密钥/证书。
#   --volumes   同时删除命名卷（数据库与 /data 丢失；不可恢复；下次 dev-up 会重建 admin 初始密码）。
#   --purge     额外清理 tmp/e2e（E2E 产物、连接器配置/存储/日志）与 tmp/connector-package。
#   同时停止由 E2E 启动的本机连接器进程（tmp/e2e/connector.pid）。
#
# 注意：MVP 不提供备份/恢复；--volumes 会永久删除本地数据。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib.sh
source "$SCRIPT_DIR/lib.sh"

require_dev_project

VOLUMES=0
PURGE=0

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --volumes) VOLUMES=1; shift ;;
    --purge) PURGE=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "dev-down: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

require_cmd docker
ensure_docker_config

# 1. 停止 E2E 连接器（若由脚本/Web 测试启动）。
stop_e2e_connector

# 2. 停止 Compose（env 文件缺失时用占位 JWT_SECRET 以便解析 compose 文件）。
down_args=(down --remove-orphans)
if [ "$VOLUMES" -eq 1 ]; then
  down_args+=(-v)
fi

if [ -f "$ENV_FILE" ]; then
  log "停止 Compose（${down_args[*]}）..."
  compose "${down_args[@]}" 2>&1 || die "compose down 失败"
else
  warn "未找到 $ENV_FILE；以占位环境变量停止 Compose"
  JWT_SECRET=unused docker compose -p "$(compose_project_name)" -f "$COMPOSE_FILE" "${down_args[@]}" 2>&1 || die "compose down 失败"
fi

# 3. 清理临时产物（可选）。
if [ "$PURGE" -eq 1 ]; then
  log "清理 tmp/e2e 与 tmp/connector-package ..."
  rm -rf "$E2E_DIR" "$ROOT/tmp/connector-package"
fi

if [ "$VOLUMES" -eq 1 ]; then
  ok "容器、网络与命名卷（pgdata、center-data）已删除；本地数据已丢失"
else
  ok "容器与网络已停止/移除；命名卷 pgdata、center-data 保留"
fi
if [ "$PURGE" -eq 1 ]; then
  ok "已清理 tmp/e2e 与 tmp/connector-package"
fi

#!/bin/sh
# feedstock 中心容器入口：先执行数据库迁移，再启动服务。
# 用法：
#   center-entrypoint.sh [serve]   # 默认：migrate 后 serve
#   center-entrypoint.sh migrate   # 仅迁移
#   center-entrypoint.sh health --url ... --ca ...  # 透传其他子命令
# 迁移失败时立刻退出且不启动服务；日志只写 stdout/stderr，不打印秘密。
set -eu

BIN="${FEEDSTOCK_CENTER_BIN:-/usr/local/bin/feedstock-center}"
CMD="${1:-serve}"

if [ "$CMD" = "serve" ]; then
  echo "center-entrypoint: running database migrations" >&2
  "$BIN" migrate
  echo "center-entrypoint: migrations complete; starting center serve" >&2
  exec "$BIN" serve
fi

exec "$BIN" "$@"

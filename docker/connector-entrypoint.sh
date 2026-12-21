#!/bin/sh
# feedstock 连接器容器入口。
#   serve --config /data/connector.json   常驻服务
#   setup [选项...]                       终端/非交互配置（一次性容器执行）
#   ingest --config ... --request ...     本机接入（通过 serve 容器的本地 HTTPS 接口）
# 其他参数透传给 CLI（--help/--version 等）。日志只写 stdout/stderr，不打印秘密。
set -eu

if [ "${1:-}" = "serve" ]; then
  shift
  exec node /app/dist/server.js "$@"
fi

exec node /app/dist/cli.js "$@"

#!/usr/bin/env bash
# feedstock 连接器实例控制入口（Linux，安装为 <安装目录>/connector.sh）。
#
# 本脚本只做最小引导：定位自身所在安装目录，设置控制入口环境变量，然后
# exec app/bin/feedstock-connector。所有实例选择、启停、日志、setup、ca、
# mcp config、ingest/download 委托与卸载逻辑都在 Go 二进制中实现。
set -euo pipefail

SELF="${BASH_SOURCE[0]}"
if command -v readlink >/dev/null 2>&1; then
  RESOLVED="$(readlink -f "$SELF" 2>/dev/null || printf '%s' "$SELF")"
else
  RESOLVED="$SELF"
fi
INSTALL_DIR="$(cd "$(dirname "$RESOLVED")" && pwd -P)"
BIN="$INSTALL_DIR/app/bin/feedstock-connector"

if [ ! -x "$BIN" ]; then
  printf '错误：未找到连接器程序：%s\n' "$BIN" >&2
  printf '下一步：请重新运行连接器安装器恢复安装，或运行 bash install-connector.sh --help 查看用法。\n' >&2
  exit 2
fi

export FEEDSTOCK_CONNECTOR_CONTROL_ENTRY=1
export FEEDSTOCK_CONNECTOR_INSTALL_DIR="$INSTALL_DIR"
exec "$BIN" "$@"

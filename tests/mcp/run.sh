#!/usr/bin/env bash
# MCP 自动化测试入口（离线、可重复）：构建真实二进制 → 运行 tests/mcp 黑盒测试。
#
# 用法：
#   bash tests/mcp/run.sh                 # 构建 tmp/feedstock-mcp 并运行全部测试
#   bash tests/mcp/run.sh --no-build      # 复用已有 tmp/feedstock-mcp
#   bash tests/mcp/run.sh --binary /path/to/feedstock-mcp
#   bash tests/mcp/run.sh -k search       # 其余参数传给 unittest（如 -k 过滤测试名）
#
# 覆盖：MCP 契约一致性（tools/list、initialize、示例、错误）、stdio 协议与错误、
# Streamable HTTP 认证/版本头/Origin/TLS、四个工具的行为与下载安全。
# 真实中心+连接器+真实 ticket 的实栈验证见 scripts/e2e-mcp.sh。
#
# 依赖：Go 工具链（构建二进制）、Python 3 标准库、openssl（测试 PKI）。
# 不访问真实中心/连接器，不读写仓库数据卷或 tmp/e2e；所有临时文件在系统临时目录。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
cd "$ROOT"

ENV_SH="${FEEDSTOCK_ENV_SH:-$ROOT/tmp/.toolchain/env.sh}"
if [ -f "$ENV_SH" ]; then
  # shellcheck disable=SC1090
  source "$ENV_SH"
fi

BUILD=1
BINARY=""
UNITTEST_ARGS=()
while [ $# -gt 0 ]; do
  case "$1" in
    --no-build) BUILD=0; shift ;;
    --binary) BINARY="${2:?--binary 需要路径}"; shift 2 ;;
    --binary=*) BINARY="${1#--binary=}"; shift ;;
    -h|--help)
      sed -n '2,17p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *) UNITTEST_ARGS+=("$1"); shift ;;
  esac
done

require_cmd() {
  command -v "$1" >/dev/null 2>&1 || { echo "tests/mcp: 缺少命令 $1；请先运行 bash scripts/setup-env.sh 或安装对应工具链。" >&2; exit 2; }
}

require_cmd python3
require_cmd openssl

if [ -z "$BINARY" ]; then
  BINARY="$ROOT/tmp/feedstock-mcp"
  if [ "$BUILD" -eq 1 ]; then
    require_cmd go
    echo "[mcp-tests] 构建 MCP 二进制: tmp/feedstock-mcp" >&2
    go build -o "$BINARY" ./src/cmd/feedstock-mcp
  fi
fi
[ -x "$BINARY" ] || { echo "tests/mcp: 未找到可执行 MCP 二进制 $BINARY（去掉 --no-build 或提供 --binary）" >&2; exit 2; }

echo "[mcp-tests] 运行 tests/mcp（binary=$BINARY）" >&2
PYTHONPATH="$SCRIPT_DIR" MCP_BIN="$BINARY" PYTHONDONTWRITEBYTECODE=1 \
  python3 -m unittest discover -s "$SCRIPT_DIR" -t "$SCRIPT_DIR" -v "${UNITTEST_ARGS[@]}"

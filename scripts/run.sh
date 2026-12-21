#!/usr/bin/env bash
# 确保项目工具链就绪后执行命令；用于直接运行 npm/go/uv 等裸命令。
# 用法：bash scripts/run.sh <命令> [参数...]
# 例：  bash scripts/run.sh npm test
#       bash scripts/run.sh go version
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}" 2>/dev/null || printf '%s' "${BASH_SOURCE[0]}")")" && pwd -P)"
ROOT="$(cd "$SCRIPT_DIR/.." && pwd -P)"

if [ $# -eq 0 ]; then
  printf '用法: bash scripts/run.sh <命令> [参数...]\n' >&2
  exit 2
fi

# 需要时自动准备/更新项目工具链；已就绪时仅做快速版本检查。
bash "$SCRIPT_DIR/setup-env.sh" --quiet

# shellcheck disable=SC1090
source "$ROOT/tmp/.toolchain/env.sh"
exec "$@"

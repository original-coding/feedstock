#!/usr/bin/env bash
# 加载项目内工具链环境；用法：source scripts/env.sh
# 未准备工具链时提示运行 scripts/setup-env.sh。
_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
_env="$_root/tmp/.toolchain/env.sh"
if [ ! -f "$_env" ]; then
  printf '未找到项目工具链环境: %s\n请先运行: bash scripts/setup-env.sh\n' "$_env" >&2
  unset _root _env
  return 1 2>/dev/null || exit 1
fi
# shellcheck disable=SC1090
source "$_env"
unset _root _env

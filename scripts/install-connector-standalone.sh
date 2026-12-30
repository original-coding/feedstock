#!/usr/bin/env bash
# 仓库内兼容入口：Linux 独立包安装器实现与容器离线包共用 scripts/install-connector.sh
# （安装器按包内容自动识别独立包/容器包）。发布包内该实现统一以 install-connector.sh 名称交付，
# 因此独立包顶层不再携带独立脚本；直接调用本文件等价于调用 install-connector.sh。
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}" 2>/dev/null || printf '%s' "${BASH_SOURCE[0]}")")" && pwd -P)"
exec bash "$SCRIPT_DIR/install-connector.sh" "$@"

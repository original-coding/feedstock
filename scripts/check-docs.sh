#!/usr/bin/env bash
# 文档门禁：README/AGENTS 入口预算与相对链接存在性；不要输出文档正文。
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
exec python3 "$SCRIPT_DIR/check-docs.py" "$@"

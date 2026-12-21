#!/usr/bin/env bash
# Linux 离线安装/更新包端到端验证：中心离线镜像包 + 连接器 Linux 容器包。
# 说明见 tests/deploy/run_offline_package_verification.py 与 docs/connector-container.md。
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
if [ -z "${FEEDSTOCK_SKIP_TOOLCHAIN:-}" ] && [ -f "$ROOT/tmp/.toolchain/env.sh" ]; then
  # shellcheck disable=SC1091
  source "$ROOT/tmp/.toolchain/env.sh"
fi
exec python3 "$ROOT/tests/deploy/run_offline_package_verification.py" "$@"

#!/usr/bin/env bash
# 构建两个自包含的 agent CLI（Go 单文件）：feedstock-connector-download / feedstock-connector-ingest。
#
# 用法：
#   bash scripts/build-agent-cli.sh --out-dir <目录> [--goos <linux|windows>] [--goarch <架构>] [--version <版本>]
#
# 只构建 Go 客户端，不修改连接器服务端、安装布局或本地 API。产物不进入 git。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
OUT_DIR="$ROOT/tmp/agent-cli"
VERSION="dev"
case "$(uname -s 2>/dev/null || printf '')" in
  Linux) GOOS="linux" ;;
  MINGW*|MSYS*|CYGWIN*) GOOS="windows" ;;
  *) GOOS="" ;;
esac
case "$(uname -m 2>/dev/null || printf '')" in
  x86_64|amd64) GOARCH="amd64" ;;
  aarch64|arm64) GOARCH="arm64" ;;
  *) GOARCH="" ;;
esac

usage() {
  awk 'NR == 1 { next } /^# ?/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --out-dir) OUT_DIR="${2:?--out-dir 需要目录}"; shift 2 ;;
    --out-dir=*) OUT_DIR="${1#--out-dir=}"; shift ;;
    --goos) GOOS="${2:?--goos 需要 linux 或 windows}"; shift 2 ;;
    --goos=*) GOOS="${1#--goos=}"; shift ;;
    --goarch) GOARCH="${2:?--goarch 需要架构}"; shift 2 ;;
    --goarch=*) GOARCH="${1#--goarch=}"; shift ;;
    --version) VERSION="${2:?--version 需要版本号}"; shift 2 ;;
    --version=*) VERSION="${1#--version=}"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "build-agent-cli: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

case "${GOOS:-}" in
  linux|windows) ;;
  *) echo "build-agent-cli: 不支持的 GOOS: ${GOOS:-}" >&2; exit 2 ;;
esac
case "${GOARCH:-}" in
  amd64|arm64) ;;
  *) echo "build-agent-cli: 不支持的 GOARCH: ${GOARCH:-}" >&2; exit 2 ;;
esac

GO_BIN="${FEEDSTOCK_GO_BIN:-}"
if [ -z "$GO_BIN" ] || [ ! -x "$GO_BIN" ]; then
  GO_BIN="$ROOT/tmp/.toolchain/go/bin/go"
fi
if [ ! -x "$GO_BIN" ]; then
  GO_BIN="$(command -v go 2>/dev/null || true)"
fi
[ -n "$GO_BIN" ] || { echo "build-agent-cli: 未找到 Go 工具链（先运行 bash scripts/setup-env.sh）" >&2; exit 1; }
[ -d "$ROOT/src/cmd/feedstock-connector-download" ] || { echo "build-agent-cli: 缺少 src/cmd/feedstock-connector-download" >&2; exit 1; }

mkdir -p "$OUT_DIR" "$ROOT/tmp/go-build-cache"
OUT_DIR="$(cd "$OUT_DIR" && pwd -P)"
SUFFIX=""
[ "$GOOS" = "windows" ] && SUFFIX=".exe"

(
  cd "$ROOT"
  GOCACHE="$ROOT/tmp/go-build-cache" GOOS="$GOOS" GOARCH="$GOARCH" CGO_ENABLED=0 \
    "$GO_BIN" build -trimpath \
    -ldflags "-s -w -X github.com/original-coding/feedstock/src/internal/agentcli.Version=$VERSION" \
    -o "$OUT_DIR/feedstock-connector-download$SUFFIX" ./src/cmd/feedstock-connector-download
  GOCACHE="$ROOT/tmp/go-build-cache" GOOS="$GOOS" GOARCH="$GOARCH" CGO_ENABLED=0 \
    "$GO_BIN" build -trimpath \
    -ldflags "-s -w -X github.com/original-coding/feedstock/src/internal/agentcli.Version=$VERSION" \
    -o "$OUT_DIR/feedstock-connector-ingest$SUFFIX" ./src/cmd/feedstock-connector-ingest
)

printf 'agent CLI 已生成:\n  %s\n  %s\n' \
  "$OUT_DIR/feedstock-connector-download$SUFFIX" \
  "$OUT_DIR/feedstock-connector-ingest$SUFFIX" >&2

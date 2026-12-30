#!/usr/bin/env bash
# 构建连接器交付的三个 Go 二进制：feedstock-connector、feedstock-connector-download、feedstock-connector-ingest。
#
# 用法：
#   bash scripts/build-connector-binaries.sh [--out-dir <目录>] [--goos <linux|windows>] [--goarch <amd64|arm64>] [--version <发布版本>] [--commit <完整 commit>]
#
# 选项：
#   --out-dir <目录>   输出目录（默认 tmp/connector-binaries；相对路径按当前工作目录解析）
#   --goos <系统>      目标系统：linux 或 windows（默认按构建主机推断）；windows 产物带 .exe 后缀
#   --goarch <架构>    目标架构：amd64 或 arm64（默认按构建主机推断）
#   --version <版本>   发布版本，注入两个 agent 工具的 agentcli.Version；默认 <应用版本>-<commit 前 9 位>，
#                      应用版本取自 src/cmd/feedstock-connector/VERSION
#   --commit <commit>  完整 40 位 commit，注入主二进制 main.appCommit；默认当前 HEAD
#   -h, --help         显示本帮助
#
# 行为：
#   - 使用项目内 Go 工具链（bash scripts/setup-env.sh 准备；FEEDSTOCK_GO_BIN 可覆盖）；
#   - 以 CGO_ENABLED=0、-trimpath、-s -w、-buildvcs=false 构建；Linux 产物不依赖动态库；
#   - 提交与发布版本只由 --commit/--version 注入，不嵌入构建目录的 Git VCS 状态（避免 worktree/脏状态干扰）；
#   - 先构建到临时目录，三个二进制全部成功后才移入输出目录；任一失败非零退出且不留半成品；
#   - 不修改其他构建/打包脚本，产物不进入 git。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
OUT_DIR="$ROOT/tmp/connector-binaries"
VERSION=""
COMMIT=""
GOOS=""
GOARCH=""

usage() {
  awk 'NR == 1 { next } /^# ?/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

usage_error() { printf 'build-connector-binaries: %s\n' "$*" >&2; exit 2; }
build_error() { printf 'build-connector-binaries: %s\n' "$*" >&2; exit 1; }

while [ $# -gt 0 ]; do
  case "$1" in
    --out-dir)
      [ $# -ge 2 ] && [ -n "$2" ] || usage_error "--out-dir 需要目录"
      OUT_DIR="$2"; shift 2 ;;
    --out-dir=*)
      OUT_DIR="${1#--out-dir=}"
      [ -n "$OUT_DIR" ] || usage_error "--out-dir 需要目录"
      shift ;;
    --goos)
      [ $# -ge 2 ] || usage_error "--goos 需要 linux 或 windows"
      GOOS="$2"; shift 2 ;;
    --goos=*)
      GOOS="${1#--goos=}"; shift ;;
    --goarch)
      [ $# -ge 2 ] || usage_error "--goarch 需要 amd64 或 arm64"
      GOARCH="$2"; shift 2 ;;
    --goarch=*)
      GOARCH="${1#--goarch=}"; shift ;;
    --version)
      [ $# -ge 2 ] || usage_error "--version 需要发布版本"
      VERSION="$2"; shift 2 ;;
    --version=*)
      VERSION="${1#--version=}"; shift ;;
    --commit)
      [ $# -ge 2 ] || usage_error "--commit 需要完整 40 位 commit"
      COMMIT="$2"; shift 2 ;;
    --commit=*)
      COMMIT="${1#--commit=}"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) usage_error "未知参数: $1（见 --help）" ;;
  esac
done

# ---- 目标平台 ----
if [ -z "$GOOS" ]; then
  case "$(uname -s 2>/dev/null || printf '')" in
    Linux) GOOS="linux" ;;
    MINGW*|MSYS*|CYGWIN*) GOOS="windows" ;;
    *) usage_error "无法从构建主机推断 GOOS，请用 --goos 指定 linux 或 windows" ;;
  esac
fi
case "$GOOS" in
  linux|windows) ;;
  *) usage_error "不支持的 --goos: $GOOS（可选 linux、windows）" ;;
esac
if [ -z "$GOARCH" ]; then
  case "$(uname -m 2>/dev/null || printf '')" in
    x86_64|amd64) GOARCH="amd64" ;;
    aarch64|arm64) GOARCH="arm64" ;;
    *) usage_error "无法从构建主机推断 GOARCH，请用 --goarch 指定 amd64 或 arm64" ;;
  esac
fi
case "$GOARCH" in
  amd64|arm64) ;;
  *) usage_error "不支持的 --goarch: $GOARCH（可选 amd64、arm64）" ;;
esac

# ---- commit 与发布版本 ----
if [ -z "$COMMIT" ]; then
  command -v git >/dev/null 2>&1 || build_error "未指定 --commit 且未找到 git；请传入完整 40 位 commit"
  COMMIT="$(git -C "$ROOT" rev-parse --verify 'HEAD^{commit}' 2>/dev/null || true)"
  [ -n "$COMMIT" ] || build_error "无法解析当前 HEAD；请传入完整 40 位 commit（--commit）"
fi
COMMIT="$(printf '%s' "$COMMIT" | tr '[:upper:]' '[:lower:]')"
[[ "$COMMIT" =~ ^[0-9a-f]{40}$ ]] || usage_error "--commit 需要完整 40 位十六进制 commit（收到: $COMMIT）"

if [ -z "$VERSION" ]; then
  APP_VERSION_FILE="$ROOT/src/cmd/feedstock-connector/VERSION"
  [ -f "$APP_VERSION_FILE" ] || build_error "缺少应用版本文件: $APP_VERSION_FILE（可用 --version 指定发布版本）"
  APP_VERSION="$(tr -d '\r\n' < "$APP_VERSION_FILE")"
  APP_VERSION="${APP_VERSION#"${APP_VERSION%%[![:space:]]*}"}"
  APP_VERSION="${APP_VERSION%"${APP_VERSION##*[![:space:]]}"}"
  [ -n "$APP_VERSION" ] || build_error "应用版本文件为空: $APP_VERSION_FILE（可用 --version 指定发布版本）"
  VERSION="${APP_VERSION}-${COMMIT:0:9}"
fi
[[ "$VERSION" =~ ^[A-Za-z0-9][A-Za-z0-9_.-]*$ ]] \
  || usage_error "--version 只能使用字母、数字、.、_、-，且以字母或数字开头（收到: $VERSION）"

# ---- Go 工具链与源码 ----
GO_BIN="${FEEDSTOCK_GO_BIN:-}"
if [ -z "$GO_BIN" ] || [ ! -x "$GO_BIN" ]; then
  GO_BIN="$ROOT/tmp/.toolchain/go/bin/go"
fi
if [ ! -x "$GO_BIN" ]; then
  GO_BIN="$(command -v go 2>/dev/null || true)"
fi
[ -n "$GO_BIN" ] || build_error "未找到 Go 工具链（先运行 bash scripts/setup-env.sh，或设置 FEEDSTOCK_GO_BIN）"

for name in feedstock-connector feedstock-connector-download feedstock-connector-ingest; do
  [ -d "$ROOT/src/cmd/$name" ] || build_error "缺少源码目录: src/cmd/$name"
done

# ---- 输出目录与临时构建目录 ----
mkdir -p "$OUT_DIR" || build_error "无法创建输出目录: $OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd -P)"
GOCACHE_DIR="$ROOT/tmp/go-build-cache"
mkdir -p "$GOCACHE_DIR" || build_error "无法创建 Go 构建缓存目录: $GOCACHE_DIR"
STAGE_DIR=""
STAGE_DIR="$(mktemp -d "${TMPDIR:-/tmp}/feedstock-connector-binaries.XXXXXX")" \
  || build_error "无法创建临时构建目录"
cleanup() {
  if [ -n "${STAGE_DIR:-}" ] && [ -d "$STAGE_DIR" ]; then rm -rf "$STAGE_DIR"; fi
  return 0
}
trap cleanup EXIT

SUFFIX=""
[ "$GOOS" = "windows" ] && SUFFIX=".exe"

build_one() {
  local name="$1" out="$2" ldflags="$3"
  printf '构建 %s (%s/%s，版本 %s，commit %s)...\n' \
    "$name" "$GOOS" "$GOARCH" "$VERSION" "$COMMIT" >&2
  if ! ( cd "$ROOT" && GOCACHE="$GOCACHE_DIR" GOOS="$GOOS" GOARCH="$GOARCH" CGO_ENABLED=0 \
      "$GO_BIN" build -trimpath -buildvcs=false -ldflags "$ldflags" -o "$out" "./src/cmd/$name" ); then
    build_error "构建失败: $name（GOOS=$GOOS GOARCH=$GOARCH）"
  fi
  [ -s "$out" ] || build_error "构建产物缺失或为空: $name"
}

build_one feedstock-connector "$STAGE_DIR/feedstock-connector$SUFFIX" \
  "-s -w -X main.appCommit=$COMMIT"
build_one feedstock-connector-download "$STAGE_DIR/feedstock-connector-download$SUFFIX" \
  "-s -w -X github.com/original-coding/feedstock/src/internal/agentcli.Version=$VERSION"
build_one feedstock-connector-ingest "$STAGE_DIR/feedstock-connector-ingest$SUFFIX" \
  "-s -w -X github.com/original-coding/feedstock/src/internal/agentcli.Version=$VERSION"

# 三个产物全部构建成功后再移入输出目录，避免失败时留下半成品。
for name in feedstock-connector feedstock-connector-download feedstock-connector-ingest; do
  mv -f "$STAGE_DIR/$name$SUFFIX" "$OUT_DIR/$name$SUFFIX" \
    || build_error "无法写入输出文件: $OUT_DIR/$name$SUFFIX"
  chmod 0755 "$OUT_DIR/$name$SUFFIX" \
    || build_error "无法设置可执行权限: $OUT_DIR/$name$SUFFIX"
done

printf '连接器二进制已生成（%s/%s，发布版本 %s，commit %s）:\n' \
  "$GOOS" "$GOARCH" "$VERSION" "$COMMIT"
printf '  %s\n' \
  "$OUT_DIR/feedstock-connector$SUFFIX" \
  "$OUT_DIR/feedstock-connector-download$SUFFIX" \
  "$OUT_DIR/feedstock-connector-ingest$SUFFIX"

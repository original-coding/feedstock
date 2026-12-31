#!/usr/bin/env bash
# 构建连接器自包含安装包（Linux 独立包 tar.gz + Windows zip，可按平台单独构建）并验证。
#
# 用法：
#   bash scripts/package-connector.sh [--platform <all|linux|windows>] [--rebuild] [--smoke] [--out-dir <目录>]
#
#   （默认）    从已提交快照（HEAD）构建两二进制、组装 Linux 独立包与 Windows zip、运行包内容门禁与解压校验，
#               产物写入 tmp/connector-package/。
#   --platform  目标平台：all（默认）、linux 或 windows。单平台构建不要求另一个平台的产物。
#   --rebuild   忽略已有兼容产物，强制重新构建所选平台。
#   --smoke     额外用解压后的 Linux 包启动连接器，并准备临时工作根（connector.json + secrets/pat.txt；源配置取自
#               tmp/e2e/connector-data/connector.json）调用
#               feedstock-connector-agent validate/ingest 提交一次真实接入冒烟（需已运行 tests/e2e/scripts/e2e-backend.sh
#               与 scripts/e2e.sh 完成后的开发栈；会临时占用连接器端口并在结束时停止；需要 Linux 包）。
#   --out-dir   输出目录（默认 tmp/connector-package）。
#   默认行为（未指定 --smoke/--rebuild）：若输出目录已有与当前 HEAD 相关输入一致的所选平台产物与 package-info，
#               则跳过构建与校验；用 --rebuild 强制重建。
#   -h, --help  显示本帮助
#
# 构建始终基于 git archive 导出的已提交快照（不会带入工作区未提交改动）；版本唯一来源为
# src/cmd/feedstock-connector/VERSION，发布版本为 <应用版本>-<commit 前 9 位>。不依赖 Node/npm，
# 仅构建期需要 Go 工具链（bash scripts/setup-env.sh 准备）。
#
# 产物：
#   tmp/connector-package/feedstock-connector-<发布版本>-linux-x86_64.tar.gz   （顶层目录同名）
#   tmp/connector-package/feedstock-connector-<发布版本>-windows-x64.zip       （顶层目录同名）
#   tmp/connector-package/package-info.txt
# 包内容与完整性：两个 Go 二进制（feedstock-connector、feedstock-connector-agent）+ RELEASE-INFO + SHA256SUMS；
# 不含 Node/源码/测试/实现文档/旧 helper。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib.sh
source "$SCRIPT_DIR/lib.sh"

SMOKE=0
REBUILD=0
TARGET_PLATFORM="all"
OUT_DIR="$ROOT/tmp/connector-package"
CONNECTOR_VERSION=""
CONNECTOR_COMMIT=""
CONNECTOR_COMMIT_SHORT=""
CONNECTOR_RELEASE_VERSION=""
PROJECT_VERSION=""
STATE_FILE="$E2E_DIR/e2e-state.json"
SMOKE_LOG="$OUT_DIR/smoke-connector.log"
SMOKE_PID=""
SMOKE_TMP=""

usage() {
  awk 'NR == 1 { next } /^# ?/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

cleanup() {
  if [ -n "${SMOKE_PID:-}" ] && kill -0 "$SMOKE_PID" 2>/dev/null; then
    kill "$SMOKE_PID" 2>/dev/null || true
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      kill -0 "$SMOKE_PID" 2>/dev/null || break
      sleep 0.3
    done
    kill -0 "$SMOKE_PID" 2>/dev/null && kill -9 "$SMOKE_PID" 2>/dev/null || true
  fi
  if [ -n "${SMOKE_TMP:-}" ] && [ -d "$SMOKE_TMP" ]; then rm -rf "$SMOKE_TMP"; fi
  if [ -n "${WORK:-}" ] && [ -d "$WORK" ]; then rm -rf "$WORK"; fi
  return 0
}
trap cleanup EXIT

while [ $# -gt 0 ]; do
  case "$1" in
    --platform) TARGET_PLATFORM="${2:?--platform 需要参数}"; shift 2 ;;
    --platform=*) TARGET_PLATFORM="${1#--platform=}"; shift ;;
    --rebuild) REBUILD=1; shift ;;
    --smoke) SMOKE=1; shift ;;
    --out-dir) OUT_DIR="${2:?--out-dir 需要目录}"; shift 2 ;;
    --out-dir=*) OUT_DIR="${1#--out-dir=}"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "package-connector: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

case "$TARGET_PLATFORM" in
  all|linux|windows) ;;
  *) echo "package-connector: 无效的 --platform: $TARGET_PLATFORM（可选 all、linux、windows）" >&2; exit 2 ;;
esac
WANT_LINUX=0
WANT_WINDOWS=0
case "$TARGET_PLATFORM" in
  all) WANT_LINUX=1; WANT_WINDOWS=1 ;;
  linux) WANT_LINUX=1 ;;
  windows) WANT_WINDOWS=1 ;;
esac
if [ "$SMOKE" -eq 1 ] && [ "$WANT_LINUX" -ne 1 ]; then
  die "--smoke 需要 Linux 包；请使用 --platform all 或 --platform linux"
fi

require_cmd git sha256sum python3 tar
[ -x "$ROOT/tmp/.toolchain/go/bin/go" ] || command -v go >/dev/null 2>&1 || die "缺少 Go 工具链（先运行 bash scripts/setup-env.sh）"
if [ "$WANT_WINDOWS" -eq 1 ]; then require_cmd python3; fi

# ---------------------------------------------------------------------------
# 版本解析与已提交快照
# ---------------------------------------------------------------------------
CONNECTOR_COMMIT="$(git -C "$ROOT" rev-parse --verify 'HEAD^{commit}' 2>/dev/null || true)"
[ -n "$CONNECTOR_COMMIT" ] || die "无法解析当前 HEAD；请在 feedstock 仓库内运行"
CONNECTOR_COMMIT_SHORT="$(git -C "$ROOT" rev-parse --short=9 "$CONNECTOR_COMMIT")"
CONNECTOR_VERSION="$(git -C "$ROOT" show "${CONNECTOR_COMMIT}:src/cmd/feedstock-connector/VERSION" 2>/dev/null | tr -d '\r\n' || true)"
[ -n "$CONNECTOR_VERSION" ] || die "提交 ${CONNECTOR_COMMIT_SHORT} 缺少 src/cmd/feedstock-connector/VERSION"
[[ "$CONNECTOR_VERSION" =~ ^[A-Za-z0-9][A-Za-z0-9_.-]*$ ]] || die "连接器应用版本号包含不适合文件名的字符: $CONNECTOR_VERSION"
CONNECTOR_RELEASE_VERSION="${CONNECTOR_VERSION}-${CONNECTOR_COMMIT_SHORT}"
[[ "$CONNECTOR_RELEASE_VERSION" =~ ^[A-Za-z0-9_.-]+$ ]] || die "版本号包含不适合文件名的字符: $CONNECTOR_RELEASE_VERSION"
PROJECT_VERSION="$(git -C "$ROOT" show "${CONNECTOR_COMMIT}:VERSION" 2>/dev/null | tr -d '\r\n' || true)"
[ -n "$PROJECT_VERSION" ] || die "提交 ${CONNECTOR_COMMIT_SHORT} 缺少项目 VERSION"

FINAL_TAR="$OUT_DIR/feedstock-connector-${CONNECTOR_RELEASE_VERSION}-linux-x86_64.tar.gz"
FINAL_ZIP="$OUT_DIR/feedstock-connector-${CONNECTOR_RELEASE_VERSION}-windows-x64.zip"
mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd -P)"
FINAL_TAR="$OUT_DIR/feedstock-connector-${CONNECTOR_RELEASE_VERSION}-linux-x86_64.tar.gz"
FINAL_ZIP="$OUT_DIR/feedstock-connector-${CONNECTOR_RELEASE_VERSION}-windows-x64.zip"

CONNECTOR_PKG_PATHS=(
  VERSION
  go.mod
  go.sum
  src/connector
  src/cmd/feedstock-connector
  src/cmd/feedstock-connector-agent
  src/internal/connector
  src/internal/agentcli
  src/internal/agentguide
  scripts/build-connector-binaries.sh
  scripts/install-connector.sh
  scripts/install-connector-standalone.sh
  scripts/package-connector.sh
  scripts/package-connector-container.sh
  scripts/check-connector-package.py
  scripts/connector-container-package-files.txt
)

connector_package_commit() {
  local archive="$1"
  python3 - "$archive" <<'PY'
import sys, tarfile, zipfile
path = sys.argv[1]
try:
    if path.endswith('.zip'):
        with zipfile.ZipFile(path) as zf:
            for name in zf.namelist():
                if name.endswith('/RELEASE-INFO'):
                    text = zf.read(name).decode('utf-8', 'replace')
                    break
            else:
                sys.exit(1)
    else:
        with tarfile.open(path, 'r:*') as tf:
            for member in tf.getmembers():
                if member.isfile() and member.name.endswith('/RELEASE-INFO'):
                    f = tf.extractfile(member)
                    text = f.read().decode('utf-8', 'replace') if f else ''
                    break
            else:
                sys.exit(1)
    for line in text.splitlines():
        if line.startswith('commit='):
            print(line.split('=', 1)[1].strip())
            break
except Exception:
    sys.exit(1)
PY
}

connector_package_compatible() {
  local archive="$1" commit
  commit="$(connector_package_commit "$archive" 2>/dev/null || true)"
  [ -n "$commit" ] || return 1
  git -C "$ROOT" cat-file -e "${commit}^{commit}" 2>/dev/null || return 1
  git -C "$ROOT" diff --quiet "$commit" HEAD -- "${CONNECTOR_PKG_PATHS[@]}" 2>/dev/null || return 1
  [ -z "$(git -C "$ROOT" status --porcelain -- "${CONNECTOR_PKG_PATHS[@]}" 2>/dev/null || true)" ] || return 1
  return 0
}

connector_package_info_ready() {
  [ -f "$OUT_DIR/package-info.txt" ] || return 1
  grep -q "^commit: ${CONNECTOR_COMMIT}$" "$OUT_DIR/package-info.txt" || return 1
  grep -q "^release_version: ${CONNECTOR_RELEASE_VERSION}$" "$OUT_DIR/package-info.txt" || return 1
  if [ "$WANT_LINUX" -eq 1 ]; then grep -q '^tar:' "$OUT_DIR/package-info.txt" || return 1; fi
  if [ "$WANT_WINDOWS" -eq 1 ]; then grep -q '^windows_zip:' "$OUT_DIR/package-info.txt" || return 1; fi
  return 0
}

connector_packages_reusable() {
  if [ "$WANT_LINUX" -eq 1 ]; then
    [ -s "$FINAL_TAR" ] || return 1
    connector_package_compatible "$FINAL_TAR" || return 1
  fi
  if [ "$WANT_WINDOWS" -eq 1 ]; then
    [ -s "$FINAL_ZIP" ] || return 1
    connector_package_compatible "$FINAL_ZIP" || return 1
  fi
  connector_package_info_ready || return 1
  return 0
}

if [ "$REBUILD" -eq 0 ] && [ "$SMOKE" -eq 0 ] && connector_packages_reusable; then
  log "已有与当前 HEAD 一致的连接器包，跳过构建与校验（目标: ${TARGET_PLATFORM}）"
  if [ "$WANT_LINUX" -eq 1 ]; then printf '  Linux:   %s\n' "$FINAL_TAR" >&2; fi
  if [ "$WANT_WINDOWS" -eq 1 ]; then printf '  Windows: %s\n' "$FINAL_ZIP" >&2; fi
  printf '  package-info: %s\n' "$OUT_DIR/package-info.txt" >&2
  exit 0
fi

WORK="$(mktemp -d "$OUT_DIR/.work.XXXXXX")"
BUILD_SRC="$WORK/build-src"
mkdir -p "$BUILD_SRC"
git -C "$ROOT" archive --format=tar "$CONNECTOR_COMMIT" -- \
  VERSION go.mod go.sum \
  scripts/build-connector-binaries.sh scripts/install-connector.sh \
  src/cmd/feedstock-connector src/cmd/feedstock-connector-agent \
  src/core src/internal src/connector | tar -xf - -C "$BUILD_SRC" \
  || die "导出已提交快照失败: ${CONNECTOR_COMMIT_SHORT}"
[ -f "$BUILD_SRC/scripts/build-connector-binaries.sh" ] || die "提交 ${CONNECTOR_COMMIT_SHORT} 缺少 scripts/build-connector-binaries.sh"

build_platform_binaries() { # goos goarch out-dir
  local goos="$1" goarch="$2" outdir="$3"
  mkdir -p "$outdir"
  log "构建连接器二进制（${goos}/${goarch}，发布版本 ${CONNECTOR_RELEASE_VERSION}）..."
  bash "$BUILD_SRC/scripts/build-connector-binaries.sh" \
    --out-dir "$outdir" --goos "$goos" --goarch "$goarch" \
    --version "$CONNECTOR_RELEASE_VERSION" --commit "$CONNECTOR_COMMIT" >&2 \
    || die "连接器二进制构建失败（${goos}/${goarch}）"
  local suffix=""
  [ "$goos" = "windows" ] && suffix=".exe"
  local name
  for name in feedstock-connector feedstock-connector-agent; do
    [ -x "$outdir/${name}${suffix}" ] || die "构建产物缺失: $outdir/${name}${suffix}"
  done
}

write_release_info() { # file pattern platform [image]
  local file="$1" pattern="$2" platform="$3" image="${4:-}" created_at
  created_at="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  {
    printf 'name=feedstock-connector\n'
    printf 'format=1\n'
    printf 'version=%s\n' "$CONNECTOR_VERSION"
    printf 'release_version=%s\n' "$CONNECTOR_RELEASE_VERSION"
    printf 'project_version=%s\n' "$PROJECT_VERSION"
    printf 'commit=%s\n' "$CONNECTOR_COMMIT"
    printf 'created_at=%s\n' "$created_at"
    printf 'pattern=%s\n' "$pattern"
    printf 'platform=%s\n' "$platform"
    if [ -n "$image" ]; then printf 'image=%s\n' "$image"; fi
  } >"$file"
  chmod 0644 "$file"
}

write_sha256sums() { # package-dir
  local dir="$1"
  (
    cd "$dir"
    {
      find . -type f ! -name 'SHA256SUMS' -printf '%P\n' | LC_ALL=C sort | while IFS= read -r f; do
        sha256sum "$f"
      done
    } >SHA256SUMS
  )
  chmod 0644 "$dir/SHA256SUMS"
}

# ---------------------------------------------------------------------------
# Linux 独立包
# ---------------------------------------------------------------------------
build_linux_package() {
  local bin_dir="$WORK/bin-linux"
  build_platform_binaries linux amd64 "$bin_dir"
  local top="feedstock-connector-${CONNECTOR_RELEASE_VERSION}-linux-x86_64"
  local pkg="$WORK/package-linux/$top"
  mkdir -p "$pkg"
  cp -f "$BUILD_SRC/scripts/install-connector.sh" "$pkg/install-connector.sh" || die "复制安装器失败"
  cp -f "$BUILD_SRC/src/connector/connector.sh" "$pkg/connector.sh" || die "复制控制入口模板失败"
  cp -f "$BUILD_SRC/src/connector/README.md" "$pkg/README.md" || die "复制 README 失败"
  cp -f "$BUILD_SRC/src/connector/config.example.json" "$pkg/config.example.json" || die "复制 config.example.json 失败"
  local name
  for name in feedstock-connector feedstock-connector-agent; do
    cp -f "$bin_dir/$name" "$pkg/$name" || die "复制二进制失败: $name"
    chmod 0755 "$pkg/$name"
  done
  chmod 0755 "$pkg/install-connector.sh" "$pkg/connector.sh"
  write_release_info "$pkg/RELEASE-INFO" standalone linux-x86_64
  write_sha256sums "$pkg"
  local tmp_archive="$OUT_DIR/.feedstock-connector-${CONNECTOR_RELEASE_VERSION}-linux-x86_64.tar.gz.tmp.$$"
  ( cd "$WORK/package-linux" && tar -czf "$tmp_archive" "$top" ) || { rm -f "$tmp_archive"; die "创建 Linux 独立包失败"; }
  mv -f "$tmp_archive" "$FINAL_TAR"
  ok "Linux 独立包: $FINAL_TAR"
}

# ---------------------------------------------------------------------------
# Windows 包
# ---------------------------------------------------------------------------
build_windows_package() {
  local bin_dir="$WORK/bin-windows"
  build_platform_binaries windows amd64 "$bin_dir"
  local top="feedstock-connector-${CONNECTOR_RELEASE_VERSION}-windows-x64"
  local pkg="$WORK/package-windows/$top"
  mkdir -p "$pkg/bin"
  local name
  for name in feedstock-connector.exe feedstock-connector-agent.exe; do
    cp -f "$bin_dir/$name" "$pkg/bin/$name" || die "复制 Windows 二进制失败: $name"
  done
  local f
  for f in "$BUILD_SRC/src/connector/windows"/*; do
    [ -f "$f" ] || continue
    cp -f "$f" "$pkg/$(basename "$f")" || die "复制 Windows 资产失败: $(basename "$f")"
  done
  cp -f "$BUILD_SRC/src/connector/README.md" "$pkg/README.md" || die "复制 README 失败"
  cp -f "$BUILD_SRC/src/connector/config.example.json" "$pkg/config.example.json" || die "复制 config.example.json 失败"
  write_release_info "$pkg/RELEASE-INFO" windows windows-x64
  write_sha256sums "$pkg"
  local tmp_zip="$OUT_DIR/.feedstock-connector-${CONNECTOR_RELEASE_VERSION}-windows-x64.zip.tmp.$$"
  python3 - "$WORK/package-windows" "$top" "$tmp_zip" <<'PY' || { rm -f "$tmp_zip"; die "创建 Windows 包失败"; }
import os, sys, zipfile
parent, top, out = sys.argv[1], sys.argv[2], sys.argv[3]
root = os.path.join(parent, top)
with zipfile.ZipFile(out, 'w', zipfile.ZIP_DEFLATED) as zf:
    for current, dirs, names in os.walk(root):
        dirs.sort()
        names.sort()
        for name in names:
            full = os.path.join(current, name)
            rel = os.path.relpath(full, parent).replace(os.sep, '/')
            info = zipfile.ZipInfo(rel)
            info.compress_type = zipfile.ZIP_DEFLATED
            if name.endswith('.exe'):
                info.external_attr = (0o100755 << 16)
            else:
                info.external_attr = (0o100644 << 16)
            with open(full, 'rb') as handle:
                zf.writestr(info, handle.read())
PY
  mv -f "$tmp_zip" "$FINAL_ZIP"
  ok "Windows 包: $FINAL_ZIP"
}

# ---------------------------------------------------------------------------
# 校验：包内容门禁 + 解压校验
# ---------------------------------------------------------------------------
verify_linux_archive() {
  local archive="$1"
  log "校验 Linux 独立包（门禁 + 解压 + sha256sum + 入口/版本）..."
  python3 "$ROOT/scripts/check-connector-package.py" --archive "$archive" --platform linux --require-binaries --require-sha256sums >&2 \
    || die "Linux 连接器包内容门禁失败: $archive"
  local unpack="$WORK/verify-linux"
  mkdir -p "$unpack"
  tar -xzf "$archive" -C "$unpack" || die "Linux 连接器包解压失败"
  local top
  top="$(find "$unpack" -mindepth 1 -maxdepth 1 -type d | head -n1)"
  [ -n "$top" ] || die "Linux 连接器包缺少顶层目录"
  ( cd "$top" && sha256sum -c SHA256SUMS >/dev/null ) || die "Linux 连接器包 SHA256SUMS 校验失败"
  bash -n "$top/install-connector.sh" || die "包内 install-connector.sh 语法错误"
  bash -n "$top/connector.sh" || die "包内 connector.sh 语法错误"
  local help_out
  help_out="$(bash "$top/install-connector.sh" --help 2>&1)" || die "包内 install-connector.sh --help 失败: ${help_out:0:300}"
  printf '%s' "$help_out" | grep -q '安装选项' || die "包内 install-connector.sh --help 缺少安装选项说明"
  local bin ver
  for bin in feedstock-connector feedstock-connector-agent; do
    ver="$("$top/$bin" --version | head -n1 | tr -d '\r' || true)"
    [ "$ver" = "$bin $CONNECTOR_RELEASE_VERSION" ] || die "包内 $bin --version 不匹配（期望 \"$bin $CONNECTOR_RELEASE_VERSION\"，实际 \"$ver\"）"
    "$top/$bin" --help >/dev/null 2>&1 || die "包内 $bin --help 失败"
  done
  ok "Linux 独立包校验通过"
}

verify_windows_archive() {
  local archive="$1"
  log "校验 Windows 包（门禁: PE/编码/禁止项/SHA256SUMS/RELEASE-INFO）..."
  python3 "$ROOT/scripts/check-connector-package.py" --archive "$archive" --platform windows --require-binaries --require-sha256sums >&2 \
    || die "Windows 连接器包内容门禁失败: $archive"
  ok "Windows 包校验通过"
}

# ---------------------------------------------------------------------------
# 可选冒烟：解压后的 Linux 包启动 serve + 临时工作根调用 agent CLI validate/ingest 一次 unchanged
# ---------------------------------------------------------------------------
smoke_linux() {
  local archive="$1"
  local e2e_connector_cfg="$E2E_DIR/connector-data/connector.json"
  [ -f "$STATE_FILE" ] || die "缺少 $STATE_FILE；请先运行 scripts/e2e-backend.sh 或 scripts/e2e.sh"
  [ -f "$e2e_connector_cfg" ] || die "缺少 $e2e_connector_cfg"
  command -v curl >/dev/null 2>&1 || die "缺少 curl，无法执行 --smoke"
  wait_center_health 5 || die "中心未健康；请先启动开发栈"

  log "停止可能正在运行的 E2E 连接器（冒烟需占用连接器端口）..."
  stop_e2e_connector

  local unpack="$WORK/smoke-unpack"
  mkdir -p "$unpack"
  tar -xzf "$archive" -C "$unpack" || die "解压 Linux 包失败"
  local top
  top="$(find "$unpack" -mindepth 1 -maxdepth 1 -type d | head -n1)"
  [ -n "$top" ] || die "解压后未找到包顶层目录"
  local connector_id
  connector_id="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["connector_id"])' "$e2e_connector_cfg")"

  SMOKE_TMP="$(mktemp -d "$OUT_DIR/.smoke.XXXXXX")"
  local admin_pat_file="$SMOKE_TMP/admin-pat.txt"
  ( umask 077; python3 "$ROOT/tests/e2e/mint_pat.py" --state "$STATE_FILE" --user alice --name "package-smoke-alice" >"$SMOKE_TMP/alice-pat.txt" ) \
    || die "签发 alice 临时 PAT 失败"
  ( umask 077; python3 "$ROOT/tests/e2e/mint_pat.py" --state "$STATE_FILE" --user admin --name "package-smoke-admin" >"$admin_pat_file" ) \
    || die "签发 admin 临时 PAT 失败"

  # 临时工作根：agent CLI 只从 --work-root 读取 connector.json 与 secrets/pat.txt，不接收凭据参数。
  local work_root="$SMOKE_TMP/workroot"
  mkdir -p "$work_root/secrets" || die "创建临时工作根失败"
  chmod 700 "$work_root" "$work_root/secrets" || die "设置临时工作根权限失败"
  cp -f "$SMOKE_TMP/alice-pat.txt" "$work_root/secrets/pat.txt" || die "写入临时工作根 PAT 失败"
  chmod 600 "$work_root/secrets/pat.txt" || die "设置临时工作根 PAT 权限失败"
  local smoke_storage="$SMOKE_TMP/storage"
  local smoke_cfg="$work_root/connector.json"
  python3 - "$e2e_connector_cfg" "$smoke_cfg" "$smoke_storage" <<'PY'
import json, os, socket, sys
src, dst, storage = sys.argv[1], sys.argv[2], sys.argv[3]
with open(src, "r", encoding="utf-8") as f:
    cfg = json.load(f)
cfg["storage_dir"] = storage
if not isinstance(cfg.get("mcp_listen_port"), int) or cfg.get("mcp_listen_port") == cfg.get("listen_port"):
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    s.bind(("127.0.0.1", 0))
    mcp_port = s.getsockname()[1]
    s.close()
    while mcp_port == cfg.get("listen_port") or mcp_port >= 65535:
        s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        s.bind(("127.0.0.1", 0))
        mcp_port = s.getsockname()[1]
        s.close()
    cfg["mcp_listen_port"] = mcp_port
with open(dst, "w", encoding="utf-8") as f:
    json.dump(cfg, f, ensure_ascii=False, indent=2)
os.chmod(dst, 0o600)
PY

  "$top/feedstock-connector-agent" --help >/dev/null 2>&1 || die "包内 feedstock-connector-agent --help 失败"
  "$top/feedstock-connector-agent" --version >/dev/null 2>&1 || die "包内 feedstock-connector-agent --version 失败"

  : >"$SMOKE_LOG"
  log "启动解压后的连接器（独立存储）..."
  "$top/feedstock-connector" serve --config "$smoke_cfg" >>"$SMOKE_LOG" 2>&1 &
  SMOKE_PID=$!
  local up=0
  for _ in $(seq 1 60); do
    if ! kill -0 "$SMOKE_PID" 2>/dev/null; then break; fi
    if "$top/feedstock-connector" health --config "$smoke_cfg" >/dev/null 2>&1; then up=1; break; fi
    sleep 0.5
  done
  if [ "$up" -ne 1 ]; then
    warn "连接器启动日志末尾: $(tail -n 5 "$SMOKE_LOG" 2>/dev/null | tr '\n' ' ' | cut -c1-300)"
    die "解压后的连接器未在 30s 内就绪（health 探测失败）"
  fi

  local online=0
  for _ in $(seq 1 40); do
    if ADMIN_PAT_FILE="$admin_pat_file" CONNECTOR_ID="$connector_id" python3 - "$ROOT" <<'PY'
import json, os, ssl, sys, urllib.request
root = sys.argv[1]
ca = os.path.join(root, "tmp", "certs", "ca.crt")
port = "8443"
envf = os.path.join(root, "tmp", "compose.env")
try:
    for line in open(envf, encoding="utf-8"):
        if line.startswith("CENTER_PORT="):
            port = line.strip().split("=", 1)[1]
except OSError:
    pass
pat = open(os.environ["ADMIN_PAT_FILE"], encoding="utf-8").read().strip()
url = f"https://localhost:{port}/api/v1/connectors/detail?connector_id={os.environ['CONNECTOR_ID']}"
req = urllib.request.Request(url, data=b"", method="POST", headers={"Authorization": "Bearer " + pat, "Accept": "application/json"})
try:
    ctx = ssl.create_default_context(cafile=ca)
    with urllib.request.urlopen(req, context=ctx, timeout=5) as r:
        data = json.loads(r.read())
    sys.exit(0 if data.get("online") is True else 1)
except Exception:
    sys.exit(1)
PY
    then online=1; break; fi
    sleep 0.5
  done
  [ "$online" -eq 1 ] || die "解压后的连接器未在中心显示 online（日志: $SMOKE_LOG）"
  ok "解压后的连接器已上线（中心 online=true）"

  local smoke_req="$SMOKE_TMP/smoke-request.json"
  python3 - "$ROOT" "$smoke_req" <<'PY'
import hashlib, json, os, sys
root, out = sys.argv[1], sys.argv[2]
base = os.path.join(root, "tmp", "e2e", "input", "research")
items = [
    ("规范/编码规范.md", "coding.md", "研发编码规范与代码评审要求", "L1"),
    ("规范/评审流程.md", "review.md", "研发评审流程与发布检查", "L1"),
    ("规范/发布流程.md", "release.md", "发布流程与上线检查清单", "L1"),
]
files = []
for path, name, summary, cls in items:
    lp = os.path.join(base, name)
    if not os.path.isfile(lp):
        print(f"missing fixture {lp}", file=sys.stderr)
        sys.exit(1)
    with open(lp, "rb") as handle:
        h = hashlib.sha256(handle.read()).hexdigest()
    files.append({"path": path, "local_disk_path": lp, "summary": summary, "content_hash": h, "classification": cls})
req = {
    "schema_version": "1",
    "project": {"name": "研发知识库", "summary": "研发团队编码规范、评审流程与发布检查", "tags": ["研发", "规范"]},
    "files": files,
}
with open(out, "w", encoding="utf-8") as handle:
    json.dump(req, handle, ensure_ascii=False, indent=2)
PY

  log "用解压后的 agent CLI 离线预检（validate，不打印请求体/凭据）..."
  local val_out="" val_rc=0
  set +e
  val_out="$("$top/feedstock-connector-agent" --work-root "$work_root" validate --request "$smoke_req" 2>&1)"
  val_rc=$?
  set -e
  [ "$val_rc" -eq 0 ] || { warn "打包 agent CLI 预检失败（rc=${val_rc}）: $(printf '%s' "$val_out" | head -c 300)"; die "连接器包冒烟预检失败"; }
  ok "解压后的 agent CLI 预检通过"

  log "用解压后的 agent CLI 提交一次接入（研发知识库，期望 unchanged）..."
  local ing_out="" ing_rc=0
  set +e
  ing_out="$("$top/feedstock-connector-agent" --work-root "$work_root" ingest --request "$smoke_req" 2>&1)"
  ing_rc=$?
  set -e
  [ "$ing_rc" -eq 0 ] || { warn "打包 agent CLI 接入失败（rc=${ing_rc}）: $(printf '%s' "$ing_out" | head -c 300)"; die "连接器包冒烟接入失败"; }
  printf '%s' "$ing_out" | grep -q '"status"' || die "打包 agent CLI 接入输出缺少 status"
  printf '%s' "$ing_out" | grep -q '"unchanged"' || die "打包 agent CLI 接入应返回 unchanged（请求与当前快照不一致或状态被修改）: $(printf '%s' "$ing_out" | head -c 300)"
  if printf '%s' "$ing_out" | grep -qE 'fspat_[A-Za-z0-9_-]{8,}|fsc_[A-Za-z0-9_-]{16,}|-----BEGIN [A-Z ]*PRIVATE KEY-----'; then
    die "打包 agent CLI 输出包含敏感内容"
  fi
  ok "解压后的 agent CLI 接入成功（status=unchanged，中心快照未变化）"

  kill "$SMOKE_PID" 2>/dev/null || true
  for _ in 1 2 3 4 5 6 7 8 9 10; do kill -0 "$SMOKE_PID" 2>/dev/null || break; sleep 0.3; done
  kill -0 "$SMOKE_PID" 2>/dev/null && kill -9 "$SMOKE_PID" 2>/dev/null || true
  SMOKE_PID=""

  {
    echo "smoke: ok"
    echo "connector_online: true"
    echo "agent_cli_preflight: validate-ok"
    echo "cli_ingest_status: unchanged"
    echo "smoke_work_root_mode: temp-work-root"
    echo "smoke_log: $SMOKE_LOG"
  } >>"$OUT_DIR/package-info.txt"
  ok "连接器包冒烟完成（启动/上线/工作根 validate+ingest/停止）"
}

# ---------------------------------------------------------------------------
# 主流程
# ---------------------------------------------------------------------------
if [ "$WANT_LINUX" -eq 1 ]; then build_linux_package; fi

linux_ok=""
size=""; sha=""
win_size=""; win_sha=""
if [ "$WANT_LINUX" -eq 1 ]; then
  [ -s "$FINAL_TAR" ] || die "Linux 连接器包生成失败"
  verify_linux_archive "$FINAL_TAR"
  size="$(stat -c %s "$FINAL_TAR" 2>/dev/null || wc -c <"$FINAL_TAR")"
  sha="$(sha256sum "$FINAL_TAR" | awk '{print $1}')"
  ok "Linux 包: $FINAL_TAR（${size} 字节，sha256=${sha}）"
fi

if [ "$WANT_WINDOWS" -eq 1 ]; then build_windows_package; fi
if [ "$WANT_WINDOWS" -eq 1 ]; then
  [ -s "$FINAL_ZIP" ] || die "Windows 连接器包生成失败"
  verify_windows_archive "$FINAL_ZIP"
  win_size="$(stat -c %s "$FINAL_ZIP" 2>/dev/null || wc -c <"$FINAL_ZIP")"
  win_sha="$(sha256sum "$FINAL_ZIP" | awk '{print $1}')"
  ok "Windows 包: $FINAL_ZIP（${win_size} 字节，sha256=${win_sha}）"
fi

INFO="$OUT_DIR/package-info.txt"
{
  printf 'platform_selection: %s\n' "$TARGET_PLATFORM"
  printf 'app_version: %s\n' "$CONNECTOR_VERSION"
  printf 'release_version: %s\n' "$CONNECTOR_RELEASE_VERSION"
  printf 'project_version: %s\n' "$PROJECT_VERSION"
  printf 'commit: %s\n' "$CONNECTOR_COMMIT"
  if [ "$WANT_LINUX" -eq 1 ]; then
    printf 'tar: %s\n' "$FINAL_TAR"
    printf 'linux_platform: linux-x86_64\n'
    printf 'tar_size_bytes: %s\n' "$size"
    printf 'tar_sha256: %s\n' "$sha"
    printf 'tar_structure_ok: true\n'
  fi
  if [ "$WANT_WINDOWS" -eq 1 ]; then
    printf 'windows_zip: %s\n' "$FINAL_ZIP"
    printf 'windows_platform: windows-x64\n'
    printf 'windows_size_bytes: %s\n' "$win_size"
    printf 'windows_sha256: %s\n' "$win_sha"
    printf 'windows_structure_ok: true\n'
  fi
} >"$INFO"
chmod 0644 "$INFO"

if [ "$SMOKE" -eq 1 ]; then
  smoke_linux "$FINAL_TAR"
fi

echo "package-connector: 完成；验证摘要见 $INFO"

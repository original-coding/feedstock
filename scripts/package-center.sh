#!/usr/bin/env bash
# 构建中心发布包：产出只含源码/脚本/文档的 tar.gz，安装器可从解压包直接运行。
#
# 用法：
#   bash scripts/package-center.sh [--ref <git-ref>] [--out-dir <目录>]
#
# 行为：
#   - 默认取已提交的 HEAD 快照（git archive），不包含未提交改动、tmp/、构建产物、测试目录（tests/、src/connector/test/、web/test/）与秘密；
#     仓库固定测试 CA（docker/certs/test-ca.{crt,key}）不进入发布包；docker/certs/README.md 保留。
#   - 发布包顶层目录 feedstock-center-<release-version>/，内含 src/、web/、docker/、scripts/、docs/、spec/、
#     go.mod/go.sum/.dockerignore、README.md、AGENTS.md、install-center.sh 与 RELEASE-INFO。
#   - 产出 tmp/center-package/feedstock-center-<release-version>.tar.gz 与 package-info.txt（大小、sha256、文件数、校验结果）。
#   - 自动校验：禁止项扫描、必需文件检查、解压后安装器 --help、脚本语法检查、无私有密钥块。
#
# 安装（解压后）：
#   tar -xzf feedstock-center-<release-version>.tar.gz && cd feedstock-center-<release-version>
#   bash install-center.sh --help
#   bash install-center.sh --non-interactive --install-dir $HOME/.local/share/feedstock-center ...
#
# 完整说明：docs/center-install.md
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}" 2>/dev/null || printf '%s' "${BASH_SOURCE[0]}")")" && pwd -P)"
ROOT="$(cd "$SCRIPT_DIR/.." && pwd -P)"
REF="HEAD"
OUT_DIR="$ROOT/tmp/center-package"
STAGE=""
UNPACK=""
TAR_TMP=""

log()  { printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*" >&2; }
ok()   { printf '  ok  %s\n' "$*" >&2; }
warn() { printf '  WARN %s\n' "$*" >&2; }
die()  { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

usage() {
  awk 'NR == 1 { next } /^# ?/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --ref) REF="${2:?--ref 需要 git 引用}"; shift 2 ;;
    --ref=*) REF="${1#--ref=}"; shift ;;
    --out-dir) OUT_DIR="${2:?--out-dir 需要目录}"; shift 2 ;;
    --out-dir=*) OUT_DIR="${1#--out-dir=}"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "package-center: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

cleanup() {
  if [ -n "${STAGE:-}" ] && [ -d "$STAGE" ]; then rm -rf "$STAGE"; fi
  if [ -n "${UNPACK:-}" ] && [ -d "$UNPACK" ]; then rm -rf "$UNPACK"; fi
  if [ -n "${TAR_TMP:-}" ] && [ -f "$TAR_TMP" ]; then rm -f "$TAR_TMP"; fi
  return 0
}
trap cleanup EXIT

for c in git tar gzip sha256sum awk grep find; do
  command -v "$c" >/dev/null 2>&1 || die "缺少命令: $c"
done

COMMIT="$(git -C "$ROOT" rev-parse --verify "${REF}^{commit}" 2>/dev/null || true)"
[ -n "$COMMIT" ] || die "无法解析 git 引用: $REF（请在 feedstock 仓库内运行）"
COMMIT_SHORT="$(git -C "$ROOT" rev-parse --short=9 "$COMMIT")"
APP_VERSION="$(git -C "$ROOT" show "${COMMIT}:src/cmd/center/VERSION" 2>/dev/null | tr -d '\r\n' || true)"
[ -n "$APP_VERSION" ] || die "提交 ${COMMIT_SHORT} 缺少 src/cmd/center/VERSION"
PROJECT_VERSION="$(git -C "$ROOT" show "${COMMIT}:VERSION" 2>/dev/null | tr -d '\r\n' || true)"
[ -n "$PROJECT_VERSION" ] || die "提交 ${COMMIT_SHORT} 缺少项目 VERSION"
RELEASE_VERSION="${APP_VERSION}-${COMMIT_SHORT}"
case "$RELEASE_VERSION" in
  *[!A-Za-z0-9_.-]*) die "版本号包含不适合文件名的字符: $RELEASE_VERSION" ;;
esac
PKG_NAME="feedstock-center-${RELEASE_VERSION}"
TAR="$OUT_DIR/${PKG_NAME}.tar.gz"
TAR_TMP="$OUT_DIR/.${PKG_NAME}.tar.gz.tmp.$$"

mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd -P)"
TAR="$OUT_DIR/${PKG_NAME}.tar.gz"
TAR_TMP="$OUT_DIR/.${PKG_NAME}.tar.gz.tmp.$$"

INCLUDE_PATHS=(README.md AGENTS.md VERSION go.mod go.sum .dockerignore docker src web scripts docs spec)
STAGE="$(mktemp -d "$OUT_DIR/.stage.XXXXXX")"
PKG_DIR="$STAGE/$PKG_NAME"
mkdir -p "$PKG_DIR"

log "导出已提交源码快照 ${REF}@${COMMIT_SHORT}（不含未提交改动、tmp/、构建产物与秘密）..."
git -C "$ROOT" archive --format=tar "$COMMIT" -- "${INCLUDE_PATHS[@]}" | tar -xf - -C "$PKG_DIR" \
  || die "git archive 失败；请确认提交 ${COMMIT_SHORT} 包含完整源码"
# 安装脚本放在解压后的一级目录；源码仓库仍保留 scripts/install-center.sh。
if [ -f "$PKG_DIR/scripts/install-center.sh" ]; then
  mv "$PKG_DIR/scripts/install-center.sh" "$PKG_DIR/install-center.sh"
fi
# 仓库固定测试 CA 不进入发布包（保留 docker/certs/README.md 供文档链接）。
rm -f "$PKG_DIR/docker/certs/test-ca.crt" "$PKG_DIR/docker/certs/test-ca.key"
rm -rf "$PKG_DIR/tmp" "$PKG_DIR/.scratch" "$PKG_DIR/tests" "$PKG_DIR/src/connector/test" "$PKG_DIR/web/test"
rm -rf "$PKG_DIR/web/dist" "$PKG_DIR/src/connector/dist" "$PKG_DIR/src/connector/dist-package"
find "$PKG_DIR" -type d \( -name node_modules -o -name .venv -o -name __pycache__ -o -name .pytest_cache -o -name .browser-tmp \) -prune -exec rm -rf {} + 2>/dev/null || true
find "$PKG_DIR" -type f -name '*.log' -delete 2>/dev/null || true

CREATED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
cat >"$PKG_DIR/RELEASE-INFO" <<EOF
name=feedstock-center
format=1
version=${APP_VERSION}
release_version=${RELEASE_VERSION}
project_version=${PROJECT_VERSION}
commit=${COMMIT}
created_at=${CREATED_AT}
EOF
chmod 0644 "$PKG_DIR/RELEASE-INFO"

# 必需文件检查（安装/构建/文档）。
for req in install-center.sh scripts/gen-certs.sh scripts/package-center.sh docker/compose.yaml \
  docker/compose.connector-ca.yaml docker/compose.host-data.yaml docker/center.Dockerfile src/cmd/center/VERSION VERSION web/package.json web/package-lock.json \
  go.mod go.sum .dockerignore docs/center-install.md RELEASE-INFO; do
  [ -e "$PKG_DIR/$req" ] || die "发布包缺少必需文件: $req（请确认提交 ${COMMIT_SHORT} 包含该文件）"
done

# 打包（顶层目录 feedstock-center-<release-version>/）。
( cd "$STAGE" && tar -czf "$TAR_TMP" "$PKG_NAME" ) || die "创建 tar.gz 失败"
chmod 0644 "$TAR_TMP"

# 禁止项扫描：tmp、构建产物、测试、测试 CA 私钥、秘密文件、日志。
FORBIDDEN_RE='(^|/)(tmp|\.git|\.scratch|tests|node_modules|\.venv|__pycache__|\.pytest_cache|\.browser-tmp|dist|dist-package)(/|$)|(^|/)(src/connector|web)/test(/|$)|(^|/)docker/certs/test-ca\.(crt|key)$|(^|/)(center\.env|install\.env|connector\.json)$|\.(key|pem|p12|pfx|log)$'
LISTING="$(tar -tzf "$TAR_TMP")"
if printf '%s\n' "$LISTING" | grep -Eq "$FORBIDDEN_RE"; then
  printf '%s\n' "$LISTING" | grep -E "$FORBIDDEN_RE" | head -n 20 >&2
  rm -f "$TAR_TMP"
  die "发布包包含禁止项（tmp/构建产物/测试/测试 CA 私钥/秘密/日志等）"
fi
if printf '%s\n' "$LISTING" | grep -Eq '^'"$PKG_NAME"'/docker/certs/test-ca\.'; then
  rm -f "$TAR_TMP"
  die "发布包包含仓库固定测试 CA 材料"
fi
ENTRY_COUNT="$(printf '%s\n' "$LISTING" | grep -vc '/$' || true)"

# 解压校验：安装器 --help、脚本语法、无私钥块。
UNPACK="$(mktemp -d "$OUT_DIR/.unpack.XXXXXX")"
tar -xzf "$TAR_TMP" -C "$UNPACK" || die "解压发布包失败"
TOP="$UNPACK/$PKG_NAME"
[ -d "$TOP" ] || die "发布包顶层目录不是 $PKG_NAME"
if grep -rqE -- '-----BEGIN [A-Z ]*PRIVATE KEY-----' "$TOP" 2>/dev/null; then
  grep -rlE -- '-----BEGIN [A-Z ]*PRIVATE KEY-----' "$TOP" 2>/dev/null | head -n 10 >&2
  rm -f "$TAR_TMP"
  die "发布包内容包含私有密钥块"
fi
for s in install-center.sh scripts/package-center.sh scripts/gen-certs.sh; do
  bash -n "$TOP/$s" || die "解压后的脚本语法错误: $s"
done
HELP_OUT="$(bash "$TOP/install-center.sh" --help 2>&1)" || die "解压后的安装器 --help 失败: ${HELP_OUT:0:300}"
for token in --install-dir --non-interactive --tls-mode --issuance .local/share/feedstock-center 9043 feedstock-center; do
  printf '%s' "$HELP_OUT" | grep -q -- "$token" || die "解压后的安装器 --help 缺少 $token"
done
if [ -f "$TOP/docs/center-install.md" ]; then
  grep -q 'install-center.sh' "$TOP/docs/center-install.md" || warn "docs/center-install.md 未提及 install-center.sh"
fi
ok "解压校验通过：--help 可用、脚本语法正确、无私钥块"

mv -f "$TAR_TMP" "$TAR"
SIZE="$(stat -c %s "$TAR" 2>/dev/null || wc -c <"$TAR")"
SHA="$(sha256sum "$TAR" | awk '{print $1}')"
INFO_FILE="$OUT_DIR/package-info.txt"
cat >"$INFO_FILE" <<EOF
package: ${TAR}
name: ${PKG_NAME}
version: ${APP_VERSION}
release_version: ${RELEASE_VERSION}
project_version: ${PROJECT_VERSION}
commit: ${COMMIT}
ref: ${REF}
created_at: ${CREATED_AT}
size_bytes: ${SIZE}
sha256: ${SHA}
files: ${ENTRY_COUNT}
top_dir: ${PKG_NAME}/
verify_help: ok
verify_scripts_syntax: ok
verify_no_private_key: ok
verify_no_forbidden: ok
install_hint: tar -xzf ${PKG_NAME}.tar.gz && cd ${PKG_NAME} && bash install-center.sh --help
EOF
chmod 0644 "$INFO_FILE"
ok "发布包: ${TAR}（${SIZE} 字节，${ENTRY_COUNT} 个文件，sha256=${SHA}）"
ok "包信息: ${INFO_FILE}"
printf '\n发布包已生成（仅源码/脚本/文档；不含 tmp、构建产物、测试与秘密）：\n' >&2
printf '  文件    %s\n' "$TAR"
printf '  应用版本 %s\n' "$APP_VERSION"
printf '  发布版本 %s（%s）\n' "$RELEASE_VERSION" "$COMMIT"
printf '  sha256  %s\n' "$SHA"
printf '  验证    tar -xzf %s && cd %s && bash install-center.sh --help\n' "$(basename "$TAR")" "$PKG_NAME"
printf '  安装    bash install-center.sh --non-interactive --install-dir <目录> ...（见 --help 与 docs/center-install.md）\n' >&2

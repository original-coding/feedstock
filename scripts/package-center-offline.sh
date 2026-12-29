#!/usr/bin/env bash
# 构建中心离线安装/更新包：安装/运行所需文件 + 预构建的 center/embedding/数据库镜像（docker save）。
#
# 用法：
#   bash scripts/package-center-offline.sh [--ref <git-ref>] [--out-dir <目录>] [--rebuild]
#
# 行为：
#   - 先用 scripts/package-center.sh 从 git 已提交快照生成完整源码，仅用于构建 center/embedding 镜像
#     （标签 feedstock-center:<version>、feedstock-embedding:<version>）；
#     数据库镜像取自 DB_IMAGE（默认 pgvector/pgvector:pg16），本机缺失时拉取，并以
#     feedstock-postgres:<version> 打入离线包。
#   - 最终发布包只含安装/运行所需文件（一级目录安装器、证书脚本、Compose、安装文档）与镜像；不含
#     src/web/go.mod/go.sum/spec/Dockerfile 等源码构建文件，因此目标机不支持从源码构建镜像。
#   - 镜像 docker save 到包内 images/。
#   - 写入 images/manifest.env（架构、镜像名、文件路径）与更新后的 RELEASE-INFO。
#   - 目标机安装时 install-center.sh 默认 docker load 这些镜像，不访问构建网络。
#   - 自动检查当前版本（HEAD）的最终离线包/镜像：已存在则复用并跳过对应构建；--rebuild 强制重新构建镜像与离线包。
#   - 产物：tmp/center-package-offline/feedstock-center-<release-version>-<platform>.tar.gz。
#
# 说明：只支持从已提交 git 快照打包；默认按当前主机架构构建（linux/amd64 或 linux/arm64）。
# 首次构建需要可用的 Docker 及与 docs/deployment.md 一致的构建来源（Go/npm/PyPI/模型镜像）。
# 最终离线包只用于加载预构建镜像安装/升级，不包含源码构建上下文。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}" 2>/dev/null || printf '%s' "${BASH_SOURCE[0]}")")" && pwd -P)"
# shellcheck source=scripts/lib.sh
source "$SCRIPT_DIR/lib.sh"

REF="HEAD"
OUT_DIR="$ROOT/tmp/center-package-offline"
REBUILD=0
WORK=""

usage() {
  awk 'NR == 1 { next } /^# ?/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

cleanup() {
  if [ -n "${WORK:-}" ] && [ -d "$WORK" ]; then rm -rf "$WORK"; fi
  if [ -n "${archive_tmp:-}" ] && [ -f "$archive_tmp" ]; then rm -f "$archive_tmp"; fi
  return 0
}
trap cleanup EXIT

while [ $# -gt 0 ]; do
  case "$1" in
    --ref) REF="${2:?--ref 需要 git 引用}"; shift 2 ;;
    --ref=*) REF="${1#--ref=}"; shift ;;
    --out-dir) OUT_DIR="${2:?--out-dir 需要目录}"; shift 2 ;;
    --out-dir=*) OUT_DIR="${1#--out-dir=}"; shift ;;
    --rebuild) REBUILD=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "package-center-offline: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

require_cmd git tar sha256sum stat bash

COMMIT="$(git -C "$ROOT" rev-parse --verify "${REF}^{commit}" 2>/dev/null || true)"
[ -n "$COMMIT" ] || die "无法解析 git 引用: $REF（请在 feedstock 仓库内运行）"
COMMIT_SHORT="$(git -C "$ROOT" rev-parse --short=9 "$COMMIT")"
APP_VERSION="$(git -C "$ROOT" show "${COMMIT}:src/cmd/center/VERSION" 2>/dev/null | tr -d '\r\n' || true)"
[ -n "$APP_VERSION" ] || die "提交 ${COMMIT_SHORT} 缺少 src/cmd/center/VERSION"
PROJECT_VERSION="$(git -C "$ROOT" show "${COMMIT}:VERSION" 2>/dev/null | tr -d '\r\n' || true)"
[ -n "$PROJECT_VERSION" ] || die "提交 ${COMMIT_SHORT} 缺少项目 VERSION"
VERSION="${APP_VERSION}-${COMMIT_SHORT}"
[[ "$VERSION" =~ ^[A-Za-z0-9_.-]+$ ]] || die "版本号包含不适合文件名的字符: $VERSION"

case "$(uname -m)" in
  x86_64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) die "不支持的构建主机架构: $(uname -m)（当前支持 x86_64/arm64）" ;;
esac
PLATFORM="linux/${ARCH}"
PLATFORM_TAG="linux-${ARCH}"

mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd -P)"
ARCHIVE="$OUT_DIR/feedstock-center-${VERSION}-${PLATFORM_TAG}.tar.gz"
archive_tmp=""

if [ "$REBUILD" -eq 0 ] && [ -f "$ARCHIVE" ]; then
  log "已存在当前版本（${VERSION}）离线包，跳过镜像构建与打包: $ARCHIVE"
  [ -f "$OUT_DIR/package-info.txt" ] && printf '  package-info: %s\n' "$OUT_DIR/package-info.txt" >&2
  exit 0
fi

ensure_docker_config
require_cmd docker
WORK="$(mktemp -d "$OUT_DIR/.work.XXXXXX")"
SRC_PKG_DIR="$WORK/source-package"
BUILD_SRC="$WORK/build-src"
mkdir -p "$SRC_PKG_DIR" "$BUILD_SRC"

log "生成构建用源码快照（${REF}@${VERSION}）..."
bash "$ROOT/scripts/package-center.sh" --ref "$REF" --out-dir "$SRC_PKG_DIR" >/dev/null
SRC_TAR="$(ls "$SRC_PKG_DIR"/feedstock-center-"$VERSION".tar.gz 2>/dev/null | head -n1 || true)"
[ -f "$SRC_TAR" ] || die "未找到中心源码包: $SRC_PKG_DIR/feedstock-center-${VERSION}.tar.gz"
tar -xzf "$SRC_TAR" -C "$BUILD_SRC"
PKG="$BUILD_SRC/feedstock-center-${VERSION}"
[ -d "$PKG" ] || die "源码包顶层目录不是 feedstock-center-${VERSION}"
[ -f "$PKG/install-center.sh" ] || die "源码包缺少 install-center.sh"

CENTER_REF="feedstock-center:${VERSION}"
EMBEDDING_REF="feedstock-embedding:${VERSION}"
DB_SOURCE_REF="${DB_IMAGE:-pgvector/pgvector:pg16}"
DB_REF="feedstock-postgres:${VERSION}"

need_center=1
need_embedding=1
if [ "$REBUILD" -eq 0 ]; then
  if docker image inspect "$CENTER_REF" >/dev/null 2>&1 \
    && [ "$(docker image inspect -f '{{.Architecture}}' "$CENTER_REF" 2>/dev/null || true)" = "$ARCH" ]; then
    need_center=0
  fi
  if docker image inspect "$EMBEDDING_REF" >/dev/null 2>&1 \
    && [ "$(docker image inspect -f '{{.Architecture}}' "$EMBEDDING_REF" 2>/dev/null || true)" = "$ARCH" ]; then
    need_embedding=0
  fi
fi

if ! docker image inspect "$DB_SOURCE_REF" >/dev/null 2>&1; then
  log "拉取数据库镜像 ${DB_SOURCE_REF}..."
  docker pull "$DB_SOURCE_REF" >"$WORK/db-pull.log" 2>&1 || {
    tail -n 20 "$WORK/db-pull.log" >&2 || true
    die "数据库镜像拉取失败（请检查 Docker 网络或预先准备 DB_IMAGE=${DB_SOURCE_REF}）"
  }
fi
if [ "$DB_SOURCE_REF" != "$DB_REF" ]; then
  docker tag "$DB_SOURCE_REF" "$DB_REF" || die "无法标记数据库镜像: $DB_SOURCE_REF -> $DB_REF"
fi

if [ "$need_center" -eq 1 ]; then
  log "构建中心镜像 ${CENTER_REF}（${PLATFORM}）..."
  GO_VERSION="1.23.6"
  GO_DEFAULT="https://golang.google.cn/dl/go${GO_VERSION}.linux-${ARCH}.tar.gz"
  docker build \
    -f "$PKG/docker/center.Dockerfile" \
    -t "$CENTER_REF" \
    --build-arg "NODE_IMAGE=${NODE_IMAGE:-node:20-slim}" \
    --build-arg "RUNTIME_IMAGE=${RUNTIME_IMAGE:-node:20-slim}" \
    --build-arg "GO_DOWNLOAD_URL=${GO_DOWNLOAD_URL:-$GO_DEFAULT}" \
    --build-arg "GOPROXY=${GOPROXY:-https://goproxy.cn,direct}" \
    --build-arg "GOSUMDB=${GOSUMDB:-off}" \
    --build-arg "NPM_REGISTRY=${NPM_REGISTRY:-https://registry.npmjs.org}" \
    --build-arg "NPM_REGISTRY_FALLBACK=${NPM_REGISTRY_FALLBACK:-https://registry.npmmirror.com}" \
    --build-arg "APP_COMMIT=${COMMIT}" \
    "$PKG" >"$WORK/center-build.log" 2>&1 || {
      tail -n 40 "$WORK/center-build.log" >&2 || true
      die "中心镜像构建失败（完整日志在临时目录，已清理；请重跑或设置 NODE_IMAGE/GOPROXY/NPM_REGISTRY 等构建参数）"
    }
  ok "中心镜像构建完成: $CENTER_REF"
else
  log "复用已有中心镜像: ${CENTER_REF}（架构 ${ARCH}）"
fi

if [ "$need_embedding" -eq 1 ]; then
  log "构建 embedding 镜像 ${EMBEDDING_REF}（${PLATFORM}）..."
  docker build \
    -f "$PKG/src/embedding/Dockerfile" \
    -t "$EMBEDDING_REF" \
    --build-arg "HF_ENDPOINT=${HF_ENDPOINT:-https://hf-mirror.com}" \
    --build-arg "PIP_INDEX_URL=${PIP_INDEX_URL:-https://pypi.org/simple}" \
    --build-arg "UV_INDEX_URL=${UV_INDEX_URL:-https://pypi.org/simple}" \
    --build-arg "EMBEDDING_MODEL=${EMBEDDING_MODEL:-BAAI/bge-small-zh-v1.5}" \
    "$PKG" >"$WORK/embedding-build.log" 2>&1 || {
      tail -n 40 "$WORK/embedding-build.log" >&2 || true
      die "embedding 镜像构建失败（请检查 HF_ENDPOINT/PIP_INDEX_URL/UV_INDEX_URL 等构建参数与网络）"
    }
  ok "embedding 镜像构建完成: $EMBEDDING_REF"
else
  log "复用已有 embedding 镜像: ${EMBEDDING_REF}（架构 ${ARCH}）"
fi

for img in "$CENTER_REF" "$EMBEDDING_REF" "$DB_REF"; do
  img_arch="$(docker image inspect -f '{{.Architecture}}' "$img" 2>/dev/null || true)"
  [ "$img_arch" = "$ARCH" ] || die "镜像 $img 架构为 ${img_arch:-未知}，与目标 ${ARCH} 不一致"
done

# 最终发布包只取安装/运行所需文件；源码快照仅用于上面的镜像构建。
RUNTIME_STAGE="$WORK/package"
RUNTIME_PKG="$RUNTIME_STAGE/feedstock-center-${VERSION}"
mkdir -p "$RUNTIME_PKG/images"
log "收集安装/运行文件（不含源码与构建文件）..."
git -C "$ROOT" archive --format=tar "$COMMIT" -- \
  scripts/install-center.sh scripts/gen-certs.sh \
  docker/compose.yaml docker/compose.host-data.yaml docker/compose.connector-ca.yaml \
  docs/center-install.md | tar -xf - -C "$RUNTIME_PKG" \
  || die "复制离线包安装文件失败（请确认提交 ${VERSION} 包含所需文件）"
if [ -f "$RUNTIME_PKG/scripts/install-center.sh" ]; then
  mv "$RUNTIME_PKG/scripts/install-center.sh" "$RUNTIME_PKG/install-center.sh"
fi
for req in install-center.sh scripts/gen-certs.sh docker/compose.yaml \
  docker/compose.host-data.yaml docker/compose.connector-ca.yaml docs/center-install.md; do
  [ -f "$RUNTIME_PKG/$req" ] || die "离线包缺少必需文件: $req"
done

log "保存镜像到安装包（center/embedding/db）..."
docker save -o "$RUNTIME_PKG/images/center.tar" "$CENTER_REF" || die "docker save 中心镜像失败"
docker save -o "$RUNTIME_PKG/images/embedding.tar" "$EMBEDDING_REF" || die "docker save embedding 镜像失败"
docker save -o "$RUNTIME_PKG/images/db.tar" "$DB_REF" || die "docker save 数据库镜像失败"

cat >"$RUNTIME_PKG/images/manifest.env" <<EOF
IMAGE_FORMAT=1
IMAGE_ARCH=${PLATFORM}
IMAGE_CENTER_NAME=${CENTER_REF}
IMAGE_CENTER_FILE=images/center.tar
IMAGE_EMBEDDING_NAME=${EMBEDDING_REF}
IMAGE_EMBEDDING_FILE=images/embedding.tar
IMAGE_DB_NAME=${DB_REF}
IMAGE_DB_FILE=images/db.tar
EOF
chmod 0644 "$RUNTIME_PKG/images/manifest.env"

CREATED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
cat >"$RUNTIME_PKG/RELEASE-INFO" <<EOF
name=feedstock-center
format=1
version=${APP_VERSION}
release_version=${VERSION}
project_version=${PROJECT_VERSION}
commit=${COMMIT}
created_at=${CREATED_AT}
pattern=offline-images
images=1
image_arch=${PLATFORM}
image_center=${CENTER_REF}
image_embedding=${EMBEDDING_REF}
image_db=${DB_REF}
EOF
chmod 0644 "$RUNTIME_PKG/RELEASE-INFO"

# 重新打包（顶层目录保持不变）。
ARCHIVE_TMP="$OUT_DIR/.feedstock-center-${VERSION}-${PLATFORM_TAG}.tar.gz.tmp.$$"
archive_tmp="$ARCHIVE_TMP"
( cd "$RUNTIME_STAGE" && tar -czf "$ARCHIVE_TMP" "feedstock-center-${VERSION}" ) || die "创建离线发布包失败"
mv -f "$ARCHIVE_TMP" "$ARCHIVE"
archive_tmp=""

# 基本校验：重新解压检查安装器可运行、镜像文件与清单存在。
VERIFY="$WORK/verify"
mkdir -p "$VERIFY"
tar -xzf "$ARCHIVE" -C "$VERIFY" || die "离线发布包解压失败"
VTOP="$VERIFY/feedstock-center-${VERSION}"
bash -n "$VTOP/install-center.sh" || die "离线发布包内安装器语法错误"
bash "$VTOP/install-center.sh" --help >/dev/null 2>&1 || die "离线发布包内安装器 --help 失败"
for f in images/manifest.env images/center.tar images/embedding.tar images/db.tar RELEASE-INFO; do
  [ -f "$VTOP/$f" ] || die "离线发布包缺少 $f"
done
# 离线包只允许安装/运行文件，不允许混入源码、构建文件、测试、开发文档与工具链。
forbidden="$(tar -tzf "$ARCHIVE" | grep -E '^feedstock-center-'"$VERSION"'/(src|web|spec|tests|tmp|\.git|\.scratch)/|^feedstock-center-'"$VERSION"'/(go\.mod|go\.sum|\.dockerignore|README\.md|AGENTS\.md)$|^feedstock-center-'"$VERSION"'/scripts/package-|^feedstock-center-'"$VERSION"'/docker/.*Dockerfile$' || true)"
if [ -n "$forbidden" ]; then
  printf '%s\n' "$forbidden" | head -n 20 >&2
  die "离线发布包包含不必要的源码/构建/开发文件"
fi

SIZE="$(stat -c %s "$ARCHIVE" 2>/dev/null || wc -c <"$ARCHIVE")"
SHA="$(sha256sum "$ARCHIVE" | awk '{print $1}')"
INFO="$OUT_DIR/package-info.txt"
{
  printf 'package: %s\n' "$ARCHIVE"
  printf 'name: feedstock-center-%s\n' "$VERSION"
  printf 'version: %s\n' "$APP_VERSION"
  printf 'release_version: %s\n' "$VERSION"
  printf 'project_version: %s\n' "$PROJECT_VERSION"
  printf 'commit: %s\n' "$COMMIT"
  printf 'arch: %s\n' "$PLATFORM"
  printf 'mode: offline-images\n'
  printf 'contents: install-files-and-images\n'
  printf 'size_bytes: %s\n' "$SIZE"
  printf 'sha256: %s\n' "$SHA"
  printf 'center_image: %s\n' "$CENTER_REF"
  printf 'embedding_image: %s\n' "$EMBEDDING_REF"
  printf 'db_image: %s\n' "$DB_REF"
  printf 'center_tar_sha256: %s\n' "$(sha256sum "$VTOP/images/center.tar" | awk '{print $1}')"
  printf 'embedding_tar_sha256: %s\n' "$(sha256sum "$VTOP/images/embedding.tar" | awk '{print $1}')"
  printf 'db_tar_sha256: %s\n' "$(sha256sum "$VTOP/images/db.tar" | awk '{print $1}')"
  printf 'install_hint: tar -xzf %s && cd feedstock-center-%s && bash install-center.sh --help\n' "$(basename "$ARCHIVE")" "$VERSION"
} >"$INFO"
chmod 0644 "$INFO"

printf '\n中心离线安装/更新包已生成：\n' >&2
printf '  文件    %s\n' "$ARCHIVE"
printf '  应用版本 %s\n' "$APP_VERSION"
printf '  发布版本 %s（%s）\n' "$VERSION" "$COMMIT"
printf '  架构    %s\n' "$PLATFORM"
printf '  sha256  %s\n' "$SHA"
printf '  安装    tar -xzf %s && cd feedstock-center-%s && bash install-center.sh --non-interactive --install-dir <目录> ...\n' "$(basename "$ARCHIVE")" "$VERSION" >&2
printf '  说明    仅包含安装/运行文件与预构建镜像；目标机不支持从源码构建。\n' >&2

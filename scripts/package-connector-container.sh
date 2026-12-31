#!/usr/bin/env bash
# 构建连接器 Linux 容器离线安装/更新包：安装器 + Compose + 预构建 Go 连接器镜像 + 宿主两二进制。
#
# 用法：
#   bash scripts/package-connector-container.sh [--ref <git-ref>] [--out-dir <目录>] [--rebuild]
#
# 行为：
#   - 从已提交 git 快照（默认 HEAD）构建 Go 多阶段连接器镜像（无 Node），docker save 到 images/connector.tar；
#   - 从同一快照构建宿主两二进制（feedstock-connector / feedstock-connector-agent）放入包顶层；
#   - 组装包：install-connector.sh、connector.sh、两宿主二进制、docker/connector-compose.yaml、
#     config.example.json、README.md、RELEASE-INFO、SHA256SUMS、images/manifest.env、images/connector.tar；
#     不含源码、Node、docs、旧 helper 或 SKILL；包内文件清单见 scripts/connector-container-package-files.txt；
#   - 校验：包内容门禁（check-connector-package.py）、清单精确一致、sha256sum -c、安装器语法/帮助、
#     镜像内无 Node/非 root/两二进制/CA 证书与 --version；
#   - 产物：tmp/connector-container-package/feedstock-connector-<发布版本>-linux-<arch>.tar.gz。
# 自动检查当前版本（HEAD）的最终离线包/镜像：已存在且与当前 HEAD 一致则复用并跳过构建；--rebuild 强制重建镜像与离线包。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}" 2>/dev/null || printf '%s' "${BASH_SOURCE[0]}")")" && pwd -P)"
# shellcheck source=scripts/lib.sh
source "$SCRIPT_DIR/lib.sh"

REF="HEAD"
OUT_DIR="$ROOT/tmp/connector-container-package"
REBUILD=0
WORK=""
ARCHIVE_TMP=""

usage() {
  awk 'NR == 1 { next } /^# ?/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

cleanup() {
  if [ -n "${WORK:-}" ] && [ -d "$WORK" ]; then rm -rf "$WORK"; fi
  if [ -n "${ARCHIVE_TMP:-}" ] && [ -f "$ARCHIVE_TMP" ]; then rm -f "$ARCHIVE_TMP"; fi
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
    *) echo "package-connector-container: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

require_cmd git tar sha256sum stat bash python3
if [ ! -x "$ROOT/tmp/.toolchain/go/bin/go" ] && ! command -v go >/dev/null 2>&1; then
  die "缺少 Go 工具链（先运行 bash scripts/setup-env.sh）"
fi
ensure_docker_config
require_cmd docker

COMMIT="$(git -C "$ROOT" rev-parse --verify "${REF}^{commit}" 2>/dev/null || true)"
[ -n "$COMMIT" ] || die "无法解析 git 引用: $REF（请在 feedstock 仓库内运行）"
COMMIT_SHORT="$(git -C "$ROOT" rev-parse --short=9 "$COMMIT")"
APP_VERSION="$(git -C "$ROOT" show "${COMMIT}:src/cmd/feedstock-connector/VERSION" 2>/dev/null | tr -d '\r\n' || true)"
[ -n "$APP_VERSION" ] || die "提交 ${COMMIT_SHORT} 缺少 src/cmd/feedstock-connector/VERSION"
[[ "$APP_VERSION" =~ ^[A-Za-z0-9_.-]+$ ]] || die "连接器应用版本号包含不适合文件名的字符: $APP_VERSION"
VERSION="${APP_VERSION}-${COMMIT_SHORT}"
[[ "$VERSION" =~ ^[A-Za-z0-9_.-]+$ ]] || die "版本号包含不适合文件名的字符: $VERSION"
PROJECT_VERSION="$(git -C "$ROOT" show "${COMMIT}:VERSION" 2>/dev/null | tr -d '\r\n' || true)"
[ -n "$PROJECT_VERSION" ] || die "提交 ${COMMIT_SHORT} 缺少项目 VERSION"

case "$(uname -m)" in
  x86_64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) die "不支持的构建主机架构: $(uname -m)（当前支持 x86_64/arm64）" ;;
esac
PLATFORM="linux/${ARCH}"
PLATFORM_TAG="linux-${ARCH}"
IMAGE_REF="feedstock-connector:${VERSION}"
TOP="feedstock-connector-${VERSION}-${PLATFORM_TAG}"
ARCHIVE="$OUT_DIR/${TOP}.tar.gz"
INFO="$OUT_DIR/package-info.txt"

mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd -P)"
ARCHIVE="$OUT_DIR/${TOP}.tar.gz"
INFO="$OUT_DIR/package-info.txt"

archive_meta_matches() {
  python3 - "$1" "$COMMIT" "$VERSION" "$PLATFORM_TAG" "$IMAGE_REF" <<'PY'
import sys, tarfile
path, commit, version, platform_tag, image = sys.argv[1:6]
try:
    with tarfile.open(path, 'r:*') as tf:
        text = ''
        for member in tf.getmembers():
            if member.isfile() and member.name.endswith('/RELEASE-INFO'):
                f = tf.extractfile(member)
                text = f.read().decode('utf-8', 'replace') if f else ''
                break
    info = {}
    for line in text.splitlines():
        if '=' in line:
            k, v = line.split('=', 1)
            info[k.strip()] = v.strip()
    expected = {
        'commit': commit,
        'release_version': version,
        'pattern': 'container',
        'platform': platform_tag,
        'image': image,
    }
    sys.exit(0 if all(info.get(k) == v for k, v in expected.items()) else 1)
except Exception:
    sys.exit(1)
PY
}

if [ "$REBUILD" -eq 0 ] && [ -f "$ARCHIVE" ] && [ -f "$INFO" ] \
  && grep -q "^commit: ${COMMIT}$" "$INFO" && grep -q "^release_version: ${VERSION}$" "$INFO" && grep -q "^image: ${IMAGE_REF}$" "$INFO" \
  && archive_meta_matches "$ARCHIVE"; then
  log "已存在与当前 HEAD 一致的连接器容器离线包，跳过构建与打包: $ARCHIVE"
  printf '  package-info: %s\n' "$INFO" >&2
  exit 0
fi

WORK="$(mktemp -d "$OUT_DIR/.work.XXXXXX")"
BUILD_SRC="$WORK/build-src"
mkdir -p "$BUILD_SRC"
git -C "$ROOT" archive --format=tar "$COMMIT" -- \
  VERSION go.mod go.sum src docker/connector.Dockerfile docker/connector-compose.yaml \
  scripts/build-connector-binaries.sh scripts/install-connector.sh \
  scripts/connector-container-package-files.txt | tar -xf - -C "$BUILD_SRC" \
  || die "导出已提交快照失败: ${COMMIT_SHORT}"
[ -f "$BUILD_SRC/docker/connector.Dockerfile" ] || die "提交 ${COMMIT_SHORT} 缺少 docker/connector.Dockerfile"
[ -f "$BUILD_SRC/scripts/install-connector.sh" ] || die "提交 ${COMMIT_SHORT} 缺少 scripts/install-connector.sh"
[ -f "$BUILD_SRC/src/connector/connector.sh" ] || die "提交 ${COMMIT_SHORT} 缺少 src/connector/connector.sh"

# ---------------------------------------------------------------------------
# 构建/复用连接器镜像（Go 多阶段；运行镜像无 Node）
# ---------------------------------------------------------------------------
need_build=1
if [ "$REBUILD" -eq 0 ] && docker image inspect "$IMAGE_REF" >/dev/null 2>&1 \
  && [ "$(docker image inspect -f '{{.Architecture}}' "$IMAGE_REF" 2>/dev/null || true)" = "$ARCH" ]; then
  need_build=0
fi
if [ "$need_build" -eq 1 ]; then
  log "构建连接器镜像 ${IMAGE_REF}（${PLATFORM}，Go 多阶段，无 Node）..."
  docker build \
    -f "$BUILD_SRC/docker/connector.Dockerfile" \
    -t "$IMAGE_REF" \
    --build-arg "BUILD_IMAGE=${CONNECTOR_BUILD_IMAGE:-debian:bookworm-slim}" \
    --build-arg "RUNTIME_IMAGE=${CONNECTOR_RUNTIME_IMAGE:-debian:bookworm-slim}" \
    --build-arg "GO_DOWNLOAD_URL=${CONNECTOR_GO_DOWNLOAD_URL:-https://golang.google.cn/dl/go1.23.6.linux-${ARCH}.tar.gz}" \
    --build-arg "GOPROXY=${GOPROXY:-https://goproxy.cn,direct}" \
    --build-arg "GOSUMDB=${GOSUMDB:-off}" \
    --build-arg "APP_COMMIT=${COMMIT}" \
    --build-arg "APP_VERSION=${VERSION}" \
    "$BUILD_SRC" >"$WORK/connector-build.log" 2>&1 || {
      tail -n 40 "$WORK/connector-build.log" >&2 || true
      die "连接器镜像构建失败（请检查 Docker 网络/镜像源/Go 下载参数与构建日志）"
    }
  ok "连接器镜像构建完成: $IMAGE_REF"
else
  log "复用已有连接器镜像: ${IMAGE_REF}（架构 ${ARCH}）"
fi

img_arch="$(docker image inspect -f '{{.Architecture}}' "$IMAGE_REF" 2>/dev/null || true)"
[ "$img_arch" = "$ARCH" ] || die "镜像 $IMAGE_REF 架构为 ${img_arch:-未知}，与目标 ${ARCH} 不一致"

# ---------------------------------------------------------------------------
# 组装离线包
# ---------------------------------------------------------------------------
PKG="$WORK/package/$TOP"
mkdir -p "$PKG/docker" "$PKG/images"
docker save -o "$PKG/images/connector.tar" "$IMAGE_REF" || die "docker save 连接器镜像失败"

log "构建宿主两二进制（linux/${ARCH}）..."
bash "$BUILD_SRC/scripts/build-connector-binaries.sh" \
  --out-dir "$PKG" --goos linux --goarch "$ARCH" \
  --version "$VERSION" --commit "$COMMIT" >&2 \
  || die "宿主两二进制构建失败"
for tool in feedstock-connector feedstock-connector-agent; do
  [ -x "$PKG/$tool" ] || die "宿主两二进制构建失败: $tool"
  chmod 0755 "$PKG/$tool"
done

cp -f "$BUILD_SRC/scripts/install-connector.sh" "$PKG/install-connector.sh" || die "复制安装器失败"
cp -f "$BUILD_SRC/src/connector/connector.sh" "$PKG/connector.sh" || die "复制实例控制入口模板失败"
cp -f "$BUILD_SRC/src/connector/README.md" "$PKG/README.md" || die "复制 README 失败"
cp -f "$BUILD_SRC/src/connector/config.example.json" "$PKG/config.example.json" || die "复制 config.example.json 失败"
cp -f "$BUILD_SRC/docker/connector-compose.yaml" "$PKG/docker/connector-compose.yaml" || die "复制 Compose 文件失败"
chmod 0755 "$PKG/install-connector.sh" "$PKG/connector.sh"

CREATED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
cat >"$PKG/RELEASE-INFO" <<EOF
name=feedstock-connector
format=1
version=${APP_VERSION}
release_version=${VERSION}
project_version=${PROJECT_VERSION}
commit=${COMMIT}
created_at=${CREATED_AT}
pattern=container
image=${IMAGE_REF}
platform=${PLATFORM_TAG}
EOF
chmod 0644 "$PKG/RELEASE-INFO"

cat >"$PKG/images/manifest.env" <<EOF
IMAGE_FORMAT=1
IMAGE_ARCH=${PLATFORM}
IMAGE_CONNECTOR_NAME=${IMAGE_REF}
IMAGE_CONNECTOR_FILE=images/connector.tar
EOF
chmod 0644 "$PKG/images/manifest.env"

(
  cd "$PKG"
  {
    find . -type f ! -name 'SHA256SUMS' -printf '%P\n' | LC_ALL=C sort | while IFS= read -r f; do
      sha256sum "$f"
    done
  } >SHA256SUMS
)
chmod 0644 "$PKG/SHA256SUMS"

ARCHIVE_TMP="$OUT_DIR/.${TOP}.tar.gz.tmp.$$"
( cd "$WORK/package" && tar -czf "$ARCHIVE_TMP" "$TOP" ) || die "创建连接器容器发布包失败"
mv -f "$ARCHIVE_TMP" "$ARCHIVE"
ARCHIVE_TMP=""
ok "连接器容器离线包: $ARCHIVE"

# ---------------------------------------------------------------------------
# 校验：清单精确一致、包内容门禁、sha256sum -c、安装器、镜像内容
# ---------------------------------------------------------------------------
log "校验连接器容器离线包..."
VERIFY="$WORK/verify"
mkdir -p "$VERIFY"
tar -xzf "$ARCHIVE" -C "$VERIFY" || die "连接器容器发布包解压失败"
VTOP="$VERIFY/$TOP"
[ -d "$VTOP" ] || die "连接器容器发布包缺少顶层目录: $TOP"
( cd "$VTOP" && sha256sum -c SHA256SUMS >/dev/null ) || die "连接器容器发布包 SHA256SUMS 校验失败"

manifest_file="$WORK/connector-container-package-files.txt"
git -C "$ROOT" show "${COMMIT}:scripts/connector-container-package-files.txt" >"$manifest_file" || die "读取容器包清单失败"
expected_files="$(sed -e 's/#.*//' -e 's/[[:space:]]*$//' -e '/^$/d' "$manifest_file" | sort)"
actual_files="$(cd "$VTOP" && find . -type f -printf '%P\n' | sort)"
if [ "$expected_files" != "$actual_files" ]; then
  printf '期望文件:\n%s\n实际文件:\n%s\n' "$expected_files" "$actual_files" >&2
  die "连接器容器发布包文件清单与 scripts/connector-container-package-files.txt 不一致"
fi

python3 "$ROOT/scripts/check-connector-package.py" --archive "$ARCHIVE" --platform container --require-binaries --require-sha256sums >&2 \
  || die "连接器容器包内容门禁失败: $ARCHIVE"

for s in install-connector.sh connector.sh; do
  bash -n "$VTOP/$s" || die "发布包内 $s 语法错误"
done
help_out="$(bash "$VTOP/install-connector.sh" --help 2>&1)" || die "包内 install-connector.sh --help 失败: ${help_out:0:300}"
printf '%s' "$help_out" | grep -q '安装选项' || die "包内 install-connector.sh --help 缺少安装选项说明"
for tool in feedstock-connector feedstock-connector-agent; do
  ver="$("$VTOP/$tool" --version | head -n1 | tr -d '\r' || true)"
  [ "$ver" = "$tool $VERSION" ] || die "包内 $tool --version 不匹配（期望 \"$tool $VERSION\"，实际 \"$ver\"）"
done

log "校验镜像内容（无 Node/npm、非 root、两二进制、CA 证书、--version）..."
img_ver="$(docker run --rm --network none "$IMAGE_REF" --version 2>/dev/null | head -n1 | tr -d '\r' || true)"
[ "$img_ver" = "feedstock-connector $VERSION" ] || die "镜像内 feedstock-connector --version 不匹配（期望 \"feedstock-connector $VERSION\"，实际 \"$img_ver\"）"
img_agent_ver="$(docker run --rm --network none --entrypoint /app/bin/feedstock-connector-agent "$IMAGE_REF" --version 2>/dev/null | head -n1 | tr -d '\r' || true)"
[ "$img_agent_ver" = "feedstock-connector-agent $VERSION" ] || die "镜像内 feedstock-connector-agent --version 不匹配（期望 \"feedstock-connector-agent $VERSION\"，实际 \"$img_agent_ver\"）"
if ! docker run --rm --network none --entrypoint /bin/sh "$IMAGE_REF" -c 'set -e; ! command -v node >/dev/null 2>&1; ! command -v npm >/dev/null 2>&1; test -x /app/bin/feedstock-connector; test -x /app/bin/feedstock-connector-agent; test -s /etc/ssl/certs/ca-certificates.crt; test "$(id -u)" != "0"; test ! -d /app/src; test ! -d /app/dist' >/dev/null 2>&1; then
  die "镜像内容检查失败：必须无 Node/npm、非 root、两二进制存在且可执行、含 CA 证书、无源码/dist"
fi
ok "镜像内容检查通过"

SIZE="$(stat -c %s "$ARCHIVE" 2>/dev/null || wc -c <"$ARCHIVE")"
SHA="$(sha256sum "$ARCHIVE" | awk '{print $1}')"
{
  printf 'package: %s\n' "$ARCHIVE"
  printf 'name: %s\n' "$TOP"
  printf 'version: %s\n' "$APP_VERSION"
  printf 'release_version: %s\n' "$VERSION"
  printf 'project_version: %s\n' "$PROJECT_VERSION"
  printf 'commit: %s\n' "$COMMIT"
  printf 'arch: %s\n' "$PLATFORM"
  printf 'mode: container-offline-image\n'
  printf 'contents: installer-control-cli-and-image\n'
  printf 'image: %s\n' "$IMAGE_REF"
  printf 'size_bytes: %s\n' "$SIZE"
  printf 'sha256: %s\n' "$SHA"
  printf 'image_tar_sha256: %s\n' "$(sha256sum "$VTOP/images/connector.tar" | awk '{print $1}')"
  printf 'install_hint: tar -xzf %s && cd %s && bash install-connector.sh --help\n' "$(basename "$ARCHIVE")" "$TOP"
} >"$INFO"
chmod 0644 "$INFO"

printf '\n连接器 Linux 容器离线安装/更新包已生成：\n' >&2
printf '  文件    %s\n' "$ARCHIVE"
printf '  应用版本 %s\n' "$APP_VERSION"
printf '  发布版本 %s（%s）\n' "$VERSION" "$COMMIT"
printf '  架构    %s\n' "$PLATFORM"
printf '  镜像    %s\n' "$IMAGE_REF"
printf '  sha256  %s\n' "$SHA"
printf '  安装    tar -xzf %s && cd %s && bash install-connector.sh --help\n' "$(basename "$ARCHIVE")" "$TOP" >&2

#!/usr/bin/env bash
# 构建连接器 Linux 容器离线安装/更新包：安装脚本 + Compose + 预构建连接器镜像。
#
# 用法：
#   bash scripts/package-connector-container.sh [--ref <git-ref>] [--out-dir <目录>] [--rebuild]
#
# 行为：
#   - 从已提交 git 快照取安装脚本、实例控制入口模板、全局 CLI 模板/安装辅助、connector Compose
#     与连接器源码构建镜像；
#   - 产出 feedstock-connector 镜像（标签 feedstock-connector:<version>），docker save 到 images/；
#   - 最终包含安装/运行所需文件：一级目录 install-connector.sh、connector-control.sh、
#     connector-cli.sh、connector-cli-install.sh、connector-ca-trust.sh、feedstock-connector-download、feedstock-connector-ingest、
#     docker/connector-compose.yaml、安装文档、
#     RELEASE-INFO、images/manifest.env 与 images/connector.tar；
#     不含连接器源码、config.example.json、README/AGENTS、SKILL 或镜像构建文件；
#     包内完整文件清单见 scripts/connector-container-package-files.txt（打包脚本与离线验证共用）；
#   - 目标机解压后执行 install-connector.sh，默认 docker load 镜像，不依赖 Node/npm。
#
# 产物：tmp/connector-container-package/feedstock-connector-<release-version>-<platform>.tar.gz
# 自动检查当前版本（HEAD）的最终离线包/镜像：已存在则复用并跳过对应构建；--rebuild 强制重新构建镜像与离线包。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}" 2>/dev/null || printf '%s' "${BASH_SOURCE[0]}")")" && pwd -P)"
# shellcheck source=scripts/lib.sh
source "$SCRIPT_DIR/lib.sh"

REF="HEAD"
OUT_DIR="$ROOT/tmp/connector-container-package"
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
    *) echo "package-connector-container: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

require_cmd git tar sha256sum stat bash python3
if [ ! -x "$ROOT/tmp/.toolchain/go/bin/go" ] && ! command -v go >/dev/null 2>&1; then
  die "缺少 Go 工具链（先运行 bash scripts/setup-env.sh）"
fi

COMMIT="$(git -C "$ROOT" rev-parse --verify "${REF}^{commit}" 2>/dev/null || true)"
[ -n "$COMMIT" ] || die "无法解析 git 引用: $REF（请在 feedstock 仓库内运行）"
COMMIT_SHORT="$(git -C "$ROOT" rev-parse --short=9 "$COMMIT")"
APP_VERSION="$(git -C "$ROOT" show "${COMMIT}:src/connector/package.json" 2>/dev/null | python3 -c 'import json,sys; print(json.load(sys.stdin)["version"])' || true)"
[ -n "$APP_VERSION" ] || die "提交 ${COMMIT_SHORT} 缺少 src/connector/package.json 的 version"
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

mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd -P)"
ARCHIVE="$OUT_DIR/feedstock-connector-${VERSION}-${PLATFORM_TAG}.tar.gz"
archive_tmp=""

if [ "$REBUILD" -eq 0 ] && [ -f "$ARCHIVE" ]; then
  log "已存在当前版本（${VERSION}）离线包，跳过镜像构建与打包: $ARCHIVE"
  [ -f "$OUT_DIR/package-info.txt" ] && printf '  package-info: %s\n' "$OUT_DIR/package-info.txt" >&2
  exit 0
fi

ensure_docker_config
require_cmd docker
WORK="$(mktemp -d "$OUT_DIR/.work.XXXXXX")"
BUILD_SRC="$WORK/build-src"
PKG="$WORK/package/feedstock-connector-${VERSION}"
mkdir -p "$PKG/scripts" "$PKG/docker" "$PKG/docs" "$PKG/images" "$WORK/package"

need_build=1
if [ "$REBUILD" -eq 0 ] && docker image inspect "$IMAGE_REF" >/dev/null 2>&1 \
  && [ "$(docker image inspect -f '{{.Architecture}}' "$IMAGE_REF" 2>/dev/null || true)" = "$ARCH" ]; then
  need_build=0
fi

if [ "$need_build" -eq 1 ]; then
  # 用已提交快照构建，保证镜像与 commit 一致。
  mkdir -p "$BUILD_SRC"
  git -C "$ROOT" archive --format=tar "$COMMIT" -- VERSION src/connector docker/connector.Dockerfile docker/connector-entrypoint.sh | tar -xf - -C "$BUILD_SRC"
  [ -f "$BUILD_SRC/src/connector/package.json" ] || die "提交 ${VERSION} 缺少 src/connector"
  log "构建连接器镜像 ${IMAGE_REF}（${PLATFORM}）..."
  docker build \
    -f "$BUILD_SRC/docker/connector.Dockerfile" \
    -t "$IMAGE_REF" \
    --build-arg "NODE_IMAGE=${NODE_IMAGE:-node:20-slim}" \
    --build-arg "NPM_REGISTRY=${NPM_REGISTRY:-https://registry.npmjs.org}" \
    --build-arg "NPM_REGISTRY_FALLBACK=${NPM_REGISTRY_FALLBACK:-https://registry.npmmirror.com}" \
    --build-arg "APP_COMMIT=${COMMIT}" \
    "$BUILD_SRC" >"$WORK/connector-build.log" 2>&1 || {
      tail -n 40 "$WORK/connector-build.log" >&2 || true
      die "连接器镜像构建失败（请检查 NODE_IMAGE/NPM_REGISTRY 等构建参数与网络）"
    }
  ok "连接器镜像构建完成: $IMAGE_REF"
else
  log "复用已有连接器镜像: ${IMAGE_REF}（架构 ${ARCH}）"
fi

img_arch="$(docker image inspect -f '{{.Architecture}}' "$IMAGE_REF" 2>/dev/null || true)"
[ "$img_arch" = "$ARCH" ] || die "镜像 $IMAGE_REF 架构为 ${img_arch:-未知}，与目标 ${ARCH} 不一致"

mkdir -p "$PKG/images"
docker save -o "$PKG/images/connector.tar" "$IMAGE_REF" || die "docker save 连接器镜像失败"

# 复制运行/安装所需文件（来自同一 commit）；源码与文档示例不进入离线包。
# 安装器、实例控制入口模板与全局 CLI 模板/安装辅助放在包顶层（与 install-connector.sh 同级）。
git -C "$ROOT" archive --format=tar "$COMMIT" -- \
  scripts/install-connector.sh scripts/connector-control.sh \
  scripts/connector-cli.sh scripts/connector-cli-install.sh scripts/connector-ca-trust.sh \
  docker/connector-compose.yaml \
  docs/connector.md docs/connector-setup.md docs/center-install.md | tar -xf - -C "$PKG" || die "复制连接器安装文件失败"
for f in install-connector.sh connector-control.sh connector-cli.sh connector-cli-install.sh connector-ca-trust.sh; do
  [ -f "$PKG/scripts/$f" ] || die "提交 ${VERSION} 缺少 scripts/$f"
  mv "$PKG/scripts/$f" "$PKG/$f"
  chmod 0755 "$PKG/$f"
done
rmdir "$PKG/scripts" 2>/dev/null || true
[ -f "$PKG/install-connector.sh" ] || die "发布包缺少 install-connector.sh"
[ -f "$PKG/connector-control.sh" ] || die "发布包缺少 connector-control.sh"
[ -f "$PKG/connector-cli.sh" ] || die "发布包缺少 connector-cli.sh"
[ -f "$PKG/connector-cli-install.sh" ] || die "发布包缺少 connector-cli-install.sh"
[ -f "$PKG/connector-ca-trust.sh" ] || die "发布包缺少 connector-ca-trust.sh"
[ -f "$PKG/docker/connector-compose.yaml" ] || die "发布包缺少 docker/connector-compose.yaml"

# 从同一 commit 构建 agent CLI 到包顶层（安装器与全局 CLI 使用；与镜像同源）。
AGENT_SRC="$WORK/agent-src"
mkdir -p "$AGENT_SRC"
git -C "$ROOT" archive --format=tar "$COMMIT" -- \
  scripts/build-agent-cli.sh go.mod go.sum \
  src/cmd/feedstock-connector-download src/cmd/feedstock-connector-ingest src/internal/agentcli \
  | tar -xf - -C "$AGENT_SRC" || die "复制 agent CLI 源码失败"
AGENT_GO_BIN="$ROOT/tmp/.toolchain/go/bin/go"
if [ ! -x "$AGENT_GO_BIN" ]; then AGENT_GO_BIN="$(command -v go 2>/dev/null || true)"; fi
FEEDSTOCK_GO_BIN="$AGENT_GO_BIN" bash "$AGENT_SRC/scripts/build-agent-cli.sh" \
  --out-dir "$PKG" --goos linux --goarch "$ARCH" --version "$VERSION"
for tool in feedstock-connector-download feedstock-connector-ingest; do
  [ -x "$PKG/$tool" ] || die "agent 工具构建失败: $tool"
done

# Agent SKILL 独立打包交付（scripts/package-skills.sh），不再随连接器包分发或安装。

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
platform=${PLATFORM}
EOF
chmod 0644 "$PKG/RELEASE-INFO"

cat >"$PKG/images/manifest.env" <<EOF
IMAGE_FORMAT=1
IMAGE_ARCH=${PLATFORM}
IMAGE_CONNECTOR_NAME=${IMAGE_REF}
IMAGE_CONNECTOR_FILE=images/connector.tar
EOF
chmod 0644 "$PKG/images/manifest.env"

ARCHIVE_TMP="$OUT_DIR/.feedstock-connector-${VERSION}-${PLATFORM_TAG}.tar.gz.tmp.$$"
archive_tmp="$ARCHIVE_TMP"
( cd "$WORK/package" && tar -czf "$ARCHIVE_TMP" "feedstock-connector-${VERSION}" ) || die "创建连接器容器发布包失败"
mv -f "$ARCHIVE_TMP" "$ARCHIVE"
archive_tmp=""

VERIFY="$WORK/verify"
mkdir -p "$VERIFY"
tar -xzf "$ARCHIVE" -C "$VERIFY" || die "连接器容器发布包解压失败"
VTOP="$VERIFY/feedstock-connector-${VERSION}"
for s in install-connector.sh connector-control.sh connector-cli.sh connector-cli-install.sh connector-ca-trust.sh; do
  bash -n "$VTOP/$s" || die "发布包内 $s 语法错误"
done
for f in install-connector.sh connector-control.sh connector-cli.sh connector-cli-install.sh connector-ca-trust.sh \
  feedstock-connector-download feedstock-connector-ingest \
  docker/connector-compose.yaml images/manifest.env images/connector.tar RELEASE-INFO; do
  [ -f "$VTOP/$f" ] || die "连接器容器发布包缺少 $f"
done
# 当前版本包内容必须与共享清单一致；旧提交没有清单文件时保持原有检查。
if git -C "$ROOT" cat-file -e "${COMMIT}:scripts/connector-container-package-files.txt" 2>/dev/null; then
  manifest_file="$WORK/connector-container-package-files.txt"
  git -C "$ROOT" show "${COMMIT}:scripts/connector-container-package-files.txt" >"$manifest_file"
  expected_files="$(sed -e 's/#.*//' -e 's/[[:space:]]*$//' -e '/^$/d' "$manifest_file" | sort)"
  actual_files="$(cd "$VTOP" && find . -type f -printf '%P\n' | sort)"
  if [ "$expected_files" != "$actual_files" ]; then
    printf '期望文件:\n%s\n实际文件:\n%s\n' "$expected_files" "$actual_files" >&2
    die "连接器容器发布包文件清单与 scripts/connector-container-package-files.txt 不一致"
  fi
fi
# 离线包只允许安装/运行所需文件，不允许混入源码、构建文件、开发文档、脚本目录或旧 SKILL 目录。
forbidden="$(tar -tzf "$ARCHIVE" | grep -E '^feedstock-connector-'"$VERSION"'/(src|web|spec|tests|tmp|\.git|\.scratch|skills|scripts)(/|$)|^feedstock-connector-'"$VERSION"'/(README\.md|AGENTS\.md|config\.example\.json)$|^feedstock-connector-'"$VERSION"'/scripts/package-|^feedstock-connector-'"$VERSION"'/docker/.*Dockerfile$' || true)"
if [ -n "$forbidden" ]; then
  printf '%s\n' "$forbidden" | head -n 20 >&2
  die "连接器容器发布包包含不必要的源码/构建/开发文件"
fi

SIZE="$(stat -c %s "$ARCHIVE" 2>/dev/null || wc -c <"$ARCHIVE")"
SHA="$(sha256sum "$ARCHIVE" | awk '{print $1}')"
INFO="$OUT_DIR/package-info.txt"
{
  printf 'package: %s\n' "$ARCHIVE"
  printf 'name: feedstock-connector-%s\n' "$VERSION"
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
  printf 'install_hint: tar -xzf %s && cd feedstock-connector-%s && bash install-connector.sh --help\n' "$(basename "$ARCHIVE")" "$VERSION"
} >"$INFO"
chmod 0644 "$INFO"

printf '\n连接器 Linux 容器离线安装/更新包已生成：\n' >&2
printf '  文件    %s\n' "$ARCHIVE"
printf '  应用版本 %s\n' "$APP_VERSION"
printf '  发布版本 %s（%s）\n' "$VERSION" "$COMMIT"
printf '  架构    %s\n' "$PLATFORM"
printf '  镜像    %s\n' "$IMAGE_REF"
printf '  sha256  %s\n' "$SHA"
printf '  安装    tar -xzf %s && cd feedstock-connector-%s && bash install-connector.sh --help\n' "$(basename "$ARCHIVE")" "$VERSION" >&2

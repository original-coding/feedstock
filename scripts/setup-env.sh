#!/usr/bin/env bash
# 准备项目内工具链（Go / Node / uv / Python）到 tmp/.toolchain（已 gitignore），
# 以及 Web E2E 的 Playwright 到 tmp/playwright。
#
# 用法：
#   bash scripts/setup-env.sh [--quiet] [--check] [--force] [--full]
#
# 默认安装列表（项目目录 tmp/.toolchain，版本见 scripts/toolchain.env）：
#   Go、Node、uv、Python；Web E2E 的 @playwright/test 安装到 tmp/playwright（不下载浏览器，
#   使用系统 Chrome）；不写入系统目录。
#
# 全量列表（--full，可选，apt 安装到系统，不进入项目目录）：
#   ca-certificates、curl、git、python3、openssl、tar、gzip、
#   docker.io、docker-compose-v2；仅在缺失时安装（需要 root 或 sudo）。
#   已有命令但不可用时只报告并保留现有安装，不会覆盖 Docker CE/Desktop 等。
#   只有现有 Docker 确认来自 Ubuntu docker.io 时，才会补装 docker-compose-v2。
#
# 行为：
#   - 按 scripts/toolchain.env 下载官方工具链，写入仓库 tmp/.toolchain；
#   - 生成 tmp/.toolchain/env.sh，现有脚本通过 scripts/lib.sh 自动加载；
#   - 已存在正确版本时跳过，--force 强制重装；
#   - --check 只检查不下载；缺失时以非零退出。
#   - Docker/curl/git 等系统依赖默认假定存在；默认只检查提示，--full 才自动 apt 安装。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}" 2>/dev/null || printf '%s' "${BASH_SOURCE[0]}")")" && pwd -P)"
ROOT="$(cd "$SCRIPT_DIR/.." && pwd -P)"
TC="$ROOT/tmp/.toolchain"
PW_DIR="$ROOT/tmp/playwright"

# shellcheck source=scripts/toolchain.env
source "$SCRIPT_DIR/toolchain.env"

QUIET=0
CHECK=0
FORCE=0
FULL=0

# 默认安装列表（项目目录）与全量列表（系统 apt 包）。
PROJECT_TOOLS=(go node uv python playwright)
SYSTEM_PACKAGES=(ca-certificates curl git python3 openssl tar gzip docker.io docker-compose-v2)

log()  { if [ "$QUIET" -eq 0 ]; then printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*" >&2; fi; }
ok()   { if [ "$QUIET" -eq 0 ]; then printf '  ok  %s\n' "$*" >&2; fi; }
warn() { if [ "$QUIET" -eq 0 ]; then printf '  WARN %s\n' "$*" >&2; fi; }
die()  { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

usage() {
  awk 'NR == 1 { next } /^# ?/ { sub(/^# ?/, ""); print; next } { exit }' "$0"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --quiet) QUIET=1; shift ;;
    --check) CHECK=1; shift ;;
    --force) FORCE=1; shift ;;
    --full) FULL=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) printf 'setup-env: 未知参数: %s\n' "$1" >&2; usage >&2; exit 2 ;;
  esac
done
[ "$CHECK" -eq 1 ] && [ "$FORCE" -eq 1 ] && die "--check 与 --force 不能同时使用"
[ "$CHECK" -eq 1 ] && [ "$FULL" -eq 1 ] && die "--check 与 --full 不能同时使用"

case "$(uname -s)" in
  Linux) ;;
  *) die "仅支持 Linux（含 WSL2）；当前系统: $(uname -s)" ;;
esac

case "$(uname -m)" in
  x86_64|amd64)
    GO_ARCH=amd64; NODE_ARCH=x64; UV_ARCH=x86_64
    GO_SHA="$GO_SHA256_AMD64"; NODE_SHA="$NODE_SHA256_X64"; UV_SHA="$UV_SHA256_X86_64"
    ;;
  aarch64|arm64)
    GO_ARCH=arm64; NODE_ARCH=arm64; UV_ARCH=aarch64
    GO_SHA="$GO_SHA256_ARM64"; NODE_SHA="$NODE_SHA256_ARM64"; UV_SHA="$UV_SHA256_AARCH64"
    ;;
  *) die "不支持的架构: $(uname -m)（当前支持 x86_64/arm64）" ;;
esac

go_ok() {
  [ -x "$TC/go/bin/go" ] && "$TC/go/bin/go" version 2>/dev/null | grep -q "go${GO_VERSION}"
}
node_ok() {
  [ -x "$TC/node/bin/node" ] && [ "$("$TC/node/bin/node" -v 2>/dev/null || true)" = "v${NODE_VERSION}" ]
}
uv_ok() {
  [ -x "$TC/bin/uv" ] && "$TC/bin/uv" --version 2>/dev/null | grep -q "uv ${UV_VERSION}"
}
python_ok() {
  [ -d "$TC/python" ] \
    && find "$TC/python" -maxdepth 1 -type d -name "cpython-${PYTHON_VERSION}.*" -print -quit 2>/dev/null | grep -q . \
    && [ -x "$TC/bin/python${PYTHON_VERSION}" ]
}
playwright_ok() {
  [ -f "$PW_DIR/node_modules/@playwright/test/package.json" ] \
    && [ -x "$TC/node/bin/node" ] \
    && "$TC/node/bin/node" -e '
      const p = require(process.argv[1]);
      process.exit(p.version === process.argv[2] ? 0 : 1);
    ' "$PW_DIR/node_modules/@playwright/test/package.json" "$PLAYWRIGHT_VERSION" 2>/dev/null
}

tool_usable() {
  local cmd="$1"
  case "$cmd" in
    openssl) openssl version >/dev/null 2>&1 ;;
    uname) uname -s >/dev/null 2>&1 ;;
    mktemp) mktemp --version >/dev/null 2>&1 ;;
    *) "$cmd" --version >/dev/null 2>&1 ;;
  esac
}

docker_pkg_installed() {
  command -v dpkg-query >/dev/null 2>&1 || return 1
  dpkg-query -W -f='${Status}' docker.io 2>/dev/null | grep -q '^install ok installed'
}

# 只返回需要 apt 安装的缺失包。命令存在但不可用时不返回，避免覆盖现有安装。
system_missing_packages() {
  local -a missing=()
  command -v curl >/dev/null 2>&1 || missing+=(curl)
  command -v git >/dev/null 2>&1 || missing+=(git)
  command -v python3 >/dev/null 2>&1 || missing+=(python3)
  command -v openssl >/dev/null 2>&1 || missing+=(openssl)
  command -v tar >/dev/null 2>&1 || missing+=(tar)
  command -v gzip >/dev/null 2>&1 || missing+=(gzip)
  [ -s /etc/ssl/certs/ca-certificates.crt ] || missing+=(ca-certificates)
  if ! command -v docker >/dev/null 2>&1; then
    missing+=(docker.io docker-compose-v2)
  elif tool_usable docker && ! docker compose version >/dev/null 2>&1; then
    # 只有确认是 Ubuntu docker.io 安装时才补装配套 Compose，避免覆盖 Docker CE/Desktop。
    if docker_pkg_installed; then
      missing+=(docker-compose-v2)
    fi
  fi
  if [ "${#missing[@]}" -gt 0 ]; then
    printf '%s\n' "${missing[@]}"
  fi
}

run_as_root() {
  if [ "$(id -u)" -eq 0 ]; then
    "$@"
  elif command -v sudo >/dev/null 2>&1; then
    sudo "$@"
  else
    die "系统依赖需要 root 或 sudo 才能安装到系统；请用 root 运行或先安装 sudo"
  fi
}

install_system_packages() {
  command -v apt-get >/dev/null 2>&1 || die "自动安装系统依赖仅支持 apt（Debian/Ubuntu）；请手动安装，全量列表: ${SYSTEM_PACKAGES[*]}"
  local -a missing
  mapfile -t missing < <(system_missing_packages)
  if [ "${#missing[@]}" -eq 0 ]; then
    log "未发现需要安装的缺失系统包（现有工具不会被覆盖）"
    return 0
  fi
  log "安装系统依赖到系统（不动项目目录）: ${missing[*]}"
  run_as_root env DEBIAN_FRONTEND=noninteractive apt-get update -qq
  run_as_root env DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends "${missing[@]}"
  mapfile -t missing < <(system_missing_packages)
  [ "${#missing[@]}" -eq 0 ] || die "系统依赖安装后仍缺失: ${missing[*]}"
  ok "系统依赖就绪"
}

check_system_tools() {
  local -a missing
  mapfile -t missing < <(system_missing_packages)
  if [ "${#missing[@]}" -gt 0 ]; then
    warn "系统依赖缺失: ${missing[*]}；运行 bash scripts/setup-env.sh --full 可只安装缺失项"
  fi
  local c
  for c in curl git python3 openssl tar gzip; do
    if command -v "$c" >/dev/null 2>&1 && ! tool_usable "$c"; then
      warn "系统依赖 $c 存在但不可用；不会覆盖现有安装，请按现有安装方式修复"
    fi
  done
  if command -v docker >/dev/null 2>&1; then
    if ! tool_usable docker; then
      warn "系统依赖 docker 存在但不可用；不会覆盖现有安装，请按现有安装方式修复"
    else
      if ! docker info >/dev/null 2>&1; then
        warn "Docker 已安装但当前用户无法访问 daemon（请检查 Docker 服务或 docker 组）"
      fi
      if ! docker compose version >/dev/null 2>&1; then
        if docker_pkg_installed; then
          warn "Docker 来自 Ubuntu docker.io，但缺少 Compose 插件；--full 只会补装 docker-compose-v2"
        else
          warn "Docker 已安装但缺少 Compose 插件；现有 Docker 不是 Ubuntu docker.io 安装，脚本不会安装 docker-compose-v2（请按现有 Docker 安装方式补装插件）"
        fi
      fi
    fi
  fi
}

if [ "$CHECK" -eq 1 ]; then
  missing=0
  for c in curl tar gzip sha256sum uname mktemp; do
    if ! command -v "$c" >/dev/null 2>&1; then
      printf '缺少系统命令: %s\n' "$c" >&2
      missing=1
    elif ! tool_usable "$c"; then
      printf '系统命令存在但不可用: %s\n' "$c" >&2
      missing=1
    fi
  done
  go_ok || { printf 'Go %s: 未就绪\n' "$GO_VERSION" >&2; missing=1; }
  node_ok || { printf 'Node %s: 未就绪\n' "$NODE_VERSION" >&2; missing=1; }
  uv_ok || { printf 'uv %s: 未就绪\n' "$UV_VERSION" >&2; missing=1; }
  python_ok || { printf 'Python %s: 未就绪\n' "$PYTHON_VERSION" >&2; missing=1; }
  playwright_ok || { printf 'Playwright %s: 未就绪（%s）\n' "$PLAYWRIGHT_VERSION" "$PW_DIR" >&2; missing=1; }
  [ -f "$TC/env.sh" ] || { printf '工具链环境: %s 未生成\n' "$TC/env.sh" >&2; missing=1; }
  check_system_tools
  if [ "$missing" -ne 0 ]; then
    printf '项目工具链不完整；运行 bash scripts/setup-env.sh 准备。\n' >&2
    exit 1
  fi
  printf '项目工具链就绪: %s\n' "$TC" >&2
  exit 0
fi

if [ "$FULL" -eq 1 ]; then
  install_system_packages
fi

for c in curl tar gzip sha256sum uname mktemp; do
  if ! command -v "$c" >/dev/null 2>&1; then
    die "缺少系统命令: $c；运行 bash scripts/setup-env.sh --full 可 apt 安装系统依赖，或按 docs/deployment.md 第 1 节手动安装"
  fi
  if ! tool_usable "$c"; then
    die "系统命令存在但不可用: $c；不会覆盖现有安装，请按现有安装方式修复"
  fi
done

mkdir -p "$TC/bin" "$TC/downloads" "$TC/gopath/bin" "$TC/gocache" "$TC/npm-cache" \
  "$TC/uv-cache" "$TC/hf-cache" "$TC/pip-cache" "$TC/tmp" "$TC/python"
find "$TC/downloads" -maxdepth 1 -type f -name '*.part.*' -delete 2>/dev/null || true

download_file() {
  local url="$1" dest="$2" tmp="${2}.part.$$"
  rm -f "$tmp"
  if curl -fL --retry 3 --retry-delay 2 --connect-timeout 20 --max-time 1800 -o "$tmp" "$url"; then
    mv -f "$tmp" "$dest"
    return 0
  fi
  rm -f "$tmp"
  return 1
}

download_with_mirrors() {
  local dest="$1"
  shift
  local url
  for url in "$@"; do
    log "下载 $url"
    if download_file "$url" "$dest"; then
      return 0
    fi
    warn "下载失败，尝试下一个镜像: $url"
  done
  return 1
}

verify_sha256() {
  local file="$1" expected="$2" label="$3" actual
  actual="$(sha256sum "$file" | awk '{print $1}')"
  if [ "$actual" != "$expected" ]; then
    rm -f "$file"
    die "$label 校验失败（期望 $expected，实际 $actual）"
  fi
}

ensure_archive() {
  local archive="$1" expected="$2" label="$3"
  shift 3
  if [ -f "$archive" ]; then
    local actual
    actual="$(sha256sum "$archive" | awk '{print $1}')"
    if [ "$actual" = "$expected" ]; then
      log "复用已下载的 $label 归档: $archive"
      return 0
    fi
    rm -f "$archive"
  fi
  download_with_mirrors "$archive" "$@" || die "$label 下载失败；可用 FEEDSTOCK_*_MIRRORS 覆盖镜像"
  verify_sha256 "$archive" "$expected" "$label"
}

install_go() {
  if [ "$FORCE" -eq 0 ] && go_ok; then
    log "Go ${GO_VERSION} 已就绪"
    return 0
  fi
  log "安装 Go ${GO_VERSION}（linux/${GO_ARCH}）..."
  local archive="$TC/downloads/go${GO_VERSION}.linux-${GO_ARCH}.tar.gz"
  local -a bases urls
  read -r -a bases <<<"${FEEDSTOCK_GO_MIRRORS:-https://golang.google.cn/dl https://go.dev/dl}"
  urls=()
  local base
  for base in "${bases[@]}"; do urls+=("${base%/}/go${GO_VERSION}.linux-${GO_ARCH}.tar.gz"); done
  ensure_archive "$archive" "$GO_SHA" "Go" "${urls[@]}"
  local tmp
  tmp="$(mktemp -d "$TC/.install-go.XXXXXX")"
  tar -xzf "$archive" -C "$tmp" || die "Go 解压失败"
  [ -d "$tmp/go" ] || die "Go 归档缺少 go/ 目录"
  rm -rf "$TC/go"
  mv "$tmp/go" "$TC/go"
  rm -rf "$tmp" "$archive"
  go_ok || die "Go 安装后版本校验失败"
  ok "Go ${GO_VERSION} 就绪"
}

install_node() {
  if [ "$FORCE" -eq 0 ] && node_ok; then
    log "Node ${NODE_VERSION} 已就绪"
    return 0
  fi
  log "安装 Node ${NODE_VERSION}（linux-${NODE_ARCH}）..."
  local archive="$TC/downloads/node-v${NODE_VERSION}-linux-${NODE_ARCH}.tar.gz"
  local -a bases urls
  read -r -a bases <<<"${FEEDSTOCK_NODE_MIRRORS:-https://nodejs.org/dist https://npmmirror.com/mirrors/node https://mirrors.tuna.tsinghua.edu.cn/nodejs-release}"
  urls=()
  local base
  for base in "${bases[@]}"; do urls+=("${base%/}/v${NODE_VERSION}/node-v${NODE_VERSION}-linux-${NODE_ARCH}.tar.gz"); done
  ensure_archive "$archive" "$NODE_SHA" "Node" "${urls[@]}"
  local tmp top
  tmp="$(mktemp -d "$TC/.install-node.XXXXXX")"
  tar -xzf "$archive" -C "$tmp" || die "Node 解压失败"
  top="$tmp/node-v${NODE_VERSION}-linux-${NODE_ARCH}"
  [ -d "$top" ] || die "Node 归档目录不符合预期"
  rm -rf "$TC/node"
  mv "$top" "$TC/node"
  rm -rf "$tmp" "$archive"
  node_ok || die "Node 安装后版本校验失败"
  ok "Node ${NODE_VERSION} 就绪"
}

install_uv() {
  if [ "$FORCE" -eq 0 ] && uv_ok; then
    log "uv ${UV_VERSION} 已就绪"
    return 0
  fi
  log "安装 uv ${UV_VERSION}（${UV_ARCH}）..."
  local archive="$TC/downloads/uv-${UV_ARCH}-unknown-linux-gnu.tar.gz"
  local base="${FEEDSTOCK_UV_MIRRORS:-https://github.com/astral-sh/uv/releases/download/${UV_VERSION}}"
  ensure_archive "$archive" "$UV_SHA" "uv" "${base%/}/uv-${UV_ARCH}-unknown-linux-gnu.tar.gz"
  local tmp top
  tmp="$(mktemp -d "$TC/.install-uv.XXXXXX")"
  tar -xzf "$archive" -C "$tmp" || die "uv 解压失败"
  top="$tmp/uv-${UV_ARCH}-unknown-linux-gnu"
  [ -f "$top/uv" ] || die "uv 归档缺少 uv 可执行文件"
  install -m 0755 "$top/uv" "$TC/bin/uv"
  if [ -f "$top/uvx" ]; then install -m 0755 "$top/uvx" "$TC/bin/uvx"; fi
  rm -rf "$tmp" "$archive"
  uv_ok || die "uv 安装后版本校验失败"
  ok "uv ${UV_VERSION} 就绪"
}

install_python() {
  if [ "$FORCE" -eq 0 ] && python_ok; then
    log "Python ${PYTHON_VERSION} 已就绪"
    return 0
  fi
  log "安装 Python ${PYTHON_VERSION}（uv 管理，写入 ${TC}/python）..."
  local args=("python" "install" "$PYTHON_VERSION")
  if [ "$FORCE" -eq 1 ]; then args+=("--reinstall"); fi
  PATH="$TC/bin:$PATH" \
  UV_PYTHON_INSTALL_DIR="$TC/python" \
  UV_PYTHON_BIN_DIR="$TC/bin" \
  UV_CACHE_DIR="$TC/uv-cache" \
  UV_PYTHON_PREFERENCE="only-managed" \
    "$TC/bin/uv" "${args[@]}" || die "Python 下载/安装失败；请检查网络或设置 UV_PYTHON_INSTALL_MIRROR"
  python_ok || die "Python 安装后校验失败"
  ok "Python ${PYTHON_VERSION} 就绪"
}

install_playwright() {
  if [ "$FORCE" -eq 0 ] && playwright_ok; then
    log "Playwright ${PLAYWRIGHT_VERSION} 已就绪"
    return 0
  fi
  log "安装 Playwright @playwright/test ${PLAYWRIGHT_VERSION}（写入 ${PW_DIR}）..."
  mkdir -p "$PW_DIR"
  if ! PATH="$TC/node/bin:$TC/bin:$PATH" \
    npm_config_cache="$TC/npm-cache" \
    PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 \
    "$TC/node/bin/npm" install --prefix "$PW_DIR" --no-save --no-audit --no-fund \
      "@playwright/test@${PLAYWRIGHT_VERSION}" >/dev/null 2>&1; then
    die "Playwright 安装失败；请检查网络或 npm registry 配置（目标目录 $PW_DIR）"
  fi
  playwright_ok || die "Playwright 安装后版本校验失败"
  ok "Playwright ${PLAYWRIGHT_VERSION} 就绪"
}

install_go
install_node
install_uv
install_python
install_playwright

cat > "$TC/env.sh" <<'ENV'
# 由 scripts/setup-env.sh 生成；请勿手工修改。
# 项目工具链与缓存全部位于仓库 tmp/.toolchain（已 gitignore）；可被整体删除后重建。
export FEEDSTOCK_TOOLCHAIN_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
export TC="$FEEDSTOCK_TOOLCHAIN_DIR"
export PATH="$TC/go/bin:$TC/node/bin:$TC/bin:$TC/gopath/bin:$PATH"
export GOPATH="$TC/gopath"
export GOMODCACHE="$TC/gopath/pkg/mod"
export GOCACHE="$TC/gocache"
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
export GOSUMDB="${GOSUMDB:-off}"
export GOTOOLCHAIN="${GOTOOLCHAIN:-local}"
export npm_config_cache="$TC/npm-cache"
export UV_CACHE_DIR="$TC/uv-cache"
export UV_PYTHON_INSTALL_DIR="$TC/python"
export UV_PYTHON_BIN_DIR="$TC/bin"
export UV_PYTHON_PREFERENCE="${UV_PYTHON_PREFERENCE:-only-managed}"
export HF_HOME="$TC/hf-cache"
export HF_ENDPOINT="${HF_ENDPOINT:-https://hf-mirror.com}"
export PIP_CACHE_DIR="$TC/pip-cache"
export TMPDIR="$TC/tmp"
ENV
cat >> "$TC/env.sh" <<ENV
export UV_PYTHON="\${UV_PYTHON:-${PYTHON_VERSION}}"
ENV
chmod 0644 "$TC/env.sh"

# 让摘要中的 npm 等入口使用本次生成的 PATH。
# shellcheck disable=SC1090
source "$TC/env.sh"

if [ "$QUIET" -eq 0 ]; then
  log "项目工具链就绪: $TC（项目工具: ${PROJECT_TOOLS[*]}；Web E2E: Playwright → ${PW_DIR}）"
  printf '  Go      %s\n' "$("$TC/go/bin/go" version | awk '{print $3}')" >&2
  printf '  Node    %s\n' "$("$TC/node/bin/node" -v)" >&2
  printf '  npm     %s\n' "$("$TC/node/bin/npm" -v)" >&2
  printf '  uv      %s\n' "$("$TC/bin/uv" --version | awk '{print $2}')" >&2
  printf '  Python  %s\n' "$("$TC/bin/python${PYTHON_VERSION}" --version 2>&1 || true)" >&2
  printf '  Playwright @playwright/test %s → %s\n' "$PLAYWRIGHT_VERSION" "$PW_DIR" >&2
  printf '  环境    %s\n' "$TC/env.sh" >&2
  check_system_tools
fi

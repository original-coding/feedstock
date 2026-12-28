#!/usr/bin/env bash
# 构建连接器自包含安装包（Linux tar.gz + Windows zip，可按平台单独构建）并验证。
#
# 用法：
#   bash scripts/package-connector.sh [--platform <all|linux|windows>] [--rebuild] [--smoke] [--no-build]
#
#   （默认）    构建 dist、下载并校验官方 Node LTS 运行时、打包目标平台、运行 verify-package；随后复制到
#               tmp/connector-package/。默认 all（Linux + Windows）；linux/windows 只构建并验证一个平台。
#   --platform  目标平台：all（默认）、linux 或 windows。单平台构建不会要求另一个平台的产物。
#   --rebuild   忽略已有兼容产物，强制重新构建所选平台。
#   --smoke     额外用解压后的 Linux 包启动连接器并对既有 `研发知识库` 执行一次真实接入（需已完成
#               scripts/e2e-backend.sh / scripts/e2e.sh 且栈健康；会临时占用 9443 并在结束时停止；需要 Linux 包）。
#   --no-build  跳过 npm 构建/打包，复用 src/connector/dist-package/ 已有产物（仅检查目标平台），
#               并重新运行 verify-package。
#   默认行为（未指定 --smoke/--no-build/--rebuild）：若 tmp/connector-package/ 中已有与当前项目状态
#               （HEAD 与相关文件）一致的目标平台产物和 package-info，则跳过构建、校验与冒烟；用 --rebuild 强制重建。
#
# 运行时默认 Node v22.22.2（FEEDSTOCK_NODE_VERSION 可覆盖）；下载校验官方 SHASUMS256.txt 并缓存到
# src/connector/tmp/node-runtime-cache/；FEEDSTOCK_NODE_MIRROR / NODE_DIST_MIRROR 可指定镜像源。
# 网络不可用且缓存不完整时构建非零失败；单平台构建不会下载或要求另一个平台运行时。
# 不打印 PAT/凭据/密码；产物在 tmp/connector-package/（gitignore）。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib.sh
source "$SCRIPT_DIR/lib.sh"

SMOKE=0
BUILD=1
REBUILD=0
TARGET_PLATFORM="all"
OUT_DIR="$ROOT/tmp/connector-package"
CONNECTOR_VERSION="$(node -e 'const p=require(process.argv[1]); process.stdout.write(p.version || "")' "$ROOT/src/connector/package.json" 2>/dev/null || true)"
CONNECTOR_COMMIT="$(git -C "$ROOT" rev-parse HEAD 2>/dev/null || true)"
CONNECTOR_COMMIT_SHORT="$(git -C "$ROOT" rev-parse --short=9 HEAD 2>/dev/null || true)"
if [ -n "$CONNECTOR_COMMIT_SHORT" ]; then
  CONNECTOR_RELEASE_VERSION="${CONNECTOR_VERSION}-${CONNECTOR_COMMIT_SHORT}"
else
  CONNECTOR_RELEASE_VERSION="${CONNECTOR_VERSION}"
fi
PROJECT_VERSION="$(tr -d '\r\n' < "$ROOT/VERSION" 2>/dev/null || true)"
STATE_FILE="$E2E_DIR/e2e-state.json"
SMOKE_LOG="$OUT_DIR/smoke-connector.log"
SMOKE_PID=""

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --platform) TARGET_PLATFORM="${2:?--platform 需要参数}"; shift 2 ;;
    --platform=*) TARGET_PLATFORM="${1#--platform=}"; shift ;;
    --rebuild) REBUILD=1; shift ;;
    --smoke) SMOKE=1; shift ;;
    --no-build) BUILD=0; shift ;;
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
if [ "$REBUILD" -eq 1 ] && [ "$BUILD" -eq 0 ]; then
  die "--rebuild 与 --no-build 不能同时使用"
fi

require_cmd node npm sha256sum git
if [ "$WANT_LINUX" -eq 1 ]; then require_cmd tar; fi
if [ "$WANT_WINDOWS" -eq 1 ]; then require_cmd python3; fi
if [ "$SMOKE" -eq 1 ]; then require_cmd python3; fi
PLATFORM="$(uname -s | tr '[:upper:]' '[:lower:]')-$(uname -m)"
FINAL_TAR="$OUT_DIR/feedstock-connector-${CONNECTOR_RELEASE_VERSION}-${PLATFORM}.tar.gz"
FINAL_ZIP="$OUT_DIR/feedstock-connector-${CONNECTOR_RELEASE_VERSION}-windows-x64.zip"

# 决定连接器包内容/构建逻辑的路径：任一路径相对包内 BUILD-INFO 的 commit 或当前工作树有变化，
# 都视为旧包，需要重新构建。与 scripts/e2e-installers.sh 的检查保持同源，并补充 agent 工具输入。
CONNECTOR_PKG_PATHS=(
  src/connector
  scripts/install-connector.sh
  scripts/install-connector-standalone.sh
  scripts/connector-control.sh
  scripts/connector-cli.sh
  scripts/connector-cli-install.sh
  scripts/connector-ca-trust.sh
  scripts/package-connector.sh
  scripts/build-agent-cli.sh
  src/internal/agentcli
  src/cmd/feedstock-connector-download
  src/cmd/feedstock-connector-ingest
  go.mod
  go.sum
  docs/connector.md
  docs/connector-setup.md
  docs/connector-container.md
  docs/mcp.md
)

connector_package_commit() {
  local archive="$1" member json=""
  case "$archive" in
    *.tar.gz)
      member="$(tar -tzf "$archive" 2>/dev/null | grep -m1 '/BUILD-INFO.json$' || true)"
      [ -n "$member" ] || return 1
      json="$(tar -xOzf "$archive" "$member" 2>/dev/null || true)"
      ;;
    *.zip)
      json="$(python3 - "$archive" <<'PY'
import sys, zipfile
try:
    with zipfile.ZipFile(sys.argv[1]) as zf:
        for name in zf.namelist():
            if name.endswith('/BUILD-INFO.json'):
                sys.stdout.buffer.write(zf.read(name))
                break
except Exception:
    pass
PY
      )" || return 1
      ;;
    *) return 1 ;;
  esac
  [ -n "$json" ] || return 1
  printf '%s' "$json" | node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>{try{const j=JSON.parse(s);if(j.commit)process.stdout.write(String(j.commit));}catch{}})'
}

connector_package_compatible() {
  local archive="$1" commit
  commit="$(connector_package_commit "$archive")" || return 1
  [ -n "$commit" ] || return 1
  git -C "$ROOT" cat-file -e "${commit}^{commit}" 2>/dev/null || return 1
  git -C "$ROOT" diff --quiet "$commit" HEAD -- "${CONNECTOR_PKG_PATHS[@]}" 2>/dev/null || return 1
  [ -z "$(git -C "$ROOT" status --porcelain -- "${CONNECTOR_PKG_PATHS[@]}" 2>/dev/null || true)" ] || return 1
  return 0
}

connector_package_info_ready() {
  [ -f "$OUT_DIR/package-info.txt" ] || return 1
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

cleanup() {
  if [ -n "$SMOKE_PID" ] && kill -0 "$SMOKE_PID" 2>/dev/null; then
    kill "$SMOKE_PID" 2>/dev/null || true
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      kill -0 "$SMOKE_PID" 2>/dev/null || break
      sleep 0.3
    done
    kill -0 "$SMOKE_PID" 2>/dev/null && kill -9 "$SMOKE_PID" 2>/dev/null || true
  fi
}
trap cleanup EXIT

mkdir -p "$OUT_DIR"

# 已有与当前项目状态一致的构建时直接跳过，避免重复构建；--rebuild 可强制重建。
if [ "$BUILD" -eq 1 ] && [ "$REBUILD" -eq 0 ] && [ "$SMOKE" -eq 0 ]; then
  if connector_packages_reusable; then
    log "已有与当前项目状态一致的目标平台连接器包，跳过构建与校验（目标: ${TARGET_PLATFORM}）"
    if [ "$WANT_LINUX" -eq 1 ]; then printf '  Linux:   %s\n' "$FINAL_TAR" >&2; fi
    if [ "$WANT_WINDOWS" -eq 1 ]; then printf '  Windows: %s\n' "$FINAL_ZIP" >&2; fi
    printf '  package-info: %s\n' "$OUT_DIR/package-info.txt" >&2
    exit 0
  fi
fi

# ---------------------------------------------------------------------------
# 1. 构建/打包（src/connector 的 npm run package：build + 两个平台打包 + verify-package）
# ---------------------------------------------------------------------------
if [ "$BUILD" -eq 1 ]; then
  [ -d "$ROOT/src/connector" ] || die "缺少 src/connector"
  reg="${NPM_REGISTRY:-$(env_get NPM_REGISTRY)}"
  fb="${NPM_REGISTRY_FALLBACK:-$(env_get NPM_REGISTRY_FALLBACK)}"
  reg="${reg:-https://registry.npmjs.org}"
  fb="${fb:-https://registry.npmmirror.com}"

  log "构建并打包连接器（目标: ${TARGET_PLATFORM}；内置官方 Node LTS 运行时）..."
  (
    cd "$ROOT/src/connector"
    if [ ! -d node_modules ]; then
      if [ -f package-lock.json ]; then
        npm ci --no-audit --no-fund --registry="$reg" || npm ci --no-audit --no-fund --registry="$fb"
      else
        npm install --no-audit --no-fund --registry="$reg" || npm install --no-audit --no-fund --registry="$fb"
      fi
    fi
    node -e 'const p=require("./package.json"); process.exit(p.scripts && p.scripts.package ? 0 : 1)' \
      || die "src/connector/package.json 缺少 package 脚本，无法构建连接器包"
    npm run build
    node scripts/package.mjs --platform "$TARGET_PLATFORM"
  ) || die "连接器打包/校验失败（目标: ${TARGET_PLATFORM}；网络不可用或镜像不可达时会明确报错）"
fi

# 收集目标平台产物（dist-package 下最新匹配项）；未选择的平台不要求存在。
CONNECTOR_TAR=""
CONNECTOR_ZIP=""
if [ "$WANT_LINUX" -eq 1 ]; then
  CONNECTOR_TAR="$(find "$ROOT/src/connector/dist-package" -maxdepth 3 -type f -name 'feedstock-connector-*-linux-x64.tar.gz' 2>/dev/null | sort | tail -n1 || true)"
  [ -n "$CONNECTOR_TAR" ] && [ -s "$CONNECTOR_TAR" ] || die "未找到 Linux 连接器包（dist-package/feedstock-connector-*-linux-x64.tar.gz）"
fi
if [ "$WANT_WINDOWS" -eq 1 ]; then
  CONNECTOR_ZIP="$(find "$ROOT/src/connector/dist-package" -maxdepth 3 -type f -name 'feedstock-connector-*-windows-x64.zip' 2>/dev/null | sort | tail -n1 || true)"
  [ -n "$CONNECTOR_ZIP" ] && [ -s "$CONNECTOR_ZIP" ] || die "未找到 Windows 连接器包（dist-package/feedstock-connector-*-windows-x64.zip）"
fi

if [ "$BUILD" -eq 0 ]; then
  log "校验已有目标平台产物（scripts/verify-package.ts）..."
  VERIFY_ARGS=()
  [ "$WANT_LINUX" -eq 1 ] && VERIFY_ARGS+=("$CONNECTOR_TAR")
  [ "$WANT_WINDOWS" -eq 1 ] && VERIFY_ARGS+=("$CONNECTOR_ZIP")
  (cd "$ROOT/src/connector" && node --import tsx scripts/verify-package.ts "${VERIFY_ARGS[@]}") \
    || die "连接器包校验失败"
fi

if [ "$WANT_LINUX" -eq 1 ]; then
  cp -f "$CONNECTOR_TAR" "$FINAL_TAR"
  ok "使用 Linux 打包产物: $CONNECTOR_TAR → $FINAL_TAR"
fi
if [ "$WANT_WINDOWS" -eq 1 ]; then
  cp -f "$CONNECTOR_ZIP" "$FINAL_ZIP"
  ok "使用 Windows 打包产物: $CONNECTOR_ZIP → $FINAL_ZIP"
fi

SIZE=""
SHA=""
WIN_SIZE=""
WIN_SHA=""
if [ "$WANT_LINUX" -eq 1 ]; then
  [ -s "$FINAL_TAR" ] || die "Linux 连接器包生成失败"
  SIZE="$(stat -c %s "$FINAL_TAR" 2>/dev/null || wc -c <"$FINAL_TAR")"
  SHA="$(sha256sum "$FINAL_TAR" | awk '{print $1}')"
  ok "Linux 包: $FINAL_TAR（${SIZE} 字节，sha256=${SHA}）"
fi
if [ "$WANT_WINDOWS" -eq 1 ]; then
  [ -s "$FINAL_ZIP" ] || die "Windows 连接器包生成失败"
  WIN_SIZE="$(stat -c %s "$FINAL_ZIP" 2>/dev/null || wc -c <"$FINAL_ZIP")"
  WIN_SHA="$(sha256sum "$FINAL_ZIP" | awk '{print $1}')"
  ok "Windows 包: $FINAL_ZIP（${WIN_SIZE} 字节，sha256=${WIN_SHA}）"
fi

# ---------------------------------------------------------------------------
# 2. 解压 Linux 包并验证入口与包内容（仅 Linux 目标）
# ---------------------------------------------------------------------------
if [ "$WANT_LINUX" -eq 1 ]; then
UNPACK_DIR="$OUT_DIR/unpacked"
rm -rf "$UNPACK_DIR"
mkdir -p "$UNPACK_DIR"
tar -xzf "$FINAL_TAR" -C "$UNPACK_DIR"
TOP="$(find "$UNPACK_DIR" -mindepth 1 -maxdepth 1 -type d | head -n1 || true)"
[ -n "$TOP" ] || TOP="$UNPACK_DIR"

# 独立包顶层必须带安装器、实例控制入口与全局 CLI 模板（Linux 包；Windows 包不带）。
for f in install-connector.sh connector-control.sh connector-cli.sh connector-cli-install.sh connector-ca-trust.sh feedstock-connector-download feedstock-connector-ingest; do
  [ -f "$TOP/$f" ] || die "解压后的 Linux 包缺少顶层 $f"
done
[ -x "$TOP/feedstock-connector-download" ] && [ -x "$TOP/feedstock-connector-ingest" ] || die "解压后的 Linux 包 agent CLI 不可执行"
[ -x "$TOP/install-connector.sh" ] || die "解压后的 Linux 包 install-connector.sh 不可执行"
INSTALLER_HELP_OUT="$(bash "$TOP/install-connector.sh" --help 2>&1)" || die "包内 install-connector.sh --help 失败: ${INSTALLER_HELP_OUT:0:300}"
echo "$INSTALLER_HELP_OUT" | grep -q -- '--install-dir' || die "install-connector.sh --help 未列出 --install-dir"
echo "$INSTALLER_HELP_OUT" | grep -q -- '--cli-dir' || die "install-connector.sh --help 未列出 --cli-dir"
echo "$INSTALLER_HELP_OUT" | grep -q -- '--force-cli' || die "install-connector.sh --help 未列出 --force-cli"
echo "$INSTALLER_HELP_OUT" | grep -q -- '--mcp-port' || die "install-connector.sh --help 未列出 --mcp-port"
echo "$INSTALLER_HELP_OUT" | grep -q -- '--trust-system-ca' || die "install-connector.sh --help 未列出 --trust-system-ca"
echo "$INSTALLER_HELP_OUT" | grep -q -- '--no-trust-system-ca' || die "install-connector.sh --help 未列出 --no-trust-system-ca"
echo "$INSTALLER_HELP_OUT" | grep -q -- 'feedstock-connector' || die "install-connector.sh --help 未说明全局 CLI"
echo "$INSTALLER_HELP_OUT" | grep -q -- 'uninstall' || die "install-connector.sh --help 未说明卸载"
if echo "$INSTALLER_HELP_OUT" | grep -qE 'skills|技能'; then die "install-connector.sh --help 不应出现技能目录"; fi
ok "独立包顶层安装器/控制入口/全局 CLI 模板通过（install-connector.sh --help）"

WRAPPER="$(find "$UNPACK_DIR" -maxdepth 4 -type f -name 'feedstock-connector' | head -n1 || true)"
CLI_JS="$(find "$UNPACK_DIR" -maxdepth 4 -type f -path '*/dist/cli.js' | head -n1 || true)"
SERVER_JS="$(find "$UNPACK_DIR" -maxdepth 4 -type f -path '*/dist/server.js' | head -n1 || true)"
NODE_PKG="$(find "$UNPACK_DIR" -maxdepth 4 -type f -name 'node' -perm -u+x | head -n1 || true)"

run_cli() {
  if [ -n "$WRAPPER" ] && [ -x "$WRAPPER" ]; then
    "$WRAPPER" "$@"
  elif [ -n "$CLI_JS" ] && [ -n "$NODE_PKG" ]; then
    "$NODE_PKG" "$CLI_JS" "$@"
  elif [ -n "$CLI_JS" ]; then
    node "$CLI_JS" "$@"
  else
    return 127
  fi
}

[ -n "$WRAPPER" ] || [ -n "$CLI_JS" ] || die "解压后未找到连接器 CLI（feedstock-connector 或 dist/cli.js）"
HELP_OUT="$(run_cli --help 2>&1)" || die "解压后的包 --help 失败: ${HELP_OUT:0:300}"
for word in setup serve ingest; do
  echo "$HELP_OUT" | grep -qiw "$word" || die "连接器包 --help 未列出 ${word} 命令"
done
VER_OUT="$(run_cli --version 2>&1)" || die "解压后的包 --version 失败: ${VER_OUT:0:200}"
[ -n "$VER_OUT" ] || die "连接器 --version 输出为空"
SETUP_HELP_OUT="$(run_cli setup --help 2>&1)" || die "解压后的包 setup --help 失败: ${SETUP_HELP_OUT:0:300}"
echo "$SETUP_HELP_OUT" | grep -q -- '--non-interactive' || die "setup --help 未列出 --non-interactive"
echo "$SETUP_HELP_OUT" | grep -q -- '--ca-fingerprint' || die "setup --help 未列出 --ca-fingerprint"
echo "$SETUP_HELP_OUT" | grep -q -- 'serve --config' || die "setup --help 未给出启动命令"
SERVE_HELP_OUT="$(run_cli serve --help 2>&1)" || die "解压后的包 serve --help 失败: ${SERVE_HELP_OUT:0:300}"
echo "$SERVE_HELP_OUT" | grep -q -- 'serve --config' || die "serve --help 未显示 serve 用法"
INGEST_HELP_OUT="$(run_cli ingest --help 2>&1)" || die "解压后的包 ingest --help 失败: ${INGEST_HELP_OUT:0:300}"
echo "$INGEST_HELP_OUT" | grep -q -- '--pat-file' || die "ingest --help 未列出 --pat-file"
ok "解压后入口通过（--help 列出 setup/serve/ingest；--version；setup/serve/ingest --help）"

# 包内容快速核对（verify-package 已做完整检查；这里防止复制错产物）。
TAR_LIST="$(tar -tzf "$FINAL_TAR")"
if printf '%s\n' "$TAR_LIST" | grep -E '(^|/)(node_modules|test|tests|secrets|src|skills)(/|$)|\.test\.[a-z]+$' >/dev/null; then
  die "Linux 包包含禁止内容（测试/依赖/秘密/源码/SKILL）"
fi
fi

# Windows 包结构检查（仅 Windows 目标）。
if [ "$WANT_WINDOWS" -eq 1 ]; then
WIN_STRUCTURE="$(python3 - "$FINAL_ZIP" <<'PY'
import sys, zipfile
path = sys.argv[1]
required = [
    'feedstock-connector.cmd',
    'feedstock-connector.ps1',
    'connector.cmd',
    'connector.ps1',
    'feedstock-connector-cli.cmd',
    'feedstock-connector-cli.ps1',
    'feedstock-connector-download.exe',
    'feedstock-connector-ingest.exe',
    'bin/feedstock-connector.cjs',
    'runtime/node.exe',
    'runtime/LICENSE',
    'dist/server.js',
    'dist/cli.js',
    'config.example.json',
    'README.md',
    'docs/connector.md',
    'docs/connector-setup.md',
    'BUILD-INFO.json',
]
with zipfile.ZipFile(path) as zf:
    bad = zf.testzip()
    if bad:
        raise SystemExit(f'corrupt zip member: {bad}')
    names = set(zf.namelist())
    tops = {name.split('/')[0] for name in names}
    if len(tops) != 1:
        raise SystemExit(f'unexpected zip top-level entries: {sorted(tops)}')
    root = next(iter(tops))
    missing = [f'{root}/{item}' for item in required if f'{root}/{item}' not in names]
    if missing:
        raise SystemExit(f'missing Windows package entries: {missing}')
    forbidden = [
        name for name in names
        if any(seg in {'node_modules', 'test', 'tests', 'secrets', 'src', 'skills'} for seg in name.split('/'))
        or name.endswith('.test.js')
    ]
    if forbidden:
        raise SystemExit(f'forbidden Windows package entries: {forbidden[:5]}')
print(f'ok entries={len(names)} root={root}')
PY
)" || die "Windows 包结构检查失败: ${WIN_STRUCTURE:0:300}"
ok "Windows 包结构检查通过（${WIN_STRUCTURE}）"
fi

# 记录验证摘要（不含秘密）。
if [ "$WANT_LINUX" -eq 1 ] && [ -n "${VER_OUT:-}" ]; then
  PACKAGE_INFO_VERSION="$(printf '%s\n' "$VER_OUT" | head -n1)"
else
  PACKAGE_INFO_VERSION="feedstock-connector ${CONNECTOR_RELEASE_VERSION}"
fi
{
  echo "platform_selection: ${TARGET_PLATFORM}"
  echo "app_version: ${CONNECTOR_VERSION}"
  echo "release_version: ${CONNECTOR_RELEASE_VERSION}"
  echo "project_version: ${PROJECT_VERSION}"
  echo "commit: ${CONNECTOR_COMMIT}"
  if [ "$WANT_LINUX" -eq 1 ]; then
    echo "tar: $FINAL_TAR"
    echo "platform: ${PLATFORM}"
    echo "size_bytes: ${SIZE}"
    echo "sha256: ${SHA}"
    echo "root: $TOP"
    echo "wrapper: $WRAPPER"
    echo "cli_js: $CLI_JS"
    echo "server_js: $SERVER_JS"
    echo "help_ok: true"
    echo "installer_help_ok: true"
    echo "setup_help_ok: true"
    echo "serve_help_ok: true"
  fi
  if [ "$WANT_WINDOWS" -eq 1 ]; then
    echo "windows_zip: $FINAL_ZIP"
    echo "windows_platform: windows-x64"
    echo "windows_size_bytes: ${WIN_SIZE}"
    echo "windows_sha256: ${WIN_SHA}"
    echo "windows_structure_ok: true"
  fi
  echo "version: ${PACKAGE_INFO_VERSION}"
} >"$OUT_DIR/package-info.txt"

# ---------------------------------------------------------------------------
# 3. 可选冒烟：用解压后的包启动连接器并做一次真实接入
# ---------------------------------------------------------------------------
if [ "$SMOKE" -eq 1 ]; then
  [ -f "$STATE_FILE" ] || die "缺少 $STATE_FILE；请先运行 scripts/e2e-backend.sh 或 scripts/e2e.sh"
  [ -f "$E2E_DIR/connector.json" ] || die "缺少 $E2E_DIR/connector.json"
  wait_center_health 5 || die "中心未健康；请先启动栈"
  [ -n "$SERVER_JS" ] || die "解压包中未找到 dist/server.js，无法启动连接器"

  log "停止可能正在运行的 E2E 连接器（冒烟需占用 9443）..."
  stop_e2e_connector

  CA="$CERT_DIR/ca.crt"
  CONNECTOR_ID="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["connector_id"])' "$E2E_DIR/connector.json")"

  # 临时 PAT（仅用于冒烟；不打印、不写 state）。
  ALICE_PAT="$(python3 "$ROOT/tests/e2e/mint_pat.py" --state "$STATE_FILE" --user alice --name "package-smoke-alice")" || die "签发 alice 临时 PAT 失败"
  ADMIN_PAT="$(python3 "$ROOT/tests/e2e/mint_pat.py" --state "$STATE_FILE" --user admin --name "package-smoke-admin")" || die "签发 admin 临时 PAT 失败"

  # 冒烟配置：沿用 E2E 连接器身份/证书/端口，改用独立存储目录。
  SMOKE_STORAGE="$OUT_DIR/storage"
  rm -rf "$SMOKE_STORAGE"
  SMOKE_CFG="$OUT_DIR/connector-smoke.json"
  python3 - "$E2E_DIR/connector.json" "$SMOKE_CFG" "$SMOKE_STORAGE" <<'PY'
import json, os, socket, sys
src, dst, storage = sys.argv[1], sys.argv[2], sys.argv[3]
with open(src, "r", encoding="utf-8") as f:
    cfg = json.load(f)
cfg["storage_dir"] = storage
if not isinstance(cfg.get("mcp_listen_port"), int) or cfg.get("mcp_listen_port") == cfg.get("listen_port"):
    # 冒烟栈的默认端口可能被其他本机服务占用（如 embedding），为 MCP 选一个空闲回环端口。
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

  : >"$SMOKE_LOG"
  log "启动解压后的连接器（独立存储）..."
  if [ -n "$WRAPPER" ]; then
    "$WRAPPER" serve --config "$SMOKE_CFG" >>"$SMOKE_LOG" 2>&1 &
    SMOKE_PID=$!
  else
    "$NODE_PKG" "$SERVER_JS" --config "$SMOKE_CFG" >>"$SMOKE_LOG" 2>&1 &
    SMOKE_PID=$!
  fi
  # 等本地 9443 可 TLS 连接。
  up=0
  for _ in $(seq 1 40); do
    if ! kill -0 "$SMOKE_PID" 2>/dev/null; then break; fi
    if curl -sS --max-time 2 --cacert "$CA" -o /dev/null "https://localhost:9443/" 2>/dev/null; then up=1; break; fi
    sleep 0.5
  done
  if [ "$up" -ne 1 ]; then
    warn "连接器启动日志末尾: $(tail -n 5 "$SMOKE_LOG" 2>/dev/null | tr '\n' ' ' | cut -c1-300)"
    die "解压后的连接器未在 20s 内监听 9443"
  fi

  # 等中心显示 online（用 admin PAT，经环境变量传递，不进命令行）。
  online=0
  for _ in $(seq 1 40); do
    if ADMIN_PAT="$ADMIN_PAT" CONNECTOR_ID="$CONNECTOR_ID" python3 - "$ROOT" <<'PY'
import json, os, ssl, sys, urllib.request
root = sys.argv[1]
ca = os.path.join(root, "tmp", "certs", "ca.crt")
port = "8443"
envf = os.path.join(root, "tmp", "compose.env")
for line in open(envf, encoding="utf-8"):
    if line.startswith("CENTER_PORT="):
        port = line.strip().split("=", 1)[1]
url = f"https://localhost:{port}/api/v1/connectors/detail?connector_id={os.environ['CONNECTOR_ID']}"
req = urllib.request.Request(url, data=b"", method="POST", headers={"Authorization": "Bearer " + os.environ["ADMIN_PAT"], "Accept": "application/json"})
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

  # 构造 `研发知识库` 的接入请求（与 E2E 当前快照一致 → 期望 unchanged；不改变中心状态）。
  SMOKE_REQ="$OUT_DIR/smoke-request.json"
  python3 - "$ROOT" "$SMOKE_REQ" <<'PY'
import hashlib, json, os, sys
root, out = sys.argv[1], sys.argv[2]
e2e = os.path.join(root, "tmp", "e2e")
base = os.path.join(e2e, "input", "research")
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
    h = hashlib.sha256(open(lp, "rb").read()).hexdigest()
    files.append({"path": path, "local_disk_path": lp, "summary": summary, "content_hash": h, "classification": cls})
req = {
    "schema_version": "1",
    "project": {"name": "研发知识库", "summary": "研发团队编码规范、评审流程与发布检查", "tags": ["研发", "规范"]},
    "files": files,
}
with open(out, "w", encoding="utf-8") as f:
    json.dump(req, f, ensure_ascii=False, indent=2)
PY

  log "用解压后的 CLI 提交一次接入（研发知识库，期望 unchanged）..."
  set +e
  ING_OUT="$(FEEDSTOCK_PAT="$ALICE_PAT" run_cli ingest --config "$SMOKE_CFG" --request "$SMOKE_REQ" 2>&1)"
  ING_RC=$?
  set -e
  [ "$ING_RC" -eq 0 ] || { warn "打包 CLI 接入失败（rc=${ING_RC}）: $(echo "$ING_OUT" | head -c 300)"; die "连接器包冒烟接入失败"; }
  echo "$ING_OUT" | grep -q '"status"' || die "打包 CLI 接入输出缺少 status"
  echo "$ING_OUT" | grep -q '"unchanged"' || die "打包 CLI 接入应返回 unchanged（说明请求与当前快照不一致或状态被修改）: $(echo "$ING_OUT" | head -c 300)"
  ok "解压后的 CLI 接入成功（status=unchanged，中心快照未变化）"

  # 停止冒烟连接器并释放端口。
  kill "$SMOKE_PID" 2>/dev/null || true
  for _ in 1 2 3 4 5 6 7 8 9 10; do kill -0 "$SMOKE_PID" 2>/dev/null || break; sleep 0.3; done
  kill -0 "$SMOKE_PID" 2>/dev/null && kill -9 "$SMOKE_PID" 2>/dev/null || true
  SMOKE_PID=""
  sleep 0.5

  {
    echo "smoke: ok"
    echo "connector_online: true"
    echo "cli_ingest_status: unchanged"
    echo "smoke_storage: $SMOKE_STORAGE"
    echo "smoke_log: $SMOKE_LOG"
  } >>"$OUT_DIR/package-info.txt"
  ok "连接器包冒烟完成（启动/上线/接入/停止）"
fi

echo "package-connector: 完成；验证摘要见 $OUT_DIR/package-info.txt"

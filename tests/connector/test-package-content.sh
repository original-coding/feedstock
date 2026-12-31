#!/usr/bin/env bash
# 已构建连接器包的内容门禁：两二进制（feedstock-connector、feedstock-connector-agent）/ELF/PE、
# RELEASE-INFO、SHA256SUMS、禁止项、清单、文件数与体积。
#
# 对 tmp/connector-package/（Linux 独立包 8 文件与 Windows zip 19 文件）与
# tmp/connector-container-package/（容器离线包 11 文件）中已存在的包执行
# scripts/check-connector-package.py，并解压后执行 `sha256sum -c SHA256SUMS`、
# 入口/版本/帮助与（容器）文件清单精确校验。
# 可用环境变量覆盖归档：CONNECTOR_PKG_TAR / CONNECTOR_PKG_ZIP / CONNECTOR_CONTAINER_TAR。
# 至少需要一个已构建包；缺失的包类型给出提示并跳过（由打包脚本/部署验证覆盖其构建）。
#
# 用法：bash tests/connector/test-package-content.sh
set -u -o pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd -P)"
PASS=0
FAIL=0
WORK="$(mktemp -d "${TMPDIR:-/tmp}/feedstock-connector-package-content.XXXXXX")" || exit 1
cleanup() { if [ -n "${WORK:-}" ] && [ -d "$WORK" ]; then rm -rf "$WORK"; fi; }
trap cleanup EXIT

ok() { PASS=$((PASS + 1)); printf '  ok  %s\n' "$*"; }
fail() { FAIL=$((FAIL + 1)); printf 'FAIL  %s\n' "$*" >&2; }
section() { printf '\n== %s ==\n' "$*"; }

find_archive() { # info-file key
  local info="$1" key="$2"
  [ -f "$info" ] || return 1
  local value
  value="$(sed -n "s/^${key}: //p" "$info" | head -n1)"
  [ -n "$value" ] && [ -f "$value" ] || return 1
  printf '%s' "$value"
}

LINUX_TAR="${CONNECTOR_PKG_TAR:-}"
if [ -z "$LINUX_TAR" ]; then
  LINUX_TAR="$(find_archive "$ROOT/tmp/connector-package/package-info.txt" tar || true)"
fi
WIN_ZIP="${CONNECTOR_PKG_ZIP:-}"
if [ -z "$WIN_ZIP" ]; then
  WIN_ZIP="$(find_archive "$ROOT/tmp/connector-package/package-info.txt" windows_zip || true)"
fi
CONTAINER_TAR="${CONNECTOR_CONTAINER_TAR:-}"
if [ -z "$CONTAINER_TAR" ]; then
  CONTAINER_TAR="$(find_archive "$ROOT/tmp/connector-container-package/package-info.txt" package || true)"
fi

TESTED=0
BINARIES=(feedstock-connector feedstock-connector-agent)
LINUX_EXPECTED=(
  install-connector.sh connector.sh
  feedstock-connector feedstock-connector-agent
  config.example.json README.md RELEASE-INFO SHA256SUMS
)
WINDOWS_EXPECTED=(
  install-connector-windows.cmd install-connector-windows.ps1
  uninstall-connector-windows.cmd uninstall-connector-windows.ps1
  feedstock-connector.cmd feedstock-connector.ps1
  connector.cmd connector.ps1
  feedstock-connector-cli.cmd feedstock-connector-cli.ps1
  feedstock-connector-tray.cmd feedstock-connector-tray.ps1
  feedstock-connector.ico
  bin/feedstock-connector.exe bin/feedstock-connector-agent.exe
  config.example.json README.md RELEASE-INFO SHA256SUMS
)
CONTAINER_EXPECTED=(
  install-connector.sh connector.sh
  feedstock-connector feedstock-connector-agent
  docker/connector-compose.yaml config.example.json README.md
  RELEASE-INFO SHA256SUMS images/manifest.env images/connector.tar
)

check_gate() { # archive platform label
  local archive="$1" platform="$2" label="$3" out
  out="$(python3 "$ROOT/scripts/check-connector-package.py" --archive "$archive" --platform "$platform" --require-binaries --require-sha256sums 2>&1)"
  local rc=$?
  if [ "$rc" -eq 0 ]; then
    ok "$label 内容门禁通过（$out）"
  else
    fail "$label 内容门禁失败"
    printf '%s\n' "$out" >&2
  fi
}

check_size() { # archive max-bytes label
  local archive="$1" max="$2" label="$3" size
  size="$(stat -c %s "$archive" 2>/dev/null || wc -c <"$archive")"
  if [ "$size" -le "$max" ]; then
    ok "$label 体积在阈值内（$size ≤ $max 字节）"
  else
    fail "$label 体积超阈值（$size > $max 字节）"
  fi
}

check_text_once() { # dir label
  local top="$1" label="$2"
  if ! grep -qF "feedstock-connector-agent" "$top/README.md"; then
    fail "$label README 未说明 feedstock-connector-agent"
  else
    ok "$label README 说明两二进制/agent CLI"
  fi
  if ! grep -qF "feedstock_get_ingest_guide" "$top/README.md" || ! grep -qF "feedstock_get_ingest_work_root" "$top/README.md"; then
    fail "$label README 未说明 MCP 接入指南/工作根工具"
  else
    ok "$label README 说明 MCP 接入指南/工作根工具"
  fi
  if grep -qE 'feedstock-connector-(download|ingest)' "$top/README.md"; then
    fail "$label README 仍引用旧 agent 工具"
  else
    ok "$label README 无旧 agent 工具引用"
  fi
}

# ---------------------------------------------------------------------------
section "Linux 独立包"
# ---------------------------------------------------------------------------
if [ -n "$LINUX_TAR" ] && [ -f "$LINUX_TAR" ]; then
  TESTED=$((TESTED + 1))
  printf '归档: %s\n' "$LINUX_TAR"
  check_gate "$LINUX_TAR" linux "Linux 独立包"
  check_size "$LINUX_TAR" $((72 * 1024 * 1024)) "Linux 独立包"
  UNPACK="$WORK/linux"; mkdir -p "$UNPACK"
  if tar -xzf "$LINUX_TAR" -C "$UNPACK"; then
    TOP="$(find "$UNPACK" -mindepth 1 -maxdepth 1 -type d | head -n1)"
    if [ -n "$TOP" ]; then
      ok "Linux 独立包顶层目录: $(basename "$TOP")"
      actual="$(cd "$TOP" && find . -type f -printf '%P\n' | LC_ALL=C sort)"
      expected="$(printf '%s\n' "${LINUX_EXPECTED[@]}" | LC_ALL=C sort)"
      if [ "$actual" = "$expected" ]; then ok "Linux 独立包文件集合精确为 8 文件（两二进制）"; else fail "Linux 独立包文件集合不符（期望 8 文件）"; diff <(printf '%s\n' "$expected") <(printf '%s\n' "$actual") >&2 || true; fi
      if ( cd "$TOP" && sha256sum -c SHA256SUMS >/dev/null 2>&1 ); then ok "Linux 独立包 sha256sum -c 通过"; else fail "Linux 独立包 sha256sum -c 失败"; fi
      for script in install-connector.sh connector.sh; do
        if bash -n "$TOP/$script" 2>/dev/null; then ok "$script 语法通过"; else fail "$script 语法错误"; fi
      done
      if bash "$TOP/install-connector.sh" --help >/dev/null 2>&1; then ok "包内 install-connector.sh --help 可用"; else fail "包内 install-connector.sh --help 失败"; fi
      rel="$(sed -n 's/^release_version=//p' "$TOP/RELEASE-INFO")"
      commit="$(sed -n 's/^commit=//p' "$TOP/RELEASE-INFO")"
      if [ -n "$rel" ] && [ "$rel" = "${rel%-*}-${commit:0:9}" ]; then ok "RELEASE-INFO release_version 与 commit 前缀一致"; else fail "RELEASE-INFO release_version 不一致"; fi
      for bin in "${BINARIES[@]}"; do
        if [ -x "$TOP/$bin" ]; then ok "$bin 可执行"; else fail "$bin 不可执行"; fi
        ver="$("$TOP/$bin" --version 2>/dev/null | head -n1 | tr -d '\r' || true)"
        if [ "$ver" = "$bin $rel" ]; then ok "$bin --version 输出发布版本"; else fail "$bin --version 期望 [$bin $rel]，实际 [$ver]"; fi
        if "$TOP/$bin" --help >/dev/null 2>&1; then ok "$bin --help 可用"; else fail "$bin --help 失败"; fi
      done
      check_text_once "$TOP" "Linux 独立包"
      # 禁止项二次断言（门禁已覆盖，保留直观兜底）。
      if tar -tzf "$LINUX_TAR" | grep -qE '/(node|node\.exe|dist/|runtime/|src/|tests?/|docs/|node_modules/|BUILD-INFO\.json|connector-control\.sh|connector-cli\.sh|connector-cli-install\.sh|connector-ca-trust\.sh|skills/|feedstock-connector-download|feedstock-connector-ingest|\.js$|\.ts$|\.cjs$|\.mjs$)'; then
        fail "Linux 独立包包含禁止项或旧二进制"
      else
        ok "Linux 独立包无 Node/源码/测试/实现文档/旧 helper/skills/旧二进制"
      fi
    else
      fail "Linux 独立包缺少顶层目录"
    fi
  else
    fail "Linux 独立包解压失败"
  fi
else
  printf '跳过：未找到 Linux 独立包（先运行 scripts/package-connector.sh）\n'
fi

# ---------------------------------------------------------------------------
section "Windows 包"
# ---------------------------------------------------------------------------
if [ -n "$WIN_ZIP" ] && [ -f "$WIN_ZIP" ]; then
  TESTED=$((TESTED + 1))
  printf '归档: %s\n' "$WIN_ZIP"
  check_gate "$WIN_ZIP" windows "Windows 包"
  check_size "$WIN_ZIP" $((72 * 1024 * 1024)) "Windows 包"
  python3 - "$WIN_ZIP" <<'PY' && ok "Windows zip 顶层/19 文件/两 exe/编码/SHA256SUMS 校验通过" || fail "Windows zip 结构校验失败"
import hashlib, sys, zipfile
path = sys.argv[1]
want = {
    'install-connector-windows.cmd', 'install-connector-windows.ps1',
    'uninstall-connector-windows.cmd', 'uninstall-connector-windows.ps1',
    'feedstock-connector.cmd', 'feedstock-connector.ps1',
    'connector.cmd', 'connector.ps1',
    'feedstock-connector-cli.cmd', 'feedstock-connector-cli.ps1',
    'feedstock-connector-tray.cmd', 'feedstock-connector-tray.ps1',
    'feedstock-connector.ico',
    'bin/feedstock-connector.exe', 'bin/feedstock-connector-agent.exe',
    'config.example.json', 'README.md', 'RELEASE-INFO', 'SHA256SUMS',
}
assert len(want) == 19, len(want)
zf = zipfile.ZipFile(path)
names = zf.namelist()
tops = {n.split('/', 1)[0] for n in names}
if len(tops) != 1:
    print('multiple top dirs:', tops, file=sys.stderr); sys.exit(1)
top = next(iter(tops))
rels = {n[len(top) + 1:] for n in names if not n.endswith('/')}
if rels != want:
    print('missing:', sorted(want - rels), 'extra:', sorted(rels - want), file=sys.stderr); sys.exit(1)
sums = zf.read(top + '/SHA256SUMS').decode('utf-8')
listed = {}
for line in sums.splitlines():
    if not line.strip(): continue
    h, rel = line.split('  ', 1)
    listed[rel] = h
if set(listed) != want - {'SHA256SUMS'}:
    print('SHA256SUMS set mismatch', file=sys.stderr); sys.exit(1)
for rel, h in listed.items():
    if hashlib.sha256(zf.read(top + '/' + rel)).hexdigest() != h:
        print('hash mismatch', rel, file=sys.stderr); sys.exit(1)
release = {}
for line in zf.read(top + '/RELEASE-INFO').decode('utf-8').splitlines():
    if '=' in line:
        k, v = line.split('=', 1); release[k] = v
if release.get('pattern') != 'windows' or release.get('platform') != 'windows-x64':
    print('release pattern/platform mismatch', file=sys.stderr); sys.exit(1)
for name in ('bin/feedstock-connector.exe', 'bin/feedstock-connector-agent.exe'):
    data = zf.read(top + '/' + name)
    if data[:2] != b'MZ':
        print('not PE:', name, file=sys.stderr); sys.exit(1)
    if len(data) < 1024 * 1024:
        print('PE suspiciously small:', name, file=sys.stderr); sys.exit(1)
for old in ('bin/feedstock-connector-download.exe', 'bin/feedstock-connector-ingest.exe'):
    if old in rels:
        print('legacy binary present:', old, file=sys.stderr); sys.exit(1)
zf.close()
PY
else
  printf '跳过：未找到 Windows 包（先运行 scripts/package-connector.sh）\n'
fi

# ---------------------------------------------------------------------------
section "容器离线包"
# ---------------------------------------------------------------------------
if [ -n "$CONTAINER_TAR" ] && [ -f "$CONTAINER_TAR" ]; then
  TESTED=$((TESTED + 1))
  printf '归档: %s\n' "$CONTAINER_TAR"
  check_gate "$CONTAINER_TAR" container "容器离线包"
  check_size "$CONTAINER_TAR" $((180 * 1024 * 1024)) "容器离线包"
  UNPACK="$WORK/container"; mkdir -p "$UNPACK"
  if tar -xzf "$CONTAINER_TAR" -C "$UNPACK"; then
    TOP="$(find "$UNPACK" -mindepth 1 -maxdepth 1 -type d | head -n1)"
    if [ -n "$TOP" ]; then
      ok "容器包顶层目录: $(basename "$TOP")"
      if ( cd "$TOP" && sha256sum -c SHA256SUMS >/dev/null 2>&1 ); then ok "容器包 sha256sum -c 通过"; else fail "容器包 sha256sum -c 失败"; fi
      manifest="$ROOT/scripts/connector-container-package-files.txt"
      expected="$(sed -e 's/#.*//' -e 's/[[:space:]]*$//' -e '/^$/d' "$manifest" | LC_ALL=C sort)"
      actual="$(cd "$TOP" && find . -type f -printf '%P\n' | LC_ALL=C sort)"
      if [ "$expected" = "$actual" ]; then ok "容器包文件集合与 connector-container-package-files.txt 精确一致（11 文件）"; else fail "容器包文件集合与清单不一致"; diff <(printf '%s\n' "$expected") <(printf '%s\n' "$actual") >&2 || true; fi
      expected_count="$(printf '%s\n' "$expected" | grep -c .)"
      if [ "$expected_count" -eq 11 ]; then ok "容器包清单文件数为 11（两二进制）"; else fail "容器包清单文件数应为 11，实际 $expected_count"; fi
      rel="$(sed -n 's/^release_version=//p' "$TOP/RELEASE-INFO")"
      image="$(sed -n 's/^image=//p' "$TOP/RELEASE-INFO")"
      if [ "$image" = "feedstock-connector:$rel" ]; then ok "容器 RELEASE-INFO image 与发布版本一致"; else fail "容器 RELEASE-INFO image 不一致（$image / $rel）"; fi
      if [ -s "$TOP/images/connector.tar" ]; then ok "容器包包含非空 images/connector.tar"; else fail "images/connector.tar 缺失或为空"; fi
      for bin in "${BINARIES[@]}"; do
        if [ -x "$TOP/$bin" ]; then ok "容器包宿主 $bin 可执行"; else fail "容器包宿主 $bin 不可执行"; fi
        ver="$("$TOP/$bin" --version 2>/dev/null | head -n1 | tr -d '\r' || true)"
        if [ "$ver" = "$bin $rel" ]; then ok "容器包 $bin --version 输出发布版本"; else fail "容器包 $bin --version 期望 [$bin $rel]，实际 [$ver]"; fi
      done
      if grep -qF 'FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}' "$TOP/docker/connector-compose.yaml"; then
        ok "容器包 Compose 注入 FEEDSTOCK_CONNECTOR_WORK_ROOT"
      else
        fail "容器包 Compose 缺少 FEEDSTOCK_CONNECTOR_WORK_ROOT 注入"
      fi
      if command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1; then
        if docker run --rm --network none "$image" --version >/dev/null 2>&1; then
          ok "容器镜像已加载且可直接 --version（$image）"
        else
          printf '提示：镜像 %s 尚未加载到本机 Docker，跳过镜像内运行检查（由 e2e-offline-packages 覆盖）\n' "$image"
        fi
      else
        printf '提示：本机 Docker 不可用，跳过镜像内运行检查\n'
      fi
    else
      fail "容器包缺少顶层目录"
    fi
  else
    fail "容器包解压失败"
  fi
else
  printf '跳过：未找到容器离线包（先运行 scripts/package-connector-container.sh）\n'
fi

printf '\n== 结果 ==\n通过 %d，失败 %d\n' "$PASS" "$FAIL"
if [ "$TESTED" -eq 0 ]; then
  printf 'FAIL: 未找到任何已构建连接器包；请先运行 scripts/package-connector.sh（及可选的 scripts/package-connector-container.sh）\n' >&2
  exit 1
fi
[ "$FAIL" -eq 0 ]

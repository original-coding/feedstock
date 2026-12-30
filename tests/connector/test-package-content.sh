#!/usr/bin/env bash
# 已构建连接器包的内容门禁：三二进制/ELF/PE、RELEASE-INFO、SHA256SUMS、禁止项、清单、体积。
#
# 对 tmp/connector-package/（Linux 独立包与 Windows zip）与 tmp/connector-container-package/
# （容器离线包）中已存在的包执行 scripts/check-connector-package.py，并解压后执行
# `sha256sum -c SHA256SUMS`、入口/版本与（容器）文件清单精确校验。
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

# ---------------------------------------------------------------------------
section "Linux 独立包"
# ---------------------------------------------------------------------------
if [ -n "$LINUX_TAR" ] && [ -f "$LINUX_TAR" ]; then
  TESTED=$((TESTED + 1))
  printf '归档: %s\n' "$LINUX_TAR"
  check_gate "$LINUX_TAR" linux "Linux 独立包"
  UNPACK="$WORK/linux"; mkdir -p "$UNPACK"
  if tar -xzf "$LINUX_TAR" -C "$UNPACK"; then
    TOP="$(find "$UNPACK" -mindepth 1 -maxdepth 1 -type d | head -n1)"
    if [ -n "$TOP" ]; then
      ok "Linux 独立包顶层目录: $(basename "$TOP")"
      if ( cd "$TOP" && sha256sum -c SHA256SUMS >/dev/null 2>&1 ); then ok "Linux 独立包 sha256sum -c 通过"; else fail "Linux 独立包 sha256sum -c 失败"; fi
      for script in install-connector.sh connector.sh; do
        if bash -n "$TOP/$script" 2>/dev/null; then ok "$script 语法通过"; else fail "$script 语法错误"; fi
      done
      if bash "$TOP/install-connector.sh" --help >/dev/null 2>&1; then ok "包内 install-connector.sh --help 可用"; else fail "包内 install-connector.sh --help 失败"; fi
      rel="$(sed -n 's/^release_version=//p' "$TOP/RELEASE-INFO")"
      commit="$(sed -n 's/^commit=//p' "$TOP/RELEASE-INFO")"
      if [ -n "$rel" ] && [ "$rel" = "${rel%-*}-${commit:0:9}" ]; then ok "RELEASE-INFO release_version 与 commit 前缀一致"; else fail "RELEASE-INFO release_version 不一致"; fi
      for bin in feedstock-connector feedstock-connector-download feedstock-connector-ingest; do
        ver="$("$TOP/$bin" --version 2>/dev/null | head -n1 | tr -d '\r' || true)"
        if [ "$ver" = "$bin $rel" ]; then ok "$bin --version 输出发布版本"; else fail "$bin --version 期望 [$bin $rel]，实际 [$ver]"; fi
      done
      # 禁止项二次断言（门禁已覆盖，保留直观兜底）。
      if tar -tzf "$LINUX_TAR" | grep -qE '/(node|node\.exe|dist/|runtime/|src/|tests?/|docs/|node_modules/|BUILD-INFO\.json|connector-control\.sh|connector-cli\.sh|connector-cli-install\.sh|connector-ca-trust\.sh|skills/|\.js$|\.ts$|\.cjs$|\.mjs$)'; then
        fail "Linux 独立包包含禁止项"
      else
        ok "Linux 独立包无 Node/源码/测试/实现文档/旧 helper/skills"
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
  python3 - "$WIN_ZIP" <<'PY' && ok "Windows zip 顶层/条目/编码/SHA256SUMS 校验通过" || fail "Windows zip 结构校验失败"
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
    'bin/feedstock-connector.exe', 'bin/feedstock-connector-download.exe', 'bin/feedstock-connector-ingest.exe',
    'config.example.json', 'README.md', 'RELEASE-INFO', 'SHA256SUMS',
}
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
for name in ('bin/feedstock-connector.exe', 'bin/feedstock-connector-download.exe', 'bin/feedstock-connector-ingest.exe'):
    data = zf.read(top + '/' + name)
    if data[:2] != b'MZ':
        print('not PE:', name, file=sys.stderr); sys.exit(1)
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
  UNPACK="$WORK/container"; mkdir -p "$UNPACK"
  if tar -xzf "$CONTAINER_TAR" -C "$UNPACK"; then
    TOP="$(find "$UNPACK" -mindepth 1 -maxdepth 1 -type d | head -n1)"
    if [ -n "$TOP" ]; then
      ok "容器包顶层目录: $(basename "$TOP")"
      if ( cd "$TOP" && sha256sum -c SHA256SUMS >/dev/null 2>&1 ); then ok "容器包 sha256sum -c 通过"; else fail "容器包 sha256sum -c 失败"; fi
      manifest="$ROOT/scripts/connector-container-package-files.txt"
      expected="$(sed -e 's/#.*//' -e 's/[[:space:]]*$//' -e '/^$/d' "$manifest" | sort)"
      actual="$(cd "$TOP" && find . -type f -printf '%P\n' | sort)"
      if [ "$expected" = "$actual" ]; then ok "容器包文件集合与 connector-container-package-files.txt 精确一致"; else fail "容器包文件集合与清单不一致"; diff <(printf '%s\n' "$expected") <(printf '%s\n' "$actual") >&2 || true; fi
      rel="$(sed -n 's/^release_version=//p' "$TOP/RELEASE-INFO")"
      image="$(sed -n 's/^image=//p' "$TOP/RELEASE-INFO")"
      if [ "$image" = "feedstock-connector:$rel" ]; then ok "容器 RELEASE-INFO image 与发布版本一致"; else fail "容器 RELEASE-INFO image 不一致（$image / $rel）"; fi
      if [ -s "$TOP/images/connector.tar" ]; then ok "容器包包含非空 images/connector.tar"; else fail "images/connector.tar 缺失或为空"; fi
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

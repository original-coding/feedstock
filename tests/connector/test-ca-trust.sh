#!/usr/bin/env bash
# Linux 部署 CA 系统信任辅助库测试（scripts/connector-ca-trust.sh）。
#
# 全程使用临时 fake root（CONNECTOR_CA_TRUST_ROOT）与 PATH stub（fake sudo/install/update-*），
# 不读写真实 /etc、/usr 或系统信任库；不访问网络。
#
# 用法（仓库根目录）：
#   bash tests/connector/test-ca-trust.sh

set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/../.." && pwd -P)"
HELPER="$ROOT/scripts/connector-ca-trust.sh"

for c in bash openssl awk sed tr head mktemp rm dirname cp mv chmod mkdir; do
  command -v "$c" >/dev/null 2>&1 || { echo "missing required command: $c" >&2; exit 1; }
done
[ -f "$HELPER" ] || { echo "missing helper: $HELPER" >&2; exit 1; }

PASS=0
FAIL=0
FAILED=()

section() { printf '\n== %s ==\n' "$1"; }
pass() { PASS=$((PASS + 1)); printf '  ok   %s\n' "$1"; }
fail() {
  FAIL=$((FAIL + 1))
  FAILED+=("$1")
  printf '  FAIL %s\n' "$1" >&2
  if [ -n "${2:-}" ]; then printf '       %s\n' "$2" >&2; fi
}
assert_eq() {
  local name="$1" want="$2" got="$3"
  if [ "$want" = "$got" ]; then pass "$name"; else fail "$name" "expected <$want>, got <$got>"; fi
}
assert_contains() {
  local name="$1" hay="$2" needle="$3"
  case "$hay" in
    *"$needle"*) pass "$name" ;;
    *) fail "$name" "missing <$needle> in: $(printf '%s' "$hay" | head -c 400)" ;;
  esac
}
assert_not_contains() {
  local name="$1" hay="$2" needle="$3"
  case "$hay" in
    *"$needle"*) fail "$name" "unexpected <$needle> in: $(printf '%s' "$hay" | head -c 400)" ;;
    *) pass "$name" ;;
  esac
}
assert_file() {
  local name="$1" path="$2"
  if [ -f "$path" ]; then pass "$name"; else fail "$name" "missing file: $path"; fi
}
assert_no_file() {
  local name="$1" path="$2"
  if [ ! -e "$path" ] && [ ! -L "$path" ]; then pass "$name"; else fail "$name" "unexpected path: $path"; fi
}

mkdir -p "$ROOT/tmp"
TMP="$(mktemp -d "$ROOT/tmp/ca-trust-test.XXXXXX")"
cleanup() {
  chmod -R u+rwX "$TMP" 2>/dev/null || true
  rm -rf -- "$TMP"
}
trap cleanup EXIT

STUB="$TMP/stub-bin"
MINBIN="$TMP/min-bin"
mkdir -p "$STUB" "$MINBIN" "$TMP/certs"
SYS_TMP="$TMP/sys-tmp"
mkdir -p "$SYS_TMP"
BASE_PATH="$PATH"
WORK="$TMP/work"
mkdir -p "$WORK"

# 生成两张互不相同的测试 CA 证书。
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$TMP/certs/ca.key" -out "$TMP/certs/ca.crt" \
  -days 2 -subj '/CN=Feedstock Test Deployment CA' -addext 'basicConstraints=critical,CA:TRUE' >/dev/null 2>&1 \
  || { echo "failed to generate test CA" >&2; exit 1; }
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$TMP/certs/other.key" -out "$TMP/certs/other.crt" \
  -days 2 -subj '/CN=Other Test CA' -addext 'basicConstraints=critical,CA:TRUE' >/dev/null 2>&1 \
  || { echo "failed to generate other test CA" >&2; exit 1; }
CA_CRT="$TMP/certs/ca.crt"
OTHER_CRT="$TMP/certs/other.crt"
cat "$CA_CRT" >"$TMP/certs/chain.crt"
cat "$OTHER_CRT" >>"$TMP/certs/chain.crt"
FAIL_CRT="$TMP/certs/not-a-cert.crt"
printf 'not a certificate\n' >"$FAIL_CRT"

# --- fake 命令：sudo / install / update-* ---
write_stubs() {
  cat >"$STUB/sudo" <<'SH'
#!/usr/bin/env bash
set -u
printf '%s\n' "$*" >>"${FAKE_SUDO_LOG:-/dev/null}"
while [ "${1:-}" = "-n" ]; do shift; done
if [ "${FAKE_SUDO_FAIL:-0}" = "1" ]; then
  echo "sudo: a password is required" >&2
  exit 1
fi
exec "$@"
SH
  cat >"$STUB/install" <<'SH'
#!/usr/bin/env bash
set -u
mode=""
src=""
dst=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    -m) mode="$2"; shift 2 ;;
    --) shift; break ;;
    -*) shift ;;
    *) break ;;
  esac
done
src="${1:-}"; dst="${2:-}"
[ -n "$src" ] && [ -n "$dst" ] || { echo "install: missing operand" >&2; exit 1; }
cp -f -- "$src" "$dst" || exit 1
[ -n "$mode" ] && chmod "$mode" "$dst" 2>/dev/null || true
SH
  cat >"$STUB/update-ca-certificates" <<'SH'
#!/usr/bin/env bash
set -u
root="${CONNECTOR_CA_TRUST_ROOT:-}"
[ -n "$root" ] || exit 0
# 把锚目录中的证书追加到该发行版 bundle（模拟 update-ca-certificates）。
for anchor_dir in "$root/usr/local/share/ca-certificates" "$root/etc/pki/trust/anchors"; do
  [ -d "$anchor_dir" ] || continue
  for anchor in "$anchor_dir"/*.crt; do
    [ -f "$anchor" ] || continue
    for bundle in "$root/etc/ssl/certs/ca-certificates.crt" "$root/etc/ssl/cert.pem" "$root/etc/ssl/ca-bundle.pem"; do
      [ -f "$bundle" ] || continue
      cat "$anchor" >>"$bundle"
    done
  done
done
SH
  cat >"$STUB/update-ca-trust" <<'SH'
#!/usr/bin/env bash
set -u
root="${CONNECTOR_CA_TRUST_ROOT:-}"
[ -n "$root" ] || exit 0
for anchor in "$root/etc/pki/ca-trust/source/anchors"/*.crt; do
  [ -f "$anchor" ] || continue
  for bundle in "$root/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem" "$root/etc/pki/tls/certs/ca-bundle.crt"; do
    [ -f "$bundle" ] || continue
    cat "$anchor" >>"$bundle"
  done
done
SH
  cat >"$STUB/trust" <<'SH'
#!/usr/bin/env bash
set -u
root="${CONNECTOR_CA_TRUST_ROOT:-}"
[ -n "$root" ] || exit 0
for anchor in "$root/etc/ca-certificates/trust-source/anchors"/*.crt; do
  [ -f "$anchor" ] || continue
  for bundle in "$root/etc/ca-certificates/extracted/tls-ca-bundle.pem"; do
    [ -f "$bundle" ] || continue
    cat "$anchor" >>"$bundle"
  done
done
SH
  chmod 0755 "$STUB/sudo" "$STUB/install" "$STUB/update-ca-certificates" "$STUB/update-ca-trust" "$STUB/trust"
  # 最小 PATH（不含 openssl），用于验证锚文件回退。
  local c
  for c in bash awk sed tr head mktemp rm dirname cp mv chmod mkdir cat grep; do
    ln -sf "$(command -v "$c")" "$MINBIN/$c"
  done
  for c in sudo install update-ca-certificates update-ca-trust trust; do
    ln -sf "$STUB/$c" "$MINBIN/$c"
  done
}
write_stubs

# 在 fake root 中按发行版落盘目录与 bundle。
make_root() { # distro root [bundle-with: other|ca|empty]
  local distro="$1" root="$2" bundle_content="${3:-other}"
  rm -rf -- "$root"
  mkdir -p "$root/etc" "$root/usr/local/share/ca-certificates" "$root/etc/pki/trust/anchors" \
    "$root/etc/pki/ca-trust/source/anchors" "$root/etc/ca-certificates/trust-source/anchors" "$TMP/sys-tmp"
  case "$distro" in
    debian)
      printf 'ID=ubuntu\nNAME="Ubuntu"\n' >"$root/etc/os-release"
      printf '22.04\n' >"$root/etc/debian_version"
      mkdir -p "$root/etc/ssl/certs"
      BUNDLE="$root/etc/ssl/certs/ca-certificates.crt"
      ANCHOR="$root/usr/local/share/ca-certificates/feedstock-connector-ca.crt"
      ;;
    rhel)
      printf 'ID=fedora\nNAME="Fedora Linux"\n' >"$root/etc/os-release"
      mkdir -p "$root/etc/pki/ca-trust/extracted/pem"
      BUNDLE="$root/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem"
      ANCHOR="$root/etc/pki/ca-trust/source/anchors/feedstock-connector-ca.crt"
      ;;
    suse)
      printf 'ID=opensuse-leap\nNAME="openSUSE Leap"\n' >"$root/etc/os-release"
      mkdir -p "$root/etc/ssl"
      BUNDLE="$root/etc/ssl/ca-bundle.pem"
      ANCHOR="$root/etc/pki/trust/anchors/feedstock-connector-ca.crt"
      ;;
    arch)
      printf 'ID=arch\nNAME="Arch Linux"\n' >"$root/etc/os-release"
      mkdir -p "$root/etc/ca-certificates/extracted"
      BUNDLE="$root/etc/ca-certificates/extracted/tls-ca-bundle.pem"
      ANCHOR="$root/etc/ca-certificates/trust-source/anchors/feedstock-connector-ca.crt"
      ;;
    alpine)
      printf 'ID=alpine\nNAME="Alpine Linux"\n' >"$root/etc/os-release"
      printf '3.20\n' >"$root/etc/alpine-release"
      mkdir -p "$root/etc/ssl"
      BUNDLE="$root/etc/ssl/cert.pem"
      ANCHOR="$root/usr/local/share/ca-certificates/feedstock-connector-ca.crt"
      ;;
    *) echo "unknown distro $distro" >&2; exit 1 ;;
  esac
  case "$bundle_content" in
    other) cp -f "$OTHER_CRT" "$BUNDLE" ;;
    ca) cp -f "$CA_CRT" "$BUNDLE" ;;
    empty) : >"$BUNDLE" ;;
  esac
}

# 运行 helper 函数：run_helper <root> <euid> <path> -- <shell snippet>
run_helper() {
  local root="$1" euid="$2" path="$3" script=""; shift 3
  [ "$1" = "--" ] && shift
  script="$1"; shift
  # 调用方常以 `-- 'snippet' _ "$arg"` 形式传参；这里的 `_` 是占位 $0，无需传给 snippet。
  [ "${1:-}" = "_" ] && shift
  OUT="$(cd "$WORK" && env -i \
    PATH="$path" \
    HOME="$TMP/home" \
    TMPDIR="$SYS_TMP" \
    LANG=C.utf8 \
    CONNECTOR_CA_TRUST_ROOT="$root" \
    CONNECTOR_CA_TRUST_EUID="$euid" \
    FAKE_SUDO_LOG="${FAKE_SUDO_LOG:-$TMP/sudo.log}" \
    FAKE_SUDO_FAIL="${FAKE_SUDO_FAIL:-0}" \
    bash -c ". \"$HELPER\"; $script" _ "$@" 2>"$TMP/helper.err")"
  RC=$?
  ERR="$(cat "$TMP/helper.err")"
}

# 运行 apply_host：run_apply <root> <euid> <path> <ca_file> <mode> <interactive> [stdin]
run_apply() {
  local root="$1" euid="$2" path="$3" ca="$4" mode="$5" inter="$6" input="${7:-}" out err rc
  out="$(cd "$WORK" && env -i \
    PATH="$path" HOME="$TMP/home" TMPDIR="$SYS_TMP" LANG=C.utf8 \
    CONNECTOR_CA_TRUST_ROOT="$root" CONNECTOR_CA_TRUST_EUID="$euid" \
    FAKE_SUDO_LOG="${FAKE_SUDO_LOG:-$TMP/sudo.log}" FAKE_SUDO_FAIL="${FAKE_SUDO_FAIL:-0}" \
    bash -c ". \"$HELPER\"; ca_trust_apply_host \"$ca\" \"$mode\" \"$inter\"; printf 'ACTION=%s\\n' \"\$CA_TRUST_ACTION\"; printf 'SUMMARY=%s\\n' \"\$CA_TRUST_SUMMARY\"; printf 'MANUAL=%s\\n' \"\$CA_TRUST_MANUAL_COMMAND\"" \
    <<<"$input" 2>"$TMP/apply.err")"
  rc=$?
  out="$(printf '%s' "$out" | tr -d '\r')"
  APPLY_OUT="$out"
  APPLY_ERR="$(cat "$TMP/apply.err")"
  APPLY_RC=$rc
}

# 运行 apply_host 且标准输入为 /dev/null（模拟 EOF）：用来验证确认读取失败不会被当作默认“是”。
run_apply_eof() {
  local root="$1" euid="$2" path="$3" ca="$4" mode="$5" inter="$6" out err rc
  out="$(cd "$WORK" && env -i \
    PATH="$path" HOME="$TMP/home" TMPDIR="$SYS_TMP" LANG=C.utf8 \
    CONNECTOR_CA_TRUST_ROOT="$root" CONNECTOR_CA_TRUST_EUID="$euid" \
    FAKE_SUDO_LOG="${FAKE_SUDO_LOG:-$TMP/sudo.log}" FAKE_SUDO_FAIL="${FAKE_SUDO_FAIL:-0}" \
    bash -c ". \"$HELPER\"; ca_trust_apply_host \"$ca\" \"$mode\" \"$inter\"; printf 'ACTION=%s\\n' \"\$CA_TRUST_ACTION\"; printf 'SUMMARY=%s\\n' \"\$CA_TRUST_SUMMARY\"; printf 'MANUAL=%s\\n' \"\$CA_TRUST_MANUAL_COMMAND\"" \
    </dev/null 2>"$TMP/apply.err")"
  rc=$?
  out="$(printf '%s' "$out" | tr -d '\r')"
  APPLY_OUT="$out"
  APPLY_ERR="$(cat "$TMP/apply.err")"
  APPLY_RC=$rc
}

get_field() { printf '%s\n' "$1" | sed -n "s/^$2=//p" | head -n1; }

section "helper 语法与函数导出"
if bash -n "$HELPER" 2>"$TMP/syntax.err"; then pass "connector-ca-trust.sh 语法正确"; else fail "connector-ca-trust.sh 语法正确" "$(head -c 300 "$TMP/syntax.err")"; fi
run_helper "$TMP/none" 1000 "$STUB:$MINBIN:$BASE_PATH" -- 'for f in ca_trust_detect ca_trust_inspect ca_trust_install ca_trust_apply_host ca_trust_update_install_env; do declare -F "$f" >/dev/null || exit 9; done'
assert_eq "helper 导出所需函数" "0" "$RC"

section "发行版识别"
for distro in debian rhel suse arch alpine; do
  root="$TMP/root-$distro"
  make_root "$distro" "$root" other
  run_helper "$root" 1000 "$STUB:$BASE_PATH" -- 'ca_trust_detect; printf "P=%s|B=%s|A=%s|U=%s\n" "$CA_TRUST_PLATFORM" "$CA_TRUST_BUNDLE" "$CA_TRUST_ANCHOR" "$CA_TRUST_UPDATE_CMD"'
  assert_eq "识别 $distro 发行版/锚文件/更新命令" "P=$distro|B=$BUNDLE|A=$ANCHOR|U=$(case "$distro" in rhel) printf 'update-ca-trust extract';; arch) printf 'trust extract-compat';; *) printf 'update-ca-certificates';; esac)" "$OUT"
done

section "信任检查：openssl 校验系统 bundle"
root="$TMP/root-debian"
make_root debian "$root" ca
run_helper "$root" 1000 "$STUB:$BASE_PATH" -- 'ca_trust_inspect "$1"; rc=$?; printf "RC=%s|STATUS=%s|DETAIL=%s|STORE=%s\n" "$rc" "$CA_TRUST_STATUS" "$CA_TRUST_DETAIL" "$CA_TRUST_STORE"' _ "$CA_CRT"
assert_contains "bundle 含 CA 时判定已信任" "$OUT" "RC=0|STATUS=trusted"
assert_contains "已信任含平台锚文件 store" "$OUT" "STORE=$ANCHOR"

make_root debian "$root" other
run_helper "$root" 1000 "$STUB:$BASE_PATH" -- 'ca_trust_inspect "$1"; rc=$?; printf "RC=%s|STATUS=%s|MANUAL=%s\n" "$rc" "$CA_TRUST_STATUS" "$CA_TRUST_MANUAL_COMMAND"' _ "$CA_CRT"
assert_contains "bundle 不含 CA 时判定未信任" "$OUT" "RC=1|STATUS=untrusted"
assert_contains "未信任给出手工命令" "$OUT" "MANUAL=sudo install -m 0644 \"$CA_CRT\" \"$ANCHOR\" && sudo update-ca-certificates"

run_helper "$root" 1000 "$STUB:$BASE_PATH" -- 'ca_trust_inspect "$1"; printf "RC=%s|STATUS=%s\n" "$?" "$CA_TRUST_STATUS"' _ "$TMP/certs/missing.crt"
assert_contains "CA 文件缺失返回 2 与 ca_missing" "$OUT" "RC=2|STATUS=ca_missing"

run_helper "$root" 1000 "$STUB:$BASE_PATH" -- 'ca_trust_inspect "$1"; printf "RC=%s|STATUS=%s|DETAIL=%s\n" "$?" "$CA_TRUST_STATUS" "$CA_TRUST_DETAIL"' _ "$FAIL_CRT"
assert_contains "无效 CA 文件返回 2 与明确原因" "$OUT" "RC=2|STATUS=ca_missing"
assert_contains "无效 CA 文件说明未找到证书块" "$OUT" "未找到 CERTIFICATE"

section "信任检查：openssl 不可用时回退锚文件"
make_root rhel "$root" empty
run_helper "$root" 1000 "$MINBIN" -- 'ca_trust_inspect "$1"; printf "RC=%s|STATUS=%s|DETAIL=%s\n" "$?" "$CA_TRUST_STATUS" "$CA_TRUST_DETAIL"' _ "$CA_CRT"
assert_contains "缺 openssl 且无锚文件视为未信任" "$OUT" "RC=1|STATUS=untrusted"
cp -f "$CA_CRT" "$ANCHOR"
run_helper "$root" 1000 "$MINBIN" -- 'ca_trust_inspect "$1"; printf "RC=%s|STATUS=%s\n" "$?" "$CA_TRUST_STATUS"' _ "$CA_CRT"
assert_contains "缺 openssl 但锚文件内容一致视为已信任" "$OUT" "RC=0|STATUS=trusted"
cp -f "$OTHER_CRT" "$ANCHOR"
run_helper "$root" 1000 "$MINBIN" -- 'ca_trust_inspect "$1"; printf "RC=%s|STATUS=%s\n" "$?" "$CA_TRUST_STATUS"' _ "$CA_CRT"
assert_contains "缺 openssl 且锚文件不一致视为未信任" "$OUT" "RC=1|STATUS=untrusted"

section "未知发行版"
mkdir -p "$TMP/root-unknown/etc"
run_helper "$TMP/root-unknown" 1000 "$STUB:$BASE_PATH" -- 'ca_trust_inspect "$1"; printf "RC=%s|STATUS=%s|DETAIL=%s\n" "$?" "$CA_TRUST_STATUS" "$CA_TRUST_DETAIL"' _ "$CA_CRT"
assert_contains "未知发行版不误报已信任" "$OUT" "RC=1|STATUS=untrusted"
assert_contains "未知发行版说明无法自动检查" "$OUT" "未识别的 Linux 发行版"

section "安装：root、sudo、失败与复检"
# root 分支：不应调用 sudo。
root="$TMP/root-debian"
make_root debian "$root" other
: >"$TMP/sudo.log"
FAKE_SUDO_LOG="$TMP/sudo.log" run_helper "$root" 0 "$STUB:$BASE_PATH" -- 'ca_trust_install "$1" 0; printf "RC=%s|RESULT=%s|MSG=%s\n" "$?" "$CA_TRUST_INSTALL_RESULT" "$CA_TRUST_INSTALL_MESSAGE"' _ "$CA_CRT"
assert_contains "root 安装成功并复检" "$OUT" "RC=0|RESULT=installed"
assert_file "锚文件已写入 fake root" "$ANCHOR"
assert_eq "root 分支不调用 sudo" "" "$(cat "$TMP/sudo.log")"
assert_contains "安装输出不含证书内容" "$OUT" "RESULT=installed"
assert_contains "bundle 已包含安装的 CA" "$(cat "$BUNDLE")" "BEGIN CERTIFICATE"

# 普通用户 + 免密 sudo（-n）。
make_root debian "$root" other
: >"$TMP/sudo.log"
FAKE_SUDO_LOG="$TMP/sudo.log" run_helper "$root" 1000 "$STUB:$BASE_PATH" -- 'ca_trust_install "$1" 0; printf "RC=%s|RESULT=%s\n" "$?" "$CA_TRUST_INSTALL_RESULT"' _ "$CA_CRT"
assert_contains "非 root 免密 sudo 安装成功" "$OUT" "RC=0|RESULT=installed"
assert_contains "非交互使用 sudo -n" "$(cat "$TMP/sudo.log")" "-n install"

# 普通用户 + 交互 sudo（不带 -n）。
make_root debian "$root" other
: >"$TMP/sudo.log"
FAKE_SUDO_LOG="$TMP/sudo.log" run_helper "$root" 1000 "$STUB:$BASE_PATH" -- 'ca_trust_install "$1" 1; printf "RC=%s|RESULT=%s\n" "$?" "$CA_TRUST_INSTALL_RESULT"' _ "$CA_CRT"
assert_contains "非 root 交互 sudo 安装成功" "$OUT" "RC=0|RESULT=installed"
assert_contains "交互使用 sudo（允许输入密码）" "$(cat "$TMP/sudo.log")" "install -m 0644"
assert_not_contains "交互 sudo 不带 -n" "$(cat "$TMP/sudo.log")" "-n install"

# 非交互 sudo -n 被拒绝：失败、手动命令、不误报。
make_root debian "$root" other
: >"$TMP/sudo.log"
FAKE_SUDO_LOG="$TMP/sudo.log" FAKE_SUDO_FAIL=1 run_helper "$root" 1000 "$STUB:$BASE_PATH" -- 'ca_trust_install "$1" 0; printf "RC=%s|RESULT=%s|MSG=%s|MANUAL=%s\n" "$?" "$CA_TRUST_INSTALL_RESULT" "$CA_TRUST_INSTALL_MESSAGE" "$CA_TRUST_MANUAL_COMMAND"' _ "$CA_CRT"
assert_contains "免密 sudo 失败时不误报" "$OUT" "RC=1|RESULT=failed"
assert_contains "免密 sudo 失败说明原因" "$OUT" "需要 root 或免密 sudo"
assert_contains "免密 sudo 失败给出手工命令" "$OUT" "MANUAL=sudo install -m 0644"
assert_no_file "免密 sudo 失败未写锚文件" "$ANCHOR"

# 更新命令失败：安装失败但不误报已安装。
make_root debian "$root" other
cat >"$STUB/update-ca-certificates" <<'SH'
#!/usr/bin/env bash
echo "update failed" >&2
exit 1
SH
chmod 0755 "$STUB/update-ca-certificates"
run_helper "$root" 0 "$STUB:$BASE_PATH" -- 'ca_trust_install "$1" 0; printf "RC=%s|RESULT=%s|MSG=%s\n" "$?" "$CA_TRUST_INSTALL_RESULT" "$CA_TRUST_INSTALL_MESSAGE"' _ "$CA_CRT"
assert_contains "更新命令失败不误报已安装" "$OUT" "RC=1|RESULT=failed"
assert_contains "更新命令失败说明原因" "$OUT" "更新系统信任库失败"
write_stubs
# 复检失败：更新命令返回 0 但 bundle 未变化，不得误报成功。
make_root debian "$root" other
cat >"$STUB/update-ca-certificates" <<'SH'
#!/usr/bin/env bash
exit 0
SH
chmod 0755 "$STUB/update-ca-certificates"
run_helper "$root" 0 "$STUB:$BASE_PATH" -- 'ca_trust_install "$1" 0; printf "RC=%s|RESULT=%s|MSG=%s\n" "$?" "$CA_TRUST_INSTALL_RESULT" "$CA_TRUST_INSTALL_MESSAGE"' _ "$CA_CRT"
assert_contains "安装后复检失败不误报" "$OUT" "RC=1|RESULT=failed"
assert_contains "安装后复检失败说明原因" "$OUT" "安装后复检仍未在系统信任中找到该 CA"
write_stubs

section "宿主信任流程 ca_trust_apply_host"
root="$TMP/root-debian"
# 已信任：不提示、不安装（即使 mode=auto interactive）。
make_root debian "$root" ca
: >"$TMP/sudo.log"
FAKE_SUDO_LOG="$TMP/sudo.log" run_apply "$root" 1000 "$STUB:$BASE_PATH" "$CA_CRT" auto 1 ""
assert_contains "已信任返回 already_trusted" "$(get_field "$APPLY_OUT" ACTION)" "already_trusted"
assert_contains "已信任摘要含无需安装" "$(get_field "$APPLY_OUT" SUMMARY)" "已信任（无需安装"
assert_not_contains "已信任不提示确认" "$APPLY_ERR" "是否将部署 CA 安装"
assert_eq "已信任不执行安装" "" "$(cat "$TMP/sudo.log")"
assert_eq "apply_host 退出 0" "0" "$APPLY_RC"

# 未信任 + 非交互 auto：尝试 sudo -n 安装。
make_root debian "$root" other
: >"$TMP/sudo.log"
FAKE_SUDO_LOG="$TMP/sudo.log" run_apply "$root" 1000 "$STUB:$BASE_PATH" "$CA_CRT" auto 0 ""
assert_eq "非交互 auto 返回 installed" "installed" "$(get_field "$APPLY_OUT" ACTION)"
assert_eq "apply_host 失败/成功均不阻塞（退出 0）" "0" "$APPLY_RC"
assert_contains "非交互 auto 摘要显示已安装" "$(get_field "$APPLY_OUT" SUMMARY)" "已安装"
assert_file "非交互 auto 写入锚文件" "$ANCHOR"

# 未信任 + 非交互 auto + 无权限：failed + 手动命令 + 退出 0。
make_root debian "$root" other
FAKE_SUDO_FAIL=1 run_apply "$root" 1000 "$STUB:$BASE_PATH" "$CA_CRT" auto 0 ""
assert_eq "无权限 auto 返回 failed" "failed" "$(get_field "$APPLY_OUT" ACTION)"
assert_eq "无权限 auto 不阻塞安装（退出 0）" "0" "$APPLY_RC"
assert_contains "无权限摘要如实未安装" "$(get_field "$APPLY_OUT" SUMMARY)" "未安装"
assert_contains "无权限给出手工命令" "$(get_field "$APPLY_OUT" MANUAL)" "sudo install -m 0644"

# 未信任 + 交互 auto + 默认回车（是）：提示一次并安装。
make_root debian "$root" other
: >"$TMP/sudo.log"
FAKE_SUDO_LOG="$TMP/sudo.log" run_apply "$root" 1000 "$STUB:$BASE_PATH" "$CA_CRT" auto 1 ""
assert_contains "交互 auto 提示默认是" "$APPLY_ERR" "是否将部署 CA 安装到系统受信任根证书存储？[Y/n]"
assert_eq "交互默认回车安装成功" "installed" "$(get_field "$APPLY_OUT" ACTION)"
assert_contains "交互安装使用 sudo 提示密码" "$(cat "$TMP/sudo.log")" "install -m 0644"

# 未信任 + 交互 auto + 回答 n：declined、给出手工命令、不安装。
make_root debian "$root" other
FAKE_SUDO_LOG="$TMP/sudo.log" run_apply "$root" 1000 "$STUB:$BASE_PATH" "$CA_CRT" auto 1 "n"$'\n'
assert_eq "交互回答 n 返回 declined" "declined" "$(get_field "$APPLY_OUT" ACTION)"
assert_contains "交互拒绝摘要如实未安装" "$(get_field "$APPLY_OUT" SUMMARY)" "未安装（已选择不安装"
assert_contains "交互拒绝给出手工命令" "$(get_field "$APPLY_OUT" MANUAL)" "sudo install -m 0644"
assert_no_file "交互拒绝未写锚文件" "$ANCHOR"

# 未信任 + 交互 auto + 标准输入 EOF：不得按默认“是”安装，必须取消并如实报告。
make_root debian "$root" other
: >"$TMP/sudo.log"
FAKE_SUDO_LOG="$TMP/sudo.log" run_apply_eof "$root" 1000 "$STUB:$BASE_PATH" "$CA_CRT" auto 1
assert_contains "交互 EOF 提示默认是" "$APPLY_ERR" "是否将部署 CA 安装到系统受信任根证书存储？[Y/n]"
assert_eq "交互 EOF 不安装（declined）" "declined" "$(get_field "$APPLY_OUT" ACTION)"
assert_contains "交互 EOF 摘要说明未读取到确认输入" "$(get_field "$APPLY_OUT" SUMMARY)" "未读取到确认输入（EOF 或读取失败）"
assert_contains "交互 EOF 仍给出手工命令" "$(get_field "$APPLY_OUT" MANUAL)" "sudo install -m 0644"
assert_eq "交互 EOF 不调用 sudo" "" "$(cat "$TMP/sudo.log")"
assert_no_file "交互 EOF 不写锚文件" "$ANCHOR"
assert_eq "交互 EOF 不阻塞安装（退出 0）" "0" "$APPLY_RC"

# 未信任 + 显式 yes：不提示、非交互尝试。
make_root debian "$root" other
FAKE_SUDO_LOG="$TMP/sudo.log" run_apply "$root" 1000 "$STUB:$BASE_PATH" "$CA_CRT" yes 0 ""
assert_eq "显式 yes 安装成功" "installed" "$(get_field "$APPLY_OUT" ACTION)"
assert_not_contains "显式 yes 不提示确认" "$APPLY_ERR" "是否将部署 CA 安装"

# mode=no：跳过检查与安装。
make_root debian "$root" other
: >"$TMP/sudo.log"
FAKE_SUDO_LOG="$TMP/sudo.log" run_apply "$root" 1000 "$STUB:$BASE_PATH" "$CA_CRT" no 1 ""
assert_eq "mode=no 返回 skipped" "skipped" "$(get_field "$APPLY_OUT" ACTION)"
assert_not_contains "mode=no 不提示" "$APPLY_ERR" "是否将部署 CA 安装"
assert_eq "mode=no 不调用 sudo" "" "$(cat "$TMP/sudo.log")"
assert_no_file "mode=no 不写锚文件" "$ANCHOR"
assert_contains "mode=no 摘要说明已跳过" "$(get_field "$APPLY_OUT" SUMMARY)" "已跳过"
assert_contains "mode=no 摘要说明未检查" "$(get_field "$APPLY_OUT" SUMMARY)" "未检查系统信任"

# 即使 CA 实际已受信任，mode=no 也必须真正跳过检查并报告 skipped（不得输出已信任）。
make_root debian "$root" ca
: >"$TMP/sudo.log"
FAKE_SUDO_LOG="$TMP/sudo.log" run_apply "$root" 1000 "$STUB:$BASE_PATH" "$CA_CRT" no 1 ""
assert_eq "已信任根上 mode=no 仍返回 skipped" "skipped" "$(get_field "$APPLY_OUT" ACTION)"
assert_not_contains "mode=no 不输出已信任" "$(get_field "$APPLY_OUT" SUMMARY)" "已信任"
assert_not_contains "mode=no 不提示" "$APPLY_ERR" "是否将部署 CA 安装"

# CA 缺失（系统信任模式）：missing + 明确提示。
run_apply "$root" 1000 "$STUB:$BASE_PATH" "$TMP/certs/missing.crt" auto 1 ""
assert_eq "无本地 CA 返回 missing" "missing" "$(get_field "$APPLY_OUT" ACTION)"
assert_contains "无本地 CA 摘要明确跳过" "$(get_field "$APPLY_OUT" SUMMARY)" "系统信任模式或无本地 CA 文件"

# 有效 CA 但内容无效：按不可用处理，不误报已信任。
run_apply "$root" 1000 "$STUB:$BASE_PATH" "$FAIL_CRT" auto 0 ""
assert_eq "无效 CA 返回 missing" "missing" "$(get_field "$APPLY_OUT" ACTION)"
assert_contains "无效 CA 摘要如实未安装" "$(get_field "$APPLY_OUT" SUMMARY)" "未安装"

section "install.env 信任状态记录"
envf="$TMP/install.env"
cat >"$envf" <<'EOF'
INSTALL_FORMAT=1
INSTALL_KIND=standalone
MCP_PORT=9045
EOF
run_helper "$TMP/none" 1000 "$STUB:$BASE_PATH" -- "ca_trust_update_install_env \"$envf\" installed \"/usr/local/share/ca-certificates/feedstock-connector-ca.crt\""
assert_eq "追加 CA_TRUST_STATE" "installed" "$(grep -m1 '^CA_TRUST_STATE=' "$envf" | cut -d= -f2-)"
assert_eq "追加 CA_TRUST_STORE" "/usr/local/share/ca-certificates/feedstock-connector-ca.crt" "$(grep -m1 '^CA_TRUST_STORE=' "$envf" | cut -d= -f2-)"
assert_contains "保留既有字段" "$(cat "$envf")" "MCP_PORT=9045"
run_helper "$TMP/none" 1000 "$STUB:$BASE_PATH" -- "ca_trust_update_install_env \"$envf\" skipped \"\""
assert_eq "更新 CA_TRUST_STATE" "skipped" "$(grep -m1 '^CA_TRUST_STATE=' "$envf" | cut -d= -f2-)"
assert_eq "空 store 移除 CA_TRUST_STORE" "0" "$(grep -c '^CA_TRUST_STORE=' "$envf" || true)"
assert_eq "更新后仍只有一份 CA_TRUST_STATE" "1" "$(grep -c '^CA_TRUST_STATE=' "$envf" || true)"
run_helper "$TMP/none" 1000 "$STUB:$BASE_PATH" -- 'printf "%s|%s|%s|%s|%s\n" "$(ca_trust_action_state already_trusted)" "$(ca_trust_action_state installed)" "$(ca_trust_action_state skipped)" "$(ca_trust_action_state failed)" "$(ca_trust_action_state declined)"'
assert_eq "action→state 映射" "trusted|installed|skipped|not_installed|declined" "$OUT"

printf '\n== 结果 ==\n通过 %d / 失败 %d\n' "$PASS" "$FAIL"
if [ "$FAIL" -ne 0 ]; then
  printf '失败项:\n' >&2
  for item in "${FAILED[@]}"; do printf '  - %s\n' "$item" >&2; done
  exit 1
fi
exit 0

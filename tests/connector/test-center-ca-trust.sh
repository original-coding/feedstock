#!/usr/bin/env bash
# 中心安装器部署 CA 系统信任分支测试（scripts/install-center.sh 的信任流程）。
#
# 安装器不可直接 source，本测试用显式标记从脚本提取「信任函数」块（center_trust_*），
# 在隔离 fake root 与 PATH stub 下运行，覆盖：
#   --trust-system-ca 安装成功/失败/无权限、root 直装、交互默认是/拒绝/EOF、
#   --no-trust-system-ca 真正跳过检查、CA 缺失、install.env 字段（CA_TRUST_STATE/CA_TRUST_STORE）。
#
# 全程只写临时 fake root，不读写真实 /etc、/usr 或系统信任库；不访问网络。
#
# 用法（仓库根目录）：
#   bash tests/connector/test-center-ca-trust.sh

set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/../.." && pwd -P)"
INSTALLER="$ROOT/scripts/install-center.sh"

for c in bash openssl awk sed head tr mktemp rm cp chmod mkdir ln; do
  command -v "$c" >/dev/null 2>&1 || { echo "missing required command: $c" >&2; exit 1; }
done
[ -f "$INSTALLER" ] || { echo "missing installer: $INSTALLER" >&2; exit 1; }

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
    *) fail "$name" "missing <$needle> in: $(printf '%s' "$hay" | head -c 500)" ;;
  esac
}
assert_not_contains() {
  local name="$1" hay="$2" needle="$3"
  case "$hay" in
    *"$needle"*) fail "$name" "unexpected <$needle> in: $(printf '%s' "$hay" | head -c 500)" ;;
    *) pass "$name" ;;
  esac
}
assert_file() {
  local name="$1" path="$2"
  if [ -f "$path" ]; then pass "$name"; else fail "$name" "missing file: $path"; fi
}
assert_absent() {
  local name="$1" path="$2"
  if [ ! -e "$path" ] && [ ! -L "$path" ]; then pass "$name"; else fail "$name" "unexpected path: $path"; fi
}

mkdir -p "$ROOT/tmp"
TMP="$(mktemp -d "$ROOT/tmp/center-ca-trust-test.XXXXXX")"
cleanup() {
  chmod -R u+rwX "$TMP" 2>/dev/null || true
  rm -rf -- "$TMP"
}
trap cleanup EXIT

SYS_TMP="$TMP/sys-tmp"; mkdir -p "$SYS_TMP"
WORK="$TMP/work"; mkdir -p "$WORK"
HOME_DIR="$TMP/home"; mkdir -p "$HOME_DIR"
BASE_PATH="$PATH"
STUB_BIN="$TMP/stub-bin"; mkdir -p "$STUB_BIN"
FAKE_OPENSSL_LOG="$TMP/openssl.log"; : >"$FAKE_OPENSSL_LOG"
FAKE_SUDO_LOG="$TMP/sudo.log"; : >"$FAKE_SUDO_LOG"
FAKE_SUDO_FAIL_FILE="$TMP/sudo-fail"

# --- 提取安装器中的信任函数块（显式测试接缝，见 install-center.sh 标记） ---
FUNCS="$TMP/center-trust-funcs.sh"
awk '
  /# --- center trust test seam begin/ { inside = 1; next }
  /# --- center trust test seam end/ { inside = 0; next }
  inside { print }
' "$INSTALLER" >"$FUNCS"
if [ -s "$FUNCS" ]; then
  pass "从 install-center.sh 提取信任函数块"
else
  fail "从 install-center.sh 提取信任函数块" "missing test seam markers"
fi
bash -n "$FUNCS" 2>"$TMP/funcs.err" && pass "提取的信任函数块语法正确" || fail "提取的信任函数块语法正确" "$(head -c 300 "$TMP/funcs.err")"

# --- 测试 CA 与 fake 命令 ---
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$TMP/ca.key" -out "$TMP/ca.crt" \
  -days 2 -subj '/CN=Center Installer Trust Test CA' -addext 'basicConstraints=critical,CA:TRUE' >/dev/null 2>&1 \
  || { echo "failed to generate test CA" >&2; exit 1; }
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$TMP/other.key" -out "$TMP/other.crt" \
  -days 2 -subj '/CN=Other Center Test CA' -addext 'basicConstraints=critical,CA:TRUE' >/dev/null 2>&1 \
  || { echo "failed to generate other CA" >&2; exit 1; }
CA_CRT="$TMP/ca.crt"; OTHER_CRT="$TMP/other.crt"
CA_FP="$(openssl x509 -in "$CA_CRT" -outform DER 2>/dev/null | sha256sum | awk '{print $1}')"

cat >"$STUB_BIN/sudo" <<'SH'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"${FAKE_SUDO_LOG:-/dev/null}"
while [ "${1:-}" = "-n" ]; do shift; done
if [ -n "${FAKE_SUDO_FAIL_FILE:-}" ] && [ -f "$FAKE_SUDO_FAIL_FILE" ]; then
  echo "sudo: a password is required" >&2
  exit 1
fi
exec "$@"
SH
cat >"$STUB_BIN/install" <<'SH'
#!/usr/bin/env bash
mode=""; src=""; dst=""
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
cat >"$STUB_BIN/update-ca-certificates" <<'SH'
#!/usr/bin/env bash
root="${CONNECTOR_CA_TRUST_ROOT:-}"
[ -n "$root" ] || exit 1
anchor="$root/usr/local/share/ca-certificates/feedstock-test-deploy-ca.crt"
bundle="$root/etc/ssl/certs/ca-certificates.crt"
[ -f "$anchor" ] || exit 1
cat "$anchor" >>"$bundle"
SH
REAL_OPENSSL="$(command -v openssl)"
cat >"$STUB_BIN/openssl" <<SH
#!/usr/bin/env bash
printf '%s\n' "\$*" >>"$FAKE_OPENSSL_LOG"
exec "$REAL_OPENSSL" "\$@"
SH
chmod 0755 "$STUB_BIN/sudo" "$STUB_BIN/install" "$STUB_BIN/update-ca-certificates" "$STUB_BIN/openssl"

# 无 sudo 的最小 PATH（验证“无权限”分支）：只放信任流程需要的命令，不放 sudo。
NOSUDO_BIN="$TMP/nosudo-bin"; mkdir -p "$NOSUDO_BIN"
ln -sf "$(command -v bash)" "$NOSUDO_BIN/bash"
for c in sed head tr awk mktemp rm; do
  ln -sf "$(command -v "$c")" "$NOSUDO_BIN/$c"
done
ln -sf "$REAL_OPENSSL" "$NOSUDO_BIN/openssl"
ln -sf "$STUB_BIN/update-ca-certificates" "$NOSUDO_BIN/update-ca-certificates"

make_root() { # root bundle: ca|other
  local root="$1" which="$2"
  rm -rf "$root"
  mkdir -p "$root/etc/ssl/certs" "$root/usr/local/share/ca-certificates"
  printf 'ID=ubuntu\n' >"$root/etc/os-release"
  if [ "$which" = "ca" ]; then cp -f "$CA_CRT" "$root/etc/ssl/certs/ca-certificates.crt"; else cp -f "$OTHER_CRT" "$root/etc/ssl/certs/ca-certificates.crt"; fi
}

RUNNER="$TMP/run-handler.sh"
cat >"$RUNNER" <<'SH'
#!/usr/bin/env bash
set -uo pipefail
. "$FUNCS"
log() { :; }
center_trust_handle "$1"
printf 'ACTION=%s\n' "$TRUST_ACTION"
printf 'STATE=%s\n' "$TRUST_INFO_STATE"
printf 'STORE=%s\n' "$TRUST_STORE_STATE"
printf 'SUMMARY=%s\n' "$TRUST_SUMMARY"
printf 'MANUAL=%s\n' "${CT_MANUAL:-}"
SH
chmod 0755 "$RUNNER"

get_field() { printf '%s\n' "$1" | sed -n "s/^$2=//p" | head -n1; }

# run_case <root> <euid> <mode> <non_interactive> <path> [stdin-file] [ca-file]
run_case() {
  local root="$1" euid="$2" mode="$3" ni="$4" path="$5" input="${6:-/dev/null}" ca="${7:-$CA_CRT}"
  local out err rc
  out="$(cd "$WORK" && env -i \
    PATH="$path" HOME="$HOME_DIR" TMPDIR="$SYS_TMP" LANG=C.utf8 \
    FUNCS="$FUNCS" \
    CONNECTOR_CA_TRUST_ROOT="$root" \
    CONNECTOR_CA_TRUST_EUID="$euid" \
    EFFECTIVE_TRUST_MODE="$mode" \
    NON_INTERACTIVE="$ni" \
    EFFECTIVE_PROJECT="feedstock-test" \
    TMP_WORK="$WORK" \
    FAKE_SUDO_LOG="$FAKE_SUDO_LOG" \
    FAKE_SUDO_FAIL_FILE="$FAKE_SUDO_FAIL_FILE" \
    FAKE_OPENSSL_LOG="$FAKE_OPENSSL_LOG" \
    bash "$RUNNER" "$ca" <"$input" 2>"$TMP/case.err")"
  rc=$?
  RUN_OUT="$out"
  RUN_ERR="$(cat "$TMP/case.err")"
  RUN_RC=$rc
}

section "静态约束与测试接缝"
assert_contains "安装器保留信任测试接缝标记" "$(cat "$INSTALLER")" "# --- center trust test seam begin"
assert_not_contains "安装器不再写入 CA_TRUST_INSTALLED" "$(cat "$INSTALLER")" "CA_TRUST_INSTALLED"
assert_not_contains "安装器不再写入 CA_TRUST_FILE" "$(cat "$INSTALLER")" "CA_TRUST_FILE"
assert_contains "安装器写入统一字段 CA_TRUST_STATE" "$(cat "$INSTALLER")" "CA_TRUST_STATE="
assert_contains "安装器写入统一字段 CA_TRUST_STORE" "$(cat "$INSTALLER")" "CA_TRUST_STORE="

section "显式 --trust-system-ca：非 root 使用 sudo -n 安装并复检"
ROOT_OK="$TMP/root-ok"; make_root "$ROOT_OK" other
: >"$FAKE_SUDO_LOG"; : >"$FAKE_OPENSSL_LOG"
run_case "$ROOT_OK" 1000 yes 1 "$STUB_BIN:$BASE_PATH"
ANCHOR_OK="$ROOT_OK/usr/local/share/ca-certificates/feedstock-test-deploy-ca.crt"
assert_eq "成功分支函数退出 0" "0" "$RUN_RC"
assert_eq "成功分支 action=installed" "installed" "$(get_field "$RUN_OUT" ACTION)"
assert_eq "成功分支 state=installed" "installed" "$(get_field "$RUN_OUT" STATE)"
assert_eq "成功分支 store=锚文件路径" "$ANCHOR_OK" "$(get_field "$RUN_OUT" STORE)"
assert_contains "成功分支摘要报告已安装" "$(get_field "$RUN_OUT" SUMMARY)" "已安装"
assert_eq "成功分支无手工命令" "" "$(get_field "$RUN_OUT" MANUAL)"
assert_file "成功分支写入 fake root 锚文件" "$ANCHOR_OK"
assert_eq "成功分支锚文件内容为部署 CA" "$(cat "$CA_CRT")" "$(cat "$ANCHOR_OK")"
assert_contains "成功分支 fake root bundle 已更新" "$(cat "$ROOT_OK/etc/ssl/certs/ca-certificates.crt")" "$(sed -n '2p' "$CA_CRT")"
assert_contains "成功分支非 root 使用 sudo -n" "$(cat "$FAKE_SUDO_LOG")" "-n install -m 0644"
assert_not_contains "成功分支不调用真实宿主路径" "$(cat "$FAKE_SUDO_LOG")" "/etc/ssl/certs/ca-certificates.crt"
assert_contains "成功分支在 fake root 外无锚文件写入" "$(get_field "$RUN_OUT" STORE)" "$TMP/root-ok/"

section "显式 --trust-system-ca：安装失败 / 无权限"
ROOT_FAIL="$TMP/root-fail"; make_root "$ROOT_FAIL" other
: >"$FAKE_SUDO_LOG"; : >"$FAKE_SUDO_FAIL_FILE"
run_case "$ROOT_FAIL" 1000 yes 1 "$STUB_BIN:$BASE_PATH"
assert_eq "sudo 失败分支函数退出 0（不阻塞）" "0" "$RUN_RC"
assert_eq "sudo 失败分支 action=failed" "failed" "$(get_field "$RUN_OUT" ACTION)"
assert_eq "sudo 失败分支 state=not_installed" "not_installed" "$(get_field "$RUN_OUT" STATE)"
assert_contains "sudo 失败分支摘要如实未安装" "$(get_field "$RUN_OUT" SUMMARY)" "未安装"
assert_contains "sudo 失败分支给出手工命令" "$(get_field "$RUN_OUT" MANUAL)" "sudo install -m 0644"
assert_contains "sudo 失败分支手工命令指向 fake root" "$(get_field "$RUN_OUT" MANUAL)" "$ROOT_FAIL/usr/local/share/ca-certificates/feedstock-test-deploy-ca.crt"
assert_absent "sudo 失败分支不写锚文件" "$ROOT_FAIL/usr/local/share/ca-certificates/feedstock-test-deploy-ca.crt"
assert_contains "sudo 失败分支尝试 sudo -n" "$(cat "$FAKE_SUDO_LOG")" "-n install -m 0644"
rm -f "$FAKE_SUDO_FAIL_FILE"

ROOT_NOPERM="$TMP/root-noperm"; make_root "$ROOT_NOPERM" other
: >"$FAKE_SUDO_LOG"
run_case "$ROOT_NOPERM" 1000 yes 1 "$NOSUDO_BIN"
assert_eq "无 sudo 分支 action=failed" "failed" "$(get_field "$RUN_OUT" ACTION)"
assert_eq "无 sudo 分支 state=not_installed" "not_installed" "$(get_field "$RUN_OUT" STATE)"
assert_contains "无 sudo 分支说明需要 root 或 sudo" "$(get_field "$RUN_OUT" SUMMARY)" "需要 root 或 sudo"
assert_contains "无 sudo 分支给出手工命令" "$(get_field "$RUN_OUT" MANUAL)" "sudo install -m 0644"
assert_absent "无 sudo 分支不写锚文件" "$ROOT_NOPERM/usr/local/share/ca-certificates/feedstock-test-deploy-ca.crt"

section "显式 --trust-system-ca：root 直装（fake root/PATH）"
ROOT_ROOT="$TMP/root-root"; make_root "$ROOT_ROOT" other
: >"$FAKE_SUDO_LOG"
run_case "$ROOT_ROOT" 0 yes 1 "$STUB_BIN:$BASE_PATH"
ANCHOR_ROOT="$ROOT_ROOT/usr/local/share/ca-certificates/feedstock-test-deploy-ca.crt"
assert_eq "root 分支 action=installed" "installed" "$(get_field "$RUN_OUT" ACTION)"
assert_eq "root 分支 state=installed" "installed" "$(get_field "$RUN_OUT" STATE)"
assert_file "root 分支写入 fake root 锚文件" "$ANCHOR_ROOT"
assert_eq "root 分支不调用 sudo" "" "$(cat "$FAKE_SUDO_LOG")"
assert_contains "root 分支更新 fake root bundle" "$(cat "$ROOT_ROOT/etc/ssl/certs/ca-certificates.crt")" "$(sed -n '2p' "$CA_CRT")"

section "交互默认是 / 拒绝 / EOF"
ROOT_YES="$TMP/root-interactive-yes"; make_root "$ROOT_YES" other
: >"$FAKE_SUDO_LOG"
printf '\n' >"$TMP/answer-enter"
run_case "$ROOT_YES" 1000 auto 0 "$STUB_BIN:$BASE_PATH" "$TMP/answer-enter"
assert_eq "交互空回车默认是 → installed" "installed" "$(get_field "$RUN_OUT" ACTION)"
assert_contains "交互默认是提示 [Y/n]" "$RUN_ERR" "[Y/n]"
assert_file "交互默认是写入锚文件" "$ROOT_YES/usr/local/share/ca-certificates/feedstock-test-deploy-ca.crt"
assert_contains "交互默认是使用可输密码 sudo（无 -n）" "$(cat "$FAKE_SUDO_LOG")" "install -m 0644"
assert_not_contains "交互默认是不强制 sudo -n" "$(cat "$FAKE_SUDO_LOG")" "-n install"

ROOT_NO="$TMP/root-interactive-no"; make_root "$ROOT_NO" other
: >"$FAKE_SUDO_LOG"
printf 'n\n' >"$TMP/answer-n"
run_case "$ROOT_NO" 1000 auto 0 "$STUB_BIN:$BASE_PATH" "$TMP/answer-n"
assert_eq "交互回答 n → declined" "declined" "$(get_field "$RUN_OUT" ACTION)"
assert_eq "交互回答 n → state declined" "declined" "$(get_field "$RUN_OUT" STATE)"
assert_contains "交互拒绝摘要如实未安装" "$(get_field "$RUN_OUT" SUMMARY)" "未安装"
assert_contains "交互拒绝给出手工命令" "$(get_field "$RUN_OUT" MANUAL)" "sudo install -m 0644"
assert_eq "交互拒绝不调用 sudo" "" "$(cat "$FAKE_SUDO_LOG")"
assert_absent "交互拒绝不写锚文件" "$ROOT_NO/usr/local/share/ca-certificates/feedstock-test-deploy-ca.crt"

ROOT_EOF="$TMP/root-interactive-eof"; make_root "$ROOT_EOF" other
: >"$FAKE_SUDO_LOG"
run_case "$ROOT_EOF" 1000 auto 0 "$STUB_BIN:$BASE_PATH" /dev/null
assert_eq "交互 EOF → declined" "declined" "$(get_field "$RUN_OUT" ACTION)"
assert_contains "交互 EOF 摘要说明未读取到确认输入" "$(get_field "$RUN_OUT" SUMMARY)" "未读取到确认输入（EOF 或读取失败）"
assert_contains "交互 EOF 给出手工命令" "$(get_field "$RUN_OUT" MANUAL)" "sudo install -m 0644"
assert_eq "交互 EOF 不调用 sudo" "" "$(cat "$FAKE_SUDO_LOG")"
assert_absent "交互 EOF 不写锚文件" "$ROOT_EOF/usr/local/share/ca-certificates/feedstock-test-deploy-ca.crt"

section "--no-trust-system-ca：真正跳过检查与安装"
# root 中 CA 实际已受信任；若仍执行检查会报告 trusted；正确实现必须跳过检查并报告 skipped。
ROOT_SKIP="$TMP/root-skip"; make_root "$ROOT_SKIP" ca
: >"$FAKE_SUDO_LOG"; : >"$FAKE_OPENSSL_LOG"
run_case "$ROOT_SKIP" 1000 no 1 "$STUB_BIN:$BASE_PATH"
assert_eq "--no-trust-system-ca action=skipped" "skipped" "$(get_field "$RUN_OUT" ACTION)"
assert_eq "--no-trust-system-ca state=skipped" "skipped" "$(get_field "$RUN_OUT" STATE)"
assert_contains "--no-trust-system-ca 摘要说明已跳过" "$(get_field "$RUN_OUT" SUMMARY)" "已跳过"
assert_contains "--no-trust-system-ca 摘要说明未检查" "$(get_field "$RUN_OUT" SUMMARY)" "未检查系统信任"
assert_not_contains "--no-trust-system-ca 不输出已信任" "$(get_field "$RUN_OUT" SUMMARY)" "已信任"
assert_not_contains "--no-trust-system-ca 不输出已安装" "$(get_field "$RUN_OUT" SUMMARY)" "已安装"
assert_eq "--no-trust-system-ca 不调用 openssl 检查" "" "$(cat "$FAKE_OPENSSL_LOG")"
assert_eq "--no-trust-system-ca 不调用 sudo" "" "$(cat "$FAKE_SUDO_LOG")"
assert_absent "--no-trust-system-ca 不写锚文件" "$ROOT_SKIP/usr/local/share/ca-certificates/feedstock-test-deploy-ca.crt"
assert_contains "--no-trust-system-ca 给出手工命令" "$(get_field "$RUN_OUT" MANUAL)" "sudo install -m 0644"

section "CA 缺失"
run_case "$TMP/no-such-root" 1000 auto 1 "$STUB_BIN:$BASE_PATH" /dev/null "$TMP/missing-ca.crt"
assert_eq "CA 缺失 action=missing" "missing" "$(get_field "$RUN_OUT" ACTION)"
assert_eq "CA 缺失 state=missing" "missing" "$(get_field "$RUN_OUT" STATE)"
assert_contains "CA 缺失摘要说明系统信任模式/无本地 CA" "$(get_field "$RUN_OUT" SUMMARY)" "系统信任模式或无本地 CA 文件"
assert_eq "CA 缺失不调用 sudo" "" "$(cat "$FAKE_SUDO_LOG")"

section "install.env 字段映射（CA_TRUST_STATE / CA_TRUST_STORE）"
map_env() { printf 'CA_TRUST_STATE=%s\nCA_TRUST_STORE=%s\n' "$(get_field "$1" STATE)" "$(get_field "$1" STORE)"; }
ROOT_MAP="$TMP/root-map"; make_root "$ROOT_MAP" other
run_case "$ROOT_MAP" 1000 yes 1 "$STUB_BIN:$BASE_PATH"
MAP_INSTALLED="$(map_env "$RUN_OUT")"
assert_contains "installed 映射 CA_TRUST_STATE=installed" "$MAP_INSTALLED" "CA_TRUST_STATE=installed"
assert_contains "installed 映射 CA_TRUST_STORE=锚文件" "$MAP_INSTALLED" "CA_TRUST_STORE=$ROOT_MAP/usr/local/share/ca-certificates/feedstock-test-deploy-ca.crt"
run_case "$ROOT_SKIP" 1000 no 1 "$STUB_BIN:$BASE_PATH"
MAP_SKIPPED="$(map_env "$RUN_OUT")"
assert_contains "skipped 映射 CA_TRUST_STATE=skipped" "$MAP_SKIPPED" "CA_TRUST_STATE=skipped"
assert_contains "skipped 映射 CA_TRUST_STORE=目标锚文件" "$MAP_SKIPPED" "CA_TRUST_STORE=$ROOT_SKIP/usr/local/share/ca-certificates/feedstock-test-deploy-ca.crt"
assert_no_old_fields="$(grep -cE '^CA_TRUST_(INSTALLED|FILE)=' <<<"$MAP_INSTALLED$MAP_SKIPPED" || true)"
assert_eq "映射结果不含旧字段" "0" "$assert_no_old_fields"

printf '\n== 结果 ==\n'
printf '通过 %d / 失败 %d\n' "$PASS" "$FAIL"
if [ "$FAIL" -ne 0 ]; then
  printf '失败用例:\n' >&2
  for item in "${FAILED[@]}"; do printf '  - %s\n' "$item" >&2; done
  exit 1
fi
exit 0

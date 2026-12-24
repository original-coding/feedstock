#!/usr/bin/env bash
# tests/connector/test-global-cli.sh
#
# 全局 CLI dispatcher、Linux 安装辅助与 Windows 全局 CLI 模板的自动化测试。
# 仅依赖 bash + coreutils；不访问网络、不启动 Docker/中心、不触碰人工验收环境。
# 所有临时文件位于仓库 tmp/ 下，脚本结束时清理。
#
# 用法：
#   bash tests/connector/test-global-cli.sh
#
# 覆盖：
#   - 帮助/版本/退出码（中文、示例、--home/--json、未知命令/参数=2）
#   - 实例选择顺序（--home > FEEDSTOCK_CONNECTOR_HOME > 指针 > 默认目录）、指针权限与校验
#   - 命令转发与退出码透传、--json stdout 纯净、use/非法安装拒绝
#   - 全局 CLI 安装辅助：目标/冲突/--cli-dir/--force-cli/PATH 提示/指针/版本占位符
#   - Windows .cmd/.ps1 模板静态断言（CRLF、编码、marker、命令与转发、帮助内容）
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
TEMPLATE="$ROOT/scripts/connector-cli.sh"
HELPER="$ROOT/scripts/connector-cli-install.sh"
WIN_DIR="$ROOT/src/connector/windows"
WIN_CMD="$WIN_DIR/feedstock-connector-cli.cmd"
WIN_PS1="$WIN_DIR/feedstock-connector-cli.ps1"
BASE_PATH="$PATH"

mkdir -p "$ROOT/tmp"
TMP="$(mktemp -d "$ROOT/tmp/connector-global-cli-test.XXXXXX")"
cleanup() { rm -rf "$TMP"; }
trap cleanup EXIT

T_HOME="$TMP/home"
T_WORK="$TMP/work"
T_BASE_PATH="$BASE_PATH"
mkdir -p "$T_HOME" "$T_WORK"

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
assert_rc() {
  local name="$1" want="$2"
  if [ "$RC" -eq "$want" ]; then pass "$name"; else fail "$name" "expected exit $want, got $RC; stderr: $(printf '%s' "$ERR" | head -c 400)"; fi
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
assert_mode() {
  local name="$1" path="$2" want="$3" got
  got="$(stat -c '%a' "$path" 2>/dev/null || true)"
  if [ "$got" = "$want" ]; then pass "$name"; else fail "$name" "expected mode $want, got <$got> for $path"; fi
}

# run_cli <cwd> <command...>：捕获 OUT / ERR / RC。
run_cli() {
  local cwd="$1"
  shift
  local out="$TMP/.out" err="$TMP/.err"
  ( cd "$cwd" && "$@" ) >"$out" 2>"$err"
  RC=$?
  OUT="$(cat "$out")"
  ERR="$(cat "$err")"
}

assert_crlf() {
  local name="$1" file="$2" lf cr
  lf="$(LC_ALL=C tr -cd '\n' <"$file" 2>/dev/null | wc -c | tr -d ' ')"
  cr="$(LC_ALL=C tr -cd '\r' <"$file" 2>/dev/null | wc -c | tr -d ' ')"
  if [ "${lf:-0}" -gt 0 ] && [ "$lf" = "$cr" ]; then pass "$name"; else fail "$name" "LF=$lf CR=$cr（应为 CRLF）"; fi
}
assert_ascii_only() {
  local name="$1" file="$2"
  if LC_ALL=C tr -d '\r\n' <"$file" 2>/dev/null | LC_ALL=C grep -q '[^ -~]'; then
    fail "$name" "包含非 ASCII 字符"
  else
    pass "$name"
  fi
}
assert_utf8_bom() {
  local name="$1" file="$2" bom
  bom="$(head -c 3 "$file" 2>/dev/null | od -An -tx1 | tr -d ' \n')"
  if [ "$bom" = "efbbbf" ]; then pass "$name"; else fail "$name" "缺少 UTF-8 BOM（实际字节 $bom）"; fi
}

# run_cli_in <stdin-file> <cwd> <command...>：带 stdin 重定向运行并捕获 OUT / ERR / RC。
run_cli_in() {
  local in="$1" cwd="$2"
  shift 2
  local out="$TMP/.out" err="$TMP/.err"
  ( cd "$cwd" && "$@" ) <"$in" >"$out" 2>"$err"
  RC=$?
  OUT="$(cat "$out")"
  ERR="$(cat "$err")"
}

# run_pty <input> <cwd> <command...>：用伪 TTY 运行（需 util-linux script；缺失时调用方跳过）。
# 输出同时包含 stdout/stderr（合并到 OUT）；RC 为子命令退出码（script -e）。
run_pty() {
  local input="$1" cwd="$2"
  shift 2
  local cmd="" a out="$TMP/.out" err="$TMP/.err"
  for a in "$@"; do cmd+="$(printf '%q' "$a") "; done
  ( cd "$cwd" && printf '%s' "$input" | script -qec "$cmd" /dev/null ) >"$out" 2>"$err"
  RC=$?
  OUT="$(cat "$out")"
  ERR="$(cat "$err")"
}

# 每个场景前清理环境变量，避免相互影响。
reset_env() {
  export HOME="$T_HOME"
  export PATH="$T_BASE_PATH"
  unset XDG_CONFIG_HOME FEEDSTOCK_CONNECTOR_HOME 2>/dev/null || true
  mkdir -p "$T_HOME" "$T_WORK"
}

# 构造一个合法的伪造安装目录（install.env + 可执行 connector.sh stub）。
# 用法：make_install <dir> [kind] [version] [id]
make_install() {
  local dir="$1" kind="${2:-standalone}" version="${3:-1.0.0}" id="${4:-$(basename "$dir")}"
  mkdir -p "$dir"
  cat >"$dir/install.env" <<EOF
# test install
INSTALL_FORMAT=1
INSTALL_KIND=$kind
INSTALL_DIR=$dir
SOURCE_VERSION=$version
EOF
  cat >"$dir/connector.sh" <<EOF
#!/usr/bin/env bash
# stub instance control entry for $id
if [ "\${1:-}" = "status" ] && [ "\${2:-}" = "--json" ]; then
  printf '{"install":"%s","command":"status"}\\n' "$id"
  exit 0
fi
if [ "\${1:-}" = "info" ] && [ "\${2:-}" = "--json" ]; then
  printf '{"install":"%s","command":"info"}\\n' "$id"
  exit 0
fi
if [ "\${1:-}" = "start" ]; then printf 'CONTROL_INSTALL=%s\\n' "$id"; exit 7; fi
if [ "\${1:-}" = "stop" ]; then printf 'CONTROL_INSTALL=%s\\n' "$id"; exit 5; fi
if [ "\${1:-}" = "restart" ]; then printf 'CONTROL_INSTALL=%s\\n' "$id"; exit 6; fi
printf 'CONTROL_INSTALL=%s\\n' "$id"
i=0
for a in "\$@"; do printf 'CONTROL_ARG[%s]=<%s>\\n' "\$i" "\$a"; i=\$((i + 1)); done
exit 0
EOF
  chmod 0755 "$dir/connector.sh"
}

# 复制模板到指定路径（未替换版本占位符），可选替换版本。
copy_template() {
  local dest="$1" ver="${2:-}"
  mkdir -p "$(dirname "$dest")"
  if [ -n "$ver" ]; then
    sed "s/@FEEDSTOCK_CONNECTOR_VERSION@/$ver/g" "$TEMPLATE" >"$dest"
  else
    cp "$TEMPLATE" "$dest"
  fi
  chmod 0755 "$dest"
}

# 在 CLI 目录写入 agent 工具 stub；全局 CLI 的 download/ingest 必须委托同目录工具。
write_agent_stub() {
  local dir="$1" name="$2" tool="$3"
  mkdir -p "$dir"
  cat >"$dir/$name" <<EOF
#!/usr/bin/env bash
printf 'AGENT_TOOL=%s\n' "$tool"
i=0
for a in "\$@"; do printf 'AGENT_ARG[%s]=<%s>\n' "\$i" "\$a"; i=\$((i + 1)); done
exit 0
EOF
  chmod 0755 "$dir/$name"
}

CMD_LIST=(status info setup start stop restart ingest download mcp ca logs use uninstall help)

reset_env
CLI_DIR="$TMP/cli"
CLI_UNREPLACED="$CLI_DIR/feedstock-connector"
CLI_VERSIONED="$TMP/cli-versioned/feedstock-connector"
copy_template "$CLI_UNREPLACED"
copy_template "$CLI_VERSIONED" "1.2.3"
write_agent_stub "$TMP/cli" feedstock-connector-download download
write_agent_stub "$TMP/cli" feedstock-connector-ingest ingest
write_agent_stub "$TMP/cli-versioned" feedstock-connector-download download
write_agent_stub "$TMP/cli-versioned" feedstock-connector-ingest ingest

# ---------------------------------------------------------------------------
section "帮助 / 版本 / 退出码"
# ---------------------------------------------------------------------------

run_cli "$T_WORK" "$CLI_UNREPLACED"
assert_rc "无参数显示总帮助并退出 0" 0
assert_contains "总帮助为中文" "$OUT" "用法:"
assert_contains "总帮助含示例" "$OUT" "常用示例"
assert_contains "总帮助说明 --home" "$OUT" "--home"
assert_contains "总帮助说明 --json" "$OUT" "--json"
assert_contains "总帮助列出 ingest" "$OUT" "ingest --request"
assert_contains "总帮助列出 uninstall" "$OUT" "uninstall"
assert_eq "总帮助不写 stderr" "" "$ERR"

run_cli "$T_WORK" "$CLI_UNREPLACED" --help
assert_rc "--help 退出 0" 0
assert_contains "--help 输出使用说明" "$OUT" "用法:"

run_cli "$T_WORK" "$CLI_UNREPLACED" -h
assert_rc "-h 退出 0" 0
assert_contains "-h 输出使用说明" "$OUT" "常用示例"

run_cli "$T_WORK" "$CLI_UNREPLACED" help
assert_rc "help 退出 0" 0
assert_contains "help 输出总帮助" "$OUT" "全局参数"

for c in "${CMD_LIST[@]}"; do
  run_cli "$T_WORK" "$CLI_UNREPLACED" help "$c"
  assert_rc "help $c 退出 0" 0
  assert_contains "help $c 含用法" "$OUT" "用法: feedstock-connector $c"
  assert_contains "help $c 含示例" "$OUT" "示例"
  assert_contains "help $c 含 --home" "$OUT" "--home"
  assert_contains "help $c 含 --json" "$OUT" "--json"

  run_cli "$T_WORK" "$CLI_UNREPLACED" "$c" --help
  assert_rc "$c --help 退出 0" 0
  assert_contains "$c --help 含用法" "$OUT" "用法: feedstock-connector $c"
  assert_contains "$c --help 含示例" "$OUT" "示例"
done

for c in status setup ingest logs use uninstall; do
  run_cli "$T_WORK" "$CLI_UNREPLACED" "$c" -h
  assert_rc "$c -h 退出 0" 0
  assert_contains "$c -h 含用法" "$OUT" "用法: feedstock-connector $c"
done

run_cli "$T_WORK" "$CLI_UNREPLACED" help --help
assert_rc "help --help 退出 0" 0
assert_contains "help --help 含 help 用法" "$OUT" "用法: feedstock-connector help"

# 帮助不依赖实例：当前指针损坏时仍应可读。
BAD_PTR_HOME="$TMP/help-home"
mkdir -p "$BAD_PTR_HOME/.config/feedstock-connector"
chmod 0700 "$BAD_PTR_HOME/.config/feedstock-connector"
printf 'relative/path\n' >"$BAD_PTR_HOME/.config/feedstock-connector/current"
chmod 0600 "$BAD_PTR_HOME/.config/feedstock-connector/current"
run_cli "$T_WORK" env HOME="$BAD_PTR_HOME" "$CLI_UNREPLACED" --help
assert_rc "指针损坏时 --help 仍退出 0" 0
run_cli "$T_WORK" env HOME="$BAD_PTR_HOME" "$CLI_UNREPLACED" help status
assert_rc "指针损坏时 help status 仍退出 0" 0
run_cli "$T_WORK" env HOME="$BAD_PTR_HOME" "$CLI_UNREPLACED" status --help
assert_rc "指针损坏时 status --help 仍退出 0" 0

# 版本：已替换占位符。
run_cli "$T_WORK" "$CLI_VERSIONED" --version
assert_rc "已替换模板 --version 退出 0" 0
assert_eq "已替换模板 --version 输出版本" "feedstock-connector 1.2.3" "$OUT"

# 版本：未替换占位符时回退到所选实例 SOURCE_VERSION。
VER_INST="$TMP/ver-install"
make_install "$VER_INST" standalone "9.8.7" "ver"
reset_env
run_cli "$T_WORK" env FEEDSTOCK_CONNECTOR_HOME="$VER_INST" "$CLI_UNREPLACED" --version
assert_rc "未替换模板 --version（环境变量实例）退出 0" 0
assert_eq "未替换模板读取实例 SOURCE_VERSION" "feedstock-connector 9.8.7" "$OUT"
run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$VER_INST" --version
assert_rc "未替换模板 --version（--home）退出 0" 0
assert_eq "未替换模板 --home 读取 SOURCE_VERSION" "feedstock-connector 9.8.7" "$OUT"
run_cli "$T_WORK" "$CLI_UNREPLACED" --version --home "$VER_INST"
assert_rc "--version 后的 --home 退出 0" 0
assert_eq "--home 在 --version 之后仍生效" "feedstock-connector 9.8.7" "$OUT"

# --version 只接受全局 --home（及无副作用的 --json）；未知参数/多余命令参数退出 2。
run_cli "$T_WORK" "$CLI_UNREPLACED" --version --bogus
assert_rc "--version 未知参数退出 2" 2
assert_contains "--version 未知参数带提示" "$ERR" "--version"
assert_eq "--version 未知参数不写 stdout" "" "$OUT"
run_cli "$T_WORK" "$CLI_UNREPLACED" --version extra
assert_rc "--version 多余位置参数退出 2" 2
assert_contains "--version 多余位置参数带提示" "$ERR" "--help"
assert_eq "--version 多余位置参数不写 stdout" "" "$OUT"
run_cli "$T_WORK" "$CLI_UNREPLACED" --version --home "$VER_INST" extra
assert_rc "--version --home 后多余参数退出 2" 2
assert_eq "--version --home 后多余参数不写 stdout" "" "$OUT"

# 版本回退：当前实例指针指向的实例。
VER_HOME="$TMP/ver-pointer-home"
mkdir -p "$VER_HOME/.config/feedstock-connector"
chmod 700 "$VER_HOME/.config/feedstock-connector"
printf '%s\n' "$VER_INST" >"$VER_HOME/.config/feedstock-connector/current"
chmod 600 "$VER_HOME/.config/feedstock-connector/current"
run_cli "$T_WORK" env HOME="$VER_HOME" "$CLI_UNREPLACED" --version
assert_rc "未替换模板 --version（指针实例）退出 0" 0
assert_eq "未替换模板经指针读取 SOURCE_VERSION" "feedstock-connector 9.8.7" "$OUT"

# 版本：无任何实例时输出 unknown，且不报错。
reset_env
run_cli "$T_WORK" "$CLI_UNREPLACED" --version
assert_rc "无实例 --version 仍退出 0" 0
assert_eq "无实例 --version 输出 unknown" "feedstock-connector unknown" "$OUT"
assert_eq "无实例 --version 不写 stderr" "" "$ERR"

# 未知命令/参数退出 2。
reset_env
run_cli "$T_WORK" "$CLI_UNREPLACED" frobnicate
assert_rc "未知命令退出 2" 2
assert_contains "未知命令提示未知" "$ERR" "未知命令"
assert_not_contains "未知命令不写 stdout" "$OUT" "用法:"

run_cli "$T_WORK" "$CLI_UNREPLACED" --bogus
assert_rc "未知全局参数退出 2" 2
assert_contains "未知全局参数带提示" "$ERR" "--help"

run_cli "$T_WORK" "$CLI_UNREPLACED" --home
assert_rc "--home 缺参数退出 2" 2
run_cli "$T_WORK" "$CLI_UNREPLACED" --home=
assert_rc "--home= 空值退出 2" 2
run_cli "$T_WORK" "$CLI_UNREPLACED" --home "" status
assert_rc "--home 空字符串退出 2" 2

run_cli "$T_WORK" "$CLI_UNREPLACED" help frobnicate
assert_rc "help 未知命令退出 2" 2

run_cli "$T_WORK" "$CLI_UNREPLACED" status --bogus
assert_rc "status 未知参数退出 2" 2
run_cli "$T_WORK" "$CLI_UNREPLACED" status extra
assert_rc "status 多余位置参数退出 2" 2
run_cli "$T_WORK" "$CLI_UNREPLACED" start extra
assert_rc "start 多余参数退出 2" 2
run_cli "$T_WORK" "$CLI_UNREPLACED" --json start
assert_rc "--json 用于 start 退出 2" 2
assert_contains "--json 误用提示" "$ERR" "--json"
run_cli "$T_WORK" "$CLI_UNREPLACED" use --json "$VER_INST"
assert_rc "--json 用于 use 退出 2" 2
run_cli "$T_WORK" "$CLI_UNREPLACED" use
assert_rc "use 缺目标退出 2" 2
run_cli "$T_WORK" "$CLI_UNREPLACED" use "$VER_INST" "$VER_INST"
assert_rc "use 多余参数退出 2" 2
run_cli "$T_WORK" "$CLI_UNREPLACED" logs --lines
assert_rc "logs --lines 缺值退出 2" 2
run_cli "$T_WORK" "$CLI_UNREPLACED" logs --lines abc
assert_rc "logs --lines 非数字退出 2" 2
run_cli "$T_WORK" "$CLI_UNREPLACED" uninstall --bogus
assert_rc "uninstall 未知参数退出 2" 2
run_cli "$T_WORK" "$CLI_UNREPLACED" ingest
assert_rc "ingest 无参数退出 2" 2

# 帮助与版本不触发实例入口（stub 不应被调用）。
SPY_INST="$TMP/spy-install"
make_install "$SPY_INST" standalone "1.0.0" "spy"
reset_env
run_cli "$T_WORK" env FEEDSTOCK_CONNECTOR_HOME="$SPY_INST" "$CLI_UNREPLACED" setup --help
assert_rc "setup --help 不转发" 0
assert_not_contains "setup --help 未调用控制入口" "$OUT" "CONTROL_INSTALL"
run_cli "$T_WORK" env FEEDSTOCK_CONNECTOR_HOME="$SPY_INST" "$CLI_UNREPLACED" --help
assert_not_contains "全局 --help 未调用控制入口" "$OUT" "CONTROL_INSTALL"

# ---------------------------------------------------------------------------
section "实例选择顺序与当前实例指针"
# ---------------------------------------------------------------------------

reset_env
DEF_INST="$T_HOME/.local/share/feedstock-connector"
A_INST="$TMP/instances/alpha"
B_INST="$TMP/instances/beta"
C_INST="$TMP/instances/gamma"
D_INST="$TMP/instances/delta"
SPACE_INST="$TMP/instances/with space"
make_install "$DEF_INST" standalone "1.0.0" "default"
make_install "$A_INST" standalone "2.0.0" "alpha"
make_install "$B_INST" container "2.0.0" "beta"
make_install "$C_INST" standalone "2.0.0" "gamma"
make_install "$D_INST" standalone "2.0.0" "delta"
make_install "$SPACE_INST" standalone "2.0.0" "space"
BASE_PTR="$T_HOME/.config/feedstock-connector/current"

# 默认目录（无指针、无环境变量、无 --home）。
run_cli "$T_WORK" "$CLI_UNREPLACED" status
assert_rc "默认安装目录可被选择" 0
assert_contains "默认安装目录解析正确" "$OUT" "CONTROL_INSTALL=default"

# 指针写入：use 更新指针并设置 0700/0600。
run_cli "$T_WORK" "$CLI_UNREPLACED" use "$B_INST"
assert_rc "use 有效安装退出 0" 0
assert_contains "use 成功提示当前实例" "$OUT" "当前实例已设置为: $B_INST"
assert_contains "use 成功给出下一步" "$OUT" "feedstock-connector status"
assert_file "use 创建当前实例指针" "$BASE_PTR"
assert_eq "指针内容为绝对安装目录" "$B_INST" "$(cat "$BASE_PTR")"
assert_mode "指针目录权限 0700" "$T_HOME/.config/feedstock-connector" "700"
assert_mode "指针文件权限 0600" "$BASE_PTR" "600"

run_cli "$T_WORK" "$CLI_UNREPLACED" use "$B_INST/"
assert_rc "use 接受带尾斜杠的安装目录" 0
assert_eq "use 存储规范路径（去尾斜杠）" "$B_INST" "$(cat "$BASE_PTR")"

run_cli "$T_WORK" "$CLI_UNREPLACED" status
assert_rc "指针选择的实例可用" 0
assert_contains "指针覆盖默认目录" "$OUT" "CONTROL_INSTALL=beta"

# --home 覆盖环境变量，环境变量覆盖指针，指针覆盖默认目录。
run_cli "$T_WORK" env FEEDSTOCK_CONNECTOR_HOME="$C_INST" "$CLI_UNREPLACED" status
assert_rc "环境变量选择实例" 0
assert_contains "环境变量覆盖指针" "$OUT" "CONTROL_INSTALL=gamma"

run_cli "$T_WORK" env FEEDSTOCK_CONNECTOR_HOME="$C_INST" "$CLI_UNREPLACED" --home "$D_INST" status
assert_rc "--home 选择实例" 0
assert_contains "--home 覆盖环境变量与指针" "$OUT" "CONTROL_INSTALL=delta"

run_cli "$T_WORK" "$CLI_UNREPLACED" status --home "$A_INST"
assert_rc "命令后的 --home 生效" 0
assert_contains "命令后 --home 选择 alpha" "$OUT" "CONTROL_INSTALL=alpha"

run_cli "$T_WORK" env FEEDSTOCK_CONNECTOR_HOME="$C_INST" "$CLI_UNREPLACED" status --home="$D_INST"
assert_rc "--home=<目录> 生效" 0
assert_contains "--home= 覆盖环境变量" "$OUT" "CONTROL_INSTALL=delta"

run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$SPACE_INST" status
assert_rc "含空格的 --home 生效" 0
assert_contains "含空格的 --home 解析正确" "$OUT" "CONTROL_INSTALL=space"

# --home / 环境变量不改写当前指针。
assert_eq "临时选择后指针仍为 beta" "$B_INST" "$(cat "$BASE_PTR")"
run_cli "$T_WORK" env FEEDSTOCK_CONNECTOR_HOME="$C_INST" "$CLI_UNREPLACED" status
assert_eq "环境变量选择后指针仍为 beta" "$B_INST" "$(cat "$BASE_PTR")"

# --json 时 stdout 只输出 JSON，不混入提示。
run_cli "$T_WORK" "$CLI_UNREPLACED" status --json
assert_rc "status --json 退出 0" 0
assert_eq "status --json stdout 仅 JSON" '{"install":"beta","command":"status"}' "$OUT"
assert_eq "status --json 不写 stderr" "" "$ERR"
run_cli "$T_WORK" "$CLI_UNREPLACED" --json status
assert_rc "--json 在命令前可用" 0
assert_eq "--json 在命令前 stdout 仅 JSON" '{"install":"beta","command":"status"}' "$OUT"
run_cli "$T_WORK" "$CLI_UNREPLACED" info --json
assert_rc "info --json 退出 0" 0
assert_eq "info --json stdout 仅 JSON" '{"install":"beta","command":"info"}' "$OUT"
run_cli "$T_WORK" "$CLI_UNREPLACED" status --home "$A_INST" --json
assert_rc "--home 与 --json 组合退出 0" 0
assert_eq "--home 与 --json 组合仅输出 JSON" '{"install":"alpha","command":"status"}' "$OUT"

# 在任意工作目录（/）与通过 PATH 调用。
run_cli "/" "$CLI_UNREPLACED" --home "$A_INST" status
assert_rc "在任意工作目录运行" 0
assert_contains "在任意工作目录选中 alpha" "$OUT" "CONTROL_INSTALL=alpha"

PATH_BIN="$TMP/path-bin"
mkdir -p "$PATH_BIN"
copy_template "$PATH_BIN/feedstock-connector"
run_cli "$T_WORK" env PATH="$PATH_BIN:$T_BASE_PATH" feedstock-connector --home "$A_INST" status
assert_rc "通过 PATH 调用全局 CLI" 0
assert_contains "通过 PATH 调用选中 alpha" "$OUT" "CONTROL_INSTALL=alpha"

# --home 支持相对当前目录（仅临时选择；use 仍要求绝对路径）。
run_cli "$TMP/instances" "$CLI_UNREPLACED" status --home alpha
assert_rc "相对 --home 解析可用" 0
assert_contains "相对 --home 选中 alpha" "$OUT" "CONTROL_INSTALL=alpha"

# HOME 与 XDG_CONFIG_HOME 均未设置时无法确定默认安装目录/指针。
run_cli "$T_WORK" env -u HOME -u XDG_CONFIG_HOME "$CLI_UNREPLACED" status
assert_rc "HOME/XDG 未设置时退出 2" 2
assert_contains "HOME 未设置提示 --home" "$ERR" "--home"

# XDG_CONFIG_HOME 自定义指针位置。
reset_env
rm -rf "$T_HOME/.config"
export XDG_CONFIG_HOME="$TMP/xdg-custom"
run_cli "$T_WORK" "$CLI_UNREPLACED" use "$B_INST"
assert_rc "XDG_CONFIG_HOME 下 use 成功" 0
assert_file "XDG_CONFIG_HOME 下创建指针" "$TMP/xdg-custom/feedstock-connector/current"
assert_eq "XDG_CONFIG_HOME 指针内容正确" "$B_INST" "$(cat "$TMP/xdg-custom/feedstock-connector/current")"
run_cli "$T_WORK" "$CLI_UNREPLACED" status
assert_contains "XDG_CONFIG_HOME 指针生效" "$OUT" "CONTROL_INSTALL=beta"
assert_no_file "XDG_CONFIG_HOME 时不写默认 ~/.config 指针" "$BASE_PTR"
reset_env

# ---------------------------------------------------------------------------
section "use 校验与指针安全"
# ---------------------------------------------------------------------------

# 独立 HOME 场景：默认安装 + 可选指针。
new_home() {
  local name="$1"
  PTR_HOME="$TMP/homes/$name"
  rm -rf "$PTR_HOME"
  mkdir -p "$PTR_HOME"
  make_install "$PTR_HOME/.local/share/feedstock-connector" standalone "1.0.0" "default"
}
# 在 PTR_HOME 写入原始指针内容（默认 0700/0600）。
write_raw_pointer() {
  local content="$1" mode="${2:-600}"
  mkdir -p "$PTR_HOME/.config/feedstock-connector"
  chmod 700 "$PTR_HOME/.config/feedstock-connector"
  printf '%s' "$content" >"$PTR_HOME/.config/feedstock-connector/current"
  chmod "$mode" "$PTR_HOME/.config/feedstock-connector/current"
}

# 构造非法安装目录。
NOENV_DIR="$TMP/bad-installs/no-env"
mkdir -p "$NOENV_DIR"
printf '#!/usr/bin/env bash\nprintf "CONTROL_INSTALL=no-env\\n"\n' >"$NOENV_DIR/connector.sh"
chmod 0755 "$NOENV_DIR/connector.sh"

BADFMT_DIR="$TMP/bad-installs/bad-format"
mkdir -p "$BADFMT_DIR"
printf 'INSTALL_FORMAT=2\nINSTALL_KIND=standalone\n' >"$BADFMT_DIR/install.env"
printf '#!/usr/bin/env bash\nexit 0\n' >"$BADFMT_DIR/connector.sh"
chmod 0755 "$BADFMT_DIR/connector.sh"

BADKIND_DIR="$TMP/bad-installs/bad-kind"
mkdir -p "$BADKIND_DIR"
printf 'INSTALL_FORMAT=1\nINSTALL_KIND=weird\n' >"$BADKIND_DIR/install.env"
printf '#!/usr/bin/env bash\nexit 0\n' >"$BADKIND_DIR/connector.sh"
chmod 0755 "$BADKIND_DIR/connector.sh"

NOCTL_DIR="$TMP/bad-installs/no-control"
mkdir -p "$NOCTL_DIR"
printf 'INSTALL_FORMAT=1\nINSTALL_KIND=standalone\n' >"$NOCTL_DIR/install.env"

# use：非法目标被拒绝且不修改原指针。
new_home "use-invalid"
export HOME="$PTR_HOME"
run_cli "$T_WORK" "$CLI_UNREPLACED" use "$NOENV_DIR"
assert_rc "use 拒绝缺少 install.env 的目录" 2
assert_contains "use 缺少 install.env 有提示" "$ERR" "install.env"
assert_no_file "use 失败不创建指针" "$PTR_HOME/.config/feedstock-connector/current"

run_cli "$T_WORK" "$CLI_UNREPLACED" use "$A_INST"
assert_rc "use 先建立合法指针" 0
run_cli "$T_WORK" "$CLI_UNREPLACED" use "$BADFMT_DIR"
assert_rc "use 拒绝非法 INSTALL_FORMAT" 2
assert_contains "use 非法 INSTALL_FORMAT 提示" "$ERR" "INSTALL_FORMAT"
assert_eq "use 非法格式不修改原指针" "$A_INST" "$(cat "$PTR_HOME/.config/feedstock-connector/current")"

run_cli "$T_WORK" "$CLI_UNREPLACED" use "$BADKIND_DIR"
assert_rc "use 拒绝非法 INSTALL_KIND" 2
assert_contains "use 非法 INSTALL_KIND 提示" "$ERR" "INSTALL_KIND"
assert_eq "use 非法 kind 不修改原指针" "$A_INST" "$(cat "$PTR_HOME/.config/feedstock-connector/current")"

run_cli "$T_WORK" "$CLI_UNREPLACED" use "$NOCTL_DIR"
assert_rc "use 拒绝缺少实例控制入口" 2
assert_contains "use 缺少控制入口提示" "$ERR" "connector.sh"
assert_eq "use 缺少控制入口不修改原指针" "$A_INST" "$(cat "$PTR_HOME/.config/feedstock-connector/current")"

run_cli "$T_WORK" "$CLI_UNREPLACED" use "$TMP/bad-installs/does-not-exist"
assert_rc "use 拒绝不存在的目录" 2
assert_contains "use 不存在目录提示" "$ERR" "不存在"

run_cli "$TMP/instances" "$CLI_UNREPLACED" use "alpha"
assert_rc "use 拒绝相对路径" 2
assert_contains "use 相对路径提示绝对路径" "$ERR" "绝对路径"
assert_eq "use 相对路径不修改原指针" "$A_INST" "$(cat "$PTR_HOME/.config/feedstock-connector/current")"

ln -sfn "$A_INST" "$TMP/bad-installs/link-alpha"
run_cli "$T_WORK" "$CLI_UNREPLACED" use "$TMP/bad-installs/link-alpha"
assert_rc "use 拒绝符号链接安装目录" 2
assert_contains "use 符号链接提示" "$ERR" "符号链接"
assert_eq "use 符号链接不修改原指针" "$A_INST" "$(cat "$PTR_HOME/.config/feedstock-connector/current")"

run_cli "$T_WORK" "$CLI_UNREPLACED" use "$TMP/bad-installs/link-alpha/"
assert_rc "use 拒绝带尾斜杠的符号链接目录" 2

# 指针文件为符号链接时 use 拒绝覆盖，且不破坏链接目标。
new_home "use-ptr-symlink"
export HOME="$PTR_HOME"
PTR_TARGET="$TMP/homes/use-ptr-symlink/ptr-target"
printf '%s\n' "$A_INST" >"$PTR_TARGET"
chmod 0600 "$PTR_TARGET"
mkdir -p "$PTR_HOME/.config/feedstock-connector"
chmod 700 "$PTR_HOME/.config/feedstock-connector"
ln -s "$PTR_TARGET" "$PTR_HOME/.config/feedstock-connector/current"
run_cli "$T_WORK" "$CLI_UNREPLACED" use "$B_INST"
assert_rc "use 拒绝覆盖符号链接指针" 2
assert_contains "use 符号链接指针提示" "$ERR" "符号链接"
assert_eq "use 不破坏符号链接指针目标" "$A_INST" "$(cat "$PTR_TARGET")"

# 非法指针：符号链接文件。
new_home "ptr-symlink"
export HOME="$PTR_HOME"
printf '%s\n' "$A_INST" >"$TMP/homes/ptr-symlink/real-current"
chmod 0600 "$TMP/homes/ptr-symlink/real-current"
mkdir -p "$PTR_HOME/.config/feedstock-connector"
chmod 700 "$PTR_HOME/.config/feedstock-connector"
ln -s "$TMP/homes/ptr-symlink/real-current" "$PTR_HOME/.config/feedstock-connector/current"
run_cli "$T_WORK" "$CLI_UNREPLACED" status
assert_rc "指针文件为符号链接被拒绝" 2
assert_contains "指针符号链接提示重新 use/--home" "$ERR" "use"
assert_contains "指针符号链接提示 --home" "$ERR" "--home"
assert_not_contains "指针非法不回退默认目录" "$OUT" "CONTROL_INSTALL"

# 非法指针：指针目录为符号链接。
new_home "ptr-dir-symlink"
export HOME="$PTR_HOME"
PTR_REAL_DIR="$TMP/homes/ptr-dir-symlink/real-cfg"
mkdir -p "$PTR_REAL_DIR"
chmod 700 "$PTR_REAL_DIR"
printf '%s\n' "$A_INST" >"$PTR_REAL_DIR/current"
chmod 600 "$PTR_REAL_DIR/current"
mkdir -p "$PTR_HOME/.config"
ln -s "$PTR_REAL_DIR" "$PTR_HOME/.config/feedstock-connector"
run_cli "$T_WORK" "$CLI_UNREPLACED" status
assert_rc "指针目录为符号链接被拒绝" 2
assert_contains "指针目录符号链接提示" "$ERR" "符号链接"

# 非法指针：目录权限非 0700。
new_home "ptr-dir-mode"
export HOME="$PTR_HOME"
write_raw_pointer "$A_INST" 600
chmod 0755 "$PTR_HOME/.config/feedstock-connector"
run_cli "$T_WORK" "$CLI_UNREPLACED" status
assert_rc "指针目录权限 0755 被拒绝" 2
assert_contains "指针目录权限提示 700" "$ERR" "700"
assert_not_contains "指针目录权限非法不回退默认" "$OUT" "CONTROL_INSTALL"

# 非法指针：文件权限非 0600。
new_home "ptr-file-mode"
export HOME="$PTR_HOME"
write_raw_pointer "$A_INST" 644
run_cli "$T_WORK" "$CLI_UNREPLACED" status
assert_rc "指针文件权限 0644 被拒绝" 2
assert_contains "指针文件权限提示 600" "$ERR" "600"
assert_not_contains "指针文件权限非法不回退默认" "$OUT" "CONTROL_INSTALL"

# 非法指针：相对路径。
new_home "ptr-relative"
export HOME="$PTR_HOME"
write_raw_pointer "instances/alpha" 600
run_cli "$T_WORK" "$CLI_UNREPLACED" status
assert_rc "指针内容为相对路径被拒绝" 2
assert_contains "指针相对路径提示" "$ERR" "绝对路径"

# 非法指针：多行内容。
new_home "ptr-multiline"
export HOME="$PTR_HOME"
write_raw_pointer "$A_INST
$B_INST
" 600
run_cli "$T_WORK" "$CLI_UNREPLACED" status
assert_rc "指针内容为多行被拒绝" 2
assert_contains "指针多行提示单行" "$ERR" "单行"
assert_not_contains "指针多行不回退默认" "$OUT" "CONTROL_INSTALL"

# 非法指针：空内容。
new_home "ptr-empty"
export HOME="$PTR_HOME"
write_raw_pointer "" 600
run_cli "$T_WORK" "$CLI_UNREPLACED" status
assert_rc "指针内容为空被拒绝" 2
assert_contains "指针空内容提示" "$ERR" "为空"

# 非法指针：包含 NUL 字节。
new_home "ptr-nul"
export HOME="$PTR_HOME"
mkdir -p "$PTR_HOME/.config/feedstock-connector"
chmod 700 "$PTR_HOME/.config/feedstock-connector"
printf '%s' "$A_INST" >"$PTR_HOME/.config/feedstock-connector/current"
printf '\0' >>"$PTR_HOME/.config/feedstock-connector/current"
printf '%s\n' "$B_INST" >>"$PTR_HOME/.config/feedstock-connector/current"
chmod 600 "$PTR_HOME/.config/feedstock-connector/current"
run_cli "$T_WORK" "$CLI_UNREPLACED" status
assert_rc "指针包含 NUL 被拒绝" 2
assert_contains "指针 NUL 提示" "$ERR" "NUL"

# 非法指针：指向非法安装目录。
new_home "ptr-bad-install"
export HOME="$PTR_HOME"
write_raw_pointer "$NOENV_DIR" 600
run_cli "$T_WORK" "$CLI_UNREPLACED" status
assert_rc "指针指向非法安装被拒绝" 2
assert_contains "指针非法安装提示" "$ERR" "install.env"
assert_not_contains "指针非法安装不回退默认" "$OUT" "CONTROL_INSTALL"

# 非法指针：CRLF 结尾。
new_home "ptr-crlf"
export HOME="$PTR_HOME"
write_raw_pointer "$A_INST
" 600
# 把结尾 LF 改为 CRLF。
printf '%s\r\n' "$A_INST" >"$PTR_HOME/.config/feedstock-connector/current"
chmod 600 "$PTR_HOME/.config/feedstock-connector/current"
run_cli "$T_WORK" "$CLI_UNREPLACED" status
assert_rc "指针 CRLF 结尾被拒绝" 2

# 指针不存在时回退默认目录（已在上方验证），再确认非法指针优先于默认目录报错。
new_home "ptr-no-fallback"
export HOME="$PTR_HOME"
write_raw_pointer "relative/x" 600
run_cli "$T_WORK" "$CLI_UNREPLACED" status
assert_rc "非法指针优先于默认目录报错" 2
assert_not_contains "非法指针不落到默认目录" "$OUT" "CONTROL_INSTALL=default"

# --home / 环境变量指向非法安装或不存在目录。
reset_env
run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$TMP/bad-installs/does-not-exist" status
assert_rc "非法 --home（不存在）退出 2" 2
assert_contains "非法 --home 提示不存在" "$ERR" "不存在"
assert_not_contains "非法 --home 不调用控制入口" "$OUT" "CONTROL_INSTALL"

run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$NOENV_DIR" status
assert_rc "非法 --home（缺 install.env）退出 2" 2
assert_contains "非法 --home 提示 install.env" "$ERR" "install.env"

run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$BADFMT_DIR" status
assert_rc "非法 --home（INSTALL_FORMAT）退出 2" 2
assert_contains "非法 --home 提示 INSTALL_FORMAT" "$ERR" "INSTALL_FORMAT"

run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$BADKIND_DIR" status
assert_rc "非法 --home（INSTALL_KIND）退出 2" 2
assert_contains "非法 --home 提示 INSTALL_KIND" "$ERR" "INSTALL_KIND"

run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$NOCTL_DIR" status
assert_rc "非法 --home（缺控制入口）退出 2" 2
assert_contains "非法 --home 提示控制入口" "$ERR" "connector.sh"

# 环境变量指向非法安装时不回退指针/默认目录。
new_home "env-invalid"
export HOME="$PTR_HOME"
write_raw_pointer "$A_INST" 600
run_cli "$T_WORK" env FEEDSTOCK_CONNECTOR_HOME="$NOENV_DIR" "$CLI_UNREPLACED" status
assert_rc "非法环境变量退出 2" 2
assert_contains "非法环境变量提示 install.env" "$ERR" "install.env"
assert_not_contains "非法环境变量不调用指针实例" "$OUT" "CONTROL_INSTALL"

# 环境变量为空时视为未设置，回退指针。
run_cli "$T_WORK" env FEEDSTOCK_CONNECTOR_HOME= "$CLI_UNREPLACED" status
assert_rc "空环境变量回退指针" 0
assert_contains "空环境变量使用指针实例" "$OUT" "CONTROL_INSTALL=alpha"

# install.env 容错：BOM、CRLF、引号。
BOM_INST="$TMP/instances/bom"
mkdir -p "$BOM_INST"
printf '\xEF\xBB\xBFINSTALL_FORMAT=1\r\nINSTALL_KIND="container"\r\nSOURCE_VERSION=3.0.0\r\n' >"$BOM_INST/install.env"
printf '#!/usr/bin/env bash\nprintf "CONTROL_INSTALL=bom\\n"\n' >"$BOM_INST/connector.sh"
chmod 0755 "$BOM_INST/connector.sh"
reset_env
run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$BOM_INST" status
assert_rc "install.env 含 BOM/CRLF/引号仍可识别" 0
assert_contains "BOM install.env 选中实例" "$OUT" "CONTROL_INSTALL=bom"
run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$BOM_INST" --version
assert_eq "BOM install.env 读取 SOURCE_VERSION" "feedstock-connector 3.0.0" "$OUT"

# 实例控制入口文件存在但暂无执行位时仍可转发（校验只要求存在）。
NOEXEC_INST="$TMP/instances/noexec"
make_install "$NOEXEC_INST" standalone "1.0.0" "noexec"
chmod 0644 "$NOEXEC_INST/connector.sh"
reset_env
run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$NOEXEC_INST" status
assert_rc "无执行位控制入口仍可转发" 0
assert_contains "无执行位控制入口被调用" "$OUT" "CONTROL_INSTALL=noexec"

# 含空格的安装目录可 use 并写入指针。
reset_env
run_cli "$T_WORK" "$CLI_UNREPLACED" use "$SPACE_INST"
assert_rc "含空格安装目录 use 成功" 0
assert_eq "含空格指针内容完整" "$SPACE_INST" "$(cat "$BASE_PTR")"
run_cli "$T_WORK" "$CLI_UNREPLACED" status
assert_contains "含空格指针解析正确" "$OUT" "CONTROL_INSTALL=space"

# ---------------------------------------------------------------------------
section "命令转发与退出码透传"
# ---------------------------------------------------------------------------

reset_env
run_cli "$T_WORK" "$CLI_UNREPLACED" use "$B_INST"
assert_rc "转发测试建立当前指针" 0
run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$A_INST" setup --center-url "https://center.example/a b" --non-interactive
assert_rc "setup 参数转发退出 0" 0
assert_contains "setup 转发命令" "$OUT" "CONTROL_ARG[0]=<setup>"
assert_contains "setup 转发选项" "$OUT" "CONTROL_ARG[1]=<--center-url>"
assert_contains "setup 保留含空格参数" "$OUT" "CONTROL_ARG[2]=<https://center.example/a b>"
assert_contains "setup 转发后续参数" "$OUT" "CONTROL_ARG[3]=<--non-interactive>"

run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$A_INST" setup -- --after-dash "x y"
assert_rc "setup -- 透传退出 0" 0
assert_contains "setup '--' 原样转发" "$OUT" "CONTROL_ARG[1]=<-->"
assert_contains "setup '--' 后选项原样转发" "$OUT" "CONTROL_ARG[2]=<--after-dash>"
assert_contains "setup '--' 后含空格参数原样转发" "$OUT" "CONTROL_ARG[3]=<x y>"

# `--` 之后的 --home 属于透传参数，不参与实例选择。
run_cli "$T_WORK" "$CLI_UNREPLACED" setup -- --home "$D_INST"
assert_rc "setup '--' 后 --home 透传" 0
assert_contains "'--' 后 --home 不改变实例（仍为指针实例）" "$OUT" "CONTROL_INSTALL=beta"
assert_contains "'--' 后 --home 原样转发" "$OUT" "CONTROL_ARG[2]=<--home>"
assert_contains "'--' 后 --home 值原样转发" "$OUT" "CONTROL_ARG[3]=<$D_INST>"

# 命令后的 --home 在 `--` 之前仍被全局 CLI 提取，不转发给控制入口。
run_cli "$T_WORK" "$CLI_UNREPLACED" setup --home "$A_INST" --center-url "https://c.example"
assert_rc "命令后 --home 提取退出 0" 0
assert_contains "命令后 --home 选中 alpha" "$OUT" "CONTROL_INSTALL=alpha"
assert_contains "命令后 --home 后的选项被转发" "$OUT" "CONTROL_ARG[1]=<--center-url>"
assert_not_contains "--home 本身不透传给控制入口" "$OUT" "<--home>"

run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$A_INST" ingest --request "$TMP/req file.json"
assert_rc "ingest 参数转发退出 0" 0
assert_contains "ingest 委托 agent 工具" "$OUT" "AGENT_TOOL=ingest"
assert_contains "ingest 传实例 --home" "$OUT" "AGENT_ARG[0]=<--home>"
assert_contains "ingest 实例值" "$OUT" "AGENT_ARG[1]=<$A_INST>"
assert_contains "ingest 转发表" "$OUT" "AGENT_ARG[2]=<--request>"
assert_contains "ingest 保留含空格请求路径" "$OUT" "AGENT_ARG[3]=<$TMP/req file.json>"

run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$A_INST" logs --lines 20 -f
assert_rc "logs 参数转发退出 0" 0
assert_contains "logs 转发 --lines" "$OUT" "CONTROL_ARG[1]=<--lines>"
assert_contains "logs 转发行数" "$OUT" "CONTROL_ARG[2]=<20>"
assert_contains "logs 转发 -f" "$OUT" "CONTROL_ARG[3]=<-f>"

run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$A_INST" uninstall --purge-data --yes
assert_rc "uninstall 参数转发退出 0" 0
assert_contains "uninstall 转发 --purge-data" "$OUT" "CONTROL_ARG[1]=<--purge-data>"
assert_contains "uninstall 转发 --yes" "$OUT" "CONTROL_ARG[2]=<--yes>"

run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$A_INST" info
assert_rc "info 转发退出 0" 0
assert_contains "info 转发命令" "$OUT" "CONTROL_ARG[0]=<info>"
assert_not_contains "info 无 --json 时不追加 --json" "$OUT" "<--json>"
run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$A_INST" status
assert_contains "status 无 --json 时不追加 --json" "$OUT" "CONTROL_ARG[0]=<status>"

# 退出码透传（stub：start=7, stop=5, restart=6）。
run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$A_INST" start
assert_rc "start 退出码透传 7" 7
assert_eq "start 失败不改写 stdout" "CONTROL_INSTALL=alpha" "$OUT"
run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$A_INST" stop
assert_rc "stop 退出码透传 5" 5
run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$A_INST" restart
assert_rc "restart 退出码透传 6" 6

# 全局参数在命令前/后任意位置组合。
run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$A_INST" --json status
assert_rc "全局参数前置组合退出 0" 0
assert_eq "全局参数前置组合仅输出 JSON" '{"install":"alpha","command":"status"}' "$OUT"
run_cli "$T_WORK" "$CLI_UNREPLACED" status --json --home "$B_INST"
assert_rc "全局参数后置组合退出 0" 0
assert_eq "全局参数后置组合仅输出 JSON" '{"install":"beta","command":"status"}' "$OUT"

# 任何全局参数都不写入指针（转发调用不改写当前指针）。
assert_eq "转发调用不改写当前指针" "$B_INST" "$(cat "$BASE_PTR")"

# ---------------------------------------------------------------------------
section "download / mcp config：帮助、参数校验、--json 与转发"
# ---------------------------------------------------------------------------

reset_env
run_cli "$T_WORK" "$CLI_UNREPLACED" use "$B_INST"
assert_rc "download/mcp 测试建立当前指针" 0

DL_PID="0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01"
DL_FID="9c8b7a65-4321-4fed-8cba-0123456789ab"

# 帮助：download / mcp 均列出用法、--home、--json、示例与下一步提示。
run_cli "$T_WORK" "$CLI_UNREPLACED" download --help
assert_rc "download --help 退出 0" 0
assert_contains "download 帮助含用法" "$OUT" "用法: feedstock-connector download --project-id <uuid> --file-id <uuid> --out"
assert_contains "download 帮助含 --force" "$OUT" "--force"
assert_contains "download 帮助含 --json" "$OUT" "--json"
assert_contains "download 帮助含示例" "$OUT" "示例:"
assert_contains "download 帮助含 --home" "$OUT" "--home"
assert_contains "download 帮助说明需要连接器运行" "$OUT" "连接器正在运行"
run_cli "$T_WORK" "$CLI_UNREPLACED" help download
assert_rc "help download 退出 0" 0
assert_contains "help download 含用法" "$OUT" "用法: feedstock-connector download"

run_cli "$T_WORK" "$CLI_UNREPLACED" mcp --help
assert_rc "mcp --help 退出 0" 0
assert_contains "mcp 帮助含用法" "$OUT" "用法: feedstock-connector mcp config"
assert_contains "mcp 帮助含 --json" "$OUT" "--json"
assert_contains "mcp 帮助含 --client" "$OUT" "--client"
assert_contains "mcp 帮助说明 --client 可直接粘贴" "$OUT" "可直接粘贴"
assert_contains "mcp 帮助含 mcpServers 字段" "$OUT" "mcpServers"
assert_not_contains "mcp 帮助不再出现 mcp_servers" "$OUT" "mcp_servers"
assert_contains "mcp 帮助含示例" "$OUT" "示例:"
assert_contains "mcp 帮助含 --home" "$OUT" "--home"
assert_contains "mcp 帮助提示敏感 PAT" "$OUT" "勿写入日志"
assert_contains "mcp 帮助说明 HTTP 回环" "$OUT" "HTTP 回环"
assert_contains "mcp 帮助说明 Host 白名单" "$OUT" "Host"
assert_contains "mcp 帮助提示 ca trust" "$OUT" "ca trust"
assert_contains "mcp 帮助拒绝旧 HTTPS /mcp" "$OUT" "旧 HTTPS /mcp 已移除"
run_cli "$T_WORK" "$CLI_UNREPLACED" help mcp
assert_rc "help mcp 退出 0" 0
assert_contains "help mcp 含用法" "$OUT" "用法: feedstock-connector mcp"
assert_contains "help mcp 含 --client" "$OUT" "--client"
assert_contains "help mcp 说明 HTTP 回环" "$OUT" "HTTP 回环"
assert_contains "help mcp 提示 ca trust" "$OUT" "ca trust"

# download 委托：参数与 --json 透传，实例通过 --home 显式传给 agent 工具。
run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$A_INST" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$TMP/out file.md" --force --json
assert_rc "download 转发退出 0" 0
assert_contains "download 委托 agent 工具" "$OUT" "AGENT_TOOL=download"
assert_contains "download 传实例 --home" "$OUT" "AGENT_ARG[0]=<--home>"
assert_contains "download 实例值" "$OUT" "AGENT_ARG[1]=<$A_INST>"
assert_contains "download 转发 --project-id" "$OUT" "AGENT_ARG[2]=<--project-id>"
assert_contains "download 转发项目 ID" "$OUT" "AGENT_ARG[3]=<$DL_PID>"
assert_contains "download 转发 --file-id" "$OUT" "AGENT_ARG[4]=<--file-id>"
assert_contains "download 转发文件 ID" "$OUT" "AGENT_ARG[5]=<$DL_FID>"
assert_contains "download 转发 --out" "$OUT" "AGENT_ARG[6]=<--out>"
assert_contains "download 保留含空格目标路径" "$OUT" "AGENT_ARG[7]=<$TMP/out file.md>"
assert_contains "download 转发 --force" "$OUT" "AGENT_ARG[8]=<--force>"
assert_contains "download 转发 --json" "$OUT" "AGENT_ARG[9]=<--json>"

# 命令后的 --home 与 --json 同样生效；不带 --json 时不追加。
run_cli "$T_WORK" "$CLI_UNREPLACED" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$TMP/out.md" --home "$A_INST"
assert_rc "download 无 --json 转发退出 0" 0
assert_contains "download 命令后 --home 选中实例" "$OUT" "AGENT_ARG[1]=<$A_INST>"
assert_contains "download 无 --json 转发 --out" "$OUT" "AGENT_ARG[7]=<$TMP/out.md>"
assert_not_contains "download 无 --json 时不追加 --json" "$OUT" "AGENT_ARG[8]=<--json>"

run_cli "$T_WORK" "$CLI_UNREPLACED" --json download --project-id="$DL_PID" --file-id="$DL_FID" --out="$TMP/eq.md"
assert_rc "download = 形式与全局 --json 退出 0" 0
assert_contains "download = 形式转发项目 ID" "$OUT" "AGENT_ARG[2]=<--project-id=$DL_PID>"
assert_contains "download 全局 --json 转发" "$OUT" "AGENT_ARG[5]=<--json>"

# mcp config 转发：mcp config [--json]。
run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$A_INST" mcp config --json
assert_rc "mcp config --json 转发退出 0" 0
assert_contains "mcp config 选中 --home 实例" "$OUT" "CONTROL_INSTALL=alpha"
assert_contains "mcp 转发命令" "$OUT" "CONTROL_ARG[0]=<mcp>"
assert_contains "mcp 转发 config" "$OUT" "CONTROL_ARG[1]=<config>"
assert_contains "mcp config 转发 --json" "$OUT" "CONTROL_ARG[2]=<--json>"
assert_not_contains "mcp config 不转发 --home" "$OUT" "<--home>"
run_cli "$T_WORK" "$CLI_UNREPLACED" --json mcp config
assert_rc "全局 --json mcp config 退出 0" 0
assert_contains "mb 全局 --json 转发（前置）" "$OUT" "CONTROL_ARG[2]=<--json>"
run_cli "$T_WORK" "$CLI_UNREPLACED" mcp config
assert_rc "mcp config 无 --json 退出 0" 0
assert_eq "mcp config 无 --json 时只转发 mcp config" "CONTROL_ARG[0]=<mcp>" "$(printf '%s\n' "$OUT" | grep 'CONTROL_ARG\[0\]')"
assert_not_contains "mcp config 无 --json 时不追加" "$OUT" "<--json>"

# mcp config --client：--client 作为命令参数透传（不是全局参数/未知参数），不追加 --json。
run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$A_INST" mcp config --client
assert_rc "mcp config --client 转发退出 0" 0
assert_contains "mcp config --client 选中 --home 实例" "$OUT" "CONTROL_INSTALL=alpha"
assert_contains "mcp --client 转发命令" "$OUT" "CONTROL_ARG[0]=<mcp>"
assert_contains "mcp --client 转发 config" "$OUT" "CONTROL_ARG[1]=<config>"
assert_contains "mcp --client 转发 --client" "$OUT" "CONTROL_ARG[2]=<--client>"
assert_not_contains "mcp config --client 不追加 --json" "$OUT" "<--json>"
assert_not_contains "mcp config --client 不转发 --home" "$OUT" "<--home>"
run_cli "$T_WORK" "$CLI_UNREPLACED" mcp config --client --home "$A_INST"
assert_rc "mcp config --client 后置 --home 退出 0" 0
assert_contains "mcp config --client 后置 --home 选中实例" "$OUT" "CONTROL_INSTALL=alpha"
assert_contains "mcp config --client 后置 --home 仍转发 --client" "$OUT" "CONTROL_ARG[2]=<--client>"
run_cli "$T_WORK" "$CLI_UNREPLACED" --client mcp config
assert_rc "全局前置 --client 退出 2" 2
assert_contains "全局前置 --client 提示未知参数" "$ERR" "未知参数"

# 互斥/重复/未知参数：退出 2，不触达实例控制入口；--client 不能被当作 --json。
run_cli "$T_WORK" "$CLI_UNREPLACED" mcp config --client --json
assert_rc "mcp config --client --json 退出 2" 2
assert_contains "mcp config --client --json 中文提示" "$ERR" "不能同时使用 --client 与 --json"
assert_not_contains "mcp config --client --json 不输出 stdout" "$OUT" "CONTROL_ARG"
run_cli "$T_WORK" "$CLI_UNREPLACED" --json mcp config --client
assert_rc "全局 --json mcp config --client 退出 2" 2
assert_contains "全局 --json 与 --client 中文提示" "$ERR" "不能同时使用 --client 与 --json"
run_cli "$T_WORK" "$CLI_UNREPLACED" mcp config --client --client
assert_rc "mcp config 重复 --client 退出 2" 2
assert_contains "mcp config 重复 --client 提示" "$ERR" "重复参数"
run_cli "$T_WORK" "$CLI_UNREPLACED" mcp config --bogus
assert_rc "mcp config --bogus 退出 2" 2
assert_contains "mcp config --bogus 提示" "$ERR" "未知参数"

# ca download / ca trust：帮助、参数校验、--json 白名单与转发（宿主侧命令由实例控制入口执行）。
run_cli "$T_WORK" "$CLI_UNREPLACED" ca --help
assert_rc "ca --help 退出 0" 0
assert_contains "ca 帮助含用法" "$OUT" "用法: feedstock-connector ca"
assert_contains "ca 帮助含 download" "$OUT" "ca download"
assert_contains "ca 帮助含 trust" "$OUT" "ca trust"
assert_contains "ca 帮助含 --force" "$OUT" "--force"
assert_contains "ca 帮助含 --yes" "$OUT" "--yes"
assert_contains "ca 帮助含 --json" "$OUT" "--json"
assert_contains "ca 帮助含 --home" "$OUT" "--home"
assert_contains "ca 帮助含示例" "$OUT" "示例:"
assert_contains "ca 帮助含退出码" "$OUT" "退出码:"
assert_contains "ca 帮助含 JSON 字段" "$OUT" "manual_command"
assert_contains "ca 帮助说明不提供 ca status" "$OUT" "不提供 ca status"

run_cli "$T_WORK" "$CLI_UNREPLACED" --home "$A_INST" ca download --out "$TMP/exported ca.crt" --force --json
assert_rc "ca download 转发退出 0" 0
assert_contains "ca download 选中 --home 实例" "$OUT" "CONTROL_INSTALL=alpha"
assert_contains "ca 转发命令" "$OUT" "CONTROL_ARG[0]=<ca>"
assert_contains "ca download 转发子命令" "$OUT" "CONTROL_ARG[1]=<download>"
assert_contains "ca download 转发 --out" "$OUT" "CONTROL_ARG[2]=<--out>"
assert_contains "ca download 保留含空格目标路径" "$OUT" "CONTROL_ARG[3]=<$TMP/exported ca.crt>"
assert_contains "ca download 转发 --force" "$OUT" "CONTROL_ARG[4]=<--force>"
assert_contains "ca download 转发 --json" "$OUT" "CONTROL_ARG[5]=<--json>"
assert_not_contains "ca download 不转发 --home" "$OUT" "<--home>"

run_cli "$T_WORK" "$CLI_UNREPLACED" ca trust --yes --home "$A_INST"
assert_rc "ca trust 后置 --home 转发退出 0" 0
assert_contains "ca trust 后置 --home 选中实例" "$OUT" "CONTROL_INSTALL=alpha"
assert_contains "ca trust 转发子命令" "$OUT" "CONTROL_ARG[1]=<trust>"
assert_contains "ca trust 转发 --yes" "$OUT" "CONTROL_ARG[2]=<--yes>"
assert_not_contains "ca trust 无 --json 不追加 --json" "$OUT" "<--json>"
assert_not_contains "ca trust 不转发 --home" "$OUT" "<--home>"

run_cli "$T_WORK" "$CLI_UNREPLACED" --json ca trust --yes
assert_rc "全局 --json ca trust 转发退出 0" 0
assert_contains "ca trust 全局 --json 转发" "$OUT" "CONTROL_ARG[3]=<--json>"
run_cli "$T_WORK" "$CLI_UNREPLACED" ca download --json --home "$A_INST"
assert_rc "ca download 命令后 --json 转发退出 0" 0
assert_contains "ca download 命令后 --json 选中实例" "$OUT" "CONTROL_INSTALL=alpha"
assert_contains "ca download 命令后 --json 转发" "$OUT" "CONTROL_ARG[2]=<--json>"

# 校验：缺少/未知子命令、未知参数、缺少 --out 值、位置参数均退出 2，不触达实例控制入口。
run_cli "$T_WORK" "$CLI_UNREPLACED" ca
assert_rc "ca 缺少子命令退出 2" 2
assert_contains "ca 缺少子命令提示" "$ERR" "download"
run_cli "$T_WORK" "$CLI_UNREPLACED" ca status
assert_rc "ca status 未提供退出 2" 2
assert_contains "ca status 提示未知子命令" "$ERR" "未知子命令"
run_cli "$T_WORK" "$CLI_UNREPLACED" ca download --bogus
assert_rc "ca download 未知参数退出 2" 2
assert_contains "ca download 未知参数提示" "$ERR" "未知参数"
run_cli "$T_WORK" "$CLI_UNREPLACED" ca download --out
assert_rc "ca download --out 缺值退出 2" 2
assert_contains "ca download --out 缺值提示" "$ERR" "--out"
run_cli "$T_WORK" "$CLI_UNREPLACED" ca download --out ./dir/
assert_rc "ca download --out 以 / 结尾退出 2" 2
assert_contains "ca download --out 目录提示" "$ERR" "文件路径"
run_cli "$T_WORK" "$CLI_UNREPLACED" ca trust --bogus
assert_rc "ca trust 未知参数退出 2" 2
assert_contains "ca trust 未知参数提示" "$ERR" "未知参数"
run_cli "$T_WORK" "$CLI_UNREPLACED" ca trust --yes extra
assert_rc "ca trust 位置参数退出 2" 2
assert_contains "ca trust 位置参数提示" "$ERR" "位置参数"
run_cli "$T_WORK" "$CLI_UNREPLACED" ca --json
assert_rc "ca --json 缺少子命令退出 2" 2
assert_not_contains "ca 参数错误不触达实例控制入口" "$OUT" "CONTROL_ARG"

# 未选择/非法实例时 ca 与既有命令一样退出 2。
run_cli "$T_WORK" env -u FEEDSTOCK_CONNECTOR_HOME HOME="$TMP/empty-home" XDG_CONFIG_HOME="$TMP/empty-home/.config" "$CLI_UNREPLACED" ca download
assert_rc "无有效实例时 ca download 退出 2" 2
run_cli "$T_WORK" env -u FEEDSTOCK_CONNECTOR_HOME HOME="$TMP/empty-home" XDG_CONFIG_HOME="$TMP/empty-home/.config" "$CLI_UNREPLACED" ca trust --yes
assert_rc "无有效实例时 ca trust 退出 2" 2

# 参数校验：未知参数/缺必填/非法 UUID/非法子命令退出 2，且不触达实例控制入口。
run_cli "$T_WORK" "$CLI_UNREPLACED" download --bogus x
assert_rc "download 未知参数退出 2" 2
assert_contains "download 未知参数中文错误" "$ERR" "download 未知参数"
run_cli "$T_WORK" "$CLI_UNREPLACED" download --project-id "$DL_PID" --file-id "$DL_FID"
assert_rc "download 缺少 --out 退出 2" 2
assert_contains "download 缺少 --out 提示" "$ERR" "--out"
run_cli "$T_WORK" "$CLI_UNREPLACED" download --project-id not-a-uuid --file-id "$DL_FID" --out ./x
assert_rc "download 非法 UUID 退出 2" 2
assert_contains "download 非法 UUID 提示" "$ERR" "UUID"
run_cli "$T_WORK" "$CLI_UNREPLACED" download --project-id "$DL_PID" --file-id "$DL_FID" --out ./dir/
assert_rc "download --out 以 / 结尾退出 2" 2
assert_contains "download --out 目录提示" "$ERR" "文件路径"
run_cli "$T_WORK" "$CLI_UNREPLACED" download --project-id "$DL_PID" --file-id "$DL_FID" --out ./x extra
assert_rc "download 位置参数退出 2" 2
assert_contains "download 位置参数提示" "$ERR" "位置参数"
run_cli "$T_WORK" "$CLI_UNREPLACED" mcp
assert_rc "mcp 缺少子命令退出 2" 2
assert_contains "mcp 缺少子命令提示" "$ERR" "config"
run_cli "$T_WORK" "$CLI_UNREPLACED" mcp bogus
assert_rc "mcp 未知子命令退出 2" 2
assert_contains "mcp 未知子命令提示" "$ERR" "未知子命令"
run_cli "$T_WORK" "$CLI_UNREPLACED" mcp config extra
assert_rc "mcp config 多余参数退出 2" 2
assert_contains "mcp config 多余参数提示" "$ERR" "未知参数"

# --json 白名单：start 等仍拒绝；download/mcp 允许。
run_cli "$T_WORK" "$CLI_UNREPLACED" start --json
assert_rc "start --json 仍退出 2" 2
assert_contains "start --json 提示新白名单" "$ERR" "download"
run_cli "$T_WORK" "$CLI_UNREPLACED" logs --json
assert_rc "logs --json 仍退出 2" 2

# 未选择/非法实例时，download/mcp 与既有命令一样退出 2。
run_cli "$T_WORK" env -u FEEDSTOCK_CONNECTOR_HOME HOME="$TMP/empty-home" XDG_CONFIG_HOME="$TMP/empty-home/.config" "$CLI_UNREPLACED" download --project-id "$DL_PID" --file-id "$DL_FID" --out ./x
assert_rc "无有效实例时 download 退出 2" 2
run_cli "$T_WORK" env -u FEEDSTOCK_CONNECTOR_HOME HOME="$TMP/empty-home" XDG_CONFIG_HOME="$TMP/empty-home/.config" "$CLI_UNREPLACED" mcp config --client
assert_rc "无有效实例时 mcp config --client 退出 2" 2
assert_not_contains "无有效实例时 mcp config --client 不输出 stdout" "$OUT" "CONTROL_ARG"

# ---------------------------------------------------------------------------
section "Linux 全局 CLI 安装辅助"
# ---------------------------------------------------------------------------

H_HOME="$TMP/helper-home"
rm -rf "$H_HOME"
mkdir -p "$H_HOME"
export HOME="$H_HOME"
export PATH="$T_BASE_PATH"
unset XDG_CONFIG_HOME FEEDSTOCK_CONNECTOR_HOME 2>/dev/null || true
H_PTR="$H_HOME/.config/feedstock-connector/current"
H_PTR_DIR="$H_HOME/.config/feedstock-connector"
if [ -f "$HELPER" ]; then chmod 0755 "$HELPER"; fi

H_INST="$TMP/helper-installs/h1"
H_INST2="$TMP/helper-installs/h2"
H_INST3="$TMP/helper-installs/h3"
H_INST4="$TMP/helper-installs/h4"
H_INST5="$TMP/helper-installs/h5"
H_INST6="$TMP/helper-installs/h6"
H_INST7="$TMP/helper-installs/h7"
H_INST8="$TMP/helper-installs/h8"
make_install "$H_INST" standalone "2.3.4" "h1"
make_install "$H_INST2" container "4.5.6" "h2"
make_install "$H_INST3" standalone "" "h3"
# h3 的 install.env 不含 SOURCE_VERSION。
printf '# no version\nINSTALL_FORMAT=1\nINSTALL_KIND=standalone\n' >"$H_INST3/install.env"
make_install "$H_INST4" standalone "1.1.1" "h4"
make_install "$H_INST5" container "5.5.5" "h5"
make_install "$H_INST6" standalone "6.6.6" "h6"
make_install "$H_INST7" standalone "7.7.7" "h7"
make_install "$H_INST8" standalone "8.8.8" "h8"
chmod 0600 "$H_INST8/install.env"

# --help / -h。
run_cli "$T_WORK" "$HELPER" --help
assert_rc "安装辅助 --help 退出 0" 0
assert_contains "安装辅助帮助含用法" "$OUT" "用法"
assert_contains "安装辅助帮助含 --cli-dir" "$OUT" "--cli-dir"
assert_contains "安装辅助帮助含 --force-cli" "$OUT" "--force-cli"
assert_contains "安装辅助帮助含 --version" "$OUT" "--version"
assert_contains "安装辅助帮助含 --template" "$OUT" "--template"
assert_contains "安装辅助帮助含示例" "$OUT" "示例"
run_cli "$T_WORK" "$HELPER" -h
assert_rc "安装辅助 -h 退出 0" 0
run_cli "$T_WORK" "$HELPER" bogus
assert_rc "安装辅助未知子命令退出 2" 2

# 默认目标路径：非 root 为 ~/.local/bin/feedstock-connector，root 为 /usr/local/bin/feedstock-connector。
if [ "$(id -u)" -eq 0 ]; then
  EXPECT_DEFAULT_CLI="/usr/local/bin/feedstock-connector"
else
  EXPECT_DEFAULT_CLI="$H_HOME/.local/bin/feedstock-connector"
fi
run_cli "$T_WORK" "$HELPER" path
assert_rc "path 默认目标退出 0" 0
assert_eq "path 默认目标路径" "$EXPECT_DEFAULT_CLI" "$OUT"

run_cli "$T_WORK" bash -c 'source "$1"; connector_cli_default_dir 0' _ "$HELPER"
assert_rc "connector_cli_default_dir 0 可用" 0
assert_eq "root 默认 CLI 路径" "/usr/local/bin/feedstock-connector" "$OUT"
run_cli "$T_WORK" bash -c 'source "$1"; connector_cli_default_dir 1000' _ "$HELPER"
assert_rc "connector_cli_default_dir 1000 可用" 0
assert_eq "普通用户默认 CLI 路径" "$H_HOME/.local/bin/feedstock-connector" "$OUT"

PATH_CUSTOM_DIR="$TMP/helper-path-custom"
run_cli "$T_WORK" "$HELPER" path --cli-dir "$PATH_CUSTOM_DIR"
assert_rc "path --cli-dir 退出 0" 0
assert_eq "path --cli-dir 目标路径" "$PATH_CUSTOM_DIR/feedstock-connector" "$OUT"
assert_no_file "path 不创建目录" "$PATH_CUSTOM_DIR"

run_cli "$T_WORK" "$HELPER" path --cli-dir relative/bin
assert_rc "path 相对 --cli-dir 退出 2" 2
assert_contains "path 相对 --cli-dir 提示绝对路径" "$ERR" "绝对路径"
run_cli "$T_WORK" "$HELPER" path --cli-dir ""
assert_rc "path 空 --cli-dir 退出 2" 2
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST" --cli-dir ""
assert_rc "install 空 --cli-dir 退出 2" 2
run_cli "$T_WORK" "$HELPER" check --template "$TEMPLATE" --cli-dir ""
assert_rc "check 空 --cli-dir 退出 2" 2

# check：不存在 / 冲突 / 强制 / 已管理 / 目录阻塞。
CHK_DIR="$TMP/helper-check"
# install 可创建多级 --cli-dir。
NESTED_CLI_DIR="$TMP/helper-nested/sub/cli"
NESTED_INST="$TMP/helper-installs/h-nested"
make_install "$NESTED_INST" standalone "12.0.0" "hnested"
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$NESTED_INST" --version 12.0.0 --cli-dir "$NESTED_CLI_DIR"
assert_rc "install 创建多级 --cli-dir 退出 0" 0
assert_eq "多级 --cli-dir stdout 输出路径" "$NESTED_CLI_DIR/feedstock-connector" "$OUT"
assert_file "多级 --cli-dir 创建 CLI" "$NESTED_CLI_DIR/feedstock-connector"
assert_eq "多级 --cli-dir 更新指针" "$NESTED_INST" "$(cat "$H_PTR")"

run_cli "$T_WORK" "$HELPER" check --template "$TEMPLATE" --cli-dir "$CHK_DIR"
assert_rc "check 目标不存在退出 0" 0
assert_eq "check 目标不存在状态 absent" "absent" "$OUT"
assert_no_file "check 不创建目录" "$CHK_DIR"

mkdir -p "$CHK_DIR"
printf '#!/bin/sh\necho other\n' >"$CHK_DIR/feedstock-connector"
chmod 0755 "$CHK_DIR/feedstock-connector"
run_cli "$T_WORK" "$HELPER" check --template "$TEMPLATE" --cli-dir "$CHK_DIR"
assert_rc "check 未知文件冲突退出 3" 3
assert_eq "check 未知文件状态 conflict" "conflict" "$OUT"
assert_contains "check 冲突提示 --cli-dir" "$ERR" "--cli-dir"
assert_contains "check 冲突提示 --force-cli" "$ERR" "--force-cli"

run_cli "$T_WORK" "$HELPER" check --template "$TEMPLATE" --cli-dir "$CHK_DIR" --force-cli
assert_rc "check 冲突 + --force-cli 退出 0" 0
assert_eq "check 冲突 + --force-cli 状态 force" "force" "$OUT"

copy_template "$CHK_DIR/feedstock-connector"
run_cli "$T_WORK" "$HELPER" check --template "$TEMPLATE" --cli-dir "$CHK_DIR"
assert_rc "check 本项目文件退出 0" 0
assert_eq "check 本项目文件状态 managed" "managed" "$OUT"

rm -f "$CHK_DIR/feedstock-connector"
ln -s "$TMP/helper-check-symlink-real" "$CHK_DIR/feedstock-connector"
run_cli "$T_WORK" "$HELPER" check --template "$TEMPLATE" --cli-dir "$CHK_DIR"
assert_rc "check 目标为符号链接按冲突处理" 3
assert_eq "check 符号链接状态 conflict" "conflict" "$OUT"

CHK_DIR2="$TMP/helper-check-dir"
mkdir -p "$CHK_DIR2/feedstock-connector"
run_cli "$T_WORK" "$HELPER" check --template "$TEMPLATE" --cli-dir "$CHK_DIR2"
assert_rc "check 目标为目录退出 2" 2
assert_contains "check 目标为目录提示" "$ERR" "目录"

# install 正常路径（--version 替换占位符、PATH 提示、指针与 GLOBAL_CLI_PATH）。
CLI1_DIR="$TMP/helper-cli1"
run_cli "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST" --version 9.9.9 --cli-dir "$CLI1_DIR"
assert_rc "install 正常路径退出 0" 0
CLI1_TARGET="$CLI1_DIR/feedstock-connector"
assert_eq "install stdout 仅输出 CLI 路径" "$CLI1_TARGET" "$OUT"
assert_contains "install 成功提示含全局 CLI" "$ERR" "全局 CLI"
assert_contains "install 成功提示含 CLI 路径" "$ERR" "$CLI1_TARGET"
assert_contains "install 成功提示含当前实例" "$ERR" "当前实例: $H_INST"
assert_contains "install 成功提示含下一步命令" "$ERR" "feedstock-connector status"
assert_contains "install PATH 不在时给出 export PATH 提示" "$ERR" "export PATH="
assert_contains "install PATH 提示含 shell 配置文件" "$ERR" ".bashrc"
assert_contains "install PATH 提示不自动修改 profile" "$ERR" "不会自动修改"
assert_file "install 创建全局 CLI" "$CLI1_TARGET"
assert_mode "install 全局 CLI 权限 0755" "$CLI1_TARGET" "755"
assert_contains "install 写入所有权 marker" "$(cat "$CLI1_TARGET")" "# feedstock-connector-managed: v1"
assert_contains "install 替换版本占位符" "$(cat "$CLI1_TARGET")" "FEEDSTOCK_CONNECTOR_VERSION='9.9.9'"
assert_not_contains "install 不再保留占位符赋值" "$(cat "$CLI1_TARGET")" "FEEDSTOCK_CONNECTOR_VERSION='@"
assert_not_contains "install 不修改 shell profile（.bashrc）" "$(ls -A "$H_HOME" 2>/dev/null)" ".bashrc"
assert_no_file "install 未创建 .bashrc" "$H_HOME/.bashrc"
assert_no_file "install 未创建 .profile" "$H_HOME/.profile"
assert_contains "install 记录 GLOBAL_CLI_PATH" "$(cat "$H_INST/install.env")" "GLOBAL_CLI_PATH=$CLI1_TARGET"
assert_contains "install 保留原有 install.env 字段" "$(cat "$H_INST/install.env")" "INSTALL_FORMAT=1"
assert_file "install 更新当前实例指针" "$H_PTR"
assert_eq "install 指针指向安装目录" "$H_INST" "$(cat "$H_PTR")"
assert_mode "install 指针目录权限 0700" "$H_PTR_DIR" "700"
assert_mode "install 指针文件权限 0600" "$H_PTR" "600"

run_cli "$T_WORK" "$CLI1_TARGET" --version
assert_rc "安装后的 CLI --version 退出 0" 0
assert_eq "安装后的 CLI 输出版本" "feedstock-connector 9.9.9" "$OUT"
run_cli "/" "$CLI1_TARGET" status
assert_rc "安装后的 CLI 在任意目录运行" 0
assert_contains "安装后的 CLI 使用当前指针实例" "$OUT" "CONTROL_INSTALL=h1"
run_cli "$T_WORK" env PATH="$CLI1_DIR:$T_BASE_PATH" feedstock-connector status
assert_rc "安装后的 CLI 通过 PATH 调用" 0
assert_contains "安装后的 CLI 通过 PATH 选中实例" "$OUT" "CONTROL_INSTALL=h1"

# install 未给 --version 时从 install.env 的 SOURCE_VERSION 取版本。
CLI2_DIR="$TMP/helper-cli2"
run_cli "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST2" --cli-dir "$CLI2_DIR"
assert_rc "install 从 install.env 取版本退出 0" 0
assert_contains "install 从 SOURCE_VERSION 替换占位符" "$(cat "$CLI2_DIR/feedstock-connector")" "FEEDSTOCK_CONNECTOR_VERSION='4.5.6'"
run_cli "$T_WORK" "$CLI2_DIR/feedstock-connector" --version
assert_eq "从 SOURCE_VERSION 安装后的版本" "feedstock-connector 4.5.6" "$OUT"
assert_eq "install 更新指针到 h2" "$H_INST2" "$(cat "$H_PTR")"

# install 无版本可用时保留占位符，CLI 回退为 unknown（或缺 SOURCE_VERSION 时 unknown）。
CLI3_DIR="$TMP/helper-cli3"
run_cli "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST3" --cli-dir "$CLI3_DIR"
assert_rc "install 无版本仍成功" 0
assert_contains "无版本时保留占位符" "$(cat "$CLI3_DIR/feedstock-connector")" "FEEDSTOCK_CONNECTOR_VERSION='@FEEDSTOCK_CONNECTOR_VERSION@'"
run_cli "$T_WORK" "$CLI3_DIR/feedstock-connector" --version
assert_rc "无版本 CLI --version 退出 0" 0
assert_eq "无版本 CLI 输出版本 unknown" "feedstock-connector unknown" "$OUT"

# 已存在本项目 CLI 时自动更新（不提示、无需 --force-cli）。
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST" --version 9.9.10 --cli-dir "$CLI1_DIR"
assert_rc "marker 文件自动更新退出 0" 0
assert_not_contains "marker 文件自动更新不询问" "$ERR" "清空并替换"
assert_not_contains "marker 文件自动更新不需要 --force-cli" "$ERR" "--force-cli"
assert_contains "marker 文件更新到新版本" "$(cat "$CLI1_TARGET")" "FEEDSTOCK_CONNECTOR_VERSION='9.9.10'"
run_cli "$T_WORK" "$CLI1_TARGET" --version
assert_eq "自动更新后版本生效" "feedstock-connector 9.9.10" "$OUT"
assert_eq "自动更新后指针仍指向安装目录" "$H_INST" "$(cat "$H_PTR")"

# marker 出现在文件任意行即视为本项目文件并自动更新。
MARK_DIR="$TMP/helper-marker"
mkdir -p "$MARK_DIR"
printf '#!/usr/bin/env bash\n# feedstock-connector-managed: v1\n# old managed content\nexit 0\n' >"$MARK_DIR/feedstock-connector"
chmod 0755 "$MARK_DIR/feedstock-connector"
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST4" --version 1.2.3 --cli-dir "$MARK_DIR"
assert_rc "marker 在文件任意行自动更新" 0
assert_contains "marker 文件被替换为新模板" "$(cat "$MARK_DIR/feedstock-connector")" "FEEDSTOCK_CONNECTOR_VERSION='1.2.3'"
assert_eq "marker 文件更新后指针指向 h4" "$H_INST4" "$(cat "$H_PTR")"

# PATH 已包含目标目录时不打印 PATH 提示。
CLI4_DIR="$TMP/helper-cli-inpath"
run_cli "$T_WORK" env PATH="$CLI4_DIR:$T_BASE_PATH" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST5" --version 5.0.0 --cli-dir "$CLI4_DIR"
assert_rc "PATH 已包含时 install 退出 0" 0
assert_not_contains "PATH 已包含时不打印 export PATH" "$ERR" "export PATH="
assert_contains "PATH 已包含时仍打印成功提示" "$ERR" "全局 CLI"
run_cli "$T_WORK" env PATH="$CLI4_DIR:$T_BASE_PATH" feedstock-connector --version
assert_eq "PATH 目录中的 CLI 可用" "feedstock-connector 5.0.0" "$OUT"

# 默认目标位置（普通用户 ~/.local/bin）；root 环境跳过（避免写 /usr/local/bin）。
if [ "$(id -u)" -ne 0 ]; then
  rm -rf "$H_HOME/.local" "$H_HOME/.config/feedstock-connector"
  H_INST_DEF="$TMP/helper-installs/h-def"
  make_install "$H_INST_DEF" standalone "3.3.3" "hdef"
  run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST_DEF" --version 3.3.3
  assert_rc "默认目标位置 install 成功" 0
  assert_eq "默认目标路径为 ~/.local/bin/feedstock-connector" "$H_HOME/.local/bin/feedstock-connector" "$OUT"
  assert_file "默认目标位置创建 CLI" "$H_HOME/.local/bin/feedstock-connector"
  assert_contains "默认目标安装给出 PATH 提示" "$ERR" "export PATH="
  assert_eq "默认目标安装更新指针" "$H_INST_DEF" "$(cat "$H_PTR")"
  run_cli "$T_WORK" "$H_HOME/.local/bin/feedstock-connector" --version
  assert_eq "默认位置安装的 CLI 可用" "feedstock-connector 3.3.3" "$OUT"
else
  printf '  skip 当前为 root，跳过默认 ~/.local/bin 实际安装用例\n'
fi

# 未知同名文件：非交互（stdin 非 TTY）拒绝，提示 --cli-dir / --force-cli，不修改任何文件。
CONFLICT_DIR="$TMP/helper-conflict"
mkdir -p "$CONFLICT_DIR"
CONFLICT_TARGET="$CONFLICT_DIR/feedstock-connector"
printf '#!/bin/sh\n# OTHER_TOOL_CONTENT\necho other\n' >"$CONFLICT_TARGET"
chmod 0755 "$CONFLICT_TARGET"
cp "$H_INST4/install.env" "$TMP/h-inst-before.env"
PTR_BEFORE="$(cat "$H_PTR")"
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST4" --version 9.9.9 --cli-dir "$CONFLICT_DIR"
assert_rc "未知文件非交互拒绝退出 3" 3
assert_eq "未知文件拒绝时 stdout 为空" "" "$OUT"
assert_contains "未知文件拒绝提示 --cli-dir" "$ERR" "--cli-dir"
assert_contains "未知文件拒绝提示 --force-cli" "$ERR" "--force-cli"
assert_contains "未知文件内容保持不变" "$(cat "$CONFLICT_TARGET")" "OTHER_TOOL_CONTENT"
assert_eq "未知文件拒绝不改写 install.env" "$(cat "$TMP/h-inst-before.env")" "$(cat "$H_INST4/install.env")"
assert_eq "未知文件拒绝不改写当前指针" "$PTR_BEFORE" "$(cat "$H_PTR")"

# 显式 --non-interactive 时即使 stdin 有 y 也不覆盖。
printf 'y\n' >"$TMP/yes.txt"
run_cli_in "$TMP/yes.txt" "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST4" --version 9.9.9 --cli-dir "$CONFLICT_DIR" --non-interactive
assert_rc "--non-interactive 下拒绝覆盖未知文件" 3
assert_contains "非交互拒绝不提示交互询问" "$ERR" "--force-cli"
assert_contains "非交互拒绝后未知文件保持不变" "$(cat "$CONFLICT_TARGET")" "OTHER_TOOL_CONTENT"

# 改用 --cli-dir 安装到其他目录：原未知文件不受影响。
ALT_DIR="$TMP/helper-conflict-alt"
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST4" --version 9.9.9 --cli-dir "$ALT_DIR"
assert_rc "改用 --cli-dir 安装成功" 0
assert_contains "原未知文件不受影响" "$(cat "$CONFLICT_TARGET")" "OTHER_TOOL_CONTENT"
assert_file "新目录安装全局 CLI" "$ALT_DIR/feedstock-connector"
assert_contains "新目录 CLI 带 marker" "$(cat "$ALT_DIR/feedstock-connector")" "# feedstock-connector-managed: v1"
assert_contains "install.env 更新为新路径" "$(cat "$H_INST4/install.env")" "GLOBAL_CLI_PATH=$ALT_DIR/feedstock-connector"
assert_eq "指针更新为 h4" "$H_INST4" "$(cat "$H_PTR")"

# --force-cli 显式覆盖未知文件。
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST4" --version 9.9.9 --cli-dir "$CONFLICT_DIR" --force-cli
assert_rc "--force-cli 覆盖未知文件退出 0" 0
assert_eq "--force-cli stdout 输出路径" "$CONFLICT_TARGET" "$OUT"
assert_contains "--force-cli 后文件带 marker" "$(cat "$CONFLICT_TARGET")" "# feedstock-connector-managed: v1"
assert_not_contains "--force-cli 后旧内容被替换" "$(cat "$CONFLICT_TARGET")" "OTHER_TOOL_CONTENT"
assert_contains "--force-cli 后安装新版本" "$(cat "$CONFLICT_TARGET")" "FEEDSTOCK_CONNECTOR_VERSION='9.9.9'"

# 目标文件为符号链接：按未知文件处理；--force-cli 只替换链接本身，不写穿链接目标。
SYM_DIR="$TMP/helper-symlink"
mkdir -p "$SYM_DIR"
SYM_REAL="$TMP/helper-symlink-real.txt"
printf '#!/bin/sh\n# SYMLINK_TARGET_CONTENT\n' >"$SYM_REAL"
chmod 0755 "$SYM_REAL"
ln -s "$SYM_REAL" "$SYM_DIR/feedstock-connector"
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST5" --version 5.1.0 --cli-dir "$SYM_DIR"
assert_rc "符号链接目标非交互拒绝" 3
assert_contains "符号链接目标未被写穿" "$(cat "$SYM_REAL")" "SYMLINK_TARGET_CONTENT"
if [ -L "$SYM_DIR/feedstock-connector" ]; then pass "符号链接目标保持为符号链接"; else fail "符号链接目标保持为符号链接" "链接被意外替换"; fi
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST5" --version 5.1.0 --cli-dir "$SYM_DIR" --force-cli
assert_rc "符号链接目标 --force-cli 覆盖成功" 0
if [ -L "$SYM_DIR/feedstock-connector" ]; then fail "符号链接被替换为普通文件" "仍是符号链接"; else pass "符号链接被替换为普通文件"; fi
assert_contains "符号链接替换后为受管 CLI" "$(cat "$SYM_DIR/feedstock-connector")" "# feedstock-connector-managed: v1"
assert_contains "符号链接指向的旧文件未被写穿" "$(cat "$SYM_REAL")" "SYMLINK_TARGET_CONTENT"

# 目标路径为目录：即使 --force-cli 也拒绝。
BLOCK_DIR="$TMP/helper-blocked"
mkdir -p "$BLOCK_DIR/feedstock-connector"
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST5" --version 5.1.0 --cli-dir "$BLOCK_DIR" --force-cli
assert_rc "目标为目录时拒绝安装" 2
assert_contains "目标为目录提示" "$ERR" "目录"

# 交互模式（伪 TTY；无 script 时跳过）：y 覆盖、n/空 取消、--non-interactive 不询问。
PTY_OK=0
if command -v script >/dev/null 2>&1; then PTY_OK=1; fi
if [ "$PTY_OK" -eq 1 ]; then
  PTY_DIR="$TMP/helper-pty-y"
  mkdir -p "$PTY_DIR"
  printf '#!/bin/sh\n# PTY_OTHER\n' >"$PTY_DIR/feedstock-connector"
  chmod 0755 "$PTY_DIR/feedstock-connector"
  run_pty $'y\n' "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST6" --cli-dir "$PTY_DIR"
  assert_rc "交互询问 y 覆盖退出 0" 0
  assert_contains "交互询问展示清空并替换" "$OUT" "清空并替换"
  assert_contains "交互覆盖后文件受管" "$(cat "$PTY_DIR/feedstock-connector")" "# feedstock-connector-managed: v1"
  assert_contains "交互覆盖后替换新版本" "$(cat "$PTY_DIR/feedstock-connector")" "FEEDSTOCK_CONNECTOR_VERSION='6.6.6'"
  assert_eq "交互覆盖后指针指向 h6" "$H_INST6" "$(cat "$H_PTR")"

  PTY_DIR2="$TMP/helper-pty-n"
  mkdir -p "$PTY_DIR2"
  printf '#!/bin/sh\n# PTY_OTHER_N\n' >"$PTY_DIR2/feedstock-connector"
  chmod 0755 "$PTY_DIR2/feedstock-connector"
  run_pty $'n\n' "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST7" --cli-dir "$PTY_DIR2"
  assert_rc "交互询问 n 取消退出 3" 3
  assert_contains "交互取消提示取消" "$OUT" "取消"
  assert_contains "交互取消提示 --cli-dir" "$OUT" "--cli-dir"
  assert_contains "交互取消后文件保持不变" "$(cat "$PTY_DIR2/feedstock-connector")" "PTY_OTHER_N"
  assert_eq "交互取消不改写指针" "$H_INST6" "$(cat "$H_PTR")"

  PTY_DIR3="$TMP/helper-pty-default"
  mkdir -p "$PTY_DIR3"
  printf '#!/bin/sh\n# PTY_OTHER_DEFAULT\n' >"$PTY_DIR3/feedstock-connector"
  chmod 0755 "$PTY_DIR3/feedstock-connector"
  run_pty $'\n' "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST7" --cli-dir "$PTY_DIR3"
  assert_rc "交互询问默认（空回车）取消退出 3" 3
  assert_contains "默认取消后文件保持不变" "$(cat "$PTY_DIR3/feedstock-connector")" "PTY_OTHER_DEFAULT"
  assert_eq "默认取消不改写指针" "$H_INST6" "$(cat "$H_PTR")"

  PTY_DIR4="$TMP/helper-pty-noninteractive"
  mkdir -p "$PTY_DIR4"
  printf '#!/bin/sh\n# PTY_OTHER_NI\n' >"$PTY_DIR4/feedstock-connector"
  chmod 0755 "$PTY_DIR4/feedstock-connector"
  run_pty $'y\n' "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST7" --cli-dir "$PTY_DIR4" --non-interactive
  assert_rc "--non-interactive 在 TTY 下仍拒绝交互覆盖" 3
  assert_not_contains "--non-interactive 不显示交互询问" "$OUT" "清空并替换"
  assert_contains "--non-interactive 拒绝后文件保持不变" "$(cat "$PTY_DIR4/feedstock-connector")" "PTY_OTHER_NI"
else
  printf '  skip 未安装 script（util-linux），跳过伪 TTY 交互用例\n'
fi

# install 校验失败路径：不改动目标、install.env 与指针。
BAD_INSTALL_TARGET_DIR="$TMP/helper-bad-install"
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$NOENV_DIR" --cli-dir "$BAD_INSTALL_TARGET_DIR"
assert_rc "install 拒绝非法 install-dir" 2
assert_contains "install 非法 install-dir 提示" "$ERR" "install.env"
assert_no_file "install 失败不创建 CLI" "$BAD_INSTALL_TARGET_DIR/feedstock-connector"

BAD_TEMPLATE="$TMP/bad-template.sh"
printf '#!/usr/bin/env bash\necho not-managed\n' >"$BAD_TEMPLATE"
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$BAD_TEMPLATE" --install-dir "$H_INST" --version 1.0.0 --cli-dir "$TMP/helper-bad-template-cli"
assert_rc "install 拒绝无 marker 模板" 2
assert_contains "install 无 marker 模板提示" "$ERR" "marker"
assert_no_file "install 无 marker 模板不创建 CLI" "$TMP/helper-bad-template-cli/feedstock-connector"

run_cli_in /dev/null "$T_WORK" "$HELPER" install --install-dir "$H_INST" --cli-dir "$TMP/helper-no-template"
assert_rc "install 缺 --template 退出 2" 2
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --cli-dir "$TMP/helper-no-installdir"
assert_rc "install 缺 --install-dir 退出 2" 2
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "relative-install" --cli-dir "$TMP/helper-rel-installdir"
assert_rc "install 拒绝相对 install-dir" 2
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST" --cli-dir "relative-cli"
assert_rc "install 拒绝相对 --cli-dir" 2
assert_contains "install 相对 --cli-dir 提示" "$ERR" "绝对路径"
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST" --version "bad version" --cli-dir "$TMP/helper-bad-version"
assert_rc "install 拒绝非法版本号" 2

# install 指针预检失败：不安装 CLI、不写穿指针符号链接。
PSYM_HOME="$TMP/helper-psym-home"
mkdir -p "$PSYM_HOME/.config/feedstock-connector"
chmod 700 "$PSYM_HOME/.config/feedstock-connector"
printf '%s\n' "$H_INST6" >"$PSYM_HOME/ptr-target"
chmod 600 "$PSYM_HOME/ptr-target"
ln -s "$PSYM_HOME/ptr-target" "$PSYM_HOME/.config/feedstock-connector/current"
H_INST9="$TMP/helper-installs/h9"
make_install "$H_INST9" standalone "9.1.0" "h9"
export HOME="$PSYM_HOME"
PSYM_CLI="$TMP/helper-psym-cli"
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST9" --version 9.1.0 --cli-dir "$PSYM_CLI"
assert_rc "指针为符号链接时 install 拒绝" 2
assert_contains "指针符号链接预检提示" "$ERR" "符号链接"
assert_no_file "指针预检失败不安装 CLI" "$PSYM_CLI/feedstock-connector"
assert_eq "指针符号链接目标未被破坏" "$H_INST6" "$(cat "$PSYM_HOME/ptr-target")"
export HOME="$H_HOME"

# install.env 不可写且缺少 GLOBAL_CLI_PATH：预检失败，不安装 CLI（root 可写，跳过）。
if [ "$(id -u)" -ne 0 ]; then
  H_INST10="$TMP/helper-installs/h10"
  make_install "$H_INST10" standalone "10.0.0" "h10"
  chmod 0444 "$H_INST10/install.env"
  run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST10" --version 10.0.0 --cli-dir "$TMP/helper-cli10"
  assert_rc "install.env 不可写且缺少 GLOBAL_CLI_PATH 时拒绝" 2
  assert_contains "install.env 不可写提示" "$ERR" "install.env"
  assert_no_file "install.env 预检失败不安装 CLI" "$TMP/helper-cli10/feedstock-connector"
  chmod 0644 "$H_INST10/install.env"
else
  printf '  skip 当前为 root，跳过只读 install.env 用例\n'
fi

# 安装辅助源码中的 write-pointer / path-hint 子命令。
reset_env
export HOME="$H_HOME"
unset XDG_CONFIG_HOME 2>/dev/null || true
export PATH="$T_BASE_PATH"
run_cli "$T_WORK" "$HELPER" write-pointer "$H_INST"
assert_rc "write-pointer 退出 0" 0
assert_eq "write-pointer stdout 输出指针路径" "$H_PTR" "$OUT"
assert_eq "write-pointer 写入目标目录" "$H_INST" "$(cat "$H_PTR")"
assert_mode "write-pointer 指针目录 0700" "$H_PTR_DIR" "700"
assert_mode "write-pointer 指针文件 0600" "$H_PTR" "600"
run_cli "$T_WORK" "$HELPER" write-pointer "$BADKIND_DIR"
assert_rc "write-pointer 拒绝非法安装" 2
assert_eq "write-pointer 失败不修改指针" "$H_INST" "$(cat "$H_PTR")"

NOT_IN_PATH_DIR="$TMP/helper-not-in-path"
run_cli "$T_WORK" "$HELPER" path-hint "$NOT_IN_PATH_DIR"
assert_rc "path-hint 不在 PATH 退出 0" 0
assert_contains "path-hint 给出 export PATH" "$OUT" "export PATH="
assert_contains "path-hint 给出 shell 配置示例" "$OUT" ".bashrc"
assert_contains "path-hint 说明不自动修改" "$OUT" "不会自动修改"
assert_no_file "path-hint 不修改 .bashrc" "$H_HOME/.bashrc"
run_cli "$T_WORK" env PATH="$NOT_IN_PATH_DIR:$T_BASE_PATH" "$HELPER" path-hint "$NOT_IN_PATH_DIR"
assert_rc "path-hint 在 PATH 退出 0" 0
assert_not_contains "path-hint 在 PATH 不输出提示" "$OUT" "export PATH="

# 含空格 CLI 目录：GLOBAL_CLI_PATH 使用引号写入，且不重复追加。
SPACE_CLI_DIR="$TMP/helper cli dir"
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST" --version 9.9.11 --cli-dir "$SPACE_CLI_DIR"
assert_rc "含空格 --cli-dir 安装成功" 0
assert_file "含空格目录创建 CLI" "$SPACE_CLI_DIR/feedstock-connector"
assert_contains "含空格路径在 install.env 中加引号" "$(cat "$H_INST/install.env")" "GLOBAL_CLI_PATH=\"$SPACE_CLI_DIR/feedstock-connector\""
assert_eq "GLOBAL_CLI_PATH 不重复追加" "1" "$(grep -c '^GLOBAL_CLI_PATH=' "$H_INST/install.env" || true)"
run_cli "$T_WORK" "$SPACE_CLI_DIR/feedstock-connector" --version
assert_eq "含空格目录中的 CLI 可运行" "feedstock-connector 9.9.11" "$OUT"

# install.env 权限保持不变。
run_cli_in /dev/null "$T_WORK" "$HELPER" install --template "$TEMPLATE" --install-dir "$H_INST8" --version 8.0.0 --cli-dir "$TMP/helper-cli8"
assert_rc "安装到 mode 0600 install.env 成功" 0
assert_mode "install.env 权限保持 0600" "$H_INST8/install.env" "600"
assert_contains "install.env 记录 GLOBAL_CLI_PATH" "$(cat "$H_INST8/install.env")" "GLOBAL_CLI_PATH=$TMP/helper-cli8/feedstock-connector"

# 安装辅助源码可被安装器 source 并调用（函数接口；模拟安装器的 set -euo pipefail）。
run_cli "$T_WORK" bash -c 'source "$1"; conn=$(connector_cli_default_dir 0); printf "%s\n" "$conn"' _ "$HELPER"
assert_rc "source 安装辅助后调用函数" 0
assert_eq "source 后函数返回 root 默认路径" "/usr/local/bin/feedstock-connector" "$OUT"

H_INST_SRC="$TMP/helper-installs/h-src"
make_install "$H_INST_SRC" standalone "11.1.1" "hsrc"
CLI_SRC_DIR="$TMP/helper-cli-src"
SRC_OUT="$TMP/helper-src-out"
SRC_ERR="$TMP/helper-src-err"
run_cli_in /dev/null "$T_WORK" bash -c '
  set -euo pipefail
  source "$1"
  connector_cli_install --template "$2" --install-dir "$3" --version 11.1.1 --cli-dir "$4" >"$5" 2>"$6"
  printf "FUNC_PATH=%s\n" "${CONNECTOR_CLI_PATH:-}"
' _ "$HELPER" "$TEMPLATE" "$H_INST_SRC" "$CLI_SRC_DIR" "$SRC_OUT" "$SRC_ERR"
assert_rc "source 后在 set -euo pipefail 下调用 connector_cli_install" 0
assert_contains "source 调用返回路径变量" "$OUT" "FUNC_PATH=$CLI_SRC_DIR/feedstock-connector"
assert_contains "source 调用 stdout 为 CLI 路径" "$(cat "$SRC_OUT")" "$CLI_SRC_DIR/feedstock-connector"
assert_contains "source 调用成功提示写 stderr" "$(cat "$SRC_ERR")" "全局 CLI"
assert_file "source 调用安装 CLI" "$CLI_SRC_DIR/feedstock-connector"
run_cli "$T_WORK" "$CLI_SRC_DIR/feedstock-connector" --version
assert_eq "source 调用安装后 CLI 版本" "feedstock-connector 11.1.1" "$OUT"

H_INST_SRC2="$TMP/helper-installs/h-src2"
make_install "$H_INST_SRC2" standalone "11.2.0" "hsrc2"
CLI_SRC2_DIR="$TMP/helper-cli-src2"
run_cli_in /dev/null "$T_WORK" bash -c '
  set -euo pipefail
  source "$1"
  connector_cli_install install --template "$2" --install-dir "$3" --version 11.2.0 --cli-dir "$4" >/dev/null 2>&1
' _ "$HELPER" "$TEMPLATE" "$H_INST_SRC2" "$CLI_SRC2_DIR"
assert_rc "source 后 connector_cli_install 兼容带 install 子命令" 0
assert_file "带 install 子命令的 source 调用安装 CLI" "$CLI_SRC2_DIR/feedstock-connector"
run_cli "$T_WORK" "$CLI_SRC2_DIR/feedstock-connector" --version
assert_eq "带 install 子命令安装后的版本" "feedstock-connector 11.2.0" "$OUT"

# ---------------------------------------------------------------------------
section "Windows 全局 CLI 模板（静态断言；Windows 原生执行保留人工验收）"
# ---------------------------------------------------------------------------

assert_file "Windows 全局 CLI .cmd 模板存在" "$WIN_CMD"
assert_file "Windows 全局 CLI .ps1 模板存在" "$WIN_PS1"
assert_no_file "仓库不直接提供 feedstock-connector.cmd（避免与包根应用启动器冲突）" "$WIN_DIR/feedstock-connector.cmd"

# 编码约定：
#   - .cmd 为 ASCII + CRLF（Windows 安装器将其安装为 PATH 目录中的 feedstock-connector.cmd）；
#   - .ps1 为 UTF-8 BOM + CRLF（PowerShell 5.1 解析中文需要 BOM），安装为 feedstock-connector-cli.ps1。
assert_crlf ".cmd 使用 CRLF" "$WIN_CMD"
assert_crlf ".ps1 使用 CRLF" "$WIN_PS1"
assert_ascii_only ".cmd 仅含 ASCII" "$WIN_CMD"
assert_utf8_bom ".ps1 使用 UTF-8 BOM" "$WIN_PS1"
if [ "$(head -c 3 "$WIN_CMD" | od -An -tx1 | tr -d ' \n')" = "efbbbf" ]; then
  fail ".cmd 不应带 UTF-8 BOM" "cmd 文件以 BOM 开头"
else
  pass ".cmd 不带 UTF-8 BOM"
fi
if command -v iconv >/dev/null 2>&1; then
  if iconv -f UTF-8 -t UTF-8 "$WIN_PS1" >/dev/null 2>&1; then pass ".ps1 为合法 UTF-8"; else fail ".ps1 为合法 UTF-8" "iconv 解码失败"; fi
else
  printf '  skip 未安装 iconv，跳过 .ps1 UTF-8 解码校验\n'
fi

# 版本占位符约定：Linux 模板与 Windows .ps1 各恰好一处赋值，供安装器替换。
assert_eq "Linux 模板版本占位符仅一处" "1" "$(grep -c '@FEEDSTOCK_CONNECTOR_VERSION@' "$TEMPLATE" || true)"
assert_eq ".ps1 版本占位符仅一处" "1" "$(grep -c '@FEEDSTOCK_CONNECTOR_VERSION@' "$WIN_PS1" || true)"
if [ -f "$HELPER" ]; then
  assert_contains "安装辅助替换版本占位符" "$(cat "$HELPER")" '@FEEDSTOCK_CONNECTOR_VERSION@'
fi

WIN_CMD_TEXT="$(cat "$WIN_CMD")"
WIN_PS1_TEXT="$(cat "$WIN_PS1")"

# --- .cmd 静态断言 ---
assert_contains ".cmd 含所有权 marker（rem feedstock-connector-managed: v1）" "$WIN_CMD_TEXT" "rem feedstock-connector-managed: v1"
assert_contains ".cmd 为批处理入口" "$WIN_CMD_TEXT" "@echo off"
assert_contains ".cmd 启用扩展" "$WIN_CMD_TEXT" "setlocal EnableExtensions"
assert_contains ".cmd 以 %~dp0 定位同目录辅助脚本" "$WIN_CMD_TEXT" '%~dp0feedstock-connector-cli.ps1'
assert_contains ".cmd 检查辅助脚本存在" "$WIN_CMD_TEXT" 'if not exist "%CLI_PS1%"'
assert_contains ".cmd 缺少辅助脚本时退出 2" "$WIN_CMD_TEXT" "exit /b 2"
assert_contains ".cmd 缺少辅助脚本错误写 stderr" "$WIN_CMD_TEXT" "1>&2"
assert_contains ".cmd 通过 powershell.exe 调用" "$WIN_CMD_TEXT" "powershell.exe"
assert_contains ".cmd 使用 -NoProfile" "$WIN_CMD_TEXT" "-NoProfile"
assert_contains ".cmd 使用 -ExecutionPolicy Bypass" "$WIN_CMD_TEXT" "-ExecutionPolicy Bypass"
assert_contains ".cmd 以 -File 执行辅助脚本" "$WIN_CMD_TEXT" '-File "%CLI_PS1%"'
assert_contains ".cmd 转发全部参数 %*" "$WIN_CMD_TEXT" "%*"
assert_contains ".cmd 透传退出码" "$WIN_CMD_TEXT" "exit /b %ERRORLEVEL%"
assert_not_contains ".cmd 不含 skills 逻辑" "$WIN_CMD_TEXT" "skills"
assert_not_contains ".cmd 不含 PAT/凭据" "$WIN_CMD_TEXT" "fspat_"
assert_not_contains ".cmd 不含连接器凭据" "$WIN_CMD_TEXT" "fsc_"

# --- .ps1 静态断言 ---
assert_contains ".ps1 首行含所有权 marker" "$WIN_PS1_TEXT" "# feedstock-connector-managed: v1"
assert_contains ".ps1 注释含 rem marker 子串（便于统一 marker 检测）" "$WIN_PS1_TEXT" "rem feedstock-connector-managed: v1"
assert_contains ".ps1 声明版本变量" "$WIN_PS1_TEXT" '$script:Version = '
assert_contains ".ps1 拆开写占位符检测值" "$WIN_PS1_TEXT" '$script:VersionPlaceholder = '
assert_contains ".ps1 帮助含总用法" "$WIN_PS1_TEXT" "用法:"
assert_contains ".ps1 总帮助列出命令形式" "$WIN_PS1_TEXT" "feedstock-connector <命令>"
assert_contains ".ps1 帮助含常用示例" "$WIN_PS1_TEXT" "常用示例:"
assert_contains ".ps1 帮助含 --home 说明" "$WIN_PS1_TEXT" "--home <安装目录>"
assert_contains ".ps1 帮助含 --json 说明" "$WIN_PS1_TEXT" "--json"
for c in "${CMD_LIST[@]}"; do
  assert_contains ".ps1 含 $c 命令帮助" "$WIN_PS1_TEXT" "用法: feedstock-connector $c"
done
assert_contains ".ps1 帮助含示例小节" "$WIN_PS1_TEXT" "示例:"
assert_contains ".ps1 帮助说明版本" "$WIN_PS1_TEXT" "--version"
assert_contains ".ps1 帮助说明卸载默认保留数据" "$WIN_PS1_TEXT" "--purge-data"
assert_contains ".ps1 帮助说明卸载自动化 --yes" "$WIN_PS1_TEXT" "--yes"
assert_contains ".ps1 帮助说明实例选择顺序" "$WIN_PS1_TEXT" "FEEDSTOCK_CONNECTOR_HOME"
assert_contains ".ps1 帮助说明指针位置" "$WIN_PS1_TEXT" '%LOCALAPPDATA%\feedstock-connector\current'

# 实例选择/校验映射。
assert_contains ".ps1 支持 --home" "$WIN_PS1_TEXT" "'--home'"
assert_contains ".ps1 支持 --home= 形式" "$WIN_PS1_TEXT" "'--home=*'"
assert_contains ".ps1 读取 FEEDSTOCK_CONNECTOR_HOME" "$WIN_PS1_TEXT" '$env:FEEDSTOCK_CONNECTOR_HOME'
assert_contains ".ps1 使用 LOCALAPPDATA 作为默认/指针根" "$WIN_PS1_TEXT" '$env:LOCALAPPDATA'
assert_contains ".ps1 读取当前实例指针 current" "$WIN_PS1_TEXT" "Join-Path \$dir 'current'"
assert_contains ".ps1 校验 install.env 存在" "$WIN_PS1_TEXT" "缺少 install.env"
assert_contains ".ps1 校验 INSTALL_FORMAT=1" "$WIN_PS1_TEXT" "INSTALL_FORMAT"
assert_contains ".ps1 校验 INSTALL_KIND" "$WIN_PS1_TEXT" "INSTALL_KIND"
assert_contains ".ps1 支持 container 类型" "$WIN_PS1_TEXT" "'container'"
assert_contains ".ps1 支持 standalone 类型" "$WIN_PS1_TEXT" "'standalone'"
assert_contains ".ps1 支持 windows 类型" "$WIN_PS1_TEXT" "'windows'"
assert_contains ".ps1 校验 connector.cmd 控制入口存在" "$WIN_PS1_TEXT" "Join-Path \$norm 'connector.cmd'"
assert_contains ".ps1 拒绝不存在或非法安装目录" "$WIN_PS1_TEXT" "安装目录不存在或不是目录"
assert_contains ".ps1 拒绝非法 INSTALL_FORMAT" "$WIN_PS1_TEXT" "安装状态格式不受支持"
assert_contains ".ps1 拒绝非法 INSTALL_KIND" "$WIN_PS1_TEXT" "安装状态缺少有效的 INSTALL_KIND"
assert_contains ".ps1 拒绝缺失控制入口" "$WIN_PS1_TEXT" "缺少实例控制入口"
assert_contains ".ps1 给出 --home 下一步提示" "$WIN_PS1_TEXT" "或使用 --home <安装目录>"
assert_contains ".ps1 拒绝相对安装目录" "$WIN_PS1_TEXT" "必须是绝对路径"
assert_contains ".ps1 拒绝非法指针（相对路径）" "$WIN_PS1_TEXT" "当前实例指针不是绝对路径"
assert_contains ".ps1 拒绝指针符号链接/重解析点" "$WIN_PS1_TEXT" "ReparsePoint"
assert_contains ".ps1 拒绝指针多行/控制字符" "$WIN_PS1_TEXT" "必须是单行绝对路径"
assert_contains ".ps1 拒绝指针 NUL" "$WIN_PS1_TEXT" "NUL"
assert_contains ".ps1 拒绝指针空内容" "$WIN_PS1_TEXT" "当前实例指针内容为空"
assert_contains ".ps1 指针非法不回退默认目录（错误返回）" "$WIN_PS1_TEXT" "Status = 'error'"
assert_contains ".ps1 拒绝指针目录非规范路径" "$WIN_PS1_TEXT" "当前实例指针包含相对路径段或非规范路径"
assert_contains ".ps1 指针 ACL 保护（icacls，best-effort）" "$WIN_PS1_TEXT" "icacls.exe"
assert_contains ".ps1 原子写指针（临时文件 + Move-Item）" "$WIN_PS1_TEXT" "Move-Item -LiteralPath \$tmp"
assert_contains ".ps1 指针文件 UTF-8 无 BOM 写入" "$WIN_PS1_TEXT" "UTF8Encoding"
assert_contains ".ps1 当前实例指针无 BOM/单行写入" "$WIN_PS1_TEXT" '($Target + "`n")'

# 帮助/版本/use/转发/退出码映射。
assert_contains ".ps1 实现 --version" "$WIN_PS1_TEXT" "'--version'"
assert_contains ".ps1 --version 记录待输出版本标志" "$WIN_PS1_TEXT" '$wantVersion = $true'
assert_contains ".ps1 --version 拒绝多余参数" "$WIN_PS1_TEXT" "--version 不接受多余参数"
assert_contains ".ps1 --version 后仍按 --home 输出实例版本" "$WIN_PS1_TEXT" 'Show-Version -HomeOpt $optHome -HomeSet $optHomeSet'
case "$WIN_PS1_TEXT" in
  *'$wantVersion = $true'*'Show-Version -HomeOpt $optHome -HomeSet $optHomeSet'*) pass ".ps1 --version 在全局参数扫描完成后输出（尊重 --home）" ;;
  *) fail ".ps1 --version 在全局参数扫描完成后输出（尊重 --home）" "Show-Version must appear after the wantVersion flag is recorded" ;;
esac
assert_contains ".ps1 版本回退读取 SOURCE_VERSION" "$WIN_PS1_TEXT" "SOURCE_VERSION"
assert_contains ".ps1 版本缺失输出 unknown" "$WIN_PS1_TEXT" "'unknown'"
assert_contains ".ps1 实现 help <命令>" "$WIN_PS1_TEXT" "'help'"
assert_contains ".ps1 未知命令退出 2" "$WIN_PS1_TEXT" "未知命令: \$cmd"
assert_contains ".ps1 未知参数退出 2" "$WIN_PS1_TEXT" "未知参数: \$a"
assert_contains ".ps1 help 参数过多退出 2" "$WIN_PS1_TEXT" "help 参数过多"
assert_contains ".ps1 命令不接受多余参数" "$WIN_PS1_TEXT" "不接受参数"
assert_contains ".ps1 --json 白名单含 download/mcp config/ca" "$WIN_PS1_TEXT" "--json 仅适用于 status、info、download、mcp config 与 ca 命令"
assert_contains ".ps1 拒绝 --json 用于 start" "$WIN_PS1_TEXT" "'--json 仅适用于 status、info、download、mcp config 与 ca 命令'"
assert_contains ".ps1 帮助含 --client 可直接粘贴" "$WIN_PS1_TEXT" "可直接粘贴"
assert_contains ".ps1 拒绝 --client 与 --json 同时使用" "$WIN_PS1_TEXT" "mcp config 不能同时使用 --client 与 --json"
assert_contains ".ps1 Test-McpArgs 允许 --client" "$WIN_PS1_TEXT" "\$McpArgs[1] -ne '--client'"
assert_contains ".ps1 mcp 转发保留 --client" "$WIN_PS1_TEXT" "foreach (\$x in \$cmdArgs) { \$forward += \$x }"
assert_contains ".ps1 logs 校验 --lines" "$WIN_PS1_TEXT" "'--lines'"
assert_contains ".ps1 logs 校验 --lines N 数字" "$WIN_PS1_TEXT" "非负整数"
assert_contains ".ps1 logs 支持 -f/--follow" "$WIN_PS1_TEXT" "'--follow'"
assert_contains ".ps1 uninstall 支持 --purge-data" "$WIN_PS1_TEXT" "'--purge-data'"
assert_contains ".ps1 uninstall 支持 --yes" "$WIN_PS1_TEXT" "'--yes'"
assert_contains ".ps1 uninstall 未知参数拒绝" "$WIN_PS1_TEXT" "uninstall 未知参数"
assert_contains ".ps1 use 需要恰好一个安装目录" "$WIN_PS1_TEXT" "use 需要一个安装目录参数"
assert_contains ".ps1 use 拒绝相对路径" "$WIN_PS1_TEXT" "use 需要绝对路径安装目录"
assert_contains ".ps1 use 拒绝符号链接" "$WIN_PS1_TEXT" "安装目录是符号链接（重解析点），已拒绝"
assert_contains ".ps1 use 更新指针" "$WIN_PS1_TEXT" "Write-PointerFile -Target \$info.Dir"
assert_contains ".ps1 use 成功提示当前实例" "$WIN_PS1_TEXT" "当前实例已设置为:"
assert_contains ".ps1 use 成功给出下一步" "$WIN_PS1_TEXT" "下一步: feedstock-connector status"
assert_contains ".ps1 use 失败退出 2" "$WIN_PS1_TEXT" "exit 2"
assert_contains ".ps1 含 download 命令帮助" "$WIN_PS1_TEXT" "用法: feedstock-connector download --project-id <uuid> --file-id <uuid> --out"
assert_contains ".ps1 含 mcp config 命令帮助" "$WIN_PS1_TEXT" "用法: feedstock-connector mcp config"
assert_contains ".ps1 download 帮助含 --force" "$WIN_PS1_TEXT" "--force"
assert_contains ".ps1 mcp 帮助提示敏感 PAT" "$WIN_PS1_TEXT" "勿写入日志"
assert_contains ".ps1 mcp 帮助说明 HTTP 回环" "$WIN_PS1_TEXT" "HTTP 回环"
assert_contains ".ps1 mcp 帮助说明 Host 白名单" "$WIN_PS1_TEXT" "Host"
assert_contains ".ps1 mcp 帮助提示 ca trust" "$WIN_PS1_TEXT" "ca trust"
assert_not_contains ".ps1 mcp 帮助不再要求 listen_host 覆盖 loopback" "$WIN_PS1_TEXT" "listen_host 必须覆盖 loopback"
assert_contains ".ps1 含 Test-DownloadArgs" "$WIN_PS1_TEXT" "function Test-DownloadArgs"
assert_contains ".ps1 含 Test-McpArgs" "$WIN_PS1_TEXT" "function Test-McpArgs"
assert_contains ".ps1 download/mcp/ca 加入 KnownCommands" "$WIN_PS1_TEXT" "'ingest', 'download', 'mcp', 'ca', 'logs'"
assert_contains ".ps1 download 委托 agent 工具" "$WIN_PS1_TEXT" '$script:AgentDownloadName'
assert_contains ".ps1 ingest 委托 agent 工具" "$WIN_PS1_TEXT" '$script:AgentIngestName'
assert_contains ".ps1 download 传 --home" "$WIN_PS1_TEXT" "@('--home', \$res.Dir)"
assert_contains ".ps1 download 追加 --json" "$WIN_PS1_TEXT" '$toolArgs += '"'"'--json'"'"''
assert_contains ".ps1 download/ca 转发 --json" "$WIN_PS1_TEXT" '($cmd -eq '"'"'download'"'"' -or $cmd -eq '"'"'mcp'"'"' -or $cmd -eq '"'"'ca'"'"')'
assert_contains ".ps1 download 转发到实例控制入口" "$WIN_PS1_TEXT" '$forward += $cmd'
assert_contains ".ps1 --home 解析覆盖（命令前/后）" "$WIN_PS1_TEXT" "Resolve-Instance -Quiet \$false -HomeOpt \$optHome -HomeSet \$optHomeSet"
assert_contains ".ps1 -- 之后参数原样透传" "$WIN_PS1_TEXT" '$literal = $true'
assert_contains ".ps1 setup/ingest 透传参数" "$WIN_PS1_TEXT" '$forward += $cmd'
assert_contains ".ps1 转发到 connector.cmd" "$WIN_PS1_TEXT" "& \$control @forward"
assert_contains ".ps1 退出码透传" "$WIN_PS1_TEXT" '$code = $LASTEXITCODE'
assert_contains ".ps1 退出码返回" "$WIN_PS1_TEXT" "exit \$code"
assert_contains ".ps1 无参数/help 退出 0" "$WIN_PS1_TEXT" "exit 0"
assert_contains ".ps1 status/info 追加 --json" "$WIN_PS1_TEXT" "\$forward += '--json'"
assert_contains ".ps1 不向 stdout 混入提示" "$WIN_PS1_TEXT" "Write-Out"
assert_contains ".ps1 使用 Console 输出避免格式污染" "$WIN_PS1_TEXT" "[Console]::Out.WriteLine"
assert_contains ".ps1 错误写 stderr" "$WIN_PS1_TEXT" "[Console]::Error.WriteLine"
assert_contains ".ps1 读取 install.env 容忍 BOM" "$WIN_PS1_TEXT" "0xFEFF"
assert_contains ".ps1 兼容 BOM/CRLF 行切分" "$WIN_PS1_TEXT" '$text -split "`r?`n"'
assert_contains ".ps1 拒绝安装目录重解析点" "$WIN_PS1_TEXT" "Test-IsReparsePoint \$dir"
assert_contains ".ps1 PowerShell 5.1 兼容：无三元/空合并运算符" "$WIN_PS1_TEXT" "function Get-InstallInfo"

# PowerShell 5.1 兼容性与安全静态检查。
assert_not_contains ".ps1 不使用 PS7 空合并运算符" "$WIN_PS1_TEXT" "??"
assert_not_contains ".ps1 不使用 PS7 管道链" "$WIN_PS1_TEXT" "&&"
assert_not_contains ".ps1 不使用 Invoke-Expression" "$WIN_PS1_TEXT" "Invoke-Expression"
assert_not_contains ".ps1 不使用 ForEach-Object -Parallel" "$WIN_PS1_TEXT" "-Parallel"
assert_not_contains ".ps1 不含 skills 逻辑" "$WIN_PS1_TEXT" "skills"
assert_not_contains ".ps1 不含 PAT" "$WIN_PS1_TEXT" "fspat_"
assert_not_contains ".ps1 不含连接器凭据" "$WIN_PS1_TEXT" "fsc_"
assert_not_contains ".ps1 不含私钥内容" "$WIN_PS1_TEXT" "BEGIN PRIVATE KEY"
assert_not_contains ".ps1 不含证书内容" "$WIN_PS1_TEXT" "BEGIN CERTIFICATE"

# ---------------------------------------------------------------------------
section "汇总"
# ---------------------------------------------------------------------------
printf '\npass: %d, fail: %d\n' "$PASS" "$FAIL"
if [ "$FAIL" -gt 0 ]; then
  printf '失败用例:\n' >&2
  for n in "${FAILED[@]}"; do printf '  - %s\n' "$n" >&2; done
  exit 1
fi
exit 0

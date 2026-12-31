#!/usr/bin/env bash
# 连接器 Linux 独立包安装器/全局 CLI/实例控制/升级/卸载测试。
#
# 使用真实 Linux 独立包（从已提交快照构建）+ 本地 fake 中心（tests/connector/fake_center.py）与
# 独立临时 HOME/XDG/安装目录/端口；不触碰开发栈、人工验收环境或宿主系统信任（CA 信任用 fake root/命令）。
# 覆盖：参数与包完整性预检、首次安装布局/权限/全局 CLI 与 agent CLI/指针、status/info/mcp config/logs、
# 升级保留 data/身份/PAT 并清理旧版 agent 工具残留、--reconfigure 换端口、未 --reconfigure 变更端口拒绝、
# CLI 冲突/旧 marker/--force-cli、旧 Node 布局升级与进程停止、宿主系统信任（跳过/安装/失败继续）、
# 卸载保留数据/多实例/--purge-data、MCP 五工具/指南/工作根、无旧 helper/Node/旧二进制残留。
#
# 用法：bash tests/connector/test-standalone-install.sh
set -u -o pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd -P)"
PASS=0
FAIL=0
WORK=""
CENTER_PID=""
INSTALL_DIRS=()

ok() { PASS=$((PASS + 1)); printf '  ok  %s\n' "$*"; }
fail() { FAIL=$((FAIL + 1)); printf 'FAIL  %s\n' "$*" >&2; }
section() { printf '\n== %s ==\n' "$*"; }

assert_eq() { # expected actual label
  if [ "$1" = "$2" ]; then ok "$3"; else fail "$3（期望 [$1]，实际 [$2]）"; fi
}
assert_rc() { # expected actual label
  if [ "$1" = "$2" ]; then ok "$3"; else fail "$3（期望退出码 $1，实际 $2）"; fi
}
assert_contains() { # needle file label
  if grep -qF -- "$1" "$2" 2>/dev/null; then ok "$3"; else fail "$3（未找到 [$1]）"; fi
}
assert_not_contains() { # needle file label
  if grep -qF -- "$1" "$2" 2>/dev/null; then fail "$3（不应出现 [$1]）"; else ok "$3"; fi
}
assert_file() { # path label
  if [ -f "$1" ]; then ok "$2"; else fail "$2（缺少文件 $1）"; fi
}
assert_dir() { # path label
  if [ -d "$1" ]; then ok "$2"; else fail "$2（缺少目录 $1）"; fi
}
assert_absent() { # path label
  if [ -e "$1" ] || [ -L "$1" ]; then fail "$2（不应存在 $1）"; else ok "$2"; fi
}
assert_exec() { # path label
  if [ -x "$1" ]; then ok "$2"; else fail "$2（不可执行 $1）"; fi
}
assert_mode() { # expected path label
  local actual
  actual="$(stat -c '%a' "$2" 2>/dev/null || true)"
  if [ "$actual" = "$1" ]; then ok "$3"; else fail "$3（权限期望 $1，实际 ${actual:-缺失}）"; fi
}

free_port() {
  python3 - <<'PY'
import socket
s = socket.socket()
s.bind(("127.0.0.1", 0))
print(s.getsockname()[1])
s.close()
PY
}

free_port_pair() {
  local a b
  a="$(free_port)"
  while :; do
    b="$(free_port)"
    [ "$b" != "$a" ] && break
  done
  printf '%s %s' "$a" "$b"
}

env_get() { # file key
  local line
  [ -f "$1" ] || return 0
  line="$(grep -m1 "^$2=" "$1" 2>/dev/null || true)"
  printf '%s' "${line#*=}"
}

cleanup() {
  local dir
  for dir in ${INSTALL_DIRS[@]+"${INSTALL_DIRS[@]}"}; do
    if [ -x "$dir/connector.sh" ]; then
      env HOME="$WORK/home" XDG_CONFIG_HOME="$WORK/xdg" "$dir/connector.sh" stop >/dev/null 2>&1 || true
    fi
  done
  if [ -n "${CENTER_PID:-}" ] && kill -0 "$CENTER_PID" 2>/dev/null; then
    kill "$CENTER_PID" 2>/dev/null || true
    for _ in 1 2 3 4 5 6 7 8 9 10; do kill -0 "$CENTER_PID" 2>/dev/null || break; sleep 0.2; done
    kill -9 "$CENTER_PID" 2>/dev/null || true
  fi
  if [ -z "${CONNECTOR_TEST_KEEP_WORK:-}" ] && [ -n "${WORK:-}" ] && [ -d "$WORK" ]; then rm -rf "$WORK"; fi
  return 0
}
trap cleanup EXIT

# ---------------------------------------------------------------------------
# 准备：包、fake 中心、环境
# ---------------------------------------------------------------------------
WORK="$(mktemp -d "${TMPDIR:-/tmp}/feedstock-connector-standalone-test.XXXXXX")" || { echo "无法创建临时目录" >&2; exit 1; }
export HOME="$WORK/home"
export XDG_CONFIG_HOME="$WORK/xdg"
mkdir -p "$HOME" "$XDG_CONFIG_HOME"

HEAD="$(git -C "$ROOT" rev-parse HEAD)"
TAR="${CONNECTOR_PKG_TAR:-}"
if [ -z "$TAR" ]; then
  if [ -f "$ROOT/tmp/connector-package/package-info.txt" ]; then
    TAR="$(sed -n 's/^tar: //p' "$ROOT/tmp/connector-package/package-info.txt" | head -n1)"
    PKG_COMMIT="$(sed -n 's/^commit: //p' "$ROOT/tmp/connector-package/package-info.txt" | head -n1)"
  else
    PKG_COMMIT=""
  fi
  if [ -z "$TAR" ] || [ ! -f "$TAR" ] || [ "${PKG_COMMIT:-}" != "$HEAD" ]; then
    echo "构建 Linux 连接器独立包（HEAD ${HEAD:0:9}）..." >&2
    bash "$ROOT/scripts/package-connector.sh" --platform linux --rebuild >/dev/null 2>&1 || { echo "FAIL: 构建 Linux 独立包失败" >&2; exit 1; }
    TAR="$(sed -n 's/^tar: //p' "$ROOT/tmp/connector-package/package-info.txt" | head -n1)"
  fi
fi
[ -n "$TAR" ] && [ -f "$TAR" ] || { echo "FAIL: 找不到 Linux 独立包（$TAR）" >&2; exit 1; }
mkdir -p "$WORK/pkg"
tar -xzf "$TAR" -C "$WORK/pkg" || { echo "FAIL: 解压 Linux 独立包失败" >&2; exit 1; }
PKG="$(find "$WORK/pkg" -mindepth 1 -maxdepth 1 -type d | head -n1)"
PKG_NAME="$(basename "$PKG")"
RELEASE_VERSION="$(sed -n 's/^release_version=//p' "$PKG/RELEASE-INFO")"
APP_VERSION="$(sed -n 's/^version=//p' "$PKG/RELEASE-INFO")"
printf '包: %s（版本 %s）\n' "$PKG_NAME" "$RELEASE_VERSION"

# fake 中心
mkdir -p "$WORK/center"
python3 "$ROOT/tests/connector/fake_center.py" --workdir "$WORK/center" --username alice --password 'AlicePassw0rd!' >"$WORK/center/out.log" 2>"$WORK/center/err.log" &
CENTER_PID=$!
for _ in $(seq 1 100); do [ -f "$WORK/center/center.json" ] && break; sleep 0.1; done
[ -f "$WORK/center/center.json" ] || { echo "FAIL: fake 中心未启动" >&2; cat "$WORK/center/err.log" >&2; exit 1; }
CENTER_URL="$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["url"])' "$WORK/center/center.json")"
CA_FP="$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["ca_fingerprint"])' "$WORK/center/center.json")"
printf 'AlicePassw0rd!' >"$WORK/alice-pw.txt"
chmod 0600 "$WORK/alice-pw.txt"

run_installer() { # pkg-dir <args...>
  local pkg="$1"; shift
  bash "$pkg/install-connector.sh" "$@"
}

wait_service_up() { # install-dir timeout
  local dir="$1" timeout="$2" i
  for i in $(seq 1 $((timeout * 2))); do
    if [ -f "$dir/.run/connector.pid" ] && kill -0 "$(head -n1 "$dir/.run/connector.pid" 2>/dev/null | tr -d '[:space:]')" 2>/dev/null; then
      if "$dir/app/bin/feedstock-connector" health --config "$dir/data/connector.json" >/dev/null 2>&1; then return 0; fi
    fi
    sleep 0.5
  done
  return 1
}

wait_online() { # cli install-dir timeout
  local cli="$1" dir="$2" timeout="$3" i out
  for i in $(seq 1 $((timeout * 2))); do
    out="$("$cli" --home "$dir" status --json 2>/dev/null || true)"
    if printf '%s' "$out" | grep -q '"online": true'; then return 0; fi
    sleep 0.5
  done
  return 1
}

wait_port_closed() { # port timeout
  local port="$1" timeout="$2" i
  for i in $(seq 1 $((timeout * 2))); do
    if ! (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then return 0; fi
    exec 3>&- 3<&- 2>/dev/null || true
    sleep 0.5
  done
  return 1
}

make_owned_tool() { # path version-line
  local path="$1" ver="$2"
  cat >"$path" <<EOF
#!/usr/bin/env bash
if [ "\${1:-}" = "--version" ]; then printf '%s\\n' "$ver"; exit 0; fi
exit 0
EOF
  chmod 0755 "$path"
}

# 校验本地 MCP：五工具、initialize.instructions、guide 与 work_root（不打印 PAT/指南全文）。
assert_mcp_surface() { # install-dir mcp-port pat-file spec-file
  python3 - "$1" "$2" "$3" "$4" <<'PY'
import http.client, json, os, sys
install_dir, port, pat_file, spec_file = sys.argv[1:5]
port = int(port)
pat = open(pat_file, encoding="utf-8").read().strip()
# spec_file 指向 spec/mcp/server.json；tools.json 从同目录读取。
base = os.path.dirname(spec_file)
server_spec = json.load(open(spec_file, encoding="utf-8"))
tools_spec = json.load(open(os.path.join(base, "tools.json"), encoding="utf-8"))

def rpc(payload):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=15)
    body = json.dumps(payload, ensure_ascii=False).encode("utf-8")
    headers = {
        "Content-Type": "application/json",
        "Accept": "application/json, text/event-stream",
        "Authorization": "Bearer " + pat,
        "MCP-Protocol-Version": "2025-11-25",
    }
    try:
        conn.request("POST", "/mcp", body=body, headers=headers)
        resp = conn.getresponse()
        raw = resp.read()
        if resp.status != 200:
            raise SystemExit(f"MCP HTTP {resp.status} for {payload.get('method')}")
        return json.loads(raw.decode("utf-8"))
    finally:
        conn.close()

init = rpc({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2025-11-25", "capabilities": {}, "clientInfo": {"name": "standalone-test", "version": "1.0"}}})
result = init.get("result") or {}
instructions = result.get("instructions", "")
if instructions != server_spec["initialize_result"]["instructions"]:
    raise SystemExit("MCP initialize.instructions 与 spec/mcp/server.json 不一致")
for token in ("feedstock 数据接入", "feedstock_get_ingest_guide", "feedstock_get_ingest_work_root", "feedstock-connector-agent"):
    if token not in instructions:
        raise SystemExit(f"MCP instructions 缺少 {token}")
for bad in ("feedstock-connector-download", "feedstock-connector-ingest", "ca trust", "FEEDSTOCK_PAT", "--pat-file"):
    if bad in instructions:
        raise SystemExit(f"MCP instructions 含禁止内容 {bad}")
    if bad in json.dumps(result, ensure_ascii=False):
        raise SystemExit(f"MCP initialize 结果含禁止内容 {bad}")

tools = rpc({"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
names = [t.get("name") for t in (tools.get("result") or {}).get("tools", [])]
want = [t["name"] for t in tools_spec["tools"]]
if names != want:
    raise SystemExit(f"MCP 工具不符: {names} != {want}")

guide = rpc({"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": {"name": "feedstock_get_ingest_guide", "arguments": {}}})
gtext = ((guide.get("result") or {}).get("content") or [{}])[0].get("text", "")
if "feedstock 数据接入" not in gtext:
    raise SystemExit("MCP guide 缺少 feedstock 数据接入")
if pat in gtext or pat in json.dumps(guide, ensure_ascii=False):
    raise SystemExit("MCP guide 泄露自身 PAT")
if "secrets/pat.txt" in gtext or "connector.json" in gtext:
    raise SystemExit("MCP guide 泄露自身配置/凭据路径")

root = rpc({"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": {"name": "feedstock_get_ingest_work_root", "arguments": {}}})
rres = root.get("result") or {}
rtext = (rres.get("content") or [{}])[0].get("text", "")
rdata = json.loads(rtext)
want_root = os.path.realpath(os.path.join(install_dir, "data"))
got_root = os.path.realpath(str(rdata.get("work_root", "")))
if got_root != want_root:
    raise SystemExit(f"MCP work_root 不符: {got_root!r} != {want_root!r}")
if "work_root" not in (rres.get("structuredContent") or {}):
    raise SystemExit("MCP work_root 缺少 structuredContent")
if pat in json.dumps(root, ensure_ascii=False):
    raise SystemExit("MCP work_root 泄露 PAT")
print("mcp-ok")
PY
}

install_primary() { # install-dir cli-dir port mcp-port extra-cli-args...
  local dir="$1" cli="$2" port="$3" mcp="$4"; shift 4
  run_installer "$PKG" --non-interactive --install-dir "$dir" --port "$port" --mcp-port "$mcp" --no-trust-system-ca --cli-dir "$cli" "$@" -- \
    --center-url "$CENTER_URL" --ca-fingerprint "$CA_FP" --username alice --password-file "$WORK/alice-pw.txt" \
    --external-ip 127.0.0.1 --public-fetch-origin "https://127.0.0.1:$port"
}

# ---------------------------------------------------------------------------
section "A. 参数、包完整性与安装前预检"
# ---------------------------------------------------------------------------
help_out="$(bash "$PKG/install-connector.sh" --help 2>&1)"; rc=$?
assert_rc 0 "$rc" "install-connector.sh --help 退出码"
printf '%s' "$help_out" >"$WORK/help.txt"
assert_contains "安装选项" "$WORK/help.txt" "帮助包含安装选项"
assert_contains "--project-name" "$WORK/help.txt" "帮助包含 --project-name"
assert_contains "--reconfigure" "$WORK/help.txt" "帮助包含 --reconfigure"
assert_contains "feedstock-connector-agent" "$WORK/help.txt" "帮助包含 agent CLI"
assert_not_contains "feedstock-connector-download" "$WORK/help.txt" "帮助不宣传旧下载工具"
assert_not_contains "feedstock-connector-ingest" "$WORK/help.txt" "帮助不宣传旧接入工具"
assert_not_contains "install / download / mcp config" "$WORK/help.txt" "帮助不把 ingest/download 列为全局 CLI 子命令"

run_installer "$PKG" --bogus >"$WORK/out.log" 2>&1; rc=$?
assert_rc 2 "$rc" "未知选项退出 2"

run_installer "$PKG" --non-interactive --install-dir "$WORK/p-bad" -- --install-dir /tmp/x >"$WORK/out.log" 2>&1; rc=$?
assert_rc 2 "$rc" "受管 setup 参数 --install-dir 被拒绝"
assert_contains "由安装器管理" "$WORK/out.log" "受管参数错误提示"

run_installer "$PKG" --non-interactive --install-dir "$WORK/p-bad" -- --mcp-port 12345 >"$WORK/out.log" 2>&1; rc=$?
assert_rc 2 "$rc" "受管 setup 参数 --mcp-port 被拒绝"

run_installer "$PKG" --non-interactive --install-dir "$WORK/p-bad" --trust-system-ca --no-trust-system-ca >"$WORK/out.log" 2>&1; rc=$?
assert_rc 2 "$rc" "--trust-system-ca 与 --no-trust-system-ca 互斥"

run_installer "$PKG" --non-interactive --install-dir "$WORK/p-bad" --port 99999 >"$WORK/out.log" 2>&1; rc=$?
assert_rc 2 "$rc" "非法端口退出 2"

run_installer "$PKG" --install-dir "$WORK/p-bad" </dev/null >"$WORK/out.log" 2>&1; rc=$?
assert_rc 2 "$rc" "非 TTY 且未加 --non-interactive 退出 2"

mkdir -p "$WORK/nonempty"; printf 'x' >"$WORK/nonempty/random.txt"
run_installer "$PKG" --non-interactive --install-dir "$WORK/nonempty" --port 19044 --mcp-port 19045 >"$WORK/out.log" 2>&1; rc=$?
assert_rc 2 "$rc" "非空且非安装目录被拒绝"
assert_absent "$WORK/nonempty/install.env" "预检失败不写安装状态"

# 包篡改：修改 README 后安装器必须拒绝
cp -a "$PKG" "$WORK/pkg-tampered"
printf '\n篡改\n' >>"$WORK/pkg-tampered/README.md"
run_installer "$WORK/pkg-tampered" --non-interactive --install-dir "$WORK/tampered-install" --port 19046 --mcp-port 19047 --no-trust-system-ca >"$WORK/out.log" 2>&1; rc=$?
assert_rc 1 "$rc" "SHA256SUMS 篡改时安装器拒绝"
assert_contains "完整性校验失败" "$WORK/out.log" "篡改错误提示完整性"
assert_absent "$WORK/tampered-install/install.env" "篡改包不写安装目录"

# ---------------------------------------------------------------------------
section "B. 首次安装（fake 中心 + 跳过宿主信任）"
# ---------------------------------------------------------------------------
INSTALL="$WORK/install"
CLI_MAIN="$WORK/cli-main"
read -r PORT MPORT < <(free_port_pair)
INSTALL_DIRS+=("$INSTALL")
PATH="$CLI_MAIN:$PATH"; export PATH
install_primary "$INSTALL" "$CLI_MAIN" "$PORT" "$MPORT" >"$WORK/install.log" 2>&1; rc=$?
assert_rc 0 "$rc" "首次安装退出码"
if [ "$rc" -ne 0 ]; then tail -n 40 "$WORK/install.log" >&2; echo "--- center err:" >&2; tail -n 30 "$WORK/center/err.log" >&2 || true; fi
assert_contains "安装完成" "$WORK/install.log" "安装摘要"

# 布局与权限
assert_exec "$INSTALL/app/bin/feedstock-connector" "app/bin/feedstock-connector 可执行"
assert_exec "$INSTALL/app/bin/feedstock-connector-agent" "app/bin/feedstock-connector-agent 可执行"
assert_absent "$INSTALL/app/bin/feedstock-connector-download" "app/bin 不安装旧 feedstock-connector-download"
assert_absent "$INSTALL/app/bin/feedstock-connector-ingest" "app/bin 不安装旧 feedstock-connector-ingest"
assert_exec "$INSTALL/connector.sh" "connector.sh 可执行"
assert_file "$INSTALL/install.env" "install.env 存在"
assert_file "$INSTALL/data/connector.json" "connector.json 存在"
assert_mode 600 "$INSTALL/data/connector.json" "connector.json 权限 0600"
assert_mode 700 "$INSTALL/data" "data/ 权限 0700"
assert_dir "$INSTALL/data/secrets" "secrets/ 存在"
assert_mode 700 "$INSTALL/data/secrets" "secrets/ 权限 0700"
for f in pat.txt ca.crt tls.crt tls.key; do assert_mode 600 "$INSTALL/data/secrets/$f" "$f 权限 0600"; done
assert_absent "$INSTALL/install-info.txt" "独立包不生成 install-info.txt"
assert_absent "$INSTALL/app/dist" "app/ 无 dist/"
assert_absent "$INSTALL/app/runtime" "app/ 无 runtime/"
assert_absent "$INSTALL/app/docs" "app/ 无 docs/"
assert_absent "$INSTALL/app/README.md" "app/ 无 README"
assert_absent "$INSTALL/app/config.example.json" "app/ 无 config.example.json"
assert_absent "$INSTALL/connector-ca-trust.sh" "安装目录无 connector-ca-trust.sh"
assert_absent "$INSTALL/connector-control.sh" "安装目录无 connector-control.sh"

# install.env 字段
assert_eq "1" "$(env_get "$INSTALL/install.env" INSTALL_FORMAT)" "INSTALL_FORMAT=1"
assert_eq "standalone" "$(env_get "$INSTALL/install.env" INSTALL_KIND)" "INSTALL_KIND=standalone"
assert_eq "$INSTALL" "$(env_get "$INSTALL/install.env" INSTALL_DIR)" "INSTALL_DIR"
assert_eq "$INSTALL/data" "$(env_get "$INSTALL/install.env" CONNECTOR_DATA_DIR)" "CONNECTOR_DATA_DIR"
assert_eq "$PORT" "$(env_get "$INSTALL/install.env" CONNECTOR_PORT)" "CONNECTOR_PORT"
assert_eq "$MPORT" "$(env_get "$INSTALL/install.env" MCP_PORT)" "MCP_PORT"
assert_eq "$RELEASE_VERSION" "$(env_get "$INSTALL/install.env" SOURCE_VERSION)" "SOURCE_VERSION"
assert_eq "$APP_VERSION" "$(env_get "$INSTALL/install.env" SOURCE_APP_VERSION)" "SOURCE_APP_VERSION"
assert_eq "$(env_get "$PKG/RELEASE-INFO" commit)" "$(env_get "$INSTALL/install.env" SOURCE_COMMIT)" "SOURCE_COMMIT"
assert_eq "skipped" "$(env_get "$INSTALL/install.env" CA_TRUST_STATE)" "CA_TRUST_STATE=skipped（--no-trust-system-ca）"
assert_eq "$CLI_MAIN/feedstock-connector" "$(env_get "$INSTALL/install.env" GLOBAL_CLI_PATH)" "GLOBAL_CLI_PATH"
installed_at="$(env_get "$INSTALL/install.env" INSTALLED_AT)"
[ -n "$installed_at" ] && ok "INSTALLED_AT 已写入" || fail "INSTALLED_AT 缺失"

# 全局 CLI / agent / 指针
assert_exec "$CLI_MAIN/feedstock-connector" "全局 CLI 已安装且可执行"
assert_exec "$CLI_MAIN/feedstock-connector-agent" "agent CLI 已安装且可执行"
assert_absent "$CLI_MAIN/feedstock-connector-download" "CLI 目录不安装旧 feedstock-connector-download"
assert_absent "$CLI_MAIN/feedstock-connector-ingest" "CLI 目录不安装旧 feedstock-connector-ingest"
assert_eq "feedstock-connector $RELEASE_VERSION" "$("$CLI_MAIN/feedstock-connector" --version | head -n1)" "全局 CLI --version 输出发布版本"
assert_eq "feedstock-connector-agent $RELEASE_VERSION" "$("$CLI_MAIN/feedstock-connector-agent" --version | head -n1)" "agent CLI --version 输出发布版本"
assert_eq "feedstock-connector-agent $RELEASE_VERSION" "$("$INSTALL/app/bin/feedstock-connector-agent" --version | head -n1)" "app/bin agent CLI --version 输出发布版本"
POINTER="$XDG_CONFIG_HOME/feedstock-connector/current"
assert_file "$POINTER" "当前实例指针存在"
assert_eq "$INSTALL" "$(cat "$POINTER")" "指针指向安装目录"
assert_mode 600 "$POINTER" "指针文件权限 0600"
assert_mode 700 "$XDG_CONFIG_HOME/feedstock-connector" "指针目录权限 0700"

# 服务与状态
wait_service_up "$INSTALL" 30 && ok "服务启动并就绪" || fail "服务未就绪"
assert_file "$INSTALL/.run/connector.pid" "pid 文件存在"
assert_file "$INSTALL/logs/connector.out.log" "out 日志存在"
pid1="$(head -n1 "$INSTALL/.run/connector.pid" | tr -d '[:space:]')"
wait_online "$CLI_MAIN/feedstock-connector" "$INSTALL" 10 && ok "status online=true（中心收到心跳）" || fail "status 未显示 online=true"

"$CLI_MAIN/feedstock-connector" --home "$INSTALL" status --json >"$WORK/status.json" 2>"$WORK/status.err"; rc=$?
assert_rc 0 "$rc" "status --json 退出码"
python3 - "$WORK/status.json" "$INSTALL" <<'PY' && ok "status --json 固定 8 字段" || fail "status --json 字段不符"
import json, sys
data = json.load(open(sys.argv[1], encoding="utf-8"))
want = ["install_kind", "install_dir", "config_path", "pat_file", "center_url", "process_state", "online", "control_entry"]
if list(data.keys()) != want:
    print("keys:", list(data.keys()), file=sys.stderr); sys.exit(1)
if data["install_kind"] != "standalone" or data["install_dir"] != sys.argv[2] or data["online"] is not True:
    print("values:", data, file=sys.stderr); sys.exit(1)
PY
"$CLI_MAIN/feedstock-connector" --home "$INSTALL" info --json >"$WORK/info.json" 2>/dev/null
python3 - "$WORK/info.json" "$INSTALL" "$MPORT" <<'PY' && ok "info --json 固定 9 字段" || fail "info --json 字段不符"
import json, sys
data = json.load(open(sys.argv[1], encoding="utf-8"))
want = ["install_format", "install_kind", "install_dir", "config_path", "pat_file", "center_url", "control_entry", "source_version", "mcp_url"]
if list(data.keys()) != want:
    print("keys:", list(data.keys()), file=sys.stderr); sys.exit(1)
if data["install_format"] != 1 or data["install_dir"] != sys.argv[2] or data["mcp_url"] != f"http://127.0.0.1:{sys.argv[3]}/mcp":
    print("values:", data, file=sys.stderr); sys.exit(1)
PY
"$CLI_MAIN/feedstock-connector" --home "$INSTALL" mcp config --client >"$WORK/mcp-client.json" 2>/dev/null
python3 - "$WORK/mcp-client.json" "$MPORT" "$INSTALL/data/secrets/pat.txt" <<'PY' && ok "mcp config --client 可粘贴 JSON（仅 url+headers）" || fail "mcp config --client 输出不符"
import json, sys
data = json.load(open(sys.argv[1], encoding="utf-8"))
srv = data["mcpServers"]["feedstock_mcp"]
pat = open(sys.argv[3], encoding="utf-8").read().strip()
if set(srv.keys()) != {"url", "headers"} or srv["url"] != f"http://127.0.0.1:{sys.argv[2]}/mcp":
    print("server:", srv, file=sys.stderr); sys.exit(1)
if srv["headers"].get("Authorization") != "Bearer " + pat:
    print("authorization mismatch", file=sys.stderr); sys.exit(1)
PY
"$CLI_MAIN/feedstock-connector" --home "$INSTALL" mcp config --json >"$WORK/mcp-json.json" 2>/dev/null
python3 - "$WORK/mcp-json.json" "$INSTALL/data" <<'PY' && ok "mcp config --json 字段与宿主数据目录一致" || fail "mcp config --json 不符"
import json, sys
data = json.load(open(sys.argv[1], encoding="utf-8"))
for key in ("transport", "url", "headers", "ca_file", "ca_fingerprint", "data_dir", "download_command", "mcpServers", "instructions"):
    if key not in data:
        print("missing", key, file=sys.stderr); sys.exit(1)
if data["transport"] != "streamable-http" or data["data_dir"] != sys.argv[2]:
    print("values:", data.get("transport"), data.get("data_dir"), file=sys.stderr); sys.exit(1)
want_cmd = "feedstock-connector-agent --work-root <data> download --project-id <uuid> --file-id <uuid> --out <path>"
if data["download_command"] != want_cmd:
    print("download_command:", data["download_command"], file=sys.stderr); sys.exit(1)
for token in ("feedstock-connector-agent", "feedstock_get_ingest_guide", "feedstock_get_ingest_work_root", "guide/validate/ingest/download"):
    if token not in data["instructions"]:
        print("instructions missing:", token, file=sys.stderr); sys.exit(1)
for bad in ("feedstock-connector-download", "feedstock-connector-ingest", "feedstock-connector ingest", "feedstock-connector download"):
    if bad in data["instructions"]:
        print("instructions legacy:", bad, file=sys.stderr); sys.exit(1)
PY
mcp_out="$(assert_mcp_surface "$INSTALL" "$MPORT" "$INSTALL/data/secrets/pat.txt" "$ROOT/spec/mcp/server.json" 2>&1)" && ok "MCP 五工具/instructions/guide/work_root 符合契约（独立包）" || fail "MCP 契约检查失败: $(printf '%s' "$mcp_out" | head -c 300)"

"$CLI_MAIN/feedstock-connector" --home "$INSTALL" logs --lines 5 >"$WORK/logs.out" 2>"$WORK/logs.err"; rc=$?
assert_rc 0 "$rc" "logs --lines 5 退出码"
assert_contains "connector" "$WORK/logs.out" "logs 输出包含连接器日志"

# 记录 data/ 哈希与关键身份
data_hash() { ( cd "$1/data" && find . -type f ! -path './.ingest-tmp/*' -printf '%P\n' | LC_ALL=C sort | while IFS= read -r f; do sha256sum "$f"; done ); }
cp "$INSTALL/data/connector.json" "$WORK/connector-before.json"
cp "$INSTALL/data/secrets/pat.txt" "$WORK/pat-before.txt"
connector_id_before="$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["connector_id"])' "$INSTALL/data/connector.json")"
data_before="$(data_hash "$INSTALL")"

# ---------------------------------------------------------------------------
section "C. 升级（保留 data/）与 --reconfigure 换端口"
# ---------------------------------------------------------------------------
# 旧版 agent 工具残留：升级时应清理本项目旧工具（版本输出匹配旧名称）。
make_owned_tool "$CLI_MAIN/feedstock-connector-download" "feedstock-connector-download 0.0.9-legacy"
make_owned_tool "$CLI_MAIN/feedstock-connector-ingest" "feedstock-connector-ingest 0.0.9-legacy"
install_primary "$INSTALL" "$CLI_MAIN" "$PORT" "$MPORT" >"$WORK/upgrade.log" 2>&1; rc=$?
assert_rc 0 "$rc" "同目录重跑安装器（升级）退出码"
if [ "$rc" -ne 0 ]; then tail -n 30 "$WORK/upgrade.log" >&2; fi
assert_contains "复用已有配置" "$WORK/upgrade.log" "升级跳过 setup 并复用配置"
assert_absent "$CLI_MAIN/feedstock-connector-download" "升级清理旧 feedstock-connector-download 残留"
assert_absent "$CLI_MAIN/feedstock-connector-ingest" "升级清理旧 feedstock-connector-ingest 残留"
assert_exec "$CLI_MAIN/feedstock-connector-agent" "升级保留/更新 agent CLI"
assert_contains "已清理旧版 agent 工具残留" "$WORK/upgrade.log" "升级日志提示旧残留清理（不打印旧工具名）"
assert_eq "$installed_at" "$(env_get "$INSTALL/install.env" INSTALLED_AT)" "升级保留 INSTALLED_AT"
assert_eq "$RELEASE_VERSION" "$(env_get "$INSTALL/install.env" SOURCE_VERSION)" "升级后版本一致"
assert_eq "$connector_id_before" "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["connector_id"])' "$INSTALL/data/connector.json")" "升级保留连接器身份"
assert_eq "$(cat "$WORK/pat-before.txt")" "$(cat "$INSTALL/data/secrets/pat.txt")" "升级保留 PAT"
assert_eq "$data_before" "$(data_hash "$INSTALL")" "升级保留 data/ 全部文件"
wait_service_up "$INSTALL" 30 && ok "升级后服务就绪" || fail "升级后服务未就绪"
wait_online "$CLI_MAIN/feedstock-connector" "$INSTALL" 10 && ok "升级后仍在线" || fail "升级后未在线"

# 未 --reconfigure 变更端口：拒绝且不改现有状态
newp="$(free_port)"; newm="$(free_port)"
while [ "$newp" = "$PORT" ] || [ "$newm" = "$PORT" ] || [ "$newm" = "$newp" ]; do newp="$(free_port)"; newm="$(free_port)"; done
run_installer "$PKG" --non-interactive --install-dir "$INSTALL" --port "$newp" --mcp-port "$newm" --no-trust-system-ca --cli-dir "$CLI_MAIN" >"$WORK/portchange.log" 2>&1; rc=$?
assert_rc 2 "$rc" "未 --reconfigure 变更端口被拒绝"
assert_contains "--reconfigure" "$WORK/portchange.log" "端口变更提示 --reconfigure"
assert_eq "$PORT" "$(env_get "$INSTALL/install.env" CONNECTOR_PORT)" "拒绝后 install.env 端口未变"
assert_eq "$PORT" "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["listen_port"])' "$INSTALL/data/connector.json")" "拒绝后 connector.json 端口未变"

# --reconfigure 换端口与 MCP 端口
run_installer "$PKG" --non-interactive --install-dir "$INSTALL" --reconfigure --port "$newp" --mcp-port "$newm" --no-trust-system-ca --cli-dir "$CLI_MAIN" >"$WORK/reconfigure.log" 2>&1; rc=$?
assert_rc 0 "$rc" "--reconfigure 换端口退出码"
if [ "$rc" -ne 0 ]; then tail -n 40 "$WORK/reconfigure.log" >&2; fi
assert_eq "$newp" "$(env_get "$INSTALL/install.env" CONNECTOR_PORT)" "重配后 install.env CONNECTOR_PORT"
assert_eq "$newm" "$(env_get "$INSTALL/install.env" MCP_PORT)" "重配后 install.env MCP_PORT"
assert_eq "$newp" "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["listen_port"])' "$INSTALL/data/connector.json")" "重配后 connector.json listen_port"
assert_eq "$newm" "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["mcp_listen_port"])' "$INSTALL/data/connector.json")" "重配后 connector.json mcp_listen_port"
assert_eq "$connector_id_before" "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["connector_id"])' "$INSTALL/data/connector.json")" "重配保留连接器身份"
assert_eq "$(cat "$WORK/pat-before.txt")" "$(cat "$INSTALL/data/secrets/pat.txt")" "重配保留 PAT"
wait_service_up "$INSTALL" 30 && ok "重配后服务在新端口就绪" || fail "重配后服务未就绪"
wait_online "$CLI_MAIN/feedstock-connector" "$INSTALL" 10 && ok "重配后在线（新端口）" || fail "重配后未在线"
PORT="$newp"; MPORT="$newm"

# 停止/启动与数据保留
"$CLI_MAIN/feedstock-connector" --home "$INSTALL" stop >"$WORK/stop.log" 2>&1; rc=$?
assert_rc 0 "$rc" "stop 退出码"
assert_contains "数据目录已保留" "$WORK/stop.log" "stop 保留数据"
sleep 0.3
assert_eq "stopped" "$("$CLI_MAIN/feedstock-connector" --home "$INSTALL" status --json | python3 -c 'import json,sys;print(json.load(sys.stdin)["process_state"])')" "stop 后 process_state=stopped"
"$CLI_MAIN/feedstock-connector" --home "$INSTALL" start >"$WORK/start.log" 2>&1; rc=$?
assert_rc 0 "$rc" "start 退出码"
wait_service_up "$INSTALL" 20 && ok "start 后就绪" || fail "start 后未就绪"

# ---------------------------------------------------------------------------
section "D. CLI 冲突（未知文件退出 3 / --force-cli / 旧 marker 自动更新）"
# ---------------------------------------------------------------------------
CONFLICT_INSTALL="$WORK/conflict-install"; CONFLICT_CLI="$WORK/cli-conflict"
INSTALL_DIRS+=("$CONFLICT_INSTALL")
mkdir -p "$CONFLICT_CLI"; printf '#!/bin/sh\necho unknown\n' >"$CONFLICT_CLI/feedstock-connector"; chmod 0755 "$CONFLICT_CLI/feedstock-connector"
unknown_before="$(sha256sum "$CONFLICT_CLI/feedstock-connector" | awk '{print $1}')"
read -r cp cm < <(free_port_pair)
install_primary "$CONFLICT_INSTALL" "$CONFLICT_CLI" "$cp" "$cm" >"$WORK/conflict.log" 2>&1; rc=$?
assert_rc 3 "$rc" "未知同名 CLI 文件非交互拒绝退出 3"
assert_contains "--force-cli" "$WORK/conflict.log" "冲突提示 --force-cli"
assert_eq "$unknown_before" "$(sha256sum "$CONFLICT_CLI/feedstock-connector" | awk '{print $1}')" "冲突时未知文件未被覆盖"
assert_absent "$CONFLICT_INSTALL/install.env" "CLI 冲突预检失败不修改安装目录"

install_primary "$CONFLICT_INSTALL" "$CONFLICT_CLI" "$cp" "$cm" --force-cli >"$WORK/conflict-force.log" 2>&1; rc=$?
assert_rc 0 "$rc" "--force-cli 覆盖未知文件并安装成功"
assert_eq "feedstock-connector $RELEASE_VERSION" "$("$CONFLICT_CLI/feedstock-connector" --version | head -n1)" "--force-cli 后为本项目 Go CLI"
assert_eq "$CONFLICT_INSTALL" "$(cat "$XDG_CONFIG_HOME/feedstock-connector/current")" "conflict 安装更新指针"
wait_service_up "$CONFLICT_INSTALL" 30 && ok "conflict 安装服务就绪" || fail "conflict 安装服务未就绪"
HOME="$HOME" XDG_CONFIG_HOME="$XDG_CONFIG_HOME" "$CONFLICT_CLI/feedstock-connector" uninstall --yes >"$WORK/conflict-uninstall.log" 2>&1; rc=$?
assert_rc 0 "$rc" "conflict 安装卸载退出码"
assert_absent "$CONFLICT_CLI/feedstock-connector" "卸载（指针 self）移除全局 CLI"
assert_absent "$XDG_CONFIG_HOME/feedstock-connector/current" "卸载（指针 self）移除指针"
assert_dir "$CONFLICT_INSTALL/data" "conflict 卸载默认保留 data/（安装目录仅剩 data）"
assert_absent "$CONFLICT_INSTALL/app" "conflict 卸载移除 app/"

# 旧 marker 全局 CLI 自动更新（不要求 --force-cli）
MARKER_CLI="$WORK/cli-marker"
mkdir -p "$MARKER_CLI"
cat >"$MARKER_CLI/feedstock-connector" <<'EOF'
#!/usr/bin/env bash
# feedstock-connector-managed: v1
echo old-managed-cli
EOF
chmod 0755 "$MARKER_CLI/feedstock-connector"
read -r mp mm < <(free_port_pair)
install_primary "$CONFLICT_INSTALL" "$MARKER_CLI" "$mp" "$mm" >"$WORK/marker.log" 2>&1; rc=$?
assert_rc 0 "$rc" "旧 marker CLI 自动更新成功（无需 --force-cli）"
assert_eq "feedstock-connector $RELEASE_VERSION" "$("$MARKER_CLI/feedstock-connector" --version | head -n1)" "旧 marker CLI 被替换为 Go 二进制"
wait_service_up "$CONFLICT_INSTALL" 30 && ok "marker 安装服务就绪" || fail "marker 安装服务未就绪"
HOME="$HOME" XDG_CONFIG_HOME="$XDG_CONFIG_HOME" "$MARKER_CLI/feedstock-connector" uninstall --yes >/dev/null 2>&1 || true
assert_absent "$MARKER_CLI/feedstock-connector" "marker 安装卸载移除 CLI"

# ---------------------------------------------------------------------------
section "E. 基线 Node 布局升级（安全停止旧进程/清理旧文件/保留 data）"
# ---------------------------------------------------------------------------
LEGACY="$WORK/legacy-install"; LEGACY_CLI="$WORK/cli-legacy"
INSTALL_DIRS+=("$LEGACY")
# 使用 primary 的 data（连接器身份/PAT/配置已由 fake 中心签发）；升级后由新 Go 进程继续使用。
"$CLI_MAIN/feedstock-connector" --home "$INSTALL" stop >/dev/null 2>&1 || true
sleep 0.5
mkdir -p "$LEGACY/data" "$LEGACY/app/dist" "$LEGACY/.run" "$LEGACY/logs" "$LEGACY_CLI"
cp -a "$INSTALL/data/." "$LEGACY/data/"
config_port="$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["listen_port"])' "$LEGACY/data/connector.json")"
config_mcp="$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["mcp_listen_port"])' "$LEGACY/data/connector.json")"
printf '// legacy node server placeholder\n' >"$LEGACY/app/dist/server.js"
printf '// legacy node cli placeholder\n' >"$LEGACY/app/dist/cli.js"
printf '#!/usr/bin/env bash\n# 旧版 Node 控制入口占位：stop 直接成功\nexit 0\n' >"$LEGACY/connector.sh"; chmod 0755 "$LEGACY/connector.sh"
printf 'legacy helper\n' >"$LEGACY/connector-ca-trust.sh"
printf 'legacy helper\n' >"$LEGACY/connector-control.sh"
printf 'legacy helper\n' >"$LEGACY/connector-cli.sh"
printf 'legacy helper\n' >"$LEGACY/connector-cli-install.sh"
mkdir -p "$LEGACY/skills" "$LEGACY/data/skills" "$LEGACY/data/.download-tmp/old"
cat >"$LEGACY_CLI/feedstock-connector" <<'EOF'
#!/usr/bin/env bash
# feedstock-connector-managed: v1
echo legacy-node-cli
EOF
chmod 0755 "$LEGACY_CLI/feedstock-connector"
make_owned_tool "$LEGACY_CLI/feedstock-connector-download" "feedstock-connector-download 0.0.9-legacy"
make_owned_tool "$LEGACY_CLI/feedstock-connector-ingest" "feedstock-connector-ingest 0.0.9-legacy"
cat >"$LEGACY/install.env" <<EOF
INSTALL_FORMAT=1
INSTALL_KIND=standalone
INSTALL_DIR=$LEGACY
APP_DIR=$LEGACY/app
DATA_DIR=$LEGACY/data
CONNECTOR_DATA_DIR=$LEGACY/data
CONNECTOR_PORT=$config_port
MCP_PORT=$config_mcp
SOURCE_VERSION=0.0.9-legacy000
SOURCE_APP_VERSION=0.0.9
SOURCE_COMMIT=0000000000000000000000000000000000000000
INSTALLED_AT=2026-01-01T00:00:00Z
UPDATED_AT=2026-01-01T00:00:00Z
GLOBAL_CLI_PATH=$LEGACY_CLI/feedstock-connector
EOF
# 模拟旧 Node 服务进程：命令行包含 server.js 与本安装 connector.json
python3 -c 'import time; time.sleep(180)' server.js --config "$LEGACY/data/connector.json" >/dev/null 2>&1 &
LEGACY_NODE_PID=$!
printf '%s\n' "$LEGACY_NODE_PID" >"$LEGACY/.run/connector.pid"
sleep 0.3
assert_eq "$connector_id_before" "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["connector_id"])' "$LEGACY/data/connector.json")" "旧布局 data 就绪"
run_installer "$PKG" --non-interactive --install-dir "$LEGACY" --no-trust-system-ca --cli-dir "$LEGACY_CLI" >"$WORK/legacy-upgrade.log" 2>&1; rc=$?
assert_rc 0 "$rc" "旧 Node 布局升级退出码"
if [ "$rc" -ne 0 ]; then tail -n 40 "$WORK/legacy-upgrade.log" >&2; fi
sleep 0.5
if kill -0 "$LEGACY_NODE_PID" 2>/dev/null; then fail "旧 Node 进程未被停止（pid $LEGACY_NODE_PID）"; kill -9 "$LEGACY_NODE_PID" 2>/dev/null || true; else ok "旧 Node 进程已被安全停止"; fi
assert_absent "$LEGACY/app/dist" "升级后 app/dist 已清理"
assert_absent "$LEGACY/app/runtime" "升级后 app/runtime 不存在"
assert_absent "$LEGACY/connector-ca-trust.sh" "升级后旧 connector-ca-trust.sh 已清理"
assert_absent "$LEGACY/connector-control.sh" "升级后旧 connector-control.sh 已清理"
assert_absent "$LEGACY/connector-cli.sh" "升级后旧 connector-cli.sh 已清理"
assert_absent "$LEGACY/skills" "升级后旧 skills/ 已清理"
assert_absent "$LEGACY/data/skills" "升级后 data/skills 已清理"
assert_absent "$LEGACY/data/.download-tmp" "升级后旧 .download-tmp 已清理"
assert_exec "$LEGACY/app/bin/feedstock-connector" "升级后 app/bin 新二进制就绪"
assert_exec "$LEGACY/app/bin/feedstock-connector-agent" "升级后 app/bin agent CLI 就绪"
assert_absent "$LEGACY_CLI/feedstock-connector-download" "旧布局升级清理旧下载工具"
assert_absent "$LEGACY_CLI/feedstock-connector-ingest" "旧布局升级清理旧接入工具"
assert_exec "$LEGACY_CLI/feedstock-connector-agent" "旧布局升级安装 agent CLI"
assert_eq "feedstock-connector $RELEASE_VERSION" "$("$LEGACY_CLI/feedstock-connector" --version | head -n1)" "旧 marker CLI 升级为 Go CLI"
assert_eq "$RELEASE_VERSION" "$(env_get "$LEGACY/install.env" SOURCE_VERSION)" "升级后 install.env 版本更新"
assert_eq "2026-01-01T00:00:00Z" "$(env_get "$LEGACY/install.env" INSTALLED_AT)" "旧 INSTALLED_AT 保留"
assert_eq "$connector_id_before" "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["connector_id"])' "$LEGACY/data/connector.json")" "旧 data 连接器身份保留"
assert_eq "$(cat "$WORK/pat-before.txt")" "$(cat "$LEGACY/data/secrets/pat.txt")" "旧 data PAT 保留"
wait_service_up "$LEGACY" 30 && ok "升级后新 Go 服务启动就绪" || fail "旧布局升级后服务未就绪"
wait_online "$LEGACY_CLI/feedstock-connector" "$LEGACY" 10 && ok "升级后连接器在线" || fail "旧布局升级后未在线"
HOME="$HOME" XDG_CONFIG_HOME="$XDG_CONFIG_HOME" "$LEGACY_CLI/feedstock-connector" uninstall --yes >"$WORK/legacy-uninstall.log" 2>&1; rc=$?
assert_rc 0 "$rc" "旧布局升级实例卸载退出码"
assert_dir "$LEGACY/data" "旧布局升级实例卸载保留 data/"
assert_absent "$LEGACY_CLI/feedstock-connector" "旧布局升级实例卸载移除 CLI"

# 还原 primary 指针以便后续卸载测试
"$CLI_MAIN/feedstock-connector" use "$INSTALL" >/dev/null 2>&1 || true

# ---------------------------------------------------------------------------
section "F. 宿主系统信任（fake root/命令；不改宿主信任）"
# ---------------------------------------------------------------------------
FAKEBIN="$WORK/fakebin"; FAKEROOT="$WORK/fakeroot"
mkdir -p "$FAKEBIN" "$FAKEROOT/etc/ssl/certs" "$FAKEROOT/usr/local/share/ca-certificates"
printf 'debian\n' >"$FAKEROOT/etc/debian_version"
: >"$FAKEROOT/etc/ssl/certs/ca-certificates.crt"
cat >"$FAKEBIN/install" <<'EOF'
#!/usr/bin/env bash
exec /usr/bin/install "$@"
EOF
cat >"$FAKEBIN/update-ca-certificates" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
root="${CONNECTOR_CA_TRUST_ROOT:?}"
anchor="$root/usr/local/share/ca-certificates/feedstock-connector-ca.crt"
bundle="$root/etc/ssl/certs/ca-certificates.crt"
[ -f "$anchor" ] || exit 1
cat "$anchor" >>"$bundle"
exit 0
EOF
chmod 0755 "$FAKEBIN/install" "$FAKEBIN/update-ca-certificates"
FAKE_TRUST_ENV=(CONNECTOR_CA_TRUST_ROOT="$FAKEROOT" CONNECTOR_CA_TRUST_EUID=0 PATH="$FAKEBIN:$PATH")

TRUST_INSTALL="$WORK/trust-install"; TRUST_CLI="$WORK/cli-trust"
INSTALL_DIRS+=("$TRUST_INSTALL")
read -r tp tm < <(free_port_pair)
env "${FAKE_TRUST_ENV[@]}" bash "$PKG/install-connector.sh" --non-interactive --install-dir "$TRUST_INSTALL" --port "$tp" --mcp-port "$tm" \
  --trust-system-ca --cli-dir "$TRUST_CLI" -- --center-url "$CENTER_URL" --ca-fingerprint "$CA_FP" --username alice --password-file "$WORK/alice-pw.txt" \
  --external-ip 127.0.0.1 --public-fetch-origin "https://127.0.0.1:$tp" >"$WORK/trust-install.log" 2>&1; rc=$?
assert_rc 0 "$rc" "--trust-system-ca（fake root）安装退出码"
if [ "$rc" -ne 0 ]; then tail -n 30 "$WORK/trust-install.log" >&2; fi
assert_eq "installed" "$(env_get "$TRUST_INSTALL/install.env" CA_TRUST_STATE)" "fake root 信任安装记录 CA_TRUST_STATE=installed"
assert_file "$FAKEROOT/usr/local/share/ca-certificates/feedstock-connector-ca.crt" "fake root 写入部署 CA 锚文件"
assert_contains "feedstock-connector-ca" "$TRUST_INSTALL/install.env" "CA_TRUST_STORE 记录锚文件"
wait_service_up "$TRUST_INSTALL" 30 && ok "信任安装服务就绪" || fail "信任安装服务未就绪"
HOME="$HOME" XDG_CONFIG_HOME="$XDG_CONFIG_HOME" "$TRUST_CLI/feedstock-connector" uninstall --yes >/dev/null 2>&1 || true

# 信任失败不阻塞安装（fake root 的 update 命令失败）
FAKEBIN_FAIL="$WORK/fakebin-fail"; mkdir -p "$FAKEBIN_FAIL"; cp -f "$FAKEBIN/install" "$FAKEBIN_FAIL/install"
cat >"$FAKEBIN_FAIL/update-ca-certificates" <<'EOF'
#!/usr/bin/env bash
exit 1
EOF
chmod 0755 "$FAKEBIN_FAIL/install" "$FAKEBIN_FAIL/update-ca-certificates"
TRUST_FAIL_INSTALL="$WORK/trust-fail-install"; TRUST_FAIL_CLI="$WORK/cli-trust-fail"
INSTALL_DIRS+=("$TRUST_FAIL_INSTALL")
read -r tfp tfm < <(free_port_pair)
rm -rf "$FAKEROOT/usr/local/share/ca-certificates/feedstock-connector-ca.crt"
: >"$FAKEROOT/etc/ssl/certs/ca-certificates.crt"
env CONNECTOR_CA_TRUST_ROOT="$FAKEROOT" CONNECTOR_CA_TRUST_EUID=0 PATH="$FAKEBIN_FAIL:$PATH" bash "$PKG/install-connector.sh" --non-interactive \
  --install-dir "$TRUST_FAIL_INSTALL" --port "$tfp" --mcp-port "$tfm" --trust-system-ca --cli-dir "$TRUST_FAIL_CLI" -- \
  --center-url "$CENTER_URL" --ca-fingerprint "$CA_FP" --username alice --password-file "$WORK/alice-pw.txt" \
  --external-ip 127.0.0.1 --public-fetch-origin "https://127.0.0.1:$tfp" >"$WORK/trust-fail.log" 2>&1; rc=$?
assert_rc 0 "$rc" "信任失败不阻塞安装（退出码 0）"
assert_eq "not_installed" "$(env_get "$TRUST_FAIL_INSTALL/install.env" CA_TRUST_STATE)" "信任失败如实记录 CA_TRUST_STATE=not_installed"
assert_contains "未安装" "$WORK/trust-fail.log" "信任失败输出提示"
wait_service_up "$TRUST_FAIL_INSTALL" 30 && ok "信任失败仍启动服务" || fail "信任失败后服务未就绪"
HOME="$HOME" XDG_CONFIG_HOME="$XDG_CONFIG_HOME" "$TRUST_FAIL_CLI/feedstock-connector" uninstall --yes >/dev/null 2>&1 || true

# ---------------------------------------------------------------------------
section "G. 卸载（默认保留数据/多实例/--purge-data）"
# ---------------------------------------------------------------------------
"$CLI_MAIN/feedstock-connector" use "$INSTALL" >/dev/null 2>&1 || true
"$CLI_MAIN/feedstock-connector" start >/dev/null 2>&1 || true
wait_service_up "$INSTALL" 20 || true
"$CLI_MAIN/feedstock-connector" uninstall --yes >"$WORK/uninstall.log" 2>&1; rc=$?
assert_rc 0 "$rc" "primary uninstall --yes 退出码"
assert_contains "数据目录已保留" "$WORK/uninstall.log" "卸载默认保留 data/"
assert_dir "$INSTALL/data" "卸载后 data/ 保留"
assert_file "$INSTALL/data/connector.json" "卸载后 connector.json 保留"
assert_absent "$INSTALL/app" "卸载移除 app/"
assert_absent "$INSTALL/connector.sh" "卸载移除 connector.sh"
assert_absent "$INSTALL/install.env" "卸载移除 install.env"
assert_absent "$INSTALL/logs" "卸载移除 logs/"
assert_absent "$CLI_MAIN/feedstock-connector" "卸载（指针 self）移除全局 CLI"
assert_absent "$CLI_MAIN/feedstock-connector-agent" "卸载移除 agent CLI"
assert_absent "$CLI_MAIN/feedstock-connector-download" "卸载不残留旧下载工具"
assert_absent "$CLI_MAIN/feedstock-connector-ingest" "卸载不残留旧接入工具"
assert_absent "$XDG_CONFIG_HOME/feedstock-connector/current" "卸载移除当前实例指针"

# 多实例共享 CLI：卸载非当前指针实例不删 CLI/指针/其他实例
INST_A="$WORK/install-a"; INST_B="$WORK/install-b"; CLI_SHARED="$WORK/cli-shared"
INSTALL_DIRS+=("$INST_A" "$INST_B")
read -r ap am < <(free_port_pair)
install_primary "$INST_A" "$CLI_SHARED" "$ap" "$am" >"$WORK/inst-a.log" 2>&1 || fail "多实例 A 安装失败"
read -r bp bm < <(free_port_pair)
install_primary "$INST_B" "$CLI_SHARED" "$bp" "$bm" >"$WORK/inst-b.log" 2>&1 || fail "多实例 B 安装失败"
assert_eq "$INST_B" "$(cat "$XDG_CONFIG_HOME/feedstock-connector/current")" "后安装实例 B 为当前指针"
wait_service_up "$INST_B" 30 || true
"$CLI_SHARED/feedstock-connector" --home "$INST_A" uninstall --yes >"$WORK/uninstall-a.log" 2>&1; rc=$?
assert_rc 0 "$rc" "非当前指针实例 A 卸载退出码"
assert_absent "$INST_A/app" "实例 A 已卸载"
assert_dir "$INST_A/data" "实例 A data/ 保留"
assert_exec "$CLI_SHARED/feedstock-connector" "卸载实例 A 后共享 CLI 保留"
assert_exec "$CLI_SHARED/feedstock-connector-agent" "卸载实例 A 后共享 agent CLI 保留"
assert_eq "$INST_B" "$(cat "$XDG_CONFIG_HOME/feedstock-connector/current")" "卸载实例 A 后指针仍指向 B"
assert_contains "保留全局 CLI" "$WORK/uninstall-a.log" "指针非 self 时提示保留 CLI"
wait_service_up "$INST_B" 10 && ok "实例 B 仍运行" || fail "实例 B 受实例 A 卸载影响"
"$CLI_SHARED/feedstock-connector" uninstall --purge-data --yes >"$WORK/uninstall-b.log" 2>&1; rc=$?
assert_rc 0 "$rc" "实例 B --purge-data --yes 卸载退出码"
assert_absent "$INST_B/data" "实例 B --purge-data 删除 data/"
assert_absent "$INST_B" "实例 B 安装目录已移除"
assert_absent "$CLI_SHARED/feedstock-connector" "实例 B 卸载移除共享 CLI"
assert_absent "$CLI_SHARED/feedstock-connector-agent" "实例 B 卸载移除共享 agent CLI"
assert_absent "$XDG_CONFIG_HOME/feedstock-connector/current" "实例 B 卸载移除指针"

# ---------------------------------------------------------------------------
printf '\n== 结果 ==\n通过 %d，失败 %d\n' "$PASS" "$FAIL"
if [ "$FAIL" -ne 0 ]; then exit 1; fi
exit 0

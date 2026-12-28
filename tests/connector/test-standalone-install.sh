#!/usr/bin/env bash
# tests/connector/test-standalone-install.sh
#
# Linux 独立包安装器（scripts/install-connector-standalone.sh）自动化测试：
#   - 帮助/参数校验/退出码；顶层安装器打包布局；
#   - 首次安装布局（app/data/connector.sh/install.env）、setup 参数、全局 CLI 与当前实例指针；
#   - 后台 start/stop/restart 与 pid/日志，且不删除 data/；
#   - 升级保留 data/、--reconfigure、旧版遗留目录清理；
#   - 全局 CLI 冲突/--cli-dir/--force-cli；
#   - 卸载默认保留数据、--purge-data 删除数据；
#   - 形态切换与非空目录拒绝、交互确认（伪 TTY，可选）。
#
# 依赖：bash + coreutils + node（用于伪运行时/stub 连接器与 JSON 断言）；不访问网络、不启动 Docker/中心。
# 所有临时文件位于仓库 tmp/ 下，脚本结束时清理。
#
# 用法：
#   bash tests/connector/test-standalone-install.sh
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
INSTALLER="$ROOT/scripts/install-connector-standalone.sh"
CONTROL="$ROOT/scripts/connector-control.sh"
CLI_TEMPLATE="$ROOT/scripts/connector-cli.sh"
CLI_HELPER="$ROOT/scripts/connector-cli-install.sh"
CA_HELPER="$ROOT/scripts/connector-ca-trust.sh"
NODE_BIN="$(command -v node || true)"
# 安全测试接缝：默认 fake root + 宿主信任命令守卫。任何用例若意外触发真实 sudo/install/
# update-ca-*/certutil，会被守卫拦截并记录；末尾断言守卫日志为空（信任专项用例显式使用自己的
# fake root 与 PATH stub，不触碰真实宿主信任）。
TEST_BASE_PATH="$PATH"
PKG_NAME="feedstock-connector-0.1.0-test-linux-x64"
TEST_VERSION="0.1.0-test"
TEST_COMMIT="0123456789abcdef0123456789abcdef01234567"
TEST_RELEASE_VERSION="${TEST_VERSION}-${TEST_COMMIT:0:9}"

if [ -z "$NODE_BIN" ]; then
  echo "node is required for tests/connector/test-standalone-install.sh" >&2
  exit 1
fi

mkdir -p "$ROOT/tmp"
TMP="$(mktemp -d "$ROOT/tmp/connector-standalone-test.XXXXXX")"
DEFAULT_TRUST_ROOT="$TMP/default-trust-root"
mkdir -p "$DEFAULT_TRUST_ROOT"
HOST_GUARD_BIN="$TMP/host-guard-bin"
HOST_TRUST_GUARD_LOG="$TMP/host-trust-guard.log"
mkdir -p "$HOST_GUARD_BIN"
: >"$HOST_TRUST_GUARD_LOG"
export HOST_TRUST_GUARD_LOG
for guard_cmd in sudo install update-ca-certificates update-ca-trust trust certutil certutil.exe; do
  cat >"$HOST_GUARD_BIN/$guard_cmd" <<'GUARD_EOF'
#!/usr/bin/env bash
printf '%s %s\n' "$(basename "$0")" "$*" >>"${HOST_TRUST_GUARD_LOG:-/dev/null}"
echo "host trust guard: blocked real host command: $(basename "$0")" >&2
exit 1
GUARD_EOF
  chmod 0755 "$HOST_GUARD_BIN/$guard_cmd"
done
BASE_PATH="$HOST_GUARD_BIN:$TEST_BASE_PATH"
PKG="$TMP/pkg/$PKG_NAME"
CASE_SEQ=0
C_CASE=""
C_HOME=""
C_XDG=""
C_WORK=""
C_INSTALL=""
C_CLI=""
C_STUB_LOG=""
C_PATH=""

cleanup() {
  if [ -d "$TMP" ]; then
    local pidfile pid
    while IFS= read -r pidfile; do
      [ -n "$pidfile" ] || continue
      pid="$(head -n1 "$pidfile" 2>/dev/null | tr -d '[:space:]')"
      case "$pid" in ''|*[!0-9]*) ;; *) kill -KILL "$pid" 2>/dev/null || true ;; esac
    done < <(find "$TMP" -path '*/.run/connector.pid' -type f 2>/dev/null)
    rm -rf -- "$TMP"
  fi
}
trap cleanup EXIT

PASS=0
FAIL=0
FAILED=()

section() { printf '\n== %s ==\n' "$1"; }
pass() { PASS=$((PASS + 1)); printf '  ok   %s\n' "$1"; }
skip() { printf '  skip %s\n' "$1"; }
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
  if [ "$RC" -eq "$want" ]; then pass "$name"; else fail "$name" "expected exit $want, got $RC; stderr: $(printf '%s' "$ERR" | head -c 500)"; fi
}
assert_nonzero_rc() {
  local name="$1"
  if [ "$RC" -ne 0 ]; then pass "$name"; else fail "$name" "expected non-zero exit, got 0; output: $(printf '%s' "$OUT" | head -c 400)"; fi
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
assert_dir() {
  local name="$1" path="$2"
  if [ -d "$path" ]; then pass "$name"; else fail "$name" "missing directory: $path"; fi
}
assert_no_file() {
  local name="$1" path="$2"
  if [ ! -e "$path" ] && [ ! -L "$path" ]; then pass "$name"; else fail "$name" "unexpected path: $path"; fi
}
assert_exec() {
  local name="$1" path="$2"
  if [ -x "$path" ]; then pass "$name"; else fail "$name" "not executable: $path"; fi
}
assert_mode() {
  local name="$1" path="$2" want="$3" got
  got="$(stat -c '%a' "$path" 2>/dev/null || true)"
  assert_eq "$name" "$want" "$got"
}
assert_absent_substring() {
  local name="$1" path="$2" needle="$3"
  if [ ! -e "$path" ]; then pass "$name"; return 0; fi
  if grep -qF -- "$needle" "$path" 2>/dev/null; then fail "$name" "found <$needle> in $path"; else pass "$name"; fi
}

# 读取 install.env 字段（复用安装辅助的解析规则，支持引号值）。
envv() { # file key
  bash -c 'source "$1"; connector_cli_env_file_get "$2" "$3"' _ "$CLI_HELPER" "$1" "$2"
}

json_get() { # file expr
  "$NODE_BIN" -e '
    const fs = require("node:fs");
    const data = JSON.parse(fs.readFileSync(process.argv[1], "utf8"));
    const value = (0, eval)(process.argv[2]);
    process.stdout.write(typeof value === "string" ? value : JSON.stringify(value));
  ' "$1" "$2"
}

free_port() {
  local seqfile="${TMP:-/tmp}/.free-port-seq" seq=0
  [ -f "$seqfile" ] && seq="$(cat "$seqfile" 2>/dev/null || true)"
  case "$seq" in ''|*[!0-9]*) seq=0 ;; esac
  seq=$((seq + 1))
  printf '%s\n' "$seq" >"$seqfile"
  "$NODE_BIN" -e '
    const net = require("node:net");
    const base = 20000 + (Number(process.argv[1]) % 20) * 1000;
    const seq = Number(process.argv[2]);
    const canBind = (port) => new Promise((resolve) => {
      const s = net.createServer();
      s.once("error", () => resolve(false));
      s.listen(port, "127.0.0.1", () => s.close(() => resolve(true)));
    });
    (async () => {
      for (let i = 0; i < 20; i++) {
        const p = base + ((seq + i) % 100) * 10;
        let ok = true;
        for (let d = 0; d <= 4; d++) ok = ok && (await canBind(p + d));
        if (ok) {
          process.stdout.write(String(p));
          return;
        }
      }
      process.exit(1);
    })();
  ' "$$" "$seq"
}

port_open() { # port
  "$NODE_BIN" -e '
    const net = require("node:net");
    const s = net.connect({ host: "127.0.0.1", port: Number(process.argv[1]) });
    const done = (code) => { try { s.destroy(); } catch {} process.exit(code); };
    s.on("connect", () => done(0));
    s.on("error", () => done(1));
    setTimeout(() => done(1), 800);
  ' "$1" >/dev/null 2>&1
}

wait_pid_gone() { # pid
  local i
  for i in $(seq 1 60); do
    kill -0 "$1" 2>/dev/null || return 0
    sleep 0.1
  done
  return 1
}

new_case() { # name
  CASE_SEQ=$((CASE_SEQ + 1))
  C_CASE="$TMP/case-$CASE_SEQ-$1"
  C_HOME="$C_CASE/home"
  C_XDG="$C_HOME/.config"
  C_WORK="$C_CASE/work"
  C_INSTALL="$C_CASE/install"
  C_CLI="$C_HOME/.local/bin"
  C_STUB_LOG="$C_CASE/stub.log"
  C_PATH="$BASE_PATH"
  mkdir -p "$C_HOME" "$C_XDG" "$C_WORK"
  : >"$C_STUB_LOG"
}

# run_case <stdin-file|-> <command...>：在隔离 HOME/XDG/PATH 与 case 工作目录运行命令。
run_case() {
  local in="$1"; shift
  local out="$TMP/.out" err="$TMP/.err"
  local run_path="${RUN_PATH:-$C_PATH}"
  local -a trust_envs=(
    "CONNECTOR_CA_TRUST_ROOT=${RUN_TRUST_ROOT:-$DEFAULT_TRUST_ROOT}"
    "CONNECTOR_CA_TRUST_EUID=${RUN_TRUST_EUID:-}"
    "TRUST_STUB_LOG=${RUN_TRUST_STUB_LOG:-}"
    "TRUST_STUB_FAIL_FLAG=${RUN_TRUST_FAIL_FLAG:-}"
    "HOST_TRUST_GUARD_LOG=$HOST_TRUST_GUARD_LOG"
  )
  if [ "$in" = "-" ]; then
    ( cd "$C_WORK" && env HOME="$C_HOME" XDG_CONFIG_HOME="$C_XDG" PATH="$run_path" STUB_TEST_LOG="$C_STUB_LOG" "${trust_envs[@]}" "$@" </dev/null ) >"$out" 2>"$err"
  else
    ( cd "$C_WORK" && env HOME="$C_HOME" XDG_CONFIG_HOME="$C_XDG" PATH="$run_path" STUB_TEST_LOG="$C_STUB_LOG" "${trust_envs[@]}" "$@" ) <"$in" >"$out" 2>"$err"
  fi
  RC=$?
  OUT="$(cat "$out")"
  ERR="$(cat "$err")"
}

run_pty() { # input command...
  local input="$1"; shift
  local cmd="" a out="$TMP/.out" err="$TMP/.err"
  for a in "$@"; do cmd+="$(printf '%q' "$a") "; done
  ( cd "$C_WORK" && printf '%s' "$input" | env HOME="$C_HOME" XDG_CONFIG_HOME="$C_XDG" PATH="$C_PATH" STUB_TEST_LOG="$C_STUB_LOG" CONNECTOR_CA_TRUST_ROOT="${RUN_TRUST_ROOT:-$DEFAULT_TRUST_ROOT}" HOST_TRUST_GUARD_LOG="$HOST_TRUST_GUARD_LOG" script -qec "$cmd" /dev/null ) >"$out" 2>"$err"
  RC=$?
  OUT="$(cat "$out")"
  ERR="$(cat "$err")"
}

# ---------------------------------------------------------------------------
# 伪造独立包（stub 运行时/CLI/server/状态查询；不访问网络）
# ---------------------------------------------------------------------------
write_stub_cli() {
  local file="$1"
  cat >"$file" <<'STUB_CLI_EOF'
#!/usr/bin/env node
'use strict';
const fs = require('node:fs');
const path = require('node:path');
const argv = process.argv.slice(2);
const logPath = process.env.STUB_TEST_LOG || '';
function record(cmd) {
  if (logPath) fs.appendFileSync(logPath, JSON.stringify({ cmd, argv }) + '\n');
}
function argValue(name) {
  const i = argv.indexOf(name);
  return i >= 0 ? argv[i + 1] : undefined;
}
const cmd = argv[0];
if (cmd === 'setup' && argv.includes('--help')) {
  console.log('stub setup help: --non-interactive --ca-fingerprint --pat-file --public-fetch-origin --external-ip --extra-san');
  process.exit(0);
}
if (cmd === 'setup') {
  record('setup');
  if (process.env.STUB_SETUP_FAIL === '1') {
    console.error('stub setup refused');
    process.exit(2);
  }
  const installDir = argValue('--install-dir');
  if (!installDir) {
    console.error('stub setup: missing --install-dir');
    process.exit(2);
  }
  const port = Number(argValue('--listen-port') || '9044');
  fs.mkdirSync(path.join(installDir, 'secrets'), { recursive: true });
  fs.mkdirSync(path.join(installDir, 'storage'), { recursive: true });
  const cfgPath = path.join(installDir, 'connector.json');
  let previous = {};
  try { previous = JSON.parse(fs.readFileSync(cfgPath, 'utf8')); } catch {}
  const explicitMcp = argValue('--mcp-port');
  const previousMcp = Number(previous.mcp_listen_port);
  const mcpPort = Number(explicitMcp || (Number.isInteger(previousMcp) && previousMcp >= 1 && previousMcp <= 65535 && previousMcp !== port ? previousMcp : port + 1));
  if (!Number.isInteger(mcpPort) || mcpPort < 1 || mcpPort > 65535 || mcpPort === port) {
    console.error('stub setup: invalid MCP port');
    process.exit(2);
  }
  const cfg = {
    connector_id: '11111111-2222-4333-8444-555555555555',
    credential: 'fsc_stub_credential_do_not_leak',
    center_url: argValue('--center-url') || previous.center_url || 'https://center.test:9043',
    ca_cert_file: path.join(installDir, 'secrets', 'ca.crt'),
    listen_host: argValue('--listen-host') || previous.listen_host || '127.0.0.1',
    listen_port: port,
    mcp_listen_port: mcpPort,
    public_fetch_origin: argValue('--public-fetch-origin') || previous.public_fetch_origin || ('https://127.0.0.1:' + port),
    external_ip: argValue('--external-ip') || previous.external_ip || '127.0.0.1',
    extra_sans: [],
    storage_dir: path.join(installDir, 'storage'),
    allowed_origins: [],
    software_version: argValue('--software-version') || '0.1.0-test',
    heartbeat_interval_ms: 1000,
  };
  fs.writeFileSync(cfgPath, JSON.stringify(cfg, null, 2) + '\n', { mode: 0o600 });
  fs.writeFileSync(path.join(installDir, 'secrets', 'pat.txt'), 'fspat_stub_pat_do_not_leak\n', { mode: 0o600 });
  fs.writeFileSync(path.join(installDir, 'secrets', 'ca.crt'), 'stub-ca\n', { mode: 0o600 });
  console.log('Setup 完成（stub）');
  process.exit(0);
}
if (cmd === 'download') {
  record('download');
  if (argv.includes('--help') || argv.includes('-h')) {
    console.log('stub download help: --project-id --file-id --out --force --json');
    process.exit(0);
  }
  if (process.env.STUB_DOWNLOAD_EXIT) process.exit(Number(process.env.STUB_DOWNLOAD_EXIT));
  const out = argValue('--out') || '';
  const content = process.env.STUB_DOWNLOAD_CONTENT || 'stub standalone payload';
  const buf = Buffer.from(content, 'utf8');
  fs.mkdirSync(path.dirname(out), { recursive: true });
  fs.writeFileSync(out, buf, { mode: 0o600 });
  const sha = require('node:crypto').createHash('sha256').update(buf).digest('hex');
  const projectId = argValue('--project-id') || '';
  const fileId = argValue('--file-id') || '';
  if (argv.includes('--json')) {
    console.log(JSON.stringify({ file_id: fileId, project_id: projectId, path: out, bytes: buf.length, sha256: sha, content_hash: sha }));
  } else {
    console.log('已下载文件到：' + out);
  }
  process.exit(0);
}
if (cmd === 'ingest') {
  record('ingest');
  console.log(JSON.stringify({ status: 'created' }));
  process.exit(0);
}
if (cmd === '--version' || cmd === '-V') {
  console.log('feedstock-connector 0.1.0-test-012345678');
  process.exit(0);
}
if (cmd === '--help' || cmd === '-h' || cmd === undefined) {
  console.log('stub connector cli: setup ingest');
  process.exit(0);
}
console.error('stub connector cli: unknown command ' + cmd);
process.exit(2);
STUB_CLI_EOF
  chmod 0755 "$file"
}

write_stub_server() {
  local file="$1"
  cat >"$file" <<'STUB_SERVER_EOF'
#!/usr/bin/env node
'use strict';
const fs = require('node:fs');
const net = require('node:net');
const argv = process.argv.slice(2);
const i = argv.indexOf('--config');
let cfg = {};
try { cfg = i >= 0 ? JSON.parse(fs.readFileSync(argv[i + 1], 'utf8')) : {}; } catch {}
if (process.env.STUB_SERVER_EXIT === '1') {
  console.error(JSON.stringify({ msg: 'stub server refused to start' }));
  process.exit(1);
}
const host = (!cfg.listen_host || cfg.listen_host === '0.0.0.0' || cfg.listen_host === '::') ? '127.0.0.1' : cfg.listen_host;
const port = Number(cfg.listen_port);
const rawMcp = Number(cfg.mcp_listen_port);
const mcpPort = Number.isInteger(rawMcp) && rawMcp >= 1 && rawMcp <= 65535 && rawMcp !== port ? rawMcp : port + 1;
const server = net.createServer((socket) => { socket.end(); });
server.on('error', (err) => {
  console.error(JSON.stringify({ msg: 'stub server error', error: err.code || 'error' }));
  process.exit(1);
});
const mcpServer = net.createServer((socket) => { socket.end(); });
mcpServer.on('error', (err) => {
  console.error(JSON.stringify({ msg: 'stub mcp server error', error: err.code || 'error' }));
  process.exit(1);
});
server.listen(port, host, () => {
  mcpServer.listen(mcpPort, '127.0.0.1', () => {
    console.log(JSON.stringify({ msg: 'connector listening', port, mcp_listen_port: mcpPort }));
  });
});
let stopping = false;
function shutdown() {
  if (stopping) return;
  stopping = true;
  let pending = 2;
  const done = () => { pending -= 1; if (pending <= 0) { console.log(JSON.stringify({ msg: 'connector stopped' })); process.exit(0); } };
  server.close(done);
  mcpServer.close(done);
  setTimeout(() => process.exit(0), 300).unref();
}
process.on('SIGTERM', shutdown);
process.on('SIGINT', shutdown);
STUB_SERVER_EOF
  chmod 0755 "$file"
}

write_stub_instance() {
  local file="$1"
  cat >"$file" <<'STUB_INSTANCE_EOF'
#!/usr/bin/env node
'use strict';
const fs = require('node:fs');
const path = require('node:path');
const argv = process.argv.slice(2);
const cmd = argv[0];
function val(name, dflt) {
  const i = argv.indexOf(name);
  return i >= 0 ? argv[i + 1] : dflt;
}
const installDir = val('--install-dir', process.cwd());
const dataDir = val('--data-dir', path.join(installDir, 'data'));
const displayData = val('--display-data-dir', dataDir);
const state = val('--process-state', 'unknown');
const json = argv.includes('--json');
let cfg = {};
try { cfg = JSON.parse(fs.readFileSync(path.join(dataDir, 'connector.json'), 'utf8')); } catch {}
let sourceVersion = 'unknown';
try {
  const text = fs.readFileSync(path.join(installDir, 'install.env'), 'utf8');
  const m = /^SOURCE_VERSION=(.*)$/m.exec(text);
  if (m) sourceVersion = m[1].replace(/^"|"$/g, '');
} catch {}
let mcpUrl = null;
{
  const lp = Number(cfg.listen_port);
  const rawMcp = Number(cfg.mcp_listen_port);
  const mp = Number.isInteger(rawMcp) && rawMcp >= 1 && rawMcp <= 65535 && rawMcp !== lp ? rawMcp : lp + 1;
  if (Number.isInteger(lp) && lp >= 1 && mp >= 1 && mp <= 65535 && mp !== lp) mcpUrl = 'http://127.0.0.1:' + mp + '/mcp';
}
const status = {
  install_kind: 'standalone',
  install_dir: installDir,
  config_path: path.join(displayData, 'connector.json'),
  pat_file: path.join(displayData, 'secrets', 'pat.txt'),
  center_url: cfg.center_url || '',
  process_state: state,
  online: 'unknown',
  control_entry: path.join(installDir, 'connector.sh'),
};
if (cmd === 'status') {
  if (json) {
    process.stdout.write(JSON.stringify(status, null, 2) + '\n');
    process.exit(0);
  }
  console.log('feedstock 连接器状态（stub）');
  console.log('  进程状态: ' + state);
  console.log('下一步：feedstock-connector start');
  process.exit(0);
}
if (cmd === 'info') {
  const info = {
    install_format: 1,
    install_kind: 'standalone',
    install_dir: installDir,
    config_path: status.config_path,
    pat_file: status.pat_file,
    center_url: status.center_url,
    control_entry: status.control_entry,
    source_version: sourceVersion,
    mcp_url: mcpUrl,
  };
  if (json) {
    process.stdout.write(JSON.stringify(info, null, 2) + '\n');
    process.exit(0);
  }
  console.log('feedstock 连接器安装信息（stub）');
  console.log('  MCP 地址: ' + (mcpUrl || '（未知）'));
  console.log('  版本: ' + sourceVersion);
  process.exit(0);
}
console.error('stub instance: unknown command ' + cmd);
process.exit(2);
STUB_INSTANCE_EOF
  chmod 0755 "$file"
}

stage_fake_package() {
  local pkg="$1"
  mkdir -p "$pkg/dist" "$pkg/runtime/bin" "$pkg/bin" "$pkg/docs"
  cp "$INSTALLER" "$pkg/install-connector.sh"
  cp "$CONTROL" "$pkg/connector-control.sh"
  cp "$CLI_TEMPLATE" "$pkg/connector-cli.sh"
  cp "$CLI_HELPER" "$pkg/connector-cli-install.sh"
  cp "$CA_HELPER" "$pkg/connector-ca-trust.sh"
  chmod 0755 "$pkg/install-connector.sh" "$pkg/connector-control.sh" "$pkg/connector-cli.sh" "$pkg/connector-cli-install.sh" "$pkg/connector-ca-trust.sh"
  ln -s "$NODE_BIN" "$pkg/runtime/bin/node"
  cat >"$pkg/BUILD-INFO.json" <<EOF
{
  "package": "feedstock-connector",
  "version": "$TEST_VERSION",
  "release_version": "$TEST_RELEASE_VERSION",
  "platform": "linux",
  "arch": "x64",
  "commit": "$TEST_COMMIT"
}
EOF
  cat >"$pkg/bin/feedstock-connector" <<'WRAPPER_EOF'
#!/bin/sh
set -eu
DIR=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
exec "$DIR/runtime/bin/node" "$DIR/dist/cli.js" "$@"
WRAPPER_EOF
  chmod 0755 "$pkg/bin/feedstock-connector"
  write_agent_forward_stub() {
    local name="$1" tool="$2"
    cat >"$pkg/$name" <<EOF
#!/usr/bin/env bash
if [ "\${1:-}" = "--version" ]; then printf '$name test\n'; exit 0; fi
home=""
args=()
while [ "\$#" -gt 0 ]; do
  case "\$1" in
    --home) home="\${2:-}"; shift 2 ;;
    --home=*) home="\${1#--home=}"; shift ;;
    *) args+=("\$1"); shift ;;
  esac
done
[ -n "\$home" ] || { echo "missing --home" >&2; exit 2; }
exec "\$home/connector.sh" "$tool" "\${args[@]}"
EOF
    chmod 0755 "$pkg/$name"
  }
  write_agent_forward_stub feedstock-connector-download download
  write_agent_forward_stub feedstock-connector-ingest ingest
  write_stub_cli "$pkg/dist/cli.js"
  write_stub_server "$pkg/dist/server.js"
  write_stub_instance "$pkg/dist/instance.js"
  printf '{"example": true}\n' >"$pkg/config.example.json"
  printf '# connector stub readme\n' >"$pkg/README.md"
  printf '# connector doc\n' >"$pkg/docs/connector.md"
  printf '# connector setup doc\n' >"$pkg/docs/connector-setup.md"
}

stage_fake_package "$PKG"
new_case repo-static

# ---------------------------------------------------------------------------
# 0. 静态检查、帮助与参数校验
# ---------------------------------------------------------------------------
section "静态检查、帮助与参数校验"

if [ -f "$INSTALLER" ]; then
  pass "安装器脚本存在"
else
  fail "安装器脚本存在" "missing: $INSTALLER"
fi
if bash -n "$INSTALLER" 2>"$TMP/bashn.err"; then pass "bash -n 语法检查通过"; else fail "bash -n 语法检查通过" "$(cat "$TMP/bashn.err")"; fi
if grep -qE 'systemctl|systemd-run' "$INSTALLER"; then fail "安装器不调用 systemctl/systemd-run" "found systemd control command"; else pass "安装器不调用 systemctl/systemd-run"; fi
if grep -qE '(^|[^A-Za-z])python3?([^A-Za-z]|$)' "$INSTALLER"; then fail "安装器不依赖系统 Python" "found python reference"; else pass "安装器不依赖系统 Python"; fi
if grep -qE 'command -v (node|python)' "$INSTALLER"; then fail "安装器不探测系统 Node/Python" "found command -v node/python"; else pass "安装器不探测系统 Node/Python"; fi
assert_contains "安装器使用包内 runtime/bin/node" "$(cat "$INSTALLER")" "runtime/bin/node"

run_case - bash "$INSTALLER" --help
assert_rc "--help 退出 0" 0
assert_contains "帮助为中文" "$OUT" "用法:"
assert_contains "帮助包含安装目录选项" "$OUT" "--install-dir"
assert_contains "帮助包含端口选项" "$OUT" "--port"
assert_contains "帮助包含 --reconfigure" "$OUT" "--reconfigure"
assert_contains "帮助包含 --non-interactive" "$OUT" "--non-interactive"
assert_contains "帮助包含 --cli-dir" "$OUT" "--cli-dir"
assert_contains "帮助包含 --force-cli" "$OUT" "--force-cli"
assert_contains "帮助包含 --trust-system-ca" "$OUT" "--trust-system-ca"
assert_contains "帮助包含 --no-trust-system-ca" "$OUT" "--no-trust-system-ca"
assert_contains "帮助说明系统信任默认行为" "$OUT" "已信任不提示"
assert_contains "帮助说明 CONNECTOR_INSTALL_TRUST_CA" "$OUT" "CONNECTOR_INSTALL_TRUST_CA"
assert_contains "帮助说明 setup 参数透传" "$OUT" "-- <setup 参数"
assert_contains "帮助说明全局命令" "$OUT" "feedstock-connector"
assert_contains "帮助说明卸载" "$OUT" "uninstall"
assert_not_contains "帮助不出现技能目录" "$OUT" "skills"
assert_not_contains "帮助不出现技能目录（中文）" "$OUT" "技能"

run_case - bash "$INSTALLER" -h
assert_rc "-h 退出 0" 0
assert_contains "-h 输出帮助" "$OUT" "--install-dir"

# --help 不依赖包内 node/运行时（从仓库脚本直接运行也应成功）。
( cd "$C_WORK" && env -i PATH="/usr/bin:/bin" HOME="$C_HOME" bash "$INSTALLER" --help ) >"$TMP/help-min.out" 2>"$TMP/help-min.err"
RC=$?
OUT="$(cat "$TMP/help-min.out")"
ERR="$(cat "$TMP/help-min.err")"
assert_rc "最小环境中 --help 退出 0" 0
assert_contains "最小环境中 --help 正常输出" "$OUT" "--install-dir"

run_case - bash "$INSTALLER" --definitely-unknown
assert_rc "未知选项退出 2" 2
assert_contains "未知选项给出中文错误" "$ERR" "未知参数"

run_case - bash "$INSTALLER" --install-dir
assert_rc "--install-dir 缺参数退出 2" 2
run_case - bash "$INSTALLER" --port 0
assert_rc "非法端口 0 退出 2" 2
run_case - bash "$INSTALLER" --port abc
assert_rc "非法端口 abc 退出 2" 2
run_case - bash "$INSTALLER" --port 70000
assert_rc "非法端口 70000 退出 2" 2

# 由安装器管理的 setup 参数必须被拒绝，且不创建安装目录。
new_case managed-args
for rejected in "--install-dir $C_CASE/other" "--config $C_CASE/c.json" "--secrets-dir $C_CASE/s" "--storage-dir $C_CASE/st" "--listen-port 9999"; do
  run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_CASE/target" --port "$(free_port)" -- $rejected
  assert_rc "拒绝由安装器管理的 setup 参数: ${rejected%% *}" 2
  assert_contains "拒绝提示说明由安装器管理: ${rejected%% *}" "$ERR" "由安装器管理"
done
assert_no_file "拒绝受管参数后未创建安装目录" "$C_CASE/target"

# 交互模式在非 TTY 下必须拒绝。
new_case no-tty
run_case - bash "$PKG/install-connector.sh" --install-dir "$C_CASE/target" --port "$(free_port)"
assert_rc "交互模式无 TTY 退出 2" 2
assert_contains "交互模式无 TTY 给出 --non-interactive 提示" "$ERR" "--non-interactive"
assert_no_file "无 TTY 拒绝后未创建安装目录" "$C_CASE/target"

# 非空且不是已有安装的目录必须拒绝。
new_case nonempty
mkdir -p "$C_CASE/target"
printf 'keep me\n' >"$C_CASE/target/precious.txt"
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_CASE/target" --port "$(free_port)" -- --center-url https://center.test:9043
assert_rc "非空目录拒绝安装" 2
assert_contains "非空目录提示改用空目录" "$ERR" "非空"
assert_eq "非空目录原有文件未被改动" "keep me" "$(cat "$C_CASE/target/precious.txt")"
assert_no_file "非空目录未写入 install.env" "$C_CASE/target/install.env"

# app/data 为符号链接时拒绝，避免覆盖或跟随到安装目录之外。
new_case symlink-app
mkdir -p "$C_CASE/target" "$C_CASE/outside"
ln -s "$C_CASE/outside" "$C_CASE/target/app"
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_CASE/target" --port "$(free_port)" --cli-dir "$C_CASE/cli" -- --center-url https://center.test:9043
assert_rc "app 为符号链接时拒绝安装" 2
assert_contains "app 符号链接提示" "$ERR" "符号链接"
assert_no_file "app 符号链接拒绝后未写入 install.env" "$C_CASE/target/install.env"
assert_eq "app 符号链接拒绝后未改动外部目录" "0" "$(find "$C_CASE/outside" -mindepth 1 | wc -l | tr -d ' ')"

new_case symlink-data
mkdir -p "$C_CASE/target" "$C_CASE/outside"
ln -s "$C_CASE/outside" "$C_CASE/target/data"
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_CASE/target" --port "$(free_port)" --cli-dir "$C_CASE/cli" -- --center-url https://center.test:9043
assert_rc "data 为符号链接时拒绝安装" 2
assert_contains "data 符号链接提示" "$ERR" "符号链接"
assert_no_file "data 符号链接拒绝后未写入 install.env" "$C_CASE/target/install.env"
assert_eq "data 符号链接拒绝后未改动外部目录" "0" "$(find "$C_CASE/outside" -mindepth 1 | wc -l | tr -d ' ')"

# 已有 container 安装目录时拒绝形态切换。
new_case switch-kind
mkdir -p "$C_CASE/target"
cat >"$C_CASE/target/install.env" <<EOF
INSTALL_FORMAT=1
INSTALL_KIND=container
INSTALL_DIR=$C_CASE/target
CONNECTOR_DATA_DIR=$C_CASE/target/data
CONNECTOR_PORT=9044
EOF
printf 'COMPOSE_PROJECT_NAME=feedstock-connector\n' >"$C_CASE/target/connector.env"
printf '#!/usr/bin/env bash\nexit 0\n' >"$C_CASE/target/connector.sh"
chmod 0755 "$C_CASE/target/connector.sh"
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_CASE/target" --port "$(free_port)" -- --center-url https://center.test:9043
assert_rc "container 目录拒绝切换为 standalone" 2
assert_contains "形态切换提示 container/standalone" "$ERR" "container"
assert_eq "形态切换拒绝后 install.env 保持原样" "container" "$(envv "$C_CASE/target/install.env" INSTALL_KIND)"
assert_no_file "形态切换拒绝后未创建 app" "$C_CASE/target/app"

# ---------------------------------------------------------------------------
# 1. 首次安装、状态/启停、升级、重新配置、卸载
# ---------------------------------------------------------------------------
section "首次安装：布局、setup 参数、全局 CLI、状态与启停"

new_case first-install
PORT="$(free_port)"
MCP_PORT=$((PORT + 1))
NEW_PORT="$(free_port)"
CLI_DIR="$C_HOME/.local/bin"
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$PORT" --cli-dir "$CLI_DIR" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
assert_rc "首次非交互安装退出 0" 0
assert_contains "安装器输出中文完成提示" "$ERR" "安装完成"
assert_contains "安装器给出下一步 status" "$ERR" "feedstock-connector status"
assert_not_contains "安装器输出不含 stub PAT" "$OUT$ERR" "fspat_stub_pat_do_not_leak"
assert_not_contains "安装器输出不含 stub 凭据" "$OUT$ERR" "fsc_stub_credential_do_not_leak"

assert_dir "创建 app/ 目录" "$C_INSTALL/app"
assert_file "app 包含 dist/server.js" "$C_INSTALL/app/dist/server.js"
assert_file "app 包含 dist/cli.js" "$C_INSTALL/app/dist/cli.js"
assert_file "app 包含 dist/instance.js" "$C_INSTALL/app/dist/instance.js"
assert_file "app 包含 runtime/bin/node" "$C_INSTALL/app/runtime/bin/node"
assert_exec "app/runtime/bin/node 可执行" "$C_INSTALL/app/runtime/bin/node"
assert_file "app 包含 bin/feedstock-connector" "$C_INSTALL/app/bin/feedstock-connector"
assert_exec "app/bin/feedstock-connector 可执行" "$C_INSTALL/app/bin/feedstock-connector"
assert_file "app 包含 docs/connector.md" "$C_INSTALL/app/docs/connector.md"
assert_file "app 包含 docs/connector-setup.md" "$C_INSTALL/app/docs/connector-setup.md"
assert_file "app 包含 config.example.json" "$C_INSTALL/app/config.example.json"
assert_dir "创建 data/ 目录" "$C_INSTALL/data"
assert_file "setup 写入 data/connector.json" "$C_INSTALL/data/connector.json"
assert_file "setup 写入 data/secrets/pat.txt" "$C_INSTALL/data/secrets/pat.txt"
assert_dir "setup 创建 data/storage" "$C_INSTALL/data/storage"
assert_file "创建 connector.sh" "$C_INSTALL/connector.sh"
assert_exec "connector.sh 可执行" "$C_INSTALL/connector.sh"
assert_mode "connector.sh 权限 755" "$C_INSTALL/connector.sh" "755"
if cmp -s "$C_INSTALL/connector.sh" "$CONTROL"; then pass "connector.sh 与实例控制入口模板一致"; else fail "connector.sh 与实例控制入口模板一致" "content differs"; fi
assert_file "创建 install.env" "$C_INSTALL/install.env"

assert_eq "INSTALL_FORMAT=1" "1" "$(envv "$C_INSTALL/install.env" INSTALL_FORMAT)"
assert_eq "INSTALL_KIND=standalone" "standalone" "$(envv "$C_INSTALL/install.env" INSTALL_KIND)"
assert_eq "INSTALL_DIR 指向安装目录" "$C_INSTALL" "$(envv "$C_INSTALL/install.env" INSTALL_DIR)"
assert_eq "DATA_DIR 指向 data/" "$C_INSTALL/data" "$(envv "$C_INSTALL/install.env" DATA_DIR)"
assert_eq "CONNECTOR_DATA_DIR 指向 data/" "$C_INSTALL/data" "$(envv "$C_INSTALL/install.env" CONNECTOR_DATA_DIR)"
assert_eq "CONNECTOR_PORT 写入端口" "$PORT" "$(envv "$C_INSTALL/install.env" CONNECTOR_PORT)"
assert_eq "MCP_PORT 写入默认推导的 MCP 端口" "$MCP_PORT" "$(envv "$C_INSTALL/install.env" MCP_PORT)"
assert_eq "connector.json 写入默认 mcp_listen_port" "$MCP_PORT" "$(json_get "$C_INSTALL/data/connector.json" 'data.mcp_listen_port')"
assert_contains "安装器输出 MCP 地址" "$ERR" "http://127.0.0.1:$MCP_PORT/mcp"
assert_eq "SOURCE_VERSION 来自 BUILD-INFO" "$TEST_RELEASE_VERSION" "$(envv "$C_INSTALL/install.env" SOURCE_VERSION)"
assert_eq "SOURCE_APP_VERSION 来自 BUILD-INFO" "$TEST_VERSION" "$(envv "$C_INSTALL/install.env" SOURCE_APP_VERSION)"
assert_eq "SOURCE_COMMIT 来自 BUILD-INFO" "$TEST_COMMIT" "$(envv "$C_INSTALL/install.env" SOURCE_COMMIT)"
assert_eq "GLOBAL_CLI_PATH 写入全局 CLI 路径" "$CLI_DIR/feedstock-connector" "$(envv "$C_INSTALL/install.env" GLOBAL_CLI_PATH)"

assert_file "全局 CLI 已安装" "$CLI_DIR/feedstock-connector"
assert_exec "全局 CLI 可执行" "$CLI_DIR/feedstock-connector"
assert_contains "全局 CLI 带项目 marker" "$(cat "$CLI_DIR/feedstock-connector")" "# feedstock-connector-managed: v1"
assert_eq "全局 CLI 版本占位符已替换" "feedstock-connector $TEST_RELEASE_VERSION" "$(env HOME="$C_HOME" XDG_CONFIG_HOME="$C_XDG" PATH="$C_PATH" "$CLI_DIR/feedstock-connector" --version 2>/dev/null)"
assert_file "当前实例指针已写入" "$C_XDG/feedstock-connector/current"
assert_eq "当前实例指针指向安装目录" "$C_INSTALL" "$(cat "$C_XDG/feedstock-connector/current")"
assert_mode "当前实例指针文件 600" "$C_XDG/feedstock-connector/current" "600"
assert_mode "当前实例指针目录 700" "$C_XDG/feedstock-connector" "700"
assert_contains "不在 PATH 时给出 PATH 配置提示" "$ERR" "export PATH="
assert_contains "PATH 提示包含 CLI 目录" "$ERR" "$CLI_DIR"
assert_no_file "安装器不自动修改 shell profile" "$C_HOME/.bashrc"

# setup 调用参数：由安装器管理数据目录/端口，非交互补 --non-interactive；对外地址默认由 setup 派生。
SETUP_CALLS="$(grep -c '"cmd":"setup"' "$C_STUB_LOG" || true)"
assert_eq "首次安装运行一次 setup" "1" "$SETUP_CALLS"
LOG_TEXT="$(cat "$C_STUB_LOG")"
assert_contains "setup 传入 --install-dir data 目录" "$LOG_TEXT" "\"--install-dir\",\"$C_INSTALL/data\""
assert_contains "setup 传入 --listen-port" "$LOG_TEXT" "\"--listen-port\",\"$PORT\""
assert_contains "setup 传入 --mcp-port" "$LOG_TEXT" "\"--mcp-port\",\"$MCP_PORT\""
assert_not_contains "非交互 setup 不自动追加 public-fetch-origin" "$LOG_TEXT" "\"--public-fetch-origin\""
assert_contains "非交互 setup 传入 --non-interactive" "$LOG_TEXT" "\"--non-interactive\""
assert_contains "安装器让 setup 不再检查/提示系统信任（--no-install-system-ca）" "$LOG_TEXT" "\"--no-install-system-ca\""
assert_not_contains "安装器不向 setup 透传 --install-system-ca" "$LOG_TEXT" "\"--install-system-ca\""
assert_contains "setup 透传 --center-url" "$LOG_TEXT" "\"--center-url\",\"https://center.test:9043\""
assert_contains "setup 透传 --ca-fingerprint" "$LOG_TEXT" "\"--ca-fingerprint\",\"deadbeef\""
assert_contains "setup 透传 --pat-file" "$LOG_TEXT" "\"--pat-file\",\"$C_CASE/pat.txt\""

# 后台服务、pid 与日志。
assert_file "运行目录写入 pid 文件" "$C_INSTALL/.run/connector.pid"
PID1="$(tr -d '[:space:]' <"$C_INSTALL/.run/connector.pid" 2>/dev/null || true)"
if [ -n "$PID1" ] && kill -0 "$PID1" 2>/dev/null; then pass "后台连接器进程存活"; else fail "后台连接器进程存活" "pid=$PID1"; fi
assert_file "日志目录写入 stdout 日志" "$C_INSTALL/logs/connector.out.log"
assert_contains "日志记录监听完成" "$(cat "$C_INSTALL/logs/connector.out.log" 2>/dev/null)" "connector listening"
if port_open "$PORT"; then pass "连接器端口开始监听"; else fail "连接器端口开始监听" "port $PORT"; fi
if port_open "$MCP_PORT"; then pass "MCP HTTP 回环端口开始监听"; else fail "MCP HTTP 回环端口开始监听" "port $MCP_PORT"; fi

# 通过全局 CLI（PATH）调用 status/info/logs。
C_PATH="$CLI_DIR:$BASE_PATH"
run_case - feedstock-connector status --json
assert_rc "全局 CLI status --json 退出 0" 0
STATUS_JSON="$TMP/status.json"
printf '%s\n' "$OUT" >"$STATUS_JSON"
if "$NODE_BIN" -e 'JSON.parse(require("node:fs").readFileSync(process.argv[1],"utf8"))' "$STATUS_JSON" 2>/dev/null; then pass "status --json 输出为合法 JSON"; else fail "status --json 输出为合法 JSON" "$OUT"; fi
assert_eq "status install_kind" "standalone" "$(json_get "$STATUS_JSON" 'data.install_kind')"
assert_eq "status install_dir" "$C_INSTALL" "$(json_get "$STATUS_JSON" 'data.install_dir')"
assert_eq "status config_path" "$C_INSTALL/data/connector.json" "$(json_get "$STATUS_JSON" 'data.config_path')"
assert_eq "status pat_file" "$C_INSTALL/data/secrets/pat.txt" "$(json_get "$STATUS_JSON" 'data.pat_file')"
assert_eq "status center_url" "https://center.test:9043" "$(json_get "$STATUS_JSON" 'data.center_url')"
assert_eq "status process_state running" "running" "$(json_get "$STATUS_JSON" 'data.process_state')"
assert_eq "status online 为 unknown（stub 不查中心）" "unknown" "$(json_get "$STATUS_JSON" 'data.online')"
assert_eq "status control_entry" "$C_INSTALL/connector.sh" "$(json_get "$STATUS_JSON" 'data.control_entry')"
assert_not_contains "status 输出不含 stub PAT" "$OUT$ERR" "fspat_stub_pat_do_not_leak"
assert_not_contains "status 输出不含 stub 凭据" "$OUT$ERR" "fsc_stub_credential_do_not_leak"

run_case - feedstock-connector info --json
assert_rc "全局 CLI info --json 退出 0" 0
printf '%s\n' "$OUT" >"$TMP/info.json"
assert_eq "info source_version" "$TEST_RELEASE_VERSION" "$(json_get "$TMP/info.json" 'data.source_version')"
assert_eq "info install_kind" "standalone" "$(json_get "$TMP/info.json" 'data.install_kind')"
assert_eq "info mcp_url 使用 HTTP 回环默认端口" "http://127.0.0.1:$MCP_PORT/mcp" "$(json_get "$TMP/info.json" 'data.mcp_url')"
run_case - feedstock-connector info
assert_rc "全局 CLI info 人读退出 0" 0
assert_contains "info 人读显示 MCP 地址" "$OUT" "http://127.0.0.1:$MCP_PORT/mcp"

run_case - feedstock-connector logs --lines 5
assert_rc "全局 CLI logs 退出 0" 0
assert_contains "logs 输出包含运行日志" "$OUT" "connector listening"

# --- mcp config：安装后的独立包（离线可用，输出 PAT 按设计）---
DL_PID="0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01"
DL_FID="9c8b7a65-4321-4fed-8cba-0123456789ab"
run_case - feedstock-connector mcp config --json
assert_rc "独立包 mcp config --json 退出 0" 0
printf '%s\n' "$OUT" >"$TMP/mcp-config.json"
assert_eq "mcp config URL 使用 MCP 回环端口" "http://127.0.0.1:$MCP_PORT/mcp" "$(json_get "$TMP/mcp-config.json" 'data.url')"
assert_eq "mcp config transport" "streamable-http" "$(json_get "$TMP/mcp-config.json" 'data.transport')"
assert_eq "mcp config data_dir" "$C_INSTALL/data" "$(json_get "$TMP/mcp-config.json" 'data.data_dir')"
assert_eq "mcp config ca_file 为宿主 CA 路径" "$C_INSTALL/data/secrets/ca.crt" "$(json_get "$TMP/mcp-config.json" 'data.ca_file')"
assert_eq "mcp config ca_fingerprint 对非 PEM CA 为 null" "null" "$(json_get "$TMP/mcp-config.json" 'data.ca_fingerprint')"
assert_eq "mcp config download_command" "feedstock-connector-download --project-id <uuid> --file-id <uuid> --out <path>" "$(json_get "$TMP/mcp-config.json" 'data.download_command')"
assert_eq "mcp config Authorization 使用数据源 PAT" "Bearer fspat_stub_pat_do_not_leak" "$(json_get "$TMP/mcp-config.json" 'data.headers.Authorization')"
assert_eq "mcp config 字段含 mcpServers 且无 mcp_servers" "transport,url,headers,ca_file,ca_fingerprint,data_dir,download_command,mcpServers,instructions" "$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));process.stdout.write(Object.keys(j).join(","));' "$TMP/mcp-config.json")"
assert_eq "mcp config mcpServers 仅含 url/headers（无 type）" "url,headers|http://127.0.0.1:$MCP_PORT/mcp|Bearer fspat_stub_pat_do_not_leak" "$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));const s=j.mcpServers.feedstock_mcp;process.stdout.write(Object.keys(s).join(",")+"|"+s.url+"|"+s.headers.Authorization);' "$TMP/mcp-config.json")"
assert_not_contains "mcp config 不含连接器凭据" "$OUT$ERR" "fsc_stub_credential_do_not_leak"
assert_contains "mcp config 按设计输出 PAT" "$OUT" "fspat_stub_pat_do_not_leak"
# --client：stdout 仅可直接粘贴的完整 JSON（顶层 mcpServers，feedstock_mcp 仅 url/headers）。
run_case - feedstock-connector mcp config --client
assert_rc "独立包 mcp config --client 退出 0" 0
assert_eq "独立包 mcp config --client 无 stderr" "" "$ERR"
printf '%s\n' "$OUT" >"$TMP/mcp-client.json"
if "$NODE_BIN" -e 'JSON.parse(require("node:fs").readFileSync(process.argv[1],"utf8"))' "$TMP/mcp-client.json" 2>/dev/null; then pass "独立包 mcp config --client 输出为合法 JSON"; else fail "独立包 mcp config --client 输出为合法 JSON" "$OUT"; fi
assert_eq "mcp config --client 顶层仅 mcpServers" "mcpServers" "$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));process.stdout.write(Object.keys(j).join(","));' "$TMP/mcp-client.json")"
assert_eq "mcp config --client 服务条目仅 url/headers" "url,headers|feedstock_mcp|http://127.0.0.1:$MCP_PORT/mcp|Bearer fspat_stub_pat_do_not_leak" "$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));const e=j.mcpServers.feedstock_mcp;process.stdout.write(Object.keys(e).join(",")+"|"+Object.keys(j.mcpServers).join(",")+"|"+e.url+"|"+e.headers.Authorization);' "$TMP/mcp-client.json")"
assert_not_contains "mcp config --client 不含 type" "$OUT" '"type"'
assert_not_contains "mcp config --client 不含 mcp_servers" "$OUT" "mcp_servers"
assert_not_contains "mcp config --client 不含人读文本" "$OUT" "feedstock 本地 MCP 配置"
assert_contains "mcp config --client 按设计输出 PAT" "$OUT" "fspat_stub_pat_do_not_leak"
assert_not_contains "mcp config --client 不含连接器凭据" "$OUT$ERR" "fsc_stub_credential_do_not_leak"
run_case - feedstock-connector --home "$C_INSTALL" mcp config --client
assert_rc "独立包 --home mcp config --client 退出 0" 0
printf '%s\n' "$OUT" >"$TMP/mcp-client-home.json"
assert_eq "mcp config --client --home 选中实例 URL" "http://127.0.0.1:$MCP_PORT/mcp" "$(json_get "$TMP/mcp-client-home.json" 'data.mcpServers.feedstock_mcp.url')"
run_case - feedstock-connector mcp config --client --json
assert_rc "独立包 mcp config --client --json 退出 2" 2
assert_eq "独立包 mcp config --client --json stdout 为空" "" "$OUT"
assert_contains "独立包 mcp config --client --json 中文提示" "$ERR" "不能同时使用 --client 与 --json"
run_case - feedstock-connector mcp config
assert_rc "独立包 mcp config 人读输出退出 0" 0
assert_contains "mcp config 人读提示敏感 PAT" "$OUT" "PAT（敏感）"
assert_contains "mcp config 人读含 mcpServers 示例" "$OUT" "mcpServers 示例"
assert_contains "mcp config 人读指向 --client" "$OUT" "mcp config --client"
assert_not_contains "mcp config 人读示例无 type" "$OUT" '"type"'

# --- download：独立包经运行时直接写入宿主目标 ---
DL_OUT="$C_WORK/dl/report.md"
DL_PAYLOAD="standalone payload $RANDOM"
STUB_DOWNLOAD_CONTENT="$DL_PAYLOAD" run_case - feedstock-connector download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_OUT" --json
assert_rc "独立包 download --json 退出 0" 0
printf '%s\n' "$OUT" >"$TMP/download.json"
assert_eq "download path 为宿主目标" "$DL_OUT" "$(json_get "$TMP/download.json" 'data.path')"
assert_eq "download project_id" "$DL_PID" "$(json_get "$TMP/download.json" 'data.project_id')"
assert_eq "download file_id" "$DL_FID" "$(json_get "$TMP/download.json" 'data.file_id')"
assert_eq "download 写入目标内容" "$DL_PAYLOAD" "$(cat "$DL_OUT")"
assert_eq "download 目标权限 0600" "600" "$(stat -c '%a' "$DL_OUT")"
DL_LOG_TEXT="$(grep '"cmd":"download"' "$C_STUB_LOG" || true)"
assert_contains "download 由运行时处理（--config 指向实例）" "$DL_LOG_TEXT" "\"--config\",\"$C_INSTALL/data/connector.json\""
assert_contains "download 转发 --out 为宿主绝对路径" "$DL_LOG_TEXT" "\"--out\",\"$DL_OUT\""
assert_contains "download 转发 --json" "$DL_LOG_TEXT" "\"--json\""
assert_not_contains "download 输出不泄漏 PAT" "$OUT$ERR" "fspat_stub_pat_do_not_leak"
assert_not_contains "download 输出不泄漏连接器凭据" "$OUT$ERR" "fsc_stub_credential_do_not_leak"

DL_HUMAN="$C_WORK/dl/human.md"
run_case - feedstock-connector download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_HUMAN"
assert_rc "独立包 download 人读输出退出 0" 0
assert_contains "download 人读输出中文摘要" "$OUT" "已下载"
assert_contains "download 人读输出宿主路径" "$OUT" "$DL_HUMAN"

printf 'old\n' >"$DL_OUT"
BEFORE_DL="$(grep -c '"cmd":"download"' "$C_STUB_LOG" || true)"
run_case - feedstock-connector download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_OUT"
assert_rc "独立包 download 已存在目标未带 --force 退出 1" 1
assert_contains "download 已存在目标提示 --force" "$ERR" "--force"
assert_eq "download 已存在目标被保留" "old" "$(cat "$DL_OUT")"
assert_eq "download 已存在目标不调用运行时" "$BEFORE_DL" "$(grep -c '"cmd":"download"' "$C_STUB_LOG" || true)"
STUB_DOWNLOAD_CONTENT="forced" run_case - feedstock-connector download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_OUT" --force --json
assert_rc "独立包 download --force 退出 0" 0
assert_eq "download --force 覆盖目标" "forced" "$(cat "$DL_OUT")"
DL_DIR_TARGET="$C_WORK/dl/dir"; mkdir -p "$DL_DIR_TARGET"
run_case - feedstock-connector download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_DIR_TARGET" --force
assert_rc "独立包 download 目标为目录退出 1" 1
assert_contains "download 目录目标中文错误" "$ERR" "目录"

# stop：停止进程、保留 data/。
run_case - feedstock-connector stop
assert_rc "stop 退出 0" 0
if wait_pid_gone "$PID1"; then pass "stop 后进程退出"; else fail "stop 后进程退出" "pid $PID1 still alive"; fi
assert_no_file "stop 清理 pid 文件" "$C_INSTALL/.run/connector.pid"
assert_file "stop 保留 data/connector.json" "$C_INSTALL/data/connector.json"
assert_file "stop 保留 data/secrets/pat.txt" "$C_INSTALL/data/secrets/pat.txt"
run_case - feedstock-connector status --json
assert_rc "停止后 status --json 仍退出 0" 0
printf '%s\n' "$OUT" >"$TMP/status-stopped.json"
assert_eq "停止后 process_state stopped" "stopped" "$(json_get "$TMP/status-stopped.json" 'data.process_state')"

# mcp config 离线可用（连接器停止），download 需要运行中的连接器。
run_case - feedstock-connector mcp config --json
assert_rc "停止时 mcp config --json 仍退出 0" 0
printf '%s\n' "$OUT" >"$TMP/mcp-config-stopped.json"
assert_eq "停止时 mcp config 仍输出配置" "$C_INSTALL/data" "$(json_get "$TMP/mcp-config-stopped.json" 'data.data_dir')"

DL_STOPPED="$C_WORK/dl/stopped.md"
run_case - feedstock-connector download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_STOPPED" --json
assert_rc "停止时 download 退出 1" 1
assert_contains "停止时 download 提示未运行" "$ERR" "未运行"
assert_contains "停止时 download 给出 start 下一步" "$ERR" "feedstock-connector start"
assert_no_file "停止时 download 不写目标" "$DL_STOPPED"

# PAT 缺失：mcp config/download 退出 2 并提示 setup。
mv "$C_INSTALL/data/secrets/pat.txt" "$C_CASE/pat.bak"
run_case - feedstock-connector mcp config --json
assert_rc "缺少 PAT 时 mcp config 退出 2" 2
assert_eq "缺少 PAT 时 mcp config 不输出 JSON" "" "$OUT"
assert_contains "缺少 PAT 时 mcp config 提示 setup" "$ERR" "feedstock-connector setup"
run_case - feedstock-connector download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_STOPPED" --json
assert_rc "缺少 PAT 时 download 退出 2" 2
assert_contains "缺少 PAT 时 download 提示 setup" "$ERR" "feedstock-connector setup"
cp "$C_CASE/pat.bak" "$C_INSTALL/data/secrets/pat.txt"

# start / restart：不删除 data/。
run_case - feedstock-connector start
assert_rc "start 退出 0" 0
PID2="$(tr -d '[:space:]' <"$C_INSTALL/.run/connector.pid" 2>/dev/null || true)"
if [ -n "$PID2" ] && kill -0 "$PID2" 2>/dev/null; then pass "start 后进程存活"; else fail "start 后进程存活" "pid=$PID2"; fi
assert_file "start 保留 data/connector.json" "$C_INSTALL/data/connector.json"

run_case - feedstock-connector restart
assert_rc "restart 退出 0" 0
PID3="$(tr -d '[:space:]' <"$C_INSTALL/.run/connector.pid" 2>/dev/null || true)"
if [ -n "$PID3" ] && kill -0 "$PID3" 2>/dev/null; then pass "restart 后进程存活"; else fail "restart 后进程存活" "pid=$PID3"; fi
if [ "$PID3" != "$PID2" ]; then pass "restart 更换进程"; else fail "restart 更换进程" "pid unchanged: $PID3"; fi
assert_file "restart 保留 data/connector.json" "$C_INSTALL/data/connector.json"

section "升级：保留 data/、清理旧版遗留目录、--reconfigure 与端口变更"

CONFIG_HASH_BEFORE="$(sha256sum "$C_INSTALL/data/connector.json" | awk '{print $1}')"
printf 'keep\n' >"$C_INSTALL/data/storage/keep.txt"
mkdir -p "$C_INSTALL/skills/legacy" "$C_INSTALL/data/skills/legacy" "$C_INSTALL/.skills.new.123"
printf 'legacy\n' >"$C_INSTALL/skills/legacy/SKILL.md"
printf 'legacy\n' >"$C_INSTALL/data/skills/legacy/SKILL.md"
SETUP_CALLS_BEFORE="$SETUP_CALLS"

run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$PORT" --cli-dir "$CLI_DIR"
assert_rc "同目录重跑升级退出 0" 0
assert_contains "升级输出提示保留数据" "$ERR" "保留"
assert_eq "升级未重新运行 setup" "$SETUP_CALLS_BEFORE" "$(grep -c '"cmd":"setup"' "$C_STUB_LOG" || true)"
assert_eq "升级保留 install.env MCP_PORT" "$MCP_PORT" "$(envv "$C_INSTALL/install.env" MCP_PORT)"
assert_eq "升级保留 connector.json mcp_listen_port" "$MCP_PORT" "$(json_get "$C_INSTALL/data/connector.json" 'data.mcp_listen_port')"
assert_eq "升级保留 connector.json 内容" "$CONFIG_HASH_BEFORE" "$(sha256sum "$C_INSTALL/data/connector.json" | awk '{print $1}')"
assert_file "升级保留 storage 数据" "$C_INSTALL/data/storage/keep.txt"
assert_no_file "升级清理 <install>/skills" "$C_INSTALL/skills"
assert_no_file "升级清理 <install>/data/skills" "$C_INSTALL/data/skills"
assert_no_file "升级清理残留临时目录" "$C_INSTALL/.skills.new.123"
PID4="$(tr -d '[:space:]' <"$C_INSTALL/.run/connector.pid" 2>/dev/null || true)"
if [ -n "$PID4" ] && kill -0 "$PID4" 2>/dev/null; then pass "升级后服务运行中"; else fail "升级后服务运行中" "pid=$PID4"; fi
if [ "$PID4" != "$PID3" ]; then pass "升级重启后台服务"; else fail "升级重启后台服务" "pid unchanged: $PID4"; fi
assert_file "升级后 app 保留" "$C_INSTALL/app/dist/server.js"
assert_file "升级后全局 CLI 保留" "$CLI_DIR/feedstock-connector"
assert_eq "升级后当前指针不变" "$C_INSTALL" "$(cat "$C_XDG/feedstock-connector/current")"

# 变更端口但未 --reconfigure：拒绝且不改动现有安装。
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$NEW_PORT" --cli-dir "$CLI_DIR"
assert_rc "未 --reconfigure 变更端口被拒绝" 2
assert_contains "变更端口提示使用 --reconfigure" "$ERR" "--reconfigure"
assert_eq "拒绝后 install.env 端口保持原值" "$PORT" "$(envv "$C_INSTALL/install.env" CONNECTOR_PORT)"
assert_eq "拒绝后 setup 未重新运行" "$SETUP_CALLS_BEFORE" "$(grep -c '"cmd":"setup"' "$C_STUB_LOG" || true)"
if kill -0 "$PID4" 2>/dev/null; then pass "拒绝后原服务仍在运行"; else fail "拒绝后原服务仍在运行" "pid=$PID4"; fi

# 变更 MCP 端口但未 --reconfigure：拒绝且不改动现有安装。
BLOCKED_MCP_U="$((PORT + 3))"
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --mcp-port "$BLOCKED_MCP_U" --cli-dir "$CLI_DIR"
assert_rc "未 --reconfigure 变更 MCP 端口被拒绝" 2
assert_contains "变更 MCP 端口提示使用 --reconfigure" "$ERR" "变更 MCP 端口"
assert_contains "变更 MCP 端口提示参数" "$ERR" "--reconfigure"
assert_eq "拒绝后 install.env MCP_PORT 保持原值" "$MCP_PORT" "$(envv "$C_INSTALL/install.env" MCP_PORT)"
assert_eq "拒绝后 MCP 端口变更未运行 setup" "$SETUP_CALLS_BEFORE" "$(grep -c '"cmd":"setup"' "$C_STUB_LOG" || true)"

# --reconfigure + 新端口：重新运行 setup、保留 data/、切换监听端口；未传 --mcp-port 时保留可用 MCP 端口。
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$NEW_PORT" --reconfigure --cli-dir "$CLI_DIR" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
assert_rc "--reconfigure 升级退出 0" 0
assert_contains "--reconfigure 输出提示重新配置" "$ERR" "重新配置"
assert_eq "--reconfigure 重新运行 setup" "$((SETUP_CALLS_BEFORE + 1))" "$(grep -c '"cmd":"setup"' "$C_STUB_LOG" || true)"
LOG_TEXT="$(cat "$C_STUB_LOG")"
assert_contains "重新配置使用新端口" "$LOG_TEXT" "\"--listen-port\",\"$NEW_PORT\""
assert_eq "重新配置更新 install.env 端口" "$NEW_PORT" "$(envv "$C_INSTALL/install.env" CONNECTOR_PORT)"
assert_eq "重新配置保留 connector.json 身份字段" "11111111-2222-4333-8444-555555555555" "$(json_get "$C_INSTALL/data/connector.json" 'data.connector_id')"
assert_eq "重新配置更新监听端口" "$NEW_PORT" "$(json_get "$C_INSTALL/data/connector.json" 'data.listen_port')"
EXPECTED_MCP="$MCP_PORT"
if [ "$EXPECTED_MCP" = "$NEW_PORT" ]; then EXPECTED_MCP=$((NEW_PORT + 1)); fi
assert_eq "重新配置未传 --mcp-port 时沿用已保存的 MCP 端口（冲突则推导 +1）" "$EXPECTED_MCP" "$(json_get "$C_INSTALL/data/connector.json" 'data.mcp_listen_port')"
assert_eq "重新配置更新 install.env MCP_PORT" "$EXPECTED_MCP" "$(envv "$C_INSTALL/install.env" MCP_PORT)"
assert_contains "重新配置 setup 传入有效 --mcp-port" "$LOG_TEXT" "\"--mcp-port\",\"$EXPECTED_MCP\""
assert_file "重新配置保留 storage 数据" "$C_INSTALL/data/storage/keep.txt"
PID5="$(tr -d '[:space:]' <"$C_INSTALL/.run/connector.pid" 2>/dev/null || true)"
if [ -n "$PID5" ] && kill -0 "$PID5" 2>/dev/null; then pass "重新配置后服务运行中"; else fail "重新配置后服务运行中" "pid=$PID5"; fi
if port_open "$NEW_PORT"; then pass "重新配置后新端口监听"; else fail "重新配置后新端口监听" "port $NEW_PORT"; fi
if port_open "$EXPECTED_MCP"; then pass "重新配置后 MCP 端口监听"; else fail "重新配置后 MCP 端口监听" "port $EXPECTED_MCP"; fi
if port_open "$PORT"; then fail "重新配置后旧端口释放" "old port $PORT still open"; else pass "重新配置后旧端口释放"; fi

# --reconfigure + 显式 --mcp-port：更新 MCP 端口并重启监听。
NEW_MCP_PORT=$((NEW_PORT + 2))
if [ "$NEW_MCP_PORT" -eq "$EXPECTED_MCP" ] || [ "$NEW_MCP_PORT" -eq "$NEW_PORT" ]; then NEW_MCP_PORT=$((NEW_MCP_PORT + 2)); fi
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --mcp-port "$NEW_MCP_PORT" --reconfigure --cli-dir "$CLI_DIR" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
assert_rc "--reconfigure 变更 MCP 端口退出 0" 0
assert_eq "重新配置更新 connector.json mcp_listen_port" "$NEW_MCP_PORT" "$(json_get "$C_INSTALL/data/connector.json" 'data.mcp_listen_port')"
assert_eq "重新配置更新 install.env MCP_PORT" "$NEW_MCP_PORT" "$(envv "$C_INSTALL/install.env" MCP_PORT)"
LOG_TEXT="$(cat "$C_STUB_LOG")"
assert_contains "重新配置显式传入新 --mcp-port" "$LOG_TEXT" "\"--mcp-port\",\"$NEW_MCP_PORT\""
if port_open "$NEW_MCP_PORT"; then pass "重新配置后新 MCP 端口监听"; else fail "重新配置后新 MCP 端口监听" "port $NEW_MCP_PORT"; fi
if [ "$NEW_MCP_PORT" != "$EXPECTED_MCP" ]; then
  if port_open "$EXPECTED_MCP"; then fail "重新配置后旧 MCP 端口释放" "old mcp port $EXPECTED_MCP still open"; else pass "重新配置后旧 MCP 端口释放"; fi
fi
run_case - feedstock-connector mcp config --json
printf '%s\n' "$OUT" >"$TMP/mcp-config-updated.json"
assert_eq "MCP 端口变更后 mcp config URL 更新" "http://127.0.0.1:$NEW_MCP_PORT/mcp" "$(json_get "$TMP/mcp-config-updated.json" 'data.url')"

section "卸载：默认保留数据，--purge-data 删除数据"

run_case - feedstock-connector uninstall --yes
assert_rc "uninstall --yes 退出 0" 0
assert_contains "卸载提示数据已保留" "$OUT" "数据目录已保留"
assert_no_file "卸载移除 app/" "$C_INSTALL/app"
assert_no_file "卸载移除 connector.sh" "$C_INSTALL/connector.sh"
assert_no_file "卸载移除 install.env" "$C_INSTALL/install.env"
assert_no_file "卸载移除 logs/" "$C_INSTALL/logs"
assert_no_file "卸载移除 .run/" "$C_INSTALL/.run"
assert_no_file "卸载移除全局 CLI" "$CLI_DIR/feedstock-connector"
assert_no_file "卸载移除当前实例指针" "$C_XDG/feedstock-connector/current"
assert_file "卸载默认保留 data/connector.json" "$C_INSTALL/data/connector.json"
assert_file "卸载默认保留 data/secrets/pat.txt" "$C_INSTALL/data/secrets/pat.txt"
if wait_pid_gone "$PID5"; then pass "卸载停止后台进程"; else fail "卸载停止后台进程" "pid $PID5 still alive"; fi

# 重新安装（缺少 install.env、已有 data/ 与旧 connector.json），随后 --purge-data 卸载。
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$NEW_PORT" --cli-dir "$CLI_DIR" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
assert_rc "保留 data/ 后重新安装退出 0" 0
assert_eq "重装未传 --mcp-port 时沿用 connector.json 的 MCP 端口" "$NEW_MCP_PORT" "$(envv "$C_INSTALL/install.env" MCP_PORT)"
assert_eq "重装沿用 connector.json mcp_listen_port" "$NEW_MCP_PORT" "$(json_get "$C_INSTALL/data/connector.json" 'data.mcp_listen_port')"
assert_contains "重装向 setup 传入沿用的 --mcp-port" "$(cat "$C_STUB_LOG")" "\"--mcp-port\",\"$NEW_MCP_PORT\""
run_case - feedstock-connector uninstall --purge-data --yes
assert_rc "uninstall --purge-data --yes 退出 0" 0
assert_no_file "purge 移除 data/connector.json" "$C_INSTALL/data/connector.json"
assert_no_file "purge 移除 data/secrets" "$C_INSTALL/data/secrets"
assert_no_file "purge 后安装目录一并移除" "$C_INSTALL"
assert_no_file "purge 移除全局 CLI" "$CLI_DIR/feedstock-connector"

# ---------------------------------------------------------------------------
# 1.5 宿主系统信任（默认检查/确认/安装；失败不阻塞；--trust/--no-trust 与 `--` 映射）
# ---------------------------------------------------------------------------
section "宿主系统信任与 --trust-system-ca/--no-trust-system-ca"

TRUST_DIR="$TMP/trust"; mkdir -p "$TRUST_DIR"
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$TRUST_DIR/ca.key" -out "$TRUST_DIR/ca.crt" \
  -days 2 -subj '/CN=Standalone Installer Trust CA' -addext 'basicConstraints=critical,CA:TRUE' >/dev/null 2>&1
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$TRUST_DIR/other.key" -out "$TRUST_DIR/other.crt" \
  -days 2 -subj '/CN=Other Trust CA' -addext 'basicConstraints=critical,CA:TRUE' >/dev/null 2>&1
TRUST_CA="$TRUST_DIR/ca.crt"; TRUST_OTHER="$TRUST_DIR/other.crt"
make_trust_root() { # root which
  local root="$1" which="$2"
  rm -rf "$root"
  mkdir -p "$root/etc/ssl/certs" "$root/usr/local/share/ca-certificates"
  printf 'ID=ubuntu\n' >"$root/etc/os-release"
  if [ "$which" = ca ]; then cp "$TRUST_CA" "$root/etc/ssl/certs/ca-certificates.crt"; else cp "$TRUST_OTHER" "$root/etc/ssl/certs/ca-certificates.crt"; fi
}
TRUST_STUB="$TRUST_DIR/bin"; mkdir -p "$TRUST_STUB"
cat >"$TRUST_STUB/sudo" <<'SUDO_EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"${TRUST_STUB_LOG:?}"
while [ "${1:-}" = "-n" ]; do shift; done
if [ -n "${TRUST_STUB_FAIL_FLAG:-}" ] && [ -f "$TRUST_STUB_FAIL_FLAG" ]; then echo "sudo: a password is required" >&2; exit 1; fi
exec "$@"
SUDO_EOF
cat >"$TRUST_STUB/install" <<'INSTALL_EOF'
#!/usr/bin/env bash
while [ "$#" -gt 0 ]; do
  case "$1" in -m) shift 2 ;; --) shift; break ;; -*) shift ;; *) break ;; esac
done
cp -f -- "$1" "$2"
INSTALL_EOF
cat >"$TRUST_STUB/update-ca-certificates" <<'UPDATE_EOF'
#!/usr/bin/env bash
root="${CONNECTOR_CA_TRUST_ROOT:-}"
[ -n "$root" ] || exit 0
anchor="$root/usr/local/share/ca-certificates/feedstock-connector-ca.crt"
bundle="$root/etc/ssl/certs/ca-certificates.crt"
[ -f "$anchor" ] || exit 1
cat "$anchor" >>"$bundle"
UPDATE_EOF
chmod 0755 "$TRUST_STUB/sudo" "$TRUST_STUB/install" "$TRUST_STUB/update-ca-certificates"
TRUST_SUDO_LOG="$TRUST_DIR/sudo.log"; : >"$TRUST_SUDO_LOG"
TRUST_FAIL_FLAG="$TRUST_DIR/sudo-fail"

trust_no_secrets() { # label text
  local label="$1" hay="$2" pat
  for pat in 'fspat_' 'fsc_' 'BEGIN PRIVATE KEY' 'BEGIN CERTIFICATE'; do
    assert_not_contains "$label: must not leak <$pat>" "$hay" "$pat"
  done
}

new_case trust
P_TRUST="$(free_port)"; MCP_TRUST=$((P_TRUST + 1)); CLI_TRUST_DIR="$C_HOME/.local/bin"
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$P_TRUST" --cli-dir "$CLI_TRUST_DIR" \
  -- --center-url https://center.test:9043 --ca-fingerprint deadbeef --pat-file "$C_CASE/pat.txt"
assert_rc "独立包无本地 CA 首次安装退出 0" 0
assert_contains "独立包无本地 CA 时明确提示系统信任跳过" "$ERR" "系统信任"
assert_eq "独立包无本地 CA 时记录 CA_TRUST_STATE=missing" "missing" "$(envv "$C_INSTALL/install.env" CA_TRUST_STATE)"
assert_eq "独立包无本地 CA 时不调用 sudo" "" "$(cat "$TRUST_SUDO_LOG")"
trust_no_secrets "独立包无本地 CA 安装输出" "$OUT$ERR"
# 停止本 case 的后台连接器，避免影响后续安装/升级。
"$C_INSTALL/connector.sh" stop >/dev/null 2>&1 || true

# 写入有效本地 CA，供宿主信任流程使用。
cp "$TRUST_CA" "$C_INSTALL/data/secrets/ca.crt"
TRUST_SETUP_BASE="$(grep -c '"cmd":"setup"' "$C_STUB_LOG" || true)"

# --no-trust-system-ca：跳过检查/安装，给出手工命令。
TRUST_ROOT_SKIP="$TRUST_DIR/root-skip"; make_trust_root "$TRUST_ROOT_SKIP" other
: >"$TRUST_SUDO_LOG"
RUN_TRUST_ROOT="$TRUST_ROOT_SKIP" RUN_TRUST_EUID=1000 RUN_TRUST_STUB_LOG="$TRUST_SUDO_LOG" RUN_PATH="$TRUST_STUB:$BASE_PATH" \
  run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --no-trust-system-ca
assert_rc "独立包 --no-trust-system-ca 升级退出 0" 0
assert_contains "独立包 --no-trust-system-ca 输出跳过" "$ERR" "跳过"
assert_contains "独立包 --no-trust-system-ca 给出手工命令" "$ERR" "手工命令: sudo install -m 0644"
assert_eq "独立包 --no-trust-system-ca 不调用 sudo" "" "$(cat "$TRUST_SUDO_LOG")"
assert_eq "独立包 --no-trust-system-ca 记录 CA_TRUST_STATE=skipped" "skipped" "$(envv "$C_INSTALL/install.env" CA_TRUST_STATE)"
assert_no_file "独立包 --no-trust-system-ca 不写锚文件" "$TRUST_ROOT_SKIP/usr/local/share/ca-certificates/feedstock-connector-ca.crt"
assert_eq "独立包 --no-trust-system-ca 不重跑 setup" "$TRUST_SETUP_BASE" "$(grep -c '"cmd":"setup"' "$C_STUB_LOG" || true)"
trust_no_secrets "独立包 --no-trust-system-ca 输出" "$OUT$ERR"

# --trust-system-ca：升级（不重跑 setup）仍检查并安装；非交互使用 sudo -n；复检通过。
TRUST_ROOT_OK="$TRUST_DIR/root-ok"; make_trust_root "$TRUST_ROOT_OK" other
: >"$TRUST_SUDO_LOG"
RUN_TRUST_ROOT="$TRUST_ROOT_OK" RUN_TRUST_EUID=1000 RUN_TRUST_STUB_LOG="$TRUST_SUDO_LOG" RUN_PATH="$TRUST_STUB:$BASE_PATH" \
  run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --trust-system-ca
assert_rc "独立包 --trust-system-ca 升级退出 0" 0
assert_contains "独立包 --trust-system-ca 输出已安装" "$ERR" "已安装"
assert_file "独立包 --trust-system-ca 写入宿主锚文件" "$TRUST_ROOT_OK/usr/local/share/ca-certificates/feedstock-connector-ca.crt"
assert_eq "独立包 --trust-system-ca 锚文件内容与 CA 一致" "$(cat "$TRUST_CA")" "$(cat "$TRUST_ROOT_OK/usr/local/share/ca-certificates/feedstock-connector-ca.crt")"
assert_contains "独立包 --trust-system-ca 非交互使用 sudo -n" "$(cat "$TRUST_SUDO_LOG")" "-n install -m 0644"
assert_eq "独立包 --trust-system-ca 记录 CA_TRUST_STATE=installed" "installed" "$(envv "$C_INSTALL/install.env" CA_TRUST_STATE)"
assert_contains "独立包 --trust-system-ca 记录 CA_TRUST_STORE" "$(envv "$C_INSTALL/install.env" CA_TRUST_STORE)" "feedstock-connector-ca.crt"
assert_eq "独立包 --trust-system-ca 不重跑 setup" "$TRUST_SETUP_BASE" "$(grep -c '"cmd":"setup"' "$C_STUB_LOG" || true)"
trust_no_secrets "独立包 --trust-system-ca 输出" "$OUT$ERR"

# 已信任：安静通过、不安装、不调用 sudo。
: >"$TRUST_SUDO_LOG"
RUN_TRUST_ROOT="$TRUST_ROOT_OK" RUN_TRUST_EUID=1000 RUN_TRUST_STUB_LOG="$TRUST_SUDO_LOG" RUN_PATH="$TRUST_STUB:$BASE_PATH" \
  run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL"
assert_rc "独立包已信任后升级退出 0" 0
assert_contains "独立包已信任后输出已信任" "$ERR" "已信任"
assert_eq "独立包已信任后不调用 sudo" "" "$(cat "$TRUST_SUDO_LOG")"
assert_eq "独立包已信任后记录 CA_TRUST_STATE=trusted" "trusted" "$(envv "$C_INSTALL/install.env" CA_TRUST_STATE)"

# sudo -n 失败：警告+手工命令并继续完成升级（退出 0），不误报已安装。
TRUST_ROOT_FAIL="$TRUST_DIR/root-fail"; make_trust_root "$TRUST_ROOT_FAIL" other
: >"$TRUST_SUDO_LOG"; : >"$TRUST_FAIL_FLAG"
RUN_TRUST_ROOT="$TRUST_ROOT_FAIL" RUN_TRUST_EUID=1000 RUN_TRUST_STUB_LOG="$TRUST_SUDO_LOG" RUN_TRUST_FAIL_FLAG="$TRUST_FAIL_FLAG" RUN_PATH="$TRUST_STUB:$BASE_PATH" \
  run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --trust-system-ca
assert_rc "独立包 sudo -n 失败时升级仍退出 0" 0
assert_contains "独立包 sudo -n 失败时如实提示未安装" "$ERR" "未安装"
assert_contains "独立包 sudo -n 失败时给出手工命令" "$ERR" "手工命令: sudo install -m 0644"
assert_contains "独立包 sudo -n 失败时说明原因" "$ERR" "需要 root 或免密 sudo"
assert_eq "独立包 sudo -n 失败时记录 CA_TRUST_STATE=not_installed" "not_installed" "$(envv "$C_INSTALL/install.env" CA_TRUST_STATE)"
assert_no_file "独立包 sudo -n 失败时不写锚文件" "$TRUST_ROOT_FAIL/usr/local/share/ca-certificates/feedstock-connector-ca.crt"
trust_no_secrets "独立包 sudo -n 失败输出" "$OUT$ERR"
rm -f "$TRUST_FAIL_FLAG"

# `--` 后的 --install-system-ca 映射宿主信任并剥离；--reconfigure 的内部 setup 收到 --no-install-system-ca。
: >"$C_STUB_LOG"
: >"$TRUST_SUDO_LOG"
TRUST_ROOT_MAP="$TRUST_DIR/root-map"; make_trust_root "$TRUST_ROOT_MAP" other
RUN_TRUST_ROOT="$TRUST_ROOT_MAP" RUN_TRUST_EUID=1000 RUN_TRUST_STUB_LOG="$TRUST_SUDO_LOG" RUN_PATH="$TRUST_STUB:$BASE_PATH" \
  run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --reconfigure -- --install-system-ca
assert_rc "独立包 -- 后 --install-system-ca 映射并退出 0" 0
MAP_LOG="$(cat "$C_STUB_LOG")"
assert_contains "独立包 --reconfigure 运行 setup" "$MAP_LOG" '"cmd":"setup"'
assert_not_contains "独立包不向 setup 透传 --install-system-ca" "$MAP_LOG" '"--install-system-ca"'
assert_contains "独立包 setup 收到 --no-install-system-ca" "$MAP_LOG" '"--no-install-system-ca"'
assert_contains "独立包映射后仍报告系统信任状态" "$ERR" "系统信任"
trust_no_secrets "独立包映射输出" "$OUT$ERR"
# reconfigure 的 stub setup 会把 ca.crt 覆盖为无效内容；如实报告未安装，不误报已安装。
assert_not_contains "独立包无效 CA 不误报已安装" "$ERR" "系统信任: 已安装"
"$C_INSTALL/connector.sh" stop >/dev/null 2>&1 || true

# 互斥选项被拒绝（退出 2，不运行 setup）。
: >"$C_STUB_LOG"
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --trust-system-ca --no-trust-system-ca
assert_rc "独立包 --trust-system-ca 与 --no-trust-system-ca 互斥" 2
assert_contains "独立包互斥提示" "$ERR" "不能同时使用"
assert_eq "独立包互斥参数不运行 setup" "0" "$(grep -c '"cmd":"setup"' "$C_STUB_LOG" || true)"

# ---------------------------------------------------------------------------
# 2. 全局 CLI 冲突、--cli-dir/--force-cli、默认位置与交互确认
# ---------------------------------------------------------------------------
section "全局 CLI 冲突、--cli-dir/--force-cli、默认位置与交互确认"

new_case cli-conflict
CONFLICT_CLI_DIR="$C_CASE/other-cli"
mkdir -p "$CONFLICT_CLI_DIR"
CONFLICT_CLI="$CONFLICT_CLI_DIR/feedstock-connector"
printf '#!/bin/sh\n# OTHER_TOOL\n echo other\n' >"$CONFLICT_CLI"
chmod 0755 "$CONFLICT_CLI"
PORT="$(free_port)"
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$PORT" --cli-dir "$CONFLICT_CLI_DIR" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
assert_rc "非交互遇到未知同名文件退出 3" 3
assert_contains "未知文件冲突提示 --cli-dir" "$ERR" "--cli-dir"
assert_contains "未知文件冲突提示 --force-cli" "$ERR" "--force-cli"
assert_contains "未知文件冲突说明非本项目" "$ERR" "非本项目"
assert_contains "未知文件内容保持不变" "$(cat "$CONFLICT_CLI")" "OTHER_TOOL"
assert_no_file "冲突拒绝后未创建安装目录" "$C_INSTALL"
assert_eq "冲突拒绝后未运行 setup" "0" "$(grep -c '"cmd":"setup"' "$C_STUB_LOG" || true)"

run_case - bash "$PKG/install-connector.sh" --non-interactive --force-cli --install-dir "$C_INSTALL" --port "$PORT" --cli-dir "$CONFLICT_CLI_DIR" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
assert_rc "--force-cli 显式覆盖退出 0" 0
assert_contains "--force-cli 后文件带项目 marker" "$(cat "$CONFLICT_CLI")" "# feedstock-connector-managed: v1"
assert_eq "--force-cli 后全局 CLI 可用" "feedstock-connector $TEST_RELEASE_VERSION" "$(env HOME="$C_HOME" XDG_CONFIG_HOME="$C_XDG" PATH="$C_PATH" "$CONFLICT_CLI" --version 2>/dev/null)"
C_PATH="$CONFLICT_CLI_DIR:$BASE_PATH"
run_case - feedstock-connector status --json
assert_rc "覆盖安装后 status --json 退出 0" 0
run_case - feedstock-connector uninstall --yes
assert_rc "覆盖安装后可卸载" 0

# 安装目录与 CLI 目录均包含空格。
new_case spaces
C_INSTALL="$C_CASE/install dir with spaces"
SPACE_CLI_DIR="$C_CASE/cli dir with spaces"
PORT="$(free_port)"
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$PORT" --cli-dir "$SPACE_CLI_DIR" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt" --public-fetch-origin "https://connector.example"
assert_rc "含空格安装目录/CLI 目录安装退出 0" 0
LOG_TEXT="$(cat "$C_STUB_LOG")"
assert_contains "显式 --public-fetch-origin 原样透传" "$LOG_TEXT" "\"--public-fetch-origin\",\"https://connector.example\""
assert_not_contains "显式 --public-fetch-origin 时不追加默认值" "$LOG_TEXT" "https://127.0.0.1:"
assert_eq "含空格 INSTALL_DIR 正确写入" "$C_INSTALL" "$(envv "$C_INSTALL/install.env" INSTALL_DIR)"
assert_eq "含空格 DATA_DIR 正确写入" "$C_INSTALL/data" "$(envv "$C_INSTALL/install.env" DATA_DIR)"
assert_eq "含空格 GLOBAL_CLI_PATH 正确写入" "$SPACE_CLI_DIR/feedstock-connector" "$(envv "$C_INSTALL/install.env" GLOBAL_CLI_PATH)"
assert_file "含空格 CLI 目录写入全局 CLI" "$SPACE_CLI_DIR/feedstock-connector"
assert_eq "含空格当前指针内容正确" "$C_INSTALL" "$(cat "$C_XDG/feedstock-connector/current")"
assert_contains "含空格 CLI 目录给出 PATH 提示" "$ERR" "$SPACE_CLI_DIR"
run_case - "$SPACE_CLI_DIR/feedstock-connector" status --json
assert_rc "含空格目录全局 CLI status --json 退出 0" 0
printf '%s\n' "$OUT" >"$TMP/space-status.json"
assert_eq "含空格目录 status 的 install_dir" "$C_INSTALL" "$(json_get "$TMP/space-status.json" 'data.install_dir')"
run_case - "$SPACE_CLI_DIR/feedstock-connector" uninstall --yes
assert_rc "含空格目录卸载退出 0" 0
assert_no_file "含空格目录卸载移除全局 CLI" "$SPACE_CLI_DIR/feedstock-connector"

# 默认全局 CLI 位置（普通用户 ~/.local/bin）；root 环境跳过实际写入 /usr/local/bin。
new_case default-cli
if [ "$(id -u)" -ne 0 ]; then
  PORT="$(free_port)"
  run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$PORT" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
  assert_rc "未指定 --cli-dir 安装退出 0" 0
  assert_file "默认安装到 ~/.local/bin/feedstock-connector" "$C_HOME/.local/bin/feedstock-connector"
  assert_eq "默认 CLI 路径写入 install.env" "$C_HOME/.local/bin/feedstock-connector" "$(envv "$C_INSTALL/install.env" GLOBAL_CLI_PATH)"
  assert_eq "默认 CLI 指针指向安装目录" "$C_INSTALL" "$(cat "$C_XDG/feedstock-connector/current")"
  assert_contains "默认位置不在 PATH 时给出配置提示" "$ERR" "export PATH="
  assert_no_file "默认位置安装不修改 shell profile" "$C_HOME/.bashrc"
  run_case - "$C_HOME/.local/bin/feedstock-connector" uninstall --yes
  assert_rc "默认位置安装可卸载" 0
  assert_no_file "默认位置卸载移除全局 CLI" "$C_HOME/.local/bin/feedstock-connector"
else
  skip "当前为 root，跳过默认 ~/.local/bin 实际安装用例"
fi

# 交互确认（伪 TTY；无 script 时跳过）。
new_case interactive
if command -v script >/dev/null 2>&1; then
  PORT="$(free_port)"
  run_pty $'\n\n\ny\n' bash "$PKG/install-connector.sh" --install-dir "$C_INSTALL" --port "$PORT" --cli-dir "$C_CLI" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
  assert_rc "交互确认首次安装退出 0" 0
  assert_contains "交互模式提示首次安装确认" "$OUT" "确认开始"
  assert_contains "交互模式完成安装" "$OUT" "安装完成"
  assert_file "交互模式写入 data/connector.json" "$C_INSTALL/data/connector.json"
  assert_file "交互模式安装全局 CLI" "$C_CLI/feedstock-connector"
  LOG_TEXT="$(cat "$C_STUB_LOG")"
  assert_not_contains "交互模式不自动追加 --non-interactive" "$LOG_TEXT" "\"--non-interactive\""
  assert_not_contains "交互模式不自动追加 --public-fetch-origin" "$LOG_TEXT" "\"--public-fetch-origin\""
  C_PATH="$C_CLI:$BASE_PATH"
  run_case - feedstock-connector status --json
  assert_rc "交互安装后 status --json 退出 0" 0
  run_case - feedstock-connector uninstall --yes
  assert_rc "交互安装后可卸载" 0
else
  skip "缺少 util-linux script，跳过交互确认用例"
fi

# 交互模式遇到未知同名 CLI：默认取消，不覆盖未知文件、不启动服务。
new_case interactive-conflict
if command -v script >/dev/null 2>&1; then
  CONFLICT_CLI_DIR="$C_CASE/other-cli"
  mkdir -p "$CONFLICT_CLI_DIR"
  CONFLICT_CLI="$CONFLICT_CLI_DIR/feedstock-connector"
  printf '#!/bin/sh\n# OTHER_PTY_TOOL\n' >"$CONFLICT_CLI"
  chmod 0755 "$CONFLICT_CLI"
  PORT="$(free_port)"
  run_pty $'\n\n\ny\n\n' bash "$PKG/install-connector.sh" --install-dir "$C_INSTALL" --port "$PORT" --cli-dir "$CONFLICT_CLI_DIR" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
  assert_rc "交互冲突默认取消退出 3" 3
  assert_contains "交互冲突提示清空并替换" "$OUT" "清空并替换"
  assert_contains "交互冲突取消提示 --cli-dir" "$OUT" "--cli-dir"
  assert_contains "交互冲突取消后未知文件保持不变" "$(cat "$CONFLICT_CLI")" "OTHER_PTY_TOOL"
  assert_eq "交互冲突取消后未运行 setup" "0" "$(grep -c '"cmd":"setup"' "$C_STUB_LOG" || true)"
  assert_no_file "交互冲突取消后未生成 connector.json" "$C_INSTALL/data/connector.json"
  assert_no_file "交互冲突取消后未启动服务" "$C_INSTALL/.run/connector.pid"
else
  skip "缺少 util-linux script，跳过交互冲突用例"
fi

# ---------------------------------------------------------------------------
# 2b. --mcp-port / CONNECTOR_MCP_PORT：校验、冲突、占用预检、自定义与 install.env
# ---------------------------------------------------------------------------
section "--mcp-port 参数、预检与自定义端口"

new_case mcp-port-invalid
PORT="$(free_port)"
for bad_mcp in 0 70000 abc; do
  run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$PORT" --mcp-port "$bad_mcp" --cli-dir "$C_CLI" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
  assert_rc "非法 --mcp-port $bad_mcp 退出 2" 2
  assert_contains "非法 --mcp-port $bad_mcp 提示 MCP 端口" "$ERR" "MCP 端口"
  assert_no_file "非法 --mcp-port $bad_mcp 不创建安装目录" "$C_INSTALL"
done
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$PORT" --mcp-port "$PORT" --cli-dir "$C_CLI" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
assert_rc "MCP 端口等于连接器端口退出 2" 2
assert_contains "MCP 端口等于连接器端口提示" "$ERR" "MCP 端口不能与连接器端口相同"
assert_no_file "端口冲突不创建安装目录" "$C_INSTALL"
assert_eq "端口冲突未运行 setup" "0" "$(grep -c '"cmd":"setup"' "$C_STUB_LOG" || true)"

# 首次安装预检 MCP 端口被占用：失败且不落盘。
new_case mcp-port-busy
PORT="$(free_port)"; BLOCK_MCP=$((PORT + 4))
"$NODE_BIN" -e 'const net=require("node:net");const s=net.createServer();s.listen(Number(process.argv[1]),"127.0.0.1",()=>{console.log("ready");});setTimeout(()=>process.exit(0),30000);' "$BLOCK_MCP" >"$C_CASE/block.log" 2>&1 &
BLOCK_PID=$!
for _ in $(seq 1 50); do grep -q ready "$C_CASE/block.log" 2>/dev/null && break; sleep 0.1; done
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$PORT" --mcp-port "$BLOCK_MCP" --cli-dir "$C_CLI" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
kill "$BLOCK_PID" 2>/dev/null || true
wait "$BLOCK_PID" 2>/dev/null || true
assert_rc "MCP 端口被占用时安装器退出 2" 2
assert_contains "MCP 端口被占用提示 MCP 端口" "$ERR" "MCP 端口"
assert_contains "MCP 端口被占用提示占用" "$ERR" "已被占用"
assert_no_file "MCP 端口被占用不创建安装目录" "$C_INSTALL"

# 自定义 --mcp-port 与 CONNECTOR_MCP_PORT 生效并写入配置/install.env。
new_case mcp-port-custom
PORT="$(free_port)"; CUSTOM_MCP=$((PORT + 2))
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$PORT" --mcp-port "$CUSTOM_MCP" --cli-dir "$C_CLI" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
assert_rc "自定义 --mcp-port 安装退出 0" 0
assert_eq "自定义 mcp_listen_port 写入 connector.json" "$CUSTOM_MCP" "$(json_get "$C_INSTALL/data/connector.json" 'data.mcp_listen_port')"
assert_eq "自定义 MCP 端口写入 install.env MCP_PORT" "$CUSTOM_MCP" "$(envv "$C_INSTALL/install.env" MCP_PORT)"
LOG_TEXT="$(cat "$C_STUB_LOG")"
assert_contains "自定义 --mcp-port 传给 setup" "$LOG_TEXT" "\"--mcp-port\",\"$CUSTOM_MCP\""
if port_open "$PORT"; then pass "自定义 MCP 安装后 HTTPS 端口监听"; else fail "自定义 MCP 安装后 HTTPS 端口监听" "port $PORT"; fi
if port_open "$CUSTOM_MCP"; then pass "自定义 MCP 端口监听"; else fail "自定义 MCP 端口监听" "port $CUSTOM_MCP"; fi
C_PATH="$C_CLI:$BASE_PATH"
run_case - feedstock-connector mcp config --client
assert_rc "自定义 MCP 安装后 mcp config --client 退出 0" 0
assert_eq "mcp config --client 使用自定义 MCP 端口" "http://127.0.0.1:$CUSTOM_MCP/mcp" "$(printf '%s' "$OUT" | "$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(0,"utf8"));process.stdout.write(j.mcpServers.feedstock_mcp.url);')"
run_case - feedstock-connector info --json
printf '%s\n' "$OUT" >"$TMP/info-custom.json"
assert_eq "info mcp_url 使用自定义 MCP 端口" "http://127.0.0.1:$CUSTOM_MCP/mcp" "$(json_get "$TMP/info-custom.json" 'data.mcp_url')"
run_case - feedstock-connector uninstall --yes
assert_rc "自定义 MCP 安装可卸载" 0
C_PATH="$BASE_PATH"

# CONNECTOR_MCP_PORT 环境变量（未传 --mcp-port）。
new_case mcp-port-env
PORT="$(free_port)"; ENV_MCP=$((PORT + 2))
( cd "$C_WORK" && env HOME="$C_HOME" XDG_CONFIG_HOME="$C_XDG" PATH="$C_PATH" STUB_TEST_LOG="$C_STUB_LOG" CONNECTOR_MCP_PORT="$ENV_MCP" bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$PORT" --cli-dir "$C_CLI" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt" ) >"$TMP/.out" 2>"$TMP/.err"
RC=$?; OUT="$(cat "$TMP/.out")"; ERR="$(cat "$TMP/.err")"
assert_rc "CONNECTOR_MCP_PORT 安装退出 0" 0
assert_eq "CONNECTOR_MCP_PORT 写入 connector.json" "$ENV_MCP" "$(json_get "$C_INSTALL/data/connector.json" 'data.mcp_listen_port')"
assert_eq "CONNECTOR_MCP_PORT 写入 install.env MCP_PORT" "$ENV_MCP" "$(envv "$C_INSTALL/install.env" MCP_PORT)"
C_PATH="$C_CLI:$BASE_PATH"
run_case - feedstock-connector uninstall --yes
assert_rc "CONNECTOR_MCP_PORT 安装可卸载" 0

# ---------------------------------------------------------------------------
# 2c. 交互升级端口预检（旧服务占用自身默认 MCP 端口；首次安装冲突仍可重输）
# ---------------------------------------------------------------------------
section "交互升级端口预检"
start_port_listener() { # port
  "$NODE_BIN" -e '
const net = require("node:net");
net.createServer((sock) => sock.end()).listen(Number(process.argv[1]), "127.0.0.1");
setTimeout(() => process.exit(0), 60000);
' "$1" >"$C_WORK/listener.log" 2>&1 &
  LISTENER_PID=$!
  local i=0
  while [ "$i" -lt 50 ]; do
    if port_open "$1"; then return 0; fi
    i=$((i + 1)); sleep 0.1
  done
  return 1
}
stop_port_listener() {
  if [ -n "${LISTENER_PID:-}" ]; then kill "$LISTENER_PID" 2>/dev/null || true; wait "$LISTENER_PID" 2>/dev/null || true; LISTENER_PID=""; fi
}

if command -v script >/dev/null 2>&1; then
  new_case interactive-upgrade-mcp
  PORT="$(free_port)"; UPGRADE_MCP=$((PORT + 1))
  run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$PORT" --mcp-port "$UPGRADE_MCP" --cli-dir "$C_CLI" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
  assert_rc "交互升级前置安装退出 0" 0
  UPGRADE_PID_BEFORE="$(head -n1 "$C_INSTALL/.run/connector.pid" 2>/dev/null | tr -d '[:space:]')"
  # 旧服务正在运行，HTTPS 与 MCP 端口均由本实例占用；交互式升级沿用已保存端口直接确认。
  run_pty $'\n\n\n\n' bash "$PKG/install-connector.sh" --install-dir "$C_INSTALL" --port "$PORT" --cli-dir "$C_CLI" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
  assert_rc "旧服务占用默认端口时交互式升级退出 0" 0
  assert_not_contains "交互式升级不把自身 MCP 端口误报为占用" "$OUT" "MCP 端口 $UPGRADE_MCP 已被占用"
  assert_not_contains "交互式升级不输出端口占用提示" "$OUT" "已被占用"
  assert_contains "交互式升级完成" "$OUT" "升级"
  assert_eq "交互式升级保留 MCP_PORT" "$UPGRADE_MCP" "$(envv "$C_INSTALL/install.env" MCP_PORT)"
  assert_eq "交互式升级保留 mcp_listen_port" "$UPGRADE_MCP" "$(json_get "$C_INSTALL/data/connector.json" 'data.mcp_listen_port')"
  UPGRADE_PID_AFTER="$(head -n1 "$C_INSTALL/.run/connector.pid" 2>/dev/null | tr -d '[:space:]')"
  assert_contains "交互式升级后新服务监听原 MCP 端口" "$(cat "$C_INSTALL/logs/connector.out.log" 2>/dev/null)" "\"mcp_listen_port\":$UPGRADE_MCP"
  if [ -n "$UPGRADE_PID_AFTER" ] && [ "$UPGRADE_PID_AFTER" != "$UPGRADE_PID_BEFORE" ]; then pass "交互式升级重启旧服务"; else fail "交互式升级重启旧服务" "pid before=$UPGRADE_PID_BEFORE after=$UPGRADE_PID_AFTER"; fi
  assert_not_contains "交互式升级输出不含 stub PAT" "$OUT" "fspat_stub_pat_do_not_leak"
  assert_not_contains "交互式升级输出不含 stub 凭据" "$OUT" "fsc_stub_credential_do_not_leak"
  C_PATH="$C_CLI:$BASE_PATH"
  run_case - feedstock-connector uninstall --yes
  C_PATH="$BASE_PATH"
  assert_rc "交互式升级后可卸载" 0

  new_case interactive-first-conflict
  PORT="$(free_port)"; BUSY_MCP=$((PORT + 6)); FREE_MCP=$((PORT + 7))
  if start_port_listener "$BUSY_MCP"; then
    run_pty $'\n\n'"$BUSY_MCP"$'\n'"$FREE_MCP"$'\ny\n' bash "$PKG/install-connector.sh" --install-dir "$C_INSTALL" --port "$PORT" --cli-dir "$C_CLI" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
    stop_port_listener
    assert_rc "首次安装 MCP 端口冲突后重输空闲端口退出 0" 0
    assert_contains "首次安装提示 MCP 端口已被占用" "$OUT" "MCP 端口 $BUSY_MCP 已被占用"
    assert_eq "首次安装冲突重输后 MCP_PORT" "$FREE_MCP" "$(envv "$C_INSTALL/install.env" MCP_PORT)"
    assert_eq "首次安装冲突重输后 mcp_listen_port" "$FREE_MCP" "$(json_get "$C_INSTALL/data/connector.json" 'data.mcp_listen_port')"
    assert_not_contains "首次安装冲突重输输出不含 stub PAT" "$OUT" "fspat_stub_pat_do_not_leak"
    assert_not_contains "首次安装冲突重输输出不含 stub 凭据" "$OUT" "fsc_stub_credential_do_not_leak"
    C_PATH="$C_CLI:$BASE_PATH"
    run_case - feedstock-connector uninstall --yes
    C_PATH="$BASE_PATH"
    assert_rc "首次安装冲突重输后可卸载" 0
  else
    stop_port_listener
    fail "首次安装冲突前置监听" "port $BUSY_MCP not ready"
  fi
else
  skip "缺少 util-linux script，跳过交互升级端口预检用例"
fi

# ---------------------------------------------------------------------------
# 3. setup/启动失败与恢复
# ---------------------------------------------------------------------------
section "setup/启动失败与恢复"

new_case setup-fail
PORT="$(free_port)"
export STUB_SETUP_FAIL=1
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$PORT" --cli-dir "$C_CLI" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
unset STUB_SETUP_FAIL
assert_rc "setup 失败时安装器返回 setup 退出码" 2
assert_contains "setup 失败给出重新运行指引" "$ERR" "setup 失败"
assert_contains "setup 失败提示重新运行安装器" "$ERR" "重新运行本安装器"
assert_file "setup 失败保留已写入的 install.env" "$C_INSTALL/install.env"
assert_file "setup 失败保留已写入的 app" "$C_INSTALL/app/dist/server.js"
assert_no_file "setup 失败不生成 connector.json" "$C_INSTALL/data/connector.json"
assert_no_file "setup 失败不启动服务（无 pid）" "$C_INSTALL/.run/connector.pid"
if port_open "$PORT"; then fail "setup 失败不监听端口" "port $PORT open"; else pass "setup 失败不监听端口"; fi
assert_not_contains "setup 失败输出不含 stub PAT" "$OUT$ERR" "fspat_stub_pat_do_not_leak"

run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$PORT" --cli-dir "$C_CLI" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
assert_rc "缺少 connector.json 时重跑安装器恢复成功" 0
assert_contains "重跑检测到缺少 connector.json" "$ERR" "重新运行 setup"
assert_file "重跑后生成 connector.json" "$C_INSTALL/data/connector.json"
assert_file "重跑后写入 pid" "$C_INSTALL/.run/connector.pid"
assert_eq "重跑重新执行 setup" "2" "$(grep -c '"cmd":"setup"' "$C_STUB_LOG" || true)"
C_PATH="$C_CLI:$BASE_PATH"
run_case - feedstock-connector uninstall --purge-data --yes
assert_rc "setup 失败恢复后可卸载" 0
assert_no_file "setup 失败恢复后 purge 移除安装目录" "$C_INSTALL"

new_case start-fail
PORT="$(free_port)"
export STUB_SERVER_EXIT=1
run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$PORT" --cli-dir "$C_CLI" -- --center-url https://center.test:9043 --ca-fingerprint "deadbeef" --pat-file "$C_CASE/pat.txt"
unset STUB_SERVER_EXIT
assert_nonzero_rc "服务启动失败时安装器非零退出"
assert_contains "启动失败给出 logs 下一步" "$ERR" "logs --lines"
assert_contains "启动失败输出日志目录" "$ERR" "$C_INSTALL/logs"
assert_file "启动失败保留 data/connector.json" "$C_INSTALL/data/connector.json"
assert_no_file "启动失败清理 pid 文件" "$C_INSTALL/.run/connector.pid"
if port_open "$PORT"; then fail "启动失败不监听端口" "port $PORT open"; else pass "启动失败不监听端口"; fi

run_case - bash "$PKG/install-connector.sh" --non-interactive --install-dir "$C_INSTALL" --port "$PORT" --cli-dir "$C_CLI"
assert_rc "启动失败后重跑安装器恢复成功" 0
assert_eq "启动失败恢复不重新运行 setup" "1" "$(grep -c '"cmd":"setup"' "$C_STUB_LOG" || true)"
assert_file "启动失败恢复后写入 pid" "$C_INSTALL/.run/connector.pid"
C_PATH="$C_CLI:$BASE_PATH"
run_case - feedstock-connector status --json
assert_rc "启动失败恢复后 status --json 退出 0" 0
run_case - feedstock-connector uninstall --yes
assert_rc "启动失败恢复后可卸载" 0

# ---------------------------------------------------------------------------
# 4. 打包产物顶层文件与构建产物检查
# ---------------------------------------------------------------------------
section "打包产物：顶层安装器/模板与无 skills"

find_linux_artifact() {
  local candidate listing
  for candidate in \
    "$ROOT"/tmp/connector-package/feedstock-connector-*-linux*.tar.gz \
    "$ROOT"/src/connector/dist-package/feedstock-connector-*-linux-x64.tar.gz; do
    [ -f "$candidate" ] || continue
    listing="$(tar -tzf "$candidate" 2>/dev/null || true)"
    case "$listing" in
      *"/install-connector.sh"$'\n'*)
        printf '%s' "$candidate"
        return 0
        ;;
    esac
  done
  return 1
}

ARTIFACT="$(find_linux_artifact || true)"
if [ -z "$ARTIFACT" ] && [ -d "$ROOT/src/connector/node_modules" ] && [ -d "$ROOT/src/connector/tmp/node-runtime-cache/v22.22.2" ] && command -v npm >/dev/null 2>&1; then
  ( cd "$ROOT/src/connector" && npm run build >/dev/null 2>&1 && FEEDSTOCK_NODE_OFFLINE=1 FEEDSTOCK_NODE_CACHE_DIR="$ROOT/src/connector/tmp/node-runtime-cache" node scripts/package.mjs --skip-verify >/dev/null 2>&1 ) || true
  ARTIFACT="$(find_linux_artifact || true)"
fi

if [ -n "$ARTIFACT" ]; then
  TAR_LIST="$(tar -tzf "$ARTIFACT")"
  TOP_COUNT="$(printf '%s\n' "$TAR_LIST" | cut -d/ -f1 | sort -u | grep -c . || true)"
  assert_eq "Linux 包只有一个顶层目录" "1" "$TOP_COUNT"
  TOP_NAME="$(printf '%s\n' "$TAR_LIST" | cut -d/ -f1 | sort -u | head -n1)"
  for entry in install-connector.sh connector-control.sh connector-cli.sh connector-cli-install.sh connector-ca-trust.sh BUILD-INFO.json bin/feedstock-connector dist/server.js dist/cli.js dist/instance.js runtime/bin/node; do
    if grep -qxF -- "$TOP_NAME/$entry" <<<"$TAR_LIST"; then pass "Linux 包顶层包含 $entry"; else fail "Linux 包顶层包含 $entry" "artifact=$ARTIFACT"; fi
  done
  if printf '%s\n' "$TAR_LIST" | grep -E '(^|/)skills(/|$)' >/dev/null; then fail "Linux 包不含 skills/" "found skills entry"; else pass "Linux 包不含 skills/"; fi

  # BUILD-INFO 文件哈希应覆盖新增顶层文件。
  BUILD_INFO_JSON="$TMP/artifact-build-info.json"
  tar -xOzf "$ARTIFACT" "$TOP_NAME/BUILD-INFO.json" >"$BUILD_INFO_JSON"
  for entry in install-connector.sh connector-control.sh connector-cli.sh connector-cli-install.sh connector-ca-trust.sh; do
    if "$NODE_BIN" -e 'const fs=require("node:fs");const j=JSON.parse(fs.readFileSync(process.argv[1],"utf8"));process.exit(j.files && j.files[process.argv[2]] ? 0 : 1)' "$BUILD_INFO_JSON" "$entry"; then
      pass "BUILD-INFO 文件哈希包含 $entry"
    else
      fail "BUILD-INFO 文件哈希包含 $entry" "artifact=$ARTIFACT"
    fi
  done

  # Windows 包不带 Linux 控制脚本。
  WIN_ZIP="$(find "$ROOT/src/connector/dist-package" "$ROOT/tmp/connector-package" -maxdepth 1 -type f -name 'feedstock-connector-*-windows-x64.zip' 2>/dev/null | sort | tail -n1 || true)"
  if [ -n "$WIN_ZIP" ] && command -v python3 >/dev/null 2>&1; then
    WIN_NAMES="$(python3 - "$WIN_ZIP" <<'PY'
import sys, zipfile
with zipfile.ZipFile(sys.argv[1]) as zf:
    print('\n'.join(zf.namelist()))
PY
)"
    for entry in install-connector.sh connector-control.sh connector-cli.sh connector-cli-install.sh connector-ca-trust.sh; do
      if printf '%s\n' "$WIN_NAMES" | grep -E "(^|/)$(printf '%s' "$entry" | sed 's/\./\\./g')$" >/dev/null; then
        fail "Windows 包不含 Linux 条目 $entry" "found in zip"
      else
        pass "Windows 包不含 Linux 条目 $entry"
      fi
    done
  else
    skip "未找到 Windows 包，跳过 Windows 包条目检查"
  fi

  # 解压真实产物并验证顶层安装器 --help 与脚本语法。
  EXTRACT="$TMP/artifact-unpack"
  mkdir -p "$EXTRACT"
  tar -xzf "$ARTIFACT" -C "$EXTRACT"
  EXTRACTED="$EXTRACT/$TOP_NAME"
  if [ -x "$EXTRACTED/install-connector.sh" ]; then pass "产物内 install-connector.sh 可执行"; else fail "产物内 install-connector.sh 可执行" "not executable"; fi
  run_case - bash "$EXTRACTED/install-connector.sh" --help
  assert_rc "产物内 install-connector.sh --help 退出 0" 0
  assert_contains "产物内帮助包含 --install-dir" "$OUT" "--install-dir"
  assert_contains "产物内帮助包含 --cli-dir" "$OUT" "--cli-dir"
  assert_not_contains "产物内帮助不出现 skills" "$OUT" "skills"
  if bash -n "$EXTRACTED/connector-control.sh" && bash -n "$EXTRACTED/connector-cli.sh" && bash -n "$EXTRACTED/connector-cli-install.sh" && bash -n "$EXTRACTED/connector-ca-trust.sh"; then
    pass "产物内控制入口与全局 CLI 模板语法正确"
  else
    fail "产物内控制入口与全局 CLI 模板语法正确" "bash -n failed"
  fi
else
  skip "未找到包含 install-connector.sh 的 Linux 连接器包产物（请先运行 scripts/package-connector.sh）"
fi

# ---------------------------------------------------------------------------
# 汇总
# ---------------------------------------------------------------------------
if [ -s "$HOST_TRUST_GUARD_LOG" ]; then
  fail "测试全程未触发真实宿主信任命令（sudo/install/update-*/certutil 守卫未命中）" "$(cat "$HOST_TRUST_GUARD_LOG")"
else
  pass "测试全程未触发真实宿主信任命令（sudo/install/update-*/certutil 守卫未命中）"
fi
printf '\n== 汇总 ==\n'
printf 'pass: %d, fail: %d\n' "$PASS" "$FAIL"
if [ "$FAIL" -gt 0 ]; then
  printf '失败用例:\n' >&2
  for name in "${FAILED[@]}"; do printf '  - %s\n' "$name" >&2; done
  exit 1
fi
exit 0

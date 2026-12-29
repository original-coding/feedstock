#!/usr/bin/env bash
# Tests for the instance control entry template (scripts/connector-control.sh) and the
# Windows instance control entry templates (src/connector/windows/connector.cmd + connector.ps1).
#
# Only depends on bash, coreutils, node and python3 (python3 is used only for the PTY-driven
# interactive uninstall confirmation tests). Docker, the bundled connector runtime and the
# connector CLI are replaced by local stubs; no network, real center or real Docker is used.
#
# Run from the repository root:
#   bash tests/connector/test-control-entry.sh

set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd -P)"
TEMPLATE="$ROOT/scripts/connector-control.sh"
WIN_CMD="$ROOT/src/connector/windows/connector.cmd"
WIN_PS1="$ROOT/src/connector/windows/connector.ps1"
NODE_BIN="$(command -v node || true)"

FAILED=0
PASSED=0

pass() { PASSED=$((PASSED + 1)); printf 'ok %3d - %s\n' "$PASSED" "$1"; }
fail() { FAILED=$((FAILED + 1)); printf 'not ok %3d - %s\n' "$((PASSED + FAILED))" "$1"; shift; for line in "$@"; do printf '    %s\n' "$line"; done; }

assert_eq() { # expected actual label [extra...]
  local expected="$1" actual="$2" label="$3"
  shift 3
  if [ "$expected" = "$actual" ]; then pass "$label"; else fail "$label" "expected: [$expected]" "actual:   [$actual]" "$@"; fi
}

assert_contains() { # haystack needle label
  local haystack="$1" needle="$2" label="$3"
  if printf '%s' "$haystack" | grep -qF -- "$needle"; then pass "$label"; else fail "$label" "missing: [$needle]" "in: [$(printf '%s' "$haystack" | head -c 600)]"; fi
}

assert_not_contains() { # haystack needle label
  local haystack="$1" needle="$2" label="$3"
  if printf '%s' "$haystack" | grep -qF -- "$needle"; then fail "$label" "unexpected: [$needle]" "in: [$(printf '%s' "$haystack" | head -c 600)]"; else pass "$label"; fi
}

assert_file_exists() { if [ -e "$1" ] || [ -L "$1" ]; then pass "$2"; else fail "$2" "missing: $1"; fi; }
assert_file_absent() { if [ -e "$1" ] || [ -L "$1" ]; then fail "$2" "unexpectedly exists: $1"; else pass "$2"; fi; }

count_occurrences() { # haystack needle
  local hay="$1" needle="$2" n=0 rest="$1"
  while :; do
    case "$rest" in
      *"$needle"*) n=$((n + 1)); rest="${rest#*"$needle"}" ;;
      *) break ;;
    esac
  done
  printf '%s' "$n"
}

assert_no_secrets() { # label text
  local label="$1" hay="$2" pat bad=0
  for pat in 'fspat_' 'fsc_' 'BEGIN PRIVATE KEY' 'BEGIN CERTIFICATE'; do
    if printf '%s' "$hay" | grep -qF -- "$pat"; then
      fail "$label: must not leak secret pattern <$pat>"
      bad=1
    fi
  done
  if [ "$bad" -eq 0 ]; then pass "$label: no secrets in output"; fi
}

if [ -z "$NODE_BIN" ]; then
  echo "node is required for tests/connector/test-control-entry.sh" >&2
  exit 1
fi
if ! command -v python3 >/dev/null 2>&1; then
  echo "python3 is required for interactive tests in tests/connector/test-control-entry.sh" >&2
  exit 1
fi

if [ ! -f "$TEMPLATE" ]; then
  echo "missing template: $TEMPLATE" >&2
  exit 1
fi
if ! bash -n "$TEMPLATE"; then
  echo "scripts/connector-control.sh has a bash syntax error" >&2
  exit 1
fi

TMP_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/feedstock-control-entry.XXXXXX")"
cleanup() {
  # Best-effort: stop any connector processes left behind by failed assertions, then remove temp.
  if [ -d "$TMP_ROOT" ]; then
    for pidfile in "$TMP_ROOT"/*/install/.run/connector.pid; do
      [ -f "$pidfile" ] || continue
      pid="$(head -n1 "$pidfile" 2>/dev/null | tr -d '[:space:]')"
      case "$pid" in ''|*[!0-9]*) ;; *) kill -KILL "$pid" 2>/dev/null || true ;; esac
    done
    rm -rf -- "$TMP_ROOT"
  fi
}
trap cleanup EXIT

# 全局 CLI 模板的 download/ingest 会委托同目录 agent 工具；测试用临时 CLI 目录 + 转发 stub，
# 让原有 download/ingest 集成路径仍由实例控制入口执行。
GLOBAL_CLI_TMP_DIR="$TMP_ROOT/global-cli"
mkdir -p "$GLOBAL_CLI_TMP_DIR"
cp "$ROOT/scripts/connector-cli.sh" "$GLOBAL_CLI_TMP_DIR/feedstock-connector"
chmod 0755 "$GLOBAL_CLI_TMP_DIR/feedstock-connector"
write_agent_forward_stub() {
  local name="$1" tool="$2"
  cat >"$GLOBAL_CLI_TMP_DIR/$name" <<EOF
#!/usr/bin/env bash
set -uo pipefail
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
  chmod 0755 "$GLOBAL_CLI_TMP_DIR/$name"
}
write_agent_forward_stub feedstock-connector-download download
write_agent_forward_stub feedstock-connector-ingest ingest

CASE_SEQ=0
new_case_dir() {
  CASE_SEQ=$((CASE_SEQ + 1))
  local dir="$TMP_ROOT/case-$CASE_SEQ"
  mkdir -p "$dir"
  printf '%s' "$dir"
}

free_port() {
  local seqfile="${TMP_ROOT:-/tmp}/.free-port-seq" seq=0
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

env_file_get_port() { # install.env -> CONNECTOR_PORT value
  local v
  v="$(grep -m1 '^CONNECTOR_PORT=' "$1" 2>/dev/null | cut -d= -f2- | tr -d '\r"')"
  [ -n "$v" ] || v=9044
  printf '%s' "$v"
}

# ---------------------------------------------------------------------------
# Stub helpers
# ---------------------------------------------------------------------------

# Fake docker used by the container tests. Behaviour is driven by files under $FAKE_DOCKER_STATE:
#   daemon.ok (docker info succeeds), image.present (docker image inspect succeeds),
#   container.state (State.Status printed by docker inspect; ps -q prints an id when running).
# All invocations are appended to $FAKE_DOCKER_LOG.
write_fake_docker() {
  local path="$1"
  cat >"$path" <<'FAKE_DOCKER_EOF'
#!/usr/bin/env bash
set -u
# 单行记录每次调用（把参数内换行转义），便于断言参数与 helper 脚本标记。
log_line=""
for log_arg in "$@"; do
  log_line+="${log_arg//$'\n'/\\n} "
done
printf '%s\n' "$log_line" >> "${FAKE_DOCKER_LOG:?}"
state="${FAKE_DOCKER_STATE:?}"
cmd="${1:-}"
shift || true
case "$cmd" in
  info)
    [ -f "$state/daemon.ok" ] && exit 0 || exit 1
    ;;
  image)
    [ -f "$state/daemon.ok" ] || exit 1
    if [ "${1:-}" = "inspect" ] && [ -f "$state/image.present" ]; then exit 0; fi
    exit 1
    ;;
  inspect)
    [ -f "$state/daemon.ok" ] || exit 1
    if [ -f "$state/container.state" ] && [ -n "$(cat "$state/container.state")" ]; then
      cat "$state/container.state"
      exit 0
    fi
    exit 1
    ;;
  compose)
    [ -f "$state/daemon.ok" ] || exit 1
    sub=""
    for arg in "$@"; do
      case "$arg" in
        ps|up|down|logs|restart|start|stop) [ -z "$sub" ] && sub="$arg" ;;
      esac
    done
    case "$sub" in
      ps)
        if [ -f "$state/container.state" ] && [ "$(cat "$state/container.state")" = "running" ]; then
          printf 'fakecontainerid\n'
        fi
        exit 0
        ;;
      up)
        printf 'running\n' > "$state/container.state"
        exit 0
        ;;
      down)
        printf 'stopped\n' > "$state/container.state"
        exit 0
        ;;
      logs)
        printf 'fake container log line 1\nfake container log line 2\nfake container log line 3\n'
        exit 0
        ;;
      restart)
        printf 'running\n' > "$state/container.state"
        exit 0
        ;;
      *)
        exit 0
        ;;
    esac
    ;;
  run)
    [ -f "$state/daemon.ok" ] || exit 1
    help=0
    for arg in "$@"; do [ "$arg" = "--help" ] || [ "$arg" = "-h" ] && help=1; done
    if [ "$help" -eq 1 ]; then
      if printf '%s\n' "$@" | grep -qxF 'setup'; then
        printf 'STUB_SETUP_HELP (from image)\n'
        exit 0
      fi
      if printf '%s\n' "$@" | grep -qxF 'ingest'; then
        printf 'STUB_INGEST_HELP (from image)\n'
        exit 0
      fi
    fi
    # 镜像内 node helper（请求解析 / local_disk_path 改写）：脚本经 -e 传入，只走 stdin/stdout，不挂载文件。
    helper_script=""
    for arg in "$@"; do
      case "$arg" in
        *FEEDSTOCK_INGEST_PARSE_V1*|*FEEDSTOCK_INGEST_REWRITE_V1*) helper_script="$arg" ;;
      esac
    done
    if [ -n "$helper_script" ]; then
      node -e "$helper_script"
      exit $?
    fi
    if printf '%s\n' "$@" | grep -qxF '/app/dist/instance.js'; then
      sub=""
      for arg in "$@"; do
        case "$arg" in status|info) [ -z "$sub" ] && sub="$arg" ;; esac
      done
      get() { local flag="$1"; shift; local prev=""; for arg in "$@"; do if [ "$prev" = "$flag" ]; then printf '%s' "$arg"; return; fi; prev="$arg"; done; }
      # Re-run get with the original args (function args were overwritten by the loop above).
      json=0
      for arg in "$@"; do [ "$arg" = "--json" ] && json=1; done
      install_dir="$(get --install-dir "$@")"
      data_dir="$(get --data-dir "$@")"
      display_data_dir="$(get --display-data-dir "$@")"
      [ -n "$display_data_dir" ] || display_data_dir="$data_dir"
      kind="$(get --install-kind "$@")"
      control_entry="$(get --control-entry "$@")"
      process_state="$(get --process-state "$@")"
      source_version="$(get --source-version "$@")"
      mcp_url=""
      if [ -f "$display_data_dir/connector.json" ] && command -v node >/dev/null 2>&1; then
        mcp_url="$(node -e 'const fs=require("fs");try{const c=JSON.parse(fs.readFileSync(process.argv[1],"utf8"));const lp=Number(c.listen_port);const raw=Number(c.mcp_listen_port);const mp=Number.isInteger(raw)&&raw>=1&&raw<=65535&&raw!==lp?raw:lp+1;if(lp>=1&&lp<=65535&&mp>=1&&mp<=65535&&mp!==lp)process.stdout.write("http://127.0.0.1:"+mp+"/mcp");}catch{}' "$display_data_dir/connector.json" 2>/dev/null || true)"
      fi
      if [ "$json" -eq 1 ]; then
        if [ "$sub" = "info" ]; then
          if [ -n "$mcp_url" ]; then
            printf '{"install_format":1,"install_kind":"%s","install_dir":"%s","config_path":"%s/connector.json","pat_file":"%s/secrets/pat.txt","center_url":"https://stub-center.example","control_entry":"%s","source_version":"%s","mcp_url":"%s"}\n' \
              "$kind" "$install_dir" "$display_data_dir" "$display_data_dir" "$control_entry" "$source_version" "$mcp_url"
          else
            printf '{"install_format":1,"install_kind":"%s","install_dir":"%s","config_path":"%s/connector.json","pat_file":"%s/secrets/pat.txt","center_url":"https://stub-center.example","control_entry":"%s","source_version":"%s","mcp_url":null}\n' \
              "$kind" "$install_dir" "$display_data_dir" "$display_data_dir" "$control_entry" "$source_version"
          fi
        else
          printf '{"install_kind":"%s","install_dir":"%s","config_path":"%s/connector.json","pat_file":"%s/secrets/pat.txt","center_url":"https://stub-center.example","process_state":"%s","online":"unknown","control_entry":"%s"}\n' \
            "$kind" "$install_dir" "$display_data_dir" "$display_data_dir" "$process_state" "$control_entry"
        fi
      else
        printf 'feedstock 连接器状态\n  安装类型:   %s\n  进程状态:   %s\n' "$kind" "$process_state"
      fi
      exit 0
    fi
    # One-shot download: write the payload into the task temp dir under /data, print result JSON,
    # and snapshot .download-tmp so assertions can inspect mount args / task perms / content.
    if printf '%s\n' "$@" | grep -qxF 'download'; then
      dl_data_src=""; dl_out=""; dl_pid=""; dl_fid=""; dl_prev=""
      for arg in "$@"; do
        if [ "$dl_prev" = "-v" ]; then case "$arg" in *:/data) dl_data_src="${arg%:/data}" ;; esac; fi
        if [ "$dl_prev" = "--out" ]; then dl_out="$arg"; fi
        if [ "$dl_prev" = "--project-id" ]; then dl_pid="$arg"; fi
        if [ "$dl_prev" = "--file-id" ]; then dl_fid="$arg"; fi
        dl_prev="$arg"
      done
      dl_host_out="$dl_out"
      case "$dl_out" in
        /data/*) dl_host_out="$dl_data_src/${dl_out#/data/}" ;;
      esac
      dl_no_payload="${FAKE_DOCKER_DOWNLOAD_NO_PAYLOAD:-0}"
      dl_content="${FAKE_DOCKER_DOWNLOAD_CONTENT:-fake downloaded payload}"
      if [ "$dl_no_payload" != "1" ] && [ -n "$dl_host_out" ]; then
        mkdir -p -- "$(dirname -- "$dl_host_out")" 2>/dev/null || true
        printf '%s' "$dl_content" >"$dl_host_out"
      fi
      if [ -n "$dl_data_src" ] && [ -d "$dl_data_src/.download-tmp" ]; then
        rm -rf "$state/download-snapshot"
        mkdir -p "$state/download-snapshot"
        cp -a "$dl_data_src/.download-tmp/." "$state/download-snapshot/" 2>/dev/null || true
      fi
      if [ -n "${FAKE_DOCKER_DOWNLOAD_SLEEP:-}" ]; then sleep "$FAKE_DOCKER_DOWNLOAD_SLEEP"; fi
      if [ -n "${FAKE_DOCKER_DOWNLOAD_EXIT:-}" ]; then exit "$FAKE_DOCKER_DOWNLOAD_EXIT"; fi
      dl_bytes="0"; dl_sha=""
      if [ "$dl_no_payload" != "1" ] && [ -f "$(dirname -- "$dl_host_out")/$(basename -- "$dl_host_out")" ]; then
        dl_bytes="$(stat -c '%s' -- "$dl_host_out" 2>/dev/null || printf '0')"
        dl_sha="$(sha256sum -- "$dl_host_out" 2>/dev/null | awk '{print $1}')"
      fi
      [ -n "$dl_sha" ] || dl_sha="$(printf '%s' "$dl_content" | sha256sum | awk '{print $1}')"
      if [ -n "${FAKE_DOCKER_DOWNLOAD_SHA:-}" ]; then dl_sha="$FAKE_DOCKER_DOWNLOAD_SHA"; fi
      printf '{"file_id":"%s","project_id":"%s","path":"%s","bytes":%s,"sha256":"%s","content_hash":"%s"}\n' \
        "$dl_fid" "$dl_pid" "$dl_out" "$dl_bytes" "$dl_sha" "$dl_sha"
      exit 0
    fi
    # Non-help setup/ingest one-shot runs: capture stdin for ingest and exit with configured code.
    if printf '%s\n' "$@" | grep -qxF 'ingest'; then
      if [ -n "${FAKE_DOCKER_STDIN:-}" ]; then
        cat > "${FAKE_DOCKER_STDIN}"
      fi
      # 快照挂载到 /data 的数据目录中的 .ingest-tmp，供断言复制/改写结果（真实容器清理后会删除）。
      data_src=""; prev=""
      for arg in "$@"; do
        if [ "$prev" = "-v" ]; then case "$arg" in *:/data) data_src="${arg%:/data}" ;; esac; fi
        prev="$arg"
      done
      if [ -n "$data_src" ] && [ -d "$data_src/.ingest-tmp" ]; then
        rm -rf "$state/ingest-snapshot"
        mkdir -p "$state/ingest-snapshot"
        cp -a "$data_src/.ingest-tmp/." "$state/ingest-snapshot/" 2>/dev/null || true
      fi
      if [ -n "${FAKE_DOCKER_INGEST_SLEEP:-}" ]; then sleep "$FAKE_DOCKER_INGEST_SLEEP"; fi
      if [ -n "${FAKE_DOCKER_INGEST_EXIT:-}" ]; then exit "$FAKE_DOCKER_INGEST_EXIT"; fi
      if [ -n "${FAKE_DOCKER_RUN_EXIT:-}" ]; then exit "$FAKE_DOCKER_RUN_EXIT"; fi
      printf '{"status":"created"}\n'
      exit 0
    fi
    exit "${FAKE_DOCKER_RUN_EXIT:-0}"
    ;;
  *)
    exit 0
    ;;
esac
FAKE_DOCKER_EOF
  chmod 0755 "$path"
}

write_fake_standalone_app() {
  local root="$1"
  local data_dir="$2"
  mkdir -p "$root/app/runtime/bin" "$root/app/dist" "$data_dir/secrets" "$data_dir/storage"
  ln -sfn "$NODE_BIN" "$root/app/runtime/bin/node"

  cat >"$root/app/dist/instance.js" <<'FAKE_INSTANCE_EOF'
'use strict';
const fs = require('fs');
const path = require('path');
const args = process.argv.slice(2);
if (process.env.FAKE_INSTANCE_ARGS_LOG) fs.appendFileSync(process.env.FAKE_INSTANCE_ARGS_LOG, JSON.stringify(args) + '\n');
if (args[0] === '--help' || args[0] === 'help' || args.length === 0) {
  process.stdout.write('STUB_INSTANCE_HELP status info --json --install-dir\n');
  process.exit(0);
}
const command = args[0];
const get = (flag) => {
  const i = args.indexOf(flag);
  return i >= 0 && i + 1 < args.length ? args[i + 1] : '';
};
const has = (flag) => args.includes(flag);
const json = has('--json');
const installDir = get('--install-dir') || process.cwd();
let dataDir = get('--data-dir');
if (!dataDir) {
  try {
    const envText = fs.readFileSync(path.join(installDir, 'install.env'), 'utf8');
    const match = /^(?:CONNECTOR_DATA_DIR|DATA_DIR)=(.*)$/m.exec(envText);
    if (match) dataDir = match[1].replace(/^"|"$/g, '');
  } catch {}
  if (!dataDir) dataDir = path.join(installDir, 'data');
}
const processState = get('--process-state') || 'stopped';
let centerUrl = '';
let mcpUrl = null;
try {
  const cfg = JSON.parse(fs.readFileSync(path.join(dataDir, 'connector.json'), 'utf8'));
  centerUrl = cfg.center_url || '';
  const lp = Number(cfg.listen_port);
  const rawMcp = Number(cfg.mcp_listen_port);
  const mp = Number.isInteger(rawMcp) && rawMcp >= 1 && rawMcp <= 65535 && rawMcp !== lp ? rawMcp : lp + 1;
  if (lp >= 1 && lp <= 65535 && mp >= 1 && mp <= 65535 && mp !== lp) mcpUrl = 'http://127.0.0.1:' + mp + '/mcp';
} catch {}
if (command === 'info') {
  const info = {
    install_format: 1,
    install_kind: 'standalone',
    install_dir: installDir,
    config_path: path.join(dataDir, 'connector.json'),
    pat_file: path.join(dataDir, 'secrets', 'pat.txt'),
    center_url: centerUrl,
    control_entry: path.join(installDir, 'connector.sh'),
    source_version: '1.2.3',
    mcp_url: mcpUrl,
  };
  if (json) process.stdout.write(JSON.stringify(info, null, 2) + '\n');
  else process.stdout.write('feedstock 连接器安装信息\n  安装类型:   standalone\n  MCP 地址:   ' + (mcpUrl || '（未知）') + '\n  版本:       1.2.3\n下一步:\n  - 查看运行状态：feedstock-connector status\n');
  process.exit(0);
}
if (command === 'status') {
  const status = {
    install_kind: 'standalone',
    install_dir: installDir,
    config_path: path.join(dataDir, 'connector.json'),
    pat_file: path.join(dataDir, 'secrets', 'pat.txt'),
    center_url: centerUrl,
    process_state: processState,
    online: 'unknown',
    control_entry: path.join(installDir, 'connector.sh'),
  };
  if (json) process.stdout.write(JSON.stringify(status, null, 2) + '\n');
  else {
    const label = processState === 'running' ? '运行中' : processState === 'stopped' ? '未运行' : '未知';
    process.stdout.write('feedstock 连接器状态\n  进程状态:   ' + label + ' (' + processState + ')\n  中心在线:   未知（无法向中心确认） (unknown)\n下一步:\n  - 启动连接器：feedstock-connector start\n');
  }
  process.exit(0);
}
process.stderr.write('stub instance: unknown command\n');
process.exit(2);
FAKE_INSTANCE_EOF

  cat >"$root/app/dist/cli.js" <<'FAKE_CLI_EOF'
'use strict';
const fs = require('fs');
const path = require('path');
const args = process.argv.slice(2);
if (process.env.FAKE_CLI_ARGS_LOG) fs.appendFileSync(process.env.FAKE_CLI_ARGS_LOG, JSON.stringify(args) + '\n');
if (args[0] === 'setup' && (args.includes('--help') || args.includes('-h'))) {
  process.stdout.write('STUB_SETUP_HELP --non-interactive --ca-fingerprint --username --password-file\n');
  process.exit(0);
}
if (args[0] === 'ingest' && (args.includes('--help') || args.includes('-h'))) {
  process.stdout.write('STUB_INGEST_HELP --request --pat-file --config\n');
  process.exit(0);
}
if (args[0] === 'ingest') {
  const requestIndex = args.indexOf('--request');
  if (requestIndex >= 0 && args[requestIndex + 1] === '-') {
    let text = '';
    try { text = fs.readFileSync(0, 'utf8'); } catch {}
    if (process.env.FAKE_CLI_STDIN) fs.writeFileSync(process.env.FAKE_CLI_STDIN, text);
  }
  if (process.env.FAKE_CLI_EXIT) process.exit(Number(process.env.FAKE_CLI_EXIT));
  process.stdout.write('{"status":"created","project_id":"stub-project"}\n');
  process.exit(0);
}
if (args[0] === 'download') {
  const getArg = (flag) => {
    const i = args.indexOf(flag);
    return i >= 0 && i + 1 < args.length ? args[i + 1] : '';
  };
  if (args.includes('--help') || args.includes('-h')) {
    process.stdout.write('STUB_DOWNLOAD_HELP --project-id --file-id --out --force --json\n');
    process.exit(0);
  }
  if (process.env.FAKE_CLI_EXIT) process.exit(Number(process.env.FAKE_CLI_EXIT));
  const out = getArg('--out');
  const projectId = getArg('--project-id');
  const fileId = getArg('--file-id');
  const content = process.env.FAKE_CLI_DOWNLOAD_CONTENT || 'fake standalone payload';
  const buf = Buffer.from(content, 'utf8');
  fs.mkdirSync(path.dirname(out), { recursive: true });
  fs.writeFileSync(out, buf, { mode: 0o600 });
  const sha = require('crypto').createHash('sha256').update(buf).digest('hex');
  if (args.includes('--json')) {
    process.stdout.write(JSON.stringify({ file_id: fileId, project_id: projectId, path: out, bytes: buf.length, sha256: sha, content_hash: sha }) + '\n');
  } else {
    process.stdout.write('已下载文件到：' + out + '\n');
  }
  process.exit(0);
}
if (process.env.FAKE_CLI_EXIT) process.exit(Number(process.env.FAKE_CLI_EXIT));
process.stdout.write('STUB_SETUP_OK\n');
process.exit(0);
FAKE_CLI_EOF

  cat >"$root/app/dist/server.js" <<'FAKE_SERVER_EOF'
'use strict';
const fs = require('fs');
const net = require('net');
const args = process.argv.slice(2);
const configIndex = args.indexOf('--config');
const config = JSON.parse(fs.readFileSync(args[configIndex + 1], 'utf8'));
const host = (config.listen_host === '0.0.0.0' || config.listen_host === '::' || !config.listen_host) ? '127.0.0.1' : config.listen_host;
const rawMcp = Number(config.mcp_listen_port);
const mcpPort = Number.isInteger(rawMcp) && rawMcp >= 1 && rawMcp <= 65535 ? rawMcp : Number(config.listen_port) + 1;
if (!Number.isInteger(mcpPort) || mcpPort < 1 || mcpPort > 65535 || mcpPort === Number(config.listen_port)) {
  console.error('fake server error: invalid MCP port');
  process.exit(1);
}
const server = net.createServer((socket) => socket.end());
server.on('error', (err) => { console.error('fake server error: ' + err.message); process.exit(1); });
const mcpServer = net.createServer((socket) => socket.end());
mcpServer.on('error', (err) => { console.error('fake mcp server error: ' + err.message); process.exit(1); });
server.listen(config.listen_port, host, () => {
  mcpServer.listen(mcpPort, '127.0.0.1', () => {
    console.log(JSON.stringify({ msg: 'connector listening', port: config.listen_port, mcp_listen_port: mcpPort, pid: process.pid }));
  });
});
let stopping = false;
const stop = () => {
  if (stopping) return;
  stopping = true;
  let pending = 2;
  const done = () => { pending -= 1; if (pending <= 0) process.exit(0); };
  server.close(done);
  mcpServer.close(done);
  setTimeout(() => process.exit(0), 300);
};
process.on('SIGTERM', stop);
process.on('SIGINT', stop);
FAKE_SERVER_EOF

  mkdir -p "$root/app/docker"
  printf 'fake compose file\n' >"$root/app/docker/connector-compose.yaml"
}

write_config_json() { # data_dir port
  local data_dir="$1" port="$2"
  mkdir -p "$data_dir/secrets" "$data_dir/storage"
  cat >"$data_dir/connector.json" <<CONFIG_EOF
{
  "connector_id": "11111111-1111-4111-8111-111111111111",
  "credential": "fsc_control_entry_secret_credential_0123456789",
  "center_url": "https://127.0.0.1:19443",
  "listen_host": "127.0.0.1",
  "listen_port": $port,
  "tls_cert_file": "$data_dir/secrets/tls.crt",
  "tls_key_file": "$data_dir/secrets/tls.key",
  "public_fetch_origin": "https://127.0.0.1:$port",
  "external_ip": "127.0.0.1",
  "extra_sans": [],
  "local_api_url": "https://127.0.0.1:$port",
  "storage_dir": "$data_dir/storage",
  "allowed_origins": [],
  "software_version": "0.1.0",
  "heartbeat_interval_ms": 15000
}
CONFIG_EOF
  printf 'fspat_control_entry_secret_pat_0123456789\n' >"$data_dir/secrets/pat.txt"
  chmod 0600 "$data_dir/secrets/pat.txt"
  printf 'sentinel-data-file\n' >"$data_dir/storage/sentinel.txt"
}

# Global CLI stub with the project marker; the control entry must only delete marker-owned files.
write_global_cli() { # path [marker?]
  local path="$1" marker="${2:-1}"
  mkdir -p "$(dirname "$path")"
  if [ "$marker" -eq 1 ]; then
    printf '#!/usr/bin/env bash\n# feedstock-connector-managed: v1\necho fake global cli\n' >"$path"
  else
    printf '#!/usr/bin/env bash\necho someone elses cli\n' >"$path"
  fi
  chmod 0755 "$path"
}

# Build a standalone fixture under $1/install. Echoes the install root.
make_standalone_install() {
  local base="$1"
  local port="${2:-$(free_port)}"
  local root="$base/install"
  local data="$root/data"
  local cli="$base/bin/feedstock-connector"
  mkdir -p "$root" "$base/bin"
  write_fake_standalone_app "$root" "$data"
  write_config_json "$data" "$port"
  write_global_cli "$cli"
  cp "$TEMPLATE" "$root/connector.sh"
  cp "$ROOT/scripts/connector-ca-trust.sh" "$root/connector-ca-trust.sh"
  chmod 0755 "$root/connector.sh" "$root/connector-ca-trust.sh"
  {
    printf '# test install state\n'
    printf 'INSTALL_FORMAT=1\n'
    printf 'INSTALL_KIND=standalone\n'
    printf 'INSTALL_DIR=%s\n' "$root"
    printf 'DATA_DIR=%s\n' "$data"
    printf 'CONNECTOR_PORT=%s\n' "$port"
    printf 'SOURCE_VERSION=1.2.3\n'
    printf 'GLOBAL_CLI_PATH=%s\n' "$cli"
  } >"$root/install.env"
  printf 'install-info sentinel\n' >"$root/install-info.txt"
  printf '%s' "$root"
}

# Build a container fixture under $1/install. Echoes the install root.
make_container_install() {
  local base="$1"
  local root="$base/install"
  local data="$root/data"
  local cli="$base/bin/feedstock-connector"
  local state="$base/docker-state"
  mkdir -p "$root/app/docker" "$root/app/dist" "$root/app/runtime/bin" "$data/secrets" "$data/storage" "$base/bin" "$state"
  write_config_json "$data" 19443
  write_fake_docker "$base/bin/docker"
  write_global_cli "$cli"
  cp "$TEMPLATE" "$root/connector.sh"
  cp "$ROOT/scripts/connector-ca-trust.sh" "$root/connector-ca-trust.sh"
  chmod 0755 "$root/connector.sh" "$root/connector-ca-trust.sh"
  printf 'fake compose file\n' >"$root/app/docker/connector-compose.yaml"
  cat >"$root/connector.env" <<ENV_EOF
COMPOSE_PROJECT_NAME=test-project
CONNECTOR_IMAGE=feedstock-test-connector:0.1.0
CONNECTOR_PORT=19443
CONNECTOR_DATA_DIR=$data
CONNECTOR_UID=$(id -u)
HOST_GID=$(id -g)
ENV_EOF
  {
    printf 'INSTALL_FORMAT=1\n'
    printf 'INSTALL_KIND=container\n'
    printf 'INSTALL_DIR=%s\n' "$root"
    printf 'PROJECT_NAME=test-project\n'
    printf 'CONNECTOR_PORT=19443\n'
    printf 'CONNECTOR_DATA_DIR=%s\n' "$data"
    printf 'HOST_UID=%s\n' "$(id -u)"
    printf 'HOST_GID=%s\n' "$(id -g)"
    printf 'CONNECTOR_UID=%s\n' "$(id -u)"
    printf 'CONNECTOR_IMAGE=feedstock-test-connector:0.1.0\n'
    printf 'SOURCE_VERSION=1.2.3\n'
    printf 'GLOBAL_CLI_PATH=%s\n' "$cli"
  } >"$root/install.env"
  printf 'running\n' >"$state/container.state"
  printf '1\n' >"$state/daemon.ok"
  printf '1\n' >"$state/image.present"
  printf '%s' "$root"
}

# ---------------------------------------------------------------------------
# Small test runners
# ---------------------------------------------------------------------------

# Runs the control entry with an isolated HOME/XDG_CONFIG_HOME unless the caller overrides them.
# Sets RUN_RC, RUN_OUT, RUN_ERR. Extra env assignments are passed as VAR=value arguments after --.
# Stdin defaults to /dev/null (so tty detection is deterministic); set RUN_STDIN=<file> to feed stdin.
run_entry() { # root args... [-- env...]
  local root="$1"
  shift
  local -a envs=()
  local -a args=()
  local -a tokens=("$@")
  local sep=0 idx=0 token
  # A bare `--` is an env-assignment separator only when followed by VAR=value; otherwise it is a
  # literal separator forwarded to the control entry (as the global CLI does for setup/ingest).
  while [ "$idx" -lt "${#tokens[@]}" ]; do
    token="${tokens[$idx]}"
    if [ "$sep" -eq 0 ] && [ "$token" = "--" ] && [ $((idx + 1)) -lt "${#tokens[@]}" ] && [[ "${tokens[$((idx + 1))]}" == *=* ]]; then
      sep=1
      idx=$((idx + 1))
      continue
    fi
    if [ "$sep" -eq 0 ]; then args+=("$token"); else envs+=("$token"); fi
    idx=$((idx + 1))
  done
  local out_file err_file stdin_src var
  out_file="$(mktemp "$TMP_ROOT/out.XXXXXX")"
  err_file="$(mktemp "$TMP_ROOT/err.XXXXXX")"
  stdin_src="${RUN_STDIN:-/dev/null}"
  local -a passthrough=()
  for var in FAKE_INSTANCE_ARGS_LOG FAKE_CLI_ARGS_LOG FAKE_CLI_STDIN FAKE_CLI_EXIT FAKE_DOCKER_LOG FAKE_DOCKER_STATE FAKE_DOCKER_STDIN FAKE_DOCKER_RUN_EXIT FAKE_DOCKER_INGEST_EXIT; do
    if [ -n "${!var+x}" ]; then passthrough+=("$var=${!var}"); fi
  done
  ( cd "${RUN_CWD:-$PWD}" && env -i PATH="$PATH" HOME="${TEST_HOME:-$TMP_ROOT/home}" \
    CONNECTOR_CA_TRUST_ROOT="${RUN_TRUST_ROOT:-$DEFAULT_TRUST_ROOT}" \
    ${passthrough[@]+"${passthrough[@]}"} \
    ${envs[@]+"${envs[@]}"} \
    bash "$root/connector.sh" ${args[@]+"${args[@]}"} ) <"$stdin_src" >"$out_file" 2>"$err_file"
  RUN_RC=$?
  RUN_OUT="$(cat "$out_file")"
  RUN_ERR="$(cat "$err_file")"
  rm -f "$out_file" "$err_file"
}

# Runs the control entry under a PTY, sending the given input. Sets RUN_RC and RUN_OUT (combined).
run_entry_pty() { # input root args...
  local input="$1" root="$2"
  shift 2
  local out_file
  out_file="$(mktemp "$TMP_ROOT/pty.XXXXXX")"
  env -i PATH="$PATH" HOME="${TEST_HOME:-$TMP_ROOT/home}" CONNECTOR_CA_TRUST_ROOT="${RUN_TRUST_ROOT:-$DEFAULT_TRUST_ROOT}" python3 "$PTY_SCRIPT" "$input" bash "$root/connector.sh" "$@" >"$out_file" 2>&1
  RUN_RC=$?
  RUN_OUT="$(cat "$out_file")"
  RUN_ERR=""
  rm -f "$out_file"
}

assert_valid_json() { # file label
  local file="$1" label="$2"
  local out
  set +e
  out="$("$NODE_BIN" -e 'const fs=require("fs");try{JSON.parse(fs.readFileSync(process.argv[1],"utf8"));console.log("ok")}catch(e){console.log("bad: "+e.message)}' "$file" 2>&1)"
  set +e
  if [ "$out" = "ok" ]; then pass "$label"; else fail "$label" "invalid JSON: $out"; fi
}

json_field() { # file field
  "$NODE_BIN" -e 'const fs=require("fs");const j=JSON.parse(fs.readFileSync(process.argv[1],"utf8"));const v=j[process.argv[2]];process.stdout.write(typeof v==="string"?v:JSON.stringify(v));' "$1" "$2"
}

json_keys() { # file
  "$NODE_BIN" -e 'const fs=require("fs");const j=JSON.parse(fs.readFileSync(process.argv[1],"utf8"));process.stdout.write(Object.keys(j).join(","));' "$1"
}

# Isolation defaults for the whole script.
export TEST_HOME="$TMP_ROOT/home"
mkdir -p "$TEST_HOME"

# 安全测试接缝：默认 fake root + 宿主信任命令守卫。任何测试若意外触发真实 sudo/install/
# update-ca-*/certutil，会被守卫拦截并记录；脚本末尾断言守卫日志为空（信任专项测试显式使用
# 自己的 fake root 与 PATH stub，不触碰真实宿主信任）。
DEFAULT_TRUST_ROOT="$TMP_ROOT/default-trust-root"
mkdir -p "$DEFAULT_TRUST_ROOT"
HOST_GUARD_BIN="$TMP_ROOT/host-guard-bin"
HOST_TRUST_GUARD_LOG="$TMP_ROOT/host-trust-guard.log"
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
ORIG_PATH="$HOST_GUARD_BIN:$PATH"

# PTY helper (python3 standard library only) for interactive confirmation tests.
PTY_SCRIPT="$TMP_ROOT/pty_run.py"
cat >"$PTY_SCRIPT" <<'PTY_EOF'
import os, pty, select, sys, time
inp = sys.argv[1].encode()
cmd = sys.argv[2:]
pid, fd = pty.fork()
if pid == 0:
    os.execvp(cmd[0], cmd)
data = b''
sent = False
deadline = time.time() + 20
status = None
while time.time() < deadline:
    if not sent:
        time.sleep(0.25)
        try:
            os.write(fd, inp)
        except OSError:
            pass
        sent = True
    r, _, _ = select.select([fd], [], [], 0.2)
    if fd in r:
        try:
            chunk = os.read(fd, 4096)
        except OSError:
            chunk = b''
        if not chunk:
            break
        data += chunk
        continue
    try:
        wpid, st = os.waitpid(pid, os.WNOHANG)
    except ChildProcessError:
        wpid, st = pid, 0
    if wpid == pid:
        status = st
        while True:
            r, _, _ = select.select([fd], [], [], 0.1)
            if fd not in r:
                break
            try:
                chunk = os.read(fd, 4096)
            except OSError:
                chunk = b''
            if not chunk:
                break
            data += chunk
        break
if status is None:
    try:
        _, status = os.waitpid(pid, 0)
    except ChildProcessError:
        status = 0
sys.stdout.buffer.write(data)
sys.stdout.buffer.flush()
sys.exit(os.waitstatus_to_exitcode(status))
PTY_EOF

# ===========================================================================
# 1. Help, version and exit codes
# ===========================================================================
DIR="$(new_case_dir)"
ROOT_DIR="$(make_standalone_install "$DIR")"

run_entry "$ROOT_DIR"
assert_eq "0" "$RUN_RC" "no args: help exits 0"
assert_contains "$RUN_OUT" "feedstock 连接器实例控制入口" "no args: help is Chinese"
for word in status info start stop restart setup ingest logs uninstall help --home --json --help; do
  assert_contains "$RUN_OUT" "$word" "no args: help mentions $word"
done
assert_contains "$RUN_OUT" "$ROOT_DIR" "no args: help shows current install dir"
assert_eq "" "$RUN_ERR" "no args: nothing on stderr"

run_entry "$ROOT_DIR" --help
assert_eq "0" "$RUN_RC" "--help exits 0"
assert_contains "$RUN_OUT" "feedstock 连接器实例控制入口" "--help output matches"
run_entry "$ROOT_DIR" -h
assert_eq "0" "$RUN_RC" "-h exits 0"
run_entry "$ROOT_DIR" help
assert_eq "0" "$RUN_RC" "help exits 0"
assert_contains "$RUN_OUT" "feedstock-connector status" "help includes common examples"

run_entry "$ROOT_DIR" help status
assert_eq "0" "$RUN_RC" "help status exits 0"
assert_contains "$RUN_OUT" "--json" "help status mentions --json"
run_entry "$ROOT_DIR" help info
assert_eq "0" "$RUN_RC" "help info exits 0"
run_entry "$ROOT_DIR" help unknown-topic
assert_eq "2" "$RUN_RC" "help <unknown> exits 2"
assert_eq "" "$RUN_OUT" "help <unknown> writes no stdout"

for command in status info start stop restart logs setup ingest uninstall; do
  run_entry "$ROOT_DIR" "$command" --help
  assert_eq "0" "$RUN_RC" "$command --help exits 0"
  if [ -n "$RUN_OUT" ]; then pass "$command --help prints help"; else fail "$command --help prints help" "empty stdout"; fi
done
run_entry "$ROOT_DIR" setup --help
assert_contains "$RUN_OUT" "STUB_SETUP_HELP" "standalone setup --help delegates to the real setup help"
run_entry "$ROOT_DIR" ingest --help
assert_contains "$RUN_OUT" "--request" "ingest --help is Chinese and documents --request"
assert_contains "$RUN_OUT" "--pat-file" "ingest --help documents --pat-file"
assert_contains "$RUN_OUT" "feedstock-connector" "ingest --help mentions the global CLI"
assert_contains "$RUN_OUT" ".ingest-tmp" "ingest --help documents the task temp directory"
assert_contains "$RUN_OUT" "复制" "ingest --help documents copying source files"
assert_contains "$RUN_OUT" "改写" "ingest --help documents rewriting local_disk_path"
assert_contains "$RUN_OUT" "相对路径" "ingest --help documents relative path resolution"
assert_contains "$RUN_OUT" "保持原样" "ingest --help documents /data paths kept as-is"
assert_contains "$RUN_OUT" "serve" "ingest --help documents the serve local API path"
assert_not_contains "$RUN_OUT" "只读挂载" "ingest --help no longer describes read-only host mounts"
assert_not_contains "$RUN_OUT" "--direct" "ingest --help no longer advertises --direct"
assert_not_contains "$RUN_OUT" "跨进程" "ingest --help no longer describes cross-process locks"

run_entry "$ROOT_DIR" --version
assert_eq "0" "$RUN_RC" "--version exits 0"
assert_eq "feedstock-connector 1.2.3" "$RUN_OUT" "--version prints the installed source version"

run_entry "$ROOT_DIR" definitely-not-a-command
assert_eq "2" "$RUN_RC" "unknown command exits 2"
assert_eq "" "$RUN_OUT" "unknown command writes no stdout"
assert_contains "$RUN_ERR" "未知命令" "unknown command error is Chinese"
run_entry "$ROOT_DIR" status --bogus
assert_eq "2" "$RUN_RC" "unknown status option exits 2"
assert_eq "" "$RUN_OUT" "unknown status option writes no stdout"
run_entry "$ROOT_DIR" logs --bogus
assert_eq "2" "$RUN_RC" "unknown logs option exits 2"
run_entry "$ROOT_DIR" uninstall --bogus
assert_eq "2" "$RUN_RC" "unknown uninstall option exits 2"
run_entry "$ROOT_DIR" start --bogus
assert_eq "2" "$RUN_RC" "unknown start option exits 2"
run_entry "$ROOT_DIR" --json start
assert_eq "2" "$RUN_RC" "--json with a non-status command exits 2"
assert_contains "$RUN_ERR" "--json" "--json misuse explains that it only applies to status/info"

# Help works even for a broken installation, while commands fail with exit 2.
BROKEN_DIR="$(new_case_dir)"
cp "$TEMPLATE" "$BROKEN_DIR/connector.sh"
chmod 0755 "$BROKEN_DIR/connector.sh"
run_entry "$BROKEN_DIR"
assert_eq "0" "$RUN_RC" "help works without install.env"
assert_contains "$RUN_OUT" "feedstock 连接器实例控制入口" "help without install.env prints usage"
run_entry "$BROKEN_DIR" status --json
assert_eq "2" "$RUN_RC" "status without install.env exits 2"
assert_eq "" "$RUN_OUT" "status without install.env writes no stdout"
assert_contains "$RUN_ERR" "install.env" "status without install.env explains the missing state file"

# A moved/copied install directory whose install.env points elsewhere is rejected.
DIR="$(new_case_dir)"
ROOT_DIR="$(make_standalone_install "$DIR")"
sed -i.bak 's#^INSTALL_DIR=.*#INSTALL_DIR=/somewhere/else#' "$ROOT_DIR/install.env"
rm -f "$ROOT_DIR/install.env.bak"
run_entry "$ROOT_DIR" status --json
assert_eq "2" "$RUN_RC" "status rejects an INSTALL_DIR mismatch"
assert_eq "" "$RUN_OUT" "INSTALL_DIR mismatch writes no stdout"
assert_contains "$RUN_ERR" "INSTALL_DIR" "INSTALL_DIR mismatch explains the inconsistency"
run_entry "$ROOT_DIR" start --timeout 2
assert_eq "2" "$RUN_RC" "start rejects an INSTALL_DIR mismatch"
assert_file_absent "$ROOT_DIR/.run/connector.pid" "rejected start does not launch a process"

# ===========================================================================
# 2. Standalone status/info
# ===========================================================================
DIR="$(new_case_dir)"
ROOT_DIR="$(make_standalone_install "$DIR")"

run_entry "$ROOT_DIR" status --json
assert_eq "0" "$RUN_RC" "status --json exits 0"
assert_eq "" "$RUN_ERR" "status --json writes nothing to stderr"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/status.json"
assert_valid_json "$TMP_ROOT/status.json" "status --json produces valid JSON"
assert_eq "install_kind,install_dir,config_path,pat_file,center_url,process_state,online,control_entry" "$(json_keys "$TMP_ROOT/status.json")" "status --json exposes the fixed 8 fields"
assert_eq "standalone" "$(json_field "$TMP_ROOT/status.json" install_kind)" "status --json install_kind"
assert_eq "$ROOT_DIR" "$(json_field "$TMP_ROOT/status.json" install_dir)" "status --json install_dir"
assert_eq "$ROOT_DIR/data/connector.json" "$(json_field "$TMP_ROOT/status.json" config_path)" "status --json config_path"
assert_eq "$ROOT_DIR/data/secrets/pat.txt" "$(json_field "$TMP_ROOT/status.json" pat_file)" "status --json pat_file"
assert_eq "https://127.0.0.1:19443" "$(json_field "$TMP_ROOT/status.json" center_url)" "status --json center_url"
assert_eq "stopped" "$(json_field "$TMP_ROOT/status.json" process_state)" "status --json process_state"
assert_eq "unknown" "$(json_field "$TMP_ROOT/status.json" online)" "status --json online unknown without center"
assert_eq "$ROOT_DIR/connector.sh" "$(json_field "$TMP_ROOT/status.json" control_entry)" "status --json control_entry"
assert_not_contains "$RUN_OUT$RUN_ERR" "fspat_control_entry_secret_pat_0123456789" "status --json does not leak PAT"
assert_not_contains "$RUN_OUT$RUN_ERR" "fsc_control_entry_secret_credential_0123456789" "status --json does not leak connector credential"

run_entry "$ROOT_DIR" --json status
assert_eq "0" "$RUN_RC" "--json before command works"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/status2.json"
assert_valid_json "$TMP_ROOT/status2.json" "global --json before status produces JSON"
assert_eq "standalone" "$(json_field "$TMP_ROOT/status2.json" install_kind)" "--json before status selects JSON output"

run_entry "$ROOT_DIR" info --json
assert_eq "0" "$RUN_RC" "info --json exits 0"
assert_eq "" "$RUN_ERR" "info --json stderr empty"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/info.json"
assert_valid_json "$TMP_ROOT/info.json" "info --json produces valid JSON"
assert_eq "install_format,install_kind,install_dir,config_path,pat_file,center_url,control_entry,source_version,mcp_url" "$(json_keys "$TMP_ROOT/info.json")" "info --json exposes installation metadata"
assert_eq "1" "$(json_field "$TMP_ROOT/info.json" install_format)" "info --json install_format"
assert_eq "standalone" "$(json_field "$TMP_ROOT/info.json" install_kind)" "info --json install_kind"
assert_eq "1.2.3" "$(json_field "$TMP_ROOT/info.json" source_version)" "info --json source_version"
INFO_PORT="$(env_file_get_port "$ROOT_DIR/install.env")"
assert_eq "http://127.0.0.1:$((INFO_PORT + 1))/mcp" "$(json_field "$TMP_ROOT/info.json" mcp_url)" "info --json mcp_url defaults to listen_port + 1 HTTP MCP URL"
assert_not_contains "$RUN_OUT" "fspat_" "info --json does not leak PAT"
assert_not_contains "$RUN_OUT" "fsc_" "info --json does not leak credential"

run_entry "$ROOT_DIR" status
assert_eq "0" "$RUN_RC" "human status exits 0"
assert_contains "$RUN_OUT" "feedstock 连接器状态" "human status is Chinese"
assert_contains "$RUN_OUT" "未运行" "human status shows stopped state"
assert_not_contains "$RUN_OUT$RUN_ERR" "fspat_" "human status does not leak PAT"
run_entry "$ROOT_DIR" info
assert_eq "0" "$RUN_RC" "human info exits 0"
assert_contains "$RUN_OUT" "feedstock 连接器安装信息" "human info is Chinese"
assert_contains "$RUN_OUT" "MCP 地址" "human info shows the MCP address"
assert_contains "$RUN_OUT" "http://127.0.0.1:$((INFO_PORT + 1))/mcp" "human info shows the HTTP MCP URL"

# ===========================================================================
# 3. Standalone start / stop / restart / logs (must never delete data/)
# ===========================================================================
DIR="$(new_case_dir)"
ROOT_DIR="$(make_standalone_install "$DIR")"
export FAKE_INSTANCE_ARGS_LOG="$DIR/instance-args.log"

run_entry "$ROOT_DIR" logs
assert_eq "0" "$RUN_RC" "logs before start exits 0"
assert_contains "$RUN_OUT" "暂无日志文件" "logs before start says there are no logs yet"

run_entry "$ROOT_DIR" start --timeout 10
assert_eq "0" "$RUN_RC" "start exits 0"
assert_contains "$RUN_OUT$RUN_ERR" "已启动" "start reports success"
PID_FILE="$ROOT_DIR/.run/connector.pid"
assert_file_exists "$PID_FILE" "start writes .run/connector.pid"
PID1="$(head -n1 "$PID_FILE" 2>/dev/null | tr -d '[:space:]')"
case "$PID1" in ''|*[!0-9]*) fail "pid file contains a numeric pid" "pid=$PID1";; *) if kill -0 "$PID1" 2>/dev/null; then pass "connector process is alive"; else fail "connector process is alive" "pid $PID1 not alive"; fi;; esac
assert_file_exists "$ROOT_DIR/logs/connector.out.log" "start writes logs/connector.out.log"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "start preserves data/"

run_entry "$ROOT_DIR" status --json
printf '%s' "$RUN_OUT" >"$TMP_ROOT/status-running.json"
assert_eq "running" "$(json_field "$TMP_ROOT/status-running.json" process_state)" "status --json reports running"
assert_contains "$(cat "$FAKE_INSTANCE_ARGS_LOG")" '"--process-state","running"' "control entry passes --process-state running to the status helper"
assert_contains "$RUN_OUT" "\"online\": \"unknown\"" "running status keeps online unknown without center"

run_entry "$ROOT_DIR" start --timeout 5
assert_eq "0" "$RUN_RC" "start when already running exits 0"
assert_contains "$RUN_OUT$RUN_ERR" "已在运行" "start when already running is idempotent"
PID_AGAIN="$(head -n1 "$PID_FILE" 2>/dev/null | tr -d '[:space:]')"
assert_eq "$PID1" "$PID_AGAIN" "start when already running keeps the same pid"

run_entry "$ROOT_DIR" logs --lines 2
assert_eq "0" "$RUN_RC" "logs --lines 2 exits 0"
assert_contains "$RUN_OUT" "connector listening" "logs shows connector log lines"
run_entry "$ROOT_DIR" logs --lines nope
assert_eq "2" "$RUN_RC" "logs --lines with non-numeric value exits 2"
run_entry "$ROOT_DIR" logs --lines 0
assert_eq "0" "$RUN_RC" "logs --lines 0 exits 0"

run_entry "$ROOT_DIR" restart --timeout 10
assert_eq "0" "$RUN_RC" "restart exits 0"
assert_contains "$RUN_OUT$RUN_ERR" "已启动" "restart starts the connector again"
PID2="$(head -n1 "$PID_FILE" 2>/dev/null | tr -d '[:space:]')"
if [ -n "$PID2" ] && [ "$PID2" != "$PID1" ]; then pass "restart starts a new process"; else fail "restart starts a new process" "old=$PID1 new=$PID2"; fi
if kill -0 "$PID1" 2>/dev/null; then fail "restart stops the previous process" "old pid $PID1 still alive"; else pass "restart stops the previous process"; fi
if kill -0 "$PID2" 2>/dev/null; then pass "restart leaves the new process running"; else fail "restart leaves the new process running" "new pid $PID2 not alive"; fi
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "restart preserves data/"

run_entry "$ROOT_DIR" stop
assert_eq "0" "$RUN_RC" "stop exits 0"
assert_contains "$RUN_OUT$RUN_ERR" "已停止" "stop reports success"
assert_file_absent "$PID_FILE" "stop removes the pid file"
if kill -0 "$PID2" 2>/dev/null; then fail "stop terminates the connector process" "pid $PID2 still alive"; else pass "stop terminates the connector process"; fi
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "stop preserves data/"
assert_file_exists "$ROOT_DIR/data/secrets/pat.txt" "stop preserves secrets in data/"

run_entry "$ROOT_DIR" stop
assert_eq "0" "$RUN_RC" "stop when not running exits 0"
assert_contains "$RUN_OUT$RUN_ERR" "未运行" "stop when not running says so"

run_entry "$ROOT_DIR" restart --timeout 10
assert_eq "0" "$RUN_RC" "restart when stopped starts the connector"
assert_file_exists "$PID_FILE" "restart when stopped writes the pid file"
run_entry "$ROOT_DIR" stop >/dev/null 2>&1 || true
unset FAKE_INSTANCE_ARGS_LOG

# ===========================================================================
# 4. Standalone setup
# ===========================================================================
DIR="$(new_case_dir)"
ROOT_DIR="$(make_standalone_install "$DIR")"
export FAKE_CLI_ARGS_LOG="$DIR/cli-args.log"
touch "$FAKE_CLI_ARGS_LOG"

run_entry "$ROOT_DIR" setup --non-interactive --username alice --password-file "$DIR/pw"
assert_eq "0" "$RUN_RC" "setup exits 0"
assert_contains "$(cat "$FAKE_CLI_ARGS_LOG")" '["setup","--install-dir","'"$ROOT_DIR/data"'","--non-interactive","--username","alice","--password-file","'"$DIR/pw"'"]' "setup forwards args and fixes --install-dir to data/"
assert_contains "$RUN_OUT" "feedstock-connector start" "setup when stopped suggests start"
assert_file_absent "$ROOT_DIR/.run/connector.pid" "setup when stopped does not start the service"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "setup preserves data/"

# A literal `--` separator forwarded by the global CLI is consumed (not passed to setup).
: >"$FAKE_CLI_ARGS_LOG"
run_entry "$ROOT_DIR" setup -- --non-interactive --username bob
assert_eq "0" "$RUN_RC" "setup with a literal -- separator exits 0"
assert_contains "$(cat "$FAKE_CLI_ARGS_LOG")" '["setup","--install-dir","'"$ROOT_DIR/data"'","--non-interactive","--username","bob"]' "setup consumes the global CLI -- separator"
assert_not_contains "$(cat "$FAKE_CLI_ARGS_LOG")" '"--"' "setup never forwards the literal -- to cli.js"
run_entry "$ROOT_DIR" setup -- --install-dir /tmp/elsewhere
assert_eq "2" "$RUN_RC" "managed setup arguments after -- are still rejected"

# The global argument scan stops at a literal `--`: --json/--help after it belong to the command.
: >"$FAKE_CLI_ARGS_LOG"
run_entry "$ROOT_DIR" setup -- --non-interactive --json
assert_eq "0" "$RUN_RC" "setup -- --json exits 0"
assert_contains "$(cat "$FAKE_CLI_ARGS_LOG")" '["setup","--install-dir","'"$ROOT_DIR/data"'","--non-interactive","--json"]' "setup forwards --json after the literal -- separator"
assert_not_contains "$RUN_OUT$RUN_ERR" "仅支持 status 与 info" "post--- --json is not treated as a global --json misuse"
run_entry "$ROOT_DIR" setup -- --help
assert_eq "0" "$RUN_RC" "setup -- --help exits 0"
assert_contains "$RUN_OUT" "STUB_SETUP_HELP" "setup -- --help displays setup help"
: >"$FAKE_CLI_ARGS_LOG"

# Managed path/port args are rejected before invoking setup.
: >"$FAKE_CLI_ARGS_LOG"
for bad_arg in "--install-dir=/tmp/elsewhere" "--config=/tmp/x.json" "--secrets-dir=/tmp/s" "--storage-dir=/tmp/st" "--listen-port=1"; do
  run_entry "$ROOT_DIR" setup --non-interactive "$bad_arg"
  assert_eq "2" "$RUN_RC" "setup rejects managed argument $bad_arg"
  assert_contains "$RUN_ERR" "由实例控制入口管理" "setup managed argument error explains ownership ($bad_arg)"
done
assert_eq "" "$(cat "$FAKE_CLI_ARGS_LOG")" "rejected setup arguments never invoke the CLI"

# Interactive setup requires TTY (non-interactive without --non-interactive).
run_entry "$ROOT_DIR" setup
assert_eq "2" "$RUN_RC" "interactive setup without TTY exits 2"
assert_contains "$RUN_ERR" "--non-interactive" "interactive setup without TTY gives the automation hint"

# setup while running stops the service, runs setup, then restarts it.
run_entry "$ROOT_DIR" start --timeout 10
PID_BEFORE="$(head -n1 "$ROOT_DIR/.run/connector.pid" 2>/dev/null | tr -d '[:space:]')"
: >"$FAKE_CLI_ARGS_LOG"
run_entry "$ROOT_DIR" setup --non-interactive --username alice
assert_eq "0" "$RUN_RC" "setup while running exits 0"
assert_contains "$RUN_OUT" "已重新配置并重启" "setup while running reports restart"
PID_AFTER="$(head -n1 "$ROOT_DIR/.run/connector.pid" 2>/dev/null | tr -d '[:space:]')"
if [ -n "$PID_AFTER" ] && [ "$PID_AFTER" != "$PID_BEFORE" ]; then pass "setup while running restarts with a new pid"; else fail "setup while running restarts with a new pid" "before=$PID_BEFORE after=$PID_AFTER"; fi
if kill -0 "$PID_AFTER" 2>/dev/null; then pass "setup while running leaves the connector running"; else fail "setup while running leaves the connector running" "pid $PID_AFTER not alive"; fi
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "setup while running preserves data/"

# A failing setup keeps data and leaves the service stopped, returning the setup exit code.
run_entry "$ROOT_DIR" stop >/dev/null 2>&1 || true
run_entry "$ROOT_DIR" setup --non-interactive -- "FAKE_CLI_EXIT=7"
assert_eq "7" "$RUN_RC" "setup propagates the setup exit code"
assert_contains "$RUN_ERR" "setup 失败" "setup failure message is Chinese"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "failed setup preserves data/"
unset FAKE_CLI_ARGS_LOG

# ===========================================================================
# 5. Standalone ingest
# ===========================================================================
DIR="$(new_case_dir)"
ROOT_DIR="$(make_standalone_install "$DIR")"
export FAKE_CLI_ARGS_LOG="$DIR/cli-args.log"
export FAKE_CLI_STDIN="$DIR/cli-stdin.txt"
touch "$FAKE_CLI_ARGS_LOG"
REQUEST_FILE="$DIR/request.json"
printf '{"schema_version":"1"}\n' >"$REQUEST_FILE"

run_entry "$ROOT_DIR" ingest --request "$REQUEST_FILE"
assert_eq "0" "$RUN_RC" "ingest --request exits 0"
assert_contains "$RUN_OUT" '"status":"created"' "ingest prints the CLI result JSON"
assert_contains "$(cat "$FAKE_CLI_ARGS_LOG")" '["ingest","--config","'"$ROOT_DIR/data/connector.json"'","--request","'"$REQUEST_FILE"'","--pat-file","'"$ROOT_DIR/data/secrets/pat.txt"'"]' "ingest forwards config/request/default PAT file"
assert_not_contains "$RUN_OUT$RUN_ERR" "fspat_control_entry_secret_pat_0123456789" "ingest control entry does not print the PAT"

: >"$FAKE_CLI_ARGS_LOG"
printf 'from-stdin-request' >"$DIR/stdin-request.txt"
RUN_STDIN="$DIR/stdin-request.txt" run_entry "$ROOT_DIR" ingest --request -
assert_eq "0" "$RUN_RC" "ingest --request - exits 0"
assert_eq "from-stdin-request" "$(cat "$FAKE_CLI_STDIN" 2>/dev/null)" "ingest --request - passes stdin to the CLI"

: >"$FAKE_CLI_ARGS_LOG"
CUSTOM_PAT="$DIR/custom-pat.txt"
printf 'fspat_custom_pat_0123456789\n' >"$CUSTOM_PAT"
run_entry "$ROOT_DIR" ingest --request "$REQUEST_FILE" --pat-file "$CUSTOM_PAT"
assert_eq "0" "$RUN_RC" "ingest --pat-file exits 0"
assert_contains "$(cat "$FAKE_CLI_ARGS_LOG")" '--pat-file","'"$CUSTOM_PAT"'"' "ingest honors a custom --pat-file"

: >"$FAKE_CLI_ARGS_LOG"
printf '{"via":"separator"}\n' >"$DIR/separator-request.json"
run_entry "$ROOT_DIR" ingest -- --request "$DIR/separator-request.json"
assert_eq "0" "$RUN_RC" "ingest with a literal -- separator exits 0"
assert_contains "$(cat "$FAKE_CLI_ARGS_LOG")" '["ingest","--config","'"$ROOT_DIR/data/connector.json"'","--request","'"$DIR/separator-request.json"'","--pat-file","'"$ROOT_DIR/data/secrets/pat.txt"'"]' "ingest consumes the global CLI -- separator"
run_entry "$ROOT_DIR" ingest -- --help
assert_eq "0" "$RUN_RC" "ingest -- --help exits 0"
assert_contains "$RUN_OUT" "feedstock-connector ingest" "ingest -- --help displays ingest help"
assert_contains "$RUN_OUT" "--request" "ingest -- --help documents --request"

: >"$FAKE_CLI_ARGS_LOG"
run_entry "$ROOT_DIR" ingest
assert_eq "2" "$RUN_RC" "ingest without --request exits 2"
assert_contains "$RUN_ERR" "--request" "ingest missing request hint"
run_entry "$ROOT_DIR" ingest --request "$DIR/missing-request.json"
if [ "$RUN_RC" -ne 0 ]; then pass "ingest with a missing request file fails"; else fail "ingest with a missing request file fails" "exit 0"; fi
assert_contains "$RUN_ERR" "请求文件不存在" "ingest missing request file hint is Chinese"
run_entry "$ROOT_DIR" ingest --request "$REQUEST_FILE" --pat-file "$DIR/missing-pat.txt"
assert_eq "2" "$RUN_RC" "ingest with a missing --pat-file exits 2"
assert_contains "$RUN_ERR" "setup" "ingest missing PAT points at setup"
run_entry "$ROOT_DIR" ingest --request "$REQUEST_FILE" --config /tmp/other.json
assert_eq "2" "$RUN_RC" "ingest rejects --config override"
assert_eq "" "$(cat "$FAKE_CLI_ARGS_LOG")" "rejected ingest options never invoke the CLI"
unset FAKE_CLI_ARGS_LOG FAKE_CLI_STDIN

# ===========================================================================
# 6. Standalone uninstall
# ===========================================================================
uninstall_env() { # base
  printf 'env -i PATH=%s HOME=%s' "$PATH" "${TEST_HOME:-$TMP_ROOT/home}"
}

# (a) --yes keeps data, removes install files, CLI and pointer.
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
CLI="$DIR/bin/feedstock-connector"
printf 'keep-data\n' >"$ROOT_DIR/data/storage/keep.txt"
CASE_HOME="$DIR/home"; mkdir -p "$CASE_HOME/.config/feedstock-connector"
POINTER="$CASE_HOME/.config/feedstock-connector/current"
printf '%s\n' "$ROOT_DIR" >"$POINTER"; chmod 0600 "$POINTER"
TEST_HOME="$CASE_HOME" run_entry "$ROOT_DIR" uninstall --yes -- "XDG_CONFIG_HOME=$CASE_HOME/.config"
assert_eq "0" "$RUN_RC" "uninstall --yes exits 0"
assert_contains "$RUN_OUT" "卸载完成" "uninstall prints a Chinese summary"
assert_file_exists "$ROOT_DIR/data/storage/keep.txt" "uninstall --yes keeps data/"
assert_file_exists "$ROOT_DIR/data/secrets/pat.txt" "uninstall --yes keeps data secrets"
assert_file_absent "$ROOT_DIR/app" "uninstall removes app/"
assert_file_absent "$ROOT_DIR/connector.sh" "uninstall removes the instance control entry"
assert_file_absent "$ROOT_DIR/connector-ca-trust.sh" "uninstall removes the CA trust helper"
assert_file_absent "$ROOT_DIR/install.env" "uninstall removes install.env"
assert_file_absent "$ROOT_DIR/install-info.txt" "uninstall removes install-info.txt"
assert_file_absent "$ROOT_DIR/logs" "uninstall removes logs/"
assert_file_absent "$ROOT_DIR/.run" "uninstall removes .run/"
assert_file_absent "$CLI" "uninstall removes the marker-owned global CLI"
assert_file_absent "$POINTER" "uninstall removes the current pointer that points to itself"

# (a2) uninstall while the connector is running stops the process first and keeps data.
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
run_entry "$ROOT_DIR" start --timeout 10
RUNNING_PID="$(head -n1 "$ROOT_DIR/.run/connector.pid" 2>/dev/null | tr -d '[:space:]')"
CASE_HOME="$DIR/home"; mkdir -p "$CASE_HOME"
TEST_HOME="$CASE_HOME" run_entry "$ROOT_DIR" uninstall --yes
assert_eq "0" "$RUN_RC" "uninstall while running exits 0"
if [ -n "$RUNNING_PID" ] && kill -0 "$RUNNING_PID" 2>/dev/null; then fail "uninstall stops the running connector" "pid $RUNNING_PID still alive"; else pass "uninstall stops the running connector"; fi
assert_file_absent "$ROOT_DIR/.run/connector.pid" "uninstall while running removes the pid file"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "uninstall while running keeps data/"

# (b) --purge-data --yes removes data and the empty install dir.
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
CASE_HOME="$DIR/home"; mkdir -p "$CASE_HOME"
TEST_HOME="$CASE_HOME" run_entry "$ROOT_DIR" uninstall --purge-data --yes
assert_eq "0" "$RUN_RC" "uninstall --purge-data --yes exits 0"
assert_file_absent "$ROOT_DIR/data" "uninstall --purge-data removes data/"
assert_file_absent "$ROOT_DIR" "uninstall --purge-data removes the now-empty install dir"
assert_contains "$RUN_OUT" "数据目录已删除" "uninstall --purge-data reports data removal"

# (c) non-interactive without --yes refuses and changes nothing.
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
CLI="$DIR/bin/feedstock-connector"; POINTER="$DIR/config/feedstock-connector/current"
run_entry "$ROOT_DIR" uninstall
assert_eq "2" "$RUN_RC" "non-interactive uninstall without --yes exits 2"
assert_contains "$RUN_ERR" "--yes" "non-interactive uninstall hint mentions --yes"
assert_file_exists "$ROOT_DIR/app" "refused uninstall leaves app/ intact"
assert_file_exists "$ROOT_DIR/connector.sh" "refused uninstall leaves the control entry intact"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "refused uninstall leaves data/ intact"
assert_file_exists "$CLI" "refused uninstall leaves the global CLI intact"

# (d) interactive default answer is no.
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
run_entry_pty $'n\n' "$ROOT_DIR" uninstall
assert_eq "0" "$RUN_RC" "interactive uninstall answered no exits 0"
assert_contains "$RUN_OUT" "已取消" "interactive no cancels"
assert_file_exists "$ROOT_DIR/connector.sh" "interactive no keeps the control entry"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "interactive no keeps data/"

# (e) interactive yes removes files; data prompt defaults to no on empty answer.
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
run_entry_pty $'y\n\n' "$ROOT_DIR" uninstall
assert_eq "0" "$RUN_RC" "interactive uninstall answered yes exits 0"
assert_contains "$RUN_OUT" "清除数据目录" "interactive uninstall asks whether to purge data"
assert_contains "$RUN_OUT" "清除数据目录？[y/N]（默认保留）" "interactive data prompt marks default retention"
assert_contains "$RUN_OUT" "卸载完成" "interactive yes completes uninstall"
assert_file_absent "$ROOT_DIR/app" "interactive yes removes app/"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "interactive default no keeps data/"

# (e2) interactive yes + yes to data prompt purges data without --purge-data.
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
run_entry_pty $'y\ny\n' "$ROOT_DIR" uninstall
assert_eq "0" "$RUN_RC" "interactive uninstall + purge data exits 0"
assert_contains "$RUN_OUT" "数据目录已删除" "interactive purge reports data removal"
assert_file_absent "$ROOT_DIR/data" "interactive purge removes data/"
assert_file_absent "$ROOT_DIR" "interactive purge removes the now-empty install dir"

# (f) interactive --purge-data still asks; default no keeps data.
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
run_entry_pty $'y\nn\n' "$ROOT_DIR" uninstall --purge-data
assert_eq "0" "$RUN_RC" "interactive --purge-data second answer no exits 0"
assert_contains "$RUN_OUT" "清除数据目录" "interactive --purge-data asks for data confirmation"
assert_file_absent "$ROOT_DIR/app" "interactive --purge-data (no) removes app/"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "interactive --purge-data (no) keeps data/"

DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
run_entry_pty $'y\ny\n' "$ROOT_DIR" uninstall --purge-data
assert_eq "0" "$RUN_RC" "interactive --purge-data second answer yes exits 0"
assert_file_absent "$ROOT_DIR/data" "interactive --purge-data (yes) removes data/"
assert_file_absent "$ROOT_DIR" "interactive --purge-data (yes) removes the install dir"

# (g) pointer points to another install: never delete the global CLI or the pointer.
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
CLI="$DIR/bin/feedstock-connector"
OTHER_DIR="$DIR/other-install"; mkdir -p "$OTHER_DIR"
CASE_HOME="$DIR/home"; mkdir -p "$CASE_HOME/.config/feedstock-connector"
POINTER="$CASE_HOME/.config/feedstock-connector/current"
printf '%s\n' "$OTHER_DIR" >"$POINTER"; chmod 0600 "$POINTER"
TEST_HOME="$CASE_HOME" run_entry "$ROOT_DIR" uninstall --yes -- "XDG_CONFIG_HOME=$CASE_HOME/.config"
assert_eq "0" "$RUN_RC" "uninstall with pointer->other exits 0"
assert_file_exists "$CLI" "uninstall keeps the global CLI when the pointer targets another install"
assert_file_exists "$POINTER" "uninstall keeps the pointer when it targets another install"
assert_eq "$OTHER_DIR" "$(cat "$POINTER")" "uninstall does not rewrite the other instance pointer"
assert_file_absent "$ROOT_DIR/app" "uninstall with pointer->other still removes this install's app/"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "uninstall with pointer->other keeps this install's data/"
assert_contains "$RUN_OUT$RUN_ERR" "其他安装" "uninstall explains why the CLI/pointer were kept"

# (g2) missing current pointer: conservatively keep the marker-owned CLI and do not remove files outside the install.
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
CLI="$DIR/bin/feedstock-connector"
CASE_HOME="$DIR/home"; mkdir -p "$CASE_HOME/.config/feedstock-connector"
POINTER="$CASE_HOME/.config/feedstock-connector/current"
rm -f "$POINTER"
TEST_HOME="$CASE_HOME" run_entry "$ROOT_DIR" uninstall --yes -- "XDG_CONFIG_HOME=$CASE_HOME/.config"
assert_eq "0" "$RUN_RC" "uninstall with a missing pointer exits 0"
assert_file_exists "$CLI" "uninstall keeps the global CLI when the current pointer is missing"
assert_file_absent "$POINTER" "uninstall with a missing pointer does not create a pointer"
assert_file_absent "$ROOT_DIR/app" "uninstall with a missing pointer still removes this install's app/"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "uninstall with a missing pointer keeps this install's data/"
assert_contains "$RUN_OUT$RUN_ERR" "指针缺失" "uninstall with a missing pointer explains why the CLI was kept"
assert_contains "$RUN_OUT$RUN_ERR" "保留全局 CLI" "uninstall with a missing pointer reports keeping the global CLI"
assert_contains "$RUN_OUT$RUN_ERR" "下一步" "uninstall with a missing pointer gives a next step"

# (h) a non-marker global CLI is never deleted, even when the pointer points at this install.
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
CLI="$DIR/bin/feedstock-connector"; write_global_cli "$CLI" 0
CASE_HOME="$DIR/home"; mkdir -p "$CASE_HOME/.config/feedstock-connector"
POINTER="$CASE_HOME/.config/feedstock-connector/current"
printf '%s\n' "$ROOT_DIR" >"$POINTER"; chmod 0600 "$POINTER"
TEST_HOME="$CASE_HOME" run_entry "$ROOT_DIR" uninstall --yes -- "XDG_CONFIG_HOME=$CASE_HOME/.config"
assert_eq "0" "$RUN_RC" "uninstall with unmanaged CLI exits 0"
assert_file_exists "$CLI" "uninstall keeps a global CLI without the project marker"
assert_file_absent "$POINTER" "uninstall removes the pointer pointing at itself"
assert_contains "$RUN_OUT$RUN_ERR" "保留" "uninstall reports keeping the unmanaged CLI"

# (i) missing GLOBAL_CLI_PATH: probe the per-user default location, marker-only.
if [ "$(id -u)" -eq 0 ] && [ -e /usr/local/bin/feedstock-connector ]; then
  pass "missing GLOBAL_CLI_PATH probe (skipped: root host has a real /usr/local/bin CLI)"
else
  DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
  CASE_HOME="$DIR/home"; mkdir -p "$CASE_HOME/.local/bin" "$CASE_HOME/.config/feedstock-connector"
  write_global_cli "$CASE_HOME/.local/bin/feedstock-connector" 1
  POINTER="$CASE_HOME/.config/feedstock-connector/current"
  printf '%s\n' "$ROOT_DIR" >"$POINTER"; chmod 0600 "$POINTER"
  # Drop GLOBAL_CLI_PATH from install.env to exercise default probing.
  grep -v '^GLOBAL_CLI_PATH=' "$ROOT_DIR/install.env" >"$ROOT_DIR/install.env.tmp" && mv "$ROOT_DIR/install.env.tmp" "$ROOT_DIR/install.env"
  TEST_HOME="$CASE_HOME" run_entry "$ROOT_DIR" uninstall --yes -- "XDG_CONFIG_HOME=$CASE_HOME/.config"
  assert_eq "0" "$RUN_RC" "uninstall without GLOBAL_CLI_PATH exits 0"
  assert_file_absent "$CASE_HOME/.local/bin/feedstock-connector" "missing GLOBAL_CLI_PATH probes and removes the marker-owned default CLI"
  assert_file_absent "$POINTER" "uninstall without GLOBAL_CLI_PATH removes the self pointer"

  DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
  CASE_HOME="$DIR/home"; mkdir -p "$CASE_HOME/.local/bin" "$CASE_HOME/.config/feedstock-connector"
  write_global_cli "$CASE_HOME/.local/bin/feedstock-connector" 0
  POINTER="$CASE_HOME/.config/feedstock-connector/current"
  printf '%s\n' "$ROOT_DIR" >"$POINTER"; chmod 0600 "$POINTER"
  grep -v '^GLOBAL_CLI_PATH=' "$ROOT_DIR/install.env" >"$ROOT_DIR/install.env.tmp" && mv "$ROOT_DIR/install.env.tmp" "$ROOT_DIR/install.env"
  TEST_HOME="$CASE_HOME" run_entry "$ROOT_DIR" uninstall --yes -- "XDG_CONFIG_HOME=$CASE_HOME/.config"
  assert_eq "0" "$RUN_RC" "uninstall without GLOBAL_CLI_PATH (unmanaged default) exits 0"
  assert_file_exists "$CASE_HOME/.local/bin/feedstock-connector" "default probe keeps a non-marker CLI"
fi

# (j) --purge-data refuses to delete a data dir outside the install dir, before changing anything.
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
OUTSIDE_DATA="$DIR/outside-data"; mkdir -p "$OUTSIDE_DATA"; printf 'outside\n' >"$OUTSIDE_DATA/keep.txt"
sed -i.bak "s#^DATA_DIR=.*#DATA_DIR=$OUTSIDE_DATA#" "$ROOT_DIR/install.env"; rm -f "$ROOT_DIR/install.env.bak"
run_entry "$ROOT_DIR" uninstall --purge-data --yes
assert_eq "2" "$RUN_RC" "uninstall --purge-data with external data dir exits 2"
assert_contains "$RUN_ERR" "安装目录" "external data dir refusal explains the path guard"
assert_file_exists "$OUTSIDE_DATA/keep.txt" "external data dir is not deleted"
assert_file_exists "$ROOT_DIR/app" "refused purge leaves install files intact"
assert_file_exists "$ROOT_DIR/connector.sh" "refused purge leaves the control entry intact"

# (k) uninstall removes old skills dirs and connector.env/install-info.txt if present.
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
mkdir -p "$ROOT_DIR/skills/feedstock-data-governance"; printf 'old skill\n' >"$ROOT_DIR/skills/feedstock-data-governance/SKILL.md"
printf 'COMPOSE_PROJECT_NAME=x\n' >"$ROOT_DIR/connector.env"
CASE_HOME="$DIR/home"; mkdir -p "$CASE_HOME"
TEST_HOME="$CASE_HOME" run_entry "$ROOT_DIR" uninstall --yes
assert_file_absent "$ROOT_DIR/skills" "uninstall removes an old <install-dir>/skills directory"
assert_file_absent "$ROOT_DIR/connector.env" "uninstall removes connector.env"
assert_file_absent "$ROOT_DIR/install-info.txt" "uninstall removes install-info.txt"
assert_not_contains "$RUN_OUT$RUN_ERR" "fspat_" "uninstall never prints secrets"

# (l) a symlinked app/ pointing outside the install dir is unlinked, never followed.
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
OUTSIDE_APP="$DIR/outside-app"; mkdir -p "$OUTSIDE_APP"; printf 'precious\n' >"$OUTSIDE_APP/precious.txt"
rm -rf "$ROOT_DIR/app"; ln -s "$OUTSIDE_APP" "$ROOT_DIR/app"
CASE_HOME="$DIR/home"; mkdir -p "$CASE_HOME"
TEST_HOME="$CASE_HOME" run_entry "$ROOT_DIR" uninstall --yes
assert_eq "0" "$RUN_RC" "uninstall with symlinked app/ exits 0"
assert_file_exists "$OUTSIDE_APP/precious.txt" "uninstall never deletes outside a symlinked app/"
assert_file_absent "$ROOT_DIR/app" "uninstall unlinks a symlinked app/"

# ===========================================================================
# 7. Container status/info/start/stop/restart/logs/setup/ingest/uninstall
# ===========================================================================
DIR="$(new_case_dir)"
ROOT_DIR="$(make_container_install "$DIR")"
STATE="$DIR/docker-state"
export FAKE_DOCKER_STATE="$STATE"
export FAKE_DOCKER_LOG="$DIR/docker.log"
export FAKE_DOCKER_STDIN="$DIR/docker-stdin.txt"
export PATH="$DIR/bin:$PATH"
: >"$FAKE_DOCKER_LOG"

run_entry "$ROOT_DIR" status --json
assert_eq "0" "$RUN_RC" "container status --json exits 0"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/container-status.json"
assert_valid_json "$TMP_ROOT/container-status.json" "container status --json produces valid JSON"
assert_eq "install_kind,install_dir,config_path,pat_file,center_url,process_state,online,control_entry" "$(json_keys "$TMP_ROOT/container-status.json")" "container status --json exposes the fixed 8 fields"
assert_eq "container" "$(json_field "$TMP_ROOT/container-status.json" install_kind)" "container status install_kind"
assert_eq "$ROOT_DIR/data/connector.json" "$(json_field "$TMP_ROOT/container-status.json" config_path)" "container status config_path is the host data path"
assert_eq "$ROOT_DIR/data/secrets/pat.txt" "$(json_field "$TMP_ROOT/container-status.json" pat_file)" "container status pat_file is the host data path"
assert_eq "running" "$(json_field "$TMP_ROOT/container-status.json" process_state)" "container status reports running from docker state"
assert_eq "unknown" "$(json_field "$TMP_ROOT/container-status.json" online)" "container status online unknown in the docker stub"
DOCKER_LOG="$(cat "$FAKE_DOCKER_LOG")"
assert_contains "$DOCKER_LOG" "--entrypoint node" "container status runs the instance helper directly in the image"
assert_contains "$DOCKER_LOG" "/app/dist/instance.js status" "container status invokes instance.js status"
assert_contains "$DOCKER_LOG" "--data-dir /data" "container status reads data from /data"
assert_contains "$DOCKER_LOG" "--install-kind container" "container status passes the container install kind"
assert_contains "$DOCKER_LOG" "--process-state running" "container status passes the detected container state"
assert_contains "$DOCKER_LOG" "-v $ROOT_DIR/data:/data:ro" "container status mounts data read-only"
assert_contains "$DOCKER_LOG" "--pull=never" "container status never pulls images"
assert_contains "$DOCKER_LOG" "--network host" "container status uses host networking to reach the center"
assert_not_contains "$DOCKER_LOG$RUN_OUT" "fspat_control_entry_secret_pat_0123456789" "container status does not expose the PAT"

: >"$FAKE_DOCKER_LOG"
printf 'stopped\n' >"$STATE/container.state"
run_entry "$ROOT_DIR" status --json
printf '%s' "$RUN_OUT" >"$TMP_ROOT/container-stopped.json"
assert_eq "stopped" "$(json_field "$TMP_ROOT/container-stopped.json" process_state)" "container status reports stopped when the container is stopped"

: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" info --json
assert_eq "0" "$RUN_RC" "container info --json exits 0"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/container-info.json"
assert_eq "install_format,install_kind,install_dir,config_path,pat_file,center_url,control_entry,source_version,mcp_url" "$(json_keys "$TMP_ROOT/container-info.json")" "container info --json exposes installation metadata"
assert_eq "container" "$(json_field "$TMP_ROOT/container-info.json" install_kind)" "container info install_kind"
assert_eq "1.2.3" "$(json_field "$TMP_ROOT/container-info.json" source_version)" "container info source_version"
assert_eq "http://127.0.0.1:19444/mcp" "$(json_field "$TMP_ROOT/container-info.json" mcp_url)" "container info --json mcp_url defaults to listen_port + 1"
assert_eq "" "$(cat "$FAKE_DOCKER_LOG")" "container info reads install files without starting a container"

run_entry "$ROOT_DIR" info
assert_eq "0" "$RUN_RC" "container human info exits 0"
assert_contains "$RUN_OUT" "MCP 地址" "container human info shows the MCP address"
assert_contains "$RUN_OUT" "（仅本机 HTTP 回环；无需 CA）" "container human info describes the loopback MCP endpoint"
assert_eq "" "$(cat "$FAKE_DOCKER_LOG")" "container human info reads install files without starting a container"

# start/stop/restart/logs
: >"$FAKE_DOCKER_LOG"
printf 'stopped\n' >"$STATE/container.state"
run_entry "$ROOT_DIR" start --timeout 10
assert_eq "0" "$RUN_RC" "container start exits 0"
assert_contains "$RUN_OUT$RUN_ERR" "已启动" "container start reports success"
assert_eq "running" "$(cat "$STATE/container.state")" "container start brings the container up"
assert_contains "$(cat "$FAKE_DOCKER_LOG")" "compose -p test-project" "container start uses the recorded compose project"
assert_contains "$(cat "$FAKE_DOCKER_LOG")" "up -d" "container start maps to compose up -d"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "container start preserves data/"

: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" restart --timeout 10
assert_eq "0" "$RUN_RC" "container restart exits 0"
assert_contains "$(cat "$FAKE_DOCKER_LOG")" "down --remove-orphans" "container restart stops with compose down"
assert_not_contains "$(cat "$FAKE_DOCKER_LOG")" "--volumes" "container restart never passes --volumes"
assert_contains "$(cat "$FAKE_DOCKER_LOG")" "up -d" "container restart starts again with compose up -d"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "container restart preserves data/"

: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" logs --lines 7
assert_eq "0" "$RUN_RC" "container logs exits 0"
assert_contains "$RUN_OUT" "fake container log line" "container logs prints compose logs"
assert_contains "$(cat "$FAKE_DOCKER_LOG")" "logs --no-color --tail 7 connector" "container logs passes --lines to compose"
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" logs --lines 5 -f
assert_eq "0" "$RUN_RC" "container logs -f exits 0 (stub)"
assert_contains "$(cat "$FAKE_DOCKER_LOG")" "-f connector" "container logs forwards -f"
run_entry "$ROOT_DIR" logs --lines bad
assert_eq "2" "$RUN_RC" "container logs rejects a non-numeric --lines"

: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" stop
assert_eq "0" "$RUN_RC" "container stop exits 0"
assert_contains "$RUN_OUT$RUN_ERR" "已停止" "container stop reports success"
assert_contains "$(cat "$FAKE_DOCKER_LOG")" "down --remove-orphans" "container stop maps to compose down"
assert_not_contains "$(cat "$FAKE_DOCKER_LOG")" "--volumes" "container stop never passes --volumes"
assert_eq "stopped" "$(cat "$STATE/container.state")" "container stop stops the container"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "container stop preserves data/"

# setup (container)
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" setup --help
assert_eq "0" "$RUN_RC" "container setup --help exits 0"
assert_contains "$RUN_OUT" "STUB_SETUP_HELP" "container setup --help delegates to the setup help in the image"

: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" setup --install-dir /tmp/elsewhere
assert_eq "2" "$RUN_RC" "container setup rejects managed --install-dir"
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" setup --non-interactive --username alice --ca-fingerprint abc
assert_eq "0" "$RUN_RC" "container setup --non-interactive exits 0"
DOCKER_LOG="$(cat "$FAKE_DOCKER_LOG")"
assert_contains "$DOCKER_LOG" "setup --install-dir /data --listen-port 19443 --non-interactive --username alice --ca-fingerprint abc" "container setup runs one-shot setup with fixed /data and port"
assert_contains "$DOCKER_LOG" "run --rm --pull=never --network host" "container setup runs a non-pulling one-shot container"
assert_contains "$DOCKER_LOG" "down --remove-orphans" "container setup stops the service first"
assert_contains "$DOCKER_LOG" "up -d" "container setup starts the service afterwards"
assert_contains "$RUN_OUT$RUN_ERR" "已重新配置并重启" "container setup reports restart"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "container setup preserves data/"

: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" setup
assert_eq "2" "$RUN_RC" "container interactive setup without TTY exits 2"
assert_contains "$RUN_ERR" "--non-interactive" "container interactive setup hint"
if printf '%s' "$(cat "$FAKE_DOCKER_LOG")" | grep -qF "run --rm"; then fail "rejected interactive setup does not start a container" "docker run was invoked"; else pass "rejected interactive setup does not start a container"; fi

: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" setup --non-interactive --install-system-ca --username alice
assert_eq "0" "$RUN_RC" "container setup maps --install-system-ca to host trust handling"
assert_not_contains "$(cat "$FAKE_DOCKER_LOG")" "--install-system-ca" "container setup does not forward --install-system-ca into the container"
assert_contains "$(cat "$FAKE_DOCKER_LOG")" "--no-install-system-ca" "container setup tells the container setup not to prompt/install system trust"
assert_contains "$RUN_ERR" "系统信任" "container setup reports host system trust status"
assert_not_contains "$RUN_OUT$RUN_ERR" "容器内不支持安装系统信任" "container setup no longer claims trust is unsupported in container mode"

# ingest (container)
REQUEST_FILE="$DIR/request.json"
printf '{"schema_version":"1","from":"container"}\n' >"$REQUEST_FILE"
: >"$FAKE_DOCKER_LOG"
rm -f "$FAKE_DOCKER_STDIN"
run_entry "$ROOT_DIR" ingest --request "$REQUEST_FILE"
assert_eq "0" "$RUN_RC" "container ingest exits 0"
assert_contains "$RUN_OUT" '"status":"created"' "container ingest prints the CLI result JSON"
DOCKER_LOG="$(cat "$FAKE_DOCKER_LOG")"
assert_contains "$DOCKER_LOG" "run --rm -i --pull=never --network host" "container ingest runs an interactive one-shot container"
assert_contains "$DOCKER_LOG" "-v $ROOT_DIR/data:/data" "container ingest mounts data writable"
assert_contains "$DOCKER_LOG" "ingest --config /data/connector.json --request - --pat-file /data/secrets/pat.txt" "container ingest uses fixed /data paths and default PAT file"
assert_not_contains "$DOCKER_LOG" "--direct" "container ingest without extra host mounts stays on the serve local API path"
assert_eq '{"schema_version":"1","from":"container"}' "$(cat "$FAKE_DOCKER_STDIN" 2>/dev/null)" "container ingest pipes the request file to stdin"

: >"$FAKE_DOCKER_LOG"
rm -f "$FAKE_DOCKER_STDIN"
printf '{"from":"stdin"}' >"$DIR/stdin-container.txt"
RUN_STDIN="$DIR/stdin-container.txt" run_entry "$ROOT_DIR" ingest --request -
assert_eq "0" "$RUN_RC" "container ingest --request - exits 0"
assert_eq '{"from":"stdin"}' "$(cat "$FAKE_DOCKER_STDIN" 2>/dev/null)" "container ingest --request - passes stdin through"

: >"$FAKE_DOCKER_LOG"
CUSTOM_PAT="$DIR/custom-pat.txt"
printf 'fspat_custom_pat_0123456789\n' >"$CUSTOM_PAT"
run_entry "$ROOT_DIR" ingest --request "$REQUEST_FILE" --pat-file "$CUSTOM_PAT"
assert_eq "0" "$RUN_RC" "container ingest with an external --pat-file exits 0"
DOCKER_LOG="$(cat "$FAKE_DOCKER_LOG")"
assert_contains "$DOCKER_LOG" "-v $CUSTOM_PAT:/run/feedstock-pat:ro" "external PAT file is mounted read-only"
assert_contains "$DOCKER_LOG" "--pat-file /run/feedstock-pat" "external PAT file is passed via the mount path"

: >"$FAKE_DOCKER_LOG"
HOST_PAT="$ROOT_DIR/data/secrets/other-pat.txt"
printf 'fspat_other_pat_0123456789\n' >"$HOST_PAT"
run_entry "$ROOT_DIR" ingest --request "$REQUEST_FILE" --pat-file "$HOST_PAT"
assert_eq "0" "$RUN_RC" "container ingest with a data-dir --pat-file exits 0"
DOCKER_LOG="$(cat "$FAKE_DOCKER_LOG")"
assert_contains "$DOCKER_LOG" "--pat-file /data/secrets/other-pat.txt" "a PAT file under data/ is mapped to /data"
assert_not_contains "$DOCKER_LOG" "/run/feedstock-pat" "a data-dir PAT file is not mounted separately"

: >"$FAKE_DOCKER_LOG"
rm -f "$ROOT_DIR/data/secrets/pat.txt"
run_entry "$ROOT_DIR" ingest --request "$REQUEST_FILE"
assert_eq "2" "$RUN_RC" "container ingest with a missing default PAT exits 2"
assert_contains "$RUN_ERR" "setup" "missing default PAT points at setup"
assert_eq "" "$(cat "$FAKE_DOCKER_LOG")" "missing PAT never launches a container"

# 本节沿用 container-install 风格断言别名：assert_*2 label expected/actual。
assert_eq2() { assert_eq "$2" "$3" "$1"; }
assert_contains2() { assert_contains "$2" "$3" "$1"; }
assert_not_contains2() { assert_not_contains "$2" "$3" "$1"; }

# 以下用例需要默认 PAT 文件（前面的 missing PAT 用例已删除它）。
printf 'fspat_control_entry_secret_pat_0123456789\n' >"$ROOT_DIR/data/secrets/pat.txt"
chmod 0600 "$ROOT_DIR/data/secrets/pat.txt"

make_ingest_request() { # out_file "path::local" ...
  python3 - "$@" <<'PY'
import json, sys
out = sys.argv[1]
files = []
for i, spec in enumerate(sys.argv[2:]):
    rel, lp = spec.split("::", 1)
    files.append({
        "path": rel,
        "local_disk_path": lp,
        "summary": f"fixture-{i}",
        "content_hash": ("%064x" % (i + 1)),
        "classification": "L1",
    })
req = {
    "schema_version": "1",
    "project": {"name": "control-ingest-tmp", "summary": "control ingest tmp", "tags": ["test"]},
    "files": files,
}
with open(out, "w", encoding="utf-8") as f:
    json.dump(req, f, ensure_ascii=False)
PY
}

# 校验：改写请求保留非路径字段；/data 路径保持原样；宿主路径指向任务临时文件且复制内容与源一致。
assert_host_ingest_rewrite() { # label original_request rewritten_file snapshot_dir cwd
  local label="$1" orig="$2" rewritten="$3" snapshot="$4" cwd="$5" out=""
  out="$(python3 - "$orig" "$rewritten" "$snapshot" "$cwd" <<'PY'
import json, os, sys
orig_path, rewritten_path, snapshot, cwd = sys.argv[1:5]
with open(orig_path, encoding="utf-8") as f:
    orig = json.load(f)
with open(rewritten_path, encoding="utf-8") as f:
    rew = json.load(f)
errors = []
if list(orig.keys()) != list(rew.keys()):
    errors.append("top-level keys changed")
for k in orig:
    if k == "files":
        continue
    if orig[k] != rew.get(k):
        errors.append(f"top-level field {k} changed")
of, rf = orig.get("files", []), rew.get("files", [])
if len(of) != len(rf):
    errors.append("file count changed")
for i, (a, b) in enumerate(zip(of, rf)):
    if list(a.keys()) != list(b.keys()):
        errors.append(f"files[{i}] keys changed")
        continue
    for k in a:
        if k == "local_disk_path":
            continue
        if a[k] != b.get(k):
            errors.append(f"files[{i}].{k} changed")
    src, dst = a.get("local_disk_path"), b.get("local_disk_path")
    if not isinstance(src, str):
        continue
    if src == "/data" or src.startswith("/data/"):
        if dst != src:
            errors.append(f"files[{i}] /data path changed: {src} -> {dst}")
        continue
    if not (isinstance(dst, str) and dst.startswith("/data/.ingest-tmp/")):
        errors.append(f"files[{i}] host path not rewritten: {src} -> {dst}")
        continue
    rel = dst[len("/data/.ingest-tmp/"):]
    task, _, name = rel.partition("/")
    if not task.startswith("task.") or not name or "/" in name:
        errors.append(f"files[{i}] unexpected temp path: {dst}")
        continue
    snap_file = os.path.join(snapshot, task, name)
    if not os.path.isfile(snap_file):
        errors.append(f"files[{i}] copied file missing: {name}")
        continue
    src_path = src if os.path.isabs(src) else os.path.join(cwd, src)
    try:
        expected = open(os.path.realpath(src_path), "rb").read()
    except OSError as exc:
        errors.append(f"files[{i}] cannot read source {src}: {exc}")
        continue
    if open(snap_file, "rb").read() != expected:
        errors.append(f"files[{i}] copied content mismatch for {src}")
if errors:
    print("\n".join(errors))
    sys.exit(1)
PY
  )"
  if [ $? -eq 0 ]; then pass "$label"; else fail "$label" "$out"; fi
}

HOST_SRC="$DIR/host-src"
mkdir -p "$HOST_SRC/sub"
FILE_A="$HOST_SRC/a.md"
FILE_SUB="$HOST_SRC/sub/a.md"
FILE_SPACE="$HOST_SRC/b with space.md"
DATA_FILE="$ROOT_DIR/data/fixture/local.md"
mkdir -p "$(dirname "$DATA_FILE")"
printf 'alpha\n' >"$FILE_A"
printf 'sub-alpha\n' >"$FILE_SUB"
printf 'beta\n' >"$FILE_SPACE"
printf 'local data\n' >"$DATA_FILE"
chmod 0644 "$FILE_A" "$FILE_SUB" "$FILE_SPACE" "$DATA_FILE"

# 容器 ingest：宿主绝对/相对路径与重复路径复制到 .ingest-tmp 并改写请求，不挂载宿主源文件。
REQ_HOST="$DIR/req-host.json"
make_ingest_request "$REQ_HOST" \
  "a.md::$FILE_A" \
  "a-dup.md::$FILE_A" \
  "sub/a.md::sub/a.md" \
  "b.md::$FILE_SPACE" \
  "data-local.md::$DATA_FILE" \
  "hello.txt::/data/fixture/hello.txt"
REQ_HOST_SHA="$(sha256sum "$REQ_HOST" | awk '{print $1}')"
: >"$FAKE_DOCKER_LOG"
rm -f "$FAKE_DOCKER_STDIN"
rm -rf "$STATE/ingest-snapshot"
RUN_CWD="$HOST_SRC" run_entry "$ROOT_DIR" ingest --request "$REQ_HOST"
assert_eq2 "container host-path ingest exits 0" "0" "$RUN_RC"
assert_contains2 "container host-path ingest prints the CLI result JSON" "$RUN_OUT" '"status":"created"'
assert_eq2 "用户原始请求文件未被修改" "$REQ_HOST_SHA" "$(sha256sum "$REQ_HOST" | awk '{print $1}')"
DOCKER_LOG="$(cat "$FAKE_DOCKER_LOG")"
INGEST_LINE="$(grep -F 'ingest --config /data/connector.json' "$FAKE_DOCKER_LOG" | tail -n1 || true)"
assert_contains2 "host-path ingest uses fixed /data config and stdin" "$INGEST_LINE" "ingest --config /data/connector.json --request - --pat-file /data/secrets/pat.txt"
assert_contains2 "host-path ingest mounts data writable" "$INGEST_LINE" "-v $ROOT_DIR/data:/data"
assert_not_contains2 "host-path ingest never uses --direct" "$INGEST_LINE" "--direct"
assert_not_contains2 "host-path ingest does not mount host source files" "$INGEST_LINE" "$HOST_SRC"
assert_not_contains2 "host-path ingest does not mount data-dir host file at its host path" "$INGEST_LINE" "-v $DATA_FILE"
assert_eq2 "host-path ingest only mounts the data directory" "1" "$(count_occurrences "$INGEST_LINE" " -v ")"
assert_not_contains2 "host-path ingest has no read-only source mounts" "$INGEST_LINE" ":ro"
assert_contains2 "request parse helper runs in the image with node" "$DOCKER_LOG" "FEEDSTOCK_INGEST_PARSE_V1"
assert_contains2 "request rewrite helper runs in the image with node" "$DOCKER_LOG" "FEEDSTOCK_INGEST_REWRITE_V1"
REWRITE_LINE="$(grep -F 'FEEDSTOCK_INGEST_REWRITE_V1' "$FAKE_DOCKER_LOG" | tail -n1 || true)"
assert_not_contains2 "request rewrite helper mounts no host data" "$REWRITE_LINE" " -v "
assert_not_contains2 "request rewrite helper uses no network" "$REWRITE_LINE" "--network host"
assert_not_contains2 "rewritten request no longer contains host paths" "$(cat "$FAKE_DOCKER_STDIN")" "$HOST_SRC"

SNAP="$STATE/ingest-snapshot"
assert_file_exists "$SNAP" "task temp directory exists during ingest"
TASK_DIR="$(find "$SNAP" -mindepth 1 -maxdepth 1 -type d -name 'task.*' 2>/dev/null | head -n1)"
if [ -n "$TASK_DIR" ]; then pass "task temp directory is <data>/.ingest-tmp/task.*"; else fail "task temp directory is <data>/.ingest-tmp/task.*" "missing task dir"; fi
assert_eq2 "task temp directory mode is 0700" "700" "$(stat -c '%a' "$TASK_DIR" 2>/dev/null || true)"
assert_file_exists "$TASK_DIR/.owner-pid" "task temp directory records its owner pid"
assert_eq2 "duplicate host paths are copied once (4 unique host files)" "4" "$(find "$TASK_DIR" -mindepth 1 -maxdepth 1 -type f ! -name '.owner-pid' 2>/dev/null | wc -l | tr -d ' ')"
while IFS= read -r copied; do
  assert_eq2 "copied file mode is 0600: $(basename "$copied")" "600" "$(stat -c '%a' "$copied" 2>/dev/null || true)"
done < <(find "$TASK_DIR" -mindepth 1 -maxdepth 1 -type f ! -name '.owner-pid' 2>/dev/null)
assert_host_ingest_rewrite "rewritten request keeps fields, rewrites host paths and copies matching content" "$REQ_HOST" "$FAKE_DOCKER_STDIN" "$SNAP" "$HOST_SRC"
assert_eq2 "task temp directory is cleaned after success" "" "$(find "$ROOT_DIR/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"
assert_file_absent "$ROOT_DIR/data/storage/locks" "container ingest creates no storage/locks directory"
assert_no_secrets "container host-path ingest output" "$RUN_OUT$RUN_ERR"

# 容器 ingest --request -：stdin 请求同样复制并改写相对/绝对宿主路径，/data 路径保持原样。
REQ_STDIN_HOST="$DIR/req-stdin-host.json"
make_ingest_request "$REQ_STDIN_HOST" \
  "rel.md::sub/a.md" \
  "a.md::$FILE_A" \
  "hello.txt::/data/fixture/hello.txt"
: >"$FAKE_DOCKER_LOG"
rm -f "$FAKE_DOCKER_STDIN"
rm -rf "$STATE/ingest-snapshot"
RUN_CWD="$HOST_SRC" RUN_STDIN="$REQ_STDIN_HOST" run_entry "$ROOT_DIR" ingest --request -
assert_eq2 "container stdin host-path ingest exits 0" "0" "$RUN_RC"
assert_contains2 "container stdin host-path ingest prints the CLI result JSON" "$RUN_OUT" '"status":"created"'
assert_host_ingest_rewrite "stdin request rewrites relative/absolute host paths and keeps /data" "$REQ_STDIN_HOST" "$FAKE_DOCKER_STDIN" "$STATE/ingest-snapshot" "$HOST_SRC"
assert_eq2 "stdin host-path task temp directory is cleaned after success" "" "$(find "$ROOT_DIR/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"

# 仅 /data 路径：解析校验但不复制、不改写，请求原样经 stdin 传入。
REQ_DATA_ONLY="$DIR/req-data-only.json"
make_ingest_request "$REQ_DATA_ONLY" "hello.txt::/data/fixture/hello.txt"
: >"$FAKE_DOCKER_LOG"
rm -f "$FAKE_DOCKER_STDIN"
run_entry "$ROOT_DIR" ingest --request "$REQ_DATA_ONLY"
assert_eq2 "container /data-only ingest exits 0" "0" "$RUN_RC"
assert_not_contains2 "container /data-only ingest runs no rewrite helper" "$(cat "$FAKE_DOCKER_LOG")" "FEEDSTOCK_INGEST_REWRITE_V1"
assert_eq2 "container /data-only ingest passes the request through unchanged" "$(sha256sum "$REQ_DATA_ONLY" | awk '{print $1}')" "$(sha256sum "$FAKE_DOCKER_STDIN" | awk '{print $1}')"
assert_eq2 "container /data-only ingest leaves no task temp directory" "" "$(find "$ROOT_DIR/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"

# 错误路径：缺失源文件/目录/非法 JSON 在启动 ingest 容器前报错，不遗留任务目录。
REQ_MISSING_SRC="$DIR/req-missing-src.json"
make_ingest_request "$REQ_MISSING_SRC" "missing.md::$HOST_SRC/missing.md"
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" ingest --request "$REQ_MISSING_SRC"
assert_eq2 "container ingest with a missing source fails with exit 1" "1" "$RUN_RC"
assert_contains2 "missing source error is Chinese" "$RUN_ERR" "不存在"
assert_contains2 "missing source error gives next step" "$RUN_ERR" "下一步"
assert_not_contains2 "missing source never starts the ingest container" "$(cat "$FAKE_DOCKER_LOG")" "ingest --config /data/connector.json"
assert_eq2 "missing source leaves no task temp directory" "" "$(find "$ROOT_DIR/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"

REQ_DIR_SRC="$DIR/req-dir-src.json"
make_ingest_request "$REQ_DIR_SRC" "dir::$HOST_SRC"
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" ingest --request "$REQ_DIR_SRC"
assert_eq2 "container ingest with a directory fails with exit 2" "2" "$RUN_RC"
assert_contains2 "directory source error is Chinese" "$RUN_ERR" "目录"
assert_contains2 "directory source error gives next step" "$RUN_ERR" "下一步"
assert_not_contains2 "directory source never starts the ingest container" "$(cat "$FAKE_DOCKER_LOG")" "ingest --config /data/connector.json"

REQ_BAD_JSON="$DIR/req-bad-json.json"
printf '{"files":[{"local_disk_path":"%s","summary":"fspat_control_entry_leak_secret"}\n' "$FILE_A" >"$REQ_BAD_JSON"
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" ingest --request "$REQ_BAD_JSON"
assert_eq2 "container ingest with invalid JSON fails with exit 2" "2" "$RUN_RC"
assert_contains2 "invalid JSON error is Chinese" "$RUN_ERR" "JSON 无效"
assert_contains2 "invalid JSON error gives next step" "$RUN_ERR" "下一步"
assert_not_contains2 "invalid JSON never starts the ingest container" "$(cat "$FAKE_DOCKER_LOG")" "ingest --config /data/connector.json"
assert_not_contains2 "invalid JSON error does not leak request content" "$RUN_ERR" "fspat_control_entry_leak_secret"
assert_eq2 "invalid JSON leaves no task temp directory" "" "$(find "$ROOT_DIR/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"

# 陈旧 .ingest-tmp 清理：start/setup 清理老任务目录，保留存活进程持有/尚未超时的任务目录。
INGEST_TMP_ROOT="$ROOT_DIR/data/.ingest-tmp"
mkdir -p "$INGEST_TMP_ROOT/task.old" "$INGEST_TMP_ROOT/task.live" "$INGEST_TMP_ROOT/task.recent" "$INGEST_TMP_ROOT/task.nopid"
printf '999999\n' >"$INGEST_TMP_ROOT/task.old/.owner-pid"
printf '%s\n' "$$" >"$INGEST_TMP_ROOT/task.live/.owner-pid"
printf '999999\n' >"$INGEST_TMP_ROOT/task.recent/.owner-pid"
printf 'old\n' >"$INGEST_TMP_ROOT/task.old/file.bin"
printf 'live\n' >"$INGEST_TMP_ROOT/task.live/file.bin"
printf 'recent\n' >"$INGEST_TMP_ROOT/task.recent/file.bin"
printf 'nopid\n' >"$INGEST_TMP_ROOT/task.nopid/file.bin"
touch -d '2 hours ago' "$INGEST_TMP_ROOT/task.old" "$INGEST_TMP_ROOT/task.live" "$INGEST_TMP_ROOT/task.nopid"
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" start --timeout 10
assert_eq2 "container start with stale .ingest-tmp exits 0" "0" "$RUN_RC"
assert_file_absent "$INGEST_TMP_ROOT/task.old" "start removes an old task directory whose owner pid is gone"
assert_file_absent "$INGEST_TMP_ROOT/task.nopid" "start removes an old task directory without an owner pid marker"
assert_file_exists "$INGEST_TMP_ROOT/task.live" "start keeps an old task directory whose owner pid is still alive"
assert_file_exists "$INGEST_TMP_ROOT/task.recent" "start keeps a recent task directory even when its owner pid is gone"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "stale task cleanup preserves other data files"

mkdir -p "$INGEST_TMP_ROOT/task.old2"
printf '999999\n' >"$INGEST_TMP_ROOT/task.old2/.owner-pid"
printf 'old2\n' >"$INGEST_TMP_ROOT/task.old2/file.bin"
touch -d '2 hours ago' "$INGEST_TMP_ROOT/task.old2"
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" setup --non-interactive --username alice
assert_eq2 "container setup with stale .ingest-tmp exits 0" "0" "$RUN_RC"
assert_file_absent "$INGEST_TMP_ROOT/task.old2" "setup removes an old abandoned task directory"
assert_file_exists "$INGEST_TMP_ROOT/task.live" "setup keeps a task directory whose owner pid is still alive"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "setup stale task cleanup preserves other data files"
# 清掉本用例保留的目录，避免影响后续“任务目录已清理”断言（这是测试夹具清理，不是被测行为）。
rm -rf "$INGEST_TMP_ROOT/task.live" "$INGEST_TMP_ROOT/task.recent"

# root 安装：任务目录与复制文件 chown 给容器 UID（CONNECTOR_UID），权限 0700/0600。
CHOWN_CASE="$DIR/chown-case"
CHOWN_ROOT="$(make_container_install "$CHOWN_CASE")"
sed -i 's/^HOST_UID=.*/HOST_UID=0/; s/^HOST_GID=.*/HOST_GID=0/; s/^CONNECTOR_UID=.*/CONNECTOR_UID=10001/' "$CHOWN_ROOT/install.env"
sed -i 's/^HOST_GID=.*/HOST_GID=0/; s/^CONNECTOR_UID=.*/CONNECTOR_UID=10001/' "$CHOWN_ROOT/connector.env"
CHOWN_BIN="$CHOWN_CASE/chown-bin"
mkdir -p "$CHOWN_BIN"
CHOWN_LOG="$CHOWN_CASE/chown.log"
cat >"$CHOWN_BIN/chown" <<'FAKE_CHOWN'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "${CHOWN_LOG:?}"
exit 0
FAKE_CHOWN
chmod 0755 "$CHOWN_BIN/chown"
REQ_CHOWN="$DIR/req-chown.json"
make_ingest_request "$REQ_CHOWN" "a.md::$FILE_A"
: >"$FAKE_DOCKER_LOG"
rm -f "$FAKE_DOCKER_STDIN"
rm -rf "$STATE/ingest-snapshot"
PATH="$CHOWN_BIN:$PATH" RUN_CWD="$HOST_SRC" run_entry "$CHOWN_ROOT" ingest --request "$REQ_CHOWN" -- CHOWN_LOG="$CHOWN_LOG"
assert_eq2 "root-install container ingest exits 0" "0" "$RUN_RC"
CHOWN_TEXT="$(cat "$CHOWN_LOG" 2>/dev/null || true)"
assert_contains2 "root install chowns the .ingest-tmp root to the container uid" "$CHOWN_TEXT" "10001:0 -- $CHOWN_ROOT/data/.ingest-tmp"
assert_contains2 "root install chowns the task directory to the container uid" "$CHOWN_TEXT" "10001:0 -- $CHOWN_ROOT/data/.ingest-tmp/task."
assert_contains2 "root install chowns copied files to the container uid" "$CHOWN_TEXT" "10001:0 -- $CHOWN_ROOT/data/.ingest-tmp/task."
assert_contains2 "root install chowns the copied source file" "$CHOWN_TEXT" "/0001-a.md"
assert_contains2 "root install chowns the owner pid marker" "$CHOWN_TEXT" ".owner-pid"
assert_eq2 "root install .ingest-tmp is 0700" "700" "$(stat -c '%a' "$CHOWN_ROOT/data/.ingest-tmp" 2>/dev/null || true)"
CHOWN_TASK="$(find "$STATE/ingest-snapshot" -mindepth 1 -maxdepth 1 -type d -name 'task.*' 2>/dev/null | head -n1)"
assert_eq2 "root install task directory is 0700" "700" "$(stat -c '%a' "$CHOWN_TASK" 2>/dev/null || true)"
assert_eq2 "root install copied file is 0600" "600" "$(stat -c '%a' "$CHOWN_TASK/0001-a.md" 2>/dev/null || true)"
assert_eq2 "root-install task temp directory is cleaned after success" "" "$(find "$CHOWN_ROOT/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"

# 中断清理：ingest 容器运行中收到 TERM，trap 清理任务临时目录。
REQ_INTERRUPT="$DIR/req-interrupt.json"
make_ingest_request "$REQ_INTERRUPT" "a.md::$FILE_A"
: >"$FAKE_DOCKER_LOG"
rm -f "$FAKE_DOCKER_STDIN"
rm -rf "$STATE/ingest-snapshot"
BG_OUT="$DIR/bg-ingest.out"
BG_ERR="$DIR/bg-ingest.err"
( cd "$HOST_SRC" && exec env -i PATH="$PATH" HOME="$TEST_HOME" XDG_CONFIG_HOME="$TEST_HOME/.config" \
    TMPDIR="${TMPDIR:-/tmp}" DOCKER_CONFIG="$TEST_HOME/.docker" LANG=C.utf8 \
    FAKE_DOCKER_LOG="$FAKE_DOCKER_LOG" FAKE_DOCKER_STATE="$STATE" FAKE_DOCKER_STDIN="$FAKE_DOCKER_STDIN" \
    FAKE_DOCKER_INGEST_SLEEP=5 \
    bash "$ROOT_DIR/connector.sh" ingest --request "$REQ_INTERRUPT" ) >"$BG_OUT" 2>"$BG_ERR" &
BG_PID=$!
BG_STARTED=0
for _ in $(seq 1 100); do
  if find "$STATE/ingest-snapshot" -mindepth 1 -maxdepth 1 -type d -name 'task.*' 2>/dev/null | grep -q .; then
    BG_STARTED=1
    break
  fi
  sleep 0.05
done
assert_eq2 "interrupted ingest reaches the ingest container with a task directory" "1" "$BG_STARTED"
kill -TERM "$BG_PID" 2>/dev/null || true
wait "$BG_PID" 2>/dev/null
BG_RC=$?
if [ "$BG_RC" -ne 0 ]; then pass "interrupted ingest exits non-zero"; else fail "interrupted ingest exits non-zero" "exit 0"; fi
assert_eq2 "interrupted ingest cleans its task temp directory" "" "$(find "$ROOT_DIR/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"


# fallback when docker or the image is unavailable
printf '1\n' >"$STATE/daemon.ok"
printf 'stopped\n' >"$STATE/container.state"
rm -f "$STATE/image.present"
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" status --json
assert_eq "0" "$RUN_RC" "container status falls back without the image"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/container-fallback.json"
assert_valid_json "$TMP_ROOT/container-fallback.json" "fallback container status is valid JSON"
assert_eq "install_kind,install_dir,config_path,pat_file,center_url,process_state,online,control_entry" "$(json_keys "$TMP_ROOT/container-fallback.json")" "fallback status exposes the fixed 8 fields"
assert_eq "container" "$(json_field "$TMP_ROOT/container-fallback.json" install_kind)" "fallback status install_kind"
assert_eq "$ROOT_DIR/data/connector.json" "$(json_field "$TMP_ROOT/container-fallback.json" config_path)" "fallback status config_path is the host data path"
assert_eq "$ROOT_DIR/data/secrets/pat.txt" "$(json_field "$TMP_ROOT/container-fallback.json" pat_file)" "fallback status pat_file is the host data path"
assert_eq "https://127.0.0.1:19443" "$(json_field "$TMP_ROOT/container-fallback.json" center_url)" "fallback status extracts center_url from the host config"
assert_eq "stopped" "$(json_field "$TMP_ROOT/container-fallback.json" process_state)" "fallback status keeps the container state"
assert_eq "unknown" "$(json_field "$TMP_ROOT/container-fallback.json" online)" "fallback status reports online=unknown"
assert_eq "$ROOT_DIR/connector.sh" "$(json_field "$TMP_ROOT/container-fallback.json" control_entry)" "fallback status reports the control entry"
assert_not_contains "$RUN_OUT$RUN_ERR" "fspat_" "fallback status does not leak the PAT"
assert_not_contains "$RUN_OUT$RUN_ERR" "fsc_" "fallback status does not leak the credential"

run_entry "$ROOT_DIR" info --json
assert_eq "0" "$RUN_RC" "container info falls back without the image"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/container-info-fallback.json"
assert_valid_json "$TMP_ROOT/container-info-fallback.json" "fallback container info is valid JSON"
assert_eq "container" "$(json_field "$TMP_ROOT/container-info-fallback.json" install_kind)" "fallback info install_kind"
assert_eq "1.2.3" "$(json_field "$TMP_ROOT/container-info-fallback.json" source_version)" "fallback info source_version"
assert_eq "$ROOT_DIR/data/connector.json" "$(json_field "$TMP_ROOT/container-info-fallback.json" config_path)" "fallback info config_path"
assert_eq "install_format,install_kind,install_dir,config_path,pat_file,center_url,control_entry,source_version,mcp_url" "$(json_keys "$TMP_ROOT/container-info-fallback.json")" "fallback info exposes mcp_url with the documented field order"
assert_eq "http://127.0.0.1:19444/mcp" "$(json_field "$TMP_ROOT/container-info-fallback.json" mcp_url)" "fallback info mcp_url uses listen_port + 1"
run_entry "$ROOT_DIR" info
assert_eq "0" "$RUN_RC" "container human info falls back without the image"
assert_contains "$RUN_OUT" "MCP 地址" "fallback human info shows the MCP address"
assert_contains "$RUN_OUT" "http://127.0.0.1:19444/mcp" "fallback human info shows the HTTP MCP URL"

# A malformed center_url with embedded credentials must never be echoed by the fallback.
cp "$ROOT_DIR/data/connector.json" "$DIR/connector.json.orig"
sed -i.bak 's#"center_url": "https://127.0.0.1:19443"#"center_url": "https://user:supersecret@center.example"#' "$ROOT_DIR/data/connector.json"
rm -f "$ROOT_DIR/data/connector.json.bak"
run_entry "$ROOT_DIR" status --json
assert_eq "0" "$RUN_RC" "fallback status with a malformed center_url exits 0"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/container-bad-url.json"
assert_eq "" "$(json_field "$TMP_ROOT/container-bad-url.json" center_url)" "fallback status drops a center_url that embeds credentials"
assert_not_contains "$RUN_OUT$RUN_ERR" "supersecret" "fallback status never echoes embedded URL credentials"
cp "$DIR/connector.json.orig" "$ROOT_DIR/data/connector.json"

run_entry "$ROOT_DIR" status
assert_eq "0" "$RUN_RC" "container human status falls back without the image"
assert_contains "$RUN_OUT" "feedstock 连接器状态" "fallback human status is Chinese"
assert_contains "$RUN_OUT" "Docker" "fallback human status explains Docker/image unavailability"
assert_contains "$RUN_OUT" "feedstock-connector logs --lines 100" "fallback human status gives next steps"

rm -f "$STATE/daemon.ok"
run_entry "$ROOT_DIR" status --json
assert_eq "0" "$RUN_RC" "container status falls back when the Docker daemon is unavailable"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/container-fallback2.json"
assert_eq "unknown" "$(json_field "$TMP_ROOT/container-fallback2.json" process_state)" "fallback without Docker reports process_state unknown"
assert_eq "unknown" "$(json_field "$TMP_ROOT/container-fallback2.json" online)" "fallback without Docker reports online unknown"
printf '1\n' >"$STATE/daemon.ok"
printf '1\n' >"$STATE/image.present"

# Fallback JSON escaping: quotes, backslashes, tabs and control characters in install paths must
# still produce valid JSON (and round-trip) without changing exit codes or secret handling.
SPECIAL_BASE="$TMP_ROOT/ctrl-\"q\"\\b-$(printf '\001')-$(printf '\t')"
SPECIAL_ROOT="$(make_container_install "$SPECIAL_BASE")"
rm -f "$STATE/image.present"
run_entry "$SPECIAL_ROOT" status --json
assert_eq "0" "$RUN_RC" "fallback status with quotes/backslashes/control characters exits 0"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/container-special-fallback.json"
assert_valid_json "$TMP_ROOT/container-special-fallback.json" "fallback JSON escapes quotes/backslashes/control characters"
assert_eq "$SPECIAL_ROOT" "$(json_field "$TMP_ROOT/container-special-fallback.json" install_dir)" "fallback JSON round-trips install_dir with special characters"
assert_eq "$SPECIAL_ROOT/data/connector.json" "$(json_field "$TMP_ROOT/container-special-fallback.json" config_path)" "fallback JSON round-trips config_path with special characters"
assert_eq "$SPECIAL_ROOT/data/secrets/pat.txt" "$(json_field "$TMP_ROOT/container-special-fallback.json" pat_file)" "fallback JSON round-trips pat_file with special characters"
assert_eq "$SPECIAL_ROOT/connector.sh" "$(json_field "$TMP_ROOT/container-special-fallback.json" control_entry)" "fallback JSON round-trips control_entry with special characters"
assert_eq "install_kind,install_dir,config_path,pat_file,center_url,process_state,online,control_entry" "$(json_keys "$TMP_ROOT/container-special-fallback.json")" "fallback status with special characters keeps the fixed 8 fields"
assert_no_secrets "fallback status with special characters" "$RUN_OUT$RUN_ERR"
run_entry "$SPECIAL_ROOT" info --json
assert_eq "0" "$RUN_RC" "fallback info with quotes/backslashes/control characters exits 0"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/container-special-info-fallback.json"
assert_valid_json "$TMP_ROOT/container-special-info-fallback.json" "fallback info JSON escapes quotes/backslashes/control characters"
assert_eq "$SPECIAL_ROOT" "$(json_field "$TMP_ROOT/container-special-info-fallback.json" install_dir)" "fallback info JSON round-trips install_dir with special characters"
assert_eq "1.2.3" "$(json_field "$TMP_ROOT/container-special-info-fallback.json" source_version)" "fallback info with special characters keeps source_version"
assert_eq "http://127.0.0.1:19444/mcp" "$(json_field "$TMP_ROOT/container-special-info-fallback.json" mcp_url)" "fallback info with special characters keeps mcp_url"
printf '1\n' >"$STATE/image.present"

# missing config must fail before any fallback JSON is emitted
mv "$ROOT_DIR/data/connector.json" "$DIR/connector.json.bak"
run_entry "$ROOT_DIR" status --json
assert_eq "2" "$RUN_RC" "container status without config exits 2"
assert_eq "" "$RUN_OUT" "container status without config writes no stdout"
assert_contains "$RUN_ERR" "setup" "container status without config points at setup"
mv "$DIR/connector.json.bak" "$ROOT_DIR/data/connector.json"

# docker unavailable: start errors with an actionable hint
rm -f "$STATE/daemon.ok"
run_entry "$ROOT_DIR" start --timeout 2
if [ "$RUN_RC" -ne 0 ]; then pass "container start without Docker fails"; else fail "container start without Docker fails" "exit 0"; fi
assert_contains "$RUN_ERR" "Docker" "container start without Docker gives a Docker hint"
printf '1\n' >"$STATE/daemon.ok"

# uninstall (container): stops via compose down, keeps data; CLI/pointer handling as standalone
: >"$FAKE_DOCKER_LOG"
CASE_HOME="$DIR/home"; mkdir -p "$CASE_HOME/.config/feedstock-connector"
POINTER="$CASE_HOME/.config/feedstock-connector/current"
printf '%s\n' "$ROOT_DIR" >"$POINTER"; chmod 0600 "$POINTER"
TEST_HOME="$CASE_HOME" run_entry "$ROOT_DIR" uninstall --yes -- "XDG_CONFIG_HOME=$CASE_HOME/.config"
assert_eq "0" "$RUN_RC" "container uninstall --yes exits 0"
DOCKER_LOG="$(cat "$FAKE_DOCKER_LOG")"
assert_contains "$DOCKER_LOG" "down --remove-orphans" "container uninstall stops/removes the container"
assert_not_contains "$DOCKER_LOG" "--volumes" "container uninstall never passes --volumes"
assert_file_absent "$ROOT_DIR/app" "container uninstall removes app/"
assert_file_absent "$ROOT_DIR/connector.sh" "container uninstall removes connector.sh"
assert_file_absent "$ROOT_DIR/connector.env" "container uninstall removes connector.env"
assert_file_absent "$ROOT_DIR/install.env" "container uninstall removes install.env"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "container uninstall keeps data/"
assert_file_absent "$POINTER" "container uninstall removes the self pointer"

# container uninstall --purge-data --yes removes data and empty install dir
DIR="$(new_case_dir)"
ROOT_DIR="$(make_container_install "$DIR")"
STATE="$DIR/docker-state"
export FAKE_DOCKER_STATE="$STATE"
export FAKE_DOCKER_LOG="$DIR/docker.log"
export PATH="$DIR/bin:$PATH"
TEST_HOME="$DIR/home" run_entry "$ROOT_DIR" uninstall --purge-data --yes -- "XDG_CONFIG_HOME=$DIR/home/.config"
assert_eq "0" "$RUN_RC" "container uninstall --purge-data --yes exits 0"
assert_file_absent "$ROOT_DIR/data" "container uninstall --purge-data removes data/"
assert_file_absent "$ROOT_DIR" "container uninstall --purge-data removes the empty install dir"

# restore PATH for static checks
PATH="$ORIG_PATH"
export PATH

# ===========================================================================
# 7b. mcp config 与 download（standalone / container）
# ===========================================================================
GLOBAL_CLI="$GLOBAL_CLI_TMP_DIR/feedstock-connector"
DL_PID="0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01"
DL_FID="9c8b7a65-4321-4fed-8cba-0123456789ab"
DL_OTHER="11111111-1111-4111-8111-111111111111"
if command -v openssl >/dev/null 2>&1; then HAVE_OPENSSL=1; else HAVE_OPENSSL=0; fi

# --- 帮助 ---
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
run_entry "$ROOT_DIR" help mcp
assert_eq "0" "$RUN_RC" "help mcp exits 0"
assert_contains "$RUN_OUT" "feedstock-connector mcp config" "help mcp documents mcp config"
assert_contains "$RUN_OUT" "PAT" "help mcp mentions PAT"
assert_contains "$RUN_OUT" "勿写入日志" "help mcp warns about sensitive PAT"
assert_contains "$RUN_OUT" "HTTP 回环" "help mcp documents the HTTP loopback MCP transport"
assert_contains "$RUN_OUT" "Host 白名单" "help mcp documents the Host allowlist"
assert_contains "$RUN_OUT" "mcp_listen_port" "help mcp documents mcp_listen_port"
assert_contains "$RUN_OUT" "ca trust" "help mcp mentions the CA trust command"
assert_contains "$RUN_OUT" "旧 HTTPS /mcp 已移除" "help mcp documents that HTTPS /mcp is not served"
run_entry "$ROOT_DIR" mcp --help
assert_eq "0" "$RUN_RC" "mcp --help exits 0"
assert_contains "$RUN_OUT" "用法: feedstock-connector mcp config" "mcp --help shows mcp usage"
assert_contains "$RUN_OUT" "--client" "help mcp lists --client"
assert_contains "$RUN_OUT" "可直接粘贴" "help mcp explains --client outputs pasteable client config"
assert_contains "$RUN_OUT" "mcpServers" "help mcp mentions mcpServers"
assert_contains "$RUN_OUT" "不要通过反向代理或 LAN 地址暴露 MCP" "help mcp warns against proxying MCP"
assert_not_contains "$RUN_OUT" "mcp_servers" "help mcp no longer mentions mcp_servers"
run_entry "$ROOT_DIR" mcp config --help
assert_eq "0" "$RUN_RC" "mcp config --help exits 0"
assert_contains "$RUN_OUT" "--json" "mcp config --help lists --json"
assert_contains "$RUN_OUT" "--client" "mcp config --help lists --client"
run_entry "$ROOT_DIR" mcp
assert_eq "2" "$RUN_RC" "mcp without subcommand exits 2"
assert_contains "$RUN_ERR" "config" "mcp without subcommand points at config"
run_entry "$ROOT_DIR" mcp bogus
assert_eq "2" "$RUN_RC" "mcp unknown subcommand exits 2"
assert_contains "$RUN_ERR" "未知子命令" "mcp unknown subcommand is Chinese"
run_entry "$ROOT_DIR" mcp config extra
assert_eq "2" "$RUN_RC" "mcp config extra argument exits 2"
assert_contains "$RUN_ERR" "未知参数" "mcp config extra argument is rejected"

run_entry "$ROOT_DIR" download --help
assert_eq "0" "$RUN_RC" "download --help exits 0"
assert_contains "$RUN_OUT" "用法: feedstock-connector download --project-id" "download help shows usage"
assert_contains "$RUN_OUT" ".download-tmp" "download help documents the container task temp directory"
assert_contains "$RUN_OUT" "相对路径" "download help documents relative --out resolution"
assert_contains "$RUN_OUT" "--force" "download help documents --force"
assert_contains "$RUN_OUT" "不写穿符号链接" "download help documents symlink behaviour"
run_entry "$ROOT_DIR" help download
assert_eq "0" "$RUN_RC" "help download exits 0"
assert_contains "$RUN_OUT" "用法: feedstock-connector download" "help download shows usage"

# --- mcp config：standalone（离线、未运行、无 Docker）---
# write_config_json 未配置 ca_cert_file（系统信任），且单元测试环境无中心/无 Docker。
: >"$DIR/docker-unused.log"
run_entry "$ROOT_DIR" mcp config --json
assert_eq "0" "$RUN_RC" "mcp config --json exits 0 offline without a running connector"
assert_eq "" "$RUN_ERR" "mcp config --json writes nothing to stderr"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/mcp-config.json"
assert_valid_json "$TMP_ROOT/mcp-config.json" "mcp config --json produces valid JSON"
assert_eq "transport,url,headers,ca_file,ca_fingerprint,data_dir,download_command,mcpServers,instructions" "$(json_keys "$TMP_ROOT/mcp-config.json")" "mcp config exposes the documented fields"
HTTPS_PORT="$(env_file_get_port "$ROOT_DIR/install.env")"
MCP_PORT=$((HTTPS_PORT + 1))
assert_eq "streamable-http" "$(json_field "$TMP_ROOT/mcp-config.json" transport)" "mcp config transport is streamable-http"
assert_eq "http://127.0.0.1:$MCP_PORT/mcp" "$(json_field "$TMP_ROOT/mcp-config.json" url)" "mcp config URL uses the HTTP MCP port (listen_port + 1)"
assert_eq "null" "$(json_field "$TMP_ROOT/mcp-config.json" ca_file)" "mcp config ca_file is null without a CA file"
assert_eq "null" "$(json_field "$TMP_ROOT/mcp-config.json" ca_fingerprint)" "mcp config ca_fingerprint is null without a CA file"
assert_eq "$ROOT_DIR/data" "$(json_field "$TMP_ROOT/mcp-config.json" data_dir)" "mcp config data_dir is the host data directory"
assert_eq "feedstock-connector-download --project-id <uuid> --file-id <uuid> --out <path>" "$(json_field "$TMP_ROOT/mcp-config.json" download_command)" "mcp config download_command points at the CLI"
assert_contains "$(json_field "$TMP_ROOT/mcp-config.json" instructions)" "下载" "mcp config instructions mention CLI download"
assert_contains "$(json_field "$TMP_ROOT/mcp-config.json" instructions)" "同主机" "mcp config instructions restrict to the local host"
MCP_JSON_CHECK="$("$NODE_BIN" - "$TMP_ROOT/mcp-config.json" "fspat_control_entry_secret_pat_0123456789" <<'NODE_EOF'
const fs = require('fs');
const j = JSON.parse(fs.readFileSync(process.argv[2], 'utf8'));
const pat = process.argv[3];
const auth = 'Bearer ' + pat;
const entry = j.mcpServers && j.mcpServers.feedstock_mcp;
const ok =
  j.headers && j.headers.Authorization === auth &&
  !('mcp_servers' in j) &&
  Object.keys(j.mcpServers || {}).join(',') === 'feedstock_mcp' &&
  entry && Object.keys(entry).join(',') === 'url,headers' &&
  !('type' in entry) &&
  entry.url === j.url &&
  entry.headers && Object.keys(entry.headers).join(',') === 'Authorization' &&
  entry.headers.Authorization === auth;
process.stdout.write(ok ? 'ok' : 'bad');
NODE_EOF
)"
assert_eq "ok" "$MCP_JSON_CHECK" "mcp config headers/mcpServers carry the data-source PAT and endpoint without a type field"
assert_contains "$RUN_OUT" "fspat_control_entry_secret_pat_0123456789" "mcp config --json includes the PAT by design"
assert_not_contains "$RUN_OUT" "fsc_control_entry_secret_credential_0123456789" "mcp config does not leak the connector credential"
assert_not_contains "$RUN_OUT" "BEGIN PRIVATE KEY" "mcp config does not leak a private key"
assert_not_contains "$RUN_OUT" "BEGIN CERTIFICATE" "mcp config does not leak certificate material"

# 全局 CLI --home + mcp config --json；--json 也可前置。
MCP_HOME="$DIR/mcp-home"; mkdir -p "$MCP_HOME"
MCP_GLOBAL_OUT="$(env -i PATH="$PATH" HOME="$MCP_HOME" bash "$GLOBAL_CLI" --home "$ROOT_DIR" mcp config --json 2>"$DIR/mcp-global.err")"
MCP_GLOBAL_RC=$?
assert_eq "0" "$MCP_GLOBAL_RC" "global CLI --home mcp config --json exits 0"
assert_eq "" "$(cat "$DIR/mcp-global.err")" "global CLI mcp config writes nothing to stderr"
printf '%s' "$MCP_GLOBAL_OUT" >"$TMP_ROOT/mcp-config-global.json"
assert_valid_json "$TMP_ROOT/mcp-config-global.json" "global CLI mcp config output is JSON"
assert_eq "$ROOT_DIR/data" "$(json_field "$TMP_ROOT/mcp-config-global.json" data_dir)" "global CLI --home selects the right instance for mcp config"

run_entry "$ROOT_DIR" --json mcp config
assert_eq "0" "$RUN_RC" "--json before mcp config exits 0"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/mcp-config-pre.json"
assert_valid_json "$TMP_ROOT/mcp-config-pre.json" "--json before mcp config still outputs JSON"

# 人读输出：含 URL、敏感 PAT 标注、CA、数据目录、下载命令与 mcpServers 示例。
run_entry "$ROOT_DIR" mcp config
assert_eq "0" "$RUN_RC" "mcp config human output exits 0"
assert_contains "$RUN_OUT" "http://127.0.0.1:$MCP_PORT/mcp" "human mcp config shows URL"
assert_contains "$RUN_OUT" "MCP 端口" "human mcp config shows the MCP port"
assert_contains "$RUN_OUT" "Host 白名单" "human mcp config shows the Host allowlist"
assert_contains "$RUN_OUT" "无需 CA" "human mcp config notes MCP needs no CA"
assert_contains "$RUN_OUT" "feedstock-connector ca trust" "human mcp config points at ca trust"
assert_contains "$RUN_OUT" "fspat_control_entry_secret_pat_0123456789" "human mcp config shows the PAT"
assert_contains "$RUN_OUT" "PAT（敏感）" "human mcp config marks the PAT as sensitive"
assert_contains "$RUN_OUT" "勿写入日志" "human mcp config warns not to log the PAT"
assert_contains "$RUN_OUT" "mcpServers 示例" "human mcp config shows the mcpServers snippet"
assert_contains "$RUN_OUT" "feedstock_mcp" "human mcp config snippet uses the feedstock_mcp key"
assert_contains "$RUN_OUT" "feedstock-connector mcp config --client" "human mcp config points at the pasteable --client mode"
assert_not_contains "$RUN_OUT" '"type"' "human mcp config snippet omits the type field"
assert_not_contains "$RUN_OUT" '"mcp_servers"' "human mcp config snippet uses mcpServers only"
assert_contains "$RUN_OUT" "feedstock-connector-download" "human mcp config shows the download command"
assert_contains "$RUN_OUT" "$ROOT_DIR/data" "human mcp config shows data_dir"
assert_not_contains "$RUN_OUT" "fsc_control_entry_secret_credential_0123456789" "human mcp config does not leak connector credential"

# --- mcp config --client：stdout 仅可直接粘贴到客户端的完整 JSON（无 type）---
run_entry "$ROOT_DIR" mcp config --client
assert_eq "0" "$RUN_RC" "mcp config --client exits 0"
assert_eq "" "$RUN_ERR" "mcp config --client writes nothing to stderr"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/mcp-client.json"
assert_valid_json "$TMP_ROOT/mcp-client.json" "mcp config --client outputs a complete JSON document"
MCP_CLIENT_CHECK="$("$NODE_BIN" - "$TMP_ROOT/mcp-client.json" "$TMP_ROOT/mcp-config.json" "fspat_control_entry_secret_pat_0123456789" "$MCP_PORT" <<'NODE_EOF'
const fs = require('fs');
const client = JSON.parse(fs.readFileSync(process.argv[2], 'utf8'));
const full = JSON.parse(fs.readFileSync(process.argv[3], 'utf8'));
const pat = process.argv[4];
const port = process.argv[5];
const top = Object.keys(client);
const entry = client.mcpServers && client.mcpServers.feedstock_mcp;
const problems = [];
if (top.length !== 1 || top[0] !== 'mcpServers') problems.push('top-level keys=' + top.join(','));
if (!client.mcpServers || Object.keys(client.mcpServers).join(',') !== 'feedstock_mcp') problems.push('servers=' + Object.keys(client.mcpServers || {}).join(','));
if (!entry) problems.push('missing feedstock_mcp');
else {
  if (Object.keys(entry).join(',') !== 'url,headers') problems.push('entry keys=' + Object.keys(entry).join(','));
  if ('type' in entry) problems.push('entry has type');
  if (entry.url !== 'http://127.0.0.1:' + port + '/mcp') problems.push('url=' + entry.url);
  if (!entry.headers || Object.keys(entry.headers).join(',') !== 'Authorization') problems.push('headers keys');
  if (!entry.headers || entry.headers.Authorization !== 'Bearer ' + pat) problems.push('authorization');
}
if ('mcp_servers' in full) problems.push('full has legacy mcp_servers');
if (JSON.stringify(client.mcpServers) !== JSON.stringify(full.mcpServers)) problems.push('client mcpServers differs from --json mcpServers');
process.stdout.write(problems.length ? problems.join('; ') : 'ok');
NODE_EOF
)"
assert_eq "ok" "$MCP_CLIENT_CHECK" "mcp config --client is pasteable: mcpServers/feedstock_mcp with only url and headers (no type)"
assert_not_contains "$RUN_OUT" "feedstock 本地 MCP 配置" "mcp config --client prints no human-readable text"
assert_not_contains "$RUN_OUT" '"type"' "mcp config --client omits type"
assert_not_contains "$RUN_OUT" '"mcp_servers"' "mcp config --client uses mcpServers only"
assert_not_contains "$RUN_OUT" "mcpServers 示例" "mcp config --client prints no human example"
assert_contains "$RUN_OUT" "fspat_control_entry_secret_pat_0123456789" "mcp config --client includes the PAT by design (stdout is the pasteable config)"
assert_not_contains "$RUN_OUT" "fsc_control_entry_secret_credential_0123456789" "mcp config --client does not leak the connector credential"

# --home / FEEDSTOCK_CONNECTOR_HOME 选择实例：客户端 JSON 的 URL 取所选实例端口。
MCP_B_DIR="$DIR/mcp-home-b"; mkdir -p "$MCP_B_DIR"
MCP_B_ROOT="$(make_standalone_install "$MCP_B_DIR" 19777)"
MCP_B_HOME="$DIR/mcp-client-home"; mkdir -p "$MCP_B_HOME"
MCP_CLIENT_HOME_OUT="$(env -i PATH="$PATH" HOME="$MCP_B_HOME" bash "$GLOBAL_CLI" --home "$MCP_B_ROOT" mcp config --client 2>"$DIR/mcp-client-home.err")"
MCP_CLIENT_HOME_RC=$?
assert_eq "0" "$MCP_CLIENT_HOME_RC" "global CLI --home mcp config --client exits 0"
assert_eq "" "$(cat "$DIR/mcp-client-home.err")" "global CLI --home mcp config --client writes nothing to stderr"
printf '%s' "$MCP_CLIENT_HOME_OUT" >"$TMP_ROOT/mcp-client-home.json"
assert_valid_json "$TMP_ROOT/mcp-client-home.json" "global CLI --home mcp config --client output is JSON"
MCP_CLIENT_HOME_URL="$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));process.stdout.write(j.mcpServers.feedstock_mcp.url);' "$TMP_ROOT/mcp-client-home.json")"
assert_eq "http://127.0.0.1:19778/mcp" "$MCP_CLIENT_HOME_URL" "global CLI --home mcp config --client selects the requested instance"
MCP_CLIENT_ENV_OUT="$(env -i PATH="$PATH" HOME="$MCP_B_HOME" FEEDSTOCK_CONNECTOR_HOME="$MCP_B_ROOT" bash "$GLOBAL_CLI" mcp config --client 2>"$DIR/mcp-client-env.err")"
MCP_CLIENT_ENV_RC=$?
assert_eq "0" "$MCP_CLIENT_ENV_RC" "global CLI FEEDSTOCK_CONNECTOR_HOME mcp config --client exits 0"
assert_eq "" "$(cat "$DIR/mcp-client-env.err")" "global CLI FEEDSTOCK_CONNECTOR_HOME mcp config --client writes nothing to stderr"
printf '%s' "$MCP_CLIENT_ENV_OUT" >"$TMP_ROOT/mcp-client-env.json"
assert_eq "http://127.0.0.1:19778/mcp" "$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));process.stdout.write(j.mcpServers.feedstock_mcp.url);' "$TMP_ROOT/mcp-client-env.json")" "FEEDSTOCK_CONNECTOR_HOME selects the instance for mcp config --client"

# --client 与 --json 互斥：退出 2、stdout 为空、中文提示（直接入口与全局 CLI 一致）。
run_entry "$ROOT_DIR" mcp config --client --json
assert_eq "2" "$RUN_RC" "mcp config --client --json exits 2"
assert_eq "" "$RUN_OUT" "mcp config --client --json writes no stdout"
assert_contains "$RUN_ERR" "不能同时使用 --client 与 --json" "mcp config --client --json explains the conflict in Chinese"
run_entry "$ROOT_DIR" mcp config --json --client
assert_eq "2" "$RUN_RC" "mcp config --json --client exits 2"
assert_eq "" "$RUN_OUT" "mcp config --json --client writes no stdout"
assert_contains "$RUN_ERR" "不能同时使用 --client 与 --json" "mcp config --json --client explains the conflict in Chinese"
MCP_COMBO_OUT="$(env -i PATH="$PATH" HOME="$MCP_HOME" bash "$GLOBAL_CLI" --home "$ROOT_DIR" mcp config --client --json 2>"$DIR/mcp-combo.err")"
MCP_COMBO_RC=$?
assert_eq "2" "$MCP_COMBO_RC" "global CLI mcp config --client --json exits 2"
assert_eq "" "$MCP_COMBO_OUT" "global CLI mcp config --client --json writes no stdout"
assert_contains "$(cat "$DIR/mcp-combo.err")" "不能同时使用 --client 与 --json" "global CLI rejects --client with --json in Chinese"
MCP_COMBO2_OUT="$(env -i PATH="$PATH" HOME="$MCP_HOME" bash "$GLOBAL_CLI" --json --home "$ROOT_DIR" mcp config --client 2>"$DIR/mcp-combo2.err")"
MCP_COMBO2_RC=$?
assert_eq "2" "$MCP_COMBO2_RC" "global CLI --json mcp config --client exits 2"
assert_eq "" "$MCP_COMBO2_OUT" "global CLI --json mcp config --client writes no stdout"
assert_contains "$(cat "$DIR/mcp-combo2.err")" "不能同时使用 --client 与 --json" "global CLI rejects global --json with --client"

# 未知参数 / 重复 --client：退出 2、stdout 为空。
run_entry "$ROOT_DIR" mcp config --client extra
assert_eq "2" "$RUN_RC" "mcp config --client extra exits 2"
assert_eq "" "$RUN_OUT" "mcp config --client extra writes no stdout"
assert_contains "$RUN_ERR" "未知参数" "mcp config --client extra is rejected"
run_entry "$ROOT_DIR" mcp config --client --bogus
assert_eq "2" "$RUN_RC" "mcp config --client --bogus exits 2"
assert_eq "" "$RUN_OUT" "mcp config --client --bogus writes no stdout"
assert_contains "$RUN_ERR" "未知参数" "mcp config --client --bogus is rejected"
run_entry "$ROOT_DIR" mcp config --client --client
assert_eq "2" "$RUN_RC" "mcp config duplicate --client exits 2"
assert_eq "" "$RUN_OUT" "mcp config duplicate --client writes no stdout"
assert_contains "$RUN_ERR" "重复参数" "mcp config duplicate --client is rejected"

# 端口优先级：config mcp_listen_port > listen_port + 1；无 mcp_listen_port 时按 listen_port（配置 > install.env > 9044）+ 1 推导。
cp "$ROOT_DIR/data/connector.json" "$DIR/config.port.bak"
"$NODE_BIN" -e 'const fs=require("fs");const p=process.argv[1];const j=JSON.parse(fs.readFileSync(p,"utf8"));j.listen_port=19999;fs.writeFileSync(p,JSON.stringify(j,null,2));' "$ROOT_DIR/data/connector.json"
run_entry "$ROOT_DIR" mcp config --json
printf '%s' "$RUN_OUT" >"$TMP_ROOT/mcp-config-port.json"
assert_eq "http://127.0.0.1:20000/mcp" "$(json_field "$TMP_ROOT/mcp-config-port.json" url)" "mcp config prefers listen_port from connector.json and derives listen_port + 1"
# 显式 mcp_listen_port 优先于 listen_port + 1。
"$NODE_BIN" -e 'const fs=require("fs");const p=process.argv[1];const j=JSON.parse(fs.readFileSync(p,"utf8"));j.mcp_listen_port=20005;fs.writeFileSync(p,JSON.stringify(j,null,2));' "$ROOT_DIR/data/connector.json"
run_entry "$ROOT_DIR" mcp config --json
printf '%s' "$RUN_OUT" >"$TMP_ROOT/mcp-config-explicit.json"
assert_eq "http://127.0.0.1:20005/mcp" "$(json_field "$TMP_ROOT/mcp-config-explicit.json" url)" "mcp config prefers explicit mcp_listen_port"
assert_eq "http://127.0.0.1:20005/mcp" "$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));process.stdout.write(j.mcpServers.feedstock_mcp.url);' "$TMP_ROOT/mcp-config-explicit.json")" "mcpServers snippet uses the explicit MCP port"
# mcp_listen_port 合法但与 listen_port 相同：退出 2、中文错误、stdout 为空。
"$NODE_BIN" -e 'const fs=require("fs");const p=process.argv[1];const j=JSON.parse(fs.readFileSync(p,"utf8"));j.mcp_listen_port=j.listen_port;fs.writeFileSync(p,JSON.stringify(j,null,2));' "$ROOT_DIR/data/connector.json"
run_entry "$ROOT_DIR" mcp config --json
assert_eq "2" "$RUN_RC" "mcp config rejects mcp_listen_port equal to listen_port"
assert_eq "" "$RUN_OUT" "mcp config mcp_listen_port conflict writes no stdout"
assert_contains "$RUN_ERR" "mcp_listen_port" "mcp config mcp_listen_port conflict names the field"
assert_contains "$RUN_ERR" "listen_port" "mcp config mcp_listen_port conflict mentions listen_port"
# mcp_listen_port 非法（非数字/越界）：退出 2。
"$NODE_BIN" -e 'const fs=require("fs");const p=process.argv[1];const j=JSON.parse(fs.readFileSync(p,"utf8"));j.mcp_listen_port=70000;fs.writeFileSync(p,JSON.stringify(j,null,2));' "$ROOT_DIR/data/connector.json"
run_entry "$ROOT_DIR" mcp config --json
assert_eq "2" "$RUN_RC" "mcp config rejects invalid mcp_listen_port"
assert_contains "$RUN_ERR" "mcp_listen_port" "mcp config invalid mcp_listen_port names the field"
# listen_port=65535 且无 mcp_listen_port：无法推导，退出 2。
"$NODE_BIN" -e 'const fs=require("fs");const p=process.argv[1];const j=JSON.parse(fs.readFileSync(p,"utf8"));delete j.mcp_listen_port;j.listen_port=65535;fs.writeFileSync(p,JSON.stringify(j,null,2));' "$ROOT_DIR/data/connector.json"
run_entry "$ROOT_DIR" mcp config --json
assert_eq "2" "$RUN_RC" "mcp config rejects underivable MCP port for listen_port 65535"
assert_contains "$RUN_ERR" "无法从 connector.json 推导 MCP 端口" "mcp config underivable MCP port explains the limit"
# 删除 listen_port 后回退 install.env CONNECTOR_PORT（+1）。
"$NODE_BIN" -e 'const fs=require("fs");const p=process.argv[1];const j=JSON.parse(fs.readFileSync(process.argv[2],"utf8"));delete j.listen_port;delete j.mcp_listen_port;fs.writeFileSync(p,JSON.stringify(j,null,2));' "$ROOT_DIR/data/connector.json" "$DIR/config.port.bak"
run_entry "$ROOT_DIR" mcp config --json
printf '%s' "$RUN_OUT" >"$TMP_ROOT/mcp-config-port-env.json"
assert_eq "http://127.0.0.1:$((HTTPS_PORT + 1))/mcp" "$(json_field "$TMP_ROOT/mcp-config-port-env.json" url)" "mcp config falls back to install.env CONNECTOR_PORT and derives MCP port + 1"
# install.env 无端口时默认 HTTPS 9044 → MCP 9045。
cp "$ROOT_DIR/install.env" "$DIR/install.env.bak"
sed -i '/^CONNECTOR_PORT=/d' "$ROOT_DIR/install.env"
run_entry "$ROOT_DIR" mcp config --json
printf '%s' "$RUN_OUT" >"$TMP_ROOT/mcp-config-port-default.json"
assert_eq "http://127.0.0.1:9045/mcp" "$(json_field "$TMP_ROOT/mcp-config-port-default.json" url)" "mcp config defaults to HTTPS 9044 / MCP 9045"
cp "$DIR/install.env.bak" "$ROOT_DIR/install.env"
cp "$DIR/config.port.bak" "$ROOT_DIR/data/connector.json"

# listen_host 不影响 MCP：非 loopback listen_host 仍输出 HTTP 回环 URL，无警告，instructions 无旧限制说明。
cp "$ROOT_DIR/data/connector.json" "$DIR/config.listen.bak"
"$NODE_BIN" -e 'const fs=require("fs");const p=process.argv[1];const j=JSON.parse(fs.readFileSync(p,"utf8"));j.listen_host="192.168.1.10";fs.writeFileSync(p,JSON.stringify(j,null,2));' "$ROOT_DIR/data/connector.json"
run_entry "$ROOT_DIR" mcp config --json
assert_eq "0" "$RUN_RC" "mcp config with non-loopback listen_host exits 0"
assert_eq "" "$RUN_ERR" "mcp config with non-loopback listen_host has no warning"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/mcp-config-nonloopback.json"
assert_valid_json "$TMP_ROOT/mcp-config-nonloopback.json" "non-loopback listen_host still outputs JSON"
assert_eq "transport,url,headers,ca_file,ca_fingerprint,data_dir,download_command,mcpServers,instructions" "$(json_keys "$TMP_ROOT/mcp-config-nonloopback.json")" "non-loopback listen_host keeps the documented JSON fields"
assert_eq "http://127.0.0.1:$MCP_PORT/mcp" "$(json_field "$TMP_ROOT/mcp-config-nonloopback.json" url)" "non-loopback listen_host does not change the loopback MCP URL"
assert_not_contains "$(json_field "$TMP_ROOT/mcp-config-nonloopback.json" instructions)" "listen_host" "non-loopback instructions no longer mention listen_host"
assert_contains "$(json_field "$TMP_ROOT/mcp-config-nonloopback.json" instructions)" "HTTP 回环" "instructions describe the HTTP loopback MCP"
assert_contains "$(json_field "$TMP_ROOT/mcp-config-nonloopback.json" instructions)" "ca trust" "instructions mention ca trust"
run_entry "$ROOT_DIR" mcp config
assert_eq "0" "$RUN_RC" "human mcp config with non-loopback listen_host exits 0"
assert_eq "" "$RUN_ERR" "human mcp config with non-loopback listen_host has no warning"
assert_contains "$RUN_OUT" "http://127.0.0.1:$MCP_PORT/mcp" "human mcp config keeps the loopback MCP URL"
assert_not_contains "$RUN_OUT" "listen_host=192.168.1.10" "human mcp config no longer warns about listen_host"
assert_not_contains "$RUN_OUT" "本地 MCP 不可用" "human mcp config no longer says local MCP is unavailable"
# --client：stdout 为纯客户端 JSON。
run_entry "$ROOT_DIR" mcp config --client
assert_eq "0" "$RUN_RC" "mcp config --client with non-loopback listen_host exits 0"
assert_eq "" "$RUN_ERR" "mcp config --client with non-loopback listen_host writes nothing to stderr"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/mcp-client-nonloopback.json"
assert_valid_json "$TMP_ROOT/mcp-client-nonloopback.json" "non-loopback mcp config --client still outputs pure JSON"
assert_eq "mcpServers" "$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));process.stdout.write(Object.keys(j).join(","));' "$TMP_ROOT/mcp-client-nonloopback.json")" "non-loopback mcp config --client has only mcpServers at top level"
assert_not_contains "$RUN_OUT" "listen_host" "non-loopback mcp config --client stdout has no listen_host text"
assert_not_contains "$RUN_OUT" "feedstock 本地 MCP 配置" "non-loopback mcp config --client keeps stdout free of human text"
cp "$DIR/config.listen.bak" "$ROOT_DIR/data/connector.json"

# CA 文件存在时输出宿主路径与指纹；文件不存在时回退 null。
if [ "$HAVE_OPENSSL" -eq 1 ]; then
  openssl req -x509 -newkey rsa:2048 -nodes -keyout "$DIR/ca.key" -out "$ROOT_DIR/data/secrets/ca.crt" -days 1 -sha256 -subj '/CN=control-entry-test-ca' >/dev/null 2>&1
  "$NODE_BIN" -e 'const fs=require("fs");const p=process.argv[1];const j=JSON.parse(fs.readFileSync(p,"utf8"));j.ca_cert_file=process.argv[2];fs.writeFileSync(p,JSON.stringify(j,null,2));' "$ROOT_DIR/data/connector.json" "$ROOT_DIR/data/secrets/ca.crt"
  CA_EXPECT="$(openssl x509 -in "$ROOT_DIR/data/secrets/ca.crt" -outform DER 2>/dev/null | sha256sum | awk '{print $1}')"
  run_entry "$ROOT_DIR" mcp config --json
  assert_eq "0" "$RUN_RC" "mcp config with a CA file exits 0"
  printf '%s' "$RUN_OUT" >"$TMP_ROOT/mcp-config-ca.json"
  assert_eq "$ROOT_DIR/data/secrets/ca.crt" "$(json_field "$TMP_ROOT/mcp-config-ca.json" ca_file)" "mcp config ca_file is the host CA path"
  assert_eq "$CA_EXPECT" "$(json_field "$TMP_ROOT/mcp-config-ca.json" ca_fingerprint)" "mcp config ca_fingerprint is the SHA-256 of the first CA certificate"
  assert_not_contains "$RUN_OUT" "BEGIN CERTIFICATE" "mcp config never prints the CA PEM"
  rm -f "$ROOT_DIR/data/secrets/ca.crt"
  run_entry "$ROOT_DIR" mcp config --json
  printf '%s' "$RUN_OUT" >"$TMP_ROOT/mcp-config-noca.json"
  assert_eq "null" "$(json_field "$TMP_ROOT/mcp-config-noca.json" ca_file)" "mcp config ca_file is null when the configured CA file is missing"
  assert_eq "null" "$(json_field "$TMP_ROOT/mcp-config-noca.json" ca_fingerprint)" "mcp config ca_fingerprint is null when the configured CA file is missing"
fi

# PAT / 配置错误：退出 2，中文错误 + setup 下一步，stdout 为空。
cp "$ROOT_DIR/data/secrets/pat.txt" "$DIR/pat.bak"
rm -f "$ROOT_DIR/data/secrets/pat.txt"
run_entry "$ROOT_DIR" mcp config --json
assert_eq "2" "$RUN_RC" "mcp config without PAT exits 2"
assert_eq "" "$RUN_OUT" "mcp config without PAT writes no stdout"
assert_contains "$RUN_ERR" "PAT" "mcp config without PAT explains the missing PAT"
assert_contains "$RUN_ERR" "feedstock-connector setup" "mcp config without PAT points at setup"
run_entry "$ROOT_DIR" mcp config --client
assert_eq "2" "$RUN_RC" "mcp config --client without PAT exits 2"
assert_eq "" "$RUN_OUT" "mcp config --client without PAT writes no stdout"
assert_contains "$RUN_ERR" "PAT" "mcp config --client without PAT explains the missing PAT"
assert_contains "$RUN_ERR" "feedstock-connector setup" "mcp config --client without PAT points at setup"
: >"$ROOT_DIR/data/secrets/pat.txt"
run_entry "$ROOT_DIR" mcp config --json
assert_eq "2" "$RUN_RC" "mcp config with empty PAT exits 2"
assert_contains "$RUN_ERR" "空" "mcp config with empty PAT says it is empty"
printf 'fspat_has internal space\n' >"$ROOT_DIR/data/secrets/pat.txt"
run_entry "$ROOT_DIR" mcp config --json
assert_eq "2" "$RUN_RC" "mcp config with invalid PAT exits 2"
assert_contains "$RUN_ERR" "无效" "mcp config with invalid PAT says it is invalid"
assert_not_contains "$RUN_OUT$RUN_ERR" "fspat_has internal space" "mcp config invalid PAT error does not leak the PAT content"
run_entry "$ROOT_DIR" mcp config --client
assert_eq "2" "$RUN_RC" "mcp config --client with invalid PAT exits 2"
assert_eq "" "$RUN_OUT" "mcp config --client with invalid PAT writes no stdout"
assert_contains "$RUN_ERR" "无效" "mcp config --client with invalid PAT says it is invalid"
assert_not_contains "$RUN_OUT$RUN_ERR" "fspat_has internal space" "mcp config --client invalid PAT error does not leak the PAT content"

# PAT 符号链接：跟随到可读普通文件时接受；悬空链接与指向目录拒绝（与运行时/下载一致）。
printf 'fspat_control_entry_secret_pat_0123456789\n' >"$DIR/pat.real"
rm -f "$ROOT_DIR/data/secrets/pat.txt"
ln -s "$DIR/pat.real" "$ROOT_DIR/data/secrets/pat.txt"
run_entry "$ROOT_DIR" mcp config --json
assert_eq "0" "$RUN_RC" "mcp config accepts a PAT symlink to a readable regular file"
assert_contains "$RUN_OUT" "fspat_control_entry_secret_pat_0123456789" "mcp config reads the PAT through a symlink"
run_entry "$ROOT_DIR" mcp config --client
assert_eq "0" "$RUN_RC" "mcp config --client accepts a PAT symlink to a readable regular file"
assert_contains "$RUN_OUT" "fspat_control_entry_secret_pat_0123456789" "mcp config --client reads the PAT through a symlink"
rm -f "$ROOT_DIR/data/secrets/pat.txt"
ln -s "$DIR/missing-pat.txt" "$ROOT_DIR/data/secrets/pat.txt"
run_entry "$ROOT_DIR" mcp config --json
assert_eq "2" "$RUN_RC" "mcp config rejects a dangling PAT symlink"
assert_contains "$RUN_ERR" "PAT" "dangling PAT symlink error mentions PAT"
rm -f "$ROOT_DIR/data/secrets/pat.txt"
mkdir -p "$ROOT_DIR/data/secrets/pat-dir"
ln -s "$ROOT_DIR/data/secrets/pat-dir" "$ROOT_DIR/data/secrets/pat.txt"
run_entry "$ROOT_DIR" mcp config --json
assert_eq "2" "$RUN_RC" "mcp config rejects a PAT symlink to a directory"
assert_contains "$RUN_ERR" "PAT" "directory PAT symlink error mentions PAT"
rm -rf "$ROOT_DIR/data/secrets/pat.txt" "$ROOT_DIR/data/secrets/pat-dir"
cp "$DIR/pat.bak" "$ROOT_DIR/data/secrets/pat.txt"
mv "$ROOT_DIR/data/connector.json" "$DIR/config.mcp.bak"
run_entry "$ROOT_DIR" mcp config --json
assert_eq "2" "$RUN_RC" "mcp config without config exits 2"
assert_contains "$RUN_ERR" "setup" "mcp config without config points at setup"
run_entry "$ROOT_DIR" mcp config --client
assert_eq "2" "$RUN_RC" "mcp config --client without config exits 2"
assert_eq "" "$RUN_OUT" "mcp config --client without config writes no stdout"
assert_contains "$RUN_ERR" "setup" "mcp config --client without config points at setup"
mv "$DIR/config.mcp.bak" "$ROOT_DIR/data/connector.json"

# --- mcp config：container 形态离线、不启动 Docker/容器；/data CA 映射到宿主路径 ---
DIR="$(new_case_dir)"; ROOT_DIR="$(make_container_install "$DIR")"; STATE="$DIR/docker-state"
export FAKE_DOCKER_STATE="$STATE"; export FAKE_DOCKER_LOG="$DIR/docker.log"; export PATH="$DIR/bin:$PATH"
: >"$FAKE_DOCKER_LOG"
CA_HOST="$ROOT_DIR/data/secrets/ca.crt"
if [ "$HAVE_OPENSSL" -eq 1 ]; then
  openssl req -x509 -newkey rsa:2048 -nodes -keyout "$DIR/ca.key" -out "$CA_HOST" -days 1 -sha256 -subj '/CN=container-mcp-ca' >/dev/null 2>&1
  "$NODE_BIN" -e 'const fs=require("fs");const p=process.argv[1];const j=JSON.parse(fs.readFileSync(p,"utf8"));j.ca_cert_file="/data/secrets/ca.crt";fs.writeFileSync(p,JSON.stringify(j,null,2));' "$ROOT_DIR/data/connector.json"
  CA_EXPECT="$(openssl x509 -in "$CA_HOST" -outform DER 2>/dev/null | sha256sum | awk '{print $1}')"
fi
# 让 Docker 不可用，证明 mcp config 完全离线。
rm -f "$STATE/daemon.ok" "$STATE/image.present"
run_entry "$ROOT_DIR" mcp config --json
assert_eq "0" "$RUN_RC" "container mcp config works offline without Docker"
assert_eq "" "$RUN_ERR" "container mcp config writes nothing to stderr"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/mcp-config-container.json"
assert_valid_json "$TMP_ROOT/mcp-config-container.json" "container mcp config JSON is valid"
assert_eq "http://127.0.0.1:19444/mcp" "$(json_field "$TMP_ROOT/mcp-config-container.json" url)" "container mcp config URL derives the MCP port as listen_port + 1"
assert_eq "$ROOT_DIR/data" "$(json_field "$TMP_ROOT/mcp-config-container.json" data_dir)" "container mcp config data_dir is the host view"
assert_contains "$(json_field "$TMP_ROOT/mcp-config-container.json" instructions)" "容器内数据目录为 /data" "container mcp config explains the /data view"
if [ "$HAVE_OPENSSL" -eq 1 ]; then
  assert_eq "$CA_HOST" "$(json_field "$TMP_ROOT/mcp-config-container.json" ca_file)" "container mcp config maps /data CA path to the host path"
  assert_eq "$CA_EXPECT" "$(json_field "$TMP_ROOT/mcp-config-container.json" ca_fingerprint)" "container mcp config computes the CA fingerprint"
fi
assert_eq "" "$(cat "$FAKE_DOCKER_LOG")" "container mcp config never invokes Docker"
run_entry "$ROOT_DIR" mcp config --client
assert_eq "0" "$RUN_RC" "container mcp config --client works offline without Docker"
assert_eq "" "$RUN_ERR" "container mcp config --client writes nothing to stderr"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/mcp-client-container.json"
assert_valid_json "$TMP_ROOT/mcp-client-container.json" "container mcp config --client JSON is valid"
assert_eq "mcpServers" "$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));process.stdout.write(Object.keys(j).join(","));' "$TMP_ROOT/mcp-client-container.json")" "container mcp config --client exposes only mcpServers at top level"
assert_eq "http://127.0.0.1:19444/mcp" "$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));process.stdout.write(j.mcpServers.feedstock_mcp.url);' "$TMP_ROOT/mcp-client-container.json")" "container mcp config --client URL derives the MCP port as listen_port + 1"
assert_eq "url,headers" "$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));process.stdout.write(Object.keys(j.mcpServers.feedstock_mcp).join(","));' "$TMP_ROOT/mcp-client-container.json")" "container mcp config --client entry has only url and headers"
# 容器形态显式 mcp_listen_port 优先于 listen_port + 1。
cp "$ROOT_DIR/data/connector.json" "$DIR/config.container.bak"
"$NODE_BIN" -e 'const fs=require("fs");const p=process.argv[1];const j=JSON.parse(fs.readFileSync(p,"utf8"));j.mcp_listen_port=19450;fs.writeFileSync(p,JSON.stringify(j,null,2));' "$ROOT_DIR/data/connector.json"
run_entry "$ROOT_DIR" mcp config --client
assert_eq "0" "$RUN_RC" "container mcp config --client with explicit mcp_listen_port exits 0"
assert_eq "http://127.0.0.1:19450/mcp" "$(printf '%s' "$RUN_OUT" | "$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(0,"utf8"));process.stdout.write(j.mcpServers.feedstock_mcp.url);')" "container mcp config --client prefers explicit mcp_listen_port"
cp "$DIR/config.container.bak" "$ROOT_DIR/data/connector.json"
assert_not_contains "$RUN_OUT" '"type"' "container mcp config --client omits type"
assert_not_contains "$RUN_OUT" '"mcp_servers"' "container mcp config --client uses mcpServers only"
assert_eq "" "$(cat "$FAKE_DOCKER_LOG")" "container mcp config --client never invokes Docker"
run_entry "$ROOT_DIR" mcp config
assert_eq "0" "$RUN_RC" "container human mcp config exits 0"
assert_contains "$RUN_OUT" "容器内挂载为 /data" "human container mcp config explains the /data view"
assert_contains "$RUN_OUT" "fspat_control_entry_secret_pat_0123456789" "human container mcp config includes the PAT"

# --- download：standalone（直接由运行时写入宿主目标；stub CLI 验证转发与前置检查）---
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
WORK_DIR="$DIR/work"; mkdir -p "$WORK_DIR"
export FAKE_CLI_ARGS_LOG="$DIR/cli-args.log"; : >"$FAKE_CLI_ARGS_LOG"
run_entry "$ROOT_DIR" start --timeout 10
assert_eq "0" "$RUN_RC" "standalone start for download tests exits 0"

DL_TARGET="$WORK_DIR/report.md"
: >"$FAKE_CLI_ARGS_LOG"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_TARGET" --json
assert_eq "0" "$RUN_RC" "standalone download --json exits 0"
assert_eq "" "$RUN_ERR" "standalone download --json writes nothing to stderr"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/download-standalone.json"
assert_valid_json "$TMP_ROOT/download-standalone.json" "standalone download output is valid JSON"
assert_eq "bytes,content_hash,file_id,path,project_id,sha256" "$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));process.stdout.write(Object.keys(j).sort().join(","));' "$TMP_ROOT/download-standalone.json")" "standalone download JSON exposes the documented fields"
assert_eq "$DL_TARGET" "$(json_field "$TMP_ROOT/download-standalone.json" path)" "standalone download path is the host target"
assert_eq "$DL_PID" "$(json_field "$TMP_ROOT/download-standalone.json" project_id)" "standalone download project_id"
assert_eq "$DL_FID" "$(json_field "$TMP_ROOT/download-standalone.json" file_id)" "standalone download file_id"
assert_eq "fake standalone payload" "$(cat "$DL_TARGET")" "standalone download writes the target via the runtime"
assert_eq "600" "$(stat -c '%a' "$DL_TARGET")" "standalone download target mode is 0600"
CLI_ARGS_TEXT="$(cat "$FAKE_CLI_ARGS_LOG")"
assert_contains "$CLI_ARGS_TEXT" '["download","--config","'"$ROOT_DIR/data/connector.json"'","--project-id","'"$DL_PID"'","--file-id","'"$DL_FID"'","--out","'"$DL_TARGET"'","--json"]' "standalone download forwards the runtime command"
assert_no_secrets "standalone download output" "$RUN_OUT$RUN_ERR"
assert_not_contains "$RUN_OUT$RUN_ERR" "fspat_control_entry_secret_pat_0123456789" "standalone download does not print the PAT"

# 人读输出：中文摘要与目标路径。
DL_HUMAN="$WORK_DIR/human.md"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_HUMAN"
assert_eq "0" "$RUN_RC" "standalone human download exits 0"
assert_contains "$RUN_OUT" "已下载" "standalone human download prints a Chinese summary"
assert_contains "$RUN_OUT" "$DL_HUMAN" "standalone human download prints the host target path"

# 相对 --out：按控制入口当前工作目录解析并传给运行时绝对路径。
: >"$FAKE_CLI_ARGS_LOG"
RUN_CWD="$WORK_DIR" run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "rel/sub/out.bin" --json
assert_eq "0" "$RUN_RC" "standalone relative --out exits 0"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/download-rel.json"
assert_eq "$WORK_DIR/rel/sub/out.bin" "$(json_field "$TMP_ROOT/download-rel.json" path)" "standalone relative --out resolves against the cwd"
assert_file_exists "$WORK_DIR/rel/sub/out.bin" "standalone relative --out writes the nested target"
assert_contains "$(cat "$FAKE_CLI_ARGS_LOG")" "rel/sub/out.bin" "relative download passes the absolute target to the runtime"

# 目标已存在：未带 --force 在调用运行时前失败；--force 覆盖。
printf 'old content\n' >"$DL_TARGET"
: >"$FAKE_CLI_ARGS_LOG"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_TARGET"
assert_eq "1" "$RUN_RC" "standalone existing target without --force exits 1"
assert_contains "$RUN_ERR" "目标文件已存在" "existing target error is Chinese"
assert_contains "$RUN_ERR" "下一步" "existing target error gives a next step"
assert_contains "$RUN_ERR" "--force" "existing target error suggests --force"
assert_eq "old content" "$(cat "$DL_TARGET")" "existing target is preserved without --force"
assert_not_contains "$(cat "$FAKE_CLI_ARGS_LOG")" '"download"' "existing target rejection does not invoke the runtime"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_TARGET" --force --json
assert_eq "0" "$RUN_RC" "standalone download --force exits 0"
assert_eq "fake standalone payload" "$(cat "$DL_TARGET")" "standalone download --force replaces the target"
assert_contains "$(cat "$FAKE_CLI_ARGS_LOG")" '"--force"' "download --force forwards --force"

# 目标是目录：始终失败，不调用运行时。
DL_DIR_TARGET="$WORK_DIR/a-dir"; mkdir -p "$DL_DIR_TARGET"
: >"$FAKE_CLI_ARGS_LOG"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_DIR_TARGET" --force
assert_eq "1" "$RUN_RC" "standalone download to a directory exits 1"
assert_contains "$RUN_ERR" "目录" "directory target error is Chinese"
assert_not_contains "$(cat "$FAKE_CLI_ARGS_LOG")" '"download"' "directory target rejection does not invoke the runtime"

# 参数错误：退出 2，不调用运行时。
for spec in "download --bogus x" "download --project-id $DL_PID --file-id $DL_FID" "download --project-id not-a-uuid --file-id $DL_FID --out $WORK_DIR/x" "download --project-id $DL_PID --file-id $DL_FID --out $WORK_DIR/dir/"; do
  # shellcheck disable=SC2086
  run_entry "$ROOT_DIR" $spec
  assert_eq "2" "$RUN_RC" "invalid download args exit 2 ($spec)"
  assert_eq "" "$RUN_OUT" "invalid download args write no stdout ($spec)"
done

# 未运行：明确错误 + start 下一步；目标不被写入。
run_entry "$ROOT_DIR" stop
assert_eq "0" "$RUN_RC" "standalone stop for download tests exits 0"
DL_DOWN="$WORK_DIR/down.md"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_DOWN" --json
assert_eq "1" "$RUN_RC" "standalone download while stopped exits 1"
assert_contains "$RUN_ERR" "未运行" "standalone download while stopped says the connector is not running"
assert_contains "$RUN_ERR" "feedstock-connector start" "standalone download while stopped points at start"
assert_file_absent "$DL_DOWN" "standalone download while stopped writes no target"

# 未 setup / PAT 缺失：退出 2，提示 setup；不调用运行时。
run_entry "$ROOT_DIR" start --timeout 10
rm -f "$ROOT_DIR/data/secrets/pat.txt"
: >"$FAKE_CLI_ARGS_LOG"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_DOWN" --json
assert_eq "2" "$RUN_RC" "standalone download without PAT exits 2"
assert_contains "$RUN_ERR" "PAT" "standalone download without PAT explains the missing PAT"
assert_contains "$RUN_ERR" "feedstock-connector setup" "standalone download without PAT points at setup"
assert_not_contains "$(cat "$FAKE_CLI_ARGS_LOG")" '"download"' "standalone download without PAT does not invoke the runtime"
printf 'fspat_control_entry_secret_pat_0123456789\n' >"$ROOT_DIR/data/secrets/pat.txt"
mv "$ROOT_DIR/data/connector.json" "$DIR/config.dl.bak"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_DOWN" --json
assert_eq "2" "$RUN_RC" "standalone download without config exits 2"
assert_contains "$RUN_ERR" "setup" "standalone download without config points at setup"
mv "$DIR/config.dl.bak" "$ROOT_DIR/data/connector.json"

# 全局 CLI --home download 转发（含 --json）。
DL_GLOBAL="$WORK_DIR/global.md"
: >"$FAKE_CLI_ARGS_LOG"
DL_GLOBAL_HOME="$DIR/dl-home"; mkdir -p "$DL_GLOBAL_HOME"
env -i PATH="$PATH" HOME="$DL_GLOBAL_HOME" FAKE_CLI_ARGS_LOG="$FAKE_CLI_ARGS_LOG" bash "$GLOBAL_CLI" --home "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_GLOBAL" --json >"$DIR/dl-global.out" 2>"$DIR/dl-global.err"
DL_GLOBAL_RC=$?
assert_eq "0" "$DL_GLOBAL_RC" "global CLI --home download --json exits 0"
assert_eq "" "$(cat "$DIR/dl-global.err")" "global CLI download writes nothing to stderr"
printf '%s' "$(cat "$DIR/dl-global.out")" >"$TMP_ROOT/download-global.json"
assert_valid_json "$TMP_ROOT/download-global.json" "global CLI download stdout is JSON only"
assert_eq "$DL_GLOBAL" "$(json_field "$TMP_ROOT/download-global.json" path)" "global CLI download reports the host target path"
assert_eq "fake standalone payload" "$(cat "$DL_GLOBAL")" "global CLI download writes the target"
run_entry "$ROOT_DIR" stop >/dev/null 2>&1 || true

# --- download：container（任务临时目录 + 容器取数 + 宿主校验/原子复制/清理）---
DIR="$(new_case_dir)"; ROOT_DIR="$(make_container_install "$DIR")"; STATE="$DIR/docker-state"
export FAKE_DOCKER_STATE="$STATE"; export FAKE_DOCKER_LOG="$DIR/docker.log"; export PATH="$DIR/bin:$PATH"
WORK_DIR="$DIR/work"; mkdir -p "$WORK_DIR"
: >"$FAKE_DOCKER_LOG"
DL_C_TARGET="$WORK_DIR/container-report.md"
DL_CONTENT="container downloaded payload $(printf 'x%.0s' $(seq 1 200))"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_C_TARGET" --json -- FAKE_DOCKER_DOWNLOAD_CONTENT="$DL_CONTENT"
assert_eq "0" "$RUN_RC" "container download --json exits 0"
assert_eq "" "$RUN_ERR" "container download --json writes nothing to stderr"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/download-container.json"
assert_valid_json "$TMP_ROOT/download-container.json" "container download output is valid JSON"
assert_eq "bytes,content_hash,file_id,path,project_id,sha256" "$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));process.stdout.write(Object.keys(j).sort().join(","));' "$TMP_ROOT/download-container.json")" "container download JSON exposes the documented fields"
DL_C_SHA="$(printf '%s' "$DL_CONTENT" | sha256sum | awk '{print $1}')"
DL_C_BYTES="$(printf '%s' "$DL_CONTENT" | wc -c | tr -d ' ')"
assert_eq "$DL_C_TARGET" "$(json_field "$TMP_ROOT/download-container.json" path)" "container download JSON path is the host target"
assert_eq "$DL_PID" "$(json_field "$TMP_ROOT/download-container.json" project_id)" "container download project_id"
assert_eq "$DL_FID" "$(json_field "$TMP_ROOT/download-container.json" file_id)" "container download file_id"
assert_eq "$DL_C_SHA" "$(json_field "$TMP_ROOT/download-container.json" sha256)" "container download sha256 matches the payload"
assert_eq "$DL_C_SHA" "$(json_field "$TMP_ROOT/download-container.json" content_hash)" "container download content_hash matches the payload"
assert_eq "$DL_C_BYTES" "$(json_field "$TMP_ROOT/download-container.json" bytes)" "container download bytes matches the payload"
assert_eq "$DL_CONTENT" "$(cat "$DL_C_TARGET")" "container download copies the payload to the host target"
assert_eq "600" "$(stat -c '%a' "$DL_C_TARGET")" "container download target mode is 0600"
assert_eq "" "$(find "$WORK_DIR" -maxdepth 1 -name '.feedstock-download.*' 2>/dev/null)" "container download leaves no host temp file"
assert_eq "" "$(find "$ROOT_DIR/data/.download-tmp" -mindepth 1 -maxdepth 1 2>/dev/null)" "container download cleans its task temp directory"
assert_eq "700" "$(stat -c '%a' "$ROOT_DIR/data/.download-tmp")" "container download task root is 0700"

DL_DOCKER_LOG="$(cat "$FAKE_DOCKER_LOG")"
DL_TASK_ID="$(printf '%s\n' "$DL_DOCKER_LOG" | sed -n 's#.*--out /data/\.download-tmp/\(task\.[^/]*\)/payload.*#\1#p' | head -n1)"
assert_contains "$DL_DOCKER_LOG" "run --rm --pull=never --network host" "container download runs a one-shot container"
assert_contains "$DL_DOCKER_LOG" "download --config /data/connector.json --project-id $DL_PID --file-id $DL_FID --out /data/.download-tmp/" "container download passes --config /data/connector.json"
assert_contains "$DL_DOCKER_LOG" "/payload --json" "container download asks the runtime for JSON metadata"
assert_contains "$DL_DOCKER_LOG" "-v $ROOT_DIR/data:/data" "container download mounts data/ at /data"
assert_not_contains "$DL_DOCKER_LOG" "$WORK_DIR" "container download does not mount the target directory"
assert_not_contains "$DL_DOCKER_LOG" "container-report.md" "container download does not mount the target file"
assert_not_contains "$DL_DOCKER_LOG" "--direct" "container download does not use --direct"
assert_not_contains "$RUN_OUT$RUN_ERR" "fspat_control_entry_secret_pat_0123456789" "container download output does not leak the PAT"
assert_not_contains "$RUN_OUT$RUN_ERR" "fsc_control_entry_secret_credential_0123456789" "container download output does not leak the credential"
assert_not_contains "$RUN_OUT$RUN_ERR" "/data/.download-tmp" "container download output does not print the container temp path"
if [ -n "$DL_TASK_ID" ]; then
  DL_SNAP_TASK="$(find "$STATE/download-snapshot" -mindepth 1 -maxdepth 1 -type d -name 'task.*' 2>/dev/null | head -n1)"
  assert_file_exists "$DL_SNAP_TASK" "container download creates a task directory under .download-tmp"
  assert_eq "700" "$(stat -c '%a' "$DL_SNAP_TASK" 2>/dev/null || true)" "container download task directory is 0700"
  assert_file_exists "$DL_SNAP_TASK/payload" "container download task directory holds the payload"
  assert_file_exists "$DL_SNAP_TASK/.owner-pid" "container download task directory holds the owner pid marker"
  assert_eq "$DL_CONTENT" "$(cat "$DL_SNAP_TASK/payload" 2>/dev/null || true)" "container download payload content is correct"
else
  fail "container download task id is discoverable from docker args" "docker log: $DL_DOCKER_LOG"
fi

# 人读输出：最终 path 为宿主目标路径，不出现容器临时路径。
DL_C_HUMAN="$WORK_DIR/container-human.md"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_C_HUMAN" -- FAKE_DOCKER_DOWNLOAD_CONTENT="human payload"
assert_eq "0" "$RUN_RC" "container human download exits 0"
assert_contains "$RUN_OUT" "已下载" "container human download prints a Chinese summary"
assert_contains "$RUN_OUT" "$DL_C_HUMAN" "container human download reports the host path"
assert_not_contains "$RUN_OUT" "/data/.download-tmp" "container human download does not report the container path"
assert_eq "human payload" "$(cat "$DL_C_HUMAN")" "container human download writes the host target"
assert_eq "" "$(find "$ROOT_DIR/data/.download-tmp" -mindepth 1 -maxdepth 1 2>/dev/null)" "container human download cleans its task temp directory"

# 目标已存在：未带 --force 在启动容器前失败；--force 覆盖。
printf 'old target\n' >"$DL_C_TARGET"
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_C_TARGET"
assert_eq "1" "$RUN_RC" "container existing target without --force exits 1"
assert_contains "$RUN_ERR" "目标文件已存在" "container existing target error is Chinese"
assert_eq "old target" "$(cat "$DL_C_TARGET")" "container existing target is preserved"
assert_not_contains "$(cat "$FAKE_DOCKER_LOG")" "download --config" "container existing target rejection starts no download container"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_C_TARGET" --force --json -- FAKE_DOCKER_DOWNLOAD_CONTENT="forced payload"
assert_eq "0" "$RUN_RC" "container download --force exits 0"
assert_eq "forced payload" "$(cat "$DL_C_TARGET")" "container download --force replaces the target"

# 符号链接目标：未带 --force 失败；--force 只替换链接本身，不写穿到真实文件。
DL_REAL="$WORK_DIR/real.txt"; printf 'real content\n' >"$DL_REAL"
DL_LINK="$WORK_DIR/link.txt"; ln -s "$DL_REAL" "$DL_LINK"
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_LINK"
assert_eq "1" "$RUN_RC" "container symlink target without --force exits 1"
assert_contains "$RUN_ERR" "目标文件已存在" "container symlink target error says it exists"
assert_eq "symlink" "$(if [ -L "$DL_LINK" ]; then printf symlink; else printf file; fi)" "container symlink target stays a symlink without --force"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_LINK" --force --json -- FAKE_DOCKER_DOWNLOAD_CONTENT="link payload"
assert_eq "0" "$RUN_RC" "container symlink target with --force exits 0"
assert_eq "file" "$(if [ -L "$DL_LINK" ]; then printf symlink; else printf file; fi)" "container --force replaces the symlink itself"
assert_eq "link payload" "$(cat "$DL_LINK")" "container --force writes the new content to the target path"
assert_eq "real content" "$(cat "$DL_REAL")" "container --force never writes through the symlink to the real file"

# 目标为目录：启动容器前失败。
DL_C_DIR="$WORK_DIR/dir-target"; mkdir -p "$DL_C_DIR"
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_C_DIR" --force
assert_eq "1" "$RUN_RC" "container download to a directory exits 1"
assert_contains "$RUN_ERR" "目录" "container directory target error is Chinese"
assert_not_contains "$(cat "$FAKE_DOCKER_LOG")" "download --config" "container directory target starts no download container"

# 容器失败：透传退出码，清理任务目录，不写目标。
: >"$FAKE_DOCKER_LOG"
DL_FAIL_TARGET="$WORK_DIR/fail.md"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_FAIL_TARGET" --json -- FAKE_DOCKER_DOWNLOAD_EXIT=7
assert_eq "7" "$RUN_RC" "container download propagates the container exit code"
assert_file_absent "$DL_FAIL_TARGET" "failed container download leaves no target"
assert_eq "" "$(find "$ROOT_DIR/data/.download-tmp" -mindepth 1 -maxdepth 1 2>/dev/null)" "failed container download cleans its task temp directory"

# 结果哈希不符（宿主机校验）：失败、保留旧目标、清理临时文件与任务目录。
printf 'keep old target\n' >"$DL_FAIL_TARGET"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_FAIL_TARGET" --force --json -- FAKE_DOCKER_DOWNLOAD_SHA=0000000000000000000000000000000000000000000000000000000000000000
assert_eq "1" "$RUN_RC" "container download with mismatched payload hash exits 1"
assert_contains "$RUN_ERR" "校验失败" "container hash mismatch error is Chinese"
assert_eq "keep old target" "$(cat "$DL_FAIL_TARGET")" "container hash mismatch preserves the old target"
assert_eq "" "$(find "$WORK_DIR" -maxdepth 1 -name '.feedstock-download.*' 2>/dev/null)" "container hash mismatch cleans the host temp file"
assert_eq "" "$(find "$ROOT_DIR/data/.download-tmp" -mindepth 1 -maxdepth 1 2>/dev/null)" "container hash mismatch cleans the task temp directory"

# 容器未生成 payload：失败并清理。
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$WORK_DIR/no-payload.md" --json -- FAKE_DOCKER_DOWNLOAD_NO_PAYLOAD=1
assert_eq "1" "$RUN_RC" "container download without a payload exits 1"
assert_contains "$RUN_ERR" "未生成" "missing payload error is Chinese"
assert_file_absent "$WORK_DIR/no-payload.md" "missing payload leaves no target"
assert_eq "" "$(find "$ROOT_DIR/data/.download-tmp" -mindepth 1 -maxdepth 1 2>/dev/null)" "missing payload cleans the task temp directory"

# 连接器未运行：明确错误 + start 下一步，不启动下载容器。
printf 'stopped\n' >"$STATE/container.state"
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$WORK_DIR/stopped.md" --json
assert_eq "1" "$RUN_RC" "container download while stopped exits 1"
assert_contains "$RUN_ERR" "未运行" "container download while stopped says the connector is not running"
assert_contains "$RUN_ERR" "feedstock-connector start" "container download while stopped points at start"
assert_not_contains "$(cat "$FAKE_DOCKER_LOG")" "download --config" "stopped container download starts no download container"
printf 'running\n' >"$STATE/container.state"

# 未 setup / PAT 缺失：退出 2，提示 setup，不启动下载容器。
rm -f "$ROOT_DIR/data/secrets/pat.txt"
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$WORK_DIR/no-pat.md" --json
assert_eq "2" "$RUN_RC" "container download without PAT exits 2"
assert_contains "$RUN_ERR" "PAT" "container download without PAT explains the missing PAT"
assert_contains "$RUN_ERR" "feedstock-connector setup" "container download without PAT points at setup"
assert_not_contains "$(cat "$FAKE_DOCKER_LOG")" "download --config" "container download without PAT starts no download container"
printf 'fspat_control_entry_secret_pat_0123456789\n' >"$ROOT_DIR/data/secrets/pat.txt"
mv "$ROOT_DIR/data/connector.json" "$DIR/config.dl.bak"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$WORK_DIR/no-config.md" --json
assert_eq "2" "$RUN_RC" "container download without config exits 2"
assert_contains "$RUN_ERR" "setup" "container download without config points at setup"
mv "$DIR/config.dl.bak" "$ROOT_DIR/data/connector.json"

# 参数错误：退出 2，不启动容器。
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$WORK_DIR/dir/" --json
assert_eq "2" "$RUN_RC" "container download with a directory-like --out exits 2"
assert_contains "$RUN_ERR" "文件路径" "container invalid --out is rejected"
assert_not_contains "$(cat "$FAKE_DOCKER_LOG")" "download --config" "invalid container --out starts no download container"

# 中断清理：容器运行中收到 TERM，trap 清理任务临时目录、不写目标。
DL_BG_OUT="$DIR/bg-download.out"; DL_BG_ERR="$DIR/bg-download.err"
DL_BG_TARGET="$WORK_DIR/interrupted.md"
rm -rf "$STATE/download-snapshot"
( cd "$DIR" && exec env -i PATH="$PATH" HOME="$TEST_HOME" XDG_CONFIG_HOME="$TEST_HOME/.config" \
    TMPDIR="${TMPDIR:-/tmp}" DOCKER_CONFIG="$TEST_HOME/.docker" LANG=C.utf8 \
    FAKE_DOCKER_LOG="$FAKE_DOCKER_LOG" FAKE_DOCKER_STATE="$STATE" \
    FAKE_DOCKER_DOWNLOAD_SLEEP=3 \
    bash "$ROOT_DIR/connector.sh" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_BG_TARGET" --json ) >"$DL_BG_OUT" 2>"$DL_BG_ERR" &
DL_BG_PID=$!
DL_BG_STARTED=0
for _ in $(seq 1 100); do
  if find "$STATE/download-snapshot" -mindepth 1 -maxdepth 1 -type d -name 'task.*' 2>/dev/null | grep -q .; then
    DL_BG_STARTED=1
    break
  fi
  sleep 0.05
done
assert_eq "1" "$DL_BG_STARTED" "interrupted container download reaches the download container with a task directory"
kill -TERM "$DL_BG_PID" 2>/dev/null || true
wait "$DL_BG_PID" 2>/dev/null
DL_BG_RC=$?
if [ "$DL_BG_RC" -ne 0 ]; then pass "interrupted container download exits non-zero"; else fail "interrupted container download exits non-zero" "exit 0"; fi
assert_eq "" "$(find "$ROOT_DIR/data/.download-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)" "interrupted container download cleans its task temp directory"
assert_file_absent "$DL_BG_TARGET" "interrupted container download writes no target"

# 陈旧 .download-tmp 清理：与 .ingest-tmp 同策略（存活持有进程/未超时保留；1 小时以上删除）。
DL_TMP_ROOT="$ROOT_DIR/data/.download-tmp"
mkdir -p "$DL_TMP_ROOT/task.old" "$DL_TMP_ROOT/task.live" "$DL_TMP_ROOT/task.recent" "$DL_TMP_ROOT/task.nopid"
printf '999999\n' >"$DL_TMP_ROOT/task.old/.owner-pid"
printf '%s\n' "$$" >"$DL_TMP_ROOT/task.live/.owner-pid"
printf '999999\n' >"$DL_TMP_ROOT/task.recent/.owner-pid"
printf 'old\n' >"$DL_TMP_ROOT/task.old/payload"
printf 'live\n' >"$DL_TMP_ROOT/task.live/payload"
printf 'recent\n' >"$DL_TMP_ROOT/task.recent/payload"
printf 'nopid\n' >"$DL_TMP_ROOT/task.nopid/payload"
touch -d '2 hours ago' "$DL_TMP_ROOT/task.old" "$DL_TMP_ROOT/task.live" "$DL_TMP_ROOT/task.nopid"
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" start --timeout 10
assert_eq "0" "$RUN_RC" "container start with stale .download-tmp exits 0"
assert_file_absent "$DL_TMP_ROOT/task.old" "start removes an old download task directory whose owner pid is gone"
assert_file_absent "$DL_TMP_ROOT/task.nopid" "start removes an old download task directory without an owner pid marker"
assert_file_exists "$DL_TMP_ROOT/task.live" "start keeps an old download task directory whose owner pid is still alive"
assert_file_exists "$DL_TMP_ROOT/task.recent" "start keeps a recent download task directory even when its owner pid is gone"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "stale download cleanup preserves other data files"
mkdir -p "$DL_TMP_ROOT/task.old2"
printf '999999\n' >"$DL_TMP_ROOT/task.old2/.owner-pid"
printf 'old2\n' >"$DL_TMP_ROOT/task.old2/payload"
touch -d '2 hours ago' "$DL_TMP_ROOT/task.old2"
: >"$FAKE_DOCKER_LOG"
run_entry "$ROOT_DIR" setup --non-interactive --username alice
assert_eq "0" "$RUN_RC" "container setup with stale .download-tmp exits 0"
assert_file_absent "$DL_TMP_ROOT/task.old2" "setup removes an old abandoned download task directory"
assert_file_exists "$DL_TMP_ROOT/task.live" "setup keeps a download task directory whose owner pid is still alive"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "setup stale download cleanup preserves other data files"
rm -rf "$DL_TMP_ROOT/task.live" "$DL_TMP_ROOT/task.recent"

# root 安装：任务目录与标记 chown 给容器 UID（CONNECTOR_UID），任务目录 0700。
CHOWN_CASE="$DIR/chown-dl"; CHOWN_ROOT="$(make_container_install "$CHOWN_CASE")"
CHOWN_STATE="$CHOWN_CASE/docker-state"
sed -i 's/^HOST_UID=.*/HOST_UID=0/; s/^HOST_GID=.*/HOST_GID=0/; s/^CONNECTOR_UID=.*/CONNECTOR_UID=10001/' "$CHOWN_ROOT/install.env"
sed -i 's/^HOST_GID=.*/HOST_GID=0/; s/^CONNECTOR_UID=.*/CONNECTOR_UID=10001/' "$CHOWN_ROOT/connector.env"
CHOWN_BIN="$CHOWN_CASE/chown-bin"; mkdir -p "$CHOWN_BIN"; CHOWN_LOG="$CHOWN_CASE/chown.log"
cat >"$CHOWN_BIN/chown" <<'FAKE_CHOWN'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "${CHOWN_LOG:?}"
exit 0
FAKE_CHOWN
chmod 0755 "$CHOWN_BIN/chown"
CHOWN_WORK="$CHOWN_CASE/work"; mkdir -p "$CHOWN_WORK"
PATH="$CHOWN_BIN:$PATH" run_entry "$CHOWN_ROOT" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$CHOWN_WORK/chown.md" --json -- \
  CHOWN_LOG="$CHOWN_LOG" FAKE_DOCKER_LOG="$CHOWN_CASE/docker.log" FAKE_DOCKER_STATE="$CHOWN_STATE" FAKE_DOCKER_DOWNLOAD_CONTENT="chown payload"
assert_eq "0" "$RUN_RC" "root-install container download exits 0"
assert_eq "chown payload" "$(cat "$CHOWN_WORK/chown.md")" "root-install container download writes the target"
CHOWN_TEXT="$(cat "$CHOWN_LOG" 2>/dev/null || true)"
assert_contains "$CHOWN_TEXT" "10001:0 -- $CHOWN_ROOT/data/.download-tmp" "root install chowns the .download-tmp root to the container uid"
assert_contains "$CHOWN_TEXT" "10001:0 -- $CHOWN_ROOT/data/.download-tmp/task." "root install chowns the download task directory to the container uid"
assert_contains "$CHOWN_TEXT" ".owner-pid" "root install chowns the owner pid marker"
assert_eq "700" "$(stat -c '%a' "$CHOWN_ROOT/data/.download-tmp" 2>/dev/null || true)" "root install .download-tmp is 0700"
assert_eq "" "$(find "$CHOWN_ROOT/data/.download-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)" "root-install download task temp directory is cleaned after success"
assert_no_secrets "root-install container download output" "$RUN_OUT$RUN_ERR"
PATH="$ORIG_PATH"; export PATH
unset FAKE_DOCKER_STATE FAKE_DOCKER_LOG FAKE_CLI_ARGS_LOG 2>/dev/null || true

# ===========================================================================
# 7.5 ca download / ca trust（宿主侧执行；不要求连接器运行）
# ===========================================================================
CA_DIR="$TMP_ROOT/ca"; mkdir -p "$CA_DIR"
CA_CASE_SEQ=0
CA_CASE_DIR=""
next_ca_case() { CA_CASE_SEQ=$((CA_CASE_SEQ + 1)); CA_CASE_DIR="$CA_DIR/case-$CA_CASE_SEQ"; mkdir -p "$CA_CASE_DIR"; }
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$CA_DIR/ca.key" -out "$CA_DIR/ca.crt" \
  -days 2 -subj '/CN=Control Entry Test CA' -addext 'basicConstraints=critical,CA:TRUE' >/dev/null 2>&1
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$CA_DIR/other.key" -out "$CA_DIR/other.crt" \
  -days 2 -subj '/CN=Other Control Entry CA' -addext 'basicConstraints=critical,CA:TRUE' >/dev/null 2>&1
CA_FILE="$CA_DIR/ca.crt"
OTHER_CA="$CA_DIR/other.crt"
CA_FP="$(openssl x509 -in "$CA_FILE" -outform DER 2>/dev/null | sha256sum | awk '{print $1}')"
CA_BYTES="$(stat -c '%s' "$CA_FILE")"
CA_FINGERPRINT="${CA_FP:-missing}"
export CA_FILE OTHER_CA CA_FP CA_BYTES CA_FINGERPRINT

make_ca_trust_root() { # dir bundle: ca|other
  local root="$1" which="$2"
  rm -rf "$root"
  mkdir -p "$root/etc/ssl/certs" "$root/usr/local/share/ca-certificates"
  printf 'ID=ubuntu\n' >"$root/etc/os-release"
  if [ "$which" = "ca" ]; then cp "$CA_FILE" "$root/etc/ssl/certs/ca-certificates.crt"; else cp "$OTHER_CA" "$root/etc/ssl/certs/ca-certificates.crt"; fi
}

make_ca_trust_stubs() { # dir
  local dir="$1"
  mkdir -p "$dir"
  cat >"$dir/sudo" <<'SUDO_EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"${FAKE_CA_SUDO_LOG:-/dev/null}"
while [ "${1:-}" = "-n" ]; do shift; done
if [ "${FAKE_CA_SUDO_FAIL:-0}" = "1" ]; then echo "sudo: a password is required" >&2; exit 1; fi
exec "$@"
SUDO_EOF
  cat >"$dir/install" <<'INSTALL_EOF'
#!/usr/bin/env bash
while [ "$#" -gt 0 ]; do
  case "$1" in -m) shift 2 ;; --) shift; break ;; -*) shift ;; *) break ;; esac
done
[ -n "${1:-}" ] && [ -n "${2:-}" ] || exit 1
cp -f -- "$1" "$2"
INSTALL_EOF
  cat >"$dir/update-ca-certificates" <<'UPDATE_EOF'
#!/usr/bin/env bash
root="${CONNECTOR_CA_TRUST_ROOT:-}"
[ -n "$root" ] || exit 0
anchor="$root/usr/local/share/ca-certificates/feedstock-connector-ca.crt"
bundle="$root/etc/ssl/certs/ca-certificates.crt"
[ -f "$anchor" ] || exit 1
cat "$anchor" >>"$bundle"
UPDATE_EOF
  chmod 0755 "$dir/sudo" "$dir/install" "$dir/update-ca-certificates"
}
CA_TRUST_STUB="$CA_DIR/trust-bin"
make_ca_trust_stubs "$CA_TRUST_STUB"
CA_CURL_BIN="$CA_DIR/curl-bin"; mkdir -p "$CA_CURL_BIN"
cat >"$CA_CURL_BIN/curl" <<'CURL_EOF'
#!/usr/bin/env bash
out=""; hdr=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    -D) hdr="$2"; shift 2 ;;
    -o) out="$2"; shift 2 ;;
    --cacert|--max-time|--connect-timeout) shift 2 ;;
    -*) shift ;;
    *) shift ;;
  esac
done
if [ "${FAKE_CA_CURL_FAIL:-0}" = "1" ]; then exit 1; fi
[ -n "$out" ] && cp -f -- "${FAKE_CA_BODY:?}" "$out"
if [ -n "$hdr" ]; then printf 'X-Feedstock-CA-SHA256: %s\n' "${FAKE_CA_HEADER:-}" >"$hdr"; fi
exit 0
CURL_EOF
chmod 0755 "$CA_CURL_BIN/curl"

# --- 本地 CA：ca download（默认/--out/--json/--force/符号链接/不要求连接器运行）
next_ca_case; DIR="$CA_CASE_DIR"; ROOT_DIR="$(make_standalone_install "$DIR")"
CA_WORK="$DIR/work"; mkdir -p "$CA_WORK"
cp "$CA_FILE" "$ROOT_DIR/data/secrets/ca.crt"
run_entry "$ROOT_DIR" ca --help
assert_eq "0" "$RUN_RC" "ca --help exits 0"
assert_contains "$RUN_OUT" "ca download [--out" "ca --help lists ca download"
assert_contains "$RUN_OUT" "ca trust [--yes]" "ca --help lists ca trust"
assert_contains "$RUN_OUT" "manual_command" "ca --help documents JSON fields"
assert_not_contains "$RUN_OUT$RUN_ERR" "ca status" "ca --help does not advertise ca status"
assert_no_secrets "ca help output" "$RUN_OUT$RUN_ERR"

RUN_CWD="$CA_WORK" run_entry "$ROOT_DIR" ca download
assert_eq "0" "$RUN_RC" "ca download default exits 0 (connector not running)"
DEFAULT_CA_OUT="$CA_WORK/feedstock-deployment-ca.crt"
assert_file_exists "$DEFAULT_CA_OUT" "ca download default writes feedstock-deployment-ca.crt in cwd"
assert_eq "$(cat "$CA_FILE")" "$(cat "$DEFAULT_CA_OUT")" "ca download default writes the instance CA bytes"
assert_eq "644" "$(stat -c '%a' "$DEFAULT_CA_OUT")" "ca download target mode is 0644"
assert_contains "$RUN_OUT" "$CA_FP" "ca download human output shows the CA SHA-256 fingerprint"
assert_contains "$RUN_OUT" "feedstock-connector ca trust" "ca download human output points at ca trust"
assert_no_secrets "ca download human output" "$RUN_OUT$RUN_ERR"
assert_not_contains "$RUN_OUT$RUN_ERR" "fspat_control_entry_secret_pat_0123456789" "ca download never prints the PAT"
assert_eq "" "$(cat "$FAKE_DOCKER_LOG" 2>/dev/null || true)" "ca download never invokes Docker"

# 已存在默认失败（退出 1），--force 覆盖。
printf 'keep-target\n' >"$DEFAULT_CA_OUT"
RUN_CWD="$CA_WORK" run_entry "$ROOT_DIR" ca download
assert_eq "1" "$RUN_RC" "ca download fails when target exists without --force"
assert_contains "$RUN_ERR" "已存在" "ca download existing target error"
assert_contains "$RUN_ERR" "--force" "ca download existing target points at --force"
assert_eq "keep-target" "$(cat "$DEFAULT_CA_OUT")" "ca download failure leaves existing target untouched"

# --out 精确路径 + 父目录自动创建 + --json 字段/顺序。
NESTED_OUT="$CA_WORK/nested/deep/exported-ca.crt"
run_entry "$ROOT_DIR" ca download --out "$NESTED_OUT" --json
assert_eq "0" "$RUN_RC" "ca download --out --json exits 0"
assert_eq "" "$RUN_ERR" "ca download --json writes nothing to stderr"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/ca-download.json"
assert_valid_json "$TMP_ROOT/ca-download.json" "ca download --json output is valid JSON"
assert_eq "ca_file,sha256,source,bytes" "$(json_keys "$TMP_ROOT/ca-download.json")" "ca download JSON field order"
assert_eq "$NESTED_OUT" "$(json_field "$TMP_ROOT/ca-download.json" ca_file)" "ca download --out resolves to an absolute exact path"
assert_eq "$CA_FP" "$(json_field "$TMP_ROOT/ca-download.json" sha256)" "ca download JSON sha256 is the certificate fingerprint"
assert_eq "instance" "$(json_field "$TMP_ROOT/ca-download.json" source)" "ca download local source is instance"
assert_eq "$CA_BYTES" "$(json_field "$TMP_ROOT/ca-download.json" bytes)" "ca download JSON bytes matches CA file size"
assert_file_exists "$NESTED_OUT" "ca download --out creates parent directories"
assert_no_secrets "ca download --json output" "$RUN_OUT$RUN_ERR"

# --force 覆盖符号链接目标：替换链接本身，不写穿链接指向的文件。
VICTIM="$CA_WORK/victim.txt"; printf 'victim-content\n' >"$VICTIM"
LINK_OUT="$CA_WORK/ca-link.crt"; ln -s "$VICTIM" "$LINK_OUT"
run_entry "$ROOT_DIR" ca download --out "$LINK_OUT"
assert_eq "1" "$RUN_RC" "ca download fails when target is an existing symlink without --force"
assert_eq "victim-content" "$(cat "$VICTIM")" "failed symlink overwrite leaves victim untouched"
run_entry "$ROOT_DIR" ca download --out "$LINK_OUT" --force
assert_eq "0" "$RUN_RC" "ca download --force replaces a symlink target"
assert_file_exists "$LINK_OUT" "ca download --force writes target"
if [ -L "$LINK_OUT" ]; then fail "ca download --force does not write through symlink" "target is still a symlink"; else pass "ca download --force replaces the symlink itself"; fi
assert_eq "$(cat "$CA_FILE")" "$(cat "$LINK_OUT")" "ca download --force target contains the CA bytes"
assert_eq "victim-content" "$(cat "$VICTIM")" "ca download --force does not write through the symlink to the victim"

# 拒绝把实例 CA 自身作为目标。
run_entry "$ROOT_DIR" ca download --out "$ROOT_DIR/data/secrets/ca.crt" --force
assert_eq "1" "$RUN_RC" "ca download refuses to overwrite the instance CA"
assert_eq "$CA_FP" "$(openssl x509 -in "$ROOT_DIR/data/secrets/ca.crt" -outform DER 2>/dev/null | sha256sum | awk '{print $1}')" "refused overwrite leaves instance CA intact"

# 用法/未配置实例/未知子命令/非法参数。
run_entry "$ROOT_DIR" ca download --bogus
assert_eq "2" "$RUN_RC" "ca download rejects unknown options"
run_entry "$ROOT_DIR" ca trust --bogus
assert_eq "2" "$RUN_RC" "ca trust rejects unknown options"
run_entry "$ROOT_DIR" ca status
assert_eq "2" "$RUN_RC" "ca status is not provided (usage error)"
assert_contains "$RUN_ERR" "未知子命令" "ca unknown subcommand is explained"
next_ca_case; DIR="$CA_CASE_DIR"; ROOT_BAD="$(make_standalone_install "$DIR")"
rm -f "$ROOT_BAD/data/connector.json"
run_entry "$ROOT_BAD" ca download
assert_eq "2" "$RUN_RC" "ca download without setup exits 2"
assert_contains "$RUN_ERR" "尚未完成 setup" "ca download without setup explains the missing config"
run_entry "$ROOT_BAD" ca trust
assert_eq "2" "$RUN_RC" "ca trust without setup exits 2"

# --- 本地 CA 缺失时从中心 GET /api/v1/ca 获取（fake curl；TLS 由实例 CA/系统信任校验）
next_ca_case; DIR="$CA_CASE_DIR"; ROOT_CENTER="$(make_standalone_install "$DIR")"
CA_CENTER_WORK="$DIR/work"; mkdir -p "$CA_CENTER_WORK"
CENTER_OUT="$CA_CENTER_WORK/from-center.crt"
run_entry "$ROOT_CENTER" ca download --out "$CENTER_OUT" --json -- \
  PATH="$CA_CURL_BIN:$ORIG_PATH" FAKE_CA_BODY="$CA_FILE" FAKE_CA_HEADER="$CA_FP"
assert_eq "0" "$RUN_RC" "ca download fetches from center when local CA is missing"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/ca-download-center.json"
assert_valid_json "$TMP_ROOT/ca-download-center.json" "center ca download JSON is valid"
assert_eq "center" "$(json_field "$TMP_ROOT/ca-download-center.json" source)" "center ca download reports source=center"
assert_eq "$CA_FP" "$(json_field "$TMP_ROOT/ca-download-center.json" sha256)" "center ca download fingerprint matches response cert"
assert_eq "$CA_BYTES" "$(json_field "$TMP_ROOT/ca-download-center.json" bytes)" "center ca download bytes matches response cert size"
assert_eq "$(cat "$CA_FILE")" "$(cat "$CENTER_OUT")" "center ca download writes the fetched cert"
assert_not_contains "$RUN_OUT$RUN_ERR" "PRIVATE KEY" "center ca download output never includes key material"

# 响应头与响应体指纹不一致：拒绝信任（退出 2），不落盘。
BAD_OUT="$CA_CENTER_WORK/bad-header.crt"
run_entry "$ROOT_CENTER" ca download --out "$BAD_OUT" -- \
  PATH="$CA_CURL_BIN:$ORIG_PATH" FAKE_CA_BODY="$CA_FILE" FAKE_CA_HEADER="$(printf '0%.0s' $(seq 1 64))"
assert_eq "2" "$RUN_RC" "ca download rejects a mismatched CA fingerprint header"
assert_contains "$RUN_ERR" "指纹" "mismatched header error mentions fingerprint verification"
assert_file_absent "$BAD_OUT" "mismatched header does not write a target file"

# 缺少指纹响应头：拒绝。
MISSING_HDR_OUT="$CA_CENTER_WORK/missing-header.crt"
run_entry "$ROOT_CENTER" ca download --out "$MISSING_HDR_OUT" -- \
  PATH="$CA_CURL_BIN:$ORIG_PATH" FAKE_CA_BODY="$CA_FILE" FAKE_CA_HEADER=""
assert_eq "2" "$RUN_RC" "ca download rejects a missing CA fingerprint header"
assert_file_absent "$MISSING_HDR_OUT" "missing header does not write a target file"

# 响应体含私钥标记：拒绝。
PRIV_BODY="$CA_DIR/private-body.txt"
printf '%s\n' '-----BEGIN PRIVATE KEY-----' 'not-a-real-key' '-----END PRIVATE KEY-----' >"$PRIV_BODY"
PRIV_OUT="$CA_CENTER_WORK/private-body.crt"
run_entry "$ROOT_CENTER" ca download --out "$PRIV_OUT" -- \
  PATH="$CA_CURL_BIN:$ORIG_PATH" FAKE_CA_BODY="$PRIV_BODY" FAKE_CA_HEADER="$CA_FP"
assert_eq "2" "$RUN_RC" "ca download rejects a response body containing private key material"
assert_contains "$RUN_ERR" "私钥" "private key response error mentions private key material"
assert_file_absent "$PRIV_OUT" "private key response does not write a target file"

# 中心不可达/TLS 校验失败：退出 2，不落盘。
FAIL_OUT="$CA_CENTER_WORK/center-fail.crt"
run_entry "$ROOT_CENTER" ca download --out "$FAIL_OUT" -- \
  PATH="$CA_CURL_BIN:$ORIG_PATH" FAKE_CA_BODY="$CA_FILE" FAKE_CA_HEADER="$CA_FP" FAKE_CA_CURL_FAIL=1
assert_eq "2" "$RUN_RC" "ca download fails cleanly when center is unreachable"
assert_contains "$RUN_ERR" "从中心获取部署 CA 失败" "center failure error is explicit"
assert_file_absent "$FAIL_OUT" "center failure does not write a target file"

# --- ca trust：已信任（不提示/不修改/不调用 sudo）
CA_ROOT_CA="$CA_DIR/root-trusted"; make_ca_trust_root "$CA_ROOT_CA" ca
CA_SUDO_LOG="$CA_DIR/sudo.log"; : >"$CA_SUDO_LOG"
run_entry "$ROOT_DIR" ca trust --json -- \
  PATH="$CA_TRUST_STUB:$ORIG_PATH" CONNECTOR_CA_TRUST_ROOT="$CA_ROOT_CA" CONNECTOR_CA_TRUST_EUID=1000 \
  FAKE_CA_SUDO_LOG="$CA_SUDO_LOG" FAKE_CA_SUDO_FAIL=0
assert_eq "0" "$RUN_RC" "ca trust on an already trusted CA exits 0"
assert_eq "" "$RUN_ERR" "ca trust --json writes nothing to stderr on success"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/ca-trust-already.json"
assert_valid_json "$TMP_ROOT/ca-trust-already.json" "ca trust --json output is valid JSON"
assert_eq "ca_file,ca_fingerprint,platform,trusted,action,store,manual_command,message" "$(json_keys "$TMP_ROOT/ca-trust-already.json")" "ca trust JSON field order"
assert_eq "$ROOT_DIR/data/secrets/ca.crt" "$(json_field "$TMP_ROOT/ca-trust-already.json" ca_file)" "ca trust JSON ca_file is the instance CA path"
assert_eq "$CA_FP" "$(json_field "$TMP_ROOT/ca-trust-already.json" ca_fingerprint)" "ca trust JSON fingerprint"
assert_eq "linux" "$(json_field "$TMP_ROOT/ca-trust-already.json" platform)" "ca trust JSON platform is linux"
assert_eq "true" "$(json_field "$TMP_ROOT/ca-trust-already.json" trusted)" "ca trust JSON trusted=true"
assert_eq "already_trusted" "$(json_field "$TMP_ROOT/ca-trust-already.json" action)" "ca trust already trusted action"
assert_eq "$CA_ROOT_CA/usr/local/share/ca-certificates/feedstock-connector-ca.crt" "$(json_field "$TMP_ROOT/ca-trust-already.json" store)" "ca trust JSON store is the anchor path"
assert_eq "null" "$(json_field "$TMP_ROOT/ca-trust-already.json" manual_command)" "ca trust already trusted manual_command is null"
assert_contains "$(json_field "$TMP_ROOT/ca-trust-already.json" message)" "无需安装" "ca trust already trusted message"
assert_eq "" "$(cat "$CA_SUDO_LOG")" "ca trust already trusted never invokes sudo"
assert_no_secrets "ca trust already trusted output" "$RUN_OUT$RUN_ERR"

run_entry "$ROOT_DIR" ca trust -- PATH="$CA_TRUST_STUB:$ORIG_PATH" CONNECTOR_CA_TRUST_ROOT="$CA_ROOT_CA" CONNECTOR_CA_TRUST_EUID=1000 FAKE_CA_SUDO_LOG="$CA_SUDO_LOG"
assert_eq "0" "$RUN_RC" "ca trust human already trusted exits 0"
assert_contains "$RUN_OUT" "已受系统信任" "ca trust human already trusted message"
assert_contains "$RUN_OUT" "无需安装" "ca trust human already trusted says no installation needed"
assert_not_contains "$RUN_OUT$RUN_ERR" "是否" "ca trust already trusted does not prompt"

# --- ca trust：未信任 + 非 TTY 且未加 --yes：不等待输入，退出 2 并提示 --yes
CA_ROOT_UNTRUSTED="$CA_DIR/root-untrusted"; make_ca_trust_root "$CA_ROOT_UNTRUSTED" other
: >"$CA_SUDO_LOG"
run_entry "$ROOT_DIR" ca trust --json -- \
  PATH="$CA_TRUST_STUB:$ORIG_PATH" CONNECTOR_CA_TRUST_ROOT="$CA_ROOT_UNTRUSTED" CONNECTOR_CA_TRUST_EUID=1000 FAKE_CA_SUDO_LOG="$CA_SUDO_LOG"
assert_eq "2" "$RUN_RC" "ca trust non-TTY without --yes exits 2"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/ca-trust-notty.json"
assert_valid_json "$TMP_ROOT/ca-trust-notty.json" "ca trust non-TTY failure still emits JSON"
assert_eq "failed" "$(json_field "$TMP_ROOT/ca-trust-notty.json" action)" "ca trust non-TTY action=failed"
assert_eq "false" "$(json_field "$TMP_ROOT/ca-trust-notty.json" trusted)" "ca trust non-TTY trusted=false"
assert_contains "$(json_field "$TMP_ROOT/ca-trust-notty.json" manual_command)" "sudo install -m 0644" "ca trust non-TTY JSON provides manual command"
assert_contains "$(json_field "$TMP_ROOT/ca-trust-notty.json" message)" "--yes" "ca trust non-TTY message points at --yes"
assert_eq "" "$(cat "$CA_SUDO_LOG")" "ca trust non-TTY without --yes never invokes sudo"
assert_file_absent "$CA_ROOT_UNTRUSTED/usr/local/share/ca-certificates/feedstock-connector-ca.crt" "ca trust non-TTY without --yes does not install"

run_entry "$ROOT_DIR" ca trust -- PATH="$CA_TRUST_STUB:$ORIG_PATH" CONNECTOR_CA_TRUST_ROOT="$CA_ROOT_UNTRUSTED" CONNECTOR_CA_TRUST_EUID=1000 FAKE_CA_SUDO_LOG="$CA_SUDO_LOG"
assert_eq "2" "$RUN_RC" "ca trust human non-TTY without --yes exits 2"
assert_contains "$RUN_ERR" "--yes" "ca trust human non-TTY hint mentions --yes"
assert_contains "$RUN_ERR" "手工命令" "ca trust human non-TTY hint shows the manual command"
assert_no_secrets "ca trust non-TTY output" "$RUN_OUT$RUN_ERR"

# --- ca trust --yes：非 root 以 sudo -n 安装并复检；install.env 记录状态
CA_ROOT_INSTALL="$CA_DIR/root-install"; make_ca_trust_root "$CA_ROOT_INSTALL" other
: >"$CA_SUDO_LOG"
run_entry "$ROOT_DIR" ca trust --yes --json -- \
  PATH="$CA_TRUST_STUB:$ORIG_PATH" CONNECTOR_CA_TRUST_ROOT="$CA_ROOT_INSTALL" CONNECTOR_CA_TRUST_EUID=1000 \
  FAKE_CA_SUDO_LOG="$CA_SUDO_LOG" FAKE_CA_SUDO_FAIL=0
assert_eq "0" "$RUN_RC" "ca trust --yes installs the CA and exits 0"
assert_eq "" "$RUN_ERR" "ca trust --yes --json writes nothing to stderr on success"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/ca-trust-installed.json"
assert_valid_json "$TMP_ROOT/ca-trust-installed.json" "ca trust --yes JSON is valid"
assert_eq "installed" "$(json_field "$TMP_ROOT/ca-trust-installed.json" action)" "ca trust --yes action=installed"
assert_eq "true" "$(json_field "$TMP_ROOT/ca-trust-installed.json" trusted)" "ca trust --yes trusted=true"
assert_eq "null" "$(json_field "$TMP_ROOT/ca-trust-installed.json" manual_command)" "ca trust installed manual_command is null"
assert_contains "$(json_field "$TMP_ROOT/ca-trust-installed.json" store)" "feedstock-connector-ca.crt" "ca trust installed store is the anchor path"
assert_file_exists "$CA_ROOT_INSTALL/usr/local/share/ca-certificates/feedstock-connector-ca.crt" "ca trust --yes writes the anchor file"
assert_eq "$(cat "$CA_FILE")" "$(cat "$CA_ROOT_INSTALL/usr/local/share/ca-certificates/feedstock-connector-ca.crt")" "ca trust --yes anchor content matches CA"
assert_contains "$(cat "$CA_SUDO_LOG")" "-n install -m 0644" "ca trust --yes non-root uses passwordless sudo -n"
assert_eq "installed" "$(grep -m1 '^CA_TRUST_STATE=' "$ROOT_DIR/install.env" | cut -d= -f2-)" "ca trust records CA_TRUST_STATE in install.env"
assert_contains "$(grep -m1 '^CA_TRUST_STORE=' "$ROOT_DIR/install.env" | cut -d= -f2-)" "feedstock-connector-ca.crt" "ca trust records CA_TRUST_STORE in install.env"
assert_no_secrets "ca trust install output" "$RUN_OUT$RUN_ERR"
run_entry "$ROOT_DIR" ca trust --json -- \
  PATH="$CA_TRUST_STUB:$ORIG_PATH" CONNECTOR_CA_TRUST_ROOT="$CA_ROOT_INSTALL" CONNECTOR_CA_TRUST_EUID=1000 FAKE_CA_SUDO_LOG="$CA_SUDO_LOG"
assert_eq "0" "$RUN_RC" "ca trust after install reports already_trusted"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/ca-trust-recheck.json"
assert_eq "already_trusted" "$(json_field "$TMP_ROOT/ca-trust-recheck.json" action)" "ca trust recheck reports already_trusted"

# --- ca trust --yes：sudo -n 失败 -> 退出 1、action=failed、手工命令、不误报
CA_ROOT_FAIL="$CA_DIR/root-fail"; make_ca_trust_root "$CA_ROOT_FAIL" other
: >"$CA_SUDO_LOG"
run_entry "$ROOT_DIR" ca trust --yes --json -- \
  PATH="$CA_TRUST_STUB:$ORIG_PATH" CONNECTOR_CA_TRUST_ROOT="$CA_ROOT_FAIL" CONNECTOR_CA_TRUST_EUID=1000 \
  FAKE_CA_SUDO_LOG="$CA_SUDO_LOG" FAKE_CA_SUDO_FAIL=1
assert_eq "1" "$RUN_RC" "ca trust --yes exits 1 when installation fails"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/ca-trust-failed.json"
assert_valid_json "$TMP_ROOT/ca-trust-failed.json" "ca trust failure JSON is valid"
assert_eq "failed" "$(json_field "$TMP_ROOT/ca-trust-failed.json" action)" "ca trust failure action=failed"
assert_eq "false" "$(json_field "$TMP_ROOT/ca-trust-failed.json" trusted)" "ca trust failure trusted=false"
assert_contains "$(json_field "$TMP_ROOT/ca-trust-failed.json" manual_command)" "sudo install -m 0644" "ca trust failure JSON includes manual command"
assert_contains "$(json_field "$TMP_ROOT/ca-trust-failed.json" message)" "未安装" "ca trust failure message is honest"
assert_file_absent "$CA_ROOT_FAIL/usr/local/share/ca-certificates/feedstock-connector-ca.crt" "ca trust failure does not write anchor"
assert_contains "$(cat "$CA_SUDO_LOG")" "-n install -m 0644" "ca trust failure attempted passwordless sudo -n"
assert_no_secrets "ca trust failure output" "$RUN_OUT$RUN_ERR"
run_entry "$ROOT_DIR" ca trust --yes -- PATH="$CA_TRUST_STUB:$ORIG_PATH" CONNECTOR_CA_TRUST_ROOT="$CA_ROOT_FAIL" CONNECTOR_CA_TRUST_EUID=1000 FAKE_CA_SUDO_LOG="$CA_SUDO_LOG" FAKE_CA_SUDO_FAIL=1
assert_eq "1" "$RUN_RC" "ca trust human failure exits 1"
assert_contains "$RUN_ERR" "手工命令" "ca trust human failure shows the manual command"
assert_contains "$RUN_ERR" "未安装" "ca trust human failure reports not installed"

# --- ca trust 交互确认（PTY）：默认回车=是；输入 n=取消；交互态允许 sudo 提示密码
CA_ROOT_PTY="$CA_DIR/root-pty"; make_ca_trust_root "$CA_ROOT_PTY" other
: >"$CA_SUDO_LOG"
PTY_OUT="$(cd "$CA_WORK" && printf '\n' | env -i PATH="$CA_TRUST_STUB:$ORIG_PATH" HOME="$TMP_ROOT/home" \
  CONNECTOR_CA_TRUST_ROOT="$CA_ROOT_PTY" CONNECTOR_CA_TRUST_EUID=1000 FAKE_CA_SUDO_LOG="$CA_SUDO_LOG" \
  python3 "$PTY_SCRIPT" $'\n' bash "$ROOT_DIR/connector.sh" ca trust 2>&1)"; PTY_RC=$?
assert_eq "0" "$PTY_RC" "interactive ca trust default-yes installs and exits 0"
assert_contains "$PTY_OUT" "[Y/n]" "interactive ca trust prompts with default yes"
assert_contains "$PTY_OUT" "已安装" "interactive ca trust reports installation"
assert_file_exists "$CA_ROOT_PTY/usr/local/share/ca-certificates/feedstock-connector-ca.crt" "interactive ca trust writes the anchor"
assert_contains "$(cat "$CA_SUDO_LOG")" "install -m 0644" "interactive ca trust uses interactive sudo (may prompt password)"
assert_not_contains "$(cat "$CA_SUDO_LOG")" "-n install" "interactive ca trust does not force sudo -n"
assert_no_secrets "interactive ca trust output" "$PTY_OUT"

CA_ROOT_PTY_NO="$CA_DIR/root-pty-no"; make_ca_trust_root "$CA_ROOT_PTY_NO" other
: >"$CA_SUDO_LOG"
PTY_OUT="$(cd "$CA_WORK" && env -i PATH="$CA_TRUST_STUB:$ORIG_PATH" HOME="$TMP_ROOT/home" \
  CONNECTOR_CA_TRUST_ROOT="$CA_ROOT_PTY_NO" CONNECTOR_CA_TRUST_EUID=1000 FAKE_CA_SUDO_LOG="$CA_SUDO_LOG" \
  python3 "$PTY_SCRIPT" $'n\n' bash "$ROOT_DIR/connector.sh" ca trust 2>&1)"; PTY_RC=$?
assert_eq "1" "$PTY_RC" "interactive ca trust answered n exits 1"
assert_contains "$PTY_OUT" "已取消" "interactive ca trust answered n reports cancellation"
assert_contains "$PTY_OUT" "手工命令" "interactive ca trust answered n shows the manual command"
assert_file_absent "$CA_ROOT_PTY_NO/usr/local/share/ca-certificates/feedstock-connector-ca.crt" "interactive ca trust answered n does not install"
assert_eq "" "$(cat "$CA_SUDO_LOG")" "interactive ca trust answered n never invokes sudo"
assert_no_secrets "interactive ca trust cancellation output" "$PTY_OUT"

# --- 缺失本地 CA 时 ca trust 从中心获取（系统信任已就绪场景）：不要求连接器运行
CA_ROOT_CENTER="$CA_DIR/root-center"; make_ca_trust_root "$CA_ROOT_CENTER" ca
next_ca_case; DIR="$CA_CASE_DIR"; ROOT_CENTER_TRUST="$(make_standalone_install "$DIR")"
run_entry "$ROOT_CENTER_TRUST" ca trust --json -- \
  PATH="$CA_CURL_BIN:$ORIG_PATH" FAKE_CA_BODY="$CA_FILE" FAKE_CA_HEADER="$CA_FP" \
  CONNECTOR_CA_TRUST_ROOT="$CA_ROOT_CENTER" CONNECTOR_CA_TRUST_EUID=1000
assert_eq "0" "$RUN_RC" "ca trust fetches center CA and reports already trusted"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/ca-trust-center.json"
assert_valid_json "$TMP_ROOT/ca-trust-center.json" "ca trust center JSON is valid"
assert_eq "already_trusted" "$(json_field "$TMP_ROOT/ca-trust-center.json" action)" "ca trust center action=already_trusted"
assert_eq "$CA_FP" "$(json_field "$TMP_ROOT/ca-trust-center.json" ca_fingerprint)" "ca trust center fingerprint"
assert_no_secrets "ca trust center output" "$RUN_OUT$RUN_ERR"

# --- 缺失本地 CA 时：手工命令与 JSON ca_file 指向 <data>/deployment-ca.crt 稳定副本，进程退出后仍可用
next_ca_case; DIR="$CA_CASE_DIR"; ROOT_CENTER_FAIL="$(make_standalone_install "$DIR")"
CA_ROOT_CENTER_FAIL="$CA_DIR/root-center-fail"; make_ca_trust_root "$CA_ROOT_CENTER_FAIL" other
: >"$CA_SUDO_LOG"
run_entry "$ROOT_CENTER_FAIL" ca trust --yes --json -- \
  PATH="$CA_CURL_BIN:$CA_TRUST_STUB:$ORIG_PATH" FAKE_CA_BODY="$CA_FILE" FAKE_CA_HEADER="$CA_FP" \
  CONNECTOR_CA_TRUST_ROOT="$CA_ROOT_CENTER_FAIL" CONNECTOR_CA_TRUST_EUID=1000 FAKE_CA_SUDO_LOG="$CA_SUDO_LOG" FAKE_CA_SUDO_FAIL=1
assert_eq "1" "$RUN_RC" "ca trust center-fetched CA install failure exits 1"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/ca-trust-center-fail.json"
assert_valid_json "$TMP_ROOT/ca-trust-center-fail.json" "ca trust center-fetch failure JSON is valid"
STABLE_CENTER_CA="$ROOT_CENTER_FAIL/data/deployment-ca.crt"
assert_file_exists "$STABLE_CENTER_CA" "ca trust center fetch persists a stable deployment-ca.crt"
assert_eq "$(cat "$CA_FILE")" "$(cat "$STABLE_CENTER_CA")" "stable deployment-ca.crt matches the center CA bytes"
assert_file_absent "$ROOT_CENTER_FAIL/data/secrets/ca.crt" "ca trust center fetch does not create secrets/ca.crt"
assert_eq "$STABLE_CENTER_CA" "$(json_field "$TMP_ROOT/ca-trust-center-fail.json" ca_file)" "ca trust center-fetch JSON ca_file is the stable path"
CENTER_FAIL_MANUAL="$(json_field "$TMP_ROOT/ca-trust-center-fail.json" manual_command)"
assert_contains "$CENTER_FAIL_MANUAL" "$STABLE_CENTER_CA" "ca trust center-fetch manual command references the stable path"
assert_not_contains "$CENTER_FAIL_MANUAL" "feedstock-ca." "ca trust center-fetch manual command does not reference a temp dir"
assert_eq "not_installed" "$(grep -m1 '^CA_TRUST_STATE=' "$ROOT_CENTER_FAIL/install.env" | cut -d= -f2-)" "ca trust center failure records CA_TRUST_STATE=not_installed"
assert_file_absent "$CA_ROOT_CENTER_FAIL/usr/local/share/ca-certificates/feedstock-connector-ca.crt" "ca trust center failure writes no anchor"
# 手工命令路径可复现：同一文件在重试中可成功安装。
: >"$CA_SUDO_LOG"
run_entry "$ROOT_CENTER_FAIL" ca trust --yes --json -- \
  PATH="$CA_CURL_BIN:$CA_TRUST_STUB:$ORIG_PATH" FAKE_CA_BODY="$CA_FILE" FAKE_CA_HEADER="$CA_FP" \
  CONNECTOR_CA_TRUST_ROOT="$CA_ROOT_CENTER_FAIL" CONNECTOR_CA_TRUST_EUID=1000 FAKE_CA_SUDO_LOG="$CA_SUDO_LOG"
assert_eq "0" "$RUN_RC" "ca trust retry with the stable path installs and exits 0"
assert_eq "$(cat "$CA_FILE")" "$(cat "$CA_ROOT_CENTER_FAIL/usr/local/share/ca-certificates/feedstock-connector-ca.crt")" "retry installs the stable deployment-ca.crt bytes"
assert_no_secrets "ca trust center failure output" "$RUN_OUT$RUN_ERR"

# --- 缺失本地 CA + 非 TTY 无 --yes：退出 2，手工命令同样指向稳定路径
next_ca_case; DIR="$CA_CASE_DIR"; ROOT_CENTER_NOTTY="$(make_standalone_install "$DIR")"
CA_ROOT_CENTER_NOTTY="$CA_DIR/root-center-notty"; make_ca_trust_root "$CA_ROOT_CENTER_NOTTY" other
run_entry "$ROOT_CENTER_NOTTY" ca trust --json -- \
  PATH="$CA_CURL_BIN:$CA_TRUST_STUB:$ORIG_PATH" FAKE_CA_BODY="$CA_FILE" FAKE_CA_HEADER="$CA_FP" \
  CONNECTOR_CA_TRUST_ROOT="$CA_ROOT_CENTER_NOTTY" CONNECTOR_CA_TRUST_EUID=1000
assert_eq "2" "$RUN_RC" "ca trust center fetch non-TTY without --yes exits 2"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/ca-trust-center-notty.json"
assert_valid_json "$TMP_ROOT/ca-trust-center-notty.json" "ca trust center non-TTY JSON is valid"
STABLE_CENTER_NOTTY="$ROOT_CENTER_NOTTY/data/deployment-ca.crt"
assert_file_exists "$STABLE_CENTER_NOTTY" "center fetch non-TTY still persists the stable CA file"
assert_contains "$(json_field "$TMP_ROOT/ca-trust-center-notty.json" manual_command)" "$STABLE_CENTER_NOTTY" "center non-TTY manual command references the stable path"
assert_not_contains "$(json_field "$TMP_ROOT/ca-trust-center-notty.json" manual_command)" "feedstock-ca." "center non-TTY manual command avoids temp paths"

# --- 交互确认 EOF（Ctrl-D）：不得当作默认“是”，取消退出 1 且不安装
CA_ROOT_EOF="$CA_DIR/root-eof"; make_ca_trust_root "$CA_ROOT_EOF" other
: >"$CA_SUDO_LOG"
PTY_OUT="$(cd "$CA_WORK" && env -i PATH="$CA_TRUST_STUB:$ORIG_PATH" HOME="$TMP_ROOT/home" \
  CONNECTOR_CA_TRUST_ROOT="$CA_ROOT_EOF" CONNECTOR_CA_TRUST_EUID=1000 FAKE_CA_SUDO_LOG="$CA_SUDO_LOG" \
  python3 "$PTY_SCRIPT" $'\x04' bash "$ROOT_DIR/connector.sh" ca trust 2>&1)"; PTY_RC=$?
assert_eq "1" "$PTY_RC" "interactive ca trust EOF exits 1 (not default yes)"
assert_contains "$PTY_OUT" "未读取到确认输入" "interactive ca trust EOF reports cancellation"
assert_contains "$PTY_OUT" "手工命令" "interactive ca trust EOF shows the manual command"
assert_eq "" "$(cat "$CA_SUDO_LOG")" "interactive ca trust EOF never invokes sudo"
assert_file_absent "$CA_ROOT_EOF/usr/local/share/ca-certificates/feedstock-connector-ca.crt" "interactive ca trust EOF does not install"
assert_no_secrets "interactive ca trust EOF output" "$PTY_OUT"

# --- 容器形态：ca 命令在宿主侧执行，不调用 Docker；容器内不执行信任安装
next_ca_case; DIR="$CA_CASE_DIR"; ROOT_CA_CONTAINER="$(make_container_install "$DIR")"
cp "$CA_FILE" "$ROOT_CA_CONTAINER/data/secrets/ca.crt"
CA_ROOT_CONTAINER="$CA_DIR/root-container"; make_ca_trust_root "$CA_ROOT_CONTAINER" other
CA_CONTAINER_DOCKER_LOG="$CA_DIR/container-docker.log"; : >"$CA_CONTAINER_DOCKER_LOG"
: >"$CA_SUDO_LOG"
run_entry "$ROOT_CA_CONTAINER" ca trust --yes --json -- \
  PATH="$CA_TRUST_STUB:$ORIG_PATH" CONNECTOR_CA_TRUST_ROOT="$CA_ROOT_CONTAINER" CONNECTOR_CA_TRUST_EUID=1000 \
  FAKE_CA_SUDO_LOG="$CA_SUDO_LOG" FAKE_CA_SUDO_FAIL=0 FAKE_DOCKER_LOG="$CA_CONTAINER_DOCKER_LOG"
assert_eq "0" "$RUN_RC" "container ca trust installs on the host side"
printf '%s' "$RUN_OUT" >"$TMP_ROOT/ca-trust-container.json"
assert_valid_json "$TMP_ROOT/ca-trust-container.json" "container ca trust JSON is valid"
assert_eq "installed" "$(json_field "$TMP_ROOT/ca-trust-container.json" action)" "container ca trust JSON action=installed"
assert_eq "" "$(cat "$CA_CONTAINER_DOCKER_LOG")" "container ca trust never invokes Docker"
assert_file_exists "$CA_ROOT_CONTAINER/usr/local/share/ca-certificates/feedstock-connector-ca.crt" "container ca trust writes the host anchor"
assert_contains "$(grep -m1 '^CA_TRUST_STATE=' "$ROOT_CA_CONTAINER/install.env" | cut -d= -f2-)" "installed" "container ca trust records CA_TRUST_STATE in install.env"
assert_no_secrets "container ca trust output" "$RUN_OUT$RUN_ERR"

# ===========================================================================
# 8. Global CLI dispatcher + instance control entry integration smoke
# ===========================================================================
GLOBAL_CLI="$GLOBAL_CLI_TMP_DIR/feedstock-connector"
if [ -f "$GLOBAL_CLI" ]; then
  DIR="$(new_case_dir)"
  ROOT_DIR="$(make_standalone_install "$DIR")"
  export FAKE_INSTANCE_ARGS_LOG="$DIR/instance-args.log"
  export FAKE_CLI_ARGS_LOG="$DIR/cli-args.log"
  touch "$FAKE_CLI_ARGS_LOG"
  GLOBAL_HOME="$DIR/home"; mkdir -p "$GLOBAL_HOME"

  GLOBAL_OUT="$(env -i PATH="$PATH" HOME="$GLOBAL_HOME" bash "$GLOBAL_CLI" --home "$ROOT_DIR" status --json 2>"$DIR/global.err")"
  GLOBAL_RC=$?
  assert_eq "0" "$GLOBAL_RC" "global CLI --home status --json exits 0"
  printf '%s' "$GLOBAL_OUT" >"$TMP_ROOT/global-status.json"
  assert_valid_json "$TMP_ROOT/global-status.json" "global CLI status --json stdout is JSON only"
  assert_eq "standalone" "$(json_field "$TMP_ROOT/global-status.json" install_kind)" "global CLI status reaches this instance control entry"
  assert_eq "" "$(cat "$DIR/global.err")" "global CLI status --json writes nothing to stderr"

  env -i PATH="$PATH" HOME="$GLOBAL_HOME" FAKE_CLI_ARGS_LOG="$FAKE_CLI_ARGS_LOG" bash "$GLOBAL_CLI" --home "$ROOT_DIR" setup -- --non-interactive --username carol >"$DIR/global-setup.out" 2>"$DIR/global-setup.err"
  GLOBAL_RC=$?
  assert_eq "0" "$GLOBAL_RC" "global CLI setup -- <args> exits 0"
  assert_contains "$(cat "$FAKE_CLI_ARGS_LOG")" '["setup","--install-dir","'"$ROOT_DIR/data"'","--non-interactive","--username","carol"]' "global CLI setup -- forwards setup args without the separator"
  : >"$FAKE_CLI_ARGS_LOG"
  env -i PATH="$PATH" HOME="$GLOBAL_HOME" FAKE_CLI_ARGS_LOG="$FAKE_CLI_ARGS_LOG" bash "$GLOBAL_CLI" --home "$ROOT_DIR" setup -- --non-interactive --json >"$DIR/global-setup-json.out" 2>"$DIR/global-setup-json.err"
  GLOBAL_RC=$?
  assert_eq "0" "$GLOBAL_RC" "global CLI setup -- --json exits 0"
  assert_contains "$(cat "$FAKE_CLI_ARGS_LOG")" '["setup","--install-dir","'"$ROOT_DIR/data"'","--non-interactive","--json"]' "global CLI forwards --json after the literal separator to setup"
  assert_not_contains "$(cat "$DIR/global-setup-json.err")" "仅支持 status 与 info" "global CLI does not treat post--- --json as a global option"

  REQUEST_FILE="$DIR/global-request.json"
  printf '{"global":true}\n' >"$REQUEST_FILE"
  : >"$FAKE_CLI_ARGS_LOG"
  env -i PATH="$PATH" HOME="$GLOBAL_HOME" FAKE_CLI_ARGS_LOG="$FAKE_CLI_ARGS_LOG" bash "$GLOBAL_CLI" --home "$ROOT_DIR" ingest -- --request "$REQUEST_FILE" >"$DIR/global-ingest.out" 2>"$DIR/global-ingest.err"
  GLOBAL_RC=$?
  assert_eq "0" "$GLOBAL_RC" "global CLI ingest -- --request exits 0"
  assert_contains "$(cat "$DIR/global-ingest.out")" '"status":"created"' "global CLI ingest prints the CLI result JSON"
  assert_contains "$(cat "$FAKE_CLI_ARGS_LOG")" '["ingest","--config","'"$ROOT_DIR/data/connector.json"'","--request","'"$REQUEST_FILE"'","--pat-file","'"$ROOT_DIR/data/secrets/pat.txt"'"]' "global CLI ingest -- forwards ingest args without the separator"
  unset FAKE_INSTANCE_ARGS_LOG FAKE_CLI_ARGS_LOG
else
  pass "global CLI integration smoke (skipped: scripts/connector-cli.sh not present on this branch)"
fi

# ===========================================================================
# 9. Windows instance control entry templates (static assertions)
# ===========================================================================
if [ -f "$WIN_CMD" ] && [ -f "$WIN_PS1" ]; then
  pass "Windows control entry templates exist"
else
  fail "Windows control entry templates exist" "missing $WIN_CMD or $WIN_PS1"
fi

if [ -f "$WIN_CMD" ]; then
  WIN_CHECK="$("$NODE_BIN" - "$WIN_CMD" <<'NODE_EOF'
const fs = require('fs');
const file = process.argv[2];
const buf = fs.readFileSync(file);
const text = buf.toString('utf8');
const problems = [];
if (buf.includes(0)) problems.push('contains NUL');
if (/[^\x00-\x7F]/.test(text)) problems.push('cmd must be ASCII-only');
if (!text.includes('\r\n')) problems.push('missing CRLF');
const stripped = text.replace(/\r\n/g, '');
if (stripped.includes('\n') || stripped.includes('\r')) problems.push('contains bare LF or CR');
for (const needle of ['@echo off', 'setlocal', 'powershell.exe', '-NoProfile', '-ExecutionPolicy Bypass', '-File', '%~dp0connector.ps1', '%*', 'exit /b', 'ERRORLEVEL']) {
  if (!text.includes(needle)) problems.push(`missing ${needle}`);
}
if (text.includes('fspat_') || text.includes('fsc_') || text.includes('BEGIN PRIVATE KEY')) problems.push('contains secret-looking material');
console.log(problems.length === 0 ? 'ok' : problems.join('; '));
NODE_EOF
)"
  assert_eq "ok" "$WIN_CHECK" "connector.cmd: ASCII-only, CRLF, forwards args to connector.ps1 and propagates exit codes"
else
  fail "connector.cmd static checks" "file missing"
fi

if [ -f "$WIN_PS1" ]; then
  WIN_CHECK="$("$NODE_BIN" - "$WIN_PS1" <<'NODE_EOF'
const fs = require('fs');
const file = process.argv[2];
const buf = fs.readFileSync(file);
const problems = [];
if (!(buf[0] === 0xef && buf[1] === 0xbb && buf[2] === 0xbf)) problems.push('missing UTF-8 BOM (PowerShell 5.1 needs it for Chinese text)');
const text = buf.toString('utf8');
if (!text.includes('\r\n')) problems.push('missing CRLF');
const stripped = text.replace(/\r\n/g, '');
if (stripped.includes('\n') || stripped.includes('\r')) problems.push('contains bare LF or CR');
for (const needle of [
  'feedstock 连接器实例控制入口',
  'status', 'info', 'start', 'stop', 'restart', 'setup', 'ingest', 'logs', 'uninstall', 'help',
  '--json', '--home', '--help', '--purge-data', '--yes', '--process-state', '--install-kind', 'windows',
  'connector.cmd', 'connector.ps1', 'uninstall-connector-windows.ps1', '-PurgeData', '-Yes',
  'app\\runtime\\node.exe', 'dist\\cli.js', 'dist\\instance.js', 'app\\dist\\server.js',
  'connector.pid', 'tray.pid', 'connector.out.log', 'connector.err.log',
  'exit 2', 'exit 0', 'Get-CimInstance', 'Win32_Process', 'Start-Process', 'Stop-Process',
  'Test-Path -LiteralPath', 'install.env', 'install-info.txt', 'WorkingDirectory', 'PSScriptRoot',
  'feedstock-connector start', 'feedstock-connector logs --lines 100', 'feedstock-connector setup',
  'Stop-ProcessFromPidFile', '-ProcessName', 'CommandPatterns', '保守不杀', 'if ($owned) { Stop-Process',
  'literalSeen', "'--'", 'Show-CommandHelp -Topic',
  'download', 'mcp', 'Invoke-Download', 'Invoke-McpConfig', '--force',
  'function Invoke-Download', 'function Invoke-McpConfig',
  "Show-CommandHelp -Topic 'download'", "Show-CommandHelp -Topic 'mcp'",
  'feedstock-connector mcp config', 'feedstock-connector mcp config --client', '--client',
  '--json 仅支持 status、info、download、mcp config 与 ca',
  'streamable-http', 'mcpServers', 'feedstock_mcp', 'ca_fingerprint', 'download_command',
  'mcp config 不能同时使用 --client 与 --json',
  'PAT（敏感）', '勿写入日志',
  'HTTP 回环', 'Host 白名单', 'mcp_listen_port', 'ca trust', '无需 CA', '旧 HTTPS /mcp 已移除',
  'ReadAllBytes', 'UTF8Encoding($false, $true)', '令牌超过 4096 字节', 'IsWhiteSpace',
]) {
  if (!text.includes(needle)) problems.push(`missing ${needle}`);
}
// --client 输出无 type；--json 字段名改为 mcpServers，不再输出 mcp_servers。
for (const forbidden of ['mcp_servers', "type = 'http'"]) {
  if (text.includes(forbidden)) problems.push(`unexpected ${forbidden}`);
}
if (!/\$serverEntry = \[ordered\]@\{\s*url = \$url\s*headers = \[ordered\]@\{ Authorization = "Bearer \$pat" \}\s*\}/.test(text)) {
  problems.push('mcp server entry must contain only url and headers (no type)');
}
if (!/if \(\$clientMode\) \{[\s\S]{0,500}?\$clientDoc = \[ordered\]@\{ mcpServers = \$serverMap \}[\s\S]{0,200}?ConvertTo-Json -Depth 8/.test(text)) {
  problems.push('missing --client mcpServers output');
}
if (!/mcpServers = \$serverMap/.test(text)) problems.push('missing mcpServers in --json/human output');
// CA 可读性：ca_file 只在 ReadAllText 成功后设置；读取失败时 ca_file/ca_fingerprint 为 null。
if (!/try \{\s*\$pem = \[System\.IO\.File\]::ReadAllText\(\$caHost[\s\S]{0,160}?\$caFile = \$caHost[\s\S]{0,160}?\} catch \{[\s\S]{0,120}?\$caFile = \$null/.test(text)) {
  problems.push('CA readability: ca_file must only be set after a successful read and reset to null on read failure');
}
const pidHelperMatch = text.match(/function Stop-ProcessFromPidFile[\s\S]*?\r?\n\}/);
if (!pidHelperMatch) {
  problems.push('missing Stop-ProcessFromPidFile helper');
} else {
  const helper = pidHelperMatch[0];
  for (const needle of [
    'Win32_Process -Filter "ProcessId = $processId" -ErrorAction Stop',
    'CommandLine',
    '$ProcessName',
    'CommandPatterns',
    '保守不杀',
    'if ($owned) { Stop-Process',
  ]) {
    if (!helper.includes(needle)) problems.push(`pid helper missing ${needle}`);
  }
  if (/if \(\$proc\) \{ Stop-Process/.test(helper)) problems.push('pid helper kills without command-line ownership check');
}
for (const needle of [
  "if ($token -eq '--')",
  "if (-not $literalSeen -and $name -eq '--')",
  "if (-not $literalSeen -and $arg -eq '--')",
  "if ($forwarded -contains '--help' -or $forwarded -contains '-h')",
  "if ($Arguments -contains '--help' -or $Arguments -contains '-h')",
  "Show-CommandHelp -Topic 'setup'",
  "Show-CommandHelp -Topic 'ingest'",
]) {
  if (!text.includes(needle)) problems.push(`missing ${needle}`);
}
for (const forbidden of ['--volumes', 'New-Service', 'Start-Service', 'sc.exe', 'fspat_', 'fsc_', 'BEGIN PRIVATE KEY']) {
  if (text.includes(forbidden)) problems.push(`must not contain ${forbidden}`);
}
if (!/tray\.ps1/.test(text)) problems.push('missing tray script reference');
if (!/connector\.cmd/.test(text)) problems.push('missing connector.cmd reference');
console.log(problems.length === 0 ? 'ok' : problems.join('; '));
NODE_EOF
)"
  assert_eq "ok" "$WIN_CHECK" "connector.ps1: UTF-8 BOM + CRLF, Chinese help, public commands, tray/pid start-stop, setup/ingest/logs/uninstall mappings, no Windows service or secrets"
else
  fail "connector.ps1 static checks" "file missing"
fi

# ---------------------------------------------------------------------------
# Summary
# ---------------------------------------------------------------------------
assert_eq "" "$(cat "$HOST_TRUST_GUARD_LOG" 2>/dev/null || true)" "测试全程未触发真实宿主信任命令（sudo/install/update-*/certutil 守卫未命中）"
printf '\n%d passed, %d failed\n' "$PASSED" "$FAILED"
if [ "$FAILED" -ne 0 ]; then
  exit 1
fi
exit 0

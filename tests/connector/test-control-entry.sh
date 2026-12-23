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

CASE_SEQ=0
new_case_dir() {
  CASE_SEQ=$((CASE_SEQ + 1))
  local dir="$TMP_ROOT/case-$CASE_SEQ"
  mkdir -p "$dir"
  printf '%s' "$dir"
}

free_port() {
  "$NODE_BIN" -e '
    const net = require("net");
    const s = net.createServer();
    s.listen(0, "127.0.0.1", () => { process.stdout.write(String(s.address().port)); s.close(); });
  '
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
      if [ "$json" -eq 1 ]; then
        if [ "$sub" = "info" ]; then
          printf '{"install_format":1,"install_kind":"%s","install_dir":"%s","config_path":"%s/connector.json","pat_file":"%s/secrets/pat.txt","center_url":"https://stub-center.example","control_entry":"%s","source_version":"%s"}\n' \
            "$kind" "$install_dir" "$display_data_dir" "$display_data_dir" "$control_entry" "$source_version"
        else
          printf '{"install_kind":"%s","install_dir":"%s","config_path":"%s/connector.json","pat_file":"%s/secrets/pat.txt","center_url":"https://stub-center.example","process_state":"%s","online":"unknown","control_entry":"%s"}\n' \
            "$kind" "$install_dir" "$display_data_dir" "$display_data_dir" "$process_state" "$control_entry"
        fi
      else
        printf 'feedstock 连接器状态\n  安装类型:   %s\n  进程状态:   %s\n' "$kind" "$process_state"
      fi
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
try {
  centerUrl = JSON.parse(fs.readFileSync(path.join(dataDir, 'connector.json'), 'utf8')).center_url || '';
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
  };
  if (json) process.stdout.write(JSON.stringify(info, null, 2) + '\n');
  else process.stdout.write('feedstock 连接器安装信息\n  安装类型:   standalone\n  版本:       1.2.3\n下一步:\n  - 查看运行状态：feedstock-connector status\n');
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
const server = net.createServer((socket) => socket.end());
server.on('error', (err) => { console.error('fake server error: ' + err.message); process.exit(1); });
server.listen(config.listen_port, host, () => {
  console.log(JSON.stringify({ msg: 'connector listening', port: config.listen_port, pid: process.pid }));
});
const stop = () => { server.close(() => process.exit(0)); setTimeout(() => process.exit(0), 300); };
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
  "public_fetch_url": "https://127.0.0.1:$port/v1/files/content",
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
  chmod 0755 "$root/connector.sh"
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
  chmod 0755 "$root/connector.sh"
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
  env -i PATH="$PATH" HOME="${TEST_HOME:-$TMP_ROOT/home}" python3 "$PTY_SCRIPT" "$input" bash "$root/connector.sh" "$@" >"$out_file" 2>&1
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
ORIG_PATH="$PATH"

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
assert_eq "install_format,install_kind,install_dir,config_path,pat_file,center_url,control_entry,source_version" "$(json_keys "$TMP_ROOT/info.json")" "info --json exposes installation metadata"
assert_eq "1" "$(json_field "$TMP_ROOT/info.json" install_format)" "info --json install_format"
assert_eq "standalone" "$(json_field "$TMP_ROOT/info.json" install_kind)" "info --json install_kind"
assert_eq "1.2.3" "$(json_field "$TMP_ROOT/info.json" source_version)" "info --json source_version"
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

# (e) interactive yes removes files but keeps data.
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
run_entry_pty $'y\n' "$ROOT_DIR" uninstall
assert_eq "0" "$RUN_RC" "interactive uninstall answered yes exits 0"
assert_contains "$RUN_OUT" "卸载完成" "interactive yes completes uninstall"
assert_file_absent "$ROOT_DIR/app" "interactive yes removes app/"
assert_file_exists "$ROOT_DIR/data/storage/sentinel.txt" "interactive yes keeps data/"

# (f) interactive --purge-data asks a second confirmation; default no keeps data.
DIR="$(new_case_dir)"; ROOT_DIR="$(make_standalone_install "$DIR")"
run_entry_pty $'y\nn\n' "$ROOT_DIR" uninstall --purge-data
assert_eq "0" "$RUN_RC" "interactive --purge-data second answer no exits 0"
assert_contains "$RUN_OUT" "确认删除数据" "interactive --purge-data asks for data confirmation"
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
assert_eq "install_format,install_kind,install_dir,config_path,pat_file,center_url,control_entry,source_version" "$(json_keys "$TMP_ROOT/container-info.json")" "container info --json exposes installation metadata"
assert_eq "container" "$(json_field "$TMP_ROOT/container-info.json" install_kind)" "container info install_kind"
assert_eq "1.2.3" "$(json_field "$TMP_ROOT/container-info.json" source_version)" "container info source_version"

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
assert_eq "0" "$RUN_RC" "container setup filters --install-system-ca"
assert_not_contains "$(cat "$FAKE_DOCKER_LOG")" "--install-system-ca" "container setup does not forward --install-system-ca into the container"
assert_contains "$RUN_ERR" "容器内不支持安装系统信任" "container setup warns about --install-system-ca"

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
# 8. Global CLI dispatcher + instance control entry integration smoke
# ===========================================================================
GLOBAL_CLI="$ROOT/scripts/connector-cli.sh"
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
]) {
  if (!text.includes(needle)) problems.push(`missing ${needle}`);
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
printf '\n%d passed, %d failed\n' "$PASSED" "$FAILED"
if [ "$FAILED" -ne 0 ]; then
  exit 1
fi
exit 0

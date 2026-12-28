#!/usr/bin/env bash
# Linux 容器连接器安装器自动化测试（scripts/install-connector.sh、
# scripts/package-connector-container.sh 静态检查、容器实例控制入口与全局 CLI 接入）。
#
# 仅依赖 bash、coreutils、python3、node、openssl 与系统 tar/grep/sed。
# 不访问网络、不启动真实 Docker/中心：docker 由本地 stub 替代；安装目录、HOME、XDG_CONFIG_HOME、
# PATH 与临时文件全部隔离在仓库 tmp/ 下，不触碰真实 ~/.local/bin、~/.config/feedstock-connector
# 或 /usr/local/bin。真实镜像/容器链路由 tests/deploy 的离线包实栈验证覆盖。
#
# 用法（仓库根目录）：
#   bash tests/connector/test-container-install.sh

set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/../.." && pwd -P)"
INSTALLER="$ROOT/scripts/install-connector.sh"
PKG_SCRIPT="$ROOT/scripts/package-connector-container.sh"
CONTROL_TEMPLATE="$ROOT/scripts/connector-control.sh"
CLI_TEMPLATE="$ROOT/scripts/connector-cli.sh"
CLI_HELPER="$ROOT/scripts/connector-cli-install.sh"
CA_HELPER="$ROOT/scripts/connector-ca-trust.sh"
COMPOSE_TEMPLATE="$ROOT/docker/connector-compose.yaml"

NODE_BIN="$(command -v node || true)"
PYTHON_BIN="$(command -v python3 || true)"
if [ -z "$NODE_BIN" ]; then echo "node is required for tests/connector/test-container-install.sh" >&2; exit 1; fi
if [ -z "$PYTHON_BIN" ]; then echo "python3 is required for tests/connector/test-container-install.sh" >&2; exit 1; fi
for c in openssl tar sha256sum stat id awk sed grep; do
  command -v "$c" >/dev/null 2>&1 || { echo "missing required command: $c" >&2; exit 1; }
done
for f in "$INSTALLER" "$PKG_SCRIPT" "$CONTROL_TEMPLATE" "$CLI_TEMPLATE" "$CLI_HELPER" "$CA_HELPER" "$COMPOSE_TEMPLATE"; do
  [ -f "$f" ] || { echo "missing required file: $f" >&2; exit 1; }
done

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
  if [ "$RC" -eq "$want" ]; then pass "$name"; else fail "$name" "expected exit $want, got $RC; stderr: $(printf '%s' "$ERR" | head -c 500)"; fi
}
assert_nonzero_rc() {
  local name="$1"
  if [ "$RC" -ne 0 ]; then pass "$name"; else fail "$name" "expected non-zero exit, got 0; stdout: $(printf '%s' "$OUT" | head -c 300)"; fi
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
assert_no_file() {
  local name="$1" path="$2"
  if [ ! -e "$path" ] && [ ! -L "$path" ]; then pass "$name"; else fail "$name" "unexpected path: $path"; fi
}
assert_dir() {
  local name="$1" path="$2"
  if [ -d "$path" ]; then pass "$name"; else fail "$name" "missing directory: $path"; fi
}
assert_mode() {
  local name="$1" path="$2" want="$3" got
  got="$(stat -c '%a' "$path" 2>/dev/null || true)"
  if [ "$got" = "$want" ]; then pass "$name"; else fail "$name" "expected mode $want, got <$got> for $path"; fi
}
assert_bash_syntax() {
  local name="$1" file="$2"
  if bash -n "$file" 2>"$TMP/.syntax.err"; then pass "$name"; else fail "$name" "bash -n failed: $(head -c 300 "$TMP/.syntax.err")"; fi
}

# 干净环境变量集合；调用前可用 RUN_HOME / RUN_XDG / RUN_PATH / RUN_CWD 覆盖个别变量。
run_with_env() {
  local out="$TMP/.out" err="$TMP/.err"
  local home="${RUN_HOME:-$TEST_HOME}"
  local xdg="${RUN_XDG:-$home/.config}"
  local path="${RUN_PATH:-$STUB_BIN:$BASE_PATH}"
  local cwd="${RUN_CWD:-$TMP}"
  ( cd "$cwd" && env -i \
      PATH="$path" \
      HOME="$home" \
      XDG_CONFIG_HOME="$xdg" \
      TMPDIR="$SYS_TMP" \
      DOCKER_CONFIG="$home/.docker" \
      LANG=C.utf8 \
      FAKE_DOCKER_LOG="$DOCKER_LOG" \
      FAKE_DOCKER_STATE="$DOCKER_STATE" \
      FAKE_DOCKER_STDIN="$DOCKER_STDIN" \
      FAKE_DOCKER_STUB_DIR="$STUB_BIN" \
      FAKE_DOCKER_INGEST_EXIT="${FAKE_DOCKER_INGEST_EXIT:-0}" \
      FAKE_DOCKER_DOWNLOAD_CONTENT="${FAKE_DOCKER_DOWNLOAD_CONTENT:-}" \
      FAKE_DOCKER_DOWNLOAD_SHA="${FAKE_DOCKER_DOWNLOAD_SHA:-}" \
      FAKE_DOCKER_DOWNLOAD_EXIT="${FAKE_DOCKER_DOWNLOAD_EXIT:-0}" \
      FAKE_DOCKER_DOWNLOAD_NO_PAYLOAD="${FAKE_DOCKER_DOWNLOAD_NO_PAYLOAD:-0}" \
      CONNECTOR_CA_TRUST_ROOT="${RUN_TRUST_ROOT:-$DEFAULT_TRUST_ROOT}" \
      CONNECTOR_CA_TRUST_EUID="${RUN_TRUST_EUID:-}" \
      TRUST_STUB_LOG="${RUN_TRUST_STUB_LOG:-}" \
      TRUST_STUB_FAIL_FLAG="${RUN_TRUST_FAIL_FLAG:-}" \
      HOST_TRUST_GUARD_LOG="$HOST_TRUST_GUARD_LOG" \
      PKG_VERSION="$PKG_VERSION" \
      PKG_RELEASE_VERSION="$PKG_RELEASE_VERSION" \
      "$@" ) >"$out" 2>"$err"
  RC=$?
  OUT="$(cat "$out")"
  ERR="$(cat "$err")"
}

# 读取 install.env 的键值（支持安装器写入的双引号与常见转义）。
env_get() {
  local file="$1" key="$2" line v n i c len out=""
  [ -f "$file" ] || return 0
  line="$(grep -m1 "^${key}=" "$file" 2>/dev/null || true)"
  [ -n "$line" ] || return 0
  v="${line#*=}"
  if [ "${#v}" -ge 2 ] && [[ "$v" == \"*\" ]]; then
    v="${v:1:${#v}-2}"
    len=${#v}
    i=0
    while [ "$i" -lt "$len" ]; do
      c="${v:i:1}"
      if [ "$c" = '\' ] && [ $((i + 1)) -lt "$len" ]; then
        n="${v:i+1:1}"
        case "$n" in
          '\') out+='\'; i=$((i + 2)); continue ;;
          '"') out+='"'; i=$((i + 2)); continue ;;
        esac
      fi
      out+="$c"
      i=$((i + 1))
    done
    printf '%s' "$out"
  elif [ "${#v}" -ge 2 ] && [[ "$v" == \'*\' ]]; then
    printf '%s' "${v:1:${#v}-2}"
  else
    printf '%s' "$v"
  fi
}

json_field() { # file key
  python3 - "$1" "$2" <<'PY'
import json, sys
with open(sys.argv[1], encoding="utf-8") as f:
    data = json.load(f)
v = data.get(sys.argv[2], "")
if v is True:
    print("true")
elif v is False:
    print("false")
elif v is None:
    print("null")
else:
    print(v)
PY
}

json_keys() { # file
  python3 - "$1" <<'PY'
import json, sys
with open(sys.argv[1], encoding="utf-8") as f:
    data = json.load(f)
print(",".join(data.keys()))
PY
}

assert_valid_json() {
  local file="$1" label="$2"
  if python3 -c 'import json,sys; json.load(open(sys.argv[1], encoding="utf-8"))' "$file" 2>"$TMP/.json.err"; then
    pass "$label"
  else
    fail "$label" "invalid JSON: $(head -c 300 "$TMP/.json.err")"
  fi
}

assert_no_secrets() { # label text
  local label="$1" hay="$2"
  local pat bad=0
  for pat in 'fspat_' 'fsc_' 'BEGIN PRIVATE KEY' 'BEGIN CERTIFICATE' 'installer_stub_secret'; do
    if printf '%s' "$hay" | grep -qF -- "$pat"; then
      fail "$label: must not leak secret pattern <$pat>"
      bad=1
    fi
  done
  if [ "$bad" -eq 0 ]; then pass "$label: no secrets in output"; fi
}

make_request() { # out_file "rel::local" ...
  python3 - "$@" <<'PY'
import json, sys
out = sys.argv[1]
files = []
for i, spec in enumerate(sys.argv[2:]):
    rel, lp = spec.split("::", 1)
    files.append({
        "path": rel,
        "local_disk_path": lp,
        "summary": "fixture",
        "content_hash": "0" * 64,
        "classification": "L1",
    })
req = {
    "schema_version": "1",
    "project": {"name": "mount-test", "summary": "mount test", "tags": ["test"]},
    "files": files,
}
with open(out, "w", encoding="utf-8") as f:
    json.dump(req, f, ensure_ascii=False)
PY
}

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

# ---------------------------------------------------------------------------
# 临时目录与清理
# ---------------------------------------------------------------------------
mkdir -p "$ROOT/tmp"
TMP="$(mktemp -d "$ROOT/tmp/container-install-test.XXXXXX")"
SYS_TMP="$TMP/sys-tmp"
mkdir -p "$SYS_TMP"
cleanup() {
  # 安装目录可能包含只读源文件；恢复可写后删除临时目录。
  if [ -d "$TMP" ]; then
    chmod -R u+rwX "$TMP" 2>/dev/null || true
    rm -rf -- "$TMP"
  fi
}
trap cleanup EXIT

TEST_HOME="$TMP/home"
HOME_DEFAULT="$TMP/home-default"
HOME_ALT="$TMP/home-alt"
mkdir -p "$TEST_HOME" "$HOME_DEFAULT" "$HOME_ALT"
STUB_BIN="$TMP/stub-bin"
mkdir -p "$STUB_BIN"
DOCKER_LOG="$TMP/docker.log"
DOCKER_STATE="$TMP/docker-state"
DOCKER_STDIN="$TMP/docker-stdin.txt"
mkdir -p "$DOCKER_STATE"
printf '1\n' >"$DOCKER_STATE/daemon.ok"
: >"$DOCKER_LOG"
: >"$DOCKER_STDIN"

# 安全测试接缝：默认 fake root + 宿主信任命令守卫。任何用例若意外触发真实 sudo/install/
# update-ca-*/certutil，会被守卫拦截并记录；末尾断言守卫日志为空（信任专项用例显式使用自己的
# fake root 与 PATH stub，不触碰真实宿主信任）。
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

BASE_PATH="$HOST_GUARD_BIN:$PATH"
case ":$BASE_PATH:" in
  *":$(dirname "$NODE_BIN"):"*) ;;
  *) BASE_PATH="$(dirname "$NODE_BIN"):$BASE_PATH" ;;
esac

ARCH="$(uname -m)"
case "$ARCH" in
  x86_64) HOST_ARCH=amd64 ;;
  aarch64|arm64) HOST_ARCH=arm64 ;;
  *) HOST_ARCH="$ARCH" ;;
esac
PKG_VERSION="1.2.3-test"
PKG_COMMIT="0123456789abcdef0123456789abcdef01234567"
PKG_RELEASE_VERSION="${PKG_VERSION}-${PKG_COMMIT:0:9}"

# ---------------------------------------------------------------------------
# 伪造 docker 与容器内 node 扫描器
# ---------------------------------------------------------------------------
write_fake_docker() {
  cat >"$STUB_BIN/docker" <<'FAKE_DOCKER'
#!/usr/bin/env bash
set -u
state="${FAKE_DOCKER_STATE:?}"
log="${FAKE_DOCKER_LOG:?}"
# 单行记录每次调用（把参数内换行转义），便于断言参数与扫描脚本标记。
log_line=""
for log_arg in "$@"; do
  log_line+="${log_arg//$'\n'/\\n} "
done
printf '%s\n' "$log_line" >>"$log"
cmd="${1:-}"
shift || true
case "$cmd" in
  info) [ -f "$state/daemon.ok" ] && exit 0 || exit 1 ;;
  load) exit 0 ;;
  tag) exit 0 ;;
  image) [ -f "$state/daemon.ok" ] && exit 0 || exit 1 ;;
  inspect)
    if [ -f "$state/container.state" ] && [ "$(cat "$state/container.state")" = "running" ]; then
      case "$*" in
        *State.Health*) printf 'healthy\n' ;;
        *State.Status*) printf 'running\n' ;;
        *) printf 'healthy\n' ;;
      esac
    else
      printf 'exited\n'
    fi
    exit 0
    ;;
  compose)
    if [ "${1:-}" = "version" ]; then printf 'Docker Compose version v2.fake\n'; exit 0; fi
    sub=""
    for arg in "$@"; do
      case "$arg" in
        up|down|ps|logs|restart|start|stop) [ -z "$sub" ] && sub="$arg" ;;
      esac
    done
    case "$sub" in
      ps)
        if [ -f "$state/container.state" ] && [ "$(cat "$state/container.state")" = "running" ]; then
          printf 'fakecontainerid\n'
        fi
        exit 0
        ;;
      up) printf 'running\n' >"$state/container.state"; exit 0 ;;
      down) printf 'stopped\n' >"$state/container.state"; exit 0 ;;
      logs) printf 'fake container log line 1\nfake container log line 2\nfake container log line 3\n'; exit 0 ;;
      *) exit 0 ;;
    esac
    ;;
  run)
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
    help=0; has_setup=0; has_ingest=0; has_instance=0
    for arg in "$@"; do
      case "$arg" in
        --help|-h) help=1 ;;
      esac
    done
    for arg in "$@"; do
      case "$arg" in
        setup) has_setup=1 ;;
        ingest) has_ingest=1 ;;
        /app/dist/instance.js) has_instance=1 ;;
      esac
    done
    if [ "$help" -eq 1 ]; then
      if [ "$has_setup" -eq 1 ]; then printf 'STUB_SETUP_HELP (from image)\n'; exit 0; fi
      if [ "$has_ingest" -eq 1 ]; then printf 'STUB_INGEST_HELP (from image)\n'; exit 0; fi
      printf 'STUB_HELP\n'; exit 0
    fi
    if [ "$has_instance" -eq 1 ]; then
      get() { local flag="$1"; shift; local prev="" a; for a in "$@"; do if [ "$prev" = "$flag" ]; then printf '%s' "$a"; return 0; fi; prev="$a"; done; return 0; }
      sub=""
      for a in "$@"; do
        case "$a" in status|info) [ -z "$sub" ] && sub="$a" ;; esac
      done
      json=0
      for a in "$@"; do [ "$a" = "--json" ] && json=1; done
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
            printf '{"install_format":1,"install_kind":"%s","install_dir":"%s","config_path":"%s/connector.json","pat_file":"%s/secrets/pat.txt","center_url":"https://127.0.0.1:19443","control_entry":"%s","source_version":"%s","mcp_url":"%s"}\n' \
              "$kind" "$install_dir" "$display_data_dir" "$display_data_dir" "$control_entry" "$source_version" "$mcp_url"
          else
            printf '{"install_format":1,"install_kind":"%s","install_dir":"%s","config_path":"%s/connector.json","pat_file":"%s/secrets/pat.txt","center_url":"https://127.0.0.1:19443","control_entry":"%s","source_version":"%s","mcp_url":null}\n' \
              "$kind" "$install_dir" "$display_data_dir" "$display_data_dir" "$control_entry" "$source_version"
          fi
        else
          printf '{"install_kind":"%s","install_dir":"%s","config_path":"%s/connector.json","pat_file":"%s/secrets/pat.txt","center_url":"https://127.0.0.1:19443","process_state":"%s","online":"unknown","control_entry":"%s"}\n' \
            "$kind" "$install_dir" "$display_data_dir" "$display_data_dir" "$process_state" "$control_entry"
        fi
      else
        printf 'feedstock 连接器状态\n  安装类型:   %s\n  进程状态:   %s\n' "$kind" "$process_state"
      fi
      exit 0
    fi
    if [ "$has_setup" -eq 1 ]; then
      data_src=""; listen_port="9044"; mcp_port=""; prev=""
      for a in "$@"; do
        if [ "$prev" = "-v" ]; then case "$a" in *:/data) data_src="${a%:/data}" ;; esac; fi
        if [ "$prev" = "--listen-port" ]; then listen_port="$a"; fi
        if [ "$prev" = "--mcp-port" ]; then mcp_port="$a"; fi
        prev="$a"
      done
      [ -n "$mcp_port" ] || mcp_port=$((listen_port + 1))
      if [ -n "$data_src" ]; then
        mkdir -p "$data_src/secrets" "$data_src/storage"
        cat >"$data_src/connector.json" <<JSON
{
  "connector_id": "11111111-1111-4111-8111-111111111111",
  "credential": "fsc_installer_stub_secret_credential_0123456789",
  "center_url": "https://127.0.0.1:19443",
  "listen_host": "0.0.0.0",
  "listen_port": $listen_port,
  "mcp_listen_port": $mcp_port,
  "tls_cert_file": "/data/secrets/tls.crt",
  "tls_key_file": "/data/secrets/tls.key",
  "public_fetch_url": "https://127.0.0.1:$listen_port/v1/files/content",
  "local_api_url": "https://127.0.0.1:$listen_port",
  "storage_dir": "/data/storage",
  "allowed_origins": [],
  "software_version": "$PKG_RELEASE_VERSION",
  "heartbeat_interval_ms": 15000
}
JSON
        printf 'fspat_installer_stub_secret_pat_0123456789\n' >"$data_src/secrets/pat.txt"
        chmod 0600 "$data_src/secrets/pat.txt"
        printf 'fixture-data\n' >"$data_src/storage/sentinel.txt"
      fi
      printf 'setup\n' >>"$state/setup-count"
      exit 0
    fi
    has_download=0
    for arg in "$@"; do
      case "$arg" in download) has_download=1 ;; esac
    done
    if [ "$has_download" -eq 1 ]; then
      dl_data_src=""; dl_out=""; dl_pid=""; dl_fid=""; dl_prev=""
      for arg in "$@"; do
        if [ "$dl_prev" = "-v" ]; then case "$arg" in *:/data) dl_data_src="${arg%:/data}" ;; esac; fi
        if [ "$dl_prev" = "--out" ]; then dl_out="$arg"; fi
        if [ "$dl_prev" = "--project-id" ]; then dl_pid="$arg"; fi
        if [ "$dl_prev" = "--file-id" ]; then dl_fid="$arg"; fi
        dl_prev="$arg"
      done
      dl_host_out="$dl_out"
      case "$dl_out" in /data/*) dl_host_out="$dl_data_src/${dl_out#/data/}" ;; esac
      dl_content="${FAKE_DOCKER_DOWNLOAD_CONTENT:-}"
      [ -n "$dl_content" ] || dl_content="container download stub payload"
      if [ "${FAKE_DOCKER_DOWNLOAD_NO_PAYLOAD:-0}" != "1" ] && [ -n "$dl_host_out" ]; then
        mkdir -p -- "$(dirname -- "$dl_host_out")" 2>/dev/null || true
        printf '%s' "$dl_content" >"$dl_host_out"
      fi
      if [ -n "$dl_data_src" ] && [ -d "$dl_data_src/.download-tmp" ]; then
        rm -rf "$state/download-snapshot"
        mkdir -p "$state/download-snapshot"
        cp -a "$dl_data_src/.download-tmp/." "$state/download-snapshot/" 2>/dev/null || true
      fi
      if [ "${FAKE_DOCKER_DOWNLOAD_EXIT:-0}" -ne 0 ]; then exit "$FAKE_DOCKER_DOWNLOAD_EXIT"; fi
      dl_bytes="0"; dl_sha=""
      if [ "${FAKE_DOCKER_DOWNLOAD_NO_PAYLOAD:-0}" != "1" ] && [ -f "$dl_host_out" ]; then
        dl_bytes="$(stat -c '%s' -- "$dl_host_out" 2>/dev/null || printf '0')"
        dl_sha="$(sha256sum -- "$dl_host_out" 2>/dev/null | awk '{print $1}')"
      fi
      [ -n "$dl_sha" ] || dl_sha="$(printf '%s' "$dl_content" | sha256sum | awk '{print $1}')"
      if [ -n "${FAKE_DOCKER_DOWNLOAD_SHA:-}" ]; then dl_sha="$FAKE_DOCKER_DOWNLOAD_SHA"; fi
      printf '{"file_id":"%s","project_id":"%s","path":"%s","bytes":%s,"sha256":"%s","content_hash":"%s"}\n' \
        "$dl_fid" "$dl_pid" "$dl_out" "$dl_bytes" "$dl_sha" "$dl_sha"
      exit 0
    fi
    if [ "$has_ingest" -eq 1 ]; then
      if [ -n "${FAKE_DOCKER_STDIN:-}" ]; then cat >"$FAKE_DOCKER_STDIN"; fi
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
      if [ "${FAKE_DOCKER_INGEST_EXIT:-0}" -ne 0 ]; then exit "$FAKE_DOCKER_INGEST_EXIT"; fi
      printf '{"status":"created"}\n'
      exit 0
    fi
    exit 0
    ;;
  *) exit 0 ;;
esac
FAKE_DOCKER
  chmod 0755 "$STUB_BIN/docker"
}

write_fake_docker

# 构造测试用发布包：与真实容器包一致的顶层布局（RELEASE-INFO、images、docker、安装器与公共模板）。
make_fake_package() {
  local pkg="$1"
  mkdir -p "$pkg/docker" "$pkg/images"
  cp "$INSTALLER" "$pkg/install-connector.sh"
  cp "$CONTROL_TEMPLATE" "$pkg/connector-control.sh"
  cp "$CLI_TEMPLATE" "$pkg/connector-cli.sh"
  cp "$CLI_HELPER" "$pkg/connector-cli-install.sh"
  cp "$CA_HELPER" "$pkg/connector-ca-trust.sh"
  cp "$COMPOSE_TEMPLATE" "$pkg/docker/connector-compose.yaml"
  printf 'fake connector image tar\n' >"$pkg/images/connector.tar"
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
  cat >"$pkg/RELEASE-INFO" <<EOF
name=feedstock-connector
format=1
version=${PKG_VERSION}
release_version=${PKG_RELEASE_VERSION}
commit=${PKG_COMMIT}
created_at=2026-01-01T00:00:00Z
pattern=container
image=feedstock-connector:${PKG_RELEASE_VERSION}
platform=linux/${HOST_ARCH}
EOF
  cat >"$pkg/images/manifest.env" <<EOF
IMAGE_FORMAT=1
IMAGE_ARCH=linux/${HOST_ARCH}
IMAGE_CONNECTOR_NAME=feedstock-connector:${PKG_RELEASE_VERSION}
IMAGE_CONNECTOR_FILE=images/connector.tar
EOF
}

PKG="$TMP/pkg"
make_fake_package "$PKG"

# ---------------------------------------------------------------------------
# 1. 静态检查、帮助与包脚本约束
# ---------------------------------------------------------------------------
section "静态检查、帮助与包脚本约束"

assert_bash_syntax "install-connector.sh 语法正确" "$INSTALLER"
assert_bash_syntax "package-connector-container.sh 语法正确" "$PKG_SCRIPT"
assert_bash_syntax "connector-control.sh 语法正确" "$CONTROL_TEMPLATE"
assert_bash_syntax "connector-cli.sh 语法正确" "$CLI_TEMPLATE"
assert_bash_syntax "connector-cli-install.sh 语法正确" "$CLI_HELPER"
assert_bash_syntax "connector-ca-trust.sh 语法正确" "$CA_HELPER"

PKG_TEXT="$(cat "$PKG_SCRIPT")"
for f in connector-control.sh connector-cli.sh connector-cli-install.sh connector-ca-trust.sh; do
  assert_contains "容器打包脚本纳入 $f" "$PKG_TEXT" "$f"
done
assert_not_contains "容器打包脚本未把旧技能列入内容描述" "$(printf '%s\n' "$PKG_TEXT" | grep -E "printf 'contents:" || true)" "skills"
assert_contains "容器打包脚本 contents 描述已更新" "$PKG_TEXT" "contents: installer-control-cli-and-image"

run_with_env bash "$PKG_SCRIPT" --help
assert_rc "package-connector-container.sh --help 退出 0" 0
assert_contains "package 帮助包含 --rebuild" "$OUT$ERR" "--rebuild"
assert_contains "package 帮助说明控制入口/全局 CLI 模板" "$OUT$ERR" "connector-control.sh"

run_with_env bash "$PKG/install-connector.sh" --help
assert_rc "install-connector.sh --help 退出 0" 0
HELP_TEXT="$OUT$ERR"
assert_contains "帮助为中文" "$HELP_TEXT" "安装选项"
assert_contains "帮助包含 --cli-dir" "$HELP_TEXT" "--cli-dir"
assert_contains "帮助包含 --force-cli" "$HELP_TEXT" "--force-cli"
assert_contains "帮助包含全局 CLI" "$HELP_TEXT" "feedstock-connector"
assert_contains "帮助包含控制入口" "$HELP_TEXT" "connector.sh"
assert_contains "帮助包含卸载" "$HELP_TEXT" "uninstall"
assert_contains "帮助包含升级/重新配置说明" "$HELP_TEXT" "--reconfigure"
assert_contains "帮助包含 --mcp-port" "$HELP_TEXT" "--mcp-port"
assert_contains "帮助说明 MCP 端口默认" "$HELP_TEXT" "连接器端口 + 1"
assert_contains "帮助包含 --trust-system-ca" "$HELP_TEXT" "--trust-system-ca"
assert_contains "帮助包含 --no-trust-system-ca" "$HELP_TEXT" "--no-trust-system-ca"
assert_contains "帮助说明系统信任默认行为" "$HELP_TEXT" "已信任不提示"
assert_not_contains "帮助不再提及技能目录" "$HELP_TEXT" "skills"
assert_not_contains "帮助不再提及旧 up/down 命令面" "$HELP_TEXT" "down --volumes"

: >"$DOCKER_LOG"
run_with_env bash "$PKG/install-connector.sh" --non-interactive --install-dir "$TMP/install-bad-cli" --cli-dir "relative/cli"
assert_nonzero_rc "相对 --cli-dir 被拒绝"
assert_contains "相对 --cli-dir 提示绝对路径" "$ERR" "绝对路径"
assert_no_file "相对 --cli-dir 不创建安装目录" "$TMP/install-bad-cli"
assert_eq "相对 --cli-dir 不调用 Docker" "" "$(cat "$DOCKER_LOG")"

# ---------------------------------------------------------------------------
# 2. 首次安装：布局、install.env、指针、全局 CLI 与公共命令
# ---------------------------------------------------------------------------
section "首次安装与全局 CLI 接入"

INSTALL_A="$TMP/install-a"
CLI_A="$TMP/cli-a"
PROJECT_A="fc-install-a"
PORT_A=19044
MCP_A=19045
# 预置旧技能目录（顶层与 data/），首次安装应清理且不因白名单拒绝。
mkdir -p "$INSTALL_A/skills/feedstock-data-governance" "$INSTALL_A/data/skills/feedstock-data-governance"
printf 'old skill\n' >"$INSTALL_A/skills/feedstock-data-governance/SKILL.md"
printf 'old skill\n' >"$INSTALL_A/data/skills/feedstock-data-governance/SKILL.md"
printf 'pre-existing data\n' >"$INSTALL_A/data/keep.txt"

: >"$DOCKER_LOG"
run_with_env bash "$PKG/install-connector.sh" --non-interactive \
  --install-dir "$INSTALL_A" --project-name "$PROJECT_A" --port "$PORT_A" --cli-dir "$CLI_A"
assert_rc "首次安装退出 0" 0
assert_contains "首次安装以一次性容器运行 setup（固定 /data 与端口）" "$(cat "$DOCKER_LOG")" "setup --install-dir /data --listen-port $PORT_A --mcp-port $MCP_A --public-fetch-url https://localhost:$PORT_A/v1/files/content --non-interactive --no-install-system-ca"
assert_no_secrets "首次安装输出" "$OUT$ERR"
assert_contains "首次安装提示全局 CLI 已安装" "$OUT$ERR" "全局 CLI 已安装"
assert_contains "安装输出显示全局 CLI 路径" "$OUT$ERR" "$CLI_A/feedstock-connector"
assert_contains "安装输出显示下一步 feedstock-connector status" "$OUT$ERR" "feedstock-connector status"
assert_contains "安装输出显示卸载命令" "$OUT$ERR" "uninstall"
assert_contains "安装输出显示安装完成" "$OUT$ERR" "安装完成"
assert_not_contains "安装输出不提及 skills" "$OUT$ERR" "skills"
assert_not_contains "安装输出不打印 PAT" "$OUT$ERR" "fspat_"
assert_not_contains "安装输出不打印连接器凭据" "$OUT$ERR" "fsc_"

assert_dir "安装布局 app/ 存在" "$INSTALL_A/app"
assert_dir "安装布局 data/ 存在" "$INSTALL_A/data"
assert_file "安装布局 connector.sh 存在" "$INSTALL_A/connector.sh"
assert_file "安装布局 install.env 存在" "$INSTALL_A/install.env"
assert_file "升级/运行保留 data/ 既有文件" "$INSTALL_A/data/keep.txt"
assert_no_file "旧顶层 skills/ 已清理" "$INSTALL_A/skills"
assert_no_file "旧 data/skills 已清理" "$INSTALL_A/data/skills"
assert_mode "connector.sh 权限 0755" "$INSTALL_A/connector.sh" "755"

# 控制入口必须是公共模板副本，而不是旧内嵌脚本。
if cmp -s "$CONTROL_TEMPLATE" "$INSTALL_A/connector.sh"; then pass "connector.sh 与控制入口模板一致"; else fail "connector.sh 与控制入口模板一致" "content differs"; fi
assert_contains "connector.sh 不含旧内嵌 heredoc 标记" "$(cat "$INSTALL_A/connector.sh")" "feedstock 连接器实例控制入口模板"

STATE_A="$INSTALL_A/install.env"
assert_eq "install.env INSTALL_FORMAT=1" "1" "$(env_get "$STATE_A" INSTALL_FORMAT)"
assert_eq "install.env INSTALL_KIND=container" "container" "$(env_get "$STATE_A" INSTALL_KIND)"
assert_eq "install.env INSTALL_DIR" "$INSTALL_A" "$(env_get "$STATE_A" INSTALL_DIR)"
assert_eq "install.env CONNECTOR_DATA_DIR" "$INSTALL_A/data" "$(env_get "$STATE_A" CONNECTOR_DATA_DIR)"
assert_eq "install.env CONNECTOR_PORT" "$PORT_A" "$(env_get "$STATE_A" CONNECTOR_PORT)"
assert_eq "install.env MCP_PORT" "$MCP_A" "$(env_get "$STATE_A" MCP_PORT)"
assert_eq "connector.json mcp_listen_port" "$MCP_A" "$(json_field "$INSTALL_A/data/connector.json" mcp_listen_port)"
assert_eq "install.env PROJECT_NAME" "$PROJECT_A" "$(env_get "$STATE_A" PROJECT_NAME)"
assert_eq "install.env CONNECTOR_IMAGE" "${PROJECT_A}-connector:${PKG_RELEASE_VERSION}" "$(env_get "$STATE_A" CONNECTOR_IMAGE)"
assert_eq "install.env CONNECTOR_UID" "$(id -u)" "$(env_get "$STATE_A" CONNECTOR_UID)"
assert_eq "install.env HOST_GID" "$(id -g)" "$(env_get "$STATE_A" HOST_GID)"
assert_eq "install.env HOST_UID" "$(id -u)" "$(env_get "$STATE_A" HOST_UID)"
assert_eq "install.env SOURCE_VERSION" "$PKG_RELEASE_VERSION" "$(env_get "$STATE_A" SOURCE_VERSION)"
assert_eq "install.env SOURCE_APP_VERSION" "$PKG_VERSION" "$(env_get "$STATE_A" SOURCE_APP_VERSION)"
assert_eq "install.env SOURCE_COMMIT" "$PKG_COMMIT" "$(env_get "$STATE_A" SOURCE_COMMIT)"
assert_eq "install.env GLOBAL_CLI_PATH" "$CLI_A/feedstock-connector" "$(env_get "$STATE_A" GLOBAL_CLI_PATH)"
INSTALLED_AT_A="$(env_get "$STATE_A" INSTALLED_AT)"
UPDATED_AT_A="$(env_get "$STATE_A" UPDATED_AT)"
if [ -n "$INSTALLED_AT_A" ] && [ -n "$UPDATED_AT_A" ]; then pass "install.env 记录 INSTALLED_AT/UPDATED_AT"; else fail "install.env 记录 INSTALLED_AT/UPDATED_AT" "missing timestamps"; fi

assert_file "全局 CLI 已安装" "$CLI_A/feedstock-connector"
assert_mode "全局 CLI 权限 0755" "$CLI_A/feedstock-connector" "755"
assert_contains "全局 CLI 带所有权 marker" "$(cat "$CLI_A/feedstock-connector")" "# feedstock-connector-managed: v1"
assert_not_contains "全局 CLI 已替换版本占位符" "$(cat "$CLI_A/feedstock-connector")" "@FEEDSTOCK_CONNECTOR_VERSION@"

POINTER_A="$TEST_HOME/.config/feedstock-connector/current"
POINTER_DIR="$TEST_HOME/.config/feedstock-connector"
assert_file "当前实例指针已写入" "$POINTER_A"
assert_eq "当前实例指针指向安装目录" "$INSTALL_A" "$(cat "$POINTER_A")"
assert_mode "当前实例指针目录 0700" "$POINTER_DIR" "700"
assert_mode "当前实例指针文件 0600" "$POINTER_A" "600"

INFO_A="$INSTALL_A/install-info.txt"
assert_file "install-info.txt 已生成" "$INFO_A"
INFO_TEXT="$(cat "$INFO_A")"
assert_contains "install-info 显示全局 CLI 路径" "$INFO_TEXT" "$CLI_A/feedstock-connector"
assert_contains "install-info 显示当前指针" "$INFO_TEXT" "$POINTER_A"
assert_contains "install-info 显示新命令面" "$INFO_TEXT" "feedstock-connector status"
assert_contains "install-info 显示卸载命令" "$INFO_TEXT" "uninstall"
assert_not_contains "install-info 不提及 skills" "$INFO_TEXT" "skills"
assert_not_contains "install-info 不包含秘密" "$INFO_TEXT" "fspat_"
assert_no_secrets "install-info.txt 内容" "$INFO_TEXT"

# 通过全局 CLI 的完整命令面（任意工作目录；含 PATH 调用）。
assert_file "数据配置由 setup 生成" "$INSTALL_A/data/connector.json"
assert_eq "setup 仅执行一次" "1" "$(wc -l <"$DOCKER_STATE/setup-count" | tr -d ' ')"

: >"$DOCKER_LOG"
run_with_env "$CLI_A/feedstock-connector" status --json
assert_rc "全局 CLI status --json 退出 0" 0
printf '%s' "$OUT" >"$TMP/status-a.json"
assert_valid_json "$TMP/status-a.json" "status --json 输出合法 JSON"
assert_eq "status --json 固定 8 字段" "install_kind,install_dir,config_path,pat_file,center_url,process_state,online,control_entry" "$(json_keys "$TMP/status-a.json")"
assert_eq "status install_kind" "container" "$(json_field "$TMP/status-a.json" install_kind)"
assert_eq "status install_dir" "$INSTALL_A" "$(json_field "$TMP/status-a.json" install_dir)"
assert_eq "status process_state=running" "running" "$(json_field "$TMP/status-a.json" process_state)"
assert_eq "status online=unknown（stub）" "unknown" "$(json_field "$TMP/status-a.json" online)"
assert_eq "status control_entry" "$INSTALL_A/connector.sh" "$(json_field "$TMP/status-a.json" control_entry)"
assert_not_contains "status --json 不泄漏秘密" "$OUT$ERR" "fspat_"

run_with_env "$CLI_A/feedstock-connector" info --json
assert_rc "全局 CLI info --json 退出 0" 0
printf '%s' "$OUT" >"$TMP/info-a.json"
assert_valid_json "$TMP/info-a.json" "info --json 输出合法 JSON"
assert_eq "info install_kind" "container" "$(json_field "$TMP/info-a.json" install_kind)"
assert_eq "info source_version" "$PKG_RELEASE_VERSION" "$(json_field "$TMP/info-a.json" source_version)"
assert_eq "info mcp_url 使用默认 MCP 端口" "http://127.0.0.1:$MCP_A/mcp" "$(json_field "$TMP/info-a.json" mcp_url)"

# PATH 调用：模拟新终端在任意目录直接调用 feedstock-connector。
RUN_PATH="$CLI_A:$STUB_BIN:$BASE_PATH" run_with_env bash -c 'feedstock-connector --version'
assert_rc "PATH 中 feedstock-connector --version 退出 0" 0
assert_contains "全局 CLI --version 使用安装版本" "$OUT" "feedstock-connector $PKG_RELEASE_VERSION"
RUN_PATH="$CLI_A:$STUB_BIN:$BASE_PATH" run_with_env bash -c 'feedstock-connector status --json'
assert_rc "PATH 中 feedstock-connector status --json 退出 0" 0
printf '%s' "$OUT" >"$TMP/path-status.json"
assert_valid_json "$TMP/path-status.json" "PATH 调用 status --json 输出合法 JSON"

run_with_env "$CLI_A/feedstock-connector" --help
assert_rc "全局 CLI --help 退出 0" 0
assert_contains "全局 CLI 帮助包含示例" "$OUT$ERR" "feedstock-connector status"
assert_contains "全局 CLI 帮助包含 --home" "$OUT$ERR" "--home"
assert_contains "全局 CLI 帮助包含 --json" "$OUT$ERR" "--json"
run_with_env "$CLI_A/feedstock-connector" help status
assert_rc "全局 CLI help status 退出 0" 0
assert_contains "help status 为中文用法" "$OUT$ERR" "用法:"

run_with_env "$CLI_A/feedstock-connector" start
assert_rc "全局 CLI start 退出 0" 0
assert_eq "全局 CLI start 启动容器" "running" "$(cat "$DOCKER_STATE/container.state")"
assert_contains "start 使用 compose up -d" "$(cat "$DOCKER_LOG")" "up -d"
assert_file "start 保留数据" "$INSTALL_A/data/keep.txt"

: >"$DOCKER_LOG"
run_with_env "$CLI_A/feedstock-connector" stop
assert_rc "全局 CLI stop 退出 0" 0
assert_eq "全局 CLI stop 停止容器" "stopped" "$(cat "$DOCKER_STATE/container.state")"
assert_not_contains "stop 不传 --volumes" "$(cat "$DOCKER_LOG")" "--volumes"
assert_file "stop 保留数据" "$INSTALL_A/data/keep.txt"
run_with_env "$CLI_A/feedstock-connector" status --json
assert_rc "停止后 status --json 仍退出 0" 0
printf '%s' "$OUT" >"$TMP/status-stopped.json"
assert_eq "停止后 status process_state=stopped" "stopped" "$(json_field "$TMP/status-stopped.json" process_state)"

run_with_env "$CLI_A/feedstock-connector" restart
assert_rc "全局 CLI restart 退出 0" 0
assert_eq "restart 后容器运行" "running" "$(cat "$DOCKER_STATE/container.state")"
assert_file "restart 保留数据" "$INSTALL_A/data/keep.txt"

: >"$DOCKER_LOG"
run_with_env "$CLI_A/feedstock-connector" logs --lines 7
assert_rc "全局 CLI logs 退出 0" 0
assert_contains "logs 输出 compose 日志" "$OUT" "fake container log line"
assert_contains "logs 传递 --lines" "$(cat "$DOCKER_LOG")" "logs --no-color --tail 7 connector"

run_with_env "$CLI_A/feedstock-connector" no-such-command
assert_rc "全局 CLI 未知命令退出 2" 2

run_with_env bash "$INSTALL_A/connector.sh" help
assert_rc "connector.sh help 退出 0" 0
assert_contains "connector.sh 帮助显示公共命令" "$OUT$ERR" "feedstock-connector start"
assert_contains "connector.sh 帮助显示卸载" "$OUT$ERR" "uninstall"
assert_not_contains "connector.sh 帮助不提及旧 up/down" "$OUT$ERR" "down --volumes"
for legacy_cmd in up down; do
  run_with_env bash "$INSTALL_A/connector.sh" "$legacy_cmd"
  assert_rc "connector.sh 不再支持旧命令 $legacy_cmd（退出 2）" 2
  assert_contains "旧命令 $legacy_cmd 提示未知命令" "$ERR" "未知命令"
done

# 默认 CLI 位置与 PATH 提示（仅普通用户；root 默认写入 /usr/local/bin，测试不触碰系统目录）。
section "默认 CLI 位置与 PATH 提示"
if [ "$(id -u)" -eq 0 ]; then
  pass "跳过默认 CLI 位置测试（root 默认 /usr/local/bin，测试不触碰系统目录）"
else
  INSTALL_DEF="$TMP/install-default"
  : >"$DOCKER_LOG"
  RUN_HOME="$HOME_DEFAULT" run_with_env bash "$PKG/install-connector.sh" --non-interactive \
    --install-dir "$INSTALL_DEF" --project-name fc-install-default --port 19047
  assert_rc "不传 --cli-dir 首次安装退出 0" 0
  DEFAULT_CLI="$HOME_DEFAULT/.local/bin/feedstock-connector"
  assert_file "普通用户默认安装到 ~/.local/bin/feedstock-connector" "$DEFAULT_CLI"
  assert_mode "默认全局 CLI 权限 0755" "$DEFAULT_CLI" "755"
  DEFAULT_POINTER="$HOME_DEFAULT/.config/feedstock-connector/current"
  assert_eq "默认安装更新当前指针" "$INSTALL_DEF" "$(cat "$DEFAULT_POINTER")"
  assert_contains "CLI 目录不在 PATH 时提示 export PATH" "$OUT$ERR" "export PATH="
  assert_contains "PATH 提示说明不自动修改 shell 配置" "$OUT$ERR" "不会自动修改 shell 配置"
  assert_no_file "PATH 提示不改写 ~/.bashrc" "$HOME_DEFAULT/.bashrc"
  assert_no_file "PATH 提示不改写 ~/.profile" "$HOME_DEFAULT/.profile"
  RUN_HOME="$HOME_DEFAULT" run_with_env "$DEFAULT_CLI" --version
  assert_rc "默认位置全局 CLI 可运行" 0
  assert_contains "默认位置 CLI 版本正确" "$OUT" "feedstock-connector $PKG_RELEASE_VERSION"
fi

# ---------------------------------------------------------------------------
# 2b. --mcp-port / CONNECTOR_MCP_PORT：校验、冲突、占用预检、自定义与 install.env
# ---------------------------------------------------------------------------
section "--mcp-port 参数、预检与自定义端口"

for bad_mcp in 0 70000 abc; do
  BAD_DIR="$TMP/install-bad-mcp-$bad_mcp"
  run_with_env bash "$PKG/install-connector.sh" --non-interactive --install-dir "$BAD_DIR" --project-name fc-bad-mcp --port 19100 --mcp-port "$bad_mcp" --cli-dir "$TMP/cli-bad-mcp"
  assert_nonzero_rc "非法 --mcp-port $bad_mcp 被拒绝"
  assert_contains "非法 --mcp-port $bad_mcp 提示 MCP 端口" "$ERR" "MCP 端口"
  assert_no_file "非法 --mcp-port $bad_mcp 不创建安装目录" "$BAD_DIR"
done

run_with_env bash "$PKG/install-connector.sh" --non-interactive --install-dir "$TMP/install-mcp-conflict" --project-name fc-mcp-conflict --port 19100 --mcp-port 19100 --cli-dir "$TMP/cli-mcp-conflict"
assert_nonzero_rc "MCP 端口等于连接器端口被拒绝"
assert_contains "MCP 端口等于连接器端口提示" "$ERR" "MCP 端口不能与连接器端口相同"
assert_no_file "端口冲突不创建安装目录" "$TMP/install-mcp-conflict"

# 首次安装预检 MCP 端口被占用：失败且不调用 Docker。
: >"$DOCKER_LOG"
"$NODE_BIN" -e 'const net=require("node:net");const s=net.createServer();s.listen(Number(process.argv[1]),"127.0.0.1",()=>{console.log("ready");});setTimeout(()=>process.exit(0),30000);' 19112 >"$TMP/block-mcp.log" 2>&1 &
BLOCK_MCP_PID=$!
for _ in $(seq 1 50); do grep -q ready "$TMP/block-mcp.log" 2>/dev/null && break; sleep 0.1; done
run_with_env bash "$PKG/install-connector.sh" --non-interactive --install-dir "$TMP/install-mcp-busy" --project-name fc-mcp-busy --port 19110 --mcp-port 19112 --cli-dir "$TMP/cli-mcp-busy"
kill "$BLOCK_MCP_PID" 2>/dev/null || true
wait "$BLOCK_MCP_PID" 2>/dev/null || true
assert_nonzero_rc "MCP 端口被占用时安装器失败"
assert_contains "MCP 端口被占用提示 MCP 端口" "$ERR" "MCP 端口"
assert_contains "MCP 端口被占用提示占用" "$ERR" "已被占用"
assert_no_file "MCP 端口被占用不创建安装目录" "$TMP/install-mcp-busy"
assert_not_contains "MCP 端口被占用时不加载镜像/不启动容器" "$(cat "$DOCKER_LOG")" "load -i"
assert_not_contains "MCP 端口被占用时不运行 setup 容器" "$(cat "$DOCKER_LOG")" "run --rm"

# 自定义 --mcp-port：写入配置/install.env，传给 setup，info/mcp config 使用该端口。
INSTALL_MCP="$TMP/install-mcp-custom"
CLI_MCP="$TMP/cli-mcp-custom"
: >"$DOCKER_LOG"
run_with_env bash "$PKG/install-connector.sh" --non-interactive --install-dir "$INSTALL_MCP" --project-name fc-mcp-custom --port 19120 --mcp-port 19122 --cli-dir "$CLI_MCP"
assert_rc "自定义 --mcp-port 安装退出 0" 0
assert_eq "自定义 mcp_listen_port 写入 connector.json" "19122" "$(json_field "$INSTALL_MCP/data/connector.json" mcp_listen_port)"
assert_eq "自定义 MCP 端口写入 install.env MCP_PORT" "19122" "$(env_get "$INSTALL_MCP/install.env" MCP_PORT)"
assert_contains "自定义 --mcp-port 传给 setup" "$(cat "$DOCKER_LOG")" "--mcp-port 19122"
assert_contains "install-info 显示 MCP 地址" "$(cat "$INSTALL_MCP/install-info.txt")" "http://127.0.0.1:19122/mcp"
run_with_env "$CLI_MCP/feedstock-connector" --home "$INSTALL_MCP" info --json
assert_rc "自定义 MCP 安装后 info --json 退出 0" 0
printf '%s' "$OUT" >"$TMP/info-mcp-custom.json"
assert_eq "info mcp_url 使用自定义 MCP 端口" "http://127.0.0.1:19122/mcp" "$(json_field "$TMP/info-mcp-custom.json" mcp_url)"
run_with_env "$CLI_MCP/feedstock-connector" --home "$INSTALL_MCP" mcp config --client
assert_rc "自定义 MCP 安装后 mcp config --client 退出 0" 0
assert_eq "mcp config --client 使用自定义 MCP 端口" "http://127.0.0.1:19122/mcp" "$(printf '%s' "$OUT" | "$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(0,"utf8"));process.stdout.write(j.mcpServers.feedstock_mcp.url);')"
run_with_env "$CLI_MCP/feedstock-connector" --home "$INSTALL_MCP" uninstall --yes
assert_rc "自定义 MCP 安装可卸载" 0

# CONNECTOR_MCP_PORT 环境变量（未传 --mcp-port）。
INSTALL_MCP_ENV="$TMP/install-mcp-env"
CLI_MCP_ENV="$TMP/cli-mcp-env"
: >"$DOCKER_LOG"
run_with_env env CONNECTOR_MCP_PORT=19132 bash "$PKG/install-connector.sh" --non-interactive --install-dir "$INSTALL_MCP_ENV" --project-name fc-mcp-env --port 19130 --cli-dir "$CLI_MCP_ENV"
assert_rc "CONNECTOR_MCP_PORT 安装退出 0" 0
assert_eq "CONNECTOR_MCP_PORT 写入 connector.json" "19132" "$(json_field "$INSTALL_MCP_ENV/data/connector.json" mcp_listen_port)"
assert_eq "CONNECTOR_MCP_PORT 写入 install.env MCP_PORT" "19132" "$(env_get "$INSTALL_MCP_ENV/install.env" MCP_PORT)"
assert_contains "CONNECTOR_MCP_PORT 传给 setup" "$(cat "$DOCKER_LOG")" "--mcp-port 19132"
run_with_env "$CLI_MCP_ENV/feedstock-connector" --home "$INSTALL_MCP_ENV" uninstall --yes
assert_rc "CONNECTOR_MCP_PORT 安装可卸载" 0

# ---------------------------------------------------------------------------
# 3. 升级：保留 data、清理旧 skills、拒绝切换安装形态
# ---------------------------------------------------------------------------
section "升级与安装形态校验"

DATA_HASH_BEFORE="$(sha256sum "$INSTALL_A/data/connector.json" | awk '{print $1}')"
: >"$DOCKER_STATE/setup-count"
mkdir -p "$INSTALL_A/skills/feedstock-data-governance" "$INSTALL_A/data/skills/feedstock-data-governance"
printf 'legacy skill\n' >"$INSTALL_A/skills/feedstock-data-governance/SKILL.md"
printf 'legacy skill\n' >"$INSTALL_A/data/skills/feedstock-data-governance/SKILL.md"
: >"$DOCKER_LOG"
run_with_env bash "$PKG/install-connector.sh" --non-interactive \
  --install-dir "$INSTALL_A" --project-name "$PROJECT_A" --port "$PORT_A" --cli-dir "$CLI_A"
assert_rc "同目录升级退出 0" 0
assert_eq "升级保留 connector.json 内容" "$DATA_HASH_BEFORE" "$(sha256sum "$INSTALL_A/data/connector.json" | awk '{print $1}')"
assert_file "升级保留 data/ 既有文件" "$INSTALL_A/data/keep.txt"
assert_file "升级保留 setup 生成的 storage" "$INSTALL_A/data/storage/sentinel.txt"
assert_no_file "升级清理旧顶层 skills/" "$INSTALL_A/skills"
assert_no_file "升级清理旧 data/skills" "$INSTALL_A/data/skills"
assert_eq "升级不重新运行 setup" "0" "$(wc -l <"$DOCKER_STATE/setup-count" | tr -d ' ')"
assert_eq "升级保留 install.env MCP_PORT" "$MCP_A" "$(env_get "$STATE_A" MCP_PORT)"
assert_eq "升级保留 connector.json mcp_listen_port" "$MCP_A" "$(json_field "$INSTALL_A/data/connector.json" mcp_listen_port)"
assert_eq "升级保留 INSTALLED_AT" "$INSTALLED_AT_A" "$(env_get "$STATE_A" INSTALLED_AT)"
assert_eq "升级保留 INSTALL_KIND=container" "container" "$(env_get "$STATE_A" INSTALL_KIND)"
assert_eq "升级保持 GLOBAL_CLI_PATH" "$CLI_A/feedstock-connector" "$(env_get "$STATE_A" GLOBAL_CLI_PATH)"
assert_eq "升级后指针仍指向本实例" "$INSTALL_A" "$(cat "$POINTER_A")"
assert_contains "升级自动更新 marker 全局 CLI（无需 --force-cli）" "$OUT$ERR" "全局 CLI 已更新"
assert_contains "升级输出显示全局 CLI 路径" "$OUT$ERR" "$CLI_A/feedstock-connector"
assert_no_secrets "升级输出" "$OUT$ERR"

# 变更 MCP 端口但未 --reconfigure：拒绝且不改动现有安装。
MCP_NEW=19047
: >"$DOCKER_STATE/setup-count"
: >"$DOCKER_LOG"
run_with_env bash "$PKG/install-connector.sh" --non-interactive \
  --install-dir "$INSTALL_A" --project-name "$PROJECT_A" --port "$PORT_A" --mcp-port "$MCP_NEW" --cli-dir "$CLI_A"
assert_nonzero_rc "未 --reconfigure 变更 MCP 端口被拒绝"
assert_contains "变更 MCP 端口提示使用 --reconfigure" "$ERR" "变更 MCP 端口"
assert_contains "变更 MCP 端口提示 --reconfigure" "$ERR" "--reconfigure"
assert_eq "拒绝后未重新运行 setup" "0" "$(wc -l <"$DOCKER_STATE/setup-count" | tr -d ' ')"
assert_eq "拒绝后 install.env MCP_PORT 保持原值" "$MCP_A" "$(env_get "$STATE_A" MCP_PORT)"
assert_eq "拒绝后 connector.json mcp_listen_port 保持原值" "$MCP_A" "$(json_field "$INSTALL_A/data/connector.json" mcp_listen_port)"

# --reconfigure：停服后重新运行 setup，仍保留 data/ 与既有数据文件，并更新 MCP 端口。
: >"$DOCKER_STATE/setup-count"
: >"$DOCKER_LOG"
run_with_env bash "$PKG/install-connector.sh" --non-interactive \
  --install-dir "$INSTALL_A" --project-name "$PROJECT_A" --port "$PORT_A" --mcp-port "$MCP_NEW" --cli-dir "$CLI_A" --reconfigure
assert_rc "同目录 --reconfigure 退出 0" 0
assert_eq "--reconfigure 重新运行 setup" "1" "$(wc -l <"$DOCKER_STATE/setup-count" | tr -d ' ')"
assert_contains "--reconfigure 先停止容器" "$(cat "$DOCKER_LOG")" "down --remove-orphans"
assert_contains "--reconfigure 重新启动容器" "$(cat "$DOCKER_LOG")" "up -d"
assert_file "--reconfigure 保留 data/ 既有文件" "$INSTALL_A/data/keep.txt"
assert_eq "--reconfigure 保留 INSTALLED_AT" "$INSTALLED_AT_A" "$(env_get "$STATE_A" INSTALLED_AT)"
assert_eq "--reconfigure 保留 GLOBAL_CLI_PATH" "$CLI_A/feedstock-connector" "$(env_get "$STATE_A" GLOBAL_CLI_PATH)"
assert_eq "--reconfigure 后指针仍指向本实例" "$INSTALL_A" "$(cat "$POINTER_A")"
assert_eq "--reconfigure 更新 connector.json mcp_listen_port" "$MCP_NEW" "$(json_field "$INSTALL_A/data/connector.json" mcp_listen_port)"
assert_eq "--reconfigure 更新 install.env MCP_PORT" "$MCP_NEW" "$(env_get "$STATE_A" MCP_PORT)"
assert_contains "--reconfigure 向 setup 传入新 --mcp-port" "$(cat "$DOCKER_LOG")" "--mcp-port $MCP_NEW"
MCP_A="$MCP_NEW"

# 同目录切换安装形态应被拒绝（container 安装目录不能改作 standalone）。
INSTALL_SWITCH="$TMP/install-switch"
mkdir -p "$INSTALL_SWITCH/data"
cat >"$INSTALL_SWITCH/install.env" <<EOF
INSTALL_FORMAT=1
INSTALL_KIND=standalone
INSTALL_DIR=$INSTALL_SWITCH
CONNECTOR_DATA_DIR=$INSTALL_SWITCH/data
PROJECT_NAME=fc-switch
CONNECTOR_PORT=19050
EOF
cat >"$INSTALL_SWITCH/connector.env" <<EOF
COMPOSE_PROJECT_NAME=fc-switch
CONNECTOR_IMAGE=fc-switch-connector:${PKG_RELEASE_VERSION}
CONNECTOR_PORT=19050
CONNECTOR_DATA_DIR=$INSTALL_SWITCH/data
CONNECTOR_UID=$(id -u)
HOST_GID=$(id -g)
EOF
printf 'keep-me\n' >"$INSTALL_SWITCH/keep.txt"
: >"$DOCKER_LOG"
run_with_env bash "$PKG/install-connector.sh" --non-interactive \
  --install-dir "$INSTALL_SWITCH" --project-name fc-switch --port 19050 --cli-dir "$TMP/cli-switch"
assert_nonzero_rc "同目录切换安装形态被拒绝"
assert_contains "切换拒绝提示安装形态" "$ERR" "形态"
assert_file "切换被拒绝时未改动目标文件" "$INSTALL_SWITCH/keep.txt"
assert_eq "切换被拒绝时未加载镜像" "" "$(grep -F 'load -i' "$DOCKER_LOG" || true)"

# ---------------------------------------------------------------------------
# 3.5 宿主系统信任（默认检查/确认/安装；失败不阻塞；--no/--trust 与 `--` 映射）
# ---------------------------------------------------------------------------
section "宿主系统信任与 --trust-system-ca/--no-trust-system-ca"

TRUST_DIR="$TMP/trust"; mkdir -p "$TRUST_DIR"
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$TRUST_DIR/ca.key" -out "$TRUST_DIR/ca.crt" \
  -days 2 -subj '/CN=Container Installer Trust CA' -addext 'basicConstraints=critical,CA:TRUE' >/dev/null 2>&1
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

INSTALL_TRUST="$TMP/install-trust"
CLI_TRUST="$TMP/cli-trust"
PROJECT_TRUST="fc-install-trust"
PORT_TRUST=19060
TRUST_HOME="$TMP/home-trust"; mkdir -p "$TRUST_HOME"
TRUST_XDG="$TRUST_HOME/.config"
: >"$DOCKER_LOG"
: >"$TRUST_SUDO_LOG"
RUN_HOME="$TRUST_HOME" RUN_XDG="$TRUST_XDG" run_with_env bash "$PKG/install-connector.sh" --non-interactive \
  --install-dir "$INSTALL_TRUST" --project-name "$PROJECT_TRUST" --port "$PORT_TRUST" --cli-dir "$CLI_TRUST"
TRUST_SETUP_BASE="$(wc -l <"$DOCKER_STATE/setup-count" | tr -d ' ')"
assert_rc "无本地 CA 时首次安装仍退出 0" 0
assert_contains "无本地 CA 时明确跳过系统信任安装" "$OUT$ERR" "系统信任"
assert_contains "无本地 CA 时提示系统信任模式/无本地 CA 文件" "$OUT$ERR" "跳过"
assert_eq "无本地 CA 时 install.env 记录 CA_TRUST_STATE=missing" "missing" "$(env_get "$INSTALL_TRUST/install.env" CA_TRUST_STATE)"
assert_eq "无本地 CA 时不执行 sudo" "" "$(cat "$TRUST_SUDO_LOG")"
assert_no_secrets "无本地 CA 安装输出" "$OUT$ERR"

# 写入有效本地 CA，供升级/重新配置的宿主信任流程使用。
cp "$TRUST_CA" "$INSTALL_TRUST/data/secrets/ca.crt"

# --no-trust-system-ca：跳过检查与安装，给出跳过说明与手工命令。
TRUST_ROOT_SKIP="$TRUST_DIR/root-skip"; make_trust_root "$TRUST_ROOT_SKIP" other
: >"$DOCKER_LOG"; : >"$TRUST_SUDO_LOG"
RUN_HOME="$TRUST_HOME" RUN_XDG="$TRUST_XDG" RUN_TRUST_ROOT="$TRUST_ROOT_SKIP" RUN_TRUST_EUID=1000 RUN_TRUST_STUB_LOG="$TRUST_SUDO_LOG" RUN_PATH="$TRUST_STUB:$STUB_BIN:$BASE_PATH" \
  run_with_env bash "$PKG/install-connector.sh" --non-interactive --install-dir "$INSTALL_TRUST" --no-trust-system-ca
assert_rc "--no-trust-system-ca 升级退出 0" 0
assert_contains "--no-trust-system-ca 输出跳过说明" "$OUT$ERR" "跳过"
assert_contains "--no-trust-system-ca 给出手工命令" "$OUT$ERR" "手工命令: sudo install -m 0644"
assert_eq "--no-trust-system-ca 不调用 sudo" "" "$(cat "$TRUST_SUDO_LOG")"
assert_eq "--no-trust-system-ca 记录 CA_TRUST_STATE=skipped" "skipped" "$(env_get "$INSTALL_TRUST/install.env" CA_TRUST_STATE)"
assert_no_file "--no-trust-system-ca 不写锚文件" "$TRUST_ROOT_SKIP/usr/local/share/ca-certificates/feedstock-connector-ca.crt"
assert_eq "--no-trust-system-ca 不重跑 setup" "$TRUST_SETUP_BASE" "$(wc -l <"$DOCKER_STATE/setup-count" | tr -d ' ')"

# --trust-system-ca：宿主侧交互 sudo/复检（非交互使用 sudo -n）；安装后复检通过。
TRUST_ROOT_OK="$TRUST_DIR/root-ok"; make_trust_root "$TRUST_ROOT_OK" other
: >"$DOCKER_LOG"; : >"$TRUST_SUDO_LOG"
RUN_HOME="$TRUST_HOME" RUN_XDG="$TRUST_XDG" RUN_TRUST_ROOT="$TRUST_ROOT_OK" RUN_TRUST_EUID=1000 RUN_TRUST_STUB_LOG="$TRUST_SUDO_LOG" RUN_PATH="$TRUST_STUB:$STUB_BIN:$BASE_PATH" \
  run_with_env bash "$PKG/install-connector.sh" --non-interactive --install-dir "$INSTALL_TRUST" --trust-system-ca
assert_rc "--trust-system-ca 升级退出 0" 0
assert_contains "--trust-system-ca 输出已安装" "$OUT$ERR" "系统信任"
assert_contains "--trust-system-ca 输出安装成功" "$OUT$ERR" "已安装"
assert_file "--trust-system-ca 写入宿主锚文件" "$TRUST_ROOT_OK/usr/local/share/ca-certificates/feedstock-connector-ca.crt"
assert_eq "--trust-system-ca 锚文件内容与 CA 一致" "$(cat "$TRUST_CA")" "$(cat "$TRUST_ROOT_OK/usr/local/share/ca-certificates/feedstock-connector-ca.crt")"
assert_contains "--trust-system-ca 非交互使用 sudo -n" "$(cat "$TRUST_SUDO_LOG")" "-n install -m 0644"
assert_eq "--trust-system-ca 记录 CA_TRUST_STATE=installed" "installed" "$(env_get "$INSTALL_TRUST/install.env" CA_TRUST_STATE)"
assert_contains "--trust-system-ca 记录 CA_TRUST_STORE" "$(env_get "$INSTALL_TRUST/install.env" CA_TRUST_STORE)" "feedstock-connector-ca.crt"
assert_eq "--trust-system-ca 不重跑 setup" "$TRUST_SETUP_BASE" "$(wc -l <"$DOCKER_STATE/setup-count" | tr -d ' ')"
assert_no_secrets "--trust-system-ca 安装输出" "$OUT$ERR"

# 已信任：不提示/不安装/不调用 sudo，摘要报告已信任。
: >"$DOCKER_LOG"; : >"$TRUST_SUDO_LOG"
RUN_HOME="$TRUST_HOME" RUN_XDG="$TRUST_XDG" RUN_TRUST_ROOT="$TRUST_ROOT_OK" RUN_TRUST_EUID=1000 RUN_TRUST_STUB_LOG="$TRUST_SUDO_LOG" RUN_PATH="$TRUST_STUB:$STUB_BIN:$BASE_PATH" \
  run_with_env bash "$PKG/install-connector.sh" --non-interactive --install-dir "$INSTALL_TRUST"
assert_rc "已信任后升级退出 0" 0
assert_contains "已信任后输出已信任" "$OUT$ERR" "已信任"
assert_eq "已信任后不执行 sudo" "" "$(cat "$TRUST_SUDO_LOG")"
assert_eq "已信任后记录 CA_TRUST_STATE=trusted" "trusted" "$(env_get "$INSTALL_TRUST/install.env" CA_TRUST_STATE)"
assert_eq "已信任后不重跑 setup" "$TRUST_SETUP_BASE" "$(wc -l <"$DOCKER_STATE/setup-count" | tr -d ' ')"

# sudo -n 失败：警告+手工命令并继续完成升级（退出 0），不误报已安装。
TRUST_ROOT_FAIL="$TRUST_DIR/root-fail"; make_trust_root "$TRUST_ROOT_FAIL" other
: >"$TRUST_SUDO_LOG"; : >"$TRUST_FAIL_FLAG"
: >"$DOCKER_LOG"
RUN_HOME="$TRUST_HOME" RUN_XDG="$TRUST_XDG" RUN_TRUST_ROOT="$TRUST_ROOT_FAIL" RUN_TRUST_EUID=1000 RUN_TRUST_STUB_LOG="$TRUST_SUDO_LOG" RUN_TRUST_FAIL_FLAG="$TRUST_FAIL_FLAG" RUN_PATH="$TRUST_STUB:$STUB_BIN:$BASE_PATH" \
  run_with_env bash "$PKG/install-connector.sh" --non-interactive --install-dir "$INSTALL_TRUST" --trust-system-ca
assert_rc "sudo -n 失败时升级仍退出 0" 0
assert_contains "sudo -n 失败时如实提示未安装" "$OUT$ERR" "未安装"
assert_contains "sudo -n 失败时给出手工命令" "$OUT$ERR" "手工命令: sudo install -m 0644"
assert_contains "sudo -n 失败时输出原因" "$OUT$ERR" "需要 root 或免密 sudo"
assert_eq "sudo -n 失败时记录 CA_TRUST_STATE=not_installed" "not_installed" "$(env_get "$INSTALL_TRUST/install.env" CA_TRUST_STATE)"
assert_no_file "sudo -n 失败时不写锚文件" "$TRUST_ROOT_FAIL/usr/local/share/ca-certificates/feedstock-connector-ca.crt"
assert_no_secrets "sudo -n 失败输出" "$OUT$ERR"
rm -f "$TRUST_FAIL_FLAG"

# `--` 后的 --install-system-ca 映射为宿主信任并剥离；--reconfigure 内部 setup 收到 --no-install-system-ca。
TRUST_ROOT_MAP="$TRUST_DIR/root-map"; make_trust_root "$TRUST_ROOT_MAP" other
: >"$DOCKER_LOG"; : >"$TRUST_SUDO_LOG"
: >"$DOCKER_STATE/setup-count"
RUN_HOME="$TRUST_HOME" RUN_XDG="$TRUST_XDG" RUN_TRUST_ROOT="$TRUST_ROOT_MAP" RUN_TRUST_EUID=1000 RUN_TRUST_STUB_LOG="$TRUST_SUDO_LOG" RUN_PATH="$TRUST_STUB:$STUB_BIN:$BASE_PATH" \
  run_with_env bash "$PKG/install-connector.sh" --non-interactive --install-dir "$INSTALL_TRUST" --reconfigure -- --install-system-ca
assert_rc "-- 后 --install-system-ca 映射宿主信任并退出 0" 0
assert_eq "-- 后 --install-system-ca 触发一次 setup" "1" "$(wc -l <"$DOCKER_STATE/setup-count" | tr -d ' ')"
assert_not_contains "_--install-system-ca 不传入容器" "$(cat "$DOCKER_LOG")" "--install-system-ca"
assert_contains "容器 setup 收到 --no-install-system-ca" "$(cat "$DOCKER_LOG")" "--no-install-system-ca"
assert_file "-- 后映射的宿主信任写入锚文件" "$TRUST_ROOT_MAP/usr/local/share/ca-certificates/feedstock-connector-ca.crt"
assert_contains "-- 后映射使用 sudo -n 安装" "$(cat "$TRUST_SUDO_LOG")" "-n install -m 0644"
assert_eq "-- 后映射记录 CA_TRUST_STATE=installed" "installed" "$(env_get "$INSTALL_TRUST/install.env" CA_TRUST_STATE)"
assert_no_secrets "-- 后映射输出" "$OUT$ERR"

# 环境变量 CONNECTOR_INSTALL_TRUST_CA=0 与 --no-trust-system-ca 等效。
TRUST_ROOT_ENV="$TRUST_DIR/root-env"; make_trust_root "$TRUST_ROOT_ENV" other
: >"$DOCKER_LOG"; : >"$TRUST_SUDO_LOG"
RUN_HOME="$TRUST_HOME" RUN_XDG="$TRUST_XDG" RUN_TRUST_ROOT="$TRUST_ROOT_ENV" RUN_TRUST_EUID=1000 RUN_TRUST_STUB_LOG="$TRUST_SUDO_LOG" RUN_PATH="$TRUST_STUB:$STUB_BIN:$BASE_PATH" \
  run_with_env env CONNECTOR_INSTALL_TRUST_CA=0 bash "$PKG/install-connector.sh" --non-interactive --install-dir "$INSTALL_TRUST"
assert_rc "CONNECTOR_INSTALL_TRUST_CA=0 升级退出 0" 0
assert_eq "CONNECTOR_INSTALL_TRUST_CA=0 跳过安装" "skipped" "$(env_get "$INSTALL_TRUST/install.env" CA_TRUST_STATE)"
assert_eq "CONNECTOR_INSTALL_TRUST_CA=0 不调用 sudo" "" "$(cat "$TRUST_SUDO_LOG")"
assert_no_file "CONNECTOR_INSTALL_TRUST_CA=0 不写锚文件" "$TRUST_ROOT_ENV/usr/local/share/ca-certificates/feedstock-connector-ca.crt"

# 互斥选项被拒绝。
: >"$DOCKER_LOG"
RUN_HOME="$TRUST_HOME" RUN_XDG="$TRUST_XDG" run_with_env bash "$PKG/install-connector.sh" --non-interactive --install-dir "$INSTALL_TRUST" --trust-system-ca --no-trust-system-ca
assert_nonzero_rc "--trust-system-ca 与 --no-trust-system-ca 互斥"
assert_contains "互斥参数提示" "$ERR" "不能同时使用"
assert_not_contains "互斥参数不加载镜像/不运行容器" "$(cat "$DOCKER_LOG")" "load -i"
assert_not_contains "互斥参数不运行 setup 容器" "$(cat "$DOCKER_LOG")" "run --rm"

# ---------------------------------------------------------------------------
# 4. 全局 CLI 冲突：非交互拒绝、--force-cli、--cli-dir 含空格
# ---------------------------------------------------------------------------
section "全局 CLI 冲突与 --cli-dir/--force-cli"

INSTALL_B="$TMP/install-b"
CLI_B="$TMP/cli-conflict"
PROJECT_B="fc-install-b"
PORT_B=19045
mkdir -p "$CLI_B"
printf '#!/bin/sh\necho someone else\n' >"$CLI_B/feedstock-connector"
chmod 0755 "$CLI_B/feedstock-connector"
UNKNOWN_BEFORE="$(sha256sum "$CLI_B/feedstock-connector" | awk '{print $1}')"

: >"$DOCKER_LOG"
run_with_env bash "$PKG/install-connector.sh" --non-interactive \
  --install-dir "$INSTALL_B" --project-name "$PROJECT_B" --port "$PORT_B" --cli-dir "$CLI_B"
assert_rc "非交互遇到未知同名 CLI 文件退出 3" 3
assert_eq "冲突时未知文件未被覆盖" "$UNKNOWN_BEFORE" "$(sha256sum "$CLI_B/feedstock-connector" | awk '{print $1}')"
assert_contains "冲突提示 --cli-dir" "$ERR" "--cli-dir"
assert_contains "冲突提示 --force-cli" "$ERR" "--force-cli"
assert_not_contains "冲突提示不静默替换" "$(cat "$CLI_B/feedstock-connector")" "feedstock-connector-managed"
assert_eq "冲突时未写入 GLOBAL_CLI_PATH" "" "$(env_get "$INSTALL_B/install.env" GLOBAL_CLI_PATH)"
assert_eq "冲突时未改写当前指针" "$INSTALL_A" "$(cat "$POINTER_A")"
assert_file "冲突时连接器本体已就绪（可重试安装 CLI）" "$INSTALL_B/data/connector.json"

: >"$DOCKER_LOG"
run_with_env bash "$PKG/install-connector.sh" --non-interactive \
  --install-dir "$INSTALL_B" --project-name "$PROJECT_B" --port "$PORT_B" --cli-dir "$CLI_B" --force-cli
assert_rc "--force-cli 覆盖未知文件后安装退出 0" 0
assert_contains "冲突后 --force-cli 写入本项目 marker" "$(cat "$CLI_B/feedstock-connector")" "# feedstock-connector-managed: v1"
assert_eq "冲突后 --force-cli 写入 GLOBAL_CLI_PATH" "$CLI_B/feedstock-connector" "$(env_get "$INSTALL_B/install.env" GLOBAL_CLI_PATH)"
assert_eq "冲突后 --force-cli 更新当前指针" "$INSTALL_B" "$(cat "$POINTER_A")"
run_with_env "$CLI_B/feedstock-connector" --version
assert_rc "冲突解决后全局 CLI 可运行" 0
assert_contains "冲突解决后版本正确" "$OUT" "feedstock-connector $PKG_RELEASE_VERSION"
assert_no_secrets "冲突与覆盖输出" "$OUT$ERR"

# --cli-dir 含空格（独立 HOME，避免影响当前指针场景）。
SPACE_CLI_DIR="$TMP/cli dir with spaces"
INSTALL_SPACE="$TMP/install-space"
HOME_ALT="$TMP/home-alt"
mkdir -p "$HOME_ALT"
: >"$DOCKER_LOG"
RUN_HOME="$HOME_ALT" run_with_env bash "$PKG/install-connector.sh" --non-interactive \
  --install-dir "$INSTALL_SPACE" --project-name fc-install-space --port 19048 --cli-dir "$SPACE_CLI_DIR"
assert_rc "--cli-dir 含空格安装退出 0" 0
assert_file "含空格 CLI 目录已安装全局 CLI" "$SPACE_CLI_DIR/feedstock-connector"
assert_eq "含空格 CLI 路径在 install.env 中正确记录" "$SPACE_CLI_DIR/feedstock-connector" "$(env_get "$INSTALL_SPACE/install.env" GLOBAL_CLI_PATH)"
assert_eq "含空格 CLI 路径在 install.env 中加引号" "\"$SPACE_CLI_DIR/feedstock-connector\"" "$(grep -m1 '^GLOBAL_CLI_PATH=' "$INSTALL_SPACE/install.env" | sed 's/^GLOBAL_CLI_PATH=//')"
RUN_HOME="$HOME_ALT" run_with_env "$SPACE_CLI_DIR/feedstock-connector" --home "$INSTALL_SPACE" status --json
assert_rc "含空格路径全局 CLI 可运行 status --json" 0
printf '%s' "$OUT" >"$TMP/space-status.json"
assert_eq "含空格路径全局 CLI 指向正确实例" "$INSTALL_SPACE" "$(json_field "$TMP/space-status.json" install_dir)"

# 交互模式：遇到非本项目同名 CLI 文件时默认取消，显式确认后替换（使用伪 TTY）。
HOME_PTY="$TMP/home-pty"
mkdir -p "$HOME_PTY"
PTY_WRAPPER="$TMP/pty-install.sh"
cat >"$PTY_WRAPPER" <<EOF
#!/usr/bin/env bash
exec env -i \\
  PATH="$STUB_BIN:$BASE_PATH" \\
  HOME="$HOME_PTY" \\
  XDG_CONFIG_HOME="$HOME_PTY/.config" \\
  TMPDIR="$SYS_TMP" \\
  DOCKER_CONFIG="$HOME_PTY/.docker" \\
  LANG=C.utf8 \\
  FAKE_DOCKER_LOG="$DOCKER_LOG" \\
  FAKE_DOCKER_STATE="$DOCKER_STATE" \\
  FAKE_DOCKER_STDIN="$DOCKER_STDIN" \\
  FAKE_DOCKER_STUB_DIR="$STUB_BIN" \\
  PKG_VERSION="$PKG_VERSION" \\
  PKG_RELEASE_VERSION="$PKG_RELEASE_VERSION" \\
  bash "$PKG/install-connector.sh" "\$@"
EOF
chmod 0755 "$PTY_WRAPPER"
run_pty_install() { # input install_dir project port cli_dir
  local input="$1" idir="$2" project="$3" port="$4" cli="$5"
  local cmd="bash $PTY_WRAPPER --install-dir $idir --project-name $project --port $port --cli-dir $cli"
  ( cd "$TMP" && printf '%s' "$input" | script -qec "$cmd" /dev/null ) >"$TMP/.out" 2>"$TMP/.err"
  RC=$?
  OUT="$(cat "$TMP/.out")"
  ERR="$(cat "$TMP/.err")"
}

if command -v script >/dev/null 2>&1; then
  INSTALL_PTY1="$TMP/install-pty1"
  CLI_PTY1="$TMP/cli-pty1"
  mkdir -p "$CLI_PTY1"
  printf '#!/bin/sh\necho other cli\n' >"$CLI_PTY1/feedstock-connector"
  chmod 0755 "$CLI_PTY1/feedstock-connector"
  PTY1_BEFORE="$(sha256sum "$CLI_PTY1/feedstock-connector" | awk '{print $1}')"
  run_pty_install $'\n\n\n\ny\nn\n' "$INSTALL_PTY1" fc-install-pty1 19049 "$CLI_PTY1"
  assert_rc "交互模式冲突默认取消退出 3" 3
  assert_contains "交互模式询问清空并替换" "$OUT$ERR" "清空并替换"
  assert_eq "交互模式取消后未知文件未被覆盖" "$PTY1_BEFORE" "$(sha256sum "$CLI_PTY1/feedstock-connector" | awk '{print $1}')"
  assert_not_contains "交互模式取消后未安装本项目 CLI" "$(cat "$CLI_PTY1/feedstock-connector")" "feedstock-connector-managed"
  assert_eq "交互模式取消后未写入 GLOBAL_CLI_PATH" "" "$(env_get "$INSTALL_PTY1/install.env" GLOBAL_CLI_PATH)"
  assert_no_file "交互模式取消后未改写当前指针" "$HOME_PTY/.config/feedstock-connector/current"
  assert_no_secrets "交互模式取消输出" "$OUT$ERR"

  INSTALL_PTY2="$TMP/install-pty2"
  CLI_PTY2="$TMP/cli-pty2"
  mkdir -p "$CLI_PTY2"
  printf '#!/bin/sh\necho other cli\n' >"$CLI_PTY2/feedstock-connector"
  chmod 0755 "$CLI_PTY2/feedstock-connector"
  run_pty_install $'\n\n\n\ny\ny\n' "$INSTALL_PTY2" fc-install-pty2 19051 "$CLI_PTY2"
  assert_rc "交互模式确认替换退出 0" 0
  assert_contains "交互模式确认后写入本项目 marker" "$(cat "$CLI_PTY2/feedstock-connector")" "# feedstock-connector-managed: v1"
  assert_eq "交互模式确认后写入 GLOBAL_CLI_PATH" "$CLI_PTY2/feedstock-connector" "$(env_get "$INSTALL_PTY2/install.env" GLOBAL_CLI_PATH)"
  assert_eq "交互模式确认后更新当前指针" "$INSTALL_PTY2" "$(cat "$HOME_PTY/.config/feedstock-connector/current")"
  assert_no_secrets "交互模式确认输出" "$OUT$ERR"
else
  pass "跳过伪 TTY 交互冲突测试（缺少 util-linux script）"
fi

# 交互升级：旧实例仍在运行（默认 HTTPS/MCP 端口被自身占用）时，沿用已保存/默认 MCP 端口应直接确认，
# 不得误报“已被占用”；首次安装遇到真实占用仍应提示重输。
start_bg_listener() { # port [port...]
  "$NODE_BIN" -e '
const net = require("node:net");
const ports = process.argv.slice(1).map(Number);
const servers = ports.map((port) => net.createServer((sock) => sock.end()).listen(port, "127.0.0.1"));
setTimeout(() => process.exit(0), 60000);
' "$@" >"$TMP/listener.log" 2>&1 &
  LISTENER_PID=$!
  local p i
  for p in "$@"; do
    i=0
    while [ "$i" -lt 50 ]; do
      if (exec 3<>"/dev/tcp/127.0.0.1/$p") 2>/dev/null; then exec 3>&- 3<&-; break; fi
      exec 3>&- 3<&- 2>/dev/null || true
      i=$((i + 1)); sleep 0.1
    done
    if ! (exec 3<>"/dev/tcp/127.0.0.1/$p") 2>/dev/null; then fail "后台监听端口 $p 就绪" "listener not ready"; fi
    exec 3>&- 3<&- 2>/dev/null || true
  done
}
stop_bg_listener() {
  if [ -n "${LISTENER_PID:-}" ]; then kill "$LISTENER_PID" 2>/dev/null || true; wait "$LISTENER_PID" 2>/dev/null || true; LISTENER_PID=""; fi
}

if command -v script >/dev/null 2>&1; then
  # 已有安装：模拟旧连接器占用当前 HTTPS 19044 与 MCP 19047 端口，交互式升级直接回车沿用默认端口。
  : >"$DOCKER_STATE/setup-count"
  : >"$DOCKER_LOG"
  start_bg_listener "$PORT_A" "$MCP_A"
  run_pty_install $'\n\n\n\n\n' "$INSTALL_A" "$PROJECT_A" "$PORT_A" "$CLI_A"
  stop_bg_listener
  assert_rc "旧实例占用默认端口时交互式升级退出 0" 0
  assert_not_contains "交互式升级不把自身占用的默认 MCP 端口误报为占用" "$OUT$ERR" "MCP 端口 $MCP_A 已被占用"
  assert_not_contains "交互式升级不输出端口占用提示" "$OUT$ERR" "已被占用"
  assert_contains "交互式升级完成并复用配置" "$OUT$ERR" "升级"
  assert_eq "交互式升级保留 MCP_PORT" "$MCP_A" "$(env_get "$STATE_A" MCP_PORT)"
  assert_eq "交互式升级保留 connector.json mcp_listen_port" "$MCP_A" "$(json_field "$INSTALL_A/data/connector.json" mcp_listen_port)"
  assert_eq "交互式升级未重跑 setup" "0" "$(wc -l <"$DOCKER_STATE/setup-count" | tr -d ' ')"
  assert_not_contains "交互式升级输出无秘密" "$OUT$ERR" "fspat_"
  assert_no_secrets "交互式升级输出" "$OUT$ERR"

  # 首次安装：第一个 MCP 端口被真实占用时应提示并允许重输，第二个空闲端口生效。
  PTY_MCP_BUSY="$TMP/install-pty-mcp"
  PTY_MCP_BUSY_CLI="$TMP/cli-pty-mcp"
  PTY_MCP_FIRST=19073
  PTY_MCP_SECOND=19074
  PTY_HTTPS=19072
  start_bg_listener "$PTY_MCP_FIRST"
  run_pty_install $'\n\n\n19073\n19074\ny\n' "$PTY_MCP_BUSY" fc-install-pty-mcp "$PTY_HTTPS" "$PTY_MCP_BUSY_CLI"
  stop_bg_listener
  assert_rc "首次安装 MCP 端口冲突后重输空闲端口退出 0" 0
  assert_contains "首次安装提示 MCP 端口已被占用" "$OUT$ERR" "MCP 端口 $PTY_MCP_FIRST 已被占用"
  assert_contains "首次安装冲突后继续完成确认" "$OUT$ERR" "确认开始"
  assert_eq "首次安装冲突重输后写入 MCP_PORT" "$PTY_MCP_SECOND" "$(env_get "$PTY_MCP_BUSY/install.env" MCP_PORT)"
  assert_eq "首次安装冲突重输后写入 connector.json" "$PTY_MCP_SECOND" "$(json_field "$PTY_MCP_BUSY/data/connector.json" mcp_listen_port)"
  assert_no_secrets "首次安装冲突重输输出" "$OUT$ERR"
else
  skip "缺少 util-linux script，跳过交互升级端口预检用例"
fi

# ---------------------------------------------------------------------------
# 5. 容器 ingest 任务临时目录与路径改写
# ---------------------------------------------------------------------------
section "容器 ingest 任务临时目录与路径改写"

run_with_env bash "$INSTALL_A/connector.sh" ingest --help
assert_rc "connector.sh ingest --help 退出 0" 0
assert_contains "ingest 帮助说明任务临时目录" "$OUT$ERR" ".ingest-tmp"
assert_contains "ingest 帮助说明复制源文件" "$OUT$ERR" "复制"
assert_contains "ingest 帮助说明改写请求" "$OUT$ERR" "改写"
assert_contains "ingest 帮助说明相对路径按当前目录解析" "$OUT$ERR" "相对路径"
assert_contains "ingest 帮助说明 /data 路径保持原样" "$OUT$ERR" "保持原样"
assert_contains "ingest 帮助说明 stdin 请求" "$OUT$ERR" "stdin"
assert_contains "ingest 帮助说明经常驻 serve 本地 API" "$OUT$ERR" "serve"
assert_not_contains "ingest 帮助不再描述宿主只读挂载" "$OUT$ERR" "只读挂载"
assert_not_contains "ingest 帮助不再描述 --direct" "$OUT$ERR" "--direct"
assert_not_contains "ingest 帮助不再描述跨进程锁" "$OUT$ERR" "跨进程"

# 此时当前指针指向 INSTALL_B，但直接调用 INSTALL_A/connector.sh 不依赖指针。
HOST_SRC="$TMP/host-src"
mkdir -p "$HOST_SRC/sub"
FILE_A="$HOST_SRC/a.md"
FILE_SUB="$HOST_SRC/sub/a.md"
FILE_SPACE="$HOST_SRC/b with space.md"
FILE_COLON="$HOST_SRC/colon:name.md"
FILE_REL="$HOST_SRC/relative-file.md"
FILE_BIG="$HOST_SRC/big.bin"
FILE_MISSING="$HOST_SRC/missing.md"
FILE_UNREADABLE="$HOST_SRC/unreadable.md"
FILE_FIFO="$HOST_SRC/pipe.fifo"
DATA_FILE="$INSTALL_A/data/fixture/local.md"
mkdir -p "$(dirname "$DATA_FILE")"
printf 'alpha\n' >"$FILE_A"
printf 'sub-alpha\n' >"$FILE_SUB"
printf 'beta\n' >"$FILE_SPACE"
printf 'colon\n' >"$FILE_COLON"
printf 'relative\n' >"$FILE_REL"
python3 -c 'import sys; open(sys.argv[1], "wb").write(b"x" * 8192)' "$FILE_BIG"
printf 'unreadable\n' >"$FILE_UNREADABLE"
printf 'local data\n' >"$DATA_FILE"
chmod 0644 "$FILE_A" "$FILE_SUB" "$FILE_SPACE" "$FILE_COLON" "$FILE_REL" "$FILE_BIG" "$DATA_FILE"
chmod 0000 "$FILE_UNREADABLE"
LINK_FILE="$HOST_SRC/link-to-file"
LINK_DIR="$HOST_SRC/link-to-dir"
LINK_DANGLING="$HOST_SRC/link-dangling"
ln -s "$FILE_A" "$LINK_FILE"
ln -s "$HOST_SRC/sub" "$LINK_DIR"
ln -s "$FILE_MISSING" "$LINK_DANGLING"
if command -v mkfifo >/dev/null 2>&1; then mkfifo "$FILE_FIFO"; else FILE_FIFO=""; fi

# 在快照中校验：改写请求保留其余字段，/data 路径保持原样，宿主路径指向任务临时文件且内容与源一致。
assert_ingest_rewrite() { # label original_request rewritten_file snapshot_dir cwd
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

# 5.1 混合请求：绝对/相对路径、重复路径、同名文件、含空格/冒号、符号链接、data 内宿主文件与字面 /data 路径。
REQ_MIX="$TMP/req-mix.json"
python3 - "$REQ_MIX" "$FILE_A" "$FILE_SUB" "$FILE_SPACE" "$FILE_COLON" "$LINK_FILE" "$DATA_FILE" <<'PY'
import json, sys
out, file_a, file_sub, file_space, file_colon, link_file, data_file = sys.argv[1:8]
files = [
    ("a.md", file_a, "A", "a"),
    ("a-dup.md", file_a, "A duplicate", "b"),
    ("sub-a.md", file_sub, "Sub A", "c"),
    ("b.md", file_space, "B space", "d"),
    ("colon.md", file_colon, "Colon", "e"),
    ("rel.md", "relative-file.md", "Relative", "f"),
    ("symlink.md", link_file, "Symlink", "1"),
    ("data-local.md", data_file, "Data local", "2"),
    ("hello.txt", "/data/fixture/hello.txt", "Data view", "3"),
]
req = {
    "schema_version": "1",
    "project": {"name": "mix-ingest", "summary": "mix ingest", "tags": ["test", "mix"]},
    "files": [
        {"path": path, "local_disk_path": lp, "summary": summary, "content_hash": ch * 64, "classification": "L1"}
        for path, lp, summary, ch in files
    ],
}
with open(out, "w", encoding="utf-8") as f:
    json.dump(req, f, ensure_ascii=False)
PY
ORIG_SHA="$(sha256sum "$REQ_MIX" | awk '{print $1}')"
: >"$DOCKER_LOG"
rm -f "$DOCKER_STDIN"
rm -rf "$DOCKER_STATE/ingest-snapshot"
RUN_CWD="$HOST_SRC" run_with_env bash "$INSTALL_A/connector.sh" ingest --request "$REQ_MIX"
assert_rc "混合宿主路径 ingest 退出 0" 0
assert_contains "ingest 输出 CLI 结果 JSON" "$OUT" '"status":"created"'
assert_eq "用户原始请求文件未被修改" "$ORIG_SHA" "$(sha256sum "$REQ_MIX" | awk '{print $1}')"

INGEST_LINE="$(grep -F 'ingest --config /data/connector.json' "$DOCKER_LOG" | tail -n1 || true)"
assert_contains "ingest 使用固定 /data 配置与 stdin" "$INGEST_LINE" "ingest --config /data/connector.json --request -"
assert_contains "ingest 一次容器运行在 host 网络" "$INGEST_LINE" "--network host"
assert_contains "ingest 可写挂载数据目录到 /data" "$INGEST_LINE" "-v $INSTALL_A/data:/data"
assert_not_contains "ingest 不使用 --direct" "$INGEST_LINE" "--direct"
assert_eq "ingest 仅挂载 data 目录（无宿主源文件挂载）" "1" "$(count_occurrences "$INGEST_LINE" " -v ")"
assert_not_contains "ingest 不挂载宿主源目录" "$INGEST_LINE" "$HOST_SRC"
assert_not_contains "ingest 不挂载 data 内宿主文件原路径" "$INGEST_LINE" "-v $DATA_FILE"
assert_not_contains "ingest 不挂载符号链接源路径" "$INGEST_LINE" "$LINK_FILE"
assert_not_contains "ingest 不出现只读源挂载" "$INGEST_LINE" ":ro"

PARSE_LINE="$(grep -F 'FEEDSTOCK_INGEST_PARSE_V1' "$DOCKER_LOG" | tail -n1 || true)"
assert_contains "请求解析使用镜像内 node 与 --entrypoint node" "$PARSE_LINE" "--entrypoint node"
assert_contains "请求解析不拉取镜像" "$PARSE_LINE" "--pull=never"
assert_contains "请求解析不开放网络" "$PARSE_LINE" "--network none"
assert_not_contains "请求解析 helper 不挂载宿主数据" "$PARSE_LINE" " -v "
REWRITE_LINE="$(grep -F 'FEEDSTOCK_INGEST_REWRITE_V1' "$DOCKER_LOG" | tail -n1 || true)"
assert_contains "请求改写使用镜像内 node 与 --entrypoint node" "$REWRITE_LINE" "--entrypoint node"
assert_contains "请求改写不开放网络" "$REWRITE_LINE" "--network none"
assert_not_contains "请求改写 helper 不挂载宿主数据" "$REWRITE_LINE" " -v "
assert_eq "请求解析 helper 只调用一次" "1" "$(count_occurrences "$(cat "$DOCKER_LOG")" "FEEDSTOCK_INGEST_PARSE_V1")"
assert_eq "请求改写 helper 只调用一次" "1" "$(count_occurrences "$(cat "$DOCKER_LOG")" "FEEDSTOCK_INGEST_REWRITE_V1")"
assert_not_contains "传入 ingest 的请求不再包含宿主绝对路径" "$(cat "$DOCKER_STDIN")" "$HOST_SRC"
assert_not_contains "传入 ingest 的请求不再包含宿主源文件名" "$(cat "$DOCKER_STDIN")" "b with space.md"

assert_dir "ingest 运行期间存在任务临时目录快照" "$DOCKER_STATE/ingest-snapshot"
TASK_DIR="$(find "$DOCKER_STATE/ingest-snapshot" -mindepth 1 -maxdepth 1 -type d -name 'task.*' 2>/dev/null | head -n1)"
if [ -n "$TASK_DIR" ]; then pass "任务临时目录位于 <data>/.ingest-tmp/task.*"; else fail "任务临时目录位于 <data>/.ingest-tmp/task.*" "missing task dir in snapshot"; fi
assert_mode "任务临时目录权限 0700" "$TASK_DIR" 700
assert_file "任务临时目录记录持有进程 PID" "$TASK_DIR/.owner-pid"
assert_eq "任务临时目录里 7 个唯一宿主路径各复制一份" "7" "$(find "$TASK_DIR" -mindepth 1 -maxdepth 1 -type f ! -name '.owner-pid' 2>/dev/null | wc -l | tr -d ' ')"
assert_eq "不同目录的同名文件与解析到同名的符号链接各自独立（三个 *a.md）" "3" "$(find "$TASK_DIR" -mindepth 1 -maxdepth 1 -type f -name '*-a.md' 2>/dev/null | wc -l | tr -d ' ')"
assert_eq "复制文件名不重复" "" "$(find "$TASK_DIR" -mindepth 1 -maxdepth 1 -type f -printf '%f\n' 2>/dev/null | sort | uniq -d)"
while IFS= read -r copied; do
  assert_mode "复制文件权限 0600：$(basename "$copied")" "$copied" 600
done < <(find "$TASK_DIR" -mindepth 1 -maxdepth 1 -type f ! -name '.owner-pid' 2>/dev/null)
assert_ingest_rewrite "改写请求保留其余字段、宿主路径指向任务临时文件且复制内容一致" "$REQ_MIX" "$DOCKER_STDIN" "$DOCKER_STATE/ingest-snapshot" "$HOST_SRC"
assert_eq "成功后任务临时目录已清理" "" "$(find "$INSTALL_A/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"
assert_no_file "容器 ingest 不创建 storage/locks" "$INSTALL_A/data/storage/locks"
assert_no_secrets "混合 ingest 输出" "$OUT$ERR"

# 5.2 stdin 请求：先暂存请求，解析并改写后经 stdin 传给 ingest 容器。
REQ_STDIN="$TMP/req-stdin.json"
python3 - "$REQ_STDIN" "$FILE_A" <<'PY'
import json, sys
out, file_a = sys.argv[1:3]
req = {
    "schema_version": "1",
    "project": {"name": "stdin-ingest", "summary": "stdin ingest", "tags": []},
    "files": [
        {"path": "rel.md", "local_disk_path": "relative-file.md", "summary": "rel", "content_hash": "a" * 64, "classification": "L1"},
        {"path": "a.md", "local_disk_path": file_a, "summary": "abs", "content_hash": "b" * 64, "classification": "L2"},
        {"path": "hello.txt", "local_disk_path": "/data/fixture/hello.txt", "summary": "data", "content_hash": "c" * 64, "classification": "L1"},
    ],
}
with open(out, "w", encoding="utf-8") as f:
    json.dump(req, f, ensure_ascii=False)
PY
: >"$DOCKER_LOG"
rm -f "$DOCKER_STDIN"
rm -rf "$DOCKER_STATE/ingest-snapshot"
RUN_CWD="$HOST_SRC" run_with_env bash "$INSTALL_A/connector.sh" ingest --request - <"$REQ_STDIN"
assert_rc "stdin ingest 退出 0" 0
assert_contains "stdin ingest 输出 CLI 结果 JSON" "$OUT" '"status":"created"'
INGEST_LINE="$(grep -F 'ingest --config /data/connector.json' "$DOCKER_LOG" | tail -n1 || true)"
assert_eq "stdin ingest 仅挂载 data 目录" "1" "$(count_occurrences "$INGEST_LINE" " -v ")"
assert_not_contains "stdin ingest 不使用 --direct" "$INGEST_LINE" "--direct"
assert_ingest_rewrite "stdin 请求的相对/绝对路径被改写、/data 路径保持原样" "$REQ_STDIN" "$DOCKER_STDIN" "$DOCKER_STATE/ingest-snapshot" "$HOST_SRC"
assert_eq "stdin ingest 成功后任务临时目录已清理" "" "$(find "$INSTALL_A/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"

# 5.3 仅 /data 路径：解析校验但不复制、不改写，仍走 serve 本地 API。
REQ_DATA="$TMP/req-data.json"
python3 - "$REQ_DATA" <<'PY'
import json, sys
req = {
    "schema_version": "1",
    "project": {"name": "data-only", "summary": "data only", "tags": []},
    "files": [
        {"path": "hello.txt", "local_disk_path": "/data/fixture/hello.txt", "summary": "data", "content_hash": "a" * 64, "classification": "L1"},
        {"path": "root.txt", "local_disk_path": "/data", "summary": "root data", "content_hash": "b" * 64, "classification": "L1"},
    ],
}
with open(sys.argv[1], "w", encoding="utf-8") as f:
    json.dump(req, f, ensure_ascii=False)
PY
REQ_DATA_SHA="$(sha256sum "$REQ_DATA" | awk '{print $1}')"
: >"$DOCKER_LOG"
rm -f "$DOCKER_STDIN"
rm -rf "$DOCKER_STATE/ingest-snapshot"
run_with_env bash "$INSTALL_A/connector.sh" ingest --request "$REQ_DATA"
assert_rc "仅 /data 路径 ingest 退出 0" 0
INGEST_LINE="$(grep -F 'ingest --config /data/connector.json' "$DOCKER_LOG" | tail -n1 || true)"
assert_eq "仅 /data 路径只保留 data 挂载" "1" "$(count_occurrences "$INGEST_LINE" " -v ")"
assert_not_contains "仅 /data 路径不启用 --direct" "$INGEST_LINE" "--direct"
assert_not_contains "仅 /data 路径不调用请求改写 helper" "$(cat "$DOCKER_LOG")" "FEEDSTOCK_INGEST_REWRITE_V1"
assert_eq "仅 /data 路径请求原样传入" "$REQ_DATA_SHA" "$(sha256sum "$DOCKER_STDIN" | awk '{print $1}')"
assert_eq "仅 /data 路径不遗留任务临时目录" "" "$(find "$INSTALL_A/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"

# 5.4 请求不含 local_disk_path：仍解析校验 JSON，但不创建任务目录、不改写。
REQ_PLAIN="$TMP/req-plain.json"
printf '{"schema_version":"1","from":"container"}\n' >"$REQ_PLAIN"
: >"$DOCKER_LOG"
rm -f "$DOCKER_STDIN"
run_with_env bash "$INSTALL_A/connector.sh" ingest --request "$REQ_PLAIN"
assert_rc "无 local_disk_path 请求 ingest 退出 0" 0
assert_contains "无 local_disk_path 时仍解析校验请求" "$(cat "$DOCKER_LOG")" "FEEDSTOCK_INGEST_PARSE_V1"
assert_not_contains "无 local_disk_path 时不调用请求改写 helper" "$(cat "$DOCKER_LOG")" "FEEDSTOCK_INGEST_REWRITE_V1"
assert_not_contains "无 local_disk_path 时不启用 --direct" "$(cat "$DOCKER_LOG")" "--direct"
assert_eq "无 local_disk_path 时请求原样传入" "$(sha256sum "$REQ_PLAIN" | awk '{print $1}')" "$(sha256sum "$DOCKER_STDIN" | awk '{print $1}')"
assert_eq "无 local_disk_path 时不创建任务临时目录" "" "$(find "$INSTALL_A/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"

# 5.5 错误路径：缺失/不可读/目录/非普通文件/非法路径/非法 JSON；均不启动 ingest 容器、不遗留任务目录。
expect_ingest_reject() { # label req_file expected_rc needle
  local label="$1" req="$2" expected_rc="$3" needle="$4"
  : >"$DOCKER_LOG"
  rm -f "$DOCKER_STDIN"
  rm -rf "$DOCKER_STATE/ingest-snapshot"
  run_with_env bash "$INSTALL_A/connector.sh" ingest --request "$req"
  assert_rc "$label 退出码 $expected_rc" "$expected_rc"
  assert_contains "$label 中文错误" "$ERR" "$needle"
  assert_contains "$label 给出下一步" "$ERR" "下一步"
  assert_not_contains "$label 不启动 ingest 容器" "$(cat "$DOCKER_LOG")" "ingest --config /data/connector.json"
  assert_not_contains "$label 不出现 --direct" "$(cat "$DOCKER_LOG")" "--direct"
  assert_eq "$label 不遗留任务临时目录" "" "$(find "$INSTALL_A/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"
}

REQ_MISSING_REQ="$TMP/req-missing-request-file.json"
expect_ingest_reject "缺失请求文件" "$REQ_MISSING_REQ" 1 "不存在"

REQ_MISSING="$TMP/req-missing.json"
make_request "$REQ_MISSING" "missing.md::$FILE_MISSING"
expect_ingest_reject "缺失源文件" "$REQ_MISSING" 1 "不存在"

REQ_DATA_SLASH="$TMP/req-data-slash.json"
make_request "$REQ_DATA_SLASH" "hello.txt::/data/"
expect_ingest_reject "/data/ 尾随斜杠" "$REQ_DATA_SLASH" 2 "规范化"
assert_contains "/data/ 拒绝提示末尾 /" "$ERR" "末尾 /"

REQ_FILE_SLASH="$TMP/req-file-slash.json"
make_request "$REQ_FILE_SLASH" "a.md::$FILE_A/"
expect_ingest_reject "普通文件尾随斜杠" "$REQ_FILE_SLASH" 2 "规范化"
assert_not_contains "尾随斜杠拒绝时不误报不存在" "$ERR" "不存在"

REQ_DOTDOT="$TMP/req-dotdot.json"
make_request "$REQ_DOTDOT" "a.md::$HOST_SRC/../host-src/a.md"
expect_ingest_reject "含 .. 的非规范路径" "$REQ_DOTDOT" 2 "规范化"

REQ_TAB="$TMP/req-tab.json"
python3 - "$REQ_TAB" "$HOST_SRC" <<'PY'
import json, sys
out, host_src = sys.argv[1:3]
req = {
    "schema_version": "1",
    "project": {"name": "tab", "summary": "tab", "tags": []},
    "files": [{"path": "a.md", "local_disk_path": host_src + "/bad\tname.md", "summary": "s", "content_hash": "a" * 64, "classification": "L1"}],
}
with open(out, "w", encoding="utf-8") as f:
    json.dump(req, f, ensure_ascii=False)
PY
expect_ingest_reject "含控制字符路径" "$REQ_TAB" 2 "控制字符"

REQ_DIR="$TMP/req-dir.json"
make_request "$REQ_DIR" "dir.md::$HOST_SRC"
expect_ingest_reject "目录 local_disk_path" "$REQ_DIR" 2 "目录"

REQ_LINK_DIR="$TMP/req-link-dir.json"
make_request "$REQ_LINK_DIR" "dir.md::$LINK_DIR"
expect_ingest_reject "符号链接指向目录" "$REQ_LINK_DIR" 2 "目录"

REQ_LINK_DANGLING="$TMP/req-link-dangling.json"
make_request "$REQ_LINK_DANGLING" "link.md::$LINK_DANGLING"
expect_ingest_reject "悬空符号链接" "$REQ_LINK_DANGLING" 1 "不存在"

if [ -n "$FILE_FIFO" ]; then
  REQ_FIFO="$TMP/req-fifo.json"
  make_request "$REQ_FIFO" "pipe::${FILE_FIFO}"
  expect_ingest_reject "非普通文件（FIFO）" "$REQ_FIFO" 2 "普通文件"
else
  pass "跳过非普通文件测试（缺少 mkfifo）"
fi

REQ_BADJSON="$TMP/req-badjson.json"
printf '{"files":[{"local_disk_path":"%s","summary":"fspat_ingest_leak_secret"}\n' "$FILE_A" >"$REQ_BADJSON"
expect_ingest_reject "非法 JSON 请求" "$REQ_BADJSON" 2 "JSON 无效"
assert_not_contains "非法 JSON 错误不泄漏请求内容" "$ERR" "fspat_ingest_leak_secret"
if printf '%s' "$ERR" | grep -qF 'fspat_'; then fail "非法 JSON 错误不泄漏秘密"; else pass "非法 JSON 错误不泄漏秘密"; fi

if [ "$(id -u)" -ne 0 ]; then
  REQ_UNREADABLE="$TMP/req-unreadable.json"
  make_request "$REQ_UNREADABLE" "unreadable.md::$FILE_UNREADABLE"
  expect_ingest_reject "不可读源文件" "$REQ_UNREADABLE" 1 "不可读"
else
  pass "跳过不可读源文件测试（root 可读任意文件）"
fi
chmod 0644 "$FILE_UNREADABLE"

# stdin 非法 JSON 同样在启动 ingest 容器前报错。
: >"$DOCKER_LOG"
rm -f "$DOCKER_STDIN"
printf '{"files":[{"local_disk_path":"%s"}\n' "$FILE_A" >"$TMP/bad-stdin.json"
run_with_env bash "$INSTALL_A/connector.sh" ingest --request - <"$TMP/bad-stdin.json"
assert_rc "stdin 非法 JSON 退出 2" 2
assert_contains "stdin 非法 JSON 中文错误" "$ERR" "JSON 无效"
assert_contains "stdin 非法 JSON 给出下一步" "$ERR" "下一步"
assert_not_contains "stdin 非法 JSON 不启动 ingest 容器" "$(cat "$DOCKER_LOG")" "ingest --config /data/connector.json"
assert_eq "stdin 非法 JSON 不遗留任务临时目录" "" "$(find "$INSTALL_A/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"

# 5.6 磁盘不足 / 复制失败 / ingest 容器失败：启动 ingest 容器前报错或失败后清理任务目录。
FAKE_DF_BIN="$TMP/fake-bin-df"
mkdir -p "$FAKE_DF_BIN"
cat >"$FAKE_DF_BIN/df" <<'FAKE_DF'
#!/usr/bin/env bash
printf 'Filesystem 1024-blocks Used Available Capacity Mounted on\n'
printf 'fake 1024 1023 1 99%% /data\n'
FAKE_DF
chmod 0755 "$FAKE_DF_BIN/df"
REQ_BIG="$TMP/req-big.json"
make_request "$REQ_BIG" "big.bin::$FILE_BIG"
: >"$DOCKER_LOG"
rm -f "$DOCKER_STDIN"
RUN_PATH="$FAKE_DF_BIN:$STUB_BIN:$BASE_PATH" run_with_env bash "$INSTALL_A/connector.sh" ingest --request "$REQ_BIG"
assert_rc "磁盘空间不足退出 1" 1
assert_contains "磁盘空间不足中文错误" "$ERR" "空间不足"
assert_contains "磁盘空间不足给出下一步" "$ERR" "下一步"
assert_not_contains "磁盘空间不足时不启动 ingest 容器" "$(cat "$DOCKER_LOG")" "ingest --config /data/connector.json"
assert_eq "磁盘空间不足不遗留任务临时目录" "" "$(find "$INSTALL_A/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"

FAKE_CP_BIN="$TMP/fake-bin-cp"
mkdir -p "$FAKE_CP_BIN"
cat >"$FAKE_CP_BIN/cp" <<'FAKE_CP'
#!/usr/bin/env bash
exit 1
FAKE_CP
chmod 0755 "$FAKE_CP_BIN/cp"
REQ_COPYFAIL="$TMP/req-copyfail.json"
make_request "$REQ_COPYFAIL" "a.md::$FILE_A"
: >"$DOCKER_LOG"
rm -f "$DOCKER_STDIN"
RUN_PATH="$FAKE_CP_BIN:$STUB_BIN:$BASE_PATH" run_with_env bash "$INSTALL_A/connector.sh" ingest --request "$REQ_COPYFAIL"
assert_rc "复制源文件失败退出 1" 1
assert_contains "复制失败中文错误" "$ERR" "复制源文件失败"
assert_contains "复制失败给出下一步" "$ERR" "下一步"
assert_not_contains "复制失败时不启动 ingest 容器" "$(cat "$DOCKER_LOG")" "ingest --config /data/connector.json"
assert_eq "复制失败不遗留任务临时目录" "" "$(find "$INSTALL_A/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"

REQ_FAIL="$TMP/req-ingest-fail.json"
make_request "$REQ_FAIL" "a.md::$FILE_A"
: >"$DOCKER_LOG"
rm -f "$DOCKER_STDIN"
rm -rf "$DOCKER_STATE/ingest-snapshot"
FAKE_DOCKER_INGEST_EXIT=7 run_with_env bash "$INSTALL_A/connector.sh" ingest --request "$REQ_FAIL"
assert_rc "ingest 容器失败时传播退出码" 7
assert_dir "ingest 容器失败前任务目录已创建" "$DOCKER_STATE/ingest-snapshot"
assert_eq "ingest 容器失败后任务临时目录已清理" "" "$(find "$INSTALL_A/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"

# 5.7 通过全局 CLI（指定 --home）提交带宿主路径的请求，验证 SKILL/用户统一入口。
: >"$DOCKER_LOG"
rm -f "$DOCKER_STDIN"
rm -rf "$DOCKER_STATE/ingest-snapshot"
RUN_CWD="$HOST_SRC" run_with_env "$CLI_B/feedstock-connector" --home "$INSTALL_A" ingest --request "$REQ_MIX"
assert_rc "全局 CLI --home ingest 宿主路径请求退出 0" 0
assert_contains "全局 CLI ingest 输出结果 JSON" "$OUT" '"status":"created"'
INGEST_LINE="$(grep -F 'ingest --config /data/connector.json' "$DOCKER_LOG" | tail -n1 || true)"
assert_not_contains "全局 CLI ingest 不挂载宿主源文件" "$INGEST_LINE" "$HOST_SRC"
assert_not_contains "全局 CLI ingest 不使用 --direct" "$INGEST_LINE" "--direct"
assert_eq "全局 CLI ingest 仅挂载 data 目录" "1" "$(count_occurrences "$INGEST_LINE" " -v ")"
assert_ingest_rewrite "全局 CLI ingest 同样复制并改写宿主路径" "$REQ_MIX" "$DOCKER_STDIN" "$DOCKER_STATE/ingest-snapshot" "$HOST_SRC"
assert_eq "全局 CLI ingest 成功后任务临时目录已清理" "" "$(find "$INSTALL_A/data/.ingest-tmp" -mindepth 1 -maxdepth 1 2>/dev/null | head -n1)"
assert_no_secrets "全局 CLI ingest 输出" "$OUT$ERR"

chmod 0644 "$FILE_UNREADABLE" 2>/dev/null || true

# ---------------------------------------------------------------------------
# 5b. 容器 download 与 mcp config（离线、任务临时目录、宿主校验复制）
# ---------------------------------------------------------------------------
section "容器 download 与 mcp config"

DL_PID="0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01"
DL_FID="9c8b7a65-4321-4fed-8cba-0123456789ab"

run_with_env bash "$INSTALL_A/connector.sh" download --help
assert_rc "容器 download --help 退出 0" 0
assert_contains "download 帮助说明任务临时目录" "$OUT$ERR" ".download-tmp"
assert_contains "download 帮助说明 --force" "$OUT$ERR" "--force"
assert_contains "download 帮助说明 --json" "$OUT$ERR" "--json"
assert_contains "download 帮助说明不挂载目标目录" "$OUT$ERR" "不把 --out 目标目录挂载进容器"

# mcp config：离线（不调用 Docker）、字段、PAT 与宿主路径。
: >"$DOCKER_LOG"
run_with_env "$CLI_A/feedstock-connector" --home "$INSTALL_A" mcp config --json
assert_rc "容器 mcp config --json 退出 0" 0
assert_eq "容器 mcp config 不调用 Docker" "" "$(cat "$DOCKER_LOG")"
printf '%s' "$OUT" >"$TMP/mcp-config-container.json"
assert_valid_json "$TMP/mcp-config-container.json" "容器 mcp config 输出合法 JSON"
assert_eq "mcp config 字段固定" "transport,url,headers,ca_file,ca_fingerprint,data_dir,download_command,mcpServers,instructions" "$(json_keys "$TMP/mcp-config-container.json")"
assert_eq "mcp config URL 使用 MCP 回环端口" "http://127.0.0.1:$MCP_A/mcp" "$(json_field "$TMP/mcp-config-container.json" url)"
assert_eq "mcp config transport" "streamable-http" "$(json_field "$TMP/mcp-config-container.json" transport)"
assert_eq "mcp config data_dir 为宿主数据目录" "$INSTALL_A/data" "$(json_field "$TMP/mcp-config-container.json" data_dir)"
assert_eq "mcp config ca_file 为 null（系统信任）" "null" "$(json_field "$TMP/mcp-config-container.json" ca_file)"
assert_contains "mcp config 说明容器内 /data" "$(json_field "$TMP/mcp-config-container.json" instructions)" "容器内数据目录为 /data"
assert_contains "mcp config 含 PAT" "$OUT" "fspat_installer_stub_secret_pat_0123456789"
assert_not_contains "mcp config 不含连接器凭据" "$OUT" "fsc_installer_stub_secret_credential_0123456789"
assert_not_contains "mcp config 不含私钥" "$OUT" "BEGIN PRIVATE KEY"
assert_eq "mcp config mcpServers 不含 type" "url,headers" "$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));process.stdout.write(Object.keys(j.mcpServers.feedstock_mcp).join(","));' "$TMP/mcp-config-container.json")"
assert_not_contains "mcp config JSON 不含 mcp_servers" "$OUT" "mcp_servers"

# --client：离线、不调用 Docker；stdout 仅可直接粘贴的完整 JSON。
: >"$DOCKER_LOG"
run_with_env "$CLI_A/feedstock-connector" --home "$INSTALL_A" mcp config --client
assert_rc "容器 mcp config --client 退出 0" 0
assert_eq "容器 mcp config --client 不调用 Docker" "" "$(cat "$DOCKER_LOG")"
printf '%s' "$OUT" >"$TMP/mcp-client-container.json"
assert_valid_json "$TMP/mcp-client-container.json" "容器 mcp config --client 输出合法 JSON"
assert_eq "mcp config --client 顶层仅 mcpServers" "mcpServers" "$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));process.stdout.write(Object.keys(j).join(","));' "$TMP/mcp-client-container.json")"
assert_eq "mcp config --client 条目仅 url/headers" "url,headers|http://127.0.0.1:$MCP_A/mcp|Bearer fspat_installer_stub_secret_pat_0123456789" "$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));const e=j.mcpServers.feedstock_mcp;process.stdout.write(Object.keys(e).join(",")+"|"+e.url+"|"+e.headers.Authorization);' "$TMP/mcp-client-container.json")"
assert_not_contains "mcp config --client 不含 type" "$OUT" '"type"'
assert_not_contains "mcp config --client 不含 mcp_servers" "$OUT" "mcp_servers"
assert_contains "mcp config --client 含 PAT" "$OUT" "fspat_installer_stub_secret_pat_0123456789"
assert_not_contains "mcp config --client 不含连接器凭据" "$OUT" "fsc_installer_stub_secret_credential_0123456789"
run_with_env "$CLI_A/feedstock-connector" --home "$INSTALL_A" mcp config --client --json
assert_rc "容器 mcp config --client --json 退出 2" 2
assert_eq "容器 mcp config --client --json stdout 为空" "" "$OUT"
assert_contains "容器 mcp config --client --json 中文提示" "$ERR" "不能同时使用 --client 与 --json"
: >"$DOCKER_LOG"
run_with_env "$CLI_A/feedstock-connector" --home "$INSTALL_A" mcp config
assert_rc "容器 mcp config 人读输出退出 0" 0
assert_contains "mcp config 人读提示敏感 PAT" "$OUT$ERR" "PAT（敏感）"
assert_contains "mcp config 人读含 mcpServers 示例" "$OUT$ERR" "mcpServers 示例"
assert_contains "mcp config 人读说明容器内 /data" "$OUT$ERR" "容器内挂载为 /data"
assert_contains "mcp config 人读指向 --client" "$OUT$ERR" "mcp config --client"
assert_not_contains "mcp config 人读示例无 type" "$OUT$ERR" '"type"'
assert_eq "容器 mcp config 人读不调用 Docker" "" "$(cat "$DOCKER_LOG")"

run_with_env "$CLI_A/feedstock-connector" --home "$INSTALL_A" mcp config --json
assert_rc "全局 CLI --home mcp config --json 退出 0" 0
printf '%s' "$OUT" >"$TMP/mcp-config-home.json"
assert_eq "mcp config --home 选中容器实例" "$INSTALL_A/data" "$(json_field "$TMP/mcp-config-home.json" data_dir)"

mv "$INSTALL_A/data/secrets/pat.txt" "$TMP/pat-container.bak"
: >"$DOCKER_LOG"
run_with_env "$CLI_A/feedstock-connector" --home "$INSTALL_A" mcp config --json
assert_rc "容器 mcp config 缺少 PAT 退出 2" 2
assert_contains "容器 mcp config 缺少 PAT 提示 setup" "$ERR" "feedstock-connector setup"
assert_eq "容器 mcp config 缺少 PAT 不调用 Docker" "" "$(cat "$DOCKER_LOG")"
cp "$TMP/pat-container.bak" "$INSTALL_A/data/secrets/pat.txt"

# download：一次性容器写入 /data/.download-tmp/<任务>/payload，宿主机校验后原子复制到宿主目标。
DL_DIR="$TMP/dl-out"; mkdir -p "$DL_DIR"
DL_TARGET="$DL_DIR/report.md"
DL_CONTENT="container install download payload $(printf 'y%.0s' $(seq 1 128))"
: >"$DOCKER_LOG"
rm -rf "$DOCKER_STATE/download-snapshot"
FAKE_DOCKER_DOWNLOAD_CONTENT="$DL_CONTENT" run_with_env "$CLI_A/feedstock-connector" --home "$INSTALL_A" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_TARGET" --json
assert_rc "容器 download --json 退出 0" 0
assert_eq "容器 download --json 无 stderr" "" "$ERR"
printf '%s' "$OUT" >"$TMP/download-container.json"
assert_valid_json "$TMP/download-container.json" "容器 download 输出合法 JSON"
assert_eq "download JSON 字段固定" "bytes,content_hash,file_id,path,project_id,sha256" "$("$NODE_BIN" -e 'const j=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8"));process.stdout.write(Object.keys(j).sort().join(","));' "$TMP/download-container.json")"
DL_SHA="$(printf '%s' "$DL_CONTENT" | sha256sum | awk '{print $1}')"
DL_BYTES="$(printf '%s' "$DL_CONTENT" | wc -c | tr -d ' ')"
assert_eq "download path 为宿主目标" "$DL_TARGET" "$(json_field "$TMP/download-container.json" path)"
assert_eq "download project_id" "$DL_PID" "$(json_field "$TMP/download-container.json" project_id)"
assert_eq "download file_id" "$DL_FID" "$(json_field "$TMP/download-container.json" file_id)"
assert_eq "download sha256" "$DL_SHA" "$(json_field "$TMP/download-container.json" sha256)"
assert_eq "download content_hash" "$DL_SHA" "$(json_field "$TMP/download-container.json" content_hash)"
assert_eq "download bytes" "$DL_BYTES" "$(json_field "$TMP/download-container.json" bytes)"
assert_eq "download 写入宿主目标内容" "$DL_CONTENT" "$(cat "$DL_TARGET")"
assert_mode "download 目标权限 0600" "$DL_TARGET" "600"
assert_eq "download 不残留宿主临时文件" "" "$(find "$DL_DIR" -maxdepth 1 -name '.feedstock-download.*' 2>/dev/null)"
assert_eq "download 清理任务临时目录" "" "$(find "$INSTALL_A/data/.download-tmp" -mindepth 1 -maxdepth 1 2>/dev/null)"
assert_mode "download 任务根目录 0700" "$INSTALL_A/data/.download-tmp" "700"
assert_not_contains "download 输出不泄漏 PAT" "$OUT$ERR" "fspat_installer_stub_secret_pat_0123456789"
assert_not_contains "download 输出不泄漏连接器凭据" "$OUT$ERR" "fsc_installer_stub_secret_credential_0123456789"
assert_not_contains "download 输出不含容器临时路径" "$OUT$ERR" "/data/.download-tmp"
DL_LOG="$(cat "$DOCKER_LOG")"
assert_contains "download 运行一次性容器" "$DL_LOG" "run --rm --pull=never --network host"
assert_contains "download 传 --config /data/connector.json 与任务目标" "$DL_LOG" "download --config /data/connector.json --project-id $DL_PID --file-id $DL_FID --out /data/.download-tmp/"
assert_contains "download 向运行时请求 JSON 元数据" "$DL_LOG" "/payload --json"
assert_contains "download 仅挂载 data/ 到 /data" "$DL_LOG" "-v $INSTALL_A/data:/data"
assert_not_contains "download 不挂载目标目录" "$DL_LOG" "$DL_DIR"
assert_not_contains "download 不挂载目标文件" "$DL_LOG" "report.md"
assert_not_contains "download 不使用 --direct" "$DL_LOG" "--direct"
DL_SNAP_TASK="$(find "$DOCKER_STATE/download-snapshot" -mindepth 1 -maxdepth 1 -type d -name 'task.*' 2>/dev/null | head -n1)"
assert_dir "download 在 .download-tmp 下创建任务目录" "$DL_SNAP_TASK"
assert_eq "download 任务目录 0700" "700" "$(stat -c '%a' "$DL_SNAP_TASK" 2>/dev/null || true)"
assert_file "download 任务目录包含 payload" "$DL_SNAP_TASK/payload"
assert_file "download 任务目录包含 owner pid 标记" "$DL_SNAP_TASK/.owner-pid"
assert_eq "download payload 内容正确" "$DL_CONTENT" "$(cat "$DL_SNAP_TASK/payload" 2>/dev/null || true)"

# 人读输出：最终 path 为宿主目标，不出现容器临时路径。
DL_HUMAN="$DL_DIR/human.md"
: >"$DOCKER_LOG"
FAKE_DOCKER_DOWNLOAD_CONTENT="human payload" run_with_env "$CLI_A/feedstock-connector" --home "$INSTALL_A" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_HUMAN"
assert_rc "容器 download 人读输出退出 0" 0
assert_contains "容器 download 人读输出中文摘要" "$OUT" "已下载"
assert_contains "容器 download 人读输出宿主路径" "$OUT" "$DL_HUMAN"
assert_not_contains "容器 download 人读输出不含容器临时路径" "$OUT$ERR" "/data/.download-tmp"
assert_eq "容器 download 人读输出写入目标" "human payload" "$(cat "$DL_HUMAN")"
assert_eq "容器 download 人读输出清理任务目录" "" "$(find "$INSTALL_A/data/.download-tmp" -mindepth 1 -maxdepth 1 2>/dev/null)"

# 目标已存在：未带 --force 在启动容器前失败；--force 覆盖。
printf 'old target\n' >"$DL_TARGET"
: >"$DOCKER_LOG"
run_with_env "$CLI_A/feedstock-connector" --home "$INSTALL_A" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_TARGET"
assert_rc "容器 download 已存在目标未带 --force 退出 1" 1
assert_contains "容器 download 已存在目标中文错误" "$ERR" "目标文件已存在"
assert_eq "容器 download 已存在目标被保留" "old target" "$(cat "$DL_TARGET")"
assert_not_contains "容器 download 已存在目标不启动下载容器" "$(cat "$DOCKER_LOG")" "download --config"
FAKE_DOCKER_DOWNLOAD_CONTENT="forced payload" run_with_env "$CLI_A/feedstock-connector" --home "$INSTALL_A" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_TARGET" --force --json
assert_rc "容器 download --force 退出 0" 0
assert_eq "容器 download --force 覆盖目标" "forced payload" "$(cat "$DL_TARGET")"

# 目标为目录：启动容器前失败。
DL_DIR_TARGET="$DL_DIR/a-dir"; mkdir -p "$DL_DIR_TARGET"
: >"$DOCKER_LOG"
run_with_env "$CLI_A/feedstock-connector" --home "$INSTALL_A" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_DIR_TARGET" --force
assert_rc "容器 download 目标为目录退出 1" 1
assert_contains "容器 download 目录目标中文错误" "$ERR" "目录"
assert_not_contains "容器 download 目录目标不启动下载容器" "$(cat "$DOCKER_LOG")" "download --config"

# 容器失败：透传退出码，清理任务目录，不写目标。
: >"$DOCKER_LOG"
DL_FAIL_TARGET="$DL_DIR/fail.md"
FAKE_DOCKER_DOWNLOAD_EXIT=7 run_with_env "$CLI_A/feedstock-connector" --home "$INSTALL_A" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_FAIL_TARGET" --json
assert_rc "容器 download 透传容器失败退出码" 7
assert_no_file "容器 download 失败不写目标" "$DL_FAIL_TARGET"
assert_eq "容器 download 失败清理任务目录" "" "$(find "$INSTALL_A/data/.download-tmp" -mindepth 1 -maxdepth 1 2>/dev/null)"

# 结果哈希不符（宿主机校验）：失败、保留旧目标、清理临时文件与任务目录。
printf 'keep old target\n' >"$DL_FAIL_TARGET"
FAKE_DOCKER_DOWNLOAD_SHA=0000000000000000000000000000000000000000000000000000000000000000 run_with_env "$CLI_A/feedstock-connector" --home "$INSTALL_A" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_FAIL_TARGET" --force --json
assert_rc "容器 download 哈希不符退出 1" 1
assert_contains "容器 download 哈希不符中文错误" "$ERR" "校验失败"
assert_eq "容器 download 哈希不符保留旧目标" "keep old target" "$(cat "$DL_FAIL_TARGET")"
assert_eq "容器 download 哈希不符清理宿主临时文件" "" "$(find "$DL_DIR" -maxdepth 1 -name '.feedstock-download.*' 2>/dev/null)"
assert_eq "容器 download 哈希不符清理任务目录" "" "$(find "$INSTALL_A/data/.download-tmp" -mindepth 1 -maxdepth 1 2>/dev/null)"

# 连接器未运行：明确错误 + start 下一步，不启动下载容器。
printf 'stopped\n' >"$DOCKER_STATE/container.state"
: >"$DOCKER_LOG"
run_with_env "$CLI_A/feedstock-connector" --home "$INSTALL_A" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_DIR/stopped.md" --json
assert_rc "容器 download 未运行退出 1" 1
assert_contains "容器 download 未运行提示" "$ERR" "未运行"
assert_contains "容器 download 未运行给出 start 下一步" "$ERR" "feedstock-connector start"
assert_not_contains "容器 download 未运行不启动下载容器" "$(cat "$DOCKER_LOG")" "download --config"
printf 'running\n' >"$DOCKER_STATE/container.state"

# PAT 缺失：退出 2，提示 setup，不启动下载容器。
mv "$INSTALL_A/data/secrets/pat.txt" "$TMP/pat-dl.bak"
: >"$DOCKER_LOG"
run_with_env "$CLI_A/feedstock-connector" --home "$INSTALL_A" download --project-id "$DL_PID" --file-id "$DL_FID" --out "$DL_DIR/no-pat.md" --json
assert_rc "容器 download 缺少 PAT 退出 2" 2
assert_contains "容器 download 缺少 PAT 提示" "$ERR" "PAT"
assert_contains "容器 download 缺少 PAT 指向 setup" "$ERR" "feedstock-connector setup"
assert_not_contains "容器 download 缺少 PAT 不启动下载容器" "$(cat "$DOCKER_LOG")" "download --config"
cp "$TMP/pat-dl.bak" "$INSTALL_A/data/secrets/pat.txt"

# ---------------------------------------------------------------------------
# 6. 卸载：默认保留数据、--purge-data、其他实例 CLI/指针保护
# ---------------------------------------------------------------------------
section "卸载与多实例安全"

# 当前指针指向 INSTALL_B。用全局 CLI（CLI_B）加 --home 卸载 INSTALL_A：
# 指针指向其他实例时，不删除全局 CLI 与指针（即使 CLI_A 带 marker）。
: >"$DOCKER_LOG"
run_with_env "$CLI_B/feedstock-connector" --home "$INSTALL_A" uninstall --yes
assert_rc "卸载非当前实例（指针指向其他实例）退出 0" 0
assert_contains "卸载其他实例提示保留 CLI/指针" "$ERR" "保留"
assert_no_file "卸载移除 A 的 app/" "$INSTALL_A/app"
assert_no_file "卸载移除 A 的 connector.sh" "$INSTALL_A/connector.sh"
assert_no_file "卸载移除 A 的 install.env" "$INSTALL_A/install.env"
assert_no_file "卸载移除 A 的 connector.env" "$INSTALL_A/connector.env"
assert_no_file "卸载移除 A 的 install-info.txt" "$INSTALL_A/install-info.txt"
assert_file "卸载默认保留 A 的 data/" "$INSTALL_A/data/storage/sentinel.txt"
assert_file "卸载默认保留 A 的既有数据文件" "$INSTALL_A/data/keep.txt"
assert_contains "卸载 A 停止容器" "$(cat "$DOCKER_LOG")" "down --remove-orphans"
assert_not_contains "卸载 A 不传 --volumes" "$(cat "$DOCKER_LOG")" "--volumes"
assert_eq "卸载 A 不改写当前指针（仍指向 B）" "$INSTALL_B" "$(cat "$POINTER_A")"
assert_file "卸载 A 保留其他实例的全局 CLI" "$CLI_B/feedstock-connector"
assert_file "指针指向其他实例时保守保留 CLI_A" "$CLI_A/feedstock-connector"
assert_no_secrets "卸载 A 输出" "$OUT$ERR"

# 当前指针指向 B：从全局 CLI 卸载 B 应清理自身 CLI、指针与控制入口，默认保留数据。
: >"$DOCKER_LOG"
run_with_env "$CLI_B/feedstock-connector" uninstall --yes
assert_rc "卸载当前实例 B 退出 0" 0
assert_no_file "卸载 B 移除 app/" "$INSTALL_B/app"
assert_no_file "卸载 B 移除 connector.sh" "$INSTALL_B/connector.sh"
assert_no_file "卸载 B 移除 install.env" "$INSTALL_B/install.env"
assert_dir "卸载 B 默认保留 data/" "$INSTALL_B/data"
assert_file "卸载 B 默认保留数据文件" "$INSTALL_B/data/connector.json"
assert_no_file "卸载 B 删除本项目全局 CLI" "$CLI_B/feedstock-connector"
assert_no_file "卸载 B 删除指向自身的当前指针" "$POINTER_A"
assert_no_secrets "卸载 B 输出" "$OUT$ERR"

# 安装 C 用于 --purge-data 与确认拒绝测试。
INSTALL_C="$TMP/install-c"
CLI_C="$TMP/cli-c"
: >"$DOCKER_LOG"
run_with_env bash "$PKG/install-connector.sh" --non-interactive \
  --install-dir "$INSTALL_C" --project-name fc-install-c --port 19046 --cli-dir "$CLI_C"
assert_rc "安装 C 退出 0" 0
assert_eq "安装 C 更新当前指针" "$INSTALL_C" "$(cat "$POINTER_A")"

# 非交互且未显式 --yes：拒绝且不做任何修改。
: >"$DOCKER_LOG"
run_with_env bash "$INSTALL_C/connector.sh" uninstall </dev/null
assert_rc "非交互卸载未传 --yes 退出 2" 2
assert_contains "未传 --yes 提示 --yes" "$ERR" "--yes"
assert_file "拒绝卸载时保留 connector.sh" "$INSTALL_C/connector.sh"
assert_file "拒绝卸载时保留 data/" "$INSTALL_C/data/connector.json"
assert_file "拒绝卸载时保留全局 CLI" "$CLI_C/feedstock-connector"

# --purge-data 但未 --yes：同样拒绝，不删除数据。
run_with_env bash "$INSTALL_C/connector.sh" uninstall --purge-data </dev/null
assert_rc "非交互 --purge-data 未传 --yes 退出 2" 2
assert_file "--purge-data 被拒绝时保留 data/" "$INSTALL_C/data/connector.json"
assert_eq "--purge-data 被拒绝时未启动卸载容器操作" "" "$(cat "$DOCKER_LOG")"

# --purge-data --yes：删除数据、控制入口、CLI 与指针。
run_with_env bash "$INSTALL_C/connector.sh" uninstall --purge-data --yes
assert_rc "--purge-data --yes 卸载退出 0" 0
assert_no_file "--purge-data 删除 data/" "$INSTALL_C/data"
assert_no_file "卸载清理 C 的 connector.sh" "$INSTALL_C/connector.sh"
assert_no_file "卸载清理 C 的空安装目录" "$INSTALL_C"
assert_no_file "卸载清理 C 的全局 CLI" "$CLI_C/feedstock-connector"
assert_no_file "卸载清理指向 C 的当前指针" "$POINTER_A"
assert_no_secrets "卸载 C 输出" "$OUT$ERR"

# ---------------------------------------------------------------------------
# 7. 汇总
# ---------------------------------------------------------------------------
if [ -s "$HOST_TRUST_GUARD_LOG" ]; then
  fail "测试全程未触发真实宿主信任命令（sudo/install/update-*/certutil 守卫未命中）" "$(cat "$HOST_TRUST_GUARD_LOG")"
else
  pass "测试全程未触发真实宿主信任命令（sudo/install/update-*/certutil 守卫未命中）"
fi
printf '\n== 汇总 ==\n'
printf 'pass: %d, fail: %d\n' "$PASS" "$FAIL"
if [ "$FAIL" -gt 0 ]; then
  printf '失败项：\n' >&2
  for item in "${FAILED[@]}"; do printf '  - %s\n' "$item" >&2; done
  exit 1
fi
exit 0

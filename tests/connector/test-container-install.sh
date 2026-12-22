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
COMPOSE_TEMPLATE="$ROOT/docker/connector-compose.yaml"

NODE_BIN="$(command -v node || true)"
PYTHON_BIN="$(command -v python3 || true)"
if [ -z "$NODE_BIN" ]; then echo "node is required for tests/connector/test-container-install.sh" >&2; exit 1; fi
if [ -z "$PYTHON_BIN" ]; then echo "python3 is required for tests/connector/test-container-install.sh" >&2; exit 1; fi
for c in openssl tar sha256sum stat id awk sed grep; do
  command -v "$c" >/dev/null 2>&1 || { echo "missing required command: $c" >&2; exit 1; }
done
for f in "$INSTALLER" "$PKG_SCRIPT" "$CONTROL_TEMPLATE" "$CLI_TEMPLATE" "$CLI_HELPER" "$COMPOSE_TEMPLATE"; do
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
      PKG_VERSION="$PKG_VERSION" \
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

BASE_PATH="$PATH"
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
    # 容器内 node 扫描：输入请求 JSON，输出 NUL 分隔的 local_disk_path 列表。
    for arg in "$@"; do
      case "$arg" in
        *FEEDSTOCK_INGEST_PATH_SCAN_V1*) node "$FAKE_DOCKER_STUB_DIR/scan.js"; exit $? ;;
      esac
    done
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
      if [ "$json" -eq 1 ]; then
        if [ "$sub" = "info" ]; then
          printf '{"install_format":1,"install_kind":"%s","install_dir":"%s","config_path":"%s/connector.json","pat_file":"%s/secrets/pat.txt","center_url":"https://127.0.0.1:19443","control_entry":"%s","source_version":"%s"}\n' \
            "$kind" "$install_dir" "$display_data_dir" "$display_data_dir" "$control_entry" "$source_version"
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
      data_src=""; listen_port="9044"; prev=""
      for a in "$@"; do
        if [ "$prev" = "-v" ]; then case "$a" in *:/data) data_src="${a%:/data}" ;; esac; fi
        if [ "$prev" = "--listen-port" ]; then listen_port="$a"; fi
        prev="$a"
      done
      if [ -n "$data_src" ]; then
        mkdir -p "$data_src/secrets" "$data_src/storage"
        cat >"$data_src/connector.json" <<JSON
{
  "connector_id": "11111111-1111-4111-8111-111111111111",
  "credential": "fsc_installer_stub_secret_credential_0123456789",
  "center_url": "https://127.0.0.1:19443",
  "listen_host": "0.0.0.0",
  "listen_port": $listen_port,
  "tls_cert_file": "/data/secrets/tls.crt",
  "tls_key_file": "/data/secrets/tls.key",
  "public_fetch_url": "https://127.0.0.1:$listen_port/v1/files/content",
  "local_api_url": "https://127.0.0.1:$listen_port",
  "storage_dir": "/data/storage",
  "allowed_origins": [],
  "software_version": "$PKG_VERSION",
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
    if [ "$has_ingest" -eq 1 ]; then
      if [ -n "${FAKE_DOCKER_STDIN:-}" ]; then cat >"$FAKE_DOCKER_STDIN"; fi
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

write_scan_js() {
  cat >"$STUB_BIN/scan.js" <<'SCAN_JS'
'use strict';
const fs = require('fs');
let raw = '';
try { raw = fs.readFileSync(0, 'utf8'); } catch { process.stderr.write('read-failed\n'); process.exit(4); }
let req;
try { req = JSON.parse(raw); } catch { process.stderr.write('invalid-json\n'); process.exit(3); }
const out = [];
const seen = new Set();
const add = (p) => { if (typeof p === 'string' && p.length > 0 && !seen.has(p)) { seen.add(p); out.push(p); } };
if (req && Array.isArray(req.files)) {
  for (const f of req.files) { if (f && typeof f === 'object') add(f.local_disk_path); }
}
for (const p of out) process.stdout.write(p + '\0');
SCAN_JS
}

write_fake_docker
write_scan_js

# 构造测试用发布包：与真实容器包一致的顶层布局（RELEASE-INFO、images、docker、安装器与公共模板）。
make_fake_package() {
  local pkg="$1"
  mkdir -p "$pkg/docker" "$pkg/images"
  cp "$INSTALLER" "$pkg/install-connector.sh"
  cp "$CONTROL_TEMPLATE" "$pkg/connector-control.sh"
  cp "$CLI_TEMPLATE" "$pkg/connector-cli.sh"
  cp "$CLI_HELPER" "$pkg/connector-cli-install.sh"
  cp "$COMPOSE_TEMPLATE" "$pkg/docker/connector-compose.yaml"
  printf 'fake connector image tar\n' >"$pkg/images/connector.tar"
  cat >"$pkg/RELEASE-INFO" <<EOF
name=feedstock-connector
format=1
version=${PKG_VERSION}
commit=${PKG_COMMIT}
created_at=2026-01-01T00:00:00Z
pattern=container
image=feedstock-connector:${PKG_VERSION}
platform=linux/${HOST_ARCH}
EOF
  cat >"$pkg/images/manifest.env" <<EOF
IMAGE_FORMAT=1
IMAGE_ARCH=linux/${HOST_ARCH}
IMAGE_CONNECTOR_NAME=feedstock-connector:${PKG_VERSION}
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

PKG_TEXT="$(cat "$PKG_SCRIPT")"
for f in connector-control.sh connector-cli.sh connector-cli-install.sh; do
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
# 预置旧技能目录（顶层与 data/），首次安装应清理且不因白名单拒绝。
mkdir -p "$INSTALL_A/skills/feedstock-data-governance" "$INSTALL_A/data/skills/feedstock-data-governance"
printf 'old skill\n' >"$INSTALL_A/skills/feedstock-data-governance/SKILL.md"
printf 'old skill\n' >"$INSTALL_A/data/skills/feedstock-data-governance/SKILL.md"
printf 'pre-existing data\n' >"$INSTALL_A/data/keep.txt"

: >"$DOCKER_LOG"
run_with_env bash "$PKG/install-connector.sh" --non-interactive \
  --install-dir "$INSTALL_A" --project-name "$PROJECT_A" --port "$PORT_A" --cli-dir "$CLI_A"
assert_rc "首次安装退出 0" 0
assert_contains "首次安装以一次性容器运行 setup（固定 /data 与端口）" "$(cat "$DOCKER_LOG")" "setup --install-dir /data --listen-port $PORT_A --public-fetch-url https://localhost:$PORT_A/v1/files/content --non-interactive"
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
assert_eq "install.env PROJECT_NAME" "$PROJECT_A" "$(env_get "$STATE_A" PROJECT_NAME)"
assert_eq "install.env CONNECTOR_IMAGE" "${PROJECT_A}-connector:${PKG_VERSION}" "$(env_get "$STATE_A" CONNECTOR_IMAGE)"
assert_eq "install.env CONNECTOR_UID" "$(id -u)" "$(env_get "$STATE_A" CONNECTOR_UID)"
assert_eq "install.env HOST_GID" "$(id -g)" "$(env_get "$STATE_A" HOST_GID)"
assert_eq "install.env HOST_UID" "$(id -u)" "$(env_get "$STATE_A" HOST_UID)"
assert_eq "install.env SOURCE_VERSION" "$PKG_VERSION" "$(env_get "$STATE_A" SOURCE_VERSION)"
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
assert_eq "info source_version" "$PKG_VERSION" "$(json_field "$TMP/info-a.json" source_version)"

# PATH 调用：模拟新终端在任意目录直接调用 feedstock-connector。
RUN_PATH="$CLI_A:$STUB_BIN:$BASE_PATH" run_with_env bash -c 'feedstock-connector --version'
assert_rc "PATH 中 feedstock-connector --version 退出 0" 0
assert_contains "全局 CLI --version 使用安装版本" "$OUT" "feedstock-connector $PKG_VERSION"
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
  assert_contains "默认位置 CLI 版本正确" "$OUT" "feedstock-connector $PKG_VERSION"
fi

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
assert_eq "升级保留 INSTALLED_AT" "$INSTALLED_AT_A" "$(env_get "$STATE_A" INSTALLED_AT)"
assert_eq "升级保留 INSTALL_KIND=container" "container" "$(env_get "$STATE_A" INSTALL_KIND)"
assert_eq "升级保持 GLOBAL_CLI_PATH" "$CLI_A/feedstock-connector" "$(env_get "$STATE_A" GLOBAL_CLI_PATH)"
assert_eq "升级后指针仍指向本实例" "$INSTALL_A" "$(cat "$POINTER_A")"
assert_contains "升级自动更新 marker 全局 CLI（无需 --force-cli）" "$OUT$ERR" "全局 CLI 已更新"
assert_contains "升级输出显示全局 CLI 路径" "$OUT$ERR" "$CLI_A/feedstock-connector"
assert_no_secrets "升级输出" "$OUT$ERR"

# --reconfigure：停服后重新运行 setup，仍保留 data/ 与既有数据文件。
: >"$DOCKER_STATE/setup-count"
: >"$DOCKER_LOG"
run_with_env bash "$PKG/install-connector.sh" --non-interactive \
  --install-dir "$INSTALL_A" --project-name "$PROJECT_A" --port "$PORT_A" --cli-dir "$CLI_A" --reconfigure
assert_rc "同目录 --reconfigure 退出 0" 0
assert_eq "--reconfigure 重新运行 setup" "1" "$(wc -l <"$DOCKER_STATE/setup-count" | tr -d ' ')"
assert_contains "--reconfigure 先停止容器" "$(cat "$DOCKER_LOG")" "down --remove-orphans"
assert_contains "--reconfigure 重新启动容器" "$(cat "$DOCKER_LOG")" "up -d"
assert_file "--reconfigure 保留 data/ 既有文件" "$INSTALL_A/data/keep.txt"
assert_eq "--reconfigure 保留 INSTALLED_AT" "$INSTALLED_AT_A" "$(env_get "$STATE_A" INSTALLED_AT)"
assert_eq "--reconfigure 保留 GLOBAL_CLI_PATH" "$CLI_A/feedstock-connector" "$(env_get "$STATE_A" GLOBAL_CLI_PATH)"
assert_eq "--reconfigure 后指针仍指向本实例" "$INSTALL_A" "$(cat "$POINTER_A")"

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
CONNECTOR_IMAGE=fc-switch-connector:${PKG_VERSION}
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
assert_contains "冲突解决后版本正确" "$OUT" "feedstock-connector $PKG_VERSION"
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
  run_pty_install $'\n\n\ny\nn\n' "$INSTALL_PTY1" fc-install-pty1 19049 "$CLI_PTY1"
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
  run_pty_install $'\n\n\ny\ny\n' "$INSTALL_PTY2" fc-install-pty2 19051 "$CLI_PTY2"
  assert_rc "交互模式确认替换退出 0" 0
  assert_contains "交互模式确认后写入本项目 marker" "$(cat "$CLI_PTY2/feedstock-connector")" "# feedstock-connector-managed: v1"
  assert_eq "交互模式确认后写入 GLOBAL_CLI_PATH" "$CLI_PTY2/feedstock-connector" "$(env_get "$INSTALL_PTY2/install.env" GLOBAL_CLI_PATH)"
  assert_eq "交互模式确认后更新当前指针" "$INSTALL_PTY2" "$(cat "$HOME_PTY/.config/feedstock-connector/current")"
  assert_no_secrets "交互模式确认输出" "$OUT$ERR"
else
  pass "跳过伪 TTY 交互冲突测试（缺少 util-linux script）"
fi

# ---------------------------------------------------------------------------
# 5. 容器 ingest 宿主绝对路径只读挂载
# ---------------------------------------------------------------------------
section "容器 ingest 宿主路径只读挂载"

run_with_env bash "$INSTALL_A/connector.sh" ingest --help
assert_rc "connector.sh ingest --help 退出 0" 0
assert_contains "ingest 帮助说明宿主路径只读挂载" "$OUT$ERR" "只读挂载"
assert_contains "ingest 帮助提示使用绝对路径" "$OUT$ERR" "绝对路径"
assert_contains "ingest 帮助说明 /data 下路径直接使用" "$OUT$ERR" "/data"
assert_contains "ingest 帮助说明容器系统路径会被拒绝" "$OUT$ERR" "容器系统路径"

# 此时当前指针指向 INSTALL_B，但直接调用 INSTALL_A/connector.sh 不依赖指针。
HOST_SRC="$TMP/host-src"
mkdir -p "$HOST_SRC/sub"
FILE_A="$HOST_SRC/a.md"
FILE_SPACE="$HOST_SRC/b with space.md"
FILE_COLON="$HOST_SRC/colon:name.md"
FILE_MISSING="$HOST_SRC/missing.md"
FILE_UNREADABLE="$HOST_SRC/unreadable.md"
DATA_FILE="$INSTALL_A/data/fixture/local.md"
mkdir -p "$(dirname "$DATA_FILE")"
printf 'alpha\n' >"$FILE_A"
printf 'beta\n' >"$FILE_SPACE"
printf 'colon\n' >"$FILE_COLON"
printf 'unreadable\n' >"$FILE_UNREADABLE"
printf 'local data\n' >"$DATA_FILE"
chmod 0644 "$FILE_A" "$FILE_SPACE" "$FILE_COLON" "$DATA_FILE"
chmod 0000 "$FILE_UNREADABLE"
LINK_SYSTEM="$HOST_SRC/link-to-system"
LINK_FILE="$HOST_SRC/link-to-file"
LINK_DIR="$TMP/link-src"
DATA_LINK="$INSTALL_A/data/fixture/link.md"
ln -s /etc/hostname "$LINK_SYSTEM"
ln -s "$FILE_A" "$LINK_FILE"
ln -s "$HOST_SRC" "$LINK_DIR"
ln -s /etc/hostname "$DATA_LINK"

# 5.1 混合请求：重复宿主路径去重、含空格路径、data/ 下宿主路径、字面 /data 路径。
REQ_MIX="$TMP/req-mix.json"
make_request "$REQ_MIX" \
  "a.md::$FILE_A" \
  "a-dup.md::$FILE_A" \
  "b.md::$FILE_SPACE" \
  "data-local.md::$DATA_FILE" \
  "hello.txt::/data/fixture/hello.txt"
: >"$DOCKER_LOG"
rm -f "$DOCKER_STDIN"
run_with_env bash "$INSTALL_A/connector.sh" ingest --request "$REQ_MIX"
assert_rc "混合宿主路径 ingest 退出 0" 0
assert_contains "ingest 输出 CLI 结果 JSON" "$OUT" '"status":"created"'
INGEST_LINE="$(grep -F 'ingest --config /data/connector.json' "$DOCKER_LOG" | tail -n1 || true)"
assert_contains "ingest 使用固定 /data 配置与 stdin" "$INGEST_LINE" "ingest --config /data/connector.json --request -"
assert_eq "ingest 请求内容原样经 stdin 传入" "$(sha256sum "$REQ_MIX" | awk '{print $1}')" "$(sha256sum "$DOCKER_STDIN" | awk '{print $1}')"
assert_contains "新增宿主只读挂载时一次性容器直接执行接入管道（--direct）" "$INGEST_LINE" "--direct"
assert_contains "ingest 把重复宿主文件只读挂载一次" "$INGEST_LINE" "-v $FILE_A:$FILE_A:ro"
assert_eq "重复 local_disk_path 只构造一个挂载" "1" "$(count_occurrences "$INGEST_LINE" "-v $FILE_A:$FILE_A:ro")"
assert_contains "含空格宿主文件只读挂载" "$INGEST_LINE" "-v $FILE_SPACE:$FILE_SPACE:ro"
assert_contains "data 目录内宿主文件按宿主路径只读挂载" "$INGEST_LINE" "-v $DATA_FILE:$DATA_FILE:ro"
assert_not_contains "字面 /data 路径不重复挂载" "$INGEST_LINE" "-v /data/fixture/hello.txt:"
assert_contains "data 目录仍以可写方式挂载到 /data" "$INGEST_LINE" "-v $INSTALL_A/data:/data"
assert_eq "ingest 仅包含 data 挂载与 3 个宿主文件只读挂载" "4" "$(count_occurrences "$INGEST_LINE" " -v ")"
assert_not_contains "ingest 不挂载整个宿主目录" "$INGEST_LINE" "-v $HOST_SRC:"
assert_not_contains "ingest 不挂载 HOME" "$INGEST_LINE" "-v $TEST_HOME"
assert_not_contains "ingest 不挂载根目录" "$INGEST_LINE" "-v /:"

SCAN_LINE="$(grep -F 'FEEDSTOCK_INGEST_PATH_SCAN_V1' "$DOCKER_LOG" | tail -n1 || true)"
assert_contains "路径扫描使用镜像内 node 与 --entrypoint node" "$SCAN_LINE" "--entrypoint node"
assert_contains "路径扫描不拉取镜像" "$SCAN_LINE" "--pull=never"
assert_contains "路径扫描不开放网络" "$SCAN_LINE" "--network none"
assert_not_contains "路径扫描不挂载宿主数据" "$SCAN_LINE" " -v "
assert_no_secrets "混合 ingest 输出" "$OUT$ERR"

# 5.2 stdin 请求：先暂存请求，再扫描并原样传给 ingest 容器。
REQ_STDIN="$TMP/req-stdin.json"
make_request "$REQ_STDIN" "a.md::$FILE_A" "b.md::$FILE_SPACE"
: >"$DOCKER_LOG"
rm -f "$DOCKER_STDIN"
run_with_env bash "$INSTALL_A/connector.sh" ingest --request - <"$REQ_STDIN"
assert_rc "stdin ingest 退出 0" 0
INGEST_LINE="$(grep -F 'ingest --config /data/connector.json' "$DOCKER_LOG" | tail -n1 || true)"
assert_contains "stdin ingest 挂载宿主文件" "$INGEST_LINE" "-v $FILE_A:$FILE_A:ro"
assert_contains "stdin ingest 挂载第二个宿主文件" "$INGEST_LINE" "-v $FILE_SPACE:$FILE_SPACE:ro"
assert_contains "stdin ingest 新增宿主挂载时使用 --direct" "$INGEST_LINE" "--direct"
assert_eq "stdin ingest 请求内容原样传入" "$(sha256sum "$REQ_STDIN" | awk '{print $1}')" "$(sha256sum "$DOCKER_STDIN" | awk '{print $1}')"

# 5.3 仅 /data 路径：扫描后不新增挂载，仍兼容旧用法。
REQ_DATA="$TMP/req-data.json"
make_request "$REQ_DATA" "hello.txt::/data/fixture/hello.txt"
: >"$DOCKER_LOG"
rm -f "$DOCKER_STDIN"
run_with_env bash "$INSTALL_A/connector.sh" ingest --request "$REQ_DATA"
assert_rc "仅 /data 路径 ingest 退出 0" 0
INGEST_LINE="$(grep -F 'ingest --config /data/connector.json' "$DOCKER_LOG" | tail -n1 || true)"
assert_eq "仅 /data 路径只保留 data 挂载" "1" "$(count_occurrences "$INGEST_LINE" " -v ")"
assert_not_contains "仅 /data 路径不额外只读挂载" "$INGEST_LINE" ":ro"
assert_not_contains "仅 /data 路径不启用 --direct（走 serve 本地 API）" "$INGEST_LINE" "--direct"

# 5.4 请求不含 local_disk_path：不启动额外扫描容器。
REQ_PLAIN="$TMP/req-plain.json"
printf '{"schema_version":"1","from":"container"}\n' >"$REQ_PLAIN"
: >"$DOCKER_LOG"
rm -f "$DOCKER_STDIN"
run_with_env bash "$INSTALL_A/connector.sh" ingest --request "$REQ_PLAIN"
assert_rc "无 local_disk_path 请求 ingest 退出 0" 0
assert_not_contains "无 local_disk_path 时不运行扫描容器" "$(cat "$DOCKER_LOG")" "FEEDSTOCK_INGEST_PATH_SCAN_V1"
assert_not_contains "无 local_disk_path 时不启用 --direct（走 serve 本地 API）" "$(cat "$DOCKER_LOG")" "--direct"
assert_eq "无 local_disk_path 时请求原样传入" "$(sha256sum "$REQ_PLAIN" | awk '{print $1}')" "$(sha256sum "$DOCKER_STDIN" | awk '{print $1}')"

# 5.5 错误路径：相对路径、缺失、不可读、目录、容器系统路径、冒号、非法 JSON。
expect_ingest_reject() { # label expected_rc? (empty for any non-zero) req_file expected_err needle...
  local label="$1" req="$2" needle="$3" expected_rc="${4:-}"
  : >"$DOCKER_LOG"
  rm -f "$DOCKER_STDIN"
  run_with_env bash "$INSTALL_A/connector.sh" ingest --request "$req"
  if [ -n "$expected_rc" ]; then
    assert_rc "$label 退出码 $expected_rc" "$expected_rc"
  else
    assert_nonzero_rc "$label 被拒绝"
  fi
  assert_contains "$label 中文错误" "$ERR" "$needle"
  assert_contains "$label 给出下一步" "$ERR" "下一步"
  assert_not_contains "$label 不启动 ingest 容器" "$(cat "$DOCKER_LOG")" "ingest --config /data/connector.json"
}

REQ_REL="$TMP/req-rel.json"
make_request "$REQ_REL" "rel.md::relative/file.md"
expect_ingest_reject "相对 local_disk_path" "$REQ_REL" "相对" 2
assert_contains "相对路径提示改用绝对路径" "$ERR" "绝对路径"

REQ_MISSING="$TMP/req-missing.json"
make_request "$REQ_MISSING" "missing.md::$FILE_MISSING"
expect_ingest_reject "缺失源文件" "$REQ_MISSING" "不存在" 1

REQ_DIR="$TMP/req-dir.json"
make_request "$REQ_DIR" "dir.md::$HOST_SRC"
expect_ingest_reject "目录 local_disk_path" "$REQ_DIR" "目录" 2

REQ_RESERVED="$TMP/req-reserved.json"
make_request "$REQ_RESERVED" "hostname::/etc/hostname"
expect_ingest_reject "容器系统路径" "$REQ_RESERVED" "容器系统路径" 2
assert_not_contains "系统路径拒绝时不泄露宿主目录列表" "$ERR" "$HOST_SRC"

REQ_COLON="$TMP/req-colon.json"
make_request "$REQ_COLON" "colon.md::$FILE_COLON"
expect_ingest_reject "含冒号路径" "$REQ_COLON" "冒号" 2

# 符号链接与非规范路径：拒绝任何符号链接分量（不能借链接绕过容器系统路径黑名单）。
REQ_SYMLINK_SYS="$TMP/req-symlink-sys.json"
make_request "$REQ_SYMLINK_SYS" "link.md::$LINK_SYSTEM"
expect_ingest_reject "符号链接指向系统路径" "$REQ_SYMLINK_SYS" "符号链接" 2
assert_contains "符号链接拒绝提示规范真实路径" "$ERR" "规范真实路径"
assert_contains "符号链接拒绝提示不要使用符号链接" "$ERR" "不要使用符号链接"

REQ_SYMLINK_FILE="$TMP/req-symlink-file.json"
make_request "$REQ_SYMLINK_FILE" "link.md::$LINK_FILE"
expect_ingest_reject "符号链接指向普通文件" "$REQ_SYMLINK_FILE" "符号链接" 2

REQ_SYMLINK_DIR="$TMP/req-symlink-dir.json"
make_request "$REQ_SYMLINK_DIR" "link.md::$LINK_DIR/a.md"
expect_ingest_reject "路径含符号链接目录" "$REQ_SYMLINK_DIR" "符号链接" 2

REQ_DATA_SYMLINK="$TMP/req-data-symlink.json"
make_request "$REQ_DATA_SYMLINK" "link.md::$DATA_LINK"
expect_ingest_reject "数据目录内符号链接" "$REQ_DATA_SYMLINK" "符号链接" 2
assert_not_contains "数据目录符号链接拒绝时不挂载宿主文件" "$(cat "$DOCKER_LOG")" "-v $DATA_LINK:$DATA_LINK:ro"

# 尾随 / 属于非规范化路径（用法错误退出 2），不会提前按 /data 放行，也不会误报“不存在”。
REQ_DATA_SLASH="$TMP/req-data-slash.json"
make_request "$REQ_DATA_SLASH" "hello.txt::/data/"
expect_ingest_reject "/data/ 尾随斜杠" "$REQ_DATA_SLASH" "规范化" 2
assert_contains "/data/ 拒绝提示末尾 /" "$ERR" "末尾 /"

REQ_FILE_SLASH="$TMP/req-file-slash.json"
make_request "$REQ_FILE_SLASH" "a.md::$FILE_A/"
expect_ingest_reject "普通文件尾随斜杠" "$REQ_FILE_SLASH" "规范化" 2
assert_not_contains "尾随斜杠拒绝时不误报不存在" "$ERR" "不存在"

REQ_BADJSON="$TMP/req-badjson.json"
printf '{"files":[{"local_disk_path":"%s"}\n' "$FILE_A" >"$REQ_BADJSON"
expect_ingest_reject "非法 JSON 请求" "$REQ_BADJSON" "JSON 无效" 2

if [ "$(id -u)" -ne 0 ]; then
  REQ_UNREADABLE="$TMP/req-unreadable.json"
  make_request "$REQ_UNREADABLE" "unreadable.md::$FILE_UNREADABLE"
  expect_ingest_reject "不可读源文件" "$REQ_UNREADABLE" "不可读" 1
else
  pass "跳过不可读源文件测试（root 可读任意文件）"
fi
chmod 0644 "$FILE_UNREADABLE"

# 5.6 非法 JSON 但含 local_disk_path 时，错误信息不包含请求内容。
if printf '%s' "$ERR" | grep -qF 'fspat_'; then fail "非法 JSON 错误不泄漏秘密"; else pass "非法 JSON 错误不泄漏秘密"; fi

# 5.7 通过全局 CLI（指定 --home）提交带宿主路径的请求，验证 SKILL/用户统一入口。
: >"$DOCKER_LOG"
rm -f "$DOCKER_STDIN"
run_with_env "$CLI_B/feedstock-connector" --home "$INSTALL_A" ingest --request "$REQ_MIX"
assert_rc "全局 CLI --home ingest 宿主路径请求退出 0" 0
assert_contains "全局 CLI ingest 输出结果 JSON" "$OUT" '"status":"created"'
INGEST_LINE="$(grep -F 'ingest --config /data/connector.json' "$DOCKER_LOG" | tail -n1 || true)"
assert_contains "全局 CLI ingest 同样挂载宿主文件" "$INGEST_LINE" "-v $FILE_A:$FILE_A:ro"
assert_contains "全局 CLI 宿主路径 ingest 同样使用 --direct" "$INGEST_LINE" "--direct"
assert_eq "全局 CLI ingest 请求内容原样传入" "$(sha256sum "$REQ_MIX" | awk '{print $1}')" "$(sha256sum "$DOCKER_STDIN" | awk '{print $1}')"
assert_no_secrets "全局 CLI ingest 输出" "$OUT$ERR"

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
printf '\n== 汇总 ==\n'
printf 'pass: %d, fail: %d\n' "$PASS" "$FAIL"
if [ "$FAIL" -gt 0 ]; then
  printf '失败项：\n' >&2
  for item in "${FAILED[@]}"; do printf '  - %s\n' "$item" >&2; done
  exit 1
fi
exit 0

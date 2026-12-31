#!/usr/bin/env bash
# 连接器 Linux 容器离线包安装/升级/卸载/全局 CLI/实例控制测试（真实 Docker + fake 中心，隔离项目/目录/端口）。
#
# 使用已构建容器离线包（缺省或与 HEAD 不一致时自动重建）+ tests/connector/fake_center.py；
# 独立 Compose 项目、临时 HOME/XDG/安装目录/端口；不触碰开发栈、人工验收环境、宿主系统信任。
# 覆盖：首次安装（一次性容器 bootstrap setup、app/bin 两二进制、Compose、connector.env 0600、data 挂载到 /data、
# 非 root、host 网络、FEEDSTOCK_CONNECTOR_WORK_ROOT 注入、MCP 五工具/guide/宿主工作根、install.env/install-info.txt、
# 全局 CLI 与 agent CLI/指针、status/info/mcp config/logs）、升级保留 data/（复用镜像）、
# --reconfigure 换端口重建容器、未 --reconfigure 变更端口拒绝、stop/start、卸载（compose down/不删卷/
# 不删镜像/保留 data/CLI 归属清理）、无旧 helper/Node/旧二进制残留。
#
# 用法：bash tests/connector/test-container-install.sh
set -u -o pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd -P)"
PASS=0
FAIL=0
WORK=""
CENTER_PID=""
PROJECT=""
IMAGE_REF=""

ok() { PASS=$((PASS + 1)); printf '  ok  %s\n' "$*"; }
fail() { FAIL=$((FAIL + 1)); printf 'FAIL  %s\n' "$*" >&2; }
section() { printf '\n== %s ==\n' "$*"; }
assert_eq() { if [ "$1" = "$2" ]; then ok "$3"; else fail "$3（期望 [$1]，实际 [$2]）"; fi; }
assert_rc() { if [ "$1" = "$2" ]; then ok "$3"; else fail "$3（期望退出码 $1，实际 $2）"; fi; }
assert_contains() { if grep -qF -- "$1" "$2" 2>/dev/null; then ok "$3"; else fail "$3（未找到 [$1]）"; fi; }
assert_file() { if [ -f "$1" ]; then ok "$2"; else fail "$2（缺少文件 $1）"; fi; }
assert_dir() { if [ -d "$1" ]; then ok "$2"; else fail "$2（缺少目录 $1）"; fi; }
assert_absent() { if [ -e "$1" ] || [ -L "$1" ]; then fail "$2（不应存在 $1）"; else ok "$2"; fi; }
assert_exec() { if [ -x "$1" ]; then ok "$2"; else fail "$2（不可执行 $1）"; fi; }
assert_mode() { local actual; actual="$(stat -c '%a' "$2" 2>/dev/null || true)"; if [ "$actual" = "$1" ]; then ok "$3"; else fail "$3（权限期望 $1，实际 ${actual:-缺失}）"; fi; }

free_port() {
  python3 - <<'PY'
import socket
s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()
PY
}
free_port_pair() {
  local a b
  a="$(free_port)"
  while :; do b="$(free_port)"; [ "$b" != "$a" ] && break; done
  printf '%s %s' "$a" "$b"
}

env_get() {
  local line
  [ -f "$1" ] || return 0
  line="$(grep -m1 "^$2=" "$1" 2>/dev/null || true)"
  printf '%s' "${line#*=}"
}

compose_ps_q() { # install-dir
  local dir="$1"
  [ -f "$dir/connector.env" ] && [ -f "$dir/app/docker/connector-compose.yaml" ] || return 0
  env -u COMPOSE_PROJECT_NAME -u COMPOSE_FILE -u COMPOSE_PROFILES -u COMPOSE_ENV_FILES \
    -u CONNECTOR_IMAGE -u CONNECTOR_PORT -u CONNECTOR_DATA_DIR -u CONNECTOR_UID -u HOST_GID \
    docker compose -p "$PROJECT" --env-file "$dir/connector.env" -f "$dir/app/docker/connector-compose.yaml" ps -q connector 2>/dev/null | head -n1
}

cleanup() {
  if [ -n "${PROJECT:-}" ]; then
    if [ -n "${INSTALL:-}" ] && [ -f "$INSTALL/connector.env" ] && [ -f "$INSTALL/app/docker/connector-compose.yaml" ]; then
      env -u COMPOSE_PROJECT_NAME -u COMPOSE_FILE -u COMPOSE_PROFILES -u COMPOSE_ENV_FILES \
        -u CONNECTOR_IMAGE -u CONNECTOR_PORT -u CONNECTOR_DATA_DIR -u CONNECTOR_UID -u HOST_GID \
        docker compose -p "$PROJECT" --env-file "$INSTALL/connector.env" -f "$INSTALL/app/docker/connector-compose.yaml" down --remove-orphans >/dev/null 2>&1 || true
    fi
    local cids
    cids="$(docker ps -aq --filter "label=com.docker.compose.project=$PROJECT" 2>/dev/null || true)"
    if [ -n "$cids" ]; then docker rm -f $cids >/dev/null 2>&1 || true; fi
    docker images --format '{{.Repository}}:{{.Tag}}' 2>/dev/null | grep -F "$PROJECT-connector:" | while IFS= read -r img; do docker rmi -f "$img" >/dev/null 2>&1 || true; done
  fi
  if [ -n "${CENTER_PID:-}" ] && kill -0 "$CENTER_PID" 2>/dev/null; then
    kill "$CENTER_PID" 2>/dev/null || true
    for _ in 1 2 3 4 5 6 7 8 9 10; do kill -0 "$CENTER_PID" 2>/dev/null || break; sleep 0.2; done
    kill -9 "$CENTER_PID" 2>/dev/null || true
  fi
  if [ -z "${CONNECTOR_TEST_KEEP_WORK:-}" ] && [ -n "${WORK:-}" ] && [ -d "$WORK" ]; then rm -rf "$WORK"; fi
  return 0
}
trap cleanup EXIT

command -v docker >/dev/null 2>&1 || { echo "FAIL: 需要 Docker（未找到 docker 命令）" >&2; exit 1; }
docker info >/dev/null 2>&1 || { echo "FAIL: Docker daemon 不可用（请启动 Docker 后重试）" >&2; exit 1; }
docker compose version >/dev/null 2>&1 || { echo "FAIL: 需要 Docker Compose 插件（docker compose）" >&2; exit 1; }

# 默认为仓库内 tmp/ 下的隔离目录：Docker daemon 需能看到 bind mount 源（部分沙箱的 /tmp 为会话私有）。
# 可用 CONNECTOR_TEST_TMPDIR 覆盖。
WORK_ROOT="${CONNECTOR_TEST_TMPDIR:-$ROOT/tmp/connector-test-work}"
mkdir -p "$WORK_ROOT" || exit 1
WORK="$(mktemp -d "$WORK_ROOT/run.XXXXXX")" || exit 1
export HOME="$WORK/home"
export XDG_CONFIG_HOME="$WORK/xdg"
mkdir -p "$HOME" "$XDG_CONFIG_HOME"

# ---------------------------------------------------------------------------
# 包准备（缺省或与 HEAD 不一致时重建）
# ---------------------------------------------------------------------------
HEAD="$(git -C "$ROOT" rev-parse HEAD)"
TAR="${CONNECTOR_CONTAINER_TAR:-}"
if [ -z "$TAR" ]; then
  if [ -f "$ROOT/tmp/connector-container-package/package-info.txt" ]; then
    TAR="$(sed -n 's/^package: //p' "$ROOT/tmp/connector-container-package/package-info.txt" | head -n1)"
    PKG_COMMIT="$(sed -n 's/^commit: //p' "$ROOT/tmp/connector-container-package/package-info.txt" | head -n1)"
  else
    PKG_COMMIT=""
  fi
  if [ -z "$TAR" ] || [ ! -f "$TAR" ] || [ "${PKG_COMMIT:-}" != "$HEAD" ]; then
    echo "构建 Linux 连接器容器离线包（HEAD ${HEAD:0:9}）..." >&2
    bash "$ROOT/scripts/package-connector-container.sh" --rebuild >/dev/null 2>&1 || { echo "FAIL: 构建容器离线包失败" >&2; exit 1; }
    TAR="$(sed -n 's/^package: //p' "$ROOT/tmp/connector-container-package/package-info.txt" | head -n1)"
  fi
fi
[ -n "$TAR" ] && [ -f "$TAR" ] || { echo "FAIL: 找不到容器离线包（$TAR）" >&2; exit 1; }
mkdir -p "$WORK/pkg"
tar -xzf "$TAR" -C "$WORK/pkg" || { echo "FAIL: 解压容器离线包失败" >&2; exit 1; }
PKG="$(find "$WORK/pkg" -mindepth 1 -maxdepth 1 -type d | head -n1)"
RELEASE_VERSION="$(sed -n 's/^release_version=//p' "$PKG/RELEASE-INFO")"
APP_VERSION="$(sed -n 's/^version=//p' "$PKG/RELEASE-INFO")"
printf '包: %s（版本 %s）\n' "$(basename "$PKG")" "$RELEASE_VERSION"

# fake 中心
mkdir -p "$WORK/center"
python3 "$ROOT/tests/connector/fake_center.py" --workdir "$WORK/center" --username alice --password 'AlicePassw0rd!' >"$WORK/center/out.log" 2>"$WORK/center/err.log" &
CENTER_PID=$!
for _ in $(seq 1 100); do [ -f "$WORK/center/center.json" ] && break; sleep 0.1; done
[ -f "$WORK/center/center.json" ] || { echo "FAIL: fake 中心未启动" >&2; cat "$WORK/center/err.log" >&2; exit 1; }
CENTER_URL="$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["url"])' "$WORK/center/center.json")"
CA_FP="$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["ca_fingerprint"])' "$WORK/center/center.json")"
printf 'AlicePassw0rd!' >"$WORK/alice-pw.txt"; chmod 0600 "$WORK/alice-pw.txt"

PROJECT="fc-test-$$"
INSTALL="$WORK/install"
CLI_DIR="$WORK/cli-bin"
IMAGE_REF="${PROJECT}-connector:${RELEASE_VERSION}"
po="$(free_port)"; mo="$(free_port)"
while [ "$mo" = "$po" ]; do mo="$(free_port)"; done
PORT="$po"; MPORT="$mo"

run_installer() {
  bash "$PKG/install-connector.sh" "$@"
}

wait_container_healthy() { # install-dir timeout
  local dir="$1" timeout="$2" i cid status
  for i in $(seq 1 $((timeout * 2))); do
    cid="$(compose_ps_q "$dir" || true)"
    if [ -n "$cid" ]; then
      status="$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$cid" 2>/dev/null || true)"
      case "$status" in healthy|running) return 0 ;; esac
    fi
    sleep 0.5
  done
  return 1
}

wait_online() { # cli timeout
  local cli="$1" timeout="$2" i out
  for i in $(seq 1 $((timeout * 2))); do
    out="$("$cli" --home "$INSTALL" status --json 2>/dev/null || true)"
    if printf '%s' "$out" | grep -q '"online": true'; then return 0; fi
    sleep 0.5
  done
  return 1
}

# 校验本地 MCP：五工具、initialize.instructions、guide 与容器实例的宿主工作根（不打印 PAT/指南全文）。
assert_mcp_surface() { # install-dir mcp-port pat-file spec-file
  python3 - "$1" "$2" "$3" "$4" <<'PY'
import http.client, json, os, sys
install_dir, port, pat_file, spec_file = sys.argv[1:5]
port = int(port)
pat = open(pat_file, encoding="utf-8").read().strip()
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

init = rpc({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2025-11-25", "capabilities": {}, "clientInfo": {"name": "container-test", "version": "1.0"}}})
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
import re as _re
if "secrets/pat.txt" in gtext or "connector.json" in gtext or _re.search(r"(?<![A-Za-z0-9_.-])/data(?:/|\b)(?![-A-Za-z0-9_])", gtext):
    raise SystemExit("MCP guide 泄露自身配置/凭据路径或容器内路径")

root = rpc({"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": {"name": "feedstock_get_ingest_work_root", "arguments": {}}})
rres = root.get("result") or {}
rtext = (rres.get("content") or [{}])[0].get("text", "")
rdata = json.loads(rtext)
want_root = os.path.realpath(os.path.join(install_dir, "data"))
got_root = os.path.realpath(str(rdata.get("work_root", "")))
if got_root != want_root:
    raise SystemExit(f"MCP work_root 不符: {got_root!r} != {want_root!r}")
if got_root == "/data" or got_root.startswith("/data/"):
    raise SystemExit("MCP work_root 不应返回容器内 /data")
if "work_root" not in (rres.get("structuredContent") or {}):
    raise SystemExit("MCP work_root 缺少 structuredContent")
if pat in json.dumps(root, ensure_ascii=False):
    raise SystemExit("MCP work_root 泄露 PAT")
print("mcp-ok")
PY
}

data_hash() { ( cd "$1/data" && find . -type f ! -path './.ingest-tmp/*' -printf '%P\n' | LC_ALL=C sort | while IFS= read -r f; do sha256sum "$f"; done ); }

# ---------------------------------------------------------------------------
section "A. 首次安装（真实 Docker + fake 中心；跳过宿主信任）"
# ---------------------------------------------------------------------------
run_installer --non-interactive --install-dir "$INSTALL" --project-name "$PROJECT" --port "$PORT" --mcp-port "$MPORT" \
  --no-trust-system-ca --cli-dir "$CLI_DIR" -- \
  --center-url "$CENTER_URL" --ca-fingerprint "$CA_FP" --username alice --password-file "$WORK/alice-pw.txt" \
  --external-ip 127.0.0.1 --public-fetch-origin "https://127.0.0.1:$PORT" >"$WORK/install.log" 2>&1; rc=$?
assert_rc 0 "$rc" "首次安装退出码"
if [ "$rc" -ne 0 ]; then tail -n 50 "$WORK/install.log" >&2; echo '--- center err' >&2; tail -n 20 "$WORK/center/err.log" >&2 || true; fi
assert_contains "安装完成" "$WORK/install.log" "安装摘要"

# 布局/权限
assert_exec "$INSTALL/app/bin/feedstock-connector" "app/bin/feedstock-connector 可执行"
assert_exec "$INSTALL/app/bin/feedstock-connector-agent" "app/bin/feedstock-connector-agent 可执行"
assert_absent "$INSTALL/app/bin/feedstock-connector-download" "app/bin 不安装旧 feedstock-connector-download"
assert_absent "$INSTALL/app/bin/feedstock-connector-ingest" "app/bin 不安装旧 feedstock-connector-ingest"
assert_file "$INSTALL/app/docker/connector-compose.yaml" "app/docker/connector-compose.yaml 存在"
assert_exec "$INSTALL/connector.sh" "connector.sh 可执行"
assert_file "$INSTALL/connector.env" "connector.env 存在"
assert_mode 600 "$INSTALL/connector.env" "connector.env 权限 0600"
assert_file "$INSTALL/install.env" "install.env 存在"
assert_file "$INSTALL/install-info.txt" "install-info.txt 存在"
assert_file "$INSTALL/data/connector.json" "connector.json 存在"
assert_mode 600 "$INSTALL/data/connector.json" "connector.json 权限 0600"
assert_mode 700 "$INSTALL/data/secrets" "secrets/ 权限 0700"
assert_absent "$INSTALL/app/docs" "app/ 无 docs/"
assert_absent "$INSTALL/app/README.md" "app/ 无 README"
assert_absent "$INSTALL/app/config.example.json" "app/ 无 config.example.json"
assert_absent "$INSTALL/connector-ca-trust.sh" "无 connector-ca-trust.sh"
assert_absent "$INSTALL/connector-control.sh" "无 connector-control.sh"
assert_absent "$INSTALL/.download-tmp" "无旧 .download-tmp"

# install.env / connector.env
assert_eq "1" "$(env_get "$INSTALL/install.env" INSTALL_FORMAT)" "INSTALL_FORMAT=1"
assert_eq "container" "$(env_get "$INSTALL/install.env" INSTALL_KIND)" "INSTALL_KIND=container"
assert_eq "$PROJECT" "$(env_get "$INSTALL/install.env" PROJECT_NAME)" "PROJECT_NAME"
assert_eq "$INSTALL" "$(env_get "$INSTALL/install.env" INSTALL_DIR)" "INSTALL_DIR"
assert_eq "$INSTALL/data" "$(env_get "$INSTALL/install.env" CONNECTOR_DATA_DIR)" "CONNECTOR_DATA_DIR"
assert_eq "$PORT" "$(env_get "$INSTALL/install.env" CONNECTOR_PORT)" "CONNECTOR_PORT"
assert_eq "$MPORT" "$(env_get "$INSTALL/install.env" MCP_PORT)" "MCP_PORT"
assert_eq "$IMAGE_REF" "$(env_get "$INSTALL/install.env" CONNECTOR_IMAGE)" "CONNECTOR_IMAGE"
assert_eq "$RELEASE_VERSION" "$(env_get "$INSTALL/install.env" SOURCE_VERSION)" "SOURCE_VERSION"
assert_eq "$APP_VERSION" "$(env_get "$INSTALL/install.env" SOURCE_APP_VERSION)" "SOURCE_APP_VERSION"
assert_eq "skipped" "$(env_get "$INSTALL/install.env" CA_TRUST_STATE)" "CA_TRUST_STATE=skipped"
assert_eq "$CLI_DIR/feedstock-connector" "$(env_get "$INSTALL/install.env" GLOBAL_CLI_PATH)" "GLOBAL_CLI_PATH"
installed_at="$(env_get "$INSTALL/install.env" INSTALLED_AT)"
[ -n "$installed_at" ] && ok "INSTALLED_AT 已写入" || fail "INSTALLED_AT 缺失"
assert_eq "$PROJECT" "$(env_get "$INSTALL/connector.env" COMPOSE_PROJECT_NAME)" "connector.env COMPOSE_PROJECT_NAME"
assert_eq "$IMAGE_REF" "$(env_get "$INSTALL/connector.env" CONNECTOR_IMAGE)" "connector.env CONNECTOR_IMAGE"
assert_eq "$INSTALL/data" "$(env_get "$INSTALL/connector.env" CONNECTOR_DATA_DIR)" "connector.env CONNECTOR_DATA_DIR"
if [ "$(id -u)" = "0" ]; then
  assert_eq "10001" "$(env_get "$INSTALL/connector.env" CONNECTOR_UID)" "connector.env CONNECTOR_UID（root 安装映射 10001）"
else
  assert_eq "$(id -u)" "$(env_get "$INSTALL/connector.env" CONNECTOR_UID)" "connector.env CONNECTOR_UID（非 root 安装为当前用户）"
fi
assert_eq "$(id -g)" "$(env_get "$INSTALL/connector.env" HOST_GID)" "connector.env HOST_GID"
assert_contains 'FEEDSTOCK_CONNECTOR_WORK_ROOT=${CONNECTOR_DATA_DIR}' "$INSTALL/app/docker/connector-compose.yaml" "Compose 注入 FEEDSTOCK_CONNECTOR_WORK_ROOT"

# 容器内配置为 /data 视图
python3 - "$INSTALL/data/connector.json" <<'PY' && ok "connector.json 路径为容器 /data 视图" || fail "connector.json 路径不是容器 /data 视图"
import json, sys
cfg = json.load(open(sys.argv[1], encoding="utf-8"))
for key in ("ca_cert_file", "tls_cert_file", "tls_key_file", "storage_dir"):
    if not str(cfg.get(key, "")).startswith("/data/"):
        print(key, cfg.get(key), file=sys.stderr); sys.exit(1)
if cfg["storage_dir"] != "/data/storage":
    print("storage_dir", cfg.get("storage_dir"), file=sys.stderr); sys.exit(1)
PY
container_listen="$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["listen_port"])' "$INSTALL/data/connector.json")"
container_mcp="$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["mcp_listen_port"])' "$INSTALL/data/connector.json")"
assert_eq "$PORT" "$container_listen" "容器配置 listen_port"
assert_eq "$MPORT" "$container_mcp" "容器配置 mcp_listen_port"

# 全局 CLI / agent CLI / 指针
assert_exec "$CLI_DIR/feedstock-connector" "全局 CLI 已安装"
assert_exec "$CLI_DIR/feedstock-connector-agent" "agent CLI 已安装"
assert_absent "$CLI_DIR/feedstock-connector-download" "CLI 目录不安装旧 feedstock-connector-download"
assert_absent "$CLI_DIR/feedstock-connector-ingest" "CLI 目录不安装旧 feedstock-connector-ingest"
assert_eq "feedstock-connector $RELEASE_VERSION" "$("$CLI_DIR/feedstock-connector" --version | head -n1)" "全局 CLI --version"
assert_eq "feedstock-connector-agent $RELEASE_VERSION" "$("$CLI_DIR/feedstock-connector-agent" --version | head -n1)" "agent CLI --version"
assert_eq "$INSTALL" "$(cat "$XDG_CONFIG_HOME/feedstock-connector/current" 2>/dev/null)" "指针指向安装目录"
assert_mode 600 "$XDG_CONFIG_HOME/feedstock-connector/current" "指针权限 0600"

# 容器运行态
wait_container_healthy "$INSTALL" 60 && ok "容器健康" || fail "容器未健康"
CID1="$(compose_ps_q "$INSTALL")"
[ -n "$CID1" ] && ok "容器已创建" || fail "未找到容器"
assert_eq "running" "$(docker inspect -f '{{.State.Status}}' "$CID1" 2>/dev/null)" "容器状态 running"
assert_eq "host" "$(docker inspect -f '{{.HostConfig.NetworkMode}}' "$CID1" 2>/dev/null)" "容器使用 host 网络"
uid_in_container="$(docker exec "$CID1" id -u 2>/dev/null || true)"
[ -n "$uid_in_container" ] && [ "$uid_in_container" != "0" ] && ok "容器以非 root 运行（uid=$uid_in_container）" || fail "容器以 root 运行或无法检查（uid=${uid_in_container:-未知}）"
mounts="$(docker inspect -f '{{range .Mounts}}{{.Source}}:{{.Destination}} {{end}}' "$CID1" 2>/dev/null || true)"
if printf '%s' "$mounts" | grep -qF "$INSTALL/data:/data"; then ok "data/ 挂载到容器 /data"; else fail "容器挂载不符合预期（$mounts）"; fi
if docker exec "$CID1" sh -c 'test -x /app/bin/feedstock-connector && test -x /app/bin/feedstock-connector-agent && ! test -e /app/bin/feedstock-connector-download && ! test -e /app/bin/feedstock-connector-ingest && ! command -v node >/dev/null 2>&1 && ! command -v npm >/dev/null 2>&1 && test -s /etc/ssl/certs/ca-certificates.crt' >/dev/null 2>&1; then
  ok "容器内两二进制/无旧二进制/无 Node/CA 证书检查通过"
else
  fail "容器内两二进制/无旧二进制/无 Node/CA 证书检查失败"
fi
container_agent_ver="$(docker exec "$CID1" /app/bin/feedstock-connector-agent --version 2>/dev/null | head -n1 | tr -d '\r' || true)"
assert_eq "feedstock-connector-agent $RELEASE_VERSION" "$container_agent_ver" "容器内 agent CLI --version"
container_work_root="$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$CID1" 2>/dev/null | sed -n 's/^FEEDSTOCK_CONNECTOR_WORK_ROOT=//p' | head -n1)"
assert_eq "$INSTALL/data" "$container_work_root" "容器环境变量 FEEDSTOCK_CONNECTOR_WORK_ROOT 为宿主数据目录"
wait_online "$CLI_DIR/feedstock-connector" 10 && ok "status online=true（中心收到容器心跳）" || fail "容器未在中心在线"
mcp_out="$(assert_mcp_surface "$INSTALL" "$MPORT" "$INSTALL/data/secrets/pat.txt" "$ROOT/spec/mcp/server.json" 2>&1)" && ok "MCP 五工具/instructions/guide/宿主 work_root 符合契约（容器实例）" || fail "MCP 契约检查失败: $(printf '%s' "$mcp_out" | head -c 300)"

"$CLI_DIR/feedstock-connector" --home "$INSTALL" status --json >"$WORK/status.json" 2>/dev/null
python3 - "$WORK/status.json" "$INSTALL" <<'PY' && ok "status --json 固定 8 字段（container/running/online）" || fail "status --json 不符"
import json, sys
data = json.load(open(sys.argv[1], encoding="utf-8"))
want = ["install_kind", "install_dir", "config_path", "pat_file", "center_url", "process_state", "online", "control_entry"]
if list(data.keys()) != want or data["install_kind"] != "container" or data["install_dir"] != sys.argv[2] or data["process_state"] != "running" or data["online"] is not True:
    print(data, file=sys.stderr); sys.exit(1)
PY
"$CLI_DIR/feedstock-connector" --home "$INSTALL" info --json >"$WORK/info.json" 2>/dev/null
python3 - "$WORK/info.json" "$MPORT" "$RELEASE_VERSION" <<'PY' && ok "info --json 固定 9 字段（source_version/mcp_url）" || fail "info --json 不符"
import json, sys
data = json.load(open(sys.argv[1], encoding="utf-8"))
want = ["install_format", "install_kind", "install_dir", "config_path", "pat_file", "center_url", "control_entry", "source_version", "mcp_url"]
if list(data.keys()) != want or data["mcp_url"] != f"http://127.0.0.1:{sys.argv[2]}/mcp" or data["source_version"] != sys.argv[3]:
    print(data, file=sys.stderr); sys.exit(1)
PY
"$CLI_DIR/feedstock-connector" --home "$INSTALL" mcp config --client >"$WORK/mcp-client.json" 2>/dev/null
python3 - "$WORK/mcp-client.json" "$MPORT" <<'PY' && ok "mcp config --client 输出 HTTP 回环 URL" || fail "mcp config --client 不符"
import json, sys
srv = json.load(open(sys.argv[1], encoding="utf-8"))["mcpServers"]["feedstock_mcp"]
if set(srv.keys()) != {"url", "headers"} or srv["url"] != f"http://127.0.0.1:{sys.argv[2]}/mcp":
    print(srv, file=sys.stderr); sys.exit(1)
PY
"$CLI_DIR/feedstock-connector" --home "$INSTALL" mcp config --json >"$WORK/mcp-json.json" 2>/dev/null
python3 - "$WORK/mcp-json.json" "$INSTALL/data" <<'PY' && ok "mcp config --json 将 /data 映射为宿主数据目录" || fail "mcp config --json 容器路径映射不符"
import json, sys
data = json.load(open(sys.argv[1], encoding="utf-8"))
if data["data_dir"] != sys.argv[2] or data["ca_file"] != sys.argv[2] + "/secrets/ca.crt":
    print(data.get("data_dir"), data.get("ca_file"), file=sys.stderr); sys.exit(1)
PY
"$CLI_DIR/feedstock-connector" --home "$INSTALL" logs --lines 5 >"$WORK/logs.out" 2>"$WORK/logs.err"; rc=$?
assert_rc 0 "$rc" "logs --lines 5 退出码"
assert_contains "connector" "$WORK/logs.out" "logs 输出包含连接器日志"

# 记录 data/ 哈希与身份
data_before="$(data_hash "$INSTALL")"
cp "$INSTALL/data/secrets/pat.txt" "$WORK/pat-before.txt"
connector_id_before="$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["connector_id"])' "$INSTALL/data/connector.json")"

# ---------------------------------------------------------------------------
section "B. 升级（同目录重跑，保留 data/）与 --reconfigure 换端口"
# ---------------------------------------------------------------------------
run_installer --non-interactive --install-dir "$INSTALL" --project-name "$PROJECT" --no-trust-system-ca --cli-dir "$CLI_DIR" >"$WORK/upgrade.log" 2>&1; rc=$?
assert_rc 0 "$rc" "同目录重跑安装器（升级）退出码"
if [ "$rc" -ne 0 ]; then tail -n 40 "$WORK/upgrade.log" >&2; fi
assert_contains "复用已有配置" "$WORK/upgrade.log" "升级跳过 setup 并复用配置"
assert_eq "$installed_at" "$(env_get "$INSTALL/install.env" INSTALLED_AT)" "升级保留 INSTALLED_AT"
assert_eq "$RELEASE_VERSION" "$(env_get "$INSTALL/install.env" SOURCE_VERSION)" "升级后版本一致"
assert_eq "$connector_id_before" "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["connector_id"])' "$INSTALL/data/connector.json")" "升级保留连接器身份"
assert_eq "$(cat "$WORK/pat-before.txt")" "$(cat "$INSTALL/data/secrets/pat.txt")" "升级保留 PAT"
assert_eq "$data_before" "$(data_hash "$INSTALL")" "升级保留 data/ 全部文件"
assert_exec "$CLI_DIR/feedstock-connector-agent" "升级保留 agent CLI"
assert_exec "$INSTALL/app/bin/feedstock-connector-agent" "升级保留 app/bin agent CLI"
wait_container_healthy "$INSTALL" 60 && ok "升级后容器健康" || fail "升级后容器未健康"
wait_online "$CLI_DIR/feedstock-connector" 10 && ok "升级后仍在线" || fail "升级后未在线"

# 未 --reconfigure 变更端口：拒绝且不改现有状态
newp="$(free_port)"; newm="$(free_port)"
while [ "$newp" = "$PORT" ] || [ "$newm" = "$PORT" ] || [ "$newm" = "$newp" ]; do newp="$(free_port)"; newm="$(free_port)"; done
run_installer --non-interactive --install-dir "$INSTALL" --project-name "$PROJECT" --port "$newp" --mcp-port "$newm" --no-trust-system-ca --cli-dir "$CLI_DIR" >"$WORK/portchange.log" 2>&1; rc=$?
assert_rc 2 "$rc" "未 --reconfigure 变更端口被拒绝"
assert_contains "--reconfigure" "$WORK/portchange.log" "端口变更提示 --reconfigure"
assert_eq "$PORT" "$(env_get "$INSTALL/install.env" CONNECTOR_PORT)" "拒绝后 install.env 端口未变"

# --reconfigure 换端口：容器重建并监听新端口
run_installer --non-interactive --install-dir "$INSTALL" --project-name "$PROJECT" --reconfigure --port "$newp" --mcp-port "$newm" \
  --no-trust-system-ca --cli-dir "$CLI_DIR" -- --public-fetch-origin "https://127.0.0.1:$newp" >"$WORK/reconfigure.log" 2>&1; rc=$?
assert_rc 0 "$rc" "--reconfigure 换端口退出码"
if [ "$rc" -ne 0 ]; then tail -n 50 "$WORK/reconfigure.log" >&2; fi
assert_eq "$newp" "$(env_get "$INSTALL/install.env" CONNECTOR_PORT)" "重配后 install.env CONNECTOR_PORT"
assert_eq "$newm" "$(env_get "$INSTALL/install.env" MCP_PORT)" "重配后 install.env MCP_PORT"
assert_eq "$newp" "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["listen_port"])' "$INSTALL/data/connector.json")" "重配后 connector.json listen_port"
assert_eq "$newm" "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["mcp_listen_port"])' "$INSTALL/data/connector.json")" "重配后 connector.json mcp_listen_port"
assert_eq "$connector_id_before" "$(python3 -c 'import json,sys;print(json.load(open(sys.argv[1]))["connector_id"])' "$INSTALL/data/connector.json")" "重配保留连接器身份"
assert_eq "$(cat "$WORK/pat-before.txt")" "$(cat "$INSTALL/data/secrets/pat.txt")" "重配保留 PAT"
wait_container_healthy "$INSTALL" 60 && ok "重配后容器健康" || fail "重配后容器未健康"
wait_online "$CLI_DIR/feedstock-connector" 10 && ok "重配后在线（新端口）" || fail "重配后未在线"
if (exec 3<>"/dev/tcp/127.0.0.1/$PORT") 2>/dev/null; then exec 3>&- 3<&-; fail "旧端口 $PORT 仍被监听"; else ok "旧端口 $PORT 已释放"; fi
PORT="$newp"; MPORT="$newm"

# stop/start 与数据保留
"$CLI_DIR/feedstock-connector" --home "$INSTALL" stop >"$WORK/stop.log" 2>&1; rc=$?
assert_rc 0 "$rc" "stop 退出码"
assert_contains "数据目录已保留" "$WORK/stop.log" "stop 保留数据"
if [ -z "$(compose_ps_q "$INSTALL")" ]; then ok "stop 后容器已移除"; else fail "stop 后容器仍存在"; fi
"$CLI_DIR/feedstock-connector" --home "$INSTALL" start >"$WORK/start.log" 2>&1; rc=$?
assert_rc 0 "$rc" "start 退出码"
wait_container_healthy "$INSTALL" 60 && ok "start 后容器健康" || fail "start 后容器未健康"
wait_online "$CLI_DIR/feedstock-connector" 10 && ok "start 后在线" || fail "start 后未在线"

# ---------------------------------------------------------------------------
section "C. 卸载（compose down；不删卷/镜像；保留 data/；清理 CLI/指针）"
# ---------------------------------------------------------------------------
"$CLI_DIR/feedstock-connector" --home "$INSTALL" uninstall --yes >"$WORK/uninstall.log" 2>&1; rc=$?
assert_rc 0 "$rc" "容器卸载退出码"
assert_contains "数据目录已保留" "$WORK/uninstall.log" "卸载默认保留 data/"
cids="$(docker ps -aq --filter "label=com.docker.compose.project=$PROJECT" 2>/dev/null || true)"
[ -z "$cids" ] && ok "卸载后容器已移除" || fail "卸载后仍有容器: $cids"
assert_dir "$INSTALL/data" "卸载后 data/ 保留"
assert_file "$INSTALL/data/connector.json" "卸载后 connector.json 保留"
assert_absent "$INSTALL/app" "卸载移除 app/"
assert_absent "$INSTALL/connector.sh" "卸载移除 connector.sh"
assert_absent "$INSTALL/connector.env" "卸载移除 connector.env"
assert_absent "$INSTALL/install.env" "卸载移除 install.env"
assert_absent "$INSTALL/install-info.txt" "卸载移除 install-info.txt"
assert_absent "$CLI_DIR/feedstock-connector" "卸载移除全局 CLI"
assert_absent "$CLI_DIR/feedstock-connector-agent" "卸载移除 agent CLI"
assert_absent "$CLI_DIR/feedstock-connector-download" "卸载不残留旧下载工具"
assert_absent "$CLI_DIR/feedstock-connector-ingest" "卸载不残留旧接入工具"
assert_absent "$XDG_CONFIG_HOME/feedstock-connector/current" "卸载移除指针"
if docker image inspect "$IMAGE_REF" >/dev/null 2>&1; then ok "卸载不删除已加载镜像（$IMAGE_REF）"; else fail "卸载删除了镜像 $IMAGE_REF"; fi

# ---------------------------------------------------------------------------
printf '\n== 结果 ==\n通过 %d，失败 %d\n' "$PASS" "$FAIL"
if [ "$FAIL" -ne 0 ]; then exit 1; fi
exit 0

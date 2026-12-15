#!/usr/bin/env bash
# 构建/打包连接器并验证解压后的包可运行。
#
# 用法：
#   bash scripts/package-connector.sh [--smoke] [--no-build]
#
#   （默认）    调用 T03 的构建/打包（src/connector 的 `npm run package`；若缺失则用内置回退打包），
#               产出 tmp/connector-package/feedstock-connector-<platform>.tar.gz，解压后验证 --help/--version。
#   --smoke     额外用解压后的包启动连接器并对既有 `研发知识库` 执行一次真实接入（需已完成
#               scripts/e2e-backend.sh / scripts/e2e.sh 且栈健康；会临时占用 9443 并在结束时停止）。
#   --no-build  跳过 npm 构建/打包，复用已有 tar.gz（不存在则失败）。
#
# 不打印 PAT/凭据/密码；产物在 tmp/connector-package/（gitignore）。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib.sh
source "$SCRIPT_DIR/lib.sh"

SMOKE=0
BUILD=1
OUT_DIR="$ROOT/tmp/connector-package"
STATE_FILE="$E2E_DIR/e2e-state.json"
SMOKE_LOG="$OUT_DIR/smoke-connector.log"
SMOKE_PID=""

usage() {
  sed -n '2,15p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
}

while [ $# -gt 0 ]; do
  case "$1" in
    --smoke) SMOKE=1; shift ;;
    --no-build) BUILD=0; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "package-connector: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

require_cmd node npm tar sha256sum python3
PLATFORM="$(uname -s | tr '[:upper:]' '[:lower:]')-$(uname -m)"
FINAL_TAR="$OUT_DIR/feedstock-connector-${PLATFORM}.tar.gz"

cleanup() {
  if [ -n "$SMOKE_PID" ] && kill -0 "$SMOKE_PID" 2>/dev/null; then
    kill "$SMOKE_PID" 2>/dev/null || true
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      kill -0 "$SMOKE_PID" 2>/dev/null || break
      sleep 0.3
    done
    kill -0 "$SMOKE_PID" 2>/dev/null && kill -9 "$SMOKE_PID" 2>/dev/null || true
  fi
}
trap cleanup EXIT

mkdir -p "$OUT_DIR"

# ---------------------------------------------------------------------------
# 1. 构建/打包（优先 T03 的 npm run package）
# ---------------------------------------------------------------------------
if [ "$BUILD" -eq 1 ]; then
  [ -d "$ROOT/src/connector" ] || die "缺少 src/connector（T03 尚未合入？）"
  reg="${NPM_REGISTRY:-$(env_get NPM_REGISTRY)}"
  fb="${NPM_REGISTRY_FALLBACK:-$(env_get NPM_REGISTRY_FALLBACK)}"
  reg="${reg:-https://registry.npmjs.org}"
  fb="${fb:-https://registry.npmmirror.com}"

  log "构建连接器（src/connector）..."
  (
    cd "$ROOT/src/connector"
    if [ ! -d node_modules ]; then
      if [ -f package-lock.json ]; then
        npm ci --no-audit --no-fund --registry="$reg" || npm ci --no-audit --no-fund --registry="$fb"
      else
        npm install --no-audit --no-fund --registry="$reg" || npm install --no-audit --no-fund --registry="$fb"
      fi
    fi
    npm run build
  ) || die "连接器构建失败"

  # T03 的 package 脚本（若存在）。
  if node -e 'const p=require(process.argv[1]); process.exit(p.scripts && p.scripts.package ? 0 : 1)' "$ROOT/src/connector/package.json" 2>/dev/null; then
    log "调用 src/connector 的 npm run package..."
    if (cd "$ROOT/src/connector" && npm run package); then
      ok "T03 打包完成"
    else
      warn "npm run package 失败；将使用内置回退打包（记录为偏差）"
    fi
  else
    warn "src/connector 未提供 package 脚本；使用内置回退打包"
  fi
fi

# 收集 T03 产出的 tar.gz（dist-package 下最新一个）；没有则回退自行打包。
T03_TAR="$(find "$ROOT/src/connector/dist-package" -maxdepth 3 -type f -name '*.tar.gz' 2>/dev/null | sort | tail -n1 || true)"
if [ -n "$T03_TAR" ] && [ -s "$T03_TAR" ]; then
  cp -f "$T03_TAR" "$FINAL_TAR"
  ok "使用 T03 打包产物: ${T03_TAR#$ROOT/} → ${FINAL_TAR#$ROOT/}"
else
  [ "$BUILD" -eq 1 ] || die "未找到可复用的连接器包，且指定了 --no-build"
  warn "未找到 T03 打包产物；执行内置回退打包（dist + node 运行时 + wrapper + 示例配置）"
  [ -f "$ROOT/src/connector/dist/server.js" ] && [ -f "$ROOT/src/connector/dist/cli.js" ] || die "缺少 src/connector/dist 构建产物"
  STAGE="$OUT_DIR/.stage/feedstock-connector-${PLATFORM}"
  rm -rf "$OUT_DIR/.stage"
  mkdir -p "$STAGE/runtime" "$STAGE/dist"
  cp -R "$ROOT/src/connector/dist/." "$STAGE/dist/"
  cp "$(command -v node)" "$STAGE/runtime/node"
  chmod 0755 "$STAGE/runtime/node"
  cat >"$STAGE/feedstock-connector" <<'EOF'
#!/bin/sh
# feedstock-connector 回退包装器：serve → 服务；其余（含 ingest/--help/--version）→ CLI。
set -eu
DIR="$(cd "$(dirname "$0")" && pwd)"
case "${1:-}" in
  serve)
    shift
    exec "$DIR/runtime/node" "$DIR/dist/server.js" "$@"
    ;;
  ingest)
    shift
    exec "$DIR/runtime/node" "$DIR/dist/cli.js" ingest "$@"
    ;;
  *)
    exec "$DIR/runtime/node" "$DIR/dist/cli.js" "$@"
    ;;
esac
EOF
  chmod 0755 "$STAGE/feedstock-connector"
  if [ -f "$ROOT/src/connector/README.md" ]; then cp "$ROOT/src/connector/README.md" "$STAGE/README.md"; fi
  cat >"$STAGE/connector.example.json" <<'EOF'
{
  "connector_id": "00000000-0000-0000-0000-000000000000",
  "credential": "fsc_replace_with_credential",
  "center_url": "https://localhost:8443",
  "ca_cert_file": "/abs/path/ca.crt",
  "listen_host": "0.0.0.0",
  "listen_port": 9443,
  "tls_cert_file": "/abs/path/connector.crt",
  "tls_key_file": "/abs/path/connector.key",
  "public_fetch_url": "https://localhost:9443/v1/files/content",
  "local_api_url": "https://127.0.0.1:9443",
  "storage_dir": "/abs/path/storage",
  "allowed_origins": ["https://localhost:8443"],
  "software_version": "0.1.0",
  "heartbeat_interval_ms": 15000
}
EOF
  ( cd "$OUT_DIR/.stage" && tar -czf "$FINAL_TAR" "feedstock-connector-${PLATFORM}" )
fi

[ -s "$FINAL_TAR" ] || die "连接器包生成失败"
SIZE="$(stat -c %s "$FINAL_TAR" 2>/dev/null || wc -c <"$FINAL_TAR")"
SHA="$(sha256sum "$FINAL_TAR" | awk '{print $1}')"
ok "连接器包: ${FINAL_TAR#$ROOT/}（${SIZE} 字节，sha256=${SHA}）"

# ---------------------------------------------------------------------------
# 2. 解压并验证
# ---------------------------------------------------------------------------
UNPACK_DIR="$OUT_DIR/unpacked"
rm -rf "$UNPACK_DIR"
mkdir -p "$UNPACK_DIR"
tar -xzf "$FINAL_TAR" -C "$UNPACK_DIR"
TOP="$(find "$UNPACK_DIR" -mindepth 1 -maxdepth 1 -type d | head -n1 || true)"
[ -n "$TOP" ] || TOP="$UNPACK_DIR"

WRAPPER="$(find "$UNPACK_DIR" -maxdepth 4 -type f -name 'feedstock-connector' | head -n1 || true)"
CLI_JS="$(find "$UNPACK_DIR" -maxdepth 4 -type f -path '*/dist/cli.js' | head -n1 || true)"
SERVER_JS="$(find "$UNPACK_DIR" -maxdepth 4 -type f -path '*/dist/server.js' | head -n1 || true)"
NODE_PKG="$(find "$UNPACK_DIR" -maxdepth 4 -type f -name 'node' -perm -u+x | head -n1 || true)"

run_cli() {
  if [ -n "$WRAPPER" ] && [ -x "$WRAPPER" ]; then
    "$WRAPPER" "$@"
  elif [ -n "$CLI_JS" ] && [ -n "$NODE_PKG" ]; then
    "$NODE_PKG" "$CLI_JS" "$@"
  elif [ -n "$CLI_JS" ]; then
    node "$CLI_JS" "$@"
  else
    return 127
  fi
}

[ -n "$WRAPPER" ] || [ -n "$CLI_JS" ] || die "解压后未找到连接器 CLI（feedstock-connector 或 dist/cli.js）"
HELP_OUT="$(run_cli --help 2>&1)" || die "解压后的包 --help 失败: ${HELP_OUT:0:300}"
echo "$HELP_OUT" | grep -qi 'ingest' || die "连接器 CLI --help 未列出 ingest 命令"
VER_OUT="$(run_cli --version 2>&1)" || die "解压后的包 --version 失败: ${VER_OUT:0:200}"
[ -n "$VER_OUT" ] || die "连接器 --version 输出为空"
ok "解压后 --help/--version 通过（CLI: ${WRAPPER:+wrapper}${WRAPPER:-$CLI_JS}；version: $(echo "$VER_OUT" | head -n1)）"

# 记录验证摘要（不含秘密）。
{
  echo "tar: ${FINAL_TAR#$ROOT/}"
  echo "platform: ${PLATFORM}"
  echo "size_bytes: ${SIZE}"
  echo "sha256: ${SHA}"
  echo "root: ${TOP#$ROOT/}"
  echo "wrapper: ${WRAPPER#$ROOT/}"
  echo "cli_js: ${CLI_JS#$ROOT/}"
  echo "server_js: ${SERVER_JS#$ROOT/}"
  echo "help_ok: true"
  echo "version: $(echo "$VER_OUT" | head -n1)"
} >"$OUT_DIR/package-info.txt"

# ---------------------------------------------------------------------------
# 3. 可选冒烟：用解压后的包启动连接器并做一次真实接入
# ---------------------------------------------------------------------------
if [ "$SMOKE" -eq 1 ]; then
  [ -f "$STATE_FILE" ] || die "缺少 $STATE_FILE；请先运行 scripts/e2e-backend.sh 或 scripts/e2e.sh"
  [ -f "$E2E_DIR/connector.json" ] || die "缺少 $E2E_DIR/connector.json"
  wait_center_health 5 || die "中心未健康；请先启动栈"
  [ -n "$SERVER_JS" ] || die "解压包中未找到 dist/server.js，无法启动连接器"

  log "停止可能正在运行的 E2E 连接器（冒烟需占用 9443）..."
  stop_e2e_connector

  CA="$CERT_DIR/ca.crt"
  CONNECTOR_ID="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["connector_id"])' "$E2E_DIR/connector.json")"

  # 临时 PAT（仅用于冒烟；不打印、不写 state）。
  ALICE_PAT="$(python3 "$ROOT/tests/e2e/mint_pat.py" --state "$STATE_FILE" --user alice --name "package-smoke-alice")" || die "签发 alice 临时 PAT 失败"
  ADMIN_PAT="$(python3 "$ROOT/tests/e2e/mint_pat.py" --state "$STATE_FILE" --user admin --name "package-smoke-admin")" || die "签发 admin 临时 PAT 失败"

  # 冒烟配置：沿用 E2E 连接器身份/证书/端口，改用独立存储目录。
  SMOKE_STORAGE="$OUT_DIR/storage"
  rm -rf "$SMOKE_STORAGE"
  SMOKE_CFG="$OUT_DIR/connector-smoke.json"
  python3 - "$E2E_DIR/connector.json" "$SMOKE_CFG" "$SMOKE_STORAGE" <<'PY'
import json, os, sys
src, dst, storage = sys.argv[1], sys.argv[2], sys.argv[3]
with open(src, "r", encoding="utf-8") as f:
    cfg = json.load(f)
cfg["storage_dir"] = storage
with open(dst, "w", encoding="utf-8") as f:
    json.dump(cfg, f, ensure_ascii=False, indent=2)
os.chmod(dst, 0o600)
PY

  : >"$SMOKE_LOG"
  log "启动解压后的连接器（独立存储）..."
  if [ -n "$WRAPPER" ] && "$WRAPPER" --help 2>&1 | grep -q 'serve'; then
    "$WRAPPER" serve --config "$SMOKE_CFG" >>"$SMOKE_LOG" 2>&1 &
    SMOKE_PID=$!
  else
    "$NODE_PKG" "$SERVER_JS" --config "$SMOKE_CFG" >>"$SMOKE_LOG" 2>&1 &
    SMOKE_PID=$!
  fi
  # 等本地 9443 可 TLS 连接。
  up=0
  for _ in $(seq 1 40); do
    if ! kill -0 "$SMOKE_PID" 2>/dev/null; then break; fi
    if curl -sS --max-time 2 --cacert "$CA" -o /dev/null "https://localhost:9443/" 2>/dev/null; then up=1; break; fi
    sleep 0.5
  done
  if [ "$up" -ne 1 ]; then
    warn "连接器启动日志末尾: $(tail -n 5 "$SMOKE_LOG" 2>/dev/null | tr '\n' ' ' | cut -c1-300)"
    die "解压后的连接器未在 20s 内监听 9443"
  fi

  # 等中心显示 online（用 admin PAT，经环境变量传递，不进命令行）。
  online=0
  for _ in $(seq 1 40); do
    if ADMIN_PAT="$ADMIN_PAT" CONNECTOR_ID="$CONNECTOR_ID" python3 - "$ROOT" <<'PY'
import json, os, ssl, sys, urllib.request
root = sys.argv[1]
ca = os.path.join(root, "tmp", "certs", "ca.crt")
port = "8443"
envf = os.path.join(root, "tmp", "compose.env")
for line in open(envf, encoding="utf-8"):
    if line.startswith("CENTER_PORT="):
        port = line.strip().split("=", 1)[1]
url = f"https://localhost:{port}/api/v1/connectors/detail?connector_id={os.environ['CONNECTOR_ID']}"
req = urllib.request.Request(url, data=b"", method="POST", headers={"Authorization": "Bearer " + os.environ["ADMIN_PAT"], "Accept": "application/json"})
try:
    ctx = ssl.create_default_context(cafile=ca)
    with urllib.request.urlopen(req, context=ctx, timeout=5) as r:
        data = json.loads(r.read())
    sys.exit(0 if data.get("online") is True else 1)
except Exception:
    sys.exit(1)
PY
    then online=1; break; fi
    sleep 0.5
  done
  [ "$online" -eq 1 ] || die "解压后的连接器未在中心显示 online（日志: ${SMOKE_LOG#$ROOT/}）"
  ok "解压后的连接器已上线（中心 online=true）"

  # 构造 `研发知识库` 的接入请求（与 E2E 当前快照一致 → 期望 unchanged；不改变中心状态）。
  SMOKE_REQ="$OUT_DIR/smoke-request.json"
  python3 - "$ROOT" "$SMOKE_REQ" <<'PY'
import hashlib, json, os, sys
root, out = sys.argv[1], sys.argv[2]
e2e = os.path.join(root, "tmp", "e2e")
base = os.path.join(e2e, "input", "research")
items = [
    ("规范/编码规范.md", "coding.md", "研发编码规范与代码评审要求", "L1"),
    ("规范/评审流程.md", "review.md", "研发评审流程与发布检查", "L1"),
    ("规范/发布流程.md", "release.md", "发布流程与上线检查清单", "L1"),
]
files = []
for path, name, summary, cls in items:
    lp = os.path.join(base, name)
    if not os.path.isfile(lp):
        print(f"missing fixture {lp}", file=sys.stderr)
        sys.exit(1)
    h = hashlib.sha256(open(lp, "rb").read()).hexdigest()
    files.append({"path": path, "local_disk_path": lp, "summary": summary, "content_hash": h, "classification": cls})
req = {
    "schema_version": "1",
    "project": {"name": "研发知识库", "summary": "研发团队编码规范、评审流程与发布检查", "tags": ["研发", "规范"]},
    "files": files,
}
with open(out, "w", encoding="utf-8") as f:
    json.dump(req, f, ensure_ascii=False, indent=2)
PY

  log "用解压后的 CLI 提交一次接入（研发知识库，期望 unchanged）..."
  set +e
  ING_OUT="$(FEEDSTOCK_PAT="$ALICE_PAT" run_cli ingest --config "$SMOKE_CFG" --request "$SMOKE_REQ" 2>&1)"
  ING_RC=$?
  set -e
  [ "$ING_RC" -eq 0 ] || { warn "打包 CLI 接入失败（rc=${ING_RC}）: $(echo "$ING_OUT" | head -c 300)"; die "连接器包冒烟接入失败"; }
  echo "$ING_OUT" | grep -q '"status"' || die "打包 CLI 接入输出缺少 status"
  echo "$ING_OUT" | grep -q '"unchanged"' || die "打包 CLI 接入应返回 unchanged（说明请求与当前快照不一致或状态被修改）: $(echo "$ING_OUT" | head -c 300)"
  ok "解压后的 CLI 接入成功（status=unchanged，中心快照未变化）"

  # 停止冒烟连接器并释放端口。
  kill "$SMOKE_PID" 2>/dev/null || true
  for _ in 1 2 3 4 5 6 7 8 9 10; do kill -0 "$SMOKE_PID" 2>/dev/null || break; sleep 0.3; done
  kill -0 "$SMOKE_PID" 2>/dev/null && kill -9 "$SMOKE_PID" 2>/dev/null || true
  SMOKE_PID=""
  sleep 0.5

  {
    echo "smoke: ok"
    echo "connector_online: true"
    echo "cli_ingest_status: unchanged"
    echo "smoke_storage: ${SMOKE_STORAGE#$ROOT/}"
    echo "smoke_log: ${SMOKE_LOG#$ROOT/}"
  } >>"$OUT_DIR/package-info.txt"
  ok "连接器包冒烟完成（启动/上线/接入/停止）"
fi

echo "package-connector: 完成；验证摘要见 ${OUT_DIR#$ROOT/}/package-info.txt"

#!/usr/bin/env bash
# 启动 feedstock MVP 本地/验收栈：生成 env 与证书 → 构建/启动 Compose → 等中心健康。
#
# 用法：
#   bash scripts/dev-up.sh [--no-build] [--no-certs] [--timeout SECONDS]
#
# 说明：
#   - 首次运行生成 tmp/compose.env（0600：随机 JWT_SECRET、随机 ADMIN_INITIAL_PASSWORD、库口令等）
#     与 tmp/certs（仓库固定测试 CA 的同步副本 + center/connector 叶子证书，见 scripts/gen-certs.sh、docker/certs/README.md）。
#   - 重复运行复用已有 tmp/compose.env 中的密钥与初始密码；显式传入同名环境变量可覆盖单个值
#     （例如 CENTER_PORT=8444 bash scripts/dev-up.sh 或 CLOCK_OFFSET=2m bash scripts/dev-up.sh）。
#   - 不打印密码明文；初始密码交付方式见脚本末尾输出与 docs/deployment.md。
#   - 只有 center 发布到宿主机（默认 https://localhost:8443）；db/embedding 不发布端口。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib.sh
source "$SCRIPT_DIR/lib.sh"

require_dev_project

BUILD=1
CERTS=1
TIMEOUT=240

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --no-build) BUILD=0; shift ;;
    --no-certs) CERTS=0; shift ;;
    --timeout) TIMEOUT="${2:?--timeout 需要秒数}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "dev-up: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

require_cmd docker openssl curl
ensure_docker_config

if ! docker info >/dev/null 2>&1; then
  die "无法连接 Docker daemon（请确认 Docker 已启动且当前用户有权限）；DOCKER_CONFIG=${DOCKER_CONFIG:-<default>}"
fi

mkdir -p "$ROOT/tmp" "$E2E_DIR" "$ROOT/tmp/connector-package" "$CERT_DIR"

# ---------------------------------------------------------------------------
# 1. 生成/合并 tmp/compose.env
# ---------------------------------------------------------------------------
# 取值优先级：显式传入的环境变量 > 已有 compose.env > 默认值。
# 例外：WEB_ORIGIN 在端口变化且未显式指定时按新端口重算，避免 Origin 校验失败。
old_center_port="$(env_get CENTER_PORT)"
existing_web_origin="$(env_get WEB_ORIGIN)"

pick() {
  # pick KEY DEFAULT：环境变量 > 已有文件 > 默认值。
  local key="$1" def="${2:-}" val
  val="${!key:-}"
  if [ -n "$val" ]; then
    printf '%s' "$val"
    return 0
  fi
  val="$(env_get "$key")"
  if [ -n "$val" ]; then
    printf '%s' "$val"
    return 0
  fi
  printf '%s' "$def"
}

new_center_port="$(pick CENTER_PORT 8443)"
new_web_origin="${WEB_ORIGIN:-}"
if [ -z "$new_web_origin" ]; then
  if [ -n "$existing_web_origin" ] && [ "${old_center_port:-8443}" = "$new_center_port" ]; then
    new_web_origin="$existing_web_origin"
  else
    new_web_origin="https://localhost:${new_center_port}"
  fi
fi

new_jwt_secret="$(pick JWT_SECRET "")"
if [ -z "$new_jwt_secret" ]; then
  new_jwt_secret="$(openssl rand -hex 32)"
fi

new_admin_password="$(pick ADMIN_INITIAL_PASSWORD "")"
new_app_commit="$(git -C "$ROOT" rev-parse HEAD 2>/dev/null || true)"
[ -n "$new_app_commit" ] || new_app_commit='unknown'
if [ -z "$new_admin_password" ]; then
  # 满足密码策略：ASCII 可打印、≥8 位、含字母与数字（固定前后缀保证同时有字母和数字）。
  new_admin_password="Fd$(openssl rand -hex 12)9"
fi

# 旧版 compose.env 可能保存了 Node 运行镜像；中心运行镜像已改为 debian:bookworm-slim，
# 未显式覆盖时迁移到新默认，避免开发/验收继续构建 Node 运行镜像。
if [ -z "${RUNTIME_IMAGE:-}" ] && [ "$(env_get RUNTIME_IMAGE)" = "node:20-slim" ]; then
  RUNTIME_IMAGE="debian:bookworm-slim"
fi

# 受管键集合（用于保留用户手工添加的未知键）。
MANAGED_KEYS_RE='^(COMPOSE_PROJECT_NAME|COMPOSE_NETWORK|CONNECTOR_CONTAINER_PREFIX|DEMO_CONNECTOR_PORTS|DEMO_CONNECTOR_MCP_PORTS|CENTER_PORT|WEB_ORIGIN|HOST_GID|JWT_SECRET|ADMIN_USERNAME|ADMIN_INITIAL_PASSWORD|ADMIN_PASSWORD_FILE|POSTGRES_USER|POSTGRES_PASSWORD|POSTGRES_DB|DATABASE_URL|EMBEDDING_URL|EMBEDDING_MODEL|EMBEDDING_MODEL_ID|EMBEDDING_MODEL_VERSION|EMBEDDING_BACKEND|EMBEDDING_DOCKERFILE|HF_ENDPOINT|PIP_INDEX_URL|UV_INDEX_URL|CLOCK_OFFSET|SEMANTIC_MIN_SCORE|METADATA_MIN_SCORE|RRF_K|CANDIDATE_K|LEXICAL_WEIGHT|METADATA_WEIGHT|SEMANTIC_WEIGHT|DB_IMAGE|NODE_IMAGE|RUNTIME_IMAGE|CENTER_IMAGE|EMBEDDING_IMAGE|APP_COMMIT|GO_DOWNLOAD_URL|GOPROXY|NPM_REGISTRY|NPM_REGISTRY_FALLBACK)='

tmp_env="$ROOT/tmp/.compose.env.new"
{
  cat <<EOF
# feedstock 本地/验收环境变量（由 scripts/dev-up.sh 生成；权限 0600；请勿提交）。
# 修改后重新运行 scripts/dev-up.sh 生效（或直接 docker compose --env-file tmp/compose.env -f docker/compose.yaml up -d）。
# 部署隔离与端口/地址
# COMPOSE_PROJECT_NAME/COMPOSE_NETWORK 默认 feedstock（开发栈）；独立演示部署用 feedstock-demo，互不影响
COMPOSE_PROJECT_NAME=$(pick COMPOSE_PROJECT_NAME "feedstock")
COMPOSE_NETWORK=$(pick COMPOSE_NETWORK "feedstock")
# 演示连接器容器名前缀、HTTPS 端口与本地 MCP HTTP 回环端口（仅 scripts/demo-up.sh / seed-demo.py 使用；
# 两个连接器显式分配 MCP 端口，避免默认 listen_port + 1 与第二个连接器 HTTPS 端口冲突）
CONNECTOR_CONTAINER_PREFIX=$(pick CONNECTOR_CONTAINER_PREFIX "feedstock-dev-demo-connector")
DEMO_CONNECTOR_PORTS=$(pick DEMO_CONNECTOR_PORTS "9443,9444")
DEMO_CONNECTOR_MCP_PORTS=$(pick DEMO_CONNECTOR_MCP_PORTS "9445,9446")
CENTER_PORT=${new_center_port}
WEB_ORIGIN=${new_web_origin}
# 宿主机主组：center 容器以 uid 10001 + 该 gid 运行，读取 tmp/certs 下 0640 的私钥
HOST_GID=$(pick HOST_GID "$(id -g)")
# 构建时注入中心 commit（center --version 显示应用版本+短提交）
APP_COMMIT=$(pick APP_COMMIT "$new_app_commit")
# 密钥与初始管理员（ADMIN_INITIAL_PASSWORD 仅在首次初始化 admin 时生效；首次登录必须改密）
JWT_SECRET=${new_jwt_secret}
ADMIN_USERNAME=$(pick ADMIN_USERNAME admin)
ADMIN_PASSWORD_FILE=/data/admin-initial-password
ADMIN_INITIAL_PASSWORD=${new_admin_password}
# 数据库（不对外发布端口）
POSTGRES_USER=$(pick POSTGRES_USER feedstock)
POSTGRES_PASSWORD=$(pick POSTGRES_PASSWORD feedstock)
POSTGRES_DB=$(pick POSTGRES_DB feedstock)
DATABASE_URL=$(pick DATABASE_URL "postgres://feedstock:feedstock@db:5432/feedstock?sslmode=disable")
# embedding（内部网络）
EMBEDDING_URL=$(pick EMBEDDING_URL "http://embedding:8080")
EMBEDDING_MODEL=$(pick EMBEDDING_MODEL "BAAI/bge-small-zh-v1.5")
EMBEDDING_MODEL_ID=$(pick EMBEDDING_MODEL_ID "BAAI/bge-small-zh-v1.5")
EMBEDDING_MODEL_VERSION=$(pick EMBEDDING_MODEL_VERSION "bge-small-zh-v1.5-1")
EMBEDDING_BACKEND=$(pick EMBEDDING_BACKEND fastembed)
EMBEDDING_DOCKERFILE=$(pick EMBEDDING_DOCKERFILE "src/embedding/Dockerfile")
HF_ENDPOINT=$(pick HF_ENDPOINT "https://hf-mirror.com")
PIP_INDEX_URL=$(pick PIP_INDEX_URL "https://pypi.org/simple")
UV_INDEX_URL=$(pick UV_INDEX_URL "https://pypi.org/simple")
# 时钟偏移（验收用；正常为 0s，例如 6m 让 ticket 过期、8m 让连接器离线）
CLOCK_OFFSET=$(pick CLOCK_OFFSET 0s)
SEMANTIC_MIN_SCORE=$(pick SEMANTIC_MIN_SCORE 0.50)
METADATA_MIN_SCORE=$(pick METADATA_MIN_SCORE 0.58)
RRF_K=$(pick RRF_K 5)
CANDIDATE_K=$(pick CANDIDATE_K 100)
LEXICAL_WEIGHT=$(pick LEXICAL_WEIGHT 1.0)
METADATA_WEIGHT=$(pick METADATA_WEIGHT 1.0)
SEMANTIC_WEIGHT=$(pick SEMANTIC_WEIGHT 1.0)
# 构建来源与镜像
DB_IMAGE=$(pick DB_IMAGE "pgvector/pgvector:pg16")
NODE_IMAGE=$(pick NODE_IMAGE "node:20-slim")
RUNTIME_IMAGE=$(pick RUNTIME_IMAGE "debian:bookworm-slim")
CENTER_IMAGE=$(pick CENTER_IMAGE "feedstock-center:local")
EMBEDDING_IMAGE=$(pick EMBEDDING_IMAGE "feedstock-embedding:local")
GO_DOWNLOAD_URL=$(pick GO_DOWNLOAD_URL "https://golang.google.cn/dl/go1.23.6.linux-amd64.tar.gz")
GOPROXY=$(pick GOPROXY "https://goproxy.cn,direct")
NPM_REGISTRY=$(pick NPM_REGISTRY "https://registry.npmjs.org")
NPM_REGISTRY_FALLBACK=$(pick NPM_REGISTRY_FALLBACK "https://registry.npmmirror.com")
EOF
  if [ -f "$ENV_FILE" ]; then
    grep -E '^[A-Za-z_][A-Za-z0-9_]*=' "$ENV_FILE" 2>/dev/null | grep -Ev "$MANAGED_KEYS_RE" || true
  fi
} >"$tmp_env"
chmod 600 "$tmp_env"
mv -f "$tmp_env" "$ENV_FILE"
unset new_jwt_secret new_admin_password
ok "环境文件已生成/更新: ${ENV_FILE#$ROOT/}（权限 0600，内容不打印）"

# ---------------------------------------------------------------------------
# 2. 生成/复用证书
# ---------------------------------------------------------------------------
if [ "$CERTS" -eq 0 ] && [ -s "$CERT_DIR/ca.crt" ] && [ -s "$CERT_DIR/center.crt" ] && [ -s "$CERT_DIR/connector.crt" ]; then
  ok "复用已有证书: ${CERT_DIR#$ROOT/}"
else
  log "同步仓库测试 CA 并签发/复用叶子证书..."
  FEEDSTOCK_CERT_DIR="$CERT_DIR" bash "$SCRIPT_DIR/gen-certs.sh" --dir "$CERT_DIR" >/dev/null
  ok "证书就绪: ${CERT_DIR#$ROOT/}（测试 CA 固定：docker/certs/test-ca.crt；叶子由该 CA 签发）"
fi

# ---------------------------------------------------------------------------
# 3. 构建并启动 Compose
# ---------------------------------------------------------------------------
up_args=(up -d)
if [ "$BUILD" -eq 1 ]; then
  up_args+=(--build)
else
  up_args+=(--no-build)
fi

log "启动 Compose（${up_args[*]}）；首次构建可能需要数分钟..."
mkdir -p "$ROOT/tmp/logs"
if ! compose "${up_args[@]}" 2>&1 | tee "$ROOT/tmp/logs/dev-up.log"; then
  warn "compose up 失败，输出末尾见上；容器状态："
  compose ps 2>&1 || true
  die "Compose 启动失败（完整日志: tmp/logs/dev-up.log）"
fi

# ---------------------------------------------------------------------------
# 4. 等待中心健康
# ---------------------------------------------------------------------------
log "等待中心健康检查（最长 ${TIMEOUT}s）..."
if ! wait_center_health "$TIMEOUT"; then
  warn "中心未在 ${TIMEOUT}s 内健康；容器状态："
  compose ps 2>&1 || true
  warn "最近日志（center / embedding / db）："
  compose logs --no-color --tail=40 center embedding db 2>&1 || true
  die "中心健康检查超时；完整启动日志: tmp/logs/dev-up.log"
fi

port="$(center_port)"
ok "中心健康: https://localhost:${port}/api/v1/health"
compose ps 2>&1 || true

# ---------------------------------------------------------------------------
# 5. 提示（不打印任何密码/密钥）
# ---------------------------------------------------------------------------
cat >&2 <<EOF

feedstock 已启动：
  访问地址   https://localhost:${port}/
  健康检查   curl --cacert ${CERT_DIR#$ROOT/}/ca.crt https://localhost:${port}/api/v1/health
  admin 账号 $(env_get ADMIN_USERNAME)
  初始密码   ${ENV_FILE#$ROOT/} 中的 ADMIN_INITIAL_PASSWORD（权限 0600；不在此打印）
             或容器内 /data/admin-initial-password：
             docker compose --env-file tmp/compose.env -f docker/compose.yaml exec center cat /data/admin-initial-password
  说明       仅首次初始化 admin 时使用初始密码；首次登录必须改密。已有数据卷时以改密后的密码为准。
  浏览器信任 导入仓库固定测试 CA：docker/certs/test-ca.crt（即 ${CERT_DIR#$ROOT/}/ca.crt；安装一次即可，见 docs/demo.md）

下一步：
  bash scripts/e2e-backend.sh     # 后端闭环 E2E（需干净栈；e2e.sh 会自动重置）
  bash scripts/e2e.sh             # 一键全量验收（后端 + Web + 日志检查；会重置数据卷）
  bash scripts/dev-down.sh        # 停止（保留数据卷）
EOF

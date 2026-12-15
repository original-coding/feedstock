#!/usr/bin/env bash
# 一键部署独立演示环境到指定目录（与开发工作区/开发栈隔离，可持续演示 + 继续开发迭代）。
#
# 用法：
#   bash scripts/demo-deploy.sh <target-dir> [选项]
#
# 选项：
#   --ref <git-ref>           部署的提交（默认 main；只取已提交内容，不包含开发工作区未提交改动）
#   --center-port <port>      演示中心 HTTPS 端口（默认 8543；开发栈默认 8443，互不冲突）
#   --connector-ports <a,b>   两个演示连接器宿主机端口（默认 9543,9544；开发栈默认 9443,9444）
#   --project-name <name>     Compose 项目名（默认 feedstock-demo；默认同时作为网络名/连接器前缀/镜像前缀）
#   --no-build                复用已有镜像（更快；仅适合同一提交已构建过）
#   --force                   允许写入非空且不是既有演示部署的目录（谨慎）
#
# 行为：
#   - 只从 git 提交快照（git archive）导出到 <target-dir>/app；部署完成后目标目录自包含，
#     不挂载/不引用开发工作区；编排、镜像、卷、网络、连接器容器、端口均与开发栈隔离。
#   - 构建独立镜像（<project>-center:<sha> / <project>-embedding:<sha>）并在 Docker 内构建连接器，
#     不依赖宿主机 Go/Node/npm/uv 工具链（只需 docker、git、bash、openssl、curl、python3）。
#   - 写入 <target-dir>/deploy.env、bin/（demo-up/down/status/logs、windows-demo-setup.ps1）、
#     DEPLOY-INFO.md 与 .deploy/manifest；演示栈与两个连接器保持运行。
#   - 重复部署到同一演示目录会先停止旧演示栈、重置演示数据（短暂中断），再替换 app/ 快照；
#     如需零中断切换，可部署到新目录并指定不同端口/项目名（见 docs/demo-deploy.md）。
#   - 测试 CA 仍是仓库固定测试 CA（docker/certs/test-ca.crt，指纹不变）；Windows 无需重新安装信任，
#     只需按部署端口检查/访问（bin/windows-demo-setup.ps1 已带端口参数）。
#
# 示例：
#   bash scripts/demo-deploy.sh /home/lightning/work/feedstock-demo
#   bash scripts/demo-deploy.sh /home/lightning/work/feedstock-demo --ref main
#   bash scripts/demo-deploy.sh /opt/feedstock-demo --center-port 8543 --connector-ports 9543,9544
#
# 部署后管理（在任意目录执行）：
#   <target-dir>/bin/demo-status.sh
#   <target-dir>/bin/demo-up.sh        # 重置演示数据并重启（CA 不变）
#   <target-dir>/bin/demo-down.sh      # 停止；加 --volumes --purge 清理数据
#   <target-dir>/bin/demo-logs.sh center 100
#
# 文档：docs/demo-deploy.md
set -euo pipefail

# 部署脚本本身不依赖开发工具链；目标目录内的脚本也不会找到/加载开发工作区 tmp/toolchain。
export FEEDSTOCK_SKIP_TOOLCHAIN=1

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/lib.sh
source "$SCRIPT_DIR/lib.sh"

TARGET_RAW=""
REF="main"
CENTER_PORT="8543"
CONNECTOR_PORTS="9543,9544"
PROJECT_NAME="feedstock-demo"
BUILD=1
FORCE=0

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --ref) REF="${2:?--ref 需要参数}"; shift 2 ;;
    --center-port) CENTER_PORT="${2:?--center-port 需要参数}"; shift 2 ;;
    --connector-ports) CONNECTOR_PORTS="${2:?--connector-ports 需要参数}"; shift 2 ;;
    --project-name) PROJECT_NAME="${2:?--project-name 需要参数}"; shift 2 ;;
    --no-build) BUILD=0; shift ;;
    --force) FORCE=1; shift ;;
    -h|--help) usage; exit 0 ;;
    -*) echo "demo-deploy: 未知参数: $1" >&2; usage >&2; exit 2 ;;
    *)
      if [ -n "$TARGET_RAW" ]; then echo "demo-deploy: 只能指定一个目标目录" >&2; exit 2; fi
      TARGET_RAW="$1"; shift ;;
  esac
done

[ -n "$TARGET_RAW" ] || { usage >&2; exit 2; }

require_cmd git docker openssl curl python3
ensure_docker_config
docker info >/dev/null 2>&1 || die "无法连接 Docker daemon；请确认 Docker 已启动"

# ---- 参数校验 -------------------------------------------------------------
if ! [[ "$PROJECT_NAME" =~ ^[a-z0-9][a-z0-9_.-]*$ ]]; then
  die "--project-name 只能使用小写字母、数字、.、_、-，且以字母/数字开头: $PROJECT_NAME"
fi
if [ "$PROJECT_NAME" = "feedstock" ]; then
  die "--project-name 不能使用开发栈保留的 feedstock；请使用独立项目名（默认 feedstock-demo）"
fi
if ! [[ "$CENTER_PORT" =~ ^[0-9]+$ ]] || [ "$CENTER_PORT" -lt 1 ] || [ "$CENTER_PORT" -gt 65535 ]; then
  die "--center-port 非法: $CENTER_PORT"
fi
IFS=',' read -r -a _cports <<< "$CONNECTOR_PORTS"
if [ "${#_cports[@]}" -ne 2 ]; then
  die "--connector-ports 需要两个逗号分隔端口（张伟、王强），例如 9543,9544"
fi
for _p in "${_cports[@]}"; do
  if ! [[ "$_p" =~ ^[0-9]+$ ]] || [ "$_p" -lt 1 ] || [ "$_p" -gt 65535 ]; then
    die "连接器端口非法: $_p"
  fi
  if [ "$_p" = "$CENTER_PORT" ]; then
    die "连接器端口不能与中心端口相同: $_p"
  fi
done
if [ "${_cports[0]}" = "${_cports[1]}" ]; then
  die "两个连接器端口不能相同: $CONNECTOR_PORTS"
fi
CONNECTOR_PORT_1="${_cports[0]}"
CONNECTOR_PORT_2="${_cports[1]}"
unset _p _cports
CONNECTOR_PORTS="${CONNECTOR_PORT_1},${CONNECTOR_PORT_2}"
# 强制与开发默认端口隔离（开发栈/E2E 固定使用 8443/9443/9444）。
for _p in "$CENTER_PORT" "$CONNECTOR_PORT_1" "$CONNECTOR_PORT_2"; do
  case "$_p" in
    8443|9443|9444)
      die "演示部署必须使用独立端口，不能使用开发栈默认端口 $_p（开发栈/E2E 使用 8443/9443/9444）；请使用默认 8543/9543,9544 或其他空闲端口"
      ;;
  esac
done
unset _p

# ---- 目标目录校验 ---------------------------------------------------------
ROOT_REAL="$(cd "$ROOT" && pwd -P)"
mkdir -p "$TARGET_RAW"
TARGET="$(cd "$TARGET_RAW" && pwd -P)"
if [ "$TARGET" = "/" ]; then
  die "目标目录不能是 /"
fi
case "$TARGET/" in
  "$ROOT_REAL"/*)
    die "目标目录不能位于开发仓库内（$ROOT_REAL）；请指定仓库外目录，例如 /home/lightning/work/feedstock-demo"
    ;;
esac
if [ "$TARGET" = "$ROOT_REAL" ]; then
  die "目标目录不能是开发仓库本身"
fi

# 既有演示部署（有 deploy.env + bin/demo-down.sh）允许原地重部署；其他非空目录需 --force。
EXISTING_DEPLOY=0
if [ -f "$TARGET/deploy.env" ]; then
  EXISTING_DEPLOY=1
elif [ -n "$(ls -A "$TARGET" 2>/dev/null || true)" ] && [ "$FORCE" -ne 1 ]; then
  die "目标目录非空且不是既有演示部署: $TARGET（如确认覆盖请加 --force，或换一个空目录）"
fi

# ---- 解析提交并导出只读快照 -----------------------------------------------
COMMIT_FULL="$(git -C "$ROOT" rev-parse --verify "${REF}^{commit}" 2>/dev/null || true)"
[ -n "$COMMIT_FULL" ] || die "无法解析 git 引用: $REF（请在 feedstock 仓库内运行）"
COMMIT_SHORT="$(git -C "$ROOT" rev-parse --short=9 "$COMMIT_FULL")"
log "部署来源: ${REF}@${COMMIT_SHORT}（只含已提交内容；开发工作区未提交改动不会进入演示）"
log "目标目录: ${TARGET}"

CENTER_IMAGE="${PROJECT_NAME}-center:${COMMIT_SHORT}"
EMBEDDING_IMAGE="${PROJECT_NAME}-embedding:${COMMIT_SHORT}"
CONNECTOR_PREFIX="${PROJECT_NAME}-connector"
WEB_ORIGIN="https://localhost:${CENTER_PORT}"

# 若存在旧部署（含上次中断的半成品部署），先停止它（其数据卷/连接器容器一并清理；演示数据会重置）。
if [ "$EXISTING_DEPLOY" -eq 1 ]; then
  log "停止目标目录中的旧演示部署..."
  if [ -f "$TARGET/bin/demo-down.sh" ]; then
    bash "$TARGET/bin/demo-down.sh" --volumes --purge >/dev/null 2>&1 || warn "旧演示部署停止返回非零（继续部署，稍后仍会检查端口/容器）"
  elif [ -f "$TARGET/app/scripts/demo-down.sh" ]; then
    (
      set -a
      # shellcheck disable=SC1091
      source "$TARGET/deploy.env"
      set +a
      export FEEDSTOCK_DEPLOYED=1 FEEDSTOCK_SKIP_TOOLCHAIN=1
      bash "$TARGET/app/scripts/demo-down.sh" --volumes --purge
    ) >/dev/null 2>&1 || warn "旧演示部署（中断残留）停止返回非零（继续部署，稍后仍会检查端口/容器）"
  else
    warn "目标目录存在旧 deploy.env 但缺少停止脚本；将尝试直接替换 app/ 并继续"
  fi
fi

# 端口占用检查（避免与开发栈/其他演示冲突；只检查 listen）。
if command -v ss >/dev/null 2>&1; then
  _occupied=""
  for _p in "$CENTER_PORT" "$CONNECTOR_PORT_1" "$CONNECTOR_PORT_2"; do
    if ss -ltn 2>/dev/null | awk '{print $4}' | grep -qE "[:.]${_p}$"; then
      _occupied="${_occupied} ${_p}"
    fi
  done
  if [ -n "$_occupied" ]; then
    die "以下宿主端口已被占用:${_occupied}（开发栈默认使用 8443/9443/9444；可直接改用空闲端口，或先停止占用进程/旧演示）"
  fi
  unset _p _occupied
fi

# 导出快照（目标目录自包含；不包含 .git/tmp/node_modules）。
rm -rf "$TARGET/app" "$TARGET/bin" "$TARGET/DEPLOY-INFO.md"
mkdir -p "$TARGET/app" "$TARGET/bin" "$TARGET/.deploy"
git -C "$ROOT" archive --format=tar "$COMMIT_FULL" | tar -xf - -C "$TARGET/app"
[ -f "$TARGET/app/scripts/demo-up.sh" ] || die "快照缺少 scripts/demo-up.sh；请确认 --ref 指向包含演示部署能力的提交"
ok "已导出代码快照: ${TARGET}/app（${COMMIT_SHORT}）"

# ---- 写入部署配置（非秘密；密钥/初始密码由 app/scripts/dev-up.sh 写入 app/tmp/compose.env）----
{
  printf '# feedstock 独立演示部署配置（由 scripts/demo-deploy.sh 生成；非秘密；请勿提交）\n'
  printf 'FEEDSTOCK_DEPLOYED=1\n'
  printf 'TARGET_DIR=%q\n' "$TARGET"
  printf 'DEPLOY_REF=%q\n' "$REF"
  printf 'DEPLOY_COMMIT=%q\n' "$COMMIT_FULL"
  printf 'COMPOSE_PROJECT_NAME=%q\n' "$PROJECT_NAME"
  printf 'COMPOSE_NETWORK=%q\n' "$PROJECT_NAME"
  printf 'CENTER_PORT=%q\n' "$CENTER_PORT"
  printf 'WEB_ORIGIN=%q\n' "$WEB_ORIGIN"
  printf 'CONNECTOR_CONTAINER_PREFIX=%q\n' "$CONNECTOR_PREFIX"
  printf 'DEMO_CONNECTOR_PORTS=%q\n' "$CONNECTOR_PORTS"
  printf 'CENTER_IMAGE=%q\n' "$CENTER_IMAGE"
  printf 'EMBEDDING_IMAGE=%q\n' "$EMBEDDING_IMAGE"
} >"$TARGET/deploy.env"
chmod 0644 "$TARGET/deploy.env"

# ---- 在目标目录内构建并启动（不引用开发工作区）----------------------------
log "在目标目录构建并启动独立演示栈（Compose 项目 ${PROJECT_NAME}，端口 ${CENTER_PORT} / ${CONNECTOR_PORTS}）..."
DEPLOYED_ENV=(
  FEEDSTOCK_DEPLOYED=1
  FEEDSTOCK_SKIP_TOOLCHAIN=1
  COMPOSE_PROJECT_NAME="$PROJECT_NAME"
  COMPOSE_NETWORK="$PROJECT_NAME"
  CONNECTOR_CONTAINER_PREFIX="$CONNECTOR_PREFIX"
  DEMO_CONNECTOR_PORTS="$CONNECTOR_PORTS"
  CENTER_PORT="$CENTER_PORT"
  WEB_ORIGIN="$WEB_ORIGIN"
  CENTER_IMAGE="$CENTER_IMAGE"
  EMBEDDING_IMAGE="$EMBEDDING_IMAGE"
)
if [ "$BUILD" -eq 1 ]; then
  env "${DEPLOYED_ENV[@]}" bash "$TARGET/app/scripts/demo-up.sh"
else
  env "${DEPLOYED_ENV[@]}" bash "$TARGET/app/scripts/demo-up.sh" --no-build
fi

# ---- 生成管理入口与部署信息 -----------------------------------------------
make_wrapper() {
  local path="$1"
  shift
  {
    printf '#!/usr/bin/env bash\n'
    printf '# 由 scripts/demo-deploy.sh 生成；独立演示部署管理入口。\n'
    printf 'set -euo pipefail\n'
    printf 'TARGET="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"\n'
    printf 'if [ ! -f "$TARGET/deploy.env" ]; then echo "缺少 $TARGET/deploy.env；请重新部署" >&2; exit 1; fi\n'
    printf 'set -a\n# shellcheck disable=SC1091\nsource "$TARGET/deploy.env"\nset +a\n'
    printf 'export FEEDSTOCK_DEPLOYED=1 FEEDSTOCK_SKIP_TOOLCHAIN=1\n'
    printf '%s\n' "$@"
  } >"$path"
  chmod 0755 "$path"
}

make_wrapper "$TARGET/bin/demo-up.sh" 'exec bash "$TARGET/app/scripts/demo-up.sh" "$@"'
make_wrapper "$TARGET/bin/demo-down.sh" 'exec bash "$TARGET/app/scripts/demo-down.sh" "$@"'
make_wrapper "$TARGET/bin/demo-status.sh" '
CA="$TARGET/app/tmp/certs/ca.crt"
URL="https://localhost:${CENTER_PORT}"
echo "feedstock 独立演示部署"
echo "  目录:     $TARGET"
echo "  版本:     ${DEPLOY_REF}@${DEPLOY_COMMIT}"
echo "  访问地址: ${URL}/"
echo "  项目/网络: ${COMPOSE_PROJECT_NAME} / ${COMPOSE_NETWORK}"
echo "  连接器:   ${DEMO_CONNECTOR_PORTS}（容器 ${CONNECTOR_CONTAINER_PREFIX}-zhangwei / -wangqiang）"
echo "  CA:       $TARGET/app/docker/certs/test-ca.crt"
echo "--- 健康检查 ---"
if [ -s "$CA" ] && curl -fsS --max-time 5 --cacert "$CA" "${URL}/api/v1/health"; then
  echo
else
  echo "中心不健康或未运行（$URL）" >&2
  exit 1
fi
echo "--- 容器（project=${COMPOSE_PROJECT_NAME}）---"
docker ps --filter "label=com.docker.compose.project=${COMPOSE_PROJECT_NAME}" --format "table {{.Names}}\t{{.Status}}\t{{.Ports}}" 2>/dev/null || true
for c in "${CONNECTOR_CONTAINER_PREFIX}-zhangwei" "${CONNECTOR_CONTAINER_PREFIX}-wangqiang"; do
  if docker inspect "$c" >/dev/null 2>&1; then
    docker ps --filter "name=^/${c}$" --format "table {{.Names}}\t{{.Status}}" 2>/dev/null | tail -n +2 || true
  fi
done
'
make_wrapper "$TARGET/bin/demo-logs.sh" '
service="${1:-center}"
lines="${2:-100}"
case "$service" in
  connector-zhangwei|connector-wangqiang) container="${CONNECTOR_CONTAINER_PREFIX}-${service#connector-}" ;;
  center|db|embedding) container="${COMPOSE_PROJECT_NAME}-${service}-1" ;;
  *) echo "用法: $0 [center|db|embedding|connector-zhangwei|connector-wangqiang] [lines]" >&2; exit 2 ;;
esac
exec docker logs --tail "$lines" "$container"
'

cat >"$TARGET/bin/windows-demo-setup.ps1" <<EOF
# 独立演示部署的 Windows 引导脚本（由 scripts/demo-deploy.sh 生成）。
# 安装/检查固定测试 CA（与开发环境同一 CA），并验证 Windows -> WSL2 的演示端口。
# 默认端口: center ${CENTER_PORT}, connectors ${CONNECTOR_PORTS}
param([switch]\$Remove, [switch]\$NoPortProxy)
\$target = Split-Path -Parent \$PSScriptRoot
\$script = Join-Path \$target 'app\\scripts\\windows-demo-setup.ps1'
\$params = @{ CenterPort = ${CENTER_PORT}; ConnectorPorts = @(${CONNECTOR_PORT_1}, ${CONNECTOR_PORT_2}) }
if (\$Remove) { \$params.Remove = \$true }
if (\$NoPortProxy) { \$params.NoPortProxy = \$true }
& \$script @params
EOF
chmod 0644 "$TARGET/bin/windows-demo-setup.ps1"

DEPLOYED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
cat >"$TARGET/.deploy/manifest" <<EOF
target=${TARGET}
ref=${REF}
commit=${COMMIT_FULL}
short_commit=${COMMIT_SHORT}
deployed_at=${DEPLOYED_AT}
compose_project=${PROJECT_NAME}
compose_network=${PROJECT_NAME}
center_port=${CENTER_PORT}
connector_ports=${CONNECTOR_PORTS}
connector_prefix=${CONNECTOR_PREFIX}
center_image=${CENTER_IMAGE}
embedding_image=${EMBEDDING_IMAGE}
ca_sha256=$(sha256sum "$TARGET/app/docker/certs/test-ca.crt" | awk '{print $1}')
EOF
chmod 0644 "$TARGET/.deploy/manifest"

TARGET_WIN="$(printf '%s' "$TARGET" | sed 's#/#\\\\#g')"
WIN_PATH="\\\\wsl.localhost\\Ubuntu-22.04${TARGET_WIN}\\bin\\windows-demo-setup.ps1"
cat >"$TARGET/DEPLOY-INFO.md" <<EOF
# feedstock 独立演示部署

> 由 \`scripts/demo-deploy.sh\` 生成；**目标目录自包含，不依赖开发工作区**，可长期保持运行，开发可继续迭代。

- **访问地址**：${WEB_ORIGIN}/
- **演示账号**：\`admin / DemoAdmin123\`；\`zhangwei / lina / wangqiang / chenjing\` 均为 \`DemoUser123\`
- **部署版本**：\`${REF}@${COMMIT_SHORT}\`（${DEPLOYED_AT}）
- **演示目录**：\`${TARGET}\`（代码快照在 \`app/\`，配置 \`deploy.env\`，数据/证书在 \`app/tmp/\`）
- **隔离标识**：Compose 项目/网络 \`${PROJECT_NAME}\`；镜像 \`${CENTER_IMAGE}\` / \`${EMBEDDING_IMAGE}\`；连接器容器 \`${CONNECTOR_PREFIX}-zhangwei/wangqiang\`（host 端口 ${CONNECTOR_PORTS}）；命名卷 \`${PROJECT_NAME}_pgdata\`、\`${PROJECT_NAME}_center-data\`
- **测试 CA**：\`${TARGET}/app/docker/certs/test-ca.crt\`（仓库固定测试 CA，与开发/此前演示相同，Windows 无需重装信任）

## 日常管理

\`\`\`bash
${TARGET}/bin/demo-status.sh        # 健康检查 + 容器状态
${TARGET}/bin/demo-up.sh            # 重置演示数据并重启（约 1-2 分钟；CA 不变）
${TARGET}/bin/demo-down.sh          # 停止（保留数据卷）
${TARGET}/bin/demo-down.sh --volumes --purge   # 停止并清理数据
${TARGET}/bin/demo-logs.sh center 100          # 中心日志；也可 db / embedding / connector-zhangwei / connector-wangqiang
\`\`\`

## Windows 浏览器

- 固定测试 CA 已安装到当前 Windows 用户；演示端口 ${CENTER_PORT}/${CONNECTOR_PORTS} 通过 WSL2 localhost 转发（脚本可在不可达时加 portproxy）。**无需重新安装 CA**。
- 验证/修复（Windows PowerShell）：
  \`\`\`powershell
  powershell -NoProfile -ExecutionPolicy Bypass -File "${WIN_PATH}"
  \`\`\`
- 打开 ${WEB_ORIGIN}/；若 Chrome/Edge 之前打开过旧页面，请完全重启并重新打开。

## 更新与重部署

- 在开发仓库继续迭代并提交后，重新执行（默认取 \`main\` 已提交快照，不包含未提交改动）：
  \`\`\`bash
  bash /home/lightning/work/feedstock/scripts/demo-deploy.sh ${TARGET}
  \`\`\`
- 重部署会先停旧演示栈并**重置演示数据**（短暂中断）；如需零中断，可部署到新目录并改用其他端口/项目名后切换。
- 开发栈（默认 Compose 项目 \`feedstock\`、端口 8443/9443/9444、镜像 \`feedstock-*:local\`、连接器 \`feedstock-dev-demo-connector-*\`）与本演示互不影响，可同时运行。

## 更多说明

- 部署/隔离/回滚/故障排查：\`app/docs/demo-deploy.md\`
- 演示动线、账号与示例数据：\`app/docs/demo.md\`；数据摘要：\`app/tmp/demo/DEMO-SUMMARY.md\`
EOF
chmod 0644 "$TARGET/DEPLOY-INFO.md"

cat >&2 <<EOF

feedstock 独立演示部署完成：
  目录       ${TARGET}
  版本       ${REF}@${COMMIT_SHORT}
  访问地址   ${WEB_ORIGIN}/
  演示账号   admin / DemoAdmin123；zhangwei、lina、wangqiang、chenjing / DemoUser123
  隔离       project=${PROJECT_NAME} network=${PROJECT_NAME} center=${CENTER_PORT} connectors=${CONNECTOR_PORTS}
             镜像 ${CENTER_IMAGE} / ${EMBEDDING_IMAGE}；连接器 ${CONNECTOR_PREFIX}-*
             （开发栈默认 project=feedstock、端口 8443/9443/9444，可同时运行）
  CA 证书    ${TARGET}/app/docker/certs/test-ca.crt（固定测试 CA；Windows 无需重装）
  管理       ${TARGET}/bin/demo-status.sh | demo-up.sh | demo-down.sh | demo-logs.sh
  部署文档   ${TARGET}/DEPLOY-INFO.md、${TARGET}/app/docs/demo-deploy.md
  Windows    ${TARGET}/bin/windows-demo-setup.ps1（检测端口/信任）
EOF
ok "独立演示部署完成"

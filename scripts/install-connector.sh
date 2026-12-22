#!/usr/bin/env bash
# 安装/升级 feedstock 连接器（Linux，Docker 容器 + 离线镜像包）。
#
# 行为概要：
#   - 解压发布包后运行本脚本；首次安装创建 <安装目录>/app、data/、connector.env、install.env、
#     connector.sh，加载包内连接器镜像，并通过一次性容器运行连接器 setup 完成配置。
#   - 同目录重跑用于升级：保留 data/（connector.json、secrets、storage）与连接器身份/PAT/证书，
#     只替换 app/ 与镜像并重启服务（复用现有配置）；--reconfigure 会在停服后重新运行 setup（默认沿用已有配置，可修改证书/CA/PAT）。
#   - 连接器容器使用 host 网络，单端口 HTTPS 直接监听 CONNECTOR_PORT（默认 9044），
#     数据目录 <安装目录>/data 挂载到容器 /data。
#   - 不打印密码、PAT、连接器凭据或私钥；setup 的交互/非交互参数通过 `--` 透传。
#
# 用法：
#   bash install-connector.sh [安装选项] [-- <setup 参数...>]
#   默认交互式：依次询问安装目录、项目名、端口；已有安装会询问升级/重新配置/取消，首次安装会确认；
#   setup 继续交互询问中心地址、CA、账户/PAT、对外取数地址等。自动化请加 --non-interactive。
#   bash install-connector.sh --non-interactive \
#     --install-dir $HOME/.local/share/feedstock-connector --center-url https://center.example:9043 ...
#
# 安装选项：
#   --install-dir <目录>    安装目录（默认 $HOME/.local/share/feedstock-connector）
#   --project-name <名称>   Compose 项目名（默认 feedstock-connector；禁止 feedstock/feedstock-demo）
#   --port <端口>           连接器 HTTPS 监听端口（默认 9044；容器使用 host 网络）
#   --reconfigure           已有安装上停服并重新运行 setup（保留 data/，默认沿用已有配置）
#   --non-interactive       非交互模式；setup 也以非交互运行
#   --                      其后的参数原样传给连接器 setup
#   -h, --help              显示本帮助
#
# 环境变量：CONNECTOR_INSTALL_DIR / CONNECTOR_INSTALL_PROJECT / CONNECTOR_INSTALL_PORT /
#           CONNECTOR_INSTALL_NON_INTERACTIVE=1
#
# 完整文档见发布包内 docs/connector.md、docs/connector-setup.md 与 docs/center-install.md。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}" 2>/dev/null || printf '%s' "${BASH_SOURCE[0]}")")" && pwd -P)"
if [ -f "$SCRIPT_DIR/RELEASE-INFO" ]; then
  SOURCE_ROOT="$SCRIPT_DIR"
else
  SOURCE_ROOT="$(cd "$SCRIPT_DIR/.." && pwd -P)"
fi

log()  { printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*" >&2; }
ok()   { printf '  ok  %s\n' "$*" >&2; }
warn() { printf '  WARN %s\n' "$*" >&2; }
die()  { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

usage() {
  awk 'NR == 1 { next } /^# ?/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

env_quote() {
  local v="${1-}"
  case "$v" in
    *$'\n'*|*$'\r'*) die "配置值包含换行，无法写入 env 文件" ;;
  esac
  if [[ "$v" =~ ^[A-Za-z0-9_@%+=:,./?~-]*$ ]]; then
    printf '%s' "$v"
    return 0
  fi
  v="${v//\\/\\\\}"
  v="${v//\"/\\\"}"
  v="${v//\$/\$\$}"
  printf '"%s"' "$v"
}

env_unquote() {
  local v="${1-}" out="" i=0 c n len
  if [ "${#v}" -ge 2 ] && [[ "$v" == \"*\" ]]; then
    v="${v:1:${#v}-2}"
    len=${#v}
    while [ "$i" -lt "$len" ]; do
      c="${v:i:1}"
      if [ "$c" = '\' ] && [ $((i + 1)) -lt "$len" ]; then
        n="${v:i+1:1}"
        case "$n" in
          '\') out+='\'; i=$((i + 2)); continue ;;
          '"') out+='"'; i=$((i + 2)); continue ;;
        esac
      fi
      if [ "$c" = '$' ] && [ "${v:i+1:1}" = '$' ]; then
        out+='$'
        i=$((i + 2))
        continue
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

env_file_get() {
  local file="$1" key="$2" line
  [ -f "$file" ] || return 0
  line="$(grep -m1 "^${key}=" "$file" 2>/dev/null || true)"
  [ -n "$line" ] || return 0
  env_unquote "${line#*=}"
}

ensure_docker_config() {
  if [ -n "${DOCKER_CONFIG:-}" ]; then
    mkdir -p "$DOCKER_CONFIG" 2>/dev/null || true
    return 0
  fi
  local def="${HOME:-/root}/.docker" need=0
  if [ ! -d "$def" ]; then mkdir -p "$def" 2>/dev/null || need=1; fi
  if [ -d "$def" ] && { [ ! -w "$def" ] || { [ -d "$def/buildx" ] && [ ! -w "$def/buildx" ]; }; }; then
    need=1
  fi
  if [ "$need" -eq 1 ]; then
    export DOCKER_CONFIG="$TARGET/.docker-config"
    mkdir -p "$DOCKER_CONFIG" 2>/dev/null || die "无法创建可写的 Docker 配置目录: $DOCKER_CONFIG"
  fi
}

has_setup_arg() {
  local needle="$1" arg
  for arg in "${SETUP_ARGS[@]}"; do
    [ "$arg" = "$needle" ] && return 0
    case "$arg" in "$needle"=*) return 0 ;; esac
  done
  return 1
}

# ---------------------------------------------------------------------------
# 参数解析
# ---------------------------------------------------------------------------
DEFAULT_INSTALL_DIR="${HOME:-/root}/.local/share/feedstock-connector"
DEFAULT_PROJECT="feedstock-connector"
DEFAULT_PORT="9044"

CLI_INSTALL_DIR=""; SET_INSTALL_DIR=0
CLI_PROJECT=""; SET_PROJECT=0
CLI_PORT=""; SET_PORT=0
NON_INTERACTIVE=0
RECONFIGURE=0
SETUP_ARGS=()

while [ $# -gt 0 ]; do
  case "$1" in
    -h|--help) usage; exit 0 ;;
    --install-dir) CLI_INSTALL_DIR="${2:?--install-dir 需要目录}"; SET_INSTALL_DIR=1; shift 2 ;;
    --install-dir=*) CLI_INSTALL_DIR="${1#--install-dir=}"; SET_INSTALL_DIR=1; shift ;;
    --project-name) CLI_PROJECT="${2:?--project-name 需要名称}"; SET_PROJECT=1; shift 2 ;;
    --project-name=*) CLI_PROJECT="${1#--project-name=}"; SET_PROJECT=1; shift ;;
    --port) CLI_PORT="${2:?--port 需要端口}"; SET_PORT=1; shift 2 ;;
    --port=*) CLI_PORT="${1#--port=}"; SET_PORT=1; shift ;;
    --reconfigure) RECONFIGURE=1; shift ;;
    --non-interactive) NON_INTERACTIVE=1; shift ;;
    --) shift; SETUP_ARGS=("$@"); break ;;
    -*) die "未知参数: $1（运行 --help 查看用法；setup 参数请放在 -- 之后）" ;;
    *) die "未知位置参数: $1（运行 --help 查看用法）" ;;
  esac
done

for c in docker openssl tar sha256sum stat id awk sed grep; do
  command -v "$c" >/dev/null 2>&1 || die "缺少依赖命令: $c"
done
docker compose version >/dev/null 2>&1 || die "缺少 Docker Compose 插件（docker compose）"
docker info >/dev/null 2>&1 || die "无法连接 Docker daemon；请确认 Docker 已启动且当前用户可访问"
[ -f "$SOURCE_ROOT/RELEASE-INFO" ] || die "不是连接器发布包（缺少 RELEASE-INFO）；请在解压后的发布包内运行"
[ -f "$SOURCE_ROOT/images/manifest.env" ] || die "发布包缺少 images/manifest.env（需要离线镜像包）"
[ -f "$SOURCE_ROOT/docker/connector-compose.yaml" ] || die "发布包缺少 docker/connector-compose.yaml"
for skill in feedstock-data-governance feedstock-retrieval; do
  [ -f "$SOURCE_ROOT/skills/$skill/SKILL.md" ] || die "发布包缺少 skills/$skill/SKILL.md"
done

SOURCE_VERSION="$(env_file_get "$SOURCE_ROOT/RELEASE-INFO" version)"
SOURCE_COMMIT="$(env_file_get "$SOURCE_ROOT/RELEASE-INFO" commit)"
SOURCE_VERSION="${SOURCE_VERSION:-local}"
SOURCE_COMMIT="${SOURCE_COMMIT:-unknown}"
case "$SOURCE_VERSION" in
  *[!A-Za-z0-9_.-]*) die "版本号包含不适合 Docker 镜像标签的字符: $SOURCE_VERSION" ;;
esac

HOST_UID="$(id -u)"
HOST_GID="$(id -g)"
case "$(uname -m)" in
  x86_64) HOST_ARCH=amd64 ;;
  aarch64|arm64) HOST_ARCH=arm64 ;;
  *) HOST_ARCH="$(uname -m)" ;;
esac
if [ "$HOST_UID" -eq 0 ]; then
  CONNECTOR_UID=10001
else
  CONNECTOR_UID="$HOST_UID"
fi

OFFLINE_ARCH="$(env_file_get "$SOURCE_ROOT/images/manifest.env" IMAGE_ARCH)"
OFFLINE_IMAGE_NAME="$(env_file_get "$SOURCE_ROOT/images/manifest.env" IMAGE_CONNECTOR_NAME)"
OFFLINE_IMAGE_FILE="$(env_file_get "$SOURCE_ROOT/images/manifest.env" IMAGE_CONNECTOR_FILE)"
[ -n "$OFFLINE_ARCH" ] && [ -n "$OFFLINE_IMAGE_NAME" ] && [ -n "$OFFLINE_IMAGE_FILE" ] || die "离线镜像清单损坏: $SOURCE_ROOT/images/manifest.env"
case "$OFFLINE_IMAGE_FILE" in /*|*..*) die "离线镜像清单包含不安全路径: $OFFLINE_IMAGE_FILE" ;; esac
[ -f "$SOURCE_ROOT/$OFFLINE_IMAGE_FILE" ] || die "离线镜像文件缺失: $SOURCE_ROOT/$OFFLINE_IMAGE_FILE"
[ "$OFFLINE_ARCH" = "linux/$HOST_ARCH" ] || die "离线镜像架构 $OFFLINE_ARCH 与主机 linux/$HOST_ARCH 不一致"

INSTALL_DIR_RAW="${CONNECTOR_INSTALL_DIR:-$DEFAULT_INSTALL_DIR}"
PROJECT_RAW="${CONNECTOR_INSTALL_PROJECT:-$DEFAULT_PROJECT}"
PORT_RAW="${CONNECTOR_INSTALL_PORT:-$DEFAULT_PORT}"
[ "${CONNECTOR_INSTALL_NON_INTERACTIVE:-0}" = "1" ] && NON_INTERACTIVE=1
[ "$SET_INSTALL_DIR" -eq 1 ] && INSTALL_DIR_RAW="$CLI_INSTALL_DIR"
[ "$SET_PROJECT" -eq 1 ] && PROJECT_RAW="$CLI_PROJECT"
[ "$SET_PORT" -eq 1 ] && PORT_RAW="$CLI_PORT"

resolve_install_dir() {
  local raw="$1" parent base
  raw="${raw#"${raw%%[![:space:]]*}"}"
  raw="${raw%"${raw##*[![:space:]]}"}"
  [ -n "$raw" ] || die "安装目录不能为空"
  if [ -e "$raw" ]; then
    [ -d "$raw" ] || die "安装目录已存在但不是目录: $raw"
    TARGET="$(cd "$raw" && pwd -P)" || die "无法访问安装目录: $raw"
  else
    parent="$(dirname "$raw")"
    base="$(basename "$raw")"
    mkdir -p "$parent" 2>/dev/null || die "无法创建安装目录的父目录: $parent（请检查权限或改用可写路径）"
    parent="$(cd "$parent" && pwd -P)" || die "无法访问安装目录父目录: $parent"
    TARGET="$parent/$base"
  fi
  [ "$TARGET" != "/" ] || die "安装目录不能是 /"
  APP_DIR="$TARGET/app"
  DATA_DIR="$TARGET/data"
  SKILLS_DIR="$TARGET/skills"
  CONNECTOR_ENV="$TARGET/connector.env"
  STATE_FILE="$TARGET/install.env"
}

load_existing_state() {
  HAD_EXISTING=0
  EX_PROJECT=""; EX_PORT=""; EX_DATA_DIR=""; EX_VERSION=""
  if [ -f "$STATE_FILE" ] || [ -f "$CONNECTOR_ENV" ]; then
    if [ ! -f "$STATE_FILE" ] || [ ! -f "$CONNECTOR_ENV" ]; then
      die "检测到不完整安装（缺少 install.env 或 connector.env）: $TARGET；请修复文件或改用新目录"
    fi
    HAD_EXISTING=1
    local fmt
    fmt="$(env_file_get "$STATE_FILE" INSTALL_FORMAT)"
    [ "$fmt" = "1" ] || die "安装状态格式不支持或损坏（INSTALL_FORMAT=${fmt:-空}）: $STATE_FILE"
    EX_PROJECT="$(env_file_get "$STATE_FILE" PROJECT_NAME)"
    EX_PORT="$(env_file_get "$STATE_FILE" CONNECTOR_PORT)"
    EX_DATA_DIR="$(env_file_get "$STATE_FILE" CONNECTOR_DATA_DIR)"
    EX_VERSION="$(env_file_get "$STATE_FILE" SOURCE_VERSION)"
  fi
  if [ -d "$TARGET" ] && [ "$HAD_EXISTING" -eq 0 ]; then
    local entry
    for entry in "$TARGET"/* "$TARGET"/.[!.]* "$TARGET"/..?*; do
      [ -e "$entry" ] || continue
      case "$(basename "$entry")" in
        app|data|.docker-config|.tmp-install.*|.app.new.*|.app.old.*) ;;
        *) die "目标目录非空且不是已有安装: $TARGET（发现 $(basename "$entry")）；请改用空目录或清理现有文件" ;;
      esac
    done
  fi
}

resolve_install_dir "$INSTALL_DIR_RAW"
load_existing_state

if [ "$NON_INTERACTIVE" -eq 0 ] && [ ! -t 0 ]; then
  die "交互模式需要终端（stdin 不是 TTY）；自动化请加 --non-interactive，详见 --help"
fi

# 交互式安装目录/项目名/端口确认。
if [ "$NON_INTERACTIVE" -eq 0 ]; then
  printf 'feedstock 连接器容器安装器（Linux / Docker）\n' >&2
  printf '安装目录 [%s]: ' "$TARGET" >&2
  IFS= read -r ans || die "读取输入失败"
  if [ -n "$ans" ] && [ "$ans" != "$TARGET" ]; then
    resolve_install_dir "$ans"
    load_existing_state
  fi
fi

if [ "$HAD_EXISTING" -eq 1 ]; then
  EFFECTIVE_PROJECT="${EX_PROJECT:-$DEFAULT_PROJECT}"
  EFFECTIVE_PORT="${EX_PORT:-$DEFAULT_PORT}"
else
  EFFECTIVE_PROJECT="$PROJECT_RAW"
  EFFECTIVE_PORT="$PORT_RAW"
fi
[ "$SET_PROJECT" -eq 1 ] && EFFECTIVE_PROJECT="$PROJECT_RAW"
[ "$SET_PORT" -eq 1 ] && EFFECTIVE_PORT="$PORT_RAW"

if [ "$NON_INTERACTIVE" -eq 0 ]; then
  printf 'Compose 项目名 [%s]: ' "$EFFECTIVE_PROJECT" >&2
  IFS= read -r ans || die "读取输入失败"
  [ -n "$ans" ] && EFFECTIVE_PROJECT="$ans"
  printf '连接器 HTTPS 端口 [%s]: ' "$EFFECTIVE_PORT" >&2
  IFS= read -r ans || die "读取输入失败"
  [ -n "$ans" ] && EFFECTIVE_PORT="$ans"
fi

case "$EFFECTIVE_PROJECT" in
  feedstock|feedstock-demo) die "项目名 $EFFECTIVE_PROJECT 为开发/人工验收保留栈，禁止使用" ;;
esac
[[ "$EFFECTIVE_PROJECT" =~ ^[a-z0-9][a-z0-9_-]{0,47}$ ]] || die "项目名非法: $EFFECTIVE_PROJECT（小写字母/数字/_/-，1..48 位）"
[[ "$EFFECTIVE_PORT" =~ ^[0-9]+$ ]] && [ "$EFFECTIVE_PORT" -ge 1 ] && [ "$EFFECTIVE_PORT" -le 65535 ] || die "端口非法: $EFFECTIVE_PORT"
if [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EX_PROJECT" ] && [ "$EX_PROJECT" != "$EFFECTIVE_PROJECT" ]; then
  die "已有安装使用 Compose 项目 $EX_PROJECT；更改项目名会切换数据目录/容器，请继续使用原项目名或改用新目录"
fi

CONNECTOR_IMAGE="${EFFECTIVE_PROJECT}-connector:${SOURCE_VERSION}"

# 若 -- 后提供了由安装器管理的 setup 路径参数，直接拒绝，避免配置与数据目录布局脱节。
if [ "${#SETUP_ARGS[@]}" -gt 0 ]; then
  for arg in "${SETUP_ARGS[@]}"; do
    case "$arg" in
      --install-dir|--install-dir=*|--config|--config=*|--secrets-dir|--secrets-dir=*|--storage-dir|--storage-dir=*|--listen-port|--listen-port=*)
        die "setup 参数 $arg 由安装器管理（数据目录固定为 /data，监听端口由 --port 指定）" ;;
      --install-system-ca)
        warn "容器内不支持安装系统信任；请使用 --ca-fingerprint/--ca-file，并在调用方/浏览器另行信任 CA" ;;
    esac
  done
fi

# 交互式选择升级/重新配置或确认首次安装。
if [ "$NON_INTERACTIVE" -eq 0 ]; then
  if [ "$HAD_EXISTING" -eq 1 ]; then
    if [ "$RECONFIGURE" -eq 1 ]; then
      printf '已有安装将停服后重新运行 setup（--reconfigure）；数据目录保留。\n' >&2
    else
      printf '\n检测到已有安装: %s\n' "$TARGET" >&2
      printf '  1) 升级并复用现有配置（保留 data/，不重新运行 setup；默认）\n' >&2
      printf '  2) 升级并重新运行 setup（默认沿用 data/ 中已有配置，可修改证书/CA/PAT/连接器）\n' >&2
      printf '  3) 取消\n' >&2
      printf '请选择 [1]: ' >&2
      IFS= read -r ans || die "读取输入失败"
      case "${ans:-1}" in
        1) ;;
        2) RECONFIGURE=1 ;;
        3) die "已取消，未做任何更改" ;;
        *) die "无效选择: $ans" ;;
      esac
    fi
  else
    printf '\n将首次安装 feedstock 连接器：\n' >&2
    printf '  安装目录  %s\n' "$TARGET" >&2
    printf '  Compose   project=%s port=%s\n' "$EFFECTIVE_PROJECT" "$EFFECTIVE_PORT" >&2
    printf '  首次安装会运行 setup；setup 将询问中心地址、CA 指纹/文件、数据源账户/PAT 与对外取数地址。\n' >&2
    printf '确认开始？[Y/n]: ' >&2
    IFS= read -r ans || die "读取输入失败"
    case "${ans:-y}" in
      y|Y|yes|YES) ;;
      n|N|no|NO) die "已取消，未做任何更改" ;;
      *) die "无效选择: $ans" ;;
    esac
  fi
fi

# ---------------------------------------------------------------------------
# 数据目录、镜像与 app
# ---------------------------------------------------------------------------
mkdir -p "$TARGET" 2>/dev/null || die "无法创建安装目录: $TARGET（请检查权限，或使用可写路径/--install-dir）"
ensure_docker_config
log "加载连接器离线镜像: $OFFLINE_IMAGE_FILE"
if ! docker load -i "$SOURCE_ROOT/$OFFLINE_IMAGE_FILE" >"$TARGET/.image-load.log.$$" 2>&1; then
  tail -n 20 "$TARGET/.image-load.log.$$" >&2 || true
  rm -f "$TARGET/.image-load.log.$$"
  die "加载离线镜像失败: $SOURCE_ROOT/$OFFLINE_IMAGE_FILE"
fi
rm -f "$TARGET/.image-load.log.$$"
docker image inspect "$OFFLINE_IMAGE_NAME" >/dev/null 2>&1 || die "离线镜像加载后未找到清单中的镜像: $OFFLINE_IMAGE_NAME"
docker tag "$OFFLINE_IMAGE_NAME" "$CONNECTOR_IMAGE" || die "无法标记连接器镜像: $OFFLINE_IMAGE_NAME -> $CONNECTOR_IMAGE"
ok "连接器镜像: $CONNECTOR_IMAGE"

mkdir -p "$DATA_DIR" "$APP_DIR/docker" || die "无法创建安装目录: $TARGET"
if [ "$HOST_UID" -eq 0 ]; then
  chown 0:0 "$DATA_DIR" 2>/dev/null || true
  chmod 0770 "$DATA_DIR" || die "无法设置数据目录权限: $DATA_DIR"
else
  chmod 0700 "$DATA_DIR" || die "无法设置数据目录权限: $DATA_DIR"
fi
[ -w "$DATA_DIR" ] || die "数据目录不可写: $DATA_DIR（请检查权限或用可写目录）"

cp -f "$SOURCE_ROOT/docker/connector-compose.yaml" "$APP_DIR/docker/connector-compose.yaml" || die "复制 Compose 文件失败"
if [ -d "$SOURCE_ROOT/docs" ]; then
  mkdir -p "$APP_DIR/docs"
  for doc in connector.md connector-setup.md center-install.md; do
    [ -f "$SOURCE_ROOT/docs/$doc" ] && cp -f "$SOURCE_ROOT/docs/$doc" "$APP_DIR/docs/$doc" || true
  done
fi

# 技能目录随连接器包安装并整体替换；升级保留外部指向该目录/子目录的符号链接。
SKILLS_NEW="$TARGET/.skills.new.$$"
SKILLS_OLD="$TARGET/.skills.old.$$"
rm -rf "$SKILLS_NEW" "$SKILLS_OLD"
mkdir -p "$SKILLS_NEW" || die "无法创建技能临时目录: $SKILLS_NEW"
cp -a "$SOURCE_ROOT/skills/." "$SKILLS_NEW/" || die "复制技能目录失败"
if [ -e "$SKILLS_DIR" ]; then
  mv "$SKILLS_DIR" "$SKILLS_OLD" || die "无法替换旧技能目录: $SKILLS_DIR"
fi
if ! mv "$SKILLS_NEW" "$SKILLS_DIR"; then
  [ -d "$SKILLS_OLD" ] && mv "$SKILLS_OLD" "$SKILLS_DIR" || true
  die "无法安装技能目录: $SKILLS_DIR"
fi
rm -rf "$SKILLS_OLD"
chmod 0755 "$SKILLS_DIR" 2>/dev/null || true
ok "技能目录已安装/更新: $SKILLS_DIR"

write_connector_env() {
  {
    printf '# feedstock 连接器运行期环境变量（非秘密；由 install-connector.sh 生成/更新）。\n'
    printf 'COMPOSE_PROJECT_NAME=%s\n' "$(env_quote "$EFFECTIVE_PROJECT")"
    printf 'CONNECTOR_IMAGE=%s\n' "$(env_quote "$CONNECTOR_IMAGE")"
    printf 'CONNECTOR_PORT=%s\n' "$(env_quote "$EFFECTIVE_PORT")"
    printf 'CONNECTOR_DATA_DIR=%s\n' "$(env_quote "$DATA_DIR")"
    printf 'CONNECTOR_UID=%s\n' "$(env_quote "$CONNECTOR_UID")"
    printf 'HOST_GID=%s\n' "$(env_quote "$HOST_GID")"
  } >"$CONNECTOR_ENV.tmp.$$"
  chmod 0600 "$CONNECTOR_ENV.tmp.$$"
  mv -f "$CONNECTOR_ENV.tmp.$$" "$CONNECTOR_ENV"
}

write_install_state() {
  local now installed_at
  now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  installed_at="${EX_INSTALLED_AT:-$now}"
  {
    printf '# feedstock 连接器安装状态（非秘密；由 install-connector.sh 生成/更新）。\n'
    printf 'INSTALL_FORMAT=1\n'
    printf 'INSTALL_DIR=%s\n' "$(env_quote "$TARGET")"
    printf 'PROJECT_NAME=%s\n' "$(env_quote "$EFFECTIVE_PROJECT")"
    printf 'CONNECTOR_PORT=%s\n' "$(env_quote "$EFFECTIVE_PORT")"
    printf 'CONNECTOR_DATA_DIR=%s\n' "$(env_quote "$DATA_DIR")"
    printf 'HOST_UID=%s\n' "$(env_quote "$HOST_UID")"
    printf 'HOST_GID=%s\n' "$(env_quote "$HOST_GID")"
    printf 'CONNECTOR_UID=%s\n' "$(env_quote "$CONNECTOR_UID")"
    printf 'CONNECTOR_IMAGE=%s\n' "$(env_quote "$CONNECTOR_IMAGE")"
    printf 'SOURCE_VERSION=%s\n' "$(env_quote "$SOURCE_VERSION")"
    printf 'SOURCE_COMMIT=%s\n' "$(env_quote "$SOURCE_COMMIT")"
    printf 'INSTALLED_AT=%s\n' "$(env_quote "$installed_at")"
    printf 'UPDATED_AT=%s\n' "$(env_quote "$now")"
  } >"$STATE_FILE.tmp.$$"
  chmod 0644 "$STATE_FILE.tmp.$$"
  mv -f "$STATE_FILE.tmp.$$" "$STATE_FILE"
}

write_connector_env
write_install_state

write_connector_script() {
  cat >"$TARGET/connector.sh" <<'CONNECTOR_SH_EOF'
#!/usr/bin/env bash
# feedstock 连接器安装管理入口（由 install-connector.sh 生成）。
# 读取本目录 install.env / connector.env；不打印 PAT/凭据/私钥。
set -euo pipefail

INSTALL_DIR="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}" 2>/dev/null || printf '%s' "${BASH_SOURCE[0]}")")" && pwd -P)"
APP_DIR="$INSTALL_DIR/app"
DATA_DIR="$INSTALL_DIR/data"
ENV_FILE="$INSTALL_DIR/connector.env"
STATE_FILE="$INSTALL_DIR/install.env"
COMPOSE_FILE="$APP_DIR/docker/connector-compose.yaml"

log()  { printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*" >&2; }
ok()   { printf '  ok  %s\n' "$*" >&2; }
warn() { printf '  WARN %s\n' "$*" >&2; }
die()  { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

env_unquote() {
  local v="${1-}" out="" i=0 c n len
  if [ "${#v}" -ge 2 ] && [[ "$v" == \"*\" ]]; then
    v="${v:1:${#v}-2}"
    len=${#v}
    while [ "$i" -lt "$len" ]; do
      c="${v:i:1}"
      if [ "$c" = '\' ] && [ $((i + 1)) -lt "$len" ]; then
        n="${v:i+1:1}"
        case "$n" in
          '\') out+='\'; i=$((i + 2)); continue ;;
          '"') out+='"'; i=$((i + 2)); continue ;;
        esac
      fi
      if [ "$c" = '$' ] && [ "${v:i+1:1}" = '$' ]; then
        out+='$'
        i=$((i + 2))
        continue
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

env_file_get() {
  local file="$1" key="$2" line
  [ -f "$file" ] || return 0
  line="$(grep -m1 "^${key}=" "$file" 2>/dev/null || true)"
  [ -n "$line" ] || return 0
  env_unquote "${line#*=}"
}

[ -f "$STATE_FILE" ] || die "不是有效的 feedstock 连接器安装目录（缺少 install.env）: $INSTALL_DIR"
[ -f "$ENV_FILE" ] || die "缺少运行期 env 文件: $ENV_FILE"
[ -f "$COMPOSE_FILE" ] || die "缺少 Compose 文件: $COMPOSE_FILE"

FORMAT="$(env_file_get "$STATE_FILE" INSTALL_FORMAT)"
[ "$FORMAT" = "1" ] || die "安装状态格式不支持: $STATE_FILE"
PROJECT_NAME="$(env_file_get "$STATE_FILE" PROJECT_NAME)"
CONNECTOR_PORT="$(env_file_get "$STATE_FILE" CONNECTOR_PORT)"
CONNECTOR_DATA_DIR="$(env_file_get "$STATE_FILE" CONNECTOR_DATA_DIR)"
CONNECTOR_UID="$(env_file_get "$STATE_FILE" CONNECTOR_UID)"
HOST_GID="$(env_file_get "$STATE_FILE" HOST_GID)"
CONNECTOR_IMAGE="$(env_file_get "$STATE_FILE" CONNECTOR_IMAGE)"
SOURCE_VERSION="$(env_file_get "$STATE_FILE" SOURCE_VERSION)"
[ -n "$CONNECTOR_DATA_DIR" ] || CONNECTOR_DATA_DIR="$DATA_DIR"
COMPOSE_PROJECT_NAME="$PROJECT_NAME"

ensure_docker_config() {
  if [ -n "${DOCKER_CONFIG:-}" ]; then mkdir -p "$DOCKER_CONFIG" 2>/dev/null || true; return 0; fi
  local def="${HOME:-/root}/.docker" need=0
  if [ ! -d "$def" ]; then mkdir -p "$def" 2>/dev/null || need=1; fi
  if [ -d "$def" ] && { [ ! -w "$def" ] || { [ -d "$def/buildx" ] && [ ! -w "$def/buildx" ]; }; }; then need=1; fi
  if [ "$need" -eq 1 ]; then
    export DOCKER_CONFIG="$INSTALL_DIR/.docker-config"
    mkdir -p "$DOCKER_CONFIG" 2>/dev/null || die "无法创建可写的 Docker 配置目录: $DOCKER_CONFIG"
  fi
}

compose() {
  ensure_docker_config
  env -u COMPOSE_PROJECT_NAME -u COMPOSE_FILE -u COMPOSE_PROFILES -u COMPOSE_ENV_FILES \
    -u CONNECTOR_IMAGE -u CONNECTOR_PORT -u CONNECTOR_DATA_DIR -u CONNECTOR_UID -u HOST_GID \
    docker compose -p "$PROJECT_NAME" --env-file "$ENV_FILE" -f "$COMPOSE_FILE" "$@"
}

print_info() {
  printf 'feedstock 连接器部署\n'
  printf '  安装目录   %s\n' "$INSTALL_DIR"
  printf '  版本       %s\n' "$SOURCE_VERSION"
  printf '  Compose    project=%s port=%s（host 网络）\n' "$PROJECT_NAME" "$CONNECTOR_PORT"
  printf '  镜像       %s\n' "$CONNECTOR_IMAGE"
  printf '  数据目录   %s（挂载到容器 /data；升级保留）\n' "$CONNECTOR_DATA_DIR"
  printf '  配置       %s/connector.json（容器内 /data/connector.json）\n' "$CONNECTOR_DATA_DIR"
  printf '  秘密       %s/secrets/（容器内 /data/secrets/）\n' "$CONNECTOR_DATA_DIR"
  printf '  原文存储   %s/storage/（容器内 /data/storage/）\n' "$CONNECTOR_DATA_DIR"
  printf '  技能目录   %s/skills（feedstock-data-governance / feedstock-retrieval）\n' "$INSTALL_DIR"
  printf '  管理命令   %s/connector.sh status | up | down [--volumes] | logs | info | setup | ingest | help\n' "$INSTALL_DIR"
}

wait_healthy() {
  local timeout="$1" start cid status
  start=$SECONDS
  while [ $((SECONDS - start)) -lt "$timeout" ]; do
    cid="$(compose ps -q connector 2>/dev/null | head -n1 || true)"
    if [ -n "$cid" ]; then
      status="$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$cid" 2>/dev/null || true)"
      [ "$status" = "healthy" ] && return 0
    fi
    sleep 1
  done
  return 1
}

cmd_status() {
  local healthy=0
  print_info
  printf '\n--- 容器（project=%s）---\n' "$PROJECT_NAME"
  compose ps 2>/dev/null || true
  if wait_healthy 1; then healthy=1; ok "连接器容器健康"; fi
  printf '\n--- 数据目录 ---\n'
  ls -ld "$CONNECTOR_DATA_DIR" "$CONNECTOR_DATA_DIR/secrets" "$CONNECTOR_DATA_DIR/storage" 2>/dev/null || true
  if [ "$healthy" -ne 1 ]; then
    printf '\n诊断：%s logs --lines 100\n' "$INSTALL_DIR/connector.sh" >&2
    return 1
  fi
}

cmd_up() {
  local timeout=60
  while [ $# -gt 0 ]; do
    case "$1" in
      --timeout) timeout="${2:?--timeout 需要秒数}"; shift 2 ;;
      -h|--help) print_help; exit 0 ;;
      *) die "up 未知参数: $1" ;;
    esac
  done
  log "启动连接器（project=${PROJECT_NAME}）..."
  compose up -d || die "连接器启动失败；请查看 $INSTALL_DIR/connector.sh logs"
  if ! wait_healthy "$timeout"; then
    compose logs --no-color --tail=60 connector 2>&1 | tail -n 60 >&2 || true
    die "连接器容器未在 ${timeout}s 内健康；请检查日志与 $CONNECTOR_DATA_DIR/connector.json"
  fi
  ok "连接器容器健康"
}

cmd_down() {
  local volumes=0
  while [ $# -gt 0 ]; do
    case "$1" in
      --volumes) volumes=1; shift ;;
      -h|--help) print_help; exit 0 ;;
      *) die "down 未知参数: $1" ;;
    esac
  done
  if [ "$volumes" -eq 1 ]; then
    warn "将删除连接器数据目录 ${CONNECTOR_DATA_DIR}（connector.json、PAT、TLS 私钥、原文存储）：永久丢失，不可恢复"
    compose down --remove-orphans || true
    case "$CONNECTOR_DATA_DIR" in
      "$INSTALL_DIR"/data/*|"$INSTALL_DIR"/data) ;;
      *) die "拒绝删除不在安装目录 data/ 下的路径: $CONNECTOR_DATA_DIR" ;;
    esac
    rm -rf -- "$CONNECTOR_DATA_DIR"
    ok "已停止；数据目录已删除"
  else
    compose down --remove-orphans
    ok "已停止；数据目录保留"
  fi
}

cmd_logs() {
  local lines=100 follow=0
  while [ $# -gt 0 ]; do
    case "$1" in
      --lines) lines="${2:?--lines 需要行数}"; shift 2 ;;
      -f|--follow) follow=1; shift ;;
      -h|--help) print_help; exit 0 ;;
      *) die "logs 未知参数: $1" ;;
    esac
  done
  local -a args=(logs --no-color --tail "$lines")
  [ "$follow" -eq 1 ] && args+=(-f)
  args+=(connector)
  compose "${args[@]}"
}

run_setup_container() {
  local -a args=(setup --install-dir /data --listen-port "$CONNECTOR_PORT")
  local -a docker_args=(run --rm --network host --user "$CONNECTOR_UID:$HOST_GID" -v "$CONNECTOR_DATA_DIR:/data")
  if printf '%s\n' "$@" | grep -qx -- '--non-interactive'; then :; else
    if [ ! -t 0 ] || [ ! -t 1 ]; then
      die "交互式 setup 需要 TTY；自动化请传入 --non-interactive 与所需参数（例如 --ca-fingerprint/--username/--password-file）"
    fi
    docker_args+=(-it)
  fi
  args+=("$@")
  docker "${docker_args[@]}" "$CONNECTOR_IMAGE" "${args[@]}"
}

cmd_setup() {
  log "停止连接器容器以运行 setup（保留数据目录）..."
  compose down --remove-orphans || true
  run_setup_container "$@"
  log "启动连接器容器..."
  compose up -d || die "连接器启动失败；请查看 $INSTALL_DIR/connector.sh logs"
  if ! wait_healthy 60; then
    compose logs --no-color --tail=60 connector 2>&1 | tail -n 60 >&2 || true
    die "连接器容器未在 60s 内健康；请检查日志"
  fi
  ok "连接器已重新配置并启动"
}

cmd_ingest() {
  local request="" pat_file="/data/secrets/pat.txt" host_pat="" config="/data/connector.json"
  while [ $# -gt 0 ]; do
    case "$1" in
      --request) request="${2:?--request 需要文件路径}"; shift 2 ;;
      --request=*) request="${1#--request=}"; shift ;;
      --pat-file) pat_file="${2:?--pat-file 需要路径}"; shift 2 ;;
      --pat-file=*) pat_file="${1#--pat-file=}"; shift ;;
      -h|--help) print_help; exit 0 ;;
      *) die "ingest 未知参数: $1" ;;
    esac
  done
  [ -n "$request" ] || die "ingest 需要 --request <请求 JSON 文件>"
  local -a docker_args=(run --rm -i --network host --user "$CONNECTOR_UID:$HOST_GID" -v "$CONNECTOR_DATA_DIR:/data")
  local -a args=(ingest --config "$config" --request -)
  case "$pat_file" in
    /data/*) args+=(--pat-file "$pat_file") ;;
    *)
      [ -f "$pat_file" ] || die "PAT 文件不存在: $pat_file（容器内路径请使用 /data/secrets/...）"
      host_pat="$(cd "$(dirname "$pat_file")" && pwd -P)/$(basename "$pat_file")"
      docker_args+=(-v "$host_pat:/run/feedstock-pat:ro")
      args+=(--pat-file /run/feedstock-pat)
      ;;
  esac
  if [ "$request" = "-" ]; then
    docker "${docker_args[@]}" "$CONNECTOR_IMAGE" "${args[@]}"
  else
    [ -f "$request" ] || die "接入请求文件不存在: $request"
    docker "${docker_args[@]}" "$CONNECTOR_IMAGE" "${args[@]}" <"$request"
  fi
}

print_help() {
  cat <<EOF
feedstock 连接器安装管理入口（读取 $INSTALL_DIR 下的 install.env / connector.env）

当前安装：
  版本:       $SOURCE_VERSION
  Compose:    project=$PROJECT_NAME port=$CONNECTOR_PORT（host 网络）
  数据目录:   $CONNECTOR_DATA_DIR
  技能目录:   $INSTALL_DIR/skills
  镜像:       $CONNECTOR_IMAGE

用法:
  ./connector.sh <命令> [选项]

命令:
  status                         显示安装信息、容器状态与数据目录
  info                           显示安装信息
  up                             启动/重启连接器容器并等待健康
  down [--volumes]               停止并移除容器；--volumes 同时删除数据目录（永久丢失）
  logs [--lines <n>] [-f]        查看连接器日志
  setup [setup 参数...]          停服后运行 setup（如证书续期/重新配置），完成后重启
  ingest --request <文件> [--pat-file <路径>]   通过运行中的连接器提交本机接入
  help, --help                   显示本帮助

说明:
  - 升级：解压新发布包，对原安装目录重跑 install-connector.sh；data/ 保留，skills/ 随包更新。
  - 连接器容器使用 host 网络，直接监听宿主端口 $CONNECTOR_PORT。
  - 完整文档：$APP_DIR/docs/connector-setup.md、$APP_DIR/docs/connector.md
EOF
}

cmd="${1:-help}"
if [ $# -gt 0 ]; then shift; fi
case "$cmd" in
  help|-h|--help) print_help ;;
  info) print_info ;;
  status) cmd_status "$@" ;;
  up) cmd_up "$@" ;;
  down) cmd_down "$@" ;;
  logs) cmd_logs "$@" ;;
  setup) cmd_setup "$@" ;;
  ingest) cmd_ingest "$@" ;;
  *) echo "未知命令: $cmd" >&2; print_help >&2; exit 2 ;;
esac
CONNECTOR_SH_EOF
  chmod 0755 "$TARGET/connector.sh"
}
write_connector_script

# ---------------------------------------------------------------------------
# setup（首次/重新配置）与启动
# ---------------------------------------------------------------------------
compose() {
  ensure_docker_config
  env -u COMPOSE_PROJECT_NAME -u COMPOSE_FILE -u COMPOSE_PROFILES -u COMPOSE_ENV_FILES \
    -u CONNECTOR_IMAGE -u CONNECTOR_PORT -u CONNECTOR_DATA_DIR -u CONNECTOR_UID -u HOST_GID \
    docker compose -p "$EFFECTIVE_PROJECT" --env-file "$CONNECTOR_ENV" -f "$APP_DIR/docker/connector-compose.yaml" "$@"
}

wait_healthy() {
  local timeout="$1" start cid status
  start=$SECONDS
  while [ $((SECONDS - start)) -lt "$timeout" ]; do
    cid="$(compose ps -q connector 2>/dev/null | head -n1 || true)"
    if [ -n "$cid" ]; then
      status="$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$cid" 2>/dev/null || true)"
      [ "$status" = "healthy" ] && return 0
    fi
    sleep 1
  done
  return 1
}

NEED_SETUP=0
if [ "$HAD_EXISTING" -eq 0 ] || [ "$RECONFIGURE" -eq 1 ]; then
  NEED_SETUP=1
elif [ ! -f "$DATA_DIR/connector.json" ]; then
  warn "已存在安装但缺少 $DATA_DIR/connector.json；将重新运行 setup"
  NEED_SETUP=1
fi

run_setup() {
  local -a args=(setup --install-dir /data --listen-port "$EFFECTIVE_PORT")
  # 交互模式让 setup 询问对外取数地址；非交互模式提供 loopback 默认值，跨设备时显式传 --public-fetch-url。
  if [ "$NON_INTERACTIVE" -eq 1 ] && ! has_setup_arg '--public-fetch-url'; then
    args+=(--public-fetch-url "https://localhost:${EFFECTIVE_PORT}/v1/files/content")
  fi
  if [ "$NON_INTERACTIVE" -eq 1 ] && ! has_setup_arg '--non-interactive'; then
    args+=(--non-interactive)
  fi
  local -a docker_args=(run --rm --network host --user "$CONNECTOR_UID:$HOST_GID" -v "$DATA_DIR:/data")
  if [ "$NON_INTERACTIVE" -eq 0 ]; then
    if [ ! -t 0 ] || [ ! -t 1 ]; then
      die "交互式 setup 需要 TTY；自动化请加 --non-interactive，并通过 -- 传 setup 参数（如 --ca-fingerprint、--username、--password-file）"
    fi
    docker_args+=(-it)
  fi
  args+=("${SETUP_ARGS[@]}")
  docker "${docker_args[@]}" "$CONNECTOR_IMAGE" "${args[@]}"
}

if [ "$NEED_SETUP" -eq 1 ]; then
  if [ "$HAD_EXISTING" -eq 1 ]; then
    log "停止现有连接器容器以运行 setup（数据目录保留）..."
    compose down --remove-orphans || true
  fi
  log "运行连接器 setup（数据目录 ${DATA_DIR}）..."
  run_setup || die "连接器 setup 失败；未写入的连接器配置不会产生服务变更"
fi

log "启动连接器容器（project=${EFFECTIVE_PROJECT} port=${EFFECTIVE_PORT}）..."
compose up -d || die "连接器启动失败；请查看 $TARGET/connector.sh logs"
if ! wait_healthy 60; then
  compose logs --no-color --tail=60 connector 2>&1 | tail -n 60 >&2 || true
  die "连接器容器未在 60s 内健康；请检查日志与 $DATA_DIR/connector.json"
fi
ok "连接器容器健康"

# ---------------------------------------------------------------------------
# 安装信息
# ---------------------------------------------------------------------------
cat >"$TARGET/install-info.txt" <<EOF
feedstock 连接器部署信息（非秘密；由 install-connector.sh 生成）
===============================================================
安装目录:       $TARGET
版本:           $SOURCE_VERSION
Compose:        project=$EFFECTIVE_PROJECT port=$EFFECTIVE_PORT（host 网络）
镜像:           $CONNECTOR_IMAGE
数据目录:       $DATA_DIR（挂载到容器 /data；升级保留）
配置:           $DATA_DIR/connector.json（容器内 /data/connector.json）
秘密目录:       $DATA_DIR/secrets/（容器内 /data/secrets/）
原文存储:       $DATA_DIR/storage/（容器内 /data/storage/）
管理入口:       $TARGET/connector.sh（status|up|down|logs|info|setup|ingest|--help）
技能目录:       $SKILLS_DIR（feedstock-data-governance、feedstock-retrieval；升级随包更新）
文档:           $APP_DIR/docs/connector-setup.md
注意:           首次安装/重新配置使用 setup；升级重跑本脚本保留数据目录与连接器身份。
EOF
chmod 0644 "$TARGET/install-info.txt"

printf '\nfeedstock 连接器安装完成：\n' >&2
printf '  安装目录   %s\n' "$TARGET"
printf '  数据目录   %s\n' "$DATA_DIR"
printf '  版本       %s\n' "$SOURCE_VERSION"
printf '  Compose    project=%s port=%s（host 网络）\n' "$EFFECTIVE_PROJECT" "$EFFECTIVE_PORT"
printf '  镜像       %s\n' "$CONNECTOR_IMAGE"
printf '  技能目录   %s（可把外部 agent 技能目录中的同名子目录链接到该目录）\n' "$SKILLS_DIR"
printf '  管理命令   %s/connector.sh status | up | down [--volumes] | logs | info | setup | ingest | help\n' "$TARGET"
printf '  下一步     校验中心连接器 online；用 connector.sh ingest 提交接入请求\n' >&2

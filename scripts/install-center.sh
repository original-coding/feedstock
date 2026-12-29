#!/usr/bin/env bash
# 安装/升级 feedstock 中心（Linux，Docker Compose）。
#
# 行为概要：
#   - 仅支持 Linux；检查 Docker/Compose、openssl、curl 等依赖。
#   - 交互式提问（中文；秘密不回显），也支持全套非交互参数/环境变量（供自动化）。
#   - 从当前仓库的已提交快照或发布包复制安装/运行文件到 <安装目录>/app；离线镜像包只复制运行文件，不打包/复制 tmp、构建产物与秘密。
#   - 生成部署独占 CA（自签模式）或使用组织 CA；用 scripts/gen-certs.sh 签发含访问主机的中心证书。
#   - 生成独立 center.env（0600，随机 JWT/DB 密钥）、Compose 项目/网络/端口与安装目录下 data/ 数据目录；不灌演示数据、不调用 E2E。
#   - 启用连接器证书签发时叠加 docker/compose.connector-ca.yaml 并把 CA 私钥只读挂载进中心；
#     不启用时使用仅提供部署 CA 证书的最小覆盖，使 GET /api/v1/ca 可用且不挂载 CA 私钥。
#   - 启动 db/embedding/center，等待健康检查并校验 /api/v1/ca、CA 指纹、容器内 CA 材料与初始密码文件。
#   - 重复运行用于升级/重建镜像/重启：保留数据目录、部署 CA、随机密钥与初始密码文件。
#
# 完整说明：docs/center-install.md
# 安装后在 <安装目录>/center.sh 提供 status|up|down|logs|info|ca|read-password 管理入口。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}" 2>/dev/null || printf '%s' "${BASH_SOURCE[0]}")")" && pwd -P)"
if [ -f "$SCRIPT_DIR/RELEASE-INFO" ]; then
  SOURCE_ROOT="$SCRIPT_DIR"
else
  SOURCE_ROOT="$(cd "$SCRIPT_DIR/.." && pwd -P)"
fi

# ---------------------------------------------------------------------------
# 输出与错误
# ---------------------------------------------------------------------------
log()  { printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*" >&2; }
ok()   { printf '  ok  %s\n' "$*" >&2; }
warn() { printf '  WARN %s\n' "$*" >&2; }
die()  { printf 'ERROR: %s\n' "$*" >&2; exit 1; }

usage() {
  awk 'NR == 1 { next } /^# ?/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

# 写入 env/状态文件的转义（Docker Compose env-file 与自身解析器共用）：
# 安全值直接写；其余用双引号并转义 \、"、$（Compose 对双引号值做变量插值，$ 写成 $$）。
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

env_is_set() {
  [ "${!1+x}" = "x" ]
}

trim() {
  local s="${1-}"
  s="${s#"${s%%[![:space:]]*}"}"
  s="${s%"${s##*[![:space:]]}"}"
  printf '%s' "$s"
}

# ---------------------------------------------------------------------------
# IP / 主机名工具（与 scripts/gen-certs.sh 的校验/规范化保持一致）
# ---------------------------------------------------------------------------
is_valid_ipv4() {
  local s="${1:-}" o
  [[ "$s" =~ ^([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})$ ]] || return 1
  for o in "${BASH_REMATCH[@]:1}"; do
    if [ "${#o}" -gt 1 ] && [ "${o:0:1}" = "0" ]; then return 1; fi
    (( 10#$o <= 255 )) || return 1
  done
  return 0
}

expand_ipv6() {
  local s="${1,,}"
  [ -n "$s" ] || return 1
  [[ "$s" =~ ^[0-9a-f:.]+$ ]] || return 1
  local last="${s##*:}"
  if [[ "$last" == *.* ]]; then
    is_valid_ipv4 "$last" || return 1
    local a b c d hi lo
    IFS=. read -r a b c d <<<"$last"
    printf -v hi '%x' $((10#$a * 256 + 10#$b))
    printf -v lo '%x' $((10#$c * 256 + 10#$d))
    s="${s%:*}:$hi:$lo"
  fi
  local left right has_dc=0
  if [[ "$s" == *::* ]]; then
    has_dc=1
    left="${s%%::*}"
    right="${s#*::}"
    [[ "$right" == *::* ]] && return 1
  else
    left="$s"
    right=""
  fi
  if [ "$has_dc" -eq 0 ]; then
    [[ "$left" == :* || "$left" == *: ]] && return 1
  else
    [[ "$left" == :* || "$right" == *: ]] && return 1
  fi
  local -a lg=() rg=()
  if [ -n "$left" ]; then IFS=':' read -r -a lg <<<"$left"; fi
  if [ -n "$right" ]; then IFS=':' read -r -a rg <<<"$right"; fi
  local g
  for g in "${lg[@]}" "${rg[@]}"; do
    [[ "$g" =~ ^[0-9a-f]{1,4}$ ]] || return 1
  done
  local total=$(( ${#lg[@]} + ${#rg[@]} ))
  local -a out=()
  if [ "$has_dc" -eq 1 ]; then
    (( total <= 7 )) || return 1
    local zeros=$((8 - total)) i
    out=("${lg[@]}")
    for ((i = 0; i < zeros; i++)); do out+=("0"); done
    out+=("${rg[@]}")
  else
    (( total == 8 )) || return 1
    out=("${lg[@]}")
  fi
  local norm joined=""
  for g in "${out[@]}"; do
    printf -v norm '%x' "$((16#$g))"
    joined+="${joined:+ }$norm"
  done
  printf '%s' "$joined"
}

canonical_ipv6() {
  local expanded
  expanded="$(expand_ipv6 "$1")" || return 1
  local -a g=()
  read -r -a g <<<"$expanded"
  if [ "${g[0]}" = 0 ] && [ "${g[1]}" = 0 ] && [ "${g[2]}" = 0 ] && [ "${g[3]}" = 0 ] && [ "${g[4]}" = 0 ] && [ "${g[5]}" = ffff ]; then
    local hi=$((16#${g[6]})) lo=$((16#${g[7]}))
    printf '%d.%d.%d.%d' $(((hi >> 8) & 255)) $((hi & 255)) $(((lo >> 8) & 255)) $((lo & 255))
    return 0
  fi
  local best_start=-1 best_len=0 cur_start=-1 cur_len=0 i
  for ((i = 0; i < 8; i++)); do
    if [ "${g[$i]}" = 0 ]; then
      if [ "$cur_start" -lt 0 ]; then cur_start=$i; cur_len=1; else cur_len=$((cur_len + 1)); fi
      if [ "$cur_len" -gt "$best_len" ]; then best_start=$cur_start; best_len=$cur_len; fi
    else
      cur_start=-1
      cur_len=0
    fi
  done
  if [ "$best_len" -lt 2 ]; then best_start=-1; best_len=0; fi
  local out="" i=0
  while [ "$i" -lt 8 ]; do
    if [ "$i" -eq "$best_start" ]; then
      out+="::"
      i=$((i + best_len))
    else
      if [ -n "$out" ] && [ "${out: -1}" != ":" ]; then out+=":"; fi
      out+="${g[$i]}"
      i=$((i + 1))
    fi
  done
  printf '%s' "$out"
}

canonical_ip() {
  local raw="$1"
  if is_valid_ipv4 "$raw"; then
    printf '%s' "$raw"
    return 0
  fi
  canonical_ipv6 "$raw"
}

is_valid_dns_name() {
  local raw="${1:-}" lower label
  [ -n "$raw" ] || return 1
  lower="${raw,,}"
  [ "${#lower}" -le 253 ] || return 1
  [[ "$lower" =~ ^[a-z0-9.-]+$ ]] || return 1
  [[ "$lower" == .* || "$lower" == *. || "$lower" == *..* ]] && return 1
  local -a labels=()
  IFS='.' read -r -a labels <<<"$lower"
  for label in "${labels[@]}"; do
    [ "${#label}" -ge 1 ] && [ "${#label}" -le 63 ] || return 1
    [[ "$label" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?$ ]] || return 1
  done
  return 0
}

host_url() {
  if [[ "$1" == *:* ]]; then printf '[%s]' "$1"; else printf '%s' "$1"; fi
}

# ---------------------------------------------------------------------------
# 证书辅助
# ---------------------------------------------------------------------------
cert_fingerprint() {
  openssl x509 -in "$1" -outform DER 2>/dev/null | sha256sum | awk '{print $1}'
}

key_matches_cert() {
  local cert="$1" key="$2" cp kp
  cp="$(openssl x509 -in "$cert" -noout -pubkey 2>/dev/null | openssl sha256 2>/dev/null || true)"
  kp="$(openssl pkey -in "$key" -pubout -passin pass: 2>/dev/null | openssl sha256 2>/dev/null || true)"
  [ -n "$cp" ] && [ "$cp" = "$kp" ]
}

private_key_readable() {
  openssl pkey -in "$1" -noout -passin pass: >/dev/null 2>&1
}

cert_subject() {
  openssl x509 -in "$1" -noout -subject 2>/dev/null || true
}

is_test_ca_cert() {
  cert_subject "$1" | grep -q 'feedstock Test CA'
}

is_deploy_ca_cert() {
  cert_subject "$1" | grep -q 'feedstock Deployment CA'
}

# 检查首张证书是 CA 证书、未过期、不是仓库固定测试 CA。
validate_ca_file() {
  local cert="$1" label="${2:-CA 证书}"
  [ -s "$cert" ] || die "$label 不存在或为空: $cert"
  openssl x509 -in "$cert" -noout >/dev/null 2>&1 || die "$label 无法解析为 X.509 PEM 证书: $cert"
  local bc
  bc="$(openssl x509 -in "$cert" -noout -ext basicConstraints 2>/dev/null || true)"
  printf '%s' "$bc" | grep -q 'CA:TRUE' || die "$label 的首张证书不是 CA 证书（需 basicConstraints CA:TRUE）: $cert"
  openssl x509 -in "$cert" -noout -checkend $((30 * 86400)) >/dev/null 2>&1 || die "$label 已过期或 30 天内到期: $cert"
  if is_test_ca_cert "$cert"; then
    die "检测到仓库固定测试 CA（CN=feedstock Test CA）；安装器不得使用测试 CA，请使用自签部署 CA 或组织 CA"
  fi
}

# 校验中心证书：私钥匹配、由 CA 签发、未即将过期、SAN 覆盖访问主机（DNS/IP）。
verify_center_pair() {
  local ca="$1" cert="$2" key="$3" label="${4:-中心 TLS 证书}"
  [ -s "$cert" ] || die "$label 不存在或为空: $cert"
  [ -s "$key" ] || die "$label 私钥不存在或为空: $key"
  openssl x509 -in "$cert" -noout >/dev/null 2>&1 || die "$label 无法解析为 X.509 PEM 证书: $cert"
  private_key_readable "$key" || die "$label 私钥无法读取或已加密（不支持口令保护）: $key"
  key_matches_cert "$cert" "$key" || die "$label 与私钥不匹配: $cert / $key"
  openssl x509 -in "$cert" -noout -checkend 86400 >/dev/null 2>&1 || die "$label 已过期或 24 小时内到期: $cert"

  # SAN 必须覆盖实际访问主机（DNS 大小写/ IPv6 规范化比较；同时用 openssl 校验链与用途）。
  local text token found=0
  text="$(openssl x509 -in "$cert" -noout -ext subjectAltName 2>/dev/null || true)"
  text="${text#*$'\n'}"
  text="${text//$'\r'/}"
  text="${text// /}"
  text="${text//$'\n'/,}"
  local -a tokens=()
  IFS=',' read -r -a tokens <<<"$text"
  for token in "${tokens[@]}"; do
    [ -n "$token" ] || continue
    if [ "$HOST_KIND" = "dns" ] && [[ "$token" == DNS:* ]]; then
      local dns="${token#DNS:}"
      dns="${dns,,}"
      if [ "$dns" = "$ACCESS_HOST" ]; then found=1; fi
    elif [ "$HOST_KIND" = "ip" ] && [[ "$token" == IPAddress:* || "$token" == IP:* ]]; then
      local raw="${token#IPAddress:}"
      raw="${raw#IP:}"
      local canon
      if canon="$(canonical_ip "$raw")" && [ "$canon" = "$ACCESS_HOST" ]; then found=1; fi
    fi
  done
  [ "$found" -eq 1 ] || die "$label 的 SAN 未包含访问主机 $ACCESS_HOST（请检查 --host 或重新签发）: $cert"

  if [ "$HOST_KIND" = "dns" ]; then
    openssl verify -CAfile "$ca" -verify_hostname "$ACCESS_HOST" "$cert" >/dev/null 2>&1 || die "$label 未通过 CA 链/主机名校验（CA: $ca）"
  else
    openssl verify -CAfile "$ca" -verify_ip "$ACCESS_HOST" "$cert" >/dev/null 2>&1 || die "$label 未通过 CA 链/IP 校验（CA: $ca）"
  fi
}

# ---------------------------------------------------------------------------
# 依赖、Docker 与网络检查
# ---------------------------------------------------------------------------
require_commands() {
  local missing=() c
  for c in "$@"; do
    command -v "$c" >/dev/null 2>&1 || missing+=("$c")
  done
  if [ "${#missing[@]}" -gt 0 ]; then
    die "缺少依赖命令: ${missing[*]}；请先安装（例如 Debian/Ubuntu: sudo apt-get install -y docker.io docker-compose-plugin openssl curl tar coreutils iproute2）"
  fi
}

ensure_docker_config() {
  if [ -n "${DOCKER_CONFIG:-}" ]; then
    mkdir -p "$DOCKER_CONFIG" 2>/dev/null || true
    return 0
  fi
  local def="${HOME:-/root}/.docker" need=0
  if [ ! -d "$def" ]; then
    mkdir -p "$def" 2>/dev/null || need=1
  fi
  if [ -d "$def" ] && { [ ! -w "$def" ] || { [ -d "$def/buildx" ] && [ ! -w "$def/buildx" ]; }; }; then
    need=1
  fi
  if [ "$need" -eq 1 ]; then
    export DOCKER_CONFIG="$TARGET/.docker-config"
    mkdir -p "$DOCKER_CONFIG" 2>/dev/null || die "无法创建可写的 Docker 配置目录: $DOCKER_CONFIG"
  fi
}

port_in_use() {
  local port="$1" hex
  hex="$(printf '%04X' "$port")"
  if command -v ss >/dev/null 2>&1; then
    if ss -ltn 2>/dev/null | awk 'NR > 1 { print $4 }' | grep -qE "[:.]${port}$"; then
      return 0
    fi
    return 1
  fi
  awk -v p="$hex" 'NR > 1 && $4 == "0A" { split($2, a, ":"); if (toupper(a[2]) == p) found=1 } END { exit !found }' /proc/net/tcp /proc/net/tcp6 2>/dev/null
}

port_owned_by_project() {
  local port="$1" cid
  for cid in $(docker ps -q --filter "label=com.docker.compose.project=${EFFECTIVE_PROJECT}" --filter "label=com.docker.compose.service=center" 2>/dev/null || true); do
    if docker port "$cid" 8443/tcp 2>/dev/null | grep -qE "[:.]${port}$"; then
      return 0
    fi
  done
  return 1
}

# ---------------------------------------------------------------------------
# 参数解析（CLI > 环境变量 > 已有安装 > 默认值）
# ---------------------------------------------------------------------------
DEFAULT_INSTALL_DIR="${HOME:-/root}/.local/share/feedstock-center"
DEFAULT_PROJECT="feedstock-center"
DEFAULT_PORT="9043"
DEFAULT_HOST="localhost"
DEFAULT_CENTER_EXTRA_SAN_DOMAIN="center.feedstock.internal"
DEFAULT_CONNECTOR_ALLOWED_DOMAIN="feedstock-connector.internal"
DEFAULT_ADMIN_USER="admin"
DEFAULT_CERT_TTL="720h"
DEFAULT_MAX_SANS="8"
DEFAULT_HEALTH_TIMEOUT="300"

NON_INTERACTIVE=0
SET_INSTALL_DIR=0; CLI_INSTALL_DIR=""
SET_HOST=0; CLI_HOST=""
SET_PORT=0; CLI_PORT=""
SET_PROJECT=0; CLI_PROJECT=""
SET_NETWORK=0; CLI_NETWORK=""
SET_ADMIN_USER=0; CLI_ADMIN_USER=""
SET_ADMIN_PASSWORD=0; CLI_ADMIN_PASSWORD=""
SET_ADMIN_PASSWORD_FILE=0; CLI_ADMIN_PASSWORD_FILE=""
SET_TLS_MODE=0; CLI_TLS_MODE=""
SET_CA_CERT=0; CLI_CA_CERT=""
SET_CA_KEY=0; CLI_CA_KEY=""
SET_TLS_CERT=0; CLI_TLS_CERT=""
SET_TLS_KEY=0; CLI_TLS_KEY=""
SET_EXTRA_SAN_IPS=0; CLI_EXTRA_SAN_IPS=""
SET_ISSUANCE=0; CLI_ISSUANCE=""
SET_ALLOWED_DOMAINS=0; CLI_ALLOWED_DOMAINS=""
SET_ALLOWED_CIDRS=0; CLI_ALLOWED_CIDRS=""
SET_CERT_TTL=0; CLI_CERT_TTL=""
SET_MAX_SANS=0; CLI_MAX_SANS=""
SET_TRUST_CA=0; CLI_TRUST_CA=""
SET_NO_BUILD=0; CLI_NO_BUILD=0
SET_FORCE_CERTS=0; CLI_FORCE_CERTS=0
SET_HEALTH_TIMEOUT=0; CLI_HEALTH_TIMEOUT=""

usage_full() {
  cat <<'EOF'
用法:
  bash install-center.sh [选项]

说明:
  - 仅支持 Linux；交互式安装/升级 feedstock 中心（Docker Compose）。
  - 从当前仓库的已提交快照或发布包安装到 <安装目录>/app；不打包 tmp、构建产物与秘密。
  - 自签部署 CA 模式默认生成部署独占 CA 与中心证书；组织 CA 模式可使用组织 CA/预签中心证书。
  - 不默认使用仓库固定测试 CA，不灌演示数据，不调用 E2E；重复运行保留数据目录、CA 与密钥。

主要选项:
  --install-dir <目录>          安装目录（默认 $HOME/.local/share/feedstock-center）
  --host <DNS/IP>               访问主机（用于中心证书 SAN 与 WEB_ORIGIN；默认 localhost）
  --port <端口>                 HTTPS 端口（默认 9043；避免开发 8443 与人工验收 8543）
  --project-name <名称>         Compose 项目名（默认 feedstock-center；禁止 feedstock/feedstock-demo）
  --network <名称>              Compose 网络名（默认与项目名相同）
  --admin-user <用户名>         管理员用户名（默认 admin；允许 A-Za-z0-9_.-，1..64 位）
  --admin-password <密码>       管理员初始密码（默认留空 = 首次启动由中心随机生成并写入密码文件）
  --admin-password-file <文件>  从文件读取初始密码（取首行并去掉末尾换行；与 --admin-password 二选一）
  --tls-mode <模式>             self-signed（默认，生成部署独占 CA）或 org-ca（使用组织 CA/预签证书）
  --ca-cert <PEM>               组织 CA 证书/信任链（org-ca 首次安装必填；签发 CA 在首张）
  --ca-key <PEM>                组织 CA 私钥（org-ca 可选；用于签发中心证书和/或启用连接器证书签发）
  --tls-cert <PEM>              预签发的中心 TLS 证书（org-ca 无 CA 私钥或由组织单独签发时使用）
  --tls-key <PEM>               预签发的中心 TLS 私钥（须与 --tls-cert 同时提供）
  --extra-san-ips <列表>        中心自身证书的额外固定 IP SAN（逗号分隔；例如 10.10.0.5,10.10.0.6；仅自签中心证书时生效）
  --issuance <auto|on|off>      是否启用连接器证书签发（默认 auto：self-signed 开启；org-ca 关闭）
  --allowed-domains <列表>      允许签发连接器证书的部署域名后缀（逗号分隔；默认：访问主机为 DNS 且非 loopback 时含该主机，并始终含 feedstock-connector.internal）
  --allowed-cidrs <列表>        允许签发的连接器网段 CIDR（逗号分隔；默认空；禁止 0.0.0.0/0、::/0）
  --cert-ttl <时长>             连接器证书有效期（默认 720h；1h..8760h）
  --max-sans <1..8>             单次签发最大 SAN 数（默认 8）
  --trust-system-ca             显式将部署 CA 安装到 Linux 系统信任（不再询问确认；非交互需 root 或 sudo -n）
  --no-trust-system-ca          不安装系统信任（显式跳过检查与安装）
  默认系统信任行为: 先检查部署 CA 是否已受系统信任（已信任不提示不安装）；未信任时交互确认（默认是），
  非交互模式尝试安装（仅 root 或 sudo -n，不等待密码）；拒绝/失败/无权限时警告并给出
  手工命令，继续完成安装，不误报已安装。支持 Debian/Ubuntu、RHEL/Fedora、SUSE、Arch、Alpine。
  --no-build                    不构建/重建镜像；源码包复用对应版本标签的已有镜像（离线镜像包固定加载包内镜像）
  --force-certs                 强制重签中心证书（CA 不变；用于精确收缩旧 SAN）
  --health-timeout <秒>         健康检查等待时间（默认 300；1..3600）
  --non-interactive             非交互模式：不提示，使用参数/环境变量/已有安装值/默认值
  -h, --help                    显示本帮助

环境变量（未给命令行参数时生效；命令行优先于环境变量）:
  CENTER_INSTALL_NON_INTERACTIVE=1       等价于 --non-interactive
  CENTER_INSTALL_DIR                      安装目录
  CENTER_INSTALL_HOST                     访问主机
  CENTER_INSTALL_PORT                     HTTPS 端口
  CENTER_INSTALL_PROJECT                  Compose 项目名
  CENTER_INSTALL_NETWORK                  Compose 网络名
  CENTER_INSTALL_ADMIN_USER               管理员用户名
  CENTER_INSTALL_ADMIN_PASSWORD           管理员初始密码
  CENTER_INSTALL_ADMIN_PASSWORD_FILE      管理员初始密码文件
  CENTER_INSTALL_TLS_MODE                 self-signed | org-ca
  CENTER_INSTALL_CA_CERT                  组织 CA 证书/信任链路径
  CENTER_INSTALL_CA_KEY                   组织 CA 私钥路径
  CENTER_INSTALL_TLS_CERT                 预签发中心 TLS 证书路径
  CENTER_INSTALL_TLS_KEY                  预签发中心 TLS 私钥路径
  CENTER_EXTRA_SAN_IPS                    中心自身证书的额外固定 IP SAN（逗号分隔）
  CENTER_INSTALL_ISSUANCE                 auto | on | off
  CENTER_INSTALL_ALLOWED_DOMAINS          允许签发的部署域名后缀（空串表示显式留空）
  CENTER_INSTALL_ALLOWED_CIDRS            允许签发的网段 CIDR（空串表示显式留空）
  CENTER_INSTALL_CERT_TTL                 连接器证书有效期（默认 720h）
  CENTER_INSTALL_MAX_SANS                 最大 SAN 数（默认 8）
  CENTER_INSTALL_TRUST_CA=1|0             是否安装系统信任（1 显式安装；0 显式跳过；未设置=默认自动检查/尝试）
  CENTER_INSTALL_FORCE_CERTS=1|0          是否强制重签中心证书
  CENTER_INSTALL_HEALTH_TIMEOUT           健康检查等待秒数（默认 300）

非交互示例:
  bash install-center.sh --non-interactive \
    --install-dir $HOME/.local/share/feedstock-center --host center.example.internal --port 9043 \
    --project-name feedstock-center --admin-user admin \
    --tls-mode self-signed --issuance on \
    --allowed-domains center.example.internal --allowed-cidrs 192.168.1.0/24 \
    --trust-system-ca --no-build

安装后:
  <安装目录>/center.sh --help
  <安装目录>/center.sh status | up | down [--volumes] | logs | info | ca | read-password

详细说明与证书/信任/升级/清理步骤见 docs/center-install.md。
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    -h|--help) usage_full; exit 0 ;;
    --non-interactive) NON_INTERACTIVE=1; shift ;;
    --install-dir) [ $# -ge 2 ] || die "--install-dir 需要目录"; CLI_INSTALL_DIR="$2"; SET_INSTALL_DIR=1; shift 2 ;;
    --host) [ $# -ge 2 ] || die "--host 需要 DNS 或 IP"; CLI_HOST="$2"; SET_HOST=1; shift 2 ;;
    --port) CLI_PORT="${2:?--port 需要端口}"; SET_PORT=1; shift 2 ;;
    --project-name) [ $# -ge 2 ] || die "--project-name 需要名称"; CLI_PROJECT="$2"; SET_PROJECT=1; shift 2 ;;
    --network) [ $# -ge 2 ] || die "--network 需要名称"; CLI_NETWORK="$2"; SET_NETWORK=1; shift 2 ;;
    --admin-user) [ $# -ge 2 ] || die "--admin-user 需要用户名"; CLI_ADMIN_USER="$2"; SET_ADMIN_USER=1; shift 2 ;;
    --admin-password) CLI_ADMIN_PASSWORD="${2:?--admin-password 需要密码}"; SET_ADMIN_PASSWORD=1; shift 2 ;;
    --admin-password-file) CLI_ADMIN_PASSWORD_FILE="${2:?--admin-password-file 需要文件}"; SET_ADMIN_PASSWORD_FILE=1; shift 2 ;;
    --tls-mode) CLI_TLS_MODE="${2:?--tls-mode 需要 self-signed 或 org-ca}"; SET_TLS_MODE=1; shift 2 ;;
    --ca-cert) CLI_CA_CERT="${2:?--ca-cert 需要证书文件}"; SET_CA_CERT=1; shift 2 ;;
    --ca-key) CLI_CA_KEY="${2:?--ca-key 需要私钥文件}"; SET_CA_KEY=1; shift 2 ;;
    --tls-cert) CLI_TLS_CERT="${2:?--tls-cert 需要证书文件}"; SET_TLS_CERT=1; shift 2 ;;
    --tls-key) CLI_TLS_KEY="${2:?--tls-key 需要私钥文件}"; SET_TLS_KEY=1; shift 2 ;;
    --extra-san-ips) CLI_EXTRA_SAN_IPS="${2-}"; SET_EXTRA_SAN_IPS=1; shift 2 ;;
    --issuance) CLI_ISSUANCE="${2:?--issuance 需要 auto、on 或 off}"; SET_ISSUANCE=1; shift 2 ;;
    --allowed-domains) CLI_ALLOWED_DOMAINS="${2-}"; SET_ALLOWED_DOMAINS=1; shift 2 ;;
    --allowed-cidrs) CLI_ALLOWED_CIDRS="${2-}"; SET_ALLOWED_CIDRS=1; shift 2 ;;
    --cert-ttl) CLI_CERT_TTL="${2:?--cert-ttl 需要时长}"; SET_CERT_TTL=1; shift 2 ;;
    --max-sans) CLI_MAX_SANS="${2:?--max-sans 需要 1..8}"; SET_MAX_SANS=1; shift 2 ;;
    --trust-system-ca) CLI_TRUST_CA=1; SET_TRUST_CA=1; shift ;;
    --no-trust-system-ca) CLI_TRUST_CA=0; SET_TRUST_CA=1; shift ;;
    --no-build) CLI_NO_BUILD=1; SET_NO_BUILD=1; shift ;;
    --force-certs) CLI_FORCE_CERTS=1; SET_FORCE_CERTS=1; shift ;;
    --health-timeout) CLI_HEALTH_TIMEOUT="${2:?--health-timeout 需要秒数}"; SET_HEALTH_TIMEOUT=1; shift 2 ;;
    -*) die "未知参数: $1（运行 --help 查看用法）" ;;
    *) die "未知位置参数: $1（运行 --help 查看用法）" ;;
  esac
done

if [ "${CENTER_INSTALL_NON_INTERACTIVE:-}" = "1" ] || [ "${CENTER_INSTALL_NON_INTERACTIVE:-}" = "true" ]; then
  NON_INTERACTIVE=1
fi
if [ "$NON_INTERACTIVE" -eq 0 ] && [ ! -t 0 ]; then
  die "交互模式需要终端（stdin 不是 TTY）；自动化请加 --non-interactive（或设置 CENTER_INSTALL_NON_INTERACTIVE=1），详见 --help"
fi

# ---------------------------------------------------------------------------
# 环境与源码模式（本节只读检查，不创建安装目录）
# ---------------------------------------------------------------------------
case "$(uname -s)" in
  Linux) ;;
  *) die "仅支持 Linux（当前系统: $(uname -s)）；本安装器不适用于 macOS/Windows" ;;
esac

require_commands docker openssl curl tar sha256sum stat chgrp realpath awk sed grep install find cmp
docker compose version >/dev/null 2>&1 || die "缺少 Docker Compose 插件（docker compose）；请安装 docker-compose-plugin"

if [ -f "$SOURCE_ROOT/RELEASE-INFO" ]; then
  SOURCE_MODE="package"
  SOURCE_APP_VERSION="$(env_file_get "$SOURCE_ROOT/RELEASE-INFO" version)"
  SOURCE_RELEASE_VERSION="$(env_file_get "$SOURCE_ROOT/RELEASE-INFO" release_version)"
  SOURCE_COMMIT="$(env_file_get "$SOURCE_ROOT/RELEASE-INFO" commit)"
  SOURCE_APP_VERSION="${SOURCE_APP_VERSION:-local}"
  SOURCE_COMMIT="${SOURCE_COMMIT:-unknown}"
elif git -C "$SOURCE_ROOT" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  SOURCE_MODE="git"
  SOURCE_COMMIT="$(git -C "$SOURCE_ROOT" rev-parse --verify HEAD 2>/dev/null || true)"
  [ -n "$SOURCE_COMMIT" ] || die "无法解析 git HEAD；请在 feedstock 仓库或发布包内运行安装器"
  SOURCE_APP_VERSION="$(tr -d '\r\n' < "$SOURCE_ROOT/src/cmd/center/VERSION" 2>/dev/null || true)"
  [ -n "$SOURCE_APP_VERSION" ] || die "无法读取中心应用版本：$SOURCE_ROOT/src/cmd/center/VERSION"
  SOURCE_RELEASE_VERSION="${SOURCE_APP_VERSION}-${SOURCE_COMMIT:0:9}"
else
  die "无法识别源码来源：请从 feedstock git 仓库、源码发布包或离线镜像发布包内运行安装器"
fi
if [ -z "$SOURCE_RELEASE_VERSION" ]; then
  if [[ "$SOURCE_COMMIT" =~ ^[0-9a-f]{7,40}$ ]]; then
    SOURCE_RELEASE_VERSION="${SOURCE_APP_VERSION}-${SOURCE_COMMIT:0:9}"
  else
    SOURCE_RELEASE_VERSION="$SOURCE_APP_VERSION"
  fi
fi
SOURCE_VERSION="$SOURCE_RELEASE_VERSION"

case "$SOURCE_VERSION" in
  *[!A-Za-z0-9_.-]*) die "源码版本号包含不适合 Docker 镜像标签的字符: $SOURCE_VERSION" ;;
esac

# 离线安装包：images/manifest.env 存在时，默认直接 docker load 包内镜像，不访问构建网络。
OFFLINE_IMAGES=0
OFFLINE_IMAGE_ARCH=""
OFFLINE_CENTER_IMAGE=""
OFFLINE_EMBEDDING_IMAGE=""
OFFLINE_DB_IMAGE=""
OFFLINE_CENTER_FILE=""
OFFLINE_EMBEDDING_FILE=""
OFFLINE_DB_FILE=""
if [ -f "$SOURCE_ROOT/images/manifest.env" ]; then
  OFFLINE_IMAGES=1
  OFFLINE_IMAGE_ARCH="$(env_file_get "$SOURCE_ROOT/images/manifest.env" IMAGE_ARCH)"
  OFFLINE_CENTER_IMAGE="$(env_file_get "$SOURCE_ROOT/images/manifest.env" IMAGE_CENTER_NAME)"
  OFFLINE_EMBEDDING_IMAGE="$(env_file_get "$SOURCE_ROOT/images/manifest.env" IMAGE_EMBEDDING_NAME)"
  OFFLINE_DB_IMAGE="$(env_file_get "$SOURCE_ROOT/images/manifest.env" IMAGE_DB_NAME)"
  OFFLINE_CENTER_FILE="$(env_file_get "$SOURCE_ROOT/images/manifest.env" IMAGE_CENTER_FILE)"
  OFFLINE_EMBEDDING_FILE="$(env_file_get "$SOURCE_ROOT/images/manifest.env" IMAGE_EMBEDDING_FILE)"
  OFFLINE_DB_FILE="$(env_file_get "$SOURCE_ROOT/images/manifest.env" IMAGE_DB_FILE)"
  for pair in "IMAGE_ARCH:$OFFLINE_IMAGE_ARCH" "IMAGE_CENTER_NAME:$OFFLINE_CENTER_IMAGE" "IMAGE_EMBEDDING_NAME:$OFFLINE_EMBEDDING_IMAGE" "IMAGE_DB_NAME:$OFFLINE_DB_IMAGE" "IMAGE_CENTER_FILE:$OFFLINE_CENTER_FILE" "IMAGE_EMBEDDING_FILE:$OFFLINE_EMBEDDING_FILE" "IMAGE_DB_FILE:$OFFLINE_DB_FILE"; do
    [ -n "${pair#*:}" ] || die "离线镜像清单损坏（缺少 ${pair%%:*}）: $SOURCE_ROOT/images/manifest.env"
  done
  for rel in "$OFFLINE_CENTER_FILE" "$OFFLINE_EMBEDDING_FILE" "$OFFLINE_DB_FILE"; do
    case "$rel" in
      /*|*..*) die "离线镜像清单包含不安全路径: $rel" ;;
    esac
    [ -f "$SOURCE_ROOT/$rel" ] || die "离线镜像文件缺失: $SOURCE_ROOT/$rel"
  done
  case "$(uname -m)" in
    x86_64) HOST_ARCH=amd64 ;;
    aarch64|arm64) HOST_ARCH=arm64 ;;
    *) HOST_ARCH="$(uname -m)" ;;
  esac
  [ "$OFFLINE_IMAGE_ARCH" = "linux/$HOST_ARCH" ] || die "离线镜像架构 $OFFLINE_IMAGE_ARCH 与主机 linux/$HOST_ARCH 不一致；请在目标架构上重新打包"
fi

if [ "$OFFLINE_IMAGES" = "1" ]; then
  for required in scripts/gen-certs.sh docker/compose.yaml docker/compose.host-data.yaml docker/compose.connector-ca.yaml docs/center-install.md RELEASE-INFO; do
    [ -e "$SOURCE_ROOT/$required" ] || die "离线镜像安装包不完整，缺少 $required"
  done
else
  for required in scripts/gen-certs.sh docker/compose.yaml docker/compose.host-data.yaml docker/compose.connector-ca.yaml docker/center.Dockerfile src/cmd/center web/package.json go.mod .dockerignore README.md AGENTS.md; do
    [ -e "$SOURCE_ROOT/$required" ] || die "源码不完整，缺少 $required；请从发布包或含完整提交的 git 仓库运行"
  done
fi
DEFAULT_BUILD="1"
[ "$OFFLINE_IMAGES" = "1" ] && DEFAULT_BUILD="0"

# 默认值（后续由已有安装/环境变量/命令行覆盖）。
INSTALL_DIR_RAW="${CENTER_INSTALL_DIR:-$DEFAULT_INSTALL_DIR}"
HOST_RAW="${CENTER_INSTALL_HOST:-$DEFAULT_HOST}"
PORT_RAW="${CENTER_INSTALL_PORT:-$DEFAULT_PORT}"
PROJECT_RAW="${CENTER_INSTALL_PROJECT:-$DEFAULT_PROJECT}"
NETWORK_RAW="${CENTER_INSTALL_NETWORK:-}"
ADMIN_USER_RAW="${CENTER_INSTALL_ADMIN_USER:-$DEFAULT_ADMIN_USER}"
ADMIN_PASSWORD_RAW="${CENTER_INSTALL_ADMIN_PASSWORD:-}"
ADMIN_PASSWORD_FILE_RAW="${CENTER_INSTALL_ADMIN_PASSWORD_FILE:-}"
TLS_MODE_RAW="${CENTER_INSTALL_TLS_MODE:-self-signed}"
CA_CERT_RAW="${CENTER_INSTALL_CA_CERT:-}"
CA_KEY_RAW="${CENTER_INSTALL_CA_KEY:-}"
TLS_CERT_RAW="${CENTER_INSTALL_TLS_CERT:-}"
TLS_KEY_RAW="${CENTER_INSTALL_TLS_KEY:-}"
EXTRA_SAN_IPS_RAW="${CENTER_EXTRA_SAN_IPS-}"
SET_EXTRA_SAN_IPS_ENV=0
[ "${CENTER_EXTRA_SAN_IPS+x}" = "x" ] && SET_EXTRA_SAN_IPS_ENV=1
ISSUANCE_RAW="${CENTER_INSTALL_ISSUANCE:-auto}"
ALLOWED_DOMAINS_RAW="${CENTER_INSTALL_ALLOWED_DOMAINS-}"
SET_ALLOWED_DOMAINS_ENV=0
[ "${CENTER_INSTALL_ALLOWED_DOMAINS+x}" = "x" ] && SET_ALLOWED_DOMAINS_ENV=1
ALLOWED_CIDRS_RAW="${CENTER_INSTALL_ALLOWED_CIDRS-}"
SET_ALLOWED_CIDRS_ENV=0
[ "${CENTER_INSTALL_ALLOWED_CIDRS+x}" = "x" ] && SET_ALLOWED_CIDRS_ENV=1
CERT_TTL_RAW="${CENTER_INSTALL_CERT_TTL:-$DEFAULT_CERT_TTL}"
MAX_SANS_RAW="${CENTER_INSTALL_MAX_SANS:-$DEFAULT_MAX_SANS}"
TRUST_CA_RAW="${CENTER_INSTALL_TRUST_CA:-}"
BUILD_RAW="$DEFAULT_BUILD"
FORCE_CERTS_RAW="${CENTER_INSTALL_FORCE_CERTS:-0}"
HEALTH_TIMEOUT_RAW="${CENTER_INSTALL_HEALTH_TIMEOUT:-$DEFAULT_HEALTH_TIMEOUT}"

# 命令行优先。
[ "$SET_INSTALL_DIR" -eq 1 ] && INSTALL_DIR_RAW="$CLI_INSTALL_DIR"
[ "$SET_HOST" -eq 1 ] && HOST_RAW="$CLI_HOST"
[ "$SET_PORT" -eq 1 ] && PORT_RAW="$CLI_PORT"
[ "$SET_PROJECT" -eq 1 ] && PROJECT_RAW="$CLI_PROJECT"
[ "$SET_NETWORK" -eq 1 ] && NETWORK_RAW="$CLI_NETWORK"
[ "$SET_ADMIN_USER" -eq 1 ] && ADMIN_USER_RAW="$CLI_ADMIN_USER"
[ "$SET_ADMIN_PASSWORD" -eq 1 ] && ADMIN_PASSWORD_RAW="$CLI_ADMIN_PASSWORD"
[ "$SET_ADMIN_PASSWORD_FILE" -eq 1 ] && ADMIN_PASSWORD_FILE_RAW="$CLI_ADMIN_PASSWORD_FILE"
[ "$SET_TLS_MODE" -eq 1 ] && TLS_MODE_RAW="$CLI_TLS_MODE"
[ "$SET_CA_CERT" -eq 1 ] && CA_CERT_RAW="$CLI_CA_CERT"
[ "$SET_CA_KEY" -eq 1 ] && CA_KEY_RAW="$CLI_CA_KEY"
[ "$SET_TLS_CERT" -eq 1 ] && TLS_CERT_RAW="$CLI_TLS_CERT"
[ "$SET_TLS_KEY" -eq 1 ] && TLS_KEY_RAW="$CLI_TLS_KEY"
if [ "$SET_EXTRA_SAN_IPS" -eq 1 ]; then EXTRA_SAN_IPS_RAW="$CLI_EXTRA_SAN_IPS"; SET_EXTRA_SAN_IPS_ENV=1; fi
[ "$SET_ISSUANCE" -eq 1 ] && ISSUANCE_RAW="$CLI_ISSUANCE"
if [ "$SET_ALLOWED_DOMAINS" -eq 1 ]; then ALLOWED_DOMAINS_RAW="$CLI_ALLOWED_DOMAINS"; SET_ALLOWED_DOMAINS_ENV=1; fi
if [ "$SET_ALLOWED_CIDRS" -eq 1 ]; then ALLOWED_CIDRS_RAW="$CLI_ALLOWED_CIDRS"; SET_ALLOWED_CIDRS_ENV=1; fi
[ "$SET_CERT_TTL" -eq 1 ] && CERT_TTL_RAW="$CLI_CERT_TTL"
[ "$SET_MAX_SANS" -eq 1 ] && MAX_SANS_RAW="$CLI_MAX_SANS"
[ "$SET_TRUST_CA" -eq 1 ] && TRUST_CA_RAW="$CLI_TRUST_CA"
[ "$SET_NO_BUILD" -eq 1 ] && BUILD_RAW="0"
[ "$SET_FORCE_CERTS" -eq 1 ] && FORCE_CERTS_RAW="$CLI_FORCE_CERTS"
[ "$SET_HEALTH_TIMEOUT" -eq 1 ] && HEALTH_TIMEOUT_RAW="$CLI_HEALTH_TIMEOUT"

# 路径解析（不创建目录）。
resolve_install_dir() {
  local raw="$1" parent base
  raw="$(trim "$raw")"
  [ -n "$raw" ] || die "安装目录不能为空"
  if [ -e "$raw" ]; then
    [ -d "$raw" ] || die "安装目录已存在但不是目录: $raw"
    TARGET="$(cd "$raw" && pwd -P)" || die "无法访问安装目录: $raw"
  else
    parent="$(dirname "$raw")"
    base="$(basename "$raw")"
    mkdir -p "$parent" 2>/dev/null || die "无法创建安装目录的父目录: $parent（请检查权限或改用可写路径，例如 --install-dir \$HOME/feedstock-center）"
    parent="$(cd "$parent" && pwd -P)" || die "无法访问安装目录父目录: $parent"
    TARGET="$parent/$base"
  fi
  [ "$TARGET" != "/" ] || die "安装目录不能是 /"
  APP_DIR="$TARGET/app"
}

resolve_install_dir "$INSTALL_DIR_RAW"

# 安装目录安全边界。
case "$TARGET/" in
  "$SOURCE_ROOT"/*)
    if [ "$SOURCE_MODE" = "package" ]; then
      die "安装目录不能位于发布包解压目录内: $TARGET（请解压到其他位置或改用包外目录）"
    fi
    case "$TARGET/" in
      "$SOURCE_ROOT"/tmp/*) ;;
      *) die "安装目录请位于仓库外或仓库 tmp/ 下（当前: $TARGET）" ;;
    esac
    ;;
esac
case "$SOURCE_ROOT/" in
  "$TARGET"/*)
    die "不要在安装目录 app/ 内运行安装器（当前源码: $SOURCE_ROOT）；请从仓库或新解压的发布包运行"
    ;;
esac

load_existing_state() {
  HAD_EXISTING=0
  EX_INSTALLED_AT=""
  EX_TLS_MODE=""; EX_PROJECT_NAME=""; EX_NETWORK_NAME=""; EX_CENTER_PORT=""; EX_ACCESS_HOST=""; EX_ACCESS_HOST_KIND=""
  EX_WEB_ORIGIN=""; EX_ISSUANCE=""; EX_ALLOWED_DOMAINS=""; EX_ALLOWED_CIDRS=""; EX_EXTRA_SAN_IPS=""; EX_CERT_TTL=""; EX_MAX_SANS=""
  EX_CA_FINGERPRINT=""; EX_CA_TRUST_STORE=""; EX_CA_TRUST_STATE=""; EX_SOURCE_VERSION=""
  EX_ADMIN_USERNAME=""; EX_ADMIN_PASSWORD=""; EX_JWT_SECRET=""; EX_DB_PASSWORD=""; EX_DB_IMAGE=""
  if [ -f "$TARGET/install.env" ] || [ -f "$TARGET/center.env" ]; then
    if [ ! -f "$TARGET/install.env" ] || [ ! -f "$TARGET/center.env" ]; then
      die "检测到不完整安装（缺少 install.env 或 center.env）: $TARGET；请修复文件或改用新目录"
    fi
    HAD_EXISTING=1
    local fmt
    fmt="$(env_file_get "$TARGET/install.env" INSTALL_FORMAT)"
    [ "$fmt" = "1" ] || die "安装状态格式不支持或损坏（INSTALL_FORMAT=${fmt:-空}）: $TARGET/install.env"
    EX_PROJECT_NAME="$(env_file_get "$TARGET/install.env" PROJECT_NAME)"
    EX_NETWORK_NAME="$(env_file_get "$TARGET/install.env" COMPOSE_NETWORK)"
    EX_CENTER_PORT="$(env_file_get "$TARGET/install.env" CENTER_PORT)"
    EX_ACCESS_HOST="$(env_file_get "$TARGET/install.env" ACCESS_HOST)"
    EX_ACCESS_HOST_KIND="$(env_file_get "$TARGET/install.env" ACCESS_HOST_KIND)"
    EX_WEB_ORIGIN="$(env_file_get "$TARGET/install.env" WEB_ORIGIN)"
    EX_TLS_MODE="$(env_file_get "$TARGET/install.env" TLS_MODE)"
    EX_ISSUANCE="$(env_file_get "$TARGET/install.env" ISSUANCE_ENABLED)"
    EX_ALLOWED_DOMAINS="$(env_file_get "$TARGET/install.env" ALLOWED_DOMAINS)"
    EX_ALLOWED_CIDRS="$(env_file_get "$TARGET/install.env" ALLOWED_CIDRS)"
    EX_EXTRA_SAN_IPS="$(env_file_get "$TARGET/install.env" CENTER_EXTRA_SAN_IPS)"
    EX_CERT_TTL="$(env_file_get "$TARGET/install.env" CONNECTOR_CERT_TTL)"
    EX_MAX_SANS="$(env_file_get "$TARGET/install.env" CONNECTOR_CERT_MAX_SANS)"
    EX_CA_FINGERPRINT="$(env_file_get "$TARGET/install.env" CA_FINGERPRINT)"
    EX_CA_TRUST_STORE="$(env_file_get "$TARGET/install.env" CA_TRUST_STORE)"
    EX_CA_TRUST_STATE="$(env_file_get "$TARGET/install.env" CA_TRUST_STATE)"
    EX_INSTALLED_AT="$(env_file_get "$TARGET/install.env" INSTALLED_AT)"
    EX_SOURCE_VERSION="$(env_file_get "$TARGET/install.env" SOURCE_VERSION)"
    EX_ADMIN_USERNAME="$(env_file_get "$TARGET/center.env" ADMIN_USERNAME)"
    EX_ADMIN_PASSWORD="$(env_file_get "$TARGET/center.env" ADMIN_INITIAL_PASSWORD)"
    EX_JWT_SECRET="$(env_file_get "$TARGET/center.env" JWT_SECRET)"
    EX_DB_PASSWORD="$(env_file_get "$TARGET/center.env" POSTGRES_PASSWORD)"
    EX_DB_IMAGE="$(env_file_get "$TARGET/center.env" DB_IMAGE)"
  fi
  if [ -d "$TARGET" ] && [ "$HAD_EXISTING" -eq 0 ]; then
    local entry
    for entry in "$TARGET"/* "$TARGET"/.[!.]* "$TARGET"/..?*; do
      [ -e "$entry" ] || continue
      case "$(basename "$entry")" in
        # 仅允许空目录或本安装器失败重试可能留下的已知条目；其它文件一律拒绝，避免误覆盖用户目录。
        app|.docker-config|.tmp-install.*|.app.new.*|.app.old.*) ;;
        *) die "目标目录非空且不是已有安装: $TARGET（发现 $(basename "$entry")）；请改用一个空目录，或先清理/移走现有文件" ;;
      esac
    done
  fi
}

# 先按安装目录加载已有状态；交互模式之后若更改安装目录会重新加载。
load_existing_state

# 交互式第一阶段：安装目录。
if [ "$NON_INTERACTIVE" -eq 0 ]; then
  printf 'feedstock 中心安装器（Linux / Docker Compose）\n' >&2
  printf '安装目录 [%s]: ' "$TARGET" >&2
  IFS= read -r ans || die "读取输入失败"
  [ -n "$ans" ] || ans="$TARGET"
  if [ "$ans" != "$TARGET" ]; then
    resolve_install_dir "$ans"
    load_existing_state
  fi
fi

# 已有安装的有效默认值。
if [ "$HAD_EXISTING" -eq 1 ]; then
  EX_PROJECT_NAME="${EX_PROJECT_NAME:-$DEFAULT_PROJECT}"
  EX_NETWORK_NAME="${EX_NETWORK_NAME:-$EX_PROJECT_NAME}"
else
  EX_PROJECT_NAME=""
  EX_NETWORK_NAME=""
fi

EFFECTIVE_PROJECT="${HAD_EXISTING:+$EX_PROJECT_NAME}"
EFFECTIVE_PROJECT="${EFFECTIVE_PROJECT:-$DEFAULT_PROJECT}"
EFFECTIVE_NETWORK="${HAD_EXISTING:+$EX_NETWORK_NAME}"
EFFECTIVE_NETWORK="${EFFECTIVE_NETWORK:-}"
EFFECTIVE_PORT="${HAD_EXISTING:+$EX_CENTER_PORT}"
EFFECTIVE_PORT="${EFFECTIVE_PORT:-$DEFAULT_PORT}"
EFFECTIVE_HOST="${HAD_EXISTING:+$EX_ACCESS_HOST}"
EFFECTIVE_HOST="${EFFECTIVE_HOST:-$DEFAULT_HOST}"
EFFECTIVE_TLS_MODE="${HAD_EXISTING:+$EX_TLS_MODE}"
EFFECTIVE_TLS_MODE="${EFFECTIVE_TLS_MODE:-self-signed}"
EFFECTIVE_ADMIN_USER="${HAD_EXISTING:+$EX_ADMIN_USERNAME}"
EFFECTIVE_ADMIN_USER="${EFFECTIVE_ADMIN_USER:-$DEFAULT_ADMIN_USER}"
EFFECTIVE_ADMIN_PASSWORD="${HAD_EXISTING:+$EX_ADMIN_PASSWORD}"
EFFECTIVE_CERT_TTL="${HAD_EXISTING:+$EX_CERT_TTL}"
EFFECTIVE_CERT_TTL="${EFFECTIVE_CERT_TTL:-$DEFAULT_CERT_TTL}"
EFFECTIVE_MAX_SANS="${HAD_EXISTING:+$EX_MAX_SANS}"
EFFECTIVE_MAX_SANS="${EFFECTIVE_MAX_SANS:-$DEFAULT_MAX_SANS}"
EFFECTIVE_EXTRA_SAN_IPS="${HAD_EXISTING:+$EX_EXTRA_SAN_IPS}"
EFFECTIVE_EXTRA_SAN_IPS="${EFFECTIVE_EXTRA_SAN_IPS:-}"
EFFECTIVE_TRUST_CA="$TRUST_CA_RAW"
EFFECTIVE_BUILD="$BUILD_RAW"
EFFECTIVE_FORCE_CERTS="$FORCE_CERTS_RAW"
EFFECTIVE_HEALTH_TIMEOUT="$HEALTH_TIMEOUT_RAW"

# 环境变量覆盖（显式空串有意义的项按 SET_*_ENV 处理）。
[ -n "${CENTER_INSTALL_PROJECT:-}" ] && EFFECTIVE_PROJECT="$CENTER_INSTALL_PROJECT"
[ -n "${CENTER_INSTALL_NETWORK:-}" ] && EFFECTIVE_NETWORK="$CENTER_INSTALL_NETWORK"
if env_is_set CENTER_INSTALL_PORT; then EFFECTIVE_PORT="$CENTER_INSTALL_PORT"; fi
if env_is_set CENTER_INSTALL_HOST; then EFFECTIVE_HOST="$CENTER_INSTALL_HOST"; fi
if env_is_set CENTER_INSTALL_TLS_MODE; then EFFECTIVE_TLS_MODE="$CENTER_INSTALL_TLS_MODE"; fi
if env_is_set CENTER_INSTALL_ADMIN_USER; then EFFECTIVE_ADMIN_USER="$CENTER_INSTALL_ADMIN_USER"; fi
if env_is_set CENTER_INSTALL_CERT_TTL; then EFFECTIVE_CERT_TTL="$CENTER_INSTALL_CERT_TTL"; fi
if env_is_set CENTER_INSTALL_MAX_SANS; then EFFECTIVE_MAX_SANS="$CENTER_INSTALL_MAX_SANS"; fi
[ "$SET_TRUST_CA" -eq 1 ] || { env_is_set CENTER_INSTALL_TRUST_CA && EFFECTIVE_TRUST_CA="$CENTER_INSTALL_TRUST_CA"; }
[ "$SET_FORCE_CERTS" -eq 1 ] || { env_is_set CENTER_INSTALL_FORCE_CERTS && EFFECTIVE_FORCE_CERTS="$CENTER_INSTALL_FORCE_CERTS"; }
if env_is_set CENTER_INSTALL_HEALTH_TIMEOUT; then EFFECTIVE_HEALTH_TIMEOUT="$CENTER_INSTALL_HEALTH_TIMEOUT"; fi

# 命令行覆盖。
[ "$SET_PROJECT" -eq 1 ] && EFFECTIVE_PROJECT="$CLI_PROJECT"
[ "$SET_NETWORK" -eq 1 ] && EFFECTIVE_NETWORK="$CLI_NETWORK"
[ "$SET_PORT" -eq 1 ] && EFFECTIVE_PORT="$CLI_PORT"
[ "$SET_HOST" -eq 1 ] && EFFECTIVE_HOST="$CLI_HOST"
if [ "$SET_EXTRA_SAN_IPS" -eq 1 ] || [ "$SET_EXTRA_SAN_IPS_ENV" -eq 1 ]; then EFFECTIVE_EXTRA_SAN_IPS="$EXTRA_SAN_IPS_RAW"; fi
[ "$SET_TLS_MODE" -eq 1 ] && EFFECTIVE_TLS_MODE="$CLI_TLS_MODE"
[ "$SET_ADMIN_USER" -eq 1 ] && EFFECTIVE_ADMIN_USER="$CLI_ADMIN_USER"
[ "$SET_CERT_TTL" -eq 1 ] && EFFECTIVE_CERT_TTL="$CLI_CERT_TTL"
[ "$SET_MAX_SANS" -eq 1 ] && EFFECTIVE_MAX_SANS="$CLI_MAX_SANS"
[ "$SET_TRUST_CA" -eq 1 ] && EFFECTIVE_TRUST_CA="$CLI_TRUST_CA"
[ "$SET_NO_BUILD" -eq 1 ] && EFFECTIVE_BUILD="0"
[ "$SET_FORCE_CERTS" -eq 1 ] && EFFECTIVE_FORCE_CERTS="$CLI_FORCE_CERTS"
[ "$SET_HEALTH_TIMEOUT" -eq 1 ] && EFFECTIVE_HEALTH_TIMEOUT="$CLI_HEALTH_TIMEOUT"

# 管理员密码来源：命令行 > 环境变量 > 文件 > 已有安装值。
EFFECTIVE_ADMIN_PASSWORD="$EFFECTIVE_ADMIN_PASSWORD"
ADMIN_PASSWORD_SOURCE=""
if [ "$SET_ADMIN_PASSWORD" -eq 1 ]; then
  EFFECTIVE_ADMIN_PASSWORD="$CLI_ADMIN_PASSWORD"
  ADMIN_PASSWORD_SOURCE="cli"
elif env_is_set CENTER_INSTALL_ADMIN_PASSWORD; then
  EFFECTIVE_ADMIN_PASSWORD="$CENTER_INSTALL_ADMIN_PASSWORD"
  ADMIN_PASSWORD_SOURCE="env"
fi
PASSWORD_FILE_INPUT=""
if [ "$SET_ADMIN_PASSWORD_FILE" -eq 1 ]; then
  PASSWORD_FILE_INPUT="$CLI_ADMIN_PASSWORD_FILE"
elif env_is_set CENTER_INSTALL_ADMIN_PASSWORD_FILE; then
  PASSWORD_FILE_INPUT="$CENTER_INSTALL_ADMIN_PASSWORD_FILE"
fi
if [ -n "$PASSWORD_FILE_INPUT" ]; then
  [ "$SET_ADMIN_PASSWORD" -eq 0 ] || die "--admin-password 与 --admin-password-file 只能二选一"
  if env_is_set CENTER_INSTALL_ADMIN_PASSWORD && [ "$SET_ADMIN_PASSWORD" -eq 0 ]; then
    die "CENTER_INSTALL_ADMIN_PASSWORD 与 CENTER_INSTALL_ADMIN_PASSWORD_FILE 只能二选一"
  fi
  [ -f "$PASSWORD_FILE_INPUT" ] || die "管理员初始密码文件不存在: $PASSWORD_FILE_INPUT"
  [ -r "$PASSWORD_FILE_INPUT" ] || die "管理员初始密码文件不可读: $PASSWORD_FILE_INPUT"
  pfile_content="$(cat "$PASSWORD_FILE_INPUT")"
  pfile_content="${pfile_content%$'\r'}"
  pfile_content="${pfile_content%$'\n'}"
  pfile_content="${pfile_content%$'\r'}"
  case "$pfile_content" in
    *$'\n'*|*$'\r'*) die "管理员初始密码文件只能包含一行（首行）" ;;
  esac
  EFFECTIVE_ADMIN_PASSWORD="$pfile_content"
  ADMIN_PASSWORD_SOURCE="file"
fi

# 组织 CA / 预签证书输入路径（命令行 > 环境变量；继承已有安装的输入不作为默认）。
EFFECTIVE_CA_CERT=""
EFFECTIVE_CA_KEY=""
EFFECTIVE_TLS_CERT=""
EFFECTIVE_TLS_KEY=""
if [ "$SET_CA_CERT" -eq 1 ]; then EFFECTIVE_CA_CERT="$CLI_CA_CERT"; elif env_is_set CENTER_INSTALL_CA_CERT; then EFFECTIVE_CA_CERT="$CENTER_INSTALL_CA_CERT"; fi
if [ "$SET_CA_KEY" -eq 1 ]; then EFFECTIVE_CA_KEY="$CLI_CA_KEY"; elif env_is_set CENTER_INSTALL_CA_KEY; then EFFECTIVE_CA_KEY="$CENTER_INSTALL_CA_KEY"; fi
if [ "$SET_TLS_CERT" -eq 1 ]; then EFFECTIVE_TLS_CERT="$CLI_TLS_CERT"; elif env_is_set CENTER_INSTALL_TLS_CERT; then EFFECTIVE_TLS_CERT="$CENTER_INSTALL_TLS_CERT"; fi
if [ "$SET_TLS_KEY" -eq 1 ]; then EFFECTIVE_TLS_KEY="$CLI_TLS_KEY"; elif env_is_set CENTER_INSTALL_TLS_KEY; then EFFECTIVE_TLS_KEY="$CENTER_INSTALL_TLS_KEY"; fi

# 是否显式指定了签发/域名/CIDR。
SET_ISSUANCE_EXPLICIT=0
[ "$SET_ISSUANCE" -eq 1 ] && SET_ISSUANCE_EXPLICIT=1
if env_is_set CENTER_INSTALL_ISSUANCE; then SET_ISSUANCE_EXPLICIT=1; fi
if [ "$SET_ISSUANCE" -eq 1 ]; then ISSUANCE_VALUE="$CLI_ISSUANCE"; elif env_is_set CENTER_INSTALL_ISSUANCE; then ISSUANCE_VALUE="$CENTER_INSTALL_ISSUANCE"; else ISSUANCE_VALUE=""; fi
if [ "$SET_ALLOWED_DOMAINS" -eq 1 ]; then
  EFFECTIVE_ALLOWED_DOMAINS="$CLI_ALLOWED_DOMAINS"
  SET_ALLOWED_DOMAINS_EXPLICIT=1
elif [ "$SET_ALLOWED_DOMAINS_ENV" -eq 1 ]; then
  EFFECTIVE_ALLOWED_DOMAINS="$CENTER_INSTALL_ALLOWED_DOMAINS"
  SET_ALLOWED_DOMAINS_EXPLICIT=1
else
  EFFECTIVE_ALLOWED_DOMAINS=""
  SET_ALLOWED_DOMAINS_EXPLICIT=0
fi
if [ "$SET_ALLOWED_CIDRS" -eq 1 ]; then
  EFFECTIVE_ALLOWED_CIDRS="$CLI_ALLOWED_CIDRS"
  SET_ALLOWED_CIDRS_EXPLICIT=1
elif [ "$SET_ALLOWED_CIDRS_ENV" -eq 1 ]; then
  EFFECTIVE_ALLOWED_CIDRS="$CENTER_INSTALL_ALLOWED_CIDRS"
  SET_ALLOWED_CIDRS_EXPLICIT=1
else
  EFFECTIVE_ALLOWED_CIDRS=""
  SET_ALLOWED_CIDRS_EXPLICIT=0
fi

# ---------------------------------------------------------------------------
# 校验与规范化（延迟到交互输入后；先定义函数）
# ---------------------------------------------------------------------------
normalize_host() {
  local raw
  raw="$(trim "${1-}")"
  [ -n "$raw" ] || die "访问主机不能为空"
  case "$raw" in
    *'://'*|*/*|*' '*|*'?'*|*'#'*|*'@'*) die "访问主机无效：$raw（只填 DNS 主机名或 IP，不含协议、端口、路径）" ;;
  esac
  if [[ "$raw" == \[*\] ]]; then
    raw="${raw:1:${#raw}-2}"
  fi
  if is_valid_ipv4 "$raw" || expand_ipv6 "$raw" >/dev/null 2>&1; then
    local canon
    canon="$(canonical_ip "$raw")" || die "访问主机 IP 无效：$raw"
    [ "$canon" != "0.0.0.0" ] || die "访问主机不能是 0.0.0.0（请填写客户端实际访问的地址）"
    [ "$canon" != "::" ] || die "访问主机不能是 ::（请填写客户端实际访问的地址）"
    ACCESS_HOST="$canon"
    HOST_KIND="ip"
    return 0
  fi
  local lower="${raw,,}"
  if [[ "$lower" =~ ^[0-9.]+$ ]]; then
    die "访问主机无效：$raw（看起来是格式不合法的 IPv4 地址；请检查后重试）"
  fi
  if ! is_valid_dns_name "$lower"; then
    die "访问主机无效：$raw（需为合法 DNS 主机名或 IPv4/IPv6 地址；不含通配符、下划线、端口、协议）"
  fi
  ACCESS_HOST="$lower"
  HOST_KIND="dns"
}

derive_allowed_domains_default() {
  local out=""
  if [ "$HOST_KIND" = "dns" ] && [ "$ACCESS_HOST" != "localhost" ] && [[ "$ACCESS_HOST" != *.localhost ]]; then
    out="$ACCESS_HOST"
  fi
  if [ -n "$out" ] && [ "$out" != "$DEFAULT_CONNECTOR_ALLOWED_DOMAIN" ]; then
    out="${out},${DEFAULT_CONNECTOR_ALLOWED_DOMAIN}"
  elif [ -z "$out" ]; then
    out="$DEFAULT_CONNECTOR_ALLOWED_DOMAIN"
  fi
  printf '%s' "$out"
}

validate_project_network() {
  local p="$1" n="$2"
  [[ "$p" =~ ^[a-z0-9][a-z0-9_-]{0,47}$ ]] || die "项目名无效：$p（仅小写字母、数字、_、-，以字母/数字开头，1..48 位）"
  case "$p" in
    feedstock|feedstock-demo) die "项目名 $p 为开发栈/人工验收环境保留名，请使用独立项目名（默认 feedstock-center）" ;;
  esac
  if [ -z "$n" ]; then n="$p"; fi
  [[ "$n" =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$ ]] || die "网络名无效：$n（仅字母、数字、_、.、-，以字母/数字开头，1..63 位）"
  case "$n" in
    feedstock|feedstock-demo) die "网络名 $n 为开发栈/人工验收环境保留名，请使用独立网络名（默认与项目名相同）" ;;
  esac
  NETWORK_NAME="$n"
}

validate_port() {
  local p="$1"
  [[ "$p" =~ ^(0|[1-9][0-9]*)$ ]] || die "端口无效：$p（需为 1..65535 的整数）"
  [ "$p" -ge 1 ] && [ "$p" -le 65535 ] || die "端口超出范围：$p（需为 1..65535）"
  CENTER_PORT="$p"
}

validate_admin_user() {
  local u="$1"
  [[ "$u" =~ ^[A-Za-z0-9_.-]{1,64}$ ]] || die "管理员用户名无效：$u（仅 A-Za-z0-9_.-，1..64 位）"
  ADMIN_USERNAME="$u"
}

validate_admin_password_policy() {
  local pw="$1"
  [ "${#pw}" -ge 8 ] || die "管理员初始密码不符合策略：至少 8 位，且同时包含字母与数字、仅可打印 ASCII"
  local i c code has_letter=0 has_digit=0
  LC_ALL=C
  for ((i = 0; i < ${#pw}; i++)); do
    c="${pw:i:1}"
    printf -v code '%d' "'$c" 2>/dev/null || code=0
    if [ "$code" -lt 32 ] || [ "$code" -gt 126 ]; then
      die "管理员初始密码不符合策略：仅允许可打印 ASCII（0x20-0x7E），且至少包含一个字母和一个数字"
    fi
    case "$c" in
      [A-Za-z]) has_letter=1 ;;
      [0-9]) has_digit=1 ;;
    esac
  done
  [ "$has_letter" -eq 1 ] && [ "$has_digit" -eq 1 ] || die "管理员初始密码不符合策略：至少 8 位，且同时包含字母与数字、仅可打印 ASCII"
}

validate_ttl() {
  local raw="$1" secs
  if [[ "$raw" =~ ^[0-9]+$ ]]; then
    secs=$((10#$raw))
  elif [[ "$raw" =~ ^([0-9]+)([hms])$ ]]; then
    local n=$((10#${BASH_REMATCH[1]})) unit="${BASH_REMATCH[2]}"
    case "$unit" in
      h) secs=$((n * 3600)) ;;
      m) secs=$((n * 60)) ;;
      s) secs=$n ;;
    esac
  else
    die "连接器证书有效期无效：$raw（需为 1h..8760h 的时长，如 720h、24h、3600s）"
  fi
  [ "$secs" -ge 3600 ] && [ "$secs" -le 31536000 ] || die "连接器证书有效期超出范围：$raw（需在 1h..8760h 之间）"
  CERT_TTL="$raw"
}

validate_max_sans() {
  local n="$1"
  [[ "$n" =~ ^[0-9]+$ ]] || die "最大 SAN 数无效：$n（需为 1..8 的整数）"
  n=$((10#$n))
  [ "$n" -ge 1 ] && [ "$n" -le 8 ] || die "最大 SAN 数超出范围：$n（需为 1..8）"
  MAX_SANS="$n"
}

validate_health_timeout() {
  local n="$1"
  [[ "$n" =~ ^[0-9]+$ ]] || die "健康检查超时无效：$n（需为 1..3600 的秒数）"
  n=$((10#$n))
  [ "$n" -ge 1 ] && [ "$n" -le 3600 ] || die "健康检查超时超出范围：$n（需为 1..3600 秒）"
  HEALTH_TIMEOUT="$n"
}

normalize_list_input() {
  local s="${1-}"
  s="${s//，/,}"
  s="${s//、/,}"
  s="${s//　/ }"
  s="${s//／//}"
  s="${s//：/:}"
  s="${s//$'\u00a0'/ }"
  s="${s//$'\u200b'/}"
  s="${s//$'\ufeff'/}"
  printf '%s' "$s"
}

validate_allowed_domains() {
  local raw="$1" trimmed item lower out=""
  trimmed="$(trim "$(normalize_list_input "$raw")")"
  if [ -z "$trimmed" ]; then ALLOWED_DOMAINS=""; return 0; fi
  [ "${trimmed:0:1}" != "," ] && [ "${trimmed: -1}" != "," ] || die "允许域名列表不能有前导/尾随逗号: $raw"
  local -a items=()
  IFS=',' read -r -a items <<<"$trimmed"
  local line=""
  for item in "${items[@]}"; do
    item="$(trim "$item")"
    [ -n "$item" ] || die "允许域名列表不能有空项: $raw"
    lower="${item,,}"
    if ! is_valid_dns_name "$lower"; then
      die "允许域名无效：$item（需为小写 LDH 域名后缀，无通配符、前导点、端口）"
    fi
    if [ -n "$line" ]; then line+=","; fi
    line+="$lower"
  done
  ALLOWED_DOMAINS="$line"
}

validate_allowed_cidrs() {
  local raw="$1" trimmed item out=""
  trimmed="$(trim "$(normalize_list_input "$raw")")"
  if [ -z "$trimmed" ]; then ALLOWED_CIDRS=""; return 0; fi
  [ "${trimmed:0:1}" != "," ] && [ "${trimmed: -1}" != "," ] || die "允许网段列表不能有前导/尾随逗号: $raw"
  local -a items=()
  IFS=',' read -r -a items <<<"$trimmed"
  for item in "${items[@]}"; do
    item="$(trim "$item")"
    [ -n "$item" ] || die "允许网段列表不能有空项: $raw"
    [[ "$item" == */* ]] || die "允许网段无效：$item（需为 IPv4/IPv6 CIDR，如 192.168.1.0/24）"
    local ip="${item%/*}" plen="${item##*/}"
    [[ "$plen" =~ ^[0-9]+$ ]] || die "允许网段前缀无效：$item"
    plen=$((10#$plen))
    if is_valid_ipv4 "$ip"; then
      [ "$plen" -ge 1 ] && [ "$plen" -le 32 ] || die "允许网段前缀无效：$item（IPv4 需在 /1../32；禁止 0.0.0.0/0）"
    elif expand_ipv6 "$ip" >/dev/null 2>&1; then
      [ "$plen" -ge 1 ] && [ "$plen" -le 128 ] || die "允许网段前缀无效：$item（IPv6 需在 /1../128；禁止 ::/0）"
    else
      die "允许网段 IP 无效：$item"
    fi
    if [ -n "$out" ]; then out+=","; fi
    out+="$item"
  done
  ALLOWED_CIDRS="$out"
}

validate_extra_san_ips() {
  local raw="$1" trimmed item canon out=""
  trimmed="$(trim "$(normalize_list_input "$raw")")"
  if [ -z "$trimmed" ]; then CENTER_EXTRA_SAN_IPS_VALUE=""; return 0; fi
  [ "${trimmed:0:1}" != "," ] && [ "${trimmed: -1}" != "," ] || die "中心额外 SAN IP 列表不能有前导/尾随逗号: $raw"
  local -a items=()
  IFS=',' read -r -a items <<<"$trimmed"
  for item in "${items[@]}"; do
    item="$(trim "$item")"
    [ -n "$item" ] || die "中心额外 SAN IP 列表不能有空项: $raw"
    case "$item" in */*) die "中心额外 SAN IP 需为单个 IPv4/IPv6 地址，不能是 CIDR: $item" ;; esac
    canon="$(canonical_ip "$item")" || die "中心额外 SAN IP 无效: $item"
    if [ -n "$out" ]; then out+=","; fi
    out+="$canon"
  done
  CENTER_EXTRA_SAN_IPS_VALUE="$out"
}

validate_bool() {
  local name="$1" val="$2"
  case "$val" in
    1|true|TRUE|yes|YES|on|ON) printf '1' ;;
    0|false|FALSE|no|NO|off|OFF) printf '0' ;;
    *) die "$name 无效：$val（需为 1/0）" ;;
  esac
}

# 交互式提问辅助。
prompt_value() {
  local label="$1" default="$2" out_var="$3" secret="${4:-0}"
  local ans
  if [ "$secret" -eq 1 ]; then
    printf '%s' "$label" >&2
    IFS= read -r -s ans || die "读取输入失败"
    printf '\n' >&2
  else
    printf '%s' "$label" >&2
    IFS= read -r ans || die "读取输入失败"
  fi
  if [ -z "$ans" ]; then ans="$default"; fi
  printf -v "$out_var" '%s' "$ans"
}

prompt_yesno() {
  local label="$1" default_yes="$2" out_var="$3" ans
  if [ "$default_yes" -eq 1 ]; then
    printf '%s [Y/n]: ' "$label" >&2
  else
    printf '%s [y/N]: ' "$label" >&2
  fi
  IFS= read -r ans || die "读取输入失败"
  ans="$(trim "$ans")"
  if [ -z "$ans" ]; then
    if [ "$default_yes" -eq 1 ]; then ans="y"; else ans="n"; fi
  fi
  case "${ans,,}" in
    y|yes) printf -v "$out_var" '1' ;;
    n|no) printf -v "$out_var" '0' ;;
    *) die "请输入 y 或 n: $ans" ;;
  esac
}

# ---------------------------------------------------------------------------
# 交互式设置
# ---------------------------------------------------------------------------
if [ "$NON_INTERACTIVE" -eq 0 ]; then
  prompt_value "Compose 项目名 [$EFFECTIVE_PROJECT]: " "$EFFECTIVE_PROJECT" EFFECTIVE_PROJECT
  prompt_value "Compose 网络名 [$([ -n "$EFFECTIVE_NETWORK" ] && printf '%s' "$EFFECTIVE_NETWORK" || printf '%s' "$EFFECTIVE_PROJECT")]: " "$([ -n "$EFFECTIVE_NETWORK" ] && printf '%s' "$EFFECTIVE_NETWORK" || printf '%s' "$EFFECTIVE_PROJECT")" EFFECTIVE_NETWORK
  prompt_value "访问主机（DNS 或 IP，用于证书 SAN 与 WEB_ORIGIN）[$EFFECTIVE_HOST]: " "$EFFECTIVE_HOST" EFFECTIVE_HOST
  prompt_value "HTTPS 端口 [$EFFECTIVE_PORT]: " "$EFFECTIVE_PORT" EFFECTIVE_PORT
  normalize_host "$EFFECTIVE_HOST"
  prompt_value "中心证书额外固定 IP SAN（逗号分隔，可留空）[$EFFECTIVE_EXTRA_SAN_IPS]: " "$EFFECTIVE_EXTRA_SAN_IPS" EFFECTIVE_EXTRA_SAN_IPS

  if [ "$EFFECTIVE_TLS_MODE" = "self-signed" ]; then tls_default=1; elif [ "$EFFECTIVE_TLS_MODE" = "org-ca" ]; then tls_default=2; else die "TLS 模式无效：$EFFECTIVE_TLS_MODE（需为 self-signed 或 org-ca）"; fi
  prompt_value "TLS 模式 [1) 自签部署 CA（默认）  2) 组织 CA] [$tls_default]: " "$tls_default" tls_choice
  case "$tls_choice" in
    1|self-signed) EFFECTIVE_TLS_MODE="self-signed" ;;
    2|org-ca) EFFECTIVE_TLS_MODE="org-ca" ;;
    *) die "TLS 模式无效：$tls_choice" ;;
  esac

  if [ "$EFFECTIVE_TLS_MODE" = "org-ca" ]; then
    prompt_value "组织 CA 证书/信任链 PEM 路径（已有安装可留空沿用）[$EFFECTIVE_CA_CERT]: " "$EFFECTIVE_CA_CERT" EFFECTIVE_CA_CERT
    prompt_value "组织 CA 私钥 PEM 路径（留空表示不提供；将由 --tls-cert/--tls-key 或已有中心证书提供）[$EFFECTIVE_CA_KEY]: " "$EFFECTIVE_CA_KEY" EFFECTIVE_CA_KEY
    if [ -z "$EFFECTIVE_CA_KEY" ] && [ ! -f "$APP_DIR/tmp/certs/ca.key" ] && { [ ! -s "$APP_DIR/tmp/certs/center.crt" ] || [ ! -s "$APP_DIR/tmp/certs/center.key" ]; }; then
      prompt_value "中心 TLS 证书 PEM 路径（无 CA 私钥时必填）[$EFFECTIVE_TLS_CERT]: " "$EFFECTIVE_TLS_CERT" EFFECTIVE_TLS_CERT
      prompt_value "中心 TLS 私钥 PEM 路径（无 CA 私钥时必填）[$EFFECTIVE_TLS_KEY]: " "$EFFECTIVE_TLS_KEY" EFFECTIVE_TLS_KEY
    fi
  else
    EFFECTIVE_CA_CERT=""; EFFECTIVE_CA_KEY=""; EFFECTIVE_TLS_CERT=""; EFFECTIVE_TLS_KEY=""
  fi

  # 签发默认值：已有且模式未变 → 沿用；否则 self-signed 开，org-ca 关。
  if [ -n "$ISSUANCE_VALUE" ] && [ "$SET_ISSUANCE_EXPLICIT" -eq 1 ]; then
    issuance_default="$ISSUANCE_VALUE"
  elif [ "$HAD_EXISTING" -eq 1 ] && [ "$EX_TLS_MODE" = "$EFFECTIVE_TLS_MODE" ] && [ -n "$EX_ISSUANCE" ]; then
    issuance_default="$([ "$EX_ISSUANCE" = "1" ] && printf 'on' || printf 'off')"
  elif [ "$EFFECTIVE_TLS_MODE" = "self-signed" ]; then
    issuance_default="on"
  else
    issuance_default="off"
  fi
  if [ "$issuance_default" = "on" ]; then prompt_default_yes=1; else prompt_default_yes=0; fi
  prompt_yesno "启用连接器证书签发（中心用部署/组织 CA 私钥为连接器签发 TLS 证书）" "$prompt_default_yes" ISSUANCE_VALUE
  if [ "$ISSUANCE_VALUE" = "1" ]; then ISSUANCE_VALUE="on"; else ISSUANCE_VALUE="off"; fi
  SET_ISSUANCE_EXPLICIT=1

  # 允许域名/CIDR/有效期默认值。
  default_allowed=""
  if [ "$SET_ALLOWED_DOMAINS_EXPLICIT" -eq 1 ]; then
    default_allowed="$EFFECTIVE_ALLOWED_DOMAINS"
  elif [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EX_ALLOWED_DOMAINS" ]; then
    default_allowed="$EX_ALLOWED_DOMAINS"
  else
    default_allowed="$(derive_allowed_domains_default)"
  fi
  prompt_value "允许签发连接器证书的部署域名后缀（逗号分隔；仅同机 loopback 可留空）[$default_allowed]: " "$default_allowed" EFFECTIVE_ALLOWED_DOMAINS
  SET_ALLOWED_DOMAINS_EXPLICIT=1

  default_cidrs=""
  if [ "$SET_ALLOWED_CIDRS_EXPLICIT" -eq 1 ]; then
    default_cidrs="$EFFECTIVE_ALLOWED_CIDRS"
  elif [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EX_ALLOWED_CIDRS" ]; then
    default_cidrs="$EX_ALLOWED_CIDRS"
  fi
  prompt_value "允许签发的连接器网段 CIDR（逗号分隔；仅同机 loopback 可留空）[$default_cidrs]: " "$default_cidrs" EFFECTIVE_ALLOWED_CIDRS
  SET_ALLOWED_CIDRS_EXPLICIT=1

  prompt_value "连接器证书有效期（1h..8760h）[$EFFECTIVE_CERT_TTL]: " "$EFFECTIVE_CERT_TTL" EFFECTIVE_CERT_TTL
  prompt_value "单次签发最大 SAN 数（1..8）[$EFFECTIVE_MAX_SANS]: " "$EFFECTIVE_MAX_SANS" EFFECTIVE_MAX_SANS
  prompt_value "管理员用户名 [$EFFECTIVE_ADMIN_USER]: " "$EFFECTIVE_ADMIN_USER" EFFECTIVE_ADMIN_USER
  if [ -z "$ADMIN_PASSWORD_SOURCE" ] && [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EFFECTIVE_ADMIN_PASSWORD" ] && [ -z "$PASSWORD_FILE_INPUT" ]; then
    printf '管理员初始密码：已有安装，默认保留现有初始密码（如需更新可在重跑时传 --admin-password/--admin-password-file；已有数据不会重置已存在管理员）\n' >&2
    prompt_value "管理员初始密码（留空保留现有；输入不回显）: " "" pw_interactive 1
    if [ -n "$pw_interactive" ]; then
      EFFECTIVE_ADMIN_PASSWORD="$pw_interactive"
      ADMIN_PASSWORD_SOURCE="interactive"
    fi
  else
    prompt_value "管理员初始密码（留空 = 首次启动随机生成并写入密码文件；输入不回显）: " "$EFFECTIVE_ADMIN_PASSWORD" EFFECTIVE_ADMIN_PASSWORD 1
    [ -n "$EFFECTIVE_ADMIN_PASSWORD" ] && ADMIN_PASSWORD_SOURCE="interactive"
  fi
  if [ "$OFFLINE_IMAGES" != "1" ]; then
    prompt_yesno "是否构建/重建镜像（首次或升级建议是）" "$([ "$EFFECTIVE_BUILD" = "1" ] && printf 1 || printf 0)" EFFECTIVE_BUILD
  fi
  if [ "$HAD_EXISTING" -eq 1 ] && [ "$EFFECTIVE_TLS_MODE" = "self-signed" ]; then
    printf '提示：已有安装将保留部署 CA 与随机密钥；如更改访问主机/端口，中心证书将按新 SAN 重签（CA 不变）。\n' >&2
  fi
  prompt_yesno "确认开始安装/更新" 1 confirm_install
  [ "$confirm_install" -eq 1 ] || die "已取消，未做任何更改"
fi

# ---------------------------------------------------------------------------
# 定稿与校验
# ---------------------------------------------------------------------------
EFFECTIVE_PORT="$(trim "$EFFECTIVE_PORT")"
EFFECTIVE_PROJECT="$(trim "$EFFECTIVE_PROJECT")"
EFFECTIVE_NETWORK="$(trim "$EFFECTIVE_NETWORK")"
EFFECTIVE_ADMIN_USER="$(trim "$EFFECTIVE_ADMIN_USER")"
normalize_host "$EFFECTIVE_HOST"
validate_project_network "$EFFECTIVE_PROJECT" "$EFFECTIVE_NETWORK"
validate_port "$EFFECTIVE_PORT"
validate_admin_user "$EFFECTIVE_ADMIN_USER"
validate_health_timeout "$EFFECTIVE_HEALTH_TIMEOUT"
validate_ttl "$EFFECTIVE_CERT_TTL"
validate_max_sans "$EFFECTIVE_MAX_SANS"
case "${EFFECTIVE_TRUST_CA:-}" in
  ''|auto) EFFECTIVE_TRUST_MODE="auto" ;;
  1|true|TRUE|yes|YES|on) EFFECTIVE_TRUST_MODE="yes" ;;
  0|false|FALSE|no|NO|off) EFFECTIVE_TRUST_MODE="no" ;;
  *) die "CENTER_INSTALL_TRUST_CA 只能是 1 或 0（当前: $EFFECTIVE_TRUST_CA）" ;;
esac
EFFECTIVE_BUILD="$(validate_bool 镜像构建开关 "$EFFECTIVE_BUILD")"
if [ "$EFFECTIVE_BUILD" = "1" ]; then
  IMAGE_SOURCE="build"
elif [ "$OFFLINE_IMAGES" = "1" ]; then
  IMAGE_SOURCE="package"
else
  IMAGE_SOURCE="existing"
fi
EFFECTIVE_FORCE_CERTS="$(validate_bool CENTER_INSTALL_FORCE_CERTS "$EFFECTIVE_FORCE_CERTS")"

if [ -n "$EFFECTIVE_ADMIN_PASSWORD" ]; then
  validate_admin_password_policy "$EFFECTIVE_ADMIN_PASSWORD"
fi

case "$EFFECTIVE_TLS_MODE" in
  self-signed)
    if [ -n "$EFFECTIVE_CA_CERT" ] || [ -n "$EFFECTIVE_CA_KEY" ] || [ -n "$EFFECTIVE_TLS_CERT" ] || [ -n "$EFFECTIVE_TLS_KEY" ]; then
      die "TLS 模式 self-signed 由安装器生成部署 CA，不接受 --ca-cert/--ca-key/--tls-cert/--tls-key；如需使用组织 CA 请加 --tls-mode org-ca"
    fi
    ;;
  org-ca)
    [ -n "$EFFECTIVE_CA_CERT" ] || [ -n "$EFFECTIVE_CA_KEY" ] || [ -n "$EFFECTIVE_TLS_CERT" ] || [ -n "$EFFECTIVE_TLS_KEY" ] || [ "$HAD_EXISTING" -eq 1 ] || die "TLS 模式 org-ca 需要 --ca-cert（组织 CA 证书/信任链）"
    if [ -n "$EFFECTIVE_TLS_CERT" ] || [ -n "$EFFECTIVE_TLS_KEY" ]; then
      [ -n "$EFFECTIVE_TLS_CERT" ] && [ -n "$EFFECTIVE_TLS_KEY" ] || die "--tls-cert 与 --tls-key 必须同时提供"
    fi
    ;;
  *) die "TLS 模式无效：$EFFECTIVE_TLS_MODE（需为 self-signed 或 org-ca）" ;;
esac

# 签发最终值。
if [ "$SET_ISSUANCE_EXPLICIT" -eq 1 ]; then
  case "$ISSUANCE_VALUE" in
    auto) ISSUANCE_AUTO=1 ;;
    on) ISSUANCE_AUTO=0; EFFECTIVE_ISSUANCE=1 ;;
    off) ISSUANCE_AUTO=0; EFFECTIVE_ISSUANCE=0 ;;
    *) die "签发模式无效：$ISSUANCE_VALUE（需为 auto、on 或 off）" ;;
  esac
else
  ISSUANCE_AUTO=1
fi
if [ "$ISSUANCE_AUTO" -eq 1 ]; then
  if [ "$HAD_EXISTING" -eq 1 ] && [ "$EX_TLS_MODE" = "$EFFECTIVE_TLS_MODE" ] && [ -n "$EX_ISSUANCE" ]; then
    EFFECTIVE_ISSUANCE="$EX_ISSUANCE"
  elif [ "$EFFECTIVE_TLS_MODE" = "self-signed" ]; then
    EFFECTIVE_ISSUANCE=1
  else
    EFFECTIVE_ISSUANCE=0
  fi
fi
[ "$EFFECTIVE_ISSUANCE" = "0" ] || [ "$EFFECTIVE_ISSUANCE" = "1" ] || die "签发状态无效：$EFFECTIVE_ISSUANCE"

# 允许域名/CIDR 最终值。
if [ "$SET_ALLOWED_DOMAINS_EXPLICIT" -eq 1 ]; then
  validate_allowed_domains "$EFFECTIVE_ALLOWED_DOMAINS"
elif [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EX_ALLOWED_DOMAINS" ]; then
  validate_allowed_domains "$EX_ALLOWED_DOMAINS"
else
  validate_allowed_domains "$(derive_allowed_domains_default)"
fi
if [ "$SET_ALLOWED_CIDRS_EXPLICIT" -eq 1 ]; then
  validate_allowed_cidrs "$EFFECTIVE_ALLOWED_CIDRS"
elif [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EX_ALLOWED_CIDRS" ]; then
  validate_allowed_cidrs "$EX_ALLOWED_CIDRS"
else
  validate_allowed_cidrs ""
fi
validate_extra_san_ips "$EFFECTIVE_EXTRA_SAN_IPS"

# 项目/网络在已有安装上不可变更（会切换数据目录/网络）。
if [ "$HAD_EXISTING" -eq 1 ]; then
  if [ -n "$EX_PROJECT_NAME" ] && [ "$EX_PROJECT_NAME" != "$EFFECTIVE_PROJECT" ]; then
    die "已有安装使用 Compose 项目 $EX_PROJECT_NAME；更改项目名会切换数据目录/容器，请先停止清理旧安装或继续使用原项目名"
  fi
  if [ -n "$EX_NETWORK_NAME" ] && [ "$EX_NETWORK_NAME" != "$NETWORK_NAME" ]; then
    die "已有安装使用 Compose 网络 $EX_NETWORK_NAME；更改网络名需先清理旧安装或继续使用原网络名"
  fi
fi

# 组织 CA / 预签证书输入的路径存在性（其余校验在证书阶段做）。
resolve_input_file() {
  local var="$1" label="$2" val="${!1:-}"
  [ -z "$val" ] && return 0
  [ -f "$val" ] || die "$label 不存在或不是文件: $val"
  [ -r "$val" ] || die "$label 不可读: $val"
  val="$(readlink -f "$val" 2>/dev/null || printf '%s' "$val")"
  printf -v "$var" '%s' "$val"
}
if [ -n "$EFFECTIVE_CA_CERT" ]; then resolve_input_file EFFECTIVE_CA_CERT "组织 CA 证书"; fi
if [ -n "$EFFECTIVE_CA_KEY" ]; then resolve_input_file EFFECTIVE_CA_KEY "组织 CA 私钥"; fi
if [ -n "$EFFECTIVE_TLS_CERT" ]; then resolve_input_file EFFECTIVE_TLS_CERT "中心 TLS 证书"; fi
if [ -n "$EFFECTIVE_TLS_KEY" ]; then resolve_input_file EFFECTIVE_TLS_KEY "中心 TLS 私钥"; fi

# 组织 CA 可用性：首次安装（无已有证书）且无 CA 私钥时必须提供预签中心证书。
if [ "$EFFECTIVE_TLS_MODE" = "org-ca" ] && [ -z "$EFFECTIVE_TLS_CERT" ] && [ -z "$EFFECTIVE_CA_KEY" ] && [ "$HAD_EXISTING" -eq 0 ]; then
  die "TLS 模式 org-ca 未提供 --ca-key 时需要 --tls-cert 与 --tls-key（或提供 --ca-key 由安装器用组织 CA 签发中心证书）"
fi
if [ "$EFFECTIVE_TLS_MODE" = "org-ca" ] && [ -z "$EFFECTIVE_TLS_CERT" ] && [ -z "$EFFECTIVE_CA_KEY" ] && [ "$HAD_EXISTING" -eq 1 ]; then
  existing_ca_key="$APP_DIR/tmp/certs/ca.key"
  existing_ca_cert="$APP_DIR/tmp/certs/ca.crt"
  existing_center_cert="$APP_DIR/tmp/certs/center.crt"
  existing_center_key="$APP_DIR/tmp/certs/center.key"
  have_ca_key=0
  have_center=0
  if [ -s "$existing_ca_key" ] && [ -s "$existing_ca_cert" ] && key_matches_cert "$existing_ca_cert" "$existing_ca_key"; then have_ca_key=1; fi
  if [ -s "$existing_ca_cert" ] && [ -s "$existing_center_cert" ] && [ -s "$existing_center_key" ]; then have_center=1; fi
  if [ "$have_ca_key" -eq 0 ] && [ "$have_center" -eq 0 ]; then
    die "TLS 模式 org-ca 当前没有可用 CA 私钥或已有中心证书；请提供 --ca-key（签发中心证书）或 --tls-cert/--tls-key（预签中心证书）"
  fi
fi
# 签发开启时必须有可用 CA 私钥来源。
if [ "$EFFECTIVE_ISSUANCE" = "1" ] && [ "$EFFECTIVE_TLS_MODE" = "org-ca" ]; then
  if [ -z "$EFFECTIVE_CA_KEY" ]; then
    existing_ca_key="$APP_DIR/tmp/certs/ca.key"
    existing_ca_cert="$APP_DIR/tmp/certs/ca.crt"
    if [ ! -s "$existing_ca_key" ] || [ ! -s "$existing_ca_cert" ] || ! key_matches_cert "$existing_ca_cert" "$existing_ca_key"; then
      die "启用连接器证书签发需要组织 CA 私钥：请提供 --ca-key，或使用 --issuance off 关闭签发"
    fi
  fi
fi

# 有效值定稿。
WEB_ORIGIN="https://$(host_url "$ACCESS_HOST"):${CENTER_PORT}"
HOST_GID="$(id -g)" || die "无法获取当前用户主组（id -g）"
[[ "$HOST_GID" =~ ^[0-9]+$ ]] || die "无法获取有效的主组 GID"
HOST_UID="$(id -u)" || die "无法获取当前用户 UID（id -u）"
[[ "$HOST_UID" =~ ^[0-9]+$ ]] || die "无法获取有效的用户 UID"

# 持久化工作目录固定在安装目录下 data/（升级只替换 app/，不触碰 data/）。
DATA_DIR="$TARGET/data"
CENTER_DATA_DIR="$DATA_DIR/center"
CENTER_POSTGRES_DATA_DIR="$DATA_DIR/postgres"

# 容器用户：非 root 安装时与安装用户一致，数据文件归安装用户所有，便于直接备份；
# root 安装时沿用镜像内非 root 用户（中心 10001，PostgreSQL 镜像的 postgres 999）。
if [ "$HOST_UID" -eq 0 ]; then
  CENTER_APP_UID=10001
  CENTER_DB_UID=999
  CENTER_DB_GID=999
else
  CENTER_APP_UID="$HOST_UID"
  CENTER_DB_UID="$HOST_UID"
  CENTER_DB_GID="$HOST_GID"
fi

IMAGE_TAG="$SOURCE_VERSION"
CENTER_IMAGE="${EFFECTIVE_PROJECT}-center:${IMAGE_TAG}"
EMBEDDING_IMAGE="${EFFECTIVE_PROJECT}-embedding:${IMAGE_TAG}"
if [ "$OFFLINE_IMAGES" = "1" ]; then
  DB_IMAGE="$OFFLINE_DB_IMAGE"
elif [ -n "${DB_IMAGE:-}" ]; then
  : # 源码构建允许通过环境变量指定，如外部私有镜像
elif [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EX_DB_IMAGE" ]; then
  DB_IMAGE="$EX_DB_IMAGE"
else
  DB_IMAGE="feedstock-postgres:pg16"
fi
WEB_ORIGIN="https://$(host_url "$ACCESS_HOST"):${CENTER_PORT}"

# 已有安装的密钥/管理员保留策略。
if [ "$HAD_EXISTING" -eq 1 ]; then
  JWT_SECRET_VALUE="${EX_JWT_SECRET:-}"
  DB_PASSWORD_VALUE="${EX_DB_PASSWORD:-}"
  if [ -n "$EX_ADMIN_USERNAME" ] && [ "$EX_ADMIN_USERNAME" != "$EFFECTIVE_ADMIN_USER" ]; then
    warn "已有安装的管理员用户名为 $EX_ADMIN_USERNAME；修改 ADMIN_USERNAME 不会重命名/重建已存在管理员"
  fi
  if [ -n "$ADMIN_PASSWORD_SOURCE" ] && [ "$EFFECTIVE_ADMIN_PASSWORD" != "$EX_ADMIN_PASSWORD" ]; then
    warn "已有数据时，修改初始密码不会重置已存在管理员的密码；新初始密码仅在全新数据首次初始化时生效"
  fi
else
  JWT_SECRET_VALUE=""
  DB_PASSWORD_VALUE=""
fi
JWT_SECRET_VALUE="${JWT_SECRET_VALUE:-$(openssl rand -hex 32)}"
DB_PASSWORD_VALUE="${DB_PASSWORD_VALUE:-$(openssl rand -hex 16)}"
[ "${#JWT_SECRET_VALUE}" -ge 32 ] || die "现有 JWT_SECRET 长度不足 32，无法复用；请检查已有 center.env"
[ -n "$DB_PASSWORD_VALUE" ] || die "现有数据库口令为空，无法复用；请检查已有 center.env"
ADMIN_PASSWORD_VALUE="$EFFECTIVE_ADMIN_PASSWORD"

# 最终校验后再创建安装目录。
mkdir -p "$TARGET" 2>/dev/null || die "无法创建安装目录: $TARGET（请检查权限，或使用可写路径/--install-dir）"
[ -w "$TARGET" ] || die "安装目录不可写: $TARGET"
TARGET="$(cd "$TARGET" && pwd -P)"

# ---------------------------------------------------------------------------
# Docker daemon、端口与网络冲突检查
# ---------------------------------------------------------------------------
ensure_docker_config
docker info >/dev/null 2>&1 || die "无法连接 Docker daemon；请确认 Docker 已启动且当前用户有权限访问 Docker（DOCKER_CONFIG=${DOCKER_CONFIG:-<default>}）"

if port_in_use "$CENTER_PORT"; then
  if [ "$HAD_EXISTING" -eq 1 ] && port_owned_by_project "$CENTER_PORT"; then
    :
  else
    die "宿主机端口 ${CENTER_PORT} 已被占用；请改用空闲端口（--port）或先停止占用进程（可用 ss -ltnp 查看）"
  fi
fi
if docker network inspect "$NETWORK_NAME" >/dev/null 2>&1; then
  net_owner="$(docker network inspect -f '{{index .Labels "com.docker.compose.project"}}' "$NETWORK_NAME" 2>/dev/null || true)"
  if [ "$net_owner" != "$EFFECTIVE_PROJECT" ]; then
    die "Docker 网络 ${NETWORK_NAME} 已存在且不属于本安装（project=${net_owner:-无}）；请改用其他 --network 或先清理该网络"
  fi
fi

# ---------------------------------------------------------------------------
# 暂存/回滚与通用写入
# ---------------------------------------------------------------------------
TMP_WORK="$TARGET/.tmp-install.$$"
NEW_APP=""
APP_BACKUP=""
CURL_HDR=""
CURL_BODY=""
cleanup() {
  if [ -n "${TMP_WORK:-}" ] && [ -d "$TMP_WORK" ]; then rm -rf "$TMP_WORK"; fi
  if [ -n "${NEW_APP:-}" ] && [ -d "$NEW_APP" ]; then rm -rf "$NEW_APP"; fi
  if [ -n "${APP_BACKUP:-}" ] && [ -d "$APP_BACKUP" ]; then
    if [ -n "${APP_DIR:-}" ] && [ ! -e "$APP_DIR" ]; then mv "$APP_BACKUP" "$APP_DIR" 2>/dev/null || true; fi
    if [ -d "$APP_BACKUP" ]; then rm -rf "$APP_BACKUP"; fi
  fi
  if [ -n "${CURL_HDR:-}" ]; then rm -f "$CURL_HDR"; fi
  if [ -n "${CURL_BODY:-}" ]; then rm -f "$CURL_BODY"; fi
  return 0
}
trap cleanup EXIT
mkdir -p "$TMP_WORK"

write_atomic() {
  local dest="$1" mode="$2" tmp
  mkdir -p "$(dirname "$dest")"
  tmp="$(mktemp "$(dirname "$dest")/.$(basename "$dest").XXXXXX")"
  cat >"$tmp"
  chmod "$mode" "$tmp"
  mv -f "$tmp" "$dest"
}

# 日志脱敏：把已知秘密以字面量替换为 [redacted]（用 ENVIRON 传递，避免出现在命令行参数）。
redact_stream() {
  JWT_SECRET="$JWT_SECRET_VALUE" DB_PASSWORD="$DB_PASSWORD_VALUE" ADMIN_PASSWORD="$ADMIN_PASSWORD_VALUE" LC_ALL=C awk '
    BEGIN {
      n = 0
      if (ENVIRON["JWT_SECRET"] != "") { n++; s[n] = ENVIRON["JWT_SECRET"] }
      if (ENVIRON["DB_PASSWORD"] != "") { n++; s[n] = ENVIRON["DB_PASSWORD"] }
      if (ENVIRON["ADMIN_PASSWORD"] != "") { n++; s[n] = ENVIRON["ADMIN_PASSWORD"] }
    }
    {
      line = $0
      for (i = 1; i <= n; i++) {
        v = s[i]
        while ((p = index(line, v)) > 0) {
          line = substr(line, 1, p - 1) "[redacted]" substr(line, p + length(v))
        }
      }
      print line
    }'
}

# ---------------------------------------------------------------------------
# 1. 复制/解压安装/运行文件到 <安装目录>/app（保留 app/tmp 运行期文件；离线镜像包不复制源码）
# ---------------------------------------------------------------------------
log "准备安装文件（${SOURCE_MODE} ${SOURCE_VERSION}，$([ "$OFFLINE_IMAGES" = "1" ] && printf '离线镜像包' || printf '源码快照')）→ $APP_DIR"
NEW_APP="$TARGET/.app.new.$$"
rm -rf "$NEW_APP"
mkdir -p "$NEW_APP"
if [ "$OFFLINE_IMAGES" = "1" ]; then
  INCLUDE_PATHS=(docker scripts docs)
else
  INCLUDE_PATHS=(README.md AGENTS.md go.mod go.sum .dockerignore docker src web scripts docs spec)
fi
if [ "$SOURCE_MODE" = "git" ]; then
  if ! git -C "$SOURCE_ROOT" archive --format=tar "$SOURCE_COMMIT" -- "${INCLUDE_PATHS[@]}" 2>"$TMP_WORK/snapshot.err" | tar -xf - -C "$NEW_APP"; then
    die "导出源码快照失败: $(head -n 3 "$TMP_WORK/snapshot.err" 2>/dev/null | tr '\n' ' ')；请确认提交 ${SOURCE_COMMIT} 包含完整源码"
  fi
else
  for p in "${INCLUDE_PATHS[@]}"; do
    [ -e "$SOURCE_ROOT/$p" ] || die "发布包不完整，缺少 $p"
  done
  if ! tar -C "$SOURCE_ROOT" -cf - "${INCLUDE_PATHS[@]}" 2>"$TMP_WORK/snapshot.err" | tar -xf - -C "$NEW_APP"; then
    die "复制发布包源码快照失败: $(head -n 3 "$TMP_WORK/snapshot.err" 2>/dev/null | tr '\n' ' ')"
  fi
  [ -f "$SOURCE_ROOT/RELEASE-INFO" ] && cp -f "$SOURCE_ROOT/RELEASE-INFO" "$NEW_APP/RELEASE-INFO"
fi
# 防御性剔除：测试 CA 私钥、运行期目录与构建产物绝不进入安装快照。
rm -rf "$NEW_APP/docker/certs/test-ca.crt" "$NEW_APP/docker/certs/test-ca.key" "$NEW_APP/tmp" "$NEW_APP/.scratch" "$NEW_APP/tests"
rm -rf "$NEW_APP/src/connector/test" "$NEW_APP/web/test"
rm -rf "$NEW_APP/web/dist" "$NEW_APP/src/connector/dist" "$NEW_APP/src/connector/dist-package"
find "$NEW_APP" -type d \( -name node_modules -o -name .venv -o -name __pycache__ -o -name .pytest_cache \) -prune -exec rm -rf {} + 2>/dev/null || true
mkdir -p "$NEW_APP/tmp/certs" "$NEW_APP/tmp/logs"
if [ -d "$APP_DIR/tmp" ]; then
  cp -a "$APP_DIR/tmp/." "$NEW_APP/tmp/"
fi
APP_BACKUP=""
if [ -e "$APP_DIR" ]; then
  APP_BACKUP="$TARGET/.app.old.$$"
  mv "$APP_DIR" "$APP_BACKUP"
fi
if ! mv "$NEW_APP" "$APP_DIR"; then
  if [ -n "$APP_BACKUP" ] && [ -d "$APP_BACKUP" ]; then mv "$APP_BACKUP" "$APP_DIR" || true; fi
  die "切换安装快照失败: $APP_DIR"
fi
NEW_APP=""
if [ -n "$APP_BACKUP" ] && [ -d "$APP_BACKUP" ]; then rm -rf "$APP_BACKUP"; fi
APP_BACKUP=""
ok "安装文件已就绪: $APP_DIR"

CERTS_DIR="$APP_DIR/tmp/certs"
CENTER_CERT_FILE="$CERTS_DIR/center.crt"
CENTER_KEY_FILE="$CERTS_DIR/center.key"
CA_CERT_FILE="$CERTS_DIR/ca.crt"
CA_KEY_FILE="$CERTS_DIR/ca.key"
GENERATED_CA_ONLY="$APP_DIR/docker/compose.ca-only.generated.yaml"
mkdir -p "$CERTS_DIR" "$APP_DIR/tmp/logs"

# Compose 覆盖文件尽早就绪：即使后续证书步骤失败，已有部署仍可通过 center.sh 管理/诊断。
if [ "$EFFECTIVE_ISSUANCE" = "1" ]; then
  rm -f "$GENERATED_CA_ONLY"
else
  cat >"$GENERATED_CA_ONLY" <<'EOF'
# 由安装器自动生成：不启用连接器证书签发时使用。
# 基础 compose 已把部署 CA 证书只读挂载到 /certs/ca.crt；这里只让它作为 CONNECTOR_CA_CERT_FILE
# 供 GET /api/v1/ca 与中心身份推导使用，并显式清空 CA 私钥路径（不挂载 CA 私钥）。
# 请勿手工修改；重新运行安装器会覆盖本文件。
services:
  center:
    environment:
      CONNECTOR_CA_CERT_FILE: /certs/ca.crt
      CONNECTOR_CA_KEY_FILE: ""
EOF
  chmod 0644 "$GENERATED_CA_ONLY"
fi
if [ "$EFFECTIVE_ISSUANCE" = "1" ]; then
  log "连接器证书签发：启用（稍后只读挂载 CA 私钥进中心）"
else
  log "连接器证书签发：关闭（仅提供部署 CA 证书，/api/v1/ca 可用；不挂载 CA 私钥）"
fi

# ---------------------------------------------------------------------------
# 2. 生成/校验证书与 CA (TLS 模式: ${EFFECTIVE_TLS_MODE})
# ---------------------------------------------------------------------------
log "准备部署 CA 与中心 TLS 证书（TLS 模式: ${EFFECTIVE_TLS_MODE}）"
FORCE_CERT_REISSUE=0
if [ "$EFFECTIVE_FORCE_CERTS" = "1" ]; then FORCE_CERT_REISSUE=1; fi
if [ "$HAD_EXISTING" -eq 1 ]; then
  if [ -n "$EX_ACCESS_HOST" ] && [ "$EX_ACCESS_HOST" != "$ACCESS_HOST" ]; then FORCE_CERT_REISSUE=1; fi
  if [ -n "$EX_TLS_MODE" ] && [ "$EX_TLS_MODE" != "$EFFECTIVE_TLS_MODE" ]; then FORCE_CERT_REISSUE=1; fi
fi

run_gen_certs() {
  local ca_src="$1" ca_key_src="$2" force="$3"
  local -a gen_env=(env -u CENTER_EXTRA_SAN_DNS -u CENTER_EXTRA_SAN_IPS -u EXTRA_SAN_IPS -u FEEDSTOCK_CA_CERT -u FEEDSTOCK_CA_KEY -u CERT_DIR)
  local extra_dns="$DEFAULT_CENTER_EXTRA_SAN_DOMAIN"
  local extra_ips="$CENTER_EXTRA_SAN_IPS_VALUE"
  gen_env+=("FEEDSTOCK_CA_CERT=$ca_src" "FEEDSTOCK_CA_KEY=$ca_key_src")
  if [ "$HOST_KIND" = "dns" ]; then
    if [ "$ACCESS_HOST" != "localhost" ] && [ "$ACCESS_HOST" != "$DEFAULT_CENTER_EXTRA_SAN_DOMAIN" ]; then
      extra_dns="${extra_dns},${ACCESS_HOST}"
    fi
  else
    if [ "$ACCESS_HOST" != "127.0.0.1" ]; then
      if [ -n "$extra_ips" ]; then extra_ips="${extra_ips},${ACCESS_HOST}"; else extra_ips="$ACCESS_HOST"; fi
    fi
  fi
  gen_env+=("CENTER_EXTRA_SAN_DNS=$extra_dns")
  [ -n "$extra_ips" ] && gen_env+=("CENTER_EXTRA_SAN_IPS=$extra_ips")
  local -a args=(--dir "$CERTS_DIR")
  [ "$force" -eq 1 ] && args+=(--force)
  if ! "${gen_env[@]}" bash "$APP_DIR/scripts/gen-certs.sh" "${args[@]}" >"$TMP_WORK/gen-certs.log" 2>&1; then
    printf '%s\n' "gen-certs 输出（已脱敏）：" >&2
    redact_stream <"$TMP_WORK/gen-certs.log" | tail -n 20 >&2 || true
    die "证书生成失败；请检查 CA 材料、访问主机 ${ACCESS_HOST} 与 $CERTS_DIR 权限"
  fi
  rm -f "$CERTS_DIR/connector.crt" "$CERTS_DIR/connector.key"
}

TLS_MODE_FOR_CERTS="$EFFECTIVE_TLS_MODE"
if [ "$TLS_MODE_FOR_CERTS" = "self-signed" ]; then
  REUSE_CA=0
  if [ -s "$CA_CERT_FILE" ] && [ -s "$CA_KEY_FILE" ] && private_key_readable "$CA_KEY_FILE" && key_matches_cert "$CA_CERT_FILE" "$CA_KEY_FILE" && is_deploy_ca_cert "$CA_CERT_FILE"; then
    REUSE_CA=1
  fi
  if [ "$REUSE_CA" -eq 0 ]; then
    if [ -s "$CA_CERT_FILE" ] && is_test_ca_cert "$CA_CERT_FILE"; then
      die "现有 $CA_CERT_FILE 是仓库固定测试 CA；请删除 $CERTS_DIR 后重新运行安装器以生成部署独占 CA"
    fi
    if [ "$HAD_EXISTING" -eq 1 ] && [ "$EX_TLS_MODE" = "self-signed" ]; then
      warn "未找到可用的部署 CA 材料，将生成新的部署 CA；已信任旧 CA 的客户端需重新安装信任"
    elif [ "$HAD_EXISTING" -eq 1 ]; then
      warn "TLS 模式已切换为 self-signed；将生成新的部署 CA，客户端需重新安装信任"
    fi
    mkdir -p "$TMP_WORK/ca"
    cat >"$TMP_WORK/ca/ca.cnf" <<'EOF'
[req]
distinguished_name = dn
x509_extensions = v3_ca
prompt = no
[dn]
CN = feedstock Deployment CA
O = feedstock
OU = Linux Deployment
[v3_ca]
basicConstraints = critical,CA:TRUE,pathlen:0
keyUsage = critical,keyCertSign,cRLSign
subjectKeyIdentifier = hash
authorityKeyIdentifier = keyid:always
EOF
    openssl genrsa -out "$TMP_WORK/ca/ca.key" 3072 >/dev/null 2>&1 || die "生成部署 CA 私钥失败（openssl genrsa）"
    openssl req -x509 -new -key "$TMP_WORK/ca/ca.key" -sha256 -days 3650 -config "$TMP_WORK/ca/ca.cnf" -out "$TMP_WORK/ca/ca.crt" >/dev/null 2>&1 || die "生成部署 CA 证书失败（openssl req）"
    validate_ca_file "$TMP_WORK/ca/ca.crt" "新生成的部署 CA 证书"
    key_matches_cert "$TMP_WORK/ca/ca.crt" "$TMP_WORK/ca/ca.key" || die "新生成的部署 CA 证书与私钥不匹配"
    cp -f "$TMP_WORK/ca/ca.crt" "$TMP_WORK/deploy-ca.crt"
    cp -f "$TMP_WORK/ca/ca.key" "$TMP_WORK/deploy-ca.key"
    run_gen_certs "$TMP_WORK/deploy-ca.crt" "$TMP_WORK/deploy-ca.key" "$FORCE_CERT_REISSUE"
    ok "已生成部署独占 CA 并签发中心证书"
  else
    validate_ca_file "$CA_CERT_FILE" "现有部署 CA 证书"
    run_gen_certs "$CA_CERT_FILE" "$CA_KEY_FILE" "$FORCE_CERT_REISSUE"
    ok "复用部署 CA 并签发/复用中心证书"
  fi
  [ -s "$CA_CERT_FILE" ] && [ -s "$CA_KEY_FILE" ] || die "部署 CA 材料生成不完整: $CA_CERT_FILE / $CA_KEY_FILE"
else
  # 组织 CA 模式。
  ORG_CA_SRC=""
  if [ -n "$EFFECTIVE_CA_CERT" ]; then
    ORG_CA_SRC="$EFFECTIVE_CA_CERT"
  elif [ -s "$CA_CERT_FILE" ] && [ "$HAD_EXISTING" -eq 1 ] && [ "$EX_TLS_MODE" = "org-ca" ]; then
    ORG_CA_SRC="$CA_CERT_FILE"
  else
    die "TLS 模式 org-ca 需要 --ca-cert（组织 CA 证书/信任链；已有安装可留空沿用现有材料）"
  fi
  validate_ca_file "$ORG_CA_SRC" "组织 CA 证书"
  ORG_CA_KEY_SRC=""
  if [ -n "$EFFECTIVE_CA_KEY" ]; then
    private_key_readable "$EFFECTIVE_CA_KEY" || die "组织 CA 私钥无法读取或已加密（不支持口令保护）: $EFFECTIVE_CA_KEY"
    key_matches_cert "$ORG_CA_SRC" "$EFFECTIVE_CA_KEY" || die "组织 CA 私钥与组织 CA 证书首张不匹配: $EFFECTIVE_CA_KEY"
    ORG_CA_KEY_SRC="$EFFECTIVE_CA_KEY"
  elif [ -s "$CA_KEY_FILE" ] && [ "$HAD_EXISTING" -eq 1 ] && [ "$EX_TLS_MODE" = "org-ca" ] && key_matches_cert "$ORG_CA_SRC" "$CA_KEY_FILE"; then
    ORG_CA_KEY_SRC="$CA_KEY_FILE"
  fi

  CENTER_PROVIDED=0
  if [ -n "$EFFECTIVE_TLS_CERT" ] || [ -n "$EFFECTIVE_TLS_KEY" ]; then
    if [ "$EFFECTIVE_FORCE_CERTS" = "1" ]; then
      die "已提供预签中心证书（--tls-cert/--tls-key）时不能 --force-certs；请由组织 CA 重新签发后再安装"
    fi
    verify_center_pair "$ORG_CA_SRC" "$EFFECTIVE_TLS_CERT" "$EFFECTIVE_TLS_KEY" "提供的中心 TLS 证书"
    mkdir -p "$CERTS_DIR"
    cp -f "$EFFECTIVE_TLS_CERT" "$CENTER_CERT_FILE"
    cp -f "$EFFECTIVE_TLS_KEY" "$CENTER_KEY_FILE"
    CENTER_PROVIDED=1
  fi

  if [ "$CENTER_PROVIDED" -eq 0 ]; then
    if [ -n "$ORG_CA_KEY_SRC" ]; then
      run_gen_certs "$ORG_CA_SRC" "$ORG_CA_KEY_SRC" "$FORCE_CERT_REISSUE"
      ok "已用组织 CA 签发/复用中心证书"
    elif [ "$HAD_EXISTING" -eq 1 ] && [ "$EX_TLS_MODE" = "org-ca" ] && [ -s "$CENTER_CERT_FILE" ] && [ -s "$CENTER_KEY_FILE" ]; then
      verify_center_pair "$ORG_CA_SRC" "$CENTER_CERT_FILE" "$CENTER_KEY_FILE" "现有中心 TLS 证书"
      ok "复用现有中心 TLS 证书（组织 CA，无 CA 私钥）"
    else
      die "组织 CA 未提供 CA 私钥时需要 --tls-cert 与 --tls-key（或已有安装的中心证书）"
    fi
  else
    ok "已安装预签发的中心 TLS 证书"
  fi

  # 同步组织 CA 证书到运行时目录；CA 私钥仅在可用时保留（不启用签发时权限 0600 且不挂载）。
  if [ "$(readlink -f "$ORG_CA_SRC")" != "$(readlink -f "$CA_CERT_FILE")" ]; then
    install -m 0644 "$ORG_CA_SRC" "$CA_CERT_FILE"
  fi
  if [ -n "$ORG_CA_KEY_SRC" ]; then
    if [ "$(readlink -f "$ORG_CA_KEY_SRC")" != "$(readlink -f "$CA_KEY_FILE")" ]; then
      install -m 0640 "$ORG_CA_KEY_SRC" "$CA_KEY_FILE"
    fi
  else
    rm -f "$CA_KEY_FILE"
  fi
  rm -f "$CERTS_DIR/connector.crt" "$CERTS_DIR/connector.key"
fi

# 最终证书/CA 校验。
[ -s "$CA_CERT_FILE" ] || die "部署 CA 证书缺失: $CA_CERT_FILE"
validate_ca_file "$CA_CERT_FILE" "部署 CA 证书"
verify_center_pair "$CA_CERT_FILE" "$CENTER_CERT_FILE" "$CENTER_KEY_FILE" "中心 TLS 证书"
if [ "$EFFECTIVE_ISSUANCE" = "1" ]; then
  if [ ! -s "$CA_KEY_FILE" ] || ! private_key_readable "$CA_KEY_FILE" || ! key_matches_cert "$CA_CERT_FILE" "$CA_KEY_FILE"; then
    die "启用连接器证书签发需要与部署 CA 证书匹配且可读的 CA 私钥（$CA_KEY_FILE）；未提供时请使用 --issuance off"
  fi
fi
CA_FINGERPRINT="$(cert_fingerprint "$CA_CERT_FILE")"
[[ "$CA_FINGERPRINT" =~ ^[a-f0-9]{64}$ ]] || die "无法计算部署 CA 指纹（DER SHA-256）"
if [ -s "$CA_KEY_FILE" ] && ! key_matches_cert "$CA_CERT_FILE" "$CA_KEY_FILE"; then
  die "部署 CA 私钥与证书不匹配: $CA_KEY_FILE"
fi

# 证书目录与私钥权限收紧：目录 0750、证书 0644、center.key 0640、CA 私钥按签发开关 0640/0600。
mkdir -p "$CERTS_DIR"
if ! chgrp "$HOST_GID" "$CERTS_DIR" 2>/dev/null; then
  die "无法将证书目录属组设为 HOST_GID=${HOST_GID}: $CERTS_DIR（请确认当前用户有权限）"
fi
chmod 0750 "$CERTS_DIR"
chgrp "$HOST_GID" "$CENTER_KEY_FILE" 2>/dev/null || die "无法设置中心私钥属组: $CENTER_KEY_FILE"
chmod 0640 "$CENTER_KEY_FILE"
chmod 0644 "$CA_CERT_FILE" "$CENTER_CERT_FILE"
if [ -s "$CA_KEY_FILE" ]; then
  chgrp "$HOST_GID" "$CA_KEY_FILE" 2>/dev/null || die "无法设置 CA 私钥属组: $CA_KEY_FILE"
  if [ "$EFFECTIVE_ISSUANCE" = "1" ]; then chmod 0640 "$CA_KEY_FILE"; else chmod 0600 "$CA_KEY_FILE"; fi
fi
rm -f "$CERTS_DIR/connector.crt" "$CERTS_DIR/connector.key"
ok "证书就绪：CA 指纹 ${CA_FINGERPRINT}（DER SHA-256 小写 hex）"

# 持久化工作目录（升级保留；仅 center.sh down --volumes 会删除）。
prepare_data_dirs() {
  mkdir -p "$DATA_DIR" "$CENTER_DATA_DIR" "$CENTER_POSTGRES_DATA_DIR" || die "无法创建数据目录: $DATA_DIR"
  chmod 0700 "$DATA_DIR" || die "无法设置数据目录权限: $DATA_DIR"
  if [ "$HOST_UID" -eq 0 ]; then
    chown "$CENTER_DB_UID:$CENTER_DB_GID" "$CENTER_POSTGRES_DATA_DIR" || die "无法设置数据库目录属主: $CENTER_POSTGRES_DATA_DIR"
    chmod 0700 "$CENTER_POSTGRES_DATA_DIR"
    chown 0:0 "$CENTER_DATA_DIR" || die "无法设置中心数据目录属主: $CENTER_DATA_DIR"
    chmod 0770 "$CENTER_DATA_DIR"
  else
    chown "$HOST_UID:$HOST_GID" "$CENTER_POSTGRES_DATA_DIR" "$CENTER_DATA_DIR" 2>/dev/null || true
    chmod 0700 "$CENTER_POSTGRES_DATA_DIR"
    chmod 0700 "$CENTER_DATA_DIR"
  fi
  [ -w "$CENTER_DATA_DIR" ] || die "数据目录不可写: $CENTER_DATA_DIR（请检查权限）"
}
prepare_data_dirs

# ---------------------------------------------------------------------------
# 3. 运行期 env、状态与 Compose 覆盖文件
# ---------------------------------------------------------------------------
# 保留已有 center.env 中非受管键（例如用户自定义的构建镜像源）。
MANAGED_KEYS_RE='^(COMPOSE_PROJECT_NAME|COMPOSE_NETWORK|CENTER_PORT|WEB_ORIGIN|HOST_UID|HOST_GID|CENTER_APP_UID|CENTER_DB_UID|CENTER_DB_GID|CENTER_DATA_DIR|CENTER_POSTGRES_DATA_DIR|CENTER_IMAGE|EMBEDDING_IMAGE|DB_IMAGE|APP_COMMIT|JWT_SECRET|ADMIN_USERNAME|ADMIN_INITIAL_PASSWORD|ADMIN_PASSWORD_FILE|POSTGRES_USER|POSTGRES_PASSWORD|POSTGRES_DB|DATABASE_URL|EMBEDDING_URL|CONNECTOR_CA_CERT_FILE|CONNECTOR_CA_KEY_FILE|CONNECTOR_CA_CERT_HOST_FILE|CONNECTOR_CA_KEY_HOST_FILE|CONNECTOR_CERT_TTL|CONNECTOR_CERT_ALLOWED_DOMAINS|CONNECTOR_CERT_ALLOWED_CIDRS|CONNECTOR_CERT_MAX_SANS)='
UNKNOWN_ENV_LINES=""
if [ -f "$TARGET/center.env" ]; then
  UNKNOWN_ENV_LINES="$(grep -E '^[A-Za-z_][A-Za-z0-9_]*=' "$TARGET/center.env" 2>/dev/null | grep -Ev "$MANAGED_KEYS_RE" || true)"
fi

write_center_env() {
  {
    printf '# feedstock 中心运行期环境变量（由 scripts/install-center.sh 生成；权限 0600；请勿提交/外传）。\n'
    printf '# 包含 JWT/数据库/可选初始密码等秘密；修改后重跑安装器或 <安装目录>/center.sh up。\n'
    printf 'COMPOSE_PROJECT_NAME=%s\n' "$(env_quote "$EFFECTIVE_PROJECT")"
    printf 'COMPOSE_NETWORK=%s\n' "$(env_quote "$NETWORK_NAME")"
    printf 'CENTER_PORT=%s\n' "$(env_quote "$CENTER_PORT")"
    printf 'WEB_ORIGIN=%s\n' "$(env_quote "$WEB_ORIGIN")"
    printf 'HOST_UID=%s\n' "$(env_quote "$HOST_UID")"
    printf 'HOST_GID=%s\n' "$(env_quote "$HOST_GID")"
    printf 'CENTER_APP_UID=%s\n' "$(env_quote "$CENTER_APP_UID")"
    printf 'CENTER_DB_UID=%s\n' "$(env_quote "$CENTER_DB_UID")"
    printf 'CENTER_DB_GID=%s\n' "$(env_quote "$CENTER_DB_GID")"
    printf 'CENTER_DATA_DIR=%s\n' "$(env_quote "$CENTER_DATA_DIR")"
    printf 'CENTER_POSTGRES_DATA_DIR=%s\n' "$(env_quote "$CENTER_POSTGRES_DATA_DIR")"
    printf 'CENTER_IMAGE=%s\n' "$(env_quote "$CENTER_IMAGE")"
    printf 'EMBEDDING_IMAGE=%s\n' "$(env_quote "$EMBEDDING_IMAGE")"
    printf 'DB_IMAGE=%s\n' "$(env_quote "$DB_IMAGE")"
    printf 'APP_COMMIT=%s\n' "$(env_quote "$SOURCE_COMMIT")"
    printf 'JWT_SECRET=%s\n' "$(env_quote "$JWT_SECRET_VALUE")"
    printf 'ADMIN_USERNAME=%s\n' "$(env_quote "$ADMIN_USERNAME")"
    printf 'ADMIN_INITIAL_PASSWORD=%s\n' "$(env_quote "$ADMIN_PASSWORD_VALUE")"
    printf 'ADMIN_PASSWORD_FILE=%s\n' "$(env_quote "/data/admin-initial-password")"
    printf 'POSTGRES_USER=%s\n' "$(env_quote "feedstock")"
    printf 'POSTGRES_PASSWORD=%s\n' "$(env_quote "$DB_PASSWORD_VALUE")"
    printf 'POSTGRES_DB=%s\n' "$(env_quote "feedstock")"
    printf 'DATABASE_URL=%s\n' "$(env_quote "postgres://feedstock:${DB_PASSWORD_VALUE}@db:5432/feedstock?sslmode=disable")"
    printf 'EMBEDDING_URL=%s\n' "$(env_quote "http://embedding:8080")"
    printf 'CONNECTOR_CERT_TTL=%s\n' "$(env_quote "$CERT_TTL")"
    printf 'CONNECTOR_CERT_ALLOWED_DOMAINS=%s\n' "$(env_quote "$ALLOWED_DOMAINS")"
    printf 'CONNECTOR_CERT_ALLOWED_CIDRS=%s\n' "$(env_quote "$ALLOWED_CIDRS")"
    printf 'CONNECTOR_CERT_MAX_SANS=%s\n' "$(env_quote "$MAX_SANS")"
    if [ "$EFFECTIVE_ISSUANCE" = "1" ]; then
      printf 'CONNECTOR_CA_CERT_HOST_FILE=%s\n' "$(env_quote "$CA_CERT_FILE")"
      printf 'CONNECTOR_CA_KEY_HOST_FILE=%s\n' "$(env_quote "$CA_KEY_FILE")"
    fi
    if [ -n "$UNKNOWN_ENV_LINES" ]; then
      printf '%s\n' "$UNKNOWN_ENV_LINES"
    fi
  } | write_atomic "$TARGET/center.env" 0600
  chmod 0600 "$TARGET/center.env"
}

INSTALLED_AT_VALUE="${EX_INSTALLED_AT:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"
TRUST_STORE_STATE="${EX_CA_TRUST_STORE:-}"
TRUST_INFO_STATE="${EX_CA_TRUST_STATE:-}"
TRUST_SUMMARY=""
write_install_state() {
  local now
  now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  {
    printf '# feedstock 中心安装状态（非秘密；由 scripts/install-center.sh 生成/更新；请勿提交）。\n'
    printf 'INSTALL_FORMAT=1\n'
    printf 'INSTALL_DIR=%s\n' "$(env_quote "$TARGET")"
    printf 'PROJECT_NAME=%s\n' "$(env_quote "$EFFECTIVE_PROJECT")"
    printf 'COMPOSE_NETWORK=%s\n' "$(env_quote "$NETWORK_NAME")"
    printf 'CENTER_PORT=%s\n' "$(env_quote "$CENTER_PORT")"
    printf 'ACCESS_HOST=%s\n' "$(env_quote "$ACCESS_HOST")"
    printf 'ACCESS_HOST_KIND=%s\n' "$(env_quote "$HOST_KIND")"
    printf 'WEB_ORIGIN=%s\n' "$(env_quote "$WEB_ORIGIN")"
    printf 'DATA_DIR=%s\n' "$(env_quote "$DATA_DIR")"
    printf 'CENTER_DATA_DIR=%s\n' "$(env_quote "$CENTER_DATA_DIR")"
    printf 'CENTER_POSTGRES_DATA_DIR=%s\n' "$(env_quote "$CENTER_POSTGRES_DATA_DIR")"
    printf 'HOST_UID=%s\n' "$(env_quote "$HOST_UID")"
    printf 'HOST_GID=%s\n' "$(env_quote "$HOST_GID")"
    printf 'TLS_MODE=%s\n' "$(env_quote "$EFFECTIVE_TLS_MODE")"
    printf 'ISSUANCE_ENABLED=%s\n' "$(env_quote "$EFFECTIVE_ISSUANCE")"
    printf 'ALLOWED_DOMAINS=%s\n' "$(env_quote "$ALLOWED_DOMAINS")"
    printf 'ALLOWED_CIDRS=%s\n' "$(env_quote "$ALLOWED_CIDRS")"
    printf 'CENTER_EXTRA_SAN_IPS=%s\n' "$(env_quote "$CENTER_EXTRA_SAN_IPS_VALUE")"
    printf 'CONNECTOR_CERT_TTL=%s\n' "$(env_quote "$CERT_TTL")"
    printf 'CONNECTOR_CERT_MAX_SANS=%s\n' "$(env_quote "$MAX_SANS")"
    printf 'CA_FINGERPRINT=%s\n' "$(env_quote "${CA_FINGERPRINT:-${EX_CA_FINGERPRINT:-}}")"
    printf 'CA_TRUST_STATE=%s\n' "$(env_quote "$TRUST_INFO_STATE")"
    printf 'CA_TRUST_STORE=%s\n' "$(env_quote "$TRUST_STORE_STATE")"
    printf 'IMAGE_SOURCE=%s\n' "$(env_quote "$IMAGE_SOURCE")"
    printf 'SOURCE_VERSION=%s\n' "$(env_quote "$SOURCE_VERSION")"
    printf 'SOURCE_APP_VERSION=%s\n' "$(env_quote "$SOURCE_APP_VERSION")"
    printf 'SOURCE_COMMIT=%s\n' "$(env_quote "$SOURCE_COMMIT")"
    printf 'INSTALLED_AT=%s\n' "$(env_quote "$INSTALLED_AT_VALUE")"
    printf 'UPDATED_AT=%s\n' "$(env_quote "$now")"
  } | write_atomic "$TARGET/install.env" 0644
  chmod 0644 "$TARGET/install.env"
}

write_center_env
write_install_state
[ "$(stat -c %a "$TARGET/center.env" 2>/dev/null || true)" = "600" ] || die "center.env 权限未收紧为 0600: $TARGET/center.env"
[ "$(stat -c %a "$CERTS_DIR" 2>/dev/null || true)" = "750" ] || die "证书目录权限未收紧为 0750: $CERTS_DIR"

# 生成管理入口 center.sh（自包含；读取本目录 install.env/center.env；不打印秘密）。
write_center_script() {
  cat >"$TARGET/center.sh" <<'CENTER_SH_EOF'
#!/usr/bin/env bash
# feedstock 中心部署管理入口（由 scripts/install-center.sh 在安装目录生成）。
# 读取本目录 install.env / center.env；不打印秘密（read-password 除外，需显式调用）。
set -euo pipefail

INSTALL_DIR="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}" 2>/dev/null || printf '%s' "${BASH_SOURCE[0]}")")" && pwd -P)"
APP_DIR="$INSTALL_DIR/app"
CERT_DIR="$APP_DIR/tmp/certs"
ENV_FILE="$INSTALL_DIR/center.env"
STATE_FILE="$INSTALL_DIR/install.env"
LOG_DIR="$APP_DIR/tmp/logs"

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

[ -f "$STATE_FILE" ] || die "不是有效的 feedstock 中心安装目录（缺少 install.env）: $INSTALL_DIR"
[ -f "$ENV_FILE" ] || die "缺少运行期 env 文件: $ENV_FILE"
[ -d "$APP_DIR" ] || die "缺少安装快照目录: $APP_DIR"

FORMAT="$(env_file_get "$STATE_FILE" INSTALL_FORMAT)"
[ "$FORMAT" = "1" ] || die "安装状态格式不支持: $STATE_FILE"

PROJECT_NAME="$(env_file_get "$STATE_FILE" PROJECT_NAME)"
NETWORK_NAME="$(env_file_get "$STATE_FILE" COMPOSE_NETWORK)"
CENTER_PORT="$(env_file_get "$STATE_FILE" CENTER_PORT)"
ACCESS_HOST="$(env_file_get "$STATE_FILE" ACCESS_HOST)"
ACCESS_HOST_KIND="$(env_file_get "$STATE_FILE" ACCESS_HOST_KIND)"
WEB_ORIGIN="$(env_file_get "$STATE_FILE" WEB_ORIGIN)"
DATA_DIR="$(env_file_get "$STATE_FILE" DATA_DIR)"
CENTER_DATA_DIR="$(env_file_get "$STATE_FILE" CENTER_DATA_DIR)"
CENTER_POSTGRES_DATA_DIR="$(env_file_get "$STATE_FILE" CENTER_POSTGRES_DATA_DIR)"
if [ -z "$DATA_DIR" ]; then DATA_DIR="$INSTALL_DIR/data"; fi
CENTER_DATA_DIR="${CENTER_DATA_DIR:-$DATA_DIR/center}"
CENTER_POSTGRES_DATA_DIR="${CENTER_POSTGRES_DATA_DIR:-$DATA_DIR/postgres}"
TLS_MODE="$(env_file_get "$STATE_FILE" TLS_MODE)"
ISSUANCE_ENABLED="$(env_file_get "$STATE_FILE" ISSUANCE_ENABLED)"
CA_FINGERPRINT="$(env_file_get "$STATE_FILE" CA_FINGERPRINT)"
CA_TRUST_STORE="$(env_file_get "$STATE_FILE" CA_TRUST_STORE)"
CA_TRUST_STATE="$(env_file_get "$STATE_FILE" CA_TRUST_STATE)"
SOURCE_VERSION="$(env_file_get "$STATE_FILE" SOURCE_VERSION)"
SOURCE_APP_VERSION="$(env_file_get "$STATE_FILE" SOURCE_APP_VERSION)"
SOURCE_COMMIT="$(env_file_get "$STATE_FILE" SOURCE_COMMIT)"
CENTER_EXTRA_SAN_IPS="$(env_file_get "$STATE_FILE" CENTER_EXTRA_SAN_IPS)"
IMAGE_SOURCE="$(env_file_get "$STATE_FILE" IMAGE_SOURCE)"
ADMIN_USERNAME="$(env_file_get "$ENV_FILE" ADMIN_USERNAME)"
PUBLIC_CA_URL="${WEB_ORIGIN}/api/v1/ca"
CA_CERT_FILE="$CERT_DIR/ca.crt"
CENTER_CERT_FILE="$CERT_DIR/center.crt"

[ -n "$PROJECT_NAME" ] || die "install.env 缺少 PROJECT_NAME"
[ -n "$CENTER_PORT" ] || die "install.env 缺少 CENTER_PORT"
[ -n "$ACCESS_HOST" ] || die "install.env 缺少 ACCESS_HOST"
[ -n "$WEB_ORIGIN" ] || die "install.env 缺少 WEB_ORIGIN"
[ -n "$ACCESS_HOST_KIND" ] || ACCESS_HOST_KIND="$( [[ "$ACCESS_HOST" == *:* ]] && printf ip || printf dns )"

host_url() { if [[ "$1" == *:* ]]; then printf '[%s]' "$1"; else printf '%s' "$1"; fi; }
HOST_URL="$(host_url "$ACCESS_HOST")"

COMPOSE_BASE="$APP_DIR/docker/compose.yaml"
COMPOSE_HOST_DATA="$APP_DIR/docker/compose.host-data.yaml"
COMPOSE_CA_ONLY="$APP_DIR/docker/compose.ca-only.generated.yaml"
COMPOSE_CONNECTOR_CA="$APP_DIR/docker/compose.connector-ca.yaml"
[ -f "$COMPOSE_BASE" ] || die "缺少 Compose 基础文件: $COMPOSE_BASE"
[ -f "$COMPOSE_HOST_DATA" ] || die "缺少 Compose 数据目录覆盖文件: $COMPOSE_HOST_DATA（请重跑安装器）"
if [ "$ISSUANCE_ENABLED" = "1" ]; then
  [ -f "$COMPOSE_CONNECTOR_CA" ] || die "缺少 Compose 覆盖文件: $COMPOSE_CONNECTOR_CA"
  COMPOSE_ARGS=(-f "$COMPOSE_BASE" -f "$COMPOSE_CONNECTOR_CA" -f "$COMPOSE_HOST_DATA")
else
  [ -f "$COMPOSE_CA_ONLY" ] || die "缺少生成的 CA 覆盖文件: $COMPOSE_CA_ONLY（请重跑安装器）"
  COMPOSE_ARGS=(-f "$COMPOSE_BASE" -f "$COMPOSE_CA_ONLY" -f "$COMPOSE_HOST_DATA")
fi

MANAGED_UNSET=(
  COMPOSE_PROJECT_NAME COMPOSE_NETWORK COMPOSE_FILE COMPOSE_PROFILES COMPOSE_ENV_FILES
  CENTER_PORT WEB_ORIGIN HOST_UID HOST_GID CENTER_APP_UID CENTER_DB_UID CENTER_DB_GID CENTER_DATA_DIR CENTER_POSTGRES_DATA_DIR CENTER_IMAGE EMBEDDING_IMAGE DB_IMAGE JWT_SECRET ADMIN_USERNAME
  ADMIN_INITIAL_PASSWORD ADMIN_PASSWORD_FILE POSTGRES_USER POSTGRES_PASSWORD POSTGRES_DB DATABASE_URL
  EMBEDDING_URL CONNECTOR_CA_CERT_FILE CONNECTOR_CA_KEY_FILE CONNECTOR_CA_CERT_HOST_FILE
  CONNECTOR_CA_KEY_HOST_FILE CONNECTOR_CERT_TTL CONNECTOR_CERT_ALLOWED_DOMAINS
  CONNECTOR_CERT_ALLOWED_CIDRS CONNECTOR_CERT_MAX_SANS
)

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
  local -a unsets=()
  local k
  for k in "${MANAGED_UNSET[@]}"; do unsets+=(-u "$k"); done
  env "${unsets[@]}" docker compose -p "$PROJECT_NAME" --env-file "$ENV_FILE" "${COMPOSE_ARGS[@]}" "$@"
}

curl_local_args() {
  CURL_ARGS=(--cacert "$CA_CERT_FILE")
  if [ "$ACCESS_HOST_KIND" = "ip" ]; then
    CURL_ARGS+=(--connect-to "${HOST_URL}:${CENTER_PORT}:127.0.0.1:${CENTER_PORT}")
  else
    CURL_ARGS+=(--resolve "${ACCESS_HOST}:${CENTER_PORT}:127.0.0.1")
  fi
}

health_ok() {
  [ -s "$CA_CERT_FILE" ] || return 1
  curl_local_args
  curl -fsS --max-time 5 "${CURL_ARGS[@]}" "https://${HOST_URL}:${CENTER_PORT}/api/v1/health" >/dev/null 2>&1
}

wait_health() {
  local timeout="$1" start
  start=$SECONDS
  while [ $((SECONDS - start)) -lt "$timeout" ]; do
    if health_ok; then return 0; fi
    sleep 2
  done
  return 1
}

print_info() {
  printf 'feedstock 中心部署\n'
  printf '  安装目录   %s\n' "$INSTALL_DIR"
  printf '  应用版本   %s\n' "$SOURCE_APP_VERSION"
  printf '  发布版本   %s\n' "$SOURCE_VERSION"
  printf '  Commit     %s\n' "$SOURCE_COMMIT"
  printf '  访问地址   %s/\n' "$WEB_ORIGIN"
  printf '  访问主机   %s（%s）\n' "$ACCESS_HOST" "$ACCESS_HOST_KIND"
  printf '  默认域名   center.feedstock.internal（如需使用：在客户端 hosts 添加 "<中心IP> center.feedstock.internal"）\n'
  printf '  额外 SAN IP %s\n' "${CENTER_EXTRA_SAN_IPS:-（无）}"
  printf '  hosts 位置 Windows: C:\\Windows\\System32\\drivers\\etc\\hosts；Linux/macOS: /etc/hosts\n'
  printf '  Compose    project=%s network=%s port=%s\n' "$PROJECT_NAME" "$NETWORK_NAME" "$CENTER_PORT"
  printf '  数据目录   %s（升级保留；down --volumes 删除）\n' "$DATA_DIR"
  printf '  数据库目录 %s\n' "$CENTER_POSTGRES_DATA_DIR"
  printf '  中心数据   %s\n' "$CENTER_DATA_DIR"
  printf '  TLS 模式   %s\n' "$TLS_MODE"
  printf '  CA 证书    %s\n' "$CA_CERT_FILE"
  printf '  CA 指纹    %s（DER SHA-256 小写 hex）\n' "$CA_FINGERPRINT"
  printf '  公开 CA    %s\n' "$PUBLIC_CA_URL"
  printf '  证书签发   %s\n' "$([ "$ISSUANCE_ENABLED" = "1" ] && printf '已启用（CA 私钥只读挂载于 /certs/deploy-ca.key）' || printf '未启用（仅挂载 CA 证书；/api/v1/ca 可用）')"
  if [ "$CA_TRUST_STATE" = "installed" ] && [ -n "$CA_TRUST_STORE" ]; then
    printf '  系统信任   已安装: %s\n' "$CA_TRUST_STORE"
  elif [ "$CA_TRUST_STATE" = "trusted" ]; then
    printf '  系统信任   已受信任（%s）\n' "${CA_TRUST_STORE:-系统信任库}"
  elif [ "$CA_TRUST_STATE" = "skipped" ]; then
    printf '  系统信任   已跳过（未检查系统信任；已通过 --no-trust-system-ca 跳过；可手动导入 CA 或重跑安装器加 --trust-system-ca）\n'
  elif [ "$CA_TRUST_STATE" = "missing" ]; then
    printf '  系统信任   未检查（系统信任模式或无本地 CA 文件，跳过自动检查与安装）\n'
  else
    printf '  系统信任   未安装（可手动导入 CA 或重跑安装器加 --trust-system-ca）\n'
  fi
  printf '  管理员账号 %s\n' "${ADMIN_USERNAME:-admin}"
  printf '  初始密码   不在此打印；位置：%s/admin-initial-password（容器内 /data，0600）\n' "$CENTER_DATA_DIR"
  printf '             读取：%s read-password（显式调用；首次初始化有效；已有数据时以改密后密码为准）\n' "$INSTALL_DIR/center.sh"
  printf '  env 文件   %s（0600，含秘密，请勿外传）\n' "$ENV_FILE"
  printf '  管理命令   %s/center.sh status | up | down [--volumes] | logs | info | ca | read-password | --help\n' "$INSTALL_DIR"
  printf '  连接器提示 运行连接器 setup 时核对 CA 指纹 %s（或直接使用上面的 CA 文件）；不要仅凭下载成功就信任\n' "$CA_FINGERPRINT"
  printf '  文档       %s/app/docs/center-install.md\n' "$INSTALL_DIR"
}

print_help() {
  cat <<EOF
feedstock 中心部署管理入口（读取 $INSTALL_DIR 下的 install.env / center.env）

当前安装：
  访问地址:  $WEB_ORIGIN/
  Compose:   project=$PROJECT_NAME network=$NETWORK_NAME port=$CENTER_PORT
  CA 指纹:   $CA_FINGERPRINT
  CA 证书:   $CA_CERT_FILE
  公开 CA:   $PUBLIC_CA_URL
  证书签发:  $([ "$ISSUANCE_ENABLED" = "1" ] && printf '已启用' || printf '未启用（/api/v1/ca 可用）')
  管理员:    ${ADMIN_USERNAME:-admin}；初始密码不在此打印（见 read-password）

用法:
  ./center.sh <命令> [选项]

命令:
  status                         显示安装信息、健康检查、容器与数据目录状态（不健康时非零退出）
  info                           显示访问地址、CA 路径/指纹、公开 CA 地址、初始密码读取方式与管理命令
  ca                             输出 CA 证书路径、CA 指纹（DER SHA-256 小写 hex）与公开 CA 下载地址
  up [--no-build] [--timeout <秒>]   启动/重启；重建 center 容器以加载最新证书/配置；等待健康检查（--no-build 不重建镜像）
  down [--volumes]               停止并移除容器/网络；--volumes 同时删除数据目录（数据永久丢失）
  logs [--service center|db|embedding] [--lines <n>] [-f|--follow]   查看容器日志
  read-password                  显式读取初始密码（打印到 stdout；仅首次初始化有效；请勿记录/外传）
  help, --help                   显示本帮助

说明:
  - 升级/重建镜像：从仓库或新发布包重新运行 install-center.sh（同一安装目录）；
    默认重建镜像并保留数据目录、部署 CA、随机密钥与初始密码文件。
  - center 证书以单文件 bind mount 挂载，up/安装会重建 center 容器以加载最新证书（数据目录保留）。
  - down 默认保留数据目录 $DATA_DIR；down --volumes 才会删除数据库与 /data（不可恢复）。
  - 系统信任未就绪时，可手动导入 $CA_CERT_FILE，或重跑安装器加 --trust-system-ca。
  - 连接器 setup 应核对 CA 指纹 $CA_FINGERPRINT（或使用 $CA_CERT_FILE）；不要仅凭下载成功就信任。
  - 完整文档：$APP_DIR/docs/center-install.md
EOF
}

cmd_info() {
  print_info
}

cmd_ca() {
  printf 'CA_CERT=%s\n' "$CA_CERT_FILE"
  printf 'CA_FINGERPRINT=%s\n' "$CA_FINGERPRINT"
  printf 'PUBLIC_CA_URL=%s\n' "$PUBLIC_CA_URL"
}

cmd_status() {
  local healthy=0
  print_info
  printf '\n--- 健康检查 ---\n'
  if health_ok; then
    healthy=1
    ok "中心健康: ${WEB_ORIGIN}/api/v1/health"
    if curl -fsS --max-time 5 --cacert "$CA_CERT_FILE" "${WEB_ORIGIN}/api/v1/health" >/dev/null 2>&1; then
      ok "直接访问 ${WEB_ORIGIN}/api/v1/health 通过"
    else
      warn "本地健康检查通过，但从本机直接访问 ${WEB_ORIGIN} 未成功（请检查 DNS/网络/防火墙/端口映射）"
    fi
  else
    warn "中心不健康或未运行（${WEB_ORIGIN}）"
  fi
  printf '\n--- 容器（project=%s）---\n' "$PROJECT_NAME"
  docker ps --filter "label=com.docker.compose.project=${PROJECT_NAME}" --format "table {{.Names}}\t{{.Status}}\t{{.Ports}}" 2>/dev/null || true
  printf '\n--- 数据目录（project=%s）---\n' "$PROJECT_NAME"
  printf '  数据目录   %s\n' "$DATA_DIR"
  printf '  数据库目录 %s\n' "$CENTER_POSTGRES_DATA_DIR"
  printf '  中心数据   %s\n' "$CENTER_DATA_DIR"
  ls -ld "$DATA_DIR" "$CENTER_POSTGRES_DATA_DIR" "$CENTER_DATA_DIR" 2>/dev/null || true
  if [ "$healthy" -ne 1 ]; then
    printf '\n诊断：%s logs --service center --lines 100；或查看 %s/install-*.log\n' "$INSTALL_DIR/center.sh" "$LOG_DIR" >&2
    return 1
  fi
  return 0
}

cmd_up() {
  local build_flag="" timeout=300
  while [ $# -gt 0 ]; do
    case "$1" in
      --no-build) build_flag="--no-build"; shift ;;
      --timeout) timeout="${2:?--timeout 需要秒数}"; shift 2 ;;
      -h|--help) print_help; exit 0 ;;
      *) die "up 未知参数: $1（见 --help）" ;;
    esac
  done
  [[ "$timeout" =~ ^[0-9]+$ ]] && [ "$timeout" -ge 1 ] || die "--timeout 需为 1..3600 的秒数"
  if [ -z "$build_flag" ] && [ "$IMAGE_SOURCE" = "package" ]; then
    build_flag="--no-build"
  fi
  mkdir -p "$LOG_DIR"
  local logf="$LOG_DIR/center-up-$(date +%Y%m%d-%H%M%S).log"
  log "启动 Compose（project=${PROJECT_NAME}，${build_flag:-默认}）..."
  local -a up_args=(up -d)
  [ -n "$build_flag" ] && up_args+=("$build_flag")
  if ! compose "${up_args[@]}" 2>&1 | tee "$logf" >&2; then
    warn "Compose 启动失败；最近日志已保存: $logf"
    compose ps 2>&1 || true
    die "启动失败；请检查 $logf 与 $INSTALL_DIR/center.sh logs --service center"
  fi
  # 单文件 bind mount 不会随宿主机文件替换自动更新；重建 center 以加载最新证书/配置（数据目录保留）。
  if ! compose up -d --no-build --force-recreate --no-deps center 2>&1 | tee -a "$logf" >&2; then
    warn "重建 center 容器失败；最近日志已保存: $logf"
    compose ps 2>&1 || true
    die "重建 center 容器失败；请检查 $logf 与 $INSTALL_DIR/center.sh logs --service center"
  fi
  chmod 0600 "$logf" 2>/dev/null || true
  log "等待中心健康检查（最长 ${timeout}s）..."
  if ! wait_health "$timeout"; then
    warn "中心未在 ${timeout}s 内健康；容器状态："
    compose ps 2>&1 || true
    warn "最近日志（已脱敏）："
    compose logs --no-color --tail=40 center embedding db 2>&1 | tail -n 40 >&2 || true
    die "健康检查超时；请检查 $INSTALL_DIR/center.sh logs --service center --lines 100"
  fi
  ok "中心健康: ${WEB_ORIGIN}/api/v1/health"
  if curl -fsS --max-time 5 --cacert "$CA_CERT_FILE" "${WEB_ORIGIN}/api/v1/health" >/dev/null 2>&1; then
    ok "直接访问 ${WEB_ORIGIN}/api/v1/health 通过"
  else
    warn "本地健康检查通过，但从本机直接访问 ${WEB_ORIGIN} 未成功（请检查 DNS/网络/防火墙/端口映射）"
  fi
}

cmd_down() {
  local volumes=0
  while [ $# -gt 0 ]; do
    case "$1" in
      --volumes) volumes=1; shift ;;
      -h|--help) print_help; exit 0 ;;
      *) die "down 未知参数: $1（见 --help）" ;;
    esac
  done
  if [ "$volumes" -eq 1 ]; then
    warn "将删除数据目录（${CENTER_POSTGRES_DATA_DIR}、${CENTER_DATA_DIR}）：数据库、管理员与授权/审计数据永久丢失，不可恢复"
    compose down --remove-orphans -v
    local d
    for d in "$CENTER_POSTGRES_DATA_DIR" "$CENTER_DATA_DIR"; do
      case "$d" in
        "$INSTALL_DIR"/data/*) ;;
        *) die "拒绝删除不在安装目录 data/ 下的路径: $d" ;;
      esac
    done
    rm -rf -- "$CENTER_POSTGRES_DATA_DIR" "$CENTER_DATA_DIR"
    rmdir "$DATA_DIR" 2>/dev/null || true
  else
    compose down --remove-orphans
  fi
  ok "已停止；$([ "$volumes" -eq 1 ] && printf '数据目录已删除' || printf '数据目录保留')"
}

cmd_logs() {
  local service="center" lines="100" follow=0
  while [ $# -gt 0 ]; do
    case "$1" in
      --service) service="${2:?--service 需要服务名}"; shift 2 ;;
      --lines) lines="${2:?--lines 需要行数}"; shift 2 ;;
      -f|--follow) follow=1; shift ;;
      -h|--help) print_help; exit 0 ;;
      *) die "logs 未知参数: $1（见 --help）" ;;
    esac
  done
  case "$service" in center|db|embedding) ;; *) die "未知服务: $service（可选 center|db|embedding）" ;; esac
  [[ "$lines" =~ ^[0-9]+$ ]] || die "--lines 需为非负整数"
  local -a args=(logs --no-color --tail "$lines")
  [ "$follow" -eq 1 ] && args+=(-f)
  args+=("$service")
  compose "${args[@]}"
}

cmd_read_password() {
  local pw=""
  if compose ps -q center >/dev/null 2>&1; then
    pw="$(compose exec -T center sh -c 'cat /data/admin-initial-password 2>/dev/null' 2>/dev/null | tr -d '\r\n' || true)"
  fi
  if [ -z "$pw" ]; then
    pw="$(env_file_get "$ENV_FILE" ADMIN_INITIAL_PASSWORD)"
  fi
  [ -n "$pw" ] || die "未找到初始密码：初始密码只在首次初始化时写入 /data/admin-initial-password；已有数据时请使用已改密的管理员密码，或确认容器在运行"
  printf '以下为初始密码（仅首次初始化有效；请勿记录/外传）：\n' >&2
  printf '%s\n' "$pw"
}

cmd="${1:-help}"
if [ $# -gt 0 ]; then shift; fi
case "$cmd" in
  help|-h|--help) print_help ;;
  info) cmd_info "$@" ;;
  ca) cmd_ca "$@" ;;
  status) cmd_status "$@" ;;
  up) cmd_up "$@" ;;
  down) cmd_down "$@" ;;
  logs) cmd_logs "$@" ;;
  read-password) cmd_read_password "$@" ;;
  *) echo "未知命令: $cmd" >&2; print_help >&2; exit 2 ;;
esac
CENTER_SH_EOF
  chmod 0755 "$TARGET/center.sh"
}
write_center_script

# ---------------------------------------------------------------------------
# 4. 系统信任：检查已信任 -> 确认/安装 -> 复检（拒绝/失败不阻塞中心安装）
# ---------------------------------------------------------------------------
# 测试接缝（生产不设置）：CONNECTOR_CA_TRUST_ROOT 以临时根模拟系统路径；
# CONNECTOR_CA_TRUST_EUID 覆盖有效 UID，用于验证 root/普通用户分支。
# --- center trust test seam begin（tests/connector/test-center-ca-trust.sh 提取并 source 本段做隔离单测）---
CT_ROOT=""; CT_PLATFORM=""; CT_LABEL=""; CT_BUNDLE=""; CT_ANCHOR_DIR=""; CT_ANCHOR=""; CT_UPDATE_CMD=""
CT_STATUS=""; CT_DETAIL=""; CT_STORE=""; CT_MANUAL=""
CT_INSTALL_RESULT=""; CT_INSTALL_MSG=""
TRUST_ACTION=""; TRUST_SUMMARY=""; TRUST_INFO_STATE=""

center_trust_root() {
  local r="${CONNECTOR_CA_TRUST_ROOT:-}"
  while [ -n "$r" ] && [ "${r%/}" != "$r" ]; do r="${r%/}"; done
  printf '%s' "$r"
}
center_trust_uid() {
  printf '%s' "${CONNECTOR_CA_TRUST_EUID:-${EUID:-$(id -u 2>/dev/null || printf '0')}}"
}
center_trust_first_cert() {
  local file="${1:-}"
  [ -f "$file" ] && [ -r "$file" ] || return 0
  awk '{ gsub(/\r$/, "") } /^-----BEGIN CERTIFICATE-----$/ { f = 1 } f { print } f && /^-----END CERTIFICATE-----$/ { exit }' "$file" 2>/dev/null || true
}
center_trust_norm_pem() { tr -d ' \t\r\n' 2>/dev/null || true; }

# 识别发行版并设置 bundle/锚目录/更新命令/手工命令。
center_trust_detect() {
  local ca_file="${1:-}" root os_id="" os_like="" marker="" candidate="" id_norm=""
  root="$(center_trust_root)"
  CT_ROOT="$root"
  CT_PLATFORM="unknown"; CT_LABEL=""; CT_BUNDLE=""; CT_ANCHOR_DIR=""; CT_ANCHOR=""; CT_UPDATE_CMD=""; CT_STORE=""; CT_MANUAL=""
  if [ -f "$root/etc/os-release" ]; then
    os_id="$(sed -n 's/^ID=//p' "$root/etc/os-release" 2>/dev/null | head -n1 | tr -d '"' | tr -d "'" | tr -d ' ')"
    os_like="$(sed -n 's/^ID_LIKE=//p' "$root/etc/os-release" 2>/dev/null | head -n1 | tr -d '"' | tr -d "'" | tr -d ' ')"
  fi
  if [ -f "$root/etc/alpine-release" ]; then marker="alpine"
  elif [ -f "$root/etc/debian_version" ]; then marker="debian"
  elif [ -f "$root/etc/redhat-release" ]; then marker="rhel"
  elif [ -f "$root/etc/arch-release" ]; then marker="arch"
  elif [ -f "$root/etc/SuSE-release" ]; then marker="suse"
  fi
  id_norm="${os_id} ${os_like}"
  case "$id_norm" in
    *debian*|*ubuntu*|*linuxmint*|*raspbian*|*kali*|*pop_os*|*pop\!_os*) CT_PLATFORM="debian" ;;
    *alpine*) CT_PLATFORM="alpine" ;;
    *rhel*|*fedora*|*centos*|*rocky*|*almalinux*|*amzn*|*ol\ *) CT_PLATFORM="rhel" ;;
    *suse*|*sles*|*opensuse*) CT_PLATFORM="suse" ;;
    *arch*|*manjaro*|*endeavouros*) CT_PLATFORM="arch" ;;
    *)
      case "$marker" in debian|alpine|rhel|suse|arch) CT_PLATFORM="$marker" ;; esac
      ;;
  esac
  if [ "$CT_PLATFORM" = "unknown" ]; then
    if [ -d "$root/etc/ca-certificates/trust-source/anchors" ] && command -v trust >/dev/null 2>&1; then CT_PLATFORM="arch"
    elif [ -d "$root/etc/pki/trust/anchors" ] && command -v update-ca-certificates >/dev/null 2>&1; then CT_PLATFORM="suse"
    elif [ -d "$root/etc/pki/ca-trust/source/anchors" ] && command -v update-ca-trust >/dev/null 2>&1; then CT_PLATFORM="rhel"
    elif [ -d "$root/usr/local/share/ca-certificates" ] && command -v update-ca-certificates >/dev/null 2>&1; then
      if [ -f "$root/etc/alpine-release" ]; then CT_PLATFORM="alpine"; else CT_PLATFORM="debian"; fi
    fi
  fi
  case "$CT_PLATFORM" in
    debian)
      CT_LABEL="Debian/Ubuntu"; CT_ANCHOR_DIR="$root/usr/local/share/ca-certificates"; CT_UPDATE_CMD="update-ca-certificates"
      for candidate in /etc/ssl/certs/ca-certificates.crt; do if [ -r "$root$candidate" ]; then CT_BUNDLE="$root$candidate"; break; fi; done ;;
    alpine)
      CT_LABEL="Alpine"; CT_ANCHOR_DIR="$root/usr/local/share/ca-certificates"; CT_UPDATE_CMD="update-ca-certificates"
      for candidate in /etc/ssl/cert.pem /etc/ssl/certs/ca-certificates.crt; do if [ -r "$root$candidate" ]; then CT_BUNDLE="$root$candidate"; break; fi; done ;;
    rhel)
      CT_LABEL="RHEL/Fedora"; CT_ANCHOR_DIR="$root/etc/pki/ca-trust/source/anchors"; CT_UPDATE_CMD="update-ca-trust extract"
      for candidate in /etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem /etc/pki/tls/certs/ca-bundle.crt; do if [ -r "$root$candidate" ]; then CT_BUNDLE="$root$candidate"; break; fi; done ;;
    suse)
      CT_LABEL="SUSE"; CT_ANCHOR_DIR="$root/etc/pki/trust/anchors"; CT_UPDATE_CMD="update-ca-certificates"
      for candidate in /etc/ssl/ca-bundle.pem /var/lib/ca-certificates/ca-bundle.pem; do if [ -r "$root$candidate" ]; then CT_BUNDLE="$root$candidate"; break; fi; done ;;
    arch)
      CT_LABEL="Arch"; CT_ANCHOR_DIR="$root/etc/ca-certificates/trust-source/anchors"; CT_UPDATE_CMD="trust extract-compat"
      for candidate in /etc/ca-certificates/extracted/tls-ca-bundle.pem /etc/ssl/certs/ca-certificates.crt; do if [ -r "$root$candidate" ]; then CT_BUNDLE="$root$candidate"; break; fi; done ;;
    *)
      CT_PLATFORM="unknown"; CT_LABEL="未知 Linux 发行版" ;;
  esac
  if [ -n "$CT_ANCHOR_DIR" ]; then
    CT_ANCHOR="$CT_ANCHOR_DIR/${EFFECTIVE_PROJECT}-deploy-ca.crt"
    CT_STORE="$CT_ANCHOR"
    if [ -n "$ca_file" ] && [ -n "$CT_UPDATE_CMD" ]; then
      CT_MANUAL="sudo install -m 0644 \"$ca_file\" \"$CT_ANCHOR\" && sudo $CT_UPDATE_CMD"
    fi
  fi
  return 0
}

# 检查 CA 是否已受系统信任：0=已信任；1=未信任/无法确认；2=CA 缺失/无效。
center_trust_check() {
  local ca_file="${1:-}" first="" tmp="" rc=1
  CT_STATUS="untrusted"; CT_DETAIL=""; CT_BUNDLE=""; CT_ANCHOR=""; CT_ANCHOR_DIR=""; CT_UPDATE_CMD=""; CT_STORE=""; CT_MANUAL=""
  if [ -z "$ca_file" ] || [ ! -f "$ca_file" ] || [ ! -r "$ca_file" ] || [ ! -s "$ca_file" ]; then
    CT_PLATFORM="unknown"; CT_STATUS="ca_missing"; CT_DETAIL="CA 文件缺失或不可读"; CT_MANUAL=""; return 2
  fi
  first="$(center_trust_first_cert "$ca_file")"
  if [ -z "$first" ]; then
    center_trust_detect "$ca_file"
    CT_STATUS="ca_missing"; CT_DETAIL="CA 文件无效（未找到 CERTIFICATE 证书块）"; CT_MANUAL=""; return 2
  fi
  center_trust_detect "$ca_file"
  if [ "$CT_PLATFORM" = "unknown" ]; then
    CT_DETAIL="未识别的 Linux 发行版，无法自动检查系统信任"; return 1
  fi
  if [ -n "$CT_BUNDLE" ] && [ -r "$CT_BUNDLE" ] && command -v openssl >/dev/null 2>&1; then
    tmp="$(mktemp "$TMP_WORK/trust-cert.XXXXXX" 2>/dev/null || true)"
    if [ -n "$tmp" ]; then
      printf '%s\n' "$first" >"$tmp" 2>/dev/null || true
      if openssl verify -CAfile "$CT_BUNDLE" -no-CApath -no-CAstore "$tmp" >/dev/null 2>&1; then
        CT_STATUS="trusted"; CT_DETAIL="CA 首张证书已在系统 CA bundle 中"; rc=0
      else
        CT_STATUS="untrusted"; CT_DETAIL="CA 首张证书不在系统 CA bundle 中"; rc=1
      fi
      rm -f -- "$tmp" 2>/dev/null || true
      return "$rc"
    fi
  fi
  if [ -n "$CT_ANCHOR" ] && [ -f "$CT_ANCHOR" ]; then
    local a b
    a="$(center_trust_first_cert "$ca_file" | center_trust_norm_pem)"
    b="$(center_trust_first_cert "$CT_ANCHOR" | center_trust_norm_pem)"
    if [ -n "$a" ] && [ "$a" = "$b" ]; then
      CT_STATUS="trusted"; CT_DETAIL="系统 CA bundle/openssl 不可用；已安装锚文件内容与 CA 首张证书一致"; return 0
    fi
  fi
  CT_STATUS="untrusted"; CT_DETAIL="无法确认系统信任（缺少 openssl 或可读的系统 CA bundle，且未找到匹配的锚文件）"; return 1
}

# 安装并复检：$1 CA 文件；$2 是否允许交互 sudo 输入密码（1=交互 sudo；0=仅 sudo -n/root）。
center_trust_install() {
  local ca_file="${1:-}" allow_password="${2:-0}" uid="" tmp=""
  local -a prefix=() update_words=()
  CT_INSTALL_RESULT="failed"; CT_INSTALL_MSG=""
  if center_trust_check "$ca_file"; then
    CT_INSTALL_RESULT="installed"; CT_INSTALL_MSG="部署 CA 已受系统信任，无需安装"; return 0
  fi
  if [ "$CT_STATUS" = "ca_missing" ]; then CT_INSTALL_MSG="CA 文件不可用：$CT_DETAIL"; return 1; fi
  if [ "$CT_PLATFORM" = "unknown" ]; then CT_INSTALL_MSG="未识别的 Linux 发行版，无法自动安装系统信任"; return 1; fi
  if [ ! -d "$CT_ANCHOR_DIR" ]; then CT_INSTALL_MSG="系统信任锚目录不存在：$CT_ANCHOR_DIR"; return 1; fi
  read -r -a update_words <<<"$CT_UPDATE_CMD"
  if [ "${#update_words[@]}" -eq 0 ] || ! command -v "${update_words[0]}" >/dev/null 2>&1; then
    CT_INSTALL_MSG="缺少系统信任更新命令：${update_words[0]:-未知}"; return 1
  fi
  uid="$(center_trust_uid)"
  if [ "$uid" != "0" ]; then
    if ! command -v sudo >/dev/null 2>&1; then
      CT_INSTALL_MSG="安装系统信任需要 root 或 sudo（当前用户无权限）"; return 1
    fi
    if [ "$allow_password" = "1" ]; then prefix=(sudo); else prefix=(sudo -n); fi
  fi
  log "安装部署 CA 到系统信任: $CT_ANCHOR"
  if ! "${prefix[@]}" install -m 0644 -- "$ca_file" "$CT_ANCHOR" >/dev/null 2>&1; then
    if [ "$uid" != "0" ] && [ "$allow_password" != "1" ]; then
      CT_INSTALL_MSG="需要 root 或免密 sudo 权限（当前用户无权限，且未提供密码），未安装"
    else
      CT_INSTALL_MSG="复制 CA 到系统信任锚文件失败：$CT_ANCHOR（请检查权限）"
    fi
    return 1
  fi
  if ! "${prefix[@]}" "${update_words[@]}" >/dev/null 2>&1; then
    CT_INSTALL_MSG="更新系统信任库失败（$CT_UPDATE_CMD）；锚文件已写入 $CT_ANCHOR，但系统 bundle 未更新"
    return 1
  fi
  if center_trust_check "$ca_file" && [ "$CT_STATUS" = "trusted" ]; then
    CT_INSTALL_RESULT="installed"; CT_INSTALL_MSG="部署 CA 已安装到系统受信任根证书存储（$CT_STORE）"; return 0
  fi
  CT_INSTALL_MSG="安装后复检仍未在系统信任中找到该 CA"; return 1
}

# 宿主信任流程：检查已信任 -> 交互确认（默认是）/非交互尝试 -> 安装 -> 复检。
# 结果写入 TRUST_ACTION/TRUST_SUMMARY/TRUST_INFO_STATE/TRUST_STORE_STATE 与 CT_MANUAL。
# CA_TRUST_STATE 取值与连接器 helper 一致：trusted|installed|skipped|missing|declined|not_installed。
center_trust_handle() {
  local ca_file="${1:-}" ans="" install=1 declined_reason="已选择不安装" store=""
  TRUST_STORE_STATE=""; TRUST_ACTION=""; TRUST_SUMMARY=""; TRUST_INFO_STATE=""; CT_MANUAL=""; CT_STORE=""
  if [ -z "$ca_file" ] || [ ! -f "$ca_file" ] || [ ! -r "$ca_file" ] || [ ! -s "$ca_file" ]; then
    TRUST_ACTION="missing"; TRUST_INFO_STATE="missing"
    TRUST_SUMMARY="未安装（系统信任模式或无本地 CA 文件，跳过自动检查与安装）"
    return 0
  fi
  if [ "$EFFECTIVE_TRUST_MODE" = "no" ]; then
    # 真正跳过系统信任检查：不调用 center_trust_check（不读 openssl/bundle、不查询证书存储），
    # 仅识别目标给出跳过说明与手工命令；不得误报已信任。
    center_trust_detect "$ca_file"
    TRUST_ACTION="skipped"; TRUST_INFO_STATE="skipped"; TRUST_STORE_STATE="${CT_STORE:-}"
    TRUST_SUMMARY="已跳过（未检查系统信任；已通过 --no-trust-system-ca 跳过检查与安装；可手动执行提示命令或重跑安装器加 --trust-system-ca）"
    return 0
  fi
  if center_trust_check "$ca_file"; then
    TRUST_ACTION="already_trusted"; TRUST_INFO_STATE="trusted"
    if [ -n "$CT_ANCHOR" ] && [ -f "$CT_ANCHOR" ]; then store="$CT_ANCHOR"; else store="系统信任库"; fi
    TRUST_STORE_STATE="$store"
    CT_MANUAL=""
    TRUST_SUMMARY="已信任（无需安装；${store}）"
    return 0
  fi
  if [ "$CT_STATUS" = "ca_missing" ]; then
    TRUST_ACTION="missing"; TRUST_INFO_STATE="missing"
    TRUST_SUMMARY="未安装（本地 CA 文件不可用：${CT_DETAIL}）"
    return 0
  fi
  if [ "$EFFECTIVE_TRUST_MODE" = "auto" ] && [ "$NON_INTERACTIVE" -eq 0 ]; then
    printf '系统信任：未检测到部署 CA 已受信任。是否尝试把部署 CA 安装到系统信任库？（默认是；可能需要 root/sudo）[Y/n]: ' >&2
    if IFS= read -r ans; then
      case "$ans" in ''|y|Y|yes|YES|Yes|是) ;; *) install=0 ;; esac
    else
      # EOF 或读取失败不能按默认“是”安装；取消并如实报告。
      install=0
      declined_reason="未读取到确认输入（EOF 或读取失败），已取消安装"
    fi
  fi
  store="${CT_STORE:-${CT_ANCHOR:-}}"
  TRUST_STORE_STATE="$store"
  if [ "$install" -ne 1 ]; then
    TRUST_ACTION="declined"; TRUST_INFO_STATE="declined"
    TRUST_SUMMARY="未安装（${declined_reason}；可手动执行提示命令或重跑安装器加 --trust-system-ca）"
    return 0
  fi
  local allow_password=0
  [ "$NON_INTERACTIVE" -eq 0 ] && allow_password=1
  if center_trust_install "$ca_file" "$allow_password"; then
    TRUST_STORE_STATE="$CT_STORE"; TRUST_ACTION="installed"; TRUST_INFO_STATE="installed"
    CT_MANUAL=""
    TRUST_SUMMARY="已安装: $CT_STORE（浏览器可能需重启或单独导入 NSS 信任）"
  else
    TRUST_ACTION="failed"; TRUST_INFO_STATE="not_installed"
    TRUST_SUMMARY="未安装（${CT_INSTALL_MSG}）"
  fi
  return 0
}

# --- center trust test seam end ---
center_trust_handle "$CA_CERT_FILE"
case "$TRUST_ACTION" in
  already_trusted)
    ok "系统信任: $TRUST_SUMMARY"
    CT_MANUAL=""
    ;;
  installed)
    ok "系统信任: $TRUST_SUMMARY"
    CT_MANUAL=""
    ;;
  *)
    warn "系统信任: $TRUST_SUMMARY"
    if [ -n "$CT_MANUAL" ]; then warn "手工命令: $CT_MANUAL"; fi
    ;;
esac
write_install_state

# ---------------------------------------------------------------------------
# 5. 构建并启动 Compose
# ---------------------------------------------------------------------------
if [ "$EFFECTIVE_ISSUANCE" = "1" ]; then
  COMPOSE_ARGS=(-f "$APP_DIR/docker/compose.yaml" -f "$APP_DIR/docker/compose.connector-ca.yaml" -f "$APP_DIR/docker/compose.host-data.yaml")
else
  COMPOSE_ARGS=(-f "$APP_DIR/docker/compose.yaml" -f "$GENERATED_CA_ONLY" -f "$APP_DIR/docker/compose.host-data.yaml")
fi
COMPOSE_MANAGED_UNSET=(
  COMPOSE_PROJECT_NAME COMPOSE_NETWORK COMPOSE_FILE COMPOSE_PROFILES COMPOSE_ENV_FILES
  CENTER_PORT WEB_ORIGIN HOST_UID HOST_GID CENTER_APP_UID CENTER_DB_UID CENTER_DB_GID CENTER_DATA_DIR CENTER_POSTGRES_DATA_DIR CENTER_IMAGE EMBEDDING_IMAGE DB_IMAGE JWT_SECRET ADMIN_USERNAME
  ADMIN_INITIAL_PASSWORD ADMIN_PASSWORD_FILE POSTGRES_USER POSTGRES_PASSWORD POSTGRES_DB DATABASE_URL
  EMBEDDING_URL CONNECTOR_CA_CERT_FILE CONNECTOR_CA_KEY_FILE CONNECTOR_CA_CERT_HOST_FILE
  CONNECTOR_CA_KEY_HOST_FILE CONNECTOR_CERT_TTL CONNECTOR_CERT_ALLOWED_DOMAINS
  CONNECTOR_CERT_ALLOWED_CIDRS CONNECTOR_CERT_MAX_SANS
)
run_compose() {
  local -a unsets=()
  local k
  for k in "${COMPOSE_MANAGED_UNSET[@]}"; do unsets+=(-u "$k"); done
  env "${unsets[@]}" docker compose -p "$EFFECTIVE_PROJECT" --env-file "$TARGET/center.env" "${COMPOSE_ARGS[@]}" "$@"
}

load_offline_images() {
  [ "$OFFLINE_IMAGES" = "1" ] || return 0
  [ "$EFFECTIVE_BUILD" = "0" ] || return 0
  ensure_docker_config
  local role file actual expected image_arch
  for role in center embedding db; do
    case "$role" in
      center)
        file="$OFFLINE_CENTER_FILE"; actual="$OFFLINE_CENTER_IMAGE"; expected="$CENTER_IMAGE" ;;
      embedding)
        file="$OFFLINE_EMBEDDING_FILE"; actual="$OFFLINE_EMBEDDING_IMAGE"; expected="$EMBEDDING_IMAGE" ;;
      db)
        file="$OFFLINE_DB_FILE"; actual="$OFFLINE_DB_IMAGE"; expected="$DB_IMAGE" ;;
    esac
    # 目标架构的部署镜像已存在时直接复用，不重复 docker load。
    if docker image inspect "$expected" >/dev/null 2>&1; then
      image_arch="$(docker image inspect -f '{{.Architecture}}' "$expected" 2>/dev/null || true)"
      if [ "$image_arch" = "$HOST_ARCH" ]; then
        log "镜像已存在，跳过导入（$role）: $expected"
        continue
      fi
      warn "已有镜像架构 ${image_arch:-未知} 与目标 ${HOST_ARCH} 不一致，尝试从离线包重新导入: $expected"
    fi
    if docker image inspect "$actual" >/dev/null 2>&1; then
      image_arch="$(docker image inspect -f '{{.Architecture}}' "$actual" 2>/dev/null || true)"
      if [ "$image_arch" = "$HOST_ARCH" ]; then
        log "镜像已存在，跳过导入（$role）: $actual"
        docker tag "$actual" "$expected" || die "无法将离线镜像标记为部署镜像: $actual -> $expected"
        continue
      fi
    fi
    log "加载离线镜像（$role）: $file"
    if ! docker load -i "$SOURCE_ROOT/$file" >"$TMP_WORK/docker-load-$role.log" 2>&1; then
      tail -n 20 "$TMP_WORK/docker-load-$role.log" 2>/dev/null | redact_stream >&2 || true
      die "加载离线镜像失败: $SOURCE_ROOT/$file"
    fi
    docker image inspect "$actual" >/dev/null 2>&1 || die "离线镜像加载后未找到清单中的镜像: $actual"
    docker tag "$actual" "$expected" || die "无法将离线镜像标记为部署镜像: $actual -> $expected"
  done
  ok "离线镜像就绪: ${CENTER_IMAGE} / ${EMBEDDING_IMAGE} / ${DB_IMAGE}"
}
load_offline_images

ensure_db_image() {
  [ "$OFFLINE_IMAGES" = "1" ] && return 0
  docker image inspect "$DB_IMAGE" >/dev/null 2>&1 && return 0
  ensure_docker_config
  local source_image="pgvector/pgvector:pg16"
  if [ "$DB_IMAGE" != "feedstock-postgres:pg16" ]; then
    source_image="$DB_IMAGE"
  fi
  if ! docker image inspect "$source_image" >/dev/null 2>&1; then
    log "拉取数据库镜像 ${source_image}..."
    if ! docker pull "$source_image" >"$TMP_WORK/db-pull.log" 2>&1; then
      tail -n 20 "$TMP_WORK/db-pull.log" 2>/dev/null | redact_stream >&2 || true
      die "数据库镜像拉取失败: ${source_image}"
    fi
  fi
  if [ "$source_image" != "$DB_IMAGE" ]; then
    docker tag "$source_image" "$DB_IMAGE" || die "无法标记数据库镜像: $source_image -> $DB_IMAGE"
  fi
  docker image inspect "$DB_IMAGE" >/dev/null 2>&1 || die "数据库镜像不可用: $DB_IMAGE"
}
ensure_db_image

BUILD_LOG="$APP_DIR/tmp/logs/install-$(date +%Y%m%d-%H%M%S).log"
mkdir -p "$APP_DIR/tmp/logs"
log "构建并启动 Compose（project=${EFFECTIVE_PROJECT} network=${NETWORK_NAME} port=${CENTER_PORT}；日志: ${BUILD_LOG#$TARGET/}）"
UP_ARGS=(up -d)
if [ "$EFFECTIVE_BUILD" = "1" ]; then
  UP_ARGS+=(--build)
  log "首次/升级构建镜像可能需要数分钟（CENTER_IMAGE=${CENTER_IMAGE}）..."
else
  UP_ARGS+=(--no-build)
  if [ "$OFFLINE_IMAGES" = "1" ]; then
    log "使用安装包内离线镜像（不构建）: ${CENTER_IMAGE} / ${EMBEDDING_IMAGE} / ${DB_IMAGE}"
  else
    log "跳过构建（--no-build），复用已有镜像: ${CENTER_IMAGE} / ${EMBEDDING_IMAGE} / ${DB_IMAGE}"
  fi
fi
set +e
run_compose "${UP_ARGS[@]}" 2>&1 | redact_stream | tee "$BUILD_LOG" >&2
up_rc=${PIPESTATUS[0]}
set -e
chmod 0600 "$BUILD_LOG" 2>/dev/null || true
if [ "$up_rc" -ne 0 ]; then
  warn "Compose 启动/构建失败（退出码 ${up_rc}）；容器状态："
  run_compose ps 2>&1 || true
  warn "脱敏后的日志末尾（完整日志: ${BUILD_LOG}）："
  tail -n 40 "$BUILD_LOG" 2>/dev/null | redact_stream >&2 || true
  die "Compose 启动/构建失败；请检查上述日志，或修复后重跑安装器（数据目录/CA 保留）；构建失败常见原因：网络/镜像源不可达、磁盘不足、源码不完整"
fi
# 证书以单文件 bind mount 进入容器：重新签发/替换后必须重建 center 容器才能加载新文件
# （即使 Compose 配置未变化，up -d 也不会自动重建容器）。只重建 center，不影响 db/embedding。
log "重建 center 容器以加载最新证书/配置（数据目录保留）..."
set +e
run_compose up -d --no-build --force-recreate --no-deps center 2>&1 | redact_stream | tee -a "$BUILD_LOG" >&2
recreate_rc=${PIPESTATUS[0]}
set -e
if [ "$recreate_rc" -ne 0 ]; then
  warn "重建 center 容器失败（退出码 ${recreate_rc}）；容器状态："
  run_compose ps 2>&1 || true
  tail -n 40 "$BUILD_LOG" 2>/dev/null | redact_stream >&2 || true
  die "重建 center 容器失败；请检查 ${BUILD_LOG} 与 center 日志"
fi

# ---------------------------------------------------------------------------
# 6. 等待健康检查
# ---------------------------------------------------------------------------
build_curl_local_args() {
  CURL_ARGS=(--cacert "$CA_CERT_FILE")
  local hu
  hu="$(host_url "$ACCESS_HOST")"
  if [ "$HOST_KIND" = "ip" ]; then
    CURL_ARGS+=(--connect-to "${hu}:${CENTER_PORT}:127.0.0.1:${CENTER_PORT}")
  else
    CURL_ARGS+=(--resolve "${ACCESS_HOST}:${CENTER_PORT}:127.0.0.1")
  fi
}
curl_local() {
  build_curl_local_args
  curl -fsS --max-time 8 "${CURL_ARGS[@]}" "$@"
}
health_ok() {
  curl_local "https://$(host_url "$ACCESS_HOST"):${CENTER_PORT}/api/v1/health" >/dev/null 2>&1
}

log "等待中心健康检查（最长 ${HEALTH_TIMEOUT}s；首次启动含迁移、embedding 模型加载）..."
start=$SECONDS
healthy=0
last_note=$SECONDS
while [ $((SECONDS - start)) -lt "$HEALTH_TIMEOUT" ]; do
  if health_ok; then healthy=1; break; fi
  if [ $((SECONDS - last_note)) -ge 15 ]; then
    printf '  ... 仍在等待（已 %ss）\n' $((SECONDS - start)) >&2
    last_note=$SECONDS
  fi
  sleep 2
done
if [ "$healthy" -ne 1 ]; then
  warn "中心未在 ${HEALTH_TIMEOUT}s 内健康；容器状态："
  run_compose ps 2>&1 || true
  warn "最近日志（已脱敏；完整日志见 ${BUILD_LOG}）："
  run_compose logs --no-color --tail=40 center embedding db 2>&1 | redact_stream | tail -n 40 >&2 || true
  die "健康检查超时；请排查：$TARGET/center.sh logs --service center --lines 100；端口/证书/HOST_GID/数据库口令/embedding 健康；修复后可重跑安装器或 center.sh up"
fi
ok "中心健康: ${WEB_ORIGIN}/api/v1/health"

# 本机直接访问（验证访问地址；非回环 DNS 需已配置解析/映射）。
if curl -fsS --max-time 5 --cacert "$CA_CERT_FILE" "${WEB_ORIGIN}/api/v1/health" >/dev/null 2>&1; then
  ok "直接访问 ${WEB_ORIGIN}/api/v1/health 通过"
else
  warn "本地健康检查通过，但从本机直接访问 ${WEB_ORIGIN} 未成功（请确认 DNS/网络/防火墙/端口映射；服务本身已健康）"
fi

# ---------------------------------------------------------------------------
# 7. 启动后自检：/api/v1/ca、CA 材料挂载、配置与初始密码文件
# ---------------------------------------------------------------------------
log "校验公开 CA 下载接口与容器内 CA/密码材料..."
CURL_HDR="$(mktemp "$TMP_WORK/hdr.XXXXXX")"
CURL_BODY="$(mktemp "$TMP_WORK/body.XXXXXX")"
if ! curl_local -D "$CURL_HDR" -o "$CURL_BODY" "${WEB_ORIGIN}/api/v1/ca" 2>"$TMP_WORK/ca.err"; then
  warn "GET /api/v1/ca 失败: $(head -n 2 "$TMP_WORK/ca.err" 2>/dev/null | tr '\n' ' ')"
  run_compose ps 2>&1 || true
  die "公开 CA 下载接口不可用（需保证自签/组织 CA 模式下 GET /api/v1/ca 返回 200）；请检查 center 日志与 Compose 覆盖文件"
fi
hdr_fp="$(tr -d '\r' <"$CURL_HDR" | awk -F': *' 'tolower($1)=="x-feedstock-ca-sha256" { print $2; exit }')"
if [ -z "$hdr_fp" ]; then
  warn "响应头示例（脱敏）:"; tr -d '\r' <"$CURL_HDR" | grep -iE '^(HTTP/|content-type:|cache-control:|x-feedstock)' >&2 || true
  die "GET /api/v1/ca 缺少 X-Feedstock-CA-SHA256 响应头"
fi
if ! grep -qi '^content-type: *application/pem-certificate-chain' "$CURL_HDR"; then
  warn "Content-Type 非预期：$(tr -d '\r' <"$CURL_HDR" | grep -i '^content-type:' | head -n1)"
fi
if ! grep -qi '^cache-control: *no-store' "$CURL_HDR"; then
  warn "Cache-Control 非 no-store：$(tr -d '\r' <"$CURL_HDR" | grep -i '^cache-control:' | head -n1)"
fi
if grep -q 'PRIVATE KEY' "$CURL_BODY"; then
  die "GET /api/v1/ca 响应体包含 PRIVATE KEY；拒绝继续（安全问题，请记录并报告）"
fi
body_fp="$(openssl x509 -in "$CURL_BODY" -outform DER 2>/dev/null | sha256sum | awk '{print $1}')"
if [ "$hdr_fp" != "$CA_FINGERPRINT" ] || [ "$body_fp" != "$CA_FINGERPRINT" ]; then
  die "公开 CA 指纹不一致：期望 ${CA_FINGERPRINT}，响应头 ${hdr_fp}，响应体首张证书 ${body_fp}；请检查部署 CA/覆盖文件"
fi
ok "GET /api/v1/ca 可用；响应头与响应体 CA 指纹一致: ${CA_FINGERPRINT}"

# 容器内 CA 材料可读且只读挂载；未启用签发时不得出现 CA 私钥。
cid="$(run_compose ps -q center 2>/dev/null | head -n1 || true)"
[ -n "$cid" ] || die "无法定位 center 容器（compose ps -q center 为空）"
if [ "$EFFECTIVE_ISSUANCE" = "1" ]; then
  if ! run_compose exec -T center sh -c 'test -r /certs/deploy-ca.key && test -r /certs/deploy-ca.crt && test -r /certs/center.key && test ! -e /certs/ca.key' >/dev/null 2>&1; then
    warn "容器内 CA/证书路径检查失败；容器内 /certs 列表："
    run_compose exec -T center sh -c 'ls -l /certs 2>&1 || true' >&2 || true
    die "启用签发时中心无法读取只读挂载的 CA 私钥/证书（请检查 HOST_GID=${HOST_GID} 与 $CA_KEY_FILE 权限；当前 CA 私钥模式：$(stat -c '%a' "$CA_KEY_FILE" 2>/dev/null || printf '缺失')）"
  fi
  mounts="$(docker inspect -f '{{range .Mounts}}{{.Destination}}={{.RW}} {{end}}' "$cid" 2>/dev/null || true)"
  case "$mounts" in
    *"/certs/deploy-ca.key=false "*) ;;
    *) die "CA 私钥未以只读方式挂载进 center（挂载: ${mounts}）" ;;
  esac
  case "$mounts" in
    *"/certs/center.key=false "*) ;;
    *) die "中心 TLS 私钥未以只读方式挂载（挂载: ${mounts}）" ;;
  esac
  ok "CA 私钥与中心证书只读挂载，容器内可读（/certs/deploy-ca.key）"
else
  if ! run_compose exec -T center sh -c 'test -r /certs/ca.crt && test -r /certs/center.key && test ! -e /certs/deploy-ca.key && test ! -e /certs/ca.key' >/dev/null 2>&1; then
    warn "容器内 /certs 列表："
    run_compose exec -T center sh -c 'ls -l /certs 2>&1 || true' >&2 || true
    die "未启用签发时不应挂载 CA 私钥，且 /certs/ca.crt 应可读；请检查生成的 CA 覆盖文件"
  fi
  mounts="$(docker inspect -f '{{range .Mounts}}{{.Destination}}={{.RW}} {{end}}' "$cid" 2>/dev/null || true)"
  case "$mounts" in
    *"/certs/ca.crt=false "*) ;;
    *) die "部署 CA 证书未以只读方式挂载（挂载: ${mounts}）" ;;
  esac
  ok "未启用签发：仅挂载 CA 证书，容器内不存在 CA 私钥（/certs/deploy-ca.key）"
fi

# 中心配置自检（校验策略/CONNECTOR_CA_* 解析；不打印秘密）。
if ! run_compose exec -T center /usr/local/bin/feedstock-center serve --config-check >"$TMP_WORK/config-check.out" 2>&1; then
  warn "center 配置自检输出（已脱敏）："
  redact_stream <"$TMP_WORK/config-check.out" | tail -n 20 >&2 || true
  die "center 配置自检失败（feedstock-center serve --config-check）"
fi
ok "center 配置自检通过（serve --config-check）"

# 初始密码文件：必须存在（首次安装）且权限 0600；只读权限/不读取明文。
pw_mode="$(run_compose exec -T center sh -c 'stat -c %a /data/admin-initial-password 2>/dev/null || true' 2>/dev/null | tr -d '\r\n' || true)"
if [ -z "$pw_mode" ]; then
  if [ "$HAD_EXISTING" -eq 1 ]; then
    warn "未找到 /data/admin-initial-password（已有安装可能已改密/删除该文件）；无法验证初始密码文件权限"
  else
    die "首次安装未生成初始密码文件 /data/admin-initial-password；请检查 center 日志（bootstrap）与 /data 卷权限"
  fi
elif [ "$pw_mode" != "600" ]; then
  die "初始密码文件权限异常：/data/admin-initial-password 模式为 ${pw_mode}（期望 600）；请记录并报告"
else
  ok "初始密码文件 /data/admin-initial-password 权限 600（内容不在此打印）"
fi

# ---------------------------------------------------------------------------
# 8. 安装信息与汇总输出（不打印任何秘密）
# ---------------------------------------------------------------------------
ADMIN_PW_READ_HINT="$TARGET/center.sh read-password"
cat >"$TARGET/install-info.txt" <<EOF
feedstock 中心部署信息（非秘密；由安装器生成）
================================================
安装目录:       $TARGET
应用版本:       $SOURCE_APP_VERSION
发布版本:       $SOURCE_VERSION
Commit:         $SOURCE_COMMIT
访问地址:       $WEB_ORIGIN/
访问主机:       $ACCESS_HOST（$HOST_KIND）
默认域名:       center.feedstock.internal
额外 SAN IP:    ${CENTER_EXTRA_SAN_IPS_VALUE:-（无）}
hosts 提示:     如需通过域名访问，请在客户端 Windows C:\Windows\System32\drivers\etc\hosts 或 Linux/macOS /etc/hosts 添加 "<中心IP> <中心域名>" 解析
Compose:        project=$EFFECTIVE_PROJECT network=$NETWORK_NAME port=$CENTER_PORT
镜像来源:       $IMAGE_SOURCE（package=安装包离线镜像，build=目标机构建，existing=复用已有镜像）
数据目录:       $DATA_DIR（数据库 $CENTER_POSTGRES_DATA_DIR、中心 $CENTER_DATA_DIR）
TLS 模式:       $EFFECTIVE_TLS_MODE
部署 CA 证书:   $CA_CERT_FILE
部署 CA 指纹:   $CA_FINGERPRINT（DER SHA-256 小写 hex）
公开 CA 下载:   $WEB_ORIGIN/api/v1/ca
连接器签发:     $([ "$EFFECTIVE_ISSUANCE" = "1" ] && printf '已启用（CA 私钥只读挂载；允许域名: %s；允许 CIDR: %s）' "${ALLOWED_DOMAINS:-（空）}" "${ALLOWED_CIDRS:-（空）}" || printf '未启用（仅挂载 CA 证书；/api/v1/ca 可用）')
系统信任:       ${TRUST_SUMMARY:-未安装（可手动导入 CA 或重跑安装器加 --trust-system-ca）}
管理员账号:     $ADMIN_USERNAME
初始密码:       不在此文件与安装输出中打印；容器内 /data/admin-initial-password（${CENTER_DATA_DIR}/admin-initial-password，0600）
                读取方式: $ADMIN_PW_READ_HINT（显式调用）或 center.sh info 中的 docker compose 命令
                仅首次初始化有效；已有数据时以改密后的密码为准
env 文件:       $TARGET/center.env（0600，含秘密，请勿提交/外传）
管理入口:       $TARGET/center.sh（status|up|down|logs|info|ca|read-password|--help）
文档:           $TARGET/app/docs/center-install.md
连接器提示:     运行连接器 setup 时核对 CA 指纹 $CA_FINGERPRINT（或使用 $CA_CERT_FILE）；不要仅凭下载成功就信任
注意:           本部署不使用仓库固定测试 CA、不灌演示数据；升级请重跑安装器（保留数据目录/CA/密钥）
EOF
chmod 0644 "$TARGET/install-info.txt"

cat >&2 <<EOF

feedstock 中心安装完成：
  安装目录   ${TARGET}
  访问地址   ${WEB_ORIGIN}/
  默认域名   center.feedstock.internal（在客户端 Windows C:\Windows\System32\drivers\etc\hosts 或 Linux/macOS /etc/hosts 添加 "<中心IP> center.feedstock.internal"）
  额外 SAN IP ${CENTER_EXTRA_SAN_IPS_VALUE:-（无）}
  健康检查   curl --cacert ${CA_CERT_FILE} ${WEB_ORIGIN}/api/v1/health
  Compose    project=${EFFECTIVE_PROJECT} network=${NETWORK_NAME} port=${CENTER_PORT}
  数据目录   ${DATA_DIR}
  CA 证书    ${CA_CERT_FILE}
  CA 指纹    ${CA_FINGERPRINT}（DER SHA-256 小写 hex）
  公开 CA    ${WEB_ORIGIN}/api/v1/ca
  管理员     ${ADMIN_USERNAME}
  初始密码   不在此输出；读取方式（首次初始化有效）：
             ${TARGET}/center.sh read-password
             （或 docker compose -p ${EFFECTIVE_PROJECT} --env-file ${TARGET}/center.env -f ${APP_DIR}/docker/compose.yaml -f ${APP_DIR}/docker/compose.host-data.yaml $([ "$EFFECTIVE_ISSUANCE" = "1" ] && printf -- '-f %s' "${APP_DIR}/docker/compose.connector-ca.yaml" || printf -- '-f %s' "${GENERATED_CA_ONLY}") exec center cat /data/admin-initial-password）
  证书签发   $([ "$EFFECTIVE_ISSUANCE" = "1" ] && printf '已启用（CA 私钥只读挂载；允许域名: %s；允许 CIDR: %s）' "${ALLOWED_DOMAINS:-（空）}" "${ALLOWED_CIDRS:-（空）}" || printf '未启用（仅挂载 CA 证书；/api/v1/ca 可用）')
  系统信任   ${TRUST_SUMMARY:-未安装（可手动导入 CA 或重跑安装器加 --trust-system-ca）}
  手工命令   ${CT_MANUAL:-无}
  连接器提示 运行连接器 setup 时核对 CA 指纹 ${CA_FINGERPRINT}（或直接使用 ${CA_CERT_FILE}）；不要仅凭下载成功就信任
  管理命令   ${TARGET}/center.sh status | up | down [--volumes] | logs | info | ca | read-password | --help
  安装信息   ${TARGET}/install-info.txt
  文档       ${TARGET}/app/docs/center-install.md
EOF
ok "中心安装完成"

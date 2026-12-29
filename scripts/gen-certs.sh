#!/usr/bin/env bash
# 生成 feedstock 本地/验收/演示/部署用叶子证书（center、connector），默认使用仓库跟踪的测试 CA。
#
# 仓库跟踪的测试 CA（固定、长期有效、不随 dev-up/e2e/demo-up 更新）：
#   docker/certs/test-ca.crt  （安装到 Windows/macOS/Linux 受信任根证书的就是这个文件）
#   docker/certs/test-ca.key  （仅本机开发/演示用测试私钥，用于签发叶子证书；不得用于生产）
# 说明见 docker/certs/README.md。默认行为：
#   - 把 docker/certs/test-ca.crt 同步到 <certs-dir>/ca.crt（并复制 ca.key 供验收脚本兼容）；
#     不修改 docker/certs/ 下的测试 CA；
#   - 用该 CA 签发/复用 center、connector 叶子证书（365 天；到期前自动重签；CA 不变，无需重新安装信任）；
#   - 已有且有效的叶子证书直接复用；缺失、损坏、SAN 不含当前要求或 CA 不匹配时只重签对应叶子。
#
# 自定义 CA 模式（自签部署 CA / 组织 CA）：
#   - 同时设置 FEEDSTOCK_CA_CERT 与 FEEDSTOCK_CA_KEY 时，用该 CA 签发 center/connector 叶子并同步到
#     <certs-dir>/ca.crt、ca.key；不会修改或自动轮换该 CA；--rotate-ca 在该模式下被拒绝。
#   - 启用连接器证书签发时，把部署 CA 证书与私钥只读挂载进中心请使用 docker/compose.connector-ca.yaml
#     （见该文件头部说明）。
#
# 用法：
#   scripts/gen-certs.sh [--force] [--dir <certs-dir>]
#   CENTER_EXTRA_SAN_DNS="center.example.internal" CENTER_EXTRA_SAN_IPS="192.168.1.10" scripts/gen-certs.sh
#   EXTRA_SAN_IPS="192.168.1.20,10.0.0.8" scripts/gen-certs.sh
#   scripts/gen-certs.sh --rotate-ca      # 仅维护者显式轮换仓库测试 CA（所有客户端需重新安装信任！）
#
# 环境变量：
#   FEEDSTOCK_CA_CERT / FEEDSTOCK_CA_KEY  自定义 CA 来源（默认 docker/certs/test-ca.{crt,key}）；须同时设置
#   CENTER_EXTRA_SAN_DNS                  逗号分隔的额外 center DNS SAN（合法主机名；小写去重；默认已含 localhost 与 center.feedstock.internal）
#   CENTER_EXTRA_SAN_IPS                  逗号分隔的额外 center IP SAN（IPv4/IPv6 字面量；规范化去重；默认已含 127.0.0.1）
#   EXTRA_SAN_IPS                         逗号/空格分隔的额外 connector IP SAN（仅连接器开发/验收；不加入 center）
#
# 产物（默认 tmp/certs/）：
#   ca.crt ca.key center.crt center.key connector.crt connector.key
#
# 约定：
#   - 测试 CA 有效期 20 年（7300 天，2026-12-15 至 2046-12-10）；叶子证书有效期 365 天。
#   - center SAN: 默认 DNS:localhost、IP:127.0.0.1、DNS:center.feedstock.internal，再加 CENTER_EXTRA_SAN_DNS / CENTER_EXTRA_SAN_IPS。
#   - connector SAN: 默认 DNS:localhost, IP:127.0.0.1，加本机非回环 IPv4 与 EXTRA_SAN_IPS；
#     不复用 center 的额外 SAN（避免连接器开发证书携带中心访问身份）。
#   - 无效 SAN 项（空项、通配符、下划线、端口、CIDR、非法 IP 等）在写任何文件前报错并非零退出。
#   - 只输出路径与 SHA-256 指纹，不输出私钥内容。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
CERT_DIR="${CERT_DIR:-$ROOT/tmp/certs}"
FORCE=0
ROTATE_CA=0
CA_DIR="$ROOT/docker/certs"

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --force) FORCE=1; shift ;;
    --rotate-ca) ROTATE_CA=1; shift ;;
    --dir) CERT_DIR="${2:?--dir 需要参数}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "gen-certs: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

for bin in openssl; do
  command -v "$bin" >/dev/null 2>&1 || { echo "gen-certs: 缺少命令 $bin" >&2; exit 1; }
done

CUSTOM_CA=0
if [ -n "${FEEDSTOCK_CA_CERT:-}" ] || [ -n "${FEEDSTOCK_CA_KEY:-}" ]; then
  CUSTOM_CA=1
fi
if [ "$CUSTOM_CA" -eq 1 ] && { [ -z "${FEEDSTOCK_CA_CERT:-}" ] || [ -z "${FEEDSTOCK_CA_KEY:-}" ]; }; then
  echo "gen-certs: FEEDSTOCK_CA_CERT 与 FEEDSTOCK_CA_KEY 需同时设置（自定义 CA 模式）" >&2
  exit 2
fi
if [ "$ROTATE_CA" -eq 1 ] && [ "$CUSTOM_CA" -eq 1 ]; then
  echo "gen-certs: --rotate-ca 仅用于轮换仓库测试 CA，不能与 FEEDSTOCK_CA_CERT/FEEDSTOCK_CA_KEY 自定义 CA 模式同时使用" >&2
  echo "  - 自定义 CA 由部署/组织流程轮换；脚本不会修改或自动轮换它。" >&2
  exit 2
fi
CA_CERT_SRC="${FEEDSTOCK_CA_CERT:-$CA_DIR/test-ca.crt}"
CA_KEY_SRC="${FEEDSTOCK_CA_KEY:-$CA_DIR/test-ca.key}"

if [ "$CUSTOM_CA" -eq 1 ]; then
  CA_KIND="自定义 CA"
  CA_ISSUER_DESC="由自定义 CA 签发"
else
  CA_KIND="测试 CA"
  CA_ISSUER_DESC="由仓库测试 CA 签发"
fi

# ---------------------------------------------------------------------------
# SAN 解析与校验（必须在写任何文件之前完成；无效值直接报错退出）
# ---------------------------------------------------------------------------

trim() {
  local s="$1"
  s="${s#"${s%%[![:space:]]*}"}"
  s="${s%"${s##*[![:space:]]}"}"
  printf '%s' "$s"
}

die_san() {
  local var="$1" item="$2" hint="$3"
  printf 'gen-certs: %s 无效：%q（%s）\n' "$var" "$item" "$hint" >&2
  exit 2
}

is_valid_ipv4() {
  local s="${1:-}" o
  [[ "$s" =~ ^([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})$ ]] || return 1
  for o in "${BASH_REMATCH[@]:1}"; do
    if [ "${#o}" -gt 1 ] && [ "${o:0:1}" = "0" ]; then return 1; fi
    (( 10#$o <= 255 )) || return 1
  done
  return 0
}

# 展开 IPv6 为 8 组小写十六进制（空格分隔），支持 :: 压缩与末尾内嵌 IPv4；失败返回 1。
expand_ipv6() {
  local s="${1,,}"
  [ -n "$s" ] || return 1
  [[ "$s" =~ ^[0-9a-f:.]+$ ]] || return 1
  local last="${s##*:}"
  if [[ "$last" == *.* ]]; then
    is_valid_ipv4 "$last" || return 1
    local a b c d hi lo
    IFS=. read -r a b c d <<< "$last"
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
  if [ -n "$left" ]; then IFS=':' read -r -a lg <<< "$left"; fi
  if [ -n "$right" ]; then IFS=':' read -r -a rg <<< "$right"; fi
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

# 规范化 IP 为稳定文本：IPv4 原样；IPv4-mapped IPv6 归一为 IPv4；其余 IPv6 按 RFC 5952 压缩小写。
canonical_ipv6() {
  local expanded
  expanded="$(expand_ipv6 "$1")" || return 1
  local -a g=()
  read -r -a g <<< "$expanded"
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
  IFS='.' read -r -a labels <<< "$lower"
  for label in "${labels[@]}"; do
    [ "${#label}" -ge 1 ] && [ "${#label}" -le 63 ] || return 1
    [[ "$label" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?$ ]] || return 1
  done
  return 0
}

# 判断 SAN 是否已存在于给定数组；避免 local -n（Bash 4.3+）以兼容旧 Bash。
san_exists() {
  local tok="$1" existing
  shift
  for existing in "$@"; do
    [ "$existing" = "$tok" ] && return 0
  done
  return 1
}

parse_center_extra_dns() {
  local raw="${CENTER_EXTRA_SAN_DNS:-}" trimmed
  trimmed="$(trim "$raw")"
  [ -n "$trimmed" ] || return 0
  if [[ "$trimmed" == ,* || "$trimmed" == *, ]]; then
    die_san CENTER_EXTRA_SAN_DNS "" "逗号分隔的列表不能有空项"
  fi
  local -a items=()
  IFS=',' read -r -a items <<< "$trimmed"
  local raw_item item san
  for raw_item in "${items[@]}"; do
    item="$(trim "$raw_item")"
    if [ -z "$item" ]; then
      die_san CENTER_EXTRA_SAN_DNS "$raw_item" "逗号分隔的列表不能有空项"
    fi
    if is_valid_ipv4 "$item" || expand_ipv6 "$item" >/dev/null 2>&1; then
      die_san CENTER_EXTRA_SAN_DNS "$item" "看起来是 IP 地址，请改用 CENTER_EXTRA_SAN_IPS"
    fi
    if [[ "$item" == *:* ]]; then
      die_san CENTER_EXTRA_SAN_DNS "$item" "DNS 主机名不含冒号（不支持端口或 IPv6 字面量）；IP 请改用 CENTER_EXTRA_SAN_IPS"
    fi
    if [[ "$item" =~ ^[0-9.]+$ ]]; then
      die_san CENTER_EXTRA_SAN_DNS "$item" "看起来是格式不合法的 IP 地址；请检查 IPv4 格式后改用 CENTER_EXTRA_SAN_IPS"
    fi
    if ! is_valid_dns_name "$item"; then
      die_san CENTER_EXTRA_SAN_DNS "$item" "需为合法 DNS 主机名：仅 ASCII 字母/数字/连字符与点，label 1..63、总长≤253，无通配符、下划线、端口或尾随点"
    fi
    san="DNS:${item,,}"
    if ! san_exists "$san" "${CENTER_SANS[@]}"; then
      CENTER_SANS+=("$san")
    fi
  done
}

parse_center_extra_ips() {
  local raw="${CENTER_EXTRA_SAN_IPS:-}" trimmed
  trimmed="$(trim "$raw")"
  [ -n "$trimmed" ] || return 0
  if [[ "$trimmed" == ,* || "$trimmed" == *, ]]; then
    die_san CENTER_EXTRA_SAN_IPS "" "逗号分隔的列表不能有空项"
  fi
  local -a items=()
  IFS=',' read -r -a items <<< "$trimmed"
  local raw_item item canon san
  for raw_item in "${items[@]}"; do
    item="$(trim "$raw_item")"
    if [ -z "$item" ]; then
      die_san CENTER_EXTRA_SAN_IPS "$raw_item" "逗号分隔的列表不能有空项"
    fi
    if ! canon="$(canonical_ip "$item")"; then
      die_san CENTER_EXTRA_SAN_IPS "$item" "需为合法 IPv4 或 IPv6 地址，不支持 CIDR、端口、方括号、zone id 或前导零；DNS 名请用 CENTER_EXTRA_SAN_DNS"
    fi
    san="IP:$canon"
    if ! san_exists "$san" "${CENTER_SANS[@]}"; then
      CENTER_SANS+=("$san")
    fi
  done
}

parse_connector_extra_ips() {
  local raw="${EXTRA_SAN_IPS:-}" trimmed
  trimmed="$(trim "$raw")"
  [ -n "$trimmed" ] || return 0
  local -a items=()
  # 兼容既有输入：逗号或空白分隔，空项忽略。
  IFS=', ' read -r -a items <<< "$trimmed"
  local raw_item item canon san
  for raw_item in "${items[@]}"; do
    item="$(trim "$raw_item")"
    [ -n "$item" ] || continue
    if ! canon="$(canonical_ip "$item")"; then
      die_san EXTRA_SAN_IPS "$item" "需为合法 IPv4 或 IPv6 地址（连接器额外 IP SAN），不支持 CIDR、端口或方括号"
    fi
    san="IP:$canon"
    if ! san_exists "$san" "${CONNECTOR_SANS[@]}"; then
      CONNECTOR_SANS+=("$san")
    fi
  done
}

# 自动检测本机非回环 IPv4（用于连接器证书，支持通过主机 IP 做非回环接入负向测试）。
detect_local_ips() {
  local out=""
  if command -v hostname >/dev/null 2>&1; then
    out="$(hostname -I 2>/dev/null || true)"
  fi
  if [ -z "$out" ] && command -v ip >/dev/null 2>&1; then
    out="$(ip -4 -o addr show scope global 2>/dev/null | awk '{print $4}' | cut -d/ -f1 || true)"
  fi
  printf '%s\n' $out | awk 'NF && $0 ~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$/ && $0 !~ /^127\./ && $0 != "0.0.0.0"'
}

# center 与 connector 各自从默认 SAN 出发：CENTER_EXTRA_* 只进 center，EXTRA_SAN_IPS 只进 connector。
CENTER_SANS=("DNS:localhost" "IP:127.0.0.1" "DNS:center.feedstock.internal")
CONNECTOR_SANS=("DNS:localhost" "IP:127.0.0.1")
mapfile -t LOCAL_IPS < <(detect_local_ips | awk '!seen[$0]++')
for ip in "${LOCAL_IPS[@]}"; do
  [ -n "$ip" ] || continue
  canon="$(canonical_ip "$ip")" || continue
  san="IP:$canon"
  if ! san_exists "$san" "${CONNECTOR_SANS[@]}"; then
    CONNECTOR_SANS+=("$san")
  fi
done
parse_center_extra_dns
parse_center_extra_ips
parse_connector_extra_ips

san_ext() {
  local first=1 out=""
  for s in "$@"; do
    if [ $first -eq 1 ]; then out="$s"; first=0; else out="$out,$s"; fi
  done
  printf '%s' "$out"
}

CENTER_SAN_EXT="$(san_ext "${CENTER_SANS[@]}")"
CONNECTOR_SAN_EXT="$(san_ext "${CONNECTOR_SANS[@]}")"

# 证书目录需可被容器内非 root 进程（uid 10001，gid=宿主机主组）遍历读取证书；
# 目录 0755、证书 0644、私钥 0640（组可读，不 world-readable）。先建目录再收紧 umask。
TMP_ROOT="$ROOT/tmp"
mkdir -p "$TMP_ROOT" "$CERT_DIR"
CERT_DIR="$(cd "$CERT_DIR" && pwd)"
chmod 0755 "$CERT_DIR"
umask 077

# 临时工作目录放在仓库 tmp/ 下，避免依赖每次调用会失效的系统 /tmp。
WORK="$(mktemp -d "$TMP_ROOT/gen-certs.XXXXXX")"
cleanup() { rm -rf "$WORK"; }
trap cleanup EXIT

write_ca_conf() {
  cat > "$WORK/ca.cnf" <<'EOF'
[req]
distinguished_name = dn
x509_extensions = v3_ca
prompt = no
[dn]
CN = feedstock Test CA
O = feedstock
OU = Local Development Only
[v3_ca]
basicConstraints = critical,CA:TRUE,pathlen:0
keyUsage = critical,keyCertSign,cRLSign
subjectKeyIdentifier = hash
authorityKeyIdentifier = keyid:always
EOF
}

write_leaf_conf() {
  local cn="$1" san="$2" csr_conf="$3" ext_conf="$4"
  # CSR 阶段只放 subjectAltName（AKID 需要签发者证书，只能放在签发扩展里）。
  cat > "$csr_conf" <<EOF
[req]
distinguished_name = dn
req_extensions = v3_req
prompt = no
[dn]
CN = $cn
O = feedstock
[v3_req]
subjectAltName = $san
EOF
  cat > "$ext_conf" <<EOF
[v3_ext]
basicConstraints = critical,CA:FALSE
keyUsage = critical,digitalSignature,keyEncipherment
extendedKeyUsage = serverAuth
subjectAltName = $san
subjectKeyIdentifier = hash
authorityKeyIdentifier = keyid,issuer
EOF
}

cert_fingerprint() {
  openssl x509 -in "$1" -noout -fingerprint -sha256 2>/dev/null | sed 's/^.*=//'
}

# 把证书 SAN 归一化为每行一个 token（DNS 小写；IP 规范化；IP Address: 归一为 IP:）。
cert_san_tokens() {
  local cert="$1" text token
  text="$(openssl x509 -in "$cert" -noout -ext subjectAltName 2>/dev/null || true)"
  # 去掉扩展标题行（第一行），其余内容按逗号/换行拆分。
  text="${text#*$'\n'}"
  text="${text//$'\r'/}"
  text="${text// /}"
  text="${text//$'\n'/,}"
  local -a tokens=()
  IFS=',' read -r -a tokens <<< "$text"
  for token in "${tokens[@]}"; do
    [ -n "$token" ] || continue
    if [[ "$token" == IPAddress:* ]]; then
      token="IP:${token#IPAddress:}"
    fi
    if [[ "$token" == IP:* ]]; then
      local raw="${token#IP:}" canon
      if canon="$(canonical_ip "$raw")"; then
        printf 'IP:%s\n' "$canon"
      else
        printf '%s\n' "$token"
      fi
    elif [[ "$token" == DNS:* ]]; then
      local dns="${token#DNS:}"
      printf 'DNS:%s\n' "${dns,,}"
    else
      printf '%s\n' "$token"
    fi
  done
}

cert_valid_for_days() {
  local file="$1" min_days="$2"
  openssl x509 -in "$file" -noout -checkend $((min_days * 86400)) >/dev/null 2>&1
}

cert_signed_by_ca() {
  local ca="$1" cert="$2"
  openssl verify -CAfile "$ca" "$cert" >/dev/null 2>&1
}

key_matches_cert() {
  local cert="$1" key="$2" cert_pub key_pub
  cert_pub="$(openssl x509 -in "$cert" -noout -pubkey 2>/dev/null | openssl sha256 2>/dev/null || true)"
  key_pub="$(openssl pkey -in "$key" -pubout 2>/dev/null | openssl sha256 2>/dev/null || true)"
  [ -n "$cert_pub" ] && [ "$cert_pub" = "$key_pub" ]
}

san_covers() {
  local cert="$1"; shift
  local -a have=()
  mapfile -t have < <(cert_san_tokens "$cert")
  local want h found
  for want in "$@"; do
    found=0
    for h in "${have[@]}"; do
      if [ "$h" = "$want" ]; then found=1; break; fi
    done
    [ "$found" -eq 1 ] || return 1
  done
  return 0
}

leaf_ok() {
  local cert="$1" key="$2" ca="$3"; shift 3
  [ -s "$cert" ] && [ -s "$key" ] || return 1
  cert_valid_for_days "$cert" 1 || return 1
  cert_signed_by_ca "$ca" "$cert" || return 1
  san_covers "$cert" "$@" || return 1
  key_matches_cert "$cert" "$key"
}

issue_ca() {
  write_ca_conf
  openssl genrsa -out "$WORK/ca.key" 2048 >/dev/null 2>&1
  openssl req -x509 -new -key "$WORK/ca.key" -sha256 -days 7300 \
    -config "$WORK/ca.cnf" -out "$WORK/ca.crt" >/dev/null 2>&1
}

issue_leaf() {
  local name="$1" cn="$2" san="$3"
  local csr_conf="$WORK/$name.csr.cnf" ext_conf="$WORK/$name.ext.cnf"
  write_leaf_conf "$cn" "$san" "$csr_conf" "$ext_conf"
  openssl genrsa -out "$WORK/$name.key" 2048 >/dev/null 2>&1
  openssl req -new -key "$WORK/$name.key" -config "$csr_conf" -out "$WORK/$name.csr" >/dev/null 2>&1
  openssl x509 -req -in "$WORK/$name.csr" -CA "$WORK/ca.crt" -CAkey "$WORK/ca.key" \
    -CAcreateserial -CAserial "$WORK/ca.srl" -sha256 -days 365 \
    -extfile "$ext_conf" -extensions v3_ext -out "$WORK/$name.crt" >/dev/null 2>&1
}

install_file() {
  local src="$1" dst="$2" mode="$3"
  cp "$src" "$dst.tmp.$$"
  chmod "$mode" "$dst.tmp.$$"
  mv -f "$dst.tmp.$$" "$dst"
}

# 仅维护者显式轮换测试 CA：重建 docker/certs/test-ca.{crt,key}（会改变 CA，客户端需重新安装信任）。
if [ "$ROTATE_CA" -eq 1 ]; then
  echo "gen-certs: 警告：正在重建仓库测试 CA（--rotate-ca）——已信任旧 CA 的浏览器/系统需要重新导入！" >&2
  issue_ca
  mkdir -p "$(dirname "$CA_CERT_SRC")" "$(dirname "$CA_KEY_SRC")"
  install_file "$WORK/ca.crt" "$CA_CERT_SRC" 0644
  install_file "$WORK/ca.key" "$CA_KEY_SRC" 0640
  echo "gen-certs: 已重建测试 CA: $CA_CERT_SRC（sha256=$(cert_fingerprint "$CA_CERT_SRC")）" >&2
fi

# CA 必须存在且可用；默认绝不自动重建测试 CA（保证客户端只需安装一次）。
if [ ! -s "$CA_CERT_SRC" ] || [ ! -s "$CA_KEY_SRC" ]; then
  if [ "$CUSTOM_CA" -eq 1 ]; then
    echo "gen-certs: 未找到自定义 CA 文件（FEEDSTOCK_CA_CERT/FEEDSTOCK_CA_KEY）：$CA_CERT_SRC / $CA_KEY_SRC" >&2
    echo "  - 请确认两个文件均存在且可读；脚本不会自动创建或轮换自定义 CA。" >&2
  else
    echo "gen-certs: 未找到仓库跟踪的测试 CA：$CA_CERT_SRC / $CA_KEY_SRC" >&2
    echo "  - 正常请从 git 恢复 docker/certs/test-ca.{crt,key}（不要删除/重建，否则客户端需重新安装信任）；" >&2
    echo "  - 维护者确需轮换时显式执行：bash scripts/gen-certs.sh --rotate-ca" >&2
  fi
  exit 1
fi
if ! cert_valid_for_days "$CA_CERT_SRC" 30; then
  if [ "$CUSTOM_CA" -eq 1 ]; then
    echo "gen-certs: 自定义 CA 已过期或 30 天内到期：$CA_CERT_SRC" >&2
    echo "  - 请由 CA 管理员续签/轮换后重试；脚本不会自动重签 CA。" >&2
  else
    echo "gen-certs: 测试 CA 已过期或 30 天内到期：$CA_CERT_SRC" >&2
    echo "  如确需轮换请显式执行：bash scripts/gen-certs.sh --rotate-ca（客户端需重新安装信任）。" >&2
  fi
  exit 1
fi
if ! cert_signed_by_ca "$CA_CERT_SRC" "$CA_CERT_SRC" || ! key_matches_cert "$CA_CERT_SRC" "$CA_KEY_SRC"; then
  if [ "$CUSTOM_CA" -eq 1 ]; then
    echo "gen-certs: 自定义 CA 证书/私钥损坏或不匹配：$CA_CERT_SRC / $CA_KEY_SRC" >&2
    echo "  - 请检查 FEEDSTOCK_CA_CERT（证书链首张为签发 CA）与 FEEDSTOCK_CA_KEY 是否匹配。" >&2
  else
    echo "gen-certs: 测试 CA 证书/私钥损坏或不匹配：$CA_CERT_SRC / $CA_KEY_SRC" >&2
    echo "  请从 git 恢复 docker/certs/test-ca.{crt,key}，或由维护者显式 --rotate-ca。" >&2
  fi
  exit 1
fi

# 把 CA 同步到运行期证书目录（叶子签发、容器挂载与验收脚本都读这里）。
cp "$CA_CERT_SRC" "$WORK/ca.crt"
cp "$CA_KEY_SRC" "$WORK/ca.key"
install_file "$CA_CERT_SRC" "$CERT_DIR/ca.crt" 0644
install_file "$CA_KEY_SRC" "$CERT_DIR/ca.key" 0640
CA_FP="$(cert_fingerprint "$CERT_DIR/ca.crt")"

reissue_center=0
if [ "$FORCE" -eq 1 ] || ! leaf_ok "$CERT_DIR/center.crt" "$CERT_DIR/center.key" "$CERT_DIR/ca.crt" "${CENTER_SANS[@]}"; then
  reissue_center=1
fi
if [ "$reissue_center" -eq 1 ]; then
  issue_leaf center "feedstock-center" "$CENTER_SAN_EXT"
  install_file "$WORK/center.crt" "$CERT_DIR/center.crt" 0644
  install_file "$WORK/center.key" "$CERT_DIR/center.key" 0640
  echo "gen-certs: 已签发 center 叶子证书（${CA_ISSUER_DESC}）"
fi

reissue_connector=0
if [ "$FORCE" -eq 1 ] || ! leaf_ok "$CERT_DIR/connector.crt" "$CERT_DIR/connector.key" "$CERT_DIR/ca.crt" "${CONNECTOR_SANS[@]}"; then
  reissue_connector=1
fi
if [ "$reissue_connector" -eq 1 ]; then
  issue_leaf connector "feedstock-connector" "$CONNECTOR_SAN_EXT"
  install_file "$WORK/connector.crt" "$CERT_DIR/connector.crt" 0644
  install_file "$WORK/connector.key" "$CERT_DIR/connector.key" 0640
  echo "gen-certs: 已签发 connector 叶子证书（${CA_ISSUER_DESC}）"
fi

if [ "$reissue_center" -eq 0 ] && [ "$reissue_connector" -eq 0 ]; then
  echo "gen-certs: 叶子证书有效，复用（--force 可重签叶子；${CA_KIND} 保持不变）"
fi

# 统一运行期权限：目录 0755、证书 0644、私钥 0640（容器内 center 以 uid 10001 + 宿主机主组读取）。
chmod 0755 "$CERT_DIR"
chmod 0644 "$CERT_DIR"/ca.crt "$CERT_DIR"/center.crt "$CERT_DIR"/connector.crt 2>/dev/null || true
chmod 0640 "$CERT_DIR"/ca.key "$CERT_DIR"/center.key "$CERT_DIR"/connector.key 2>/dev/null || true

echo "gen-certs: 证书目录 $CERT_DIR"
if [ "$CUSTOM_CA" -eq 1 ]; then
  echo "gen-certs: 自定义 CA 来源 $CA_CERT_SRC（脚本不会轮换或修改该 CA）"
else
  echo "gen-certs: 测试 CA 来源  $CA_CERT_SRC（固定；客户端只需安装一次）"
fi
echo "gen-certs: CA        $CERT_DIR/ca.crt  sha256=$CA_FP"
echo "gen-certs: center    $CERT_DIR/center.crt  sha256=$(cert_fingerprint "$CERT_DIR/center.crt")"
echo "gen-certs: connector $CERT_DIR/connector.crt  sha256=$(cert_fingerprint "$CERT_DIR/connector.crt")"
echo "gen-certs: center SAN    $CENTER_SAN_EXT"
echo "gen-certs: connector SAN $CONNECTOR_SAN_EXT"

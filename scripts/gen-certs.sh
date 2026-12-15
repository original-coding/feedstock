#!/usr/bin/env bash
# 生成 feedstock 本地/验收用组织 CA 与中心、连接器证书。
#
# 用法：
#   scripts/gen-certs.sh [--force] [--dir <certs-dir>]
#   EXTRA_SAN_IPS="192.168.1.20,10.0.0.8" scripts/gen-certs.sh
#
# 产物（默认 tmp/certs/）：
#   ca.crt ca.key center.crt center.key connector.crt connector.key
#
# 约定：
#   - CA 有效期 365 天；center/connector 证书有效期 365 天。
#   - center SAN: DNS:localhost, IP:127.0.0.1。
#   - connector SAN: 在 center SAN 基础上自动加入本机非回环 IPv4，以及 EXTRA_SAN_IPS；
#     用于跨设备/非回环负向测试。仍可用 EXTRA_SAN_IPS 显式追加。
#   - 幂等：已有且有效的证书直接复用；缺失、损坏、SAN 不含当前要求或 CA 不匹配时只重签对应叶子证书；
#     --force 重建 CA 与全部证书。
#   - 只输出路径与 SHA-256 指纹，不输出私钥内容。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
CERT_DIR="${CERT_DIR:-$ROOT/tmp/certs}"
FORCE=0

usage() {
  awk 'NR == 1 { next } /^#/ { sub(/^# ?/, ""); print; next } { exit }' "${BASH_SOURCE[0]}"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --force) FORCE=1; shift ;;
    --dir) CERT_DIR="${2:?--dir 需要参数}"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "gen-certs: 未知参数: $1" >&2; usage >&2; exit 2 ;;
  esac
done

for bin in openssl; do
  command -v "$bin" >/dev/null 2>&1 || { echo "gen-certs: 缺少命令 $bin" >&2; exit 1; }
done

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

# 组装 SAN 列表：换行分隔，去重保持顺序。
CENTER_SANS=("DNS:localhost" "IP:127.0.0.1")
mapfile -t LOCAL_IPS < <(detect_local_ips | awk '!seen[$0]++')
EXTRA_IPS=()
if [ -n "${EXTRA_SAN_IPS:-}" ]; then
  IFS=', ' read -r -a raw_extra <<< "${EXTRA_SAN_IPS}"
  for ip in "${raw_extra[@]}"; do
    [ -n "$ip" ] || continue
    EXTRA_IPS+=("$ip")
  done
fi
CONNECTOR_SANS=("${CENTER_SANS[@]}")
for ip in "${LOCAL_IPS[@]}" "${EXTRA_IPS[@]}"; do
  if [ -z "$ip" ]; then continue; fi
  if printf '%s\n' "${CONNECTOR_SANS[@]}" | grep -qx "IP:$ip"; then continue; fi
  CONNECTOR_SANS+=("IP:$ip")
done

san_ext() {
  local first=1 out=""
  for s in "$@"; do
    if [ $first -eq 1 ]; then out="$s"; first=0; else out="$out,$s"; fi
  done
  printf '%s' "$out"
}

CENTER_SAN_EXT="$(san_ext "${CENTER_SANS[@]}")"
CONNECTOR_SAN_EXT="$(san_ext "${CONNECTOR_SANS[@]}")"

write_ca_conf() {
  cat > "$WORK/ca.cnf" <<'EOF'
[req]
distinguished_name = dn
x509_extensions = v3_ca
prompt = no
[dn]
CN = feedstock local CA
O = feedstock
[v3_ca]
basicConstraints = critical,CA:TRUE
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

cert_sans() {
  openssl x509 -in "$1" -noout -ext subjectAltName 2>/dev/null | tail -n +2 | tr -d ' ' || true
}

cert_valid_for_days() {
  local file="$1" min_days="$2"
  openssl x509 -in "$file" -noout -checkend $((min_days * 86400)) >/dev/null 2>&1
}

cert_signed_by_ca() {
  local ca="$1" cert="$2"
  openssl verify -CAfile "$ca" "$cert" >/dev/null 2>&1
}

san_covers() {
  local cert="$1"; shift
  local have
  # 去掉输出里的空格，并把 IP Address: 归一为 IP:，使 DNS:localhost, IP Address:127.0.0.1 可比。
  have="$(cert_sans "$cert" | tr -d ' ' | sed 's/IPAddress:/IP:/g')"
  for want in "$@"; do
    local want_norm="${want// /}"
    want_norm="${want_norm/IP:/IP:}"
    case ",$have," in
      *",$want_norm,"*) ;;
      *) return 1 ;;
    esac
  done
  return 0
}

leaf_ok() {
  local cert="$1" key="$2" ca="$3"; shift 3
  [ -s "$cert" ] && [ -s "$key" ] || return 1
  cert_valid_for_days "$cert" 1 || return 1
  cert_signed_by_ca "$ca" "$cert" || return 1
  san_covers "$cert" "$@" || return 1
  # 确认私钥与证书公钥匹配（不输出密钥内容）。
  local cert_pub key_pub
  cert_pub="$(openssl x509 -in "$cert" -noout -pubkey 2>/dev/null | openssl sha256 2>/dev/null || true)"
  key_pub="$(openssl pkey -in "$key" -pubout 2>/dev/null | openssl sha256 2>/dev/null || true)"
  [ -n "$cert_pub" ] && [ "$cert_pub" = "$key_pub" ]
}

issue_ca() {
  write_ca_conf
  openssl genrsa -out "$WORK/ca.key" 2048 >/dev/null 2>&1
  openssl req -x509 -new -key "$WORK/ca.key" -sha256 -days 365 \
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

need_ca=0
if [ "$FORCE" -eq 1 ] || [ ! -s "$CERT_DIR/ca.crt" ] || [ ! -s "$CERT_DIR/ca.key" ]; then
  need_ca=1
elif ! cert_valid_for_days "$CERT_DIR/ca.crt" 1; then
  need_ca=1
elif ! cert_signed_by_ca "$CERT_DIR/ca.crt" "$CERT_DIR/ca.crt"; then
  need_ca=1
fi

if [ "$need_ca" -eq 0 ]; then
  # CA 与私钥是否匹配（否则视为损坏）。
  cert_pub="$(openssl x509 -in "$CERT_DIR/ca.crt" -noout -pubkey 2>/dev/null | openssl sha256 2>/dev/null || true)"
  key_pub="$(openssl pkey -in "$CERT_DIR/ca.key" -pubout 2>/dev/null | openssl sha256 2>/dev/null || true)"
  if [ -z "$cert_pub" ] || [ "$cert_pub" != "$key_pub" ]; then need_ca=1; fi
fi

# 复制现有 CA 到工作目录，供叶子证书签发/校验。
if [ "$need_ca" -eq 0 ]; then
  cp "$CERT_DIR/ca.key" "$WORK/ca.key"
  cp "$CERT_DIR/ca.crt" "$WORK/ca.crt"
else
  issue_ca
  install_file "$WORK/ca.crt" "$CERT_DIR/ca.crt" 0644
  install_file "$WORK/ca.key" "$CERT_DIR/ca.key" 0640
  echo "gen-certs: 已生成 CA (365 天)"
fi

reissue_center=0
if [ "$FORCE" -eq 1 ] || ! leaf_ok "$CERT_DIR/center.crt" "$CERT_DIR/center.key" "$CERT_DIR/ca.crt" "${CENTER_SANS[@]}"; then
  reissue_center=1
fi
if [ "$reissue_center" -eq 1 ]; then
  issue_leaf center "feedstock-center" "$CENTER_SAN_EXT"
  install_file "$WORK/center.crt" "$CERT_DIR/center.crt" 0644
  install_file "$WORK/center.key" "$CERT_DIR/center.key" 0640
  echo "gen-certs: 已签发 center 证书"
fi

reissue_connector=0
if [ "$FORCE" -eq 1 ] || ! leaf_ok "$CERT_DIR/connector.crt" "$CERT_DIR/connector.key" "$CERT_DIR/ca.crt" "${CONNECTOR_SANS[@]}"; then
  reissue_connector=1
fi
if [ "$reissue_connector" -eq 1 ]; then
  issue_leaf connector "feedstock-connector" "$CONNECTOR_SAN_EXT"
  install_file "$WORK/connector.crt" "$CERT_DIR/connector.crt" 0644
  install_file "$WORK/connector.key" "$CERT_DIR/connector.key" 0640
  echo "gen-certs: 已签发 connector 证书"
fi

if [ "$need_ca" -eq 0 ] && [ "$reissue_center" -eq 0 ] && [ "$reissue_connector" -eq 0 ]; then
  echo "gen-certs: 已有有效证书，复用（--force 可重建）"
fi

# 统一运行期权限：目录 0755、证书 0644、私钥 0640（容器内 center 以 uid 10001 + 宿主机主组读取）。
chmod 0755 "$CERT_DIR"
chmod 0644 "$CERT_DIR"/ca.crt "$CERT_DIR"/center.crt "$CERT_DIR"/connector.crt 2>/dev/null || true
chmod 0640 "$CERT_DIR"/ca.key "$CERT_DIR"/center.key "$CERT_DIR"/connector.key 2>/dev/null || true

echo "gen-certs: 证书目录 $CERT_DIR"
echo "gen-certs: CA        $CERT_DIR/ca.crt  sha256=$(cert_fingerprint "$CERT_DIR/ca.crt")"
echo "gen-certs: center    $CERT_DIR/center.crt  sha256=$(cert_fingerprint "$CERT_DIR/center.crt")"
echo "gen-certs: connector $CERT_DIR/connector.crt  sha256=$(cert_fingerprint "$CERT_DIR/connector.crt")"
echo "gen-certs: center SAN    $CENTER_SAN_EXT"
echo "gen-certs: connector SAN $CONNECTOR_SAN_EXT"

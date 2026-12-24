# feedstock 连接器部署 CA 系统信任辅助函数库（source-only；不直接执行）。
#
# 用法（在安装器/实例控制入口中）:
#   . "$SCRIPT_DIR/connector-ca-trust.sh"
#   ca_trust_inspect <ca_file>          # 检查是否已受系统信任，结果写入 CA_TRUST_* 全局变量
#   ca_trust_install <ca_file> <0|1>    # 安装并复检；参数 1 表示允许交互输入 sudo 密码
#   ca_trust_apply_host <ca_file> <auto|yes|no> <0|1>
#                                       # 安装器/实例 setup 的宿主信任流程（检查→确认→安装→结果）
#   ca_trust_update_install_env <file> <state> [store]  # 更新 install.env 的信任状态字段
#
# 支持发行版：Debian/Ubuntu、RHEL/Fedora、SUSE、Arch、Alpine。检查优先用 openssl 校验
# CA 首张证书对系统 CA bundle；openssl 或系统 bundle 不可用时回退比对已安装锚文件
# （feedstock-connector-ca.crt）内容；无法确认视为未信任。安装写入约定锚文件并运行对应
# 发行版更新命令；不修改浏览器独立 NSS 信任库。输出与错误信息不包含证书内容或秘密。
#
# 测试接缝（仅供自动化测试；生产不设置）:
#   CONNECTOR_CA_TRUST_ROOT    以该目录为根模拟 /etc、/usr 等系统路径（不触碰真实宿主信任）
#   CONNECTOR_CA_TRUST_EUID    覆盖当前有效 UID（模拟 root/普通用户分支）
# 测试通过 PATH mock openssl/sudo/install/update-* 等命令，不真实修改宿主系统信任。

# 锚文件名在所有发行版保持一致（与 docs/connector-setup.md、中心安装器文档约定一致）。
CA_TRUST_ANCHOR_NAME="feedstock-connector-ca.crt"

# 结果全局变量（初始值，便于调用方 set -u 下安全读取）。
CA_TRUST_ROOT=""
CA_TRUST_PLATFORM=""
CA_TRUST_PLATFORM_LABEL=""
CA_TRUST_BUNDLE=""
CA_TRUST_ANCHOR=""
CA_TRUST_ANCHOR_DIR=""
CA_TRUST_UPDATE_CMD=""
CA_TRUST_STORE=""
CA_TRUST_STATUS=""
CA_TRUST_DETAIL=""
CA_TRUST_MANUAL_COMMAND=""
CA_TRUST_INSTALL_RESULT=""
CA_TRUST_INSTALL_MESSAGE=""
CA_TRUST_ACTION=""
CA_TRUST_SUMMARY=""

ca_trust_fs_root() {
  local r="${CONNECTOR_CA_TRUST_ROOT:-}"
  while [ -n "$r" ] && [ "${r%/}" != "$r" ]; do
    r="${r%/}"
  done
  printf '%s' "$r"
}

ca_trust_effective_uid() {
  printf '%s' "${CONNECTOR_CA_TRUST_EUID:-${EUID:-$(id -u 2>/dev/null || printf '0')}}"
}

# 取 PEM 中的首张 CERTIFICATE 块（去掉 CR）。
ca_trust_first_cert() {
  local file="${1:-}"
  [ -f "$file" ] && [ -r "$file" ] || return 0
  awk '
    { gsub(/\r$/, "") }
    /^-----BEGIN CERTIFICATE-----$/ { f = 1 }
    f { print }
    f && /^-----END CERTIFICATE-----$/ { exit }
  ' "$file" 2>/dev/null || true
}

# 去掉空白，便于比较 PEM 块内容是否一致。
ca_trust_norm_pem() {
  tr -d ' \t\r\n' 2>/dev/null || true
}

ca_trust_anchor_matches() { # ca_file anchor_file
  local ca_file="${1:-}" anchor_file="${2:-}" a b
  [ -f "$ca_file" ] && [ -f "$anchor_file" ] || return 1
  a="$(ca_trust_first_cert "$ca_file" | ca_trust_norm_pem)"
  b="$(ca_trust_first_cert "$anchor_file" | ca_trust_norm_pem)"
  [ -n "$a" ] && [ "$a" = "$b" ]
}

# 识别发行版并填充 bundle/锚目录/更新命令/手工命令。$1 为可选 CA 文件路径（用于手工命令）。
ca_trust_detect() {
  local ca_file="${1:-}" root os_id="" os_like="" marker="" candidate
  local id_norm=""

  root="$(ca_trust_fs_root)"
  CA_TRUST_ROOT="$root"
  CA_TRUST_PLATFORM="unknown"
  CA_TRUST_PLATFORM_LABEL=""
  CA_TRUST_BUNDLE=""
  CA_TRUST_ANCHOR=""
  CA_TRUST_ANCHOR_DIR=""
  CA_TRUST_UPDATE_CMD=""
  CA_TRUST_STORE=""
  CA_TRUST_MANUAL_COMMAND=""

  if [ -f "$root/etc/os-release" ]; then
    os_id="$(sed -n 's/^ID=//p' "$root/etc/os-release" 2>/dev/null | head -n1 | tr -d '"' | tr -d "'" | tr -d ' ')"
    os_like="$(sed -n 's/^ID_LIKE=//p' "$root/etc/os-release" 2>/dev/null | head -n1 | tr -d '"' | tr -d "'" | tr -d ' ')"
  fi
  if [ -f "$root/etc/alpine-release" ]; then
    marker="alpine"
  elif [ -f "$root/etc/debian_version" ]; then
    marker="debian"
  elif [ -f "$root/etc/redhat-release" ]; then
    marker="rhel"
  elif [ -f "$root/etc/arch-release" ]; then
    marker="arch"
  elif [ -f "$root/etc/SuSE-release" ]; then
    marker="suse"
  fi

  id_norm="${os_id} ${os_like}"
  case "$id_norm" in
    *debian*|*ubuntu*|*linuxmint*|*raspbian*|*kali*|*pop_os*|*pop\!_os*)
      CA_TRUST_PLATFORM="debian"
      ;;
    *alpine*)
      CA_TRUST_PLATFORM="alpine"
      ;;
    *rhel*|*fedora*|*centos*|*rocky*|*almalinux*|*amzn*|*ol\ *)
      CA_TRUST_PLATFORM="rhel"
      ;;
    *suse*|*sles*|*opensuse*)
      CA_TRUST_PLATFORM="suse"
      ;;
    *arch*|*manjaro*|*endeavouros*)
      CA_TRUST_PLATFORM="arch"
      ;;
    *)
      case "$marker" in
        debian|alpine|rhel|suse|arch) CA_TRUST_PLATFORM="$marker" ;;
      esac
      ;;
  esac

  # 未识别标记时按锚目录与更新命令回退探测（真实宿主通常可由 os-release 命中）。
  if [ "$CA_TRUST_PLATFORM" = "unknown" ]; then
    if [ -d "$root/etc/ca-certificates/trust-source/anchors" ] && command -v trust >/dev/null 2>&1; then
      CA_TRUST_PLATFORM="arch"
    elif [ -d "$root/etc/pki/trust/anchors" ] && command -v update-ca-certificates >/dev/null 2>&1; then
      CA_TRUST_PLATFORM="suse"
    elif [ -d "$root/etc/pki/ca-trust/source/anchors" ] && command -v update-ca-trust >/dev/null 2>&1; then
      CA_TRUST_PLATFORM="rhel"
    elif [ -d "$root/usr/local/share/ca-certificates" ] && command -v update-ca-certificates >/dev/null 2>&1; then
      if [ -f "$root/etc/alpine-release" ]; then
        CA_TRUST_PLATFORM="alpine"
      else
        CA_TRUST_PLATFORM="debian"
      fi
    fi
  fi

  case "$CA_TRUST_PLATFORM" in
    debian)
      CA_TRUST_PLATFORM_LABEL="Debian/Ubuntu"
      CA_TRUST_ANCHOR_DIR="$root/usr/local/share/ca-certificates"
      CA_TRUST_UPDATE_CMD="update-ca-certificates"
      for candidate in /etc/ssl/certs/ca-certificates.crt; do
        if [ -r "$root$candidate" ]; then CA_TRUST_BUNDLE="$root$candidate"; break; fi
      done
      ;;
    alpine)
      CA_TRUST_PLATFORM_LABEL="Alpine"
      CA_TRUST_ANCHOR_DIR="$root/usr/local/share/ca-certificates"
      CA_TRUST_UPDATE_CMD="update-ca-certificates"
      for candidate in /etc/ssl/cert.pem /etc/ssl/certs/ca-certificates.crt; do
        if [ -r "$root$candidate" ]; then CA_TRUST_BUNDLE="$root$candidate"; break; fi
      done
      ;;
    rhel)
      CA_TRUST_PLATFORM_LABEL="RHEL/Fedora"
      CA_TRUST_ANCHOR_DIR="$root/etc/pki/ca-trust/source/anchors"
      CA_TRUST_UPDATE_CMD="update-ca-trust extract"
      for candidate in /etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem /etc/pki/tls/certs/ca-bundle.crt; do
        if [ -r "$root$candidate" ]; then CA_TRUST_BUNDLE="$root$candidate"; break; fi
      done
      ;;
    suse)
      CA_TRUST_PLATFORM_LABEL="SUSE"
      CA_TRUST_ANCHOR_DIR="$root/etc/pki/trust/anchors"
      CA_TRUST_UPDATE_CMD="update-ca-certificates"
      for candidate in /etc/ssl/ca-bundle.pem /var/lib/ca-certificates/ca-bundle.pem; do
        if [ -r "$root$candidate" ]; then CA_TRUST_BUNDLE="$root$candidate"; break; fi
      done
      ;;
    arch)
      CA_TRUST_PLATFORM_LABEL="Arch"
      CA_TRUST_ANCHOR_DIR="$root/etc/ca-certificates/trust-source/anchors"
      CA_TRUST_UPDATE_CMD="trust extract-compat"
      for candidate in /etc/ca-certificates/extracted/tls-ca-bundle.pem /etc/ssl/certs/ca-certificates.crt; do
        if [ -r "$root$candidate" ]; then CA_TRUST_BUNDLE="$root$candidate"; break; fi
      done
      ;;
    *)
      CA_TRUST_PLATFORM="unknown"
      CA_TRUST_PLATFORM_LABEL="未知 Linux 发行版"
      ;;
  esac

  if [ -n "$CA_TRUST_ANCHOR_DIR" ]; then
    CA_TRUST_ANCHOR="$CA_TRUST_ANCHOR_DIR/$CA_TRUST_ANCHOR_NAME"
    CA_TRUST_STORE="$CA_TRUST_ANCHOR"
    if [ -n "$ca_file" ] && [ -n "$CA_TRUST_UPDATE_CMD" ]; then
      CA_TRUST_MANUAL_COMMAND="sudo install -m 0644 \"$ca_file\" \"$CA_TRUST_ANCHOR\" && sudo $CA_TRUST_UPDATE_CMD"
    fi
  fi
  return 0
}

# 检查 CA 是否已受系统信任：
#   退出码 0=已信任；1=未信任/无法确认；2=CA 文件缺失或无效。
# 结果同时写入 CA_TRUST_STATUS（trusted|untrusted|ca_missing）、CA_TRUST_DETAIL、
# CA_TRUST_STORE、CA_TRUST_MANUAL_COMMAND 等全局变量。
ca_trust_inspect() {
  local ca_file="${1:-}" first_cert="" tmp_cert="" rc=1

  CA_TRUST_STATUS="untrusted"
  CA_TRUST_DETAIL=""
  CA_TRUST_BUNDLE=""
  CA_TRUST_ANCHOR=""
  CA_TRUST_ANCHOR_DIR=""
  CA_TRUST_UPDATE_CMD=""
  CA_TRUST_STORE=""
  CA_TRUST_MANUAL_COMMAND=""

  if [ -z "$ca_file" ] || [ ! -f "$ca_file" ] || [ ! -r "$ca_file" ] || [ ! -s "$ca_file" ]; then
    CA_TRUST_PLATFORM="unknown"
    CA_TRUST_PLATFORM_LABEL=""
    CA_TRUST_STATUS="ca_missing"
    CA_TRUST_DETAIL="CA 文件缺失或不可读"
    CA_TRUST_MANUAL_COMMAND=""
    return 2
  fi
  first_cert="$(ca_trust_first_cert "$ca_file")"
  if [ -z "$first_cert" ]; then
    ca_trust_detect "$ca_file"
    CA_TRUST_STATUS="ca_missing"
    CA_TRUST_DETAIL="CA 文件无效（未找到 CERTIFICATE 证书块）"
    CA_TRUST_MANUAL_COMMAND=""
    return 2
  fi
  ca_trust_detect "$ca_file"

  if [ "$CA_TRUST_PLATFORM" = "unknown" ]; then
    CA_TRUST_DETAIL="未识别的 Linux 发行版，无法自动检查系统信任"
    return 1
  fi

  if [ -n "$CA_TRUST_BUNDLE" ] && [ -r "$CA_TRUST_BUNDLE" ] && command -v openssl >/dev/null 2>&1; then
    tmp_cert="$(mktemp "${TMPDIR:-/tmp}/feedstock-ca-check.XXXXXX" 2>/dev/null || true)"
    if [ -n "$tmp_cert" ]; then
      printf '%s\n' "$first_cert" >"$tmp_cert" 2>/dev/null || true
      if openssl verify -CAfile "$CA_TRUST_BUNDLE" -no-CApath -no-CAstore "$tmp_cert" >/dev/null 2>&1; then
        CA_TRUST_STATUS="trusted"
        CA_TRUST_DETAIL="CA 首张证书已在系统 CA bundle 中"
        rc=0
      else
        CA_TRUST_STATUS="untrusted"
        CA_TRUST_DETAIL="CA 首张证书不在系统 CA bundle 中"
        rc=1
      fi
      rm -f -- "$tmp_cert" 2>/dev/null || true
      return "$rc"
    fi
  fi

  # openssl 或系统 CA bundle 不可用时回退：锚文件内容与 CA 首张证书一致即视为已信任。
  if [ -n "$CA_TRUST_ANCHOR" ] && [ -f "$CA_TRUST_ANCHOR" ] && ca_trust_anchor_matches "$ca_file" "$CA_TRUST_ANCHOR"; then
    CA_TRUST_STATUS="trusted"
    CA_TRUST_DETAIL="系统 CA bundle/openssl 不可用；已安装锚文件内容与 CA 首张证书一致"
    return 0
  fi
  CA_TRUST_STATUS="untrusted"
  CA_TRUST_DETAIL="无法确认系统信任（缺少 openssl 或可读的系统 CA bundle，且未找到匹配的锚文件）"
  return 1
}

# 安装 CA 到系统信任并复检：
#   $1 CA 文件；$2 是否允许交互输入 sudo 密码（1=交互 sudo；0=仅 sudo -n / root）。
# 退出码 0=安装且复检通过（或已信任）；1=失败。结果写入 CA_TRUST_INSTALL_RESULT
# （installed|failed）与 CA_TRUST_INSTALL_MESSAGE；失败时保留 CA_TRUST_MANUAL_COMMAND。
ca_trust_install() {
  local ca_file="${1:-}" allow_password="${2:-0}"
  local uid="" anchor="" anchor_dir="" tmp_cert="" update_cmd="${CA_TRUST_UPDATE_CMD:-}"
  local -a prefix=()
  local -a update_words=()

  CA_TRUST_INSTALL_RESULT="failed"
  CA_TRUST_INSTALL_MESSAGE=""

  if [ -z "$ca_file" ] || [ ! -f "$ca_file" ] || [ ! -r "$ca_file" ] || [ ! -s "$ca_file" ]; then
    CA_TRUST_INSTALL_MESSAGE="CA 文件缺失或不可读，无法安装系统信任"
    return 1
  fi
  if ca_trust_inspect "$ca_file"; then
    CA_TRUST_INSTALL_RESULT="installed"
    CA_TRUST_INSTALL_MESSAGE="部署 CA 已受系统信任，无需安装"
    return 0
  fi
  if [ "$CA_TRUST_STATUS" = "ca_missing" ]; then
    CA_TRUST_INSTALL_MESSAGE="CA 文件不可用：$CA_TRUST_DETAIL"
    return 1
  fi
  if [ "$CA_TRUST_PLATFORM" = "unknown" ]; then
    CA_TRUST_INSTALL_MESSAGE="未识别的 Linux 发行版，无法自动安装系统信任"
    return 1
  fi
  anchor="$CA_TRUST_ANCHOR"
  anchor_dir="$(dirname -- "$anchor")"
  update_cmd="$CA_TRUST_UPDATE_CMD"
  if [ ! -d "$anchor_dir" ]; then
    CA_TRUST_INSTALL_MESSAGE="系统信任锚目录不存在：$anchor_dir"
    return 1
  fi
  read -r -a update_words <<<"$update_cmd"
  if [ "${#update_words[@]}" -eq 0 ] || ! command -v "${update_words[0]}" >/dev/null 2>&1; then
    CA_TRUST_INSTALL_MESSAGE="缺少系统信任更新命令：${update_words[0]:-未知}"
    return 1
  fi

  uid="$(ca_trust_effective_uid)"
  if [ "$uid" != "0" ]; then
    if ! command -v sudo >/dev/null 2>&1; then
      CA_TRUST_INSTALL_MESSAGE="安装系统信任需要 root 或 sudo（当前用户无权限）"
      return 1
    fi
    if [ "$allow_password" = "1" ]; then
      prefix=(sudo)
    else
      prefix=(sudo -n)
    fi
  fi

  if ! "${prefix[@]}" install -m 0644 -- "$ca_file" "$anchor" >/dev/null 2>&1; then
    if [ "$uid" != "0" ] && [ "$allow_password" != "1" ]; then
      CA_TRUST_INSTALL_MESSAGE="需要 root 或免密 sudo 权限（当前用户无权限，且未提供密码），未安装"
    else
      CA_TRUST_INSTALL_MESSAGE="复制 CA 到系统信任锚文件失败：$anchor（请检查权限）"
    fi
    return 1
  fi
  if ! "${prefix[@]}" "${update_words[@]}" >/dev/null 2>&1; then
    CA_TRUST_INSTALL_MESSAGE="更新系统信任库失败（${update_cmd}）；锚文件已写入 ${anchor}，但系统 bundle 未更新"
    return 1
  fi

  if ca_trust_inspect "$ca_file" && [ "$CA_TRUST_STATUS" = "trusted" ]; then
    CA_TRUST_INSTALL_RESULT="installed"
    CA_TRUST_INSTALL_MESSAGE="部署 CA 已安装到系统受信任根证书存储（${CA_TRUST_STORE}）"
    return 0
  fi
  CA_TRUST_INSTALL_MESSAGE="安装后复检仍未在系统信任中找到该 CA"
  return 1
}

# 安装器/实例 setup 的宿主信任流程：
#   $1 CA 文件；$2 auto|yes|no；$3 是否交互（1=可提示/可输入 sudo 密码）。
# 退出码恒为 0（信任失败不阻塞安装）；结果写入 CA_TRUST_ACTION
# （already_trusted|installed|failed|skipped|missing|declined）、CA_TRUST_SUMMARY、
# CA_TRUST_MANUAL_COMMAND、CA_TRUST_STORE。
ca_trust_apply_host() {
  local ca_file="${1:-}" mode="${2:-auto}" interactive="${3:-0}" ans="" install=1

  CA_TRUST_ACTION=""
  CA_TRUST_SUMMARY=""
  CA_TRUST_MANUAL_COMMAND=""
  CA_TRUST_STORE=""

  if [ -z "$ca_file" ] || [ ! -f "$ca_file" ] || [ ! -r "$ca_file" ] || [ ! -s "$ca_file" ]; then
    CA_TRUST_ACTION="missing"
    CA_TRUST_SUMMARY="未安装（系统信任模式或无本地 CA 文件，跳过自动检查与安装）"
    return 0
  fi
  case "$mode" in
    auto|yes|no) ;;
    *) mode="auto" ;;
  esac
  if [ "$mode" = "no" ]; then
    # 真正跳过系统信任检查：不调用 openssl、不读取系统 bundle；仅识别目标以给出跳过说明与手工命令。
    ca_trust_detect "$ca_file"
    CA_TRUST_ACTION="skipped"
    CA_TRUST_SUMMARY="已跳过（未检查系统信任；已通过 --no-trust-system-ca 跳过检查与安装；可手动导入 CA 或运行 feedstock-connector ca trust）"
    return 0
  fi

  # 非零退出表示未信任/CA 不可用（属于正常分支）；避免调用方 set -e 提前退出。
  ca_trust_inspect "$ca_file" || true
  case "$CA_TRUST_STATUS" in
    trusted)
      CA_TRUST_ACTION="already_trusted"
      CA_TRUST_SUMMARY="已信任（无需安装；${CA_TRUST_STORE:-系统信任库}）"
      return 0
      ;;
    ca_missing)
      CA_TRUST_ACTION="missing"
      CA_TRUST_SUMMARY="未安装（本地 CA 文件不可用：${CA_TRUST_DETAIL}）"
      return 0
      ;;
  esac

  local declined_reason="已选择不安装"
  if [ "$mode" = "auto" ] && [ "$interactive" = "1" ]; then
    printf '系统信任：未检测到部署 CA 已受信任。是否将部署 CA 安装到系统受信任根证书存储？[Y/n]: ' >&2
    if IFS= read -r ans; then
      case "$ans" in
        ''|y|Y|yes|YES|Yes|是) ;;
        *) install=0 ;;
      esac
    else
      # EOF 或读取失败不能被当作空回车（默认是）；一律取消安装并如实报告。
      install=0
      declined_reason="未读取到确认输入（EOF 或读取失败），已取消安装"
    fi
  fi
  if [ "$install" -ne 1 ]; then
    CA_TRUST_ACTION="declined"
    CA_TRUST_SUMMARY="未安装（${declined_reason}；可手动导入 CA 或运行 feedstock-connector ca trust）"
    if [ -z "$CA_TRUST_MANUAL_COMMAND" ]; then
      ca_trust_detect "$ca_file"
    fi
    return 0
  fi

  local allow_password=0
  [ "$interactive" = "1" ] && allow_password=1
  if ca_trust_install "$ca_file" "$allow_password"; then
    CA_TRUST_ACTION="installed"
    CA_TRUST_SUMMARY="已安装（${CA_TRUST_STORE:-系统信任库}）"
  else
    CA_TRUST_ACTION="failed"
    CA_TRUST_SUMMARY="未安装（${CA_TRUST_INSTALL_MESSAGE}）"
  fi
  return 0
}

# 把 CA_TRUST_ACTION 映射为 install.env 的 CA_TRUST_STATE 稳定取值。
ca_trust_action_state() {
  case "${1:-${CA_TRUST_ACTION:-}}" in
    already_trusted) printf 'trusted' ;;
    installed) printf 'installed' ;;
    skipped) printf 'skipped' ;;
    missing) printf 'missing' ;;
    declined) printf 'declined' ;;
    *) printf 'not_installed' ;;
  esac
}

# 更新 install.env 的 CA_TRUST_STATE / CA_TRUST_STORE（保留其余行与顺序；原子替换）。
#   $1 install.env 路径；$2 state；$3 可选 store 路径。
ca_trust_update_install_env() {
  local file="${1:-}" state="${2:-}" store="${3:-}" tmp="" line="" found_state=0 found_store=0 qstore=""

  [ -n "$file" ] && [ -f "$file" ] || return 0
  if declare -F env_quote >/dev/null 2>&1; then
    qstore="$(env_quote "$store")"
  else
    qstore="$store"
  fi
  tmp="$file.tmp.$$"
  if ! {
    while IFS= read -r line || [ -n "$line" ]; do
      case "$line" in
        CA_TRUST_STATE=*)
          printf 'CA_TRUST_STATE=%s\n' "$state"
          found_state=1
          ;;
        CA_TRUST_STORE=*)
          if [ -n "$store" ]; then printf 'CA_TRUST_STORE=%s\n' "$qstore"; fi
          found_store=1
          ;;
        *)
          printf '%s\n' "$line"
          ;;
      esac
    done <"$file"
    [ "$found_state" -eq 1 ] || printf 'CA_TRUST_STATE=%s\n' "$state"
    [ -z "$store" ] || [ "$found_store" -eq 1 ] || printf 'CA_TRUST_STORE=%s\n' "$qstore"
  } >"$tmp"; then
    rm -f -- "$tmp" 2>/dev/null || true
    return 1
  fi
  chmod 0644 "$tmp" 2>/dev/null || true
  if ! mv -f -- "$tmp" "$file" 2>/dev/null; then
    rm -f -- "$tmp" 2>/dev/null || true
    return 1
  fi
  return 0
}

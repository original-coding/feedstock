#!/usr/bin/env bash
# feedstock 连接器全局 CLI 安装辅助（供连接器安装器 source 或直接调用）。
#
# 职责：
#   - 选择并校验全局 CLI 目标位置（root: /usr/local/bin/feedstock-connector；普通用户: ~/.local/bin/feedstock-connector；
#     --cli-dir <目录> 覆盖）；
#   - 冲突处理：目标不存在则安装；本项目 marker 文件自动更新；未知同名文件交互询问（默认取消），
#     非交互拒绝并提示 --cli-dir / --force-cli；--force-cli 显式覆盖；绝不静默覆盖未知文件；
#   - 原子写入模板（0755），替换版本占位符 @FEEDSTOCK_CONNECTOR_VERSION@；
#   - 在 <安装目录>/install.env 中写入/更新 GLOBAL_CLI_PATH；
#   - 校验安装目录后原子更新当前实例指针（${XDG_CONFIG_HOME:-~/.config}/feedstock-connector/current，
#     目录 0700、文件 0600）；
#   - 检测 PATH；不在 PATH 时打印 shell 配置命令（不自动修改 profile）。
# 不依赖 Docker/网络，不打印任何秘密。
#
# 直接执行子命令：
#   connector-cli-install.sh install --template <模板> --install-dir <安装目录> [--version <版本>]
#                                    [--cli-dir <目录>] [--force-cli] [--non-interactive]
#   connector-cli-install.sh check   --template <模板> [--cli-dir <目录>] [--force-cli]
#   connector-cli-install.sh path    [--cli-dir <目录>]
#   connector-cli-install.sh write-pointer <安装目录>
#   connector-cli-install.sh path-hint <CLI 目录>
#   connector-cli-install.sh --help
#
# 退出码：0 成功；2 参数/目标/模板/安装目录/指针校验失败；3 未知同名文件冲突（未覆盖或已取消）；
#         1 写入等 I/O 失败。
#
# 供安装器 source 使用（推荐顺序）：
#   1. 安装好 app/data 布局、connector.sh 与 install.env（含 INSTALL_FORMAT=1、INSTALL_KIND、SOURCE_VERSION）；
#   2. source connector-cli-install.sh
#   3. connector_cli_install --template <包内 connector-cli.sh> --install-dir <安装目录> \
#          [--version <版本>] [--cli-dir <目录>] [--force-cli] [--non-interactive]
#      成功后：stdout 为已安装 CLI 路径；全局变量 CONNECTOR_CLI_PATH / CONNECTOR_CLI_TARGET 同步设置；
#      安装结果（成功/失败提示与 PATH 提示）写到 stderr；install.env 的 GLOBAL_CLI_PATH 与当前实例指针已更新。
# 也提供 connector_cli_default_dir / connector_cli_write_pointer / connector_cli_path_hint 等函数。
set -uo pipefail

CONNECTOR_CLI_MARKER='# feedstock-connector-managed: v1'
# 拆开书写，避免安装器替换版本占位符时改坏本辅助的判断值。
CONNECTOR_CLI_PLACEHOLDER='@FEEDSTOCK_CONNECTOR''_VERSION@'
CONNECTOR_CLI_NAME='feedstock-connector'
CONNECTOR_AGENT_DOWNLOAD_NAME='feedstock-connector-download'
CONNECTOR_AGENT_INGEST_NAME='feedstock-connector-ingest'
CONNECTOR_CLI_VALID_KINDS='container standalone windows'

# 输出/结果变量（避免依赖动态作用域）。
CONNECTOR_CLI_ERROR=''
CONNECTOR_CLI_HINT=''
CONNECTOR_CLI_DIR=''
CONNECTOR_CLI_TARGET=''
CONNECTOR_CLI_PATH=''
CONNECTOR_CLI_STATE=''
CONNECTOR_CLI_INSTALL_DIR=''
CONNECTOR_CLI_POINTER_PATH=''
CONNECTOR_CLI_POINTER_ERROR=''

connector_cli_err() {
  local msg="$1" hint="${2:-}"
  printf 'connector-cli-install: %s\n' "$msg" >&2
  if [ -n "$hint" ]; then printf '下一步: %s\n' "$hint" >&2; fi
}

connector_cli_print_error() {
  local msg="$1" hint="${2:-}"
  printf 'connector-cli-install: %s\n' "$msg" >&2
  if [ -n "$hint" ]; then printf '下一步: %s\n' "$hint" >&2; fi
}

# ---------------------------------------------------------------------------
# 帮助
# ---------------------------------------------------------------------------
connector_cli_print_help() {
  cat <<'EOF'
feedstock 连接器全局 CLI 安装辅助

用法:
  connector-cli-install.sh install --template <模板> --install-dir <安装目录>
                                   [--version <版本>] [--cli-dir <目录>] [--force-cli] [--non-interactive]
                                   [--download-tool <文件> --ingest-tool <文件>]
  connector-cli-install.sh check   --template <模板> [--cli-dir <目录>] [--force-cli]
                                   [--download-tool <文件> --ingest-tool <文件>]
  connector-cli-install.sh path    [--cli-dir <目录>]
  connector-cli-install.sh write-pointer <安装目录>
  connector-cli-install.sh path-hint <CLI 目录>
  connector-cli-install.sh --help

子命令:
  install         安装/更新全局 CLI 到目标位置，写入 install.env 的 GLOBAL_CLI_PATH，并更新当前实例指针
  check           不写入任何文件，只输出目标状态: absent / managed / conflict / force
                  （absent/managed/force 退出 0；conflict 退出 3；参数或目标损坏退出 2）
  path            只计算并打印目标 CLI 路径（不创建目录、不写入）
  write-pointer   校验安装目录后，仅原子更新当前实例指针
  path-hint       检查 CLI 目录是否在 PATH 中；不在时打印 shell 配置命令（不修改 profile）
  --help, -h      显示本帮助

选项:
  --template <文件>      全局 CLI 模板（connector-cli.sh，含所有权 marker；必需）
  --download-tool <文件>  agent 下载工具（feedstock-connector-download；与 --ingest-tool 一起提供）
  --ingest-tool <文件>    agent 接入工具（feedstock-connector-ingest；与 --download-tool 一起提供）
  --install-dir <目录>   连接器安装目录（含 install.env 与 connector.sh；install 必需）
  --version <版本>       替换模板中的 @FEEDSTOCK_CONNECTOR_VERSION@；省略时读取 install.env 的 SOURCE_VERSION
  --cli-dir <目录>       覆盖全局 CLI 目标目录（默认 root: /usr/local/bin；普通用户: ~/.local/bin）
  --force-cli            目标为未知同名文件时显式覆盖（不询问）
  --non-interactive      非交互模式：未知同名文件直接拒绝（退出 3），不询问

安装位置与冲突:
  - 目标不存在: 安装（原子写，权限 0755）。
  - 目标为本项目 marker（# feedstock-connector-managed: v1）文件: 自动更新。
  - 目标为其他程序的文件: 交互模式询问“清空并替换 / 取消并改用 --cli-dir”（默认取消）；
    非交互（stdin 不是 TTY 或指定 --non-interactive）直接拒绝并提示 --cli-dir / --force-cli；
    --force-cli 显式覆盖。不会静默覆盖未知文件。
  - 目标为符号链接时按未知文件处理；--force-cli 只替换链接本身，不写穿链接目标。
  - 目标为目录时拒绝安装（即使 --force-cli）。

当前实例指针:
  - 位置: ${XDG_CONFIG_HOME:-$HOME/.config}/feedstock-connector/current；目录 0700、文件 0600、单行绝对路径。
  - install 成功且安装目录校验通过后自动更新指针；仅当安装目录含 install.env（INSTALL_FORMAT=1、
    INSTALL_KIND 合法）与 connector.sh 时才写入。

PATH 提示:
  - 安装后检查 CLI 目录是否在当前 PATH 中；不在时打印 export PATH 与 ~/.bashrc / ~/.profile 配置示例，
    不会自动修改 shell profile。

示例:
  connector-cli-install.sh install --template ./connector-cli.sh \
    --install-dir "$HOME/.local/share/feedstock-connector" --version 0.1.0
  connector-cli-install.sh install --template ./connector-cli.sh \
    --install-dir /opt/feedstock-connector --cli-dir "$HOME/.local/bin"
  connector-cli-install.sh check --template ./connector-cli.sh --cli-dir "$HOME/.local/bin"
  connector-cli-install.sh path --cli-dir "$HOME/.local/bin"
  connector-cli-install.sh write-pointer /opt/feedstock-connector
  connector-cli-install.sh path-hint "$HOME/.local/bin"

说明:
  - 本辅助只安装全局 CLI 并更新指针，不安装连接器运行时；连接器布局（app/、data/、connector.sh）由安装器负责。
  - 不打印 PAT、连接器凭据或私钥；不访问网络。
EOF
}

# ---------------------------------------------------------------------------
# 基础函数
# ---------------------------------------------------------------------------
connector_cli_default_dir() {
  local uid="${1:-$(id -u)}"
  if [ "$uid" = "0" ]; then
    printf '/usr/local/bin/feedstock-connector'
    return 0
  fi
  if [ -z "${HOME:-}" ]; then
    return 1
  fi
  printf '%s/.local/bin/feedstock-connector' "$HOME"
}

connector_cli_strip_slashes() {
  local p="$1"
  while [ "${p%/}" != "$p" ] && [ "$p" != "/" ]; do p="${p%/}"; done
  printf '%s' "$p"
}

connector_cli_env_quote() {
  local v="${1-}"
  case "$v" in
    *$'\n'*|*$'\r'*) return 1 ;;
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

connector_cli_env_unquote() {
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

connector_cli_env_file_get() {
  local file="$1" key="$2" line=""
  [ -f "$file" ] || return 0
  line="$(grep -m1 "^${key}=" "$file" 2>/dev/null || true)"
  if [ -z "$line" ]; then
    line="$(head -n 1 "$file" 2>/dev/null | sed $'1s/^\xEF\xBB\xBF//' | grep -m1 "^${key}=" 2>/dev/null || true)"
  fi
  [ -n "$line" ] || return 0
  line="${line%$'\r'}"
  connector_cli_env_unquote "${line#*=}"
}

# ---------------------------------------------------------------------------
# 安装目录校验（与全局 CLI 的严格校验一致）
# ---------------------------------------------------------------------------
connector_cli_validate_install_dir() {
  local dir="$1" norm resolved envf fmt kind
  CONNECTOR_CLI_ERROR=''
  CONNECTOR_CLI_HINT=''
  CONNECTOR_CLI_INSTALL_DIR=''
  norm="$(connector_cli_strip_slashes "$dir")"
  if [ -z "$norm" ] || [ "$norm" = "/" ]; then
    CONNECTOR_CLI_ERROR="安装目录非法: ${dir:-空}"
    CONNECTOR_CLI_HINT="请传入连接器安装目录"
    return 1
  fi
  case "$norm" in
    /*) ;;
    *)
      CONNECTOR_CLI_ERROR="安装目录必须是绝对路径: $dir"
      CONNECTOR_CLI_HINT="请传入绝对路径安装目录（例如 \$HOME/.local/share/feedstock-connector）"
      return 1
      ;;
  esac
  if [ -L "$norm" ]; then
    CONNECTOR_CLI_ERROR="安装目录是符号链接，已拒绝: $norm"
    CONNECTOR_CLI_HINT="请传入真实安装目录（不要使用符号链接）"
    return 1
  fi
  if [ ! -d "$norm" ]; then
    CONNECTOR_CLI_ERROR="安装目录不存在或不是目录: $norm"
    CONNECTOR_CLI_HINT="请先完成连接器安装，或确认 --install-dir 路径正确"
    return 1
  fi
  resolved="$(cd "$norm" 2>/dev/null && pwd -P)" || {
    CONNECTOR_CLI_ERROR="无法访问安装目录: $norm"
    CONNECTOR_CLI_HINT="请检查目录权限后重试"
    return 1
  }
  if [ "$resolved" != "$norm" ]; then
    CONNECTOR_CLI_ERROR="安装目录路径包含符号链接或非规范路径，已拒绝: $norm（实际路径 $resolved）"
    CONNECTOR_CLI_HINT="请传入规范的真实绝对路径"
    return 1
  fi
  envf="$resolved/install.env"
  if [ -L "$envf" ]; then
    CONNECTOR_CLI_ERROR="install.env 是符号链接，已拒绝: $envf"
    CONNECTOR_CLI_HINT="请重新安装连接器或使用真实安装目录"
    return 1
  fi
  if [ ! -f "$envf" ]; then
    CONNECTOR_CLI_ERROR="不是有效的 feedstock 连接器安装目录（缺少 install.env）: $resolved"
    CONNECTOR_CLI_HINT="请先完成连接器安装（写入 INSTALL_FORMAT=1、INSTALL_KIND 与 connector.sh）"
    return 1
  fi
  fmt="$(connector_cli_env_file_get "$envf" INSTALL_FORMAT)"
  if [ "$fmt" != "1" ]; then
    CONNECTOR_CLI_ERROR="安装状态格式不受支持（INSTALL_FORMAT=${fmt:-空}，需要 1）: $resolved"
    CONNECTOR_CLI_HINT="请重新安装连接器，或确认 --install-dir 指向正确目录"
    return 1
  fi
  kind="$(connector_cli_env_file_get "$envf" INSTALL_KIND)"
  case " $CONNECTOR_CLI_VALID_KINDS " in
    *" $kind "*) ;;
    *)
      CONNECTOR_CLI_ERROR="安装状态缺少有效的 INSTALL_KIND（${kind:-空}，应为 container、standalone 或 windows）: $resolved"
      CONNECTOR_CLI_HINT="请重新安装连接器，或确认 --install-dir 指向正确目录"
      return 1
      ;;
  esac
  if [ ! -f "$resolved/connector.sh" ]; then
    CONNECTOR_CLI_ERROR="缺少实例控制入口: $resolved/connector.sh"
    CONNECTOR_CLI_HINT="请先完成连接器安装（生成 connector.sh），或确认 --install-dir 指向正确目录"
    return 1
  fi
  CONNECTOR_CLI_INSTALL_DIR="$resolved"
  return 0
}

# ---------------------------------------------------------------------------
# 目标目录/目标文件解析与冲突分类
# ---------------------------------------------------------------------------
# connector_cli_resolve_target <raw_cli_dir> <path|check|install>
# 成功设置 CONNECTOR_CLI_DIR / CONNECTOR_CLI_TARGET。
connector_cli_resolve_target() {
  local raw="${1:-}" mode="${2:-check}" dir default_target parent
  CONNECTOR_CLI_ERROR=''
  CONNECTOR_CLI_HINT=''
  CONNECTOR_CLI_DIR=''
  CONNECTOR_CLI_TARGET=''
  if [ -n "$raw" ]; then
    case "$raw" in
      /*) ;;
      *)
        CONNECTOR_CLI_ERROR="--cli-dir 必须是绝对路径: $raw"
        CONNECTOR_CLI_HINT="请传入绝对路径目录，例如 --cli-dir \"\$HOME/.local/bin\""
        return 1
        ;;
    esac
    dir="$raw"
  else
    default_target="$(connector_cli_default_dir)" || {
      CONNECTOR_CLI_ERROR="HOME 未设置，无法确定默认安装位置"
      CONNECTOR_CLI_HINT="请设置 HOME，或使用 --cli-dir <目录>"
      return 1
    }
    dir="$(dirname "$default_target")"
  fi
  dir="$(connector_cli_strip_slashes "$dir")"
  [ -n "$dir" ] || dir="/"
  if [ -e "$dir" ] || [ -L "$dir" ]; then
    if [ ! -d "$dir" ]; then
      CONNECTOR_CLI_ERROR="--cli-dir 不是目录: $dir"
      CONNECTOR_CLI_HINT="请传入目录路径，例如 --cli-dir \"\$HOME/.local/bin\""
      return 1
    fi
    dir="$(cd "$dir" 2>/dev/null && pwd -P)" || {
      CONNECTOR_CLI_ERROR="无法访问 CLI 目录: $dir"
      CONNECTOR_CLI_HINT="请检查目录权限后重试"
      return 1
    }
  elif [ "$mode" = "install" ]; then
    mkdir -p "$dir" 2>/dev/null || {
      CONNECTOR_CLI_ERROR="无法创建 CLI 目录: $dir"
      CONNECTOR_CLI_HINT="请检查父目录权限，或改用可写的 --cli-dir <目录>"
      return 1
    }
    dir="$(cd "$dir" 2>/dev/null && pwd -P)" || {
      CONNECTOR_CLI_ERROR="无法访问新建的 CLI 目录: $dir"
      CONNECTOR_CLI_HINT="请检查目录权限后重试"
      return 1
    }
  fi
  if [ "$mode" != "path" ]; then
    if [ -d "$dir" ]; then
      if [ ! -w "$dir" ]; then
        CONNECTOR_CLI_ERROR="CLI 目录不可写: $dir"
        CONNECTOR_CLI_HINT="请检查目录权限，或改用可写的 --cli-dir <目录>"
        return 1
      fi
    else
      parent="$dir"
      while [ "$parent" != "/" ] && [ ! -d "$parent" ]; do parent="$(dirname "$parent")"; done
      if [ ! -d "$parent" ] || [ ! -w "$parent" ]; then
        CONNECTOR_CLI_ERROR="CLI 目录不可创建（父目录不可写）: $dir"
        CONNECTOR_CLI_HINT="请检查父目录权限，或改用可写的 --cli-dir <目录>"
        return 1
      fi
    fi
  fi
  CONNECTOR_CLI_DIR="$dir"
  CONNECTOR_CLI_TARGET="$dir/$CONNECTOR_CLI_NAME"
  return 0
}

# connector_cli_target_state <target> <force>
# 设置 CONNECTOR_CLI_STATE 为 absent|managed|force|conflict|blocked；blocked 返回 1。
connector_cli_target_state() {
  local target="$1" force="${2:-0}"
  CONNECTOR_CLI_STATE=''
  CONNECTOR_CLI_ERROR=''
  CONNECTOR_CLI_HINT=''
  if [ -L "$target" ]; then
    if [ "$force" = "1" ]; then CONNECTOR_CLI_STATE='force'; else CONNECTOR_CLI_STATE='conflict'; fi
    return 0
  fi
  if [ -d "$target" ]; then
    CONNECTOR_CLI_STATE='blocked'
    CONNECTOR_CLI_ERROR="目标路径是目录，无法安装全局 CLI 文件: $target"
    CONNECTOR_CLI_HINT="请检查该路径，或改用 --cli-dir <目录> 安装到其他位置"
    return 1
  fi
  if [ ! -e "$target" ]; then
    CONNECTOR_CLI_STATE='absent'
    return 0
  fi
  if [ -f "$target" ] && [ -r "$target" ] && grep -qxF "$CONNECTOR_CLI_MARKER" "$target" 2>/dev/null; then
    CONNECTOR_CLI_STATE='managed'
    return 0
  fi
  if [ "$force" = "1" ]; then CONNECTOR_CLI_STATE='force'; else CONNECTOR_CLI_STATE='conflict'; fi
  return 0
}

# ---------------------------------------------------------------------------
# 模板校验与渲染
# ---------------------------------------------------------------------------
connector_cli_template_valid() {
  local template="$1"
  CONNECTOR_CLI_ERROR=''
  CONNECTOR_CLI_HINT=''
  if [ -z "$template" ]; then
    CONNECTOR_CLI_ERROR="缺少 --template <模板>"
    CONNECTOR_CLI_HINT="请传入 connector-cli.sh 模板路径"
    return 1
  fi
  if [ ! -f "$template" ] || [ ! -r "$template" ]; then
    CONNECTOR_CLI_ERROR="全局 CLI 模板不存在或不可读: $template"
    CONNECTOR_CLI_HINT="请确认 --template 指向发布包内的 connector-cli.sh"
    return 1
  fi
  if ! grep -qxF "$CONNECTOR_CLI_MARKER" "$template" 2>/dev/null; then
    CONNECTOR_CLI_ERROR="全局 CLI 模板缺少所有权 marker（$CONNECTOR_CLI_MARKER）: $template"
    CONNECTOR_CLI_HINT="请确认使用了正确的 connector-cli.sh 模板，避免安装非本项目脚本"
    return 1
  fi
  return 0
}

# 渲染模板到输出文件（字面替换版本占位符；version 为空时原样复制）。
connector_cli_render_template() {
  local template="$1" version="$2" out="$3"
  if [ -z "$version" ]; then
    cp "$template" "$out" 2>/dev/null || return 1
    return 0
  fi
  awk -v ph="$CONNECTOR_CLI_PLACEHOLDER" -v ver="$version" \
    '{ line=$0; gsub(ph, ver, line); print line }' "$template" >"$out" 2>/dev/null || return 1
  return 0
}

# ---------------------------------------------------------------------------
# install.env 更新（写 GLOBAL_CLI_PATH）
# ---------------------------------------------------------------------------
connector_cli_update_install_env() {
  local file="$1" key="$2" value="$3" quoted tmp mode
  [ -f "$file" ] || return 0
  quoted="$(connector_cli_env_quote "$value")" || return 1
  tmp="$(umask 022; mktemp "$(dirname "$file")/.install.env.XXXXXX" 2>/dev/null)" || return 1
  {
    grep -v "^${key}=" "$file" 2>/dev/null || true
  } >"$tmp" 2>/dev/null || { rm -f "$tmp"; return 1; }
  if [ -s "$tmp" ] && [ "$(tail -c 1 "$tmp" | od -An -tx1 | tr -d ' \n')" != "0a" ]; then
    printf '\n' >>"$tmp" 2>/dev/null || { rm -f "$tmp"; return 1; }
  fi
  printf '%s=%s\n' "$key" "$quoted" >>"$tmp" 2>/dev/null || { rm -f "$tmp"; return 1; }
  mode="$(stat -c '%a' "$file" 2>/dev/null || true)"
  if [ -n "$mode" ]; then chmod "$mode" "$tmp" 2>/dev/null || true; fi
  mv -f "$tmp" "$file" 2>/dev/null || { rm -f "$tmp"; return 1; }
  return 0
}

# ---------------------------------------------------------------------------
# 当前实例指针（目录 0700、文件 0600、原子写）
# ---------------------------------------------------------------------------
connector_cli_pointer_base() {
  if [ -n "${XDG_CONFIG_HOME:-}" ]; then
    case "$XDG_CONFIG_HOME" in
      /*) printf '%s' "$XDG_CONFIG_HOME" ;;
      *) return 1 ;;
    esac
  else
    [ -n "${HOME:-}" ] || return 1
    printf '%s/.config' "$HOME"
  fi
}

connector_cli_pointer_path() {
  local base
  base="$(connector_cli_pointer_base)" || return 1
  printf '%s/feedstock-connector/current' "$base"
}

connector_cli_pointer_precheck() {
  local base dir ptr parent
  CONNECTOR_CLI_POINTER_ERROR=''
  if [ -n "${XDG_CONFIG_HOME:-}" ]; then
    case "$XDG_CONFIG_HOME" in
      /*) base="$XDG_CONFIG_HOME" ;;
      *)
        CONNECTOR_CLI_POINTER_ERROR="XDG_CONFIG_HOME 必须是绝对路径: $XDG_CONFIG_HOME"
        return 1
        ;;
    esac
  else
    if [ -z "${HOME:-}" ]; then
      CONNECTOR_CLI_POINTER_ERROR="HOME 未设置，无法确定当前实例指针位置"
      return 1
    fi
    base="$HOME/.config"
  fi
  dir="$base/feedstock-connector"
  ptr="$dir/current"
  if [ -L "$dir" ]; then
    CONNECTOR_CLI_POINTER_ERROR="当前实例指针目录是符号链接，已拒绝覆盖: $dir"
    return 1
  fi
  if [ -e "$dir" ] && [ ! -d "$dir" ]; then
    CONNECTOR_CLI_POINTER_ERROR="当前实例指针路径不是目录: $dir"
    return 1
  fi
  if [ -L "$ptr" ]; then
    CONNECTOR_CLI_POINTER_ERROR="当前实例指针文件是符号链接，已拒绝覆盖: $ptr"
    return 1
  fi
  if [ -e "$ptr" ] && [ ! -f "$ptr" ]; then
    CONNECTOR_CLI_POINTER_ERROR="当前实例指针不是普通文件: $ptr"
    return 1
  fi
  if [ -e "$ptr" ] && [ ! -O "$ptr" ]; then
    CONNECTOR_CLI_POINTER_ERROR="当前实例指针文件的属主不是当前用户，已拒绝覆盖: $ptr"
    return 1
  fi
  if [ -d "$dir" ]; then
    if [ ! -O "$dir" ]; then
      CONNECTOR_CLI_POINTER_ERROR="当前实例指针目录的属主不是当前用户，已拒绝覆盖: $dir"
      return 1
    fi
    if [ ! -w "$dir" ]; then
      CONNECTOR_CLI_POINTER_ERROR="当前实例指针目录不可写: $dir"
      return 1
    fi
  else
    parent="$dir"
    while [ "$parent" != "/" ] && [ ! -d "$parent" ]; do parent="$(dirname "$parent")"; done
    if [ ! -d "$parent" ] || [ ! -w "$parent" ]; then
      CONNECTOR_CLI_POINTER_ERROR="无法创建当前实例指针目录（父目录不可写）: $dir"
      return 1
    fi
  fi
  return 0
}

# connector_cli_write_pointer <规范安装目录>；成功设置 CONNECTOR_CLI_POINTER_PATH。
connector_cli_write_pointer() {
  local target="$1" base dir ptr tmp
  CONNECTOR_CLI_POINTER_ERROR=''
  CONNECTOR_CLI_POINTER_PATH=''
  if ! connector_cli_pointer_precheck; then return 1; fi
  base="$(connector_cli_pointer_base)" || {
    CONNECTOR_CLI_POINTER_ERROR="无法确定当前实例指针位置（请检查 HOME 与 XDG_CONFIG_HOME）"
    return 1
  }
  dir="$base/feedstock-connector"
  ptr="$dir/current"
  if [ ! -d "$dir" ]; then
    mkdir -p "$dir" 2>/dev/null || { CONNECTOR_CLI_POINTER_ERROR="无法创建当前实例指针目录: $dir"; return 1; }
  fi
  chmod 700 "$dir" 2>/dev/null || { CONNECTOR_CLI_POINTER_ERROR="无法设置当前实例指针目录权限为 700: $dir"; return 1; }
  tmp="$(umask 077; mktemp "$dir/.current.XXXXXX" 2>/dev/null)" || {
    CONNECTOR_CLI_POINTER_ERROR="无法在指针目录创建临时文件: $dir"
    return 1
  }
  if ! printf '%s\n' "$target" >"$tmp" 2>/dev/null; then
    rm -f "$tmp"
    CONNECTOR_CLI_POINTER_ERROR="写入当前实例指针临时文件失败: $tmp"
    return 1
  fi
  if ! chmod 600 "$tmp" 2>/dev/null; then
    rm -f "$tmp"
    CONNECTOR_CLI_POINTER_ERROR="无法设置当前实例指针权限为 600: $tmp"
    return 1
  fi
  if ! mv -f "$tmp" "$ptr" 2>/dev/null; then
    rm -f "$tmp"
    CONNECTOR_CLI_POINTER_ERROR="更新当前实例指针失败: $ptr"
    return 1
  fi
  CONNECTOR_CLI_POINTER_PATH="$ptr"
  return 0
}

# ---------------------------------------------------------------------------
# PATH 检测与提示
# ---------------------------------------------------------------------------
connector_cli_path_contains() {
  local want="$1" entry oldifs canon_want canon_entry
  canon_want="$(cd "$want" 2>/dev/null && pwd -P || printf '%s' "$want")"
  oldifs="${IFS:-}"
  IFS=:
  for entry in ${PATH:-}; do
    [ -n "$entry" ] || continue
    if [ "$entry" = "$want" ]; then IFS="$oldifs"; return 0; fi
    if [ -d "$entry" ]; then
      canon_entry="$(cd "$entry" 2>/dev/null && pwd -P || printf '%s' "$entry")"
      if [ "$canon_entry" = "$canon_want" ]; then IFS="$oldifs"; return 0; fi
    fi
  done
  IFS="$oldifs"
  return 1
}

# 打印 PATH 配置提示到 stdout；目录已在 PATH 时无输出。
connector_cli_path_hint() {
  local dir="$1"
  if connector_cli_path_contains "$dir"; then
    return 0
  fi
  cat <<EOF
提示: $dir 不在当前 PATH 中，新终端里可能无法直接运行 feedstock-connector。
请将以下配置加入 ~/.bashrc 或 ~/.profile（zsh 用户用 ~/.zshrc）后重新打开终端；安装器不会自动修改 shell 配置：
  echo 'export PATH="$dir:\$PATH"' >> ~/.bashrc
当前终端也可先执行：
  export PATH="$dir:\$PATH"
EOF
}

# ---------------------------------------------------------------------------
# 冲突询问/提示
# ---------------------------------------------------------------------------
connector_cli_prompt_replace() {
  local target="$1" ans=''
  printf '\n目标位置已存在非本项目生成的文件:\n  %s\n\n' "$target" >&2
  printf '清空并替换该文件？[y/N]（默认取消；取消后可改用 --cli-dir <目录> 安装到其他位置）: ' >&2
  if ! IFS= read -r ans; then ans=''; fi
  printf '\n' >&2
  case "$ans" in
    y|Y|yes|YES|Yes|是) return 0 ;;
    *) return 1 ;;
  esac
}

connector_cli_conflict_noninteractive() {
  local target="$1"
  printf 'ERROR: 目标位置已存在非本项目生成的文件: %s\n' "$target" >&2
  printf '       为避免覆盖未知文件，已停止安装。\n' >&2
  printf '下一步: 改用其他目录（--cli-dir <目录>），或确认覆盖后加 --force-cli 重试。\n' >&2
}

connector_cli_conflict_canceled() {
  local target="$1"
  printf '已取消安装，未修改目标文件: %s\n' "$target" >&2
  printf '下一步: 可改用 --cli-dir <目录> 安装到其他位置，或使用 --force-cli 显式覆盖。\n' >&2
}

# ---------------------------------------------------------------------------
# agent 工具（Go 二进制）安装：按 --version 输出确认归属，避免覆盖未知文件
# ---------------------------------------------------------------------------
connector_cli_tool_target_state() { # target tool-name force
  local target="$1" tool="$2" force="${3:-0}" out
  CONNECTOR_CLI_STATE=''
  CONNECTOR_CLI_ERROR=''
  CONNECTOR_CLI_HINT=''
  if [ -L "$target" ]; then
    if [ "$force" = "1" ]; then CONNECTOR_CLI_STATE='force'; else CONNECTOR_CLI_STATE='conflict'; fi
    return 0
  fi
  if [ -d "$target" ]; then
    CONNECTOR_CLI_STATE='blocked'
    CONNECTOR_CLI_ERROR="目标路径是目录，无法安装 agent 工具: $target"
    CONNECTOR_CLI_HINT="请检查该路径，或改用 --cli-dir <目录> 安装到其他位置"
    return 1
  fi
  if [ ! -e "$target" ]; then
    CONNECTOR_CLI_STATE='absent'
    return 0
  fi
  if [ -f "$target" ] && [ -x "$target" ]; then
    out="$("$target" --version 2>/dev/null | head -n1 | tr -d '\r' || true)"
    case "$out" in
      "$tool "*) CONNECTOR_CLI_STATE='managed'; return 0 ;;
    esac
  fi
  if [ "$force" = "1" ]; then CONNECTOR_CLI_STATE='force'; else CONNECTOR_CLI_STATE='conflict'; fi
  return 0
}

connector_cli_tool_source_valid() { # path label
  local path="$1" label="$2"
  if [ -z "$path" ]; then return 0; fi
  if [ ! -f "$path" ] || [ ! -r "$path" ]; then
    connector_cli_err "agent 工具源文件不存在或不可读（$label）: $path" "请确认发布包完整，或重新解压连接器发布包"
    return 2
  fi
  return 0
}

connector_cli_install_tool() { # source target tool-name
  local src="$1" target="$2" tool="$3" tmp
  tmp="$(umask 022; mktemp "$CONNECTOR_CLI_DIR/.feedstock-agent.XXXXXX" 2>/dev/null)" || {
    connector_cli_print_error "无法在 CLI 目录创建临时文件: $CONNECTOR_CLI_DIR" "请检查目录权限与磁盘空间"
    return 1
  }
  if ! cp -- "$src" "$tmp" 2>/dev/null; then
    rm -f "$tmp"
    connector_cli_print_error "复制 agent 工具失败: $src → $target" "请检查源文件与目标目录权限"
    return 1
  fi
  if ! chmod 0755 "$tmp" 2>/dev/null; then
    rm -f "$tmp"
    connector_cli_print_error "无法设置 agent 工具权限为 0755: $target" "请检查目录权限"
    return 1
  fi
  if ! mv -f "$tmp" "$target" 2>/dev/null; then
    rm -f "$tmp"
    connector_cli_print_error "安装 agent 工具失败: $target" "请检查目标目录权限后重试"
    return 1
  fi
  return 0
}

# ---------------------------------------------------------------------------
# install 子命令核心（也可被安装器 source 后直接调用）
# ---------------------------------------------------------------------------
connector_cli_install() {
  local template='' install_dir='' version='' cli_dir='' download_tool='' ingest_tool=''
  local force=0 non_interactive=0 state source_version existing envf tmp
  CONNECTOR_CLI_PATH=''
  CONNECTOR_CLI_TARGET=''

  # 兼容 `connector_cli_install install ...` 与 `connector_cli_install --template ...` 两种调用。
  if [ "${1:-}" = "install" ]; then shift; fi

  while [ "$#" -gt 0 ]; do
    case "$1" in
      --template)
        if [ "$#" -lt 2 ]; then connector_cli_err "--template 需要模板路径" "运行 connector-cli-install.sh --help 查看用法"; return 2; fi
        template="$2"; shift 2 ;;
      --template=*) template="${1#--template=}"; shift ;;
      --download-tool)
        if [ "$#" -lt 2 ]; then connector_cli_err "--download-tool 需要文件路径" "运行 connector-cli-install.sh --help 查看用法"; return 2; fi
        download_tool="$2"; shift 2 ;;
      --download-tool=*) download_tool="${1#--download-tool=}"; shift ;;
      --ingest-tool)
        if [ "$#" -lt 2 ]; then connector_cli_err "--ingest-tool 需要文件路径" "运行 connector-cli-install.sh --help 查看用法"; return 2; fi
        ingest_tool="$2"; shift 2 ;;
      --ingest-tool=*) ingest_tool="${1#--ingest-tool=}"; shift ;;
      --install-dir)
        if [ "$#" -lt 2 ]; then connector_cli_err "--install-dir 需要安装目录" "运行 connector-cli-install.sh --help 查看用法"; return 2; fi
        install_dir="$2"; shift 2 ;;
      --install-dir=*) install_dir="${1#--install-dir=}"; shift ;;
      --version)
        if [ "$#" -lt 2 ]; then connector_cli_err "--version 需要版本号" "省略 --version 时将读取 install.env 的 SOURCE_VERSION"; return 2; fi
        version="$2"; shift 2 ;;
      --version=*) version="${1#--version=}"; shift ;;
      --cli-dir)
        if [ "$#" -lt 2 ]; then connector_cli_err "--cli-dir 需要目录" "例如: --cli-dir \"\$HOME/.local/bin\""; return 2; fi
        if [ -z "$2" ]; then connector_cli_err "--cli-dir 不能为空" "例如: --cli-dir \"\$HOME/.local/bin\""; return 2; fi
        cli_dir="$2"; shift 2 ;;
      --cli-dir=*)
        cli_dir="${1#--cli-dir=}"
        if [ -z "$cli_dir" ]; then connector_cli_err "--cli-dir 不能为空" "例如: --cli-dir=\"\$HOME/.local/bin\""; return 2; fi
        shift ;;
      --force-cli) force=1; shift ;;
      --non-interactive) non_interactive=1; shift ;;
      --help|-h) connector_cli_print_help; return 0 ;;
      -*) connector_cli_err "未知参数: $1" "运行 connector-cli-install.sh --help 查看用法"; return 2 ;;
      *) connector_cli_err "未知参数: $1" "运行 connector-cli-install.sh --help 查看用法"; return 2 ;;
    esac
  done

  # 1. 模板与安装目录校验（在创建任何文件前完成）。
  connector_cli_template_valid "$template" || { connector_cli_print_error "$CONNECTOR_CLI_ERROR" "$CONNECTOR_CLI_HINT"; return 2; }
  if { [ -n "$download_tool" ] && [ -z "$ingest_tool" ]; } || { [ -z "$download_tool" ] && [ -n "$ingest_tool" ]; }; then
    connector_cli_err "agent 工具必须同时提供 --download-tool 与 --ingest-tool" "请同时传入两个工具路径，或都不传"
    return 2
  fi
  connector_cli_tool_source_valid "$download_tool" download || return 2
  connector_cli_tool_source_valid "$ingest_tool" ingest || return 2
  if [ -z "$install_dir" ]; then
    connector_cli_err "缺少 --install-dir <安装目录>" "请先完成连接器安装，再调用本辅助安装全局 CLI（例如 --install-dir \"\$HOME/.local/share/feedstock-connector\"）"
    return 2
  fi
  connector_cli_validate_install_dir "$install_dir" || { connector_cli_print_error "$CONNECTOR_CLI_ERROR" "$CONNECTOR_CLI_HINT"; return 2; }
  install_dir="$CONNECTOR_CLI_INSTALL_DIR"
  envf="$install_dir/install.env"

  # 2. 版本：--version 优先；否则读取 install.env 的 SOURCE_VERSION；都没有则保留占位符。
  if [ -n "$version" ]; then
    case "$version" in
      [A-Za-z0-9]*)
        case "$version" in
          *[!A-Za-z0-9_.+-]*) connector_cli_err "版本号包含非法字符: $version" "版本号仅允许字母、数字与 _ . + -"; return 2 ;;
        esac
        ;;
      *) connector_cli_err "版本号非法: $version" "版本号仅允许字母、数字与 _ . + -"; return 2 ;;
    esac
  else
    source_version="$(connector_cli_env_file_get "$envf" SOURCE_VERSION || true)"
    if [ -n "$source_version" ]; then
      case "$source_version" in
        *[!A-Za-z0-9_.+-]*) source_version='' ;;
      esac
    fi
    version="$source_version"
  fi

  # 3. 解析目标位置并处理冲突。
  connector_cli_resolve_target "$cli_dir" install || { connector_cli_print_error "$CONNECTOR_CLI_ERROR" "$CONNECTOR_CLI_HINT"; return 2; }
  connector_cli_target_state "$CONNECTOR_CLI_TARGET" "$force" || { connector_cli_print_error "$CONNECTOR_CLI_ERROR" "$CONNECTOR_CLI_HINT"; return 2; }
  state="$CONNECTOR_CLI_STATE"
  if [ "$state" = "conflict" ]; then
    if [ "$non_interactive" = "1" ] || [ ! -t 0 ]; then
      connector_cli_conflict_noninteractive "$CONNECTOR_CLI_TARGET"
      return 3
    fi
    if ! connector_cli_prompt_replace "$CONNECTOR_CLI_TARGET"; then
      connector_cli_conflict_canceled "$CONNECTOR_CLI_TARGET"
      return 3
    fi
  fi

  local download_target='' ingest_target='' tool_state
  if [ -n "$download_tool" ]; then
    download_target="$CONNECTOR_CLI_DIR/$CONNECTOR_AGENT_DOWNLOAD_NAME"
    ingest_target="$CONNECTOR_CLI_DIR/$CONNECTOR_AGENT_INGEST_NAME"
    connector_cli_tool_target_state "$download_target" "$CONNECTOR_AGENT_DOWNLOAD_NAME" "$force" || { connector_cli_print_error "$CONNECTOR_CLI_ERROR" "$CONNECTOR_CLI_HINT"; return 2; }
    tool_state="$CONNECTOR_CLI_STATE"
    if [ "$tool_state" = "conflict" ]; then
      if [ "$non_interactive" = "1" ] || [ ! -t 0 ]; then
        connector_cli_conflict_noninteractive "$download_target"
        return 3
      fi
      if ! connector_cli_prompt_replace "$download_target"; then
        connector_cli_conflict_canceled "$download_target"
        return 3
      fi
    fi
    connector_cli_tool_target_state "$ingest_target" "$CONNECTOR_AGENT_INGEST_NAME" "$force" || { connector_cli_print_error "$CONNECTOR_CLI_ERROR" "$CONNECTOR_CLI_HINT"; return 2; }
    tool_state="$CONNECTOR_CLI_STATE"
    if [ "$tool_state" = "conflict" ]; then
      if [ "$non_interactive" = "1" ] || [ ! -t 0 ]; then
        connector_cli_conflict_noninteractive "$ingest_target"
        return 3
      fi
      if ! connector_cli_prompt_replace "$ingest_target"; then
        connector_cli_conflict_canceled "$ingest_target"
        return 3
      fi
    fi
  fi

  # 4. 写入前预检：指针可写、install.env 可记录 GLOBAL_CLI_PATH。
  if ! connector_cli_pointer_precheck; then
    connector_cli_print_error "$CONNECTOR_CLI_POINTER_ERROR" "请修复当前实例指针位置（或设置 XDG_CONFIG_HOME / HOME）后重试；未修改任何文件"
    return 2
  fi
  existing="$(connector_cli_env_file_get "$envf" GLOBAL_CLI_PATH || true)"
  if [ "$existing" != "$CONNECTOR_CLI_TARGET" ] && [ ! -w "$envf" ]; then
    connector_cli_print_error "无法写入 install.env（需要记录 GLOBAL_CLI_PATH）: $envf" "请检查 install.env 权限后重试；未修改任何文件"
    return 2
  fi

  # 5. 原子安装：渲染模板到同目录临时文件，chmod 0755 后替换目标。
  tmp="$(umask 022; mktemp "$CONNECTOR_CLI_DIR/.feedstock-connector.XXXXXX" 2>/dev/null)" || {
    connector_cli_print_error "无法在 CLI 目录创建临时文件: $CONNECTOR_CLI_DIR" "请检查目录权限与磁盘空间"
    return 1
  }
  if ! connector_cli_render_template "$template" "$version" "$tmp"; then
    rm -f "$tmp"
    connector_cli_print_error "渲染全局 CLI 模板失败: $template" "请检查模板文件是否可读"
    return 1
  fi
  if ! grep -qxF "$CONNECTOR_CLI_MARKER" "$tmp" 2>/dev/null; then
    rm -f "$tmp"
    connector_cli_print_error "渲染后的全局 CLI 缺少所有权 marker" "请检查模板内容"
    return 1
  fi
  if ! chmod 0755 "$tmp" 2>/dev/null; then
    rm -f "$tmp"
    connector_cli_print_error "无法设置全局 CLI 权限为 0755: $tmp" "请检查目录权限"
    return 1
  fi
  if ! mv -f "$tmp" "$CONNECTOR_CLI_TARGET" 2>/dev/null; then
    rm -f "$tmp"
    connector_cli_print_error "安装全局 CLI 失败: $CONNECTOR_CLI_TARGET" "请检查目标目录权限后重试"
    return 1
  fi

  # 5b. 安装 agent 工具到同一 CLI 目录。
  if [ -n "$download_tool" ]; then
    connector_cli_install_tool "$download_tool" "$download_target" "$CONNECTOR_AGENT_DOWNLOAD_NAME" || return 1
    connector_cli_install_tool "$ingest_tool" "$ingest_target" "$CONNECTOR_AGENT_INGEST_NAME" || return 1
  fi

  # 6. 记录 GLOBAL_CLI_PATH（已与目标一致且不可写时可跳过）。
  if [ "$existing" != "$CONNECTOR_CLI_TARGET" ]; then
    if ! connector_cli_update_install_env "$envf" GLOBAL_CLI_PATH "$CONNECTOR_CLI_TARGET"; then
      connector_cli_print_error "全局 CLI 已安装到 $CONNECTOR_CLI_TARGET，但更新 install.env 失败: $envf" "请运行 chmod u+w '$envf' 后重试安装"
      return 1
    fi
  fi

  # 7. 原子更新当前实例指针。
  if ! connector_cli_write_pointer "$install_dir"; then
    connector_cli_print_error "全局 CLI 已安装到 $CONNECTOR_CLI_TARGET，但更新当前实例指针失败: ${CONNECTOR_CLI_POINTER_ERROR:-未知原因}" "请检查 ${XDG_CONFIG_HOME:-${HOME:-}/.config} 权限后重试安装"
    return 1
  fi

  # 8. 成功提示（stderr）；stdout 仅输出安装路径供调用方捕获。
  if [ "$state" = "managed" ]; then
    printf '全局 CLI 已更新: %s\n' "$CONNECTOR_CLI_TARGET" >&2
  else
    printf '全局 CLI 已安装: %s\n' "$CONNECTOR_CLI_TARGET" >&2
  fi
  printf '当前实例: %s\n' "$install_dir" >&2
  printf '当前实例指针: %s\n' "$CONNECTOR_CLI_POINTER_PATH" >&2
  printf '下一步: feedstock-connector status\n' >&2
  connector_cli_path_hint "$CONNECTOR_CLI_DIR" >&2 || true

  CONNECTOR_CLI_PATH="$CONNECTOR_CLI_TARGET"
  printf '%s\n' "$CONNECTOR_CLI_TARGET"
  return 0
}

# ---------------------------------------------------------------------------
# check / path / write-pointer / path-hint 子命令
# ---------------------------------------------------------------------------
connector_cli_check() {
  local template='' cli_dir='' force=0 download_tool='' ingest_tool=''
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --template)
        if [ "$#" -lt 2 ]; then connector_cli_err "--template 需要模板路径" "运行 connector-cli-install.sh --help 查看用法"; return 2; fi
        template="$2"; shift 2 ;;
      --template=*) template="${1#--template=}"; shift ;;
      --cli-dir)
        if [ "$#" -lt 2 ]; then connector_cli_err "--cli-dir 需要目录" "例如: --cli-dir \"\$HOME/.local/bin\""; return 2; fi
        if [ -z "$2" ]; then connector_cli_err "--cli-dir 不能为空" "例如: --cli-dir \"\$HOME/.local/bin\""; return 2; fi
        cli_dir="$2"; shift 2 ;;
      --cli-dir=*)
        cli_dir="${1#--cli-dir=}"
        if [ -z "$cli_dir" ]; then connector_cli_err "--cli-dir 不能为空" "例如: --cli-dir=\"\$HOME/.local/bin\""; return 2; fi
        shift ;;
      --download-tool)
        if [ "$#" -lt 2 ]; then connector_cli_err "--download-tool 需要文件路径" "运行 connector-cli-install.sh --help 查看用法"; return 2; fi
        download_tool="$2"; shift 2 ;;
      --download-tool=*) download_tool="${1#--download-tool=}"; shift ;;
      --ingest-tool)
        if [ "$#" -lt 2 ]; then connector_cli_err "--ingest-tool 需要文件路径" "运行 connector-cli-install.sh --help 查看用法"; return 2; fi
        ingest_tool="$2"; shift 2 ;;
      --ingest-tool=*) ingest_tool="${1#--ingest-tool=}"; shift ;;
      --force-cli) force=1; shift ;;
      --non-interactive) shift ;;
      --help|-h) connector_cli_print_help; return 0 ;;
      *) connector_cli_err "check 未知参数: $1" "运行 connector-cli-install.sh --help 查看用法"; return 2 ;;
    esac
  done
  connector_cli_template_valid "$template" || { connector_cli_print_error "$CONNECTOR_CLI_ERROR" "$CONNECTOR_CLI_HINT"; return 2; }
  connector_cli_resolve_target "$cli_dir" check || { connector_cli_print_error "$CONNECTOR_CLI_ERROR" "$CONNECTOR_CLI_HINT"; return 2; }
  connector_cli_target_state "$CONNECTOR_CLI_TARGET" "$force" || { connector_cli_print_error "$CONNECTOR_CLI_ERROR" "$CONNECTOR_CLI_HINT"; return 2; }
  local global_state="$CONNECTOR_CLI_STATE"
  if { [ -n "$download_tool" ] && [ -z "$ingest_tool" ]; } || { [ -z "$download_tool" ] && [ -n "$ingest_tool" ]; }; then
    connector_cli_err "agent 工具必须同时提供 --download-tool 与 --ingest-tool" "请同时传入两个工具路径，或都不传"
    return 2
  fi
  connector_cli_tool_source_valid "$download_tool" download || return 2
  connector_cli_tool_source_valid "$ingest_tool" ingest || return 2
  if [ -n "$download_tool" ]; then
    local tool_target
    for tool_target in "$CONNECTOR_CLI_DIR/$CONNECTOR_AGENT_DOWNLOAD_NAME" "$CONNECTOR_CLI_DIR/$CONNECTOR_AGENT_INGEST_NAME"; do
      local tool_name
      case "$tool_target" in
        */"$CONNECTOR_AGENT_DOWNLOAD_NAME") tool_name="$CONNECTOR_AGENT_DOWNLOAD_NAME" ;;
        *) tool_name="$CONNECTOR_AGENT_INGEST_NAME" ;;
      esac
      connector_cli_tool_target_state "$tool_target" "$tool_name" "$force" || { connector_cli_print_error "$CONNECTOR_CLI_ERROR" "$CONNECTOR_CLI_HINT"; return 2; }
      if [ "$CONNECTOR_CLI_STATE" = "conflict" ]; then
        printf '目标位置已存在非本项目生成的 agent 工具: %s\n' "$tool_target" >&2
        printf '下一步: 改用其他目录（--cli-dir <目录>），或确认覆盖后加 --force-cli 重试。\n' >&2
        return 3
      fi
    done
  fi
  CONNECTOR_CLI_STATE="$global_state"
  printf '%s\n' "$CONNECTOR_CLI_STATE"
  if [ "$CONNECTOR_CLI_STATE" = "conflict" ]; then
    printf '目标位置已存在非本项目生成的文件: %s\n' "$CONNECTOR_CLI_TARGET" >&2
    printf '下一步: 改用其他目录（--cli-dir <目录>），或确认覆盖后加 --force-cli 重试。\n' >&2
    return 3
  fi
  return 0
}

connector_cli_cmd_path() {
  local cli_dir=''
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --cli-dir)
        if [ "$#" -lt 2 ]; then connector_cli_err "--cli-dir 需要目录" "例如: --cli-dir \"\$HOME/.local/bin\""; return 2; fi
        if [ -z "$2" ]; then connector_cli_err "--cli-dir 不能为空" "例如: --cli-dir \"\$HOME/.local/bin\""; return 2; fi
        cli_dir="$2"; shift 2 ;;
      --cli-dir=*)
        cli_dir="${1#--cli-dir=}"
        if [ -z "$cli_dir" ]; then connector_cli_err "--cli-dir 不能为空" "例如: --cli-dir=\"\$HOME/.local/bin\""; return 2; fi
        shift ;;
      --help|-h) connector_cli_print_help; return 0 ;;
      *) connector_cli_err "path 未知参数: $1" "运行 connector-cli-install.sh --help 查看用法"; return 2 ;;
    esac
  done
  connector_cli_resolve_target "$cli_dir" path || { connector_cli_print_error "$CONNECTOR_CLI_ERROR" "$CONNECTOR_CLI_HINT"; return 2; }
  printf '%s\n' "$CONNECTOR_CLI_TARGET"
  return 0
}

connector_cli_cmd_write_pointer() {
  local install_dir="${1:-}"
  if [ "$#" -ne 1 ] || [ -z "$install_dir" ]; then
    connector_cli_err "write-pointer 需要一个安装目录参数" "例如: connector-cli-install.sh write-pointer \"\$HOME/.local/share/feedstock-connector\""
    return 2
  fi
  case "$install_dir" in
    -*) connector_cli_err "write-pointer 需要安装目录参数: $install_dir" "例如: connector-cli-install.sh write-pointer /path/to/install"; return 2 ;;
  esac
  connector_cli_validate_install_dir "$install_dir" || { connector_cli_print_error "$CONNECTOR_CLI_ERROR" "$CONNECTOR_CLI_HINT"; return 2; }
  install_dir="$CONNECTOR_CLI_INSTALL_DIR"
  if ! connector_cli_write_pointer "$install_dir"; then
    connector_cli_print_error "${CONNECTOR_CLI_POINTER_ERROR:-更新当前实例指针失败}" "请检查 ${XDG_CONFIG_HOME:-${HOME:-}/.config} 权限后重试；原指针未修改"
    return 2
  fi
  printf '当前实例已设置为: %s\n' "$install_dir" >&2
  printf '下一步: feedstock-connector status\n' >&2
  printf '%s\n' "$CONNECTOR_CLI_POINTER_PATH"
  return 0
}

connector_cli_cmd_path_hint() {
  local dir="${1:-}"
  if [ "$#" -ne 1 ] || [ -z "$dir" ]; then
    connector_cli_err "path-hint 需要一个 CLI 目录参数" "例如: connector-cli-install.sh path-hint \"\$HOME/.local/bin\""
    return 2
  fi
  case "$dir" in
    -*) connector_cli_err "path-hint 需要 CLI 目录参数: $dir" "例如: connector-cli-install.sh path-hint \"\$HOME/.local/bin\""; return 2 ;;
  esac
  connector_cli_path_hint "$dir"
  return 0
}

connector_cli_main() {
  local sub="${1:-}"
  if [ "$#" -gt 0 ]; then shift; fi
  case "$sub" in
    install) connector_cli_install "$@" ;;
    check) connector_cli_check "$@" ;;
    path) connector_cli_cmd_path "$@" ;;
    write-pointer) connector_cli_cmd_write_pointer "$@" ;;
    path-hint) connector_cli_cmd_path_hint "$@" ;;
    --help|-h|help) connector_cli_print_help ;;
    '')
      connector_cli_err "缺少子命令" "运行 connector-cli-install.sh --help 查看用法"
      return 2
      ;;
    *)
      connector_cli_err "未知子命令: $sub" "运行 connector-cli-install.sh --help 查看用法"
      return 2
      ;;
  esac
}

# 直接执行时运行子命令；被 source 时只暴露函数。
if [ "${BASH_SOURCE[0]}" = "$0" ]; then
  connector_cli_main "$@"
  exit $?
fi

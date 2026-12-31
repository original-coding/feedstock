#!/usr/bin/env bash
# feedstock 连接器 Linux 安装/升级脚本（独立包与容器离线包统一实现）。
#
# 包类型由包内容自动识别：
#   - 含 images/connector.tar + images/manifest.env + docker/connector-compose.yaml → Linux 容器离线包（需要 Docker 与 Compose）；
#   - 否则 → Linux 独立包（不依赖 Docker，不注册 systemd）。
# 统一入口：解压发布包后在包目录运行 `bash install-connector.sh`；同目录重跑即升级（保留 data/）。
#
# 行为概要：
#   - 校验 RELEASE-INFO、SHA256SUMS 与必需文件；不依赖 Node/npm/Go。
#   - 首次安装：写入 app/（两 Go 二进制与必要文件）、connector.sh、install.env、data/，运行 setup 配置连接器，
#     由宿主侧处理部署 CA 系统信任，启动连接器并等待就绪；安装全局 CLI、feedstock-connector-agent 与当前实例指针。
#   - 升级：保留 data/（connector.json、secrets/、storage/）、连接器身份/PAT/证书/CA 与安装时间，替换 app/
#     与入口即可；默认不重跑 setup，`--reconfigure` 才重新运行（默认沿用已有配置）。
#   - 容器形态使用 host 网络；数据目录挂载到 /data；镜像内以非 root 运行；setup 通过一次性容器执行。
#   - 宿主系统信任由安装器统一处理：始终向 setup 传 --no-install-system-ca，随后调用 Go ca trust；
#     显式跳过写 CA_TRUST_STATE=skipped，缺失本地 CA 写 missing；失败/拒绝不阻塞安装。
#   - 不打印密码、PAT、连接器凭据或私钥；setup 参数通过 `--` 透传。
#
# 用法：
#   bash install-connector.sh [安装选项] [-- <setup 参数...>]
#   bash install-connector.sh --help
#
# 安装选项：
#   --install-dir <目录>    安装目录（默认 $HOME/.local/share/feedstock-connector；环境变量 CONNECTOR_INSTALL_DIR）
#   --project-name <名称>   Compose 项目名（仅容器包；默认 feedstock-connector；禁止 feedstock/feedstock-demo）
#   --port <端口>           连接器 HTTPS 监听端口（默认 9044；升级默认沿用已有端口）
#   --mcp-port <端口>       本地 MCP HTTP 回环端口（默认连接器端口 + 1；升级默认沿用已有端口）
#   --trust-system-ca       显式将部署 CA 安装到宿主系统信任（不询问确认；非交互需 root 或 sudo -n）
#   --no-trust-system-ca    跳过宿主系统信任检查与安装（显式关闭；可稍后运行 feedstock-connector ca trust）
#   --reconfigure           已有安装上停止服务并重新运行 setup（保留 data/，默认沿用已有配置）
#   --non-interactive       非交互模式；setup 也以非交互运行
#   --cli-dir <目录>        全局 CLI 安装目录（默认 root: /usr/local/bin；普通用户: $HOME/.local/bin）
#   --force-cli             全局 CLI/agent CLI 命令目标为其他程序文件时显式覆盖（不询问）
#   --                      其后的参数原样传给连接器 setup
#   -h, --help              显示本帮助
#
# 环境变量：CONNECTOR_INSTALL_DIR / CONNECTOR_INSTALL_PROJECT / CONNECTOR_INSTALL_PORT / CONNECTOR_MCP_PORT /
#           CONNECTOR_INSTALL_NON_INTERACTIVE=1 / CONNECTOR_INSTALL_CLI_DIR / CONNECTOR_INSTALL_FORCE_CLI=1 /
#           CONNECTOR_INSTALL_TRUST_CA=1|0（显式安装/跳过宿主系统信任；未设置=默认自动检查/尝试）
# 说明：`--` 后的 --install-system-ca / --no-install-system-ca 会映射为宿主系统信任请求并剥离。
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}" 2>/dev/null || printf '%s' "${BASH_SOURCE[0]}")")" && pwd -P)"
SOURCE_ROOT="$SCRIPT_DIR"
DEFAULT_PORT=9044
DEFAULT_PROJECT="feedstock-connector"
CLI_MARKER='# feedstock-connector-managed: v1'

log()  { printf '[%s] %s\n' "$(date +%H:%M:%S)" "$*" >&2; }
ok()   { printf '  ok  %s\n' "$*" >&2; }
warn() { printf '  提示 %s\n' "$*" >&2; }
die() {
  printf '错误：%s\n' "$1" >&2
  if [ "$#" -ge 2 ] && [ -n "$2" ]; then printf '下一步：%s\n' "$2" >&2; fi
  exit 1
}
usage_error() {
  printf '错误：%s\n' "$1" >&2
  if [ "$#" -ge 2 ] && [ -n "$2" ]; then printf '下一步：%s\n' "$2" >&2; fi
  exit 2
}

print_help() {
  cat <<'HELP_EOF'
feedstock 连接器 Linux 安装器（独立包 / 容器离线包统一入口；不依赖 Node/npm）

用法:
  bash install-connector.sh [安装选项] [-- <setup 参数...>]
  bash install-connector.sh --help

包类型自动识别:
  - 包内包含 images/connector.tar、images/manifest.env 与 docker/connector-compose.yaml → 容器离线包
    （需要 Docker 与 Compose 插件；数据目录挂载到容器 /data；非 root 运行；不发布端口）。
  - 否则 → 独立包（不依赖 Docker，不注册 systemd；app/bin 两二进制后台运行）。

安装选项:
  --install-dir <目录>    安装目录（默认 $HOME/.local/share/feedstock-connector；环境变量 CONNECTOR_INSTALL_DIR）
  --project-name <名称>   Compose 项目名（仅容器包；默认 feedstock-connector；环境变量 CONNECTOR_INSTALL_PROJECT；
                          禁止 feedstock/feedstock-demo；升级不可更改）
  --port <端口>           连接器 HTTPS 监听端口（默认 9044；环境变量 CONNECTOR_INSTALL_PORT；升级默认沿用已有端口）
  --mcp-port <端口>       本地 MCP HTTP 回环端口（默认连接器端口 + 1；环境变量 CONNECTOR_MCP_PORT；
                          不得与连接器端口相同；升级默认沿用已有端口）
  --trust-system-ca       显式将部署 CA 安装到宿主系统信任（不询问确认；非交互需 root 或 sudo -n）
  --no-trust-system-ca    跳过宿主系统信任检查与安装（显式关闭；环境变量 CONNECTOR_INSTALL_TRUST_CA=0）
  --reconfigure           已有安装上停止服务并重新运行 setup（保留 data/，默认沿用已有配置）
  --non-interactive       非交互模式（环境变量 CONNECTOR_INSTALL_NON_INTERACTIVE=1）；setup 也以非交互运行
  --cli-dir <目录>        全局 CLI 安装目录（默认 root: /usr/local/bin；普通用户: $HOME/.local/bin；
                          环境变量 CONNECTOR_INSTALL_CLI_DIR）
  --force-cli             全局 CLI/agent CLI 命令目标为其他程序文件时显式覆盖（不询问；环境变量 CONNECTOR_INSTALL_FORCE_CLI=1）
  --                      其后的参数原样传给连接器 setup
  -h, --help              显示本帮助

setup 参数（放在 `--` 之后，原样透传）:
  --center-url <url>            中心基地址
  --ca-fingerprint <sha256>     部署 CA 指纹（或 --ca-file <PEM>）
  --pat-file <文件>             已有 PAT 文件（或 --username 与 --password-file 登录创建/复用）
  --public-fetch-origin <url>   对外取数 origin（例如 https://127.0.0.1:<端口>）
  --external-ip <ip>            连接器对外固定 IP（默认 127.0.0.1）
  --install-system-ca           映射为宿主系统信任请求并从透传参数中剥离（等价于 --trust-system-ca）
  --no-install-system-ca        映射为跳过宿主系统信任并从透传参数中剥离（等价于 --no-trust-system-ca）
  以下参数由安装器管理，放在 `--` 之后会被拒绝：--install-dir、--config、--secrets-dir、--storage-dir、
  --listen-port、--mcp-port。

系统信任（默认行为）:
  - 先检查部署 CA 是否已受系统信任；已信任不提示不安装。未信任时交互确认（默认是），非交互尝试安装
    （仅 root 或 sudo -n，不等待密码）；拒绝/失败/无权限时给出中文手工命令并继续完成安装，不误报已安装。
  - 支持 Debian/Ubuntu、RHEL/Fedora、SUSE、Arch、Alpine；不修改浏览器 NSS。
  - 安装器调用 setup 时统一传 --no-install-system-ca，由安装器在宿主侧处理；升级且本地 CA 存在时同样检查。
  - 系统信任模式或本地 CA 文件缺失时跳过并明确提示；可稍后运行 feedstock-connector ca trust。

安装布局:
  <安装目录>/
    app/bin/                     feedstock-connector、feedstock-connector-agent
    app/docker/connector-compose.yaml   仅容器包
    data/                        connector.json、secrets/、storage/（容器包挂载到 /data）
    connector.sh                 实例控制入口（薄包装，转发到 app/bin/feedstock-connector）
    connector.env                仅容器包：Compose 运行期变量（0600）
    install.env                  安装状态（非秘密）
    logs/、.run/                 日志与 pid（按需创建）
  ~/.config/feedstock-connector/current  当前实例指针（或 $XDG_CONFIG_HOME 下的同名路径）
  <cli-dir>/feedstock-connector          全局 CLI（Go 二进制；运行时/运维/实例控制/CA）
  <cli-dir>/feedstock-connector-agent    宿主机 agent CLI（guide/validate/ingest/download；仅 --work-root 选择实例）

首次安装与升级:
  - 首次安装：确认后运行 setup 配置连接器，随后启动服务并等待就绪。
  - 升级：对原安装目录重跑本脚本；data/ 保留并复用已有配置，只替换 app/ 与入口；未显式传 --cli-dir 时沿用
    install.env 中记录的全局 CLI 位置；缺少 data/connector.json 或指定 --reconfigure 时重新运行 setup。
  - 变更连接器 HTTPS 端口或 MCP 端口需要同时使用 --reconfigure。
  - 独立包后台进程 pid 位于 <安装目录>/.run/connector.pid，日志位于 <安装目录>/logs/。
  - 容器包卸载仅停止/移除容器，不删除卷与已加载镜像。

全局 CLI 与卸载:
  - 安装完成后可在任意目录运行：feedstock-connector status / start / stop / restart / logs /
    setup / mcp config / ca / uninstall；数据接入与下载使用 feedstock-connector-agent（仅 --work-root 选择实例）：
    feedstock-connector-agent --work-root <数据目录> guide | validate | ingest | download。
  - 全局 CLI/agent CLI 命令目标已存在非本项目文件时：交互模式询问是否清空并替换（默认取消）；非交互模式拒绝并
    退出码 3（提示改用 --cli-dir 或 --force-cli）。目标为目录或符号链接时不会静默覆盖。
  - 不在 PATH 时只打印 shell 配置命令，不自动修改 profile。
  - 卸载默认保留 data/；交互模式会询问是否同时清除数据（默认否）；自动化需显式 --yes，删除数据再加 --purge-data：
      feedstock-connector uninstall --yes
      feedstock-connector uninstall --purge-data --yes
    卸载仅删除本项目全局 CLI 与 feedstock-connector-agent（旧 marker 或 Go 二进制/工具 `--version` 归属判定）与指向本实例的指针；
    当前指针指向其他安装时不会删除全局 CLI 或指针。升级/卸载会清理旧版 agent 工具、旧 skills 与 .download-tmp 残留，不提供旧命令别名。

常用示例:
  # 首次安装（交互式确认，setup 交互询问）
  bash install-connector.sh --install-dir "$HOME/.local/share/feedstock-connector" --port 9044 --mcp-port 9045

  # 首次安装（自动化；非交互 setup 需通过 `--` 提供中心/CA/账户或 PAT 参数）
  bash install-connector.sh --non-interactive \
    --install-dir "$HOME/.local/share/feedstock-connector" --port 9044 \
    -- --center-url https://center.example:9043 --ca-fingerprint <sha256> --pat-file "$HOME/pat.txt"

  # 升级（保留 data/ 与现有配置）
  bash install-connector.sh --non-interactive --install-dir "$HOME/.local/share/feedstock-connector"

  # 升级并重新运行 setup（可修改证书/CA/PAT/连接器/端口；保留 data/）
  bash install-connector.sh --non-interactive --reconfigure --port 9045 --mcp-port 9046 \
    --install-dir "$HOME/.local/share/feedstock-connector"

  # 安装后检查状态、查看日志与卸载
  feedstock-connector status --json
  feedstock-connector logs --lines 100
  feedstock-connector start
  feedstock-connector uninstall

说明:
  - 交互式安装需要 TTY；自动化请加 --non-interactive。
  - 非交互模式默认 external_ip=127.0.0.1，对外取数 origin 为 https://127.0.0.1:<端口>；
    跨设备访问请通过 setup 参数传 --external-ip 与 --public-fetch-origin。
  - 安装器不打印密码、PAT、连接器凭据或私钥。
HELP_EOF
}

# ---------------------------------------------------------------------------
# env 文件读写（与 Go 实例控制/CA 命令相同引号规则）
# ---------------------------------------------------------------------------
env_quote() {
  local v="${1-}"
  case "$v" in
    *$'\n'*|*$'\r'*) die "配置值包含换行，无法写入 env 文件" "请检查安装目录/CLI 路径是否包含换行字符。" ;;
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
  local file="$1" key="$2" line first=1
  [ -f "$file" ] || return 0
  while IFS= read -r line || [ -n "$line" ]; do
    if [ "$first" -eq 1 ]; then
      first=0
      line="${line#$'\xEF\xBB\xBF'}"
    fi
    line="${line%$'\r'}"
    case "$line" in
      "${key}="*)
        env_unquote "${line#*=}"
        return 0
        ;;
    esac
  done <"$file"
}

env_file_set() {
  local file="$1" key="$2" value="$3" quoted tmp mode
  [ -f "$file" ] || return 1
  quoted="$(env_quote "$value")" || return 1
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
# 参数解析、setup 参数与信任模式
# ---------------------------------------------------------------------------
DEFAULT_INSTALL_DIR="${HOME:-/root}/.local/share/feedstock-connector"
INSTALL_DIR_RAW=""
PROJECT_RAW=""
PORT_RAW=""
MCP_PORT_RAW=""
CLI_DIR_RAW=""
CLI_TRUST_CA=""; SET_TRUST_CA=0; SEEN_TRUST_YES=0; SEEN_TRUST_NO=0
MAPPED_TRUST_CA=""; EFFECTIVE_TRUST_MODE="auto"
NON_INTERACTIVE=0; RECONFIGURE=0; FORCE_CLI=0
SET_INSTALL_DIR=0; SET_PROJECT=0; SET_PORT=0; SET_MCP_PORT=0; SET_CLI_DIR=0
SETUP_ARGS=()
PACKAGE_KIND=""
HAD_EXISTING=0
EX_PORT=""; EX_MCP_PORT=""; EX_CLI_PATH=""; EX_INSTALLED_AT=""; EX_PROJECT=""; EX_DATA_DIR=""; EX_VERSION=""
EX_HOST_UID=""; EX_HOST_GID=""; EX_CONNECTOR_UID=""
TARGET=""; APP_DIR=""; DATA_DIR=""; STATE_FILE=""; CONNECTOR_ENV=""
EFFECTIVE_PORT=""; EFFECTIVE_MCP_PORT=""; EFFECTIVE_PROJECT=""
SOURCE_VERSION=""; SOURCE_APP_VERSION=""; SOURCE_COMMIT=""
HOST_UID=""; HOST_GID=""; CONNECTOR_UID=""; HOST_ARCH=""
CLI_DIR=""; CLI_PATH=""; POINTER_PATH=""
NEED_SETUP=0
CA_TRUST_SUMMARY=""

validate_port() {
  case "${1:-}" in ''|*[!0-9]*) return 1 ;; esac
  [ "$1" -ge 1 ] && [ "$1" -le 65535 ]
}

normalize_trust_mode() {
  case "${1:-}" in
    ''|auto) printf 'auto' ;;
    1|true|TRUE|yes|YES|on) printf 'yes' ;;
    0|false|FALSE|no|NO|off) printf 'no' ;;
    *) return 1 ;;
  esac
}

parse_args() {
  local env_install="${CONNECTOR_INSTALL_DIR:-}"
  local env_project="${CONNECTOR_INSTALL_PROJECT:-}"
  local env_port="${CONNECTOR_INSTALL_PORT:-}"
  local env_mcp_port="${CONNECTOR_MCP_PORT:-}"
  local env_cli="${CONNECTOR_INSTALL_CLI_DIR:-}"
  local cli_install="" cli_project="" cli_port="" cli_mcp_port="" cli_cli=""
  [ "${CONNECTOR_INSTALL_NON_INTERACTIVE:-0}" = "1" ] && NON_INTERACTIVE=1
  [ "${CONNECTOR_INSTALL_FORCE_CLI:-0}" = "1" ] && FORCE_CLI=1

  while [ "$#" -gt 0 ]; do
    case "$1" in
      --install-dir)
        [ "$#" -ge 2 ] || usage_error "--install-dir 需要目录" "示例：bash install-connector.sh --install-dir \"\$HOME/.local/share/feedstock-connector\""
        cli_install="$2"; SET_INSTALL_DIR=1; shift 2 ;;
      --install-dir=*)
        cli_install="${1#--install-dir=}"; SET_INSTALL_DIR=1; shift ;;
      --project-name)
        [ "$#" -ge 2 ] || usage_error "--project-name 需要名称" "示例：bash install-connector.sh --project-name feedstock-connector"
        cli_project="$2"; SET_PROJECT=1; shift 2 ;;
      --project-name=*)
        cli_project="${1#--project-name=}"; SET_PROJECT=1; shift ;;
      --port)
        [ "$#" -ge 2 ] || usage_error "--port 需要端口" "示例：bash install-connector.sh --port 9044"
        cli_port="$2"; SET_PORT=1; shift 2 ;;
      --port=*)
        cli_port="${1#--port=}"; SET_PORT=1; shift ;;
      --mcp-port)
        [ "$#" -ge 2 ] || usage_error "--mcp-port 需要端口" "示例：bash install-connector.sh --mcp-port 9045"
        cli_mcp_port="$2"; SET_MCP_PORT=1; shift 2 ;;
      --mcp-port=*)
        cli_mcp_port="${1#--mcp-port=}"; SET_MCP_PORT=1; shift ;;
      --trust-system-ca) CLI_TRUST_CA="yes"; SET_TRUST_CA=1; SEEN_TRUST_YES=1; shift ;;
      --no-trust-system-ca) CLI_TRUST_CA="no"; SET_TRUST_CA=1; SEEN_TRUST_NO=1; shift ;;
      --reconfigure) RECONFIGURE=1; shift ;;
      --non-interactive) NON_INTERACTIVE=1; shift ;;
      --cli-dir)
        [ "$#" -ge 2 ] || usage_error "--cli-dir 需要目录" "示例：bash install-connector.sh --cli-dir \"\$HOME/.local/bin\""
        cli_cli="$2"; SET_CLI_DIR=1; shift 2 ;;
      --cli-dir=*)
        cli_cli="${1#--cli-dir=}"; SET_CLI_DIR=1; shift ;;
      --force-cli) FORCE_CLI=1; shift ;;
      --) shift; SETUP_ARGS=("$@"); break ;;
      -h|--help) print_help; exit 0 ;;
      -*) usage_error "未知参数: $1（运行 --help 查看用法；setup 参数请放在 -- 之后）" "示例：bash install-connector.sh --non-interactive --install-dir <目录> -- <setup 参数...>" ;;
      *) usage_error "未知位置参数: $1（运行 --help 查看用法；setup 参数请放在 -- 之后）" "示例：bash install-connector.sh --non-interactive --install-dir <目录> -- <setup 参数...>" ;;
    esac
  done

  if [ "$SET_INSTALL_DIR" -eq 1 ]; then
    [ -n "$cli_install" ] || usage_error "--install-dir 不能为空" "示例：bash install-connector.sh --install-dir \"\$HOME/.local/share/feedstock-connector\""
    env_install="$cli_install"
  fi
  if [ "$SET_PROJECT" -eq 1 ]; then
    [ -n "$cli_project" ] || usage_error "--project-name 不能为空" "示例：bash install-connector.sh --project-name feedstock-connector"
    env_project="$cli_project"
  fi
  if [ "$SET_PORT" -eq 1 ]; then
    [ -n "$cli_port" ] || usage_error "--port 不能为空" "示例：bash install-connector.sh --port $DEFAULT_PORT"
    env_port="$cli_port"
  fi
  if [ "$SET_MCP_PORT" -eq 1 ]; then
    [ -n "$cli_mcp_port" ] || usage_error "--mcp-port 不能为空" "示例：bash install-connector.sh --mcp-port 9045"
    env_mcp_port="$cli_mcp_port"
  fi
  if [ "$SET_CLI_DIR" -eq 1 ]; then
    [ -n "$cli_cli" ] || usage_error "--cli-dir 不能为空" "示例：bash install-connector.sh --cli-dir \"\$HOME/.local/bin\""
    case "$cli_cli" in
      /*) ;;
      *) usage_error "--cli-dir 必须是绝对路径: $cli_cli" "例如 --cli-dir \"\$HOME/.local/bin\"" ;;
    esac
    if [ -e "$cli_cli" ] && [ ! -d "$cli_cli" ]; then
      usage_error "--cli-dir 不是目录: $cli_cli" "请传入目录路径，或去掉该选项使用默认位置"
    fi
    env_cli="$cli_cli"
  fi

  if [ -z "$env_install" ]; then
    [ -n "${HOME:-}" ] || usage_error "未设置 HOME，无法确定默认安装目录" "请使用 --install-dir 指定安装目录。"
    env_install="$DEFAULT_INSTALL_DIR"
  fi
  INSTALL_DIR_RAW="$env_install"
  PROJECT_RAW="${env_project:-$DEFAULT_PROJECT}"
  PORT_RAW="${env_port:-$DEFAULT_PORT}"
  MCP_PORT_RAW="$env_mcp_port"
  CLI_DIR_RAW="$env_cli"
  if [ "$SET_PORT" -eq 1 ] || [ -n "${CONNECTOR_INSTALL_PORT:-}" ]; then
    validate_port "$PORT_RAW" || usage_error "端口非法: $PORT_RAW" "请使用 --port 指定 1..65535 的整数端口（默认 $DEFAULT_PORT）。"
  fi
  if [ "$SET_MCP_PORT" -eq 1 ] || [ -n "${CONNECTOR_MCP_PORT:-}" ]; then
    validate_port "$MCP_PORT_RAW" || usage_error "MCP 端口非法: $MCP_PORT_RAW" "请使用 --mcp-port 指定 1..65535 的整数端口（默认连接器端口 + 1）。"
  fi
}

# 拒绝由安装器管理的 setup 参数；把 --install-system-ca/--no-install-system-ca 映射为宿主信任请求并剥离。
validate_setup_args() {
  local arg
  local -a filtered=()
  for arg in ${SETUP_ARGS[@]+"${SETUP_ARGS[@]}"}; do
    case "$arg" in
      --install-dir|--install-dir=*|--config|--config=*|--secrets-dir|--secrets-dir=*|--storage-dir|--storage-dir=*|--listen-port|--listen-port=*|--mcp-port|--mcp-port=*)
        usage_error "setup 参数 ${arg%%=*} 由安装器管理（数据目录固定为 <安装目录>/data，连接器端口由 --port 指定，MCP 端口由 --mcp-port 指定）" \
          "请去掉该参数后重试：bash install-connector.sh --install-dir <目录> --port <端口> --mcp-port <端口> -- <其他 setup 参数...>"
        ;;
      --install-system-ca)
        if [ "$MAPPED_TRUST_CA" = "no" ]; then
          usage_error "--install-system-ca 与 --no-install-system-ca 不能同时使用" "请只保留其中一个，或改用安装器选项 --trust-system-ca/--no-trust-system-ca。"
        fi
        MAPPED_TRUST_CA="yes"
        continue
        ;;
      --no-install-system-ca)
        if [ "$MAPPED_TRUST_CA" = "yes" ]; then
          usage_error "--install-system-ca 与 --no-install-system-ca 不能同时使用" "请只保留其中一个，或改用安装器选项 --trust-system-ca/--no-trust-system-ca。"
        fi
        MAPPED_TRUST_CA="no"
        continue
        ;;
      --install-system-ca=*|--no-install-system-ca=*)
        usage_error "setup 参数 ${arg%%=*} 不接受赋值形式: $arg" "请直接使用 --install-system-ca 或 --no-install-system-ca，且放在 -- 之后。"
        ;;
      *)
        filtered+=("$arg")
        ;;
    esac
  done
  SETUP_ARGS=(${filtered[@]+"${filtered[@]}"})
}

resolve_effective_trust_mode() {
  if [ "$SEEN_TRUST_YES" -eq 1 ] && [ "$SEEN_TRUST_NO" -eq 1 ]; then
    usage_error "--trust-system-ca 与 --no-trust-system-ca 不能同时使用" "请只保留其中一个。"
  fi
  local env_mode="auto"
  if [ -n "${CONNECTOR_INSTALL_TRUST_CA:-}" ]; then
    env_mode="$(normalize_trust_mode "$CONNECTOR_INSTALL_TRUST_CA")" || usage_error "CONNECTOR_INSTALL_TRUST_CA 非法: $CONNECTOR_INSTALL_TRUST_CA" "请使用 1 或 0，或不设置该环境变量（默认自动检查/尝试）。"
  fi
  if [ "$SET_TRUST_CA" -eq 1 ]; then
    EFFECTIVE_TRUST_MODE="$CLI_TRUST_CA"
  elif [ -n "${CONNECTOR_INSTALL_TRUST_CA:-}" ]; then
    EFFECTIVE_TRUST_MODE="$env_mode"
  elif [ -n "$MAPPED_TRUST_CA" ]; then
    EFFECTIVE_TRUST_MODE="$MAPPED_TRUST_CA"
  else
    EFFECTIVE_TRUST_MODE="auto"
  fi
}

setup_arg_present() {
  local name="$1" arg
  for arg in ${SETUP_ARGS[@]+"${SETUP_ARGS[@]}"}; do
    case "$arg" in
      "$name"|"$name"=*) return 0 ;;
    esac
  done
  return 1
}

# ---------------------------------------------------------------------------
# 发布包识别与完整性校验
# ---------------------------------------------------------------------------
detect_package_kind() {
  if [ -f "$SOURCE_ROOT/images/connector.tar" ] || [ -f "$SOURCE_ROOT/images/manifest.env" ]; then
    PACKAGE_KIND="container"
  elif [ -f "$SOURCE_ROOT/feedstock-connector" ]; then
    PACKAGE_KIND="standalone"
  else
    PACKAGE_KIND=""
  fi
}

release_get() {
  local key="$1" line
  [ -f "$SOURCE_ROOT/RELEASE-INFO" ] || return 0
  while IFS= read -r line || [ -n "$line" ]; do
    line="${line%$'\r'}"
    case "$line" in
      "${key}="*) printf '%s' "${line#*=}"; return 0 ;;
    esac
  done <"$SOURCE_ROOT/RELEASE-INFO"
}

verify_package() {
  detect_package_kind
  [ -n "$PACKAGE_KIND" ] || die "不是完整的连接器发布包（缺少 RELEASE-INFO/两二进制或容器镜像清单）：$SOURCE_ROOT" \
    "请解压完整发布包后，在包目录内运行 install-connector.sh；或运行 bash install-connector.sh --help 查看用法。"

  local -a required=()
  required=(RELEASE-INFO SHA256SUMS install-connector.sh connector.sh feedstock-connector feedstock-connector-agent config.example.json README.md)
  if [ "$PACKAGE_KIND" = "container" ]; then
    required+=(docker/connector-compose.yaml images/manifest.env images/connector.tar)
  fi
  local missing=() path
  for path in "${required[@]}"; do
    [ -f "$SOURCE_ROOT/$path" ] || missing+=("$path")
  done
  if [ "${#missing[@]}" -gt 0 ]; then
    die "不是完整的连接器发布包（缺少：${missing[*]}）：$SOURCE_ROOT" "请重新解压完整发布包后重试。"
  fi
  for path in feedstock-connector feedstock-connector-agent; do
    [ -x "$SOURCE_ROOT/$path" ] || die "发布包内的连接器二进制不可执行: $SOURCE_ROOT/$path" "请检查发布包解压权限，或重新解压完整发布包。"
  done

  local name format version release_version project_version commit created_at pattern platform image
  name="$(release_get name)"; format="$(release_get format)"; version="$(release_get version)"
  release_version="$(release_get release_version)"; project_version="$(release_get project_version)"
  commit="$(release_get commit)"; created_at="$(release_get created_at)"; pattern="$(release_get pattern)"
  platform="$(release_get platform)"; image="$(release_get image)"
  [ "$name" = "feedstock-connector" ] || die "发布包 RELEASE-INFO 的 name 非法: ${name:-空}" "请重新获取完整发布包。"
  [ "$format" = "1" ] || die "发布包 RELEASE-INFO 的 format 非法: ${format:-空}" "请重新获取完整发布包。"
  [[ "$version" =~ ^[A-Za-z0-9][A-Za-z0-9_.-]*$ ]] || die "发布包 RELEASE-INFO 的应用版本非法: ${version:-空}" "请重新获取完整发布包。"
  [[ "$commit" =~ ^[0-9a-f]{40}$ ]] || die "发布包 RELEASE-INFO 的 commit 非法: ${commit:-空}" "请重新获取完整发布包。"
  [ -n "$project_version" ] || die "发布包 RELEASE-INFO 缺少 project_version" "请重新获取完整发布包。"
  [ -n "$created_at" ] || die "发布包 RELEASE-INFO 缺少 created_at" "请重新获取完整发布包。"
  if [ "$release_version" != "${version}-${commit:0:9}" ]; then
    die "发布包 RELEASE-INFO 的 release_version 与应用版本/commit 不一致: ${release_version:-空}" "请重新获取完整发布包。"
  fi
  local want_pattern="standalone" want_platform="linux-x86_64"
  if [ "$PACKAGE_KIND" = "container" ]; then
    want_pattern="container"; want_platform="linux-${HOST_ARCH}"
  fi
  [ "$pattern" = "$want_pattern" ] || die "发布包 RELEASE-INFO 的 pattern 与包类型不一致（期望 $want_pattern，实际 ${pattern:-空}）" "请确认使用了对应类型的发布包。"
  [ "$platform" = "$want_platform" ] || die "发布包 RELEASE-INFO 的 platform 与主机/包类型不一致（期望 $want_platform，实际 ${platform:-空}）" "请确认使用了对应架构的发布包。"
  SOURCE_APP_VERSION="$version"
  SOURCE_VERSION="$release_version"
  SOURCE_COMMIT="$commit"

  # 容器镜像清单与离线镜像文件。
  if [ "$PACKAGE_KIND" = "container" ]; then
    local manifest_name manifest_arch manifest_file
    manifest_name="$(env_file_get "$SOURCE_ROOT/images/manifest.env" IMAGE_CONNECTOR_NAME)"
    manifest_arch="$(env_file_get "$SOURCE_ROOT/images/manifest.env" IMAGE_ARCH)"
    manifest_file="$(env_file_get "$SOURCE_ROOT/images/manifest.env" IMAGE_CONNECTOR_FILE)"
    [ -n "$manifest_name" ] && [ -n "$manifest_arch" ] && [ -n "$manifest_file" ] || die "离线镜像清单损坏: $SOURCE_ROOT/images/manifest.env" "请重新获取完整发布包。"
    case "$manifest_file" in /*|*..*) die "离线镜像清单包含不安全路径: $manifest_file" "请重新获取完整发布包。" ;; esac
    [ -f "$SOURCE_ROOT/$manifest_file" ] || die "离线镜像文件缺失: $SOURCE_ROOT/$manifest_file" "请重新获取完整发布包。"
    [ "$manifest_arch" = "linux/${HOST_ARCH}" ] || die "离线镜像架构 ${manifest_arch} 与主机 linux/${HOST_ARCH} 不一致" "请使用与主机架构匹配的发布包。"
    [ "$manifest_name" = "$image" ] && [ -n "$image" ] || die "RELEASE-INFO image 与离线镜像清单不一致（image=${image:-空}，manifest=${manifest_name:-空}）" "请重新获取完整发布包。"
    OFFLINE_IMAGE_NAME="$manifest_name"
    OFFLINE_IMAGE_FILE="$manifest_file"
  fi

  # SHA256SUMS：格式、路径安全、覆盖必需文件，并逐项校验。
  local sums_file="$SOURCE_ROOT/SHA256SUMS"
  local line hash rel
  while IFS= read -r line || [ -n "$line" ]; do
    line="${line%$'\r'}"
    [ -n "$line" ] || continue
    if [[ ! "$line" =~ ^([0-9a-fA-F]{64})\ \ (.+)$ ]]; then
      die "SHA256SUMS 格式无效（需要 GNU sha256sum 格式）: ${line:0:80}" "请重新获取完整发布包。"
    fi
    rel="${line#*  }"
    case "$rel" in
      /*|*..*|*\\*) die "SHA256SUMS 包含不安全路径: $rel" "请重新获取完整发布包。" ;;
    esac
  done <"$sums_file"
  for path in "${required[@]}"; do
    [ "$path" = "SHA256SUMS" ] && continue
    grep -q "  ${path}$" "$sums_file" || die "SHA256SUMS 未覆盖必需文件: $path" "请重新获取完整发布包。"
  done
  command -v sha256sum >/dev/null 2>&1 || die "缺少依赖命令: sha256sum" "请安装 coreutils 后重试。"
  if ! ( cd "$SOURCE_ROOT" && sha256sum -c SHA256SUMS >/dev/null 2>&1 ); then
    die "发布包完整性校验失败（SHA256SUMS 不匹配）: $SOURCE_ROOT" "请重新解压或重新获取完整发布包。"
  fi
}

# ---------------------------------------------------------------------------
# 安装目录、已有安装与端口
# ---------------------------------------------------------------------------
host_arch() {
  case "$(uname -m)" in
    x86_64|amd64) printf 'amd64' ;;
    aarch64|arm64) printf 'arm64' ;;
    *) printf '%s' "$(uname -m)" ;;
  esac
}

resolve_install_dir() {
  local raw="$1" parent base
  raw="${raw#"${raw%%[![:space:]]*}"}"
  raw="${raw%"${raw##*[![:space:]]}"}"
  [ -n "$raw" ] || usage_error "安装目录不能为空" "示例：--install-dir \"\$HOME/.local/share/feedstock-connector\""
  case "$raw" in
    *$'\n'*|*$'\r'*) usage_error "安装目录不能包含换行/回车字符" "请使用单行绝对路径。" ;;
  esac
  if [ -e "$raw" ] || [ -L "$raw" ]; then
    [ -d "$raw" ] || die "安装目录已存在但不是目录: $raw" "请改用新的安装目录，或清理该路径后重试。"
    TARGET="$(cd "$raw" && pwd -P)" || die "无法访问安装目录: $raw" "请检查目录权限后重试。"
  else
    parent="$(dirname "$raw")"
    base="$(basename "$raw")"
    mkdir -p "$parent" 2>/dev/null || die "无法创建安装目录的父目录: $parent" "请检查权限，或改用可写的 --install-dir。"
    parent="$(cd "$parent" && pwd -P)" || die "无法访问安装目录父目录: $parent" "请检查目录权限后重试。"
    TARGET="$parent/$base"
  fi
  [ "$TARGET" != "/" ] || die "安装目录不能是 /" "请改用普通可写目录。"
  APP_DIR="$TARGET/app"
  DATA_DIR="$TARGET/data"
  STATE_FILE="$TARGET/install.env"
  CONNECTOR_ENV="$TARGET/connector.env"
}

has_container_markers() {
  [ -f "$TARGET/connector.env" ] || [ -f "$TARGET/app/docker/connector-compose.yaml" ]
}

load_existing_state() {
  HAD_EXISTING=0
  EX_PORT=""; EX_MCP_PORT=""; EX_CLI_PATH=""; EX_INSTALLED_AT=""; EX_PROJECT=""; EX_DATA_DIR=""; EX_VERSION=""
  EX_HOST_UID=""; EX_HOST_GID=""; EX_CONNECTOR_UID=""
  if [ -e "$STATE_FILE" ] || [ -L "$STATE_FILE" ]; then
    [ ! -L "$STATE_FILE" ] || die "安装状态文件是符号链接，拒绝使用: $STATE_FILE" "请改用新的安装目录重新安装。"
    [ -f "$STATE_FILE" ] || die "安装状态文件不是普通文件: $STATE_FILE" "请改用新的安装目录重新安装。"
    local fmt kind state_dir data_dir
    fmt="$(env_file_get "$STATE_FILE" INSTALL_FORMAT)"
    [ "$fmt" = "1" ] || usage_error "已有安装状态文件无效（INSTALL_FORMAT=${fmt:-空}）: $STATE_FILE" "请改用新的安装目录重新安装。"
    kind="$(env_file_get "$STATE_FILE" INSTALL_KIND)"
    case "$PACKAGE_KIND" in
      standalone)
        case "$kind" in
          standalone)
            if has_container_markers; then
              usage_error "安装目录同时包含 container 形态文件，无法作为 standalone 安装升级: $TARGET" "请改用新的安装目录重新安装。"
            fi
            ;;
          container|windows)
            usage_error "目录已是 ${kind} 形态安装，不能在原目录切换为 standalone: $TARGET" "请改用新的安装目录；如确认不再需要原安装，请先用原控制入口卸载。"
            ;;
          '') usage_error "已有安装缺少 INSTALL_KIND，无法识别为 standalone 安装: $TARGET" "请改用新的安装目录重新安装。" ;;
          *) usage_error "已有安装的 INSTALL_KIND 非法（${kind}）: $TARGET" "请改用新的安装目录重新安装。" ;;
        esac
        ;;
      container)
        if [ ! -f "$CONNECTOR_ENV" ] || [ ! -f "$TARGET/app/docker/connector-compose.yaml" ]; then
          die "检测到不完整容器安装（缺少 connector.env 或 app/docker/connector-compose.yaml）: $TARGET" "请修复文件或改用新的安装目录重新安装。"
        fi
        case "$kind" in
          container) ;;
          standalone|windows) usage_error "目录已是 ${kind} 形态安装，不能在原目录切换为 container: $TARGET" "请改用新的安装目录；如确认不再需要原安装，请先用原控制入口卸载。" ;;
          '') usage_error "已有安装缺少 INSTALL_KIND，无法识别为 container 安装: $TARGET" "请改用新的安装目录重新安装。" ;;
          *) usage_error "已有安装的 INSTALL_KIND 非法（${kind}）: $TARGET" "请改用新的安装目录重新安装。" ;;
        esac
        ;;
    esac
    state_dir="$(env_file_get "$STATE_FILE" INSTALL_DIR)"
    if [ -n "$state_dir" ]; then
      local state_real
      state_real="$(cd "$state_dir" 2>/dev/null && pwd -P || true)"
      if [ -z "$state_real" ] || [ "$state_real" != "$TARGET" ]; then
        usage_error "已有安装的 INSTALL_DIR（$state_dir）与当前安装目录（$TARGET）不一致" "请使用原安装目录，或改用新的安装目录重新安装。"
      fi
    fi
    data_dir="$(env_file_get "$STATE_FILE" DATA_DIR)"
    [ -n "$data_dir" ] || data_dir="$(env_file_get "$STATE_FILE" CONNECTOR_DATA_DIR)"
    if [ -n "$data_dir" ]; then
      local data_real=""
      case "$data_dir" in
        /*) data_real="$(cd "$data_dir" 2>/dev/null && pwd -P || true)" ;;
      esac
      if [ "$data_dir" != "$DATA_DIR" ] && [ "$data_real" != "$DATA_DIR" ]; then
        usage_error "已有安装的数据目录位于安装目录之外（$data_dir），拒绝接管: $TARGET" "请使用原安装器管理该安装，或改用新的安装目录。"
      fi
    fi
    HAD_EXISTING=1
    EX_PORT="$(env_file_get "$STATE_FILE" CONNECTOR_PORT)"
    EX_MCP_PORT="$(env_file_get "$STATE_FILE" MCP_PORT)"
    EX_CLI_PATH="$(env_file_get "$STATE_FILE" GLOBAL_CLI_PATH)"
    EX_INSTALLED_AT="$(env_file_get "$STATE_FILE" INSTALLED_AT)"
    EX_PROJECT="$(env_file_get "$STATE_FILE" PROJECT_NAME)"
    EX_DATA_DIR="$data_dir"
    EX_VERSION="$(env_file_get "$STATE_FILE" SOURCE_VERSION)"
    EX_HOST_UID="$(env_file_get "$STATE_FILE" HOST_UID)"
    EX_HOST_GID="$(env_file_get "$STATE_FILE" HOST_GID)"
    EX_CONNECTOR_UID="$(env_file_get "$STATE_FILE" CONNECTOR_UID)"
  fi

  if [ "$HAD_EXISTING" -eq 0 ] && [ -d "$TARGET" ]; then
    if [ "$PACKAGE_KIND" = "standalone" ] && has_container_markers; then
      usage_error "目标目录包含 container 形态安装文件，不能安装 standalone: $TARGET" "请改用新的安装目录。"
    fi
    local entry base
    for entry in "$TARGET"/* "$TARGET"/.[!.]* "$TARGET"/..?*; do
      [ -e "$entry" ] || [ -L "$entry" ] || continue
      base="$(basename "$entry")"
      case "$base" in
        app|data|logs|.run|.docker-config|skills|.app.new.*|.app.old.*|.tmp-install.*|.skills.new.*|.skills.old.*|connector.sh|connector.env|connector-ca-trust.sh|connector-control.sh|connector-cli.sh|connector-cli-install.sh|install-info.txt) ;;
        *) usage_error "目标目录非空且不是已有安装: $TARGET（发现 $base）" "请改用空目录，或清理现有文件后重试。" ;;
      esac
    done
  fi
}

refresh_existing_cli_dir() {
  if [ "$SET_CLI_DIR" -eq 0 ] && [ -z "${CONNECTOR_INSTALL_CLI_DIR:-}" ] && [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EX_CLI_PATH" ]; then
    case "$EX_CLI_PATH" in
      /*/*) CLI_DIR_RAW="$(dirname "$EX_CLI_PATH")" ;;
    esac
  fi
}

port_in_use() { # host port
  local host="$1" port="$2"
  case "$host" in
    0.0.0.0|::|''|localhost|::1) host="127.0.0.1" ;;
  esac
  (exec 3<>"/dev/tcp/$host/$port") 2>/dev/null || return 1
  exec 3>&- 3<&-
  return 0
}

derive_existing_mcp_port() {
  EXISTING_MCP_PORT=""
  [ "$HAD_EXISTING" -eq 1 ] || return 0
  local candidate=""
  if [ -f "$DATA_DIR/connector.json" ]; then
    candidate="$(sed -n 's/.*"mcp_listen_port"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\).*/\1/p' "$DATA_DIR/connector.json" 2>/dev/null | head -n1)"
    if [ -n "$candidate" ] && { ! validate_port "$candidate" || [ "$candidate" = "$EX_PORT" ]; }; then
      candidate=""
    fi
  fi
  if [ -z "$candidate" ] && [ -n "$EX_MCP_PORT" ] && validate_port "$EX_MCP_PORT" && [ "$EX_MCP_PORT" != "$EX_PORT" ]; then
    candidate="$EX_MCP_PORT"
  fi
  if [ -z "$candidate" ]; then
    local base="${EX_PORT:-$DEFAULT_PORT}"
    if validate_port "$base" && [ "$base" -lt 65535 ]; then
      candidate=$((base + 1))
    fi
  fi
  EXISTING_MCP_PORT="$candidate"
}

compute_effective_port() {
  if [ "$HAD_EXISTING" -eq 1 ]; then
    EFFECTIVE_PORT="${EX_PORT:-$DEFAULT_PORT}"
  else
    EFFECTIVE_PORT="$PORT_RAW"
  fi
  [ "$SET_PORT" -eq 1 ] && EFFECTIVE_PORT="$PORT_RAW"
  [ -n "$EFFECTIVE_PORT" ] || EFFECTIVE_PORT="$DEFAULT_PORT"
  validate_port "$EFFECTIVE_PORT" || usage_error "端口非法: $EFFECTIVE_PORT" "请使用 --port 指定 1..65535 的整数端口（默认 $DEFAULT_PORT）。"
}

compute_effective_mcp_port() {
  local candidate="" cfg_mcp=""
  derive_existing_mcp_port
  if [ "$SET_MCP_PORT" -eq 1 ]; then
    candidate="$MCP_PORT_RAW"
  elif [ -n "${CONNECTOR_MCP_PORT:-}" ]; then
    candidate="${CONNECTOR_MCP_PORT}"
  elif [ "$HAD_EXISTING" -eq 1 ]; then
    candidate="$EXISTING_MCP_PORT"
  elif [ -f "$DATA_DIR/connector.json" ]; then
    cfg_mcp="$(sed -n 's/.*"mcp_listen_port"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\).*/\1/p' "$DATA_DIR/connector.json" 2>/dev/null | head -n1)"
    if [ -n "$cfg_mcp" ] && validate_port "$cfg_mcp" && [ "$cfg_mcp" != "$EFFECTIVE_PORT" ]; then
      candidate="$cfg_mcp"
    fi
  fi
  if [ -z "$candidate" ]; then
    if [ "$EFFECTIVE_PORT" -lt 65535 ]; then
      candidate=$((EFFECTIVE_PORT + 1))
    else
      usage_error "无法推导 MCP 端口：listen_port=${EFFECTIVE_PORT} 时 listen_port + 1 超出 1..65535" "请使用 --mcp-port 指定 1..65535 且不同于连接器端口的 MCP 端口。"
    fi
  fi
  if [ "$candidate" = "$EFFECTIVE_PORT" ] && [ "$SET_MCP_PORT" -eq 0 ] && [ -z "${CONNECTOR_MCP_PORT:-}" ] && [ "$EFFECTIVE_PORT" -lt 65535 ]; then
    candidate=$((EFFECTIVE_PORT + 1))
  fi
  validate_port "$candidate" || usage_error "MCP 端口非法: $candidate" "请使用 --mcp-port 指定 1..65535 的整数端口（默认连接器端口 + 1）。"
  if [ "$candidate" = "$EFFECTIVE_PORT" ]; then
    usage_error "MCP 端口不能与连接器端口相同: $candidate" "请使用 --mcp-port 指定不同端口（默认连接器端口 + 1）。"
  fi
  EFFECTIVE_MCP_PORT="$candidate"
}

preflight_listen_ports() {
  [ "$HAD_EXISTING" -eq 1 ] && return 0
  if port_in_use 127.0.0.1 "$EFFECTIVE_PORT"; then
    usage_error "连接器端口 $EFFECTIVE_PORT 已被占用" "请停止占用该端口的进程，或使用 --port 选择其他端口。"
  fi
  if port_in_use 127.0.0.1 "$EFFECTIVE_MCP_PORT"; then
    usage_error "MCP 端口 $EFFECTIVE_MCP_PORT 已被占用" "请停止占用该端口的进程，或使用 --mcp-port 选择其他端口。"
  fi
}

resolve_effective_project() {
  if [ "$PACKAGE_KIND" != "container" ]; then
    [ "$SET_PROJECT" -eq 1 ] && usage_error "--project-name 仅适用于容器离线包" "独立包没有 Compose 项目名；请去掉该选项。"
    return 0
  fi
  if [ "$HAD_EXISTING" -eq 1 ]; then
    EFFECTIVE_PROJECT="${EX_PROJECT:-$DEFAULT_PROJECT}"
  else
    EFFECTIVE_PROJECT="$PROJECT_RAW"
  fi
  [ "$SET_PROJECT" -eq 1 ] && EFFECTIVE_PROJECT="$PROJECT_RAW"
  if [ "$NON_INTERACTIVE" -eq 0 ]; then
    local ans=""
    printf 'Compose 项目名 [%s]: ' "$EFFECTIVE_PROJECT" >&2
    IFS= read -r ans || die "读取输入失败" "请在交互式终端中运行，或追加 --non-interactive 与所需参数。"
    [ -n "$ans" ] && EFFECTIVE_PROJECT="$ans"
  fi
  case "$EFFECTIVE_PROJECT" in
    feedstock|feedstock-demo) usage_error "项目名 $EFFECTIVE_PROJECT 为开发/人工验收保留栈，禁止使用" "请使用其他项目名（默认 $DEFAULT_PROJECT）。" ;;
  esac
  [[ "$EFFECTIVE_PROJECT" =~ ^[a-z0-9][a-z0-9_-]{0,47}$ ]] || usage_error "项目名非法: $EFFECTIVE_PROJECT" "项目名需为小写字母/数字/_/-，1..48 位。"
  if [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EX_PROJECT" ] && [ "$EX_PROJECT" != "$EFFECTIVE_PROJECT" ]; then
    usage_error "已有安装使用 Compose 项目 $EX_PROJECT；更改项目名会切换数据目录/容器，请继续使用原项目名或改用新目录" "请去掉 --project-name 或传入原项目名。"
  fi
}

# ---------------------------------------------------------------------------
# 交互式确认与端口询问
# ---------------------------------------------------------------------------
interactive_dir_prompt() {
  [ "$NON_INTERACTIVE" -eq 0 ] || return 0
  local ans="" new_dir=""
  printf 'feedstock 连接器%s安装器（Linux）\n' "$([ "$PACKAGE_KIND" = "container" ] && printf '容器' || printf '独立包')" >&2
  printf '安装目录 [%s]: ' "$TARGET" >&2
  IFS= read -r ans || die "读取输入失败" "请在交互式终端中运行，或追加 --non-interactive 与所需参数。"
  if [ -n "$ans" ] && [ "$ans" != "$TARGET" ]; then
    resolve_install_dir "$ans"
    load_existing_state
    refresh_existing_cli_dir
  fi
}

interactive_ports_prompt() {
  [ "$NON_INTERACTIVE" -eq 0 ] || return 0
  local ans="" candidate="" mcp_default=""
  printf '连接器 HTTPS 端口 [%s]: ' "$EFFECTIVE_PORT" >&2
  IFS= read -r ans || die "读取输入失败" "请在交互式终端中运行，或追加 --non-interactive 与所需参数。"
  if [ -n "$ans" ] && [ "$ans" != "$EFFECTIVE_PORT" ]; then
    validate_port "$ans" || usage_error "端口非法: $ans" "请输入 1..65535 的整数端口，或直接回车使用默认值。"
    if [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EX_PORT" ] && [ "$ans" != "$EX_PORT" ] && [ "$RECONFIGURE" -eq 0 ]; then
      usage_error "变更监听端口需要同时重新运行 setup：请追加 --reconfigure" "示例：bash install-connector.sh --reconfigure --port $ans --install-dir \"$TARGET\"（data/ 会保留）"
    fi
    while :; do
      if [ "$HAD_EXISTING" -eq 1 ] && [ "$ans" = "$EX_PORT" ]; then break; fi
      if ! port_in_use 127.0.0.1 "$ans"; then break; fi
      printf '连接器端口 %s 已被占用，请重试或先停止占用进程：' "$ans" >&2
      IFS= read -r ans || die "读取输入失败" "请先停止占用端口的进程，或改用其他端口。"
      validate_port "$ans" || { printf '端口非法：%s（需要 1..65535 的整数），请重试。\n' "$ans" >&2; continue; }
    done
    EFFECTIVE_PORT="$ans"
  fi

  compute_effective_mcp_port
  mcp_default="$EFFECTIVE_MCP_PORT"
  while :; do
    printf '本地 MCP HTTP 回环端口 [%s]: ' "$mcp_default" >&2
    IFS= read -r ans || die "读取输入失败" "请在交互式终端中运行，或追加 --non-interactive 与所需参数。"
    candidate="${ans:-$mcp_default}"
    if ! validate_port "$candidate"; then
      printf 'MCP 端口非法：%s（需要 1..65535 的整数），请重试。\n' "$candidate" >&2
      continue
    fi
    if [ "$candidate" = "$EFFECTIVE_PORT" ]; then
      printf 'MCP 端口不能与连接器端口相同（%s），请重试。\n' "$EFFECTIVE_PORT" >&2
      continue
    fi
    if [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EXISTING_MCP_PORT" ] && [ "$candidate" != "$EXISTING_MCP_PORT" ] && [ "$RECONFIGURE" -eq 0 ]; then
      printf '变更 MCP 端口需要 -Reconfigure/--reconfigure 重新运行 setup；请直接回车沿用已有端口或重新运行安装器加 --reconfigure。\n' >&2
      continue
    fi
    if [ "$HAD_EXISTING" -eq 1 ] && [ "$candidate" = "$mcp_default" ]; then
      EFFECTIVE_MCP_PORT="$candidate"
      break
    fi
    if port_in_use 127.0.0.1 "$candidate"; then
      printf 'MCP 端口 %s 已被占用，请重试或先停止占用进程。\n' "$candidate" >&2
      continue
    fi
    EFFECTIVE_MCP_PORT="$candidate"
    break
  done
}

interactive_confirm() {
  [ "$NON_INTERACTIVE" -eq 0 ] || return 0
  local ans=""
  if [ "$HAD_EXISTING" -eq 1 ]; then
    if [ "$RECONFIGURE" -eq 1 ]; then
      printf '已有安装将停服后重新运行 setup（--reconfigure）；数据目录保留。\n' >&2
    else
      printf '\n检测到已有安装: %s\n' "$TARGET" >&2
      printf '  1) 升级并复用现有配置（保留 data/，不重新运行 setup；默认）\n' >&2
      printf '  2) 升级并重新运行 setup（默认沿用 data/ 中已有配置，可修改证书/CA/PAT/连接器）\n' >&2
      printf '  3) 取消\n' >&2
      printf '请选择 [1]: ' >&2
      IFS= read -r ans || die "读取输入失败" "请在交互式终端中运行，或追加 --non-interactive 与所需参数。"
      case "${ans:-1}" in
        1) ;;
        2) RECONFIGURE=1 ;;
        3) printf '已取消，未做任何更改。\n' >&2; exit 1 ;;
        *) die "无效选择: $ans" "请重新运行安装器并选择 1、2 或 3。" ;;
      esac
    fi
  else
    printf '\n将首次安装 feedstock 连接器：\n' >&2
    printf '  安装目录  %s\n' "$TARGET" >&2
    if [ "$PACKAGE_KIND" = "container" ]; then
      printf '  Compose   project=%s port=%s\n' "$EFFECTIVE_PROJECT" "$EFFECTIVE_PORT" >&2
    fi
    printf '  监听端口  %s\n' "$EFFECTIVE_PORT" >&2
    printf '  MCP 端口  %s（HTTP 回环，仅 127.0.0.1）\n' "$EFFECTIVE_MCP_PORT" >&2
    printf '  首次安装会运行 setup；setup 将询问中心地址、CA 指纹/文件、数据源账户/PAT 与对外取数地址。\n' >&2
    printf '确认开始？[Y/n]: ' >&2
    IFS= read -r ans || die "读取输入失败" "请在交互式终端中运行，或追加 --non-interactive 与所需参数。"
    case "${ans:-y}" in
      y|Y|yes|YES|Yes|是) ;;
      n|N|no|NO|否) printf '已取消，未做任何更改。\n' >&2; exit 1 ;;
      *) die "无效选择: $ans" "请重新运行安装器并输入 y 或 n。" ;;
    esac
  fi
}

# ---------------------------------------------------------------------------
# 全局 CLI 安装、冲突判定、指针与 PATH 提示
# ---------------------------------------------------------------------------
cli_default_dir() {
  local uid="${1:-$(id -u)}"
  if [ "$uid" = "0" ]; then
    printf '/usr/local/bin'
    return 0
  fi
  [ -n "${HOME:-}" ] || return 1
  printf '%s/.local/bin' "$HOME"
}

cli_strip_slashes() {
  local p="$1"
  while [ "${p%/}" != "$p" ] && [ "$p" != "/" ]; do p="${p%/}"; done
  printf '%s' "$p"
}

cli_resolve_dir() {
  local raw="${1:-}" dir default_dir parent
  if [ -n "$raw" ]; then
    case "$raw" in
      /*) ;;
      *) usage_error "--cli-dir 必须是绝对路径: $raw" "请传入绝对路径目录，例如 --cli-dir \"\$HOME/.local/bin\"" ;;
    esac
    dir="$raw"
  else
    default_dir="$(cli_default_dir)" || usage_error "HOME 未设置，无法确定默认 CLI 安装位置" "请设置 HOME，或使用 --cli-dir <目录>"
    dir="$default_dir"
  fi
  dir="$(cli_strip_slashes "$dir")"
  [ -n "$dir" ] || dir="/"
  [ "$dir" != "/" ] || usage_error "--cli-dir 不能是 /" "请传入具体目录，例如 --cli-dir \"\$HOME/.local/bin\""
  if [ -e "$dir" ] || [ -L "$dir" ]; then
    [ -d "$dir" ] || usage_error "--cli-dir 不是目录: $dir" "请传入目录路径，例如 --cli-dir \"\$HOME/.local/bin\""
    dir="$(cd "$dir" 2>/dev/null && pwd -P)" || usage_error "无法访问 CLI 目录: $dir" "请检查目录权限后重试"
  else
    parent="$dir"
    while [ "$parent" != "/" ] && [ ! -d "$parent" ]; do parent="$(dirname "$parent")"; done
    if [ ! -d "$parent" ] || [ ! -w "$parent" ]; then
      usage_error "CLI 目录不可创建（父目录不可写）: $dir" "请检查父目录权限，或改用可写的 --cli-dir <目录>"
    fi
  fi
  if [ -d "$dir" ] && [ ! -w "$dir" ]; then
    usage_error "CLI 目录不可写: $dir" "请检查目录权限，或改用可写的 --cli-dir <目录>"
  fi
  CLI_DIR="$dir"
}

# 按目标状态安装：CLI_STATE = absent|managed|conflict|force|blocked
cli_target_state() { # target kind tool-name
  local target="$1" kind="$2" tool="$3" out=""
  CLI_STATE=''
  if [ -L "$target" ]; then
    if [ "$FORCE_CLI" -eq 1 ]; then CLI_STATE='force'; else CLI_STATE='conflict'; fi
    return 0
  fi
  if [ -d "$target" ]; then
    CLI_STATE='blocked'
    return 0
  fi
  if [ ! -e "$target" ]; then
    CLI_STATE='absent'
    return 0
  fi
  if [ -f "$target" ] && [ -r "$target" ] && grep -qxF "$CLI_MARKER" "$target" 2>/dev/null; then
    CLI_STATE='managed'
    return 0
  fi
  if [ -f "$target" ] && [ -x "$target" ]; then
    out="$("$target" --version 2>/dev/null | head -n1 | tr -d '\r' || true)"
    if [ "$kind" = "main" ]; then
      case "$out" in
        "feedstock-connector "*) CLI_STATE='managed'; return 0 ;;
      esac
    else
      case "$out" in
        "$tool "*) CLI_STATE='managed'; return 0 ;;
      esac
    fi
  fi
  if [ "$FORCE_CLI" -eq 1 ]; then CLI_STATE='force'; else CLI_STATE='conflict'; fi
  return 0
}

cli_conflict_noninteractive() {
  local target="$1"
  printf '错误：全局 CLI/agent CLI 命令目标位置存在非本项目文件: %s\n' "$target" >&2
  printf '      为避免覆盖未知文件，已停止安装。\n' >&2
  printf '下一步：改用其他目录（--cli-dir <目录>），或确认覆盖后加 --force-cli 重试。\n' >&2
}

cli_prompt_replace() {
  local target="$1" ans=""
  printf '以下同名文件不是本项目生成的全局 CLI/agent CLI 命令：%s\n' "$target" >&2
  printf '是否清空并替换？选择否则不改动 [y/N]: ' >&2
  IFS= read -r ans || return 1
  case "${ans:-n}" in
    y|Y|yes|YES|是) return 0 ;;
    *) return 1 ;;
  esac
}

# 写入前预检：CLI 目录、目标冲突（未知文件退出 3）、指针可写。
preflight_cli() {
  local target
  cli_resolve_dir "$CLI_DIR_RAW"
  local -a targets=(
    "$CLI_DIR/feedstock-connector|main|feedstock-connector"
    "$CLI_DIR/feedstock-connector-agent|tool|feedstock-connector-agent"
  )
  local item path kind tool
  for item in "${targets[@]}"; do
    IFS='|' read -r path kind tool <<<"$item"
    cli_target_state "$path" "$kind" "$tool"
    case "$CLI_STATE" in
      blocked) usage_error "目标路径是目录，无法安装: $path" "请检查该路径，或改用 --cli-dir <目录> 安装到其他位置。" ;;
      conflict)
        if [ "$NON_INTERACTIVE" -eq 1 ]; then
          cli_conflict_noninteractive "$path"
          exit 3
        fi
        if ! cli_prompt_replace "$path"; then
          printf '已取消安装，未修改目标文件: %s\n' "$path" >&2
          printf '下一步：可改用 --cli-dir <目录> 安装到其他位置，或使用 --force-cli 显式覆盖。\n' >&2
          exit 3
        fi
        ;;
    esac
  done
  if ! cli_pointer_precheck; then
    usage_error "${CLI_POINTER_ERROR:-当前实例指针不可用}" "请修复当前实例指针位置（或设置 XDG_CONFIG_HOME / HOME）后重试；未修改任何文件。"
  fi
}

cli_pointer_base() {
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

cli_pointer_precheck() {
  local base dir ptr parent
  CLI_POINTER_ERROR=""
  base="$(cli_pointer_base)" || { CLI_POINTER_ERROR="HOME 未设置或 XDG_CONFIG_HOME 不是绝对路径，无法确定当前实例指针位置"; return 1; }
  dir="$base/feedstock-connector"
  ptr="$dir/current"
  if [ -L "$dir" ]; then CLI_POINTER_ERROR="当前实例指针目录是符号链接，已拒绝覆盖: $dir"; return 1; fi
  if [ -e "$dir" ] && [ ! -d "$dir" ]; then CLI_POINTER_ERROR="当前实例指针路径不是目录: $dir"; return 1; fi
  if [ -L "$ptr" ]; then CLI_POINTER_ERROR="当前实例指针文件是符号链接，已拒绝覆盖: $ptr"; return 1; fi
  if [ -e "$ptr" ] && [ ! -f "$ptr" ]; then CLI_POINTER_ERROR="当前实例指针不是普通文件: $ptr"; return 1; fi
  if [ -e "$ptr" ] && [ ! -O "$ptr" ]; then CLI_POINTER_ERROR="当前实例指针文件的属主不是当前用户，已拒绝覆盖: $ptr"; return 1; fi
  if [ -d "$dir" ]; then
    if [ ! -O "$dir" ]; then CLI_POINTER_ERROR="当前实例指针目录的属主不是当前用户，已拒绝覆盖: $dir"; return 1; fi
    if [ ! -w "$dir" ]; then CLI_POINTER_ERROR="当前实例指针目录不可写: $dir"; return 1; fi
  else
    parent="$dir"
    while [ "$parent" != "/" ] && [ ! -d "$parent" ]; do parent="$(dirname "$parent")"; done
    if [ ! -d "$parent" ] || [ ! -w "$parent" ]; then CLI_POINTER_ERROR="无法创建当前实例指针目录（父目录不可写）: $dir"; return 1; fi
  fi
  return 0
}

write_pointer() {
  local target="$1" base dir ptr tmp
  CLI_POINTER_ERROR=""
  POINTER_PATH=""
  if ! cli_pointer_precheck; then return 1; fi
  base="$(cli_pointer_base)" || return 1
  dir="$base/feedstock-connector"
  ptr="$dir/current"
  if [ ! -d "$dir" ]; then
    mkdir -p "$dir" 2>/dev/null || { CLI_POINTER_ERROR="无法创建当前实例指针目录: $dir"; return 1; }
  fi
  chmod 700 "$dir" 2>/dev/null || { CLI_POINTER_ERROR="无法设置当前实例指针目录权限为 700: $dir"; return 1; }
  tmp="$(umask 077; mktemp "$dir/.current.XXXXXX" 2>/dev/null)" || { CLI_POINTER_ERROR="无法在指针目录创建临时文件: $dir"; return 1; }
  if ! printf '%s\n' "$target" >"$tmp" 2>/dev/null; then rm -f "$tmp"; CLI_POINTER_ERROR="写入当前实例指针临时文件失败: $tmp"; return 1; fi
  if ! chmod 600 "$tmp" 2>/dev/null; then rm -f "$tmp"; CLI_POINTER_ERROR="无法设置当前实例指针权限为 600: $tmp"; return 1; fi
  if ! mv -f "$tmp" "$ptr" 2>/dev/null; then rm -f "$tmp"; CLI_POINTER_ERROR="更新当前实例指针失败: $ptr"; return 1; fi
  POINTER_PATH="$ptr"
  return 0
}

cli_path_contains() {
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

cli_path_hint() {
  local dir="$1"
  if cli_path_contains "$dir"; then return 0; fi
  cat >&2 <<EOF
提示: $dir 不在当前 PATH 中，新终端里可能无法直接运行 feedstock-connector。
请将以下配置加入 ~/.bashrc 或 ~/.profile（zsh 用户用 ~/.zshrc）后重新打开终端；安装器不会自动修改 shell 配置：
  echo 'export PATH="$dir:\$PATH"' >> ~/.bashrc
当前终端也可先执行：
  export PATH="$dir:\$PATH"
EOF
}

install_binary_atomic() { # source destination
  local src="$1" dest="$2" tmp
  tmp="$(umask 022; mktemp "$CLI_DIR/.feedstock.XXXXXX" 2>/dev/null)" || return 1
  if ! cp -f "$src" "$tmp" 2>/dev/null; then rm -f "$tmp"; return 1; fi
  if ! chmod 0755 "$tmp" 2>/dev/null; then rm -f "$tmp"; return 1; fi
  if ! mv -f "$tmp" "$dest" 2>/dev/null; then rm -f "$tmp"; return 1; fi
  return 0
}

# 清理旧版 agent 工具残留：仅移除可确认属于本项目的旧工具（版本输出匹配旧名称），
# 不删除未知文件、目录或符号链接，也不提供旧命令别名。
cleanup_legacy_cli_tools() {
  local dir="$1" name target ver removed=0
  for name in feedstock-connector-download feedstock-connector-ingest; do
    target="$dir/$name"
    [ -f "$target" ] || continue
    [ -L "$target" ] && continue
    [ -x "$target" ] || continue
    ver="$("$target" --version 2>/dev/null | head -n1 | tr -d '\r' || true)"
    case "$ver" in
      "$name "*) rm -f -- "$target" 2>/dev/null && removed=1 ;;
    esac
  done
  if [ "$removed" -eq 1 ]; then ok "已清理旧版 agent 工具残留"; fi
}

install_global_cli() {
  local target="$CLI_DIR/feedstock-connector" agent_target="$CLI_DIR/feedstock-connector-agent"
  mkdir -p "$CLI_DIR" 2>/dev/null || die "无法创建 CLI 目录: $CLI_DIR" "请检查目录权限后重试。"
  cli_target_state "$target" main feedstock-connector
  local was_managed="$CLI_STATE"
  install_binary_atomic "$SOURCE_ROOT/feedstock-connector" "$target" || die "安装全局 CLI 失败: $target" "请检查 CLI 目录权限与磁盘空间后重试。"
  install_binary_atomic "$SOURCE_ROOT/feedstock-connector-agent" "$agent_target" || die "安装 agent CLI 失败: $agent_target" "请检查 CLI 目录权限与磁盘空间后重试。"
  cleanup_legacy_cli_tools "$CLI_DIR"
  CLI_PATH="$target"
  if [ "$(env_file_get "$STATE_FILE" GLOBAL_CLI_PATH)" != "$target" ]; then
    env_file_set "$STATE_FILE" GLOBAL_CLI_PATH "$target" || die "全局 CLI 已安装到 $target，但更新 install.env 失败: $STATE_FILE" "请检查安装目录权限后重试。"
  fi
  if ! write_pointer "$TARGET"; then
    die "全局 CLI 已安装到 $target，但更新当前实例指针失败: ${CLI_POINTER_ERROR:-未知原因}" "请检查 ${XDG_CONFIG_HOME:-${HOME:-}/.config} 权限后重试安装。"
  fi
  if [ "$was_managed" = "managed" ]; then
    ok "全局 CLI 已更新: $target"
  else
    ok "全局 CLI 已安装: $target"
  fi
  ok "全局 CLI 配套 agent CLI 已安装: $agent_target"
  ok "当前实例指针: $POINTER_PATH"
  cli_path_hint "$CLI_DIR" || true
}

# ---------------------------------------------------------------------------
# 进程/容器停止与旧残留清理
# ---------------------------------------------------------------------------
stop_from_pidfile() { # pid-file config-path
  local pid_file="$1" config_path="$2" pid="" i
  [ -f "$pid_file" ] && [ ! -L "$pid_file" ] || return 0
  pid="$(head -n1 "$pid_file" 2>/dev/null | tr -d '[:space:]' || true)"
  if [ -n "$pid" ] && [ "$pid" -gt 1 ] 2>/dev/null && kill -0 "$pid" 2>/dev/null; then
    if [ -r "/proc/$pid/cmdline" ] && tr '\0' ' ' <"/proc/$pid/cmdline" 2>/dev/null | grep -qF -- "$config_path"; then
      if tr '\0' ' ' <"/proc/$pid/cmdline" 2>/dev/null | grep -qE 'feedstock-connector|server\.js'; then
        kill -TERM "$pid" 2>/dev/null || true
        for i in $(seq 1 40); do
          kill -0 "$pid" 2>/dev/null || break
          sleep 0.25
        done
        if kill -0 "$pid" 2>/dev/null; then
          kill -KILL "$pid" 2>/dev/null || true
          sleep 0.2
        fi
      fi
    fi
  fi
  rm -f "$pid_file" 2>/dev/null || true
}

stop_existing_service() {
  local config_path="$DATA_DIR/connector.json"
  [ "$HAD_EXISTING" -eq 1 ] || return 0
  # 1) 优先调用旧/当前控制入口 stop（兼容基线 Node 脚本与新 Go 控制入口）。
  if [ -x "$TARGET/connector.sh" ] && [ -f "$STATE_FILE" ]; then
    "$TARGET/connector.sh" stop >/dev/null 2>&1 || true
  fi
  if [ "$PACKAGE_KIND" = "container" ]; then
    # 2) 兜底：用旧 connector.env 与旧 Compose 文件执行 compose down（若控制入口不可用/旧布局）。
    if [ -f "$CONNECTOR_ENV" ] && [ -f "$TARGET/app/docker/connector-compose.yaml" ]; then
      local old_project
      old_project="$(env_file_get "$CONNECTOR_ENV" COMPOSE_PROJECT_NAME)"
      [ -n "$old_project" ] || old_project="${EX_PROJECT:-$DEFAULT_PROJECT}"
      (
        env -u COMPOSE_PROJECT_NAME -u COMPOSE_FILE -u COMPOSE_PROFILES -u COMPOSE_ENV_FILES \
          -u CONNECTOR_IMAGE -u CONNECTOR_PORT -u CONNECTOR_DATA_DIR -u CONNECTOR_UID -u HOST_GID \
          docker compose -p "$old_project" --env-file "$CONNECTOR_ENV" -f "$TARGET/app/docker/connector-compose.yaml" down --remove-orphans >/dev/null 2>&1 || true
      )
    fi
  else
    # 2) 用包内新 Go 二进制按控制入口模式停止旧 Go/基线 Node 进程（按 pid + 命令行归属核对）。
    if [ -x "$SOURCE_ROOT/feedstock-connector" ]; then
      FEEDSTOCK_CONNECTOR_CONTROL_ENTRY=1 FEEDSTOCK_CONNECTOR_INSTALL_DIR="$TARGET" "$SOURCE_ROOT/feedstock-connector" stop >/dev/null 2>&1 || true
    fi
    # 3) 最后兜底：仅当 pid 文件进程命令行属于本安装时 TERM/KILL。
    stop_from_pidfile "$TARGET/.run/connector.pid" "$config_path"
  fi
}

cleanup_legacy_dirs() {
  local legacy
  for legacy in "$TARGET/skills" "$TARGET/data/skills" "$TARGET/data/.download-tmp" \
    "$TARGET/connector-ca-trust.sh" "$TARGET/connector-control.sh" "$TARGET/connector-cli.sh" "$TARGET/connector-cli-install.sh"; do
    if [ -e "$legacy" ] || [ -L "$legacy" ]; then
      rm -rf -- "$legacy" 2>/dev/null || die "无法移除旧版本遗留文件: $legacy" "请检查目录权限后重试。"
    fi
  done
  for legacy in "$TARGET"/.skills.new.* "$TARGET"/.skills.old.* "$TARGET"/data/.skills.new.* "$TARGET"/data/.skills.old.* \
    "$TARGET"/.app.new.* "$TARGET"/.app.old.* "$TARGET"/.tmp-install.* "$TARGET"/.image-load.log.*; do
    [ -e "$legacy" ] || [ -L "$legacy" ] || continue
    rm -rf -- "$legacy" 2>/dev/null || true
  done
}

# ---------------------------------------------------------------------------
# 发布物 staging、安装状态与摘要
# ---------------------------------------------------------------------------
cleanup_stage() {
  if [ -n "${STAGE_APP:-}" ] && { [ -e "$STAGE_APP" ] || [ -L "$STAGE_APP" ]; }; then
    rm -rf -- "$STAGE_APP" 2>/dev/null || true
  fi
}

stage_app() {
  local src="$SOURCE_ROOT" stage="${STAGE_APP:-$TARGET/.app.new.$$}" d
  STAGE_APP="$stage"
  rm -rf -- "$stage" 2>/dev/null || true
  mkdir -p "$stage/bin" || die "无法创建临时 app 目录: $stage" "请检查安装目录权限与磁盘空间后重试。"
  for d in feedstock-connector feedstock-connector-agent; do
    cp -f "$src/$d" "$stage/bin/$d" || die "复制运行时失败: $d" "请检查磁盘空间与目录权限后重试。"
    chmod 0755 "$stage/bin/$d" || die "设置运行时权限失败: $d" "请检查磁盘空间与目录权限后重试。"
  done
  if [ "$PACKAGE_KIND" = "container" ]; then
    mkdir -p "$stage/docker" || die "无法创建临时 app/docker 目录" "请检查安装目录权限与磁盘空间后重试。"
    cp -f "$src/docker/connector-compose.yaml" "$stage/docker/connector-compose.yaml" || die "复制 Compose 文件失败" "请检查磁盘空间与目录权限后重试。"
  fi
}

swap_app() {
  local old_app="$TARGET/.app.old.$$" had_old=0
  rm -rf -- "$old_app" 2>/dev/null || true
  if [ -e "$TARGET/app" ] || [ -L "$TARGET/app" ]; then
    [ -L "$TARGET/app" ] && usage_error "安装目录中的 app 是符号链接，拒绝覆盖: $TARGET/app" "请改用新的安装目录重新安装。"
    mv "$TARGET/app" "$old_app" || die "无法备份现有 app/ 目录" "请检查安装目录权限后重试。"
    had_old=1
  fi
  if ! mv "$STAGE_APP" "$TARGET/app"; then
    if [ "$had_old" -eq 1 ]; then mv "$old_app" "$TARGET/app" 2>/dev/null || true; fi
    die "无法启用新的 app/ 目录" "请检查安装目录权限与磁盘空间后重试。"
  fi
  STAGE_APP=""
  if [ "$had_old" -eq 1 ]; then rm -rf -- "$old_app" || warn "未能清理旧 app 备份目录: $old_app"; fi
}

write_connector_script() {
  local tmp="$TARGET/connector.sh.tmp.$$"
  cp -f "$SOURCE_ROOT/connector.sh" "$tmp" || die "复制实例控制入口失败: $tmp" "请检查安装目录权限后重试。"
  chmod 0755 "$tmp" || { rm -f "$tmp"; die "设置实例控制入口权限失败: $tmp" "请检查安装目录权限后重试。"; }
  mv -f "$tmp" "$TARGET/connector.sh" || { rm -f "$tmp"; die "写入实例控制入口失败: $TARGET/connector.sh" "请检查安装目录权限后重试。"; }
}

write_standalone_state() {
  local now installed_at tmp="$STATE_FILE.tmp.$$"
  now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  installed_at="${EX_INSTALLED_AT:-$now}"
  {
    printf '# feedstock 连接器安装状态（非秘密；由 install-connector.sh 生成/更新）。\n'
    printf 'INSTALL_FORMAT=1\n'
    printf 'INSTALL_KIND=standalone\n'
    printf 'INSTALL_DIR=%s\n' "$(env_quote "$TARGET")"
    printf 'APP_DIR=%s\n' "$(env_quote "$APP_DIR")"
    printf 'DATA_DIR=%s\n' "$(env_quote "$DATA_DIR")"
    printf 'CONNECTOR_DATA_DIR=%s\n' "$(env_quote "$DATA_DIR")"
    printf 'CONNECTOR_PORT=%s\n' "$(env_quote "$EFFECTIVE_PORT")"
    printf 'MCP_PORT=%s\n' "$(env_quote "$EFFECTIVE_MCP_PORT")"
    printf 'SOURCE_VERSION=%s\n' "$(env_quote "$SOURCE_VERSION")"
    printf 'SOURCE_APP_VERSION=%s\n' "$(env_quote "$SOURCE_APP_VERSION")"
    printf 'SOURCE_COMMIT=%s\n' "$(env_quote "$SOURCE_COMMIT")"
    printf 'INSTALLED_AT=%s\n' "$(env_quote "$installed_at")"
    printf 'UPDATED_AT=%s\n' "$(env_quote "$now")"
    if [ -n "$EX_CLI_PATH" ]; then
      printf 'GLOBAL_CLI_PATH=%s\n' "$(env_quote "$EX_CLI_PATH")"
    fi
  } >"$tmp" || { rm -f "$tmp"; die "写入安装状态失败: $tmp" "请检查安装目录权限与磁盘空间后重试。"; }
  chmod 0644 "$tmp" || { rm -f "$tmp"; die "设置安装状态权限失败: $tmp" "请检查安装目录权限后重试。"; }
  mv -f "$tmp" "$STATE_FILE" || { rm -f "$tmp"; die "保存安装状态失败: $STATE_FILE" "请检查安装目录权限后重试。"; }
}

write_container_env() {
  {
    printf '# feedstock 连接器运行期环境变量（非秘密；由 install-connector.sh 生成/更新）。\n'
    printf 'COMPOSE_PROJECT_NAME=%s\n' "$(env_quote "$EFFECTIVE_PROJECT")"
    printf 'CONNECTOR_IMAGE=%s\n' "$(env_quote "$CONNECTOR_IMAGE")"
    printf 'CONNECTOR_PORT=%s\n' "$(env_quote "$EFFECTIVE_PORT")"
    printf 'CONNECTOR_DATA_DIR=%s\n' "$(env_quote "$DATA_DIR")"
    printf 'CONNECTOR_UID=%s\n' "$(env_quote "$CONNECTOR_UID")"
    printf 'HOST_GID=%s\n' "$(env_quote "$HOST_GID")"
  } >"$CONNECTOR_ENV.tmp.$$" || die "写入 connector.env 失败: $CONNECTOR_ENV" "请检查安装目录权限与磁盘空间后重试。"
  chmod 0600 "$CONNECTOR_ENV.tmp.$$" || { rm -f "$CONNECTOR_ENV.tmp.$$"; die "设置 connector.env 权限失败" "请检查安装目录权限后重试。"; }
  mv -f "$CONNECTOR_ENV.tmp.$$" "$CONNECTOR_ENV" || { rm -f "$CONNECTOR_ENV.tmp.$$"; die "保存 connector.env 失败: $CONNECTOR_ENV" "请检查安装目录权限后重试。"; }
}

write_container_state() {
  local now installed_at tmp="$STATE_FILE.tmp.$$"
  now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  installed_at="${EX_INSTALLED_AT:-$now}"
  {
    printf '# feedstock 连接器安装状态（非秘密；由 install-connector.sh 生成/更新）。\n'
    printf 'INSTALL_FORMAT=1\n'
    printf 'INSTALL_KIND=container\n'
    printf 'INSTALL_DIR=%s\n' "$(env_quote "$TARGET")"
    printf 'PROJECT_NAME=%s\n' "$(env_quote "$EFFECTIVE_PROJECT")"
    printf 'CONNECTOR_PORT=%s\n' "$(env_quote "$EFFECTIVE_PORT")"
    printf 'MCP_PORT=%s\n' "$(env_quote "$EFFECTIVE_MCP_PORT")"
    printf 'CONNECTOR_DATA_DIR=%s\n' "$(env_quote "$DATA_DIR")"
    printf 'HOST_UID=%s\n' "$(env_quote "$HOST_UID")"
    printf 'HOST_GID=%s\n' "$(env_quote "$HOST_GID")"
    printf 'CONNECTOR_UID=%s\n' "$(env_quote "$CONNECTOR_UID")"
    printf 'CONNECTOR_IMAGE=%s\n' "$(env_quote "$CONNECTOR_IMAGE")"
    printf 'SOURCE_VERSION=%s\n' "$(env_quote "$SOURCE_VERSION")"
    printf 'SOURCE_APP_VERSION=%s\n' "$(env_quote "$SOURCE_APP_VERSION")"
    printf 'SOURCE_COMMIT=%s\n' "$(env_quote "$SOURCE_COMMIT")"
    printf 'INSTALLED_AT=%s\n' "$(env_quote "$installed_at")"
    printf 'UPDATED_AT=%s\n' "$(env_quote "$now")"
    if [ -n "$EX_CLI_PATH" ]; then
      printf 'GLOBAL_CLI_PATH=%s\n' "$(env_quote "$EX_CLI_PATH")"
    fi
  } >"$tmp" || { rm -f "$tmp"; die "写入安装状态失败: $tmp" "请检查安装目录权限与磁盘空间后重试。"; }
  chmod 0644 "$tmp" || { rm -f "$tmp"; die "设置安装状态权限失败: $tmp" "请检查安装目录权限后重试。"; }
  mv -f "$tmp" "$STATE_FILE" || { rm -f "$tmp"; die "保存安装状态失败: $STATE_FILE" "请检查安装目录权限后重试。"; }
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
    mkdir -p "$DOCKER_CONFIG" 2>/dev/null || die "无法创建可写的 Docker 配置目录: $DOCKER_CONFIG" "请检查安装目录权限后重试。"
  fi
}

container_prepare() {
  local c
  for c in docker sha256sum tar awk sed grep id stat; do
    command -v "$c" >/dev/null 2>&1 || die "缺少依赖命令: $c" "容器离线包安装需要 Docker 与常用系统命令（coreutils、tar、awk、sed、grep）。"
  done
  docker compose version >/dev/null 2>&1 || die "缺少 Docker Compose 插件（docker compose）" "请安装 Docker Compose 插件后重试。"
  ensure_docker_config
  docker info >/dev/null 2>&1 || die "无法连接 Docker daemon；请确认 Docker 已启动且当前用户可访问" "启动 Docker 并确认当前用户在 docker 组后重试。"

  HOST_UID="$(id -u)"
  HOST_GID="$(id -g)"
  if [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EX_HOST_UID" ] && [ -n "$EX_HOST_GID" ] && [ -n "$EX_CONNECTOR_UID" ]; then
    HOST_UID="$EX_HOST_UID"; HOST_GID="$EX_HOST_GID"; CONNECTOR_UID="$EX_CONNECTOR_UID"
  else
    if [ "$HOST_UID" -eq 0 ]; then CONNECTOR_UID=10001; else CONNECTOR_UID="$HOST_UID"; fi
  fi
  CONNECTOR_IMAGE="${EFFECTIVE_PROJECT}-connector:${SOURCE_VERSION}"

  if [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EX_VERSION" ] && [ "$EX_VERSION" = "$SOURCE_VERSION" ] \
    && docker image inspect "$CONNECTOR_IMAGE" >/dev/null 2>&1 \
    && [ "$(docker image inspect -f '{{.Architecture}}' "$CONNECTOR_IMAGE" 2>/dev/null || true)" = "$HOST_ARCH" ]; then
    ok "复用已加载的连接器镜像: $CONNECTOR_IMAGE"
  else
    log "加载连接器离线镜像: $SOURCE_ROOT/$OFFLINE_IMAGE_FILE ..."
    if ! docker load -i "$SOURCE_ROOT/$OFFLINE_IMAGE_FILE" >"$TARGET/.image-load.log.$$" 2>&1; then
      tail -n 20 "$TARGET/.image-load.log.$$" >&2 || true
      rm -f "$TARGET/.image-load.log.$$"
      die "加载离线镜像失败: $SOURCE_ROOT/$OFFLINE_IMAGE_FILE" "请确认 Docker 可用与磁盘空间充足后重试。"
    fi
    rm -f "$TARGET/.image-load.log.$$"
    docker image inspect "$OFFLINE_IMAGE_NAME" >/dev/null 2>&1 || die "离线镜像加载后未找到清单中的镜像: $OFFLINE_IMAGE_NAME" "请重新获取完整发布包。"
    docker tag "$OFFLINE_IMAGE_NAME" "$CONNECTOR_IMAGE" || die "无法标记连接器镜像: $OFFLINE_IMAGE_NAME -> $CONNECTOR_IMAGE" "请检查 Docker 权限后重试。"
    local img_arch
    img_arch="$(docker image inspect -f '{{.Architecture}}' "$CONNECTOR_IMAGE" 2>/dev/null || true)"
    [ "$img_arch" = "$HOST_ARCH" ] || die "镜像 $CONNECTOR_IMAGE 架构为 ${img_arch:-未知}，与主机 ${HOST_ARCH} 不一致" "请使用与主机架构匹配的发布包。"
    ok "连接器镜像: $CONNECTOR_IMAGE"
  fi
}

# ---------------------------------------------------------------------------
# setup、宿主系统信任、启动与摘要
# ---------------------------------------------------------------------------
run_standalone_setup() {
  local -a args=(setup --install-dir "$DATA_DIR" --listen-port "$EFFECTIVE_PORT" --mcp-port "$EFFECTIVE_MCP_PORT" --no-install-system-ca)
  if [ "$NON_INTERACTIVE" -eq 1 ] && ! setup_arg_present '--non-interactive'; then
    args+=(--non-interactive)
  fi
  args+=(${SETUP_ARGS[@]+"${SETUP_ARGS[@]}"})
  local bin="$TARGET/app/bin/feedstock-connector"
  [ -x "$bin" ] || die "缺少连接器程序: $bin" "请重新解压完整发布包后重试。"
  FEEDSTOCK_CONNECTOR_BOOTSTRAP=1 "$bin" "${args[@]}"
}

# 容器一次性 setup 只挂载 <data>:/data；把宿主侧的输入文件安全暂存到 <data>/.setup-tmp/
# 并改写为 /data/... 视图（setup 结束后清理），避免要求宿主路径在容器内可见。
SETUP_STAGE_DIR=""
SETUP_STAGE_SEQ=0

map_container_setup_input() { # host-or-/data path -> container /data path
  local src="$1" host_src="" data_real base dest name
  case "$src" in
    /data|/data/*) printf '%s' "$src"; return 0 ;;
  esac
  case "$src" in
    /*) host_src="$src" ;;
    *) host_src="$PWD/$src" ;;
  esac
  data_real="$(cd "$DATA_DIR" 2>/dev/null && pwd -P || printf '%s' "$DATA_DIR")"
  case "$host_src" in
    "$DATA_DIR"/*) printf '/data/%s' "${host_src#"$DATA_DIR"/}"; return 0 ;;
    "$data_real"/*) printf '/data/%s' "${host_src#"$data_real"/}"; return 0 ;;
  esac
  [ -f "$host_src" ] && [ -r "$host_src" ] || return 1
  mkdir -p "$SETUP_STAGE_DIR" 2>/dev/null || return 1
  chmod 0750 "$SETUP_STAGE_DIR" 2>/dev/null || true
  SETUP_STAGE_SEQ=$((SETUP_STAGE_SEQ + 1))
  base="$(basename "$host_src")"
  name="input-${SETUP_STAGE_SEQ}-${base}"
  dest="$SETUP_STAGE_DIR/$name"
  cp -f "$host_src" "$dest" 2>/dev/null || return 1
  chmod 0640 "$dest" 2>/dev/null || true
  printf '/data/.setup-tmp/%s' "$name"
}

run_container_setup() {
  local -a args=(setup --install-dir /data --listen-port "$EFFECTIVE_PORT" --mcp-port "$EFFECTIVE_MCP_PORT" --no-install-system-ca)
  local -a forwarded=()
  local i=0 arg flag val mapped host_pat_output="" input_flags
  if [ "$NON_INTERACTIVE" -eq 1 ] && ! setup_arg_present '--non-interactive'; then
    args+=(--non-interactive)
  fi
  SETUP_STAGE_DIR="$DATA_DIR/.setup-tmp"
  SETUP_STAGE_SEQ=0
  input_flags="--password-file --new-password-file --pat-file --ca-file --connector-credential-file --tls-cert-file --tls-key-file"
  while [ "$i" -lt "${#SETUP_ARGS[@]}" ]; do
    arg="${SETUP_ARGS[$i]}"
    flag="$arg"; val=""
    case "$arg" in
      *=*) flag="${arg%%=*}"; val="${arg#*=}" ;;
    esac
    case " $input_flags " in
      *" $flag "*)
        if [ "$flag" = "$arg" ]; then
          if [ $((i + 1)) -ge "${#SETUP_ARGS[@]}" ]; then
            usage_error "setup 参数 $flag 需要一个文件路径" "请检查 setup 参数后重试。"
          fi
          val="${SETUP_ARGS[$((i + 1))]}"
          i=$((i + 1))
        fi
        mapped="$(map_container_setup_input "$val")" || die "无法读取 setup 参数 $flag 指定的文件（容器内只能读取数据目录或已暂存文件）" "请确认文件存在且可读；或把文件放到数据目录内并以 /data/... 传入。"
        if [ "$flag" = "$arg" ]; then forwarded+=("$flag" "$mapped"); else forwarded+=("$flag=$mapped"); fi
        ;;
      --pat-output-file)
        if [ "$flag" = "$arg" ]; then
          if [ $((i + 1)) -ge "${#SETUP_ARGS[@]}" ]; then
            usage_error "setup 参数 --pat-output-file 需要一个文件路径" "请检查 setup 参数后重试。"
          fi
          val="${SETUP_ARGS[$((i + 1))]}"
          i=$((i + 1))
        fi
        case "$val" in
          /data|/data/*) forwarded+=("$flag" "$val") ;;
          *)
            case "$val" in
              /*) host_pat_output="$val" ;;
              *) host_pat_output="$PWD/$val" ;;
            esac
            forwarded+=("$flag" "/data/.setup-tmp/pat-output")
            ;;
        esac
        ;;
      *)
        forwarded+=("$arg")
        ;;
    esac
    i=$((i + 1))
  done
  if [ "${#forwarded[@]}" -gt 0 ]; then args+=("${forwarded[@]}"); fi
  local -a docker_args=(run --rm --pull=never --network host -e FEEDSTOCK_CONNECTOR_BOOTSTRAP=1 --user "$CONNECTOR_UID:$HOST_GID" -v "$DATA_DIR:/data")
  if [ "$NON_INTERACTIVE" -eq 0 ]; then
    if [ ! -t 0 ] || [ ! -t 1 ]; then
      usage_error "交互式 setup 需要 TTY；自动化请加 --non-interactive，并通过 -- 传 setup 参数（如 --ca-fingerprint、--username、--password-file）" "示例：bash install-connector.sh --non-interactive --install-dir \"$TARGET\" -- --ca-fingerprint <SHA256> --username <用户> --password-file <文件>"
    fi
    docker_args+=(-it)
  elif setup_arg_present '--password-stdin'; then
    docker_args+=(-i)
  fi
  local rc=0
  set +e
  docker "${docker_args[@]}" "$CONNECTOR_IMAGE" "${args[@]}"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ] && [ -n "$host_pat_output" ]; then
    local staged="$SETUP_STAGE_DIR/pat-output"
    if [ -f "$staged" ]; then
      mkdir -p "$(dirname "$host_pat_output")" 2>/dev/null || { rm -rf "$SETUP_STAGE_DIR" 2>/dev/null || true; die "无法创建 --pat-output-file 的父目录" "请检查目标路径权限后重试。"; }
      local tmpout
      tmpout="$(umask 077; mktemp "$(dirname "$host_pat_output")/.feedstock-pat.XXXXXX" 2>/dev/null)" || { rm -rf "$SETUP_STAGE_DIR" 2>/dev/null || true; die "无法写入 --pat-output-file 目标路径" "请检查目标目录权限后重试。"; }
      if ! cp -f "$staged" "$tmpout" 2>/dev/null || ! chmod 0600 "$tmpout" 2>/dev/null || ! mv -f "$tmpout" "$host_pat_output" 2>/dev/null; then
        rm -f "$tmpout" 2>/dev/null || true
        rm -rf "$SETUP_STAGE_DIR" 2>/dev/null || true
        die "无法写入 --pat-output-file 目标路径" "请检查目标目录权限后重试。"
      fi
    fi
  fi
  rm -rf "$SETUP_STAGE_DIR" 2>/dev/null || true
  return "$rc"
}

run_host_trust() {
  local ca_file="$DATA_DIR/secrets/ca.crt" state="" store="" summary=""
  if [ "$EFFECTIVE_TRUST_MODE" = "no" ]; then
    env_file_set "$STATE_FILE" CA_TRUST_STATE skipped || true
    CA_TRUST_SUMMARY="已跳过系统信任检查与安装（未检查/未安装）"
    return 0
  fi
  if [ ! -f "$ca_file" ]; then
    env_file_set "$STATE_FILE" CA_TRUST_STATE missing || true
    CA_TRUST_SUMMARY="跳过系统信任检查：未找到本地 CA 文件（系统信任模式或 CA 文件缺失）；未检查/未安装"
    return 0
  fi
  local -a targs=(--home "$TARGET" ca trust)
  if [ "$EFFECTIVE_TRUST_MODE" = "yes" ] || [ "$NON_INTERACTIVE" -eq 1 ]; then
    targs+=(--yes)
  fi
  local bin="$TARGET/app/bin/feedstock-connector"
  [ -x "$bin" ] || { CA_TRUST_SUMMARY="未安装（缺少连接器程序，无法处理宿主系统信任）"; return 0; }
  set +e
  "$bin" "${targs[@]}"
  set -e
  state="$(env_file_get "$STATE_FILE" CA_TRUST_STATE)"
  store="$(env_file_get "$STATE_FILE" CA_TRUST_STORE)"
  case "$state" in
    trusted) summary="已受系统信任${store:+（$store）}" ;;
    installed) summary="已安装到系统受信任根证书存储${store:+（$store）}" ;;
    skipped) summary="已跳过系统信任检查与安装（未检查/未安装）" ;;
    declined) summary="未安装（已取消）" ;;
    missing) summary="未检查（无本地 CA 文件）" ;;
    *) summary="未安装（可按上方提示与手工命令处理）" ;;
  esac
  CA_TRUST_SUMMARY="$summary"
}

start_service() {
  local timeout="$1"
  if ! "$TARGET/connector.sh" start --timeout "$timeout"; then
    printf '错误：连接器已安装但未能启动。\n' >&2
    printf '下一步：查看日志：%s logs --lines 100（日志目录 %s/logs/）；修复后运行 feedstock-connector start。\n' "$TARGET/connector.sh" "$TARGET" >&2
    exit 1
  fi
}

write_container_install_info() {
  local now="$1"
  cat >"$TARGET/install-info.txt" <<EOF
feedstock 连接器部署信息（非秘密；由 install-connector.sh 生成）
===============================================================
安装目录:       $TARGET
安装类型:       container
版本:           $SOURCE_VERSION（应用版本 $SOURCE_APP_VERSION，commit $SOURCE_COMMIT）
Compose:        project=$EFFECTIVE_PROJECT port=$EFFECTIVE_PORT（host 网络）
MCP 地址:       http://127.0.0.1:$EFFECTIVE_MCP_PORT/mcp（HTTP 回环，仅 127.0.0.1；无需 CA）
系统信任:       $CA_TRUST_SUMMARY
镜像:           $CONNECTOR_IMAGE
数据目录:       $DATA_DIR（挂载到容器 /data；升级保留）
配置:           $DATA_DIR/connector.json（容器内 /data/connector.json）
实例控制入口:   $TARGET/connector.sh（status|info|start|stop|restart|logs|setup|mcp|ca|uninstall|help）
全局 CLI:       $CLI_PATH
当前实例指针:   $POINTER_PATH
常用命令:       feedstock-connector status | start | stop | restart | logs
agent CLI:      feedstock-connector-agent --work-root $DATA_DIR guide | validate | ingest --request <文件> | download --project-id <uuid> --file-id <uuid> --out <文件>
升级:           解压新发布包后对原安装目录重跑 install-connector.sh；data/ 与连接器身份保留。
卸载:           $TARGET/connector.sh uninstall [--purge-data] [--yes]（默认保留 data/；不删除卷与已加载镜像）
注意:           首次安装/重新配置使用 setup；不打印 PAT、连接器凭据或私钥。
生成时间:       $now
EOF
  chmod 0644 "$TARGET/install-info.txt" || true
}

print_summary() {
  local label="$1" kept_note="$2"
  printf '\nfeedstock 连接器%s：\n' "$label" >&2
  printf '  安装目录   %s\n' "$TARGET" >&2
  printf '  数据目录   %s%s\n' "$DATA_DIR" "$kept_note" >&2
  printf '  版本       %s\n' "$SOURCE_VERSION" >&2
  printf '  应用版本   %s\n' "$SOURCE_APP_VERSION" >&2
  printf '  Commit     %s\n' "$SOURCE_COMMIT" >&2
  if [ "$PACKAGE_KIND" = "container" ]; then
    printf '  Compose    project=%s port=%s（host 网络）\n' "$EFFECTIVE_PROJECT" "$EFFECTIVE_PORT" >&2
    printf '  镜像       %s\n' "$CONNECTOR_IMAGE" >&2
  else
    printf '  监听端口   %s\n' "$EFFECTIVE_PORT" >&2
  fi
  printf '  MCP 地址   http://127.0.0.1:%s/mcp（HTTP 回环，仅 127.0.0.1；无需 CA）\n' "$EFFECTIVE_MCP_PORT" >&2
  printf '  系统信任   %s\n' "$CA_TRUST_SUMMARY" >&2
  printf '  全局 CLI   %s\n' "$CLI_PATH" >&2
  printf '  agent CLI  %s/feedstock-connector-agent\n' "$CLI_DIR" >&2
  printf '  实例指针   %s\n' "$POINTER_PATH" >&2
  printf '  控制入口   %s/connector.sh\n' "$TARGET" >&2
  printf '下一步：\n' >&2
  printf '  feedstock-connector status\n' >&2
  printf '  feedstock-connector logs --lines 100\n' >&2
  printf '  feedstock-connector-agent --work-root %s guide\n' "$DATA_DIR" >&2
  printf '  卸载（默认保留 data/）：feedstock-connector uninstall\n' >&2
}

# ---------------------------------------------------------------------------
# 主流程
# ---------------------------------------------------------------------------
main() {
  HOST_ARCH="$(host_arch)"
  # 先计算宿主 uid/gid：容器安装的 data/ 属主与权限分支在 container_prepare 之前就要用到。
  HOST_UID="$(id -u)"
  HOST_GID="$(id -g)"
  parse_args "$@"
  validate_setup_args
  resolve_effective_trust_mode
  detect_package_kind
  verify_package
  if [ "$PACKAGE_KIND" != "container" ] && [ "$SET_PROJECT" -eq 1 ]; then
    usage_error "--project-name 仅适用于容器离线包" "独立包没有 Compose 项目名；请去掉该选项。"
  fi

  resolve_install_dir "$INSTALL_DIR_RAW"
  load_existing_state

  if [ "$NON_INTERACTIVE" -eq 0 ] && { [ ! -t 0 ] || [ ! -t 1 ]; }; then
    usage_error "交互模式需要终端（stdin/stdout 不是 TTY）；自动化请加 --non-interactive" \
      "示例：bash install-connector.sh --non-interactive --install-dir <目录> --port $DEFAULT_PORT -- --center-url <URL> --ca-fingerprint <SHA256> --pat-file <PAT 文件>"
  fi

  refresh_existing_cli_dir
  compute_effective_port
  interactive_dir_prompt
  refresh_existing_cli_dir
  compute_effective_port
  compute_effective_mcp_port
  resolve_effective_project
  interactive_ports_prompt
  interactive_confirm

  local port_changed=0 mcp_changed=0
  if [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EX_PORT" ] && [ "$EFFECTIVE_PORT" != "$EX_PORT" ]; then port_changed=1; fi
  if [ "$HAD_EXISTING" -eq 1 ] && [ "$port_changed" -eq 1 ] && [ "$RECONFIGURE" -eq 0 ]; then
    usage_error "变更监听端口需要同时重新运行 setup：请追加 --reconfigure" \
      "示例：bash install-connector.sh --reconfigure --port $EFFECTIVE_PORT --install-dir \"$TARGET\"（data/ 会保留）"
  fi
  if [ "$HAD_EXISTING" -eq 1 ] && [ -n "$EXISTING_MCP_PORT" ] && [ "$EFFECTIVE_MCP_PORT" != "$EXISTING_MCP_PORT" ]; then mcp_changed=1; fi
  if [ "$HAD_EXISTING" -eq 1 ] && [ "$mcp_changed" -eq 1 ] && [ "$RECONFIGURE" -eq 0 ]; then
    usage_error "变更 MCP 端口需要同时重新运行 setup：请追加 --reconfigure" \
      "示例：bash install-connector.sh --reconfigure --mcp-port $EFFECTIVE_MCP_PORT --install-dir \"$TARGET\"（data/ 会保留）"
  fi
  preflight_listen_ports

  NEED_SETUP=0
  if [ "$HAD_EXISTING" -eq 0 ] || [ "$RECONFIGURE" -eq 1 ]; then
    NEED_SETUP=1
  elif [ ! -f "$DATA_DIR/connector.json" ]; then
    warn "已有安装缺少 $DATA_DIR/connector.json；将重新运行 setup"
    NEED_SETUP=1
  elif [ "$PACKAGE_KIND" = "standalone" ] && [ -z "$EX_PORT" ]; then
    warn "已有安装缺少 CONNECTOR_PORT；将重新运行 setup"
    NEED_SETUP=1
  fi

  preflight_cli

  [ -L "$TARGET/app" ] && usage_error "安装目录中的 app 是符号链接，拒绝覆盖: $TARGET/app" "请改用新的安装目录重新安装。"
  [ -L "$DATA_DIR" ] && usage_error "安装目录中的 data 是符号链接，拒绝使用: $DATA_DIR" "请改用新的安装目录重新安装。"
  if [ -e "$DATA_DIR" ] && [ ! -d "$DATA_DIR" ]; then
    die "数据路径已存在但不是目录: $DATA_DIR" "请清理该路径或改用新的安装目录。"
  fi

  mkdir -p "$TARGET" 2>/dev/null || die "无法创建安装目录: $TARGET" "请检查权限，或使用可写的 --install-dir。"
  mkdir -p "$DATA_DIR" 2>/dev/null || die "无法创建数据目录: $DATA_DIR" "请检查安装目录权限后重试。"
  if [ "$PACKAGE_KIND" = "container" ]; then
    if [ "$HOST_UID" -eq 0 ]; then
      chown 0:0 "$DATA_DIR" 2>/dev/null || true
      chmod 0770 "$DATA_DIR" || die "无法设置数据目录权限: $DATA_DIR" "请检查安装目录权限后重试。"
    else
      chmod 0700 "$DATA_DIR" || die "无法设置数据目录权限: $DATA_DIR" "请检查安装目录权限后重试。"
    fi
  else
    chmod 0700 "$DATA_DIR" 2>/dev/null || die "无法设置数据目录权限: $DATA_DIR" "请检查安装目录权限后重试。"
  fi
  [ -w "$DATA_DIR" ] || die "数据目录不可写: $DATA_DIR" "请检查目录权限后重试。"

  STAGE_APP="$TARGET/.app.new.$$"
  trap cleanup_stage EXIT

  if [ "$PACKAGE_KIND" = "container" ]; then
    container_prepare
  fi

  if [ "$HAD_EXISTING" -eq 1 ]; then
    log "停止现有连接器服务（数据目录保留）..."
    stop_existing_service
  fi

  log "准备连接器运行时（复制到 $APP_DIR）..."
  stage_app
  swap_app
  ok "运行时已启用：$APP_DIR"
  write_connector_script
  cleanup_legacy_dirs

  if [ "$PACKAGE_KIND" = "container" ]; then
    write_container_env
    write_container_state
  else
    write_standalone_state
  fi
  ok "安装文件已写入：$TARGET"

  if [ "$PACKAGE_KIND" = "container" ]; then
    log "安装全局 CLI feedstock-connector ..."
  else
    log "安装全局 CLI feedstock-connector ..."
  fi
  install_global_cli
  ok "全局 CLI 已就绪：$CLI_PATH"

  if [ "$NEED_SETUP" -eq 1 ]; then
    if [ "$NON_INTERACTIVE" -eq 0 ] && { [ ! -t 0 ] || [ ! -t 1 ]; }; then
      die "交互式 setup 需要 TTY；自动化请加 --non-interactive，并通过 -- 传 setup 参数" \
        "示例：bash install-connector.sh --non-interactive --install-dir \"$TARGET\" -- --ca-fingerprint <SHA256> --username <用户> --password-file <文件>"
    fi
    log "运行连接器 setup（数据目录 $DATA_DIR）..."
    local setup_rc=0
    set +e
    if [ "$PACKAGE_KIND" = "container" ]; then
      run_container_setup
    else
      run_standalone_setup
    fi
    setup_rc=$?
    set -e
    if [ "$setup_rc" -ne 0 ]; then
      printf '错误：连接器 setup 失败（退出码 %s）；安装文件已写入，但配置未完成，服务尚未启动。\n' "$setup_rc" >&2
      printf '下一步：按上面的提示修正后重新运行本安装器（缺少 data/connector.json 时会重新运行 setup）；或运行 %s setup。\n' "$TARGET/connector.sh" >&2
      exit "$setup_rc"
    fi
    ok "连接器配置完成"
    # setup 后回读 connector.json 校准端口（以防 setup 交互确认了不同端口）。
    if [ -f "$DATA_DIR/connector.json" ]; then
      local cfg_port cfg_mcp
      cfg_port="$(sed -n 's/.*"listen_port"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\).*/\1/p' "$DATA_DIR/connector.json" 2>/dev/null | head -n1)"
      cfg_mcp="$(sed -n 's/.*"mcp_listen_port"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\).*/\1/p' "$DATA_DIR/connector.json" 2>/dev/null | head -n1)"
      if validate_port "$cfg_port"; then EFFECTIVE_PORT="$cfg_port"; fi
      if validate_port "$cfg_mcp" && [ "$cfg_mcp" != "$EFFECTIVE_PORT" ]; then EFFECTIVE_MCP_PORT="$cfg_mcp"; fi
    fi
  else
    log "复用已有配置（$DATA_DIR/connector.json），跳过 setup"
  fi

  log "处理宿主侧部署 CA 系统信任（模式: $EFFECTIVE_TRUST_MODE）..."
  run_host_trust
  ok "系统信任: $CA_TRUST_SUMMARY"

  log "启动连接器服务..."
  if [ "$PACKAGE_KIND" = "container" ]; then
    start_service 60
  else
    start_service 30
  fi
  ok "连接器服务已启动"

  local now
  now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  if [ "$PACKAGE_KIND" = "container" ]; then
    write_container_install_info "$now"
  fi

  if [ "$HAD_EXISTING" -eq 0 ]; then
    print_summary "安装完成" ""
  elif [ "$RECONFIGURE" -eq 1 ]; then
    print_summary "升级并重新配置完成" "（已保留）"
  else
    print_summary "升级完成" "（已保留）"
  fi
}

main "$@"

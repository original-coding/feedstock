package setup

import (
	"fmt"
	"strings"
)

type argError struct{ message string }

func (e *argError) Error() string { return e.message }

func argErrorf(format string, args ...any) error {
	return &argError{message: fmt.Sprintf(format, args...)}
}

type setupArgs struct {
	help           bool
	nonInteractive bool
	// installSystemCA is "auto" (default), "yes" (--install-system-ca) or "no" (--no-install-system-ca).
	installSystemCA string
	passwordStdin   bool

	installDir          string
	configPath          string
	secretsDir          string
	centerURL           string
	caSource            string
	caFile              string
	caFingerprint       string
	listenHost          string
	listenPort          *int
	mcpPort             *int
	publicFetchOrigin   string
	externalIP          string
	extraSANs           []string
	localAPIURL         string
	storageDir          string
	allowedOrigins      []string
	softwareVersion     string
	heartbeatIntervalMS *int

	connectorID             string
	connectorCredential     string
	connectorCredentialFile string

	pat             string
	patFile         string
	patName         string
	patOutputFile   string
	username        string
	passwordFile    string
	newPasswordFile string

	tlsCertFile string
	tlsKeyFile  string
}

func parseIntOption(value, flag string, min, max int) (int, error) {
	if value == "" {
		return 0, argErrorf("选项 %s 需要一个整数", flag)
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return 0, argErrorf("选项 %s 需要一个整数", flag)
		}
	}
	parsed := 0
	for i := 0; i < len(value); i++ {
		parsed = parsed*10 + int(value[i]-'0')
		if parsed > max {
			return 0, argErrorf("选项 %s 必须在 %d..%d 之间", flag, min, max)
		}
	}
	if parsed < min {
		return 0, argErrorf("选项 %s 必须在 %d..%d 之间", flag, min, max)
	}
	return parsed, nil
}

// parseSetupArgs parses options after `feedstock-connector setup`. It never echoes
// option values in errors.
func parseSetupArgs(argv []string) (*setupArgs, error) {
	args := &setupArgs{installSystemCA: "auto"}
	takeValue := func(flag, inline string, hasInline bool, index int) (string, int, error) {
		if hasInline {
			if inline == "" {
				return "", index, argErrorf("选项 %s 需要一个值", flag)
			}
			return inline, index, nil
		}
		if index+1 >= len(argv) || strings.HasPrefix(argv[index+1], "--") {
			return "", index, argErrorf("选项 %s 需要一个值", flag)
		}
		return argv[index+1], index + 1, nil
	}

	stringFlags := map[string]func(string){
		"--config":                    func(v string) { args.configPath = v },
		"--install-dir":               func(v string) { args.installDir = v },
		"--secrets-dir":               func(v string) { args.secretsDir = v },
		"--center-url":                func(v string) { args.centerURL = v },
		"--ca-file":                   func(v string) { args.caFile = v },
		"--ca-fingerprint":            func(v string) { args.caFingerprint = v },
		"--listen-host":               func(v string) { args.listenHost = v },
		"--external-ip":               func(v string) { args.externalIP = v },
		"--public-fetch-origin":       func(v string) { args.publicFetchOrigin = v },
		"--local-api-url":             func(v string) { args.localAPIURL = v },
		"--storage-dir":               func(v string) { args.storageDir = v },
		"--software-version":          func(v string) { args.softwareVersion = v },
		"--connector-id":              func(v string) { args.connectorID = v },
		"--connector-credential":      func(v string) { args.connectorCredential = v },
		"--connector-credential-file": func(v string) { args.connectorCredentialFile = v },
		"--pat":                       func(v string) { args.pat = v },
		"--pat-file":                  func(v string) { args.patFile = v },
		"--pat-name":                  func(v string) { args.patName = v },
		"--pat-output-file":           func(v string) { args.patOutputFile = v },
		"--username":                  func(v string) { args.username = v },
		"--password-file":             func(v string) { args.passwordFile = v },
		"--new-password-file":         func(v string) { args.newPasswordFile = v },
		"--tls-cert-file":             func(v string) { args.tlsCertFile = v },
		"--tls-key-file":              func(v string) { args.tlsKeyFile = v },
	}

	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		if arg == "--help" || arg == "-h" {
			args.help = true
			return args, nil
		}
		switch arg {
		case "--non-interactive":
			args.nonInteractive = true
			continue
		case "--install-system-ca":
			if args.installSystemCA == "no" {
				return nil, argErrorf("--install-system-ca 与 --no-install-system-ca 不能同时使用")
			}
			args.installSystemCA = "yes"
			continue
		case "--no-install-system-ca":
			if args.installSystemCA == "yes" {
				return nil, argErrorf("--install-system-ca 与 --no-install-system-ca 不能同时使用")
			}
			args.installSystemCA = "no"
			continue
		case "--password-stdin":
			args.passwordStdin = true
			continue
		}
		if !strings.HasPrefix(arg, "--") {
			return nil, argErrorf("setup 不接受位置参数")
		}
		flag := arg
		inline := ""
		hasInline := false
		if eq := strings.IndexByte(arg, '='); eq >= 0 {
			flag = arg[:eq]
			inline = arg[eq+1:]
			hasInline = true
		}
		if setter, ok := stringFlags[flag]; ok {
			value, next, err := takeValue(flag, inline, hasInline, index)
			if err != nil {
				return nil, err
			}
			index = next
			setter(value)
			continue
		}
		switch flag {
		case "--ca-source":
			value, next, err := takeValue(flag, inline, hasInline, index)
			if err != nil {
				return nil, err
			}
			index = next
			if value != "download" && value != "file" && value != "system" {
				return nil, argErrorf("选项 --ca-source 只能是 download、file 或 system")
			}
			args.caSource = value
		case "--listen-port":
			value, next, err := takeValue(flag, inline, hasInline, index)
			if err != nil {
				return nil, err
			}
			index = next
			port, err := parseIntOption(value, "--listen-port", 1, 65535)
			if err != nil {
				return nil, err
			}
			args.listenPort = &port
		case "--mcp-port":
			value, next, err := takeValue(flag, inline, hasInline, index)
			if err != nil {
				return nil, err
			}
			index = next
			port, err := parseIntOption(value, "--mcp-port", 1, 65535)
			if err != nil {
				return nil, err
			}
			args.mcpPort = &port
		case "--heartbeat-interval-ms":
			value, next, err := takeValue(flag, inline, hasInline, index)
			if err != nil {
				return nil, err
			}
			index = next
			ms, err := parseIntOption(value, "--heartbeat-interval-ms", 1, MaxHeartbeatIntervalMS)
			if err != nil {
				return nil, err
			}
			args.heartbeatIntervalMS = &ms
		case "--allowed-origins":
			value, next, err := takeValue(flag, inline, hasInline, index)
			if err != nil {
				return nil, err
			}
			index = next
			args.allowedOrigins = append(args.allowedOrigins, value)
		case "--extra-san":
			value, next, err := takeValue(flag, inline, hasInline, index)
			if err != nil {
				return nil, err
			}
			index = next
			args.extraSANs = append(args.extraSANs, value)
		default:
			return nil, argErrorf("未知选项: %s", flag)
		}
	}

	if args.passwordFile != "" && args.passwordStdin {
		return nil, argErrorf("--password-file 与 --password-stdin 不能同时使用")
	}
	if args.caSource == "download" && args.caFile != "" {
		return nil, argErrorf("--ca-source download 不能与 --ca-file 同时使用")
	}
	if args.caSource == "system" && args.caFile != "" {
		return nil, argErrorf("--ca-source system 不能与 --ca-file 同时使用")
	}
	return args, nil
}

const setupUsage = `feedstock-connector setup — 连接器终端配置

用法:
  feedstock-connector setup [选项]

交互式配置连接器并生成可启动的 connector.json 与配套秘密文件；不启动服务。
交互模式需要 TTY；使用 --non-interactive 或非 TTY 输入时按非交互模式执行。

连接器身份（二选一）:
  --connector-id <uuid>                 复用已有连接器（必须是当前账户所有的连接器）
  --connector-credential <secret>       已有连接器凭据（建议改用 --connector-credential-file）
  --connector-credential-file <path>    从文件读取已有连接器凭据（fsc_...）
  默认: 登录后新建连接器；重跑 setup 未传参数时复用安装目录中的连接器

数据接入 PAT（默认登录后创建；也可复用已有 PAT）:
  --pat <token>                         已有用户 PAT（不推荐放命令行；优先文件/环境变量）
  --pat-file <path>                     从文件读取已有 PAT（环境变量 FEEDSTOCK_PAT_FILE）
  --pat-name <name>                     新建 PAT 的名称（默认 feedstock-connector-<hostname>）
  --pat-output-file <path>              写入 PAT 的路径（默认 <secrets-dir>/pat.txt）
  --username <name>                     中心用户名（环境变量 FEEDSTOCK_USERNAME）；必须是连接器所属数据源账户
  --password-file <path>                从文件读取登录密码（非交互）
  --password-stdin                      从 stdin 读取登录密码（非交互）
  --new-password-file <path>            账户被要求改密时，从文件读取新密码（非交互）

中心与 CA 信任:
  --center-url <url>                    中心基地址（默认 https://localhost:9043；环境变量 FEEDSTOCK_CENTER_URL）
                                        交互模式可选 localhost、center.feedstock.internal 或自定义 URL
  --ca-source <download|file|system>    部署 CA 信任来源（默认: 有 --ca-file 用 file，否则 download）
  --ca-file <path>                      已有部署 CA/信任链 PEM（环境变量 FEEDSTOCK_CA_FILE）
  --ca-fingerprint <hex>                期望的部署 CA SHA-256 指纹（64 位十六进制；环境变量 FEEDSTOCK_CA_FINGERPRINT）
  --install-system-ca                   显式把部署 CA 安装到系统信任库（不询问确认；权限不足时如实提示未安装）
  --no-install-system-ca                跳过系统信任检查与安装（安装器/自动化调用 setup 时使用，避免重复提示）
  默认行为: 先检查系统是否已信任；已信任不提示；未信任时交互确认（默认是），非交互模式尝试安装
  （Linux 仅 root 或 sudo -n，不等待密码；Windows 当前用户或管理员本机）；失败/拒绝时给出
  手工命令并继续完成配置，不误报已安装。系统信任模式（--ca-source system）跳过自动安装。

监听、取数与本地配置:
  --install-dir <dir>                   安装目录（默认当前目录；只给 --config 时取配置文件所在目录）
  --config <path>                       输出 connector.json 路径（默认 <install-dir>/connector.json）
  --secrets-dir <dir>                   CA/证书/私钥目录（默认 <install-dir>/secrets）
  --listen-host <host>                  监听地址（默认 0.0.0.0）
  --listen-port <port>                  监听端口（默认 Linux 9044 / Windows 9045）
  --mcp-port <port>                     本地 MCP HTTP 回环端口（默认 listen_port + 1；仅绑定 127.0.0.1；
                                        不得与 --listen-port 相同；Linux 默认 9045 / Windows 9046）
  --external-ip <ip>                    连接器对外固定 IP（默认 127.0.0.1；写入证书 SAN，并作为默认对外取数地址主机）
  --public-fetch-origin <url>           对外取数 origin（只填 https://主机:端口；固定路径 /v1/files/content 由程序补全）
  --extra-san <dns:<host>|ip:<ip>>      额外证书 SAN（可重复）；用于多个可达地址，需在中心允许范围内
  --local-api-url <url>                 本机 API 地址（默认 https://127.0.0.1:<port> 或监听地址）
  --storage-dir <dir>                   本地存储目录（默认 <install-dir>/storage）
  --allowed-origins <list>              浏览器 CORS 允许来源，逗号分隔（默认从中心证书 SAN 推导全部中心 Web origins）
  --software-version <ver>              心跳中的软件版本（默认发布版本）
  --heartbeat-interval-ms <ms>          心跳周期（默认 15000）

TLS 证书:
  --tls-cert-file <path>                使用已有证书（组织 CA 预签/手动签发）而非自动申请
  --tls-key-file <path>                 已有证书对应的私钥（必须与 --tls-cert-file 同时提供）
  默认: 本机生成密钥对，向部署 CA 申请证书（SAN 自动包含 loopback、连接器自动域名、external_ip 与可选额外 SAN）

环境变量:
  FEEDSTOCK_CENTER_URL                  中心基地址（--center-url 优先）
  FEEDSTOCK_CA_FILE                     已有部署 CA/信任链 PEM（--ca-file 优先）
  FEEDSTOCK_CA_FINGERPRINT              期望的部署 CA SHA-256 指纹（--ca-fingerprint 优先）
  CONNECTOR_MCP_PORT                    本地 MCP HTTP 回环端口（--mcp-port 优先）
  FEEDSTOCK_USERNAME                    中心用户名（--username 优先）
  FEEDSTOCK_PAT / FEEDSTOCK_PAT_FILE    已有 PAT / PAT 文件（--pat、--pat-file 优先）
  密码与新密码只从文件、stdin 或交互式不回显提示读取，不接受环境变量或命令行明文。

其他:
  --non-interactive                     不提示；缺少必需输入或非交互下未提供 CA 指纹时直接失败
  --help, -h                            显示本帮助

产物:
  connector.json (0600, 不含 PAT)、secrets/pat.txt (0600)、secrets/ca.crt (0600)、
  secrets/tls.crt (0600)、secrets/tls.key (0600)、storage/；写入后重新加载配置做本地校验。
  终端输出不显示密码、PAT、连接器凭据、私钥或 CA 私钥。

退出码:
  0 成功；1 中心/认证/所有权/CA 信任/TLS 签发失败；2 用法、输入、本地路径/端口或已有证书校验错误；130 用户中断
  系统信任安装失败不改变退出码：setup 继续完成配置并在摘要中如实显示未安装与手工命令。

下一步:
  启动服务: feedstock-connector serve --config <connector.json>
  数据接入: feedstock-connector-agent --work-root <数据目录> guide|validate|ingest（凭据由 agent CLI 从工作根读取）
  下载文件: feedstock-connector-agent --work-root <数据目录> download --project-id <uuid> --file-id <uuid> --out <path>
`

package mcp

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// 契约固定上限（spec/mcp/README.md 4.7）。
const (
	maxMessageBytes    = 1 << 20 // 1 MiB：JSON-RPC 消息与 HTTP 请求体上限
	centerTimeout      = 15 * time.Second
	connectorDial      = 10 * time.Second
	connectorTLS       = 10 * time.Second
	connectorHeader    = 30 * time.Second
	downloadTotal      = 30 * time.Minute
	httpReadHeader     = 10 * time.Second
	httpReadBody       = 30 * time.Second
	httpIdle           = 120 * time.Second
	defaultMaxDownload = int64(1 << 30) // 1 GiB
)

type runAction int

const (
	actionRun runAction = iota
	actionHelp
	actionVersion
)

// Config 是校验后的完整启动配置。所有路径均已解析为绝对/解析后路径；秘密只保存在内存中。
type Config struct {
	Transport string

	CenterURL string // 规范化基地址，无末尾 /
	PAT       string // 仅 stdio；HTTP 模式为空
	CAFile    string // 可能为空
	CAPool    *x509.CertPool

	DownloadDir      string // 解析符号链接后的绝对路径
	MaxDownloadBytes int64

	Listen         string
	ListenHost     string
	ListenPort     int
	ListenLoopback bool
	TLSCertFile    string
	TLSKeyFile     string
	TLSCert        *tls.Certificate
	AllowedOrigins []string // 规范化后的 scheme://host[:port]
}

// knownFlags 是全部受支持的启动参数（不含 --help/--version，二者在解析时短路）。
var knownFlags = map[string]bool{
	"transport":          true,
	"center-url":         true,
	"pat-file":           true,
	"ca-file":            true,
	"download-dir":       true,
	"listen":             true,
	"tls-cert":           true,
	"tls-key":            true,
	"allowed-origin":     true,
	"max-download-bytes": true,
}

func envName(flag string) string {
	return "FEEDSTOCK_MCP_" + strings.ToUpper(strings.ReplaceAll(flag, "-", "_"))
}

// parseConfig 解析 CLI 与对应环境变量并执行完整启动校验。
// 错误信息只包含配置项名称，不回显配置值或秘密。
func parseConfig(args []string, getenv func(string) string) (Config, runAction, error) {
	// --help/--version 短路：不要求任何配置，也不发起网络请求；任意位置出现即生效。
	for _, arg := range args {
		if arg == "--help" {
			return Config{}, actionHelp, nil
		}
	}
	for _, arg := range args {
		if arg == "--version" {
			return Config{}, actionVersion, nil
		}
	}

	cli := map[string]string{}
	set := map[string]bool{}
	var origins []string
	originSet := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "--") || len(arg) == 2 {
			return Config{}, actionRun, fmt.Errorf("unexpected positional argument; run --help for usage")
		}
		name := arg[2:]
		value := ""
		hasValue := false
		if idx := strings.IndexByte(name, '='); idx >= 0 {
			value = name[idx+1:]
			name = name[:idx]
			hasValue = true
		}
		if name == "help" || name == "version" {
			return Config{}, actionRun, fmt.Errorf("option --%s does not take a value", name)
		}
		if !knownFlags[name] {
			// 只回显选项名（等号前的部分），绝不回显可能携带秘密的值。
			return Config{}, actionRun, fmt.Errorf("unknown option: --%s", name)
		}
		if !hasValue {
			if i+1 >= len(args) {
				return Config{}, actionRun, fmt.Errorf("missing value for --%s", name)
			}
			i++
			value = args[i]
		}
		if name == "allowed-origin" {
			origins = append(origins, value)
			originSet = true
			continue
		}
		cli[name] = value
		set[name] = true
	}

	// value 解析：启动参数 > 环境变量。
	resolve := func(flag string) (string, bool) {
		if set[flag] {
			return cli[flag], true
		}
		if v := getenv(envName(flag)); v != "" {
			return v, true
		}
		return "", false
	}

	cfg := Config{}

	// transport
	transport, _ := resolve("transport")
	transport = strings.TrimSpace(transport)
	if transport == "" {
		if set["transport"] {
			return Config{}, actionRun, fmt.Errorf("invalid --transport (must be stdio or http)")
		}
		transport = "stdio"
	}
	if transport != "stdio" && transport != "http" {
		return Config{}, actionRun, fmt.Errorf("invalid --transport (must be stdio or http)")
	}
	cfg.Transport = transport

	// 与当前传输无关的显式启动参数 → 配置错误；无关环境变量忽略。
	if transport == "stdio" {
		for _, f := range []string{"listen", "tls-cert", "tls-key"} {
			if set[f] {
				return Config{}, actionRun, fmt.Errorf("option --%s is only valid with --transport http", f)
			}
		}
		if originSet {
			return Config{}, actionRun, fmt.Errorf("option --allowed-origin is only valid with --transport http")
		}
	} else {
		if set["pat-file"] {
			return Config{}, actionRun, fmt.Errorf("option --pat-file is only valid with --transport stdio")
		}
	}

	// center URL
	centerRaw, _ := resolve("center-url")
	if strings.TrimSpace(centerRaw) == "" {
		return Config{}, actionRun, fmt.Errorf("--center-url or FEEDSTOCK_CENTER_URL is required")
	}
	centerURL, err := validateCenterURL(centerRaw)
	if err != nil {
		return Config{}, actionRun, err
	}
	cfg.CenterURL = centerURL

	// download dir（两种传输都必填）
	dirRaw, dirSet := resolve("download-dir")
	if !dirSet || dirRaw == "" {
		return Config{}, actionRun, fmt.Errorf("--download-dir or FEEDSTOCK_MCP_DOWNLOAD_DIR is required")
	}
	dir, err := prepareDownloadDir(dirRaw)
	if err != nil {
		return Config{}, actionRun, err
	}
	cfg.DownloadDir = dir

	// max download bytes（两种传输均生效）
	maxRaw, maxSet := resolve("max-download-bytes")
	cfg.MaxDownloadBytes = defaultMaxDownload
	if maxSet {
		maxRaw = strings.TrimSpace(maxRaw)
		v, perr := strconv.ParseInt(maxRaw, 10, 64)
		if perr != nil || v < 1 {
			return Config{}, actionRun, fmt.Errorf("invalid --max-download-bytes (must be an integer in 1..9223372036854775807)")
		}
		cfg.MaxDownloadBytes = v
	}

	// CA 信任锚
	caRaw, caSet := resolve("ca-file")
	if caSet {
		if caRaw == "" {
			return Config{}, actionRun, fmt.Errorf("--ca-file or FEEDSTOCK_MCP_CA_FILE must not be empty")
		}
		pool, err := loadCAFile(caRaw)
		if err != nil {
			return Config{}, actionRun, err
		}
		cfg.CAFile = caRaw
		cfg.CAPool = pool
	}

	if transport == "stdio" {
		pat, err := resolveStdioPAT(resolve, getenv)
		if err != nil {
			return Config{}, actionRun, err
		}
		cfg.PAT = pat
	} else {
		// HTTP 模式忽略 PAT 环境变量；每个请求自带 bearer。
		if err := validateHTTPConfig(&cfg, resolve, getenv, originSet, origins); err != nil {
			return Config{}, actionRun, err
		}
	}
	return cfg, actionRun, nil
}

func resolveStdioPAT(resolve func(string) (string, bool), getenv func(string) string) (string, error) {
	patFile, patFileSet := resolve("pat-file")
	envPAT := getenv("FEEDSTOCK_MCP_PAT")
	if patFileSet {
		// 文件来源优先于 FEEDSTOCK_MCP_PAT；存在文件配置时只读取文件。
		if patFile == "" {
			return "", fmt.Errorf("--pat-file or FEEDSTOCK_MCP_PAT_FILE must not be empty")
		}
		pat, err := readPATFile(patFile)
		if err != nil {
			return "", err
		}
		return pat, nil
	}
	pat := strings.TrimSpace(envPAT)
	if pat == "" {
		return "", fmt.Errorf("stdio mode requires --pat-file, FEEDSTOCK_MCP_PAT_FILE, or FEEDSTOCK_MCP_PAT")
	}
	if err := validatePAT(pat); err != nil {
		return "", fmt.Errorf("FEEDSTOCK_MCP_PAT is invalid")
	}
	return pat, nil
}

func readPATFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("PAT file is not a readable regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("PAT file is not readable")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 8193))
	if err != nil {
		return "", fmt.Errorf("PAT file is not readable")
	}
	if len(raw) > 8192 {
		return "", fmt.Errorf("PAT file is invalid")
	}
	if !utf8.Valid(raw) {
		return "", fmt.Errorf("PAT file is invalid")
	}
	pat := strings.TrimSpace(string(raw))
	if pat == "" || validatePAT(pat) != nil {
		return "", fmt.Errorf("PAT file is invalid")
	}
	return pat, nil
}

// validatePAT 校验已去除首尾空白的 PAT：1..4096 字节、合法 UTF-8、不含控制字符。
func validatePAT(pat string) error {
	if len(pat) < 1 || len(pat) > 4096 {
		return errors.New("invalid length")
	}
	if !utf8.ValidString(pat) {
		return errors.New("invalid encoding")
	}
	for _, r := range pat {
		if unicode.IsControl(r) {
			return errors.New("contains control characters")
		}
	}
	return nil
}

var urlSchemePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)

// validateCenterURL 校验绝对 https 源站地址并返回去掉末尾 / 的规范形式。
func validateCenterURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 2048 {
		return "", fmt.Errorf("invalid --center-url")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("invalid --center-url")
	}
	if !strings.EqualFold(u.Scheme, "https") || u.Opaque != "" || u.Host == "" || u.Hostname() == "" {
		return "", fmt.Errorf("invalid --center-url (must be an absolute https origin)")
	}
	if u.User != nil {
		return "", fmt.Errorf("invalid --center-url (userinfo is not allowed)")
	}
	// 拒绝任何 query 与 fragment（包括空的尾部 ? / #），避免拼接 API 路径时落入错误位置。
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || strings.Contains(s, "?") || strings.Contains(s, "#") {
		return "", fmt.Errorf("invalid --center-url (query and fragment are not allowed)")
	}
	if u.Path != "" && u.Path != "/" {
		return "", fmt.Errorf("invalid --center-url (must not contain a path)")
	}
	return strings.TrimRight(s, "/"), nil
}

func loadCAFile(path string) (*x509.CertPool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("CA file is not readable")
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("CA file is not readable")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(raw) {
		return nil, fmt.Errorf("CA file does not contain a valid PEM certificate")
	}
	return pool, nil
}

// prepareDownloadDir 校验/创建下载目录并返回解析符号链接后的绝对路径。
func prepareDownloadDir(raw string) (string, error) {
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("download directory path is invalid")
	}
	abs = filepath.Clean(abs)
	_, statErr := os.Lstat(abs)
	switch {
	case statErr == nil:
		resolved, rerr := filepath.EvalSymlinks(abs)
		if rerr != nil {
			return "", fmt.Errorf("download directory is not usable")
		}
		if err := validateDownloadDir(resolved); err != nil {
			return "", err
		}
		return resolved, nil
	case os.IsNotExist(statErr):
		if err := os.MkdirAll(abs, 0o700); err != nil {
			return "", fmt.Errorf("download directory could not be created")
		}
		resolved, rerr := filepath.EvalSymlinks(abs)
		if rerr != nil {
			return "", fmt.Errorf("download directory is not usable")
		}
		if err := os.Chmod(resolved, 0o700); err != nil {
			return "", fmt.Errorf("download directory permissions could not be set")
		}
		if err := validateDownloadDir(resolved); err != nil {
			return "", err
		}
		return resolved, nil
	default:
		return "", fmt.Errorf("download directory is not usable")
	}
}

func validateDownloadDir(resolved string) error {
	if isFilesystemRoot(resolved) {
		return fmt.Errorf("download directory must not be the filesystem root")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("download directory is not a directory")
	}
	// POSIX 上要求当前有效用户所有且权限恰为 0700；Windows 跳过模式位/属主检查。
	return checkDownloadDirPlatform(info)
}

func isFilesystemRoot(p string) bool {
	clean := filepath.Clean(p)
	if clean == string(os.PathSeparator) {
		return true
	}
	if runtime.GOOS == "windows" {
		vol := filepath.VolumeName(clean)
		rest := strings.TrimPrefix(clean, vol)
		return vol != "" && (rest == "" || rest == string(os.PathSeparator))
	}
	return false
}

// validateHTTPConfig 校验 http 模式专属配置并填充 cfg。
func validateHTTPConfig(cfg *Config, resolve func(string) (string, bool), getenv func(string) string, originSet bool, cliOrigins []string) error {
	listenRaw, listenSet := resolve("listen")
	if !listenSet {
		listenRaw = "127.0.0.1:8765"
	}
	host, port, loopback, err := parseListenAddress(strings.TrimSpace(listenRaw))
	if err != nil {
		return err
	}
	cfg.ListenHost = host
	cfg.ListenPort = port
	cfg.ListenLoopback = loopback
	cfg.Listen = net.JoinHostPort(host, strconv.Itoa(port))

	certRaw, certSet := resolve("tls-cert")
	keyRaw, keySet := resolve("tls-key")
	if certSet != keySet {
		return fmt.Errorf("--tls-cert and --tls-key must be provided together")
	}
	if certSet {
		cert, err := loadTLSKeyPair(certRaw, keyRaw)
		if err != nil {
			return err
		}
		cfg.TLSCertFile = certRaw
		cfg.TLSKeyFile = keyRaw
		cfg.TLSCert = &cert
	}
	if !loopback && cfg.TLSCert == nil {
		return fmt.Errorf("non-loopback --listen requires both --tls-cert and --tls-key")
	}

	// allowed origins：CLI 列表优先；否则读环境变量逗号分隔；空表示拒绝任何带 Origin 的请求。
	var rawOrigins []string
	if originSet {
		rawOrigins = cliOrigins
		for _, o := range rawOrigins {
			if strings.TrimSpace(o) == "" {
				return fmt.Errorf("invalid --allowed-origin")
			}
		}
	} else if env := getenv("FEEDSTOCK_MCP_ALLOWED_ORIGINS"); env != "" {
		for _, item := range strings.Split(env, ",") {
			if strings.TrimSpace(item) == "" {
				continue
			}
			rawOrigins = append(rawOrigins, strings.TrimSpace(item))
		}
	}
	for _, raw := range rawOrigins {
		norm, err := normalizeOrigin(raw)
		if err != nil {
			return fmt.Errorf("invalid allowed origin configuration")
		}
		cfg.AllowedOrigins = append(cfg.AllowedOrigins, norm)
	}
	return nil
}

var listenPortPattern = regexp.MustCompile(`^[0-9]+$`)

func parseListenAddress(raw string) (host string, port int, loopback bool, err error) {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return "", 0, false, fmt.Errorf("invalid --listen (must be host:port)")
	}
	h, p, serr := net.SplitHostPort(raw)
	if serr != nil {
		return "", 0, false, fmt.Errorf("invalid --listen (must be host:port)")
	}
	if !listenPortPattern.MatchString(p) {
		return "", 0, false, fmt.Errorf("invalid --listen port")
	}
	n, perr := strconv.Atoi(p)
	if perr != nil || n < 1 || n > 65535 {
		return "", 0, false, fmt.Errorf("invalid --listen port (must be 1..65535)")
	}
	loop := false
	if strings.EqualFold(h, "localhost") {
		loop = true
	} else if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		loop = true
	}
	return h, n, loop, nil
}

func loadTLSKeyPair(certPath, keyPath string) (tls.Certificate, error) {
	certPEM, err := readLimitedFile(certPath, 4<<20)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("TLS certificate file is not readable")
	}
	keyPEM, err := readLimitedFile(keyPath, 4<<20)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("TLS key file is not readable")
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("TLS certificate and key are invalid or do not match")
	}
	return cert, nil
}

func readLimitedFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, errors.New("file too large")
	}
	return raw, nil
}

// normalizeOrigin 校验 scheme://host[:port]（可带末尾 /）并返回比较用规范形式。
func normalizeOrigin(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "null" || len(s) > 1024 {
		return "", errors.New("invalid origin")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", err
	}
	if u.Opaque != "" || u.Scheme == "" || !urlSchemePattern.MatchString(u.Scheme) || u.Host == "" || u.Hostname() == "" {
		return "", errors.New("invalid origin")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || strings.Contains(s, "?") || strings.Contains(s, "#") {
		return "", errors.New("invalid origin")
	}
	if u.Path != "" && u.Path != "/" {
		return "", errors.New("invalid origin")
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host), nil
}

// matchOrigin 判断请求 Origin 是否命中允许列表；格式非法或 null 均不命中。
func matchOrigin(allowed []string, raw string) bool {
	norm, err := normalizeOrigin(raw)
	if err != nil {
		return false
	}
	for _, a := range allowed {
		if a == norm {
			return true
		}
	}
	return false
}

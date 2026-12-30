package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/original-coding/feedstock/src/internal/connector/config"
)

var (
	uuidPattern       = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	credentialPattern = regexp.MustCompile(`^fsc_[A-Za-z0-9_-]+$`)
)

const (
	maxCredentialLength = 512
	maxPATLength        = 4096
	maxSoftwareVersion  = 128
	maxURLBytes         = 2048
)

type setupLayout struct {
	installDir        string
	configPath        string
	secretsDir        string
	storageDir        string
	patOutputFile     string
	caOutputFile      string
	tlsCertOutputFile string
	tlsKeyOutputFile  string
}

func resolveFrom(cwd, value string) string {
	if filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	return filepath.Clean(filepath.Join(cwd, value))
}

func resolveSetupLayout(o *runOptions, args *setupArgs) setupLayout {
	cwd := o.cwd
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}
	var installDir string
	switch {
	case args.installDir != "":
		installDir = resolveFrom(cwd, args.installDir)
	case args.configPath != "":
		installDir = filepath.Dir(resolveFrom(cwd, args.configPath))
	case o.dataDir != "":
		installDir = resolveFrom(cwd, o.dataDir)
	default:
		installDir = cwd
	}
	configPath := filepath.Join(installDir, "connector.json")
	if args.configPath != "" {
		configPath = resolveFrom(cwd, args.configPath)
	}
	secretsDir := filepath.Join(installDir, "secrets")
	if args.secretsDir != "" {
		secretsDir = resolveFrom(cwd, args.secretsDir)
	}
	storageDir := filepath.Join(installDir, "storage")
	if args.storageDir != "" {
		storageDir = resolveFrom(cwd, args.storageDir)
	}
	patOutputFile := filepath.Join(secretsDir, "pat.txt")
	if args.patOutputFile != "" {
		patOutputFile = resolveFrom(cwd, args.patOutputFile)
	}
	return setupLayout{
		installDir:        installDir,
		configPath:        configPath,
		secretsDir:        secretsDir,
		storageDir:        storageDir,
		patOutputFile:     patOutputFile,
		caOutputFile:      filepath.Join(secretsDir, "ca.crt"),
		tlsCertOutputFile: filepath.Join(secretsDir, "tls.crt"),
		tlsKeyOutputFile:  filepath.Join(secretsDir, "tls.key"),
	}
}

// ---------------------------------------------------------------------------
// Normalisation and validation
// ---------------------------------------------------------------------------

func normalizeCenterURL(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" || len(value) > maxURLBytes {
		return "", setupErrorf(2, "center_url 必须是非空 https URL（最长 2048）")
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return "", setupErrorf(2, "center_url 不是合法 URL")
	}
	if parsed.Scheme != "https" {
		return "", setupErrorf(2, "center_url 必须使用 https://")
	}
	if parsed.User != nil {
		return "", setupErrorf(2, "center_url 不得包含凭据")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", setupErrorf(2, "center_url 不得包含查询串或片段")
	}
	if parsed.Hostname() == "" {
		return "", setupErrorf(2, "center_url 必须包含主机")
	}
	path := strings.TrimRight(parsed.Path, "/")
	if path == "/" {
		path = ""
	}
	return parsed.Scheme + "://" + parsed.Host + path, nil
}

func normalizeListenHost(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" || len(value) > 255 || strings.ContainsRune(value, 0) {
		return "", setupErrorf(2, "listen_host 必须是非空的主机名或 IP 地址")
	}
	if value == "0.0.0.0" || value == "::" {
		return value, nil
	}
	if strings.HasPrefix(value, "[") || strings.HasSuffix(value, "]") {
		return "", setupErrorf(2, "listen_host 请直接填 IPv6 地址，不要加方括号")
	}
	if strings.Contains(value, ":") || !strings.ContainsAny(value, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ-") {
		normalized, ok := config.NormalizeHost(value)
		if !ok || normalized.Kind != "ip" {
			return "", setupErrorf(2, "listen_host 不是合法的 IP 地址")
		}
		return normalized.Value, nil
	}
	normalized, ok := config.NormalizeHost(value)
	if !ok || normalized.Kind != "dns" {
		return "", setupErrorf(2, "listen_host 不是合法的主机名或 IP 地址")
	}
	return normalized.Value, nil
}

func defaultPublicFetchOrigin(externalIP string, listenPort int) string {
	host := externalIP
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("https://%s:%d", host, listenPort)
}

func normalizePublicFetchOrigin(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" || len(value) > maxURLBytes {
		return "", setupErrorf(2, "public_fetch_origin 必须是非空 https URL（最长 2048）")
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return "", setupErrorf(2, "public_fetch_origin 不是合法 URL")
	}
	if parsed.Scheme != "https" {
		return "", setupErrorf(2, "public_fetch_origin 必须使用 https://")
	}
	if parsed.User != nil {
		return "", setupErrorf(2, "public_fetch_origin 不得包含凭据")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", setupErrorf(2, "public_fetch_origin 不得包含查询串或片段")
	}
	if parsed.Hostname() == "" {
		return "", setupErrorf(2, "public_fetch_origin 必须包含主机")
	}
	path := strings.TrimRight(parsed.Path, "/")
	if path != "" && path != "/v1/files/content" {
		return "", setupErrorf(2, "public_fetch_origin 只能填写 https://主机:端口；路径 /v1/files/content 由程序自动补全")
	}
	if _, ok := config.NormalizeHost(parsed.Hostname()); !ok {
		return "", setupErrorf(2, "public_fetch_origin 的主机名不是合法 DNS 名称或 IP 地址")
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

func normalizeExternalIP(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	normalized, ok := config.NormalizeHost(value)
	if !ok || normalized.Kind != "ip" {
		return "", setupErrorf(2, "external_ip 必须是 IPv4 或 IPv6 地址")
	}
	return normalized.Value, nil
}

func normalizeExtraSANs(rawList []string) ([]string, error) {
	result := make([]string, 0, len(rawList))
	seen := map[string]bool{}
	for _, raw := range rawList {
		for _, part := range strings.Split(raw, ",") {
			value := strings.TrimSpace(part)
			if value == "" {
				continue
			}
			kind := ""
			hostValue := ""
			switch {
			case strings.HasPrefix(value, "dns:"):
				kind, hostValue = "dns", strings.TrimPrefix(value, "dns:")
			case strings.HasPrefix(value, "ip:"):
				kind, hostValue = "ip", strings.TrimPrefix(value, "ip:")
			default:
				return nil, setupErrorf(2, "额外 SAN 必须使用 dns:<主机名> 或 ip:<IP>")
			}
			host, ok := config.NormalizeHost(hostValue)
			if !ok || host.Kind != kind {
				return nil, setupErrorf(2, "额外 SAN 无效：%s", value)
			}
			if !seen[host.SAN] {
				seen[host.SAN] = true
				result = append(result, host.SAN)
			}
		}
	}
	return result, nil
}

func defaultLocalAPIURL(listenHost string, listenPort int) string {
	switch listenHost {
	case "0.0.0.0", "::", "127.0.0.1", "localhost", "::1":
		return fmt.Sprintf("https://127.0.0.1:%d", listenPort)
	}
	host := listenHost
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("https://%s:%d", host, listenPort)
}

func normalizeLocalAPIURL(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" || len(value) > maxURLBytes {
		return "", setupErrorf(2, "local_api_url 必须是非空 https URL（最长 2048）")
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return "", setupErrorf(2, "local_api_url 不是合法 URL")
	}
	if parsed.Scheme != "https" {
		return "", setupErrorf(2, "local_api_url 必须使用 https://")
	}
	if parsed.User != nil {
		return "", setupErrorf(2, "local_api_url 不得包含凭据")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", setupErrorf(2, "local_api_url 不得包含查询串或片段")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", setupErrorf(2, "local_api_url 只能是 scheme://host[:port]，不得包含路径")
	}
	if parsed.Hostname() == "" {
		return "", setupErrorf(2, "local_api_url 必须包含主机")
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

func parseAllowedOrigins(rawList []string) ([]string, error) {
	result := make([]string, 0, len(rawList))
	seen := map[string]bool{}
	for _, raw := range rawList {
		for _, part := range strings.Split(raw, ",") {
			entry := strings.TrimSpace(part)
			if entry == "" {
				continue
			}
			parsed, err := url.Parse(entry)
			if err != nil || parsed.Host == "" {
				return nil, setupErrorf(2, "allowed_origins 中存在非法 origin")
			}
			if parsed.Scheme != "https" && parsed.Scheme != "http" {
				return nil, setupErrorf(2, "allowed_origins 每项必须使用 http:// 或 https://")
			}
			if parsed.User != nil {
				return nil, setupErrorf(2, "allowed_origins 不得包含凭据")
			}
			if (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
				return nil, setupErrorf(2, "allowed_origins 每项必须是 origin（不含路径、查询串或片段）")
			}
			origin := parsed.Scheme + "://" + parsed.Host
			if !seen[origin] {
				seen[origin] = true
				result = append(result, origin)
			}
		}
	}
	return result, nil
}

func validatePATValue(value, label string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", setupErrorf(2, "%s为空", label)
	}
	if len(trimmed) > maxPATLength {
		return "", setupErrorf(2, "%s过长", label)
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c <= 0x20 || c == 0x7f {
			return "", setupErrorf(2, "%s包含空白或控制字符", label)
		}
	}
	return trimmed, nil
}

func validateCredentialValue(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || len(trimmed) > maxCredentialLength || !credentialPattern.MatchString(trimmed) {
		return "", setupErrorf(2, "连接器凭据格式无效（应为 fsc_ 开头的可打印字符）")
	}
	return trimmed, nil
}

func validateConnectorID(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if !uuidPattern.MatchString(trimmed) {
		return "", setupErrorf(2, "connector_id 必须是 UUID")
	}
	return strings.ToLower(trimmed), nil
}

func validateSoftwareVersion(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", setupErrorf(2, "software_version 不能为空")
	}
	if utf8.RuneCountInString(value) > maxSoftwareVersion {
		return "", setupErrorf(2, "software_version 最长为 128 个字符")
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return "", setupErrorf(2, "software_version 不得包含控制字符")
		}
	}
	return value, nil
}

func validatePATName(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if utf8.RuneCountInString(trimmed) < 1 || utf8.RuneCountInString(trimmed) > 64 {
		return "", setupErrorf(2, "PAT 名称必须为 1..64 个字符且不含控制字符")
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", setupErrorf(2, "PAT 名称必须为 1..64 个字符且不含控制字符")
		}
	}
	return trimmed, nil
}

func defaultPATName(hostname string) string {
	lower := strings.ToLower(hostname)
	var builder strings.Builder
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '-' {
			builder.WriteRune(r)
		} else {
			builder.WriteRune('-')
		}
	}
	suffix := strings.Trim(builder.String(), "-")
	if suffix == "" {
		suffix = "host"
	}
	name := "feedstock-connector-" + suffix
	if len(name) > 64 {
		name = strings.TrimRight(name[:64], "-")
	}
	return name
}

func stripTrailingNewlines(value string) string {
	return strings.TrimRight(value, "\r\n")
}

func validateSecretLine(raw, label string) (string, error) {
	value := stripTrailingNewlines(raw)
	if value == "" {
		return "", setupErrorf(2, "%s为空", label)
	}
	if strings.ContainsAny(value, "\r\n\x00") {
		return "", setupErrorf(2, "%s只能包含单行密码", label)
	}
	return value, nil
}

// ---------------------------------------------------------------------------
// Existing configuration defaults
// ---------------------------------------------------------------------------

type existingSetupConfig struct {
	connectorID         string
	connectorCredential string
	patFileExists       bool

	centerURL         string
	listenHost        string
	listenPort        *int
	mcpListenPort     *int
	publicFetchOrigin string
	externalIP        string
	extraSANs         []string
	localAPIURL       string
	storageDir        string
	allowedOrigins    []string
	softwareVersion   string
	heartbeatInterval *int
	caCertFile        string
	tlsCertFile       string
	tlsKeyFile        string
}

func readExistingSetupConfig(layout setupLayout) existingSetupConfig {
	result := existingSetupConfig{}
	if _, err := os.Stat(layout.patOutputFile); err == nil {
		result.patFileExists = true
	}
	rawBytes, err := os.ReadFile(layout.configPath)
	if err != nil {
		return result
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rawBytes, &raw); err != nil || raw == nil {
		return result
	}
	configDir := filepath.Dir(layout.configPath)
	stringValue := func(key string) (string, bool) {
		data, ok := raw[key]
		if !ok {
			return "", false
		}
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return "", false
		}
		return value, true
	}
	intValue := func(key string) (int, bool) {
		data, ok := raw[key]
		if !ok {
			return 0, false
		}
		var value int
		if err := json.Unmarshal(data, &value); err != nil {
			return 0, false
		}
		return value, true
	}
	stringSlice := func(key string) ([]string, bool) {
		data, ok := raw[key]
		if !ok {
			return nil, false
		}
		var values []string
		if err := json.Unmarshal(data, &values); err != nil {
			return nil, false
		}
		return values, true
	}

	if value, ok := stringValue("center_url"); ok {
		if normalized, err := normalizeCenterURL(value); err == nil {
			result.centerURL = normalized
		}
	}
	if value, ok := stringValue("listen_host"); ok {
		if normalized, err := normalizeListenHost(value); err == nil {
			result.listenHost = normalized
		}
	}
	if value, ok := intValue("listen_port"); ok && value >= 1 && value <= 65535 {
		v := value
		result.listenPort = &v
	}
	if value, ok := intValue("mcp_listen_port"); ok && value >= 1 && value <= 65535 {
		v := value
		result.mcpListenPort = &v
	}
	if value, ok := stringValue("public_fetch_origin"); ok {
		if normalized, err := normalizePublicFetchOrigin(value); err == nil {
			result.publicFetchOrigin = normalized
		}
	}
	if value, ok := stringValue("external_ip"); ok {
		if normalized, err := normalizeExternalIP(value); err == nil {
			result.externalIP = normalized
		}
	}
	if values, ok := stringSlice("extra_sans"); ok {
		if normalized, err := normalizeExtraSANs(values); err == nil {
			result.extraSANs = normalized
		}
	}
	if value, ok := stringValue("local_api_url"); ok {
		if normalized, err := normalizeLocalAPIURL(value); err == nil {
			result.localAPIURL = normalized
		}
	}
	if value, ok := stringValue("storage_dir"); ok && value != "" {
		result.storageDir = resolveFrom(configDir, value)
	}
	if values, ok := stringSlice("allowed_origins"); ok {
		if normalized, err := parseAllowedOrigins(values); err == nil {
			result.allowedOrigins = normalized
		}
	}
	if value, ok := stringValue("software_version"); ok {
		if normalized, err := validateSoftwareVersion(value); err == nil {
			result.softwareVersion = normalized
		}
	}
	if value, ok := intValue("heartbeat_interval_ms"); ok && value >= 1 && value <= MaxHeartbeatIntervalMS {
		v := value
		result.heartbeatInterval = &v
	}
	if value, ok := stringValue("ca_cert_file"); ok && value != "" {
		candidate := resolveFrom(configDir, value)
		if _, err := os.Stat(candidate); err == nil {
			result.caCertFile = candidate
		}
	}
	if certValue, ok := stringValue("tls_cert_file"); ok && certValue != "" {
		if keyValue, ok := stringValue("tls_key_file"); ok && keyValue != "" {
			certCandidate := resolveFrom(configDir, certValue)
			keyCandidate := resolveFrom(configDir, keyValue)
			_, certErr := os.Stat(certCandidate)
			_, keyErr := os.Stat(keyCandidate)
			if certErr == nil && keyErr == nil {
				result.tlsCertFile = certCandidate
				result.tlsKeyFile = keyCandidate
			}
		}
	}
	if value, ok := stringValue("connector_id"); ok {
		if normalized, err := validateConnectorID(value); err == nil {
			result.connectorID = normalized
		}
	}
	if value, ok := stringValue("credential"); ok {
		if normalized, err := validateCredentialValue(value); err == nil {
			result.connectorCredential = normalized
		}
	}
	return result
}

// ---------------------------------------------------------------------------
// Local preflight
// ---------------------------------------------------------------------------

func nearestExistingAncestor(target string) string {
	current := target
	for depth := 0; depth < 64; depth++ {
		if _, err := os.Stat(current); err == nil {
			return current
		}
		parent := filepath.Dir(current)
		if parent == current {
			return current
		}
		current = parent
	}
	return current
}

func assertDirectoryUsable(path, label string) error {
	if path == "" || strings.ContainsRune(path, 0) {
		return setupErrorf(2, "%s路径无效", label)
	}
	if info, err := os.Stat(path); err == nil {
		if !info.IsDir() {
			return setupErrorf(2, "%s已存在但不是目录：%s", label, path)
		}
		if !dirWritable(path) {
			return setupErrorf(2, "%s不可写：%s", label, path)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return setupErrorf(2, "%s无法访问：%s", label, path)
	}
	ancestor := nearestExistingAncestor(path)
	info, err := os.Stat(ancestor)
	if err != nil {
		return setupErrorf(2, "%s无法创建：上级路径不可访问（%s）", label, ancestor)
	}
	if !info.IsDir() {
		return setupErrorf(2, "%s无法创建：上级路径不是目录（%s）", label, ancestor)
	}
	if !dirWritable(ancestor) {
		return setupErrorf(2, "%s无法创建：上级目录不可写（%s）", label, ancestor)
	}
	return nil
}

func assertFileTargetUsable(path, label string) error {
	if path == "" || strings.ContainsRune(path, 0) {
		return setupErrorf(2, "%s路径无效", label)
	}
	if info, err := os.Stat(path); err == nil {
		if info.IsDir() {
			return setupErrorf(2, "%s目标路径是一个目录：%s", label, path)
		}
		if !info.Mode().IsRegular() {
			return setupErrorf(2, "%s目标路径不是普通文件：%s", label, path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return setupErrorf(2, "%s无法访问：%s", label, path)
	}
	return assertDirectoryUsable(filepath.Dir(path), label+"所在目录")
}

func preflightLocalTargets(layout setupLayout, storageDir string, writeCAFile bool) error {
	if err := assertDirectoryUsable(layout.installDir, "安装目录"); err != nil {
		return err
	}
	if err := assertDirectoryUsable(layout.secretsDir, "秘密文件目录"); err != nil {
		return err
	}
	if err := assertDirectoryUsable(storageDir, "存储目录"); err != nil {
		return err
	}
	if err := assertFileTargetUsable(layout.configPath, "配置文件"); err != nil {
		return err
	}
	if err := assertFileTargetUsable(layout.patOutputFile, "PAT 文件"); err != nil {
		return err
	}
	if writeCAFile {
		if err := assertFileTargetUsable(layout.caOutputFile, "CA 文件"); err != nil {
			return err
		}
	}
	if err := assertFileTargetUsable(layout.tlsCertOutputFile, "TLS 证书文件"); err != nil {
		return err
	}
	if err := assertFileTargetUsable(layout.tlsKeyOutputFile, "TLS 私钥文件"); err != nil {
		return err
	}
	return nil
}

func assertDistinctArtifactPaths(layout setupLayout, writeCAFile bool) error {
	type entry struct{ label, path string }
	entries := []entry{
		{"connector.json", layout.configPath},
		{"PAT 文件", layout.patOutputFile},
		{"TLS 证书", layout.tlsCertOutputFile},
		{"TLS 私钥", layout.tlsKeyOutputFile},
	}
	if writeCAFile {
		entries = append(entries, entry{"CA 文件", layout.caOutputFile})
	}
	seen := map[string]string{}
	for _, item := range entries {
		cleaned := filepath.Clean(item.path)
		if existing, ok := seen[cleaned]; ok {
			return setupErrorf(2, "%s与%s不能使用同一路径", item.label, existing)
		}
		seen[cleaned] = item.label
	}
	return nil
}

func assertPortAvailable(host string, port int, label, flag, hostFlag string) error {
	address := net.JoinHostPort(host, strconv.Itoa(port))
	listener, err := net.Listen("tcp", address)
	if err == nil {
		_ = listener.Close()
		return nil
	}
	switch {
	case errors.Is(err, syscall.EADDRINUSE):
		return setupErrorf(2, "%s %d（%s）已被占用：请停止占用该端口的进程，或使用 %s 选择其他端口", label, port, host, flag)
	case errors.Is(err, syscall.EACCES):
		return setupErrorf(2, "没有权限绑定%s %d（%s）", label, port, host)
	case errors.Is(err, syscall.EADDRNOTAVAIL):
		return setupErrorf(2, "本机不存在监听地址 %s：请检查 %s 是否为本机地址", host, hostFlag)
	default:
		return setupErrorf(2, "无法绑定监听地址 %s:%d（%s）", host, port, err.Error())
	}
}

// resolveInstallEnvPath locates the install.env file next to the instance data
// directory, or returns an explicitly configured path.
func (o *runOptions) resolveInstallEnvPath(dataDir string) string {
	if o.installEnvSet {
		return o.installEnvPath
	}
	candidates := []string{}
	if dataDir != "" {
		candidates = append(candidates,
			filepath.Join(filepath.Dir(dataDir), "install.env"),
			filepath.Join(dataDir, "install.env"),
		)
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate
		}
	}
	return ""
}

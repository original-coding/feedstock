package agentcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	errPATEmpty   = errors.New("PAT 为空")
	errPATInvalid = errors.New("PAT 内容无效")
	errPATTooLong = errors.New("PAT 内容过长")
)

type ConnectorConfig struct {
	ConnectorID          string   `json:"connector_id"`
	Credential           string   `json:"credential"`
	CenterURL            string   `json:"center_url"`
	CACertFile           string   `json:"ca_cert_file"`
	ListenHost           string   `json:"listen_host"`
	ListenPort           int      `json:"listen_port"`
	TLSCertFile          string   `json:"tls_cert_file"`
	TLSKeyFile           string   `json:"tls_key_file"`
	PublicFetchOrigin    string   `json:"public_fetch_origin"`
	LocalAPIURL          string   `json:"local_api_url"`
	StorageDir           string   `json:"storage_dir"`
	AllowedOrigins       []string `json:"allowed_origins"`
	SoftwareVersion      string   `json:"software_version"`
	HeartbeatIntervalMS  int      `json:"heartbeat_interval_ms"`
	unknownFieldsIgnored bool
}

type LoadedConfig struct {
	Config ConnectorConfig
	PAT    string
	CAPEM  []byte
}

// loadConnectorConfig loads connector.json and the PAT from an installed instance's data
// directory. Instance mode never accepts credential overrides.
func loadConnectorConfig(inst *Instance) (*LoadedConfig, error) {
	configPath := filepath.Join(inst.DataDir, "connector.json")
	loaded, err := loadConnectorConfigFromPath(configPath, inst.Kind == "container", inst.DataDir, false)
	if err != nil {
		return nil, err
	}
	pat, patErr := readConnectorPAT(filepath.Join(filepath.Dir(configPath), "secrets", "pat.txt"))
	if patErr != nil {
		return nil, usageFailure(patErr.Error(), "请交由运维处理。")
	}
	loaded.PAT = pat
	return loaded, nil
}

// loadDirectConnectorConfig loads connector.json for uninstalled direct-run mode (--config).
// It does not consult install.env, the instance pointer, or <config dir>/secrets/pat.txt.
func loadDirectConnectorConfig(configPath string) (*LoadedConfig, error) {
	abs, err := filepath.Abs(configPath)
	if err != nil {
		return nil, usageFailure("无法解析 --config 路径："+configPath, "请检查 --config 路径后重试。")
	}
	return loadConnectorConfigFromPath(abs, false, "", true)
}

func loadConnectorConfigFromPath(configPath string, container bool, dataDir string, direct bool) (*LoadedConfig, error) {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return nil, configUsageFailure("连接器部署配置不可用或未完成配置："+configPath, direct)
	}
	var cfg ConnectorConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, configUsageFailure("连接器部署配置格式无效："+configPath, direct)
	}
	if cfg.ConnectorID == "" || cfg.Credential == "" || cfg.CenterURL == "" || cfg.ListenPort < 1 || cfg.ListenPort > 65535 ||
		cfg.PublicFetchOrigin == "" || cfg.StorageDir == "" || cfg.SoftwareVersion == "" {
		return nil, configUsageFailure("连接器部署配置缺少必需字段："+configPath, direct)
	}
	configDir := filepath.Dir(configPath)
	// 容器形态的 connector.json 在容器内生成，路径是 /data 视图；agent 工具在宿主机执行，
	// 必须把 /data 下的部署路径映射回 install.env 记录的宿主数据目录，不能直接读 /data。
	if container {
		for _, field := range []*string{&cfg.CACertFile, &cfg.TLSCertFile, &cfg.TLSKeyFile, &cfg.StorageDir} {
			mapped, mapErr := mapContainerDataPath(dataDir, *field)
			if mapErr != nil {
				return nil, usageFailure(mapErr.Error(), "请交由运维处理。")
			}
			*field = mapped
		}
	}
	if cfg.CACertFile != "" && !filepath.IsAbs(cfg.CACertFile) {
		cfg.CACertFile = filepath.Join(configDir, cfg.CACertFile)
	}
	if cfg.LocalAPIURL == "" {
		cfg.LocalAPIURL = fmt.Sprintf("https://127.0.0.1:%d", cfg.ListenPort)
	}
	// PAT 只允许经 HTTPS 发送；拒绝非 https、带 userinfo 或缺少主机的配置，避免直跑时误发凭据。
	if !isHTTPSURL(cfg.CenterURL) {
		return nil, configUsageFailure("连接器部署配置中的 center_url 无效（必须是 https URL）", direct)
	}
	if !isHTTPSURL(cfg.LocalAPIURL) {
		return nil, configUsageFailure("连接器部署配置中的 local_api_url 无效（必须是 https URL）", direct)
	}
	var caPEM []byte
	if cfg.CACertFile != "" {
		caPEM, err = os.ReadFile(cfg.CACertFile)
		if err != nil {
			if direct {
				return nil, usageFailure("无法读取连接器 CA 证书："+cfg.CACertFile, "请检查 --config 中的 ca_cert_file 路径后重试。")
			}
			return nil, usageFailure("无法读取连接器 CA 证书："+cfg.CACertFile, "请交由运维处理。")
		}
	}
	return &LoadedConfig{Config: cfg, CAPEM: caPEM}, nil
}

func configUsageFailure(message string, direct bool) *Failure {
	if direct {
		return usageFailure(message, "请检查 --config 路径与配置文件内容后重试。")
	}
	return usageFailure(message, "请交由运维处理。")
}

func isHTTPSURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		return false
	}
	return true
}

// mapContainerDataPath 把容器内 /data 视图的路径映射为宿主机数据目录路径。
// 只处理绝对路径 /data 与 /data/...；其他路径（宿主路径、相对路径）保持不变。
// 容器配置由本地部署生成，但仍拒绝通过 .. 逃逸数据目录的路径。
func mapContainerDataPath(dataDir, raw string) (string, error) {
	if raw == "" || (raw != "/data" && !strings.HasPrefix(raw, "/data/")) {
		return raw, nil
	}
	rel := strings.TrimPrefix(raw, "/data")
	rel = strings.TrimPrefix(rel, "/")
	host := filepath.Join(dataDir, filepath.FromSlash(rel))
	check, err := filepath.Rel(dataDir, host)
	if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("连接器部署配置包含越界的数据目录路径：%s", raw)
	}
	return host, nil
}

func readConnectorPAT(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("连接器 PAT 文件缺失或不可读：" + path)
	}
	if info.Size() > 8192 {
		return "", errors.New("连接器 PAT 文件无效：" + path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("连接器 PAT 文件不可读：" + path)
	}
	if !utf8.Valid(raw) {
		return "", errors.New("连接器 PAT 文件不是有效 UTF-8：" + path)
	}
	pat, err := normalizePATToken(string(raw))
	if err != nil {
		switch {
		case errors.Is(err, errPATEmpty):
			return "", errors.New("连接器 PAT 文件为空：" + path)
		case errors.Is(err, errPATTooLong):
			return "", errors.New("连接器 PAT 文件内容过长：" + path)
		default:
			return "", errors.New("连接器 PAT 文件内容无效：" + path)
		}
	}
	return pat, nil
}

// normalizePATToken trims surrounding whitespace and validates a single PAT token. The
// returned error never contains the token value.
func normalizePATToken(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", errPATInvalid
	}
	pat := strings.TrimSpace(raw)
	if pat == "" {
		return "", errPATEmpty
	}
	for _, r := range pat {
		if unicode.IsSpace(r) || r <= 0x1f || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return "", errPATInvalid
		}
	}
	if len(pat) > 4096 {
		return "", errPATTooLong
	}
	return pat, nil
}

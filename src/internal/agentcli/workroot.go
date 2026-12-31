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

const (
	maxConnectorConfigBytes = 4 * 1024 * 1024
	maxConnectorPATBytes    = 8192
)

// ConnectorConfig is the validated subset of an instance's connector.json that
// the agent CLI needs to talk to the instance and the center. Every field is
// read from the work root; no flag, environment variable or install metadata
// can override credentials.
type ConnectorConfig struct {
	ConnectorID         string   `json:"connector_id"`
	Credential          string   `json:"credential"`
	CenterURL           string   `json:"center_url"`
	CACertFile          string   `json:"ca_cert_file"`
	ListenHost          string   `json:"listen_host"`
	ListenPort          int      `json:"listen_port"`
	TLSCertFile         string   `json:"tls_cert_file"`
	TLSKeyFile          string   `json:"tls_key_file"`
	PublicFetchOrigin   string   `json:"public_fetch_origin"`
	LocalAPIURL         string   `json:"local_api_url"`
	StorageDir          string   `json:"storage_dir"`
	AllowedOrigins      []string `json:"allowed_origins"`
	SoftwareVersion     string   `json:"software_version"`
	HeartbeatIntervalMS int      `json:"heartbeat_interval_ms"`
}

// WorkRoot is a loaded agent work root: the host-side data directory of one
// connector instance (independent/Windows install data dir, or the host mapping
// of a container instance's /data). Loading never consults install.env, the
// current instance pointer, FEEDSTOCK_CONNECTOR_HOME or any default install
// directory.
type WorkRoot struct {
	// Dir is the canonical work-root directory (contains connector.json and
	// secrets/pat.txt).
	Dir string
	// Container reports whether connector.json used the container /data path
	// view. It is derived solely from the configured paths, never from
	// install.env.
	Container bool
	Config    ConnectorConfig
	PAT       string
	CAPEM     []byte
}

// workRootConfig is the validated instance configuration of a work root
// (without reading secrets). validate uses it to recognize the container /data
// path view offline; ingest/download additionally load PAT and CA material.
type workRootConfig struct {
	Dir       string
	Container bool
	Config    ConnectorConfig
}

// loadWorkRoot validates and loads a work root, including PAT and CA material.
// Every failure is projected to a generic instance-unavailable error:
// agent-visible output must never reveal the work-root path, config path,
// secret path, PAT/credential or CA material.
func loadWorkRoot(raw string) (*WorkRoot, *Failure) {
	cfg, fail := loadWorkRootConfig(raw)
	if fail != nil {
		return nil, fail
	}
	pat, patErr := readConnectorPAT(filepath.Join(cfg.Dir, "secrets", "pat.txt"))
	if patErr != nil {
		return nil, instanceUnavailableFailure()
	}
	var caPEM []byte
	if cfg.Config.CACertFile != "" {
		caPEM, fail = readWorkRootFile(cfg.Config.CACertFile, maxConnectorConfigBytes)
		if fail != nil {
			return nil, fail
		}
	}
	return &WorkRoot{
		Dir:       cfg.Dir,
		Container: cfg.Container,
		Config:    cfg.Config,
		PAT:       pat,
		CAPEM:     caPEM,
	}, nil
}

// loadWorkRootConfig validates the work-root directory and reads/validates
// connector.json only. It never reads PAT/CA material.
func loadWorkRootConfig(raw string) (*workRootConfig, *Failure) {
	if raw == "" || strings.ContainsRune(raw, 0) || stringHasControl(raw) {
		return nil, instanceUnavailableFailure()
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return nil, instanceUnavailableFailure()
	}
	clean := filepath.Clean(abs)
	if clean == string(filepath.Separator) || filepath.Dir(clean) == clean {
		return nil, instanceUnavailableFailure()
	}
	info, err := os.Stat(clean)
	if err != nil || !info.IsDir() {
		return nil, instanceUnavailableFailure()
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return nil, instanceUnavailableFailure()
	}
	if resolved == string(filepath.Separator) || filepath.Dir(resolved) == resolved {
		return nil, instanceUnavailableFailure()
	}

	configPath := filepath.Join(resolved, "connector.json")
	rawConfig, fail := readWorkRootFile(configPath, maxConnectorConfigBytes)
	if fail != nil {
		return nil, fail
	}
	var cfg ConnectorConfig
	if err := json.Unmarshal(rawConfig, &cfg); err != nil {
		return nil, instanceUnavailableFailure()
	}

	// Container form is detected from the config's /data path view only. The
	// container's connector.json is generated inside the container, so its
	// deployment paths use the /data view; the agent CLI runs on the host and
	// must map them back to the work root. Host absolute/relative paths (from
	// independent/Windows installs and demo raw serve) are never remapped.
	container := isContainerDataPath(cfg.CACertFile) || isContainerDataPath(cfg.TLSCertFile) ||
		isContainerDataPath(cfg.TLSKeyFile) || isContainerDataPath(cfg.StorageDir)
	if container {
		for _, field := range []*string{&cfg.CACertFile, &cfg.TLSCertFile, &cfg.TLSKeyFile, &cfg.StorageDir} {
			mapped, mapErr := mapContainerDataPath(resolved, *field)
			if mapErr != nil {
				return nil, instanceUnavailableFailure()
			}
			*field = mapped
		}
	}
	if cfg.CACertFile != "" && !filepath.IsAbs(cfg.CACertFile) {
		cfg.CACertFile = filepath.Join(resolved, cfg.CACertFile)
	}
	if cfg.LocalAPIURL == "" {
		cfg.LocalAPIURL = fmt.Sprintf("https://127.0.0.1:%d", cfg.ListenPort)
	}
	if cfg.ConnectorID == "" || cfg.Credential == "" || cfg.CenterURL == "" ||
		cfg.ListenPort < 1 || cfg.ListenPort > 65535 || cfg.PublicFetchOrigin == "" ||
		cfg.StorageDir == "" || cfg.SoftwareVersion == "" {
		return nil, instanceUnavailableFailure()
	}
	// Credentials are only ever sent over HTTPS; reject non-https, userinfo or
	// host-less URLs.
	if !isHTTPSURL(cfg.CenterURL) || !isHTTPSURL(cfg.LocalAPIURL) {
		return nil, instanceUnavailableFailure()
	}
	return &workRootConfig{Dir: resolved, Container: container, Config: cfg}, nil
}

// readWorkRootFile reads a bounded regular file under/for the work root. Errors
// and paths are never surfaced to the caller.
func readWorkRootFile(path string, max int64) ([]byte, *Failure) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > max {
		return nil, instanceUnavailableFailure()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, instanceUnavailableFailure()
	}
	return raw, nil
}

func isContainerDataPath(raw string) bool {
	return raw == "/data" || strings.HasPrefix(raw, "/data/")
}

// mapContainerDataPath maps a container /data-view path to the host work root.
// Only absolute /data and /data/... paths are mapped; host and relative paths
// are returned unchanged. Paths escaping the work root are rejected.
func mapContainerDataPath(workRoot, raw string) (string, error) {
	if raw == "" || !isContainerDataPath(raw) {
		return raw, nil
	}
	rel := strings.TrimPrefix(raw, "/data")
	rel = strings.TrimPrefix(rel, "/")
	host := filepath.Join(workRoot, filepath.FromSlash(rel))
	check, err := filepath.Rel(workRoot, host)
	if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("部署路径越出工作根")
	}
	return host, nil
}

func isHTTPSURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		return false
	}
	return true
}

// readConnectorPAT reads and validates <work-root>/secrets/pat.txt. Returned
// errors never contain the path or the token value.
func readConnectorPAT(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("PAT 文件缺失或不可读")
	}
	if info.Size() > maxConnectorPATBytes {
		return "", errors.New("PAT 文件无效")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New("PAT 文件不可读")
	}
	if !utf8.Valid(raw) {
		return "", errors.New("PAT 文件不是有效 UTF-8")
	}
	pat, err := normalizePATToken(string(raw))
	if err != nil {
		switch {
		case errors.Is(err, errPATEmpty):
			return "", errors.New("PAT 文件为空")
		case errors.Is(err, errPATTooLong):
			return "", errors.New("PAT 文件内容过长")
		default:
			return "", errors.New("PAT 文件内容无效")
		}
	}
	return pat, nil
}

// normalizePATToken trims surrounding whitespace and validates a single PAT
// token. The returned error never contains the token value.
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

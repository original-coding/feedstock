package instance

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/original-coding/feedstock/src/internal/connector/config"
)

const (
	downloadCommand       = "feedstock-connector-agent --work-root <data> download --project-id <uuid> --file-id <uuid> --out <path>"
	instructionsBase      = "本地 MCP（HTTP 回环，无需 CA）：检索/详情/申请以及 feedstock 数据接入指南/工作根走 MCP（feedstock_get_ingest_guide、feedstock_get_ingest_work_root）；数据接入与下载请在宿主机运行 feedstock-connector-agent（guide/validate/ingest/download，以 --work-root <工作根> 选择当前实例）；如需浏览器/HTTPS 客户端信任部署 CA，可运行 feedstock-connector ca trust；仅同主机本地使用。"
	instructionsContainer = instructionsBase + "容器实例请通过 feedstock_get_ingest_work_root 获取宿主工作根（容器内数据目录为 /data）。"
)

func setupHint() string {
	return "请先完成配置：feedstock-connector setup"
}

// loadStrictConfig loads connector.json with full validation. Missing or invalid
// configurations produce exit code 2 errors without echoing config values.
func loadStrictConfig(inst *Instance) (*config.Config, *CLIError) {
	info, err := os.Stat(inst.ConfigPath)
	if err != nil || !info.Mode().IsRegular() {
		return nil, configErr("连接器尚未完成 setup（缺少配置文件："+inst.ConfigPath+"）", setupHint())
	}
	cfg, cfgErr := config.Load(inst.ConfigPath)
	if cfgErr != nil {
		return nil, configErr("连接器配置无效："+cfgErr.Error(), "请重新运行：feedstock-connector setup")
	}
	return cfg, nil
}

// portOnlyConfigError reports whether a config validation failure is limited to
// listen_port / mcp_listen_port issues, which info and mcp config fall back on
// (the documented port fallback to install.env / defaults). Any other invalid
// configuration is still rejected with exit code 2.
func portOnlyConfigError(err *config.Error) bool {
	if err == nil || len(err.Issues) == 0 {
		return false
	}
	for _, issue := range err.Issues {
		switch issue.Field {
		case "listen_port", "mcp_listen_port", "software_version":
			// Documented fallbacks: listen_port -> install.env/default,
			// mcp_listen_port -> derived, software_version -> unknown.
		default:
			return false
		}
	}
	return true
}

// validateOfflineConfig rejects connector.json files that are invalid for
// reasons other than the documented port fallback.
func validateOfflineConfig(inst *Instance) *CLIError {
	_, cfgErr := config.Load(inst.ConfigPath)
	if cfgErr == nil || portOnlyConfigError(cfgErr) {
		return nil
	}
	return configErr("连接器配置无效："+cfgErr.Error(), "请重新运行：feedstock-connector setup")
}

// rawConfig is a lenient view of connector.json used by info and mcp config,
// which need to report/derive ports even when full config validation fails.
type rawConfig struct {
	fields map[string]json.RawMessage
}

func readRawConfig(inst *Instance) (*rawConfig, *CLIError) {
	info, err := os.Stat(inst.ConfigPath)
	if err != nil || !info.Mode().IsRegular() {
		return nil, configErr("连接器尚未完成 setup（缺少配置文件："+inst.ConfigPath+"）", setupHint())
	}
	raw, err := os.ReadFile(inst.ConfigPath)
	if err != nil {
		return nil, configErr("连接器配置不可读："+inst.ConfigPath, "请检查文件权限，或重新运行：feedstock-connector setup")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, configErr("连接器配置无效（不是有效的 JSON 对象）："+inst.ConfigPath, "请重新运行：feedstock-connector setup")
	}
	return &rawConfig{fields: fields}, nil
}

func (r *rawConfig) rawString(key string) (string, bool) {
	if r == nil {
		return "", false
	}
	value, ok := r.fields[key]
	if !ok {
		return "", false
	}
	var out string
	if err := json.Unmarshal(value, &out); err != nil {
		return "", false
	}
	return out, true
}

func (r *rawConfig) rawInt(key string) (int, bool) {
	if r == nil {
		return 0, false
	}
	value, ok := r.fields[key]
	if !ok {
		return 0, false
	}
	var out int
	if err := json.Unmarshal(value, &out); err != nil {
		return 0, false
	}
	return out, true
}

// rawMCPPort returns the configured mcp_listen_port, if present and not null.
// The raw token is returned for error messages (ports are not secret).
func (r *rawConfig) rawMCPPort() (present bool, value int, validInt bool, token string) {
	if r == nil {
		return false, 0, false, ""
	}
	raw, ok := r.fields["mcp_listen_port"]
	if !ok {
		return false, 0, false, ""
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return false, 0, false, ""
	}
	var out int
	if err := json.Unmarshal(raw, &out); err != nil {
		return true, 0, false, trimmed
	}
	return true, out, true, trimmed
}

// sanitizedCenterURL returns center_url only when it is a valid https URL
// without embedded credentials or control characters; otherwise "".
func (r *rawConfig) sanitizedCenterURL() string {
	raw, ok := r.rawString("center_url")
	if !ok {
		return ""
	}
	if raw == "" || len(raw) > 2048 {
		return ""
	}
	if strings.ContainsAny(raw, "\"'\\ \t\r\n") {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.Hostname() == "" || parsed.User != nil {
		return ""
	}
	return raw
}

func (r *rawConfig) rawCACertFile() string {
	raw, ok := r.rawString("ca_cert_file")
	if !ok {
		return ""
	}
	return raw
}

// mapConfigPath maps a connector.json path (which may use the container /data
// view) to a host path.
func mapConfigPath(inst *Instance, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if inst.Kind == KindContainer {
		if raw == "/data" || strings.HasPrefix(raw, "/data/") {
			rel := strings.TrimPrefix(raw, "/data")
			rel = strings.TrimPrefix(rel, "/")
			host := filepath.Join(inst.DataDir, filepath.FromSlash(rel))
			check, err := filepath.Rel(inst.DataDir, host)
			if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
				return "", fmt.Errorf("连接器部署配置包含越界的数据目录路径")
			}
			return filepath.Clean(host), nil
		}
	}
	if filepath.IsAbs(raw) {
		return filepath.Clean(raw), nil
	}
	return filepath.Join(inst.DataDir, raw), nil
}

// configListenPort resolves the HTTPS listen port from config > install.env >
// platform default (Windows 9045, Linux 9044).
func configListenPort(inst *Instance, raw *rawConfig) int {
	if raw != nil {
		if port, ok := raw.rawInt("listen_port"); ok && port >= 1 && port <= 65535 {
			return port
		}
	}
	if port, ok := parsePortString(inst.ConnectorPort); ok {
		return port
	}
	if inst.Kind == KindWindows {
		return 9045
	}
	return 9044
}

// resolveMCPPort derives the local MCP port: explicit mcp_listen_port, else
// listen_port + 1. Invalid or conflicting explicit values fail with exit 2.
func resolveMCPPort(inst *Instance, raw *rawConfig) (int, *CLIError) {
	listenPort := configListenPort(inst, raw)
	if present, value, validInt, token := raw.rawMCPPort(); present {
		if !validInt {
			// Never echo arbitrary config values in errors.
			return 0, configErr("connector.json 的 mcp_listen_port 无效（必须是 1..65535 的整数）", "请修改为 1..65535 且不等于 listen_port 的整数，或重新运行 feedstock-connector setup。")
		}
		if value < 1 || value > 65535 {
			detail := ""
			if isAllDigits(token) && len(token) <= 10 {
				detail = "：" + token
			}
			return 0, configErr("connector.json 的 mcp_listen_port 必须在 1..65535 之间"+detail, "请修改为 1..65535 且不等于 listen_port 的整数，或重新运行 feedstock-connector setup。")
		}
		if value == listenPort {
			return 0, configErr(fmt.Sprintf("connector.json 的 mcp_listen_port 不能与 listen_port 相同（%d）", listenPort), "请修改为不同的端口（默认 listen_port + 1），或重新运行 feedstock-connector setup。")
		}
		return value, nil
	}
	if listenPort >= 1 && listenPort < 65535 {
		return listenPort + 1, nil
	}
	return 0, configErr(fmt.Sprintf("无法从 connector.json 推导 MCP 端口（listen_port=%d 时 listen_port + 1 超出 1..65535）", listenPort), "请在 connector.json 设置 mcp_listen_port（1..65535），或重新运行 feedstock-connector setup。")
}

func isAllDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// readPATFile reads and strictly validates the connector PAT file. Symlinks are
// followed; the final target must be a readable regular file containing a
// single token without whitespace or control characters, at most 4096 bytes.
func readPATFile(path string) (string, *CLIError) {
	info, err := os.Stat(path)
	if err != nil {
		return "", configErr("未找到可用的 PAT 文件："+path, "请先完成配置（feedstock-connector setup），或检查数据目录下的 secrets/pat.txt。")
	}
	if !info.Mode().IsRegular() {
		return "", configErr("未找到可用的 PAT 文件（不是普通文件）："+path, "请先完成配置（feedstock-connector setup），或检查数据目录下的 secrets/pat.txt。")
	}
	if info.Size() > 8192 {
		return "", configErr("PAT 文件内容无效（文件过大）："+path, "请重新完成配置：feedstock-connector setup")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", configErr("PAT 文件不可读："+path, "请检查文件权限，或重新完成配置：feedstock-connector setup")
	}
	if !utf8.Valid(raw) {
		return "", configErr("PAT 文件内容无效（不是有效的 UTF-8）："+path, "请重新完成配置：feedstock-connector setup")
	}
	pat := strings.TrimSpace(string(raw))
	if pat == "" {
		return "", configErr("PAT 文件内容为空："+path, "请先完成配置（feedstock-connector setup），或检查数据目录下的 secrets/pat.txt。")
	}
	for _, r := range pat {
		if unicode.IsSpace(r) || r <= 0x1f || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return "", configErr("PAT 文件内容无效（应为单个不含空白或控制字符的令牌）："+path, "请重新完成配置：feedstock-connector setup")
		}
	}
	if len(pat) > 4096 {
		return "", configErr("PAT 文件内容无效（令牌超过 4096 字节）："+path, "请重新完成配置：feedstock-connector setup")
	}
	return pat, nil
}

// caFingerprint returns the lowercase hex SHA-256 of the first certificate DER
// in a PEM file.
func caFingerprint(path string) (string, bool) {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 || len(raw) > 4*1024*1024 {
		return "", false
	}
	rest := raw
	for {
		block, remaining := pem.Decode(rest)
		if block == nil {
			return "", false
		}
		if block.Type == "CERTIFICATE" {
			if len(block.Bytes) < 64 {
				return "", false
			}
			sum := sha256.Sum256(block.Bytes)
			return hex.EncodeToString(sum[:]), true
		}
		rest = remaining
	}
}

// caFileForInstance returns the host path and fingerprint of the configured CA
// file when it is present and readable; otherwise empty strings.
func caFileForInstance(inst *Instance, raw *rawConfig) (string, string) {
	rawCA := raw.rawCACertFile()
	if rawCA == "" {
		return "", ""
	}
	hostPath, err := mapConfigPath(inst, rawCA)
	if err != nil || hostPath == "" {
		return "", ""
	}
	info, statErr := os.Stat(hostPath)
	if statErr != nil || !info.Mode().IsRegular() {
		return "", ""
	}
	if _, readErr := os.ReadFile(hostPath); readErr != nil {
		return "", ""
	}
	fp, ok := caFingerprint(hostPath)
	if !ok {
		fp = ""
	}
	return hostPath, fp
}

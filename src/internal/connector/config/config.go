// Package config loads and validates connector.json.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	DefaultHeartbeatIntervalMS = 15000
	MaxHeartbeatIntervalMS     = 3600000
	MaxConfigURLLength         = 2048
	MaxSoftwareVersionLength   = 128
)

var (
	uuidPattern       = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	credentialPattern = regexp.MustCompile(`^fsc_[A-Za-z0-9_-]+$`)
)

// Issue is one configuration validation error. Values from the config are never included.
type Issue struct {
	Field   string
	Message string
}

// Error is returned when a connector configuration is invalid.
type Error struct {
	Issues []Issue
}

func (e *Error) Error() string {
	parts := make([]string, 0, len(e.Issues))
	for _, issue := range e.Issues {
		if issue.Field == "" {
			parts = append(parts, issue.Message)
		} else {
			parts = append(parts, issue.Field+": "+issue.Message)
		}
	}
	return "invalid connector configuration: " + strings.Join(parts, "; ")
}

// Config is the normalized connector configuration.
type Config struct {
	ConnectorID         string
	Credential          string
	CenterURL           string
	CACertFile          string
	ListenHost          string
	ListenPort          int
	MCPListenPort       int
	TLSCertFile         string
	TLSKeyFile          string
	PublicFetchOrigin   string
	ExternalIP          string
	ExtraSANs           []string
	LocalAPIURL         string
	StorageDir          string
	AllowedOrigins      []string
	SoftwareVersion     string
	HeartbeatIntervalMS int
}

// DeriveMCPListenPort returns listenPort + 1 when representable.
func DeriveMCPListenPort(listenPort int) (int, bool) {
	if listenPort < 1 || listenPort >= 65535 {
		return 0, false
	}
	return listenPort + 1, true
}

type reader struct {
	fields map[string]json.RawMessage
	issues []Issue
}

func (r *reader) present(key string) bool {
	_, ok := r.fields[key]
	return ok
}

func (r *reader) raw(key string) (json.RawMessage, bool) {
	value, ok := r.fields[key]
	if !ok {
		return nil, false
	}
	if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		r.issues = append(r.issues, Issue{Field: key, Message: "must not be null"})
		return nil, false
	}
	return value, true
}

func (r *reader) stringField(key string) *string {
	value, ok := r.raw(key)
	if !ok {
		return nil
	}
	var out string
	if err := json.Unmarshal(value, &out); err != nil {
		r.issues = append(r.issues, Issue{Field: key, Message: "must be a string"})
		return nil
	}
	return &out
}

func (r *reader) intField(key string) *int {
	value, ok := r.raw(key)
	if !ok {
		return nil
	}
	var out int
	if err := json.Unmarshal(value, &out); err != nil {
		r.issues = append(r.issues, Issue{Field: key, Message: "must be an integer"})
		return nil
	}
	return &out
}

func (r *reader) stringSliceField(key string) *[]string {
	value, ok := r.raw(key)
	if !ok {
		return nil
	}
	var out []string
	if err := json.Unmarshal(value, &out); err != nil {
		r.issues = append(r.issues, Issue{Field: key, Message: "must be an array of strings"})
		return nil
	}
	return &out
}

func codePointLength(value string) int {
	return utf8.RuneCountInString(value)
}

func validateHTTPSURL(raw string, field string, allowCredentials bool) (string, bool) {
	if raw == "" {
		return "", false
	}
	if len(raw) > MaxConfigURLLength {
		return "", false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.Hostname() == "" {
		return "", false
	}
	if parsed.User != nil && !allowCredentials {
		return "", false
	}
	return raw, true
}

func validateHTTPSOrigin(raw string, field string) (string, bool) {
	if _, ok := validateHTTPSURL(raw, field, false); !ok {
		return "", false
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", false
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false
	}
	return parsed.Scheme + "://" + parsed.Host, true
}

func validateHTTPOrigin(raw string) (string, bool) {
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.Hostname() == "" {
		return "", false
	}
	if parsed.User != nil {
		return "", false
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", false
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false
	}
	return parsed.Scheme + "://" + parsed.Host, true
}

func validatePath(raw string) bool {
	return raw != "" && !strings.ContainsRune(raw, 0) && codePointLength(raw) <= 4096
}

func resolvePath(raw, baseDir string) string {
	if filepath.IsAbs(raw) {
		return filepath.Clean(raw)
	}
	return filepath.Join(baseDir, raw)
}

// Parse validates a raw JSON object. baseDir is used to resolve relative file paths.
func Parse(raw []byte, baseDir string) (*Config, *Error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var fields map[string]json.RawMessage
	if err := decoder.Decode(&fields); err != nil || fields == nil {
		return nil, &Error{Issues: []Issue{{Field: "config", Message: "must be a JSON object"}}}
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, &Error{Issues: []Issue{{Field: "config", Message: "must contain one JSON object"}}}
	}

	allowed := map[string]struct{}{
		"connector_id": {}, "credential": {}, "center_url": {}, "ca_cert_file": {},
		"listen_host": {}, "listen_port": {}, "mcp_listen_port": {}, "tls_cert_file": {},
		"tls_key_file": {}, "public_fetch_origin": {}, "external_ip": {}, "extra_sans": {},
		"local_api_url": {}, "storage_dir": {}, "allowed_origins": {}, "software_version": {},
		"heartbeat_interval_ms": {},
	}
	r := &reader{fields: fields}
	for key := range fields {
		if _, ok := allowed[key]; !ok {
			r.issues = append(r.issues, Issue{Field: key, Message: "unknown field"})
		}
	}

	connectorID := r.stringField("connector_id")
	if connectorID == nil {
		if !r.present("connector_id") {
			r.issues = append(r.issues, Issue{Field: "connector_id", Message: "is required"})
		}
	} else if !uuidPattern.MatchString(*connectorID) {
		r.issues = append(r.issues, Issue{Field: "connector_id", Message: "must be a UUID string"})
	}

	credential := r.stringField("credential")
	if credential == nil {
		if !r.present("credential") {
			r.issues = append(r.issues, Issue{Field: "credential", Message: "is required"})
		}
	} else if *credential == "" || len(*credential) > 512 || !credentialPattern.MatchString(*credential) {
		r.issues = append(r.issues, Issue{Field: "credential", Message: "must be a connector credential (fsc_...)"})
	}

	centerURL := r.stringField("center_url")
	if centerURL == nil {
		if !r.present("center_url") {
			r.issues = append(r.issues, Issue{Field: "center_url", Message: "is required"})
		}
	} else if _, ok := validateHTTPSURL(*centerURL, "center_url", false); !ok {
		r.issues = append(r.issues, Issue{Field: "center_url", Message: "must be a non-empty https URL"})
	}

	publicOrigin := r.stringField("public_fetch_origin")
	if publicOrigin == nil {
		if !r.present("public_fetch_origin") {
			r.issues = append(r.issues, Issue{Field: "public_fetch_origin", Message: "is required"})
		}
	} else if _, ok := validateHTTPSOrigin(*publicOrigin, "public_fetch_origin"); !ok {
		r.issues = append(r.issues, Issue{Field: "public_fetch_origin", Message: "must be an https origin"})
	}

	externalIP := "127.0.0.1"
	if value := r.stringField("external_ip"); value != nil {
		if host, ok := NormalizeHost(*value); !ok || host.Kind != "ip" {
			r.issues = append(r.issues, Issue{Field: "external_ip", Message: "must be an IPv4 or IPv6 literal"})
		} else {
			externalIP = host.Value
		}
	}

	var extraSANs []string
	if values := r.stringSliceField("extra_sans"); values != nil {
		for index, entry := range *values {
			field := fmt.Sprintf("extra_sans[%d]", index)
			kind := ""
			hostValue := ""
			switch {
			case strings.HasPrefix(entry, "dns:"):
				kind, hostValue = "dns", strings.TrimPrefix(entry, "dns:")
			case strings.HasPrefix(entry, "ip:"):
				kind, hostValue = "ip", strings.TrimPrefix(entry, "ip:")
			}
			host, ok := NormalizeHost(hostValue)
			if kind == "" || !ok || host.Kind != kind {
				r.issues = append(r.issues, Issue{Field: field, Message: "must be a dns:<host> or ip:<literal> SAN entry"})
				continue
			}
			extraSANs = append(extraSANs, host.SAN)
		}
	}

	caCertFile := ""
	if value := r.stringField("ca_cert_file"); value != nil {
		if !validatePath(*value) {
			r.issues = append(r.issues, Issue{Field: "ca_cert_file", Message: "must be a non-empty path"})
		} else {
			caCertFile = resolvePath(*value, baseDir)
		}
	}

	tlsCert := r.stringField("tls_cert_file")
	if tlsCert == nil {
		if !r.present("tls_cert_file") {
			r.issues = append(r.issues, Issue{Field: "tls_cert_file", Message: "is required"})
		}
	} else if !validatePath(*tlsCert) {
		r.issues = append(r.issues, Issue{Field: "tls_cert_file", Message: "must be a non-empty path"})
	}
	tlsKey := r.stringField("tls_key_file")
	if tlsKey == nil {
		if !r.present("tls_key_file") {
			r.issues = append(r.issues, Issue{Field: "tls_key_file", Message: "is required"})
		}
	} else if !validatePath(*tlsKey) {
		r.issues = append(r.issues, Issue{Field: "tls_key_file", Message: "must be a non-empty path"})
	}
	storage := r.stringField("storage_dir")
	if storage == nil {
		if !r.present("storage_dir") {
			r.issues = append(r.issues, Issue{Field: "storage_dir", Message: "is required"})
		}
	} else if !validatePath(*storage) {
		r.issues = append(r.issues, Issue{Field: "storage_dir", Message: "must be a non-empty path"})
	}

	listenHost := r.stringField("listen_host")
	if listenHost == nil {
		if !r.present("listen_host") {
			r.issues = append(r.issues, Issue{Field: "listen_host", Message: "is required"})
		}
	} else if *listenHost == "" || strings.ContainsRune(*listenHost, 0) || len(*listenHost) > 255 {
		r.issues = append(r.issues, Issue{Field: "listen_host", Message: "must be a non-empty host or IP address"})
	}

	listenPort := r.intField("listen_port")
	if listenPort == nil {
		if !r.present("listen_port") {
			r.issues = append(r.issues, Issue{Field: "listen_port", Message: "is required"})
		}
	} else if *listenPort < 1 || *listenPort > 65535 {
		r.issues = append(r.issues, Issue{Field: "listen_port", Message: "must be between 1 and 65535"})
	}

	mcpPort := 0
	if value := r.intField("mcp_listen_port"); value != nil {
		if *value < 1 || *value > 65535 {
			r.issues = append(r.issues, Issue{Field: "mcp_listen_port", Message: "must be between 1 and 65535"})
		} else if listenPort != nil && *value == *listenPort {
			r.issues = append(r.issues, Issue{Field: "mcp_listen_port", Message: "must not equal listen_port"})
		} else {
			mcpPort = *value
		}
	} else if listenPort != nil {
		derived, ok := DeriveMCPListenPort(*listenPort)
		if !ok {
			r.issues = append(r.issues, Issue{Field: "mcp_listen_port", Message: "must be set explicitly when listen_port + 1 exceeds 65535"})
		} else {
			mcpPort = derived
		}
	}

	localAPIURL := ""
	if value := r.stringField("local_api_url"); value != nil {
		if _, ok := validateHTTPSURL(*value, "local_api_url", false); !ok {
			r.issues = append(r.issues, Issue{Field: "local_api_url", Message: "must be a non-empty https URL"})
		} else {
			localAPIURL = *value
		}
	} else if listenPort != nil {
		localAPIURL = fmt.Sprintf("https://127.0.0.1:%d", *listenPort)
	}

	var allowedOrigins []string
	if values := r.stringSliceField("allowed_origins"); values != nil {
		for index, entry := range *values {
			origin, ok := validateHTTPOrigin(entry)
			if !ok {
				r.issues = append(r.issues, Issue{Field: fmt.Sprintf("allowed_origins[%d]", index), Message: "must be an http(s) origin"})
				continue
			}
			allowedOrigins = append(allowedOrigins, origin)
		}
	}

	softwareVersion := r.stringField("software_version")
	if softwareVersion == nil {
		if !r.present("software_version") {
			r.issues = append(r.issues, Issue{Field: "software_version", Message: "is required"})
		}
	} else if *softwareVersion == "" || codePointLength(*softwareVersion) > MaxSoftwareVersionLength || strings.ContainsAny(*softwareVersion, "\x00\x01\x02\x03\x04\x05\x06\x07\x08\x09\x0a\x0b\x0c\x0d\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c\x1d\x1e\x1f\x7f") {
		r.issues = append(r.issues, Issue{Field: "software_version", Message: "must be a non-empty printable string"})
	}

	heartbeat := DefaultHeartbeatIntervalMS
	if value := r.intField("heartbeat_interval_ms"); value != nil {
		if *value < 1 || *value > MaxHeartbeatIntervalMS {
			r.issues = append(r.issues, Issue{Field: "heartbeat_interval_ms", Message: fmt.Sprintf("must be an integer between 1 and %d", MaxHeartbeatIntervalMS)})
		} else {
			heartbeat = *value
		}
	}

	if len(r.issues) > 0 {
		return nil, &Error{Issues: r.issues}
	}
	return &Config{
		ConnectorID:         *connectorID,
		Credential:          *credential,
		CenterURL:           *centerURL,
		CACertFile:          caCertFile,
		ListenHost:          *listenHost,
		ListenPort:          *listenPort,
		MCPListenPort:       mcpPort,
		TLSCertFile:         resolvePath(*tlsCert, baseDir),
		TLSKeyFile:          resolvePath(*tlsKey, baseDir),
		PublicFetchOrigin:   *publicOrigin,
		ExternalIP:          externalIP,
		ExtraSANs:           extraSANs,
		LocalAPIURL:         localAPIURL,
		StorageDir:          resolvePath(*storage, baseDir),
		AllowedOrigins:      allowedOrigins,
		SoftwareVersion:     *softwareVersion,
		HeartbeatIntervalMS: heartbeat,
	}, nil
}

// Load reads and validates a connector.json file. Relative paths resolve against its directory.
func Load(path string) (*Config, *Error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, &Error{Issues: []Issue{{Field: "config", Message: "configuration file is missing or unreadable"}}}
	}
	raw, err := os.ReadFile(absolute)
	if err != nil {
		return nil, &Error{Issues: []Issue{{Field: "config", Message: "configuration file is missing or unreadable"}}}
	}
	cfg, configErr := Parse(raw, filepath.Dir(absolute))
	if configErr != nil {
		return nil, configErr
	}
	return cfg, nil
}

// IsNotExist is a helper for callers checking whether a config file is absent.
func IsNotExist(err error) bool {
	return errors.Is(err, os.ErrNotExist)
}

package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validValues() map[string]any {
	return map[string]any{
		"connector_id":          "11111111-2222-4333-8444-555555555555",
		"credential":            "fsc_test_credential_0123456789",
		"center_url":            "https://localhost:8443",
		"ca_cert_file":          "/abs/ca.crt",
		"listen_host":           "0.0.0.0",
		"listen_port":           9443,
		"tls_cert_file":         "/abs/connector.crt",
		"tls_key_file":          "/abs/connector.key",
		"public_fetch_origin":   "https://127.0.0.1:9443",
		"external_ip":           "127.0.0.1",
		"extra_sans":            []string{},
		"local_api_url":         "https://127.0.0.1:9443",
		"storage_dir":           "/abs/storage",
		"allowed_origins":       []string{"https://localhost:8443"},
		"software_version":      "0.1.0",
		"heartbeat_interval_ms": 15000,
	}
}

func validJSON(overrides map[string]any) []byte {
	values := validValues()
	for key, value := range overrides {
		values[key] = value
	}
	data, err := json.Marshal(values)
	if err != nil {
		panic(err)
	}
	return data
}

func TestValidConfigAndDefaults(t *testing.T) {
	cfg, err := Parse(validJSON(nil), "/srv/connector")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.ConnectorID != "11111111-2222-4333-8444-555555555555" || cfg.ListenPort != 9443 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.MCPListenPort != 9444 {
		t.Fatalf("mcp port = %d, want 9444", cfg.MCPListenPort)
	}
	if cfg.HeartbeatIntervalMS != 15000 || cfg.ExternalIP != "127.0.0.1" {
		t.Fatalf("defaults not applied: %+v", cfg)
	}

	values := validValues()
	delete(values, "local_api_url")
	delete(values, "heartbeat_interval_ms")
	delete(values, "allowed_origins")
	delete(values, "ca_cert_file")
	delete(values, "external_ip")
	delete(values, "extra_sans")
	raw, marshalErr := json.Marshal(values)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	cfg, err = Parse(raw, "/srv/connector")
	if err != nil {
		t.Fatalf("Parse defaults: %v", err)
	}
	if cfg.LocalAPIURL != "https://127.0.0.1:9443" || cfg.HeartbeatIntervalMS != 15000 ||
		cfg.ExternalIP != "127.0.0.1" || len(cfg.AllowedOrigins) != 0 || cfg.CACertFile != "" {
		t.Fatalf("defaults not applied: %+v", cfg)
	}
}

func TestUnknownFieldIsRejected(t *testing.T) {
	_, err := Parse(validJSON(map[string]any{"centr_url": "https://localhost:8443", "unused": "x"}), "/srv")
	if err == nil {
		t.Fatal("expected error")
	}
	fields := map[string]bool{}
	for _, issue := range err.Issues {
		fields[issue.Field] = true
	}
	if !fields["centr_url"] || !fields["unused"] {
		t.Fatalf("unknown fields not reported: %+v", err.Issues)
	}
}

func TestInvalidURLsAndPorts(t *testing.T) {
	cases := []struct {
		key   string
		value any
		field string
	}{
		{"center_url", "http://localhost:8443", "center_url"},
		{"center_url", "not a url", "center_url"},
		{"public_fetch_origin", "https://127.0.0.1:9443/v1/files/content", "public_fetch_origin"},
		{"external_ip", "not-an-ip", "external_ip"},
		{"extra_sans", []string{"connector.example.test"}, "extra_sans[0]"},
		{"local_api_url", "http://127.0.0.1:9443", "local_api_url"},
		{"listen_port", 0, "listen_port"},
		{"listen_port", "9443", "listen_port"},
		{"mcp_listen_port", 9443, "mcp_listen_port"},
		{"heartbeat_interval_ms", 0, "heartbeat_interval_ms"},
		{"allowed_origins", []string{"https://localhost:8443/path"}, "allowed_origins[0]"},
		{"software_version", strings.Repeat("v", 129), "software_version"},
	}
	for _, tc := range cases {
		_, err := Parse(validJSON(map[string]any{tc.key: tc.value}), "/srv")
		if err == nil {
			t.Errorf("Parse accepted invalid %s=%v", tc.key, tc.value)
			continue
		}
		if !hasIssue(err, tc.field) {
			t.Errorf("Parse(%s): missing issue, got %+v", tc.key, err.Issues)
		}
	}
}

func hasIssue(err *Error, field string) bool {
	for _, issue := range err.Issues {
		if issue.Field == field {
			return true
		}
	}
	return false
}

func TestRelativePathsResolveAgainstBaseDir(t *testing.T) {
	cfg, err := Parse(validJSON(map[string]any{
		"ca_cert_file":  "certs/ca.crt",
		"tls_cert_file": "certs/connector.crt",
		"tls_key_file":  "certs/connector.key",
		"storage_dir":   "data/storage",
	}), "/srv/feedstock/connector")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.CACertFile != "/srv/feedstock/connector/certs/ca.crt" {
		t.Errorf("ca path = %s", cfg.CACertFile)
	}
	if cfg.TLSCertFile != "/srv/feedstock/connector/certs/connector.crt" {
		t.Errorf("tls cert path = %s", cfg.TLSCertFile)
	}
	if cfg.StorageDir != "/srv/feedstock/connector/data/storage" {
		t.Errorf("storage path = %s", cfg.StorageDir)
	}
}

func TestLoadAndMalformedJSONDoesNotLeakCredential(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "connector.json")
	if err := os.WriteFile(path, []byte(`{"credential":"fsc_secret_should_not_leak",`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "fsc_secret_should_not_leak") {
		t.Fatalf("error leaked credential: %v", err)
	}
	if _, err := Load(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing config should fail")
	}
}

func TestExampleConfigIsValid(t *testing.T) {
	raw, err := os.ReadFile("../../../connector/config.example.json")
	if err != nil {
		t.Fatal(err)
	}
	cfg, parseErr := Parse(raw, "/srv/connector")
	if parseErr != nil {
		t.Fatalf("example config invalid: %v", parseErr)
	}
	if cfg.ListenPort != 9044 || cfg.MCPListenPort != 9045 || cfg.HeartbeatIntervalMS != 15000 {
		t.Fatalf("unexpected example defaults: %+v", cfg)
	}
}

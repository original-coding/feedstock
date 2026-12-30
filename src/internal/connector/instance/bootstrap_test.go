package instance

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBootstrapSetupFirstInstall(t *testing.T) {
	home := t.TempDir()
	base := t.TempDir()
	dataDir := filepath.Join(base, "install", "data")
	env := baseTestEnv(t, home, "FEEDSTOCK_CONNECTOR_BOOTSTRAP=1")
	var calls []SetupRequest
	opts := Options{
		Env: env,
		Setup: func(_ context.Context, req SetupRequest) int {
			calls = append(calls, req)
			return 0
		},
	}
	args := []string{
		"setup",
		"--install-dir", dataDir,
		"--listen-port", "19999",
		"--mcp-port", "20005",
		"--no-install-system-ca",
		"--non-interactive",
		"--center-url", "https://center.example:8443",
	}
	res := runCLIWith(t, opts, args...)
	if res.Code != 0 {
		t.Fatalf("bootstrap setup first install: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if len(calls) != 1 {
		t.Fatalf("setup hook calls = %d", len(calls))
	}
	got := strings.Join(calls[0].Args, "|")
	want := "--install-dir|" + dataDir + "|--listen-port|19999|--mcp-port|20005|--no-install-system-ca|--non-interactive|--center-url|https://center.example:8443"
	if got != want {
		t.Errorf("bootstrap args = %q, want %q", got, want)
	}
	if calls[0].Instance != nil {
		t.Errorf("bootstrap setup should not resolve an instance")
	}

	// Non-setup commands still require a valid instance even with bootstrap set.
	res = runCLIWith(t, opts, "status")
	if res.Code != 2 || res.Out != "" {
		t.Errorf("bootstrap status without install: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
}

func TestBootstrapSetupHelpAndHiddenEntry(t *testing.T) {
	home := t.TempDir()
	env := baseTestEnv(t, home, "FEEDSTOCK_CONNECTOR_BOOTSTRAP=1")
	opts := Options{Env: env}

	// Bootstrap setup --help shows the full setup options via default wiring.
	res := runCLIWith(t, opts, "setup", "--help")
	if res.Code != 0 {
		t.Fatalf("bootstrap setup --help: code=%d err=%q", res.Code, res.Err)
	}
	for _, want := range []string{"--install-dir", "--listen-port", "--mcp-port", "--ca-fingerprint", "--non-interactive"} {
		if !strings.Contains(res.Out, want) {
			t.Errorf("bootstrap setup help missing %q:\n%s", want, res.Out)
		}
	}

	// Hidden __setup entry works without the bootstrap environment.
	var calls []SetupRequest
	hookOpts := Options{
		Env: baseTestEnv(t, home),
		Setup: func(_ context.Context, req SetupRequest) int {
			calls = append(calls, req)
			return 0
		},
	}
	base := t.TempDir()
	dataDir := filepath.Join(base, "install", "data")
	res = runCLIWith(t, hookOpts, "__setup", "--install-dir", dataDir, "--listen-port", "19999", "--mcp-port", "20005", "--no-install-system-ca", "--non-interactive")
	if res.Code != 0 || len(calls) != 1 {
		t.Fatalf("__setup: code=%d calls=%d err=%q", res.Code, len(calls), res.Err)
	}
	if !strings.Contains(strings.Join(calls[0].Args, "|"), "--install-dir|"+dataDir) {
		t.Errorf("__setup args = %v", calls[0].Args)
	}
	// __setup --help uses default wiring full help.
	res = runCLIWith(t, Options{Env: baseTestEnv(t, home)}, "__setup", "--help")
	if res.Code != 0 || !strings.Contains(res.Out, "--install-dir") || !strings.Contains(res.Out, "--ca-fingerprint") {
		t.Errorf("__setup --help: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
}

func TestBootstrapSyncsMCPPortAndWritesHostLayout(t *testing.T) {
	home := t.TempDir()
	base := t.TempDir()
	installDir := filepath.Join(base, "install")
	dataDir := filepath.Join(installDir, "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(installDir, "install.env"),
		"INSTALL_FORMAT=1\nINSTALL_KIND=standalone\nINSTALL_DIR="+installDir+"\nCONNECTOR_DATA_DIR="+dataDir+"\nCONNECTOR_PORT=19999\n", 0o644)
	env := baseTestEnv(t, home, "FEEDSTOCK_CONNECTOR_BOOTSTRAP=1")
	// In bootstrap mode Instance is nil, so the hook writes connector.json using
	// the --install-dir argument it received.
	calls := 0
	opts := Options{
		Env: env,
		Setup: func(_ context.Context, req SetupRequest) int {
			calls++
			cfg := defaultConfigMap(19999)
			cfg["mcp_listen_port"] = 20005
			raw, _ := json.MarshalIndent(cfg, "", "  ")
			if err := os.WriteFile(filepath.Join(dataDir, "connector.json"), raw, 0o600); err != nil {
				t.Errorf("write connector.json: %v", err)
				return 1
			}
			return 0
		},
	}
	res := runCLIWith(t, opts, "setup", "--install-dir", dataDir, "--listen-port", "19999", "--mcp-port", "20005", "--no-install-system-ca", "--non-interactive")
	if res.Code != 0 || calls != 1 {
		t.Fatalf("bootstrap setup: code=%d calls=%d out=%q err=%q", res.Code, calls, res.Out, res.Err)
	}
	envRaw, _ := os.ReadFile(filepath.Join(installDir, "install.env"))
	if !strings.Contains(string(envRaw), "MCP_PORT=20005") {
		t.Errorf("bootstrap did not sync MCP_PORT:\n%s", envRaw)
	}
}

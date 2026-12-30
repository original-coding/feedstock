package instance

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeServeTLS(t *testing.T, dataDir string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	writeTestFile(t, filepath.Join(dataDir, "secrets", "tls.crt"), string(certPEM), 0o600)
	writeTestFile(t, filepath.Join(dataDir, "secrets", "tls.key"), string(keyPEM), 0o600)
	writeTestFile(t, filepath.Join(dataDir, "secrets", "ca.crt"), string(certPEM), 0o600)
}

func TestServeHelpAndConfigErrors(t *testing.T) {
	home := t.TempDir()
	opts := Options{Env: baseTestEnv(t, home), Version: "1.2.3-abc123456"}

	res := runCLIWith(t, opts, "serve", "--help")
	if res.Code != 0 || !strings.Contains(res.Out, "用法: feedstock-connector serve --config") {
		t.Errorf("serve --help: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	res = runCLIWith(t, opts, "help", "serve")
	if res.Code != 0 || !strings.Contains(res.Out, "feedstock-connector serve --config") {
		t.Errorf("help serve: code=%d out=%q", res.Code, res.Out)
	}
	res = runCLIWith(t, opts, "serve", "--version")
	if res.Code != 0 || res.Out != "feedstock-connector 1.2.3-abc123456\n" {
		t.Errorf("serve --version: code=%d out=%q", res.Code, res.Out)
	}
	for _, args := range [][]string{{"serve"}, {"serve", "--config"}, {"serve", "--config="}, {"serve", "extra"}, {"serve", "--bogus"}} {
		res := runCLIWith(t, opts, args...)
		if res.Code != 2 || res.Out != "" {
			t.Errorf("serve %v: code=%d out=%q err=%q", args, res.Code, res.Out, res.Err)
		}
	}
	res = runCLIWith(t, opts, "serve", "--config", filepath.Join(t.TempDir(), "missing.json"))
	if res.Code != 2 || !strings.Contains(res.Err, "配置") {
		t.Errorf("serve missing config: code=%d err=%q", res.Code, res.Err)
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	writeTestFile(t, bad, `{"center_url":"https://user:secretpw@center.example","credential":"fsc_should_not_leak"}`, 0o600)
	res = runCLIWith(t, opts, "serve", "--config", bad)
	if res.Code != 2 || strings.Contains(res.Out+res.Err, "secretpw") || strings.Contains(res.Out+res.Err, "fsc_should_not_leak") {
		t.Errorf("serve invalid config: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
}

func TestServeForegroundStartsAndStops(t *testing.T) {
	home := t.TempDir()
	listenPort := freePort(t)
	mcpPort := freePort(t)
	for mcpPort == listenPort {
		mcpPort = freePort(t)
	}
	base := t.TempDir()
	root := filepath.Join(base, "install")
	fixture := newInstallAt(t, root, installSpec{listenPort: listenPort, mcpPort: mcpPort})
	writeServeTLS(t, fixture.DataDir)
	cfg := defaultConfigMap(listenPort)
	cfg["mcp_listen_port"] = mcpPort
	cfg["center_url"] = "https://127.0.0.1:1"
	cfg["ca_cert_file"] = "secrets/ca.crt"
	rawCfg, _ := jsonMarshalIndent(cfg)
	writeTestFile(t, fixture.ConfigPath, string(rawCfg), 0o600)

	var out, errBuf syncBuffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, []string{"serve", "--config", fixture.ConfigPath}, Options{
			Env:         baseTestEnv(t, home),
			Version:     "9.9.9-abc123456",
			IO:          IO{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errBuf},
			StdinIsTTY:  boolPtr(false),
			StdoutIsTTY: boolPtr(false),
		})
	}()
	// Wait for the HTTPS listener (and MCP listener) to accept connections.
	deadline := time.Now().Add(10 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		if probeTCP("127.0.0.1", listenPort) && probeTCP("127.0.0.1", mcpPort) {
			ready = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		cancel()
		<-done
		t.Fatalf("serve did not open listeners; stdout=%s stderr=%s", out.String(), errBuf.String())
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("serve exit code = %d, stderr=%s", code, errBuf.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("serve did not stop after context cancellation")
	}
	logs := out.String()
	for _, want := range []string{"connector listening", "connector started", "connector stopping", "connector stopped"} {
		if !strings.Contains(logs, want) {
			t.Errorf("serve logs missing %q:\n%s", want, logs)
		}
	}
	for _, secret := range []string{"fspat_test_pat_0123456789", "fsc_test_credential_0123456789"} {
		if strings.Contains(logs+errBuf.String(), secret) {
			t.Errorf("serve logs leaked secret")
		}
	}
	// Listeners are closed after shutdown.
	time.Sleep(100 * time.Millisecond)
	if probeTCP("127.0.0.1", listenPort) {
		t.Errorf("HTTPS listener still open after serve stop")
	}
}

func boolPtr(v bool) *bool { return &v }

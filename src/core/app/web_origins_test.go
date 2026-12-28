package app

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeOriginTestCert(t *testing.T, dns []string, ips []net.IP) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "origin-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     dns,
		IPAddresses:  ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	path := filepath.Join(t.TempDir(), "center.crt")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	return path
}

func TestDeriveWebOriginsFromCertificate(t *testing.T) {
	certPath := writeOriginTestCert(t,
		[]string{"localhost", "center.feedstock.internal", "*.wildcard.test"},
		[]net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("10.10.0.5"), net.ParseIP("2001:db8::1")},
	)
	cfg := &Config{WebOrigin: "https://localhost:9043", TLSCertFile: certPath}
	if err := cfg.DeriveWebOriginsFromCertificate(); err != nil {
		t.Fatalf("derive origins: %v", err)
	}
	want := []string{
		"https://localhost:9043",
		"https://center.feedstock.internal:9043",
		"https://127.0.0.1:9043",
		"https://10.10.0.5:9043",
		"https://[2001:db8::1]:9043",
	}
	if len(cfg.WebOrigins) != len(want) {
		t.Fatalf("WebOrigins=%v want %v", cfg.WebOrigins, want)
	}
	for i := range want {
		if cfg.WebOrigins[i] != want[i] {
			t.Errorf("WebOrigins[%d]=%q want %q (all=%v)", i, cfg.WebOrigins[i], want[i], cfg.WebOrigins)
		}
	}
	for _, origin := range want {
		if !cfg.IsAllowedWebOrigin(origin) {
			t.Errorf("IsAllowedWebOrigin(%q)=false, want true", origin)
		}
	}
	if cfg.IsAllowedWebOrigin("https://evil.example:9043") {
		t.Error("evil origin must not be allowed")
	}
}

func TestDeriveWebOriginsRequiresReadableCertificate(t *testing.T) {
	cfg := &Config{WebOrigin: "https://localhost:9043", TLSCertFile: filepath.Join(t.TempDir(), "missing.crt")}
	if err := cfg.DeriveWebOriginsFromCertificate(); err == nil {
		t.Fatal("expected error for missing TLS certificate")
	}
}

func TestAllowedWebOriginsFallsBackToPrimary(t *testing.T) {
	cfg := &Config{WebOrigin: "https://localhost:9043"}
	if got := cfg.AllowedWebOrigins(); len(got) != 1 || got[0] != cfg.WebOrigin {
		t.Fatalf("AllowedWebOrigins=%v want [%s]", got, cfg.WebOrigin)
	}
	if !cfg.IsAllowedWebOrigin(cfg.WebOrigin) {
		t.Fatal("primary origin should be allowed")
	}
}

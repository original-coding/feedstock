package setup

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateInstallEnvTrustPreservesFormat(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "install.env")
	content := "\xEF\xBB\xBFINSTALL_FORMAT=1\r\nINSTALL_KIND=standalone\r\nCA_TRUST_STATE=missing\r\nCA_TRUST_STORE=old-store\r\nGLOBAL_CLI_PATH=/usr/local/bin/feedstock-connector\r\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write install.env: %v", err)
	}
	store := "/usr/local/share/ca-certificates/feedstock-connector-ca.crt"
	if err := updateInstallEnvTrust(path, "installed", store); err != nil {
		t.Fatalf("updateInstallEnvTrust: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("UTF-8 BOM not preserved")
	}
	text := string(data)
	if !strings.Contains(text, "\r\n") {
		t.Fatalf("CRLF line endings not preserved: %q", text)
	}
	for _, want := range []string{
		"INSTALL_FORMAT=1\r\n", "INSTALL_KIND=standalone\r\n",
		"CA_TRUST_STATE=installed\r\n", "CA_TRUST_STORE=" + store + "\r\n",
		"GLOBAL_CLI_PATH=/usr/local/bin/feedstock-connector\r\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("updated file missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "CA_TRUST_STATE=missing") || strings.Contains(text, "CA_TRUST_STORE=old-store") {
		t.Fatalf("old values not replaced:\n%s", text)
	}
	if mode := modeOf(t, path); mode != 0o600 {
		t.Fatalf("mode = %o, want 600", mode)
	}
	// No temp files left behind.
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp-") {
			t.Fatalf("temporary file left behind: %s", entry.Name())
		}
	}
}

func TestUpdateInstallEnvTrustAppendsMissingFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "install.env")
	if err := os.WriteFile(path, []byte("INSTALL_FORMAT=1\nINSTALL_KIND=container\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := updateInstallEnvTrust(path, "skipped", ""); err != nil {
		t.Fatalf("update: %v", err)
	}
	data, _ := os.ReadFile(path)
	text := string(data)
	if !strings.Contains(text, "CA_TRUST_STATE=skipped\n") || strings.Contains(text, "CA_TRUST_STORE=") {
		t.Fatalf("unexpected content:\n%s", text)
	}
	if !strings.HasPrefix(text, "INSTALL_FORMAT=1\nINSTALL_KIND=container\n") {
		t.Fatalf("existing lines changed:\n%s", text)
	}
}

func TestUpdateInstallEnvTrustEmptyStoreRemovesLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "install.env")
	if err := os.WriteFile(path, []byte("CA_TRUST_STATE=installed\nCA_TRUST_STORE=/tmp/anchor\nOTHER=1\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := updateInstallEnvTrust(path, "not_installed", ""); err != nil {
		t.Fatalf("update: %v", err)
	}
	data, _ := os.ReadFile(path)
	text := string(data)
	if strings.Contains(text, "CA_TRUST_STORE=") || !strings.Contains(text, "CA_TRUST_STATE=not_installed") || !strings.Contains(text, "OTHER=1") {
		t.Fatalf("unexpected content:\n%s", text)
	}
}

func TestUpdateInstallEnvTrustMissingFile(t *testing.T) {
	if err := updateInstallEnvTrust(filepath.Join(t.TempDir(), "missing.env"), "installed", "/x"); err == nil {
		t.Fatalf("expected error for missing install.env")
	}
	if err := updateInstallEnvTrust("", "installed", "/x"); err != nil {
		t.Fatalf("empty path must be a no-op: %v", err)
	}
}

func TestEnvQuote(t *testing.T) {
	cases := map[string]string{
		"/usr/local/share/ca-certificates/feedstock-connector-ca.crt": "/usr/local/share/ca-certificates/feedstock-connector-ca.crt",
		"/path with space/anchor":                                     `"/path with space/anchor"`,
		`/path/$var/"quoted"`:                                         `"/path/$$var/\"quoted\""`,
	}
	for input, want := range cases {
		if got := envQuote(input); got != want {
			t.Fatalf("envQuote(%q) = %q, want %q", input, got, want)
		}
	}
}

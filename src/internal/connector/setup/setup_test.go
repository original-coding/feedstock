package setup

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/original-coding/feedstock/src/internal/connector/config"
)

func readConfig(t *testing.T, path string) *config.Config {
	t.Helper()
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("load config %s: %v", path, err)
	}
	return cfg
}

func assertNoSecrets(t *testing.T, text string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		if strings.Contains(text, secret) {
			t.Fatalf("output leaked secret %q", secret)
		}
	}
}

func readFileTrim(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return strings.TrimSpace(string(data))
}

func parseCertPEM(t *testing.T, pemText string) *x509.Certificate {
	t.Helper()
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		t.Fatalf("invalid certificate PEM")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return cert
}

func sanSetOf(cert *x509.Certificate) map[string]bool {
	out := map[string]bool{}
	for _, name := range cert.DNSNames {
		out["dns:"+strings.ToLower(name)] = true
	}
	for _, ip := range cert.IPAddresses {
		out["ip:"+ip.String()] = true
	}
	return out
}

func TestSetupNonInteractivePATNewConnectorAutoIssue(t *testing.T) {
	ca := newTestCA(t)
	fc := newFakeCenter(t, ca)
	alice := fc.addUser("alice", "AlicePassw0rd!", "Alice", false, false)
	pat := fc.mintPAT("alice", "test-pat")
	_ = alice

	outside := t.TempDir()
	patFile := filepath.Join(outside, "pat.txt")
	writeFile(t, patFile, pat+"\n", 0o600)

	installDir := filepath.Join(t.TempDir(), "connector data")
	port, mcpPort := freePortPair(t)
	args := baseSetupArgs(fc, installDir, port, mcpPort, ca.fingerprint, patFile)
	res := runSetupCmd(t, args)
	if res.code != 0 {
		t.Fatalf("setup exit = %d, stderr = %s", res.code, res.stderr)
	}
	if res.stderr != "" {
		t.Fatalf("unexpected stderr: %s", res.stderr)
	}

	configPath := filepath.Join(installDir, "connector.json")
	cfg := readConfig(t, configPath)
	if cfg.CenterURL != fc.url {
		t.Fatalf("center_url = %q, want %q", cfg.CenterURL, fc.url)
	}
	if cfg.ListenPort != port || cfg.MCPListenPort != mcpPort {
		t.Fatalf("ports = %d/%d, want %d/%d", cfg.ListenPort, cfg.MCPListenPort, port, mcpPort)
	}
	if cfg.CACertFile != filepath.Join(installDir, "secrets", "ca.crt") {
		t.Fatalf("ca_cert_file = %q", cfg.CACertFile)
	}
	if cfg.TLSCertFile != filepath.Join(installDir, "secrets", "tls.crt") || cfg.TLSKeyFile != filepath.Join(installDir, "secrets", "tls.key") {
		t.Fatalf("tls paths = %q/%q", cfg.TLSCertFile, cfg.TLSKeyFile)
	}
	if cfg.PublicFetchOrigin != fmt.Sprintf("https://127.0.0.1:%d", port) || cfg.LocalAPIURL != fmt.Sprintf("https://127.0.0.1:%d", port) {
		t.Fatalf("origins = %q / %q", cfg.PublicFetchOrigin, cfg.LocalAPIURL)
	}
	if cfg.ExternalIP != "127.0.0.1" || cfg.StorageDir != filepath.Join(installDir, "storage") {
		t.Fatalf("external_ip/storage = %q/%q", cfg.ExternalIP, cfg.StorageDir)
	}
	if cfg.SoftwareVersion != "0.2.0-test" || cfg.HeartbeatIntervalMS != 15000 {
		t.Fatalf("software/heartbeat = %q/%d", cfg.SoftwareVersion, cfg.HeartbeatIntervalMS)
	}
	if len(cfg.ExtraSANs) != 0 {
		t.Fatalf("extra_sans = %v", cfg.ExtraSANs)
	}
	centerPort := fc.url[strings.LastIndex(fc.url, ":")+1:]
	expectedOrigins := map[string]bool{fc.url: true, "https://localhost:" + centerPort: true}
	for origin := range expectedOrigins {
		found := false
		for _, got := range cfg.AllowedOrigins {
			if got == origin {
				found = true
			}
		}
		if !found {
			t.Fatalf("allowed_origins %v missing %q", cfg.AllowedOrigins, origin)
		}
	}

	// Secret file layout and permissions.
	fileModes := map[string]os.FileMode{
		configPath: 0o600,
		filepath.Join(installDir, "secrets", "pat.txt"): 0o600,
		filepath.Join(installDir, "secrets", "ca.crt"):  0o600,
		filepath.Join(installDir, "secrets", "tls.crt"): 0o600,
		filepath.Join(installDir, "secrets", "tls.key"): 0o600,
	}
	for path, want := range fileModes {
		if got := modeOf(t, path); got != want {
			t.Fatalf("mode of %s = %o, want %o", path, got, want)
		}
	}
	for _, dir := range []string{filepath.Join(installDir, "secrets"), filepath.Join(installDir, "storage")} {
		if got := modeOf(t, dir); got != 0o700 {
			t.Fatalf("mode of dir %s = %o, want 700", dir, got)
		}
	}
	if got := readFileTrim(t, filepath.Join(installDir, "secrets", "pat.txt")); got != pat {
		t.Fatalf("pat file mismatch")
	}
	if got := readFileTrim(t, filepath.Join(installDir, "secrets", "ca.crt")); got != strings.TrimSpace(ca.certPEM) {
		t.Fatalf("ca.crt content mismatch")
	}
	rawConfig, _ := os.ReadFile(configPath)
	if strings.Contains(string(rawConfig), pat) {
		t.Fatalf("connector.json must not contain the PAT")
	}

	// Issued certificate SANs, chain and private key match.
	connID := cfg.ConnectorID
	connectorDomain := connectorDomainFor(connID)
	expectedSANs := []string{"dns:localhost", "ip:127.0.0.1", "dns:" + connectorDomain}
	tlsCert := parseCertPEM(t, readFileTrim(t, cfg.TLSCertFile)+"\n")
	if err := tlsCert.CheckSignatureFrom(ca.cert); err != nil {
		t.Fatalf("issued leaf not signed by trusted CA: %v", err)
	}
	gotSANs := sanSetOf(tlsCert)
	if len(gotSANs) != len(expectedSANs) {
		t.Fatalf("issued SANs = %v, want %v", gotSANs, expectedSANs)
	}
	for _, san := range expectedSANs {
		if !gotSANs[san] {
			t.Fatalf("issued SANs %v missing %q", gotSANs, san)
		}
	}
	if tlsCert.IsCA {
		t.Fatalf("issued leaf must not be a CA")
	}

	// Center calls and request body: only the SPKI public key is sent.
	if got := len(fc.requestsFor("/api/v1/ca")); got != 1 {
		t.Fatalf("/ca calls = %d, want 1", got)
	}
	if got := len(fc.requestsFor("/api/v1/health")); got < 1 {
		t.Fatalf("/health calls = %d, want >= 1", got)
	}
	if got := len(fc.requestsFor("/api/v1/auth/me")); got != 1 {
		t.Fatalf("/auth/me calls = %d, want 1", got)
	}
	if got := len(fc.requestsFor("/api/v1/auth/login")); got != 0 {
		t.Fatalf("login calls = %d, want 0", got)
	}
	if got := len(fc.requestsFor("/api/v1/pats/create")); got != 0 {
		t.Fatalf("pats/create calls = %d, want 0", got)
	}
	createCalls := fc.requestsFor("/api/v1/connectors/create")
	if len(createCalls) != 1 {
		t.Fatalf("connectors/create calls = %d, want 1", len(createCalls))
	}
	issueCalls := fc.requestsFor("/api/v1/connectors/certificate/issue")
	if len(issueCalls) != 1 {
		t.Fatalf("certificate/issue calls = %d, want 1", len(issueCalls))
	}
	issueBody := string(issueCalls[0].Body)
	if strings.Contains(issueBody, "PRIVATE KEY") {
		t.Fatalf("certificate issue request leaked a private key")
	}
	var issuedReq struct {
		SchemaVersion   string   `json:"schema_version"`
		PublicKeyPEM    string   `json:"public_key_pem"`
		SubjectAltNames []string `json:"subject_alt_names"`
	}
	if err := json.Unmarshal(issueCalls[0].Body, &issuedReq); err != nil {
		t.Fatalf("decode issue request: %v", err)
	}
	if issuedReq.SchemaVersion != "1" || !strings.Contains(issuedReq.PublicKeyPEM, "BEGIN PUBLIC KEY") {
		t.Fatalf("unexpected issue request: %+v", issuedReq)
	}
	if strings.Join(issuedReq.SubjectAltNames, ",") != strings.Join(expectedSANs, ",") {
		t.Fatalf("requested SANs = %v, want %v", issuedReq.SubjectAltNames, expectedSANs)
	}
	if !strings.Contains(issueCalls[0].Query, "connector_id="+connID) {
		t.Fatalf("issue query = %q, want connector_id=%s", issueCalls[0].Query, connID)
	}

	// Find created connector credential (never printed).
	fc.mu.Lock()
	connector := fc.connectors[connID]
	fc.mu.Unlock()
	if connector == nil {
		t.Fatalf("connector %s not created in fake center", connID)
	}
	if cfg.Credential != connector.Credential {
		t.Fatalf("config credential does not match created connector")
	}
	secretBreakers := []string{pat, cfg.Credential, "AlicePassw0rd!", "BEGIN PRIVATE KEY", "PRIVATE KEY"}
	assertNoSecrets(t, res.stdout+res.stderr, secretBreakers...)

	for _, fragment := range []string{"Setup 完成。", "MCP 地址:    http://127.0.0.1:", "ca trust", "自动签发", "连接器:      " + connID} {
		if !strings.Contains(res.stdout, fragment) {
			t.Fatalf("summary missing %q:\n%s", fragment, res.stdout)
		}
	}
}

func TestSetupLoginForcedPasswordChange(t *testing.T) {
	ca := newTestCA(t)
	fc := newFakeCenter(t, ca)
	fc.addUser("alice", "AlicePassw0rd!", "Alice", false, true)

	outside := t.TempDir()
	passwordFile := filepath.Join(outside, "password.txt")
	newPasswordFile := filepath.Join(outside, "new-password.txt")
	writeFile(t, passwordFile, "AlicePassw0rd!\n", 0o600)
	writeFile(t, newPasswordFile, "NewAlicePass2\n", 0o600)
	caFile := filepath.Join(outside, "installer-ca.crt")
	writeFile(t, caFile, ca.certPEM, 0o600)

	installDir := t.TempDir()
	port, mcpPort := freePortPair(t)
	args := []string{
		"--non-interactive", "--no-install-system-ca",
		"--install-dir", installDir, "--center-url", fc.url,
		"--ca-file", caFile,
		"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcpPort),
		"--username", "alice", "--password-file", passwordFile, "--new-password-file", newPasswordFile,
		"--pat-name", "connector-pat-test",
	}
	res := runSetupCmd(t, args)
	if res.code != 0 {
		t.Fatalf("setup exit = %d, stderr = %s", res.code, res.stderr)
	}
	if res.stderr != "" {
		t.Fatalf("unexpected stderr: %s", res.stderr)
	}
	if got := fc.user("alice").Password; got != "NewAlicePass2" {
		t.Fatalf("password not changed")
	}
	if fc.user("alice").PasswordChangeRequired {
		t.Fatalf("password_change_required not cleared")
	}
	if got := len(fc.requestsFor("/api/v1/auth/login")); got != 2 {
		t.Fatalf("login calls = %d, want 2", got)
	}
	if got := len(fc.requestsFor("/api/v1/auth/password")); got != 1 {
		t.Fatalf("password calls = %d, want 1", got)
	}
	if got := len(fc.requestsFor("/api/v1/ca")); got != 0 {
		t.Fatalf("/ca calls = %d, want 0 in file CA mode", got)
	}
	patCalls := fc.requestsFor("/api/v1/pats/create")
	if len(patCalls) != 1 {
		t.Fatalf("pats/create calls = %d, want 1", len(patCalls))
	}
	var patReq struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(patCalls[0].Body, &patReq)
	if patReq.Name != "connector-pat-test" {
		t.Fatalf("PAT name = %q, want connector-pat-test", patReq.Name)
	}
	installDirFiles := []string{
		filepath.Join(installDir, "connector.json"),
		filepath.Join(installDir, "secrets", "pat.txt"),
		filepath.Join(installDir, "secrets", "ca.crt"),
		filepath.Join(installDir, "secrets", "tls.crt"),
		filepath.Join(installDir, "secrets", "tls.key"),
	}
	for _, path := range installDirFiles {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("missing artifact %s: %v", path, err)
		}
	}
	patToken := readFileTrim(t, filepath.Join(installDir, "secrets", "pat.txt"))
	fc.mu.Lock()
	_, tokenKnown := fc.pats[patToken]
	fc.mu.Unlock()
	if !tokenKnown {
		t.Fatalf("written PAT is not the created token")
	}
	rawConfig, _ := os.ReadFile(filepath.Join(installDir, "connector.json"))
	assertNoSecrets(t, string(rawConfig), "AlicePassw0rd!", "NewAlicePass2", patToken)
	assertNoSecrets(t, res.stdout+res.stderr, "AlicePassw0rd!", "NewAlicePass2", patToken, "BEGIN PRIVATE KEY")

	// No new password file: fails with exit 2 and no persistent side effects.
	ca2 := newTestCA(t)
	fc2 := newFakeCenter(t, ca2)
	fc2.addUser("bob", "BobPassw0rd!", "Bob", false, true)
	bobPasswordFile := filepath.Join(outside, "bob-password.txt")
	writeFile(t, bobPasswordFile, "BobPassw0rd!\n", 0o600)
	caFile2 := filepath.Join(outside, "installer-ca-2.crt")
	writeFile(t, caFile2, ca2.certPEM, 0o600)
	dir2 := t.TempDir()
	port2, mcp2 := freePortPair(t)
	res2 := runSetupCmd(t, []string{
		"--non-interactive", "--no-install-system-ca",
		"--install-dir", dir2, "--center-url", fc2.url,
		"--ca-file", caFile2,
		"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port2), "--mcp-port", fmt.Sprint(mcp2),
		"--username", "bob", "--password-file", bobPasswordFile,
	})
	if res2.code != 2 {
		t.Fatalf("missing --new-password-file exit = %d, want 2 (stderr=%s)", res2.code, res2.stderr)
	}
	if !strings.Contains(res2.stderr, "--new-password-file") {
		t.Fatalf("stderr should mention --new-password-file: %s", res2.stderr)
	}
	if len(fc2.requestsFor("/api/v1/pats/create")) != 0 || len(fc2.requestsFor("/api/v1/connectors/create")) != 0 {
		t.Fatalf("forced password change without new password must not create PAT/connector")
	}
	if _, err := os.Stat(filepath.Join(dir2, "connector.json")); err == nil {
		t.Fatalf("connector.json written despite failure")
	}
}

func TestSetupReuseConnectorOwnershipAndExistingTLS(t *testing.T) {
	ca := newTestCA(t)
	fc := newFakeCenter(t, ca)
	fc.addUser("alice", "AlicePassw0rd!", "Alice", false, false)
	fc.addUser("bob", "BobPassw0rd!", "Bob", false, false)
	fc.addUser("admin", "AdminPassw0rd!", "Administrator", true, false)
	connector := fc.mintConnector("alice", "fsc_alice_existing_0123456789")
	alicePAT := fc.mintPAT("alice", "alice-pat")
	bobPAT := fc.mintPAT("bob", "bob-pat")

	outside := t.TempDir()
	credFile := filepath.Join(outside, "credential.txt")
	writeFile(t, credFile, connector.Credential+"\n", 0o600)
	cp := newTestCA(t)
	_ = cp

	// Non-owner PAT: connector detail is invisible -> reject, no side effects.
	dirBad := t.TempDir()
	port, mcp := freePortPair(t)
	bobPatFile := filepath.Join(outside, "bob-pat.txt")
	writeFile(t, bobPatFile, bobPAT+"\n", 0o600)
	res := runSetupCmd(t, []string{
		"--non-interactive", "--no-install-system-ca",
		"--install-dir", dirBad, "--center-url", fc.url,
		"--ca-fingerprint", ca.fingerprint,
		"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp),
		"--pat-file", bobPatFile,
		"--connector-id", connector.ConnectorID, "--connector-credential-file", credFile,
	})
	if res.code != 1 {
		t.Fatalf("non-owner reuse exit = %d, want 1 (stderr=%s)", res.code, res.stderr)
	}
	if !strings.Contains(res.stderr, "所有者") && !strings.Contains(res.stderr, "不可见") {
		t.Fatalf("non-owner error should explain ownership: %s", res.stderr)
	}
	if len(fc.requestsFor("/api/v1/connectors/create")) != 0 || len(fc.requestsFor("/api/v1/pats/create")) != 0 || len(fc.requestsFor("/api/v1/connectors/certificate/issue")) != 0 {
		t.Fatalf("non-owner rejection must not create connector/PAT/issue certificate")
	}
	for _, artifact := range []string{"connector.json", "secrets/pat.txt", "secrets/tls.crt", "secrets/tls.key", "secrets/ca.crt"} {
		if _, err := os.Stat(filepath.Join(dirBad, artifact)); err == nil {
			t.Fatalf("unexpected artifact %s after ownership rejection", artifact)
		}
	}

	// Administrator login cannot reuse another account's connector, and ownership
	// is checked before any PAT is created.
	adminPassword := filepath.Join(outside, "admin-password.txt")
	writeFile(t, adminPassword, "AdminPassw0rd!\n", 0o600)
	dirAdmin := t.TempDir()
	port, mcp = freePortPair(t)
	res = runSetupCmd(t, []string{
		"--non-interactive", "--no-install-system-ca",
		"--install-dir", dirAdmin, "--center-url", fc.url,
		"--ca-fingerprint", ca.fingerprint,
		"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp),
		"--username", "admin", "--password-file", adminPassword,
		"--connector-id", connector.ConnectorID, "--connector-credential-file", credFile,
	})
	if res.code != 1 {
		t.Fatalf("admin reuse exit = %d, want 1 (stderr=%s)", res.code, res.stderr)
	}
	if !strings.Contains(res.stderr, "管理员") {
		t.Fatalf("admin rejection should mention 管理员: %s", res.stderr)
	}
	if got := len(fc.requestsFor("/api/v1/pats/create")); got != 0 {
		t.Fatalf("admin ownership rejection created %d PATs, want 0", got)
	}
	if got := len(fc.requestsFor("/api/v1/connectors/certificate/issue")); got != 0 {
		t.Fatalf("admin ownership rejection issued certificates")
	}

	// Missing credential for reuse is an input error.
	dirMissing := t.TempDir()
	port, mcp = freePortPair(t)
	alicePatFile := filepath.Join(outside, "alice-pat.txt")
	writeFile(t, alicePatFile, alicePAT+"\n", 0o600)
	res = runSetupCmd(t, []string{
		"--non-interactive", "--no-install-system-ca",
		"--install-dir", dirMissing, "--center-url", fc.url,
		"--ca-fingerprint", ca.fingerprint,
		"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp),
		"--pat-file", alicePatFile,
		"--connector-id", connector.ConnectorID,
	})
	if res.code != 2 || !strings.Contains(res.stderr, "--connector-credential") {
		t.Fatalf("missing credential exit = %d stderr = %s", res.code, res.stderr)
	}

	// Valid reuse + caller-provided certificate: no issuance, copies cert/key.
	connectorDomain := connectorDomainFor(connector.ConnectorID)
	key := generateRSAKey(t)
	leaf := ca.issueLeaf(t, []string{"dns:localhost", "ip:127.0.0.1", "dns:" + connectorDomain, "dns:extra.example.internal"}, key, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour), true)
	certFile := filepath.Join(outside, "connector.crt")
	keyFile := filepath.Join(outside, "connector.key")
	writeFile(t, certFile, leaf.certPEM, 0o600)
	writeFile(t, keyFile, key.privateKeyPEM, 0o600)
	caFile := filepath.Join(outside, "ca.crt")
	writeFile(t, caFile, ca.certPEM, 0o600)

	dirOK := t.TempDir()
	port, mcp = freePortPair(t)
	detailBefore := len(fc.requestsFor("/api/v1/connectors/detail"))
	issueBefore := len(fc.requestsFor("/api/v1/connectors/certificate/issue"))
	res = runSetupCmd(t, []string{
		"--non-interactive", "--no-install-system-ca",
		"--install-dir", dirOK, "--center-url", fc.url,
		"--ca-file", caFile,
		"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp),
		"--pat-file", alicePatFile,
		"--connector-id", connector.ConnectorID, "--connector-credential-file", credFile,
		"--tls-cert-file", certFile, "--tls-key-file", keyFile,
	})
	if res.code != 0 {
		t.Fatalf("reuse+existing TLS exit = %d, stderr = %s", res.code, res.stderr)
	}
	if got := len(fc.requestsFor("/api/v1/connectors/create")); got != 0 {
		t.Fatalf("reuse path created %d connectors, want 0", got)
	}
	if got := len(fc.requestsFor("/api/v1/connectors/certificate/issue")) - issueBefore; got != 0 {
		t.Fatalf("existing cert path called certificate/issue")
	}
	if got := len(fc.requestsFor("/api/v1/connectors/detail")) - detailBefore; got != 1 {
		t.Fatalf("connector detail delta = %d, want 1", got)
	}
	cfg := readConfig(t, filepath.Join(dirOK, "connector.json"))
	if cfg.ConnectorID != connector.ConnectorID || cfg.Credential != connector.Credential {
		t.Fatalf("reused connector identity mismatch")
	}
	if got := readFileTrim(t, filepath.Join(dirOK, "secrets", "tls.crt")); got != strings.TrimSpace(leaf.certPEM) {
		t.Fatalf("copied tls.crt mismatch")
	}
	if got := readFileTrim(t, filepath.Join(dirOK, "secrets", "tls.key")); got != strings.TrimSpace(key.privateKeyPEM) {
		t.Fatalf("copied tls.key mismatch")
	}
	if !strings.Contains(res.stdout, "已有证书") || !strings.Contains(res.stdout, "复用连接器") {
		t.Fatalf("summary should mention existing certificate and reused connector:\n%s", res.stdout)
	}
	assertNoSecrets(t, res.stdout+res.stderr, alicePAT, connector.Credential, "BEGIN PRIVATE KEY")

	// Existing certificate missing a required SAN is an input error (exit 2).
	badLeaf := ca.issueLeaf(t, []string{"dns:localhost", "ip:127.0.0.1"}, key, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour), true)
	badCertFile := filepath.Join(outside, "bad.crt")
	writeFile(t, badCertFile, badLeaf.certPEM, 0o600)
	dirBadCert := t.TempDir()
	res = runSetupCmd(t, []string{
		"--non-interactive", "--no-install-system-ca",
		"--install-dir", dirBadCert, "--center-url", fc.url,
		"--ca-file", caFile,
		"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp + 2),
		"--pat-file", alicePatFile,
		"--connector-id", connector.ConnectorID, "--connector-credential-file", credFile,
		"--tls-cert-file", badCertFile, "--tls-key-file", keyFile,
	})
	if res.code != 2 {
		t.Fatalf("missing SAN cert exit = %d, want 2 (stderr=%s)", res.code, res.stderr)
	}
	if !strings.Contains(res.stderr, "已有 TLS 证书校验失败") || !strings.Contains(res.stderr, "SAN") {
		t.Fatalf("unexpected cert validation error: %s", res.stderr)
	}
	if _, err := os.Stat(filepath.Join(dirBadCert, "connector.json")); err == nil {
		t.Fatalf("config written despite existing certificate validation failure")
	}
}

func TestSetupCAValidationAndPreflight(t *testing.T) {
	ca := newTestCA(t)
	fc := newFakeCenter(t, ca)
	fc.addUser("alice", "AlicePassw0rd!", "Alice", false, false)
	pat := fc.mintPAT("alice", "pat")
	outside := t.TempDir()
	patFile := filepath.Join(outside, "pat.txt")
	writeFile(t, patFile, pat+"\n", 0o600)

	assertNoArtifacts := func(t *testing.T, dir string) {
		t.Helper()
		for _, name := range []string{"connector.json", "secrets/pat.txt", "secrets/ca.crt", "secrets/tls.crt", "secrets/tls.key"} {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				t.Fatalf("unexpected artifact %s", name)
			}
		}
	}

	t.Run("download without fingerprint", func(t *testing.T) {
		dir := t.TempDir()
		port, mcp := freePortPair(t)
		before := len(fc.requestsFor("/api/v1/ca"))
		res := runSetupCmd(t, baseSetupArgs(fc, dir, port, mcp, "", patFile))
		if res.code != 2 {
			t.Fatalf("exit = %d, want 2 (stderr=%s)", res.code, res.stderr)
		}
		if !strings.Contains(res.stderr, "--ca-fingerprint") || !strings.Contains(res.stderr, "--ca-file") {
			t.Fatalf("stderr should hint --ca-fingerprint/--ca-file: %s", res.stderr)
		}
		if got := len(fc.requestsFor("/api/v1/ca")) - before; got != 1 {
			t.Fatalf("/ca calls = %d, want 1", got)
		}
		if len(fc.requestsFor("/api/v1/auth/me")) != 0 || len(fc.requestsFor("/api/v1/connectors/create")) != 0 {
			t.Fatalf("must not authenticate or create resources without CA confirmation")
		}
		assertNoArtifacts(t, dir)
	})

	t.Run("download expected fingerprint mismatch", func(t *testing.T) {
		dir := t.TempDir()
		port, mcp := freePortPair(t)
		res := runSetupCmd(t, baseSetupArgs(fc, dir, port, mcp, strings.Repeat("0", 64), patFile))
		if res.code != 1 {
			t.Fatalf("exit = %d, want 1 (stderr=%s)", res.code, res.stderr)
		}
		if !strings.Contains(res.stderr, "CA 指纹不匹配") {
			t.Fatalf("stderr = %s", res.stderr)
		}
		if len(fc.requestsFor("/api/v1/connectors/create")) != 0 {
			t.Fatalf("fingerprint mismatch must abort before resource creation")
		}
		assertNoArtifacts(t, dir)
	})

	t.Run("download header/body mismatch", func(t *testing.T) {
		faultCA := newTestCA(t)
		faultCenter := newFakeCenter(t, faultCA)
		faultCenter.addUser("alice", "AlicePassw0rd!", "Alice", false, false)
		faultCenter.caFault = "header_mismatch"
		dir := t.TempDir()
		port, mcp := freePortPair(t)
		res := runSetupCmd(t, []string{
			"--non-interactive", "--no-install-system-ca", "--install-dir", dir, "--center-url", faultCenter.url,
			"--ca-fingerprint", faultCA.fingerprint,
			"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp),
			"--pat-file", patFile,
		})
		if res.code != 1 || !strings.Contains(res.stderr, "指纹") {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		if len(faultCenter.requestsFor("/api/v1/connectors/create")) != 0 {
			t.Fatalf("header mismatch must not create connector")
		}
		assertNoArtifacts(t, dir)
	})

	t.Run("download /ca unavailable", func(t *testing.T) {
		faultCA := newTestCA(t)
		faultCenter := newFakeCenter(t, faultCA)
		faultCenter.caFault = "unavailable"
		dir := t.TempDir()
		port, mcp := freePortPair(t)
		res := runSetupCmd(t, []string{
			"--non-interactive", "--no-install-system-ca", "--install-dir", dir, "--center-url", faultCenter.url,
			"--ca-fingerprint", faultCA.fingerprint,
			"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp),
			"--pat-file", patFile,
		})
		if res.code != 1 || !strings.Contains(res.stderr, "--ca-file") || !strings.Contains(res.stderr, "CONNECTOR_CA_CERT_FILE") {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		assertNoArtifacts(t, dir)
	})

	t.Run("file CA fingerprint mismatch and invalid PEM", func(t *testing.T) {
		dir := t.TempDir()
		caFile := filepath.Join(outside, "installer-ca.crt")
		writeFile(t, caFile, ca.certPEM, 0o600)
		port, mcp := freePortPair(t)
		before := fc.requestCount()
		res := runSetupCmd(t, append(baseSetupArgs(fc, dir, port, mcp, strings.Repeat("0", 64), patFile), "--ca-file", caFile))
		if res.code != 2 || !strings.Contains(res.stderr, "CA 指纹不匹配") {
			t.Fatalf("mismatch: exit=%d stderr=%s", res.code, res.stderr)
		}
		badCa := filepath.Join(outside, "bad-ca.crt")
		writeFile(t, badCa, "not a certificate\n", 0o600)
		res = runSetupCmd(t, append(baseSetupArgs(fc, dir, port, mcp, "", patFile), "--ca-file", badCa))
		if res.code != 2 || !strings.Contains(res.stderr, "CA 文件无效") {
			t.Fatalf("bad CA: exit=%d stderr=%s", res.code, res.stderr)
		}
		res = runSetupCmd(t, append(baseSetupArgs(fc, dir, port, mcp, "", patFile), "--ca-source", "file"))
		if res.code != 2 || !strings.Contains(res.stderr, "FEEDSTOCK_CA_FILE") {
			t.Fatalf("missing CA file: exit=%d stderr=%s", res.code, res.stderr)
		}
		res = runSetupCmd(t, append(baseSetupArgs(fc, dir, port, mcp, "", patFile), "--ca-source", "download", "--ca-file", caFile))
		if res.code != 2 || !strings.Contains(res.stderr, "--ca-source download") {
			t.Fatalf("conflict: exit=%d stderr=%s", res.code, res.stderr)
		}
		if got := fc.requestCount() - before; got != 0 {
			t.Fatalf("local CA validation failures made %d center requests, want 0", got)
		}
		assertNoArtifacts(t, dir)
	})

	t.Run("system trust mode fails closed when untrusted", func(t *testing.T) {
		dir := t.TempDir()
		port, mcp := freePortPair(t)
		res := runSetupCmd(t, append(baseSetupArgs(fc, dir, port, mcp, "", patFile), "--ca-source", "system"))
		if res.code != 1 {
			t.Fatalf("exit = %d, want 1 (stderr=%s)", res.code, res.stderr)
		}
		if !strings.Contains(res.stderr, "系统信任") || !strings.Contains(res.stderr, "TLS") {
			t.Fatalf("system trust failure should mention 系统信任/TLS: %s", res.stderr)
		}
		if len(fc.requestsFor("/api/v1/auth/login")) != 0 || len(fc.requestsFor("/api/v1/connectors/certificate/issue")) != 0 {
			t.Fatalf("system trust failure must not authenticate or issue")
		}
		assertNoArtifacts(t, dir)
	})

	t.Run("invalid center URL and usage errors", func(t *testing.T) {
		dir := t.TempDir()
		port, mcp := freePortPair(t)
		res := runSetupCmd(t, []string{
			"--non-interactive", "--no-install-system-ca", "--install-dir", dir,
			"--center-url", "http://127.0.0.1:1", "--listen-host", "127.0.0.1",
			"--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp), "--pat", "fspat_x",
		})
		if res.code != 2 || !strings.Contains(res.stderr, "https://") {
			t.Fatalf("http center url: exit=%d stderr=%s", res.code, res.stderr)
		}
		res = runSetupCmd(t, []string{"--bogus"})
		if res.code != 2 || !strings.Contains(res.stderr, "未知选项") {
			t.Fatalf("unknown option: exit=%d stderr=%s", res.code, res.stderr)
		}
		res = runSetupCmd(t, []string{"positional"})
		if res.code != 2 {
			t.Fatalf("positional arg exit = %d, want 2", res.code)
		}
		res = runSetupCmd(t, []string{"--help"})
		if res.code != 0 || !strings.Contains(res.stdout, "--non-interactive") || !strings.Contains(res.stdout, "退出码") || !strings.Contains(res.stdout, "FEEDSTOCK_CA_FINGERPRINT") {
			t.Fatalf("help output incomplete: code=%d", res.code)
		}
		res = runSetupCmd(t, []string{"--install-system-ca", "--no-install-system-ca"})
		if res.code != 2 || !strings.Contains(res.stderr, "不能同时使用") {
			t.Fatalf("trust flag conflict: exit=%d stderr=%s", res.code, res.stderr)
		}
	})

	t.Run("occupied ports and MCP constraints", func(t *testing.T) {
		dir := t.TempDir()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		busyPort := listener.Addr().(*net.TCPAddr).Port
		defer listener.Close()
		before := fc.requestCount()
		res := runSetupCmd(t, baseSetupArgs(fc, dir, busyPort, busyPort+1, ca.fingerprint, patFile))
		if res.code != 2 || !strings.Contains(res.stderr, "已被占用") {
			t.Fatalf("busy listen port: exit=%d stderr=%s", res.code, res.stderr)
		}
		if got := fc.requestCount() - before; got != 0 {
			t.Fatalf("preflight failure made %d center requests, want 0", got)
		}
		assertNoArtifacts(t, dir)

		port, mcp := freePortPair(t)
		mcpListener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", mcp))
		if err != nil {
			t.Fatalf("listen mcp: %v", err)
		}
		defer mcpListener.Close()
		before = fc.requestCount()
		res = runSetupCmd(t, baseSetupArgs(fc, dir, port, mcp, ca.fingerprint, patFile))
		if res.code != 2 || !strings.Contains(res.stderr, "MCP HTTP 回环端口") || !strings.Contains(res.stderr, "已被占用") {
			t.Fatalf("busy MCP port: exit=%d stderr=%s", res.code, res.stderr)
		}
		if got := fc.requestCount() - before; got != 0 {
			t.Fatalf("MCP preflight failure made %d center requests, want 0", got)
		}

		res = runSetupCmd(t, baseSetupArgs(fc, dir, port, port, ca.fingerprint, patFile))
		if res.code != 2 || !strings.Contains(res.stderr, "MCP 端口不能与连接器监听端口相同") {
			t.Fatalf("equal ports: exit=%d stderr=%s", res.code, res.stderr)
		}

		res = runSetupCmd(t, []string{
			"--non-interactive", "--no-install-system-ca", "--install-dir", dir, "--center-url", fc.url,
			"--ca-fingerprint", ca.fingerprint, "--pat-file", patFile,
			"--listen-host", "127.0.0.1", "--listen-port", "65535",
		})
		if res.code != 2 || !strings.Contains(res.stderr, "无法推导 MCP 端口") {
			t.Fatalf("listen 65535: exit=%d stderr=%s", res.code, res.stderr)
		}
		assertNoArtifacts(t, dir)
	})

	t.Run("missing credentials does not authenticate or write", func(t *testing.T) {
		dir := t.TempDir()
		port, mcp := freePortPair(t)
		res := runSetupCmd(t, baseSetupArgs(fc, dir, port, mcp, ca.fingerprint, ""))
		if res.code != 2 || !strings.Contains(res.stderr, "缺少用户凭据") {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		if len(fc.requestsFor("/api/v1/auth/login")) != 0 || len(fc.requestsFor("/api/v1/auth/me")) != 0 ||
			len(fc.requestsFor("/api/v1/connectors/create")) != 0 || len(fc.requestsFor("/api/v1/pats/create")) != 0 {
			t.Fatalf("missing credentials must fail before authentication side effects")
		}
		assertNoArtifacts(t, dir)
	})

	t.Run("artifact path collision", func(t *testing.T) {
		dir := t.TempDir()
		caFile := filepath.Join(outside, "installer-ca.crt")
		writeFile(t, caFile, ca.certPEM, 0o600)
		port, mcp := freePortPair(t)
		collision := filepath.Join(dir, "connector.json")
		res := runSetupCmd(t, append(baseSetupArgs(fc, dir, port, mcp, "", patFile),
			"--ca-file", caFile, "--pat-output-file", collision))
		if res.code != 2 || !strings.Contains(res.stderr, "不能使用同一路径") {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		assertNoArtifacts(t, dir)
	})

	t.Run("config-only layout creates nested directories", func(t *testing.T) {
		caFile := filepath.Join(outside, "installer-ca.crt")
		writeFile(t, caFile, ca.certPEM, 0o600)
		base := filepath.Join(t.TempDir(), "nested dir")
		configPath := filepath.Join(base, "custom", "connector.json")
		port, mcp := freePortPair(t)
		res := runSetupCmd(t, []string{
			"--non-interactive", "--no-install-system-ca",
			"--config", configPath, "--center-url", fc.url,
			"--ca-file", caFile,
			"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp),
			"--pat-file", patFile,
		})
		if res.code != 0 {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		cfg := readConfig(t, configPath)
		if cfg.StorageDir != filepath.Join(base, "custom", "storage") {
			t.Fatalf("storage_dir = %q, want config-dir/storage", cfg.StorageDir)
		}
		if _, err := os.Stat(filepath.Join(base, "custom", "secrets", "pat.txt")); err != nil {
			t.Fatalf("secrets not placed next to config: %v", err)
		}
	})
}

func TestSetupMCPPortDefaultsAndReconfigure(t *testing.T) {
	ca := newTestCA(t)
	fc := newFakeCenter(t, ca)
	fc.addUser("alice", "AlicePassw0rd!", "Alice", false, false)
	pat := fc.mintPAT("alice", "pat")
	outside := t.TempDir()
	patFile := filepath.Join(outside, "pat.txt")
	writeFile(t, patFile, pat+"\n", 0o600)

	installDir := t.TempDir()
	port, mcp := freePortPair(t)
	// Omit --mcp-port: defaults to listen_port + 1.
	args := []string{
		"--non-interactive", "--no-install-system-ca", "--install-dir", installDir,
		"--center-url", fc.url, "--ca-fingerprint", ca.fingerprint,
		"--pat-file", patFile,
		"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port),
	}
	res := runSetupCmd(t, args)
	if res.code != 0 {
		t.Fatalf("default mcp setup exit=%d stderr=%s", res.code, res.stderr)
	}
	cfg := readConfig(t, filepath.Join(installDir, "connector.json"))
	if cfg.MCPListenPort != port+1 {
		t.Fatalf("mcp_listen_port = %d, want %d", cfg.MCPListenPort, port+1)
	}
	if !strings.Contains(res.stdout, fmt.Sprintf("http://127.0.0.1:%d/mcp", port+1)) {
		t.Fatalf("summary missing derived MCP address")
	}
	firstConnectorID := cfg.ConnectorID

	// Reconfigure: no center/listen/connector/PAT flags -> reuse existing values,
	// same connector identity, reissue certificate only.
	fc.mu.Lock()
	connectorCountBefore := len(fc.connectors)
	fc.mu.Unlock()
	beforePort := port
	res = runSetupCmd(t, []string{
		"--non-interactive", "--no-install-system-ca", "--install-dir", installDir,
		"--ca-fingerprint", ca.fingerprint, "--pat-file", patFile,
	})
	if res.code != 0 {
		t.Fatalf("reconfigure exit=%d stderr=%s", res.code, res.stderr)
	}
	cfg2 := readConfig(t, filepath.Join(installDir, "connector.json"))
	if cfg2.ConnectorID != firstConnectorID {
		t.Fatalf("reconfigure changed connector_id: %s -> %s", firstConnectorID, cfg2.ConnectorID)
	}
	if cfg2.CenterURL != fc.url || cfg2.ListenPort != beforePort || cfg2.MCPListenPort != beforePort+1 {
		t.Fatalf("reconfigure did not reuse center/listen/mcp defaults: %+v", cfg2)
	}
	fc.mu.Lock()
	connectorCountAfter := len(fc.connectors)
	fc.mu.Unlock()
	if connectorCountAfter != connectorCountBefore {
		t.Fatalf("reconfigure created a new connector (%d -> %d)", connectorCountBefore, connectorCountAfter)
	}
	if got := len(fc.requestsFor("/api/v1/pats/create")); got != 0 {
		t.Fatalf("reconfigure created %d PATs, want 0", got)
	}
	if got := len(fc.requestsFor("/api/v1/connectors/certificate/issue")); got < 2 {
		t.Fatalf("reconfigure should rotate certificate via issuance; issue calls = %d", got)
	}
	_ = mcp

	// CONNECTOR_MCP_PORT env is used when --mcp-port is absent; --mcp-port wins.
	dirEnv := t.TempDir()
	portEnv, mcpEnv := freePortPair(t)
	envArgs := []string{
		"--non-interactive", "--no-install-system-ca", "--install-dir", dirEnv,
		"--center-url", fc.url, "--ca-fingerprint", ca.fingerprint, "--pat-file", patFile,
		"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(portEnv),
	}
	res = runSetupCmd(t, envArgs, WithEnv([]string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(),
		fmt.Sprintf("CONNECTOR_MCP_PORT=%d", mcpEnv),
	}))
	if res.code != 0 {
		t.Fatalf("env mcp setup exit=%d stderr=%s", res.code, res.stderr)
	}
	cfgEnv := readConfig(t, filepath.Join(dirEnv, "connector.json"))
	if cfgEnv.MCPListenPort != mcpEnv {
		t.Fatalf("CONNECTOR_MCP_PORT not used: %d, want %d", cfgEnv.MCPListenPort, mcpEnv)
	}

	dirPrec := t.TempDir()
	portPrec, mcpPrec := freePortPair(t)
	precArgs := []string{
		"--non-interactive", "--no-install-system-ca", "--install-dir", dirPrec,
		"--center-url", fc.url, "--ca-fingerprint", ca.fingerprint, "--pat-file", patFile,
		"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(portPrec),
		"--mcp-port", fmt.Sprint(mcpPrec),
	}
	res = runSetupCmd(t, precArgs, WithEnv([]string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(),
		fmt.Sprintf("CONNECTOR_MCP_PORT=%d", mcpPrec+3),
	}))
	if res.code != 0 {
		t.Fatalf("precedence setup exit=%d stderr=%s", res.code, res.stderr)
	}
	if got := readConfig(t, filepath.Join(dirPrec, "connector.json")).MCPListenPort; got != mcpPrec {
		t.Fatalf("--mcp-port should take precedence over env: got %d, want %d", got, mcpPrec)
	}
}

func TestSetupSystemTrustFlow(t *testing.T) {
	ca := newTestCA(t)
	otherCA := newTestCA(t)

	// The scenario helper runs setup; to keep assertions readable, run each case inline.
	runCase := func(t *testing.T, trusted bool, extra []string, terminal *scriptedTerminal) (*fakeCenter, *trustFixture, *fakeTrustState, string, string, runResult) {
		t.Helper()
		fc := newFakeCenter(t, ca)
		fc.addUser("alice", "AlicePassw0rd!", "Alice", false, false)
		pat := fc.mintPAT("alice", "pat")
		outside := t.TempDir()
		patFile := filepath.Join(outside, "pat.txt")
		writeFile(t, patFile, pat+"\n", 0o600)
		caFile := filepath.Join(outside, "installer-ca.crt")
		writeFile(t, caFile, ca.certPEM, 0o600)
		fixture := newTrustFixture(t, "ubuntu", otherCA.certPEM)
		if trusted {
			markTrusted(t, fixture, ca.certPEM)
		}
		state := &fakeTrustState{sudoOK: true, fixture: fixture}
		installDir := filepath.Join(t.TempDir(), "data")
		installEnv := filepath.Join(filepath.Dir(installDir), "install.env")
		writeFile(t, installEnv, "INSTALL_FORMAT=1\nINSTALL_KIND=standalone\nCA_TRUST_STATE=missing\nCA_TRUST_STORE=\n", 0o644)
		port, mcp := freePortPair(t)
		args := []string{
			"--non-interactive", "--no-install-system-ca", "--install-dir", installDir, "--center-url", fc.url,
			"--ca-file", caFile, "--ca-fingerprint", ca.fingerprint,
			"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp),
			"--pat-file", patFile,
		}
		// Replace the default skip with the requested trust mode.
		filtered := make([]string, 0, len(args))
		for _, arg := range args {
			if arg == "--no-install-system-ca" {
				continue
			}
			filtered = append(filtered, arg)
		}
		filtered = append(filtered, extra...)
		opts := []Option{WithTrustRoot(fixture.root), WithRunCommand(state.run), WithElevated(false)}
		if terminal != nil {
			filtered = append(filtered, "--non-interactive")
			// interactive scenario: remove --non-interactive
			interactiveArgs := make([]string, 0, len(filtered))
			for _, arg := range filtered {
				if arg != "--non-interactive" {
					interactiveArgs = append(interactiveArgs, arg)
				}
			}
			filtered = interactiveArgs
			opts = append(opts, WithTerminal(terminal), WithStdinTTY(true))
		}
		res := runSetupCmd(t, filtered, opts...)
		return fc, fixture, state, installDir, installEnv, res
	}

	t.Run("untrusted auto install", func(t *testing.T) {
		_, fixture, state, installDir, installEnv, res := runCase(t, false, nil, nil)
		if res.code != 0 || res.stderr != "" {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		if !strings.Contains(res.stdout, "系统信任:    已安装 — 部署 CA 已安装到系统受信任根证书存储") {
			t.Fatalf("summary should report installed:\n%s", res.stdout)
		}
		if _, err := os.Stat(fixture.anchor); err != nil {
			t.Fatalf("anchor not installed: %v", err)
		}
		if len(state.commands) < 2 || !strings.HasPrefix(state.commands[0], "sudo -n install -m 0644 -- ") {
			t.Fatalf("unexpected trust commands: %v", state.commands)
		}
		if state.commands[1] != "sudo -n update-ca-certificates" {
			t.Fatalf("second command = %q", state.commands[1])
		}
		envText, _ := os.ReadFile(installEnv)
		if !strings.Contains(string(envText), "CA_TRUST_STATE=installed") || !strings.Contains(string(envText), "CA_TRUST_STORE="+fixture.anchor) {
			t.Fatalf("install.env not updated:\n%s", envText)
		}
		if _, err := os.Stat(filepath.Join(installDir, "connector.json")); err != nil {
			t.Fatalf("config not written: %v", err)
		}
	})

	t.Run("untrusted auto install fails with manual command and still completes", func(t *testing.T) {
		fc := newFakeCenter(t, ca)
		fc.addUser("alice", "AlicePassw0rd!", "Alice", false, false)
		pat := fc.mintPAT("alice", "pat")
		outside := t.TempDir()
		patFile := filepath.Join(outside, "pat.txt")
		writeFile(t, patFile, pat+"\n", 0o600)
		caFile := filepath.Join(outside, "installer-ca.crt")
		writeFile(t, caFile, ca.certPEM, 0o600)
		fixture := newTrustFixture(t, "ubuntu", otherCA.certPEM)
		state := &fakeTrustState{sudoOK: false, fixture: fixture}
		installDir := t.TempDir()
		port, mcp := freePortPair(t)
		res := runSetupCmd(t, []string{
			"--non-interactive", "--install-dir", installDir, "--center-url", fc.url, "--ca-file", caFile,
			"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp),
			"--pat-file", patFile,
		}, WithTrustRoot(fixture.root), WithRunCommand(state.run), WithElevated(false))
		if res.code != 0 || res.stderr != "" {
			t.Fatalf("trust failure must not change exit code: exit=%d stderr=%s", res.code, res.stderr)
		}
		if !strings.Contains(res.stdout, "系统信任:    未安装 — 需要 root 或免密 sudo 权限") {
			t.Fatalf("summary should report not installed:\n%s", res.stdout)
		}
		if !strings.Contains(res.stdout, "手工命令: sudo install -m 0644") {
			t.Fatalf("manual command missing:\n%s", res.stdout)
		}
		if strings.Contains(res.stdout, "系统信任:    已安装") || strings.Contains(res.stdout, "系统信任:    已信任") {
			t.Fatalf("must not claim success")
		}
		if _, err := os.Stat(fixture.anchor); err == nil {
			t.Fatalf("anchor must not exist")
		}
		if _, err := os.Stat(filepath.Join(installDir, "connector.json")); err != nil {
			t.Fatalf("setup must still complete: %v", err)
		}
	})

	t.Run("already trusted skips prompt and commands", func(t *testing.T) {
		_, _, state, _, _, res := runCase(t, true, nil, nil)
		if res.code != 0 || res.stderr != "" {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		if !strings.Contains(res.stdout, "系统信任: 部署 CA 已受系统信任") || !strings.Contains(res.stdout, "系统信任:    已信任 — 部署 CA 已受系统信任") {
			t.Fatalf("summary should report already trusted:\n%s", res.stdout)
		}
		if len(state.commands) != 0 {
			t.Fatalf("already trusted ran commands: %v", state.commands)
		}
	})

	t.Run("--no-install-system-ca truly skips checks", func(t *testing.T) {
		_, fixture, state, _, _, res := runCase(t, true, []string{"--no-install-system-ca"}, nil)
		if res.code != 0 {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		if !strings.Contains(res.stdout, "系统信任:    已跳过 — 已跳过系统信任检查与安装（--no-install-system-ca）") {
			t.Fatalf("summary should report skipped:\n%s", res.stdout)
		}
		if strings.Contains(res.stdout, "系统信任:    已信任") || strings.Contains(res.stdout, "部署 CA 已受系统信任") {
			t.Fatalf("skip must not report trusted:\n%s", res.stdout)
		}
		if !strings.Contains(res.stdout, "手工命令: sudo install -m 0644") {
			t.Fatalf("skip should still print manual command")
		}
		if len(state.commands) != 0 {
			t.Fatalf("skip ran commands: %v", state.commands)
		}
		if _, err := os.Stat(fixture.anchor); err == nil {
			t.Fatalf("skip installed anchor")
		}
	})

	t.Run("interactive default yes installs with interactive sudo", func(t *testing.T) {
		term := &scriptedTerminal{tty: true, answers: []scriptedAnswer{
			{fragment: "安装到系统信任", value: ""},
			{fragment: "TLS 证书来源", value: ""},
			{fragment: "连接器身份", value: ""},
		}}
		_, fixture, state, _, _, res := runCase(t, false, nil, term)
		if res.code != 0 || res.stderr != "" {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		if !strings.Contains(res.stdout, "系统信任:    已安装") {
			t.Fatalf("expected installed:\n%s", res.stdout)
		}
		if _, err := os.Stat(fixture.anchor); err != nil {
			t.Fatalf("anchor not installed")
		}
		if len(state.commands) == 0 || strings.HasPrefix(state.commands[0], "sudo -n ") {
			t.Fatalf("interactive install should use interactive sudo, got %v", state.commands)
		}
		if !strings.HasPrefix(state.commands[0], "sudo install -m 0644 -- ") {
			t.Fatalf("unexpected install command: %v", state.commands)
		}
	})

	t.Run("interactive decline leaves trust uninstalled", func(t *testing.T) {
		term := &scriptedTerminal{tty: true, answers: []scriptedAnswer{
			{fragment: "安装到系统信任", value: "n"},
			{fragment: "TLS 证书来源", value: ""},
			{fragment: "连接器身份", value: ""},
		}}
		_, fixture, state, _, _, res := runCase(t, false, nil, term)
		if res.code != 0 {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		if !strings.Contains(res.stdout, "系统信任:    未安装 — 未安装（已选择不安装") || !strings.Contains(res.stdout, "手工命令: sudo install -m 0644") {
			t.Fatalf("unexpected decline summary:\n%s", res.stdout)
		}
		if len(state.commands) != 0 {
			t.Fatalf("decline ran commands: %v", state.commands)
		}
		if _, err := os.Stat(fixture.anchor); err == nil {
			t.Fatalf("declined install wrote anchor")
		}
	})

	t.Run("interactive already trusted does not prompt", func(t *testing.T) {
		term := &scriptedTerminal{tty: true, answers: []scriptedAnswer{
			{fragment: "TLS 证书来源", value: ""},
			{fragment: "连接器身份", value: ""},
		}}
		_, _, state, _, _, res := runCase(t, true, nil, term)
		if res.code != 0 {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		for _, prompt := range term.prompts {
			if strings.Contains(prompt, "安装到系统信任") {
				t.Fatalf("already trusted must not prompt about system trust")
			}
		}
		if len(state.commands) != 0 {
			t.Fatalf("already trusted ran commands: %v", state.commands)
		}
	})

	t.Run("windows certutil CurrentUser and LocalMachine", func(t *testing.T) {
		for _, elevated := range []bool{false, true} {
			fc := newFakeCenter(t, ca)
			fc.addUser("alice", "AlicePassw0rd!", "Alice", false, false)
			pat := fc.mintPAT("alice", "pat")
			outside := t.TempDir()
			patFile := filepath.Join(outside, "pat.txt")
			writeFile(t, patFile, pat+"\n", 0o600)
			caFile := filepath.Join(outside, "installer-ca.crt")
			writeFile(t, caFile, ca.certPEM, 0o600)
			state := &fakeTrustState{winStore: "none"}
			installDir := t.TempDir()
			port, mcp := freePortPair(t)
			res := runSetupCmd(t, []string{
				"--non-interactive", "--install-dir", installDir, "--center-url", fc.url, "--ca-file", caFile,
				"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp),
				"--pat-file", patFile,
			}, WithPlatform("windows"), WithElevated(elevated), WithRunCommand(state.run))
			if res.code != 0 || res.stderr != "" {
				t.Fatalf("windows elevated=%v exit=%d stderr=%s", elevated, res.code, res.stderr)
			}
			if !strings.Contains(res.stdout, "系统信任:    已安装") {
				t.Fatalf("windows elevated=%v expected installed:\n%s", elevated, res.stdout)
			}
			wantPrefix := "certutil -user -addstore Root "
			if elevated {
				wantPrefix = "certutil -addstore Root "
			}
			found := false
			for _, command := range state.commands {
				if strings.HasPrefix(command, wantPrefix) {
					found = true
				}
			}
			if !found {
				t.Fatalf("elevated=%v expected command prefix %q in %v", elevated, wantPrefix, state.commands)
			}
		}
	})
}

func TestSetupMCPPortInteractiveConflictRetry(t *testing.T) {
	ca := newTestCA(t)
	fc := newFakeCenter(t, ca)
	fc.addUser("alice", "AlicePassw0rd!", "Alice", false, false)
	pat := fc.mintPAT("alice", "pat")
	outside := t.TempDir()
	patFile := filepath.Join(outside, "pat.txt")
	writeFile(t, patFile, pat+"\n", 0o600)

	installDir := t.TempDir()
	port, mcp := freePortPair(t)
	term := &scriptedTerminal{tty: true, answers: []scriptedAnswer{
		{fragment: "监听端口", value: fmt.Sprint(port)},
		{fragment: "MCP HTTP 回环端口", value: fmt.Sprint(port)}, // conflict -> retry
		{fragment: "MCP HTTP 回环端口", value: ""},               // accept derived port+1
		{fragment: "TLS 证书来源", value: ""},
		{fragment: "连接器身份", value: ""},
	}}
	res := runSetupCmd(t, []string{
		"--install-dir", installDir, "--center-url", fc.url, "--ca-fingerprint", ca.fingerprint,
		"--listen-host", "127.0.0.1", "--pat-file", patFile,
	}, WithTerminal(term), WithTrustRoot(newTrustFixture(t, "ubuntu", ca.certPEM).root))
	if res.code != 0 {
		t.Fatalf("interactive setup exit=%d stderr=%s stdout=%s", res.code, res.stderr, res.stdout)
	}
	_ = mcp
	cfg := readConfig(t, filepath.Join(installDir, "connector.json"))
	if cfg.ListenPort != port || cfg.MCPListenPort != port+1 {
		t.Fatalf("ports = %d/%d, want %d/%d", cfg.ListenPort, cfg.MCPListenPort, port, port+1)
	}
	if len(term.answers) != 0 {
		t.Fatalf("unused scripted answers: %+v", term.answers)
	}
	assertNoSecrets(t, res.stdout+res.stderr, pat, "AlicePassw0rd!")
}

func TestSetupInteractiveFlowAndCancellation(t *testing.T) {
	ca := newTestCA(t)
	fc := newFakeCenter(t, ca)
	fc.addUser("alice", "AlicePassw0rd!", "Alice", false, false)

	fixture := newTrustFixture(t, "ubuntu", newTestCA(t).certPEM)
	interactivePort, interactiveMCP := freePortPair(t)
	term := &scriptedTerminal{tty: true, answers: []scriptedAnswer{
		{fragment: "安装目录（install-dir）", value: ""},
		{fragment: "中心 URL", value: "3"},
		{fragment: "自定义中心 URL", value: fc.url},
		{fragment: "监听地址", value: "127.0.0.1"},
		{fragment: "监听端口", value: fmt.Sprint(interactivePort)},
		{fragment: "MCP HTTP 回环端口", value: ""},
		{fragment: "CA 信任来源", value: ""},
		{fragment: "CA SHA-256 指纹", value: ca.fingerprint},
		{fragment: "安装到系统信任", value: "n"},
		{fragment: "TLS 证书来源", value: ""},
		{fragment: "连接器身份", value: ""},
		{fragment: "PAT 来源", value: ""},
		{fragment: "中心用户名", value: "alice"},
		{fragment: "密码（不回显）", value: "AlicePassw0rd!", secret: true},
	}}
	// Default install dir is the cwd; use a dedicated tmp cwd.
	installDir := t.TempDir()
	res := runSetupCmd(t, nil, WithTerminal(term), WithCwd(installDir), WithTrustRoot(fixture.root), WithStdinTTY(true))
	if res.code != 0 {
		t.Fatalf("interactive setup exit=%d stderr=%s\nstdout=%s", res.code, res.stderr, res.stdout)
	}
	cfg := readConfig(t, filepath.Join(installDir, "connector.json"))
	if cfg.ListenPort != interactivePort || cfg.MCPListenPort != interactiveMCP {
		t.Fatalf("interactive listen/mcp = %d/%d, want %d/%d", cfg.ListenPort, cfg.MCPListenPort, interactivePort, interactiveMCP)
	}
	if len(term.answers) != 0 {
		t.Fatalf("unused scripted answers: %+v", term.answers)
	}
	wantPrompts := []string{"安装目录", "中心 URL", "监听地址", "监听端口", "MCP HTTP 回环端口", "CA 信任来源", "CA SHA-256 指纹", "安装到系统信任", "TLS 证书来源", "连接器身份", "PAT 来源", "中心用户名", "密码"}
	joined := strings.Join(term.prompts, "\n")
	for _, want := range wantPrompts {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing prompt %q in:\n%s", want, joined)
		}
	}
	if !strings.Contains(strings.Join(term.prompts, "\n"), "1=localhost") || !strings.Contains(strings.Join(term.prompts, "\n"), "center.feedstock.internal") {
		t.Fatalf("center URL prompt should present menu choices")
	}
	assertNoSecrets(t, res.stdout+res.stderr, "AlicePassw0rd!", "BEGIN PRIVATE KEY")

	// EOF (no answer) cancels without writing artifacts and exits 2.
	dirEOF := t.TempDir()
	termEOF := &scriptedTerminal{tty: true, answers: []scriptedAnswer{
		{fragment: "中心 URL", value: fc.url},
	}}
	res = runSetupCmd(t, nil, WithTerminal(termEOF), WithCwd(dirEOF), WithTrustRoot(fixture.root), WithStdinTTY(true))
	if res.code != 2 {
		t.Fatalf("EOF exit = %d, want 2 (stderr=%s)", res.code, res.stderr)
	}
	if _, err := os.Stat(filepath.Join(dirEOF, "connector.json")); err == nil {
		t.Fatalf("EOF wrote connector.json")
	}

	// Ctrl+C / interrupt exits 130 and writes nothing.
	dirInt := t.TempDir()
	termInt := &scriptedTerminal{tty: true, interrupt: true}
	res = runSetupCmd(t, nil, WithTerminal(termInt), WithCwd(dirInt), WithTrustRoot(fixture.root), WithStdinTTY(true))
	if res.code != 130 {
		t.Fatalf("interrupt exit = %d, want 130 (stderr=%s)", res.code, res.stderr)
	}
	if !strings.Contains(res.stderr, "已取消 setup") {
		t.Fatalf("interrupt stderr = %s", res.stderr)
	}
	if _, err := os.Stat(filepath.Join(dirInt, "connector.json")); err == nil {
		t.Fatalf("interrupt wrote connector.json")
	}
}

func TestSetupExistingCertErrorsAndIssueFailures(t *testing.T) {
	ca := newTestCA(t)
	otherCA := newTestCA(t)

	newCenter := func(t *testing.T) (*fakeCenter, string, string) {
		fc := newFakeCenter(t, ca)
		fc.addUser("alice", "AlicePassw0rd!", "Alice", false, false)
		pat := fc.mintPAT("alice", "pat")
		outside := t.TempDir()
		patFile := filepath.Join(outside, "pat.txt")
		writeFile(t, patFile, pat+"\n", 0o600)
		return fc, outside, patFile
	}

	run := func(t *testing.T, fc *fakeCenter, patFile string, extra ...string) runResult {
		t.Helper()
		dir := t.TempDir()
		port, mcp := freePortPair(t)
		args := []string{
			"--non-interactive", "--no-install-system-ca", "--install-dir", dir, "--center-url", fc.url,
			"--ca-fingerprint", ca.fingerprint,
			"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp),
			"--pat-file", patFile,
		}
		args = append(args, extra...)
		return runSetupCmd(t, args)
	}

	t.Run("issue unavailable gives fallback guidance", func(t *testing.T) {
		fc, _, patFile := newCenter(t)
		fc.issueFault = "unavailable"
		res := run(t, fc, patFile)
		if res.code != 1 || !strings.Contains(res.stderr, "--tls-cert-file") || !strings.Contains(res.stderr, "CONNECTOR_CA_KEY_FILE") {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
	})
	t.Run("issue SAN rejection is actionable", func(t *testing.T) {
		fc, _, patFile := newCenter(t)
		fc.issueFault = "san_not_allowed"
		res := run(t, fc, patFile)
		if res.code != 1 || !strings.Contains(res.stderr, "中心拒绝了请求的 SAN") || !strings.Contains(res.stderr, "CONNECTOR_CERT_ALLOWED_DOMAINS") {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
	})
	t.Run("issue invalid JSON is a protocol failure", func(t *testing.T) {
		fc, _, patFile := newCenter(t)
		fc.issueFault = "bad_json"
		res := run(t, fc, patFile)
		if res.code != 1 || !strings.Contains(res.stderr, "证书签发响应无法解析") {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
	})
	t.Run("tampered issued certificate is rejected", func(t *testing.T) {
		fc, _, patFile := newCenter(t)
		fc.issueFault = "tamper_fingerprint"
		res := run(t, fc, patFile)
		if res.code != 1 || !strings.Contains(res.stderr, "签发的证书校验失败") {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
	})
	t.Run("tampered SAN is rejected", func(t *testing.T) {
		fc, _, patFile := newCenter(t)
		fc.issueFault = "tamper_san"
		res := run(t, fc, patFile)
		if res.code != 1 || !strings.Contains(res.stderr, "SAN 与请求不一致") {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
	})
	t.Run("existing cert from wrong CA is an input error", func(t *testing.T) {
		fc, outside, patFile := newCenter(t)
		key := generateRSAKey(t)
		leaf := otherCA.issueLeaf(t, []string{"dns:localhost", "ip:127.0.0.1"}, key, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour), true)
		certFile := filepath.Join(outside, "wrong-ca.crt")
		keyFile := filepath.Join(outside, "key.pem")
		writeFile(t, certFile, leaf.certPEM, 0o600)
		writeFile(t, keyFile, key.privateKeyPEM, 0o600)
		res := run(t, fc, patFile, "--tls-cert-file", certFile, "--tls-key-file", keyFile)
		if res.code != 2 || !strings.Contains(res.stderr, "已有 TLS 证书校验失败") {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		if len(fc.requestsFor("/api/v1/connectors/certificate/issue")) != 0 {
			t.Fatalf("existing-cert path must not call certificate/issue")
		}
	})
}

// TestSetupCreatedConfigIsLoadableByService ensures the written config passes the
// connector's own loader and does not leak through malformed JSON.
func TestSetupCreatedConfigIsLoadableByService(t *testing.T) {
	ca := newTestCA(t)
	fc := newFakeCenter(t, ca)
	fc.addUser("alice", "AlicePassw0rd!", "Alice", false, false)
	pat := fc.mintPAT("alice", "pat")
	outside := t.TempDir()
	patFile := filepath.Join(outside, "pat.txt")
	writeFile(t, patFile, pat+"\n", 0o600)
	dir := t.TempDir()
	port, mcp := freePortPair(t)
	res := runSetupCmd(t, baseSetupArgs(fc, dir, port, mcp, ca.fingerprint, patFile))
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "connector.json"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("config is not valid JSON: %v", err)
	}
	for _, key := range []string{"connector_id", "credential", "center_url", "ca_cert_file", "listen_host", "listen_port", "mcp_listen_port", "tls_cert_file", "tls_key_file", "public_fetch_origin", "external_ip", "extra_sans", "local_api_url", "storage_dir", "allowed_origins", "software_version", "heartbeat_interval_ms"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("config missing field %q", key)
		}
	}
	if _, ok := decoded["pat"]; ok {
		t.Fatalf("config must not include pat")
	}
	// Extra temporary files must not remain next to the config.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp-") {
			t.Fatalf("temporary artifact left behind: %s", entry.Name())
		}
	}
}

func TestSetupAuthErrorsAndEnvFallbacks(t *testing.T) {
	ca := newTestCA(t)
	fc := newFakeCenter(t, ca)
	fc.addUser("alice", "AlicePassw0rd!", "Alice", false, false)
	pat := fc.mintPAT("alice", "pat")
	outside := t.TempDir()
	caFile := filepath.Join(outside, "installer-ca.crt")
	writeFile(t, caFile, ca.certPEM, 0o600)

	t.Run("wrong password exits 1 without echo", func(t *testing.T) {
		dir := t.TempDir()
		port, mcp := freePortPair(t)
		passwordFile := filepath.Join(outside, "wrong-password.txt")
		writeFile(t, passwordFile, "WrongPassw0rd!\n", 0o600)
		res := runSetupCmd(t, []string{
			"--non-interactive", "--no-install-system-ca", "--install-dir", dir, "--center-url", fc.url,
			"--ca-file", caFile, "--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp),
			"--username", "alice", "--password-file", passwordFile,
		})
		if res.code != 1 || !strings.Contains(res.stderr, "登录失败") {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		assertNoSecrets(t, res.stdout+res.stderr, "WrongPassw0rd!")
		if _, err := os.Stat(filepath.Join(dir, "connector.json")); err == nil {
			t.Fatalf("config written after login failure")
		}
	})

	t.Run("invalid PAT exits 1 without echo", func(t *testing.T) {
		dir := t.TempDir()
		port, mcp := freePortPair(t)
		badPatFile := filepath.Join(outside, "bad-pat.txt")
		writeFile(t, badPatFile, "fspat_this_token_is_not_known\n", 0o600)
		res := runSetupCmd(t, []string{
			"--non-interactive", "--no-install-system-ca", "--install-dir", dir, "--center-url", fc.url,
			"--ca-file", caFile, "--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp),
			"--pat-file", badPatFile,
		})
		if res.code != 1 || !strings.Contains(res.stderr, "已有 PAT 无效或已过期") {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		assertNoSecrets(t, res.stdout+res.stderr, "fspat_this_token_is_not_known")
	})

	t.Run("password-stdin login", func(t *testing.T) {
		dir := t.TempDir()
		port, mcp := freePortPair(t)
		var stdout, stderr bytes.Buffer
		code := Run([]string{
			"--non-interactive", "--no-install-system-ca", "--install-dir", dir, "--center-url", fc.url,
			"--ca-file", caFile, "--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp),
			"--username", "alice", "--password-stdin",
		},
			WithIO(strings.NewReader("AlicePassw0rd!\n"), &stdout, &stderr),
			WithEnv([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}),
		)
		if code != 0 {
			t.Fatalf("password-stdin exit=%d stderr=%s", code, stderr.String())
		}
		if _, err := os.Stat(filepath.Join(dir, "connector.json")); err != nil {
			t.Fatalf("connector.json missing: %v", err)
		}
		assertNoSecrets(t, stdout.String()+stderr.String(), "AlicePassw0rd!")
	})

	t.Run("environment fallbacks", func(t *testing.T) {
		dir := t.TempDir()
		port, mcp := freePortPair(t)
		res := runSetupCmd(t, []string{
			"--non-interactive", "--no-install-system-ca", "--install-dir", dir,
			"--listen-host", "127.0.0.1", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp),
		}, WithEnv([]string{
			"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(),
			"FEEDSTOCK_CENTER_URL=" + fc.url,
			"FEEDSTOCK_CA_FINGERPRINT=" + ca.fingerprint,
			"FEEDSTOCK_PAT=" + pat,
		}))
		if res.code != 0 || res.stderr != "" {
			t.Fatalf("env fallback exit=%d stderr=%s", res.code, res.stderr)
		}
		cfg := readConfig(t, filepath.Join(dir, "connector.json"))
		if cfg.CenterURL != fc.url {
			t.Fatalf("center url env not used: %s", cfg.CenterURL)
		}
		if got := readFileTrim(t, filepath.Join(dir, "secrets", "pat.txt")); got != pat {
			t.Fatalf("env PAT not written")
		}
		assertNoSecrets(t, res.stdout+res.stderr, pat, "BEGIN PRIVATE KEY")
	})
}

func TestSetupCrossDeviceSANConfiguration(t *testing.T) {
	ca := newTestCA(t)
	fc := newFakeCenter(t, ca)
	fc.addUser("alice", "AlicePassw0rd!", "Alice", false, false)
	pat := fc.mintPAT("alice", "pat")
	outside := t.TempDir()
	patFile := filepath.Join(outside, "pat.txt")
	writeFile(t, patFile, pat+"\n", 0o600)
	dir := t.TempDir()
	port, mcp := freePortPair(t)
	res := runSetupCmd(t, []string{
		"--non-interactive", "--no-install-system-ca", "--install-dir", dir, "--center-url", fc.url,
		"--ca-fingerprint", ca.fingerprint, "--pat-file", patFile,
		"--listen-host", "0.0.0.0", "--listen-port", fmt.Sprint(port), "--mcp-port", fmt.Sprint(mcp),
		"--external-ip", "10.0.0.51",
		"--public-fetch-origin", fmt.Sprintf("https://connector.example.internal:%d", port),
		"--extra-san", "dns:connector.example.internal",
		"--allowed-origins", fc.url,
	})
	if res.code != 0 {
		t.Fatalf("cross-device setup exit=%d stderr=%s", res.code, res.stderr)
	}
	cfg := readConfig(t, filepath.Join(dir, "connector.json"))
	if cfg.ExternalIP != "10.0.0.51" || cfg.PublicFetchOrigin != fmt.Sprintf("https://connector.example.internal:%d", port) {
		t.Fatalf("external/public config mismatch: %+v", cfg)
	}
	if len(cfg.ExtraSANs) != 1 || cfg.ExtraSANs[0] != "dns:connector.example.internal" {
		t.Fatalf("extra_sans = %v", cfg.ExtraSANs)
	}
	if len(cfg.AllowedOrigins) != 1 || cfg.AllowedOrigins[0] != fc.url {
		t.Fatalf("allowed_origins should be the explicit value: %v", cfg.AllowedOrigins)
	}
	leaf := parseCertPEM(t, readFileTrim(t, cfg.TLSCertFile)+"\n")
	sans := sanSetOf(leaf)
	for _, want := range []string{"dns:localhost", "ip:127.0.0.1", "ip:10.0.0.51", "dns:connector.example.internal", "dns:" + connectorDomainFor(cfg.ConnectorID)} {
		if !sans[want] {
			t.Fatalf("issued cert SANs %v missing %q", sans, want)
		}
	}
	// The public fetch origin host is covered by extra_sans.
	if !strings.Contains(res.stdout, "对外取数:    https://connector.example.internal:") {
		t.Fatalf("summary missing public fetch origin:\n%s", res.stdout)
	}
}

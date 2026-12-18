package mcp

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func baseStdioArgs(t *testing.T) []string {
	t.Helper()
	return []string{"--center-url", "https://localhost:8443", "--download-dir", downloadDir(t)}
}

func baseHTTPArgs(t *testing.T, extra ...string) []string {
	t.Helper()
	args := []string{"--transport", "http", "--center-url", "https://localhost:8443", "--download-dir", downloadDir(t)}
	return append(args, extra...)
}

func mustParseConfig(t *testing.T, args []string, env map[string]string) Config {
	t.Helper()
	cfg, action, err := parseConfig(args, envMap(env))
	if err != nil {
		t.Fatalf("parseConfig(%v): %v", args, err)
	}
	if action != actionRun {
		t.Fatalf("parseConfig(%v) action = %v, want run", args, action)
	}
	return cfg
}

func wantConfigError(t *testing.T, args []string, env map[string]string, contains string) {
	t.Helper()
	_, _, err := parseConfig(args, envMap(env))
	if err == nil {
		t.Fatalf("parseConfig(%v) succeeded, want error", args)
	}
	if contains != "" && !strings.Contains(err.Error(), contains) {
		t.Fatalf("error %q does not mention %q", err.Error(), contains)
	}
}

func TestConfigRequiredAndDefaults(t *testing.T) {
	dir := downloadDir(t)
	env := map[string]string{"FEEDSTOCK_MCP_PAT": "pat-from-env"}
	cfg := mustParseConfig(t, []string{"--center-url", "https://localhost:8443/", "--download-dir", dir}, env)
	if cfg.Transport != "stdio" || cfg.CenterURL != "https://localhost:8443" {
		t.Fatalf("unexpected cfg: %+v", cfg)
	}
	if cfg.PAT != "pat-from-env" || cfg.DownloadDir != dir || cfg.MaxDownloadBytes != 1073741824 {
		t.Fatalf("unexpected cfg defaults: %+v", cfg)
	}

	// 环境变量提供所有必填项；CLI 覆盖环境变量。
	env2 := map[string]string{
		"FEEDSTOCK_MCP_PAT":          "env-pat",
		"FEEDSTOCK_CENTER_URL":       "https://env.example:9443",
		"FEEDSTOCK_MCP_DOWNLOAD_DIR": dir,
		"FEEDSTOCK_MCP_TRANSPORT":    "stdio",
	}
	cfg = mustParseConfig(t, []string{"--center-url", "https://cli.example"}, env2)
	if cfg.CenterURL != "https://cli.example" || cfg.PAT != "env-pat" {
		t.Fatalf("precedence wrong: %+v", cfg)
	}

	// 必填缺失。
	wantConfigError(t, []string{"--download-dir", dir}, env, "center")
	wantConfigError(t, []string{"--center-url", "https://localhost:8443"}, env, "download")
	wantConfigError(t, []string{"--center-url", "https://localhost:8443", "--download-dir", dir}, map[string]string{}, "PAT")
	// stdio 显式无关参数。
	wantConfigError(t, append(baseStdioArgs(t), "--listen", "127.0.0.1:9000"), env, "--listen")
	wantConfigError(t, append(baseStdioArgs(t), "--tls-cert", "x"), env, "--tls-cert")
	wantConfigError(t, append(baseStdioArgs(t), "--allowed-origin", "https://a.example"), env, "--allowed-origin")
	// 不支持位置参数/未知参数/缺失值/非法枚举。
	wantConfigError(t, append(baseStdioArgs(t), "extra"), env, "positional")
	wantConfigError(t, append(baseStdioArgs(t), "--pat=super-secret-value"), env, "unknown option")
	wantConfigError(t, append(baseStdioArgs(t), "--transport"), env, "missing value")
	wantConfigError(t, []string{"--transport", "tcp", "--center-url", "https://x", "--download-dir", dir}, env, "transport")
	// 等号形式与重复 allowed-origin。
	cfg = mustParseConfig(t, []string{"--transport=http", "--center-url=https://x.example", "--download-dir=" + dir, "--allowed-origin=https://a.example", "--allowed-origin", "https://b.example:8443/"}, map[string]string{})
	if cfg.Transport != "http" || cfg.Listen != "127.0.0.1:8765" || len(cfg.AllowedOrigins) != 2 {
		t.Fatalf("unexpected http cfg: %+v", cfg)
	}
	if cfg.AllowedOrigins[0] != "https://a.example" || cfg.AllowedOrigins[1] != "https://b.example:8443" {
		t.Fatalf("origins = %v", cfg.AllowedOrigins)
	}
}

func TestConfigUnknownOptionDoesNotEchoValue(t *testing.T) {
	dir := downloadDir(t)
	args := []string{"--center-url", "https://localhost:8443", "--download-dir", dir, "--pat=super-secret-value"}
	var out, errOut bytes.Buffer
	code := Run(context.Background(), args, strings.NewReader(""), &out, &errOut, func(string) string { return "env-secret-pat" })
	if code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if strings.Contains(errOut.String(), "super-secret-value") || strings.Contains(errOut.String(), "env-secret-pat") {
		t.Fatalf("config error leaked a secret value: %q", errOut.String())
	}
	if !strings.Contains(errOut.String(), "--pat") {
		t.Fatalf("config error should name the option: %q", errOut.String())
	}
}

func TestConfigPATSources(t *testing.T) {
	dir := downloadDir(t)
	patFile := filepath.Join(t.TempDir(), "pat")
	if err := os.WriteFile(patFile, []byte("  file-pat-value \r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 文件来源优先于环境变量。
	cfg := mustParseConfig(t, []string{"--center-url", "https://x", "--download-dir", dir, "--pat-file", patFile}, map[string]string{"FEEDSTOCK_MCP_PAT": "env-pat"})
	if cfg.PAT != "file-pat-value" {
		t.Fatalf("PAT = %q, want trimmed file value", cfg.PAT)
	}
	// 仅环境变量文件路径。
	cfg = mustParseConfig(t, []string{"--center-url", "https://x", "--download-dir", dir}, map[string]string{"FEEDSTOCK_MCP_PAT_FILE": patFile, "FEEDSTOCK_MCP_PAT": "env-pat"})
	if cfg.PAT != "file-pat-value" {
		t.Fatalf("PAT = %q, want file value from env file", cfg.PAT)
	}
	// 环境变量 PAT 去空白；全空白视为未提供。
	cfg = mustParseConfig(t, []string{"--center-url", "https://x", "--download-dir", dir}, map[string]string{"FEEDSTOCK_MCP_PAT": "  env-pat  "})
	if cfg.PAT != "env-pat" {
		t.Fatalf("PAT = %q", cfg.PAT)
	}
	wantConfigError(t, []string{"--center-url", "https://x", "--download-dir", dir}, map[string]string{"FEEDSTOCK_MCP_PAT": "   "}, "PAT")
	// 文件优先级高但不可读/空/控制字符/目录 → 错误（不回退 env）。
	empty := filepath.Join(t.TempDir(), "empty")
	_ = os.WriteFile(empty, []byte(" \n"), 0o600)
	ctrl := filepath.Join(t.TempDir(), "ctrl")
	_ = os.WriteFile(ctrl, []byte("abc\x00def"), 0o600)
	tooLong := filepath.Join(t.TempDir(), "long")
	_ = os.WriteFile(tooLong, []byte(strings.Repeat("a", 4097)), 0o600)
	for _, file := range []string{empty, ctrl, tooLong, t.TempDir(), filepath.Join(t.TempDir(), "missing")} {
		wantConfigError(t, []string{"--center-url", "https://x", "--download-dir", dir, "--pat-file", file}, map[string]string{"FEEDSTOCK_MCP_PAT": "env-pat"}, "PAT")
	}
	// 环境变量 PAT 含控制字符或超长。
	wantConfigError(t, []string{"--center-url", "https://x", "--download-dir", dir}, map[string]string{"FEEDSTOCK_MCP_PAT": "abc\x01def"}, "PAT")
	wantConfigError(t, []string{"--center-url", "https://x", "--download-dir", dir}, map[string]string{"FEEDSTOCK_MCP_PAT": strings.Repeat("a", 4097)}, "PAT")
	// HTTP 模式忽略 PAT 环境变量且禁止 --pat-file。
	cfg = mustParseConfig(t, baseHTTPArgs(t), map[string]string{"FEEDSTOCK_MCP_PAT": "env-pat", "FEEDSTOCK_MCP_PAT_FILE": "/nonexistent/secret"})
	if cfg.PAT != "" {
		t.Fatalf("HTTP mode must not use a startup PAT: %q", cfg.PAT)
	}
	wantConfigError(t, baseHTTPArgs(t, "--pat-file", patFile), map[string]string{}, "--pat-file")
}

func TestConfigCenterURLValidation(t *testing.T) {
	dir := downloadDir(t)
	env := map[string]string{"FEEDSTOCK_MCP_PAT": "pat"}
	valid := []string{
		"https://localhost:8443",
		"https://localhost:8443/",
		"https://center.internal",
		"https://127.0.0.1:8443",
		"https://[::1]:8443",
	}
	for _, raw := range valid {
		if _, _, err := parseConfig([]string{"--center-url", raw, "--download-dir", dir}, envMap(env)); err != nil {
			t.Errorf("center URL %q rejected: %v", raw, err)
		}
	}
	invalid := []string{
		"http://localhost:8443",
		"https://",
		"https://user:pass@localhost:8443",
		"https://localhost:8443/api/v1",
		"https://localhost:8443/?a=1",
		"https://localhost:8443/#frag",
		"https://localhost:8443#",
		"https://localhost:8443?",
		"https://localhost:8443//",
		"localhost:8443",
		"https://" + strings.Repeat("a", 2050),
		"ftp://localhost",
	}
	for _, raw := range invalid {
		if _, _, err := parseConfig([]string{"--center-url", raw, "--download-dir", dir}, envMap(env)); err == nil {
			t.Errorf("center URL %q accepted, want error", raw)
		}
	}
}

func TestConfigDownloadDir(t *testing.T) {
	env := map[string]string{"FEEDSTOCK_MCP_PAT": "pat"}
	parent := t.TempDir()
	// 不存在 → 递归创建 0700。
	created := filepath.Join(parent, "a", "b", "downloads")
	cfg := mustParseConfig(t, []string{"--center-url", "https://x", "--download-dir", created}, env)
	if cfg.DownloadDir != created {
		t.Fatalf("DownloadDir = %q", cfg.DownloadDir)
	}
	info, err := os.Stat(created)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("created dir mode = %v, err=%v", info.Mode().Perm(), err)
	}
	// 已存在 0700 通过；0755 拒绝且不修改权限。
	good := downloadDir(t)
	if _, _, err := parseConfig([]string{"--center-url", "https://x", "--download-dir", good}, envMap(env)); err != nil {
		t.Fatalf("0700 dir rejected: %v", err)
	}
	bad := filepath.Join(t.TempDir(), "bad")
	if err := os.Mkdir(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	wantConfigError(t, []string{"--center-url", "https://x", "--download-dir", bad}, env, "download")
	info, _ = os.Stat(bad)
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("existing dir permissions were modified: %v", info.Mode().Perm())
	}
	// 文件系统根目录、普通文件、指向 0755 目录的符号链接均拒绝。
	wantConfigError(t, []string{"--center-url", "https://x", "--download-dir", "/"}, env, "root")
	file := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(file, []byte("x"), 0o600)
	wantConfigError(t, []string{"--center-url", "https://x", "--download-dir", file}, env, "download")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(bad, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	wantConfigError(t, []string{"--center-url", "https://x", "--download-dir", link}, env, "download")
	// 指向 0700 目录的符号链接：使用解析后的真实路径。
	link2 := filepath.Join(t.TempDir(), "link2")
	if err := os.Symlink(good, link2); err != nil {
		t.Fatal(err)
	}
	cfg = mustParseConfig(t, []string{"--center-url", "https://x", "--download-dir", link2}, env)
	resolved, _ := filepath.EvalSymlinks(good)
	if cfg.DownloadDir != resolved {
		t.Fatalf("symlink DownloadDir = %q, want resolved %q", cfg.DownloadDir, resolved)
	}
	// 相对路径按 cwd 解析为绝对路径。
	cwd, _ := os.Getwd()
	rel := filepath.Join("..", "..", "..", "tmp", "mcp-download-rel-"+filepath.Base(t.TempDir()))
	t.Cleanup(func() { _ = os.RemoveAll(rel) })
	cfg = mustParseConfig(t, []string{"--center-url", "https://x", "--download-dir", rel}, env)
	wantAbs := filepath.Join(cwd, rel)
	if cfg.DownloadDir != wantAbs {
		t.Fatalf("relative DownloadDir = %q, want %q", cfg.DownloadDir, wantAbs)
	}
}

func TestConfigCAAndMaxDownloadBytes(t *testing.T) {
	dir := downloadDir(t)
	env := map[string]string{"FEEDSTOCK_MCP_PAT": "pat", "FEEDSTOCK_MCP_DOWNLOAD_DIR": dir}

	// 合法 CA。
	caCert := newTestPKI(t)
	cfg := mustParseConfig(t, []string{"--center-url", "https://x", "--ca-file", caCert.caFile}, env)
	if cfg.CAPool == nil || cfg.CAFile != caCert.caFile {
		t.Fatalf("CA not configured: %+v", cfg)
	}
	// 非法/缺失/空 CA。
	garbage := filepath.Join(t.TempDir(), "garbage")
	_ = os.WriteFile(garbage, []byte("not a pem"), 0o600)
	for _, f := range []string{garbage, filepath.Join(t.TempDir(), "missing"), t.TempDir()} {
		wantConfigError(t, []string{"--center-url", "https://x", "--ca-file", f}, env, "CA")
	}
	// 环境变量 CA。
	cfg = mustParseConfig(t, []string{"--center-url", "https://x"}, map[string]string{"FEEDSTOCK_MCP_PAT": "pat", "FEEDSTOCK_MCP_DOWNLOAD_DIR": dir, "FEEDSTOCK_MCP_CA_FILE": caCert.caFile})
	if cfg.CAPool == nil {
		t.Fatalf("env CA not loaded")
	}

	// max-download-bytes：默认、显式、等号、范围校验。
	cfg = mustParseConfig(t, []string{"--center-url", "https://x", "--download-dir", dir, "--max-download-bytes", "1024"}, map[string]string{"FEEDSTOCK_MCP_PAT": "pat"})
	if cfg.MaxDownloadBytes != 1024 {
		t.Fatalf("max bytes = %d", cfg.MaxDownloadBytes)
	}
	cfg = mustParseConfig(t, []string{"--center-url", "https://x", "--download-dir", dir, "--max-download-bytes=9223372036854775807"}, map[string]string{"FEEDSTOCK_MCP_PAT": "pat"})
	if cfg.MaxDownloadBytes != 9223372036854775807 {
		t.Fatalf("max bytes max = %d", cfg.MaxDownloadBytes)
	}
	for _, bad := range []string{"0", "-1", "1.5", "abc", "9223372036854775808"} {
		wantConfigError(t, []string{"--center-url", "https://x", "--download-dir", dir, "--max-download-bytes", bad}, map[string]string{"FEEDSTOCK_MCP_PAT": "pat"}, "max-download-bytes")
	}
}

func TestConfigHTTPListenTLSAndOrigins(t *testing.T) {
	// 默认监听回环、无 TLS。
	cfg := mustParseConfig(t, baseHTTPArgs(t), nil)
	if cfg.Listen != "127.0.0.1:8765" || !cfg.ListenLoopback || cfg.TLSCert != nil {
		t.Fatalf("default listen cfg: %+v", cfg)
	}
	// localhost / 127/8 / ::1 视为回环；无需 TLS。
	for _, addr := range []string{"localhost:8765", "127.0.0.1:1", "127.9.8.7:65535", "[::1]:8765", "[::ffff:127.0.0.1]:8765"} {
		c := mustParseConfig(t, baseHTTPArgs(t, "--listen", addr), nil)
		if !c.ListenLoopback {
			t.Errorf("listen %q should be loopback", addr)
		}
	}
	// 非回环：无证书 -> 错误；只给一半 -> 错误；证书不匹配 -> 错误。
	for _, addr := range []string{"0.0.0.0:8765", ":8765", "[::]:8765", "192.168.1.10:8765", "example.internal:8765"} {
		if _, _, err := parseConfig(append(baseHTTPArgs(t), "--listen", addr), envMap(nil)); err == nil {
			t.Errorf("non-loopback %q without TLS accepted", addr)
		}
	}
	pki := newTestPKI(t)
	other := newTestPKI(t)
	cfg = mustParseConfig(t, baseHTTPArgs(t, "--listen", "0.0.0.0:8443", "--tls-cert", pki.leafCertFile, "--tls-key", pki.leafKeyFile), nil)
	if cfg.ListenLoopback || cfg.TLSCert == nil || cfg.Listen != "0.0.0.0:8443" {
		t.Fatalf("non-loopback TLS cfg: %+v", cfg)
	}
	// 回环 + TLS 也以 HTTPS 服务。
	cfg = mustParseConfig(t, baseHTTPArgs(t, "--tls-cert", pki.leafCertFile, "--tls-key", pki.leafKeyFile), nil)
	if cfg.TLSCert == nil {
		t.Fatalf("loopback TLS cfg missing cert")
	}
	wantConfigError(t, baseHTTPArgs(t, "--listen", "0.0.0.0:8443", "--tls-cert", pki.leafCertFile), nil, "--tls-key")
	wantConfigError(t, baseHTTPArgs(t, "--listen", "0.0.0.0:8443", "--tls-cert", pki.leafCertFile, "--tls-key", other.leafKeyFile), nil, "TLS")
	wantConfigError(t, baseHTTPArgs(t, "--tls-cert", filepath.Join(t.TempDir(), "no"), "--tls-key", pki.leafKeyFile), nil, "TLS")
	// 非法监听地址/端口。
	for _, bad := range []string{"127.0.0.1", "127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1:abc", ":http", "127.0.0.1:80:90"} {
		wantConfigError(t, baseHTTPArgs(t, "--listen", bad), nil, "listen")
	}
	// http 环境下 PAT 环境变量忽略；stdio 环境下 HTTP 专属环境变量忽略。
	cfg = mustParseConfig(t, baseHTTPArgs(t), map[string]string{"FEEDSTOCK_MCP_PAT_FILE": "/nope", "FEEDSTOCK_MCP_PAT": "pat"})
	if !cfg.ListenLoopback || cfg.Listen != "127.0.0.1:8765" || cfg.PAT != "" {
		t.Fatalf("http env handling wrong: %+v", cfg)
	}
	stdioEnv := map[string]string{
		"FEEDSTOCK_MCP_PAT":                "pat",
		"FEEDSTOCK_MCP_LISTEN":             "0.0.0.0:9999",
		"FEEDSTOCK_MCP_TLS_CERT":           "/nonexistent/cert",
		"FEEDSTOCK_MCP_ALLOWED_ORIGINS":    "not-an-origin",
		"FEEDSTOCK_MCP_MAX_DOWNLOAD_BYTES": "2048",
	}
	cfg = mustParseConfig(t, baseStdioArgs(t), stdioEnv)
	if cfg.Transport != "stdio" || cfg.MaxDownloadBytes != 2048 || cfg.Listen != "" || cfg.TLSCert != nil || len(cfg.AllowedOrigins) != 0 {
		t.Fatalf("stdio env handling wrong: %+v", cfg)
	}

	// Origin 列表：CLI 优先于 env、env 逗号分隔、规范化与匹配。
	cfg = mustParseConfig(t, baseHTTPArgs(t, "--allowed-origin", "HTTPS://A.Example/", "--allowed-origin", "https://b.example:8443"), map[string]string{"FEEDSTOCK_MCP_ALLOWED_ORIGINS": "https://ignored.example"})
	if len(cfg.AllowedOrigins) != 2 || cfg.AllowedOrigins[0] != "https://a.example" {
		t.Fatalf("allowed origins = %v", cfg.AllowedOrigins)
	}
	cfg = mustParseConfig(t, baseHTTPArgs(t), map[string]string{"FEEDSTOCK_MCP_ALLOWED_ORIGINS": " https://a.example , https://b.example:8443/ "})
	if len(cfg.AllowedOrigins) != 2 {
		t.Fatalf("env allowed origins = %v", cfg.AllowedOrigins)
	}
	for _, bad := range []string{"https://a.example/path", "https://u:p@a.example", "https://a.example?q=1", "https://a.example#f", "https://a.example#", "https://a.example?", "null", "a.example", "", "https://a.example//"} {
		if _, _, err := parseConfig(append(baseHTTPArgs(t), "--allowed-origin", bad), envMap(nil)); err == nil {
			t.Errorf("invalid origin %q accepted", bad)
		}
	}
	if !matchOrigin(cfg.AllowedOrigins, "https://A.EXAMPLE/") || !matchOrigin(cfg.AllowedOrigins, "https://b.example:8443") {
		t.Fatalf("matchOrigin failed for allowed origins %v", cfg.AllowedOrigins)
	}
	for _, bad := range []string{"null", "https://a.example:443", "http://a.example", "https://a.example.evil", "https://a.example/p", "", "https://a.example?x"} {
		if matchOrigin(cfg.AllowedOrigins, bad) {
			t.Errorf("matchOrigin accepted %q", bad)
		}
	}
}

func TestConfigExitCodeTwoForBadConfig(t *testing.T) {
	dir := downloadDir(t)
	cases := [][]string{
		{"--center-url", "http://insecure.example", "--download-dir", dir},
		{"--center-url", "https://x", "--download-dir", dir, "--max-download-bytes", "0"},
		{"--transport", "http", "--center-url", "https://x", "--download-dir", dir, "--listen", "0.0.0.0:9999"},
	}
	for _, args := range cases {
		var out, errOut bytes.Buffer
		code := Run(context.Background(), args, strings.NewReader(""), &out, &errOut, envMap(map[string]string{"FEEDSTOCK_MCP_PAT": "pat"}))
		if code != 2 {
			t.Errorf("args %v exit = %d, want 2 (stderr=%q)", args, code, errOut.String())
		}
		if out.Len() != 0 {
			t.Errorf("args %v wrote to stdout on config error: %q", args, out.String())
		}
		if strings.Contains(errOut.String(), "pat") && strings.Contains(errOut.String(), "secret") {
			t.Errorf("stderr leaked secret: %q", errOut.String())
		}
	}
}

// newTestPKI 生成测试 CA 与 127.0.0.1/localhost 叶证书（用于 fake 中心、fake 连接器与入站 TLS）。
type testPKI struct {
	caFile       string
	caPEM        []byte
	caCert       *x509.Certificate
	leafCert     *x509.Certificate
	leafKey      *ecdsa.PrivateKey
	leafCertFile string
	leafKeyFile  string
	serverCert   tlsCertificate
}

type tlsCertificate struct {
	certPEM []byte
	keyPEM  []byte
}

func newTestPKI(t *testing.T) *testPKI {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "feedstock test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "feedstock test leaf"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create leaf cert: %v", err)
	}
	leafCert, err := x509.ParseCertificate(leafDER)
	if err != nil {
		t.Fatalf("parse leaf cert: %v", err)
	}
	leafKeyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		t.Fatalf("marshal leaf key: %v", err)
	}
	leafCertPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	leafKeyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: leafKeyDER})

	dir := t.TempDir()
	caFile := filepath.Join(dir, "ca.pem")
	leafCertFile := filepath.Join(dir, "leaf-cert.pem")
	leafKeyFile := filepath.Join(dir, "leaf-key.pem")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leafCertFile, leafCertPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leafKeyFile, leafKeyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return &testPKI{
		caFile:       caFile,
		caPEM:        caPEM,
		caCert:       caCert,
		leafCert:     leafCert,
		leafKey:      leafKey,
		leafCertFile: leafCertFile,
		leafKeyFile:  leafKeyFile,
		serverCert:   tlsCertificate{certPEM: leafCertPEM, keyPEM: leafKeyPEM},
	}
}

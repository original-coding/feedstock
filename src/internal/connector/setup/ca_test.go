package setup

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func assertJSONKeyOrder(t *testing.T, raw string, keys ...string) {
	t.Helper()
	last := -1
	for _, key := range keys {
		idx := strings.Index(raw, `"`+key+`":`)
		if idx < 0 {
			t.Fatalf("JSON missing key %q: %s", key, raw)
		}
		if idx <= last {
			t.Fatalf("JSON key %q out of order: %s", key, raw)
		}
		last = idx
	}
}

func writeInstanceConfig(t *testing.T, dataDir, centerURL, caCertFile string) {
	t.Helper()
	cfg := configFile{
		ConnectorID:         "11111111-2222-4333-8444-555555555555",
		Credential:          "fsc_test_credential_0123456789",
		CenterURL:           centerURL,
		CACertFile:          caCertFile,
		ListenHost:          "127.0.0.1",
		ListenPort:          9044,
		MCPListenPort:       9045,
		TLSCertFile:         filepath.Join(dataDir, "secrets", "tls.crt"),
		TLSKeyFile:          filepath.Join(dataDir, "secrets", "tls.key"),
		PublicFetchOrigin:   "https://127.0.0.1:9044",
		ExternalIP:          "127.0.0.1",
		ExtraSANs:           []string{},
		LocalAPIURL:         "https://127.0.0.1:9044",
		StorageDir:          filepath.Join(dataDir, "storage"),
		AllowedOrigins:      []string{},
		SoftwareVersion:     "0.2.0-test",
		HeartbeatIntervalMS: 15000,
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	writeFile(t, filepath.Join(dataDir, "connector.json"), string(data)+"\n", 0o600)
}

// newLocalCAInstance creates an instance with <data>/secrets/ca.crt and install.env.
func newLocalCAInstance(t *testing.T, fc *fakeCenter, ca *testCA) (dataDir, installEnv, localCA string) {
	t.Helper()
	installDir := t.TempDir()
	dataDir = filepath.Join(installDir, "data")
	localCA = filepath.Join(dataDir, "secrets", "ca.crt")
	writeFile(t, localCA, ca.certPEM, 0o600)
	writeInstanceConfig(t, dataDir, fc.url, localCA)
	installEnv = filepath.Join(installDir, "install.env")
	writeFile(t, installEnv, "INSTALL_FORMAT=1\nINSTALL_KIND=standalone\nCA_TRUST_STATE=missing\nCA_TRUST_STORE=\n", 0o644)
	return dataDir, installEnv, localCA
}

// newCenterCAInstance creates an instance without a local CA; the config's
// ca_cert_file points at a CA file used to verify center TLS.
func newCenterCAInstance(t *testing.T, fc *fakeCenter, ca *testCA) (dataDir, installEnv, caPath string) {
	t.Helper()
	installDir := t.TempDir()
	dataDir = filepath.Join(installDir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	caPath = filepath.Join(t.TempDir(), "installer-ca.crt")
	writeFile(t, caPath, ca.certPEM, 0o600)
	writeInstanceConfig(t, dataDir, fc.url, caPath)
	installEnv = filepath.Join(installDir, "install.env")
	writeFile(t, installEnv, "INSTALL_FORMAT=1\nCA_TRUST_STATE=missing\n", 0o644)
	return dataDir, installEnv, caPath
}

type caTrustJSON struct {
	CAFile        string  `json:"ca_file"`
	CAFingerprint string  `json:"ca_fingerprint"`
	Platform      string  `json:"platform"`
	Trusted       bool    `json:"trusted"`
	Action        string  `json:"action"`
	Store         string  `json:"store"`
	ManualCommand *string `json:"manual_command"`
	Message       string  `json:"message"`
}

func parseTrustJSON(t *testing.T, stdout string) caTrustJSON {
	t.Helper()
	var parsed caTrustJSON
	if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
		t.Fatalf("invalid ca trust JSON: %v\n%s", err, stdout)
	}
	return parsed
}

func TestCADownloadLocal(t *testing.T) {
	ca := newTestCA(t)
	fc := newFakeCenter(t, ca)
	dataDir, _, localCA := newLocalCAInstance(t, fc, ca)
	workdir := t.TempDir()

	// Default target in cwd, 0644, not running connector required.
	res := runCACmd(t, []string{"download"}, WithDataDir(dataDir), WithCwd(workdir))
	if res.code != 0 || res.stderr != "" {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
	}
	defaultTarget := filepath.Join(workdir, "feedstock-deployment-ca.crt")
	if got := readFileTrim(t, defaultTarget); got != strings.TrimSpace(ca.certPEM) {
		t.Fatalf("default target content mismatch")
	}
	if mode := modeOf(t, defaultTarget); mode != 0o644 {
		t.Fatalf("target mode = %o, want 644", mode)
	}
	for _, fragment := range []string{ca.fingerprint, "feedstock-connector ca trust", "已导出部署 CA"} {
		if !strings.Contains(res.stdout, fragment) {
			t.Fatalf("human output missing %q:\n%s", fragment, res.stdout)
		}
	}
	if strings.Contains(res.stdout+res.stderr, "PRIVATE KEY") {
		t.Fatalf("output leaked key material")
	}

	// Existing target without --force fails and leaves it untouched.
	if err := os.WriteFile(defaultTarget, []byte("keep-target\n"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}
	res = runCACmd(t, []string{"download"}, WithDataDir(dataDir), WithCwd(workdir))
	if res.code != 1 || !strings.Contains(res.stderr, "已存在") || !strings.Contains(res.stderr, "--force") {
		t.Fatalf("existing target: exit=%d stderr=%s", res.code, res.stderr)
	}
	if got := readFileTrim(t, defaultTarget); got != "keep-target" {
		t.Fatalf("existing target modified on failure")
	}

	// --out exact path, parent dirs created, JSON field order.
	nested := filepath.Join(workdir, "nested", "deep", "exported ca.crt")
	res = runCACmd(t, []string{"download", "--out", nested, "--json"}, WithDataDir(dataDir), WithCwd(workdir))
	if res.code != 0 || res.stderr != "" {
		t.Fatalf("nested json: exit=%d stderr=%s", res.code, res.stderr)
	}
	assertJSONKeyOrder(t, res.stdout, "ca_file", "sha256", "source", "bytes")
	var payload struct {
		CAFile string `json:"ca_file"`
		SHA256 string `json:"sha256"`
		Source string `json:"source"`
		Bytes  int    `json:"bytes"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &payload); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if payload.CAFile != nested || payload.SHA256 != ca.fingerprint || payload.Source != "instance" || payload.Bytes != len(ca.certPEM) {
		t.Fatalf("unexpected JSON: %+v", payload)
	}
	if got := readFileTrim(t, nested); got != strings.TrimSpace(ca.certPEM) {
		t.Fatalf("nested target content mismatch")
	}

	// Symlink target: without --force fails, with --force replaces link itself.
	victim := filepath.Join(workdir, "victim.txt")
	writeFile(t, victim, "victim-content\n", 0o644)
	linkTarget := filepath.Join(workdir, "ca-link.crt")
	if err := os.Symlink(victim, linkTarget); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	res = runCACmd(t, []string{"download", "--out", linkTarget}, WithDataDir(dataDir), WithCwd(workdir))
	if res.code != 1 {
		t.Fatalf("symlink without force exit=%d", res.code)
	}
	if got := readFileTrim(t, victim); got != "victim-content" {
		t.Fatalf("victim modified by failed overwrite")
	}
	res = runCACmd(t, []string{"download", "--out", linkTarget, "--force"}, WithDataDir(dataDir), WithCwd(workdir))
	if res.code != 0 {
		t.Fatalf("symlink force exit=%d stderr=%s", res.code, res.stderr)
	}
	info, err := os.Lstat(linkTarget)
	if err != nil {
		t.Fatalf("lstat link: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("--force must replace the symlink itself, not write through it")
	}
	if got := readFileTrim(t, victim); got != "victim-content" {
		t.Fatalf("victim modified by --force through symlink")
	}
	if got := readFileTrim(t, linkTarget); got != strings.TrimSpace(ca.certPEM) {
		t.Fatalf("link target content mismatch")
	}

	// Refuses to overwrite the instance CA even with --force.
	beforeCA := readFileTrim(t, localCA)
	res = runCACmd(t, []string{"download", "--out", localCA, "--force"}, WithDataDir(dataDir), WithCwd(workdir))
	if res.code != 1 || !strings.Contains(res.stderr, "不会覆盖实例 CA") {
		t.Fatalf("instance CA overwrite: exit=%d stderr=%s", res.code, res.stderr)
	}
	if got := readFileTrim(t, localCA); got != beforeCA {
		t.Fatalf("instance CA modified")
	}
}

func TestCAHelpUsageAndUnconfigured(t *testing.T) {
	res := runCACmd(t, []string{"--help"})
	if res.code != 0 || !strings.Contains(res.stdout, "ca download") || !strings.Contains(res.stdout, "ca trust") || !strings.Contains(res.stdout, "manual_command") {
		t.Fatalf("ca help incomplete: code=%d", res.code)
	}
	if strings.Contains(res.stdout, "ca status") {
		t.Fatalf("ca help must not advertise ca status")
	}
	res = runCACmd(t, []string{"status"})
	if res.code != 2 || !strings.Contains(res.stderr, "未知子命令") {
		t.Fatalf("unknown subcommand: exit=%d stderr=%s", res.code, res.stderr)
	}
	res = runCACmd(t, []string{"download", "--bogus"})
	if res.code != 2 || !strings.Contains(res.stderr, "未知参数") {
		t.Fatalf("download unknown option: exit=%d stderr=%s", res.code, res.stderr)
	}
	res = runCACmd(t, []string{"trust", "--bogus"})
	if res.code != 2 || !strings.Contains(res.stderr, "未知参数") {
		t.Fatalf("trust unknown option: exit=%d stderr=%s", res.code, res.stderr)
	}
	res = runCACmd(t, []string{"download", "--out"})
	if res.code != 2 || !strings.Contains(res.stderr, "--out") {
		t.Fatalf("download missing --out value: exit=%d stderr=%s", res.code, res.stderr)
	}
	res = runCACmd(t, []string{"download", "--out", "some/dir/"})
	if res.code != 2 || !strings.Contains(res.stderr, "文件路径") {
		t.Fatalf("download directory-looking --out: exit=%d stderr=%s", res.code, res.stderr)
	}
	res = runCACmd(t, []string{"download", "positional"})
	if res.code != 2 {
		t.Fatalf("positional arg exit=%d, want 2", res.code)
	}

	// Unconfigured data directory.
	empty := t.TempDir()
	res = runCACmd(t, []string{"download"}, WithDataDir(empty), WithCwd(t.TempDir()))
	if res.code != 2 || !strings.Contains(res.stderr, "尚未完成 setup") {
		t.Fatalf("unconfigured download: exit=%d stderr=%s", res.code, res.stderr)
	}
	res = runCACmd(t, []string{"trust"}, WithDataDir(empty), WithCwd(t.TempDir()))
	if res.code != 2 || !strings.Contains(res.stderr, "尚未完成 setup") {
		t.Fatalf("unconfigured trust: exit=%d stderr=%s", res.code, res.stderr)
	}
}

func TestCADownloadFromCenter(t *testing.T) {
	ca := newTestCA(t)
	fc := newFakeCenter(t, ca)
	dataDir, _, caPath := newCenterCAInstance(t, fc, ca)
	_ = caPath
	workdir := t.TempDir()

	res := runCACmd(t, []string{"download", "--out", filepath.Join(workdir, "from-center.crt"), "--json"}, WithDataDir(dataDir), WithCwd(workdir))
	if res.code != 0 || res.stderr != "" {
		t.Fatalf("center download: exit=%d stderr=%s", res.code, res.stderr)
	}
	assertJSONKeyOrder(t, res.stdout, "ca_file", "sha256", "source", "bytes")
	var payload struct {
		CAFile string `json:"ca_file"`
		SHA256 string `json:"sha256"`
		Source string `json:"source"`
		Bytes  int    `json:"bytes"`
	}
	_ = json.Unmarshal([]byte(res.stdout), &payload)
	if payload.Source != "center" || payload.SHA256 != ca.fingerprint || payload.Bytes != len(ca.certPEM) {
		t.Fatalf("unexpected center download JSON: %+v", payload)
	}
	if got := readFileTrim(t, payload.CAFile); got != strings.TrimSpace(ca.certPEM) {
		t.Fatalf("center CA bytes mismatch")
	}

	// Header/body mismatch, missing header, private key body and bad PEM are rejected (exit 2).
	for _, fault := range []string{"header_mismatch", "missing_header", "private_body", "bad_pem"} {
		faultFC := newFakeCenter(t, ca)
		faultFC.caFault = fault
		faultData, _, _ := newCenterCAInstance(t, faultFC, ca)
		target := filepath.Join(t.TempDir(), "out.crt")
		res := runCACmd(t, []string{"download", "--out", target}, WithDataDir(faultData), WithCwd(t.TempDir()))
		if res.code != 2 {
			t.Fatalf("fault %s exit=%d, want 2 (stderr=%s)", fault, res.code, res.stderr)
		}
		if _, err := os.Stat(target); err == nil {
			t.Fatalf("fault %s wrote target file", fault)
		}
		switch fault {
		case "private_body":
			if !strings.Contains(res.stderr, "私钥") {
				t.Fatalf("fault %s stderr = %s", fault, res.stderr)
			}
		default:
			if !strings.Contains(res.stderr, "指纹") && !strings.Contains(res.stderr, "无效") {
				t.Fatalf("fault %s stderr = %s", fault, res.stderr)
			}
		}
	}

	// Center unreachable: exit 2 with actionable message.
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	closedPort := closed.Addr().(*net.TCPAddr).Port
	_ = closed.Close()
	installDir := t.TempDir()
	unreachableData := filepath.Join(installDir, "data")
	unreachableCA := filepath.Join(t.TempDir(), "ca.crt")
	writeFile(t, unreachableCA, ca.certPEM, 0o600)
	writeInstanceConfig(t, unreachableData, fmt.Sprintf("https://127.0.0.1:%d", closedPort), unreachableCA)
	target := filepath.Join(t.TempDir(), "unreachable.crt")
	res = runCACmd(t, []string{"download", "--out", target}, WithDataDir(unreachableData), WithCwd(t.TempDir()))
	if res.code != 2 || !strings.Contains(res.stderr, "从中心获取部署 CA 失败") {
		t.Fatalf("unreachable center: exit=%d stderr=%s", res.code, res.stderr)
	}
	if _, err := os.Stat(target); err == nil {
		t.Fatalf("unreachable center wrote target")
	}
}

func TestResolveInstanceConfigPath(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	cases := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{"empty", "", "", false},
		{"container-data-root", "/data", dataDir, false},
		{"container-data-file", "/data/secrets/ca.crt", filepath.Join(dataDir, "secrets", "ca.crt"), false},
		{"relative-file", "secrets/ca.crt", filepath.Join(dataDir, "secrets", "ca.crt"), false},
		{"relative-dotdot-escape", "../outside.crt", "", true},
		{"container-dotdot-escape", "/data/../outside.crt", "", true},
		{"container-deep-escape", "/data/secrets/../../outside.crt", "", true},
		{"other-absolute", "/opt/feedstock/ca.crt", "/opt/feedstock/ca.crt", false},
	}
	for _, tc := range cases {
		got, err := resolveInstanceConfigPath(dataDir, tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("%s: expected error, got path %q", tc.name, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.name, err)
		}
		if got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// Container installs store /data/... paths in connector.json; when the local CA
// file is absent, host-side `ca download` must map ca_cert_file to the host
// data directory to verify center TLS and fetch the CA.
func TestCADownloadFromCenterContainerDataView(t *testing.T) {
	ca := newTestCA(t)
	fc := newFakeCenter(t, ca)
	installDir := t.TempDir()
	dataDir := filepath.Join(installDir, "data")
	writeFile(t, filepath.Join(dataDir, "secrets", "ca-tls-copy.crt"), ca.certPEM, 0o600)
	writeInstanceConfig(t, dataDir, fc.url, "/data/secrets/ca-tls-copy.crt")
	installEnv := filepath.Join(installDir, "install.env")
	writeFile(t, installEnv, "INSTALL_FORMAT=1\nINSTALL_KIND=container\nCA_TRUST_STATE=missing\nCA_TRUST_STORE=\n", 0o644)
	if _, err := os.Stat(filepath.Join(dataDir, "secrets", "ca.crt")); err == nil {
		t.Fatal("test fixture must not contain a local secrets/ca.crt")
	}
	workdir := t.TempDir()

	res := runCACmd(t, []string{"download", "--out", filepath.Join(workdir, "from-center.crt"), "--json"},
		WithDataDir(dataDir), WithInstallEnvPath(installEnv), WithCwd(workdir))
	if res.code != 0 || res.stderr != "" {
		t.Fatalf("container center download: exit=%d stdout=%s stderr=%s", res.code, res.stdout, res.stderr)
	}
	var payload struct {
		CAFile string `json:"ca_file"`
		SHA256 string `json:"sha256"`
		Source string `json:"source"`
		Bytes  int    `json:"bytes"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &payload); err != nil {
		t.Fatalf("decode JSON: %v (%s)", err, res.stdout)
	}
	if payload.Source != "center" || payload.SHA256 != ca.fingerprint || payload.Bytes != len(ca.certPEM) {
		t.Fatalf("unexpected center download JSON: %+v", payload)
	}
	if got := readFileTrim(t, payload.CAFile); got != strings.TrimSpace(ca.certPEM) {
		t.Fatalf("center CA bytes mismatch")
	}
	// Mapping must not rebuild the missing local CA nor modify connector.json.
	if _, err := os.Stat(filepath.Join(dataDir, "secrets", "ca.crt")); err == nil {
		t.Fatal("ca download must not recreate secrets/ca.crt")
	}
}

func TestCATrustLocal(t *testing.T) {
	ca := newTestCA(t)
	otherCA := newTestCA(t)

	setup := func(t *testing.T) (*fakeCenter, string, string, string, *trustFixture, *fakeTrustState) {
		t.Helper()
		fc := newFakeCenter(t, ca)
		dataDir, installEnv, localCA := newLocalCAInstance(t, fc, ca)
		fixture := newTrustFixture(t, "ubuntu", otherCA.certPEM)
		state := &fakeTrustState{sudoOK: true, fixture: fixture}
		return fc, dataDir, installEnv, localCA, fixture, state
	}
	opts := func(fixture *trustFixture, state *fakeTrustState, extra ...Option) []Option {
		base := []Option{WithTrustRoot(fixture.root), WithRunCommand(state.run), WithElevated(false)}
		return append(base, extra...)
	}

	t.Run("already trusted JSON and human", func(t *testing.T) {
		_, dataDir, installEnv, localCA, fixture, state := setup(t)
		markTrusted(t, fixture, ca.certPEM)
		res := runCACmd(t, []string{"trust", "--json"}, append([]Option{WithDataDir(dataDir)}, opts(fixture, state)...)...)
		if res.code != 0 || res.stderr != "" {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		assertJSONKeyOrder(t, res.stdout, "ca_file", "ca_fingerprint", "platform", "trusted", "action", "store", "manual_command", "message")
		parsed := parseTrustJSON(t, res.stdout)
		if parsed.CAFile != localCA || parsed.CAFingerprint != ca.fingerprint || parsed.Platform != "linux" || !parsed.Trusted || parsed.Action != "already_trusted" || parsed.Store != fixture.anchor || parsed.ManualCommand != nil || !strings.Contains(parsed.Message, "无需安装") {
			t.Fatalf("unexpected already-trusted JSON: %+v", parsed)
		}
		if strings.Contains(res.stdout, `"manual_command":null`) == false {
			t.Fatalf("manual_command must be null")
		}
		if len(state.commands) != 0 {
			t.Fatalf("already trusted ran commands: %v", state.commands)
		}
		envText, _ := os.ReadFile(installEnv)
		if !strings.Contains(string(envText), "CA_TRUST_STATE=trusted") || !strings.Contains(string(envText), "CA_TRUST_STORE="+fixture.anchor) {
			t.Fatalf("install.env not updated:\n%s", envText)
		}

		res = runCACmd(t, []string{"trust"}, append([]Option{WithDataDir(dataDir)}, opts(fixture, state)...)...)
		if res.code != 0 || !strings.Contains(res.stdout, "已受系统信任") || !strings.Contains(res.stdout, "无需安装") {
			t.Fatalf("human already trusted: exit=%d stdout=%s stderr=%s", res.code, res.stdout, res.stderr)
		}
		if strings.Contains(res.stdout+res.stderr, "是否") {
			t.Fatalf("already trusted must not prompt")
		}
	})

	t.Run("non-TTY without --yes exits 2 and explains", func(t *testing.T) {
		_, dataDir, _, _, fixture, state := setup(t)
		res := runCACmd(t, []string{"trust", "--json"}, append([]Option{WithDataDir(dataDir)}, opts(fixture, state)...)...)
		if res.code != 2 {
			t.Fatalf("exit=%d, want 2 (stderr=%s)", res.code, res.stderr)
		}
		parsed := parseTrustJSON(t, res.stdout)
		if parsed.Action != "failed" || parsed.Trusted || parsed.ManualCommand == nil || !strings.Contains(*parsed.ManualCommand, "sudo install -m 0644") || !strings.Contains(parsed.Message, "--yes") {
			t.Fatalf("unexpected non-TTY JSON: %+v", parsed)
		}
		if len(state.commands) != 0 {
			t.Fatalf("non-TTY without --yes ran commands: %v", state.commands)
		}
		if _, err := os.Stat(fixture.anchor); err == nil {
			t.Fatalf("non-TTY without --yes installed anchor")
		}

		res = runCACmd(t, []string{"trust"}, append([]Option{WithDataDir(dataDir)}, opts(fixture, state)...)...)
		if res.code != 2 || !strings.Contains(res.stderr, "--yes") || !strings.Contains(res.stderr, "手工命令") {
			t.Fatalf("human non-TTY: exit=%d stderr=%s", res.code, res.stderr)
		}
	})

	t.Run("--yes installs with sudo -n and rechecks", func(t *testing.T) {
		_, dataDir, installEnv, localCA, fixture, state := setup(t)
		res := runCACmd(t, []string{"trust", "--yes", "--json"}, append([]Option{WithDataDir(dataDir)}, opts(fixture, state)...)...)
		if res.code != 0 || res.stderr != "" {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		parsed := parseTrustJSON(t, res.stdout)
		if parsed.Action != "installed" || !parsed.Trusted || parsed.ManualCommand != nil || parsed.Store != fixture.anchor {
			t.Fatalf("unexpected installed JSON: %+v", parsed)
		}
		anchorBytes, err := os.ReadFile(fixture.anchor)
		if err != nil || string(anchorBytes) != ca.certPEM {
			t.Fatalf("anchor content mismatch: err=%v", err)
		}
		if len(state.commands) < 2 || state.commands[0] != fmt.Sprintf("sudo -n install -m 0644 -- %s %s", localCA, fixture.anchor) {
			t.Fatalf("unexpected commands: %v", state.commands)
		}
		if state.commands[1] != "sudo -n update-ca-certificates" {
			t.Fatalf("unexpected update command: %q", state.commands[1])
		}
		envText, _ := os.ReadFile(installEnv)
		if !strings.Contains(string(envText), "CA_TRUST_STATE=installed") || !strings.Contains(string(envText), "CA_TRUST_STORE="+fixture.anchor) {
			t.Fatalf("install.env not updated:\n%s", envText)
		}
		// Recheck now reports already_trusted.
		res = runCACmd(t, []string{"trust", "--json"}, append([]Option{WithDataDir(dataDir)}, opts(fixture, state)...)...)
		if res.code != 0 || parseTrustJSON(t, res.stdout).Action != "already_trusted" {
			t.Fatalf("recheck failed: exit=%d stdout=%s", res.code, res.stdout)
		}
	})

	t.Run("--yes failure exits 1 with manual command", func(t *testing.T) {
		_, dataDir, installEnv, _, fixture, state := setup(t)
		state.sudoOK = false
		res := runCACmd(t, []string{"trust", "--yes", "--json"}, append([]Option{WithDataDir(dataDir)}, opts(fixture, state)...)...)
		if res.code != 1 {
			t.Fatalf("exit=%d, want 1 (stderr=%s)", res.code, res.stderr)
		}
		parsed := parseTrustJSON(t, res.stdout)
		if parsed.Action != "failed" || parsed.Trusted || parsed.ManualCommand == nil || !strings.Contains(*parsed.ManualCommand, "sudo install -m 0644") || !strings.Contains(parsed.Message, "未安装") {
			t.Fatalf("unexpected failure JSON: %+v", parsed)
		}
		if _, err := os.Stat(fixture.anchor); err == nil {
			t.Fatalf("failed install wrote anchor")
		}
		envText, _ := os.ReadFile(installEnv)
		if !strings.Contains(string(envText), "CA_TRUST_STATE=not_installed") {
			t.Fatalf("install.env state = %s", envText)
		}
		res = runCACmd(t, []string{"trust", "--yes"}, append([]Option{WithDataDir(dataDir)}, opts(fixture, state)...)...)
		if res.code != 1 || !strings.Contains(res.stderr, "手工命令") || !strings.Contains(res.stderr, "未安装") {
			t.Fatalf("human failure: exit=%d stderr=%s", res.code, res.stderr)
		}
	})

	t.Run("interactive default yes installs with interactive sudo", func(t *testing.T) {
		_, dataDir, _, localCA, fixture, state := setup(t)
		term := &scriptedTerminal{tty: true, answers: []scriptedAnswer{{fragment: "系统信任", value: ""}}}
		res := runCACmd(t, []string{"trust"}, append([]Option{WithDataDir(dataDir)}, append(opts(fixture, state), WithTerminal(term), WithStdinTTY(true))...)...)
		if res.code != 0 || res.stderr != "" {
			t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
		}
		if !strings.Contains(res.stdout, "已安装") {
			t.Fatalf("summary should report installed: %s", res.stdout)
		}
		if len(state.commands) == 0 || !strings.HasPrefix(state.commands[0], "sudo install -m 0644 -- "+localCA) {
			t.Fatalf("interactive sudo expected, got %v", state.commands)
		}
		if strings.HasPrefix(state.commands[0], "sudo -n ") {
			t.Fatalf("interactive install must not force sudo -n")
		}
		if _, err := os.Stat(fixture.anchor); err != nil {
			t.Fatalf("anchor not installed")
		}
	})

	t.Run("interactive decline and EOF", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			answer  *scriptedAnswer
			wantErr string
		}{
			{"decline", &scriptedAnswer{fragment: "系统信任", value: "n"}, "已取消"},
			{"EOF", nil, "未读取到确认输入"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, dataDir, _, _, fixture, state := setup(t)
				term := &scriptedTerminal{tty: true}
				if tc.answer != nil {
					term.answers = append(term.answers, *tc.answer)
				}
				res := runCACmd(t, []string{"trust"}, append([]Option{WithDataDir(dataDir)}, append(opts(fixture, state), WithTerminal(term), WithStdinTTY(true))...)...)
				if res.code != 1 || !strings.Contains(res.stderr, tc.wantErr) || !strings.Contains(res.stderr, "手工命令") {
					t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
				}
				if len(state.commands) != 0 {
					t.Fatalf("cancelled trust ran commands: %v", state.commands)
				}
				if _, err := os.Stat(fixture.anchor); err == nil {
					t.Fatalf("cancelled trust installed anchor")
				}
			})
		}
	})

	t.Run("update failure reports honest failure", func(t *testing.T) {
		_, dataDir, _, _, fixture, state := setup(t)
		state.updateFail = true
		res := runCACmd(t, []string{"trust", "--yes", "--json"}, append([]Option{WithDataDir(dataDir)}, opts(fixture, state)...)...)
		if res.code != 1 {
			t.Fatalf("exit=%d, want 1", res.code)
		}
		parsed := parseTrustJSON(t, res.stdout)
		if parsed.Action != "failed" || !strings.Contains(parsed.Message, "更新系统信任库失败") || parsed.ManualCommand == nil {
			t.Fatalf("unexpected update-failure JSON: %+v", parsed)
		}
	})
}

func TestCATrustCenterFetched(t *testing.T) {
	ca := newTestCA(t)
	otherCA := newTestCA(t)

	t.Run("center fetch persists stable copy on failure", func(t *testing.T) {
		fc := newFakeCenter(t, ca)
		dataDir, installEnv, _ := newCenterCAInstance(t, fc, ca)
		fixture := newTrustFixture(t, "ubuntu", otherCA.certPEM)
		state := &fakeTrustState{sudoOK: false, fixture: fixture}
		res := runCACmd(t, []string{"trust", "--yes", "--json"},
			WithDataDir(dataDir), WithTrustRoot(fixture.root), WithRunCommand(state.run), WithElevated(false))
		if res.code != 1 {
			t.Fatalf("exit=%d, want 1 (stderr=%s stdout=%s)", res.code, res.stderr, res.stdout)
		}
		stable := filepath.Join(dataDir, "deployment-ca.crt")
		if got := readFileTrim(t, stable); got != strings.TrimSpace(ca.certPEM) {
			t.Fatalf("stable deployment-ca.crt content mismatch")
		}
		if _, err := os.Stat(filepath.Join(dataDir, "secrets", "ca.crt")); err == nil {
			t.Fatalf("center fetch must not create secrets/ca.crt")
		}
		parsed := parseTrustJSON(t, res.stdout)
		if parsed.CAFile != stable {
			t.Fatalf("ca_file = %q, want %q", parsed.CAFile, stable)
		}
		if parsed.ManualCommand == nil || !strings.Contains(*parsed.ManualCommand, stable) || strings.Contains(*parsed.ManualCommand, "feedstock-ca.") {
			t.Fatalf("manual command must reference the stable path: %v", parsed.ManualCommand)
		}
		envText, _ := os.ReadFile(installEnv)
		if !strings.Contains(string(envText), "CA_TRUST_STATE=not_installed") {
			t.Fatalf("install.env state = %s", envText)
		}
		if _, err := os.Stat(fixture.anchor); err == nil {
			t.Fatalf("failed install wrote anchor")
		}

		// Retry with the same stable path succeeds.
		state.sudoOK = true
		res = runCACmd(t, []string{"trust", "--yes", "--json"},
			WithDataDir(dataDir), WithTrustRoot(fixture.root), WithRunCommand(state.run), WithElevated(false))
		if res.code != 0 || parseTrustJSON(t, res.stdout).Action != "installed" {
			t.Fatalf("retry failed: exit=%d stdout=%s stderr=%s", res.code, res.stdout, res.stderr)
		}
		anchorBytes, _ := os.ReadFile(fixture.anchor)
		if string(anchorBytes) != ca.certPEM {
			t.Fatalf("anchor content mismatch after retry")
		}
	})

	t.Run("center fetch non-TTY without --yes", func(t *testing.T) {
		fc := newFakeCenter(t, ca)
		dataDir, _, _ := newCenterCAInstance(t, fc, ca)
		fixture := newTrustFixture(t, "ubuntu", otherCA.certPEM)
		state := &fakeTrustState{sudoOK: true, fixture: fixture}
		res := runCACmd(t, []string{"trust", "--json"},
			WithDataDir(dataDir), WithTrustRoot(fixture.root), WithRunCommand(state.run), WithElevated(false))
		if res.code != 2 {
			t.Fatalf("exit=%d, want 2", res.code)
		}
		stable := filepath.Join(dataDir, "deployment-ca.crt")
		if _, err := os.Stat(stable); err != nil {
			t.Fatalf("stable copy not persisted: %v", err)
		}
		parsed := parseTrustJSON(t, res.stdout)
		if parsed.ManualCommand == nil || !strings.Contains(*parsed.ManualCommand, stable) {
			t.Fatalf("manual command must reference stable path: %v", parsed.ManualCommand)
		}
		if len(state.commands) != 0 {
			t.Fatalf("non-TTY without --yes ran commands: %v", state.commands)
		}
	})
}

func TestCADownloadRejectsDirectoryTarget(t *testing.T) {
	ca := newTestCA(t)
	fc := newFakeCenter(t, ca)
	dataDir, _, _ := newLocalCAInstance(t, fc, ca)
	dirTarget := filepath.Join(t.TempDir(), "target-dir")
	if err := os.MkdirAll(dirTarget, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	res := runCACmd(t, []string{"download", "--out", dirTarget}, WithDataDir(dataDir), WithCwd(t.TempDir()))
	if res.code != 1 || !strings.Contains(res.stderr, "目录") {
		t.Fatalf("directory target: exit=%d stderr=%s", res.code, res.stderr)
	}
}

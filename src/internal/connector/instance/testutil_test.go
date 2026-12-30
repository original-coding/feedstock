package instance

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type installSpec struct {
	kind           string
	listenPort     int
	mcpPort        int
	sourceVersion  string
	globalCLIPath  string
	pat            string
	caCertPEM      []byte
	configMutate   func(map[string]any)
	noConfig       bool
	noPAT          bool
	projectName    string
	connectorImage string
}

type installFixture struct {
	Dir        string
	DataDir    string
	ConfigPath string
	PATFile    string
	CAFile     string
	EnvPath    string
	Control    string
	LogDir     string
	OutLog     string
	ErrLog     string
	PidFile    string
	CLI        string
}

func defaultConfigMap(port int) map[string]any {
	return map[string]any{
		"connector_id":          "11111111-1111-4111-8111-111111111111",
		"credential":            "fsc_test_credential_0123456789",
		"center_url":            "https://127.0.0.1:19443",
		"ca_cert_file":          "secrets/ca.crt",
		"listen_host":           "127.0.0.1",
		"listen_port":           port,
		"tls_cert_file":         "secrets/tls.crt",
		"tls_key_file":          "secrets/tls.key",
		"public_fetch_origin":   "https://127.0.0.1:" + fmt.Sprint(port),
		"external_ip":           "127.0.0.1",
		"extra_sans":            []string{"dns:localhost"},
		"local_api_url":         "https://127.0.0.1:" + fmt.Sprint(port),
		"storage_dir":           "storage",
		"allowed_origins":       []string{},
		"software_version":      "0.2.0-test",
		"heartbeat_interval_ms": 15000,
	}
}

func writeTestFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("chmod %s: %v", path, err)
	}
}

func newInstall(t *testing.T, spec installSpec) *installFixture {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "install")
	dataDir := filepath.Join(root, "data")
	secretsDir := filepath.Join(dataDir, "secrets")
	if err := os.MkdirAll(secretsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "storage"), 0o700); err != nil {
		t.Fatal(err)
	}
	if spec.kind == "" {
		spec.kind = KindStandalone
	}
	if spec.listenPort == 0 {
		spec.listenPort = freePort(t)
	}
	if spec.mcpPort == 0 {
		spec.mcpPort = spec.listenPort + 1
	}
	if spec.sourceVersion == "" {
		spec.sourceVersion = "1.2.3"
	}
	if spec.pat == "" {
		spec.pat = "fspat_test_pat_0123456789"
	}
	controlName := "connector.sh"
	if spec.kind == KindWindows {
		controlName = "connector.cmd"
	}
	controlPath := filepath.Join(root, controlName)
	writeTestFile(t, controlPath, "#!/bin/sh\necho CONTROL_ENTRY\n", 0o755)

	cliPath := spec.globalCLIPath
	if cliPath == "" {
		cliPath = filepath.Join(base, "bin", "feedstock-connector")
	}
	envLines := []string{
		"# test install state",
		"INSTALL_FORMAT=1",
		"INSTALL_KIND=" + spec.kind,
		"INSTALL_DIR=" + root,
		"CONNECTOR_DATA_DIR=" + dataDir,
		"CONNECTOR_PORT=" + fmt.Sprint(spec.listenPort),
		"MCP_PORT=" + fmt.Sprint(spec.mcpPort),
		"SOURCE_VERSION=" + spec.sourceVersion,
		"GLOBAL_CLI_PATH=" + cliPath,
	}
	envPath := filepath.Join(root, "install.env")
	writeTestFile(t, envPath, strings.Join(envLines, "\n")+"\n", 0o644)

	if spec.kind == KindContainer {
		image := spec.connectorImage
		if image == "" {
			image = "feedstock-test-connector:0.1.0"
		}
		project := spec.projectName
		if project == "" {
			project = "test-project"
		}
		envLines = append(envLines,
			"PROJECT_NAME="+project,
			"CONNECTOR_IMAGE="+image,
			"CONNECTOR_UID="+currentUID(),
			"HOST_UID="+currentUID(),
			"HOST_GID="+currentGID(),
		)
		writeTestFile(t, envPath, strings.Join(envLines, "\n")+"\n", 0o644)
		writeTestFile(t, filepath.Join(root, "connector.env"), strings.Join([]string{
			"COMPOSE_PROJECT_NAME=" + project,
			"CONNECTOR_IMAGE=" + image,
			"CONNECTOR_PORT=" + fmt.Sprint(spec.listenPort),
			"CONNECTOR_DATA_DIR=" + dataDir,
			"CONNECTOR_UID=" + currentUID(),
			"HOST_GID=" + currentGID(),
		}, "\n")+"\n", 0o600)
		writeTestFile(t, filepath.Join(root, "app", "docker", "connector-compose.yaml"), "name: test\nservices:\n  connector:\n    image: ${CONNECTOR_IMAGE}\n", 0o644)
	}

	var caPEM []byte
	if spec.caCertPEM != nil {
		caPEM = spec.caCertPEM
		writeTestFile(t, filepath.Join(secretsDir, "ca.crt"), string(caPEM), 0o600)
	}
	if !spec.noPAT {
		writeTestFile(t, filepath.Join(secretsDir, "pat.txt"), spec.pat+"\n", 0o600)
	}
	if !spec.noConfig {
		cfg := defaultConfigMap(spec.listenPort)
		if spec.mcpPort != spec.listenPort+1 {
			cfg["mcp_listen_port"] = spec.mcpPort
		}
		if spec.configMutate != nil {
			spec.configMutate(cfg)
		}
		raw, err := json.MarshalIndent(cfg, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(dataDir, "connector.json"), string(raw)+"\n", 0o600)
	}
	return &installFixture{
		Dir:        root,
		DataDir:    dataDir,
		ConfigPath: filepath.Join(dataDir, "connector.json"),
		PATFile:    filepath.Join(secretsDir, "pat.txt"),
		CAFile:     filepath.Join(secretsDir, "ca.crt"),
		EnvPath:    envPath,
		Control:    controlPath,
		LogDir:     filepath.Join(root, "logs"),
		OutLog:     filepath.Join(root, "logs", "connector.out.log"),
		ErrLog:     filepath.Join(root, "logs", "connector.err.log"),
		PidFile:    filepath.Join(root, ".run", "connector.pid"),
		CLI:        cliPath,
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("free port: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// baseTestEnv builds an isolated environment for a run.
func baseTestEnv(t *testing.T, home string, extra ...string) []string {
	t.Helper()
	if home == "" {
		home = t.TempDir()
	}
	env := []string{
		"HOME=" + home,
		"PATH=" + os.Getenv("PATH"),
	}
	env = append(env, extra...)
	return env
}

type runResult struct {
	Code int
	Out  string
	Err  string
}

func runCLIWith(t *testing.T, opts Options, args ...string) runResult {
	t.Helper()
	var out, errBuf bytes.Buffer
	opts.Stdout = &out
	opts.Stderr = &errBuf
	if opts.Stdin == nil {
		opts.Stdin = strings.NewReader("")
	}
	if opts.StdinIsTTY == nil {
		f := false
		opts.StdinIsTTY = &f
	}
	if opts.StdoutIsTTY == nil {
		f := false
		opts.StdoutIsTTY = &f
	}
	code := Run(context.Background(), args, opts)
	return runResult{Code: code, Out: out.String(), Err: errBuf.String()}
}

func runControlWith(t *testing.T, installDir string, opts Options, args ...string) runResult {
	t.Helper()
	var out, errBuf bytes.Buffer
	opts.Stdout = &out
	opts.Stderr = &errBuf
	if opts.Stdin == nil {
		opts.Stdin = strings.NewReader("")
	}
	if opts.StdinIsTTY == nil {
		f := false
		opts.StdinIsTTY = &f
	}
	if opts.StdoutIsTTY == nil {
		f := false
		opts.StdoutIsTTY = &f
	}
	code := RunControl(context.Background(), installDir, args, opts)
	return runResult{Code: code, Out: out.String(), Err: errBuf.String()}
}

// writeFakeConnector writes a background fake connector command that stays
// alive until SIGTERM and logs a line plus its arguments.
func writeFakeConnector(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "fake-connector")
	script := `#!/bin/sh
echo "connector listening args=$*"
trap 'exit 0' TERM INT
while true; do sleep 0.1; done
`
	writeTestFile(t, path, script, 0o755)
	return path
}

// writeFakeSleep writes a process that never matches a connector command line.
func writeFakeSleep(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "fake-sleep")
	writeTestFile(t, path, "#!/bin/sh\nwhile true; do sleep 0.1; done\n", 0o755)
	return path
}

// spawnScript starts a fake process in the background and returns its pid.
func spawnScript(t *testing.T, script string, args ...string) int {
	t.Helper()
	pid, err := startDetached(script, args, os.Environ(), filepath.Dir(script), filepath.Join(t.TempDir(), "out.log"), filepath.Join(t.TempDir(), "err.log"))
	if err != nil {
		t.Fatalf("spawn %s: %v", script, err)
	}
	t.Cleanup(func() { _ = terminateProcess(pid, true) })
	return pid
}

// writeAgentStub writes an agent tool stub that echoes its arguments and exits
// with AGENT_EXIT (default 0).
func writeAgentStub(t *testing.T, dir, tool string, exitCode int) string {
	t.Helper()
	path := filepath.Join(dir, tool)
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "%s 9.9.9"
  exit 0
fi
echo "AGENT_TOOL=%s"
i=0
for a in "$@"; do
  echo "AGENT_ARG[$i]=<$a>"
  i=$((i+1))
done
if [ -n "${AGENT_STDIN_ECHO:-}" ]; then
  cat
fi
exit %d
`, tool, tool, exitCode)
	writeTestFile(t, path, script, 0o755)
	return path
}

// writeFakeDocker writes a fake docker/compose executable driven by files in
// the FAKE_DOCKER_STATE directory:
//
//	daemon.ok      present: docker info succeeds
//	image.present  present: image inspect succeeds
//	container.state running|stopped|... (default stopped)
//	run.exit       exit code for `docker run`
//	logs.txt       output for `compose logs`
func writeFakeDocker(t *testing.T, dir string) (string, string) {
	t.Helper()
	state := filepath.Join(dir, "docker-state")
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(state, "daemon.ok"), "1\n", 0o644)
	writeTestFile(t, filepath.Join(state, "image.present"), "1\n", 0o644)
	writeTestFile(t, filepath.Join(state, "container.state"), "running\n", 0o644)
	writeTestFile(t, filepath.Join(state, "run.exit"), "0\n", 0o644)
	writeTestFile(t, filepath.Join(state, "logs.txt"), "container log line\n", 0o644)
	path := filepath.Join(dir, "docker")
	script := `#!/bin/sh
STATE="${FAKE_DOCKER_STATE:?}"
LOG="${FAKE_DOCKER_LOG:-$STATE/docker.log}"
printf '%s\n' "$*" >>"$LOG"
if [ "$1" != "info" ] && [ ! -f "$STATE/daemon.ok" ]; then
  exit 1
fi
case "$1" in
  info)
    [ -f "$STATE/daemon.ok" ] || exit 1
    exit 0
    ;;
  image)
    [ -f "$STATE/image.present" ] || exit 1
    exit 0
    ;;
  inspect)
    cat "$STATE/container.state" 2>/dev/null || echo unknown
    exit 0
    ;;
  compose)
    shift
    # skip global compose options: -p <proj> --env-file <file> -f <file>
    while [ $# -gt 0 ]; do
      case "$1" in
        -p|--env-file|-f) shift 2 ;;
        *) break ;;
      esac
    done
    sub="$1"; shift
    case "$sub" in
      ps)
        state="$(cat "$STATE/container.state" 2>/dev/null || echo stopped)"
        if [ "$state" = "stopped" ] || [ "$state" = "exited" ]; then
          exit 0
        fi
        echo "cid-123"
        exit 0
        ;;
      up)
        echo "running" >"$STATE/container.state"
        exit 0
        ;;
      down)
        echo "stopped" >"$STATE/container.state"
        exit 0
        ;;
      logs)
        cat "$STATE/logs.txt" 2>/dev/null || true
        exit 0
        ;;
      *)
        exit 0
        ;;
    esac
    ;;
  run)
    exit "$(cat "$STATE/run.exit" 2>/dev/null || echo 0)"
    ;;
esac
exit 0
`
	writeTestFile(t, path, script, 0o755)
	return path, state
}

// writeTLSFixture builds a small self-signed CA + server certificate for a
// test HTTPS server. It returns the CA PEM and server cert/key files.
func newFakeCenter(t *testing.T, handler http.HandlerFunc) (*httptest.Server, []byte) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	cert := server.Certificate()
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
	return server, caPEM
}

func writeCAFile(t *testing.T, path string, pemBytes []byte) {
	t.Helper()
	writeTestFile(t, path, string(pemBytes), 0o600)
}

var (
	_ = io.Discard
	_ = time.Second
)

func jsonUnmarshal(text string, v any) error { return json.Unmarshal([]byte(text), v) }

func jsonMarshalIndent(v any) ([]byte, error) {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// jsonKeysInOrder returns the top-level object keys of text in document order.
func jsonKeysInOrder(t *testing.T, text string) []string {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(text))
	tok, err := dec.Token()
	if err != nil {
		t.Fatalf("json decode: %v", err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		t.Fatalf("expected JSON object, got %v", tok)
	}
	var keys []string
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			t.Fatalf("json key: %v", err)
		}
		key, _ := keyTok.(string)
		keys = append(keys, key)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatalf("json value: %v", err)
		}
	}
	return keys
}

// testCAPEM returns a self-signed CA certificate PEM for tests.
func testCAPEM(t *testing.T) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "feedstock-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// startTestCenter starts an HTTPS test center whose certificate is signed by a
// freshly generated test CA, returning the server and the CA PEM.
func startTestCenter(t *testing.T, handler http.HandlerFunc) (*httptest.Server, []byte) {
	t.Helper()
	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(100),
		Subject:               pkix.Name{CommonName: "feedstock-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	serverKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	serverTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(101),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	serverDER, err := x509.CreateCertificate(rand.Reader, serverTmpl, caCert, &serverKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	serverCertPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverDER})
	serverKeyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(serverKey)})
	tlsCert, err := tls.X509KeyPair(serverCertPEM, serverKeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{tlsCert}, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server, caPEM
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

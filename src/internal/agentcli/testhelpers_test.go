package agentcli

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testProjectID  = "11111111-1111-4111-8111-111111111111"
	testFileID     = "22222222-2222-4222-8222-222222222222"
	testPAT        = "fspat_test_pat_0123456789"
	testCredential = "fsc_test_credential_0123456789"
)

type agentResult struct {
	Code int
	Out  string
	Err  string
}

func runAgent(t *testing.T, stdin string, args ...string) agentResult {
	t.Helper()
	var out, errBuf bytes.Buffer
	code := Run(args, strings.NewReader(stdin), &out, &errBuf)
	return agentResult{Code: code, Out: out.String(), Err: errBuf.String()}
}

// isolateEnv points every ambient instance-selection/credential source at
// bogus locations so tests prove the agent CLI only uses --work-root.
func isolateEnv(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData"))
	t.Setenv("FEEDSTOCK_CONNECTOR_HOME", filepath.Join(t.TempDir(), "bogus-home"))
	t.Setenv("FEEDSTOCK_PAT", "invalid pat with spaces")
	t.Setenv("FEEDSTOCK_PAT_FILE", filepath.Join(t.TempDir(), "missing-pat.txt"))
}

func writeTestFile(t *testing.T, path string, content []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, content, mode); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("chmod %s: %v", path, err)
	}
}

func writeCATo(t *testing.T, path string, servers ...*httptest.Server) {
	t.Helper()
	var buf bytes.Buffer
	for _, server := range servers {
		cert := server.Certificate()
		if cert == nil {
			t.Fatal("test server has no certificate")
		}
		if err := pem.Encode(&buf, &pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}); err != nil {
			t.Fatal(err)
		}
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(buf.Bytes()) {
		t.Fatal("failed to append test CA")
	}
	writeTestFile(t, path, buf.Bytes(), 0o644)
}

type workRootOptions struct {
	container   bool
	centerURL   string
	localAPIURL string
	servers     []*httptest.Server
	// relativeCA writes ca_cert_file as "secrets/ca.crt" for standalone roots.
	relativeCA bool
	// configMutate runs before marshaling; nil fields can still be added.
	configMutate func(map[string]any)
	patContent   *string
	omitPAT      bool
	omitConfig   bool
	configRaw    []byte
	rootDir      string
}

type testWorkRoot struct {
	Root       string
	ConfigPath string
	PATPath    string
	CAPath     string
	StorageDir string
	Config     map[string]any
}

func newTestWorkRoot(t *testing.T, opts workRootOptions) *testWorkRoot {
	t.Helper()
	root := opts.rootDir
	if root == "" {
		root = filepath.Join(t.TempDir(), "data")
	}
	if err := os.MkdirAll(filepath.Join(root, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "storage"), 0o700); err != nil {
		t.Fatal(err)
	}
	caHost := filepath.Join(root, "secrets", "ca.crt")
	caConfig := ""
	if len(opts.servers) > 0 {
		writeCATo(t, caHost, opts.servers...)
		caConfig = caHost
		if opts.relativeCA && !opts.container {
			caConfig = "secrets/ca.crt"
		}
	} else if opts.relativeCA && !opts.container {
		writeTestFile(t, caHost, []byte("-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"), 0o644)
		caConfig = "secrets/ca.crt"
	}
	if opts.container && caConfig != "" {
		caConfig = "/data/secrets/ca.crt"
	}
	tlsCert := filepath.Join(root, "secrets", "tls.crt")
	tlsKey := filepath.Join(root, "secrets", "tls.key")
	storage := filepath.Join(root, "storage")
	if opts.container {
		tlsCert = "/data/secrets/tls.crt"
		tlsKey = "/data/secrets/tls.key"
		storage = "/data/storage"
	}
	centerURL := opts.centerURL
	if centerURL == "" {
		centerURL = "https://127.0.0.1:19443"
	}
	localURL := opts.localAPIURL
	if localURL == "" {
		localURL = "https://127.0.0.1:19444"
	}
	cfg := map[string]any{
		"connector_id":          "33333333-3333-4333-8333-333333333333",
		"credential":            testCredential,
		"center_url":            centerURL,
		"listen_host":           "127.0.0.1",
		"listen_port":           9044,
		"tls_cert_file":         tlsCert,
		"tls_key_file":          tlsKey,
		"public_fetch_origin":   localURL,
		"local_api_url":         localURL,
		"storage_dir":           storage,
		"allowed_origins":       []string{},
		"software_version":      "test",
		"heartbeat_interval_ms": 15000,
	}
	// ca_cert_file is optional (system-trust mode omits it); when present it
	// must be a non-empty path, so the fixture omits it rather than writing "".
	if caConfig != "" {
		cfg["ca_cert_file"] = caConfig
	}
	if opts.configMutate != nil {
		opts.configMutate(cfg)
	}
	if !opts.omitConfig {
		var raw []byte
		if opts.configRaw != nil {
			raw = opts.configRaw
		} else {
			var err error
			raw, err = json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
		}
		writeTestFile(t, filepath.Join(root, "connector.json"), raw, 0o600)
	}
	if !opts.omitPAT {
		content := testPAT + "\n"
		if opts.patContent != nil {
			content = *opts.patContent
		}
		writeTestFile(t, filepath.Join(root, "secrets", "pat.txt"), []byte(content), 0o600)
	}
	return &testWorkRoot{
		Root:       root,
		ConfigPath: filepath.Join(root, "connector.json"),
		PATPath:    filepath.Join(root, "secrets", "pat.txt"),
		CAPath:     caHost,
		StorageDir: filepath.Join(root, "storage"),
		Config:     cfg,
	}
}

func sha256Hex(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func writeSource(t *testing.T, dir, name, content string) (string, string) {
	t.Helper()
	path := filepath.Join(dir, name)
	writeTestFile(t, path, []byte(content), 0o600)
	return path, sha256Hex([]byte(content))
}

func validRequestMap(sourceA, hashA, sourceB, hashB string) map[string]any {
	return map[string]any{
		"schema_version": "1",
		"project": map[string]any{
			"name":    "project-a",
			"summary": "project summary",
			"tags":    []any{"tag1", "tag2"},
		},
		"files": []any{
			map[string]any{
				"path":            "docs/a.md",
				"local_disk_path": sourceA,
				"summary":         "file a summary",
				"content_hash":    hashA,
				"classification":  "L1",
			},
			map[string]any{
				"path":            "docs/b.md",
				"local_disk_path": sourceB,
				"summary":         "file b summary",
				"content_hash":    hashB,
				"classification":  "L2",
			},
		},
	}
}

func marshalJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func writeRequestFile(t *testing.T, dir string, value any) string {
	t.Helper()
	path := filepath.Join(dir, "request.json")
	writeTestFile(t, path, marshalJSON(t, value), 0o600)
	return path
}

func writeRequestRaw(t *testing.T, dir string, raw []byte) string {
	t.Helper()
	path := filepath.Join(dir, "request.json")
	writeTestFile(t, path, raw, 0o600)
	return path
}

func standardRequest(t *testing.T, dir string) (string, map[string]any) {
	t.Helper()
	srcDir := filepath.Join(dir, "src")
	srcA, hashA := writeSource(t, srcDir, "a.md", "content a")
	srcB, hashB := writeSource(t, srcDir, "b.md", "content b")
	req := validRequestMap(srcA, hashA, srcB, hashB)
	return writeRequestFile(t, dir, req), req
}

// assertNoOwnSecrets fails when any of the given own-instance values appear in
// agent-visible output.
func assertNoOwnSecrets(t *testing.T, output string, workRoot *testWorkRoot, extra ...string) {
	t.Helper()
	forbidden := []string{
		testPAT,
		testCredential,
		"BEGIN CERTIFICATE",
		"connector.json",
		"install.env",
		"secrets/pat.txt",
		"secrets",
		"FEEDSTOCK_PAT",
		"--pat",
		"--pat-file",
		"--config",
		"--home",
		"ca trust",
		"ca_cert_file",
		"tls.key",
	}
	if workRoot != nil {
		forbidden = append(forbidden, workRoot.Root, workRoot.ConfigPath, workRoot.PATPath)
	}
	forbidden = append(forbidden, extra...)
	for _, value := range forbidden {
		if value == "" {
			continue
		}
		if strings.Contains(output, value) {
			t.Errorf("agent-visible output leaked %q:\n%s", value, output)
		}
	}
}

func assertNoForbiddenHelpTokens(t *testing.T, output string) {
	t.Helper()
	for _, literal := range []string{
		"--config", "--pat", "--pat-file", "--home", "--skip-preflight",
		"FEEDSTOCK_PAT", "connector.json", "install.env", "secrets/pat.txt",
		"ca trust", "ca_cert_file", "tls.key", "feedstock-connector-ingest",
		"feedstock-connector-download", "secrets",
	} {
		if strings.Contains(output, literal) {
			t.Errorf("help/guide output contains forbidden %q:\n%s", literal, output)
		}
	}
	for _, decl := range []string{"PAT", "CA"} {
		for _, field := range strings.FieldsFunc(output, func(r rune) bool {
			return !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_')
		}) {
			if field == decl {
				t.Errorf("help/guide output contains standalone %q:\n%s", decl, output)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// HTTP fixtures
// ---------------------------------------------------------------------------

type ingestRecorder struct {
	mu       sync.Mutex
	auth     string
	cred     string
	body     []byte
	requests int
}

func newIngestServer(t *testing.T, rec *ingestRecorder, onRequest func(r *http.Request, body []byte) (int, string)) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.mu.Lock()
		rec.auth = r.Header.Get("Authorization")
		rec.cred = r.Header.Get("X-Feedstock-Connector-Token")
		rec.body = body
		rec.requests++
		rec.mu.Unlock()
		if r.Method != http.MethodPost || r.URL.Path != "/v1/projects/ingest" {
			http.NotFound(w, r)
			return
		}
		status := http.StatusOK
		response := `{"schema_version":"1","status":"created","project_id":"` + testProjectID + `","snapshot_hash":"` + strings.Repeat("a", 64) + `"}`
		if onRequest != nil {
			status, response = onRequest(r, body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	return srv
}

type downloadFixture struct {
	content        []byte
	hashHex        string
	center         *httptest.Server
	connector      *httptest.Server
	mu             sync.Mutex
	centerAuths    []string
	centerRequests int
	connectorCalls int32
	centerHandler  func(w http.ResponseWriter, r *http.Request) bool
	connectorHook  func(w http.ResponseWriter, r *http.Request) bool
}

func newDownloadFixture(t *testing.T, content []byte) *downloadFixture {
	t.Helper()
	hash := sha256.Sum256(content)
	hashHex := hex.EncodeToString(hash[:])
	ticket := strings.Repeat("d", 64)
	fx := &downloadFixture{content: content, hashHex: hashHex}
	fx.connector = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&fx.connectorCalls, 1)
		if fx.connectorHook != nil && fx.connectorHook(w, r) {
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/files/content" || r.URL.Query().Get("file_id") != testFileID {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+ticket {
			http.Error(w, "invalid ticket", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Feedstock-Content-Hash", hashHex)
		w.Header().Set("Content-Length", fmt.Sprint(len(content)))
		_, _ = w.Write(content)
	}))
	fx.center = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fx.mu.Lock()
		fx.centerAuths = append(fx.centerAuths, r.Header.Get("Authorization"))
		fx.centerRequests++
		fx.mu.Unlock()
		if fx.centerHandler != nil && fx.centerHandler(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/projects/detail":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"project_id": testProjectID,
				"files":      []map[string]any{{"file_id": testFileID, "path": "doc.txt", "content_hash": hashHex}},
			})
		case "/api/v1/files/fetch-ticket":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"schema_version": "1",
				"ticket":         ticket,
				"file_id":        testFileID,
				"file_hash":      hashHex,
				"connector_url":  fx.connector.URL + "/v1/files/content",
				"expires_at":     time.Now().Add(time.Hour).Format(time.RFC3339),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fx.center.Close)
	t.Cleanup(fx.connector.Close)
	return fx
}

func (fx *downloadFixture) workRoot(t *testing.T, opts workRootOptions) *testWorkRoot {
	t.Helper()
	opts.centerURL = fx.center.URL
	opts.localAPIURL = fx.connector.URL
	opts.servers = []*httptest.Server{fx.center, fx.connector}
	return newTestWorkRoot(t, opts)
}

func (fx *downloadFixture) centerURL() string    { return fx.center.URL }
func (fx *downloadFixture) connectorURL() string { return fx.connector.URL }

func problemJSON(code, detail string) string {
	raw, _ := json.Marshal(map[string]any{"code": code, "title": "error", "detail": detail})
	return string(raw)
}

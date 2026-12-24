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
	testProjectID = "11111111-1111-4111-8111-111111111111"
	testFileID    = "22222222-2222-4222-8222-222222222222"
)

func writeCA(t *testing.T, path string, servers ...*httptest.Server) {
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
	// Ensure the PEM is valid and parseable by the same pool the CLI uses.
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(buf.Bytes()) {
		t.Fatal("failed to append test CA")
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func setupTestInstance(t *testing.T, kind, centerURL, localAPIURL string, servers ...*httptest.Server) (string, string) {
	t.Helper()
	root := t.TempDir()
	installDir := filepath.Join(root, "instance")
	dataDir := filepath.Join(installDir, "data")
	if err := os.MkdirAll(filepath.Join(dataDir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installDir, "connector.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "secrets", "pat.txt"), []byte("pat_test_token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	caHostPath := filepath.Join(dataDir, "ca.pem")
	cfgCACert := caHostPath
	cfgTLSCert := filepath.Join(dataDir, "connector.crt")
	cfgTLSKey := filepath.Join(dataDir, "connector.key")
	cfgStorage := filepath.Join(dataDir, "storage")
	if kind == "container" {
		// 容器形态的 connector.json 由容器内 setup 生成，路径是 /data 视图；
		// agent 工具在宿主机执行，必须按宿主数据目录映射后再读取。
		caHostPath = filepath.Join(dataDir, "secrets", "ca.crt")
		cfgCACert = "/data/secrets/ca.crt"
		cfgTLSCert = "/data/secrets/connector.crt"
		cfgTLSKey = "/data/secrets/connector.key"
		cfgStorage = "/data/storages"
	}
	writeCA(t, caHostPath, servers...)
	cfg := map[string]any{
		"connector_id":          "33333333-3333-4333-8333-333333333333",
		"credential":            "fsc_test_credential",
		"center_url":            centerURL,
		"ca_cert_file":          cfgCACert,
		"listen_host":           "127.0.0.1",
		"listen_port":           9044,
		"tls_cert_file":         cfgTLSCert,
		"tls_key_file":          cfgTLSKey,
		"public_fetch_url":      localAPIURL + "/v1/files/content",
		"local_api_url":         localAPIURL,
		"storage_dir":           cfgStorage,
		"allowed_origins":       []string{},
		"software_version":      "test",
		"heartbeat_interval_ms": 15000,
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "connector.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	env := fmt.Sprintf("INSTALL_FORMAT=1\nINSTALL_KIND=%s\nINSTALL_DIR=%s\nCONNECTOR_DATA_DIR=%s\nCONNECTOR_PORT=9044\nSOURCE_VERSION=test\n", kind, installDir, dataDir)
	if err := os.WriteFile(filepath.Join(installDir, "install.env"), []byte(env), 0o644); err != nil {
		t.Fatal(err)
	}
	return installDir, dataDir
}

func TestReadEnvFileAndPat(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, "install.env")
	content := "\ufeffINSTALL_FORMAT=1\r\nINSTALL_KIND=\"container\"\r\nINSTALL_DIR=/tmp/a b\r\nQUOTED=\"a\\\"b$$c\"\r\n# comment\r\n"
	if err := os.WriteFile(envPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	env, err := readEnvFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if env["INSTALL_FORMAT"] != "1" || env["INSTALL_KIND"] != "container" || env["INSTALL_DIR"] != "/tmp/a b" || env["QUOTED"] != `a"b$c` {
		t.Fatalf("unexpected env: %#v", env)
	}

	patPath := filepath.Join(dir, "pat.txt")
	if err := os.WriteFile(patPath, []byte("  pat_token  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pat, err := readConnectorPAT(patPath)
	if err != nil || pat != "pat_token" {
		t.Fatalf("pat=%q err=%v", pat, err)
	}
	if err := os.WriteFile(patPath, []byte("bad token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readConnectorPAT(patPath); err == nil {
		t.Fatal("expected invalid PAT error")
	}
}

func TestHelpDoesNotExposeOperatorCommands(t *testing.T) {
	for _, run := range []struct {
		name string
		fn   func([]string, io.Writer, io.Writer) int
		args []string
	}{
		{name: "download", fn: func(a []string, out, err io.Writer) int { return RunDownload(a, out, err) }, args: []string{"--help"}},
		{name: "ingest", fn: func(a []string, out, err io.Writer) int { return RunIngest(a, nil, out, err) }, args: []string{"--help"}},
	} {
		var out, err bytes.Buffer
		if code := run.fn(run.args, &out, &err); code != 0 {
			t.Fatalf("%s help exit=%d stderr=%s", run.name, code, err.String())
		}
		for _, forbidden := range []string{"feedstock-connector status", "feedstock-connector start", "feedstock-connector setup", "feedstock-connector logs"} {
			if strings.Contains(out.String(), forbidden) {
				t.Fatalf("%s help contains operator command %q", run.name, forbidden)
			}
		}
	}
}

func testDownloadServers(t *testing.T, content []byte, connectorHandler http.HandlerFunc) (*httptest.Server, *httptest.Server, *int32) {
	t.Helper()
	hash := sha256.Sum256(content)
	hashHex := hex.EncodeToString(hash[:])
	ticket := strings.Repeat("t", 64)
	var calls int32
	connector := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		if connectorHandler != nil {
			connectorHandler(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Feedstock-Content-Hash", hashHex)
		w.Header().Set("Content-Length", fmt.Sprint(len(content)))
		_, _ = w.Write(content)
	}))
	center := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
				"connector_url":  connector.URL + "/v1/files/content",
				"expires_at":     time.Now().Add(time.Hour).Format(time.RFC3339),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(center.Close)
	t.Cleanup(connector.Close)
	return center, connector, &calls
}

func TestDownloadSuccess(t *testing.T) {
	content := []byte("feedstock download test")
	center, connector, calls := testDownloadServers(t, content, nil)
	installDir, _ := setupTestInstance(t, "standalone", center.URL, connector.URL, center, connector)
	target := filepath.Join(t.TempDir(), "nested", "report.md")
	var out, err bytes.Buffer
	code := RunDownload([]string{"--home", installDir, "--project-id", testProjectID, "--file-id", testFileID, "--out", target, "--json"}, &out, &err)
	if code != 0 {
		t.Fatalf("download failed code=%d stderr=%s", code, err.String())
	}
	got, readErr := os.ReadFile(target)
	if readErr != nil || !bytes.Equal(got, content) {
		t.Fatalf("target content mismatch: err=%v got=%q", readErr, got)
	}
	if atomic.LoadInt32(calls) == 0 {
		t.Fatal("connector was not contacted")
	}
	var result map[string]any
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("json output invalid: %v (%s)", err, out.String())
	}
	if result["path"] != target || result["sha256"] == "" {
		t.Fatalf("unexpected result: %#v", result)
	}
}

func TestDownloadHashMismatchLeavesTargetUntouched(t *testing.T) {
	content := []byte("expected content")
	center, connector, _ := testDownloadServers(t, content, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Feedstock-Content-Hash", strings.Repeat("0", 64))
		_, _ = w.Write([]byte("tampered"))
	})
	installDir, _ := setupTestInstance(t, "standalone", center.URL, connector.URL, center, connector)
	target := filepath.Join(t.TempDir(), "report.md")
	var out, err bytes.Buffer
	code := RunDownload([]string{"--home", installDir, "--project-id", testProjectID, "--file-id", testFileID, "--out", target}, &out, &err)
	if code != 1 {
		t.Fatalf("expected exit 1, got %d stderr=%s", code, err.String())
	}
	if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
		t.Fatalf("target should not exist after hash mismatch: %v", statErr)
	}
	if strings.Contains(err.String(), "feedstock-connector status") || strings.Contains(err.String(), "feedstock-connector start") {
		t.Fatalf("error leaks operator command: %s", err.String())
	}
}

func TestIngestContainerRewritesPathAndCleansTaskDir(t *testing.T) {
	var dataDir string
	var mu sync.Mutex
	var receivedPath, receivedContent, auth, connToken string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/projects/ingest" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		files, _ := req["files"].([]any)
		if len(files) != 1 {
			http.Error(w, "bad files", http.StatusBadRequest)
			return
		}
		file := files[0].(map[string]any)
		path, _ := file["local_disk_path"].(string)
		hostPath := filepath.Join(dataDir, strings.TrimPrefix(path, "/data"))
		data, err := os.ReadFile(hostPath)
		mu.Lock()
		receivedPath = path
		receivedContent = string(data)
		auth = r.Header.Get("Authorization")
		connToken = r.Header.Get("X-Feedstock-Connector-Token")
		mu.Unlock()
		if err != nil {
			http.Error(w, "missing copied file", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"schema_version":"1","status":"created","project_id":"`+testProjectID+`","snapshot_hash":"`+strings.Repeat("a", 64)+`"}`)
	}))
	t.Cleanup(server.Close)
	installDir, dir := setupTestInstance(t, "container", server.URL, server.URL, server)
	dataDir = dir
	source := filepath.Join(t.TempDir(), "source.txt")
	if err := os.WriteFile(source, []byte("ingest content"), 0o600); err != nil {
		t.Fatal(err)
	}
	requestPath := filepath.Join(t.TempDir(), "request.json")
	request := map[string]any{
		"schema_version": "1",
		"project":        map[string]any{"name": "test", "summary": "test", "tags": []string{}},
		"files": []map[string]any{{
			"path":            "source.txt",
			"local_disk_path": source,
			"summary":         "test",
			"content_hash":    strings.Repeat("a", 64),
		}},
	}
	raw, _ := json.Marshal(request)
	if err := os.WriteFile(requestPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	var out, err bytes.Buffer
	code := RunIngest([]string{"--home", installDir, "--request", requestPath}, nil, &out, &err)
	if code != 0 {
		t.Fatalf("ingest failed code=%d stderr=%s", code, err.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.HasPrefix(receivedPath, "/data/.ingest-tmp/") {
		t.Fatalf("local_disk_path was not rewritten: %q", receivedPath)
	}
	if receivedContent != "ingest content" {
		t.Fatalf("copied content mismatch: %q", receivedContent)
	}
	if auth != "Bearer pat_test_token" || connToken != "fsc_test_credential" {
		t.Fatalf("unexpected auth headers: %q %q", auth, connToken)
	}
	entries, _ := os.ReadDir(filepath.Join(dataDir, ".ingest-tmp"))
	if len(entries) != 0 {
		t.Fatalf("task directory was not cleaned up: %v", entries)
	}
}

func TestIngestArgsAcceptLeadingSeparator(t *testing.T) {
	opts, fail := parseIngestArgs([]string{"--", "--request", "request.json"})
	if fail != nil {
		t.Fatalf("unexpected failure: %v", fail)
	}
	if opts.request != "request.json" {
		t.Fatalf("request=%q", opts.request)
	}
	if _, fail := parseIngestArgs([]string{"--", "--home", "/tmp/instance"}); fail == nil {
		t.Fatal("expected --home after -- to be rejected")
	}
}

func TestMapContainerDataPath(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	cases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{raw: "", want: "", ok: true},
		{raw: "/data", want: dataDir, ok: true},
		{raw: "/data/secrets/ca.crt", want: filepath.Join(dataDir, "secrets", "ca.crt"), ok: true},
		{raw: filepath.Join(dataDir, "ca.pem"), want: filepath.Join(dataDir, "ca.pem"), ok: true},
		{raw: "secrets/ca.crt", want: "secrets/ca.crt", ok: true},
		{raw: "/data/../etc/passwd", ok: false},
	}
	for _, tc := range cases {
		got, err := mapContainerDataPath(dataDir, tc.raw)
		if tc.ok {
			if err != nil || got != tc.want {
				t.Errorf("mapContainerDataPath(%q)=%q,%v want %q", tc.raw, got, err, tc.want)
			}
			continue
		}
		if err == nil {
			t.Errorf("mapContainerDataPath(%q) expected error, got %q", tc.raw, got)
		}
	}
}

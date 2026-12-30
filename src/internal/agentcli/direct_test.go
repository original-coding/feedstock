package agentcli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const directTestCredential = "fsc_direct_test_credential"

func writeDirectConfig(t *testing.T, dir, centerURL, localAPIURL, caRelPath string) string {
	t.Helper()
	cfg := map[string]any{
		"connector_id":          "44444444-4444-4444-8444-444444444444",
		"credential":            directTestCredential,
		"center_url":            centerURL,
		"ca_cert_file":          caRelPath,
		"listen_host":           "127.0.0.1",
		"listen_port":           9044,
		"tls_cert_file":         filepath.Join(dir, "connector.crt"),
		"tls_key_file":          filepath.Join(dir, "connector.key"),
		"public_fetch_origin":   "https://127.0.0.1:9044",
		"local_api_url":         localAPIURL,
		"storage_dir":           filepath.Join(dir, "storage"),
		"allowed_origins":       []string{},
		"software_version":      "test",
		"heartbeat_interval_ms": 15000,
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "connector.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeDirectRequest(t *testing.T, dir string) (string, []byte) {
	t.Helper()
	body := map[string]any{
		"schema_version": "1",
		"project":        map[string]any{"name": "direct-run", "summary": "direct", "tags": []string{}},
		"files":          []any{},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "request.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path, raw
}

type ingestRecorder struct {
	mu       sync.Mutex
	auth     string
	cred     string
	body     []byte
	requests int
}

func newIngestTestServer(t *testing.T, rec *ingestRecorder) *httptest.Server {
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
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"schema_version":"1","status":"created","project_id":"`+testProjectID+`","snapshot_hash":"`+strings.Repeat("a", 64)+`"}`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestIngestDirectRunPATPrecedence(t *testing.T) {
	dir := t.TempDir()
	reqPath, reqBody := writeDirectRequest(t, dir)
	patFile := filepath.Join(dir, "pat-file.txt")
	if err := os.WriteFile(patFile, []byte("file_pat_token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	envPatFile := filepath.Join(dir, "env-pat-file.txt")
	if err := os.WriteFile(envPatFile, []byte("env_file_pat_token\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		args     []string
		envPat   string
		envFile  string
		wantAuth string
	}{
		{
			name:     "flag-beats-file-and-env",
			args:     []string{"--config", "", "--pat", "flag_pat_token", "--pat-file", patFile},
			envPat:   "env_pat_token",
			envFile:  envPatFile,
			wantAuth: "Bearer flag_pat_token",
		},
		{
			name:     "flag-equals-form",
			args:     []string{"--config=", "--pat=equals_pat_token"},
			envPat:   "env_pat_token",
			wantAuth: "Bearer equals_pat_token",
		},
		{
			name:     "pat-file-beats-env",
			args:     []string{"--config", "", "--pat-file", patFile},
			envPat:   "env_pat_token",
			envFile:  envPatFile,
			wantAuth: "Bearer file_pat_token",
		},
		{
			name:     "env-pat-beats-env-file",
			args:     []string{"--config", ""},
			envPat:   "env_pat_token",
			envFile:  envPatFile,
			wantAuth: "Bearer env_pat_token",
		},
		{
			name:     "env-pat-file",
			args:     []string{"--config", ""},
			envFile:  envPatFile,
			wantAuth: "Bearer env_file_pat_token",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &ingestRecorder{}
			srv := newIngestTestServer(t, rec)
			writeCA(t, filepath.Join(dir, "ca.pem"), srv)
			cfgPath := writeDirectConfig(t, dir, srv.URL, srv.URL, "ca.pem")
			args := append([]string{}, tc.args...)
			for i := range args {
				if args[i] == "" {
					args[i] = cfgPath
				}
				if args[i] == "--config=" {
					args[i] = "--config=" + cfgPath
				}
			}
			args = append(args, "--request", reqPath)
			t.Setenv("FEEDSTOCK_PAT", tc.envPat)
			t.Setenv("FEEDSTOCK_PAT_FILE", tc.envFile)
			var out, stderr bytes.Buffer
			code := RunIngest(args, nil, &out, &stderr)
			if code != 0 {
				t.Fatalf("ingest exit=%d stderr=%s", code, stderr.String())
			}
			rec.mu.Lock()
			defer rec.mu.Unlock()
			if rec.requests != 1 {
				t.Fatalf("expected 1 request, got %d", rec.requests)
			}
			if rec.auth != tc.wantAuth {
				t.Fatalf("Authorization=%q want %q", rec.auth, tc.wantAuth)
			}
			if rec.cred != directTestCredential {
				t.Fatalf("connector credential header=%q", rec.cred)
			}
			if string(rec.body) != string(reqBody) {
				t.Fatalf("request body changed: got %q want %q", rec.body, reqBody)
			}
			if !strings.Contains(out.String(), `"status":"created"`) {
				t.Fatalf("stdout missing ingest result: %s", out.String())
			}
		})
	}
}

func TestIngestDirectRunStdinRequest(t *testing.T) {
	dir := t.TempDir()
	rec := &ingestRecorder{}
	srv := newIngestTestServer(t, rec)
	writeCA(t, filepath.Join(dir, "ca.pem"), srv)
	cfgPath := writeDirectConfig(t, dir, srv.URL, srv.URL, "ca.pem")
	_, reqBody := writeDirectRequest(t, dir)
	t.Setenv("FEEDSTOCK_PAT", "env_pat_token")
	var out, stderr bytes.Buffer
	code := RunIngest([]string{"--config", cfgPath, "--request", "-"}, bytes.NewReader(reqBody), &out, &stderr)
	if code != 0 {
		t.Fatalf("ingest exit=%d stderr=%s", code, stderr.String())
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if string(rec.body) != string(reqBody) {
		t.Fatalf("stdin body mismatch: got %q", rec.body)
	}
}

func TestIngestDirectRunDefaultLocalAPIURLAndIgnoresInstanceEnv(t *testing.T) {
	rec := &ingestRecorder{}
	srv := newIngestTestServer(t, rec)
	parsed, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeCA(t, filepath.Join(dir, "ca.pem"), srv)
	// local_api_url 缺省时应由 listen_port 推导为 https://127.0.0.1:<port>。
	cfg := map[string]any{
		"connector_id":          "44444444-4444-4444-8444-444444444444",
		"credential":            directTestCredential,
		"center_url":            srv.URL,
		"ca_cert_file":          "ca.pem",
		"listen_host":           "127.0.0.1",
		"listen_port":           port,
		"tls_cert_file":         filepath.Join(dir, "connector.crt"),
		"tls_key_file":          filepath.Join(dir, "connector.key"),
		"public_fetch_origin":   "https://127.0.0.1:" + parsed.Port(),
		"storage_dir":           filepath.Join(dir, "storage"),
		"allowed_origins":       []string{},
		"software_version":      "test",
		"heartbeat_interval_ms": 15000,
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "connector.json")
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	reqPath, _ := writeDirectRequest(t, dir)
	// 实例环境变量不应影响直跑模式。
	t.Setenv("FEEDSTOCK_CONNECTOR_HOME", filepath.Join(dir, "nonexistent-instance"))
	t.Setenv("FEEDSTOCK_PAT", "env_pat_token")
	t.Setenv("FEEDSTOCK_PAT_FILE", "")
	var out, stderr bytes.Buffer
	code := RunIngest([]string{"--config", cfgPath, "--request", reqPath}, nil, &out, &stderr)
	if code != 0 {
		t.Fatalf("ingest exit=%d stderr=%s", code, stderr.String())
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.requests != 1 || rec.auth != "Bearer env_pat_token" {
		t.Fatalf("requests=%d auth=%q", rec.requests, rec.auth)
	}
}

func TestIngestDirectRunMissingPATDoesNotReadSecretsFile(t *testing.T) {
	dir := t.TempDir()
	rec := &ingestRecorder{}
	srv := newIngestTestServer(t, rec)
	writeCA(t, filepath.Join(dir, "ca.pem"), srv)
	cfgPath := writeDirectConfig(t, dir, srv.URL, srv.URL, "ca.pem")
	reqPath, _ := writeDirectRequest(t, dir)
	// A secrets/pat.txt next to connector.json must not be consulted in direct-run mode.
	if err := os.MkdirAll(filepath.Join(dir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets", "pat.txt"), []byte("implicit_secret_pat\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEEDSTOCK_PAT", "")
	t.Setenv("FEEDSTOCK_PAT_FILE", "")
	var out, stderr bytes.Buffer
	code := RunIngest([]string{"--config", cfgPath, "--request", reqPath}, nil, &out, &stderr)
	if code != 2 {
		t.Fatalf("expected exit 2, got %d stdout=%s stderr=%s", code, out.String(), stderr.String())
	}
	if rec.requests != 0 {
		t.Fatalf("server should not be called without PAT, got %d requests", rec.requests)
	}
	if !strings.Contains(stderr.String(), "缺少 PAT") {
		t.Fatalf("stderr should explain missing PAT: %s", stderr.String())
	}
	if strings.Contains(stderr.String(), "implicit_secret_pat") {
		t.Fatalf("stderr leaked PAT: %s", stderr.String())
	}
}

func TestIngestDirectRunErrors(t *testing.T) {
	t.Run("invalid-flag-does-not-fall-back-to-env", func(t *testing.T) {
		dir := t.TempDir()
		rec := &ingestRecorder{}
		srv := newIngestTestServer(t, rec)
		writeCA(t, filepath.Join(dir, "ca.pem"), srv)
		cfgPath := writeDirectConfig(t, dir, srv.URL, srv.URL, "ca.pem")
		reqPath, _ := writeDirectRequest(t, dir)
		t.Setenv("FEEDSTOCK_PAT", "env_pat_token")
		t.Setenv("FEEDSTOCK_PAT_FILE", "")
		var out, stderr bytes.Buffer
		code := RunIngest([]string{"--config", cfgPath, "--pat", "bad pat token", "--request", reqPath}, nil, &out, &stderr)
		if code != 2 {
			t.Fatalf("expected exit 2, got %d", code)
		}
		if rec.requests != 0 {
			t.Fatalf("server should not be called, got %d", rec.requests)
		}
		if strings.Contains(stderr.String(), "bad pat token") {
			t.Fatalf("stderr leaked PAT value: %s", stderr.String())
		}
	})

	t.Run("invalid-pat-file", func(t *testing.T) {
		dir := t.TempDir()
		rec := &ingestRecorder{}
		srv := newIngestTestServer(t, rec)
		writeCA(t, filepath.Join(dir, "ca.pem"), srv)
		cfgPath := writeDirectConfig(t, dir, srv.URL, srv.URL, "ca.pem")
		reqPath, _ := writeDirectRequest(t, dir)
		badFile := filepath.Join(dir, "bad-pat.txt")
		if err := os.WriteFile(badFile, []byte("bad token with space\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("FEEDSTOCK_PAT", "")
		t.Setenv("FEEDSTOCK_PAT_FILE", "")
		var out, stderr bytes.Buffer
		code := RunIngest([]string{"--config", cfgPath, "--pat-file", badFile, "--request", reqPath}, nil, &out, &stderr)
		if code != 2 {
			t.Fatalf("expected exit 2, got %d stderr=%s", code, stderr.String())
		}
		if rec.requests != 0 {
			t.Fatalf("server should not be called, got %d", rec.requests)
		}
	})

	t.Run("missing-config", func(t *testing.T) {
		dir := t.TempDir()
		reqPath, _ := writeDirectRequest(t, dir)
		t.Setenv("FEEDSTOCK_PAT", "env_pat_token")
		t.Setenv("FEEDSTOCK_PAT_FILE", "")
		var out, stderr bytes.Buffer
		code := RunIngest([]string{"--config", filepath.Join(dir, "missing.json"), "--request", reqPath}, nil, &out, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "--config") {
			t.Fatalf("expected exit 2 mentioning --config, got code=%d stderr=%s", code, stderr.String())
		}
	})

	t.Run("invalid-config-json", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "connector.json")
		if err := os.WriteFile(cfgPath, []byte("{not-json"), 0o600); err != nil {
			t.Fatal(err)
		}
		reqPath, _ := writeDirectRequest(t, dir)
		t.Setenv("FEEDSTOCK_PAT", "env_pat_token")
		t.Setenv("FEEDSTOCK_PAT_FILE", "")
		var out, stderr bytes.Buffer
		code := RunIngest([]string{"--config", cfgPath, "--request", reqPath}, nil, &out, &stderr)
		if code != 2 {
			t.Fatalf("expected exit 2, got %d stderr=%s", code, stderr.String())
		}
	})

	t.Run("insecure-local-api-url", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := writeDirectConfig(t, dir, "https://localhost:8443", "http://127.0.0.1:9044", "ca.pem")
		reqPath, _ := writeDirectRequest(t, dir)
		t.Setenv("FEEDSTOCK_PAT", "env_pat_token")
		t.Setenv("FEEDSTOCK_PAT_FILE", "")
		var out, stderr bytes.Buffer
		code := RunIngest([]string{"--config", cfgPath, "--request", reqPath}, nil, &out, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "local_api_url") {
			t.Fatalf("expected exit 2 for insecure local_api_url, got code=%d stderr=%s", code, stderr.String())
		}
	})

	t.Run("insecure-center-url", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := writeDirectConfig(t, dir, "http://localhost:8443", "https://127.0.0.1:9044", "ca.pem")
		reqPath, _ := writeDirectRequest(t, dir)
		t.Setenv("FEEDSTOCK_PAT", "env_pat_token")
		t.Setenv("FEEDSTOCK_PAT_FILE", "")
		var out, stderr bytes.Buffer
		code := RunIngest([]string{"--config", cfgPath, "--request", reqPath}, nil, &out, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "center_url") {
			t.Fatalf("expected exit 2 for insecure center_url, got code=%d stderr=%s", code, stderr.String())
		}
	})

	t.Run("missing-ca-file", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := writeDirectConfig(t, dir, "https://localhost:8443", "https://127.0.0.1:9044", "missing-ca.pem")
		reqPath, _ := writeDirectRequest(t, dir)
		t.Setenv("FEEDSTOCK_PAT", "env_pat_token")
		t.Setenv("FEEDSTOCK_PAT_FILE", "")
		var out, stderr bytes.Buffer
		code := RunIngest([]string{"--config", cfgPath, "--request", reqPath}, nil, &out, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "CA") {
			t.Fatalf("expected exit 2 for missing CA, got code=%d stderr=%s", code, stderr.String())
		}
	})

	t.Run("config-and-home-conflict", func(t *testing.T) {
		dir := t.TempDir()
		reqPath, _ := writeDirectRequest(t, dir)
		var out, stderr bytes.Buffer
		code := RunIngest([]string{"--config", filepath.Join(dir, "connector.json"), "--home", dir, "--request", reqPath}, nil, &out, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "--config") {
			t.Fatalf("expected exit 2 for conflicting modes, got code=%d stderr=%s", code, stderr.String())
		}
	})

	t.Run("pat-without-config", func(t *testing.T) {
		dir := t.TempDir()
		reqPath, _ := writeDirectRequest(t, dir)
		t.Setenv("FEEDSTOCK_CONNECTOR_HOME", "")
		var out, stderr bytes.Buffer
		code := RunIngest([]string{"--home", dir, "--pat", "pat_token", "--request", reqPath}, nil, &out, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "--pat") {
			t.Fatalf("expected exit 2 for --pat in instance mode, got code=%d stderr=%s", code, stderr.String())
		}
	})
}

func TestIngestInstanceModeIgnoresDirectEnvAndRejectsOverrides(t *testing.T) {
	rec := &ingestRecorder{}
	srv := newIngestTestServer(t, rec)
	installDir, _ := setupTestInstance(t, "standalone", srv.URL, srv.URL, srv)
	dir := t.TempDir()
	reqPath, _ := writeDirectRequest(t, dir)
	envPatFile := filepath.Join(dir, "env-pat.txt")
	if err := os.WriteFile(envPatFile, []byte("env_file_pat_token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FEEDSTOCK_PAT", "env_pat_token")
	t.Setenv("FEEDSTOCK_PAT_FILE", envPatFile)

	var out, stderr bytes.Buffer
	code := RunIngest([]string{"--home", installDir, "--request", reqPath}, nil, &out, &stderr)
	if code != 0 {
		t.Fatalf("instance ingest exit=%d stderr=%s", code, stderr.String())
	}
	rec.mu.Lock()
	gotAuth := rec.auth
	requests := rec.requests
	rec.mu.Unlock()
	if requests != 1 || gotAuth != "Bearer pat_test_token" {
		t.Fatalf("instance mode should use secrets/pat.txt, got requests=%d auth=%q", requests, gotAuth)
	}

	var out2, stderr2 bytes.Buffer
	code = RunIngest([]string{"--home", installDir, "--pat", "flag_pat_token", "--request", reqPath}, nil, &out2, &stderr2)
	if code != 2 {
		t.Fatalf("expected exit 2 for --pat in instance mode, got %d stderr=%s", code, stderr2.String())
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.requests != 1 {
		t.Fatalf("instance mode with --pat must not send request, requests=%d", rec.requests)
	}
}

type directDownloadServers struct {
	centerURL      string
	connectorURL   string
	content        []byte
	hashHex        string
	center         *httptest.Server
	connector      *httptest.Server
	mu             sync.Mutex
	centerAuths    []string
	centerRequests int
	connectorCalls int32
}

func newDirectDownloadServers(t *testing.T, content []byte) *directDownloadServers {
	t.Helper()
	hash := sha256.Sum256(content)
	hashHex := hex.EncodeToString(hash[:])
	ticket := strings.Repeat("d", 64)
	fx := &directDownloadServers{content: content, hashHex: hashHex}
	fx.connector = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&fx.connectorCalls, 1)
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
	fx.centerURL = fx.center.URL
	fx.connectorURL = fx.connector.URL
	return fx
}

func TestDownloadDirectRun(t *testing.T) {
	fx := newDirectDownloadServers(t, []byte("direct download content"))
	dir := t.TempDir()
	writeCA(t, filepath.Join(dir, "ca.pem"), fx.center, fx.connector)
	cfgPath := writeDirectConfig(t, dir, fx.centerURL, fx.connectorURL, "ca.pem")
	patFile := filepath.Join(dir, "pat-file.txt")
	if err := os.WriteFile(patFile, []byte("file_pat_token\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("pat-file-beats-env", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "nested", "doc.bin")
		t.Setenv("FEEDSTOCK_PAT", "env_pat_token")
		t.Setenv("FEEDSTOCK_PAT_FILE", "")
		var out, stderr bytes.Buffer
		code := RunDownload([]string{"--config", cfgPath, "--pat-file", patFile, "--project-id", testProjectID, "--file-id", testFileID, "--out", target, "--json"}, &out, &stderr)
		if code != 0 {
			t.Fatalf("download exit=%d stderr=%s", code, stderr.String())
		}
		got, err := os.ReadFile(target)
		if err != nil || !bytes.Equal(got, fx.content) {
			t.Fatalf("target mismatch: err=%v got=%q", err, got)
		}
		fx.mu.Lock()
		auths := append([]string{}, fx.centerAuths...)
		requests := fx.centerRequests
		fx.mu.Unlock()
		if requests == 0 || len(auths) == 0 {
			t.Fatal("center was not contacted")
		}
		for _, auth := range auths {
			if auth != "Bearer file_pat_token" {
				t.Fatalf("unexpected center authorization: %q", auth)
			}
		}
		var result map[string]any
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatalf("json output invalid: %v (%s)", err, out.String())
		}
		if result["path"] != target || result["sha256"] != fx.hashHex || result["content_hash"] != fx.hashHex {
			t.Fatalf("unexpected result: %#v", result)
		}
	})

	t.Run("flag-pat-beats-file", func(t *testing.T) {
		before := atomic.LoadInt32(&fx.connectorCalls)
		target := filepath.Join(t.TempDir(), "doc.bin")
		t.Setenv("FEEDSTOCK_PAT", "env_pat_token")
		t.Setenv("FEEDSTOCK_PAT_FILE", "")
		fx.mu.Lock()
		fx.centerAuths = nil
		fx.centerRequests = 0
		fx.mu.Unlock()
		var out, stderr bytes.Buffer
		code := RunDownload([]string{"--config=" + cfgPath, "--pat=flag_pat_token", "--pat-file", patFile, "--project-id", testProjectID, "--file-id", testFileID, "--out", target}, &out, &stderr)
		if code != 0 {
			t.Fatalf("download exit=%d stderr=%s", code, stderr.String())
		}
		if atomic.LoadInt32(&fx.connectorCalls) <= before {
			t.Fatal("connector was not contacted")
		}
		fx.mu.Lock()
		defer fx.mu.Unlock()
		if len(fx.centerAuths) == 0 || fx.centerAuths[0] != "Bearer flag_pat_token" {
			t.Fatalf("unexpected center auth: %#v", fx.centerAuths)
		}
	})

	t.Run("missing-pat-does-not-use-secrets-file", func(t *testing.T) {
		if err := os.MkdirAll(filepath.Join(dir, "secrets"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "secrets", "pat.txt"), []byte("implicit_secret_pat\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		before := atomic.LoadInt32(&fx.connectorCalls)
		fx.mu.Lock()
		centerBefore := fx.centerRequests
		fx.mu.Unlock()
		target := filepath.Join(t.TempDir(), "doc.bin")
		t.Setenv("FEEDSTOCK_PAT", "")
		t.Setenv("FEEDSTOCK_PAT_FILE", "")
		var out, stderr bytes.Buffer
		code := RunDownload([]string{"--config", cfgPath, "--project-id", testProjectID, "--file-id", testFileID, "--out", target}, &out, &stderr)
		if code != 2 {
			t.Fatalf("expected exit 2, got %d stderr=%s", code, stderr.String())
		}
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Fatalf("target should not be created, stat err=%v", err)
		}
		fx.mu.Lock()
		centerAfter := fx.centerRequests
		fx.mu.Unlock()
		if centerAfter != centerBefore || atomic.LoadInt32(&fx.connectorCalls) != before {
			t.Fatal("no network call should happen without PAT")
		}
	})

	t.Run("invalid-pat-does-not-fall-back-to-env", func(t *testing.T) {
		target := filepath.Join(t.TempDir(), "doc.bin")
		t.Setenv("FEEDSTOCK_PAT", "env_pat_token")
		t.Setenv("FEEDSTOCK_PAT_FILE", "")
		var out, stderr bytes.Buffer
		code := RunDownload([]string{"--config", cfgPath, "--pat", "bad pat token", "--project-id", testProjectID, "--file-id", testFileID, "--out", target}, &out, &stderr)
		if code != 2 {
			t.Fatalf("expected exit 2, got %d", code)
		}
		if strings.Contains(stderr.String(), "bad pat token") {
			t.Fatalf("stderr leaked PAT value: %s", stderr.String())
		}
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Fatalf("target should not be created, stat err=%v", err)
		}
	})

	t.Run("mode-and-flag-conflicts", func(t *testing.T) {
		base := []string{"--project-id", testProjectID, "--file-id", testFileID, "--out", filepath.Join(t.TempDir(), "doc.bin")}
		cases := [][]string{
			append([]string{"--config", cfgPath, "--home", dir}, base...),
			append([]string{"--home", dir, "--pat", "flag_pat_token"}, base...),
			append([]string{"--home", dir, "--pat-file", patFile}, base...),
		}
		for _, args := range cases {
			var out, stderr bytes.Buffer
			code := RunDownload(args, &out, &stderr)
			if code != 2 {
				t.Fatalf("args=%v expected exit 2, got %d stderr=%s", args, code, stderr.String())
			}
		}
	})
}

func TestNormalizePATToken(t *testing.T) {
	valid := strings.Repeat("a", 4096)
	cases := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "trims", raw: "  pat_token \n", want: "pat_token"},
		{name: "empty", raw: "   \n", wantErr: true},
		{name: "internal-space", raw: "pat token", wantErr: true},
		{name: "control", raw: "pat\x00token", wantErr: true},
		{name: "too-long", raw: valid + "a", wantErr: true},
		{name: "max-length", raw: valid, want: valid},
		{name: "invalid-utf8", raw: string([]byte{0xff, 0xfe}), wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizePATToken(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				if strings.Contains(err.Error(), tc.raw) && tc.raw != "" {
					t.Fatalf("error leaked token: %v", err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got=%q err=%v want %q", got, err, tc.want)
			}
		})
	}
}

func TestHelpDocumentsDirectRunFlags(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		fn   func([]string, io.Writer, io.Writer) int
	}{
		{name: "download", args: []string{"--help"}, fn: func(a []string, out, err io.Writer) int { return RunDownload(a, out, err) }},
		{name: "ingest", args: []string{"--help"}, fn: func(a []string, out, err io.Writer) int { return RunIngest(a, nil, out, err) }},
	} {
		var out, err bytes.Buffer
		if code := tc.fn(tc.args, &out, &err); code != 0 {
			t.Fatalf("%s help exit=%d stderr=%s", tc.name, code, err.String())
		}
		help := out.String()
		for _, want := range []string{"--config", "--pat", "--pat-file", "--home", "FEEDSTOCK_PAT", "FEEDSTOCK_PAT_FILE", "secrets/pat.txt"} {
			if !strings.Contains(help, want) {
				t.Fatalf("%s help missing %q", tc.name, want)
			}
		}
		for _, forbidden := range []string{"feedstock-connector status", "feedstock-connector start", "feedstock-connector setup", "feedstock-connector logs", "--insecure", "--direct"} {
			if strings.Contains(help, forbidden) {
				t.Fatalf("%s help contains forbidden %q", tc.name, forbidden)
			}
		}
	}
}

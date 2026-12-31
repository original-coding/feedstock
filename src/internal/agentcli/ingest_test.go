package agentcli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func singleFileRequest(localPath, hash string) map[string]any {
	return map[string]any{
		"schema_version": "1",
		"project":        map[string]any{"name": "project-x", "summary": "project x summary", "tags": []any{"x"}},
		"files": []any{map[string]any{
			"path":            "docs/x.md",
			"local_disk_path": localPath,
			"summary":         "file x summary",
			"content_hash":    hash,
			"classification":  "L1",
		}},
	}
}

func TestIngestStandaloneSuccessAndFlagForms(t *testing.T) {
	isolateEnv(t)
	base := t.TempDir()
	srcA, hashA := writeSource(t, filepath.Join(base, "src"), "a.md", "content a")
	req := singleFileRequest(srcA, hashA)
	reqPath := writeRequestFile(t, base, req)
	original, _ := os.ReadFile(reqPath)

	for _, form := range []struct {
		name string
		args []string
	}{
		{"after-command", []string{"ingest", "--work-root", "{root}", "--request", reqPath}},
		{"before-command", []string{"--work-root", "{root}", "ingest", "--request", reqPath}},
		{"equals-form", []string{"ingest", "--work-root={root}", "--request=" + reqPath}},
	} {
		t.Run(form.name, func(t *testing.T) {
			rec := &ingestRecorder{}
			server := newIngestServer(t, rec, nil)
			root := newTestWorkRoot(t, workRootOptions{centerURL: server.URL, localAPIURL: server.URL, servers: []*httptest.Server{server}})
			args := make([]string, len(form.args))
			for i, a := range form.args {
				args[i] = strings.ReplaceAll(a, "{root}", root.Root)
			}
			res := runAgent(t, "", args...)
			if res.Code != 0 || res.Err != "" {
				t.Fatalf("ingest: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
			}
			if !strings.HasSuffix(res.Out, "\n") {
				t.Errorf("ingest stdout must end with newline: %q", res.Out)
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(res.Out), &payload); err != nil {
				t.Fatalf("stdout not JSON: %v (%q)", err, res.Out)
			}
			if payload["status"] != "created" || payload["project_id"] != testProjectID {
				t.Errorf("unexpected ingest result: %#v", payload)
			}
			rec.mu.Lock()
			defer rec.mu.Unlock()
			if rec.requests != 1 || rec.auth != "Bearer "+testPAT || rec.cred != testCredential {
				t.Errorf("request headers: requests=%d auth=%q cred=%q", rec.requests, rec.auth, rec.cred)
			}
			// Standalone: request body is submitted unchanged (no path rewrite).
			var sent map[string]any
			if err := json.Unmarshal(rec.body, &sent); err != nil {
				t.Fatalf("sent body invalid: %v", err)
			}
			sentPath := sent["files"].([]any)[0].(map[string]any)["local_disk_path"]
			if sentPath != srcA {
				t.Errorf("standalone local_disk_path changed: %v", sentPath)
			}
			if _, err := os.Stat(filepath.Join(root.Root, ".ingest-tmp")); !os.IsNotExist(err) {
				t.Errorf("standalone ingest created .ingest-tmp: %v", err)
			}
			after, _ := os.ReadFile(reqPath)
			if string(after) != string(original) {
				t.Error("original request file modified")
			}
		})
	}
}

func TestIngestPreflightBlocksBeforeCopyOrConnector(t *testing.T) {
	isolateEnv(t)
	rec := &ingestRecorder{}
	server := newIngestServer(t, rec, nil)
	root := newTestWorkRoot(t, workRootOptions{centerURL: server.URL, localAPIURL: server.URL, servers: []*httptest.Server{server}})
	src, _ := writeSource(t, t.TempDir(), "doc.txt", "doc content")
	bad := singleFileRequest(src, strings.Repeat("0", 64))
	bad["project"].(map[string]any)["summary"] = "contains fspat_0123456789abcdef0123"
	delete(bad["files"].([]any)[0].(map[string]any), "classification")

	res := runAgent(t, "", "ingest", "--work-root", root.Root, "--request", writeRequestFile(t, t.TempDir(), bad))
	if res.Code != 1 || res.Out != "" {
		t.Fatalf("ingest preflight failure: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	for _, want := range []string{"[INFO]", "classification", "[FAIL]", "不符", "疑似包含", "不显示匹配内容"} {
		if !strings.Contains(res.Err, want) {
			t.Errorf("stderr missing %q:\n%s", want, res.Err)
		}
	}
	if strings.Contains(res.Err, "fspat_0123456789abcdef0123") {
		t.Errorf("matched secret leaked: %s", res.Err)
	}
	rec.mu.Lock()
	requests := rec.requests
	rec.mu.Unlock()
	if requests != 0 {
		t.Errorf("connector was contacted despite preflight failure: %d", requests)
	}
	if _, err := os.Stat(filepath.Join(root.Root, ".ingest-tmp")); !os.IsNotExist(err) {
		t.Errorf(".ingest-tmp was created despite preflight failure: %v", err)
	}

	// Work-root precedence: an invalid work root is an instance error (exit 2)
	// even when the request is also invalid.
	res = runAgent(t, "", "ingest", "--work-root", filepath.Join(t.TempDir(), "missing"), "--request", writeRequestFile(t, t.TempDir(), bad))
	if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "当前实例不可用") {
		t.Errorf("invalid work-root precedence: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
}

func TestIngestBusinessAuthAndResponseProjection(t *testing.T) {
	isolateEnv(t)
	srcDir := t.TempDir()
	src, hash := writeSource(t, srcDir, "doc.txt", "doc content")
	req := singleFileRequest(src, hash)
	reqPath := writeRequestFile(t, t.TempDir(), req)

	cases := []struct {
		name        string
		status      int
		body        string
		headerRID   string
		wantExit    int
		wantContain []string
		forbid      []string
	}{
		{
			name:        "business validation detail retained",
			status:      http.StatusUnprocessableEntity,
			body:        problemJSON("validation.failed", "project summary must be 1..4096 runes"),
			wantExit:    1,
			wantContain: []string{"validation.failed", "project summary must be 1..4096 runes", "请检查命令参数或接入请求"},
		},
		{
			name:        "own auth projected with request id",
			status:      http.StatusUnauthorized,
			body:        problemJSON("connector.credential_invalid", "detail-marker-xyz credential fsc_test_credential_0123456789 at /secret/path/connector.json"),
			headerRID:   "req_abc123",
			wantExit:    1,
			wantContain: []string{"当前实例不可用", "connector.credential_invalid", "请求 ID：req_abc123"},
			forbid:      []string{"fsc_test_credential_0123456789", "connector.json", "/secret/path", "detail-marker-xyz"},
		},
		{
			name:        "auth token invalid projected",
			status:      http.StatusUnauthorized,
			body:        problemJSON("auth.token_invalid", "token fspat_test_pat_0123456789 expired at /data/secrets/pat.txt"),
			headerRID:   "req_def456",
			wantExit:    1,
			wantContain: []string{"当前实例不可用", "auth.token_invalid", "req_def456"},
			forbid:      []string{"fspat_test_pat_0123456789", "secrets", "/data"},
		},
		{
			name:        "access denied keeps business hint",
			status:      http.StatusForbidden,
			body:        problemJSON("access.denied", "not allowed to ingest this project"),
			wantExit:    1,
			wantContain: []string{"access.denied", "not allowed to ingest this project", "访问权限"},
		},
		{
			name:        "connector offline",
			status:      http.StatusConflict,
			body:        problemJSON("connector.offline", "connector is offline"),
			wantExit:    1,
			wantContain: []string{"connector.offline", "连接器当前不可用"},
		},
		{
			name:        "non-problem body never echoed",
			status:      http.StatusInternalServerError,
			body:        "internal stack trace fspat_test_pat_0123456789 /data/secrets/pat.txt",
			wantExit:    1,
			wantContain: []string{"连接器拒绝了接入请求（HTTP 500）"},
			forbid:      []string{"stack trace", "fspat_test_pat_0123456789", "secrets", "/data"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if r.Method != http.MethodPost || r.URL.Path != "/v1/projects/ingest" {
					http.NotFound(w, r)
					return
				}
				if tc.headerRID != "" {
					w.Header().Set("X-Request-Id", tc.headerRID)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(server.Close)
			root := newTestWorkRoot(t, workRootOptions{centerURL: server.URL, localAPIURL: server.URL, servers: []*httptest.Server{server}})
			res := runAgent(t, "", "ingest", "--work-root", root.Root, "--request", reqPath)
			if res.Code != tc.wantExit || res.Out != "" {
				t.Fatalf("code=%d out=%q err=%q", res.Code, res.Out, res.Err)
			}
			for _, want := range tc.wantContain {
				if !strings.Contains(res.Err, want) {
					t.Errorf("stderr missing %q:\n%s", want, res.Err)
				}
			}
			for _, forbidden := range append([]string{testPAT, testCredential, "connector.json", "secrets"}, tc.forbid...) {
				if strings.Contains(res.Err, forbidden) {
					t.Errorf("stderr leaked %q:\n%s", forbidden, res.Err)
				}
			}
		})
	}
}

func TestIngestTransportAndResponseSizeFailures(t *testing.T) {
	isolateEnv(t)
	src, hash := writeSource(t, t.TempDir(), "doc.txt", "doc")
	reqPath := writeRequestFile(t, t.TempDir(), singleFileRequest(src, hash))

	// Oversized response.
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(strings.Repeat("x", int(maxIngestResponseBytes)+10)))
	}))
	t.Cleanup(server.Close)
	root := newTestWorkRoot(t, workRootOptions{centerURL: server.URL, localAPIURL: server.URL, servers: []*httptest.Server{server}})
	res := runAgent(t, "", "ingest", "--work-root", root.Root, "--request", reqPath)
	if res.Code != 1 || !strings.Contains(res.Err, "过大") || res.Out != "" {
		t.Errorf("oversized response: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}

	// Unreachable connector local API.
	closed := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	root2 := newTestWorkRoot(t, workRootOptions{centerURL: closed.URL, localAPIURL: closed.URL, servers: []*httptest.Server{closed}})
	closed.Close()
	res = runAgent(t, "", "ingest", "--work-root", root2.Root, "--request", reqPath)
	if res.Code != 1 || res.Out != "" || !strings.Contains(res.Err, "无法连接连接器本地 API") {
		t.Errorf("unreachable ingest: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if strings.Contains(res.Err, "CA") || strings.Contains(res.Err, "证书") || strings.Contains(res.Err, closed.URL) {
		t.Errorf("transport error leaked own config details: %q", res.Err)
	}
}

func TestIngestStdinAndSizeLimits(t *testing.T) {
	isolateEnv(t)
	rec := &ingestRecorder{}
	server := newIngestServer(t, rec, nil)
	root := newTestWorkRoot(t, workRootOptions{centerURL: server.URL, localAPIURL: server.URL, servers: []*httptest.Server{server}})
	src, hash := writeSource(t, t.TempDir(), "doc.txt", "doc")
	raw := marshalJSON(t, singleFileRequest(src, hash))

	res := runAgent(t, string(raw), "ingest", "--work-root", root.Root, "--request", "-")
	if res.Code != 0 || res.Err != "" || !strings.Contains(res.Out, `"status":"created"`) {
		t.Fatalf("stdin ingest: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}

	oldLimit := maxIngestRequestBytes
	maxIngestRequestBytes = 32
	t.Cleanup(func() { maxIngestRequestBytes = oldLimit })
	before := rec.requests
	res = runAgent(t, string(raw), "ingest", "--work-root", root.Root, "--request", "-")
	if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "过大") {
		t.Errorf("stdin too large: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	res = runAgent(t, "", "ingest", "--work-root", root.Root, "--request", writeRequestRaw(t, t.TempDir(), raw))
	if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "过大") {
		t.Errorf("file too large: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	rec.mu.Lock()
	after := rec.requests
	rec.mu.Unlock()
	if after != before {
		t.Errorf("connector contacted for oversized requests: before=%d after=%d", before, after)
	}

	// Unreadable request file -> exit 2, connector untouched.
	rec.mu.Lock()
	before = rec.requests
	rec.mu.Unlock()
	res = runAgent(t, "", "ingest", "--work-root", root.Root, "--request", filepath.Join(t.TempDir(), "missing.json"))
	if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "无法读取接入请求文件") {
		t.Errorf("missing request: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	rec.mu.Lock()
	after = rec.requests
	rec.mu.Unlock()
	if after != before {
		t.Errorf("connector contacted for missing request")
	}
}

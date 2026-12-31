package agentcli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mixedContainerFixture builds a container-form work root with a source file
// that already lives in the container data view (<root>/fixture/hello.txt) and
// a separate host-readable source file.
type mixedContainerFixture struct {
	root        *testWorkRoot
	hostSrc     string
	dataContent string
	req         map[string]any
}

func newMixedContainerFixture(t *testing.T, centerURL, localAPIURL string, servers ...*httptest.Server) *mixedContainerFixture {
	t.Helper()
	root := newTestWorkRoot(t, workRootOptions{
		container:   true,
		centerURL:   centerURL,
		localAPIURL: localAPIURL,
		servers:     servers,
	})
	dataContent := "container data file"
	writeTestFile(t, filepath.Join(root.Root, "fixture", "hello.txt"), []byte(dataContent), 0o600)
	hostSrc, hostHash := writeSource(t, t.TempDir(), "host.txt", "host file content")
	req := map[string]any{
		"schema_version": "1",
		"project":        map[string]any{"name": "mixed", "summary": "mixed request", "tags": []any{"mixed"}},
		"files": []any{
			map[string]any{
				"path":            "fixture/hello.txt",
				"local_disk_path": "/data/fixture/hello.txt",
				"summary":         "container data file",
				"content_hash":    sha256Hex([]byte(dataContent)),
				"classification":  "L2",
			},
			map[string]any{
				"path":            "host.txt",
				"local_disk_path": hostSrc,
				"summary":         "host file",
				"content_hash":    hostHash,
				"classification":  "L1",
			},
		},
	}
	return &mixedContainerFixture{root: root, hostSrc: hostSrc, dataContent: dataContent, req: req}
}

func TestValidateContainerDataViewMapping(t *testing.T) {
	isolateEnv(t)
	fx := newDownloadFixture(t, []byte("x"))
	mixed := newMixedContainerFixture(t, fx.centerURL(), fx.connectorURL(), fx.center, fx.connector)

	// With the container work root, /data/fixture/hello.txt maps to
	// <root>/fixture/hello.txt and is hash-verified; exit 0.
	res := runAgent(t, "", "--work-root", mixed.root.Root, "validate", "--request", writeRequestFile(t, t.TempDir(), mixed.req))
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("container validate with work root: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if !strings.Contains(res.Out, "2 个文件的 content_hash 与本地文件一致") {
		t.Errorf("unexpected success output: %q", res.Out)
	}

	// Without a work root, /data-view paths are reported as unverified (note),
	// never silently passed or falsely reported as missing.
	res = runAgent(t, "", "validate", "--request", writeRequestFile(t, t.TempDir(), mixed.req))
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("container validate without work root: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if !strings.Contains(res.Out, "[INFO]") || !strings.Contains(res.Out, "--work-root") ||
		!strings.Contains(res.Out, "未离线核对") || !strings.Contains(res.Out, "1 个容器视图路径") {
		t.Errorf("missing unverified note: %q", res.Out)
	}

	// A mismatched hash on a /data-view path must fail when the work root is
	// available (never silently pass).
	bad := cloneMap(t, mixed.req)
	bad["files"].([]any)[0].(map[string]any)["content_hash"] = strings.Repeat("0", 64)
	res = runAgent(t, "", "--work-root", mixed.root.Root, "validate", "--request", writeRequestFile(t, t.TempDir(), bad))
	if res.Code != 1 || !strings.Contains(res.Err, "不符") {
		t.Errorf("hash mismatch on /data path: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if strings.Contains(res.Out+res.Err, mixed.root.Root) {
		t.Errorf("validate output leaked work root path: %q", res.Out+res.Err)
	}

	// A /data-view path that does not map to an existing work-root file fails.
	missing := cloneMap(t, mixed.req)
	missing["files"].([]any)[0].(map[string]any)["local_disk_path"] = "/data/fixture/missing.txt"
	res = runAgent(t, "", "--work-root", mixed.root.Root, "validate", "--request", writeRequestFile(t, t.TempDir(), missing))
	if res.Code != 1 || !strings.Contains(res.Err, "不存在或不可读") {
		t.Errorf("missing /data path: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}

	// A standalone work root does not map /data paths: treated as host path ->
	// missing/unreadable.
	standalone := newTestWorkRoot(t, workRootOptions{})
	res = runAgent(t, "", "--work-root", standalone.Root, "validate", "--request", writeRequestFile(t, t.TempDir(), mixed.req))
	if res.Code != 1 || !strings.Contains(res.Err, "不存在或不可读") {
		t.Errorf("standalone /data path must not map: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
}

func TestIngestContainerMixedPathsCopiesOnlyHostFiles(t *testing.T) {
	isolateEnv(t)
	var root *testWorkRoot
	var dataContent string
	var req map[string]any

	var seenDataPath, seenHostPath, copiedContent string
	var taskDirMode, copiedMode os.FileMode
	var taskEntriesDuring int
	var dataUnchanged bool

	rec := &ingestRecorder{}
	server := newIngestServer(t, rec, func(r *http.Request, body []byte) (int, string) {
		var parsed map[string]any
		if err := json.Unmarshal(body, &parsed); err != nil {
			return http.StatusBadRequest, problemJSON("validation.failed", "bad json")
		}
		files := parsed["files"].([]any)
		for _, raw := range files {
			file := raw.(map[string]any)
			switch file["path"] {
			case "fixture/hello.txt":
				seenDataPath = file["local_disk_path"].(string)
			case "host.txt":
				seenHostPath = file["local_disk_path"].(string)
			}
		}
		hostRel := strings.TrimPrefix(seenHostPath, "/data/")
		hostPath := filepath.Join(root.Root, filepath.FromSlash(hostRel))
		if data, err := os.ReadFile(hostPath); err == nil {
			copiedContent = string(data)
		}
		if info, err := os.Stat(hostPath); err == nil {
			copiedMode = info.Mode().Perm()
		}
		if idx := strings.Index(hostRel, ".ingest-tmp/"); idx >= 0 {
			rest := strings.TrimPrefix(hostRel[idx+len(".ingest-tmp/"):], "/")
			taskName := strings.Split(rest, "/")[0]
			if info, err := os.Stat(filepath.Join(root.Root, ".ingest-tmp", taskName)); err == nil {
				taskDirMode = info.Mode().Perm()
			}
			if entries, err := os.ReadDir(filepath.Join(root.Root, ".ingest-tmp")); err == nil {
				taskEntriesDuring = len(entries)
			}
		}
		// The /data-view source must still be untouched during the request.
		if data, err := os.ReadFile(filepath.Join(root.Root, "fixture", "hello.txt")); err == nil && string(data) == dataContent {
			dataUnchanged = true
		}
		return http.StatusOK, `{"schema_version":"1","status":"created","project_id":"` + testProjectID + `","snapshot_hash":"` + strings.Repeat("a", 64) + `"}`
	})
	mixed := newMixedContainerFixture(t, server.URL, server.URL, server)
	root, dataContent, req = mixed.root, mixed.dataContent, mixed.req

	requestPath := writeRequestFile(t, t.TempDir(), req)
	originalRequest, err := os.ReadFile(requestPath)
	if err != nil {
		t.Fatal(err)
	}
	res := runAgent(t, "", "ingest", "--work-root", root.Root, "--request", requestPath)
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("container ingest: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if !strings.Contains(res.Out, `"status":"created"`) {
		t.Errorf("stdout = %q", res.Out)
	}

	if seenDataPath != "/data/fixture/hello.txt" {
		t.Errorf("/data-view path was rewritten: %q", seenDataPath)
	}
	if !strings.HasPrefix(seenHostPath, "/data/.ingest-tmp/") || !strings.Contains(seenHostPath, "/0002-") {
		t.Errorf("host path was not rewritten to .ingest-tmp: %q", seenHostPath)
	}
	if copiedContent != "host file content" {
		t.Errorf("copied host content = %q", copiedContent)
	}
	if taskDirMode != 0o700 {
		t.Errorf("task dir mode = %o, want 700", taskDirMode)
	}
	if copiedMode != 0o600 {
		t.Errorf("copied file mode = %o, want 600", copiedMode)
	}
	if taskEntriesDuring != 1 {
		t.Errorf("task entries during request = %d, want 1", taskEntriesDuring)
	}
	if !dataUnchanged {
		t.Error("/data fixture changed during ingest")
	}
	// Task directory cleaned after the request; original request file unchanged.
	entries, err := os.ReadDir(filepath.Join(root.Root, ".ingest-tmp"))
	if err != nil {
		t.Fatalf("read .ingest-tmp: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf(".ingest-tmp not cleaned: %v", entries)
	}
	afterRequest, _ := os.ReadFile(requestPath)
	if string(afterRequest) != string(originalRequest) {
		t.Error("original request file was modified")
	}
	// The copied host file must not survive.
	if _, err := os.Stat(filepath.Join(root.Root, filepath.FromSlash(strings.TrimPrefix(seenHostPath, "/data/")))); !os.IsNotExist(err) {
		t.Errorf("copied file still exists after cleanup: %v", err)
	}

	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.requests != 1 || rec.auth != "Bearer "+testPAT || rec.cred != testCredential {
		t.Errorf("request auth mismatch: requests=%d auth=%q cred=%q", rec.requests, rec.auth, rec.cred)
	}
}

func TestIngestContainerBlocksOnDataHashMismatch(t *testing.T) {
	isolateEnv(t)
	rec := &ingestRecorder{}
	server := newIngestServer(t, rec, nil)
	mixed := newMixedContainerFixture(t, server.URL, server.URL, server)
	bad := cloneMap(t, mixed.req)
	bad["files"].([]any)[0].(map[string]any)["content_hash"] = strings.Repeat("0", 64)

	res := runAgent(t, "", "ingest", "--work-root", mixed.root.Root, "--request", writeRequestFile(t, t.TempDir(), bad))
	if res.Code != 1 || res.Out != "" || !strings.Contains(res.Err, "不符") {
		t.Fatalf("ingest data hash mismatch: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if rec.requests != 0 {
		t.Errorf("connector was contacted despite preflight failure: %d", rec.requests)
	}
	if _, err := os.Stat(filepath.Join(mixed.root.Root, ".ingest-tmp")); !os.IsNotExist(err) {
		t.Errorf(".ingest-tmp was created despite preflight failure: %v", err)
	}
}

func TestIngestStandaloneDoesNotMapDataPaths(t *testing.T) {
	isolateEnv(t)
	rec := &ingestRecorder{}
	server := newIngestServer(t, rec, nil)
	root := newTestWorkRoot(t, workRootOptions{centerURL: server.URL, localAPIURL: server.URL, servers: []*httptest.Server{server}})
	// /data/fixture/hello.txt exists nowhere on the host; standalone must treat it
	// as missing and refuse before any copy/contact.
	req := map[string]any{
		"schema_version": "1",
		"project":        map[string]any{"name": "standalone-data", "summary": "standalone", "tags": []any{"x"}},
		"files": []any{map[string]any{
			"path":            "fixture/hello.txt",
			"local_disk_path": "/data/fixture/hello.txt",
			"summary":         "file",
			"content_hash":    strings.Repeat("a", 64),
			"classification":  "L1",
		}},
	}
	res := runAgent(t, "", "ingest", "--work-root", root.Root, "--request", writeRequestFile(t, t.TempDir(), req))
	if res.Code != 1 || !strings.Contains(res.Err, "不存在或不可读") {
		t.Fatalf("standalone /data path: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if rec.requests != 0 {
		t.Errorf("connector contacted: %d", rec.requests)
	}
}

func TestIngestContainerCleansTaskDirOnConnectorError(t *testing.T) {
	isolateEnv(t)
	rec := &ingestRecorder{}
	server := newIngestServer(t, rec, func(r *http.Request, body []byte) (int, string) {
		return http.StatusUnprocessableEntity, problemJSON("validation.failed", "project summary too short")
	})
	root := newTestWorkRoot(t, workRootOptions{container: true, centerURL: server.URL, localAPIURL: server.URL, servers: []*httptest.Server{server}})
	src, hash := writeSource(t, t.TempDir(), "doc.txt", "doc content")
	req := map[string]any{
		"schema_version": "1",
		"project":        map[string]any{"name": "cleanup", "summary": "cleanup", "tags": []any{"x"}},
		"files": []any{map[string]any{
			"path":            "doc.txt",
			"local_disk_path": src,
			"summary":         "doc",
			"content_hash":    hash,
			"classification":  "L1",
		}},
	}
	res := runAgent(t, "", "ingest", "--work-root", root.Root, "--request", writeRequestFile(t, t.TempDir(), req))
	if res.Code != 1 || !strings.Contains(res.Err, "validation.failed") || !strings.Contains(res.Err, "project summary too short") {
		t.Fatalf("business error not preserved: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	entries, err := os.ReadDir(filepath.Join(root.Root, ".ingest-tmp"))
	if err != nil {
		t.Fatalf("read .ingest-tmp: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("task dir not cleaned after connector error: %v", entries)
	}
}

func cloneMap(t *testing.T, in map[string]any) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(marshalJSON(t, in), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestIngestContainerRelativeHostPath(t *testing.T) {
	isolateEnv(t)
	work := t.TempDir()
	writeTestFile(t, filepath.Join(work, "src", "rel.txt"), []byte("relative host content"), 0o600)
	writeTestFile(t, filepath.Join(work, "src", "data.txt"), []byte("relative data content"), 0o600)

	var seenData, seenHost, copied string
	rec := &ingestRecorder{}
	server := newIngestServer(t, rec, func(r *http.Request, body []byte) (int, string) {
		var parsed map[string]any
		_ = json.Unmarshal(body, &parsed)
		for _, raw := range parsed["files"].([]any) {
			file := raw.(map[string]any)
			switch file["path"] {
			case "data.txt":
				seenData = file["local_disk_path"].(string)
			case "rel.txt":
				seenHost = file["local_disk_path"].(string)
			}
		}
		return http.StatusOK, `{"schema_version":"1","status":"created","project_id":"` + testProjectID + `","snapshot_hash":"` + strings.Repeat("a", 64) + `"}`
	})
	root := newTestWorkRoot(t, workRootOptions{container: true, centerURL: server.URL, localAPIURL: server.URL, servers: []*httptest.Server{server}})
	req := map[string]any{
		"schema_version": "1",
		"project":        map[string]any{"name": "rel", "summary": "relative host", "tags": []any{"rel"}},
		"files": []any{
			map[string]any{
				"path":            "data.txt",
				"local_disk_path": "/data/src/data.txt",
				"summary":         "data file",
				"content_hash":    sha256Hex([]byte("relative data content")),
				"classification":  "L2",
			},
			map[string]any{
				"path":            "rel.txt",
				"local_disk_path": "src/rel.txt",
				"summary":         "relative host file",
				"content_hash":    sha256Hex([]byte("relative host content")),
				"classification":  "L1",
			},
		},
	}
	// The /data-view fixture must exist under the work root on the host.
	writeTestFile(t, filepath.Join(root.Root, "src", "data.txt"), []byte("relative data content"), 0o600)
	reqPath := writeRequestFile(t, t.TempDir(), req)

	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(work); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWD) })

	res := runAgent(t, "", "--work-root", root.Root, "validate", "--request", reqPath)
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("validate relative host: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	res = runAgent(t, "", "ingest", "--work-root", root.Root, "--request", reqPath)
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("ingest relative host: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if seenData != "/data/src/data.txt" {
		t.Errorf("/data path changed: %q", seenData)
	}
	if !strings.HasPrefix(seenHost, "/data/.ingest-tmp/") {
		t.Errorf("relative host path not rewritten: %q", seenHost)
	}
	if _, err := os.Stat(filepath.Join(root.Root, filepath.FromSlash(strings.TrimPrefix(seenHost, "/data/")))); !os.IsNotExist(err) {
		t.Errorf("copied relative host file not cleaned: %v", err)
	}
	// .ingest-tmp contains no copied /data source; only the host copy existed
	// during the request (task dir count checked in the absolute-path test).
	_ = copied
}

package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const testTicket = "ticket-secret-0123456789abcdef0123456789abcdef"

// dlFixture 初始化 fake 中心（详情 + 取票）与 fake 连接器的默认下载场景；
// 测试可在运行前修改字段或覆盖 handler 来构造异常。
type dlFixture struct {
	e *testEnv

	content         []byte
	contentHash     string
	ticketHash      string // 默认 contentHash
	headerHash      string // "" → contentHash；"-" → 省略响应头
	fileNameHeader  string // "-" → 省略 Content-Disposition
	path            string
	connectorURL    string // 默认 e.connectorURL + /v1/files/content
	ticket          string
	detailMod       func(map[string]any)
	ticketMod       func(map[string]any)
	connectorStatus int // 0 → 200
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func newDLFixture(t *testing.T, content []byte) *dlFixture {
	t.Helper()
	e := newTestEnv(t)
	f := &dlFixture{
		e:              e,
		content:        content,
		contentHash:    sha256Hex(content),
		ticket:         testTicket,
		fileNameHeader: `attachment; filename*=UTF-8''annual-summary.pdf`,
		path:           "reports/2026/annual-summary.pdf",
	}
	f.ticketHash = f.contentHash
	f.connectorURL = e.connectorURL + "/v1/files/content"
	e.onCenter("/api/v1/projects/detail", func(w http.ResponseWriter, r *http.Request) {
		writeJSONResponse(w, r, http.StatusOK, f.detailDoc())
	})
	e.onCenter("/api/v1/files/fetch-ticket", func(w http.ResponseWriter, r *http.Request) {
		writeJSONResponse(w, r, http.StatusOK, f.ticketDoc())
	})
	e.onConnector(f.writeDefaultConnector)
	return f
}

func (f *dlFixture) detailDoc() map[string]any {
	doc := projectDetailFromExample(f.e.t)
	files := doc["files"].([]any)
	file := files[0].(map[string]any)
	file["content_hash"] = f.contentHash
	file["path"] = f.path
	doc["files"] = []any{file}
	if f.detailMod != nil {
		f.detailMod(doc)
	}
	return doc
}

func (f *dlFixture) ticketDoc() map[string]any {
	doc := map[string]any{
		"schema_version": "1",
		"ticket":         f.ticket,
		"connector_url":  f.connectorURL,
		"expires_at":     "2026-12-31T23:59:59Z",
		"file_id":        testFileID,
		"file_hash":      f.ticketHash,
	}
	if f.ticketMod != nil {
		f.ticketMod(doc)
	}
	return doc
}

func (f *dlFixture) writeDefaultConnector(w http.ResponseWriter, r *http.Request) {
	hash := f.headerHash
	if hash == "" {
		hash = f.contentHash
	}
	if hash != "-" {
		w.Header().Set("X-Feedstock-Content-Hash", hash)
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(f.content)))
	if f.fileNameHeader != "-" {
		w.Header().Set("Content-Disposition", f.fileNameHeader)
	}
	w.Header().Set("X-Request-Id", requestIDFor(r))
	status := f.connectorStatus
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if status == http.StatusOK {
		_, _ = w.Write(f.content)
	}
}

func (f *dlFixture) run(t *testing.T) (*toolCallOutcome, string, string) {
	t.Helper()
	return f.runArgs(t, map[string]any{"file_id": testFileID, "project_id": testProjID})
}

func (f *dlFixture) runArgs(t *testing.T, args map[string]any) (*toolCallOutcome, string, string) {
	t.Helper()
	return f.e.runTool("feedstock_download_file", args)
}

func (f *dlFixture) runRaw(t *testing.T, rawArgs string) (*toolCallOutcome, string, string) {
	t.Helper()
	return f.e.runToolRaw("feedstock_download_file", rawArgs)
}

// listDir 返回下载目录全部条目名（含隐藏文件）。
func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func assertDirEmpty(t *testing.T, dir string) {
	t.Helper()
	if names := listDir(t, dir); len(names) != 0 {
		t.Fatalf("download dir not empty: %v", names)
	}
}

func assertNoTempLeftovers(t *testing.T, dir string) {
	t.Helper()
	for _, name := range listDir(t, dir) {
		if strings.HasPrefix(name, downloadTempPrefix) {
			t.Fatalf("temporary file left behind: %s", name)
		}
	}
}

func assertNoSecrets(t *testing.T, raw, stderr string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if s == "" {
			continue
		}
		if strings.Contains(raw, s) {
			t.Fatalf("secret %q leaked to stdout", s)
		}
		if strings.Contains(stderr, s) {
			t.Fatalf("secret %q leaked to stderr", s)
		}
	}
}

func decodeJSONMap(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	return m
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func fixtureSavedPath(f *dlFixture, name string) string {
	return filepath.Join(f.e.downloadDir, name)
}

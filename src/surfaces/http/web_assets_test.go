package http

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/original-coding/feedstock/src/core/app"
)

// embeddedTestFS 构造一个最小嵌入资源树（index + 一个 JS 资源）。
func embeddedTestFS(indexBody, jsBody string) fstest.MapFS {
	return fstest.MapFS{
		"index.html":    {Data: []byte(indexBody)},
		"assets/app.js": {Data: []byte(jsBody)},
	}
}

func newWebTestServer(t *testing.T, webDistDir string, assets fstest.MapFS) *Server {
	t.Helper()
	cfg := app.DefaultConfig()
	cfg.WebDistDir = webDistDir
	s := &Server{
		cfg:           cfg,
		logger:        slog.New(slog.NewJSONHandler(io.Discard, nil)),
		embeddedWebFS: assets,
	}
	return s
}

func doSPARequest(s *Server, method, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	rec := httptest.NewRecorder()
	s.serveSPA(rec, req)
	return rec
}

// TestServeSPAEmbeddedAssets 覆盖 WEB_DIST_DIR 不存在时回退嵌入资源的行为。
func TestServeSPAEmbeddedAssets(t *testing.T) {
	s := newWebTestServer(t, filepath.Join(t.TempDir(), "missing"), embeddedTestFS(
		"<!doctype html><div id=root>embedded-index</div>",
		"console.log('embedded-js')",
	))

	root := doSPARequest(s, http.MethodGet, "/")
	if root.Code != http.StatusOK {
		t.Fatalf("GET / status=%d body=%s", root.Code, root.Body.String())
	}
	if !strings.Contains(root.Body.String(), "embedded-index") {
		t.Errorf("GET / body=%q", root.Body.String())
	}
	if ct := root.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("GET / Content-Type=%q", ct)
	}
	if cc := root.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("GET / Cache-Control=%q", cc)
	}

	js := doSPARequest(s, http.MethodGet, "/assets/app.js")
	if js.Code != http.StatusOK {
		t.Fatalf("GET /assets/app.js status=%d body=%s", js.Code, js.Body.String())
	}
	if !strings.Contains(js.Body.String(), "embedded-js") {
		t.Errorf("GET /assets/app.js body=%q", js.Body.String())
	}
	if ct := js.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("GET /assets/app.js Content-Type=%q", ct)
	}

	// SPA history fallback：非文件请求回退 index.html。
	spa := doSPARequest(s, http.MethodGet, "/discover/projects/123")
	if spa.Code != http.StatusOK || !strings.Contains(spa.Body.String(), "embedded-index") {
		t.Errorf("SPA fallback status=%d body=%q", spa.Code, spa.Body.String())
	}

	// 与磁盘模式一致：缺失资源回退 index.html，不改为 404。
	missingAsset := doSPARequest(s, http.MethodGet, "/assets/missing.js")
	if missingAsset.Code != http.StatusOK || !strings.Contains(missingAsset.Body.String(), "embedded-index") {
		t.Errorf("missing asset status=%d body=%q", missingAsset.Code, missingAsset.Body.String())
	}

	// HEAD 可用且不返回响应体。
	head := doSPARequest(s, http.MethodHead, "/")
	if head.Code != http.StatusOK {
		t.Fatalf("HEAD / status=%d", head.Code)
	}
	if head.Body.Len() != 0 {
		t.Errorf("HEAD / body should be empty, got %q", head.Body.String())
	}
	if ct := head.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("HEAD / Content-Type=%q", ct)
	}

	// 目录穿越不得泄露资源树外内容。
	trav := doSPARequest(s, http.MethodGet, "/..%2f..%2fetc%2fpasswd")
	if strings.Contains(trav.Body.String(), "root:") {
		t.Errorf("path traversal leaked content: %q", trav.Body.String())
	}
}

// TestServeSPAEmbeddedMissingIndex 确认嵌入资源缺少 index.html 时返回 404 problem。
func TestServeSPAEmbeddedMissingIndex(t *testing.T) {
	s := newWebTestServer(t, filepath.Join(t.TempDir(), "missing"), fstest.MapFS{
		"assets/app.js": {Data: []byte("console.log('only-js')")},
	})
	rec := doSPARequest(s, http.MethodGet, "/")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Errorf("Content-Type=%q", ct)
	}
	if !strings.Contains(rec.Body.String(), "resource.not_found") {
		t.Errorf("body=%q", rec.Body.String())
	}
}

// TestServeSPADiskPriorityOverEmbedded 确认 WEB_DIST_DIR 目录存在时优先磁盘，不与嵌入混用。
func TestServeSPADiskPriorityOverEmbedded(t *testing.T) {
	dist := t.TempDir()
	if err := os.WriteFile(filepath.Join(dist, "index.html"), []byte("disk-index"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := newWebTestServer(t, dist, embeddedTestFS("embedded-index", "embedded-js"))

	rec := doSPARequest(s, http.MethodGet, "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); !strings.Contains(got, "disk-index") || strings.Contains(got, "embedded-index") {
		t.Errorf("expected disk assets, body=%q", got)
	}
}

// TestServeSPADiskDirWithoutIndexDoesNotFallbackToEmbedded 确认磁盘目录存在但缺 index.html
// 时返回 404 problem，不回退嵌入资源（不混用两套资源）。
func TestServeSPADiskDirWithoutIndexDoesNotFallbackToEmbedded(t *testing.T) {
	s := newWebTestServer(t, t.TempDir(), embeddedTestFS("embedded-index", "embedded-js"))

	rec := doSPARequest(s, http.MethodGet, "/")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "resource.not_found") {
		t.Errorf("body=%q", rec.Body.String())
	}
}

// TestServeSPANoAssetsReturns404 确认既无磁盘目录也无嵌入资源时返回 404 problem。
func TestServeSPANoAssetsReturns404(t *testing.T) {
	cfg := app.DefaultConfig()
	cfg.WebDistDir = filepath.Join(t.TempDir(), "missing")
	s := &Server{cfg: cfg, logger: slog.New(slog.NewJSONHandler(io.Discard, nil))}

	rec := doSPARequest(s, http.MethodGet, "/")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "resource.not_found") {
		t.Errorf("body=%q", rec.Body.String())
	}
}

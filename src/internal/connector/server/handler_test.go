package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/original-coding/feedstock/src/internal/connector/center"
	"github.com/original-coding/feedstock/src/internal/connector/config"
	"github.com/original-coding/feedstock/src/internal/connector/fetch"
	"github.com/original-coding/feedstock/src/internal/connector/ingest"
	"github.com/original-coding/feedstock/src/internal/connector/storage"
)

const (
	testFileID    = "11111111-2222-4333-8444-555555555555"
	testProjectID = "66666666-7777-4888-8999-aaaaaaaaaaaa"
	testPAT       = "fspat_test_value_1234567890"
	testOrigin    = "https://web.example.test"
)

type fakeCenter struct {
	contentHash string
}

func (f *fakeCenter) Ingest(_ context.Context, manifest any, _, _ string) (*center.Response, error) {
	m, ok := manifest.(storage.Manifest)
	if !ok {
		return nil, io.ErrUnexpectedEOF
	}
	body, err := json.Marshal(map[string]any{
		"schema_version": "1", "status": "created", "project_id": testProjectID, "snapshot_hash": m.SnapshotHash,
	})
	if err != nil {
		return nil, err
	}
	return &center.Response{Status: 200, Body: body}, nil
}

func (f *fakeCenter) Redeem(_ context.Context, _ any, _ string) (*center.Response, error) {
	body, err := json.Marshal(map[string]any{
		"schema_version": "1", "user_id": testProjectID, "action": "fetch_raw",
		"file": map[string]any{
			"file_id": testFileID, "project_id": testProjectID, "project_name": "alpha",
			"path": "a.md", "content_hash": f.contentHash,
		},
	})
	if err != nil {
		return nil, err
	}
	return &center.Response{Status: 200, Body: body}, nil
}

func testConfig() *config.Config {
	return &config.Config{
		ConnectorID: testProjectID, Credential: "fsc_test", CenterURL: "https://center.example.test",
		ListenHost: "127.0.0.1", ListenPort: 9443, MCPListenPort: 9444,
		PublicFetchOrigin: "https://127.0.0.1:9443", ExternalIP: "127.0.0.1",
		LocalAPIURL: "https://127.0.0.1:9443", StorageDir: "/tmp/storage",
		AllowedOrigins: []string{testOrigin}, SoftwareVersion: "0.2.0", HeartbeatIntervalMS: 15000,
	}
}

func setupHandler(t *testing.T) (*Handler, *storage.Storage, string, string) {
	t.Helper()
	dir := t.TempDir()
	store := storage.New(filepath.Join(dir, "storage"))
	if _, err := store.Init(); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "a.md")
	content := []byte("hello <feedstock>\n")
	if err := os.WriteFile(source, content, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	contentHash := hex.EncodeToString(sum[:])
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	client := &fakeCenter{contentHash: contentHash}
	cfg := testConfig()
	handler := NewHandler(cfg,
		ingest.NewService(store, client, logger, ingest.Hooks{}),
		fetch.NewService(store, client, logger),
		logger)
	return handler, store, source, contentHash
}

func ingestRequestBody(t *testing.T, source, contentHash string) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"schema_version": "1",
		"project":        map[string]any{"name": "alpha", "summary": "Alpha project", "tags": []string{"a"}},
		"files": []map[string]any{{
			"path": "a.md", "local_disk_path": source, "summary": "A", "content_hash": contentHash,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestIngestThenFetch(t *testing.T) {
	handler, store, source, contentHash := setupHandler(t)
	ingestReq := httptest.NewRequest(http.MethodPost, "/v1/projects/ingest", bytes.NewReader(ingestRequestBody(t, source, contentHash)))
	ingestReq.RemoteAddr = "127.0.0.1:4567"
	ingestReq.Header.Set("X-Feedstock-Connector-Token", "fsc_test")
	ingestReq.Header.Set("Authorization", "Bearer "+testPAT)
	ingestReq.Header.Set("X-Request-Id", "client-request-1")
	ingestRec := httptest.NewRecorder()
	handler.ServeHTTP(ingestRec, ingestReq)
	if ingestRec.Code != http.StatusOK {
		t.Fatalf("ingest status = %d body=%s", ingestRec.Code, ingestRec.Body.String())
	}
	if ingestRec.Header().Get("X-Request-Id") != "client-request-1" {
		t.Fatalf("request id = %q", ingestRec.Header().Get("X-Request-Id"))
	}

	key := storage.ProjectKey("alpha")
	current, ok, err := store.ReadCurrent(key)
	if err != nil || !ok {
		t.Fatalf("current missing: %q %v %v", current, ok, err)
	}
	manifest, err := store.ReadManifest(key, current)
	if err != nil || manifest.Files[0].Path != "a.md" {
		t.Fatalf("manifest = %+v, %v", manifest, err)
	}

	fetchReq := httptest.NewRequest(http.MethodPost, "/v1/files/content?file_id="+testFileID, nil)
	fetchReq.Header.Set("Authorization", "Bearer ticket_123")
	fetchReq.Header.Set("Origin", testOrigin)
	fetchRec := httptest.NewRecorder()
	handler.ServeHTTP(fetchRec, fetchReq)
	if fetchRec.Code != http.StatusOK {
		t.Fatalf("fetch status = %d body=%s", fetchRec.Code, fetchRec.Body.String())
	}
	if fetchRec.Body.String() != "hello <feedstock>\n" {
		t.Fatalf("fetch body = %q", fetchRec.Body.String())
	}
	if fetchRec.Header().Get("X-Feedstock-Content-Hash") != contentHash {
		t.Fatalf("content hash header = %q", fetchRec.Header().Get("X-Feedstock-Content-Hash"))
	}
	if fetchRec.Header().Get("Access-Control-Allow-Origin") != testOrigin {
		t.Fatalf("CORS header = %q", fetchRec.Header().Get("Access-Control-Allow-Origin"))
	}
	if fetchRec.Header().Get("Accept-Ranges") != "none" {
		t.Fatalf("accept ranges = %q", fetchRec.Header().Get("Accept-Ranges"))
	}
}

func TestIngestSecurityAndFetchErrors(t *testing.T) {
	handler, _, source, contentHash := setupHandler(t)
	body := ingestRequestBody(t, source, contentHash)
	nonLoopback := httptest.NewRequest(http.MethodPost, "/v1/projects/ingest", bytes.NewReader(body))
	nonLoopback.RemoteAddr = "192.0.2.10:1234"
	nonLoopback.Header.Set("X-Feedstock-Connector-Token", "fsc_test")
	nonLoopback.Header.Set("Authorization", "Bearer "+testPAT)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, nonLoopback)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-loopback status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"code":"access.denied"`) {
		t.Fatalf("body = %s", rec.Body.String())
	}

	wrongCredential := httptest.NewRequest(http.MethodPost, "/v1/projects/ingest", bytes.NewReader(body))
	wrongCredential.RemoteAddr = "127.0.0.1:1234"
	wrongCredential.Header.Set("X-Feedstock-Connector-Token", "fsc_wrong")
	wrongCredential.Header.Set("Authorization", "Bearer "+testPAT)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, wrongCredential)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong credential status = %d", rec.Code)
	}

	noTicket := httptest.NewRequest(http.MethodPost, "/v1/files/content?file_id="+testFileID, nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, noTicket)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"code":"ticket.invalid"`) {
		t.Fatalf("missing ticket status=%d body=%s", rec.Code, rec.Body.String())
	}

	unknown := httptest.NewRequest(http.MethodGet, "/v1/unknown", nil)
	unknown.Header.Set("X-Request-Id", "bad id")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, unknown)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown path status = %d", rec.Code)
	}
	if !strings.HasPrefix(rec.Header().Get("X-Request-Id"), "req_") {
		t.Fatalf("invalid request id not replaced: %q", rec.Header().Get("X-Request-Id"))
	}
}

func TestPreflightAndCORSRejection(t *testing.T) {
	handler, _, _, _ := setupHandler(t)
	preflight := httptest.NewRequest(http.MethodOptions, "/v1/files/content", nil)
	preflight.Header.Set("Origin", testOrigin)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, preflight)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != testOrigin {
		t.Fatalf("preflight CORS = %q", rec.Header().Get("Access-Control-Allow-Origin"))
	}
	bad := httptest.NewRequest(http.MethodOptions, "/v1/files/content", nil)
	bad.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, bad)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("unexpected CORS for unknown origin")
	}
}

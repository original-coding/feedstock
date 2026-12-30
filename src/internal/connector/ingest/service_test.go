package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/internal/connector/center"
	"github.com/original-coding/feedstock/src/internal/connector/storage"
)

const testUUID = "11111111-2222-4333-8444-555555555555"

type fakeCenter struct {
	status int
	body   []byte
	err    error
	calls  int
	onCall func()
}

func (f *fakeCenter) Ingest(_ context.Context, manifest any, _, _ string) (*center.Response, error) {
	f.calls++
	if f.onCall != nil {
		f.onCall()
	}
	if f.err != nil {
		return nil, f.err
	}
	if f.body != nil {
		return &center.Response{Status: f.status, Body: f.body}, nil
	}
	m, ok := manifest.(storage.Manifest)
	if !ok {
		return nil, errors.New("unexpected manifest type")
	}
	body, err := json.Marshal(map[string]any{
		"schema_version": "1", "status": "created", "project_id": testUUID, "snapshot_hash": m.SnapshotHash,
	})
	if err != nil {
		return nil, err
	}
	return &center.Response{Status: 200, Body: body}, nil
}

func newService(t *testing.T) (*Service, *storage.Storage, string, *fakeCenter) {
	t.Helper()
	dir := t.TempDir()
	store := storage.New(dir)
	if _, err := store.Init(); err != nil {
		t.Fatal(err)
	}
	fake := &fakeCenter{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewService(store, fake, logger, Hooks{}), store, dir, fake
}

func writeSource(t *testing.T, dir, name, content string) (string, string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(content))
	return path, hex.EncodeToString(sum[:])
}

func requestBytes(t *testing.T, project string, files []map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"schema_version": "1",
		"project":        map[string]any{"name": project, "summary": "Project summary", "tags": []string{"test"}},
		"files":          files,
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestIngestSuccessAndClassificationInheritance(t *testing.T) {
	service, store, dir, _ := newService(t)
	path, hash := writeSource(t, dir, "a.md", "alpha")
	request := requestBytes(t, "alpha", []map[string]any{{
		"path": "a.md", "local_disk_path": path, "summary": "A", "content_hash": hash, "classification": "L1",
	}})
	result, err := service.Ingest(context.Background(), request, "fspat_test", "req_test")
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if result.Status != "created" || !store.VerifyBlob(hash) {
		t.Fatalf("unexpected result %+v or blob missing", result)
	}
	key := storage.ProjectKey("alpha")
	current, ok, readErr := store.ReadCurrent(key)
	if readErr != nil || !ok || current != result.SnapshotHash {
		t.Fatalf("current = %q, %v, %v", current, ok, readErr)
	}
	if _, ok, pendingErr := store.ReadPending(key); pendingErr != nil || ok {
		t.Fatalf("pending after success = %v, %v", ok, pendingErr)
	}
	manifest, manifestErr := store.ReadManifest(key, current)
	if manifestErr != nil || manifest.Files[0].Classification != "L1" {
		t.Fatalf("manifest = %+v, %v", manifest, manifestErr)
	}

	// A second snapshot omits classification; the committed L1 must be inherited.
	request2 := requestBytes(t, "alpha", []map[string]any{{
		"path": "a.md", "local_disk_path": path, "summary": "A", "content_hash": hash,
	}})
	result2, err := service.Ingest(context.Background(), request2, "fspat_test", "req_test2")
	if err != nil {
		t.Fatalf("second Ingest: %v", err)
	}
	manifest2, manifestErr := store.ReadManifest(key, result2.SnapshotHash)
	if manifestErr != nil || manifest2.Files[0].Classification != "L1" {
		t.Fatalf("inherited manifest = %+v, %v", manifest2, manifestErr)
	}
}

func TestIngestCenterRejectionLeavesCurrentUnchanged(t *testing.T) {
	service, store, dir, fake := newService(t)
	path, hash := writeSource(t, dir, "a.md", "alpha")
	request := requestBytes(t, "alpha", []map[string]any{{
		"path": "a.md", "local_disk_path": path, "summary": "A", "content_hash": hash,
	}})
	if _, err := service.Ingest(context.Background(), request, "fspat", "req1"); err != nil {
		t.Fatal(err)
	}
	key := storage.ProjectKey("alpha")
	before, _, _ := store.ReadCurrent(key)
	fake.status = 403
	fake.body = []byte(`{"code":"access.denied","status":403,"detail":"no"}`)
	_, err := service.Ingest(context.Background(), request, "fspat", "req2")
	if err == nil || err.Code != apperr.CodeAccessDenied {
		t.Fatalf("got %v, want access.denied", err)
	}
	after, _, _ := store.ReadCurrent(key)
	if before != after {
		t.Fatalf("current changed on rejection: %s -> %s", before, after)
	}
	if _, ok, _ := store.ReadPending(key); ok {
		t.Fatal("pending marker not removed after center rejection")
	}
}

func TestIngestSourceHashMismatch(t *testing.T) {
	service, _, dir, _ := newService(t)
	path, _ := writeSource(t, dir, "a.md", "alpha")
	request := requestBytes(t, "alpha", []map[string]any{{
		"path": "a.md", "local_disk_path": path, "summary": "A", "content_hash": strings.Repeat("b", 64),
	}})
	_, err := service.Ingest(context.Background(), request, "fspat", "req")
	if err == nil || err.Code != apperr.CodeIngestHashMismatch {
		t.Fatalf("got %v, want ingest.hash_mismatch", err)
	}
}

func TestIngestCrashWindowRecoversSubmittedPending(t *testing.T) {
	dir := t.TempDir()
	store := storage.New(dir)
	if _, err := store.Init(); err != nil {
		t.Fatal(err)
	}
	fake := &fakeCenter{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service := NewService(store, fake, logger, Hooks{BeforeCurrentSwitch: func(_, _ string) error {
		return fmt.Errorf("simulated crash")
	}})
	source, hash := writeSource(t, dir, "a.md", "alpha")
	request := requestBytes(t, "alpha", []map[string]any{{
		"path": "a.md", "local_disk_path": source, "summary": "A", "content_hash": hash,
	}})
	if _, err := service.Ingest(context.Background(), request, "fspat", "req"); err == nil {
		t.Fatal("expected simulated crash failure")
	}
	key := storage.ProjectKey("alpha")
	if _, ok, _ := store.ReadPending(key); !ok {
		t.Fatal("pending marker should remain after crash window")
	}
	if _, ok, _ := store.ReadCurrent(key); ok {
		t.Fatal("current should not switch before the hook succeeds")
	}
	recovered := storage.New(dir)
	report, err := recovered.Init()
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Recovered) != 1 || report.Recovered[0] != key {
		t.Fatalf("recovered = %v", report.Recovered)
	}
}

package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/original-coding/feedstock/src/core/canonical"
)

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func testManifest(hash, name string) Manifest {
	return Manifest{
		SchemaVersion:         ManifestSchemaVersion,
		SnapshotHashAlgorithm: canonical.Algorithm,
		SnapshotHash:          hash,
		Project:               canonical.Project{Name: name, Summary: "Alpha project", Tags: []string{"a"}},
		Files: []canonical.File{{
			Path: "a.md", ContentHash: digest("a"), Summary: "A", Classification: "L1",
		}},
	}
}

func newStorage(t *testing.T) (*Storage, string) {
	t.Helper()
	dir := t.TempDir()
	s := New(dir)
	if _, err := s.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	return s, dir
}

func TestInitCreatesLayoutAndCleansTmp(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "tmp", "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tmp", "deadbeef.tmp"), []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := New(dir)
	report, err := s.Init()
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"blobs/sha256", "manifests", "current", "pending", "tmp"} {
		info, err := os.Stat(filepath.Join(dir, sub))
		if err != nil || !info.IsDir() {
			t.Fatalf("missing layout dir %s", sub)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "tmp"))
	if len(entries) != 0 {
		t.Fatalf("tmp not cleaned: %v", entries)
	}
	if report.TmpEntriesRemoved != 2 {
		t.Fatalf("removed = %d, want 2", report.TmpEntriesRemoved)
	}
}

func TestEnsureBlobWritesReusesAndRepairs(t *testing.T) {
	s, dir := newStorage(t)
	src := filepath.Join(dir, "source.bin")
	content := []byte("hello feedstock\n")
	if err := os.WriteFile(src, content, 0o600); err != nil {
		t.Fatal(err)
	}
	hash := digest(string(content))
	reused, n, err := s.EnsureBlobFromSource(src, hash)
	if err != nil {
		t.Fatal(err)
	}
	if reused || n != int64(len(content)) {
		t.Fatalf("first ensure = reused %v bytes %d", reused, n)
	}
	reused, _, err = s.EnsureBlobFromSource(src, hash)
	if err != nil || !reused {
		t.Fatalf("second ensure = reused %v err %v", reused, err)
	}
	if err := os.WriteFile(s.BlobPath(hash), []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s.VerifyBlob(hash) {
		t.Fatal("tampered blob verified")
	}
	reused, _, err = s.EnsureBlobFromSource(src, hash)
	if err != nil || reused {
		t.Fatalf("repair = reused %v err %v", reused, err)
	}
	if !s.VerifyBlob(hash) {
		t.Fatal("repaired blob not valid")
	}
}

func TestEnsureBlobRejectsMismatchAndMissingSource(t *testing.T) {
	s, dir := newStorage(t)
	src := filepath.Join(dir, "source.bin")
	if err := os.WriteFile(src, []byte("actual"), 0o600); err != nil {
		t.Fatal(err)
	}
	requested := digest("different")
	if _, _, err := s.EnsureBlobFromSource(src, requested); err != ErrBlobHashMismatch {
		t.Fatalf("got %v, want hash mismatch", err)
	}
	if _, _, err := s.EnsureBlobFromSource(filepath.Join(dir, "missing"), requested); err != ErrSourceRead {
		t.Fatalf("got %v, want source read", err)
	}
	entries, _ := os.ReadDir(s.tmpDir)
	if len(entries) != 0 {
		t.Fatalf("temp files left behind: %v", entries)
	}
}

func TestManifestIsImmutableAndCurrentPendingAtomic(t *testing.T) {
	s, _ := newStorage(t)
	if err := s.WriteManifest(testManifest("a"+digest("a")[1:], "alpha")); err != nil {
		t.Fatal(err)
	}
	// Manifest paths use the actual project key; read back the normalized hash.
	key := ProjectKey("alpha")
	hash := s.ReadManifestHashForTest(t, key)
	first, err := os.ReadFile(s.ManifestPath(key, hash))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.WriteManifest(testManifest(hash, "alpha")); err != nil {
		t.Fatal(err)
	}
	second, _ := os.ReadFile(s.ManifestPath(key, hash))
	if string(first) != string(second) {
		t.Fatal("manifest was overwritten")
	}
	if _, err := s.ReadManifest(key, hash); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := s.ReadCurrent(key); err != nil || ok || got != "" {
		t.Fatalf("current before write = %q, %v, %v", got, ok, err)
	}
	if err := s.WriteCurrent(key, hash); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := s.ReadCurrent(key); err != nil || !ok || got != hash {
		t.Fatalf("current = %q, %v, %v", got, ok, err)
	}
	if err := s.WritePending(key, hash, PendingPrepared); err != nil {
		t.Fatal(err)
	}
	if pending, ok, err := s.ReadPending(key); err != nil || !ok || pending.Phase != PendingPrepared {
		t.Fatalf("pending = %+v, %v, %v", pending, ok, err)
	}
	if err := s.WritePending(key, hash, PendingSubmitted); err != nil {
		t.Fatal(err)
	}
	if pending, ok, _ := s.ReadPending(key); !ok || pending.Phase != PendingSubmitted {
		t.Fatalf("pending phase = %+v", pending)
	}
	if err := s.RemovePending(key); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ReadPending(key); err != nil || ok {
		t.Fatalf("pending after remove = %v, %v", ok, err)
	}
}

// ReadManifestHashForTest is a test helper that finds the single stored manifest hash.
func (s *Storage) ReadManifestHashForTest(t *testing.T, key string) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(s.manifestsDir, key))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			return trimJSON(entry.Name())
		}
	}
	t.Fatal("no manifest found")
	return ""
}

func trimJSON(name string) string { return name[:len(name)-len(".json")] }

func TestRecovery(t *testing.T) {
	dir := t.TempDir()
	key := ProjectKey("alpha")
	oldHash := digest("old")
	newHash := digest("new")
	s1 := New(dir)
	if _, err := s1.Init(); err != nil {
		t.Fatal(err)
	}
	if err := s1.WriteManifest(testManifest(oldHash, "alpha")); err != nil {
		t.Fatal(err)
	}
	if err := s1.WriteCurrent(key, oldHash); err != nil {
		t.Fatal(err)
	}
	if err := s1.WriteManifest(testManifest(newHash, "alpha")); err != nil {
		t.Fatal(err)
	}
	if err := s1.WritePending(key, newHash, PendingSubmitted); err != nil {
		t.Fatal(err)
	}

	s2 := New(dir)
	report, err := s2.Init()
	if err != nil {
		t.Fatal(err)
	}
	if got, ok, err := s2.ReadCurrent(key); err != nil || !ok || got != newHash {
		t.Fatalf("current after recovery = %q, %v, %v", got, ok, err)
	}
	if _, ok, _ := s2.ReadPending(key); ok {
		t.Fatal("pending not removed")
	}
	if len(report.Recovered) != 1 || report.Recovered[0] != key {
		t.Fatalf("recovered = %v", report.Recovered)
	}
}

func TestRecoveryDiscardsPreparedAndMissingManifest(t *testing.T) {
	dir := t.TempDir()
	key := ProjectKey("alpha")
	s1 := New(dir)
	if _, err := s1.Init(); err != nil {
		t.Fatal(err)
	}
	if err := s1.WritePending(key, digest("new"), PendingPrepared); err != nil {
		t.Fatal(err)
	}
	s2 := New(dir)
	report, err := s2.Init()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s2.ReadPending(key); ok {
		t.Fatal("prepared pending not discarded")
	}
	if len(report.Discarded) != 1 || report.Discarded[0] != key {
		t.Fatalf("discarded = %v", report.Discarded)
	}
	sort.Strings(report.Discarded)
}

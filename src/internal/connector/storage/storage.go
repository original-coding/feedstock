// Package storage implements the connector's local content-addressed store:
// blobs/sha256/<hash>, manifests/<projectKey>/<snapshot>.json, current/<projectKey>.json,
// pending/<projectKey>.json and tmp/.
package storage

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/original-coding/feedstock/src/core/canonical"
)

const (
	ManifestSchemaVersion = "1"
	PendingPrepared       = "prepared"
	PendingSubmitted      = "submitted"
)

var sha256Hex = regexp.MustCompile(`^[a-f0-9]{64}$`)

// ErrSourceRead indicates that a local source file is missing or unreadable.
var ErrSourceRead = errors.New("local source file is missing or unreadable")

// ErrBlobHashMismatch indicates that local source bytes do not match the declared hash.
var ErrBlobHashMismatch = errors.New("content hash does not match the local source file")

// Error is a storage invariant failure. It never contains raw file content.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

// Manifest is the immutable snapshot manifest stored locally and sent to the center.
type Manifest struct {
	SchemaVersion         string            `json:"schema_version"`
	SnapshotHashAlgorithm string            `json:"snapshot_hash_algorithm"`
	SnapshotHash          string            `json:"snapshot_hash"`
	Project               canonical.Project `json:"project"`
	Files                 []canonical.File  `json:"files"`
}

// Pending is the recoverable write-ahead state for one project.
type Pending struct {
	SnapshotHash string `json:"snapshot_hash"`
	Phase        string `json:"phase"`
}

// RecoveryReport describes startup recovery work.
type RecoveryReport struct {
	TmpEntriesRemoved int
	Recovered         []string
	Discarded         []string
}

// Storage owns the local storage directory.
type Storage struct {
	root         string
	blobsDir     string
	manifestsDir string
	currentDir   string
	pendingDir   string
	tmpDir       string
}

// New returns a storage handle rooted at root. It does not create directories.
func New(root string) *Storage {
	return &Storage{
		root:         root,
		blobsDir:     filepath.Join(root, "blobs", "sha256"),
		manifestsDir: filepath.Join(root, "manifests"),
		currentDir:   filepath.Join(root, "current"),
		pendingDir:   filepath.Join(root, "pending"),
		tmpDir:       filepath.Join(root, "tmp"),
	}
}

// Root returns the configured storage root.
func (s *Storage) Root() string { return s.root }

// Init creates the layout, removes tmp entries and reconciles pending markers.
func (s *Storage) Init() (RecoveryReport, error) {
	for _, dir := range []string{s.blobsDir, s.manifestsDir, s.currentDir, s.pendingDir, s.tmpDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return RecoveryReport{}, err
		}
	}
	return s.recover()
}

// ProjectKey returns sha256(project name) as lower-case hex.
func ProjectKey(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])
}

func (s *Storage) BlobPath(hash string) string {
	return filepath.Join(s.blobsDir, hash)
}

func (s *Storage) ManifestPath(key, snapshotHash string) string {
	return filepath.Join(s.manifestsDir, key, snapshotHash+".json")
}

func (s *Storage) currentPath(key string) string {
	return filepath.Join(s.currentDir, key+".json")
}

func (s *Storage) pendingPath(key string) string {
	return filepath.Join(s.pendingDir, key+".json")
}

// HashFile streams a file and returns its lower-case SHA-256 hex digest.
func HashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// VerifyBlob returns true only when the blob exists and its bytes hash to its name.
func (s *Storage) VerifyBlob(hash string) bool {
	if !sha256Hex.MatchString(hash) {
		return false
	}
	info, err := os.Stat(s.BlobPath(hash))
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	actual, err := HashFile(s.BlobPath(hash))
	return err == nil && actual == hash
}

// EnsureBlobFromSource validates the local source and atomically installs its bytes
// as a content-addressed blob. A valid existing blob is reused.
func (s *Storage) EnsureBlobFromSource(localPath, expectedHash string) (bool, int64, error) {
	if !sha256Hex.MatchString(expectedHash) {
		return false, 0, ErrBlobHashMismatch
	}
	actual, err := HashFile(localPath)
	if err != nil {
		return false, 0, ErrSourceRead
	}
	if actual != expectedHash {
		return false, 0, ErrBlobHashMismatch
	}
	info, err := os.Stat(localPath)
	if err != nil || !info.Mode().IsRegular() {
		return false, 0, ErrSourceRead
	}
	if s.VerifyBlob(expectedHash) {
		return true, info.Size(), nil
	}
	tmp := filepath.Join(s.tmpDir, fmt.Sprintf("%s.%d.%s.tmp", expectedHash, time.Now().UnixNano(), randomHex(4)))
	if err := copyFile(localPath, tmp); err != nil {
		return false, 0, ErrSourceRead
	}
	defer os.Remove(tmp)
	copiedHash, err := HashFile(tmp)
	if err != nil || copiedHash != expectedHash {
		return false, 0, ErrBlobHashMismatch
	}
	file, err := os.OpenFile(tmp, os.O_RDWR, 0)
	if err == nil {
		err = file.Sync()
		_ = file.Close()
	}
	if err != nil {
		return false, 0, err
	}
	target := s.BlobPath(expectedHash)
	if err := os.Rename(tmp, target); err != nil {
		if s.VerifyBlob(expectedHash) {
			return true, info.Size(), nil
		}
		return false, 0, err
	}
	_ = syncDir(s.blobsDir)
	return false, info.Size(), nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	syncErr := out.Sync()
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "00000000"
	}
	return hex.EncodeToString(buf)
}

func syncDir(dir string) error {
	file, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}

func tempName(target, tmpDir string) string {
	return filepath.Join(tmpDir, fmt.Sprintf("%s.%d.%s.tmp", filepath.Base(target), time.Now().UnixNano(), randomHex(4)))
}

// writeFileAtomic writes data to a temp file, fsyncs it, renames it over target and
// fsyncs the target directory. On failure the previous target is untouched.
func writeFileAtomic(target string, data []byte, tmpDir string) error {
	tmp := tempName(target, tmpDir)
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	closeErr := file.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		_ = os.Remove(tmp)
		if writeErr != nil {
			return writeErr
		}
		if syncErr != nil {
			return syncErr
		}
		return closeErr
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return syncDir(filepath.Dir(target))
}

// WriteManifest stores an immutable manifest. An existing file is left untouched.
func (s *Storage) WriteManifest(manifest Manifest) error {
	key := ProjectKey(manifest.Project.Name)
	target := s.ManifestPath(key, manifest.SnapshotHash)
	if _, err := os.Stat(target); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(target, append(data, '\n'), s.tmpDir)
}

// ReadManifest reads and validates one manifest.
func (s *Storage) ReadManifest(key, snapshotHash string) (*Manifest, error) {
	raw, err := os.ReadFile(s.ManifestPath(key, snapshotHash))
	if err != nil {
		return nil, &Error{Code: "manifest_missing", Message: "manifest is missing"}
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	var manifest Manifest
	if err := decoder.Decode(&manifest); err != nil {
		return nil, &Error{Code: "corrupt_manifest", Message: "manifest is not valid JSON"}
	}
	if err := validateManifest(&manifest, key, snapshotHash); err != nil {
		return nil, err
	}
	return &manifest, nil
}

func validateManifest(manifest *Manifest, key, snapshotHash string) error {
	if manifest.SchemaVersion != ManifestSchemaVersion {
		return &Error{Code: "corrupt_manifest", Message: "manifest schema_version is invalid"}
	}
	if manifest.SnapshotHashAlgorithm != canonical.Algorithm {
		return &Error{Code: "corrupt_manifest", Message: "manifest hash algorithm is invalid"}
	}
	if !sha256Hex.MatchString(manifest.SnapshotHash) || manifest.SnapshotHash != snapshotHash {
		return &Error{Code: "corrupt_manifest", Message: "manifest snapshot hash does not match its path"}
	}
	if manifest.Project.Name == "" || manifest.Project.Summary == "" || ProjectKey(manifest.Project.Name) != key {
		return &Error{Code: "corrupt_manifest", Message: "manifest project is invalid"}
	}
	if len(manifest.Files) == 0 {
		return &Error{Code: "corrupt_manifest", Message: "manifest files are invalid"}
	}
	for _, file := range manifest.Files {
		if file.Path == "" || !sha256Hex.MatchString(file.ContentHash) || file.Summary == "" ||
			(file.Classification != "L1" && file.Classification != "L2") {
			return &Error{Code: "corrupt_manifest", Message: "manifest file entry is invalid"}
		}
	}
	return nil
}

// ListManifests returns all valid manifests for one project, sorted by hash.
func (s *Storage) ListManifests(key string) ([]Manifest, error) {
	entries, err := os.ReadDir(filepath.Join(s.manifestsDir, key))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var hashes []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		hash := strings.TrimSuffix(entry.Name(), ".json")
		if sha256Hex.MatchString(hash) {
			hashes = append(hashes, hash)
		}
	}
	sort.Strings(hashes)
	out := make([]Manifest, 0, len(hashes))
	for _, hash := range hashes {
		manifest, err := s.ReadManifest(key, hash)
		if err != nil {
			return nil, err
		}
		out = append(out, *manifest)
	}
	return out, nil
}

// ReadCurrent returns the current snapshot hash, or ("", false) when absent.
func (s *Storage) ReadCurrent(key string) (string, bool, error) {
	raw, err := os.ReadFile(s.currentPath(key))
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, &Error{Code: "current_unreadable", Message: "current pointer is unreadable"}
	}
	var value struct {
		SnapshotHash string `json:"snapshot_hash"`
	}
	if err := json.Unmarshal(raw, &value); err != nil || !sha256Hex.MatchString(value.SnapshotHash) {
		return "", false, &Error{Code: "corrupt_current", Message: "current pointer is invalid"}
	}
	return value.SnapshotHash, true, nil
}

// WriteCurrent atomically switches the current snapshot pointer.
func (s *Storage) WriteCurrent(key, snapshotHash string) error {
	data, err := json.Marshal(struct {
		SnapshotHash string `json:"snapshot_hash"`
	}{SnapshotHash: snapshotHash})
	if err != nil {
		return err
	}
	return writeFileAtomic(s.currentPath(key), append(data, '\n'), s.tmpDir)
}

// ReadPending returns the pending state, or (nil, false) when absent.
func (s *Storage) ReadPending(key string) (*Pending, bool, error) {
	raw, err := os.ReadFile(s.pendingPath(key))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, &Error{Code: "pending_unreadable", Message: "pending state is unreadable"}
	}
	var pending Pending
	if err := json.Unmarshal(raw, &pending); err != nil ||
		!sha256Hex.MatchString(pending.SnapshotHash) ||
		(pending.Phase != PendingPrepared && pending.Phase != PendingSubmitted) {
		return nil, false, &Error{Code: "corrupt_pending", Message: "pending state is invalid"}
	}
	return &pending, true, nil
}

// WritePending atomically stores a pending marker.
func (s *Storage) WritePending(key, snapshotHash, phase string) error {
	data, err := json.Marshal(Pending{SnapshotHash: snapshotHash, Phase: phase})
	if err != nil {
		return err
	}
	return writeFileAtomic(s.pendingPath(key), append(data, '\n'), s.tmpDir)
}

// RemovePending removes a pending marker; absence is not an error.
func (s *Storage) RemovePending(key string) error {
	err := os.Remove(s.pendingPath(key))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = syncDir(s.pendingDir)
	return nil
}

func (s *Storage) recover() (RecoveryReport, error) {
	report := RecoveryReport{}
	entries, _ := os.ReadDir(s.tmpDir)
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(s.tmpDir, entry.Name())); err == nil {
			report.TmpEntriesRemoved++
		}
	}
	pendingEntries, _ := os.ReadDir(s.pendingDir)
	names := make([]string, 0, len(pendingEntries))
	for _, entry := range pendingEntries {
		if !entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		key := strings.TrimSuffix(name, ".json")
		if !sha256Hex.MatchString(key) {
			continue
		}
		outcome, err := s.RecoverProjectPending(key)
		if err != nil {
			continue
		}
		switch outcome {
		case "recovered":
			report.Recovered = append(report.Recovered, key)
		case "discarded":
			report.Discarded = append(report.Discarded, key)
		}
	}
	return report, nil
}

// RecoverProjectPending reconciles one project's pending marker.
func (s *Storage) RecoverProjectPending(key string) (string, error) {
	pending, found, err := s.ReadPending(key)
	if err != nil {
		_ = s.RemovePending(key)
		return "discarded", nil
	}
	if !found {
		return "none", nil
	}
	if pending.Phase == PendingSubmitted {
		if _, err := s.ReadManifest(key, pending.SnapshotHash); err == nil {
			if err := s.WriteCurrent(key, pending.SnapshotHash); err != nil {
				return "", err
			}
			_ = s.RemovePending(key)
			return "recovered", nil
		}
		_ = s.RemovePending(key)
		return "discarded", nil
	}
	_ = s.RemovePending(key)
	return "discarded", nil
}

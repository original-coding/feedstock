package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/canonical"
	"github.com/original-coding/feedstock/src/internal/connector/center"
	"github.com/original-coding/feedstock/src/internal/connector/problem"
	"github.com/original-coding/feedstock/src/internal/connector/storage"
)

// IngestClient is the center call used by the ingest pipeline.
type IngestClient interface {
	Ingest(ctx context.Context, manifest any, pat, requestID string) (*center.Response, error)
}

// Hooks allows tests to inject failures at crash-window points.
type Hooks struct {
	BeforeCurrentSwitch func(projectKey, snapshotHash string) error
}

// Service owns one local ingest pipeline.
type Service struct {
	storage *storage.Storage
	center  IngestClient
	logger  *slog.Logger
	hooks   Hooks

	mu    sync.Mutex
	locks map[string]bool
}

// NewService builds an ingest service.
func NewService(store *storage.Storage, client IngestClient, logger *slog.Logger, hooks Hooks) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{storage: store, center: client, logger: logger, hooks: hooks, locks: map[string]bool{}}
}

var classificationRank = map[string]int{"L1": 1, "L2": 2}

// Ingest validates one local request, stores blobs and manifests, submits it to the
// center and atomically switches the current pointer after center acknowledgement.
func (s *Service) Ingest(ctx context.Context, raw []byte, pat, requestID string) (*Result, *apperr.Error) {
	req, requestErr := ParseRequest(raw)
	if requestErr != nil {
		return nil, requestErr
	}
	key := storage.ProjectKey(req.Project.Name)
	s.mu.Lock()
	if s.locks[key] {
		s.mu.Unlock()
		return nil, &apperr.Error{
			Code: apperr.CodeConnectorConflict, Status: 409,
			Detail: "Another ingest for this project is already in progress; retry later.",
		}
	}
	s.locks[key] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.locks, key)
		s.mu.Unlock()
	}()
	return s.runLocked(ctx, key, req, pat, requestID)
}

func (s *Service) runLocked(ctx context.Context, key string, req *Request, pat, requestID string) (*Result, *apperr.Error) {
	if outcome, err := s.storage.RecoverProjectPending(key); err != nil {
		return nil, unavailable("unable to recover pending snapshot")
	} else if outcome != "none" {
		s.logger.Info("reconciled pending snapshot", "request_id", requestID, "outcome", outcome, "project_key", key)
	}

	currentHash, hasCurrent, err := s.storage.ReadCurrent(key)
	if err != nil {
		return nil, unavailable("unable to read current snapshot pointer")
	}
	var currentManifest *storage.Manifest
	if hasCurrent {
		manifest, err := s.storage.ReadManifest(key, currentHash)
		if err != nil {
			return nil, unavailable("unable to read current snapshot manifest")
		}
		currentManifest = manifest
	}
	history, err := s.storage.ListManifests(key)
	if err != nil {
		return nil, unavailable("unable to read snapshot history")
	}

	recorded := map[string]string{}
	projectMax := ""
	if currentManifest != nil {
		for _, file := range currentManifest.Files {
			recorded[file.Path] = file.Classification
		}
	}
	for _, manifest := range history {
		for _, file := range manifest.Files {
			if _, exists := recorded[file.Path]; !exists {
				recorded[file.Path] = file.Classification
			}
			if projectMax == "" || classificationRank[file.Classification] > classificationRank[projectMax] {
				projectMax = file.Classification
			}
		}
	}

	var changeIssues []apperr.FieldError
	for i, file := range req.Files {
		recordedClass, exists := recorded[file.Path]
		if exists && file.Classification != nil && *file.Classification != recordedClass {
			changeIssues = append(changeIssues, apperr.FieldError{
				Field:   fmt.Sprintf("files[%d].classification", i),
				Message: fmt.Sprintf("existing files cannot change classification (recorded %s, requested %s)", recordedClass, *file.Classification),
			})
		}
	}
	if len(changeIssues) > 0 {
		return nil, &apperr.Error{
			Code: apperr.CodeIngestClassificationChange, Status: 422,
			Detail: "Existing files cannot change classification; the snapshot was not changed.", Fields: changeIssues,
		}
	}

	resolved := make([]File, 0, len(req.Files))
	var maxIssues []apperr.FieldError
	for i, file := range req.Files {
		recordedClass, exists := recorded[file.Path]
		var classification string
		if exists {
			classification = recordedClass
			if file.Classification != nil {
				classification = *file.Classification
			}
		} else {
			classification = "L2"
			if file.Classification != nil {
				classification = *file.Classification
			}
			if projectMax != "" && classificationRank[classification] > classificationRank[projectMax] {
				maxIssues = append(maxIssues, apperr.FieldError{
					Field:   fmt.Sprintf("files[%d].classification", i),
					Message: fmt.Sprintf("new file classification %s exceeds the project maximum %s", classification, projectMax),
				})
			}
		}
		copyFile := file
		copyFile.Classification = &classification
		resolved = append(resolved, copyFile)
	}
	if len(maxIssues) > 0 {
		return nil, &apperr.Error{
			Code: apperr.CodeIngestUnsupportedClass, Status: 422,
			Detail: "New files cannot exceed the project maximum classification; the snapshot was not changed.", Fields: maxIssues,
		}
	}

	var readIssues, mismatchIssues []apperr.FieldError
	for i, file := range resolved {
		actual, err := storage.HashFile(file.LocalDiskPath)
		if err != nil {
			readIssues = append(readIssues, apperr.FieldError{
				Field: fmt.Sprintf("files[%d].local_disk_path", i), Message: "local file is missing or unreadable",
			})
			continue
		}
		if actual != file.ContentHash {
			mismatchIssues = append(mismatchIssues, apperr.FieldError{
				Field: fmt.Sprintf("files[%d].content_hash", i), Message: "does not match the content of local_disk_path",
			})
		}
	}
	if len(readIssues) > 0 {
		return nil, apperr.Validation(readIssues...)
	}
	if len(mismatchIssues) > 0 {
		return nil, &apperr.Error{
			Code: apperr.CodeIngestHashMismatch, Status: 422,
			Detail: "The local file content does not match the declared content hash; the snapshot was not changed.", Fields: mismatchIssues,
		}
	}

	for i, file := range resolved {
		if _, _, err := s.storage.EnsureBlobFromSource(file.LocalDiskPath, file.ContentHash); err != nil {
			if errors.Is(err, storage.ErrSourceRead) {
				return nil, apperr.Validation(apperr.FieldError{Field: fmt.Sprintf("files[%d].local_disk_path", i), Message: "local file is missing or unreadable"})
			}
			if errors.Is(err, storage.ErrBlobHashMismatch) {
				return nil, &apperr.Error{Code: apperr.CodeIngestHashMismatch, Status: 422,
					Fields: []apperr.FieldError{{Field: fmt.Sprintf("files[%d].content_hash", i), Message: "does not match the content of local_disk_path"}}}
			}
			return nil, unavailable("unable to store local content")
		}
	}

	projectFiles := make([]canonical.File, 0, len(resolved))
	for _, file := range resolved {
		projectFiles = append(projectFiles, canonical.File{
			Path: file.Path, ContentHash: file.ContentHash, Summary: file.Summary, Classification: *file.Classification,
		})
	}
	snapshot, canonErr := canonical.Canonicalize(canonical.Project{
		Name: req.Project.Name, Summary: req.Project.Summary, Tags: req.Project.Tags,
	}, projectFiles)
	if canonErr != nil {
		return nil, apperr.Validation(apperr.FieldError{Field: "body", Message: canonErr.Error()})
	}
	_, snapshotHash, hashErr := canonical.CanonicalSnapshotHash(snapshot.Project, snapshot.Files)
	if hashErr != nil {
		return nil, apperr.Validation(apperr.FieldError{Field: "body", Message: hashErr.Error()})
	}
	manifest := storage.Manifest{
		SchemaVersion: storage.ManifestSchemaVersion, SnapshotHashAlgorithm: canonical.Algorithm,
		SnapshotHash: snapshotHash, Project: snapshot.Project, Files: snapshot.Files,
	}

	if err := s.storage.WritePending(key, snapshotHash, storage.PendingPrepared); err != nil {
		return nil, unavailable("unable to prepare local state")
	}
	resp, callErr := s.center.Ingest(ctx, manifest, pat, requestID)
	if callErr != nil {
		_ = s.storage.RemovePending(key)
		return nil, unavailable("center request failed")
	}
	if resp.Status < 200 || resp.Status > 299 {
		_ = s.storage.RemovePending(key)
		return nil, problem.FromCenter(resp.Status, resp.Body, "ingest")
	}
	result, resultErr := ParseResult(resp.Body)
	if resultErr != nil {
		_ = s.storage.RemovePending(key)
		return nil, resultErr
	}
	if result.SnapshotHash != snapshotHash {
		_ = s.storage.RemovePending(key)
		return nil, unavailable("center returned an inconsistent snapshot hash")
	}
	if err := s.storage.WritePending(key, snapshotHash, storage.PendingSubmitted); err != nil {
		return nil, unavailable("unable to record submitted state")
	}
	if err := s.storage.WriteManifest(manifest); err != nil {
		return nil, unavailable("unable to write snapshot manifest")
	}
	if s.hooks.BeforeCurrentSwitch != nil {
		if err := s.hooks.BeforeCurrentSwitch(key, snapshotHash); err != nil {
			return nil, unavailable("current pointer switch interrupted")
		}
	}
	if err := s.storage.WriteCurrent(key, snapshotHash); err != nil {
		return nil, unavailable("unable to switch current snapshot")
	}
	if err := s.storage.RemovePending(key); err != nil {
		return nil, unavailable("unable to remove pending state")
	}
	return result, nil
}

func unavailable(detail string) *apperr.Error {
	e := apperr.FromCode(apperr.CodeServiceUnavailable)
	e.Detail = detail
	return e
}

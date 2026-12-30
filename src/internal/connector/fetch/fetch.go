// Package fetch redeems a one-time ticket and resolves a verified local blob for streaming.
package fetch

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/canonical"
	"github.com/original-coding/feedstock/src/internal/connector/center"
	"github.com/original-coding/feedstock/src/internal/connector/ingest"
	"github.com/original-coding/feedstock/src/internal/connector/problem"
	"github.com/original-coding/feedstock/src/internal/connector/storage"
)

// RedeemClient is the center call used by fetch.
type RedeemClient interface {
	Redeem(ctx context.Context, request any, requestID string) (*center.Response, error)
}

// Service resolves ticket requests into verified local blobs.
type Service struct {
	storage *storage.Storage
	center  RedeemClient
	logger  *slog.Logger
}

// NewService builds a fetch service.
func NewService(store *storage.Storage, client RedeemClient, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{storage: store, center: client, logger: logger}
}

// Plan is a verified local file ready to stream.
type Plan struct {
	ProjectKey  string
	Path        string
	ContentHash string
	BlobPath    string
	Size        int64
	Filename    string
}

// Prepare redeems the ticket and resolves the exact current local file version.
func (s *Service) Prepare(ctx context.Context, ticket, fileID, requestID string) (*Plan, *apperr.Error) {
	resp, err := s.center.Redeem(ctx, map[string]any{
		"schema_version": "1", "ticket": ticket, "file_id": fileID,
	}, requestID)
	if err != nil {
		s.logger.Warn("center ticket redemption failed", "request_id", requestID, "error_code", unavailableCode(err))
		return nil, unavailable("The center is unavailable; the file was not served.")
	}
	if resp.Status < 200 || resp.Status > 299 {
		return nil, problem.FromCenter(resp.Status, resp.Body, "redeem")
	}
	redemption, validateErr := parseRedemption(resp.Body)
	if validateErr != nil {
		return nil, validateErr
	}
	if redemption.FileID != fileID {
		return nil, unavailable("The center redemption response does not match the requested file.")
	}

	key := storage.ProjectKey(redemption.ProjectName)
	current, exists, err := s.storage.ReadCurrent(key)
	if err != nil || !exists {
		return nil, unavailable("The requested file is not available from this connector.")
	}
	manifest, err := s.storage.ReadManifest(key, current)
	if err != nil || manifest.SnapshotHash != current || manifest.Project.Name != redemption.ProjectName {
		return nil, unavailable("The requested file is not available from this connector.")
	}
	var entry *canonical.File
	for i := range manifest.Files {
		if manifest.Files[i].Path == redemption.Path {
			entry = &manifest.Files[i]
			break
		}
	}
	if entry == nil || entry.ContentHash != redemption.ContentHash {
		return nil, unavailable("The requested file version is not available from this connector.")
	}
	if !s.storage.VerifyBlob(entry.ContentHash) {
		s.logger.Warn("local blob missing or failed hash verification", "request_id", requestID, "project_key", key, "content_hash", entry.ContentHash)
		return nil, unavailable("The local file content is missing or failed verification; the file was not served.")
	}
	blobPath := s.storage.BlobPath(entry.ContentHash)
	info, err := os.Stat(blobPath)
	if err != nil || !info.Mode().IsRegular() {
		return nil, unavailable("The local file content is missing or failed verification; the file was not served.")
	}
	filename := entry.Path
	if slash := strings.LastIndex(entry.Path, "/"); slash >= 0 {
		filename = entry.Path[slash+1:]
	}
	return &Plan{
		ProjectKey: key, Path: entry.Path, ContentHash: entry.ContentHash,
		BlobPath: blobPath, Size: info.Size(), Filename: filename,
	}, nil
}

type redemption struct {
	FileID      string
	ProjectName string
	Path        string
	ContentHash string
}

func parseRedemption(raw []byte) (*redemption, *apperr.Error) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		return nil, unavailable("The center returned an invalid ticket redemption response.")
	}
	allowed := map[string]bool{"schema_version": true, "user_id": true, "action": true, "file": true}
	for key := range payload {
		if !allowed[key] {
			return nil, unavailable("The center returned an invalid ticket redemption response.")
		}
	}
	var schemaVersion, userID, action string
	if err := json.Unmarshal(payload["schema_version"], &schemaVersion); err != nil || schemaVersion != "1" ||
		json.Unmarshal(payload["user_id"], &userID) != nil || !ingest.IsUUID(userID) ||
		json.Unmarshal(payload["action"], &action) != nil || action != "fetch_raw" {
		return nil, unavailable("The center returned an invalid ticket redemption response.")
	}
	var file map[string]json.RawMessage
	if err := json.Unmarshal(payload["file"], &file); err != nil || file == nil {
		return nil, unavailable("The center returned an invalid ticket redemption response.")
	}
	allowedFile := map[string]bool{
		"file_id": true, "project_id": true, "project_name": true, "path": true, "content_hash": true,
	}
	for key := range file {
		if !allowedFile[key] {
			return nil, unavailable("The center returned an invalid ticket redemption response.")
		}
	}
	var fileID, projectID, projectName, path, contentHash string
	if json.Unmarshal(file["file_id"], &fileID) != nil || !ingest.IsUUID(fileID) ||
		json.Unmarshal(file["project_id"], &projectID) != nil || !ingest.IsUUID(projectID) ||
		json.Unmarshal(file["project_name"], &projectName) != nil || !validText(projectName, ingest.MaxProjectName) ||
		json.Unmarshal(file["path"], &path) != nil || !validText(path, ingest.MaxPath) ||
		json.Unmarshal(file["content_hash"], &contentHash) != nil || !ingest.IsSHA256Hex(contentHash) {
		return nil, unavailable("The center returned an invalid ticket redemption response.")
	}
	return &redemption{FileID: fileID, ProjectName: projectName, Path: path, ContentHash: contentHash}, nil
}

func validText(value string, max int) bool {
	return value != "" && utf8.RuneCountInString(value) <= max && !strings.ContainsRune(value, 0)
}

func unavailable(detail string) *apperr.Error {
	e := apperr.FromCode(apperr.CodeServiceUnavailable)
	e.Detail = detail
	return e
}

func unavailableCode(err error) string {
	var unavailableErr *center.UnavailableError
	if errors.As(err, &unavailableErr) {
		return unavailableErr.Code
	}
	return ""
}

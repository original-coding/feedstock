// Package ingest implements the connector's local ingest request validation and pipeline.
package ingest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/original-coding/feedstock/src/core/apperr"
)

const (
	MaxLocalTags   = 10
	MaxProjectName = 200
	MaxSummary     = 4096
	MaxTag         = 64
	MaxPath        = 4096
	MaxLocalPath   = 4096
)

var (
	sha256HexPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
	uuidPattern      = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// Project is the project part of an ingest request.
type Project struct {
	Name    string   `json:"name"`
	Summary string   `json:"summary"`
	Tags    []string `json:"tags"`
}

// File is one local file entry after validation.
type File struct {
	Path           string  `json:"path"`
	LocalDiskPath  string  `json:"local_disk_path"`
	Summary        string  `json:"summary"`
	ContentHash    string  `json:"content_hash"`
	Classification *string `json:"classification,omitempty"`
}

// Request is a validated local ingest request.
type Request struct {
	SchemaVersion string
	Project       Project
	Files         []File
}

func codePointLength(value string) int { return utf8.RuneCountInString(value) }

func validProjectName(value string) bool {
	if value == "" || value == "." || value == ".." || strings.ContainsAny(value, "/\x00") {
		return false
	}
	return codePointLength(value) <= MaxProjectName
}

func validFilePath(value string) bool {
	if value == "" || strings.ContainsRune(value, 0) || strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") {
		return false
	}
	if codePointLength(value) > MaxPath {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func validTag(value string) bool {
	return value != "" && !strings.ContainsRune(value, 0) && codePointLength(value) <= MaxTag
}

func validSummary(value string) bool {
	return value != "" && codePointLength(value) <= MaxSummary
}

func invalidSnapshot(fields ...apperr.FieldError) *apperr.Error {
	if len(fields) == 0 {
		fields = []apperr.FieldError{{Field: "body", Message: "snapshot is invalid"}}
	}
	return &apperr.Error{Code: apperr.CodeIngestInvalidSnapshot, Fields: fields}
}

func invalidSnapshotDetail(detail string, fields ...apperr.FieldError) *apperr.Error {
	e := invalidSnapshot(fields...)
	e.Detail = detail
	return e
}

func unsupportedClassification(fields ...apperr.FieldError) *apperr.Error {
	return &apperr.Error{Code: apperr.CodeIngestUnsupportedClass, Fields: fields}
}

// ParseRequest validates the local ingest request in the documented order.
func ParseRequest(raw []byte) (*Request, *apperr.Error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil || root == nil {
		return nil, invalidSnapshotDetail("Request body must be a JSON object.", apperr.FieldError{Field: "body", Message: "must be a JSON object"})
	}

	allowedTop := map[string]bool{"schema_version": true, "project": true, "files": true}
	var unknown []apperr.FieldError
	for key := range root {
		if !allowedTop[key] {
			unknown = append(unknown, apperr.FieldError{Field: key, Message: "unknown field"})
		}
	}
	if len(unknown) > 0 {
		return nil, invalidSnapshot(unknown...)
	}

	schemaRaw, ok := root["schema_version"]
	if !ok {
		return nil, invalidSnapshot(apperr.FieldError{Field: "schema_version", Message: "is required"})
	}
	if bytes.Equal(bytes.TrimSpace(schemaRaw), []byte("null")) {
		return nil, invalidSnapshot(apperr.FieldError{Field: "schema_version", Message: `must be the string "1"`})
	}
	var schemaVersion string
	if err := json.Unmarshal(schemaRaw, &schemaVersion); err != nil {
		return nil, invalidSnapshot(apperr.FieldError{Field: "schema_version", Message: `must be the string "1"`})
	}
	if schemaVersion != "1" {
		return nil, &apperr.Error{Code: apperr.CodeVersionUnsupported, Detail: `schema_version is not supported; expected "1".`}
	}

	projectRaw, ok := root["project"]
	if !ok {
		return nil, invalidSnapshot(apperr.FieldError{Field: "project", Message: "is required"})
	}
	var projectFields map[string]json.RawMessage
	if err := json.Unmarshal(projectRaw, &projectFields); err != nil || projectFields == nil {
		return nil, invalidSnapshot(apperr.FieldError{Field: "project", Message: "must be an object"})
	}
	filesRaw, ok := root["files"]
	if !ok {
		return nil, invalidSnapshot(apperr.FieldError{Field: "files", Message: "is required"})
	}
	var fileEntries []json.RawMessage
	if err := json.Unmarshal(filesRaw, &fileEntries); err != nil || fileEntries == nil {
		return nil, invalidSnapshot(apperr.FieldError{Field: "files", Message: "must be an array"})
	}
	if len(fileEntries) == 0 {
		return nil, &apperr.Error{Code: apperr.CodeIngestEmptyFiles, Detail: "The file list must not be empty."}
	}

	// Classification values are checked before ordinary field constraints so an
	// unsupported level can never be silently downgraded.
	var classificationIssues []apperr.FieldError
	for i, entryRaw := range fileEntries {
		var entry map[string]json.RawMessage
		if err := json.Unmarshal(entryRaw, &entry); err != nil || entry == nil {
			continue
		}
		value, present := entry["classification"]
		if !present {
			continue
		}
		var classification string
		if err := json.Unmarshal(value, &classification); err != nil ||
			(classification != "L1" && classification != "L2") {
			classificationIssues = append(classificationIssues, apperr.FieldError{
				Field: fmt.Sprintf("files[%d].classification", i), Message: "only L1 and L2 classifications are supported",
			})
		}
	}
	if len(classificationIssues) > 0 {
		return nil, unsupportedClassification(classificationIssues...)
	}

	var issues []apperr.FieldError
	allowedProject := map[string]bool{"name": true, "summary": true, "tags": true}
	for key := range projectFields {
		if !allowedProject[key] {
			issues = append(issues, apperr.FieldError{Field: "project." + key, Message: "unknown field"})
		}
	}

	project := Project{}
	if value, ok := projectFields["name"]; !ok {
		issues = append(issues, apperr.FieldError{Field: "project.name", Message: "must be a string"})
	} else if err := json.Unmarshal(value, &project.Name); err != nil {
		issues = append(issues, apperr.FieldError{Field: "project.name", Message: "must be a string"})
	} else if !validProjectName(project.Name) {
		issues = append(issues, apperr.FieldError{Field: "project.name", Message: fmt.Sprintf("must be 1..%d characters, must not be \".\" or \"..\", and must not contain \"/\" or NUL", MaxProjectName)})
	}

	if value, ok := projectFields["summary"]; !ok {
		issues = append(issues, apperr.FieldError{Field: "project.summary", Message: "must be a string"})
	} else if err := json.Unmarshal(value, &project.Summary); err != nil {
		issues = append(issues, apperr.FieldError{Field: "project.summary", Message: "must be a string"})
	} else if !validSummary(project.Summary) {
		issues = append(issues, apperr.FieldError{Field: "project.summary", Message: fmt.Sprintf("must be 1..%d characters", MaxSummary)})
	}

	if value, ok := projectFields["tags"]; !ok {
		issues = append(issues, apperr.FieldError{Field: "project.tags", Message: "must be an array"})
	} else if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		issues = append(issues, apperr.FieldError{Field: "project.tags", Message: "must be an array"})
	} else if err := json.Unmarshal(value, &project.Tags); err != nil {
		issues = append(issues, apperr.FieldError{Field: "project.tags", Message: "must be an array"})
	} else {
		if len(project.Tags) > MaxLocalTags {
			issues = append(issues, apperr.FieldError{Field: "project.tags", Message: fmt.Sprintf("must contain at most %d tags on the local ingest API", MaxLocalTags)})
		}
		for i, tag := range project.Tags {
			if !validTag(tag) {
				issues = append(issues, apperr.FieldError{Field: fmt.Sprintf("project.tags[%d]", i), Message: fmt.Sprintf("must be 1..%d characters and must not contain NUL", MaxTag)})
			}
		}
	}

	allowedFile := map[string]bool{
		"path": true, "local_disk_path": true, "summary": true, "content_hash": true, "classification": true,
	}
	seenPaths := map[string]int{}
	files := make([]File, 0, len(fileEntries))
	for i, entryRaw := range fileEntries {
		var entry map[string]json.RawMessage
		if err := json.Unmarshal(entryRaw, &entry); err != nil || entry == nil {
			issues = append(issues, apperr.FieldError{Field: fmt.Sprintf("files[%d]", i), Message: "must be an object"})
			continue
		}
		for key := range entry {
			if !allowedFile[key] {
				issues = append(issues, apperr.FieldError{Field: fmt.Sprintf("files[%d].%s", i, key), Message: "unknown field"})
			}
		}
		file := File{}
		if value, ok := entry["path"]; !ok {
			issues = append(issues, apperr.FieldError{Field: fmt.Sprintf("files[%d].path", i), Message: "must be a string"})
		} else if err := json.Unmarshal(value, &file.Path); err != nil {
			issues = append(issues, apperr.FieldError{Field: fmt.Sprintf("files[%d].path", i), Message: "must be a string"})
		} else if !validFilePath(file.Path) {
			issues = append(issues, apperr.FieldError{Field: fmt.Sprintf("files[%d].path", i), Message: fmt.Sprintf("must be a relative POSIX path of 1..%d characters without empty, \".\" or \"..\" segments and without NUL", MaxPath)})
		} else if first, exists := seenPaths[file.Path]; exists {
			issues = append(issues, apperr.FieldError{Field: fmt.Sprintf("files[%d].path", i), Message: fmt.Sprintf("duplicate path (first seen at files[%d])", first)})
		} else {
			seenPaths[file.Path] = i
		}
		if value, ok := entry["local_disk_path"]; !ok {
			issues = append(issues, apperr.FieldError{Field: fmt.Sprintf("files[%d].local_disk_path", i), Message: "must be a string"})
		} else if err := json.Unmarshal(value, &file.LocalDiskPath); err != nil {
			issues = append(issues, apperr.FieldError{Field: fmt.Sprintf("files[%d].local_disk_path", i), Message: "must be a string"})
		} else if file.LocalDiskPath == "" || codePointLength(file.LocalDiskPath) > MaxLocalPath {
			issues = append(issues, apperr.FieldError{Field: fmt.Sprintf("files[%d].local_disk_path", i), Message: fmt.Sprintf("must be 1..%d characters", MaxLocalPath)})
		}
		if value, ok := entry["summary"]; !ok {
			issues = append(issues, apperr.FieldError{Field: fmt.Sprintf("files[%d].summary", i), Message: "must be a string"})
		} else if err := json.Unmarshal(value, &file.Summary); err != nil {
			issues = append(issues, apperr.FieldError{Field: fmt.Sprintf("files[%d].summary", i), Message: "must be a string"})
		} else if !validSummary(file.Summary) {
			issues = append(issues, apperr.FieldError{Field: fmt.Sprintf("files[%d].summary", i), Message: fmt.Sprintf("must be 1..%d characters", MaxSummary)})
		}
		if value, ok := entry["content_hash"]; !ok {
			issues = append(issues, apperr.FieldError{Field: fmt.Sprintf("files[%d].content_hash", i), Message: "must be a string"})
		} else if err := json.Unmarshal(value, &file.ContentHash); err != nil {
			issues = append(issues, apperr.FieldError{Field: fmt.Sprintf("files[%d].content_hash", i), Message: "must be a string"})
		} else if !sha256HexPattern.MatchString(file.ContentHash) {
			issues = append(issues, apperr.FieldError{Field: fmt.Sprintf("files[%d].content_hash", i), Message: "must be 64 lowercase hexadecimal characters"})
		}
		if value, ok := entry["classification"]; ok {
			var classification string
			if err := json.Unmarshal(value, &classification); err == nil {
				file.Classification = &classification
			}
		}
		files = append(files, file)
	}
	if len(issues) > 0 {
		return nil, apperr.Validation(issues...)
	}
	return &Request{SchemaVersion: "1", Project: project, Files: files}, nil
}

// IsUUID reports whether value has the canonical UUID shape.
func IsUUID(value string) bool { return uuidPattern.MatchString(value) }

// IsSHA256Hex reports whether value is a lower-case SHA-256 hex digest.
func IsSHA256Hex(value string) bool { return sha256HexPattern.MatchString(value) }

// Result is the validated center ingest response.
type Result struct {
	SchemaVersion string `json:"schema_version"`
	Status        string `json:"status"`
	ProjectID     string `json:"project_id"`
	SnapshotHash  string `json:"snapshot_hash"`
}

// ParseResult validates the center's ingest response.
func ParseResult(raw []byte) (*Result, *apperr.Error) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return nil, apperr.FromCode(apperr.CodeServiceUnavailable)
	}
	allowed := map[string]bool{"schema_version": true, "status": true, "project_id": true, "snapshot_hash": true}
	for key := range body {
		if !allowed[key] {
			return nil, apperr.FromCode(apperr.CodeServiceUnavailable)
		}
	}
	var result Result
	if value, ok := body["schema_version"]; !ok || json.Unmarshal(value, &result.SchemaVersion) != nil || result.SchemaVersion != "1" {
		return nil, apperr.FromCode(apperr.CodeServiceUnavailable)
	}
	if value, ok := body["status"]; !ok || json.Unmarshal(value, &result.Status) != nil ||
		(result.Status != "created" && result.Status != "updated" && result.Status != "unchanged") {
		return nil, apperr.FromCode(apperr.CodeServiceUnavailable)
	}
	if value, ok := body["project_id"]; !ok || json.Unmarshal(value, &result.ProjectID) != nil || !IsUUID(result.ProjectID) {
		return nil, apperr.FromCode(apperr.CodeServiceUnavailable)
	}
	if value, ok := body["snapshot_hash"]; !ok || json.Unmarshal(value, &result.SnapshotHash) != nil || !IsSHA256Hex(result.SnapshotHash) {
		return nil, apperr.FromCode(apperr.CodeServiceUnavailable)
	}
	return &result, nil
}

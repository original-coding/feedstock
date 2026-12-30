package ingest

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/original-coding/feedstock/src/core/apperr"
)

func validMap() map[string]any {
	return map[string]any{
		"schema_version": "1",
		"project": map[string]any{
			"name": "alpha", "summary": "Alpha project", "tags": []string{"a", "b"},
		},
		"files": []any{map[string]any{
			"path":            "a.md",
			"local_disk_path": "/tmp/a.md",
			"summary":         "A",
			"content_hash":    strings.Repeat("a", 64),
		}},
	}
}

func requestJSON(t *testing.T, mutate func(map[string]any)) []byte {
	t.Helper()
	value := validMap()
	if mutate != nil {
		mutate(value)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func expectCode(t *testing.T, err *apperr.Error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s, got nil", code)
	}
	if err.Code != code {
		t.Fatalf("code = %s, want %s (%v)", err.Code, code, err)
	}
}

func TestParseValidRequest(t *testing.T) {
	req, err := ParseRequest(requestJSON(t, nil))
	if err != nil {
		t.Fatalf("ParseRequest: %v", err)
	}
	if req.Project.Name != "alpha" || len(req.Files) != 1 || req.Files[0].Classification != nil {
		t.Fatalf("unexpected request: %+v", req)
	}
}

func TestStructureErrors(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		code string
	}{
		{"invalid JSON", []byte("{"), apperr.CodeIngestInvalidSnapshot},
		{"array", []byte("[]"), apperr.CodeIngestInvalidSnapshot},
		{"missing schema", requestJSON(t, func(v map[string]any) { delete(v, "schema_version") }), apperr.CodeIngestInvalidSnapshot},
		{"unknown top field", requestJSON(t, func(v map[string]any) { v["snapshot_hash"] = "x" }), apperr.CodeIngestInvalidSnapshot},
		{"bad version", requestJSON(t, func(v map[string]any) { v["schema_version"] = "2" }), apperr.CodeVersionUnsupported},
		{"bad project", requestJSON(t, func(v map[string]any) { v["project"] = "x" }), apperr.CodeIngestInvalidSnapshot},
		{"bad files", requestJSON(t, func(v map[string]any) { v["files"] = "x" }), apperr.CodeIngestInvalidSnapshot},
		{"empty files", requestJSON(t, func(v map[string]any) { v["files"] = []any{} }), apperr.CodeIngestEmptyFiles},
		{"null classification", requestJSON(t, func(v map[string]any) {
			v["files"].([]any)[0].(map[string]any)["classification"] = nil
		}), apperr.CodeIngestUnsupportedClass},
		{"unsupported classification", requestJSON(t, func(v map[string]any) {
			v["files"].([]any)[0].(map[string]any)["classification"] = "L3"
		}), apperr.CodeIngestUnsupportedClass},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseRequest(tc.raw)
			expectCode(t, err, tc.code)
		})
	}
}

func TestFieldConstraints(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(map[string]any)
		field  string
	}{
		{"unknown project field", func(v map[string]any) {
			v["project"].(map[string]any)["extra"] = 1
		}, "project.extra"},
		{"unknown file field", func(v map[string]any) {
			v["files"].([]any)[0].(map[string]any)["extra"] = 1
		}, "files[0].extra"},
		{"duplicate path", func(v map[string]any) {
			files := v["files"].([]any)
			v["files"] = append(files, files[0])
		}, "files[1].path"},
		{"too many tags", func(v map[string]any) {
			v["project"].(map[string]any)["tags"] = make([]string, 11)
		}, "project.tags"},
		{"bad hash", func(v map[string]any) {
			v["files"].([]any)[0].(map[string]any)["content_hash"] = "UPPER"
		}, "files[0].content_hash"},
		{"absolute file path", func(v map[string]any) {
			v["files"].([]any)[0].(map[string]any)["path"] = "/a.md"
		}, "files[0].path"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseRequest(requestJSON(t, tc.mutate))
			expectCode(t, err, apperr.CodeValidationFailed)
			found := false
			for _, field := range err.Fields {
				if field.Field == tc.field {
					found = true
				}
			}
			if !found {
				t.Fatalf("missing field %s in %+v", tc.field, err.Fields)
			}
		})
	}
}

func TestParseResult(t *testing.T) {
	valid := []byte(`{"schema_version":"1","status":"created","project_id":"11111111-2222-4333-8444-555555555555","snapshot_hash":"` + strings.Repeat("a", 64) + `"}`)
	result, err := ParseResult(valid)
	if err != nil || result.Status != "created" {
		t.Fatalf("ParseResult = %+v, %v", result, err)
	}
	for _, raw := range [][]byte{
		[]byte("{}"),
		[]byte(strings.Replace(string(valid), "created", "unknown", 1)),
		[]byte(strings.Replace(string(valid), `"project_id":"11111111-2222-4333-8444-555555555555"`, `"project_id":"bad"`, 1)),
		[]byte(strings.Replace(string(valid), `"schema_version":"1"`, `"schema_version":"2"`, 1)),
	} {
		if _, err := ParseResult(raw); err == nil || err.Code != apperr.CodeServiceUnavailable {
			t.Fatalf("ParseResult(%s) = %v", raw, err)
		}
	}
}

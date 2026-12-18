package mcp

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func projectDetailFromExample(t *testing.T) map[string]any {
	t.Helper()
	example := exampleStructured(t, "get_project.result.json")
	raw, _ := json.Marshal(example)
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc, "schema_version")
	delete(doc, "request_id")
	return doc
}

func TestGetProjectSuccess(t *testing.T) {
	e := newTestEnv(t)
	example := exampleStructured(t, "get_project.result.json")
	centerDoc := projectDetailFromExample(t)
	centerDoc["project_summary_extra"] = "drop"
	centerDoc["connector_online"] = true
	files := centerDoc["files"].([]any)
	files[0].(map[string]any)["extra_file"] = "drop"
	centerDoc["files"] = files
	e.onCenter("/api/v1/projects/detail", func(w http.ResponseWriter, r *http.Request) {
		writeJSONResponse(w, r, http.StatusOK, centerDoc)
	})

	// 输入使用大写 UUID，发送前应归一为小写。
	upperID := strings.ToUpper(testProjID)
	out, raw, stderr := e.runTool("feedstock_get_project", map[string]any{"project_id": upperID})
	if out.IsError {
		t.Fatalf("unexpected error: %v (%s)", out.ToolError, raw)
	}
	rid, _ := out.Structured["request_id"].(string)
	if !validRequestID(rid) || rid[14] != '4' {
		t.Fatalf("request_id = %q", rid)
	}
	want := withRequestID(t, example, rid)
	if !reflect.DeepEqual(out.Structured, want) {
		t.Fatalf("get_project output mismatch:\n got: %s\nwant: %s", mustJSON(t, out.Structured), mustJSON(t, want))
	}
	reqs := e.centerRequests()
	if len(reqs) != 1 {
		t.Fatalf("center requests = %d", len(reqs))
	}
	req := reqs[0]
	if req.Path != "/api/v1/projects/detail" || req.Method != http.MethodPost {
		t.Fatalf("request = %s %s", req.Method, req.Path)
	}
	if got := req.Query.Get("project_id"); got != testProjID {
		t.Fatalf("project_id query = %q", got)
	}
	if req.Header.Get("Authorization") != "Bearer "+e.pat {
		t.Fatalf("Authorization wrong")
	}
	if req.Header.Get("X-Request-Id") != rid {
		t.Fatalf("X-Request-Id = %q, result = %q", req.Header.Get("X-Request-Id"), rid)
	}
	if len(req.Body) != 0 {
		t.Fatalf("detail must not send a body")
	}
	if strings.Contains(raw, e.pat) || strings.Contains(stderr, e.pat) {
		t.Fatalf("PAT leaked")
	}
}

func TestGetProjectInvalidArguments(t *testing.T) {
	e := newTestEnv(t)
	e.onCenter("/api/v1/projects/detail", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("center must not be called for invalid arguments")
	})
	cases := []struct {
		name    string
		rawArgs string
		want    string
	}{
		{"missing", `{}`, "invalid arguments: project_id: required"},
		{"bad uuid", `{"project_id":"not-a-uuid"}`, "invalid arguments: project_id: invalid UUID"},
		{"zero uuid", `{"project_id":"00000000-0000-0000-0000-000000000000"}`, "invalid arguments: project_id: invalid UUID"},
		{"wrong type", `{"project_id":123}`, "invalid arguments: project_id: must be a string"},
		{"unknown field", `{"project_id":"` + testProjID + `","role":"admin"}`, "invalid arguments: role: unknown argument"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e.resetRequests()
			out, raw, _ := e.runToolRaw("feedstock_get_project", tc.rawArgs)
			if !out.IsError || out.ToolError["code"] != CodeInvalidArguments {
				t.Fatalf("got %s", raw)
			}
			if out.ToolError["message"] != tc.want {
				t.Fatalf("message = %q, want %q", out.ToolError["message"], tc.want)
			}
			if len(e.centerRequests()) != 0 {
				t.Fatalf("center called for invalid arguments")
			}
		})
	}
}

func TestGetProjectErrorMapping(t *testing.T) {
	e := newTestEnv(t)
	args := map[string]any{"project_id": testProjID}

	t.Run("not found problem passthrough", func(t *testing.T) {
		e.resetRequests()
		e.onCenter("/api/v1/projects/detail", func(w http.ResponseWriter, r *http.Request) {
			writeProblemResponse(w, r, http.StatusNotFound, "resource.not_found", "The resource does not exist or is not visible to the caller.", "req-proj-404")
		})
		out, raw, _ := e.runTool("feedstock_get_project", args)
		if !out.IsError || out.ToolError["code"] != "resource.not_found" || out.ToolError["request_id"] != "req-proj-404" {
			t.Fatalf("got %s", raw)
		}
		if out.ToolError["message"] != "The resource does not exist or is not visible to the caller." {
			t.Fatalf("message = %v", out.ToolError["message"])
		}
		if len(out.Structured) != 0 {
			t.Fatalf("error result must not carry structuredContent")
		}
	})

	t.Run("access denied passthrough", func(t *testing.T) {
		e.onCenter("/api/v1/projects/detail", func(w http.ResponseWriter, r *http.Request) {
			writeProblemResponse(w, r, http.StatusForbidden, "access.denied", "The resource is visible but the requested action is not allowed.", "")
		})
		out, raw, _ := e.runTool("feedstock_get_project", args)
		if !out.IsError || out.ToolError["code"] != "access.denied" {
			t.Fatalf("got %s", raw)
		}
	})

	t.Run("invalid detail bodies", func(t *testing.T) {
		mutate := []struct {
			name string
			fn   func(m map[string]any)
		}{
			{"missing files", func(m map[string]any) { delete(m, "files") }},
			{"missing owner", func(m map[string]any) { delete(m, "owner") }},
			{"bad file hash", func(m map[string]any) {
				m["files"].([]any)[0].(map[string]any)["content_hash"] = "XYZ"
			}},
			{"bad classification", func(m map[string]any) { m["project_max_classification"] = "L3" }},
			{"bad connector_online", func(m map[string]any) { m["connector_online"] = "yes" }},
			{"files wrong type", func(m map[string]any) { m["files"] = "none" }},
			{"empty project name", func(m map[string]any) { m["project_name"] = "" }},
		}
		for _, tc := range mutate {
			t.Run(tc.name, func(t *testing.T) {
				doc := projectDetailFromExample(t)
				tc.fn(doc)
				e.onCenter("/api/v1/projects/detail", func(w http.ResponseWriter, r *http.Request) {
					writeJSONResponse(w, r, http.StatusOK, doc)
				})
				out, raw, _ := e.runTool("feedstock_get_project", args)
				if !out.IsError || out.ToolError["code"] != CodeCenterInvalidResponse {
					t.Fatalf("got %s", raw)
				}
			})
		}
	})

	t.Run("redirect and non-problem", func(t *testing.T) {
		e.onCenter("/api/v1/projects/detail", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "https://elsewhere.example/")
			w.WriteHeader(http.StatusTemporaryRedirect)
		})
		out, raw, _ := e.runTool("feedstock_get_project", args)
		if !out.IsError || out.ToolError["code"] != CodeCenterInvalidResponse {
			t.Fatalf("got %s", raw)
		}
	})

	t.Run("unreachable", func(t *testing.T) {
		e2 := newTestEnv(t)
		e2.centerURL = "https://127.0.0.1:1"
		out, raw, _ := e2.runTool("feedstock_get_project", args)
		if !out.IsError || out.ToolError["code"] != CodeCenterUnreachable {
			t.Fatalf("got %s", raw)
		}
	})
}

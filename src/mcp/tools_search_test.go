package mcp

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func minimalSearchPage() map[string]any {
	return map[string]any{
		"schema_version": "1",
		"items":          []any{},
		"page":           1,
		"page_size":      10,
		"total":          0,
	}
}

func TestSearchProjectsSuccessPreservesTraceability(t *testing.T) {
	e := newTestEnv(t)
	example := exampleStructured(t, "search_projects.result.json")
	centerDoc := map[string]any{}
	raw, _ := json.Marshal(example)
	_ = json.Unmarshal(raw, &centerDoc)
	delete(centerDoc, "request_id")
	delete(centerDoc, "schema_version")
	centerDoc["schema_version"] = "1"
	// 中心响应中的未声明字段不得出现在输出中。
	centerDoc["extra_top"] = "drop-me"
	item := centerDoc["items"].([]any)[0].(map[string]any)
	item["extra_item"] = "drop-me"
	item["owner"].(map[string]any)["extra_owner"] = "drop-me"
	item["matched_files"].([]any)[0].(map[string]any)["extra_file"] = "drop-me"
	e.onCenter("/api/v1/search", func(w http.ResponseWriter, r *http.Request) {
		writeJSONResponse(w, r, http.StatusOK, centerDoc)
	})

	args := map[string]any{
		"q":             "年度 经营 报告",
		"search_mode":   "hybrid",
		"tags":          []string{"年度报告"},
		"access_status": "granted",
		"top_k":         5,
		"page":          1,
	}
	out, rawOut, stderr := e.runTool("feedstock_search_projects", args)
	if out.IsError {
		t.Fatalf("unexpected tool error: %v", out.ToolError)
	}
	rid, _ := out.Structured["request_id"].(string)
	if !validRequestID(rid) || len(rid) != 36 {
		t.Fatalf("request_id = %q", rid)
	}
	want := withRequestID(t, example, rid)
	if !reflect.DeepEqual(out.Structured, want) {
		t.Fatalf("search output mismatch:\n got: %s\nwant: %s", mustJSON(t, out.Structured), mustJSON(t, want))
	}
	// 关键溯源字段逐项存在。
	for _, key := range []string{"connector_id", "connector_online", "updated_at", "project_max_classification", "access_summary"} {
		if _, ok := out.Structured["items"].([]any)[0].(map[string]any)[key]; !ok {
			t.Errorf("traceability field %q missing", key)
		}
	}
	file := out.Structured["items"].([]any)[0].(map[string]any)["matched_files"].([]any)[0].(map[string]any)
	for _, key := range []string{"file_id", "path", "content_hash", "classification", "discoverability", "access_status", "updated_at", "matched_by"} {
		if _, ok := file[key]; !ok {
			t.Errorf("matched file traceability field %q missing", key)
		}
	}

	reqs := e.centerRequests()
	if len(reqs) != 1 {
		t.Fatalf("center requests = %d, want 1", len(reqs))
	}
	req := reqs[0]
	if req.Method != http.MethodPost || req.Path != "/api/v1/search" {
		t.Fatalf("center request = %s %s", req.Method, req.Path)
	}
	if req.Header.Get("Authorization") != "Bearer "+e.pat {
		t.Fatalf("center Authorization header wrong")
	}
	if req.Header.Get("Accept") != "application/json" {
		t.Fatalf("center Accept = %q", req.Header.Get("Accept"))
	}
	if req.Header.Get("X-Request-Id") != rid {
		t.Fatalf("outgoing X-Request-Id = %q, result request_id = %q", req.Header.Get("X-Request-Id"), rid)
	}
	if len(req.Body) != 0 {
		t.Fatalf("search must not send a body: %q", req.Body)
	}
	if strings.Contains(string(req.Body), e.pat) {
		t.Fatalf("PAT leaked in body")
	}
	// 查询参数映射精确。
	wantQuery := url.Values{}
	wantQuery.Set("q", "年度 经营 报告")
	wantQuery.Set("search_mode", "hybrid")
	wantQuery.Add("tag", "年度报告")
	wantQuery.Set("access_status", "granted")
	wantQuery.Set("top_k", "5")
	if !reflect.DeepEqual(req.Query, wantQuery) {
		t.Fatalf("query mismatch:\n got: %v\nwant: %v", req.Query, wantQuery)
	}
	// 诊断参数绝不出现；secret 不进入 stdout/stderr。
	for _, forbidden := range []string{"rrf_k", "candidate_k", "semantic_min_score", "metadata_min_score", "lexical_weight", "metadata_weight", "semantic_weight", "page_size"} {
		if req.Query.Has(forbidden) {
			t.Errorf("diagnostic parameter %q sent to center", forbidden)
		}
	}
	for _, secret := range []string{e.pat, "年度 经营 报告"} {
		if strings.Contains(rawOut, secret) && secret == e.pat {
			t.Fatalf("PAT leaked to stdout")
		}
		if strings.Contains(stderr, secret) && secret == e.pat {
			t.Fatalf("PAT leaked to stderr")
		}
	}
	if strings.Contains(stderr, "年度 经营 报告") {
		t.Fatalf("query text leaked to stderr: %s", stderr)
	}
}

func TestSearchProjectsParameterMapping(t *testing.T) {
	e := newTestEnv(t)
	e.onCenter("/api/v1/search", func(w http.ResponseWriter, r *http.Request) {
		writeJSONResponse(w, r, http.StatusOK, minimalSearchPage())
	})
	cases := []struct {
		name    string
		rawArgs string
		want    url.Values
	}{
		{
			name:    "defaults",
			rawArgs: `{}`,
			want:    url.Values{"top_k": {"10"}},
		},
		{
			name:    "q trimmed and default mode",
			rawArgs: `{"q":"  年度 报告  "}`,
			want:    url.Values{"q": {"年度 报告"}, "search_mode": {"hybrid"}, "top_k": {"10"}},
		},
		{
			name:    "blank q omitted with mode",
			rawArgs: `{"q":"   ","search_mode":"keyword"}`,
			want:    url.Values{"top_k": {"10"}},
		},
		{
			name:    "explicit mode",
			rawArgs: `{"q":"x","search_mode":"keyword"}`,
			want:    url.Values{"q": {"x"}, "search_mode": {"keyword"}, "top_k": {"10"}},
		},
		{
			name:    "page two uses page_size",
			rawArgs: `{"top_k":5,"page":2}`,
			want:    url.Values{"page": {"2"}, "page_size": {"5"}},
		},
		{
			name:    "explicit page one uses top_k",
			rawArgs: `{"top_k":3,"page":1}`,
			want:    url.Values{"top_k": {"3"}},
		},
		{
			name:    "zero fraction numbers",
			rawArgs: `{"top_k":5.0,"page":2.0}`,
			want:    url.Values{"page": {"2"}, "page_size": {"5"}},
		},
		{
			name:    "all filters and normalization",
			rawArgs: `{"q":" 年度 报告 ","search_mode":"keyword","connector_id":"6A1D2C3B-4E5F-4A6B-8C7D-9E0F1A2B3C4D","tags":["年度报告","财务","年度报告","dup"],"classification":"L1","project_name":"项目A","path":"reports/2026","updated_from":"2026-12-18T09:00:00+08:00","updated_to":"2026-12-18T10:00:00.500+08:00","access_status":"pending","top_k":7,"page":2}`,
			want: url.Values{
				"q":              {"年度 报告"},
				"search_mode":    {"keyword"},
				"connector_id":   {"6a1d2c3b-4e5f-4a6b-8c7d-9e0f1a2b3c4d"},
				"tag":            {"年度报告", "财务", "dup"},
				"classification": {"L1"},
				"project_name":   {"项目A"},
				"path":           {"reports/2026"},
				"updated_from":   {"2026-12-18T01:00:00Z"},
				"updated_to":     {"2026-12-18T02:00:00.5Z"},
				"access_status":  {"pending"},
				"page":           {"2"},
				"page_size":      {"7"},
			},
		},
		{
			name:    "negative offset normalized to UTC",
			rawArgs: `{"updated_from":"2026-12-17T23:00:00-02:00"}`,
			want:    url.Values{"updated_from": {"2026-12-18T01:00:00Z"}, "top_k": {"10"}},
		},
		{
			name:    "tags empty and connection filter only",
			rawArgs: `{"tags":[],"connector_id":"6a1d2c3b-4e5f-4a6b-8c7d-9e0f1a2b3c4d"}`,
			want:    url.Values{"connector_id": {"6a1d2c3b-4e5f-4a6b-8c7d-9e0f1a2b3c4d"}, "top_k": {"10"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e.resetRequests()
			out, _, stderr := e.runToolRaw("feedstock_search_projects", tc.rawArgs)
			if out.IsError {
				t.Fatalf("unexpected tool error: %v (stderr=%s)", out.ToolError, stderr)
			}
			reqs := e.centerRequests()
			if len(reqs) != 1 {
				t.Fatalf("center requests = %d, want 1", len(reqs))
			}
			if !reflect.DeepEqual(reqs[0].Query, tc.want) {
				t.Fatalf("query mismatch:\n got: %v\nwant: %v", reqs[0].Query, tc.want)
			}
		})
	}
}

func TestSearchProjectsInvalidArguments(t *testing.T) {
	e := newTestEnv(t)
	e.onCenter("/api/v1/search", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("center must not be called for invalid arguments")
		writeJSONResponse(w, r, http.StatusOK, minimalSearchPage())
	})
	tags129 := make([]string, 129)
	for i := range tags129 {
		tags129[i] = "t"
	}
	tags129JSON, _ := json.Marshal(tags129)
	longQ, _ := json.Marshal(strings.Repeat("q", 2049))
	tag65, _ := json.Marshal(strings.Repeat("t", 65))
	cases := []struct {
		name    string
		rawArgs string
		want    string
	}{
		{"rrf_k", `{"q":"x","rrf_k":7}`, "invalid arguments: rrf_k: unknown argument"},
		{"candidate_k", `{"candidate_k":10}`, "candidate_k: unknown argument"},
		{"semantic_min_score", `{"semantic_min_score":0.5}`, "semantic_min_score: unknown argument"},
		{"metadata_min_score", `{"metadata_min_score":0.5}`, "metadata_min_score: unknown argument"},
		{"lexical_weight", `{"lexical_weight":1}`, "lexical_weight: unknown argument"},
		{"metadata_weight", `{"metadata_weight":1}`, "metadata_weight: unknown argument"},
		{"semantic_weight", `{"semantic_weight":1}`, "semantic_weight: unknown argument"},
		{"page_size", `{"page_size":20}`, "page_size: unknown argument"},
		{"unknown", `{"role":"admin"}`, "role: unknown argument"},
		{"top_k low", `{"top_k":0}`, "top_k: must be >= 1"},
		{"top_k high", `{"top_k":201}`, "top_k: must be <= 200"},
		{"top_k string", `{"top_k":"5"}`, "top_k: must be an integer"},
		{"top_k bool", `{"top_k":true}`, "top_k: must be an integer"},
		{"top_k fraction", `{"top_k":1.5}`, "top_k: must be an integer"},
		{"page low", `{"page":0}`, "page: must be >= 1"},
		{"page overflow", `{"page":99999999999999999999}`, "page: must be an integer"},
		{"q too long", `{"q":` + string(longQ) + `}`, "q: must be at most 2048 characters"},
		{"q wrong type", `{"q":null}`, "q: must be a string"},
		{"tags wrong type", `{"tags":"a"}`, "tags: must be an array"},
		{"tags too many", `{"tags":` + string(tags129JSON) + `}`, "tags: must contain at most 128 items"},
		{"tag too long", `{"tags":[` + string(tag65) + `]}`, "tags[0]: must be at most 64 characters"},
		{"tag empty", `{"tags":[""]}`, "tags[0]: must be at least 1 characters"},
		{"tag NUL", `{"tags":["a\u0000b"]}`, "tags[0]: must not contain NUL"},
		{"tag NUL second", `{"tags":["ok","a\u0000b"]}`, "tags[1]: must not contain NUL"},
		{"connector bad", `{"connector_id":"bad"}`, "connector_id: invalid UUID"},
		{"connector zero", `{"connector_id":"00000000-0000-0000-0000-000000000000"}`, "connector_id: invalid UUID"},
		{"classification", `{"classification":"L3"}`, `classification: must be one of ["L1","L2"]`},
		{"search_mode", `{"search_mode":"fuzzy"}`, `search_mode: must be one of ["hybrid","keyword","semantic"]`},
		{"access_status", `{"access_status":"nope"}`, `access_status: must be one of ["owner","direct","granted","pending","requestable"]`},
		{"updated_from format", `{"updated_from":"2026-12-18"}`, "updated_from: invalid date-time"},
		{"updated_from invalid date", `{"updated_from":"2026-13-01T00:00:00Z"}`, "updated_from: invalid date-time"},
		{"updated_to invalid date", `{"updated_to":"2026-02-30T00:00:00Z"}`, "updated_to: invalid date-time"},
		{"updated range", `{"updated_from":"2026-12-18T02:00:00Z","updated_to":"2026-12-18T01:00:00Z"}`, "updated_from: must not be after updated_to"},
		{"project_name empty", `{"project_name":""}`, "project_name: must be at least 1 characters"},
		{"path empty", `{"path":""}`, "path: must be at least 1 characters"},
		{"multiple", `{"top_k":0,"page":0}`, "invalid arguments: page: must be >= 1; top_k: must be >= 1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e.resetRequests()
			out, raw, stderr := e.runToolRaw("feedstock_search_projects", tc.rawArgs)
			if out.RPCError != nil {
				t.Fatalf("invalid arguments must be a tool error, got JSON-RPC error: %v", out.RPCError)
			}
			if !out.IsError || out.ToolError == nil {
				t.Fatalf("expected tool error, got %s", raw)
			}
			if out.ToolError["code"] != CodeInvalidArguments {
				t.Fatalf("code = %v, want %s", out.ToolError["code"], CodeInvalidArguments)
			}
			want := tc.want
			if !strings.HasPrefix(want, "invalid arguments: ") {
				want = "invalid arguments: " + want
			}
			if out.ToolError["message"] != want {
				t.Fatalf("message = %q, want %q", out.ToolError["message"], want)
			}
			if len(e.centerRequests()) != 0 {
				t.Fatalf("center was called for invalid arguments")
			}
			if strings.Contains(stderr, e.pat) {
				t.Fatalf("PAT leaked to stderr")
			}
		})
	}
}

func TestSearchProjectsCenterErrorMapping(t *testing.T) {
	e := newTestEnv(t)
	baseArgs := map[string]any{"q": "年度报告", "top_k": 1}

	t.Run("problem passthrough", func(t *testing.T) {
		e.resetRequests()
		e.onCenter("/api/v1/search", func(w http.ResponseWriter, r *http.Request) {
			writeProblemResponse(w, r, http.StatusNotFound, "resource.not_found", "The resource does not exist or is not visible to the caller.", "req-center-404")
		})
		out, raw, _ := e.runTool("feedstock_search_projects", baseArgs)
		if !out.IsError || out.ToolError["code"] != "resource.not_found" {
			t.Fatalf("got %s", raw)
		}
		if out.ToolError["message"] != "The resource does not exist or is not visible to the caller." {
			t.Fatalf("message = %v", out.ToolError["message"])
		}
		if out.ToolError["request_id"] != "req-center-404" {
			t.Fatalf("request_id = %v", out.ToolError["request_id"])
		}
	})

	t.Run("problem without detail uses title", func(t *testing.T) {
		e.onCenter("/api/v1/search", func(w http.ResponseWriter, r *http.Request) {
			rid := requestIDFor(r)
			raw, _ := json.Marshal(map[string]any{
				"type": "urn:feedstock:error:internal.error", "title": "Internal error", "status": 500,
				"instance": rid, "code": "internal.error", "request_id": rid,
			})
			w.Header().Set("Content-Type", "application/problem+json")
			w.Header().Set("X-Request-Id", rid)
			w.WriteHeader(500)
			_, _ = w.Write(raw)
		})
		out, raw, _ := e.runTool("feedstock_search_projects", baseArgs)
		if !out.IsError || out.ToolError["code"] != "internal.error" || out.ToolError["message"] != "Internal error" {
			t.Fatalf("got %s", raw)
		}
	})

	t.Run("problem detail sanitized and truncated", func(t *testing.T) {
		e.onCenter("/api/v1/search", func(w http.ResponseWriter, r *http.Request) {
			rid := requestIDFor(r)
			detail := "bad\x00detail\nwith\tcontrol " + strings.Repeat("x", 700)
			raw, _ := json.Marshal(map[string]any{
				"type": "urn:feedstock:error:validation.failed", "title": "Validation failed", "status": 422,
				"detail": detail, "instance": rid, "code": "validation.failed", "request_id": rid,
			})
			w.Header().Set("Content-Type", "application/problem+json")
			w.Header().Set("X-Request-Id", rid)
			w.WriteHeader(422)
			_, _ = w.Write(raw)
		})
		out, raw, _ := e.runTool("feedstock_search_projects", baseArgs)
		if !out.IsError || out.ToolError["code"] != "validation.failed" {
			t.Fatalf("got %s", raw)
		}
		msg, _ := out.ToolError["message"].(string)
		if len([]rune(msg)) > 512 || strings.ContainsAny(msg, "\x00\n\t") {
			t.Fatalf("message not sanitized: len=%d", len([]rune(msg)))
		}
		if !strings.HasPrefix(msg, "bad detail with control") {
			t.Fatalf("message = %q", msg)
		}
	})

	t.Run("redirect not followed", func(t *testing.T) {
		e.resetRequests()
		e.onCenter("/api/v1/search", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", e.connectorURL+"/redirected")
			w.WriteHeader(http.StatusFound)
		})
		out, raw, _ := e.runTool("feedstock_search_projects", baseArgs)
		if !out.IsError || out.ToolError["code"] != CodeCenterInvalidResponse {
			t.Fatalf("got %s", raw)
		}
		if len(e.centerRequests()) != 1 {
			t.Fatalf("redirect was followed: %d requests", len(e.centerRequests()))
		}
	})

	t.Run("invalid success bodies", func(t *testing.T) {
		bodies := []struct {
			name string
			body string
			ct   string
		}{
			{"invalid json", `{`, "application/json"},
			{"array", `[]`, "application/json"},
			{"missing items", `{"schema_version":"1","page":1,"page_size":1,"total":0}`, "application/json"},
			{"wrong schema_version", `{"schema_version":"2","items":[],"page":1,"page_size":1,"total":0}`, "application/json"},
			{"trailing data", `{"schema_version":"1","items":[],"page":1,"page_size":1,"total":0} {}`, "application/json"},
			{"invalid item", `{"schema_version":"1","items":[{"project_id":"x"}],"page":1,"page_size":1,"total":0}`, "application/json"},
			{"problem on 200", `{"type":"urn:feedstock:error:internal.error","title":"x","status":500,"code":"internal.error","request_id":"r"}`, "application/problem+json"},
		}
		for _, b := range bodies {
			t.Run(b.name, func(t *testing.T) {
				e.onCenter("/api/v1/search", func(w http.ResponseWriter, r *http.Request) {
					writeProblemRaw(w, 200, b.ct, []byte(b.body))
				})
				out, raw, _ := e.runTool("feedstock_search_projects", baseArgs)
				if !out.IsError || out.ToolError["code"] != CodeCenterInvalidResponse {
					t.Fatalf("got %s", raw)
				}
				if strings.Contains(raw, "internal-stack") {
					t.Fatalf("raw upstream body leaked")
				}
			})
		}
	})

	t.Run("non-problem 500 is invalid response", func(t *testing.T) {
		e.onCenter("/api/v1/search", func(w http.ResponseWriter, r *http.Request) {
			writeProblemRaw(w, 500, "text/plain", []byte("internal-stack-trace-marker"))
		})
		out, raw, stderr := e.runTool("feedstock_search_projects", baseArgs)
		if !out.IsError || out.ToolError["code"] != CodeCenterInvalidResponse {
			t.Fatalf("got %s", raw)
		}
		if strings.Contains(raw, "internal-stack-trace-marker") || strings.Contains(stderr, "internal-stack-trace-marker") {
			t.Fatalf("raw upstream body leaked into output or logs")
		}
	})

	t.Run("malformed problem is invalid response", func(t *testing.T) {
		e.onCenter("/api/v1/search", func(w http.ResponseWriter, r *http.Request) {
			writeProblemRaw(w, 404, "application/problem+json", []byte(`{"code":"resource.not_found"}`))
		})
		out, raw, _ := e.runTool("feedstock_search_projects", baseArgs)
		if !out.IsError || out.ToolError["code"] != CodeCenterInvalidResponse {
			t.Fatalf("got %s", raw)
		}
	})

	t.Run("center unreachable", func(t *testing.T) {
		e2 := newTestEnv(t)
		e2.centerURL = "https://127.0.0.1:1"
		out, raw, _ := e2.runTool("feedstock_search_projects", baseArgs)
		if !out.IsError || out.ToolError["code"] != CodeCenterUnreachable {
			t.Fatalf("got %s", raw)
		}
		if rid, _ := out.ToolError["request_id"].(string); !validRequestID(rid) {
			t.Fatalf("request_id = %q", rid)
		}
	})

	t.Run("response request id overrides and is used for result", func(t *testing.T) {
		e.onCenter("/api/v1/search", func(w http.ResponseWriter, r *http.Request) {
			page := minimalSearchPage()
			body, _ := json.Marshal(page)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Request-Id", "req-custom-0001")
			w.WriteHeader(200)
			_, _ = w.Write(body)
		})
		out, raw, _ := e.runTool("feedstock_search_projects", baseArgs)
		if out.IsError {
			t.Fatalf("unexpected error: %s", raw)
		}
		if out.Structured["request_id"] != "req-custom-0001" {
			t.Fatalf("request_id = %v", out.Structured["request_id"])
		}
		reqs := e.centerRequests()
		last := reqs[len(reqs)-1]
		if last.Header.Get("X-Request-Id") == "req-custom-0001" {
			t.Fatalf("outgoing request used response-provided ID")
		}
		if !validRequestID(last.Header.Get("X-Request-Id")) {
			t.Fatalf("outgoing X-Request-Id invalid: %q", last.Header.Get("X-Request-Id"))
		}
	})

	t.Run("center auth error passes through as tool error", func(t *testing.T) {
		e.onCenter("/api/v1/search", func(w http.ResponseWriter, r *http.Request) {
			writeProblemResponse(w, r, http.StatusUnauthorized, "auth.token_invalid", "The access token is invalid.", "")
		})
		out, raw, _ := e.runTool("feedstock_search_projects", baseArgs)
		if !out.IsError || out.ToolError["code"] != "auth.token_invalid" {
			t.Fatalf("got %s", raw)
		}
	})
}

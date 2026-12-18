package mcp

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func grantFromExample(t *testing.T) map[string]any {
	t.Helper()
	example := exampleStructured(t, "request_access.result.json")
	raw, _ := json.Marshal(example)
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc, "schema_version")
	delete(doc, "request_id")
	return doc
}

func accessArgs() map[string]any {
	return map[string]any{
		"resource_type":   "file",
		"resource_id":     testFileID,
		"action":          "fetch_raw",
		"purpose":         "用于年度经营分析。",
		"expires_in_days": 30,
	}
}

func TestRequestAccessStdioSuccess(t *testing.T) {
	e := newTestEnv(t)
	example := exampleStructured(t, "request_access.result.json")
	grantDoc := grantFromExample(t)
	grantDoc["extra_top"] = "drop"
	grantDoc["resources"].([]any)[0].(map[string]any)["extra_resource"] = "drop"
	grantDoc["subject"].(map[string]any)["extra_subject"] = "drop"
	e.onCenter("/api/v1/grants/create", func(w http.ResponseWriter, r *http.Request) {
		writeJSONResponse(w, r, http.StatusCreated, grantDoc)
	})

	out, raw, stderr := e.runTool("feedstock_request_access", accessArgs())
	if out.IsError {
		t.Fatalf("unexpected error: %v (%s)", out.ToolError, raw)
	}
	rid, _ := out.Structured["request_id"].(string)
	if !validRequestID(rid) || rid[14] != '4' {
		t.Fatalf("request_id = %q", rid)
	}
	want := withRequestID(t, example, rid)
	if !reflect.DeepEqual(out.Structured, want) {
		t.Fatalf("request_access output mismatch:\n got: %s\nwant: %s", mustJSON(t, out.Structured), mustJSON(t, want))
	}
	reqs := e.centerRequests()
	if len(reqs) != 2 {
		t.Fatalf("center requests = %d, want 2 (auth/me + grants/create)", len(reqs))
	}
	// 1) /auth/me：当前用户身份；无请求体。
	meg := reqs[0]
	if meg.Path != "/api/v1/auth/me" || meg.Method != http.MethodPost {
		t.Fatalf("first request = %s %s", meg.Method, meg.Path)
	}
	if meg.Header.Get("Authorization") != "Bearer "+e.pat {
		t.Fatalf("auth/me Authorization wrong")
	}
	if len(meg.Body) != 0 {
		t.Fatalf("auth/me must not send a body")
	}
	if meg.Header.Get("X-Request-Id") != rid {
		t.Fatalf("auth/me X-Request-Id = %q, result = %q", meg.Header.Get("X-Request-Id"), rid)
	}
	// 2) /grants/create：受益人固定当前用户、资源恰 1 项、仅 view/fetch_raw。
	gr := reqs[1]
	if gr.Path != "/api/v1/grants/create" || gr.Method != http.MethodPost {
		t.Fatalf("second request = %s %s", gr.Method, gr.Path)
	}
	if gr.Header.Get("Authorization") != "Bearer "+e.pat {
		t.Fatalf("grants Authorization wrong")
	}
	if gr.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("grants Content-Type = %q", gr.Header.Get("Content-Type"))
	}
	if gr.Header.Get("Accept") != "application/json" {
		t.Fatalf("grants Accept = %q", gr.Header.Get("Accept"))
	}
	if gr.Header.Get("X-Request-Id") != rid {
		t.Fatalf("grants X-Request-Id = %q, result = %q", gr.Header.Get("X-Request-Id"), rid)
	}
	var body map[string]any
	if err := json.Unmarshal(gr.Body, &body); err != nil {
		t.Fatalf("grant body JSON: %v", err)
	}
	wantBody := map[string]any{
		"resources":       []any{map[string]any{"type": "file", "id": testFileID}},
		"subject":         map[string]any{"type": "user", "id": testUserID},
		"action":          "fetch_raw",
		"purpose":         "用于年度经营分析。",
		"expires_in_days": float64(30),
	}
	if !reflect.DeepEqual(body, wantBody) {
		t.Fatalf("grant body mismatch:\n got: %s\nwant: %s", mustJSON(t, body), mustJSON(t, wantBody))
	}
	// 不发送 manage_grants / 他人身份 / 自负字段。
	for _, forbidden := range []string{"manage_grants", "subject_id", "user_id", "actor", "role"} {
		if strings.Contains(string(gr.Body), `"`+forbidden+`"`) {
			t.Errorf("grant body contains forbidden field %q", forbidden)
		}
	}
	if strings.Contains(raw, e.pat) || strings.Contains(stderr, e.pat) {
		t.Fatalf("PAT leaked")
	}
	// purpose 属于 Grant 可见字段（outputSchema 允许），但不得进入日志。
	if strings.Contains(stderr, "用于年度经营分析。") {
		t.Fatalf("purpose leaked to stderr")
	}
}

func TestRequestAccessRequestVariants(t *testing.T) {
	e := newTestEnv(t)
	makeGrant := func(rt, rid, action string, expires bool) map[string]any {
		doc := map[string]any{
			"grant_id":   "4d5e6f70-8a9b-4c1d-9e2f-3a4b5c6d7e8f",
			"resources":  []any{map[string]any{"type": rt, "id": rid}},
			"subject":    map[string]any{"type": "user", "id": testUserID},
			"action":     action,
			"state":      "pending",
			"purpose":    "used for testing",
			"created_at": "2026-12-18T09:10:00Z",
		}
		if expires {
			doc["expires_at"] = "2026-12-25T09:10:00Z"
		}
		return doc
	}
	var gotBody map[string]any
	e.onCenter("/api/v1/grants/create", func(w http.ResponseWriter, r *http.Request) {
		gotBody = nil
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		writeJSONResponse(w, r, http.StatusCreated, makeGrant("project", testProjID, "view", false))
	})
	out, raw, _ := e.runTool("feedstock_request_access", map[string]any{
		"resource_type": "project",
		"resource_id":   strings.ToUpper(testProjID),
		"action":        "view",
		"purpose":       " 用于测试项目申请 ",
	})
	if out.IsError {
		t.Fatalf("unexpected error: %s", raw)
	}
	if out.Structured["action"] != "view" || out.Structured["state"] != "pending" {
		t.Fatalf("output = %v", out.Structured)
	}
	if _, has := out.Structured["expires_at"]; has {
		t.Fatalf("expires_at should be absent when center omits it")
	}
	if _, has := gotBody["expires_in_days"]; has {
		t.Fatalf("expires_in_days must be omitted when caller omits it: %v", gotBody)
	}
	res := gotBody["resources"].([]any)[0].(map[string]any)
	if res["id"] != testProjID || res["type"] != "project" {
		t.Fatalf("resource mapping = %v", res)
	}
	// purpose 原样发送（仅校验去空白后非空）。
	if gotBody["purpose"] != " 用于测试项目申请 " {
		t.Fatalf("purpose = %q", gotBody["purpose"])
	}
	// 显式 expires_in_days 时发送。
	e.onCenter("/api/v1/grants/create", func(w http.ResponseWriter, r *http.Request) {
		gotBody = nil
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		writeJSONResponse(w, r, http.StatusCreated, makeGrant("project", testProjID, "view", true))
	})
	out, raw, _ = e.runTool("feedstock_request_access", map[string]any{
		"resource_type":   "project",
		"resource_id":     testProjID,
		"action":          "view",
		"purpose":         "p",
		"expires_in_days": 3650,
	})
	if out.IsError {
		t.Fatalf("unexpected error: %s", raw)
	}
	if gotBody["expires_in_days"] != float64(3650) {
		t.Fatalf("expires_in_days = %v", gotBody["expires_in_days"])
	}
	if out.Structured["expires_at"] != "2026-12-25T09:10:00Z" {
		t.Fatalf("expires_at not preserved: %v", out.Structured["expires_at"])
	}
}

func TestRequestAccessUsesResponseRequestID(t *testing.T) {
	e := newTestEnv(t)
	e.onCenter("/api/v1/auth/me", func(w http.ResponseWriter, r *http.Request) {
		body, _ := json.Marshal(map[string]any{"user_id": testUserID, "username": "tester", "display_name": "测试用户", "enabled": true, "is_admin": false, "created_at": "2026-12-18T00:00:00Z"})
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "req-auth-me-1")
		w.WriteHeader(200)
		_, _ = w.Write(body)
	})
	grantDoc := grantFromExample(t)
	e.onCenter("/api/v1/grants/create", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Request-Id"); got != "req-auth-me-1" {
			t.Errorf("grants X-Request-Id = %q, want propagated req-auth-me-1", got)
		}
		body, _ := json.Marshal(grantDoc)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "req-grant-2")
		w.WriteHeader(201)
		_, _ = w.Write(body)
	})
	out, raw, _ := e.runTool("feedstock_request_access", accessArgs())
	if out.IsError {
		t.Fatalf("unexpected error: %s", raw)
	}
	if out.Structured["request_id"] != "req-grant-2" {
		t.Fatalf("request_id = %v, want response-provided req-grant-2", out.Structured["request_id"])
	}
}

func TestRequestAccessInvalidArguments(t *testing.T) {
	e := newTestEnv(t)
	e.onCenter("/api/v1/grants/create", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("center must not be called for invalid arguments")
	})
	purpose1025, _ := json.Marshal(strings.Repeat("p", 1025))
	cases := []struct {
		name    string
		rawArgs string
		want    string
	}{
		{"missing all", `{}`, "invalid arguments: resource_type: required; resource_id: required; action: required; purpose: required"},
		{"manage_grants action", `{"resource_type":"file","resource_id":"` + testFileID + `","action":"manage_grants","purpose":"p"}`, `action: must be one of ["view","fetch_raw"]`},
		{"bad resource type", `{"resource_type":"group","resource_id":"` + testFileID + `","action":"view","purpose":"p"}`, `resource_type: must be one of ["project","file"]`},
		{"zero resource", `{"resource_type":"file","resource_id":"00000000-0000-0000-0000-000000000000","action":"view","purpose":"p"}`, "resource_id: invalid UUID"},
		{"bad resource", `{"resource_type":"file","resource_id":"bad","action":"view","purpose":"p"}`, "resource_id: invalid UUID"},
		{"manage_grants flag", `{"resource_type":"file","resource_id":"` + testFileID + `","action":"view","purpose":"p","manage_grants":true}`, "manage_grants: unknown argument"},
		{"subject self-report", `{"resource_type":"file","resource_id":"` + testFileID + `","action":"view","purpose":"p","subject":{"type":"user","id":"` + testOwner + `"}}`, "subject: unknown argument"},
		{"user_id self-report", `{"resource_type":"file","resource_id":"` + testFileID + `","action":"view","purpose":"p","user_id":"` + testOwner + `"}`, "user_id: unknown argument"},
		{"role self-report", `{"resource_type":"file","resource_id":"` + testFileID + `","action":"view","purpose":"p","role":"admin"}`, "role: unknown argument"},
		{"blank purpose", `{"resource_type":"file","resource_id":"` + testFileID + `","action":"view","purpose":"   "}`, "purpose: must not be blank"},
		{"empty purpose", `{"resource_type":"file","resource_id":"` + testFileID + `","action":"view","purpose":""}`, "purpose: must be at least 1 characters"},
		{"purpose too long", `{"resource_type":"file","resource_id":"` + testFileID + `","action":"view","purpose":` + string(purpose1025) + `}`, "purpose: must be at most 1024 characters"},
		{"expires 0", `{"resource_type":"file","resource_id":"` + testFileID + `","action":"view","purpose":"p","expires_in_days":0}`, "expires_in_days: must be >= 1"},
		{"expires 3651", `{"resource_type":"file","resource_id":"` + testFileID + `","action":"view","purpose":"p","expires_in_days":3651}`, "expires_in_days: must be <= 3650"},
		{"expires fraction", `{"resource_type":"file","resource_id":"` + testFileID + `","action":"view","purpose":"p","expires_in_days":1.5}`, "expires_in_days: must be an integer"},
		{"purpose wrong type", `{"resource_type":"file","resource_id":"` + testFileID + `","action":"view","purpose":5}`, "purpose: must be a string"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e.resetRequests()
			out, raw, _ := e.runToolRaw("feedstock_request_access", tc.rawArgs)
			if !out.IsError || out.ToolError["code"] != CodeInvalidArguments {
				t.Fatalf("got %s", raw)
			}
			want := tc.want
			if !strings.HasPrefix(want, "invalid arguments: ") {
				want = "invalid arguments: " + want
			}
			if out.ToolError["message"] != want {
				t.Fatalf("message = %q, want %q", out.ToolError["message"], want)
			}
			if len(e.centerRequests()) != 0 {
				t.Fatalf("center called for invalid arguments")
			}
		})
	}
}

func TestRequestAccessCenterErrors(t *testing.T) {
	e := newTestEnv(t)

	t.Run("auth me problem stops before grants", func(t *testing.T) {
		e.resetRequests()
		e.onCenter("/api/v1/auth/me", func(w http.ResponseWriter, r *http.Request) {
			writeProblemResponse(w, r, http.StatusUnauthorized, "auth.token_invalid", "The access token is invalid.", "req-auth-401")
		})
		out, raw, _ := e.runTool("feedstock_request_access", accessArgs())
		if !out.IsError || out.ToolError["code"] != "auth.token_invalid" || out.ToolError["request_id"] != "req-auth-401" {
			t.Fatalf("got %s", raw)
		}
		for _, r := range e.centerRequests() {
			if r.Path == "/api/v1/grants/create" {
				t.Fatalf("grants/create called after auth/me failure")
			}
		}
	})

	t.Run("auth me invalid user id", func(t *testing.T) {
		e.resetRequests()
		e.onCenter("/api/v1/auth/me", func(w http.ResponseWriter, r *http.Request) {
			writeJSONResponse(w, r, http.StatusOK, map[string]any{"username": "tester"})
		})
		out, raw, _ := e.runTool("feedstock_request_access", accessArgs())
		if !out.IsError || out.ToolError["code"] != CodeCenterInvalidResponse {
			t.Fatalf("got %s", raw)
		}
		for _, r := range e.centerRequests() {
			if r.Path == "/api/v1/grants/create" {
				t.Fatalf("grants/create called with invalid user")
			}
		}
	})

	t.Run("grants problem passthrough", func(t *testing.T) {
		e.resetRequests()
		e.onCenter("/api/v1/auth/me", e.defaultAuthMe)
		e.onCenter("/api/v1/grants/create", func(w http.ResponseWriter, r *http.Request) {
			writeProblemResponse(w, r, http.StatusUnprocessableEntity, "validation.failed", "The resource owner cannot request access to their own resource.", "req-grant-422")
		})
		out, raw, _ := e.runTool("feedstock_request_access", accessArgs())
		if !out.IsError || out.ToolError["code"] != "validation.failed" || out.ToolError["request_id"] != "req-grant-422" {
			t.Fatalf("got %s", raw)
		}
		if out.ToolError["message"] != "The resource owner cannot request access to their own resource." {
			t.Fatalf("message = %v", out.ToolError["message"])
		}
	})

	t.Run("grant mismatches are invalid responses", func(t *testing.T) {
		e.onCenter("/api/v1/auth/me", e.defaultAuthMe)
		mutations := []struct {
			name string
			fn   func(m map[string]any)
		}{
			{"subject other", func(m map[string]any) {
				m["subject"].(map[string]any)["id"] = testOwner
			}},
			{"subject group", func(m map[string]any) {
				m["subject"].(map[string]any)["type"] = "group"
			}},
			{"resource other", func(m map[string]any) {
				m["resources"].([]any)[0].(map[string]any)["id"] = testProjID
			}},
			{"resource type other", func(m map[string]any) {
				m["resources"].([]any)[0].(map[string]any)["type"] = "project"
			}},
			{"two resources", func(m map[string]any) {
				m["resources"] = append(m["resources"].([]any), map[string]any{"type": "file", "id": testFileID})
			}},
			{"action mismatch", func(m map[string]any) {
				m["action"] = "view"
			}},
			{"action manage_grants", func(m map[string]any) {
				m["action"] = "manage_grants"
			}},
			{"state invalid", func(m map[string]any) {
				m["state"] = "weird"
			}},
			{"missing grant_id", func(m map[string]any) {
				delete(m, "grant_id")
			}},
			{"empty purpose", func(m map[string]any) {
				m["purpose"] = ""
			}},
			{"bad created_at", func(m map[string]any) {
				m["created_at"] = "yesterday"
			}},
			{"bad decided_by", func(m map[string]any) {
				m["decided_by"] = map[string]any{"user_id": "bad", "display_name": "x"}
			}},
		}
		for _, tc := range mutations {
			t.Run(tc.name, func(t *testing.T) {
				doc := grantFromExample(t)
				tc.fn(doc)
				e.onCenter("/api/v1/grants/create", func(w http.ResponseWriter, r *http.Request) {
					writeJSONResponse(w, r, http.StatusCreated, doc)
				})
				out, raw, _ := e.runTool("feedstock_request_access", accessArgs())
				if !out.IsError || out.ToolError["code"] != CodeCenterInvalidResponse {
					t.Fatalf("got %s", raw)
				}
			})
		}
	})

	t.Run("unreachable", func(t *testing.T) {
		e2 := newTestEnv(t)
		e2.centerURL = "https://127.0.0.1:1"
		out, raw, _ := e2.runTool("feedstock_request_access", accessArgs())
		if !out.IsError || out.ToolError["code"] != CodeCenterUnreachable {
			t.Fatalf("got %s", raw)
		}
	})
}

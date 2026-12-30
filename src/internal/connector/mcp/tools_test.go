package mcp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	return data
}

func jsonCenterResponse(t *testing.T, status int, value any, xRequestID string) *CenterResponse {
	t.Helper()
	return &CenterResponse{
		Status:      status,
		Body:        mustJSON(t, value),
		ContentType: "application/json",
		XRequestID:  xRequestID,
	}
}

func problemCenterResponse(t *testing.T, status int, code, title, detail, problemRequestID, xRequestID string) *CenterResponse {
	t.Helper()
	body := map[string]any{
		"type":       "urn:feedstock:error:" + code,
		"title":      title,
		"status":     float64(status),
		"code":       code,
		"request_id": problemRequestID,
	}
	if detail != "" {
		body["detail"] = detail
	}
	return &CenterResponse{
		Status:      status,
		Body:        mustJSON(t, body),
		ContentType: "application/problem+json",
		XRequestID:  xRequestID,
	}
}

func fixtureMatchedFile(extra map[string]any) map[string]any {
	file := map[string]any{
		"file_id":         testFileID,
		"path":            "reports/2026/annual-report.md",
		"summary":         "2026 年度经营分析报告（示例摘要）。",
		"content_hash":    testHash,
		"classification":  "L1",
		"discoverability": "public",
		"access_status":   "direct",
		"updated_at":      testUpdatedAt,
		"matched_by":      "keyword",
	}
	for key, value := range extra {
		file[key] = value
	}
	return file
}

func fixtureProjectCard(extra map[string]any) map[string]any {
	card := map[string]any{
		"project_id":                 testProjectID,
		"connector_id":               testConnectorID,
		"connector_online":           true,
		"project_name":               "2026 年度经营分析",
		"project_summary":            "年度经营分析相关的报告、明细与会议材料。",
		"tags":                       []any{"年度报告", "财务"},
		"project_max_classification": "L1",
		"owner":                      map[string]any{"user_id": testUserID, "display_name": "数据所有者"},
		"updated_at":                 testUpdatedAt,
		"matched_files":              []any{fixtureMatchedFile(nil)},
		"access_summary":             "direct",
	}
	for key, value := range extra {
		card[key] = value
	}
	return card
}

func fixtureSearchPage(items []any, extra map[string]any) map[string]any {
	if items == nil {
		items = []any{}
	}
	page := map[string]any{
		"schema_version": "1",
		"items":          items,
		"page":           float64(1),
		"page_size":      float64(10),
		"total":          float64(len(items)),
	}
	for key, value := range extra {
		page[key] = value
	}
	return page
}

func fixtureFile(extra map[string]any) map[string]any {
	file := map[string]any{
		"file_id":         testFileID,
		"path":            "reports/2026/annual-report.md",
		"summary":         "2026 年度经营分析报告（示例摘要）。",
		"content_hash":    testHash,
		"classification":  "L1",
		"discoverability": "public",
		"access_status":   "direct",
		"updated_at":      testUpdatedAt,
	}
	for key, value := range extra {
		file[key] = value
	}
	return file
}

func fixtureProjectDetail(extra map[string]any) map[string]any {
	detail := map[string]any{
		"project_id":                 testProjectID,
		"connector_id":               testConnectorID,
		"project_name":               "2026 年度经营分析",
		"project_summary":            "年度经营分析相关的报告、明细与会议材料。",
		"tags":                       []any{"年度报告", "财务"},
		"project_max_classification": "L1",
		"owner":                      map[string]any{"user_id": testUserID, "display_name": "数据所有者"},
		"discoverability":            "public",
		"updated_at":                 testUpdatedAt,
		"connector_online":           true,
		"files":                      []any{fixtureFile(nil)},
	}
	for key, value := range extra {
		detail[key] = value
	}
	return detail
}

func fixtureGrant(resourceType, resourceID, subjectID, action, purpose string, extra map[string]any) map[string]any {
	grant := map[string]any{
		"grant_id":   testGrantID,
		"resources":  []any{map[string]any{"type": resourceType, "id": resourceID}},
		"subject":    map[string]any{"type": "user", "id": subjectID},
		"action":     action,
		"state":      "pending",
		"purpose":    purpose,
		"created_at": testUpdatedAt,
		"expires_at": testExpiresAt,
	}
	for key, value := range extra {
		grant[key] = value
	}
	return grant
}

func assertEqualJSON(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		gotJSON, _ := json.MarshalIndent(got, "", "  ")
		wantJSON, _ := json.MarshalIndent(want, "", "  ")
		t.Fatalf("JSON mismatch:\ngot:\n%s\nwant:\n%s", gotJSON, wantJSON)
	}
}

func (e *testEnv) echoSearchRoute(page map[string]any) {
	e.center.route("/api/v1/search", func(record recordedCenterRequest) (*CenterResponse, error) {
		return jsonCenterResponse(e.t, 200, page, record.RequestID), nil
	})
}

func TestSearchMapsFiltersAndPagination(t *testing.T) {
	env := newTestEnv(t)
	page := fixtureSearchPage([]any{fixtureProjectCard(nil)}, nil)
	env.echoSearchRoute(page)

	qMarker := "季度 回款 UNIQUE-Q-MARKER-91"
	args := map[string]any{
		"q":              "  " + qMarker + "  ",
		"search_mode":    "semantic",
		"connector_id":   strings.ToUpper(testConnectorID),
		"tags":           []any{"财务", "年度报告", "财务", "  保留空格  "},
		"classification": "L2",
		"project_name":   "2026 年度经营分析",
		"path":           "reports/2026",
		"updated_from":   "2026-12-18T16:30:00+08:00",
		"updated_to":     "2026-12-18T17:00:00.123456789+08:00",
		"access_status":  "granted",
		"top_k":          float64(5),
		"page":           float64(1),
	}
	rec := env.callTool("feedstock_search_projects", args)
	structured := toolSuccess(t, rec)
	transportRID := headerOf(rec, "X-Request-Id")
	if structured["request_id"] != transportRID {
		t.Fatalf("search request_id: got %v, want transport id %s", structured["request_id"], transportRID)
	}

	calls := env.center.requestsFor("/api/v1/search")
	if len(calls) != 1 {
		t.Fatalf("search center calls: got %d, want 1", len(calls))
	}
	call := calls[0]
	if call.PAT != testPAT {
		t.Fatalf("search PAT: got %q", call.PAT)
	}
	if call.RequestID != transportRID {
		t.Fatalf("search X-Request-Id: got %q, want %q", call.RequestID, transportRID)
	}
	if len(call.BodyRaw) != 0 {
		t.Fatalf("search must send no request body, got %s", call.BodyRaw)
	}
	query := call.Query
	if got := query.Get("q"); got != qMarker {
		t.Fatalf("q: got %q, want %q", got, qMarker)
	}
	if got := query.Get("search_mode"); got != "semantic" {
		t.Fatalf("search_mode: got %q", got)
	}
	if got := query.Get("connector_id"); got != testConnectorID {
		t.Fatalf("connector_id: got %q, want lowercase %q", got, testConnectorID)
	}
	if got := query["tag"]; !reflect.DeepEqual(got, []string{"财务", "年度报告", "  保留空格  "}) {
		t.Fatalf("tags: got %v", got)
	}
	if got := query.Get("classification"); got != "L2" {
		t.Fatalf("classification: got %q", got)
	}
	if got := query.Get("project_name"); got != "2026 年度经营分析" {
		t.Fatalf("project_name: got %q", got)
	}
	if got := query.Get("path"); got != "reports/2026" {
		t.Fatalf("path: got %q", got)
	}
	if got := query.Get("updated_from"); got != "2026-12-18T08:30:00Z" {
		t.Fatalf("updated_from: got %q", got)
	}
	if got := query.Get("updated_to"); got != "2026-12-18T09:00:00.123456789Z" {
		t.Fatalf("updated_to: got %q", got)
	}
	if got := query.Get("access_status"); got != "granted" {
		t.Fatalf("access_status: got %q", got)
	}
	if got := query.Get("top_k"); got != "5" {
		t.Fatalf("top_k: got %q", got)
	}
	if query.Get("page") != "" || query.Get("page_size") != "" {
		t.Fatalf("page=1 must not send page/page_size: %v", query)
	}

	// Page 2 maps to page + page_size and no top_k.
	env.reset()
	toolSuccess(t, env.callTool("feedstock_search_projects", map[string]any{"q": "x", "top_k": float64(7), "page": float64(2)}))
	q2 := env.center.requestsFor("/api/v1/search")[0].Query
	if q2.Get("page") != "2" || q2.Get("page_size") != "7" || q2.Get("top_k") != "" {
		t.Fatalf("page 2 query: %v", q2)
	}

	// Defaults: only top_k=10; no q/search_mode when q is omitted or blank.
	env.reset()
	toolSuccess(t, env.callTool("feedstock_search_projects", map[string]any{}))
	q3 := env.center.requestsFor("/api/v1/search")[0].Query
	if len(q3) != 1 || q3.Get("top_k") != "10" {
		t.Fatalf("default query: %v", q3)
	}
	env.reset()
	toolSuccess(t, env.callTool("feedstock_search_projects", map[string]any{"q": "   ", "search_mode": "semantic", "page": float64(1)}))
	q4 := env.center.requestsFor("/api/v1/search")[0].Query
	if len(q4) != 1 || q4.Get("top_k") != "10" {
		t.Fatalf("blank q query: %v", q4)
	}

	// q active: default search_mode=hybrid; explicit page=1 maps to top_k.
	env.reset()
	toolSuccess(t, env.callTool("feedstock_search_projects", map[string]any{"q": "收入", "top_k": float64(3), "page": float64(1)}))
	q5 := env.center.requestsFor("/api/v1/search")[0].Query
	if q5.Get("q") != "收入" || q5.Get("search_mode") != "hybrid" || q5.Get("top_k") != "3" || q5.Get("page") != "" {
		t.Fatalf("q active query: %v", q5)
	}

	// Integer-valued JSON numbers (5.0) are accepted; tags empty is allowed; negative offsets normalize.
	env.reset()
	rawPayload := `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"feedstock_search_projects","arguments":{"q":"x","top_k":5.0,"page":2.0,"tags":[],"connector_id":"` + testConnectorID + `","updated_from":"2026-12-17T23:00:00-02:00"}}}`
	toolSuccess(t, env.postRaw([]byte(rawPayload)))
	q6 := env.center.requestsFor("/api/v1/search")[0].Query
	if q6.Get("page") != "2" || q6.Get("page_size") != "5" || q6.Get("top_k") != "" || q6.Get("updated_from") != "2026-12-18T01:00:00Z" || q6.Get("tag") != "" || q6.Get("connector_id") != testConnectorID {
		t.Fatalf("raw numeric query: %v", q6)
	}

	// Query text is never echoed into results or logs.
	if blob := mustJSON(t, structured); strings.Contains(string(blob), "UNIQUE-Q-MARKER-91") {
		t.Fatalf("query marker leaked into result")
	}
	if strings.Contains(env.logs.String(), "UNIQUE-Q-MARKER-91") {
		t.Fatalf("query marker leaked into logs")
	}
}

func TestSearchProjectionAndProvenance(t *testing.T) {
	env := newTestEnv(t)
	env.center.route("/api/v1/search", func(record recordedCenterRequest) (*CenterResponse, error) {
		page := fixtureSearchPage([]any{
			fixtureProjectCard(map[string]any{
				"matched_files": []any{fixtureMatchedFile(map[string]any{
					"rrf_score":     0.87,
					"internal_rank": float64(1),
				})},
				"internal_debug": "must-not-leak-card",
				"rrf_k":          float64(60),
				"candidate_k":    float64(50),
			}),
		}, map[string]any{"internal_page_debug": "must-not-leak-page"})
		return jsonCenterResponse(t, 200, page, record.RequestID), nil
	})
	rec := env.callTool("feedstock_search_projects", map[string]any{"q": "年度报告"})
	structured := toolSuccess(t, rec)
	rid := structured["request_id"]
	expected := fixtureSearchPage([]any{fixtureProjectCard(nil)}, nil)
	expected["request_id"] = rid
	assertEqualJSON(t, structured, expected)

	item := asMap(t, asSlice(t, structured["items"], "items")[0], "item")
	if item["connector_id"] != testConnectorID || item["connector_online"] != true || item["project_max_classification"] != "L1" || item["updated_at"] != testUpdatedAt || item["access_summary"] != "direct" {
		t.Fatalf("project provenance fields missing: %v", item)
	}
	file := asMap(t, asSlice(t, item["matched_files"], "matched_files")[0], "file")
	if file["file_id"] != testFileID || file["path"] != "reports/2026/annual-report.md" || file["content_hash"] != testHash || file["classification"] != "L1" || file["discoverability"] != "public" || file["access_status"] != "direct" || file["updated_at"] != testUpdatedAt || file["matched_by"] != "keyword" {
		t.Fatalf("file provenance fields missing: %v", file)
	}
	blob := string(mustJSON(t, structured))
	for _, leaked := range []string{"must-not-leak-card", "must-not-leak-page", "internal_debug", "rrf_k", "candidate_k", "rrf_score", "internal_rank"} {
		if strings.Contains(blob, leaked) {
			t.Fatalf("undeclared center field leaked: %s", leaked)
		}
	}

	// Browsing without q: empty matched_files and no matched_by; project-level provenance kept.
	env.center.route("/api/v1/search", func(record recordedCenterRequest) (*CenterResponse, error) {
		return jsonCenterResponse(t, 200, fixtureSearchPage([]any{fixtureProjectCard(map[string]any{"matched_files": []any{}})}, nil), record.RequestID), nil
	})
	browse := toolSuccess(t, env.callTool("feedstock_search_projects", map[string]any{}))
	item = asMap(t, asSlice(t, browse["items"], "items")[0], "item")
	if matched, ok := item["matched_files"].([]any); !ok || len(matched) != 0 {
		t.Fatalf("browse matched_files should be empty array, got %v", item["matched_files"])
	}
	if strings.Contains(string(mustJSON(t, browse)), "matched_by") {
		t.Fatalf("browse must not contain matched_by")
	}
	if item["connector_id"] != testConnectorID {
		t.Fatalf("browse must keep connector_id")
	}
}

func TestSearchInvalidArguments(t *testing.T) {
	env := newTestEnv(t)
	tags129 := make([]any, 129)
	for i := range tags129 {
		tags129[i] = "t"
	}
	cases := []struct {
		label   string
		args    map[string]any
		message string
	}{
		{"rrf_k", map[string]any{"q": "x", "rrf_k": float64(7)}, "invalid arguments: rrf_k: unknown argument"},
		{"candidate_k", map[string]any{"candidate_k": float64(10)}, "invalid arguments: candidate_k: unknown argument"},
		{"semantic_min_score", map[string]any{"semantic_min_score": 0.5}, "invalid arguments: semantic_min_score: unknown argument"},
		{"metadata_min_score", map[string]any{"metadata_min_score": 0.5}, "invalid arguments: metadata_min_score: unknown argument"},
		{"lexical_weight", map[string]any{"lexical_weight": float64(1)}, "invalid arguments: lexical_weight: unknown argument"},
		{"metadata_weight", map[string]any{"metadata_weight": float64(1)}, "invalid arguments: metadata_weight: unknown argument"},
		{"semantic_weight", map[string]any{"semantic_weight": float64(1)}, "invalid arguments: semantic_weight: unknown argument"},
		{"page_size", map[string]any{"page_size": float64(20)}, "invalid arguments: page_size: unknown argument"},
		{"role", map[string]any{"role": "admin"}, "invalid arguments: role: unknown argument"},
		{"permissions", map[string]any{"permissions": []any{"manage_grants"}}, "invalid arguments: permissions: unknown argument"},
		{"user_id", map[string]any{"user_id": testOtherUserID}, "invalid arguments: user_id: unknown argument"},
		{"actor", map[string]any{"actor": testOtherUserID}, "invalid arguments: actor: unknown argument"},
		{"subject", map[string]any{"subject": map[string]any{"type": "user", "id": testOtherUserID}}, "invalid arguments: subject: unknown argument"},
		{"owner", map[string]any{"owner": testOtherUserID}, "invalid arguments: owner: unknown argument"},
		{"manage_grants", map[string]any{"manage_grants": true}, "invalid arguments: manage_grants: unknown argument"},
		{"top_k low", map[string]any{"top_k": float64(0)}, "invalid arguments: top_k: must be >= 1"},
		{"top_k high", map[string]any{"top_k": float64(201)}, "invalid arguments: top_k: must be <= 200"},
		{"top_k string", map[string]any{"top_k": "5"}, "invalid arguments: top_k: must be an integer"},
		{"top_k bool", map[string]any{"top_k": true}, "invalid arguments: top_k: must be an integer"},
		{"top_k fraction", map[string]any{"top_k": 1.5}, "invalid arguments: top_k: must be an integer"},
		{"page low", map[string]any{"page": float64(0)}, "invalid arguments: page: must be >= 1"},
		{"page negative", map[string]any{"page": float64(-1)}, "invalid arguments: page: must be >= 1"},
		{"page overflow", map[string]any{"page": 1e20}, "invalid arguments: page: must be an integer"},
		{"q too long", map[string]any{"q": strings.Repeat("q", 2049)}, "invalid arguments: q: must be at most 2048 characters"},
		{"q null", map[string]any{"q": nil}, "invalid arguments: q: must be a string"},
		{"tags wrong type", map[string]any{"tags": "a"}, "invalid arguments: tags: must be an array"},
		{"tags too many", map[string]any{"tags": tags129}, "invalid arguments: tags: must contain at most 128 items"},
		{"tag too long", map[string]any{"tags": []any{strings.Repeat("t", 65)}}, "invalid arguments: tags[0]: must be at most 64 characters"},
		{"tag empty", map[string]any{"tags": []any{""}}, "invalid arguments: tags[0]: must be at least 1 characters"},
		{"tag NUL", map[string]any{"tags": []any{"a\x00b"}}, "invalid arguments: tags[0]: must not contain NUL"},
		{"tag NUL second", map[string]any{"tags": []any{"ok", "a\x00b"}}, "invalid arguments: tags[1]: must not contain NUL"},
		{"connector bad", map[string]any{"connector_id": "bad"}, "invalid arguments: connector_id: invalid UUID"},
		{"connector zero", map[string]any{"connector_id": zeroUUID}, "invalid arguments: connector_id: invalid UUID"},
		{"classification", map[string]any{"classification": "L3"}, `invalid arguments: classification: must be one of ["L1","L2"]`},
		{"search_mode", map[string]any{"search_mode": "fuzzy"}, `invalid arguments: search_mode: must be one of ["hybrid","keyword","semantic"]`},
		{"access_status", map[string]any{"access_status": "nope"}, `invalid arguments: access_status: must be one of ["owner","direct","granted","pending","requestable"]`},
		{"updated_from format", map[string]any{"updated_from": "2026-12-18"}, "invalid arguments: updated_from: invalid date-time"},
		{"updated_from invalid date", map[string]any{"updated_from": "2026-13-01T00:00:00Z"}, "invalid arguments: updated_from: invalid date-time"},
		{"updated_to invalid date", map[string]any{"updated_to": "2026-02-30T00:00:00Z"}, "invalid arguments: updated_to: invalid date-time"},
		{"updated range", map[string]any{"updated_from": "2026-12-19T00:00:00Z", "updated_to": "2026-12-18T00:00:00Z"}, "invalid arguments: updated_from: must not be after updated_to"},
		{"project_name empty", map[string]any{"project_name": ""}, "invalid arguments: project_name: must be at least 1 characters"},
		{"path empty", map[string]any{"path": ""}, "invalid arguments: path: must be at least 1 characters"},
		{"multiple", map[string]any{"top_k": float64(0), "page": float64(0)}, "invalid arguments: page: must be >= 1; top_k: must be >= 1"},
	}
	for _, testCase := range cases {
		rec := env.callTool("feedstock_search_projects", testCase.args)
		err := expectToolError(t, rec, "mcp.invalid_arguments", testCase.message)
		if err["request_id"] != headerOf(rec, "X-Request-Id") {
			t.Fatalf("%s: invalid argument request_id should equal transport id", testCase.label)
		}
	}
	if calls := env.center.allRequests(); len(calls) != 0 {
		t.Fatalf("invalid arguments must not call the center, got %d calls", len(calls))
	}
	if strings.Contains(env.logs.String(), testPAT) {
		t.Fatalf("logs must not contain PAT")
	}
}

func TestSearchCenterErrors(t *testing.T) {
	env := newTestEnv(t)

	// Valid problem passthrough: code, safe detail and center request_id win; transport header stays local.
	env.center.route("/api/v1/search", func(record recordedCenterRequest) (*CenterResponse, error) {
		return problemCenterResponse(t, 403, "auth.password_change_required", "Password change required", "A password change is required before using this API.", "center-search-rid-001", ""), nil
	})
	rec := env.callTool("feedstock_search_projects", map[string]any{"q": "x"})
	transportRID := headerOf(rec, "X-Request-Id")
	err := expectToolError(t, rec, "auth.password_change_required", "A password change is required before using this API.")
	if err["request_id"] != "center-search-rid-001" {
		t.Fatalf("problem request_id: got %v", err["request_id"])
	}
	if transportRID == "center-search-rid-001" {
		t.Fatalf("transport X-Request-Id must stay local")
	}
	if got := env.center.requestsFor("/api/v1/search")[0].RequestID; got != transportRID {
		t.Fatalf("center X-Request-Id: got %q, want transport id %q", got, transportRID)
	}

	// Problem without detail falls back to title.
	env.center.route("/api/v1/search", func(record recordedCenterRequest) (*CenterResponse, error) {
		return problemCenterResponse(t, 500, "internal.error", "Internal error", "", record.RequestID, ""), nil
	})
	expectToolError(t, env.callTool("feedstock_search_projects", map[string]any{"q": "x"}), "internal.error", "Internal error")

	// Control characters are sanitized and messages truncated to 512 code points.
	env.center.route("/api/v1/search", func(record recordedCenterRequest) (*CenterResponse, error) {
		return problemCenterResponse(t, 422, "validation.failed", "Validation failed", "bad\x00detail\nwith\tcontrol "+strings.Repeat("x", 700), record.RequestID, ""), nil
	})
	rec = env.callTool("feedstock_search_projects", map[string]any{"q": "x"})
	sanitized := expectToolError(t, rec, "validation.failed", "")
	message, _ := sanitized["message"].(string)
	if strings.ContainsAny(message, "\x00\x01\x02\x03\x04\x05\x06\x07\x08\x09\x0a\x0b\x0c\x0d\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c\x1d\x1e\x1f\x7f") {
		t.Fatalf("sanitized message still contains control characters: %q", message)
	}
	if !strings.HasPrefix(message, "bad detail with control") {
		t.Fatalf("sanitized message prefix: %q", message)
	}
	if len([]rune(message)) > 512 {
		t.Fatalf("sanitized message too long: %d", len([]rune(message)))
	}

	// Non-problem 500 with internal trace → mcp.center_invalid_response; trace never leaks.
	trace := "UPSTREAM-TRACE-SECRET-9271"
	env.center.route("/api/v1/search", func(record recordedCenterRequest) (*CenterResponse, error) {
		return &CenterResponse{Status: 500, Body: []byte(trace), ContentType: "text/plain", XRequestID: "req-badresp-1"}, nil
	})
	rec = env.callTool("feedstock_search_projects", map[string]any{"q": "x"})
	nonProblem := expectToolError(t, rec, "mcp.center_invalid_response", "The center returned an invalid response.")
	if nonProblem["request_id"] != "req-badresp-1" {
		t.Fatalf("invalid response should prefer response X-Request-Id, got %v", nonProblem["request_id"])
	}
	if strings.Contains(rec.Body.String(), trace) || strings.Contains(env.logs.String(), trace) {
		t.Fatalf("trace leaked")
	}

	// Malformed problem request_id falls back to the response X-Request-Id, then the transport id.
	env.center.route("/api/v1/search", func(record recordedCenterRequest) (*CenterResponse, error) {
		return problemCenterResponse(t, 403, "access.denied", "Access denied", "The resource is not visible to the caller.", "bad request id with spaces", "req-header-valid-1"), nil
	})
	fallback := expectToolError(t, env.callTool("feedstock_search_projects", map[string]any{"q": "x"}), "access.denied", "The resource is not visible to the caller.")
	if fallback["request_id"] != "req-header-valid-1" {
		t.Fatalf("fallback request_id: got %v", fallback["request_id"])
	}
	env.center.route("/api/v1/search", func(record recordedCenterRequest) (*CenterResponse, error) {
		return problemCenterResponse(t, 403, "access.denied", "Access denied", "The resource is not visible to the caller.", "bad request id with spaces", "also bad"), nil
	})
	rec = env.callTool("feedstock_search_projects", map[string]any{"q": "x"})
	fallbackLocal := expectToolError(t, rec, "access.denied", "")
	if fallbackLocal["request_id"] != headerOf(rec, "X-Request-Id") {
		t.Fatalf("fallback to transport request_id failed: got %v", fallbackLocal["request_id"])
	}

	// Redirects are not followed.
	env.center.route("/api/v1/search", func(record recordedCenterRequest) (*CenterResponse, error) {
		return &CenterResponse{Status: 302, Body: nil, ContentType: "text/plain"}, nil
	})
	expectToolError(t, env.callTool("feedstock_search_projects", map[string]any{"q": "x"}), "mcp.center_invalid_response", "The center returned an invalid response.")

	// 200 with invalid JSON / unsupported schema_version / missing or invalid fields.
	invalidBodies := []*CenterResponse{
		{Status: 200, Body: []byte("{bad-json"), ContentType: "application/json"},
		jsonCenterResponse(t, 200, map[string]any{"schema_version": "2", "items": []any{}, "page": float64(1), "page_size": float64(10), "total": float64(0)}, ""),
		jsonCenterResponse(t, 200, map[string]any{"schema_version": "1", "items": []any{}, "page": float64(1), "page_size": float64(10)}, ""),
		jsonCenterResponse(t, 200, fixtureSearchPage([]any{map[string]any{"project_id": testProjectID}}, nil), ""),
		jsonCenterResponse(t, 200, fixtureSearchPage(nil, map[string]any{"page": float64(0)}), ""),
		{Status: 200, Body: []byte("[]"), ContentType: "application/json"},
	}
	for _, body := range invalidBodies {
		env.center.respond("/api/v1/search", body)
		expectToolError(t, env.callTool("feedstock_search_projects", map[string]any{"q": "x"}), "mcp.center_invalid_response", "The center returned an invalid response.")
	}

	// Unreachable center → mcp.center_unreachable without leaking the URL.
	env.center.route("/api/v1/search", func(recordedCenterRequest) (*CenterResponse, error) {
		return nil, centerTestError("dial tcp 127.0.0.1:9443: connection refused")
	})
	rec = env.callTool("feedstock_search_projects", map[string]any{"q": "x"})
	unreachable := expectToolError(t, rec, "mcp.center_unreachable", "The center service could not be reached.")
	if strings.Contains(rec.Body.String(), "9443") || strings.Contains(strings.ToLower(unreachable["message"].(string)), "127.0.0.1") {
		t.Fatalf("unreachable error must not leak URL details")
	}
	if !validRequestID(unreachable["request_id"].(string)) {
		t.Fatalf("unreachable request_id invalid")
	}
}

func TestGetProjectMappingAndErrors(t *testing.T) {
	env := newTestEnv(t)
	file1 := fixtureFile(map[string]any{"file_id": testFileID, "path": "reports/2026/annual-report.md", "classification": "L1", "access_status": "direct"})
	file2 := fixtureFile(map[string]any{
		"file_id": testOtherFileID, "path": "reports/2026/board-minutes.md", "classification": "L2",
		"discoverability": "restricted", "access_status": "pending", "content_hash": strings.Repeat("a", 64),
		"internal_file_note": "must-not-leak-file",
	})
	detail := fixtureProjectDetail(map[string]any{
		"files":                      []any{file1, file2},
		"discoverability":            "restricted",
		"project_max_classification": "L2",
		"connector_online":           false,
		"internal_project_note":      "must-not-leak-project",
		"grant_count":                float64(9),
	})
	env.center.route("/api/v1/projects/detail", func(record recordedCenterRequest) (*CenterResponse, error) {
		return jsonCenterResponse(t, 200, detail, record.RequestID), nil
	})
	rec := env.callTool("feedstock_get_project", map[string]any{"project_id": strings.ToUpper(testProjectID)})
	structured := toolSuccess(t, rec)
	expected := fixtureProjectDetail(map[string]any{
		"files":                      []any{fixtureFile(file1Base()), fixtureFile(file2Base())},
		"discoverability":            "restricted",
		"project_max_classification": "L2",
		"connector_online":           false,
	})
	expected["schema_version"] = "1"
	expected["request_id"] = structured["request_id"]
	assertEqualJSON(t, structured, expected)

	calls := env.center.requestsFor("/api/v1/projects/detail")
	if len(calls) != 1 {
		t.Fatalf("detail calls: got %d", len(calls))
	}
	if calls[0].Query.Get("project_id") != testProjectID {
		t.Fatalf("project_id query: got %q", calls[0].Query.Get("project_id"))
	}
	if calls[0].PAT != testPAT || calls[0].RequestID != headerOf(rec, "X-Request-Id") {
		t.Fatalf("detail auth/request id mismatch")
	}
	if len(calls[0].BodyRaw) != 0 {
		t.Fatalf("detail must send no request body")
	}
	blob := string(mustJSON(t, structured))
	for _, leaked := range []string{"must-not-leak-project", "must-not-leak-file", "internal_project_note", "internal_file_note", "grant_count"} {
		if strings.Contains(blob, leaked) {
			t.Fatalf("undeclared field leaked: %s", leaked)
		}
	}

	// Invalid arguments never call the center.
	invalid := []struct {
		args    map[string]any
		message string
	}{
		{map[string]any{}, "invalid arguments: project_id: required"},
		{map[string]any{"project_id": "not-a-uuid"}, "invalid arguments: project_id: invalid UUID"},
		{map[string]any{"project_id": zeroUUID}, "invalid arguments: project_id: invalid UUID"},
		{map[string]any{"project_id": float64(123)}, "invalid arguments: project_id: must be a string"},
		{map[string]any{"project_id": testProjectID, "role": "admin"}, "invalid arguments: role: unknown argument"},
		{map[string]any{"project_id": testProjectID, "permissions": []any{"view"}}, "invalid arguments: permissions: unknown argument"},
		{map[string]any{"project_id": testProjectID, "user_id": testOtherUserID}, "invalid arguments: user_id: unknown argument"},
		{map[string]any{"project_id": testProjectID, "manage_grants": true}, "invalid arguments: manage_grants: unknown argument"},
		{map[string]any{"project_id": testProjectID, "subject": map[string]any{"type": "user", "id": testOtherUserID}}, "invalid arguments: subject: unknown argument"},
	}
	env.center.reset()
	for _, testCase := range invalid {
		expectToolError(t, env.callTool("feedstock_get_project", testCase.args), "mcp.invalid_arguments", testCase.message)
	}
	if len(env.center.allRequests()) != 0 {
		t.Fatalf("invalid get_project arguments must not call the center")
	}

	// Not found / invisibility are safe: message does not echo the project id.
	env.center.route("/api/v1/projects/detail", func(record recordedCenterRequest) (*CenterResponse, error) {
		return problemCenterResponse(t, 404, "resource.not_found", "Resource not found", "The resource does not exist or is not visible to the caller.", "center-proj-rid-9", ""), nil
	})
	notFound := expectToolError(t, env.callTool("feedstock_get_project", map[string]any{"project_id": testOtherID}), "resource.not_found", "The resource does not exist or is not visible to the caller.")
	if notFound["request_id"] != "center-proj-rid-9" {
		t.Fatalf("not found request_id: got %v", notFound["request_id"])
	}
	if strings.Contains(notFound["message"].(string), testOtherID) {
		t.Fatalf("not found message must not echo project id")
	}

	// access.denied passthrough.
	env.center.route("/api/v1/projects/detail", func(record recordedCenterRequest) (*CenterResponse, error) {
		return problemCenterResponse(t, 403, "access.denied", "Access denied", "The resource is visible but the requested action is not allowed.", "rid", ""), nil
	})
	expectToolError(t, env.callTool("feedstock_get_project", map[string]any{"project_id": testProjectID}), "access.denied", "The resource is visible but the requested action is not allowed.")

	// Invalid detail bodies → mcp.center_invalid_response.
	mutations := []struct {
		label  string
		mutate func(map[string]any)
	}{
		{"missing files", func(doc map[string]any) { delete(doc, "files") }},
		{"missing owner", func(doc map[string]any) { delete(doc, "owner") }},
		{"bad file hash", func(doc map[string]any) {
			asMap(t, asSlice(t, doc["files"], "files")[0], "file")["content_hash"] = "XYZ"
		}},
		{"bad classification", func(doc map[string]any) { doc["project_max_classification"] = "L3" }},
		{"bad connector_online", func(doc map[string]any) { doc["connector_online"] = "yes" }},
		{"files wrong type", func(doc map[string]any) { doc["files"] = "none" }},
		{"empty project name", func(doc map[string]any) { doc["project_name"] = "" }},
	}
	for _, mutation := range mutations {
		doc := fixtureProjectDetail(nil)
		mutation.mutate(doc)
		env.center.respond("/api/v1/projects/detail", jsonCenterResponse(t, 200, doc, ""))
		expectToolError(t, env.callTool("feedstock_get_project", map[string]any{"project_id": testProjectID}), "mcp.center_invalid_response", "The center returned an invalid response.")
	}

	// Redirect and non-problem responses → invalid response.
	env.center.respond("/api/v1/projects/detail", &CenterResponse{Status: 307, Body: nil, ContentType: "text/plain"})
	expectToolError(t, env.callTool("feedstock_get_project", map[string]any{"project_id": testProjectID}), "mcp.center_invalid_response", "")
	env.center.respond("/api/v1/projects/detail", &CenterResponse{Status: 500, Body: []byte("boom"), ContentType: "text/plain"})
	expectToolError(t, env.callTool("feedstock_get_project", map[string]any{"project_id": testProjectID}), "mcp.center_invalid_response", "")
}

func file1Base() map[string]any {
	return map[string]any{"file_id": testFileID, "path": "reports/2026/annual-report.md", "classification": "L1", "access_status": "direct"}
}

func file2Base() map[string]any {
	return map[string]any{
		"file_id": testOtherFileID, "path": "reports/2026/board-minutes.md", "classification": "L2",
		"discoverability": "restricted", "access_status": "pending", "content_hash": strings.Repeat("a", 64),
	}
}

func TestRequestAccessFlow(t *testing.T) {
	env := newTestEnv(t)
	var grantBody map[string]any
	env.center.route("/api/v1/auth/me", func(record recordedCenterRequest) (*CenterResponse, error) {
		return jsonCenterResponse(t, 200, map[string]any{"user_id": testUserID}, record.RequestID), nil
	})
	env.center.route("/api/v1/grants/create", func(record recordedCenterRequest) (*CenterResponse, error) {
		var decoded map[string]any
		if err := json.Unmarshal(record.BodyRaw, &decoded); err != nil {
			t.Fatalf("decode grant body: %v", err)
		}
		grantBody = decoded
		resources := asSlice(t, decoded["resources"], "resources")
		resource := asMap(t, resources[0], "resource")
		subject := asMap(t, decoded["subject"], "subject")
		grant := fixtureGrant(
			resource["type"].(string), resource["id"].(string), subject["id"].(string),
			decoded["action"].(string), decoded["purpose"].(string),
			map[string]any{"internal_debug": "must-not-be-forwarded"},
		)
		return jsonCenterResponse(t, 201, grant, record.RequestID), nil
	})

	purposeMarker := "用于复盘年度重点客户案例 UNIQUE-PURPOSE-55"
	rec := env.callTool("feedstock_request_access", map[string]any{
		"resource_type":   "file",
		"resource_id":     strings.ToUpper(testFileID),
		"action":          "fetch_raw",
		"purpose":         purposeMarker,
		"expires_in_days": float64(30),
	})
	structured := toolSuccess(t, rec)
	calls := env.center.allRequests()
	if len(calls) != 2 || calls[0].Path != "/api/v1/auth/me" || calls[1].Path != "/api/v1/grants/create" {
		t.Fatalf("request_access center call order: %+v", calls)
	}
	transportRID := headerOf(rec, "X-Request-Id")
	if structured["request_id"] != transportRID {
		t.Fatalf("request_access request_id: got %v, want %q", structured["request_id"], transportRID)
	}
	for _, call := range calls {
		if call.PAT != testPAT {
			t.Fatalf("request_access PAT: got %q", call.PAT)
		}
		if call.RequestID != transportRID {
			t.Fatalf("request_access X-Request-Id: got %q, want %q", call.RequestID, transportRID)
		}
	}
	if len(calls[0].BodyRaw) != 0 {
		t.Fatalf("auth/me must send no request body")
	}
	if calls[1].Query != nil {
		t.Fatalf("grants/create must not send query params")
	}
	expectedBody := map[string]any{
		"resources":       []any{map[string]any{"type": "file", "id": testFileID}},
		"subject":         map[string]any{"type": "user", "id": testUserID},
		"action":          "fetch_raw",
		"purpose":         purposeMarker,
		"expires_in_days": float64(30),
	}
	assertEqualJSON(t, grantBody, expectedBody)

	expected := fixtureGrant("file", testFileID, testUserID, "fetch_raw", purposeMarker, nil)
	expected["schema_version"] = "1"
	expected["request_id"] = transportRID
	assertEqualJSON(t, structured, expected)
	if strings.Contains(string(mustJSON(t, structured)), "internal_debug") {
		t.Fatalf("undeclared grant field leaked")
	}
	if strings.Contains(env.logs.String(), "UNIQUE-PURPOSE-55") {
		t.Fatalf("purpose must never be logged")
	}

	// Omitting expires_in_days omits the field; project/view requests are supported.
	env.center.reset()
	toolSuccess(t, env.callTool("feedstock_request_access", map[string]any{
		"resource_type": "project", "resource_id": testProjectID, "action": "view", "purpose": "查阅项目",
	}))
	calls = env.center.allRequests()
	if len(calls) != 2 {
		t.Fatalf("expected auth/me + grants/create, got %d", len(calls))
	}
	var body2 map[string]any
	if err := json.Unmarshal(calls[1].BodyRaw, &body2); err != nil {
		t.Fatalf("decode grant body: %v", err)
	}
	if _, present := body2["expires_in_days"]; present {
		t.Fatalf("expires_in_days must be omitted when not provided")
	}
	if !reflect.DeepEqual(body2["resources"], []any{map[string]any{"type": "project", "id": testProjectID}}) || body2["action"] != "view" || body2["purpose"] != "查阅项目" {
		t.Fatalf("project/view body: %v", body2)
	}

	// Whitespace in purpose is preserved when sent.
	env.center.reset()
	toolSuccess(t, env.callTool("feedstock_request_access", map[string]any{
		"resource_type": "project", "resource_id": testProjectID, "action": "view", "purpose": " 用于测试项目申请 ",
	}))
	calls = env.center.allRequests()
	var body3 map[string]any
	_ = json.Unmarshal(calls[1].BodyRaw, &body3)
	if body3["purpose"] != " 用于测试项目申请 " {
		t.Fatalf("purpose whitespace must be preserved: %q", body3["purpose"])
	}
}

func TestRequestAccessRequestIDPropagation(t *testing.T) {
	env := newTestEnv(t)
	env.center.route("/api/v1/auth/me", func(record recordedCenterRequest) (*CenterResponse, error) {
		return jsonCenterResponse(t, 200, map[string]any{"user_id": testUserID}, "req-auth-me-1"), nil
	})
	var grantSeenRequestID string
	env.center.route("/api/v1/grants/create", func(record recordedCenterRequest) (*CenterResponse, error) {
		grantSeenRequestID = record.RequestID
		var decoded map[string]any
		_ = json.Unmarshal(record.BodyRaw, &decoded)
		resources := asSlice(t, decoded["resources"], "resources")
		resource := asMap(t, resources[0], "resource")
		subject := asMap(t, decoded["subject"], "subject")
		grant := fixtureGrant(resource["type"].(string), resource["id"].(string), subject["id"].(string), decoded["action"].(string), decoded["purpose"].(string), map[string]any{"state": "active"})
		return jsonCenterResponse(t, 200, grant, "req-grant-2"), nil
	})
	rec := env.callTool("feedstock_request_access", map[string]any{
		"resource_type": "file", "resource_id": testFileID, "action": "fetch_raw", "purpose": "p", "expires_in_days": float64(14),
	})
	structured := toolSuccess(t, rec)
	if grantSeenRequestID != "req-auth-me-1" {
		t.Fatalf("auth/me response id must propagate to grants/create, got %q", grantSeenRequestID)
	}
	if structured["request_id"] != "req-grant-2" {
		t.Fatalf("grant response X-Request-Id must win, got %v", structured["request_id"])
	}
	if structured["state"] != "active" {
		t.Fatalf("grant state: got %v", structured["state"])
	}
	transportRID := headerOf(rec, "X-Request-Id")
	if transportRID == "req-grant-2" {
		t.Fatalf("transport X-Request-Id must stay local")
	}
	if got := env.center.requestsFor("/api/v1/auth/me")[0].RequestID; got != transportRID {
		t.Fatalf("auth/me X-Request-Id: got %q, want %q", got, transportRID)
	}

	// A grant without expires_at/decided_* fields is still valid output.
	env.center.route("/api/v1/grants/create", func(record recordedCenterRequest) (*CenterResponse, error) {
		var decoded map[string]any
		_ = json.Unmarshal(record.BodyRaw, &decoded)
		resources := asSlice(t, decoded["resources"], "resources")
		resource := asMap(t, resources[0], "resource")
		subject := asMap(t, decoded["subject"], "subject")
		grant := fixtureGrant(resource["type"].(string), resource["id"].(string), subject["id"].(string), decoded["action"].(string), decoded["purpose"].(string), nil)
		delete(grant, "expires_at")
		return jsonCenterResponse(t, 201, grant, ""), nil
	})
	noExpiry := toolSuccess(t, env.callTool("feedstock_request_access", map[string]any{
		"resource_type": "project", "resource_id": testProjectID, "action": "view", "purpose": "p",
	}))
	if _, present := noExpiry["expires_at"]; present {
		t.Fatalf("expires_at must be absent when center omits it")
	}
}

func TestRequestAccessInvalidArguments(t *testing.T) {
	env := newTestEnv(t)
	base := map[string]any{"resource_type": "file", "resource_id": testFileID, "action": "fetch_raw", "purpose": "x"}
	withBase := func(overrides map[string]any) map[string]any {
		args := map[string]any{}
		for key, value := range base {
			args[key] = value
		}
		for key, value := range overrides {
			if value == nil {
				delete(args, key)
			} else {
				args[key] = value
			}
		}
		return args
	}
	cases := []struct {
		label   string
		args    map[string]any
		message string
	}{
		{"missing all", map[string]any{}, "invalid arguments: resource_type: required; resource_id: required; action: required; purpose: required"},
		{"manage_grants action", withBase(map[string]any{"action": "manage_grants"}), `invalid arguments: action: must be one of ["view","fetch_raw"]`},
		{"bad resource type", withBase(map[string]any{"resource_type": "group"}), `invalid arguments: resource_type: must be one of ["project","file"]`},
		{"zero resource", withBase(map[string]any{"resource_id": zeroUUID}), "invalid arguments: resource_id: invalid UUID"},
		{"bad resource", withBase(map[string]any{"resource_id": "bad"}), "invalid arguments: resource_id: invalid UUID"},
		{"manage_grants flag", withBase(map[string]any{"manage_grants": true}), "invalid arguments: manage_grants: unknown argument"},
		{"subject self-report", withBase(map[string]any{"subject": map[string]any{"type": "user", "id": testOtherUserID}}), "invalid arguments: subject: unknown argument"},
		{"user_id self-report", withBase(map[string]any{"user_id": testOtherUserID}), "invalid arguments: user_id: unknown argument"},
		{"actor self-report", withBase(map[string]any{"actor": testOtherUserID}), "invalid arguments: actor: unknown argument"},
		{"on_behalf_of self-report", withBase(map[string]any{"on_behalf_of": testOtherUserID}), "invalid arguments: on_behalf_of: unknown argument"},
		{"owner self-report", withBase(map[string]any{"owner": testOtherUserID}), "invalid arguments: owner: unknown argument"},
		{"role self-report", withBase(map[string]any{"role": "admin"}), "invalid arguments: role: unknown argument"},
		{"permissions", withBase(map[string]any{"permissions": []any{"manage_grants"}}), "invalid arguments: permissions: unknown argument"},
		{"resources", withBase(map[string]any{"resources": []any{map[string]any{"type": "file", "id": testFileID}}}), "invalid arguments: resources: unknown argument"},
		{"grant_id", withBase(map[string]any{"grant_id": testGrantID}), "invalid arguments: grant_id: unknown argument"},
		{"blank purpose", withBase(map[string]any{"purpose": "   "}), "invalid arguments: purpose: must not be blank"},
		{"empty purpose", withBase(map[string]any{"purpose": ""}), "invalid arguments: purpose: must be at least 1 characters"},
		{"purpose too long", withBase(map[string]any{"purpose": strings.Repeat("p", 1025)}), "invalid arguments: purpose: must be at most 1024 characters"},
		{"purpose wrong type", withBase(map[string]any{"purpose": float64(5)}), "invalid arguments: purpose: must be a string"},
		{"expires 0", withBase(map[string]any{"expires_in_days": float64(0)}), "invalid arguments: expires_in_days: must be >= 1"},
		{"expires 3651", withBase(map[string]any{"expires_in_days": float64(3651)}), "invalid arguments: expires_in_days: must be <= 3650"},
		{"expires fraction", withBase(map[string]any{"expires_in_days": 1.5}), "invalid arguments: expires_in_days: must be an integer"},
	}
	for _, testCase := range cases {
		expectToolError(t, env.callTool("feedstock_request_access", testCase.args), "mcp.invalid_arguments", testCase.message)
	}
	if calls := env.center.allRequests(); len(calls) != 0 {
		t.Fatalf("invalid request_access arguments must not call the center, got %d", len(calls))
	}
	if strings.Contains(env.logs.String(), testOtherUserID) {
		t.Fatalf("impersonation value must not be logged")
	}
}

func TestRequestAccessCenterErrors(t *testing.T) {
	env := newTestEnv(t)
	args := map[string]any{"resource_type": "file", "resource_id": testFileID, "action": "fetch_raw", "purpose": "x"}

	// /auth/me problem stops before grants/create.
	env.center.requests = nil
	env.center.route("/api/v1/auth/me", func(record recordedCenterRequest) (*CenterResponse, error) {
		return problemCenterResponse(t, 401, "auth.token_invalid", "Token is invalid", "The access token is invalid.", "req-auth-401", ""), nil
	})
	err := expectToolError(t, env.callTool("feedstock_request_access", args), "auth.token_invalid", "The access token is invalid.")
	if err["request_id"] != "req-auth-401" {
		t.Fatalf("auth/me problem request_id: got %v", err["request_id"])
	}
	if len(env.center.requestsFor("/api/v1/grants/create")) != 0 {
		t.Fatalf("grants/create must not be called after auth/me failure")
	}

	// /auth/me 200 without a valid user_id → invalid response, no grants call.
	for _, body := range []any{
		map[string]any{"username": "tester"},
		map[string]any{"user_id": "bad"},
		map[string]any{"user_id": zeroUUID},
		map[string]any{"user_id": float64(5)},
	} {
		env.center.requests = nil
		env.center.respond("/api/v1/auth/me", jsonCenterResponse(t, 200, body, ""))
		expectToolError(t, env.callTool("feedstock_request_access", args), "mcp.center_invalid_response", "The center returned an invalid response.")
		if len(env.center.requestsFor("/api/v1/grants/create")) != 0 {
			t.Fatalf("grants/create must not be called with an invalid /auth/me body")
		}
	}

	// /grants/create problem passthrough.
	env.center.respond("/api/v1/auth/me", jsonCenterResponse(t, 200, map[string]any{"user_id": testUserID}, ""))
	env.center.route("/api/v1/grants/create", func(record recordedCenterRequest) (*CenterResponse, error) {
		return problemCenterResponse(t, 422, "validation.failed", "Validation failed", "The resource owner cannot request access to their own resource.", "req-grant-422", ""), nil
	})
	err = expectToolError(t, env.callTool("feedstock_request_access", args), "validation.failed", "The resource owner cannot request access to their own resource.")
	if err["request_id"] != "req-grant-422" {
		t.Fatalf("grants problem request_id: got %v", err["request_id"])
	}

	// Mismatched grants are treated as invalid center responses.
	grantMutations := []struct {
		label  string
		mutate func(map[string]any)
	}{
		{"subject other", func(grant map[string]any) { asMap(t, grant["subject"], "subject")["id"] = testOtherUserID }},
		{"subject type group", func(grant map[string]any) { asMap(t, grant["subject"], "subject")["type"] = "group" }},
		{"action wrong", func(grant map[string]any) { grant["action"] = "view" }},
		{"resource wrong", func(grant map[string]any) {
			asMap(t, asSlice(t, grant["resources"], "resources")[0], "resource")["id"] = testOtherFileID
		}},
		{"resource type wrong", func(grant map[string]any) {
			asMap(t, asSlice(t, grant["resources"], "resources")[0], "resource")["type"] = "project"
		}},
		{"resource count", func(grant map[string]any) {
			grant["resources"] = append(asSlice(t, grant["resources"], "resources"), map[string]any{"type": "file", "id": testOtherFileID})
		}},
		{"action manage_grants", func(grant map[string]any) { grant["action"] = "manage_grants" }},
	}
	for _, mutation := range grantMutations {
		env.center.route("/api/v1/grants/create", func(record recordedCenterRequest) (*CenterResponse, error) {
			grant := fixtureGrant("file", testFileID, testUserID, "fetch_raw", "x", nil)
			mutation.mutate(grant)
			return jsonCenterResponse(t, 201, grant, record.RequestID), nil
		})
		expectToolError(t, env.callTool("feedstock_request_access", args), "mcp.center_invalid_response", "The center returned an invalid response.")
	}

	// Invalid JSON, redirect, non-problem and unreachable grants stage.
	env.center.respond("/api/v1/grants/create", &CenterResponse{Status: 201, Body: []byte("{bad"), ContentType: "application/json"})
	expectToolError(t, env.callTool("feedstock_request_access", args), "mcp.center_invalid_response", "")
	env.center.respond("/api/v1/grants/create", &CenterResponse{Status: 302, Body: nil, ContentType: "text/plain"})
	expectToolError(t, env.callTool("feedstock_request_access", args), "mcp.center_invalid_response", "")
	env.center.respond("/api/v1/grants/create", &CenterResponse{Status: 500, Body: []byte("boom"), ContentType: "text/plain"})
	expectToolError(t, env.callTool("feedstock_request_access", args), "mcp.center_invalid_response", "")
	env.center.route("/api/v1/grants/create", func(recordedCenterRequest) (*CenterResponse, error) {
		return nil, centerTestError("connection reset")
	})
	expectToolError(t, env.callTool("feedstock_request_access", args), "mcp.center_unreachable", "The center service could not be reached.")

	// Unreachable /auth/me stage.
	env.center.route("/api/v1/auth/me", func(recordedCenterRequest) (*CenterResponse, error) {
		return nil, centerTestError("connection reset")
	})
	expectToolError(t, env.callTool("feedstock_request_access", args), "mcp.center_unreachable", "The center service could not be reached.")

}

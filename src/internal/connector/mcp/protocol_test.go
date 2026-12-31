package mcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestProtocolVersionNegotiation(t *testing.T) {
	env := newTestEnv(t)
	ping := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)

	// Non-initialize without the header → 400 -32602 with requested null.
	request := env.newRequest(http.MethodPost, Path, ping)
	request.Header.Del("MCP-Protocol-Version")
	rec := env.serve(request)
	body := expectRPCError(t, rec, http.StatusBadRequest, rpcInvalidParams)
	if id, _ := body["id"].(float64); int(id) != 1 {
		t.Fatalf("version error id: got %v, want 1", body["id"])
	}
	errorObject := asMap(t, body["error"], "error")
	if errorObject["message"] != "Unsupported or missing MCP-Protocol-Version" {
		t.Fatalf("version error message: got %v", errorObject["message"])
	}
	data := asMap(t, errorObject["data"], "data")
	if data["requested"] != nil {
		t.Fatalf("missing version must report requested=null, got %v", data["requested"])
	}
	supported := asSlice(t, data["supported"], "supported")
	if len(supported) != 2 || supported[0] != "2025-11-25" || supported[1] != "2025-06-18" {
		t.Fatalf("supported versions: got %v", supported)
	}

	// Unsupported versions → 400 -32602 with requested echoed.
	for _, bad := range []string{"2026-07-28", "2025-03-26", "bogus", ""} {
		request := env.newRequest(http.MethodPost, Path, ping)
		request.Header.Set("MCP-Protocol-Version", bad)
		rec := env.serve(request)
		body := expectRPCError(t, rec, http.StatusBadRequest, rpcInvalidParams)
		errorObject := asMap(t, body["error"], "error")
		data := asMap(t, errorObject["data"], "data")
		if data["requested"] != bad {
			t.Fatalf("requested version: got %v, want %q", data["requested"], bad)
		}
	}

	// Both supported versions are accepted.
	for _, version := range []string{"2025-11-25", "2025-06-18"} {
		request := env.newRequest(http.MethodPost, Path, ping)
		request.Header.Set("MCP-Protocol-Version", version)
		expectRPC(t, env.serve(request), http.StatusOK)
	}

	// initialize: header optional; when present it must be supported; result version comes from the body.
	initBody := []byte(`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"a","version":"1"}}}`)
	request = env.newRequest(http.MethodPost, Path, initBody)
	request.Header.Del("MCP-Protocol-Version")
	body = expectRPC(t, env.serve(request), http.StatusOK)
	result := asMap(t, body["result"], "result")
	if result["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize result version: got %v", result["protocolVersion"])
	}

	request = env.newRequest(http.MethodPost, Path, initBody)
	request.Header.Set("MCP-Protocol-Version", "2025-11-25")
	body = expectRPC(t, env.serve(request), http.StatusOK)
	if asMap(t, body["result"], "result")["protocolVersion"] != "2025-06-18" {
		t.Fatalf("result version must come from the initialize body")
	}

	request = env.newRequest(http.MethodPost, Path, initBody)
	request.Header.Set("MCP-Protocol-Version", "2026-07-28")
	body = expectRPCError(t, env.serve(request), http.StatusBadRequest, rpcInvalidParams)
	data = asMap(t, asMap(t, body["error"], "error")["data"], "data")
	if data["requested"] != "2026-07-28" {
		t.Fatalf("initialize bad header requested: got %v", data["requested"])
	}

	// Unsupported requested protocolVersion in the initialize body falls back to the default.
	body = expectRPC(t, env.initialize("2026-07-28"), http.StatusOK)
	if asMap(t, body["result"], "result")["protocolVersion"] != "2025-11-25" {
		t.Fatalf("unsupported initialize version must fall back to 2025-11-25")
	}

	// Notifications also require the version header.
	request = env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	request.Header.Del("MCP-Protocol-Version")
	body = expectRPCError(t, env.serve(request), http.StatusBadRequest, rpcInvalidParams)
	if body["id"] != nil {
		t.Fatalf("notification version error id: got %v, want null", body["id"])
	}
}

func TestMalformedJSONAndEnvelopes(t *testing.T) {
	env := newTestEnv(t)

	// Parse errors: malformed JSON, invalid UTF-8, empty/whitespace, trailing garbage.
	for _, raw := range [][]byte{
		[]byte(`{oops`),
		{0xff, 0xfe, 0xfd},
		[]byte(``),
		[]byte("   \n\t"),
		[]byte(`{"jsonrpc":"2.0","id":1,"method":"ping"} trailing`),
		[]byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}{"x":1}`),
	} {
		rec := env.postRaw(raw)
		body := expectRPCError(t, rec, http.StatusBadRequest, rpcParseError)
		if body["id"] != nil {
			t.Fatalf("parse error id for %q: got %v, want null", string(raw), body["id"])
		}
	}

	// Batch arrays and non-object payloads → -32600, id null.
	for _, raw := range []string{
		`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`,
		`"just-a-string"`,
		`null`,
		`42`,
	} {
		rec := env.postRaw([]byte(raw))
		body := expectRPCError(t, rec, http.StatusBadRequest, rpcInvalidRequest)
		if body["id"] != nil {
			t.Fatalf("invalid request id for %s: got %v, want null", raw, body["id"])
		}
	}

	// Envelope / id / method errors; valid ids are echoed when determinable.
	cases := []struct {
		raw      string
		wantID   any
		wantCode int
	}{
		{`{"jsonrpc":"2.0","id":true,"method":"ping"}`, nil, rpcInvalidRequest},
		{`{"jsonrpc":"2.0","id":1.5,"method":"ping"}`, nil, rpcInvalidRequest},
		{`{"jsonrpc":"2.0","id":null,"method":"ping"}`, nil, rpcInvalidRequest},
		{`{"jsonrpc":"2.0","id":{},"method":"ping"}`, nil, rpcInvalidRequest},
		{`{"jsonrpc":"2.0","id":5,"method":""}`, float64(5), rpcInvalidRequest},
		{`{"jsonrpc":"2.0","id":6}`, float64(6), rpcInvalidRequest},
		{`{"id":6,"method":"ping"}`, float64(6), rpcInvalidRequest},
		{`{"jsonrpc":"1.0","id":7,"method":"ping"}`, float64(7), rpcInvalidRequest},
	}
	for _, testCase := range cases {
		rec := env.postRaw([]byte(testCase.raw))
		body := expectRPCError(t, rec, http.StatusBadRequest, testCase.wantCode)
		if body["id"] != testCase.wantID {
			t.Fatalf("envelope error id for %s: got %v, want %v", testCase.raw, body["id"], testCase.wantID)
		}
	}

	// Envelope errors precede the version check.
	request := env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":true,"method":"ping"}`))
	expectRPCError(t, env.serve(request), http.StatusBadRequest, rpcInvalidRequest)
	request = env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":7,"method":"ping"}`))
	request.Header.Del("MCP-Protocol-Version")
	body := expectRPCError(t, env.serve(request), http.StatusBadRequest, rpcInvalidParams)
	if body["id"] != float64(7) {
		t.Fatalf("version error id: got %v, want 7", body["id"])
	}

	// Valid string/integer ids are echoed with their type; unknown top-level fields are ignored.
	stringID := expectRPC(t, env.postMCP(map[string]any{"jsonrpc": "2.0", "id": "abc", "method": "ping", "extra": true}), http.StatusOK)
	if stringID["id"] != "abc" {
		t.Fatalf("string id: got %v", stringID["id"])
	}
	zeroID := expectRPC(t, env.postMCP(map[string]any{"jsonrpc": "2.0", "id": 0, "method": "ping"}), http.StatusOK)
	if zeroID["id"] != float64(0) {
		t.Fatalf("zero id: got %v", zeroID["id"])
	}
	integralFloat := expectRPC(t, env.postRaw([]byte(`{"jsonrpc":"2.0","id":1.0,"method":"ping"}`)), http.StatusOK)
	if integralFloat["id"] != float64(1) {
		t.Fatalf("1.0 id: got %v", integralFloat["id"])
	}
	exponentID := expectRPC(t, env.postRaw([]byte(`{"jsonrpc":"2.0","id":1e2,"method":"ping"}`)), http.StatusOK)
	if exponentID["id"] != float64(100) {
		t.Fatalf("1e2 id: got %v", exponentID["id"])
	}
}

func TestNotificationsAndPing(t *testing.T) {
	env := newTestEnv(t)
	for _, payload := range []map[string]any{
		{"jsonrpc": "2.0", "method": "notifications/initialized"},
		{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": 1}},
		{"jsonrpc": "2.0", "method": "notifications/whatever", "params": map[string]any{"x": 1}},
		{"jsonrpc": "2.0", "method": "initialize", "params": map[string]any{"protocolVersion": "2025-11-25"}},
	} {
		rec := env.postMCP(payload)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("notification %v status: got %d, want 202", payload, rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("notification %v must have empty body, got %q", payload, rec.Body.String())
		}
		if got := headerOf(rec, "Content-Type"); got != "" {
			t.Fatalf("notification %v must not set Content-Type, got %q", payload, got)
		}
		if headerOf(rec, "X-Request-Id") == "" {
			t.Fatalf("notification must carry X-Request-Id")
		}
		expectHeader(t, rec, "Cache-Control", "no-store")
	}

	// Notifications still require authentication.
	request := env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	request.Header.Del("Authorization")
	expectProblem(t, env.serve(request), http.StatusUnauthorized, "auth.login_required")

	// ping ignores params and returns {}.
	rec := env.postMCP(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping", "params": map[string]any{"ignored": true}})
	body := expectRPC(t, rec, http.StatusOK)
	if got := asMap(t, body["result"], "result"); len(got) != 0 {
		t.Fatalf("ping result: got %v, want {}", got)
	}

	// Unknown request methods → 200 + -32601 Method not found.
	body = expectRPCError(t, env.postMCP(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "no/such/method"}), http.StatusOK, rpcMethodNotFound)
	if asMap(t, body["error"], "error")["message"] != "Method not found" {
		t.Fatalf("unknown method message: got %v", body["error"])
	}
}

func TestInitializeParamValidation(t *testing.T) {
	env := newTestEnv(t)
	cases := []struct {
		payload map[string]any
		message string
	}{
		{map[string]any{}, "params must be an object"},
		{map[string]any{"params": nil}, "params must be an object"},
		{map[string]any{"params": []any{}}, "params must be an object"},
		{map[string]any{"params": map[string]any{}}, "protocolVersion is required"},
		{map[string]any{"params": map[string]any{"protocolVersion": 5}}, "protocolVersion must be a string"},
		{map[string]any{"params": map[string]any{"protocolVersion": "2025-11-25"}}, "capabilities is required"},
		{map[string]any{"params": map[string]any{"protocolVersion": "2025-11-25", "capabilities": []any{}}}, "capabilities must be an object"},
		{map[string]any{"params": map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}}}, "clientInfo is required"},
		{map[string]any{"params": map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": "x"}}, "clientInfo must be an object"},
		{map[string]any{"params": map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]any{}}}, "clientInfo.name is required"},
		{map[string]any{"params": map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": 1}}}, "clientInfo.name must be a string"},
		{map[string]any{"params": map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "a"}}}, "clientInfo.version is required"},
		{map[string]any{"params": map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "a", "version": 1}}}, "clientInfo.version must be a string"},
		{map[string]any{"params": map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "a", "version": "1", "title": 1}}}, "clientInfo.title must be a string"},
	}
	for _, testCase := range cases {
		payload := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"}
		for key, value := range testCase.payload {
			payload[key] = value
		}
		body := expectRPCError(t, env.postMCP(payload), http.StatusOK, rpcInvalidParams)
		errorObject := asMap(t, body["error"], "error")
		if errorObject["message"] != testCase.message {
			t.Fatalf("initialize validation %v: got %q, want %q", testCase.payload, errorObject["message"], testCase.message)
		}
	}

	// Unknown fields and extra clientInfo fields are ignored.
	rec := env.postMCP(map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{"roots": map[string]any{}},
			"clientInfo":      map[string]any{"name": "client", "version": "1.0", "title": "Client", "extra": "ignored"},
			"unknownField":    true,
		},
	})
	body := expectRPC(t, rec, http.StatusOK)
	result := asMap(t, body["result"], "result")
	if result["protocolVersion"] != "2025-06-18" {
		t.Fatalf("negotiated version: got %v", result["protocolVersion"])
	}
	capabilities := asMap(t, result["capabilities"], "capabilities")
	toolsCapability := asMap(t, capabilities["tools"], "capabilities.tools")
	if toolsCapability["listChanged"] != false {
		t.Fatalf("capabilities must declare only tools.listChanged=false, got %v", capabilities)
	}
	if len(capabilities) != 1 {
		t.Fatalf("capabilities must not declare extra features: %v", capabilities)
	}
}

func TestToolsListAndCallStructure(t *testing.T) {
	env := newTestEnv(t)
	env.center.respond("/api/v1/search", &CenterResponse{Status: 200, Body: []byte(`{"schema_version":"1","items":[],"page":1,"page_size":10,"total":0}`)})

	// tools/list accepts omitted/empty/_meta params only.
	for _, params := range []any{nil, map[string]any{}, map[string]any{"_meta": map[string]any{}}, map[string]any{"_meta": map[string]any{"progressToken": 1}}} {
		payload := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}
		if params != nil {
			payload["params"] = params
		}
		body := expectRPC(t, env.postMCP(payload), http.StatusOK)
		result := asMap(t, body["result"], "result")
		if len(asSlice(t, result["tools"], "tools")) != 5 {
			t.Fatalf("tools/list must return 5 tools")
		}
	}
	for _, testCase := range []struct {
		params  any
		message string
	}{
		{map[string]any{"cursor": "x"}, "unexpected field: cursor"},
		{map[string]any{"_meta": 1}, "_meta must be an object"},
		{map[string]any{"_meta": map[string]any{}, "extra": 1}, "unexpected field: extra"},
		{[]any{}, "params must be an object"},
	} {
		body := expectRPCError(t, env.postMCP(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": testCase.params}), http.StatusOK, rpcInvalidParams)
		if asMap(t, body["error"], "error")["message"] != testCase.message {
			t.Fatalf("tools/list params %v: got %v, want %q", testCase.params, body["error"], testCase.message)
		}
	}

	// tools/call structural errors → -32602.
	structural := []struct {
		payload map[string]any
		message string
	}{
		{map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call"}, "params must be an object"},
		{map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": nil}, "params must be an object"},
		{map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{}}, "name is required"},
		{map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": 5}}, "name must be a string"},
		{map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "nope"}}, "Unknown tool: nope"},
		{map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "feedstock_download_file", "arguments": map[string]any{}}}, "Unknown tool: feedstock_download_file"},
		{map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "feedstock_download", "arguments": map[string]any{}}}, "Unknown tool: feedstock_download"},
		{map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "feedstock_connector_ingest", "arguments": map[string]any{}}}, "Unknown tool: feedstock_connector_ingest"},
		{map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "feedstock_ingest", "arguments": map[string]any{}}}, "Unknown tool: feedstock_ingest"},
		{map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "feedstock_get_project", "arguments": []any{}}}, "arguments must be an object"},
		{map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "feedstock_search_projects", "extra": 1}}, "unexpected field: extra"},
		{map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "feedstock_search_projects", "_meta": 1}}, "_meta must be an object"},
	}
	for _, testCase := range structural {
		body := expectRPCError(t, env.postMCP(testCase.payload), http.StatusOK, rpcInvalidParams)
		if asMap(t, body["error"], "error")["message"] != testCase.message {
			t.Fatalf("tools/call %v: got %v, want %q", testCase.payload, body["error"], testCase.message)
		}
	}

	// _meta is ignored; omitted arguments default to {}.
	withMeta := map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "tools/call",
		"params": map[string]any{"name": "feedstock_search_projects", "arguments": map[string]any{}, "_meta": map[string]any{"progressToken": 9}},
	}
	toolSuccess(t, env.postMCP(withMeta))
	defaults := map[string]any{
		"jsonrpc": "2.0", "id": 5, "method": "tools/call",
		"params": map[string]any{"name": "feedstock_search_projects"},
	}
	toolSuccess(t, env.postMCP(defaults))

	// Argument-schema failures are HTTP 200 tool errors, not JSON-RPC errors.
	bad := env.postMCP(map[string]any{
		"jsonrpc": "2.0", "id": 6, "method": "tools/call",
		"params": map[string]any{"name": "feedstock_search_projects", "arguments": map[string]any{"rrf_k": 7}},
	})
	expectToolError(t, bad, "mcp.invalid_arguments", "invalid arguments: rrf_k: unknown argument")
	for _, name := range []string{"feedstock_get_ingest_guide", "feedstock_get_ingest_work_root"} {
		bad := env.callTool(name, map[string]any{"extra": "x"})
		expectToolError(t, bad, "mcp.invalid_arguments", "invalid arguments: extra: unknown argument")
	}

	// Unknown tool names (including removed download tools) never call the center.
	before := len(env.center.allRequests())
	for _, name := range []string{
		"feedstock_download_file", "feedstock_download", "feedstock_connector_ingest",
		"feedstock_ingest", "feedstock_search",
	} {
		rec := env.callTool(name, map[string]any{"file_id": testFileID, "project_id": testProjectID})
		body := expectRPCError(t, rec, http.StatusOK, rpcInvalidParams)
		if got := asMap(t, body["error"], "error")["message"]; got != "Unknown tool: "+name {
			t.Fatalf("unknown tool %q: got message %v", name, got)
		}
	}
	if len(env.center.allRequests()) != before {
		t.Fatalf("unknown tools must not call the center")
	}
}

func TestLoggingHygiene(t *testing.T) {
	env := newTestEnv(t)
	env.center.respond("/api/v1/search", &CenterResponse{Status: 200, Body: []byte(`{"schema_version":"1","items":[],"page":1,"page_size":10,"total":0}`)})
	env.center.respond("/api/v1/auth/me", &CenterResponse{Status: 200, Body: []byte(`{"user_id":"` + testUserID + `"}`)})
	env.center.respond("/api/v1/grants/create", &CenterResponse{Status: 201, Body: []byte(`{"grant_id":"` + testGrantID + `","resources":[{"type":"file","id":"` + testFileID + `"}],"subject":{"type":"user","id":"` + testUserID + `"},"action":"fetch_raw","state":"pending","purpose":"SECRET-PURPOSE-88","created_at":"` + testUpdatedAt + `"}`)})

	qMarker := "UNIQUE-Q-MARKER-91"
	tagMarker := "SECRET-TAG-77"
	purposeMarker := "SECRET-PURPOSE-88"
	wrongPAT := "fspat_wrong_pat_0123456789abcdef"

	// initialize
	env.postMCP(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	// search with markers
	env.postMCP(map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "feedstock_search_projects", "arguments": map[string]any{"q": qMarker, "tags": []any{tagMarker}}},
	})
	// invalid args
	env.callTool("feedstock_search_projects", map[string]any{"q": qMarker, "rrf_k": 7})
	// request access with purpose marker
	env.callTool("feedstock_request_access", map[string]any{
		"resource_type": "file", "resource_id": testFileID, "action": "fetch_raw", "purpose": purposeMarker,
	})
	// local read-only tools (guide text and work root path must not be logged)
	env.callTool("feedstock_get_ingest_guide", map[string]any{})
	env.callTool("feedstock_get_ingest_work_root", map[string]any{})
	// auth failure
	request := env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":10,"method":"ping"}`))
	request.Header.Set("Authorization", "Bearer "+wrongPAT)
	env.serve(request)
	// request-id injection attempt
	request = env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":11,"method":"ping"}`))
	request.Header.Set("X-Request-Id", `bad id {"injected":true}`)
	env.serve(request)

	logs := env.logs.String()
	for _, secret := range []string{testPAT, wrongPAT, qMarker, tagMarker, purposeMarker, "Bearer ", "Authorization", "injected", "## 1. 范围", "content_hash", env.dir} {
		if strings.Contains(logs, secret) {
			t.Fatalf("MCP logs must not contain %q:\n%s", secret, logs)
		}
	}

	allowedKeys := map[string]bool{
		"time": true, "level": true, "msg": true, "request_id": true, "method": true, "path": true,
		"status": true, "duration_ms": true, "code": true, "tool": true, "error_name": true, "error_code": true,
	}
	records := env.logRecords()
	requestLogs := 0
	for _, record := range records {
		for key := range record {
			if !allowedKeys[key] {
				t.Fatalf("unexpected log field %q in %v", key, record)
			}
		}
		if record["msg"] == "request completed" {
			requestLogs++
			if record["method"] != "POST" || record["path"] != Path {
				t.Fatalf("request log metadata: %v", record)
			}
			if rid, _ := record["request_id"].(string); !validRequestID(rid) {
				t.Fatalf("request log request_id invalid: %v", record["request_id"])
			}
			if _, ok := record["duration_ms"].(float64); !ok {
				t.Fatalf("request log duration_ms must be numeric: %v", record["duration_ms"])
			}
		}
	}
	if requestLogs < 6 {
		t.Fatalf("every /mcp request must produce a request log, got %d", requestLogs)
	}

	toolLogs := 0
	invalidArgLogs := 0
	for _, record := range records {
		if record["msg"] != "mcp tool call" {
			continue
		}
		toolLogs++
		if _, ok := record["tool"].(string); !ok {
			t.Fatalf("tool log missing tool name: %v", record)
		}
		if rid, _ := record["request_id"].(string); !validRequestID(rid) {
			t.Fatalf("tool log request_id invalid: %v", record["request_id"])
		}
		if record["code"] == "mcp.invalid_arguments" {
			invalidArgLogs++
		}
	}
	if toolLogs < 5 || invalidArgLogs < 1 {
		t.Fatalf("expected tool logs (>=5) and invalid argument code logs (>=1), got %d/%d", toolLogs, invalidArgLogs)
	}

	// A valid client-supplied request id is echoed and logged.
	request = env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":12,"method":"ping"}`))
	request.Header.Set("X-Request-Id", "client-req-123")
	rec := env.serve(request)
	expectHeader(t, rec, "X-Request-Id", "client-req-123")
	found := false
	for _, record := range env.logRecords() {
		if record["request_id"] == "client-req-123" {
			found = true
		}
	}
	if !found {
		t.Fatalf("custom request id must be logged")
	}
}

// Ensure the test file keeps encoding/json imported for raw payload helpers.
var _ = json.Marshal

package mcp

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func specMCPDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join("..", "..", "..", "..", "spec", "mcp")
	if _, err := os.Stat(filepath.Join(dir, "tools.json")); err != nil {
		t.Fatalf("spec/mcp not found relative to package dir: %v", err)
	}
	return dir
}

func readSpecJSON(t *testing.T, path string) any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return value
}

func TestEmbeddedContractMirrorsSpec(t *testing.T) {
	dir := specMCPDir(t)
	if want := readSpecJSON(t, filepath.Join(dir, "tools.json")); !reflect.DeepEqual(readSpecJSON(t, filepath.Join(dir, "tools.json")), want) {
		t.Fatalf("tools.json is not valid JSON")
	}
	var embeddedToolsRaw any
	if err := json.Unmarshal(toolsJSON, &embeddedToolsRaw); err != nil {
		t.Fatalf("embedded tools.json: %v", err)
	}
	if specTools := readSpecJSON(t, filepath.Join(dir, "tools.json")); !reflect.DeepEqual(embeddedToolsRaw, specTools) {
		t.Fatalf("embedded contract/tools.json differs from spec/mcp/tools.json; copy the spec file into the package")
	}
	var embeddedServerValue any
	if err := json.Unmarshal(serverJSON, &embeddedServerValue); err != nil {
		t.Fatalf("embedded server.json: %v", err)
	}
	if specServer := readSpecJSON(t, filepath.Join(dir, "server.json")); !reflect.DeepEqual(embeddedServerValue, specServer) {
		t.Fatalf("embedded contract/server.json differs from spec/mcp/server.json; copy the spec file into the package")
	}
	if len(embeddedTools.Tools) != 3 {
		t.Fatalf("expected exactly 3 tools, got %d", len(embeddedTools.Tools))
	}
	for index, name := range embeddedServer.ToolOrder {
		if embeddedTools.Tools[index].Name != name {
			t.Fatalf("tool order mismatch at %d: %s vs %s", index, embeddedTools.Tools[index].Name, name)
		}
	}
}

func TestToolsListMatchesSpecExactly(t *testing.T) {
	env := newTestEnv(t)
	rec := env.postMCP(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
	body := expectRPC(t, rec, http.StatusOK)
	result := asMap(t, body["result"], "result")
	if _, present := result["nextCursor"]; present {
		t.Fatalf("tools/list must not paginate")
	}
	specTools := readSpecJSON(t, filepath.Join(specMCPDir(t), "tools.json"))
	assertEqualJSON(t, map[string]any(result), specTools)

	blob := string(mustJSON(t, result))
	if strings.Contains(blob, "saved_path") {
		t.Fatalf("download fields must not appear in tools/list")
	}
	tools := asSlice(t, result["tools"], "tools")
	wantOrder := []string{"feedstock_search_projects", "feedstock_get_project", "feedstock_request_access"}
	if len(tools) != len(wantOrder) {
		t.Fatalf("tool count: got %d", len(tools))
	}
	for index, name := range wantOrder {
		tool := asMap(t, tools[index], "tool")
		if tool["name"] != name {
			t.Fatalf("tool order at %d: got %v, want %s", index, tool["name"], name)
		}
		if strings.Contains(tool["name"].(string), "download") {
			t.Fatalf("download tool must not be listed")
		}
	}
}

func TestInitializeMatchesSpec(t *testing.T) {
	env := newTestEnv(t)
	rec := env.initialize("2025-11-25")
	body := expectRPC(t, rec, http.StatusOK)
	result := asMap(t, body["result"], "result")

	server := asMap(t, readSpecJSON(t, filepath.Join(specMCPDir(t), "server.json")), "server.json")
	expectedResult := asMap(t, server["initialize_result"], "initialize_result")
	assertEqualJSON(t, result, expectedResult)

	serverInfo := asMap(t, result["serverInfo"], "serverInfo")
	if serverInfo["name"] != "feedstock_mcp" {
		t.Fatalf("serverInfo.name: got %v", serverInfo["name"])
	}
	if serverInfo["version"] != expectedResult["serverInfo"].(map[string]any)["version"] {
		t.Fatalf("serverInfo.version must follow the contract version")
	}
	instructions, _ := result["instructions"].(string)
	for _, needle := range []string{
		"feedstock_search_projects", "feedstock_get_project", "feedstock_request_access",
		"feedstock-connector-download --project-id <uuid> --file-id <uuid> --out <path>",
		"PAT", "HTTP 回环", "ca trust",
	} {
		if !strings.Contains(instructions, needle) {
			t.Fatalf("instructions must mention %q", needle)
		}
	}
	if strings.Contains(instructions, "feedstock_download_file") {
		t.Fatalf("instructions must not name a removed download tool")
	}

	// initialize example mirrors server.json.
	example := asMap(t, readSpecJSON(t, filepath.Join(specMCPDir(t), "examples", "initialize.result.json")), "example")
	if !reflect.DeepEqual(example["result"], expectedResult) {
		t.Fatalf("initialize example differs from server.json")
	}

	// serverInfo.version comes from the connector version and can be overridden by the embedder.
	env9 := newTestEnv(t, func(options *envOptions) { options.handlerOpts = append(options.handlerOpts, WithVersion("9.9.9")) })
	body = expectRPC(t, env9.initialize("2025-11-25"), http.StatusOK)
	if asMap(t, asMap(t, body["result"], "result")["serverInfo"], "serverInfo")["version"] != "9.9.9" {
		t.Fatalf("WithVersion must override serverInfo.version")
	}

	// Supported revisions are echoed; unsupported requested versions fall back to the default.
	for _, version := range []string{"2025-11-25", "2025-06-18"} {
		body = expectRPC(t, env.initialize(version), http.StatusOK)
		if asMap(t, body["result"], "result")["protocolVersion"] != version {
			t.Fatalf("initialize must echo supported version %s", version)
		}
	}
	body = expectRPC(t, env.initialize("2026-07-28"), http.StatusOK)
	if asMap(t, body["result"], "result")["protocolVersion"] != "2025-11-25" {
		t.Fatalf("unsupported initialize version must fall back to 2025-11-25")
	}
}

func TestExamplesValidateAgainstSchemas(t *testing.T) {
	dir := specMCPDir(t)
	toolsValue := asMap(t, readSpecJSON(t, filepath.Join(dir, "tools.json")), "tools.json")
	tools := asSlice(t, toolsValue["tools"], "tools")
	errorSchema := asMap(t, readSpecJSON(t, filepath.Join(dir, "schemas", "tool-error.json")), "tool-error")
	parsedErrorSchema := decodeSchema(t, errorSchema)

	for _, rawTool := range tools {
		tool := asMap(t, rawTool, "tool")
		name := tool["name"].(string)
		base := map[string]string{
			"feedstock_search_projects": "search_projects",
			"feedstock_get_project":     "get_project",
			"feedstock_request_access":  "request_access",
		}[name]
		if base == "" {
			t.Fatalf("unexpected tool %s", name)
		}
		inputSchema := decodeSchema(t, asMap(t, tool["inputSchema"], "inputSchema"))
		outputSchema := decodeSchema(t, asMap(t, tool["outputSchema"], "outputSchema"))

		request := asMap(t, readSpecJSON(t, filepath.Join(dir, "examples", base+".request.json")), "request")
		if request["method"] != "tools/call" {
			t.Fatalf("%s request example method", base)
		}
		params := asMap(t, request["params"], "params")
		if params["name"] != name {
			t.Fatalf("%s request example tool name", base)
		}
		if issues := validateSchemaValue(inputSchema, params["arguments"]); len(issues) > 0 {
			t.Fatalf("%s request example fails inputSchema: %v", base, issues)
		}

		result := asMap(t, readSpecJSON(t, filepath.Join(dir, "examples", base+".result.json")), "result")
		resultBody := asMap(t, result["result"], "result.result")
		if resultBody["isError"] != false {
			t.Fatalf("%s result example must be a success", base)
		}
		structured := asMap(t, resultBody["structuredContent"], "structuredContent")
		if issues := validateSchemaValue(outputSchema, structured); len(issues) > 0 {
			t.Fatalf("%s result example fails outputSchema: %v", base, issues)
		}
		content := asSlice(t, resultBody["content"], "content")
		if len(content) != 1 || asMap(t, content[0], "content[0]")["type"] != "text" {
			t.Fatalf("%s result example content shape", base)
		}
		text := asMap(t, content[0], "content[0]")["text"].(string)
		var parsed any
		if err := json.Unmarshal([]byte(text), &parsed); err != nil {
			t.Fatalf("%s result example text is not JSON: %v", base, err)
		}
		if !reflect.DeepEqual(parsed, structured) {
			t.Fatalf("%s result example text does not equal structuredContent", base)
		}
		if structured["schema_version"] != "1" {
			t.Fatalf("%s result example schema_version", base)
		}
		if rid, _ := structured["request_id"].(string); !validRequestID(rid) {
			t.Fatalf("%s result example request_id", base)
		}
	}

	// Error examples validate against schemas/tool-error.json and carry no structuredContent.
	for _, base := range []string{"invalid_arguments", "resource_not_found"} {
		result := asMap(t, readSpecJSON(t, filepath.Join(dir, "examples", base+".result.json")), "result")
		resultBody := asMap(t, result["result"], "result.result")
		if resultBody["isError"] != true {
			t.Fatalf("%s error example must set isError=true", base)
		}
		if _, present := resultBody["structuredContent"]; present {
			t.Fatalf("%s error example must not include structuredContent", base)
		}
		content := asSlice(t, resultBody["content"], "content")
		text := asMap(t, content[0], "content[0]")["text"].(string)
		var errObject map[string]any
		if err := json.Unmarshal([]byte(text), &errObject); err != nil {
			t.Fatalf("%s error example text is not JSON: %v", base, err)
		}
		if issues := validateSchemaValue(parsedErrorSchema, errObject); len(issues) > 0 {
			t.Fatalf("%s error example fails tool-error schema: %v", base, issues)
		}
	}
}

func decodeSchema(t *testing.T, value map[string]any) *Schema {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal schema: %v", err)
	}
	var schema Schema
	if err := decodeJSONWithNumbers(data, &schema); err != nil {
		t.Fatalf("decode schema: %v", err)
	}
	schema.prepare()
	return &schema
}

func TestExamplesRoundTripThroughHandler(t *testing.T) {
	dir := specMCPDir(t)

	// invalid_arguments example: same tool arguments produce the same safe message.
	invalidReq := asMap(t, readSpecJSON(t, filepath.Join(dir, "examples", "invalid_arguments.request.json")), "request")
	invalidParams := asMap(t, invalidReq["params"], "params")
	invalidResultBody := asMap(t, asMap(t, readSpecJSON(t, filepath.Join(dir, "examples", "invalid_arguments.result.json")), "result")["result"], "result.result")
	invalidContent := asSlice(t, invalidResultBody["content"], "content")
	expectedText := asMap(t, invalidContent[0], "content[0]")["text"].(string)
	var expectedErr map[string]any
	_ = json.Unmarshal([]byte(expectedText), &expectedErr)
	env := newTestEnv(t)
	err := expectToolError(t, env.callTool(invalidParams["name"].(string), invalidParams["arguments"]), expectedErr["code"].(string), expectedErr["message"].(string))
	if err["request_id"] == "" {
		t.Fatalf("invalid_arguments example round-trip missing request_id")
	}

	// resource_not_found example: center problem maps to the same code, message and request_id.
	notFoundReq := asMap(t, readSpecJSON(t, filepath.Join(dir, "examples", "resource_not_found.request.json")), "request")
	notFoundParams := asMap(t, notFoundReq["params"], "params")
	notFoundResultBody := asMap(t, asMap(t, readSpecJSON(t, filepath.Join(dir, "examples", "resource_not_found.result.json")), "result")["result"], "result.result")
	notFoundContent := asSlice(t, notFoundResultBody["content"], "content")
	var notFoundErr map[string]any
	_ = json.Unmarshal([]byte(asMap(t, notFoundContent[0], "content[0]")["text"].(string)), &notFoundErr)
	env.center.respond("/api/v1/projects/detail", problemCenterResponse(t, 404, "resource.not_found", "Resource not found", notFoundErr["message"].(string), notFoundErr["request_id"].(string), ""))
	notFound := expectToolError(t, env.callTool(notFoundParams["name"].(string), notFoundParams["arguments"]), "resource.not_found", notFoundErr["message"].(string))
	if notFound["request_id"] != notFoundErr["request_id"] {
		t.Fatalf("resource_not_found request_id: got %v, want %v", notFound["request_id"], notFoundErr["request_id"])
	}

	// search_projects example: live result equals the example when the center echoes the example request_id.
	searchReq := asMap(t, readSpecJSON(t, filepath.Join(dir, "examples", "search_projects.request.json")), "request")
	searchParams := asMap(t, searchReq["params"], "params")
	searchResult := asMap(t, asMap(t, readSpecJSON(t, filepath.Join(dir, "examples", "search_projects.result.json")), "result")["result"], "result")
	searchStructured := asMap(t, searchResult["structuredContent"], "structuredContent")
	env.center.route("/api/v1/search", func(record recordedCenterRequest) (*CenterResponse, error) {
		return jsonCenterResponse(t, 200, searchStructured, searchStructured["request_id"].(string)), nil
	})
	got := toolSuccess(t, env.callTool(searchParams["name"].(string), searchParams["arguments"]))
	assertEqualJSON(t, got, searchStructured)

	// get_project example: live result equals the example (schema_version/request_id added by MCP).
	getReq := asMap(t, readSpecJSON(t, filepath.Join(dir, "examples", "get_project.request.json")), "request")
	getParams := asMap(t, getReq["params"], "params")
	getResult := asMap(t, asMap(t, readSpecJSON(t, filepath.Join(dir, "examples", "get_project.result.json")), "result")["result"], "result")
	getStructured := asMap(t, getResult["structuredContent"], "structuredContent")
	detailBody := map[string]any{}
	for key, value := range getStructured {
		if key == "schema_version" || key == "request_id" {
			continue
		}
		detailBody[key] = value
	}
	env.center.route("/api/v1/projects/detail", func(record recordedCenterRequest) (*CenterResponse, error) {
		return jsonCenterResponse(t, 200, detailBody, getStructured["request_id"].(string)), nil
	})
	got = toolSuccess(t, env.callTool(getParams["name"].(string), getParams["arguments"]))
	assertEqualJSON(t, got, getStructured)

	// request_access example: live result equals the example; /auth/me yields the example subject.
	accessReq := asMap(t, readSpecJSON(t, filepath.Join(dir, "examples", "request_access.request.json")), "request")
	accessParams := asMap(t, accessReq["params"], "params")
	accessResult := asMap(t, asMap(t, readSpecJSON(t, filepath.Join(dir, "examples", "request_access.result.json")), "result")["result"], "result")
	accessStructured := asMap(t, accessResult["structuredContent"], "structuredContent")
	subjectID := asMap(t, accessStructured["subject"], "subject")["id"].(string)
	grantBody := map[string]any{}
	for key, value := range accessStructured {
		if key == "schema_version" || key == "request_id" {
			continue
		}
		grantBody[key] = value
	}
	env.center.respond("/api/v1/auth/me", jsonCenterResponse(t, 200, map[string]any{"user_id": subjectID}, ""))
	env.center.route("/api/v1/grants/create", func(record recordedCenterRequest) (*CenterResponse, error) {
		return jsonCenterResponse(t, 201, grantBody, accessStructured["request_id"].(string)), nil
	})
	got = toolSuccess(t, env.callTool(accessParams["name"].(string), accessParams["arguments"]))
	assertEqualJSON(t, got, accessStructured)
}

func TestSchemaHelpers(t *testing.T) {
	// UUID normalization and zero UUID rejection.
	for _, raw := range []string{testProjectID, strings.ToUpper(testProjectID)} {
		if normalized, ok := normalizeUUID(raw); !ok || normalized != testProjectID {
			t.Fatalf("normalizeUUID(%q) = %q, %v", raw, normalized, ok)
		}
	}
	for _, raw := range []string{zeroUUID, "bad", "", "0b6f3c2e5f0a4d1e9a772c8f1d4b6e01"} {
		if _, ok := normalizeUUID(raw); ok {
			t.Fatalf("normalizeUUID(%q) should fail", raw)
		}
	}

	// RFC 3339 normalization: offsets, fractional seconds, trimming trailing zeros, invalid dates.
	valid := []struct {
		raw  string
		want string
	}{
		{"2026-12-18T16:30:00+08:00", "2026-12-18T08:30:00Z"},
		{"2026-12-18T17:00:00.123456789+08:00", "2026-12-18T09:00:00.123456789Z"},
		{"2026-12-18T08:30:00.120000Z", "2026-12-18T08:30:00.12Z"},
		{"2026-12-17T23:00:00-02:00", "2026-12-18T01:00:00Z"},
		{"2024-02-29T00:00:00Z", "2024-02-29T00:00:00Z"},
		{"2026-01-01T00:00:00.000000001Z", "2026-01-01T00:00:00.000000001Z"},
	}
	for _, testCase := range valid {
		got, ok := normalizeDateTime(testCase.raw)
		if !ok || got != testCase.want {
			t.Fatalf("normalizeDateTime(%q) = %q, %v; want %q", testCase.raw, got, ok, testCase.want)
		}
	}
	for _, raw := range []string{
		"2026-12-18", "2026-02-30T00:00:00Z", "2026-02-29T00:00:00Z", "2026-13-01T00:00:00Z",
		"2026-12-18T24:00:00Z", "2026-12-18T00:60:00Z", "2026-12-18T00:00:60Z",
		"2026-12-18T00:00:00+24:00", "2026-12-18T00:00:00+00:60", "2026-12-18T00:00:00z",
		"2026-12-18T00:00:00.1234567890Z", "2026-12-18 00:00:00Z",
	} {
		if got, ok := normalizeDateTime(raw); ok {
			t.Fatalf("normalizeDateTime(%q) should fail, got %q", raw, got)
		}
	}
	if cmp, ok := compareRFC3339("2026-12-18T08:30:00Z", "2026-12-18T16:30:00+08:00"); !ok || cmp != 0 {
		t.Fatalf("compareRFC3339 equal instants: cmp=%d ok=%v", cmp, ok)
	}
	if cmp, ok := compareRFC3339("2026-12-18T08:30:00Z", "2026-12-18T08:30:00.000000001Z"); !ok || cmp != -1 {
		t.Fatalf("compareRFC3339 fractional: cmp=%d ok=%v", cmp, ok)
	}

	// sanitizeMessage: control characters → spaces, trim, 512 code point cap, fallback.
	cleaned := sanitizeMessage("bad\x00detail\nwith\tcontrol "+strings.Repeat("x", 700), "fallback")
	if strings.ContainsAny(cleaned, "\x00\n\t") || len([]rune(cleaned)) > 512 || !strings.HasPrefix(cleaned, "bad detail with control") {
		t.Fatalf("sanitizeMessage result invalid: %q", cleaned)
	}
	if got := sanitizeMessage(" \x00\n ", "fallback"); got != "fallback" {
		t.Fatalf("sanitizeMessage fallback: got %q", got)
	}

	// validateSchemaValue: integer-valued numbers accepted, unsafe integers and fractions rejected.
	tool := embeddedTools.byName["feedstock_search_projects"]
	for _, args := range []map[string]any{
		{"top_k": float64(5), "page": float64(2)},
	} {
		if issues := validateSchemaValue(tool.InputSchema, args); len(issues) != 0 {
			t.Fatalf("valid args rejected: %v", issues)
		}
	}
	integerSchema := &Schema{Type: "integer", Minimum: floatPtr(1), Maximum: floatPtr(200)}
	integerSchema.prepare()
	for _, raw := range []string{"1", "1.0", "1e2", "200"} {
		var value any
		_ = decodeJSONWithNumbers([]byte(raw), &value)
		if issues := validateSchemaValue(integerSchema, value); len(issues) != 0 {
			t.Fatalf("integer %s rejected: %v", raw, issues)
		}
	}
	for _, raw := range []string{"0", "201", "1.5", `"5"`, "true", "9007199254740992", "1e20", "null"} {
		var value any
		_ = decodeJSONWithNumbers([]byte(raw), &value)
		if issues := validateSchemaValue(integerSchema, value); len(issues) == 0 {
			t.Fatalf("integer %s should be rejected", raw)
		}
	}

	// Array count precedes item validation; required fields precede sorted keys.
	arraySchema := &Schema{Type: "array", MaxItems: intPtr(1), Items: &Schema{Type: "string", MinLength: intPtr(2)}}
	arraySchema.prepare()
	if issues := validateSchemaValue(arraySchema, []any{"a", "b"}); len(issues) != 3 || issues[0].Reason != "must contain at most 1 items" || issues[1].Field != "[0]" || issues[2].Field != "[1]" {
		t.Fatalf("array issue ordering: %v", issues)
	}

	// projectToSchema drops undeclared fields and keeps missing fields missing.
	outputSchema := embeddedTools.byName["feedstock_get_project"].OutputSchema
	projected, err := projectToSchema(outputSchema, map[string]any{
		"project_id":     testProjectID,
		"extra_field":    "drop-me",
		"owner":          map[string]any{"user_id": testUserID, "display_name": "Owner", "extra": "drop"},
		"unknown_object": map[string]any{"a": float64(1)},
	})
	if err != nil {
		t.Fatalf("projectToSchema: %v", err)
	}
	projectedMap := projected.(map[string]any)
	if _, present := projectedMap["extra_field"]; present {
		t.Fatalf("projectToSchema kept undeclared field")
	}
	owner := projectedMap["owner"].(map[string]any)
	if _, present := owner["extra"]; present || len(owner) != 2 {
		t.Fatalf("projectToSchema nested projection: %v", owner)
	}
	if _, present := projectedMap["files"]; present {
		t.Fatalf("projectToSchema must keep missing fields missing")
	}
}

func TestContentTypeAndAcceptHelpers(t *testing.T) {
	for _, raw := range []string{"application/json", "application/json; charset=utf-8", "Application/JSON", `application/json; charset="utf-8"`} {
		if !validRequestContentType(raw) {
			t.Fatalf("valid content type rejected: %q", raw)
		}
	}
	for _, raw := range []string{"", "text/plain", "application/x-www-form-urlencoded", "application/json; charset=latin-1", "application/json; bad", "application/json; charset"} {
		if validRequestContentType(raw) {
			t.Fatalf("invalid content type accepted: %q", raw)
		}
	}
	acceptCases := []struct {
		values []string
		want   bool
	}{
		{[]string{"application/json"}, true},
		{[]string{"application/json, text/event-stream"}, true},
		{[]string{"*/*"}, true},
		{[]string{"application/*"}, true},
		{[]string{"text/event-stream, application/json;q=0.5"}, true},
		{[]string{"application/json, */*;q=0"}, true},
		{[]string{"application/json;q=0"}, false},
		{[]string{"application/json;q=0, */*;q=0"}, false},
		{[]string{"application/*;q=0"}, false},
		{[]string{"text/event-stream"}, false},
		{[]string{"text/html"}, false},
		{[]string{"application/json;q=2"}, false},
		{nil, false},
		{[]string{""}, false},
	}
	for _, testCase := range acceptCases {
		if got := acceptsJSON(testCase.values); got != testCase.want {
			t.Fatalf("acceptsJSON(%v) = %v, want %v", testCase.values, got, testCase.want)
		}
	}
	for _, raw := range []string{"gzip", "identity, gzip", ""} {
		if acceptableContentEncoding([]string{raw}) {
			t.Fatalf("content encoding %q must be rejected", raw)
		}
	}
	if !acceptableContentEncoding(nil) || !acceptableContentEncoding([]string{"identity"}) || !acceptableContentEncoding([]string{" Identity "}) {
		t.Fatalf("identity/absent content encoding must be accepted")
	}
}

func floatPtr(value float64) *float64 { return &value }
func intPtr(value int) *int           { return &value }

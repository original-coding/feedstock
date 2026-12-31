package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/original-coding/feedstock/src/internal/connector/config"
)

const (
	testPAT        = "fspat_test_connector_pat_0123456789abcdef"
	testPassword   = "fspat_second_valid_pat_0123456789abcdef"
	testPort       = 9045
	testListenPort = 9044
	testCenterURL  = "https://127.0.0.1:9443"

	testProjectID   = "0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01"
	testOtherID     = "11111111-2222-4333-8444-555555555555"
	testConnectorID = "6a1d2c3b-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	testFileID      = "9c8b7a65-4321-4fed-8cba-0123456789ab"
	testOtherFileID = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	testUserID      = "2a3b4c5d-6e7f-4809-9a1b-2c3d4e5f6a7b"
	testOtherUserID = "3b4c5d6e-7f80-491a-9b2c-3d4e5f6a7b8c"
	testGrantID     = "4d5e6f70-8a9b-4c1d-9e2f-3a4b5c6d7e8f"
	testHash        = "6db23940dd6bb612ae795b188cb2542a5c6eca991ba35e467f7f66d088f0aaa7"
	testUpdatedAt   = "2026-12-18T08:30:00Z"
	testExpiresAt   = "2026-12-25T09:10:00Z"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type recordedCenterRequest struct {
	Ctx       context.Context
	Path      string
	Query     url.Values
	Body      any
	BodyRaw   []byte
	PAT       string
	RequestID string
}

func cloneValues(values url.Values) url.Values {
	if values == nil {
		return nil
	}
	out := make(url.Values, len(values))
	for key, entries := range values {
		out[key] = append([]string(nil), entries...)
	}
	return out
}

type fakeCenter struct {
	mu       sync.Mutex
	requests []recordedCenterRequest
	routes   map[string]func(recordedCenterRequest) (*CenterResponse, error)
}

func newFakeCenter() *fakeCenter {
	return &fakeCenter{routes: make(map[string]func(recordedCenterRequest) (*CenterResponse, error))}
}

func (f *fakeCenter) route(path string, handler func(recordedCenterRequest) (*CenterResponse, error)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.routes[path] = handler
}

// respond registers a fixed response for a path.
func (f *fakeCenter) respond(path string, res *CenterResponse) {
	f.route(path, func(recordedCenterRequest) (*CenterResponse, error) { return res, nil })
}

func (f *fakeCenter) Post(ctx context.Context, pat, suffix string, query url.Values, body any, requestID string) (*CenterResponse, error) {
	var bodyRaw []byte
	if body != nil {
		bodyRaw, _ = json.Marshal(body)
	}
	record := recordedCenterRequest{
		Ctx:       ctx,
		Path:      suffix,
		Query:     cloneValues(query),
		Body:      body,
		BodyRaw:   bodyRaw,
		PAT:       pat,
		RequestID: requestID,
	}
	f.mu.Lock()
	f.requests = append(f.requests, record)
	handler := f.routes[suffix]
	f.mu.Unlock()
	if handler == nil {
		return nil, errCenterTestRouteMissing
	}
	return handler(record)
}

type centerTestError string

func (e centerTestError) Error() string { return string(e) }

const errCenterTestRouteMissing = centerTestError("no fake center route for path")

func (f *fakeCenter) requestsFor(path string) []recordedCenterRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedCenterRequest, 0, len(f.requests))
	for _, request := range f.requests {
		if request.Path == path {
			out = append(out, request)
		}
	}
	return out
}

func (f *fakeCenter) allRequests() []recordedCenterRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedCenterRequest(nil), f.requests...)
}

func (f *fakeCenter) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = nil
}

type envOptions struct {
	center          *fakeCenter
	dir             string
	patFile         string
	writePAT        bool
	patContent      string
	configure       func(*config.Config, string)
	logger          *slog.Logger
	handlerOpts     []Option
	mcpPort         int
	useConfigCenter bool
	// workRootEnv sets FEEDSTOCK_CONNECTOR_WORK_ROOT for the test; nil means empty
	// (the environment is isolated on every newTestEnv call).
	workRootEnv *string
	// workRoot injects WithWorkRoot; nil means resolve from env/dataDir.
	workRoot *string
}

func strPtr(value string) *string { return &value }

type testEnv struct {
	t        *testing.T
	handler  *Handler
	dir      string
	patFile  string
	center   *fakeCenter
	cfg      *config.Config
	logs     *syncBuffer
	mcpPort  int
	extraOpt []Option
}

func testConfig(dir string) *config.Config {
	return &config.Config{
		ConnectorID:         testConnectorID,
		Credential:          "fsc_test_connector_credential_0123456789abcdef",
		CenterURL:           testCenterURL,
		ListenHost:          "127.0.0.1",
		ListenPort:          testListenPort,
		MCPListenPort:       testPort,
		LocalAPIURL:         "https://127.0.0.1:9044",
		StorageDir:          filepath.Join(dir, "storage"),
		SoftwareVersion:     "0.2.0",
		HeartbeatIntervalMS: 15000,
	}
}

func newTestEnv(t *testing.T, opts ...func(*envOptions)) *testEnv {
	t.Helper()
	dir := t.TempDir()
	options := &envOptions{writePAT: true, patContent: testPAT + "\n", mcpPort: testPort}
	for _, opt := range opts {
		opt(options)
	}
	if options.dir != "" {
		dir = options.dir
	}
	patFile := options.patFile
	if patFile == "" {
		patFile = filepath.Join(dir, "secrets", "pat.txt")
	}
	if options.writePAT {
		if err := os.MkdirAll(filepath.Dir(patFile), 0o700); err != nil {
			t.Fatalf("mkdir pat dir: %v", err)
		}
		if err := os.WriteFile(patFile, []byte(options.patContent), 0o600); err != nil {
			t.Fatalf("write pat: %v", err)
		}
	}
	center := options.center
	if center == nil && !options.useConfigCenter {
		center = newFakeCenter()
	}
	cfg := testConfig(dir)
	if options.mcpPort != 0 {
		cfg.MCPListenPort = options.mcpPort
	}
	if options.configure != nil {
		options.configure(cfg, dir)
	}
	logs := &syncBuffer{}
	logger := options.logger
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(logs, nil))
	}
	workRootEnv := ""
	if options.workRootEnv != nil {
		workRootEnv = *options.workRootEnv
	}
	t.Setenv(workRootEnvVar, workRootEnv)
	handlerOpts := []Option{WithPATFile(patFile)}
	if center != nil {
		handlerOpts = append([]Option{WithCenter(center)}, handlerOpts...)
	}
	if options.workRoot != nil {
		handlerOpts = append(handlerOpts, WithWorkRoot(*options.workRoot))
	}
	handlerOpts = append(handlerOpts, options.handlerOpts...)
	handler, err := NewHandler(cfg, dir, logger, handlerOpts...)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return &testEnv{
		t:        t,
		handler:  handler,
		dir:      dir,
		patFile:  patFile,
		center:   center,
		cfg:      cfg,
		logs:     logs,
		mcpPort:  cfg.MCPListenPort,
		extraOpt: options.handlerOpts,
	}
}

func itoa(value int) string {
	return strconv.Itoa(value)
}

func (e *testEnv) reset() {
	e.center.reset()
}

func (e *testEnv) host() string {
	return "127.0.0.1:" + strconv.Itoa(e.mcpPort)
}

// newRequest builds a POST /mcp request satisfying all transport checks; tests
// mutate headers/fields to exercise rejection paths.
func (e *testEnv) newRequest(method, path string, body []byte) *http.Request {
	target := "http://" + e.host() + path
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request := httptest.NewRequest(method, target, reader)
	request.RemoteAddr = "127.0.0.1:54321"
	request.Host = e.host()
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		request.Header.Set("Authorization", "Bearer "+testPAT)
		request.Header.Set("MCP-Protocol-Version", "2025-11-25")
	}
	return request
}

func (e *testEnv) serve(request *http.Request) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	e.handler.ServeHTTP(recorder, request)
	return recorder
}

func (e *testEnv) postRaw(raw []byte) *httptest.ResponseRecorder {
	request := e.newRequest(http.MethodPost, Path, raw)
	return e.serve(request)
}

func (e *testEnv) postMCP(payload any) *httptest.ResponseRecorder {
	body, err := json.Marshal(payload)
	if err != nil {
		e.t.Fatalf("marshal payload: %v", err)
	}
	return e.postRaw(body)
}

func (e *testEnv) callTool(name string, args any) *httptest.ResponseRecorder {
	params := map[string]any{"name": name}
	if args != nil {
		params["arguments"] = args
	}
	return e.postMCP(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  params,
	})
}

func (e *testEnv) callToolWithID(id any, name string, args any) *httptest.ResponseRecorder {
	params := map[string]any{"name": name}
	if args != nil {
		params["arguments"] = args
	}
	return e.postMCP(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "tools/call",
		"params":  params,
	})
}

func (e *testEnv) initialize(protocolVersion string) *httptest.ResponseRecorder {
	return e.postMCP(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "example-agent", "version": "1.0.0"},
		},
	})
}

// decodeMap decodes a JSON response body; numbers become float64.
func decodeMap(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &value); err != nil {
		t.Fatalf("decode response body %q: %v", recorder.Body.String(), err)
	}
	return value
}

func asMap(t *testing.T, value any, label string) map[string]any {
	t.Helper()
	object, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("%s: expected object, got %T (%v)", label, value, value)
	}
	return object
}

func asSlice(t *testing.T, value any, label string) []any {
	t.Helper()
	array, ok := value.([]any)
	if !ok {
		t.Fatalf("%s: expected array, got %T (%v)", label, value, value)
	}
	return array
}

func headerOf(recorder *httptest.ResponseRecorder, name string) string {
	return recorder.Header().Get(name)
}

func expectHeader(t *testing.T, recorder *httptest.ResponseRecorder, name, want string) {
	t.Helper()
	if got := recorder.Header().Get(name); got != want {
		t.Fatalf("header %s: got %q, want %q", name, got, want)
	}
}

func expectJSONContentType(t *testing.T, recorder *httptest.ResponseRecorder, status int) {
	t.Helper()
	if recorder.Code != status {
		t.Fatalf("status: got %d, want %d (body=%s)", recorder.Code, status, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type: got %q, want application/json", got)
	}
	if recorder.Header().Get("X-Request-Id") == "" {
		t.Fatalf("missing X-Request-Id")
	}
	if got := recorder.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control: got %q, want no-store", got)
	}
	if recorder.Header().Get("Mcp-Session-Id") != "" {
		t.Fatalf("must not issue Mcp-Session-Id")
	}
	for name := range recorder.Header() {
		if strings.HasPrefix(strings.ToLower(name), "access-control-") {
			t.Fatalf("must not emit CORS header %s", name)
		}
	}
}

func expectProblem(t *testing.T, recorder *httptest.ResponseRecorder, status int, code string) map[string]any {
	t.Helper()
	if recorder.Code != status {
		t.Fatalf("status: got %d, want %d (body=%s)", recorder.Code, status, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Fatalf("Content-Type: got %q, want application/problem+json", got)
	}
	if got := recorder.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control: got %q, want no-store", got)
	}
	rid := recorder.Header().Get("X-Request-Id")
	if rid == "" {
		t.Fatalf("problem response missing X-Request-Id")
	}
	body := decodeMap(t, recorder)
	if statusValue, _ := body["status"].(float64); int(statusValue) != status {
		t.Fatalf("problem status: got %v, want %d", body["status"], status)
	}
	if body["code"] != code {
		t.Fatalf("problem code: got %v, want %s", body["code"], code)
	}
	if body["type"] != "urn:feedstock:error:"+code {
		t.Fatalf("problem type: got %v, want urn:feedstock:error:%s", body["type"], code)
	}
	if body["request_id"] != rid {
		t.Fatalf("problem request_id: got %v, want %s", body["request_id"], rid)
	}
	if body["instance"] != rid {
		t.Fatalf("problem instance: got %v, want %s", body["instance"], rid)
	}
	if title, ok := body["title"].(string); !ok || title == "" {
		t.Fatalf("problem title missing: %v", body["title"])
	}
	for name := range recorder.Header() {
		if strings.HasPrefix(strings.ToLower(name), "access-control-") {
			t.Fatalf("must not emit CORS header %s", name)
		}
	}
	return body
}

func expectRPC(t *testing.T, recorder *httptest.ResponseRecorder, status int) map[string]any {
	t.Helper()
	expectJSONContentType(t, recorder, status)
	body := decodeMap(t, recorder)
	if body["jsonrpc"] != "2.0" {
		t.Fatalf("jsonrpc: got %v, want 2.0", body["jsonrpc"])
	}
	return body
}

func expectRPCError(t *testing.T, recorder *httptest.ResponseRecorder, status int, code int) map[string]any {
	t.Helper()
	body := expectRPC(t, recorder, status)
	errorObject, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected JSON-RPC error, got %v", body)
	}
	if errorCode, _ := errorObject["code"].(float64); int(errorCode) != code {
		t.Fatalf("rpc error code: got %v, want %d", errorObject["code"], code)
	}
	return body
}

func toolResult(t *testing.T, recorder *httptest.ResponseRecorder) (map[string]any, map[string]any) {
	t.Helper()
	body := expectRPC(t, recorder, http.StatusOK)
	result := asMap(t, body["result"], "result")
	content := asSlice(t, result["content"], "content")
	if len(content) != 1 {
		t.Fatalf("content length: got %d, want 1", len(content))
	}
	block := asMap(t, content[0], "content[0]")
	if block["type"] != "text" {
		t.Fatalf("content[0].type: got %v, want text", block["type"])
	}
	text, _ := block["text"].(string)
	var parsed map[string]any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		t.Fatalf("content[0].text is not JSON: %v (%q)", err, text)
	}
	if isError, _ := result["isError"].(bool); isError {
		if _, has := result["structuredContent"]; has {
			t.Fatalf("tool error must not include structuredContent")
		}
		return nil, parsed
	}
	structured := asMap(t, result["structuredContent"], "structuredContent")
	if !reflect.DeepEqual(parsed, structured) {
		t.Fatalf("content[0].text JSON does not equal structuredContent:\ntext=%v\nstructured=%v", parsed, structured)
	}
	return structured, nil
}

func toolSuccess(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	structured, toolErr := toolResult(t, recorder)
	if toolErr != nil {
		t.Fatalf("expected tool success, got error %v", toolErr)
	}
	return structured
}

func toolFailure(t *testing.T, recorder *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if recorder.Code != http.StatusOK {
		t.Fatalf("tool errors must use HTTP 200, got %d (body=%s)", recorder.Code, recorder.Body.String())
	}
	_, toolErr := toolResult(t, recorder)
	if toolErr == nil {
		t.Fatalf("expected tool error, got success")
	}
	if code, _ := toolErr["code"].(string); code == "" {
		t.Fatalf("tool error missing code: %v", toolErr)
	}
	if message, _ := toolErr["message"].(string); message == "" || len([]rune(message)) > MaxToolMessageChars {
		t.Fatalf("tool error message invalid (len=%d): %q", len([]rune(message)), message)
	}
	if rid, _ := toolErr["request_id"].(string); !validRequestID(rid) {
		t.Fatalf("tool error request_id invalid: %v", toolErr["request_id"])
	}
	if len(toolErr) != 3 {
		t.Fatalf("tool error fields: got %v, want exactly code/message/request_id", toolErr)
	}
	return toolErr
}

func expectToolError(t *testing.T, recorder *httptest.ResponseRecorder, code, message string) map[string]any {
	t.Helper()
	toolErr := toolFailure(t, recorder)
	if toolErr["code"] != code {
		t.Fatalf("tool error code: got %v, want %s (message=%v)", toolErr["code"], code, toolErr["message"])
	}
	if message != "" && toolErr["message"] != message {
		t.Fatalf("tool error message: got %q, want %q", toolErr["message"], message)
	}
	return toolErr
}

func (e *testEnv) logRecords() []map[string]any {
	records := make([]map[string]any, 0)
	for _, line := range strings.Split(strings.TrimSpace(e.logs.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err == nil {
			records = append(records, record)
		}
	}
	return records
}

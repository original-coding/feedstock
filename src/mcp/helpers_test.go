package mcp

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const (
	testPAT    = "test-pat-secret-0123456789abcdef"
	testUserID = "2a3b4c5d-6e7f-4809-9a1b-2c3d4e5f6a7b"
	testProjID = "0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01"
	testFileID = "9c8b7a65-4321-4fed-8cba-0123456789ab"
	testConnID = "6a1d2c3b-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	testOwner  = "1f2e3d4c-5b6a-4798-8a9b-0c1d2e3f4a5b"
)

type recordedRequest struct {
	Method string
	Path   string
	Query  url.Values
	Header http.Header
	Body   []byte
}

// testEnv 提供 httptest TLS fake 中心 + fake 连接器、临时 CA 与 0700 下载目录。
type testEnv struct {
	t            *testing.T
	pki          *testPKI
	center       *httptest.Server
	connector    *httptest.Server
	centerURL    string
	connectorURL string
	caFile       string
	downloadDir  string
	pat          string
	patFile      string
	userID       string
	extraArgs    []string

	mu           sync.Mutex
	centerRoutes map[string]http.HandlerFunc
	connHandler  http.HandlerFunc
	centerReqs   []recordedRequest
	connReqs     []recordedRequest
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	pki := newTestPKI(t)
	dir := downloadDir(t)
	patFile := filepath.Join(t.TempDir(), "pat")
	if err := os.WriteFile(patFile, []byte(testPAT+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &testEnv{
		t:            t,
		pki:          pki,
		caFile:       pki.caFile,
		downloadDir:  dir,
		pat:          testPAT,
		patFile:      patFile,
		userID:       testUserID,
		centerRoutes: map[string]http.HandlerFunc{},
	}
	e.centerRoutes["/api/v1/auth/me"] = e.defaultAuthMe
	e.center = startTLSServer(t, pki, http.HandlerFunc(e.handleCenter))
	e.centerURL = e.center.URL
	e.connector = startTLSServer(t, pki, http.HandlerFunc(e.handleConnector))
	e.connectorURL = e.connector.URL
	t.Cleanup(func() {
		e.center.Close()
		e.connector.Close()
	})
	return e
}

func startTLSServer(t *testing.T, pki *testPKI, handler http.Handler) *httptest.Server {
	t.Helper()
	cert, err := tls.X509KeyPair(pki.serverCert.certPEM, pki.serverCert.keyPEM)
	if err != nil {
		t.Fatalf("load test server cert: %v", err)
	}
	srv := httptest.NewUnstartedServer(handler)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	return srv
}

func (e *testEnv) handleCenter(w http.ResponseWriter, r *http.Request) {
	rec := recordRequest(r)
	e.mu.Lock()
	e.centerReqs = append(e.centerReqs, rec)
	h := e.centerRoutes[r.URL.Path]
	e.mu.Unlock()
	if h == nil {
		writeProblemResponse(w, r, http.StatusNotFound, "resource.not_found", "The resource does not exist or is not visible to the caller.", "")
		return
	}
	h(w, r)
}

func (e *testEnv) handleConnector(w http.ResponseWriter, r *http.Request) {
	rec := recordRequest(r)
	e.mu.Lock()
	e.connReqs = append(e.connReqs, rec)
	h := e.connHandler
	e.mu.Unlock()
	if h == nil {
		writeProblemResponse(w, r, http.StatusNotFound, "resource.not_found", "The resource does not exist or is not visible to the caller.", "")
		return
	}
	h(w, r)
}

func recordRequest(r *http.Request) recordedRequest {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	q := url.Values{}
	for k, vs := range r.URL.Query() {
		q[k] = append([]string(nil), vs...)
	}
	return recordedRequest{
		Method: r.Method,
		Path:   r.URL.Path,
		Query:  q,
		Header: r.Header.Clone(),
		Body:   body,
	}
}

func (e *testEnv) onCenter(path string, h http.HandlerFunc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.centerRoutes[path] = h
}

func (e *testEnv) onConnector(h http.HandlerFunc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.connHandler = h
}

func (e *testEnv) centerRequests() []recordedRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]recordedRequest, len(e.centerReqs))
	copy(out, e.centerReqs)
	return out
}

func (e *testEnv) connectorRequests() []recordedRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]recordedRequest, len(e.connReqs))
	copy(out, e.connReqs)
	return out
}

func (e *testEnv) resetRequests() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.centerReqs = nil
	e.connReqs = nil
}

func (e *testEnv) defaultAuthMe(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	if auth != "Bearer "+e.pat {
		if strings.TrimSpace(auth) == "" {
			writeProblemResponse(w, r, http.StatusUnauthorized, "auth.login_required", "A valid access token is required.", "")
			return
		}
		writeProblemResponse(w, r, http.StatusUnauthorized, "auth.token_invalid", "The access token is invalid.", "")
		return
	}
	writeJSONResponse(w, r, http.StatusOK, map[string]any{
		"user_id":      e.userID,
		"username":     "tester",
		"display_name": "测试用户",
		"enabled":      true,
		"is_admin":     false,
		"created_at":   "2026-12-18T00:00:00Z",
	})
}

// stdioArgs 返回指向 fake 中心的 stdio 启动参数（PAT 文件）。
func (e *testEnv) stdioArgs(extra ...string) []string {
	args := []string{
		"--center-url", e.centerURL,
		"--download-dir", e.downloadDir,
		"--ca-file", e.caFile,
		"--pat-file", e.patFile,
	}
	args = append(args, e.extraArgs...)
	return append(args, extra...)
}

// httpConfig 用 CLI 参数解析出指向 fake 中心的 HTTP 配置（PAT 由每个请求携带）。
func (e *testEnv) httpConfig(extra ...string) Config {
	e.t.Helper()
	args := []string{
		"--transport", "http",
		"--center-url", e.centerURL,
		"--download-dir", e.downloadDir,
		"--ca-file", e.caFile,
	}
	args = append(args, extra...)
	cfg, action, err := parseConfig(args, func(string) string { return "" })
	if err != nil || action != actionRun {
		e.t.Fatalf("parse HTTP config: action=%v err=%v", action, err)
	}
	return cfg
}

// runRaw 通过真实 Run 入口运行 stdio，输入给定 JSONL 消息。
func (e *testEnv) runRaw(input string) (lines []map[string]any, raw, stderr string, code int) {
	e.t.Helper()
	var out, errOut bytes.Buffer
	code = Run(context.Background(), e.stdioArgs(), strings.NewReader(input), &out, &errOut, func(string) string { return "" })
	raw = out.String()
	stderr = errOut.String()
	for _, line := range strings.Split(strings.TrimSuffix(raw, "\n"), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			e.t.Fatalf("stdout line is not JSON: %q: %v", line, err)
		}
		lines = append(lines, m)
	}
	return lines, raw, stderr, code
}

// runTool 通过真实 stdio 入口执行 initialize + tools/call，返回工具结果与原始输出。
func (e *testEnv) runTool(tool string, arguments any) (*toolCallOutcome, string, string) {
	e.t.Helper()
	argsJSON, err := json.Marshal(arguments)
	if err != nil {
		e.t.Fatalf("marshal arguments: %v", err)
	}
	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":` + mustJSONString(e.t, tool) + `,"arguments":` + string(argsJSON) + `}}`
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" + call + "\n"
	lines, raw, stderr, code := e.runRaw(input)
	if code != 0 {
		e.t.Fatalf("stdio exit = %d, stderr=%s", code, stderr)
	}
	if len(lines) != 2 {
		e.t.Fatalf("expected 2 responses, got %d: %s", len(lines), raw)
	}
	return decodeToolOutcome(e.t, lines[1]), raw, stderr
}

type toolCallOutcome struct {
	IsError    bool
	Structured map[string]any
	Text       string
	ToolError  map[string]any
	RPCError   map[string]any
}

func decodeToolOutcome(t *testing.T, resp map[string]any) *toolCallOutcome {
	t.Helper()
	out := &toolCallOutcome{}
	if e, ok := resp["error"].(map[string]any); ok {
		out.RPCError = e
		return out
	}
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("response has neither result nor error: %v", resp)
	}
	out.IsError, _ = result["isError"].(bool)
	content, _ := result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("content must have exactly one block: %v", result)
	}
	block, _ := content[0].(map[string]any)
	if block["type"] != "text" {
		t.Fatalf("content[0] is not text: %v", block)
	}
	out.Text, _ = block["text"].(string)
	if sc, ok := result["structuredContent"].(map[string]any); ok {
		out.Structured = sc
		raw, _ := json.Marshal(sc)
		if string(raw) != out.Text {
			t.Fatalf("content text is not the compact serialization of structuredContent")
		}
	} else if out.IsError {
		if strings.Contains(mustJSON(t, result), "structuredContent") {
			t.Fatalf("tool error must not contain structuredContent: %v", result)
		}
		if err := json.Unmarshal([]byte(out.Text), &out.ToolError); err != nil {
			t.Fatalf("tool error text is not JSON: %q", out.Text)
		}
	}
	return out
}

func mustJSONString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// writeJSONResponse 写 JSON 成功响应并按中心习惯回显 X-Request-Id。
func writeJSONResponse(w http.ResponseWriter, r *http.Request, status int, v any) {
	body, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-Id", requestIDFor(r))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func writeProblemResponse(w http.ResponseWriter, r *http.Request, status int, code, detail, rid string) {
	body := map[string]any{
		"type":       "urn:feedstock:error:" + code,
		"title":      titleForCode(code),
		"status":     status,
		"detail":     detail,
		"instance":   requestIDFor(r),
		"code":       code,
		"request_id": requestIDFor(r),
	}
	if rid != "" {
		body["request_id"] = rid
		body["instance"] = rid
	}
	raw, _ := json.Marshal(body)
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("X-Request-Id", requestIDFor(r))
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// writeProblemRaw 写自定义 problem（用于测试畸形 problem）。
func writeProblemRaw(w http.ResponseWriter, status int, contentType string, raw []byte) {
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func requestIDFor(r *http.Request) string {
	if rid := r.Header.Get("X-Request-Id"); validRequestID(rid) {
		return rid
	}
	return "req-fake-fallback"
}

// runToolRaw 允许传入原始 arguments JSON（用于 1.0、1e2 等零小数形式）。
func (e *testEnv) runToolRaw(tool, rawArgs string) (*toolCallOutcome, string, string) {
	e.t.Helper()
	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":` + mustJSONString(e.t, tool) + `,"arguments":` + rawArgs + `}}`
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}` + "\n" + call + "\n"
	lines, raw, stderr, code := e.runRaw(input)
	if code != 0 {
		e.t.Fatalf("stdio exit = %d, stderr=%s", code, stderr)
	}
	if len(lines) != 2 {
		e.t.Fatalf("expected 2 responses, got %d: %s", len(lines), raw)
	}
	return decodeToolOutcome(e.t, lines[1]), raw, stderr
}

// exampleStructured 读取 spec/mcp/examples 中某工具结果的 structuredContent。
func exampleStructured(t *testing.T, name string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "mcp", "examples", name))
	if err != nil {
		t.Fatalf("read example %s: %v", name, err)
	}
	var doc struct {
		Result struct {
			StructuredContent map[string]any `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse example %s: %v", name, err)
	}
	return doc.Result.StructuredContent
}

// withRequestID 返回 example 的副本并将 request_id 替换为实际值。
func withRequestID(t *testing.T, example map[string]any, rid string) map[string]any {
	t.Helper()
	raw, err := json.Marshal(example)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	out["request_id"] = rid
	return out
}

// httpHarness 用真实 HTTP handler + fake 中心/连接器测试 Streamable HTTP 传输。
type httpHarness struct {
	e       *testEnv
	cfg     Config
	proc    *Processor
	handler http.Handler
	logs    *bytes.Buffer
}

func (e *testEnv) newHTTPHarness(extra ...string) *httpHarness {
	e.t.Helper()
	cfg := e.httpConfig(extra...)
	logs := &bytes.Buffer{}
	logger := newLogger(logs)
	proc, err := newProcessor(&cfg, logger)
	if err != nil {
		e.t.Fatalf("newProcessor: %v", err)
	}
	return &httpHarness{e: e, cfg: cfg, proc: proc, handler: newHTTPHandler(proc, &cfg, logger), logs: logs}
}

func baseHTTPHeaders(version string) map[string]string {
	h := map[string]string{
		"Content-Type":  "application/json",
		"Accept":        "application/json, text/event-stream",
		"Authorization": "Bearer " + testPAT,
	}
	if version != "" {
		h["MCP-Protocol-Version"] = version
	}
	return h
}

func (h *httpHarness) request(method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func decodeBodyMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("response body is not JSON: %q: %v", rec.Body.String(), err)
	}
	return m
}

func problemOf(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json (body=%s)", ct, rec.Body.String())
	}
	m := decodeBodyMap(t, rec)
	if m["type"] != "urn:feedstock:error:"+m["code"].(string) {
		t.Fatalf("problem type = %v, code = %v", m["type"], m["code"])
	}
	if m["title"] == "" || m["status"] == nil || m["request_id"] == "" {
		t.Fatalf("problem missing required fields: %v", m)
	}
	return m
}

func assertProblem(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) map[string]any {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d (body=%s)", rec.Code, wantStatus, rec.Body.String())
	}
	p := problemOf(t, rec)
	if p["code"] != wantCode {
		t.Fatalf("problem code = %v, want %q (body=%s)", p["code"], wantCode, rec.Body.String())
	}
	if got := p["status"]; got != float64(wantStatus) {
		t.Fatalf("problem status = %v, want %d", got, wantStatus)
	}
	rid, _ := p["request_id"].(string)
	if !validRequestID(rid) {
		t.Fatalf("problem request_id = %q", rid)
	}
	if rec.Header().Get("X-Request-Id") != rid {
		t.Fatalf("X-Request-Id = %q, problem request_id = %q", rec.Header().Get("X-Request-Id"), rid)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	return p
}

func assertNoHeaders(t *testing.T, rec *httptest.ResponseRecorder, names ...string) {
	t.Helper()
	for _, name := range names {
		if v := rec.Header().Get(name); v != "" {
			t.Fatalf("unexpected response header %s: %q", name, v)
		}
	}
}

func rpcErrorFromBody(t *testing.T, body []byte) (id any, errObj map[string]any) {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("body not JSON: %q", body)
	}
	if m["jsonrpc"] != "2.0" {
		t.Fatalf("missing jsonrpc: %v", m)
	}
	e, ok := m["error"].(map[string]any)
	if !ok {
		t.Fatalf("no JSON-RPC error object: %v", m)
	}
	return m["id"], e
}

package mcp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPPathAndMethod(t *testing.T) {
	e := newTestEnv(t)
	h := e.newHTTPHarness()

	for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodOptions, http.MethodPut, http.MethodHead} {
		rec := h.request(method, "/mcp", "", map[string]string{})
		p := assertProblem(t, rec, http.StatusMethodNotAllowed, CodeMethodNotAllowed)
		if rec.Header().Get("Allow") != "POST" {
			t.Fatalf("%s /mcp Allow = %q", method, rec.Header().Get("Allow"))
		}
		if p["detail"] == "" {
			t.Fatalf("%s /mcp problem missing detail", method)
		}
		if rec.Header().Get("X-Request-Id") == "" {
			t.Fatalf("%s /mcp missing X-Request-Id", method)
		}
		assertNoHeaders(t, rec, "Access-Control-Allow-Origin", "Mcp-Session-Id")
	}
	// 路径检查先于方法：非 /mcp 的任何方法都 404，且不要求认证。
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/other"},
		{http.MethodGet, "/"},
		{http.MethodPost, "/mcp/"},
		{http.MethodGet, "/mcp/extra"},
	} {
		rec := h.request(tc.method, tc.path, "", map[string]string{})
		assertProblem(t, rec, http.StatusNotFound, "resource.not_found")
		assertNoHeaders(t, rec, "Allow")
	}
	if len(e.centerRequests()) != 0 {
		t.Fatalf("path/method failures must not call center")
	}
}

func TestHTTPAuthFailures(t *testing.T) {
	t.Run("missing authorization", func(t *testing.T) {
		e := newTestEnv(t)
		h := e.newHTTPHarness()
		headers := baseHTTPHeaders("")
		delete(headers, "Authorization")
		rec := h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`, headers)
		p := assertProblem(t, rec, http.StatusUnauthorized, "auth.login_required")
		if rec.Header().Get("WWW-Authenticate") != `Bearer realm="feedstock-mcp"` {
			t.Fatalf("WWW-Authenticate = %q", rec.Header().Get("WWW-Authenticate"))
		}
		if p["instance"] != p["request_id"] {
			t.Fatalf("instance != request_id: %v", p)
		}
		if strings.Contains(rec.Body.String(), testPAT) {
			t.Fatalf("PAT leaked")
		}
		if len(e.centerRequests()) != 0 {
			t.Fatalf("auth/me must not be called when header missing")
		}
	})

	t.Run("empty and malformed authorization", func(t *testing.T) {
		e := newTestEnv(t)
		h := e.newHTTPHarness()
		cases := []struct {
			value    string
			wantCode string
		}{
			{"", "auth.login_required"},
			{"   ", "auth.login_required"},
			{"Basic abc", "auth.token_invalid"},
			{"Bearer", "auth.token_invalid"},
			{"Bearer ", "auth.token_invalid"},
			{"Bearer abc def", "auth.token_invalid"},
			{"Token abc", "auth.token_invalid"},
		}
		for _, tc := range cases {
			headers := baseHTTPHeaders("")
			headers["Authorization"] = tc.value
			rec := h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, headers)
			assertProblem(t, rec, http.StatusUnauthorized, tc.wantCode)
			if rec.Header().Get("WWW-Authenticate") != `Bearer realm="feedstock-mcp"` {
				t.Fatalf("Authorization %q: missing WWW-Authenticate", tc.value)
			}
		}
		if len(e.centerRequests()) != 0 {
			t.Fatalf("auth/me called for malformed header")
		}
	})

	t.Run("scheme case insensitive and extra whitespace", func(t *testing.T) {
		e := newTestEnv(t)
		e.onCenter("/api/v1/auth/me", func(w http.ResponseWriter, r *http.Request) {
			writeJSONResponse(w, r, 200, map[string]any{
				"user_id": testUserID, "username": "tester", "display_name": "测试用户", "enabled": true, "is_admin": false, "created_at": "2026-12-18T00:00:00Z",
			})
		})
		h := e.newHTTPHarness()
		headers := baseHTTPHeaders("2025-11-25")
		headers["Authorization"] = "bEaReR   " + testPAT
		rec := h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, headers)
		if rec.Code != 200 {
			t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("center rejects token", func(t *testing.T) {
		e := newTestEnv(t)
		h := e.newHTTPHarness()
		headers := baseHTTPHeaders("")
		headers["Authorization"] = "Bearer wrong-pat-value"
		rec := h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, headers)
		p := assertProblem(t, rec, http.StatusUnauthorized, "auth.token_invalid")
		if rec.Header().Get("WWW-Authenticate") != `Bearer realm="feedstock-mcp"` {
			t.Fatalf("missing WWW-Authenticate")
		}
		if p["detail"] != "The access token is invalid." {
			t.Fatalf("detail = %v", p["detail"])
		}
		// /auth/me 被调用一次，使用传输 request_id。
		reqs := e.centerRequests()
		if len(reqs) != 1 || reqs[0].Path != "/api/v1/auth/me" {
			t.Fatalf("center requests = %v", reqs)
		}
		if reqs[0].Header.Get("X-Request-Id") != p["request_id"] {
			t.Fatalf("auth/me request id mismatch")
		}
	})

	t.Run("mirrors center problem status code request id", func(t *testing.T) {
		e := newTestEnv(t)
		e.onCenter("/api/v1/auth/me", func(w http.ResponseWriter, r *http.Request) {
			writeProblemResponse(w, r, http.StatusUnauthorized, "auth.token_expired", "The token has expired.", "req-auth-expired")
		})
		h := e.newHTTPHarness()
		rec := h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, baseHTTPHeaders(""))
		p := assertProblem(t, rec, http.StatusUnauthorized, "auth.token_expired")
		if p["request_id"] != "req-auth-expired" || p["detail"] != "The token has expired." {
			t.Fatalf("problem = %v", p)
		}
		if rec.Header().Get("WWW-Authenticate") == "" {
			t.Fatalf("401 mirror missing WWW-Authenticate")
		}
	})

	t.Run("mirrors non-401 center problem without WWW-Authenticate", func(t *testing.T) {
		e := newTestEnv(t)
		e.onCenter("/api/v1/auth/me", func(w http.ResponseWriter, r *http.Request) {
			writeProblemResponse(w, r, http.StatusForbidden, "auth.password_change_required", "The current password must be changed before continuing.", "req-auth-403")
		})
		h := e.newHTTPHarness()
		rec := h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, baseHTTPHeaders(""))
		p := assertProblem(t, rec, http.StatusForbidden, "auth.password_change_required")
		if p["request_id"] != "req-auth-403" {
			t.Fatalf("request_id = %v", p["request_id"])
		}
		if rec.Header().Get("WWW-Authenticate") != "" {
			t.Fatalf("403 must not carry WWW-Authenticate")
		}
	})

	t.Run("mirrors center 500 problem", func(t *testing.T) {
		e := newTestEnv(t)
		e.onCenter("/api/v1/auth/me", func(w http.ResponseWriter, r *http.Request) {
			writeProblemResponse(w, r, http.StatusInternalServerError, "internal.error", "An internal error occurred.", "req-auth-500")
		})
		h := e.newHTTPHarness()
		rec := h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, baseHTTPHeaders(""))
		assertProblem(t, rec, http.StatusInternalServerError, "internal.error")
	})

	t.Run("auth me invalid responses map to 503", func(t *testing.T) {
		cases := []struct {
			name   string
			status int
			ct     string
			body   string
		}{
			{"non-problem 500", 500, "text/plain", "auth-stack-marker"},
			{"200 invalid json", 200, "application/json", `{`},
			{"200 missing user_id", 200, "application/json", `{"username":"tester"}`},
			{"200 invalid user_id", 200, "application/json", `{"user_id":"bad"}`},
			{"200 zero user_id", 200, "application/json", `{"user_id":"00000000-0000-0000-0000-000000000000"}`},
			{"redirect", 302, "text/plain", ""},
			{"malformed problem", 404, "application/problem+json", `{"code":"resource.not_found"}`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				e := newTestEnv(t)
				e.onCenter("/api/v1/auth/me", func(w http.ResponseWriter, r *http.Request) {
					if tc.status == 302 {
						w.Header().Set("Location", "https://elsewhere.invalid/")
					}
					writeProblemRaw(w, tc.status, tc.ct, []byte(tc.body))
				})
				h := e.newHTTPHarness()
				rec := h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, baseHTTPHeaders(""))
				p := assertProblem(t, rec, http.StatusServiceUnavailable, "service.unavailable")
				if rec.Header().Get("WWW-Authenticate") != "" {
					t.Fatalf("503 must not carry WWW-Authenticate")
				}
				if strings.Contains(rec.Body.String(), "auth-stack-marker") || strings.Contains(h.logs.String(), "auth-stack-marker") {
					t.Fatalf("raw center body leaked")
				}
				if p["detail"] == "" {
					t.Fatalf("503 missing detail")
				}
			})
		}
	})

	t.Run("center unreachable maps to 503", func(t *testing.T) {
		e := newTestEnv(t)
		e.onCenter("/api/v1/auth/me", func(w http.ResponseWriter, r *http.Request) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Errorf("hijack unsupported")
				return
			}
			conn, _, err := hj.Hijack()
			if err == nil {
				_ = conn.Close()
			}
		})
		h := e.newHTTPHarness()
		rec := h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, baseHTTPHeaders(""))
		assertProblem(t, rec, http.StatusServiceUnavailable, "service.unavailable")
	})
}

func TestHTTPHeaderValidationAndOrder(t *testing.T) {
	pingBody := `{"jsonrpc":"2.0","id":1,"method":"ping"}`

	t.Run("origin checks", func(t *testing.T) {
		e := newTestEnv(t)
		h := e.newHTTPHarness()
		// 空允许列表：任何 Origin 都拒绝，且先于 Content-Type。
		headers := baseHTTPHeaders("")
		headers["Origin"] = "https://agent.example"
		headers["Content-Type"] = "text/plain"
		rec := h.request("POST", "/mcp", pingBody, headers)
		assertProblem(t, rec, http.StatusForbidden, CodeOriginForbidden)

		headers = baseHTTPHeaders("")
		headers["Origin"] = "null"
		rec = h.request("POST", "/mcp", pingBody, headers)
		assertProblem(t, rec, http.StatusForbidden, CodeOriginForbidden)

		// 允许列表：大小写/末尾斜杠不敏感；其他拒绝。
		e2 := newTestEnv(t)
		h2 := e2.newHTTPHarness("--allowed-origin", "https://Agent.Example/", "--allowed-origin", "https://b.example:8443")
		headers = baseHTTPHeaders("2025-11-25")
		headers["Origin"] = "https://agent.example"
		rec = h2.request("POST", "/mcp", pingBody, headers)
		if rec.Code != 200 {
			t.Fatalf("allowed origin rejected: %d %s", rec.Code, rec.Body.String())
		}
		headers["Origin"] = "https://b.example:8443"
		rec = h2.request("POST", "/mcp", pingBody, headers)
		if rec.Code != 200 {
			t.Fatalf("allowed origin with port rejected: %d", rec.Code)
		}
		for _, origin := range []string{"https://agent.example:443", "http://agent.example", "https://evil.example", "null", "https://b.example"} {
			headers := baseHTTPHeaders("")
			headers["Origin"] = origin
			rec := h2.request("POST", "/mcp", pingBody, headers)
			assertProblem(t, rec, http.StatusForbidden, CodeOriginForbidden)
		}
		// 多个 Origin 头 → 拒绝。
		req := httptest.NewRequest("POST", "/mcp", strings.NewReader(pingBody))
		for k, v := range baseHTTPHeaders("") {
			req.Header.Set(k, v)
		}
		req.Header.Add("Origin", "https://agent.example")
		req.Header.Add("Origin", "https://b.example:8443")
		rec2 := httptest.NewRecorder()
		h2.handler.ServeHTTP(rec2, req)
		assertProblem(t, rec2, http.StatusForbidden, CodeOriginForbidden)
	})

	t.Run("content type accept encoding", func(t *testing.T) {
		e := newTestEnv(t)
		h := e.newHTTPHarness()
		type tc struct {
			name   string
			mutate func(map[string]string)
			status int
			code   string
		}
		run := func(t *testing.T, tc tc) {
			headers := baseHTTPHeaders("2025-11-25")
			tc.mutate(headers)
			rec := h.request("POST", "/mcp", pingBody, headers)
			if tc.code == "" {
				if rec.Code != tc.status {
					t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.status, rec.Body.String())
				}
				return
			}
			assertProblem(t, rec, tc.status, tc.code)
		}
		cases := []tc{
			{"missing content type", func(m map[string]string) { delete(m, "Content-Type") }, 415, CodeUnsupportedMediaType},
			{"text plain content type", func(m map[string]string) { m["Content-Type"] = "text/plain" }, 415, CodeUnsupportedMediaType},
			{"json with bad charset", func(m map[string]string) { m["Content-Type"] = "application/json; charset=iso-8859-1" }, 415, CodeUnsupportedMediaType},
			{"json with utf8 charset", func(m map[string]string) { m["Content-Type"] = "application/json; charset=UTF-8" }, 200, ""},
			{"missing accept", func(m map[string]string) { delete(m, "Accept") }, 406, CodeNotAcceptable},
			{"accept sse only", func(m map[string]string) { m["Accept"] = "text/event-stream" }, 406, CodeNotAcceptable},
			{"accept json", func(m map[string]string) { m["Accept"] = "application/json" }, 200, ""},
			{"accept wildcard", func(m map[string]string) { m["Accept"] = "*/*" }, 200, ""},
			{"accept application wildcard", func(m map[string]string) { m["Accept"] = "application/*" }, 200, ""},
			{"accept json q0", func(m map[string]string) { m["Accept"] = "application/json;q=0" }, 406, CodeNotAcceptable},
			{"accept json q0 wildcard q1", func(m map[string]string) { m["Accept"] = "application/json;q=0, */*;q=1" }, 406, CodeNotAcceptable},
			{"accept json q0.5 plus sse", func(m map[string]string) { m["Accept"] = "application/json;q=0.5, text/event-stream" }, 200, ""},
			{"accept xml/sse", func(m map[string]string) { m["Accept"] = "application/xml, text/event-stream" }, 406, CodeNotAcceptable},
			{"content encoding gzip", func(m map[string]string) { m["Content-Encoding"] = "gzip" }, 415, CodeUnsupportedMediaType},
			{"content encoding identity", func(m map[string]string) { m["Content-Encoding"] = "identity" }, 200, ""},
			{"content encoding identity list", func(m map[string]string) { m["Content-Encoding"] = "identity, gzip" }, 415, CodeUnsupportedMediaType},
			{"content encoding empty", func(m map[string]string) { m["Content-Encoding"] = "" }, 415, CodeUnsupportedMediaType},
			// 顺序：Content-Type → Accept → Content-Encoding；都先于鉴权。
			{"ct before accept", func(m map[string]string) {
				m["Content-Type"] = "text/plain"
				m["Accept"] = "text/event-stream"
				delete(m, "Authorization")
			}, 415, CodeUnsupportedMediaType},
			{"accept before encoding", func(m map[string]string) {
				m["Accept"] = "text/event-stream"
				m["Content-Encoding"] = "gzip"
				delete(m, "Authorization")
			}, 406, CodeNotAcceptable},
			{"encoding before auth", func(m map[string]string) { m["Content-Encoding"] = "gzip"; delete(m, "Authorization") }, 415, CodeUnsupportedMediaType},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) { run(t, tc) })
		}
	})

	t.Run("content length and body limit", func(t *testing.T) {
		e := newTestEnv(t)
		h := e.newHTTPHarness()
		// 声明的 Content-Length 超限：在鉴权前返回 413。
		big := strings.Repeat("a", maxMessageBytes+1)
		headers := baseHTTPHeaders("")
		delete(headers, "Authorization")
		rec := h.request("POST", "/mcp", big, headers)
		assertProblem(t, rec, http.StatusRequestEntityTooLarge, CodeRequestTooLarge)
		if len(e.centerRequests()) != 0 {
			t.Fatalf("auth/me called for oversized declared body")
		}
		// 分块读取超限：鉴权后返回 413。
		req := httptest.NewRequest("POST", "/mcp", opaqueReader{strings.NewReader(big)})
		for k, v := range baseHTTPHeaders("") {
			req.Header.Set(k, v)
		}
		if req.ContentLength != -1 {
			t.Fatalf("test setup: expected unknown Content-Length, got %d", req.ContentLength)
		}
		rec2 := httptest.NewRecorder()
		h.handler.ServeHTTP(rec2, req)
		assertProblem(t, rec2, http.StatusRequestEntityTooLarge, CodeRequestTooLarge)
		if len(e.centerRequests()) != 1 {
			t.Fatalf("auth/me calls = %d, want 1", len(e.centerRequests()))
		}
		// 恰好 1 MiB 的合法 JSON 可接受。
		base := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + `"}}`
		pad := maxMessageBytes - len(base)
		exact := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + strings.Repeat("a", pad) + `"}}`
		if len(exact) != maxMessageBytes {
			t.Fatalf("test setup: exact body len = %d", len(exact))
		}
		rec3 := h.request("POST", "/mcp", exact, baseHTTPHeaders("2025-11-25"))
		if rec3.Code != 200 {
			t.Fatalf("1MiB body rejected: %d %s", rec3.Code, rec3.Body.String())
		}
	})

	t.Run("parse and envelope errors", func(t *testing.T) {
		e := newTestEnv(t)
		h := e.newHTTPHarness()
		cases := []struct {
			name     string
			body     string
			wantID   any
			wantCode float64
		}{
			{"empty body", ``, nil, -32700},
			{"invalid json", `{`, nil, -32700},
			{"invalid utf8", "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\",\"params\":{\"x\":\"\xff\"}}", nil, -32700},
			{"batch array", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, nil, -32600},
			{"invalid id bool", `{"jsonrpc":"2.0","id":true,"method":"ping"}`, nil, -32600},
			{"invalid id float", `{"jsonrpc":"2.0","id":1.5,"method":"ping"}`, nil, -32600},
			{"invalid id null", `{"jsonrpc":"2.0","id":null,"method":"ping"}`, nil, -32600},
			{"wrong jsonrpc", `{"jsonrpc":"1.0","id":5,"method":"ping"}`, float64(5), -32600},
			{"missing method", `{"jsonrpc":"2.0","id":6}`, float64(6), -32600},
			{"empty method", `{"jsonrpc":"2.0","id":7,"method":""}`, float64(7), -32600},
			{"top-level string", `"hello"`, nil, -32600},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rec := h.request("POST", "/mcp", tc.body, baseHTTPHeaders(""))
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
				}
				if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
					t.Fatalf("Content-Type = %q", ct)
				}
				if rec.Header().Get("X-Request-Id") == "" || rec.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("missing request id / cache headers")
				}
				id, errObj := rpcErrorFromBody(t, rec.Body.Bytes())
				if id != tc.wantID {
					t.Fatalf("id = %#v, want %#v", id, tc.wantID)
				}
				if errObj["code"] != tc.wantCode {
					t.Fatalf("error code = %v, want %v", errObj["code"], tc.wantCode)
				}
			})
		}
	})
}

// opaqueReader 使 httptest.NewRequest 无法推断 Content-Length，从而模拟分块请求体。
type opaqueReader struct{ io.Reader }

func TestHTTPProtocolVersionAndStatelessness(t *testing.T) {
	e := newTestEnv(t)
	h := e.newHTTPHarness()
	initBody := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`

	t.Run("initialize optional header", func(t *testing.T) {
		rec := h.request("POST", "/mcp", initBody, baseHTTPHeaders(""))
		if rec.Code != 200 {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		doc := decodeBodyMap(t, rec)
		want := readExampleResult(t, "initialize.result.json")
		got := doc["result"]
		if mustJSON(t, got) != mustJSON(t, want) {
			t.Fatalf("initialize result mismatch:\n got: %s\nwant: %s", mustJSON(t, got), mustJSON(t, want))
		}
		assertNoHeaders(t, rec, "Mcp-Session-Id")
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Fatalf("Content-Type = %q", ct)
		}
	})

	t.Run("initialize with supported header", func(t *testing.T) {
		body := `{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`
		rec := h.request("POST", "/mcp", body, baseHTTPHeaders("2025-06-18"))
		if rec.Code != 200 {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		doc := decodeBodyMap(t, rec)
		if doc["result"].(map[string]any)["protocolVersion"] != "2025-06-18" {
			t.Fatalf("protocolVersion = %v", doc["result"])
		}
	})

	t.Run("initialize unsupported body version negotiates default", func(t *testing.T) {
		body := `{"jsonrpc":"2.0","id":3,"method":"initialize","params":{"protocolVersion":"2026-07-28","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`
		rec := h.request("POST", "/mcp", body, baseHTTPHeaders(""))
		if rec.Code != 200 {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		doc := decodeBodyMap(t, rec)
		if doc["result"].(map[string]any)["protocolVersion"] != "2025-11-25" {
			t.Fatalf("protocolVersion = %v", doc["result"])
		}
	})

	t.Run("unsupported header rejected", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			body      string
			version   string
			wantID    any
			requested any
		}{
			{"initialize unsupported header", initBody, "2026-07-28", float64(1), "2026-07-28"},
			{"ping unsupported header", `{"jsonrpc":"2.0","id":7,"method":"ping"}`, "2026-07-28", float64(7), "2026-07-28"},
			{"ping missing header", `{"jsonrpc":"2.0","id":8,"method":"ping"}`, "", float64(8), nil},
			{"notification missing header", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, "", nil, nil},
			{"notification unsupported header", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, "2026-07-28", nil, "2026-07-28"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rec := h.request("POST", "/mcp", tc.body, baseHTTPHeaders(tc.version))
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
				}
				id, errObj := rpcErrorFromBody(t, rec.Body.Bytes())
				if id != tc.wantID {
					t.Fatalf("id = %#v, want %#v", id, tc.wantID)
				}
				if errObj["code"] != float64(-32602) {
					t.Fatalf("code = %v", errObj["code"])
				}
				data, ok := errObj["data"].(map[string]any)
				if !ok {
					t.Fatalf("missing data: %v", errObj)
				}
				if !equalJSON(data["supported"], []any{"2025-11-25", "2025-06-18"}) {
					t.Fatalf("data.supported = %v", data["supported"])
				}
				if !equalJSON(data["requested"], tc.requested) {
					t.Fatalf("data.requested = %#v, want %#v", data["requested"], tc.requested)
				}
			})
		}
	})

	t.Run("stateless and repeated initialize", func(t *testing.T) {
		// 未先 initialize 也可列出工具/调用 ping；重复 initialize 也接受。
		rec := h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":10,"method":"tools/list"}`, baseHTTPHeaders("2025-11-25"))
		if rec.Code != 200 {
			t.Fatalf("tools/list without initialize: %d %s", rec.Code, rec.Body.String())
		}
		doc := decodeBodyMap(t, rec)
		wantTools := readToolsResult(t)
		if !equalJSON(doc["result"], wantTools) {
			t.Fatalf("tools/list differs from spec")
		}
		rec = h.request("POST", "/mcp", initBody, baseHTTPHeaders("2025-11-25"))
		if rec.Code != 200 {
			t.Fatalf("repeated initialize: %d", rec.Code)
		}
		// 版本头前后空白可接受；tools/list 使用协商版本。
		rec = h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":11,"method":"tools/list"}`, map[string]string{
			"Content-Type":         "application/json",
			"Accept":               "application/json",
			"Authorization":        "Bearer " + testPAT,
			"MCP-Protocol-Version": "  2025-06-18  ",
			"Mcp-Session-Id":       "ignored-session",
		})
		if rec.Code != 200 {
			t.Fatalf("trimmed version header rejected: %d %s", rec.Code, rec.Body.String())
		}
		assertNoHeaders(t, rec, "Mcp-Session-Id")
	})

	t.Run("notification accepted with 202", func(t *testing.T) {
		rec := h.request("POST", "/mcp", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, baseHTTPHeaders("2025-11-25"))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d, want 202", rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("202 body = %q", rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != "" {
			t.Fatalf("202 Content-Type = %q", ct)
		}
		if rec.Header().Get("X-Request-Id") == "" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("202 missing headers")
		}
		// 未知通知与 cancelled 同样 202。
		for _, body := range []string{`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`, `{"jsonrpc":"2.0","method":"notifications/unknown"}`} {
			rec := h.request("POST", "/mcp", body, baseHTTPHeaders("2025-11-25"))
			if rec.Code != http.StatusAccepted || rec.Body.Len() != 0 {
				t.Fatalf("notification %q: %d %q", body, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("method/tool errors are 200 JSON-RPC", func(t *testing.T) {
		rec := h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":20,"method":"nope"}`, baseHTTPHeaders("2025-11-25"))
		if rec.Code != 200 {
			t.Fatalf("unknown method status = %d", rec.Code)
		}
		doc := decodeBodyMap(t, rec)
		if doc["error"].(map[string]any)["code"] != float64(-32601) {
			t.Fatalf("unknown method = %v", doc)
		}
		rec = h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"nope"}}`, baseHTTPHeaders("2025-11-25"))
		if rec.Code != 200 {
			t.Fatalf("unknown tool status = %d", rec.Code)
		}
		doc = decodeBodyMap(t, rec)
		if doc["error"].(map[string]any)["code"] != float64(-32602) || doc["error"].(map[string]any)["message"] != "Unknown tool: nope" {
			t.Fatalf("unknown tool = %v", doc)
		}
		// 工具参数错误仍是 HTTP 200 + isError。
		rec = h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":22,"method":"tools/call","params":{"name":"feedstock_search_projects","arguments":{"rrf_k":7}}}`, baseHTTPHeaders("2025-11-25"))
		if rec.Code != 200 {
			t.Fatalf("tool error status = %d", rec.Code)
		}
		doc = decodeBodyMap(t, rec)
		res := doc["result"].(map[string]any)
		if res["isError"] != true {
			t.Fatalf("expected isError true: %v", doc)
		}
	})
}

func equalJSON(a, b any) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	if string(ab) == string(bb) {
		return true
	}
	var av, bv any
	_ = json.Unmarshal(ab, &av)
	_ = json.Unmarshal(bb, &bv)
	return mustJSONNoT(av) == mustJSONNoT(bv)
}

func mustJSONNoT(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

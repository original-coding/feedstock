package mcp

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/original-coding/feedstock/src/internal/connector/config"
)

func pingPayload() map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}
}

func TestPathMethodAndQueryRouting(t *testing.T) {
	env := newTestEnv(t)

	// Only the exact /mcp path is served.
	for _, path := range []string{"/mcp/", "/mcp/extra", "/other", "/", "/v1/projects/ingest", "/v1/files/content", "/health"} {
		rec := env.serve(env.newRequest(http.MethodPost, path, []byte(`{}`)))
		body := expectProblem(t, rec, http.StatusNotFound, "resource.not_found")
		if body["title"] != "Resource not found" {
			t.Fatalf("404 problem title: got %v", body["title"])
		}
	}

	// Non-POST methods return 405 + Allow: POST, including HEAD and OPTIONS.
	for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodOptions, http.MethodPut, http.MethodPatch, http.MethodHead} {
		request := env.newRequest(method, Path, nil)
		rec := env.serve(request)
		body := expectProblem(t, rec, http.StatusMethodNotAllowed, "mcp.method_not_allowed")
		if body["title"] != "Method not allowed" {
			t.Fatalf("405 problem title: got %v", body["title"])
		}
		expectHeader(t, rec, "Allow", "POST")
		if got := headerOf(rec, "WWW-Authenticate"); got != "" {
			t.Fatalf("405 must not carry WWW-Authenticate, got %q", got)
		}
	}

	// Query strings are ignored.
	request := env.newRequest(http.MethodPost, "/mcp?foo=bar", []byte(`{"jsonrpc":"2.0","id":3,"method":"ping"}`))
	rec := env.serve(request)
	body := expectRPC(t, rec, http.StatusOK)
	if got := asMap(t, body["result"], "result"); len(got) != 0 {
		t.Fatalf("ping result: got %v, want {}", got)
	}
}

func TestHostAllowlistAndLoopback(t *testing.T) {
	env := newTestEnv(t)
	port := env.mcpPort

	for _, host := range []string{
		"127.0.0.1:" + itoa(port),
		"localhost:" + itoa(port),
		"LOCALHOST:" + itoa(port),
		"[::1]:" + itoa(port),
	} {
		request := env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		request.Host = host
		rec := env.serve(request)
		expectRPC(t, rec, http.StatusOK)
	}

	for _, host := range []string{
		"127.0.0.1:" + itoa(port+1),
		"127.0.0.1:" + itoa(testListenPort),
		"localhost:" + itoa(testListenPort),
		"evil.example:" + itoa(port),
		"127.0.0.1",
		"localhost",
		"[::1]",
		"127.0.0.1:0" + itoa(port),
		"localhost.:" + itoa(port),
		"127.0.0.1:" + itoa(port) + ",evil.example",
	} {
		request := env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		request.Host = host
		rec := env.serve(request)
		body := expectProblem(t, rec, http.StatusForbidden, "access.denied")
		if got := headerOf(rec, "WWW-Authenticate"); got != "" {
			t.Fatalf("host rejection must not carry WWW-Authenticate, got %q", got)
		}
		if strings.Contains(rec.Body.String(), host) {
			t.Fatalf("problem must not echo the rejected Host value %q", host)
		}
		if got, _ := body["detail"].(string); got != detailHostNotAllowed {
			t.Fatalf("host rejection detail: got %q", got)
		}
	}

	// Missing Host header (HTTP/1.0-style request reaching the handler).
	request := env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	request.Host = ""
	expectProblem(t, env.serve(request), http.StatusForbidden, "access.denied")

	// Multiple Host headers are rejected (direct-handler form; net/http rejects
	// duplicate Host at the protocol layer before reaching the handler).
	request = env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	request.Header.Set("Host", env.host())
	request.Header.Add("Host", "evil.example")
	expectProblem(t, env.serve(request), http.StatusForbidden, "access.denied")

	// Direct TCP peer must be loopback; proxy headers are never trusted.
	request = env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	request.RemoteAddr = "192.0.2.10:5555"
	request.Header.Set("X-Forwarded-For", "127.0.0.1")
	request.Header.Set("Forwarded", "for=127.0.0.1")
	body := expectProblem(t, env.serve(request), http.StatusForbidden, "access.denied")
	if got, _ := body["detail"].(string); got != detailNonLoopback {
		t.Fatalf("non-loopback detail: got %q", got)
	}

	for _, remote := range []string{"127.0.0.1:1234", "[::1]:1234", "[::ffff:127.0.0.1]:1234"} {
		request = env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		request.RemoteAddr = remote
		expectRPC(t, env.serve(request), http.StatusOK)
	}

	// Ordering: Host is checked before method, Origin and auth; loopback before Host.
	request = env.newRequest(http.MethodGet, Path, nil)
	request.Host = "evil.example"
	request.Header.Del("Content-Type")
	request.Header.Del("Accept")
	request.Header.Del("Authorization")
	rec := env.serve(request)
	expectProblem(t, rec, http.StatusForbidden, "access.denied")
	expectHeader(t, rec, "Allow", "")

	request = env.newRequest(http.MethodGet, Path, nil)
	request.Header.Del("Content-Type")
	request.Header.Del("Accept")
	request.Header.Del("Authorization")
	rec = env.serve(request)
	expectProblem(t, rec, http.StatusMethodNotAllowed, "mcp.method_not_allowed")
	expectHeader(t, rec, "Allow", "POST")

	request = env.newRequest(http.MethodPost, Path, []byte(`{}`))
	request.RemoteAddr = "192.0.2.10:1"
	request.Host = "evil.example"
	expectProblem(t, env.serve(request), http.StatusForbidden, "access.denied")
}

func TestOriginRejectedBeforeOtherChecks(t *testing.T) {
	env := newTestEnv(t)
	for _, origin := range []string{"https://evil.example", "null", "http://127.0.0.1:3000", "   ", ""} {
		request := env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		if origin == "" {
			request.Header["Origin"] = []string{""}
		} else {
			request.Header.Set("Origin", origin)
		}
		rec := env.serve(request)
		body := expectProblem(t, rec, http.StatusForbidden, "access.denied")
		if got, _ := body["detail"].(string); got != detailOriginPresent {
			t.Fatalf("origin detail: got %q", got)
		}
		if got := headerOf(rec, "WWW-Authenticate"); got != "" {
			t.Fatalf("origin rejection must not carry WWW-Authenticate")
		}
	}

	// Origin precedes auth, media checks and body parsing.
	request := env.newRequest(http.MethodPost, Path, []byte(`{oops`))
	request.Header.Set("Origin", "https://evil.example")
	request.Header.Set("Content-Type", "text/plain")
	request.Header.Del("Authorization")
	expectProblem(t, env.serve(request), http.StatusForbidden, "access.denied")
}

func TestMediaTypeAcceptAndEncoding(t *testing.T) {
	env := newTestEnv(t)
	ping := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)

	// Content-Type invalid → 415 even without Authorization.
	for _, contentType := range []string{"", "text/plain", "application/x-www-form-urlencoded", "application/json; charset=latin-1", "application/json; bad"} {
		request := env.newRequest(http.MethodPost, Path, ping)
		if contentType == "" {
			request.Header.Del("Content-Type")
		} else {
			request.Header.Set("Content-Type", contentType)
		}
		request.Header.Del("Authorization")
		expectProblem(t, env.serve(request), http.StatusUnsupportedMediaType, "mcp.unsupported_media_type")
	}
	for _, contentType := range []string{"application/json; charset=utf-8", "Application/JSON", `application/json; charset="UTF-8"`} {
		request := env.newRequest(http.MethodPost, Path, ping)
		request.Header.Set("Content-Type", contentType)
		expectRPC(t, env.serve(request), http.StatusOK)
	}

	// Accept must make application/json acceptable; most specific range wins.
	rejected := []string{"", "text/event-stream", "text/html", "application/json;q=0", "application/*;q=0", "application/json;q=0, */*;q=0", "application/json;q=2"}
	for _, accept := range rejected {
		request := env.newRequest(http.MethodPost, Path, ping)
		if accept == "" {
			request.Header.Del("Accept")
		} else {
			request.Header.Set("Accept", accept)
		}
		request.Header.Del("Authorization")
		expectProblem(t, env.serve(request), http.StatusNotAcceptable, "mcp.not_acceptable")
	}
	accepted := []string{
		"application/json",
		"application/json, text/event-stream",
		"*/*",
		"application/*",
		"text/event-stream, application/json;q=0.5",
		"application/json, */*;q=0",
	}
	for _, accept := range accepted {
		request := env.newRequest(http.MethodPost, Path, ping)
		request.Header.Set("Accept", accept)
		expectRPC(t, env.serve(request), http.StatusOK)
	}

	// Content-Encoding must be absent or identity.
	for _, encoding := range []string{"gzip", "identity, gzip", ""} {
		request := env.newRequest(http.MethodPost, Path, ping)
		if encoding == "" {
			request.Header["Content-Encoding"] = []string{""}
		} else {
			request.Header.Set("Content-Encoding", encoding)
		}
		expectProblem(t, env.serve(request), http.StatusUnsupportedMediaType, "mcp.unsupported_media_type")
	}
	request := env.newRequest(http.MethodPost, Path, ping)
	request.Header.Set("Content-Encoding", "identity")
	expectRPC(t, env.serve(request), http.StatusOK)
}

func TestRequestSizeLimit(t *testing.T) {
	env := newTestEnv(t)
	big := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"` + strings.Repeat("x", 1024*1024) + `"}}`)
	if len(big) <= MaxBodyBytes {
		t.Fatalf("test body must exceed limit")
	}

	// Declared Content-Length over the limit → 413 before auth.
	request := env.newRequest(http.MethodPost, Path, big)
	request.Header.Del("Authorization")
	rec := env.serve(request)
	expectProblem(t, rec, http.StatusRequestEntityTooLarge, "mcp.request_too_large")

	// Chunked body over the limit → 413 while reading (after auth).
	request = env.newRequest(http.MethodPost, Path, big)
	request.ContentLength = -1
	request.TransferEncoding = []string{"chunked"}
	rec = env.serve(request)
	expectProblem(t, rec, http.StatusRequestEntityTooLarge, "mcp.request_too_large")

	// Exactly 1 MiB is accepted.
	base := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":""}}`
	padLength := MaxBodyBytes - len(base)
	exact := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"` + strings.Repeat("x", padLength) + `"}}`)
	if len(exact) != MaxBodyBytes {
		t.Fatalf("exact body length: got %d, want %d", len(exact), MaxBodyBytes)
	}
	body := expectRPC(t, env.postRaw(exact), http.StatusOK)
	if got := asMap(t, body["result"], "result"); len(got) != 0 {
		t.Fatalf("ping result: got %v", got)
	}
}

func TestPATAuthAndWWWAuthenticate(t *testing.T) {
	env := newTestEnv(t)

	// Missing Authorization → 401 auth.login_required.
	request := env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	request.Header.Del("Authorization")
	rec := env.serve(request)
	expectProblem(t, rec, http.StatusUnauthorized, "auth.login_required")
	expectHeader(t, rec, "WWW-Authenticate", WWWAuthenticate)

	// Malformed Authorization values → 401 auth.token_invalid.
	for _, value := range []string{
		"Basic abc",
		"Bearer",
		"Bearer ",
		"Bearer a b",
		"Token abc",
		"Bearer\tabc def",
		"Bearer " + strings.Repeat("x", 5000),
	} {
		request := env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		request.Header.Set("Authorization", value)
		rec := env.serve(request)
		expectProblem(t, rec, http.StatusUnauthorized, "auth.token_invalid")
		expectHeader(t, rec, "WWW-Authenticate", WWWAuthenticate)
		if strings.Contains(rec.Body.String(), strings.Repeat("x", 100)) {
			t.Fatalf("problem must not echo the token")
		}
	}

	// tools/list and tools/call require auth too, including the local read-only tools.
	for _, payload := range []any{
		map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"},
		map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": "feedstock_search_projects", "arguments": map[string]any{}}},
		map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "feedstock_get_ingest_guide", "arguments": map[string]any{}}},
		map[string]any{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{"name": "feedstock_get_ingest_work_root", "arguments": map[string]any{}}},
	} {
		body, _ := json.Marshal(payload)
		request := env.newRequest(http.MethodPost, Path, body)
		request.Header.Del("Authorization")
		expectProblem(t, env.serve(request), http.StatusUnauthorized, "auth.login_required")
	}

	// Bearer scheme is case-insensitive and surrounding whitespace is ignored.
	for _, value := range []string{"bEaReR " + testPAT, "  Bearer   " + testPAT + "  "} {
		request := env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":3,"method":"ping"}`))
		request.Header.Set("Authorization", value)
		expectRPC(t, env.serve(request), http.StatusOK)
	}

	// Wrong PAT → 401 auth.token_invalid; never reaches the center and never echoes.
	request = env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":4,"method":"ping"}`))
	request.Header.Set("Authorization", "Bearer fspat_wrong_pat_0123456789abcdef")
	rec = env.serve(request)
	expectProblem(t, rec, http.StatusUnauthorized, "auth.token_invalid")
	expectHeader(t, rec, "WWW-Authenticate", WWWAuthenticate)
	if strings.Contains(rec.Body.String(), "fspat_wrong") || strings.Contains(rec.Body.String(), testPAT) {
		t.Fatalf("problem must not leak PAT values")
	}
	if got := env.center.allRequests(); len(got) != 0 {
		t.Fatalf("endpoint auth failures must not call the center, got %d calls", len(got))
	}

	// PAT rotation is picked up immediately and the rotated PAT is forwarded to the center.
	env.center.respond("/api/v1/search", &CenterResponse{Status: 200, Body: []byte(`{"schema_version":"1","items":[],"page":1,"page_size":10,"total":0}`)})
	if err := os.WriteFile(env.patFile, []byte(testPassword+"\n"), 0o600); err != nil {
		t.Fatalf("rotate PAT: %v", err)
	}
	request = env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":5,"method":"ping"}`))
	expectProblem(t, env.serve(request), http.StatusUnauthorized, "auth.token_invalid")

	request = env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":6,"method":"ping"}`))
	request.Header.Set("Authorization", "Bearer "+testPassword)
	expectRPC(t, env.serve(request), http.StatusOK)

	args, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 7, "method": "tools/call",
		"params": map[string]any{"name": "feedstock_search_projects", "arguments": map[string]any{"q": "x"}},
	})
	request = env.newRequest(http.MethodPost, Path, args)
	request.Header.Set("Authorization", "Bearer "+testPassword)
	expectRPC(t, env.serve(request), http.StatusOK)
	searchCalls := env.center.requestsFor("/api/v1/search")
	if len(searchCalls) != 1 || searchCalls[0].PAT != testPassword {
		t.Fatalf("rotated PAT must be forwarded to center, got %+v", searchCalls)
	}
}

func TestPATFileStates(t *testing.T) {
	env := newTestEnv(t)
	pingRequest := func() *httptest.ResponseRecorder {
		request := env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		return env.serve(request)
	}
	writePAT := func(content []byte) {
		if err := os.MkdirAll(filepath.Dir(env.patFile), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(env.patFile, content, 0o600); err != nil {
			t.Fatalf("write PAT: %v", err)
		}
	}

	// Missing PAT file → 503 service.unavailable, detail mentions setup/PAT, no path leak.
	if err := os.Remove(env.patFile); err != nil {
		t.Fatalf("remove PAT: %v", err)
	}
	rec := pingRequest()
	body := expectProblem(t, rec, http.StatusServiceUnavailable, "service.unavailable")
	detail, _ := body["detail"].(string)
	if !strings.Contains(strings.ToLower(detail), "setup") && !strings.Contains(strings.ToLower(detail), "pat") {
		t.Fatalf("503 detail should point to setup/PAT, got %q", detail)
	}
	if strings.Contains(detail, env.patFile) || strings.Contains(detail, "secrets") {
		t.Fatalf("503 detail must not leak the PAT file path, got %q", detail)
	}
	if got := headerOf(rec, "WWW-Authenticate"); got != "" {
		t.Fatalf("503 must not carry WWW-Authenticate")
	}

	// Writing the PAT file makes the endpoint available without restart.
	writePAT([]byte(testPAT + "\n"))
	expectRPC(t, pingRequest(), http.StatusOK)

	for _, content := range []string{"", "   \n\t\r\n", "fspat_has\x00null\n", "fspat_has internal space\n", strings.Repeat("p", 4097) + "\n", "fspat_has\x7fdel\n"} {
		writePAT([]byte(content))
		expectProblem(t, pingRequest(), http.StatusServiceUnavailable, "service.unavailable")
	}
	writePAT([]byte{0xff, 0xfe, 0xfd})
	expectProblem(t, pingRequest(), http.StatusServiceUnavailable, "service.unavailable")

	// Oversized raw file.
	writePAT([]byte(strings.Repeat("p", 9000)))
	expectProblem(t, pingRequest(), http.StatusServiceUnavailable, "service.unavailable")

	// Directory in place of the PAT file.
	if err := os.Remove(env.patFile); err != nil {
		t.Fatalf("remove PAT: %v", err)
	}
	if err := os.MkdirAll(env.patFile, 0o700); err != nil {
		t.Fatalf("mkdir PAT dir: %v", err)
	}
	expectProblem(t, pingRequest(), http.StatusServiceUnavailable, "service.unavailable")
	if err := os.RemoveAll(env.patFile); err != nil {
		t.Fatalf("remove PAT dir: %v", err)
	}

	// Boundary: a 4096-byte PAT is accepted.
	longPAT := strings.Repeat("p", 4096)
	writePAT([]byte(longPAT))
	request := env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":9,"method":"ping"}`))
	request.Header.Set("Authorization", "Bearer "+longPAT)
	expectRPC(t, env.serve(request), http.StatusOK)

	// Surrounding whitespace/newlines in the file are trimmed before comparison.
	writePAT([]byte("  " + testPAT + "  \r\n"))
	expectRPC(t, pingRequest(), http.StatusOK)

	// Symlink to a readable regular file works and rotation through the target is immediate.
	realPAT := filepath.Join(env.dir, "secrets", "real-pat.txt")
	if err := os.Remove(env.patFile); err != nil {
		t.Fatalf("remove PAT: %v", err)
	}
	if err := os.WriteFile(realPAT, []byte(testPAT+"\n"), 0o600); err != nil {
		t.Fatalf("write real PAT: %v", err)
	}
	if err := os.Symlink("real-pat.txt", env.patFile); err != nil {
		t.Fatalf("symlink PAT: %v", err)
	}
	expectRPC(t, pingRequest(), http.StatusOK)
	if err := os.WriteFile(realPAT, []byte(testPassword+"\n"), 0o600); err != nil {
		t.Fatalf("rotate real PAT: %v", err)
	}
	expectProblem(t, pingRequest(), http.StatusUnauthorized, "auth.token_invalid")
	request = env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":10,"method":"ping"}`))
	request.Header.Set("Authorization", "Bearer "+testPassword)
	expectRPC(t, env.serve(request), http.StatusOK)

	// Dangling symlink and symlink to a directory are unavailable.
	if err := os.Remove(env.patFile); err != nil {
		t.Fatalf("remove PAT: %v", err)
	}
	if err := os.Symlink("missing-pat.txt", env.patFile); err != nil {
		t.Fatalf("dangling symlink: %v", err)
	}
	expectProblem(t, pingRequest(), http.StatusServiceUnavailable, "service.unavailable")
	dirTarget := filepath.Join(env.dir, "secrets", "pat-dir")
	if err := os.MkdirAll(dirTarget, 0o700); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	if err := os.Remove(env.patFile); err != nil {
		t.Fatalf("remove PAT: %v", err)
	}
	if err := os.Symlink("pat-dir", env.patFile); err != nil {
		t.Fatalf("dir symlink: %v", err)
	}
	expectProblem(t, pingRequest(), http.StatusServiceUnavailable, "service.unavailable")

	// Unreadable regular file (skip when running as root).
	if os.Geteuid() != 0 {
		if err := os.Remove(env.patFile); err != nil {
			t.Fatalf("remove PAT: %v", err)
		}
		writePAT([]byte(testPAT + "\n"))
		if err := os.Chmod(env.patFile, 0o000); err != nil {
			t.Fatalf("chmod: %v", err)
		}
		expectProblem(t, pingRequest(), http.StatusServiceUnavailable, "service.unavailable")
		if err := os.Chmod(env.patFile, 0o600); err != nil {
			t.Fatalf("chmod: %v", err)
		}
		expectRPC(t, pingRequest(), http.StatusOK)
	}
}

func TestPATReadFromDataDirNotStorageDir(t *testing.T) {
	externalRoot := t.TempDir()
	externalStorage := filepath.Join(externalRoot, "nested", "storage")
	decoyDir := filepath.Join(externalRoot, "nested", "secrets")
	env := newTestEnv(t, func(options *envOptions) {
		options.configure = func(cfg *config.Config, _ string) {
			cfg.StorageDir = externalStorage
		}
	})
	if err := os.MkdirAll(decoyDir, 0o700); err != nil {
		t.Fatalf("mkdir decoy: %v", err)
	}
	if err := os.WriteFile(filepath.Join(decoyDir, "pat.txt"), []byte(testPassword+"\n"), 0o600); err != nil {
		t.Fatalf("write decoy: %v", err)
	}

	request := env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	request.Header.Set("Authorization", "Bearer "+testPassword)
	expectProblem(t, env.serve(request), http.StatusUnauthorized, "auth.token_invalid")

	request = env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":2,"method":"ping"}`))
	expectRPC(t, env.serve(request), http.StatusOK)

	// Without the real data-directory PAT, the decoy must not make the endpoint available.
	if err := os.Remove(env.patFile); err != nil {
		t.Fatalf("remove PAT: %v", err)
	}
	expectProblem(t, env.serve(env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":3,"method":"ping"}`))), http.StatusServiceUnavailable, "service.unavailable")
}

func TestRequestIDRulesAndNoSessionHeaders(t *testing.T) {
	env := newTestEnv(t)

	// Valid client-supplied id is echoed.
	request := env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	request.Header.Set("X-Request-Id", "client-req-123")
	rec := env.serve(request)
	expectRPC(t, rec, http.StatusOK)
	expectHeader(t, rec, "X-Request-Id", "client-req-123")

	// Invalid id is replaced by a generated req_<32 hex> id.
	request = env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":2,"method":"ping"}`))
	request.Header.Set("X-Request-Id", `bad id {"injected":true}`)
	rec = env.serve(request)
	expectRPC(t, rec, http.StatusOK)
	rid := headerOf(rec, "X-Request-Id")
	if !regexp.MustCompile(`^req_[0-9a-f]{32}$`).MatchString(rid) {
		t.Fatalf("generated request id: got %q", rid)
	}
	if strings.Contains(rec.Body.String(), "injected") || strings.Contains(rid, "injected") {
		t.Fatalf("invalid request id must not be echoed")
	}

	// Session / last-event / modern revision headers are ignored and never echoed.
	request = env.newRequest(http.MethodPost, Path, []byte(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`))
	request.Header.Set("Mcp-Session-Id", "client-session-1")
	request.Header.Set("Last-Event-ID", "evt-1")
	request.Header.Set("Mcp-Method", "tools/list")
	request.Header.Set("Mcp-Name", "feedstock_search_projects")
	rec = env.serve(request)
	body := expectRPC(t, rec, http.StatusOK)
	expectHeader(t, rec, "Mcp-Session-Id", "")
	result := asMap(t, body["result"], "result")
	if len(asSlice(t, result["tools"], "tools")) != 5 {
		t.Fatalf("tools/list must return 5 tools")
	}
}

func TestRealHTTPServerLoopback(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	env := newTestEnv(t, func(options *envOptions) { options.mcpPort = port })
	server := &http.Server{Handler: env.handler}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()

	client := &http.Client{Timeout: 3 * time.Second}
	post := func(host, path string, body string) *http.Response {
		t.Helper()
		request, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:"+itoa(port)+path, strings.NewReader(body))
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		request.Host = host
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json")
		request.Header.Set("Authorization", "Bearer "+testPAT)
		request.Header.Set("MCP-Protocol-Version", "2025-11-25")
		response, err := client.Do(request)
		if err != nil {
			t.Fatalf("client do: %v", err)
		}
		return response
	}

	response := post("127.0.0.1:"+itoa(port), Path, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("ping status: got %d", response.StatusCode)
	}
	response.Body.Close()

	response = post("localhost:"+itoa(port), Path, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("localhost Host: got %d", response.StatusCode)
	}
	response.Body.Close()

	response = post("evil.example:"+itoa(port), Path, `{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("disallowed Host: got %d, want 403", response.StatusCode)
	}
	response.Body.Close()

	response = post("127.0.0.1:"+itoa(port), "/v1/projects/ingest", `{}`)
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("MCP port /v1 path: got %d, want 404", response.StatusCode)
	}
	response.Body.Close()
}

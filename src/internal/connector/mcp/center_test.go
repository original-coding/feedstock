package mcp

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/original-coding/feedstock/src/internal/connector/config"
)

func writeServerCAFile(t *testing.T, server *httptest.Server) string {
	t.Helper()
	certificate := server.Certificate()
	if certificate == nil {
		t.Fatalf("server has no TLS certificate")
	}
	pemData := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate.Raw})
	path := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(path, pemData, 0o600); err != nil {
		t.Fatalf("write CA file: %v", err)
	}
	return path
}

func TestHTTPCenterClientPostAndTLS(t *testing.T) {
	type seenRequest struct {
		method        string
		path          string
		query         url.Values
		authorization string
		requestID     string
		accept        string
		contentType   string
		body          []byte
	}
	var mu sync.Mutex
	var seen []seenRequest
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, seenRequest{
			method:        r.Method,
			path:          r.URL.Path,
			query:         r.URL.Query(),
			authorization: r.Header.Get("Authorization"),
			requestID:     r.Header.Get("X-Request-Id"),
			accept:        r.Header.Get("Accept"),
			contentType:   r.Header.Get("Content-Type"),
			body:          body,
		})
		mu.Unlock()
		if r.URL.Path == "/bad-request-id" {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Request-Id", "bad id with spaces")
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("X-Request-Id", "req_center_123")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	caFile := writeServerCAFile(t, server)

	client, err := NewHTTPCenterClient(server.URL, caFile, 3*time.Second)
	if err != nil {
		t.Fatalf("NewHTTPCenterClient: %v", err)
	}
	query := url.Values{"q": {"年度 报告"}, "tag": {"a", "b"}}
	res, err := client.Post(context.Background(), "fspat_client_test", "/api/v1/search", query, nil, "req_local_1")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if res.Status != http.StatusOK || string(res.Body) != `{"ok":true}` {
		t.Fatalf("response: %+v", res)
	}
	if res.ContentType != "application/json; charset=utf-8" || res.XRequestID != "req_center_123" {
		t.Fatalf("response metadata: %+v", res)
	}

	mu.Lock()
	first := seen[0]
	mu.Unlock()
	if first.method != http.MethodPost || first.path != "/api/v1/search" {
		t.Fatalf("request line: %s %s", first.method, first.path)
	}
	if first.query.Get("q") != "年度 报告" || len(first.query["tag"]) != 2 || first.query["tag"][0] != "a" || first.query["tag"][1] != "b" {
		t.Fatalf("query encoding: %v", first.query)
	}
	if first.authorization != "Bearer fspat_client_test" {
		t.Fatalf("Authorization: got %q", first.authorization)
	}
	if first.requestID != "req_local_1" || first.accept != "application/json" {
		t.Fatalf("headers: request_id=%q accept=%q", first.requestID, first.accept)
	}
	if first.contentType != "" {
		t.Fatalf("nil body must not send Content-Type, got %q", first.contentType)
	}
	if len(first.body) != 0 {
		t.Fatalf("nil body must be empty, got %q", first.body)
	}

	// A JSON body is sent with Content-Type application/json.
	body := map[string]any{"resources": []any{map[string]any{"type": "file", "id": testFileID}}}
	if _, err := client.Post(context.Background(), "fspat_client_test", "/api/v1/grants/create", nil, body, "req_local_2"); err != nil {
		t.Fatalf("Post with body: %v", err)
	}
	mu.Lock()
	second := seen[1]
	mu.Unlock()
	if second.contentType != "application/json" {
		t.Fatalf("body Content-Type: got %q", second.contentType)
	}
	var decoded map[string]any
	if err := json.Unmarshal(second.body, &decoded); err != nil {
		t.Fatalf("body JSON: %v", err)
	}
	if len(second.query) != 0 {
		t.Fatalf("nil query must send no query string, got %v", second.query)
	}

	// An invalid response X-Request-Id is dropped.
	bad, err := client.Post(context.Background(), "pat", "/bad-request-id", nil, nil, "req_local_3")
	if err != nil {
		t.Fatalf("Post bad request id: %v", err)
	}
	if bad.XRequestID != "" {
		t.Fatalf("invalid response X-Request-Id must be dropped, got %q", bad.XRequestID)
	}
}

func TestHTTPCenterClientConfigurationAndTLSVerification(t *testing.T) {
	for _, centerURL := range []string{"http://127.0.0.1:9443", "ftp://example.com", "not-a-url", ""} {
		if _, err := NewHTTPCenterClient(centerURL, "", time.Second); err == nil {
			t.Fatalf("center_url %q must be rejected", centerURL)
		}
	}
	if _, err := NewHTTPCenterClient("https://center.example", filepath.Join(t.TempDir(), "missing-ca.crt"), time.Second); err == nil {
		t.Fatalf("missing CA file must fail")
	}
	badCA := filepath.Join(t.TempDir(), "bad-ca.crt")
	if err := os.WriteFile(badCA, []byte("not a certificate"), 0o600); err != nil {
		t.Fatalf("write bad CA: %v", err)
	}
	if _, err := NewHTTPCenterClient("https://center.example", badCA, time.Second); err == nil {
		t.Fatalf("invalid CA file must fail")
	}

	// Without the test CA in the trust store, TLS verification fails (no skip-verify path).
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()
	client, err := NewHTTPCenterClient(server.URL, "", time.Second)
	if err != nil {
		t.Fatalf("NewHTTPCenterClient: %v", err)
	}
	if _, err := client.Post(context.Background(), "pat", "/api/v1/search", nil, nil, "req_x"); !errors.Is(err, ErrCenterUnreachable) {
		t.Fatalf("untrusted TLS must fail with ErrCenterUnreachable, got %v", err)
	}

	// Redirects are not followed.
	var redirected atomic.Int32
	redirectServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/search" {
			http.Redirect(w, r, "/redirected", http.StatusFound)
			return
		}
		redirected.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer redirectServer.Close()
	redirectClient, err := NewHTTPCenterClient(redirectServer.URL, writeServerCAFile(t, redirectServer), time.Second)
	if err != nil {
		t.Fatalf("NewHTTPCenterClient redirect: %v", err)
	}
	res, err := redirectClient.Post(context.Background(), "pat", "/api/v1/search", nil, nil, "req_redirect")
	if err != nil {
		t.Fatalf("redirect Post: %v", err)
	}
	if res.Status != http.StatusFound {
		t.Fatalf("redirect status: got %d, want 302", res.Status)
	}
	if redirected.Load() != 0 {
		t.Fatalf("redirect target must not be requested")
	}
}

func TestHTTPCenterClientDeadlineCancellationAndBodyCap(t *testing.T) {
	// Total deadline covers slow trickling bodies: an idle timeout would keep resetting.
	trickleServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		if flusher != nil {
			flusher.Flush()
		}
		ticker := time.NewTicker(40 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-ticker.C:
				if _, err := w.Write([]byte(" ")); err != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
			}
		}
	}))
	defer trickleServer.Close()
	trickleClient, err := NewHTTPCenterClient(trickleServer.URL, writeServerCAFile(t, trickleServer), 250*time.Millisecond)
	if err != nil {
		t.Fatalf("NewHTTPCenterClient trickle: %v", err)
	}
	started := time.Now()
	_, err = trickleClient.Post(context.Background(), "pat", "/api/v1/search", nil, nil, "req_deadline")
	elapsed := time.Since(started)
	if !errors.Is(err, ErrCenterUnreachable) {
		t.Fatalf("slow trickle must fail with ErrCenterUnreachable, got %v", err)
	}
	if elapsed < 200*time.Millisecond || elapsed > 1500*time.Millisecond {
		t.Fatalf("deadline timing off: %v", elapsed)
	}

	// Pre-cancelled context fails without sending a request.
	blockServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer blockServer.Close()
	blockClient, err := NewHTTPCenterClient(blockServer.URL, writeServerCAFile(t, blockServer), 5*time.Second)
	if err != nil {
		t.Fatalf("NewHTTPCenterClient block: %v", err)
	}
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	if _, err := blockClient.Post(preCtx, "pat", "/api/v1/projects/detail", nil, nil, "req_pre"); !errors.Is(err, ErrCenterUnreachable) {
		t.Fatalf("pre-cancelled context must fail with ErrCenterUnreachable, got %v", err)
	}

	// In-flight cancellation settles promptly.
	requestStarted := make(chan struct{})
	blockServer.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(requestStarted)
		<-r.Context().Done()
	})
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := blockClient.Post(runCtx, "pat", "/api/v1/projects/detail", nil, nil, "req_abort")
		done <- err
	}()
	select {
	case <-requestStarted:
	case <-time.After(3 * time.Second):
		t.Fatalf("center request did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, ErrCenterUnreachable) {
			t.Fatalf("cancelled request must fail with ErrCenterUnreachable, got %v", err)
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatalf("cancelled request did not settle promptly")
	}

	// A response body over the cap is treated as an incomplete center response.
	previousCap := maxCenterResponseBytes
	maxCenterResponseBytes = 512
	defer func() { maxCenterResponseBytes = previousCap }()
	largeServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(strings.Repeat("x", 2048)))
	}))
	defer largeServer.Close()
	largeClient, err := NewHTTPCenterClient(largeServer.URL, writeServerCAFile(t, largeServer), time.Second)
	if err != nil {
		t.Fatalf("NewHTTPCenterClient large: %v", err)
	}
	if _, err := largeClient.Post(context.Background(), "pat", "/api/v1/search", nil, nil, "req_large"); !errors.Is(err, ErrCenterUnreachable) {
		t.Fatalf("oversized center response must fail with ErrCenterUnreachable, got %v", err)
	}
}

func TestHandlerUsesConfiguredCenterClientAndTimeout(t *testing.T) {
	// Real TLS center built from connector config (center_url + ca_cert_file).
	center := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/search" {
			http.NotFound(w, r)
			return
		}
		rid := r.Header.Get("X-Request-Id")
		page := fixtureSearchPage([]any{fixtureProjectCard(nil)}, nil)
		page["request_id"] = rid
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", rid)
		_ = json.NewEncoder(w).Encode(page)
	}))
	defer center.Close()
	caFile := writeServerCAFile(t, center)
	env := newTestEnv(t, func(options *envOptions) {
		options.useConfigCenter = true
		options.configure = func(cfg *config.Config, _ string) {
			cfg.CenterURL = center.URL
			cfg.CACertFile = caFile
		}
	})
	structured := toolSuccess(t, env.callTool("feedstock_search_projects", map[string]any{"q": "x"}))
	if structured["schema_version"] != "1" {
		t.Fatalf("search through configured TLS center failed: %v", structured)
	}

	// Slow center maps to mcp.center_unreachable at the configured total deadline.
	slow := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	defer slow.Close()
	slowEnv := newTestEnv(t, func(options *envOptions) {
		options.useConfigCenter = true
		options.handlerOpts = append(options.handlerOpts, WithCenterTimeout(200*time.Millisecond))
		options.configure = func(cfg *config.Config, _ string) {
			cfg.CenterURL = slow.URL
			cfg.CACertFile = writeServerCAFile(t, slow)
		}
	})
	started := time.Now()
	rec := slowEnv.callTool("feedstock_search_projects", map[string]any{"q": "x"})
	elapsed := time.Since(started)
	expectToolError(t, rec, "mcp.center_unreachable", "The center service could not be reached.")
	if elapsed > 2*time.Second {
		t.Fatalf("slow center should map to center_unreachable promptly, took %v", elapsed)
	}
}

func TestNewHandlerValidation(t *testing.T) {
	if _, err := NewHandler(nil, t.TempDir(), nil); err == nil {
		t.Fatalf("nil config must fail")
	}
	cfg := testConfig(t.TempDir())
	if _, err := NewHandler(cfg, "", nil, WithPATFile(filepath.Join(t.TempDir(), "pat.txt"))); err != nil {
		t.Fatalf("explicit PAT file must not require dataDir: %v", err)
	}
	if _, err := NewHandler(cfg, "", nil); err == nil {
		t.Fatalf("missing dataDir without PAT override must fail")
	}

	// mcp_listen_port is derived from listen_port when omitted.
	derivedCfg := testConfig(t.TempDir())
	derivedCfg.MCPListenPort = 0
	handler, err := NewHandler(derivedCfg, t.TempDir(), nil, WithCenter(newFakeCenter()), WithPATFile(filepath.Join(t.TempDir(), "pat.txt")))
	if err != nil {
		t.Fatalf("derived port handler: %v", err)
	}
	if handler.mcpPort != 9045 {
		t.Fatalf("derived mcp port: got %d, want 9045", handler.mcpPort)
	}

	// mcp_listen_port equal to listen_port is rejected.
	conflictCfg := testConfig(t.TempDir())
	conflictCfg.MCPListenPort = conflictCfg.ListenPort
	if _, err := NewHandler(conflictCfg, t.TempDir(), nil, WithCenter(newFakeCenter()), WithPATFile(filepath.Join(t.TempDir(), "pat.txt"))); err == nil || !strings.Contains(err.Error(), "must not equal listen_port") {
		t.Fatalf("mcp port conflict must be rejected, got %v", err)
	}

	// Invalid center configuration fails construction when no center is injected.
	badCfg := testConfig(t.TempDir())
	badCfg.CenterURL = "http://center.example"
	if _, err := NewHandler(badCfg, t.TempDir(), nil, WithPATFile(filepath.Join(t.TempDir(), "pat.txt"))); err == nil {
		t.Fatalf("non-https center_url must fail")
	}
	badCACfg := testConfig(t.TempDir())
	badCACfg.CACertFile = filepath.Join(t.TempDir(), "missing-ca.crt")
	if _, err := NewHandler(badCACfg, t.TempDir(), nil, WithPATFile(filepath.Join(t.TempDir(), "pat.txt"))); err == nil {
		t.Fatalf("missing CA file must fail")
	}
}

func TestClientDisconnectCancelsCenterRequest(t *testing.T) {
	// Direct handler test: cancelling the request context stops the center call and suppresses the response.
	env := newTestEnv(t)
	started := make(chan struct{})
	aborted := make(chan struct{})
	env.center.route("/api/v1/search", func(record recordedCenterRequest) (*CenterResponse, error) {
		close(started)
		<-record.Ctx.Done()
		close(aborted)
		return nil, record.Ctx.Err()
	})
	body := mustJSON(t, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "feedstock_search_projects", "arguments": map[string]any{"q": "x"}},
	})
	request := env.newRequest(http.MethodPost, Path, body)
	ctx, cancel := context.WithCancel(context.Background())
	request = request.WithContext(ctx)
	recorder := httptest.NewRecorder()
	finished := make(chan struct{})
	go func() {
		env.handler.ServeHTTP(recorder, request)
		close(finished)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatalf("center request did not start")
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatalf("handler did not finish after cancellation")
	}
	select {
	case <-aborted:
	case <-time.After(time.Second):
		t.Fatalf("in-flight center request was not cancelled")
	}
	if recorder.Body.Len() != 0 {
		t.Fatalf("cancelled tool call must not write a response body, got %q", recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); got != "" {
		t.Fatalf("cancelled tool call must not write a JSON response, got Content-Type %q", got)
	}
	canceledLog := false
	for _, record := range env.logRecords() {
		if record["msg"] == "mcp tool call" && record["tool"] == "feedstock_search_projects" {
			canceledLog = true
			if _, hasCode := record["code"]; hasCode {
				t.Fatalf("cancelled tool call log should carry safe metadata only, got %v", record)
			}
		}
	}
	if !canceledLog {
		t.Fatalf("cancelled tool call must be logged with safe metadata")
	}

	// Network-level test: closing the client request cancels the center request; endpoint stays responsive.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	netEnv := newTestEnv(t, func(options *envOptions) { options.mcpPort = port })
	netStarted := make(chan struct{})
	netAborted := make(chan struct{})
	var once sync.Once
	netEnv.center.route("/api/v1/search", func(record recordedCenterRequest) (*CenterResponse, error) {
		once.Do(func() { close(netStarted) })
		<-record.Ctx.Done()
		close(netAborted)
		return nil, record.Ctx.Err()
	})
	server := &http.Server{Handler: netEnv.handler}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()

	client := &http.Client{Timeout: 5 * time.Second}
	requestCtx, requestCancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, "http://127.0.0.1:"+itoa(port)+Path, strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+testPAT)
	req.Header.Set("MCP-Protocol-Version", "2025-11-25")
	doDone := make(chan struct{})
	go func() {
		resp, err := client.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		close(doDone)
	}()
	select {
	case <-netStarted:
	case <-time.After(3 * time.Second):
		t.Fatalf("network center request did not start")
	}
	requestCancel()
	select {
	case <-netAborted:
	case <-time.After(3 * time.Second):
		t.Fatalf("network client disconnect did not cancel the center request")
	}
	select {
	case <-doDone:
	case <-time.After(3 * time.Second):
		t.Fatalf("cancelled client request did not return")
	}

	// The endpoint keeps serving new requests.
	ping, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:"+itoa(port)+Path, strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"ping"}`))
	if err != nil {
		t.Fatalf("new ping request: %v", err)
	}
	ping.Host = "127.0.0.1:" + itoa(port)
	ping.Header.Set("Content-Type", "application/json")
	ping.Header.Set("Accept", "application/json")
	ping.Header.Set("Authorization", "Bearer "+testPAT)
	ping.Header.Set("MCP-Protocol-Version", "2025-11-25")
	response, err := client.Do(ping)
	if err != nil {
		t.Fatalf("ping after disconnect: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("ping after disconnect status: got %d", response.StatusCode)
	}
}

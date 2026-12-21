package mcp

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const initRequest = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`

func httpCall(t *testing.T, h *httpHarness, id int, name string, args any, version string) *httptest.ResponseRecorder {
	t.Helper()
	argsJSON, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"jsonrpc":"2.0","id":` + itoa(id) + `,"method":"tools/call","params":{"name":` + mustJSONString(t, name) + `,"arguments":` + string(argsJSON) + `}}`
	return h.request("POST", "/mcp", body, baseHTTPHeaders(version))
}

func resultOfHTTP(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if rec.Code != 200 {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	doc := decodeBodyMap(t, rec)
	result, ok := doc["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result in %v", doc)
	}
	return result
}

func TestHTTPToolsFlow(t *testing.T) {
	e := newTestEnv(t)
	// 搜索返回最小 SearchPage；记录 center 请求以校验 PAT/request_id/查询参数。
	e.onCenter("/api/v1/search", func(w http.ResponseWriter, r *http.Request) {
		writeJSONResponse(w, r, http.StatusOK, minimalSearchPage())
	})
	exampleGrant := grantFromExample(t)
	e.onCenter("/api/v1/grants/create", func(w http.ResponseWriter, r *http.Request) {
		writeJSONResponse(w, r, http.StatusCreated, exampleGrant)
	})
	h := e.newHTTPHarness()

	// 1) initialize：鉴权并返回 result；X-Request-Id 为传输 ID。
	rec := h.request("POST", "/mcp", initRequest, map[string]string{
		"Content-Type":  "application/json",
		"Accept":        "application/json, text/event-stream",
		"Authorization": "Bearer " + testPAT,
	})
	if rec.Code != 200 {
		t.Fatalf("initialize status=%d body=%s", rec.Code, rec.Body.String())
	}
	initRID := rec.Header().Get("X-Request-Id")
	if !validRequestID(initRID) || len(initRID) != 36 {
		t.Fatalf("transport X-Request-Id = %q", initRID)
	}
	assertNoHeaders(t, rec, "Mcp-Session-Id")
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q", ct)
	}

	// 2) tools/list：与 spec 完全一致，带有效 PAT 与版本头。
	rec = h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, map[string]string{
		"Content-Type":         "application/json",
		"Accept":               "application/json",
		"Authorization":        "Bearer " + testPAT,
		"MCP-Protocol-Version": "2025-11-25",
	})
	if rec.Code != 200 {
		t.Fatalf("tools/list status=%d body=%s", rec.Code, rec.Body.String())
	}
	if doc := decodeBodyMap(t, rec); !equalJSON(doc["result"], readToolsResult(t)) {
		t.Fatalf("tools/list differs from spec/mcp/tools.json")
	}

	// 3) search：参数映射、中心请求头与 request_id 关联；客户端自带的 X-Request-Id 被忽略。
	e.resetRequests()
	headers := baseHTTPHeaders("2025-11-25")
	headers["X-Request-Id"] = "client-supplied-id"
	headers["Mcp-Session-Id"] = "ignored-session"
	rec = h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"feedstock_search_projects","arguments":{"q":"年度 报告","tags":["财务"],"top_k":5}}}`, headers)
	res := resultOfHTTP(t, rec)
	if res["isError"] != false {
		t.Fatalf("search isError = %v", res)
	}
	transportRID := rec.Header().Get("X-Request-Id")
	if transportRID == "client-supplied-id" || !validRequestID(transportRID) {
		t.Fatalf("transport X-Request-Id = %q", transportRID)
	}
	assertNoHeaders(t, rec, "Mcp-Session-Id")
	sc := res["structuredContent"].(map[string]any)
	if sc["request_id"] != transportRID {
		t.Fatalf("search request_id = %v, want transport %q", sc["request_id"], transportRID)
	}
	reqs := e.centerRequests()
	if len(reqs) != 2 {
		t.Fatalf("search flow center requests = %d (want auth/me + search)", len(reqs))
	}
	if reqs[0].Path != "/api/v1/auth/me" || reqs[1].Path != "/api/v1/search" {
		t.Fatalf("center paths = %s, %s", reqs[0].Path, reqs[1].Path)
	}
	if reqs[0].Header.Get("X-Request-Id") != transportRID || reqs[1].Header.Get("X-Request-Id") != transportRID {
		t.Fatalf("outgoing X-Request-Id not transport id: %q, %q (want %q)", reqs[0].Header.Get("X-Request-Id"), reqs[1].Header.Get("X-Request-Id"), transportRID)
	}
	if reqs[1].Header.Get("Authorization") != "Bearer "+testPAT {
		t.Fatalf("search Authorization wrong")
	}
	if reqs[1].Query.Get("q") != "年度 报告" || reqs[1].Query.Get("tag") != "财务" || reqs[1].Query.Get("top_k") != "5" {
		t.Fatalf("search query = %v", reqs[1].Query)
	}

	// 4) get_project。
	e.onCenter("/api/v1/projects/detail", func(w http.ResponseWriter, r *http.Request) {
		writeJSONResponse(w, r, http.StatusOK, projectDetailFromExample(t))
	})
	rec = httpCall(t, h, 4, "feedstock_get_project", map[string]any{"project_id": testProjID}, "2025-11-25")
	res = resultOfHTTP(t, rec)
	sc = res["structuredContent"].(map[string]any)
	if sc["project_id"] != testProjID || sc["request_id"] != rec.Header().Get("X-Request-Id") {
		t.Fatalf("get_project result = %v", sc)
	}

	// 5) request_access：复用传输层 /auth/me（每次 HTTP 请求仅一次），不重复调用。
	e.resetRequests()
	rec = httpCall(t, h, 5, "feedstock_request_access", accessArgs(), "2025-11-25")
	res = resultOfHTTP(t, rec)
	if res["isError"] != false {
		t.Fatalf("request_access isError: %s", rec.Body.String())
	}
	reqs = e.centerRequests()
	if len(reqs) != 2 {
		t.Fatalf("request_access center requests = %d, want auth/me + grants/create", len(reqs))
	}
	if reqs[0].Path != "/api/v1/auth/me" || reqs[1].Path != "/api/v1/grants/create" {
		t.Fatalf("center paths = %s, %s", reqs[0].Path, reqs[1].Path)
	}
	// 不应为工具再调用一次 /auth/me。
	authCount := 0
	for _, r := range reqs {
		if r.Path == "/api/v1/auth/me" {
			authCount++
		}
	}
	if authCount != 1 {
		t.Fatalf("auth/me called %d times in one HTTP tools/call", authCount)
	}
	grantBody := decodeJSONMap(t, reqs[1].Body)
	subject := grantBody["subject"].(map[string]any)
	if subject["id"] != testUserID || subject["type"] != "user" {
		t.Fatalf("subject = %v, want transport user", subject)
	}
	if reqs[1].Header.Get("X-Request-Id") != rec.Header().Get("X-Request-Id") {
		t.Fatalf("grants X-Request-Id = %q, transport = %q", reqs[1].Header.Get("X-Request-Id"), rec.Header().Get("X-Request-Id"))
	}

	// 6) download：详情 + 取票 + 直连连接器；结果 request_id 与传输 ID 关联。
	// 使用独立 env/fixture，避免与上面的搜索/申请路由互相覆盖。
	f2 := newDLFixture(t, []byte("http-download-content"))
	h2 := f2.e.newHTTPHarness()
	rec = httpCall(t, h2, 6, "feedstock_download_file", map[string]any{"file_id": testFileID, "project_id": testProjID}, "2025-11-25")
	res = resultOfHTTP(t, rec)
	if res["isError"] != false {
		t.Fatalf("download over HTTP failed: %s", rec.Body.String())
	}
	dlRID := rec.Header().Get("X-Request-Id")
	sc = res["structuredContent"].(map[string]any)
	if sc["request_id"] != dlRID {
		t.Fatalf("download request_id = %v, want transport %q", sc["request_id"], dlRID)
	}
	saved := filepath.Join(f2.e.downloadDir, "annual-summary.pdf")
	if got := readFileString(t, saved); got != "http-download-content" {
		t.Fatalf("downloaded content mismatch")
	}
	if sc["saved_path"] != saved {
		t.Fatalf("saved_path = %v", sc["saved_path"])
	}
	// 该 HTTP 请求只调用一次 auth/me；详情与取票共享传输 ID。
	dlReqs := f2.e.centerRequests()
	paths := make([]string, 0, len(dlReqs))
	for _, r := range dlReqs {
		paths = append(paths, r.Path)
		if r.Path == "/api/v1/auth/me" || r.Path == "/api/v1/projects/detail" || r.Path == "/api/v1/files/fetch-ticket" {
			if r.Header.Get("X-Request-Id") != dlRID {
				t.Errorf("%s X-Request-Id = %q, want transport %q", r.Path, r.Header.Get("X-Request-Id"), dlRID)
			}
		}
	}
	wantPaths := []string{"/api/v1/auth/me", "/api/v1/projects/detail", "/api/v1/files/fetch-ticket"}
	if !reflect.DeepEqual(paths, wantPaths) {
		t.Fatalf("download center paths = %v, want %v", paths, wantPaths)
	}
	creqs := f2.e.connectorRequests()
	if len(creqs) != 1 || creqs[0].Header.Get("Authorization") != "Bearer "+testTicket {
		t.Fatalf("connector request wrong")
	}
	if creqs[0].Header.Get("X-Request-Id") != dlRID {
		t.Fatalf("connector X-Request-Id = %q, want %q", creqs[0].Header.Get("X-Request-Id"), dlRID)
	}

	// 7) 工具错误仍为 HTTP 200 + isError；中心 problem 的 request_id 透传。
	e.onCenter("/api/v1/search", func(w http.ResponseWriter, r *http.Request) {
		writeProblemResponse(w, r, http.StatusNotFound, "resource.not_found", "The resource does not exist or is not visible to the caller.", "req-search-404")
	})
	rec = httpCall(t, h, 7, "feedstock_search_projects", map[string]any{"q": "x"}, "2025-11-25")
	if rec.Code != 200 {
		t.Fatalf("tool error HTTP status = %d", rec.Code)
	}
	res = resultOfHTTP(t, rec)
	if res["isError"] != true {
		t.Fatalf("expected isError true: %s", rec.Body.String())
	}
	te := decodeJSONMap(t, []byte(res["content"].([]any)[0].(map[string]any)["text"].(string)))
	if te["code"] != "resource.not_found" || te["request_id"] != "req-search-404" {
		t.Fatalf("tool error = %v", te)
	}
	if rec.Header().Get("X-Request-Id") == "req-search-404" {
		t.Fatalf("transport X-Request-Id should remain the generated transport ID")
	}

	// 8) 最小披露：日志/输出不含 PAT、ticket、原文、查询词、purpose。
	logs := h.logs.String()
	for _, secret := range []string{testPAT, "年度 报告", "用于年度经营分析。", "http-download-content", testTicket} {
		if strings.Contains(logs, secret) {
			t.Fatalf("HTTP log leaked %q: %s", secret, logs)
		}
	}
	// 日志行只含允许字段。
	for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line is not JSON: %q", line)
		}
		for key := range m {
			switch key {
			case "time", "level", "msg", "transport", "tool", "request_id", "code", "duration_ms", "bytes", "file_id", "project_id", "connector_id", "status":
			default:
				t.Fatalf("unexpected HTTP log field %q in %q", key, line)
			}
		}
	}
}

func TestHTTPToolsRequireAuthAndHandleToolErrors(t *testing.T) {
	e := newTestEnv(t)
	h := e.newHTTPHarness()
	// tools/list 无 token → 401；不调用中心。
	headers := baseHTTPHeaders("2025-11-25")
	delete(headers, "Authorization")
	rec := h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, headers)
	assertProblem(t, rec, http.StatusUnauthorized, "auth.login_required")
	if len(e.centerRequests()) != 0 {
		t.Fatalf("tools/list without token called center")
	}
	// 非法参数的工具错误为 200 + isError，且不调用工具相关中心端点（只有 /auth/me）。
	e.resetRequests()
	rec = httpCall(t, h, 2, "feedstock_search_projects", map[string]any{"rrf_k": 7}, "2025-11-25")
	res := resultOfHTTP(t, rec)
	if res["isError"] != true {
		t.Fatalf("expected tool error: %s", rec.Body.String())
	}
	te := decodeJSONMap(t, []byte(res["content"].([]any)[0].(map[string]any)["text"].(string)))
	if te["code"] != CodeInvalidArguments || te["message"] != "invalid arguments: rrf_k: unknown argument" {
		t.Fatalf("tool error = %v", te)
	}
	if len(e.centerRequests()) != 1 || e.centerRequests()[0].Path != "/api/v1/auth/me" {
		t.Fatalf("invalid args should only trigger transport auth: %v", e.centerRequests())
	}
	// 未知工具 → JSON-RPC -32602，HTTP 200。
	rec = h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"nope"}}`, baseHTTPHeaders("2025-11-25"))
	if rec.Code != 200 {
		t.Fatalf("unknown tool status = %d", rec.Code)
	}
	doc := decodeBodyMap(t, rec)
	if doc["error"].(map[string]any)["code"] != float64(-32602) {
		t.Fatalf("unknown tool = %v", doc)
	}
}

func TestHTTPInboundTLSAndShutdown(t *testing.T) {
	e := newTestEnv(t)
	h := e.newHTTPHarness("--tls-cert", e.pki.leafCertFile, "--tls-key", e.pki.leafKeyFile)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	var serveLogs bytes.Buffer
	go func() {
		done <- serveHTTP(ctx, &h.cfg, newHTTPServer(&h.cfg, h.handler), ln, newLogger(&serveLogs))
	}()
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(e.pki.caPEM) {
		t.Fatalf("append test CA")
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}, Timeout: 5 * time.Second}
	url := "https://" + addr + "/mcp"
	req, _ := http.NewRequest("POST", url, strings.NewReader(initRequest))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+testPAT)
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("HTTPS request failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("HTTPS status = %d body=%s", resp.StatusCode, body)
	}
	if resp.Header.Get("X-Request-Id") == "" {
		t.Fatalf("missing X-Request-Id over TLS")
	}
	// 不信任测试 CA 的客户端必须握手失败（入站 TLS 正常校验）。
	badClient := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}, Timeout: 3 * time.Second}
	if resp2, err := badClient.Post(url, "application/json", strings.NewReader(initRequest)); err == nil {
		resp2.Body.Close()
		t.Fatalf("TLS client without CA unexpectedly succeeded")
	}
	// 取消上下文 → 优雅关闭并返回 0。
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("serveHTTP exit = %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("serveHTTP did not shut down")
	}
}

func TestHTTPPlainLoopbackServe(t *testing.T) {
	e := newTestEnv(t)
	h := e.newHTTPHarness()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- serveHTTP(ctx, &h.cfg, newHTTPServer(&h.cfg, h.handler), ln, newLogger(&bytes.Buffer{}))
	}()
	client := &http.Client{Timeout: 5 * time.Second}
	req, _ := http.NewRequest("POST", "http://"+addr+"/mcp", strings.NewReader(initRequest))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+testPAT)
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("plain HTTP request failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("plain loopback status = %d", resp.StatusCode)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("serveHTTP exit = %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("serveHTTP did not shut down")
	}
}

func TestHTTPListenFailureExitCodeOne(t *testing.T) {
	e := newTestEnv(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	cfg := e.httpConfig("--listen", ln.Addr().String())
	var logs bytes.Buffer
	logger := newLogger(&logs)
	proc, err := newProcessor(&cfg, logger)
	if err != nil {
		t.Fatalf("newProcessor: %v", err)
	}
	if code := runHTTP(context.Background(), &cfg, proc, logger); code != 1 {
		t.Fatalf("runHTTP on occupied port exit = %d, want 1", code)
	}
}

func TestHTTPRunLoopbackEndToEndAndSignalExit(t *testing.T) {
	e := newTestEnv(t)
	// 选一个临时空闲端口；HTTP 启动后完成 initialize，再取消上下文，应返回 0。
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("probe listen: %v", err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	var out, errOut bytes.Buffer
	go func() {
		args := []string{
			"--transport", "http",
			"--listen", addr,
			"--center-url", e.centerURL,
			"--download-dir", e.downloadDir,
			"--ca-file", e.caFile,
		}
		done <- Run(ctx, args, strings.NewReader(""), &out, &errOut, func(string) string { return "" })
	}()
	client := &http.Client{Timeout: 2 * time.Second}
	var resp *http.Response
	deadline := time.Now().Add(5 * time.Second)
	for {
		req, _ := http.NewRequest("POST", "http://"+addr+"/mcp", strings.NewReader(initRequest))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", "Bearer "+testPAT)
		resp, err = client.Do(req)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("HTTP server did not become ready: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		cancel()
		t.Fatalf("initialize over Run HTTP = %d", resp.StatusCode)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("Run HTTP exit after cancel = %d, want 0 (stderr=%s)", code, errOut.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("Run HTTP did not exit")
	}
	if strings.Contains(errOut.String(), testPAT) {
		t.Fatalf("PAT leaked to stderr")
	}
}

func TestHTTPDownloadOverTLSFromCLI(t *testing.T) {
	// 已在 TestHTTPToolsFlow 覆盖；此处保留下载文件权限断言在 HTTPS 入口下的验证。
	f := newDLFixture(t, []byte("tls-download-body"))
	h := f.e.newHTTPHarness("--tls-cert", f.e.pki.leafCertFile, "--tls-key", f.e.pki.leafKeyFile)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- serveHTTP(ctx, &h.cfg, newHTTPServer(&h.cfg, h.handler), ln, newLogger(&bytes.Buffer{}))
	}()
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(f.e.pki.caPEM)
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}, Timeout: 10 * time.Second}
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"feedstock_download_file","arguments":{"file_id":"` + testFileID + `","project_id":"` + testProjID + `"}}}`
	req, _ := http.NewRequest("POST", "https://"+addr+"/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+testPAT)
	req.Header.Set("MCP-Protocol-Version", "2025-11-25")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("HTTPS download request: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d body=%s", resp.StatusCode, raw)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	res := doc["result"].(map[string]any)
	if res["isError"] != false {
		t.Fatalf("download error: %s", raw)
	}
	saved := filepath.Join(f.e.downloadDir, "annual-summary.pdf")
	if got := readFileString(t, saved); got != "tls-download-body" {
		t.Fatalf("saved content mismatch")
	}
	info, _ := os.Stat(saved)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("saved mode = %o", info.Mode().Perm())
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("serveHTTP exit = %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("shutdown timeout")
	}
}

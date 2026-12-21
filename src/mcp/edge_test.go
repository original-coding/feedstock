package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestConfigEdgeCases(t *testing.T) {
	dir := downloadDir(t)
	env := map[string]string{"FEEDSTOCK_MCP_PAT": "pat"}

	// 显式空 --transport= 非法；环境变量为空视为未设置（默认 stdio）。
	wantConfigError(t, []string{"--transport=", "--center-url", "https://x", "--download-dir", dir}, env, "transport")
	cfg := mustParseConfig(t, []string{"--center-url", "https://x", "--download-dir", dir}, map[string]string{"FEEDSTOCK_MCP_PAT": "pat", "FEEDSTOCK_MCP_TRANSPORT": ""})
	if cfg.Transport != "stdio" {
		t.Fatalf("empty env transport should default to stdio: %q", cfg.Transport)
	}
	// --help / --version 在任意位置短路，不要求配置、不发起网络请求。
	for _, args := range [][]string{
		{"--help"},
		{"--help", "--bogus"},
		{"--bogus", "--help"},
		{"--center-url", "--help"},
		{"--version", "--bogus"},
		{"--center-url", "--version"},
	} {
		var out, errOut bytes.Buffer
		code := Run(context.Background(), args, strings.NewReader(""), &out, &errOut, func(string) string { return "" })
		if code != 0 || out.Len() == 0 || errOut.Len() != 0 {
			t.Errorf("args %v: code=%d stdout=%q stderr=%q", args, code, out.String(), errOut.String())
		}
	}
	// 大写 scheme 的 center URL 可接受；非法端口拒绝。
	if _, _, err := parseConfig([]string{"--center-url", "HTTPS://localhost:8443", "--download-dir", dir}, envMap(env)); err != nil {
		t.Errorf("uppercase scheme rejected: %v", err)
	}
	wantConfigError(t, []string{"--center-url", "https://localhost:abc", "--download-dir", dir}, env, "center-url")
	// --max-download-bytes 的等号形式与空白。
	cfg = mustParseConfig(t, []string{"--center-url", "https://x", "--download-dir", dir, "--max-download-bytes= 2048 "}, env)
	if cfg.MaxDownloadBytes != 2048 {
		t.Fatalf("max bytes = %d", cfg.MaxDownloadBytes)
	}
}

func TestStdioCRLFAndToolCallMeta(t *testing.T) {
	args := stdioArgs(t)
	lines := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"feedstock_get_project","arguments":{"project_id":"bad"},"_meta":{"progressToken":1}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"feedstock_get_project"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"feedstock_get_project","arguments":{},"extra":1}}`,
	}
	res := runStdioInput(t, args, strings.Join(lines, "\r\n")+"\r\n", stdioEnv(), nil)
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
	}
	if len(res.lines) != 5 {
		t.Fatalf("got %d responses: %s", len(res.lines), res.raw)
	}
	if res.lines[0]["id"] != float64(1) {
		t.Fatalf("initialize over CRLF failed: %v", res.lines[0])
	}
	if res.lines[1]["id"] != float64(2) {
		t.Fatalf("ping over CRLF failed: %v", res.lines[1])
	}
	// _meta 被忽略：进入工具参数校验（工具错误而非 JSON-RPC 错误）。
	if _, hasErr := res.lines[2]["error"]; hasErr {
		t.Fatalf("tools/call with _meta should be accepted: %v", res.lines[2])
	}
	te := toolErrorOf(t, res.lines[2])
	if te["code"] != CodeInvalidArguments || te["message"] != "invalid arguments: project_id: invalid UUID" {
		t.Fatalf("tool error = %v", te)
	}
	// arguments 缺省为 {} → 参数校验错误。
	if _, hasErr := res.lines[3]["error"]; hasErr {
		t.Fatalf("arguments omitted should default to {}: %v", res.lines[3])
	}
	te = toolErrorOf(t, res.lines[3])
	if te["message"] != "invalid arguments: project_id: required" {
		t.Fatalf("missing project_id message = %v", te)
	}
	// tools/call 其他字段 → -32602。
	assertRPCError(t, res.lines[4], float64(5), -32602)
}

func TestConnectorURLNormalization(t *testing.T) {
	fid := testFileID
	cases := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{"plain", "https://connector.example/v1/files/content", "https://connector.example/v1/files/content?file_id=" + fid, false},
		{"existing query", "https://connector.example/v1/files/content?region=cn", "https://connector.example/v1/files/content?region=cn&file_id=" + fid, false},
		{"trailing question", "https://connector.example/v1/files/content?", "https://connector.example/v1/files/content?file_id=" + fid, false},
		{"trim spaces", "  https://connector.example/v1/files/content  ", "https://connector.example/v1/files/content?file_id=" + fid, false},
		{"uppercase scheme", "HTTPS://connector.example/v1/files/content", "https://connector.example/v1/files/content?file_id=" + fid, false},
		{"http rejected", "http://connector.example/v1/files/content", "", true},
		{"userinfo rejected", "https://user:pass@connector.example/v1/files/content", "", true},
		{"fragment rejected", "https://connector.example/v1/files/content#frag", "", true},
		{"empty fragment rejected", "https://connector.example/v1/files/content#", "", true},
		{"existing file_id rejected", "https://connector.example/v1/files/content?file_id=other", "", true},
		{"existing file_id among others rejected", "https://connector.example/v1/files/content?a=1&file_id=other", "", true},
		{"relative rejected", "/v1/files/content", "", true},
		{"empty rejected", "", "", true},
		{"too long rejected", "https://connector.example/v1/files/content?x=" + strings.Repeat("a", 2100), "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeConnectorURL(tc.raw, fid)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("accepted %q -> %q, want error", tc.raw, got)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("normalize %q = %q, %v; want %q", tc.raw, got, err, tc.want)
			}
		})
	}
	// 解析 Ticket：空 fragment 等非法 connector_url → mcp.center_invalid_response。
	for _, rawURL := range []string{
		"https://connector.example/v1/files/content#",
		"https://connector.example/v1/files/content?file_id=other",
		"http://connector.example/v1/files/content",
	} {
		doc := map[string]any{
			"schema_version": "1", "ticket": strings.Repeat("t", 40), "connector_url": rawURL,
			"expires_at": "2026-12-31T00:00:00Z", "file_id": testFileID, "file_hash": strings.Repeat("a", 64),
		}
		raw, _ := json.Marshal(doc)
		if _, te := parseTicketResponse(raw, testFileID, "rid"); te == nil || te.Code != CodeCenterInvalidResponse {
			t.Errorf("ticket connector_url %q: te = %+v", rawURL, te)
		}
	}
}

func TestDownloadEmptyHashHeaderAndTrailingFragmentTicket(t *testing.T) {
	t.Run("empty content-hash header is hash mismatch", func(t *testing.T) {
		content := []byte("empty-hash-header")
		f := newDLFixture(t, content)
		f.e.onConnector(func(w http.ResponseWriter, r *http.Request) {
			w.Header()["X-Feedstock-Content-Hash"] = []string{""}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", `attachment; filename="x.bin"`)
			w.Header().Set("X-Request-Id", requestIDFor(r))
			w.WriteHeader(200)
			_, _ = w.Write(content)
		})
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeDownloadHashMismatch {
			t.Fatalf("got %s", raw)
		}
		assertDirEmpty(t, f.e.downloadDir)
	})

	t.Run("ticket connector url with empty fragment rejected", func(t *testing.T) {
		content := []byte("fragment-ticket")
		f := newDLFixture(t, content)
		f.e.onCenter("/api/v1/files/fetch-ticket", func(w http.ResponseWriter, r *http.Request) {
			doc := f.ticketDoc()
			doc["connector_url"] = f.connectorURL + "#"
			writeJSONResponse(w, r, 200, doc)
		})
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeCenterInvalidResponse {
			t.Fatalf("got %s", raw)
		}
		if len(f.e.connectorRequests()) != 0 {
			t.Fatalf("connector called for invalid connector_url")
		}
		assertDirEmpty(t, f.e.downloadDir)
	})
}

func TestHTTPIgnoresSessionAndModernHeaders(t *testing.T) {
	e := newTestEnv(t)
	h := e.newHTTPHarness()
	headers := baseHTTPHeaders("2025-11-25")
	headers["Mcp-Session-Id"] = "session-ignored"
	headers["Last-Event-ID"] = "event-ignored"
	headers["Mcp-Method"] = "tools/list"
	headers["Mcp-Name"] = "feedstock_search_projects"
	rec := h.request("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, headers)
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	doc := decodeBodyMap(t, rec)
	if doc["result"] == nil {
		t.Fatalf("ping result missing: %v", doc)
	}
	assertNoHeaders(t, rec, "Mcp-Session-Id", "Mcp-Method", "Mcp-Name", "Access-Control-Allow-Origin")
}

func TestInvalidArgumentsMessageTruncated(t *testing.T) {
	// 大量未知参数时，无效参数消息仍必须 ≤512 字符且保留安全前缀。
	var sb strings.Builder
	sb.WriteString(`{"k00":1`)
	for i := 1; i < 60; i++ {
		sb.WriteString(`,"k`)
		if i < 10 {
			sb.WriteString("0")
		}
		sb.WriteString(itoa(i))
		sb.WriteString(`":1`)
	}
	sb.WriteString("}")
	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"feedstock_search_projects","arguments":` + sb.String() + `}}`
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}` + "\n" + call + "\n"
	res := runStdioInput(t, stdioArgs(t), input, stdioEnv(), nil)
	if res.code != 0 || len(res.lines) != 2 {
		t.Fatalf("code=%d lines=%d", res.code, len(res.lines))
	}
	te := toolErrorOf(t, res.lines[1])
	if te["code"] != CodeInvalidArguments {
		t.Fatalf("code = %v", te["code"])
	}
	msg, _ := te["message"].(string)
	if len([]rune(msg)) > 512 {
		t.Fatalf("message length = %d, want <= 512", len([]rune(msg)))
	}
	if !strings.HasPrefix(msg, "invalid arguments: k00: unknown argument") {
		t.Fatalf("message prefix lost: %q", msg)
	}
}

func TestHTTPNotificationRequiresAuth(t *testing.T) {
	e := newTestEnv(t)
	h := e.newHTTPHarness()
	headers := baseHTTPHeaders("2025-11-25")
	delete(headers, "Authorization")
	rec := h.request("POST", "/mcp", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, headers)
	assertProblem(t, rec, http.StatusUnauthorized, "auth.login_required")
	if len(e.centerRequests()) != 0 {
		t.Fatalf("notification without auth called center")
	}
}

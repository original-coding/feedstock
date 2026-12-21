package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type stdioRunResult struct {
	lines  []map[string]any
	raw    string
	stderr string
	code   int
}

func runStdioInput(t *testing.T, args []string, input string, env map[string]string, stdout io.Writer) stdioRunResult {
	t.Helper()
	if stdout == nil {
		stdout = &bytes.Buffer{}
	}
	outBuf, ok := stdout.(*bytes.Buffer)
	if !ok {
		outBuf = nil
	}
	var errBuf bytes.Buffer
	getenv := func(key string) string { return env[key] }
	code := Run(context.Background(), args, strings.NewReader(input), stdout, &errBuf, getenv)
	res := stdioRunResult{stderr: errBuf.String(), code: code}
	if outBuf != nil {
		res.raw = outBuf.String()
		for _, line := range strings.Split(strings.TrimSuffix(res.raw, "\n"), "\n") {
			if line == "" {
				continue
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				t.Fatalf("stdout line is not JSON: %q: %v", line, err)
			}
			res.lines = append(res.lines, m)
		}
	}
	return res
}

// downloadDir 在测试临时目录下创建权限为 0700 的专用下载目录。
func downloadDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "downloads")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("mkdir download dir: %v", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatalf("chmod download dir: %v", err)
	}
	return dir
}

func stdioArgs(t *testing.T, extra ...string) []string {
	t.Helper()
	args := []string{"--center-url", "https://localhost:8443", "--download-dir", downloadDir(t)}
	return append(args, extra...)
}

func stdioEnv() map[string]string {
	return map[string]string{"FEEDSTOCK_MCP_PAT": "test-pat-secret-0123456789"}
}

func TestCLIHelpAndVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run(context.Background(), []string{"--version"}, strings.NewReader(""), &out, &errOut, func(string) string { return "" }); code != 0 {
		t.Fatalf("--version exit = %d", code)
	}
	if out.String() != "feedstock-mcp 0.1.0\n" {
		t.Fatalf("--version stdout = %q", out.String())
	}
	if errOut.Len() != 0 {
		t.Fatalf("--version stderr = %q", errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := Run(context.Background(), []string{"--help"}, strings.NewReader(""), &out, &errOut, func(string) string { return "" }); code != 0 {
		t.Fatalf("--help exit = %d", code)
	}
	help := out.String()
	for _, want := range []string{
		"feedstock-mcp", "--transport", "--center-url", "--pat-file", "--ca-file",
		"--download-dir", "--listen", "--tls-cert", "--tls-key", "--allowed-origin",
		"--max-download-bytes", "FEEDSTOCK_MCP_PAT_FILE", "FEEDSTOCK_CENTER_URL",
		"FEEDSTOCK_MCP_DOWNLOAD_DIR", "127.0.0.1:8765", "1073741824", "--help", "--version",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("--help output missing %q", want)
		}
	}
	if errOut.Len() != 0 {
		t.Fatalf("--help stderr = %q", errOut.String())
	}
}

func TestStdioLifecycleAndToolsList(t *testing.T) {
	args := stdioArgs(t)
	lines := []string{
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":3,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":"list-2","method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/list","params":{"_meta":{"progressToken":1}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/list","params":{"cursor":"abc"}}`,
		`{"jsonrpc":"2.0","id":8,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":9,"method":"does/not/exist"}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"nope","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"feedstock_get_project","arguments":{"project_id":"not-a-uuid"}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"feedstock_search_projects","arguments":{"q":"年度报告","rrf_k":7}}}`,
		`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"feedstock_search_projects","arguments":"not-an-object"}}`,
		`{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"feedstock_search_projects","arguments":{"q":"x"},"extra":1}}`,
	}
	res := runStdioInput(t, args, strings.Join(lines, "\n")+"\n", stdioEnv(), nil)
	if res.code != 0 {
		t.Fatalf("exit = %d, stderr=%s", res.code, res.stderr)
	}
	// 两个通知不产生输出；其余 15 条请求各一条响应。
	if len(res.lines) != 15 {
		t.Fatalf("got %d responses, want 15: %s", len(res.lines), res.raw)
	}

	// 1: ping works before initialize
	if res.lines[0]["id"] != float64(1) || !reflect.DeepEqual(res.lines[0]["result"], map[string]any{}) {
		t.Fatalf("ping before initialize = %v", res.lines[0])
	}
	// 2: tools/list before initialize -> -32600
	assertRPCError(t, res.lines[1], float64(2), -32600)
	// 3: initialize result equals spec example
	wantInit := readExampleResult(t, "initialize.result.json")
	gotInit := res.lines[2]["result"]
	if !reflect.DeepEqual(gotInit, wantInit) {
		t.Fatalf("initialize result mismatch:\n got: %#v\nwant: %#v", gotInit, wantInit)
	}
	// 4: duplicate initialize -> -32600
	assertRPCError(t, res.lines[3], float64(4), -32600)
	// 5: tools/list equals spec/mcp/tools.json
	wantTools := readToolsResult(t)
	if !reflect.DeepEqual(res.lines[4]["result"], wantTools) {
		t.Fatalf("tools/list result differs from spec/mcp/tools.json")
	}
	if res.lines[4]["id"] != float64(5) {
		t.Fatalf("tools/list id = %v", res.lines[4]["id"])
	}
	// 6: string id echoed + params {}
	if res.lines[5]["id"] != "list-2" || !reflect.DeepEqual(res.lines[5]["result"], wantTools) {
		t.Fatalf("tools/list with string id = %v", res.lines[5])
	}
	// 7: _meta ignored
	if !reflect.DeepEqual(res.lines[6]["result"], wantTools) {
		t.Fatalf("tools/list with _meta = %v", res.lines[6])
	}
	// 8: cursor -> -32602
	assertRPCError(t, res.lines[7], float64(7), -32602)
	// 9: ping after init
	if res.lines[8]["id"] != float64(8) || !reflect.DeepEqual(res.lines[8]["result"], map[string]any{}) {
		t.Fatalf("ping = %v", res.lines[8])
	}
	// 10: unknown method -> -32601
	assertRPCError(t, res.lines[9], float64(9), -32601)
	// 11: unknown tool -> -32602 with message
	errObj := rpcErrorOf(t, res.lines[10])
	if errObj["code"] != float64(-32602) || errObj["message"] != "Unknown tool: nope" {
		t.Fatalf("unknown tool error = %v", errObj)
	}
	// 12: invalid arguments is a tool error (isError true), not JSON-RPC error
	if _, hasErr := res.lines[11]["error"]; hasErr {
		t.Fatalf("invalid arguments must be a tool result, got error: %v", res.lines[11])
	}
	te := toolErrorOf(t, res.lines[11])
	if te["code"] != CodeInvalidArguments || te["message"] != "invalid arguments: project_id: invalid UUID" {
		t.Fatalf("invalid project_id tool error = %v", te)
	}
	// 13: rrf_k unknown argument exact message from contract example
	te = toolErrorOf(t, res.lines[12])
	if te["code"] != CodeInvalidArguments || te["message"] != "invalid arguments: rrf_k: unknown argument" {
		t.Fatalf("rrf_k tool error = %v", te)
	}
	// 14: arguments not object -> -32602
	assertRPCError(t, res.lines[13], float64(13), -32602)
	// 15: unexpected params field -> -32602
	assertRPCError(t, res.lines[14], float64(14), -32602)

	// 敏感信息不得出现在 stdout/stderr。
	for _, secret := range []string{"test-pat-secret-0123456789"} {
		if strings.Contains(res.raw, secret) || strings.Contains(res.stderr, secret) {
			t.Fatalf("secret leaked into stdio output")
		}
	}
}

func assertRPCError(t *testing.T, resp map[string]any, wantID any, wantCode int) {
	t.Helper()
	if resp["jsonrpc"] != "2.0" {
		t.Fatalf("missing jsonrpc 2.0: %v", resp)
	}
	if wantID != nil && resp["id"] != wantID {
		t.Fatalf("id = %#v, want %#v (%v)", resp["id"], wantID, resp)
	}
	errObj := rpcErrorOf(t, resp)
	if errObj["code"] != float64(wantCode) {
		t.Fatalf("error code = %v, want %d (%v)", errObj["code"], wantCode, resp)
	}
}

func rpcErrorOf(t *testing.T, resp map[string]any) map[string]any {
	t.Helper()
	raw, ok := resp["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected JSON-RPC error object, got %v", resp)
	}
	return raw
}

func toolErrorOf(t *testing.T, resp map[string]any) map[string]any {
	t.Helper()
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("expected tool result, got %v", resp)
	}
	if result["isError"] != true {
		t.Fatalf("expected isError=true, got %v", result)
	}
	if _, ok := result["structuredContent"]; ok {
		t.Fatalf("tool error must not carry structuredContent: %v", result)
	}
	content, ok := result["content"].([]any)
	if !ok || len(content) != 1 {
		t.Fatalf("tool error content must have exactly one block: %v", result)
	}
	block, ok := content[0].(map[string]any)
	if !ok || block["type"] != "text" {
		t.Fatalf("tool error content[0] must be text: %v", content[0])
	}
	text, _ := block["text"].(string)
	var te map[string]any
	if err := json.Unmarshal([]byte(text), &te); err != nil {
		t.Fatalf("tool error text is not JSON: %q", text)
	}
	if len(te) != 3 {
		t.Fatalf("tool error fields must be exactly code/message/request_id: %v", te)
	}
	if rid, _ := te["request_id"].(string); !validRequestID(rid) || len(rid) != 36 {
		t.Fatalf("tool error request_id is not a UUID v4: %q", rid)
	}
	return te
}

func readToolsResult(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "mcp", "tools.json"))
	if err != nil {
		t.Fatalf("read tools.json: %v", err)
	}
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("parse tools.json: %v", err)
	}
	return v
}

func readExampleResult(t *testing.T, name string) any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "mcp", "examples", name))
	if err != nil {
		t.Fatalf("read example %s: %v", name, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse example %s: %v", name, err)
	}
	return doc["result"]
}

func TestStdioInitializeNegotiationAndValidation(t *testing.T) {
	args := stdioArgs(t)
	lines := []string{
		// 未初始化时的非法 initialize 不置位
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		// 不支持版本 → 返回默认最新版本
		`{"jsonrpc":"2.0","id":3,"method":"initialize","params":{"protocolVersion":"2026-07-28","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		// 支持的旧修订原样回显
		`{"jsonrpc":"2.0","id":4,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`,
		// 错误 params 顺序：在已有 initialize 前先测
	}
	res := runStdioInput(t, args, strings.Join(lines, "\n")+"\n", stdioEnv(), nil)
	if res.code != 0 {
		t.Fatalf("exit = %d", res.code)
	}
	assertRPCError(t, res.lines[0], float64(1), -32602)
	assertRPCError(t, res.lines[1], float64(2), -32600)
	init3 := res.lines[2]["result"].(map[string]any)
	if init3["protocolVersion"] != "2025-11-25" {
		t.Fatalf("unsupported requested version must negotiate to default: %v", init3)
	}
	// 已成功初始化后重复 initialize → -32600
	assertRPCError(t, res.lines[3], float64(4), -32600)

	// 旧修订回显单独一次运行
	res2 := runStdioInput(t, args, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`+"\n", stdioEnv(), nil)
	if got := res2.lines[0]["result"].(map[string]any)["protocolVersion"]; got != "2025-06-18" {
		t.Fatalf("2025-06-18 not echoed: %v", got)
	}

	// 各类非法 initialize params → -32602；随后仍可正常初始化
	badParams := []string{
		`{}`,
		`{"protocolVersion":123,"capabilities":{},"clientInfo":{"name":"t","version":"1"}}`,
		`{"protocolVersion":"2025-11-25","capabilities":[],"clientInfo":{"name":"t","version":"1"}}`,
		`{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t"}}`,
		`{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"1","title":5}}`,
		`"not-object"`,
	}
	var sb strings.Builder
	for i, p := range badParams {
		sb.WriteString(`{"jsonrpc":"2.0","id":` + itoa(i+1) + `,"method":"initialize","params":` + p + "}\n")
	}
	sb.WriteString(`{"jsonrpc":"2.0","id":99,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{"roots":{}},"clientInfo":{"name":"t","version":"1","title":"T"},"unknown":true}}` + "\n")
	res3 := runStdioInput(t, args, sb.String(), stdioEnv(), nil)
	for i := range badParams {
		assertRPCError(t, res3.lines[i], float64(i+1), -32602)
	}
	if _, ok := res3.lines[len(badParams)]["result"]; !ok {
		t.Fatalf("valid initialize after bad params failed: %v", res3.lines[len(badParams)])
	}
}

func TestStdioInvalidInputAndLineLimit(t *testing.T) {
	args := stdioArgs(t)
	big := `{"jsonrpc":"2.0","id":9,"method":"ping","params":{"pad":"` + strings.Repeat("a", 1<<20) + `"}}`
	lines := []string{
		"",
		"   ",
		`not json`,
		`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`,
		`{"jsonrpc":"2.0","id":true,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":1.5,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":null,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":5,"method":""}`,
		`{"jsonrpc":"1.0","id":6,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":7,"method":"ping","params":[]}`,
		"{\"jsonrpc\":\"2.0\",\"id\":8,\"method\":\"ping\",\"params\":{\"x\":\"\xff\"}}",
		big,
		`{"jsonrpc":"2.0","id":10,"method":"ping"}`,
	}
	res := runStdioInput(t, args, strings.Join(lines, "\n")+"\n", stdioEnv(), nil)
	if res.code != 0 {
		t.Fatalf("exit=%d stderr=%s", res.code, res.stderr)
	}
	// 空行、空白行被忽略：响应依次对应 not json, batch, id true, id 1.5, id null, method "", jsonrpc 1.0, id 7, invalid utf8, big, ping 10 => 11 条。
	if len(res.lines) != 11 {
		t.Fatalf("got %d responses, want 11: %s", len(res.lines), res.raw)
	}
	assertRPCError(t, res.lines[0], nil, -32700)
	assertRPCError(t, res.lines[1], nil, -32600)
	assertRPCError(t, res.lines[2], nil, -32600)
	assertRPCError(t, res.lines[3], nil, -32600)
	assertRPCError(t, res.lines[4], nil, -32600)
	assertRPCError(t, res.lines[5], float64(5), -32600)
	assertRPCError(t, res.lines[6], float64(6), -32600)
	// ping 忽略 params，即使 params 是数组
	if res.lines[7]["id"] != float64(7) || !reflect.DeepEqual(res.lines[7]["result"], map[string]any{}) {
		t.Fatalf("ping with array params = %v", res.lines[7])
	}
	assertRPCError(t, res.lines[8], nil, -32700)
	assertRPCError(t, res.lines[9], nil, -32700)
	if res.lines[10]["id"] != float64(10) || !reflect.DeepEqual(res.lines[10]["result"], map[string]any{}) {
		t.Fatalf("ping after errors = %v", res.lines[10])
	}
}

func TestStdioEOFAndNotifications(t *testing.T) {
	args := stdioArgs(t)
	// 空输入 → EOF，退出码 0，无 stdout。
	res := runStdioInput(t, args, "", stdioEnv(), nil)
	if res.code != 0 || res.raw != "" {
		t.Fatalf("empty input: code=%d raw=%q", res.code, res.raw)
	}
	// 通知（含未知通知）不产生输出；最后一行无换行也可处理。
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/unknown"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`
	res = runStdioInput(t, args, input, stdioEnv(), nil)
	if res.code != 0 {
		t.Fatalf("exit=%d", res.code)
	}
	if len(res.lines) != 2 {
		t.Fatalf("notifications produced output: %s", res.raw)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestStdioStdoutWriteFailure(t *testing.T) {
	args := stdioArgs(t)
	dir := t.TempDir()
	_ = dir
	code := Run(context.Background(), args, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), failingWriter{}, io.Discard, func(k string) string { return stdioEnv()[k] })
	if code != 1 {
		t.Fatalf("stdout write failure exit = %d, want 1", code)
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

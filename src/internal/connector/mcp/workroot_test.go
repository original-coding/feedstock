package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/original-coding/feedstock/src/internal/agentguide"
)

func TestResolveWorkRootMatrix(t *testing.T) {
	standalone := t.TempDir()
	container := "/data"

	cases := []struct {
		name     string
		dataDir  string
		env      string
		override *string
		want     string
		wantOK   bool
	}{
		{name: "env overrides standalone dataDir", dataDir: standalone, env: "/host/data", want: "/host/data", wantOK: true},
		{name: "env cleaned", dataDir: standalone, env: "/host/./data/../data/", want: "/host/data", wantOK: true},
		{name: "standalone dataDir returned", dataDir: standalone, env: "", want: standalone, wantOK: true},
		{name: "standalone dataDir cleaned", dataDir: standalone + string(os.PathSeparator), env: "", want: standalone, wantOK: true},
		{name: "container with env", dataDir: container, env: "/host/docker/data", want: "/host/docker/data", wantOK: true},
		{name: "container cleaned with env", dataDir: "/data/", env: "/host/docker/data", want: "/host/docker/data", wantOK: true},
		{name: "container without env is unavailable", dataDir: container, env: "", want: "", wantOK: false},
		{name: "container trailing slash without env is unavailable", dataDir: "/data/", env: "", want: "", wantOK: false},
		{name: "container dot segment without env is unavailable", dataDir: "/data/.", env: "", want: "", wantOK: false},
		{name: "relative env does not fall back to standalone dataDir", dataDir: standalone, env: "relative/root", want: "", wantOK: false},
		{name: "relative env on container is unavailable", dataDir: container, env: "relative/root", want: "", wantOK: false},
		{name: "env with control character is invalid", dataDir: standalone, env: "/host/\x1bdata", want: "", wantOK: false},
		{name: "env with newline is invalid", dataDir: standalone, env: "/host/data\n", want: "", wantOK: false},
		{name: "whitespace env is invalid", dataDir: standalone, env: "   ", want: "", wantOK: false},
		{name: "empty dataDir is unavailable", dataDir: "", env: "", want: "", wantOK: false},
		{name: "relative dataDir is unavailable", dataDir: "relative/data", env: "", want: "", wantOK: false},
		{name: "dataDir under container path is not the container root", dataDir: "/data/other", env: "", want: "/data/other", wantOK: true},
		{name: "env /data is never returned", dataDir: standalone, env: "/data", want: "", wantOK: false},
		{name: "env /data/ is never returned", dataDir: standalone, env: "/data/", want: "", wantOK: false},
		{name: "env cleaning to /data is never returned", dataDir: standalone, env: "/data/.", want: "", wantOK: false},
		{name: "env under /data is not the container root", dataDir: standalone, env: "/data/other", want: "/data/other", wantOK: true},
		{name: "override wins over env and container dataDir", dataDir: container, env: "/host/env", override: strPtr("/host/injected"), want: "/host/injected", wantOK: true},
		{name: "invalid override is unavailable", dataDir: container, env: "/host/env", override: strPtr("relative"), want: "", wantOK: false},
		{name: "override /data is never returned", dataDir: container, env: "/host/env", override: strPtr("/data"), want: "", wantOK: false},
		{name: "override cleaning to /data is never returned", dataDir: standalone, env: "/host/env", override: strPtr("/data/."), want: "", wantOK: false},
		{name: "override under /data is not the container root", dataDir: container, env: "/host/env", override: strPtr("/data/other"), want: "/data/other", wantOK: true},
		{name: "empty override is unavailable", dataDir: standalone, env: "/host/env", override: strPtr(""), want: "", wantOK: false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv(workRootEnvVar, testCase.env)
			got, ok := resolveWorkRoot(testCase.dataDir, testCase.override)
			if got != testCase.want || ok != testCase.wantOK {
				t.Fatalf("resolveWorkRoot(%q, env=%q, override=%v) = (%q, %v); want (%q, %v)",
					testCase.dataDir, testCase.env, testCase.override, got, ok, testCase.want, testCase.wantOK)
			}
		})
	}
}

func TestValidateWorkRootPath(t *testing.T) {
	for _, raw := range []string{"/host/data", "/host/data/", "/a/./b/../c", "/data/other", "/data/other/"} {
		got, ok := validateWorkRootPath(raw)
		if !ok || !filepath.IsAbs(got) {
			t.Fatalf("validateWorkRootPath(%q) = (%q, %v); want absolute", raw, got, ok)
		}
	}
	for _, raw := range []string{"", "relative", " ", "/host/data\x00", "/host/data\n", "/host/data\x7f", "./data", "/data", "/data/", "/data/.", "/data/../data"} {
		if got, ok := validateWorkRootPath(raw); ok {
			t.Fatalf("validateWorkRootPath(%q) = (%q, true); want invalid", raw, got)
		}
	}
}

const workRootUnavailableMessage = "The ingest work root is unavailable for this instance."

// rawToolResult decodes a JSON-RPC tools/call response whose content[0].text is
// raw text (Markdown or compact JSON) rather than requiring JSON.
func rawToolResult(t *testing.T, recorder *httptest.ResponseRecorder) (map[string]any, string) {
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
	text, ok := block["text"].(string)
	if !ok {
		t.Fatalf("content[0].text: expected string, got %T", block["text"])
	}
	return result, text
}

func newContainerEnv(t *testing.T, envRoot *string, opts ...func(*envOptions)) *testEnv {
	t.Helper()
	patDir := t.TempDir()
	return newTestEnv(t, func(options *envOptions) {
		options.dir = containerDataDir
		options.patFile = filepath.Join(patDir, "secrets", "pat.txt")
		options.workRootEnv = envRoot
		for _, opt := range opts {
			opt(options)
		}
	})
}

func assertWorkRootSuccess(t *testing.T, env *testEnv, wantRoot string) {
	t.Helper()
	recorder := env.callTool("feedstock_get_ingest_work_root", map[string]any{})
	result, text := rawToolResult(t, recorder)
	if result["isError"] != false {
		t.Fatalf("isError: got %v, want false", result["isError"])
	}
	if len(result) != 3 {
		t.Fatalf("result fields: got %v, want content/structuredContent/isError only", result)
	}
	wantObject := map[string]any{"work_root": wantRoot}
	wantJSON := string(mustJSON(t, wantObject))
	if text != wantJSON {
		t.Fatalf("content[0].text: got %q, want %q", text, wantJSON)
	}
	structured := asMap(t, result["structuredContent"], "structuredContent")
	if !reflect.DeepEqual(structured, wantObject) {
		t.Fatalf("structuredContent: got %v, want %v", structured, wantObject)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		t.Fatalf("content[0].text is not JSON: %v", err)
	}
	if !reflect.DeepEqual(parsed, structured) {
		t.Fatalf("content[0].text JSON does not equal structuredContent: %v vs %v", parsed, structured)
	}
	for _, forbidden := range []string{"schema_version", "request_id"} {
		if strings.Contains(recorder.Body.String(), forbidden) {
			t.Fatalf("work root result must not contain %s: %s", forbidden, recorder.Body.String())
		}
	}
	if got := env.center.allRequests(); len(got) != 0 {
		t.Fatalf("local tools must not call the center, got %d calls", len(got))
	}
}

func assertWorkRootUnavailable(t *testing.T, env *testEnv) map[string]any {
	t.Helper()
	recorder := env.callTool("feedstock_get_ingest_work_root", map[string]any{})
	toolErr := expectToolError(t, recorder, "mcp.work_root_unavailable", workRootUnavailableMessage)
	blob := recorder.Body.String()
	if strings.Contains(blob, containerDataDir) {
		t.Fatalf("unavailable work root result must not contain %q: %s", containerDataDir, blob)
	}
	if got := env.center.allRequests(); len(got) != 0 {
		t.Fatalf("local tools must not call the center, got %d calls", len(got))
	}
	return toolErr
}

func TestGetIngestWorkRootResolution(t *testing.T) {
	t.Run("env override on standalone instance", func(t *testing.T) {
		env := newTestEnv(t, func(options *envOptions) {
			options.dir = t.TempDir()
			options.workRootEnv = strPtr("/host/mounted/data")
		})
		assertWorkRootSuccess(t, env, "/host/mounted/data")
	})

	t.Run("standalone dataDir", func(t *testing.T) {
		dir := t.TempDir()
		env := newTestEnv(t, func(options *envOptions) { options.dir = dir })
		assertWorkRootSuccess(t, env, filepath.Clean(dir))
	})

	t.Run("container /data with injected env", func(t *testing.T) {
		env := newContainerEnv(t, strPtr("/host/container/data"))
		assertWorkRootSuccess(t, env, "/host/container/data")
	})

	t.Run("container /data without env", func(t *testing.T) {
		env := newContainerEnv(t, nil)
		assertWorkRootUnavailable(t, env)
		// The guide does not depend on the work root.
		guideRecorder := env.callTool("feedstock_get_ingest_guide", map[string]any{})
		guideResult, guideText := rawToolResult(t, guideRecorder)
		if guideResult["isError"] != false || guideText != agentguide.Text() {
			t.Fatalf("guide must be unaffected by an unavailable work root")
		}
		// The three center tools are unaffected too.
		env.center.respond("/api/v1/search", &CenterResponse{Status: 200, Body: []byte(`{"schema_version":"1","items":[],"page":1,"page_size":10,"total":0}`)})
		toolSuccess(t, env.callTool("feedstock_search_projects", map[string]any{}))
	})

	t.Run("invalid relative env is rejected without fallback or path leak", func(t *testing.T) {
		dir := t.TempDir()
		env := newTestEnv(t, func(options *envOptions) {
			options.dir = dir
			options.workRootEnv = strPtr("relative/work-root")
		})
		assertWorkRootUnavailable(t, env)
		blob := env.logs.String()
		if strings.Contains(blob, "relative/work-root") {
			t.Fatalf("logs must not contain the invalid work root value: %s", blob)
		}
	})

	t.Run("invalid control-character env is rejected", func(t *testing.T) {
		env := newTestEnv(t, func(options *envOptions) {
			options.dir = t.TempDir()
			options.workRootEnv = strPtr("/host/\x1bdata")
		})
		assertWorkRootUnavailable(t, env)
	})

	t.Run("env /data is rejected without fallback", func(t *testing.T) {
		env := newTestEnv(t, func(options *envOptions) {
			options.dir = t.TempDir()
			options.workRootEnv = strPtr("/data")
		})
		assertWorkRootUnavailable(t, env)
	})

	t.Run("env cleaning to /data is rejected without fallback", func(t *testing.T) {
		env := newTestEnv(t, func(options *envOptions) {
			options.dir = t.TempDir()
			options.workRootEnv = strPtr("/data/.")
		})
		assertWorkRootUnavailable(t, env)
	})

	t.Run("env under /data is not the container root", func(t *testing.T) {
		env := newTestEnv(t, func(options *envOptions) {
			options.dir = t.TempDir()
			options.workRootEnv = strPtr("/data/other")
		})
		assertWorkRootSuccess(t, env, "/data/other")
	})

	t.Run("WithWorkRoot overrides env", func(t *testing.T) {
		env := newContainerEnv(t, strPtr("/host/env"), func(options *envOptions) {
			options.workRoot = strPtr("/host/injected")
		})
		assertWorkRootSuccess(t, env, "/host/injected")
	})

	t.Run("empty WithWorkRoot disables the work root", func(t *testing.T) {
		env := newTestEnv(t, func(options *envOptions) {
			options.dir = t.TempDir()
			options.workRoot = strPtr("")
		})
		assertWorkRootUnavailable(t, env)
	})

	t.Run("WithWorkRoot /data is rejected", func(t *testing.T) {
		env := newContainerEnv(t, strPtr("/host/env"), func(options *envOptions) {
			options.workRoot = strPtr("/data")
		})
		assertWorkRootUnavailable(t, env)
	})
}

func TestGetIngestGuideResult(t *testing.T) {
	const secretRoot = "/host/SECRET-WORK-ROOT-77"
	env := newTestEnv(t, func(options *envOptions) { options.workRootEnv = strPtr(secretRoot) })

	recorder := env.callTool("feedstock_get_ingest_guide", map[string]any{})
	result, text := rawToolResult(t, recorder)
	if result["isError"] != false {
		t.Fatalf("isError: got %v, want false", result["isError"])
	}
	if len(result) != 2 {
		t.Fatalf("guide result fields: got %v, want content/isError only", result)
	}
	if _, present := result["structuredContent"]; present {
		t.Fatalf("guide result must not include structuredContent")
	}
	if strings.Contains(recorder.Body.String(), "structuredContent") {
		t.Fatalf("guide response body must not include structuredContent")
	}
	if text != agentguide.Text() {
		t.Fatalf("guide content must equal agentguide.Text()")
	}
	if strings.Contains(text, secretRoot) {
		t.Fatalf("guide must not contain the instance work root")
	}
	if got := env.center.allRequests(); len(got) != 0 {
		t.Fatalf("local tools must not call the center, got %d calls", len(got))
	}

	// Own-credential/config/CA boundary: business credential rules are allowed,
	// but the instance's own credentials, config, CA or removed tools are not.
	for _, bad := range []string{
		"secrets/pat.txt", "connector.json", "install.env", "--pat", "--pat-file",
		"--config", "--home", "FEEDSTOCK_PAT", "ca trust", "ca_cert_file", "tls.key",
		"feedstock-connector-download", "feedstock-connector-ingest",
	} {
		if strings.Contains(strings.ToLower(text), strings.ToLower(bad)) {
			t.Fatalf("guide must not contain %q", bad)
		}
	}
	for _, pattern := range []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bPAT\b`),
		regexp.MustCompile(`(?i)\bCA\b`),
		regexp.MustCompile(`(?i)\bsecrets\b`),
	} {
		if loc := pattern.FindStringIndex(text); loc != nil {
			t.Fatalf("guide must not contain own-credential pattern %q", text[loc[0]:loc[1]])
		}
	}

	// Omitted arguments default to {} and return the same guide.
	omitted := env.callTool("feedstock_get_ingest_guide", nil)
	_, omittedText := rawToolResult(t, omitted)
	if omittedText != agentguide.Text() {
		t.Fatalf("omitted arguments must return the same guide")
	}

	// Any argument field is rejected as mcp.invalid_arguments, not a JSON-RPC error.
	bad := env.callTool("feedstock_get_ingest_guide", map[string]any{"work_root": "/x"})
	expectToolError(t, bad, "mcp.invalid_arguments", "invalid arguments: work_root: unknown argument")
	if got := env.center.allRequests(); len(got) != 0 {
		t.Fatalf("invalid local tool arguments must not call the center, got %d calls", len(got))
	}
}

func TestGetIngestWorkRootInvalidArguments(t *testing.T) {
	// Argument validation precedes work root availability.
	container := newContainerEnv(t, nil)
	expectToolError(t,
		container.callTool("feedstock_get_ingest_work_root", map[string]any{"path": "/x"}),
		"mcp.invalid_arguments", "invalid arguments: path: unknown argument")
	assertWorkRootUnavailable(t, container)

	env := newTestEnv(t, func(options *envOptions) { options.workRootEnv = strPtr("/host/root") })
	expectToolError(t,
		env.callTool("feedstock_get_ingest_work_root", map[string]any{"extra": true}),
		"mcp.invalid_arguments", "invalid arguments: extra: unknown argument")
}

func TestLocalToolsRequirePATAndTransportChecks(t *testing.T) {
	env := newTestEnv(t, func(options *envOptions) { options.workRootEnv = strPtr("/host/root") })
	localTools := []string{"feedstock_get_ingest_guide", "feedstock_get_ingest_work_root"}
	for _, name := range localTools {
		payload, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": map[string]any{}},
		})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}

		request := env.newRequest(http.MethodPost, Path, payload)
		request.Header.Del("Authorization")
		expectProblem(t, env.serve(request), http.StatusUnauthorized, "auth.login_required")

		request = env.newRequest(http.MethodPost, Path, payload)
		request.Header.Set("Authorization", "Bearer fspat_wrong_pat_0123456789abcdef")
		expectProblem(t, env.serve(request), http.StatusUnauthorized, "auth.token_invalid")

		request = env.newRequest(http.MethodPost, Path, payload)
		request.RemoteAddr = "192.0.2.10:5555"
		expectProblem(t, env.serve(request), http.StatusForbidden, "access.denied")

		request = env.newRequest(http.MethodPost, Path, payload)
		request.Host = "evil.example:" + itoa(testPort)
		expectProblem(t, env.serve(request), http.StatusForbidden, "access.denied")

		request = env.newRequest(http.MethodPost, Path, payload)
		request.Header.Set("Origin", "https://evil.example")
		expectProblem(t, env.serve(request), http.StatusForbidden, "access.denied")

		// With the connector PAT and allowed loopback Host, the local tool succeeds.
		expectRPC(t, env.serve(env.newRequest(http.MethodPost, Path, payload)), http.StatusOK)
	}
	if got := env.center.allRequests(); len(got) != 0 {
		t.Fatalf("local tools must not call the center, got %d calls", len(got))
	}
}

func TestUnknownToolsRejected(t *testing.T) {
	env := newTestEnv(t)
	for _, name := range []string{
		"feedstock_download_file", "feedstock_download", "feedstock_connector_ingest",
		"feedstock_ingest", "feedstock_get_ingest_guide_v2", "nope",
	} {
		recorder := env.callTool(name, map[string]any{})
		body := expectRPCError(t, recorder, http.StatusOK, rpcInvalidParams)
		message := asMap(t, body["error"], "error")["message"]
		if message != "Unknown tool: "+name {
			t.Fatalf("unknown tool %q: got message %v", name, message)
		}
	}
	if got := env.center.allRequests(); len(got) != 0 {
		t.Fatalf("unknown tools must not call the center, got %d calls", len(got))
	}
}

func TestLocalToolLogsDoNotLeak(t *testing.T) {
	const rootMarker = "/host/SECRET-WORK-ROOT-42"
	env := newTestEnv(t, func(options *envOptions) { options.workRootEnv = strPtr(rootMarker) })
	env.callTool("feedstock_get_ingest_guide", map[string]any{})
	env.callTool("feedstock_get_ingest_work_root", map[string]any{})

	logs := env.logs.String()
	for _, secret := range []string{rootMarker, testPAT, "## 1. 范围", "content_hash", "feedstock-connector-agent"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("MCP logs must not contain %q:\n%s", secret, logs)
		}
	}
	toolLogs := 0
	for _, record := range env.logRecords() {
		if record["msg"] != "mcp tool call" {
			continue
		}
		toolLogs++
		if record["tool"] != "feedstock_get_ingest_guide" && record["tool"] != "feedstock_get_ingest_work_root" {
			t.Fatalf("unexpected tool log: %v", record)
		}
		if _, hasCode := record["code"]; hasCode {
			t.Fatalf("successful local tool log must not carry a code: %v", record)
		}
	}
	if toolLogs != 2 {
		t.Fatalf("expected 2 local tool logs, got %d", toolLogs)
	}

	// Unavailable work root: only the safe code is logged, never /data or a path.
	container := newContainerEnv(t, nil)
	assertWorkRootUnavailable(t, container)
	containerLogs := container.logs.String()
	if strings.Contains(containerLogs, containerDataDir) {
		t.Fatalf("unavailable work root log must not contain %q:\n%s", containerDataDir, containerLogs)
	}
	foundCode := false
	for _, record := range container.logRecords() {
		if record["msg"] == "mcp tool call" && record["code"] == "mcp.work_root_unavailable" {
			foundCode = true
		}
	}
	if !foundCode {
		t.Fatalf("unavailable work root must log the safe error code")
	}
}

package mcp

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func readSpecFile(t *testing.T, rel string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "mcp", rel))
	if err != nil {
		t.Fatalf("read spec %s: %v", rel, err)
	}
	return raw
}

// TestExamplesMatchSchemas 按 spec/mcp/README.md 第 10 节校验示例：
//   - 每个工具请求示例的 arguments 通过嵌入 inputSchema；
//   - 成功结果示例的 structuredContent 通过 outputSchema，且 content[0].text 解析后等于 structuredContent；
//   - 错误示例通过 schemas/tool-error.json，且无 structuredContent。
func TestExamplesMatchSchemas(t *testing.T) {
	p, err := newProcessor(nil, newLogger(io.Discard))
	if err != nil {
		t.Fatalf("newProcessor: %v", err)
	}
	successExamples := map[string]string{
		"feedstock_search_projects": "search_projects.result.json",
		"feedstock_get_project":     "get_project.result.json",
		"feedstock_request_access":  "request_access.result.json",
		"feedstock_download_file":   "download_file.result.json",
	}
	requestExamples := map[string]string{
		"feedstock_search_projects": "search_projects.request.json",
		"feedstock_get_project":     "get_project.request.json",
		"feedstock_request_access":  "request_access.request.json",
		"feedstock_download_file":   "download_file.request.json",
	}
	for tool, file := range requestExamples {
		t.Run("request/"+tool, func(t *testing.T) {
			raw := readSpecFile(t, filepath.Join("examples", file))
			var doc struct {
				Params struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
				} `json:"params"`
			}
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatalf("parse example: %v", err)
			}
			if doc.Params.Name != tool {
				t.Fatalf("example params.name = %q, want %q", doc.Params.Name, tool)
			}
			def := p.tools[tool]
			if def == nil {
				t.Fatalf("tool %q not loaded", tool)
			}
			if issues := validateRaw(def.InputSchema, doc.Params.Arguments); len(issues) > 0 {
				t.Fatalf("example arguments fail inputSchema: %v", issues)
			}
		})
	}
	for tool, file := range successExamples {
		t.Run("result/"+tool, func(t *testing.T) {
			raw := readSpecFile(t, filepath.Join("examples", file))
			var doc struct {
				Result struct {
					Content []struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"content"`
					StructuredContent json.RawMessage `json:"structuredContent"`
					IsError           bool            `json:"isError"`
				} `json:"result"`
			}
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatalf("parse example: %v", err)
			}
			if doc.Result.IsError {
				t.Fatalf("success example has isError=true")
			}
			if len(doc.Result.Content) != 1 || doc.Result.Content[0].Type != "text" {
				t.Fatalf("content must be exactly one text block")
			}
			if len(doc.Result.StructuredContent) == 0 {
				t.Fatalf("missing structuredContent")
			}
			def := p.tools[tool]
			if issues := validateRaw(def.OutputSchema, doc.Result.StructuredContent); len(issues) > 0 {
				t.Fatalf("example structuredContent fails outputSchema: %v", issues)
			}
			var fromText any
			if err := json.Unmarshal([]byte(doc.Result.Content[0].Text), &fromText); err != nil {
				t.Fatalf("content text is not JSON: %v", err)
			}
			var structured any
			if err := json.Unmarshal(doc.Result.StructuredContent, &structured); err != nil {
				t.Fatalf("structuredContent is not JSON: %v", err)
			}
			if !equalJSON(fromText, structured) {
				t.Fatalf("content[0].text does not equal structuredContent")
			}
			// 示例中的 text 必须是紧凑 JSON（无多余空白/换行；键顺序无关）。
			var compact bytes.Buffer
			if err := json.Compact(&compact, []byte(doc.Result.Content[0].Text)); err != nil {
				t.Fatalf("content text cannot be compacted: %v", err)
			}
			if compact.String() != doc.Result.Content[0].Text {
				t.Fatalf("content[0].text is not compact JSON")
			}
		})
	}

	// 错误示例：通过 schemas/tool-error.json，且字段恰为 code/message/request_id、无 structuredContent。
	var errSchema jsonSchema
	if err := json.Unmarshal(readSpecFile(t, "schemas/tool-error.json"), &errSchema); err != nil {
		t.Fatalf("parse tool-error schema: %v", err)
	}
	if err := errSchema.compile(); err != nil {
		t.Fatalf("compile tool-error schema: %v", err)
	}
	for _, file := range []string{"invalid_arguments.result.json", "resource_not_found.result.json"} {
		t.Run("error/"+file, func(t *testing.T) {
			raw := readSpecFile(t, filepath.Join("examples", file))
			var doc struct {
				Result map[string]json.RawMessage `json:"result"`
			}
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatalf("parse example: %v", err)
			}
			if _, has := doc.Result["structuredContent"]; has {
				t.Fatalf("error example must not carry structuredContent")
			}
			if string(doc.Result["isError"]) != "true" {
				t.Fatalf("error example isError = %s", doc.Result["isError"])
			}
			var content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			if err := json.Unmarshal(doc.Result["content"], &content); err != nil || len(content) != 1 || content[0].Type != "text" {
				t.Fatalf("error example content invalid: %v", err)
			}
			if issues := validateRaw(&errSchema, []byte(content[0].Text)); len(issues) > 0 {
				t.Fatalf("error text fails tool-error schema: %v", issues)
			}
			var te map[string]any
			if err := json.Unmarshal([]byte(content[0].Text), &te); err != nil {
				t.Fatalf("error text is not JSON: %v", err)
			}
			if len(te) != 3 {
				t.Fatalf("error fields = %v, want exactly code/message/request_id", te)
			}
		})
	}

	// initialize 示例：请求 params 通过校验，结果与 server.json 的 initialize_result 一致。
	t.Run("initialize example", func(t *testing.T) {
		reqRaw := readSpecFile(t, "examples/initialize.request.json")
		var reqDoc struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(reqRaw, &reqDoc); err != nil {
			t.Fatal(err)
		}
		if reqDoc.Method != "initialize" {
			t.Fatalf("example method = %q", reqDoc.Method)
		}
		env := &rpcEnvelope{ID: reqDoc.ID, HasID: true, Method: "initialize", Params: reqDoc.Params, hasParams: true}
		pv, errMsg := validateInitializeParams(env)
		if errMsg != "" {
			t.Fatalf("initialize example params rejected: %s", errMsg)
		}
		result := p.initializeResultFor(pv)
		got, _ := json.Marshal(result)
		want := readSpecFile(t, "examples/initialize.result.json")
		var wantDoc struct {
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(want, &wantDoc); err != nil {
			t.Fatal(err)
		}
		var gotV, wantV any
		_ = json.Unmarshal(got, &gotV)
		_ = json.Unmarshal(wantDoc.Result, &wantV)
		if !equalJSON(gotV, wantV) {
			t.Fatalf("initialize result mismatch:\n got: %s\nwant: %s", got, wantDoc.Result)
		}
	})
}

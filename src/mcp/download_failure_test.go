package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDownloadInvalidArguments(t *testing.T) {
	f := newDLFixture(t, []byte("x"))
	cases := []struct {
		name    string
		rawArgs string
		want    string
	}{
		{"missing both", `{}`, "invalid arguments: file_id: required; project_id: required"},
		{"missing project", `{"file_id":"` + testFileID + `"}`, "invalid arguments: project_id: required"},
		{"missing file", `{"project_id":"` + testProjID + `"}`, "invalid arguments: file_id: required"},
		{"zero file", `{"file_id":"00000000-0000-0000-0000-000000000000","project_id":"` + testProjID + `"}`, "invalid arguments: file_id: invalid UUID"},
		{"zero project", `{"file_id":"` + testFileID + `","project_id":"00000000-0000-0000-0000-000000000000"}`, "invalid arguments: project_id: invalid UUID"},
		{"both zero", `{"file_id":"00000000-0000-0000-0000-000000000000","project_id":"00000000-0000-0000-0000-000000000000"}`, "invalid arguments: file_id: invalid UUID; project_id: invalid UUID"},
		{"bad file", `{"file_id":"bad","project_id":"` + testProjID + `"}`, "invalid arguments: file_id: invalid UUID"},
		{"wrong type", `{"file_id":5,"project_id":"` + testProjID + `"}`, "invalid arguments: file_id: must be a string"},
		{"unknown filename", `{"file_id":"` + testFileID + `","project_id":"` + testProjID + `","filename":"evil.sh"}`, "invalid arguments: filename: unknown argument"},
		{"unknown path", `{"file_id":"` + testFileID + `","project_id":"` + testProjID + `","path":"/tmp/x"}`, "invalid arguments: path: unknown argument"},
		{"unknown target", `{"file_id":"` + testFileID + `","project_id":"` + testProjID + `","target":"/tmp/x"}`, "invalid arguments: target: unknown argument"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f.e.resetRequests()
			out, raw, _ := f.runRaw(t, tc.rawArgs)
			if !out.IsError || out.ToolError["code"] != CodeInvalidArguments {
				t.Fatalf("got %s", raw)
			}
			if out.ToolError["message"] != tc.want {
				t.Fatalf("message = %q, want %q", out.ToolError["message"], tc.want)
			}
			if len(f.e.centerRequests()) != 0 || len(f.e.connectorRequests()) != 0 {
				t.Fatalf("center/connector called for invalid arguments")
			}
			assertDirEmpty(t, f.e.downloadDir)
		})
	}
}

func TestDownloadLocalFileNotVisible(t *testing.T) {
	f := newDLFixture(t, []byte("x"))
	// 详情成功，但 files 中不包含请求的 file_id。
	f.detailMod = func(doc map[string]any) {
		file := doc["files"].([]any)[0].(map[string]any)
		file["file_id"] = "11111111-1111-4111-8111-111111111111"
	}
	out, raw, stderr := f.run(t)
	if !out.IsError || out.ToolError["code"] != "resource.not_found" {
		t.Fatalf("got %s", raw)
	}
	if out.ToolError["message"] != "The resource does not exist or is not visible to the caller." {
		t.Fatalf("message = %v", out.ToolError["message"])
	}
	if rid, _ := out.ToolError["request_id"].(string); !validRequestID(rid) {
		t.Fatalf("request_id = %q", rid)
	}
	for _, r := range f.e.centerRequests() {
		if r.Path == "/api/v1/files/fetch-ticket" {
			t.Fatalf("ticket requested for invisible file")
		}
	}
	if len(f.e.connectorRequests()) != 0 {
		t.Fatalf("connector called for invisible file")
	}
	assertDirEmpty(t, f.e.downloadDir)
	assertNoSecrets(t, raw, stderr, f.e.pat, testTicket)
}

func TestDownloadDetailAndTicketErrors(t *testing.T) {
	content := []byte("payload")
	t.Run("detail problem passthrough", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.e.onCenter("/api/v1/projects/detail", func(w http.ResponseWriter, r *http.Request) {
			writeProblemResponse(w, r, http.StatusNotFound, "resource.not_found", "The resource does not exist or is not visible to the caller.", "req-detail-404")
		})
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != "resource.not_found" || out.ToolError["request_id"] != "req-detail-404" {
			t.Fatalf("got %s", raw)
		}
		if len(f.e.centerRequests()) != 1 || len(f.e.connectorRequests()) != 0 {
			t.Fatalf("requests after detail failure: center=%d connector=%d", len(f.e.centerRequests()), len(f.e.connectorRequests()))
		}
		assertDirEmpty(t, f.e.downloadDir)
	})

	t.Run("ticket problem passthrough", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.e.onCenter("/api/v1/files/fetch-ticket", func(w http.ResponseWriter, r *http.Request) {
			writeProblemResponse(w, r, http.StatusConflict, "connector.offline", "The connector is offline and cannot complete this operation.", "req-ticket-409")
		})
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != "connector.offline" || out.ToolError["request_id"] != "req-ticket-409" {
			t.Fatalf("got %s", raw)
		}
		if out.ToolError["message"] != "The connector is offline and cannot complete this operation." {
			t.Fatalf("message = %v", out.ToolError["message"])
		}
		if len(f.e.connectorRequests()) != 0 {
			t.Fatalf("connector called after ticket failure")
		}
		assertDirEmpty(t, f.e.downloadDir)
	})

	t.Run("detail invalid body", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.e.onCenter("/api/v1/projects/detail", func(w http.ResponseWriter, r *http.Request) {
			writeProblemRaw(w, 200, "application/json", []byte(`{`))
		})
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeCenterInvalidResponse {
			t.Fatalf("got %s", raw)
		}
		assertDirEmpty(t, f.e.downloadDir)
	})

	t.Run("ticket unreachable", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.e.onCenter("/api/v1/files/fetch-ticket", func(w http.ResponseWriter, r *http.Request) {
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
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeCenterUnreachable {
			t.Fatalf("got %s", raw)
		}
		assertDirEmpty(t, f.e.downloadDir)
	})

	t.Run("detail unreachable", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.e.centerURL = "https://127.0.0.1:1"
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeCenterUnreachable {
			t.Fatalf("got %s", raw)
		}
		assertDirEmpty(t, f.e.downloadDir)
	})

	t.Run("center TLS not trusted", func(t *testing.T) {
		f := newDLFixture(t, content)
		untrusted := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSONResponse(w, r, 200, minimalSearchPage())
		}))
		defer untrusted.Close()
		f.e.centerURL = untrusted.URL
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeCenterUnreachable {
			t.Fatalf("untrusted TLS center must map to center_unreachable: %s", raw)
		}
	})
}

func TestDownloadInvalidTicketResponses(t *testing.T) {
	content := []byte("ticket-payload")
	cases := []struct {
		name string
		mut  func(m map[string]any)
	}{
		{"schema version", func(m map[string]any) { m["schema_version"] = "2" }},
		{"missing schema version", func(m map[string]any) { delete(m, "schema_version") }},
		{"short ticket", func(m map[string]any) { m["ticket"] = "short" }},
		{"ticket wrong type", func(m map[string]any) { m["ticket"] = 123 }},
		{"ticket with space", func(m map[string]any) { m["ticket"] = strings.Repeat("a", 30) + " b c" }},
		{"ticket with newline", func(m map[string]any) { m["ticket"] = strings.Repeat("a", 40) + "\n" }},
		{"file id mismatch", func(m map[string]any) { m["file_id"] = "11111111-1111-4111-8111-111111111111" }},
		{"file id invalid", func(m map[string]any) { m["file_id"] = "bad" }},
		{"file hash uppercase", func(m map[string]any) { m["file_hash"] = strings.ToUpper(m["file_hash"].(string)) }},
		{"file hash invalid", func(m map[string]any) { m["file_hash"] = "abc" }},
		{"connector url http", func(m map[string]any) {
			m["connector_url"] = strings.Replace(m["connector_url"].(string), "https://", "http://", 1)
		}},
		{"connector url userinfo", func(m map[string]any) {
			m["connector_url"] = strings.Replace(m["connector_url"].(string), "https://", "https://user:pass@", 1)
		}},
		{"connector url fragment", func(m map[string]any) {
			m["connector_url"] = m["connector_url"].(string) + "#frag"
		}},
		{"connector url existing file_id", func(m map[string]any) {
			m["connector_url"] = m["connector_url"].(string) + "?file_id=" + testFileID
		}},
		{"connector url not url", func(m map[string]any) { m["connector_url"] = "not-a-url" }},
		{"connector url too long", func(m map[string]any) {
			m["connector_url"] = m["connector_url"].(string) + "?x=" + strings.Repeat("a", 2100)
		}},
		{"expires at invalid", func(m map[string]any) { m["expires_at"] = "tomorrow" }},
		{"expires at missing", func(m map[string]any) { delete(m, "expires_at") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newDLFixture(t, content)
			f.e.onCenter("/api/v1/files/fetch-ticket", func(w http.ResponseWriter, r *http.Request) {
				doc := f.ticketDoc()
				tc.mut(doc)
				writeJSONResponse(w, r, http.StatusOK, doc)
			})
			out, raw, stderr := f.run(t)
			if !out.IsError || out.ToolError["code"] != CodeCenterInvalidResponse {
				t.Fatalf("got %s", raw)
			}
			if len(f.e.connectorRequests()) != 0 {
				t.Fatalf("connector called for invalid ticket")
			}
			assertDirEmpty(t, f.e.downloadDir)
			assertNoSecrets(t, raw, stderr, f.e.pat, testTicket, string(content))
		})
	}
}

func TestDownloadConnectorErrors(t *testing.T) {
	content := []byte("connector-error-payload")
	hash := sha256Hex(content)

	t.Run("problem passthrough", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.e.onConnector(func(w http.ResponseWriter, r *http.Request) {
			writeProblemResponse(w, r, http.StatusConflict, "ticket.used", "The ticket has already been redeemed.", "req-conn-409")
		})
		out, raw, stderr := f.run(t)
		if !out.IsError || out.ToolError["code"] != "ticket.used" || out.ToolError["request_id"] != "req-conn-409" {
			t.Fatalf("got %s", raw)
		}
		if out.ToolError["message"] != "The ticket has already been redeemed." {
			t.Fatalf("message = %v", out.ToolError["message"])
		}
		if len(f.e.connectorRequests()) != 1 {
			t.Fatalf("connector requests = %d", len(f.e.connectorRequests()))
		}
		assertDirEmpty(t, f.e.downloadDir)
		assertNoSecrets(t, raw, stderr, f.e.pat, testTicket, string(content))
	})

	t.Run("problem without detail uses title", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.e.onConnector(func(w http.ResponseWriter, r *http.Request) {
			writeProblemResponse(w, r, http.StatusUnauthorized, "ticket.expired", "", "")
		})
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != "ticket.expired" || out.ToolError["message"] != "Ticket has expired" {
			t.Fatalf("got %s", raw)
		}
	})

	t.Run("non-problem 500 is invalid response", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.e.onConnector(func(w http.ResponseWriter, r *http.Request) {
			writeProblemRaw(w, 500, "text/plain", []byte("connector-stack-trace-marker"))
		})
		out, raw, stderr := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeConnectorInvalidResponse {
			t.Fatalf("got %s", raw)
		}
		if strings.Contains(raw, "connector-stack-trace-marker") || strings.Contains(stderr, "connector-stack-trace-marker") {
			t.Fatalf("raw connector body leaked")
		}
		assertDirEmpty(t, f.e.downloadDir)
	})

	t.Run("malformed problem is invalid response", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.e.onConnector(func(w http.ResponseWriter, r *http.Request) {
			writeProblemRaw(w, 500, "application/problem+json", []byte(`{"code":"ticket.used"}`))
		})
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeConnectorInvalidResponse {
			t.Fatalf("got %s", raw)
		}
	})

	t.Run("redirect not followed", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.e.onConnector(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "https://example.invalid/elsewhere")
			w.WriteHeader(http.StatusFound)
		})
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeConnectorInvalidResponse {
			t.Fatalf("got %s", raw)
		}
		if len(f.e.connectorRequests()) != 1 {
			t.Fatalf("redirect was followed: %d connector requests", len(f.e.connectorRequests()))
		}
		assertDirEmpty(t, f.e.downloadDir)
	})

	t.Run("wrong media type", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.e.onConnector(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("X-Feedstock-Content-Hash", hash)
			w.WriteHeader(200)
			_, _ = w.Write(content)
		})
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeConnectorInvalidResponse {
			t.Fatalf("got %s", raw)
		}
		assertDirEmpty(t, f.e.downloadDir)
	})

	t.Run("unsupported content encoding", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.e.onConnector(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("X-Feedstock-Content-Hash", hash)
			w.WriteHeader(200)
			_, _ = w.Write(content)
		})
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeConnectorInvalidResponse {
			t.Fatalf("got %s", raw)
		}
		assertDirEmpty(t, f.e.downloadDir)
	})

	t.Run("unexpected 2xx status", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.connectorStatus = http.StatusCreated
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeConnectorInvalidResponse {
			t.Fatalf("got %s", raw)
		}
		assertDirEmpty(t, f.e.downloadDir)
	})

	t.Run("connector unreachable", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.connectorURL = "https://127.0.0.1:1/v1/files/content"
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeConnectorUnreachable {
			t.Fatalf("got %s", raw)
		}
		assertDirEmpty(t, f.e.downloadDir)
	})

	t.Run("connector TLS not trusted", func(t *testing.T) {
		f := newDLFixture(t, content)
		untrusted := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.WriteHeader(200)
			_, _ = w.Write(content)
		}))
		defer untrusted.Close()
		if untrusted.TLS == nil {
			t.Fatalf("expected TLS server")
		}
		f.connectorURL = untrusted.URL + "/v1/files/content"
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeConnectorUnreachable {
			t.Fatalf("untrusted connector TLS must map to connector_unreachable: %s", raw)
		}
		assertDirEmpty(t, f.e.downloadDir)
	})
}

func TestDownloadHashMismatch(t *testing.T) {
	content := []byte("hash-payload")
	wrongHash := sha256Hex([]byte("other content"))
	contentHash := sha256Hex(content)

	t.Run("actual hash mismatch with header omitted", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.headerHash = "-"
		f.ticketHash = wrongHash
		out, raw, stderr := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeDownloadHashMismatch {
			t.Fatalf("got %s", raw)
		}
		assertDirEmpty(t, f.e.downloadDir)
		assertNoTempLeftovers(t, f.e.downloadDir)
		assertNoSecrets(t, raw, stderr, f.e.pat, testTicket, string(content))
	})

	t.Run("header hash mismatch", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.headerHash = wrongHash
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeDownloadHashMismatch {
			t.Fatalf("got %s", raw)
		}
		assertDirEmpty(t, f.e.downloadDir)
	})

	t.Run("header hash invalid format", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.headerHash = "not-a-hash"
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeDownloadHashMismatch {
			t.Fatalf("got %s", raw)
		}
		assertDirEmpty(t, f.e.downloadDir)
	})

	t.Run("empty response with non-empty expected hash", func(t *testing.T) {
		f := newDLFixture(t, []byte{})
		f.headerHash = "-"
		f.ticketHash = contentHash // non-empty expected hash
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeDownloadHashMismatch {
			t.Fatalf("got %s", raw)
		}
		assertDirEmpty(t, f.e.downloadDir)
	})

	t.Run("existing target preserved on mismatch", func(t *testing.T) {
		f := newDLFixture(t, content)
		target := filepath.Join(f.e.downloadDir, "annual-summary.pdf")
		if err := os.WriteFile(target, []byte("keep-me"), 0o600); err != nil {
			t.Fatal(err)
		}
		f.headerHash = "-"
		f.ticketHash = wrongHash
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeDownloadHashMismatch {
			t.Fatalf("got %s", raw)
		}
		if got := readFileString(t, target); got != "keep-me" {
			t.Fatalf("existing target was modified: %q", got)
		}
		if names := listDir(t, f.e.downloadDir); !reflect.DeepEqual(names, []string{"annual-summary.pdf"}) {
			t.Fatalf("dir entries = %v", names)
		}
	})

	t.Run("uppercase header hash equal is accepted", func(t *testing.T) {
		f := newDLFixture(t, content)
		f.headerHash = strings.ToUpper(contentHash)
		out, raw, _ := f.run(t)
		if out.IsError {
			t.Fatalf("uppercase equal header hash must be accepted: %s", raw)
		}
	})
}

func TestDownloadSizeAndIncomplete(t *testing.T) {
	t.Run("content length exceeds max before temp", func(t *testing.T) {
		f := newDLFixture(t, []byte("01234567890123456789")) // 20 bytes
		f.e.extraArgs = []string{"--max-download-bytes", "10"}
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeDownloadTooLarge {
			t.Fatalf("got %s", raw)
		}
		assertDirEmpty(t, f.e.downloadDir)
	})

	t.Run("chunked stream exceeds max", func(t *testing.T) {
		content := []byte("01234567890123456789")
		f := newDLFixture(t, content)
		f.e.extraArgs = []string{"--max-download-bytes", "10"}
		f.e.onConnector(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", `attachment; filename="big.bin"`)
			w.Header().Set("X-Feedstock-Content-Hash", f.contentHash)
			w.Header().Set("X-Request-Id", requestIDFor(r))
			w.WriteHeader(200)
			fl, _ := w.(http.Flusher)
			if fl != nil {
				fl.Flush()
			}
			_, _ = w.Write(content)
			if fl != nil {
				fl.Flush()
			}
		})
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeDownloadTooLarge {
			t.Fatalf("got %s", raw)
		}
		assertDirEmpty(t, f.e.downloadDir)
		assertNoTempLeftovers(t, f.e.downloadDir)
	})

	t.Run("chunked within max succeeds", func(t *testing.T) {
		content := []byte("chunked-ok")
		f := newDLFixture(t, content)
		f.e.onConnector(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", `attachment; filename="chunked.txt"`)
			w.Header().Set("X-Feedstock-Content-Hash", f.contentHash)
			w.Header().Set("X-Request-Id", requestIDFor(r))
			w.WriteHeader(200)
			fl, _ := w.(http.Flusher)
			if fl != nil {
				fl.Flush()
			}
			_, _ = w.Write(content)
			if fl != nil {
				fl.Flush()
			}
		})
		out, raw, _ := f.run(t)
		if out.IsError {
			t.Fatalf("chunked download failed: %s", raw)
		}
		if out.Structured["bytes"] != float64(len(content)) || out.Structured["filename"] != "chunked.txt" {
			t.Fatalf("output = %v", out.Structured)
		}
		if got := readFileString(t, filepath.Join(f.e.downloadDir, "chunked.txt")); got != string(content) {
			t.Fatalf("content mismatch")
		}
	})

	t.Run("truncated body", func(t *testing.T) {
		content := []byte("0123456789")
		f := newDLFixture(t, content)
		f.e.onConnector(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", `attachment; filename="trunc.bin"`)
			w.Header().Set("X-Feedstock-Content-Hash", f.contentHash)
			w.Header().Set("Content-Length", "10")
			w.Header().Set("X-Request-Id", requestIDFor(r))
			w.WriteHeader(200)
			_, _ = w.Write(content[:4])
		})
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeDownloadIncomplete {
			t.Fatalf("got %s", raw)
		}
		assertDirEmpty(t, f.e.downloadDir)
		assertNoTempLeftovers(t, f.e.downloadDir)
	})
}

func TestDownloadTargetConflicts(t *testing.T) {
	content := []byte("conflict-payload")
	t.Run("existing directory target", func(t *testing.T) {
		f := newDLFixture(t, content)
		target := filepath.Join(f.e.downloadDir, "annual-summary.pdf")
		if err := os.Mkdir(target, 0o700); err != nil {
			t.Fatal(err)
		}
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeDownloadWriteFailed {
			t.Fatalf("got %s", raw)
		}
		info, err := os.Lstat(target)
		if err != nil || !info.IsDir() {
			t.Fatalf("existing directory target was modified: %v", err)
		}
		if names := listDir(t, f.e.downloadDir); !reflect.DeepEqual(names, []string{"annual-summary.pdf"}) {
			t.Fatalf("dir entries = %v", names)
		}
	})

	t.Run("existing symlink target", func(t *testing.T) {
		f := newDLFixture(t, content)
		outside := filepath.Join(t.TempDir(), "outside.txt")
		if err := os.WriteFile(outside, []byte("do-not-touch"), 0o600); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(f.e.downloadDir, "annual-summary.pdf")
		if err := os.Symlink(outside, target); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		out, raw, _ := f.run(t)
		if !out.IsError || out.ToolError["code"] != CodeDownloadWriteFailed {
			t.Fatalf("got %s", raw)
		}
		if got := readFileString(t, outside); got != "do-not-touch" {
			t.Fatalf("outside file modified through symlink: %q", got)
		}
		info, err := os.Lstat(target)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("symlink target was replaced")
		}
		if names := listDir(t, f.e.downloadDir); !reflect.DeepEqual(names, []string{"annual-summary.pdf"}) {
			t.Fatalf("dir entries = %v", names)
		}
	})
}

func TestDownloadTraversalAndSecrets(t *testing.T) {
	content := []byte("secret-content-marker")
	headers := []string{
		`attachment; filename="../../escape.txt"`,
		`attachment; filename*=UTF-8''..%2F..%2Fescape.txt`,
		`attachment; filename*=UTF-8''..%5C..%5Cescape.txt`,
		`attachment; filename=".feedstock-tmp-abc"`,
	}
	for _, header := range headers {
		t.Run(header, func(t *testing.T) {
			f := newDLFixture(t, content)
			f.fileNameHeader = header
			out, raw, stderr := f.run(t)
			if !out.IsError || out.ToolError["code"] != CodeDownloadPathInvalid {
				t.Fatalf("got %s", raw)
			}
			assertDirEmpty(t, f.e.downloadDir)
			if _, err := os.Stat(filepath.Join(filepath.Dir(f.e.downloadDir), "escape.txt")); !os.IsNotExist(err) {
				t.Fatalf("traversal file was created outside download dir")
			}
			// 最小披露：错误文本与日志不含 PAT、ticket、原文、文件名、路径。
			assertNoSecrets(t, raw, stderr, f.e.pat, testTicket, string(content), "escape.txt", ".feedstock-tmp", f.e.downloadDir)
			if strings.Contains(stderr, "filename") && strings.Contains(stderr, "escape") {
				t.Fatalf("content disposition leaked to stderr")
			}
		})
	}
}

func TestDownloadStderrHasNoSecretsOnSuccessAndFailure(t *testing.T) {
	// 成功与失败两种路径的日志均不得包含 PAT、ticket、原文、文件名/路径、URL。
	content := []byte("log-secret-content")
	f := newDLFixture(t, content)
	out, _, stderr := f.run(t)
	if out.IsError {
		t.Fatalf("unexpected error: %v", out.ToolError)
	}
	for _, s := range []string{f.e.pat, testTicket, string(content), "annual-summary.pdf", "reports/2026", f.e.centerURL, f.e.connectorURL} {
		if strings.Contains(stderr, s) {
			t.Fatalf("stderr leaked %q: %s", s, stderr)
		}
	}
	// 日志仅含允许字段（时间、级别、事件、transport、tool、request_id、code、duration 等）。
	var logLine map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stderr)), &logLine); err != nil {
		// 可能有多行日志；逐行检查 JSON 合法性。
		for _, line := range strings.Split(strings.TrimSpace(stderr), "\n") {
			if line == "" {
				continue
			}
			var m map[string]any
			if uerr := json.Unmarshal([]byte(line), &m); uerr != nil {
				t.Fatalf("stderr log line is not JSON: %q", line)
			}
			for key := range m {
				switch key {
				case "time", "level", "msg", "transport", "tool", "request_id", "code", "duration_ms", "bytes", "file_id", "project_id", "connector_id", "status":
				default:
					t.Fatalf("unexpected log field %q in %q", key, line)
				}
			}
		}
	}
}

package mcp

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDownloadSuccess(t *testing.T) {
	content := []byte("TOP-SECRET-FILE-CONTENT-MARKER annual report\n")
	f := newDLFixture(t, content)
	// 输入 UUID 使用大写，验证发送前归一为小写且结果使用规范小写 ID。
	out, raw, stderr := f.runArgs(t, map[string]any{
		"file_id":    strings.ToUpper(testFileID),
		"project_id": strings.ToUpper(testProjID),
	})
	if out.IsError {
		t.Fatalf("unexpected tool error: %v (%s)", out.ToolError, raw)
	}
	rid, _ := out.Structured["request_id"].(string)
	if !validRequestID(rid) || len(rid) != 36 || rid[14] != '4' {
		t.Fatalf("request_id = %q", rid)
	}
	saved := filepath.Join(f.e.downloadDir, "annual-summary.pdf")
	want := map[string]any{
		"schema_version":   "1",
		"request_id":       rid,
		"file_id":          testFileID,
		"project_id":       testProjID,
		"project_name":     "2026 年度经营分析",
		"connector_id":     testConnID,
		"owner":            map[string]any{"user_id": testOwner, "display_name": "数据所有者"},
		"path":             "reports/2026/annual-summary.pdf",
		"content_hash":     f.contentHash,
		"bytes":            float64(len(content)),
		"filename":         "annual-summary.pdf",
		"saved_path":       saved,
		"classification":   "L2",
		"discoverability":  "public",
		"access_status":    "granted",
		"updated_at":       "2026-12-18T08:25:00Z",
		"connector_online": true,
	}
	if !reflect.DeepEqual(out.Structured, want) {
		t.Fatalf("download output mismatch:\n got: %s\nwant: %s", mustJSON(t, out.Structured), mustJSON(t, want))
	}
	// 文件内容、权限、目录约束。
	if got := readFileString(t, saved); got != string(content) {
		t.Fatalf("saved content mismatch")
	}
	info, err := os.Stat(saved)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("saved file stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("saved file mode = %o, want 0600", info.Mode().Perm())
	}
	dirInfo, _ := os.Stat(f.e.downloadDir)
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("download dir mode = %o", dirInfo.Mode().Perm())
	}
	if names := listDir(t, f.e.downloadDir); !reflect.DeepEqual(names, []string{"annual-summary.pdf"}) {
		t.Fatalf("download dir entries = %v", names)
	}

	// 中心调用：详情 → 取票，均带 PAT、X-Request-Id 与正确查询参数。
	reqs := f.e.centerRequests()
	if len(reqs) != 2 {
		t.Fatalf("center requests = %d, want 2", len(reqs))
	}
	detailReq, ticketReq := reqs[0], reqs[1]
	if detailReq.Path != "/api/v1/projects/detail" || detailReq.Query.Get("project_id") != testProjID {
		t.Fatalf("detail request = %s %v", detailReq.Path, detailReq.Query)
	}
	if ticketReq.Path != "/api/v1/files/fetch-ticket" || ticketReq.Query.Get("file_id") != testFileID {
		t.Fatalf("ticket request = %s %v", ticketReq.Path, ticketReq.Query)
	}
	for i, r := range reqs {
		if r.Method != http.MethodPost {
			t.Errorf("request %d method = %s", i, r.Method)
		}
		if r.Header.Get("Authorization") != "Bearer "+f.e.pat {
			t.Errorf("request %d Authorization wrong", i)
		}
		if r.Header.Get("X-Request-Id") != rid {
			t.Errorf("request %d X-Request-Id = %q, result = %q", i, r.Header.Get("X-Request-Id"), rid)
		}
		if len(r.Body) != 0 {
			t.Errorf("request %d sent an unexpected body", i)
		}
	}
	if got := detailReq.Query.Get("project_id"); got != strings.ToLower(testProjID) {
		t.Fatalf("project_id not lowercased: %q", got)
	}

	// 连接器调用：只带 ticket、不带 PAT；file_id 恰一次。
	creqs := f.e.connectorRequests()
	if len(creqs) != 1 {
		t.Fatalf("connector requests = %d, want 1", len(creqs))
	}
	cr := creqs[0]
	if cr.Method != http.MethodPost || cr.Path != "/v1/files/content" {
		t.Fatalf("connector request = %s %s", cr.Method, cr.Path)
	}
	if cr.Header.Get("Authorization") != "Bearer "+testTicket {
		t.Fatalf("connector Authorization is not the ticket")
	}
	if strings.Contains(cr.Header.Get("Authorization"), f.e.pat) {
		t.Fatalf("PAT sent to connector")
	}
	if cr.Header.Get("Accept") != "application/octet-stream" {
		t.Fatalf("connector Accept = %q", cr.Header.Get("Accept"))
	}
	if cr.Header.Get("Accept-Encoding") != "identity" {
		t.Fatalf("connector Accept-Encoding = %q", cr.Header.Get("Accept-Encoding"))
	}
	if cr.Header.Get("X-Request-Id") != rid {
		t.Fatalf("connector X-Request-Id = %q, result = %q", cr.Header.Get("X-Request-Id"), rid)
	}
	if cr.Header.Get("Cookie") != "" {
		t.Fatalf("connector request carried Cookie")
	}
	if ids := cr.Query["file_id"]; len(ids) != 1 || ids[0] != testFileID {
		t.Fatalf("connector file_id query = %v", cr.Query["file_id"])
	}
	if strings.Contains(cr.Query.Get("file_id"), testTicket) {
		t.Fatalf("ticket leaked into URL")
	}

	// 最小披露：PAT、ticket、原文标记、中心/连接器 URL 不出现在 stdout/stderr；
	// 文件名/路径仅允许出现在结果中，不得进入日志。
	assertNoSecrets(t, raw, stderr, f.e.pat, testTicket, "TOP-SECRET-FILE-CONTENT-MARKER", f.e.centerURL, f.e.connectorURL)
	for _, forbidden := range []string{"annual-summary.pdf", "reports/2026"} {
		if strings.Contains(stderr, forbidden) {
			t.Fatalf("path/filename %q leaked to stderr", forbidden)
		}
	}
}

func TestDownloadFilenameVariants(t *testing.T) {
	cases := []struct {
		name      string
		header    string
		path      string
		wantName  string
		wantInDir string
	}{
		{
			name:     "chinese filename star",
			header:   `attachment; filename*=UTF-8''%E5%B9%B4%E5%BA%A6%E7%BB%8F%E8%90%A5%E5%88%86%E6%9E%90.pdf`,
			path:     "reports/2026/annual-summary.pdf",
			wantName: "年度经营分析.pdf",
		},
		{
			name:     "plain filename",
			header:   `attachment; filename="plain.txt"`,
			path:     "reports/2026/annual-summary.pdf",
			wantName: "plain.txt",
		},
		{
			name:     "no content disposition falls back to path",
			header:   "-",
			path:     "reports/2026/from-path.pdf",
			wantName: "from-path.pdf",
		},
		{
			name:     "path with dotdot segments stays inside dir",
			header:   "-",
			path:     "../../evil/../report.pdf",
			wantName: "report.pdf",
		},
		{
			name:     "reserved cd name falls back to path",
			header:   `attachment; filename="CON"`,
			path:     "dir/fallback.txt",
			wantName: "fallback.txt",
		},
		{
			name:     "reserved everywhere falls back to file id",
			header:   `attachment; filename="NUL.txt"`,
			path:     "dir/",
			wantName: "file-" + testFileID,
		},
		{
			name:     "backslash segments take last segment",
			header:   `attachment; filename*=UTF-8''a%5Cb%5Cfinal.txt`,
			path:     "x/y.pdf",
			wantName: "final.txt",
		},
		{
			name:     "dots-only falls back to path",
			header:   `attachment; filename="..."`,
			path:     "dir/path.pdf",
			wantName: "path.pdf",
		},
		{
			name:     "long chinese name truncated to 200 bytes",
			header:   `attachment; filename*=UTF-8''` + strings.Repeat("%E5%B9%B4", 100) + `.txt`,
			path:     "x/y.pdf",
			wantName: strings.Repeat("年", 66), // 66*3 = 198 字节；下一个字符会超 200 字节
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			content := []byte("content-" + tc.name)
			f := newDLFixture(t, content)
			f.fileNameHeader = tc.header
			f.path = tc.path
			out, raw, stderr := f.run(t)
			if out.IsError {
				t.Fatalf("unexpected error: %v (%s)", out.ToolError, raw)
			}
			saved := filepath.Join(f.e.downloadDir, tc.wantName)
			if out.Structured["filename"] != tc.wantName {
				t.Fatalf("filename = %v, want %q", out.Structured["filename"], tc.wantName)
			}
			if out.Structured["saved_path"] != saved {
				t.Fatalf("saved_path = %v, want %q", out.Structured["saved_path"], saved)
			}
			if out.Structured["path"] != tc.path {
				t.Fatalf("center path not preserved: %v", out.Structured["path"])
			}
			if got := readFileString(t, saved); got != string(content) {
				t.Fatalf("saved content mismatch")
			}
			// 下载目录内只有目标文件；不得在目录外创建文件。
			if names := listDir(t, f.e.downloadDir); !reflect.DeepEqual(names, []string{tc.wantName}) {
				t.Fatalf("dir entries = %v, want [%s]", names, tc.wantName)
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(f.e.downloadDir), "evil")); !os.IsNotExist(err) {
				t.Fatalf("file escaped download dir")
			}
			assertNoSecrets(t, raw, stderr, f.e.pat, testTicket, "content-"+tc.name)
			if strings.Contains(stderr, tc.wantName) || strings.Contains(stderr, tc.path) {
				t.Fatalf("filename/path leaked to stderr: %s", stderr)
			}
		})
	}
}

func TestDownloadOverwritesExistingRegularFile(t *testing.T) {
	newContent := []byte("new-content-marker")
	f := newDLFixture(t, newContent)
	target := filepath.Join(f.e.downloadDir, "annual-summary.pdf")
	if err := os.WriteFile(target, []byte("old-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, raw, _ := f.run(t)
	if out.IsError {
		t.Fatalf("unexpected error: %v (%s)", out.ToolError, raw)
	}
	if got := readFileString(t, target); got != string(newContent) {
		t.Fatalf("target not replaced: %q", got)
	}
	info, _ := os.Stat(target)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("replaced file mode = %o, want 0600", info.Mode().Perm())
	}
	if names := listDir(t, f.e.downloadDir); !reflect.DeepEqual(names, []string{"annual-summary.pdf"}) {
		t.Fatalf("dir entries = %v", names)
	}
	assertNoTempLeftovers(t, f.e.downloadDir)
}

func TestDownloadEmptyFile(t *testing.T) {
	f := newDLFixture(t, []byte{})
	out, raw, _ := f.run(t)
	if out.IsError {
		t.Fatalf("empty file with empty SHA-256 must succeed: %v (%s)", out.ToolError, raw)
	}
	if out.Structured["bytes"] != float64(0) || out.Structured["content_hash"] != emptySHA256 {
		t.Fatalf("output = %v", out.Structured)
	}
	saved := filepath.Join(f.e.downloadDir, "annual-summary.pdf")
	info, err := os.Stat(saved)
	if err != nil || info.Size() != 0 || info.Mode().Perm() != 0o600 {
		t.Fatalf("empty file stat: %v mode=%o", err, info.Mode().Perm())
	}
}

func TestDownloadMaxBytesBoundarySuccess(t *testing.T) {
	content := []byte("0123456789")
	f := newDLFixture(t, content)
	f.e.extraArgs = []string{"--max-download-bytes", "10"}
	out, raw, _ := f.run(t)
	if out.IsError {
		t.Fatalf("exact max size must succeed: %v (%s)", out.ToolError, raw)
	}
	if out.Structured["bytes"] != float64(10) {
		t.Fatalf("bytes = %v", out.Structured["bytes"])
	}
}

func TestDownloadConnectorURLQueryAndRequestIDPropagation(t *testing.T) {
	content := []byte("query-connector-content")
	f := newDLFixture(t, content)
	f.connectorURL = f.e.connectorURL + "/v1/files/content?region=cn&x=1"
	f.e.onConnector(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("region") != "cn" || r.URL.Query().Get("x") != "1" {
			t.Errorf("existing query parameters lost: %v", r.URL.RawQuery)
		}
		if ids := r.URL.Query()["file_id"]; len(ids) != 1 || ids[0] != testFileID {
			t.Errorf("file_id query = %v", ids)
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="conn.zip"`)
		w.Header().Set("X-Feedstock-Content-Hash", f.contentHash)
		w.Header().Set("X-Request-Id", "req-connector-777")
		w.WriteHeader(200)
		_, _ = w.Write(content)
	})
	out, raw, stderr := f.run(t)
	if out.IsError {
		t.Fatalf("unexpected error: %v (%s)", out.ToolError, raw)
	}
	if out.Structured["request_id"] != "req-connector-777" {
		t.Fatalf("request_id = %v, want connector-provided req-connector-777", out.Structured["request_id"])
	}
	// 出站请求使用生成的 ID，而不是响应回传 ID。
	creqs := f.e.connectorRequests()
	if len(creqs) != 1 {
		t.Fatalf("connector requests = %d", len(creqs))
	}
	outgoing := creqs[0].Header.Get("X-Request-Id")
	if outgoing == "req-connector-777" || !validRequestID(outgoing) {
		t.Fatalf("connector outgoing X-Request-Id = %q", outgoing)
	}
	// 结果里的 request_id 来自响应头；保存文件与溯源字段仍完整。
	if out.Structured["saved_path"] != filepath.Join(f.e.downloadDir, "conn.zip") {
		t.Fatalf("saved_path = %v", out.Structured["saved_path"])
	}
	assertNoSecrets(t, raw, stderr, f.e.pat, testTicket, "query-connector-content")
	if strings.Contains(stderr, "conn.zip") || strings.Contains(stderr, "region=cn") {
		t.Fatalf("filename or connector URL leaked to stderr: %s", stderr)
	}

	// ticket 响应自带 X-Request-Id 时，后续连接器请求沿用该 ID。
	f2 := newDLFixture(t, content)
	f2.e.onCenter("/api/v1/files/fetch-ticket", func(w http.ResponseWriter, r *http.Request) {
		body, _ := json.Marshal(f2.ticketDoc())
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "req-ticket-1")
		w.WriteHeader(200)
		_, _ = w.Write(body)
	})
	out2, raw2, _ := f2.run(t)
	if out2.IsError {
		t.Fatalf("unexpected error: %s", raw2)
	}
	if out2.Structured["request_id"] != "req-ticket-1" {
		t.Fatalf("request_id = %v, want req-ticket-1", out2.Structured["request_id"])
	}
	if got := f2.e.connectorRequests()[0].Header.Get("X-Request-Id"); got != "req-ticket-1" {
		t.Fatalf("connector X-Request-Id = %q, want propagated req-ticket-1", got)
	}
}

func TestCreateTempDownload(t *testing.T) {
	dir := downloadDir(t)
	path, f, te := createTempDownload(dir, "req-test")
	if te != nil {
		t.Fatalf("createTempDownload: %v", te)
	}
	defer func() {
		_ = f.Close()
		_ = os.Remove(path)
	}()
	base := filepath.Base(path)
	if !strings.HasPrefix(base, ".feedstock-tmp-") || len(base) != len(".feedstock-tmp-")+32 {
		t.Fatalf("temp name = %q", base)
	}
	if filepath.Dir(path) != dir {
		t.Fatalf("temp not in download dir: %q", path)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("temp file mode/info: %v %o", err, info.Mode().Perm())
	}
	// 每次生成独立名字。
	path2, f2, te2 := createTempDownload(dir, "req-test")
	if te2 != nil {
		t.Fatalf("second createTempDownload: %v", te2)
	}
	_ = f2.Close()
	_ = os.Remove(path2)
	if path2 == path {
		t.Fatalf("temp names collided")
	}
}

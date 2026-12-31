package agentcli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newValidRequestFixture(t *testing.T) (map[string]any, string) {
	t.Helper()
	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")
	srcA, hashA := writeSource(t, srcDir, "a.md", "content a")
	srcB, hashB := writeSource(t, srcDir, "b.md", "content b")
	req := validRequestMap(srcA, hashA, srcB, hashB)
	return req, dir
}

func TestValidateSuccessAndAdvisoryNotes(t *testing.T) {
	isolateEnv(t)
	req, dir := newValidRequestFixture(t)
	res := runAgent(t, "", "validate", "--request", writeRequestFile(t, dir, req))
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("valid validate: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	for _, want := range []string{"[OK]", "2 个文件", "content_hash 与本地文件一致", "[提示]"} {
		if !strings.Contains(res.Out, want) {
			t.Errorf("success output missing %q:\n%s", want, res.Out)
		}
	}

	// Missing classification -> non-blocking note, exit 0.
	delete(req["files"].([]any)[1].(map[string]any), "classification")
	res = runAgent(t, "", "validate", "--request", writeRequestFile(t, dir, req))
	if res.Code != 0 || !strings.Contains(res.Out, "classification") || !strings.Contains(res.Out, "[INFO]") {
		t.Errorf("missing classification: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}

	// Empty tags -> non-blocking note, exit 0.
	req["project"].(map[string]any)["tags"] = []any{}
	req["files"].([]any)[1].(map[string]any)["classification"] = "L2"
	res = runAgent(t, "", "validate", "--request", writeRequestFile(t, dir, req))
	if res.Code != 0 || !strings.Contains(res.Out, "project.tags 为空") {
		t.Errorf("empty tags: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}

	// Notes and errors together: notes stay advisory, errors still block.
	delete(req["files"].([]any)[0].(map[string]any), "classification")
	req["files"].([]any)[0].(map[string]any)["content_hash"] = strings.Repeat("0", 64)
	res = runAgent(t, "", "validate", "--request", writeRequestFile(t, dir, req))
	if res.Code != 1 || !strings.Contains(res.Out, "[INFO]") || !strings.Contains(res.Err, "[FAIL]") || !strings.Contains(res.Err, "不符") {
		t.Errorf("notes+errors: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
}

func TestValidateInvalidMatrix(t *testing.T) {
	isolateEnv(t)
	long := strings.Repeat("x", 4097)
	cases := []struct {
		name    string
		mutate  func(req map[string]any)
		wantErr string
	}{
		{"top unknown field", func(r map[string]any) { r["rrf_k"] = 5 }, "顶层未知字段"},
		{"bad schema version", func(r map[string]any) { r["schema_version"] = "2" }, "schema_version"},
		{"numeric schema version", func(r map[string]any) { r["schema_version"] = 1 }, "schema_version"},
		{"empty files", func(r map[string]any) { r["files"] = []any{} }, "非空数组"},
		{"files not array", func(r map[string]any) { r["files"] = "nope" }, "非空数组"},
		{"duplicate path", func(r map[string]any) {
			r["files"].([]any)[1].(map[string]any)["path"] = r["files"].([]any)[0].(map[string]any)["path"]
		}, "重复"},
		{"absolute path", func(r map[string]any) { r["files"].([]any)[0].(map[string]any)["path"] = "/absolute/path.md" }, "相对 POSIX 路径"},
		{"traversal path", func(r map[string]any) { r["files"].([]any)[0].(map[string]any)["path"] = "../escape.md" }, "相对 POSIX 路径"},
		{"trailing slash path", func(r map[string]any) { r["files"].([]any)[0].(map[string]any)["path"] = "dir/" }, "相对 POSIX 路径"},
		{"empty segment path", func(r map[string]any) { r["files"].([]any)[0].(map[string]any)["path"] = "a//b.md" }, "相对 POSIX 路径"},
		{"dot path", func(r map[string]any) { r["files"].([]any)[0].(map[string]any)["path"] = "a/./b.md" }, "相对 POSIX 路径"},
		{"too long path", func(r map[string]any) { r["files"].([]any)[0].(map[string]any)["path"] = long }, "相对 POSIX 路径"},
		{"bad classification", func(r map[string]any) { r["files"].([]any)[0].(map[string]any)["classification"] = "L3" }, "classification"},
		{"null classification", func(r map[string]any) { r["files"].([]any)[0].(map[string]any)["classification"] = nil }, "classification"},
		{"hash mismatch", func(r map[string]any) {
			r["files"].([]any)[0].(map[string]any)["content_hash"] = strings.Repeat("0", 64)
		}, "不符"},
		{"bad hash format", func(r map[string]any) { r["files"].([]any)[0].(map[string]any)["content_hash"] = "ABC" }, "64"},
		{"uppercase hash", func(r map[string]any) {
			r["files"].([]any)[0].(map[string]any)["content_hash"] = strings.ToUpper(r["files"].([]any)[0].(map[string]any)["content_hash"].(string))
		}, "64"},
		{"missing local file", func(r map[string]any) { r["files"].([]any)[0].(map[string]any)["local_disk_path"] = "no/such/file.md" }, "不存在或不可读"},
		{"local path not string", func(r map[string]any) { r["files"].([]any)[0].(map[string]any)["local_disk_path"] = 42 }, "local_disk_path"},
		{"credential token in summary", func(r map[string]any) {
			r["project"].(map[string]any)["summary"] = "summary fspat_0123456789abcdef0123"
		}, "凭据"},
		{"slash project name", func(r map[string]any) { r["project"].(map[string]any)["name"] = "a/b" }, "project.name"},
		{"dotdot project name", func(r map[string]any) { r["project"].(map[string]any)["name"] = ".." }, "project.name"},
		{"too long project name", func(r map[string]any) { r["project"].(map[string]any)["name"] = strings.Repeat("名", 201) }, "project.name"},
		{"project not object", func(r map[string]any) { r["project"] = []any{} }, "project 必须是对象"},
		{"project unknown field", func(r map[string]any) { r["project"].(map[string]any)["discoverability"] = "public" }, "project 未知字段"},
		{"empty project summary", func(r map[string]any) { r["project"].(map[string]any)["summary"] = "" }, "project.summary"},
		{"too many tags", func(r map[string]any) {
			tags := make([]any, 11)
			for i := range tags {
				tags[i] = "tag"
			}
			r["project"].(map[string]any)["tags"] = tags
		}, "最多 10"},
		{"tags not array", func(r map[string]any) { r["project"].(map[string]any)["tags"] = "tag" }, "project.tags 必须是数组"},
		{"bad tag", func(r map[string]any) { r["project"].(map[string]any)["tags"] = []any{""} }, "project.tags[0]"},
		{"unknown file field", func(r map[string]any) { r["files"].([]any)[0].(map[string]any)["discoverability"] = "public" }, "未知字段"},
		{"file not object", func(r map[string]any) { r["files"].([]any)[0] = "nope" }, "必须是对象"},
		{"empty file summary", func(r map[string]any) { r["files"].([]any)[0].(map[string]any)["summary"] = "" }, "summary"},
		{"too long file summary", func(r map[string]any) { r["files"].([]any)[0].(map[string]any)["summary"] = long }, "summary"},
		{"nul in summary", func(r map[string]any) { r["files"].([]any)[0].(map[string]any)["summary"] = "a\x00b" }, "summary"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, dir := newValidRequestFixture(t)
			tc.mutate(req)
			res := runAgent(t, "", "validate", "--request", writeRequestFile(t, dir, req))
			if res.Code != 1 {
				t.Fatalf("code=%d want 1; out=%q err=%q", res.Code, res.Out, res.Err)
			}
			if !strings.Contains(res.Err, "[FAIL]") || !strings.Contains(res.Err, tc.wantErr) {
				t.Errorf("stderr %q missing %q", res.Err, tc.wantErr)
			}
		})
	}
}

func TestValidateTopLevelNotObject(t *testing.T) {
	isolateEnv(t)
	for _, raw := range []string{`[]`, `"x"`, `123`, `null`} {
		dir := t.TempDir()
		res := runAgent(t, "", "validate", "--request", writeRequestRaw(t, dir, []byte(raw)))
		if res.Code != 1 || !strings.Contains(res.Err, "顶层必须是 JSON 对象") {
			t.Errorf("raw %s: code=%d out=%q err=%q", raw, res.Code, res.Out, res.Err)
		}
	}
}

func TestValidateBusinessSecretPatterns(t *testing.T) {
	isolateEnv(t)
	patterns := []struct {
		name   string
		secret string
	}{
		{"data source token", "fspat_0123456789abcdef0123"},
		{"connector credential", "fsc_0123456789abcdef0123"},
		{"private key pem", "-----BEGIN RSA PRIVATE KEY-----"},
		{"aws access key", "AKIA0123456789ABCDEF"},
		{"aws temp key", "ASIA0123456789ABCDEF"},
		{"github token", "ghp_0123456789abcdefghij0123456789"},
	}
	for _, tc := range patterns {
		t.Run(tc.name, func(t *testing.T) {
			req, dir := newValidRequestFixture(t)
			req["project"].(map[string]any)["summary"] = "please check " + tc.secret
			res := runAgent(t, "", "validate", "--request", writeRequestFile(t, dir, req))
			if res.Code != 1 {
				t.Fatalf("code=%d want 1; out=%q err=%q", res.Code, res.Out, res.Err)
			}
			combined := res.Out + res.Err
			if !strings.Contains(combined, "疑似包含") || !strings.Contains(combined, "不显示匹配内容") {
				t.Errorf("missing governance message: %q", combined)
			}
			if strings.Contains(combined, tc.secret) {
				t.Errorf("matched secret content leaked: %q", combined)
			}
		})
	}

	// A secret placed in an unknown key or path must not be echoed by other
	// validation errors either.
	req, dir := newValidRequestFixture(t)
	req["fspat_0123456789abcdef0123"] = true
	req["files"].([]any)[0].(map[string]any)["path"] = "fspat_0123456789abcdef0123"
	res := runAgent(t, "", "validate", "--request", writeRequestFile(t, dir, req))
	if res.Code != 1 || strings.Contains(res.Out+res.Err, "fspat_0123456789abcdef0123") {
		t.Errorf("secret in field/path leaked: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
}

func TestValidateScanBeforeJSONAndJSONErrors(t *testing.T) {
	isolateEnv(t)
	dir := t.TempDir()
	// Invalid JSON carrying a secret: exit 2 (JSON error), secret not printed.
	res := runAgent(t, "", "validate", "--request", writeRequestRaw(t, dir, []byte(`{"schema_version":"1", "x": "fspat_0123456789abcdef0123"`)))
	if res.Code != 2 || res.Out != "" || strings.Contains(res.Out+res.Err, "fspat_0123456789abcdef0123") {
		t.Errorf("invalid JSON: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	// Valid JSON with secret: both secret and structural errors reported.
	raw := []byte(`{"schema_version":"1","project":{"name":"p","summary":"fspat_0123456789abcdef0123","tags":[]},"files":[{"path":"a","local_disk_path":"missing","summary":"s","content_hash":"bad"}],"extra":1}`)
	res = runAgent(t, "", "validate", "--request", writeRequestRaw(t, dir, raw))
	if res.Code != 1 || !strings.Contains(res.Err, "疑似包含") || !strings.Contains(res.Err, "顶层未知字段") {
		t.Errorf("valid JSON secret: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	// Non-UTF-8 input is a parse/read-class error.
	res = runAgent(t, "", "validate", "--request", writeRequestRaw(t, dir, []byte{0xff, 0xfe, 0x00}))
	if res.Code != 2 || res.Out != "" {
		t.Errorf("invalid UTF-8: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	// Missing file / directory path -> exit 2.
	res = runAgent(t, "", "validate", "--request", filepath.Join(t.TempDir(), "missing.json"))
	if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "无法读取") {
		t.Errorf("missing request: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	res = runAgent(t, "", "validate", "--request", t.TempDir())
	if res.Code != 2 || res.Out != "" {
		t.Errorf("directory request: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
}

func TestValidateStdinAndSizeLimit(t *testing.T) {
	isolateEnv(t)
	req, dir := newValidRequestFixture(t)
	raw := marshalJSON(t, req)
	res := runAgent(t, string(raw), "validate", "--request", "-")
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("stdin validate: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	res = runAgent(t, "", "validate", "--request", "-")
	if res.Code != 2 || res.Out != "" {
		t.Errorf("empty stdin: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}

	oldLimit := maxIngestRequestBytes
	maxIngestRequestBytes = 64
	t.Cleanup(func() { maxIngestRequestBytes = oldLimit })
	res = runAgent(t, strings.Repeat("x", 100), "validate", "--request", "-")
	if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "过大") {
		t.Errorf("stdin too large: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	bigFile := writeRequestRaw(t, dir, []byte(strings.Repeat("x", 100)))
	res = runAgent(t, "", "validate", "--request", bigFile)
	if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "过大") {
		t.Errorf("file too large: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
}

func TestValidateRelativeLocalPathResolvesCwd(t *testing.T) {
	isolateEnv(t)
	work := t.TempDir()
	writeTestFile(t, filepath.Join(work, "src", "rel.txt"), []byte("relative content"), 0o600)
	req := map[string]any{
		"schema_version": "1",
		"project":        map[string]any{"name": "rel", "summary": "rel summary", "tags": []any{"rel"}},
		"files": []any{map[string]any{
			"path":            "rel.txt",
			"local_disk_path": "src/rel.txt",
			"summary":         "rel file",
			"content_hash":    sha256Hex([]byte("relative content")),
			"classification":  "L1",
		}},
	}
	requestPath := writeRequestFile(t, t.TempDir(), req)
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(work); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWD) })
	res := runAgent(t, "", "validate", "--request", requestPath)
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("relative local path from cwd: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
}

func TestValidateIsOfflineAndIgnoresAmbientInstance(t *testing.T) {
	isolateEnv(t)
	req, dir := newValidRequestFixture(t)
	// Without --work-root, validate stays fully offline: ambient pointer/env
	// decoys are ignored and no instance files are read.
	cfgDir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "feedstock-connector")
	writeTestFile(t, filepath.Join(cfgDir, "current"), []byte(filepath.Join(t.TempDir(), "other")+"\n"), 0o600)
	res := runAgent(t, "", "validate", "--request", writeRequestFile(t, dir, req))
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("offline validate: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	// A missing local path under a supplied work root must not echo the work-root
	// or secrets path in the error.
	rootForLeak := newTestWorkRoot(t, workRootOptions{relativeCA: true})
	leakReq := cloneMap(t, req)
	leakReq["files"].([]any)[0].(map[string]any)["local_disk_path"] = filepath.Join(rootForLeak.Root, "secrets", "missing.txt")
	resLeak := runAgent(t, "", "validate", "--work-root", rootForLeak.Root, "--request", writeRequestFile(t, t.TempDir(), leakReq))
	if resLeak.Code != 1 || !strings.Contains(resLeak.Err, "不存在或不可读") {
		t.Fatalf("work-root path preflight: code=%d out=%q err=%q", resLeak.Code, resLeak.Out, resLeak.Err)
	}
	for _, leak := range []string{rootForLeak.Root, "secrets", "connector.json", "install.env"} {
		if strings.Contains(resLeak.Out+resLeak.Err, leak) {
			t.Errorf("validate error leaked %q: %q", leak, resLeak.Out+resLeak.Err)
		}
	}

	// A supplied but invalid work root is an instance error (exit 2).
	res = runAgent(t, "", "validate", "--request", writeRequestFile(t, dir, req), "--work-root", filepath.Join(t.TempDir(), "missing"))
	if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "当前实例不可用") {
		t.Errorf("invalid work-root for validate: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	// A valid work root (even with missing PAT/CA) is read config-only.
	root := newTestWorkRoot(t, workRootOptions{omitPAT: true, configMutate: func(m map[string]any) {
		m["storage_dir"] = "/data/storage"
	}})
	res = runAgent(t, "", "validate", "--request", writeRequestFile(t, dir, req), "--work-root", root.Root)
	if res.Code != 0 || res.Err != "" {
		t.Errorf("config-only work root for validate: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
}

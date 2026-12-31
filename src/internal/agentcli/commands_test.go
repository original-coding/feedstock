package agentcli

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/original-coding/feedstock/src/internal/agentguide"
)

func TestGuideOutputsSingleEmbeddedGuide(t *testing.T) {
	isolateEnv(t)
	// guide must work without any work root and ignore --work-root entirely.
	for _, args := range [][]string{
		{"guide"},
		{"guide", "--work-root", filepath.Join(t.TempDir(), "does-not-exist")},
		{"--work-root", filepath.Join(t.TempDir(), "missing"), "guide"},
		{"--work-root", "/", "guide"},
	} {
		res := runAgent(t, "", args...)
		if res.Code != 0 || res.Out != agentguide.Text() || res.Err != "" {
			t.Errorf("guide %v: code=%d stderr=%q stdout==guide? %v", args, res.Code, res.Err, res.Out == agentguide.Text())
		}
	}
	for _, flag := range []string{"--config", "--pat", "--pat-file", "--home"} {
		res := runAgent(t, "", "guide", flag, "x")
		if res.Code != 2 || res.Out != "" {
			t.Errorf("guide %s should be rejected: code=%d out=%q", flag, res.Code, res.Out)
		}
		if strings.Contains(res.Err, flag) {
			t.Errorf("guide error echoes removed flag %q: %q", flag, res.Err)
		}
	}
}

func TestVersionHelpAndUnknownCommands(t *testing.T) {
	isolateEnv(t)
	oldVersion := Version
	Version = "9.9.9-test"
	t.Cleanup(func() { Version = oldVersion })

	res := runAgent(t, "", "--version")
	if res.Code != 0 || res.Out != "feedstock-connector-agent 9.9.9-test\n" || res.Err != "" {
		t.Errorf("--version: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	res = runAgent(t, "", "--version", "extra")
	if res.Code != 2 || res.Out != "" {
		t.Errorf("--version extra: code=%d out=%q", res.Code, res.Out)
	}

	for _, args := range [][]string{{"--help"}, {"-h"}, {}} {
		res := runAgent(t, "", args...)
		if res.Code != 0 || res.Err != "" {
			t.Errorf("%v: code=%d err=%q", args, res.Code, res.Err)
		}
		for _, want := range []string{"feedstock-connector-agent", "guide", "validate", "ingest", "download", "--work-root", "--version"} {
			if !strings.Contains(res.Out, want) {
				t.Errorf("%v help missing %q:\n%s", args, want, res.Out)
			}
		}
	}

	// Per-command help and `help <cmd>`.
	for _, cmd := range []string{"guide", "validate", "ingest", "download"} {
		flagHelp := runAgent(t, "", cmd, "--help")
		topicHelp := runAgent(t, "", "help", cmd)
		if flagHelp.Code != 0 || topicHelp.Code != 0 || flagHelp.Err != "" || topicHelp.Err != "" {
			t.Errorf("help for %s failed: flag=%d topic=%d", cmd, flagHelp.Code, topicHelp.Code)
		}
		if !strings.Contains(flagHelp.Out, "--work-root") && cmd != "guide" {
			t.Errorf("%s help missing --work-root", cmd)
		}
		if flagHelp.Out != topicHelp.Out {
			t.Errorf("%s --help and help %s differ", cmd, cmd)
		}
	}
	for _, args := range [][]string{{"bogus"}, {"help", "bogus"}, {"help", "a", "b"}, {"--bogus"}, {"version"}} {
		res := runAgent(t, "", args...)
		if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "未知命令") && !strings.Contains(res.Err, "参数") {
			t.Errorf("%v: code=%d out=%q err=%q", args, res.Code, res.Out, res.Err)
		}
	}
	// Operations commands belong to the main CLI, not the agent CLI.
	for _, op := range []string{"serve", "status", "info", "setup", "start", "stop", "restart", "logs", "use", "uninstall", "ca", "mcp", "health"} {
		res := runAgent(t, "", op)
		if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "未知命令") {
			t.Errorf("operator command %q accepted: code=%d out=%q err=%q", op, res.Code, res.Out, res.Err)
		}
	}
}

func TestAgentVisibleHelpAndGuideDoNotLeakOwnInfo(t *testing.T) {
	isolateEnv(t)
	outputs := []string{agentguide.Text()}
	outputs = append(outputs, runAgent(t, "", "--help").Out)
	for _, cmd := range []string{"guide", "validate", "ingest", "download", "help"} {
		outputs = append(outputs, runAgent(t, "", cmd, "--help").Out)
		outputs = append(outputs, runAgent(t, "", "help", cmd).Out)
	}
	for _, out := range outputs {
		assertNoForbiddenHelpTokens(t, out)
	}
}

func TestRemovedFlagsRejectedWithoutEcho(t *testing.T) {
	isolateEnv(t)
	workRoot := newTestWorkRoot(t, workRootOptions{})
	reqPath, _ := standardRequest(t, t.TempDir())
	oldFlags := []struct {
		flag string
		val  string
	}{
		{"--config", workRoot.ConfigPath},
		{"--pat", "fspat_value_123456789012"},
		{"--pat-file", workRoot.PATPath},
		{"--home", workRoot.Root},
	}
	commands := [][]string{
		{"validate", "--request", reqPath},
		{"ingest", "--work-root", workRoot.Root, "--request", reqPath},
		{"download", "--work-root", workRoot.Root, "--project-id", testProjectID, "--file-id", testFileID, "--out", filepath.Join(t.TempDir(), "x.bin")},
		{"guide"},
	}
	for _, base := range commands {
		for _, old := range oldFlags {
			args := append(append([]string{}, base...), old.flag, old.val)
			res := runAgent(t, "", args...)
			if res.Code != 2 || res.Out != "" {
				t.Errorf("%v: code=%d out=%q err=%q, want exit 2", args, res.Code, res.Out, res.Err)
				continue
			}
			if strings.Contains(res.Err, old.flag) || strings.Contains(res.Err, old.val) {
				t.Errorf("error echoed removed flag/value for %v: %q", args, res.Err)
			}
			for _, token := range []string{"--config", "--pat", "--pat-file", "--home", "FEEDSTOCK_PAT"} {
				if strings.Contains(res.Err, token) {
					t.Errorf("error contains forbidden token %q: %q", token, res.Err)
				}
			}
		}
	}
	// Malformed (control-character) work roots are rejected without echoing.
	badRoot := "bad\x01root"
	for _, args := range [][]string{
		{"guide", "--work-root", badRoot},
		{"validate", "--request", reqPath, "--work-root", badRoot},
		{"ingest", "--work-root", badRoot, "--request", reqPath},
		{"download", "--work-root", badRoot, "--project-id", testProjectID, "--file-id", testFileID, "--out", filepath.Join(t.TempDir(), "x")},
		{"--work-root", badRoot, "guide"},
	} {
		res := runAgent(t, "", args...)
		if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "工作根路径无效") {
			t.Errorf("bad work root %v: code=%d out=%q err=%q", args, res.Code, res.Out, res.Err)
		}
		if strings.Contains(res.Err, badRoot) {
			t.Errorf("bad work root echoed: %q", res.Err)
		}
	}

	// No skip-preflight switch.
	for _, cmd := range [][]string{
		{"ingest", "--work-root", workRoot.Root, "--request", reqPath, "--skip-preflight"},
		{"validate", "--request", reqPath, "--skip-preflight"},
	} {
		res := runAgent(t, "", cmd...)
		if res.Code != 2 || res.Out != "" || strings.Contains(res.Err, "--skip-preflight") {
			t.Errorf("%v: code=%d out=%q err=%q", cmd, res.Code, res.Out, res.Err)
		}
	}
}

func TestRequiredFlagsAndUsageExitCodes(t *testing.T) {
	isolateEnv(t)
	workRoot := newTestWorkRoot(t, workRootOptions{})
	reqPath, _ := standardRequest(t, t.TempDir())
	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"validate no args", []string{"validate"}, "--request"},
		{"validate empty request value", []string{"validate", "--request="}, "非空"},
		{"ingest no args", []string{"ingest"}, "--request"},
		{"ingest missing request", []string{"ingest", "--work-root", workRoot.Root}, "--request"},
		{"ingest missing work-root", []string{"ingest", "--request", reqPath}, "--work-root"},
		{"ingest empty work-root", []string{"ingest", "--work-root=", "--request", reqPath}, "非空"},
		{"ingest duplicate work-root", []string{"--work-root", workRoot.Root, "ingest", "--work-root", workRoot.Root, "--request", reqPath}, "重复"},
		{"ingest positional", []string{"ingest", "--work-root", workRoot.Root, "--request", reqPath, "extra"}, "位置参数"},
		{"download no args", []string{"download"}, "--project-id"},
		{"download missing file-id", []string{"download", "--work-root", workRoot.Root, "--project-id", testProjectID, "--out", "/tmp/x"}, "--file-id"},
		{"download missing out", []string{"download", "--work-root", workRoot.Root, "--project-id", testProjectID, "--file-id", testFileID}, "--out"},
		{"download missing work-root", []string{"download", "--project-id", testProjectID, "--file-id", testFileID, "--out", "/tmp/x"}, "--work-root"},
		{"download bad project uuid", []string{"download", "--work-root", workRoot.Root, "--project-id", "bad", "--file-id", testFileID, "--out", "/tmp/x"}, "UUID"},
		{"download bad file uuid", []string{"download", "--work-root", workRoot.Root, "--project-id", testProjectID, "--file-id", "bad", "--out", "/tmp/x"}, "UUID"},
		{"download out trailing slash", []string{"download", "--work-root", workRoot.Root, "--project-id", testProjectID, "--file-id", testFileID, "--out", "./dir/"}, "文件路径"},
		{"download out dot", []string{"download", "--work-root", workRoot.Root, "--project-id", testProjectID, "--file-id", testFileID, "--out", "."}, "文件路径"},
		{"download positional", []string{"download", "--work-root", workRoot.Root, "--project-id", testProjectID, "--file-id", testFileID, "--out", "/tmp/x", "extra"}, "位置参数"},
		{"download unknown flag", []string{"download", "--work-root", workRoot.Root, "--project-id", testProjectID, "--file-id", testFileID, "--out", "/tmp/x", "--bogus"}, "未知参数"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := runAgent(t, "", tc.args...)
			if res.Code != 2 || res.Out != "" {
				t.Fatalf("code=%d out=%q err=%q, want exit 2", res.Code, res.Out, res.Err)
			}
			if !strings.Contains(res.Err, tc.wantErr) {
				t.Errorf("stderr %q missing %q", res.Err, tc.wantErr)
			}
		})
	}
}

func TestStdinAndWorkRootBeforeCommandForm(t *testing.T) {
	isolateEnv(t)
	fx := newDownloadFixture(t, []byte("content"))
	workRoot := fx.workRoot(t, workRootOptions{})
	srcDir := filepath.Join(t.TempDir(), "src")
	src, hash := writeSource(t, srcDir, "doc.md", "content")
	req := map[string]any{
		"schema_version": "1",
		"project":        map[string]any{"name": "stdin-project", "summary": "stdin summary", "tags": []any{"stdin"}},
		"files": []any{map[string]any{
			"path":            "docs/doc.md",
			"local_disk_path": src,
			"summary":         "doc summary",
			"content_hash":    hash,
			"classification":  "L1",
		}},
	}
	reqRaw := marshalJSON(t, req)

	// --work-root before the command (as shown in the guide) works for validate
	// and ingest.
	res := runAgent(t, string(reqRaw), "--work-root", workRoot.Root, "validate", "--request", "-")
	if res.Code != 0 {
		t.Fatalf("validate stdin: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	rec := &ingestRecorder{}
	server := newIngestServer(t, rec, nil)
	containerRoot := newTestWorkRoot(t, workRootOptions{container: true, centerURL: server.URL, localAPIURL: server.URL, servers: []*httptest.Server{server}})
	res = runAgent(t, string(reqRaw), "--work-root", containerRoot.Root, "ingest", "--request", "-")
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("ingest stdin: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if !strings.Contains(res.Out, `"status":"created"`) {
		t.Errorf("ingest stdout = %q", res.Out)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.requests != 1 || rec.auth != "Bearer "+testPAT || rec.cred != testCredential {
		t.Errorf("ingest request mismatch: requests=%d auth=%q cred=%q", rec.requests, rec.auth, rec.cred)
	}
}

func TestWorkRootMissingIsInstanceError(t *testing.T) {
	isolateEnv(t)
	reqPath, _ := standardRequest(t, t.TempDir())
	for _, root := range []string{
		filepath.Join(t.TempDir(), "missing"),
		filepath.Join(t.TempDir(), "file"),
	} {
		if strings.HasSuffix(root, "file") {
			writeTestFile(t, root, []byte("x"), 0o600)
		}
		res := runAgent(t, "", "ingest", "--work-root", root, "--request", reqPath)
		if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "当前实例不可用") {
			t.Errorf("ingest work-root %q: code=%d out=%q err=%q", root, res.Code, res.Out, res.Err)
		}
		if strings.Contains(res.Err, root) || strings.Contains(res.Err, "connector.json") || strings.Contains(res.Err, "secrets") {
			t.Errorf("work-root error leaked path: %q", res.Err)
		}
	}
	// Download requires a valid work root too.
	target := filepath.Join(t.TempDir(), "out.bin")
	res := runAgent(t, "", "download", "--work-root", filepath.Join(t.TempDir(), "missing"), "--project-id", testProjectID, "--file-id", testFileID, "--out", target)
	if res.Code != 2 || !strings.Contains(res.Err, "当前实例不可用") {
		t.Errorf("download missing work root: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Errorf("download created target without instance")
	}
}

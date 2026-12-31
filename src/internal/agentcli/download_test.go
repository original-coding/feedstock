package agentcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func downloadArgs(workRoot, target string, extra ...string) []string {
	args := []string{"download", "--work-root", workRoot, "--project-id", testProjectID, "--file-id", testFileID, "--out", target}
	return append(args, extra...)
}

func TestDownloadSuccessJSONHumanAndContainerRoot(t *testing.T) {
	isolateEnv(t)
	content := []byte("feedstock download content")
	for _, tc := range []struct {
		name      string
		container bool
		form      string
	}{
		{"standalone-after-command", false, "after"},
		{"standalone-before-command", false, "before"},
		{"container-work-root", true, "after"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newDownloadFixture(t, content)
			root := fx.workRoot(t, workRootOptions{container: tc.container})
			target := filepath.Join(t.TempDir(), "nested", "report.md")
			var args []string
			if tc.form == "before" {
				args = []string{"--work-root", root.Root, "download", "--project-id", testProjectID, "--file-id", testFileID, "--out", target, "--json"}
			} else {
				args = downloadArgs(root.Root, target, "--json")
			}
			res := runAgent(t, "", args...)
			if res.Code != 0 || res.Err != "" {
				t.Fatalf("download: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
			}
			got, err := os.ReadFile(target)
			if err != nil || !bytes.Equal(got, content) {
				t.Fatalf("target mismatch: err=%v got=%q", err, got)
			}
			info, err := os.Stat(target)
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Errorf("target mode = %v, want 0600", info.Mode().Perm())
			}
			var result map[string]any
			if err := json.Unmarshal([]byte(res.Out), &result); err != nil {
				t.Fatalf("invalid JSON output: %v (%q)", err, res.Out)
			}
			if result["path"] != target || result["sha256"] != fx.hashHex || result["content_hash"] != fx.hashHex || result["file_id"] != testFileID || result["project_id"] != testProjectID {
				t.Errorf("unexpected result: %#v", result)
			}
			fx.mu.Lock()
			auths := append([]string{}, fx.centerAuths...)
			requests := fx.centerRequests
			fx.mu.Unlock()
			if requests == 0 || len(auths) == 0 {
				t.Fatal("center was not contacted")
			}
			for _, auth := range auths {
				if auth != "Bearer "+testPAT {
					t.Errorf("unexpected center Authorization: %q", auth)
				}
			}
			if fx.connectorCalls == 0 {
				t.Error("connector was not contacted")
			}
			// Download writes only --out; container work root is not copied into.
			if _, err := os.Stat(filepath.Join(root.Root, ".ingest-tmp")); !os.IsNotExist(err) {
				t.Errorf("download created .ingest-tmp: %v", err)
			}
		})
	}

	// Human-readable output.
	fx := newDownloadFixture(t, content)
	root := fx.workRoot(t, workRootOptions{})
	target := filepath.Join(t.TempDir(), "report.md")
	res := runAgent(t, "", downloadArgs(root.Root, target)...)
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("human download: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	for _, want := range []string{"已下载文件到", testProjectID, testFileID, fmt.Sprint(len(content)), fx.hashHex} {
		if !strings.Contains(res.Out, want) {
			t.Errorf("human output missing %q:\n%s", want, res.Out)
		}
	}
}

func TestDownloadTargetProtection(t *testing.T) {
	isolateEnv(t)
	content := []byte("new content")

	t.Run("existing target without force", func(t *testing.T) {
		fx := newDownloadFixture(t, content)
		root := fx.workRoot(t, workRootOptions{})
		target := filepath.Join(t.TempDir(), "report.md")
		writeTestFile(t, target, []byte("old content"), 0o600)
		res := runAgent(t, "", downloadArgs(root.Root, target)...)
		if res.Code != 1 || !strings.Contains(res.Err, "目标文件已存在") || !strings.Contains(res.Err, "--force") {
			t.Fatalf("existing target: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		if got, _ := os.ReadFile(target); string(got) != "old content" {
			t.Errorf("existing target was modified: %q", got)
		}
		fx.mu.Lock()
		defer fx.mu.Unlock()
		if fx.centerRequests != 0 || fx.connectorCalls != 0 {
			t.Errorf("network contacted before target check: center=%d connector=%d", fx.centerRequests, fx.connectorCalls)
		}
	})

	t.Run("existing target with force", func(t *testing.T) {
		fx := newDownloadFixture(t, content)
		root := fx.workRoot(t, workRootOptions{})
		target := filepath.Join(t.TempDir(), "report.md")
		writeTestFile(t, target, []byte("old content"), 0o600)
		res := runAgent(t, "", downloadArgs(root.Root, target, "--force")...)
		if res.Code != 0 || res.Err != "" {
			t.Fatalf("force target: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		if got, _ := os.ReadFile(target); !bytes.Equal(got, content) {
			t.Errorf("target not replaced: %q", got)
		}
	})

	t.Run("symlink target replaced not followed", func(t *testing.T) {
		fx := newDownloadFixture(t, content)
		root := fx.workRoot(t, workRootOptions{})
		realTarget := filepath.Join(t.TempDir(), "real.txt")
		writeTestFile(t, realTarget, []byte("untouched"), 0o600)
		link := filepath.Join(t.TempDir(), "link.txt")
		if err := os.Symlink(realTarget, link); err != nil {
			t.Fatal(err)
		}
		res := runAgent(t, "", downloadArgs(root.Root, link, "--force")...)
		if res.Code != 0 || res.Err != "" {
			t.Fatalf("symlink target: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		if got, _ := os.ReadFile(realTarget); string(got) != "untouched" {
			t.Errorf("symlink target wrote through: %q", got)
		}
		info, err := os.Lstat(link)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			t.Errorf("link was not replaced by a regular file: %v %v", info, err)
		}
		if got, _ := os.ReadFile(link); !bytes.Equal(got, content) {
			t.Errorf("link content = %q", got)
		}
	})

	t.Run("directory target", func(t *testing.T) {
		fx := newDownloadFixture(t, content)
		root := fx.workRoot(t, workRootOptions{})
		target := t.TempDir()
		res := runAgent(t, "", downloadArgs(root.Root, target)...)
		if res.Code != 1 || !strings.Contains(res.Err, "目录") {
			t.Fatalf("directory target: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
	})
}

func TestDownloadIntegrityFailuresLeaveTargetUntouched(t *testing.T) {
	isolateEnv(t)
	content := []byte("expected content")

	t.Run("hash mismatch", func(t *testing.T) {
		fx := newDownloadFixture(t, content)
		fx.connectorHook = func(w http.ResponseWriter, r *http.Request) bool {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("X-Feedstock-Content-Hash", strings.Repeat("0", 64))
			_, _ = w.Write([]byte("tampered"))
			return true
		}
		root := fx.workRoot(t, workRootOptions{})
		target := filepath.Join(t.TempDir(), "report.md")
		writeTestFile(t, target, []byte("old"), 0o600)
		res := runAgent(t, "", downloadArgs(root.Root, target, "--force")...)
		if res.Code != 1 || !strings.Contains(res.Err, "校验失败") {
			t.Fatalf("hash mismatch: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		if got, _ := os.ReadFile(target); string(got) != "old" {
			t.Errorf("old target modified on hash mismatch: %q", got)
		}
	})

	t.Run("content-length mismatch", func(t *testing.T) {
		fx := newDownloadFixture(t, content)
		fx.connectorHook = func(w http.ResponseWriter, r *http.Request) bool {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", fmt.Sprint(len(content)+10))
			w.Header().Set("X-Feedstock-Content-Hash", fx.hashHex)
			_, _ = w.Write(content)
			return true
		}
		root := fx.workRoot(t, workRootOptions{})
		target := filepath.Join(t.TempDir(), "report.md")
		res := runAgent(t, "", downloadArgs(root.Root, target)...)
		if res.Code != 1 || !strings.Contains(res.Err, "不完整") {
			t.Fatalf("incomplete download: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Errorf("target created after incomplete download: %v", err)
		}
	})

	t.Run("too large content-length", func(t *testing.T) {
		fx := newDownloadFixture(t, content)
		fx.connectorHook = func(w http.ResponseWriter, r *http.Request) bool {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", "2147483648")
			return true
		}
		root := fx.workRoot(t, workRootOptions{})
		target := filepath.Join(t.TempDir(), "report.md")
		res := runAgent(t, "", downloadArgs(root.Root, target)...)
		if res.Code != 1 || !strings.Contains(res.Err, "1 GiB") {
			t.Fatalf("too large: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Errorf("target created for too-large download")
		}
	})

	t.Run("wrong content type", func(t *testing.T) {
		fx := newDownloadFixture(t, content)
		fx.connectorHook = func(w http.ResponseWriter, r *http.Request) bool {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write(content)
			return true
		}
		root := fx.workRoot(t, workRootOptions{})
		res := runAgent(t, "", downloadArgs(root.Root, filepath.Join(t.TempDir(), "out.bin"))...)
		if res.Code != 1 || !strings.Contains(res.Err, "Content-Type") {
			t.Fatalf("wrong content type: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
	})
}

func TestDownloadCenterAndConnectorErrorProjection(t *testing.T) {
	isolateEnv(t)
	content := []byte("content")
	target := filepath.Join(t.TempDir(), "out.bin")

	t.Run("access denied keeps business hint", func(t *testing.T) {
		fx := newDownloadFixture(t, content)
		fx.centerHandler = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path == "/api/v1/projects/detail" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(problemJSON("access.denied", "not authorized for this project")))
				return true
			}
			return false
		}
		root := fx.workRoot(t, workRootOptions{})
		res := runAgent(t, "", downloadArgs(root.Root, target)...)
		if res.Code != 1 || !strings.Contains(res.Err, "access.denied") || !strings.Contains(res.Err, "访问权限") || !strings.Contains(res.Err, "not authorized for this project") {
			t.Fatalf("access denied: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
	})

	t.Run("own auth projected with request id", func(t *testing.T) {
		fx := newDownloadFixture(t, content)
		fx.centerHandler = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path == "/api/v1/projects/detail" {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Request-Id", "req_center_1")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(problemJSON("auth.token_invalid", "token fspat_test_pat_0123456789 invalid; see /data/secrets/pat.txt")))
				return true
			}
			return false
		}
		root := fx.workRoot(t, workRootOptions{})
		res := runAgent(t, "", downloadArgs(root.Root, target)...)
		if res.Code != 1 || !strings.Contains(res.Err, "当前实例不可用") || !strings.Contains(res.Err, "auth.token_invalid") || !strings.Contains(res.Err, "req_center_1") {
			t.Fatalf("own auth: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		for _, leak := range []string{testPAT, testCredential, "secrets", "/data", "connector.json", "PAT"} {
			if strings.Contains(res.Err, leak) {
				t.Errorf("error leaked %q: %q", leak, res.Err)
			}
		}
	})

	t.Run("connector credential invalid projected", func(t *testing.T) {
		fx := newDownloadFixture(t, content)
		fx.connectorHook = func(w http.ResponseWriter, r *http.Request) bool {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Request-Id", "req_conn_2")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(problemJSON("connector.credential_invalid", "credential fsc_test_credential_0123456789 invalid at /host/connector.json")))
			return true
		}
		root := fx.workRoot(t, workRootOptions{})
		res := runAgent(t, "", downloadArgs(root.Root, target)...)
		if res.Code != 1 || !strings.Contains(res.Err, "当前实例不可用") || !strings.Contains(res.Err, "connector.credential_invalid") || !strings.Contains(res.Err, "req_conn_2") {
			t.Fatalf("connector credential: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		if strings.Contains(res.Err, testCredential) || strings.Contains(res.Err, "connector.json") {
			t.Errorf("error leaked own credential/path: %q", res.Err)
		}
	})

	t.Run("resource not found keeps hint", func(t *testing.T) {
		fx := newDownloadFixture(t, content)
		fx.centerHandler = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path == "/api/v1/projects/detail" {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"project_id": testProjectID, "files": []any{}})
				return true
			}
			return false
		}
		root := fx.workRoot(t, workRootOptions{})
		res := runAgent(t, "", downloadArgs(root.Root, target)...)
		if res.Code != 1 || !strings.Contains(res.Err, "resource.not_found") || !strings.Contains(res.Err, "project-id") {
			t.Fatalf("not found: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
	})
}

func TestDownloadWorkRootFailuresAndNoAmbientInstance(t *testing.T) {
	isolateEnv(t)
	fx := newDownloadFixture(t, []byte("content"))
	target := filepath.Join(t.TempDir(), "out.bin")

	// Missing PAT in work root -> generic instance error, exit 2, no network.
	root := fx.workRoot(t, workRootOptions{omitPAT: true})
	res := runAgent(t, "", downloadArgs(root.Root, target)...)
	if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "当前实例不可用") {
		t.Fatalf("missing PAT: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	assertNoOwnSecrets(t, res.Err, root, fx.centerURL(), fx.connectorURL())
	if fx.centerRequests != 0 || fx.connectorCalls != 0 {
		t.Errorf("network contacted with invalid work root")
	}

	// Invalid config -> generic instance error.
	bad := fx.workRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["center_url"] = "http://insecure" }})
	res = runAgent(t, "", downloadArgs(bad.Root, target)...)
	if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "当前实例不可用") {
		t.Fatalf("invalid config: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}

	// Decoy install.env / pointer / env vars do not affect an explicit work root.
	valid := fx.workRoot(t, workRootOptions{})
	writeTestFile(t, filepath.Join(filepath.Dir(valid.Root), "install.env"), []byte("INSTALL_KIND=container\nCONNECTOR_DATA_DIR=/wrong\n"), 0o644)
	cfgDir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "feedstock-connector")
	writeTestFile(t, filepath.Join(cfgDir, "current"), []byte(filepath.Join(t.TempDir(), "elsewhere")+"\n"), 0o600)
	target2 := filepath.Join(t.TempDir(), "out2.bin")
	res = runAgent(t, "", downloadArgs(valid.Root, target2)...)
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("explicit work root with ambient decoys: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if got, _ := os.ReadFile(target2); !bytes.Equal(got, fx.content) {
		t.Errorf("downloaded content mismatch")
	}
}

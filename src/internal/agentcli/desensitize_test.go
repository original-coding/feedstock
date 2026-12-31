package agentcli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigPATCAFailuresAreGenericAcrossCommands(t *testing.T) {
	isolateEnv(t)
	src, hash := writeSource(t, t.TempDir(), "doc.txt", "doc")
	reqPath := writeRequestFile(t, t.TempDir(), singleFileRequest(src, hash))
	target := filepath.Join(t.TempDir(), "out.bin")
	badPAT := "bad pat token"
	caGarbage := "not a certificate fspat_test_pat_0123456789"

	cases := []struct {
		name  string
		build func(t *testing.T) *testWorkRoot
	}{
		{"missing config", func(t *testing.T) *testWorkRoot {
			return newTestWorkRoot(t, workRootOptions{omitConfig: true})
		}},
		{"invalid config json", func(t *testing.T) *testWorkRoot {
			return newTestWorkRoot(t, workRootOptions{configRaw: []byte("{bad")})
		}},
		{"missing PAT", func(t *testing.T) *testWorkRoot {
			return newTestWorkRoot(t, workRootOptions{omitPAT: true})
		}},
		{"invalid PAT", func(t *testing.T) *testWorkRoot {
			return newTestWorkRoot(t, workRootOptions{patContent: &badPAT})
		}},
		{"unreadable CA", func(t *testing.T) *testWorkRoot {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["ca_cert_file"] = "secrets/missing.crt" }})
		}},
		{"invalid CA content", func(t *testing.T) *testWorkRoot {
			r := newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) {
				m["ca_cert_file"] = "secrets/ca.crt"
			}})
			writeTestFile(t, filepath.Join(r.Root, "secrets", "ca.crt"), []byte(caGarbage), 0o644)
			return r
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := tc.build(t)
			for _, cmd := range []struct {
				name string
				args []string
			}{
				{"ingest", []string{"ingest", "--work-root", root.Root, "--request", reqPath}},
				{"download", []string{"download", "--work-root", root.Root, "--project-id", testProjectID, "--file-id", testFileID, "--out", target}},
				{"validate-with-root", []string{"validate", "--work-root", root.Root, "--request", reqPath}},
			} {
				res := runAgent(t, "", cmd.args...)
				// validate only reads config; for config-valid/secret-broken roots it
				// can legitimately succeed. Config-broken roots fail with exit 2.
				configBroken := strings.Contains(tc.name, "config")
				if configBroken {
					if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "当前实例不可用") {
						t.Errorf("%s: code=%d out=%q err=%q, want generic exit 2", cmd.name, res.Code, res.Out, res.Err)
					}
				} else if cmd.name != "validate-with-root" {
					if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "当前实例不可用") {
						t.Errorf("%s: code=%d out=%q err=%q, want generic exit 2", cmd.name, res.Code, res.Out, res.Err)
					}
				}
				if res.Code == 2 {
					for _, leak := range []string{testPAT, "fspat_", testCredential, "BEGIN CERTIFICATE", caGarbage, "bad pat", root.Root, "connector.json", "secrets", "install.env", "PAT", "CA", "证书"} {
						if leak != "" && strings.Contains(res.Out+res.Err, leak) {
							t.Errorf("%s leaked %q: out=%q err=%q", cmd.name, leak, res.Out, res.Err)
						}
					}
				}
			}
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Errorf("download created target with broken work root")
			}
		})
	}
}

func TestFailureRedactorScrubsOwnSecretsInBusinessDetail(t *testing.T) {
	isolateEnv(t)
	fx := newDownloadFixture(t, []byte("content"))
	root := fx.workRoot(t, workRootOptions{})
	// A business error whose server detail accidentally echoes own instance data:
	// the centralized redactor must scrub it before printing.
	leaky := "bad request: " + testPAT + " " + testCredential + " " + root.Root + "/connector.json --config /data/secrets/pat.txt"
	fx.centerHandler = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/v1/projects/detail" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(problemJSON("validation.failed", leaky)))
			return true
		}
		return false
	}
	target := filepath.Join(t.TempDir(), "out.bin")
	res := runAgent(t, "", downloadArgs(root.Root, target)...)
	if res.Code != 1 || !strings.Contains(res.Err, "validation.failed") || !strings.Contains(res.Err, "bad request") {
		t.Fatalf("business error not retained: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	for _, leak := range []string{testPAT, testCredential, root.Root, "connector.json", "--config", "secrets/pat.txt", "connector.json"} {
		if strings.Contains(res.Err, leak) {
			t.Errorf("business error detail leaked own data %q: %q", leak, res.Err)
		}
	}
	if strings.Contains(res.Err, "<已隐去>") == false {
		t.Errorf("expected redaction placeholder in %q", res.Err)
	}
}

func TestValidateSuccessOutputHasNoOwnCredentialWording(t *testing.T) {
	isolateEnv(t)
	src, hash := writeSource(t, t.TempDir(), "doc.txt", "doc")
	reqPath := writeRequestFile(t, t.TempDir(), singleFileRequest(src, hash))
	res := runAgent(t, "", "validate", "--request", reqPath)
	if res.Code != 0 {
		t.Fatalf("validate failed: %q", res.Err)
	}
	for _, forbidden := range []string{"PAT", "CA", "connector.json", "secrets", "install.env", "--pat", "--config", "--home", "ca trust", "feedsstock"} {
		if strings.Contains(res.Out+res.Err, forbidden) {
			t.Errorf("validate output contains %q: %q", forbidden, res.Out+res.Err)
		}
	}
}

func TestRequestIDRules(t *testing.T) {
	isolateEnv(t)
	content := []byte("content")
	fx := newDownloadFixture(t, content)
	root := fx.workRoot(t, workRootOptions{})
	// Invalid response request id is not echoed; a generated request id may be
	// absent from output unless the server supplied a valid one.
	fx.centerHandler = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/v1/projects/detail" {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Request-Id", "bad id with spaces")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(problemJSON("auth.token_invalid", "invalid")))
			return true
		}
		return false
	}
	res := runAgent(t, "", downloadArgs(root.Root, filepath.Join(t.TempDir(), "out.bin"))...)
	if res.Code != 1 || !strings.Contains(res.Err, "当前实例不可用") {
		t.Fatalf("auth failure: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if strings.Contains(res.Err, "bad id with spaces") {
		t.Errorf("invalid request id was echoed: %q", res.Err)
	}
}

func TestBusinessSecretErrorsPreserveActionableGovernanceMessage(t *testing.T) {
	isolateEnv(t)
	src, hash := writeSource(t, t.TempDir(), "doc.txt", "doc")
	req := singleFileRequest(src, hash)
	req["project"].(map[string]any)["summary"] = "token: fsc_0123456789abcdef0123"
	reqPath := writeRequestFile(t, t.TempDir(), req)

	res := runAgent(t, "", "validate", "--request", reqPath)
	if res.Code != 1 || !strings.Contains(res.Err, "连接器凭据形态") || !strings.Contains(res.Err, "请移除凭据/私钥") {
		t.Errorf("business credential error: code=%d err=%q", res.Code, res.Err)
	}
	if strings.Contains(res.Err, "fsc_0123456789abcdef0123") {
		t.Errorf("matched business credential leaked")
	}
	// Same governance error in ingest; connector must not be contacted.
	rec := &ingestRecorder{}
	server := newIngestServer(t, rec, nil)
	root := newTestWorkRoot(t, workRootOptions{centerURL: server.URL, localAPIURL: server.URL, servers: []*httptest.Server{server}})
	res = runAgent(t, "", "ingest", "--work-root", root.Root, "--request", reqPath)
	if res.Code != 1 || !strings.Contains(res.Err, "连接器凭据形态") || strings.Contains(res.Err, "fsc_0123456789abcdef0123") {
		t.Errorf("ingest business credential error: code=%d err=%q", res.Code, res.Err)
	}
	if rec.requests != 0 {
		t.Errorf("connector contacted for credential-shaped request")
	}
}

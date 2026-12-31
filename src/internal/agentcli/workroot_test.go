package agentcli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadWorkRootStandaloneAndRelativeCA(t *testing.T) {
	isolateEnv(t)
	root := newTestWorkRoot(t, workRootOptions{relativeCA: true})
	loaded, fail := loadWorkRoot(root.Root)
	if fail != nil {
		t.Fatalf("loadWorkRoot: %v", fail)
	}
	if loaded.Container {
		t.Fatal("standalone root must not be detected as container")
	}
	if loaded.Dir != root.Root {
		t.Errorf("Dir = %q, want %q", loaded.Dir, root.Root)
	}
	if loaded.PAT != testPAT {
		t.Errorf("PAT mismatch")
	}
	if loaded.Config.Credential != testCredential || loaded.Config.ConnectorID == "" {
		t.Errorf("config not loaded: %+v", loaded.Config)
	}
	if loaded.Config.StorageDir != root.StorageDir {
		t.Errorf("storage_dir = %q", loaded.Config.StorageDir)
	}
	// Relative ca_cert_file resolves against the work root.
	if filepath.Clean(loaded.Config.CACertFile) != filepath.Clean(filepath.Join(root.Root, "secrets", "ca.crt")) {
		t.Errorf("relative CA not resolved: %q", loaded.Config.CACertFile)
	}
	if len(loaded.CAPEM) == 0 {
		t.Error("CA PEM not loaded")
	}
}

func TestLoadWorkRootDefaultLocalAPIURL(t *testing.T) {
	isolateEnv(t)
	root := newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) {
		delete(m, "local_api_url")
		m["listen_port"] = 19044
	}})
	loaded, fail := loadWorkRoot(root.Root)
	if fail != nil {
		t.Fatalf("loadWorkRoot: %v", fail)
	}
	if loaded.Config.LocalAPIURL != "https://127.0.0.1:19044" {
		t.Errorf("default local_api_url = %q", loaded.Config.LocalAPIURL)
	}
}

func TestLoadWorkRootAcceptsFullConfig(t *testing.T) {
	isolateEnv(t)
	root := newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) {
		m["mcp_listen_port"] = 19045
		m["external_ip"] = "192.0.2.10"
		m["extra_sans"] = []string{"dns:connector.example.test", "ip:192.0.2.11"}
		m["allowed_origins"] = []string{"https://web.example.test/", "http://127.0.0.1:3000"}
		m["heartbeat_interval_ms"] = 2000
	}})
	loaded, fail := loadWorkRootConfig(root.Root)
	if fail != nil {
		t.Fatalf("loadWorkRootConfig: %v", fail)
	}
	if loaded.Container {
		t.Fatal("full standalone config must not be detected as container")
	}
	cfg := loaded.Config
	if cfg.ConnectorID != "33333333-3333-4333-8333-333333333333" ||
		cfg.Credential != testCredential || cfg.CenterURL != "https://127.0.0.1:19443" ||
		cfg.ListenHost != "127.0.0.1" || cfg.ListenPort != 9044 || cfg.MCPListenPort != 19045 ||
		cfg.ExternalIP != "192.0.2.10" || cfg.HeartbeatIntervalMS != 2000 ||
		!reflect.DeepEqual(cfg.ExtraSANs, []string{"dns:connector.example.test", "ip:192.0.2.11"}) ||
		!reflect.DeepEqual(cfg.AllowedOrigins, []string{"https://web.example.test", "http://127.0.0.1:3000"}) {
		t.Errorf("parsed full config = %+v", cfg)
	}
	if cfg.TLSCertFile != filepath.Join(root.Root, "secrets", "tls.crt") ||
		cfg.TLSKeyFile != filepath.Join(root.Root, "secrets", "tls.key") ||
		cfg.StorageDir != root.StorageDir {
		t.Errorf("resolved paths = %+v", cfg)
	}
}

func TestLoadWorkRootContainerMappingPaths(t *testing.T) {
	isolateEnv(t)
	for _, tc := range []struct {
		name   string
		mutate func(map[string]any)
		check  func(t *testing.T, root string, loaded *workRootConfig)
	}{
		{
			name: "all-data-view",
			mutate: func(m map[string]any) {
				m["ca_cert_file"] = "/data/secrets/ca.crt"
				m["tls_cert_file"] = "/data/secrets/tls.crt"
				m["tls_key_file"] = "/data/secrets/tls.key"
				m["storage_dir"] = "/data/storage"
			},
			check: func(t *testing.T, root string, loaded *workRootConfig) {
				if !loaded.Container {
					t.Fatal("expected container form")
				}
				if loaded.Config.CACertFile != filepath.Join(root, "secrets", "ca.crt") ||
					loaded.Config.TLSCertFile != filepath.Join(root, "secrets", "tls.crt") ||
					loaded.Config.TLSKeyFile != filepath.Join(root, "secrets", "tls.key") ||
					loaded.Config.StorageDir != filepath.Join(root, "storage") {
					t.Errorf("mapped config = %+v", loaded.Config)
				}
			},
		},
		{
			name: "only-storage-data-view-keeps-host-paths",
			mutate: func(m map[string]any) {
				m["ca_cert_file"] = "/host/certs/ca.pem"
				m["tls_cert_file"] = "/host/certs/tls.crt"
				m["tls_key_file"] = "/host/certs/tls.key"
				m["storage_dir"] = "/data/storage"
			},
			check: func(t *testing.T, root string, loaded *workRootConfig) {
				if !loaded.Container {
					t.Fatal("expected container form from storage_dir")
				}
				if loaded.Config.CACertFile != "/host/certs/ca.pem" ||
					loaded.Config.TLSCertFile != "/host/certs/tls.crt" ||
					loaded.Config.TLSKeyFile != "/host/certs/tls.key" ||
					loaded.Config.StorageDir != filepath.Join(root, "storage") {
					t.Errorf("mapped config = %+v", loaded.Config)
				}
			},
		},
		{
			name: "data-root-exact",
			mutate: func(m map[string]any) {
				m["storage_dir"] = "/data"
			},
			check: func(t *testing.T, root string, loaded *workRootConfig) {
				if loaded.Config.StorageDir != root {
					t.Errorf("storage_dir = %q, want root %q", loaded.Config.StorageDir, root)
				}
			},
		},
		{
			name: "standalone-host-paths-not-remapped",
			mutate: func(m map[string]any) {
				m["ca_cert_file"] = "/datafake/ca.pem"
				m["tls_cert_file"] = filepath.Join("/tmp", "tls.crt")
			},
			check: func(t *testing.T, root string, loaded *workRootConfig) {
				if loaded.Container {
					t.Fatal("host paths must not be detected as container")
				}
				if loaded.Config.CACertFile != "/datafake/ca.pem" {
					t.Errorf("host path was remapped: %q", loaded.Config.CACertFile)
				}
			},
		},
		{
			name: "data-traversal-normalized-to-host-path",
			mutate: func(m map[string]any) {
				m["storage_dir"] = "/data/../escape"
			},
			check: func(t *testing.T, root string, loaded *workRootConfig) {
				// config.Parse canonicalizes paths like the connector does, so
				// /data/../escape is no longer a /data view: it is kept as the
				// cleaned host path instead of being mapped into the work root.
				if loaded.Container {
					t.Fatal("cleaned /data/.. path must not be treated as container view")
				}
				if loaded.Config.StorageDir != "/escape" {
					t.Errorf("storage_dir = %q, want cleaned host path /escape", loaded.Config.StorageDir)
				}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := newTestWorkRoot(t, workRootOptions{configMutate: tc.mutate})
			loaded, fail := loadWorkRootConfig(root.Root)
			if fail != nil {
				t.Fatalf("loadWorkRootConfig: %v", fail)
			}
			tc.check(t, root.Root, loaded)
		})
	}
}

func TestLoadWorkRootIgnoresInstallEnvPointerAndEnv(t *testing.T) {
	isolateEnv(t)
	root := newTestWorkRoot(t, workRootOptions{})
	// Decoy install.env next to the work root claiming container form; must not
	// influence detection or data directory mapping.
	parent := filepath.Dir(root.Root)
	writeTestFile(t, filepath.Join(parent, "install.env"),
		[]byte("INSTALL_FORMAT=1\nINSTALL_KIND=container\nCONNECTOR_DATA_DIR=/some/other/data\nHOST_UID=0\nCONNECTOR_UID=1000\n"), 0o644)
	// Decoy current-instance pointer pointing elsewhere.
	cfgDir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "feedstock-connector")
	writeTestFile(t, filepath.Join(cfgDir, "current"), []byte(filepath.Join(t.TempDir(), "other")+"\n"), 0o600)
	// Decoy default install dir.
	writeTestFile(t, filepath.Join(os.Getenv("HOME"), ".local", "share", "feedstock-connector", "data", "connector.json"), []byte("{}"), 0o600)

	loaded, fail := loadWorkRoot(root.Root)
	if fail != nil {
		t.Fatalf("loadWorkRoot must ignore install.env/pointer/env: %v", fail)
	}
	if loaded.Container {
		t.Fatal("install.env must not mark standalone work root as container")
	}
	if loaded.Dir != root.Root {
		t.Errorf("work root changed: %q", loaded.Dir)
	}
	if loaded.PAT != testPAT {
		t.Errorf("PAT not read from work root")
	}
}

func TestLoadWorkRootFailuresAreGeneric(t *testing.T) {
	isolateEnv(t)
	badConfigRaw := []byte("{not json")
	badPAT := "bad pat token"
	emptyPAT := "   \n"

	cases := []struct {
		name  string
		build func(t *testing.T) string
	}{
		{"missing root", func(t *testing.T) string { return filepath.Join(t.TempDir(), "missing") }},
		{"root is file", func(t *testing.T) string {
			p := filepath.Join(t.TempDir(), "file")
			writeTestFile(t, p, []byte("x"), 0o600)
			return p
		}},
		{"filesystem root", func(t *testing.T) string { return string(filepath.Separator) }},
		{"missing config", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{omitConfig: true}).Root
		}},
		{"invalid config json", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configRaw: badConfigRaw}).Root
		}},
		{"missing required field", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { delete(m, "connector_id") }}).Root
		}},
		{"missing software_version", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["software_version"] = "" }}).Root
		}},
		{"invalid listen_port", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["listen_port"] = 70000 }}).Root
		}},
		{"non-https center", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["center_url"] = "http://127.0.0.1:19443" }}).Root
		}},
		{"center with userinfo", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["center_url"] = "https://user:pw@127.0.0.1:19443" }}).Root
		}},
		{"non-https local api", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["local_api_url"] = "http://127.0.0.1:19444" }}).Root
		}},
		{"unknown config field", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["unknown_field"] = "secret-marker" }}).Root
		}},
		{"bad connector_id", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["connector_id"] = "not-a-uuid" }}).Root
		}},
		{"bad credential", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["credential"] = "not-a-connector-credential" }}).Root
		}},
		{"non-https public fetch origin", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["public_fetch_origin"] = "http://127.0.0.1:19444" }}).Root
		}},
		{"public fetch origin with path", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["public_fetch_origin"] = "https://127.0.0.1:19444/path" }}).Root
		}},
		{"invalid allowed origin", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["allowed_origins"] = []string{"https://example.test/path"} }}).Root
		}},
		{"missing tls_cert_file", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { delete(m, "tls_cert_file") }}).Root
		}},
		{"missing tls_key_file", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { delete(m, "tls_key_file") }}).Root
		}},
		{"empty ca_cert_file", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["ca_cert_file"] = "" }}).Root
		}},
		{"mcp listen port equals listen port", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["mcp_listen_port"] = 9044 }}).Root
		}},
		{"invalid mcp listen port", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["mcp_listen_port"] = 70000 }}).Root
		}},
		{"missing PAT", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{omitPAT: true}).Root
		}},
		{"empty PAT", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{patContent: &emptyPAT}).Root
		}},
		{"invalid PAT", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{patContent: &badPAT}).Root
		}},
		{"unreadable CA", func(t *testing.T) string {
			return newTestWorkRoot(t, workRootOptions{configMutate: func(m map[string]any) { m["ca_cert_file"] = "secrets/missing-ca.crt" }}).Root
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := tc.build(t)
			_, fail := loadWorkRoot(root)
			if fail == nil {
				t.Fatal("expected failure")
			}
			if fail.Exit != 2 || !strings.Contains(fail.Message, "当前实例不可用") {
				t.Errorf("failure = %+v, want generic exit 2 instance error", fail)
			}
			for _, leak := range []string{root, "connector.json", "secrets", "ca_cert_file", "missing-ca", testPAT, "bad pat", "install.env", "PAT", "secret-marker", "not-a-uuid", "not-a-connector-credential"} {
				if leak == string(filepath.Separator) {
					continue
				}
				if leak != "" && strings.Contains(fail.Message+fail.NextStep, leak) {
					t.Errorf("failure leaks %q: %+v", leak, fail)
				}
			}
		})
	}
}

func TestValidateWorkRootIsConfigOnly(t *testing.T) {
	isolateEnv(t)
	// A container-form work root whose PAT and CA are missing still detects the
	// /data view for validate (config-only; no credentials read).
	root := newTestWorkRoot(t, workRootOptions{
		omitPAT: true,
		configMutate: func(m map[string]any) {
			m["storage_dir"] = "/data/storage"
		},
	})
	cfg, fail := loadWorkRootConfig(root.Root)
	if fail != nil {
		t.Fatalf("loadWorkRootConfig: %v", fail)
	}
	if !cfg.Container || cfg.Dir != root.Root {
		t.Errorf("config-only load: %+v", cfg)
	}
	if _, fail := loadWorkRoot(root.Root); fail == nil {
		t.Fatal("full load must require PAT")
	}
}

func TestMapContainerDataPath(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	cases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{raw: "", want: "", ok: true},
		{raw: "/data", want: dataDir, ok: true},
		{raw: "/data/secrets/ca.crt", want: filepath.Join(dataDir, "secrets", "ca.crt"), ok: true},
		{raw: filepath.Join(dataDir, "ca.pem"), want: filepath.Join(dataDir, "ca.pem"), ok: true},
		{raw: "secrets/ca.crt", want: "secrets/ca.crt", ok: true},
		{raw: "/data/../etc/passwd", ok: false},
	}
	for _, tc := range cases {
		got, err := mapContainerDataPath(dataDir, tc.raw)
		if tc.ok {
			if err != nil || got != tc.want {
				t.Errorf("mapContainerDataPath(%q)=%q,%v want %q", tc.raw, got, err, tc.want)
			}
			continue
		}
		if err == nil {
			t.Errorf("mapContainerDataPath(%q) expected error, got %q", tc.raw, got)
		}
	}
}

func TestNormalizePATToken(t *testing.T) {
	valid := strings.Repeat("a", 4096)
	cases := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "trims", raw: "  pat_token \n", want: "pat_token"},
		{name: "empty", raw: "   \n", wantErr: true},
		{name: "internal-space", raw: "pat token", wantErr: true},
		{name: "control", raw: "pat\x00token", wantErr: true},
		{name: "too-long", raw: valid + "a", wantErr: true},
		{name: "max-length", raw: valid, want: valid},
		{name: "invalid-utf8", raw: string([]byte{0xff, 0xfe}), wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizePATToken(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				if strings.Contains(err.Error(), tc.raw) && tc.raw != "" {
					t.Fatalf("error leaked token: %v", err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got=%q err=%v want %q", got, err, tc.want)
			}
		})
	}
}

func TestRelativeWorkRootResolvesAgainstCwd(t *testing.T) {
	isolateEnv(t)
	root := newTestWorkRoot(t, workRootOptions{relativeCA: true})
	parent := filepath.Dir(root.Root)
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(parent); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWD) })
	loaded, fail := loadWorkRoot(filepath.Base(root.Root))
	if fail != nil {
		t.Fatalf("relative work root: %v", fail)
	}
	if loaded.Dir != root.Root {
		t.Errorf("relative work root resolved to %q, want %q", loaded.Dir, root.Root)
	}
}

func TestUnreadableWorkRootFilesFailGenerically(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission-bit assertions are not meaningful as root")
	}
	isolateEnv(t)
	fx := newDownloadFixture(t, []byte("x"))

	t.Run("unreadable config", func(t *testing.T) {
		root := fx.workRoot(t, workRootOptions{})
		if err := os.Chmod(root.ConfigPath, 0); err != nil {
			t.Fatal(err)
		}
		_, fail := loadWorkRoot(root.Root)
		if fail == nil || fail.Exit != 2 || !strings.Contains(fail.Message, "当前实例不可用") {
			t.Fatalf("unreadable config: %+v", fail)
		}
	})

	t.Run("unreadable PAT", func(t *testing.T) {
		root := fx.workRoot(t, workRootOptions{})
		if err := os.Chmod(root.PATPath, 0); err != nil {
			t.Fatal(err)
		}
		_, fail := loadWorkRoot(root.Root)
		if fail == nil || fail.Exit != 2 || !strings.Contains(fail.Message, "当前实例不可用") {
			t.Fatalf("unreadable PAT: %+v", fail)
		}
	})

	t.Run("unreadable CA", func(t *testing.T) {
		root := fx.workRoot(t, workRootOptions{})
		if err := os.Chmod(root.CAPath, 0); err != nil {
			t.Fatal(err)
		}
		_, fail := loadWorkRoot(root.Root)
		if fail == nil || fail.Exit != 2 || !strings.Contains(fail.Message, "当前实例不可用") {
			t.Fatalf("unreadable CA: %+v", fail)
		}
	})
}

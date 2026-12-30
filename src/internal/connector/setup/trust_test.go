package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetectSystemTrustTarget(t *testing.T) {
	ca := newTestCA(t)
	cases := []struct {
		distro     string
		wantLabel  string
		wantUpdate string
		wantAnchor string
	}{
		{"ubuntu", "Debian/Ubuntu", "update-ca-certificates", "/usr/local/share/ca-certificates/feedstock-connector-ca.crt"},
		{"fedora", "RHEL/Fedora", "update-ca-trust extract", "/etc/pki/ca-trust/source/anchors/feedstock-connector-ca.crt"},
		{"suse", "SUSE", "update-ca-certificates", "/etc/pki/trust/anchors/feedstock-connector-ca.crt"},
		{"arch", "Arch", "trust extract-compat", "/etc/ca-certificates/trust-source/anchors/feedstock-connector-ca.crt"},
		{"alpine", "Alpine", "update-ca-certificates", "/usr/local/share/ca-certificates/feedstock-connector-ca.crt"},
	}
	for _, tc := range cases {
		t.Run(tc.distro, func(t *testing.T) {
			fixture := newTrustFixture(t, tc.distro, ca.certPEM)
			env := &trustEnv{
				platform: "linux", rootPrefix: fixture.root,
				pathExists: func(path string) bool { _, err := os.Stat(path); return err == nil },
				readFile:   os.ReadFile,
				run:        func(string, []string, bool) CommandResult { return CommandResult{Status: 0} },
			}
			target := detectSystemTrustTarget(env, "/tmp/ca.crt")
			if !target.Supported || target.Label != tc.wantLabel {
				t.Fatalf("target = %+v", target)
			}
			if target.Anchor != fixture.root+tc.wantAnchor {
				t.Fatalf("anchor = %q, want %q", target.Anchor, fixture.root+tc.wantAnchor)
			}
			if got := strings.Join(target.UpdateCommand, " "); got != tc.wantUpdate {
				t.Fatalf("update = %q, want %q", got, tc.wantUpdate)
			}
			if !strings.Contains(target.Manual, "sudo install -m 0644") || !strings.Contains(target.Manual, tc.wantAnchor) {
				t.Fatalf("manual = %q", target.Manual)
			}
		})
	}

	t.Run("unknown distro unsupported", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "etc", "os-release"), "ID=customos\n", 0o644)
		env := &trustEnv{
			platform: "linux", rootPrefix: root,
			pathExists: func(path string) bool { _, err := os.Stat(path); return err == nil },
			readFile:   os.ReadFile,
			run:        func(string, []string, bool) CommandResult { return CommandResult{Status: 0} },
		}
		target := detectSystemTrustTarget(env, "/tmp/ca.crt")
		if target.Supported || !strings.Contains(target.Label, "未知") {
			t.Fatalf("unknown distro target = %+v", target)
		}
	})

	t.Run("windows target", func(t *testing.T) {
		env := &trustEnv{platform: "windows", elevated: false}
		target := detectSystemTrustTarget(env, "/tmp/ca.crt")
		if target.Store != `CurrentUser\Root` || !strings.Contains(target.Manual, "certutil -user -addstore Root") {
			t.Fatalf("non-elevated windows target = %+v", target)
		}
		env.elevated = true
		target = detectSystemTrustTarget(env, "/tmp/ca.crt")
		if target.Store != `LocalMachine\Root` || !strings.Contains(target.Manual, "certutil -addstore Root") {
			t.Fatalf("elevated windows target = %+v", target)
		}
	})

	t.Run("other platforms unsupported with manual command", func(t *testing.T) {
		for _, platform := range []string{"darwin", "freebsd"} {
			env := &trustEnv{platform: platform}
			target := detectSystemTrustTarget(env, "/tmp/ca.crt")
			if target.Supported || target.Manual == "" {
				t.Fatalf("platform %s target = %+v", platform, target)
			}
		}
	})
}

func TestInspectSystemTrust(t *testing.T) {
	ca := newTestCA(t)
	otherCA := newTestCA(t)
	envFor := func(fixture *trustFixture) *trustEnv {
		return &trustEnv{
			platform: "linux", rootPrefix: fixture.root,
			pathExists: func(path string) bool { _, err := os.Stat(path); return err == nil },
			readFile:   os.ReadFile,
			run:        func(string, []string, bool) CommandResult { return CommandResult{Status: 0} },
		}
	}

	t.Run("trusted bundle", func(t *testing.T) {
		fixture := newTrustFixture(t, "ubuntu", ca.certPEM)
		insp := inspectSystemTrust(envFor(fixture), "/tmp/ca.crt", ca.certPEM)
		if insp.Status != "trusted" || insp.Store != fixture.anchor {
			t.Fatalf("inspection = %+v", insp)
		}
	})

	t.Run("untrusted bundle", func(t *testing.T) {
		fixture := newTrustFixture(t, "ubuntu", otherCA.certPEM)
		insp := inspectSystemTrust(envFor(fixture), "/tmp/ca.crt", ca.certPEM)
		if insp.Status != "untrusted" {
			t.Fatalf("inspection = %+v", insp)
		}
	})

	t.Run("anchor fallback when bundle missing", func(t *testing.T) {
		fixture := newTrustFixture(t, "ubuntu", otherCA.certPEM)
		if err := os.Remove(fixture.bundle); err != nil {
			t.Fatalf("remove bundle: %v", err)
		}
		writeFile(t, fixture.anchor, ca.certPEM, 0o644)
		insp := inspectSystemTrust(envFor(fixture), "/tmp/ca.crt", ca.certPEM)
		if insp.Status != "trusted" || !strings.Contains(insp.Detail, "锚文件") {
			t.Fatalf("inspection = %+v", insp)
		}
	})

	t.Run("missing and invalid CA", func(t *testing.T) {
		fixture := newTrustFixture(t, "ubuntu", ca.certPEM)
		insp := inspectSystemTrust(envFor(fixture), "/nonexistent/ca.crt", "")
		if insp.Status != "ca_missing" {
			t.Fatalf("missing CA inspection = %+v", insp)
		}
		bad := filepath.Join(t.TempDir(), "bad.crt")
		writeFile(t, bad, "not a cert\n", 0o600)
		insp = inspectSystemTrust(envFor(fixture), bad, "")
		if insp.Status != "ca_missing" || !strings.Contains(insp.Detail, "无效") {
			t.Fatalf("invalid CA inspection = %+v", insp)
		}
	})

	t.Run("windows stores", func(t *testing.T) {
		state := &fakeTrustState{winStore: "CurrentUser"}
		env := &trustEnv{platform: "windows", elevated: false, run: state.run}
		insp := inspectSystemTrust(env, "/tmp/ca.crt", ca.certPEM)
		if insp.Status != "trusted" || insp.Store != `CurrentUser\Root` {
			t.Fatalf("CurrentUser inspection = %+v", insp)
		}
		state.winStore = "LocalMachine"
		insp = inspectSystemTrust(env, "/tmp/ca.crt", ca.certPEM)
		if insp.Status != "trusted" || insp.Store != `LocalMachine\Root` {
			t.Fatalf("LocalMachine inspection = %+v", insp)
		}
		state.winStore = "none"
		insp = inspectSystemTrust(env, "/tmp/ca.crt", ca.certPEM)
		if insp.Status != "untrusted" {
			t.Fatalf("untrusted windows inspection = %+v", insp)
		}
	})
}

func TestInstallSystemTrust(t *testing.T) {
	ca := newTestCA(t)
	otherCA := newTestCA(t)
	envFor := func(fixture *trustFixture, state *fakeTrustState, elevated bool) *trustEnv {
		return &trustEnv{
			platform: "linux", elevated: elevated, rootPrefix: fixture.root,
			pathExists: func(path string) bool { _, err := os.Stat(path); return err == nil },
			readFile:   os.ReadFile,
			run:        state.run,
		}
	}

	t.Run("elevated runs install and update without sudo", func(t *testing.T) {
		fixture := newTrustFixture(t, "ubuntu", otherCA.certPEM)
		state := &fakeTrustState{fixture: fixture}
		caFile := filepath.Join(t.TempDir(), "ca.crt")
		writeFile(t, caFile, ca.certPEM, 0o600)
		result := installSystemTrust(envFor(fixture, state, true), caFile, false)
		if !result.Installed || result.Already {
			t.Fatalf("result = %+v", result)
		}
		if len(state.commands) != 2 || !strings.HasPrefix(state.commands[0], "install -m 0644 -- ") || state.commands[1] != "update-ca-certificates" {
			t.Fatalf("commands = %v", state.commands)
		}
	})

	t.Run("non-root without password uses sudo -n", func(t *testing.T) {
		fixture := newTrustFixture(t, "ubuntu", otherCA.certPEM)
		state := &fakeTrustState{sudoOK: true, fixture: fixture}
		caFile := filepath.Join(t.TempDir(), "ca.crt")
		writeFile(t, caFile, ca.certPEM, 0o600)
		result := installSystemTrust(envFor(fixture, state, false), caFile, false)
		if !result.Installed {
			t.Fatalf("result = %+v", result)
		}
		if !strings.HasPrefix(state.commands[0], "sudo -n install") {
			t.Fatalf("commands = %v", state.commands)
		}
	})

	t.Run("allowPassword uses interactive sudo", func(t *testing.T) {
		fixture := newTrustFixture(t, "ubuntu", otherCA.certPEM)
		state := &fakeTrustState{sudoOK: true, fixture: fixture}
		caFile := filepath.Join(t.TempDir(), "ca.crt")
		writeFile(t, caFile, ca.certPEM, 0o600)
		result := installSystemTrust(envFor(fixture, state, false), caFile, true)
		if !result.Installed {
			t.Fatalf("result = %+v", result)
		}
		if !strings.HasPrefix(state.commands[0], "sudo install") || strings.HasPrefix(state.commands[0], "sudo -n ") {
			t.Fatalf("commands = %v", state.commands)
		}
	})

	t.Run("missing anchor directory is reported honestly", func(t *testing.T) {
		fixture := newTrustFixture(t, "ubuntu", otherCA.certPEM)
		if err := os.RemoveAll(fixture.anchorDir); err != nil {
			t.Fatalf("remove anchor dir: %v", err)
		}
		state := &fakeTrustState{sudoOK: true, fixture: fixture}
		caFile := filepath.Join(t.TempDir(), "ca.crt")
		writeFile(t, caFile, ca.certPEM, 0o600)
		result := installSystemTrust(envFor(fixture, state, true), caFile, false)
		if result.Installed || !strings.Contains(result.Message, "锚目录不存在") || result.Manual == "" {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("update failure reports anchor written", func(t *testing.T) {
		fixture := newTrustFixture(t, "ubuntu", otherCA.certPEM)
		state := &fakeTrustState{sudoOK: true, fixture: fixture, updateFail: true}
		caFile := filepath.Join(t.TempDir(), "ca.crt")
		writeFile(t, caFile, ca.certPEM, 0o600)
		result := installSystemTrust(envFor(fixture, state, true), caFile, false)
		if result.Installed || !strings.Contains(result.Message, "更新系统信任库失败") || !strings.Contains(result.Message, "锚文件已写入") {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("unsupported platform", func(t *testing.T) {
		state := &fakeTrustState{}
		caFile := filepath.Join(t.TempDir(), "ca.crt")
		writeFile(t, caFile, ca.certPEM, 0o600)
		env := &trustEnv{
			platform: "darwin", run: state.run,
			pathExists: func(path string) bool { _, err := os.Stat(path); return err == nil },
			readFile:   os.ReadFile,
		}
		result := installSystemTrust(env, caFile, false)
		if result.Installed || !strings.Contains(result.Message, "不支持自动安装") || result.Manual == "" {
			t.Fatalf("result = %+v", result)
		}
	})
}

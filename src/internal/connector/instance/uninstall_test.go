package instance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeMarkerCLI(t *testing.T, path string) {
	t.Helper()
	writeTestFile(t, path, "#!/bin/sh\n# feedstock-connector-managed: v1\necho fake-global-cli\n", 0o755)
}

func writeVersionCLI(t *testing.T, path, name string) {
	t.Helper()
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"" + name + " 1.2.3\"; exit 0; fi\necho fake\n"
	writeTestFile(t, path, script, 0o755)
}

func writeUnmanagedCLI(t *testing.T, path string) {
	t.Helper()
	writeTestFile(t, path, "#!/bin/sh\necho someone-elses-cli\n", 0o755)
}

func uninstallEnv(t *testing.T, home string, extra ...string) Options {
	t.Helper()
	return Options{Env: baseTestEnv(t, home, extra...)}
}

func TestUninstallKeepsDataAndRemovesOwnedArtifacts(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	writeMarkerCLI(t, fixture.CLI)
	toolDir := filepath.Dir(fixture.CLI)
	writeVersionCLI(t, filepath.Join(toolDir, "feedstock-connector-agent"), "feedstock-connector-agent")
	writeVersionCLI(t, filepath.Join(toolDir, "feedstock-connector-download"), "feedstock-connector-download")
	writeVersionCLI(t, filepath.Join(toolDir, "feedstock-connector-ingest"), "feedstock-connector-ingest")
	writeTestFile(t, filepath.Join(fixture.DataDir, ".download-tmp", "old-task", "file.bin"), "old\n", 0o600)
	writeTestFile(t, filepath.Join(fixture.DataDir, ".ingest-tmp", "old-task", ".owner-pid"), "999999\n", 0o600)
	writeTestFile(t, filepath.Join(fixture.DataDir, "storage", "keep.txt"), "keep-data\n", 0o600)
	writeTestFile(t, filepath.Join(fixture.Dir, "skills", "old", "SKILL.md"), "old\n", 0o644)
	writeTestFile(t, filepath.Join(fixture.Dir, "connector.env"), "X=1\n", 0o600)
	writeTestFile(t, filepath.Join(fixture.Dir, "install-info.txt"), "info\n", 0o644)
	opts := uninstallEnv(t, home)
	if res := runCLIWith(t, opts, "use", fixture.Dir); res.Code != 0 {
		t.Fatalf("use failed: %s", res.Err)
	}
	ptr := filepath.Join(home, ".config", "feedstock-connector", "current")

	res := runCLIWith(t, opts, "uninstall", "--yes")
	if res.Code != 0 {
		t.Fatalf("uninstall --yes: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	for _, want := range []string{"卸载完成", "已移除全局 CLI", "已移除 agent 工具", "已清理旧 agent 工具残留", "已移除当前实例指针", "数据目录已保留"} {
		if !strings.Contains(res.Out, want) {
			t.Errorf("uninstall output missing %q:\n%s", want, res.Out)
		}
	}
	for _, gone := range []string{
		filepath.Join(fixture.Dir, "app"), fixture.Control, filepath.Join(fixture.Dir, "connector-ca-trust.sh"),
		fixture.EnvPath, filepath.Join(fixture.Dir, "install-info.txt"), filepath.Join(fixture.Dir, "connector.env"),
		filepath.Join(fixture.Dir, "skills"), fixture.LogDir, filepath.Join(fixture.Dir, ".run"),
		fixture.CLI, filepath.Join(toolDir, "feedstock-connector-agent"),
		filepath.Join(toolDir, "feedstock-connector-download"), filepath.Join(toolDir, "feedstock-connector-ingest"),
		filepath.Join(fixture.DataDir, ".download-tmp"), filepath.Join(fixture.DataDir, ".ingest-tmp"),
		ptr,
	} {
		if _, err := os.Lstat(gone); err == nil {
			t.Errorf("path should be removed: %s", gone)
		}
	}
	if _, err := os.Stat(filepath.Join(fixture.DataDir, "storage", "keep.txt")); err != nil {
		t.Errorf("data not preserved: %v", err)
	}
	if _, err := os.Stat(fixture.PATFile); err != nil {
		t.Errorf("PAT not preserved: %v", err)
	}
	for _, secret := range []string{"fspat_test_pat_0123456789", "fsc_test_credential_0123456789"} {
		if strings.Contains(res.Out+res.Err, secret) {
			t.Errorf("uninstall leaked secret")
		}
	}
}

func TestUninstallPurgeData(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	opts := uninstallEnv(t, home)
	res := runCLIWith(t, opts, "--home", fixture.Dir, "uninstall", "--purge-data", "--yes")
	if res.Code != 0 || !strings.Contains(res.Out, "数据目录已删除") || !strings.Contains(res.Out, "卸载完成") {
		t.Fatalf("purge uninstall: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if _, err := os.Lstat(fixture.Dir); err == nil {
		t.Errorf("install dir should be removed after purge")
	}
}

func TestUninstallNonInteractiveRequiresYes(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	writeMarkerCLI(t, fixture.CLI)
	if res := runCLIWith(t, uninstallEnv(t, home), "use", fixture.Dir); res.Code != 0 {
		t.Fatalf("use failed")
	}
	res := runCLIWith(t, uninstallEnv(t, home), "uninstall")
	if res.Code != 2 || !strings.Contains(res.Err, "--yes") {
		t.Fatalf("non-interactive uninstall: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if _, err := os.Stat(fixture.Control); err != nil {
		t.Errorf("refused uninstall modified install: %v", err)
	}
	if _, err := os.Stat(fixture.CLI); err != nil {
		t.Errorf("refused uninstall removed CLI: %v", err)
	}
	if _, err := os.Stat(fixture.DataDir); err != nil {
		t.Errorf("refused uninstall removed data: %v", err)
	}
}

func TestUninstallInteractivePrompts(t *testing.T) {
	tty := true
	runInteractive := func(t *testing.T, input string, extra ...string) (runResult, *installFixture, string) {
		t.Helper()
		home := t.TempDir()
		fixture := newInstall(t, installSpec{})
		opts := Options{Env: baseTestEnv(t, home), IO: IO{Stdin: strings.NewReader(input)}, StdinIsTTY: &tty}
		args := append([]string{"--home", fixture.Dir, "uninstall"}, extra...)
		return runCLIWith(t, opts, args...), fixture, home
	}

	// Default answer no cancels everything.
	res, fixture, _ := runInteractive(t, "n\n")
	if res.Code != 0 || !strings.Contains(res.Out, "已取消") {
		t.Fatalf("interactive no: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if _, err := os.Stat(fixture.Control); err != nil {
		t.Errorf("cancel removed control entry")
	}
	if _, err := os.Stat(fixture.DataDir); err != nil {
		t.Errorf("cancel removed data")
	}

	// yes then empty answer: keep data.
	res, fixture, _ = runInteractive(t, "y\n\n")
	if res.Code != 0 || !strings.Contains(res.Out, "清除数据目录") || !strings.Contains(res.Out, "清除数据目录？[y/N]（默认保留）") || !strings.Contains(res.Out, "卸载完成") {
		t.Fatalf("interactive yes default keep: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if _, err := os.Stat(filepath.Join(fixture.DataDir, "storage")); err != nil {
		t.Errorf("interactive default keep removed data: %v", err)
	}
	if _, err := os.Stat(fixture.Control); err == nil {
		t.Errorf("interactive yes did not remove control entry")
	}

	// yes + yes purges data.
	res, fixture, _ = runInteractive(t, "y\ny\n")
	if res.Code != 0 || !strings.Contains(res.Out, "数据目录已删除") {
		t.Fatalf("interactive purge: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if _, err := os.Lstat(fixture.Dir); err == nil {
		t.Errorf("interactive purge left install dir")
	}

	// --purge-data in interactive mode still asks; no keeps data.
	res, fixture, _ = runInteractive(t, "y\nn\n", "--purge-data")
	if res.Code != 0 || !strings.Contains(res.Out, "清除数据目录") || !strings.Contains(res.Out, "卸载完成") {
		t.Fatalf("interactive --purge-data no: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if _, err := os.Stat(filepath.Join(fixture.DataDir, "storage")); err != nil {
		t.Errorf("interactive --purge-data no removed data: %v", err)
	}
}

func TestUninstallPointerStatesAndCLIOwnership(t *testing.T) {
	// Pointer points to another install: keep CLI and pointer.
	t.Run("pointer other", func(t *testing.T) {
		home := t.TempDir()
		fixture := newInstall(t, installSpec{})
		other := newInstall(t, installSpec{})
		writeMarkerCLI(t, fixture.CLI)
		opts := uninstallEnv(t, home)
		if res := runCLIWith(t, opts, "use", other.Dir); res.Code != 0 {
			t.Fatalf("use other failed: %s", res.Err)
		}
		res := runCLIWith(t, opts, "--home", fixture.Dir, "uninstall", "--yes")
		if res.Code != 0 || !strings.Contains(res.Out+res.Err, "其他安装") {
			t.Fatalf("pointer other: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		if _, err := os.Stat(fixture.CLI); err != nil {
			t.Errorf("pointer other removed CLI")
		}
		ptr := filepath.Join(home, ".config", "feedstock-connector", "current")
		raw, _ := os.ReadFile(ptr)
		if string(raw) != other.Dir+"\n" {
			t.Errorf("pointer other changed pointer: %q", raw)
		}
		if _, err := os.Stat(fixture.DataDir); err != nil {
			t.Errorf("pointer other removed data")
		}
	})

	// Missing pointer: keep CLI and warn.
	t.Run("pointer missing", func(t *testing.T) {
		home := t.TempDir()
		fixture := newInstall(t, installSpec{})
		writeMarkerCLI(t, fixture.CLI)
		res := runCLIWith(t, uninstallEnv(t, home), "--home", fixture.Dir, "uninstall", "--yes")
		if res.Code != 0 {
			t.Fatalf("pointer missing: code=%d err=%q", res.Code, res.Err)
		}
		combined := res.Out + res.Err
		for _, want := range []string{"指针缺失", "保留全局 CLI", "下一步"} {
			if !strings.Contains(combined, want) {
				t.Errorf("pointer missing output missing %q:\n%s", want, combined)
			}
		}
		if _, err := os.Stat(fixture.CLI); err != nil {
			t.Errorf("pointer missing removed CLI")
		}
	})

	// Non-marker, non-version CLI is never removed.
	t.Run("unmanaged CLI kept", func(t *testing.T) {
		home := t.TempDir()
		fixture := newInstall(t, installSpec{})
		writeUnmanagedCLI(t, fixture.CLI)
		opts := uninstallEnv(t, home)
		if res := runCLIWith(t, opts, "use", fixture.Dir); res.Code != 0 {
			t.Fatalf("use failed")
		}
		res := runCLIWith(t, opts, "--home", fixture.Dir, "uninstall", "--yes")
		if res.Code != 0 || !strings.Contains(res.Out, "保留非本项目生成的全局 CLI") {
			t.Fatalf("unmanaged CLI: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		if _, err := os.Stat(fixture.CLI); err != nil {
			t.Errorf("unmanaged CLI was removed")
		}
		ptr := filepath.Join(home, ".config", "feedstock-connector", "current")
		if _, err := os.Lstat(ptr); !os.IsNotExist(err) {
			t.Errorf("self pointer was not removed with unmanaged CLI")
		}
	})

	// Target Go CLI identified by --version (no text marker).
	t.Run("version-owned CLI", func(t *testing.T) {
		home := t.TempDir()
		fixture := newInstall(t, installSpec{})
		writeVersionCLI(t, fixture.CLI, "feedstock-connector")
		toolDir := filepath.Dir(fixture.CLI)
		writeVersionCLI(t, filepath.Join(toolDir, "feedstock-connector-agent"), "feedstock-connector-agent")
		writeVersionCLI(t, filepath.Join(toolDir, "feedstock-connector-download"), "feedstock-connector-download")
		writeVersionCLI(t, filepath.Join(toolDir, "feedstock-connector-ingest"), "feedstock-connector-ingest")
		opts := uninstallEnv(t, home)
		if res := runCLIWith(t, opts, "use", fixture.Dir); res.Code != 0 {
			t.Fatalf("use failed")
		}
		res := runCLIWith(t, opts, "--home", fixture.Dir, "uninstall", "--yes")
		if res.Code != 0 || !strings.Contains(res.Out, "已移除全局 CLI") {
			t.Fatalf("version-owned CLI: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		for _, p := range []string{fixture.CLI, filepath.Join(toolDir, "feedstock-connector-agent"), filepath.Join(toolDir, "feedstock-connector-download"), filepath.Join(toolDir, "feedstock-connector-ingest")} {
			if _, err := os.Lstat(p); err == nil {
				t.Errorf("version-owned artifact not removed: %s", p)
			}
		}
	})

	// Missing GLOBAL_CLI_PATH probes the per-user default location.
	t.Run("default CLI probe", func(t *testing.T) {
		home := t.TempDir()
		fixture := newInstall(t, installSpec{})
		rawEnv, _ := os.ReadFile(fixture.EnvPath)
		writeTestFile(t, fixture.EnvPath, strings.ReplaceAll(string(rawEnv), "GLOBAL_CLI_PATH="+fixture.CLI+"\n", ""), 0o644)
		defaultCLI := filepath.Join(home, ".local", "bin", "feedstock-connector")
		writeMarkerCLI(t, defaultCLI)
		opts := uninstallEnv(t, home)
		if res := runCLIWith(t, opts, "use", fixture.Dir); res.Code != 0 {
			t.Fatalf("use failed")
		}
		res := runCLIWith(t, opts, "--home", fixture.Dir, "uninstall", "--yes")
		if res.Code != 0 {
			t.Fatalf("default probe uninstall: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		if _, err := os.Lstat(defaultCLI); !os.IsNotExist(err) {
			t.Errorf("default CLI probe did not remove marker-owned CLI")
		}
	})

	// Legacy agent tools are still cleaned when the main CLI binary is missing.
	t.Run("legacy tools cleaned without main CLI", func(t *testing.T) {
		home := t.TempDir()
		fixture := newInstall(t, installSpec{})
		toolDir := filepath.Dir(fixture.CLI)
		writeVersionCLI(t, filepath.Join(toolDir, "feedstock-connector-download"), "feedstock-connector-download")
		writeVersionCLI(t, filepath.Join(toolDir, "feedstock-connector-ingest"), "feedstock-connector-ingest")
		opts := uninstallEnv(t, home)
		if res := runCLIWith(t, opts, "use", fixture.Dir); res.Code != 0 {
			t.Fatalf("use failed: %s", res.Err)
		}
		res := runCLIWith(t, opts, "--home", fixture.Dir, "uninstall", "--yes")
		if res.Code != 0 || !strings.Contains(res.Out, "已清理旧 agent 工具残留") {
			t.Fatalf("legacy cleanup without CLI: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		for _, p := range []string{filepath.Join(toolDir, "feedstock-connector-download"), filepath.Join(toolDir, "feedstock-connector-ingest")} {
			if _, err := os.Lstat(p); !os.IsNotExist(err) {
				t.Errorf("legacy agent tool not removed without main CLI: %s", p)
			}
		}
		if _, err := os.Stat(fixture.DataDir); err != nil {
			t.Errorf("data not preserved: %v", err)
		}
	})

	// Agent tool not owned by this project is preserved.
	t.Run("unowned agent tool kept", func(t *testing.T) {
		home := t.TempDir()
		fixture := newInstall(t, installSpec{})
		writeMarkerCLI(t, fixture.CLI)
		toolDir := filepath.Dir(fixture.CLI)
		writeVersionCLI(t, filepath.Join(toolDir, "feedstock-connector-download"), "some-other-tool")
		opts := uninstallEnv(t, home)
		if res := runCLIWith(t, opts, "use", fixture.Dir); res.Code != 0 {
			t.Fatalf("use failed")
		}
		res := runCLIWith(t, opts, "--home", fixture.Dir, "uninstall", "--yes")
		if res.Code != 0 || !strings.Contains(res.Out, "保留非本项目生成的 agent 工具") {
			t.Fatalf("unowned tool: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		if _, err := os.Stat(filepath.Join(toolDir, "feedstock-connector-download")); err != nil {
			t.Errorf("unowned agent tool was removed")
		}
	})
}

func TestUninstallSafetyGuards(t *testing.T) {
	// External data dir purge refused before any change.
	t.Run("external data dir", func(t *testing.T) {
		home := t.TempDir()
		fixture := newInstall(t, installSpec{})
		outside := filepath.Join(t.TempDir(), "outside-data")
		writeTestFile(t, filepath.Join(outside, "keep.txt"), "outside\n", 0o600)
		rawEnv, _ := os.ReadFile(fixture.EnvPath)
		writeTestFile(t, fixture.EnvPath, strings.ReplaceAll(string(rawEnv), "CONNECTOR_DATA_DIR="+fixture.DataDir, "DATA_DIR="+outside), 0o644)
		res := runCLIWith(t, uninstallEnv(t, home), "--home", fixture.Dir, "uninstall", "--purge-data", "--yes")
		if res.Code != 2 || !strings.Contains(res.Err, "安装目录") {
			t.Fatalf("external data purge: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		if _, err := os.Stat(filepath.Join(outside, "keep.txt")); err != nil {
			t.Errorf("external data was deleted")
		}
		if _, err := os.Stat(fixture.Control); err != nil {
			t.Errorf("refused purge modified install")
		}
	})

	// Symlinked app/ pointing outside: unlink only, never follow.
	t.Run("symlinked app", func(t *testing.T) {
		home := t.TempDir()
		fixture := newInstall(t, installSpec{})
		outsideApp := filepath.Join(t.TempDir(), "outside-app")
		writeTestFile(t, filepath.Join(outsideApp, "precious.txt"), "precious\n", 0o600)
		if err := os.RemoveAll(filepath.Join(fixture.Dir, "app")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideApp, filepath.Join(fixture.Dir, "app")); err != nil {
			t.Fatal(err)
		}
		res := runCLIWith(t, uninstallEnv(t, home), "--home", fixture.Dir, "uninstall", "--yes")
		if res.Code != 0 {
			t.Fatalf("symlink app uninstall: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		if _, err := os.Stat(filepath.Join(outsideApp, "precious.txt")); err != nil {
			t.Errorf("symlinked outside app was deleted")
		}
		if _, err := os.Lstat(filepath.Join(fixture.Dir, "app")); !os.IsNotExist(err) {
			t.Errorf("symlinked app was not unlinked")
		}
	})

	// Uninstall while running stops the owned process first and keeps data.
	t.Run("running connector", func(t *testing.T) {
		home := t.TempDir()
		listenPort := freePort(t)
		mcpPort := freePort(t)
		for mcpPort == listenPort {
			mcpPort = freePort(t)
		}
		fixture := newInstall(t, installSpec{listenPort: listenPort, mcpPort: mcpPort})
		listenOn(t, listenPort)
		listenOn(t, mcpPort)
		script := writeFakeConnector(t, t.TempDir())
		opts := Options{Env: baseTestEnv(t, home), ConnectorBinary: script}
		if res := runCLIWith(t, opts, "--home", fixture.Dir, "start"); res.Code != 0 {
			t.Fatalf("start failed: %s", res.Err)
		}
		pid, _ := readPidFile(fixture.PidFile)
		res := runCLIWith(t, opts, "--home", fixture.Dir, "uninstall", "--yes")
		if res.Code != 0 {
			t.Fatalf("uninstall while running: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
		}
		if alive, _ := probeProcess(pid); alive {
			t.Errorf("uninstall did not stop running connector")
		}
		if _, err := os.Lstat(fixture.PidFile); err == nil {
			t.Errorf("pid file remained after uninstall")
		}
		if _, err := os.Stat(fixture.DataDir); err != nil {
			t.Errorf("uninstall while running removed data")
		}
	})
}

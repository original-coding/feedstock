package instance

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHelpAndVersionSurface(t *testing.T) {
	home := t.TempDir()
	env := baseTestEnv(t, home)
	opts := Options{Env: env, Version: "9.9.9-abc123456"}

	res := runCLIWith(t, opts)
	if res.Code != 0 {
		t.Fatalf("no args exit = %d, stderr=%s", res.Code, res.Err)
	}
	for _, want := range []string{"用法:", "常用示例", "--home", "--json", "ingest --request", "uninstall", "全局参数"} {
		if !strings.Contains(res.Out, want) {
			t.Errorf("total help missing %q", want)
		}
	}
	if res.Err != "" {
		t.Errorf("total help wrote stderr: %s", res.Err)
	}

	cmds := []string{"status", "info", "setup", "start", "stop", "restart", "ingest", "download", "mcp", "ca", "logs", "use", "uninstall", "help"}
	for _, cmd := range cmds {
		help := runCLIWith(t, opts, "help", cmd)
		if help.Code != 0 {
			t.Fatalf("help %s exit=%d stderr=%s", cmd, help.Code, help.Err)
		}
		for _, want := range []string{"用法: feedstock-connector " + cmd, "示例", "--home", "--json"} {
			if !strings.Contains(help.Out, want) {
				t.Errorf("help %s missing %q\n%s", cmd, want, help.Out)
			}
		}
		byFlag := runCLIWith(t, opts, cmd, "--help")
		if byFlag.Code != 0 || !strings.Contains(byFlag.Out, "用法: feedstock-connector "+cmd) {
			t.Errorf("%s --help failed: code=%d out=%s err=%s", cmd, byFlag.Code, byFlag.Out, byFlag.Err)
		}
	}

	// mcp / ca / download help specifics.
	mcpHelp := runCLIWith(t, opts, "mcp", "--help")
	for _, want := range []string{"mcpServers", "可直接粘贴", "HTTP 回环", "Host", "ca trust", "勿写入日志", "旧 HTTPS /mcp 已移除", "mcp_listen_port"} {
		if !strings.Contains(mcpHelp.Out, want) {
			t.Errorf("mcp help missing %q", want)
		}
	}
	caHelp := runCLIWith(t, opts, "ca", "--help")
	for _, want := range []string{"ca download", "ca trust", "--force", "--yes", "--json", "退出码:", "manual_command", "不提供 ca status"} {
		if !strings.Contains(caHelp.Out, want) {
			t.Errorf("ca help missing %q", want)
		}
	}
	dlHelp := runCLIWith(t, opts, "download", "--help")
	for _, want := range []string{"--project-id <uuid> --file-id <uuid> --out", "--force", "--json", "示例:", "--home", "连接器正在运行", "不写穿符号链接"} {
		if !strings.Contains(dlHelp.Out, want) {
			t.Errorf("download help missing %q", want)
		}
	}
	if strings.Contains(mcpHelp.Out, "mcp_servers") {
		t.Errorf("mcp help mentions legacy mcp_servers")
	}

	// --version embeds release version; --home accepted with --version.
	ver := runCLIWith(t, opts, "--version")
	if ver.Code != 0 || ver.Out != "feedstock-connector 9.9.9-abc123456\n" {
		t.Errorf("--version = %q code=%d", ver.Out, ver.Code)
	}
	ver = runCLIWith(t, opts, "--version", "--home", "/tmp/whatever")
	if ver.Code != 0 || ver.Out != "feedstock-connector 9.9.9-abc123456\n" {
		t.Errorf("--version --home = %q code=%d err=%s", ver.Out, ver.Code, ver.Err)
	}
	// Without embedded version, --version falls back to the selected instance SOURCE_VERSION.
	fixture := newInstall(t, installSpec{sourceVersion: "7.7.7"})
	noVersion := Options{Env: baseTestEnv(t, home)}
	ver = runCLIWith(t, noVersion, "--home", fixture.Dir, "--version")
	if ver.Code != 0 || ver.Out != "feedstock-connector 7.7.7\n" {
		t.Errorf("--version fallback = %q code=%d err=%s", ver.Out, ver.Code, ver.Err)
	}
	ver = runCLIWith(t, noVersion, "--version", "--home", fixture.Dir)
	if ver.Code != 0 || ver.Out != "feedstock-connector 7.7.7\n" {
		t.Errorf("--version --home fallback = %q code=%d", ver.Out, ver.Code)
	}
	ver = runCLIWith(t, noVersion, "--version")
	if ver.Code != 0 || ver.Out != "feedstock-connector unknown\n" {
		t.Errorf("--version no instance = %q code=%d err=%s", ver.Out, ver.Code, ver.Err)
	}
	for _, bad := range [][]string{{"--version", "--bogus"}, {"--version", "extra"}, {"--version", "--home", fixture.Dir, "extra"}} {
		res := runCLIWith(t, noVersion, bad...)
		if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "--version") {
			t.Errorf("--version %v = code %d out=%q err=%q", bad, res.Code, res.Out, res.Err)
		}
	}
	if v := runCLIWith(t, noVersion, "--version", "--json"); v.Code != 0 {
		t.Errorf("--version --json should succeed, got %d", v.Code)
	}
}

func TestUnknownCommandsAndArgumentErrors(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	opts := Options{Env: baseTestEnv(t, home)}

	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"unknown command", []string{"frobnicate"}, "未知命令"},
		{"unknown global flag", []string{"--bogus"}, "--help"},
		{"help unknown", []string{"help", "frobnicate"}, "未知命令"},
		{"status unknown arg", []string{"--home", fixture.Dir, "status", "--bogus"}, "参数"},
		{"status extra arg", []string{"--home", fixture.Dir, "status", "extra"}, "参数"},
		{"start extra arg", []string{"--home", fixture.Dir, "start", "extra"}, "参数"},
		{"use missing target", []string{"use"}, "use 需要"},
		{"use extra target", []string{"use", "/tmp/a", "/tmp/b"}, "use 需要"},
		{"logs missing lines", []string{"--home", fixture.Dir, "logs", "--lines"}, "--lines"},
		{"logs non-numeric", []string{"--home", fixture.Dir, "logs", "--lines", "abc"}, "非负整数"},
		{"uninstall unknown", []string{"--home", fixture.Dir, "uninstall", "--bogus"}, "未知参数"},
		{"ingest no args", []string{"--home", fixture.Dir, "ingest"}, "ingest 需要"},
		{"download unknown", []string{"--home", fixture.Dir, "download", "--bogus", "x"}, "未知参数"},
		{"download missing out", []string{"--home", fixture.Dir, "download", "--project-id", "0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01", "--file-id", "9c8b7a65-4321-4fed-8cba-0123456789ab"}, "--out"},
		{"download invalid uuid", []string{"--home", fixture.Dir, "download", "--project-id", "not-a-uuid", "--file-id", "9c8b7a65-4321-4fed-8cba-0123456789ab", "--out", "./x"}, "UUID"},
		{"download trailing slash", []string{"--home", fixture.Dir, "download", "--project-id", "0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01", "--file-id", "9c8b7a65-4321-4fed-8cba-0123456789ab", "--out", "./dir/"}, "文件路径"},
		{"download positional", []string{"--home", fixture.Dir, "download", "--project-id", "0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01", "--file-id", "9c8b7a65-4321-4fed-8cba-0123456789ab", "--out", "./x", "extra"}, "位置参数"},
		{"mcp missing subcommand", []string{"--home", fixture.Dir, "mcp"}, "config"},
		{"mcp unknown subcommand", []string{"--home", fixture.Dir, "mcp", "bogus"}, "未知子命令"},
		{"mcp config extra", []string{"--home", fixture.Dir, "mcp", "config", "extra"}, "未知参数"},
		{"mcp client json", []string{"--home", fixture.Dir, "mcp", "config", "--client", "--json"}, "不能同时使用 --client 与 --json"},
		{"mcp duplicate client", []string{"--home", fixture.Dir, "mcp", "config", "--client", "--client"}, "重复参数"},
		{"ca missing subcommand", []string{"--home", fixture.Dir, "ca"}, "download"},
		{"ca status unsupported", []string{"--home", fixture.Dir, "ca", "status"}, "未知子命令"},
		{"ca download unknown", []string{"--home", fixture.Dir, "ca", "download", "--bogus"}, "未知参数"},
		{"ca download out missing", []string{"--home", fixture.Dir, "ca", "download", "--out"}, "--out"},
		{"ca download out dir", []string{"--home", fixture.Dir, "ca", "download", "--out", "./dir/"}, "文件路径"},
		{"ca trust unknown", []string{"--home", fixture.Dir, "ca", "trust", "--bogus"}, "未知参数"},
		{"ca trust positional", []string{"--home", fixture.Dir, "ca", "trust", "--yes", "extra"}, "位置参数"},
		{"json for start", []string{"--home", fixture.Dir, "--json", "start"}, "--json"},
		{"json for logs", []string{"--home", fixture.Dir, "logs", "--json"}, "--json"},
		{"json for use", []string{"use", "--json", fixture.Dir}, "--json"},
		{"use relative", []string{"use", "relative/dir"}, "绝对路径"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := runCLIWith(t, opts, tc.args...)
			if res.Code != 2 {
				t.Fatalf("code = %d, want 2 (out=%q err=%q)", res.Code, res.Out, res.Err)
			}
			if res.Out != "" {
				t.Errorf("stdout not empty: %q", res.Out)
			}
			if !strings.Contains(res.Err, tc.wantErr) {
				t.Errorf("stderr %q missing %q", res.Err, tc.wantErr)
			}
		})
	}

	// --home missing/empty.
	for _, args := range [][]string{{"--home"}, {"--home="}, {"--home", "", "status"}} {
		res := runCLIWith(t, opts, args...)
		if res.Code != 2 || !strings.Contains(res.Err, "--home") {
			t.Errorf("--home error %v: code=%d err=%q", args, res.Code, res.Err)
		}
	}
	// Unknown option before command mentioning --help.
	res := runCLIWith(t, opts, "--bogus")
	if !strings.Contains(res.Err, "--help") {
		t.Errorf("unknown flag hint missing --help: %q", res.Err)
	}
}

func TestInstanceResolutionOrderAndPointerSafety(t *testing.T) {
	home := t.TempDir()
	alpha := newInstall(t, installSpec{sourceVersion: "2.0.0"})
	beta := newInstall(t, installSpec{kind: KindContainer, sourceVersion: "3.0.0"})
	gamma := newInstall(t, installSpec{sourceVersion: "4.0.0"})
	env := baseTestEnv(t, home)

	// Default dir.
	defaultDir := filepath.Join(home, ".local", "share", "feedstock-connector")
	defaultInst := newInstallAt(t, defaultDir, installSpec{sourceVersion: "1.0.0"})

	opts := Options{Env: env}
	// Default install selected when no pointer/env/--home.
	res := runCLIWith(t, opts, "info", "--json")
	if res.Code != 0 {
		t.Fatalf("default info exit=%d err=%s", res.Code, res.Err)
	}
	if !strings.Contains(res.Out, defaultInst.Dir) {
		t.Errorf("default instance not selected: %s", res.Out)
	}

	// use pointer.
	use := runCLIWith(t, opts, "use", beta.Dir)
	if use.Code != 0 || !strings.Contains(use.Out, "当前实例已设置为: "+beta.Dir) || !strings.Contains(use.Out, "feedstock-connector status") {
		t.Fatalf("use = code %d out=%q err=%q", use.Code, use.Out, use.Err)
	}
	ptrPath := filepath.Join(home, ".config", "feedstock-connector", "current")
	raw, err := os.ReadFile(ptrPath)
	if err != nil || string(raw) != beta.Dir+"\n" {
		t.Fatalf("pointer content = %q err=%v", string(raw), err)
	}
	if info, err := os.Stat(ptrPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("pointer file mode = %v err=%v", info.Mode().Perm(), err)
	}
	if info, err := os.Stat(filepath.Dir(ptrPath)); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("pointer dir mode = %v err=%v", info.Mode().Perm(), err)
	}

	// Pointer selects beta.
	res = runCLIWith(t, opts, "info", "--json")
	if !strings.Contains(res.Out, beta.Dir) {
		t.Errorf("pointer did not select beta: %s", res.Out)
	}
	// Env overrides pointer.
	res = runCLIWith(t, Options{Env: baseTestEnv(t, home, "FEEDSTOCK_CONNECTOR_HOME="+gamma.Dir)}, "info", "--json")
	if !strings.Contains(res.Out, gamma.Dir) {
		t.Errorf("env did not override pointer: %s", res.Out)
	}
	// --home overrides env and pointer.
	res = runCLIWith(t, Options{Env: baseTestEnv(t, home, "FEEDSTOCK_CONNECTOR_HOME="+gamma.Dir)}, "--home", alpha.Dir, "info", "--json")
	if !strings.Contains(res.Out, alpha.Dir) {
		t.Errorf("--home did not override env: %s", res.Out)
	}
	// --home after command and --home= form.
	res = runCLIWith(t, opts, "info", "--home", alpha.Dir, "--json")
	if !strings.Contains(res.Out, alpha.Dir) {
		t.Errorf("trailing --home failed: %s", res.Out)
	}
	res = runCLIWith(t, opts, "info", "--home="+alpha.Dir, "--json")
	if !strings.Contains(res.Out, alpha.Dir) {
		t.Errorf("--home= failed: %s", res.Out)
	}
	// Relative --home resolves against cwd.
	cwd, _ := os.Getwd()
	relAlpha, relErr := filepath.Rel(cwd, alpha.Dir)
	if relErr != nil {
		t.Fatalf("rel: %v", relErr)
	}
	res = runCLIWith(t, opts, "info", "--home", relAlpha, "--json")
	if res.Code != 0 || !strings.Contains(res.Out, alpha.Dir) {
		t.Errorf("relative --home failed: code=%d err=%s", res.Code, res.Err)
	}
	// Temporary selection never rewrites the pointer.
	raw, _ = os.ReadFile(ptrPath)
	if string(raw) != beta.Dir+"\n" {
		t.Errorf("temporary selection rewrote pointer: %q", string(raw))
	}

	// Empty FEEDSTOCK_CONNECTOR_HOME falls back to the pointer.
	res = runCLIWith(t, Options{Env: baseTestEnv(t, home, "FEEDSTOCK_CONNECTOR_HOME=")}, "info", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, beta.Dir) {
		t.Errorf("empty env did not fall back to pointer: code=%d err=%s out=%s", res.Code, res.Err, res.Out)
	}

	// use accepts trailing slash and stores a canonical path.
	use = runCLIWith(t, opts, "use", alpha.Dir+"/")
	if use.Code != 0 {
		t.Fatalf("use trailing slash failed: %s", use.Err)
	}
	raw, _ = os.ReadFile(ptrPath)
	if string(raw) != alpha.Dir+"\n" {
		t.Errorf("pointer after trailing slash use = %q", string(raw))
	}

	// Invalid targets never modify the pointer.
	badFormat := filepath.Join(t.TempDir(), "bad-format")
	writeTestFile(t, filepath.Join(badFormat, "install.env"), "INSTALL_FORMAT=2\nINSTALL_KIND=standalone\n", 0o644)
	writeTestFile(t, filepath.Join(badFormat, "connector.sh"), "#!/bin/sh\n", 0o755)
	badKind := filepath.Join(t.TempDir(), "bad-kind")
	writeTestFile(t, filepath.Join(badKind, "install.env"), "INSTALL_FORMAT=1\nINSTALL_KIND=weird\n", 0o644)
	writeTestFile(t, filepath.Join(badKind, "connector.sh"), "#!/bin/sh\n", 0o755)
	noEnv := filepath.Join(t.TempDir(), "no-env")
	writeTestFile(t, filepath.Join(noEnv, "connector.sh"), "#!/bin/sh\n", 0o755)
	noControl := filepath.Join(t.TempDir(), "no-control")
	writeTestFile(t, filepath.Join(noControl, "install.env"), "INSTALL_FORMAT=1\nINSTALL_KIND=standalone\n", 0o644)
	linkTarget := filepath.Join(t.TempDir(), "link-alpha")
	if err := os.Symlink(alpha.Dir, linkTarget); err != nil {
		t.Fatal(err)
	}
	invalidUse := []struct {
		target string
		want   string
	}{
		{noEnv, "install.env"},
		{badFormat, "INSTALL_FORMAT"},
		{badKind, "INSTALL_KIND"},
		{noControl, "connector.sh"},
		{filepath.Join(t.TempDir(), "does-not-exist"), "不存在"},
		{linkTarget, "符号链接"},
		{linkTarget + "/", "符号链接"},
	}
	for _, tc := range invalidUse {
		res := runCLIWith(t, opts, "use", tc.target)
		if res.Code != 2 || !strings.Contains(res.Err, tc.want) {
			t.Errorf("use %s: code=%d err=%q (want %q)", tc.target, res.Code, res.Err, tc.want)
		}
		raw, _ = os.ReadFile(ptrPath)
		if string(raw) != alpha.Dir+"\n" {
			t.Errorf("failed use modified pointer: %q", string(raw))
		}
	}
}

// newInstallAt is a variant of newInstall that places the installation at root
// so tests can target the default installation directory.
func newInstallAt(t *testing.T, root string, spec installSpec) *installFixture {
	t.Helper()
	base := filepath.Dir(root)
	name := filepath.Base(root)
	dataDir := filepath.Join(root, "data")
	secretsDir := filepath.Join(dataDir, "secrets")
	if err := os.MkdirAll(secretsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "storage"), 0o700); err != nil {
		t.Fatal(err)
	}
	if spec.kind == "" {
		spec.kind = KindStandalone
	}
	if spec.listenPort == 0 {
		spec.listenPort = freePort(t)
	}
	if spec.mcpPort == 0 {
		spec.mcpPort = spec.listenPort + 1
	}
	if spec.sourceVersion == "" {
		spec.sourceVersion = "1.2.3"
	}
	if spec.pat == "" {
		spec.pat = "fspat_test_pat_0123456789"
	}
	controlName := "connector.sh"
	if spec.kind == KindWindows {
		controlName = "connector.cmd"
	}
	controlPath := filepath.Join(root, controlName)
	writeTestFile(t, controlPath, "#!/bin/sh\necho CONTROL_ENTRY\n", 0o755)
	envPath := filepath.Join(root, "install.env")
	writeTestFile(t, envPath, strings.Join([]string{
		"INSTALL_FORMAT=1",
		"INSTALL_KIND=" + spec.kind,
		"INSTALL_DIR=" + root,
		"CONNECTOR_DATA_DIR=" + dataDir,
		"CONNECTOR_PORT=" + itoa(spec.listenPort),
		"MCP_PORT=" + itoa(spec.mcpPort),
		"SOURCE_VERSION=" + spec.sourceVersion,
	}, "\n")+"\n", 0o644)
	writeTestFile(t, filepath.Join(secretsDir, "pat.txt"), spec.pat+"\n", 0o600)
	cfg := defaultConfigMap(spec.listenPort)
	if spec.mcpPort != spec.listenPort+1 {
		cfg["mcp_listen_port"] = spec.mcpPort
	}
	raw, _ := jsonMarshalIndent(cfg)
	writeTestFile(t, filepath.Join(dataDir, "connector.json"), string(raw), 0o600)
	_ = base
	_ = name
	return &installFixture{
		Dir:        root,
		DataDir:    dataDir,
		ConfigPath: filepath.Join(dataDir, "connector.json"),
		PATFile:    filepath.Join(secretsDir, "pat.txt"),
		CAFile:     filepath.Join(secretsDir, "ca.crt"),
		EnvPath:    envPath,
		Control:    controlPath,
		LogDir:     filepath.Join(root, "logs"),
		OutLog:     filepath.Join(root, "logs", "connector.out.log"),
		ErrLog:     filepath.Join(root, "logs", "connector.err.log"),
		PidFile:    filepath.Join(root, ".run", "connector.pid"),
	}
}

func TestPointerInvalidDoesNotFallback(t *testing.T) {
	home := t.TempDir()
	alpha := newInstall(t, installSpec{})
	env := baseTestEnv(t, home)
	opts := Options{Env: env}
	ptrDir := filepath.Join(home, ".config", "feedstock-connector")
	ptr := filepath.Join(ptrDir, "current")

	// Missing pointer falls back to default (which does not exist) -> error mentions default dir.
	res := runCLIWith(t, opts, "status")
	if res.Code != 2 {
		t.Errorf("missing default install: code=%d err=%q", res.Code, res.Err)
	}

	cases := []struct {
		name  string
		setup func()
		want  string
	}{
		{"relative", func() { writeTestFile(t, ptr, "relative/path\n", 0o600); os.Chmod(ptrDir, 0o700) }, "绝对路径"},
		{"multiline", func() { writeTestFile(t, ptr, alpha.Dir+"\n"+alpha.Dir+"\n", 0o600); os.Chmod(ptrDir, 0o700) }, "单行"},
		{"empty", func() { writeTestFile(t, ptr, "", 0o600); os.Chmod(ptrDir, 0o700) }, "为空"},
		{"nul", func() { writeTestFile(t, ptr, alpha.Dir+"\x00\n", 0o600); os.Chmod(ptrDir, 0o700) }, "NUL"},
		{"crlf", func() { writeTestFile(t, ptr, alpha.Dir+"\r\n", 0o600); os.Chmod(ptrDir, 0o700) }, "单行"},
		{"dir-mode", func() { writeTestFile(t, ptr, alpha.Dir+"\n", 0o600); os.Chmod(ptrDir, 0o755) }, "700"},
		{"file-mode", func() { writeTestFile(t, ptr, alpha.Dir+"\n", 0o644); os.Chmod(ptrDir, 0o700) }, "600"},
		{"file-symlink", func() {
			os.Remove(ptr)
			os.MkdirAll(ptrDir, 0o700)
			target := filepath.Join(t.TempDir(), "real")
			writeTestFile(t, target, alpha.Dir+"\n", 0o600)
			os.Symlink(target, ptr)
		}, "符号链接"},
		{"bad-install", func() {
			os.Remove(ptr)
			writeTestFile(t, ptr, filepath.Join(t.TempDir(), "nope")+"\n", 0o600)
			os.Chmod(ptrDir, 0o700)
		}, "不存在"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			os.Remove(ptr)
			os.RemoveAll(ptrDir)
			os.MkdirAll(ptrDir, 0o700)
			tc.setup()
			res := runCLIWith(t, opts, "status")
			if res.Code != 2 {
				t.Fatalf("code=%d want 2 (out=%q err=%q)", res.Code, res.Out, res.Err)
			}
			if res.Out != "" {
				t.Errorf("stdout not empty: %q", res.Out)
			}
			if !strings.Contains(res.Err, tc.want) {
				t.Errorf("stderr %q missing %q", res.Err, tc.want)
			}
		})
	}

	// Pointer directory itself is a symlink.
	os.RemoveAll(ptrDir)
	realDir := filepath.Join(t.TempDir(), "real-cfg")
	writeTestFile(t, filepath.Join(realDir, "current"), alpha.Dir+"\n", 0o600)
	os.Chmod(realDir, 0o700)
	os.MkdirAll(filepath.Dir(ptrDir), 0o755)
	os.Symlink(realDir, ptrDir)
	res = runCLIWith(t, opts, "status")
	if res.Code != 2 || !strings.Contains(res.Err, "符号链接") {
		t.Errorf("pointer dir symlink: code=%d err=%q", res.Code, res.Err)
	}
}

func TestDelegationDownloadIngest(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	toolDir := filepath.Join(t.TempDir(), "cli")
	writeAgentStub(t, toolDir, "feedstock-connector-download", 0)
	writeAgentStub(t, toolDir, "feedstock-connector-ingest", 0)
	opts := Options{Env: baseTestEnv(t, home), AgentToolDir: toolDir}
	pid := "0b6f3c2e-5f0a-4d1e-9a77-2c8f1d4b6e01"
	fid := "9c8b7a65-4321-4fed-8cba-0123456789ab"

	res := runCLIWith(t, opts, "--home", fixture.Dir, "download", "--project-id", pid, "--file-id", fid, "--out", "/tmp/out file.md", "--force", "--json")
	if res.Code != 0 {
		t.Fatalf("download exit=%d err=%s", res.Code, res.Err)
	}
	for _, want := range []string{
		"AGENT_TOOL=feedstock-connector-download",
		"AGENT_ARG[0]=<--home>",
		"AGENT_ARG[1]=<" + fixture.Dir + ">",
		"AGENT_ARG[2]=<--project-id>",
		"AGENT_ARG[3]=<" + pid + ">",
		"AGENT_ARG[4]=<--file-id>",
		"AGENT_ARG[5]=<" + fid + ">",
		"AGENT_ARG[6]=<--out>",
		"AGENT_ARG[7]=</tmp/out file.md>",
		"AGENT_ARG[8]=<--force>",
		"AGENT_ARG[9]=<--json>",
	} {
		if !strings.Contains(res.Out, want) {
			t.Errorf("download output missing %q:\n%s", want, res.Out)
		}
	}

	// Without --json, no --json argument is appended.
	res = runCLIWith(t, opts, "download", "--project-id="+pid, "--file-id="+fid, "--out="+filepath.Join(t.TempDir(), "eq.md"), "--home", fixture.Dir)
	if res.Code != 0 {
		t.Fatalf("download eq exit=%d err=%s", res.Code, res.Err)
	}
	if strings.Contains(res.Out, "<--json>") {
		t.Errorf("download unexpectedly appended --json: %s", res.Out)
	}
	if !strings.Contains(res.Out, "AGENT_ARG[2]=<--project-id="+pid+">") {
		t.Errorf("= form not preserved: %s", res.Out)
	}

	// Ingest delegation passes --home and args, and supports `ingest -- --request -`.
	res = runCLIWith(t, opts, "--home", fixture.Dir, "ingest", "--request", "/tmp/req file.json")
	if res.Code != 0 {
		t.Fatalf("ingest exit=%d err=%s", res.Code, res.Err)
	}
	if !strings.Contains(res.Out, "AGENT_TOOL=feedstock-connector-ingest") ||
		!strings.Contains(res.Out, "AGENT_ARG[0]=<--home>") ||
		!strings.Contains(res.Out, "AGENT_ARG[1]=<"+fixture.Dir+">") ||
		!strings.Contains(res.Out, "AGENT_ARG[2]=<--request>") ||
		!strings.Contains(res.Out, "AGENT_ARG[3]=</tmp/req file.json>") {
		t.Errorf("ingest delegation wrong:\n%s", res.Out)
	}
	res = runCLIWith(t, opts, "--home", fixture.Dir, "ingest", "--", "--request", "-")
	if res.Code != 0 || !strings.Contains(res.Out, "AGENT_ARG[2]=<--request>") || !strings.Contains(res.Out, "AGENT_ARG[3]=<->") {
		t.Errorf("ingest -- separator failed: code=%d out=%s err=%s", res.Code, res.Out, res.Err)
	}

	// Exit code passthrough.
	writeAgentStub(t, toolDir, "feedstock-connector-download", 7)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "download", "--project-id", pid, "--file-id", fid, "--out", "/tmp/x")
	if res.Code != 7 {
		t.Errorf("download exit passthrough = %d, want 7", res.Code)
	}
	writeAgentStub(t, toolDir, "feedstock-connector-ingest", 5)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "ingest", "--request", "/tmp/r.json")
	if res.Code != 5 {
		t.Errorf("ingest exit passthrough = %d, want 5", res.Code)
	}

	// Missing tool exits 1.
	emptyDir := t.TempDir()
	res = runCLIWith(t, Options{Env: baseTestEnv(t, home), AgentToolDir: emptyDir}, "--home", fixture.Dir, "ingest", "--request", "/tmp/r.json")
	if res.Code != 1 || !strings.Contains(res.Err, "feedstock-connector-ingest") {
		t.Errorf("missing ingest tool: code=%d err=%q", res.Code, res.Err)
	}
	// Agent override hook receives args after --home.
	var gotArgs []string
	var gotInst *Instance
	res = runCLIWith(t, Options{
		Env: baseTestEnv(t, home),
		Download: func(_ context.Context, inst *Instance, args []string, _ IO, _ []string) int {
			gotInst = inst
			gotArgs = append([]string{}, args...)
			return 0
		},
	}, "--home", fixture.Dir, "download", "--project-id", pid, "--file-id", fid, "--out", "/tmp/x", "--json")
	if res.Code != 0 || gotInst == nil || gotInst.Dir != fixture.Dir {
		t.Errorf("download hook: code=%d inst=%v", res.Code, gotInst)
	}
	if strings.Join(gotArgs, "|") != "--project-id|"+pid+"|--file-id|"+fid+"|--out|/tmp/x|--json" {
		t.Errorf("download hook args = %v", gotArgs)
	}
}

func TestUseWithHomeFlagDoesNotChangeTarget(t *testing.T) {
	home := t.TempDir()
	a := newInstall(t, installSpec{})
	b := newInstall(t, installSpec{})
	env := baseTestEnv(t, home)
	opts := Options{Env: env}
	// --home is stripped as a global flag; use still targets its positional arg.
	res := runCLIWith(t, opts, "--home", a.Dir, "use", b.Dir)
	if res.Code != 0 {
		t.Fatalf("use with --home failed: %s", res.Err)
	}
	raw, _ := os.ReadFile(filepath.Join(home, ".config", "feedstock-connector", "current"))
	if string(raw) != b.Dir+"\n" {
		t.Errorf("use targeted wrong dir: %q", string(raw))
	}
}

func TestControlEntryMode(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	env := baseTestEnv(t, home,
		"FEEDSTOCK_CONNECTOR_CONTROL_ENTRY=1",
		"FEEDSTOCK_CONNECTOR_INSTALL_DIR="+fixture.Dir,
	)
	opts := Options{Env: env, Version: "1.2.3-abc123456"}

	// Help works via control entry.
	res := runCLIWith(t, opts)
	if res.Code != 0 || !strings.Contains(res.Out, "实例控制入口") {
		t.Errorf("control help: code=%d out=%s", res.Code, res.Out)
	}
	res = runCLIWith(t, opts, "help", "status")
	if res.Code != 0 || !strings.Contains(res.Out, "用法: feedstock-connector status") {
		t.Errorf("control help status: code=%d", res.Code)
	}
	// --home is rejected in control mode.
	res = runCLIWith(t, opts, "--home", fixture.Dir, "status")
	if res.Code != 2 || !strings.Contains(res.Err, "--home") {
		t.Errorf("control --home: code=%d err=%q", res.Code, res.Err)
	}
	// version works.
	res = runCLIWith(t, opts, "--version")
	if res.Code != 0 || res.Out != "feedstock-connector 1.2.3-abc123456\n" {
		t.Errorf("control version: %q code=%d", res.Out, res.Code)
	}
	// start accepts --timeout in control mode (validated before instance work).
	res = runCLIWith(t, opts, "start", "--timeout", "0")
	if res.Code != 2 || !strings.Contains(res.Err, "--timeout") {
		t.Errorf("control start --timeout 0: code=%d err=%q", res.Code, res.Err)
	}
	res = runCLIWith(t, opts, "start", "--timeout", "abc")
	if res.Code != 2 || !strings.Contains(res.Err, "正整数") {
		t.Errorf("control start --timeout abc: code=%d err=%q", res.Code, res.Err)
	}
	// Global start rejects --timeout.
	globalOpts := Options{Env: baseTestEnv(t, home)}
	res = runCLIWith(t, globalOpts, "--home", fixture.Dir, "start", "--timeout", "5")
	if res.Code != 2 || !strings.Contains(res.Err, "不支持参数") && !strings.Contains(res.Err, "不接受参数") {
		t.Errorf("global start --timeout: code=%d err=%q", res.Code, res.Err)
	}
	// RunControl exported entry works with an explicit directory.
	res = runControlWith(t, fixture.Dir, Options{Env: baseTestEnv(t, home)}, "info", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, fixture.Dir) {
		t.Errorf("RunControl info: code=%d out=%s err=%s", res.Code, res.Out, res.Err)
	}
}

func TestMCPConfigOfflineAndPorts(t *testing.T) {
	home := t.TempDir()
	caPEM := []byte(testCAPEM(t))
	fixture := newInstall(t, installSpec{caCertPEM: caPEM, listenPort: 19777})
	opts := Options{Env: baseTestEnv(t, home)}

	// --json
	res := runCLIWith(t, opts, "--home", fixture.Dir, "mcp", "config", "--json")
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("mcp config --json: code=%d err=%s", res.Code, res.Err)
	}
	var payload map[string]any
	if err := jsonUnmarshal(res.Out, &payload); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, res.Out)
	}
	wantKeys := []string{"transport", "url", "headers", "ca_file", "ca_fingerprint", "data_dir", "download_command", "mcpServers", "instructions"}
	if got := jsonKeysInOrder(t, res.Out); strings.Join(got, ",") != strings.Join(wantKeys, ",") {
		t.Errorf("mcp config keys = %v, want %v", got, wantKeys)
	}
	if payload["url"] != "http://127.0.0.1:19778/mcp" {
		t.Errorf("url = %v", payload["url"])
	}
	if payload["ca_file"] != fixture.CAFile {
		t.Errorf("ca_file = %v, want %s", payload["ca_file"], fixture.CAFile)
	}
	if fp, _ := payload["ca_fingerprint"].(string); len(fp) != 64 {
		t.Errorf("ca_fingerprint = %v", payload["ca_fingerprint"])
	}
	if strings.Contains(res.Out, "BEGIN CERTIFICATE") || strings.Contains(res.Out, "fsc_test_credential") {
		t.Errorf("mcp config leaked secret material")
	}
	if !strings.Contains(res.Out, "fspat_test_pat_0123456789") {
		t.Errorf("mcp config --json should include PAT by design")
	}

	// --client exact shape.
	res = runCLIWith(t, opts, "--home", fixture.Dir, "mcp", "config", "--client")
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("mcp config --client: code=%d err=%s", res.Code, res.Err)
	}
	if got := jsonKeysInOrder(t, res.Out); len(got) != 1 || got[0] != "mcpServers" {
		t.Errorf("client top keys = %v", got)
	}
	var client map[string]any
	_ = jsonUnmarshal(res.Out, &client)
	entry := client["mcpServers"].(map[string]any)["feedstock_mcp"].(map[string]any)
	if len(entry) != 2 || entry["url"] != "http://127.0.0.1:19778/mcp" {
		t.Errorf("client entry = %v", entry)
	}
	if _, hasType := entry["type"]; hasType {
		t.Errorf("client entry must not include type")
	}
	if strings.Contains(res.Out, "feedstock 本地 MCP") {
		t.Errorf("--client output contains human text")
	}

	// Human output.
	res = runCLIWith(t, opts, "--home", fixture.Dir, "mcp", "config")
	for _, want := range []string{"http://127.0.0.1:19778/mcp", "MCP 端口", "Host 白名单", "无需 CA", "feedstock-connector ca trust", "PAT（敏感）", "勿写入日志", "mcpServers 示例", "feedstock_mcp", "feedstock-connector mcp config --client"} {
		if !strings.Contains(res.Out, want) {
			t.Errorf("human mcp config missing %q", want)
		}
	}

	// Port derivation: explicit mcp_listen_port wins; listen_port+1 otherwise; fallback env; default.
	setConfig := func(mutate func(map[string]any)) {
		cfg := defaultConfigMap(19777)
		mutate(cfg)
		raw, _ := jsonMarshalIndent(cfg)
		writeTestFile(t, fixture.ConfigPath, string(raw), 0o600)
	}
	runPort := func() string {
		out := runCLIWith(t, opts, "--home", fixture.Dir, "mcp", "config", "--json")
		if out.Code != 0 {
			t.Fatalf("mcp config port run failed: code=%d err=%s", out.Code, out.Err)
		}
		var p map[string]any
		_ = jsonUnmarshal(out.Out, &p)
		u, _ := p["url"].(string)
		return u
	}
	setConfig(func(m map[string]any) { m["mcp_listen_port"] = 20005 })
	if got := runPort(); got != "http://127.0.0.1:20005/mcp" {
		t.Errorf("explicit mcp port url = %s", got)
	}
	setConfig(func(m map[string]any) { m["listen_port"] = 19999 })
	if got := runPort(); got != "http://127.0.0.1:20000/mcp" {
		t.Errorf("derived from listen_port url = %s", got)
	}
	// Missing listen_port in config falls back to install.env CONNECTOR_PORT.
	setConfig(func(m map[string]any) { delete(m, "listen_port") })
	if got := runPort(); got != "http://127.0.0.1:19778/mcp" {
		t.Errorf("fallback env port url = %s", got)
	}
	// Missing env port falls back to 9044 -> 9045.
	rawEnv, _ := os.ReadFile(fixture.EnvPath)
	_ = os.WriteFile(fixture.EnvPath, []byte(strings.ReplaceAll(string(rawEnv), "CONNECTOR_PORT="+itoa(19777), "CONNECTOR_PORT=")), 0o644)
	if got := runPort(); got != "http://127.0.0.1:9045/mcp" {
		t.Errorf("default port url = %s", got)
	}
	writeTestFile(t, fixture.EnvPath, string(rawEnv), 0o644)

	// Invalid/conflicting mcp ports fail with exit 2 and empty stdout.
	for _, tc := range []struct {
		name   string
		mutate func(map[string]any)
		want   []string
	}{
		{"equal", func(m map[string]any) { m["mcp_listen_port"] = 19777 }, []string{"mcp_listen_port", "listen_port"}},
		{"range", func(m map[string]any) { m["mcp_listen_port"] = 70000 }, []string{"mcp_listen_port"}},
		{"underivable", func(m map[string]any) { delete(m, "mcp_listen_port"); m["listen_port"] = 65535 }, []string{"无法从 connector.json 推导 MCP 端口"}},
		{"wrong type", func(m map[string]any) { m["mcp_listen_port"] = "abc" }, []string{"mcp_listen_port"}},
		{"null", func(m map[string]any) { m["mcp_listen_port"] = nil }, []string{"mcp_listen_port"}},
	} {
		setConfig(tc.mutate)
		res := runCLIWith(t, opts, "--home", fixture.Dir, "mcp", "config", "--json")
		if res.Code != 2 || res.Out != "" {
			t.Errorf("%s: code=%d out=%q", tc.name, res.Code, res.Out)
		}
		for _, want := range tc.want {
			if !strings.Contains(res.Err, want) {
				t.Errorf("%s: stderr %q missing %q", tc.name, res.Err, want)
			}
		}
	}

	// PAT errors.
	setConfig(func(m map[string]any) {})
	patBackup, _ := os.ReadFile(fixture.PATFile)
	os.Remove(fixture.PATFile)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "mcp", "config", "--json")
	if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "PAT") || !strings.Contains(res.Err, "feedstock-connector setup") {
		t.Errorf("missing PAT: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	writeTestFile(t, fixture.PATFile, "", 0o600)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "mcp", "config", "--json")
	if res.Code != 2 || !strings.Contains(res.Err, "空") {
		t.Errorf("empty PAT: code=%d err=%q", res.Code, res.Err)
	}
	writeTestFile(t, fixture.PATFile, "fspat_has internal space\n", 0o600)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "mcp", "config", "--client")
	if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "无效") {
		t.Errorf("invalid PAT: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if strings.Contains(res.Err, "fspat_has internal space") {
		t.Errorf("invalid PAT content leaked in error")
	}
	// Symlink to readable file accepted; dangling rejected.
	realPAT := filepath.Join(t.TempDir(), "real-pat.txt")
	writeTestFile(t, realPAT, "fspat_symlink_pat\n", 0o600)
	os.Remove(fixture.PATFile)
	if err := os.Symlink(realPAT, fixture.PATFile); err != nil {
		t.Fatal(err)
	}
	res = runCLIWith(t, opts, "--home", fixture.Dir, "mcp", "config", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, "fspat_symlink_pat") {
		t.Errorf("PAT symlink not followed: code=%d err=%s", res.Code, res.Err)
	}
	os.Remove(fixture.PATFile)
	os.Symlink(filepath.Join(t.TempDir(), "missing"), fixture.PATFile)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "mcp", "config", "--json")
	if res.Code != 2 || !strings.Contains(res.Err, "PAT") {
		t.Errorf("dangling PAT symlink: code=%d err=%q", res.Code, res.Err)
	}
	writeTestFile(t, fixture.PATFile, string(patBackup), 0o600)

	// Missing config -> exit 2, empty stdout.
	os.Remove(fixture.ConfigPath)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "mcp", "config", "--client")
	if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "setup") {
		t.Errorf("missing config: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
}

func TestMCPConfigContainerMapping(t *testing.T) {
	home := t.TempDir()
	caPEM := []byte(testCAPEM(t))
	fixture := newInstall(t, installSpec{
		kind:      KindContainer,
		caCertPEM: caPEM,
		configMutate: func(m map[string]any) {
			m["ca_cert_file"] = "/data/secrets/ca.crt"
		},
	})
	opts := Options{Env: baseTestEnv(t, home)}
	res := runCLIWith(t, opts, "--home", fixture.Dir, "mcp", "config", "--json")
	if res.Code != 0 {
		t.Fatalf("container mcp config: code=%d err=%s", res.Code, res.Err)
	}
	var payload map[string]any
	_ = jsonUnmarshal(res.Out, &payload)
	if payload["ca_file"] != fixture.CAFile {
		t.Errorf("container ca_file = %v, want host path %s", payload["ca_file"], fixture.CAFile)
	}
	if payload["data_dir"] != fixture.DataDir {
		t.Errorf("container data_dir = %v, want %s", payload["data_dir"], fixture.DataDir)
	}
	if instr, _ := payload["instructions"].(string); !strings.Contains(instr, "容器内数据目录为 /data") {
		t.Errorf("container instructions = %q", instr)
	}
}

func TestInstallValidityAndEnvTolerance(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	opts := Options{Env: baseTestEnv(t, home)}

	// INSTALL_DIR mismatch is rejected.
	envRaw, _ := os.ReadFile(fixture.EnvPath)
	writeTestFile(t, fixture.EnvPath, strings.ReplaceAll(string(envRaw), "INSTALL_DIR="+fixture.Dir, "INSTALL_DIR=/somewhere/else"), 0o644)
	res := runCLIWith(t, opts, "--home", fixture.Dir, "status", "--json")
	if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "INSTALL_DIR") {
		t.Errorf("INSTALL_DIR mismatch: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	res = runCLIWith(t, opts, "--home", fixture.Dir, "start")
	if res.Code != 2 || !strings.Contains(res.Err, "INSTALL_DIR") {
		t.Errorf("start with INSTALL_DIR mismatch: code=%d err=%q", res.Code, res.Err)
	}
	if _, err := os.Lstat(fixture.PidFile); err == nil {
		t.Errorf("rejected start wrote a pid file")
	}
	writeTestFile(t, fixture.EnvPath, string(envRaw), 0o644)

	// BOM + CRLF + quoted values are tolerated.
	bomEnv := "\ufeff# comment\r\nINSTALL_FORMAT=1\r\nINSTALL_KIND=\"standalone\"\r\nINSTALL_DIR=\"" + fixture.Dir + "\"\r\nCONNECTOR_DATA_DIR=\"" + fixture.DataDir + "\"\r\nCONNECTOR_PORT=\"19777\"\r\nSOURCE_VERSION='3.0.0'\r\n"
	writeTestFile(t, fixture.EnvPath, bomEnv, 0o644)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "info", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, `"source_version": "3.0.0"`) {
		t.Errorf("BOM/CRLF/quoted install.env: code=%d out=%s err=%s", res.Code, res.Out, res.Err)
	}
	writeTestFile(t, fixture.EnvPath, string(envRaw), 0o644)

	// Missing install.env or bad format produce exit 2 with actionable messages.
	writeTestFile(t, fixture.EnvPath, "INSTALL_FORMAT=2\nINSTALL_KIND=standalone\n", 0o644)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "status", "--json")
	if res.Code != 2 || !strings.Contains(res.Err, "INSTALL_FORMAT") {
		t.Errorf("bad INSTALL_FORMAT: code=%d err=%q", res.Code, res.Err)
	}
	writeTestFile(t, fixture.EnvPath, "INSTALL_FORMAT=1\nINSTALL_KIND=weird\n", 0o644)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "status", "--json")
	if res.Code != 2 || !strings.Contains(res.Err, "INSTALL_KIND") {
		t.Errorf("bad INSTALL_KIND: code=%d err=%q", res.Code, res.Err)
	}
	writeTestFile(t, fixture.EnvPath, string(envRaw), 0o644)

	// HOME/XDG unset without --home errors with a --home hint.
	noHomeEnv := []string{"PATH=" + os.Getenv("PATH")}
	res = runCLIWith(t, Options{Env: noHomeEnv}, "status")
	if res.Code != 2 || !strings.Contains(res.Err, "--home") {
		t.Errorf("HOME unset: code=%d err=%q", res.Code, res.Err)
	}
	// --home works without HOME/XDG.
	res = runCLIWith(t, Options{Env: noHomeEnv}, "--home", fixture.Dir, "info", "--json")
	if res.Code != 0 {
		t.Errorf("--home without HOME failed: code=%d err=%q", res.Code, res.Err)
	}
}

func TestUseRejectsSymlinkPointerWrites(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	opts := Options{Env: baseTestEnv(t, home)}
	ptrDir := filepath.Join(home, ".config", "feedstock-connector")
	ptr := filepath.Join(ptrDir, "current")
	target := filepath.Join(t.TempDir(), "target")
	writeTestFile(t, target, "/original\n", 0o600)
	if err := os.MkdirAll(ptrDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, ptr); err != nil {
		t.Fatal(err)
	}
	res := runCLIWith(t, opts, "use", fixture.Dir)
	if res.Code != 2 || !strings.Contains(res.Err, "符号链接") {
		t.Errorf("use with symlink pointer: code=%d err=%q", res.Code, res.Err)
	}
	if raw, _ := os.ReadFile(target); string(raw) != "/original\n" {
		t.Errorf("symlink target modified: %q", raw)
	}
	// Symlink pointer directory is also rejected.
	os.Remove(ptr)
	os.RemoveAll(ptrDir)
	realDir := filepath.Join(t.TempDir(), "real")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, ptrDir); err != nil {
		t.Fatal(err)
	}
	res = runCLIWith(t, opts, "use", fixture.Dir)
	if res.Code != 2 || !strings.Contains(res.Err, "符号链接") {
		t.Errorf("use with symlink pointer dir: code=%d err=%q", res.Code, res.Err)
	}
}

func TestIngestStdinPassthrough(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	toolDir := filepath.Join(t.TempDir(), "cli")
	writeAgentStub(t, toolDir, "feedstock-connector-ingest", 0)
	opts := Options{
		Env:          baseTestEnv(t, home, "AGENT_STDIN_ECHO=1"),
		AgentToolDir: toolDir,
		IO:           IO{Stdin: strings.NewReader("payload-from-stdin")},
	}
	res := runCLIWith(t, opts, "--home", fixture.Dir, "ingest", "--request", "-")
	if res.Code != 0 || !strings.Contains(res.Out, "payload-from-stdin") {
		t.Errorf("ingest stdin passthrough: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
}

func TestWindowsDefaultMCPPortFallback(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{kind: KindWindows})
	// Remove listen_port from config and CONNECTOR_PORT from install.env so the
	// Windows default (9045 -> MCP 9046) applies.
	rawCfg, _ := os.ReadFile(fixture.ConfigPath)
	var cfg map[string]any
	_ = jsonUnmarshal(string(rawCfg), &cfg)
	port, _ := cfg["listen_port"].(float64)
	delete(cfg, "listen_port")
	updated, _ := jsonMarshalIndent(cfg)
	writeTestFile(t, fixture.ConfigPath, string(updated), 0o600)
	rawEnv, _ := os.ReadFile(fixture.EnvPath)
	writeTestFile(t, fixture.EnvPath, strings.ReplaceAll(string(rawEnv), "CONNECTOR_PORT="+itoa(int(port)), "CONNECTOR_PORT="), 0o644)
	res := runCLIWith(t, Options{Env: baseTestEnv(t, home)}, "--home", fixture.Dir, "mcp", "config", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, "http://127.0.0.1:9046/mcp") {
		t.Errorf("windows default mcp port: code=%d out=%s err=%s", res.Code, res.Out, res.Err)
	}
	info := runCLIWith(t, Options{Env: baseTestEnv(t, home)}, "--home", fixture.Dir, "info", "--json")
	if info.Code != 0 || !strings.Contains(info.Out, `"mcp_url": "http://127.0.0.1:9046/mcp"`) {
		t.Errorf("windows default info mcp_url: code=%d out=%s err=%s", info.Code, info.Out, info.Err)
	}
}

func TestHiddenControlEntry(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	env := baseTestEnv(t, home)
	opts := Options{Env: env}
	// Hidden __control entry with leading --install-dir.
	res := runCLIWith(t, opts, "__control", "--install-dir", fixture.Dir, "info", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, fixture.Dir) {
		t.Fatalf("__control info: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	res = runCLIWith(t, opts, "__control", "--install-dir="+fixture.Dir, "status", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, `"install_kind": "standalone"`) {
		t.Errorf("__control --install-dir= status: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	// A user-supplied --install-dir after the command must not override the wrapper.
	res = runCLIWith(t, opts, "__control", "--install-dir", fixture.Dir, "status", "--install-dir", "/tmp/evil")
	if res.Code != 2 || !strings.Contains(res.Err, "参数") {
		t.Errorf("__control trailing --install-dir: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	// Control entry --timeout works through __control.
	res = runCLIWith(t, opts, "__control", "--install-dir", fixture.Dir, "start", "--timeout", "0")
	if res.Code != 2 || !strings.Contains(res.Err, "--timeout") {
		t.Errorf("__control start --timeout: code=%d err=%q", res.Code, res.Err)
	}
}

func TestMCPConfigDoesNotEchoArbitraryPortValue(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	rawCfg, _ := os.ReadFile(fixture.ConfigPath)
	var cfg map[string]any
	_ = jsonUnmarshal(string(rawCfg), &cfg)
	cfg["mcp_listen_port"] = "sensitive-value-not-a-port"
	updated, _ := jsonMarshalIndent(cfg)
	writeTestFile(t, fixture.ConfigPath, string(updated), 0o600)
	res := runCLIWith(t, Options{Env: baseTestEnv(t, home)}, "--home", fixture.Dir, "mcp", "config", "--json")
	if res.Code != 2 || res.Out != "" {
		t.Fatalf("invalid mcp port type: code=%d out=%q", res.Code, res.Out)
	}
	if strings.Contains(res.Err, "sensitive-value-not-a-port") {
		t.Errorf("error echoed arbitrary config value: %q", res.Err)
	}
	if !strings.Contains(res.Err, "mcp_listen_port") {
		t.Errorf("error missing field name: %q", res.Err)
	}
}

func TestControlEnvDoesNotLeakToSpawnedServe(t *testing.T) {
	home := t.TempDir()
	base := t.TempDir()
	listenPort := freePort(t)
	mcpPort := freePort(t)
	for mcpPort == listenPort {
		mcpPort = freePort(t)
	}
	fixture := newInstallAt(t, filepath.Join(base, "install"), installSpec{listenPort: listenPort, mcpPort: mcpPort})
	listenOn(t, listenPort)
	listenOn(t, mcpPort)
	// Fake connector refuses to run if control-entry env leaks into the child.
	script := filepath.Join(t.TempDir(), "fake-connector")
	writeTestFile(t, script, `#!/bin/sh
if [ -n "${FEEDSTOCK_CONNECTOR_CONTROL_ENTRY:-}" ]; then
  echo "control env leaked" >&2
  exit 9
fi
echo "connector listening env-clean"
trap 'exit 0' TERM INT
while true; do sleep 0.1; done
`, 0o755)
	env := baseTestEnv(t, home,
		"FEEDSTOCK_CONNECTOR_CONTROL_ENTRY=1",
		"FEEDSTOCK_CONNECTOR_INSTALL_DIR="+fixture.Dir,
	)
	opts := Options{Env: env, ConnectorBinary: script}
	res := runCLIWith(t, opts, "start")
	if res.Code != 0 || !strings.Contains(res.Out, "已启动") {
		outLog, _ := os.ReadFile(fixture.OutLog)
		errLog, _ := os.ReadFile(fixture.ErrLog)
		t.Fatalf("control start with env leak guard: code=%d out=%q err=%q outlog=%q errlog=%q", res.Code, res.Out, res.Err, outLog, errLog)
	}
	pid, _ := readPidFile(fixture.PidFile)
	_ = terminateProcess(pid, true)
	logsRaw, _ := os.ReadFile(fixture.OutLog)
	if !strings.Contains(string(logsRaw), "env-clean") {
		t.Errorf("child did not log clean env: %q", logsRaw)
	}
	// A spawned serve process would also work when a control env is inherited:
	// `serve --help` is dispatched in global mode even with the marker set.
	res = runCLIWith(t, opts, "serve", "--help")
	if res.Code != 0 || !strings.Contains(res.Out, "feedstock-connector serve --config") {
		t.Errorf("serve under control env: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
}

func TestBootstrapTakesPrecedenceOverControlEnv(t *testing.T) {
	home := t.TempDir()
	base := t.TempDir()
	dataDir := filepath.Join(base, "install", "data")
	env := baseTestEnv(t, home,
		"FEEDSTOCK_CONNECTOR_BOOTSTRAP=1",
		"FEEDSTOCK_CONNECTOR_CONTROL_ENTRY=1",
		"FEEDSTOCK_CONNECTOR_INSTALL_DIR="+filepath.Join(base, "install"),
	)
	var calls []SetupRequest
	opts := Options{
		Env: env,
		Setup: func(_ context.Context, req SetupRequest) int {
			calls = append(calls, req)
			return 0
		},
	}
	res := runCLIWith(t, opts, "setup", "--install-dir", dataDir, "--listen-port", "19999", "--mcp-port", "20005", "--no-install-system-ca", "--non-interactive")
	if res.Code != 0 || len(calls) != 1 {
		t.Fatalf("bootstrap under control env: code=%d calls=%d out=%q err=%q", res.Code, len(calls), res.Out, res.Err)
	}
	if !strings.Contains(strings.Join(calls[0].Args, "|"), "--install-dir|"+dataDir) {
		t.Errorf("bootstrap args lost: %v", calls[0].Args)
	}
}

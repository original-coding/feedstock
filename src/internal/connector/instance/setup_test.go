package instance

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSetupStandaloneDispatch(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	env := baseTestEnv(t, home)
	var calls []SetupRequest
	rc := 0
	opts := Options{
		Env: env,
		Setup: func(ctx context.Context, req SetupRequest) int {
			calls = append(calls, req)
			return rc
		},
	}

	// Global `setup --help` prints concise help without invoking the hook or requiring a TTY.
	help := runCLIWith(t, opts, "--home", fixture.Dir, "setup", "--help")
	if help.Code != 0 || !strings.Contains(help.Out, "用法: feedstock-connector setup") || !strings.Contains(help.Out, "示例:") {
		t.Errorf("setup --help: code=%d out=%q err=%q", help.Code, help.Out, help.Err)
	}
	if len(calls) != 0 {
		t.Errorf("setup --help invoked setup hook")
	}
	// `setup -- --help` also shows setup help.
	help2 := runCLIWith(t, opts, "--home", fixture.Dir, "setup", "--", "--help")
	if help2.Code != 0 || !strings.Contains(help2.Out, "用法: feedstock-connector setup") {
		t.Errorf("setup -- --help: code=%d out=%q err=%q", help2.Code, help2.Out, help2.Err)
	}

	// Managed layout flags are rejected before any setup work.
	for _, arg := range []string{"--install-dir", "--config", "--secrets-dir", "--storage-dir", "--listen-port"} {
		res := runCLIWith(t, opts, "--home", fixture.Dir, "setup", arg+"=/tmp/x")
		if res.Code != 2 || !strings.Contains(res.Err, arg) {
			t.Errorf("managed flag %s: code=%d err=%q", arg, res.Code, res.Err)
		}
	}
	if len(calls) != 0 {
		t.Errorf("managed flags invoked setup hook")
	}

	// Successful setup when stopped: hook gets args, no service start, next step printed.
	res := runCLIWith(t, opts, "--home", fixture.Dir, "setup", "--non-interactive", "--center-url", "https://center.example:8443", "--ca-fingerprint", "abc")
	if res.Code != 0 || !strings.Contains(res.Out, "连接器已完成配置") || !strings.Contains(res.Out, "feedstock-connector start") {
		t.Fatalf("setup success: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if len(calls) != 1 {
		t.Fatalf("setup hook calls = %d", len(calls))
	}
	if got := strings.Join(calls[0].Args, "|"); got != "--non-interactive|--center-url|https://center.example:8443|--ca-fingerprint|abc" {
		t.Errorf("setup hook args = %q", got)
	}
	if calls[0].Instance.Dir != fixture.Dir || calls[0].NonInteractive != true || calls[0].StdinIsTTY {
		t.Errorf("setup request fields wrong: %+v", calls[0])
	}

	// `--` separator is consumed and remaining args forwarded verbatim.
	calls = nil
	res = runCLIWith(t, opts, "--home", fixture.Dir, "setup", "--", "--non-interactive", "--after-dash", "x y")
	if res.Code != 0 {
		t.Fatalf("setup -- forwarding: code=%d err=%q", res.Code, res.Err)
	}
	if len(calls) != 1 || strings.Join(calls[0].Args, "|") != "--non-interactive|--after-dash|x y" {
		t.Errorf("setup -- args = %+v", calls)
	}

	// Failing setup propagates its exit code and does not restart.
	calls = nil
	rc = 1
	res = runCLIWith(t, opts, "--home", fixture.Dir, "setup", "--non-interactive")
	if res.Code != 1 || !strings.Contains(res.Err, "setup 失败（退出码 1）") {
		t.Errorf("failing setup: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	rc = 0

	// Control entry `setup --help` delegates to the full setup help via the hook.
	calls = nil
	ctrl := runControlWith(t, fixture.Dir, opts, "setup", "--help")
	if ctrl.Code != 0 || len(calls) != 1 || strings.Join(calls[0].Args, "|") != "--help" {
		t.Errorf("control setup --help: code=%d calls=%+v err=%q", ctrl.Code, calls, ctrl.Err)
	}
}

func TestSetupStandaloneRestartsOnlyWhenRunning(t *testing.T) {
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
	env := baseTestEnv(t, home)
	var hookPIDState string
	opts := Options{
		Env:             env,
		ConnectorBinary: script,
		Setup: func(ctx context.Context, req SetupRequest) int {
			if pid, ok := readPidFile(req.Instance.PidFile); ok {
				hookPIDState = "pid-file-present:" + itoa(pid)
			} else {
				hookPIDState = "pid-file-absent"
			}
			return 0
		},
	}
	if res := runCLIWith(t, opts, "--home", fixture.Dir, "start"); res.Code != 0 {
		t.Fatalf("start failed: %s", res.Err)
	}
	oldPID, _ := readPidFile(fixture.PidFile)

	res := runCLIWith(t, opts, "--home", fixture.Dir, "setup", "--non-interactive")
	if res.Code != 0 || !strings.Contains(res.Out, "已重新配置并重启") {
		t.Fatalf("running setup: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if hookPIDState != "pid-file-absent" {
		t.Errorf("service was not stopped before setup hook: %s", hookPIDState)
	}
	newPID, ok := readPidFile(fixture.PidFile)
	if !ok || newPID == oldPID {
		t.Errorf("setup did not restart a new process: old=%d new=%d", oldPID, newPID)
	}
	if alive, _ := probeProcess(oldPID); alive {
		t.Errorf("old process still alive after setup")
	}
	if alive, _ := probeProcess(newPID); !alive {
		t.Errorf("new process not alive after setup")
	}
	_ = terminateProcess(newPID, true)
}

func TestDefaultWiringSetupHelpAndCADownload(t *testing.T) {
	home := t.TempDir()
	caPEM := testCAPEM(t)
	fixture := newInstall(t, installSpec{caCertPEM: caPEM})
	opts := Options{Env: baseTestEnv(t, home)}

	// Control entry `setup --help` uses the real setup package help (default wiring).
	res := runControlWith(t, fixture.Dir, opts, "setup", "--help")
	if res.Code != 0 || !strings.Contains(res.Out, "--ca-fingerprint") || !strings.Contains(res.Out, "--install-dir") {
		t.Errorf("default setup help: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}

	// Default CA wiring: `ca download` exports the local CA without network/trust changes.
	outPath := filepath.Join(t.TempDir(), "exported ca.crt")
	res = runCLIWith(t, opts, "--home", fixture.Dir, "ca", "download", "--out", outPath, "--json")
	if res.Code != 0 {
		t.Fatalf("default ca download: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(res.Out), &payload); err != nil {
		t.Fatalf("ca download JSON invalid: %v\n%s", err, res.Out)
	}
	if payload["ca_file"] != outPath || payload["source"] != "instance" {
		t.Errorf("ca download payload = %v", payload)
	}
	if sha, _ := payload["sha256"].(string); len(sha) != 64 {
		t.Errorf("ca download sha256 = %v", payload["sha256"])
	}
	exported, err := os.ReadFile(outPath)
	if err != nil || string(exported) != string(caPEM) {
		t.Errorf("exported CA content mismatch: err=%v", err)
	}
	if _, err := os.Stat(fixture.CAFile); err != nil {
		t.Errorf("ca download modified instance CA: %v", err)
	}
}

func TestCADispatchArgsAndExitCode(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	var gotArgs []string
	var gotInst *Instance
	hookRC := 0
	opts := Options{
		Env: baseTestEnv(t, home),
		CA: func(_ context.Context, req CARequest) int {
			gotArgs = append([]string{}, req.Args...)
			gotInst = req.Instance
			return hookRC
		},
	}
	res := runCLIWith(t, opts, "--home", fixture.Dir, "ca", "trust", "--yes", "--json")
	if res.Code != 0 || gotInst == nil || gotInst.Dir != fixture.Dir || strings.Join(gotArgs, "|") != "trust|--yes|--json" {
		t.Errorf("ca trust dispatch: code=%d args=%v inst=%v err=%q", res.Code, gotArgs, gotInst, res.Err)
	}
	res = runCLIWith(t, opts, "--home", fixture.Dir, "ca", "download", "--out", "./x.crt", "--force")
	if res.Code != 0 || strings.Join(gotArgs, "|") != "download|--out|./x.crt|--force" {
		t.Errorf("ca download dispatch: code=%d args=%v err=%q", res.Code, gotArgs, res.Err)
	}
	hookRC = 7
	res = runCLIWith(t, opts, "--home", fixture.Dir, "ca", "trust", "--yes")
	if res.Code != 7 {
		t.Errorf("ca exit passthrough = %d, want 7", res.Code)
	}
}

func TestContainerSetupMappingAndTrust(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{kind: KindContainer})
	dockerDir := t.TempDir()
	_, state := writeFakeDocker(t, dockerDir)
	logPath := filepath.Join(dockerDir, "docker.log")
	env := baseTestEnv(t, home,
		"PATH="+dockerDir+":"+os.Getenv("PATH"),
		"FAKE_DOCKER_STATE="+state,
		"FAKE_DOCKER_LOG="+logPath,
	)
	var containerReqs []SetupRequest
	var caReqs []CARequest
	opts := Options{
		Env: env,
		ContainerSetup: func(_ context.Context, req SetupRequest) int {
			containerReqs = append(containerReqs, req)
			return 0
		},
		CA: func(_ context.Context, req CARequest) int {
			caReqs = append(caReqs, req)
			return 0
		},
	}

	// --install-system-ca maps to host trust and is stripped from container args.
	res := runCLIWith(t, opts, "--home", fixture.Dir, "setup", "--non-interactive", "--install-system-ca", "--center-url", "https://center.example:8443")
	if res.Code != 0 || !strings.Contains(res.Out, "已重新配置并重启") {
		t.Fatalf("container setup: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if len(containerReqs) != 1 {
		t.Fatalf("ContainerSetup calls = %d", len(containerReqs))
	}
	req := containerReqs[0]
	joined := strings.Join(req.Args, "|")
	if strings.Contains(joined, "--install-system-ca") || !strings.Contains(joined, "--no-install-system-ca") || !strings.Contains(joined, "--center-url|https://center.example:8443") {
		t.Errorf("container args transformation wrong: %q", joined)
	}
	if req.HostTrustMode != "yes" || !req.NonInteractive {
		t.Errorf("container setup request flags: %+v", req)
	}
	if len(caReqs) != 1 || strings.Join(caReqs[0].Args, "|") != "trust|--yes" {
		t.Errorf("host trust ca args = %+v", caReqs)
	}
	logsRaw, _ := os.ReadFile(logPath)
	if !strings.Contains(string(logsRaw), "up -d") {
		t.Errorf("container was not started after setup: %s", logsRaw)
	}

	// --no-install-system-ca skips host trust and records CA_TRUST_STATE=skipped.
	containerReqs, caReqs = nil, nil
	res = runCLIWith(t, opts, "--home", fixture.Dir, "setup", "--non-interactive", "--no-install-system-ca")
	if res.Code != 0 || !strings.Contains(res.Out, "系统信任: 已跳过") {
		t.Fatalf("container setup skip trust: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if len(containerReqs) != 1 || containerReqs[0].HostTrustMode != "no" {
		t.Errorf("skip trust container request: %+v", containerReqs)
	}
	if len(caReqs) != 0 {
		t.Errorf("skip trust invoked CA hook: %+v", caReqs)
	}
	envRaw, _ := os.ReadFile(fixture.EnvPath)
	if !strings.Contains(string(envRaw), "CA_TRUST_STATE=skipped") {
		t.Errorf("install.env missing CA_TRUST_STATE=skipped:\n%s", envRaw)
	}

	// Both trust flags conflict.
	containerReqs, caReqs = nil, nil
	res = runCLIWith(t, opts, "--home", fixture.Dir, "setup", "--non-interactive", "--install-system-ca", "--no-install-system-ca")
	if res.Code != 2 || !strings.Contains(res.Err, "不能同时使用") || len(containerReqs) != 0 {
		t.Errorf("trust flag conflict: code=%d err=%q hook=%d", res.Code, res.Err, len(containerReqs))
	}

	// Interactive (no TTY) requires --non-interactive.
	res = runCLIWith(t, opts, "--home", fixture.Dir, "setup")
	if res.Code != 2 || !strings.Contains(res.Err, "--non-interactive") || len(containerReqs) != 0 {
		t.Errorf("container setup without TTY: code=%d err=%q", res.Code, res.Err)
	}

	// Interactive TTY: auto trust asks (no --yes).
	tty := true
	ttyOpts := opts
	ttyOpts.StdinIsTTY = &tty
	ttyOpts.StdoutIsTTY = &tty
	containerReqs, caReqs = nil, nil
	res = runCLIWith(t, ttyOpts, "--home", fixture.Dir, "setup")
	if res.Code != 0 {
		t.Fatalf("container interactive setup: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if len(containerReqs) != 1 || containerReqs[0].HostTrustMode != "auto" || containerReqs[0].NonInteractive {
		t.Errorf("interactive container request: %+v", containerReqs)
	}
	if len(caReqs) != 1 || strings.Join(caReqs[0].Args, "|") != "trust" {
		t.Errorf("interactive auto trust args = %+v", caReqs)
	}

	// Failing container setup propagates the exit code and skips trust/start.
	containerReqs, caReqs = nil, nil
	failingOpts := opts
	failingOpts.ContainerSetup = func(_ context.Context, req SetupRequest) int {
		containerReqs = append(containerReqs, req)
		return 5
	}
	res = runCLIWith(t, failingOpts, "--home", fixture.Dir, "setup", "--non-interactive")
	if res.Code != 5 || !strings.Contains(res.Err, "setup 失败（退出码 5）") || len(caReqs) != 0 {
		t.Errorf("failing container setup: code=%d err=%q ca=%d", res.Code, res.Err, len(caReqs))
	}
}

func TestContainerSetupOneShotDockerCommand(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{kind: KindContainer, listenPort: 19888})
	dockerDir := t.TempDir()
	_, state := writeFakeDocker(t, dockerDir)
	logPath := filepath.Join(dockerDir, "docker.log")
	env := baseTestEnv(t, home,
		"PATH="+dockerDir+":"+os.Getenv("PATH"),
		"FAKE_DOCKER_STATE="+state,
		"FAKE_DOCKER_LOG="+logPath,
	)
	var caArgs []string
	opts := Options{
		Env: env,
		CA: func(_ context.Context, req CARequest) int {
			caArgs = append([]string{}, req.Args...)
			return 0
		},
	}
	res := runCLIWith(t, opts, "--home", fixture.Dir, "setup", "--non-interactive", "--center-url", "https://center.example:8443")
	if res.Code != 0 {
		t.Fatalf("one-shot container setup: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	logsRaw, _ := os.ReadFile(logPath)
	line := ""
	for _, l := range strings.Split(string(logsRaw), "\n") {
		if strings.HasPrefix(l, "run ") {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("docker run not invoked: %s", logsRaw)
	}
	for _, want := range []string{
		"--rm", "--pull=never", "--network host",
		"-e FEEDSTOCK_CONNECTOR_BOOTSTRAP=1",
		"-v " + fixture.DataDir + ":/data",
		"feedstock-test-connector:0.1.0",
		"setup --install-dir /data --listen-port 19888",
		"--mcp-port 19889",
		"--center-url https://center.example:8443",
		"--no-install-system-ca",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("docker run args missing %q:\n%s", want, line)
		}
	}
	if strings.Contains(line, "--install-system-ca") && !strings.Contains(line, "--no-install-system-ca") {
		t.Errorf("docker run args contain wrong trust flag: %s", line)
	}
	if strings.Join(caArgs, "|") != "trust|--yes" {
		t.Errorf("auto trust non-interactive args = %v", caArgs)
	}
	// CA_TRUST_STATE was updated by the CA hook in real wiring; here only check start.
	if !strings.Contains(string(logsRaw), "up -d") {
		t.Errorf("container not started after one-shot setup: %s", logsRaw)
	}
	_ = time.Second

	// Saved custom MCP port is forwarded; an explicit user --mcp-port wins.
	custom := newInstall(t, installSpec{kind: KindContainer, listenPort: 19990, mcpPort: 20010})
	writeTestFile(t, logPath, "", 0o644)
	res = runCLIWith(t, opts, "--home", custom.Dir, "setup", "--non-interactive")
	if res.Code != 0 {
		t.Fatalf("custom mcp one-shot setup: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	logsRaw, _ = os.ReadFile(logPath)
	line = ""
	for _, l := range strings.Split(string(logsRaw), "\n") {
		if strings.HasPrefix(l, "run ") {
			line = l
		}
	}
	if !strings.Contains(line, "--mcp-port 20010") {
		t.Errorf("saved custom MCP port not forwarded: %s", line)
	}
	writeTestFile(t, logPath, "", 0o644)
	res = runCLIWith(t, opts, "--home", custom.Dir, "setup", "--non-interactive", "--mcp-port", "20020")
	if res.Code != 0 {
		t.Fatalf("override mcp one-shot setup: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	logsRaw, _ = os.ReadFile(logPath)
	line = ""
	for _, l := range strings.Split(string(logsRaw), "\n") {
		if strings.HasPrefix(l, "run ") {
			line = l
		}
	}
	if strings.Count(line, "--mcp-port") != 1 || !strings.Contains(line, "--mcp-port 20020") {
		t.Errorf("user --mcp-port not respected exactly once: %s", line)
	}
}

func TestSetupSyncsMCPPortToInstallEnv(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	opts := Options{
		Env: baseTestEnv(t, home),
		Setup: func(_ context.Context, req SetupRequest) int {
			raw, err := os.ReadFile(req.Instance.ConfigPath)
			if err != nil {
				t.Errorf("read config: %v", err)
				return 1
			}
			var cfg map[string]any
			if err := json.Unmarshal(raw, &cfg); err != nil {
				t.Errorf("parse config: %v", err)
				return 1
			}
			cfg["mcp_listen_port"] = 20005
			updated, _ := json.MarshalIndent(cfg, "", "  ")
			if err := os.WriteFile(req.Instance.ConfigPath, updated, 0o600); err != nil {
				t.Errorf("write config: %v", err)
				return 1
			}
			return 0
		},
	}
	res := runCLIWith(t, opts, "--home", fixture.Dir, "setup", "--non-interactive")
	if res.Code != 0 {
		t.Fatalf("setup: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	envRaw, _ := os.ReadFile(fixture.EnvPath)
	if !strings.Contains(string(envRaw), "MCP_PORT=20005") {
		t.Errorf("install.env MCP_PORT not synced:\n%s", envRaw)
	}
	info := runCLIWith(t, opts, "--home", fixture.Dir, "info", "--json")
	if !strings.Contains(info.Out, `"mcp_url": "http://127.0.0.1:20005/mcp"`) {
		t.Errorf("info after setup sync: %s", info.Out)
	}
}

package instance

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func listenOn(t *testing.T, port int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:"+itoa(port))
	if err != nil {
		t.Fatalf("listen %d: %v", port, err)
	}
	t.Cleanup(func() { _ = ln.Close() })
}

func TestStandaloneStartStopRestartLogs(t *testing.T) {
	home := t.TempDir()
	script := writeFakeConnector(t, t.TempDir())
	listenPort := freePort(t)
	mcpPort := freePort(t)
	for mcpPort == listenPort {
		mcpPort = freePort(t)
	}
	fixture := newInstall(t, installSpec{listenPort: listenPort, mcpPort: mcpPort})
	listenOn(t, listenPort)
	listenOn(t, mcpPort)
	env := baseTestEnv(t, home)
	opts := Options{Env: env, ConnectorBinary: script}

	res := runCLIWith(t, opts, "--home", fixture.Dir, "start")
	if res.Code != 0 || !strings.Contains(res.Out, "已启动") {
		t.Fatalf("start: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	pid1, ok := readPidFile(fixture.PidFile)
	if !ok || pid1 <= 1 {
		t.Fatalf("pid file missing/invalid")
	}
	if alive, _ := probeProcess(pid1); !alive {
		t.Fatalf("connector process not alive")
	}
	if _, err := os.Stat(fixture.OutLog); err != nil {
		t.Errorf("out log not created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fixture.DataDir, "secrets", "pat.txt")); err != nil {
		t.Errorf("start removed data: %v", err)
	}

	// Idempotent start.
	res = runCLIWith(t, opts, "--home", fixture.Dir, "start")
	if res.Code != 0 || !strings.Contains(res.Out, "已在运行") {
		t.Errorf("start idempotent: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if pidAgain, _ := readPidFile(fixture.PidFile); pidAgain != pid1 {
		t.Errorf("idempotent start changed pid: %d -> %d", pid1, pidAgain)
	}

	// status reports running.
	res = runCLIWith(t, opts, "--home", fixture.Dir, "status", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, `"process_state": "running"`) {
		t.Errorf("status running: code=%d out=%s", res.Code, res.Out)
	}

	// logs tail includes the start line; --lines 0 emits nothing.
	res = runCLIWith(t, opts, "--home", fixture.Dir, "logs", "--lines", "5")
	if res.Code != 0 || !strings.Contains(res.Out, "connector listening") {
		t.Errorf("logs: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	res = runCLIWith(t, opts, "--home", fixture.Dir, "logs", "--lines", "0")
	if res.Code != 0 || res.Out != "" {
		t.Errorf("logs --lines 0: code=%d out=%q", res.Code, res.Out)
	}

	// restart stops old and starts a new process.
	res = runCLIWith(t, opts, "--home", fixture.Dir, "restart")
	if res.Code != 0 || !strings.Contains(res.Out, "已启动") {
		t.Fatalf("restart: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	pid2, ok := readPidFile(fixture.PidFile)
	if !ok || pid2 == pid1 {
		t.Errorf("restart pid: old=%d new=%d ok=%v", pid1, pid2, ok)
	}
	time.Sleep(100 * time.Millisecond)
	if alive, _ := probeProcess(pid1); alive {
		t.Errorf("restart left old process alive")
	}
	if alive, _ := probeProcess(pid2); !alive {
		t.Errorf("restart left new process dead")
	}

	// stop terminates, cleans pid, preserves data.
	res = runCLIWith(t, opts, "--home", fixture.Dir, "stop")
	if res.Code != 0 || !strings.Contains(res.Out, "已停止") {
		t.Fatalf("stop: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if alive, _ := probeProcess(pid2); alive {
		t.Errorf("stop did not terminate process")
	}
	if _, err := os.Lstat(fixture.PidFile); err == nil {
		t.Errorf("stop left pid file")
	}
	if _, err := os.Stat(filepath.Join(fixture.DataDir, "secrets", "pat.txt")); err != nil {
		t.Errorf("stop removed data: %v", err)
	}
	res = runCLIWith(t, opts, "--home", fixture.Dir, "stop")
	if res.Code != 0 || !strings.Contains(res.Out, "未运行") {
		t.Errorf("stop when stopped: code=%d out=%q", res.Code, res.Out)
	}
	// restart when stopped starts.
	res = runCLIWith(t, opts, "--home", fixture.Dir, "restart")
	if res.Code != 0 || !strings.Contains(res.Out, "已启动") {
		t.Errorf("restart when stopped: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	pid3, _ := readPidFile(fixture.PidFile)
	_ = terminateProcess(pid3, true)
}

func TestStandaloneStartFailuresAndTimeout(t *testing.T) {
	home := t.TempDir()
	script := writeFakeConnector(t, t.TempDir())

	// Exit-early process: start fails with exit 1, pid cleaned, log tail included.
	failing := filepath.Join(t.TempDir(), "feedstock-connector-fail")
	writeTestFile(t, failing, "#!/bin/sh\necho boom-on-stderr >&2\nexit 3\n", 0o755)
	fixture := newInstall(t, installSpec{})
	opts := Options{Env: baseTestEnv(t, home), ConnectorBinary: failing}
	res := runControlWith(t, fixture.Dir, opts, "start", "--timeout", "5")
	if res.Code != 1 || !strings.Contains(res.Err, "连接器启动失败") || !strings.Contains(res.Err, "boom-on-stderr") {
		t.Errorf("early exit start: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if _, err := os.Lstat(fixture.PidFile); err == nil {
		t.Errorf("pid file not cleaned after early exit")
	}

	// Timeout: process stays alive but ports never listen.
	timeoutPort := freePort(t)
	mcpTimeout := freePort(t)
	for mcpTimeout == timeoutPort {
		mcpTimeout = freePort(t)
	}
	timeoutFixture := newInstall(t, installSpec{listenPort: timeoutPort, mcpPort: mcpTimeout})
	opts = Options{Env: baseTestEnv(t, home), ConnectorBinary: script}
	start := time.Now()
	res = runControlWith(t, timeoutFixture.Dir, opts, "start", "--timeout", "1")
	if res.Code != 1 || !strings.Contains(res.Err, "未就绪") {
		t.Errorf("timeout start: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if time.Since(start) > 8*time.Second {
		t.Errorf("timeout took too long: %v", time.Since(start))
	}
	pid, ok := readPidFile(timeoutFixture.PidFile)
	if !ok {
		t.Errorf("pid file missing after timeout")
	} else {
		_ = terminateProcess(pid, true)
	}
}

func TestStaleTaskDirsCleanedOnStart(t *testing.T) {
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

	old := time.Now().Add(-2 * time.Hour)
	for _, rootName := range []string{".ingest-tmp", ".download-tmp"} {
		root := filepath.Join(fixture.DataDir, rootName)
		if err := os.MkdirAll(root, 0o700); err != nil {
			t.Fatal(err)
		}
		// stale dir
		stale := filepath.Join(root, "stale")
		writeTestFile(t, filepath.Join(stale, "payload"), "x", 0o600)
		_ = os.Chtimes(stale, old, old)
		// stale dir with live owner
		active := filepath.Join(root, "active")
		writeTestFile(t, filepath.Join(active, ".owner-pid"), itoa(os.Getpid())+"\n", 0o600)
		writeTestFile(t, filepath.Join(active, "payload"), "y", 0o600)
		_ = os.Chtimes(active, old, old)
		// fresh dir
		fresh := filepath.Join(root, "fresh")
		writeTestFile(t, filepath.Join(fresh, "payload"), "z", 0o600)
	}

	res := runCLIWith(t, opts, "--home", fixture.Dir, "start")
	if res.Code != 0 {
		t.Fatalf("start with stale dirs: code=%d err=%s", res.Code, res.Err)
	}
	pid, _ := readPidFile(fixture.PidFile)
	_ = terminateProcess(pid, true)
	for _, rootName := range []string{".ingest-tmp", ".download-tmp"} {
		root := filepath.Join(fixture.DataDir, rootName)
		if _, err := os.Stat(filepath.Join(root, "stale")); !os.IsNotExist(err) {
			t.Errorf("%s/stale not removed", rootName)
		}
		if _, err := os.Stat(filepath.Join(root, "active")); err != nil {
			t.Errorf("%s/active with live owner was removed", rootName)
		}
		if _, err := os.Stat(filepath.Join(root, "fresh")); err != nil {
			t.Errorf("%s/fresh was removed", rootName)
		}
	}
}

func TestContainerLifecycle(t *testing.T) {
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
	opts := Options{Env: env}

	res := runCLIWith(t, opts, "--home", fixture.Dir, "start", "--timeout", "5")
	// Global CLI start rejects --timeout; use control entry for timeout form.
	if res.Code != 2 {
		t.Errorf("global start --timeout should fail, got %d", res.Code)
	}
	res = runCLIWith(t, opts, "--home", fixture.Dir, "start")
	if res.Code != 0 || !strings.Contains(res.Out, "已启动") {
		t.Fatalf("container start: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	logsRaw, _ := os.ReadFile(logPath)
	if !strings.Contains(string(logsRaw), "compose -p test-project") || !strings.Contains(string(logsRaw), "up -d") {
		t.Errorf("docker start args wrong: %s", logsRaw)
	}
	if stateRaw, _ := os.ReadFile(filepath.Join(state, "container.state")); strings.TrimSpace(string(stateRaw)) != "running" {
		t.Errorf("fake container not running: %q", stateRaw)
	}

	// restart uses down --remove-orphans (never --volumes) then up -d.
	writeTestFile(t, logPath, "", 0o644)
	res = runControlWith(t, fixture.Dir, opts, "restart", "--timeout", "5")
	if res.Code != 0 || !strings.Contains(res.Out, "已启动") {
		t.Fatalf("container restart: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	logsRaw, _ = os.ReadFile(logPath)
	if !strings.Contains(string(logsRaw), "down --remove-orphans") || !strings.Contains(string(logsRaw), "up -d") || strings.Contains(string(logsRaw), "--volumes") {
		t.Errorf("docker restart args wrong: %s", logsRaw)
	}

	res = runCLIWith(t, opts, "--home", fixture.Dir, "logs", "--lines", "5")
	if res.Code != 0 || !strings.Contains(res.Out, "container log line") {
		t.Errorf("container logs: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}

	res = runCLIWith(t, opts, "--home", fixture.Dir, "stop")
	if res.Code != 0 || !strings.Contains(res.Out, "已停止") {
		t.Fatalf("container stop: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	logsRaw, _ = os.ReadFile(logPath)
	if !strings.Contains(string(logsRaw), "down --remove-orphans") || strings.Contains(string(logsRaw), "--volumes") {
		t.Errorf("docker stop args wrong: %s", logsRaw)
	}
	if _, err := os.Stat(filepath.Join(fixture.DataDir, "secrets", "pat.txt")); err != nil {
		t.Errorf("container stop removed data: %v", err)
	}

	// Docker unavailable: start fails with an actionable hint; status degrades.
	os.Remove(filepath.Join(state, "daemon.ok"))
	writeTestFile(t, logPath, "", 0o644)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "start")
	if res.Code != 1 || !strings.Contains(res.Err, "Docker") {
		t.Errorf("start without Docker: code=%d err=%q", res.Code, res.Err)
	}
	res = runCLIWith(t, opts, "--home", fixture.Dir, "logs")
	if res.Code != 1 || !strings.Contains(res.Err, "Docker") {
		t.Errorf("logs without Docker: code=%d err=%q", res.Code, res.Err)
	}
}

func TestControlEntryWrapperLifecycle(t *testing.T) {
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
	env := baseTestEnv(t, home,
		"FEEDSTOCK_CONNECTOR_CONTROL_ENTRY=1",
		"FEEDSTOCK_CONNECTOR_INSTALL_DIR="+fixture.Dir,
	)
	opts := Options{Env: env, ConnectorBinary: script}

	res := runCLIWith(t, opts, "start")
	if res.Code != 0 || !strings.Contains(res.Out, "已启动") {
		t.Fatalf("control start: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	pid, ok := readPidFile(fixture.PidFile)
	if !ok {
		t.Fatalf("control start did not write pid")
	}
	res = runCLIWith(t, opts, "status", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, `"process_state": "running"`) {
		t.Errorf("control status: code=%d out=%s", res.Code, res.Out)
	}
	res = runCLIWith(t, opts, "logs", "--lines", "5")
	if res.Code != 0 || !strings.Contains(res.Out, "connector listening") {
		t.Errorf("control logs: code=%d out=%q", res.Code, res.Out)
	}
	res = runCLIWith(t, opts, "stop")
	if res.Code != 0 || !strings.Contains(res.Out, "已停止") {
		t.Errorf("control stop: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if alive, _ := probeProcess(pid); alive {
		t.Errorf("control stop did not terminate process")
	}
	res = runCLIWith(t, opts, "uninstall", "--yes")
	if res.Code != 0 || !strings.Contains(res.Out, "卸载完成") {
		t.Errorf("control uninstall: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	if _, err := os.Stat(fixture.DataDir); err != nil {
		t.Errorf("control uninstall removed data: %v", err)
	}
	if _, err := os.Stat(fixture.Control); err == nil {
		t.Errorf("control uninstall left control entry")
	}
}

func TestStopDoesNotKillOtherInstanceConnector(t *testing.T) {
	home := t.TempDir()
	a := newInstall(t, installSpec{})
	b := newInstall(t, installSpec{})
	script := writeFakeConnector(t, t.TempDir())
	bPID := spawnScript(t, script, "serve", "--config", b.ConfigPath)
	writePidFile(a.PidFile, bPID)
	opts := Options{Env: baseTestEnv(t, home)}
	res := runCLIWith(t, opts, "--home", a.Dir, "status", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, `"process_state": "stopped"`) {
		t.Errorf("other-instance pid should report stopped: code=%d out=%s", res.Code, res.Out)
	}
	res = runCLIWith(t, opts, "--home", a.Dir, "stop")
	if res.Code != 0 || !strings.Contains(res.Out, "未终止该进程") {
		t.Errorf("stop other-instance pid: code=%d out=%q err=%q", res.Code, res.Out, res.Err)
	}
	time.Sleep(100 * time.Millisecond)
	if alive, _ := probeProcess(bPID); !alive {
		t.Errorf("stop killed another instance's connector process")
	}
}

func TestLogsFollow(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	if err := os.MkdirAll(fixture.LogDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, fixture.OutLog, "line1\n", 0o644)
	var out, errBuf syncBuffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, []string{"--home", fixture.Dir, "logs", "--lines", "1", "-f"}, Options{
			Env:         baseTestEnv(t, home),
			IO:          IO{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errBuf},
			StdinIsTTY:  boolPtr(false),
			StdoutIsTTY: boolPtr(false),
		})
	}()
	waitFor := func(needle string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(out.String(), needle) {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatalf("logs follow did not output %q; got %q err=%q", needle, out.String(), errBuf.String())
	}
	waitFor("line1")
	f, err := os.OpenFile(fixture.OutLog, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("line2\n")
	_ = f.Close()
	waitFor("line2")
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("logs follow exit = %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("logs follow did not stop on context cancellation")
	}
}

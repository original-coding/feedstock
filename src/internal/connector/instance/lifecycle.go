package instance

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	defaultStandaloneTimeout = 30 * time.Second
	defaultContainerTimeout  = 60 * time.Second
	defaultStopTimeout       = 15 * time.Second
	stopKillTimeout          = 5 * time.Second
	defaultLogsLines         = 100
)

type ownership int

const (
	ownershipUnknown ownership = iota
	ownershipOwned
	ownershipForeign
)

func normalizeCmdline(value string) string {
	value = strings.ReplaceAll(value, "\\", "/")
	if isWindows() {
		value = strings.ToLower(value)
	}
	return value
}

// connectorCommandMatches classifies a process command line against the
// instance's configuration path. The config path is the strong instance
// identity; a known connector marker is also required so a stale pid cannot
// capture an unrelated process that merely has the path in its arguments.
func connectorCommandMatches(cmdline string, inst *Instance, extraBinary string) ownership {
	if strings.TrimSpace(cmdline) == "" {
		return ownershipForeign
	}
	cmd := normalizeCmdline(cmdline)
	cfg := normalizeCmdline(inst.ConfigPath)
	if cfg == "" || !strings.Contains(cmd, cfg) {
		return ownershipForeign
	}
	markers := []string{"server.js", "feedstock-connector", "connector.cmd", "connector.ps1", "connector.sh", "connector-tray", " serve", "serve "}
	if extraBinary != "" {
		if norm := normalizeCmdline(extraBinary); norm != "" && strings.Contains(cmd, norm) {
			return ownershipOwned
		}
	}
	for _, marker := range markers {
		if strings.Contains(cmd, normalizeCmdline(marker)) {
			return ownershipOwned
		}
	}
	return ownershipUnknown
}

func trayCommandMatches(cmdline string, inst *Instance) ownership {
	if strings.TrimSpace(cmdline) == "" {
		return ownershipForeign
	}
	cmd := normalizeCmdline(cmdline)
	trayScript := normalizeCmdline(filepath.Join(inst.AppDir, "feedstock-connector-tray.ps1"))
	trayCmd := normalizeCmdline(filepath.Join(inst.AppDir, "feedstock-connector-tray.cmd"))
	if strings.Contains(cmd, trayScript) || strings.Contains(cmd, trayCmd) {
		return ownershipOwned
	}
	installDir := normalizeCmdline(inst.Dir)
	if installDir != "" && strings.Contains(cmd, installDir) && (strings.Contains(cmd, "tray") || strings.Contains(cmd, "powershell")) {
		return ownershipOwned
	}
	return ownershipForeign
}

// inspectConnectorPID checks the pid file and process ownership.
func (c *runContext) inspectConnectorPID(inst *Instance) (pid int, state string, owned ownership) {
	pid, ok := readPidFile(inst.PidFile)
	if !ok {
		return 0, "", ownershipUnknown
	}
	alive, known := probeProcess(pid)
	if known && !alive {
		return pid, processStopped, ownershipForeign
	}
	if !known {
		return pid, processUnknown, ownershipUnknown
	}
	cmdline, cmdKnown := processCommandLine(pid)
	if !cmdKnown {
		return pid, processUnknown, ownershipUnknown
	}
	owned = connectorCommandMatches(cmdline, inst, c.opts.ConnectorBinary)
	switch owned {
	case ownershipOwned:
		return pid, processRunning, ownershipOwned
	case ownershipForeign:
		return pid, processStopped, ownershipForeign
	default:
		return pid, processUnknown, ownershipUnknown
	}
}

func (c *runContext) detectProcessState(inst *Instance) (string, bool) {
	switch inst.Kind {
	case KindContainer:
		dockerOK := c.dockerAvailable(context.Background())
		imageOK := false
		if dockerOK {
			imageOK = c.containerImageAvailable(context.Background(), inst)
		}
		notice := !(dockerOK && imageOK)
		state, _ := c.containerProcessState(context.Background(), inst)
		return state, notice
	case KindWindows:
		_, state, _ := c.inspectConnectorPID(inst)
		if state == "" {
			return processStopped, false
		}
		return state, false
	default:
		_, state, _ := c.inspectConnectorPID(inst)
		if state == "" {
			return processStopped, false
		}
		return state, false
	}
}

// resolveConnectorCommand returns the command used to start standalone serve.
func (c *runContext) resolveConnectorCommand(inst *Instance) (name string, args []string, ok bool) {
	configPath := inst.ConfigPath
	if c.opts.ConnectorBinary != "" {
		binary := c.opts.ConnectorBinary
		return binary, []string{"serve", "--config", configPath}, true
	}
	candidates := []string{
		filepath.Join(inst.AppDir, "bin", "feedstock-connector"),
		filepath.Join(inst.AppDir, "bin", "feedstock-connector.exe"),
		filepath.Join(inst.AppDir, "feedstock-connector"),
		filepath.Join(inst.AppDir, "feedstock-connector.exe"),
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, []string{"serve", "--config", configPath}, true
		}
	}
	// Baseline Node layout: app/runtime/bin/node + app/dist/server.js.
	node := filepath.Join(inst.AppDir, "runtime", "bin", "node")
	if isWindows() {
		node = filepath.Join(inst.AppDir, "runtime", "node.exe")
	}
	serverJS := filepath.Join(inst.AppDir, "dist", "server.js")
	if fileExistsRegular(node) && fileExistsRegular(serverJS) {
		return node, []string{serverJS, "--config", configPath}, true
	}
	// Fallback: the running binary itself, when it is the connector binary.
	if exe, err := os.Executable(); err == nil {
		base := strings.ToLower(filepath.Base(exe))
		if base == "feedstock-connector" || base == "feedstock-connector.exe" {
			return exe, []string{"serve", "--config", configPath}, true
		}
	}
	return "", nil, false
}

func (c *runContext) startStandalone(ctx context.Context, inst *Instance, timeout time.Duration) (string, *CLIError) {
	cfg, cfgErr := loadStrictConfig(inst)
	if cfgErr != nil {
		return "", cfgErr
	}
	name, args, ok := c.resolveConnectorCommand(inst)
	if !ok {
		return "", runtimeErr("缺少连接器服务入口：未找到 "+inst.AppDir+" 下的连接器二进制或运行时。", "请重新运行连接器安装器恢复安装。")
	}
	if pid, state, _ := c.inspectConnectorPID(inst); state == processRunning {
		return fmt.Sprintf("连接器已在运行（pid %d）；数据目录已保留。\n", pid), nil
	} else if state == processUnknown && pid > 0 {
		return "", runtimeErr(fmt.Sprintf("pid 文件指向的进程无法确认归属（pid %d）；为避免重复启动，未启动新进程。", pid), "请确认进程状态后重试，或运行 feedstock-connector stop 清理陈旧 pid 文件。")
	}
	if err := os.MkdirAll(filepath.Dir(inst.PidFile), 0o700); err != nil {
		return "", runtimeErr("无法创建运行目录："+filepath.Dir(inst.PidFile), "请检查安装目录权限后重试：feedstock-connector start")
	}
	if err := os.MkdirAll(inst.LogDir, 0o755); err != nil {
		return "", runtimeErr("无法创建日志目录："+inst.LogDir, "请检查安装目录权限后重试：feedstock-connector start")
	}
	cleanupStaleTaskDirs(inst, c.now(), defaultStaleTaskAge)

	pid, err := startDetached(name, args, c.childEnv(), inst.Dir, inst.OutLog, inst.ErrLog)
	if err != nil {
		return "", runtimeErr("无法启动连接器进程："+err.Error(), "请检查安装文件与权限后重试：feedstock-connector start")
	}
	if err := writePidFile(inst.PidFile, pid); err != nil {
		_ = terminateProcess(pid, true)
		return "", runtimeErr("无法写入 pid 文件："+inst.PidFile, "请检查安装目录权限后重试：feedstock-connector start")
	}
	ready, exited := c.waitStandaloneReady(ctx, cfg.ListenHost, cfg.ListenPort, cfg.MCPListenPort, pid, timeout)
	if ready {
		return fmt.Sprintf("连接器已启动（pid %d）。\n下一步：feedstock-connector status\n", pid), nil
	}
	if exited {
		_ = os.Remove(inst.PidFile)
		return "", &CLIError{
			Code:    1,
			Message: "连接器启动失败（进程已退出）。",
			Details: logTailString(inst, 20),
			Hint:    "查看日志：feedstock-connector logs --lines 100",
		}
	}
	return "", runtimeErr(fmt.Sprintf("连接器在 %d 秒内未就绪（本地端口未监听）。", int(timeout.Seconds())), "查看日志：feedstock-connector logs --lines 100")
}

func (c *runContext) waitStandaloneReady(ctx context.Context, listenHost string, listenPort, mcpPort, pid int, timeout time.Duration) (ready bool, exited bool) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return false, false
		}
		if alive, known := probeProcess(pid); known && !alive {
			return false, true
		}
		if probePorts(listenHost, listenPort, mcpPort) {
			// Confirm the process is still alive right after the ports answer.
			if alive, known := probeProcess(pid); !known || alive {
				return true, false
			}
			return false, true
		}
		if !sleepCtx(ctx, 200*time.Millisecond) {
			return false, false
		}
	}
	return false, false
}

func (c *runContext) stopStandalone(ctx context.Context, inst *Instance) (string, *CLIError) {
	pid, ok := readPidFile(inst.PidFile)
	if !ok {
		if _, err := os.Lstat(inst.PidFile); err == nil {
			_ = os.Remove(inst.PidFile)
		}
		return fmt.Sprintf("连接器未运行（没有有效的 pid 文件）；数据目录已保留：%s\n", inst.DataDir), nil
	}
	alive, known := probeProcess(pid)
	if known && !alive {
		_ = os.Remove(inst.PidFile)
		return fmt.Sprintf("连接器未运行（已清理陈旧 pid 文件）；数据目录已保留：%s\n", inst.DataDir), nil
	}
	if !known {
		_ = os.Remove(inst.PidFile)
		return fmt.Sprintf("无法确认 pid %d 的进程归属；已清理陈旧 pid 文件，未终止该进程；数据目录已保留。\n", pid), nil
	}
	cmdline, cmdKnown := processCommandLine(pid)
	if !cmdKnown {
		_ = os.Remove(inst.PidFile)
		return fmt.Sprintf("无法确认 pid %d 的进程归属；已清理陈旧 pid 文件，未终止该进程；数据目录已保留。\n", pid), nil
	}
	switch connectorCommandMatches(cmdline, inst, c.opts.ConnectorBinary) {
	case ownershipOwned:
		// proceed
	case ownershipForeign:
		_ = os.Remove(inst.PidFile)
		return fmt.Sprintf("pid 文件指向的不是连接器进程（pid %d）；已清理陈旧 pid 文件，未终止该进程；数据目录已保留。\n", pid), nil
	default:
		_ = os.Remove(inst.PidFile)
		return fmt.Sprintf("无法确认 pid %d 的进程归属；已清理陈旧 pid 文件，未终止该进程；数据目录已保留。\n", pid), nil
	}

	_ = terminateProcess(pid, false)
	deadline := time.Now().Add(defaultStopTimeout)
	for time.Now().Before(deadline) {
		if alive, known := probeProcess(pid); known && !alive {
			break
		}
		if ctx.Err() != nil {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if alive, known := probeProcess(pid); alive || !known {
		if alive {
			_ = terminateProcess(pid, true)
			killDeadline := time.Now().Add(stopKillTimeout)
			for time.Now().Before(killDeadline) {
				if a, k := probeProcess(pid); k && !a {
					break
				}
				time.Sleep(250 * time.Millisecond)
			}
		}
	}
	if alive, known := probeProcess(pid); alive || !known {
		return "", runtimeErr(fmt.Sprintf("无法停止连接器进程（pid %d）。", pid), fmt.Sprintf("请手动检查并终止该进程后重试：kill %d", pid))
	}
	_ = os.Remove(inst.PidFile)
	return fmt.Sprintf("连接器已停止（pid %d）；数据目录已保留：%s\n", pid, inst.DataDir), nil
}

func (c *runContext) startContainer(ctx context.Context, inst *Instance, timeout time.Duration) (string, *CLIError) {
	cleanupStaleTaskDirs(inst, c.now(), defaultStaleTaskAge)
	if err := c.requireContainerRuntime(ctx, inst, "start"); err != nil {
		return "", err
	}
	bin := c.dockerBinary()
	up := c.runCommand(ctx, bin, c.composeArgs(inst, "up", "-d"), c.dockerEnv(), 60*time.Second)
	if up.Err != nil {
		return "", runtimeErr("连接器启动失败；请查看日志：feedstock-connector logs --lines 100", "请确认 Docker 服务与连接器镜像可用后重试：feedstock-connector start")
	}
	if c.waitContainerReady(ctx, inst, timeout) {
		return fmt.Sprintf("连接器已启动（Compose 项目 %s）。\n下一步：feedstock-connector status\n", inst.ProjectName), nil
	}
	details := ""
	if logs := c.runCommand(ctx, bin, c.composeArgs(inst, "logs", "--no-color", "--tail", "60", "connector"), c.dockerEnv(), 10*time.Second); logs.Err == nil && logs.Stdout != "" {
		details = "--- 容器日志（末尾） ---\n" + tailText(logs.Stdout, 60)
	}
	return "", &CLIError{
		Code:    1,
		Message: fmt.Sprintf("连接器容器未在 %d 秒内就绪。", int(timeout.Seconds())),
		Details: details,
		Hint:    "查看日志：feedstock-connector logs --lines 100",
	}
}

func (c *runContext) stopContainer(ctx context.Context, inst *Instance) (string, *CLIError) {
	if err := c.requireContainerRuntime(ctx, inst, "stop"); err != nil {
		return "", err
	}
	down := c.runCommand(ctx, c.dockerBinary(), c.composeArgs(inst, "down", "--remove-orphans"), c.dockerEnv(), 60*time.Second)
	if down.Err != nil {
		return "", runtimeErr("停止连接器容器失败。", "请检查 Docker 服务后重试：feedstock-connector stop")
	}
	return fmt.Sprintf("连接器已停止；数据目录已保留：%s\n", inst.DataDir), nil
}

func (c *runContext) startService(ctx context.Context, inst *Instance, timeout time.Duration) (string, *CLIError) {
	switch inst.Kind {
	case KindContainer:
		return c.startContainer(ctx, inst, timeout)
	case KindWindows:
		return c.startWindows(ctx, inst, timeout)
	default:
		return c.startStandalone(ctx, inst, timeout)
	}
}

func (c *runContext) stopService(ctx context.Context, inst *Instance) (string, *CLIError) {
	switch inst.Kind {
	case KindContainer:
		return c.stopContainer(ctx, inst)
	case KindWindows:
		return c.stopWindows(ctx, inst)
	default:
		return c.stopStandalone(ctx, inst)
	}
}

func (c *runContext) restartService(ctx context.Context, inst *Instance, timeout time.Duration) (string, *CLIError) {
	if _, err := c.stopService(ctx, inst); err != nil {
		return "", err
	}
	return c.startService(ctx, inst, timeout)
}

// logTailString returns the tails of the standalone log files for error details.
func logTailString(inst *Instance, lines int) string {
	var b strings.Builder
	files := existingLogFiles(inst)
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil || len(raw) == 0 {
			continue
		}
		if len(files) > 1 {
			fmt.Fprintf(&b, "--- %s（末尾） ---\n", filepath.Base(file))
		}
		b.WriteString(tailText(string(raw), lines))
	}
	return b.String()
}

func existingLogFiles(inst *Instance) []string {
	var files []string
	for _, file := range []string{inst.OutLog, inst.ErrLog} {
		if info, err := os.Stat(file); err == nil && !info.IsDir() {
			files = append(files, file)
		}
	}
	return files
}

// tailText returns the last n lines of text.
func tailText(text string, n int) string {
	if n <= 0 {
		return ""
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// runLogs implements `logs [--lines N] [-f]` for all installation kinds.
func (c *runContext) runLogs(ctx context.Context, inst *Instance, lines int, follow bool) int {
	if inst.Kind == KindContainer {
		if err := c.requireContainerRuntime(ctx, inst, "logs"); err != nil {
			return printCLIError(c.opts.Stderr, err)
		}
		result := c.composeLogs(ctx, inst, lines, follow)
		if result.Err != nil {
			if ctx.Err() != nil {
				return 0
			}
			return printCLIError(c.opts.Stderr, runtimeErr("读取容器日志失败。", "请检查 Docker 服务后重试：feedstock-connector logs --lines 100"))
		}
		return 0
	}
	files := existingLogFiles(inst)
	if len(files) == 0 {
		fmt.Fprintf(c.opts.Stdout, "暂无日志文件（连接器尚未启动或尚未产生日志）：%s\n", inst.LogDir)
		return 0
	}
	if !follow {
		if lines == 0 {
			return 0
		}
		for _, file := range files {
			raw, err := os.ReadFile(file)
			if err != nil {
				continue
			}
			if len(files) > 1 {
				fmt.Fprintf(c.opts.Stdout, "==> %s <==\n", file)
			}
			fmt.Fprint(c.opts.Stdout, tailText(string(raw), lines))
		}
		return 0
	}
	return c.followLogs(ctx, files, lines)
}

// followLogs prints the tail of each log then follows appended data.
func (c *runContext) followLogs(ctx context.Context, files []string, lines int) int {
	offsets := make(map[string]int64, len(files))
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		if len(files) > 1 {
			fmt.Fprintf(c.opts.Stdout, "==> %s <==\n", file)
		}
		if lines > 0 {
			fmt.Fprint(c.opts.Stdout, tailText(string(raw), lines))
		}
		offsets[file] = int64(len(raw))
	}
	for {
		if !sleepCtx(ctx, 250*time.Millisecond) {
			return 0
		}
		for _, file := range files {
			info, err := os.Stat(file)
			if err != nil {
				continue
			}
			offset := offsets[file]
			if info.Size() < offset {
				offset = 0
			}
			if info.Size() == offset {
				continue
			}
			handle, err := os.Open(file)
			if err != nil {
				continue
			}
			if _, err := handle.Seek(offset, io.SeekStart); err == nil {
				data, _ := io.ReadAll(handle)
				if len(data) > 0 {
					fmt.Fprint(c.opts.Stdout, string(data))
					offsets[file] = offset + int64(len(data))
				}
			}
			_ = handle.Close()
		}
	}
}

func (c *runContext) now() time.Time {
	if c.opts.Now != nil {
		return c.opts.Now()
	}
	return time.Now()
}

// probePorts checks that both the HTTPS listener host:port and the local MCP
// loopback port accept TCP connections.
func probePorts(listenHost string, listenPort, mcpPort int) bool {
	host := listenHost
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		host = "127.0.0.1"
	}
	if listenPort < 1 || listenPort > 65535 || mcpPort < 1 || mcpPort > 65535 || mcpPort == listenPort {
		return false
	}
	if !probeHTTPS(host, listenPort) {
		return false
	}
	return probeTCP("127.0.0.1", mcpPort)
}

// probeHTTPS checks the HTTPS listener readiness with a TLS handshake so the
// Go TLS server does not log a spurious "TLS handshake error ... EOF" for a
// bare TCP probe. Certificate verification is intentionally skipped: this is a
// local liveness probe that sends no application data. A plain-TCP fallback
// keeps readiness checks usable with simple test listeners.
func probeHTTPS(host string, port int) bool {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	dialer := &net.Dialer{Timeout: 250 * time.Millisecond}
	conn, err := tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{
		InsecureSkipVerify: true, // local liveness probe only; no data is exchanged
		MinVersion:         tls.VersionTLS12,
	})
	if err == nil {
		_ = conn.Close()
		return true
	}
	return probeTCP(host, port)
}

func probeTCP(host string, port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 800*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

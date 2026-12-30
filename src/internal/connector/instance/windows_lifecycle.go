package instance

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (c *runContext) trayScript(inst *Instance) (string, bool) {
	for _, name := range []string{"feedstock-connector-tray.ps1", "feedstock-connector-tray.cmd"} {
		path := filepath.Join(inst.AppDir, name)
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, true
		}
	}
	return "", false
}

// inspectTrayPID checks the tray pid file and process ownership.
func (c *runContext) inspectTrayPID(inst *Instance) (pid int, alive bool, owned ownership) {
	pid, ok := readPidFile(inst.TrayPidFile)
	if !ok {
		return 0, false, ownershipUnknown
	}
	processAlive, known := probeProcess(pid)
	if known && !processAlive {
		return pid, false, ownershipForeign
	}
	if !known {
		return pid, true, ownershipUnknown
	}
	cmdline, cmdKnown := processCommandLine(pid)
	if !cmdKnown {
		return pid, true, ownershipUnknown
	}
	return pid, true, trayCommandMatches(cmdline, inst)
}

func (c *runContext) startWindows(ctx context.Context, inst *Instance, timeout time.Duration) (string, *CLIError) {
	cfg, cfgErr := loadStrictConfig(inst)
	if cfgErr != nil {
		return "", cfgErr
	}
	if pid, state, _ := c.inspectConnectorPID(inst); state == processRunning {
		return fmt.Sprintf("连接器已在运行（pid %d）；数据目录已保留。\n", pid), nil
	} else if state == processUnknown && pid > 0 {
		return "", runtimeErr(fmt.Sprintf("pid 文件指向的进程无法确认归属（pid %d）；为避免重复启动，未启动新进程。", pid), "请确认进程状态后重试，或运行 feedstock-connector stop 清理陈旧 pid 文件。")
	}
	if err := os.MkdirAll(inst.LogDir, 0o755); err != nil {
		return "", runtimeErr("无法创建日志目录："+inst.LogDir, "请检查安装目录权限后重试：feedstock-connector start")
	}
	cleanupStaleTaskDirs(inst, c.now(), defaultStaleTaskAge)

	if trayScript, hasTray := c.trayScript(inst); hasTray && strings.HasSuffix(strings.ToLower(trayScript), ".ps1") {
		powershell := "powershell.exe"
		if found, ok := c.lookPath(powershell); ok {
			powershell = found
		} else if found, pwshOK := c.lookPath("pwsh"); pwshOK {
			powershell = found
		} else {
			return "", runtimeErr("缺少 PowerShell；无法启动 Windows 托盘应用。", "请确认系统自带 PowerShell 可用，或重新运行连接器安装器恢复安装。")
		}
		args := []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-WindowStyle", "Hidden", "-File", trayScript, "-InstallDir", inst.Dir}
		if _, err := startDetached(powershell, args, c.childEnv(), inst.Dir, inst.OutLog, inst.ErrLog); err != nil {
			return "", runtimeErr("无法启动连接器托盘应用："+err.Error(), "请检查安装文件与权限后重试：feedstock-connector start")
		}
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			if ctx.Err() != nil {
				break
			}
			if _, state, _ := c.inspectConnectorPID(inst); state == processRunning {
				return "连接器已启动（托盘应用已在后台运行）。\n下一步：feedstock-connector status\n", nil
			}
			if !sleepCtx(ctx, 500*time.Millisecond) {
				break
			}
		}
		return "", runtimeErr(fmt.Sprintf("连接器在 %d 秒内未启动。", int(timeout.Seconds())), "查看日志：feedstock-connector logs --lines 100")
	}

	// No tray script (or a non-PowerShell tray entry): start the connector
	// service directly, writing logs/connector.pid for ownership checks.
	name, args, ok := c.resolveConnectorCommand(inst)
	if !ok {
		return "", runtimeErr("缺少连接器服务入口：未找到 "+inst.AppDir+" 下的连接器二进制或运行时。", "请重新运行连接器安装器恢复安装。")
	}
	if err := os.MkdirAll(filepath.Dir(inst.PidFile), 0o700); err != nil {
		return "", runtimeErr("无法创建运行目录："+filepath.Dir(inst.PidFile), "请检查安装目录权限后重试：feedstock-connector start")
	}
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
		return "", &CLIError{Code: 1, Message: "连接器启动失败（进程已退出）。", Details: logTailString(inst, 20), Hint: "查看日志：feedstock-connector logs --lines 100"}
	}
	return "", runtimeErr(fmt.Sprintf("连接器在 %d 秒内未就绪（本地端口未监听）。", int(timeout.Seconds())), "查看日志：feedstock-connector logs --lines 100")
}

func (c *runContext) stopWindows(ctx context.Context, inst *Instance) (string, *CLIError) {
	wasRunning := false
	ownedPIDs := map[int]struct{}{}

	// Tray pid file.
	if pid, alive, owned := c.inspectTrayPID(inst); pid > 0 {
		switch {
		case owned == ownershipOwned && alive:
			wasRunning = true
			ownedPIDs[pid] = struct{}{}
		case owned == ownershipForeign, owned == ownershipUnknown:
			_ = os.Remove(inst.TrayPidFile)
		}
	} else if _, err := os.Lstat(inst.TrayPidFile); err == nil {
		_ = os.Remove(inst.TrayPidFile)
	}

	// Connector pid file.
	if pid, state, owned := c.inspectConnectorPID(inst); pid > 0 {
		switch {
		case owned == ownershipOwned && state == processRunning:
			wasRunning = true
			ownedPIDs[pid] = struct{}{}
		case owned == ownershipForeign, owned == ownershipUnknown:
			_ = os.Remove(inst.PidFile)
		}
	} else if _, err := os.Lstat(inst.PidFile); err == nil {
		_ = os.Remove(inst.PidFile)
	}

	// On Windows also look for matching tray/connector processes by command
	// line (covers tray restarts or missing pid files). CIM unavailability is
	// conservative: only pid-file-owned processes are terminated.
	if isWindows() {
		if procs, err := listWindowsProcesses("powershell.exe"); err == nil {
			for _, proc := range procs {
				if trayCommandMatches(proc.CommandLine, inst) == ownershipOwned {
					wasRunning = true
					ownedPIDs[proc.PID] = struct{}{}
				}
			}
		}
		for _, image := range []string{"feedstock-connector.exe", "node.exe"} {
			if procs, err := listWindowsProcesses(image); err == nil {
				for _, proc := range procs {
					if connectorCommandMatches(proc.CommandLine, inst, c.opts.ConnectorBinary) == ownershipOwned {
						wasRunning = true
						ownedPIDs[proc.PID] = struct{}{}
					}
				}
			}
		}
	}

	for pid := range ownedPIDs {
		_ = terminateProcess(pid, true)
	}
	deadline := time.Now().Add(defaultStopTimeout)
	for len(ownedPIDs) > 0 && time.Now().Before(deadline) {
		remaining := false
		for pid := range ownedPIDs {
			if alive, known := probeProcess(pid); alive || !known {
				remaining = true
				break
			}
		}
		if !remaining {
			break
		}
		if !sleepCtx(ctx, 300*time.Millisecond) {
			break
		}
	}
	for pid := range ownedPIDs {
		if alive, known := probeProcess(pid); alive || !known {
			return "", runtimeErr("无法停止连接器进程。", "请检查任务管理器后重试：feedstock-connector stop")
		}
	}
	_ = os.Remove(inst.PidFile)
	_ = os.Remove(inst.TrayPidFile)
	if wasRunning {
		return fmt.Sprintf("连接器已停止；数据目录已保留：%s\n", inst.DataDir), nil
	}
	return fmt.Sprintf("连接器未运行；数据目录已保留：%s\n", inst.DataDir), nil
}

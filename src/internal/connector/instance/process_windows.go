//go:build windows

package instance

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func isWindows() bool { return true }

// currentUID/currentGID are only used to populate container runtime variables;
// Windows installs are not container installs.
func currentUID() string { return "0" }
func currentGID() string { return "0" }

func runPowerShell(script string, timeout time.Duration) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", false
		}
		// Some cmdlets write warnings to stderr; keep whatever stdout produced.
		if len(out) == 0 {
			return "", false
		}
	}
	return strings.TrimSpace(string(out)), true
}

// probeProcess reports whether pid is alive and whether the answer is known.
// It uses CIM via PowerShell so the same call can also inspect the command line;
// when CIM is unavailable it falls back conservatively (unknown).
func probeProcess(pid int) (alive bool, known bool) {
	if pid <= 1 {
		return false, true
	}
	script := `$p = Get-CimInstance Win32_Process -Filter "ProcessId = ` + strconv.Itoa(pid) + `" -ErrorAction SilentlyContinue; if ($null -ne $p) { 'alive' } else { 'dead' }`
	out, ok := runPowerShell(script, 5*time.Second)
	if !ok {
		return false, false
	}
	switch out {
	case "alive":
		return true, true
	case "dead":
		return false, true
	}
	return false, false
}

// processCommandLine returns the process command line and whether it could be
// determined. CIM unavailability is reported as unknown so callers stay
// conservative and never kill an unverified process.
func processCommandLine(pid int) (string, bool) {
	script := `$p = Get-CimInstance Win32_Process -Filter "ProcessId = ` + strconv.Itoa(pid) + `" -ErrorAction SilentlyContinue; if ($null -ne $p -and $p.CommandLine) { [Console]::Out.Write($p.CommandLine) }`
	out, ok := runPowerShell(script, 5*time.Second)
	if !ok {
		return "", false
	}
	if out == "" {
		return "", true
	}
	return out, true
}

func terminateProcess(pid int, force bool) error {
	args := []string{"/PID", strconv.Itoa(pid), "/T"}
	if force {
		args = append(args, "/F")
	}
	cmd := exec.Command("taskkill.exe", args...)
	if err := cmd.Run(); err != nil {
		if proc, findErr := os.FindProcess(pid); findErr == nil {
			if killErr := proc.Kill(); killErr == nil {
				return nil
			}
		}
		return err
	}
	return nil
}

// startDetached starts a background process without a console window.
func startDetached(name string, args []string, env []string, dir, stdoutPath, stderrPath string) (int, error) {
	outFile, err := os.OpenFile(stdoutPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return 0, err
	}
	defer outFile.Close()
	errFile, err := os.OpenFile(stderrPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return 0, err
	}
	defer errFile.Close()
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return 0, err
	}
	defer devNull.Close()

	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = devNull
	cmd.Stdout = outFile
	cmd.Stderr = errFile
	// CREATE_NEW_PROCESS_GROUP | DETACHED_PROCESS; no console window.
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x00000200 | 0x00000008}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

func shutdownContext() (context.Context, func()) {
	return signal.NotifyContext(context.Background(), os.Interrupt)
}

// listWindowsProcesses returns (pid, commandLine) pairs for processes whose
// image name matches name (for example "powershell.exe" or
// "feedstock-connector.exe").
func listWindowsProcesses(name string) ([]windowsProcess, error) {
	script := `Get-CimInstance Win32_Process -Filter "Name = '` + strings.ReplaceAll(name, "'", "''") + `'" -ErrorAction SilentlyContinue | ForEach-Object { [Console]::Out.WriteLine(([string]$_.ProcessId) + "` + "`t" + `" + ([string]$_.CommandLine)) }`
	out, ok := runPowerShell(script, 10*time.Second)
	if !ok {
		return nil, errors.New("CIM 不可用")
	}
	var result []windowsProcess
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		pid, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		if err != nil || pid <= 1 {
			continue
		}
		cmdline := ""
		if len(parts) == 2 {
			cmdline = parts[1]
		}
		result = append(result, windowsProcess{PID: pid, CommandLine: cmdline})
	}
	return result, nil
}

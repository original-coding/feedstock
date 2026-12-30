//go:build !windows

package instance

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
)

func isWindows() bool { return false }

func currentUID() string { return strconv.Itoa(os.Getuid()) }
func currentGID() string { return strconv.Itoa(os.Getgid()) }

// probeProcess reports whether pid is alive and whether the answer is known.
func probeProcess(pid int) (alive bool, known bool) {
	if pid <= 1 {
		return false, true
	}
	err := syscall.Kill(pid, 0)
	switch {
	case err == nil:
		// A zombie (exited but not yet reaped by its parent) still answers
		// kill(pid, 0); treat it as dead so stop/restart do not wait forever.
		if isZombie(pid) {
			return false, true
		}
		return true, true
	case errors.Is(err, syscall.EPERM):
		return true, true
	case errors.Is(err, syscall.ESRCH):
		return false, true
	}
	if _, statErr := os.Stat(fmt.Sprintf("/proc/%d", pid)); statErr == nil {
		return true, true
	}
	return false, false
}

// isZombie reports whether /proc/<pid>/stat shows a zombie or dead task.
func isZombie(pid int) bool {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	text := string(raw)
	idx := strings.LastIndex(text, ")")
	if idx < 0 || idx+2 >= len(text) {
		return false
	}
	state := text[idx+2]
	return state == 'Z' || state == 'X' || state == 'x'
}

// processCommandLine returns the process command line (arguments joined by
// spaces) and whether it could be determined. On Linux it reads
// /proc/<pid>/cmdline; other Unix targets fall back to ps.
func processCommandLine(pid int) (string, bool) {
	if raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil {
		if len(raw) == 0 {
			return "", true
		}
		parts := bytes.Split(raw, []byte{0})
		args := make([]string, 0, len(parts))
		for _, part := range parts {
			if len(part) == 0 {
				continue
			}
			args = append(args, string(part))
		}
		return strings.Join(args, " "), true
	}
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "command=").Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			return "", true
		}
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

func terminateProcess(pid int, force bool) error {
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	err := syscall.Kill(pid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// startDetached starts a background process detached from the current session,
// with stdout/stderr appended to the given files and stdin connected to the
// null device.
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
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

// listWindowsProcesses is only meaningful on Windows; other platforms cannot
// enumerate Windows CIM process tables, so callers fall back to pid files.
func listWindowsProcesses(name string) ([]windowsProcess, error) {
	return nil, errors.New("CIM 不可用")
}

// shutdownContext returns a context cancelled on SIGINT/SIGTERM.
func shutdownContext() (context.Context, func()) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

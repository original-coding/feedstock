package instance

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultStaleTaskAge = time.Hour
	ingestTaskDirName   = ".ingest-tmp"
	downloadTaskDirName = ".download-tmp"
)

// cleanupStaleTaskDirs removes stale entries under <data>/.ingest-tmp and
// <data>/.download-tmp. Entries with a live .owner-pid are preserved; entries
// older than staleAge (default 1h) are removed. The root directory itself is
// kept. Symlinks are never followed.
func cleanupStaleTaskDirs(inst *Instance, now time.Time, staleAge time.Duration) []string {
	if inst == nil || inst.DataDir == "" {
		return nil
	}
	if staleAge <= 0 {
		staleAge = defaultStaleTaskAge
	}
	var removed []string
	for _, name := range []string{ingestTaskDirName, downloadTaskDirName} {
		root := filepath.Join(inst.DataDir, name)
		info, err := os.Lstat(root)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			path := filepath.Join(root, entry.Name())
			if ownerAlive(path) {
				continue
			}
			info, err := os.Lstat(path)
			if err != nil {
				continue
			}
			if now.Sub(info.ModTime()) < staleAge {
				continue
			}
			if removeTaskEntry(root, path) {
				removed = append(removed, path)
			}
		}
	}
	sort.Strings(removed)
	return removed
}

// ownerAlive reports whether a task directory's .owner-pid file names a live
// (or unverifiable, conservatively treated as live) process.
func ownerAlive(taskDir string) bool {
	ownerPath := filepath.Join(taskDir, ".owner-pid")
	info, err := os.Lstat(ownerPath)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	raw, err := os.ReadFile(ownerPath)
	if err != nil {
		return false
	}
	digits := make([]byte, 0, len(raw))
	for _, b := range raw {
		if b >= '0' && b <= '9' {
			digits = append(digits, b)
		}
	}
	if len(digits) == 0 {
		return false
	}
	pid, err := strconv.Atoi(string(digits))
	if err != nil || pid <= 1 {
		return false
	}
	alive, known := probeProcess(pid)
	if !known {
		return true
	}
	return alive
}

// removeTaskEntry removes a direct child of a task root, never following
// symlinks and never escaping the root.
func removeTaskEntry(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.ContainsRune(rel, filepath.Separator) {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return os.Remove(path) == nil
	}
	if err := os.RemoveAll(path); err != nil {
		return false
	}
	return true
}

// readPidFile reads a pid file, rejecting symlinks, non-regular files and
// invalid pid contents.
func readPidFile(path string) (int, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return 0, false
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > 64 {
		return 0, false
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || !isAllDigits(trimmed) {
		return 0, false
	}
	pid, err := strconv.Atoi(trimmed)
	if err != nil || pid <= 1 {
		return 0, false
	}
	return pid, true
}

// writePidFile atomically writes a pid file with mode 0600.
func writePidFile(path string, pid int) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicWriteFile(path, []byte(strconv.Itoa(pid)+"\n"), 0o600)
}

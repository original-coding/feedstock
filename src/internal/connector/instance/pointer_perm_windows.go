//go:build windows

package instance

import (
	"os"
	"os/exec"
	"os/user"
	"strings"
)

func pointerModeString(mode os.FileMode) string {
	return "windows"
}

// checkPointerPermissions on Windows relies on the per-user profile ACL rather
// than POSIX mode bits; reparse points and file types are validated by the
// caller via Lstat.
func checkPointerPermissions(dir, file string) error { return nil }

func checkPointerDirOwner(dir string) error   { return nil }
func checkPointerFileOwner(file string) error { return nil }

// tightenPointerACL best-effort restricts the pointer directory and file to the
// current user with icacls. Failures are ignored: the profile directory is
// already per-user on Windows.
func tightenPointerACL(dir, file string) {
	username := ""
	if current, err := user.Current(); err == nil && current.Username != "" {
		username = current.Username
	}
	if username == "" {
		return
	}
	// Strip the domain prefix if present; icacls accepts DOMAIN\user.
	if idx := strings.LastIndex(username, `\`); idx >= 0 {
		username = username[idx+1:]
	}
	for _, args := range [][]string{
		{dir, "/inheritance:r", "/grant:r", username + ":(OI)(CI)F"},
		{file, "/inheritance:r", "/grant:r", username + ":F"},
	} {
		_ = exec.Command("icacls", args...).Run()
	}
}

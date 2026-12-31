//go:build windows

package agentcli

// containerTaskOwnership is a no-op on Windows: the host and container user
// mapping via UID/GID does not apply, and task files are created by the
// invoking host user.
func containerTaskOwnership(workRoot string) (needChown bool, uid, gid int, err error) {
	return false, 0, 0, nil
}

// chownPath is a no-op on Windows; task files are created by the invoking host
// user and no UID/GID ownership adjustment is performed.
func chownPath(path string, uid, gid int) error { return nil }

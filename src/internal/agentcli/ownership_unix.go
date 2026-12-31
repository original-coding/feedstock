//go:build !windows

package agentcli

import (
	"errors"
	"os"
	"syscall"
)

// processEUID and chownPath are package variables so ownership handling can be
// unit-tested without real root privileges or UID changes.
var (
	processEUID = os.Geteuid
	chownPath   = os.Chown
)

// containerTaskOwnership decides whether container-ingest task files must be
// chowned and to which UID/GID.
//
// The agent CLI runs on the host and does not read install.env. When it runs as
// a non-root user, ownership relies on the host user and the container process
// user having the same UID/GID, so no chown is attempted. When it runs as root
// (for example via sudo), copied task directories/files would otherwise be
// root-owned and unreadable/unremovable by the container user; in that case
// they are chowned to the owner of the work-root directory (the host data
// directory), which is the user the container is expected to run as.
func containerTaskOwnership(workRoot string) (needChown bool, uid, gid int, err error) {
	if processEUID() != 0 {
		return false, 0, 0, nil
	}
	info, err := os.Stat(workRoot)
	if err != nil {
		return false, 0, 0, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false, 0, 0, errors.New("无法读取工作根归属")
	}
	return true, int(stat.Uid), int(stat.Gid), nil
}

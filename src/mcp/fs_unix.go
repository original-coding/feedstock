//go:build !windows

package mcp

import (
	"fmt"
	"os"
	"syscall"
)

// checkDownloadDirPlatform 在 POSIX 上要求下载目录由当前有效用户所有、权限恰为 0700
// （不含 setuid/setgid/sticky 位）。
func checkDownloadDirPlatform(info os.FileInfo) error {
	if info.Mode().Perm() != 0o700 {
		return fmt.Errorf("download directory must have POSIX permissions 0700")
	}
	if info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return fmt.Errorf("download directory must have POSIX permissions 0700")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("download directory must be owned by the current user")
	}
	return nil
}

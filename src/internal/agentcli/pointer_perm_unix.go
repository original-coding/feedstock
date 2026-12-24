//go:build !windows

package agentcli

import (
	"fmt"
	"os"
	"syscall"
)

func checkPointerPermissions(dir, file string) error {
	dirInfo, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("无法检查当前实例指针目录权限：%w", err)
	}
	fileInfo, err := os.Lstat(file)
	if err != nil {
		return fmt.Errorf("无法检查当前实例指针权限：%w", err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		return fmt.Errorf("当前实例指针目录权限不安全（当前 %o，应为 700）：%s", dirInfo.Mode().Perm(), dir)
	}
	if fileInfo.Mode().Perm() != 0o600 {
		return fmt.Errorf("当前实例指针文件权限不安全（当前 %o，应为 600）：%s", fileInfo.Mode().Perm(), file)
	}
	uid := os.Geteuid()
	if st, ok := dirInfo.Sys().(*syscall.Stat_t); ok && int(st.Uid) != uid {
		return fmt.Errorf("当前实例指针目录的属主不是当前用户：%s", dir)
	}
	if st, ok := fileInfo.Sys().(*syscall.Stat_t); ok && int(st.Uid) != uid {
		return fmt.Errorf("当前实例指针文件的属主不是当前用户：%s", file)
	}
	return nil
}

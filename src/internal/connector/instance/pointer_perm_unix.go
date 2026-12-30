//go:build !windows

package instance

import (
	"fmt"
	"os"
	"syscall"
)

func pointerModeString(mode os.FileMode) string {
	return fmt.Sprintf("%04o", mode.Perm())
}

// checkPointerPermissions enforces Linux pointer ownership and modes:
// directory 0700, file 0600, both owned by the current effective user.
func checkPointerPermissions(dir, file string) error {
	dirInfo, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("无法访问当前实例指针目录：%w", err)
	}
	fileInfo, err := os.Stat(file)
	if err != nil {
		return fmt.Errorf("无法访问当前实例指针：%w", err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		return fmt.Errorf("当前实例指针目录权限不安全（当前 %s，应为 700）: %s", pointerModeString(dirInfo.Mode()), dir)
	}
	if fileInfo.Mode().Perm() != 0o600 {
		return fmt.Errorf("当前实例指针文件权限不安全（当前 %s，应为 600）: %s", pointerModeString(fileInfo.Mode()), file)
	}
	euid := os.Geteuid()
	dirOwner, dirOK := statOwner(dirInfo)
	fileOwner, fileOK := statOwner(fileInfo)
	if !dirOK || !fileOK || dirOwner != euid || fileOwner != euid {
		return fmt.Errorf("当前实例指针目录或文件的属主不是当前用户，已拒绝: %s", file)
	}
	return nil
}

// checkPointerDirOwner verifies the pointer directory is owned by the current
// user before it is reused or written.
func checkPointerDirOwner(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	owner, ok := statOwner(info)
	if !ok || owner != os.Geteuid() {
		return fmt.Errorf("当前实例指针目录的属主不是当前用户，已拒绝覆盖: %s", dir)
	}
	return nil
}

func checkPointerFileOwner(file string) error {
	info, err := os.Stat(file)
	if err != nil {
		return err
	}
	owner, ok := statOwner(info)
	if !ok || owner != os.Geteuid() {
		return fmt.Errorf("当前实例指针文件的属主不是当前用户，已拒绝覆盖: %s", file)
	}
	return nil
}

func statOwner(info os.FileInfo) (int, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat == nil {
		return 0, false
	}
	return int(stat.Uid), true
}

// tightenPointerACL is a no-op on Unix: POSIX mode bits are used instead.
func tightenPointerACL(dir, file string) {}

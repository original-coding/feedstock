//go:build !windows

package setup

import "syscall"

// dirWritable reports whether the current user may write and traverse dir.
func dirWritable(dir string) bool {
	return syscall.Access(dir, 0x2|0x1) == nil
}

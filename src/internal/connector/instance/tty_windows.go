//go:build windows

package instance

import (
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode = kernel32.NewProc("GetConsoleMode")
)

// isTTY reports whether file is a Windows console handle. GetConsoleMode fails
// for NUL, pipes and files, even though NUL is a character device.
func isTTY(file *os.File) bool {
	var mode uint32
	ok, _, _ := procGetConsoleMode.Call(file.Fd(), uintptr(unsafe.Pointer(&mode)))
	return ok != 0
}

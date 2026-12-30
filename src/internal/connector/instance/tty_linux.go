//go:build linux

package instance

import (
	"os"
	"syscall"
	"unsafe"
)

// isTTY reports whether file refers to an interactive terminal. TCGETS fails
// with ENOTTY for character devices such as /dev/null, which is why a plain
// os.ModeCharDevice check is not sufficient.
func isTTY(file *os.File) bool {
	var termios syscall.Termios
	_, _, errno := syscall.Syscall6(
		syscall.SYS_IOCTL,
		file.Fd(),
		uintptr(syscall.TCGETS),
		uintptr(unsafe.Pointer(&termios)),
		0, 0, 0,
	)
	return errno == 0
}

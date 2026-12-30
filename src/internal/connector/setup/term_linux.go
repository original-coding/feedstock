//go:build linux

package setup

import (
	"io"
	"os"
	"syscall"
	"unsafe"
)

func isTTYFile(r io.Reader) bool {
	file, ok := r.(*os.File)
	if !ok || file == nil {
		return false
	}
	var termios syscall.Termios
	_, _, errno := syscall.Syscall6(syscall.SYS_IOCTL, file.Fd(), uintptr(syscall.TCGETS), uintptr(unsafe.Pointer(&termios)), 0, 0, 0)
	return errno == 0
}

// disableEcho turns off terminal echo for secret prompts and returns a restore
// function. Canonical mode and signal generation stay enabled so Ctrl+C still
// interrupts the process and the line is delivered when Enter is pressed.
func disableEcho(fd uintptr) func() {
	var old syscall.Termios
	if _, _, errno := syscall.Syscall6(syscall.SYS_IOCTL, fd, uintptr(syscall.TCGETS), uintptr(unsafe.Pointer(&old)), 0, 0, 0); errno != 0 {
		return func() {}
	}
	next := old
	next.Lflag &^= syscall.ECHO
	if _, _, errno := syscall.Syscall6(syscall.SYS_IOCTL, fd, uintptr(syscall.TCSETS), uintptr(unsafe.Pointer(&next)), 0, 0, 0); errno != 0 {
		return func() {}
	}
	return func() {
		_, _, _ = syscall.Syscall6(syscall.SYS_IOCTL, fd, uintptr(syscall.TCSETS), uintptr(unsafe.Pointer(&old)), 0, 0, 0)
	}
}

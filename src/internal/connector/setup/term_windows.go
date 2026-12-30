//go:build windows

package setup

import (
	"io"
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode = kernel32.NewProc("SetConsoleMode")
)

const consoleModeEnableEcho = 0x0004

func consoleMode(file *os.File) (uint32, bool) {
	if file == nil {
		return 0, false
	}
	var mode uint32
	ok, _, _ := procGetConsoleMode.Call(file.Fd(), uintptr(unsafe.Pointer(&mode)))
	return mode, ok != 0
}

func isTTYFile(r io.Reader) bool {
	file, ok := r.(*os.File)
	if !ok || file == nil {
		return false
	}
	_, isConsole := consoleMode(file)
	return isConsole
}

// disableEcho turns off console echo for secret prompts and returns a restore
// function. Line input and Ctrl+C handling stay with the console driver.
func disableEcho(fd uintptr) func() {
	var mode uint32
	ok, _, _ := procGetConsoleMode.Call(fd, uintptr(unsafe.Pointer(&mode)))
	if ok == 0 {
		return func() {}
	}
	newMode := mode &^ consoleModeEnableEcho
	if set, _, _ := procSetConsoleMode.Call(fd, uintptr(newMode)); set == 0 {
		return func() {}
	}
	return func() {
		_, _, _ = procSetConsoleMode.Call(fd, uintptr(mode))
	}
}

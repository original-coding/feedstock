//go:build !linux && !windows

package setup

import (
	"io"
	"os"
)

func isTTYFile(r io.Reader) bool {
	file, ok := r.(*os.File)
	if !ok || file == nil {
		return false
	}
	info, err := file.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// disableEcho is a no-op on platforms without a termios implementation; the
// terminal driver may echo, but setup itself never prints the secret.
func disableEcho(fd uintptr) func() {
	return func() {}
}

//go:build !linux && !windows

package instance

import "os"

// isTTY is the best-effort fallback on Unix platforms without a dedicated
// termios probe; Linux and Windows use terminal-specific APIs instead.
func isTTY(file *os.File) bool {
	info, err := file.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

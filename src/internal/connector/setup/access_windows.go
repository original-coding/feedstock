//go:build windows

package setup

import "os"

// dirWritable performs a best-effort check on Windows; ACL evaluation is left
// to the actual write attempt.
func dirWritable(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

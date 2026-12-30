package instance

import (
	"bytes"
	"os"
	"runtime"
	"testing"
)

// /dev/null (Unix) and NUL (Windows) are character devices but not terminals;
// automation commonly passes them as stdin/stdout, so they must not be treated
// as interactive.
func TestTTYDevNullIsNotTerminal(t *testing.T) {
	file, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		t.Fatalf("stat %s: %v", os.DevNull, err)
	}
	if info.Mode()&os.ModeCharDevice == 0 {
		t.Skipf("%s is not a character device on %s; TTY probe regression not applicable", os.DevNull, runtime.GOOS)
	}
	if ttyReader(file) {
		t.Fatalf("%s must not be detected as a TTY reader", os.DevNull)
	}
	if ttyWriter(file) {
		t.Fatalf("%s must not be detected as a TTY writer", os.DevNull)
	}
}

func TestTTYPipesAndFilesAreNotTerminals(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	defer reader.Close()
	defer writer.Close()
	if ttyReader(reader) {
		t.Fatal("pipe reader must not be a TTY")
	}
	if ttyWriter(writer) {
		t.Fatal("pipe writer must not be a TTY")
	}

	tmp := t.TempDir() + "/tty-file"
	file, err := os.Create(tmp)
	if err != nil {
		t.Fatalf("create file: %v", err)
	}
	defer file.Close()
	if ttyReader(file) || ttyWriter(file) {
		t.Fatal("regular file must not be a TTY")
	}
	if ttyReader(bytes.NewReader(nil)) {
		t.Fatal("non-file reader must not be a TTY")
	}
	if ttyReader(nil) || ttyWriter(nil) {
		t.Fatal("nil reader/writer must not be a TTY")
	}
}

// A real terminal is optional in CI; when a controlling terminal is available,
// the probe must accept it.
func TestTTYControllingTerminalOptional(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("controlling terminal probe is Unix-only")
	}
	file, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no controlling terminal available: %v", err)
	}
	defer file.Close()
	if !ttyReader(file) {
		t.Fatal("/dev/tty must be detected as a TTY")
	}
}

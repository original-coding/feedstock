package setup

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var safeEnvValue = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./?~-]*$`)

// envQuote mirrors the installer's shell quoting for install.env values.
func envQuote(value string) string {
	if strings.ContainsAny(value, "\r\n") {
		return value
	}
	if safeEnvValue.MatchString(value) {
		return value
	}
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	escaped = strings.ReplaceAll(escaped, `$`, `$$`)
	return `"` + escaped + `"`
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%x", len(buf))
	}
	return hex.EncodeToString(buf)
}

// updateInstallEnvTrust atomically rewrites CA_TRUST_STATE / CA_TRUST_STORE in
// install.env while preserving every other line, the file mode, UTF-8 BOM and
// CRLF line endings.
func updateInstallEnvTrust(path, state, store string) error {
	if path == "" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	mode := info.Mode().Perm()
	if mode == 0 {
		mode = 0o644
	}
	hadBOM := bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if hadBOM {
		data = data[3:]
	}
	newline := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		newline = "\r\n"
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	foundState := false
	foundStore := false
	out := make([]string, 0, len(lines)+2)
	for _, line := range lines {
		if strings.HasPrefix(line, "CA_TRUST_STATE=") {
			out = append(out, "CA_TRUST_STATE="+state)
			foundState = true
			continue
		}
		if strings.HasPrefix(line, "CA_TRUST_STORE=") {
			if store != "" {
				out = append(out, "CA_TRUST_STORE="+envQuote(store))
			}
			foundStore = true
			continue
		}
		out = append(out, line)
	}
	if !foundState {
		out = append(out, "CA_TRUST_STATE="+state)
	}
	if store != "" && !foundStore {
		out = append(out, "CA_TRUST_STORE="+envQuote(store))
	}
	var builder bytes.Buffer
	if hadBOM {
		builder.Write([]byte{0xEF, 0xBB, 0xBF})
	}
	for _, line := range out {
		builder.WriteString(line)
		builder.WriteString(newline)
	}
	temp := filepath.Join(filepath.Dir(path), fmt.Sprintf(".%s.tmp-%d-%s", filepath.Base(path), os.Getpid(), randomHex(4)))
	file, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	writeErr := func() error {
		if _, err := file.Write(builder.Bytes()); err != nil {
			return err
		}
		if err := file.Sync(); err != nil {
			return err
		}
		return file.Close()
	}()
	if writeErr != nil {
		_ = file.Close()
		_ = os.Remove(temp)
		return writeErr
	}
	if err := os.Chmod(temp, mode); err != nil {
		_ = os.Remove(temp)
		return err
	}
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return err
	}
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

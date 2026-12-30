package instance

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// environment is an immutable view of process or injected environment
// variables. Lookup is case-insensitive on Windows, matching the platform.
type environment struct {
	values  map[string]string
	windows bool
}

func newEnvironment(env []string) *environment {
	e := &environment{values: make(map[string]string, len(env)), windows: isWindows()}
	if env == nil {
		env = os.Environ()
	}
	for _, entry := range env {
		idx := strings.Index(entry, "=")
		if idx <= 0 {
			continue
		}
		e.values[entry[:idx]] = entry[idx+1:]
	}
	return e
}

func (e *environment) Get(key string) string {
	if e == nil {
		return ""
	}
	if !e.windows {
		return e.values[key]
	}
	if value, ok := e.values[key]; ok {
		return value
	}
	for k, v := range e.values {
		if strings.EqualFold(k, key) {
			return v
		}
	}
	return ""
}

func (e *environment) Has(key string) bool {
	if e == nil {
		return false
	}
	if !e.windows {
		_, ok := e.values[key]
		return ok
	}
	for k := range e.values {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}

// Slice returns the environment as KEY=value entries for child processes.
func (e *environment) Slice() []string {
	if e == nil {
		return os.Environ()
	}
	out := make([]string, 0, len(e.values))
	for k, v := range e.values {
		out = append(out, k+"="+v)
	}
	return out
}

func envTruthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// readEnvFile parses KEY=value files (install.env / connector.env): tolerates a
// leading UTF-8 BOM, CRLF line endings, comments, and the double-quoted
// escaping used by the Linux installers (\\, \", $$), plus single-quoted values.
func readEnvFile(path string) (map[string]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("文件不是有效的 UTF-8")
	}
	result := make(map[string]string)
	text := strings.TrimPrefix(string(raw), "\ufeff")
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		eq := strings.Index(line, "=")
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		if !validEnvKey(key) {
			continue
		}
		if _, exists := result[key]; exists {
			continue
		}
		result[key] = unquoteEnvValue(line[eq+1:])
	}
	return result, nil
}

func validEnvKey(key string) bool {
	if key == "" {
		return false
	}
	for i, r := range key {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r == '_':
		case i > 0 && r >= '0' && r <= '9':
		default:
			return false
		}
	}
	return true
}

func unquoteEnvValue(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		inner := trimmed[1 : len(trimmed)-1]
		var b strings.Builder
		for i := 0; i < len(inner); i++ {
			ch := inner[i]
			if ch == '\\' && i+1 < len(inner) {
				switch inner[i+1] {
				case '\\':
					b.WriteByte('\\')
					i++
					continue
				case '"':
					b.WriteByte('"')
					i++
					continue
				}
			}
			if ch == '$' && i+1 < len(inner) && inner[i+1] == '$' {
				b.WriteByte('$')
				i++
				continue
			}
			b.WriteByte(ch)
		}
		return b.String()
	}
	if len(trimmed) >= 2 && trimmed[0] == '\'' && trimmed[len(trimmed)-1] == '\'' {
		return trimmed[1 : len(trimmed)-1]
	}
	return trimmed
}

// envFileQuote quotes a value for install.env using the double-quote rules
// understood by readEnvFile and the Linux installers.
func envFileQuote(value string) string {
	needsQuote := value == "" || strings.ContainsAny(value, " \t\r\n\"'#$\\")
	if !needsQuote {
		return value
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range value {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '$':
			b.WriteString("$$")
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// setEnvFileValue atomically updates a single key in an env-style file,
// preserving unrelated lines, a leading UTF-8 BOM and CRLF line endings.
func setEnvFileValue(path, key, value string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	text := string(raw)
	bom := ""
	if strings.HasPrefix(text, "\ufeff") {
		bom = "\ufeff"
		text = strings.TrimPrefix(text, "\ufeff")
	}
	crlf := strings.Contains(text, "\r\n")
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	// A trailing newline yields a final empty element; keep it intact.
	trailingNewline := strings.HasSuffix(normalized, "\n")
	if trailingNewline {
		lines = lines[:len(lines)-1]
	}
	replaced := false
	kept := make([]string, 0, len(lines)+1)
	for _, line := range lines {
		trimmed := strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(trimmed, key+"=") {
			if !replaced {
				kept = append(kept, key+"="+envFileQuote(value))
				replaced = true
			}
			// Drop duplicate occurrences of the same key.
			continue
		}
		kept = append(kept, line)
	}
	lines = kept
	if !replaced {
		lines = append(lines, key+"="+envFileQuote(value))
	}
	newline := "\n"
	if crlf {
		newline = "\r\n"
	}
	content := bom + strings.Join(lines, newline)
	if trailingNewline || !replaced {
		content += newline
	}
	return atomicWriteFile(path, []byte(content), 0o644)
}

// atomicWriteFile writes data to a unique temporary file in the same directory,
// fsyncs it, renames it into place, and best-effort fsyncs the directory.
func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmp.Chmod(mode); err != nil {
		cleanup()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if dirFile, err := os.Open(dir); err == nil {
		_ = dirFile.Sync()
		_ = dirFile.Close()
	}
	return nil
}

func itoa(n int) string { return strconv.Itoa(n) }

func parsePortString(raw string) (int, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	for _, r := range trimmed {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	value, err := strconv.Atoi(trimmed)
	if err != nil || value < 1 || value > 65535 {
		return 0, false
	}
	return value, true
}

func fileExistsRegular(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func lstatIsSymlink(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeSymlink != 0
}

func isNotExist(err error) bool {
	return errors.Is(err, os.ErrNotExist)
}

package mcp

import (
	"os"
	"unicode"
	"unicode/utf8"
)

// patFileMaxBytes bounds the raw PAT file read. Surrounding whitespace/newlines
// are allowed; the token itself is limited to MaxPATBytes.
const patFileMaxBytes = 8192

// readConnectorPATFile reads <data>/secrets/pat.txt following symlinks. The final
// target must be a readable regular file holding a single UTF-8 token without
// whitespace or control characters, at most MaxPATBytes bytes. Every failure is
// treated as "PAT not configured" (503); callers never expose the path.
func readConnectorPATFile(path string) (string, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return "", false
	}
	if !info.Mode().IsRegular() {
		return "", false
	}
	if info.Size() > patFileMaxBytes {
		return "", false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	if !utf8.Valid(raw) {
		return "", false
	}
	trimmed := jsTrim(string(raw))
	if trimmed == "" {
		return "", false
	}
	for _, r := range trimmed {
		if unicode.IsSpace(r) || r <= 0x1f || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return "", false
		}
	}
	if len(trimmed) > MaxPATBytes {
		return "", false
	}
	return trimmed, true
}

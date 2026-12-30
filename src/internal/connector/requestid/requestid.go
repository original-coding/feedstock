package requestid

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
)

var Pattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

// Generate returns a new random request identifier.
func Generate() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "req_unknown"
	}
	return "req_" + hex.EncodeToString(b[:])
}

// Resolve keeps a caller-supplied value only when it matches the contract pattern.
func Resolve(value string) string {
	if Pattern.MatchString(value) {
		return value
	}
	return Generate()
}

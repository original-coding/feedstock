package mcp

import (
	"crypto/sha256"
	"crypto/subtle"
	"math"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/original-coding/feedstock/src/internal/connector/requestid"
)

// headerValues collects all raw values for a header name case-insensitively.
func headerValues(header http.Header, name string) []string {
	var values []string
	for key, entries := range header {
		if strings.EqualFold(key, name) {
			values = append(values, entries...)
		}
	}
	return values
}

func headerPresent(header http.Header, name string) bool {
	for key := range header {
		if strings.EqualFold(key, name) {
			return true
		}
	}
	return false
}

func firstHeader(header http.Header, name string) string {
	values := headerValues(header, name)
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

// transportRequestID keeps a caller-supplied X-Request-Id only when it matches
// the contract pattern; otherwise a fresh req_<32 hex> id is generated.
func transportRequestID(r *http.Request) string {
	values := headerValues(r.Header, "X-Request-Id")
	if len(values) == 1 && requestid.Pattern.MatchString(values[0]) {
		return values[0]
	}
	return requestid.Generate()
}

// requestHost returns the single Host header value. In a real net/http server
// r.Host carries it; tests/direct handlers may supply it through the header map.
func requestHost(r *http.Request) (string, bool) {
	values := headerValues(r.Header, "Host")
	if len(values) > 1 {
		return "", false
	}
	if len(values) == 1 {
		if values[0] == "" {
			return "", false
		}
		return values[0], true
	}
	if r.Host == "" {
		return "", false
	}
	return r.Host, true
}

func (h *Handler) allowedHost(host string) bool {
	lower := strings.ToLower(host)
	port := strconv.Itoa(h.mcpPort)
	return lower == "127.0.0.1:"+port || lower == "localhost:"+port || lower == "[::1]:"+port
}

// isLoopbackRemote checks the direct TCP peer address only; proxy headers are
// never trusted.
func isLoopbackRemote(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = strings.Trim(remoteAddr, "[]")
	}
	switch host {
	case "127.0.0.1", "::1", "::ffff:127.0.0.1":
		return true
	default:
		return false
	}
}

// parseBearerAuthorization parses `Authorization: Bearer <token>` per the MCP
// endpoint contract. It returns a non-empty auth error code on failure.
func parseBearerAuthorization(raw string) (string, string) {
	value := jsTrim(raw)
	if value == "" {
		return "", "auth.login_required"
	}
	const scheme = "Bearer"
	if len(value) < len(scheme) || !strings.EqualFold(value[:len(scheme)], scheme) {
		return "", "auth.token_invalid"
	}
	rest := value[len(scheme):]
	if rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
		return "", "auth.token_invalid"
	}
	token := strings.TrimLeft(rest, " \t")
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", "auth.token_invalid"
	}
	if len(token) > MaxBearerBytes {
		return "", "auth.token_invalid"
	}
	return token, ""
}

func secureEqual(a, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

var (
	mediaTypePattern     = regexp.MustCompile(`^[a-z0-9!#$&^_.+-]+/[a-z0-9!#$&^_.+-]+$`)
	mediaParamKeyPattern = regexp.MustCompile("^[a-z0-9!#$%&'*+.^_`|~-]+$")
)

type parsedMediaType struct {
	mediaType string
	params    map[string]string
}

func unescapeQuoted(value string) string {
	var b strings.Builder
	runes := []rune(value)
	for i := 0; i < len(runes); i++ {
		if runes[i] == '\\' && i+1 < len(runes) {
			i++
			b.WriteRune(runes[i])
			continue
		}
		b.WriteRune(runes[i])
	}
	return b.String()
}

func parseMediaType(raw string) (parsedMediaType, bool) {
	segments := strings.Split(raw, ";")
	mediaType := strings.ToLower(strings.TrimSpace(segments[0]))
	if !mediaTypePattern.MatchString(mediaType) {
		return parsedMediaType{}, false
	}
	params := make(map[string]string)
	for _, segment := range segments[1:] {
		trimmed := strings.TrimSpace(segment)
		if trimmed == "" {
			continue
		}
		eq := strings.Index(trimmed, "=")
		if eq <= 0 {
			return parsedMediaType{}, false
		}
		key := strings.ToLower(strings.TrimSpace(trimmed[:eq]))
		value := strings.TrimSpace(trimmed[eq+1:])
		if strings.HasPrefix(value, `"`) {
			if len(value) < 2 || !strings.HasSuffix(value, `"`) {
				return parsedMediaType{}, false
			}
			value = unescapeQuoted(value[1 : len(value)-1])
		}
		if !mediaParamKeyPattern.MatchString(key) {
			return parsedMediaType{}, false
		}
		params[key] = value
	}
	return parsedMediaType{mediaType: mediaType, params: params}, true
}

func validRequestContentType(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	parsed, ok := parseMediaType(raw)
	if !ok || parsed.mediaType != "application/json" {
		return false
	}
	if charset, present := parsed.params["charset"]; present && strings.ToLower(strings.TrimSpace(charset)) != "utf-8" {
		return false
	}
	return true
}

// acceptsJSON reports whether the Accept headers make application/json
// acceptable; the most specific media range wins (matching the contract).
func acceptsJSON(values []string) bool {
	if len(values) == 0 {
		return false
	}
	bestSpecificity := -1
	bestQ := 0.0
	found := false
	for _, header := range values {
		for _, part := range strings.Split(header, ",") {
			trimmed := jsTrim(part)
			if trimmed == "" {
				continue
			}
			segments := strings.Split(trimmed, ";")
			mediaRange := strings.ToLower(strings.TrimSpace(segments[0]))
			slash := strings.Index(mediaRange, "/")
			if slash <= 0 || slash == len(mediaRange)-1 {
				continue
			}
			typ := mediaRange[:slash]
			subtype := mediaRange[slash+1:]
			specificity := -1
			switch {
			case typ == "application" && subtype == "json":
				specificity = 2
			case typ == "application" && subtype == "*":
				specificity = 1
			case typ == "*" && subtype == "*":
				specificity = 0
			}
			if specificity < 0 {
				continue
			}
			q := 1.0
			valid := true
			for _, param := range segments[1:] {
				entry := jsTrim(param)
				if entry == "" {
					continue
				}
				eq := strings.Index(entry, "=")
				if eq <= 0 {
					continue
				}
				key := strings.ToLower(strings.TrimSpace(entry[:eq]))
				if key != "q" {
					continue
				}
				rawQ := strings.TrimSpace(entry[eq+1:])
				parsedQ := 0.0
				if rawQ != "" {
					f, err := strconv.ParseFloat(rawQ, 64)
					if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > 1 {
						valid = false
						break
					}
					parsedQ = f
				}
				q = parsedQ
			}
			if !valid {
				continue
			}
			if !found || specificity > bestSpecificity || (specificity == bestSpecificity && q > bestQ) {
				found = true
				bestSpecificity = specificity
				bestQ = q
			}
		}
	}
	return found && bestQ > 0
}

func acceptableContentEncoding(values []string) bool {
	if len(values) == 0 {
		return true
	}
	for _, value := range values {
		if strings.ToLower(strings.TrimSpace(value)) != "identity" {
			return false
		}
	}
	return true
}

func allDigits(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

// contentLengthTooLarge checks the declared body size before authentication.
func contentLengthTooLarge(r *http.Request) bool {
	for _, raw := range headerValues(r.Header, "Content-Length") {
		trimmed := strings.TrimSpace(raw)
		if !allDigits(trimmed) {
			continue
		}
		if length, err := strconv.ParseInt(trimmed, 10, 64); err == nil && length > MaxBodyBytes {
			return true
		}
	}
	return r.ContentLength > MaxBodyBytes
}

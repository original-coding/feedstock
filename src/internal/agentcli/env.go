package agentcli

import (
	"os"
	"strings"
)

// readEnvFile parses the connector install.env format: KEY=value lines, optional comments,
// CRLF, a leading UTF-8 BOM, and single/double quoted values.
func readEnvFile(path string) (map[string]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	text := string(raw)
	text = strings.TrimPrefix(text, "\ufeff")
	result := make(map[string]string)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.Index(line, "=")
		if idx <= 0 {
			continue
		}
		key := line[:idx]
		if _, exists := result[key]; exists {
			continue
		}
		result[key] = unquoteEnvValue(line[idx+1:])
	}
	return result, nil
}

func unquoteEnvValue(value string) string {
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		inner := value[1 : len(value)-1]
		var b strings.Builder
		for i := 0; i < len(inner); i++ {
			if inner[i] == '\\' && i+1 < len(inner) {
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
			if inner[i] == '$' && i+1 < len(inner) && inner[i+1] == '$' {
				b.WriteByte('$')
				i++
				continue
			}
			b.WriteByte(inner[i])
		}
		return b.String()
	}
	if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
		return value[1 : len(value)-1]
	}
	return value
}

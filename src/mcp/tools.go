package mcp

import (
	"strings"
)

// invalidArgs 构造参数语义错误（schema 通过后的本地语义校验）。
func invalidArgs(issues ...validationIssue) *toolError {
	return &toolError{Code: CodeInvalidArguments, Message: formatValidationIssues(issues)}
}

// normalizeUUID 校验 8-4-4-4-12 十六进制 UUID 并归一为小写。
func normalizeUUID(raw string) (string, bool) {
	if !uuidArgPattern.MatchString(raw) {
		return "", false
	}
	return strings.ToLower(raw), true
}

func isZeroUUID(lower string) bool {
	return lower == "00000000-0000-0000-0000-000000000000"
}

func argString(args map[string]any, key string) (string, bool) {
	v, ok := args[key]
	if !ok {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func argInt(args map[string]any, key string) (int64, bool) {
	v, ok := args[key]
	if !ok {
		return 0, false
	}
	return parseJSONInteger(v)
}

func argStringSlice(args map[string]any, key string) ([]string, bool) {
	v, ok := args[key]
	if !ok {
		return nil, false
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		s, ok := item.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// jsonSchema 是 spec/mcp/tools.json 中 inputSchema/outputSchema 所需 JSON Schema
// 子集的类型化表示（2020-12）。仅支持契约实际使用的关键字；遇到未知结构在加载
// 阶段即可通过测试发现。
type jsonSchema struct {
	Type                 string                 `json:"type"`
	Properties           map[string]*jsonSchema `json:"properties"`
	Required             []string               `json:"required"`
	AdditionalProperties *bool                  `json:"additionalProperties"`
	Enum                 []rawJSONValue         `json:"enum"`
	Const                *rawJSONValue          `json:"const"`
	Pattern              string                 `json:"pattern"`
	MinLength            *int                   `json:"minLength"`
	MaxLength            *int                   `json:"maxLength"`
	Minimum              *int64                 `json:"minimum"`
	Maximum              *int64                 `json:"maximum"`
	MinItems             *int                   `json:"minItems"`
	MaxItems             *int                   `json:"maxItems"`
	Items                *jsonSchema            `json:"items"`
	Format               string                 `json:"format"`

	patternRe *regexp.Regexp
}

// rawJSONValue 以 UseNumber 解码任意 JSON 值（用于 enum/const 比较）。
type rawJSONValue struct {
	v any
}

func (r *rawJSONValue) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return dec.Decode(&r.v)
}

// compile 预编译正则并递归检查 schema。
func (s *jsonSchema) compile() error {
	if s == nil {
		return nil
	}
	if s.Pattern != "" {
		re, err := regexp.Compile(s.Pattern)
		if err != nil {
			return fmt.Errorf("invalid schema pattern: %w", err)
		}
		s.patternRe = re
	}
	for _, child := range s.Properties {
		if err := child.compile(); err != nil {
			return err
		}
	}
	if err := s.Items.compile(); err != nil {
		return err
	}
	return nil
}

type validationIssue struct {
	Field  string
	Reason string
}

func (i validationIssue) String() string {
	if i.Field == "" {
		return i.Reason
	}
	return i.Field + ": " + i.Reason
}

// formatValidationIssues 生成 `invalid arguments: <field>: <reason>[; ...]` 文本。
func formatValidationIssues(issues []validationIssue) string {
	parts := make([]string, 0, len(issues))
	for _, issue := range issues {
		parts = append(parts, issue.String())
	}
	return "invalid arguments: " + strings.Join(parts, "; ")
}

var uuidArgPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// validateRaw 按 schema 校验原始 JSON 值。
func validateRaw(s *jsonSchema, raw []byte) []validationIssue {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return []validationIssue{{Reason: "invalid JSON"}}
	}
	var issues []validationIssue
	validateValue(s, v, "", &issues)
	return issues
}

func joinField(parent, child string) string {
	if parent == "" {
		return child
	}
	return parent + "." + child
}

func addIssue(issues *[]validationIssue, field, reason string) {
	*issues = append(*issues, validationIssue{Field: field, Reason: reason})
}

func validateValue(s *jsonSchema, v any, field string, issues *[]validationIssue) {
	if s == nil {
		return
	}
	switch s.Type {
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			addIssue(issues, field, "must be an object")
			return
		}
		validateObject(s, m, field, issues)
	case "array":
		arr, ok := v.([]any)
		if !ok {
			addIssue(issues, field, "must be an array")
			return
		}
		if s.MinItems != nil && len(arr) < *s.MinItems {
			addIssue(issues, field, fmt.Sprintf("must contain at least %d items", *s.MinItems))
		}
		if s.MaxItems != nil && len(arr) > *s.MaxItems {
			addIssue(issues, field, fmt.Sprintf("must contain at most %d items", *s.MaxItems))
		}
		if s.Items != nil {
			for i, item := range arr {
				validateValue(s.Items, item, fmt.Sprintf("%s[%d]", field, i), issues)
			}
		}
	case "string":
		str, ok := v.(string)
		if !ok {
			addIssue(issues, field, "must be a string")
			return
		}
		validateString(s, str, field, issues)
	case "integer":
		n, ok := parseJSONInteger(v)
		if !ok {
			addIssue(issues, field, "must be an integer")
			return
		}
		if s.Minimum != nil && n < *s.Minimum {
			addIssue(issues, field, fmt.Sprintf("must be >= %d", *s.Minimum))
		}
		if s.Maximum != nil && n > *s.Maximum {
			addIssue(issues, field, fmt.Sprintf("must be <= %d", *s.Maximum))
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			addIssue(issues, field, "must be a boolean")
			return
		}
	case "number":
		if _, ok := v.(json.Number); !ok {
			addIssue(issues, field, "must be a number")
			return
		}
	default:
		// 未声明 type 的 schema 不做类型约束。
	}
	validateEnumConst(s, v, field, issues)
}

func validateObject(s *jsonSchema, m map[string]any, field string, issues *[]validationIssue) {
	for _, key := range s.Required {
		if _, ok := m[key]; !ok {
			addIssue(issues, joinField(field, key), "required")
		}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		child, known := s.Properties[key]
		if !known {
			if s.AdditionalProperties != nil && !*s.AdditionalProperties {
				addIssue(issues, joinField(field, key), "unknown argument")
			}
			continue
		}
		validateValue(child, m[key], joinField(field, key), issues)
	}
}

func validateString(s *jsonSchema, str, field string, issues *[]validationIssue) {
	n := utf8.RuneCountInString(str)
	if s.MinLength != nil && n < *s.MinLength {
		addIssue(issues, field, fmt.Sprintf("must be at least %d characters", *s.MinLength))
	}
	if s.MaxLength != nil && n > *s.MaxLength {
		addIssue(issues, field, fmt.Sprintf("must be at most %d characters", *s.MaxLength))
	}
	matched := true
	if s.patternRe != nil && !s.patternRe.MatchString(str) {
		matched = false
		addIssue(issues, field, patternReason(s.Format))
	} else if s.Format == "uuid" && !uuidArgPattern.MatchString(str) {
		matched = false
		addIssue(issues, field, "invalid UUID")
	}
	if matched && s.Format == "date-time" {
		if _, err := time.Parse(time.RFC3339Nano, str); err != nil {
			addIssue(issues, field, "invalid date-time")
		}
	}
}

func patternReason(format string) string {
	switch format {
	case "uuid":
		return "invalid UUID"
	case "date-time":
		return "invalid date-time"
	default:
		return "does not match the required pattern"
	}
}

func validateEnumConst(s *jsonSchema, v any, field string, issues *[]validationIssue) {
	if s.Const != nil && !jsonValuesEqual(v, s.Const.v) {
		addIssue(issues, field, "must equal "+compactJSON(s.Const.v))
	}
	if len(s.Enum) > 0 {
		found := false
		values := make([]any, 0, len(s.Enum))
		for _, e := range s.Enum {
			values = append(values, e.v)
			if jsonValuesEqual(v, e.v) {
				found = true
			}
		}
		if !found {
			addIssue(issues, field, "must be one of "+compactJSON(values))
		}
	}
}

func compactJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// jsonValuesEqual 比较两个已用 UseNumber 解码的 JSON 值。
func jsonValuesEqual(a, b any) bool {
	if an, aok := a.(json.Number); aok {
		if bn, bok := b.(json.Number); bok {
			ar, aok := new(big.Rat).SetString(string(an))
			br, bok := new(big.Rat).SetString(string(bn))
			return aok && bok && ar.Cmp(br) == 0
		}
		return false
	}
	return reflect.DeepEqual(a, b)
}

// parseJSONInteger 接受 JSON 整数及零小数部分的数字（如 1.0、1e2），拒绝布尔、
// 字符串、非整数与超出 int64 的值。
func parseJSONInteger(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		r, ok := new(big.Rat).SetString(string(n))
		if !ok || !r.IsInt() {
			return 0, false
		}
		num := r.Num()
		if !num.IsInt64() {
			return 0, false
		}
		return num.Int64(), true
	case int:
		return int64(n), true
	case int64:
		return n, true
	case int32:
		return int64(n), true
	default:
		return 0, false
	}
}

// decodeJSONObject 把原始 JSON 对象解码为 map[string]any（UseNumber）。
func decodeJSONObject(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("not a JSON object")
	}
	return m, nil
}

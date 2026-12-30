package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Schema is the JSON Schema 2020-12 subset used by spec/mcp/tools.json.
type Schema struct {
	Type                 string             `json:"type"`
	Properties           map[string]*Schema `json:"properties"`
	Required             []string           `json:"required"`
	AdditionalProperties *bool              `json:"additionalProperties"`
	Enum                 []any              `json:"enum"`
	Const                json.RawMessage    `json:"const"`
	Pattern              string             `json:"pattern"`
	MinLength            *int               `json:"minLength"`
	MaxLength            *int               `json:"maxLength"`
	Minimum              *float64           `json:"minimum"`
	Maximum              *float64           `json:"maximum"`
	MinItems             *int               `json:"minItems"`
	MaxItems             *int               `json:"maxItems"`
	Items                *Schema            `json:"items"`
	Format               string             `json:"format"`

	re       *regexp.Regexp
	hasConst bool
	constVal any
}

func (s *Schema) prepare() {
	if s == nil {
		return
	}
	if s.Pattern != "" {
		s.re = regexp.MustCompile(s.Pattern)
	}
	if len(s.Const) > 0 {
		s.hasConst = true
		_ = decodeJSONWithNumbers(s.Const, &s.constVal)
	}
	for _, child := range s.Properties {
		child.prepare()
	}
	if s.Items != nil {
		s.Items.prepare()
	}
}

// ValidationIssue is one input/output schema validation finding.
type ValidationIssue struct {
	Field  string
	Reason string
}

func formatValidationIssues(issues []ValidationIssue) string {
	parts := make([]string, 0, len(issues))
	for _, issue := range issues {
		if issue.Field == "" {
			parts = append(parts, issue.Reason)
		} else {
			parts = append(parts, issue.Field+": "+issue.Reason)
		}
	}
	return "invalid arguments: " + strings.Join(parts, "; ")
}

func joinField(parent, child string) string {
	if parent == "" {
		return child
	}
	return parent + "." + child
}

func compactJSON(value any) string {
	data, err := marshalJSON(value)
	if err != nil {
		return ""
	}
	return string(data)
}

func toFloat(value any) (float64, bool) {
	switch n := value.(type) {
	case json.Number:
		f, err := strconv.ParseFloat(string(n), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return n, true
	case float32:
		f := float64(n)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

func valuesEqual(a, b any) bool {
	if af, ok := toFloat(a); ok {
		bf, ok := toFloat(b)
		return ok && af == bf
	}
	switch av := a.(type) {
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	case nil:
		return b == nil
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !valuesEqual(av[i], bv[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for key, item := range av {
			other, ok := bv[key]
			if !ok || !valuesEqual(item, other) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

const maxSafeInteger = float64(1<<53 - 1)

// parseJSONInteger accepts JSON integers and integer-valued numbers (1.0, 1e2)
// within the IEEE-754 safe integer range.
func parseJSONInteger(value any) (int64, bool) {
	switch n := value.(type) {
	case json.Number:
		f, err := strconv.ParseFloat(string(n), 64)
		if err != nil {
			return 0, false
		}
		return floatToSafeInt(f)
	case float64:
		return floatToSafeInt(n)
	case float32:
		return floatToSafeInt(float64(n))
	case int:
		return int64(n), true
	case int64:
		if float64(n) < -maxSafeInteger || float64(n) > maxSafeInteger {
			return 0, false
		}
		return n, true
	default:
		return 0, false
	}
}

func floatToSafeInt(f float64) (int64, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f {
		return 0, false
	}
	if math.Abs(f) > maxSafeInteger {
		return 0, false
	}
	return int64(f), true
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

func validateString(schema *Schema, value, field string, issues *[]ValidationIssue) {
	length := utf8.RuneCountInString(value)
	if schema.MinLength != nil && length < *schema.MinLength {
		*issues = append(*issues, ValidationIssue{Field: field, Reason: fmt.Sprintf("must be at least %d characters", *schema.MinLength)})
	}
	if schema.MaxLength != nil && length > *schema.MaxLength {
		*issues = append(*issues, ValidationIssue{Field: field, Reason: fmt.Sprintf("must be at most %d characters", *schema.MaxLength)})
	}
	matched := true
	if schema.Pattern != "" && (schema.re == nil || !schema.re.MatchString(value)) {
		matched = false
		*issues = append(*issues, ValidationIssue{Field: field, Reason: patternReason(schema.Format)})
	} else if schema.Format == "uuid" && !uuidPattern.MatchString(value) {
		matched = false
		*issues = append(*issues, ValidationIssue{Field: field, Reason: "invalid UUID"})
	}
	if matched && schema.Format == "date-time" {
		if _, ok := normalizeDateTime(value); !ok {
			*issues = append(*issues, ValidationIssue{Field: field, Reason: "invalid date-time"})
		}
	}
}

func validateEnumConst(schema *Schema, value any, field string, issues *[]ValidationIssue) {
	if schema.hasConst && !valuesEqual(value, schema.constVal) {
		*issues = append(*issues, ValidationIssue{Field: field, Reason: "must equal " + compactJSON(schema.constVal)})
	}
	if len(schema.Enum) > 0 {
		match := false
		for _, entry := range schema.Enum {
			if valuesEqual(value, entry) {
				match = true
				break
			}
		}
		if !match {
			*issues = append(*issues, ValidationIssue{Field: field, Reason: "must be one of " + compactJSON(schema.Enum)})
		}
	}
}

func validateValue(schema *Schema, value any, field string, issues *[]ValidationIssue) {
	switch schema.Type {
	case "object":
		object, ok := value.(map[string]any)
		if !ok {
			*issues = append(*issues, ValidationIssue{Field: field, Reason: "must be an object"})
			return
		}
		for _, required := range schema.Required {
			if _, present := object[required]; !present {
				*issues = append(*issues, ValidationIssue{Field: joinField(field, required), Reason: "required"})
			}
		}
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if child, ok := schema.Properties[key]; ok {
				validateValue(child, object[key], joinField(field, key), issues)
			} else if schema.AdditionalProperties != nil && !*schema.AdditionalProperties {
				*issues = append(*issues, ValidationIssue{Field: joinField(field, key), Reason: "unknown argument"})
			}
		}
	case "array":
		array, ok := value.([]any)
		if !ok {
			*issues = append(*issues, ValidationIssue{Field: field, Reason: "must be an array"})
			return
		}
		if schema.MinItems != nil && len(array) < *schema.MinItems {
			*issues = append(*issues, ValidationIssue{Field: field, Reason: fmt.Sprintf("must contain at least %d items", *schema.MinItems)})
		}
		if schema.MaxItems != nil && len(array) > *schema.MaxItems {
			*issues = append(*issues, ValidationIssue{Field: field, Reason: fmt.Sprintf("must contain at most %d items", *schema.MaxItems)})
		}
		if schema.Items != nil {
			for index, item := range array {
				validateValue(schema.Items, item, fmt.Sprintf("%s[%d]", field, index), issues)
			}
		}
	case "string":
		text, ok := value.(string)
		if !ok {
			*issues = append(*issues, ValidationIssue{Field: field, Reason: "must be a string"})
			return
		}
		validateString(schema, text, field, issues)
	case "integer":
		parsed, ok := parseJSONInteger(value)
		if !ok {
			*issues = append(*issues, ValidationIssue{Field: field, Reason: "must be an integer"})
			return
		}
		if schema.Minimum != nil && float64(parsed) < *schema.Minimum {
			*issues = append(*issues, ValidationIssue{Field: field, Reason: fmt.Sprintf("must be >= %s", compactNumber(*schema.Minimum))})
		}
		if schema.Maximum != nil && float64(parsed) > *schema.Maximum {
			*issues = append(*issues, ValidationIssue{Field: field, Reason: fmt.Sprintf("must be <= %s", compactNumber(*schema.Maximum))})
		}
	case "number":
		if _, ok := toFloat(value); !ok {
			*issues = append(*issues, ValidationIssue{Field: field, Reason: "must be a number"})
			return
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			*issues = append(*issues, ValidationIssue{Field: field, Reason: "must be a boolean"})
			return
		}
	}
	validateEnumConst(schema, value, field, issues)
}

func compactNumber(value float64) string {
	if value == math.Trunc(value) {
		return strconv.FormatInt(int64(value), 10)
	}
	return strconv.FormatFloat(value, 'g', -1, 64)
}

// validateSchemaValue validates a decoded JSON value and returns issues in a
// deterministic order: required fields in schema order, then object keys sorted
// lexicographically (known properties and unknown fields share that ordering),
// arrays count first then items in order.
func validateSchemaValue(schema *Schema, value any) []ValidationIssue {
	if schema == nil {
		return []ValidationIssue{{Reason: "schema is missing"}}
	}
	issues := make([]ValidationIssue, 0)
	validateValue(schema, value, "", &issues)
	return issues
}

var errProjection = errors.New("value does not match the schema shape")

// projectToSchema projects a decoded value onto schema-declared fields,
// recursively dropping undeclared center fields. Missing fields stay missing so
// output validation can detect them.
func projectToSchema(schema *Schema, value any) (any, error) {
	switch schema.Type {
	case "object":
		object, ok := value.(map[string]any)
		if !ok {
			return nil, errProjection
		}
		out := make(map[string]any, len(schema.Properties))
		for key, child := range schema.Properties {
			if item, present := object[key]; present {
				projected, err := projectToSchema(child, item)
				if err != nil {
					return nil, err
				}
				out[key] = projected
			}
		}
		return out, nil
	case "array":
		array, ok := value.([]any)
		if !ok || schema.Items == nil {
			return nil, errProjection
		}
		out := make([]any, len(array))
		for index, item := range array {
			projected, err := projectToSchema(schema.Items, item)
			if err != nil {
				return nil, err
			}
			out[index] = projected
		}
		return out, nil
	default:
		return value, nil
	}
}

// normalizeUUID validates an 8-4-4-4-12 UUID and normalizes it to lowercase;
// the all-zero UUID is rejected.
func normalizeUUID(raw string) (string, bool) {
	if !uuidPattern.MatchString(raw) {
		return "", false
	}
	lower := strings.ToLower(raw)
	if lower == zeroUUID {
		return "", false
	}
	return lower, true
}

var rfc3339Pattern = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.(\d{1,9}))?(Z|([+-])(\d{2}):(\d{2}))$`)

func daysInMonth(year, month int) int {
	if month == 2 {
		leap := (year%4 == 0 && year%100 != 0) || year%400 == 0
		if leap {
			return 29
		}
		return 28
	}
	switch month {
	case 4, 6, 9, 11:
		return 30
	default:
		return 31
	}
}

func parseRFC3339(raw string) (epochSeconds int64, nanos int64, fraction string, ok bool) {
	match := rfc3339Pattern.FindStringSubmatch(raw)
	if match == nil {
		return 0, 0, "", false
	}
	atoi := func(value string) int {
		n, _ := strconv.Atoi(value)
		return n
	}
	year := atoi(match[1])
	month := atoi(match[2])
	day := atoi(match[3])
	hour := atoi(match[4])
	minute := atoi(match[5])
	second := atoi(match[6])
	fraction = match[7]
	if month < 1 || month > 12 {
		return 0, 0, "", false
	}
	if day < 1 || day > daysInMonth(year, month) {
		return 0, 0, "", false
	}
	if hour > 23 || minute > 59 || second > 59 {
		return 0, 0, "", false
	}
	offsetMinutes := 0
	if match[8] != "Z" {
		offsetHour := atoi(match[10])
		offsetMinute := atoi(match[11])
		if offsetHour > 23 || offsetMinute > 59 {
			return 0, 0, "", false
		}
		offsetMinutes = (offsetHour*60 + offsetMinute) * 1
		if match[9] == "-" {
			offsetMinutes = -offsetMinutes
		}
	}
	local := time.Date(year, time.Month(month), day, hour, minute, second, 0, time.UTC)
	epochSeconds = local.Unix() - int64(offsetMinutes)*60
	nanos = 0
	if fraction != "" {
		digits := fraction + strings.Repeat("0", 9-len(fraction))
		nanos, _ = strconv.ParseInt(digits, 10, 64)
	}
	return epochSeconds, nanos, fraction, true
}

// normalizeDateTime parses an RFC 3339 timestamp and normalizes it to UTC ("Z"),
// preserving fractional seconds up to nanoseconds and trimming trailing zeros.
func normalizeDateTime(raw string) (string, bool) {
	epochSeconds, _, fraction, ok := parseRFC3339(raw)
	if !ok {
		return "", false
	}
	utc := time.Unix(epochSeconds, 0).UTC()
	base := fmt.Sprintf("%04d-%02d-%02dT%02d:%02d:%02d",
		utc.Year(), int(utc.Month()), utc.Day(), utc.Hour(), utc.Minute(), utc.Second())
	trimmed := strings.TrimRight(fraction, "0")
	if trimmed != "" {
		base += "." + trimmed
	}
	return base + "Z", true
}

// compareRFC3339 compares two raw RFC 3339 timestamps exactly; ok is false if
// either value cannot be parsed.
func compareRFC3339(a, b string) (int, bool) {
	asec, ananos, _, aok := parseRFC3339(a)
	bsec, bnanos, _, bok := parseRFC3339(b)
	if !aok || !bok {
		return 0, false
	}
	if asec != bsec {
		if asec < bsec {
			return -1, true
		}
		return 1, true
	}
	if ananos != bnanos {
		if ananos < bnanos {
			return -1, true
		}
		return 1, true
	}
	return 0, true
}

package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"unicode/utf8"
)

// projectToSchema 按 outputSchema 投影中心响应：只保留契约声明的字段（递归），
// 丢弃中心响应中的未声明字段；缺失字段保持缺失，由 outputSchema 校验发现错误。
func projectToSchema(s *jsonSchema, v any) (any, error) {
	if s == nil {
		return v, nil
	}
	switch s.Type {
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return nil, errors.New("expected object")
		}
		out := make(map[string]any, len(s.Properties))
		for key, child := range s.Properties {
			val, ok := m[key]
			if !ok {
				continue
			}
			pv, err := projectToSchema(child, val)
			if err != nil {
				return nil, err
			}
			out[key] = pv
		}
		return out, nil
	case "array":
		arr, ok := v.([]any)
		if !ok {
			return nil, errors.New("expected array")
		}
		if s.Items == nil {
			return nil, errors.New("array schema has no items")
		}
		out := make([]any, len(arr))
		for i, item := range arr {
			pv, err := projectToSchema(s.Items, item)
			if err != nil {
				return nil, err
			}
			out[i] = pv
		}
		return out, nil
	default:
		return v, nil
	}
}

// decodeCenterObject 严格解码中心 JSON 响应为对象（合法 UTF-8、无尾随内容）。
func decodeCenterObject(raw []byte) (map[string]any, error) {
	if !utf8.Valid(raw) {
		return nil, errors.New("invalid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	// 不允许尾随非空白内容。
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return nil, errors.New("trailing data")
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("not a JSON object")
	}
	return m, nil
}

// outputSchema 返回指定工具的 outputSchema。
func (p *Processor) outputSchema(tool string) *jsonSchema {
	if def, ok := p.tools[tool]; ok {
		return def.OutputSchema
	}
	return nil
}

// projectSearchPage 投影并校验 SearchPage 输出。
func (p *Processor) projectSearchPage(raw []byte, rid string) (map[string]any, *toolError) {
	doc, err := decodeCenterObject(raw)
	if err != nil {
		return nil, &toolError{Code: CodeCenterInvalidResponse, RequestID: rid}
	}
	// 检索结果本身带 schema_version；不是 "1" 时为不支持的响应版本。
	if sv, ok := doc["schema_version"].(string); !ok || sv != "1" {
		return nil, &toolError{Code: CodeCenterInvalidResponse, RequestID: rid}
	}
	schema := p.outputSchema("feedstock_search_projects")
	projected, err := projectToSchema(schema, doc)
	if err != nil {
		return nil, &toolError{Code: CodeCenterInvalidResponse, RequestID: rid}
	}
	out, ok := projected.(map[string]any)
	if !ok {
		return nil, &toolError{Code: CodeCenterInvalidResponse, RequestID: rid}
	}
	out["request_id"] = rid
	if issues := validateValueIssues(schema, out); len(issues) > 0 {
		return nil, &toolError{Code: CodeCenterInvalidResponse, RequestID: rid}
	}
	return out, nil
}

// projectProjectDetail 投影并校验 ProjectDetail（get_project 输出基础，不含 schema_version/request_id）。
func (p *Processor) projectProjectDetail(doc map[string]any, rid string) (map[string]any, *toolError) {
	schema := p.outputSchema("feedstock_get_project")
	projected, err := projectToSchema(schema, doc)
	if err != nil {
		return nil, &toolError{Code: CodeCenterInvalidResponse, RequestID: rid}
	}
	out, ok := projected.(map[string]any)
	if !ok {
		return nil, &toolError{Code: CodeCenterInvalidResponse, RequestID: rid}
	}
	out["schema_version"] = "1"
	out["request_id"] = rid
	if issues := validateValueIssues(schema, out); len(issues) > 0 {
		return nil, &toolError{Code: CodeCenterInvalidResponse, RequestID: rid}
	}
	return out, nil
}

// validateValueIssues 校验已解码的值（map/slice/json.Number）是否符合 schema。
func validateValueIssues(schema *jsonSchema, v any) []validationIssue {
	var issues []validationIssue
	validateValue(schema, v, "", &issues)
	return issues
}

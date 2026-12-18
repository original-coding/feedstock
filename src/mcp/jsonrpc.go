package mcp

import (
	"bytes"
	"encoding/json"
	"regexp"
	"unicode/utf8"
)

// JSON-RPC 2.0 错误码（spec/mcp/README.md 4.5）。
const (
	rpcParseError     = -32700
	rpcInvalidRequest = -32600
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
	rpcInternalError  = -32603
)

var jsonIntegerIDPattern = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)

// rpcEnvelope 是解析并校验过 JSON-RPC 信封的请求/通知。
type rpcEnvelope struct {
	ID        json.RawMessage // 原始 id（仅 HasID 时有效）
	HasID     bool
	Method    string
	Params    json.RawMessage // nil 表示未提供
	hasParams bool
}

func (e *rpcEnvelope) idOrNull() json.RawMessage {
	if e.HasID && len(e.ID) > 0 {
		return e.ID
	}
	return json.RawMessage("null")
}

// rpcError 是 JSON-RPC error 对象。
type rpcError struct {
	Code    int
	Message string
	Data    any
}

func errParse() *rpcError {
	return &rpcError{Code: rpcParseError, Message: "Parse error"}
}

func errInvalidRequest(message string) *rpcError {
	if message == "" {
		message = "Invalid Request"
	}
	return &rpcError{Code: rpcInvalidRequest, Message: message}
}

func errInvalidParams(message string) *rpcError {
	if message == "" {
		message = "Invalid params"
	}
	return &rpcError{Code: rpcInvalidParams, Message: message}
}

func errMethodNotFound() *rpcError {
	return &rpcError{Code: rpcMethodNotFound, Message: "Method not found"}
}

// parseEnvelope 解析单条 JSON-RPC 消息。返回的 errID 用于错误响应：
// 能确定合法请求 id 时回显，否则为 nil（响应写 null）。
func parseEnvelope(line []byte) (env *rpcEnvelope, errID json.RawMessage, rerr *rpcError) {
	if !utf8.Valid(line) {
		return nil, nil, errParse()
	}
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return nil, nil, errParse()
	}
	if trimmed[0] != '{' {
		return nil, nil, errInvalidRequest("")
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return nil, nil, errInvalidRequest("")
	}

	var idRaw json.RawMessage
	if rawID, ok := raw["id"]; ok {
		// 出现 id 字段即为请求；id 非法时按 -32600 处理，响应 id 为 null。
		if !validateRPCID(rawID) {
			return nil, nil, errInvalidRequest("")
		}
		idRaw = rawID
	}
	responseID := func() json.RawMessage { return idRaw }

	jsonrpcRaw, ok := raw["jsonrpc"]
	if !ok {
		return nil, responseID(), errInvalidRequest("")
	}
	var version string
	if err := json.Unmarshal(jsonrpcRaw, &version); err != nil || version != "2.0" {
		return nil, responseID(), errInvalidRequest("")
	}

	methodRaw, ok := raw["method"]
	if !ok {
		return nil, responseID(), errInvalidRequest("")
	}
	var method string
	if err := json.Unmarshal(methodRaw, &method); err != nil || method == "" {
		return nil, responseID(), errInvalidRequest("")
	}

	paramsRaw, hasParams := raw["params"]
	if hasParams {
		// 保留原始 JSON（含 null）；各方法自行校验类型。
		paramsRaw = bytes.TrimSpace(paramsRaw)
	}
	return &rpcEnvelope{ID: idRaw, HasID: len(idRaw) > 0, Method: method, Params: paramsRaw, hasParams: hasParams}, nil, nil
}

// validateRPCID 校验请求 id：必须是字符串或整数（不接受 null、布尔、对象、数组、小数）。
func validateRPCID(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	if trimmed[0] == '"' {
		var s string
		return json.Unmarshal(trimmed, &s) == nil
	}
	return jsonIntegerIDPattern.Match(trimmed)
}

type rpcErrorBody struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// marshalResult 构造 JSON-RPC 成功响应；id 为 nil 时写 null。
func marshalResult(id json.RawMessage, result json.RawMessage) []byte {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	var b bytes.Buffer
	b.Grow(len(result) + len(id) + 40)
	b.WriteString(`{"jsonrpc":"2.0","id":`)
	b.Write(id)
	b.WriteString(`,"result":`)
	b.Write(result)
	b.WriteByte('}')
	return b.Bytes()
}

// marshalError 构造 JSON-RPC 错误响应；id 为 nil 时写 null。
func marshalError(id json.RawMessage, e *rpcError) []byte {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	body, _ := json.Marshal(rpcErrorBody{Code: e.Code, Message: e.Message, Data: e.Data})
	var b bytes.Buffer
	b.Grow(len(body) + len(id) + 40)
	b.WriteString(`{"jsonrpc":"2.0","id":`)
	b.Write(id)
	b.WriteString(`,"error":`)
	b.Write(body)
	b.WriteByte('}')
	return b.Bytes()
}

// isJSONObject 判断原始 JSON 是否为对象（非 null、非数组）。
func isJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{'
}

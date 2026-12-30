package mcp

import (
	"bytes"
	"encoding/json"
	"io"
	"sort"
	"unicode/utf8"
)

// JSON-RPC error codes (spec/mcp/README.md §4.4).
const (
	rpcParseError     = -32700
	rpcInvalidRequest = -32600
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
	rpcInternalError  = -32603
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type envelope struct {
	hasID         bool
	id            any // string or int64
	method        string
	paramsPresent bool
	params        any
}

func sortedKeys(object map[string]any) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func decodeSingleJSONValue(raw []byte) (any, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, false
	}
	return value, true
}

func parseRPCID(value any) (any, bool) {
	switch candidate := value.(type) {
	case string:
		return candidate, true
	case json.Number:
		parsed, ok := parseJSONInteger(candidate)
		if !ok {
			return nil, false
		}
		return parsed, true
	default:
		return nil, false
	}
}

// parseEnvelope validates the request body and JSON-RPC envelope. On failure it
// returns the JSON-RPC error and the id to echo (nil unless a valid id could be
// determined).
func parseEnvelope(raw []byte) (*envelope, *rpcError, any) {
	if !utf8.Valid(raw) {
		return nil, &rpcError{Code: rpcParseError, Message: "Parse error"}, nil
	}
	text := jsTrim(string(raw))
	if text == "" {
		return nil, &rpcError{Code: rpcParseError, Message: "Parse error"}, nil
	}
	value, ok := decodeSingleJSONValue([]byte(text))
	if !ok {
		return nil, &rpcError{Code: rpcParseError, Message: "Parse error"}, nil
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, &rpcError{Code: rpcInvalidRequest, Message: "Invalid Request"}, nil
	}

	hasID := false
	var id any
	if candidate, present := object["id"]; present {
		parsed, valid := parseRPCID(candidate)
		if !valid {
			return nil, &rpcError{Code: rpcInvalidRequest, Message: "Invalid Request"}, nil
		}
		hasID = true
		id = parsed
	}
	var echoID any
	if hasID {
		echoID = id
	}
	if jsonrpc, _ := object["jsonrpc"].(string); jsonrpc != "2.0" {
		return nil, &rpcError{Code: rpcInvalidRequest, Message: "Invalid Request"}, echoID
	}
	method, ok := object["method"].(string)
	if !ok || method == "" {
		return nil, &rpcError{Code: rpcInvalidRequest, Message: "Invalid Request"}, echoID
	}
	params, paramsPresent := object["params"]
	return &envelope{
		hasID:         hasID,
		id:            id,
		method:        method,
		paramsPresent: paramsPresent,
		params:        params,
	}, nil, nil
}

func validateInitializeParams(env *envelope) (string, string) {
	params, ok := env.params.(map[string]any)
	if !ok {
		return "", "params must be an object"
	}
	rawVersion, present := params["protocolVersion"]
	if !present {
		return "", "protocolVersion is required"
	}
	version, ok := rawVersion.(string)
	if !ok {
		return "", "protocolVersion must be a string"
	}
	rawCapabilities, present := params["capabilities"]
	if !present {
		return "", "capabilities is required"
	}
	if _, ok := rawCapabilities.(map[string]any); !ok {
		return "", "capabilities must be an object"
	}
	rawClientInfo, present := params["clientInfo"]
	if !present {
		return "", "clientInfo is required"
	}
	clientInfo, ok := rawClientInfo.(map[string]any)
	if !ok {
		return "", "clientInfo must be an object"
	}
	rawName, present := clientInfo["name"]
	if !present {
		return "", "clientInfo.name is required"
	}
	if _, ok := rawName.(string); !ok {
		return "", "clientInfo.name must be a string"
	}
	rawClientVersion, present := clientInfo["version"]
	if !present {
		return "", "clientInfo.version is required"
	}
	if _, ok := rawClientVersion.(string); !ok {
		return "", "clientInfo.version must be a string"
	}
	if rawTitle, present := clientInfo["title"]; present {
		if _, ok := rawTitle.(string); !ok {
			return "", "clientInfo.title must be a string"
		}
	}
	return version, ""
}

func validateToolsListParams(env *envelope) string {
	if !env.paramsPresent {
		return ""
	}
	params, ok := env.params.(map[string]any)
	if !ok {
		return "params must be an object"
	}
	for _, key := range sortedKeys(params) {
		if key != "_meta" {
			return "unexpected field: " + key
		}
		if _, ok := params[key].(map[string]any); !ok {
			return "_meta must be an object"
		}
	}
	return ""
}

func parseToolCallParams(env *envelope) (string, map[string]any, string) {
	params, ok := env.params.(map[string]any)
	if !ok {
		return "", nil, "params must be an object"
	}
	for _, key := range sortedKeys(params) {
		if key != "name" && key != "arguments" && key != "_meta" {
			return "", nil, "unexpected field: " + key
		}
		if key == "_meta" {
			if _, ok := params[key].(map[string]any); !ok {
				return "", nil, "_meta must be an object"
			}
		}
	}
	rawName, present := params["name"]
	if !present {
		return "", nil, "name is required"
	}
	name, ok := rawName.(string)
	if !ok {
		return "", nil, "name must be a string"
	}
	args := map[string]any{}
	if rawArgs, present := params["arguments"]; present {
		argsMap, ok := rawArgs.(map[string]any)
		if !ok {
			return "", nil, "arguments must be an object"
		}
		args = argsMap
	}
	return name, args, ""
}

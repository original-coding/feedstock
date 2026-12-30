package mcp

import (
	"bytes"
	"encoding/json"
)

// marshalJSON encodes a JSON value without HTML escaping and without the trailing
// newline added by json.Encoder.
func marshalJSON(value any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// Package mcp implements the connector-hosted local MCP HTTP surface
// (POST /mcp on the dedicated plain-HTTP loopback port, spec/mcp).
package mcp

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/original-coding/feedstock/src/internal/connector/requestid"
)

const (
	// Path is the only request path served by the local MCP HTTP listener.
	Path = "/mcp"
	// MaxBodyBytes is the JSON-RPC request body limit (1 MiB).
	MaxBodyBytes = 1024 * 1024
	// MaxPATBytes is the maximum connector PAT length in bytes.
	MaxPATBytes = 4096
	// MaxBearerBytes is the maximum Authorization bearer token length.
	MaxBearerBytes = 4096
	// MaxToolMessageChars is the maximum tool error message length in code points.
	MaxToolMessageChars = 512
	// DefaultCenterTimeout bounds one complete center API request (send to body end).
	DefaultCenterTimeout = 15 * time.Second
	// WWWAuthenticate is returned on every 401 response.
	WWWAuthenticate = `Bearer realm="feedstock-mcp"`
)

//go:embed contract/tools.json
var toolsJSON []byte

//go:embed contract/server.json
var serverJSON []byte

// toolDefinition is the subset of a spec/mcp/tools.json tool entry used at runtime.
type toolDefinition struct {
	Name         string  `json:"name"`
	InputSchema  *Schema `json:"inputSchema"`
	OutputSchema *Schema `json:"outputSchema"`
}

type toolsContract struct {
	Tools  []toolDefinition `json:"tools"`
	byName map[string]*toolDefinition
}

type serverContract struct {
	ProtocolVersions       []string `json:"protocol_versions"`
	DefaultProtocolVersion string   `json:"default_protocol_version"`
	InitializeResult       struct {
		ProtocolVersion string          `json:"protocolVersion"`
		Capabilities    json.RawMessage `json:"capabilities"`
		ServerInfo      struct {
			Name    string `json:"name"`
			Title   string `json:"title"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Instructions string `json:"instructions"`
	} `json:"initialize_result"`
	ToolOrder []string `json:"tool_order"`
}

var (
	embeddedTools  toolsContract
	embeddedServer serverContract
)

func init() {
	if err := decodeJSONWithNumbers(toolsJSON, &embeddedTools); err != nil {
		panic("mcp: invalid embedded tools contract: " + err.Error())
	}
	if err := decodeJSONWithNumbers(serverJSON, &embeddedServer); err != nil {
		panic("mcp: invalid embedded server contract: " + err.Error())
	}
	embeddedTools.byName = make(map[string]*toolDefinition, len(embeddedTools.Tools))
	for i := range embeddedTools.Tools {
		tool := &embeddedTools.Tools[i]
		tool.InputSchema.prepare()
		tool.OutputSchema.prepare()
		embeddedTools.byName[tool.Name] = tool
	}
}

var (
	codePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

const zeroUUID = "00000000-0000-0000-0000-000000000000"

// Endpoint error details (mirror of spec/mcp/errors.json and spec/mcp/README.md).
const (
	detailNonLoopback          = "MCP only accepts direct loopback connections."
	detailHostNotAllowed       = "The Host header is not allowed for the local MCP endpoint."
	detailOriginPresent        = "Requests with an Origin header are not accepted."
	detailLoginRequired        = "A connector personal access token is required in Authorization: Bearer <PAT>."
	detailTokenInvalid         = "The connector personal access token is invalid."
	detailPATNotConfigured     = "The connector PAT is not configured. Complete connector setup or write the connector PAT file."
	detailMethodNotAllowed     = "The HTTP method is not allowed for this endpoint."
	detailNotAcceptable        = "The Accept header does not allow an application/json response."
	detailUnsupportedMediaType = "The request media type or content encoding is not supported."
	detailRequestTooLarge      = "The request body exceeds the maximum allowed size."
	detailPathNotFound         = "The requested resource was not found."
	detailInternalError        = "An internal error occurred."
)

// problemTitles supplies human-readable titles for the MCP-only transport
// problem codes that the shared apperr table does not know about.
var problemTitles = map[string]string{
	"mcp.method_not_allowed":     "Method not allowed",
	"mcp.not_acceptable":         "Not acceptable",
	"mcp.request_too_large":      "Request too large",
	"mcp.unsupported_media_type": "Unsupported media type",
}

// safeMessages are the fixed fallback messages for local tool error codes.
var safeMessages = map[string]string{
	"mcp.invalid_arguments":       "The tool arguments are invalid.",
	"mcp.center_unreachable":      "The center service could not be reached.",
	"mcp.center_invalid_response": "The center returned an invalid response.",
	"mcp.internal_error":          "An internal error occurred while executing the tool.",
	"mcp.work_root_unavailable":   "The ingest work root is unavailable for this instance.",
	"mcp.method_not_allowed":      "The HTTP method is not allowed for this endpoint.",
	"mcp.not_acceptable":          "The Accept header does not allow an application/json response.",
	"mcp.request_too_large":       "The request body exceeds the maximum allowed size.",
	"mcp.unsupported_media_type":  "The request media type or content encoding is not supported.",
}

func safeMessageForCode(code string) string {
	if message, ok := safeMessages[code]; ok {
		return message
	}
	return "The request failed."
}

func validRequestID(value string) bool {
	return requestid.Pattern.MatchString(value)
}

func validCode(code string) bool {
	return codePattern.MatchString(code)
}

func isSupportedProtocolVersion(value string) bool {
	for _, version := range embeddedServer.ProtocolVersions {
		if version == value {
			return true
		}
	}
	return false
}

// jsTrim mimics JavaScript String.prototype.trim (including the BOM code point).
func jsTrim(value string) string {
	return strings.TrimFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\uFEFF'
	})
}

// sanitizeMessage renders a safe, bounded tool error message: control characters
// become spaces, surrounding whitespace is trimmed and the text is truncated to
// MaxToolMessageChars code points, falling back to a fixed safe message.
func sanitizeMessage(raw, fallback string) string {
	if fallback == "" {
		fallback = "The request failed."
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if unicode.Is(unicode.Cc, r) {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	runes := []rune(jsTrim(b.String()))
	if len(runes) > MaxToolMessageChars {
		runes = runes[:MaxToolMessageChars]
	}
	cleaned := jsTrim(string(runes))
	if cleaned == "" {
		return fallback
	}
	return cleaned
}

// decodeJSONWithNumbers decodes a single JSON value using json.Number so integer
// validation can distinguish 1, 1.0 and 1e2 without float precision loss.
func decodeJSONWithNumbers(data []byte, out any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decoder.Decode(out)
}

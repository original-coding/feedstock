package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/internal/connector/config"
	"github.com/original-coding/feedstock/src/internal/connector/problem"
	"github.com/original-coding/feedstock/src/internal/connector/requestid"
)

// Handler serves the connector-hosted local MCP endpoint (POST /mcp). The caller
// listens on 127.0.0.1:<mcp_listen_port> and passes this handler to an HTTP server;
// the handler still enforces loopback peer, Host allowlist, Origin rejection and
// connector PAT authentication on every request.
type Handler struct {
	mcpPort    int
	patFile    string
	logger     *slog.Logger
	center     CenterClient
	version    string
	workRoot   string
	workRootOK bool
}

type handlerOptions struct {
	patFile       string
	center        CenterClient
	version       string
	centerTimeout time.Duration
	workRoot      *string
}

// Option customizes a Handler (mainly for embedding and tests).
type Option func(*handlerOptions)

// WithPATFile overrides the default <dataDir>/secrets/pat.txt location.
func WithPATFile(path string) Option {
	return func(options *handlerOptions) { options.patFile = path }
}

// WithCenter overrides the default HTTPS center client.
func WithCenter(center CenterClient) Option {
	return func(options *handlerOptions) { options.center = center }
}

// WithVersion overrides serverInfo.version (defaults to the connector version
// declared in the embedded spec/mcp/server.json mirror).
func WithVersion(version string) Option {
	return func(options *handlerOptions) { options.version = version }
}

// WithCenterTimeout overrides the default 15 second total center request deadline.
func WithCenterTimeout(timeout time.Duration) Option {
	return func(options *handlerOptions) { options.centerTimeout = timeout }
}

// WithWorkRoot injects the resolved host ingest work root, bypassing the
// FEEDSTOCK_CONNECTOR_WORK_ROOT / dataDir resolution. It is intended for
// embedding and tests; the value is still validated as an absolute path.
func WithWorkRoot(root string) Option {
	return func(options *handlerOptions) { options.workRoot = &root }
}

// NewHandler builds the local MCP HTTP handler. dataDir is the connector data
// directory (the directory containing connector.json); the PAT is read from
// <dataDir>/secrets/pat.txt on every request.
func NewHandler(cfg *config.Config, dataDir string, logger *slog.Logger, opts ...Option) (*Handler, error) {
	if cfg == nil {
		return nil, errors.New("mcp: config is required")
	}
	options := &handlerOptions{}
	for _, opt := range opts {
		if opt != nil {
			opt(options)
		}
	}
	if logger == nil {
		logger = slog.Default()
	}
	port := cfg.MCPListenPort
	if port == 0 {
		derived, ok := config.DeriveMCPListenPort(cfg.ListenPort)
		if !ok {
			return nil, errors.New("mcp: mcp_listen_port is required")
		}
		port = derived
	}
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("mcp: invalid mcp_listen_port %d", port)
	}
	if cfg.ListenPort != 0 && port == cfg.ListenPort {
		return nil, errors.New("mcp: mcp_listen_port must not equal listen_port")
	}
	patFile := options.patFile
	if patFile == "" {
		if dataDir == "" {
			return nil, errors.New("mcp: data directory is required")
		}
		patFile = filepath.Join(dataDir, "secrets", "pat.txt")
	}
	center := options.center
	if center == nil {
		client, err := NewHTTPCenterClient(cfg.CenterURL, cfg.CACertFile, options.centerTimeout)
		if err != nil {
			return nil, err
		}
		center = client
	}
	version := options.version
	if version == "" {
		version = embeddedServer.InitializeResult.ServerInfo.Version
	}
	workRoot, workRootOK := resolveWorkRoot(dataDir, options.workRoot)
	return &Handler{
		mcpPort:    port,
		patFile:    patFile,
		logger:     logger,
		center:     center,
		version:    version,
		workRoot:   workRoot,
		workRootOK: workRootOK,
	}, nil
}

type statusWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(data []byte) (int, error) {
	if !w.wroteHeader {
		w.wroteHeader = true
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(data)
}

func durationMillis(duration time.Duration) float64 {
	return math.Round(float64(duration)/float64(time.Millisecond)*1000) / 1000
}

// ServeHTTP applies the fixed request order: path -> loopback peer -> Host ->
// method -> Origin -> media types -> declared size -> Authorization -> PAT file ->
// compare -> body/envelope -> protocol version -> dispatch.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	sw := &statusWriter{ResponseWriter: w}
	rid := transportRequestID(r)
	sw.Header().Set("X-Request-Id", rid)
	sw.Header().Set("Cache-Control", "no-store")
	problemCode := ""
	defer func() {
		if recovered := recover(); recovered != nil {
			if !sw.wroteHeader {
				h.writeProblem(sw, rid, http.StatusInternalServerError, "internal.error", detailInternalError, nil)
				problemCode = "internal.error"
			}
			// Never log panic values: they may carry request data.
			h.logger.Error("mcp request failed", "request_id", rid, "method", r.Method, "path", r.URL.Path, "error_name", "panic")
		}
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		attrs := []any{
			"request_id", rid,
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"duration_ms", durationMillis(time.Since(started)),
		}
		if problemCode != "" {
			attrs = append(attrs, "code", problemCode)
		}
		level := slog.LevelInfo
		if status >= 500 {
			level = slog.LevelError
		} else if status >= 400 {
			level = slog.LevelWarn
		}
		h.logger.Log(context.Background(), level, "request completed", attrs...)
	}()

	// 1. Only the exact /mcp path is served on the local MCP HTTP listener.
	if r.URL.Path != Path {
		h.fail(sw, rid, &problemCode, http.StatusNotFound, "resource.not_found", detailPathNotFound, nil)
		return
	}
	// 2. Local-only: the direct TCP peer must be loopback; proxy headers are never trusted.
	if !isLoopbackRemote(r.RemoteAddr) {
		h.fail(sw, rid, &problemCode, http.StatusForbidden, "access.denied", detailNonLoopback, nil)
		return
	}
	// 3. Host allowlist: exactly one Host header naming the current MCP port on a loopback alias.
	host, hostOK := requestHost(r)
	if !hostOK || !h.allowedHost(host) {
		h.fail(sw, rid, &problemCode, http.StatusForbidden, "access.denied", detailHostNotAllowed, nil)
		return
	}
	// 4. Only POST is served (no GET stream, no DELETE session, no OPTIONS preflight).
	if r.Method != http.MethodPost {
		h.fail(sw, rid, &problemCode, http.StatusMethodNotAllowed, "mcp.method_not_allowed", detailMethodNotAllowed, map[string]string{"Allow": "POST"})
		return
	}
	// 5. Any Origin header is rejected; no CORS support.
	if headerPresent(r.Header, "Origin") {
		h.fail(sw, rid, &problemCode, http.StatusForbidden, "access.denied", detailOriginPresent, nil)
		return
	}
	// 6. Media type, Accept and Content-Encoding checks.
	if !validRequestContentType(firstHeader(r.Header, "Content-Type")) {
		h.fail(sw, rid, &problemCode, http.StatusUnsupportedMediaType, "mcp.unsupported_media_type", detailUnsupportedMediaType, nil)
		return
	}
	if !acceptsJSON(headerValues(r.Header, "Accept")) {
		h.fail(sw, rid, &problemCode, http.StatusNotAcceptable, "mcp.not_acceptable", detailNotAcceptable, nil)
		return
	}
	if !acceptableContentEncoding(headerValues(r.Header, "Content-Encoding")) {
		h.fail(sw, rid, &problemCode, http.StatusUnsupportedMediaType, "mcp.unsupported_media_type", detailUnsupportedMediaType, nil)
		return
	}
	// 7. Declared body size limit checked before auth; chunked overflow is checked while reading.
	if contentLengthTooLarge(r) {
		h.fail(sw, rid, &problemCode, http.StatusRequestEntityTooLarge, "mcp.request_too_large", detailRequestTooLarge, nil)
		return
	}
	// 8. Authorization header presence/format, then the connector PAT file, then constant-time compare.
	token, authCode := parseBearerAuthorization(firstHeader(r.Header, "Authorization"))
	if authCode != "" {
		detail := detailLoginRequired
		if authCode == "auth.token_invalid" {
			detail = detailTokenInvalid
		}
		h.fail(sw, rid, &problemCode, http.StatusUnauthorized, authCode, detail, map[string]string{"WWW-Authenticate": WWWAuthenticate})
		return
	}
	pat, patOK := readConnectorPATFile(h.patFile)
	if !patOK {
		h.fail(sw, rid, &problemCode, http.StatusServiceUnavailable, "service.unavailable", detailPATNotConfigured, nil)
		return
	}
	if !secureEqual(token, pat) {
		h.fail(sw, rid, &problemCode, http.StatusUnauthorized, "auth.token_invalid", detailTokenInvalid, map[string]string{"WWW-Authenticate": WWWAuthenticate})
		return
	}

	// 9. Read the request body (<= 1 MiB) and parse the JSON-RPC envelope.
	rawBody, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			h.fail(sw, rid, &problemCode, http.StatusRequestEntityTooLarge, "mcp.request_too_large", detailRequestTooLarge, nil)
			return
		}
		h.sendRPCError(sw, rid, http.StatusBadRequest, nil, &rpcError{Code: rpcParseError, Message: "Parse error"})
		return
	}
	env, rpcErr, errID := parseEnvelope(rawBody)
	if rpcErr != nil {
		h.sendRPCError(sw, rid, http.StatusBadRequest, errID, rpcErr)
		return
	}

	// 10. MCP-Protocol-Version: required on non-initialize requests, optional but validated on initialize.
	versionValues := headerValues(r.Header, "MCP-Protocol-Version")
	versionPresent := len(versionValues) > 0
	requestedVersion := ""
	if versionPresent {
		requestedVersion = strings.TrimSpace(versionValues[0])
	}
	versionOK := false
	if env.method == "initialize" {
		versionOK = !versionPresent || isSupportedProtocolVersion(requestedVersion)
	} else {
		versionOK = versionPresent && isSupportedProtocolVersion(requestedVersion)
	}
	if !versionOK {
		var requested any
		if versionPresent {
			requested = requestedVersion
		}
		var echoID any
		if env.hasID {
			echoID = env.id
		}
		h.sendRPCError(sw, rid, http.StatusBadRequest, echoID, &rpcError{
			Code:    rpcInvalidParams,
			Message: "Unsupported or missing MCP-Protocol-Version",
			Data:    map[string]any{"supported": embeddedServer.ProtocolVersions, "requested": requested},
		})
		return
	}

	// 11. Notifications are accepted and produce no response body.
	if !env.hasID {
		sw.WriteHeader(http.StatusAccepted)
		return
	}

	switch env.method {
	case "initialize":
		requested, message := validateInitializeParams(env)
		if message != "" {
			h.sendRPCError(sw, rid, http.StatusOK, env.id, &rpcError{Code: rpcInvalidParams, Message: message})
			return
		}
		h.sendRPC(sw, rid, http.StatusOK, env.id, h.initializeResult(requested), nil)
	case "ping":
		h.sendRPC(sw, rid, http.StatusOK, env.id, map[string]any{}, nil)
	case "tools/list":
		if message := validateToolsListParams(env); message != "" {
			h.sendRPCError(sw, rid, http.StatusOK, env.id, &rpcError{Code: rpcInvalidParams, Message: message})
			return
		}
		h.sendRPC(sw, rid, http.StatusOK, env.id, json.RawMessage(toolsJSON), nil)
	case "tools/call":
		h.handleToolsCall(sw, r, rid, env, env.id, token)
	default:
		h.sendRPCError(sw, rid, http.StatusOK, env.id, &rpcError{Code: rpcMethodNotFound, Message: "Method not found"})
	}
}

func (h *Handler) initializeResult(requested string) map[string]any {
	version := requested
	if !isSupportedProtocolVersion(version) {
		version = embeddedServer.DefaultProtocolVersion
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    embeddedServer.InitializeResult.Capabilities,
		"serverInfo": map[string]any{
			"name":    embeddedServer.InitializeResult.ServerInfo.Name,
			"title":   embeddedServer.InitializeResult.ServerInfo.Title,
			"version": h.version,
		},
		"instructions": embeddedServer.InitializeResult.Instructions,
	}
}

func (h *Handler) handleToolsCall(sw *statusWriter, r *http.Request, rid string, env *envelope, rpcID any, pat string) {
	name, args, message := parseToolCallParams(env)
	if message != "" {
		h.sendRPCError(sw, rid, http.StatusOK, rpcID, &rpcError{Code: rpcInvalidParams, Message: message})
		return
	}
	if _, known := embeddedTools.byName[name]; !known {
		h.sendRPCError(sw, rid, http.StatusOK, rpcID, &rpcError{Code: rpcInvalidParams, Message: "Unknown tool: " + name})
		return
	}
	if r.Context().Err() != nil {
		return
	}

	started := time.Now()
	var outcome toolOutcome
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				h.logger.Error("mcp tool failed", "request_id", rid, "tool", name, "error_name", "panic")
				outcome = internalOutcome(rid)
			}
		}()
		outcome = executeTool(r.Context(), h.center, pat, name, args, rid, h.workRoot, h.workRootOK)
	}()
	duration := time.Since(started)

	// The client disconnected while the tool was running: the center request was
	// cancelled and no JSON-RPC response is written. Only safe metadata is logged.
	if r.Context().Err() != nil {
		h.logger.Info("mcp tool call", "request_id", rid, "tool", name, "duration_ms", durationMillis(duration))
		return
	}

	if outcome.err != nil {
		h.writeToolErrorOutcome(sw, rid, rpcID, name, outcome, duration)
		return
	}

	// Local read-only tools (guide, work root) do not use the center envelope:
	// guide is raw Markdown text; the work root is a minimal object without
	// schema_version/request_id.
	if outcome.local {
		h.writeLocalToolOutcome(sw, rid, rpcID, name, outcome, duration)
		return
	}

	structuredJSON, err := marshalJSON(outcome.structured)
	if err != nil {
		h.writeToolErrorOutcome(sw, rid, rpcID, name, internalOutcome(outcome.requestID), duration)
		return
	}
	h.logger.Info("mcp tool call", "request_id", outcome.requestID, "tool", name, "duration_ms", durationMillis(duration))
	result := map[string]any{
		"content":           []any{map[string]any{"type": "text", "text": string(structuredJSON)}},
		"structuredContent": json.RawMessage(structuredJSON),
		"isError":           false,
	}
	h.sendRPC(sw, rid, http.StatusOK, rpcID, result, nil)
}

// writeToolErrorOutcome renders a safe tool error ({code,message,request_id},
// isError:true) and logs only safe metadata.
func (h *Handler) writeToolErrorOutcome(sw *statusWriter, rid string, rpcID any, name string, outcome toolOutcome, duration time.Duration) {
	code, safeMessage, effective := normalizeToolError(outcome.err, outcome.requestID)
	h.logger.Info("mcp tool call", "request_id", effective, "tool", name, "code", code, "duration_ms", durationMillis(duration))
	errorText, err := marshalJSON(map[string]any{"code": code, "message": safeMessage, "request_id": effective})
	if err != nil {
		h.sendRPCError(sw, rid, http.StatusOK, rpcID, &rpcError{Code: rpcInternalError, Message: "Internal error"})
		return
	}
	result := map[string]any{
		"content": []any{map[string]any{"type": "text", "text": string(errorText)}},
		"isError": true,
	}
	h.sendRPC(sw, rid, http.StatusOK, rpcID, result, nil)
}

// writeLocalToolOutcome renders a successful local read-only tool result: raw
// text content for guide, or content + structuredContent for the work root.
// Neither carries schema_version/request_id, and no content is logged.
func (h *Handler) writeLocalToolOutcome(sw *statusWriter, rid string, rpcID any, name string, outcome toolOutcome, duration time.Duration) {
	text := outcome.text
	var structuredJSON []byte
	if text == "" {
		if outcome.structured == nil {
			h.writeToolErrorOutcome(sw, rid, rpcID, name, internalOutcome(outcome.requestID), duration)
			return
		}
		data, err := marshalJSON(outcome.structured)
		if err != nil {
			h.writeToolErrorOutcome(sw, rid, rpcID, name, internalOutcome(outcome.requestID), duration)
			return
		}
		structuredJSON = data
		text = string(data)
	}
	h.logger.Info("mcp tool call", "request_id", outcome.requestID, "tool", name, "duration_ms", durationMillis(duration))
	result := map[string]any{
		"content": []any{map[string]any{"type": "text", "text": text}},
		"isError": false,
	}
	if structuredJSON != nil {
		result["structuredContent"] = json.RawMessage(structuredJSON)
	}
	h.sendRPC(sw, rid, http.StatusOK, rpcID, result, nil)
}

func normalizeToolError(err *toolError, fallbackRID string) (string, string, string) {
	code := ""
	message := ""
	rid := ""
	if err != nil {
		code = err.Code
		message = err.Message
		rid = err.RequestID
	}
	if !validCode(code) {
		code = "mcp.internal_error"
		message = ""
	}
	if !validRequestID(rid) {
		rid = fallbackRID
	}
	if !validRequestID(rid) {
		rid = requestid.Generate()
	}
	return code, sanitizeMessage(message, safeMessageForCode(code)), rid
}

func (h *Handler) fail(sw *statusWriter, rid string, problemCode *string, status int, code, detail string, extra map[string]string) {
	if problemCode != nil {
		*problemCode = code
	}
	h.writeProblem(sw, rid, status, code, detail, extra)
}

// writeProblem writes an RFC 9457 problem+json response. Standard connector
// codes go through the shared problem package; the four MCP-only transport codes
// are written with their contract titles because apperr has no title for them.
func (h *Handler) writeProblem(sw *statusWriter, rid string, status int, code, detail string, extra map[string]string) {
	if title, ok := problemTitles[code]; ok {
		for name, value := range extra {
			sw.Header().Set(name, value)
		}
		sw.Header().Set("Content-Type", "application/problem+json")
		sw.Header().Set("X-Request-Id", rid)
		sw.Header().Set("Cache-Control", "no-store")
		sw.WriteHeader(status)
		body, err := marshalJSON(apperr.Problem{
			Type:      apperr.TypeURI(code),
			Title:     title,
			Status:    status,
			Detail:    detail,
			Instance:  rid,
			Code:      code,
			RequestID: rid,
		})
		if err == nil {
			_, _ = sw.Write(body)
		}
		return
	}
	problem.Write(sw, &apperr.Error{Code: code, Status: status, Detail: detail}, rid, extra)
}

func (h *Handler) sendRPC(sw *statusWriter, rid string, status int, id any, result any, rpcErr *rpcError) {
	body := map[string]any{"jsonrpc": "2.0", "id": id}
	if rpcErr != nil {
		body["error"] = rpcErr
	} else {
		body["result"] = result
	}
	data, err := marshalJSON(body)
	if err != nil {
		h.writeProblem(sw, rid, http.StatusInternalServerError, "internal.error", detailInternalError, nil)
		return
	}
	sw.Header().Set("Content-Type", "application/json")
	sw.WriteHeader(status)
	_, _ = sw.Write(data)
}

func (h *Handler) sendRPCError(sw *statusWriter, rid string, status int, id any, rpcErr *rpcError) {
	h.sendRPC(sw, rid, status, id, nil, rpcErr)
}

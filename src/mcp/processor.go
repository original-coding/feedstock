package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"sync/atomic"
	"time"
)

// toolError 是工具错误结果 content[0].text 中的 JSON 对象（schemas/tool-error.json）。
type toolError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

// authUser 是 HTTP 传输层 /auth/me 验证得到的当前用户身份。
type authUser struct {
	UserID string
}

// callContext 是单次 JSON-RPC 请求/工具调用的上下文。
type callContext struct {
	Transport string
	PAT       string
	User      *authUser // HTTP 传输层已校验的当前用户；stdio 为 nil
	RequestID string
}

// handleResult 是处理器对一条已解析 JSON-RPC 消息的处理结果。
type handleResult struct {
	Response     []byte // nil 表示通知（无响应）
	Notification bool
	InitializeOK bool
}

type toolDefinition struct {
	Name         string
	InputSchema  *jsonSchema
	OutputSchema *jsonSchema
}

type toolsDocument struct {
	Tools []struct {
		Name         string          `json:"name"`
		Title        string          `json:"title"`
		Description  string          `json:"description"`
		InputSchema  *jsonSchema     `json:"inputSchema"`
		OutputSchema *jsonSchema     `json:"outputSchema"`
		Annotations  json.RawMessage `json:"annotations"`
	} `json:"tools"`
}

// Processor 承载与传输无关的 MCP 方法分发、工具参数校验与执行。
type Processor struct {
	cfg        *Config
	meta       *serverMetadata
	toolsJSON  json.RawMessage
	tools      map[string]*toolDefinition
	order      []string
	logger     *Logger
	center     *centerClient
	downloader *downloadService
	idGen      func() string
	idCounter  uint64
}

// newProcessor 加载嵌入契约并构建处理器。二进制运行时不依赖仓库文件。
func newProcessor(cfg *Config, logger *Logger) (*Processor, error) {
	meta, err := loadServerMetadata()
	if err != nil {
		return nil, err
	}
	raw, err := assetsFS.ReadFile("assets/tools.json")
	if err != nil {
		return nil, fmt.Errorf("read embedded tools.json: %w", err)
	}
	// tools/list 的 result 必须与 spec/mcp/tools.json 深度相等，同时 stdio 每条响应
	// 必须单行；压缩空白以保留键顺序并消除内嵌换行。
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return nil, fmt.Errorf("compact embedded tools.json: %w", err)
	}
	raw = compact.Bytes()
	var doc toolsDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse embedded tools.json: %w", err)
	}
	if len(doc.Tools) != len(meta.ToolOrder) {
		return nil, fmt.Errorf("embedded tools.json does not match server.json tool_order")
	}
	p := &Processor{
		cfg:       cfg,
		meta:      meta,
		toolsJSON: raw,
		tools:     make(map[string]*toolDefinition, len(doc.Tools)),
		order:     append([]string(nil), meta.ToolOrder...),
		logger:    logger,
	}
	for i, t := range doc.Tools {
		if t.Name != meta.ToolOrder[i] {
			return nil, fmt.Errorf("embedded tool order mismatch at %d", i)
		}
		if t.InputSchema == nil || t.OutputSchema == nil {
			return nil, fmt.Errorf("embedded tool %q lacks schema", t.Name)
		}
		if err := t.InputSchema.compile(); err != nil {
			return nil, fmt.Errorf("compile inputSchema for %q: %w", t.Name, err)
		}
		if err := t.OutputSchema.compile(); err != nil {
			return nil, fmt.Errorf("compile outputSchema for %q: %w", t.Name, err)
		}
		p.tools[t.Name] = &toolDefinition{
			Name:         t.Name,
			InputSchema:  t.InputSchema,
			OutputSchema: t.OutputSchema,
		}
	}
	if cfg != nil {
		client, err := newCenterClient(cfg)
		if err != nil {
			return nil, err
		}
		p.center = client
		p.downloader = newDownloadService(cfg, client, logger)
	}
	return p, nil
}

// newRequestID 生成小写 UUID v4；HTTP 传输 ID、stdio 工具调用 ID 均使用该格式。
func (p *Processor) newRequestID() string {
	return randomUUIDv4(&p.idCounter)
}

var fallbackIDCounter atomic.Uint64

func randomUUIDv4(counter *uint64) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand 不可用时退化为时间+计数器哈希，仍保持 UUID v4 形状。
		seed := fmt.Sprintf("%d-%d-%d", time.Now().UnixNano(), fallbackIDCounter.Add(1), hashCounter(counter))
		sum := sha256.Sum256([]byte(seed))
		copy(b[:], sum[:16])
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	var out [36]byte
	hex.Encode(out[0:8], b[0:4])
	out[8] = '-'
	hex.Encode(out[9:13], b[4:6])
	out[13] = '-'
	hex.Encode(out[14:18], b[6:8])
	out[18] = '-'
	hex.Encode(out[19:23], b[8:10])
	out[23] = '-'
	hex.Encode(out[24:36], b[10:16])
	return string(out[:])
}

func hashCounter(counter *uint64) uint64 {
	if counter != nil {
		return atomic.AddUint64(counter, 1)
	}
	return fallbackIDCounter.Add(1)
}

func (p *Processor) supportedVersions() []string {
	out := make([]string, len(p.meta.ProtocolVersions))
	copy(out, p.meta.ProtocolVersions)
	return out
}

func (p *Processor) isSupportedVersion(v string) bool {
	for _, s := range p.meta.ProtocolVersions {
		if s == v {
			return true
		}
	}
	return false
}

// HandleEnvelope 处理已通过信封校验的消息。通知返回 Notification=true 且无响应。
func (p *Processor) HandleEnvelope(ctx context.Context, env *rpcEnvelope, call *callContext) (res handleResult) {
	if env == nil {
		return handleResult{Response: marshalError(nil, errInvalidRequest(""))}
	}
	if !env.HasID {
		return handleResult{Notification: true}
	}
	if call == nil {
		call = &callContext{}
	}
	if call.RequestID == "" {
		call.RequestID = p.newRequestID()
	}
	if call.Transport == "" {
		call.Transport = "stdio"
	}
	defer func() {
		if rec := recover(); rec != nil {
			p.logger.error("rpc_internal_error", "transport", call.Transport, "request_id", call.RequestID)
			res = handleResult{Response: marshalError(env.ID, &rpcError{Code: rpcInternalError, Message: "Internal error"})}
		}
	}()

	switch env.Method {
	case "initialize":
		version, errMsg := validateInitializeParams(env)
		if errMsg != "" {
			return handleResult{Response: marshalError(env.ID, errInvalidParams(errMsg))}
		}
		result := p.initializeResultFor(version)
		raw, err := json.Marshal(result)
		if err != nil {
			p.logger.error("initialize_marshal_failed", "request_id", call.RequestID)
			return handleResult{Response: marshalError(env.ID, &rpcError{Code: rpcInternalError, Message: "Internal error"})}
		}
		return handleResult{Response: marshalResult(env.ID, raw), InitializeOK: true}
	case "ping":
		return handleResult{Response: marshalResult(env.ID, json.RawMessage(`{}`))}
	case "tools/list":
		if msg := validateToolsListParams(env); msg != "" {
			return handleResult{Response: marshalError(env.ID, errInvalidParams(msg))}
		}
		return handleResult{Response: marshalResult(env.ID, p.toolsJSON)}
	case "tools/call":
		return handleResult{Response: p.handleToolsCall(ctx, env, call)}
	default:
		return handleResult{Response: marshalError(env.ID, errMethodNotFound())}
	}
}

func (p *Processor) initializeResultFor(requested string) initializeResult {
	out := p.meta.InitializeResult
	if p.isSupportedVersion(requested) {
		out.ProtocolVersion = requested
	} else {
		out.ProtocolVersion = p.meta.DefaultProtocolVersion
	}
	return out
}

// validateInitializeParams 校验 initialize params；返回协商请求的 protocolVersion 或错误说明。
func validateInitializeParams(env *rpcEnvelope) (protocolVersion string, errMsg string) {
	if !isJSONObject(env.Params) {
		return "", "params must be an object"
	}
	m, err := decodeJSONObject(env.Params)
	if err != nil {
		return "", "params must be an object"
	}
	pvRaw, ok := m["protocolVersion"]
	if !ok {
		return "", "protocolVersion is required"
	}
	pv, ok := pvRaw.(string)
	if !ok {
		return "", "protocolVersion must be a string"
	}
	capRaw, ok := m["capabilities"]
	if !ok {
		return "", "capabilities is required"
	}
	if _, ok := capRaw.(map[string]any); !ok {
		return "", "capabilities must be an object"
	}
	ciRaw, ok := m["clientInfo"]
	if !ok {
		return "", "clientInfo is required"
	}
	ci, ok := ciRaw.(map[string]any)
	if !ok {
		return "", "clientInfo must be an object"
	}
	nameRaw, ok := ci["name"]
	if !ok {
		return "", "clientInfo.name is required"
	}
	if _, ok := nameRaw.(string); !ok {
		return "", "clientInfo.name must be a string"
	}
	verRaw, ok := ci["version"]
	if !ok {
		return "", "clientInfo.version is required"
	}
	if _, ok := verRaw.(string); !ok {
		return "", "clientInfo.version must be a string"
	}
	if titleRaw, ok := ci["title"]; ok {
		if _, ok := titleRaw.(string); !ok {
			return "", "clientInfo.title must be a string"
		}
	}
	return pv, ""
}

// validateToolsListParams 校验 tools/list params：可省略、空对象或仅含 _meta 对象。
func validateToolsListParams(env *rpcEnvelope) string {
	if env.Params == nil && !env.hasParams {
		return ""
	}
	if !isJSONObject(env.Params) {
		return "params must be an object"
	}
	m, err := decodeJSONObject(env.Params)
	if err != nil {
		return "params must be an object"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if k != "_meta" {
			return "unexpected field: " + k
		}
		if _, ok := m[k].(map[string]any); !ok {
			return "_meta must be an object"
		}
	}
	return ""
}

type toolCallParams struct {
	Name         string
	Arguments    json.RawMessage
	HasArguments bool
}

// parseToolCallParams 校验 tools/call params 结构；未知工具在调用方检查。
func parseToolCallParams(env *rpcEnvelope) (*toolCallParams, string) {
	if !isJSONObject(env.Params) {
		return nil, "params must be an object"
	}
	m, err := decodeJSONObject(env.Params)
	if err != nil {
		return nil, "params must be an object"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch k {
		case "name", "arguments", "_meta":
			if k == "_meta" {
				if _, ok := m[k].(map[string]any); !ok {
					return nil, "_meta must be an object"
				}
			}
		default:
			return nil, "unexpected field: " + k
		}
	}
	nameRaw, ok := m["name"]
	if !ok {
		return nil, "name is required"
	}
	name, ok := nameRaw.(string)
	if !ok {
		return nil, "name must be a string"
	}
	params := &toolCallParams{Name: name}
	if argsRaw, ok := env.rawField("arguments"); ok {
		if !isJSONObject(argsRaw) {
			return nil, "arguments must be an object"
		}
		params.Arguments = argsRaw
		params.HasArguments = true
	}
	return params, ""
}

// rawField 从 params 原始 JSON 中取字段原始字节（保留数字/对象原始形态）。
func (e *rpcEnvelope) rawField(name string) (json.RawMessage, bool) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(e.Params, &m); err != nil {
		return nil, false
	}
	raw, ok := m[name]
	if !ok {
		return nil, false
	}
	return bytes.TrimSpace(raw), true
}

// handleToolsCall 处理 tools/call：参数结构错误为 JSON-RPC -32602；工具参数/schema 与
// 执行失败均为 isError=true 的工具结果。
func (p *Processor) handleToolsCall(ctx context.Context, env *rpcEnvelope, call *callContext) []byte {
	start := time.Now()
	params, msg := parseToolCallParams(env)
	if msg != "" {
		return marshalError(env.ID, errInvalidParams(msg))
	}
	def, ok := p.tools[params.Name]
	if !ok {
		return marshalError(env.ID, errInvalidParams("Unknown tool: "+params.Name))
	}
	argsRaw := params.Arguments
	if !params.HasArguments {
		argsRaw = json.RawMessage(`{}`)
	}
	issues := validateRaw(def.InputSchema, argsRaw)
	if len(issues) > 0 {
		terr := p.normalizeToolError(&toolError{Code: CodeInvalidArguments, Message: formatValidationIssues(issues)}, call)
		p.logToolCall(call, def.Name, terr.Code, start)
		return marshalResult(env.ID, toolErrorResult(terr))
	}
	args, err := decodeJSONObject(argsRaw)
	if err != nil {
		terr := p.normalizeToolError(&toolError{Code: CodeInvalidArguments, Message: "invalid arguments: arguments: must be an object"}, call)
		p.logToolCall(call, def.Name, terr.Code, start)
		return marshalResult(env.ID, toolErrorResult(terr))
	}

	model, terr := p.executeTool(ctx, def.Name, args, call)
	if terr != nil {
		terr = p.normalizeToolError(terr, call)
		p.logToolCall(call, def.Name, terr.Code, start)
		return marshalResult(env.ID, toolErrorResult(terr))
	}
	structured, err := json.Marshal(model)
	if err != nil {
		terr = p.normalizeToolError(&toolError{Code: CodeInternalError}, call)
		p.logToolCall(call, def.Name, terr.Code, start)
		return marshalResult(env.ID, toolErrorResult(terr))
	}
	// 输出必须符合 outputSchema；不符合属于实现内部错误，不向客户端暴露细节。
	if outIssues := validateRaw(def.OutputSchema, structured); len(outIssues) > 0 {
		p.logger.error("tool_output_invalid", "transport", call.Transport, "tool", def.Name, "request_id", call.RequestID)
		terr = p.normalizeToolError(&toolError{Code: CodeInternalError}, call)
		p.logToolCall(call, def.Name, terr.Code, start)
		return marshalResult(env.ID, toolErrorResult(terr))
	}
	p.logToolCall(call, def.Name, "", start)
	return marshalResult(env.ID, successToolResult(structured))
}

func (p *Processor) logToolCall(call *callContext, tool, code string, start time.Time) {
	if code != "" {
		p.logger.info("tool_call", "transport", call.Transport, "tool", tool, "request_id", call.RequestID, "code", code, "duration_ms", time.Since(start).Milliseconds())
		return
	}
	p.logger.info("tool_call", "transport", call.Transport, "tool", tool, "request_id", call.RequestID, "duration_ms", time.Since(start).Milliseconds())
}

// normalizeToolError 规范工具错误：安全 code、清洗/截断 message、合法 request_id。
func (p *Processor) normalizeToolError(terr *toolError, call *callContext) *toolError {
	out := &toolError{}
	if terr != nil {
		out.Code = terr.Code
		out.Message = terr.Message
		out.RequestID = terr.RequestID
	}
	if !codePattern.MatchString(out.Code) {
		out.Code = CodeInternalError
		out.Message = ""
	}
	if !validRequestID(out.RequestID) {
		out.RequestID = call.RequestID
	}
	if !validRequestID(out.RequestID) {
		out.RequestID = p.newRequestID()
		call.RequestID = out.RequestID
	}
	fallback := defaultToolMessageForCode(out.Code)
	out.Message = sanitizeMessage(out.Message, fallback)
	return out
}

type toolContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolResultPayload struct {
	Content           []toolContentBlock `json:"content"`
	StructuredContent json.RawMessage    `json:"structuredContent,omitempty"`
	IsError           bool               `json:"isError"`
}

// successToolResult 构造成功工具结果：content[0].text 是 structuredContent 的紧凑 JSON。
func successToolResult(structured json.RawMessage) json.RawMessage {
	payload := toolResultPayload{
		Content:           []toolContentBlock{{Type: "text", Text: string(structured)}},
		StructuredContent: structured,
		IsError:           false,
	}
	raw, _ := json.Marshal(payload)
	return raw
}

// toolErrorResult 构造工具错误结果：无 structuredContent，content[0].text 为错误 JSON。
func toolErrorResult(terr *toolError) json.RawMessage {
	text, _ := json.Marshal(terr)
	payload := toolResultPayload{
		Content: []toolContentBlock{{Type: "text", Text: string(text)}},
		IsError: true,
	}
	raw, _ := json.Marshal(payload)
	return raw
}

// executeTool 分派四个工具；未预期 panic 在 runToolSafe 中转换为 mcp.internal_error。
func (p *Processor) executeTool(ctx context.Context, name string, args map[string]any, call *callContext) (model map[string]any, terr *toolError) {
	defer func() {
		if rec := recover(); rec != nil {
			p.logger.error("tool_panic", "transport", call.Transport, "tool", name, "request_id", call.RequestID)
			model = nil
			terr = &toolError{Code: CodeInternalError}
		}
	}()
	switch name {
	case "feedstock_search_projects":
		return p.toolSearchProjects(ctx, args, call)
	case "feedstock_get_project":
		return p.toolGetProject(ctx, args, call)
	case "feedstock_request_access":
		return p.toolRequestAccess(ctx, args, call)
	case "feedstock_download_file":
		return p.toolDownloadFile(ctx, args, call)
	default:
		return nil, &toolError{Code: CodeInternalError}
	}
}

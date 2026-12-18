package mcp

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const wwwAuthenticateHeader = `Bearer realm="feedstock-mcp"`

// httpTransport 是 Streamable HTTP 表面：单端点 POST /mcp、无状态、无会话、无 SSE。
type httpTransport struct {
	proc   *Processor
	cfg    *Config
	logger *Logger
}

func newHTTPHandler(proc *Processor, cfg *Config, logger *Logger) http.Handler {
	return &httpTransport{proc: proc, cfg: cfg, logger: logger}
}

type statusCapture struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (s *statusCapture) WriteHeader(code int) {
	if s.wrote {
		return
	}
	s.status = code
	s.wrote = true
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusCapture) Write(b []byte) (int, error) {
	if !s.wrote {
		s.WriteHeader(http.StatusOK)
	}
	return s.ResponseWriter.Write(b)
}

// ServeHTTP 按契约固定顺序处理：路径/方法 → Origin → Content-Type/Accept/Content-Encoding
// → Content-Length → Authorization → /auth/me → 请求体/JSON 信封 → 协议版本头 → 分发。
func (t *httpTransport) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	transportID := t.proc.newRequestID()
	sw := &statusCapture{ResponseWriter: w}
	defer func() {
		if rec := recover(); rec != nil {
			t.logger.error("http_panic", "transport", "http", "request_id", transportID)
			if !sw.wrote {
				t.writeProblem(sw, http.StatusInternalServerError, "internal.error", "", "", transportID, nil)
			}
		}
		status := sw.status
		if !sw.wrote {
			status = http.StatusOK
		}
		t.logger.info("http_request", "transport", "http", "request_id", transportID, "status", status, "duration_ms", time.Since(start).Milliseconds())
	}()

	// 1. 路径/方法（路径先于方法检查）。
	if r.URL.Path != "/mcp" {
		t.writeProblem(sw, http.StatusNotFound, "resource.not_found", "", "", transportID, nil)
		return
	}
	if r.Method != http.MethodPost {
		t.writeProblem(sw, http.StatusMethodNotAllowed, CodeMethodNotAllowed, "", "", transportID, http.Header{"Allow": {"POST"}})
		return
	}

	// 2. Origin 白名单（空列表拒绝任何带 Origin 的请求；Origin: null 不允许）。
	if origins := r.Header.Values("Origin"); len(origins) > 0 {
		if len(origins) != 1 || !matchOrigin(t.cfg.AllowedOrigins, origins[0]) {
			t.writeProblem(sw, http.StatusForbidden, CodeOriginForbidden, "", "", transportID, nil)
			return
		}
	}

	// 3. Content-Type / Accept / Content-Encoding。
	if !validRequestContentType(r.Header.Get("Content-Type")) {
		t.writeProblem(sw, http.StatusUnsupportedMediaType, CodeUnsupportedMediaType, "", "", transportID, nil)
		return
	}
	if !acceptsJSON(r.Header.Values("Accept")) {
		t.writeProblem(sw, http.StatusNotAcceptable, CodeNotAcceptable, "", "", transportID, nil)
		return
	}
	if !acceptableContentEncoding(r.Header.Values("Content-Encoding")) {
		t.writeProblem(sw, http.StatusUnsupportedMediaType, CodeUnsupportedMediaType, "", "", transportID, nil)
		return
	}

	// 4. Content-Length 超限（在鉴权前）；分块读取超限在读取阶段处理。
	if r.ContentLength > maxMessageBytes {
		t.writeProblem(sw, http.StatusRequestEntityTooLarge, CodeRequestTooLarge, "", "", transportID, nil)
		return
	}

	// 5. Authorization 头存在与格式；随后调用中心 /auth/me（不缓存）。
	pat, authErr := parseBearerAuthorization(r.Header.Get("Authorization"))
	if authErr != "" {
		t.writeProblem(sw, http.StatusUnauthorized, authErr, "", "", transportID, http.Header{"WWW-Authenticate": {wwwAuthenticateHeader}})
		return
	}
	user, problem, failRID := t.authenticate(r.Context(), pat, transportID)
	if problem != nil {
		extra := http.Header{}
		if problem.status == http.StatusUnauthorized {
			extra.Set("WWW-Authenticate", wwwAuthenticateHeader)
		}
		t.writeProblem(sw, problem.status, problem.code, problem.title, problem.detail, failRID, extra)
		return
	}

	// 6. 读取请求体（分块读取超限 → 413）并解析 JSON-RPC 信封。
	raw, rerr := io.ReadAll(io.LimitReader(r.Body, maxMessageBytes+1))
	if rerr != nil {
		t.writeJSONRPCError(sw, http.StatusBadRequest, nil, errParse(), transportID)
		return
	}
	if len(raw) > maxMessageBytes {
		t.writeProblem(sw, http.StatusRequestEntityTooLarge, CodeRequestTooLarge, "", "", transportID, nil)
		return
	}
	env, errID, rpcErr := parseEnvelope(raw)
	if rpcErr != nil {
		t.writeJSONRPCError(sw, http.StatusBadRequest, errID, rpcErr, transportID)
		return
	}

	// 7. MCP-Protocol-Version：非 initialize 必须存在且受支持；initialize 可选但若存在必须受支持。
	verVals := r.Header.Values("MCP-Protocol-Version")
	headerPresent := len(verVals) > 0
	requested := ""
	if headerPresent {
		requested = strings.TrimSpace(verVals[0])
	}
	versionOK := true
	if env.Method == "initialize" {
		versionOK = !headerPresent || t.proc.isSupportedVersion(requested)
	} else {
		versionOK = headerPresent && t.proc.isSupportedVersion(requested)
	}
	if !versionOK {
		var requestedValue any
		if headerPresent {
			requestedValue = requested
		}
		data := map[string]any{
			"supported": t.proc.supportedVersions(),
			"requested": requestedValue,
		}
		t.writeJSONRPCError(sw, http.StatusBadRequest, env.idOrNull(), &rpcError{
			Code:    rpcInvalidParams,
			Message: "Unsupported or missing MCP-Protocol-Version",
			Data:    data,
		}, transportID)
		return
	}

	// 8. 分发。
	call := &callContext{Transport: "http", PAT: pat, User: user, RequestID: transportID}
	res := t.proc.HandleEnvelope(r.Context(), env, call)
	if res.Notification {
		sw.Header().Set("X-Request-Id", transportID)
		sw.Header().Set("Cache-Control", "no-store")
		sw.WriteHeader(http.StatusAccepted)
		return
	}
	sw.Header().Set("Content-Type", "application/json")
	sw.Header().Set("X-Request-Id", transportID)
	sw.Header().Set("Cache-Control", "no-store")
	sw.WriteHeader(http.StatusOK)
	_, _ = sw.Write(res.Response)
}

// authProblem 是传输层鉴权失败的 problem 描述。
type authProblem struct {
	status int
	code   string
	title  string
	detail string
}

// authenticate 调用中心 /auth/me 验证 PAT；返回用户或 problem。
func (t *httpTransport) authenticate(ctx context.Context, pat, transportID string) (*authUser, *authProblem, string) {
	res, err := t.proc.center.do(ctx, pat, transportID, "/api/v1/auth/me", nil, nil)
	if err != nil {
		return nil, &authProblem{status: http.StatusServiceUnavailable, code: "service.unavailable", title: titleForCode("service.unavailable"), detail: defaultDetailForCode("service.unavailable")}, transportID
	}
	effective := transportID
	if res.ReqID != "" {
		effective = res.ReqID
	}
	if res.Status == http.StatusOK {
		userID, ok := parseUserResponse(res.Body)
		if !ok {
			return nil, &authProblem{status: http.StatusServiceUnavailable, code: "service.unavailable", title: titleForCode("service.unavailable"), detail: defaultDetailForCode("service.unavailable")}, effective
		}
		return &authUser{UserID: userID}, nil, effective
	}
	if pi, ok := parseProblem(res); ok {
		rid := preferredRequestID(pi, res, transportID)
		return nil, &authProblem{
			status: res.Status,
			code:   pi.Code,
			title:  sanitizeMessage(pi.Title, titleForCode(pi.Code)),
			detail: safeProblemMessage(pi),
		}, rid
	}
	return nil, &authProblem{status: http.StatusServiceUnavailable, code: "service.unavailable", title: titleForCode("service.unavailable"), detail: defaultDetailForCode("service.unavailable")}, effective
}

// parseBearerAuthorization 按 HTTP Bearer 规则解析 Authorization 头。
// 返回错误码：auth.login_required（缺失/空白）或 auth.token_invalid（格式非法）。
func parseBearerAuthorization(raw string) (string, string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "auth.login_required"
	}
	const scheme = "Bearer"
	if len(s) < len(scheme) || !strings.EqualFold(s[:len(scheme)], scheme) {
		return "", "auth.token_invalid"
	}
	rest := s[len(scheme):]
	if len(rest) == 0 || (rest[0] != ' ' && rest[0] != '\t') {
		return "", "auth.token_invalid"
	}
	rest = strings.TrimLeft(rest, " \t")
	if rest == "" || strings.ContainsAny(rest, " \t\r\n") {
		return "", "auth.token_invalid"
	}
	return rest, ""
}

// validRequestContentType 要求 application/json（可带 charset=utf-8）。
func validRequestContentType(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	mt, params, err := mime.ParseMediaType(raw)
	if err != nil || !strings.EqualFold(mt, "application/json") {
		return false
	}
	for key, value := range params {
		if strings.EqualFold(key, "charset") {
			if !strings.EqualFold(strings.TrimSpace(value), "utf-8") {
				return false
			}
			continue
		}
		// 其他参数按未知参数忽略；不改变 application/json 可接受性。
	}
	return true
}

// acceptsJSON 判断 Accept 头是否使 application/json 可接受（支持 */* 与 application/*，
// 按最具体匹配的 q 值决定；缺失或仅 text/event-stream 为不可接受）。
func acceptsJSON(values []string) bool {
	if len(values) == 0 {
		return false
	}
	type match struct {
		specificity int
		q           float64
		found       bool
	}
	best := match{}
	for _, header := range values {
		for _, part := range strings.Split(header, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			segments := strings.Split(part, ";")
			mediaRange := strings.ToLower(strings.TrimSpace(segments[0]))
			slash := strings.IndexByte(mediaRange, '/')
			if slash <= 0 || slash == len(mediaRange)-1 {
				continue
			}
			typ := mediaRange[:slash]
			sub := mediaRange[slash+1:]
			spec := -1
			switch {
			case typ == "application" && sub == "json":
				spec = 2
			case typ == "application" && sub == "*":
				spec = 1
			case typ == "*" && sub == "*":
				spec = 0
			}
			if spec < 0 {
				continue
			}
			q := 1.0
			valid := true
			for _, param := range segments[1:] {
				param = strings.TrimSpace(param)
				if param == "" {
					continue
				}
				if eq := strings.IndexByte(param, '='); eq > 0 {
					key := strings.ToLower(strings.TrimSpace(param[:eq]))
					if key == "q" {
						v, err := strconv.ParseFloat(strings.TrimSpace(param[eq+1:]), 64)
						if err != nil || v < 0 || v > 1 {
							valid = false
							break
						}
						q = v
					}
				}
			}
			if !valid {
				continue
			}
			if !best.found || spec > best.specificity || (spec == best.specificity && q > best.q) {
				best = match{specificity: spec, q: q, found: true}
			}
		}
	}
	return best.found && best.q > 0
}

func acceptableContentEncoding(values []string) bool {
	if len(values) == 0 {
		return true
	}
	for _, v := range values {
		if !strings.EqualFold(strings.TrimSpace(v), "identity") {
			return false
		}
	}
	return true
}

// writeProblem 写 RFC 9457 problem+json（传输层失败）；始终带 X-Request-Id 与 Cache-Control。
func (t *httpTransport) writeProblem(w http.ResponseWriter, status int, code, title, detail, rid string, extra http.Header) {
	if rid == "" {
		rid = t.proc.newRequestID()
	}
	if title == "" {
		title = titleForCode(code)
	}
	if detail == "" {
		detail = defaultDetailForCode(code)
	}
	type problemBody struct {
		Type      string `json:"type"`
		Title     string `json:"title"`
		Status    int    `json:"status"`
		Detail    string `json:"detail,omitempty"`
		Instance  string `json:"instance"`
		Code      string `json:"code"`
		RequestID string `json:"request_id"`
	}
	body, _ := json.Marshal(problemBody{
		Type:      "urn:feedstock:error:" + code,
		Title:     sanitizeMessage(title, titleForCode(code)),
		Status:    status,
		Detail:    sanitizeMessage(detail, defaultDetailForCode(code)),
		Instance:  rid,
		Code:      code,
		RequestID: rid,
	})
	h := w.Header()
	for k, vs := range extra {
		for _, v := range vs {
			h.Add(k, v)
		}
	}
	h.Set("Content-Type", "application/problem+json")
	h.Set("X-Request-Id", rid)
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// writeJSONRPCError 写 HTTP 400 的 JSON-RPC 错误响应（parse/invalid request/版本头错误）。
func (t *httpTransport) writeJSONRPCError(w http.ResponseWriter, status int, id json.RawMessage, rerr *rpcError, rid string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-Id", rid)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(marshalError(id, rerr))
}

// newHTTPServer 构造入站 HTTP 服务器（固定超时；写超时不设，由工具内部超时约束）。
func newHTTPServer(cfg *Config, handler http.Handler) *http.Server {
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           handler,
		ReadHeaderTimeout: httpReadHeader,
		ReadTimeout:       httpReadBody,
		IdleTimeout:       httpIdle,
		// WriteTimeout 不设：下载是同步长调用，由工具内部 30 分钟总超时约束。
	}
	if cfg.TLSCert != nil {
		srv.TLSConfig = &tls.Config{
			Certificates: []tls.Certificate{*cfg.TLSCert},
			MinVersion:   tls.VersionTLS12,
		}
	}
	return srv
}

// runHTTP 是 http 传输的运行入口：监听失败返回 1；SIGINT/SIGTERM 优雅关闭返回 0。
func runHTTP(ctx context.Context, cfg *Config, proc *Processor, logger *Logger) int {
	handler := newHTTPHandler(proc, cfg, logger)
	srv := newHTTPServer(cfg, handler)
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		logger.error("http_listen_failed", "transport", "http")
		return 1
	}
	return serveHTTP(ctx, cfg, srv, ln, logger)
}

// serverErrorLogWriter 把 net/http 内部错误（如入站 TLS 握手失败/畸形请求）转成
// 不含对端地址、证书细节或原始错误的固定事件日志，避免 stdlib 默认日志泄露内部细节。
type serverErrorLogWriter struct{ logger *Logger }

func (w serverErrorLogWriter) Write(p []byte) (int, error) {
	w.logger.warn("http_server_error", "transport", "http")
	return len(p), nil
}

// serveHTTP 在已监听的 listener 上提供服务（测试可直接注入 listener）。
func serveHTTP(ctx context.Context, cfg *Config, srv *http.Server, ln net.Listener, logger *Logger) int {
	srv.ErrorLog = log.New(serverErrorLogWriter{logger: logger}, "", 0)
	serveErr := make(chan error, 1)
	go func() {
		var err error
		if cfg.TLSCert != nil {
			// 证书已预加载到 srv.TLSConfig；ServeTLS 负责 TLS 与 ALPN。
			err = srv.ServeTLS(ln, "", "")
		} else {
			err = srv.Serve(ln)
		}
		serveErr <- err
	}()
	logger.info("http_started", "transport", "http")
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			_ = srv.Close()
		}
		<-serveErr
		return 0
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.error("http_serve_failed", "transport", "http")
			return 1
		}
		return 0
	}
}

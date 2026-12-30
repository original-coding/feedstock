// Package http 是中心 HTTP 协议适配层：路由、认证/错误/请求体等中间件、JSON 与
// 错误响应辅助，以及 端点（认证、PAT、用户、组、连接器、审计、健康检查、SPA）。
//
// / 在本包的 catalog_routes.go / ingest_routes.go / grants_routes.go /
// tickets_routes.go 中注册各自路由并复用本文件的辅助方法（详见 tests/center/README.md
// 与 src/core/policy/README.md）。
package http

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/original-coding/feedstock/src/core/app"
	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/core/audit"
	"github.com/original-coding/feedstock/src/core/auth"
	"github.com/original-coding/feedstock/src/core/connectors"
	"github.com/original-coding/feedstock/src/core/groups"
	"github.com/original-coding/feedstock/src/core/model"
	"github.com/original-coding/feedstock/src/core/policy"
	"github.com/original-coding/feedstock/src/core/users"
	"github.com/original-coding/feedstock/src/webdist"
)

const (
	// APIPrefix 是 v1 API 前缀。
	APIPrefix = "/api/v1"
	// MaxBodyBytes 是请求体上限（16MB）。
	MaxBodyBytes = 16 << 20

	sessionCookieName = "feedstock_session"
	refreshCookieName = "feedstock_refresh"
	cookiePath        = "/api/v1"
	requestIDHeader   = "X-Request-Id"
)

var requestIDRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

// Server 持有依赖与路由。所有 handler 都是 *Server 的方法，可直接使用
// s.deps、s.auth、s.users、s.groups、s.connectors 以及 helpers.go/本文件中的辅助方法。
type Server struct {
	deps       *app.Deps
	cfg        *app.Config
	logger     *slog.Logger
	mux        *http.ServeMux
	auth       *auth.Service
	users      *users.Service
	groups     *groups.Service
	connectors *connectors.Service

	// embeddedWebFS 仅测试注入用；为 nil 时使用构建期嵌入资源（webdist.FS()）。
	embeddedWebFS fs.FS
}

// New 构造 HTTP 服务：创建核心服务并注册路由。
func New(deps *app.Deps) *Server {
	cfg := deps.Config
	if cfg == nil {
		cfg = app.DefaultConfig()
	}
	logger := deps.LoggerOr()
	clock := deps.Clock
	if clock == nil {
		clock = app.NewClock(cfg.ClockOffset)
		deps.Clock = clock
	}
	s := &Server{
		deps:       deps,
		cfg:        cfg,
		logger:     logger,
		mux:        http.NewServeMux(),
		auth:       auth.NewService(deps.Pool, clock, cfg, logger),
		users:      users.NewService(deps.Pool, clock, cfg.AdminUsername, deps.Audit, logger),
		groups:     groups.NewService(deps.Pool, clock, deps.Audit, logger),
		connectors: connectors.NewService(deps.Pool, clock, cfg, deps.Audit, logger),
	}
	s.registerRoutes()
	return s
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET "+APIPrefix+"/health", s.handleHealth)
	registerAuthRoutes(s.mux, s)
	registerPATRoutes(s.mux, s)
	registerUserRoutes(s.mux, s)
	registerGroupRoutes(s.mux, s)
	registerConnectorRoutes(s.mux, s)
	registerAuditRoutes(s.mux, s)
	registerCatalogRoutes(s.mux, s)
	registerIngestRoutes(s.mux, s)
	registerGrantRoutes(s.mux, s)
	registerTicketRoutes(s.mux, s)
}

// Deps 返回依赖集合（供同包 handler 使用）。
func (s *Server) Deps() *app.Deps { return s.deps }

// Handler 返回带中间件的完整 HTTP handler：
// access log → request ID → 来源网络 → panic recover → 安全响应头 → 请求体上限 → route。
func (s *Server) Handler() http.Handler {
	var h http.Handler = http.HandlerFunc(s.route)
	h = s.middlewareBodyLimit(h)
	h = s.middlewareSecurityHeaders(h)
	h = s.middlewareRecover(h)
	h = s.middlewareNetwork(h)
	h = s.middlewareRequestID(h)
	h = s.middlewareAccessLog(h)
	return h
}

// ---------------- 中间件 ----------------

func (s *Server) middlewareAccessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		status := sw.status
		if !sw.wrote {
			status = http.StatusOK
		}
		// 只记录 path，不记录 query（避免把 q 等用户输入写入日志）。
		s.logger.Info("http request",
			"request_id", requestID(r),
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

func (s *Server) middlewareRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rid := cleanRequestID(r.Header.Get(requestIDHeader))
		if rid == "" {
			rid = newRequestID()
		}
		w.Header().Set(requestIDHeader, rid)
		ctx := audit.WithRequestID(r.Context(), rid)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// middlewareNetwork 把操作请求的 TCP 对端 IP 写入审计 context（audit.WithNetwork）。
// 位于 requestID 之后、路由之前，因此所有 handler 产生的审计（含登录失败/拒绝/
// 事务内审计）都能自动带上来源网络。只解析 r.RemoteAddr，不读取也不信任
// X-Forwarded-For、Forwarded、X-Real-IP 等转发头；解析失败时不注入。
func (s *Server) middlewareNetwork(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if network, ok := remoteNetwork(r.RemoteAddr); ok {
			r = r.WithContext(audit.WithNetwork(r.Context(), network))
		}
		next.ServeHTTP(w, r)
	})
}

// remoteNetwork 从 TCP 连接对端地址（r.RemoteAddr）提取来源 IP：
// 支持 IPv4 "ip:port"、IPv6 "[::1]:port" 以及无端口的裸 IP；IPv4-mapped IPv6
// 归一为 IPv4，IP 字符串用 net.ParseIP 规范化；按最小披露原则不使用也不记录端口。
// 解析失败返回 false（不注入来源网络）。
func remoteNetwork(remoteAddr string) (model.AuditNetwork, bool) {
	if remoteAddr == "" {
		return model.AuditNetwork{}, false
	}
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return model.AuditNetwork{}, false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	return model.AuditNetwork{IP: ip.String()}, true
}

func (s *Server) middlewareRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.logger.Error("panic recovered", "request_id", requestID(r), "method", r.Method, "path", r.URL.Path, "panic", fmt.Sprint(rec))
				if sw, ok := w.(interface{ Written() bool }); ok && sw.Written() {
					return
				}
				s.writeProblem(w, r, apperr.FromCode(apperr.CodeInternalError))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) middlewareSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) middlewareBodyLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}

// statusWriter 记录响应状态，供访问日志与 panic recover 使用。
type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(code int) {
	if w.wrote {
		return
	}
	w.status = code
	w.wrote = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.status = http.StatusOK
		w.wrote = true
	}
	return w.ResponseWriter.Write(b)
}

// Written 表示是否已写出响应头/响应体。
func (w *statusWriter) Written() bool { return w.wrote }

// ---------------- 路由分发 ----------------

func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	// 将实际 ResponseWriter 放入 context，供 requireUser 等“失败即写 problem”的辅助方法使用。
	r = r.WithContext(withResponseWriter(r.Context(), w))
	path := r.URL.Path

	if path == "/api" || strings.HasPrefix(path, "/api/") {
		if path == "/api" {
			s.writeProblem(w, r, apperr.FromCode(apperr.CodeResourceNotFound))
			return
		}
		rest := strings.TrimPrefix(path, "/api/")
		if rest == "" {
			s.writeProblem(w, r, apperr.FromCode(apperr.CodeResourceNotFound))
			return
		}
		seg := rest
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			seg = rest[:i]
		}
		if seg != "v1" {
			s.writeProblem(w, r, apperr.FromCode(apperr.CodeVersionUnsupported))
			return
		}
		s.serveAPI(w, r)
		return
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		s.writeProblem(w, r, apperr.FromCode(apperr.CodeResourceNotFound))
		return
	}
	s.serveSPA(w, r)
}

// captureWriter 捕获 ServeMux 的输出，用于把 mux 默认的 404/405 纯文本响应改写为
// problem+json 错误模型。
type captureWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
	wrote  bool
}

func newCaptureWriter() *captureWriter {
	return &captureWriter{header: http.Header{}, status: http.StatusOK}
}

func (cw *captureWriter) Header() http.Header { return cw.header }

func (cw *captureWriter) WriteHeader(code int) {
	if cw.wrote {
		return
	}
	cw.status = code
	cw.wrote = true
}

func (cw *captureWriter) Write(b []byte) (int, error) {
	if !cw.wrote {
		cw.wrote = true
		cw.status = http.StatusOK
	}
	return cw.body.Write(b)
}

// serveAPI 把 /api/v1/* 交给 ServeMux，并将未匹配/方法不允许统一为 problem+json。
func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request) {
	cw := newCaptureWriter()
	s.mux.ServeHTTP(cw, r)
	ct := cw.header.Get("Content-Type")
	// ServeMux 对未知路径（404）与方法不匹配（405）写纯文本；统一映射为 404 resource.not_found。
	if cw.status == http.StatusMethodNotAllowed ||
		((cw.status == http.StatusNotFound || cw.status == http.StatusMovedPermanently) && strings.HasPrefix(ct, "text/plain")) {
		s.writeProblem(w, r, apperr.FromCode(apperr.CodeResourceNotFound))
		return
	}
	for k, vv := range cw.header {
		for _, v := range vv {
			w.Header().Add(k, v)
		}
	}
	status := cw.status
	if !cw.wrote {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if cw.body.Len() > 0 {
		_, _ = w.Write(cw.body.Bytes())
	}
}

// serveSPA 服务非 /api/ 的 GET/HEAD：真实文件优先，否则 index.html fallback。
// 资源来源按优先级选择：WEB_DIST_DIR 指向的磁盘目录（本地开发/测试覆盖）→ 构建期
// 嵌入的 Web 资源（embedweb，生产镜像默认）→ 404 problem。
func (s *Server) serveSPA(w http.ResponseWriter, r *http.Request) {
	// 清理路径并映射到资源相对路径；拒绝目录穿越与非法路径。
	clean := path.Clean("/" + r.URL.Path)
	rel := strings.TrimPrefix(clean, "/")
	if rel == "" || rel == "." {
		rel = "index.html"
	}
	if !fs.ValidPath(rel) {
		s.writeProblem(w, r, apperr.FromCode(apperr.CodeResourceNotFound))
		return
	}
	if root := s.cfg.WebDistDir; root != "" {
		if absRoot, err := filepath.Abs(root); err == nil {
			if st, err := os.Stat(absRoot); err == nil && st.IsDir() {
				s.serveSPADisk(w, r, absRoot, rel)
				return
			}
		}
	}
	if assets := s.webAssets(); assets != nil {
		s.serveSPAEmbedded(w, r, assets, rel)
		return
	}
	s.writeProblem(w, r, apperr.FromCode(apperr.CodeResourceNotFound))
}

// webAssets 返回当前可用的嵌入资源树；测试可注入，默认取构建期嵌入。
func (s *Server) webAssets() fs.FS {
	if s.embeddedWebFS != nil {
		return s.embeddedWebFS
	}
	return webdist.FS()
}

// WebAssetsSource 返回启动日志用的 Web 静态资源来源描述：disk:<abs>、embedded 或 none。
func WebAssetsSource(cfg *app.Config) string {
	if cfg != nil && cfg.WebDistDir != "" {
		if absRoot, err := filepath.Abs(cfg.WebDistDir); err == nil {
			if st, err := os.Stat(absRoot); err == nil && st.IsDir() {
				return "disk:" + absRoot
			}
		}
	}
	if webdist.FS() != nil {
		return "embedded"
	}
	return "none"
}

// serveSPADisk 从 WEB_DIST_DIR 磁盘目录提供静态资源（真实文件优先，否则 index.html）。
func (s *Server) serveSPADisk(w http.ResponseWriter, r *http.Request, absRoot, rel string) {
	target := filepath.Join(absRoot, filepath.FromSlash(rel))
	if !withinRoot(absRoot, target) {
		s.writeProblem(w, r, apperr.FromCode(apperr.CodeResourceNotFound))
		return
	}
	if st, err := os.Stat(target); err == nil && st.Mode().IsRegular() {
		s.serveStaticFile(w, r, target, st)
		return
	}
	// SPA history fallback：非文件请求回退 index.html。
	index := filepath.Join(absRoot, "index.html")
	if st, err := os.Stat(index); err == nil && st.Mode().IsRegular() {
		s.serveStaticFile(w, r, index, st)
		return
	}
	s.writeProblem(w, r, apperr.FromCode(apperr.CodeResourceNotFound))
}

// serveSPAEmbedded 从嵌入资源树提供静态资源（真实文件优先，否则 index.html）。
func (s *Server) serveSPAEmbedded(w http.ResponseWriter, r *http.Request, assets fs.FS, rel string) {
	if st, err := fs.Stat(assets, rel); err == nil && st.Mode().IsRegular() {
		s.serveStaticFSFile(w, r, assets, rel, st)
		return
	}
	const index = "index.html"
	if st, err := fs.Stat(assets, index); err == nil && st.Mode().IsRegular() {
		s.serveStaticFSFile(w, r, assets, index, st)
		return
	}
	s.writeProblem(w, r, apperr.FromCode(apperr.CodeResourceNotFound))
}

func withinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..")
}

func setStaticHeaders(w http.ResponseWriter, name string) {
	ct := mime.TypeByExtension(path.Ext(name))
	if ct == "" {
		ct = "application/octet-stream"
	}
	if strings.HasSuffix(strings.ToLower(name), ".html") {
		ct = "text/html; charset=utf-8"
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Header().Set("Content-Type", ct)
}

func (s *Server) serveStaticFile(w http.ResponseWriter, r *http.Request, file string, st os.FileInfo) {
	f, err := os.Open(file)
	if err != nil {
		s.writeProblem(w, r, apperr.FromCode(apperr.CodeResourceNotFound))
		return
	}
	defer f.Close()
	setStaticHeaders(w, file)
	http.ServeContent(w, r, filepath.Base(file), st.ModTime(), f)
}

// serveStaticFSFile 从 fs.FS 提供只读静态文件，保持与磁盘模式一致的 MIME/缓存/HEAD 行为。
func (s *Server) serveStaticFSFile(w http.ResponseWriter, r *http.Request, assets fs.FS, name string, st fs.FileInfo) {
	data, err := fs.ReadFile(assets, name)
	if err != nil {
		s.writeProblem(w, r, apperr.FromCode(apperr.CodeResourceNotFound))
		return
	}
	setStaticHeaders(w, name)
	http.ServeContent(w, r, path.Base(name), st.ModTime(), bytes.NewReader(data))
}

// handleHealth 是 GET /api/v1/health：无认证，Ping DB；失败返回 503 service.unavailable。
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.deps.Pool.Ping(ctx); err != nil {
		s.logger.Error("health check failed", "request_id", requestID(r), "error", err.Error())
		s.writeProblem(w, r, apperr.FromCode(apperr.CodeServiceUnavailable))
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ---------------- 响应辅助 ----------------

// writeJSON 写出 JSON 响应（application/json；Cache-Control: no-store）。
func (s *Server) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		s.logger.Error("write JSON response failed", "error", err.Error())
	}
}

// writeNoContent 写出 204 空响应。
func (s *Server) writeNoContent(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}

// writeProblem 将业务错误写为 application/problem+json（RFC 9457；type=urn:feedstock:error:<code>，
// instance=request_id）。
func (s *Server) writeProblem(w http.ResponseWriter, r *http.Request, aerr *apperr.Error) {
	if aerr == nil {
		aerr = apperr.FromCode(apperr.CodeInternalError)
	}
	rid := requestID(r)
	p := aerr.Problem(rid)
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(p.Status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(p)
}

// writeError 把任意错误映射为 problem 响应：
//   - *apperr.Error → 对应业务错误；
//   - app.ErrEmbeddingUnavailable → 503 service.unavailable；
//   - 其他 → 记录日志并返回 500 internal.error（不泄露内部细节）。
//
// 所有 handler 统一用 s.writeError(w, r, err) 输出错误。
func (s *Server) writeError(w http.ResponseWriter, r *http.Request, err error) {
	if err == nil {
		return
	}
	if aerr, ok := apperr.As(err); ok {
		s.writeProblem(w, r, aerr)
		return
	}
	if errors.Is(err, app.ErrEmbeddingUnavailable) {
		s.writeProblem(w, r, apperr.FromCode(apperr.CodeServiceUnavailable))
		return
	}
	s.logger.Error("unhandled handler error", "request_id", requestID(r), "method", r.Method, "path", r.URL.Path, "error", err.Error())
	s.writeProblem(w, r, apperr.FromCode(apperr.CodeInternalError))
}

// ---------------- 请求解析辅助 ----------------

// decodeJSON 严格解码 JSON 请求体：未知字段、类型错误、畸形 JSON、尾随数据、空 body
// 均映射为 422 validation.failed（errors 带字段定位）。`/connector/ingest` 可复用
// 底层错误并改写为 ingest.invalid_snapshot。
func (s *Server) decodeJSON(r *http.Request, dst any) *apperr.Error {
	if r.Body == nil {
		return apperr.Validation(apperr.FieldError{Field: "body", Message: "request body is required"})
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	if err != nil {
		return decodeError(err)
	}
	// 拒绝尾随数据（如 `{...}{...}` 或 `{...} garbage`）。
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return apperr.Validation(apperr.FieldError{Field: "body", Message: "unexpected trailing data"})
	}
	return nil
}

func decodeError(err error) *apperr.Error {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return apperr.Validation(apperr.FieldError{Field: "body", Message: "request body is too large"})
	}
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		return apperr.Validation(apperr.FieldError{Field: "body", Message: "malformed JSON"})
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		field := jsonFieldPath(typeErr.Field)
		return apperr.Validation(apperr.FieldError{Field: field, Message: "has an invalid type"})
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return apperr.Validation(apperr.FieldError{Field: "body", Message: "request body is required"})
	}
	msg := err.Error()
	if strings.HasPrefix(msg, "json: unknown field ") {
		f := strings.Trim(strings.TrimPrefix(msg, "json: unknown field "), `"`)
		if f == "" {
			f = "body"
		}
		return apperr.Validation(apperr.FieldError{Field: f, Message: "unknown field", Code: "unknown_field"})
	}
	return apperr.Validation(apperr.FieldError{Field: "body", Message: "malformed JSON"})
}

// jsonFieldPath 规范化 encoding/json 的字段路径（如 "files.path" / "files.0.path"）。
func jsonFieldPath(f string) string {
	if f == "" {
		return "body"
	}
	return f
}

// queryString 读取可选/必填查询参数；maxLen > 0 时限制字符（byte）长度。
func queryString(r *http.Request, name string, required bool, maxLen int) (string, bool, *apperr.Error) {
	vals, ok := r.URL.Query()[name]
	if !ok || len(vals) == 0 {
		if required {
			return "", false, apperr.Validation(apperr.FieldError{Field: name, Message: "is required"})
		}
		return "", false, nil
	}
	v := vals[0]
	if required && v == "" {
		return "", false, apperr.Validation(apperr.FieldError{Field: name, Message: "is required"})
	}
	if maxLen > 0 && len(v) > maxLen {
		return "", false, apperr.Validation(apperr.FieldError{Field: name, Message: fmt.Sprintf("must be at most %d characters", maxLen)})
	}
	return v, true, nil
}

// queryEnum 读取枚举查询参数并校验允许值。
func queryEnum(r *http.Request, name string, required bool, allowed ...string) (string, bool, *apperr.Error) {
	v, present, aerr := queryString(r, name, required, 0)
	if aerr != nil || !present {
		return v, present, aerr
	}
	for _, a := range allowed {
		if v == a {
			return v, true, nil
		}
	}
	return "", false, apperr.Validation(apperr.FieldError{Field: name, Message: "must be one of " + strings.Join(allowed, ", ")})
}

// queryUUID 读取并解析 UUID 查询参数。
func queryUUID(r *http.Request, name string, required bool) (uuid.UUID, bool, *apperr.Error) {
	v, present, aerr := queryString(r, name, required, 0)
	if aerr != nil || !present {
		return uuid.Nil, present, aerr
	}
	id, err := uuid.Parse(v)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, false, apperr.Validation(apperr.FieldError{Field: name, Message: "must be a valid UUID"})
	}
	return id, true, nil
}

// queryTime 读取 RFC3339 时间查询参数（UTC）。
func queryTime(r *http.Request, name string, required bool) (time.Time, bool, *apperr.Error) {
	v, present, aerr := queryString(r, name, required, 0)
	if aerr != nil || !present {
		return time.Time{}, present, aerr
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return time.Time{}, false, apperr.Validation(apperr.FieldError{Field: name, Message: "must be an RFC3339 date-time"})
	}
	return t.UTC(), true, nil
}

// queryInt 读取整数查询参数并校验范围（min/max；max<=0 表示不设上限）。
func queryInt(r *http.Request, name string, required bool, min, max int) (int, bool, *apperr.Error) {
	v, present, aerr := queryString(r, name, required, 0)
	if aerr != nil || !present {
		return 0, present, aerr
	}
	var n int
	if _, err := fmt.Sscanf(v, "%d", &n); err != nil || fmt.Sprintf("%d", n) != v {
		return 0, false, apperr.Validation(apperr.FieldError{Field: name, Message: "must be an integer"})
	}
	if n < min || (max > 0 && n > max) {
		if max > 0 {
			return 0, false, apperr.Validation(apperr.FieldError{Field: name, Message: fmt.Sprintf("must be between %d and %d", min, max)})
		}
		return 0, false, apperr.Validation(apperr.FieldError{Field: name, Message: fmt.Sprintf("must be at least %d", min)})
	}
	return n, true, nil
}

// queryFloat 读取浮点查询参数并校验范围（min/max 闭区间；拒绝 NaN/Inf）。
func queryFloat(r *http.Request, name string, required bool, min, max float64) (float64, bool, *apperr.Error) {
	v, present, aerr := queryString(r, name, required, 0)
	if aerr != nil || !present {
		return 0, present, aerr
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false, apperr.Validation(apperr.FieldError{Field: name, Message: "must be a finite number"})
	}
	if f < min || f > max {
		return 0, false, apperr.Validation(apperr.FieldError{Field: name, Message: fmt.Sprintf("must be between %g and %g", min, max)})
	}
	return f, true, nil
}

// parsePage 解析 page/page_size（默认 page=1、page_size=defaultSize；page_size 上限 200）。
func parsePage(r *http.Request, defaultSize int) (int, int, *apperr.Error) {
	page, present, aerr := queryInt(r, "page", false, 1, 0)
	if aerr != nil {
		return 0, 0, aerr
	}
	if !present {
		page = 1
	}
	pageSize, present, aerr := queryInt(r, "page_size", false, 1, 200)
	if aerr != nil {
		return 0, 0, aerr
	}
	if !present {
		pageSize = defaultSize
	}
	if pageSize < 1 || pageSize > 200 {
		return 0, 0, apperr.Validation(apperr.FieldError{Field: "page_size", Message: "must be between 1 and 200"})
	}
	return page, pageSize, nil
}

// ---------------- 认证辅助 ----------------

// requestID 返回当前请求的请求 ID（中间件写入 context；直接调用 handler 时回退到 header/生成）。
func requestID(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	if id := audit.RequestID(r.Context()); id != "" {
		return id
	}
	if id := cleanRequestID(r.Header.Get(requestIDHeader)); id != "" {
		return id
	}
	return newRequestID()
}

func cleanRequestID(raw string) string {
	if requestIDRe.MatchString(raw) {
		return raw
	}
	return ""
}

func newRequestID() string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "req_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	}
	return "req_" + hex.EncodeToString(buf)
}

type responseWriterKey struct{}

func withResponseWriter(ctx context.Context, w http.ResponseWriter) context.Context {
	return context.WithValue(ctx, responseWriterKey{}, w)
}

func responseWriterFrom(ctx context.Context) http.ResponseWriter {
	if w, ok := ctx.Value(responseWriterKey{}).(http.ResponseWriter); ok {
		return w
	}
	return nil
}

// authenticate 解析请求身份：Authorization: Bearer 优先于 session cookie。
//   - 有 Authorization 头：只按 Bearer（JWT/PAT）认证，失败不回退到 cookie；
//   - 无 Authorization 头：按 feedstock_session cookie 认证；
//   - 都没有：401 auth.login_required。
//
// 返回 viaSession 仅在通过 cookie 认证时非 nil。
func (s *Server) authenticate(r *http.Request) (*model.User, *model.LoginSession, *apperr.Error) {
	authz := r.Header.Get("Authorization")
	if authz != "" {
		parts := strings.Fields(authz)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
			return nil, nil, apperr.FromCode(apperr.CodeAuthTokenInvalid)
		}
		user, aerr := s.auth.AuthenticateBearer(r.Context(), parts[1])
		if aerr != nil {
			return nil, nil, aerr
		}
		return user, nil, nil
	}
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return nil, nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	sess, user, aerr := s.auth.AuthenticateSession(r.Context(), c.Value)
	if aerr != nil {
		return nil, nil, aerr
	}
	return user, sess, nil
}

// requireUser 认证当前用户（Bearer 优先，其次 session），并强制 password_change_required：
// 需改密时 403 auth.password_change_required（/auth/me、/auth/password、/auth/logout 使用
// requireUserAllowPasswordChange 或自行认证）。
//
// 失败时已写出 problem 并返回 nil；调用方只需 `user := s.requireUser(r); if user == nil { return }`。
func (s *Server) requireUser(r *http.Request) *model.User {
	return s.requireUserOpts(r, false)
}

// requireUserAllowPasswordChange 与 requireUser 相同，但允许 password_change_required=true
// 的用户通过（仅用于 /auth/me、/auth/password 等改密前置端点）。
func (s *Server) requireUserAllowPasswordChange(r *http.Request) *model.User {
	return s.requireUserOpts(r, true)
}

func (s *Server) requireUserOpts(r *http.Request, allowPasswordChange bool) *model.User {
	w := responseWriterFrom(r.Context())
	user, _, aerr := s.authenticate(r)
	if aerr != nil {
		if w != nil {
			s.writeProblem(w, r, aerr)
		}
		return nil
	}
	if user.PasswordChangeRequired && !allowPasswordChange {
		if w != nil {
			s.writeProblem(w, r, apperr.FromCode(apperr.CodeAuthPasswordChangeRequired))
		}
		return nil
	}
	return user
}

// requireAdmin 要求已认证且 is_admin=true：非管理员 → 403 auth.forbidden；
// 未认证/停用/需改密按 requireUser 的错误处理。失败已写 problem 并返回 nil。
func (s *Server) requireAdmin(r *http.Request) *model.User {
	user := s.requireUser(r)
	if user == nil {
		return nil
	}
	if !user.IsAdmin {
		if w := responseWriterFrom(r.Context()); w != nil {
			s.writeProblem(w, r, apperr.FromCode(apperr.CodeAuthForbidden))
		}
		return nil
	}
	return user
}

// optionalUser 用于不强制登录的端点：
//   - 无任何凭据 → 返回 nil（不写响应）；
//   - 凭据无效/停用 → 写 problem 并返回 nil（调用方可通过 responseWriter 状态判断）；
//   - 有效 → 返回用户（不检查 password_change_required）。
//
// 当前 端点未使用；/ 如需可选认证应优先显式区分“无凭据”和“凭据无效”。
func (s *Server) optionalUser(r *http.Request) *model.User {
	hasBearer := r.Header.Get("Authorization") != ""
	_, cookieErr := r.Cookie(sessionCookieName)
	if !hasBearer && cookieErr != nil {
		return nil
	}
	user, _, aerr := s.authenticate(r)
	if aerr != nil {
		if w := responseWriterFrom(r.Context()); w != nil {
			s.writeProblem(w, r, aerr)
		}
		return nil
	}
	return user
}

// requireConnector 校验 X-Feedstock-Connector-Token 连接器凭据；失败写 401
// connector.credential_invalid 并返回 nil。仅用于连接器协议端点。
func (s *Server) requireConnector(r *http.Request) *model.Connector {
	raw := r.Header.Get("X-Feedstock-Connector-Token")
	conn, aerr := s.connectors.AuthenticateCredential(r.Context(), raw)
	if aerr != nil {
		if w := responseWriterFrom(r.Context()); w != nil {
			s.writeProblem(w, r, aerr)
		}
		return nil
	}
	return conn
}

// loadGrants 加载用户当前有效/待审批授权（policy.LoadUserGrants 的便捷封装），
// 供 / handler 调用。now 使用 s.deps.Clock.Now()。
func (s *Server) loadGrants(ctx context.Context, user *model.User) (*policy.UserGrants, *apperr.Error) {
	if user == nil {
		return nil, apperr.FromCode(apperr.CodeAuthLoginRequired)
	}
	ug, err := policy.LoadUserGrants(ctx, s.deps.Pool, user.UserID, s.deps.Clock.Now())
	if err != nil {
		s.logger.Error("load user grants failed", "request_id", audit.RequestID(ctx), "error", err.Error())
		return nil, apperr.FromCode(apperr.CodeInternalError)
	}
	return ug, nil
}

// checkOrigin 校验 cookie 认证的写接口（login/logout/password/oauth token）：
// 若带 Origin 头必须属于中心允许的 Web origins（主域名及证书 SAN 中的中心地址），
// 否则 403 auth.forbidden（docs/current.md）。
func (s *Server) checkOrigin(r *http.Request) *apperr.Error {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return nil
	}
	if !s.cfg.IsAllowedWebOrigin(origin) {
		return apperr.FromCode(apperr.CodeAuthForbidden)
	}
	return nil
}

// ---------------- Cookie 辅助 ----------------

func (s *Server) setSessionCookie(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     cookiePath,
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteStrictMode,
		Expires:  expires.UTC(),
		MaxAge:   int(time.Until(expires).Seconds()),
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     cookiePath,
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteStrictMode,
		Expires:  time.Unix(0, 0).UTC(),
		MaxAge:   -1,
	})
}

func (s *Server) setRefreshCookie(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    token,
		Path:     cookiePath,
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteStrictMode,
		Expires:  expires.UTC(),
		MaxAge:   int(time.Until(expires).Seconds()),
	})
}

func (s *Server) clearRefreshCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    "",
		Path:     cookiePath,
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteStrictMode,
		Expires:  time.Unix(0, 0).UTC(),
		MaxAge:   -1,
	})
}

// ---------------- 审计辅助 ----------------

// writeAudit 尽力写入审计事件（自动补 request_id；失败重试并记录错误日志）。
// 认证类失败/拒绝审计也使用它，确保“记录错误但不吞掉响应”。
func (s *Server) writeAudit(r *http.Request, ev audit.Event) {
	if ev.RequestID == "" {
		ev.RequestID = requestID(r)
	}
	if s.deps.Audit != nil {
		s.deps.Audit.WriteBestEffort(r.Context(), ev)
	}
}

func actorUser(u *model.User) audit.Actor {
	if u == nil {
		return audit.Actor{Type: model.ActorTypeSystem, ID: "auth"}
	}
	return audit.Actor{Type: model.ActorTypeUser, ID: u.UserID.String()}
}

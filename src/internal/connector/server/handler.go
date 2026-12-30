// Package server implements the connector HTTPS surface (ingest and ticket fetch).
package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/original-coding/feedstock/src/core/apperr"
	"github.com/original-coding/feedstock/src/internal/connector/config"
	"github.com/original-coding/feedstock/src/internal/connector/fetch"
	"github.com/original-coding/feedstock/src/internal/connector/ingest"
	"github.com/original-coding/feedstock/src/internal/connector/problem"
	"github.com/original-coding/feedstock/src/internal/connector/requestid"
)

const maxIngestBodyBytes = 32 * 1024 * 1024

var bearerPattern = regexp.MustCompile(`^Bearer\s+(\S+)$`)

// Handler serves POST /v1/projects/ingest and POST/OPTIONS /v1/files/content.
type Handler struct {
	config *config.Config
	ingest *ingest.Service
	fetch  *fetch.Service
	logger *slog.Logger
}

// NewHandler builds the HTTPS request handler.
func NewHandler(cfg *config.Config, ingestService *ingest.Service, fetchService *fetch.Service, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{config: cfg, ingest: ingestService, fetch: fetchService, logger: logger}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(data)
}

// ServeHTTP handles connector requests and applies request IDs, CORS and logging.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	requestID := requestid.Resolve(r.Header.Get("X-Request-Id"))
	w.Header().Set("X-Request-Id", requestID)
	writer := &statusWriter{ResponseWriter: w}
	defer func() {
		status := writer.status
		if status == 0 {
			status = http.StatusOK
		}
		h.logger.Info("request completed", "request_id", requestID, "method", r.Method, "path", r.URL.Path, "status", status, "duration_ms", time.Since(started).Milliseconds())
	}()

	if r.URL.Path == "/v1/files/content" && r.Method == http.MethodOptions {
		h.preflight(writer, r, requestID)
		return
	}
	if r.URL.Path == "/v1/projects/ingest" {
		if r.Method != http.MethodPost {
			h.writeError(writer, r, requestID, apperr.FromCode(apperr.CodeResourceNotFound), nil)
			return
		}
		h.ingestRequest(writer, r, requestID)
		return
	}
	if r.URL.Path == "/v1/files/content" {
		if r.Method != http.MethodPost {
			h.writeError(writer, r, requestID, apperr.FromCode(apperr.CodeResourceNotFound), nil)
			return
		}
		h.fetchRequest(writer, r, requestID)
		return
	}
	h.writeError(writer, r, requestID, apperr.FromCode(apperr.CodeResourceNotFound), nil)
}

func (h *Handler) ingestRequest(w http.ResponseWriter, r *http.Request, requestID string) {
	if !isLoopback(r.RemoteAddr) {
		h.writeError(w, r, requestID, &apperr.Error{Code: apperr.CodeAccessDenied, Status: 403, Detail: "Ingest is only accepted from a direct loopback connection."}, nil)
		return
	}
	provided := r.Header.Get("X-Feedstock-Connector-Token")
	if !secureEqual(provided, h.config.Credential) {
		h.writeError(w, r, requestID, apperr.FromCode(apperr.CodeConnectorCredentialInvalid), nil)
		return
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if auth == "" {
		h.writeError(w, r, requestID, &apperr.Error{Code: apperr.CodeAuthLoginRequired, Status: 401, Detail: "A user personal access token is required in Authorization: Bearer <PAT>."}, nil)
		return
	}
	match := bearerPattern.FindStringSubmatch(auth)
	if len(match) != 2 || len(match[1]) > 4096 {
		h.writeError(w, r, requestID, &apperr.Error{Code: apperr.CodeAuthTokenInvalid, Status: 401, Detail: "Authorization must use the Bearer scheme with a personal access token."}, nil)
		return
	}
	pat := match[1]
	body, err := readBody(w, r, maxIngestBodyBytes)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			h.writeError(w, r, requestID, &apperr.Error{Code: apperr.CodeIngestInvalidSnapshot, Status: 422, Detail: "Request body is too large.", Fields: []apperr.FieldError{{Field: "body", Message: "request body is too large"}}}, nil)
			return
		}
		h.writeError(w, r, requestID, apperr.FromCode(apperr.CodeInternalError), nil)
		return
	}
	result, ingestErr := h.ingest.Ingest(r.Context(), body, pat, requestID)
	if ingestErr != nil {
		h.writeError(w, r, requestID, ingestErr, retryAfter(ingestErr))
		return
	}
	writeJSON(w, http.StatusOK, result, requestID)
}

func (h *Handler) fetchRequest(w http.ResponseWriter, r *http.Request, requestID string) {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if auth == "" {
		h.writeError(w, r, requestID, &apperr.Error{Code: apperr.CodeTicketInvalid, Status: 401, Detail: "A one-time fetch ticket is required in Authorization: Bearer <ticket>."}, nil)
		return
	}
	match := bearerPattern.FindStringSubmatch(auth)
	if len(match) != 2 || len(match[1]) > 4096 {
		h.writeError(w, r, requestID, &apperr.Error{Code: apperr.CodeTicketInvalid, Status: 401, Detail: "Authorization must use the Bearer scheme with a one-time fetch ticket."}, nil)
		return
	}
	ids := r.URL.Query()["file_id"]
	if len(ids) != 1 || !ingest.IsUUID(ids[0]) {
		h.writeError(w, r, requestID, apperr.Validation(apperr.FieldError{Field: "file_id", Message: "must be a single UUID"}), nil)
		return
	}
	plan, fetchErr := h.fetch.Prepare(r.Context(), match[1], ids[0], requestID)
	if fetchErr != nil {
		h.writeError(w, r, requestID, fetchErr, nil)
		return
	}
	file, err := os.Open(plan.BlobPath)
	if err != nil {
		h.writeError(w, r, requestID, &apperr.Error{Code: apperr.CodeServiceUnavailable, Status: 503, Detail: "The local file content is missing or failed verification; the file was not served."}, nil)
		return
	}
	defer file.Close()
	headers := corsHeaders(r.Header.Get("Origin"), h.config.AllowedOrigins)
	headers["Content-Type"] = "application/octet-stream"
	headers["Content-Disposition"] = "attachment; filename*=UTF-8''" + url.PathEscape(plan.Filename)
	headers["X-Feedstock-Content-Hash"] = plan.ContentHash
	headers["Accept-Ranges"] = "none"
	headers["Cache-Control"] = "no-store"
	headers["X-Content-Type-Options"] = "nosniff"
	headers["X-Request-Id"] = requestID
	headers["Content-Length"] = formatInt(plan.Size)
	for name, value := range headers {
		w.Header().Set(name, value)
	}
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, file); err != nil {
		h.logger.Error("blob stream failed", "request_id", requestID)
	}
}

func (h *Handler) preflight(w http.ResponseWriter, r *http.Request, requestID string) {
	headers := corsHeaders(r.Header.Get("Origin"), h.config.AllowedOrigins)
	headers["Access-Control-Allow-Methods"] = "POST"
	headers["Access-Control-Allow-Headers"] = "Authorization, Content-Type"
	headers["Access-Control-Max-Age"] = "600"
	headers["X-Request-Id"] = requestID
	headers["Cache-Control"] = "no-store"
	for name, value := range headers {
		w.Header().Set(name, value)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, requestID string, err *apperr.Error, extra map[string]string) {
	headers := map[string]string{}
	if r.URL.Path == "/v1/files/content" {
		headers = corsHeaders(r.Header.Get("Origin"), h.config.AllowedOrigins)
	}
	for name, value := range extra {
		headers[name] = value
	}
	problem.Write(w, err, requestID, headers)
}

func corsHeaders(origin string, allowed []string) map[string]string {
	if origin == "" {
		return map[string]string{}
	}
	for _, candidate := range allowed {
		if candidate == origin {
			return map[string]string{
				"Access-Control-Allow-Origin":   origin,
				"Access-Control-Expose-Headers": "Content-Disposition, X-Feedstock-Content-Hash",
				"Vary":                          "Origin",
			}
		}
	}
	return map[string]string{}
}

func readBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	defer r.Body.Close()
	return io.ReadAll(r.Body)
}

func isLoopback(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	switch host {
	case "127.0.0.1", "::1", "::ffff:127.0.0.1":
		return true
	default:
		return false
	}
}

func secureEqual(a, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

func retryAfter(err *apperr.Error) map[string]string {
	if err != nil && err.Code == apperr.CodeConnectorConflict {
		return map[string]string{"Retry-After": "1"}
	}
	return nil
}

func formatInt(value int64) string {
	return strconv.FormatInt(value, 10)
}

func writeJSON(w http.ResponseWriter, status int, body any, requestID string) {
	data, err := json.Marshal(body)
	if err != nil {
		problem.Write(w, apperr.FromCode(apperr.CodeInternalError), requestID, nil)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-Id", requestID)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

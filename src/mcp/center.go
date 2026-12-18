package mcp

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const maxCenterResponseBytes = 64 << 20

// centerClient 只通过中心公开 HTTP API 调用；不直连数据库、不缓存身份、不代理原文。
// 出站请求强制 HTTPS、校验证书链与主机名、不跟随重定向、不读取代理环境变量。
type centerClient struct {
	baseURL   string
	client    *http.Client
	connector *http.Client
}

func newHTTPTransport(cfg *Config) *http.Transport {
	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    cfg.CAPool,
	}
	dialer := &net.Dialer{Timeout: connectorDial, KeepAlive: 30 * time.Second}
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		TLSClientConfig:       tlsCfg,
		TLSHandshakeTimeout:   connectorTLS,
		ResponseHeaderTimeout: connectorHeader,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          16,
		IdleConnTimeout:       90 * time.Second,
	}
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func newCenterClient(cfg *Config) (*centerClient, error) {
	if cfg == nil || cfg.CenterURL == "" {
		return nil, fmt.Errorf("center URL is not configured")
	}
	transport := newHTTPTransport(cfg)
	return &centerClient{
		baseURL:   cfg.CenterURL,
		client:    &http.Client{Transport: transport, CheckRedirect: noRedirect},
		connector: &http.Client{Transport: transport, CheckRedirect: noRedirect},
	}, nil
}

// centerHTTPResult 是一次出站 HTTP 调用的原始结果。
type centerHTTPResult struct {
	Status int
	Header http.Header
	Body   []byte
	ReqID  string // 响应头 X-Request-Id（若合法）
}

// do 发起一次中心 API 请求（POST，无重定向，单次 15 秒总超时）。
// 返回 error 表示未收到完整响应（DNS/TCP/TLS/超时/中断/响应过大）。
func (c *centerClient) do(ctx context.Context, pat, rid, path string, query url.Values, body []byte) (*centerHTTPResult, error) {
	full := c.baseURL + path
	if len(query) > 0 {
		full += "?" + query.Encode()
	}
	reqCtx, cancel := context.WithTimeout(ctx, centerTimeout)
	defer cancel()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, full, reader)
	if err != nil {
		return nil, errors.New("invalid center request")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Request-Id", rid)
	if pat != "" {
		req.Header.Set("Authorization", "Bearer "+pat)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxCenterResponseBytes+1))
	if readErr != nil {
		return nil, readErr
	}
	if len(raw) > maxCenterResponseBytes {
		return nil, errors.New("center response too large")
	}
	res := &centerHTTPResult{Status: resp.StatusCode, Header: resp.Header, Body: raw}
	if id := strings.TrimSpace(resp.Header.Get("X-Request-Id")); validRequestID(id) {
		res.ReqID = id
	}
	return res, nil
}

// problemInfo 是校验通过的 RFC 9457 problem。
type problemInfo struct {
	Type      string
	Title     string
	Status    int
	Detail    string
	Code      string
	RequestID string
}

// parseProblem 校验应用 problem+json 响应；不合法返回 false（按非法响应处理）。
func parseProblem(res *centerHTTPResult) (*problemInfo, bool) {
	if res == nil || res.Status < 400 || res.Status > 599 {
		return nil, false
	}
	ct := res.Header.Get("Content-Type")
	mt, _, err := mime.ParseMediaType(ct)
	if err != nil || !strings.EqualFold(mt, "application/problem+json") {
		return nil, false
	}
	if !utf8.Valid(res.Body) {
		return nil, false
	}
	var doc struct {
		Type      *string `json:"type"`
		Title     *string `json:"title"`
		Status    *int    `json:"status"`
		Detail    *string `json:"detail"`
		Instance  *string `json:"instance"`
		Code      *string `json:"code"`
		RequestID *string `json:"request_id"`
	}
	dec := json.NewDecoder(bytes.NewReader(res.Body))
	if err := dec.Decode(&doc); err != nil {
		return nil, false
	}
	if doc.Type == nil || doc.Title == nil || doc.Status == nil || doc.Code == nil || doc.RequestID == nil {
		return nil, false
	}
	if !typePattern.MatchString(*doc.Type) || !codePattern.MatchString(*doc.Code) {
		return nil, false
	}
	if *doc.Title == "" || *doc.RequestID == "" {
		return nil, false
	}
	if *doc.Status < 400 || *doc.Status > 599 {
		return nil, false
	}
	pi := &problemInfo{
		Type:      *doc.Type,
		Title:     *doc.Title,
		Status:    *doc.Status,
		Code:      *doc.Code,
		RequestID: *doc.RequestID,
	}
	if doc.Detail != nil {
		pi.Detail = *doc.Detail
	}
	return pi, true
}

// safeProblemMessage 取 problem 的安全说明：优先 detail，其次 title，最后本地回退说明。
func safeProblemMessage(pi *problemInfo) string {
	fallback := defaultToolMessageForCode(pi.Code)
	if pi == nil {
		return fallback
	}
	if strings.TrimSpace(pi.Detail) != "" {
		return sanitizeMessage(pi.Detail, fallback)
	}
	if strings.TrimSpace(pi.Title) != "" {
		return sanitizeMessage(pi.Title, fallback)
	}
	return fallback
}

// preferredRequestID 按契约选取响应中合法的 request_id：problem.request_id，
// 其次 X-Request-Id，最后回退到本次调用生成的 ID。
func preferredRequestID(pi *problemInfo, res *centerHTTPResult, fallback string) string {
	if pi != nil && validRequestID(pi.RequestID) {
		return pi.RequestID
	}
	if res != nil && validRequestID(res.ReqID) {
		return res.ReqID
	}
	return fallback
}

// toolFailureFromCenter 把非预期中心响应映射为工具错误：
// 合法 problem 透传 code/message/request_id；其余（3xx、非 problem、非法 body）为
// mcp.center_invalid_response。
func toolFailureFromCenter(res *centerHTTPResult, fallbackRID string) *toolError {
	if pi, ok := parseProblem(res); ok {
		return &toolError{
			Code:      pi.Code,
			Message:   safeProblemMessage(pi),
			RequestID: preferredRequestID(pi, res, fallbackRID),
		}
	}
	return &toolError{Code: CodeCenterInvalidResponse, RequestID: preferredRequestID(nil, res, fallbackRID)}
}

// toolFailureUnreachable 表示调用中心时未收到完整响应。
func toolFailureUnreachable(fallbackRID string) *toolError {
	return &toolError{Code: CodeCenterUnreachable, RequestID: fallbackRID}
}

// authUserResponse 是 /auth/me 的成功响应中本表面所需的字段。
type authUserResponse struct {
	UserID    string
	RequestID string
}

// getCurrentUser 调用 POST /api/v1/auth/me 校验 PAT 并返回当前用户 ID。
// 非 2xx 返回 problem 映射；2xx 但 user_id 非法返回 mcp.center_invalid_response。
func (c *centerClient) getCurrentUser(ctx context.Context, pat, rid string) (*authUserResponse, *toolError) {
	res, err := c.do(ctx, pat, rid, "/api/v1/auth/me", nil, nil)
	if err != nil {
		return nil, toolFailureUnreachable(rid)
	}
	effectiveRID := rid
	if res.ReqID != "" {
		effectiveRID = res.ReqID
	}
	if res.Status != http.StatusOK {
		te := toolFailureFromCenter(res, rid)
		return nil, te
	}
	if pi, ok := parseProblem(res); ok {
		// 2xx 带 problem 内容不是成功响应。
		return nil, &toolError{Code: CodeCenterInvalidResponse, RequestID: preferredRequestID(pi, res, rid)}
	}
	user, ok := parseUserResponse(res.Body)
	if !ok {
		return nil, &toolError{Code: CodeCenterInvalidResponse, RequestID: effectiveRID}
	}
	return &authUserResponse{UserID: user, RequestID: effectiveRID}, nil
}

// parseUserResponse 解析 User 响应中的 user_id（合法且非全零 UUID）。
func parseUserResponse(body []byte) (string, bool) {
	if !utf8.Valid(body) {
		return "", false
	}
	var doc struct {
		UserID *string `json:"user_id"`
	}
	if err := json.Unmarshal(body, &doc); err != nil || doc.UserID == nil {
		return "", false
	}
	id, ok := normalizeUUID(*doc.UserID)
	if !ok || isZeroUUID(id) {
		return "", false
	}
	return id, true
}

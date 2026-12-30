package mcp

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// maxCenterResponseBytes bounds a center response body; a larger body is treated
// as an incomplete center response (mcp.center_unreachable). It is a variable only
// so tests can exercise the boundary without transferring 64 MiB.
var maxCenterResponseBytes = 64 * 1024 * 1024

// ErrCenterUnreachable reports that no complete HTTP response was received from
// the center (DNS/TCP/TLS failure, timeout, aborted body or oversized body).
var ErrCenterUnreachable = errors.New("mcp: center request failed")

// CenterResponse is a complete center HTTP response for tool-side mapping.
type CenterResponse struct {
	Status      int
	Body        []byte
	ContentType string
	// XRequestID is the response X-Request-Id when it matches the request-id rule.
	XRequestID string
}

// CenterClient is the MCP-specific outbound client for the center's public API.
// The default implementation (HTTPCenterClient) uses HTTPS with certificate and
// hostname verification, never follows redirects and ignores proxy env vars.
type CenterClient interface {
	Post(ctx context.Context, pat, suffix string, query url.Values, body any, requestID string) (*CenterResponse, error)
}

// HTTPCenterClient calls the center REST API with the connector's configured
// center_url and ca_cert_file.
type HTTPCenterClient struct {
	baseURL    *url.URL
	httpClient *http.Client
	timeout    time.Duration
}

// NewHTTPCenterClient builds an MCP center client. caCertFile may be empty to use
// the system trust store. timeout <= 0 uses DefaultCenterTimeout.
func NewHTTPCenterClient(centerURL, caCertFile string, timeout time.Duration) (*HTTPCenterClient, error) {
	base, err := url.Parse(centerURL)
	if err != nil || base.Scheme != "https" || base.Host == "" {
		return nil, errors.New("mcp: center_url must be an https URL")
	}
	if timeout <= 0 {
		timeout = DefaultCenterTimeout
	}
	transport := &http.Transport{
		Proxy:               nil,
		DisableKeepAlives:   true,
		DisableCompression:  true,
		ForceAttemptHTTP2:   false,
		TLSHandshakeTimeout: 10 * time.Second,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
	}
	if caCertFile != "" {
		pem, err := os.ReadFile(caCertFile)
		if err != nil {
			return nil, fmt.Errorf("mcp: read center CA file: %w", err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, errors.New("mcp: center CA file contains no certificates")
		}
		transport.TLSClientConfig.RootCAs = roots
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &HTTPCenterClient{baseURL: base, httpClient: client, timeout: timeout}, nil
}

func joinURLPath(basePath, suffix string) string {
	prefix := basePath
	if prefix == "/" {
		prefix = ""
	} else {
		prefix = strings.TrimRight(prefix, "/")
	}
	return prefix + suffix
}

// Post sends one POST to the center API. Any complete HTTP response is returned
// for status/problem mapping; ErrCenterUnreachable is returned when no complete
// response was received within the total deadline or the context was cancelled.
func (c *HTTPCenterClient) Post(ctx context.Context, pat, suffix string, query url.Values, body any, requestID string) (*CenterResponse, error) {
	target := *c.baseURL
	target.Path = joinURLPath(target.Path, suffix)
	target.RawQuery = ""
	if query != nil {
		target.RawQuery = query.Encode()
	}
	target.Fragment = ""

	var reader io.Reader
	if body != nil {
		data, err := marshalJSON(body)
		if err != nil {
			return nil, ErrCenterUnreachable
		}
		reader = bytes.NewReader(data)
	}

	requestCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, target.String(), reader)
	if err != nil {
		return nil, ErrCenterUnreachable
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+pat)
	req.Header.Set("X-Request-Id", requestID)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, ErrCenterUnreachable
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxCenterResponseBytes)+1))
	if err != nil {
		return nil, ErrCenterUnreachable
	}
	if len(data) > maxCenterResponseBytes {
		return nil, ErrCenterUnreachable
	}
	out := &CenterResponse{
		Status:      resp.StatusCode,
		Body:        data,
		ContentType: firstHeaderValue(resp.Header, "Content-Type"),
	}
	rawRequestID := strings.TrimSpace(firstHeaderValue(resp.Header, "X-Request-Id"))
	if validRequestID(rawRequestID) {
		out.XRequestID = rawRequestID
	}
	return out, nil
}

func firstHeaderValue(header http.Header, name string) string {
	return firstHeader(header, name)
}

// decodeCenterObject strictly decodes a center JSON object (fatal UTF-8, single
// JSON value, object root, numbers preserved as json.Number).
func decodeCenterObject(body []byte) (map[string]any, bool) {
	if !utf8.Valid(body) {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, false
	}
	object, ok := value.(map[string]any)
	return object, ok
}

// CenterProblem is a validated center problem+json response.
type CenterProblem struct {
	Code      string
	Title     string
	Status    int
	Detail    string
	RequestID string
}

// parseCenterProblem strictly validates a center problem+json response; malformed
// or non-problem responses return nil so they map to mcp.center_invalid_response.
func parseCenterProblem(res *CenterResponse) *CenterProblem {
	if res == nil || res.Status < 400 || res.Status > 599 {
		return nil
	}
	mediaType := strings.ToLower(strings.TrimSpace(strings.SplitN(res.ContentType, ";", 2)[0]))
	if mediaType != "application/problem+json" {
		return nil
	}
	object, ok := decodeCenterObject(res.Body)
	if !ok {
		return nil
	}
	rawType, ok := object["type"].(string)
	if !ok {
		return nil
	}
	title, ok := object["title"].(string)
	if !ok {
		return nil
	}
	code, ok := object["code"].(string)
	if !ok {
		return nil
	}
	requestID, ok := object["request_id"].(string)
	if !ok {
		return nil
	}
	status, ok := parseJSONInteger(object["status"])
	if !ok || status < 400 || status > 599 {
		return nil
	}
	if !validCode(code) {
		return nil
	}
	if rawType != "urn:feedstock:error:"+code {
		return nil
	}
	if title == "" || requestID == "" {
		return nil
	}
	detail := ""
	if rawDetail, present := object["detail"]; present && rawDetail != nil {
		detail, ok = rawDetail.(string)
		if !ok {
			return nil
		}
	}
	return &CenterProblem{Code: code, Title: title, Status: int(status), Detail: detail, RequestID: requestID}
}

// safeProblemMessage picks a safe tool message from a validated center problem:
// detail, then title, then the fixed safe fallback for the code.
func safeProblemMessage(problem *CenterProblem) string {
	fallback := safeMessageForCode(problem.Code)
	if jsTrim(problem.Detail) != "" {
		return sanitizeMessage(problem.Detail, fallback)
	}
	if jsTrim(problem.Title) != "" {
		return sanitizeMessage(problem.Title, fallback)
	}
	return fallback
}

// preferredRequestID prefers a valid center problem request_id, then the center
// response X-Request-Id, then the caller's request id.
func preferredRequestID(problem *CenterProblem, res *CenterResponse, fallback string) string {
	if problem != nil && validRequestID(problem.RequestID) {
		return problem.RequestID
	}
	if res != nil && validRequestID(res.XRequestID) {
		return res.XRequestID
	}
	return fallback
}

// toolFailureFromCenter maps a non-success center response to a tool error:
// a valid problem is passed through, anything else is center_invalid_response.
func toolFailureFromCenter(res *CenterResponse, fallbackRID string) *toolError {
	if problem := parseCenterProblem(res); problem != nil {
		return &toolError{
			Code:      problem.Code,
			Message:   safeProblemMessage(problem),
			RequestID: preferredRequestID(problem, res, fallbackRID),
		}
	}
	return &toolError{
		Code:      "mcp.center_invalid_response",
		RequestID: preferredRequestID(nil, res, fallbackRID),
	}
}

// parseUserResponse extracts the current user_id from a 200 /auth/me body.
func parseUserResponse(body []byte) (string, bool) {
	object, ok := decodeCenterObject(body)
	if !ok {
		return "", false
	}
	raw, ok := object["user_id"].(string)
	if !ok {
		return "", false
	}
	return normalizeUUID(raw)
}

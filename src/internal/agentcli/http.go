package agentcli

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	centerTimeoutMS        = 15 * time.Second
	connectorHeaderTimeout = 30 * time.Second
	ingestTimeout          = 120 * time.Second
	maxCenterResponseBytes = 64 * 1024 * 1024
	maxErrorBodyBytes      = 1 * 1024 * 1024
)

var (
	requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
	problemCodePat   = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	errTooLarge      = errors.New("数据过大")
)

type centerResponse struct {
	Status    int
	Header    http.Header
	Body      []byte
	RequestID string
}

type problemBody struct {
	Code   string `json:"code"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

func generateRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "req_" + strings.Repeat("0", 32)
	}
	return "req_" + hex.EncodeToString(b[:])
}

func validRequestID(value string) bool {
	return requestIDPattern.MatchString(value)
}

func newHTTPClient(caPEM []byte, timeout, responseHeaderTimeout time.Duration) (*http.Client, error) {
	var rootCAs *x509.CertPool
	if len(caPEM) > 0 {
		rootCAs = x509.NewCertPool()
		if !rootCAs.AppendCertsFromPEM(caPEM) {
			return nil, errors.New("CA 证书不包含有效证书")
		}
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DisableCompression:    true,
		ForceAttemptHTTP2:     false,
		ResponseHeaderTimeout: responseHeaderTimeout,
		TLSClientConfig: &tls.Config{
			RootCAs:    rootCAs,
			MinVersion: tls.VersionTLS12,
		},
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

// readLimited reads at most max bytes and reports errTooLarge beyond that.
func readLimited(r io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, errTooLarge
	}
	return data, nil
}

func postCenterJSON(ctx context.Context, client *http.Client, url, pat, requestID string) (*centerResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+pat)
	req.Header.Set("X-Request-Id", requestID)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := readLimited(resp.Body, maxCenterResponseBytes)
	if err != nil {
		return nil, err
	}
	out := &centerResponse{Status: resp.StatusCode, Header: resp.Header, Body: body}
	if rid := strings.TrimSpace(resp.Header.Get("X-Request-Id")); validRequestID(rid) {
		out.RequestID = rid
	}
	return out, nil
}

func parseProblem(resp *centerResponse) *problemBody {
	var p problemBody
	if err := json.Unmarshal(resp.Body, &p); err != nil {
		return nil
	}
	if p.Code == "" || !problemCodePat.MatchString(p.Code) {
		return nil
	}
	return &p
}

func problemMessage(p *problemBody) string {
	if strings.TrimSpace(p.Detail) != "" {
		return sanitizeText(p.Detail, 300)
	}
	if strings.TrimSpace(p.Title) != "" {
		return sanitizeText(p.Title, 300)
	}
	return sanitizeText(p.Code, 300)
}

// isOwnInstanceAuthProblem reports whether a problem code belongs to the
// current instance's own authentication/configuration rather than to the
// requested business operation. These must be projected to the generic
// instance-unavailable message without server detail, because the detail may
// describe the instance's own credentials, CA or config paths.
//
// Permission failures (auth.forbidden, access.denied) are business-oriented and
// keep their actionable hints.
func isOwnInstanceAuthProblem(code string) bool {
	if code == "auth.forbidden" {
		return false
	}
	if strings.HasPrefix(code, "auth.") {
		return true
	}
	switch code {
	case "connector.credential_invalid", "connector.credential_missing",
		"connector.credential_expired", "connector.credential_revoked",
		"connector.credential_forbidden", "connector.unauthorized",
		"connector.auth_failed", "connector.token_invalid":
		return true
	}
	return strings.HasPrefix(code, "connector.credential")
}

func nextStepForProblem(code string) string {
	switch code {
	case "auth.forbidden", "access.denied":
		return "请确认当前账户对该项目/文件有访问权限；需要时先申请访问后重试。"
	case "resource.not_found":
		return "请确认 --project-id 与 --file-id 是否正确，或先通过 MCP 检索/详情确认；无权限时请先申请访问。"
	case "connector.offline", "service.unavailable":
		return "连接器当前不可用；请稍后重试或交由运维处理。"
	case "ticket.invalid", "ticket.expired", "ticket.used":
		return "请稍后重试；若连接器刚启动，请等待就绪后再试。"
	case "validation.failed":
		return "请检查命令参数或接入请求后重试。"
	default:
		return "请稍后重试；若持续失败，请交由运维处理。"
	}
}

// failureFromProblem projects a structured center/connector problem response.
func failureFromProblem(p *problemBody, requestID, kind string) *Failure {
	if isOwnInstanceAuthProblem(p.Code) {
		return &Failure{
			Message:   instanceUnavailableMessage,
			NextStep:  instanceUnavailableNextStep,
			Code:      p.Code,
			RequestID: requestID,
			Exit:      1,
		}
	}
	return &Failure{
		Message:   problemMessage(p),
		NextStep:  nextStepForProblem(p.Code),
		Code:      p.Code,
		RequestID: requestID,
		Exit:      1,
	}
}

func failureFromResponse(resp *centerResponse, kind string) *Failure {
	if p := parseProblem(resp); p != nil {
		return failureFromProblem(p, resp.RequestID, kind)
	}
	return invalidResponseFailure(kind, resp.RequestID)
}

func invalidResponseFailure(kind, requestID string) *Failure {
	if kind == "center" {
		return serverFailure("中心返回了非预期的响应", "请稍后重试；若持续失败，请交由运维处理。", "mcp.center_invalid_response", requestID)
	}
	return serverFailure("连接器返回了非预期的取数响应", "请稍后重试；若持续失败，请交由运维处理。", "mcp.connector_invalid_response", requestID)
}

// failureFromTransport projects network/TLS failures without echoing raw
// transport errors (which may contain URLs or file paths).
func failureFromTransport(kind string, err error, requestID string) *Failure {
	_ = err
	switch kind {
	case "center":
		return serverFailure("无法连接中心服务", "请检查网络后重试，或交由运维处理。", "mcp.center_unreachable", requestID)
	case "connector":
		return serverFailure("无法连接连接器取数接口（连接器可能未运行）", "请交由运维处理。", "mcp.connector_unreachable", requestID)
	case "ingest":
		return serverFailure("无法连接连接器本地 API（连接器可能未运行）", "请交由运维处理。", "mcp.connector_unreachable", requestID)
	default:
		return serverFailure("连接失败", "请稍后重试；若持续失败，请交由运维处理。", "", requestID)
	}
}

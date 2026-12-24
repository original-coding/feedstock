package agentcli

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

func readLimited(r io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, errors.New("响应过大")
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

func nextStepForProblem(code string) string {
	switch code {
	case "auth.token_invalid", "auth.token_expired", "auth.login_required", "connector.credential_invalid":
		return "请交由运维确认连接器使用的数据源账户 PAT 与连接器凭据是否有效。"
	case "auth.forbidden", "access.denied":
		return "请确认当前账户对该项目/文件有访问权限；需要时先申请访问后重试。"
	case "resource.not_found":
		return "请确认 --project-id 与 --file-id 是否正确，或先通过 MCP 检索/详情确认；无权限时请先申请访问。"
	case "connector.offline":
		return "连接器当前不可用；请交由运维处理。"
	case "ticket.invalid", "ticket.expired", "ticket.used":
		return "请稍后重试；若连接器刚启动，请等待就绪后再试。"
	case "service.unavailable":
		return "连接器当前不可用；请稍后重试或交由运维处理。"
	case "validation.failed":
		return "请检查命令参数后重试。"
	default:
		return "请稍后重试；若持续失败，请交由运维处理。"
	}
}

func failureFromResponse(resp *centerResponse, kind string) *Failure {
	if p := parseProblem(resp); p != nil {
		return &Failure{
			Message:   problemMessage(p),
			NextStep:  nextStepForProblem(p.Code),
			Code:      p.Code,
			RequestID: resp.RequestID,
			Exit:      1,
		}
	}
	if kind == "center" {
		return &Failure{Message: "中心返回了非预期的响应", NextStep: "请稍后重试；若持续失败，请交由运维处理。", Code: "mcp.center_invalid_response", RequestID: resp.RequestID, Exit: 1}
	}
	return &Failure{Message: "连接器返回了非预期的取数响应", NextStep: "请稍后重试；若持续失败，请交由运维处理。", Code: "mcp.connector_invalid_response", RequestID: resp.RequestID, Exit: 1}
}

func failureFromTransport(kind string, err error, requestID string) *Failure {
	switch kind {
	case "center":
		return &Failure{Message: "无法连接中心服务", NextStep: "请检查网络与 CA 配置后重试，或交由运维处理。", Code: "mcp.center_unreachable", RequestID: requestID, Exit: 1}
	case "connector":
		return &Failure{Message: "无法连接连接器取数接口（连接器可能未运行）", NextStep: "请交由运维处理。", Code: "mcp.connector_unreachable", RequestID: requestID, Exit: 1}
	case "ingest":
		return &Failure{Message: "无法连接连接器本地 API（连接器可能未运行）", NextStep: "请交由运维处理。", Code: "mcp.connector_unreachable", RequestID: requestID, Exit: 1}
	default:
		return &Failure{Message: fmt.Sprintf("连接失败：%v", err), NextStep: "请稍后重试；若持续失败，请交由运维处理。", Exit: 1}
	}
}

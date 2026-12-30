package setup

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const (
	defaultCenterTimeout = 20 * time.Second
	issueCenterTimeout   = 40 * time.Second
	maxCenterJSONBytes   = 1024 * 1024
	maxCenterCABytes     = 256 * 1024
)

var (
	problemCodePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	fieldCodePattern   = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)
)

// setupHTTPError is a structured center problem response.
type setupHTTPError struct {
	Status    int
	Code      string
	Title     string
	Detail    string
	Errors    []setupProblemField
	RequestID string
}

type setupProblemField struct {
	Field   string
	Message string
	Code    string
}

func (e *setupHTTPError) Error() string {
	return fmt.Sprintf("center rejected the request (HTTP %d, %s)", e.Status, e.Code)
}

// setupNetworkError means the center could not be reached or its response was unusable.
type setupNetworkError struct {
	Code string
	Err  error
}

func (e *setupNetworkError) Error() string {
	if e.Code != "" {
		return "center request failed: " + e.Code
	}
	return "center request failed"
}

func (e *setupNetworkError) Unwrap() error { return e.Err }

// setupProtocolError means a successful response did not match the expected shape.
type setupProtocolError struct{ Message string }

func (e *setupProtocolError) Error() string { return e.Message }

func sanitizeText(value string, maxLength int) string {
	var builder strings.Builder
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			builder.WriteRune(' ')
			continue
		}
		builder.WriteRune(r)
	}
	cleaned := strings.TrimSpace(builder.String())
	if len(cleaned) == 0 {
		return ""
	}
	runes := []rune(cleaned)
	if len(runes) > maxLength {
		return string(runes[:maxLength]) + "…"
	}
	return cleaned
}

func parseProblemResponse(status int, body []byte) error {
	var raw struct {
		Code      string              `json:"code"`
		Title     string              `json:"title"`
		Detail    string              `json:"detail"`
		RequestID string              `json:"request_id"`
		Errors    []setupProblemField `json:"errors"`
	}
	if err := json.Unmarshal(body, &raw); err == nil && problemCodePattern.MatchString(raw.Code) {
		fields := make([]setupProblemField, 0, len(raw.Errors))
		for i, entry := range raw.Errors {
			if i >= 32 {
				break
			}
			field := sanitizeText(entry.Field, 256)
			message := sanitizeText(entry.Message, 512)
			if field == "" && message == "" {
				continue
			}
			code := ""
			if fieldCodePattern.MatchString(entry.Code) {
				code = entry.Code
			}
			fields = append(fields, setupProblemField{Field: field, Message: message, Code: code})
		}
		return &setupHTTPError{
			Status: status, Code: raw.Code,
			Title: sanitizeText(raw.Title, 200), Detail: sanitizeText(raw.Detail, 1000),
			Errors: fields, RequestID: sanitizeText(raw.RequestID, 128),
		}
	}
	fallback := "internal.error"
	switch status {
	case 400, 422:
		fallback = "validation.failed"
	case 401:
		fallback = "auth.token_invalid"
	case 403:
		fallback = "access.denied"
	case 404:
		fallback = "resource.not_found"
	case 503:
		fallback = "service.unavailable"
	default:
		if status >= 500 {
			fallback = "service.unavailable"
		}
	}
	return &setupHTTPError{Status: status, Code: fallback}
}

// centerUser is the authenticated user returned by the center.
type centerUser struct {
	UserID      string `json:"user_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	IsAdmin     bool   `json:"is_admin"`
	Enabled     bool   `json:"enabled"`
}

type centerConnectorOwner struct {
	UserID      string `json:"user_id"`
	DisplayName string `json:"display_name"`
}

type centerConnector struct {
	ConnectorID string               `json:"connector_id"`
	Owner       centerConnectorOwner `json:"owner"`
	Online      *bool                `json:"online"`
}

type centerPATCreated struct {
	PATID     string
	Name      string
	ExpiresAt string
	Token     string
}

type centerConnectorCreated struct {
	Connector  centerConnector
	Credential string
}

type loginResult struct {
	User                   centerUser
	PasswordChangeRequired bool
	SessionCookie          string
}

type setupAuth struct {
	bearer string
	cookie string
}

func (a setupAuth) isSet() bool { return a.bearer != "" || a.cookie != "" }

func (a setupAuth) apply(req *http.Request) {
	if a.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+a.bearer)
	} else if a.cookie != "" {
		req.Header.Set("Cookie", "feedstock_session="+a.cookie)
	}
}

type setupCenterClient struct {
	baseURL  *url.URL
	caPEM    []byte
	verified *http.Client
	insecure *http.Client
}

func newSetupCenterClient(centerURL string, caPEM []byte) (*setupCenterClient, error) {
	base, err := url.Parse(centerURL)
	if err != nil || base.Scheme != "https" || base.Host == "" {
		return nil, errors.New("center_url must be an https URL")
	}
	client := &setupCenterClient{baseURL: base, caPEM: caPEM}
	client.verified = client.newHTTPClient(caPEM, false)
	return client, nil
}

func (c *setupCenterClient) newHTTPClient(caPEM []byte, insecure bool) *http.Client {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecure}
	if !insecure && caPEM != nil {
		pool := x509.NewCertPool()
		if pool.AppendCertsFromPEM(caPEM) {
			tlsConfig.RootCAs = pool
		}
	}
	transport := &http.Transport{
		Proxy:           nil, // never read proxy environment variables
		TLSClientConfig: tlsConfig,
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type apiResponse struct {
	Status     int
	Header     http.Header
	Body       []byte
	ServerCert *x509.Certificate
}

type apiRequest struct {
	method   string
	path     string
	query    url.Values
	auth     setupAuth
	body     any
	insecure bool
	timeout  time.Duration
	maxBytes int64
	caPEM    []byte
	useCA    bool // set explicitly even when caPEM is nil (empty means system trust)
}

func (c *setupCenterClient) do(ctx context.Context, options apiRequest) (*apiResponse, error) {
	target := *c.baseURL
	target.Path = strings.TrimRight(target.Path, "/") + options.path
	target.RawQuery = ""
	target.Fragment = ""
	if options.query != nil {
		target.RawQuery = options.query.Encode()
	}
	var reader io.Reader
	if options.body != nil {
		payload, err := json.Marshal(options.body)
		if err != nil {
			return nil, &setupNetworkError{Code: "INVALID_PAYLOAD"}
		}
		reader = bytes.NewReader(payload)
	}
	timeout := options.timeout
	if timeout <= 0 {
		timeout = defaultCenterTimeout
	}
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, options.method, target.String(), reader)
	if err != nil {
		return nil, &setupNetworkError{Code: "INVALID_REQUEST", Err: err}
	}
	req.Header.Set("Accept", "application/json")
	if options.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	options.auth.apply(req)

	client := c.verified
	caPEM := c.caPEM
	if options.caPEM != nil {
		caPEM = options.caPEM
	}
	if options.insecure {
		client = c.insecure
		if client == nil {
			client = c.newHTTPClient(nil, true)
			c.insecure = client
		}
	} else if options.useCA {
		client = c.newHTTPClient(caPEM, false)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, classifyNetworkError(err)
	}
	defer resp.Body.Close()
	maxBytes := options.maxBytes
	if maxBytes <= 0 {
		maxBytes = maxCenterJSONBytes
	}
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if readErr != nil {
		return nil, &setupNetworkError{Err: readErr}
	}
	if int64(len(data)) > maxBytes {
		return nil, &setupNetworkError{Code: "RESPONSE_TOO_LARGE"}
	}
	result := &apiResponse{Status: resp.StatusCode, Header: resp.Header, Body: data}
	if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		result.ServerCert = resp.TLS.PeerCertificates[0]
	}
	return result, nil
}

func (c *setupCenterClient) doJSON(ctx context.Context, options apiRequest, okStatuses ...int) (json.RawMessage, error) {
	resp, err := c.do(ctx, options)
	if err != nil {
		return nil, err
	}
	ok := false
	for _, status := range okStatuses {
		if resp.Status == status {
			ok = true
			break
		}
	}
	if !ok {
		return nil, parseProblemResponse(resp.Status, resp.Body)
	}
	if len(bytes.TrimSpace(resp.Body)) == 0 {
		return nil, &setupProtocolError{Message: "center 响应为空"}
	}
	if !json.Valid(resp.Body) {
		return nil, &setupProtocolError{Message: "center 响应不是合法 JSON"}
	}
	return resp.Body, nil
}

func (c *setupCenterClient) downloadCAUnverified(ctx context.Context) (pemText string, headerFingerprint string, cert *x509.Certificate, err error) {
	resp, err := c.do(ctx, apiRequest{method: http.MethodGet, path: "/api/v1/ca", insecure: true, maxBytes: maxCenterCABytes})
	if err != nil {
		return "", "", nil, err
	}
	if resp.Status != http.StatusOK {
		return "", "", nil, parseProblemResponse(resp.Status, resp.Body)
	}
	return string(resp.Body), strings.TrimSpace(resp.Header.Get("X-Feedstock-CA-SHA256")), resp.ServerCert, nil
}

func (c *setupCenterClient) downloadCAVerified(ctx context.Context, caPEM []byte) (pemText string, headerFingerprint string, cert *x509.Certificate, err error) {
	resp, err := c.do(ctx, apiRequest{method: http.MethodGet, path: "/api/v1/ca", caPEM: caPEM, useCA: true, maxBytes: maxCenterCABytes})
	if err != nil {
		return "", "", nil, err
	}
	if resp.Status != http.StatusOK {
		return "", "", nil, parseProblemResponse(resp.Status, resp.Body)
	}
	return string(resp.Body), strings.TrimSpace(resp.Header.Get("X-Feedstock-CA-SHA256")), resp.ServerCert, nil
}

func (c *setupCenterClient) health(ctx context.Context, caPEM []byte) (*x509.Certificate, error) {
	resp, err := c.do(ctx, apiRequest{method: http.MethodGet, path: "/api/v1/health", caPEM: caPEM, useCA: true})
	if err != nil {
		return nil, err
	}
	if resp.Status != http.StatusOK {
		return nil, parseProblemResponse(resp.Status, resp.Body)
	}
	return resp.ServerCert, nil
}

func parseUserJSON(raw json.RawMessage) (centerUser, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return centerUser{}, &setupProtocolError{Message: "用户信息格式无效"}
	}
	var user centerUser
	if err := json.Unmarshal(raw, &user); err != nil {
		return centerUser{}, &setupProtocolError{Message: "用户信息格式无效"}
	}
	if user.UserID == "" || user.Username == "" || !jsonHasKey(obj, "display_name") || !jsonHasKey(obj, "is_admin") || !jsonHasKey(obj, "enabled") {
		return centerUser{}, &setupProtocolError{Message: "用户信息格式无效"}
	}
	return user, nil
}

func jsonHasKey(obj map[string]json.RawMessage, key string) bool {
	_, ok := obj[key]
	return ok
}

func parseConnectorJSON(raw json.RawMessage) (centerConnector, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return centerConnector{}, &setupProtocolError{Message: "连接器信息格式无效"}
	}
	ownerRaw, ok := obj["owner"]
	if !ok {
		return centerConnector{}, &setupProtocolError{Message: "连接器信息格式无效"}
	}
	var owner map[string]json.RawMessage
	if err := json.Unmarshal(ownerRaw, &owner); err != nil || owner == nil {
		return centerConnector{}, &setupProtocolError{Message: "连接器所有者信息格式无效"}
	}
	var connector centerConnector
	if err := json.Unmarshal(raw, &connector); err != nil {
		return centerConnector{}, &setupProtocolError{Message: "连接器信息格式无效"}
	}
	_, ownerIDOK := owner["user_id"]
	_, ownerNameOK := owner["display_name"]
	if connector.ConnectorID == "" || !ownerIDOK || !ownerNameOK || connector.Owner.UserID == "" {
		return centerConnector{}, &setupProtocolError{Message: "连接器信息格式无效"}
	}
	return connector, nil
}

func (c *setupCenterClient) login(ctx context.Context, username, password string) (*loginResult, error) {
	resp, err := c.do(ctx, apiRequest{
		method: http.MethodPost, path: "/api/v1/auth/login",
		body: map[string]string{"username": username, "password": password},
	})
	if err != nil {
		return nil, err
	}
	if resp.Status != http.StatusOK {
		return nil, parseProblemResponse(resp.Status, resp.Body)
	}
	var envelope struct {
		PasswordChangeRequired *bool           `json:"password_change_required"`
		User                   json.RawMessage `json:"user"`
	}
	if err := json.Unmarshal(resp.Body, &envelope); err != nil || envelope.PasswordChangeRequired == nil {
		return nil, &setupProtocolError{Message: "登录响应格式无效"}
	}
	user, err := parseUserJSON(envelope.User)
	if err != nil {
		return nil, &setupProtocolError{Message: "登录响应格式无效"}
	}
	session := ""
	for _, cookie := range resp.Header.Values("Set-Cookie") {
		match := regexp.MustCompile(`^feedstock_session=([^;]+)`).FindStringSubmatch(strings.TrimSpace(cookie))
		if match != nil && match[1] != "" {
			session = match[1]
			break
		}
	}
	if session == "" {
		return nil, &setupProtocolError{Message: "登录响应未设置会话 cookie"}
	}
	return &loginResult{User: user, PasswordChangeRequired: *envelope.PasswordChangeRequired, SessionCookie: session}, nil
}

func (c *setupCenterClient) changePassword(ctx context.Context, sessionCookie, currentPassword, newPassword string) error {
	resp, err := c.do(ctx, apiRequest{
		method: http.MethodPost, path: "/api/v1/auth/password",
		auth: setupAuth{cookie: sessionCookie},
		body: map[string]string{"current_password": currentPassword, "new_password": newPassword},
	})
	if err != nil {
		return err
	}
	if resp.Status < 200 || resp.Status >= 300 {
		return parseProblemResponse(resp.Status, resp.Body)
	}
	return nil
}

func (c *setupCenterClient) me(ctx context.Context, auth setupAuth) (centerUser, error) {
	raw, err := c.doJSON(ctx, apiRequest{method: http.MethodPost, path: "/api/v1/auth/me", auth: auth}, http.StatusOK)
	if err != nil {
		return centerUser{}, err
	}
	return parseUserJSON(raw)
}

func (c *setupCenterClient) createPAT(ctx context.Context, auth setupAuth, name string) (*centerPATCreated, error) {
	raw, err := c.doJSON(ctx, apiRequest{method: http.MethodPost, path: "/api/v1/pats/create", auth: auth, body: map[string]string{"name": name}}, http.StatusCreated)
	if err != nil {
		return nil, err
	}
	var obj struct {
		PAT   json.RawMessage `json:"pat"`
		Token string          `json:"token"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, &setupProtocolError{Message: "PAT 创建响应格式无效"}
	}
	var pat struct {
		PATID     string `json:"pat_id"`
		Name      string `json:"name"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal(obj.PAT, &pat); err != nil {
		return nil, &setupProtocolError{Message: "PAT 信息格式无效"}
	}
	if obj.Token == "" || strings.ContainsAny(obj.Token, " \t\r\n\x00") || pat.PATID == "" || pat.Name == "" || pat.ExpiresAt == "" {
		return nil, &setupProtocolError{Message: "PAT 创建响应格式无效"}
	}
	return &centerPATCreated{PATID: pat.PATID, Name: pat.Name, ExpiresAt: pat.ExpiresAt, Token: obj.Token}, nil
}

func (c *setupCenterClient) createConnector(ctx context.Context, auth setupAuth) (*centerConnectorCreated, error) {
	raw, err := c.doJSON(ctx, apiRequest{method: http.MethodPost, path: "/api/v1/connectors/create", auth: auth}, http.StatusCreated)
	if err != nil {
		return nil, err
	}
	var obj struct {
		Connector  json.RawMessage `json:"connector"`
		Credential string          `json:"credential"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil || obj.Credential == "" {
		return nil, &setupProtocolError{Message: "连接器创建响应缺少凭据"}
	}
	connector, err := parseConnectorJSON(obj.Connector)
	if err != nil {
		return nil, err
	}
	return &centerConnectorCreated{Connector: connector, Credential: obj.Credential}, nil
}

func (c *setupCenterClient) connectorDetail(ctx context.Context, auth setupAuth, connectorID string) (centerConnector, error) {
	query := url.Values{}
	query.Set("connector_id", connectorID)
	raw, err := c.doJSON(ctx, apiRequest{method: http.MethodPost, path: "/api/v1/connectors/detail", auth: auth, query: query}, http.StatusOK)
	if err != nil {
		return centerConnector{}, err
	}
	return parseConnectorJSON(raw)
}

func (c *setupCenterClient) issueCertificate(ctx context.Context, auth setupAuth, connectorID string, payload any) (json.RawMessage, error) {
	query := url.Values{}
	query.Set("connector_id", connectorID)
	return c.doJSON(ctx, apiRequest{
		method: http.MethodPost, path: "/api/v1/connectors/certificate/issue",
		auth: auth, query: query, body: payload, timeout: issueCenterTimeout,
	}, http.StatusOK)
}

// classifyNetworkError converts transport errors into a stable code and message
// without leaking sensitive connection details.
func classifyNetworkError(err error) *setupNetworkError {
	if err == nil {
		return nil
	}
	code := ""
	var dnsErr *net.DNSError
	var opErr *net.OpError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		code = "ETIMEDOUT"
	case errors.As(err, &dnsErr):
		if dnsErr.IsTimeout {
			code = "ETIMEDOUT"
		} else {
			code = "ENOTFOUND"
		}
	case errors.As(err, &opErr):
		if errors.Is(opErr.Err, syscall.ECONNREFUSED) {
			code = "ECONNREFUSED"
		} else if errors.Is(opErr.Err, syscall.ECONNRESET) {
			code = "ECONNRESET"
		} else if opErr.Timeout() {
			code = "ETIMEDOUT"
		}
	}
	var unknownAuthority x509.UnknownAuthorityError
	var hostnameErr x509.HostnameError
	var certInvalid x509.CertificateInvalidError
	if errors.As(err, &unknownAuthority) || errors.As(err, &hostnameErr) || errors.As(err, &certInvalid) {
		code = "TLS_FAILED"
	}
	message := err.Error()
	if code == "" && (strings.Contains(message, "tls:") || strings.Contains(message, "x509:")) {
		code = "TLS_FAILED"
	}
	return &setupNetworkError{Code: code, Err: err}
}

func describeNetworkFailure(err *setupNetworkError) string {
	if err == nil {
		return "无法连接中心"
	}
	code := err.Code
	if code == "TLS_FAILED" {
		return "TLS 校验失败：请核对中心 URL、部署 CA 文件/指纹、系统时间与主机名"
	}
	switch code {
	case "ECONNREFUSED":
		return "无法连接中心（ECONNREFUSED）：请确认中心已启动、地址/端口正确，且跨设备/WSL 端口转发与防火墙已放行"
	case "ENOTFOUND":
		return "无法解析中心主机名（ENOTFOUND/EAI_AGAIN）：请检查 --center-url 与 DNS；若使用固定域名，请在客户端 hosts 添加解析（Windows: C:\\Windows\\System32\\drivers\\etc\\hosts；Linux/macOS: /etc/hosts）"
	case "ETIMEDOUT":
		return "连接中心超时（ETIMEDOUT）：请检查网络与防火墙"
	case "ECONNRESET":
		return "连接中心被重置（ECONNRESET）"
	case "RESPONSE_TOO_LARGE":
		return "中心响应过大"
	default:
		if code != "" {
			return fmt.Sprintf("无法连接中心（%s）", code)
		}
		return "无法连接中心"
	}
}

func formatHTTPError(err *setupHTTPError) string {
	if err == nil {
		return "HTTP 请求失败"
	}
	head := fmt.Sprintf("HTTP %d %s", err.Status, err.Code)
	detail := ""
	if err.Detail != "" {
		detail = "：" + err.Detail
	}
	fields := ""
	if len(err.Errors) > 0 {
		rendered := make([]string, 0, len(err.Errors))
		for _, entry := range err.Errors {
			part := ""
			if entry.Field != "" {
				part = entry.Field + ": "
			}
			part += entry.Message
			if entry.Code != "" {
				part += " [" + entry.Code + "]"
			}
			rendered = append(rendered, part)
		}
		fields = "（" + strings.Join(rendered, "；") + "）"
	}
	requestID := ""
	if err.RequestID != "" {
		requestID = fmt.Sprintf("（request_id %s）", err.RequestID)
	}
	return head + detail + fields + requestID
}

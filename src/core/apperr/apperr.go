// Package apperr 定义中心统一的业务错误、错误码到 HTTP 状态的映射，以及
// RFC 9457 problem+json 响应结构（见 spec/errors.md）。
package apperr

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// 错误码常量。与 spec/errors.md 保持一致。
const (
	CodeAuthLoginRequired                 = "auth.login_required"
	CodeAuthInvalidCredentials            = "auth.invalid_credentials"
	CodeAuthPasswordChangeRequired        = "auth.password_change_required"
	CodeAuthTokenInvalid                  = "auth.token_invalid"
	CodeAuthTokenExpired                  = "auth.token_expired"
	CodeAuthAccountDisabled               = "auth.account_disabled"
	CodePatExpired                        = "pat.expired"
	CodeAuthForbidden                     = "auth.forbidden"
	CodeAccessDenied                      = "access.denied"
	CodeResourceNotFound                  = "resource.not_found"
	CodeValidationFailed                  = "validation.failed"
	CodeVersionUnsupported                = "version.unsupported"
	CodeConnectorCredentialInvalid        = "connector.credential_invalid"
	CodeConnectorOffline                  = "connector.offline"
	CodeConnectorConflict                 = "connector.conflict"
	CodeConnectorCertificateUnavailable   = "connector.certificate_unavailable"
	CodeConnectorCertificateSANNotAllowed = "connector.certificate_san_not_allowed"
	// CodeConnectorCertificateSanNotAllowed 是 CodeConnectorCertificateSANNotAllowed 的别名（Go 缩写风格差异）。
	CodeConnectorCertificateSanNotAllowed = CodeConnectorCertificateSANNotAllowed
	CodeIngestEmptyFiles                  = "ingest.empty_files"
	CodeIngestInvalidSnapshot             = "ingest.invalid_snapshot"
	CodeIngestHashMismatch                = "ingest.hash_mismatch"
	CodeIngestClassificationChange        = "ingest.classification_change"
	CodeIngestUnsupportedClass            = "ingest.unsupported_classification"
	CodeGrantInvalidState                 = "grant.invalid_state"
	CodeGrantExpired                      = "grant.expired"
	CodeTicketInvalid                     = "ticket.invalid"
	CodeTicketExpired                     = "ticket.expired"
	CodeTicketUsed                        = "ticket.used"
	CodeServiceUnavailable                = "service.unavailable"
	CodeInternalError                     = "internal.error"
)

// FieldError 是校验错误列表中的单项（spec/schemas/problem.json）。
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
}

// Error 是中心业务错误。HTTP 层通过 *Error 决定状态码与错误码；未知错误一律
// 映射为 internal.error，不向调用方泄露内部细节。
type Error struct {
	Code   string
	Detail string
	Fields []FieldError
	Status int
}

// Error 实现 error 接口。
func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Detail != "" {
		return e.Code + ": " + e.Detail
	}
	return e.Code
}

// New 构造业务错误；detail 为空时使用错误码的默认说明，Status 由 HTTPStatus 决定。
func New(code, detail string) *Error {
	if detail == "" {
		detail = defaultDetail(code)
	}
	return &Error{Code: code, Detail: detail, Status: HTTPStatus(code)}
}

// FromCode 使用默认 detail 构造业务错误。
func FromCode(code string) *Error { return New(code, "") }

// Validation 构造 422 validation.failed 错误；Fields 至少一项。
func Validation(fields ...FieldError) *Error {
	if len(fields) == 0 {
		fields = []FieldError{{Field: "body", Message: "request is invalid"}}
	}
	return &Error{
		Code:   CodeValidationFailed,
		Detail: defaultDetail(CodeValidationFailed),
		Fields: fields,
		Status: HTTPStatus(CodeValidationFailed),
	}
}

// As 从 err 链中提取 *Error。
func As(err error) (*Error, bool) {
	var e *Error
	if errors.As(err, &e) && e != nil {
		return e, true
	}
	return nil, false
}

// AsCode 返回 err 的业务错误码；非业务错误返回空串。
func AsCode(err error) string {
	if e, ok := As(err); ok {
		return e.Code
	}
	return ""
}

// errorMeta 描述每个错误码的 HTTP 状态、标题与默认说明。
type errorMeta struct {
	status int
	title  string
	detail string
}

var meta = map[string]errorMeta{
	CodeAuthLoginRequired:                 {http.StatusUnauthorized, "Authentication required", "A valid login session or access token is required."},
	CodeAuthInvalidCredentials:            {http.StatusUnauthorized, "Invalid credentials", "The username or password is incorrect."},
	CodeAuthPasswordChangeRequired:        {http.StatusForbidden, "Password change required", "The current password must be changed before continuing."},
	CodeAuthTokenInvalid:                  {http.StatusUnauthorized, "Token is invalid", "The access token, personal access token, or refresh token is invalid."},
	CodeAuthTokenExpired:                  {http.StatusUnauthorized, "Token has expired", "The token has expired."},
	CodeAuthAccountDisabled:               {http.StatusForbidden, "Account is disabled", "The account is disabled."},
	CodePatExpired:                        {http.StatusConflict, "PAT has expired", "The personal access token has expired and cannot be extended."},
	CodeAuthForbidden:                     {http.StatusForbidden, "Forbidden", "The authenticated principal is not allowed to perform this operation."},
	CodeAccessDenied:                      {http.StatusForbidden, "Access denied", "The resource is visible but the requested action is not allowed."},
	CodeResourceNotFound:                  {http.StatusNotFound, "Resource not found", "The resource does not exist or is not visible to the caller."},
	CodeValidationFailed:                  {http.StatusUnprocessableEntity, "Validation failed", "One or more request fields or query parameters are invalid."},
	CodeVersionUnsupported:                {http.StatusUnprocessableEntity, "Unsupported version", "The requested API version, schema version, or algorithm is not supported."},
	CodeConnectorCredentialInvalid:        {http.StatusUnauthorized, "Connector credential is invalid", "The connector credential is missing, invalid, or has been revoked."},
	CodeConnectorOffline:                  {http.StatusConflict, "Connector is offline", "The connector is offline and cannot complete this operation."},
	CodeConnectorConflict:                 {http.StatusConflict, "Connector conflict", "The project is currently being processed or the state conflicts."},
	CodeConnectorCertificateUnavailable:   {http.StatusServiceUnavailable, "Certificate issuance unavailable", "Deployment CA signing is not enabled for this center."},
	CodeConnectorCertificateSANNotAllowed: {http.StatusUnprocessableEntity, "Subject alternative name not allowed", "One or more subject alternative names are outside the allowed deployment scope."},
	CodeIngestEmptyFiles:                  {http.StatusUnprocessableEntity, "File list is empty", "The snapshot file list must contain at least one file."},
	CodeIngestInvalidSnapshot:             {http.StatusUnprocessableEntity, "Invalid snapshot", "The snapshot structure or one of its fields is invalid."},
	CodeIngestHashMismatch:                {http.StatusUnprocessableEntity, "Snapshot hash mismatch", "The computed content or snapshot hash does not match the submitted hash."},
	CodeIngestClassificationChange:        {http.StatusUnprocessableEntity, "Classification change is not allowed", "An existing file cannot change its classification."},
	CodeIngestUnsupportedClass:            {http.StatusUnprocessableEntity, "Unsupported classification", "The classification is unsupported or exceeds the project maximum classification."},
	CodeGrantInvalidState:                 {http.StatusConflict, "Invalid grant state", "The grant state does not allow this operation."},
	CodeGrantExpired:                      {http.StatusConflict, "Grant has expired", "The grant or pending request has expired."},
	CodeTicketInvalid:                     {http.StatusUnauthorized, "Ticket is invalid", "The ticket is invalid, expired, or does not match this request."},
	CodeTicketExpired:                     {http.StatusUnauthorized, "Ticket has expired", "The ticket has exceeded its validity period."},
	CodeTicketUsed:                        {http.StatusConflict, "Ticket has been used", "The ticket has already been redeemed."},
	CodeServiceUnavailable:                {http.StatusServiceUnavailable, "Service unavailable", "A required dependency is unavailable or the request cannot be processed right now."},
	CodeInternalError:                     {http.StatusInternalServerError, "Internal error", "An internal error occurred."},
}

// HTTPStatus 返回错误码对应的 HTTP 状态码；未知错误码返回 500。
// 映射见 spec/errors.md。
func HTTPStatus(code string) int {
	if m, ok := meta[code]; ok {
		return m.status
	}
	return http.StatusInternalServerError
}

// Title 返回错误码的简短人类可读标题；未知错误码返回 "Internal error"。
func Title(code string) string {
	if m, ok := meta[code]; ok {
		return m.title
	}
	return meta[CodeInternalError].title
}

// defaultDetail 返回错误码的默认 detail。
func defaultDetail(code string) string {
	if m, ok := meta[code]; ok {
		return m.detail
	}
	return meta[CodeInternalError].detail
}

// Problem 是 RFC 9457 problem+json 响应体（spec/schemas/problem.json）。
type Problem struct {
	Type      string       `json:"type"`
	Title     string       `json:"title"`
	Status    int          `json:"status"`
	Detail    string       `json:"detail,omitempty"`
	Instance  string       `json:"instance,omitempty"`
	Code      string       `json:"code"`
	RequestID string       `json:"request_id"`
	Errors    []FieldError `json:"errors,omitempty"`
}

// TypeURI 返回错误码对应的稳定 type URI：urn:feedstock:error:<code>。
func TypeURI(code string) string {
	return "urn:feedstock:error:" + code
}

// Problem 将业务错误转换为 problem 响应体；requestID 用作 instance 与 request_id。
func (e *Error) Problem(requestID string) Problem {
	code := e.Code
	status := e.Status
	if status == 0 {
		status = HTTPStatus(code)
	}
	detail := e.Detail
	if detail == "" {
		detail = defaultDetail(code)
	}
	fields := e.Fields
	if len(fields) > 0 {
		fields = append([]FieldError(nil), fields...)
	} else {
		fields = nil
	}
	p := Problem{
		Type:      TypeURI(code),
		Title:     Title(code),
		Status:    status,
		Detail:    detail,
		Instance:  requestID,
		Code:      code,
		RequestID: requestID,
		Errors:    fields,
	}
	return p
}

// ProblemFromUnknown 构造不泄露内部细节的 internal.error problem。
func ProblemFromUnknown(requestID string) Problem {
	return FromCode(CodeInternalError).Problem(requestID)
}

// JoinFieldMessages 返回 "field: message; ..." 形式的校验摘要（用于日志，不含敏感值）。
func JoinFieldMessages(fields []FieldError) string {
	if len(fields) == 0 {
		return ""
	}
	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		parts = append(parts, fmt.Sprintf("%s: %s", f.Field, f.Message))
	}
	return strings.Join(parts, "; ")
}

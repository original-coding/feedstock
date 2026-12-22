package apperr

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

func TestHTTPStatusMapping(t *testing.T) {
	// 独立对照 spec/errors.md 的映射表。
	want := map[string]int{
		CodeAuthLoginRequired:                 http.StatusUnauthorized,
		CodeAuthInvalidCredentials:            http.StatusUnauthorized,
		CodeAuthPasswordChangeRequired:        http.StatusForbidden,
		CodeAuthTokenInvalid:                  http.StatusUnauthorized,
		CodeAuthTokenExpired:                  http.StatusUnauthorized,
		CodeAuthAccountDisabled:               http.StatusForbidden,
		CodePatExpired:                        http.StatusConflict,
		CodeAuthForbidden:                     http.StatusForbidden,
		CodeAccessDenied:                      http.StatusForbidden,
		CodeResourceNotFound:                  http.StatusNotFound,
		CodeValidationFailed:                  http.StatusUnprocessableEntity,
		CodeVersionUnsupported:                http.StatusUnprocessableEntity,
		CodeConnectorCredentialInvalid:        http.StatusUnauthorized,
		CodeConnectorOffline:                  http.StatusConflict,
		CodeConnectorConflict:                 http.StatusConflict,
		CodeConnectorCertificateUnavailable:   http.StatusServiceUnavailable,
		CodeConnectorCertificateSANNotAllowed: http.StatusUnprocessableEntity,
		CodeIngestEmptyFiles:                  http.StatusUnprocessableEntity,
		CodeIngestInvalidSnapshot:             http.StatusUnprocessableEntity,
		CodeIngestHashMismatch:                http.StatusUnprocessableEntity,
		CodeIngestClassificationChange:        http.StatusUnprocessableEntity,
		CodeIngestUnsupportedClass:            http.StatusUnprocessableEntity,
		CodeGrantInvalidState:                 http.StatusConflict,
		CodeGrantExpired:                      http.StatusConflict,
		CodeTicketInvalid:                     http.StatusUnauthorized,
		CodeTicketExpired:                     http.StatusUnauthorized,
		CodeTicketUsed:                        http.StatusConflict,
		CodeServiceUnavailable:                http.StatusServiceUnavailable,
		CodeInternalError:                     http.StatusInternalServerError,
	}
	if len(want) != 28 {
		t.Fatalf("mapping table has %d entries; update test if spec changed", len(want))
	}
	for code, status := range want {
		if got := HTTPStatus(code); got != status {
			t.Errorf("HTTPStatus(%q)=%d want %d", code, got, status)
		}
		if Title(code) == "" {
			t.Errorf("Title(%q) missing", code)
		}
		if code != CodeInternalError && Title(code) == Title("no.such.code") {
			t.Errorf("Title(%q) should differ from unknown-code fallback", code)
		}
	}
	if got := HTTPStatus("no.such.code"); got != http.StatusInternalServerError {
		t.Errorf("unknown code status=%d want 500", got)
	}
	if got := Title("no.such.code"); got != "Internal error" {
		t.Errorf("unknown code title=%q", got)
	}
}

func TestProblemShape(t *testing.T) {
	e := Validation(FieldError{Field: "username", Message: "is required"}, FieldError{Field: "password", Message: "is required", Code: "required"})
	p := e.Problem("req_123")
	if p.Type != "urn:feedstock:error:validation.failed" || p.Code != CodeValidationFailed || p.Status != 422 {
		t.Errorf("unexpected problem: %+v", p)
	}
	if p.Instance != "req_123" || p.RequestID != "req_123" {
		t.Errorf("instance/request_id must be request id: %+v", p)
	}
	if len(p.Errors) != 2 || p.Errors[1].Code != "required" {
		t.Errorf("errors not preserved: %+v", p.Errors)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	// 空 detail/errors 应省略（契约字段可选）。
	p2 := FromCode(CodeAccessDenied).Problem("req_x")
	raw2, _ := json.Marshal(p2)
	var m map[string]any
	if err := json.Unmarshal(raw2, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := m["errors"]; ok {
		t.Errorf("empty errors must be omitted: %s", raw2)
	}
	if m["type"] != "urn:feedstock:error:access.denied" || m["title"] == "" || m["detail"] == "" {
		t.Errorf("unexpected problem json: %s", raw2)
	}
	if len(raw) == 0 {
		t.Error("empty marshal")
	}
}

func TestAsAndErrorInterface(t *testing.T) {
	e := New(CodeResourceNotFound, "")
	if e.Error() == "" || e.Status != 404 || e.Detail == "" {
		t.Errorf("unexpected error: %+v", e)
	}
	wrapped := errors.Join(errors.New("outer"), e)
	got, ok := As(wrapped)
	if !ok || got.Code != CodeResourceNotFound {
		t.Errorf("As failed: %v %v", got, ok)
	}
	if AsCode(wrapped) != CodeResourceNotFound {
		t.Errorf("AsCode=%q", AsCode(wrapped))
	}
	if _, ok := As(errors.New("plain")); ok {
		t.Error("plain error must not be *Error")
	}
	if e2 := New(CodeAuthForbidden, "custom detail"); e2.Detail != "custom detail" {
		t.Errorf("custom detail lost: %q", e2.Detail)
	}
}

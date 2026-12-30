// Package problem builds and writes the connector's RFC 9457 problem+json responses.
package problem

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/original-coding/feedstock/src/core/apperr"
)

var codePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)

type centerProblem struct {
	Code   string              `json:"code"`
	Status int                 `json:"status"`
	Title  string              `json:"title"`
	Detail string              `json:"detail"`
	Errors []apperr.FieldError `json:"errors"`
}

// Write writes a problem response. Headers are applied before Content-Type; no
// request body, credential, ticket or raw data is echoed.
func Write(w http.ResponseWriter, err *apperr.Error, requestID string, extraHeaders map[string]string) {
	if err == nil {
		err = apperr.FromCode(apperr.CodeInternalError)
	}
	for name, value := range extraHeaders {
		w.Header().Set(name, value)
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("X-Request-Id", requestID)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(statusOf(err))
	_ = json.NewEncoder(w).Encode(err.Problem(requestID))
}

// WriteUnknown maps an unexpected error to a safe internal error response.
func WriteUnknown(w http.ResponseWriter, requestID string, extraHeaders map[string]string) {
	Write(w, apperr.FromCode(apperr.CodeInternalError), requestID, extraHeaders)
}

func statusOf(err *apperr.Error) int {
	if err.Status >= 400 && err.Status <= 599 {
		return err.Status
	}
	return apperr.HTTPStatus(err.Code)
}

// FromCenter converts a failed center response into a connector problem. Only
// safe fields from the center body are forwarded.
func FromCenter(status int, body []byte, kind string) *apperr.Error {
	var parsed centerProblem
	if err := json.Unmarshal(body, &parsed); err == nil && codePattern.MatchString(parsed.Code) {
		out := &apperr.Error{Code: parsed.Code, Detail: strings.TrimSpace(parsed.Detail)}
		if status >= 400 && status <= 599 {
			out.Status = status
		} else if parsed.Status >= 400 && parsed.Status <= 599 {
			out.Status = parsed.Status
		}
		if out.Detail == "" {
			out.Detail = defaultDetail(parsed.Code, parsed.Title)
		}
		for i, item := range parsed.Errors {
			if i >= 100 {
				break
			}
			if item.Field == "" || item.Message == "" {
				continue
			}
			if len(item.Field) > 512 {
				item.Field = item.Field[:512]
			}
			if len(item.Message) > 1024 {
				item.Message = item.Message[:1024]
			}
			out.Fields = append(out.Fields, item)
		}
		return out
	}
	fallback, fallbackStatus := fallback(status, kind)
	out := &apperr.Error{Code: fallback, Status: fallbackStatus}
	out.Detail = "The center returned an unexpected response."
	return out
}

func fallback(status int, kind string) (string, int) {
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return apperr.CodeValidationFailed, status
	case http.StatusUnauthorized:
		if kind == "redeem" {
			return apperr.CodeTicketInvalid, status
		}
		return apperr.CodeAuthTokenInvalid, status
	case http.StatusForbidden:
		return apperr.CodeAccessDenied, status
	case http.StatusNotFound:
		return apperr.CodeResourceNotFound, status
	case http.StatusConflict:
		if kind == "redeem" {
			return apperr.CodeTicketUsed, status
		}
		return apperr.CodeConnectorConflict, status
	default:
		return apperr.CodeServiceUnavailable, http.StatusServiceUnavailable
	}
}

func defaultDetail(code, title string) string {
	if title != "" {
		return title
	}
	return apperr.Title(code)
}

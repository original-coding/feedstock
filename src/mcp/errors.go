package mcp

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/original-coding/feedstock/src/core/apperr"
)

// 本地工具错误码（spec/mcp/errors.json 的 local_tool_codes）。
const (
	CodeInvalidArguments         = "mcp.invalid_arguments"
	CodeCenterUnreachable        = "mcp.center_unreachable"
	CodeCenterInvalidResponse    = "mcp.center_invalid_response"
	CodeConnectorUnreachable     = "mcp.connector_unreachable"
	CodeConnectorInvalidResponse = "mcp.connector_invalid_response"
	CodeDownloadPathInvalid      = "mcp.download_path_invalid"
	CodeDownloadTooLarge         = "mcp.download_too_large"
	CodeDownloadIncomplete       = "mcp.download_incomplete"
	CodeDownloadHashMismatch     = "mcp.download_hash_mismatch"
	CodeDownloadWriteFailed      = "mcp.download_write_failed"
	CodeInternalError            = "mcp.internal_error"
)

// HTTP 传输 problem 码（spec/mcp/errors.json 的 transport_problem）。
const (
	CodeOriginForbidden      = "mcp.origin_forbidden"
	CodeMethodNotAllowed     = "mcp.method_not_allowed"
	CodeNotAcceptable        = "mcp.not_acceptable"
	CodeRequestTooLarge      = "mcp.request_too_large"
	CodeUnsupportedMediaType = "mcp.unsupported_media_type"
)

var localToolCodeList = []string{
	CodeInvalidArguments,
	CodeCenterUnreachable,
	CodeCenterInvalidResponse,
	CodeConnectorUnreachable,
	CodeConnectorInvalidResponse,
	CodeDownloadPathInvalid,
	CodeDownloadTooLarge,
	CodeDownloadIncomplete,
	CodeDownloadHashMismatch,
	CodeDownloadWriteFailed,
	CodeInternalError,
}

func localToolCodes() []string { return localToolCodeList }

// safeMessages 是本地错误码与传输 problem 的固定安全说明（不含参数值、路径、凭据或上游响应）。
var safeMessages = map[string]string{
	CodeInvalidArguments:         "The tool arguments are invalid.",
	CodeCenterUnreachable:        "The center service could not be reached.",
	CodeCenterInvalidResponse:    "The center returned an invalid response.",
	CodeConnectorUnreachable:     "The connector could not be reached.",
	CodeConnectorInvalidResponse: "The connector returned an invalid response.",
	CodeDownloadPathInvalid:      "The download filename or target path is not allowed.",
	CodeDownloadTooLarge:         "The file exceeds the maximum download size.",
	CodeDownloadIncomplete:       "The download was incomplete.",
	CodeDownloadHashMismatch:     "The downloaded content hash does not match the expected hash.",
	CodeDownloadWriteFailed:      "The downloaded file could not be written to the download directory.",
	CodeInternalError:            "An internal error occurred while executing the tool.",
	CodeOriginForbidden:          "The request Origin is not allowed.",
	CodeMethodNotAllowed:         "The HTTP method is not allowed for this endpoint.",
	CodeNotAcceptable:            "The Accept header does not allow an application/json response.",
	CodeRequestTooLarge:          "The request body exceeds the maximum allowed size.",
	CodeUnsupportedMediaType:     "The request media type or content encoding is not supported.",
}

var localTitles = map[string]string{
	CodeOriginForbidden:      "Origin forbidden",
	CodeMethodNotAllowed:     "Method not allowed",
	CodeNotAcceptable:        "Not acceptable",
	CodeRequestTooLarge:      "Request too large",
	CodeUnsupportedMediaType: "Unsupported media type",
}

// defaultToolMessageForCode 返回工具错误的回退安全说明。
func defaultToolMessageForCode(code string) string {
	if msg, ok := safeMessages[code]; ok {
		return msg
	}
	return "The request failed."
}

// defaultDetailForCode 返回 transport problem 的默认安全说明：本地码用固定说明，
// 复用中心错误码沿用中心错误模型默认 detail。
func defaultDetailForCode(code string) string {
	if msg, ok := safeMessages[code]; ok {
		return msg
	}
	if e := apperr.New(code, ""); e != nil && e.Detail != "" {
		return sanitizeMessage(e.Detail, "The request failed.")
	}
	return "The request failed."
}

// titleForCode 返回 problem 标题；本地码使用本地标题，复用码沿用中心错误模型。
func titleForCode(code string) string {
	if title, ok := localTitles[code]; ok {
		return title
	}
	if title := apperr.Title(code); title != "" {
		return title
	}
	return "Request failed"
}

var (
	requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
	codePattern      = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	typePattern      = regexp.MustCompile(`^urn:feedstock:error:[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
)

const maxMessageChars = 512

// sanitizeMessage 清理中心/连接器 problem 的 detail/title：替换控制字符、去首尾空白、
// 截断到 512 个 Unicode 码点；为空时使用回退说明。不解析或回显请求参数。
func sanitizeMessage(raw, fallback string) string {
	if fallback == "" {
		fallback = "The request failed."
	}
	s := strings.ToValidUTF8(raw, "")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsControl(r) {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	runes := []rune(out)
	if len(runes) > maxMessageChars {
		out = strings.TrimSpace(string(runes[:maxMessageChars]))
	}
	if out == "" {
		return fallback
	}
	if !utf8.ValidString(out) {
		return fallback
	}
	return out
}

func validRequestID(id string) bool { return requestIDPattern.MatchString(id) }

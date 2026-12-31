package agentcli

import (
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// Version is injected at build time (-X .../agentcli.Version=<release>).
var Version = "dev"

// Failure is an agent-facing command failure. It is projected through the
// runner's redactor before printing, so neither its message nor the next-step
// hint may carry current-instance credentials or paths.
type Failure struct {
	Message   string
	NextStep  string
	Code      string
	RequestID string
	Exit      int
}

func (f *Failure) Error() string { return f.Message }

// Generic instance-unavailable projection. Config/PAT/CA/root load failures and
// center/connector self-auth failures all surface as this text so agent-visible
// output never reveals how the instance is configured or which secret failed.
const (
	instanceUnavailableMessage  = "当前实例不可用，请交由运维处理。"
	instanceUnavailableNextStep = "请确认工作根指向已完成配置且运行正常的连接器实例，或联系运维/数据所有者。"
)

func instanceUnavailableFailure() *Failure {
	return &Failure{Message: instanceUnavailableMessage, NextStep: instanceUnavailableNextStep, Exit: 2}
}

func usageFailure(message, nextStep string) *Failure {
	return &Failure{Message: message, NextStep: nextStep, Exit: 2}
}

func operationFailure(message, nextStep string) *Failure {
	return &Failure{Message: message, NextStep: nextStep, Exit: 1}
}

func serverFailure(message, nextStep, code, requestID string) *Failure {
	return &Failure{Message: message, NextStep: nextStep, Code: code, RequestID: requestID, Exit: 1}
}

func printFailure(w io.Writer, err error, r *redactor) int {
	f, ok := err.(*Failure)
	if !ok || f == nil {
		fmt.Fprintf(w, "错误：发生内部错误，请稍后重试；若持续失败，请交由运维处理。\n")
		return 1
	}
	message := r.scrub(f.Message)
	nextStep := r.scrub(f.NextStep)
	code := r.scrub(f.Code)
	requestID := r.scrub(f.RequestID)
	if message == "" || message == redactedPlaceholder {
		message = instanceUnavailableMessage
	}
	codeInfo := ""
	if code != "" {
		codeInfo = "（错误码：" + code
		if requestID != "" {
			codeInfo += "；请求 ID：" + requestID
		}
		codeInfo += "）"
	} else if requestID != "" {
		codeInfo = "（请求 ID：" + requestID + "）"
	}
	fmt.Fprintf(w, "错误：%s%s\n", message, codeInfo)
	if nextStep != "" {
		fmt.Fprintf(w, "下一步：%s\n", nextStep)
	}
	if f.Exit != 0 {
		return f.Exit
	}
	return 1
}

// sanitizeText keeps a server-provided error body printable and bounded.
func sanitizeText(text string, maxRunes int) string {
	text = strings.ReplaceAll(text, "\r", " ")
	text = strings.ReplaceAll(text, "\n", " ")
	text = strings.TrimSpace(text)
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(text) <= maxRunes {
		return text
	}
	runes := []rune(text)
	return string(runes[:maxRunes]) + "…"
}

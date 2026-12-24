package agentcli

import (
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// Version is injected at build time.
var Version = "dev"

// Failure is an agent-facing command failure. It deliberately never includes operational
// command names (status/start/setup/…): those belong to the operator-facing global CLI.
type Failure struct {
	Message   string
	NextStep  string
	Code      string
	RequestID string
	Exit      int
}

func (f *Failure) Error() string { return f.Message }

func usageFailure(message, nextStep string) *Failure {
	return &Failure{Message: message, NextStep: nextStep, Exit: 2}
}

func operationFailure(message, nextStep string) *Failure {
	return &Failure{Message: message, NextStep: nextStep, Exit: 1}
}

func failureExit(err error) int {
	if f, ok := err.(*Failure); ok {
		if f.Exit != 0 {
			return f.Exit
		}
		return 1
	}
	return 1
}

func printFailure(w io.Writer, err error) int {
	f, ok := err.(*Failure)
	if !ok {
		fmt.Fprintf(w, "错误：%s\n", err.Error())
		return 1
	}
	code := ""
	if f.Code != "" {
		code = "（错误码：" + f.Code
		if f.RequestID != "" {
			code += "；请求 ID：" + f.RequestID
		}
		code += "）"
	} else if f.RequestID != "" {
		code = "（请求 ID：" + f.RequestID + "）"
	}
	fmt.Fprintf(w, "错误：%s%s\n", f.Message, code)
	if f.NextStep != "" {
		fmt.Fprintf(w, "下一步：%s\n", f.NextStep)
	}
	if f.Exit != 0 {
		return f.Exit
	}
	return 1
}

// sanitizeText keeps an error body printable and bounded.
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

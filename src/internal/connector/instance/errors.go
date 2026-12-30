package instance

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// CLIError is a user-facing failure with an explicit exit code and next step.
// Messages and hints never include secrets, credentials, or raw configuration
// values; paths are limited to installation/configuration locations that the
// operator already knows about.
type CLIError struct {
	Code    int
	Message string
	Details string
	Hint    string
}

func (e *CLIError) Error() string { return e.Message }

func usageErr(message, hint string) *CLIError {
	return &CLIError{Code: 2, Message: message, Hint: hint}
}

func configErr(message, hint string) *CLIError {
	return &CLIError{Code: 2, Message: message, Hint: hint}
}

func runtimeErr(message, hint string) *CLIError {
	return &CLIError{Code: 1, Message: message, Hint: hint}
}

func printCLIError(w io.Writer, err *CLIError) int {
	if err == nil {
		return 0
	}
	code := err.Code
	if code == 0 {
		code = 2
	}
	if err.Message != "" {
		fmt.Fprintf(w, "错误：%s\n", err.Message)
	}
	if err.Details != "" {
		fmt.Fprint(w, err.Details)
		if !strings.HasSuffix(err.Details, "\n") {
			fmt.Fprintln(w)
		}
	}
	if err.Hint != "" {
		fmt.Fprintf(w, "下一步：%s\n", err.Hint)
	}
	return code
}

func errorHint(err error) string {
	if err == nil {
		return "请交由运维处理。"
	}
	return "请交由运维处理。"
}

func defaultStdin() io.Reader  { return os.Stdin }
func defaultStdout() io.Writer { return os.Stdout }
func defaultStderr() io.Writer { return os.Stderr }
